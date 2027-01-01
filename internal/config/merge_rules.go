package config

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	maxMergeRules   = 50
	maxMergeRuleLen = 300
)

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
