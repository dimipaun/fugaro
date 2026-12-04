package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// seedNamedOtherRun stores a launched run of acme/other whose own account is
// token, on the repository's job: the state a named run is in without the
// launcher, which JX6 refuses for a per-repository job. It is what the named-run
// repeat and listing regressions below read — checkExecution and followExecution
// run before the launch's own job decision, so they judge a run that exists
// however it got there.
func seedNamedOtherRun(t *testing.T, f *cloudFixture, id, token string) {
	t.Helper()
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	exec := startRunExecution(f, gcp.JobName(otherSlug, "svc"), otherSlug, id)
	s := runstore.Open(b, otherSlug, id)
	spec := &task.Spec{Version: 1, RunID: id, Repo: "acme/other", Ref: "develop", Workflow: "svc", Task: "A task",
		RequestedBy: "someone@example.com", OAuthToken: token}
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, Execution: exec, LaunchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// TestRunTokenRepeatSameRunIDReportsAlreadyLaunched is review finding #1
// (named oauth tokens Task 6 follow-up round): a repeat of the same --run-id
// calls existingLaunch -> checkExecution, which inspects the execution's own
// slug and run, never the job — a named run's repeat must report
// "already-launched", never refuse its own execution. The run is seeded
// launched: JX6 refuses a named account's launch on a per-repository job, and
// this repeat path runs before that decision.
func TestRunTokenRepeatSameRunIDReportsAlreadyLaunched(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, claudeAccountsConfig)
	oauthCheckout(t, f, "")
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	// A named run's execution, seeded: JX6 refuses the launch itself on a
	// per-repository job, and the repeat path (checkExecution) is this test's
	// subject.
	const id = "20261012-100000-b1b1"
	seedNamedOtherRun(t, f, id, "acme-personal")
	args := []string{"run", "--run-id", id, "--token", "acme-personal", "--json", "A task"}

	out2, _, err := execute(t, args...)
	if err != nil {
		t.Fatalf("repeated --run-id: %v", err)
	}
	var res2 launchResult
	if err := json.Unmarshal([]byte(out2), &res2); err != nil || res2.Status != "already-launched" {
		t.Fatalf("repeat result = %s, %v, want already-launched", out2, err)
	}
	if len(f.run.Executions()) != 1 {
		t.Fatalf("%d executions, want exactly 1 (no second launch)", len(f.run.Executions()))
	}
}

// TestLsNamedRunIsPendingNotError is review finding #1's second named
// regression: ls (which calls checkExecution through followExecution) must not
// report a named run as StatusError ("not following its execution"). A named run
// with only a launch.json (no result.json yet) must show StatusPending, exactly
// as an unnamed run would at the same point.
func TestLsNamedRunIsPendingNotError(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	f.appendConfig(t, claudeAccountsConfig)
	oauthCheckout(t, f, "")
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	// A run minted inside ls's default --since window: a fixed date would
	// age out of that window and fail here by the calendar (#651). It is
	// seeded launched, not launched: JX6 refuses a named account's launch on a
	// per-repository job, and followExecution is this test's subject.
	id := recentRunID(t, time.Minute, "b2b2")
	seedNamedOtherRun(t, f, id, "acme-personal")
	got, errOut := lsJSON(t, "--repo", "acme/other")
	if len(got.Runs) != 1 {
		t.Fatalf("ls --repo acme/other: %d runs, want 1 (%s)", len(got.Runs), errOut)
	}
	if r := got.Runs[0]; r.Status != runview.StatusPending {
		t.Fatalf("row = %+v, want status %q (stderr %q)", r, runview.StatusPending, errOut)
	}
	if strings.Contains(errOut, "warning") || strings.Contains(errOut, "not following") {
		t.Fatalf("ls printed a warning for a healthy named run: %q", errOut)
	}
}

// writeOtherRecord stores rec as run id's result.json on otherSlug
// (acme/other): no runner runs in these tests, so a real launch's finalize
// record is written by hand, the same way followup_test.go's writeRecord
// does for appSlug.
func writeOtherRecord(t *testing.T, f *cloudFixture, id string, rec *runstore.Record) {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	if err := runstore.Open(b, otherSlug, id).WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
}

// TestFollowUpAfterRealNamedLaunch is review finding #1's third named
// regression: resolvePR refuses a follow-up outright when any run on the PR
// has StatusError ("run ... can't be read ..., so the PR's state is
// unknown"), which followExecution set for every named run before the fix.
// The earlier named-tokens follow-up tests (TestFollowUpInheritsOAuthToken
// and friends) seeded their root run unlaunched (no launch.json or
// execution), so they never exercised checkExecution/followExecution at all
// and missed this. Here the root run has a real launch.json and a live
// execution (like TestRunPRLaunchesFollowUp), so resolvePR must actually
// follow its execution to see it pushed successfully before the follow-up's
// own launch is decided.
func TestFollowUpAfterRealNamedLaunch(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	f.appendConfig(t, claudeAccountsConfig)
	oauthCheckout(t, f, "")
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)

	// Both are minted inside run --pr's followUpLookback (90d) window, which
	// resolvePR measures back from the wall clock: fixed dates would age out
	// of it and make the follow-up report "not a Fugaro PR" by the calendar
	// (#651). wallRunID, not recentRunID: this window is not a listing's, so
	// the id has to be minted from the clock the command reads. The root is
	// seeded launched: JX6 refuses a named account's launch on a per-repository
	// job, and resolvePR following the root's execution is this test's subject.
	rootID := wallRunID(t, 2*time.Minute, "c1c1")
	seedNamedOtherRun(t, f, rootID, "acme-personal")
	// resolvePR needs a run on the PR's branch that has pushed: give the root
	// run's record a pushed_head and the PR, as a real finalize would.
	c := runstore.NewCost(1, 0.5, runstore.BasisAPIList)
	rec := &runstore.Record{Version: 1, RunID: rootID, Repo: "acme/other", Workflow: "svc",
		Status: runstore.StatusFailed, Stage: "writeback", Outcome: runstore.OutcomeDraft,
		Branch: "fugaro/" + rootID, PushedHead: "1111111111111111111111111111111111111111", CostUSD: 1, Cost: &c,
		PR: &runstore.PRRef{Number: 7, URL: "https://github.com/acme/other/pull/7"}}
	writeOtherRecord(t, f, rootID, rec)

	fuID := wallRunID(t, time.Minute, "c2c2")
	_, _, err := execute(t, "run", "--repo", "acme/other", "--pr", "7", "--run-id", fuID, "--json", "more work")
	// resolvePR followed the root's execution (a "can't be read" error would
	// come before this), and then JX6 refuses the follow-up's named account on
	// the repository's job. The root's own execution is the only one: the
	// refusal starts nothing.
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro update") {
		t.Fatalf("err = %v, want the follow-up refused, naming `fugaro update`", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the seeded root's alone", n)
	}
	if got := otherSpec(t, f, fuID).OAuthToken; got != "acme-personal" {
		t.Fatalf("follow-up OAuthToken = %q, want acme-personal (inherited)", got)
	}
}
