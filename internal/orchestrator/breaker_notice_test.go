package orchestrator_test

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// TestOpenBreakerNamesTheQuestion: the three surfaces that have to say which
// question holds the daemon (the brief, doctor, runs ls) read it from
// OpenBreaker, so it must name the same decision BreakerOpen is the pause from,
// and answer no for a question that is not the pause — a resolved one, one that
// is not the breaker's, and a workspace's past its window.
func TestOpenBreakerNamesTheQuestion(t *testing.T) {
	now := o6Now()

	s := o6Node(t, now)
	if _, ok := orchestrator.OpenBreaker(s, now); ok {
		t.Fatal("OpenBreaker named a question on a node that carries none")
	}

	// An ordinary question is not the pause, however long it stands.
	s = o6Apply(t, s, orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
		ID: "ask-the-owner", Question: "Which brief?", WaitingOn: orchestrator.OnPerson,
	}}, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	if _, ok := orchestrator.OpenBreaker(s, now); ok {
		t.Fatal("OpenBreaker named a decision that is not the breaker's")
	}

	// The breaker's question is the pause, and it names its own id.
	op, ok := orchestrator.WorkspaceDecision(s, now, "the workspace is stopped")
	if !ok {
		t.Fatal("the refusal raised no question")
	}
	s = o6Apply(t, s, op, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	d, ok := orchestrator.OpenBreaker(s, now)
	if !ok || d.ID != op.Decision.ID {
		t.Fatalf("OpenBreaker named %q, want %q (ok %v)", d.ID, op.Decision.ID, ok)
	}

	// A person's answer ends it, and the resolved decision is no longer named.
	s = o6Apply(t, s, orchestrator.Op{Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{
		ID: op.Decision.ID, Answer: "carry on",
	}}, orchestrator.Actor{Class: orchestrator.Person, Name: "owner", Now: now})
	if _, ok := orchestrator.OpenBreaker(s, now); ok {
		t.Fatal("OpenBreaker named a resolved decision")
	}
}

// TestOpenBreakerLiftsAWorkspaceQuestionAtItsWindow: a workspace's question is
// the pause only until WorkspacePauseWindow has passed, and after that it is
// not named — the same read BreakerOpen makes, so the line a surface prints
// cannot outlive the pause it is about.
func TestOpenBreakerLiftsAWorkspaceQuestionAtItsWindow(t *testing.T) {
	now := o6Now()
	op, ok := orchestrator.WorkspaceDecision(o6Node(t, now), now, "the workspace is stopped")
	if !ok {
		t.Fatal("the workspace's refusal raised no question")
	}
	s := o6Apply(t, o6Node(t, now), op, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})

	if d, ok := orchestrator.OpenBreaker(s, now); !ok || d.ID != op.Decision.ID {
		t.Fatalf("OpenBreaker did not name the workspace question inside its window (ok %v)", ok)
	}
	at := now.Add(orchestrator.WorkspacePauseWindow)
	if _, ok := orchestrator.OpenBreaker(s, at); ok {
		t.Fatal("OpenBreaker named a workspace question past its window: the pause lifts itself")
	}
	if orchestrator.BreakerOpen(s, at) {
		t.Fatal("BreakerOpen and OpenBreaker disagree about the lifted pause")
	}
}

// TestBreakerAgeWords is the age a one-line message carries.
func TestBreakerAgeWords(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		ago  time.Duration
		want string
	}{
		{30 * time.Second, "30s"},
		{5 * time.Minute, "5m"},
		{3 * time.Hour, "3h"},
		{25 * time.Hour, "1 day"},
		{14 * 24 * time.Hour, "14 days"},
		{-time.Hour, "0s"},
	}
	for _, c := range cases {
		if got := orchestrator.BreakerAgeWords(now, now.Add(-c.ago)); got != c.want {
			t.Errorf("an age of %v reads %q, want %q", c.ago, got, c.want)
		}
	}
}

// TestBriefLeadsWithAnOpenBreaker: the generated brief — the text the daemon
// caches and the session-start print shows — puts the unanswered breaker
// question first, with its id, the moment it was asked, its age and its
// question, and ParseBreakerBrief recovers the id and the moment from that line
// alone. A resolved question, or a workspace's past its window, prints nothing:
// the line is the pause, so it cannot outlive it.
func TestBriefLeadsWithAnOpenBreaker(t *testing.T) {
	now := o6Now()
	asked := now.Add(-14 * 24 * time.Hour)

	op := orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
		ID:       orchestrator.BreakerDecisionID + "-other",
		Question: "Stopped starting work. What should it do?", WaitingOn: orchestrator.OnPerson,
	}}
	s := o6Apply(t, o6Node(t, asked), op, orchestrator.Actor{Class: orchestrator.Daemon, Now: asked})

	brief := orchestrator.Brief{State: s, Now: now}.String()
	_, body, found := strings.Cut(brief, "\n<<<fugaro-state>>>\n")
	if !found {
		t.Fatalf("the brief carries no state fence:\n%s", brief)
	}
	first, _, _ := strings.Cut(body, "\n")
	if !strings.HasPrefix(first, orchestrator.BreakerBriefPrefix) {
		t.Fatalf("the brief does not lead its body with the breaker line: first line is %q\n%s", first, brief)
	}
	for _, want := range []string{op.Decision.ID, "14 days old", "What should it do?"} {
		if !strings.Contains(first, want) {
			t.Errorf("the breaker line does not carry %q: %q", want, first)
		}
	}
	if bi, gi := strings.Index(brief, orchestrator.BreakerBriefPrefix), strings.Index(brief, "goal: "); bi < 0 || gi < 0 || bi > gi {
		t.Errorf("the breaker line does not come before the goal (breaker at %d, goal at %d)", bi, gi)
	}

	id, at, ok := orchestrator.ParseBreakerBrief(brief)
	if !ok {
		t.Fatalf("ParseBreakerBrief found no breaker line:\n%s", brief)
	}
	if id != op.Decision.ID || !at.Equal(asked.UTC().Truncate(time.Second)) {
		t.Errorf("ParseBreakerBrief read (%q, %s), want (%q, %s)", id, at, op.Decision.ID, asked.UTC())
	}

	// A resolved question is not the pause, so the brief leads with its goal as
	// it always did.
	resolved := o6Apply(t, s, orchestrator.Op{Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{
		ID: op.Decision.ID, Answer: "carry on",
	}}, orchestrator.Actor{Class: orchestrator.Person, Name: "owner", Now: now})
	if out := (orchestrator.Brief{State: resolved, Now: now}).String(); strings.Contains(out, orchestrator.BreakerBriefPrefix) {
		t.Errorf("a resolved breaker still leads the brief:\n%s", out)
	}

	// A retired question's stored text asks for an answer, so the brief does not
	// repeat it.
	old := op
	old.Decision = &orchestrator.DecisionOp{ID: orchestrator.BreakerDecisionID + "-20261024T120000Z", Question: op.Decision.Question, WaitingOn: orchestrator.OnPerson}
	os := o6Apply(t, o6Node(t, asked), old, orchestrator.Actor{Class: orchestrator.Daemon, Now: asked})
	line := orchestrator.Brief{State: os, Now: now}.String()
	if !strings.Contains(line, "nothing to answer") || strings.Contains(strings.SplitN(line, "goal: ", 2)[0], "What should it do?") {
		t.Errorf("a retired question still asks for an answer:\n%s", line)
	}

	// A workspace's question is the pause only inside its window.
	wop, ok := orchestrator.WorkspaceDecision(o6Node(t, asked), asked, "the workspace is stopped")
	if !ok {
		t.Fatal("the workspace's refusal raised no question")
	}
	ws := o6Apply(t, o6Node(t, asked), wop, orchestrator.Actor{Class: orchestrator.Daemon, Now: asked})
	if out := (orchestrator.Brief{State: ws, Now: asked.Add(orchestrator.WorkspacePauseWindow)}).String(); strings.Contains(out, orchestrator.BreakerBriefPrefix) {
		t.Errorf("a workspace question past its window still leads the brief:\n%s", out)
	}
	if out := (orchestrator.Brief{State: ws, Now: asked}).String(); !strings.Contains(out, orchestrator.BreakerBriefPrefix) {
		t.Errorf("a workspace question inside its window does not lead the brief:\n%s", out)
	}
}
