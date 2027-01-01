package orchestrator_test

//fugaro:labels orchestrator

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// usedUpState is the plan demo with wi-1, whose approval's two runs are used,
// and wi-2, which nobody approved.
func usedUpState(t *testing.T) orchestrator.State {
	t.Helper()
	s := planState(t, kindNow, "demo", "wi-1", "wi-2")
	s.SchemaVersion = 10
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{approveOp("wi-1", orchestrator.SpecDigest(itemNow(t, s, "wi-1")))}},
		orchestrator.Actor{Class: orchestrator.Session, Name: "owner", Now: kindNow, RunsPerTask: 2})
	if err != nil {
		t.Fatal(err)
	}
	return mustDeclare(t, mustDeclare(t, next, "wi-1", orchestrator.IntentRun), "wi-1", orchestrator.IntentRun)
}

func approveAs(t *testing.T, s orchestrator.State, class orchestrator.Class, id string) (orchestrator.State, error) {
	t.Helper()
	return applyAs(t, s, class, "owner", kindNow.Add(time.Hour), approveOp(id, orchestrator.SpecDigest(itemNow(t, s, id))))
}

// onlyAPerson checks that no other class approves id by either op, and that a
// person does and so starts the count again.
func onlyAPerson(t *testing.T, s orchestrator.State, id string) {
	t.Helper()
	for _, class := range orchestrator.Classes {
		next, err := approveAs(t, s, class, id)
		if class == orchestrator.Person {
			if err != nil || itemNow(t, next, id).Approved == nil || itemNow(t, next, id).RunsSpent {
				t.Fatalf("a person's approval of %s: %v", id, err)
			}
			edited := mustApply(t, next, orchestrator.Session, "owner", kindNow.Add(time.Hour), upsertOp(id, func(op *orchestrator.WorkItemOp) { op.Brief = ptr("Another way.") }))
			if _, err := approveAs(t, edited, orchestrator.Session, id); err != nil {
				t.Errorf("a session's approval with the person's runs left: %v", err)
			}
			continue
		}
		var spent *orchestrator.RunsSpentError
		if !errors.Is(err, orchestrator.ErrActorNotAllowed) || class == orchestrator.Session && !errors.As(err, &spent) {
			t.Errorf("a %s approved %s again: %v", class, id, err)
		}
		next, err = applyAs(t, s, class, "owner", kindNow.Add(time.Hour), planApproveOp("demo", planItems(t, s, id)...))
		if err == nil && itemNow(t, next, id).Approved != nil || err == nil && class != orchestrator.Session {
			t.Errorf("a %s approved %s again with its plan: %v", class, id, err)
		}
	}
}

func TestOnlyAPersonApprovesAgain(t *testing.T) {
	s := usedUpState(t)
	if w := itemNow(t, s, "wi-1"); !s.NeedsOwner(w) || s.NeedsOwner(itemNow(t, s, "wi-2")) {
		t.Errorf("who needs the owner: %+v", s.WorkItems)
	}
	onlyAPerson(t, s, "wi-1")
}

// A session approves the rest of the plan, and leaves no "its spec changed" fact.
func TestPlanApproveSkipsAUsedUpItem(t *testing.T) {
	s := usedUpState(t)
	stale := planItems(t, s, "wi-1", "wi-2")
	s = mustApply(t, s, orchestrator.Session, "owner", kindNow, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Brief = ptr("Another way.") }))
	s = mustApply(t, s, orchestrator.Session, "owner", kindNow, planApproveOp("demo", stale...))
	if itemNow(t, s, "wi-1").Approved != nil || itemNow(t, s, "wi-2").Approved == nil || len(skipSentences(s)) != 0 {
		t.Errorf("%+v, facts %v", s.WorkItems, s.Facts)
	}
}

// Nothing a session may do to the item makes its next approval a first one.
func TestNoWayRoundTheOwnersApproval(t *testing.T) {
	edit := func(change func(*orchestrator.WorkItemOp)) func(*testing.T, orchestrator.State) orchestrator.State {
		return func(t *testing.T, s orchestrator.State) orchestrator.State {
			return mustApply(t, s, orchestrator.Session, "owner", kindNow, upsertOp("wi-1", change))
		}
	}
	file := func(id string) orchestrator.Op {
		return upsertOp(id, func(op *orchestrator.WorkItemOp) {
			op.Title, op.Repo, op.Recipe, op.RigorTier = ptr("again"), ptr("owner/repo"), ptr("standard"), ptr("medium")
			op.Brief, op.Spec, op.PlanTask = ptr("Do it again."), ptr("demo"), ptr("demo/wi-1")
		})
	}
	cancel := orchestrator.Op{Op: orchestrator.OpWorkItemCancel, Cancel: &orchestrator.CancelOp{ID: "wi-1", Reason: "not now"}}
	archive := orchestrator.Op{Op: orchestrator.OpWorkItemArchive, Archive: &orchestrator.ArchiveOp{ID: "wi-1", Outcome: "stopped"}}
	for name, round := range map[string]func(*testing.T, orchestrator.State) orchestrator.State{
		"the brief edited":     edit(func(op *orchestrator.WorkItemOp) { op.Brief = ptr("Another way.") }),
		"the plan task edited": edit(func(op *orchestrator.WorkItemOp) { op.PlanTask = ptr("demo/other") }),
		"the approval taken back": edit(func(op *orchestrator.WorkItemOp) {
			op.ClearApproval = ptr(true)
		}),
		"paused and resumed": func(t *testing.T, s orchestrator.State) orchestrator.State {
			for _, hold := range []bool{true, false} {
				s = edit(func(op *orchestrator.WorkItemOp) { op.Hold = &hold })(t, s)
			}
			return s
		},
		"archived and filed again": func(t *testing.T, s orchestrator.State) orchestrator.State {
			s = mustApply(t, s, orchestrator.Session, "owner", kindNow, cancel, archive)
			// An item is not filed again while its intents are kept, which is a day.
			s.Intents = nil
			return mustApply(t, s, orchestrator.Session, "owner", kindNow, file("wi-1"))
		},
		"aged out and filed again": func(t *testing.T, s orchestrator.State) orchestrator.State {
			s = mustApply(t, s, orchestrator.Session, "owner", kindNow, cancel)
			for i := range 9 {
				w := itemNow(t, s, "wi-2")
				w.ID, w.PlanTask, w.Phase = fmt.Sprintf("old-%d", i), "", orchestrator.PhaseDone
				s.WorkItems = append(s.WorkItems, w)
			}
			s = orchestrator.Retain(s, kindNow.Add(30*24*time.Hour))
			if _, ok := s.Item("wi-1"); ok {
				t.Fatal("wi-1 did not age out")
			}
			s.Intents = nil
			return mustApply(t, s, orchestrator.Session, "owner", kindNow, file("wi-1"))
		},
		"blocked by the daemon": func(t *testing.T, s orchestrator.State) orchestrator.State {
			return mustApply(t, s, orchestrator.Daemon, "d", kindNow, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Phase = ptr(orchestrator.PhaseQueued) }),
				upsertOp("wi-1", func(op *orchestrator.WorkItemOp) {
					op.Phase, op.ClearApproval = ptr(orchestrator.PhaseBlocked), ptr(true)
				}))
		},
	} {
		t.Run(name, func(t *testing.T) { onlyAPerson(t, round(t, usedUpState(t)), "wi-1") })
	}
	t.Run("its plan task under another id", func(t *testing.T) {
		s := mustApply(t, usedUpState(t), orchestrator.Session, "owner", kindNow, file("again"))
		onlyAPerson(t, s, "again")
	})
}

// Whichever copy of an item a queue's move keeps, the mark is on it.
func TestAQueueMoveKeepsTheOwnersApproval(t *testing.T) {
	for _, spentIn := range []string{moveFrom, moveTo} {
		s := limitedState(t, 10, 2)
		spent := mustDeclare(t, mustDeclare(t, s, "wi-1", orchestrator.IntentRun), "wi-1", orchestrator.IntentRun)
		// The other queue's copy has more attempts, so it is the one that stands.
		other := s.Clone()
		other.WorkItems[0].Attempts = 9
		r := newMoveRig(t)
		for _, id := range []string{moveFrom, moveTo} {
			mine := other
			if id == spentIn {
				mine = spent
			}
			n := r.node(id, orchestrator.ShardState)
			at, etag, err := n.Load(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			at.SchemaVersion, at.WorkItems, at.Intents, at.Rev = 10, mine.WorkItems, mine.Intents, at.Rev+1
			if err := n.Save(t.Context(), at, etag); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := orchestrator.MoveQueue(t.Context(), rtdbClient(t, r.f), moveFrom, moveTo, orchestrator.RoleOrchestrator, false); err != nil {
			t.Fatal(err)
		}
		got, _, err := r.node(moveTo, orchestrator.ShardState).Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if w := itemNow(t, got, "wi-1"); w.Attempts != 9 || !w.RunsSpent {
			t.Errorf("used up in %s, the moved item is %+v", spentIn, w)
		}
	}
}

func TestASessionStillApproves(t *testing.T) {
	for name, s := range map[string]orchestrator.State{
		"after an edit with runs left": mustApply(t, mustDeclare(t, mustDeclare(t, limitedState(t, 10, 3), "wi-1", orchestrator.IntentRun), "wi-1", orchestrator.IntentRun),
			orchestrator.Session, "owner", kindNow, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Brief = ptr("Another way.") })),
		"for the first time": stateWithAQueuedItem(t, kindNow),
	} {
		if _, err := approveAs(t, s, orchestrator.Session, "wi-1"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPiecesAndTheirTaskNeedTheOwnerTogether(t *testing.T) {
	s := splitState(t, 4)
	// A piece that lost its approval before the count ran out shared it too.
	s = mustApply(t, s, orchestrator.Session, "owner", kindNow, upsertOp("b", func(op *orchestrator.WorkItemOp) { op.ClearApproval = ptr(true) }))
	for range 3 {
		if _, err := approveAs(t, s, orchestrator.Session, "b"); err != nil {
			t.Fatalf("b with runs left: %v", err)
		}
		s = mustDeclare(t, s, "a", orchestrator.IntentRun)
	}
	if left(itemNow(t, s, "wi-1")) != "0" {
		t.Fatalf("%s left", left(itemNow(t, s, "wi-1")))
	}
	for _, id := range []string{"a", "b", "wi-1"} {
		onlyAPerson(t, s, id)
	}
	// The owner's word for a piece is not one for the task.
	s, err := approveAs(t, s, orchestrator.Person, "a")
	if err != nil {
		t.Fatal(err)
	}
	onlyAPerson(t, s, "wi-1")
}

// An approval from before the limit covers two runs, and says it is used up with
// its spent approval. A node at version 9 has no room for the mark.
func TestAnOldApprovalNeedsTheOwnerToo(t *testing.T) {
	s := limitedState(t, 9, 5)
	s = mustDeclare(t, mustDeclare(t, s, "wi-1", orchestrator.IntentRun), "wi-1", orchestrator.IntentRun)
	edit := upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Brief = ptr("Another way.") })
	s = mustApply(t, s, orchestrator.Session, "owner", kindNow, edit)
	if itemNow(t, s, "wi-1").RunsSpent {
		t.Error("a version 9 node carries the mark")
	}
	onlyAPerson(t, s, "wi-1")
	s.SchemaVersion = 10
	onlyAPerson(t, s, "wi-1")
	// A queue's move clears the spent approval, after it takes the approval off.
	s = mustApply(t, s, orchestrator.Session, "owner", kindNow, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.ClearApproval = ptr(true) }))
	if !itemNow(t, s, "wi-1").RunsSpent {
		t.Error("the raised node does not carry the mark")
	}
}
