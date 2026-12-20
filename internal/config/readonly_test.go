package config

import (
	"slices"
	"strings"
	"testing"
)

func TestReadonlyPathsParse(t *testing.T) {
	c, ps := Parse([]byte(minimalYAML + "readonly_paths:\n  - graphify-out/**\n  - docs/graph.json\n"))
	if len(ps) > 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := []string{"graphify-out/**", "docs/graph.json"}
	if !slices.Equal(c.ReadonlyPaths, want) {
		t.Fatalf("ReadonlyPaths = %v, want %v", c.ReadonlyPaths, want)
	}

	c, ps = Parse([]byte(minimalYAML))
	if len(ps) > 0 || c.ReadonlyPaths != nil {
		t.Fatalf("a file with no key: %v, %v", c.ReadonlyPaths, ps)
	}
}

func TestReadonlyPathsRejectsDotDot(t *testing.T) {
	for _, g := range []string{"../outside", "a/../../b", "/abs/path", "", "a/[b"} {
		_, ps := Parse([]byte(minimalYAML + "readonly_paths:\n  - '" + g + "'\n"))
		found := false
		for _, p := range ps {
			if strings.HasPrefix(p.Path, "readonly_paths[0]") {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: no readonly_paths[0] problem in %v", g, ps)
		}
	}
}

// The resolved config's hash must not move for a file that writes no key.
func TestReadonlyPathsAbsentKeepsHash(t *testing.T) {
	c, ps := Parse([]byte(minimalYAML))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	h1 := c.SHA256()
	c.ReadonlyPaths = []string{}
	h2 := c.SHA256()
	if h1 != h2 {
		t.Fatal("an empty readonly_paths moved the config hash")
	}
}
