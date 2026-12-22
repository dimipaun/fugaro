package runner_test

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestFirstRunPushesTheTasksRunBranch(t *testing.T) {
	want := task.RunBranch(runID, "Add a feature")
	h := newHarness(t, testutil.FixtureFiles(t)["fugaro.yaml"], &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main",
		Workflow: "app", Task: "Add a feature", RunBranch: want})
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if rec.Branch != want {
		t.Fatalf("branch = %q, want %q", rec.Branch, want)
	}
	testutil.Git(t, h.remote, "rev-parse", "refs/heads/"+want)
}

func TestFirstRunWithoutRunBranchPushesTheBareBranch(t *testing.T) {
	h := newHarness(t, testutil.FixtureFiles(t)["fugaro.yaml"], &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main",
		Workflow: "app", Task: "Add a feature"})
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if rec.Branch != "fugaro/"+runID {
		t.Fatalf("branch = %q, want the bare one", rec.Branch)
	}
}

func TestFollowUpKeepsItsBranch(t *testing.T) {
	h := followUpHarness(t, followUpYAML(t, ""), nil)
	h.followUp(t, followID, runID, "Tidy up.")
	spec := &task.Spec{Version: 1, RunID: followID, Repo: "acme/app", Ref: "main", BaseBranch: "main",
		Workflow: h.first.Workflow, Task: "Tidy up.", Branch: "fugaro/" + runID, PR: 1, PreviousRun: runID}
	h.taskWithLayer(spec)
	if err := h.store.WriteTask(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	rec, err := h.run(t, implement("tidy"), review("ship", 0))
	mustReady(t, rec, err)
	if rec.Branch != "fugaro/"+runID {
		t.Fatalf("branch = %q, want the task's", rec.Branch)
	}
}
