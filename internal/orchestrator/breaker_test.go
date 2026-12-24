package orchestrator_test

import (
	"errors"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// TestBreakerPausesAcrossARestart: what stops the daemon is the question on the
// node, not the count in the process. A crash loop, a supervisor restart or the
// daemon's own version-check exit leaves a fresh Breaker behind, and a pause
// that lived only in the old process would be lifted by that restart while the
// question still stands — the opposite of what the caps do, and a way for a
// crash loop to spend what the breaker is there to stop. What ends the pause is
// a person's answer, which is the same write that resolves the decision.
func TestBreakerPausesAcrossARestart(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	s := o6Node(t, now, o6Item("wi-1", orchestrator.PhaseQueued, approvedAt))

	// A question that is not the breaker's is not a pause: the daemon asks
	// people things, and only the trip stops it.
	s = o6Apply(t, s, orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
		ID: "ask-the-owner", Question: "Which brief?", WaitingOn: orchestrator.OnPerson,
	}}, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	if orchestrator.BreakerOpen(s, now) {
		t.Fatal("an unanswered decision that is not the breaker's stopped the daemon")
	}
	if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now); len(got) != 1 {
		t.Fatalf("the plan beside an ordinary question is %+v", got)
	}

	// The daemon asked about a workspace's refusal and died. Nothing of it is
	// left, and the pause is read off the node.
	question, ok := orchestrator.WorkspaceDecision(s, now, "the workspace is stopped")
	if !ok {
		t.Fatal("the refusal raised no question")
	}
	s = o6Apply(t, s, question, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	if !orchestrator.BreakerOpen(s, now) {
		t.Fatal("the node carries an unanswered question and does not read as open")
	}
	if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now); len(got) != 0 {
		t.Fatalf("the restarted daemon planned %+v over the question its predecessor left", got)
	}
	if again, ok := orchestrator.WorkspaceDecision(s, now, "the workspace is stopped"); ok {
		t.Fatalf("a second question beside the one that stopped the daemon: %+v", again.Decision)
	}

	// A person answers, and the same node plans the launch again.
	answered := o6Apply(t, s, orchestrator.Op{Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{
		ID: s.Decisions[1].ID, Answer: "carry on",
	}}, orchestrator.Actor{Class: orchestrator.Person, Name: "owner", Now: now.Add(time.Minute)})
	if orchestrator.BreakerOpen(answered, now.Add(time.Minute)) {
		t.Error("the answered question still reads as the breaker being open")
	}
	a := onlyAction(t, orchestrator.Plan(answered, orchestrator.RunView{}, o6Caps(), now.Add(time.Minute)))
	if a.Kind != orchestrator.ActionLaunch || a.ItemID != "wi-1" {
		t.Fatalf("the plan after the answer is %+v", a)
	}
}

// TestSessionCannotForgeTheBreakerPause: the pause is a decision, and adding
// one takes no class, so the prefix alone would let a session — or a decision
// agent — stop every spawn on the node until a person resolved a question no
// breaker asked. What carries that power is the daemon's own guard, so the
// write is the daemon's: a class that is not the daemon asking for the
// breaker's prefix is refused. Every other question stays any class's to ask,
// which is what keeps the daemon's agents able to ask a person things.
func TestSessionCannotForgeTheBreakerPause(t *testing.T) {
	now := o6Now()
	s := o6Node(t, now, o6Item("wi-1", orchestrator.PhaseQueued, now.Add(-time.Hour)))
	ask := func(id string) orchestrator.Op {
		return orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
			ID: id, Question: "Stop everything?", WaitingOn: orchestrator.OnPerson,
		}}
	}
	for _, class := range []orchestrator.Class{orchestrator.Session, orchestrator.DecisionAgent, orchestrator.Person} {
		if _, err := applyAs(t, s, class, "session:20261107-120000-abcd", now, ask(orchestrator.BreakerDecisionID+"-forged")); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Fatalf("a %s actor halted the spawns: err = %v, want %v", class, err, orchestrator.ErrActorNotAllowed)
		}
	}
	if orchestrator.BreakerOpen(s, now) {
		t.Fatal("a refused write still stopped the daemon")
	}

	// The daemon's own trip lands, and the question nobody's breaker asked is
	// still a class's to add — an agent that cannot ask a person anything is no
	// use.
	s = o6Apply(t, s, ask(orchestrator.BreakerDecisionID+"-20261107T120000Z"), orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	s = o6Apply(t, s, ask("ask-the-owner"), orchestrator.Actor{Class: orchestrator.DecisionAgent, Now: now})
	if !orchestrator.BreakerOpen(s, now) {
		t.Fatal("the daemon's own question did not stop the spawns")
	}
	if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now); len(got) != 0 {
		t.Fatalf("the plan beside the daemon's question is %+v", got)
	}
}
