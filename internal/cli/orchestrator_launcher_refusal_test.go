package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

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
		"a pool that is gone: fugaro routing set":  userErr("%w", &gonePoolError{[]string{"subscription"}}),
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
	_, err := l.storedBrief(context.Background(), orchestrator.Spec{ItemID: "wi-1", Repo: "acme/app"}, "20261109-101500-abcd")
	if err == nil || errors.As(err, new(*orchestrator.ItemRefused)) {
		t.Errorf("a task read that failed: %v, want an unmarked error", err)
	}
}
