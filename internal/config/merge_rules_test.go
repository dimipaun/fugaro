package config

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestMergeRulesPutTheSharedFirst(t *testing.T) {
	c, ps := Parse([]byte(minimalYAML + "merge:\n  rules:\n    - Docs may merge.\n  tests: run\n  method: squash\n"))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	got := MergeRulesOf(c, []string{"Ask for auth changes."})
	if !slices.Equal(got.Rules, []string{"Ask for auth changes.", "Docs may merge."}) || !got.RunTests || got.Method != "squash" {
		t.Fatalf("MergeRulesOf = %+v", got)
	}
}

func TestMergeRulesNoneIsEmpty(t *testing.T) {
	c, ps := Parse([]byte(minimalYAML))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	for _, repo := range []*Config{c, nil} {
		if got := MergeRulesOf(repo, nil); len(got.Rules) != 0 || got.RunTests || got.Method != "merge" {
			t.Fatalf("MergeRulesOf = %+v", got)
		}
	}
	if got := MergeRulesOf(nil, []string{"a"}); !slices.Equal(got.Rules, []string{"a"}) {
		t.Fatalf("shared rules alone = %+v", got)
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
