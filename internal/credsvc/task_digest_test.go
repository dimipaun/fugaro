package credsvc

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestTaskDigestTravelsFromTheLaunchToTheIdentity(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	// Bytes our encoder does not write: the digest is of what is stored.
	doc := `{ "run_id":"` + r.run + `", "repo":"` + testRepoPath + `",  "title":"A task" }` + "\n"
	r.putTask(doc)
	want := task.Digest([]byte(doc))
	r.launched(t, r.launcherToken(), r.ask())
	// A rewrite after the check changes nothing the run is held to.
	r.putTask(strings.Replace(doc, "A task", "Another", 1))

	if m, _ := r.mark(t); m.TaskDigest != want {
		t.Errorf("the settled mark holds %q, want %q", m.TaskDigest, want)
	}
	ticket := envOf(r.be.launches()[0])[identitywire.TicketEnv]
	ans := r.claimed(t, ticket, testNonce)
	c, err := token.ClaimsOf(ans.Token)
	if err != nil || c.TaskDigest != want {
		t.Errorf("the identity states %q, %v; want %q", c.TaskDigest, err, want)
	}
}

// A mark an older instance wrote, and a run the launch route did not start,
// state no task and are claimed as before.
func TestTaskDigestIsNotStated(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
	m, etag, _, err := marksOf(t, r.store).GetLaunchMark(context.Background(), r.slug, r.run)
	if err != nil {
		t.Fatal(err)
	}
	m.TaskDigest = ""
	if err := marksOf(t, r.store).UpdateLaunchMark(context.Background(), r.slug, r.run, etag, m); err != nil {
		t.Fatal(err)
	}
	ans := r.claimed(t, envOf(r.be.launches()[0])[identitywire.TicketEnv], testNonce)
	if c, err := token.ClaimsOf(ans.Token); err != nil || c.TaskDigest != "" {
		t.Errorf("the identity states %q, %v; want none", c.TaskDigest, err)
	}
}

func TestTaskDigestClaimIsReadOrRefused(t *testing.T) {
	digest := task.Digest([]byte("a task"))
	for name, tc := range map[string]struct {
		claim any
		want  string
		bad   bool
	}{
		"absent":     {},
		"stated":     {claim: digest, want: digest},
		"bare hex":   {claim: strings.TrimPrefix(digest, "sha256:"), bad: true},
		"not a text": {claim: 7, bad: true},
	} {
		t.Run(name, func(t *testing.T) {
			claims := map[string]any{}
			if tc.claim != nil {
				claims[token.ClaimTaskDigest] = tc.claim
			}
			got, err := taskDigestClaim(claims)
			if got != tc.want || (err != nil) != tc.bad {
				t.Errorf("read %q, %v", got, err)
			}
		})
	}
}

// The digest is left out where it does not fit, on the far side of one byte.
func TestTaskDigestThatDoesNotFitIsLeftOut(t *testing.T) {
	for _, over := range []int{0, 1} {
		r := newLaunchRig(t)
		r.served(t)
		r.launched(t, r.launcherToken(), r.ask())
		rec := r.recordOf(t)
		full := rec.Claims
		full.TaskDigest = task.Digest(nil)
		// Spread over the list: one entry has a bound of its own.
		full.ContextRepos = []string{"a", "b", "c", "d", "e"}
		for i := 0; token.ClaimsSize(full) < token.MaxClaimsBytes+over; i = (i + 1) % len(full.ContextRepos) {
			full.ContextRepos[i] += "p"
		}
		rec.Claims.ContextRepos = full.ContextRepos
		path, err := issuancePath(r.slug, r.run)
		if err != nil {
			t.Fatal(err)
		}
		r.db.Set(path, rec)
		ans := r.claimed(t, envOf(r.be.launches()[0])[identitywire.TicketEnv], testNonce)
		c, err := token.ClaimsOf(ans.Token)
		if err != nil || (c.TaskDigest != "") != (over == 0) {
			t.Errorf("%d bytes over: the identity states %q, %v", over, c.TaskDigest, err)
		}
	}
}

func TestArtifactCarriesTaskDigestUnderTheServicesKey(t *testing.T) {
	s := signSvc(t)
	digest, td := testDigest(t, "verdict"), task.Digest([]byte("a task"))
	tok := s.reviewRunToken(func(c map[string]any) { c[token.ClaimTaskDigest] = td })
	resp, body := s.signTokens(t, signBody(digest), tok, s.reviewJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the sign is answered %d: %s", resp.StatusCode, body)
	}
	ans := signAnswer(t, body)
	for frame, got := range map[string]string{
		"v1\n" + s.slug + "\n" + s.run + "\n" + digest:             ans.Signature,
		"v2\n" + s.slug + "\n" + s.run + "\n" + digest + "\n" + td: ans.TaskSignature,
	} {
		if want := hex.EncodeToString(frameMAC(signKey(t), []byte(frame))); got != want {
			t.Errorf("%.2s signature = %q, want %q", frame, got, want)
		}
	}

	v := verifySvc(t, []string{testVerifierSA})
	other := task.Digest([]byte("a rewritten task"))
	for name, tc := range map[string]struct {
		sig, task string
		status    int
		valid     bool
	}{
		"its own task":             {ans.TaskSignature, td, http.StatusOK, true},
		"another task":             {ans.TaskSignature, other, http.StatusOK, false},
		"the plain signature":      {ans.Signature, td, http.StatusOK, false},
		"no task asked about":      {ans.Signature, "", http.StatusOK, true},
		"the other way about":      {ans.TaskSignature, "", http.StatusOK, false},
		"a task that is no digest": {ans.TaskSignature, "x", http.StatusBadRequest, false},
	} {
		b := verifyBody(testReviewAccount, s.run, s.slug, digest, tc.sig)
		if tc.task != "" {
			b = strings.TrimSuffix(b, "}") + `,"task_digest":"` + tc.task + `"}`
		}
		resp, body := v.verifyCall(t, b)
		if resp.StatusCode != tc.status || strings.Contains(string(body), `"valid":true`) != tc.valid {
			t.Errorf("%s: answered %d %s", name, resp.StatusCode, body)
		}
	}
}

// An unread mark must not burn the ticket: the run's own retry claims it.
func TestTaskDigestUnreadLeavesTheTicket(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
	path, err := launchMarkPath(r.slug, r.run)
	if err != nil {
		t.Fatal(err)
	}
	good := r.db.Value(path)
	r.db.Set(path, "unreadable")
	ticket := envOf(r.be.launches()[0])[identitywire.TicketEnv]
	before := len(r.lines(t))
	resp, body := r.claim(t, ticket, testNonce)
	r.refused(t, before, resp, body, StatusUnavailable, ErrorStateUnavailable)
	r.db.Set(path, good)
	r.claimed(t, ticket, testNonce)
}
