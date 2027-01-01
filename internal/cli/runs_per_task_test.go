package cli

//fugaro:labels orchestrator,project

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func runsPolicy(n projectpolicy.RunsPerTask) *projectpolicy.Policy {
	return &projectpolicy.Policy{RunsPerTask: n}
}

func TestUnsetIsTheDefaultWhenRaisingRunsPerTask(t *testing.T) {
	for name, tc := range map[string]struct {
		old, new *projectpolicy.Policy
		raised   bool
	}{
		"raised":            {runsPolicy(5), runsPolicy(6), true},
		"above the default": {runsPolicy(0), runsPolicy(6), true},
		"first publish":     {nil, runsPolicy(6), true},
		"a low one dropped": {runsPolicy(3), runsPolicy(0), true},
		"the default":       {runsPolicy(0), runsPolicy(5), false},
		"lowered":           {runsPolicy(9), runsPolicy(2), false},
	} {
		if err := refuseOrchestratorPolicyInAnAgentSession("CLAUDECODE", tc.old, tc.new); (err != nil) != tc.raised {
			t.Errorf("%s: %v", name, err)
		}
		if err := refuseOrchestratorPolicyInAnAgentSession("", tc.old, tc.new); err != nil {
			t.Errorf("%s: the owner was refused: %v", name, err)
		}
		if tc.old != nil && len(policyLooseningBetween(tc.old, tc.new, nil)) > 0 != tc.raised {
			t.Errorf("%s: update sees %v", name, policyLooseningBetween(tc.old, tc.new, nil))
		}
	}
}

func TestRunsPerTaskSetRefusesBadValues(t *testing.T) {
	f := newProjectFixture(t, "")
	before, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"0", "-1", "2.5", "51", "1000000", "many"} {
		if _, _, err := execute(t, "settings", "set", "--no-apply", "orchestrator_runs_per_task", "--", v); err == nil || !strings.Contains(err.Error(), "whole number from 1 to 50") {
			t.Errorf("%s: %v", v, err)
		}
	}
	if after, _ := os.ReadFile(f.path); string(after) != string(before) {
		t.Errorf("the file changed:\n%s", after)
	}
}

// A session lowers the limit and never raises it, over what the node holds
// where the file is silent, at the write and at the publish.
func TestRunsPerTaskAgentSession(t *testing.T) {
	f := newProjectFixture(t, "")
	withStorageEndpoint(t, f)
	node := staleBudgetNode()
	node["orchestrator_runs_per_task"] = 3
	f.db.Set(projectpolicy.PathShared(), node)
	set := func(v string) error {
		_, _, err := execute(t, "settings", "set", "orchestrator_runs_per_task", v, "--no-apply")
		return err
	}
	t.Setenv("CLAUDECODE", "1")
	if err := set("4"); err == nil || !strings.Contains(err.Error(), "the owner's to raise") {
		t.Errorf("4 over a published 3: %v", err)
	}
	if err := set("2"); err != nil {
		t.Errorf("2 under a published 3: %v", err)
	}
	if _, _, err := execute(t, "settings", "unset", "orchestrator_runs_per_task"); err == nil {
		t.Error("an unset was not refused")
	}
	t.Setenv("CLAUDECODE", "")
	if err := set("9"); err != nil {
		t.Fatalf("the owner was refused: %v", err)
	}
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := executeStdin(t, "", "project", "policy", "publish"); err == nil || !strings.Contains(err.Error(), "loosens orchestrator_runs_per_task") {
		t.Errorf("an agent session published a raise: %v", err)
	}
	if nodeOf(t, f.db) != before {
		t.Error("the refused publish moved the node")
	}
}

func TestRunsPerTaskManagedAgentPublishLowers(t *testing.T) {
	f := newManagedPolicyFixture(t, "orchestrator_runs_per_task: 4\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the owner's publish: %v\n%s", err, out)
	}
	if out, _, err := execute(t, "settings", "set", "orchestrator_runs_per_task", "2", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("a lower limit was refused: %v\n%s", err, out)
	}
	if got := f.policyOf(t).RunsPerTask; got != 2 {
		t.Errorf("published %d, want 2", got)
	}
}

// A publish from a machine that does not state the key keeps the node's, and
// that machine shows it.
func TestPublishKeepsRunsPerTask(t *testing.T) {
	f := newProjectFixture(t, "")
	if out, _, err := execute(t, "settings", "set", "orchestrator_runs_per_task", "3", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if shared, err := os.ReadFile(f.path); err != nil || strings.Contains(string(shared), "orchestrator_runs_per_task") {
		t.Errorf("the shared file holds the key: %v\n%s", err, shared)
	}
	for _, stated := range []bool{true, false} {
		if !stated {
			setConfigJoined(t, f.path, func(s string) string { return strings.Replace(s, "orchestrator_runs_per_task: 3\n", "", 1) })
		}
		if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := publishedPolicy(t, f).RunsPerTask; got != 3 {
			t.Fatalf("stated=%v: published %d, want 3", stated, got)
		}
	}
	if out, _, err := execute(t, "settings", "get", "orchestrator_runs_per_task"); err != nil || !strings.Contains(out, "3") || !strings.Contains(out, "policy") {
		t.Errorf("another machine reads %v\n%s", err, out)
	}
}
