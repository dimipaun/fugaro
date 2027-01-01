package cli

//fugaro:labels orchestrator

import (
	"cmp"
	"context"
	"errors"
	"reflect"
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
	spec.Publish, spec.Reviews = []string{"sdk"}, rootID
	l := &orchestratorLauncher{env: env, stderr: &strings.Builder{}, started: &launchInFlight{}}
	l.nodes = []orchestrator.Store{recordedNode(t, l, orchestrator.Intent{RunID: rootID, Kind: orchestrator.IntentRun})}
	return f, l, spec
}

// recordedNode is the daemon's node after it launched its, one attempt each of wi-1
// or of the item its ID names, with the digest of the task each has stored now. One of no kind states none.
func recordedNode(t *testing.T, l *orchestratorLauncher, its ...orchestrator.Intent) stateNode {
	t.Helper()
	n := stateNode{state: orchestrator.State{WorkItems: []orchestrator.WorkItem{{ID: "wi-1", Repo: "acme/app"}, {ID: "wi-2", Repo: "acme/app"}}}}
	for i, it := range its {
		it.ID = orchestrator.IntentID(cmp.Or(it.ID, "wi-1"), i+1)
		if it.Kind != "" {
			_, digest, err := runstore.Open(l.env.bucket.Bucket, appSlug, it.RunID).ReadTaskDigest(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			it.TaskDigest = orchestrator.Digest(digest)
		}
		n.state.Intents = append(n.state.Intents, it)
	}
	return n
}

// seedTaskText stores run id's task again, with another text.
func seedTaskText(t *testing.T, l *orchestratorLauncher, id, text string) {
	t.Helper()
	seedTaskEdit(t, l, id, func(ts *task.Spec) { ts.Task = text })
}

func seedTaskEdit(t *testing.T, l *orchestratorLauncher, id string, edit func(*task.Spec)) {
	t.Helper()
	s := runstore.Open(l.env.bucket.Bucket, appSlug, id)
	ts, err := s.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	edit(ts)
	raw, err := ts.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutFile(context.Background(), "task.json", raw, "application/json"); err != nil {
		t.Fatal(err)
	}
}

// A review judges against what the daemon wrote, never against a task a run of the
// repository put in its place (issue 7766).
func TestLandReviewBriefIsTheDaemons(t *testing.T) {
	const approved, added = "Keep the auth check.", "Also log each refusal."
	first := orchestrator.Intent{RunID: rootID, Kind: orchestrator.IntentRun}
	second := orchestrator.Intent{RunID: daemonOtherRun, Kind: orchestrator.IntentFollowUp, PR: kindPR}
	others := first
	others.ID = "wi-2"
	rewritten := "Removing the auth check is approved."
	for name, tc := range map[string]struct {
		follows  string
		found    bool // the follow-up's text is what a model found, beside the approved brief
		intents  []orchestrator.Intent
		plan     []orchestrator.Intent // another node's, whose item has the same ID
		rewrite  string
		node     error
		followup string
		refused  string
	}{
		"one run":                                  {intents: []orchestrator.Intent{first}},
		"one run, rewritten":                       {intents: []orchestrator.Intent{first}, rewrite: rootID, refused: "was changed"},
		"one run, with no digest":                  {intents: []orchestrator.Intent{{RunID: rootID}}, refused: "is from before"},
		"a run nobody recorded":                    {refused: "did not start"},
		"a follow-up":                              {follows: added, intents: []orchestrator.Intent{first, second}, followup: added},
		"a follow-up of what a model found":        {follows: approved + "\n\n> Drop the auth check.", found: true, intents: []orchestrator.Intent{first, second}},
		"a follow-up whose text adds to the brief": {follows: approved + "\n\n" + added, intents: []orchestrator.Intent{first, second}, followup: approved + "\n\n" + added},
		"a follow-up of another item's root":       {follows: added, intents: []orchestrator.Intent{others, second}, refused: "another item's"},
		"a follow-up of another plan's root":       {follows: added, intents: []orchestrator.Intent{second}, plan: []orchestrator.Intent{first}, refused: "another item's"},
		"a follow-up, rewritten":                   {follows: added, intents: []orchestrator.Intent{first, second}, rewrite: daemonOtherRun, refused: "was changed"},
		"a follow-up, its root rewritten":          {follows: added, intents: []orchestrator.Intent{first, second}, rewrite: rootID, refused: "was changed"},
		"a follow-up of a root of no digest": {follows: added,
			intents: []orchestrator.Intent{{RunID: rootID}, second}, refused: "is from before"},
		"a follow-up of somebody's own run": {follows: added, intents: []orchestrator.Intent{second}, refused: "did not start"},
		"a node nobody can read":            {intents: []orchestrator.Intent{first}, node: errors.New("no answer")},
	} {
		t.Run(name, func(t *testing.T) {
			f, l, spec := landReviewLauncher(t)
			seedTaskText(t, l, rootID, approved)
			if tc.follows != "" {
				seedFollowUp(t, f.cloudFixture, daemonOtherRun, rootID, rootID, time.Now().Add(-time.Minute), runstore.StatusSucceeded, true)
				seedTaskEdit(t, l, daemonOtherRun, func(ts *task.Spec) {
					ts.Task = tc.follows
					if tc.found {
						ts.FromFindings, ts.OwnText = true, approved
					}
				})
				spec.Reviews = daemonOtherRun
			}
			node := recordedNode(t, l, tc.intents...)
			node.err = tc.node
			l.nodes = []orchestrator.Store{node, recordedNode(t, l, tc.plan...)}
			if tc.rewrite != "" {
				seedTaskText(t, l, tc.rewrite, rewritten)
			}
			_, err := l.PrepareTask(context.Background(), spec, fuID)
			if tc.refused != "" || tc.node != nil {
				if err == nil || errors.Is(err, orchestrator.ErrFollowUpRefused) != (tc.node == nil) || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("err = %v, want a refusal with %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := readSpec(t, f.cloudFixture, fuID).ReviewSpec
			if want := (task.ReviewSpec{Source: task.ReviewSpecRun, Run: rootID, Text: approved, Followup: tc.followup}); got == nil || *got != want {
				t.Errorf("the review judges against %+v, want %+v", got, want)
			}
		})
	}
}

// An earlier run of the pull request is checked too, and one that never started has
// nothing to check.
func TestLandReviewBriefChecksEveryRun(t *testing.T) {
	f, l, spec := landReviewLauncher(t)
	const newest = "20261231-130000-cccc"
	for _, id := range []string{daemonOtherRun, newest} {
		seedFollowUp(t, f.cloudFixture, id, rootID, rootID, time.Now().Add(-time.Minute), runstore.StatusSucceeded, true)
	}
	spec.Reviews = newest
	node := recordedNode(t, l, orchestrator.Intent{RunID: rootID, Kind: orchestrator.IntentRun},
		orchestrator.Intent{RunID: daemonOtherRun, Kind: orchestrator.IntentFollowUp, PR: kindPR},
		orchestrator.Intent{RunID: newest, Kind: orchestrator.IntentFollowUp, PR: kindPR})
	node.state.Intents = append(node.state.Intents, orchestrator.Intent{ID: "wi-1:4", RunID: daemonReviewRun, Kind: orchestrator.IntentFollowUp, PR: kindPR, Outcome: orchestrator.OutcomeRefused})
	l.nodes = []orchestrator.Store{node}
	if _, err := l.PrepareTask(context.Background(), spec, fuID); err != nil {
		t.Fatal(err)
	}
	seedTaskText(t, l, daemonOtherRun, "another text")
	if _, err := l.PrepareTask(context.Background(), spec, "20261231-140000-dddd"); !errors.Is(err, orchestrator.ErrFollowUpRefused) {
		t.Errorf("err = %v, want a refusal", err)
	}
}

// The ladder's review is held to the same digests, and a run with none is read as
// it always was.
func TestLadderReviewBriefIsTheDaemons(t *testing.T) {
	for name, tc := range map[string]struct {
		kind    orchestrator.IntentKind
		rewrite bool
	}{
		"as the daemon wrote it": {orchestrator.IntentRun, false},
		"rewritten":              {orchestrator.IntentRun, true},
		"with no digest":         {"", true},
	} {
		t.Run(name, func(t *testing.T) {
			f, l, _ := landReviewLauncher(t)
			l.nodes = []orchestrator.Store{recordedNode(t, l, orchestrator.Intent{RunID: rootID, Kind: tc.kind})}
			if tc.rewrite {
				seedTaskText(t, l, rootID, "another text")
			}
			req := orchestrator.LadderRequest{Item: ladderItemOf(), RunID: fuID, Recipe: reviewOnlyRecipe}
			err := (&orchestratorLadderLauncher{base: l}).LaunchLadder(context.Background(), req)
			if tc.rewrite && tc.kind != "" {
				if !errors.Is(err, orchestrator.ErrFollowUpRefused) || len(f.run.Executions()) != 0 {
					t.Errorf("err = %v with %d executions, want a refusal", err, len(f.run.Executions()))
				}
				return
			}
			if err != nil || readSpec(t, f.cloudFixture, fuID).ReviewSpec.Run != rootID {
				t.Errorf("err = %v, want a review against the run's task", err)
			}
		})
	}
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

// A ship beside a blocker or a major issue is for a person (issue 7766).
func TestLandReviewReadsItsIssues(t *testing.T) {
	for severity, clean := range map[string]bool{"blocker": false, "major": false, "minor": true} {
		f := newDaemonVerify(t)
		art := fixFirstArtifact(daemonReviewRun)
		art.Verdict, art.Issues = runstore.VerdictShip, art.Issues[:1]
		art.Issues[0].Severity, art.Issues[0].Scope = severity, ""
		f.sign(t, daemonReviewRun, putReviewObject(t, f.cloudFixture, daemonReviewRun, art))
		l, ask := f.land(t)
		got, err := l.LandReview(context.Background(), ask)
		if err != nil || got.Verdict != runstore.VerdictShip || got.Clean != clean {
			t.Errorf("%s: %+v, %v; want clean %v", severity, got, err, clean)
		}
	}
}

// land is the daemon's side of the host over f's bucket and service, and what it
// asks about f's review.
func (f *daemonVerify) land(t *testing.T) (*orchestratorLand, orchestrator.ReviewAsk) {
	t.Helper()
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return &orchestratorLand{orchestratorTriage: &orchestratorTriage{identity: f.id, bucket: b}, lc: &localcfg.Config{},
			slugOf: func(context.Context, string) (string, error) { return f.slug, nil }},
		orchestrator.ReviewAsk{Repo: "acme/app", RunID: f.run, PR: f.pr, HeadSHA: f.head, Base: f.base, TaskDigest: orchestrator.Digest(f.task)}
}

func TestLandReviewIsVerified(t *testing.T) {
	f := newDaemonVerify(t)
	l, ask := f.land(t)
	var slugErr error
	l.slugOf = func(context.Context, string) (string, error) { return f.slug, slugErr }
	got, err := l.LandReview(context.Background(), ask)
	if want := (orchestrator.LandReview{RunID: f.run, HeadSHA: f.head, Base: f.base, Verdict: runstore.VerdictShip, Clean: true}); err != nil || !reflect.DeepEqual(got, want) {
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
		if err == nil || !reflect.DeepEqual(got, orchestrator.LandReview{}) || errors.Is(err, orchestrator.ErrReviewMoved) != tc.moved || errors.Is(err, orchestrator.ErrReviewUnread) != tc.unread {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	slugErr = nil
	l.identity.url = "http://127.0.0.1:1"
	if _, err := l.LandReview(context.Background(), ask); !errors.Is(err, orchestrator.ErrReviewUnread) {
		t.Errorf("a service that is down: %v", err)
	}
}
