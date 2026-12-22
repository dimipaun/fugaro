package runner

import (
	"context"
	"strings"
	"testing"
)

func TestBootstrapRefusesASluggedBranchTheServiceDoesNotMint(t *testing.T) {
	r := proxiedRun(t, pushIdentity(t), nil)
	fb := r.branchClaim()
	r.spec.RunBranch = fb + "--add-a-feature"
	err := r.refuseUnmintedRunBranch()
	if err == nil || !strings.Contains(err.Error(), "fugaro update") || len(err.Error()) > 200 {
		t.Fatalf("err = %v, want a short refusal naming fugaro update", err)
	}
	r.spec.RunBranch = fb
	if err := r.refuseUnmintedRunBranch(); err != nil {
		t.Errorf("a run branch the identity names was refused: %v", err)
	}
	r.spec.RunBranch = ""
	if err := r.refuseUnmintedRunBranch(); err != nil {
		t.Errorf("a task without run_branch was refused: %v", err)
	}
}

// Mutation (run, restored): drop refuseUnmintedRunBranch from startGit -- the
// run goes on to clone and this fails on err = nil.
func TestBootstrapGitSetupRefusesAnUnmintedRunBranch(t *testing.T) {
	r := proxiedRun(t, pushIdentity(t), nil)
	r.spec.RunBranch = r.branchClaim() + "--add-a-feature"
	t.Cleanup(r.closeForward)
	err := r.startGit(context.Background())
	if err == nil || !strings.Contains(err.Error(), "fugaro update") {
		t.Fatalf("err = %v, want the refusal naming fugaro update", err)
	}
}
