package config

import (
	"fmt"
	"strings"
	"testing"
)

func TestKnownFailuresConfig(t *testing.T) {
	const head = "version: 1\nproject: example\ngcp_project: example-1a2b3c\ngit: {provider: github}\nworkflows:\n  web:\n    commands:\n      test: go test ./...\n"
	c, ps := Parse([]byte(head))
	if len(ps) > 0 || c.Workflows["web"].KnownFailures != nil {
		t.Fatalf("absent: %v, want off", ps)
	}
	for extra, want := range map[string]int{"": 10, ", max: 0": 0, ", max: 200": 200} {
		c, ps := Parse([]byte(head + "    known_failures: {workflow: ci.yml" + extra + "}\n"))
		if len(ps) > 0 {
			t.Errorf("%q: %v", extra, ps)
			continue
		}
		if k := c.Workflows["web"].KnownFailures; k == nil || k.Workflow != "ci.yml" || k.Max == nil || *k.Max != want {
			t.Errorf("%q: %+v, want max %d", extra, k, want)
		}
	}
	for extra, want := range map[string]string{
		"{}":                       "known_failures.workflow",
		"{workflow: ' '}":          "known_failures.workflow",
		"{workflow: ci, max: -1}":  "known_failures.max",
		"{workflow: ci, max: 201}": "known_failures.max",
		"{workflow: ci, limit: 5}": "limit",
	} {
		if _, ps := Parse([]byte(head + "    known_failures: " + extra + "\n")); len(ps) == 0 || !strings.Contains(fmt.Sprint(ps), want) {
			t.Errorf("%s: %v, want %q", extra, ps, want)
		}
	}
	// The key is the repository's own: a project template may not turn it on.
	const layer = "version: 1\nproject: example\ngcp_project: example-1a2b3c\ntemplates:\n  p:\n    known_failures: {workflow: ci}\n"
	if _, ps := ParseProjectRepos([]byte(layer), ReposAnchor{Project: "example", GCPProject: "example-1a2b3c"}); len(ps) == 0 {
		t.Error("a template set known_failures")
	}
}
