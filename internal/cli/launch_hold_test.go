package cli

//fugaro:labels budget,launch,resume

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const holdSays = `new runs are on hold: "Upgrading" (dana, `

func setHold(db *gcpfake.RTDB, path string, until time.Time) {
	h := map[string]any{"on": true, "by": "dana@example.com", "at": time.Now().UnixMilli(), "reason": "Upgrading"}
	if !until.IsZero() {
		h["until"] = until.UnixMilli()
	}
	db.Set(path, h)
}

// wantHeld holds err to a hold's refusal: one short line, a wait and not a
// failure of any dependency.
func wantHeld(t *testing.T, err error, line string) {
	t.Helper()
	var held *orchestrator.LaunchHeld
	if !errors.As(err, &held) || held.By != launchHoldBy || !held.CycleGoesOn || held.AskPerson {
		t.Fatalf("err = %v, want a launch held by %q", err, launchHoldBy)
	}
	if ExitCode(err) != ExitUserError || !strings.HasPrefix(err.Error(), line) || utf8.RuneCountInString(err.Error()) > 140 {
		t.Errorf("exit %d, %q: want one short line that starts %q", ExitCode(err), err, line)
	}
	if d := orchestrator.ErrKind(err).Dependency; d != "" {
		t.Errorf("a hold reads as an outage of %s", d)
	}
}

// bucketFiles is everything in the runs bucket: what a refusal must not change.
func bucketFiles(t *testing.T, f *cloudFixture) []string {
	t.Helper()
	return bucketTree(t, filepath.Join(f.dir, "runs"))
}

// wantNothing holds a refusal to leaving the bucket, the service and the
// platform as they were.
func wantNothing(t *testing.T, f *cloudFixture, before []string) {
	t.Helper()
	if after := bucketFiles(t, f); !slices.Equal(before, after) {
		t.Errorf("the bucket holds %v, want %v", after, before)
	}
	if n := len(f.route.requests()) + len(askedTickets(t, f.service)); n != 0 {
		t.Errorf("a held launch asked the service %d times", n)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("a held launch started %d executions", n)
	}
}

func TestHoldRefusesALaunch(t *testing.T) {
	for _, tc := range []struct{ path, line string }{
		{budget.PathHoldGlobal, holdSays},
		{budget.PathHoldRepo(appSlug), `new runs of acme/app are on hold: "Upgrading" (dana, `},
	} {
		f := newLaunchBudget(t, "enforce")
		setHold(f.db, tc.path, time.Time{})
		before := bucketFiles(t, f.cloudFixture)
		_, _, err := runBudget(t)
		wantHeld(t, err, tc.line)
		wantNothing(t, f.cloudFixture, before)
	}
}

func TestHoldLineIsClipped(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.db.Set(budget.PathHoldRepo(appSlug), map[string]any{"on": true, "by": strings.Repeat("d", 60), "at": 1, "until": time.Now().AddDate(1, 0, 0).UnixMilli(), "reason": strings.Repeat("r", 200)})
	env := fileEnv(t, f.cloudFixture)
	err := env.holdGateOf(context.Background(), appSlug, "acme/"+strings.Repeat("a", 90))
	wantHeld(t, err, "new runs of acme/aaa")
	if line := troubleshootDeclineCloud(err); line != err.Error() {
		t.Errorf("troubleshoot prints %q, want the hold's own line: a frame passes 140 characters", line)
	}

	f.db.Set(budget.PathHoldRepo(appSlug), map[string]any{"on": true})
	if err := env.holdGateOf(context.Background(), appSlug, ""); err == nil || err.Error() != "new runs of this repository are on hold" {
		t.Errorf("a bare hold reads %q", err)
	}
}

func TestHoldIgnoresNoBudgetCheck(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	setHold(f.db, budget.PathHoldGlobal, time.Now().Add(time.Hour))
	_, _, err := runBudget(t, "--no-budget-check")
	wantHeld(t, err, holdSays)
}

func TestHoldEnded(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	setHold(f.db, budget.PathHoldGlobal, time.Now().Add(-time.Minute))
	setHold(f.db, budget.PathHoldRepo(mustSlug("github", "acme/other")), time.Time{})
	if _, _, err := runBudget(t); err != nil {
		t.Fatal(err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Errorf("%d executions, want one", n)
	}
}

func TestHoldRefusesEveryKind(t *testing.T) {
	run := func(args ...string) func(*testing.T) (string, error) {
		return func(t *testing.T) (string, error) {
			_, errOut, err := execute(t, append([]string{"run"}, args...)...)
			return errOut, err
		}
	}
	plain := func(t *testing.T) *cloudFixture { return newLaunchBudget(t, "enforce").cloudFixture }
	root := func(t *testing.T) *cloudFixture {
		f := plain(t)
		seedRoot(t, f, rootID, time.Now().Add(-time.Hour))
		return f
	}
	two := func(t *testing.T) *cloudFixture {
		f := changeSetFixture(t)
		setMaxParallel(t, 5)
		fixedRunIDs(t)
		old := editionEE
		editionEE = true
		t.Cleanup(func() { editionEE = old })
		return f.cloudFixture
	}
	var parent string
	for name, tc := range map[string]struct {
		setup  func(*testing.T) *cloudFixture
		launch func(*testing.T) (string, error)
	}{
		"follow-up": {root, run("--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x")},
		"retry": {func(t *testing.T) *cloudFixture {
			f := plain(t)
			seedRun(t, f, budgetRun, "", "someone@example.com", false)
			return f
		}, run("--retry", budgetRun)},
		"review":     {root, run("--repo", "acme/app", "--ref", "main", "--recipe", "review-only", "--pr", "7")},
		"attempts":   {plain, run("--repo", "acme/app", "--attempts", "2", "task")},
		"change set": {two, run("--change-set", "--repo", changeSetRepos[0], "--repo", changeSetRepos[1], "Add a feature")},
		"fan-out":    {two, run("--fan-out", "--repo-glob", "acme/*", "# Task: Bump the lib")},
		"followups": {func(t *testing.T) *cloudFixture {
			f := newCloudFixture(t)
			f.serveRoute(t)
			parent = mergedParent(t, f, allDeferred(t))
			launchable(t, f)
			return f
		}, func(t *testing.T) (string, error) {
			_, errOut, err := execute(t, "followups", parent, "--launch")
			return errOut, err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := tc.setup(t)
			setHold(f.ledgerDB, budget.PathHoldGlobal, time.Time{})
			before := bucketFiles(t, f)
			errOut, err := tc.launch(t)
			wantHeld(t, err, holdSays)
			wantNothing(t, f, before)
			// Asked for the whole of it, not met at the first launch.
			if strings.Contains(errOut, "tasks were filed before") || strings.Contains(errOut, "launch 1 of") {
				t.Errorf("the hold was met inside the launches: %s", errOut)
			}
		})
	}
	// A hold on the second repository stops the first one's run too.
	for name, launch := range map[string]func(*testing.T) (string, error){
		"change set, one held": run("--change-set", "--repo", changeSetRepos[0], "--repo", changeSetRepos[1], "Add a feature"),
		"fan-out, one held":    run("--fan-out", "--repo", changeSetRepos[0], "--repo", changeSetRepos[1], "# Task: Bump the lib"),
	} {
		t.Run(name, func(t *testing.T) {
			f := two(t)
			setHold(f.ledgerDB, budget.PathHoldRepo(mustSlug("github", changeSetRepos[1])), time.Time{})
			before := bucketFiles(t, f)
			_, err := launch(t)
			wantHeld(t, err, "new runs of "+changeSetRepos[1]+" are on hold: ")
			wantNothing(t, f, before)
		})
	}
	t.Run("troubleshoot", func(t *testing.T) {
		f, job := tcLaunchFixture(t)
		setHold(f.db, budget.PathHoldGlobal, time.Time{})
		before := bucketFiles(t, f.cloudFixture)
		s := runstore.Open(job.env.bucket.Bucket, job.slug, job.spec.RunID)
		wantHeld(t, troubleshootLaunchPath(t.Context(), job.env, &runOptions{repo: job.spec.Repo}, job.slug, s, job.spec), holdSays)
		_, err := tcLaunch(t, job)
		wantHeld(t, err, holdSays)
		wantNothing(t, f.cloudFixture, before)
	})
	t.Run("a stored task", func(t *testing.T) {
		f := newLaunchBudget(t, "enforce")
		env := fileEnv(t, f.cloudFixture)
		spec := raceSpec(t, env)
		setHold(f.db, budget.PathHoldGlobal, time.Time{})
		before := bucketFiles(t, f.cloudFixture)
		_, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
		wantHeld(t, err, holdSays)
		wantNothing(t, f.cloudFixture, before)
	})
}

func TestHoldRefusesBeforeTheUpload(t *testing.T) {
	f := artifactAttachFixture(t)
	f.serveRoute(t)
	setHold(f.ledgerDB, budget.PathHoldGlobal, time.Time{})
	before := bucketFiles(t, f)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--recipe", "sizzle", "--run-id", budgetRun, "--attach", attachShot(t, "shot.png", "x"), "Render the nightly bundle")
	wantHeld(t, err, holdSays)
	wantNothing(t, f, before)
}

func TestHoldRefusesTheOrchestrator(t *testing.T) {
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "land the daemon", Repo: "acme/app", Recipe: "standard", Brief: "Start the run this attempt recorded."}
	const runID = "20261117-050000-abcd"
	ctx := context.Background()
	t.Run("daemon", func(t *testing.T) {
		f := newLauncherFixture(t)
		setHold(f.db, budget.PathHoldGlobal, time.Time{})
		before := bucketFiles(t, f.cloudFixture)
		_, err := f.launcher(t).Launch(ctx, spec, runID)
		wantHeld(t, err, holdSays)
		wantNothing(t, f.cloudFixture, before)
	})
	t.Run("before anything is asked", func(t *testing.T) {
		f, l, req := followUpFixture(t)
		setHold(f.db, budget.PathHoldGlobal, time.Time{})
		before, reads := bucketFiles(t, f.cloudFixture), 0
		prev := readRepoConfigAtRef
		readRepoConfigAtRef = func(context.Context, *cloudEnv, string, string) ([]byte, error) {
			reads++
			return nil, remote(errors.New("503"))
		}
		t.Cleanup(func() { readRepoConfigAtRef = prev })
		issue, unread, item := spec, req, req.Item
		issue.External = "github:acme/app#12"
		unread.Spec.PR = 8 // a chain that cannot be resolved
		item.Repo, item.RunID = "acme/app", rootID
		ladder := &orchestratorLadderLauncher{base: l.base}
		for name, launch := range map[string]func() error{
			"launch":               func() error { _, err := l.base.Launch(ctx, spec, runID); return err },
			"launch of an issue":   func() error { _, err := l.base.Launch(ctx, issue, runID); return err },
			"follow-up":            func() error { return l.LaunchFollowUp(ctx, req) },
			"unreadable follow-up": func() error { return l.LaunchFollowUp(ctx, unread) },
			"ladder review": func() error {
				return ladder.LaunchLadder(ctx, orchestrator.LadderRequest{Item: item, RunID: fuID, Recipe: reviewOnlyRecipe})
			},
			"ladder rebase": func() error {
				return ladder.LaunchLadder(ctx, orchestrator.LadderRequest{Item: item, RunID: fuID, Recipe: orchestrator.RecipeRebase})
			},
			"ladder judge": func() error {
				return ladder.LaunchLadder(ctx, orchestrator.LadderRequest{Item: item, RunID: fuID, Recipe: orchestrator.RecipeMergeJudge})
			},
		} {
			err := launch()
			if !errors.As(err, new(*orchestrator.LaunchHeld)) || !strings.Contains(err.Error(), holdSays) || errors.Is(err, orchestrator.ErrFollowUpRefused) || orchestrator.ErrKind(err).Dependency != "" {
				t.Errorf("%s: %v, want the hold", name, err)
			}
		}
		if reads != 0 {
			t.Errorf("held launches read the repository's file %d times", reads)
		}
		wantNothing(t, f.cloudFixture, before)
	})
	t.Run("a launched run is still reported", func(t *testing.T) {
		f := newLauncherFixture(t)
		l := f.launcher(t)
		if _, err := l.Launch(ctx, spec, runID); err != nil {
			t.Fatal(err)
		}
		setHold(f.db, budget.PathHoldGlobal, time.Time{})
		if got, err := l.Launch(ctx, spec, runID); err != nil || got != runID {
			t.Errorf("the launched run answered %q, %v", got, err)
		}
		// The judge's launch reaches the task's write with a run that went.
		if _, _, err := l.prepare(withoutCheckout(ctx), spec, spec.Brief, runID); err != nil {
			t.Errorf("preparing a launched run: %v", err)
		}
	})
	t.Run("resident", func(t *testing.T) {
		f := newLauncherFixture(t)
		seedResidentRun(t, f, runID, spec, "dana@example.com")
		s := f.runStore(t, runID)
		ts, err := s.ReadTask(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ts.KnownFailures = &task.KnownFailures{Tests: []string{"planted"}}
		if err := s.WriteTask(ctx, ts); err != nil {
			t.Fatal(err)
		}
		setHold(f.db, budget.PathHoldGlobal, time.Time{})
		_, err = f.resident(t).Launch(ctx, spec, runID)
		wantHeld(t, err, holdSays)
		if got, err := s.ReadTask(ctx); err != nil || got.KnownFailures == nil {
			t.Errorf("a held launch rewrote the task: %+v, %v", got, err)
		}
	})
}

func TestHoldRefusesAResume(t *testing.T) {
	r := newResumeRig(t)
	const paused = "20261206-000100-abcd"
	pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))
	setHold(r.f.ledgerDB, budget.PathHoldGlobal, time.Time{})
	pause := func() any { return r.f.ledgerDB.Value(runstore.PauseNodePath(appSlug, paused)) }
	before, files := pause(), bucketFiles(t, r.f)

	_, _, err := execute(t, "resume", paused)
	wantHeld(t, err, holdSays)
	wantNothing(t, r.f, files)
	if r.calls != 0 || !reflect.DeepEqual(before, pause()) {
		t.Errorf("%d grants, pause %v, want none and %v", r.calls, pause(), before)
	}
	b, err := blob.OpenBucket(context.Background(), r.f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if e, err := runstore.ReadResumeIndex(context.Background(), b, appSlug, paused); err != nil || e != nil {
		t.Errorf("the resume index holds %+v, %v, want nothing", e, err)
	}

	r.f.ledgerDB.Set(budget.PathHoldGlobal, map[string]any{"on": false, "at": time.Now().UnixMilli()})
	if _, errOut, err := execute(t, "resume", paused); err != nil {
		t.Fatalf("the resume after the lift: %v\n%s", err, errOut)
	}
	if n := len(r.f.run.Executions()); n != 1 {
		t.Errorf("%d executions after the lift, want one", n)
	}
}

func TestHoldNamesAResumeThatStarted(t *testing.T) {
	const paused, resumer = "20261206-000100-abcd", "20261206-000200-8677"
	t.Run("started", func(t *testing.T) {
		r := newResumeRig(t)
		pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))
		if _, errOut, err := execute(t, "resume", paused); err != nil {
			t.Fatalf("%v\n%s", err, errOut)
		}
		want, _, err := execute(t, "resume", paused)
		if err != nil || !strings.Contains(want, "was already resumed as") {
			t.Fatalf("%q, %v", want, err)
		}
		setHold(r.f.ledgerDB, budget.PathHoldGlobal, time.Time{})
		files, calls := bucketFiles(t, r.f), r.calls
		if got, _, err := execute(t, "resume", paused); err != nil || got != want {
			t.Errorf("under a hold: %q, %v, want %q", got, err, want)
		}
		if after := bucketFiles(t, r.f); !slices.Equal(files, after) || r.calls != calls || len(r.f.run.Executions()) != 1 {
			t.Errorf("a repeated resume did something: %v, want %v", after, files)
		}
	})
	t.Run("indexed, never launched", func(t *testing.T) {
		r := newResumeRig(t)
		pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))
		b, err := blob.OpenBucket(context.Background(), r.f.bucket)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		if err := runstore.PutResumeIndex(context.Background(), b, runstore.ResumeIndexEntry{Slug: appSlug, PausedRun: paused, Resumer: resumer, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		setHold(r.f.ledgerDB, budget.PathHoldGlobal, time.Time{})
		files := bucketFiles(t, r.f)
		_, _, err = execute(t, "resume", paused)
		wantHeld(t, err, holdSays)
		wantNothing(t, r.f, files)
	})
}

// holdReads counts the reads of the holds, and fails them where fail is set.
type holdReads struct {
	n    atomic.Int32
	fail bool
}

func (h *holdReads) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, budget.PathHold) {
		h.n.Add(1)
		if h.fail {
			return nil, errors.New("connection reset")
		}
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (h *holdReads) use(t *testing.T) {
	t.Helper()
	prev := budgetTransport
	budgetTransport = h
	t.Cleanup(func() { budgetTransport = prev })
}

func TestHoldUnreadableIsAnOutage(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	(&holdReads{fail: true}).use(t)
	before := bucketFiles(t, f.cloudFixture)
	_, _, err := runBudget(t)
	if ExitCode(err) != ExitRemoteError || !strings.HasPrefix(err.Error(), "whether new runs are on hold could not be read: ") || utf8.RuneCountInString(err.Error()) > 140 {
		t.Fatalf("exit %d, err = %v", ExitCode(err), err)
	}
	if k := orchestrator.ErrKind(err); k.Dependency != orchestrator.DepDatabase || k.Kind != orchestrator.FailureInfrastructure {
		t.Errorf("the failure sorts as %+v, want an outage of the database", k)
	}
	wantNothing(t, f.cloudFixture, before)
}

func TestHoldIsReadOncePerLaunch(t *testing.T) {
	newLaunchBudget(t, "enforce")
	h := &holdReads{}
	h.use(t)
	if _, _, err := runBudget(t); err != nil {
		t.Fatal(err)
	}
	if n := h.n.Load(); n != 1 {
		t.Errorf("one launch read the holds %d times", n)
	}
}

func TestLaunchedRunIDUnderAHoldStillReports(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	if _, _, err := runBudget(t); err != nil {
		t.Fatal(err)
	}
	setHold(f.db, budget.PathHoldGlobal, time.Time{})
	out, _, err := runBudget(t, "--json")
	var res launchResult
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || res.Status != "already-launched" {
		t.Errorf("repeating the run ID: %v\n%s", err, out)
	}
	if _, _, err := execute(t, "run", "--retry", budgetRun); err == nil || errors.As(err, new(*orchestrator.LaunchHeld)) {
		t.Errorf("--retry of a launched run: %v, want its own refusal", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Errorf("%d executions, want one", n)
	}
}

var launchHeldAnswer = ticketAnswer{Status: http.StatusServiceUnavailable,
	Body: `{"error":"` + identitywire.LaunchHeld + `","message":"` + identitywire.LaunchHeldMessage + `"}`}

func heldRoute(identitywire.LaunchRequest) (int, []byte) {
	return launchHeldAnswer.Status, []byte(launchHeldAnswer.Body)
}

// heldGrant is the real grant call, against a service that holds new runs.
func heldGrant(t *testing.T) *launchService {
	t.Helper()
	svc := newLaunchService(t, map[string]ticketAnswer{credsvc.SlipPath: launchHeldAnswer, credsvc.PauseResumePath: launchHeldAnswer})
	prev, prevID := slipGrant, slipIdentity
	slipGrant = func(ctx context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return slipGrantOverService(ctx, svc.serviceURL(), req)
	}
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: fakeLauncherToken}, nil }
	t.Cleanup(func() { slipGrant, slipIdentity = prev, prevID })
	return svc
}

func wantNoClaim(t *testing.T, f *cloudFixture) {
	t.Helper()
	for _, o := range bucketFiles(t, f) {
		if strings.HasSuffix(o, "/launching") {
			t.Errorf("a held launch kept its claim: %s", o)
		}
	}
}

func TestServiceHoldOnTheSlipGrantStartsNothing(t *testing.T) {
	t.Run("cloud run", func(t *testing.T) {
		r := newSlipLaunchRig(t)
		svc := heldGrant(t)
		_, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now())
		wantHeld(t, err, identitywire.LaunchHeldMessage)
		if n := len(r.f.run.Executions()) + len(r.f.route.launches()); n != 0 || len(svc.asked()) != 1 || r.warned.Len() != 0 {
			t.Errorf("%d starts, %d grants asked, warned %q: want none, one and nothing", n, len(svc.asked()), r.warned)
		}
		if c, err := runstore.Open(r.env.bucket.Bucket, appSlug, r.spec.RunID).ReadClaim(context.Background()); !errors.Is(err, runstore.ErrNotFound) {
			t.Errorf("the claim is %+v, %v, want it released", c, err)
		}
	})
	t.Run("with a source to drop", func(t *testing.T) {
		r := newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
			chainCheckout(t, f.cloudFixture, tcDiagnoseLaunchYAML)
			f.appendConfig(t, tcDiagnoseOwnPoolYAML)
		})
		text, _ := recipe.CatalogText(recipe.TroubleshootRecipe)
		r.spec.ProjectLayer = chainLayer(tcDiagnoseLaunchYAML)
		r.spec.Recipe = &task.Recipe{Name: recipe.TroubleshootRecipe, Source: string(recipe.SourceCatalog), SHA256: recipe.Sum(text), YAML: string(text)}
		r.spec.Mode, r.spec.ReviewClass = recipe.ModeArtifact, true
		svc := heldGrant(t)
		_, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now())
		wantHeld(t, err, identitywire.LaunchHeldMessage)
		if n := len(svc.asked()); n != 1 {
			t.Errorf("a held grant was asked %d times, want once", n)
		}
	})
	t.Run("batch", func(t *testing.T) {
		w := newBatchLaunchWorld(t, batchAnswers(time.Now().Add(time.Hour)))
		projectJobCheckoutYAML(t, cascadeLaunchYAML)
		svc := heldGrant(t)
		creates, err := w.launch(t)
		wantHeld(t, err, identitywire.LaunchHeldMessage)
		if len(creates) != 0 || len(svc.asked()) != 1 {
			t.Errorf("%d Batch jobs and %d grants asked, want none and one", len(creates), len(svc.asked()))
		}
		wantNoClaim(t, w.f.cloudFixture)
	})
	t.Run("local", func(t *testing.T) {
		w := newLocalWorld(t)
		svc := heldGrant(t)
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", budgetRun, "do the thing")
		wantHeld(t, err, identitywire.LaunchHeldMessage)
		if len(w.d.argv) != 0 || len(w.route.reqs) != 0 || len(svc.asked()) != 1 {
			t.Errorf("%d containers, %d route calls, %d grants asked: want none, none and one", len(w.d.argv), len(w.route.reqs), len(svc.asked()))
		}
		wantNoClaim(t, w.f)
	})
}

func TestServiceHoldIsHeld(t *testing.T) {
	for name, program := range map[string]func(*fixtureRoute){
		"probe": func(r *fixtureRoute) { r.answerProbe(heldRoute) },
		"start": func(r *fixtureRoute) { r.answerLaunch(heldRoute) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			program(f.route)
			_, _, err := runBudget(t)
			wantHeld(t, err, identitywire.LaunchHeldMessage)
			wantNoClaim(t, f.cloudFixture)
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions, want none", n)
			}
		})
	}
	t.Run("resume", func(t *testing.T) {
		r := newResumeRig(t)
		const paused = "20261206-000100-abcd"
		pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))
		svc := heldGrant(t)
		_, _, err := execute(t, "resume", paused)
		wantHeld(t, err, identitywire.LaunchHeldMessage)
		if a := svc.asked(); len(a) != 1 || a[0].Path != credsvc.PauseResumePath {
			t.Errorf("the service was asked %+v, want the resume route once", a)
		}
		wantNoClaim(t, r.f)
		if n := len(r.f.run.Executions()); n != 0 {
			t.Errorf("%d executions, want none", n)
		}
	})
	t.Run("ticket", func(t *testing.T) {
		r := servedTicketWorld(t, releaseIdentity, map[string]ticketAnswer{identitywire.TicketPath: launchHeldAnswer})
		_, err := r.ask(t)
		wantHeld(t, err, identitywire.LaunchHeldMessage)
		if len(r.waits) != 0 || len(r.svc.asked()) != 1 {
			t.Errorf("a held ticket was asked %d times, waits %v: want once", len(r.svc.asked()), r.waits)
		}
	})
	t.Run("ticket of a batch launch", func(t *testing.T) {
		w := newBatchLaunchWorld(t, batchAnswers(time.Now().Add(time.Hour), identitywire.TicketPath, launchHeldAnswer))
		creates, err := w.launch(t)
		wantHeld(t, err, identitywire.LaunchHeldMessage)
		if len(creates) != 0 {
			t.Errorf("%d Batch jobs, want none", len(creates))
		}
		wantNoClaim(t, w.f.cloudFixture)
	})
	t.Run("ticket of a local run", func(t *testing.T) {
		w := newLocalWorld(t)
		launchAskTicket = func(context.Context, *launchIssuer, identitywire.TicketRequest) (identitywire.TicketResponse, error) {
			return identitywire.TicketResponse{}, launchTicketRefusal(identitywire.TicketRequest{Slug: appSlug, Run: budgetRun}, launchHeldAnswer.Status, []byte(launchHeldAnswer.Body))
		}
		var out bytes.Buffer
		launchWarn = &out
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", budgetRun, "do the thing")
		wantHeld(t, err, identitywire.LaunchHeldMessage)
		if len(w.d.argv)+len(w.route.reqs) != 0 || strings.Contains(out.String(), "running in the cloud") {
			t.Errorf("a held local run went on: %d containers, %d route calls, %q", len(w.d.argv), len(w.route.reqs), out.String())
		}
	})
}
