package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

var moveNow = kindNow.Add(time.Hour)

// stoppedItem is wi-1 with an approval of limit runs, two of them failed, which
// spends the approval.
func stoppedItem(t *testing.T, limit int) orchestrator.State {
	t.Helper()
	s := limitedState(t, 10, 5)
	s = mustDeclare(t, mustDeclare(t, s, "wi-1", orchestrator.IntentRun), "wi-1", orchestrator.IntentRun)
	left := limit - 2
	s.WorkItems[0].RunsLeft = &left
	return s
}

func moveTick(t *testing.T, s orchestrator.State) (*harness, *preparing) {
	t.Helper()
	h := newHarness(t, s, moveNow, "20261108-120000-aaaa", "20261108-120000-bbbb")
	p := &preparing{}
	h.tick.Launcher, h.tick.FollowUp = p, p
	return h, p
}

func picked(name runstore.MoveName, engine runstore.EngineStep) orchestrator.Move {
	return orchestrator.Move{Name: name, Engine: engine, At: moveNow, HeadSHA: headA}
}

// judged is a draft the judge may send back: the engines are ranked, and nothing
// was reworked yet.
func judged() orchestrator.MoveFacts {
	return orchestrator.MoveFacts{PR: 12, PROpen: true, HeadSHA: headA, Situation: orchestrator.Situation{
		HasPR: ptr(true), CapReached: ptr(false), InfraRetries: ptr(0), ReworkedSame: ptr(false), RestartedSame: ptr(false),
		Engine: "fast", Strengths: map[string]int{"fast": 10, "strong": 20, "strongest": 30},
	}}
}

func with(f orchestrator.MoveFacts, change func(*orchestrator.MoveFacts)) orchestrator.MoveFacts {
	change(&f)
	return f
}

func launch(t *testing.T, h *harness, m orchestrator.Move, f orchestrator.MoveFacts) (bool, string, orchestrator.Report) {
	t.Helper()
	started, why, rep, err := orchestrator.LaunchMove(context.Background(), h.tick, moveNow, "wi-1", m,
		func(context.Context, orchestrator.WorkItem) (orchestrator.MoveFacts, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	return started, why, rep
}

func TestMoveLaunchIsOneRunOfItsKind(t *testing.T) {
	infra := with(judged(), func(f *orchestrator.MoveFacts) { f.Class = failure.InfraError })
	findings := orchestrator.MoveFindings{BlockingIssues: []string{"it loses a write"}, LastFailure: "tests failed"}
	for name, tc := range map[string]struct {
		move   orchestrator.Move
		facts  orchestrator.MoveFacts
		last   orchestrator.IntentKind
		kind   orchestrator.IntentKind
		pr     int
		engine string
		recipe string
		phase  orchestrator.Phase
		again  bool
	}{
		"rework on the same engine": {move: picked(runstore.MoveRework, runstore.EngineSame), facts: judged(),
			kind: orchestrator.IntentFollowUp, pr: 12, engine: "fast", phase: orchestrator.PhaseRunning},
		"rework on the next engine": {move: picked(runstore.MoveRework, runstore.EngineHigher), facts: judged(),
			kind: orchestrator.IntentFollowUp, pr: 12, engine: "strong", phase: orchestrator.PhaseRunning},
		"restart": {move: picked(runstore.MoveRestart, runstore.EngineHigher), facts: judged(),
			kind: orchestrator.IntentRun, engine: "strong", phase: orchestrator.PhaseRunning},
		"rebase": {move: picked(runstore.MoveRebase, ""), facts: with(judged(), func(f *orchestrator.MoveFacts) { f.Conflict = true }),
			kind: orchestrator.IntentRebase, pr: 12, recipe: orchestrator.RecipeRebase, phase: orchestrator.PhaseReview},
		// R4: what was no failure of the work never raises the engine.
		"retry on its pull request": {move: picked(runstore.MoveRetry, runstore.EngineSame), facts: infra,
			kind: orchestrator.IntentFollowUp, pr: 12, engine: "fast", phase: orchestrator.PhaseRunning, again: true},
		"retry of a rebase": {move: picked(runstore.MoveRetry, runstore.EngineSame), facts: infra, last: orchestrator.IntentRebase,
			kind: orchestrator.IntentRebase, pr: 12, recipe: orchestrator.RecipeRebase, phase: orchestrator.PhaseReview},
		"retry with no pull request": {
			move:  orchestrator.Move{Name: runstore.MoveRetry, Engine: runstore.EngineSame, At: moveNow},
			facts: with(infra, func(f *orchestrator.MoveFacts) { f.PR, f.PROpen, f.HeadSHA, f.HasPR = 0, false, "", ptr(false) }),
			kind:  orchestrator.IntentRun, engine: "fast", phase: orchestrator.PhaseRunning, again: true},
	} {
		t.Run(name, func(t *testing.T) {
			s := stoppedItem(t, 5)
			if tc.last != "" {
				s = mustDeclare(t, inReview(s, "wi-1"), "wi-1", tc.last)
			}
			before := *s.WorkItems[0].RunsLeft
			h, p := moveTick(t, s)
			tc.move.Findings = findings
			started, why, rep := launch(t, h, tc.move, tc.facts)
			if !started || why != "" || rep.Carried != 1 {
				t.Fatalf("started %v (%s), %+v", started, why, rep)
			}
			after := h.state()
			w, it := after.WorkItems[0], after.Intents[len(after.Intents)-1]
			if it.Kind != tc.kind || it.PR != tc.pr || it.Engine != tc.engine || it.TaskDigest != v10Digest || it.Base == "" || it.Outcome != "" {
				t.Errorf("the intent is %+v", it)
			}
			if w.Phase != tc.phase || *w.RunsLeft != before-1 || w.LastMove == nil || w.LastMove.Move != string(tc.move.Name) || w.LastMove.HeadSHA != tc.move.HeadSHA {
				t.Errorf("the item is %+v, %d runs left, last move %+v", w.Phase, *w.RunsLeft, w.LastMove)
			}
			if len(p.steps) != 2 || p.steps[0] != "prepare "+it.RunID || p.steps[1] != "start "+it.RunID {
				t.Fatalf("steps = %v", p.steps)
			}
			got := p.specs[0]
			if got.RigorTier != w.RigorTier || got.PlanTask != w.PlanTask || got.Title != w.Title || got.Brief != w.Brief || tc.recipe != "" && got.Recipe != tc.recipe || tc.recipe == "" && got.Recipe != w.Recipe {
				t.Errorf("the run is not the item's own: %+v", got)
			}
			switch f := got.Findings; {
			case tc.again:
				if last := after.Intents[len(after.Intents)-2]; f.Run != last.RunID || f.Digest != last.TaskDigest || len(f.BlockingIssues) != 0 {
					t.Errorf("the same run again takes its text from %+v", f)
				}
			case tc.kind == orchestrator.IntentRebase:
				if len(f.BlockingIssues) != 0 || f.Run != "" {
					t.Errorf("a rebase is told %+v", f)
				}
			case len(f.BlockingIssues) != 1 || f.LastFailure != "tests failed":
				t.Errorf("the findings are %+v", f)
			}
		})
	}
}

func TestMoveLaunchRefusesAMovedItem(t *testing.T) {
	state := func(change func(*orchestrator.State, *orchestrator.WorkItem)) func(t *testing.T) orchestrator.State {
		return func(t *testing.T) orchestrator.State {
			s := stoppedItem(t, 5)
			change(&s, &s.WorkItems[0])
			return s
		}
	}
	same := state(func(*orchestrator.State, *orchestrator.WorkItem) {})
	beside := func(kind orchestrator.IntentKind) func(t *testing.T) orchestrator.State {
		return func(t *testing.T) orchestrator.State {
			s, err := declare(t, inReview(stoppedItem(t, 5), "wi-1"), "wi-1", kind, "")
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
	rework := picked(runstore.MoveRework, runstore.EngineSame)
	for name, tc := range map[string]struct {
		state func(*testing.T) orchestrator.State
		move  orchestrator.Move
		facts orchestrator.MoveFacts
		tick  func(*orchestrator.Tick)
		why   string
	}{
		"held": {state: func(t *testing.T) orchestrator.State {
			return mustApply(t, stoppedItem(t, 5), orchestrator.Session, "s", kindNow, orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Hold: ptr(true)}})
		}, move: rework, facts: judged(), why: "hold"},
		"launches are off": {state: same, move: rework, facts: judged(), tick: func(k *orchestrator.Tick) { k.Caps.KillSwitch = true }, why: "switched off"},
		"no room":          {state: same, move: rework, facts: judged(), tick: func(k *orchestrator.Tick) { k.Caps.MaxRunning = 0 }, why: "as many as it may"},
		"a teammate's":     {state: same, move: rework, facts: judged(), tick: func(k *orchestrator.Tick) { k.Caps.Approvers = []string{"another"} }, why: "teammate"},
		"landing":          {state: beside(orchestrator.IntentLand), move: rework, facts: judged(), why: "landing"},
		"a run is going":   {state: beside(orchestrator.IntentReview), move: rework, facts: judged(), why: "is going"},
		"queued":           {state: state(func(_ *orchestrator.State, w *orchestrator.WorkItem) { w.Phase = orchestrator.PhaseQueued }), move: rework, facts: judged(), why: "queued"},
		"never approved":   {state: state(func(_ *orchestrator.State, w *orchestrator.WorkItem) { w.SpentApprovalAt, w.SpentApprovalBy = nil, "" }), move: rework, facts: judged(), why: "no approval"},
		"edited":           {state: state(func(_ *orchestrator.State, w *orchestrator.WorkItem) { w.Brief = "Do something else." }), move: rework, facts: judged(), why: "edited"},
		"approved again": {state: func(t *testing.T) orchestrator.State {
			s := stoppedItem(t, 5)
			return mustApply(t, s, orchestrator.Person, "owner", moveNow, approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0])))
		}, move: rework, facts: judged(), why: "approved after"},
		"picked before its last run": {state: same, move: func() orchestrator.Move { m := rework; m.At = kindNow.Add(time.Nanosecond); return m }(), facts: judged(), why: "since the move"},
		"picked at no time":          {state: same, move: orchestrator.Move{Name: runstore.MoveRework, Engine: runstore.EngineSame, HeadSHA: headA}, facts: judged(), why: "approved after"},
		"another head":               {state: same, move: rework, facts: with(judged(), func(f *orchestrator.MoveFacts) { f.HeadSHA = headB }), why: "another head"},
		"a head nobody read":         {state: same, move: rework, facts: with(judged(), func(f *orchestrator.MoveFacts) { f.HeadSHA = "" }), why: "another head"},
		"its pull request is gone":   {state: same, move: rework, facts: with(judged(), func(f *orchestrator.MoveFacts) { f.PR = 0 }), why: "another head"},
		"merged or closed":           {state: same, move: rework, facts: with(judged(), func(f *orchestrator.MoveFacts) { f.PROpen = false }), why: "not open"},
		"ready since":                {state: same, move: rework, facts: with(judged(), func(f *orchestrator.MoveFacts) { f.Ready = true }), why: "not offered"},
		"the budget is spent":        {state: same, move: rework, facts: with(judged(), func(f *orchestrator.MoveFacts) { f.CapReached = ptr(true) }), why: "not offered"},
		"the same engine was spent":  {state: same, move: rework, facts: with(judged(), func(f *orchestrator.MoveFacts) { f.ReworkedSame = ptr(true) }), why: "not offered"},
		"an engine nobody offered":   {state: same, move: picked(runstore.MoveRework, "strongest"), facts: judged(), why: "not offered"},
		"no engine step":             {state: same, move: picked(runstore.MoveRework, ""), facts: judged(), why: "not offered"},
		"a raise on a rate limit": {state: same, move: picked(runstore.MoveRetry, runstore.EngineHigher),
			facts: with(judged(), func(f *orchestrator.MoveFacts) { f.Class = failure.StageErrorUnexplained }), why: "not offered"},
		"asks a person": {state: same, move: picked(runstore.MoveAskPerson, ""), facts: judged(), why: "starts no run"},
		"lands": {state: same, move: picked(runstore.MoveLand, ""), facts: with(judged(), func(f *orchestrator.MoveFacts) { f.Ready = true }),
			why: "starts no run"},
	} {
		t.Run(name, func(t *testing.T) {
			s := tc.state(t)
			h, p := moveTick(t, s)
			if tc.tick != nil {
				tc.tick(h.tick)
			}
			before := h.state()
			started, why, _ := launch(t, h, tc.move, tc.facts)
			if started || !strings.Contains(why, tc.why) || len([]rune(why)) > 140 {
				t.Errorf("started %v, why %q, want %q", started, why, tc.why)
			}
			if h.state().Rev != before.Rev || len(p.steps) != 0 {
				t.Errorf("it wrote revision %d after %d, and did %v", h.state().Rev, before.Rev, p.steps)
			}
		})
	}
}

// The last run is the move's to take, and the one after it nobody's.
func TestMoveLaunchStopsAtTheLimit(t *testing.T) {
	for _, phase := range []orchestrator.Phase{orchestrator.PhaseFailed, orchestrator.PhaseReview, orchestrator.PhaseBlocked} {
		s := stoppedItem(t, 2)
		s.WorkItems[0].Phase = phase
		h, p := moveTick(t, s)
		for range 2 {
			if started, why, _ := launch(t, h, picked(runstore.MoveRework, runstore.EngineSame), judged()); started || !strings.Contains(why, "no runs left (2 used)") {
				t.Fatalf("%s: started %v: %s", phase, started, why)
			}
		}
		w := h.state().WorkItems[0]
		if len(p.steps) != 0 || w.Phase != orchestrator.PhaseBlocked || !strings.Contains(w.Note, "approve it again") {
			t.Errorf("%s: %v, %+v", phase, p.steps, w)
		}
		if len(h.sink.got) != 1 || h.sink.got[0].Kind != orchestrator.NotifyRunsSpent {
			t.Errorf("%s: told %+v", phase, h.sink.got)
		}
	}

	h, _ := moveTick(t, stoppedItem(t, 3))
	if started, why, _ := launch(t, h, picked(runstore.MoveRework, runstore.EngineSame), judged()); !started {
		t.Fatalf("the last run: %s", why)
	}
	if w := h.state().WorkItems[0]; *w.RunsLeft != 0 || w.Phase != orchestrator.PhaseRunning {
		t.Errorf("%+v", w)
	}
}

// Past the blind retry only the daemon starts a run, and only under the spent
// approval of this very spec with runs left (#7761, point 4).
func TestMoveLaunchPastTheRetryIsTheDaemonsAlone(t *testing.T) {
	s := stoppedItem(t, 5)
	w := s.WorkItems[0]
	op := intentDeclareOp("wi-1:3", bumpRun, orchestrator.SpecDigest(w), kindNow)
	op.WorkItem.Phase = ptr(orchestrator.PhaseQueued)
	op.WorkItem.LastMove = &orchestrator.LastMove{Move: "restart", At: moveNow}
	for _, class := range []orchestrator.Class{orchestrator.Person, orchestrator.Session, orchestrator.DecisionAgent} {
		if _, err := applyAs(t, s, class, "x", moveNow, op); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Errorf("a %s: %v", class, err)
		}
		only := orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", LastMove: op.WorkItem.LastMove}}
		if _, err := applyAs(t, s, class, "x", moveNow, only); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Errorf("a %s writes a last move: %v", class, err)
		}
	}
	if _, err := applyAs(t, s, orchestrator.Daemon, "d", moveNow, op); err != nil {
		t.Errorf("the daemon: %v", err)
	}
	s.WorkItems[0].RunsLeft = new(int)
	if _, err := applyAs(t, s, orchestrator.Daemon, "d", moveNow, op); !refusedAtTheLimit(err) {
		t.Errorf("with none left: %v", err)
	}
}

func TestMoveLaunchRepeatedStartsOnce(t *testing.T) {
	h, p := moveTick(t, stoppedItem(t, 5))
	m := picked(runstore.MoveRework, runstore.EngineSame)
	if started, why, _ := launch(t, h, m, judged()); !started {
		t.Fatal(why)
	}
	if started, why, _ := launch(t, h, m, judged()); started || !strings.Contains(why, "is going") {
		t.Errorf("while it goes: %v, %s", started, why)
	}
	// It ended and pushed nothing, so the head is the one the move was picked for.
	s := h.state()
	end := intentOutcomeOp("wi-1:3", orchestrator.OutcomeFailed)
	end.WorkItem.Phase = ptr(orchestrator.PhaseFailed)
	h2, p2 := moveTick(t, mustApply(t, s, orchestrator.Daemon, "d", moveNow, end))
	if started, why, _ := launch(t, h2, m, judged()); started || !strings.Contains(why, "since the move") {
		t.Errorf("after it ended: %v, %s", started, why)
	}
	if len(p.steps) != 2 || len(p2.steps) != 0 {
		t.Errorf("steps %v, %v", p.steps, p2.steps)
	}
}

// Two daemons over one node: the second finds the node moved at its commit, and
// what it stored is started by nobody.
func TestMoveLaunchByTwoDaemonsStartsOnce(t *testing.T) {
	h, p := moveTick(t, stoppedItem(t, 5))
	m := picked(runstore.MoveRework, runstore.EngineSame)
	_, _, _, err := orchestrator.LaunchMove(context.Background(), h.tick, moveNow, "wi-1", m,
		func(context.Context, orchestrator.WorkItem) (orchestrator.MoveFacts, error) {
			// The rival makes the whole launch while this one reads its facts.
			if started, why, _ := launch(t, h, m, judged()); !started {
				t.Fatal(why)
			}
			return judged(), nil
		})
	if err == nil {
		t.Error("the loser's cycle went on over a node it no longer holds")
	}
	starts := 0
	for _, s := range p.steps {
		if strings.HasPrefix(s, "start ") {
			starts++
		}
	}
	if s := h.state(); starts != 1 || len(s.Intents) != 3 || *s.WorkItems[0].RunsLeft != 2 {
		t.Errorf("steps %v, %d intents, %d left", p.steps, len(s.Intents), *s.WorkItems[0].RunsLeft)
	}
}

// A task that cannot be stored commits nothing: an intent without one would be
// started later with no findings in it.
func TestMoveLaunchStoresTheTaskFirst(t *testing.T) {
	for name, refuse := range map[string]error{
		"busy":   fmt.Errorf("%w: a run is going", orchestrator.ErrFollowUpBusy),
		"broken": errors.New("the bucket did not answer"),
	} {
		h, p := moveTick(t, stoppedItem(t, 5))
		p.refuse = refuse
		before := h.state().Rev
		started, why, rep := launch(t, h, picked(runstore.MoveRework, runstore.EngineSame), judged())
		if started || why == "" || rep.BusyErr == nil || h.state().Rev != before || len(p.steps) != 1 {
			t.Errorf("%s: started %v (%s), %v, steps %v", name, started, why, rep.BusyErr, p.steps)
		}
	}

	// A start nobody answered keeps its intent, and a later cycle starts that run.
	h, p := moveTick(t, stoppedItem(t, 5))
	p.started = fmt.Errorf("%w: no answer", orchestrator.ErrFollowUpBusy)
	started, why, _ := launch(t, h, picked(runstore.MoveRework, runstore.EngineSame), judged())
	s := h.state()
	if !started || why == "" || len(s.Intents) != 3 {
		t.Fatalf("started %v (%s), %+v", started, why, s.Intents)
	}
	p.started, p.steps = nil, nil
	h.tick.Now = clockAt(moveNow.Add(orchestrator.ClaimTTL + time.Minute))
	h.step()
	if len(p.steps) != 1 || p.steps[0] != "start "+s.Intents[2].RunID || *h.state().WorkItems[0].RunsLeft != 2 {
		t.Errorf("the re-issue did %v", p.steps)
	}
}

// With no judge and no landing step a stopped item with runs left is as it was.
func TestMoveLaunchNeedsTheStep(t *testing.T) {
	h, p := moveTick(t, stoppedItem(t, 5))
	before := h.state()
	for range 3 {
		h.step()
	}
	if after := h.state(); after.Rev != before.Rev || len(p.steps) != 0 || len(h.sink.got) != 0 {
		t.Errorf("revision %d after %d, %v, told %+v", after.Rev, before.Rev, p.steps, h.sink.got)
	}
}

// The findings of a move are in its stored task alone, so the task that replaces
// a stale one takes them from there.
func TestMoveLaunchKeepsItsFindingsWhenItsTaskIsReplaced(t *testing.T) {
	for _, move := range []bool{true, false} {
		h, p := staleSweep(t)
		s := h.state()
		want := orchestrator.MoveFindings{}
		if move {
			s.WorkItems[0].LastMove = &orchestrator.LastMove{Move: "restart", At: o6Now().Add(-time.Hour)}
			want = orchestrator.MoveFindings{Run: sweepRun, Digest: v10Digest}
		}
		h.tick.Store = newHarness(t, s, o6Now()).tick.Store
		if err := h.cycle(0); err != nil {
			t.Fatal(err)
		}
		if len(p.specs) == 0 || p.specs[0].Findings.Run != want.Run || p.specs[0].Findings.Digest != want.Digest {
			t.Errorf("a move %v: %v, %+v", move, p.steps, p.specs)
		}
	}
}

// A run the old ladder took has no intent, and is one going all the same.
func TestMoveLaunchWaitsForALadderRun(t *testing.T) {
	s := stoppedItem(t, 5)
	s.WorkItems[0].Escalation = oldRun(oldLadderRun, moveNow)
	h, p := moveTick(t, s)
	h.reader.reports = append(h.reader.reports, orchestrator.RunReport{RunID: oldLadderRun, Started: true, Deadline: moveNow.Add(time.Hour)})
	started, why, _ := launch(t, h, picked(runstore.MoveRework, runstore.EngineSame), judged())
	if started || why != "a run of it is going" || len(p.steps) != 0 {
		t.Errorf("started %v (%s), %v", started, why, p.steps)
	}
}

// A refusal that writes the item itself is settled once: the cycle reads the node
// again and goes on, and says why.
func TestMoveLaunchSettlesARefusalThatWritesTheItem(t *testing.T) {
	h, p := moveTick(t, stoppedItem(t, 5))
	settled := 0
	p.refuse = &orchestrator.DeferredRefusal{Err: errors.New("the issue is gone"), Settle: func(ctx context.Context) error {
		settled++
		s, etag, err := h.tick.Store.Load(ctx)
		if err != nil {
			return err
		}
		next := mustApply(t, s, orchestrator.Daemon, "d", moveNow,
			orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Phase: ptr(orchestrator.PhaseQueued)}},
			orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Phase: ptr(orchestrator.PhaseBlocked), Note: ptr("its issue is gone"), ClearApproval: ptr(true)}})
		return errors.Join(h.tick.Store.Save(ctx, next, etag), errors.New("the issue is gone, and the item is blocked"))
	}}
	for i := range 3 {
		started, why, rep := launch(t, h, picked(runstore.MoveRestart, runstore.EngineSame), judged())
		if started || i == 0 && (!strings.Contains(why, "the item is blocked") || rep.BusyErr == nil) {
			t.Errorf("cycle %d: started %v (%s), %v", i, started, why, rep.BusyErr)
		}
	}
	if w := h.state().WorkItems[0]; settled != 1 || w.Phase != orchestrator.PhaseBlocked || !strings.Contains(w.Note, "its issue is gone") {
		t.Errorf("settled %d times, the item is %s: %s", settled, w.Phase, w.Note)
	}
}

// What every try would meet again goes to a person, once, and is not tried again.
func TestMoveLaunchRefusedForGoodGoesToAPerson(t *testing.T) {
	for name, refuse := range map[string]error{
		"a person pushed":  fmt.Errorf("%w: a person pushed", orchestrator.ErrFollowUpRefused),
		"its task is gone": &orchestrator.ItemRefused{Err: errors.New("its task is gone")},
	} {
		for _, phase := range []orchestrator.Phase{orchestrator.PhaseFailed, orchestrator.PhaseBlocked, orchestrator.PhaseReview} {
			s := stoppedItem(t, 5)
			s.WorkItems[0].Phase = phase
			h, p := moveTick(t, s)
			p.refuse = refuse
			for i := range 3 {
				started, why, _ := launch(t, h, picked(runstore.MoveRework, runstore.EngineSame), judged())
				if started || i == 0 && why != name {
					t.Errorf("%s, %s: started %v (%s)", name, phase, started, why)
				}
			}
			after := h.state()
			w := after.WorkItems[0]
			if w.Phase != orchestrator.PhaseBlocked || w.Note != "daemon: "+name || w.Approved != nil || *w.RunsLeft != 0 || len(after.Intents) != 2 {
				t.Errorf("%s, %s: the item is %s (%s), %d left, %d intents", name, phase, w.Phase, w.Note, *w.RunsLeft, len(after.Intents))
			}
			if len(p.steps) != 1 || len(h.sink.got) != 1 || h.sink.got[0].Text != name {
				t.Errorf("%s, %s: steps %v, told %+v", name, phase, p.steps, h.sink.got)
			}
		}
	}
}

// A rebase takes a stopped item into review. One that did not work puts it back,
// or nothing would look at it again.
func TestMoveLaunchRebaseThatFailedPutsTheItemBack(t *testing.T) {
	conflict := with(judged(), func(f *orchestrator.MoveFacts) { f.Conflict = true })
	for _, tc := range []struct {
		from orchestrator.Phase
		last orchestrator.Outcome
		end  orchestrator.Outcome
		want orchestrator.Phase
	}{
		{orchestrator.PhaseFailed, orchestrator.OutcomeFailed, orchestrator.OutcomeFailed, orchestrator.PhaseFailed},
		{orchestrator.PhaseBlocked, orchestrator.OutcomeFailed, orchestrator.OutcomeRefused, orchestrator.PhaseFailed},
		{orchestrator.PhaseFailed, orchestrator.OutcomeFailed, orchestrator.OutcomeCancelled, orchestrator.PhaseFailed},
		{orchestrator.PhaseFailed, orchestrator.OutcomeFailed, orchestrator.OutcomeSucceeded, orchestrator.PhaseReview},
		{orchestrator.PhaseReview, orchestrator.OutcomeSucceeded, orchestrator.OutcomeFailed, orchestrator.PhaseReview},
	} {
		s := stoppedItem(t, 5)
		s.WorkItems[0].Phase, s.Intents[1].Outcome = tc.from, tc.last
		h, _ := moveTick(t, s)
		if started, why, _ := launch(t, h, picked(runstore.MoveRebase, ""), conflict); !started {
			t.Fatal(why)
		}
		if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseReview {
			t.Fatalf("while it runs the item is %s", w.Phase)
		}
		run := h.state().Intents[2].RunID
		h.reader.reports = []orchestrator.RunReport{{RunID: run, Started: true, Finished: true, Outcome: tc.end, PRNumber: 12}}
		h.step()
		if w := h.state().WorkItems[0]; w.Phase != tc.want || h.state().Intents[2].Outcome != tc.end {
			t.Errorf("from %s, ended %s: the item is %s, want %s", tc.from, tc.end, w.Phase, tc.want)
		}
	}

	// Refused between its commit and its start.
	h, p := moveTick(t, stoppedItem(t, 5))
	p.started = fmt.Errorf("%w: it was marked", orchestrator.ErrFollowUpRefused)
	launch(t, h, picked(runstore.MoveRebase, ""), conflict)
	if s := h.state(); s.WorkItems[0].Phase != orchestrator.PhaseFailed || s.Intents[2].Outcome != orchestrator.OutcomeAbandoned {
		t.Errorf("never started: %s, %s", s.WorkItems[0].Phase, s.Intents[2].Outcome)
	}
}
