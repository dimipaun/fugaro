package cli

//fugaro:labels orchestrator

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

func TestLauncherMarksWhatTheItemSays(t *testing.T) {
	f := newLauncherFixture(t)
	ctx := context.Background()
	l := f.launcher(t)
	var item *orchestrator.ItemRefused

	// A double space is not safetext.Field's form, so task.Validate refuses it.
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start  the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	if _, err := l.Launch(ctx, spec, "20261109-101500-abcd"); !errors.As(err, &item) {
		t.Errorf("a title that is not valid: %v, want ItemRefused", err)
	}

	const runID = "20261109-101500-bcde"
	spec.Title = "Start the run"
	if err := f.runStore(t, runID).PutFile(ctx, "task.json", []byte("{}"), "application/json"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Launch(ctx, spec, runID); !errors.As(err, &item) {
		t.Errorf("a stored task that is not valid: %v, want ItemRefused", err)
	}

	// Anything else is not the item's doing and must not be marked.
	spec.Repo = "acme/unknown"
	if _, err := l.Launch(ctx, spec, "20261109-101500-cdef"); err == nil || errors.As(err, new(*orchestrator.ItemRefused)) {
		t.Errorf("an unknown repository: %v, want an unmarked error", err)
	}
}

// A pool or slip refusal is about the daemon's operator: it holds the launch,
// says what lifts it, and leaves the cycle to the other items.
func TestLauncherHeldPoolSaysWhatLiftsIt(t *testing.T) {
	for want, err := range map[string]error{
		"fugaro accounts add":                      userErr("%w", &noPoolError{"you have no pool"}),
		"fugaro accounts pool designate NAME":      userErr("%w", &multiplePoolsError{pools: []string{"a", "b"}}),
		"an unpublished pool: fugaro routing set":  userErr("%w", &gonePoolError{[]string{"subscription"}}),
		"a slip: the service could not be reached": noSlipRefusal("the service could not be reached"),
		"a route for c/one: fugaro routing set":    userErr("%w", &noRouteError{"c/one"}),
	} {
		var held *orchestrator.LaunchHeld
		if got := holdForPool(err); !errors.As(got, &held) || !held.CycleGoesOn || !strings.Contains(held.By, want) || got.Error() != err.Error() {
			t.Errorf("%v is held as %+v, want by %q with its own words", err, held, want)
		}
	}
	if err := errors.New("the backend answered 503"); holdForPool(err) != err {
		t.Errorf("%v was held", err)
	}
}

func TestLauncherHeldPoolLeavesTheAttemptToStartLater(t *testing.T) {
	f := newLauncherFixture(t)
	f.appendConfig(t, "credentials_service:\n  url: "+launchCredsURL+"\n"+poolOnlyTable)
	l := f.launcher(t)
	l.stderr = io.Discard
	refusal := error(&noPoolError{"you have no pool"})
	prev := slipGrant
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, refusal
	}
	t.Cleanup(func() { slipGrant = prev })
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	const runID = "20261109-101500-abcd"
	for range 2 {
		_, err := l.Launch(context.Background(), spec, runID)
		var held *orchestrator.LaunchHeld
		if !errors.As(err, &held) || !held.CycleGoesOn || errors.As(err, new(*orchestrator.ItemRefused)) {
			t.Fatalf("a launch with no pool answered %v, want it held", err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions of a held launch", n)
	}
	refusal = nil
	if got, err := l.Launch(context.Background(), spec, runID); err != nil || got != runID {
		t.Fatalf("once the pool exists Launch = %q, %v", got, err)
	}
}

// A model no route serves holds its item, and leaves the cycle to the others.
func TestLauncherHoldsAModelWithNoRoute(t *testing.T) {
	f := newLauncherFixture(t)
	f.appendConfig(t, "model_routing:\n  - {match: \"a/*\", chain: [{kind: launcher-pool}]}\ncrafts:\n  coder: {model: claude-sonnet-5-5}\n")
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	_, err := f.launcher(t).Launch(context.Background(), spec, "20261109-101500-abcd")
	var held *orchestrator.LaunchHeld
	if !errors.As(err, &held) || !held.CycleGoesOn || !strings.Contains(err.Error(), "no model_routing entry matches claude-sonnet-5-5") {
		t.Fatalf("the launch answered %v, want it held", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions of a held launch", n)
	}
}

// A run that already went is never the item's fault, whatever its task reads as:
// refusing it would abandon the attempt under a live run.
func TestLauncherKeepsALaunchedRunWithACorruptTask(t *testing.T) {
	f := newLauncherFixture(t)
	ctx := context.Background()
	l := f.launcher(t)
	const runID = "20261109-101500-abcd"
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	if _, err := l.Launch(ctx, spec, runID); err != nil {
		t.Fatal(err)
	}
	if err := f.runStore(t, runID).PutFile(ctx, "task.json", []byte("{}"), "application/json"); err != nil {
		t.Fatal(err)
	}
	if got, err := l.Launch(ctx, spec, runID); err != nil || got != runID {
		t.Fatalf("Launch = %q, %v, want the run that went", got, err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Errorf("%d executions, want 1", n)
	}
}

func TestLauncherLeavesATransientTaskReadUnmarked(t *testing.T) {
	l := newLauncherFixture(t).launcher(t)
	if err := l.env.bucket.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := l.briefForAttempt(context.Background(), orchestrator.Spec{ItemID: "wi-1", Repo: "acme/app"}, "20261109-101500-abcd")
	if err == nil || errors.As(err, new(*orchestrator.ItemRefused)) {
		t.Errorf("a task read that failed: %v, want an unmarked error", err)
	}
}

// The check holds it before an intent takes room, and a route added since starts
// it with no restart.
func TestLauncherChecksTheRouteAndSeesOneAdded(t *testing.T) {
	f := newLauncherFixture(t)
	const table = "model_routing:\n  - {match: \"a/*\", chain: [{kind: anthropic, admit: [acme/app]}]}\n"
	f.appendConfig(t, "crafts:\n  coder: {model: claude-sonnet-5-5}\n"+table)
	ctx := context.Background()
	l := f.launcher(t)
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	var held *orchestrator.LaunchHeld
	if err := l.CheckLaunch(ctx, spec); !errors.As(err, &held) || !held.CycleGoesOn || !strings.Contains(held.By, "a route for claude-sonnet-5-5") {
		t.Fatalf("the check answered %v, want it held", err)
	}
	f.appendConfig(t, "  - {match: \"claude-*\", chain: [{kind: anthropic, admit: [acme/app]}]}\n")
	l.newCycle()
	if err := l.CheckLaunch(ctx, spec); err != nil {
		t.Fatalf("the check once the route is added: %v", err)
	}
	const runID = "20261109-101500-abcd"
	if got, err := l.Launch(ctx, spec, runID); err != nil || got != runID {
		t.Fatalf("Launch once the route is added = %q, %v", got, err)
	}
}

// The check judges the models the launch would: the project layer's coder
// is one no route serves.
func TestLauncherCheckReadsTheProjectLayer(t *testing.T) {
	f := newLauncherFixture(t)
	f.appendConfig(t, "model_routing:\n  - {match: \"a/*\", chain: [{kind: anthropic, admit: [acme/app]}]}\n")
	publishedLayer(t, f.cloudFixture, layerReplacing(t, "  agent: { crafts: { coder: { model: claude-sonnet-5-5 } } }\n"))
	serveRepoFile(t, minimalAnchored, nil)
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	if err := f.launcher(t).CheckLaunch(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "claude-sonnet-5-5") {
		t.Errorf("the check answered %v, want it held over the layer's coder", err)
	}
}

// Every launch of the daemon reads the config: one that cannot be read holds it.
func TestDaemonLaunchesReadTheConfigEachTime(t *testing.T) {
	f, l, req := followUpFixture(t)
	ctx := context.Background()
	path := os.Getenv("FUGARO_CONFIG")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	launches := map[string]func() error{
		"check":     func() error { return l.base.CheckLaunch(ctx, req.Spec) },
		"follow-up": func() error { return l.LaunchFollowUp(ctx, req) },
		"ladder": func() error {
			return (&orchestratorLadderLauncher{base: l.base}).LaunchLadder(ctx, orchestrator.LadderRequest{Item: req.Item, RunID: req.RunID, Recipe: orchestrator.RecipeRebase})
		},
		"launch": func() error {
			_, err := l.base.Launch(ctx, orchestrator.Spec{ItemID: "wi-1", Title: "Start", Repo: "acme/app", Brief: "Start."}, "20261109-101500-abcd")
			return err
		},
		"resume": func() error {
			_, err := (&orchestratorPauseLauncher{env: l.base.env, warn: io.Discard, now: time.Now}).resume(ctx, orchestrator.ResumeRequest{Slug: appSlug, Run: req.RunID})
			return err
		},
	}
	if err := os.WriteFile(path, []byte("not: [a config"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, launch := range launches {
		err := launch()
		if err == nil || !strings.Contains(err.Error(), path) || errors.Is(err, orchestrator.ErrFollowUpRefused) {
			t.Errorf("%s over an unreadable config answered %v, want it to wait for the file", name, err)
		}
		if name == "check" || name == "launch" || name == "follow-up" {
			if held := new(orchestrator.LaunchHeld); !errors.As(err, &held) || !held.CycleGoesOn {
				t.Errorf("%s answered %v, want it held", name, err)
			}
		}
	}
	if err := os.WriteFile(path, bytes.Replace(good, []byte("proj-1234"), []byte("proj-9999"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	l.base.newCycle()
	if err := launches["launch"](); err == nil {
		t.Error("a config of another installation started a run")
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions", n)
	}
}
