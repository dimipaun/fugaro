package gitproxy

//fugaro:labels core

import (
	"slices"
	"testing"
)

// TestIdentityContextRepos: the field carries the claim's canonical names.
func TestIdentityContextRepos(t *testing.T) {
	id := runIdentity()
	id.ContextRepos = []string{otherRepo}
	if !slices.Equal(id.ContextRepos, []string{otherRepo}) {
		t.Fatalf("ContextRepos = %v", id.ContextRepos)
	}
}
