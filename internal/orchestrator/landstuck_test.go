package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// An answer starts the landing's clock again: one that still only waits asks
// once more after its deadline, and never every cycle.
func TestLandWaitingAfterAnAnswerAsksAgain(t *testing.T) {
	type F = orchestrator.LandFacts
	unread := func(f *F) { f.ReadErr = errors.New("no answer") }
	for name, tc := range map[string]struct {
		first, then func(*F)
		merge       gitprov.MergeOutcome
		wait        time.Duration
	}{
		"handed over, then unreadable":      {func(f *F) { f.Read.Checks = gitprov.LandChecksFail }, unread, "", 15 * time.Minute},
		"handed over, then running checks":  {func(f *F) { f.Read.Checks = gitprov.LandChecksFail }, func(f *F) { f.Read.Checks, f.Read.ChecksMoving = gitprov.LandChecksPending, true }, "", 15 * time.Minute},
		"unreadable all along":              {unread, unread, "", 30 * time.Minute},
		"a merge the host does not finish":  {func(*F) {}, func(*F) {}, gitprov.MergeStarted, 15 * time.Minute},
		"a conflict that is never computed": {func(f *F) { f.Read.Conflict = gitprov.LandConflictComputing }, func(*F) {}, "", 30 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			h := oneReady(t)
			if tc.merge != "" {
				h.host.lands, h.host.answer = false, tc.merge
			}
			h.host.set(landRunA, tc.first)
			for range 8 {
				h.turn(5 * time.Minute)
			}
			q := h.asks("at first")
			h.clock.at = h.clock.at.Add(time.Minute)
			h.answer(q.ID)
			h.host.set(landRunA, func(f *F) {
				was := f.Read
				*f = landPR(landRunA, 7)
				if name == "a conflict that is never computed" {
					f.Read = was
				}
				tc.then(f)
			})
			told := len(h.sink.got)
			for waited := time.Duration(0); waited+time.Minute < tc.wait; waited += time.Minute {
				h.turn(time.Minute)
				if got := h.questions(); len(got) != 0 {
					t.Fatalf("asked again after %s: %q", waited, got[0].Question)
				}
			}
			h.turn(2 * time.Minute)
			again := h.asks("after the deadline", "wi-1")
			for range 30 {
				h.turn(7 * time.Minute)
			}
			if last := h.asks("hours later"); last.ID != again.ID || len(h.sink.got) != told+1 {
				t.Errorf("asked %s then %s, told %d times", again.ID, last.ID, len(h.sink.got)-told)
			}
		})
	}
}

// A hold is the person's own: an answer under it asks nothing more until it ends.
func TestLandWaitingAfterAnAnswerAsksAgainNotUnderAHold(t *testing.T) {
	h := oneReady(t)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksFail })
	h.turn(0)
	h.clock.at = h.clock.at.Add(time.Minute)
	h.answer(h.asks("at first").ID)
	h.writes(orchestrator.Person, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Hold = ptr(true) }))
	for range 10 {
		h.turn(10 * time.Minute)
	}
	if q := h.questions(); len(q) != 0 {
		t.Errorf("asked under a hold: %+v", q)
	}
}

func (h *landHarness) writes(class orchestrator.Class, ops ...orchestrator.Op) {
	h.t.Helper()
	s, etag, err := h.node0().Load(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.node0().Save(context.Background(), mustApply(h.t, s, class, "owner", h.clock.at, ops...), etag); err != nil {
		h.t.Fatal(err)
	}
}

func twoReady(t *testing.T) *landHarness {
	t.Helper()
	a, ia := readyItem("wi-1", landRunA)
	b, ib := readyItem("wi-2", landRunB)
	return newLand(t, landState(t, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{ia, ib}))
}

// However old the first is, the second waits until it is settled or a person has it.
func TestLandOneAtATimeHoweverOld(t *testing.T) {
	h := twoReady(t)
	h.host.lands, h.host.answer = false, ""
	h.host.err = fmt.Errorf("no merge: %w", httpjson.NewServiceAnswer(http.StatusServiceUnavailable, nil, []byte(`{"reason":"rate-limited"}`)))
	for range 20 {
		h.turn(time.Hour)
	}
	if n := len(h.landings()); n != 1 {
		t.Fatalf("%d landings into one base, want the first only", n)
	}
	h.host.lands, h.host.answer, h.host.err = true, gitprov.MergeDone, nil
	h.turn(time.Hour)
	h.turn(time.Minute)
	h.wants("once it lands", "wi-2", orchestrator.PhaseDone, "", len(h.host.merges))
}

func TestLandOneAtATimeUntilAPersonHasIt(t *testing.T) {
	stuck := func(m orchestrator.LandMerge, h *landHarness) {
		h.host.lands, h.host.answer = m.Number != 7, gitprov.MergeStarted
		if m.Number != 7 {
			h.host.answer = gitprov.MergeDone
		}
	}
	for name, hold := range map[string]bool{"a question": false, "a person's hold": true} {
		h := twoReady(t)
		h.host.merging = func() { stuck(h.host.merges[len(h.host.merges)-1], h) }
		h.turn(0)
		h.turn(2 * time.Minute)
		if hold {
			h.writes(orchestrator.Person, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Hold = ptr(true) }))
		}
		h.turn(2 * time.Minute)
		h.wants(name+", before", "wi-2", orchestrator.PhaseReview, "", 1)
		h.turn(11 * time.Minute)
		if !hold {
			h.asks(name, "wi-1")
		}
		h.turn(2 * time.Minute)
		h.wants(name, "wi-2", orchestrator.PhaseDone, "", len(h.host.merges))
	}
}

// A question from before the landing began is not about it.
func TestLandOneAtATimeWithAnOlderQuestion(t *testing.T) {
	h := twoReady(t)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Conflict = gitprov.LandConflictComputing })
	h.host.set(landRunB, func(f *orchestrator.LandFacts) { f.Read.Checks, f.Read.ChecksMoving = gitprov.LandChecksPending, true })
	for range 5 {
		h.turn(10 * time.Minute)
	}
	h.asks("computing", "wi-1")
	h.host.facts[landRunA], h.host.facts[landRunB] = landPR(landRunA, 7), landPR(landRunB, 8)
	h.host.lands, h.host.answer = false, gitprov.MergeStarted
	h.turn(10 * time.Minute)
	if n := len(h.landings()); n != 1 {
		t.Errorf("%d landings into one base", n)
	}
}

// A person's cancel wins over a landing that has not merged, and loses to one
// that has: whichever the daemon finds at the host is what the item reads.
func TestLandCancelledByAPerson(t *testing.T) {
	cancel := cancelOp("wi-1", "not wanted")
	settled := func(h *landHarness, when string, phase orchestrator.Phase, merges int) {
		h.t.Helper()
		h.turn(20 * time.Minute)
		h.wants(when, "wi-1", phase, "", merges)
		for _, it := range h.landings() {
			if it.Outcome == "" {
				h.t.Errorf("%s: a landing stays open", when)
			}
		}
		if q := h.questions(); len(q) != 0 {
			h.t.Errorf("%s: asked %+v", when, q)
		}
	}
	t.Run("before the merge", func(t *testing.T) {
		h := oneReady(t)
		h.host.before = func(n int) {
			if n == 2 {
				h.writes(orchestrator.Session, cancel)
			}
		}
		h.turn(0)
		h.turn(time.Minute)
		settled(h, "then", orchestrator.PhaseCancelled, 0)
	})
	t.Run("hours into a landing that waits", func(t *testing.T) {
		h := oneReady(t)
		h.host.lands, h.host.answer = false, ""
		h.host.err = httpjson.NewServiceAnswer(http.StatusServiceUnavailable, nil, []byte(`{"reason":"rate-limited"}`))
		for range 3 {
			h.turn(time.Hour)
		}
		merges := len(h.host.merges)
		h.writes(orchestrator.Person, cancel)
		h.turn(time.Minute)
		settled(h, "then", orchestrator.PhaseCancelled, merges)
	})
	t.Run("inside the merge", func(t *testing.T) {
		h := oneReady(t)
		h.host.merging = func() { h.writes(orchestrator.Person, cancel) }
		_ = h.cycle(0)
		settled(h, "then", orchestrator.PhaseDone, 1)
		if w, _ := h.state().Item("wi-1"); w.Note == "not wanted" {
			t.Error("a merged item says it is not wanted")
		}
	})
	t.Run("while the host still merges", func(t *testing.T) {
		h := oneReady(t)
		h.host.lands, h.host.answer = false, gitprov.MergeStarted
		h.turn(0)
		h.writes(orchestrator.Person, cancel)
		h.restart()
		h.turn(time.Minute)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
		settled(h, "then", orchestrator.PhaseDone, 1)
	})
	for name, restarts := range map[string]bool{"late in an old landing": false, "late in an old landing, then a restart": true} {
		t.Run(name, func(t *testing.T) {
			h := oneReady(t)
			h.host.lands, h.host.answer = false, ""
			h.host.err = httpjson.NewServiceAnswer(http.StatusServiceUnavailable, nil, []byte(`{"reason":"rate-limited"}`))
			h.turn(0)
			h.host.answer, h.host.err = gitprov.MergeStarted, nil
			h.turn(time.Hour)
			h.writes(orchestrator.Person, cancel)
			if restarts {
				h.restart()
			}
			h.turn(time.Minute)
			h.turn(2 * time.Minute)
			h.wants("while the host merges", "wi-1", orchestrator.PhaseCancelled, orchestrator.LandStepMerge, 2)
			h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
			settled(h, "then", orchestrator.PhaseDone, 2)
		})
	}
	t.Run("merged, and what is left cannot be filed", func(t *testing.T) {
		h, _ := oneJudged(t)
		withFollowUps(h)
		h.pick(landPick())
		h.host.merging = func() { h.writes(orchestrator.Person, cancel) }
		_ = h.cycle(0)
		backlog := h.tick.Nodes
		h.tick.Nodes = nil
		for range 3 {
			h.turn(10 * time.Minute)
		}
		if q := h.asks("unfiled", "wi-1", "cancelled", "is merged", "backlog"); strings.Contains(q.Question, "cannot be read") {
			t.Errorf("it says the merge is not known: %q", q.Question)
		}
		h.tick.Nodes = backlog
		settled(h, "then", orchestrator.PhaseDone, 1)
	})
	t.Run("while nothing can be read", func(t *testing.T) {
		h := oneReady(t)
		h.host.lands, h.host.answer = false, gitprov.MergeStarted
		h.turn(0)
		h.writes(orchestrator.Person, cancel)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read, f.ReadErr = gitprov.LandRead{}, errors.New("no answer") })
		for range 5 {
			h.turn(10 * time.Minute)
		}
		h.asks("unread", "wi-1", "cancelled", "whether it merged cannot be read", "no answer")
		if h.landings()[0].Outcome != "" {
			t.Error("it was settled with the host unread")
		}
		h.host.set(landRunA, func(f *orchestrator.LandFacts) {
			*f = landPR(landRunA, 7)
			f.Read.PR.State = gitprov.PRMerged
		})
		settled(h, "then", orchestrator.PhaseDone, 1)
	})
	t.Run("a draft marked ready goes back at once", func(t *testing.T) {
		h, _ := oneJudged(t)
		h.pick(landPick())
		h.host.drafting = func(bool) error {
			h.host.drafting = nil
			h.writes(orchestrator.Person, cancel)
			return nil
		}
		h.turn(0)
		h.turn(2 * time.Minute)
		h.drafted("then", false, true)
		settled(h, "then", orchestrator.PhaseCancelled, 0)
	})
}
