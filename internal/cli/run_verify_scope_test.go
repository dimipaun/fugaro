package cli

//fugaro:labels run

// run_verify_scope_test.go is S1 (docs/test-level-selection/verify-scope.md):
// a launch scopes its verify with --verify-run and --verify-packages, stored
// in the task and handed to the run's own test command as FUGARO_VERIFY_RUN
// and FUGARO_VERIFY_PACKAGES.
//
// The task fields are an addition the runner decodes strictly, so a launch
// that sets them onto a job image older than the release that reads them is
// refused at launch with the image's release named, rather than writing a
// task.json that runner dies on at bootstrap (F5).

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// scopeImage is a job image whose runner reads the task's verify scope: the
// release that ships the fields, so a scoped launch passes the gate.
func scopeImage() string { return floorBase(verifyScopeSince) }

// olderScopeImage is a job image one release before the fields: its runner
// cannot read the task's verify scope, so a scoped launch is refused naming it.
// It is not releaseIdentity, which is this tree's own release — and the policy
// node's version moved to 13 in the same release the fields shipped, so this
// tree's release no longer predates them.
func olderScopeImage(t *testing.T) string {
	t.Helper()
	return floorBase(shiftRelease(t, verifyScopeSince, -1))
}

// TestRunVerifyScopeStoresBoth: the two flags are stored in the task and on
// the wire under the names the runner reads.
//
// Mutation (drop VerifyRun/VerifyPackages from buildAttemptSpec's spec
// literal): the task carries neither and this fails on its first assertion.
func TestRunVerifyScopeStoresBoth(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", scopeImage())
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
		"--verify-run", "^TestDoctor", "--verify-packages", "./internal/cli", "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	spec := readSpec(t, f, "20261018-120000-abcd")
	if spec.VerifyRun != "^TestDoctor" || spec.VerifyPackages != "./internal/cli" {
		t.Fatalf("task = %+v", spec)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(taskJSON(t, f, "20261018-120000-abcd")), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["verify_run"] != "^TestDoctor" || doc["verify_packages"] != "./internal/cli" {
		t.Fatalf("task.json = %v", doc)
	}
}

// TestRunVerifyScopeNeedsBothFlags: a -run filter applies to the packages it
// is given, so neither flag stands without the other; each refusal names the
// flag that is missing.
func TestRunVerifyScopeNeedsBothFlags(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", scopeImage())
	wantRefused(t, f, "--verify-packages", "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
		"--verify-run", "^TestDoctor", "Add a feature")
	wantRefused(t, f, "--verify-run", "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
		"--verify-packages", "./internal/cli", "Add a feature")
}

// TestRunVerifyScopeRefusesAnInvalidRegex: a regex the command cannot compile
// is refused at launch, naming the flag, rather than at the run's first
// verify after the container was paid for.
func TestRunVerifyScopeRefusesAnInvalidRegex(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", scopeImage())
	wantRefused(t, f, "--verify-run", "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
		"--verify-run", "[", "--verify-packages", "./internal/cli", "Add a feature")
}

// TestRunVerifyScopeRefusedOnOlderImage: a job image that predates the fields
// cannot read them (task.Parse decodes strictly), so the launch is refused
// with the image's release named and stores nothing.
func TestRunVerifyScopeRefusedOnOlderImage(t *testing.T) {
	f := newCloudFixture(t)
	older := olderScopeImage(t)
	writeBuildRecord(t, f, appSlug, "web", older) // one release before the fields
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
		"--verify-run", "^TestDoctor", "--verify-packages", "./internal/cli", "Add a feature")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if !strings.Contains(err.Error(), verifyScopeSince) || !strings.Contains(err.Error(), older) {
		t.Fatalf("refusal does not name the image's release and the release it needs: %v", err)
	}
	if !noTaskFor(t, f, appSlug, "20261018-120000-abcd") {
		t.Fatal("the refused launch stored a task")
	}
}

// TestRunVerifyScopeRefusedOnReviewJob: a review run reviews a pull request
// and runs no task of its own, so the scope would be a filter nothing reads;
// both flags are refused.
func TestRunVerifyScopeRefusedOnReviewJob(t *testing.T) {
	f := newCloudFixture(t)
	wantRefused(t, f, "review", "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
		"--recipe", "review-only", "--pr", "7", "--verify-run", "^TestDoctor", "--verify-packages", "./internal/cli")
}

// TestRunVerifyScopeFollowUpInherits: a follow-up keeps its chain's scope, and
// naming its own replaces it.
func TestRunVerifyScopeFollowUpInherits(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", scopeImage())
	root := firstRunSpec(rootID)
	root.VerifyRun, root.VerifyPackages = "^TestDoctor", "./internal/cli"
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	writeRecord(t, f, rootID, rec)

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	spec := readSpec(t, f, fuID)
	if spec.VerifyRun != "^TestDoctor" || spec.VerifyPackages != "./internal/cli" {
		t.Fatalf("follow-up = %+v, want the chain's scope", spec)
	}

	override := wallRunIDAt(0, "130000", "cafe")
	// The first follow-up is finished before the second launches: a run still
	// in flight on the PR is a chain a follow-up refuses to join (resolvePR),
	// and the second follow-up is about the scope, not that guard.
	fuRec := prRecord(fuID, "", 7, 1)
	fuRec.Branch, fuRec.StartedAt = "fugaro/"+rootID, time.Now().Add(-24*time.Hour)
	writeRecord(t, f, fuID, fuRec)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", override,
		"--verify-run", "^TestOther", "--verify-packages", "./internal/task", "also rename x"); err != nil {
		t.Fatal(err)
	}
	spec = readSpec(t, f, override)
	if spec.VerifyRun != "^TestOther" || spec.VerifyPackages != "./internal/task" {
		t.Fatalf("follow-up = %+v, want the flags' scope", spec)
	}
}
