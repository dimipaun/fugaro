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
		{"models", "use", "crafts.coder.effort", "turbo"},
		{"models", "use", "agent.crafts.coder.effort", "high", "--layer", "project"},
		{"models", "use", "layer.defaults.agent.crafts.senior-review.effort", "high"},
		{"models", "use", "crafts.coder.effort", "high", "--layer", "repo"},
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
	out, _, err := execute(t, "engines", "set", "v8h", "--effort", "senior-review=max", "--effort", "security-review=low")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	after := readFileString(t, path)
	for _, want := range []string{"v8h:", "effort: max", "effort: low"} {
		if !strings.Contains(after, want) {
			t.Errorf("%q missing:\n%s", want, after)
		}
	}
	if _, _, err := execute(t, "engines", "set", "v8h", "--effort", "coder"); err == nil {
		t.Error("an effort with no craft was accepted")
	}
}
