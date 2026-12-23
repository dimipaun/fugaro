package projectpolicy

import (
	"strings"
	"testing"
)

// preChangeMatchRepo is MatchRepo as it shipped before project patterns,
// copied so that what an older reader does with one stays testable.
func preChangeMatchRepo(pattern, canonical string) bool {
	if pattern == "" || canonical == "" {
		return false
	}
	if pattern == "*" {
		return true
	}
	ps, cs := strings.Split(pattern, "/"), strings.Split(canonical, "/")
	if len(ps) != len(cs) {
		return false
	}
	for i := range ps {
		if !matchSeg(ps[i], cs[i]) {
			return false
		}
	}
	return true
}

// An older reader refuses what a project pattern admits, so no version bump (R6).
func TestPreChangeMatcherRefusesProjectPattern(t *testing.T) {
	for _, p := range []string{"bitbucket/acme/core/*", "bitbucket/acme/core/app", "bitbucket/acme/*/*"} {
		if preChangeMatchRepo(p, "bitbucket/acme/app") {
			t.Errorf("an older reader admits by %q", p)
		}
	}
}
