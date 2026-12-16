package gitproxy

//fugaro:labels core

import (
	"slices"
	"testing"
)

// TestIdentityContextRepos: the field carries the claim's canonical names and
// nothing decides on it yet, so a listed repository is still another
// repository to Decide (a context repository handed in as the run's own would
// allow a push; B1 adds the read rules).
func TestIdentityContextRepos(t *testing.T) {
	id := runIdentity()
	id.ContextRepos = []string{otherRepo}
	if !slices.Equal(id.ContextRepos, []string{otherRepo}) {
		t.Fatalf("ContextRepos = %v", id.ContextRepos)
	}
	fetch := Request{Kind: KindFetch, Repo: otherRepo}
	if got := Decide(fetch, id, jobRepo, admittedBlock()); got.Allow || got.Reason != ReasonOtherRepository {
		t.Fatalf("a listed context repository was not refused as another repository: %+v", got)
	}
	push := Request{Kind: KindPush, Repo: otherRepo, UpdatesRead: true,
		Updates: []RefUpdate{{Old: oidA, New: oidB, Ref: "refs/heads/" + runBranch, HashLen: 40}}}
	if got := Decide(push, id, jobRepo, admittedBlock()); got.Allow {
		t.Fatalf("a push to a context repository was allowed: %+v", got)
	}
}
