package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// staleLauncher finds every stored task stale but one stored a moment ago, as a
// list that changes on every read does.
type staleLauncher struct{ *preparing }

func (l staleLauncher) Launch(ctx context.Context, spec orchestrator.Spec, runID string) (string, error) {
	if !spec.JustStored {
		l.steps = append(l.steps, "stale "+runID)
		return "", &orchestrator.LaunchHeld{By: "its stored task", CycleGoesOn: true, Err: fmt.Errorf("run x: %w", orchestrator.ErrStaleTask)}
	}
	return l.preparing.Launch(ctx, spec, runID)
}

// staleSweep is an hour-old attempt with a stored task, never started.
func staleSweep(t *testing.T) (*sweepHarness, *preparing) {
	t.Helper()
	now := o6Now()
	w, it := o6OpenItem("wi-1", sweepRun, now.Add(-time.Hour), now.Add(-time.Hour))
	it.Kind, it.Base, it.TaskDigest = orchestrator.IntentRun, "main", v10Digest
	h := newSweep(t, newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now, bumpRun, "20261107-120000-bbbb"), now)
	p := &preparing{}
	h.tick.Launcher = staleLauncher{p}
	h.tick.Replace = func(_ context.Context, _, runID string) (bool, error) {
		p.steps = append(p.steps, "replace "+runID)
		return true, nil
	}
	return h, p
}

func TestStaleTaskIsReplacedInItsAttempt(t *testing.T) {
	h, p := staleSweep(t)
	p.started = errors.New("the platform is down")
	if err := h.cycle(0); err == nil {
		t.Fatal("a failed start was not reported")
	}
	replace := "replace " + sweepRun
	if want := []string{"stale " + sweepRun, replace, "prepare " + bumpRun, replace, replace, "start " + bumpRun}; !slices.Equal(p.steps, want) {
		t.Fatalf("steps %q", p.steps)
	}
	s := h.state()
	w, it := s.WorkItems[0], s.Intents[0]
	if len(s.Intents) != 1 || it.RunID != bumpRun || it.Base != "release/1.2" || it.Outcome != "" || !it.At.Equal(h.clock.at) {
		t.Errorf("intents = %+v", s.Intents)
	}
	if w.RunID != bumpRun || w.Attempts != 1 || w.Phase != orchestrator.PhaseRunning || w.Approved == nil {
		t.Errorf("the item is %+v", w)
	}
	// The new run has its claim window, and a list that changed again still starts.
	p.steps, p.started = nil, nil
	if err := h.cycle(time.Minute); err != nil || len(p.steps) != 0 {
		t.Fatalf("inside the claim window: %v, %q", err, p.steps)
	}
	if err := h.cycle(orchestrator.ClaimTTL); err != nil || len(p.steps) != 6 || p.steps[5] != "start 20261107-120000-bbbb" {
		t.Fatalf("%v, steps %q", err, p.steps)
	}
}

func TestStaleTaskIsKeptWhereARunMayHaveStarted(t *testing.T) {
	for name, tc := range map[string]struct {
		set func(*sweepHarness)
		why string
	}{
		"a run recorded meanwhile":    {func(h *sweepHarness) { h.tick.Runs = &lateRun{after: 1} }, "its run started meanwhile"},
		"an execution with no record": {func(h *sweepHarness) { h.tick.Executions = executions{going: true} }, "no launch record"},
		"executions unreadable":       {func(h *sweepHarness) { h.tick.Executions = executions{err: errors.New("no list")} }, "no list"},
		"the fence says it may start": {func(h *sweepHarness) {
			h.tick.Replace = func(context.Context, string, string) (bool, error) { return false, errors.New("run x is starting") }
		}, "run x is starting"},
	} {
		t.Run(name, func(t *testing.T) {
			h, p := staleSweep(t)
			tc.set(h)
			before := h.state()
			if err := h.cycle(0); err != nil {
				t.Fatal(err)
			}
			s := h.state()
			if s.Intents[0].RunID != sweepRun || s.Intents[0].Outcome != "" || !s.Intents[0].At.Equal(before.Intents[0].At) || s.WorkItems[0].RunID != sweepRun || s.WorkItems[0].Phase != orchestrator.PhaseRunning {
				t.Errorf("intent %+v", s.Intents[0])
			}
			if slices.ContainsFunc(p.steps, func(s string) bool { return strings.HasPrefix(s, "start ") || strings.HasPrefix(s, "prepare ") }) {
				t.Errorf("stored or started: %q", p.steps)
			}
			if why := h.waiting("wi-1").Reason; !strings.Contains(why, tc.why) {
				t.Errorf("the item waits for %q, want %q", why, tc.why)
			}
		})
	}
}

// A person's cancel wins whenever it lands: the n-th time the fence is asked. The
// run can never start, so the attempt ends in the same cycle, which goes on.
func TestStaleTaskIsNotReplacedOverACancel(t *testing.T) {
	for n := 1; n <= 3; n++ {
		h, p := staleSweep(t)
		asked, fenced := 0, ""
		h.tick.Replace = func(context.Context, string, string) (bool, error) {
			if asked++; asked >= n {
				return true, runstore.ErrCancelled
			}
			return true, nil
		}
		h.tick.Fence = func(_ context.Context, _, runID string) (bool, error) { fenced = runID; return true, nil }
		if err := h.cycle(0); err != nil {
			t.Errorf("ask %d: %v", n, err)
		}
		if slices.ContainsFunc(p.steps, func(s string) bool { return strings.HasPrefix(s, "start ") }) {
			t.Errorf("ask %d: %q", n, p.steps)
		}
		run := sweepRun
		if n == 3 {
			// Committed already: the cancel is the new run's.
			run = bumpRun
		}
		if it := h.state().Intents[0]; it.RunID != run || fenced != run || it.Outcome != orchestrator.OutcomeAbandoned {
			t.Errorf("ask %d: intent %+v, fenced %q", n, it, fenced)
		}
	}
}

func TestStaleTaskPatchRules(t *testing.T) {
	s := queuedState(t)
	s = mustApply(t, s, orchestrator.Daemon, "d", kindNow, kindOp(s, orchestrator.IntentRun))
	renew := func(change func(*orchestrator.IntentOp)) orchestrator.Op {
		run := sweepRun
		op := &orchestrator.IntentOp{ID: "wi-1:1", RunID: &run, Base: "main", TaskDigest: v10Digest}
		change(op)
		return orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Intent: op}}
	}
	same := func(*orchestrator.IntentOp) {}
	if _, err := applyAs(t, s, orchestrator.Session, "s", kindNow, renew(same)); err == nil {
		t.Error("a session replaced a task")
	}
	for name, change := range map[string]func(*orchestrator.IntentOp){
		"the same run":   func(i *orchestrator.IntentOp) { *i.RunID = bumpRun },
		"no task":        func(i *orchestrator.IntentOp) { i.Base, i.TaskDigest = "", "" },
		"another engine": func(i *orchestrator.IntentOp) { i.Engine = "slow" },
	} {
		if _, err := applyAs(t, s, orchestrator.Daemon, "d", kindNow, renew(change)); !errors.Is(err, orchestrator.ErrIntentDeclared) {
			t.Errorf("%s: %v", name, err)
		}
	}
	mustApply(t, s, orchestrator.Daemon, "d", kindNow, renew(same))
	failed := orchestrator.OutcomeFailed
	ended := mustApply(t, s, orchestrator.Daemon, "d", kindNow, orchestrator.Op{Op: orchestrator.OpWorkItemUpsert,
		WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Intent: &orchestrator.IntentOp{ID: "wi-1:1", Outcome: &failed}}})
	if _, err := applyAs(t, ended, orchestrator.Daemon, "d", kindNow, renew(same)); !errors.Is(err, orchestrator.ErrIntentDeclared) {
		t.Errorf("an ended attempt: %v", err)
	}
}
