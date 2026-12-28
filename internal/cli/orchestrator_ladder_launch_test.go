package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func ladderItemOf() orchestrator.WorkItem {
	return orchestrator.WorkItem{ID: "wi-1", Title: "land the daemon", Repo: "acme/app", Recipe: "standard",
		Brief: "Do the work.", PlanTask: "wait/F1", RunID: rootID}
}

func ladderFixture(t *testing.T) (*launcherFixture, *orchestratorLadderLauncher, orchestrator.LadderRequest) {
	t.Helper()
	f := newLauncherFixture(t)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	return f, &orchestratorLadderLauncher{base: f.launcher(t)},
		orchestrator.LadderRequest{Item: ladderItemOf(), RunID: fuID, Recipe: orchestrator.RecipeRebase}
}

func TestLaunchLadderRebaseFollowsUp(t *testing.T) {
	f, l, req := ladderFixture(t)
	if err := l.LaunchLadder(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := readSpec(t, f.cloudFixture, fuID)
	if got.Recipe == nil || got.Recipe.Name != "rebase" || got.PR != 7 || got.Branch != "fugaro/"+rootID || got.Title != "land the daemon" {
		t.Fatalf("task = %+v", got)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions", n)
	}
}

func TestLaunchLadderEscalateNamesTheEngine(t *testing.T) {
	f, l, req := ladderFixture(t)
	publishPolicy(t, f.launchBudgetFixture, withLaunchJob(`{"version":9,"allow_repos":["*"],`+engineCatalog+`}`))
	req.Recipe, req.Engine = orchestrator.RecipeEscalate, "fast"
	if err := l.LaunchLadder(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := readSpec(t, f.cloudFixture, fuID)
	if got.Recipe == nil || got.Recipe.Name != "escalate" || got.Engine != "fast" || got.PR != 7 {
		t.Fatalf("task = %+v", got)
	}
	if l.base.engine != "" {
		t.Fatal("the engine stayed on the daemon's launcher")
	}
}

func TestLaunchLadderPinsContext(t *testing.T) {
	f, l, req := ladderFixture(t)
	const sha = "2222222222222222222222222222222222222222"
	req.Item.Context = []string{"acme/lib@" + sha}
	if err := l.LaunchLadder(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f.cloudFixture, fuID); len(got.ContextRepos) != 1 || got.ContextRepos[0] != "acme/lib@"+sha {
		t.Fatalf("context = %v", got.ContextRepos)
	}
}

func TestLaunchLadderRefuses(t *testing.T) {
	f, l, req := ladderFixture(t)
	for want, edit := range map[string]func(*orchestrator.LadderRequest){
		"recipe standard":   func(r *orchestrator.LadderRequest) { r.Recipe = "standard" },
		"another item":      func(r *orchestrator.LadderRequest) { r.Item.Context = []string{"acme/lib@item:wi-0"} },
		"publications_from": func(r *orchestrator.LadderRequest) { r.Item.PublicationsFrom = []string{"wi-0:sdk"} },
		"names a pull":      func(r *orchestrator.LadderRequest) { r.Item.RunID = "" },
	} {
		r := req
		edit(&r)
		err := l.LaunchLadder(context.Background(), r)
		if !errors.Is(err, orchestrator.ErrFollowUpRefused) || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want a refusal with %q", err, want)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions", n)
	}
}

// A run ID whose stored task no longer fits, and that never started, asks for a
// new one.
func TestLaunchLadderStaleRunID(t *testing.T) {
	f, l, req := ladderFixture(t)
	stored := task.Spec{Version: 1, RunID: fuID, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x", RequestedBy: "someone@example.com",
		PR: 7, Branch: "fugaro/" + rootID, PreviousRun: "20260101-000000-beef", PlanTask: "wait/F1"}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := runstore.Open(l.base.env.bucket.Bucket, appSlug, fuID).PutFile(context.Background(), "task.json", raw, "application/json"); err != nil {
		t.Fatal(err)
	}
	if err := l.LaunchLadder(context.Background(), req); !errors.Is(err, orchestrator.ErrStaleRunID) {
		t.Fatalf("err = %v, want a stale run ID", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions", n)
	}
}

func TestLaunchLadderTwiceStartsOne(t *testing.T) {
	f, l, req := ladderFixture(t)
	for range 2 {
		if err := l.LaunchLadder(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

func TestLaunchLadderReviewRunsInTheReviewJob(t *testing.T) {
	f := newReviewFixture(t)
	projectJobCheckoutYAML(t, projectJobOAuthRepoYAML)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	env, err := openCloud(context.Background(), cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	var warn strings.Builder
	l := &orchestratorLadderLauncher{base: &orchestratorLauncher{env: env, stderr: &warn, started: &launchInFlight{}}}
	req := orchestrator.LadderRequest{Item: ladderItemOf(), RunID: fuID, Recipe: reviewOnlyRecipe}
	for range 2 {
		if err := l.LaunchLadder(context.Background(), req); err != nil {
			t.Fatalf("%v\n%s", err, warn.String())
		}
	}
	calls := f.run.RunRequests()
	if len(calls) != 1 || calls[0].Env["FUGARO_REVIEW_JOB"] != "1" {
		t.Fatalf("calls = %+v", calls)
	}
	got := readSpec(t, f.cloudFixture, fuID)
	if got.Mode != recipe.ModeReview || len(got.ReviewPRs) != 1 || got.ReviewPRs[0] != 7 || got.Title != "land the daemon" {
		t.Fatalf("task = %+v", got)
	}
}
