package cli

//fugaro:labels validate

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// XB6's two halves (release B, XB1, R2, D3298): validate refuses a lifted key,
// an empty rigor: block and a .fugaro/recipes/ folder where the checkout it
// reads is the default branch's own — with the fix C1's sentence carries and
// PR5's cleanup lines — and names the same three, as notes, on any other
// branch.
//
// Both tests read one world: a checkout of acme/other whose file writes two
// lifted model keys and whose .fugaro/recipes/ holds a file the project store
// already has a copy of, so the cleanup diff has a removal to offer. The
// default branch is the ref origin/HEAD names, which is what onDefaultBranch
// reads (defaultBranchRef), and the working branch is the one the checkout
// stands on.

// releaseBWorld is that world: the checkout, committed at the ref
// configSkewCheckout's file names and with origin/HEAD pointing at it, and the
// folder file whose project copy this returns.
func releaseBWorld(t *testing.T, f *cloudFixture) (dir, copyName string) {
	t.Helper()
	dir = configSkewCheckout(t, f, configSkewPins(configSkewHead)+configSkewWorkflow)
	// The checkout helper commits the file without the lifted keys (a launch
	// reads a file that decides no model); validate reads the working tree, which
	// has to write them.
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": anchoredText(configSkewPins(configSkewHead) + configSkewWorkflow)})
	// The checkout stands on the default branch, which is the ref origin/HEAD
	// names: the branch onDefaultBranch compares the current one with.
	testutil.Git(t, dir, "branch", "-M", "develop")
	testutil.Git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	testutil.WriteFiles(t, dir, map[string]string{".fugaro/recipes/team.yaml": cleanupTeam})
	copyName = recipe.CopyName("team", "github", "acme/other")
	if copyName == "" {
		t.Fatal("no copy name for github acme/other")
	}
	projectRecipesFixture(t, f, map[string]string{copyName: cleanupTeam})
	return dir, copyName
}

// liftedWhy is the sentence C1 holds for key, which every one of release B's
// refusals prints unchanged (contract-lift-keys.md (c)).
func liftedWhy(t *testing.T, key string) string {
	t.Helper()
	k, ok := liftedKeyAt(key)
	if !ok {
		t.Fatalf("%s is no lifted key", key)
	}
	return k.Why
}

// TestValidateRefusesOnTheDefaultBranch is XB6's red step: on the default
// branch the file is refused for every lifted key it writes, for the empty
// rigor: block, and for the recipes folder, and PR5's lines are the refusal's
// rather than an offer. Release A named the keys here and its own reads still
// pass, so what tells the two releases apart is the refusal.
func TestValidateRefusesOnTheDefaultBranch(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	dir, copyName := releaseBWorld(t, f)

	out, errOut, err := execute(t, "validate")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("validate on the default branch: exit %d (%v), out %q, stderr %q", ExitCode(err), err, out, errOut)
	}
	for _, key := range []string{"agent.model", "agent.models.background"} {
		why := liftedWhy(t, key)
		if !strings.Contains(out, why) {
			t.Errorf("the refusal does not carry %s's own sentence %q:\n%s", key, why, out)
		}
		if strings.Contains(errOut, why) {
			t.Errorf("%s is named as a note rather than refused:\n%s", key, errOut)
		}
	}
	// The folder: PR5's lines are the refusal now, so the copy and the removal
	// are problems and never notes (B16).
	for _, want := range []string{"is in the project store as " + copyName, "git rm -r .fugaro/recipes"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal does not carry %q:\n%s", want, out)
		}
		if strings.Contains(errOut, want) {
			t.Errorf("%q is offered as a note rather than refused:\n%s", want, errOut)
		}
	}
	// The third trigger: a rigor: key that leaves the repository nothing of its
	// own is refused where the lifted keys are, with rigor.default's own
	// sentence (C1 holds none for a block).
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": anchoredText(configSkewPins(configSkewHead) + "rigor: {}\n" + configSkewWorkflow)})
	out, errOut, err = execute(t, "validate")
	why := liftedWhy(t, "rigor.default")
	if ExitCode(err) != ExitUserError || !strings.Contains(out, why) || strings.Contains(errOut, why) {
		t.Fatalf("the empty rigor: block: exit %d (%v), out %q, stderr %q, want the refusal carrying %q", ExitCode(err), err, out, errOut, why)
	}
}

// TestValidateNamesOnAFeatureBranch is the other half of R2: every other ref
// keeps release A's behaviour exactly — the file resolves, and validate names
// the lifted keys, the empty rigor: block and the folder instead of refusing
// any of them. A branch under review may still write a key the project owns,
// and the run that resolves it never honours it.
func TestValidateNamesOnAFeatureBranch(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	dir, copyName := releaseBWorld(t, f)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")

	out, errOut, err := execute(t, "validate")
	if err != nil {
		t.Fatalf("validate on a feature branch refuses the file: %v, out %q, stderr %q", err, out, errOut)
	}
	for _, want := range []string{
		liftedWhy(t, "agent.model"),
		liftedWhy(t, "agent.models.background"),
		"is in the project store as " + copyName,
		"git rm -r .fugaro/recipes",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("the file is not named for %q:\n%s", want, errOut)
		}
		if strings.Contains(out, want) {
			t.Errorf("%q is refused on a branch, want a note:\n%s", want, out)
		}
	}
	// The empty rigor: block is no note either way: it is the repository's
	// opt-in until release B retires it (R2, XB3), and a branch keeps it
	// standing.
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": anchoredText(configSkewPins(configSkewHead) + "rigor: {}\n" + configSkewWorkflow)})
	if out, errOut, err := execute(t, "validate"); err != nil || strings.Contains(out+errOut, liftedWhy(t, "rigor.default")) {
		t.Fatalf("the empty rigor: block on a feature branch: %v, out %q, stderr %q", err, out, errOut)
	}
}
