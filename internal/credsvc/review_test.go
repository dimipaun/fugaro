package credsvc

// The review claim rule's tests (docs/c39-review-identity/spec.md §3): a
// review run is a profile job's run whose claim set says review, and the rule
// makes a run identity a review one.
//
// Everything here is hermetic (Convention 9): the upstream is
// internal/gateway/anthropicfake on loopback, the policy is a decoded
// document, the state is a map, and nothing in this file is, or looks like, a
// credential (Convention 2) — every value is built at run time by fakeCred.
// The service accounts here are names and never tokens.

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// testReviewAccount is the Claude account the fixture's review run is served
// as: the fixture's bundle holds it, and the fixture's admissions offer it to
// the fixture's repository.
const testReviewAccount = testAccount

// testReviewSA is the one account every profile job runs as, a review's
// included: a review run is told from a coding run by its claims alone.
var testReviewSA = ProfileJobAccount(testFirebase)

// newReviewSvc is the fixture whose caller is a profile job's run; the run
// identity it presents (reviewRunToken) is a review's, and the fixture's claim
// source answers the review purpose for it.
func newReviewSvc(t *testing.T) *svc {
	t.Helper()
	return newReviewSvcWith(t)
}

func newReviewSvcWith(t *testing.T, extra ...func(*svc, *Config)) *svc {
	t.Helper()
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		for _, m := range extra {
			m(s, cfg)
		}
	})
	// The sign route signs a profile-job review under the policy's default
	// account: the fixture's own review account.
	if p := s.policy.shared; p != nil && p.DefaultClaudeAccount == "" {
		p.DefaultClaudeAccount = testReviewAccount
	}
	prev := runScopeSource
	runScopeSource = reviewClaims{prev}
	t.Cleanup(func() { runScopeSource = prev })
	return s
}

// reviewClaims answers the claim set a launcher signs for a review: the
// fixture's own set with the review purpose, whatever the identity's shape.
type reviewClaims struct{ RunScopeSource }

func (c reviewClaims) RunScope(id Identity) identitywire.RunScope {
	sc := c.RunScopeSource.RunScope(id)
	sc.Purpose = identitywire.PurposeReview
	return sc
}

// reviewMintSvc is the review fixture behind the mint's fake GitHub, with the
// bundle a mint needs: a caller the pairing admits, on the route whose answer
// the class decides, where a refusal cannot be about the identity, the pairing
// or the bundle.
//
// Its policy admits the installation's OTHER repository beside the one the
// fixture's run identity claims, because a mint's repository is only visible
// against a second one: with a single admitted repository a mint answers the run
// identity's own whichever repository it read, so a mint that resolved the wrong
// one would look right. TestReviewMintIsScopedToTheRunIdentitysRepository is
// what reads the two apart.
func reviewMintSvc(t *testing.T) (*svc, *ghFake) {
	t.Helper()
	gh := newGHFake(t)
	s := newReviewSvcWith(t, func(s *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: ghTransport{srv: gh.srv}}
		s.src.docs = [][]byte{mintBundleDoc(t)}
	})
	return s, gh
}

// reviewRunToken is the run identity of a review run: it pushes nothing (no
// fb) and it names the pull requests it reviews (fpr, spec §3.3).
func (s *svc) reviewRunToken(mutate ...func(map[string]any)) string {
	return s.runToken(append([]func(map[string]any){
		func(c map[string]any) { c["fpr"] = []any{7} },
	}, mutate...)...)
}

// reviewJobToken is the caller's Google ID token as the review job's own
// service account.
func (s *svc) reviewJobToken(mutate ...func(map[string]any)) string {
	return s.jobToken(append([]func(map[string]any){
		func(c map[string]any) { c["email"] = testReviewSA },
	}, mutate...)...)
}

// TestReviewAccountIsAdmittedOnTheModelPathForItsOwnAccount: a review run is
// admitted by its run identity (the profile-job class's claim set, whose
// purpose is a review), not by an account of its own, and is served the
// account the repository's admission offers it.
func TestReviewAccountIsAdmittedOnTheModelPathForItsOwnAccount(t *testing.T) {
	s := newReviewSvc(t)
	admitOnly(t, s, testRepo, testReviewAccount)
	resp, body := s.callTokens(t, callBody("review-admitted"), s.reviewRunToken(), s.reviewJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the review run was answered %d, want the upstream's 200: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testReviewAccount {
		t.Errorf("%s = %q, want the account the repository admits, %q", HeaderCredential, got, testReviewAccount)
	}
	if got := resp.Header.Get(HeaderTier); got != TierA {
		t.Errorf("%s = %q, want %q", HeaderTier, got, TierA)
	}
	if n := s.up.Count(); n != 1 {
		t.Fatalf("the upstream saw %d requests, want 1", n)
	}
	if auth := s.up.Seen()[0].Header.Get("Authorization"); !strings.Contains(auth, fakeCred(t, testReviewAccount)) {
		t.Error("the call did not carry the admitted account")
	}
}

// TestReviewIdentityRequiresNoBranchAndAtLeastOnePR: the claim rule (spec
// §3.3) admits exactly the shape a review run has — it pushes nothing and it
// reviews at least one pull request — and the rule is the review class's: a
// per-repository caller with neither claim is admitted as it is today (F2).
func TestReviewIdentityRequiresNoBranchAndAtLeastOnePR(t *testing.T) {
	s := newReviewSvc(t)
	id, err := s.verify(s.reviewRunToken(), s.reviewJobToken(), s.job)
	if err != nil {
		t.Fatalf("Verify refused a review run: %v", err)
	}
	if id.JobClass != ClassProfileJob {
		t.Errorf("class = %q, want %q: a review run is told by its claims, not by a class", id.JobClass, ClassProfileJob)
	}
	if id.JobAccount != testReviewSA {
		t.Errorf("job account = %q, want %q", id.JobAccount, testReviewSA)
	}
	if id.Branch != "" || len(id.PRs) != 1 || id.PRs[0] != 7 {
		t.Errorf("identity = branch %q, prs %v, want no branch and the one pull request", id.Branch, id.PRs)
	}

	repo := newSvc(t)
	other, err := repo.verify(repo.runToken(), repo.jobToken(), repo.job)
	if err != nil {
		t.Fatalf("Verify refused a per-repository run with neither claim: %v", err)
	}
	if other.JobClass != ClassProfileJob {
		t.Errorf("class = %q, want %q", other.JobClass, ClassProfileJob)
	}
}

// TestReadOnlyRunWithNoPullRequestIsServedTheModelPath: a diagnosis or an
// artifact run is launched into the review job (the class marker) and pushes
// nothing and reviews no pull request, so its fpr is present and empty. The
// claim rule that refuses a branch does not ask for a pull request: a run that
// writes nothing is served what the class serves, and the pull request is the
// sign route's own condition (TestSignRouteRefusesAReadOnlyRunWithNoPullRequest).
func TestReadOnlyRunWithNoPullRequestIsServedTheModelPath(t *testing.T) {
	s := newReviewSvc(t)
	resp, body := s.callTokens(t, callBody("review-no-prs"),
		s.reviewRunToken(func(c map[string]any) { c["fpr"] = []any{} }), s.reviewJobToken(), s.job)
	if resp.StatusCode == StatusUnverified {
		t.Fatalf("a read-only run with no pull request was refused as unverified: %s", body)
	}
}

// TestReviewMintServesTheReadOnlySetForTheRunsRepository is C3.9b's red step:
// the mint admits the review class and serves it CSR1's read-only set, where
// before this task the class was refused this route whole.
//
// The caller here is otherwise perfectly good: its two identities are whole,
// the pairing admits it, and the bundle holds the App key a mint is issued
// from — so the class decides the SET it is served and the pairing decides the
// repository. What it must NEVER be served is github.RunTokenPermissions, the
// WRITE set of the very repository the review is about: the review job mounts
// no repository and holds no installation token of its own (O1), and this
// endpoint is where that would be undone.
//
// The fixture's table holds a second repository (reviewMintSvc), so the
// repository this mint is scoped to is a name the answer can be wrong about
// rather than the table's only row: the run identity's own repository is
// asserted here, and TestReviewMintIsScopedToTheRunIdentitysRepository asks the
// same question of the table's other row.
func TestReviewMintServesTheReadOnlySetForTheRunsRepository(t *testing.T) {
	s, gh := reviewMintSvc(t)
	resp, body := s.mintTokens(t, mintBody(testAppID), s.reviewRunToken(), s.reviewJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the review caller was answered %d, want 200: %s", resp.StatusCode, body)
	}
	ans := mintAnswer(t, body)
	if ans.Token != gh.token || !ans.ExpiresAt.Equal(ghExpiry) {
		t.Errorf("the answer = %+v, want the fake's token expiring %s", ans, ghExpiry)
	}
	// The repository the token is FOR is the pairing's (D1066, D893 (c)): the
	// caller has no field to name one in, and the answer's own field is what
	// tells the run which repository its token reaches.
	if ans.Repository != testRepo {
		t.Errorf("the answer's repository is %q, want the run identity's own %q", ans.Repository, testRepo)
	}
	lookup, mint := gh.both(t)
	if want := "/repos/" + testRepoPath + "/installation"; lookup.path != want {
		t.Errorf("the installation lookup was %s, want the run identity's own repository", lookup.path)
	}
	var sent struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatalf("the mint's body is not the JSON this test reads: %v (%s)", err, mint.body)
	}
	if maps.Equal(sent.Permissions, github.RunTokenPermissions()) {
		t.Errorf("the review's mint asked GitHub for the run's own set %v: that is the push and the pull request the reviewing run must not be able to make, and D883 exists to remove exactly this exposure", sent.Permissions)
	}
	if want := github.ReviewTokenPermissions(); !maps.Equal(sent.Permissions, want) {
		t.Errorf("the review's mint asked GitHub for %v, want CSR1's read-only set %v", sent.Permissions, want)
	}
	// The table holds a second repository, so "aurora" is the row the run
	// identity resolved to and not the only name the lookup could have answered.
	if len(sent.Repositories) != 1 || sent.Repositories[0] != "aurora" {
		t.Errorf("the mint asked for repositories %v, want the run identity's own alone", sent.Repositories)
	}
	// One line per act, the mint's own purpose, the App key's name and no
	// value: the issuance a review run's token is (C1.13, D1065).
	lines := mintAuditLines(t, s)
	if len(lines) != 1 {
		t.Fatalf("the review's mint wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
	}
	for field, want := range map[string]any{
		"purpose":    PurposeMint,
		"credential": config.GitHubAppKeySecret,
		"status":     StatusOK,
		"run":        s.run,
		"repository": s.slug,
		"caller":     testReviewSA,
		"tier":       "",
	} {
		if got := lines[0][field]; got != want {
			t.Errorf("the line records %s = %v, want %q", field, got, want)
		}
	}
}

// TestReviewMintIsScopedToTheRunIdentitysRepository: a review caller's token is
// minted for the repository its RUN IDENTITY claims (frp, T8) — and the fixture
// admits a second repository too, so the same call is made for each in turn and
// each answer must name the one the caller's run claims.
//
// This is the test the fixture's second admission exists for. With one
// repository the mint in TestReviewMintServesTheReadOnlySetForTheRunsRepository
// could not have been seen resolving the wrong one: the repository it read and
// the repository it should have read were the same. Here the two are asked for
// in turn, and a mint that answered the other repository names it in the answer,
// in the installation lookup and in the scope GitHub is asked to mint within.
//
// The account is admitted to both repositories — the fixture's shared node
// offers it both and each repository's own node names it — so the repository is
// decided by the run identity and by nothing the caller sent, which is the
// property the mint's whole shape rests on: MintRequest has one field and no
// repository in it.
func TestReviewMintIsScopedToTheRunIdentitysRepository(t *testing.T) {
	for _, tc := range []struct {
		name      string
		repoPath  string
		canonical string
		minted    string
	}{
		{"the fixture's own repository", testRepoPath, testRepo, "aurora"},
		{"the other admitted repository", testOtherRepoPath, testOtherRepo, "borealis"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gh := reviewMintSvc(t)
			slug := testSlug(t, tc.repoPath)
			// The fixture's admissions hold a node for the repository its own run
			// is of; the other one gets a node naming the same account, so the two
			// calls differ in nothing but the repository the run identity claims.
			run := s.reviewRunToken(func(c map[string]any) {
				c["fs"] = slug
				c["frp"] = tc.canonical
				c["sub"] = "r~" + slug + "~" + s.run
				c["user_id"] = c["sub"]
			})
			resp, body := s.mintTokens(t, mintBody(testAppID), run, s.reviewJobToken(), s.job)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
			}
			if ans := mintAnswer(t, body); ans.Repository != tc.canonical {
				t.Errorf("the answer's repository is %q, want the run identity's own %q", ans.Repository, tc.canonical)
			}
			lookup, mint := gh.both(t)
			if want := "/repos/" + tc.repoPath + "/installation"; lookup.path != want {
				t.Errorf("the installation lookup was %s, want the run identity's own repository %s", lookup.path, want)
			}
			var sent struct {
				Repositories []string `json:"repositories"`
			}
			if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
				t.Fatalf("the mint's body is not the JSON this test reads: %v (%s)", err, mint.body)
			}
			if want := []string{tc.minted}; !slices.Equal(sent.Repositories, want) {
				t.Errorf("the mint asked GitHub for repositories %v, want the run identity's own %v alone", sent.Repositories, want)
			}
			// The line names the run's own slug and never the canonical name, as
			// every mint line does (C1.13): the two spellings are different
			// strings and the line carries the one the run's record is keyed by.
			if lines := mintAuditLines(t, s); len(lines) != 1 || lines[0]["repository"] != slug {
				t.Errorf("the mint's audit line = %v, want exactly one naming the run's own slug %q", lines, slug)
			}
		})
	}
}

// TestReviewMintRefusesARunIdentityWithABranch: a coding run launched into the
// review job is refused at the mint and never downgraded to a review, because
// the identity it carries is a different act — it means to push — and answering
// it as a review would serve it the read-only set.
//
// The refusal is the corresponding one of the mint's two decisions (D1065): the
// endpoint stops, at last, refusing the class outright, and what is left in
// front of it is the pairing — the claim rule included — so the sentence the
// caller gets is the claim rule's own, naming the claim that failed.
func TestReviewMintRefusesARunIdentityWithABranch(t *testing.T) {
	s, gh := reviewMintSvc(t)
	fb := "fugaro/" + s.run
	run := s.reviewRunToken(func(c map[string]any) { c["fb"] = fb })
	resp, body := s.mintTokens(t, mintBody(testAppID), run, s.reviewJobToken(), s.job)
	if resp.StatusCode != StatusUnverified {
		t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
	}
	got := refusal(t, resp.StatusCode, body)
	if got.Error != ErrorUnverifiedRunIdentity {
		t.Errorf("the refusal is %q, want %q", got.Error, ErrorUnverifiedRunIdentity)
	}
	if !strings.Contains(got.Message, "branch") {
		t.Errorf("the refusal is %q, want the claim rule's own sentence: a caller refused for its shape has to be told which claim failed", got.Message)
	}
	if strings.Contains(got.Message, fb) {
		t.Errorf("the refusal %q echoes the branch: an fb is caller text", got.Message)
	}
	if n := gh.count(); n != 0 {
		t.Errorf("GitHub saw %d requests, want none: no installation token was asked for", n)
	}
	if n := s.src.readCount(); n != 0 {
		t.Errorf("the bundle was read %d times, want none: the claim rule comes before it", n)
	}
	if lines := mintAuditLines(t, s); len(lines) != 1 {
		t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
	}

	// The chooser asks the same rule, and it has to: it is the function that
	// picks the set, and the class alone does not carry the shape. What it must
	// never do is answer a review-class identity the run's write set, and what
	// it must never do either is serve the run's set by default to a class this
	// service does not mint for. Through the HTTP path above neither is
	// reachable — the pairing refuses first — so the calls below are the
	// chooser itself. A shared coding caller is NOT one of those classes (B5.1):
	// it is served the run's own set, and the test that holds that is
	// TestSharedCodingCallerServedForAProfileRepository.
	shape, err := s.verify(run, s.reviewJobToken(), s.job)
	if err != nil {
		t.Fatalf("the fixture's own identity is not one Verify answers: %v", err)
	}
	for _, tc := range []struct {
		name   string
		id     Identity
		review bool
	}{
		{"a review identity carrying a branch", shape, true},
		{"a class this service does not mint for", Identity{Slug: s.slug, Run: s.run, JobAccount: testSharedSA}, false},
	} {
		// The claim set is the one the release behind's identity carries
		// (identityScope): the chooser reads its purpose from there, which is
		// what tells this identity's class from its run's purpose.
		scope := s.server.identityScope(tc.id)
		if tc.review {
			scope.Purpose = identitywire.PurposeReview
		}
		perms, err := mintPermissions(tc.id, scope)
		if err == nil {
			t.Errorf("mintPermissions served the set %v to %s", perms, tc.name)
			continue
		}
		if !errors.Is(err, ErrUnverified) {
			t.Errorf("the refusal for %s is %v, want an ErrUnverified", tc.name, err)
		}
		if perms != nil {
			t.Errorf("the refusal for %s carried a set: %v", tc.name, perms)
		}
	}
}

// TestReadOnlyMintServesTheReadOnlySetToARunWithNoPullRequests: a diagnosis or
// an artifact run pushes nothing and reviews no pull request, so its fpr is
// present and empty. It is served the read-only set and never the write set:
// the claim rule refuses a branch, and the pull request is not what makes a
// run read-only.
func TestReadOnlyMintServesTheReadOnlySetToARunWithNoPullRequests(t *testing.T) {
	s, gh := reviewMintSvc(t)
	resp, body := s.mintTokens(t, mintBody(testAppID),
		s.reviewRunToken(func(c map[string]any) { c["fpr"] = []any{} }), s.reviewJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want 200: %s", resp.StatusCode, body)
	}
	_, mint := gh.both(t)
	var sent struct {
		Permissions map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatalf("the mint's body is not the JSON this test reads: %v (%s)", err, mint.body)
	}
	if !maps.Equal(sent.Permissions, github.ReviewTokenPermissions()) {
		t.Errorf("the mint asked for %v, want the read-only set %v", sent.Permissions, github.ReviewTokenPermissions())
	}
}

// TestReviewClaimGetsReadOnly: the permission set a mint is issued with is the
// run's CLAIM SET's purpose and not the class of the account it claims from
// (F6, D1065 as this task amends it). A review is a run launched on an ordinary
// job whose identity says `review` (spec item 7), so it is the purpose that has
// to decide — and the class is what bounds the answer, in both directions.
//
// The first half is the whole point: a run of a per-repository job — the
// account an ordinary coding run claims from, which the pairing honours by the
// comparison it always made — whose claim set says `review` is served CSR1's
// read-only set. Before this task the class decided, so this run got the write
// set of the repository it is reviewing, which is the one reach O1 exists to
// keep a review from holding. The set is read off the bytes the service sent
// GitHub and compared against BOTH sets, because a comparison of one with
// itself would pass on the day the two spellings became one.
//
// The second half is the other direction: a review job's account — the one
// variant that exists to hold no write reach — whose claim set says `code` is
// refused rather than handed the run's write set. A coding run is not launched
// into the review job, and a claim of its own is not what earns the write set
// the class exists to not have.
func TestReviewClaimGetsReadOnly(t *testing.T) {
	run := github.RunTokenPermissions()
	if review := github.ReviewTokenPermissions(); maps.Equal(run, review) {
		t.Fatalf("the run's set and the review class's read-only set are the same map (%v): the two sets are what this test holds apart", run)
	}

	t.Run("a coding job's run whose claim set says review gets the read-only set", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		withClaims(t, testClaimSet(s.slug, func(sc *identitywire.RunScope) {
			sc.Purpose = identitywire.PurposeReview
		}))
		// The identity is shaped like a review's — it pushes nothing and names
		// a pull request — and it is a per-repository job's run, which is the
		// shape the class alone could not tell from a coding run's.
		ident := s.runToken(func(c map[string]any) { c["fpr"] = []any{7} })
		resp, body := s.mintTokens(t, mintBody(testAppID), ident, s.jobToken(), s.job)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the answer is %d, want 200: a claim set whose purpose is review is a review: %s", resp.StatusCode, body)
		}
		if ans := mintAnswer(t, body); ans.Repository != testRepo {
			t.Errorf("the answer's repository is %q, want the claim set's own %q", ans.Repository, testRepo)
		}
		_, mint := gh.both(t)
		var sent struct {
			Permissions map[string]string `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
			t.Fatalf("the mint's body is not the JSON this test reads: %v (%s)", err, mint.body)
		}
		if !maps.Equal(sent.Permissions, github.ReviewTokenPermissions()) {
			t.Errorf("the mint asked GitHub for %v, want the review claim set's read-only set %v", sent.Permissions, github.ReviewTokenPermissions())
		}
		if maps.Equal(sent.Permissions, github.RunTokenPermissions()) {
			t.Errorf("the mint asked GitHub for the run's write set %v: a review run holds the write reach O1 exists to keep from it", sent.Permissions)
		}
	})
}

// TestReviewMintRefusesBeforeReadingTheBundle: a review run is refused by the
// stop flag with the bundle unread — the switch is read before the one document
// that holds every credential — so a stopped service reads no key material at
// all.
func TestReviewMintRefusesBeforeReadingTheBundle(t *testing.T) {
	t.Run("the stop flag is answered with the bundle unread", func(t *testing.T) {
		s, gh := reviewMintSvc(t)
		s.kills.repos[s.slug] = true
		resp, body := s.mintTokens(t, mintBody(testAppID), s.reviewRunToken(), s.reviewJobToken(), s.job)
		if resp.StatusCode != StatusUnavailable {
			t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
		}
		got := refusal(t, resp.StatusCode, body)
		if got.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q", got.Error, ErrorStateUnavailable)
		}
		if n := gh.count(); n != 0 {
			t.Errorf("GitHub saw %d requests, want none: a stopped service mints nothing", n)
		}
		if n := s.src.readCount(); n != 0 {
			t.Errorf("the bundle was read %d times, want none: the switch is read before the one document that holds every credential", n)
		}
		if lines := mintAuditLines(t, s); len(lines) != 1 {
			t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
	})
}

// TestMintRefusalsAreAuditedAndCarryNoToken: every refusal this endpoint
// answers is recorded exactly once (C1.13) and hands out no token — the two
// properties the endpoint is held to whichever class called it, swept over the
// refusals C3.9b is about and over the ones it has to leave alone.
//
// The sweep is a table because the property is the same for all of them and
// what differs is only how the caller failed: the review class's two refusals
// on this route (the claim rule and the repository's admission), the repository
// class's binding refusal, and the endpoint's own refusal of a body it cannot
// read. Each is an answer the run halts on, so each one's line is the only
// record that the act was asked for at all.
func TestMintRefusalsAreAuditedAndCarryNoToken(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		errType string
		call    func(*testing.T) (*svc, *ghFake, *http.Response, []byte)
	}{
		{
			name:    "a review identity carrying a branch",
			status:  StatusUnverified,
			errType: ErrorUnverifiedRunIdentity,
			call: func(t *testing.T) (*svc, *ghFake, *http.Response, []byte) {
				s, gh := reviewMintSvc(t)
				resp, body := s.mintTokens(t, mintBody(testAppID),
					s.reviewRunToken(func(c map[string]any) { c["fb"] = "fugaro/" + s.run }), s.reviewJobToken(), s.job)
				return s, gh, resp, body
			},
		},
		{
			name:    "a body this contract cannot read",
			status:  StatusUnavailable,
			errType: ErrorStateUnavailable,
			call: func(t *testing.T) (*svc, *ghFake, *http.Response, []byte) {
				s, gh := reviewMintSvc(t)
				resp, body := s.mintTokens(t, mintBody("not-a-number"), s.reviewRunToken(), s.reviewJobToken(), s.job)
				return s, gh, resp, body
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gh, resp, body := tc.call(t)
			if resp.StatusCode != tc.status {
				t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, tc.status, body)
			}
			if got := refusal(t, resp.StatusCode, body); got.Error != tc.errType {
				t.Errorf("the refusal is %q, want %q", got.Error, tc.errType)
			}
			var ans MintResponse
			if err := decodeStrict(body, &ans); err == nil {
				t.Errorf("the refusal carries a mint's answer: %+v", ans)
			}
			for _, secret := range []string{gh.token, pemCore(t)} {
				if strings.Contains(string(body), secret) {
					t.Errorf("the refusal's body carries %q", secret)
				}
				if strings.Contains(s.audit.String(), secret) {
					t.Errorf("the refusal's audit line carries %q", secret)
				}
				if strings.Contains(s.logs.String(), secret) {
					t.Errorf("the refusal wrote %q to the service's log", secret)
				}
			}
			if n := gh.count(); n != 0 {
				t.Errorf("GitHub saw %d requests for a refused mint, want none", n)
			}
			if n := s.src.readCount(); n != 0 {
				t.Errorf("the bundle was read %d times, want none: every refusal above is answered before it", n)
			}
			lines := mintAuditLines(t, s)
			if len(lines) != 1 {
				t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
			}
			checkAuditShape(t, lines[0])
			for field, want := range map[string]any{
				"purpose":    PurposeMint,
				"credential": config.GitHubAppKeySecret,
				"status":     tc.errType,
				"run":        s.run,
				"tier":       "",
			} {
				if got := lines[0][field]; got != want {
					t.Errorf("the refusal's line records %s = %v, want %q", field, got, want)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// The coding half of the class (B5.1, D2078, F40, G21)
// ---------------------------------------------------------------------------

// sharedCodingProfile is the profile the fixture's shared project job is of:
// the name verifyJob answers beside the account, and the one the fixture's
// policy defines it under. It is a name and not a credential.
const sharedCodingProfile = testSharedProfile

// testPolicyDocOneProfile is the project's published policy with a profiles
// block: the profile named, serving github, bound to the fixture's repository
// and listing the accounts given — and, beside it, the default profile every
// policy must define, serving the same accounts so that a service reading the
// wrong one of the two is not caught by this fixture alone.
//
// B5.1's second binding is read out of this block and out of nothing else. The
// repositories a shared caller's row is bound to are the profile's own
// allow_repos (G21, the row the deployment hands the service), and the accounts
// its call may be served by are the ones its profile is deployed for — held
// against the repository's own admission and the project's (admittedAccounts).
// The block is written out rather than left out, because a policy that
// publishes no profile describes an installation that deploys no shared job at
// all.
func testPolicyDocOneProfile(name string, accounts ...string) string {
	quoted := make([]string, 0, len(accounts))
	for _, a := range accounts {
		quoted = append(quoted, `"`+a+`"`)
	}
	body := `{"provider": "github", "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
			"allow_repos": ["` + testRepo + `"],
			"claude_accounts": [` + strings.Join(quoted, ", ") + `]}`
	profiles := `"` + projectpolicy.DefaultProfileName + `": ` + body
	if name != projectpolicy.DefaultProfileName {
		profiles += `, "` + name + `": ` + body
	}
	return `{
		"version": 9,
		"budget": ` + testBudgetDoc + `,
		"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"],
		"accounts": {
			"default": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]},
			"` + testAccount + `": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]},
			"` + config.AnthropicKeyAccount + `": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]}
		},
		"profiles": {` + profiles + `},
		"credentials": {"fallback": "auto"}
	}`
}

// newSharedCodingSvc is the installation under test for the coding half of
// C3.9 (B5.1): the caller's verified email is a shared project job's account,
// the row binds it to one profile, and the published policy defines that
// profile — bound to the fixture's repository, serving the fixture's second
// account.
//
// The verifier's list and the pairing's table are the same row, because a
// deployment derives both from one place (SharedJobAccountsFor): the row
// carries the profile the class is answered with and the repositories the
// profile is bound to.
func newSharedCodingSvc(t *testing.T, extra ...func(*svc, *Config)) *svc {
	t.Helper()
	return newSvcWith(t, func(s *svc, cfg *Config) {
		pol := &fakePolicy{
			shared:      decodeTestPolicy(t, testPolicyDocOneProfile(sharedCodingProfile, testAccount)),
			sharedFound: true,
		}
		cfg.Policy, s.policy = pol, pol
		// The project's shared node admits the profile's one account to the
		// repository and nobody else: the admission is the account's own record
		// and the project's list (T2, R1), so a refusal below is the class's own
		// and not the admission's. The fixture's own per-repository node stays on
		// disk and is read by nothing.
		admitOnly(t, s, testRepo, testAccount)
		for _, m := range extra {
			m(s, cfg)
		}
	})
}

// sharedRunToken is the run identity of a run in the fixture's shared project
// job: a run of the fixture's repository, which is one the profile is bound to.
func (s *svc) sharedRunToken(mutate ...func(map[string]any)) string {
	return s.runToken(mutate...)
}

// sharedRunTokenOf is the same identity for ANOTHER repository: the slug claims
// of a run of that repository. It is how a test presents a shared caller whose
// run is outside the repositories the calling job's profile is bound to.
func (s *svc) sharedRunTokenOf(slug, canonical string) string {
	return s.runToken(
		func(c map[string]any) { c["fs"] = slug },
		func(c map[string]any) { c["frp"] = canonical },
		func(c map[string]any) { c["sub"] = "r~" + slug + "~" + s.run },
		func(c map[string]any) { c["user_id"] = "r~" + slug + "~" + s.run },
	)
}

// sharedJobToken is the caller's Google ID token as the shared project job's
// own service account: the account the class is decided from, and never the job
// name the call reports.
func (s *svc) sharedJobToken(mutate ...func(map[string]any)) string {
	return s.jobToken(append([]func(map[string]any){
		func(c map[string]any) { c["email"] = testSharedSA },
	}, mutate...)...)
}

// testPolicyDocProfileWiderThanTheProject is the project's policy with the
// project enrolled in ONE repository and the profiles naming one more: the
// state projectpolicy.ProfileAllowRepos warns about in its own sentence ("a
// profile's list may be wider than the project's spell for spell"), and the one
// a binding read off that accessor alone would let through.
//
// The accounts cover both, because a profile's list must be covered by each
// account it lists — that rule is about the token's reach and says nothing
// about the project's enrollment, which is the gate this document narrows.
func testPolicyDocProfileWiderThanTheProject() string {
	return testPolicyDocProfilesNameBoth(`["` + testRepo + `"]`)
}

// testPolicyDocTheProjectEnrollsBothRepositories is the same document with the
// project's own list as wide as the profiles': the state in which
// projectpolicy.Admits says yes to the second repository, so the only thing
// left that can refuse a shared caller for it is the row its job was deployed
// over (SharedJobAccountFor carries the list as it stood when the job was
// deployed, and nothing widens it when the published profile grows).
func testPolicyDocTheProjectEnrollsBothRepositories() string {
	return testPolicyDocProfilesNameBoth(`["` + testRepo + `", "` + testOtherRepo + `"]`)
}

// testPolicyDocProfilesNameBoth is the document the two policy tests are told
// apart by: both profiles list BOTH repositories, and the project's own
// allow_repos is the one axis the caller sets — one repository, or both.
func testPolicyDocProfilesNameBoth(project string) string {
	both := `["` + testRepo + `", "` + testOtherRepo + `"]`
	body := `{"provider": "github", "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
			"allow_repos": ` + both + `,
			"claude_accounts": ["` + testAccount + `"]}`
	profiles := `"` + projectpolicy.DefaultProfileName + `": ` + body
	if sharedCodingProfile != projectpolicy.DefaultProfileName {
		profiles += `, "` + sharedCodingProfile + `": ` + body
	}
	return `{
		"version": 9,
		"budget": ` + testBudgetDoc + `,
		"allow_repos": ` + project + `,
		"accounts": {
			"default": {"allow_repos": ` + both + `},
			"` + testAccount + `": {"allow_repos": ` + both + `}
		},
		"profiles": {` + profiles + `},
		"credentials": {"fallback": "auto"}
	}`
}

// TestSharedCodingCallerServedTheAccountTheRepositoryAdmits: a shared caller is
// served the account its repository's own node admits, intersected with the
// account's own allow-list and the project's — never one its calling job's
// profile happens to list. A profile is CPU and memory and nothing else
// (docs/job-model/spec.md, model 1), and its claude_accounts stopped being an
// input to admission on 2026-12-06.
//
// The fixture is built to tell the two legs apart: the repository's node admits
// the fixture's second Claude account, and the profile serves the project's key
// alone (the axis's other spelling). The answer is that account, because the
// profile's list is read and ignored; a service that still narrowed by it would
// answer with the key, which is the one credential this repository never
// admitted.
func TestSharedCodingCallerServedTheAccountTheRepositoryAdmits(t *testing.T) {
	s := newSharedCodingSvc(t, func(s *svc, cfg *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocOneProfile(sharedCodingProfile, config.AnthropicKeyAccount))
		admitOnly(t, s, testRepo, testAccount)
	})
	resp, body := s.callTokens(t, callBody("shared-profile-accounts"), s.sharedRunToken(), s.sharedJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d, want the upstream's 200: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testAccount {
		t.Errorf("%s = %q, want the account the repository's node admits %q: the profile's claude_accounts is read and ignored", HeaderCredential, got, testAccount)
	}
	if got := resp.Header.Get(HeaderTier); got != TierA {
		t.Errorf("%s = %q, want %q", HeaderTier, got, TierA)
	}
	if n := s.up.Count(); n != 1 {
		t.Fatalf("the upstream saw %d requests, want 1", n)
	}
	req := s.up.Seen()[0]
	if auth := req.Header.Get("Authorization"); !strings.Contains(auth, fakeCred(t, testAccount)) {
		t.Errorf("the call carried %q, want the admitted account's own token", auth)
	}
	if got := req.Header.Get("x-api-key"); got != "" {
		t.Errorf("the call carried the project's key %q, want none: this repository admits no such credential", got)
	}
}

// TestPairReviewRunResolvesTheSignedRepositoryClaim: a profile-job run's
// repository is its run identity's own signed name, and an identity that
// carries none resolves to nothing.
func TestPairReviewRunResolvesTheSignedRepositoryClaim(t *testing.T) {
	s := newReviewSvc(t)
	got, err := s.server.pairProfileJob(Identity{Slug: s.slug, Repo: testRepo})
	if err != nil || got != testRepo {
		t.Fatalf("pairProfileJob = %q, %v, want %q", got, err, testRepo)
	}
	if got, err := s.server.pairProfileJob(Identity{Slug: s.slug}); !errors.Is(err, ErrUnverified) {
		t.Fatalf("pairProfileJob with no repository claim = %q, %v, want ErrUnverified", got, err)
	}
}
