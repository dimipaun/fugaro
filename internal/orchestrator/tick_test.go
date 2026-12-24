package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The reconcile tick's tests (O7).
//
// A tick is the whole of what a daemon does: read the node, fold what the runs
// behind its intents reported, plan, carry the plan out, and commit. These
// tests drive it over the real store (internal/gcpfake) with a hand-made run
// view, so what is pinned here is the loop itself: a finished run reaching the
// item's phase, a second tick that changes nothing it already did, the one
// notification per event, and a tick that never calls a model.
//
// The launcher, the caps and the planner are O6's own tests; here they are the
// surroundings a tick is wired to.

// tickReader is the run view as a test sets it: the reports it holds and the
// run ids it was asked about. It answers the ids it was asked about, the way a
// reader reading one run record per id does; blunt makes it answer everything
// it holds, whichever ids it was asked for, which is how a reader that joined
// on something else would look.
type tickReader struct {
	reports []orchestrator.RunReport
	asked   []string
	err     error
	blunt   bool
}

func (r *tickReader) Runs(_ context.Context, runIDs []string) ([]orchestrator.RunReport, error) {
	r.asked = append(r.asked, runIDs...)
	if r.err != nil {
		return nil, r.err
	}
	var out []orchestrator.RunReport
	for _, rep := range r.reports {
		if r.blunt || slices.Contains(runIDs, rep.RunID) {
			out = append(out, rep)
		}
	}
	return out, nil
}

// tickSink is a Notifier a test reads: what it was told, and the failure it is
// set to answer with.
type tickSink struct {
	got  []orchestrator.Notification
	err  error
	refs []string
}

func (s *tickSink) Notify(_ context.Context, n orchestrator.Notification) error {
	if s.err != nil {
		return s.err
	}
	s.got = append(s.got, n)
	return nil
}

// harness is a tick and the four things it acts through, so a test asserts on
// what the tick did rather than on how it was wired.
type harness struct {
	t        *testing.T
	node     *orchestrator.Node
	db       *gcpfake.RTDB
	reader   *tickReader
	launcher *o6Launcher
	mint     *o6Mint
	sink     *tickSink
	tick     *orchestrator.Tick
}

// newHarness is a tick over one state node: the node is seeded with the state
// the test hands it through the store's own write, so what the tick reads back
// is a document this release accepted, and the run ids are the ones the minter
// hands out in order.
func newHarness(t *testing.T, s orchestrator.State, now time.Time, runs ...string) *harness {
	t.Helper()
	f := gcpfake.NewRTDB(t)
	node := mustNode(t, rtdbClient(t, f), nil)
	ctx := context.Background()
	_, etag, err := node.Load(ctx)
	if err != nil {
		t.Fatalf("reading the empty node: %v", err)
	}
	if err := node.Save(ctx, s, etag); err != nil {
		t.Fatalf("seeding the node with the test's state: %v", err)
	}
	h := &harness{
		t:        t,
		node:     node,
		db:       f,
		reader:   &tickReader{},
		launcher: &o6Launcher{},
		mint:     &o6Mint{t: t, runs: runs},
		sink:     &tickSink{},
	}
	h.tick = &orchestrator.Tick{
		Store:    node,
		Runs:     h.reader,
		Launcher: h.launcher,
		Mint:     h.mint.mint,
		Caps:     o6Caps(),
		Now:      clockAt(now),
		Notifier: h.sink,
	}
	return h
}

// step runs one cycle of the tick. A cycle these tests did not set up to fail
// is a cycle that failed for a reason the test is about to name, so it stops
// here rather than returning.
func (h *harness) step() orchestrator.Report {
	h.t.Helper()
	rep, err := h.tick.Step(context.Background())
	if err != nil {
		h.t.Fatalf("the tick ended as %v", err)
	}
	return rep
}

// state is the node as it now stands, read back through the store rather than
// remembered from what the tick returned.
func (h *harness) state() orchestrator.State {
	h.t.Helper()
	s, _, err := h.node.Load(context.Background())
	if err != nil {
		h.t.Fatalf("reading the node back: %v", err)
	}
	return s
}

// rev is the revision the node itself carries.
func (h *harness) rev() int64 { return storedRev(h.t, h.db, h.node) }

// tickState is the state a tick test starts from: the items the test wants and
// the intents that go with them.
func tickState(t *testing.T, now time.Time, items []orchestrator.WorkItem, intents []orchestrator.Intent) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = items
	if intents == nil {
		intents = []orchestrator.Intent{}
	}
	s.Intents = intents
	return s
}

// TestTickMarksAFinishedRunDone is what a tick is for: the run behind an
// attempt reported, and the item takes the phase that outcome means, in the
// write the intent's own outcome lands in.
func TestTickMarksAFinishedRunDone(t *testing.T) {
	now := o6Now()
	const runID = "20261107-090000-abcd"

	t.Run("a run that succeeded leaves the item done", func(t *testing.T) {
		w, it := o6OpenItem("wi-1", runID, now.Add(-time.Hour), now.Add(-30*time.Minute))
		h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
		h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded}}

		rep := h.step()
		if rep.Folded != 1 {
			t.Fatalf("the tick folded %d finished runs where one reported", rep.Folded)
		}
		if rep.Outcome != orchestrator.CycleProgress {
			t.Errorf("a cycle that folded a finished run ended %q, and a run reaching its item is progress", rep.Outcome)
		}

		got := h.state()
		w1, ok := got.Item("wi-1")
		if !ok {
			t.Fatalf("the node no longer carries wi-1")
		}
		if w1.Phase != orchestrator.PhaseDone {
			t.Errorf("the item is %s after its run succeeded, not done", w1.Phase)
		}
		it1 := intentByID(t, got, "wi-1:1")
		if it1.Outcome != orchestrator.OutcomeSucceeded {
			t.Errorf("the intent ended %q, and the run reported succeeded", it1.Outcome)
		}
		if w1.Approved != nil {
			t.Errorf("a finished item still carries an approval, which a later tick could launch under")
		}
		if len(h.sink.got) != 1 || h.sink.got[0].Kind != orchestrator.NotifyRunFinished || h.sink.got[0].Subject != runID {
			t.Errorf("the tick told a person %+v, and one finished run is one notification about it", h.sink.got)
		}
	})

	// The item a person moved while its run was going is what the fold's phase
	// guard is for. The outcome is still the thing to record — it is what stops
	// the attempt from being re-issued — while the phase is a move the table
	// refuses, and a patch one op of which is refused fails the whole cycle
	// before it plans anything: a fold that insisted on the phase would wedge
	// the daemon on every tick, not once.
	t.Run("a run that ends after a person cancelled the item records the outcome only", func(t *testing.T) {
		w, it := o6OpenItem("wi-1", runID, now.Add(-time.Hour), now.Add(-30*time.Minute))
		w.Phase = orchestrator.PhaseCancelled
		// A node cannot carry a done item that keeps an approval (validate.go),
		// so the approval a person's cancellation leaves behind is gone.
		w.Approved = nil
		h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
		h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded}}

		rep := h.step()
		if rep.Folded != 1 {
			t.Fatalf("the tick folded %d finished runs where one reported", rep.Folded)
		}
		got := h.state()
		if w1 := got.WorkItems[0]; w1.Phase != orchestrator.PhaseCancelled {
			t.Errorf("the item is %s, and a run's outcome is not what undoes a person's cancellation", w1.Phase)
		}
		if o := intentByID(t, got, "wi-1:1").Outcome; o != orchestrator.OutcomeSucceeded {
			t.Errorf("the attempt ended %q, and its run reported succeeded", o)
		}
		if second := h.step(); second.Folded != 0 {
			t.Errorf("a second tick folded %d runs, and the attempt it folded had reported", second.Folded)
		}
	})

	// The mapping is the fold's whole decision, so it is pinned as a table
	// rather than one case at a time: an outcome a run reports — and whether it
	// left a pull request — is a phase, and anything else is refused rather
	// than guessed.
	t.Run("the outcome a run reported is the phase the item takes", func(t *testing.T) {
		for _, tc := range []struct {
			outcome orchestrator.Outcome
			leftPR  bool
			phase   orchestrator.Phase
			known   bool
		}{
			{orchestrator.OutcomeSucceeded, false, orchestrator.PhaseDone, true},
			{orchestrator.OutcomeSucceeded, true, orchestrator.PhaseReview, true},
			{orchestrator.OutcomeFailed, false, orchestrator.PhaseFailed, true},
			{orchestrator.OutcomeFailed, true, orchestrator.PhaseFailed, true},
			{orchestrator.OutcomeRefused, false, orchestrator.PhaseFailed, true},
			{orchestrator.OutcomeCancelled, false, orchestrator.PhaseCancelled, true},
			{orchestrator.OutcomeAbandoned, false, "", false},
			{orchestrator.Outcome(""), false, "", false},
			{orchestrator.Outcome("halted"), true, "", false},
		} {
			phase, known := orchestrator.FoldPhase(tc.outcome, tc.leftPR)
			if known != tc.known || phase != tc.phase {
				t.Errorf("%q with a pull request %v folds to (%q, %v), and this release reads it as (%q, %v)",
					tc.outcome, tc.leftPR, phase, known, tc.phase, tc.known)
			}
		}
	})

	t.Run("a failed run fails the item and the one retry follows in the same cycle", func(t *testing.T) {
		const retryID = "20261107-120000-bbbb"
		w, it := o6OpenItem("wi-1", runID, now.Add(-time.Hour), now.Add(-30*time.Minute))
		h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now, retryID)
		h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed}}

		rep := h.step()
		got := h.state()
		if o := intentByID(t, got, "wi-1:1").Outcome; o != orchestrator.OutcomeFailed {
			t.Errorf("the first attempt ended %q, and its run reported failed", o)
		}
		if rep.Carried != 1 {
			t.Fatalf("the cycle carried %d actions, and the approval's one retry is left", rep.Carried)
		}
		w1 := got.WorkItems[0]
		if w1.Phase != orchestrator.PhaseRunning || w1.RunID != retryID || w1.Attempts != 2 {
			t.Errorf("the item is %+v, and a failure under a standing approval is retried once", w1)
		}
		if len(h.sink.got) != 1 || h.sink.got[0].Kind != orchestrator.NotifyRunFinished {
			t.Errorf("the cycle told a person %+v about the run that ended", h.sink.got)
		}
	})

	t.Run("a run that started and has not reported changes nothing", func(t *testing.T) {
		w, it := o6OpenItem("wi-1", runID, now.Add(-time.Hour), now.Add(-30*time.Minute))
		h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
		before := h.rev()
		h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true}}

		rep := h.step()
		if rep.Folded != 0 || rep.Carried != 0 {
			t.Errorf("a tick with a run in flight folded %d and carried %d, and it has nothing to do", rep.Folded, rep.Carried)
		}
		if h.rev() != before {
			t.Errorf("a tick with a run in flight wrote the node")
		}
		if len(h.sink.got) != 0 {
			t.Errorf("a tick with a run in flight told a person %+v", h.sink.got)
		}
		if got := h.state().WorkItems[0].Phase; got != orchestrator.PhaseRunning {
			t.Errorf("the item is %s while its run is still going", got)
		}
	})
}

// TestTickIsIdempotentOnRepeat is the rule D1229 rests on: a tick derives what
// to do from the node and the run view, so running it twice over one node is
// the same as running it once. The second tick must not launch the item again
// — the attempt it committed is a run the state carries — and must write
// nothing at all.
//
// Red step: with a commit that did not write the node (the state the tick
// returned kept in memory only), the second tick reads the node as it was
// before the first, plans the same launch, mints a second run id and starts a
// second run. Watched fail; restored; see the pull request.
func TestTickIsIdempotentOnRepeat(t *testing.T) {
	now := o6Now()
	const runID = "20261107-120000-aaaa"

	t.Run("a second tick launches nothing and writes nothing", func(t *testing.T) {
		w := o6Item("wi-1", orchestrator.PhaseQueued, now.Add(-time.Hour))
		h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, nil), now, runID)

		first := h.step()
		if first.Carried != 1 || first.Folded != 0 {
			t.Fatalf("the first tick carried %d and folded %d, and it was to start one attempt", first.Carried, first.Folded)
		}
		launched := slices.Clone(h.launcher.started)
		if len(launched) != 1 || launched[0] != runID {
			t.Fatalf("the first tick started %v, not the one attempt it minted (%s)", launched, runID)
		}
		asked := slices.Clone(h.reader.asked)
		if len(asked) != 0 {
			t.Fatalf("the first tick asked about %v before anything was recorded", asked)
		}
		after := h.rev()

		// The run the first tick started is going, which is what the second
		// tick's view of it says.
		h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true}}
		second := h.step()
		if len(h.launcher.started) != 1 {
			t.Fatalf("the second tick started %v and the first had already started the attempt", h.launcher.started)
		}
		if h.mint.calls != 1 {
			t.Errorf("the tick minted %d run ids for one attempt", h.mint.calls)
		}
		if h.rev() != after {
			t.Errorf("the second tick wrote the node, and a level-triggered tick that has nothing to do writes nothing")
		}
		if second.Carried != 0 || second.Folded != 0 {
			t.Errorf("the second tick carried %d and folded %d", second.Carried, second.Folded)
		}
		if second.Outcome != orchestrator.CycleInFlight {
			t.Errorf("a cycle whose only news is a run still going ended %q", second.Outcome)
		}
	})

	t.Run("past the claim window it re-issues the recorded run id, never a second one", func(t *testing.T) {
		at := now.Add(-2 * orchestrator.ClaimTTL)
		w, it := o6OpenItem("wi-1", runID, at.Add(-time.Hour), at)
		h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)

		rep := h.step()
		if rep.Carried != 1 {
			t.Fatalf("the tick carried %d attempts for an attempt whose run never started", rep.Carried)
		}
		if len(h.launcher.asked) != 1 || h.launcher.asked[0] != runID {
			t.Fatalf("the tick asked the launcher for %v, and the attempt was recorded under %s", h.launcher.asked, runID)
		}
		if h.mint.calls != 0 {
			t.Errorf("the tick minted %d run ids while re-issuing one that was already recorded", h.mint.calls)
		}
	})
}

// TestTickNotifiesOnceForADecision is the other half of the notifications: the
// question a tripped breaker raises is told to a person once, not once per
// tick. A level-triggered loop has no cursor, so what keeps it to one is that
// it says only what it writes — the cycle that commits the question says so,
// and every cycle after it finds the question there and says nothing.
func TestTickNotifiesOnceForADecision(t *testing.T) {
	now := o6Now()
	h := stuckHarness(t, now)
	h.tick.Breaker = &orchestrator.Breaker{}

	var outcomes []orchestrator.CycleOutcome
	for i := 0; i < orchestrator.BreakerThreshold; i++ {
		outcomes = append(outcomes, h.step().Outcome)
	}
	for i, o := range outcomes {
		if o != orchestrator.CycleEmpty {
			t.Fatalf("cycle %d of a stuck node ended %q, and a cycle with work and nothing done is empty", i+1, o)
		}
	}

	got := h.state()
	if len(got.Decisions) != 1 {
		t.Fatalf("the node carries %d decisions after %d stuck cycles", len(got.Decisions), orchestrator.BreakerThreshold)
	}
	d := got.Decisions[0]
	if !strings.HasPrefix(d.ID, orchestrator.BreakerDecisionID+"-") || d.WaitingOn != orchestrator.OnPerson || d.Resolved() {
		t.Fatalf("the tripped breaker left %+v, and it asks a person a question nobody has answered", d)
	}
	if len(h.sink.got) != 1 {
		t.Fatalf("a person was told %d times about one question", len(h.sink.got))
	}
	if n := h.sink.got[0]; n.Kind != orchestrator.NotifyDecisionNeeded || n.Subject != d.ID {
		t.Errorf("the notification is %+v, and the question it is about is %s", n, d.ID)
	}

	// A fourth stuck cycle: the question stands, and the daemon says nothing
	// about it a second time.
	after := h.rev()
	fourth := h.step()
	if fourth.Outcome != orchestrator.CycleEmpty {
		t.Errorf("the fourth stuck cycle ended %q", fourth.Outcome)
	}
	if h.rev() != after || len(h.state().Decisions) != 1 {
		t.Errorf("the fourth cycle wrote the node: a second question is the one thing a tripped breaker must not ask")
	}
	if len(h.sink.got) != 1 {
		t.Errorf("a person was told %d times about one question", len(h.sink.got))
	}

	// A sink that refuses: the question is on the node, which is the record,
	// and the cycle that could not tell anybody about it still did its work.
	t.Run("a sink that will not take it does not fail the cycle", func(t *testing.T) {
		h := stuckHarness(t, now)
		h.tick.Breaker = &orchestrator.Breaker{}
		h.sink.err = errors.New("no notification channel here")
		var asked orchestrator.Report
		for i := 0; i < orchestrator.BreakerThreshold; i++ {
			asked = h.step()
			if asked.Outcome != orchestrator.CycleEmpty {
				t.Fatalf("cycle %d ended %q", i+1, asked.Outcome)
			}
		}
		if asked.NotifyErr == nil {
			t.Errorf("a notification the sink refused was not reported on the cycle that made it")
		}
		if got := h.state(); len(got.Decisions) != 1 {
			t.Errorf("the node carries %d questions, and the one the breaker asked is the record", len(got.Decisions))
		}
	})
}

// stuckHarness is a node with work the daemon should start and cannot: an
// approved item under the kill switch, so every cycle over it is empty.
func stuckHarness(t *testing.T, now time.Time) *harness {
	t.Helper()
	w := approvedItem(t, "wi-stuck", now, now.Add(-time.Hour))
	w.Phase = orchestrator.PhaseQueued
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, nil), now)
	h.tick.Caps.KillSwitch = true
	return h
}

// TestTickIdleNodeNeverTrips is the drained queue: a node with nothing the
// daemon could act on ends every cycle idle, and no number of them raises the
// breaker's question, because a daemon with nothing to do is not one that spins.
func TestTickIdleNodeNeverTrips(t *testing.T) {
	now := o6Now()
	approved := func(edit func(*orchestrator.WorkItem)) orchestrator.WorkItem {
		w := approvedItem(t, "wi-1", now, now.Add(-time.Hour))
		w.Phase = orchestrator.PhaseQueued
		edit(&w)
		return w
	}
	blocked := workItemOf("wi-1")
	blocked.Phase = orchestrator.PhaseBlocked
	for name, tc := range map[string]struct {
		items []orchestrator.WorkItem
		held  bool
	}{
		"no items":           {},
		"an unapproved item": {items: []orchestrator.WorkItem{workItemOf("wi-1")}},
		"a held item":        {items: []orchestrator.WorkItem{approved(func(*orchestrator.WorkItem) {})}, held: true},
		"a drifted spec":     {items: []orchestrator.WorkItem{approved(func(w *orchestrator.WorkItem) { w.Brief += " Edited." })}},
		"a blocked item":     {items: []orchestrator.WorkItem{blocked}},
	} {
		t.Run(name, func(t *testing.T) {
			s := tickState(t, now, tc.items, nil)
			if tc.held {
				s.Facts[orchestrator.HoldFactKey("wi-1")] = orchestrator.Fact{Value: "held", By: orchestrator.Session}
			}
			h := newHarness(t, s, now)
			h.tick.Breaker = &orchestrator.Breaker{}
			for i := range 3 * orchestrator.BreakerThreshold {
				if o := h.step().Outcome; o != orchestrator.CycleIdle {
					t.Fatalf("cycle %d of an idle node ended %q", i+1, o)
				}
			}
			if d := h.state().Decisions; len(d) != 0 {
				t.Fatalf("an idle node raised %+v", d)
			}
		})
	}
}

// TestTickEscalatedItemKeepsTheBreaker: an escalated, unheld item whose ladder
// question is not open is still the daemon's, so a cycle that does nothing for
// it is empty and trips the breaker.
func TestTickEscalatedItemKeepsTheBreaker(t *testing.T) {
	now := o6Now()
	w := workItemOf("wi-1")
	w.Phase = orchestrator.PhaseBlocked
	w.Escalation = rebased(now, headA, 1)
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, nil), now)
	h.tick.Breaker = &orchestrator.Breaker{}
	for i := range orchestrator.BreakerThreshold {
		if o := h.step().Outcome; o != orchestrator.CycleEmpty {
			t.Fatalf("cycle %d ended %q", i+1, o)
		}
	}
	if !orchestrator.BreakerOpen(h.state(), now) {
		t.Fatalf("the breaker did not trip: %+v", h.state().Decisions)
	}
}

// TestTickLeavesAPersonDecisionOpen is the class fence as the daemon meets it:
// a question a person has to answer is answered by a person, so a tick neither
// closes it nor acts as if it were closed — it reads the node, finds nothing it
// may do, and writes nothing.
func TestTickLeavesAPersonDecisionOpen(t *testing.T) {
	now := o6Now()
	s := tickState(t, now, nil, nil)
	s = o6Apply(t, s, orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
		ID:        "which-repo",
		Question:  "Which repository should the work land in?",
		WaitingOn: orchestrator.OnPerson,
	}}, orchestrator.Actor{Class: orchestrator.Session, Now: now.Add(-time.Hour)})

	h := newHarness(t, s, now)
	before := h.rev()
	rep := h.step()

	if rep.Outcome != orchestrator.CycleIdle {
		t.Errorf("a cycle with one unanswered question and nothing to do ended %q", rep.Outcome)
	}
	if h.rev() != before {
		t.Errorf("the tick wrote the node, and it had nothing to write")
	}
	got := h.state()
	if len(got.Decisions) != 1 || got.Decisions[0].Resolved() {
		t.Fatalf("the tick closed a question that waits on a person: %+v", got.Decisions)
	}
	if len(h.sink.got) != 0 {
		t.Errorf("the tick told a person %+v about a question it did not write", h.sink.got)
	}
}

// TestTickJoinsOnTheRecordedRunIDOnly is the join the fold is allowed to make:
// the run id the daemon itself recorded in the intent, and nothing a run says
// about itself. Two things are pinned. The tick asks about the open attempts
// and no others, so a report for a run id the state never recorded has nothing
// to land on; and a report that arrives for an attempt that already reported
// changes nothing, which is what keeps a late reader from rewriting an item
// whose phase has moved on.
func TestTickJoinsOnTheRecordedRunIDOnly(t *testing.T) {
	now := o6Now()
	const (
		first  = "20261107-090000-aaaa"
		second = "20261107-100000-bbbb"
		other  = "20261107-110000-cccc"
	)

	// An item whose first attempt failed under its approval and whose retry is
	// in flight: attempt 1 is closed, attempt 2 is the open one, and the
	// approval is the spent one the retry's own declaration left.
	approvalAt := now.Add(-2 * time.Hour)
	w, it := o6OpenItem("wi-1", second, approvalAt, now.Add(-30*time.Minute))
	w.Attempts = 2
	w.Approved = nil
	spent := approvalAt.UTC()
	w.SpentApprovalAt = &spent
	it.ID = orchestrator.IntentID("wi-1", 2)
	first1 := intentFor(t, "wi-1", 1, approvalAt, approvalAt)
	first1.RunID = first
	first1.Outcome = orchestrator.OutcomeFailed

	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{first1, it}), now)
	// The reader holds three reports and answers whatever it is asked: a run no
	// intent names, the closed attempt's run, and the open attempt's run.
	h.reader.blunt = true
	h.reader.reports = []orchestrator.RunReport{
		{RunID: other, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded},
		{RunID: first, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded},
		{RunID: second, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed},
	}

	rep := h.step()
	if got := h.reader.asked; len(got) != 1 || got[0] != second {
		t.Fatalf("the tick asked about %v, and the only attempt that has not reported is %s", got, second)
	}
	if rep.Folded != 1 {
		t.Fatalf("the tick folded %d reports, and only the open attempt's run belongs to an item that has not heard from it", rep.Folded)
	}
	got := h.state()
	if phase := got.WorkItems[0].Phase; phase != orchestrator.PhaseFailed {
		t.Errorf("the item is %s, and the run the daemon recorded for its open attempt failed", phase)
	}
	if o := intentByID(t, got, "wi-1:2").Outcome; o != orchestrator.OutcomeFailed {
		t.Errorf("the open attempt ended %q", o)
	}
	if o := intentByID(t, got, "wi-1:1").Outcome; o != orchestrator.OutcomeFailed {
		t.Errorf("the closed attempt's outcome was rewritten to %q by a report for a run that already reported", o)
	}
}

// TestTickMakesNoModelCall is D1221's rule as an import check, and it is the
// package's own imports that can be checked. The closure cannot be: this
// package already reaches internal/agent on main — the state node imports
// internal/budget for its key escaping (O3), and budget imports
// internal/backend, internal/gateway and internal/runstore, and runstore
// imports internal/agent — so a whole-closure ban would fail before this task's
// code was written. What a tick's own files may not do is import one, and a
// string check over the source would pass on an import added behind a build tag
// or inside another package's file, which is why this asks the toolchain.
func TestTickMakesNoModelCall(t *testing.T) {
	direct := goList(t, "-f", `{{join .Imports " "}}`, "./internal/orchestrator")
	for _, banned := range []string{"internal/agent", "internal/gateway", "internal/runner", "internal/cli"} {
		if strings.Contains(direct, "fugaro/"+banned) {
			t.Errorf("the reconcile tick imports %s, and a tick is a deterministic pass over the node (D1221)", banned)
		}
	}
	// The closure is checked for the one package the core must never reach: a
	// command. A loop that imports internal/cli is a loop a command's flags can
	// change (O6).
	if closure := goList(t, "-deps", "./internal/orchestrator"); strings.Contains(closure, "fugaro/internal/cli") {
		t.Errorf("the core reaches internal/cli, and nothing under internal/orchestrator may import a command")
	}
}

// goList is one `go list` over this package, run from the module root.
func goList(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", append(append([]string{"list"}, args...), "./internal/orchestrator")...)
	cmd.Dir = "../.."
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list %v: %v\n%s", args, err, raw)
	}
	return string(raw)
}

// TestStillInFlightTicksAreNotFailures is the breaker's false positive, seen
// from the tick: a run that is going is not a cycle that achieved nothing, so
// any number of ticks while it runs must not count toward the streak that asks
// a person and pauses the daemon.
func TestStillInFlightTicksAreNotFailures(t *testing.T) {
	now := o6Now()
	const runID = "20261107-090000-abcd"

	w, it := o6OpenItem("wi-1", runID, now.Add(-time.Hour), now.Add(-30*time.Minute))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	h.tick.Breaker = &orchestrator.Breaker{}
	h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true}}

	before := h.rev()
	for i := 0; i < orchestrator.BreakerThreshold+2; i++ {
		rep := h.step()
		if rep.Outcome != orchestrator.CycleInFlight {
			t.Fatalf("cycle %d with a run going ended %q", i+1, rep.Outcome)
		}
	}
	if h.rev() != before {
		t.Errorf("ticks with a run going wrote the node")
	}
	if got := h.state(); len(got.Decisions) != 0 {
		t.Errorf("a run in flight tripped the breaker: %+v", got.Decisions)
	}
	if len(h.launcher.started) != 0 {
		t.Errorf("a run in flight was started again: %v", h.launcher.started)
	}
}

// intentByID is one intent of the node, which a fold's test asserts on by id.
func intentByID(t *testing.T, s orchestrator.State, id string) orchestrator.Intent {
	t.Helper()
	for _, it := range s.Intents {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("the node carries no intent %q: %+v", id, s.Intents)
	return orchestrator.Intent{}
}

// triageStub is the three seams a cycle's triage runs through (O14b), as one
// value a test sets: the targets each seam was handed, the input the reader
// answers with, and the runs the log already carries.
type triageStub struct {
	targets   []orchestrator.TriageTarget
	merged    []orchestrator.TriageTarget
	cancelled []orchestrator.TriageTarget
	logged    []orchestrator.Entry
	input     orchestrator.TriageInput
	triaged   map[string]bool
	readErr   error
	logErr    error
	// mergeErr is what the actor's merge answers with: nil lands the merge, a
	// sentinel is the refusal a host or a seam gives, anything else is an
	// outage.
	mergeErr error
}

func (s *triageStub) TriageInput(_ context.Context, target orchestrator.TriageTarget) (orchestrator.TriageInput, error) {
	s.targets = append(s.targets, target)
	if s.readErr != nil {
		return orchestrator.TriageInput{}, s.readErr
	}
	return s.input, nil
}

func (s *triageStub) Merge(_ context.Context, target orchestrator.TriageTarget, _ gitprov.PRInfo) error {
	s.merged = append(s.merged, target)
	return s.mergeErr
}

func (s *triageStub) Cancel(_ context.Context, target orchestrator.TriageTarget) error {
	s.cancelled = append(s.cancelled, target)
	return nil
}

func (s *triageStub) Triaged(_ context.Context, run string) (bool, error) { return s.triaged[run], nil }

// Append derives the id and the instant the way the log itself does: a caller
// hands over its subject, its transition and its text, and the log owns the
// rest.
func (s *triageStub) Append(_ context.Context, e orchestrator.Entry) error {
	if s.logErr != nil {
		return s.logErr
	}
	e.ID, e.At = orchestrator.EntryID(e.Subject, e.Transition), time.Now()
	s.logged = append(s.logged, e)
	return nil
}

// TestTickTriagesOnlyRunsPastTheThreshold: the cycle asks the rule about the
// runs the ladder's threshold has passed and about no others, acts on what it
// answers, and leaves the one line of audit that fences the run (O14b).
//
// The input here carries no record at all, which is the rule's unreadable
// record: recommend-only, the outcome that acts on nothing — so what this
// pins about the acting half is that a cycle handed nothing to act on acts on
// nothing, and a repeated cycle over the same node appends nothing.
func TestTickTriagesOnlyRunsPastTheThreshold(t *testing.T) {
	now := o6Now()
	const (
		oldRun    = "20261106-090000-aaaa"
		recentRun = "20261107-110000-bbbb"
	)
	old, oldIntent := o6OpenItem("wi-old", oldRun, now.Add(-30*time.Hour), now.Add(-20*time.Hour))
	recent, recentIntent := o6OpenItem("wi-recent", recentRun, now.Add(-2*time.Hour), now.Add(-90*time.Minute))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{old, recent}, []orchestrator.Intent{oldIntent, recentIntent}), now)
	h.reader.reports = []orchestrator.RunReport{{RunID: oldRun, Started: true}, {RunID: recentRun, Started: true}}
	stub := &triageStub{}
	h.tick.Triage = orchestrator.TriageSeams{Read: stub, Act: stub, Log: stub}

	threshold := orchestrator.TriageAfter(rigor.Default)
	if threshold <= 0 {
		t.Fatalf("the ladder carries no threshold for %s, the mode an item is judged under", rigor.Default)
	}
	rep := h.step()
	if len(stub.targets) != 1 || stub.targets[0].RunID != oldRun {
		t.Fatalf("the cycle triaged %+v, and the only run past the threshold is %s", stub.targets, oldRun)
	}
	if got := stub.targets[0]; got.Age != 20*time.Hour || got.Threshold != threshold {
		t.Errorf("the target carries age %s and threshold %s, want 20h0m0s and %s", got.Age, got.Threshold, threshold)
	}
	if stub.targets[0].Item.ID != "wi-old" {
		t.Errorf("the target names item %q, want the item whose attempt it is", stub.targets[0].Item.ID)
	}
	if rep.Triaged != 1 {
		t.Errorf("the cycle reports %d triaged run(s), want one", rep.Triaged)
	}
	if len(stub.merged) != 0 || len(stub.cancelled) != 0 {
		t.Errorf("a recommend-only outcome merged %d and cancelled %d run(s)", len(stub.merged), len(stub.cancelled))
	}
	if len(stub.logged) != 1 {
		t.Fatalf("the cycle logged %d entries, want one: %+v", len(stub.logged), stub.logged)
	}
	if got := stub.logged[0]; got.ID != orchestrator.TriageAuditID(oldRun) || got.Subject != oldRun || got.Transition != "triage" {
		t.Errorf("the line is %+v, want the run's own triage id %s", got, orchestrator.TriageAuditID(oldRun))
	}

	// The run's line is in the log now, which is the whole fence: the next
	// cycle over the same node judges nothing and appends nothing.
	stub.triaged = map[string]bool{oldRun: true}
	rep = h.step()
	if rep.Triaged != 0 || len(stub.targets) != 1 || len(stub.logged) != 1 {
		t.Fatalf("a repeated cycle triaged %d run(s) and logged %d, want none and one", rep.Triaged, len(stub.logged))
	}
}

// TestTickTriagesNothingWithoutSeams: a tick with no seams at all is the
// daemon this release was before O14b — it reads no triage, writes none and
// acts on nothing, however long the runs behind its items have been going.
func TestTickTriagesNothingWithoutSeams(t *testing.T) {
	now := o6Now()
	const runID = "20261106-090000-aaaa"
	w, it := o6OpenItem("wi-old", runID, now.Add(-30*time.Hour), now.Add(-20*time.Hour))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true}}

	rep := h.step()
	if rep.Triaged != 0 {
		t.Fatalf("a tick with no triage seams reports %d triaged run(s)", rep.Triaged)
	}
	if got := h.state(); len(got.Decisions) != 0 || len(got.WorkItems) != 1 {
		t.Errorf("a tick with no triage seams wrote the state: %+v", got)
	}
}

// triageMergeable is the input the rule answers MergeAsIs about: a run that
// ended, pushed, is green at the head its pull request is at, changed nothing
// but routine paths, and left no finding open.
func triageMergeable(runID string, threshold time.Duration) orchestrator.TriageInput {
	const head = "0b0c1d2e3f405162738495a6b7c8d9e0f1234567"
	return orchestrator.TriageInput{
		Record: &runstore.Record{
			Version: 1, RunID: runID, Status: runstore.StatusSucceeded, Stage: "finalize",
			HeadSHA: head, PushedHead: head,
			ChangedFiles: &runstore.ChangedFiles{Paths: []string{"docs/design/sweep.md"}, Total: 1},
		},
		PR:       &gitprov.PRInfo{Number: 7, State: gitprov.PROpen, HeadSHA: head},
		CI:       gitprov.CIGreen,
		Findings: orchestrator.Findings{Read: orchestrator.FindingsReadable},
		Elapsed:  30 * time.Hour, Threshold: threshold,
	}
}

// TestTickRecordsAMergeRefusalAsItsClosedCode: a merge the actor refused is not
// an outage and not a landing — the line carries the outcome, the refusal and
// the closed code the refusal is known by, a person's question is raised, and
// none of the host's own words reach the log.
func TestTickRecordsAMergeRefusalAsItsClosedCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{name: "the paths nobody corroborated", err: orchestrator.ErrTriageUncorroborated, code: "uncorroborated"},
		{name: "the head moved", err: gitprov.ErrHeadMoved, code: "head_moved"},
		{name: "no expected-head precondition", err: gitprov.ErrMergeNoHeadPrecondition, code: "no_head_precondition"},
		{name: "no merge mint", err: gitprov.ErrNoMergeMint, code: "no_merge_mint"},
		{name: "the pull request is not open", err: gitprov.ErrPRNotOpen, code: "pull_request_not_open"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := o6Now()
			const runID = "20261106-090000-aaaa"
			w, it := o6OpenItem("wi-old", runID, now.Add(-30*time.Hour), now.Add(-20*time.Hour))
			h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
			h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true}}
			stub := &triageStub{
				input: triageMergeable(runID, orchestrator.TriageAfter(rigor.Default)),
				// A host's own words are untrusted text: the refusal reaches
				// the tick wrapped in whatever it said, and none of it is the
				// log's or the question's business.
				mergeErr: fmt.Errorf("merging pull request 7 for acme/app: %w", tc.err),
			}
			h.tick.Triage = orchestrator.TriageSeams{Read: stub, Act: stub, Log: stub}

			rep := h.step()
			if len(stub.merged) != 1 {
				t.Fatalf("the cycle asked for %d merge(s), want the one the rule judged", len(stub.merged))
			}
			if len(stub.cancelled) != 0 {
				t.Errorf("a refused merge stopped the run: %+v", stub.cancelled)
			}
			if rep.Triaged != 1 {
				t.Errorf("the cycle reports %d triaged run(s), want one", rep.Triaged)
			}
			if len(stub.logged) != 1 {
				t.Fatalf("the cycle logged %d entries, want one: %+v", len(stub.logged), stub.logged)
			}
			text := stub.logged[0].Text
			for _, want := range []string{string(orchestrator.MergeAsIs), string(orchestrator.ReasonMergeRefused), tc.code} {
				if !strings.Contains(text, want) {
					t.Errorf("the line %q does not carry %s", text, want)
				}
			}
			for _, unwanted := range []string{"(merged)", "acme/app", "pull request 7"} {
				if strings.Contains(text, unwanted) {
					t.Errorf("the line carries %q, and a refusal is not that: %q", unwanted, text)
				}
			}
			d, ok := h.state().Decision(runID + "-" + "triage")
			if !ok || d.WaitingOn != orchestrator.OnPerson || d.Resolved() {
				t.Fatalf("a refused merge raised %+v, want an open question waiting on a person", d)
			}
			if !strings.Contains(d.Question, tc.code) {
				t.Errorf("the question %q does not carry the closed code %s", d.Question, tc.code)
			}
			if tc.code == "uncorroborated" && !strings.Contains(d.Question, "corroborate") {
				t.Errorf("the question does not say why the daemon will not land it: %q", d.Question)
			}
			if got := h.state().WorkItems; len(got) != 1 {
				t.Errorf("a refused merge filed work: %+v", got)
			}
		})
	}
}

// TestTickNeverMergesAnAdoptedItemWithoutAPerson is D2702 at the second place
// this package lands work: the long-run rule reads a run's inputs and never the
// item they belong to, so an item the daemon adopted at start-up — the one
// adoption writes with no approval of a person's (adopt.go) — reaches the
// MergeAsIs gate with every input it asks for green. The ladder's rung 3 refuses
// an adopted item, and so does this: the merge is not asked for, the line
// carries the outcome and the refusal under its closed code, and the person the
// approval belongs to is asked, which is the shape an actor's own refusal is
// recorded in.
//
// Mutation: drop the guard and a run the daemon adopted at start-up has its
// pull request merged with no person ever having read it.
func TestTickNeverMergesAnAdoptedItemWithoutAPerson(t *testing.T) {
	now := o6Now()
	const runID = "20261106-090000-aaaa"
	h := newHarness(t, tickState(t, now, nil, nil), now)
	// The item is the one adoption itself writes, through the store, so what
	// the rule reads is a document this release accepted: the item carries no
	// approval, and the attempt under it is twenty hours old.
	seeded := adoptNode(t, h.db, now.Add(-20*time.Hour), &stubLease{held: true})
	lister := &adoptLister{runs: []orchestrator.RunInFlight{adoptRun(runID, "")}}
	if n, err := orchestrator.Adopt(context.Background(), lister, seeded); err != nil || n != 1 {
		t.Fatalf("adoption wrote %d items and answered %v", n, err)
	}
	w := h.state().WorkItems[0]
	if !w.Adopted || w.Approved != nil {
		t.Fatalf("the item reads %+v, and adoption writes it adopted and unapproved", w)
	}

	h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true}}
	stub := &triageStub{input: triageMergeable(runID, orchestrator.TriageAfter(rigor.Default))}
	h.tick.Triage = orchestrator.TriageSeams{Read: stub, Act: stub, Log: stub}

	rep := h.step()
	if rep.Triaged != 1 {
		t.Fatalf("the cycle triaged %d run(s), and the adopted run's attempt is past the threshold", rep.Triaged)
	}
	if len(stub.merged) != 0 {
		t.Fatalf("the cycle asked for %d merge(s) of an item no person approved: %+v", len(stub.merged), stub.merged)
	}
	if len(stub.cancelled) != 0 {
		t.Fatalf("a merge this rule may not make stopped the run: %+v", stub.cancelled)
	}
	if len(stub.logged) != 1 {
		t.Fatalf("the cycle logged %d entries, want one: %+v", len(stub.logged), stub.logged)
	}
	text := stub.logged[0].Text
	for _, want := range []string{string(orchestrator.MergeAsIs), string(orchestrator.ReasonMergeRefused), "unapproved"} {
		if !strings.Contains(text, want) {
			t.Errorf("the line %q does not carry %s", text, want)
		}
	}
	if strings.Contains(text, "(merged)") {
		t.Errorf("the line reads as a merge that landed: %q", text)
	}
	d, ok := h.state().Decision(runID + "-triage")
	if !ok || d.WaitingOn != orchestrator.OnPerson || d.Resolved() {
		t.Fatalf("the refusal raised %+v, want an open question waiting on a person", d)
	}
	if !strings.Contains(d.Question, "unapproved") || !strings.Contains(d.Question, "Approve") {
		t.Errorf("the question %q does not say what a person has to do about the item", d.Question)
	}
	if got := h.state().WorkItems; len(got) != 1 || got[0].Phase != orchestrator.PhaseRunning || got[0].Approved != nil {
		t.Errorf("the item is %+v, and a refused merge leaves it where it was, unapproved", got)
	}
}

// TestTickEndsTheCycleOnAMergeThatFailed: a merge the actor failed at for a
// reason that is not a refusal is an outage — the host did not answer — so the
// cycle ends for the next one to retry, and the run is left unfenced and
// unasked rather than half documented.
func TestTickEndsTheCycleOnAMergeThatFailed(t *testing.T) {
	now := o6Now()
	const runID = "20261106-090000-aaaa"
	w, it := o6OpenItem("wi-old", runID, now.Add(-30*time.Hour), now.Add(-20*time.Hour))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	h.reader.reports = []orchestrator.RunReport{{RunID: runID, Started: true}}
	stub := &triageStub{
		input:    triageMergeable(runID, orchestrator.TriageAfter(rigor.Default)),
		mergeErr: errors.New("the host answered 500"),
	}
	h.tick.Triage = orchestrator.TriageSeams{Read: stub, Act: stub, Log: stub}

	if _, err := h.tick.Step(context.Background()); err == nil {
		t.Fatal("a merge that failed for an outage ended the cycle as a success")
	}
	if len(stub.logged) != 0 {
		t.Errorf("a cycle that died in the act fenced the run: %+v", stub.logged)
	}
	if got := h.state().Decisions; len(got) != 0 {
		t.Errorf("an outage raised a question, and a retry asks it again: %+v", got)
	}
	if got := h.state().WorkItems; len(got) != 1 {
		t.Errorf("an outage filed work: %+v", got)
	}
}
