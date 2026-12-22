package cli

//fugaro:labels run

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/task"
)

const slugRunID = "20260927-100000-abcd"

func TestLaunchWritesTheRunBranch(t *testing.T) {
	f := newCloudFixture(t)
	out, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", slugRunID, "--json", "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	var res launchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	want := "fugaro/" + slugRunID + "--add-a-feature"
	if spec := readSpec(t, f, slugRunID); spec.RunBranch != want || spec.Branch != "" {
		t.Errorf("stored run_branch %q, branch %q; want %q and none", spec.RunBranch, spec.Branch, want)
	}
	if res.Branch != want {
		t.Errorf("printed branch %q, want %q", res.Branch, want)
	}
}

func TestLaunchKeepsTheBareBranchWithoutASlug(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", slugRunID, "--title", "!!!", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	if spec := readSpec(t, f, slugRunID); spec.RunBranch != "" {
		t.Errorf("run_branch %q, want none", spec.RunBranch)
	}
}

func TestOrchestratorLaunchWritesTheRunBranch(t *testing.T) {
	f := newLauncherFixture(t)
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "land the daemon", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	if _, err := f.launcher(t).Launch(context.Background(), spec, slugRunID); err != nil {
		t.Fatal(err)
	}
	ts, err := f.runStore(t, slugRunID).ReadTask(context.Background())
	if want := "fugaro/" + slugRunID + "--land-the-daemon"; err != nil || ts.RunBranch != want {
		t.Errorf("run_branch %q, %v; want %q", ts.RunBranch, err, want)
	}
}

func TestBudgetBranchReturnsTheTasksRunBranch(t *testing.T) {
	rb := "fugaro/" + slugRunID + "--x"
	got, err := budgetBranch(&task.Spec{RunID: slugRunID, RunBranch: rb})
	if err != nil || got != rb {
		t.Errorf("budgetBranch = %q, %v; want %q", got, err, rb)
	}
}

func TestFollowUpOfASluggedBranchLaunches(t *testing.T) {
	rb := "fugaro/" + slugRunID + "--x"
	spec := &task.Spec{RunID: "20260928-100000-beef", Branch: rb}
	if got, err := budgetBranch(spec); err != nil || got != rb {
		t.Fatalf("budgetBranch = %q, %v; want %q", got, err, rb)
	}
}

func TestLaunchPrintsTheRunBranch(t *testing.T) {
	newCloudFixture(t)
	out, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", slugRunID, "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	if want := "branch fugaro/" + slugRunID + "--add-a-feature cut from"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}
