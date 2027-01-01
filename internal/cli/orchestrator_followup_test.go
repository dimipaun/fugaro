package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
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

// A newer run cancelled before it started hides nothing the stored task claims.
func TestOrchestratorFollowUpAfterARunCancelledBeforeItStarted(t *testing.T) {
	f, l, req := retryFixture(t)
	if err := l.LaunchFollowUp(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	stored := readSpec(t, f.cloudFixture, fuID)
	if !stored.PreviousRunNewest {
		t.Fatalf("task = %+v, want it to claim the newest run", stored)
	}
	f, l, req = retryFixture(t)
	seedSpec(t, f.cloudFixture, stored, false)
	cancelled := wallRunID(t, -10*time.Minute, "bbbb")
	seedSpec(t, f.cloudFixture, followUpSpec(cancelled, rootID, rootID, 7), false)
	if err := f.runStore(t, cancelled).RequestCancel(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantRetried(t, f, l, req)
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
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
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

const (
	pushedByPerson = "2222222222222222222222222222222222222222"
	pushedByRebase = "3333333333333333333333333333333333333333"
	personMoved    = "PR #7 has commits no run pushed; continue it with fugaro run --pr 7"
)

// retryFixture is the second attempt of an item whose first, rootID, opened
// pull request 7 and failed an hour ago.
func retryFixture(t *testing.T) (*launcherFixture, *orchestratorFollowUpLauncher, orchestrator.FollowUpRequest) {
	t.Helper()
	f, l, req := followUpFixture(t)
	req.Spec.ReleaseBump, req.Spec.PublicationInputs = nil, nil
	req.Retry, req.Own = true, []string{rootID, fuID}
	return f, l, req
}

// gateRun stores one more run on pull request 7, after rootID.
func gateRun(t *testing.T, f *launcherFixture, id string, at time.Time, spec func(*task.Spec), rec func(*runstore.Record)) {
	t.Helper()
	ts := followUpSpec(id, rootID, rootID, 7)
	if spec != nil {
		spec(ts)
	}
	seedSpec(t, f.cloudFixture, ts, false)
	r := prRecord(id, "", 7, 1)
	r.Branch, r.StartedAt = "fugaro/"+rootID, at
	r.FollowUp = &runstore.FollowUp{PR: 7, PreviousRun: rootID, StartSHA: pushedByRun}
	if rec != nil {
		rec(r)
	}
	writeRecord(t, f.cloudFixture, id, r)
}

func wantRetried(t *testing.T, f *launcherFixture, l *orchestratorFollowUpLauncher, req orchestrator.FollowUpRequest) {
	t.Helper()
	if err := l.LaunchFollowUp(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

func wantNotRetried(t *testing.T, f *launcherFixture, l *orchestratorFollowUpLauncher, req orchestrator.FollowUpRequest, want string) {
	t.Helper()
	wantFollowUpRefused(t, f, l, req, want)
	if len(want) > 140 {
		t.Fatalf("%d characters: %s", len(want), want)
	}
}

func TestAPersonsPushStopsTheRetry(t *testing.T) {
	for name, cut := range map[string]int{"GitHub": 40, "Bitbucket": 12} {
		t.Run(name, func(t *testing.T) {
			f, l, req := retryFixture(t)
			l.base.pullRequest = hostHead(pushedByPerson[:cut])
			wantNotRetried(t, f, l, req, personMoved)
			l.base.pullRequest = hostHead(pushedByRun[:cut])
			wantRetried(t, f, l, req)
		})
	}
}

// A person approves the item over their own commit, and the first attempt dies
// before it pushes: the retry may start from that commit, and from nothing else.
func TestARetryStartsFromTheCommitTheApprovalStandsOn(t *testing.T) {
	const later = "4444444444444444444444444444444444444444"
	first, resumed := wallRunIDAt(1, "000100", "bbbb"), wallRunIDAt(1, "000200", "cccc")
	at := time.Now().Add(-30 * time.Minute)
	startedOn := func(sha string) func(*runstore.Record) {
		return func(r *runstore.Record) { r.PushedHead, r.FollowUp.StartSHA = "", sha }
	}
	for name, c := range map[string]struct {
		head  string
		first func(*runstore.Record)
		seed  func(*testing.T, *launcherFixture)
		want  string
	}{
		"the approved commit": {head: pushedByPerson, first: startedOn(pushedByPerson)},
		"a later push":        {head: later, first: startedOn(pushedByPerson), want: personMoved},
		"the first attempt pushed": {head: pushedByPerson, want: personMoved, first: func(r *runstore.Record) {
			r.PushedHead, r.FollowUp.StartSHA = pushedByRebase, pushedByPerson
		}},
		"a rebase's start": {head: pushedByPerson, want: personMoved, first: func(r *runstore.Record) {
			startedOn(pushedByPerson)(r)
			r.Recipe = &runstore.RecipeRecord{Name: orchestrator.RecipeRebase, Source: "catalog"}
		}},
		"a resume's start": {head: later, want: personMoved, first: startedOn(pushedByPerson), seed: func(t *testing.T, f *launcherFixture) {
			gateRun(t, f, resumed, at.Add(time.Minute), func(s *task.Spec) { s.PreviousRun, s.Resumes = first, first }, startedOn(later))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f, l, req := retryFixture(t)
			gateRun(t, f, first, at, nil, c.first)
			if c.seed != nil {
				c.seed(t, f)
			}
			req.Own, req.First = append(req.Own, first), first
			l.base.pullRequest = hostHead(c.head)
			if c.want != "" {
				wantNotRetried(t, f, l, req, c.want)
				return
			}
			wantRetried(t, f, l, req)
		})
	}
	t.Run("the ladder's escalate", func(t *testing.T) {
		f, l, req := retryFixture(t)
		gateRun(t, f, first, at, nil, startedOn(pushedByPerson))
		req.Own = append(req.Own, first)
		l.base.pullRequest = hostHead(pushedByPerson)
		wantNotRetried(t, f, l, req, personMoved)
	})
}

// The ladder's rebase puts a person's commit under a head of its own.
func TestARebaseDoesNotHideAPersonsPush(t *testing.T) {
	rebase := wallRunIDAt(1, "000100", "bbbb")
	seed := func(t *testing.T, start string, rec func(*runstore.Record)) (*launcherFixture, *orchestratorLadderLauncher, orchestrator.LadderRequest) {
		f, l, req := ladderFixture(t)
		publishPolicy(t, f.launchBudgetFixture, withLaunchJob(`{"version":16,"allow_repos":["*"],`+engineCatalog+`}`))
		req.Recipe, req.Engine = orchestrator.RecipeEscalate, "fast"
		req.Item.Escalation = &orchestrator.Escalation{RunID: rebase}
		gateRun(t, f, rebase, time.Now().Add(-30*time.Minute), nil, func(r *runstore.Record) {
			r.PushedHead, r.FollowUp.StartSHA = pushedByRebase, start
			r.Recipe = &runstore.RecipeRecord{Name: orchestrator.RecipeRebase, Source: "catalog"}
			if rec != nil {
				rec(r)
			}
		})
		l.base.pullRequest = hostHead(pushedByRebase)
		return f, l, req
	}
	refused := func(t *testing.T, f *launcherFixture, l *orchestratorLadderLauncher, req orchestrator.LadderRequest) {
		t.Helper()
		err := l.LaunchLadder(context.Background(), req)
		if !errors.Is(err, orchestrator.ErrFollowUpRefused) || !strings.Contains(err.Error(), personMoved) || len(f.run.Executions()) != 0 {
			t.Fatalf("err = %v, %d executions", err, len(f.run.Executions()))
		}
	}
	t.Run("a person pushed before it", func(t *testing.T) {
		f, l, req := seed(t, pushedByPerson, nil)
		refused(t, f, l, req)
	})
	t.Run("under the repository's own recipe name", func(t *testing.T) {
		f, l, req := seed(t, pushedByPerson, func(r *runstore.Record) {
			r.Recipe.Name = "onto-main"
			r.Plan = &runstore.PlanRecord{Steps: []runstore.PlanStepRecord{{Kind: string(recipe.StepRebase), Rounds: 1}}}
		})
		refused(t, f, l, req)
	})
	t.Run("nobody pushed", func(t *testing.T) {
		f, l, req := seed(t, pushedByRun, nil)
		if err := l.LaunchLadder(context.Background(), req); err != nil || len(f.run.Executions()) != 1 {
			t.Fatalf("err = %v, %d executions", err, len(f.run.Executions()))
		}
	})
	t.Run("it recorded no start", func(t *testing.T) {
		f, l, req := seed(t, "", nil)
		if err := l.LaunchLadder(context.Background(), req); !errors.Is(err, orchestrator.ErrFollowUpBusy) || len(f.run.Executions()) != 0 {
			t.Fatalf("err = %v, want busy", err)
		}
	})
}

// bumps makes a follow-up's task a release bump's.
func bumps(s *task.Spec) {
	s.PublicationInputs = []task.PublicationInput{{Name: "sdk", Version: "1.2.3", Run: rootID}}
	s.ReleaseBump = []task.ReleaseBump{{Name: "sdk"}}
}

// A release bump starts ungated too, so its head may stand on a person's push.
func TestABumpDoesNotHideAPersonsPush(t *testing.T) {
	const pushedByBump = pushedByRebase
	first, bump, resumed := wallRunIDAt(1, "000100", "bbbb"), wallRunIDAt(1, "000200", "cccc"), wallRunIDAt(1, "000300", "dddd")
	at := time.Now().Add(-30 * time.Minute)
	for name, c := range map[string]struct {
		start, firstStart, want string
		resumed                 bool
	}{
		"a person pushed before it":           {start: pushedByPerson, want: personMoved},
		"a person pushed, and it was resumed": {start: pushedByPerson, resumed: true, want: personMoved},
		"nobody pushed":                       {start: pushedByRun},
		"nobody pushed, and it was resumed":   {start: pushedByRun, resumed: true},
		"it started on the approved commit":   {start: pushedByPerson, firstStart: pushedByPerson},
		"a push after the approved commit":    {start: pushedByPerson, firstStart: "4444444444444444444444444444444444444444", want: personMoved},
	} {
		t.Run(name, func(t *testing.T) {
			f, l, req := retryFixture(t)
			if c.firstStart != "" {
				gateRun(t, f, first, at, nil, func(r *runstore.Record) { r.PushedHead, r.FollowUp.StartSHA = "", c.firstStart })
				req.Own, req.First = append(req.Own, first), first
			}
			gateRun(t, f, bump, at.Add(time.Minute), bumps, func(r *runstore.Record) { r.PushedHead, r.FollowUp.StartSHA = pushedByBump, c.start })
			req.Own = append(req.Own, bump)
			head := pushedByBump
			if c.resumed {
				head = "5555555555555555555555555555555555555555"
				gateRun(t, f, resumed, at.Add(2*time.Minute), func(s *task.Spec) { bumps(s); s.PreviousRun, s.Resumes = bump, bump },
					func(r *runstore.Record) { r.PushedHead, r.FollowUp.StartSHA = head, pushedByBump })
			}
			l.base.pullRequest = hostHead(head)
			if c.want != "" {
				wantNotRetried(t, f, l, req, c.want)
				return
			}
			wantRetried(t, f, l, req)
		})
	}
	t.Run("it recorded no start", func(t *testing.T) {
		f, l, req := retryFixture(t)
		gateRun(t, f, bump, at, bumps, func(r *runstore.Record) { r.FollowUp.StartSHA = "" })
		req.Own = append(req.Own, bump)
		wantFollowUpBusy(t, f, l, req, "recorded no start")
	})
}

func TestALaterRunStopsTheRetry(t *testing.T) {
	later := wallRunIDAt(1, "000100", "bbbb")
	want := "run bbbb on PR #7 is not this item's; continue it with fugaro run --pr 7"
	for _, outcome := range []runstore.Outcome{runstore.OutcomeReady, runstore.OutcomeDraft} {
		t.Run(string(outcome), func(t *testing.T) {
			f, l, req := retryFixture(t)
			gateRun(t, f, later, time.Now().Add(-30*time.Minute), nil, func(r *runstore.Record) { r.Status, r.Outcome = runstore.StatusSucceeded, outcome })
			wantNotRetried(t, f, l, req, want)
		})
	}
	t.Run("never launched", func(t *testing.T) {
		f, l, req := retryFixture(t)
		seedSpec(t, f.cloudFixture, followUpSpec(later, rootID, rootID, 7), false)
		wantRetried(t, f, l, req)
	})
	// An ID minted just now, so the cancelled run is the newest one.
	recent := wallRunID(t, -10*time.Minute, "bbbb")
	t.Run("cancelled before it launched", func(t *testing.T) {
		f, l, req := retryFixture(t)
		seedSpec(t, f.cloudFixture, followUpSpec(recent, rootID, rootID, 7), false)
		if err := f.runStore(t, recent).RequestCancel(context.Background()); err != nil {
			t.Fatal(err)
		}
		wantRetried(t, f, l, req)
	})
	t.Run("cancelled before its job started", func(t *testing.T) {
		f, l, req := retryFixture(t)
		f.run.SetState(seedSpec(t, f.cloudFixture, followUpSpec(recent, rootID, rootID, 7), true), backend.StateCancelled)
		if err := l.LaunchFollowUp(context.Background(), req); err != nil || len(f.run.Executions()) != 2 {
			t.Fatalf("err = %v, %d executions, want the cancelled one and the retry", err, len(f.run.Executions()))
		}
	})
	t.Run("cancelled with no start on record, but it pushed", func(t *testing.T) {
		f, l, req := retryFixture(t)
		gateRun(t, f, recent, time.Now(), nil, func(r *runstore.Record) { r.Status, r.StartedAt = runstore.StatusCancelled, time.Time{} })
		wantNotRetried(t, f, l, req, want)
	})
	t.Run("cancelled once it had started", func(t *testing.T) {
		f, l, req := retryFixture(t)
		gateRun(t, f, later, time.Now().Add(-30*time.Minute), nil, func(r *runstore.Record) { r.Status, r.PushedHead = runstore.StatusCancelled, "" })
		wantNotRetried(t, f, l, req, want)
	})
}

func TestTheItemsOwnRunsDoNotStopTheRetry(t *testing.T) {
	first, second := wallRunIDAt(1, "000100", "bbbb"), wallRunIDAt(1, "000200", "cccc")
	at := time.Now().Add(-30 * time.Minute)
	t.Run("its ladder rebase", func(t *testing.T) {
		f, l, req := retryFixture(t)
		gateRun(t, f, first, at, nil, func(r *runstore.Record) {
			r.PushedHead, r.Recipe = pushedByRebase, &runstore.RecipeRecord{Name: orchestrator.RecipeRebase, Source: "catalog"}
		})
		l.base.pullRequest = hostHead(pushedByRebase)
		req.Own = append(req.Own, first)
		wantRetried(t, f, l, req)
	})
	t.Run("its attempt, paused and resumed twice", func(t *testing.T) {
		f, l, req := retryFixture(t)
		gateRun(t, f, first, at, func(s *task.Spec) { s.Resumes = rootID }, nil)
		gateRun(t, f, second, at.Add(time.Minute), func(s *task.Spec) { s.PreviousRun, s.Resumes = first, first }, nil)
		wantRetried(t, f, l, req)
	})
	t.Run("an earlier ladder run, which only the log names", func(t *testing.T) {
		const stranger = "run bbbb on PR #7 is not this item's; continue it with fugaro run --pr 7"
		f, l, req := retryFixture(t)
		gateRun(t, f, first, at, nil, func(r *runstore.Record) {
			r.PushedHead, r.Recipe = pushedByRebase, &runstore.RecipeRecord{Name: orchestrator.RecipeRebase, Source: "catalog"}
		})
		l.base.pullRequest = hostHead(pushedByRebase)
		wantNotRetried(t, f, l, req, stranger)
		l.base.ladderRuns = func(context.Context, string) ([]string, error) { return nil, errors.New("no answer") }
		wantFollowUpBusy(t, f, l, req, "the ladder's log could not be read")
		l.base.ladderRuns = func(_ context.Context, item string) ([]string, error) {
			return map[string][]string{"wi-1": {first}}[item], nil
		}
		other := req
		other.Item.ID = "wi-2"
		wantNotRetried(t, f, l, other, stranger)
		wantRetried(t, f, l, req)
	})
	t.Run("a later review", func(t *testing.T) {
		f, l, req := retryFixture(t)
		review := firstRunSpec(first)
		review.Mode, review.ReviewPRs = recipe.ModeReview, []int{7}
		seedSpec(t, f.cloudFixture, review, false)
		r := prRecord(first, "", 7, 1)
		r.Branch, r.PushedHead, r.StartedAt, r.Outcome = "fugaro/"+rootID, "", at, runstore.OutcomeReviewed
		writeRecord(t, f.cloudFixture, first, r)
		wantRetried(t, f, l, req)
	})
}

// stateNode is a node of the daemon's that holds state, or cannot be read.
type stateNode struct {
	state orchestrator.State
	err   error
}

func (n stateNode) Load(context.Context) (orchestrator.State, orchestrator.ETag, error) {
	return n.state, "", n.err
}

func (stateNode) Save(context.Context, orchestrator.State, orchestrator.ETag) error {
	return errors.New("the gate writes nothing")
}

// An escalate finds the item's earlier attempts in the node that carries it.
func TestTheItemsOwnAttemptsDoNotStopTheRetryOfTheLadder(t *testing.T) {
	attempt := wallRunIDAt(1, "000100", "bbbb")
	f, l, req := ladderFixture(t)
	publishPolicy(t, f.launchBudgetFixture, withLaunchJob(`{"version":16,"allow_repos":["*"],`+engineCatalog+`}`))
	req.Recipe, req.Engine = orchestrator.RecipeEscalate, "fast"
	gateRun(t, f, attempt, time.Now().Add(-30*time.Minute), nil, nil)

	l.base.nodes = []orchestrator.Store{stateNode{err: errors.New("no answer")}}
	if err := l.LaunchLadder(context.Background(), req); !errors.Is(err, orchestrator.ErrFollowUpBusy) {
		t.Fatalf("an unread node: %v, want busy", err)
	}
	l.base.nodes = []orchestrator.Store{stateNode{}}
	if err := l.LaunchLadder(context.Background(), req); !errors.Is(err, orchestrator.ErrFollowUpRefused) {
		t.Fatalf("an item in no node: %v, want a refusal", err)
	}
	// Two plans may each hold an item of this ID: the run says which is this one.
	namesake := req.Item
	namesake.RunID = "20261101-000000-ffff"
	l.base.nodes = append(l.base.nodes, stateNode{state: orchestrator.State{WorkItems: []orchestrator.WorkItem{namesake}}},
		stateNode{state: orchestrator.State{WorkItems: []orchestrator.WorkItem{req.Item},
			Intents: []orchestrator.Intent{{ID: orchestrator.IntentID("wi-1", 2), RunID: attempt}}}})
	if err := l.LaunchLadder(context.Background(), req); err != nil || len(f.run.Executions()) != 1 {
		t.Fatalf("err = %v, %d executions", err, len(f.run.Executions()))
	}
}

func TestOrchestratorFollowUpDaemonReadsTheHost(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.running(t, "")
	if d.launcher.pullRequest == nil {
		t.Fatal("the daemon's launcher reads no host, so no retry would ever start")
	}
	log, err := orchestrator.NewAudit(d.db, d.id, d.db.ServerNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.AppendAll(context.Background(), []orchestrator.Entry{{Subject: "wi-1", Transition: "ladder-r0-1", RunID: rootID},
		{Subject: "wi-1", Transition: "blocked"}, {Subject: "wi-2", Transition: "ladder-r0-1", RunID: fuID}}); err != nil {
		t.Fatal(err)
	}
	// More than the database client reads at once.
	path, err := orchestrator.PathAudit(d.id)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(path+"/wi-3:blocked", map[string]any{"text": strings.Repeat("x", 17<<20)})
	if runs, err := d.launcher.ladderRuns(context.Background(), "wi-1"); err != nil || !slices.Equal(runs, []string{rootID}) {
		t.Fatalf("the ladder's runs of wi-1 = %v, %v", runs, err)
	}
}

// A run killed during its push leaves pushing_head, whether it landed or not.
func TestACutPushDoesNotStopTheRetry(t *testing.T) {
	const pushing = "4444444444444444444444444444444444444444"
	cut := wallRunIDAt(1, "000100", "bbbb")
	for name, c := range map[string]struct {
		pushed, head string
		refused      bool
	}{
		"landed":                         {"", pushing, false},
		"not landed":                     {"", pushedByRun, false},
		"not landed over its own push":   {pushedByRebase, pushedByRebase, false},
		"a person pushed after it":       {"", pushedByPerson, true},
		"back at the start after a push": {pushedByRebase, pushedByRun, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, l, req := retryFixture(t)
			gateRun(t, f, cut, time.Now().Add(-30*time.Minute), nil, func(r *runstore.Record) { r.PushedHead, r.PushingHead = c.pushed, pushing })
			req.Own = append(req.Own, cut)
			l.base.pullRequest = hostHead(c.head)
			if c.refused {
				wantNotRetried(t, f, l, req, personMoved)
				return
			}
			wantRetried(t, f, l, req)
		})
	}
}

// A push may land after its run stopped waiting for it.
func TestAPushThatLandedLateDoesNotStopTheRetry(t *testing.T) {
	const late = "4444444444444444444444444444444444444444"
	cut := wallRunIDAt(1, "000100", "bbbb")
	for name, c := range map[string]struct {
		pushed, start, head string
		bump, refused, list bool
	}{
		"its only push":             {start: pushedByRun, head: late},
		"over its own earlier push": {pushed: pushedByRebase, start: pushedByRun, head: late},
		"before a later cut one":    {start: pushedByRun, head: late, list: true},
		"it never landed":           {start: pushedByRun, head: pushedByRun},
		"a person pushed after it":  {start: pushedByRun, head: pushedByPerson, refused: true},
		"a bump over a person's":    {start: pushedByPerson, head: late, bump: true, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, l, req := retryFixture(t)
			gateRun(t, f, cut, time.Now().Add(-30*time.Minute), func(s *task.Spec) {
				if c.bump {
					bumps(s)
				}
			}, func(r *runstore.Record) {
				r.PushedHead, r.CutHead, r.FollowUp.StartSHA = c.pushed, late, c.start
				if c.list {
					r.CutHead = strings.Repeat("5", 40)
					r.CutHeads = []string{late, r.CutHead}
				}
			})
			req.Own = append(req.Own, cut)
			l.base.pullRequest = hostHead(c.head)
			if c.refused {
				wantNotRetried(t, f, l, req, personMoved)
				return
			}
			wantRetried(t, f, l, req)
		})
	}
}

// A run's record names its branch, and the run can write another there.
func TestFollowUpBranchIsTheHosts(t *testing.T) {
	f, l, req := followUpFixture(t)
	on := func(branch string) {
		l.base.pullRequest = func(context.Context, string, int) (gitprov.PRInfo, error) {
			return gitprov.PRInfo{State: gitprov.PROpen, HeadSHA: pushedByRun, SourceBranch: branch}, nil
		}
	}
	on("fugaro/" + fuID)
	wantFollowUpRefused(t, f, l, req, "PR #7 is on branch fugaro/"+fuID)
	if _, err := l.PrepareFollowUp(context.Background(), req); !errors.Is(err, orchestrator.ErrFollowUpRefused) {
		t.Errorf("preparing it: %v, want a refusal", err)
	}
	on("")
	wantFollowUpBusy(t, f, l, req, "named no branch")
	on("fugaro/" + rootID)
	wantRetried(t, f, l, req)
}

func TestAnUnreadHeadWaits(t *testing.T) {
	f, l, req := retryFixture(t)
	down := errors.New("the host is down: " + strings.Repeat("x", 200))
	l.base.pullRequest = func(context.Context, string, int) (gitprov.PRInfo, error) { return gitprov.PRInfo{}, down }
	wantFollowUpBusy(t, f, l, req, "PR #7 could not be read: the host is down")
	err := l.LaunchFollowUp(context.Background(), req)
	// What the item's note says once it has waited 24 hours.
	note := "the follow-up could not start for 24h: " + strings.TrimPrefix(err.Error(), orchestrator.ErrFollowUpBusy.Error()+": ")
	if !errors.Is(err, down) || len(note) > 140 {
		t.Fatalf("%d characters, or the cause is lost: %s", len(note), note)
	}
	l.base.pullRequest = hostHead("")
	wantFollowUpBusy(t, f, l, req, "named no head")
	l.base.pullRequest = nil
	wantFollowUpBusy(t, f, l, req, "no host")

	// The host may still answer the head from before the last run's push.
	l.base.pullRequest = hostHead(pushedByPerson)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-time.Hour)
	ended := time.Now().Add(-time.Minute)
	rec.FinishedAt = &ended
	writeRecord(t, f.cloudFixture, rootID, rec)
	wantFollowUpBusy(t, f, l, req, "not yet at the head run aaaa pushed")
	ended = time.Now().Add(-hostLag - time.Minute)
	writeRecord(t, f.cloudFixture, rootID, rec)
	wantNotRetried(t, f, l, req, personMoved)
}

func TestTheGateCoversRetriesOnly(t *testing.T) {
	byHand := wallRunIDAt(1, "000100", "bbbb")
	moved := func(t *testing.T, f *launcherFixture, base *orchestratorLauncher) {
		gateRun(t, f, byHand, time.Now().Add(-30*time.Minute), nil, nil)
		base.pullRequest = hostHead(pushedByPerson)
	}
	t.Run("a release bump", func(t *testing.T) {
		f, l, req := followUpFixture(t)
		moved(t, f, l.base)
		wantRetried(t, f, l, req)
	})
	t.Run("a new approval", func(t *testing.T) {
		f, l, req := retryFixture(t)
		moved(t, f, l.base)
		req.Retry = false
		wantRetried(t, f, l, req)
	})
	t.Run("the ladder's rebase", func(t *testing.T) {
		f, l, req := ladderFixture(t)
		moved(t, f, l.base)
		if err := l.LaunchLadder(context.Background(), req); err != nil || len(f.run.Executions()) != 1 {
			t.Fatalf("err = %v, %d executions", err, len(f.run.Executions()))
		}
	})
}
