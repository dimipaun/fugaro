package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// landReviewLauncher is a daemon's launcher on an installation with a review job,
// and the spec the landing step hands it for a review of PR #7.
func landReviewLauncher(t *testing.T) (*projectJobFixture, *orchestratorLauncher, orchestrator.Spec) {
	t.Helper()
	f := newReviewFixture(t)
	projectJobCheckoutYAML(t, projectJobOAuthRepoYAML)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	env, err := openCloud(context.Background(), cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	spec := residentFieldSpec()
	spec.Kind, spec.PR, spec.Recipe = orchestrator.IntentReview, kindPR, orchestrator.RecipeReview
	spec.Publish = []string{"sdk"}
	return f, &orchestratorLauncher{env: env, stderr: &strings.Builder{}, started: &launchInFlight{}}, spec
}

func TestLandReviewTaskIsTheIntents(t *testing.T) {
	f, l, spec := landReviewLauncher(t)
	ctx := context.Background()
	if err := l.CheckLaunch(ctx, spec); err != nil {
		t.Fatal(err)
	}
	stored, err := l.PrepareTask(ctx, spec, fuID)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions before the intent", n)
	}
	got := readSpec(t, f.cloudFixture, fuID)
	if got.Mode != recipe.ModeReview || got.Title != "Review of PR #7" || len(got.ReviewPRs) != 1 || got.ReviewPRs[0] != kindPR || len(got.Publish) != 0 || got.PR != 0 {
		t.Errorf("task = %+v", got)
	}
	spec.Base, spec.TaskDigest = stored.Base, stored.Digest
	// The credentials service holds the start to this.
	if what := spec.Mismatch(got, string(stored.Digest)); what != "" {
		t.Errorf("the daemon's own task is not its intent's: %s", what)
	}
	other := spec
	other.TaskDigest = orchestrator.Digest(task.Digest([]byte("x")))
	if _, err := l.Launch(ctx, other, fuID); !errors.As(err, new(*orchestrator.ItemRefused)) || len(f.run.Executions()) != 0 {
		t.Errorf("another task: %v, %d executions", err, len(f.run.Executions()))
	}
	// The first start, and a restarted daemon's.
	for _, just := range []bool{true, false, false} {
		spec.JustStored = just
		if _, err := l.Launch(ctx, spec, fuID); err != nil {
			t.Fatal(err)
		}
	}
	calls := f.run.RunRequests()
	if len(calls) != 1 || calls[0].Env["FUGARO_REVIEW_JOB"] != "1" {
		t.Fatalf("calls = %+v, want one in the review job", calls)
	}
}

func TestLandReviewNeverRunsBesideARun(t *testing.T) {
	for name, seed := range map[string]func(*testing.T, *projectJobFixture){
		"running": func(t *testing.T, f *projectJobFixture) {
			seedFollowUp(t, f.cloudFixture, daemonOtherRun, rootID, rootID, time.Now().Add(-time.Minute), runstore.StatusRunning, false)
		},
		"paused": func(t *testing.T, f *projectJobFixture) {
			seedFollowUp(t, f.cloudFixture, daemonOtherRun, rootID, rootID, time.Now().Add(-time.Minute), runstore.StatusPaused, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, l, spec := landReviewLauncher(t)
			ctx := context.Background()
			stored, err := l.PrepareTask(ctx, spec, fuID)
			if err != nil {
				t.Fatal(err)
			}
			seed(t, f)
			if _, err := l.PrepareTask(ctx, spec, daemonReviewRun); !errors.Is(err, orchestrator.ErrFollowUpBusy) {
				t.Errorf("a new review: %v, want busy", err)
			}
			spec.Base, spec.TaskDigest = stored.Base, stored.Digest
			if _, err := l.Launch(ctx, spec, fuID); !errors.Is(err, orchestrator.ErrFollowUpBusy) {
				t.Errorf("a re-issued review: %v, want busy", err)
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions", n)
			}
		})
	}
}

// What every try would meet is refused, so a person is told at once.
func TestLandReviewRefusedForGood(t *testing.T) {
	f := newLauncherFixture(t)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	spec := residentFieldSpec()
	spec.Kind, spec.PR, spec.Recipe = orchestrator.IntentReview, kindPR, orchestrator.RecipeReview
	l := f.launcher(t)
	l.env.lc.CredentialsService = nil
	slug, err := l.env.repoSlug(context.Background(), spec.Repo, checkoutOf(context.Background(), spec.Repo))
	if err != nil {
		t.Fatal(err)
	}
	o := &runOptions{repo: spec.Repo, pr: []int{kindPR}, runID: fuID}
	if _, err := l.reviewTask(context.Background(), o, slug); !errors.Is(err, orchestrator.ErrFollowUpRefused) {
		t.Errorf("no credentials service: %v, want a refusal", err)
	}
}

func TestLandReviewIsVerified(t *testing.T) {
	f := newDaemonVerify(t)
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var slugErr error
	l := &orchestratorLand{orchestratorTriage: &orchestratorTriage{identity: f.id, bucket: b}, lc: &localcfg.Config{},
		slugOf: func(context.Context, string) (string, error) { return f.slug, slugErr }}
	ask := orchestrator.ReviewAsk{Repo: "acme/app", RunID: f.run, PR: f.pr, HeadSHA: f.head, Base: f.base, TaskDigest: orchestrator.Digest(f.task)}
	got, err := l.LandReview(context.Background(), ask)
	if want := (orchestrator.LandReview{RunID: f.run, HeadSHA: f.head, Base: f.base, Verdict: runstore.VerdictShip}); err != nil || got != want {
		t.Fatalf("%+v, %v; want %+v", got, err, want)
	}
	for name, tc := range map[string]struct {
		change        func(*orchestrator.ReviewAsk)
		moved, unread bool
	}{
		"another head":         {func(a *orchestrator.ReviewAsk) { a.HeadSHA = strings.Repeat("b", 40) }, true, false},
		"another base":         {func(a *orchestrator.ReviewAsk) { a.Base = "release" }, true, false},
		"another task":         {func(a *orchestrator.ReviewAsk) { a.TaskDigest = orchestrator.Digest(task.Digest([]byte("x"))) }, false, false},
		"another pull request": {func(a *orchestrator.ReviewAsk) { a.PR++ }, false, false},
		"another run":          {func(a *orchestrator.ReviewAsk) { a.RunID = daemonOtherRun }, false, false},
		"no repository known":  {func(*orchestrator.ReviewAsk) { slugErr = errors.New("no answer") }, false, true},
	} {
		slugErr = nil
		a := ask
		tc.change(&a)
		got, err := l.LandReview(context.Background(), a)
		if err == nil || got != (orchestrator.LandReview{}) || errors.Is(err, orchestrator.ErrReviewMoved) != tc.moved || errors.Is(err, orchestrator.ErrReviewUnread) != tc.unread {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	slugErr = nil
	l.identity.url = "http://127.0.0.1:1"
	if _, err := l.LandReview(context.Background(), ask); !errors.Is(err, orchestrator.ErrReviewUnread) {
		t.Errorf("a service that is down: %v", err)
	}
}
