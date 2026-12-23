package orchestrator_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/stalled"
)

var foldNow = time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)

var bumpCaps = orchestrator.Caps{MaxRunning: 5, MaxPerCycle: 5, SpawnPerMinute: 5, SpawnPerHour: 50, SpawnPerDay: 50}

// bumping is an item with a bump going, after the given attempts of its own.
func bumping(t *testing.T, attempts int) orchestrator.State {
	t.Helper()
	return startBump(t, bumpState(t, foldNow, attempts), foldNow, &followUps{})
}

func bumpReport(o orchestrator.Outcome, ready bool) orchestrator.RunReport {
	return orchestrator.RunReport{RunID: bumpRun, Started: true, Finished: true, Outcome: o, PRNumber: 12, Ready: ready}
}

// foldBump folds one report and applies the ops as the tick does.
func foldBump(t *testing.T, s orchestrator.State, r orchestrator.RunReport) orchestrator.State {
	t.Helper()
	ops, err := orchestrator.FoldOps(s, []orchestrator.RunReport{r}, foldNow)
	if err != nil {
		t.Fatal(err)
	}
	return mustApply(t, s, orchestrator.Daemon, "d", foldNow, ops...)
}

func TestFoldBumpPendingKeepsReview(t *testing.T) {
	next := foldBump(t, bumping(t, 1), bumpReport(orchestrator.OutcomeReleasePending, false))
	w := next.WorkItems[0]
	if w.Phase != orchestrator.PhaseReview || w.Approved == nil || next.Intents[1].Outcome != orchestrator.OutcomeReleasePending {
		t.Fatalf("after a pending bump: %+v", w)
	}
	if w.Bump == nil || w.Bump.Tries != 1 || w.Bump.NextAt != foldNow.Add(15*time.Minute).Unix() || w.Bump.Done {
		t.Fatalf("bump %+v", w.Bump)
	}
}

func TestFoldBumpBlocksAfterEight(t *testing.T) {
	s := bumping(t, 1)
	s.WorkItems[0].Bump = &orchestrator.BumpState{Tries: 6}
	if w := foldBump(t, s, bumpReport(orchestrator.OutcomeReleasePending, false)).WorkItems[0]; w.Phase != orchestrator.PhaseReview {
		t.Fatalf("blocked at the seventh: %+v", w)
	}
	s.WorkItems[0].Bump = &orchestrator.BumpState{Tries: 7}
	w := foldBump(t, s, bumpReport(orchestrator.OutcomeReleasePending, false)).WorkItems[0]
	if w.Phase != orchestrator.PhaseBlocked || w.Approved != nil || w.Bump.Tries != 8 {
		t.Fatalf("after the eighth: %+v", w)
	}
	if !strings.Contains(w.Note, "java-api 1.2.0-abc") {
		t.Fatalf("note %q names no release", w.Note)
	}
}

func TestFoldBumpHaltBlocks(t *testing.T) {
	r := bumpReport(orchestrator.OutcomeRefused, false)
	r.Halt.Reason = "budget"
	w := foldBump(t, bumping(t, 1), r).WorkItems[0]
	if w.Phase != orchestrator.PhaseBlocked || !strings.Contains(w.Note, "budget") {
		t.Fatalf("after a halt: %+v", w)
	}
}

func TestFoldBumpFailureStartsNoRetry(t *testing.T) {
	for _, o := range []orchestrator.Outcome{orchestrator.OutcomeFailed, orchestrator.OutcomeCancelled} {
		next := foldBump(t, bumping(t, 1), bumpReport(o, false))
		if w := next.WorkItems[0]; w.Phase != orchestrator.PhaseBlocked || w.Note == "" {
			t.Fatalf("after %s: %+v", o, w)
		}
		if got := orchestrator.Plan(next, orchestrator.RunView{}, bumpCaps, foldNow); len(got) != 0 {
			t.Fatalf("after %s planned %+v", o, got)
		}
	}
}

// A person re-approves while the bump runs, and it fails: no fresh run may
// start beside the open pull request.
func TestFoldBumpReapprovedThenBlockedStartsNothing(t *testing.T) {
	s := bumping(t, 2)
	later := foldNow.Add(time.Minute)
	s = mustApply(t, s, orchestrator.Person, "owner", later, approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0])))
	next := foldBump(t, s, bumpReport(orchestrator.OutcomeFailed, false))
	if w := next.WorkItems[0]; w.Phase != orchestrator.PhaseBlocked || w.Approved != nil {
		t.Fatalf("%+v", w)
	}
	if got := orchestrator.Plan(next, orchestrator.RunView{}, bumpCaps, later); len(got) != 0 {
		t.Fatalf("planned %+v", got)
	}
}

// A refused launch is closed by Start, not by the fold.
func TestFoldBumpRefusalBlocks(t *testing.T) {
	refused := &followUps{refuse: fmt.Errorf("%w: not Fugaro's branch", orchestrator.ErrFollowUpRefused)}
	w := startBump(t, bumpState(t, foldNow, 1), foldNow, refused).WorkItems[0]
	if w.Phase != orchestrator.PhaseBlocked || !strings.Contains(w.Note, "not Fugaro's branch") {
		t.Fatalf("%+v", w)
	}
}

func TestFoldBumpReadySetsBumped(t *testing.T) {
	s := bumping(t, 1)
	up2 := s.WorkItems[1]
	up2.ID = "up2"
	s.WorkItems = append(s.WorkItems, up2)
	s.WorkItems[0].PublicationsFrom = append(s.WorkItems[0].PublicationsFrom, "up2:go-api")
	next := foldBump(t, s, bumpReport(orchestrator.OutcomeSucceeded, true))
	w := next.WorkItems[0]
	if w.Phase != orchestrator.PhaseReview || w.Bump == nil || !w.Bump.Done || !w.Bump.Bumped || len(next.Decisions) != 0 {
		t.Fatalf("%+v %+v", w, w.Bump)
	}
	if open, unbumped := orchestrator.UpstreamHolds(next, w); len(open)+len(unbumped) != 0 {
		t.Fatalf("still held: %v %v", open, unbumped)
	}
}

func TestFoldBumpDraftNotBumped(t *testing.T) {
	next := foldBump(t, bumping(t, 1), bumpReport(orchestrator.OutcomeSucceeded, false))
	w := next.WorkItems[0]
	if w.Phase != orchestrator.PhaseReview || !w.Bump.Done || w.Bump.Bumped || w.Approved != nil {
		t.Fatalf("%+v %+v", w, w.Bump)
	}
	if len(next.Decisions) != 1 || next.Decisions[0].WaitingOn != orchestrator.OnPerson || !strings.Contains(next.Decisions[0].Question, "--release-bump java-api") {
		t.Fatalf("decisions %+v", next.Decisions)
	}
}

// The draft's question is the stalled step's too, so it asks no second one and
// follows nothing up (R11 over D4949).
func TestStalledLeavesAFailedBumpAlone(t *testing.T) {
	for _, o := range []orchestrator.Outcome{orchestrator.OutcomeFailed, orchestrator.OutcomeSucceeded} {
		next := foldBump(t, bumping(t, 1), bumpReport(o, false))
		read := stalledOnce(12)
		read.Runs = []stalled.Run{{Outcome: "ready"}, {Outcome: "draft", ReleaseBump: true}}
		if d := stalled.Decide(stalled.PR{Runs: read.Runs, Unbumped: []string{"a/b#7"}}); d.Kind != stalled.Launch {
			t.Fatalf("the rule alone no longer launches: %+v", d)
		}
		seams := &stalledSeams{reads: map[string]orchestrator.StalledReading{"wi-1": read}}
		h := newHarness(t, next, foldNow)
		h.tick.Stalled = seams.seams()
		h.step()
		if after := h.state(); len(seams.launch) != 0 || len(after.Decisions) != len(next.Decisions) {
			t.Fatalf("after %s: launched %+v, decisions %+v", o, seams.launch, after.Decisions)
		}
	}
}

// A fresh pinned attempt takes the upstream's prerelease again, so it is bumped
// again; an unpinned follow-up stays on the pull request already bumped.
func TestBumpResetOnNewAttempt(t *testing.T) {
	for name, c := range map[string]struct {
		bumped, pinned, kept bool
	}{
		"fresh after bumped":     {bumped: true, pinned: true},
		"fresh after unbumped":   {pinned: true},
		"unpinned after bumped":  {bumped: true, kept: true},
		"unpinned after a draft": {},
	} {
		s := bumpState(t, foldNow, 1)
		s.WorkItems[0].Bump = &orchestrator.BumpState{Tries: 3, Done: true, Bumped: c.bumped}
		s.WorkItems[0].Phase = orchestrator.PhaseQueued
		op := intentDeclareOp("wi-1:2", bumpRun, orchestrator.SpecDigest(s.WorkItems[0]), foldNow)
		if c.pinned {
			op.WorkItem.Intent.PublicationInputs = bumpAction(s, foldNow).Spec.PublicationInputs
		}
		w := mustApply(t, s, orchestrator.Daemon, "d", foldNow, op).WorkItems[0]
		if (w.Bump != nil) != c.kept {
			t.Errorf("%s: bump %+v", name, w.Bump)
		}
	}
}

func TestBumpPatchIsTheDaemons(t *testing.T) {
	s := bumpState(t, foldNow, 1)
	op := orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Bump: &orchestrator.BumpState{Bumped: true}}}
	for _, class := range []orchestrator.Class{orchestrator.Person, orchestrator.Session} {
		if _, err := applyAs(t, s, class, "x", foldNow, op); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Errorf("%s: %v", class, err)
		}
	}
}

// padded is s grown past the size cap.
func padded(t *testing.T, s orchestrator.State) orchestrator.State {
	t.Helper()
	s = s.Clone()
	for i := range 24 {
		held := workItemOf("wi-old-" + twoDigits(i))
		held.Phase = orchestrator.PhaseBlocked
		held.Brief = strings.Repeat("filler ", 250)
		s.WorkItems = append(s.WorkItems, held)
	}
	if !orchestrator.OverCap(s) {
		t.Fatal("the node is under its cap")
	}
	return s
}

func TestFoldBumpOverCap(t *testing.T) {
	for _, r := range []orchestrator.RunReport{
		bumpReport(orchestrator.OutcomeReleasePending, false),
		bumpReport(orchestrator.OutcomeFailed, false),
		bumpReport(orchestrator.OutcomeSucceeded, false),
	} {
		foldBump(t, padded(t, bumping(t, 1)), r)
	}

	// The same writes on a normal attempt's outcome are not the fold's.
	s := bumpState(t, foldNow, 1)
	s.WorkItems[0].Phase = orchestrator.PhaseQueued
	s = mustApply(t, s, orchestrator.Daemon, "d", foldNow, intentDeclareOp("wi-1:2", bumpRun, orchestrator.SpecDigest(s.WorkItems[0]), foldNow))
	s = padded(t, s)
	long, clear := strings.Repeat("n", 400), true
	for name, spoil := range map[string]func(*orchestrator.WorkItemOp){
		"note":           func(w *orchestrator.WorkItemOp) { w.Note = &long },
		"clear approval": func(w *orchestrator.WorkItemOp) { w.ClearApproval, w.Note = &clear, &long },
		"bump": func(w *orchestrator.WorkItemOp) {
			w.Bump = &orchestrator.BumpState{Tries: 1 << 62, NextAt: 1 << 62, Done: true, Bumped: true}
		},
	} {
		op := intentOutcomeOp("wi-1:2", orchestrator.OutcomeFailed)
		spoil(op.WorkItem)
		if _, err := applyAs(t, s, orchestrator.Daemon, "d", foldNow, op); !errors.Is(err, orchestrator.ErrTooLarge) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A later draft asks again, though the first question is still on the node.
func TestFoldBumpSecondDraftAsksAgain(t *testing.T) {
	s := bumping(t, 1)
	s.Decisions = []orchestrator.Decision{{ID: "wi-1-stalled", Question: "the first", WaitingOn: orchestrator.OnPerson, At: foldNow}}
	next := foldBump(t, s, bumpReport(orchestrator.OutcomeSucceeded, false))
	if len(next.Decisions) != 2 || !strings.Contains(next.Decisions[1].Question, "--release-bump java-api") {
		t.Fatalf("decisions %+v", next.Decisions)
	}
}

// With both ids taken the outcome still lands: a duplicate add would refuse the
// whole patch every cycle.
func TestFoldBumpDraftWithBothIDsTaken(t *testing.T) {
	s := bumping(t, 1)
	for _, id := range []string{"wi-1-stalled", "wi-1-2-stalled"} {
		s.Decisions = append(s.Decisions, orchestrator.Decision{ID: id, Question: "standing", WaitingOn: orchestrator.OnPerson, At: foldNow})
	}
	next := foldBump(t, s, bumpReport(orchestrator.OutcomeSucceeded, false))
	if next.Intents[1].Outcome != orchestrator.OutcomeSucceeded || len(next.Decisions) != 2 {
		t.Fatalf("outcome %q, decisions %+v", next.Intents[1].Outcome, next.Decisions)
	}
}
