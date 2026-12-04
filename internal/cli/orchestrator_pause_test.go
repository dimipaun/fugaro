package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// The daemon's pause seams (PR4 of docs/model-credentials-routing): the tick
// carries a reader of the pauses the credentials service recorded and the
// launcher that starts the run continuing one, and what the pass does with them
// is the acceptance the plan names — a pause past its time is resumed once, one
// on a pull request that has already landed is closed instead, and one whose
// time has not come is left alone.
//
// The pull request's state is a stand-in here and nothing else: the daemon reads
// a forge through the installation's credentials service
// (orchestratorMergeSeams), which a test may not reach, so the reader under test
// is handed the answer a service would give.

// pauseMergeReader stands where the merge wait's reader stands: one pull request
// state per number, open for one this test did not name.
type pauseMergeReader struct {
	states map[int]orchestrator.MergeState
}

var _ orchestrator.MergeWaitReader = pauseMergeReader{}

func (r pauseMergeReader) ListOpen(context.Context, string) (map[int]bool, bool, error) {
	return nil, false, nil
}

func (r pauseMergeReader) State(_ context.Context, repo string, number int) (orchestrator.MergeState, error) {
	if state, ok := r.states[number]; ok {
		return state, nil
	}
	return orchestrator.MergeOpen, nil
}

// pauseRun is one run of the fixture that suspended itself: the task of a run
// the launcher really started, its record rewritten to the status a suspended
// run ends with, and the node the credentials service would have written for it.
type pauseRun struct {
	run    string
	branch string
	pr     int
	resume time.Time
}

// seedPausedRun launches one run through the fixture's own launcher and leaves
// it suspended: the task is the launcher's, so the resume under test reads back
// exactly what a first launch wrote.
func (f *daemonFixture) seedPausedRun(t *testing.T, runID string, number int, resume time.Time) pauseRun {
	t.Helper()
	ctx := context.Background()
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "land the daemon", Repo: "acme/app", Recipe: "standard", Brief: "Start the run this attempt recorded."}
	if _, err := f.launcher(t).Launch(ctx, spec, runID); err != nil {
		t.Fatalf("launching the run that suspends itself: %v", err)
	}
	branch := "fugaro/" + runID
	s := f.runStore(t, runID)
	if err := s.WriteRecord(ctx, &runstore.Record{
		Version:    1,
		RunID:      runID,
		Repo:       "acme/app",
		Status:     runstore.StatusPaused,
		Stage:      "implement",
		Branch:     branch,
		BaseBranch: "main",
		PR:         &runstore.PRRef{Number: number, URL: "https://example.invalid/pr/" + runID},
	}); err != nil {
		t.Fatalf("writing the record of the suspended run: %v", err)
	}
	node := runstore.PauseNode{Launcher: "owner@example.com", ResumeAt: resume.UnixMilli(), Chain: runID}
	raw, err := node.Bytes()
	if err != nil {
		t.Fatalf("rendering the pause the service would have written: %v", err)
	}
	f.db.Set(runstore.PauseNodePath(appSlug, runID), json.RawMessage(raw))
	return pauseRun{run: runID, branch: branch, pr: number, resume: resume}
}

// tickFor is the daemon's own tick, built the way its loop builds one: the
// lease taken first, as `fugaro orchestrator run` takes it before its first
// cycle. What a cycle resumes or closes is this tick's seams and no others.
func (f *daemonFixture) tickFor(t *testing.T, d *orchestratorDaemon) *orchestrator.Tick {
	t.Helper()
	ctx := context.Background()
	if state, err := d.lease.Acquire(ctx); err != nil || !state.Held {
		t.Fatalf("taking the lease: %+v, %v", state, err)
	}
	tick, err := d.newTick(ctx)
	if err != nil {
		t.Fatalf("building the daemon's tick: %v", err)
	}
	return tick
}

// pauses is the reader under test, over the daemon's own database and bucket
// and the merge answer a service would have given.
func (f *daemonFixture) pauses(t *testing.T, d *orchestratorDaemon, states map[int]orchestrator.MergeState) orchestrator.PauseReader {
	t.Helper()
	return &orchestratorPauseReader{
		db: d.db, b: &orchestratorRunBucket{env: d.env},
		merge: pauseMergeReader{states: states}, warn: pauseWarn(d.warn),
	}
}

// record is the suspended run's record as the bucket holds it now.
func (f *daemonFixture) record(t *testing.T, runID string) *runstore.Record {
	t.Helper()
	rec, err := f.runStore(t, runID).ReadRecord(context.Background())
	if err != nil {
		t.Fatalf("reading the record of run %s: %v", runID, err)
	}
	return rec
}

// resumedRun is the run of the fixture whose own task names the paused run under
// `resumes`, empty while nothing has resumed it (runstore.PauseMemberResumes).
func (f *daemonFixture) resumedRun(t *testing.T, paused string) string {
	t.Helper()
	ctx := context.Background()
	ids, err := runstore.ListRunIDs(ctx, f.pausesBucket(t), appSlug, time.Time{})
	if err != nil {
		t.Fatalf("listing the fixture's runs: %v", err)
	}
	for _, id := range ids {
		if id == paused {
			continue
		}
		spec, err := f.runStore(t, id).ReadTask(ctx)
		if err != nil || spec == nil {
			continue
		}
		if spec.Resumes == paused {
			return id
		}
	}
	return ""
}

// TestDaemonTickCarriesThePauseSeams: the tick a daemon runs is built with both
// of them, so a resume or a close is reachable from a real cycle and not only
// from a test's own seam. A tick with neither resumes nothing at all (resume.go),
// which is the hole this task closes.
func TestDaemonTickCarriesThePauseSeams(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	tick := f.tickFor(t, d)
	if tick.Pauses == nil {
		t.Fatal("the tick reads no pauses, so a suspended chain is never resumed")
	}
	if tick.Resume == nil {
		t.Fatal("the tick resumes nothing, so a suspended chain is never continued")
	}
}

// TestAPausePastItsTimeOnAMergedPullRequestIsClosed: the paused run's work has
// landed, so the pause is over rather than resumed — resuming one would spend a
// second time on a pull request that has merged — and the chain carries a reason
// naming the merge.
func TestAPausePastItsTimeOnAMergedPullRequestIsClosed(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 7, time.Now().Add(-time.Hour))
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{7: orchestrator.MergeMerged})

	out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the pass over the project's pauses failed: %v", err)
	}
	if out.Closed != 1 || out.Resumed != 0 {
		t.Fatalf("the pass closed %d and resumed %d of the pauses, want the one merged pull request's pause closed and nothing resumed (refusals: %v)", out.Closed, out.Resumed, out.Refused)
	}
	rec := f.record(t, p.run)
	if rec.Status != runstore.StatusCancelled {
		t.Fatalf("the paused run's record reads %q, want the chain ended (%q)", rec.Status, runstore.StatusCancelled)
	}
	if !strings.Contains(rec.Reason, "#7") || !strings.Contains(rec.Reason, "merged") {
		t.Fatalf("the ended chain's reason is %q, and it does not name the merge that ended it", rec.Reason)
	}
	if by := f.resumedRun(t, p.run); by != "" {
		t.Fatalf("run %s was launched to resume a pause whose work had landed", by)
	}
	if execs := f.run.Executions(); len(execs) != 1 {
		t.Fatalf("the fixture started %d execution(s), want only the suspended run's own: %v", len(execs), execs)
	}
}

// TestAPausePastItsTimeOnAnOpenPullRequestIsResumed: the chain is live and its
// time has come, so the pass starts the run that continues it — a new run whose
// task names `resumes` — and a second pass resumes nothing, because the chain
// now holds the run that resumed it.
func TestAPausePastItsTimeOnAnOpenPullRequestIsResumed(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen})

	out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the pass over the project's pauses failed: %v", err)
	}
	if out.Resumed != 1 || out.Closed != 0 {
		t.Fatalf("the pass resumed %d and closed %d of the pauses, want the one due pause resumed and nothing closed (refusals: %v)", out.Resumed, out.Closed, out.Refused)
	}
	by := f.resumedRun(t, p.run)
	if by == "" {
		t.Fatal("no run of the fixture names the paused run under `resumes`, so the pause was not continued")
	}
	spec, err := f.runStore(t, by).ReadTask(ctx)
	if err != nil {
		t.Fatalf("reading the task of the run that resumed the pause: %v", err)
	}
	if spec.PreviousRun != p.run {
		t.Fatalf("the resumed run's previous_run is %q, want the paused run it continues (%q)", spec.PreviousRun, p.run)
	}
	if spec.PR != p.pr {
		t.Fatalf("the resumed run works pull request %d, want the paused run's own (%d)", spec.PR, p.pr)
	}
	if spec.Branch != p.branch {
		t.Fatalf("the resumed run works branch %q, want the paused run's own (%q)", spec.Branch, p.branch)
	}
	if asks := askedTickets(t, f.service); len(asks) != 2 {
		t.Fatalf("the fixture's launches asked the credentials service %d time(s), want the suspended run's ask and the resume's", len(asks))
	} else if asks[1].Resumes != p.run {
		t.Fatalf("the resume's ask names the resume %q, want the pause it continues (%q): the service grants a slip that names one only to the orchestrator's class and only for a node it wrote (D3189)", asks[1].Resumes, p.run)
	}

	again, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the second pass over the project's pauses failed: %v", err)
	}
	if again.Resumed != 0 || again.Closed != 0 {
		t.Fatalf("the second pass resumed %d and closed %d of the pauses, want the pause the chain already holds a resumer for left alone", again.Resumed, again.Closed)
	}
	if execs := f.run.Executions(); len(execs) != 2 {
		t.Fatalf("the fixture started %d execution(s), want the suspended run's and its one resume: %v", len(execs), execs)
	}
}

// TestAPauseBeforeItsTimeIsLeftAlone: the service computed an instant that has
// not come, so the pass starts nothing and closes nothing whatever the pull
// request says — the work is not due yet, and a resumed chain before its time is
// what the pause exists to prevent.
func TestAPauseBeforeItsTimeIsLeftAlone(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 4, time.Now().Add(time.Hour))
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{4: orchestrator.MergeMerged})

	out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the pass over the project's pauses failed: %v", err)
	}
	if out.Due != 0 || out.Resumed != 0 || out.Closed != 0 {
		t.Fatalf("the pass found %d due, resumed %d and closed %d, want a pause whose time has not come left alone (refusals: %v)", out.Due, out.Resumed, out.Closed, out.Refused)
	}
	if rec := f.record(t, p.run); rec.Status != runstore.StatusPaused {
		t.Fatalf("the paused run's record reads %q, want the pause left standing", rec.Status)
	}
	if execs := f.run.Executions(); len(execs) != 1 {
		t.Fatalf("the fixture started %d execution(s), want only the suspended run's own: %v", len(execs), execs)
	}
}

// TestAPauseOfAnUnknownShapeIsRefused: a node this release cannot read is
// reported rather than acted on — the pause spans a fugaro update, so a member a
// newer release wrote must not be guessed at (resume.go, contract-pause).
func TestAPauseOfAnUnknownShapeIsRefused(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 7, time.Now().Add(-time.Hour))
	f.db.Set(runstore.PauseNodePath(appSlug, p.run), map[string]any{
		"launcher": "owner@example.com", "resume_at": time.Now().Add(-time.Hour).UnixMilli(),
		"chain": p.run, "a_member_this_release_does_not_know": true,
	})
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{7: orchestrator.MergeMerged})

	out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the pass over the project's pauses failed: %v", err)
	}
	if len(out.Refused) == 0 {
		t.Fatal("a pause this release cannot read was acted on, and a member it cannot place is a pause it must not guess at")
	}
	if out.Resumed != 0 || out.Closed != 0 {
		t.Fatalf("the pass resumed %d and closed %d of the pauses, want the unreadable node neither", out.Resumed, out.Closed)
	}
	if rec := f.record(t, p.run); rec.Status != runstore.StatusPaused {
		t.Fatalf("the paused run's record reads %q, want the pause left standing", rec.Status)
	}
}

// TestAPauseTheChainAlreadyResumedIsNotResumed: the run that resumed a pause is
// the run of the chain whose task names `resumes` with the paused run's id, and
// nothing else marks it (contract-pause, "Resuming": once). A pass that read the
// node alone would resume the same chain on every tick.
func TestAPauseTheChainAlreadyResumedIsNotResumed(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	// The run of the chain an earlier tick started, minted just after the pause's
	// own instant: resumersOf scans from an hour under that instant, so a run
	// minted there and nowhere else is the one this pass must find.
	resumer, err := task.NewRunID(p.resume.Add(time.Minute), rand.Reader)
	if err != nil {
		t.Fatalf("minting the id of the run that resumed the pause: %v", err)
	}
	spec, err := f.runStore(t, p.run).ReadTask(ctx)
	if err != nil {
		t.Fatalf("reading the suspended run's task: %v", err)
	}
	next := *spec
	next.RunID = resumer
	next.Branch = p.branch
	next.PR = p.pr
	next.PreviousRun = p.run
	next.Resumes = p.run
	if err := f.runStore(t, resumer).WriteTask(ctx, &next); err != nil {
		t.Fatalf("writing the task of the run that resumed the pause: %v", err)
	}
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen})

	out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the pass over the project's pauses failed: %v", err)
	}
	if out.Resumed != 0 || out.Closed != 0 {
		t.Fatalf("the pass resumed %d and closed %d, want a pause its chain already holds a resumer for left alone", out.Resumed, out.Closed)
	}
}

// TestAPauseOfARunThatDidNotEndPausedIsNotResumed: the node is the service's
// word about the pause and the run's own record is the run's, and a resume is
// granted only where the two agree — a `/pause` posted by an agent whose runner
// went on working resumes nothing (resume.go, contract-pause).
func TestAPauseOfARunThatDidNotEndPausedIsNotResumed(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	rec := f.record(t, p.run)
	rec.Status = runstore.StatusRunning
	if err := f.runStore(t, p.run).WriteRecord(ctx, rec); err != nil {
		t.Fatalf("rewriting the run's record as one still going: %v", err)
	}
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen})

	out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the pass over the project's pauses failed: %v", err)
	}
	if out.Resumed != 0 || out.Closed != 0 {
		t.Fatalf("the pass resumed %d and closed %d, want a run that did not end paused resumed nowhere", out.Resumed, out.Closed)
	}
}

// TestACancelledPauseIsNotResumed: the service's own cancellation mark is what
// takes a pause out of flight (D3197), and the orchestrator resumes no node
// carrying it.
func TestACancelledPauseIsNotResumed(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	node := runstore.PauseNode{Launcher: "owner@example.com", ResumeAt: time.Now().Add(-time.Hour).UnixMilli(), Chain: p.run, Cancelled: true}
	raw, err := node.Bytes()
	if err != nil {
		t.Fatalf("rendering the cancelled node: %v", err)
	}
	f.db.Set(runstore.PauseNodePath(appSlug, p.run), json.RawMessage(raw))
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen})

	out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the pass over the project's pauses failed: %v", err)
	}
	if out.Resumed != 0 || out.Closed != 0 {
		t.Fatalf("the pass resumed %d and closed %d, want a cancelled pause resumed and closed nowhere", out.Resumed, out.Closed)
	}
}

// pausesBucket is the fixture's record bucket, opened the way a listing of the
// project's runs opens one.
func (f *daemonFixture) pausesBucket(t *testing.T) *blob.Bucket {
	t.Helper()
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatalf("opening the fixture's bucket: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}
