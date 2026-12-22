package cli

//fugaro:labels update

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestUpdateJSONNamesAnUnmigratedGradesModel: a grade the migration leaves
// behind is in --json's warnings, not only on the screen.
func TestUpdateJSONNamesAnUnmigratedGradesModel(t *testing.T) {
	node := currentNode()
	node["model_grades"] = map[string]any{"strong": map[string]any{"model": "anthropic/claude-sonnet-5.5"}}
	node["engines"] = map[string]any{"grade-strong": map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}}
	newConvergeRig(t, node)
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, _, err := executeStdin(t, "aurora\n", "update", "--json")
	// --json confirms no step, so the run refuses; its result still carries the warnings.
	_ = err
	var doc struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json is not JSON: %v\n%s", err, out)
	}
	for _, w := range doc.Warnings {
		if strings.Contains(w, "was not migrated") && strings.Contains(w, "anthropic/claude-sonnet-5.5") {
			return
		}
	}
	t.Errorf("warnings %q do not name the unmigrated grade's model", doc.Warnings)
}
