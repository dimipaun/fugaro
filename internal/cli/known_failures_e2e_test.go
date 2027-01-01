package cli

//fugaro:labels run

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testreg"
)

// fakeActions is GitHub Actions with one red CI run of acme/app whose report
// fails TestA, behind the token the mint stand-in hands out.
func fakeActions(t *testing.T, token string) {
	t.Helper()
	var report bytes.Buffer
	zw := zip.NewWriter(&report)
	w, err := zw.Create("junit.xml")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(w, `<testsuite name="p"><testcase classname="p" name="TestA"><failure/></testcase></testsuite>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blob" {
			_, _ = w.Write(report.Bytes())
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/app/actions/workflows/ci/runs":
			if r.URL.Query().Get("event") != "push" {
				fmt.Fprint(w, `{"workflow_runs":[]}`)
				return
			}
			fmt.Fprint(w, `{"workflow_runs":[{"id":1,"head_sha":"abc1234","event":"push","status":"completed","conclusion":"failure","created_at":"2026-09-27T01:00:00Z","head_repository":{"full_name":"acme/app"}}]}`)
		case "/repos/acme/app/actions/runs/1/artifacts":
			fmt.Fprintf(w, `{"artifacts":[{"id":5,"name":"fugaro-junit","size_in_bytes":%d}]}`, report.Len())
		case "/repos/acme/app/actions/artifacts/5/zip":
			http.Redirect(w, r, "/blob", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	was := serviceReadGitHubAPIURL
	serviceReadGitHubAPIURL = srv.URL
	t.Cleanup(func() { serviceReadGitHubAPIURL = was })
}

func TestKnownFailuresEndToEnd(t *testing.T) {
	const id = "20260927-100000-abcd"
	f := newCloudFixture(t)
	projectJobCheckoutYAML(t, projectJobRepoYAML+"    known_failures: { workflow: ci, max: 2 }\n")
	mint := startReadMintStandInTLS(t)
	f.appendConfig(t, "credentials_service: { url: "+mint.url+" }\n")
	was := serviceReadIdentity
	serviceReadIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: identityTokenFixture}, nil
	}
	t.Cleanup(func() { serviceReadIdentity = was })
	fakeActions(t, mint.token)

	if _, errOut, err := execute(t, "run", "--repo", "acme/app", "--ref", "main", "--run-id", id, "Add a feature"); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	k := readSpec(t, f, id).KnownFailures
	if k == nil || k.Commit != "abc1234" || !slices.Equal(k.Tests, []string{"p.TestA"}) {
		t.Fatalf("known_failures = %+v", k)
	}
	if !slices.Contains(mint.paths, "/v1/github/person-actions-token") {
		t.Fatalf("minted at %v", mint.paths)
	}
}

// daemonKnownFailures is a profiles installation whose repository document, read
// at the ref, has known_failures at max 2.
func daemonKnownFailures(t *testing.T) *launcherProfilesFixture {
	t.Helper()
	f := newLauncherProfilesFixture(t)
	was := readRepoConfigAtRef
	readRepoConfigAtRef = func(context.Context, *cloudEnv, string, string) ([]byte, error) {
		return []byte(projectJobRepoYAML + "    known_failures: { workflow: ci, max: 2 }\n"), nil
	}
	t.Cleanup(func() { readRepoConfigAtRef = was })
	return f
}

// daemonCIRead swaps the reader for one answering the current *tests.
func daemonCIRead(t *testing.T, tests *[]string) {
	t.Helper()
	was := readKnownFailures
	readKnownFailures = func(context.Context, *cloudEnv, string, string, string) (testreg.Failures, error) {
		return testreg.Failures{Commit: "abc1234", RanAt: time.Unix(1, 0).UTC(), Tests: *tests}, nil
	}
	t.Cleanup(func() { readKnownFailures = was })
}

func TestKnownFailuresDaemonLaunch(t *testing.T) {
	f := daemonKnownFailures(t)
	tests := []string{"a", "b", "c"}
	daemonCIRead(t, &tests)
	ctx := context.Background()
	l := f.launcher(t)
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "land it", Repo: "acme/app", Recipe: "standard", Brief: "Do it."}

	var held *orchestrator.LaunchHeld
	if err := l.CheckLaunch(ctx, spec); !errors.As(err, &held) || !held.CycleGoesOn || !strings.Contains(held.By, "3 failing CI tests") || len(err.Error()) > 140 {
		t.Fatalf("over the limit: %v", err)
	}
	l.newCycle()
	tests = []string{"a"}
	if err := l.CheckLaunch(ctx, spec); err != nil {
		t.Fatal(err)
	}
	const id = "20261109-101500-abcd"
	if _, err := l.Launch(ctx, spec, id); err != nil {
		t.Fatal(err)
	}
	ts, err := f.runStore(t, id).ReadTask(ctx)
	if err != nil || ts.KnownFailures == nil || !slices.Equal(ts.KnownFailures.Tests, []string{"a"}) {
		t.Fatalf("task %+v, %v", ts, err)
	}
}

// The daemon mints its CI read as the orchestrator, not as the person.
func TestKnownFailuresDaemonIdentity(t *testing.T) {
	mint := startReadMintStandIn(t)
	fakeActions(t, mint.token)
	f := daemonKnownFailures(t)
	l := f.launcher(t)
	l.env.lc.CredentialsService.URL = mint.url
	l.env.ciIdentity = func(context.Context, string) (string, error) { return identityTokenFixture, nil }
	got, err := readKnownFailures(context.Background(), l.env, "acme/app", "ci", "main")
	if err != nil || !slices.Equal(got.Tests, []string{"p.TestA"}) || !slices.Equal(mint.auth, []string{"Bearer " + identityTokenFixture}) {
		t.Fatalf("%+v, %v, auth %d", got, err, len(mint.auth))
	}
}

// An over-limit resume starts nothing and is tried again with a backoff.
func TestKnownFailuresDaemonResume(t *testing.T) {
	pf := daemonKnownFailures(t)
	tests := []string{}
	daemonCIRead(t, &tests)
	ctx := context.Background()
	f := &daemonFixture{launcherFixture: pf.launcherFixture, ctx: ctx, cancel: func() {}}
	d, _ := f.daemon(t, "")
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen})
	tests = []string{"a", "b", "c"}

	pass := func() orchestrator.ResumeOutcome {
		out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
		if err != nil || out.Resumed != 0 {
			t.Fatalf("resumed %d, %v", out.Resumed, err)
		}
		return out
	}
	if out := pass(); len(out.Refused) != 1 || !strings.Contains(out.Refused[0].Error(), "then resume") {
		t.Fatalf("refused %v", out.Refused)
	}
	if by := f.resumedRun(t, p.run); by != "" {
		t.Fatalf("a task was written for %s", by)
	}
	pass() // the first retry is the next tick's, and says nothing new
	if out := pass(); len(out.Refused) != 0 {
		t.Fatalf("no backoff: %v", out.Refused)
	}
}

// One cycle reads a repository's CI once, errors included, and its reads share
// one short budget; the next cycle reads again.
func TestKnownFailuresDaemonReadsOncePerCycle(t *testing.T) {
	f := daemonKnownFailures(t)
	var reads int
	var readErr error
	was := readKnownFailures
	readKnownFailures = func(ctx context.Context, _ *cloudEnv, _, _, _ string) (testreg.Failures, error) {
		reads++
		if d, ok := ctx.Deadline(); !ok || time.Until(d) > ciCycleBudget {
			t.Errorf("the read is not held to the cycle's budget: %v", time.Until(d))
		}
		return testreg.Failures{Tests: []string{"a", "b", "c"}}, readErr
	}
	t.Cleanup(func() { readKnownFailures = was })
	ctx := context.Background()
	l := f.launcher(t)

	check := func(item string) error {
		return l.CheckLaunch(ctx, orchestrator.Spec{ItemID: item, Title: "land it", Repo: "acme/app", Recipe: "standard", Brief: "Do it."})
	}
	l.newCycle()
	var held *orchestrator.LaunchHeld
	for _, item := range []string{"wi-1", "wi-2", "wi-3"} {
		if err := check(item); !errors.As(err, &held) {
			t.Fatalf("%s: %v", item, err)
		}
	}
	if reads != 1 {
		t.Fatalf("%d reads in one cycle, want 1", reads)
	}
	l.newCycle()
	readErr = errors.New("403 Forbidden")
	for _, item := range []string{"wi-1", "wi-2"} {
		if err := check(item); err != nil {
			t.Fatal(err)
		}
	}
	if reads != 2 {
		t.Fatalf("%d reads after a second cycle that fails, want 2", reads)
	}
}

// A re-issue never starts a stored task whose list CI has since changed: a test
// fixed meanwhile would be excused.
func TestKnownFailuresReissueOfAStoredTask(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		now        []string
		readErr    error
		justStored bool
		stale      bool
	}{
		"fixed since":                      {now: nil, stale: true},
		"another test":                     {now: []string{"b"}, stale: true},
		"the same tests at a new commit":   {now: []string{"a"}},
		"CI unreadable":                    {readErr: errors.New("no CI")},
		"changed right after it is stored": {now: []string{"b"}, justStored: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := daemonKnownFailures(t)
			read, readErr := testreg.Failures{Commit: "abc1234", RanAt: time.Unix(1, 0).UTC(), Tests: []string{"a"}}, error(nil)
			was := readKnownFailures
			readKnownFailures = func(context.Context, *cloudEnv, string, string, string) (testreg.Failures, error) {
				return read, readErr
			}
			t.Cleanup(func() { readKnownFailures = was })
			spec := orchestrator.Spec{ItemID: "wi-1", Title: "land it", Repo: "acme/app", Recipe: "standard", Brief: "Do it.", Kind: orchestrator.IntentRun}
			stored, err := f.launcher(t).PrepareTask(ctx, spec, fuID)
			if err != nil {
				t.Fatal(err)
			}
			before := rawTask(t, f.launcherFixture, fuID)
			spec.Base, spec.TaskDigest, spec.JustStored = stored.Base, stored.Digest, tc.justStored
			read, readErr = testreg.Failures{Commit: "def5678", RanAt: time.Unix(2, 0).UTC(), Tests: tc.now}, tc.readErr

			_, err = f.launcher(t).Launch(ctx, spec, fuID)
			starts := 1
			if tc.stale {
				starts = 0
			}
			var held *orchestrator.LaunchHeld
			if errors.Is(err, orchestrator.ErrStaleTask) != tc.stale || (err == nil) == tc.stale || tc.stale && !errors.As(err, &held) || len(f.run.Executions()) != starts {
				t.Fatalf("err = %v, %d executions", err, len(f.run.Executions()))
			}
			if string(rawTask(t, f.launcherFixture, fuID)) != string(before) {
				t.Error("the stored task was rewritten")
			}
		})
	}
	if err := followUpAttemptErr(fmt.Errorf("run x: %w", orchestrator.ErrStaleTask)); errors.Is(err, orchestrator.ErrFollowUpBusy) {
		t.Errorf("a stale follow-up ends after 24h: %v", err)
	}
}

// staleTaskDaemon is a daemon whose hour-old attempt stored a task with the list
// "a", and the tick that finds it. CI's list is *tests from here on.
func staleTaskDaemon(t *testing.T, tests *[]string) (*daemonFixture, *orchestrator.Tick) {
	t.Helper()
	pf := daemonKnownFailures(t)
	*tests = []string{"a"}
	daemonCIRead(t, tests)
	ctx := context.Background()
	f := &daemonFixture{launcherFixture: pf.launcherFixture, ctx: ctx, cancel: func() {}}
	d, _ := f.daemon(t, "")
	tick := f.tickFor(t, d)
	now := f.serverNow(t)
	w := approvedItem("wi-1", now.Add(-time.Hour))
	stored, err := f.launcher(t).PrepareTask(ctx, orchestrator.SpecOf(w), fuID)
	if err != nil {
		t.Fatal(err)
	}
	w.Phase, w.RunID, w.Attempts = orchestrator.PhaseRunning, fuID, 1
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{w},
		Intents: []orchestrator.Intent{{ID: "wi-1:1", RunID: fuID, SpecDigest: specDigest(w), ApprovalAt: w.Approved.At, At: now.Add(-time.Hour),
			Kind: orchestrator.IntentRun, Base: stored.Base, TaskDigest: stored.Digest}},
	})
	return f, tick
}

// The daemon's whole turn: one attempt, a new run, the list as CI has it now.
func TestKnownFailuresDaemonReplacesAStaleTask(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		now   []string
		begun bool
		down  bool
	}{
		"the list changed":                         {now: []string{"b"}},
		"begun before, and the list matches again": {now: []string{"a"}, begun: true},
		"begun before, and CI is unreadable":       {begun: true, down: true},
	} {
		t.Run(name, func(t *testing.T) {
			var tests []string
			f, tick := staleTaskDaemon(t, &tests)
			tests = tc.now
			if tc.begun {
				if err := f.runStore(t, fuID).MarkReplaced(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if tc.down {
				readKnownFailures = func(context.Context, *cloudEnv, string, string, string) (testreg.Failures, error) {
					return testreg.Failures{}, errors.New("no CI")
				}
			}
			if _, err := tick.Step(ctx); err != nil {
				t.Fatal(err)
			}
			it := f.intent(t, "wi-1:1")
			if it.RunID == fuID || string(it.TaskDigest) != task.Digest(rawTask(t, f.launcherFixture, it.RunID)) || len(f.run.Executions()) != 1 {
				t.Fatalf("intent %+v, %d executions", it, len(f.run.Executions()))
			}
			var got []string
			if k := readSpec(t, f.cloudFixture, it.RunID).KnownFailures; k != nil {
				got = k.Tests
			}
			if !slices.Equal(got, tc.now) {
				t.Errorf("known_failures = %q", got)
			}
			if replaced, err := f.runStore(t, fuID).Replaced(ctx); err != nil || !replaced {
				t.Errorf("the old run may still start: %v, %v", replaced, err)
			}
		})
	}
}

func TestKnownFailuresDaemonKeepsACancel(t *testing.T) {
	var tests []string
	f, tick := staleTaskDaemon(t, &tests)
	if _, errOut, err := execute(t, "cancel", fuID); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	tests = []string{"b"}
	if _, err := tick.Step(context.Background()); err == nil || !strings.Contains(err.Error(), "was cancelled") {
		t.Errorf("err = %v", err)
	}
	if it := f.intent(t, "wi-1:1"); it.RunID != fuID || len(f.run.Executions()) != 0 {
		t.Fatalf("intent %+v, %d executions", it, len(f.run.Executions()))
	}
}

// A replaced run is a cancelled one to whoever else would start it.
func TestKnownFailuresReplacedRunStartsNowhere(t *testing.T) {
	ctx := context.Background()
	f := newLauncherFixture(t)
	spec := storedDigest(t, f, orchestrator.IntentRun)
	if err := f.runStore(t, fuID).MarkReplaced(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.resident(t).Launch(ctx, spec, fuID); err == nil || !strings.Contains(err.Error(), "was cancelled") || len(f.run.Executions()) != 0 {
		t.Errorf("the resident: %v, %d executions", err, len(f.run.Executions()))
	}
	if _, _, err := execute(t, "run", "--retry", fuID); err == nil || !strings.Contains(err.Error(), "was cancelled") || len(f.run.Executions()) != 0 {
		t.Errorf("a retry by hand: %v, %d executions", err, len(f.run.Executions()))
	}
}

// A replacement whose commit was lost is a newer run on the pull request, and
// does not end the follow-up it was for.
func TestKnownFailuresUnusedReplacementBlocksNoFollowUp(t *testing.T) {
	ctx := context.Background()
	f := newLauncherFixture(t)
	// Older than every run below, whatever the hour: rows are ordered by start.
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-48*time.Hour))
	spec := residentFieldSpec()
	spec.Kind, spec.PR, spec.External = orchestrator.IntentFollowUp, kindPR, ""
	l := &orchestratorFollowUpLauncher{base: f.launcher(t)}
	prepare := func(id string) orchestrator.StoredTask {
		t.Helper()
		stored, err := l.PrepareFollowUp(ctx, orchestrator.FollowUpRequest{RunID: id, Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		return stored
	}
	first := prepare(fuID)
	if err := f.runStore(t, fuID).MarkReplaced(ctx); err != nil {
		t.Fatal(err)
	}
	unused := wallRunIDAt(0, "000100", "ffff")
	prepare(unused)
	if !readSpec(t, f.cloudFixture, unused).PreviousRunNewest {
		t.Error("the replaced run hides the run the follow-up continues")
	}
	again := spec
	again.Base, again.TaskDigest = first.Base, first.Digest
	if err := l.LaunchFollowUp(ctx, orchestrator.FollowUpRequest{RunID: fuID, Spec: again}); !errors.Is(err, orchestrator.ErrStaleTask) || errors.Is(err, orchestrator.ErrFollowUpRefused) {
		t.Fatalf("err = %v", err)
	}
	next := wallRunIDAt(0, "000200", "eeee")
	stored := prepare(next)
	again.Base, again.TaskDigest, again.JustStored = stored.Base, stored.Digest, true
	if err := l.LaunchFollowUp(ctx, orchestrator.FollowUpRequest{RunID: next, Spec: again}); err != nil || len(f.run.Executions()) != 1 {
		t.Errorf("%v, %d executions", err, len(f.run.Executions()))
	}
}
