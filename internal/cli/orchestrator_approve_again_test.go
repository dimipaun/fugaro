package cli

//fugaro:labels orchestrator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// usedUpItem is an item whose approval's runs are all used.
func usedUpItem(id string) orchestrator.WorkItem {
	w := shardItem(id, "Used up", "small")
	w.Phase, w.RunsLeft, w.RunsKept = orchestrator.PhaseBlocked, new(int), new(int)
	return w
}

func seedV10(t *testing.T, f *budgetFixture, path, owner string, items ...orchestrator.WorkItem) orchestrator.State {
	t.Helper()
	raw, err := orchestrator.EncodeState(orchestrator.State{SchemaVersion: 10, AgentID: owner, Role: orchestrator.RoleOrchestrator, WorkItems: items})
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(path, json.RawMessage(raw))
	return storedShard(t, f, path)
}

func isApproved(t *testing.T, f *budgetFixture, path, id string) bool {
	t.Helper()
	w, _ := storedShard(t, f, path).Item(id)
	return w.Approved != nil
}

// Every command that approves refuses an agent's session, with the owner's line,
// and lands the same approval from the owner's terminal.
func TestOnlyTheOwnerApprovesAgain(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	clearAgentMarkers(t)
	state, plan := orchestratorPath(t, orchestrator.StateNode), demoPlanPath(t)
	approveDoc := func(t *testing.T, s orchestrator.State) string {
		w, _ := s.Item("wi-1")
		return patchFile(t, patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
			Approve: &orchestrator.ApproveOp{ID: "wi-1", SpecDigest: orchestrator.SpecDigest(w)}}))
	}
	for name, tc := range map[string]struct {
		path string
		args func(*testing.T, orchestrator.State) []string
		line string
	}{
		"approve": {state, func(*testing.T, orchestrator.State) []string { return []string{"approve", "wi-1"} },
			"fugaro orchestrator approve wi-1"},
		"approve --plan": {plan, func(*testing.T, orchestrator.State) []string { return []string{"approve", "wi-1", "--plan", "demo"} },
			"fugaro orchestrator approve wi-1 --plan demo"},
		"patch": {state, func(t *testing.T, s orchestrator.State) []string { return []string{"patch", "-f", approveDoc(t, s)} },
			"fugaro orchestrator approve wi-1"},
		"import": {state, func(t *testing.T, s orchestrator.State) []string { return []string{"import", "-f", approveDoc(t, s)} },
			"fugaro orchestrator approve wi-1"},
	} {
		t.Run(name, func(t *testing.T) {
			s := seedV10(t, f, tc.path, orchestratorTestID, usedUpItem("wi-1"))
			args := append([]string{"orchestrator"}, tc.args(t, s)...)
			t.Setenv("CLAUDECODE", "1")
			_, _, err := runOrchestrator(t, "", args...)
			if err == nil || !strings.HasSuffix(err.Error(), "the owner approves again: "+tc.line) || len(err.Error()) > 140 {
				t.Fatalf("an agent's session: %v", err)
			}
			if isApproved(t, f, tc.path, "wi-1") {
				t.Fatal("the refused approval was written")
			}
			t.Setenv("CLAUDECODE", "")
			if _, _, err := runOrchestrator(t, "", args...); err != nil || !isApproved(t, f, tc.path, "wi-1") {
				t.Errorf("the owner's own approval: %v", err)
			}
		})
	}
	t.Run("backlog", func(t *testing.T) {
		path := orchestratorPath(t, orchestrator.BacklogNode)
		seedV10(t, f, path, orchestratorTestProject, usedUpItem("wi-1"))
		t.Setenv("CLAUDECODE", "1")
		_, _, err := runOrchestrator(t, "", "orchestrator", "approve", "wi-1", "--backlog")
		if err == nil || !strings.HasSuffix(err.Error(), ": fugaro orchestrator approve wi-1 --backlog") {
			t.Fatalf("an agent's session: %v", err)
		}
	})
	t.Run("a named queue", func(t *testing.T) {
		path, err := orchestrator.PathState(orchestratorTestProject + "~night")
		if err != nil {
			t.Fatal(err)
		}
		seedV10(t, f, path, orchestratorTestProject+"~night", usedUpItem("wi-1"))
		t.Setenv("CLAUDECODE", "1")
		_, _, err = runOrchestrator(t, "", "orchestrator", "approve", "wi-1", "--name", "night")
		if err == nil || !strings.HasSuffix(err.Error(), ": fugaro orchestrator approve wi-1 --name night") {
			t.Fatalf("an agent's session: %v", err)
		}
	})
}

// A session's approval of a plan lands on the rest, and names what it left.
func TestPatchPlanApprovalNamesTheUsedUpItemItSkips(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	clearAgentMarkers(t)
	path := demoPlanPath(t)
	for _, marker := range []string{"1", ""} {
		t.Setenv("CLAUDECODE", marker)
		used, first := usedUpItem("t1"), shardItem("t2", "First", "small")
		used.Spec, first.Spec = "demo", "demo"
		s := seedV10(t, f, path, orchestratorTestID, used, first)
		out, stderr, err := runOrchestrator(t, "", "orchestrator", "patch", "--json", "-f", patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "demo", "t1", "t2"))))
		if err != nil {
			t.Fatal(err)
		}
		agent := marker != ""
		if !isApproved(t, f, path, "t2") || isApproved(t, f, path, "t1") == agent {
			t.Errorf("marker %q: %+v", marker, storedShard(t, f, path).WorkItems)
		}
		named := strings.Contains(strings.Join(strings.Fields(out), ""), `"skipped_runs_spent":["t1"]`)
		warned := strings.Contains(stderr, "The owner approves: fugaro orchestrator approve t1 --plan demo\n")
		if named != agent || warned != agent {
			t.Errorf("marker %q: --json %s, stderr %q", marker, out, stderr)
		}
		orchestratorDocMatchesSchema(t, out)
	}
}

// The same brief again is the same item, so submit gives it no approval either.
func TestSubmitDoesNotApproveAUsedUpItemAgain(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	clearAgentMarkers(t)
	t.Setenv("CLAUDECODE", "1")
	brief := submitBrief(t, "# Task: Fix it\n\nDo it.\n")
	id := taskRun(t, "submit", brief, "--repo", "acme/repo").Item
	path := orchestratorPath(t, orchestrator.BacklogNode)
	used := usedUpItem(id)
	seedV10(t, f, path, orchestratorTestProject, used)
	out, err := taskSays(t, "submit", brief, "--repo", "acme/repo")
	if err != nil || isApproved(t, f, path, id) || !strings.Contains(out, `"approved": false`) {
		t.Errorf("%v: %s", err, out)
	}
}

// A split task's approval is its pieces', and taking it back ends them.
func TestUnapproveEndsASplit(t *testing.T) {
	f := newOrchestratorFixture(t)
	path := orchestratorPath(t, orchestrator.StateNode)
	at, runs := orchestratorTestNow, 3
	task, piece := shardItem("wi-1", "Split", "small"), shardItem("wi-1-p1", "A piece", "small")
	task.Phase, task.RunsLeft, task.SpentApprovalAt, task.SpentApprovalBy = orchestrator.PhaseBlocked, &runs, &at, orchestratorPerson
	task.LastMove = &orchestrator.LastMove{Move: "split", At: at}
	piece.SplitFrom = "wi-1"
	piece.Approved = &orchestrator.Approval{By: orchestratorPerson, At: at, SpecDigest: orchestrator.SpecDigest(piece), Attempts: orchestrator.ApprovalAttempts}
	seedV10(t, f, path, orchestratorTestID, task, piece)
	if out, _, err := runOrchestrator(t, "", "orchestrator", "unapprove", "wi-1"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s := storedShard(t, f, path)
	if w, _ := s.Item("wi-1-p1"); w.Approved != nil || w.Phase != orchestrator.PhaseCancelled {
		t.Errorf("the piece is %+v", w)
	}
	if w, _ := s.Item("wi-1"); !s.NeedsApproval(w) {
		t.Errorf("the task is %+v", w)
	}
	if _, _, err := runOrchestrator(t, "", "orchestrator", "unapprove", "wi-1"); err == nil || !strings.Contains(err.Error(), "no approval to take back") {
		t.Errorf("taking it back twice: %v", err)
	}
}

// Before the runs are used up a session's approval goes on with the count, by
// every command, and says what is left. The owner's starts a new one.
func TestASessionsApprovalSaysTheRunsLeft(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	clearAgentMarkers(t)
	state, plan := orchestratorPath(t, orchestrator.StateNode), demoPlanPath(t)
	item := usedUpItem("wi-1")
	two := 2
	item.Spec, item.RunsKept = "demo", &two
	doc := func(t *testing.T, s orchestrator.State, also ...orchestrator.Op) string {
		w, _ := s.Item("wi-1")
		return patchFile(t, patchDoc(t, s.Rev, append(also, orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
			Approve: &orchestrator.ApproveOp{ID: "wi-1", SpecDigest: orchestrator.SpecDigest(w)}})...))
	}
	stored := func(path string) int {
		w, _ := storedShard(t, f, path).Item("wi-1")
		if w.Approved == nil || w.RunsLeft == nil {
			return -1
		}
		return *w.RunsLeft
	}
	for name, tc := range map[string]struct {
		path string
		args func(orchestrator.State) []string
	}{
		"approve": {state, func(orchestrator.State) []string { return []string{"approve", "wi-1"} }},
		"patch":   {state, func(s orchestrator.State) []string { return []string{"patch", "-f", doc(t, s)} }},
		"import":  {state, func(s orchestrator.State) []string { return []string{"import", "-f", doc(t, s)} }},
		"plan_approve": {plan, func(s orchestrator.State) []string {
			return []string{"patch", "-f", patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "demo", "wi-1")))}
		}},
	} {
		for marker, want := range map[string]int{"1": 2, "": 5} {
			args := tc.args(seedV10(t, f, tc.path, orchestratorTestID, item))
			t.Setenv("CLAUDECODE", marker)
			out, _, err := runOrchestrator(t, "", append(append([]string{"orchestrator"}, args...), "--json")...)
			if err != nil || stored(tc.path) != want {
				t.Errorf("%s with marker %q: %v, %d left", name, marker, err, stored(tc.path))
				continue
			}
			orchestratorDocMatchesSchema(t, out)
			if said := strings.Contains(strings.Join(strings.Fields(out), ""), `"runs_left":{"wi-1":2}`); said != (marker == "1") {
				t.Errorf("%s with marker %q says %s", name, marker, out)
			}
		}
	}
	// A document that does more than approve is a session's, at a terminal too.
	s := seedV10(t, f, state, orchestratorTestID, item)
	goal := orchestrator.Op{Op: orchestrator.OpGoalSet, Goal: &orchestrator.GoalOp{Goal: "ship"}}
	if out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", doc(t, s, goal)); err != nil || !strings.HasSuffix(out, "\nruns left: wi-1 2\n") {
		t.Errorf("%v: %s", err, out)
	}
}
