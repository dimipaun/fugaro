package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// The acceptance for the node that fills to its cap and cannot shrink: a
// terminal item an approval or the ladder's ledger held ages out by its
// retention (TerminalRetention) like any other, the compaction takes it when
// the node needs the room — "nothing droppable" is never the answer while such
// an item is there, whatever the hold's age — the cycle compacts for headroom
// below the cap rather than only at it, and a node its own live work fills says
// so and still takes the writes that move that work forward.

// capTick is a tick over one store, with the audit a real database gives it, so
// a test drives the compaction the cycle makes at its top and reads the report
// the loop's log is written from.
func capTick(t *testing.T, store orchestrator.Store, now time.Time, runs ...string) *orchestrator.Tick {
	t.Helper()
	f := gcpfake.NewRTDB(t)
	return &orchestrator.Tick{
		Store:    store,
		Runs:     &tickReader{},
		Launcher: &o6Launcher{},
		Mint:     (&o6Mint{t: t, runs: runs}).mint,
		Caps:     o6Caps(),
		Now:      clockAt(now),
		Notifier: &tickSink{},
		Audit:    mustAudit(t, rtdbClient(t, f), clockAt(now)),
	}
}

// heldTerminalState is a node at its size cap whose bulk is terminal work items
// an approval or the ladder's ledger holds, each older than TerminalRetention:
// the shape the owner's node grew into — 32786 bytes, most in work_items, and
// "nothing droppable" on every cycle — because the aging rule read the approval
// and the ledger as standing for ever, whatever the item's age.
func heldTerminalState(t *testing.T, now time.Time, n int) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	for i := range n {
		id := intentItemID(i)
		w := workItemOf(id)
		w.Phase = orchestrator.PhaseFailed
		w.Brief = strings.Repeat("abandoned days ago ", 40)
		w.RunID = fmt.Sprintf("20261106-%06d-abcd", i)
		// Half an approval and half a ledger: the two holds the aging rule used
		// to honour whatever the date.
		if i%2 == 0 {
			w.Approved = &orchestrator.Approval{
				By: "owner", At: now.Add(-30 * 24 * time.Hour),
				SpecDigest: orchestrator.SpecDigest(w), Attempts: orchestrator.ApprovalAttempts,
			}
		} else {
			w.Escalation = rebased(now.Add(-30*24*time.Hour), headA, 1)
		}
		s.WorkItems = append(s.WorkItems, w)
	}
	s = s.Clone()
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be at", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	return s
}

// TestCompactAgesOutAHeldTailAndTheCycleWritesAgain is the first acceptance: a
// node at its cap whose bulk is terminal items an approval or a ledger holds is
// exactly the one that reported "nothing droppable" and stopped the daemon, and
// it now comes back under the compact target through the cycle's own
// compaction, with the write after it landing.
//
// Mutation: hold an item for as long as the approval or the ledger stands (the
// rule before TerminalRetention) and the compaction drops nothing, the node
// stays at its cap, and both the target assertion and the write below fail.
func TestCompactAgesOutAHeldTailAndTheCycleWritesAgain(t *testing.T) {
	now := o6Now()
	s := heldTerminalState(t, now, 60)

	// The red state: before the fix the compaction reports no drop at all, which
	// is the line the owner's log carried.
	_, rep := orchestrator.Compact(s, now)
	if len(rep.Dropped) == 0 {
		t.Fatalf("the compaction of a node whose bulk is terminal items found nothing droppable: the aging rule still holds them for ever")
	}

	store := &compactStore{state: s, etag: "etag-0"}
	// The compaction keeps the held approvals longest, and a retry of one in this
	// same cycle would grow the node again: no room for a run, so none starts.
	tick := capTick(t, store, now)
	tick.Caps.MaxRunning = 0
	if _, err := tick.Step(context.Background()); err != nil {
		t.Fatalf("the cycle over a capped node ended as %v", err)
	}
	got := store.state
	if after := stateBytes(t, got); after > orchestrator.CompactTarget {
		t.Errorf("the node is %d bytes after the cycle, over the %d compact target", after, orchestrator.CompactTarget)
	}
	if len(rep.Aged) == 0 {
		t.Errorf("the compaction left no line for an aged item, and the whole tail aged out")
	}
	// The daemon resumes writing: a growing write lands once the node has room.
	if _, err := orchestrator.Apply(got, orchestrator.Patch{
		BaseRev: got.Rev,
		Ops:     []orchestrator.Op{{Op: orchestrator.OpFactSet, Fact: &orchestrator.FactOp{Key: "after-cap", Value: "the node takes writes again"}}},
	}, orchestrator.Actor{Class: orchestrator.Daemon, Now: now}); err != nil {
		t.Fatalf("the write after the compaction was refused: %v", err)
	}
}

// heldTailState is heldTerminalState with the holds placed age hours back
// instead of weeks: the same node, whose items carry no attempt at all and a
// hold `age` old, so a test can place the hold in any of the three bands —
// inside the grace (kept), past the grace but inside TerminalRetention (kept
// only while the node has room), and past both (kept until a compaction runs).
func heldTailState(t *testing.T, now time.Time, n int, age time.Duration) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	for i := range n {
		id := intentItemID(i)
		w := workItemOf(id)
		w.Phase = orchestrator.PhaseFailed
		w.Brief = strings.Repeat("held by a person ", 40)
		w.RunID = fmt.Sprintf("20261106-%06d-abcd", i)
		if i%2 == 0 {
			w.Approved = &orchestrator.Approval{
				By: "owner", At: now.Add(-age),
				SpecDigest: orchestrator.SpecDigest(w), Attempts: orchestrator.ApprovalAttempts,
			}
		} else {
			w.Escalation = rebased(now.Add(-age), headA, 1)
		}
		s.WorkItems = append(s.WorkItems, w)
	}
	s = s.Clone()
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be at", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	return s
}

// TestCompactKeepsAHeldItemInsideItsGraceAndTakesItPastItsRetention is the band
// below the one the review found open: an item a person or the ladder touched
// two hours ago is one somebody is still in the middle of, and the compaction
// keeps every one of them even at the cap, rather than taking work a person has
// just acted on. Past TerminalRetention the same node loses its tail.
//
// Mutation: read the grace in the shrink step as elapsed whatever the date and
// the young node loses its whole work list below.
func TestCompactKeepsAHeldItemInsideItsGraceAndTakesItPastItsRetention(t *testing.T) {
	now := o6Now()
	young := heldTailState(t, now, 60, 2*time.Hour)

	if got, rep := orchestrator.Compact(young, now); len(rep.Dropped) != 0 {
		t.Errorf("the compaction dropped %+v from a node whose holds all moved inside the grace", rep.Dropped)
	} else if len(got.WorkItems) <= 1 {
		t.Errorf("the compaction left %d item(s) of a node whose holds are young", len(got.WorkItems))
	}

	// The same node with the holds past the retention loses the tail.
	old := heldTailState(t, now, 60, 30*24*time.Hour)
	if _, rep := orchestrator.Compact(old, now); len(rep.Dropped) == 0 {
		t.Errorf("the compaction dropped nothing from a node whose holds are all past their retention")
	}
}

// TestCompactTakesAHoldPastItsGraceWhenTheNodeNeedsTheRoom is the window the
// review of the first fix found open: a node at its cap whose bulk is terminal
// items a standing approval or the ladder's ledger holds, each last moved
// inside TerminalRetention and past TerminalGrace. The retention pass keeps
// those while the node has room; the shrink step takes the oldest of them when
// it has none, because a node that cannot shrink refuses the very write its
// next fold needs — and the item is not lost with them, the report carries it
// (CompactReport.AgedEntries).
//
// Mutation: read the retention in the shrink step as well (agedOutForRoom as
// agedOut) and this compaction drops nothing and leaves the node at its cap.
func TestCompactTakesAHoldPastItsGraceWhenTheNodeNeedsTheRoom(t *testing.T) {
	now := o6Now()
	// Past the grace, inside the retention: 30 hours since the approval or the
	// ledger moved, 24 of them the grace.
	s := heldTailState(t, now, 60, 30*time.Hour)

	got, rep := orchestrator.Compact(s, now)
	if !rep.Reached {
		t.Fatalf("the compaction did not reach the %d-byte target from a node whose holds are past their grace: %+v", orchestrator.CompactTarget, rep)
	}
	if len(rep.Aged) == 0 {
		t.Fatal("the compaction aged nothing out of a node whose whole work list is held past its grace")
	}
	kept := len(got.WorkItems)
	if kept == 0 || kept >= len(s.WorkItems) {
		t.Fatalf("the compaction kept %d of %d items, and this case is about a node it has to take part of", kept, len(s.WorkItems))
	}
	// The room comes out of the ladder's items first and the approved retries
	// last, each oldest first, and the list is oldest-first.
	var want []string
	for _, approved := range []bool{false, true} {
		for _, w := range s.WorkItems {
			if (w.Approved != nil) == approved {
				want = append(want, w.ID)
			}
		}
	}
	want = want[len(want)-kept:]
	for _, w := range got.WorkItems {
		if !slices.Contains(want, w.ID) {
			t.Errorf("the compaction kept %s, and the room has to come out of it before %v", w.ID, want)
		}
	}
}

// A hold on new runs may last for days, and the approved retry it keeps waiting
// must outlive a compaction that has other room to take.
func TestCompactKeepsAnApprovedRetryThatWaits(t *testing.T) {
	now := o6Now()
	s := heldTailState(t, now, 60, 100*time.Hour)
	at := s.WorkItems[0].Approved.At
	for i := range s.WorkItems {
		if i > 0 {
			s.WorkItems[i].Approved = nil
		}
	}
	w := s.WorkItems[0]
	s.Intents = []orchestrator.Intent{{ID: orchestrator.IntentID(w.ID, 1), RunID: w.RunID, SpecDigest: orchestrator.SpecDigest(w), ApprovalAt: at, At: at, Outcome: orchestrator.OutcomeFailed}}
	got, rep := orchestrator.Compact(s, now)
	if kept, ok := got.Item(w.ID); !ok || kept.Approved == nil || !rep.Reached {
		t.Errorf("the approved retry is kept: %v, room was made: %v", ok, rep.Reached)
	}
	// One whose attempts are used up waits for nothing.
	second := s.Intents[0]
	second.ID = orchestrator.IntentID(w.ID, 2)
	s.Intents = append(s.Intents, second)
	if got, _ := orchestrator.Compact(s, now); len(got.WorkItems) > 0 && got.WorkItems[0].ID == w.ID {
		t.Error("an approval with no attempt left still keeps the item")
	}
}

// TestCompactKeepsLiveWorkQuestionsAndProtectedIntents is the second
// acceptance: whatever the compaction takes to reach its target, it never takes
// work in flight, an open question a person still owes an answer to, or an
// intent a spawn cap counts over — the three things the node exists for.
func TestCompactKeepsLiveWorkQuestionsAndProtectedIntents(t *testing.T) {
	now := o6Now()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	// A long tail the compaction may take: terminal items nothing waits on, each
	// with the attempt that stopped long enough ago to be past its grace.
	for i := range 50 {
		id := intentItemID(i)
		w := workItemOf(id)
		w.Phase = orchestrator.PhaseFailed
		w.Brief = strings.Repeat("abandoned tail ", 60)
		w.RunID = fmt.Sprintf("20261106-%06d-abcd", i)
		w.Attempts = 1
		w.RunID = fmt.Sprintf("20261101-%06d-abcd", len(s.WorkItems))
		s.WorkItems = append(s.WorkItems, w)
		s.Intents = append(s.Intents, reportedIntentFor(t, id, 1, now.Add(-48*time.Hour), now.Add(-48*time.Hour)))
	}
	// Work in flight: a run that has not reported, and the intent that keeps it.
	live, liveIntent := o6OpenItem("wi-live", "20261107-090000-abcd", now.Add(-time.Minute), now.Add(-30*time.Second))
	live.Brief = strings.Repeat("work in flight ", 60)
	s.WorkItems = append(s.WorkItems, live)
	s.Intents = append(s.Intents, liveIntent)
	// An open question a person still owes an answer to.
	s.Decisions = append(s.Decisions, orchestrator.Decision{
		ID: "ask-open", Question: strings.Repeat("what should happen here ", 8),
		WaitingOn: orchestrator.OnPerson, At: now.Add(-time.Hour),
	})
	// An intent inside the window a spawn cap counts over.
	window := intentFor(t, "wi-window", 1, now.Add(-time.Hour), now.Add(-time.Hour))
	s.Intents = append(s.Intents, window)
	s = s.Clone()
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be at", stateBytes(t, s), orchestrator.MaxStateBytes)
	}

	got, rep := orchestrator.Compact(s, now)
	if !rep.Reached {
		t.Fatalf("the compaction did not reach the %d-byte target: %+v", orchestrator.CompactTarget, rep)
	}
	if len(rep.Aged) == 0 {
		t.Fatal("the compaction aged nothing out of a node that was mostly abandoned items")
	}
	if _, ok := got.Item("wi-live"); !ok {
		t.Error("the compaction aged out the item whose run has not reported")
	}
	if _, ok := got.Decision("ask-open"); !ok {
		t.Error("the compaction dropped the open question a person still owes an answer to")
	}
	ids := intentIDs(got)
	for _, id := range []string{orchestrator.IntentID("wi-live", 1), window.ID} {
		if !slices.Contains(ids, id) {
			t.Errorf("the compaction evicted the intent %s, which a run in flight or a spawn cap still reads", id)
		}
	}
	if _, err := orchestrator.EncodeState(got); err != nil {
		t.Fatalf("the state the compaction produced is not one this release reads back: %v", err)
	}
}

// pastNinetyPercentState is a node between the ninety-percent line and the cap,
// past its compact target, whose bulk is a tail of abandoned items: the case
// the cycle compacts for headroom before the node ever fills.
func pastNinetyPercentState(t *testing.T, now time.Time) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	line := 90 * orchestrator.MaxStateBytes / 100
	for i := 0; stateBytes(t, s) <= line; i++ {
		id := intentItemID(i)
		w := workItemOf(id)
		w.Phase = orchestrator.PhaseFailed
		w.Brief = strings.Repeat("abandoned ", 60)
		w.RunID = fmt.Sprintf("20261106-%06d-abcd", i)
		w.Attempts = 1
		s.WorkItems = append(s.WorkItems, w)
		s.Intents = append(s.Intents, reportedIntentFor(t, id, 1, now.Add(-48*time.Hour), now.Add(-48*time.Hour)))
	}
	s = s.Clone()
	if stateBytes(t, s) > orchestrator.MaxStateBytes {
		t.Fatalf("the node under test is %d bytes, over the %d cap, and this test is about one under it", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	return s
}

// TestCycleCompactsPastTheNinetyPercentLine is the third acceptance: a node
// that has crossed the ninety-percent line the doctor warns at, still under its
// cap, is compacted by the cycle before it fills — so the fold that would cross
// the cap meets a node with room rather than the fence.
//
// Mutation: compact only once OverCap and this node is skipped, so the write
// the cycle derives meets a node that is one write from full.
func TestCycleCompactsPastTheNinetyPercentLine(t *testing.T) {
	now := o6Now()
	s := pastNinetyPercentState(t, now)
	if before := stateBytes(t, s); before <= 90*orchestrator.MaxStateBytes/100 {
		t.Fatalf("the node under test is %d bytes, under the ninety-percent line it is meant to be past", before)
	}

	store := &compactStore{state: s, etag: "etag-0"}
	tick := capTick(t, store, now)
	rep, err := tick.Step(context.Background())
	if err != nil {
		t.Fatalf("the cycle over a node past the ninety-percent line ended as %v", err)
	}
	if after := stateBytes(t, store.state); after > orchestrator.CompactTarget {
		t.Errorf("the node is %d bytes after the cycle, over the %d compact target", after, orchestrator.CompactTarget)
	}
	if len(rep.Capped) != 0 || len(rep.Overflow) != 0 {
		t.Errorf("the cycle met a node past the ninety-percent line as capped or overflowing: %+v %+v", rep.Capped, rep.Overflow)
	}
}

// liveOnlyState is a node whose only content is work in flight — items with a
// run that has not reported — sized to land between the compact target and the
// cap: nothing a compaction may drop, and the shape the cycle must name rather
// than silently fail over.
func liveOnlyState(t *testing.T, now time.Time, items int) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	for i := range items {
		id := "wi-run-" + twoDigits(i)
		w, it := o6OpenItem(id, fmt.Sprintf("20261107-0900%02d-abcd", i), now.Add(-10*time.Minute), now.Add(-5*time.Minute))
		w.Brief = strings.Repeat("work in flight ", 90)
		s.WorkItems = append(s.WorkItems, w)
		s.Intents = append(s.Intents, it)
	}
	return s.Clone()
}

// reviewOnlyState is a node at its size cap whose bulk is items waiting on a
// merge: live work, which no compaction may drop inside ReviewIdle — so the node cannot shrink until the read that finishes the items
// runs. It is the shape the merge read has to reach even at the cap, and the
// reports the runs of those items left are handed back with it.
func reviewOnlyState(t *testing.T, now time.Time, n int) (orchestrator.State, []orchestrator.RunReport) {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	approvedAt := now.Add(-2 * 24 * time.Hour)
	reports := make([]orchestrator.RunReport, 0, n)
	for i := range n {
		id := intentItemID(i)
		runID := fmt.Sprintf("20261107-%06d-abcd", i)
		w := workItemOf(id)
		w.Repo = mergeRepo
		w.Phase = orchestrator.PhaseReview
		w.Brief = strings.Repeat("waiting on a merge ", 40)
		w.RunID = runID
		w.Attempts = 1
		w = o6ApprovedBy(w, approvedAt)
		s.WorkItems = append(s.WorkItems, w)
		s.Intents = append(s.Intents, mergeAttempt(w, runID, orchestrator.OutcomeSucceeded))
		reports = append(reports, mergeReport(runID, i+1))
	}
	s = s.Clone()
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be at", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	return s, reports
}

// TestMergeReadFinishesACappedNodesReviewItemsAndTheNextCycleCompactsIt is the
// fifth acceptance: a node at its cap whose bulk is items in `review` whose pull
// requests have merged. Skipping such a node with its items is a node that never
// shrinks — the read that would move them to `done` is the only thing that can,
// and the write it lands is one the fence admits because it shrinks — so the
// cycle reads it, the items go terminal, and the cycle after that compacts the
// node back under its target.
//
// Mutation: skip an over-cap node in mergeWaits (the rule before this change)
// and the items stay in `review`, the second cycle's compaction finds nothing
// droppable, and both assertions fail.
func TestMergeReadFinishesACappedNodesReviewItemsAndTheNextCycleCompactsIt(t *testing.T) {
	now := o6Now()
	s, reports := reviewOnlyState(t, now, 60)

	store := &compactStore{state: s, etag: "etag-0"}
	tick := capTick(t, store, now)
	reads := &mergeReader{
		open:     map[string]map[int]bool{},
		noList:   map[string]bool{},
		states:   map[string]orchestrator.MergeState{},
		listErr:  map[string]error{},
		stateErr: map[string]error{},
	}
	for i := range 60 {
		reads.states[mergeKey(mergeRepo, i+1)] = orchestrator.MergeMerged
	}
	tick.Merge = orchestrator.MergeWaitSeams{Reader: reads, Log: &mergeLines{}}
	tick.Runs.(*tickReader).reports = reports
	tick.Land.Host = ownHost{&landHost{}, &harness{reader: tick.Runs.(*tickReader)}, 0}

	rep, err := tick.Step(context.Background())
	if err != nil {
		t.Fatalf("the cycle over a capped node of items waiting on a merge ended as %v", err)
	}
	if rep.Merged != 60 {
		t.Fatalf("the merge read moved %d item(s) of the 60 whose pull requests had merged", rep.Merged)
	}
	for i := range 60 {
		if got, ok := store.state.Item(intentItemID(i)); !ok || got.Phase != orchestrator.PhaseDone {
			t.Fatalf("the item %s reads back as %+v, and its pull request merged", intentItemID(i), got)
		}
	}
	// The items are terminal now but a cycle compacts at its top, so this cycle
	// leaves the node where the merge put it: still over its target, and the
	// next cycle is the one that has to bring it under.
	if after := stateBytes(t, store.state); after <= orchestrator.CompactTarget {
		t.Fatalf("the node is %d bytes after the merge, under the %d target, so the cycle after it proves nothing", after, orchestrator.CompactTarget)
	}

	// The next cycle: the same node, now a tail of terminal items a compaction
	// may take.
	if _, err := tick.Step(context.Background()); err != nil {
		t.Fatalf("the cycle after the merge ended as %v", err)
	}
	if after := stateBytes(t, store.state); after > orchestrator.CompactTarget {
		t.Errorf("the node is %d bytes after the cycle following the merge, over the %d compact target", after, orchestrator.CompactTarget)
	}
}

// TestAFullNodeOfLiveWorkSaysSoAndStillFolds is the fourth acceptance: a node
// its own live work fills, past its target with nothing droppable, is named on
// the report — OverTarget under the cap, Capped at it — and every fold of a
// run that reported lands, whatever it reported: the fence admits the write
// that ends an attempt by the outcome it records (patch.go's foldWrite), and
// refuses only a patch that grows the node with something it does not already
// carry.
//
// Mutation: skip the fold over an over-target node (the rule before this
// change) or refuse every patch that grows one (the fence before foldWrite) and
// the run that reported stays unfolded and the node stops moving.
func TestAFullNodeOfLiveWorkSaysSoAndStillFolds(t *testing.T) {
	now := o6Now()
	const runID = "20261107-090000-abcd" // the first item liveOnlyState builds

	t.Run("past the target, under the cap", func(t *testing.T) {
		s := liveOnlyState(t, now, 14)
		if orchestrator.OverCap(s) || stateBytes(t, s) <= orchestrator.CompactTarget {
			t.Fatalf("the node under test is %d bytes, and this case is about one between the %d target and the %d cap", stateBytes(t, s), orchestrator.CompactTarget, orchestrator.MaxStateBytes)
		}

		store := &compactStore{state: s, etag: "etag-0"}
		tick := capTick(t, store, now)
		reader := tick.Runs.(*tickReader)
		reader.reports = []orchestrator.RunReport{{
			RunID: runID, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded,
		}}
		rep, err := tick.Step(context.Background())
		if err != nil {
			t.Fatalf("the cycle over a node of work in flight ended as %v", err)
		}
		if len(rep.OverTarget) != 1 || rep.OverTarget[0].Node != "state" {
			t.Errorf("the cycle named %+v, and a node past its target with nothing droppable is named OverTarget", rep.OverTarget)
		}
		if rep.Folded != 1 {
			t.Errorf("the cycle folded %d run(s), and the node's own run reported and its write shrinks the node", rep.Folded)
		}
		if got, ok := store.state.Item("wi-run-aa"); !ok || got.Phase != orchestrator.PhaseDone {
			t.Errorf("the node's item reads back as %+v, and the run that reported succeeded", got)
		}
	})

	t.Run("at the cap", func(t *testing.T) {
		// Every report a run can make, because only one of them shrinks the
		// node: the `failed` fold and the `succeeded` fold that leaves a pull
		// request grow it by the outcome they record, and a fence that refused
		// those is a node whose items stay `running` and whose work never moves.
		for _, tc := range []struct {
			name     string
			outcome  orchestrator.Outcome
			prNumber int
			want     orchestrator.Phase
		}{
			{"a run that failed", orchestrator.OutcomeFailed, 0, orchestrator.PhaseFailed},
			{"a run that succeeded with a pull request", orchestrator.OutcomeSucceeded, 12, orchestrator.PhaseReview},
			{"a run that succeeded with none", orchestrator.OutcomeSucceeded, 0, orchestrator.PhaseDone},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := liveOnlyState(t, now, 40)
				if !orchestrator.OverCap(s) {
					t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be at", stateBytes(t, s), orchestrator.MaxStateBytes)
				}

				store := &compactStore{state: s, etag: "etag-0"}
				tick := capTick(t, store, now)
				reader := tick.Runs.(*tickReader)
				reader.reports = []orchestrator.RunReport{{
					RunID: runID, Started: true, Finished: true,
					Outcome: tc.outcome, PRNumber: tc.prNumber,
				}}
				rep, err := tick.Step(context.Background())
				if err != nil {
					t.Fatalf("the cycle over a capped node of work in flight ended as %v", err)
				}
				if len(rep.Capped) != 1 || rep.Capped[0].Node != "state" {
					t.Errorf("the cycle named %+v, and a node at its cap with nothing droppable is named Capped", rep.Capped)
				}
				if rep.Folded != 1 {
					t.Errorf("the cycle folded %d run(s) of the one that reported (%+v): the fold's own write is what ends the attempt and makes the item terminal", rep.Folded, rep.Overflow)
				}
				if got, ok := store.state.Item("wi-run-aa"); !ok || got.Phase != tc.want {
					t.Errorf("the node's item reads back as %+v, and the run's outcome moves it to %s", got, tc.want)
				}
			})
		}
	})
}

// idleReviewState is a node over its target of long-idle review items beside
// the ones that must stay (#7213).
func idleReviewState(t *testing.T, now time.Time) orchestrator.State {
	t.Helper()
	s := o6Node(t, now)
	s.WorkItems = nil
	add := func(id string, age time.Duration, edit func(*orchestrator.WorkItem)) {
		w := workItemOf(id)
		w.Phase = orchestrator.PhaseReview
		w.Brief = strings.Repeat("x", 1900)
		w.Attempts = 1
		w.RunID = fmt.Sprintf("20261101-%06d-abcd", len(s.WorkItems))
		if edit != nil {
			edit(&w)
		}
		s.WorkItems = append(s.WorkItems, w)
		s.Intents = append(s.Intents, orchestrator.Intent{ID: orchestrator.IntentID(id, 1), RunID: w.RunID, At: now.Add(-age), ApprovalAt: now.Add(-age), SpecDigest: orchestrator.SpecDigest(w), Outcome: orchestrator.OutcomeSucceeded})
	}
	idle := orchestrator.ReviewIdle + time.Hour
	add("young", orchestrator.ReviewIdle-time.Hour, nil)
	add("asked", idle, nil)
	add("asked-later", idle, nil)
	add("held", idle, nil)
	add("from-issue", idle, func(w *orchestrator.WorkItem) { w.External = "github:owner/repo#7" })
	add("from-plan", idle, func(w *orchestrator.WorkItem) { w.PlanTask = "some-plan/from-plan" })
	add("open-run", idle, nil)
	s.Intents[len(s.Intents)-1].Outcome = ""
	for i := range 6 {
		add(fmt.Sprintf("idle-%d", i), idle, nil)
	}
	s.Decisions = []orchestrator.Decision{
		{ID: orchestrator.StalledQuestionID("asked"), Question: "?", WaitingOn: orchestrator.OnPerson, At: now},
		{ID: orchestrator.StalledQuestionID("asked-later-2"), Question: "?", WaitingOn: orchestrator.OnPerson, At: now},
	}
	s.Facts = map[string]orchestrator.Fact{orchestrator.HoldFactKey("held"): {Value: "wait", By: orchestrator.Person}}
	return s
}

var keptInReview = []string{"young", "asked", "asked-later", "held", "from-issue", "from-plan", "open-run"}

func TestCompactTakesOnlyLongIdleReviewItems(t *testing.T) {
	now := o6Now()
	s := idleReviewState(t, now)
	// With nobody's word that nothing references them, review items stay.
	if _, rep := orchestrator.Compact(s, now); len(rep.Aged) != 0 {
		t.Errorf("aged %+v with the references unread", rep.Aged)
	}
	var all []string
	for _, w := range s.WorkItems {
		all = append(all, w.ID)
	}
	got, rep := orchestrator.Compact(s, now, all...)
	for _, id := range keptInReview {
		if _, ok := got.Item(id); !ok {
			t.Errorf("the compaction dropped %s", id)
		}
	}
	if len(rep.Aged) == 0 || rep.Aged[0].ID != "idle-0" || rep.Aged[0].Outcome != string(orchestrator.PhaseReview) {
		t.Errorf("aged %+v, want the idle review items, oldest first", rep.Aged)
	}
}

type otherOrchestrators struct {
	states []orchestrator.State
	err    error
}

func (o otherOrchestrators) Orchestrators(context.Context) ([]string, error) {
	return []string{"orchestrator-b"}, nil
}

func (o otherOrchestrators) Shards(_ context.Context, id string) ([]orchestrator.State, error) {
	if id != "orchestrator-b" {
		return nil, o.err
	}
	return o.states, o.err
}

func TestDaemonKeepsAReviewItemAnotherOrchestratorDependsOn(t *testing.T) {
	now := o6Now()
	far := o6Node(t, now)
	w := workItemOf("waits")
	w.DependsOn = []string{"orchestrator-a/idle-0"}
	far.WorkItems = []orchestrator.WorkItem{w}
	for _, readErr := range []error{nil, errors.New("unreadable")} {
		store := &compactStore{state: idleReviewState(t, now), etag: "etag-0"}
		tick := capTick(t, store, now)
		tick.Cross = otherOrchestrators{states: []orchestrator.State{far}, err: readErr}
		if _, err := tick.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, ok := store.state.Item("idle-0"); !ok {
			t.Errorf("read error %v: dropped the item another orchestrator depends on", readErr)
		}
		if _, ok := store.state.Item("idle-1"); ok != (readErr != nil) {
			t.Errorf("read error %v: idle-1 kept=%v", readErr, ok)
		}
	}
}

// Over the cap a landing that was called off still ends its attempt, and no
// other landing step grows the node.
func TestACalledOffLandingEndsOverTheCap(t *testing.T) {
	now := o6Now()
	s, _ := reviewOnlyState(t, now, 60)
	s.SchemaVersion = 10
	w := s.WorkItems[0]
	it := &s.Intents[0]
	it.Kind, it.Outcome, it.PR, it.Base, it.TaskDigest = orchestrator.IntentLand, "", 1, "main", ""
	for step, lands := range map[string]bool{orchestrator.LandStepCalledOff: true, orchestrator.LandStepMerge: false} {
		op := intentOutcomeOp(it.ID, orchestrator.OutcomeFailed)
		op.WorkItem.Landing = &orchestrator.Landing{Step: step, At: now}
		_, err := applyAs(t, s, orchestrator.Daemon, "d", now, op)
		if lands != (err == nil) || !lands && !errors.Is(err, orchestrator.ErrTooLarge) {
			t.Errorf("%s of %s: %v", step, w.ID, err)
		}
	}
}

// A run that names no pull request stops its item over the cap too, or its end
// would never be written.
func TestANoPullRequestStopLandsOverTheCap(t *testing.T) {
	now := o6Now()
	s, _ := reviewOnlyState(t, now, 60)
	it := &s.Intents[0]
	// With no approval to take off, the note makes the node grow.
	it.Outcome, s.WorkItems[0].Approved, s.WorkItems[0].SpentApprovalAt = "", nil, &now
	for phase, lands := range map[orchestrator.Phase]bool{orchestrator.PhaseBlocked: true, orchestrator.PhaseDone: false} {
		op := intentOutcomeOp(it.ID, orchestrator.OutcomeSucceeded)
		off, note := true, "its run names no pull request"
		op.WorkItem.Phase, op.WorkItem.Note, op.WorkItem.ClearApproval = &phase, &note, &off
		if _, err := applyAs(t, s, orchestrator.Daemon, "d", now, op); lands != (err == nil) || !lands && !errors.Is(err, orchestrator.ErrTooLarge) {
			t.Errorf("%s: %v", phase, err)
		}
	}
}
