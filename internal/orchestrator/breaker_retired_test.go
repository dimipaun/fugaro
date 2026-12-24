package orchestrator_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// oldQuestionID is the shape of the id an earlier release's cycle counter
// raised its question under.
const oldQuestionID = orchestrator.BreakerDecisionID + "-20261107T110000Z"

func askOn(t *testing.T, s orchestrator.State, id string, at time.Time) orchestrator.State {
	t.Helper()
	return o6Apply(t, s, orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
		ID: id, Question: "What should it do?", WaitingOn: orchestrator.OnPerson,
	}}, orchestrator.Actor{Class: orchestrator.Daemon, Now: at})
}

// TestOldBreakerQuestionClosesItself: a node an earlier release left paused is
// closed by the first cycle, which launches in that same cycle, and a run in
// flight beside it is untouched.
func TestOldBreakerQuestionClosesItself(t *testing.T) {
	now := o6Now()
	running, open := o6OpenItem("wi-run", "20261107-090000-abcd", now.Add(-time.Hour), now.Add(-30*time.Minute))
	queued := approvedItem(t, "wi-1", now, now.Add(-time.Hour))
	queued.Phase = orchestrator.PhaseQueued
	s := tickState(t, now, []orchestrator.WorkItem{running, queued}, []orchestrator.Intent{open})
	s = askOn(t, s, oldQuestionID, now.Add(-time.Hour))

	h := newHarness(t, s, now, "20261107-120000-bbbb")
	h.reader.reports = []orchestrator.RunReport{{RunID: "20261107-090000-abcd", Started: true}}
	rep := h.step()

	got := h.state()
	d, ok := got.Decision(oldQuestionID)
	if !ok || !d.Resolved() || d.By != orchestrator.Daemon || !strings.Contains(d.Answer, "no longer stop work") {
		t.Fatalf("the old question is %+v, want it closed by the daemon with a note", d)
	}
	if rep.Carried != 1 || len(h.launcher.started) != 1 {
		t.Fatalf("the first cycle carried %d and started %v, want the queued item", rep.Carried, h.launcher.started)
	}
	if it := intentByID(t, got, open.ID); it.Outcome != "" || it.RunID != open.RunID {
		t.Errorf("the run in flight reads %+v", it)
	}
}

// TestEmptyCyclesNeverStopWork: however many cycles end with nothing done, no
// question is asked and the work starts as soon as it can.
func TestEmptyCyclesNeverStopWork(t *testing.T) {
	now := o6Now()
	h := stuckHarness(t, now)
	for i := range 10 {
		if o := h.step().Outcome; o != orchestrator.CycleEmpty {
			t.Fatalf("cycle %d ended %q, want empty", i+1, o)
		}
	}
	if d := h.state().Decisions; len(d) != 0 || len(h.sink.got) != 0 {
		t.Fatalf("empty cycles asked %+v and told %+v", d, h.sink.got)
	}
	h.tick.Caps.KillSwitch = false
	if rep := h.step(); rep.Carried != 1 {
		t.Fatalf("the cycle after them carried %d", rep.Carried)
	}
}

// stuckHarness is a node with work the daemon should start and cannot: an
// approved item under the kill switch, so every cycle over it is empty.
func stuckHarness(t *testing.T, now time.Time) *harness {
	t.Helper()
	w := approvedItem(t, "wi-stuck", now, now.Add(-time.Hour))
	w.Phase = orchestrator.PhaseQueued
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, nil), now, "20261107-120000-aaaa")
	h.tick.Caps.KillSwitch = true
	return h
}

// TestWorkspaceQuestionUnchanged: a workspace's question still holds the daemon
// for its hour, and the daemon never closes it (D4971).
func TestWorkspaceQuestionUnchanged(t *testing.T) {
	now := o6Now()
	queued := approvedItem(t, "wi-1", now, now.Add(-time.Hour))
	queued.Phase = orchestrator.PhaseQueued
	s := tickState(t, now, []orchestrator.WorkItem{queued}, nil)
	op, ok := orchestrator.WorkspaceDecision(s, now, "the workspace is stopped")
	if !ok {
		t.Fatal("the refusal raised no question")
	}
	s = o6Apply(t, s, op, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	h := newHarness(t, s, now, "20261107-120000-aaaa")

	if rep := h.step(); rep.Carried != 0 {
		t.Fatalf("a cycle inside the window carried %d", rep.Carried)
	}
	if d, _ := h.state().Decision(op.Decision.ID); d.Resolved() {
		t.Fatalf("the daemon closed the workspace question: %+v", d)
	}
	h.tick.Now = clockAt(now.Add(orchestrator.WorkspacePauseWindow))
	if rep := h.step(); rep.Carried != 1 {
		t.Fatalf("the cycle past the window carried %d", rep.Carried)
	}
}

// TestDaemonClosesNoOtherQuestion: the retired question is the only one waiting
// on a person that the daemon may close, and no other loop class may close it.
func TestDaemonClosesNoOtherQuestion(t *testing.T) {
	now := o6Now()
	ids := []string{"which-repo", orchestrator.WorkspaceDecisionID + "-20261107T110000Z", orchestrator.BreakerDecisionID, orchestrator.BreakerDecisionID + "-something-newer"}
	s := tickState(t, now, nil, nil)
	for _, id := range append(ids, oldQuestionID) {
		s = askOn(t, s, id, now.Add(-2*time.Hour))
	}
	resolve := func(id string) orchestrator.Op {
		return orchestrator.Op{Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{ID: id, Answer: "carry on"}}
	}
	for _, id := range ids {
		if _, err := applyAs(t, s, orchestrator.Daemon, "", now, resolve(id)); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Errorf("the daemon closed %q: %v", id, err)
		}
	}
	if _, err := applyAs(t, s, orchestrator.DecisionAgent, "", now, resolve(oldQuestionID)); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
		t.Errorf("the decision agent closed the old question: %v", err)
	}

	h := newHarness(t, s, now)
	h.step()
	for _, id := range ids {
		if d, _ := h.state().Decision(id); d.Resolved() {
			t.Errorf("a cycle closed %q", id)
		}
	}
}
