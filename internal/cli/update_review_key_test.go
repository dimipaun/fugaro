package cli

//fugaro:labels creds, update

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/initflow"
)

func reviewKeyRig(t *testing.T) *gitCopyRig {
	t.Helper()
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	h.sm.AllowAccess()
	return h
}

// An installation without the key converges in one update; a second writes
// nothing and keeps the value.
func TestUpdateGeneratesTheReviewSigningKey(t *testing.T) {
	h := reviewKeyRig(t)
	ctx := context.Background()
	stage := reviewKeyStage{newCredentialsCopyStage(h.eng)}
	name := config.ReviewSigningKeySecret(config.DefaultClaudeAccount)

	k, err := reviewKeyRead(ctx, h.eng)
	if err != nil || k == nil || k.name != name {
		t.Fatalf("owed = %+v, %v; want %s", k, err, name)
	}
	if st, err := stage.Check(ctx); err != nil || st.State != initflow.Todo {
		t.Fatalf("check = %+v, %v", st, err)
	}
	if oc, err := stage.Apply(ctx, initflow.Env{Yes: true}); err != nil || !oc.Changed {
		t.Fatalf("apply = %+v, %v", oc, err)
	}
	b, err := credsvc.ParseBundle(h.sm.Latest(h.bundle))
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := b.ReviewSigningKey(config.DefaultClaudeAccount, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.out.String(), hex.EncodeToString(key)) {
		t.Error("the key was printed")
	}
	adds := h.adds()
	if k, err := reviewKeyRead(ctx, h.eng); err != nil || k != nil {
		t.Fatalf("a held key is owed again: %+v, %v", k, err)
	}
	if _, err := stage.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatal(err)
	}
	after, err := credsvc.ParseBundle(h.sm.Latest(h.bundle))
	if err != nil {
		t.Fatal(err)
	}
	if _, again, _ := after.ReviewSigningKey(config.DefaultClaudeAccount, false); string(again) != string(key) {
		t.Errorf("the key changed (%d writes since)", h.adds()-adds)
	}
}

func TestUpdateReviewKeySkipsAgentSession(t *testing.T) {
	h := reviewKeyRig(t)
	noTerminal(t)
	t.Setenv(agentMarkers[0], "1")
	before := len(h.sm.Accessed())

	_, err := reviewKeyRead(context.Background(), h.eng)
	if skip, ok := copySkipOf(err); !ok || !skip.undone {
		t.Fatalf("got %v, want an undone skip", err)
	}
	if len(h.sm.Accessed()) != before {
		t.Error("a session read the bundle")
	}
}

func TestDoctorNamesAMissingReviewSigningKey(t *testing.T) {
	h := reviewKeyRig(t)
	cs := doctorAccountBundleChecks(context.Background(), h.eng.lc, nil, false)
	i := slices.IndexFunc(cs, func(c doctorCheck) bool { return c.ID == doctorReviewSigningMissingID })
	if i < 0 || !strings.Contains(cs[i].Fix, "update") {
		t.Fatalf("checks = %+v, want the missing key and the update", cs)
	}
}

func TestUpdateReviewKeySkipsNonOwner(t *testing.T) {
	h := reviewKeyRig(t)
	h.sm.SetHeldPermissions(h.bundle)
	adds := h.adds()

	_, err := reviewKeyRead(context.Background(), h.eng)
	if skip, ok := copySkipOf(err); !ok || !skip.undone || !strings.Contains(skip.reason, "project owner") {
		t.Fatalf("got %v, want an undone skip naming the owner", err)
	}
	if _, err := (reviewKeyStage{newCredentialsCopyStage(h.eng)}).Apply(context.Background(), initflow.Env{Yes: true}); err != nil {
		t.Fatal(err)
	}
	if h.adds() != adds {
		t.Errorf("a non-owner wrote %d bundle version(s)", h.adds()-adds)
	}
}

// The key is named in the summary the screen shows, not only in the detail,
// also when the copy stage changed something of its own.
func TestWithReviewKeyNamesTheKeyInTheSummary(t *testing.T) {
	const done = "generated the review-signing key for account default"
	for _, c := range []struct {
		in   initflow.Outcome
		want string
	}{
		{initflow.Outcome{Detail: "No changes"}, done},
		{initflow.Outcome{Changed: true, Detail: "copied 1 key", Summary: "1 key copied"}, done + ", 1 key copied"},
		{initflow.Outcome{Changed: true, Detail: "copied 1 key"}, done},
	} {
		if got := withReviewKey(c.in, done); !got.Changed || got.Summary != c.want || !strings.HasPrefix(got.Detail, done) {
			t.Errorf("withReviewKey(%+v) = %+v, want summary %q", c.in, got, c.want)
		}
	}
}
