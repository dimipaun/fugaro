package gitproxy

import "testing"

// TestResumeNoPRIdentityMayOpenItsPR: a resume of a pause with no pull request
// carries the paused run's branch as fb and no fpr, and it is the run that
// opens the pull request, so the create must pass on fb alone.
func TestResumeNoPRIdentityMayOpenItsPR(t *testing.T) {
	const inherited = "fugaro/20260927-080000-a000"
	id := Identity{Run: "20260927-110000-a001", Branch: inherited}
	create := func(branch string) []byte {
		return []byte(`{"title":"x","source":{"branch":{"name":"` + branch + `"}},"destination":{"branch":{"name":"main"}}}`)
	}
	if got := CheckPRWrite(PRFacts{Call: CallPRCreate}, create(inherited), id, jobRepo); !got.Allow {
		t.Fatalf("a create from the inherited branch = %+v, want it allowed", got)
	}
	if got := CheckPRWrite(PRFacts{Call: CallPRCreate}, create(runBranch), id, jobRepo); got.Allow || got.Reason != ReasonSourceMismatch {
		t.Fatalf("a create from another branch = %+v, want %q", got, ReasonSourceMismatch)
	}
	if got := CheckPRWrite(PRFacts{Call: CallPRCreate}, create(inherited), Identity{Run: id.Run}, jobRepo); got.Allow || got.Reason != ReasonNoRunBranch {
		t.Fatalf("a create with no fb = %+v, want %q", got, ReasonNoRunBranch)
	}
}
