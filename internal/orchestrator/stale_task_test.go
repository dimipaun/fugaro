package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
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
	return h, p
}

func TestStaleTaskIsReplacedInItsAttempt(t *testing.T) {
	h, p := staleSweep(t)
	var fenced []string
	h.tick.Fence = func(_ context.Context, _, runID string) error { fenced = append(fenced, runID); return nil }
	p.started = errors.New("the platform is down")
	if err := h.cycle(0); err == nil {
		t.Fatal("a failed start was not reported")
	}
	want := []string{"stale " + sweepRun, "prepare " + bumpRun, "start " + bumpRun}
	if !slices.Equal(p.steps, want) || !slices.Equal(fenced, []string{sweepRun}) {
		t.Fatalf("steps %q, fenced %q", p.steps, fenced)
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
	if err := h.cycle(orchestrator.ClaimTTL); err != nil || len(p.steps) != 3 || p.steps[2] != "start 20261107-120000-bbbb" {
		t.Fatalf("%v, steps %q", err, p.steps)
	}
}

func TestStaleTaskIsKeptWhereARunMayHaveStarted(t *testing.T) {
	for name, set := range map[string]func(*sweepHarness){
		"a run recorded meanwhile":    func(h *sweepHarness) { h.tick.Runs = &lateRun{after: 1} },
		"an execution with no record": func(h *sweepHarness) { h.tick.Executions = executions{going: true} },
		"executions unreadable":       func(h *sweepHarness) { h.tick.Executions = executions{err: errors.New("no list")} },
		"the fence says it may start": func(h *sweepHarness) {
			h.tick.Fence = func(context.Context, string, string) error { return errors.New("starting") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, p := staleSweep(t)
			set(h)
			before := h.state()
			if err := h.cycle(0); err != nil {
				t.Fatal(err)
			}
			s := h.state()
			if s.Intents[0].RunID != sweepRun || s.Intents[0].Outcome != "" || !s.Intents[0].At.Equal(before.Intents[0].At) || s.WorkItems[0].RunID != sweepRun || s.WorkItems[0].Phase != orchestrator.PhaseRunning {
				t.Errorf("intent %+v", s.Intents[0])
			}
			if slices.ContainsFunc(p.steps, func(s string) bool { return s == "start "+sweepRun || s == "start "+bumpRun }) {
				t.Errorf("started: %q", p.steps)
			}
		})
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
