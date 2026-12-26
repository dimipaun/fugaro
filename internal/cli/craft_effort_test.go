package cli

//fugaro:labels models

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func craftEffortJSON(t *testing.T) map[string]craftLsRow {
	t.Helper()
	out, _, err := execute(t, "craft", "ls", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var doc craftLsDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	rows := map[string]craftLsRow{}
	for _, r := range doc.Crafts {
		rows[r.Craft] = r
	}
	return rows
}

func TestModelsUseCraftEffortWritesTheLocalConfig(t *testing.T) {
	craftFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	before := readFileString(t, path)
	out, _, err := execute(t, "models", "use", "crafts.senior-review.effort", "high")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	after := readFileString(t, path)
	if !strings.Contains(after, "effort: high") || len(after) > len(before)+20 {
		t.Errorf("the write is not the one key:\n%s", after)
	}
	if r := craftEffortJSON(t)["senior-review"]; r.Effort != "high" || r.EffortFrom != "local" {
		t.Errorf("craft ls reads %+v", r)
	}
}

func TestModelsUseCraftEffortRefusesWhatItDoesNotWrite(t *testing.T) {
	craftFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	before := readFileString(t, path)
	for _, args := range [][]string{
		{"models", "use", "crafts.senior-review.effort", "turbo"},
		{"models", "use", "agent.crafts.coder.effort", "high", "--layer", "project"},
		{"models", "use", "layer.defaults.agent.crafts.senior-review.effort", "high"},
		{"models", "use", "crafts.senior-review.effort", "high", "--layer", "repo"},
	} {
		if out, _, err := execute(t, args...); err == nil {
			t.Errorf("%v was written:\n%s", args, out)
		}
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}

func TestEnginesSetEffort(t *testing.T) {
	craftFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	out, _, err := execute(t, "engines", "set", "v8h", "--craft", "senior-review=claude-opus-4-1", "--effort", "senior-review=max", "--effort", "security-review=low")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	after := readFileString(t, path)
	for _, want := range []string{"v8h:", "model: claude-opus-4-1", "effort: max", "effort: low"} {
		if !strings.Contains(after, want) {
			t.Errorf("%q missing:\n%s", want, after)
		}
	}
	if _, _, err := execute(t, "engines", "set", "v8h", "--effort", "coder"); err == nil {
		t.Error("an effort with no craft was accepted")
	}
}

func TestCraftEffortWritesRefuseACodingAgentSession(t *testing.T) {
	craftFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	before := readFileString(t, path)
	t.Setenv("CLAUDECODE", "1")
	for _, args := range [][]string{
		{"models", "use", "crafts.senior-review.effort", "max"},
		{"engines", "set", "v8h", "--effort", "coder=max"},
	} {
		if out, _, err := execute(t, args...); err == nil {
			t.Errorf("%v ran in an agent session:\n%s", args, out)
		}
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}

func TestEnginesSetValidatesEffortBeforeTheWrite(t *testing.T) {
	path := enginesLocal(t, "")
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	if out, _, err := execute(t, "engines", "set", "v9", "--craft", "senior-review=vendor/model-b", "--effort", "senior-review=turbo"); err == nil {
		t.Errorf("a bad effort was accepted:\n%s", out)
	}
	if readFileString(t, path) != before {
		t.Error("the file changed before the effort was refused")
	}
	if out, _, err := execute(t, "engines", "set", "v9", "--craft", "senior-review=vendor/model-b", "--effort", "senior-review=max"); err != nil {
		t.Fatalf("the same write with a valid effort: %v\n%s", err, out)
	}
}

func TestCraftLsIgnoresARepositorysEffort(t *testing.T) {
	craftFixture(t)
	repo := "version: 1\nproject: aurora\ngit: { provider: github }\nagent:\n  crafts:\n    senior-review: {effort: max}\n"
	if err := os.WriteFile("fugaro.yaml", []byte(repo), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "models", "use", "crafts.senior-review.effort", "low"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r := craftEffortJSON(t)["senior-review"]; r.Effort != "low" || r.EffortFrom != "local" {
		t.Errorf("craft ls reads %+v, a run uses low from local", r)
	}
}
