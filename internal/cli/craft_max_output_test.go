package cli

//fugaro:labels models

import (
	"os"
	"strings"
	"testing"
)

func TestSettingsSetCraftMaxOutput(t *testing.T) {
	craftFixture(t)
	out, _, err := execute(t, "settings", "set", "crafts.senior-review.max_output_tokens", "64000")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if after := readFileString(t, os.Getenv("FUGARO_CONFIG")); !strings.Contains(after, "max_output_tokens: 64000") {
		t.Errorf("not written:\n%s", after)
	}
}

func TestCraftLsShowsMaxOutput(t *testing.T) {
	craftFixture(t)
	if out, _, err := execute(t, "settings", "set", "crafts.coder.max_output_tokens", "64000"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rows := craftEffortJSON(t)
	if r := rows["coder"]; r.MaxOutput != 64000 || r.MaxOutputFrom != "local" {
		t.Errorf("coder = %+v", r)
	}
	if r := rows["review"]; r.MaxOutput != 64000 || r.MaxOutputFrom != "inherited from coder" {
		t.Errorf("review = %+v", r)
	}
	if r := rows["senior-review"]; r.MaxOutput != 0 || r.MaxOutputFrom != "" {
		t.Errorf("senior-review = %+v", r)
	}
	out, _, err := execute(t, "craft", "ls")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "MAX OUTPUT FROM") || !strings.Contains(craftLine(t, out, "coder"), "64000") {
		t.Errorf("no max output column:\n%s", out)
	}
}

func TestCraftLsIgnoresARepositoryMaxOutput(t *testing.T) {
	craftFixture(t)
	writeCraftLayer(t, craftLsLayer+"      merge-judge: {max_output_tokens: 2000}\n")
	repo := "version: 1\nproject: aurora\ngit: { provider: github }\nagent:\n  crafts:\n    senior-review: {max_output_tokens: 1000}\n"
	if err := os.WriteFile("fugaro.yaml", []byte(repo), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, r := range craftEffortJSON(t) {
		if r.MaxOutput != 0 || r.MaxOutputFrom != "" {
			t.Errorf("%s = %d from %q; a run reads neither file", name, r.MaxOutput, r.MaxOutputFrom)
		}
	}
}

func TestSettingsSetCraftMaxOutputRefusesAnAgentSession(t *testing.T) {
	craftFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	before := readFileString(t, path)
	t.Setenv("CLAUDECODE", "1")
	for _, args := range [][]string{
		{"settings", "set", "crafts.coder.max_output_tokens", "64000"},
		{"settings", "unset", "crafts.coder.max_output_tokens"},
	} {
		if out, _, err := execute(t, args...); err == nil {
			t.Errorf("%v ran in an agent session:\n%s", args, out)
		}
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}
