package cli

//fugaro:labels update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func updateJSONWarnings(t *testing.T, node map[string]any) []string {
	t.Helper()
	newConvergeRig(t, node)
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	// --json confirms no step, so the run refuses; its result still carries the warnings.
	out, _, _ := executeStdin(t, "aurora\n", "update", "--json")
	var doc struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json is not JSON: %v\n%s", err, out)
	}
	return doc.Warnings
}

func warningsHave(ws []string, parts ...string) bool {
	for _, w := range ws {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(w, p)
		}
		if ok {
			return true
		}
	}
	return false
}

// TestUpdateJSONNamesAnUnmigratedGradesModel: a grade the migration leaves
// behind is in --json's warnings, not only on the screen.
func TestUpdateJSONNamesAnUnmigratedGradesModel(t *testing.T) {
	node := currentNode()
	node["model_grades"] = map[string]any{"strong": map[string]any{"model": "anthropic/claude-sonnet-5.5"}}
	node["engines"] = map[string]any{"grade-strong": map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}}
	if ws := updateJSONWarnings(t, node); !warningsHave(ws, "was not migrated", "anthropic/claude-sonnet-5.5") {
		t.Errorf("warnings %q do not name the unmigrated grade's model", ws)
	}
}

// TestUpdateJSONStrengthTakenIsAWarningAndSuccessIsNot: the strength-taken
// line is in warnings; the "now engine" success of the other grade is not,
// since a blocked policy stage published nothing.
func TestUpdateJSONStrengthTakenIsAWarningAndSuccessIsNot(t *testing.T) {
	node := currentNode()
	node["model_grades"] = map[string]any{
		"strong":    map[string]any{"model": "anthropic/claude-sonnet-5.5"},
		"strongest": map[string]any{"model": "anthropic/claude-opus-5.5"},
	}
	node["engines"] = map[string]any{"mine": map[string]any{"strength": 10, "crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}}
	ws := updateJSONWarnings(t, node)
	if !warningsHave(ws, "strength 10 is taken by mine") {
		t.Errorf("warnings %q lack the strength-taken line", ws)
	}
	if warningsHave(ws, "is now engine") {
		t.Errorf("warnings %q carry a success line for a stage that published nothing", ws)
	}
}

// TestNodeGradeMigrationRecordsDiffersForWarnings: the "differs" line is one
// of the lines --json carries, and the migrated-engine line is not.
func TestNodeGradeMigrationRecordsDiffersForWarnings(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(cfg, []byte("model_grades:\n  strong:\n    model: anthropic/other\n  strongest:\n    model: anthropic/claude-opus-5.5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := gradeNode(t, map[string]any{"model_grades": map[string]any{
		"strong":    map[string]any{"model": "anthropic/claude-sonnet-5.5"},
		"strongest": map[string]any{"model": "anthropic/claude-opus-5.5"},
	}})
	_, g, lines, err := nodeGradeMigration(base, cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if !warningsHave(g.all, "grade strong differs") || warningsHave(g.all, "is now engine") {
		t.Errorf("all = %q", g.all)
	}
	if !warningsHave(lines, "is now engine") {
		t.Errorf("the screen lines lost the migrated-engine line: %q", lines)
	}
}
