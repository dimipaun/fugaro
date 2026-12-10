package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// compactStore is a Store holding one state in memory, so a test can drive the
// tick over a node past its size target and see the write the compaction makes
// (how many, and the revision it lands at) without the database's own CAS
// wiring. Like the state node's store it is size-lenient (validate.go,
// encodeStateForStore), so the over-target node loads and a partial result
// saves.
type compactStore struct {
	state orchestrator.State
	etag  orchestrator.ETag
	saves int
}

func (n *compactStore) Load(context.Context) (orchestrator.State, orchestrator.ETag, error) {
	return n.state, n.etag, nil
}

func (n *compactStore) Save(_ context.Context, s orchestrator.State, etag orchestrator.ETag) error {
	if etag != n.etag {
		return orchestrator.ErrStateMoved
	}
	n.state = s
	n.saves++
	n.etag = orchestrator.ETag(fmt.Sprintf("etag-%d", n.saves))
	return nil
}

// lapsedWorkspaceState is a node past its size target whose bulk is n lapsed
// workspace-pause questions: the ones a breaker no longer reads and nothing
// else retires, which is the shape the live node grew into.
func lapsedWorkspaceState(t *testing.T, now time.Time, n int) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.Decisions = make([]orchestrator.Decision, 0, n)
	for i := range n {
		s.Decisions = append(s.Decisions, orchestrator.Decision{
			ID:        fmt.Sprintf("%s-20260101T%06dZ", orchestrator.WorkspaceDecisionID, i),
			Question:  strings.Repeat("the workspace refused; a person is asked to look ", 8),
			WaitingOn: orchestrator.OnPerson,
			At:        now.Add(-2 * time.Hour),
		})
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be over", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	return s
}

// runningProtectedState is a node past its size target whose bulk is work in
// flight: n running items, each with a run that has not reported and a brief
// large enough that the protected set is over the compact target on its own.
// Nothing here is droppable, which is what a compaction must not touch.
func runningProtectedState(t *testing.T, now time.Time, n int) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	for i := range n {
		id := "wi-run-" + twoDigits(i)
		w, it := o6OpenItem(id, fmt.Sprintf("20261107-0900%02d-abcd", i), now.Add(-10*time.Minute), now.Add(-5*time.Minute))
		w.Brief = strings.Repeat("protected ", 180)
		s.WorkItems = append(s.WorkItems, w)
		s.Intents = append(s.Intents, it)
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be over", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	// Cloned, so the state is in the shape a write leaves it in: the fields
	// Clone normalizes are the ones a byte count would otherwise move under a
	// compaction that drops nothing.
	return s.Clone()
}

// fullNode is a node over its size cap that no compaction brings back: its bulk
// is work a person approved and nothing has launched, and a compaction drops no
// approved item (archivable). The cycle meets it through the reading OverCap
// exists for and leaves it exactly where it stands, which is the case a node
// that must not hold the rest of the project back is about. Its last item is
// the one a plan starts from, so a cycle that launched nothing from this node
// is one that read the cap and not the item.
func fullNode(t *testing.T, now, approvedAt time.Time) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	for i := range 35 {
		s.WorkItems = append(s.WorkItems, approvedFiller("wi-filler-"+twoDigits(i), approvedAt))
	}
	s.WorkItems = append(s.WorkItems, approvedFiller("wi-approved", approvedAt))
	s = s.Clone()
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be over", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	if _, rep := orchestrator.Compact(s, now); len(rep.Dropped) != 0 {
		t.Fatalf("the node under test is compactable (%+v), so a cycle over it is not the case this test is about", rep.Dropped)
	}
	return s
}

// approvedFiller is one item a person approved over a brief long enough to fill
// a node on its own, and which nothing has launched: the approval stands, so a
// compaction drops none of it.
func approvedFiller(id string, approvedAt time.Time) orchestrator.WorkItem {
	w := workItemOf(id)
	w.Phase = orchestrator.PhaseFailed
	w.Brief = strings.Repeat("approved and never dropped ", 30)
	return o6ApprovedBy(w, approvedAt)
}

// nearCapLaunchState is the state node a cycle meets just under its size cap
// with a launch ready to go: its bytes are work a person approved and nothing
// has launched, so no compaction brings it back (fullNode's bulk), and the item
// the plan starts from is at the head of the list. It is the node whose own
// launch write is the write that would cross the cap, which is the case carry's
// compaction exists for.
func nearCapLaunchState(t *testing.T, now, approvedAt time.Time) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	s.WorkItems = append(s.WorkItems, o6Item("wi-main", orchestrator.PhaseQueued, approvedAt))
	// A tail of approved fillers, one byte of brief each, until the node sits
	// just under the cap; then the last filler's brief is grown to land it
	// exactly 64 bytes under the cap, so the launch's own write — an intent and
	// a run id — is the one that crosses it.
	for i := 0; stateBytes(t, s) < orchestrator.MaxStateBytes-1024; i++ {
		w := approvedFiller("wi-filler-"+twoDigits(i), approvedAt)
		w.Brief = "x"
		s.WorkItems = append(s.WorkItems, w)
	}
	s = s.Clone()
	tail := len(s.WorkItems) - 1
	add := orchestrator.MaxStateBytes - 64 - stateBytes(t, s)
	if add < 0 || len([]rune(s.WorkItems[tail].Brief))+add > orchestrator.MaxBriefRunes {
		t.Fatalf("the node is %d bytes with %d of brief to add, which this fixture cannot place", stateBytes(t, s), add)
	}
	s.WorkItems[tail].Brief += strings.Repeat("x", add)
	if got := stateBytes(t, s); got != orchestrator.MaxStateBytes-64 {
		t.Fatalf("the padded node is %d bytes, not the %d it must sit at", got, orchestrator.MaxStateBytes-64)
	}
	if _, rep := orchestrator.Compact(s, now); len(rep.Dropped) != 0 {
		t.Fatalf("the node under test is compactable (%+v), so a launch over it is not the case this test is about", rep.Dropped)
	}
	return s
}

func compactOpPatch(baseRev int64) orchestrator.Patch {
	return orchestrator.Patch{BaseRev: baseRev, Ops: []orchestrator.Op{{Op: orchestrator.OpCompact}}}
}

// TestCompactOverTargetNodeShrinksWithoutAPerson is the whole point of the
// task: a node of a hundred lapsed pause questions, over its size target with
// every write refused, comes back under the compact target through the tick
// alone, and the next write lands.
func TestCompactOverTargetNodeShrinksWithoutAPerson(t *testing.T) {
	now := o6Now()
	s := lapsedWorkspaceState(t, now, 100)
	before := stateBytes(t, s)

	store := &compactStore{state: s, etag: "etag-0"}
	f := gcpfake.NewRTDB(t)
	tick := &orchestrator.Tick{
		Store:    store,
		Runs:     &tickReader{},
		Launcher: &o6Launcher{},
		Mint:     (&o6Mint{t: t}).mint,
		Caps:     o6Caps(),
		Now:      clockAt(now),
		Notifier: &tickSink{},
		Audit:    mustAudit(t, rtdbClient(t, f), clockAt(now)),
	}
	if _, err := tick.Step(context.Background()); err != nil {
		t.Fatalf("the tick over an over-target node ended as %v", err)
	}
	got := store.state
	after := stateBytes(t, got)
	if orchestrator.OverCap(got) {
		t.Errorf("the node is %d bytes after the tick and still over the %d cap", after, orchestrator.MaxStateBytes)
	}
	if after > orchestrator.CompactTarget {
		t.Errorf("the node is %d bytes after the tick, over the %d compact target", after, orchestrator.CompactTarget)
	}
	if after >= before {
		t.Errorf("the node went from %d to %d bytes, and a compaction only shrinks it", before, after)
	}
	if _, open := got.Decision(orchestrator.WorkspaceDecisionID + "-20260101T000000Z"); open {
		t.Errorf("a lapsed workspace question survived the compaction")
	}
	if _, ok := got.Item("wi-1"); !ok {
		t.Errorf("the queued work item did not survive the compaction")
	}
	// The next write lands: the fence is not the node's size any more.
	if _, err := orchestrator.Apply(got, orchestrator.Patch{
		BaseRev: got.Rev,
		Ops:     []orchestrator.Op{{Op: orchestrator.OpFactSet, Fact: &orchestrator.FactOp{Key: "after-compact", Value: "the node takes writes again"}}},
	}, orchestrator.Actor{Class: orchestrator.Daemon, Now: now}); err != nil {
		t.Fatalf("the write after the compaction was refused: %v", err)
	}
}

// TestCompactForHeadroomUnderTheCap is the stall the daemon met, reproduced
// under the cap: a node between CompactTarget and MaxStateBytes — the 16369
// bytes of the incident, over the target and under the cap — is compacted by
// the tick before the cycle derives anything, so the cycle runs and the node
// ends back under the compact target with its waiting and live items intact.
//
// Mutation: compact only when OverCap, and this node is skipped; the cycle's
// fold then meets a write that would cross the cap.
func TestCompactForHeadroomUnderTheCap(t *testing.T) {
	now := o6Now()
	s := agedItemsState(t, now, 30)
	before := stateBytes(t, s)
	if before > orchestrator.MaxStateBytes {
		t.Fatalf("the node under test is %d bytes, over the %d cap: this test is about one under it", before, orchestrator.MaxStateBytes)
	}

	store := &compactStore{state: s, etag: "etag-0"}
	f := gcpfake.NewRTDB(t)
	tick := &orchestrator.Tick{
		Store:    store,
		Runs:     &tickReader{},
		Launcher: &o6Launcher{},
		// wi-held carries a standing approval, so the plan retries it: one run id
		// is what that retry mints.
		Mint:     (&o6Mint{t: t, runs: []string{"20261206-233000-abcd"}}).mint,
		Caps:     o6Caps(),
		Now:      clockAt(now),
		Notifier: &tickSink{},
		Audit:    mustAudit(t, rtdbClient(t, f), clockAt(now)),
	}
	if _, err := tick.Step(context.Background()); err != nil {
		t.Fatalf("the tick over a node between the target and the cap ended as %v", err)
	}
	got := store.state
	if after := stateBytes(t, got); after > orchestrator.CompactTarget {
		t.Errorf("the node is %d bytes after the tick, over the %d compact target", after, orchestrator.CompactTarget)
	}
	for _, id := range []string{"wi-held", "wi-dep", "wi-waiter", "wi-live-run", "wi-fresh", "wi-1"} {
		if _, ok := got.Item(id); !ok {
			t.Errorf("the tick's compaction aged out %s, which a person, a plan edge or a run still waits on", id)
		}
	}
}

// TestCompactTakesTheFoldThatWouldCrossTheCap is the second line of defence
// behind the compaction at the top of the cycle, and the one write it admits: a
// node padded to exactly its cap with nothing a compaction may drop — work in
// flight, the one thing the aging rule never takes — meets the fold, whose own
// write grows it by the outcome it records. That write lands (patch.go's
// foldWrite), because it is the write that ends the attempt and an ended attempt
// is what makes the item terminal for the next pass to take. The node is still
// named on the report as capped, with the section holding its bytes, and the
// cycle carries on.
//
// Mutation: refuse every patch that grows an over-cap node (the fence before
// foldWrite) and the fold lands nothing — the attempt stays open and the item
// stays `running`, which is the stall the daemon met — so this test fails.
func TestCompactTakesTheFoldThatWouldCrossTheCap(t *testing.T) {
	now := o6Now()
	const runID = "20261107-090000-abcd"
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	w, it := o6OpenItem("wi-run", runID, now.Add(-time.Hour), now.Add(-30*time.Minute))
	w.Brief = strings.Repeat("work in flight ", 30)
	s.WorkItems = append(s.WorkItems, w)
	s.Intents = append(s.Intents, it)
	// Fill with work in flight until one more item would cross the cap, then pad
	// a filler's brief to exactly the cap: a node a compaction cannot shrink, so
	// the fold's own write is the one that would cross it.
	for i := 0; ; i++ {
		filler := workItemOf(fmt.Sprintf("wi-q-%03d", i))
		filler.Brief = strings.Repeat("work in flight ", 30)
		s.WorkItems = append(s.WorkItems, filler)
		if stateBytes(t, s) > orchestrator.MaxStateBytes {
			s.WorkItems = s.WorkItems[:len(s.WorkItems)-1]
			break
		}
	}
	s = s.Clone()
	pad := orchestrator.MaxStateBytes - stateBytes(t, s)
	if pad < 0 || pad > orchestrator.MaxBriefRunes-len([]rune(s.WorkItems[1].Brief)) {
		t.Fatalf("the node is %d bytes with %d of pad to the cap, which this fixture cannot pad", stateBytes(t, s), pad)
	}
	s.WorkItems[1].Brief += strings.Repeat("x", pad)
	if got := stateBytes(t, s); got != orchestrator.MaxStateBytes {
		t.Fatalf("the padded node is %d bytes, not the %d cap it was padded to", got, orchestrator.MaxStateBytes)
	}

	store := &compactStore{state: s, etag: "etag-0"}
	tick := &orchestrator.Tick{
		Store:    store,
		Runs:     &tickReader{reports: []orchestrator.RunReport{{RunID: runID, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed}}},
		Launcher: &o6Launcher{},
		Mint:     (&o6Mint{t: t}).mint,
		Caps:     o6Caps(),
		Now:      clockAt(now),
		Notifier: &tickSink{},
	}
	rep, err := tick.Step(context.Background())
	if err != nil {
		t.Fatalf("a cycle whose fold would cross the cap ended as %v", err)
	}
	if len(rep.Capped) == 0 {
		t.Errorf("the compaction that could not shrink the node was not reported as capped: %+v", rep)
	}
	// The fold landed: the outcome is written and the attempt reads ended, which
	// is what the compaction after it takes — an item in `running` is work in
	// flight and nothing may drop it.
	if rep.Folded != 1 {
		t.Errorf("the cycle folded %d run(s) of the one that reported: %+v", rep.Folded, rep.Overflow)
	}
	if it1 := intentByID(t, store.state, orchestrator.IntentID("wi-run", 1)); it1.Outcome != orchestrator.OutcomeFailed {
		t.Errorf("the attempt reads %+v, and the run reported failed", it1)
	}
	if got, ok := store.state.Item("wi-run"); !ok || got.Phase != orchestrator.PhaseFailed {
		t.Errorf("the item reads back as %+v, and a run that failed moves it to failed", got)
	}
}

// TestCarrySkipsALaunchThatWouldCrossTheCap is requirement 3 at the launch path:
// the state node sits just under its cap with a launch ready to go, so the
// launch's own write is the one that would cross it. The cycle compacts, the
// launch cannot land, and the cycle carries on with the node named on the report
// (Overflow) rather than ending as the size fence's error.
//
// Mutation: let carry's Apply return its ErrTooLarge (the defect) and this Step
// ends as ErrTooLarge instead of the report naming the overflow.
func TestCarrySkipsALaunchThatWouldCrossTheCap(t *testing.T) {
	now := o6Now()
	s := nearCapLaunchState(t, now, now.Add(-time.Hour))

	h := newHarness(t, s, now, "20261107-120000-aaaa")
	rep := h.step()
	if len(rep.Overflow) != 1 || rep.Overflow[0].Node != orchestrator.StateNode {
		t.Fatalf("the cycle reported overflow %+v, want the state node whose launch write would cross its cap", rep.Overflow)
	}
	if len(h.launcher.started) != 0 {
		t.Errorf("the cycle started %v, and the write that records the launch never landed", h.launcher.started)
	}
}

// TestCompactKeepsAnOpenDecision: the compaction drops history and never a
// question a person still owes an answer to.
func TestCompactKeepsAnOpenDecision(t *testing.T) {
	now := o6Now()
	s := lapsedWorkspaceState(t, now, 99)
	s.Decisions = append(s.Decisions, orchestrator.Decision{
		ID: "d-open", Question: "which branch ships this?", WaitingOn: orchestrator.OnPerson, At: now,
	})
	got, rep := orchestrator.Compact(s, now)
	if !rep.Reached {
		t.Fatalf("the compaction did not reach the compact target: %+v", rep)
	}
	d, ok := got.Decision("d-open")
	if !ok {
		t.Fatalf("the compaction dropped an open decision a person owes an answer to")
	}
	if d.Resolved() {
		t.Errorf("the open decision reads resolved after the compaction")
	}
}

// agedItemsState is a node whose work list alone is over the compact target: a
// long tail of items finished for good and abandoned — failed weeks ago, their
// attempt long since aged out of the document — that nothing waits on, plus the
// items the aging rule must never take: one a person's approval still stands
// on, one a plan edge still names, one whose run has not reported, and one that
// failed too recently for the grace.
func agedItemsState(t *testing.T, now time.Time, n int) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	for i := range n {
		w := workItemOf("wi-old-" + twoDigits(i))
		w.Phase = orchestrator.PhaseFailed
		w.Brief = strings.Repeat("finished long ago ", 30)
		w.RunID = fmt.Sprintf("20261107-%06d-abcd", i)
		s.WorkItems = append(s.WorkItems, w)
	}
	held := workItemOf("wi-held")
	held.Phase = orchestrator.PhaseFailed
	held.Brief = strings.Repeat("held by a person ", 30)
	held.Approved = &orchestrator.Approval{
		By: "owner", At: now.Add(-30 * 24 * time.Hour),
		SpecDigest: orchestrator.SpecDigest(held), Attempts: orchestrator.ApprovalAttempts,
	}
	dep := workItemOf("wi-dep")
	dep.Phase = orchestrator.PhaseDone
	dep.Brief = strings.Repeat("named by a plan edge ", 30)
	waiter := workItemOf("wi-waiter")
	waiter.DependsOn = []string{"wi-dep"}
	fresh := workItemOf("wi-fresh")
	fresh.Phase = orchestrator.PhaseFailed
	fresh.Brief = strings.Repeat("failed a moment ago ", 30)
	fresh.RunID = "20261206-233000-abcd"
	fresh.Attempts = 1
	liveItem, liveIntent := o6OpenItem("wi-live-run", "20261206-233000-abce", now.Add(-time.Minute), now.Add(-30*time.Second))
	s.WorkItems = append(s.WorkItems, held, dep, waiter, fresh, liveItem)
	s.Intents = append(s.Intents, orchestrator.Intent{
		ID: orchestrator.IntentID("wi-fresh", 1), RunID: fresh.RunID,
		SpecDigest: orchestrator.SpecDigest(fresh),
		ApprovalAt: now.Add(-time.Minute), At: now.Add(-time.Minute),
		Outcome: orchestrator.OutcomeFailed,
	}, liveIntent)
	s = s.Clone()
	if stateBytes(t, s) <= orchestrator.CompactTarget {
		t.Fatalf("the node under test is %d bytes, not over the %d-byte compact target it is meant to be over", stateBytes(t, s), orchestrator.CompactTarget)
	}
	return s
}

// TestCompactAgesOutFinishedItems: a node whose work list is what fills it — a
// long tail of items finished for good and abandoned — comes back under the
// compact target by aging them out, and every item something still waits on is
// still there: the one a person's approval stands on, the one a plan edge still
// names, the one whose run has not reported, and the one that failed too
// recently for the grace.
//
// Mutation: keep the aging rule off the failed phase and the node stays over
// the target with nothing droppable, which is the stall the daemon met.
func TestCompactAgesOutFinishedItems(t *testing.T) {
	now := o6Now()
	s := agedItemsState(t, now, 30)
	before := stateBytes(t, s)

	got, rep := orchestrator.Compact(s, now)
	if !rep.Reached {
		t.Fatalf("the compaction did not reach the %d-byte compact target from %d: %+v", orchestrator.CompactTarget, before, rep)
	}
	if orchestrator.OverCap(got) {
		t.Fatalf("the node is %d bytes after the compaction, over the %d cap", stateBytes(t, got), orchestrator.MaxStateBytes)
	}
	for _, id := range []string{"wi-held", "wi-dep", "wi-waiter", "wi-live-run", "wi-fresh", "wi-1"} {
		if _, ok := got.Item(id); !ok {
			t.Errorf("the compaction aged out %s, which a person, a plan edge or a run still waits on", id)
		}
	}
	if _, err := orchestrator.EncodeState(got); err != nil {
		t.Fatalf("the state the compaction produced is not one this release reads back: %v", err)
	}
	if len(rep.Aged) == 0 {
		t.Fatal("the compaction aged nothing out of a list that was all abandoned items")
	}
	for _, a := range rep.Aged {
		if !strings.HasPrefix(a.ID, "wi-old-") || a.Outcome != string(orchestrator.PhaseFailed) || a.RunID == "" {
			t.Errorf("the compaction reports an item it should not have aged, or not whole: %+v", a)
		}
		if _, ok := got.Item(a.ID); ok {
			t.Errorf("%s is reported aged out and still in the work list", a.ID)
		}
	}
	entries := rep.AgedEntries()
	if len(entries) != len(rep.Aged) {
		t.Fatalf("the compaction leaves %d audit entr(ies) for %d aged item(s)", len(entries), len(rep.Aged))
	}
	for _, e := range entries {
		if !strings.Contains(e.Text, e.Subject) {
			t.Errorf("the audit entry for %s does not name it: %q", e.Subject, e.Text)
		}
		if e.Transition != orchestrator.AgedTransition {
			t.Errorf("the audit entry for %s has transition %q", e.Subject, e.Transition)
		}
	}
}

// freshFailuresState is a node whose work list is over the compact target and
// holds nothing the aging rule may take: every terminal item failed inside its
// grace, so a person can still re-open it and a compaction must not. It is the
// shape TestCompactKeepsAnItemInsideItsGrace needs — the node is over the target
// and the only items a compaction could drop are the ones the grace protects.
func freshFailuresState(t *testing.T, now time.Time, n int) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	for i := range n {
		id := "wi-fresh-" + twoDigits(i)
		w := workItemOf(id)
		w.Phase = orchestrator.PhaseFailed
		w.Brief = strings.Repeat("failed a moment ago ", 90)
		w.RunID = fmt.Sprintf("20261206-2330%02d-abcd", i)
		w.Attempts = 1
		s.WorkItems = append(s.WorkItems, w)
		s.Intents = append(s.Intents, orchestrator.Intent{
			ID: orchestrator.IntentID(id, 1), RunID: w.RunID,
			SpecDigest: orchestrator.SpecDigest(w),
			ApprovalAt: now.Add(-time.Minute), At: now.Add(-time.Minute),
			Outcome: orchestrator.OutcomeFailed,
		})
	}
	s = s.Clone()
	if stateBytes(t, s) <= orchestrator.CompactTarget {
		t.Fatalf("the node under test is %d bytes, not over the %d-byte compact target it is meant to be over", stateBytes(t, s), orchestrator.CompactTarget)
	}
	return s
}

// TestCompactKeepsAnItemInsideItsGrace pins the grace the aging rule keeps a
// terminal item for (TerminalGrace): a node whose only droppable-looking items
// failed a moment ago stays over its target and keeps every one of them, rather
// than the compaction taking a failure a person has not seen yet.
//
// Mutation: delete the grace block in agedOut (state.go) and the compaction
// takes the fresh items, reaches the target, and this test's survival assertion
// fails — the case the rest of the suite reaches its target before ever needing.
func TestCompactKeepsAnItemInsideItsGrace(t *testing.T) {
	now := o6Now()
	s := freshFailuresState(t, now, 12)

	got, rep := orchestrator.Compact(s, now)
	if rep.Reached {
		t.Errorf("the compaction reached the %d-byte target by taking items inside their grace: %+v", orchestrator.CompactTarget, rep)
	}
	if len(rep.Aged) != 0 {
		t.Errorf("the compaction reports aged items, and every terminal item here failed a moment ago: %+v", rep.Aged)
	}
	for i := range 12 {
		id := "wi-fresh-" + twoDigits(i)
		if _, ok := got.Item(id); !ok {
			t.Errorf("the compaction aged out %s, which failed inside the grace a person still has to see it", id)
		}
	}
}

// questionHeldState is a node over the compact target whose work list is the
// abandoned tail agedItemsState builds, plus the items a question on the node
// still waits on a person for: one the stalled rule stopped, one the ladder
// asked about, one the ladder is still walking — each long past TerminalGrace,
// so the grace is not what keeps them — and one whose question a person has
// already answered, which is the only one of the four a compaction may take.
func questionHeldState(t *testing.T, now time.Time) orchestrator.State {
	t.Helper()
	s := agedItemsState(t, now, 30)
	var held []orchestrator.WorkItem
	for i, tc := range []struct {
		id       string
		question string
		ledger   bool
		answered bool
	}{
		{id: "wi-stopped", question: "wi-stopped-stalled"},
		{id: "wi-asked", question: "wi-asked-escalation"},
		{id: "wi-walking", ledger: true},
		{id: "wi-answered", question: "wi-answered-stalled", answered: true},
	} {
		w := workItemOf(tc.id)
		w.Phase = orchestrator.PhaseFailed
		w.Brief = strings.Repeat("stopped and waiting on a person ", 20)
		w.RunID = fmt.Sprintf("20261105-%06d-abcd", i)
		w.Attempts = 1
		if tc.ledger {
			w.Escalation = rebased(now.Add(-48*time.Hour), headA, 1)
		}
		held = append(held, w)
		s.Intents = append(s.Intents, orchestrator.Intent{
			ID: orchestrator.IntentID(tc.id, 1), RunID: w.RunID,
			SpecDigest: orchestrator.SpecDigest(w),
			ApprovalAt: now.Add(-48 * time.Hour), At: now.Add(-48 * time.Hour),
			Outcome: orchestrator.OutcomeFailed,
		})
		if tc.question == "" {
			continue
		}
		d := orchestrator.Decision{
			ID: tc.question, Question: "what should happen to this item",
			WaitingOn: orchestrator.OnPerson, At: now.Add(-47 * time.Hour),
		}
		if tc.answered {
			at := now.Add(-46 * time.Hour)
			d.ResolvedAt, d.Answer, d.By = &at, "leave it", orchestrator.Person
		}
		s.Decisions = append(s.Decisions, d)
	}
	// The four go at the head of the list, ahead of the abandoned tail: the
	// retention pass reads the list in order and stops once the terminal items
	// are down to keptTerminal, so only items the pass reaches while it is still
	// dropping are the ones a refusal can be read on.
	s.WorkItems = append(held, s.WorkItems...)
	s = s.Clone()
	if stateBytes(t, s) <= orchestrator.CompactTarget {
		t.Fatalf("the node under test is %d bytes, not over the %d-byte compact target it is meant to be over", stateBytes(t, s), orchestrator.CompactTarget)
	}
	return s
}

// TestCompactKeepsAnItemAQuestionWaitsOn pins the rule that an item a person
// still owes an answer about is never aged out, whatever its age: a node whose
// bulk is the abandoned tail keeps every item a question on the node names —
// the stalled rule's and the ladder's, and an item the ladder is still walking —
// while the one whose question a person has already answered goes with the tail.
//
// Mutation: drop the heldByAQuestion check from agedOut (state.go) and the
// compaction takes all four, leaving a question about an item the list no longer
// holds.
func TestCompactKeepsAnItemAQuestionWaitsOn(t *testing.T) {
	now := o6Now()
	s := questionHeldState(t, now)

	got, rep := orchestrator.Compact(s, now)
	if len(rep.Aged) == 0 {
		t.Fatal("the compaction aged nothing out of a list that was mostly abandoned items")
	}
	for _, id := range []string{"wi-stopped", "wi-asked", "wi-walking"} {
		if _, ok := got.Item(id); !ok {
			t.Errorf("the compaction aged out %s, which a question on the node still waits on a person for", id)
		}
	}
	if _, ok := got.Item("wi-answered"); ok {
		t.Errorf("the compaction kept wi-answered, and the question about it has been answered")
	}
	if _, err := orchestrator.EncodeState(got); err != nil {
		t.Fatalf("the state the compaction produced is not one this release reads back: %v", err)
	}
}

// TestCompactRefusesToDropWhatARunningItemNeeds: a node whose only content is
// work in flight has nothing droppable, so the compaction leaves it as it
// stands and reports that it did not reach the target.
func TestCompactRefusesToDropWhatARunningItemNeeds(t *testing.T) {
	now := o6Now()
	s := runningProtectedState(t, now, 40)
	before := stateBytes(t, s)

	got, rep := orchestrator.Compact(s, now)
	if rep.Reached {
		t.Errorf("a compaction reported reaching %d bytes on a node of nothing but work in flight", orchestrator.CompactTarget)
	}
	if len(rep.Dropped) != 0 {
		t.Errorf("the compaction dropped %+v, and everything on this node is protected", rep.Dropped)
	}
	if stateBytes(t, got) != before {
		t.Errorf("the compaction changed a node it had nothing to drop from: %d -> %d bytes", before, stateBytes(t, got))
	}
	for i := range 40 {
		id := "wi-run-" + twoDigits(i)
		w, ok := got.Item(id)
		if !ok {
			t.Fatalf("the running item %s did not survive the compaction", id)
		}
		if w.Phase != orchestrator.PhaseRunning {
			t.Errorf("the running item %s is %s after the compaction", id, w.Phase)
		}
		if got := intentByID(t, got, orchestrator.IntentID(id, 1)); got.RunID == "" {
			t.Errorf("the open intent of %s did not survive the compaction", id)
		}
	}
}

// overTargetPartialCompactionState is a node the compaction shrinks but cannot
// bring under MaxStateBytes: its work in flight is itself over the target, and
// the history on top of it — lapsed workspace questions — is what the compaction
// drops. It is the shape the exemption's own branch exists for, so a test of
// that branch has to start here rather than from a node the compaction empties.
func overTargetPartialCompactionState(t *testing.T, now time.Time) orchestrator.State {
	t.Helper()
	s := runningProtectedState(t, now, 40)
	for i := range 20 {
		s.Decisions = append(s.Decisions, orchestrator.Decision{
			ID:        fmt.Sprintf("%s-20260101T%06dZ", orchestrator.WorkspaceDecisionID, i),
			Question:  strings.Repeat("the workspace refused; a person is asked to look ", 8),
			WaitingOn: orchestrator.OnPerson,
			At:        now.Add(-2 * time.Hour),
		})
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is over its target as it must be")
	}
	// The compaction must shrink it and still leave it over target, or the branch
	// under test is not reached.
	if compacted, rep := orchestrator.Compact(s, now); rep.Reached || !orchestrator.OverCap(compacted) {
		t.Fatalf("the compaction reaches the target, so the node is not the partial case: %+v", rep)
	}
	return s
}

// TestCompactIsAllowedOverTarget: the fence over an over-target node. A write
// that grows it is refused, a compaction that does not strictly shrink it is
// refused too, and a compact patch — and any write that holds or shrinks the
// node — lands, so the fold that moves work forward is never the write a full
// node turns away.
func TestCompactIsAllowedOverTarget(t *testing.T) {
	now := o6Now()
	s := overTargetPartialCompactionState(t, now)
	before := stateBytes(t, s)

	next, err := orchestrator.Apply(s, compactOpPatch(s.Rev), orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	if err != nil {
		t.Fatalf("a compact of an over-target node was refused: %v", err)
	}
	after := stateBytes(t, next)
	// The exemption, not a node that fits: the compacted node is still over
	// MaxStateBytes, so the branch that admits a compact over target when it
	// strictly shrinks is what let this write land. Were it gone, Apply would
	// return ErrTooLarge here.
	if !orchestrator.OverCap(next) {
		t.Fatalf("the compacted node is %d bytes, under the %d cap, so this test does not exercise the exemption", after, orchestrator.MaxStateBytes)
	}
	if after >= before {
		t.Errorf("the compact left %d bytes where it started at %d", after, before)
	}

	t.Run("any other op is still refused over target", func(t *testing.T) {
		_, err := orchestrator.Apply(s, orchestrator.Patch{
			BaseRev: s.Rev,
			Ops:     []orchestrator.Op{{Op: orchestrator.OpFactSet, Fact: &orchestrator.FactOp{Key: "k", Value: "v"}}},
		}, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
		if err == nil {
			t.Fatalf("a fact_set landed on an over-target node, and only a compaction may")
		}
		if !errors.Is(err, orchestrator.ErrTooLarge) {
			t.Errorf("the refusal was %v, not ErrTooLarge", err)
		}
	})

	t.Run("a shrinking op that is not a compact lands over target", func(t *testing.T) {
		held := overTargetPartialCompactionState(t, now)
		held.Facts = map[string]orchestrator.Fact{
			"big": {Value: strings.Repeat("x", 250), By: orchestrator.Daemon},
		}
		before := stateBytes(t, held)
		// The fact_delete makes the node smaller but leaves it over the target: the
		// fact is inside MaxFactValueRunes, and dropping 250 bytes off a node that
		// is tens of kilobytes over brings it nowhere near the target. It lands all
		// the same: the fence refuses only a write that grows or holds an over-target
		// node, so the fold that moves work forward is never the write a full node
		// turns away (requirement (d)), and the compaction rather than the fence is
		// what brings such a node back under its target.
		next, err := orchestrator.Apply(held, orchestrator.Patch{
			BaseRev: held.Rev,
			Ops:     []orchestrator.Op{{Op: orchestrator.OpFactDelete, Fact: &orchestrator.FactOp{Key: "big"}}},
		}, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
		if err != nil {
			t.Fatalf("a fact_delete that shrank an over-target node was refused: %v", err)
		}
		if after := stateBytes(t, next); after >= before {
			t.Errorf("the shrinking write left %d bytes where it started at %d", after, before)
		}
		if !orchestrator.OverCap(next) {
			t.Fatalf("the node is %d bytes after the write, under the %d cap, so this case is not the one under test", stateBytes(t, next), orchestrator.MaxStateBytes)
		}
	})

	t.Run("a compact that does not shrink is refused", func(t *testing.T) {
		held := runningProtectedState(t, now, 40)
		// A revision with one fewer digit: the compaction has nothing to drop,
		// and Apply's own revision bump makes the result a byte larger than the
		// state it came from — which is exactly the growth the fence refuses.
		held.Rev = 9
		_, err := orchestrator.Apply(held, compactOpPatch(held.Rev), orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
		if err == nil {
			t.Fatalf("a compact that leaves the node over target and no smaller landed")
		}
		if !errors.Is(err, orchestrator.ErrTooLarge) {
			t.Errorf("the refusal was %v, not ErrTooLarge", err)
		}
	})

	t.Run("a compact that leaves the node the same size is refused", func(t *testing.T) {
		held := runningProtectedState(t, now, 40)
		// A revision whose bump does not change the byte count, and a node with
		// nothing droppable: the compaction returns it as it came in, so the
		// result Apply builds is the size it started at. The fence is strictly
		// smaller, so an equal-size compact is refused like any other non-shrink.
		held.Rev = 7
		compacted, _ := orchestrator.Compact(held, now)
		compacted.Rev = held.Rev + 1
		compacted.Counters = orchestrator.DecisionCalls(compacted, now)
		if stateBytes(t, compacted) != stateBytes(t, held) {
			t.Fatalf("the equal-size case is %d bytes against %d, and it must be equal", stateBytes(t, compacted), stateBytes(t, held))
		}
		_, err := orchestrator.Apply(held, compactOpPatch(held.Rev), orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
		if err == nil {
			t.Fatalf("a compact that leaves the node the same size landed, and only one that strictly shrinks may")
		}
		if !errors.Is(err, orchestrator.ErrTooLarge) {
			t.Errorf("the refusal was %v, not ErrTooLarge", err)
		}
	})

	t.Run("the decision agent may not compact", func(t *testing.T) {
		_, err := orchestrator.Apply(s, compactOpPatch(s.Rev), orchestrator.Actor{Class: orchestrator.DecisionAgent, Now: now})
		if err == nil {
			t.Fatalf("the decision agent compacted the state")
		}
	})
}

// TestCompactRepeatIsANoOp: a second compaction of an already-compact node
// drops nothing, changes nothing and reports that it reached the target, so a
// caller can see there is nothing to write.
func TestCompactRepeatIsANoOp(t *testing.T) {
	now := o6Now()
	s := lapsedWorkspaceState(t, now, 100)
	first, rep := orchestrator.Compact(s, now)
	if !rep.Reached {
		t.Fatalf("the first compaction did not reach the target: %+v", rep)
	}
	second, again := orchestrator.Compact(first, now)
	if len(again.Dropped) != 0 {
		t.Errorf("a repeat compaction dropped %+v", again.Dropped)
	}
	if !again.Reached {
		t.Errorf("a repeat compaction reported not reaching the target")
	}
	if stateBytes(t, second) != stateBytes(t, first) {
		t.Errorf("a repeat compaction changed the node: %d -> %d bytes", stateBytes(t, first), stateBytes(t, second))
	}
}

// TestCompactAuditNamesWhatItDropped: the tick's compaction leaves one line in
// the audit log naming what it dropped, by kind and count, and the bytes it
// freed.
func TestCompactAuditNamesWhatItDropped(t *testing.T) {
	now := o6Now()
	s := lapsedWorkspaceState(t, now, 100)
	store := &compactStore{state: s, etag: "etag-0"}
	f := gcpfake.NewRTDB(t)
	tick := &orchestrator.Tick{
		Store:    store,
		Runs:     &tickReader{},
		Launcher: &o6Launcher{},
		Mint:     (&o6Mint{t: t}).mint,
		Caps:     o6Caps(),
		Now:      clockAt(now),
		Notifier: &tickSink{},
		Audit:    mustAudit(t, rtdbClient(t, f), clockAt(now)),
	}
	if _, err := tick.Step(context.Background()); err != nil {
		t.Fatalf("the tick over an over-target node ended as %v", err)
	}
	entries := auditEntries(t, f, "orchestrator-a")
	var found *orchestrator.Entry
	for i := range entries {
		// The transition carries the revision the compaction landed at, so two
		// compactions keep two lines rather than overwriting one key.
		if strings.HasPrefix(entries[i].Transition, "compacted-") {
			found = &entries[i]
		}
	}
	if found == nil {
		t.Fatalf("the compaction left no audit line; the log is %+v", entries)
	}
	if found.Subject != "state" {
		t.Errorf("the audit line's subject is %q, and the compaction is the state node's", found.Subject)
	}
	if !strings.Contains(found.Text, "decisions") || !strings.Contains(found.Text, "100") {
		t.Errorf("the audit line %q names neither the kind nor the count it dropped", found.Text)
	}
}

// TestCompactDropsAnArchiveOnlyNode: a node whose only droppable history is
// archived entries — nothing in flight, no facts, no decisions to drop — still
// shrinks. retainItems trims the archive past keptArchived, and a compaction
// that did not count that trim dropped nothing it could report, so it returned
// the node unchanged and left it over target.
func TestCompactDropsAnArchiveOnlyNode(t *testing.T) {
	now := o6Now()
	s := orchestrator.State{Rev: 1}
	for i := range 700 {
		s.Archived = append(s.Archived, orchestrator.Archived{
			ID:      fmt.Sprintf("wi-%03d", i),
			Outcome: "done",
			At:      now.Add(-24 * time.Hour),
		})
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes, under the %d cap it is meant to be over", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	got, rep := orchestrator.Compact(s, now)
	if len(rep.Dropped) == 0 {
		t.Fatalf("the compaction dropped nothing from an over-target archive-only node: %+v", rep)
	}
	if rep.After >= rep.Before {
		t.Errorf("the compaction did not shrink the node: %d -> %d", rep.Before, rep.After)
	}
	if !rep.Reached || orchestrator.OverCap(got) {
		t.Errorf("the compaction did not bring the node under target: %+v, %d bytes", rep, stateBytes(t, got))
	}
}

// TestCompactEveryNodeResumesThePauses is the resident daemon's own defect. A
// plan node over its size target is compacted by the cycle that meets it — the
// state node is not the only node a cycle holds (D2735) — and the cycle goes on
// to resume the project's due pause. Before, the plan node's size failed the
// whole cycle before the resume ran, so a project with one full plan node
// resumed nothing, for as long as the node stayed full.
//
// Mutation: compact the state node alone (the defect) and this cycle ends with
// the plan node's ErrTooLarge and resumes nothing.
func TestCompactEveryNodeResumesThePauses(t *testing.T) {
	now := o6Now()
	h := newHarness(t, stateWithAQueuedItem(t, now), now)
	h.tick.Audit = mustAudit(t, rtdbClient(t, h.db), clockAt(now))
	seeded := lapsedWorkspaceState(t, now, 100)
	before := stateBytes(t, seeded)
	plan := h.withShard(t, orchestrator.PlanShard(planFolder), seeded)
	pauses := &pauseStub{paused: []orchestrator.PausedRun{
		pauseOf(t, "acme/web", "20261107-090000-abcd", dueNode(now), runstore.StatusPaused, ""),
	}}
	h.tick.Pauses, h.tick.Resume = pauses, &resumeStub{answer: "20261107-120500-beef"}

	rep := h.step()
	if rep.Resumed != 1 {
		t.Fatalf("the cycle resumed %d pause(s) beside a plan node over its target, want the one that is due: %+v", rep.Resumed, rep)
	}
	if len(rep.Capped) != 0 {
		t.Errorf("the cycle reported %+v capped, and every byte the plan node carries is droppable", rep.Capped)
	}
	got := shardState(t, plan)
	if orchestrator.OverCap(got) {
		t.Errorf("the plan node is %d bytes after the cycle and still over the %d target", stateBytes(t, got), orchestrator.MaxStateBytes)
	}
	if stateBytes(t, got) >= before {
		t.Errorf("the plan node went from %d to %d bytes, and the cycle's compaction only shrinks it", before, stateBytes(t, got))
	}
	// The compaction's line is the plan node's own: its subject is the plan and
	// never the state node, so a reader of the log sees which node was rewritten.
	entries := auditEntries(t, h.db, daemonID)
	found := false
	for _, e := range entries {
		if e.Subject == planFolder && strings.HasPrefix(e.Transition, "compacted-") {
			found = true
		}
	}
	if !found {
		t.Errorf("the plan node's compaction left no audit line under the plan's own name; the log is %+v", entries)
	}
}

// TestCompactAtNamesNoNodeUnderItsCap is requirement 3's boundary: a node over
// its compact target but under its cap, with nothing a compaction may drop,
// still takes its writes — so the cycle names nothing capped for it. The line is
// for a node at or over its cap, and one for a node with room would be a warning
// every beat for a healthy node.
//
// Mutation: record Capped for any node the compaction could not shrink
// (compactAt) and this cycle warns about a node whose writes land.
func TestCompactAtNamesNoNodeUnderItsCap(t *testing.T) {
	now := o6Now()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	s.Intents = nil
	for i := 0; stateBytes(t, s) < orchestrator.CompactTarget+1024; i++ {
		w, it := o6OpenItem(fmt.Sprintf("wi-run-%02d", i), fmt.Sprintf("20261107-0900%02d-abcd", i), now.Add(-10*time.Minute), now.Add(-5*time.Minute))
		w.Brief = strings.Repeat("protected ", 180)
		s.WorkItems = append(s.WorkItems, w)
		s.Intents = append(s.Intents, it)
	}
	s = s.Clone()
	if got := stateBytes(t, s); got <= orchestrator.CompactTarget || got >= orchestrator.MaxStateBytes {
		t.Fatalf("the node under test is %d bytes, not between the %d target and the %d cap", got, orchestrator.CompactTarget, orchestrator.MaxStateBytes)
	}
	if _, rep := orchestrator.Compact(s, now); len(rep.Dropped) != 0 {
		t.Fatalf("the node under test is compactable (%+v), so a cycle over it is not the case this test is about", rep.Dropped)
	}

	h := newHarness(t, s, now)
	rep := h.step()
	if len(rep.Capped) != 0 {
		t.Errorf("the cycle named %+v capped, and the node is under its cap and takes its writes", rep.Capped)
	}
	if len(rep.Overflow) != 0 {
		t.Errorf("the cycle reported overflow %+v for a node under its cap", rep.Overflow)
	}
}

// TestAnUncompactableNodeDoesNotStopAResume is the acceptance's second half: a
// node whose work in flight is itself over its target has nothing droppable, so
// the cycle skips that node's writes and says so — and the pause resume and the
// work of the nodes under target carry on. One full node must not hold the
// project back.
//
// Mutation: return the compaction's ErrTooLarge from the cycle (the defect) and
// this cycle fails before the resume, so the pause stays paused.
func TestAnUncompactableNodeDoesNotStopAResume(t *testing.T) {
	now := o6Now()
	h := newHarness(t, stateWithAQueuedItem(t, now), now)
	seeded := runningProtectedState(t, now, 40)
	plan := h.withShard(t, orchestrator.PlanShard(planFolder), seeded)
	// The bytes the node really carries, read back through its store: the
	// in-memory state and the document a save and a load leave are two bytes
	// apart (a nil slice written as []), and the capped node's own figure is
	// the document's.
	before := stateBytes(t, shardState(t, plan))
	pauses := &pauseStub{paused: []orchestrator.PausedRun{
		pauseOf(t, "acme/web", "20261107-090000-abcd", dueNode(now), runstore.StatusPaused, ""),
	}}
	h.tick.Pauses, h.tick.Resume = pauses, &resumeStub{answer: "20261107-120500-beef"}

	rep := h.step()
	if rep.Resumed != 1 {
		t.Fatalf("the cycle resumed %d pause(s) beside a node it could not compact, want the one that is due: %+v", rep.Resumed, rep)
	}
	if len(rep.Capped) != 1 || rep.Capped[0].Node != planFolder {
		t.Fatalf("the cycle reported %+v capped, want the plan node %q and nothing else", rep.Capped, planFolder)
	}
	if rep.Capped[0].Bytes != before {
		t.Errorf("the capped node is reported at %d bytes and stands at %d", rep.Capped[0].Bytes, before)
	}
	if got := shardState(t, plan); stateBytes(t, got) != before {
		t.Errorf("the cycle wrote the node it could not compact: %d -> %d bytes", before, stateBytes(t, got))
	}
}

// padToCap grows s with blocked filler until it sits exactly at its size cap,
// and refuses a node a compaction can shrink: blocked work is what a compaction
// never drops, so a node padded with it is one whose next write is the write
// that crosses the cap — the case each of the write paths below is tested
// against. The pad goes on a filler's brief, which is the one place a fixture
// can add bytes without adding a drop candidate.
func padToCap(t *testing.T, s orchestrator.State, now time.Time) orchestrator.State {
	t.Helper()
	held := workItemOf("wi-cap-000")
	held.Phase = orchestrator.PhaseBlocked
	held.Brief = strings.Repeat("blocked filler ", 20)
	s.WorkItems = append(s.WorkItems, held)
	first := len(s.WorkItems) - 1
	for i := 1; stateBytes(t, s) < orchestrator.MaxStateBytes-512; i++ {
		held := workItemOf(fmt.Sprintf("wi-cap-%03d", i))
		held.Phase = orchestrator.PhaseBlocked
		held.Brief = strings.Repeat("blocked filler ", 20)
		s.WorkItems = append(s.WorkItems, held)
	}
	s = s.Clone()
	// The store reads an empty fact table back as a nil map, which marshals two
	// bytes wider than the empty one this fixture holds: the node the cycle sees
	// is the one measured with the nil table.
	s.Facts = nil
	pad := orchestrator.MaxStateBytes - stateBytes(t, s)
	if pad < 0 || pad > orchestrator.MaxBriefRunes-len([]rune(s.WorkItems[first].Brief)) {
		t.Fatalf("the node is %d bytes with %d of pad, which this fixture cannot place", stateBytes(t, s), pad)
	}
	s.WorkItems[first].Brief += strings.Repeat("x", pad)
	if got := stateBytes(t, s); got != orchestrator.MaxStateBytes {
		t.Fatalf("the padded node is %d bytes, not the %d cap it was padded to", got, orchestrator.MaxStateBytes)
	}
	if _, rep := orchestrator.Compact(s, now); len(rep.Dropped) != 0 {
		t.Fatalf("the node under test is compactable (%+v), so a write over it is not the case these tests are about", rep.Dropped)
	}
	return s
}

// overflowOf reports whether the cycle named the state node at or over its cap.
func overflowOf(rep orchestrator.Report) bool {
	for _, o := range rep.Overflow {
		if o.Node == orchestrator.StateNode && o.Bytes >= orchestrator.MaxStateBytes {
			return true
		}
	}
	return false
}

// TestMergeSkipsAWriteThatWouldCrossTheCap: the merge read is a write like the
// fold's, and a node at its cap that nothing a compaction may drop still refuses
// it. The cycle does not exit: the merge is skipped, the node is named on the
// report (Overflow), and the state node's own turn — the resume and everything
// after it — runs, which is the whole of what a refused merge write used to cost.
//
// Mutation: let merge's Apply return its ErrTooLarge (the defect) and this Step
// ends as ErrTooLarge instead of the report naming the overflow.
func TestMergeSkipsAWriteThatWouldCrossTheCap(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	w, it := mergeReviewItem("wi-1", mergeRepo, mergeRunA, approvedAt)
	s := padToCap(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)

	h := newMergeWaitHarness(t, s, now)
	h.reader.reports = []orchestrator.RunReport{mergeReport(mergeRunA, 12)}
	// A host this release has no read consumer for records one fact for the
	// repository, which is a write that grows the node — the one the cap refuses.
	h.reads.listErr[mergeRepo] = orchestrator.ErrMergeNoReadConsumer

	rep := h.step()

	if !overflowOf(rep) {
		t.Fatalf("the overflow is %+v, and it names the state node whose merge write would cross its cap", rep.Overflow)
	}
	if got := h.mergePhase("wi-1"); got != orchestrator.PhaseReview {
		t.Errorf("the item is %q, and the merge write that would move it never landed", got)
	}
}

// TestStalledStopSkipsAWriteThatWouldCrossTheCap: the stop a stalled pull
// request records is a write like the fold's. A node at its cap that nothing a
// compaction may drop refuses it: the cycle does not exit, the node is named
// (Overflow), and nothing is said and nothing is counted for a stop that did not
// land.
//
// Mutation: let stalledStop's Apply return its ErrTooLarge (the defect) and this
// Step ends as ErrTooLarge instead of the report naming the overflow.
func TestStalledStopSkipsAWriteThatWouldCrossTheCap(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	w := o6Item("wi-1", orchestrator.PhaseReview, approvedAt)
	w.RunID = "20261107-090000-abcd"
	w.Attempts = 1
	it := orchestrator.Intent{
		ID:         orchestrator.IntentID("wi-1", 1),
		RunID:      w.RunID,
		SpecDigest: orchestrator.SpecDigest(w),
		ApprovalAt: approvedAt.UTC(),
		At:         now.Add(-30 * time.Minute).UTC(),
		Outcome:    orchestrator.OutcomeSucceeded,
	}
	s := padToCap(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	h := newHarness(t, s, now)
	h.tick.Stalled = (&stalledSeams{read: stalledDraft(42)}).seams()

	rep := h.step()

	if rep.Stalled != 0 {
		t.Errorf("the cycle reports %d stops, and the write that records one never landed", rep.Stalled)
	}
	if _, ok := h.state().Decision("wi-1-stalled"); ok {
		t.Errorf("the stop landed its question, and the write that would have crossed the cap never landed")
	}
	if !overflowOf(rep) {
		t.Errorf("the cycle did not name the node whose stop write would cross its cap: %+v", rep)
	}
}

// TestLadderRecordSkipsAWriteThatWouldCrossTheCap: the rung a ladder move writes
// is a write like the fold's. A node at its cap refuses it after the launch, and
// the cycle does not exit: the node is named (Overflow), and the line and the
// comment that follow a move (ladderSay) are not said for a rung that is not on
// the node.
//
// Mutation: let ladderRecord's Apply return its ErrTooLarge (the defect) and this
// Step ends as ErrTooLarge instead of the report naming the overflow.
func TestLadderRecordSkipsAWriteThatWouldCrossTheCap(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	s := padToCap(t, stack(t, now, []orchestrator.WorkItem{w}, its), now)
	h, l := ladderTick(t, s, now, "20261107-120000-c0de")
	l.reads["wi-1"] = reading(rigor.POC, 4*time.Hour, headA)
	// Every filler's item is one the ladder reads: a run already under way is
	// what leaves it exactly where it is (ladderItem), so the only move this
	// cycle makes is the one under test.
	for _, item := range s.WorkItems {
		if item.ID != "wi-1" {
			l.reads[item.ID] = orchestrator.LadderReading{Read: true, Running: "20261107-090000-abcd"}
		}
	}

	rep := h.step()

	if len(l.lines) != 0 || len(l.comments) != 0 {
		t.Errorf("the cycle said %d line(s) and %d comment(s) for a rung that never landed", len(l.lines), len(l.comments))
	}
	if !overflowOf(rep) {
		t.Fatalf("the overflow is %+v, and it names the state node whose rung write would cross its cap", rep.Overflow)
	}
}

// TestAskLadderSkipsAWriteThatWouldCrossTheCap: the question the ladder asks is a
// write like the fold's. A node at its cap refuses it: the cycle does not exit,
// the node is named (Overflow), and the question is left for the next cycle
// rather than said for a decision that is not on the node.
//
// Mutation: let askLadder's Apply return its ErrTooLarge (the defect) and this
// Step ends as ErrTooLarge instead of the report naming the overflow.
func TestAskLadderSkipsAWriteThatWouldCrossTheCap(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	s := padToCap(t, stack(t, now, []orchestrator.WorkItem{w}, its), now)
	h, l := ladderTick(t, s, now)
	// The item's own reading is the one the rule cannot read, which is the
	// question the ladder asks; the fillers are runs already under way.
	l.reads["wi-1"] = orchestrator.LadderReading{}
	for _, item := range s.WorkItems {
		if item.ID != "wi-1" {
			l.reads[item.ID] = orchestrator.LadderReading{Read: true, Running: "20261107-090000-abcd"}
		}
	}

	rep := h.step()

	if _, ok := h.state().Decision("wi-1-escalation"); ok {
		t.Errorf("the ladder's question landed, and the write that would have crossed the cap never landed")
	}
	if !overflowOf(rep) {
		t.Fatalf("the overflow is %+v, and it names the state node whose question write would cross its cap", rep.Overflow)
	}
}

// TestTriagedSkipsAWriteThatWouldCrossTheCap: the ops a triage outcome writes are
// a write like the fold's. A node at its cap refuses them: the cycle does not
// exit, the node is named (Overflow), and the audit line is not written for a
// move that did not land.
//
// Mutation: let triaged's Apply return its ErrTooLarge (the defect) and this Step
// ends as ErrTooLarge instead of the report naming the overflow.
func TestTriagedSkipsAWriteThatWouldCrossTheCap(t *testing.T) {
	now := o6Now()
	const oldRun = "20261106-090000-aaaa"
	old, oldIntent := o6OpenItem("wi-old", oldRun, now.Add(-30*time.Hour), now.Add(-20*time.Hour))
	s := padToCap(t, tickState(t, now, []orchestrator.WorkItem{old}, []orchestrator.Intent{oldIntent}), now)
	h := newHarness(t, s, now)
	h.reader.reports = []orchestrator.RunReport{{RunID: oldRun, Started: true}}
	// A critical finding is the outcome that raises a question for a person
	// (escalate), which is the write the cap refuses.
	in := mergeable()
	in.Findings = findingsOf(orchestrator.Finding{Severity: orchestrator.SeverityCritical, Path: triageRoutine, Key: "k1"})
	stub := &triageStub{input: in}
	h.tick.Triage = orchestrator.TriageSeams{Read: stub, Act: stub, Log: stub}

	rep := h.step()

	if len(stub.logged) != 0 {
		t.Errorf("the triage wrote %d audit line(s) for a move that never landed", len(stub.logged))
	}
	if !overflowOf(rep) {
		t.Fatalf("the overflow is %+v, and it names the state node whose triage write would cross its cap", rep.Overflow)
	}
}
