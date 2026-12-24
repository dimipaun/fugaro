package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

func heldPool() error {
	return &orchestrator.LaunchHeld{By: "a pool of the operator's", Err: errors.New("you have no pool"), CycleGoesOn: true}
}

func TestHeldPoolCarriesTheNextItem(t *testing.T) {
	now := o6Now()
	at := now.Add(-time.Minute)
	// wi-2 is of the held item's own repository: the hold is the item's.
	h := newHarness(t, o6Node(t, now, unreadableRepoItem("wi-1", "owner/repo", at), unreadableRepoItem("wi-2", "owner/repo", at),
		unreadableRepoItem("wi-3", "other/place", at)), now, "20261107-120000-aaaa", "20261107-120000-bbbb", "20261107-120000-cccc")
	h.launcher.refuseRepos = map[string]error{"owner/repo": heldPool()}
	rep, err := h.tick.Step(context.Background())
	if err != nil {
		t.Fatalf("a held launch ended the cycle: %v", err)
	}
	if len(h.launcher.asked) != 3 || len(h.launcher.started) != 1 {
		t.Errorf("asked %d and started %v, want each item asked once and the third started", len(h.launcher.asked), h.launcher.started)
	}
	if rep.Held != 2 || len(rep.HeldErrs) != 1 || rep.HeldErrs[0].Error() != "you have no pool" {
		t.Errorf("held %d for %v, want two launches and their one cause", rep.Held, rep.HeldErrs)
	}
}

// The budget and a full project stop every launch, so they still end the cycle.
func TestHeldPoolIsTheOnlyHoldTheCycleGoesOnPast(t *testing.T) {
	h := twoItems(t, &orchestrator.LaunchHeld{By: "a full project", Err: errors.New("1 runs active; max_parallel is 1")})
	if _, err := h.tick.Step(context.Background()); err == nil {
		t.Error("a full project did not end the cycle")
	}
}

func TestHeldPoolNeverFailsTheItemAndStartsOnceItLifts(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.launcher.refuse = heldPool()
	for range 5 {
		if err := h.cycle(20 * time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.launcher.asked) != 5 {
		t.Fatalf("asked %d times, want once a cycle", len(h.launcher.asked))
	}
	if w := h.waiting("wi-1"); w.HeldBy != "a pool of the operator's" || w.Overdue {
		t.Errorf("waiting %+v, want held and never overdue", w)
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseRunning || len(h.questions()) != 0 || len(h.node().Refused) != 0 {
		t.Errorf("the item is %s, questions %+v, counts %+v", w.Phase, h.questions(), h.node().Refused)
	}
	h.launcher.refuse = nil
	if err := h.cycle(20 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if len(h.launcher.started) != 1 || h.launcher.started[0] != sweepRun {
		t.Errorf("started %v once the pool exists, want the recorded run", h.launcher.started)
	}
}
