package runner_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// pausedNoPR leaves the first run suspended in implement with its branch
// pushed and no pull request on the provider, as a run paused before opening
// one leaves it.
func pausedNoPR(t *testing.T, h *fuHarness) {
	t.Helper()
	paused(t, h, "implement")
	forgetPRs(t, h, true)
	prev := runstore.Open(h.bucket, repoSlug, runID)
	rec, err := prev.ReadRecord(context.Background())
	if err != nil || rec == nil {
		t.Fatalf("reading the paused record: %v", err)
	}
	rec.PR = nil
	if err := prev.WriteRecord(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
}

// forgetPRs clears the provider's call log, and its pull requests when prs is
// set, in the file the provider reloads on every call.
func forgetPRs(t *testing.T, h *fuHarness, prs bool) {
	t.Helper()
	st, err := fake.Load(h.statePath)
	if err != nil {
		t.Fatal(err)
	}
	st.Calls = nil
	if prs {
		st.PRs = nil
	}
	h.provider.State = st
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.statePath, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func noPRResumeTask(t *testing.T, h *fuHarness) {
	spec := resumeTask(h, "Carry the change on")
	spec.PR = 0
	h.followUpSpec(t, spec)
}

// TestResumeNoPROpensItAtFirstPush: the run continues the branch from the
// checkpoint and its finalize push opens the pull request, once.
func TestResumeNoPROpensItAtFirstPush(t *testing.T) {
	h := followUpHarness(t, "", nil)
	pausedNoPR(t, h)
	noPRResumeTask(t, h)
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	mustReady(t, rec, err)
	if rec.PR == nil || rec.PR.Number == 0 || rec.FollowUp == nil || rec.FollowUp.PR != rec.PR.Number {
		t.Fatalf("record = pr %+v, follow_up %+v; want the opened pull request on both", rec.PR, rec.FollowUp)
	}
	st := h.provider.Snapshot()
	if len(st.PRs) != 1 || st.PRs[0].Spec.Branch != "fugaro/"+runID || st.PRs[0].Spec.Title == "" {
		t.Fatalf("provider holds %+v; want one pull request on fugaro/%s", st.PRs, runID)
	}
	var creates int
	for _, c := range st.Calls {
		if c.Op == "EnsurePR" {
			creates++
		}
		if c.Op == "PullRequest" && c.PR == 0 {
			t.Fatalf("the provider was asked for pull request 0")
		}
	}
	if creates != 1 {
		t.Fatalf("EnsurePR called %d times; want once", creates)
	}
}

// TestResumeNoPRStartsOnTheCheckpoint: a branch that moved since the pause
// ends the run at bootstrap, before any stage, as a resume with a pull request
// does.
func TestResumeNoPRStartsOnTheCheckpoint(t *testing.T) {
	h := followUpHarness(t, "", nil)
	pausedNoPR(t, h)
	h.pushForeign(t)
	noPRResumeTask(t, h)
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, "work in progress it pushed") {
		t.Fatalf("status %q reason %q err %v; want the checkpoint refusal", rec.Status, rec.Reason, err)
	}
	if n := len(h.agent.calls); n != 0 {
		t.Fatalf("%d agent calls on a branch that is not the checkpoint", n)
	}
}

// TestResumeNoPRKeepsCheckpointsOff: no pull request and no commit of the
// run's reaches the provider or origin before finalize.
func TestResumeNoPRKeepsCheckpointsOff(t *testing.T) {
	h := followUpHarness(t, "", nil)
	pausedNoPR(t, h)
	noPRResumeTask(t, h)
	var seen int
	inReview := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		seen = len(h.provider.Snapshot().PRs)
		return review("ship", 0)(t, ctx, req)
	}
	rec, err := h.run(t, implement("resumed"), inReview)
	mustReady(t, rec, err)
	if seen != 0 {
		t.Fatalf("%d pull requests existed between the stages; checkpoints and the early draft stay off", seen)
	}
}

// TestResumeWithPRUnchanged: a resume with a pull request updates it and opens
// no other.
func TestResumeWithPRUnchanged(t *testing.T) {
	h := followUpHarness(t, "", nil)
	paused(t, h, "implement")
	forgetPRs(t, h, false) // the first run's own calls are not the resume's
	h.followUpSpec(t, resumeTask(h, "Carry the change on"))
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	mustReady(t, rec, err)
	if rec.PR == nil || rec.PR.Number != 1 || rec.FollowUp.PR != 1 {
		t.Fatalf("record = pr %+v, follow_up %+v; want pull request 1", rec.PR, rec.FollowUp)
	}
	st := h.provider.Snapshot()
	if len(st.PRs) != 1 {
		t.Fatalf("provider holds %d pull requests; want 1", len(st.PRs))
	}
	var updated bool
	for _, c := range st.Calls {
		if c.Op == "EnsurePR" && c.PR == 1 {
			updated = true
		}
	}
	if !updated {
		t.Fatalf("EnsurePR was not called for pull request 1: %+v", st.Calls)
	}
}

// TestResumeNoPRNeverOverwritesAForeignPush: someone rewinds the branch while
// the run works, and the run's push is refused rather than forced.
func TestResumeNoPRNeverOverwritesAForeignPush(t *testing.T) {
	h := followUpHarness(t, "", nil)
	pausedNoPR(t, h)
	noPRResumeTask(t, h)
	var theirs string
	// A rewind to an older commit of the run's own history: only a push that
	// leases on the checkpoint refuses it (a plain run-tip check calls it ours).
	rewind := func(t *testing.T, req agent.Request) {
		other := filepath.Join(t.TempDir(), "other")
		testutil.Git(t, filepath.Dir(other), "clone", "--quiet", "--branch", "fugaro/"+runID, h.remote, other)
		testutil.Git(t, other, "reset", "--quiet", "--hard", "HEAD~1")
		testutil.Git(t, other, "push", "--quiet", "-f", "origin", "HEAD:refs/heads/fugaro/"+runID)
		theirs = testutil.Git(t, other, "rev-parse", "HEAD")
	}
	rec, err := h.run(t, then(implement("resumed"), rewind), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeNone || !strings.Contains(rec.Reason, "someone pushed to fugaro/"+runID) {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if h.remoteTip(t) != theirs {
		t.Fatal("their commit was overwritten")
	}
	if st := h.provider.Snapshot(); len(st.PRs) != 0 || rec.PR != nil {
		t.Fatalf("a pull request was opened: provider %+v, record %+v", st.PRs, rec.PR)
	}
}

// TestResumeNoPRCreateFailingAfterThePush: the branch is pushed and opening
// the pull request fails; the run ends infra_error with its report stored,
// posts nothing and records no pull request.
func TestResumeNoPRCreateFailingAfterThePush(t *testing.T) {
	h := followUpHarness(t, "", func(h *harness) { h.deps.RetryDelay = time.Millisecond })
	pausedNoPR(t, h)
	noPRResumeTask(t, h)
	h.provider.FailEnsure = 100
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	if err == nil || rec.Status != runstore.StatusInfraError {
		t.Fatalf("rec = %+v, err = %v; want infra_error", rec, err)
	}
	if rec.PR != nil || (rec.FollowUp != nil && rec.FollowUp.PR != 0) {
		t.Fatalf("record = pr %+v, follow_up %+v; want no pull request", rec.PR, rec.FollowUp)
	}
	st := h.provider.Snapshot()
	for _, c := range st.Calls {
		if c.Op == "Comment" {
			t.Fatalf("a comment was posted with no pull request: %+v", c)
		}
	}
	if _, err := h.bucket.ReadAll(context.Background(), h.store.Prefix()+"report.md"); err != nil {
		t.Fatalf("the report was not stored: %v", err)
	}
}

// TestResumeNoPRRefusesATaskThatDropsTheRecordsPR: a task with no pr for a
// pause that opened one would open a second pull request.
func TestResumeNoPRRefusesATaskThatDropsTheRecordsPR(t *testing.T) {
	h := followUpHarness(t, "", nil)
	paused(t, h, "implement")
	noPRResumeTask(t, h)
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, "fugaro resume") {
		t.Fatalf("status %q reason %q err %v; want the dropped-PR refusal", rec.Status, rec.Reason, err)
	}
	if n := len(h.agent.calls); n != 0 {
		t.Fatalf("%d agent calls after the refusal", n)
	}
}

// TestResumeNoPRKeepsTheDraftFallback: on a host with no drafts the opened
// pull request is a title-marked draft and the record says so.
func TestResumeNoPRKeepsTheDraftFallback(t *testing.T) {
	h := followUpHarness(t, "", nil)
	pausedNoPR(t, h)
	h.provider.NoDrafts = true
	noPRResumeTask(t, h)
	rec, err := h.run(t, implement("resumed"), review("changes", 1), fixVerified, review("changes", 1))
	if err != nil || rec.Outcome != runstore.OutcomeDraft || !rec.DraftFallback {
		t.Fatalf("rec = %+v, err = %v; want a draft", rec, err)
	}
}

// TestResumeOnAPublicRepository: a resume reads no comments, so
// followup.allow_public does not gate it.
func TestResumeOnAPublicRepository(t *testing.T) {
	h := followUpHarness(t, "", nil)
	paused(t, h, "implement")
	h.editState(t, func(st *fake.State) { st.Public = true })
	h.followUpSpec(t, resumeTask(h, "Carry the change on"))
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	mustReady(t, rec, err)
}
