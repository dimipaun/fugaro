package cli

//fugaro:labels project

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func orchestratorNode(t *testing.T, f *projectFixture, extra map[string]any) {
	t.Helper()
	n := staleBudgetNode()
	for k, v := range extra {
		n[k] = v
	}
	f.db.Set(projectpolicy.PathShared(), n)
}

func nodeMember(t *testing.T, f *projectFixture, key string) (json.RawMessage, bool) {
	t.Helper()
	b, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	v, ok := doc[key]
	return v, ok
}

func TestProjectOrchestratorOffWritesFalse(t *testing.T) {
	f := newProjectFixture(t, "")
	orchestratorNode(t, f, nil)
	if out, _, err := execute(t, "project", "orchestrator", "off"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if v, ok := nodeMember(t, f, "orchestrator_enabled"); !ok || string(v) != "false" {
		t.Fatalf("orchestrator_enabled = %s (present %v), want false", v, ok)
	}
	out, _, err := execute(t, "project", "orchestrator", "off")
	if err != nil || !strings.Contains(out, "already off") {
		t.Fatalf("a second off: %v\n%s", err, out)
	}
}

func TestProjectOrchestratorOnClearsTheField(t *testing.T) {
	f := newProjectFixture(t, "")
	orchestratorNode(t, f, map[string]any{"orchestrator_enabled": false})
	if out, _, err := execute(t, "project", "orchestrator", "on"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if v, ok := nodeMember(t, f, "orchestrator_enabled"); ok {
		t.Fatalf("orchestrator_enabled = %s, want the field cleared", v)
	}
	out, _, err := execute(t, "project", "orchestrator", "on")
	if err != nil || !strings.Contains(out, "already on") {
		t.Fatalf("a second on: %v\n%s", err, out)
	}
}

func TestProjectOrchestratorChangesOneKey(t *testing.T) {
	f := newProjectFixture(t, "")
	orchestratorNode(t, f, map[string]any{"from_a_newer_writer": map[string]any{"x": 1}})
	before := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if _, _, err := execute(t, "project", "orchestrator", "off"); err != nil {
		t.Fatal(err)
	}
	after := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if _, ok := after["from_a_newer_writer"]; !ok {
		t.Fatal("the unknown top-level key did not survive")
	}
	if len(after) != len(before)+1 {
		t.Fatalf("members before %d, after %d: want exactly the one added", len(before), len(after))
	}
}

func TestProjectOrchestratorOnAndOffInAgentSession(t *testing.T) {
	f := newProjectFixture(t, "")
	orchestratorNode(t, f, nil)
	t.Setenv("CLAUDECODE", "1")
	for _, arg := range []string{"off", "on"} {
		if out, errOut, err := executeStdin(t, "", "project", "orchestrator", arg); err != nil {
			t.Fatalf("%s in an agent session: %v\n%s%s", arg, err, out, errOut)
		}
	}
}

func TestProjectOrchestratorWithNoPolicyPublished(t *testing.T) {
	newProjectFixture(t, "")
	_, _, err := execute(t, "project", "orchestrator", "off")
	if err == nil || !strings.Contains(err.Error(), "no policy is published") {
		t.Fatalf("err = %v, want the no-policy line", err)
	}
}

func TestSettingsSetOrchestratorEnabledNamesTheCommand(t *testing.T) {
	settingsWriteHome(t)
	_, _, err := execute(t, "settings", "set", "orchestrator_enabled", "false")
	if err == nil || !strings.Contains(err.Error(), "fugaro project orchestrator") {
		t.Fatalf("err = %v, want it to name fugaro project orchestrator", err)
	}
}

func TestProjectOrchestratorRecordsTheGeneration(t *testing.T) {
	f := newProjectFixture(t, "")
	orchestratorNode(t, f, nil)
	setConfig(t, f, func(s string) string { return s + "policy_generation: " + nodeETag(t, f) + "\n" })
	old := nodeETag(t, f)
	if out, _, err := execute(t, "project", "orchestrator", "off"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got, want := recordedGeneration(t, f), nodeETag(t, f)
	if got != want || got == old {
		t.Fatalf("policy_generation = %q, want the node's new etag %q (was %q)", got, want, old)
	}
}
