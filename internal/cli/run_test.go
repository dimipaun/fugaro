package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// appExecution is a full execution name of the fixture's web job.
func appExecution(short string) string {
	job := gcp.JobName(appSlug, "web")
	return backend.ExecID{GCPProject: "proj-1234", Region: "us-east5", Job: job, Name: job + "-" + short}.String()
}

func TestRunLaunches(t *testing.T) {
	f := newCloudFixture(t)
	var env map[string]string
	f.run.OnRun = func(c gcpfake.RunCall) { env = c.Env }
	out, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20260927-100000-abcd", "--batch", "tuesday", "--json", "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	var res launchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Status != "launched" || res.Branch != "fugaro/20260927-100000-abcd" {
		t.Fatalf("result = %+v (%s), %v", res, out, err)
	}
	if env["FUGARO_RUN"] != appSlug+"/20260927-100000-abcd" {
		t.Fatalf("FUGARO_RUN = %q", env["FUGARO_RUN"])
	}
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	s := runstore.Open(b, appSlug, "20260927-100000-abcd")
	spec, err := s.ReadTask(context.Background())
	if err != nil || spec.RequestedBy != "someone@example.com" || spec.Batch != "tuesday" || spec.Ref != "main" || spec.Workflow != "web" {
		t.Fatalf("task = %+v, %v", spec, err)
	}
	l, err := s.ReadLaunch(context.Background())
	if err != nil || l.Execution != res.Execution {
		t.Fatalf("launch = %+v, %v", l, err)
	}
	// launch.json holds the backend's canonical full name, never a short one.
	if id, ok := backend.ParseExecution(l.Execution); !ok || id.GCPProject != "proj-1234" || id.Job != gcp.JobName(appSlug, "web") || l.Job != id.Job {
		t.Fatalf("launch.json execution %q, job %q", l.Execution, l.Job)
	}
}

// TestRunTakesACheckoutPath: the language the flag's help promises -- a path
// inside a checkout is the repository its origin names -- for the headline
// launch. `--repo .` from a checkout of acme/app launches acme/app, and the
// stored task carries the owner/name, never the path. (The plain launch is
// resolved in resolveAttemptPlan rather than in runRun's own pass, which is
// the launch shape --pr and --review-run need; this is the end-to-end claim
// the flag's help and the plugin skill make.)
func TestRunTakesACheckoutPath(t *testing.T) {
	testutil.IsolateGit(t)
	f := newCloudFixture(t)
	t.Chdir(repoArgCheckout(t, filepath.Join(t.TempDir(), "app"), githubOrigin))
	out, _, err := execute(t, "run", "--repo", ".", "--ref", "main", "--run-id", "20260927-100000-abcd", "--json", "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	var res launchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Status != "launched" || res.Repo != "acme/app" {
		t.Fatalf("result = %+v (%s), %v", res, out, err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want one", n)
	}
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	spec, err := runstore.Open(b, appSlug, "20260927-100000-abcd").ReadTask(context.Background())
	if err != nil || spec.Repo != "acme/app" || spec.Task != "Add a feature" {
		t.Fatalf("task = %+v, %v", spec, err)
	}
}

func TestRunHumanOutput(t *testing.T) {
	newCloudFixture(t)
	out, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20260927-100000-abcd", "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	want := markDone + " launch " + task.ShortRun("20260927-100000-abcd") + "\n  branch fugaro/20260927-100000-abcd cut from main\n  logs https://"
	if !strings.HasPrefix(out, want) {
		t.Fatalf("output:\n%s\nwant prefix:\n%s", out, want)
	}
}

// TestLaunchTextNamesTheChainOnlyWhenThereIsOne: a launch that joins a chain
// says so (L7, D1056) — the run that began it, how many runs of it the link
// reached, the run just launched among them, and whether the figures are the
// budget database's — and a launch that begins one prints exactly what it
// always printed. The run's own chain is the run the line above already names,
// and printing it would be a chain of one: the shortening D1047 forbids
// wherever an id is read back as the chain's. A chain the read could not follow
// to the run that began it is named as well, with no id and no absence, because
// an absent line here is what a launch that began a chain prints. Every chain a
// launch reads is the budget database's (AB4, F7: a launch exists only on an
// installation that has one), so the marker is ENFORCED in every one of them —
// the UNENFORCED marker belongs to the reading of a chain no database can
// answer for, which `runs show` prints and no launch produces
// (TestRunsShowMarksAChainWithNoDatabaseUnenforced).
func TestLaunchTextNamesTheChainOnlyWhenThereIsOne(t *testing.T) {
	t.Run("a launch that joins a chain", func(t *testing.T) {
		f := chainRig(t)
		jsonChain(t, f)
		out, errOut, err := execute(t, "run", "--repo", limitsRepo, "--pr", "7", "--run-id", jsonFu, "A task")
		if err != nil {
			t.Fatalf("run --pr: %v (%s)", err, errOut)
		}
		want := "  chain " + jsonRoot + " (4 runs, ENFORCED)"
		if !strings.Contains(out, want) {
			t.Errorf("output:\n%s\nwant it to name the chain:\n%s", out, want)
		}
	})
	t.Run("a launch whose chain cannot be followed", func(t *testing.T) {
		f := newCloudFixture(t)
		jsonAgedChain(t, f)
		out, errOut, err := execute(t, "run", "--repo", limitsRepo, "--pr", "7", "--run-id", jsonFu, "A task")
		if err != nil {
			t.Fatalf("run --pr: %v (%s)", err, errOut)
		}
		want := "  chain unread: a link in it stops at a run the bucket no longer holds (ENFORCED)"
		if !strings.Contains(out, want) {
			t.Errorf("output:\n%s\nwant it to say the chain could not be followed:\n%s", out, want)
		}
	})
	t.Run("a launch that begins a chain", func(t *testing.T) {
		newCloudFixture(t)
		// The id is minted against the real clock: this test drives --pr
		// above, whose window the guard reads this id against, and a launch
		// that begins a chain is what it is whatever the date says.
		out, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", wallRunIDAt(0, "100000", "abcd"), "Add a feature")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "\n  chain ") {
			t.Errorf("a launch that begins a chain printed a chain of its own:\n%s", out)
		}
	})
}

func TestRunIdempotentRunID(t *testing.T) {
	f := newCloudFixture(t)
	args := []string{"run", "--repo", "acme/app", "--run-id", "20260927-100000-abcd", "--json", "Add a feature"}
	if _, _, err := execute(t, args...); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, args...)
	if err != nil || !strings.Contains(out, `"already-launched"`) {
		t.Fatalf("second run: %s, %v", out, err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
	_, _, err = execute(t, "run", "--repo", "acme/app", "--run-id", "20260927-100000-abcd", "A different task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "different task") {
		t.Fatalf("different task: %v", err)
	}
}

// TestRunConcurrentSameRunID is a smoke test on top of the deterministic
// race tests below: eight launches of one run ID start one execution.
func TestRunConcurrentSameRunID(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20260927-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := *spec
			_ = runstore.Open(env.bucket.Bucket, appSlug, s.RunID).CreateTask(context.Background(), &s)
			_, _ = launchRun(context.Background(), env, appSlug, &s, time.Now())
		}()
	}
	wg.Wait()
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions for one run ID, want 1", n)
	}
}

func setHooks(t *testing.T, before, takeover, after func()) {
	t.Helper()
	launchHooks.beforeClaim, launchHooks.beforeTakeover, launchHooks.afterClaim = before, takeover, after
	t.Cleanup(func() { launchHooks.beforeClaim, launchHooks.beforeTakeover, launchHooks.afterClaim = nil, nil, nil })
	shortWait(t)
}

// shortWait shrinks the loser's wait for launch.json. Tests that touch
// these package variables (or launchHooks) must not use t.Parallel.
func shortWait(t *testing.T) {
	t.Helper()
	w, p := claimWait, claimPoll
	claimWait, claimPoll = 100*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { claimWait, claimPoll = w, p })
}

func raceSpec(t *testing.T, env *cloudEnv) *task.Spec {
	t.Helper()
	spec := &task.Spec{Version: 1, RunID: "20260927-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	if err := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID).CreateTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	return spec
}

// The winner launches completely between the loser's first check and its
// Claim. The claim was never cleared, so the
// loser's Claim fails and it finds launch.json.
func TestLaunchWinnerFinishesBeforeLoserClaims(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	now := time.Now()
	var winner launchResult
	setHooks(t, func() {
		launchHooks.beforeClaim = nil // the winner runs without hooks
		var err error
		if winner, err = launchRun(context.Background(), env, appSlug, spec, now); err != nil {
			t.Errorf("winner: %v", err)
		}
	}, nil, nil)
	loser, err := launchRun(context.Background(), env, appSlug, spec, now)
	if err != nil || loser.Status != "already-launched" || winner.Status != "launched" || loser.Execution != winner.Execution {
		t.Fatalf("winner %+v, loser %+v, %v", winner, loser, err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

// Two CLIs find the same stale claim. The first to replace it launches;
// the other's generation-matched replace fails, and it reports the launch.
func TestLaunchStaleClaimTakeoverHasOneWinner(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	now := time.Now()
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	if ok, _, err := s.Claim(context.Background(), "dead-laptop/1/1", now.Add(-2*claimTTL)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	setHooks(t, nil, func() {
		launchHooks.beforeTakeover = nil
		if res, err := launchRun(context.Background(), env, appSlug, spec, now); err != nil || res.Status != "launched" {
			t.Errorf("first taker: %+v, %v", res, err)
		}
	}, nil)
	second, err := launchRun(context.Background(), env, appSlug, spec, now)
	if err != nil || second.Status != "already-launched" {
		t.Fatalf("second taker: %+v, %v", second, err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

// An earlier, now-stale holder launched and wrote launch.json just before
// our takeover: the re-check after taking the claim catches it.
func TestLaunchRechecksAfterTakingTheClaim(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	setHooks(t, nil, nil, func() {
		_ = s.WriteLaunch(context.Background(), &runstore.Launch{Version: 1, RunID: spec.RunID, Execution: appExecution("late")})
	})
	res, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
	if err != nil || res.Status != "already-launched" || len(f.run.Executions()) != 0 {
		t.Fatalf("res = %+v, err = %v, executions %v", res, err, f.run.Executions())
	}
}

// The same re-check catches a runner's result.json that appeared while we
// took a stale claim over (the earlier holder's launch.json write failed).
func TestLaunchRechecksRecordAfterTakeover(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	now := time.Now()
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	if ok, _, _ := s.Claim(context.Background(), "dead-laptop/1/1", now.Add(-2*claimTTL)); !ok {
		t.Fatal("seed claim")
	}
	setHooks(t, nil, nil, func() {
		_ = s.WriteRecord(context.Background(), &runstore.Record{Version: 1, RunID: spec.RunID, Execution: appExecution("slow"), Status: runstore.StatusRunning})
	})
	res, err := launchRun(context.Background(), env, appSlug, spec, now)
	if err != nil || res.Status != "already-launched" || res.Execution != appExecution("slow") || len(f.run.Executions()) != 0 {
		t.Fatalf("res = %+v, err = %v, executions %v", res, err, f.run.Executions())
	}
}

// After we judge the claim stale, another CLI replaces it with a fresh
// one. Our takeover must fail on the generation it read, and nobody may
// launch while the fresh holder is (supposedly) launching.
func TestLaunchStaleJudgementRacesAFreshClaim(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	now := time.Now()
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	if ok, _, _ := s.Claim(context.Background(), "dead-laptop/1/1", now.Add(-2*claimTTL)); !ok {
		t.Fatal("seed claim")
	}
	setHooks(t, nil, func() {
		fresh, _ := json.Marshal(runstore.Claim{Holder: "other-laptop/2/2", At: now})
		if err := env.bucket.WriteAll(context.Background(), s.ClaimKey(), fresh, nil); err != nil {
			t.Fatal(err)
		}
	}, nil)
	_, err := launchRun(context.Background(), env, appSlug, spec, now)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "in flight") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want 0", n)
	}
}

// The takeover race itself: Claim's own read saw a stale claim, but before our
// generation-carrying read another CLI replaced it with a fresh one. The
// staleness judgement must come from that read, so we wait, and nobody
// launches while the fresh holder is (supposedly) launching.
func TestLaunchStaleClaimTurnsFreshBeforeTheRead(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	now := time.Now()
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	if ok, _, _ := s.Claim(context.Background(), "dead-laptop/1/1", now.Add(-2*claimTTL)); !ok {
		t.Fatal("seed claim")
	}
	shortWait(t)
	launchHooks.beforeRead = func() {
		fresh, _ := json.Marshal(runstore.Claim{Holder: "other-laptop/2/2", At: now})
		_ = env.bucket.WriteAll(context.Background(), s.ClaimKey(), fresh, nil)
	}
	t.Cleanup(func() { launchHooks.beforeRead = nil })
	_, err := launchRun(context.Background(), env, appSlug, spec, now)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "in flight") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want 0", n)
	}
}

// A claim released between our Claim and our read counts as absent,
// and we take it.
func TestLaunchClaimReleasedBeforeTheRead(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	shortWait(t)
	calls := 0
	launchHooks.beforeRead = func() {
		if calls++; calls == 1 {
			_ = env.bucket.Delete(context.Background(), s.ClaimKey()) // the holder's launch was rejected; it released
		}
	}
	t.Cleanup(func() { launchHooks.beforeRead = nil })
	if ok, _, _ := s.Claim(context.Background(), "rejected/1/1", time.Now()); !ok {
		t.Fatal("seed claim")
	}
	res, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
	if err != nil || res.Status != "launched" || len(f.run.Executions()) != 1 {
		t.Fatalf("res = %+v, err = %v, executions %v", res, err, f.run.Executions())
	}
}

// A loser that finds a fresh claim waits for the winner's launch.json
// and reports it, exit 0.
func TestLaunchLoserReportsWinnersLaunch(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	shortWait(t)
	claimWait = 2 * time.Second
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	_, _, _ = s.Claim(context.Background(), "winner/1/1", time.Now())
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = s.WriteLaunch(context.Background(), &runstore.Launch{Version: 1, RunID: spec.RunID, Execution: appExecution("w")})
	}()
	res, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
	if err != nil || res.Status != "already-launched" || !strings.HasSuffix(res.Execution, "-w") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestLaunchRejectedReleasesOurClaim(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	// A 404 from :run is definitive (ErrNotFound + ErrRejected), which is what
	// this test is about. A repository job that is not deployed is now refused
	// before the claim (AS8), so the refusal is injected on the deployed job.
	f.run.FailRunWith = 404
	_, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
	if ExitCode(err) != ExitRemoteError || !errors.Is(err, backend.ErrRejected) || !errors.Is(err, backend.ErrNotFound) || !strings.Contains(err.Error(), "nothing started") ||
		!strings.Contains(err.Error(), "fugaro run --retry "+appSlug+"/"+spec.RunID) {
		t.Fatalf("err = %v", err)
	}
	f.run.FailRunWith = 0
	if res, err := launchRun(context.Background(), env, appSlug, spec, time.Now()); err != nil || res.Status != "launched" {
		t.Fatalf("retry right after a rejected launch: %+v, %v", res, err)
	}
}

// An ambiguous error (5xx, timeout) may have started an execution, so
// the claim stays and an immediate retry is refused.
func TestLaunchAmbiguousFailureKeepsTheClaim(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	shortWait(t)
	f.run.FailRunWith = 503
	if _, err := launchRun(context.Background(), env, appSlug, spec, time.Now()); ExitCode(err) != ExitRemoteError || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("err = %v", err)
	}
	f.run.FailRunWith = 0
	if _, err := launchRun(context.Background(), env, appSlug, spec, time.Now()); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "in flight") {
		t.Fatalf("immediate retry after an ambiguous failure: %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions", n)
	}
}

// :run succeeded but its metadata can't be read. The
// execution exists, so this is ambiguous too, and the claim stays.
func TestLaunchUnreadableMetadataKeepsTheClaim(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	shortWait(t)
	f.run.BadRunMetadata = true
	if _, err := launchRun(context.Background(), env, appSlug, spec, time.Now()); ExitCode(err) != ExitRemoteError {
		t.Fatalf("err = %v", err)
	}
	f.run.BadRunMetadata = false
	if _, err := launchRun(context.Background(), env, appSlug, spec, time.Now()); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "in flight") {
		t.Fatalf("immediate retry: %v", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the 1 the first call started", n)
	}
}

// releaseClaim deletes only the claim it holds, so a refused launcher
// never removes another CLI's fresh claim.
func TestReleaseClaimLeavesAForeignClaim(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	if ok, _, _ := s.Claim(context.Background(), "someone-else/9/9", time.Now()); !ok {
		t.Fatal("seed claim")
	}
	releaseClaim(context.Background(), env, s, "me/1/1")
	if ok, _ := env.bucket.Exists(context.Background(), s.ClaimKey()); !ok {
		t.Fatal("releaseClaim deleted a claim it doesn't hold")
	}
	releaseClaim(context.Background(), env, s, "someone-else/9/9")
	if ok, _ := env.bucket.Exists(context.Background(), s.ClaimKey()); ok {
		t.Fatal("releaseClaim left its own claim")
	}
}

func TestRetryBackfillsLaunchFromRecord(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	ctx := context.Background()
	spec := raceSpec(t, env)
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	// The CLI died after jobs.run: no launch.json, but the runner already
	// wrote result.json, with the name exactly as fugaro exec builds it from
	// Cloud Run's environment.
	job := gcp.JobName(appSlug, "web")
	recorded, err := backend.CloudRunCodec().FromEnv(func(k string) string {
		return map[string]string{"CLOUD_RUN_EXECUTION": job + "-x7k2p", "CLOUD_RUN_JOB": job, "FUGARO_GCP_PROJECT": "proj-1234", "FUGARO_PROJECT": "aurora", "FUGARO_REGION": "us-east5"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.WriteRecord(ctx, &runstore.Record{Version: 1, RunID: spec.RunID, Execution: recorded, Status: runstore.StatusRunning, Stage: "implement", Outcome: runstore.OutcomeNone})
	res, err := launchRun(ctx, env, appSlug, spec, time.Now())
	if err != nil || res.Status != "already-launched" || len(f.run.Executions()) != 0 {
		t.Fatalf("res = %+v, err = %v, executions = %v", res, err, f.run.Executions())
	}
	l, err := s.ReadLaunch(ctx)
	if err != nil || l.Execution != recorded || l.Job != job {
		t.Fatalf("backfilled launch = %+v, %v", l, err)
	}
	// The backfilled name works against the backend: diagnose, cancel and logs rely on that.
	if _, err := env.be.Execution(ctx, l.Execution); err != nil && !errors.Is(err, backend.ErrNotFound) {
		t.Fatalf("the backend rejects the recorded name: %v", err)
	}
}

func TestRetryRefusesFreshClaim(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	ctx := context.Background()
	spec := &task.Spec{Version: 1, RunID: "20260927-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	_ = s.CreateTask(ctx, spec)
	shortWait(t)
	now := time.Now()
	_, _, _ = s.Claim(ctx, "other-laptop/1", now.Add(-time.Minute))
	if _, err := launchRun(ctx, env, appSlug, spec, now); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "in flight") {
		t.Fatalf("fresh claim: %v", err)
	}
	if _, err := launchRun(ctx, env, appSlug, spec, now.Add(claimTTL)); err != nil || len(f.run.Executions()) != 1 {
		t.Fatalf("stale claim: %v, %d executions", err, len(f.run.Executions()))
	}
}

// A retry of a stored task that never started still launches: the check above
// the launch answers "already-launched" only for a run that started, and this
// is the case that must keep going through.
//
// Mutation (make the already-started check unconditional, or refuse every
// --retry): the launch below never happens and this test fails.
func TestRunRetryUnlaunched(t *testing.T) {
	f := newCloudFixture(t)
	t.Chdir(t.TempDir())
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	spec := &task.Spec{Version: 1, RunID: "20260927-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	_ = runstore.Open(b, appSlug, spec.RunID).CreateTask(ctx, spec)
	if _, _, err := execute(t, "run", "--retry", "20260927-100000-abcd"); err != nil {
		t.Fatal(err)
	}
	if len(f.run.Executions()) != 1 {
		t.Fatal("--retry did not launch")
	}
	_ = runstore.Open(b, appSlug, "20260927-100000-ffff").CreateTask(ctx, &task.Spec{Version: 1, RunID: "20260927-100000-ffff", Repo: "acme/app", Ref: "main", Task: "y"})
	_ = runstore.Open(b, appSlug, "20260927-100000-ffff").RequestCancel(ctx)
	if _, _, err := execute(t, "run", "--retry", "20260927-100000-ffff"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("retry of a cancelled run: %v", err)
	}
}

// A --retry that finds its run already started starts nothing and says so: the
// command exits non-zero with "nothing launched" and the way on its own record
// supports named, where it used to print "launched already", cut the branch
// line and exit 0 — which a caller read as a launch that went, and lost an
// overnight session to a run that never started.
//
// Mutation (drop the o.retry != "" && res.Status == "already-launched" check
// from runRun): all three retries below exit 0 and this test fails.
func TestRunRetryRefusesAStartedRun(t *testing.T) {
	f := newCloudFixture(t)
	t.Chdir(t.TempDir())
	// Minted from the wall clock the retry's own window is measured back from
	// (runid_test.go's guard): a --retry of a stored task reads its window
	// through recheckFollowUp, which reads time.Now() itself.
	id := wallRunIDAt(1, "100000", "abcd")
	exec := seedSpec(t, f, firstRunSpec(id), true)
	writeRecord(t, f, id, prRecord(id, exec, 7, 1))

	_, errOut, err := execute(t, "run", "--retry", id)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "nothing launched") {
		t.Fatalf("run --retry = %q, %v; want a non-zero refusal that says nothing launched", errOut, err)
	}
	// The pull request the run left is the way its chain is continued, so the
	// refusal names it and its number rather than a --retry of a spent run ID.
	if !strings.Contains(err.Error(), "fugaro run --pr 7") {
		t.Fatalf("the refusal does not name the pull request the run left: %v", err)
	}

	// The document carries the same refusal as an error object under its stable
	// code, and every field the reply always had keeps its name and meaning.
	var doc struct {
		Status string `json:"status"`
		RunID  string `json:"run_id"`
		Error  struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	jsOut, _, err := execute(t, "run", "--retry", id, "--json")
	if ExitCode(err) != ExitUserError || json.Unmarshal([]byte(jsOut), &doc) != nil {
		t.Fatalf("run --retry --json = %q, %v", jsOut, err)
	}
	if doc.Status != "already-launched" || doc.RunID != id {
		t.Fatalf("the document's launch fields changed: %+v", doc)
	}
	if doc.Error.Code != retryAlreadyStarted || !strings.HasPrefix(doc.Error.Message, "nothing launched") {
		t.Fatalf("error object = %+v, want the refusal under the %s code", doc.Error, retryAlreadyStarted)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want only the one the fixture seeded: a refused retry starts nothing", n)
	}

	// A run that left no pull request says so, and names a new run as the only
	// way on: nothing the CLI takes continues a run that opened nothing.
	plain := wallRunIDAt(1, "110000", "ffff")
	seedRun(t, f, plain, "", "someone@example.com", false)
	writeRecord(t, f, plain, &runstore.Record{Version: 1, RunID: plain, Status: runstore.StatusSucceeded, Stage: "writeback"})
	_, _, err = execute(t, "run", "--retry", plain)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "nothing launched") || !strings.Contains(err.Error(), "left no pull request") {
		t.Fatalf("retry of a run with no pull request: %v", err)
	}

	// A run whose record says it has not ended is still going, and the retry
	// says so instead of past-tensing what the run has not done yet: the
	// ambiguous-launch message is what sends callers here, and "a new run"
	// would be a second container for the task the first one is working on.
	// Mutation (drop the !rec.Status.Terminal() case from retryStartedRefusal):
	// this retry advises a new run and the two assertions below fail.
	live := wallRunIDAt(1, "120000", "eeee")
	liveExec := seedSpec(t, f, firstRunSpec(live), true)
	writeRecord(t, f, live, &runstore.Record{Version: 1, RunID: live, Repo: "acme/app", Workflow: "web",
		Execution: liveExec, Status: runstore.StatusRunning, Stage: "implement"})
	_, _, err = execute(t, "run", "--retry", live)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "still going") {
		t.Fatalf("retry of a run still going: %v", err)
	}
	if !strings.Contains(err.Error(), "fugaro diagnose "+task.ShortRun(live)) {
		t.Fatalf("the refusal does not point at the run's own state: %v", err)
	}
	if strings.Contains(err.Error(), "a new run") {
		t.Fatalf("the refusal sends the caller to a new run while the run it names is still going: %v", err)
	}
}

func TestRunRetryResolvesAMissingWorkflow(t *testing.T) {
	f := newCloudFixture(t)
	t.Chdir(t.TempDir())
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	_ = runstore.Open(b, appSlug, "20260927-100000-ffff").CreateTask(ctx, &task.Spec{Version: 1, RunID: "20260927-100000-ffff", Repo: "acme/app", Ref: "main", Task: "y"})
	if _, _, err := execute(t, "run", "--retry", appSlug+"/20260927-100000-ffff"); err != nil {
		t.Fatal(err)
	}
	if len(f.run.Executions()) != 1 {
		t.Fatal("--retry did not launch the local config's workflow")
	}
}

func TestRunRetryErrors(t *testing.T) {
	newCloudFixture(t)
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "--retry", "20260927-100000-abcd", "--repo", "acme/app"}, "--retry"},
		{[]string{"run", "--retry", "20260927-100000-abcd", "some text"}, "--retry"},
		{[]string{"run", "--retry", "20260927-100000-abcd"}, "no run"},
		{[]string{"run", "--retry", "not-a-run"}, "run ID"},
	} {
		if _, _, err := execute(t, tc.args...); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v", tc.args, err)
		}
	}
}

func TestRunMaxParallel(t *testing.T) {
	newCloudFixture(t) // max_parallel: 2
	for i, id := range []string{"20260927-100000-aaaa", "20260927-100000-bbbb"} {
		if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "task"); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20260927-100000-cccc", "task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "max_parallel") {
		t.Fatalf("third run: %v", err)
	}
	// A repeat of a launched run ID is not a new run: the check is skipped.
	if out, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20260927-100000-aaaa", "--json", "task"); err != nil || !strings.Contains(out, "already-launched") {
		t.Fatalf("repeat at max_parallel: %s, %v", out, err)
	}
}

func TestRunNeedsExactlyOneTaskSource(t *testing.T) {
	newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app"); ExitCode(err) != ExitUserError {
		t.Fatalf("no task: %v", err)
	}
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--task-file", "-", "text too"); ExitCode(err) != ExitUserError {
		t.Fatalf("two task sources: %v", err)
	}
	if _, _, err := executeStdin(t, "  \n", "run", "--repo", "acme/app", "--task-file", "-"); ExitCode(err) != ExitUserError {
		t.Fatalf("empty task: %v", err)
	}
}

func TestRunTaskFromStdin(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := executeStdin(t, "Fix the bug\n", "run", "--repo", "acme/app", "--run-id", "20260927-100000-abcd", "--task-file", "-"); err != nil {
		t.Fatal(err)
	}
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	spec, err := runstore.Open(b, appSlug, "20260927-100000-abcd").ReadTask(context.Background())
	if err != nil || strings.TrimSpace(spec.Task) != "Fix the bug" {
		t.Fatalf("task = %+v, %v", spec, err)
	}
}

// Without --repo, --workflow and --ref, a checkout whose origin is the repo
// supplies all three, from its origin and fugaro.yaml.
func TestRunResolvesFromTheCheckout(t *testing.T) {
	f := newCloudFixture(t)
	testutil.IsolateGit(t)
	f.run.AddJob(gcp.JobName(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	yaml := "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nworkflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releaseIdentity)
	if _, _, err := execute(t, "run", "--run-id", "20260927-100000-abcd", "A task"); err != nil {
		t.Fatal(err)
	}
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	spec, err := runstore.Open(b, mustSlug("github", "acme/other"), "20260927-100000-abcd").ReadTask(context.Background())
	if err != nil || spec.Repo != "acme/other" || spec.Workflow != "svc" || spec.Ref != "develop" {
		t.Fatalf("task = %+v, %v", spec, err)
	}
	// Another repo's run doesn't read this checkout's fugaro.yaml.
	if _, _, err := execute(t, "run", "--repo", "acme/third", "A task"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "git provider") {
		t.Fatalf("unknown repo: %v", err)
	}
	f.appendConfig(t, "  acme/two: { provider: github, workflows: [a, b] }\n")
	if _, _, err := execute(t, "run", "--repo", "acme/two", "A task"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--workflow") {
		t.Fatalf("two workflows: %v", err)
	}
}

// A plain repeat of --run-id must not launch a run that was cancelled
// before it launched, any more than --retry may.
func TestLaunchRefusesACancelledRun(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	_ = runstore.Open(env.bucket.Bucket, appSlug, spec.RunID).RequestCancel(context.Background())
	if _, err := launchRun(context.Background(), env, appSlug, spec, time.Now()); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want 0", n)
	}
}

func TestRunRefusesACancelledRunID(t *testing.T) {
	f := newCloudFixture(t)
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	spec := &task.Spec{Version: 1, RunID: "20260927-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature", RequestedBy: "someone@example.com"}
	s := runstore.Open(b, appSlug, spec.RunID)
	_ = s.CreateTask(context.Background(), spec)
	_ = s.RequestCancel(context.Background())
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", spec.RunID, "Add a feature"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want 0", n)
	}
}

// A loser waiting on a claim whose holder was refused (and released it)
// claims at once instead of waiting out claimWait and claimTTL.
func TestLaunchLoserRetriesAReleasedClaim(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	spec := raceSpec(t, env)
	shortWait(t)
	claimWait = 5 * time.Second
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	if ok, _, _ := s.Claim(context.Background(), "refused/1/1", time.Now()); !ok {
		t.Fatal("seed claim")
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = env.bucket.Delete(context.Background(), s.ClaimKey())
	}()
	start := time.Now()
	res, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
	if err != nil || res.Status != "launched" || len(f.run.Executions()) != 1 {
		t.Fatalf("res = %+v, err = %v, executions %v", res, err, f.run.Executions())
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("took %s: waited out claimWait", d)
	}
}

// On GCS the takeover matches the generation it read, not the content: a
// stale claim rewritten with the same bytes (a new generation) between our
// read and our replace is not ours to take (the path production uses).
func TestLaunchStaleTakeoverOnGCSMatchesGeneration(t *testing.T) {
	t.Run("takeover", func(t *testing.T) {
		f := newCloudFixture(t)
		env := gcsEnv(t, f)
		spec := raceSpec(t, env)
		now := time.Now()
		s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
		if ok, _, err := s.Claim(context.Background(), "dead-laptop/1/1", now.Add(-2*claimTTL)); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if res, err := launchRun(context.Background(), env, appSlug, spec, now); err != nil || res.Status != "launched" || len(f.run.Executions()) != 1 {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})
	t.Run("same bytes, new generation", func(t *testing.T) {
		f := newCloudFixture(t)
		env := gcsEnv(t, f)
		spec := raceSpec(t, env)
		now := time.Now()
		s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
		if ok, _, err := s.Claim(context.Background(), "dead-laptop/1/1", now.Add(-2*claimTTL)); !ok || err != nil {
			t.Fatal(ok, err)
		}
		setHooks(t, nil, func() {
			data, _, err := env.bucket.Read(context.Background(), s.ClaimKey())
			if err != nil {
				t.Fatal(err)
			}
			if err := env.bucket.WriteAll(context.Background(), s.ClaimKey(), data, nil); err != nil {
				t.Fatal(err)
			}
		}, nil)
		if _, err := launchRun(context.Background(), env, appSlug, spec, now); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "in flight") {
			t.Fatalf("err = %v", err)
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Fatalf("%d executions, want 0", n)
		}
	})
}

// --retry of a run that did launch refuses with nothing launched and the read
// that says where it stands, and starts nothing: the exit is non-zero, so a
// caller cannot read it as a launch that went. This run's record cannot be read
// at all (nothing wrote one), which is the one answer this refusal withholds a
// way on from: it points at the run's own state instead of guessing whether it
// is still going.
func TestRunRetryOfALaunchedRunHints(t *testing.T) {
	f := newCloudFixture(t)
	t.Chdir(t.TempDir())
	const id = "20260927-100000-abcd"
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "Add a feature"); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := execute(t, "run", "--retry", id)
	if ExitCode(err) != ExitUserError || !strings.Contains(out+errOut, "nothing launched") ||
		!strings.Contains(out+errOut, "fugaro diagnose "+task.ShortRun(id)) {
		t.Fatalf("out %q, stderr %q, err %v", out, errOut, err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the 1 the first launch started", n)
	}
}

// The local config and the checkout's fugaro.yaml must agree on the
// provider: the slug, and so the run's whole storage prefix, depends on it.
func TestRunProviderMismatch(t *testing.T) {
	newCloudFixture(t)
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@bitbucket.org:acme/app.git")
	yaml := "version: 1\nproject: aurora\ngit: { provider: bitbucket }\nworkflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if _, _, err := execute(t, "run", "--run-id", "20260927-100000-abcd", "A task"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "agree") {
		t.Fatalf("err = %v", err)
	}
}

// timeoutCheckout makes the working directory a checkout of acme/other whose
// only workflow has a 5m finalize reserve.
func timeoutCheckout(t *testing.T, f *cloudFixture) {
	t.Helper()
	testutil.IsolateGit(t)
	f.run.AddJob(gcp.JobName(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
	// A job image the seal's gate can read: a launch from this checkout mints
	// like every other one (AB4, F7).
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releaseIdentity)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	yaml := "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nworkflows:\n  svc:\n    commands: { build: sh build.sh, test: sh test.sh }\n    timeouts: { total: 2h, finalize_reserve: 5m }\n"
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
}

func TestRunTotalTimeoutFlag(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20260927-100000-abcd", "--total-timeout", "45m", "A task"); err != nil {
		t.Fatal(err)
	}
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	spec, err := runstore.Open(b, appSlug, "20260927-100000-abcd").ReadTask(context.Background())
	if err != nil || spec.Overrides.TotalTimeout != "45m0s" {
		t.Fatalf("task = %+v, %v", spec, err)
	}
	if got := f.run.RunRequests(); len(got) != 1 || got[0].Timeout != "2820s" {
		t.Fatalf("requests = %+v, want timeout 2820s", got)
	}
}

func TestRunTotalTimeoutValidation(t *testing.T) {
	f := newCloudFixture(t)
	timeoutCheckout(t, f)
	for _, tc := range []struct{ in, want string }{
		{"0", "greater than 0"},
		{"-1m", "greater than 0"},
		{"25h", "24h"},
		{"abc", "duration"},
		{"2m", "finalize_reserve"},
		{"5m", "finalize_reserve"},
	} {
		_, _, err := execute(t, "run", "--total-timeout", tc.in, "A task")
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("--total-timeout %s: %v", tc.in, err)
		}
	}
	if n := len(f.run.RunRequests()); n != 0 {
		t.Fatalf("%d launches after refused timeouts", n)
	}
	if _, _, err := execute(t, "run", "--total-timeout", "10m", "A task"); err != nil {
		t.Fatalf("10m against a 5m reserve: %v", err)
	}
}

func TestRetryKeepsTimeoutOverride(t *testing.T) {
	f := newCloudFixture(t)
	f.run.FailRunWith = 400
	const id = "20260927-100000-abcd"
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "--total-timeout", "45m", "A task"); !errors.Is(err, backend.ErrRejected) {
		t.Fatalf("first launch: %v", err)
	}
	f.run.FailRunWith = 0
	if _, _, err := execute(t, "run", "--retry", id); err != nil {
		t.Fatal(err)
	}
	got := f.run.RunRequests()
	if len(got) != 2 || got[0].Timeout != "2820s" || got[1].Timeout != "2820s" {
		t.Fatalf("requests = %+v, want timeout 2820s twice", got)
	}
}

func TestRetryRefusesTotalTimeout(t *testing.T) {
	newCloudFixture(t)
	t.Chdir(t.TempDir())
	_, _, err := execute(t, "run", "--retry", "20260927-100000-abcd", "--total-timeout", "45m")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--total-timeout") {
		t.Fatalf("err = %v", err)
	}
}

// TestAnArtifactLaunchRefusesACapSetThatCannotFitMemory is the launch's arm
// of TestOutputCapsMustFitTheWorkflowsMemory's rule (Review Focus 12): the
// same runner.RecipeGateProblems list is called in finishLaunch's pre-write
// block, after the image gates and before createTask, so an over-memory
// artifact launch is refused with nothing written at all — no task, no
// execution. The runner's own bootstrap is the third arm, for a launch whose
// recipe the launcher cannot resolve. The recipe is the project's copy of
// acme/other's own artifact recipe, which is what a launch of that repository
// resolves (D3303).
func TestAnArtifactLaunchRefusesACapSetThatCannotFitMemory(t *testing.T) {
	f := newCloudFixture(t)
	testutil.IsolateGit(t)
	f.run.AddJob(gcp.JobName(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
	// A job image whose runner knows mode: artifact (artifactsSince, below the
	// seal) and the sealed budget token (releaseIdentity): a spec carrying the mode
	// is refused outright by an older one, so the launch would be refused by
	// that gate before it reached the memory arithmetic this test is about, and
	// every launch of this installation mints and is judged by the seal's gate
	// (AB4, F7).
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releaseL8)
	// The memory the caps are judged against is the profile's — a repository's
	// workflows.*.resources is read and ignored (D3421) — so the layer carries
	// both sizes this test needs and the file starts from one of them.
	publishedLayer(t, f, layerWithProfiles(t,
		"  sized:\n    commands: { build: sh build.sh, test: sh test.sh }\n    resources: { memory: 2Gi }\n"+
			"  roomy:\n    commands: { build: sh build.sh, test: sh test.sh }\n    resources: { memory: 8Gi }\n"))
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: github, base_branch: develop }\n" +
		"workflows:\n  svc:\n    profile: sized\n    commands: { build: sh build.sh, test: sh test.sh, render: sh render.sh }\n"
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": yaml})
	t.Chdir(dir)
	repoRecipeCopy(t, f, "acme/other", "sizzle", projectSizzle)
	_, _, err := execute(t, "run", "--recipe", "sizzle", "--run-id", "20261015-100000-a1b2", "Render the sizzle reel")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "resources.memory 2Gi") ||
		!strings.Contains(err.Error(), "5 GiB") {
		t.Fatalf("err = %v", err)
	}
	// Nothing was written: the refusal comes before createTask, so the run
	// exists neither as a task nor as an execution.
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	if _, err := runstore.Open(b, mustSlug("github", "acme/other"), "20261015-100000-a1b2").ReadTask(context.Background()); err == nil {
		t.Fatal("the task was written before the caps were checked")
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want 0", n)
	}
	// A workflow whose memory holds the set launches (the same checkout, one
	// key changed): the refusal is the arithmetic, not artifact recipes.
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": strings.Replace(yaml, "profile: sized", "profile: roomy", 1)})
	if _, _, err := execute(t, "run", "--recipe", "sizzle", "--run-id", "20261015-100000-a1b2", "Render the sizzle reel"); err != nil {
		t.Fatalf("a workflow with room for the set: %v", err)
	}
}

// TestArtifactLaunchAdmitsADiagnoseOnlyRecipe is the launch's arm of T-TC11,
// and it is the case the cloud tier of `fugaro troubleshoot` needs a checkout
// of this repository to be: a mode: artifact recipe whose own step is a
// diagnose runs no command of the workflow's — the step reads the evidence the
// launcher left under the run's prefix and writes its answer, and calls the
// model through the gateway (docs/troubleshoot-cloud D2402) — so a workflow
// that declares no commands.render is nothing it needs, and this gate must
// admit it rather than refuse the tier at the person's terminal. The recipe
// read here is the catalog's own troubleshoot entry, carried in the task
// exactly as the diagnosis launch carries it (T-TC8).
//
// The render shape of the same mode over the same workflow is refused in the
// same reading, which is what makes the first reading evidence rather than a
// gate that stopped judging artifact launches: the recipe's own step is the
// difference between the two, not the mode.
//
// Mutation (make the render arm read the mode alone again): the first reading
// comes back with "render step needs commands.render".
func TestArtifactLaunchAdmitsADiagnoseOnlyRecipe(t *testing.T) {
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	// No commands.render anywhere: the repository that renders nothing is the
	// one this exemption exists for.
	testutil.WriteFiles(t, dir, map[string]string{
		"fugaro.yaml": "version: 1\nproject: aurora\ngit: { provider: github }\n" +
			"workflows:\n  svc:\n    commands: { build: sh build.sh, test: sh test.sh }\n" +
			"    resources: { memory: 8Gi }\n",
	})
	t.Chdir(dir)
	text, ok := recipe.CatalogText(recipe.TroubleshootRecipe)
	if !ok {
		t.Fatalf("the catalog holds no %s recipe", recipe.TroubleshootRecipe)
	}
	spec := &task.Spec{Version: 1, RunID: "20261117-100000-a1b2", Repo: "acme/other",
		Workflow: "svc", Task: "Diagnose the failing command",
		Recipe: &task.Recipe{Name: recipe.TroubleshootRecipe, Source: string(recipe.SourceCatalog), YAML: string(text)}}
	env := &cloudEnv{be: backendNamed{codec: backend.CloudRunCodec()}}
	if err := checkArtifactLaunch(context.Background(), env, spec); err != nil {
		t.Fatalf("checkArtifactLaunch on the catalog's diagnose recipe over a workflow with no commands.render = %v, want no refusal", err)
	}
	// The render shape, carried the same way: same gate, same workflow, and
	// the refusal that has to stay.
	renderSpec := *spec
	renderSpec.Recipe = &task.Recipe{Name: "sizzle", Source: string(recipe.SourceCatalog), YAML: projectSizzle}
	if err := checkArtifactLaunch(context.Background(), env, &renderSpec); err == nil ||
		!strings.Contains(err.Error(), "render step needs commands.render") {
		t.Fatalf("checkArtifactLaunch on a render recipe over the same workflow = %v, want the render refusal", err)
	}
}

// backendNamed is a backend.Backend that answers with one codec and nothing
// else: launchBackend reads the seam for the backend a launch runs on, and
// what these tests need is a backend of a named kind without the cloud client
// behind it, so the name a launch would carry is stood in for here. The
// embedded interface is nil, so any other method called on it panics rather
// than answering something wrong.
type backendNamed struct {
	backend.Backend
	codec backend.Codec
}

func (b backendNamed) Codec() backend.Codec { return b.codec }

// TestAnArtifactLaunchIsRefusedOnCloudBatch is the launch's arm of Global
// Constraint 13: an artifact-producing run is never launched on cloud-batch.
// `fugaro validate` judges the checkout's own recipe offline, so the arm that
// covers a launch naming its own recipe -- the one a reviewer found missing --
// is this gate, which asks the same artifactOnBatchRefusal with the recipe the
// launch resolves, before anything is written. (A repository recipe resolves
// from this launcher's working tree, and the gate then asks the task's ref for
// the same name, as the runner reads it:
// TestTheArtifactLaunchGateJudgesTheRefNotTheWorkingTree pins that read.)
//
// Both ways a launch can carry an artifact recipe are here: the task's own
// (--recipe, a repository recipe the launcher reads from the checkout) and the
// one this checkout resolves for it (agent.recipe). The cloud-run case is the
// mutation guard: a boundary that refused every backend would refuse the one
// backend artifact runs live on (design artifact-runs.md D11).
//
// Mutation (drop the gate, or drop its backend comparison): the cloud-batch
// case stops refusing; the message assertion fails.
func TestAnArtifactLaunchIsRefusedOnCloudBatch(t *testing.T) {
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	yaml := "version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"workflows:\n  svc:\n    commands: { build: sh build.sh, test: sh test.sh, render: sh render.sh }\n" +
		"    resources: { memory: 8Gi }\n"
	testutil.WriteFiles(t, dir, map[string]string{
		"fugaro.yaml":                 yaml,
		".fugaro/recipes/sizzle.yaml": "version: 1\nname: sizzle\nmode: artifact\noutputs: { globs: [out/*.mp4] }\nsteps:\n  - render: {}\n",
	})
	t.Chdir(dir)
	// agent.recipe is written after the first case, so the checkout-resolved
	// arm is a separate launch and the task's own recipe is not resolved
	// through it.
	spec := func() *task.Spec {
		return &task.Spec{Version: 1, RunID: "20261020-100000-a1b2", Repo: "acme/other",
			Workflow: "svc", Task: "Render the sizzle reel",
			Recipe: &task.Recipe{Name: "sizzle", Source: "repo"}}
	}
	env := func(name backend.Codec) *cloudEnv { return &cloudEnv{be: backendNamed{codec: name}} }
	for _, tc := range []struct {
		name string
		be   backend.Codec
		want bool
	}{
		{"cloud-batch", backend.BatchCodec(), true},
		{"cloud-run", backend.CloudRunCodec(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkArtifactLaunch(context.Background(), env(tc.be), spec())
			if tc.want {
				if err == nil || !strings.Contains(err.Error(), artifactOnBatchMessage) {
					t.Fatalf("an artifact launch on %s = %v, want the artifact boundary's refusal", tc.name, err)
				}
				if ExitCode(err) != ExitUserError {
					t.Errorf("the refusal is not a user error: %v", err)
				}
				return
			}
			if err != nil && strings.Contains(err.Error(), artifactOnBatchMessage) {
				t.Fatalf("an artifact launch on %s carries the artifact boundary's refusal, and that is the backend artifact runs live on: %v", tc.name, err)
			}
		})
	}
	// The checkout-resolved arm: a first run with no recipe in its task takes
	// agent.recipe from this checkout, which is the recipe `fugaro validate`
	// reads too -- and the same refusal follows it.
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": yaml + "agent: { recipe: sizzle }\n"})
	noRecipe := spec()
	noRecipe.Recipe = nil
	err := checkArtifactLaunch(context.Background(), env(backend.BatchCodec()), noRecipe)
	if err == nil || !strings.Contains(err.Error(), artifactOnBatchMessage) {
		t.Fatalf("an artifact launch through agent.recipe = %v, want the artifact boundary's refusal", err)
	}
}

// TestAnArtifactLaunchIsRefusedOnCloudBatchFromAnotherDirectory is the same
// boundary asked from a working directory that is not a checkout of the run's
// repository -- the hole a review found in the first version of the gate, when
// it resolved the checkout first and returned early when there was none. A task
// carrying its own recipe text needs no checkout, so that launch reached the
// backend unrefused.
//
// Three cases from the same scratch directory, on each backend:
//   - a task carrying an artifact recipe's own text: judged on the mode this
//     launcher can read (the boundary's ordinary refusal);
//   - a repository recipe: nothing here can read it, so on cloud-batch the
//     launch is refused fail-closed instead (artifactUnreadOnBatchRefusal),
//     because the runner resolves that recipe at the task's ref and an
//     artifact run must not reach a Batch VM by that path;
//   - a task carrying a non-artifact recipe's own text: refused too, and not on
//     the text it carries. The text is readable here and says mode: implement,
//     but the runner reads the repository layer at the task's ref first
//     (TestRecipeRepoLayerWins), so what the ref holds beside this name is what
//     runs -- and this directory has no checkout of that repository to ask
//     (artifactShadowedOnBatchRefusal, and
//     TestAnArtifactRecipeAtTheRefShadowsTheTasksCarriedTextOnCloudBatch for
//     the other half). The mutation guard for the fail-closed arms is a launch
//     whose ref really has no file of that name, which passes on cloud-batch:
//     see that test's second case. Cloud-run is the guard for the backend gate,
//     since cloud-run is where artifact runs live (design artifact-runs.md
//     D11).
//
// Mutation (restore the cfg == nil early return, or drop the fail-closed arm):
// the inline artifact case stops refusing; the repository-recipe case on
// cloud-batch is passed to the runner.
func TestAnArtifactLaunchIsRefusedOnCloudBatchFromAnotherDirectory(t *testing.T) {
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	env := func(name backend.Codec) *cloudEnv { return &cloudEnv{be: backendNamed{codec: name}} }
	inline := func(name, yaml string) *task.Spec {
		return &task.Spec{Version: 1, RunID: "20261020-100000-a1b2", Repo: "acme/other", Ref: "main",
			Workflow: "svc", Task: "Render the sizzle reel",
			Recipe: &task.Recipe{Name: name, Source: string(recipe.SourceProject),
				SHA256: recipe.Sum([]byte(yaml)), YAML: yaml}}
	}
	for _, tc := range []struct {
		name string
		spec *task.Spec
		be   backend.Codec
		want string // the refusal the launch must carry, "" for none
	}{
		{"an artifact recipe's own text on cloud-batch", inline("sizzle", projectSizzle), backend.BatchCodec(), artifactOnBatchMessage},
		{"a repository recipe on cloud-batch", &task.Spec{Version: 1, RunID: "20261020-100000-a1b2", Repo: "acme/other",
			Workflow: "svc", Task: "Render the sizzle reel", Recipe: &task.Recipe{Name: "sizzle", Source: string(recipe.SourceRepo)}}, backend.BatchCodec(), artifactUnreadOnBatchRefusal("acme/other")},
		// The carried name matches the carried text (implementRecipe says
		// name: impl), as a real launch's always does, so the refusal comes
		// from the ref read having no checkout to ask -- not from the name
		// check, which the next case pins on its own.
		{"an implement recipe's own text on cloud-batch", inline("impl", implementRecipe), backend.BatchCodec(), artifactShadowedOnBatchRefusal("impl", "acme/other", "main")},
		{"carried text whose name disagrees with the task's on cloud-batch", inline("sizzle", implementRecipe), backend.BatchCodec(), artifactShadowedOnBatchRefusal("sizzle", "acme/other", "main")},
		{"an artifact recipe's own text on cloud-run", inline("sizzle", projectSizzle), backend.CloudRunCodec(), ""},
		{"a repository recipe on cloud-run", &task.Spec{Version: 1, RunID: "20261020-100000-a1b2", Repo: "acme/other",
			Workflow: "svc", Task: "Render the sizzle reel", Recipe: &task.Recipe{Name: "sizzle", Source: string(recipe.SourceRepo)}}, backend.CloudRunCodec(), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkArtifactLaunch(context.Background(), env(tc.be), tc.spec)
			if tc.want == "" {
				if err != nil && (strings.Contains(err.Error(), artifactOnBatchMessage) || strings.Contains(err.Error(), artifactUnreadOnBatchRefusal(tc.spec.Repo))) {
					t.Fatalf("a launch with no artifact boundary to cross was refused by it: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkArtifactLaunch from a directory that is not the run's checkout = %v, want the refusal %q", err, tc.want)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("the refusal is not a user error: %v", err)
			}
		})
	}
}

// TestAnArtifactRecipeAtTheRefShadowsTheTasksCarriedTextOnCloudBatch: the
// task's own recipe text is not the recipe the runner will run, whatever the
// task says about where it came from. internal/runner/recipe.go's
// resolveRecipe reads the repository layer at the task's ref FIRST and only
// falls back to the task's embedded copy (TestRecipeRepoLayerWins), so a file
// of the same name at the ref IS the run's recipe, mode included. A launch
// that carries a project or catalog recipe therefore says nothing about the
// recipe that runs -- `fugaro run --recipe sizzle` from a working directory
// whose checkout is not the one that resolved that name, against a base branch
// whose .fugaro/recipes/sizzle.yaml is mode: artifact, carries the catalog's
// implement text and would run the ref's artifact recipe on a Batch VM.
//
// So the launch's arm asks the ref for a carried recipe's name, exactly as the
// runner does, and refuses the artifact one it finds there. The second case is
// the mutation guard: a name the ref has no file for really is judged on the
// text the task carries, so "refuse every launch that carries text on
// cloud-batch" fails here; the third is the backend's own guard, since cloud-run
// is where artifact runs live (design artifact-runs.md D11).
//
// Mutation (judge the carried text alone, as this gate did): the first case
// stops refusing and the artifact recipe at the ref reaches a Batch VM.
func TestAnArtifactRecipeAtTheRefShadowsTheTasksCarriedTextOnCloudBatch(t *testing.T) {
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	yaml := "version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"workflows:\n  svc:\n    commands: { build: sh build.sh, test: sh test.sh, render: sh render.sh }\n"
	testutil.WriteFiles(t, dir, map[string]string{
		"fugaro.yaml":                 yaml,
		".fugaro/recipes/sizzle.yaml": projectSizzle,
	})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "an artifact recipe on the base branch")
	t.Chdir(dir)
	// The launcher resolved the name sizzle against a checkout that did not
	// have it (the file is on the ref, not in the tree), so the task carries
	// the catalog's text for it -- the shape `fugaro run --recipe` produces
	// from another directory.
	if err := os.Remove(filepath.Join(dir, ".fugaro", "recipes", "sizzle.yaml")); err != nil {
		t.Fatal(err)
	}
	carried := func(name, text string) *task.Spec {
		return &task.Spec{Version: 1, RunID: "20261020-100000-a1b2", Repo: "acme/other", Ref: "main",
			Workflow: "svc", Task: "Render the sizzle reel",
			Recipe: &task.Recipe{Name: name, Source: string(recipe.SourceCatalog),
				SHA256: recipe.Sum([]byte(text)), YAML: text}}
	}
	env := func(name backend.Codec) *cloudEnv { return &cloudEnv{be: backendNamed{codec: name}} }
	for _, tc := range []struct {
		name string
		spec *task.Spec
		be   backend.Codec
		want string
	}{
		{"the ref's artifact recipe of that name, carried implement text", carried("sizzle", implementRecipe), backend.BatchCodec(), artifactOnBatchMessage},
		{"a name the ref has no file for", carried("impl", implementRecipe), backend.BatchCodec(), ""},
		{"the ref's artifact recipe of that name on cloud-run", carried("sizzle", implementRecipe), backend.CloudRunCodec(), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkArtifactLaunch(context.Background(), env(tc.be), tc.spec)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("checkArtifactLaunch = %v, want no refusal", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkArtifactLaunch = %v, want the refusal %q: the runner resolves the repository layer at the ref first, so the task's carried text is not the recipe that runs", err, tc.want)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("the refusal is not a user error: %v", err)
			}
		})
	}
}

// TestACarriedRecipeTheRefCannotBeReadForIsRefusedOnCloudBatch is the
// fail-closed half of the same boundary: a launch whose task carries its recipe
// text says nothing about the ref, and this launcher has no checkout of that
// repository to ask one of, so nothing on this path can tell whether a file of
// that name at the ref is mode: artifact. `fugaro run --recipe <a project or
// catalog name>` from a directory that is not the repository's checkout is
// exactly that launch, and it is refused rather than passed to a runner that
// would resolve the ref itself.
//
// The carried name matches the carried text's own name, as a real launch's
// always does, so the name check cannot refuse it first: what refuses it is
// the ref read finding no checkout here.
//
// Mutation (drop the ref read's error arm, or have recipeAtRef answer "not
// found" when there is no checkout root): the launch is passed, and the ref's
// artifact recipe runs on a Batch VM.
func TestACarriedRecipeTheRefCannotBeReadForIsRefusedOnCloudBatch(t *testing.T) {
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	spec := &task.Spec{Version: 1, RunID: "20261020-100000-a1b2", Repo: "acme/other", Ref: "main",
		Workflow: "svc", Task: "Render the sizzle reel",
		Recipe: &task.Recipe{Name: "impl", Source: string(recipe.SourceCatalog),
			SHA256: recipe.Sum([]byte(implementRecipe)), YAML: implementRecipe}}

	err := checkArtifactLaunch(context.Background(), &cloudEnv{be: backendNamed{codec: backend.BatchCodec()}}, spec)
	if err == nil || !strings.Contains(err.Error(), artifactShadowedOnBatchRefusal("impl", "acme/other", "main")) {
		t.Fatalf("a carried recipe whose ref cannot be read = %v, want the fail-closed refusal", err)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("the refusal is not a user error: %v", err)
	}
}

// TestTheArtifactLaunchGateJudgesTheRefNotTheWorkingTree: a repository recipe
// is read from this launcher's WORKING TREE (recipeForLaunch), while the run
// reads the same file at the task's ref -- the repository's base branch unless
// the launch names another. A working tree whose recipe says mode: implement
// therefore said nothing about a ref whose recipe says mode: artifact, and the
// run reached a Batch VM: the residual the plan's Task 10 recorded in its step 5
// inventory (Global Constraint 13). This test pinned that residual until this
// task landed its closure, which flipped it to the refusal asserted below --
// the gate asks the ref for the name this launcher resolved (repoRecipeAtRef),
// whatever the working tree holds.
//
// The closure is not this read: the ref it asks is this checkout's local
// remote-tracking one, deliberately never fetched, so a same-named mode:
// artifact file pushed after the launcher's last fetch passes here. The runner
// is what refuses that (plan Task 10 step 5 entry 6,
// TestArtifactRecipeIsRefusedOnTheBatchBackend), and this read is defence in
// depth beside it.
//
// Three cases, all on cloud-batch: the control, where the working tree matches
// the ref (the boundary's ordinary refusal); the case this test used to pin as
// a hole, now refused by the ref; and a launch whose ref this checkout does not
// hold, refused fail-closed because nothing here can then say what recipe runs.
// The cloud-run case is the mutation guard: the ref read is the Batch
// boundary's, and an installation that runs on Cloud Run keeps artifact runs
// (design artifact-runs.md D11).
func TestTheArtifactLaunchGateJudgesTheRefNotTheWorkingTree(t *testing.T) {
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	yaml := "version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"workflows:\n  svc:\n    commands: { build: sh build.sh, test: sh test.sh, render: sh render.sh }\n"
	testutil.WriteFiles(t, dir, map[string]string{
		"fugaro.yaml":                 yaml,
		".fugaro/recipes/sizzle.yaml": projectSizzle,
	})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "an artifact recipe on the base branch")
	t.Chdir(dir)
	spec := &task.Spec{Version: 1, RunID: "20261020-100000-a1b2", Repo: "acme/other", Ref: "main",
		Workflow: "svc", Task: "Render the sizzle reel",
		Recipe: &task.Recipe{Name: "sizzle", Source: string(recipe.SourceRepo)}}
	env := &cloudEnv{be: backendNamed{codec: backend.BatchCodec()}}

	// The control: the working tree is the ref, and the gate refuses.
	if err := checkArtifactLaunch(context.Background(), env, spec); err == nil || !strings.Contains(err.Error(), artifactOnBatchMessage) {
		t.Fatalf("an artifact recipe on cloud-batch whose working tree matches the ref = %v, want the artifact boundary's refusal", err)
	}

	// The case this test pinned as a hole until the enable closed it: the
	// working tree says implement while the ref still says artifact, and the
	// gate refuses on the ref.
	testutil.WriteFiles(t, dir, map[string]string{".fugaro/recipes/sizzle.yaml": implementRecipe})
	if err := checkArtifactLaunch(context.Background(), env, spec); err == nil || !strings.Contains(err.Error(), artifactOnBatchMessage) {
		t.Fatalf("a launch whose working-tree recipe is not mode: artifact against a ref whose recipe is = %v, want the artifact boundary's refusal: the recipe a run uses is the one at its ref", err)
	}
	// The mutation guard for the backend gate: the ref read is the Batch
	// boundary's, and Cloud Run is where artifact runs live.
	cloudRun := &cloudEnv{be: backendNamed{codec: backend.CloudRunCodec()}}
	if err := checkArtifactLaunch(context.Background(), cloudRun, spec); err != nil && strings.Contains(err.Error(), artifactOnBatchMessage) {
		t.Fatalf("the artifact boundary refused a Cloud Run launch: the ref read is cloud-batch's arm, and Cloud Run is where artifact runs live (%v)", err)
	}

	// A ref this checkout does not hold: nothing here can say what recipe the
	// run reads there, so the launch is refused fail-closed rather than passed
	// on the working tree's copy.
	elsewhere := *spec
	elsewhere.Ref = "release"
	err := checkArtifactLaunch(context.Background(), env, &elsewhere)
	if err == nil {
		t.Fatal("a launch whose ref this checkout does not hold was passed: nothing here can then say whether the run reads an artifact recipe")
	}
	for _, want := range []string{"docs/artifact-runs/spec.md", "§8.5", "D11", "release"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the fail-closed refusal does not name %q: %v", want, err)
		}
	}
}

// implementRecipe is a non-artifact recipe's own text, in the shape a project
// or catalog recipe travels in (no mode: key parses as implement).
const implementRecipe = "version: 1\nname: impl\nsteps:\n  - review: {}\n"

// launchRecordOf is run id's stored launch.json.
func launchRecordOf(t *testing.T, f *cloudFixture, id string) *runstore.Launch {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	l, err := runstore.Open(b, appSlug, id).ReadLaunch(ctx)
	if err != nil {
		t.Fatalf("launch.json of %s: %v", id, err)
	}
	return l
}

// A launch records the optional plan task id it was given (--plan-task) in
// both of its own records: the task (which --retry replays as it is, and
// which the recovery path backfills a launch from) and launch.json (which
// runs ls, watch and the console read). It is a display-only join hint the
// console matches a run to a node of a plan graph by (console dependency
// graph plan, task GV1.2, decision GD5).
//
// A launch with no --plan-task writes no such field anywhere, so its records
// are byte-identical to what the previous release wrote and a console older
// than the field loses a join, never a row (version skew: the field is
// additive and optional).
//
// Mutation (drop PlanTask from buildAttemptSpec's spec literal): task.json
// carries none, the round trip through --retry and the recovery path loses
// it, and the assertions here fail.
func TestLaunchCarriesPlanTask(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release0112)
	id := time.Now().UTC().Format("20060102") + "-120000-abcd"
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "--plan-task", "setup-wizard/W1.3", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, id).PlanTask; got != "setup-wizard/W1.3" {
		t.Fatalf("task plan_task = %q, want the flag's", got)
	}
	if got := launchRecordOf(t, f, id).PlanTask; got != "setup-wizard/W1.3" {
		t.Fatalf("launch plan_task = %q, want the flag's", got)
	}
	if wire := taskJSON(t, f, id); !strings.Contains(wire, `"plan_task": "setup-wizard/W1.3"`) {
		t.Fatalf("task.json does not carry the join hint:\n%s", wire)
	}
	// runs ls --json is the document the console reads: the row carries it.
	got, _ := lsJSON(t)
	joined := map[string]string{}
	for _, r := range got.Runs {
		joined[r.RunID] = r.PlanTask
	}
	if joined[id] != "setup-wizard/W1.3" {
		t.Fatalf("runs ls plan_task = %q, want the launch.json's", joined[id])
	}

	// A launch without the flag carries none of it.
	plain := time.Now().UTC().Format("20060102") + "-130000-abcd"
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", plain, "Add a feature"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, plain).PlanTask; got != "" {
		t.Fatalf("task plan_task = %q without the flag", got)
	}
	if got := launchRecordOf(t, f, plain).PlanTask; got != "" {
		t.Fatalf("launch plan_task = %q without the flag", got)
	}
	if wire := taskJSON(t, f, plain); strings.Contains(wire, "plan_task") {
		t.Fatalf("a task with no join hint carries the field:\n%s", wire)
	}
}

// --plan-task refuses a value that is not a plan task id before anything is
// written or started: the id is shown as text in the console, so it is one
// plan and one task, never a path, never control characters, never an
// unbounded string. The launcher and the runner apply the same list
// (task.PlanTaskProblem), so a launch this accepts is not one the run then
// refuses at bootstrap.
func TestRunPlanTaskValidation(t *testing.T) {
	for _, tc := range []struct{ name, id, want string }{
		{"empty", "", "is empty"},
		{"no task", "setup-wizard", "must name a task in a plan"},
		{"absolute", "/setup-wizard/W1.3", "is an absolute path"},
		{"a .. element", "setup-wizard/../W1.3", `has a ".." path element`},
		{"a control character", "setup-wizard/W1.3\x1b", "holds a control character"},
		{"too long", "setup-wizard/" + strings.Repeat("x", task.MaxPlanTaskBytes), "longer than 128 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			wantRefused(t, f, tc.want, "run", "--repo", "acme/app", "--run-id", "20261024-120000-abcd", "--plan-task", tc.id, "Add a feature")
		})
	}
}

// The launch record is not the only place the join hint lives: when the CLI
// that launched died before writing launch.json, existingLaunch backfills
// one from result.json, and the plan task id must survive that — the console
// reads launch.json, so a backfilled launch that dropped it would silently
// unjoin a run that has one. The spec is the only thing the recovery path
// has left to read it from, which is why the id is stored in task.json too
// (finding F32).
//
// Mutation (build the backfilled Launch without spec.PlanTask): the run
// keeps working and loses its node, and this test fails.
func TestRecoveredLaunchKeepsPlanTask(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	ctx := context.Background()
	spec := raceSpec(t, env)
	spec.PlanTask = "setup-wizard/W1.3"
	s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
	// The record's own execution, as Cloud Run's environment named it.
	job := gcp.JobName(appSlug, "web")
	recorded, err := backend.CloudRunCodec().FromEnv(func(k string) string {
		return map[string]string{"CLOUD_RUN_EXECUTION": job + "-x7k2p", "CLOUD_RUN_JOB": job, "FUGARO_GCP_PROJECT": "proj-1234", "FUGARO_PROJECT": "aurora", "FUGARO_REGION": "us-east5"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.WriteRecord(ctx, &runstore.Record{Version: 1, RunID: spec.RunID, Execution: recorded, Status: runstore.StatusRunning, Stage: "implement", Outcome: runstore.OutcomeNone})
	res, err := launchRun(ctx, env, appSlug, spec, time.Now())
	if err != nil || res.Status != "already-launched" || len(f.run.Executions()) != 0 {
		t.Fatalf("res = %+v, err = %v, executions = %v", res, err, f.run.Executions())
	}
	l, err := s.ReadLaunch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if l.Execution != recorded {
		t.Fatalf("backfilled execution = %q, want the record's", l.Execution)
	}
	if l.PlanTask != "setup-wizard/W1.3" {
		t.Fatalf("backfilled launch plan_task = %q, want the task's", l.PlanTask)
	}
}

// --retry replays a run's stored task as it is — that is why it takes no
// --plan-task — so the join hint has to come from the stored task into the
// launch.json the retry writes, or the run comes back with no node.
//
// Mutation (drop spec.PlanTask from launchRun's own Launch literal): a
// retried run loses its node while its task keeps the id.
func TestRetryKeepsPlanTask(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release0112)
	t.Chdir(t.TempDir())
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	spec := &task.Spec{Version: 1, RunID: "20261024-120000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "x", PlanTask: "setup-wizard/W1.3"}
	if err := runstore.Open(b, appSlug, spec.RunID).CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, f, "it takes no --plan-task", "run", "--retry", spec.RunID, "--plan-task", "setup-wizard/W9.9")
	if _, _, err := execute(t, "run", "--retry", spec.RunID); err != nil {
		t.Fatal(err)
	}
	if got := launchRecordOf(t, f, spec.RunID).PlanTask; got != "setup-wizard/W1.3" {
		t.Fatalf("retried launch plan_task = %q, want the stored task's", got)
	}
}

// release0112 is the first job image whose runner reads a task's plan task
// id (planTaskSince) — the release this branch belongs to.
const release0112 = "ghcr.io/dimipaun/fugaro-base:0.11.2"

// A launch carrying a plan task is gated on the image that can read it:
// task.Parse decodes with DisallowUnknownFields, so a runner older than
// planTaskSince does not ignore the field, it refuses the whole task at
// bootstrap — after the job has started and the operator has been told
// nothing. The gate turns that into one sentence before anything is
// started, the same way the title, the artifact mode and the named token
// are gated.
//
// Mutation (drop the spec.PlanTask block from finishLaunch's built-image
// branch): the launch goes through on the 0.8.0 image and fails at
// bootstrap instead, and this test fails.
//
// The 0.8.0 image is below the seal's floor as well (releaseIdentity), so the two
// refusals are distinguishable: the first case is refused by the plan task's
// gate, which answers first, and the third by nothing at all.
func TestRunPlanTaskGatesOnTheImageThatKnowsIt(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release080)
	wantRefused(t, f, "a plan task (--plan-task) needs a job image whose runner knows the plan task (fugaro "+planTaskSince+" or later)",
		"run", "--repo", "acme/app", "--plan-task", "setup-wizard/W1.3", "Add a feature")
	// An image below the plan task's floor but at the seal's: a launch with no
	// plan task is not gated, because the spec has no such field in it — and the
	// image still has to read the sealed token, since every launch of this
	// installation mints one (AB4, F7).
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261024-120000-abcd", "Add a feature"); err != nil {
		t.Fatalf("a launch with no --plan-task must not be gated: %v", err)
	}
	// And the release that ships the reader accepts it.
	writeBuildRecord(t, f, appSlug, "web", release0112)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261024-130000-abcd", "--plan-task", "setup-wizard/W1.3", "Add a feature"); err != nil {
		t.Fatalf("a launch at "+planTaskSince+" must be accepted: %v", err)
	}
}

// A checkout: clone workflow has no build record to judge, so the plan
// task's floor is judged against base_images.base itself: 0.7.5 is
// cloneSince, so the clone floor passes and the plan task's floor (0.11.2)
// is what refuses.
//
// Mutation (drop the spec.PlanTask block from finishLaunch's clone branch):
// the launch goes through on an image whose runner refuses the whole task
// at bootstrap.
func TestRunPlanTaskGatesOnACloneWorkflow(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "base_images: {base: ghcr.io/dimipaun/fugaro-base:0.7.5}\n")
	testutil.IsolateGit(t)
	other := mustSlug("github", "acme/other")
	f.run.AddJob(gcp.JobName(other, "svc"), "2", "4Gi")
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nworkflows:\n" +
		"  svc: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n"})
	t.Chdir(dir)
	_, _, err := execute(t, "run", "--run-id", "20261024-100000-abcd", "--plan-task", "setup-wizard/W1.3", "A task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "a plan task (--plan-task) needs a job image whose runner knows the plan task (fugaro "+planTaskSince+" or later)") ||
		!strings.Contains(err.Error(), "ghcr.io/dimipaun/fugaro-base:0.7.5, release 0.7.5") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// A follow-up carries its own --plan-task and never the followed run's: the
// run it continues holds the node, and a chain that re-claimed the task with
// every follow-up would say the task is running again each time. The join to
// the graph a follow-up has is its pull request number.
//
// Mutation (inherit the run's plan task, the way Title is inherited): the
// follow-up stores a node it was not given, and this test fails.
func TestFollowUpDoesNotInheritThePlanTask(t *testing.T) {
	f := newCloudFixture(t)
	root := firstRunSpec(rootID)
	root.PlanTask = "setup-wizard/W1.3"
	seedSpec(t, f, root, false)
	seedTitleAwareImage(t, f)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	writeRecord(t, f, rootID, rec)

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).PlanTask; got != "" {
		t.Fatalf("follow-up plan_task = %q, want none: the run it follows holds the node", got)
	}
}

// An explicit --plan-task on a follow-up claims one for that run itself, and
// the flag's id is the one stored — not the followed run's.
func TestFollowUpCarriesItsOwnPlanTask(t *testing.T) {
	f := newCloudFixture(t)
	root := firstRunSpec(rootID)
	root.PlanTask = "setup-wizard/W1.3"
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	writeRecord(t, f, rootID, rec)

	writeBuildRecord(t, f, appSlug, "web", release0112)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--plan-task", "setup-wizard/W2.1", "also rename x"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).PlanTask; got != "setup-wizard/W2.1" {
		t.Fatalf("follow-up plan_task = %q, want the flag's", got)
	}
}

// A repeated --run-id names a stored task, and a plan task is part of that
// task: asking for the same run id with a different one is a different task,
// refused like any other difference.
//
// Mutation (drop the plan task from storedFollowUp's comparison): the second
// launch reports the first as if it were the same task, silently keeping the
// old node.
func TestStoredFollowUpRefusesADifferentPlanTask(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	writeBuildRecord(t, f, appSlug, "web", release0112)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--plan-task", "setup-wizard/W1.3", "also rename x"); err != nil {
		t.Fatal(err)
	}
	// wantRefused is not used here: this fixture has already launched the
	// run, so its "no execution started" half would fail for the wrong
	// reason.
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--plan-task", "setup-wizard/W9.9", "also rename x")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "already holds a different task") {
		t.Fatalf("err = %v, want the different task refusal", err)
	}
	// The same plan task is the same task: the repeated launch reports the
	// existing one instead of starting another.
	out, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--plan-task", "setup-wizard/W1.3", "also rename x")
	if err != nil || !strings.Contains(out, "already launched") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

// dockerCatalogYAML is a project catalog in which one entry carries the
// docker tag, so a job that needs a daemon has exactly one candidate on the
// VM backend and none on Cloud Run (reconciliation §3.1, D1149).
const dockerCatalogYAML = `image_catalog:
  entries:
    - name: minimal
      tags: [node]
      source: { kind: image, image: ghcr.io/acme/minimal:1 }
    - name: dind
      tags: [node, docker]
      source: { kind: image, image: ghcr.io/acme/dind:1 }
`

// dockerDefaultCatalogYAML is the same catalog with the docker-tagged entry
// marked default: the shape that makes the catalog speak for a repository that
// names nothing, and the one a workflow keeping its own image definition must
// still not be judged by.
const dockerDefaultCatalogYAML = `image_catalog:
  entries:
    - name: minimal
      tags: [node]
      source: { kind: image, image: ghcr.io/acme/minimal:1 }
    - name: dind
      tags: [node, docker]
      default: true
      source: { kind: image, image: ghcr.io/acme/dind:1 }
`

// dockerCheckout makes the working directory a checkout of acme/app whose web
// workflow is web: the selection reads a job's tags from the checkout's
// fugaro.yaml, so a job only asks for the docker tag when its repository's
// file says so.
func dockerCheckout(t *testing.T, web string) {
	t.Helper()
	baseBranchCheckout(t, "acme/app",
		"version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  web: "+web+"\n", "main")
}

// needsDocker is the web workflow of a repository whose job needs the docker
// tag, and needsNode the one of an ordinary job: the two the tag's rule
// separates.
const (
	needsDocker = "{ needs: [docker], commands: { build: sh b.sh, test: sh t.sh } }"
	needsNode   = "{ needs: [node], commands: { build: sh b.sh, test: sh t.sh } }"
)

// minimalCatalogYAML is dockerCatalogYAML without its docker entry: the
// catalog a project has after it drops the entry a job is deployed with.
const minimalCatalogYAML = `image_catalog:
  entries:
    - name: minimal
      tags: [node]
      source: { kind: image, image: ghcr.io/acme/minimal:1 }
`

// dockerTagDroppedCatalogYAML is dockerCatalogYAML with the docker tag taken
// off the dind entry: the entry the deployed image is stays, and no longer
// covers what the job needs.
const dockerTagDroppedCatalogYAML = `image_catalog:
  entries:
    - name: minimal
      tags: [node]
      source: { kind: image, image: ghcr.io/acme/minimal:1 }
    - name: dind
      tags: [node]
      source: { kind: image, image: ghcr.io/acme/dind:1 }
`

// builtCatalogYAML is a catalog whose images the catalog builds itself, so
// the deploy gives their jobs the shared registry's catalog-<entry>:latest
// (D1152) rather than the entry's own reference.
const builtCatalogYAML = `image_catalog:
  entries:
    - name: base
      tags: [node]
      source: { kind: inline, inline: "FROM scratch" }
    - name: dind
      tags: [node, docker]
      source: { kind: inline, inline: "FROM scratch" }
`

// deployedJob is a backend whose codec names a backend and whose deployed job
// carries image: the two things the docker tag's rule reads of it at launch
// (backendNamed's Codec, and the deployment read gcp.Backend.JobImage makes of
// the job's container). readErr is the platform failing the read, which a
// launcher must never take for an answer.
type deployedJob struct {
	backend.Backend
	codec   backend.Codec
	image   string
	readErr error
}

func (b deployedJob) Codec() backend.Codec { return b.codec }

func (b deployedJob) JobImage(_ context.Context, job string) (string, bool, error) {
	if job != gcp.JobName(appSlug, "web") {
		return "", false, fmt.Errorf("the launcher read job %s, not the workflow's own", job)
	}
	if b.readErr != nil {
		return "", false, b.readErr
	}
	return b.image, true, nil
}

// catalogImageOf is the image the deploy gives this workflow's job for the
// catalog entry named name, as internal/infra's spec builder spells it: an
// entry the catalog builds is the shared registry's catalog-<name>:latest,
// and one whose source is a prebuilt reference is that reference itself.
func catalogImageOf(name string) string {
	return gcp.DefaultRegistryHost("us-east5", "proj-1234") + "/" + gcp.SharedRegistryRepoID() + "/catalog-" + name + ":latest"
}

// catalogLaunchEnv is the fixture's local config with catalog appended, as
// the launcher reads it, and be: the backend the docker tag's rule is judged
// against at launch.
func catalogLaunchEnv(t *testing.T, f *cloudFixture, catalog string, be backend.Backend) *cloudEnv {
	t.Helper()
	f.appendConfig(t, catalog)
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	return &cloudEnv{lc: lc, be: be}
}

// deployedLaunchEnv is catalogLaunchEnv with the backend that answers with
// codec and whose job is deployed with image: the two things the rule reads.
func deployedLaunchEnv(t *testing.T, f *cloudFixture, codec backend.Codec, catalog, image string) *cloudEnv {
	t.Helper()
	return catalogLaunchEnv(t, f, catalog, deployedJob{codec: codec, image: image})
}

// startedAny reports whether the fake started any execution: the "nothing was
// created" half of a refusal that has to happen before the job exists.
func startedAny(f *cloudFixture) bool {
	for _, r := range f.run.Requests() {
		if strings.HasSuffix(r.Path, ":run") {
			return true
		}
	}
	return false
}

// The docker tag is a claim about the backend, not about the image (D1149),
// and the launcher is what picks the backend: a job the deploy chose while
// the catalog was read for one backend can be launched onto the other, so the
// tag's rule is judged again here, before anything of the run is written. The
// job this catalog gives a docker-needing workflow is dind, on Cloud Run that
// is a job that would start and die on its first docker command, and §3.3's
// second message says so instead.
//
// Mutation (drop the call in launchRun): the run is launched on Cloud Run.
func TestACatalogDockerImageIsRefusedOnCloudRunBeforeTheLaunch(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, dockerCatalogYAML)
	dockerCheckout(t, needsDocker)
	// The job this launch runs on, deployed with the image the catalog gave
	// it: the rule reads the deployed job, and not a fresh selection.
	f.run.SetJob(gcp.JobName(appSlug, "web"), nil, "ghcr.io/acme/dind:1")
	// The entry's own record, so the launch reaches the rule this test is
	// about: every launch of an installation with a database mints, and the
	// seal's image gate judges the image it would start on (AB4, F7) — an entry
	// with no record at all is refused there, before the docker tag is asked.
	// A record whose base is not a release passes that gate with its warning,
	// which is the state a project image built by hand is in.
	writeEntryBaseRecord(t, f, appSlug, "dind", "ghcr.io/acme/dind-base:dev")
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261103-100000-a1b2", "Add a feature")
	if err == nil || !strings.Contains(err.Error(), "Cloud Run gen-2 has no Docker daemon") {
		t.Fatalf("err = %v, want the docker tag's Cloud Run refusal", err)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("the refusal is not a user error: %v", err)
	}
	if startedAny(f) {
		t.Fatal("a job was started for a run whose image needs a Docker daemon this backend has not got")
	}
}

// The same launch on the VM backend is not refused: the socket recipe is
// asked for, exactly as a workflow that set docker: true asks for it, and the
// batch backend mounts the socket when its installation records a gid
// (design compute-backend.md §2.2). The tag is one rule everywhere (D1149),
// so the only difference between the two subtests is the backend.
func TestTheDockerTagAsksTheVMBackendForTheSocket(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: "20261103-100000-a1b2", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}

	t.Run("the VM backend is given the socket", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsDocker)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.BatchCodec(), dockerCatalogYAML, "ghcr.io/acme/dind:1"), appSlug, spec)
		if err != nil {
			t.Fatalf("the VM backend refused a docker-tagged image: %v", err)
		}
		if !ask {
			t.Error("the run did not ask the VM backend for the Docker socket, so its first docker command would fail")
		}
	})
	t.Run("Cloud Run refuses it", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsDocker)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.CloudRunCodec(), dockerCatalogYAML, "ghcr.io/acme/dind:1"), appSlug, spec)
		if ask || err == nil || !strings.Contains(err.Error(), "Cloud Run gen-2 has no Docker daemon") {
			t.Fatalf("ask = %v, err = %v, want the Cloud Run refusal", ask, err)
		}
		if ExitCode(err) != ExitUserError {
			t.Errorf("the refusal is not a user error: %v", err)
		}
	})
	// The control for both: the same catalog and the same checkout, with the
	// entry that carries no daemon deployed on the job. Nothing is refused and
	// nothing is asked for, so what the two subtests above see is the tag and
	// not the catalog.
	t.Run("a job that needs no daemon asks for nothing", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsNode)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.CloudRunCodec(), dockerCatalogYAML, "ghcr.io/acme/minimal:1"), appSlug, spec)
		if err != nil || ask {
			t.Fatalf("ask = %v, err = %v, want neither", ask, err)
		}
	})
	// An entry the catalog builds is read back from the shared registry's
	// catalog-<entry>:latest, the spelling the deploy gives such a job
	// (D1152) — the reference case above is the other half of the same
	// spelling.
	t.Run("an entry the catalog builds is read by its own name", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsNode)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.BatchCodec(), builtCatalogYAML, catalogImageOf("dind")), appSlug, spec)
		if err != nil || !ask {
			t.Fatalf("ask = %v, err = %v, want the socket dind's image needs", ask, err)
		}
	})
	// A pin reaches the entry by name and not by coverage, and the tag's rule
	// follows the pin (D1149): the repository that names dind is refused on
	// Cloud Run even though it needs no tag at all.
	t.Run("a pin to the docker entry is refused on Cloud Run", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, "{ image_name: dind, commands: { build: sh b.sh, test: sh t.sh } }")
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.CloudRunCodec(), dockerCatalogYAML, "ghcr.io/acme/dind:1"), appSlug, spec)
		if ask || err == nil || !strings.Contains(err.Error(), "Cloud Run gen-2 has no Docker daemon") {
			t.Fatalf("ask = %v, err = %v, want the Cloud Run refusal for the pin", ask, err)
		}
	})
	// A project with no catalog is not a refusal: the tag's rule has nothing
	// to judge, and the job runs the image the deploy gave it, which is every
	// installation before its catalog exists (F1).
	t.Run("no catalog, nothing to judge", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsDocker)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.CloudRunCodec(), "", "ghcr.io/acme/dind:1"), appSlug, spec)
		if err != nil || ask {
			t.Fatalf("ask = %v, err = %v, want neither", ask, err)
		}
	})
	// A workflow that keeps its own image definition keeps the image THIS
	// project builds for the repository: while the project's default is an
	// entry such a job cannot run — the docker-tagged dind here, which a baked
	// job would be refused at deploy time for carrying (D1191) — the resolver
	// sets the default aside for that workflow (catalog.JobImage, D1900), so
	// the catalog does not speak for this job and the launcher must not judge
	// the tag of an entry the job does not run. What a deploy of this release
	// gives such a workflow is the derived image, which no entry is, and that
	// is the state the two backends below are asked about: neither refuses the
	// launch nor asks a VM for a socket.
	//
	// The second state — the job deployed with the entry's own image — is
	// asserted too, and it is one no deploy of this release produces: the entry
	// it runs is the one the workflow's definition key is set aside in favour
	// of, so a job carrying it was deployed by a release that gave it the entry
	// or had its file edited afterwards. The launcher answers it as it answers
	// a workflow this project never spoke for (the release before this one's
	// catalog.Applies, on the same fixture): nothing is refused and nothing is
	// asked for, because the file this launcher reads is not the one the job
	// was deployed from and no entry of the catalog is this job's.
	t.Run("its own image definition is not the catalog's", func(t *testing.T) {
		const defined = "{ image: { apt: [jq] }, commands: { build: sh b.sh, test: sh t.sh } }"
		derived := gcp.ImageName(gcp.DefaultRegistryHost("us-east5", "proj-1234")+"/"+gcp.RegistryRepoID(appSlug), appSlug, "web") + ":latest"
		for name, deployed := range map[string]string{"the repository's own image": derived, "the entry's own image": "ghcr.io/acme/dind:1"} {
			for backendName, codec := range map[string]backend.Codec{"cloud-run": backend.CloudRunCodec(), "cloud-batch": backend.BatchCodec()} {
				t.Run(name+", "+backendName, func(t *testing.T) {
					f := newCloudFixture(t)
					dockerCheckout(t, defined)
					ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, codec, dockerDefaultCatalogYAML, deployed), appSlug, spec)
					if err != nil || ask {
						t.Fatalf("ask = %v, err = %v, want neither: a workflow that wrote an image definition of its own is not the catalog's job while the project's default is one its job cannot run, so the entry's docker tag is not this run's", ask, err)
					}
				})
			}
		}
	})
}

// The docker tag's answer is the image the job IS DEPLOYED WITH (F7, D1149),
// and never the entry this launcher's catalog would choose now: the job's
// image was fixed when the job was deployed, so a catalog that moved under it
// must not change what the run asks for. Here the deploy gave the job dind
// while the catalog this launcher reads would choose minimal for a job that
// needs node — the answer follows the deployed image, which is the one the run
// starts with.
//
// Mutation (run catalog.Choose again): the VM backend is not asked for the
// socket and Cloud Run is not refused, so a run whose image carries the tag
// starts on a backend that cannot serve it.
func TestTheDockerAskReadsTheDeployedImageNotTheCatalogsChoice(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: "20261103-100000-a1b2", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
	t.Run("the VM backend is given the socket", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsNode)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.BatchCodec(), dockerCatalogYAML, "ghcr.io/acme/dind:1"), appSlug, spec)
		if err != nil {
			t.Fatalf("the VM backend refused the deployed image: %v", err)
		}
		if !ask {
			t.Error("the run did not ask for the socket its deployed image needs, because the catalog would have chosen another entry")
		}
	})
	t.Run("Cloud Run refuses it", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsNode)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.CloudRunCodec(), dockerCatalogYAML, "ghcr.io/acme/dind:1"), appSlug, spec)
		if ask || err == nil || !strings.Contains(err.Error(), "Cloud Run gen-2 has no Docker daemon") {
			t.Fatalf("ask = %v, err = %v, want the Cloud Run refusal of the deployed image", ask, err)
		}
	})
}

// A catalog that moved between the deploy and the launch is refused, naming
// fugaro update: the image the job runs is not what this catalog reads back as
// the entry the job needs, so which daemon the run needs cannot be told from
// it, and the launch must not go on with an answer about an entry the job does
// not run — nor with no answer at all, which is what it used to do (the
// finding this task fixes: catalog.Choose's ErrNoCoveringEntry was swallowed
// as "no daemon needed").
//
// Mutation (drop the lookup's refusals): every case below launches without a
// socket and without a word.
func TestACatalogMoveBetweenDeployAndLaunchIsRefused(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: "20261103-100000-a1b2", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
	// The entry the deployed image is was dropped from the catalog: the
	// launcher reads an image no entry of the catalog names any more.
	t.Run("the entry the deployed image is is gone", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsDocker)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.CloudRunCodec(), minimalCatalogYAML, "ghcr.io/acme/dind:1"), appSlug, spec)
		if err == nil || !strings.Contains(err.Error(), "fugaro update") {
			t.Fatalf("ask = %v, err = %v, want a refusal naming fugaro update", ask, err)
		}
		if ExitCode(err) != ExitUserError {
			t.Errorf("the refusal is not a user error: %v", err)
		}
	})
	// The entry the deployed image is stays and no longer carries every tag
	// the workflow needs: the catalog changed the entry under the job, so the
	// deployed image is one the deploy would no longer choose for it.
	t.Run("the entry no longer covers what the job needs", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsDocker)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.CloudRunCodec(), dockerTagDroppedCatalogYAML, "ghcr.io/acme/dind:1"), appSlug, spec)
		if err == nil || !strings.Contains(err.Error(), "fugaro update") {
			t.Fatalf("ask = %v, err = %v, want a refusal naming fugaro update", ask, err)
		}
	})
	// The job predates the catalog, or its entry's source moved to another
	// image: the deployed image is no entry of the catalog at all.
	t.Run("the deployed image is no entry of the catalog", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsNode)
		ask, err := catalogDockerAsk(context.Background(), deployedLaunchEnv(t, f, backend.BatchCodec(), dockerCatalogYAML, "us-east5-docker.pkg.dev/proj-1234/acme-app/tiny:latest"), appSlug, spec)
		if err == nil || !strings.Contains(err.Error(), "fugaro update") {
			t.Fatalf("ask = %v, err = %v, want a refusal naming fugaro update", ask, err)
		}
	})
}

// The configuration this launcher has in its working tree is judged at launch
// like every other claim about the deployed job (F7): a workflow that names an
// entry the project's catalog does not hold is refused by the deploy-time arm,
// so the job cannot have been deployed with what this file names, and the run
// must not start on the image the job happens to carry — the reference may
// have been edited after the deploy, and nothing here can redeploy the job.
//
// The refusal is the one every other catalog move gets, naming `fugaro update`,
// and it carries the resolver's own sentence: a pin and a map entry are both
// answered by catalog.JobImage, whose error for both is ErrUnknownEntry, and
// the launcher is where a person reads why the launch stopped.
//
// Mutation (drop the selErr arm at deployedCatalogEntry): both subtests below
// launch, silently, on the previously deployed job — the guard this replaces in
// main read the workflow's own image_name and refused it.
//
// Mutation (drop the Reference arm beside it): the third subtest launches on an
// image the project's configuration does not name for this job.
func TestALaunchTheResolverRefusesIsRefused(t *testing.T) {
	// A repository that pins an entry the catalog does not hold: the refusal is
	// the resolver's, and the job it would start is deployed with another
	// entry — the state the deploy refuses and the reason this launch must too.
	t.Run("a pin to an entry the catalog does not hold", func(t *testing.T) {
		f := newCloudFixture(t)
		f.appendConfig(t, dockerCatalogYAML)
		dockerCheckout(t, "{ image_name: gone, commands: { build: sh b.sh, test: sh t.sh } }")
		f.run.SetJob(gcp.JobName(appSlug, "web"), nil, "ghcr.io/acme/minimal:1")
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261103-100000-a1b2", "Add a feature")
		if err == nil || !strings.Contains(err.Error(), "fugaro update") {
			t.Fatalf("err = %v, want a refusal naming fugaro update", err)
		}
		if !strings.Contains(err.Error(), "gone") {
			t.Errorf("err = %v: the refusal does not name the entry the workflow pins, so a person cannot see which reference to fix", err)
		}
		if ExitCode(err) != ExitUserError {
			t.Errorf("the refusal is not a user error: %v", err)
		}
		if startedAny(f) {
			t.Fatal("a job was started for a run whose own configuration the project's image catalog refuses")
		}
	})
	// The other side of the same error: the project's map points this repository
	// at an entry the catalog does not hold. It is written by a command and
	// published, so the sentence that reaches the person names the map.
	t.Run("a map entry the catalog does not hold", func(t *testing.T) {
		f := newCloudFixture(t)
		f.appendConfig(t, dockerCatalogYAML)
		f.appendConfig(t, "image_map: { acme/app: gone }\n")
		// The workflow names no entry of its own: the map is what the project
		// gives this repository, and a workflow that pins or lists needs: is
		// answered by the reference arm before the map is asked at all (T1 b).
		dockerCheckout(t, "{ commands: { build: sh b.sh, test: sh t.sh } }")
		f.run.SetJob(gcp.JobName(appSlug, "web"), nil, "ghcr.io/acme/minimal:1")
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261103-100000-a1b2", "Add a feature")
		if err == nil || !strings.Contains(err.Error(), "fugaro update") {
			t.Fatalf("err = %v, want a refusal naming fugaro update", err)
		}
		if !strings.Contains(err.Error(), "repo_images") {
			t.Errorf("err = %v: the refusal does not name the repository-to-image map (repo_images), which is where this person's fix is", err)
		}
		if startedAny(f) {
			t.Fatal("a job was started for a run the project's repository-to-image map (repo_images) points at no entry")
		}
	})
	// A pin the catalog holds and the job does not run: the workflow names
	// another entry than the image the job was deployed with, which is the same
	// move the docker tag's rule is refused for.
	t.Run("a pin the deployed job does not run", func(t *testing.T) {
		f := newCloudFixture(t)
		f.appendConfig(t, dockerCatalogYAML)
		dockerCheckout(t, "{ image_name: minimal, commands: { build: sh b.sh, test: sh t.sh } }")
		f.run.SetJob(gcp.JobName(appSlug, "web"), nil, "ghcr.io/acme/dind:1")
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261103-100000-a1b2", "Add a feature")
		if err == nil || !strings.Contains(err.Error(), "fugaro update") {
			t.Fatalf("err = %v, want a refusal naming fugaro update", err)
		}
		if startedAny(f) {
			t.Fatal("a job was started for a run whose workflow pins an entry its deployed job does not run")
		}
	})
}

// TestADeployedImageTheLauncherCannotReadIsNeverSwallowed: the read of the
// job's image is the launcher's own question, and the two ways it can go
// unanswered are told apart. A platform that fails the read refuses the launch
// (nothing may start on an answer nobody has), and a backend that has no
// deployed job to read at all — Cloud Batch creates one per run and keeps
// none, and this build selects Cloud Run alone — is not judged at all.
func TestADeployedImageTheLauncherCannotReadIsNeverSwallowed(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: "20261103-100000-a1b2", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
	t.Run("a failing read refuses the launch", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsDocker)
		env := deployedLaunchEnv(t, f, backend.CloudRunCodec(), dockerCatalogYAML, "")
		env.be = deployedJob{codec: backend.CloudRunCodec(), readErr: errors.New("the platform is unreachable")}
		ask, err := catalogDockerAsk(context.Background(), env, appSlug, spec)
		if ask || err == nil || !strings.Contains(err.Error(), "the platform is unreachable") {
			t.Fatalf("ask = %v, err = %v, want the read's own failure", ask, err)
		}
	})
	t.Run("a backend with no deployed job is not judged", func(t *testing.T) {
		f := newCloudFixture(t)
		dockerCheckout(t, needsDocker)
		env := catalogLaunchEnv(t, f, dockerCatalogYAML, backendNamed{codec: backend.CloudRunCodec()})
		if ask, err := catalogDockerAsk(context.Background(), env, appSlug, spec); ask || err != nil {
			t.Fatalf("ask = %v, err = %v, want neither", ask, err)
		}
	})
}

// TestARefusedLaunchDeclaresNothing: the docker tag's refusal is the launch's
// own judgement (D1149), and a launch that is refused is not a launch. The
// declaration is the coordinator's record that this run is about to work, so a
// refusal has to come before it and not only before the token: otherwise the
// coordinator is told about a run that had already been refused, and a reader
// of its record sees work that never existed.
//
// Mutation (move the call back below declareLaunch): the declarer is handed a
// refused run.
func TestARefusedLaunchDeclaresNothing(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, dockerCatalogYAML)
	dockerCheckout(t, needsDocker)
	f.run.SetJob(gcp.JobName(appSlug, "web"), nil, "ghcr.io/acme/dind:1")
	env := memEnv(t, f)
	spec := raceSpecAt(t, env, "20261103-100002-abcd")
	declared := 0
	installDeclarer(t, func(context.Context, *Cloud, string, *task.Spec) error {
		declared++
		return nil
	})

	_, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
	if err == nil || !strings.Contains(err.Error(), "Cloud Run gen-2 has no Docker daemon") {
		t.Fatalf("err = %v, want the docker tag's Cloud Run refusal", err)
	}
	if declared != 0 {
		t.Errorf("the refused launch was declared to the coordinator %d time(s)", declared)
	}
	if startedAny(f) {
		t.Fatal("a refused launch started a job")
	}
	if _, err := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID).ReadLaunch(context.Background()); err == nil {
		t.Error("a refused launch left a launch record behind")
	}
}

// storedReviewArtifact is an artifact as the review job's writer stores it: the
// shape's own version and a UTC timestamp, which the fixtures below write into
// the object rather than through a seam.
func storedReviewArtifact(art runner.ReviewArtifact) runner.ReviewArtifact {
	if art.SchemaVersion == 0 {
		art.SchemaVersion = runner.ReviewArtifactVersion
	}
	if art.CreatedAt.IsZero() {
		art.CreatedAt = time.Now().UTC().Truncate(time.Second)
	}
	return art
}

// putReviewObject writes a review run's verdict artifact where the review job
// writes it (CSR3) — under the run's own artifacts/ prefix — and nothing
// beside it. It is the low-level half of putReviewArtifact, for the tests that
// need the object without the sidecar a fail-closed reader requires.
func putReviewObject(t *testing.T, f *cloudFixture, id string, art runner.ReviewArtifact) []byte {
	t.Helper()
	data, err := json.Marshal(storedReviewArtifact(art))
	if err != nil {
		t.Fatal(err)
	}
	putBuildObject(t, f, "runs/"+appSlug+"/"+id+"/"+runstore.ArtifactPrefix+runner.ReviewArtifactName, data)
	return data
}

// putReviewArtifact writes the whole of what a review run leaves behind, as a
// fix round's launcher finds it: the verdict artifact, the sidecar the
// credentials service signed over that object's exact bytes, and the review
// run's own task — which carries the account the verify call names. It also
// points the launcher's verifier at the stand-in service (setFixBriefVerifier),
// because a reader that fails closed refuses an artifact nothing verifies.
func putReviewArtifact(t *testing.T, f *cloudFixture, id string, art runner.ReviewArtifact) {
	t.Helper()
	data := putReviewObject(t, f, id, art)
	putReviewTask(t, f, id, "acme-personal")
	setFixBriefVerifier(t)
	putReviewSignature(t, f, id, appSlug, id, data)
}

// putReviewTask stores the review run's own task.json, which is where the
// account a verify call names comes from: an empty account is the unsuffixed
// default and is written as no field at all, the way every other launch writes
// it.
func putReviewTask(t *testing.T, f *cloudFixture, id, account string) {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	spec := firstRunSpec(id)
	spec.OAuthToken = account
	if err := runstore.Open(b, appSlug, id).CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
}

// putReviewSignature writes the sidecar beside a review artifact, signed the
// way the stand-in service signs: over the artifact's exact bytes, framed with
// the repository and the review run.
func putReviewSignature(t *testing.T, f *cloudFixture, id, repository, run string, data []byte) {
	t.Helper()
	putBuildObject(t, f, "runs/"+appSlug+"/"+id+"/"+runstore.ArtifactPrefix+runner.ReviewSignName,
		[]byte(fixBriefSign(repository, run, data)+"\n"))
}

// fixFirstArtifact is a minimal artifact of the shape the review job writes: a
// fix first verdict with one blocking issue, which is the input a fix round's
// brief is built from.
func fixFirstArtifact(id string) runner.ReviewArtifact {
	return runner.ReviewArtifact{
		ReviewRun:    id,
		Repository:   appSlug,
		PR:           7,
		HeadSHA:      strings.Repeat("a", 40),
		Base:         "main",
		Reviewer:     runner.ReviewReviewer{Account: "acme-personal", Model: "claude-opus-5-5"},
		Verdict:      "fix first",
		Overview:     "one issue must be fixed before this merges",
		Strengths:    []string{"the tests are clear"},
		Security:     "nothing new is reachable",
		Performance:  "no hot path is touched",
		TestCoverage: "the new branch is covered",
		Issues: []runner.ReviewIssue{{
			Severity: "blocker",
			Class:    "correctness",
			File:     "internal/x/y.go",
			Line:     42,
			Summary:  "the lock is released before the write",
			Fix:      "hold the lock across the write",
			Evidence: "the hunk at internal/x/y.go:42",
		}},
	}
}

// TestFixBriefCarriesTheFindingsAndNamesTheReviewRun is CSR5's core, and F20's
// gap closed: a fix round launched with --review-run carries the review run's
// own issues in its brief — each one's severity, class, file:line, summary and
// fix — and names the review run it answers, with no person copying anything
// between the artifact and the run (D887, spec §6).
func TestFixBriefCarriesTheFindingsAndNamesTheReviewRun(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	reviewID := wallRunIDAt(0, "121500", "5eed")
	setFixBriefHead(t)
	putReviewArtifact(t, f, reviewID, fixFirstArtifact(reviewID))

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--review-run", reviewID, "--json", "also rename x"); err != nil {
		t.Fatalf("a fix round carrying the findings of %s: %v", reviewID, err)
	}
	spec := readSpec(t, f, fuID)
	for _, want := range []string{
		reviewID,                                // the review run is named
		"also rename x",                         // the launcher's own TEXT survives
		"the lock is released before the write", // the summary
		"hold the lock across the write",        // the suggested fix
		"internal/x/y.go:42",                    // the file and line
		"blocker", "correctness",                // the severity and the class
	} {
		if !strings.Contains(spec.Task, want) {
			t.Errorf("the fix round's brief does not carry %q:\n%s", want, spec.Task)
		}
	}
	// The brief is the follow-up's instructions, which is what the runner hands
	// the implementing session; nothing else of the review travels with the
	// task, so the findings cannot reach a reader that never reads them.
	if calls := f.run.RunRequests(); len(calls) != 1 {
		t.Fatalf("the launch asked Cloud Run for %d executions, want 1", len(calls))
	}
}

// TestFixBriefIsTheSameWhenTheLaunchIsRepeated: the findings are part of the
// task this launch stores, and repeating --run-id is the one way a launcher
// that is unsure whether its launch went through reports it instead of starting
// another. So the brief has to be the same bytes on the repeat — the block's
// own delimiter included — or the second call is refused as a different task
// and the repeat a person relies on stops working.
func TestFixBriefIsTheSameWhenTheLaunchIsRepeated(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	reviewID := wallRunIDAt(0, "121900", "9eed")
	setFixBriefHead(t)
	putReviewArtifact(t, f, reviewID, fixFirstArtifact(reviewID))

	args := []string{"run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--review-run", reviewID, "also rename x"}
	if _, _, err := execute(t, args...); err != nil {
		t.Fatalf("a fix round carrying the findings of %s: %v", reviewID, err)
	}
	first := readSpec(t, f, fuID)
	if _, _, err := execute(t, args...); err != nil {
		t.Fatalf("repeating the launch of %s: %v", fuID, err)
	}
	if again := readSpec(t, f, fuID); again.Task != first.Task {
		t.Errorf("the repeated launch did not find the brief it stored:\n%s\n---\n%s", first.Task, again.Task)
	}
	if calls := f.run.RunRequests(); len(calls) != 1 {
		t.Fatalf("the repeat asked Cloud Run for %d executions, want 1", len(calls))
	}
}

// TestFindingsFromAnUnreadableArtifactRefuseTheLaunch is spec §6's posture at
// the launcher: a missing or unreadable verdict is never carried into a brief.
// A fix round whose findings nobody can read would be launched to fix
// something unnamed, so the launch is refused before anything is written — and
// the refusal names the review run, which is the only thing the operator has
// to look at.
func TestFindingsFromAnUnreadableArtifactRefuseTheLaunch(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))

	// A review run that wrote no artifact: still going, or a run that is not a
	// review at all.
	missing := wallRunIDAt(0, "121600", "6eed")
	wantFindingsRefused(t, f, missing, "has no review artifact")

	// An artifact the reader refuses: a truncated or otherwise unreadable
	// verdict is an infra fault, never a short review.
	broken := wallRunIDAt(0, "121700", "7eed")
	putBuildObject(t, f, "runs/"+appSlug+"/"+broken+"/"+runstore.ArtifactPrefix+runner.ReviewArtifactName, []byte(`{"schema_version":1,"review_run":"`+broken+`"`))
	wantFindingsRefused(t, f, broken, "has no readable review artifact")
}

// TestFindingsFromAnArtifactOfSomethingElseRefuseTheLaunch: the path a
// reference names is not evidence of what the artifact inside it claims, and
// the brief's own sentence calls the findings "this pull request"'s. So each of
// the artifact's three claims about what it is — the review run, the
// repository, the pull request — is checked against this launch, and a
// disagreement refuses rather than carrying one pull request's findings into
// another's fix round. The refusal names the value that differs.
func TestFindingsFromAnArtifactOfSomethingElseRefuseTheLaunch(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))

	// A review of another pull request of the same repository.
	otherPR := wallRunIDAt(0, "122000", "a0ed")
	art := fixFirstArtifact(otherPR)
	art.PR = 8
	putReviewArtifact(t, f, otherPR, art)
	wantFindingsRefused(t, f, otherPR, "#8")

	// A review of another repository, stored where this one's would be.
	otherRepo := wallRunIDAt(0, "122100", "a1ed")
	art = fixFirstArtifact(otherRepo)
	art.Repository = "other/repo"
	putReviewArtifact(t, f, otherRepo, art)
	wantFindingsRefused(t, f, otherRepo, "other/repo")

	// An artifact that names a review run other than the one read.
	otherRun := wallRunIDAt(0, "122200", "a2ed")
	art = fixFirstArtifact(otherRun)
	art.ReviewRun = wallRunIDAt(0, "122300", "a3ed")
	putReviewArtifact(t, f, otherRun, art)
	wantFindingsRefused(t, f, otherRun, art.ReviewRun)
}

// wantFindingsRefused launches a fix round carrying the findings of the review
// ref (a run id, or <repo-slug>/<run-id>) and wants a refusal that names ref and
// carries want, with no execution started: a refusal is a launch that did not
// happen, not one whose job failed.
func wantFindingsRefused(t *testing.T, f *cloudFixture, ref, want string) {
	t.Helper()
	before := len(f.run.Executions())
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--review-run", ref)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), want) {
		t.Fatalf("--review-run %s: err = %v, want exit 1 with %q", ref, err, want)
	}
	if !strings.Contains(err.Error(), ref) {
		t.Errorf("the refusal does not name the review run %s: %v", ref, err)
	}
	if after := len(f.run.Executions()); after != before {
		t.Fatalf("--review-run %s refused and still started %d executions", ref, after-before)
	}
}

// TestReviewRunFlagNeedsAPullRequest: --review-run carries a review's findings
// into a FIX ROUND's brief, and a fix round is a follow-up, so the flag is
// meaningless — and refused — everywhere else: without --pr there is no pull
// request to fix, and with a mode: review recipe the launch is a review rather
// than a fix. A launcher that accepted either would silently drop the flag and
// start a run whose brief carries nothing.
func TestReviewRunFlagNeedsAPullRequest(t *testing.T) {
	f := newCloudFixture(t)
	reviewID := wallRunIDAt(0, "121800", "8eed")
	putReviewArtifact(t, f, reviewID, fixFirstArtifact(reviewID))

	wantRefused(t, f, "needs --pr", "run", "--repo", "acme/app", "--review-run", reviewID, "do a thing")
	wantRefused(t, f, "reviews a pull request", "run", "--repo", "acme/app", "--pr", "7", "--recipe", "review-only", "--review-run", reviewID)

	// A reference to another repository's review is refused too: the artifact
	// would be read from the path the reference names, and the brief would
	// carry findings about code this fix round is not for.
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	wantFindingsRefused(t, f, mustSlug("github", "other/app")+"/"+reviewID, "is a review of")
}

// TestLaunchOutputShortID: the line a launch prints names the run by the four
// characters every surface shows (D1706) — the reporter's step, and the hint
// a --retry of an already-launched run adds. The branch line keeps the full
// ID, which is what a branch is (D1705), and --json keeps the whole document
// (F8).
func TestLaunchOutputShortID(t *testing.T) {
	newCloudFixture(t)
	t.Chdir(t.TempDir())
	const id = "20260927-100000-abcd"
	out, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitN(out, "\n", 3)
	if want := markDone + " launch " + task.ShortRun(id); lines[0] != want {
		t.Fatalf("the launch line = %q, want %q", lines[0], want)
	}
	if len(lines) < 2 || !strings.Contains(lines[1], "fugaro/"+id) {
		t.Errorf("the branch line = %q, want the full run ID in the branch", lines[1])
	}

	// --json is the machine's: the run and its ID stay whole (F8, D1705).
	js, _, err := execute(t, "run", "--json", "--repo", "acme/app", "--run-id", id, "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	var res launchResult
	if err := json.Unmarshal([]byte(js), &res); err != nil {
		t.Fatal(err)
	}
	if res.Run != appSlug+"/"+id || res.RunID != id {
		t.Errorf("--json's run = %q, %q, want the full IDs", res.Run, res.RunID)
	}

	// The refusal a --retry of an already-started run is answered with names
	// the run the short way too (D1706), the way every surface does.
	_, _, err = execute(t, "run", "--retry", id)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "run "+task.ShortRun(id)+" has already started") {
		t.Fatalf("the --retry refusal = %v, want the run named short", err)
	}
}

// TestRetryEndingRefused: `run --retry` launches a stored task, so it takes a
// full run ID or <slug>/<run-id> and never an ending (D1705, O4): a run minted
// by an ending the bucket cannot vouch for must not be launched.
func TestRetryEndingRefused(t *testing.T) {
	newCloudFixture(t)
	t.Chdir(t.TempDir())
	_, _, err := execute(t, "run", "--retry", "3bb2")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "neither <repo-slug>/<run-id> nor a run ID") {
		t.Fatalf("run --retry 3bb2 = %v, want the malformed-reference refusal", err)
	}
}

// TestReviewRunEndingRefused: --review-run carries a stored review's findings
// into a fix round, so it names a run in full like --retry does (D1705, O4).
func TestReviewRunEndingRefused(t *testing.T) {
	newCloudFixture(t)
	t.Chdir(t.TempDir())
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--review-run", "3bb2", "fix it")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--review-run \"3bb2\" must look like") {
		t.Fatalf("run --review-run 3bb2 = %v, want the shape refusal", err)
	}
}

// TestReviewShowEndingRefused: `review show` reads one run's verdict artifact,
// so its RUN is <repo-slug>/<run-id> and an ending is refused (SR14 leaves it
// with locateRun's family rather than resolveRun's).
func TestReviewShowEndingRefused(t *testing.T) {
	newCloudFixture(t)
	_, _, err := execute(t, "review", "show", "3bb2")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "<repo-slug>/<run-id>") {
		t.Fatalf("review show 3bb2 = %v, want the malformed-reference refusal", err)
	}
}

// TestRunIDFlagKeepsFullID: --run-id is an identifier the bucket and the
// launcher's idempotency read, so it stays a full run ID (D1705): an ending
// there would name a run nothing minted.
func TestRunIDFlagKeepsFullID(t *testing.T) {
	newCloudFixture(t)
	t.Chdir(t.TempDir())
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "3bb2", "Add a feature")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "must look like 20260926-221530-a1b2") {
		t.Fatalf("run --run-id 3bb2 = %v, want the shape refusal", err)
	}
}

// TestLaunchWithoutCheckoutInAnAgentSessionIsRefusedBeforeAnyRead is spec.md
// §5 and D902: the token a source-3 read presents is the OPERATOR's own, so a
// coding agent's session — where that value would be minted inside an agent's
// process — is refused, and refused before anything is read: no identity is
// minted, no service is called, no forge is asked. The refusal is the shared
// one, in this command's own words, and the way out it names is the checkout:
// from the repository's own checkout the document comes out of the objects and
// no credential is involved at all.
func TestLaunchWithoutCheckoutInAnAgentSessionIsRefusedBeforeAnyRead(t *testing.T) {
	f := newProjectJobFixture(t)
	s := newServiceReadFixture(t)
	s.use(t, f.cloudFixture)
	isolateCache(t)
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	t.Setenv(agentenv.AgentMarkers[0], "1")

	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261110-130006-aaaa", "Add a feature")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want a user error", err)
	}
	for _, want := range []string{"fugaro run", "coding agent's session", "fugaro.yaml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if mints, reads := s.counts(); mints != 0 || reads != 0 {
		t.Errorf("a launch refused in an agent's session made %d mint(s) and %d read(s), want none: the refusal comes before anything is read", mints, reads)
	}
	if calls := f.run.RunRequests(); len(calls) != 0 {
		t.Errorf("the refused launch asked Cloud Run for %d job(s): %+v", len(calls), calls)
	}
}

// TestLaunchWithoutCheckoutInAnAgentSessionWithoutAServiceNamesTheCheckout is
// the order of the two refusals, and it is the catalog's (catalogProviderEnv): a
// value is refused where it would actually be read. An installation with no
// credentials service has no read to refuse, so an agent's session gets the
// no-service line rather than the terminal-window one — and that line's way out,
// the repository's own checkout, is one an agent can take.
func TestLaunchWithoutCheckoutInAnAgentSessionWithoutAServiceNamesTheCheckout(t *testing.T) {
	newProjectJobFixture(t).cloudFixture.noCredentialsService(t)
	isolateCache(t)
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	t.Setenv(agentenv.AgentMarkers[0], "1")

	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261110-130007-bbbb", "Add a feature")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want a user error", err)
	}
	if !strings.Contains(err.Error(), "this installation has no credentials service") {
		t.Errorf("the refusal is not the no-service one: %v", err)
	}
	if strings.Contains(err.Error(), "coding agent's session") {
		t.Errorf("an installation with no credentials service has no read to refuse, so the agent-session refusal is not the one to give: %v", err)
	}
}
