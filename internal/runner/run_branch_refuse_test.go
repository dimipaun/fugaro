package runner

import (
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
