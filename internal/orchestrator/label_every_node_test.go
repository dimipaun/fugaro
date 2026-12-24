package orchestrator

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
)

// The items of an imported plan and of the standing backlog are labelled like
// the state node's (F22), and a repository several nodes share is read once.
func TestLabelsReachPlanNodes(t *testing.T) {
	const runC = "20261116-120002-e5f6"
	host := labelHost("acme/app", labelDraftPR(1), labelDraftPR(2), labelDraftPR(3))
	h := newLabelHarness(t,
		labelState(workItem("here", "acme/app", PhaseRunning, runA, "")),
		map[string]*fake.Provider{"acme/app": host},
		&labelPRs{numbers: map[string]int{runA: 1, runB: 2, runC: 3}})
	for i, s := range []State{
		labelState(workItem("planned", "acme/app", PhaseRunning, runB, "my-plan")),
		labelState(workItem("filed", "acme/app", PhaseFailed, runC, "")),
	} {
		h.tick.Nodes = append(h.tick.Nodes, &labelStore{state: mustLabelState(t, s), etag: ETag(rune('2' + i))})
	}

	h.step()

	wantCalls(t, host, "list",
		"ensure "+labelRunning, "add #1 run="+runA+" "+labelRunning,
		"ensure spec:my-plan", "add #2 run="+runB+" "+labelRunning+"+spec:my-plan",
		"ensure "+labelFailed, "add #3 run="+runC+" "+labelFailed)
}

// A follow-up the state node carries on a plan node's pull request is met
// first: the write still names the run that opened the branch, and the phase is
// still the follow-up's.
func TestLabelsReachPlanNodesAcrossAFollowUp(t *testing.T) {
	host := labelHost("acme/app", labelPR(1, gitprov.PROpen))
	h := newLabelHarness(t,
		labelState(workItem("follow", "acme/app", PhaseRunning, runB, "")),
		map[string]*fake.Provider{"acme/app": host},
		&labelPRs{numbers: map[string]int{runA: 1, runB: 1}})
	opener := labelState(workItem("planned", "acme/app", PhaseReview, runA, "my-plan"))
	h.tick.Nodes = []Store{&labelStore{state: mustLabelState(t, opener), etag: "2"}}

	h.step()

	wantCalls(t, host, "list",
		"ensure "+labelRunning, "ensure spec:my-plan",
		"add #1 run="+runA+" "+labelRunning+"+spec:my-plan")
}

// Three runs on one pull request: the newest is met first, and two older failed
// attempts of a plan node's item come after it. The newest run's phase stands.
func TestLabelsReachPlanNodesThreeRuns(t *testing.T) {
	const runC = "20261116-120002-e5f6"
	host := labelHost("acme/app", labelDraftPR(1))
	s := labelState(workItem("follow", "acme/app", PhaseRunning, runC, ""))
	h := newLabelHarness(t, s, map[string]*fake.Provider{"acme/app": host},
		&labelPRs{numbers: map[string]int{runA: 1, runB: 1, runC: 1}})
	planned := labelState(workItem("planned", "acme/app", PhaseFailed, runB, ""))
	planned.WorkItems[0].Attempts = 2
	planned.Intents = []Intent{
		labelAttempt("planned", 1, runA, OutcomeFailed),
		labelAttempt("planned", 2, runB, OutcomeFailed),
	}
	h.tick.Nodes = []Store{&labelStore{state: mustLabelState(t, planned), etag: "2"}}

	h.step()

	wantCalls(t, host, "list", "ensure "+labelRunning, "add #1 run="+runA+" "+labelRunning)
}

// A node this cycle no longer holds contributes nothing. No step leaves one
// behind and finishes the cycle, so the label step is called directly.
func TestLabelsReachPlanNodesButNotAStaleOne(t *testing.T) {
	host := labelHost("acme/app", labelDraftPR(1), labelDraftPR(2))
	s := labelState(workItem("here", "acme/app", PhaseRunning, runA, ""))
	h := newLabelHarness(t, s, map[string]*fake.Provider{"acme/app": host},
		&labelPRs{numbers: map[string]int{runA: 1, runB: 2}})
	c := &cycle{tick: h.tick, nodes: []node{
		{state: s, fresh: true},
		{state: labelState(workItem("planned", "acme/app", PhaseRunning, runB, ""))},
	}}
	c.bind(0)

	c.label(context.Background())

	wantCalls(t, host, "list", "ensure "+labelRunning, "add #1 run="+runA+" "+labelRunning)
}
