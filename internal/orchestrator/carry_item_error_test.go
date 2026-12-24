package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// twoItems is two approved items of two repositories, the first of which the
// launcher refuses with err.
func twoItems(t *testing.T, err error) *harness {
	t.Helper()
	now := o6Now()
	approvedAt := now.Add(-time.Minute)
	first := unreadableRepoItem("wi-1", "owner/repo", approvedAt)
	second := unreadableRepoItem("wi-2", "other/place", approvedAt)
	h := newHarness(t, o6Node(t, now, first, second), now, "20261107-120000-aaaa", "20261107-120000-bbbb")
	h.launcher.refuseRepos = map[string]error{"owner/repo": err}
	return h
}

func TestCarryItemErrorBlocksOnlyTheItem(t *testing.T) {
	h := twoItems(t, &orchestrator.ItemRefused{Err: errors.New("task spec: title is not\nin its sanitised form")})
	for range 2 {
		if _, err := h.tick.Step(context.Background()); err != nil {
			t.Fatalf("one item's refusal ended the cycle: %v", err)
		}
	}
	s := h.state()
	bad, _ := s.Item("wi-1")
	if bad.Phase != orchestrator.PhaseBlocked || !strings.Contains(bad.Note, "sanitised form") || strings.Contains(bad.Note, "\n") {
		t.Errorf("the refused item is %s with note %q, want blocked with a one-line reason", bad.Phase, bad.Note)
	}
	if len(h.launcher.started) != 1 {
		t.Errorf("started %v, want the other item's run alone", h.launcher.started)
	}
	if len(h.launcher.asked) != 2 {
		t.Errorf("the launcher was asked %d times, want once per item: a blocked item is not retried", len(h.launcher.asked))
	}
}

func TestCarryUnknownErrorEndsTheCycle(t *testing.T) {
	boom := errors.New("the backend answered 503")
	h := twoItems(t, boom)
	if _, err := h.tick.Step(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Step = %v, want the launch's own error", err)
	}
	s := h.state()
	if w, _ := s.Item("wi-1"); w.Phase == orchestrator.PhaseBlocked {
		t.Error("an unknown error blocked the item")
	}
}

func TestFullProjectBlocksNoItem(t *testing.T) {
	h := twoItems(t, errors.New("1 runs active; max_parallel is 1"))
	if _, err := h.tick.Step(context.Background()); err == nil {
		t.Fatal("a full project did not end the cycle")
	}
	for _, w := range h.state().WorkItems {
		if w.Phase == orchestrator.PhaseBlocked {
			t.Errorf("a full project blocked %s", w.ID)
		}
	}
}
