package config

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestMergeRulesAreRead(t *testing.T) {
	c, ps := Parse([]byte(minimalYAML + "merge:\n  rules:\n    - Docs may merge.\n  tests: run\n  method: squash\n"))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if m := c.Merge; m == nil || !slices.Equal(m.Rules, []string{"Docs may merge."}) || m.Tests != "run" || m.Method != "squash" {
		t.Fatalf("merge = %+v", m)
	}
}

func TestMergeRulesRefusals(t *testing.T) {
	many := "merge:\n  rules:\n"
	for i := range 51 {
		many += "    - r" + strconv.Itoa(i) + "\n"
	}
	for body, path := range map[string]string{
		"merge:\n  tests: host\n":        "merge.tests",
		"merge:\n  method: ff\n":         "merge.method",
		"merge:\n  rules: []\n":          "merge.rules",
		many:                             "merge.rules",
		"merge:\n  rules: ['  ']\n":      "merge.rules[0]",
		"merge:\n  rules: [\"a\\nb\"]\n": "merge.rules[0]",
		"merge:\n  rules: ['" + strings.Repeat("é", 301) + "']\n": "merge.rules[0]",
	} {
		_, ps := Parse([]byte(minimalYAML + body))
		if !slices.ContainsFunc(ps, func(p Problem) bool { return p.Path == path }) {
			t.Errorf("%q: no %s problem in %v", body, path, ps)
		}
	}
	// 300 characters is within the limit, however many bytes they take.
	if _, ps := Parse([]byte(minimalYAML + "merge:\n  rules: ['" + strings.Repeat("é", 300) + "']\n")); len(ps) > 0 {
		t.Errorf("300 characters: %v", ps)
	}
}
