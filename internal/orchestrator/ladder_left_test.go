package orchestrator_test

//fugaro:labels orchestrator

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

const oldLadderRun = "20261107-095000-abcd"

// oldRun is the ledger release 0.54.0 wrote as it started a rebase.
func oldRun(run string, at time.Time) *orchestrator.Escalation {
	e := ledger(escalation.R0, 1, step("", escalation.R0, escalation.ReasonRebase, at, headA))
	e.Repo, e.RunID = "owner/repo", run
	return &e
}

func TestTickHasNoLadder(t *testing.T) {
	for _, v := range []any{orchestrator.Tick{}, orchestrator.Report{}, orchestrator.WorkItemOp{}} {
		typ := reflect.TypeOf(v)
		for _, gone := range []string{"Ladder", "LadderErr", "Stalled", "StalledErr", "Triage", "Triaged", "Escalated", "Escalation"} {
			if _, ok := typ.FieldByName(gone); ok {
				t.Errorf("%s still has %s", typ.Name(), gone)
			}
		}
	}
}

// oldLadderState is a node as release 0.54.0 left it: a failed item at the merge
// rung with its question, one the ladder handed to a person, and one to start.
func oldLadderState(t *testing.T) orchestrator.State {
	t.Helper()
	now := o6Now()
	at := now.Add(-2 * time.Hour)
	failed := spentItem(t, "wi-1", now, at)
	failed.Phase, failed.Escalation = orchestrator.PhaseFailed, oldRun(oldLadderRun, at)
	failed.Escalation.Rung, failed.Escalation.OuterAttempts = escalation.R3, 3
	failed.Escalation.Transitions = append(failed.Escalation.Transitions, step(escalation.R0, escalation.R3, escalation.ReasonAge, at, headB))
	asked := workItemOf("wi-2")
	asked.Phase, asked.Escalation = orchestrator.PhaseBlocked, oldRun("", at)
	s := tickState(t, now, []orchestrator.WorkItem{failed, asked, o6Item("wi-3", orchestrator.PhaseQueued, at)}, twoAttempts("wi-1", at, at, failed))
	s.SchemaVersion = orchestrator.HeldSchemaVersion
	s.Decisions = []orchestrator.Decision{
		{ID: "wi-2-escalation", Question: "The merge is refused.", WaitingOn: orchestrator.OnPerson, At: at},
		{ID: oldLadderRun + "-triage", Question: "The run is over its time.", WaitingOn: orchestrator.OnPerson, At: at},
		{ID: "wi-1-stalled", Question: "It stopped.", WaitingOn: orchestrator.OnPerson, At: at, ResolvedAt: &now, Answer: "Leave it.", By: orchestrator.Person},
	}
	return s
}

// A node is written back whole, so a daemon of the release before reads it all.
func TestOldEscalationStillReadsAndIsWrittenBack(t *testing.T) {
	s := oldLadderState(t)
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	back, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := orchestrator.EncodeState(back); err != nil || !bytes.Equal(again, raw) {
		t.Errorf("written back as (%v)\n%s\nwant\n%s", err, again, raw)
	}
	h := newHarness(t, s, o6Now(), "20261107-120000-ffff")
	h.step()
	for i, w := range s.WorkItems[:2] {
		if got := h.state().WorkItems[i]; !reflect.DeepEqual(got.Escalation, w.Escalation) {
			t.Errorf("a cycle changed the ledger of %s: %+v", w.ID, got.Escalation)
		}
	}
	if got := h.state().Decisions; len(got) != len(s.Decisions) {
		t.Errorf("a cycle left the decisions %+v", got)
	}
}

func TestOldEscalationStillReadsAndBlocksNothing(t *testing.T) {
	h := newHarness(t, oldLadderState(t), o6Now(), "20261107-120000-ffff")
	h.step()
	if len(h.launcher.started) != 1 || itemAt(t, h.state(), "wi-3").Phase != orchestrator.PhaseRunning {
		t.Errorf("started %+v", h.launcher.started)
	}
}

// 0.54.0 gave its intents no kind; a rebase and a review have one from here on.
func TestOldEscalationStillReadsItsIntents(t *testing.T) {
	now := o6Now()
	for _, kind := range []orchestrator.IntentKind{"", orchestrator.IntentRebase, orchestrator.IntentReview} {
		w, it := o6FailedItem("wi-1", now.Add(-2*time.Hour), now.Add(-time.Hour))
		w.Escalation, it.Kind = oldRun(oldLadderRun, now.Add(-time.Hour)), kind
		if kind != "" {
			it.PR, it.Base = 7, "main"
		}
		raw, err := orchestrator.EncodeState(landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}))
		if err != nil {
			t.Fatalf("%q: %v", kind, err)
		}
		if back, err := orchestrator.DecodeState(raw); err != nil || back.Intents[0].Kind != kind {
			t.Errorf("%q: %+v, %v", kind, back.Intents, err)
		}
	}
}

func TestOldEscalationStillReadsUntilItAgesOut(t *testing.T) {
	now := o6Now()
	s := agedItemsState(t, now, 30)
	for i := range s.WorkItems {
		s.WorkItems[i].Escalation = oldRun(oldLadderRun, now.Add(-2*orchestrator.TerminalRetention))
	}
	got, rep := orchestrator.Compact(s, now)
	if len(rep.Aged) == 0 || len(got.WorkItems) >= len(s.WorkItems) {
		t.Errorf("aged %v out of %d", rep.Aged, len(s.WorkItems))
	}
}

func TestOldEscalationStillReadsItsLogLines(t *testing.T) {
	want := []string{"wi-1:ladder-r2", "wi-1:ladder-r0-1", "wi-1:ladder-r0-2"}
	if got := orchestrator.LadderRunLines("wi-1"); !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
}

// A run of the old ladder that goes on takes its slot and holds its item, until it
// ends or is past its own limit.
func TestOldEscalationStillReadsARunThatIsGoing(t *testing.T) {
	for name, tc := range map[string]struct {
		report orchestrator.RunReport
		starts int
	}{
		"going":      {orchestrator.RunReport{Started: true, Deadline: o6Now().Add(time.Hour)}, 0},
		"ended":      {orchestrator.RunReport{Started: true, Finished: true, Deadline: o6Now().Add(time.Hour)}, 1},
		"over limit": {orchestrator.RunReport{Started: true, Deadline: o6Now().Add(-time.Minute)}, 1},
		"no record":  {orchestrator.RunReport{}, 1},
	} {
		h := newHarness(t, oldLadderState(t), o6Now(), "20261107-120000-ffff")
		tc.report.RunID = oldLadderRun
		h.reader.reports = []orchestrator.RunReport{tc.report}
		h.tick.Caps.MaxRunning = 1
		h.step()
		if len(h.launcher.started) != tc.starts {
			t.Errorf("%s: started %d, want %d", name, len(h.launcher.started), tc.starts)
		}
	}
}

// A run the workspace's service refused long ago asks nothing and pauses nothing,
// in any cycle.
func TestOldEscalationStillReadsARefusedRun(t *testing.T) {
	workspaceClaims(t)
	h := newHarness(t, oldLadderState(t), o6Now(), "20261107-120000-ffff")
	h.reader.reports = []orchestrator.RunReport{workspaceRefusedRun(oldLadderRun, "stop")}
	asked := len(h.state().Decisions)
	for range 3 {
		h.step()
	}
	if got := h.state().Decisions; len(got) != asked {
		t.Errorf("it raised a question: %+v", got)
	}
	if len(h.launcher.started) != 1 {
		t.Errorf("started %d, want the queued item's one", len(h.launcher.started))
	}
	if len(h.sink.got) != 0 {
		t.Errorf("it told a person %+v", h.sink.got)
	}
}

// unreadable is a store that cannot read one run.
type unreadable struct {
	*tickReader
	run string
}

func (r unreadable) Runs(ctx context.Context, ids []string) ([]orchestrator.RunReport, error) {
	if slices.Contains(ids, r.run) {
		return nil, errors.New("decoding result.json: corrupt")
	}
	return r.tickReader.Runs(ctx, ids)
}

// Its item alone waits for a run that cannot be read, a day at most.
func TestOldEscalationStillReadsAnUnreadableRun(t *testing.T) {
	for name, tc := range map[string]struct {
		age    time.Duration
		starts int
	}{"today": {2 * time.Hour, 1}, "days ago": {50 * time.Hour, 2}} {
		s := oldLadderState(t)
		s.WorkItems = append(s.WorkItems, o6Item("wi-4", orchestrator.PhaseQueued, o6Now().Add(-time.Hour)))
		e := s.WorkItems[0].Escalation
		e.EnteredAt = o6Now().Add(-tc.age)
		for i := range e.Transitions {
			e.Transitions[i].At = e.EnteredAt
		}
		h := newHarness(t, s, o6Now(), "20261107-120000-ffff", "20261107-120000-eeee")
		h.tick.Runs = unreadable{h.reader, oldLadderRun}
		h.tick.Caps.MaxRunning = 2
		h.step()
		if len(h.launcher.started) != tc.starts {
			t.Errorf("%s: started %d, want %d", name, len(h.launcher.started), tc.starts)
		}
	}
}

func TestFenced(t *testing.T) {
	for in, want := range map[string]string{
		"plain":         "```\nplain\n```",
		"a\n```\nb":     "````\na\n```\nb\n````",
		"a\x1b[31m\x07": "```\na?\n```",
	} {
		if got := orchestrator.Fenced(in, 100); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := orchestrator.Fenced(strings.Repeat("x", 50), 10); strings.Count(got, "x") > 10 {
		t.Errorf("not clipped: %q", got)
	}
}

// Its last counted run is waited for before the item goes to a person.
func TestOldEscalationStillReadsItsLastRun(t *testing.T) {
	now := kindNow.Add(time.Minute)
	s := mustDeclare(t, limitedState(t, 10, 1), "wi-1", orchestrator.IntentRun)
	s.WorkItems[0].RunsLeft, s.WorkItems[0].Escalation = new(int), oldRun(oldLadderRun, now)
	h := newHarness(t, s, now)
	for ended, want := range []orchestrator.Phase{orchestrator.PhaseFailed, orchestrator.PhaseBlocked} {
		h.reader.reports = []orchestrator.RunReport{{RunID: oldLadderRun, Started: true, Finished: ended == 1, Outcome: orchestrator.OutcomeFailed, Deadline: now.Add(time.Hour)}}
		h.step()
		if w := h.state().WorkItems[0]; w.Phase != want {
			t.Errorf("ended %d: the item is %s (%s)", ended, w.Phase, w.Note)
		}
	}
}

// The landing gate asks the same of an upstream as the ladder's merge did (R8).
func TestUpstreamStillHolds(t *testing.T) {
	for _, tc := range []struct {
		name           string
		phase          orchestrator.Phase // "" is an upstream the state does not carry
		bump           *orchestrator.BumpState
		open, unbumped int
	}{
		{name: "open", phase: orchestrator.PhaseReview, bump: &orchestrator.BumpState{Bumped: true}, open: 1},
		{name: "missing", open: 1},
		{name: "done, never bumped", phase: orchestrator.PhaseDone, unbumped: 1},
		{name: "done, the bump left a draft", phase: orchestrator.PhaseDone, bump: &orchestrator.BumpState{Done: true}, unbumped: 1},
		{name: "done and bumped", phase: orchestrator.PhaseDone, bump: &orchestrator.BumpState{Done: true, Bumped: true}},
	} {
		w, up := workItemOf("wi-down"), workItemOf("wi-up")
		w.PublicationsFrom, w.Bump, up.Phase = []string{"wi-up:lib"}, tc.bump, tc.phase
		s := orchestrator.State{WorkItems: []orchestrator.WorkItem{w}}
		if tc.phase != "" {
			s.WorkItems = append(s.WorkItems, up)
		}
		open, unbumped := orchestrator.UpstreamHolds(s, w)
		if len(open) != tc.open || len(unbumped) != tc.unbumped {
			t.Errorf("%s: open %v, unbumped %v", tc.name, open, unbumped)
		}
	}
}

// A spent approval with runs left may still start one; nothing else of a failed
// item may.
func TestSpentMayRun(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*orchestrator.State, *orchestrator.WorkItem)
		want   bool
	}{
		"runs left":     {func(*orchestrator.State, *orchestrator.WorkItem) {}, true},
		"none left":     {func(_ *orchestrator.State, w *orchestrator.WorkItem) { w.RunsLeft = new(int) }, false},
		"not counted":   {func(_ *orchestrator.State, w *orchestrator.WorkItem) { w.RunsLeft = nil }, false},
		"edited since":  {func(_ *orchestrator.State, w *orchestrator.WorkItem) { w.Brief += " And more." }, false},
		"a failed bump": {func(_ *orchestrator.State, w *orchestrator.WorkItem) { w.Bump = &orchestrator.BumpState{Tries: 8} }, false},
		"held": {func(s *orchestrator.State, w *orchestrator.WorkItem) {
			s.Facts = map[string]orchestrator.Fact{orchestrator.HoldFactKey(w.ID): {}}
		}, false},
	} {
		now := o6Now()
		at, runs := now.Add(-2*time.Hour), 2
		w := spentItem(t, "wi-1", now, at)
		w.Phase, w.RunsLeft = orchestrator.PhaseFailed, &runs
		s := orchestrator.State{Intents: twoAttempts("wi-1", at, at, w)}
		tc.change(&s, &w)
		s.WorkItems = []orchestrator.WorkItem{w}
		if got := orchestrator.SpentMayRun(s, w); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
