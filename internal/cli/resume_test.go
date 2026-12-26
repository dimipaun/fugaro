package cli

//fugaro:labels resume

// `fugaro resume RUN`'s own half (contract-pause "Resuming", D3186 revisited):
// the launcher of a paused run starts the run that continues it, by hand, when
// the resident orchestrator is not there to do it.
//
// The route half of a resume — who may ask, what the service holds the asker to,
// the once-only mark — is internal/credsvc's (pause_resume_test.go), and the
// orchestrator's tick meeting a hand resume is internal/orchestrator's
// (resume_test.go). What is left to this command is what a person reads: the run
// it starts is derived from the paused run's own stored task (the same chain, the
// same branch, the same pull request), the grant it asks for is the resume's
// (runSlipRoute), the identity ticket it presents is the launcher's own and
// carries no resume reference — that reference the ticket route admits to the
// orchestrator's class alone (D3189) — and an ask whose time has not come is
// refused before anything is stored or started, with the instant to wait for.
//
// Nothing here reaches a service or mints an identity: the grant call is the one
// seam a launch makes that the fixture does not answer (slipGrant), and the
// ticket ask the fixture already stands in for (serveTickets).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// resumeRig is one installation a hand resume is made against, with the grant
// call answered in place: the launch fixture plus what the launch asked the
// service for, which is the one thing about a resume no fixture answers.
type resumeRig struct {
	f *cloudFixture
	// asked is the grant call the resumed run's launch made: where it went, what
	// it asked and how many times.
	url   string
	req   credsvc.SlipGrantRequest
	calls int
	// refuse is the refusal the grant call answers instead of a slip, empty for
	// the rig that grants one: the service's own answers, spelled as its client
	// turns them into errors (run_slip_test.go).
	refuse error
}

// newResumeRig builds the rig: a switched-on installation of a repository whose
// checkout carries the cascade (the document a launch resolves the run's
// credentials from), and a service that grants one slip. The ticket route the
// fixture already stands in for, so a resume needs nothing else.
func newResumeRig(t *testing.T) *resumeRig {
	t.Helper()
	f := newCloudFixture(t)
	f.serveRoute(t)
	projectJobCheckoutYAML(t, cascadeLaunchYAML)
	r := &resumeRig{f: f}
	prev := slipGrant
	slipGrant = func(_ context.Context, url string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		r.url, r.req, r.calls = url, req, r.calls+1
		if r.refuse != nil {
			return credsvc.SlipGrantResponse{}, r.refuse
		}
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	t.Cleanup(func() { slipGrant = prev })
	return r
}

// pauseChainRoot is the run the fixture's chain hangs off: today, at the head of
// the clock, so the resumed run — minted at now (task.NewRunID) — sorts after
// the branch it continues, which is the one thing a follow-up's run id must do
// (`fugaro run`'s stale-run-id guard).
func pauseChainRoot() string { return wallRunIDAt(0, "000000", "aaaa") }

// pausedRunDue seeds a run of acme/app that suspended itself, with the
// credentials service's node beside it: the record says `paused` and carries the
// branch and the pull request the chain is on (R15), and the node says when its
// resume was due and that its launcher is the person running this CLI.
//
// The task it stores is a follow-up's of the chain — branch, pull request and
// previous run together, which is the shape runstore's own reader admits and the
// shape `fugaro resume` reads the chain out of.
func pausedRunDue(t *testing.T, f *cloudFixture, id string, resumeAt time.Time) {
	t.Helper()
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Second)
	root := pauseChainRoot()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	s := runstore.Open(b, appSlug, id)
	spec := followUpSpec(id, root, root, 7)
	spec.Task = "carry the chain on"
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, LaunchedAt: at}); err != nil {
		t.Fatal(err)
	}
	rec := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusPaused, Stage: "implement", Outcome: runstore.OutcomeNone, StartedAt: at,
		Branch: "fugaro/" + root, PR: &runstore.PRRef{Number: 7, URL: "https://github.com/acme/app/pull/7"}}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	pausedNode(t, f, id, root, resumeAt, false)
}

// TestResumeStartsTheRunThatContinuesThePause: the command derives the resumed
// run's task from the paused run's own (the same chain, the same branch, the
// same pull request), asks the service for a resume's grant, presents a
// launcher's identity ticket with no resume reference on it, and reports the new
// run's id.
func TestResumeStartsTheRunThatContinuesThePause(t *testing.T) {
	r := newResumeRig(t)
	const paused = "20261206-000100-abcd"
	pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))

	out, errOut, err := execute(t, "resume", "--json", paused)
	if err != nil {
		t.Fatalf("resume of a due pause: %v\n%s", err, errOut)
	}
	var doc struct {
		Run     string `json:"run"`
		RunID   string `json:"run_id"`
		Resumes string `json:"resumes"`
		Branch  string `json:"branch"`
		PR      int    `json:"pr"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("resume --json is not a resume result: %v\n%s", err, out)
	}
	if doc.Resumes != paused {
		t.Errorf("resumes = %q, want the paused run %q: the run this one continues is what makes it a resume", doc.Resumes, paused)
	}
	if doc.RunID == "" || doc.RunID == paused {
		t.Fatalf("run_id = %q, want the id of the run that was started", doc.RunID)
	}
	// The same chain, the same branch and the same pull request, as the paused
	// run's own record carries them: a person reading --json reads which piece of
	// work came back, not only which run id started.
	if want := "fugaro/" + pauseChainRoot(); doc.Branch != want || doc.PR != 7 {
		t.Errorf("the report names branch %q and PR %d, want %q and 7", doc.Branch, doc.PR, want)
	}
	// The derived task: the paused run's own, continued. A resume that
	// re-derived a task from the launch's arguments would be a second run of the
	// branch and not the same piece of work.
	next := readSpec(t, r.f, doc.RunID)
	if next.Resumes != paused || next.PreviousRun != paused {
		t.Errorf("the resumed run's task names resumes %q and previous_run %q, want %q twice: it continues the pause and the chain's own run",
			next.Resumes, next.PreviousRun, paused)
	}
	if want := "fugaro/" + pauseChainRoot(); next.Branch != want || next.PR != 7 {
		t.Errorf("the resumed run's task carries branch %q and PR %d, want %q and 7: a resume continues the branch and the pull request the pause left",
			next.Branch, next.PR, want)
	}
	if next.Task != "carry the chain on" {
		t.Errorf("the resumed run's task is %q, want the paused run's own words (%q)", next.Task, "carry the chain on")
	}
	// The grant the resumed run is served under: asked once, for THIS run, naming
	// the pause it continues — which is what sends the ask to the manual resume
	// route (runSlipRoute) rather than the grant route.
	if r.calls != 1 {
		t.Fatalf("the launch made %d grant calls, want one: a run has one slip", r.calls)
	}
	if r.req.Run != doc.RunID || r.req.Slug != appSlug {
		t.Errorf("the grant call named %s/%s, want the run this launch is starting (%s/%s)", r.req.Slug, r.req.Run, appSlug, doc.RunID)
	}
	if r.req.Resumes != paused {
		t.Errorf("the grant call named resumes %q, want %q: the reference is what makes the slip a resume's, and the route it is asked on", r.req.Resumes, paused)
	}
	// The launch request to the service: this run's own, carrying no resume
	// reference, which the launch route admits to the orchestrator's class alone.
	if ask := r.f.route.oneLaunch(t); ask.Run != doc.RunID || ask.Resumes != "" {
		t.Errorf("the launch request names run %q and resumes %q, want the new run and no resume reference: the pause is the slip route's to check against its own record",
			ask.Run, ask.Resumes)
	}
	if n := len(r.f.run.Executions()); n != 1 {
		t.Errorf("%d executions, want one: the resumed run is started, and only it", n)
	}
}

// TestResumeRefusesBeforeItsTime: an ask before the instant the service computed
// is refused before anything is stored or started, and the refusal names the
// instant — the one fact a person needs to know when to ask again. It is a
// refusal of the command and not of the route: nothing reaches the service here.
func TestResumeRefusesBeforeItsTime(t *testing.T) {
	r := newResumeRig(t)
	const paused = "20261206-000100-abce"
	at := time.Now().UTC().Truncate(time.Second).Add(90 * time.Minute)
	pausedRunDue(t, r.f, paused, at)

	_, _, err := execute(t, "resume", paused)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("resume before the pause is due: err = %v, want a refusal", err)
	}
	if !strings.Contains(err.Error(), at.Format(time.RFC3339)) {
		t.Errorf("the refusal does not name the instant the pause is due at (%s): %v", at.Format(time.RFC3339), err)
	}
	if r.calls != 0 {
		t.Errorf("an early resume made %d grant calls, want none: nothing of the service is asked before the instant it computed", r.calls)
	}
	if n := len(r.f.run.Executions()); n != 0 {
		t.Errorf("%d executions, want none: a pause whose time has not come is not resumed", n)
	}
	// And the refusal is before the resumed run's task is written: a person who
	// asks early leaves no run of the chain behind that never started. The only
	// task under runs/ is the paused run's own.
	if ids := runIDsInBucket(t, r.f); !slices.Equal(ids, []string{paused}) {
		t.Errorf("the bucket holds runs %v, want the paused run alone (%s)", ids, paused)
	}
}

// TestResumeRefusesARunThatIsNotPaused: the word the run's own record carries is
// the whole of what this command reads a pause out of (R15), so a run that is
// going, ended or was cancelled is refused in its own words.
func TestResumeRefusesARunThatIsNotPaused(t *testing.T) {
	r := newResumeRig(t)
	const id = "20261206-000100-abcf"
	seedRun(t, r.f, id, "", "someone@example.com", false)
	writeRecord(t, r.f, id, &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusFailed, Outcome: runstore.OutcomeDraft})

	_, _, err := execute(t, "resume", id)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("resume of a run that is not paused: err = %v, want a refusal", err)
	}
	if !strings.Contains(err.Error(), "not paused") {
		t.Errorf("the refusal does not say the run is not paused: %v", err)
	}
	if r.calls != 0 || len(r.f.run.Executions()) != 0 {
		t.Errorf("a run that is not paused was launched: %d grant calls, %d executions", r.calls, len(r.f.run.Executions()))
	}
}

// TestARefusedResumeLeavesThePauseResumable: the task of a resume that was
// refused stays for the next attempt and its claim goes, so nothing holds that
// attempt back and the pause still reads as one nothing resumed. A pause another
// run holds is the refusal no attempt gets past, so it names the way out.
func TestARefusedResumeLeavesThePauseResumable(t *testing.T) {
	r := newResumeRig(t)
	r.refuse = fmt.Errorf("%w: the installation's credentials service answered %d", orchestrator.ErrPauseAlreadyResumed, credsvc.StatusPauseAlreadyResumed)
	const paused = "20261206-000100-abd0"
	pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))

	_, _, err := execute(t, "resume", paused)
	if err == nil || !strings.Contains(err.Error(), "fugaro cancel "+paused) {
		t.Fatalf("a resume of a pause another run holds answered %v, want fugaro cancel named", err)
	}
	wantShortLine(t, err)
	if r.calls != 1 {
		t.Errorf("the launch made %d grant calls, want the one the refused resume asks", r.calls)
	}
	if n := len(r.f.run.Executions()); n != 0 {
		t.Errorf("%d executions, want none: a resume whose mark was taken is not started", n)
	}
	wantResumeKept(t, r.f, paused, r.req.Run)
}

// wantResumeKept holds a resume that started nothing to what it leaves: its task
// and no claim, which every reader takes for a pause nothing resumed.
func wantResumeKept(t *testing.T, f *cloudFixture, paused, resumer string) {
	t.Helper()
	ctx := context.Background()
	if ids := runIDsInBucket(t, f); !slices.Equal(ids, []string{paused, resumer}) {
		t.Fatalf("the bucket holds runs %v, want %s and its resume %s", ids, paused, resumer)
	}
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	s := runstore.Open(b, appSlug, resumer)
	if spec, err := s.ReadTask(ctx); err != nil || spec.Resumes != paused {
		t.Errorf("the task of the refused resume is %+v, %v, want it kept", spec, err)
	}
	if c, err := s.ReadClaim(ctx); !errors.Is(err, runstore.ErrNotFound) {
		t.Errorf("the claim is %+v, %v, want it released", c, err)
	}
	if started, err := readResumerStarted(ctx, s); err != nil || started {
		t.Errorf("the pause reads as resumed: %v, %v", started, err)
	}
}

// runIDsInBucket is every run of the fixture's repository that holds anything at
// all in the runs bucket, oldest first: what a test asserting that a refusal
// wrote NOTHING reads, where a listing's own window and filters would answer a
// different question.
func runIDsInBucket(t *testing.T, f *cloudFixture) []string {
	t.Helper()
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ids, err := runstore.ListRunIDs(context.Background(), b, appSlug, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	return ids
}
