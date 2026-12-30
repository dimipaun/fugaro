package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTestSelection(t *testing.T) {
	const head = "version: 1\nproject: example\ngcp_project: example-1a2b3c\ngit: {provider: github}\nworkflows:\n  web:\n    commands:\n      test: go test ./...\n"
	parse := func(extra string) (*Config, []Problem) {
		return Parse([]byte(head + extra))
	}
	c, err := parse("")
	if len(err) > 0 || c.Workflows["web"].TestSelection != nil {
		t.Fatalf("absent: %v, want off", err)
	}
	for extra, want := range map[string][2]time.Duration{
		"    test_selection: {final_budget: 5m}\n":                                           {5 * time.Minute, 5 * time.Minute},
		"    test_selection: {final_budget: 20m}\n":                                          {10 * time.Minute, 20 * time.Minute},
		"    test_selection: {}\n":                                                           {10 * time.Minute, 30 * time.Minute},
		"    test_selection: {loop_budget: 45m}\n":                                           {45 * time.Minute, 45 * time.Minute},
		"    test_selection: {loop_budget: 1m, final_budget: 2m, full_ci: {workflow: ci}}\n": {time.Minute, 2 * time.Minute},
	} {
		c, err := parse(extra)
		if len(err) > 0 {
			t.Errorf("%s: %v", extra, err)
			continue
		}
		s := c.Workflows["web"].TestSelection
		if s == nil || s.LoopBudget.Duration != want[0] || s.FinalBudget.Duration != want[1] {
			t.Errorf("%s: %+v, want %v", extra, s, want)
		}
	}
	for extra, want := range map[string]string{
		"    test_selection: {loop_budget: 0s}\n":                   "must be positive",
		"    test_selection: {loop_budget: 2m, final_budget: 1m}\n": "shorter than loop_budget",
		"    test_selection: {final_budget: 0s}\n":                  "final_budget: must be positive",
		"    test_selection: {budget: 5m}\n":                        "budget",
	} {
		if _, err := parse(extra); len(err) == 0 || !strings.Contains(fmt.Sprint(err), want) {
			t.Errorf("%s: %v, want %q", extra, err, want)
		}
	}
	sharded := strings.Replace(head, "version: 1", "version: 2", 1)
	sharded = strings.Replace(sharded, "      test: go test ./...\n", "      test:\n        - name: a\n          run: [go test ./a]\n", 1)
	if _, err := Parse([]byte(sharded)); len(err) > 0 {
		t.Fatalf("sharded without selection: %v", err)
	}
	if _, err := Parse([]byte(sharded + "    test_selection: {}\n")); len(err) == 0 || !strings.Contains(fmt.Sprint(err), "sharded") {
		t.Errorf("sharded with selection: %v", err)
	}
}

// The key is the repository's own: a project template may not turn it on.
func TestTestSelectionNotInTemplate(t *testing.T) {
	const layer = "version: 1\nproject: example\ngcp_project: example-1a2b3c\ntemplates:\n  p:\n    test_selection: {}\n"
	if _, ps := ParseProjectRepos([]byte(layer), ReposAnchor{Project: "example", GCPProject: "example-1a2b3c"}); len(ps) == 0 {
		t.Error("a template set test_selection")
	}
}
