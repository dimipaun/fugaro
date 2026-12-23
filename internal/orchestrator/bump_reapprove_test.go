package orchestrator_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// An item its bump blocked has a pull request open: a new approval bumps it
// again and never starts a run beside it (D4955).
func TestBumpReapproveReturnsToReview(t *testing.T) {
	for name, block := range map[string]func(*harness, *followUps){
		"busy for 24h": func(h *harness, f *followUps) {
			f.refuse = fmt.Errorf("%w: a pause stands", orchestrator.ErrFollowUpBusy)
			h.step()
			h.tick.Now = clockAt(bumpNow.Add(24 * time.Hour))
			h.step()
		},
		"halted": func(h *harness, _ *followUps) {
			h.step()
			h.reader.reports = append(h.reader.reports, orchestrator.RunReport{RunID: bumpRun, Started: true, Finished: true, Outcome: orchestrator.OutcomeRefused, PRNumber: 12})
			h.tick.Now = clockAt(bumpNow.Add(time.Minute))
			h.step()
		},
	} {
		for _, plan := range []bool{false, true} {
			h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
			block(h, f)
			s := h.state()
			w, _ := s.Item("wi-1")
			if w.Phase != orchestrator.PhaseBlocked {
				t.Fatalf("%s: phase %s", name, w.Phase)
			}
			later := bumpNow.Add(48 * time.Hour)
			op := approveOp("wi-1", orchestrator.SpecDigest(w))
			if plan {
				w.PlanTask, w.Spec = "demo/A", "demo"
				s.WorkItems[0] = w
				op = orchestrator.Op{Op: orchestrator.OpPlanApprove, PlanApprove: &orchestrator.PlanApproveOp{
					Node: "demo", Items: []orchestrator.PlanApproveItem{{ID: "wi-1", Digest: orchestrator.SpecDigest(w)}},
				}}
			}
			s = mustApply(t, s, orchestrator.Person, "owner", later, op)
			if w, _ = s.Item("wi-1"); w.Phase != orchestrator.PhaseReview || w.Bump != nil || w.Approved == nil {
				t.Fatalf("%s: after the approval %s, bump %+v", name, w.Phase, w.Bump)
			}
			h, f = bumpHarness(t, s)
			h.tick.Now = clockAt(later)
			h.mint.runs = []string{"20261109-100000-cccc"}
			h.step()
			if len(f.got) != 1 || len(h.launcher.asked) != 0 {
				t.Fatalf("%s: %d follow-ups, items %v", name, len(f.got), h.launcher.asked)
			}
		}
	}
}

// No rung starts a run on an item its bump blocked, spent approval or not.
func TestLadderSkipsABumpBlockedItem(t *testing.T) {
	s := bumpState(t, bumpNow, 2)
	w := s.WorkItems[0]
	w.Phase, w.PublicationsFrom, w.Context = orchestrator.PhaseBlocked, nil, nil
	for i := range s.Intents {
		s.Intents[i].SpecDigest = orchestrator.SpecDigest(w)
	}
	w.Escalation = &orchestrator.Escalation{Rung: escalation.R1}
	s.WorkItems[0] = w
	if !orchestrator.LadderLaunchable(s, w) {
		t.Fatal("the ladder refuses the item without a bump, so this test shows nothing")
	}
	w.Bump = &orchestrator.BumpState{Tries: 8}
	s.WorkItems[0] = w
	if orchestrator.LadderLaunchable(s, w) {
		t.Fatal("a rung may launch on a bump-blocked item")
	}
	if a, ok := orchestrator.LadderLaunch(s, w, orchestrator.RunView{}, orchestrator.Caps{MaxRunning: 4, MaxPerCycle: 4}, bumpNow); ok {
		t.Fatalf("rung 1 launches: %+v", a)
	}
}

// A bump intent's context holds the item's repositories and its bumped
// upstreams' and no other.
func TestBumpReissueRefusesExtraContext(t *testing.T) {
	h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
	f.refuse = fmt.Errorf("%w: a pause stands", orchestrator.ErrFollowUpBusy)
	h.step()
	s := h.state()
	i := len(s.Intents) - 1
	s.Intents[i].Context = append(slices.Clone(s.Intents[i].Context), "owner/elsewhere")
	h, f = bumpHarness(t, s)
	h.tick.Now = clockAt(bumpNow.Add(orchestrator.ClaimTTL))
	rep := h.step()
	if len(f.got) != 0 || rep.PinErr == nil {
		t.Fatalf("follow-ups %d, pin %v", len(f.got), rep.PinErr)
	}
}

// A re-issue whose pins are refused is passed over for the cycle, not asked for
// ever.
func TestReissueWithoutPinsReturns(t *testing.T) {
	s := bumpState(t, bumpNow, 1)
	w := s.WorkItems[0]
	w.Phase = orchestrator.PhaseRunning
	s.WorkItems[0] = w
	s.Intents[0].Outcome, s.Intents[0].Context = "", nil
	h, _ := bumpHarness(t, s)
	h.reader.reports = nil
	h.tick.Now = clockAt(bumpNow.Add(orchestrator.ClaimTTL))
	done := make(chan orchestrator.Report, 1)
	go func() {
		rep, _ := h.tick.Step(t.Context())
		done <- rep
	}()
	select {
	case rep := <-done:
		if rep.PinErr == nil {
			t.Fatal("the refusal is not reported")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the cycle never returned")
	}
}
