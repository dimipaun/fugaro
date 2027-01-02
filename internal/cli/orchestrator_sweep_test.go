package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"

	"google.golang.org/api/googleapi"
)

// TestSweepOverTheRealRunView: a run whose execution cannot be read is left
// alone inside its limit and goes to a person past it, in the health document
// too.
func TestSweepOverTheRealRunView(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	ctx := context.Background()
	s := f.runStore(t, cs.runID)
	l, err := s.ReadLaunch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	l.Execution = strings.Replace(l.Execution, "/locations/"+f.run.Region+"/", "/locations/us-central1/", 1)
	l.LaunchedAt = f.now
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutFile(ctx, "launch.json", data, "application/json"); err != nil {
		t.Fatal(err)
	}
	deadline := f.now.Add(time.Hour)
	if err := s.WriteRecord(ctx, &runstore.Record{Version: 1, RunID: cs.runID, Execution: "exec-1", Status: runstore.StatusRunning,
		Stage: "implement", Outcome: runstore.OutcomeNone, StartedAt: f.now, Deadline: &deadline}); err != nil {
		t.Fatal(err)
	}
	cycle := func(after time.Duration) {
		t.Helper()
		f.db.SetClock(func() time.Time { return f.now.Add(after) })
		if err := d.lease.Beat(ctx); err != nil {
			t.Fatal(err)
		}
		_, err := d.tick.Step(ctx)
		if err != nil {
			t.Fatal(err)
		}
		d.writeHealth(ctx, err)
	}
	cycle(time.Hour)
	if n := len(f.state(t).Decisions); n != 0 {
		t.Fatalf("%d questions inside the limit", n)
	}
	cycle(time.Hour + 16*time.Minute)
	q := f.state(t).Decisions
	if len(q) != 1 || !orchestrator.OverdueQuestion(q[0].ID) || !strings.Contains(q[0].Question, "us-central1") {
		t.Fatalf("questions %+v", q)
	}
	if w := f.item(t, cs.item.ID); w.Phase != orchestrator.PhaseRunning {
		t.Errorf("the item is %s", w.Phase)
	}
	out, _, err := runOrchestrator(t, "", "orchestrator", "health", "--json")
	if err != nil {
		t.Fatal(err)
	}
	orchestratorDocMatchesSchema(t, out)
	if !strings.Contains(out, `"overdue": true`) || !strings.Contains(out, "answer "+q[0].ID) {
		t.Errorf("health:\n%s", out)
	}
}

// TestSweepFindsAnExecutionWithNoRecord: a launch cut before launch.json is
// written leaves a run going, which must not be given up.
func TestSweepFindsAnExecutionWithNoRecord(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	find := launchedExecutions{env: d.env}
	if going, err := find.RunGoing(context.Background(), cs.runID); err != nil || !going {
		t.Errorf("the run's own execution: %v, %v", going, err)
	}
	if going, err := find.RunGoing(context.Background(), "20261109-101500-abcd"); err != nil || going {
		t.Errorf("another run's id: %v, %v", going, err)
	}
	// The same execution fills a project of one, and the refusal says so.
	setMaxParallel(t, 1)
	_, err := f.launcher(t).Launch(context.Background(), orchestrator.Spec{ItemID: "wi-2", Title: "another", Repo: "acme/app", Recipe: "standard", Brief: "Do it."}, "20261109-101500-abcd")
	var held *orchestrator.LaunchHeld
	if !errors.As(err, &held) || held.By != "a full project" || err.Error() != "1 runs active; max_parallel is 1" {
		t.Errorf("a full project refused with %v", err)
	}
}

// TestDaemonFencesAnAttemptItCloses: a run another launcher is starting is an
// error, and one nobody starts can start no more.
func TestDaemonFencesAnAttemptItCloses(t *testing.T) {
	f, d, cs := crashDaemon(t, true, false)
	s := f.runStore(t, cs.runID)
	claimed, _, err := s.Claim(t.Context(), "another launcher", time.Now())
	if err != nil || !claimed {
		t.Fatalf("taking the claim: %v %v", claimed, err)
	}
	if stopped, err := d.tick.Fence(t.Context(), cs.item.Repo, cs.runID); err == nil || stopped {
		t.Errorf("a starting run with no marker: stopped %v, %v", stopped, err)
	}
	if err := d.env.bucket.Delete(t.Context(), s.ClaimKey()); err != nil {
		t.Fatal(err)
	}
	if stopped, err := d.tick.Fence(t.Context(), cs.item.Repo, cs.runID); err != nil || !stopped {
		t.Fatalf("a run nobody starts: stopped %v, %v", stopped, err)
	}
	if on, err := s.CancelRequested(t.Context()); err != nil || !on {
		t.Errorf("the run was not told to stop: %v", err)
	}
	if ok, _, err := s.Claim(t.Context(), "another launcher", time.Now()); err != nil || !ok {
		t.Fatalf("taking the claim: %v %v", ok, err)
	}
	if stopped, err := d.tick.Fence(t.Context(), cs.item.Repo, cs.runID); err == nil || !stopped {
		t.Error("a run that is starting was taken for one that never will")
	}
	// The repository has left the config: the run is where its task was stored.
	if _, err := d.tick.Fence(t.Context(), "acme/gone", cs.runID); err == nil {
		t.Error("a run of an unlisted repository that is starting was taken for one that never will")
	}
	if _, err := d.tick.Fence(t.Context(), "acme/gone", "20261109-101500-abcd"); err != nil {
		t.Errorf("a run with no task anywhere: %v", err)
	}
}

func TestRunDeadline(t *testing.T) {
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	launch := &runstore.Launch{LaunchedAt: at}
	rec := func(d time.Duration) *runstore.Record {
		end := at.Add(d)
		return &runstore.Record{StartedAt: at, Deadline: &end}
	}
	resume := &runstore.PauseNode{ResumeAt: at.Add(10 * time.Hour).UnixMilli()}
	for name, c := range map[string]struct {
		l     *runstore.Launch
		rec   *runstore.Record
		pause *runstore.PauseNode
		clear time.Time
		want  time.Duration
	}{
		"its own limit":              {launch, rec(5 * time.Hour), nil, time.Time{}, 5 * time.Hour},
		"no record":                  {launch, nil, nil, time.Time{}, unrecordedRunLimit},
		"no deadline recorded":       {nil, &runstore.Record{StartedAt: at}, nil, time.Time{}, unrecordedRunLimit},
		"a forged one":               {launch, rec(1000 * time.Hour), nil, time.Time{}, backend.MaxRunTime + backend.TaskTimeoutSlack},
		"paused":                     {launch, rec(2 * time.Hour), resume, time.Time{}, 12 * time.Hour},
		"paused, held past it":       {launch, rec(3 * time.Hour), resume, at.Add(20 * time.Hour), 23 * time.Hour},
		"paused, a hold before it":   {launch, rec(3 * time.Hour), resume, at.Add(9 * time.Hour), 13 * time.Hour},
		"in progress through a hold": {launch, rec(3 * time.Hour), nil, at.Add(20 * time.Hour), 3 * time.Hour},
	} {
		if got := runDeadline(c.l, c.rec, c.pause, c.clear); !got.Equal(at.Add(c.want)) {
			t.Errorf("%s: %s, want %s", name, got.Sub(at), c.want)
		}
	}
	if !runDeadline(nil, nil, nil, at).IsZero() {
		t.Error("a run nothing shows started has a deadline")
	}
}

// cutLaunch starts runID and takes its launch record away, with the claim aged
// past its window: what a launcher that died after the platform's answer leaves.
func cutLaunch(t *testing.T, f *launcherFixture, l *orchestratorLauncher, spec orchestrator.Spec, runID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := l.Launch(ctx, spec, runID); err != nil {
		t.Fatal(err)
	}
	s := f.runStore(t, runID)
	if err := s.DeleteFile(ctx, "launch.json"); err != nil {
		t.Fatal(err)
	}
	old, _ := json.Marshal(runstore.Claim{Holder: "dead/1/1", At: time.Now().Add(-2 * claimTTL)})
	if err := s.PutFile(ctx, "launching", old, "application/json"); err != nil {
		t.Fatal(err)
	}
}

// TestCutLaunchIsNotStartedTwice: every re-issue takes the stale claim over, so
// a launch that is going with no record is found there, twice in a row.
func TestCutLaunchIsNotStartedTwice(t *testing.T) {
	f := newLauncherFixture(t)
	l := f.launcher(t)
	const runID = "20261109-101500-abcd"
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start the run", Repo: "acme/app", Recipe: "standard", Brief: "Start the run."}
	cutLaunch(t, f, l, spec, runID)
	for range 2 {
		_, err := l.Launch(context.Background(), spec, runID)
		var held *orchestrator.LaunchHeld
		if !errors.As(err, &held) || !held.CycleGoesOn || !held.AskPerson || !strings.Contains(err.Error(), "still going") {
			t.Fatalf("a re-issue over a live run answered %v, want it held", err)
		}
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the first launch's own", n)
	}
	// The item's own refusal closes an attempt, so it waits for the run too.
	bad := spec
	bad.Title = "Start  the run"
	if _, err := l.Launch(context.Background(), bad, runID); errors.As(err, new(*orchestrator.ItemRefused)) || !errors.As(err, new(*orchestrator.LaunchHeld)) {
		t.Errorf("a refused item over a live run answered %v, want it held", err)
	}
	for _, x := range f.run.Executions() {
		f.run.SetState(x, backend.StateFailed)
	}
	if _, err := l.Launch(context.Background(), bad, runID); !errors.As(err, new(*orchestrator.ItemRefused)) {
		t.Errorf("a refused item once the run ended: %v", err)
	}
	if got, err := l.Launch(context.Background(), spec, runID); err != nil || got != runID {
		t.Fatalf("once the run ended Launch = %q, %v", got, err)
	}
	if n := len(f.run.Executions()); n != 2 {
		t.Errorf("%d executions, want the attempt started again", n)
	}
}

// TestCutFollowUpIsNotRefusedOverALiveRun: a refusal would close the attempt.
func TestCutFollowUpIsNotRefusedOverALiveRun(t *testing.T) {
	f, l, req := followUpFixture(t)
	ctx := context.Background()
	seedSpec(t, f.cloudFixture, followUpSpec(fuID, rootID, wallRunIDAt(2, "000000", "eeee"), 7), false)
	wantFollowUpRefused(t, f, l, req, "updated")
	old, _ := json.Marshal(runstore.Claim{Holder: "dead/1/1", At: time.Now().Add(-2 * claimTTL)})
	if err := f.runStore(t, fuID).PutFile(ctx, "launching", old, "application/json"); err != nil {
		t.Fatal(err)
	}
	x := f.run.StartWithEnv(testutil.JobNamed(appSlug, "web"), map[string]string{"FUGARO_RUN": appSlug + "/" + fuID})
	f.run.SetState(x, backend.StateRunning)
	wantFollowUpBusy(t, f, l, req, "still going")
	f.run.SetState(x, backend.StateFailed)
	wantFollowUpRefused(t, f, l, req, "updated")
}

// TestCutLaunchKeepsItsClaimAndTask: the refusal leaves the claim for the next
// launch to ask again, and a resume's task for the run that may be reading it.
func TestCutLaunchKeepsItsClaimAndTask(t *testing.T) {
	for name, unreadable := range map[string]bool{"going": false, "unreadable": true} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			env := memEnv(t, f)
			ctx := context.Background()
			spec := raceSpec(t, env)
			spec.Resumes = "20260927-090000-aaaa"
			s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
			now := time.Now()
			if ok, _, err := s.Claim(ctx, "dead/1/1", now.Add(-2*claimTTL)); !ok || err != nil {
				t.Fatal(ok, err)
			}
			f.run.SetState(f.run.StartWithEnv(testutil.JobNamed(appSlug, "web"), map[string]string{"FUGARO_RUN": appSlug + "/" + spec.RunID}), backend.StateRunning)
			want, code := "still going", ExitUserError
			if unreadable {
				env.be = unlistable{env.be}
				want, code = "could not be read", ExitRemoteError
			}
			_, err := launchRun(ctx, env, appSlug, spec, now)
			if err == nil || !strings.Contains(err.Error(), want) || ExitCode(err) != code {
				t.Fatalf("err = %v (exit %d), want %q", err, ExitCode(err), want)
			}
			if n := len(f.run.Executions()); n != 1 {
				t.Errorf("%d executions, want 1", n)
			}
			if c, err := s.ReadClaim(ctx); err != nil || c.Holder != "dead/1/1" {
				t.Errorf("the claim is %+v, %v, want the cut launch's own", c, err)
			}
			if _, err := s.ReadTask(ctx); err != nil {
				t.Errorf("the task is gone: %v", err)
			}
		})
	}
}

type unlistable struct{ backend.Backend }

func (unlistable) List(context.Context, backend.ListFilter) ([]backend.Execution, error) {
	return nil, errors.New("no list")
}

// TestAResumesTaskOutlivesAnotherLaunchsClaim: a retry that starts nothing keeps
// a resume's task and every claim but its own.
func TestAResumesTaskOutlivesAnotherLaunchsClaim(t *testing.T) {
	for name, tc := range map[string]struct {
		claim bool
		// corrupt is a claim no launcher can read.
		corrupt bool
		fail    func(*cloudFixture, *cloudEnv, *task.Spec)
	}{
		"in flight elsewhere":            {claim: true},
		"refused, in flight elsewhere":   {claim: true, fail: func(_ *cloudFixture, _ *cloudEnv, s *task.Spec) { s.Workflow = "../web" }},
		"refused, over a corrupt claim":  {corrupt: true, fail: func(_ *cloudFixture, _ *cloudEnv, s *task.Spec) { s.Workflow = "../web" }},
		"refused, never launched before": {fail: func(_ *cloudFixture, _ *cloudEnv, s *task.Spec) { s.Workflow = "../web" }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			env := memEnv(t, f)
			shortWait(t)
			ctx := context.Background()
			spec := raceSpec(t, env)
			spec.Resumes = "20260927-090000-aaaa"
			s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
			now := time.Now()
			if tc.claim {
				if ok, _, err := s.Claim(ctx, "other/1/1", now.Add(-time.Minute)); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			if tc.corrupt {
				if err := s.PutFile(ctx, "launching", []byte("{"), "application/json"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.fail != nil {
				tc.fail(f, env, spec)
			}
			if _, err := launchRun(ctx, env, appSlug, spec, now); err == nil {
				t.Fatal("the launch succeeded")
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions, want none", n)
			}
			if _, err := s.ReadTask(ctx); err != nil {
				t.Errorf("the task is gone: %v", err)
			}
			switch c, err := s.ReadClaim(ctx); {
			case tc.claim && (err != nil || c.Holder != "other/1/1"):
				t.Errorf("the claim is %+v, %v, want the other launch's", c, err)
			case !tc.claim && !tc.corrupt && !errors.Is(err, runstore.ErrNotFound):
				t.Errorf("the claim is %+v, %v, want this launch's own released", c, err)
			}
		})
	}
}

// An outage of Cloud Run is counted by its breaker. One of Cloud Batch is not
// Cloud Run's, and no breaker counts it.
func TestRunGoingTagsAnOutage(t *testing.T) {
	for _, tc := range []struct {
		codec backend.Codec
		want  orchestrator.Dependency
	}{{backend.CloudRunCodec(), orchestrator.DepCloudRun}, {backend.BatchCodec(), ""}} {
		d := launchedExecutions{env: &cloudEnv{lc: &localcfg.Config{}, be: downBackend{codec: tc.codec}}}
		_, err := d.RunGoing(context.Background(), "20261109-101500-abcd")
		if got := orchestrator.ErrKind(err); err == nil || got.Dependency != tc.want || (tc.want != "" && got.Kind != orchestrator.FailureInfrastructure) {
			t.Errorf("a list on %s that answered 503: %+v (%v), want it counted by %q", tc.codec.Backend(), got, err, tc.want)
		}
	}
}

type downBackend struct {
	backend.Backend
	codec backend.Codec
}

func (b downBackend) Codec() backend.Codec { return b.codec }

func (downBackend) LongestTaskTimeout(context.Context) (time.Duration, error) { return time.Hour, nil }

func (downBackend) List(context.Context, backend.ListFilter) ([]backend.Execution, error) {
	return nil, &googleapi.Error{Code: 503}
}

// The config may let runs start here after the daemon did, and may stop: a run
// a launch started here is still looked for here.
func TestRunGoingLooksHereAfterALocalLaunch(t *testing.T) {
	f := newLauncherFixture(t)
	l := f.launcher(t)
	f.appendConfig(t, "local_runs: { max_jobs: 1 }\n")
	if _, err := l.forLaunch(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.rewriteConfig(t, "local_runs: { max_jobs: 1 }\n", "")
	fresh, err := l.forLaunch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	prev := localDocker
	t.Cleanup(func() { localDocker = prev })
	for name, env := range map[string]*cloudEnv{"the sweep": l.env, "a launch": fresh.env, "a resume": (&orchestratorPauseLauncher{env: fresh.env}).resumeEnv(fresh.env.lc)} {
		asked := false
		localDocker = func(context.Context, []string, io.Writer, io.Writer, ...string) error {
			asked = true
			return errors.New("down")
		}
		if _, err := (launchedExecutions{env: env}).RunGoing(t.Context(), "20261109-101500-abcd"); err == nil || !asked {
			t.Errorf("%s: Docker asked %v, err %v; want its answer waited for", name, asked, err)
		}
	}
}
