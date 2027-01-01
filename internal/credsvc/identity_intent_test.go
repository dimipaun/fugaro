package credsvc

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/task"
)

const intentPR = 7

// intend stores the task of one kind and records its open intent, and answers
// both for a test to change. put writes them again.
func (r *launchRig) intend(t *testing.T, kind orchestrator.IntentKind) (*task.Spec, *orchestrator.Intent, func()) {
	t.Helper()
	item := orchestratedItemIn("wi-1", testRepoPath, orchestrator.PhaseReview)
	it := orchestratedAttempt(item, 1, r.run, "")
	ts := &task.Spec{Version: 1, RunID: r.run, Repo: testRepoPath, Ref: "main", Title: "A task", Engine: "fast"}
	it.Kind, it.Engine, it.Base = kind, "fast", "main"
	name := ""
	switch kind {
	case orchestrator.IntentFollowUp, orchestrator.IntentRebase:
		ts.Branch, ts.PR, ts.PreviousRun = "fugaro/20260101-000000-aaaa", intentPR, "20260101-000000-aaaa"
	case orchestrator.IntentReview:
		name, ts.Mode, ts.ReviewPRs = orchestrator.RecipeReview, recipe.ModeReview, []int{intentPR}
	case orchestrator.IntentJudge:
		name, ts.Mode, ts.ReviewPRs = orchestrator.RecipeMergeJudge, recipe.ModeEvaluate, []int{intentPR}
	}
	if kind == orchestrator.IntentRebase {
		name = orchestrator.RecipeRebase
	}
	if name != "" {
		ts.Recipe = &task.Recipe{Name: name, Source: string(recipe.SourceCatalog)}
	}
	if kind != orchestrator.IntentRun && kind != "" {
		it.PR = intentPR
	}
	put := func() {
		t.Helper()
		raw, err := json.Marshal(ts)
		if err != nil {
			t.Fatal(err)
		}
		r.putTask(string(raw))
		if it.TaskDigest == "" {
			it.TaskDigest = orchestrator.Digest(task.Digest(raw))
		}
		r.record.state = orchestrator.State{WorkItems: []orchestrator.WorkItem{item}, Intents: []orchestrator.Intent{it}}
	}
	put()
	return ts, &it, put
}

// held posts a launch and checks a refusal by the run's intent: its reason, in
// the answer and on its one audit line.
func (r *launchRig) held(t *testing.T, bearer string, req identitywire.LaunchRequest, code string) {
	t.Helper()
	r.answered(t, bearer, req, StatusRequestRefused, identitywire.LaunchNoScope)
	_, body := r.post(t, bearer, req)
	lines := r.lines(t)
	line, _ := lines[len(lines)-1]["reason"].(string)
	if got := refusal(t, StatusRequestRefused, body).Reason; got != code || !strings.HasPrefix(line, code+": ") {
		t.Errorf("the reason is %q and its audit line %q, want %q", got, line, code)
	}
}

func TestTicketMatchesTheIntentOfEachKind(t *testing.T) {
	other := orchestrator.Digest(task.Digest([]byte("x")))
	for _, kind := range []orchestrator.IntentKind{orchestrator.IntentRun, orchestrator.IntentFollowUp, orchestrator.IntentRebase, orchestrator.IntentReview, orchestrator.IntentJudge} {
		t.Run(string(kind), func(t *testing.T) {
			r := newLaunchRig(t)
			_, _, _ = r.intend(t, kind)
			orch := r.ask()
			orch.Attempt = "wi-1:1"
			r.notServed(t, r.orchestratorToken(), orch)
			r.notServed(t, r.launcherToken(), r.ask())
			r.notServed(t, r.serviceAccountToken(testRosterSA), r.ask())
			for code, change := range map[string]func(*task.Spec, *orchestrator.Intent){
				identitywire.IntentTask:   func(_ *task.Spec, it *orchestrator.Intent) { it.TaskDigest = other },
				identitywire.IntentTitle:  func(ts *task.Spec, _ *orchestrator.Intent) { ts.Title = "" },
				identitywire.IntentKind:   func(_ *task.Spec, it *orchestrator.Intent) { it.PR++ },
				identitywire.IntentEngine: func(_ *task.Spec, it *orchestrator.Intent) { it.Engine = "" },
				identitywire.IntentBase:   func(_ *task.Spec, it *orchestrator.Intent) { it.Base = "release" },
			} {
				ts, it, put := r.intend(t, kind)
				it.TaskDigest = ""
				change(ts, it)
				put()
				r.held(t, r.orchestratorToken(), orch, code)
				r.held(t, r.launcherToken(), r.ask(), code)
			}
		})
	}
}

func TestTicketMatchesTheIntentsRecipe(t *testing.T) {
	r := newLaunchRig(t)
	ts, it, put := r.intend(t, orchestrator.IntentReview)
	// The repository's own copy of a recipe is that recipe.
	it.TaskDigest = ""
	ts.Recipe.Name = recipe.CopyName(orchestrator.RecipeReview, "github", testRepoPath)
	put()
	r.notServed(t, r.launcherToken(), r.ask())
	it.TaskDigest = ""
	ts.Recipe.Name = recipe.CopyName(orchestrator.RecipeReview, "github", "acme/other")
	put()
	r.held(t, r.launcherToken(), r.ask(), identitywire.IntentRecipe)
}

func TestTicketMatchesTheIntentOnTheTicketRoute(t *testing.T) {
	r := newLaunchRig(t)
	_, it, put := r.intend(t, orchestrator.IntentRun)
	post := func(ask identitywire.TicketRequest, code string) {
		t.Helper()
		before := len(r.lines(t))
		resp, body := r.identityE2E.post(t, identitywire.TicketPath, mustBody(t, ask), r.launcherToken())
		if code == "" {
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("answered %d: %s", resp.StatusCode, body)
			}
			return
		}
		line := r.refused(t, before, resp, body, http.StatusBadRequest, identitywire.RefusalIdentityRefused)
		said, _ := line["reason"].(string)
		if got := refusal(t, resp.StatusCode, body).Reason; got != code || !strings.HasPrefix(said, code+": ") {
			t.Errorf("the reason is %q and its audit line %q, want %q", got, said, code)
		}
	}
	post(r.identityE2E.ask(), "")
	for _, change := range []func(*identitywire.TicketRequest){
		func(a *identitywire.TicketRequest) { a.Branch = "" },
		func(a *identitywire.TicketRequest) { a.PullRequests = []int{intentPR} },
		func(a *identitywire.TicketRequest) { a.Workflow = "other" },
	} {
		ask := r.identityE2E.ask()
		change(&ask)
		post(ask, identitywire.IntentAsk)
	}
	it.TaskDigest = orchestrator.Digest(task.Digest([]byte("x")))
	put()
	post(r.identityE2E.ask(), identitywire.IntentTask)
	delete(r.tasks.objs, "runs/"+r.slug+"/"+r.run+"/task.json")
	post(r.identityE2E.ask(), identitywire.IntentTask)
}

// Every word the comparison answers has its text, short enough for one line.
func TestTicketMatchesTheIntentInAClosedSet(t *testing.T) {
	for _, what := range orchestrator.TaskMismatches {
		if r, ok := identitywire.IntentReason("intent-" + string(what)); !ok || len(identitywire.LaunchRefusalMessage(r)) > 140 {
			t.Errorf("%s: %q, %v", what, r, ok)
		}
	}
}

func TestLauncherCannotTakeTheDaemonsRunID(t *testing.T) {
	r := newLaunchRig(t)
	_, it, put := r.intend(t, orchestrator.IntentRun)
	// Another task under the daemon's run ID.
	r.putTask(`{"run_id":"` + r.run + `","repo":"` + testRepoPath + `","title":"Mine"}`)
	for _, tok := range []string{r.launcherToken(), r.serviceAccountToken(testRosterSA)} {
		r.held(t, tok, r.ask(), identitywire.IntentTask)
	}
	// A version 10 intent whose task was never stored is not started yet.
	put()
	it.TaskDigest = ""
	r.record.state.Intents = []orchestrator.Intent{*it}
	r.held(t, r.launcherToken(), r.ask(), identitywire.IntentNoTask)
	orch := r.ask()
	orch.Attempt = "wi-1:1"
	r.held(t, r.orchestratorToken(), orch, identitywire.IntentNoTask)
	put()
	r.record.state.WorkItems[0].Phase = orchestrator.PhaseCancelled
	r.held(t, r.launcherToken(), r.ask(), identitywire.IntentClosed)
	r.held(t, r.orchestratorToken(), orch, identitywire.IntentClosed)
	// A landing starts no run.
	_, it, put = r.intend(t, orchestrator.IntentRun)
	it.Kind, it.PR = orchestrator.IntentLand, intentPR
	put()
	r.held(t, r.launcherToken(), r.ask(), identitywire.IntentClosed)

	_, _, _ = r.intend(t, orchestrator.IntentRun)
	item := orchestratedItemIn("wi-1", "acme/other", orchestrator.PhaseRunning)
	r.record.state.WorkItems[0] = item
	r.record.state.Intents[0].SpecDigest = orchestrator.SpecDigest(item)
	r.held(t, r.launcherToken(), r.ask(), identitywire.IntentRepository)
	r.held(t, r.orchestratorToken(), orch, identitywire.IntentRepository)
}

// An older daemon writes version 9: no kind, no base, no digest. What it commits
// starts as before, its follow-ups too.
func TestTicketMatchesTheIntentOfAnOlderDaemon(t *testing.T) {
	for _, pr := range []int{0, intentPR} {
		r := newLaunchRig(t)
		kind := orchestrator.IntentRun
		if pr != 0 {
			kind = orchestrator.IntentFollowUp
		}
		_, it, _ := r.intend(t, kind)
		it.Kind, it.Engine, it.Base, it.TaskDigest = "", "", "", ""
		r.record.state.Intents = []orchestrator.Intent{*it}
		r.served(t)
		r.launched(t, r.launcherToken(), r.ask())

		r.record.state.WorkItems[0].Repo = "acme/other"
		r.held(t, r.launcherToken(), r.ask(), identitywire.IntentRepository)
	}
	r := newLaunchRig(t)
	orch := r.ask()
	orch.Attempt = identitywire.AttemptID(r.orchestratorAttempt(t))
	r.served(t)
	r.launched(t, r.orchestratorToken(), orch)
}

func TestPersonsOwnReviewNeedsNoIntent(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	review, _, _ := r.intend(t, orchestrator.IntentReview)
	// An intent for another run, and one of this run that already ended.
	r.record.state.Intents[0].RunID = "20260101-000000-aaaa"
	r.launched(t, r.launcherToken(), r.ask())
	if got := r.be.launches(); len(got) != 1 || !slices.Equal(review.ReviewPRs, []int{intentPR}) {
		t.Fatalf("%d launches", len(got))
	}

	r = newLaunchRig(t)
	_, it, put := r.intend(t, orchestrator.IntentReview)
	it.Outcome, it.TaskDigest = orchestrator.OutcomeFailed, orchestrator.Digest(task.Digest([]byte("x")))
	put()
	r.notServed(t, r.launcherToken(), r.ask())
}

// A state nobody could read refuses no person, and is the orchestrator's to ask
// about again.
func TestPersonsOwnReviewNeedsNoIntentWhereTheStateIsUnread(t *testing.T) {
	r := newLaunchRig(t)
	_, _, _ = r.intend(t, orchestrator.IntentReview)
	r.record.err = errors.New("test: unreadable")
	r.notServed(t, r.launcherToken(), r.ask())
	orch := r.ask()
	orch.Attempt = "wi-1:1"
	r.answered(t, r.orchestratorToken(), orch, StatusUnavailable, ErrorStateUnavailable)
}

// A resume's new run ID is in no intent. One that an intent names is held to it,
// so `resumes` is no way round the intent.
func TestTicketMatchesTheIntentOfAResumesRunID(t *testing.T) {
	r := newResumeRig(t)
	_, _, _ = r.intend(t, orchestrator.IntentRun)
	r.putResumeTask(resumedRun)
	ask := r.resumeAsks()["the orchestrator"].req
	r.held(t, r.orchestratorToken(), ask, identitywire.IntentTask)
	ask.Slip = ""
	r.held(t, r.orchestratorToken(), ask, identitywire.IntentTask)
	r.nothingStarted(t)

	before := len(r.lines(t))
	resp, body := r.identityE2E.post(t, identitywire.TicketPath, mustBody(t, r.resumeTicket()), r.orchestratorToken())
	r.refused(t, before, resp, body, http.StatusBadRequest, identitywire.RefusalIdentityRefused)
	if got := refusal(t, resp.StatusCode, body).Reason; got != identitywire.IntentTask {
		t.Errorf("the ticket's reason is %q", got)
	}
}

// One broken node must not hold every paused run.
func TestTicketMatchesTheIntentOfAResumeWhereTheStateIsUnread(t *testing.T) {
	r := newResumeRig(t)
	r.record.err = errors.New("test: unreadable")
	a := r.resumeAsks()["the orchestrator"]
	r.launched(t, a.bearer, a.req)
	if !strings.Contains(r.logs.String(), "a run was not held to an intent") {
		t.Error("the unread state was not logged")
	}
}
