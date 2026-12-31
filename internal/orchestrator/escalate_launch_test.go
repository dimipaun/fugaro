package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// The ladder's executor (E10a): the rungs it walks, rung 0's rebase and rung
// 2's one stronger pass, and the floor it leaves where it is.
//
// What is pinned here is the walking and never the deciding: the decision is
// E1's and is tested there, and the readings, the launcher, the comment and the
// log are all a stub, so every assertion below is about what the cycle did with
// an answer it was given. The store is the real one (internal/gcpfake), so the
// ledger these tests read back is a document this release accepted.

// ladderStub is the ladder's four seams as a test sets them: the readings by
// item, the launches it was asked for, the comments it was handed and the lines
// it was given. A launch is recorded and nothing is started.
//
// running is what makes a run under way watchable without one: while it is set,
// a run the stub was asked to start and that has not finished comes back as the
// reading's Running. That is the healthy case — the ledger usually already
// names the rung the run is spending — and the same reading is what a cycle that
// died between asking for the run and writing the rung leaves behind.
type ladderStub struct {
	t          *testing.T
	reads      map[string]orchestrator.LadderReading
	running    bool
	readErr    error
	launchErr  error
	commentErr error
	launched   []orchestrator.LadderRequest
	comments   []string
	lines      []orchestrator.Entry
	// onLaunch runs while the stub is being asked for a run, which is what lets
	// a test read the node at that moment: the write a launch depends on either
	// landed before the launcher was asked or it did not.
	onLaunch func(orchestrator.LadderRequest)
	// strengths and engine are the catalog and the item's own engine rung 2
	// picks from; ladderTick sets the two engines the migrated grades become.
	strengths map[string]int
	engine    string
}

func (l *ladderStub) seams(th escalation.Thresholds) orchestrator.LadderSeams {
	return orchestrator.LadderSeams{Thresholds: th, Read: l, Launch: l, Comment: l, Log: l, Engines: l}
}

func (l *ladderStub) LadderEngines(_ context.Context, _ orchestrator.WorkItem) (map[string]int, string, error) {
	return l.strengths, l.engine, nil
}

func (l *ladderStub) LadderFacts(_ context.Context, item orchestrator.WorkItem) (orchestrator.LadderReading, error) {
	if l.readErr != nil {
		return orchestrator.LadderReading{}, l.readErr
	}
	read, ok := l.reads[item.ID]
	if !ok {
		l.t.Fatalf("the ladder read %q, which this test gave no reading for", item.ID)
	}
	if l.running {
		for _, req := range l.launched {
			if req.Item.ID == item.ID {
				read.Read, read.Running = true, req.RunID
				break
			}
		}
	}
	return read, nil
}

func (l *ladderStub) LaunchLadder(_ context.Context, req orchestrator.LadderRequest) error {
	if l.launchErr != nil {
		return l.launchErr
	}
	l.launched = append(l.launched, req)
	if l.onLaunch != nil {
		l.onLaunch(req)
	}
	return nil
}

func (l *ladderStub) LadderComment(_ context.Context, _ orchestrator.WorkItem, body string) error {
	if l.commentErr != nil {
		return l.commentErr
	}
	l.comments = append(l.comments, body)
	return nil
}

func (l *ladderStub) Append(_ context.Context, entry orchestrator.Entry) error {
	if i := l.line(orchestrator.EntryID(entry.Subject, entry.Transition)); i >= 0 {
		l.lines[i] = entry
		return nil
	}
	l.lines = append(l.lines, entry)
	return nil
}

// line is where the line under id is, as a log that writes by key holds it.
func (l *ladderStub) line(id string) int {
	return slices.IndexFunc(l.lines, func(e orchestrator.Entry) bool { return orchestrator.EntryID(e.Subject, e.Transition) == id })
}

func (l *ladderStub) LoggedRun(_ context.Context, id string) (string, error) {
	if i := l.line(id); i >= 0 {
		return l.lines[i].RunID, nil
	}
	return "", nil
}

// ladderTick is a tick wired to the ladder stub over one state node.
func ladderTick(t *testing.T, s orchestrator.State, now time.Time, runs ...string) (*harness, *ladderStub) {
	t.Helper()
	h := newHarness(t, s, now, runs...)
	l := &ladderStub{t: t, reads: map[string]orchestrator.LadderReading{},
		strengths: map[string]int{engineStrong: 10, engineStrongest: 20}}
	h.tick.Ladder = l.seams(escalation.DefaultThresholds())
	return h, l
}

// reading is what the daemon read about an item: a mode, an age, a head and no
// churn. Read true, because a reading that was not made is a person's question
// and not rung 1.
func reading(mode rigor.Rigor, elapsed time.Duration, head string) orchestrator.LadderReading {
	return orchestrator.LadderReading{Read: true, PROpen: true, Stalled: true, Mode: mode, Elapsed: elapsed, Churn: escalation.KindNone, HeadSHA: head}
}

// spentOn is one item of these tests' shape: an item whose approval a retry
// spent, whose own two runs under it failed, and the ledger the test hands it.
// An item in this position is one both the planner and the ladder's rung 1 gate
// hold nothing for, so what a tick does with it is the executor's and nothing
// else's.
func spentOn(t *testing.T, id string, now time.Time, e *orchestrator.Escalation, deps ...string) (orchestrator.WorkItem, []orchestrator.Intent) {
	t.Helper()
	at := now.Add(-2 * time.Hour)
	w := spentItem(t, id, now, at)
	w.Phase = orchestrator.PhaseFailed
	w.DependsOn = deps
	w.Escalation = e
	return w, twoAttempts(id, at, now.Add(-100*time.Minute), w)
}

// stack is a node carrying the items and intents a test built.
func stack(t *testing.T, now time.Time, items []orchestrator.WorkItem, intents []orchestrator.Intent) orchestrator.State {
	t.Helper()
	s := o6Node(t, now, items...)
	s.Intents = intents
	return s
}

// rebased is the ledger of an item whose cheap step is spent: it is at rung 0,
// and the transition records the head the rebase ran at, which is what stops
// the ladder from rebasing that head again.
func rebased(now time.Time, head string, outer int) *orchestrator.Escalation {
	e := ledger(escalation.R0, outer, step("", escalation.R0, escalation.ReasonRebase, now.Add(-time.Hour), head))
	return &e
}

// rungs is the ledger's rungs, oldest first.
func rungs(e *orchestrator.Escalation) []string {
	if e == nil {
		return nil
	}
	out := make([]string, 0, len(e.Transitions))
	for _, tr := range e.Transitions {
		out = append(out, string(tr.To))
	}
	return out
}

// TestTickR0OncePerHead is G4's first bound: rung 0 is the cheap step and it is
// spent by the head it looked at, so a head already rebased is never rebased
// again — while a head the item has not seen is, because a rebase is what moves
// a stalled pull request onto a base that moved under it.
//
// Mutation: record the rung without the head it was decided at and the same
// rebase is launched again on the next cycle.
func TestTickR0OncePerHead(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now,
		"20261107-120000-c0de", "20261107-130000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

	if !orchestrator.LadderMayRun(h.state(), w) {
		t.Error("LadderMayRun denies the run this cycle starts under a spent approval")
	}
	h.step()
	if len(l.launched) != 1 {
		t.Fatalf("the ladder launched %d runs for an item stalled at a head no rebase has seen", len(l.launched))
	}
	req := l.launched[0]
	if req.Recipe != orchestrator.RecipeRebase || req.Rung != escalation.R0 || req.Engine != "" {
		t.Fatalf("the launch is %+v, and rung 0 is a rebase that runs at the item's own configuration", req)
	}
	if req.Item.ID != "wi-1" || req.RunID == "" {
		t.Fatalf("the launch is %+v, and rung 0 starts an item of this node", req)
	}

	e := itemAt(t, h.state(), "wi-1").Escalation
	if e == nil || e.Rung != escalation.R0 || e.OuterAttempts != 1 {
		t.Fatalf("the ledger reads %+v after the rebase, and rung 0 spends one outer run", e)
	}
	if len(e.Transitions) != 1 || e.Transitions[0].HeadSHA != headA || e.Transitions[0].Reason != escalation.ReasonRebase {
		t.Fatalf("the transition is %+v, and it records the head the rebase was spent by", e.Transitions)
	}

	h.step()
	if len(l.launched) != 1 {
		t.Fatalf("the ladder launched %+v for a head it has already rebased", l.launched[1:])
	}

	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headB)
	h.step()
	if len(l.launched) != 2 {
		t.Fatalf("the ladder launched %d runs, and a head no rebase has seen is rung 0's", len(l.launched))
	}
	if got := rungs(itemAt(t, h.state(), "wi-1").Escalation); len(got) != 2 || got[1] != string(escalation.R0) {
		t.Fatalf("the ledger reads %v, and a second rebase is a second rung 0 transition", got)
	}
}

// An item another queue holds is that queue's: no ladder run, no rung spent.
func TestTickLadderNeedsTheItemsClaim(t *testing.T) {
	now := o6Now()
	oldQueue := &orchestrator.LaunchHeld{Err: orchestrator.ErrItemClaimed, CycleGoesOn: true}
	for name, tc := range map[string]struct {
		guard heldElsewhere
		old   int
	}{
		"held by another":        {},
		"still in the old one's": {guard: heldElsewhere{err: oldQueue}, old: 1},
	} {
		t.Run(name, func(t *testing.T) {
			w, its := spentOn(t, "wi-1", now, nil)
			h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
			l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
			h.tick.Ladder.Launch = orchestrator.ClaimedLadder(tc.guard, h.state().AgentID, l)
			rep := h.step()
			if len(l.launched) != 0 || itemAt(t, h.state(), "wi-1").Escalation != nil {
				t.Errorf("the ladder launched %d runs of an item it does not hold", len(l.launched))
			}
			if rep.Skipped != 1 || len(rep.OldQueue) != tc.old || rep.LadderErr != nil {
				t.Errorf("skipped %d, old queue %v, error %v", rep.Skipped, rep.OldQueue, rep.LadderErr)
			}
		})
	}
}

// TestTickR2OnceThenR3Or4 is the red step and G4's second bound: the one
// stronger single pass runs at most once, and a second look at the same item
// moves it on — to the merge or the split the rung past it is — rather than
// spending a second rung 2 run.
//
// Mutation: record the transition and leave the ledger at the rung it was at,
// and the next cycle launches a second `escalate`.
func TestTickR2OnceThenR3Or4(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	l.reads["wi-1"] = reading(rigor.POC, 4*time.Hour, headA)

	h.step()
	if len(l.launched) != 1 {
		t.Fatalf("the ladder launched %d runs for an item past its rung 2 threshold", len(l.launched))
	}
	req := l.launched[0]
	if req.Recipe != orchestrator.RecipeEscalate || req.Rung != escalation.R2 || req.Engine != engineStrong {
		t.Fatalf("the launch is %+v, and rung 2 is the one stronger pass at the row's grade", req)
	}
	e := itemAt(t, h.state(), "wi-1").Escalation
	if e.Rung != escalation.R2 || e.OuterAttempts != 2 {
		t.Fatalf("the ledger reads %+v, and the rung 2 run is the second outer run", e)
	}
	if len(e.Transitions) != 2 || e.Transitions[1].Reason != escalation.ReasonAttempts {
		t.Fatalf("the transitions are %+v, and the count of normal runs is what sent it to rung 2", e.Transitions)
	}
	if len(l.comments) != 1 {
		t.Fatalf("the ladder posted %d comments for one move", len(l.comments))
	}

	h.step()
	if len(l.launched) != 1 {
		t.Fatalf("the ladder launched %+v, and the one rung 2 run is spent", l.launched[1:])
	}
	e = itemAt(t, h.state(), "wi-1").Escalation
	if got := rungs(e); len(got) != 3 || got[2] != string(escalation.R3) {
		t.Fatalf("the ledger reads %v, and what the one rung 2 run leaves is the rung past it", got)
	}
	if e.Transitions[2].Reason != escalation.ReasonR2Clean {
		t.Fatalf("the third transition is %+v, and a review that left nothing blocking merges", e.Transitions[2])
	}
}

// TestTickCriticalPathHalvesAndUsesStrongest is F15 and G7's payoff: the same
// facts that leave an ordinary item to its own loop send the item another
// approved, unfinished item waits on to rung 2, at the strongest grade — the
// flag scales every clock the decision reads and raises the grade the one
// stronger pass runs at.
//
// Mutation: return the row's grade without reading the flag and the launch
// below is a strong run over an item the repository is waiting for.
func TestTickCriticalPathHalvesAndUsesStrongest(t *testing.T) {
	now := o6Now()
	one, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	two, it2 := spentOn(t, "wi-2", now, rebased(now, headA, 1), "wi-1")
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{one, two}, append(its, it2...)), now,
		"20261107-120000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, 5*time.Hour, headA)
	l.reads["wi-2"] = reading(rigor.Pro, 5*time.Hour, headA)

	h.step()

	if len(l.launched) != 1 || l.launched[0].Item.ID != "wi-1" {
		t.Fatalf("the ladder launched %+v, and only the item another one waits on escalates", l.launched)
	}
	req := l.launched[0]
	if req.Rung != escalation.R2 || req.Engine != engineStrongest {
		t.Fatalf("the launch is %+v, and a critical-path rung 2 runs at the strongest grade", req)
	}
	e1 := itemAt(t, h.state(), "wi-1").Escalation
	if e1.Rung != escalation.R2 || len(e1.Transitions) != 2 {
		t.Fatalf("the ledger of the item on the critical path reads %+v", e1)
	}
	if tr := e1.Transitions[1]; tr.Reason != escalation.ReasonCriticalPath {
		t.Fatalf("the transition is %+v, and the halved clock is why it escalated before its mode's own", tr)
	}

	// The item nothing waits on has the same age, the same attempts and the
	// same mode, and six hours is past no threshold of Pro's.
	e2 := itemAt(t, h.state(), "wi-2").Escalation
	if e2.Rung != escalation.R0 || len(rungs(e2)) != 1 {
		t.Fatalf("the item nothing waits on reads %+v, and nothing has escalated it", e2)
	}
}

// TestTickCrashMidRungIsIdempotent is G4 across a crash: a cycle that asked its
// launcher for a run and died before the write that would have recorded it
// leaves an item whose ledger reads untouched, and the reading is all the cycle
// after it has to go on — so that cycle leaves the item alone rather than
// starting the same rebase a second time. The healthy half of the same reading,
// a recorded rung with its run still going, is
// TestTickInFlightRungIsNotAnsweredOver.
//
// Mutation: decide from the node alone and ignore a ladder run that has not
// reported, and the cycle below starts a second rebase for one head.
func TestTickCrashMidRungIsIdempotent(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

	// The crash: a run this daemon started, and the ledger write that never
	// landed. The reading is what a restart has instead of the write.
	l.running = true
	l.launched = []orchestrator.LadderRequest{{
		Item: orchestrator.WorkItem{ID: "wi-1"}, RunID: "20261107-110000-c0de",
		Recipe: orchestrator.RecipeRebase, Rung: escalation.R0,
	}}
	before := h.rev()

	h.step()

	if len(l.launched) != 1 {
		t.Fatalf("the ladder launched %+v over a rung whose run has not reported", l.launched[1:])
	}
	if h.mint.calls != 0 {
		t.Fatalf("the cycle minted %d run ids, and a rung already in flight is not started again", h.mint.calls)
	}
	if got := h.rev(); got != before {
		t.Fatalf("the node moved from revision %d to %d, and a cycle that decides nothing writes nothing", before, got)
	}
	if e := itemAt(t, h.state(), "wi-1").Escalation; e != nil {
		t.Fatalf("the ledger reads %+v, and a rung in flight is recorded once", e)
	}
}

// TestTickUnsetPickRefuses is G5 through the executor: a row with no engine
// pick is a choice nobody made, and the ladder asks a person instead of running
// the one stronger pass on whatever a default would have been. The question is asked
// once, under the item's own id, so a daemon that restarts into it asks nothing
// more.
func TestTickUnsetPickRefuses(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now)
	th := escalation.DefaultThresholds()
	row := th.Rows[rigor.POC]
	row.Pick = ""
	th.Rows[rigor.POC] = row
	h.tick.Ladder = l.seams(th)
	l.reads["wi-1"] = reading(rigor.POC, 4*time.Hour, headA)

	h.step()

	if len(l.launched) != 0 {
		t.Fatalf("the ladder launched %+v at a grade nobody set", l.launched)
	}
	got := h.state()
	d, ok := got.Decision("wi-1-escalation")
	if !ok {
		t.Fatal("the ladder refused to decide a rung and left no question for a person")
	}
	if d.WaitingOn != orchestrator.OnPerson {
		t.Errorf("the question waits on %q, and a grade nobody set is a person's to set", d.WaitingOn)
	}
	if len(h.sink.got) != 1 || h.sink.got[0].Subject != "wi-1-escalation" {
		t.Fatalf("the cycle told a person %+v, and a refusal is one question", h.sink.got)
	}
	if e := itemAt(t, got, "wi-1").Escalation; e.Rung != escalation.R0 || len(rungs(e)) != 1 {
		t.Fatalf("the ledger reads %+v, and a refusal moves no rung", e)
	}

	h.step()
	if len(h.sink.got) != 1 {
		t.Fatalf("the cycle asked a person again: %+v", h.sink.got[1:])
	}
	if len(itemAt(t, h.state(), "wi-1").Escalation.Transitions) != 1 {
		t.Fatal("the second cycle moved a ledger over a refusal")
	}
}

// TestTickDependsOnCycleDoesNotLoop is G7's fail-closed half: DependsOn is a
// graph a session writes and a cycle in it is a graph somebody wrote, so the
// critical-path flag is read off the node in one pass and never by walking the
// graph — and an item two items of a cycle wait on is on a critical path, while
// neither of the two, each held by the other, is started.
//
// Mutation: walk each item's dependencies recursively and this test never
// returns.
func TestTickDependsOnCycleDoesNotLoop(t *testing.T) {
	now := o6Now()
	one, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	two, it2 := spentOn(t, "wi-2", now, rebased(now, headA, 1), "wi-1", "wi-3")
	three, it3 := spentOn(t, "wi-3", now, rebased(now, headA, 1), "wi-1", "wi-2")
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{one, two, three}, append(append(its, it2...), it3...)), now,
		"20261107-120000-c0de")
	for _, id := range []string{"wi-1", "wi-2", "wi-3"} {
		l.reads[id] = reading(rigor.Pro, 5*time.Hour, headA)
	}

	rep := h.step()

	if len(l.launched) != 1 || l.launched[0].Item.ID != "wi-1" {
		t.Fatalf("the ladder launched %+v, and only the item the cycle waits on is started", l.launched)
	}
	if req := l.launched[0]; req.Rung != escalation.R2 || req.Engine != engineStrongest {
		t.Fatalf("the launch is %+v, and an item a cycle waits on is on a critical path", req)
	}
	if rep.Escalated != 1 {
		t.Fatalf("the cycle reports %d escalations, and one item moved", rep.Escalated)
	}
	for _, id := range []string{"wi-2", "wi-3"} {
		e := itemAt(t, h.state(), id).Escalation
		if e.Rung != escalation.R0 || len(rungs(e)) != 1 {
			t.Fatalf("the ledger of %s reads %+v, and an item held by the other starts nothing", id, e)
		}
	}
}

// TestTickCostCeilingEscalates is D2038 and G9: a ceiling a person set is a
// stop on spend that comes before the cheap step and before the clock, and an
// item past it goes to the rung that ends the spending rather than to another
// run.
//
// Mutation: read the ceiling after the cheap step, or not at all, and the item
// below is left where it is with the spend still climbing.
func TestTickCostCeilingEscalates(t *testing.T) {
	now := o6Now()
	one, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	two, it2 := spentOn(t, "wi-2", now, rebased(now, headA, 1))
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{one, two}, append(its, it2...)), now)
	th := escalation.DefaultThresholds()
	th.CostCeiling = 20
	h.tick.Ladder = l.seams(th)
	over := reading(rigor.Pro, 0, headA)
	over.CostUSD = 25
	l.reads["wi-1"] = over
	l.reads["wi-2"] = reading(rigor.Pro, 0, headA)

	h.step()

	if len(l.launched) != 0 {
		t.Fatalf("the ladder launched %+v for an item past its cost ceiling", l.launched)
	}
	e := itemAt(t, h.state(), "wi-1").Escalation
	if e.Rung != escalation.R3 {
		t.Fatalf("the ledger reads %+v, and the cost ceiling is a stop and not another run", e)
	}
	if tr := e.Transitions[len(e.Transitions)-1]; tr.Reason != escalation.ReasonCost {
		t.Fatalf("the transition is %+v, and the spend is what ended the climb", tr)
	}
	if other := itemAt(t, h.state(), "wi-2").Escalation; other.Rung != escalation.R0 || len(rungs(other)) != 1 {
		t.Fatalf("the item under no ceiling reads %+v, and nothing sends it past rung 1", other)
	}
}

// TestTickLadderRunInFlight: a ladder run that has not reported is a wait, so
// however long it runs its cycles are not the breaker's.
func TestTickLadderRunInFlight(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now)
	running := reading(rigor.Pro, time.Hour, headA)
	running.Running = "20261107-120000-c0de"
	l.reads["wi-1"] = running

	for i := range 4 {
		if rep := h.step(); rep.Outcome != orchestrator.CycleInFlight || rep.Waited != 1 {
			t.Fatalf("cycle %d reports %+v", i+1, rep)
		}
	}
	if d := h.state().Decisions; len(d) != 0 {
		t.Fatalf("a running ladder run raised %+v", d)
	}
}

// TestTickWritesTransitionMarker is E8 read back: every move ends a comment
// with the marker naming the run that wrote it and the rung the item moved to,
// and the log keeps one line per move under the id the move derives.
//
// Mutation: post the comment without the marker and a later follow-up cannot
// tell the ladder's comment from an agent's quoted text.
func TestTickWritesTransitionMarker(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

	h.step()

	if len(l.comments) != 1 {
		t.Fatalf("the ladder posted %d comments for one move", len(l.comments))
	}
	runID, rung, ok := gitprov.TransitionOf(l.comments[0])
	if !ok || rung != string(escalation.R0) {
		t.Fatalf("the comment %q carries no transition marker for rung 0", l.comments[0])
	}
	if runID != l.launched[0].RunID {
		t.Fatalf("the marker names run %q and the rung started %q", runID, l.launched[0].RunID)
	}
	if len(l.lines) != 1 {
		t.Fatalf("the log holds %d lines for one move", len(l.lines))
	}
	entry := l.lines[0]
	if entry.Subject != "wi-1" || entry.Transition != "ladder-r0-1" {
		t.Fatalf("the line is %+v, and a move is logged under the item and the rung", entry)
	}
	if !strings.Contains(entry.Text, string(escalation.ReasonRebase)) || !strings.Contains(entry.Text, string(escalation.R0)) {
		t.Fatalf("the line reads %q, and the reason and the rung are what it records", entry.Text)
	}
}

// TestTickLaunchesWithinTheItemsApproval is G15 and D2042: every run the ladder
// starts is covered by the item's own approval — the one standing on it, or the
// one a retry spent — and an item nobody approved, or one whose spent approval
// covers no attempt of the spec as it now stands, is left exactly where it is.
//
// Mutation: launch without reading ladderCoveredAt and the first case below
// starts a rebase under an approval that does not exist.
func TestTickLaunchesWithinTheItemsApproval(t *testing.T) {
	now := o6Now()

	t.Run("an item nobody approved starts nothing", func(t *testing.T) {
		s := stack(t, now, []orchestrator.WorkItem{workItemOf("wi-1")}, nil)
		h, l := ladderTick(t, s, now)
		l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

		h.step()

		if len(l.launched) != 0 || len(l.comments) != 0 {
			t.Fatalf("the ladder acted %+v on an item nobody approved", l.launched)
		}
		if e := itemAt(t, h.state(), "wi-1").Escalation; e != nil {
			t.Fatalf("the ledger reads %+v, and the ladder has no approval of its own", e)
		}
	})

	t.Run("an item a spent approval covers nothing of starts nothing", func(t *testing.T) {
		w := spentItem(t, "wi-1", now, now.Add(-2*time.Hour))
		w.Phase = orchestrator.PhaseFailed
		h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, nil), now)
		l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

		h.step()

		if len(l.launched) != 0 {
			t.Fatalf("the ladder launched %+v on an approval that covers no attempt of the item", l.launched)
		}
		if e := itemAt(t, h.state(), "wi-1").Escalation; e != nil {
			t.Fatalf("the ledger reads %+v, and nothing covered the run", e)
		}
	})

	t.Run("an item its approval covers starts the run", func(t *testing.T) {
		w, its := spentOn(t, "wi-1", now, nil)
		h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
		l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

		h.step()

		if len(l.launched) != 1 || l.launched[0].Recipe != orchestrator.RecipeRebase {
			t.Fatalf("the ladder launched %+v for an item its approval covers", l.launched)
		}
	})
}

// TestTickUnapprovedDependsOnDoesNotHalve is the other half of G7: the flag
// halves every clock the decision reads and raises the grade of the one
// stronger pass, and an item an agent added and nobody approved must reach
// neither — so the same facts that escalate for an approved waiter leave the
// item alone for an unapproved one.
//
// Mutation: drop the approval from the flag and the second case below climbs on
// a dependency nobody has agreed to.
func TestTickUnapprovedDependsOnDoesNotHalve(t *testing.T) {
	now := o6Now()

	t.Run("a person approved the item that waits", func(t *testing.T) {
		one, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
		two, it2 := spentOn(t, "wi-2", now, rebased(now, headA, 1), "wi-1")
		h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{one, two}, append(its, it2...)), now,
			"20261107-120000-c0de")
		l.reads["wi-1"] = reading(rigor.Pro, 5*time.Hour, headA)
		l.reads["wi-2"] = reading(rigor.Pro, 5*time.Hour, headA)

		h.step()

		if len(l.launched) != 1 || l.launched[0].Engine != engineStrongest {
			t.Fatalf("the ladder launched %+v, and an approved waiter puts the item on a critical path", l.launched)
		}
	})

	t.Run("nobody approved the item that waits", func(t *testing.T) {
		pending := workItemOf("wi-2")
		pending.DependsOn = []string{"wi-1"}
		one, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
		h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{one, pending}, its), now)
		l.reads["wi-1"] = reading(rigor.Pro, 5*time.Hour, headA)
		l.reads["wi-2"] = reading(rigor.Pro, 5*time.Hour, headA)

		h.step()

		if len(l.launched) != 0 {
			t.Fatalf("the ladder launched %+v on a dependency nobody approved", l.launched)
		}
		if e := itemAt(t, h.state(), "wi-1").Escalation; e.Rung != escalation.R0 || len(rungs(e)) != 1 {
			t.Fatalf("the ledger reads %+v, and an unapproved waiter halves nothing", e)
		}
	})
}

// TestTickR0AtMostTwicePerItem is G4's third bound and D2042's: two rebases are
// what an item may spend on rung 0, so a third head — a rebase's own push, and
// the push after that — is not another cheap step but the item's own loop.
//
// Mutation: count the rebases by the ledger's rung instead of its transitions
// and the loop MaxRebases ends reopens: every new head is rung 0 again.
func TestTickR0AtMostTwicePerItem(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now,
		"20261107-120000-c0de", "20261107-130000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
	h.step()

	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headB)
	h.step()

	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, "1c2d3e4f5061728394a5b6c7d8e9f01234567890")
	h.step()

	if len(l.launched) != 2 {
		t.Fatalf("the ladder launched %d runs, and rung 0 is two rebases an item", len(l.launched))
	}
	e := itemAt(t, h.state(), "wi-1").Escalation
	if got := rungs(e); len(got) != 2 || got[0] != string(escalation.R0) || got[1] != string(escalation.R0) {
		t.Fatalf("the ledger reads %v, and the third head bought no third rebase", got)
	}
	if e.OuterAttempts != 2 {
		t.Fatalf("the ledger counts %d outer runs, and two rebases are two", e.OuterAttempts)
	}
}

// TestTickR0DoesNotWalkBackFromR1 is the ledger's order at its most dangerous:
// an item that has reached rung 1 with no head rebased yet is one the decision
// still answers rung 0 for — the head is a fact the transitions hold and the
// rung does not — and a rebase written over it is the move the state refuses as
// a rung passed, so a cycle that launched one would start a run nobody recorded
// and then fail on the write, every tick, for as long as the head stayed new.
//
// Mutation: keep rung 0 out of the "a rung passed is a rung spent" rule and the
// cycle below launches a rebase and fails on the ledger write.
func TestTickR0DoesNotWalkBackFromR1(t *testing.T) {
	now := o6Now()
	resumed := ledger(escalation.R1, 1,
		step("", escalation.R1, escalation.ReasonAttempts, now.Add(-time.Hour), ""))
	w, its := spentOn(t, "wi-1", now, &resumed)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
	before := h.rev()

	rep := h.step()

	if len(l.launched) != 0 {
		t.Fatalf("the ladder launched %+v over a rung the item has already reached", l.launched)
	}
	if h.mint.calls != 0 {
		t.Fatalf("the cycle minted %d run ids, and no rung is walked back to", h.mint.calls)
	}
	if rep.Escalated != 0 {
		t.Fatalf("the cycle reports %d escalations, and nothing moved", rep.Escalated)
	}
	e := itemAt(t, h.state(), "wi-1").Escalation
	if got := rungs(e); len(got) != 1 || got[0] != string(escalation.R1) {
		t.Fatalf("the ledger reads %v, and nothing is written over the rung the item is at", got)
	}
	if got := h.rev(); got != before {
		t.Fatalf("the node moved from revision %d to %d, and a rung past is not walked", before, got)
	}
}

// TestTickRungOneIsTodaysResume: rung 1 is the floor of the ladder and the
// item's own loop is what resumes it, so the executor starts nothing, records
// nothing and says nothing. An item sitting at the floor is not a move: a cycle
// that treated it as one would post a comment on every idle pull request and
// report progress it never made.
//
// Mutation: give the floor a move of its own and the cycle below fails on a
// transition with no reason, which is the one thing the ledger will not take.
func TestTickRungOneIsTodaysResume(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now)
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
	before := h.rev()

	rep := h.step()

	if len(l.launched) != 0 || h.mint.calls != 0 {
		t.Fatalf("the ladder launched %+v at the floor, and rung 1 is the loop's own resume", l.launched)
	}
	if len(l.comments) != 0 || len(l.lines) != 0 {
		t.Fatalf("the ladder said %+v about a rung no run carries", l.comments)
	}
	if rep.Escalated != 0 {
		t.Fatalf("the cycle reports %d escalations, and the floor is not one", rep.Escalated)
	}
	if got := rungs(itemAt(t, h.state(), "wi-1").Escalation); len(got) != 1 {
		t.Fatalf("the ledger reads %v, and no transition records the floor", got)
	}
	if got := h.rev(); got != before {
		t.Fatalf("the node moved from revision %d to %d, and the floor writes nothing", before, got)
	}
}

// TestTickDoesNotStartBesideTheLoop is the loop's own two conditions, which a
// ladder run obeys like any other: an item a run is moving through is not one to
// start beside it, and an item still waiting on work that is not done is not one
// to rebase — the rebase moves the head the item waiting on it is pinned to.
//
// Mutation: gate the ladder on the item's approval alone and both items below
// are escalated while the loop still holds them.
func TestTickDoesNotStartBesideTheLoop(t *testing.T) {
	now := o6Now()

	t.Run("an item another unfinished item waits on starts nothing", func(t *testing.T) {
		running := spentItem(t, "wi-1", now, now.Add(-2*time.Hour))
		waiting, its := spentOn(t, "wi-2", now, rebased(now, headA, 1), "wi-1")
		h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{running, waiting}, its), now,
			"20261107-120000-c0de")
		l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
		l.reads["wi-2"] = reading(rigor.Pro, 10*time.Hour, headA)

		h.step()

		if len(l.launched) != 0 {
			t.Fatalf("the ladder launched %+v beside the loop", l.launched)
		}
		if e := itemAt(t, h.state(), "wi-1").Escalation; e != nil {
			t.Fatalf("the ledger of the item a run is moving through reads %+v", e)
		}
		if e := itemAt(t, h.state(), "wi-2").Escalation; e.Rung != escalation.R0 || len(rungs(e)) != 1 {
			t.Fatalf("the ledger of the item that waits reads %+v, and nothing escalated it", e)
		}
	})

	t.Run("an item a run is moving through starts nothing", func(t *testing.T) {
		running := spentItem(t, "wi-1", now, now.Add(-2*time.Hour))
		h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{running}, nil), now)
		l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

		h.step()

		if len(l.launched) != 0 || h.mint.calls != 0 {
			t.Fatalf("the ladder launched %+v for an item a run is moving through", l.launched)
		}
		if e := itemAt(t, h.state(), "wi-1").Escalation; e != nil {
			t.Fatalf("the ledger reads %+v, and the item's own loop is where its rung is", e)
		}
	})
}

// TestTickRecordsTheRungAfterTheRun: the run is asked for before the ledger is
// written, because the transition is evidence and not only a spend — the head a
// rebase moved, the review a rung 2 run read — and evidence of a run that never
// started is a rung spent on nothing. The other direction, a run left under way
// with the write that records it not landed, is the reading's Running and is
// what TestTickCrashMidRungIsIdempotent pins.
//
// Mutation: write the rung first and the ledger read at the launcher already
// names a rung nothing has run, which is what TestTickFailedLaunchSpendsNothing
// then finds left behind.
func TestTickRecordsTheRungAfterTheRun(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
	var atLaunch *orchestrator.Escalation
	l.onLaunch = func(req orchestrator.LadderRequest) {
		atLaunch = itemAt(t, h.state(), req.Item.ID).Escalation
	}

	h.step()

	if len(l.launched) != 1 {
		t.Fatalf("the ladder launched %+v for an item its approval covers", l.launched)
	}
	if atLaunch != nil {
		t.Fatalf("the ledger read while the launcher was asked is %+v, and the rung is written once the run has started", atLaunch)
	}
	e := itemAt(t, h.state(), "wi-1").Escalation
	if e == nil || e.Rung != escalation.R0 || len(e.Transitions) != 1 {
		t.Fatalf("the ledger reads %+v after the launch, and the rung a started run spends is recorded", e)
	}
}

// TestTickFailedLaunchSpendsNothing is the state the order above is chosen for:
// a launcher that refuses — and a mint that fails before it — leaves the item
// exactly where it was. The transition is evidence, so writing it first would
// retire the head the transition names (decide.go's rebaseAvailable refuses a
// head a rebase has run at, for good) and, at rung 2, put a run that never
// happened into the count the cycle after it reads rung 3 from: the reason it
// then writes to the ledger and posts on the pull request says the review came
// back, and rung 3's merge gate takes it.
//
// Mutation: write the rung before asking the launcher and every case below
// leaves a transition, and an outer attempt, for a run nothing started.
func TestTickFailedLaunchSpendsNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		led  *orchestrator.Escalation
		read orchestrator.LadderReading
		want []string
	}{
		{name: "rung 0", read: reading(rigor.Pro, time.Hour, headA)},
		{name: "rung 2", led: rebased(o6Now(), headA, 1), read: reading(rigor.POC, 4*time.Hour, headA), want: []string{"R0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := o6Now()
			w, its := spentOn(t, "wi-1", now, tc.led)
			h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
			l.reads["wi-1"] = tc.read
			l.launchErr = errors.New("the launcher refused")
			before := h.rev()

			if rep := h.step(); rep.LadderErr == nil {
				t.Fatalf("the cycle reports %+v, and a launcher that fails is named", rep)
			}

			if got := h.rev(); got != before {
				t.Fatalf("the node moved from revision %d to %d, and a launch that did not start writes nothing", before, got)
			}
			got := rungs(itemAt(t, h.state(), "wi-1").Escalation)
			if len(got) != len(tc.want) {
				t.Fatalf("the ledger reads %v, and a refused launch leaves it exactly as this cycle found it", got)
			}
			if len(l.comments) != 0 {
				t.Fatalf("the ladder posted %v for a run that never started", l.comments)
			}
			// The id is on the log before the launcher is asked, so a start whose
			// answer was lost is asked again under it.
			l.launchErr = nil
			h.step()
			if len(l.launched) != 1 || l.launched[0].RunID != "20261107-120000-c0de" || h.mint.calls != 1 {
				t.Fatalf("launched %+v after %d mints, want the logged id again", l.launched, h.mint.calls)
			}
		})
	}
}

// TestTickInFlightRungIsNotAnsweredOver is the ordinary state the reading's
// Running exists for, and not a crash: a ladder run is not an attempt, so no
// intent is declared for it and an item with one under way reads exactly like
// an idle one — the planner and the ladder's own open-intent guard both see
// nothing — while the ledger already names the rung that run is spending. The
// cycle after the launch must therefore leave the item alone: without the
// reading, rung 2's run still going is answered over with rung 3 and a reason
// that says its review came back, and rung 0's is asked for again at the head
// the run's own rebase has just pushed.
//
// Mutation: drop the reading's Running and both second steps below move an item
// whose run is still going.
func TestTickInFlightRungIsNotAnsweredOver(t *testing.T) {
	for _, tc := range []struct {
		name string
		led  *orchestrator.Escalation
		read orchestrator.LadderReading
		next orchestrator.LadderReading
		rung escalation.Rung
		want []string
	}{
		{
			name: "rung 0", read: reading(rigor.Pro, time.Hour, headA),
			next: reading(rigor.Pro, time.Hour, headB), rung: escalation.R0, want: []string{"R0"},
		},
		{
			name: "rung 2", led: rebased(o6Now(), headA, 1), read: reading(rigor.POC, 4*time.Hour, headA),
			next: reading(rigor.POC, 4*time.Hour, headA), rung: escalation.R2, want: []string{"R0", "R2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := o6Now()
			w, its := spentOn(t, "wi-1", now, tc.led)
			h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
			l.reads["wi-1"] = tc.read

			h.step()
			if len(l.launched) != 1 || l.launched[0].Rung != tc.rung {
				t.Fatalf("the ladder launched %+v, and the item is %s's to move", l.launched, tc.rung)
			}
			before, mints := h.rev(), h.mint.calls

			// The run is going and has not reported. Rung 0's own rebase has
			// already pushed by now, which is what the reading's head names.
			l.running, l.reads["wi-1"] = true, tc.next
			h.step()

			if len(l.launched) != 1 || h.mint.calls != mints {
				t.Fatalf("the ladder launched %+v and minted %d more ids, and the run under way is the rung", l.launched[1:], h.mint.calls-mints)
			}
			if got := h.rev(); got != before {
				t.Fatalf("the node moved from revision %d to %d, and a run that has not reported is not answered over", before, got)
			}
			if got := rungs(itemAt(t, h.state(), "wi-1").Escalation); len(got) != len(tc.want) {
				t.Fatalf("the ledger reads %v, and what the item is spending is the rung its run carries", got)
			}
		})
	}
}

// TestTickSpendsNothingWhileTheNodesGuardsHold is the ladder's own copy of the
// three questions Plan asks before it launches anything: a cycle that spent
// while the kill switch holds spends what a person stopped, one on a node past
// its size cap acts on a record that may no longer be the whole one, and one
// while the breaker's question stands lifts a pause a restart may not lift. The
// ladder asks its launcher directly rather than through a plan (E10a), so this
// guard is the executor's and nothing else's, and it is asked before anything
// is minted or launched: a cycle that got past it would start a run for an item
// the node forbids and spend an outer attempt on it.
//
// Mutation: drop the guard, or any one of its three terms, and each of the three
// cases below launches a run the fourth says this node otherwise spends.
func TestTickSpendsNothingWhileTheNodesGuardsHold(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	ready := stack(t, now, []orchestrator.WorkItem{w}, its)
	read := reading(rigor.POC, 4*time.Hour, headA)
	young := reading(rigor.Pro, time.Minute, headA)

	bloated := overCap(t, now, w, its)

	question, ok := orchestrator.WorkspaceDecision(ready, now, "the workspace is stopped")
	if !ok {
		t.Fatal("the refusal raised no question")
	}
	paused := o6Apply(t, ready, question, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	if !orchestrator.BreakerOpen(paused, now) {
		t.Fatal("the node carries the trip's question and does not read as open")
	}

	cases := []struct {
		name  string
		state orchestrator.State
		caps  orchestrator.Caps
		want  int
	}{
		{"the kill switch", ready, withCaps(func(c *orchestrator.Caps) { c.KillSwitch = true }), 0},
		{"a node past its size cap", bloated, o6Caps(), 0},
		{"the breaker's question", paused, o6Caps(), 0},
		{"nothing holding the item", ready, o6Caps(), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tick, l := ladderHeldTick(t, tc.state, now, tc.caps)
			l.reads["wi-1"] = read
			// The node over its cap carries two live items of its own. The two
			// readings are what makes a cycle that got past the guard fail on
			// the launch below rather than on a reading this test never gave:
			// what the ladder decides for them is not this case's.
			l.reads["wi-live"], l.reads["wi-approved"] = young, young

			rep, err := tick.Step(context.Background())
			if err != nil {
				t.Fatalf("the cycle ended as %v", err)
			}
			if len(l.launched) != tc.want {
				t.Fatalf("the ladder launched %+v for an item this node spends %d runs on", l.launched, tc.want)
			}
			if rep.Escalated != tc.want {
				t.Fatalf("the cycle reports %d moves, and this node has %d", rep.Escalated, tc.want)
			}
		})
	}
}

// TestTickAsksAboutAnItemWithALongID is the name the ladder's question is
// written under. A work item id may be 64 characters, which is the longest name
// the state takes (idRE), so the item's own id with a suffix appended is a name
// Apply refuses: the question a person is owed never lands, every tick fails
// trying to write it.
//
// The lengths below are the boundary either side of the cut the digest leaves
// room for. 53 is the longest id the suffix alone still fits, and 54 is the one
// that takes the digest and is shorter than the room the tail takes — the id
// whose name is the whole of it rather than a cut of it.
//
// Mutation: derive the id by appending alone and every cycle below ends with
// the state's own words — the decision id is not a name — instead of asking;
// take the id as a cut of the tail's length and the 54-character one ends the
// cycle with a slice out of range.
func TestTickAsksAboutAnItemWithALongID(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
	}{
		{name: "the longest the suffix fits", id: "wi-" + strings.Repeat("x", 50)},
		{name: "shorter than the room the tail leaves", id: "wi-" + strings.Repeat("x", 51)},
		{name: "exactly the room the tail leaves", id: "wi-" + strings.Repeat("x", 52)},
		{name: "the longest name the state takes", id: "wi-" + strings.Repeat("x", 61)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := o6Now()
			w, its := spentOn(t, tc.id, now, rebased(now, headA, 1))
			h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now)
			l.reads[tc.id] = orchestrator.LadderReading{}

			rep := h.step()

			if rep.Escalated != 0 {
				t.Fatalf("the cycle reports %d moves, and an item it could not read is a question", rep.Escalated)
			}
			s := h.state()
			if len(s.Decisions) != 1 {
				t.Fatalf("the node carries %d decisions, and a reading that was not made is one question", len(s.Decisions))
			}
			d := s.Decisions[0]
			if d.WaitingOn != orchestrator.OnPerson || !strings.Contains(d.Question, tc.id) {
				t.Fatalf("the decision is %+v, and it is the item that could not be read that a person is asked about", d)
			}
			if len(d.ID) > 64 || !strings.HasPrefix(d.ID, "wi-") {
				t.Fatalf("the decision id %q is not a name the item's own id could be written under", d.ID)
			}
			if len(d.ID) < len(tc.id) {
				t.Fatalf("the decision id %q is shorter than the id it names, %q", d.ID, tc.id)
			}
		})
	}
}

// overCap is a node past the size cap the state refuses: the item under test
// with the attempts that put it where it is, and a tail of blocked work a node
// grows past 32 KiB with. The tail is blocked rather than finished so the node
// stays over its cap even after the cycle's own compaction (compact.go): a
// finished tail is archivable and would be dropped, which is the guard this
// fixture exists to hold — a node over its cap after everything droppable has
// gone is one whose record the ladder must not act on.
func overCap(t *testing.T, now time.Time, w orchestrator.WorkItem, its []orchestrator.Intent) orchestrator.State {
	t.Helper()
	s := stack(t, now, []orchestrator.WorkItem{w}, its)
	for i := range 24 {
		held := workItemOf("wi-old-" + twoDigits(i))
		held.Phase = orchestrator.PhaseBlocked
		held.Brief = strings.Repeat("filler ", 250)
		s.WorkItems = append(s.WorkItems, held)
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is %d bytes and the cap is %d", stateBytes(t, s), orchestrator.MaxStateBytes)
	}
	return s
}

// ladderHeldTick is a ladder tick over a node held in memory rather than in the
// store. The states the guards are about are ones the test builds directly: a
// node past its cap after the cycle's own compaction is the one below, and a
// node a person's question has stopped is one no test may write through without
// the question being the node's. So the cycle is handed the state the guard is
// read against, and every write it does not make is the assertion.
func ladderHeldTick(t *testing.T, s orchestrator.State, now time.Time, caps orchestrator.Caps) (*orchestrator.Tick, *ladderStub) {
	t.Helper()
	l := &ladderStub{t: t, reads: map[string]orchestrator.LadderReading{},
		strengths: map[string]int{engineStrong: 10, engineStrongest: 20}}
	tick := &orchestrator.Tick{
		Store:    &ladderHeldNode{s: s},
		Runs:     ladderNoRuns{},
		Launcher: ladderNoLaunch{},
		Mint:     func(time.Time) (string, error) { return "20261107-120000-c0de", nil },
		Caps:     caps,
		Now:      clockAt(now),
		Ladder:   l.seams(escalation.DefaultThresholds()),
	}
	return tick, l
}

// ladderHeldNode is one of those nodes: a state as the test built it, read back
// as it stands.
type ladderHeldNode struct {
	s    orchestrator.State
	etag orchestrator.ETag
}

func (n *ladderHeldNode) Load(context.Context) (orchestrator.State, orchestrator.ETag, error) {
	return n.s, n.etag, nil
}

func (n *ladderHeldNode) Save(_ context.Context, s orchestrator.State, _ orchestrator.ETag) error {
	n.s, n.etag = s, "etag-2"
	return nil
}

// ladderNoRuns answers no run at all, which is a cycle with nothing to fold.
type ladderNoRuns struct{}

func (ladderNoRuns) Runs(context.Context, []string) ([]orchestrator.RunReport, error) {
	return nil, nil
}

// ladderNoLaunch refuses to start anything, so a cycle that got past the plan it
// is not being tested for fails loudly rather than passing.
type ladderNoLaunch struct{}

func (ladderNoLaunch) Launch(context.Context, orchestrator.Spec, string) (string, error) {
	return "", errors.New("this cycle must not launch anything")
}

// itemAt is one work item of a state a test read back.
func itemAt(t *testing.T, s orchestrator.State, id string) orchestrator.WorkItem {
	t.Helper()
	w, ok := s.Item(id)
	if !ok {
		t.Fatalf("the node carries no work item %q", id)
	}
	return w
}

// leftAlone is a cycle over one item the ladder must not move or ask about.
func leftAlone(t *testing.T, w orchestrator.WorkItem, its []orchestrator.Intent, read orchestrator.LadderReading) {
	t.Helper()
	now := o6Now()
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	l.reads[w.ID] = read
	h.step()
	if len(l.launched) != 0 || len(l.lines) != 0 || len(h.state().Decisions) != 0 {
		t.Fatalf("the ladder launched %+v, logged %+v and asked %+v", l.launched, l.lines, h.state().Decisions)
	}
}

// TestLadderLeavesAQueuedItemAlone: only a failed item with a run is read. The
// reading is one a cycle that made it would ask a person about.
func TestLadderLeavesAQueuedItemAlone(t *testing.T) {
	w := workItemOf("wi-1")
	// A run alone must not bring it in: the phase has to be failed.
	w.RunID = "20261106-120000-c0de"
	leftAlone(t, w, nil, orchestrator.LadderReading{})
}

func TestLadderLeavesAReadyPullRequestAlone(t *testing.T) {
	w, its := spentOn(t, "wi-1", o6Now(), nil)
	read := reading(rigor.POC, 40*time.Hour, headA)
	read.Stalled = false
	leftAlone(t, w, its, read)
}

func TestLadderLeavesAClosedPullRequestAlone(t *testing.T) {
	for _, stalled := range []bool{false, true} {
		w, its := spentOn(t, "wi-1", o6Now(), rebased(o6Now(), headA, 1))
		read := reading(rigor.POC, 40*time.Hour, headA)
		read.PROpen, read.Stalled = false, stalled
		leftAlone(t, w, its, read)
	}
}

// TestLadderLeavesAHaltedRunAlone: a halted run's pull request reads as open and
// not stalled (D5454).
func TestLadderLeavesAHaltedRunAlone(t *testing.T) {
	w, its := spentOn(t, "wi-1", o6Now(), rebased(o6Now(), headA, 1))
	read := reading(rigor.POC, 4*time.Hour, headA)
	read.Stalled = false
	leftAlone(t, w, its, read)
}

func TestLadderRefusedLaunchAsksOnce(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now,
		"20261107-120000-c0de", "20261107-130000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

	l.launchErr = orchestrator.ErrFollowUpBusy
	if rep := h.step(); rep.Waited != 1 || rep.LadderErr == nil || len(h.state().Decisions) != 0 {
		t.Fatalf("a busy launch reports %+v and asks %+v", rep, h.state().Decisions)
	}

	l.launchErr = fmt.Errorf("%w: the branch is gone", orchestrator.ErrFollowUpRefused)
	h.step()
	d, ok := h.state().Decision("wi-1-escalation")
	if !ok || !strings.Contains(d.Question, "the branch is gone") {
		t.Fatalf("decision = %+v (found %v), want the refusal's reason", d, ok)
	}
	mints := h.mint.calls
	l.launchErr = nil
	h.step()
	if h.mint.calls != mints || len(l.launched) != 0 || len(h.sink.got) != 1 {
		t.Fatalf("launched %+v, told %+v over a question that stands", l.launched, h.sink.got)
	}
}

func TestLadderLinesCarryTheRun(t *testing.T) {
	for name, led := range map[string]*orchestrator.Escalation{"rung 0": nil, "rung 2": rebased(o6Now(), headA, 1)} {
		t.Run(name, func(t *testing.T) {
			now := o6Now()
			w, its := spentOn(t, "wi-1", now, led)
			h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
			l.reads["wi-1"] = reading(rigor.POC, 4*time.Hour, headA)
			h.step()
			if len(l.lines) != 1 || l.lines[0].RunID != "20261107-120000-c0de" {
				t.Fatalf("the lines are %+v, want the launched run on one", l.lines)
			}
		})
	}
}

// failingFacts fails the reading of one item and reads the rest.
type failingFacts struct {
	*ladderStub
	item string
}

func (f failingFacts) LadderFacts(ctx context.Context, w orchestrator.WorkItem) (orchestrator.LadderReading, error) {
	if w.ID == f.item {
		return orchestrator.LadderReading{}, errors.New("the host did not answer")
	}
	return f.ladderStub.LadderFacts(ctx, w)
}

func TestLadderReadErrorIsTheItemsOnly(t *testing.T) {
	now := o6Now()
	one, its := spentOn(t, "wi-1", now, nil)
	two, it2 := spentOn(t, "wi-2", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{one, two}, append(its, it2...)), now,
		"20261107-120000-c0de")
	h.tick.Ladder.Read = failingFacts{l, "wi-1"}
	l.reads["wi-2"] = reading(rigor.Pro, time.Hour, headA)

	rep := h.step()

	if rep.LadderErr == nil || !strings.Contains(rep.LadderErr.Error(), "wi-1") {
		t.Fatalf("LadderErr = %v, want the failed item named", rep.LadderErr)
	}
	if len(l.launched) != 1 || l.launched[0].Item.ID != "wi-2" {
		t.Fatalf("the ladder launched %+v, and the next item is still walked", l.launched)
	}
}

const (
	engineStrong    = "grade-strong"
	engineStrongest = "grade-strongest"
)

// TestLadderLaunchCarriesTheEngine: rung 2 launches on the engine the pick
// found (docs/grade-engines, D4572, D4574): the next strength above the item's
// own, and the launch line names it.
func TestLadderLaunchCarriesTheEngine(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	l.engine = engineStrong
	l.reads["wi-1"] = reading(rigor.POC, 4*time.Hour, headA)

	h.step()

	if len(l.launched) != 1 || l.launched[0].Engine != engineStrongest {
		t.Fatalf("the ladder launched %+v, want rung 2 on the next engine up", l.launched)
	}
	if len(l.lines) != 1 || !strings.Contains(l.lines[0].Text, "at engine "+engineStrongest) {
		t.Errorf("the launch line is %+v, want it to name the engine", l.lines)
	}
}

// TestLadderPickRefusalNamesTheFix: with nothing stronger than the item's own
// engine, rung 2 starts nothing and asks a person, naming the strength write.
func TestLadderPickRefusalNamesTheFix(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	l.engine = engineStrongest
	l.reads["wi-1"] = reading(rigor.POC, 4*time.Hour, headA)

	h.step()

	if len(l.launched) != 0 {
		t.Fatalf("the ladder launched %+v with nothing stronger to run", l.launched)
	}
	d, ok := h.state().Decision("wi-1-escalation")
	if !ok || !strings.Contains(d.Question, "--strength") {
		t.Fatalf("decision = %+v (found %v), want a question naming --strength", d, ok)
	}
}

// TestLadderPickWithNoEnginesSeamAsks: a daemon wired with no engines seam
// cannot pick a stronger engine, so rung 2 starts nothing and asks a person.
func TestLadderPickWithNoEnginesSeamAsks(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
	h.tick.Ladder.Engines = nil
	l.reads["wi-1"] = reading(rigor.POC, 4*time.Hour, headA)

	h.step()

	if len(l.launched) != 0 {
		t.Fatalf("the ladder launched %+v with no engines to pick from", l.launched)
	}
	if d, ok := h.state().Decision("wi-1-escalation"); !ok || !strings.Contains(d.Question, "--strength") {
		t.Fatalf("decision = %+v (found %v), want a question naming --strength", d, ok)
	}
}

// refusedItem is one stalled item whose rung 0 launch a test can make fail.
func refusedItem(t *testing.T) (*harness, *ladderStub, time.Time) {
	t.Helper()
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now,
		"20261107-120000-c0de", "20261107-130000-c0de", "20261107-140000-c0de", "20261107-150000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
	return h, l, now
}

func TestLadderRefusalOverAResolvedQuestionIsPrinted(t *testing.T) {
	h, l, now := refusedItem(t)
	l.launchErr = fmt.Errorf("%w: the branch is gone", orchestrator.ErrFollowUpRefused)
	h.step()

	s, etag, err := h.node.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s.Decisions[0].ResolvedAt, s.Decisions[0].Answer, s.Decisions[0].By = &now, "fixed", orchestrator.Person
	if err := h.node.Save(context.Background(), s, etag); err != nil {
		t.Fatal(err)
	}

	rep := h.step()
	if rep.LadderErr == nil || !strings.Contains(rep.LadderErr.Error(), "the branch is gone") {
		t.Fatalf("LadderErr = %v, want the refusal a resolved question cannot carry", rep.LadderErr)
	}
}

func TestLadderBusyLaunchIsPrintedAndAsksAfterADay(t *testing.T) {
	h, l, now := refusedItem(t)
	l.launchErr = fmt.Errorf("%w: the image is too old", orchestrator.ErrFollowUpBusy)
	at := func(d time.Duration) orchestrator.Report {
		h.tick.Now = clockAt(now.Add(d))
		return h.step()
	}
	for _, d := range []time.Duration{0, 23 * time.Hour} {
		rep := at(d)
		if rep.Waited != 1 || rep.LadderErr == nil || !strings.Contains(rep.LadderErr.Error(), "the image is too old") {
			t.Fatalf("after %s: %+v, want a wait with its cause", d, rep)
		}
	}
	if n := len(h.state().Decisions); n != 0 {
		t.Fatalf("asked %d times inside the bound", n)
	}
	at(25 * time.Hour)
	d, ok := h.state().Decision("wi-1-escalation")
	if !ok || !strings.Contains(d.Question, "the image is too old") {
		t.Fatalf("decision = %+v (found %v), want one asked with the cause", d, ok)
	}
}

// TestLadderSeamsFeedTheBreakers: a host that fails holds the next call, and a
// held call is a wait rather than the item's error.
func TestLadderSeamsFeedTheBreakers(t *testing.T) {
	h, l, now := refusedItem(t)
	b := &orchestrator.Breakers{Now: func() time.Time { return now }}
	l.launchErr = &httpjson.StatusError{Status: http.StatusBadGateway}
	h.tick.Ladder = b.Ladder(h.tick.Ladder)
	h.step()
	if _, ok := b.Snapshot()[string(orchestrator.DepGitHub)]; !ok {
		t.Fatalf("breakers = %+v, want the forge's open", b.Snapshot())
	}
	if rep := h.step(); rep.LadderErr != nil || rep.Waited != 1 {
		t.Fatalf("a held call reports %+v", rep)
	}
}

// TestLadderStartsNothingItCannotRecord: a rung the node has no room for would
// never count toward its bound, so every cycle would launch it again.
func TestLadderStartsNothingItCannotRecord(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	s := stack(t, now, []orchestrator.WorkItem{w}, its)
	const room = 40
	for i := 0; ; i++ {
		filler := workItemOf(fmt.Sprintf("wi-q-%03d", i))
		filler.Brief = strings.Repeat("work in flight ", 30)
		s.WorkItems = append(s.WorkItems, filler)
		if stateBytes(t, s) > orchestrator.MaxStateBytes-room {
			s.WorkItems = s.WorkItems[:len(s.WorkItems)-1]
			break
		}
	}
	s = s.Clone()
	s.WorkItems[1].Brief += strings.Repeat("x", orchestrator.MaxStateBytes-room-stateBytes(t, s))
	h, l := ladderTick(t, s, now,
		"20261107-120000-c0de", "20261107-130000-c0de", "20261107-140000-c0de", "20261107-150000-c0de")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)

	for range 4 {
		if rep := h.step(); len(rep.Overflow) == 0 {
			t.Fatalf("the node that could not take the rung is not named: %+v", rep)
		}
	}

	if len(l.launched) != 0 {
		t.Fatalf("launched %d runs the ledger cannot count", len(l.launched))
	}
}

func TestLadderWaitsForAFreeSlot(t *testing.T) {
	now := o6Now()
	one, its := spentOn(t, "wi-1", now, nil)
	two, it2 := spentOn(t, "wi-2", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{one, two}, append(its, it2...)), now,
		"20261107-120000-c0de", "20261107-130000-c0de")
	h.tick.Caps.MaxRunning = 1
	l.reads["wi-1"], l.reads["wi-2"] = reading(rigor.Pro, time.Hour, headA), reading(rigor.Pro, time.Hour, headA)

	// The later item's run holds the slot before the earlier one is walked.
	going := l.reads["wi-2"]
	going.Running = "20261107-110000-c0de"
	l.reads["wi-2"] = going
	if rep := h.step(); len(l.launched) != 0 || rep.Waited != 2 || len(l.lines) != 0 {
		t.Fatalf("launched %+v, logged %+v, waited %d over a full cap", l.launched, l.lines, rep.Waited)
	}

	// The freed slot is offered to the plan before the ladder takes it.
	l.reads["wi-2"] = reading(rigor.Pro, time.Hour, headA)
	if h.step(); len(l.launched) != 0 {
		t.Fatalf("launched %+v in the cycle that saw the run end", l.launched)
	}
	h.step()
	if len(l.launched) != 1 {
		t.Fatalf("launched %+v, want one for the one free slot", l.launched)
	}
}

// staleOnce refuses the first run id it is given as holding another task.
type staleOnce struct {
	*ladderStub
	stale string
}

func (s *staleOnce) LaunchLadder(ctx context.Context, req orchestrator.LadderRequest) error {
	if s.stale == "" || s.stale == req.RunID {
		s.stale = req.RunID
		return fmt.Errorf("%w: %w", orchestrator.ErrFollowUpRefused, orchestrator.ErrStaleRunID)
	}
	return s.ladderStub.LaunchLadder(ctx, req)
}

func TestLadderReplacesAStaleRunID(t *testing.T) {
	h, l, _ := refusedItem(t)
	h.tick.Ladder.Launch = &staleOnce{ladderStub: l}
	h.step()
	if len(l.launched) != 1 || l.launched[0].RunID != "20261107-130000-c0de" || l.lines[0].RunID != l.launched[0].RunID || len(h.state().Decisions) != 0 {
		t.Fatalf("launched %+v, logged %+v, asked %+v", l.launched, l.lines, h.state().Decisions)
	}
}

func TestLadderRunHoldsAPlannedLaunch(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w, o6Item("wi-2", orchestrator.PhaseQueued, now)}, its), now, "20261107-120000-c0de")
	h.tick.Caps.MaxRunning = 0
	read := reading(rigor.Pro, time.Hour, headA)
	read.Running = "20261107-110000-c0de"
	l.reads["wi-1"] = read
	h.step() // the ladder's run is counted

	h.tick.Caps.MaxRunning = 1
	held := func(when string) {
		t.Helper()
		if h.step(); len(h.launcher.started) != 0 {
			t.Fatalf("%s: the plan started %v beside the ladder's run", when, h.launcher.started)
		}
	}
	held("going")
	read.RunningSince = now.Add(-25 * time.Hour)
	l.reads["wi-1"] = read
	held("asked about")
	held("the question open")
	l.readErr = errors.New("the host did not answer")
	held("unread")
	h.tick.Now = clockAt(now.Add(25 * time.Hour))
	h.step()
	if h.step(); len(h.launcher.started) != 1 {
		t.Fatalf("started %v, want the slot back after a day unread", h.launcher.started)
	}
}

func TestLadderAsksAboutARunThatHoldsThePullRequest(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now)
	read := reading(rigor.Pro, time.Hour, headA)
	read.Running, read.RunningSince = "20261107-110000-c0de", now.Add(-23*time.Hour)
	l.reads["wi-1"] = read
	if rep := h.step(); rep.Waited != 1 || len(h.state().Decisions) != 0 {
		t.Fatalf("waited %d, asked %+v inside the bound", rep.Waited, h.state().Decisions)
	}
	read.RunningSince = now.Add(-25 * time.Hour)
	l.reads["wi-1"] = read
	h.step()
	h.step()
	if d, ok := h.state().Decision("wi-1-escalation"); !ok || !strings.Contains(d.Question, read.Running) || len(h.sink.got) != 1 {
		t.Fatalf("decision %+v, told %+v, want one question naming the run", d, h.sink.got)
	}
}

func TestLadderSwitchedOffStartsNothing(t *testing.T) {
	for name, on := range map[string]func() (bool, error){
		"off":        func() (bool, error) { return false, nil },
		"unreadable": func() (bool, error) { return false, errors.New("the config cannot be read") },
	} {
		t.Run(name, func(t *testing.T) {
			h, l, _ := refusedItem(t)
			h.tick.Ladder.Enabled = on
			rep := h.step()
			if len(l.launched) != 0 || len(l.lines) != 0 || (rep.LadderErr != nil) != (name == "unreadable") {
				t.Fatalf("launched %+v, logged %+v, LadderErr %v", l.launched, l.lines, rep.LadderErr)
			}
		})
	}
}

// Rung 3's hook is told when no run may start.
func TestLadderTellsTheHookThereIsNoRoom(t *testing.T) {
	now := o6Now()
	e := ledger(escalation.R3, 2, step("", escalation.R3, escalation.ReasonAge, now.Add(-time.Hour), headA))
	w, its := spentOn(t, "wi-1", now, &e)
	h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now)
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
	var got []bool
	h.tick.Ladder.Beyond = func(_ context.Context, _ orchestrator.WorkItem, _ escalation.Step, _ escalation.Reason, read orchestrator.LadderReading) (orchestrator.LadderAct, error) {
		got = append(got, read.NoRoom)
		return orchestrator.LadderIdle, nil
	}
	h.step()
	h.tick.Caps.MaxRunning = 0
	h.step()
	if !slices.Equal(got, []bool{false, true}) {
		t.Fatalf("NoRoom = %v, want false then true", got)
	}
}

// A node too full for the hook's write is named, not an error every cycle. On a
// node with room the write itself is too big, and its error is what says so.
func TestLadderHookWriteThatDoesNotFit(t *testing.T) {
	now := o6Now()
	for name, full := range map[string]bool{"full node": true, "node with room": false} {
		t.Run(name, func(t *testing.T) {
			e := ledger(escalation.R3, 2, step("", escalation.R3, escalation.ReasonAge, now.Add(-time.Hour), headA))
			w, its := spentOn(t, "wi-1", now, &e)
			s := stack(t, now, []orchestrator.WorkItem{w}, its)
			for i := 0; full && stateBytes(t, s) <= orchestrator.CompactTarget; i++ {
				filler := workItemOf(fmt.Sprintf("wi-q-%03d", i))
				filler.Brief = strings.Repeat("queued work ", 80)
				s.WorkItems = append(s.WorkItems, filler)
			}
			h, l := ladderTick(t, s, now)
			l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
			h.tick.Ladder.Beyond = func(context.Context, orchestrator.WorkItem, escalation.Step, escalation.Reason, orchestrator.LadderReading) (orchestrator.LadderAct, error) {
				return orchestrator.LadderIdle, fmt.Errorf("the hook: %w", orchestrator.ErrTooLarge)
			}
			rep := h.step()
			if (len(rep.Overflow) == 1) != full || errors.Is(rep.LadderErr, orchestrator.ErrTooLarge) == full {
				t.Fatalf("overflow %+v, LadderErr %v", rep.Overflow, rep.LadderErr)
			}
		})
	}
}
