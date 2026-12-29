package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/lock"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func followUpFixture(t *testing.T) (*launcherFixture, *orchestratorFollowUpLauncher, orchestrator.FollowUpRequest) {
	t.Helper()
	f := newLauncherFixture(t)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	req := orchestrator.FollowUpRequest{
		Item:  orchestrator.WorkItem{ID: "wi-1", Context: []string{"@other"}},
		RunID: fuID,
		Spec: orchestrator.Spec{ItemID: "wi-1", Title: "bump the upstream", Repo: "acme/app", Recipe: "standard",
			Brief: "Do the work.", PlanTask: "wait/F1", PR: 7,
			PublicationInputs: []orchestrator.PublicationInput{{Name: "sdk", Version: "1.2.3", Run: rootID}},
			ReleaseBump:       []orchestrator.ReleaseBump{{Name: "sdk"}}},
	}
	return f, &orchestratorFollowUpLauncher{base: f.launcher(t)}, req
}

func wantFollowUpRefused(t *testing.T, f *launcherFixture, l *orchestratorFollowUpLauncher, req orchestrator.FollowUpRequest, want string) {
	t.Helper()
	n := len(f.run.Executions())
	err := l.LaunchFollowUp(context.Background(), req)
	if !errors.Is(err, orchestrator.ErrFollowUpRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want a refusal with %q", err, want)
	}
	if len(f.run.Executions()) != n {
		t.Fatal("a refused follow-up started a run")
	}
}

// A busy refusal passes by itself, so the item is not blocked for it.
func wantFollowUpBusy(t *testing.T, f *launcherFixture, l *orchestratorFollowUpLauncher, req orchestrator.FollowUpRequest, want string) {
	t.Helper()
	n := len(f.run.Executions())
	err := l.LaunchFollowUp(context.Background(), req)
	if !errors.Is(err, orchestrator.ErrFollowUpBusy) || errors.Is(err, orchestrator.ErrFollowUpRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want busy with %q", err, want)
	}
	if len(f.run.Executions()) != n {
		t.Fatal("a busy follow-up started a run")
	}
}

func TestOrchestratorFollowUpTask(t *testing.T) {
	f, l, req := followUpFixture(t)
	if err := l.LaunchFollowUp(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := readSpec(t, f.cloudFixture, fuID)
	if got.Task != "Do the work." || got.Title != "bump the upstream" || got.PlanTask != "wait/F1" || got.Repo != "acme/app" ||
		got.Branch != "fugaro/"+rootID || got.PR != 7 || got.PreviousRun != rootID || !got.PreviousRunNewest || got.Ref != "main" || got.BaseBranch != specBaseBranch("main") ||
		got.Workflow != "web" || len(got.ContextRepos) != 0 || len(got.PublicationInputs) != 1 ||
		len(got.ReleaseBump) != 1 || got.ReleaseBump[0] != (task.ReleaseBump{Name: "sdk"}) {
		t.Fatalf("task = %+v", got)
	}
	// Nothing else a person's follow-up copies from the chain.
	if got.Rigor != "" || got.Engine != "" || got.VerifyRun != "" || got.ShardEnv != nil || got.ChangeSet != nil ||
		got.CompressionOff || got.OwnerRuled != "" || got.RunBranch != "" || got.External != "" {
		t.Fatalf("task carries a chain field: %+v", got)
	}
	if launchRecordOf(t, f.cloudFixture, fuID).PersonInstructed {
		t.Error("the daemon's launch says a person's own words asked for it")
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions", n)
	}
}

// A newer run that pushed nothing: the task names the older one and claims
// nothing, and a stored task that does claim it is refused: no wait clears that.
func TestOrchestratorFollowUpAfterARunThatPushedNothing(t *testing.T) {
	ctx := context.Background()
	for _, stored := range []bool{false, true} {
		f, l, req := followUpFixture(t)
		seedFollowUp(t, f.cloudFixture, wallRunIDAt(0, "000100", "bbbb"), rootID, rootID, time.Now().Add(-time.Minute), runstore.StatusFailed, false)
		if stored {
			spec := followUpSpec(fuID, rootID, rootID, 7)
			spec.PreviousRunNewest = true
			seedSpec(t, f.cloudFixture, spec, false)
			wantFollowUpRefused(t, f, l, req, "is newer")
			continue
		}
		if err := l.LaunchFollowUp(ctx, req); err != nil {
			t.Fatal(err)
		}
		if got := readSpec(t, f.cloudFixture, fuID); got.PreviousRun != rootID || got.PreviousRunNewest {
			t.Fatalf("task = %+v, want %s named and not as the newest", got, rootID)
		}
	}
}

// A listing that may miss a run is a doubt that passes by itself.
func TestOrchestratorFollowUpWaitsOutADoubt(t *testing.T) {
	f, l, req := followUpFixture(t)
	spec := followUpSpec(fuID, rootID, rootID, 7)
	spec.PreviousRunNewest = true
	seedSpec(t, f.cloudFixture, spec, false)
	stale := time.Now().Add(-2 * time.Hour)
	lsIndex(t, &indexFake{entries: []runindex.Entry{{Slug: appSlug, RunID: rootID, PR: 7, UpdatedAt: stale}},
		summary: runindex.Summary{Version: runindex.Version, Complete: true, FoldedThrough: &stale}})
	wantFollowUpBusy(t, f, l, req, "may be newer")
}

// A stored task that claims nothing of the newest run, and never started, is
// the same task: its re-issue writes this launch's own reading (#7152).
func TestOrchestratorFollowUpReissuesAStoredTaskThatClaimsNothing(t *testing.T) {
	ctx := context.Background()
	f, l, req := followUpFixture(t)
	if err := l.LaunchFollowUp(ctx, req); err != nil {
		t.Fatal(err)
	}
	old := readSpec(t, f.cloudFixture, fuID)
	old.PreviousRunNewest = false
	f, l, req = followUpFixture(t)
	seedSpec(t, f.cloudFixture, old, false)
	if err := l.LaunchFollowUp(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f.cloudFixture, fuID); !got.PreviousRunNewest || len(f.run.Executions()) != 1 {
		t.Fatalf("task = %+v, %d executions", got, len(f.run.Executions()))
	}
}

// A retry of a failed item: no release bump, and the last run failed.
func TestOrchestratorFollowUpRetriesAFailedRun(t *testing.T) {
	f, l, req := followUpFixture(t)
	rec := prRecord(rootID, "", 7, 1)
	rec.Status, rec.Outcome, rec.StartedAt = runstore.StatusFailed, "", time.Now().Add(-time.Hour)
	writeRecord(t, f.cloudFixture, rootID, rec)
	req.Spec.ReleaseBump, req.Spec.PublicationInputs = nil, nil
	if err := l.LaunchFollowUp(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := readSpec(t, f.cloudFixture, fuID)
	if got.Task != "Do the work." || got.Branch != "fugaro/"+rootID || got.PR != 7 || got.PreviousRun != rootID || len(got.ReleaseBump) != 0 {
		t.Fatalf("task = %+v", got)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions", n)
	}
}

func TestOrchestratorFollowUpRefusesRunning(t *testing.T) {
	f, l, req := followUpFixture(t)
	active := wallRunIDAt(0, "000100", "bbbb")
	exec := seedSpec(t, f.cloudFixture, followUpSpec(active, rootID, rootID, 7), true)
	writeRecord(t, f.cloudFixture, active, &runstore.Record{Version: 1, RunID: active, Repo: "acme/app", Execution: exec,
		Status: runstore.StatusRunning, Stage: "implement", Branch: "fugaro/" + rootID, PR: &runstore.PRRef{Number: 7},
		StartedAt: time.Now(), FollowUp: &runstore.FollowUp{PR: 7, PreviousRun: rootID}})
	wantFollowUpBusy(t, f, l, req, "still")
}

func TestOrchestratorFollowUpRefusesPaused(t *testing.T) {
	f, l, req := followUpFixture(t)
	paused := wallRunIDAt(0, "000100", "bbbb")
	seedFollowUp(t, f.cloudFixture, paused, rootID, rootID, time.Now(), runstore.StatusPaused, true)
	wantFollowUpBusy(t, f, l, req, "paused")
}

func TestOrchestratorFollowUpRefusesForeignBranch(t *testing.T) {
	f, l, req := followUpFixture(t)
	rec := prRecord(rootID, "", 7, 1)
	rec.Branch, rec.StartedAt = "feature/by-hand", time.Now().Add(-time.Hour)
	writeRecord(t, f.cloudFixture, rootID, rec)
	wantFollowUpRefused(t, f, l, req, "not a Fugaro PR")
}

func TestOrchestratorFollowUpRefusesHeldLock(t *testing.T) {
	f, l, req := followUpFixture(t)
	holdBranch(t, f, wallRunIDAt(0, "000100", "bbbb"))
	wantFollowUpBusy(t, f, l, req, "branch busy")
}

func holdBranch(t *testing.T, f *launcherFixture, runID string) {
	t.Helper()
	data, _ := json.Marshal(lock.Holder{RunID: runID, ExpiresAt: time.Now().Add(time.Hour)})
	putBuildObject(t, f.cloudFixture, lock.Key(appSlug, "fugaro/"+rootID), data)
}

// A repository gone from the local config must still reach the 24h block.
func TestOrchestratorFollowUpUnknownRepoIsBusy(t *testing.T) {
	f, l, req := followUpFixture(t)
	req.Spec.Repo = "acme/gone"
	wantFollowUpBusy(t, f, l, req, "acme/gone")
}

func TestOrchestratorFollowUpRefusesNoPR(t *testing.T) {
	f, l, req := followUpFixture(t)
	req.Spec.PR = 0
	wantFollowUpRefused(t, f, l, req, "no pull request")
}

func TestOrchestratorFollowUpFailedReadIsNotARefusal(t *testing.T) {
	_, l, req := followUpFixture(t)
	_ = l.base.env.bucket.Close()
	err := l.LaunchFollowUp(context.Background(), req)
	if !errors.Is(err, orchestrator.ErrFollowUpBusy) || errors.Is(err, orchestrator.ErrFollowUpRefused) {
		t.Fatalf("err = %v, want busy", err)
	}
}

func TestOrchestratorFollowUpReissue(t *testing.T) {
	f, l, req := followUpFixture(t)
	ctx := context.Background()
	if err := l.LaunchFollowUp(ctx, req); err != nil {
		t.Fatal(err)
	}
	// The run started and took the branch; its re-issue is not a refusal.
	holdBranch(t, f, fuID)
	if err := l.LaunchFollowUp(ctx, req); err != nil {
		t.Fatalf("re-issue of a started run: %v", err)
	}
	// The same with the lock alone to show it started.
	if err := f.runStore(t, fuID).DeleteFile(ctx, "launch.json"); err != nil {
		t.Fatal(err)
	}
	if err := l.LaunchFollowUp(ctx, req); err != nil {
		t.Fatalf("re-issue of a run holding the lock: %v", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

func TestOrchestratorFollowUpRefusesStaleStoredTask(t *testing.T) {
	f, l, req := followUpFixture(t)
	seedSpec(t, f.cloudFixture, followUpSpec(fuID, rootID, wallRunIDAt(2, "000000", "eeee"), 7), false)
	wantFollowUpRefused(t, f, l, req, "updated")
}

// A follow-up never requeues its item over an edited ticket: a new approval
// would start a second pull request.
func TestOrchestratorFollowUpRefusesEditedTicket(t *testing.T) {
	f := newIssueFixture(t)
	d := f.running(t)
	f.service.put(7, issueTitle, issueBody+"\nedited")
	item := issueItem(t, 7, issueBody)
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: "aurora", Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{item},
	})
	l := *d.tick.Launcher.(*orchestratorLauncher)
	l.chain = &prChain{}
	_, err := l.briefForAttempt(context.Background(), orchestrator.SpecOf(item), fuID)
	if !errors.Is(err, orchestrator.ErrFollowUpRefused) {
		t.Fatalf("err = %v", err)
	}
	if got := f.item(t, item.ID); got.Approved == nil || got.BodySHA256 != item.BodySHA256 {
		t.Fatalf("the item was rewritten: %+v", got)
	}
	if len(f.service.callsOf(creds.IssueActionGet)) != 1 {
		t.Fatal("the ticket was not read")
	}
}

func TestOrchestratorFollowUpBackfillKeepsPlanTask(t *testing.T) {
	f, l, req := followUpFixture(t)
	ctx := context.Background()
	if err := l.LaunchFollowUp(ctx, req); err != nil {
		t.Fatal(err)
	}
	s := f.runStore(t, fuID)
	launch, err := s.ReadLaunch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The crash between the backend start and launch.json.
	if err := s.DeleteFile(ctx, "launch.json"); err != nil {
		t.Fatal(err)
	}
	writeRecord(t, f.cloudFixture, fuID, &runstore.Record{Version: 1, RunID: fuID, Repo: "acme/app", Workflow: "web",
		Execution: launch.Execution, Status: runstore.StatusRunning, Stage: "implement", StartedAt: time.Now()})
	if err := l.LaunchFollowUp(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ReadLaunch(ctx); err != nil || got.PlanTask != req.Spec.PlanTask {
		t.Fatalf("launch = %+v, %v", got, err)
	}
}

// The branch lock is read only by resolvePR here: no task is stored yet.
func TestOrchestratorFollowUpResolveFailureIsNotARefusal(t *testing.T) {
	f, l, req := followUpFixture(t)
	holdBranch(t, f, wallRunIDAt(0, "000100", "bbbb"))
	p := filepath.Join(f.dir, "runs", filepath.FromSlash(lock.Key(appSlug, "fugaro/"+rootID)))
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	err := l.LaunchFollowUp(context.Background(), req)
	if !errors.Is(err, orchestrator.ErrFollowUpBusy) || errors.Is(err, orchestrator.ErrFollowUpRefused) || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("err = %v, want a failed read", err)
	}
}

// resolvePR leaves the run's own stored task out; with no exclude it would
// report it as a run that never launched.
func TestOrchestratorFollowUpExcludesItself(t *testing.T) {
	f, l, req := followUpFixture(t)
	seedSpec(t, f.cloudFixture, followUpSpec(fuID, rootID, rootID, 7), false)
	var warn strings.Builder
	l.base.stderr = &warn
	// The stored task differs from the built one, so the launch itself fails.
	_ = l.LaunchFollowUp(context.Background(), req)
	if strings.Contains(warn.String(), "never launched") {
		t.Fatalf("warnings:\n%s", warn.String())
	}
}

func TestOrchestratorFollowUpRefusesRecipeModes(t *testing.T) {
	artifact := "version: 1\nname: sizzle\nmode: artifact\n"
	for _, tc := range []struct{ name, want string }{{"sizzle", "mode: artifact"}, {"run-digest", "report"}} {
		text, ok := recipe.CatalogText(tc.name)
		if !ok {
			text = []byte(artifact)
		}
		ts := &task.Spec{Recipe: &task.Recipe{Name: tc.name, YAML: string(text)}}
		err := followUpFields(ts, orchestrator.Spec{PR: 7}, &prChain{})
		if !errors.Is(err, orchestrator.ErrFollowUpRefused) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
}

// A lock only a person can clear is not one a later cycle gets past.
func TestOrchestratorFollowUpRefusesOversizedLock(t *testing.T) {
	f, l, req := followUpFixture(t)
	putBuildObject(t, f.cloudFixture, lock.Key(appSlug, "fugaro/"+rootID), make([]byte, 2<<20))
	wantFollowUpRefused(t, f, l, req, "larger than fugaro reads")
}
