package config

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// The words merge.tests and merge.method take; each list's first is the default.
var (
	MergeTests   = []string{"ci", "run"}
	MergeMethods = []string{"merge", "squash", "rebase"}
)

const (
	maxMergeRules   = 50
	maxMergeRuleLen = 300
)

// Merge is a repository's merge: block, what the orchestrator may merge by.
type Merge struct {
	Rules  []string `yaml:"rules,omitempty" json:"rules,omitempty"`
	Tests  string   `yaml:"tests,omitempty" json:"tests,omitempty"`
	Method string   `yaml:"method,omitempty" json:"method,omitempty"`
}

// MergeRules is what one merge is judged and made by. No Rules: nothing merges.
type MergeRules struct {
	Rules    []string
	RunTests bool
	Method   string
}

// MergeRulesOf puts the shared rules before the repository's. repo may be nil,
// for a base branch with no fugaro.yaml.
func MergeRulesOf(repo *Config, shared []string) MergeRules {
	var m Merge
	if repo != nil && repo.Merge != nil {
		m = *repo.Merge
	}
	out := MergeRules{Rules: slices.Concat(shared, m.Rules), RunTests: m.Tests == "run", Method: m.Method}
	if out.Method == "" {
		out.Method = MergeMethods[0]
	}
	return out
}

// CheckMergeRules holds the list at key to the bounds every merge rule has; nil
// is no list.
func CheckMergeRules(key string, rules []string) []Problem {
	var ps []Problem
	add := func(path, format string, args ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
	}
	if rules != nil && (len(rules) == 0 || len(rules) > maxMergeRules) {
		add(key, "must hold 1 to %d rules; delete the key for none", maxMergeRules)
	}
	for i, r := range rules {
		path := fmt.Sprintf("%s[%d]", key, i)
		switch {
		case strings.TrimSpace(r) == "":
			add(path, "must not be empty")
		case strings.ContainsAny(r, "\n\r\u0085\u2028\u2029"):
			add(path, "must be one line")
		case utf8.RuneCountInString(r) > maxMergeRuleLen:
			add(path, "must be at most %d characters", maxMergeRuleLen)
		}
	}
	return ps
}

func validateMerge(m *Merge) []Problem {
	if m == nil {
		return nil
	}
	var ps []Problem
	add := func(path, format string, args ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
	}
	ps = CheckMergeRules("merge.rules", m.Rules)
	if m.Tests != "" && !slices.Contains(MergeTests, m.Tests) {
		add("merge.tests", "must be %s", strings.Join(MergeTests, " or "))
	}
	if m.Method != "" && !slices.Contains(MergeMethods, m.Method) {
		add("merge.method", "must be one of %s", strings.Join(MergeMethods, ", "))
	}
	return ps
}
