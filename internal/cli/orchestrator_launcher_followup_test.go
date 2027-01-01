package cli

//fugaro:labels orchestrator

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/task"
)

// boundFollowUp is a follow-up intent's spec on the pull request of rootID, and
// the task a launcher stored for it.
func boundFollowUp() (orchestrator.Spec, *task.Spec) {
	spec := residentFieldSpec()
	spec.PR = 7
	ts := residentTaskOf(spec, "dana@example.com")
	ts.Branch, ts.PR, ts.PreviousRun, ts.Ref = "fugaro/"+rootID, 7, rootID, "main"
	return spec, ts
}

func TestResidentFenceAdmitsBoundFollowUp(t *testing.T) {
	f := newLauncherFixture(t)
	ctx := context.Background()
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	spec, ts := boundFollowUp()
	seedTaskRun(t, f.cloudFixture, fuID, ts)
	p := residentPass{launch: f.resident(t), state: orchestrator.State{Intents: []orchestrator.Intent{{ID: spec.ItemID + ":1", RunID: fuID, PR: 7}}}}
	req := orchestrator.FollowUpRequest{RunID: fuID, Spec: spec}

	// The item launch never admits it: a follow-up is no fallback of Launch.
	if _, err := p.Launch(ctx, spec, fuID); err == nil || !strings.Contains(err.Error(), "does not follow up") {
		t.Fatalf("Launch: %v", err)
	}
	// Twice: the second finds the run started, holding the lock it took.
	for range 2 {
		if err := p.LaunchFollowUp(ctx, req); err != nil {
			t.Fatal(err)
		}
		holdBranch(t, f, fuID)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

func TestResidentFenceFollowUpRefusedByResolve(t *testing.T) {
	f := newLauncherFixture(t)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	spec, ts := boundFollowUp()
	seedTaskRun(t, f.cloudFixture, fuID, ts)
	holdBranch(t, f, wallRunIDAt(0, "000100", "bbbb"))
	err := f.resident(t).LaunchFollowUp(context.Background(), orchestrator.FollowUpRequest{RunID: fuID, Spec: spec})
	if err == nil || !strings.Contains(err.Error(), "branch busy") || len(f.run.Executions()) != 0 {
		t.Fatalf("err = %v", err)
	}
}

func wantFollowUpFenced(t *testing.T, want string, change func(*orchestrator.Spec, *task.Spec)) {
	t.Helper()
	spec, ts := boundFollowUp()
	ts.RunID, ts.Repo = fuID, spec.Repo
	chain := &prChain{Branch: "fugaro/" + rootID, Ref: "main"}
	chain.Previous.RunID = rootID
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", chain); err != nil {
		t.Fatal(err)
	}
	change(&spec, ts)
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", chain); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestResidentFenceRefusesOtherBranch(t *testing.T) {
	wantFollowUpFenced(t, "does not follow up", func(_ *orchestrator.Spec, ts *task.Spec) { ts.Branch = "fugaro/" + fuID })
	wantFollowUpFenced(t, "does not follow up", func(_ *orchestrator.Spec, ts *task.Spec) { ts.PreviousRun = fuID })
	wantFollowUpFenced(t, "does not follow up", func(_ *orchestrator.Spec, ts *task.Spec) { ts.PreviousRunNewest = true })
}

func TestResidentFenceRefusesOtherPR(t *testing.T) {
	wantFollowUpFenced(t, "does not follow up", func(_ *orchestrator.Spec, ts *task.Spec) { ts.PR = 8 })
	wantFollowUpFenced(t, "does not follow up", func(_ *orchestrator.Spec, ts *task.Spec) { ts.Branch, ts.PR, ts.PreviousRun = "", 0, "" })
}

func TestResidentFenceRefusesFollowUpWithoutIntent(t *testing.T) {
	wantFollowUpFenced(t, "the pull request of a follow-up", func(s *orchestrator.Spec, _ *task.Spec) { s.PR = 0 })
	// The fields R9 leaves out stay refused on a follow-up.
	wantFollowUpFenced(t, "compression", func(_ *orchestrator.Spec, ts *task.Spec) { ts.CompressionOff = true })
	wantFollowUpFenced(t, "a release bump", func(_ *orchestrator.Spec, ts *task.Spec) {
		ts.ReleaseBump = []task.ReleaseBump{{Name: "sdk"}}
	})
}

// A follow-up carries the critical level of its chain, and no other.
func TestResidentFenceComparesTheRigor(t *testing.T) {
	wantFollowUpFenced(t, "a requested rigor mode", func(_ *orchestrator.Spec, ts *task.Spec) { ts.Rigor = rigor.Critical })
	spec, ts := boundFollowUp()
	ts.RunID, ts.Repo, ts.Rigor = fuID, spec.Repo, rigor.Critical
	chain := &prChain{Branch: "fugaro/" + rootID, Ref: "main", Rigor: rigor.Critical}
	chain.Previous.RunID = rootID
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", chain); err != nil {
		t.Error(err)
	}
	ts.Rigor = rigor.POC
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", chain); err == nil {
		t.Error("a lower level than the chain's passes")
	}
}

func TestResidentFenceComparesReleaseBump(t *testing.T) {
	bumped := func(spec *orchestrator.Spec, ts *task.Spec) {
		spec.ReleaseBump = []orchestrator.ReleaseBump{{Name: "sdk"}}
		ts.ReleaseBump = []task.ReleaseBump{{Name: "sdk"}}
	}
	spec, ts := boundFollowUp()
	ts.RunID, ts.Repo = fuID, spec.Repo
	bumped(&spec, ts)
	chain := &prChain{Branch: "fugaro/" + rootID, Ref: "main"}
	chain.Previous.RunID = rootID
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", chain); err != nil {
		t.Fatal(err)
	}
	for _, names := range [][]task.ReleaseBump{nil, {{Name: "other"}}} {
		wantFollowUpFenced(t, "release bump", func(s *orchestrator.Spec, ts *task.Spec) {
			bumped(s, ts)
			ts.ReleaseBump = names
		})
	}
}

func TestResidentFenceRefusesOtherRef(t *testing.T) {
	wantFollowUpFenced(t, "does not follow up", func(_ *orchestrator.Spec, ts *task.Spec) { ts.Ref = "other" })
	wantFollowUpFenced(t, "does not follow up", func(_ *orchestrator.Spec, ts *task.Spec) { ts.BaseBranch = "other" })
}

// The stored run is left out of its own chain: claimed and not yet launched it
// would read as still launching.
func TestResidentFollowUpExcludesItsOwnRun(t *testing.T) {
	f := newLauncherFixture(t)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	spec, ts := boundFollowUp()
	id := wallRunIDAt(0, "000100", "cccc")
	seedTaskRun(t, f.cloudFixture, id, ts)
	if ok, _, err := f.runStore(t, id).Claim(context.Background(), "another launcher", time.Now()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// The launch itself waits on that claim, so it is not waited out here.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := f.resident(t).LaunchFollowUp(ctx, orchestrator.FollowUpRequest{RunID: id, Spec: spec})
	if err != nil && strings.Contains(err.Error(), "still launching") {
		t.Fatalf("err = %v", err)
	}
}

func TestResidentFollowUpRefusesNoPR(t *testing.T) {
	f := newLauncherFixture(t)
	spec, ts := boundFollowUp()
	seedTaskRun(t, f.cloudFixture, fuID, ts)
	spec.PR = 0
	err := f.resident(t).LaunchFollowUp(context.Background(), orchestrator.FollowUpRequest{RunID: fuID, Spec: spec})
	if err == nil || !strings.Contains(err.Error(), "names no pull request") || len(f.run.Executions()) != 0 {
		t.Fatalf("err = %v", err)
	}
}

func TestResidentPassRefusesFollowUpWithoutAttempt(t *testing.T) {
	f := newLauncherFixture(t)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	spec, ts := boundFollowUp()
	seedTaskRun(t, f.cloudFixture, fuID, ts)
	p := residentPass{launch: f.resident(t)}
	err := p.LaunchFollowUp(context.Background(), orchestrator.FollowUpRequest{RunID: fuID, Spec: spec})
	if err == nil || !strings.Contains(err.Error(), "no open attempt") || len(f.run.Executions()) != 0 {
		t.Fatalf("err = %v", err)
	}
}
