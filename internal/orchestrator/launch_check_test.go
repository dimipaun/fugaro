package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

type checkingLauncher struct {
	*o6Launcher
	held map[string]error
}

func (l checkingLauncher) CheckLaunch(_ context.Context, spec orchestrator.Spec) error {
	return l.held[spec.ItemID]
}

// D5416: a refused check waits with its reason, commits no intent, spends no
// room and is checked again next cycle.
func TestKnownFailuresDaemonHoldsBeforeTheIntent(t *testing.T) {
	now := o6Now()
	at := now.Add(-time.Minute)
	h := newHarness(t, o6Node(t, now, unreadableRepoItem("wi-1", "owner/repo", at), unreadableRepoItem("wi-2", "other/place", at)), now,
		"20261107-120000-aaaa", "20261107-120000-bbbb")
	held := map[string]error{"wi-1": &orchestrator.LaunchHeld{By: "3 failing CI tests", Err: errors.New("CI has 3 failing tests"), CycleGoesOn: true}}
	h.tick.Launcher = checkingLauncher{h.launcher, held}
	h.tick.Caps.MaxRunning = 1

	rep, err := h.tick.Step(context.Background())
	if err != nil || rep.Held != 1 || rep.Carried != 1 || len(rep.HeldErrs) != 1 {
		t.Fatalf("report %+v, %v", rep, err)
	}
	s := h.state()
	if w, _ := s.Item("wi-1"); w.Phase != orchestrator.PhaseQueued || w.RunID != "" {
		t.Fatalf("the held item is %+v", w)
	}
	for _, it := range s.Intents {
		if orchestrator.IntentItem(it.ID) == "wi-1" {
			t.Fatalf("an intent was committed: %+v", it)
		}
	}

	delete(held, "wi-1")
	h.tick.Caps.MaxRunning = 2
	if _, err := h.tick.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w, _ := h.state().Item("wi-1"); w.RunID == "" {
		t.Fatalf("not started once CI is fixed: %+v", w)
	}
}
