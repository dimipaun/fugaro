package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const ladderNewerRun = "20261108-100000-beef"

type ladderReadFixture struct {
	*triageFixture
	r    orchestratorLadderReader
	item orchestrator.WorkItem
}

// newLadderReadFixture is one failed item whose run opened pull request 7 and left
// it a draft. Nothing here writes a pull-request index.
func newLadderReadFixture(t *testing.T) *ladderReadFixture {
	t.Helper()
	tf := newTriageFixture(t, nil)
	f := &ladderReadFixture{triageFixture: tf, r: orchestratorLadderReader{tf.triage}}
	f.item = orchestrator.WorkItem{ID: "wi-1", Repo: "acme/app", RunID: triageRunID}
	f.run(t, triageRunID, nil, func(r *runstore.Record) { r.Outcome = runstore.OutcomeDraft })
	return f
}

// run writes one run on the pull request.
func (f *ladderReadFixture) run(t *testing.T, id string, spec func(*task.Spec), rec func(*runstore.Record)) {
	t.Helper()
	s := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x", RequestedBy: "someone@example.com"}
	if spec != nil {
		spec(s)
	}
	r := &runstore.Record{
		Version: 1, RunID: id, Repo: "acme/app", Workflow: "web", Status: runstore.StatusSucceeded, Stage: "finalize",
		StartedAt: orchestratorTestNow.Add(-3 * time.Hour), CostUSD: 2,
		Rigor: &runstore.RigorRecord{Level: rigor.Pro},
		PR:    &runstore.PRRef{Number: triagePRNumber},
	}
	if rec != nil {
		rec(r)
	}
	store := runstore.Open(f.d.env.bucket.Bucket, appSlug, id)
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutFile(context.Background(), "task.json", raw, "application/json"); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteRecord(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func (f *ladderReadFixture) facts(t *testing.T) orchestrator.LadderReading {
	t.Helper()
	got, err := f.r.LadderFacts(context.Background(), f.item)
	if err != nil {
		t.Fatal(err)
	}
	// The fake server's clock runs on from where it was set.
	got.Elapsed = got.Elapsed.Truncate(time.Minute)
	return got
}

func ready(r *runstore.Record) { r.Outcome = runstore.OutcomeReady }

func TestLadderFactsOfAStalledPullRequest(t *testing.T) {
	f := newLadderReadFixture(t)
	f.run(t, triageRunID, nil, func(r *runstore.Record) {
		r.Outcome = runstore.OutcomeDraft
		r.Reviews = []runstore.ReviewSummary{{Round: 1, Verdict: "fix first"}}
		round := runstore.TriageRound{Entries: []runstore.TriageEntry{{Key: "0123456789abcdef"}}}
		r.Triage = &runstore.TriageRecord{Rounds: []runstore.TriageRound{round, round}}
	})
	want := orchestrator.LadderReading{
		Read: true, PROpen: true, Stalled: true, Mode: rigor.Pro, Elapsed: 3 * time.Hour, CostUSD: 2,
		Churn: escalation.KindSame, HeadSHA: triageHeadSHA, LastReviewBlocking: true,
	}
	if got := f.facts(t); got != want {
		t.Errorf("facts = %+v\nwant    %+v", got, want)
	}
}

func TestLadderFactsMissingRecordIsUnread(t *testing.T) {
	f := newLadderReadFixture(t)
	f.item.RunID = "20261108-080000-dead"
	if got := f.facts(t); got.Read {
		t.Errorf("facts = %+v, want unread", got)
	}
}

func TestLadderFactsNewerReadyRunIsNotStalled(t *testing.T) {
	f := newLadderReadFixture(t)
	f.run(t, ladderNewerRun, nil, ready)
	if got := f.facts(t); !got.Read || !got.PROpen || got.Stalled {
		t.Errorf("facts = %+v, want open and not stalled", got)
	}
	// A rebase beside it says nothing, unless it halted.
	f.run(t, "20261108-103000-cafe", func(s *task.Spec) {
		s.Recipe = &task.Recipe{Name: orchestrator.RecipeRebase, Source: "catalog", YAML: "x", SHA256: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"}
	}, nil)
	if got := f.facts(t); got.Stalled {
		t.Errorf("after a rebase: %+v, want not stalled", got)
	}
}

func TestLadderFactsRungTwoReadyIsStalled(t *testing.T) {
	f := newLadderReadFixture(t)
	f.run(t, ladderNewerRun, nil, ready)
	log := f.r.orchestratorTriage
	if err := log.Append(context.Background(), orchestrator.Entry{Subject: "wi-1", Transition: "ladder-r2", RunID: ladderNewerRun}); err != nil {
		t.Fatal(err)
	}
	if got := f.facts(t); !got.Stalled {
		t.Errorf("facts = %+v, want the ladder's own ready run stalled", got)
	}
}

func TestLadderFactsPersonsEscalateReadyIsNotStalled(t *testing.T) {
	f := newLadderReadFixture(t)
	f.run(t, ladderNewerRun, func(s *task.Spec) {
		s.Recipe = &task.Recipe{Name: orchestrator.RecipeEscalate, Source: "catalog", YAML: "x", SHA256: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"}
	}, ready)
	if got := f.facts(t); got.Stalled {
		t.Errorf("facts = %+v, want not stalled", got)
	}
}

func TestLadderFactsHaltedReviewDoesNotCount(t *testing.T) {
	f := newLadderReadFixture(t)
	f.run(t, ladderNewerRun, func(s *task.Spec) { s.Mode, s.ReviewPRs = recipe.ModeReview, []int{triagePRNumber} },
		func(r *runstore.Record) { r.Status = runstore.StatusHalted })
	if got := f.facts(t); !got.Stalled {
		t.Errorf("facts = %+v, want stalled: the review is left aside", got)
	}
	f.run(t, ladderNewerRun, nil, func(r *runstore.Record) { r.Status = runstore.StatusHalted })
	if got := f.facts(t); got.Stalled {
		t.Errorf("facts = %+v, want a halted run not stalled", got)
	}
}

// A run a person cancelled is their decision: the ladder starts nothing after it.
func TestLadderFactsCancelledRunIsNotStalled(t *testing.T) {
	for name, spec := range map[string]func(*task.Spec){
		"follow-up": nil,
		"rebase": func(s *task.Spec) {
			s.Recipe = &task.Recipe{Name: orchestrator.RecipeRebase, Source: "catalog", YAML: "x", SHA256: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadderReadFixture(t)
			f.run(t, ladderNewerRun, spec, func(r *runstore.Record) { r.Status = runstore.StatusCancelled })
			if got := f.facts(t); !got.Read || got.Stalled {
				t.Errorf("facts = %+v, want read and not stalled", got)
			}
		})
	}
}

func TestLadderFactsReviewNeverSetsTheMode(t *testing.T) {
	f := newLadderReadFixture(t)
	f.run(t, triageRunID, nil, func(r *runstore.Record) { r.Rigor.Level = rigor.Critical })
	f.run(t, ladderNewerRun, func(s *task.Spec) { s.Mode, s.ReviewPRs = recipe.ModeReview, []int{triagePRNumber} },
		func(r *runstore.Record) { r.Outcome, r.Rigor.Level = runstore.OutcomeReviewed, rigor.Startup })
	if got := f.facts(t); got.Mode != rigor.Critical {
		t.Errorf("mode = %q, want critical", got.Mode)
	}
	// The judge's run is no review by mode, and counts no more than one.
	f.run(t, "20261108-103000-cafe", func(s *task.Spec) { s.Mode = recipe.ModeEvaluate },
		func(r *runstore.Record) { r.Outcome, r.Rigor.Level = runstore.OutcomeNone, rigor.Startup })
	if got := f.facts(t); got.Mode != rigor.Critical {
		t.Errorf("after a judge: mode = %q, want critical", got.Mode)
	}
}

func TestLadderFactsPersonsRunIsRunning(t *testing.T) {
	for name, spec := range map[string]func(*task.Spec){
		"run":    nil,
		"review": func(s *task.Spec) { s.Mode, s.ReviewPRs = recipe.ModeReview, []int{triagePRNumber} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadderReadFixture(t)
			f.run(t, ladderNewerRun, spec, func(r *runstore.Record) {
				r.Status = runstore.StatusRunning
				if name == "review" {
					r.PR = nil // a review names its pull request when it ends
				}
			})
			exec := startRunExecution(f.cloudFixture, testutil.JobNamed(appSlug, "web"), appSlug, ladderNewerRun)
			if err := runstore.Open(f.d.env.bucket.Bucket, appSlug, ladderNewerRun).WriteLaunch(context.Background(),
				&runstore.Launch{Version: 1, RunID: ladderNewerRun, Execution: exec, LaunchedAt: orchestratorTestNow}); err != nil {
				t.Fatal(err)
			}
			// The ended run's start must not pass for the review's.
			if got := f.facts(t); got.Running == "" || got.RunningSince.IsZero() != (name == "review") {
				t.Errorf("facts = %+v, want a run going, and since when only where it is known", got)
			}
		})
	}
}

func TestLadderEnginesReadThePolicy(t *testing.T) {
	f := newLadderReadFixture(t)
	publishPolicy(t, f.launchBudgetFixture, fmt.Sprintf(`{"version":%d,`, projectpolicy.Version)+
		`"engines":{"small":{"strength":1},"big":{"strength":3},"plain":{"description":"no strength"}},"engine":{"default":"small"}}`)
	strengths, current, err := f.r.LadderEngines(context.Background(), f.item)
	if err != nil {
		t.Fatal(err)
	}
	if len(strengths) != 2 || strengths["small"] != 1 || strengths["big"] != 3 || current != "small" {
		t.Errorf("strengths %v, current %q", strengths, current)
	}
}

// ladderService records the comment requests the daemon sends.
func ladderService(t *testing.T, f *ladderReadFixture) *[]creds.LadderCommentRequest {
	t.Helper()
	var got []creds.LadderCommentRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req creds.LadderCommentRequest
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &req); err != nil || r.URL.Path != creds.LadderCommentPath {
			t.Errorf("request %s %q: %v", r.URL.Path, body, err)
		}
		got = append(got, req)
	}))
	t.Cleanup(srv.Close)
	withLabelIdentity(t)
	f.r.identity = orchestratorIdentity{account: "orch@example.invalid", url: srv.URL}
	repo := f.d.env.lc.Repos["acme/app"]
	repo.GitHubAppID = "12345"
	f.d.env.lc.Repos["acme/app"] = repo
	return &got
}

func ladderBody(run string) string {
	return "**Fugaro:** moved.\n\n" + gitprov.TransitionMarker(run, "R2")
}

func TestLadderCommentGoesToTheItemsRepository(t *testing.T) {
	f := newLadderReadFixture(t)
	got := ladderService(t, f)
	if err := f.r.LadderComment(context.Background(), f.item, ladderBody(ladderNewerRun)); err != nil {
		t.Fatal(err)
	}
	want := creds.LadderCommentRequest{Repository: "acme/app", AppID: "12345", Number: triagePRNumber, RunID: triageRunID, Rung: "R2", LadderRun: ladderNewerRun}
	if len(*got) != 1 || (*got)[0] != want {
		t.Errorf("requests = %+v, want %+v", *got, want)
	}
}

func TestLadderCommentOnARetriedItemNamesTheOpener(t *testing.T) {
	f := newLadderReadFixture(t)
	got := ladderService(t, f)
	f.run(t, ladderNewerRun, nil, nil)
	f.item.RunID = ladderNewerRun
	if err := f.r.LadderComment(context.Background(), f.item, ladderBody(ladderNewerRun)); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || (*got)[0].RunID != triageRunID {
		t.Errorf("requests = %+v, want the opener %s", *got, triageRunID)
	}
}

func TestLadderCommentLogKeyedReads(t *testing.T) {
	f := newLadderReadFixture(t)
	ctx := context.Background()
	id := orchestrator.EntryID("wi-1", "ladder-r2")
	if ok, err := f.r.Logged(ctx, id); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := f.r.Append(ctx, orchestrator.Entry{Subject: "wi-1", Transition: "ladder-r2"}); err != nil {
		t.Fatal(err)
	}
	if at, ok, err := f.r.LoggedAt(ctx, id); !ok || err != nil || !at.Equal(orchestratorTestNow) {
		t.Error(at, ok, err)
	}
}
