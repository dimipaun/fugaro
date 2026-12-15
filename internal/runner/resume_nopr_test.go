package runner_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// pausedNoPR leaves the first run suspended in implement with its branch
// pushed and no pull request on the provider, as a run paused before opening
// one leaves it.
func pausedNoPR(t *testing.T, h *fuHarness) {
	t.Helper()
	paused(t, h, "implement")
	st, err := fake.Load(h.statePath)
	if err != nil {
		t.Fatal(err)
	}
	st.PRs, st.Calls = nil, nil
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
	h.followUpSpec(t, resumeTask(h, "Carry the change on"))
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	mustReady(t, rec, err)
	if rec.PR == nil || rec.PR.Number != 1 || rec.FollowUp.PR != 1 {
		t.Fatalf("record = pr %+v, follow_up %+v; want pull request 1", rec.PR, rec.FollowUp)
	}
	if st := h.provider.Snapshot(); len(st.PRs) != 1 {
		t.Fatalf("provider holds %d pull requests; want 1", len(st.PRs))
	}
}
