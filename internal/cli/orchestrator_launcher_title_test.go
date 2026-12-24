package cli

//fugaro:labels orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/task"
)

// longTitle is over the task's cap, in multi-byte runes so a byte cut shows.
var longTitle = strings.Repeat("é", 168)

func TestLauncherCutsLongTitle(t *testing.T) {
	f := newLauncherFixture(t)
	ctx := context.Background()
	l := f.launcher(t)
	spec := orchestrator.Spec{ItemID: "wi-1", Title: longTitle, Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	const runID = "20261109-101500-abcd"

	// Twice: the re-issue rebuilds the task and must match the stored one.
	for range 2 {
		if _, err := l.Launch(ctx, spec, runID); err != nil {
			t.Fatalf("launching an item with a long title: %v", err)
		}
	}
	ts, err := f.runStore(t, runID).ReadTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Repeat("é", task.MaxTitleRunes); ts.Title != want {
		t.Errorf("stored title is %d runes, want %d", len([]rune(ts.Title)), task.MaxTitleRunes)
	}
}

func TestReissueAcceptsTheCutTitle(t *testing.T) {
	f := newLauncherFixture(t)
	spec := residentFieldSpec()
	spec.Title = longTitle
	ts := residentTaskOf(spec, "dana@example.com")
	ts.Title = strings.Repeat("é", task.MaxTitleRunes)
	const runID = "20261117-050000-abcd"
	seedTaskRun(t, f.cloudFixture, runID, ts)

	if _, err := f.resident(t).Launch(context.Background(), spec, runID); err != nil {
		t.Fatalf("re-issuing over the cut title: %v", err)
	}
}
