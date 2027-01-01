package orchestrator_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

func noUpstream(context.Context, string, []string) (*runstore.Record, error) { return nil, nil }

// contextItem is an approved, queued item edit gave something to build on.
func contextItem(t *testing.T, edit func(*orchestrator.WorkItem)) (orchestrator.State, orchestrator.Action) {
	t.Helper()
	now := o6Now()
	w := workItemOf("b")
	edit(&w)
	a := workItemOf("a")
	a.Phase = orchestrator.PhaseDone
	s := tickState(t, now, []orchestrator.WorkItem{a, o6ApprovedBy(w, now)}, nil)
	return s, onlyAction(t, orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now))
}

func TestStarterWithoutUpstreamRefusesContext(t *testing.T) {
	for name, edit := range map[string]func(*orchestrator.WorkItem){
		"context":           func(w *orchestrator.WorkItem) { w.Context = []string{"owner/lib"} },
		"publications_from": func(w *orchestrator.WorkItem) { w.PublicationsFrom = []string{"a:lib"} },
	} {
		t.Run(name, func(t *testing.T) {
			s, a := contextItem(t, edit)
			o := newO6Starter(t, s, o6Now(), "20261107-120000-bbbb")
			for _, kind := range []orchestrator.ActionKind{a.Kind, orchestrator.ActionReissue} {
				a.Kind = kind
				err := o.run(a)
				if !errors.Is(err, orchestrator.ErrInvalid) || !strings.Contains(err.Error(), `item "b"`) {
					t.Fatalf("%s: %v", kind, err)
				}
			}
			if len(o.l.asked) != 0 || len(o.s.Intents) != 0 {
				t.Fatalf("a refused item was started: %+v", o.s.Intents)
			}
		})
	}
}

func TestStarterUpstreamAdmitsContext(t *testing.T) {
	s, a := contextItem(t, func(w *orchestrator.WorkItem) { w.Context = []string{"owner/lib"} })
	o := newO6Starter(t, s, o6Now(), "20261107-120000-bbbb")
	d := orchestrator.Starter{Launcher: o.l, Commit: o.commit, Mint: o.m.mint, Upstream: noUpstream}
	if _, err := d.Start(context.Background(), s, a, o6Now()); err != nil {
		t.Fatal(err)
	}
}

func TestStarterUpstreamFromTheCycle(t *testing.T) {
	h := upHarness(t, orchestrator.PhaseDone, nil, byContext)
	h.step()
	if got := h.state(); len(got.Intents) != 1 {
		t.Fatalf("the cycle's starter started %+v", got.Intents)
	}
}

// One item whose context cannot be pinned is reported and left alone.
func TestStarterUpstreamPinFailureLeavesTheCycleGoing(t *testing.T) {
	h := upHarness(t, orchestrator.PhaseDone, nil, func(w *orchestrator.WorkItem) { w.Context = []string{"owner/lib@main"} })
	rep := h.step()
	if !errors.Is(rep.PinErr, orchestrator.ErrContextPin) || len(h.state().Intents) != 0 {
		t.Fatalf("PinErr %v, intents %+v", rep.PinErr, h.state().Intents)
	}
}
