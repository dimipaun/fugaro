package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"testing"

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
