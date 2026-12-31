package cli

//fugaro:labels orchestrator

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/credsvc"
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
	s := f.runStore(t, runID)
	ts, err := s.ReadTask(ctx)
	if err != nil {
		t.Fatalf("reading the launched task: %v", err)
	}
	branch := cmp.Or(ts.Branch, ts.RunBranch, "fugaro/"+runID)
	// The run ended paused, so its execution has ended too: a fixture of dozens
	// of suspended runs is dozens of runs the launch cap would count as active,
	// and a launch that stopped there would be a fixture that could hold two of
	// them.
	if launched, err := s.ReadLaunch(ctx); err == nil && launched != nil && launched.Execution != "" {
		f.run.SetState(launched.Execution, backend.StateSucceeded)
	}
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

// pauseReader is the reader under test, over the daemon's own database and
// bucket, with the merge answer the test hands it.
func (f *daemonFixture) pauseReader(d *orchestratorDaemon, merge orchestrator.MergeWaitReader) *orchestratorPauseReader {
	return &orchestratorPauseReader{
		db: d.db, b: &orchestratorRunBucket{env: d.env},
		merge: merge, warn: pauseWarn(d.warn),
	}
}

// pauses is that reader with the merge answer a service would have given.
func (f *daemonFixture) pauses(t *testing.T, d *orchestratorDaemon, states map[int]orchestrator.MergeState) orchestrator.PauseReader {
	t.Helper()
	return f.pauseReader(d, pauseMergeReader{states: states})
}

// countingMergeReader is pauseMergeReader with its calls kept: one pull
// request's state is one forge call (orchestrator.MergeWaitReader), and how
// many a read of the pauses makes is what the forge-state half of the read is
// measured by. fail is a pull request the forge does not answer for.
type countingMergeReader struct {
	mu     sync.Mutex
	calls  []string
	states map[int]orchestrator.MergeState
	fail   map[int]bool
}

var _ orchestrator.MergeWaitReader = (*countingMergeReader)(nil)

func (r *countingMergeReader) ListOpen(context.Context, string) (map[int]bool, bool, error) {
	return nil, false, nil
}

func (r *countingMergeReader) State(_ context.Context, repo string, number int) (orchestrator.MergeState, error) {
	r.mu.Lock()
	r.calls = append(r.calls, fmt.Sprintf("%s#%d", repo, number))
	r.mu.Unlock()
	if r.fail[number] {
		return "", errors.New("the forge did not answer")
	}
	if state, ok := r.states[number]; ok {
		return state, nil
	}
	return orchestrator.MergeOpen, nil
}

// asked is every pull request the reader was asked about, in the order it was
// asked, one entry per call.
func (r *countingMergeReader) asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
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
	// The launch leaves the pause's index entry behind (runstore.ResumeIndexEntry),
	// which is what the next tick answers "who resumed this" from without listing
	// the repository.
	entry, err := runstore.ReadResumeIndex(ctx, f.pausesBucket(t), appSlug, p.run)
	if err != nil {
		t.Fatalf("reading the pause's index entry after the resume: %v", err)
	}
	if entry == nil || entry.Resumer != by {
		t.Fatalf("the pause's index entry is %+v, want it naming the run that resumed it (%s)", entry, by)
	}
	if sent := f.route.launches(); len(sent) != 2 {
		t.Fatalf("the fixture's launches sent the credentials service %d request(s), want the suspended run's and the resume's", len(sent))
	} else if sent[1].Resumes != p.run || sent[0].Resumes != "" {
		t.Fatalf("the resume's request names the resume %q (the suspended run's names %q), want the pause it continues (%q) and none on the first: the service grants a slip that names one only to the orchestrator's class and only for a node it wrote (D3189)", sent[1].Resumes, sent[0].Resumes, p.run)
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

// TestADuePauseANewerServiceWroteIsResumed: a member this release does not know
// does not leave the chain suspended (#7627).
func TestADuePauseANewerServiceWroteIsResumed(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	f.db.Set(runstore.PauseNodePath(appSlug, p.run), json.RawMessage(fmt.Sprintf(
		`{"launcher":"owner@example.com","resume_at":%d,"chain":%q,"later":{"a":1}}`, p.resume.UnixMilli(), p.run)))
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen})

	out, err := orchestrator.ResumePauses(context.Background(), pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil || out.Resumed != 1 {
		t.Fatalf("the pass resumed %d pauses (%v, refusals: %v), want the due one", out.Resumed, err, out.Refused)
	}
	if f.resumedRun(t, p.run) == "" {
		t.Fatal("no run names the paused run under `resumes`")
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
	resumer := f.seedResumer(t, p)
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen})

	out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
	if err != nil {
		t.Fatalf("the pass over the project's pauses failed: %v", err)
	}
	if out.Resumed != 0 || out.Closed != 0 {
		t.Fatalf("the pass resumed %d and closed %d, want a pause its chain already holds a resumer for left alone", out.Resumed, out.Closed)
	}
	if read, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now()); err != nil {
		t.Fatalf("the second pass over the project's pauses failed: %v", err)
	} else if read.Resumed != 0 {
		t.Fatalf("a second pass resumed %d of the pauses, want the run %s that resumed the chain named as its resumer", read.Resumed, resumer)
	}
}

// TestASlowPauseReadSaysSo: a read of the project's pauses that took longer
// than a cycle can afford says so in one line, naming the two figures that say
// where the time went — how many pauses it read and how many of the bucket's
// objects it asked for. The line stays short enough for a terminal (CLAUDE.md).
func TestASlowPauseReadSaysSo(t *testing.T) {
	f := newDaemonFixture(t)
	ctx := context.Background()
	f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	d, out := f.daemon(t, "")
	// The line is what this test is about, not twenty seconds of waiting for it:
	// the threshold is the daemon's own and this pins it for the one read.
	was := pauseReadSlow
	pauseReadSlow = 0
	t.Cleanup(func() { pauseReadSlow = was })

	if _, err := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen}).Pauses(ctx); err != nil {
		t.Fatalf("reading the project's pauses: %v", err)
	}
	var line string
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.Contains(l, "took") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("the daemon said nothing about a pause read that took longer than its cycle:\n%s", out.String())
	}
	if !strings.Contains(line, "1 pause") || !strings.Contains(line, "2 objects") {
		t.Errorf("the line is %q, want it naming the one pause read and the two objects it asked the bucket for", line)
	}
	if len(line) >= 140 {
		t.Errorf("the line is %d characters, and one a person reads stays under 140: %q", len(line), line)
	}
}

// TestAPauseResumedBeforeTheIndexExistedIsReadAsUnresumed: an installation
// updated from the release before the index holds pauses whose chain a resume
// continued and no entry for any of them. The read hands such a pause on as one
// nothing has resumed — an absent entry is the answer, and the entry is the whole
// of what this read trusts — so the layout needs no backfill step and `fugaro
// update` converges nothing here. What stops the pause being resumed a second
// time is the credentials service's once-only grant: the ask is refused
// (orchestrator.ErrPauseAlreadyResumed) and the pass counts it as the resume it
// is, not as a refusal (TestAPauseAnotherResumeTookFirstIsNotRefused).
func TestAPauseResumedBeforeTheIndexExistedIsReadAsUnresumed(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	resumer := f.seedResumerTask(t, p)
	entry, err := runstore.ReadResumeIndex(ctx, f.pausesBucket(t), appSlug, p.run)
	if err != nil {
		t.Fatalf("reading a pause's index entry: %v", err)
	}
	if entry != nil {
		t.Fatalf("the fixture's pause has an index entry (%+v), and this test is about a pause resumed before the index existed", entry)
	}

	out, err := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen}).Pauses(ctx)
	if err != nil {
		t.Fatalf("reading the project's pauses: %v", err)
	}
	if len(out) != 1 || out[0].ResumedBy != "" {
		t.Fatalf("the pause reads as %+v, want it handed on as one nothing has resumed: the ask is what settles it, and the service's once-only grant refuses the second resume", out)
	}
	if resumer == "" {
		t.Fatal("the fixture wrote no resumer's task")
	}
}

// seedResumer writes the three records a resume leaves behind — the run's own
// task, naming the pause under `resumes`, its launch record, and the pause's
// index entry naming that run — and answers the run's id. A test that reads the
// resumer needs the records, not the execution.
func (f *daemonFixture) seedResumer(t *testing.T, p pauseRun) string {
	t.Helper()
	resumer := f.seedResumerTask(t, p)
	if err := f.runStore(t, resumer).WriteLaunch(context.Background(), &runstore.Launch{Version: 1, RunID: resumer, LaunchedAt: p.resume}); err != nil {
		t.Fatalf("writing the launch record of the run that resumed the pause: %v", err)
	}
	if err := runstore.PutResumeIndex(context.Background(), f.pausesBucket(t), runstore.ResumeIndexEntry{
		Slug: appSlug, PausedRun: p.run, Resumer: resumer, At: p.resume,
	}); err != nil {
		t.Fatalf("writing the pause's index entry: %v", err)
	}
	return resumer
}

// seedResumerTask writes only the resumer's task, which is what a release before
// the index left behind: the run names the pause and nothing indexes it.
func (f *daemonFixture) seedResumerTask(t *testing.T, p pauseRun) string {
	t.Helper()
	ctx := context.Background()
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
	next.RunBranch = "" // only a first coding run carries one
	next.PR = p.pr
	next.PreviousRun = p.run
	next.Resumes = p.run
	if err := f.runStore(t, resumer).WriteTask(ctx, &next); err != nil {
		t.Fatalf("writing the task of the run that resumed the pause: %v", err)
	}
	return resumer
}

// TestThePauseReadIsOnePassAndNotOneWindowScanPerPause is the incident of
// 2026-12-07 as a measurement. The daemon on one installation took about six
// minutes to read 45 pauses (19 of them due) before it resumed anything: a due
// pause was answered "who resumed this" by listing the repository's runs since
// that pause's own resume instant and reading the task of each candidate
// (resumersOf, bounded at pauseResumerScan=32), once per pause, one after
// another. The cost was the window's, not the pause's, so a repository holding
// thousands of runs paid it on every due pause.
//
// The read now answers it from the pause's own index entry — one read of one
// object name — and the pull request from one call per distinct pull request.
// So over 2000 runs of history, 40 paused nodes, 20 of them due and 5 of those
// already resumed, the read asks the bucket for a small, bounded number of
// objects and never lists at all. The counts are printed, because the figure is
// the point of the task: they are what the pull request reports beside the ones
// the window scan cost.
func TestThePauseReadIsOnePassAndNotOneWindowScanPerPause(t *testing.T) {
	f := newDaemonFixture(t)
	ctx := context.Background()
	now := time.Now()
	due := now.Add(-2 * time.Hour)

	// History: the runs of a repository that has been busy. They are minted
	// inside the window a resumer of a due pause could be in
	// (resumersOf's own bound, an hour under the pause's instant), so every one
	// of them is a candidate a scan per pause would have read.
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatalf("opening the fixture's runs bucket: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	for i := range pauseReadHistory {
		at := due.Add(-time.Hour + time.Duration(i)*5*time.Second).UTC()
		id := at.Format("20060102-150405") + "-" + fmt.Sprintf("%04x", i)
		s := runstore.Open(b, appSlug, id)
		if err := s.CreateTask(ctx, firstRunSpec(id)); err != nil {
			t.Fatalf("seeding run %s of history: %v", id, err)
		}
		if err := s.WriteRecord(ctx, &runstore.Record{
			Version: 1, RunID: id, Repo: "acme/app", Workflow: "web", Status: runstore.StatusSucceeded,
		}); err != nil {
			t.Fatalf("seeding the record of run %s of history: %v", id, err)
		}
	}

	// The pauses: twenty whose time has come and twenty whose time has not, each
	// on its own pull request so the forge calls below count distinct pull
	// requests and nothing else.
	var paused []pauseRun
	for i := range pauseReadPaused {
		resume := due
		if i >= pauseReadPaused/2 {
			resume = now.Add(2 * time.Hour)
		}
		paused = append(paused, f.seedPausedRun(t, fmt.Sprintf("20261109-%06d-%04x", 101500+i, 0xa000+i), 100+i, resume))
	}
	// Five of the due ones already hold a resumer: the run an earlier tick
	// started, whose task names the pause and whose index entry names it too.
	resumed := map[string]string{}
	for _, p := range paused[:5] {
		resumed[p.run] = f.seedResumer(t, p)
	}

	gen := genObjectsOf(t, f.cloudFixture)
	installGenBucket(t, f.cloudFixture, gen)
	d, _ := f.daemon(t, "")
	merge := &countingMergeReader{states: map[int]orchestrator.MergeState{}}
	read := f.pauseReader(d, merge)

	// Only the read's own cost counts: everything the fixture wrote and opened
	// before this line is setup, and the daemon's start-up is not the pause read.
	gen.forget()
	listings := gen.listingsServed()
	out, err := read.Pauses(ctx)
	if err != nil {
		t.Fatalf("reading the project's pauses: %v", err)
	}
	reads, listed := gen.keysRead(), gen.listingsServed()-listings
	forge := merge.asked()
	t.Logf("pause read: %d objects read, %d listings, %d forge calls, over %d paused nodes (%d of them due, %d already resumed) and %d runs of history",
		len(reads), listed, len(forge), len(out), len(paused)/2, len(resumed), pauseReadHistory)

	if len(out) != pauseReadPaused {
		t.Fatalf("the read answered %d pauses, want the %d the service recorded", len(out), pauseReadPaused)
	}
	// The answer itself, before the cost of it: the five pauses the chain holds
	// a resumer for name it, and the thirty-five others name nothing.
	for _, p := range out {
		want, ok := resumed[p.Run]
		if !ok {
			want = ""
		}
		if p.ResumedBy != want {
			t.Fatalf("pause %s reads as resumed by %q, want %q", p.Run, p.ResumedBy, want)
		}
	}
	// The cost: every pause costs its own record and, when due, its index entry,
	// and every resumed one costs the resumer's task and its launch record, and no
	// result, beside them. Nothing here is
	// per-window, so the runs of history cost nothing at all — which is the whole
	// point, and why the bound does not mention them.
	bound := pauseReadPaused + pauseReadPaused/2 + 2*len(resumed)
	if len(reads) > bound {
		t.Errorf("the read asked the bucket for %d objects, want at most %d (%d pauses, %d resumed); a read that grows with the repository's runs is the window scan this task removes:\n%v",
			len(reads), bound, pauseReadPaused, len(resumed), reads)
	}
	if listed != 0 {
		t.Errorf("the read made %d listing(s) of the runs bucket, want none: a listing is the repository's whole history per call", listed)
	}
	// One forge call per distinct pull request of the pauses nothing has resumed:
	// the fifteen due pauses that are not resumed, and none of the twenty whose
	// time has not come and none of the five that are resumed already.
	if len(forge) != pauseReadPaused/2-len(resumed) {
		t.Errorf("the read asked the forge %d time(s) (%v), want the %d due pauses that nothing has resumed, one call each",
			len(forge), forge, pauseReadPaused/2-len(resumed))
	}
}

// pauseReadHistory is how many runs of history the read above holds: a busy
// repository's runs, the objects a read that went looking for a resumer by
// listing the window and reading its tasks would pay for.
const pauseReadHistory = 2000

// pauseReadPaused is how many runs of that repository suspended themselves:
// half of them past their resume instant, half of them not yet due.
const pauseReadPaused = 40

// TestThePauseReadAsksEachPullRequestOnce: the state of a paused run's pull
// request is a fact about the pull request and not about the pause, so a read of
// the project's pauses asks the forge for each distinct one once, whatever the
// number of pauses on it — and a read the forge does not answer is carried as
// the unknown state, leaving the pause to be resumed rather than holding the
// read.
func TestThePauseReadAsksEachPullRequestOnce(t *testing.T) {
	f := newDaemonFixture(t)
	ctx := context.Background()
	due := time.Now().Add(-time.Hour)
	var paused []pauseRun
	for i := range 5 {
		number := 9
		if i == 4 {
			number = 12
		}
		paused = append(paused, f.seedPausedRun(t, fmt.Sprintf("20261109-%06d-%04x", 101500+i, 0xb000+i), number, due))
	}
	d, _ := f.daemon(t, "")
	merge := &countingMergeReader{
		states: map[int]orchestrator.MergeState{9: orchestrator.MergeOpen},
		fail:   map[int]bool{12: true},
	}
	read := f.pauseReader(d, merge)

	out, err := read.Pauses(ctx)
	if err != nil {
		t.Fatalf("reading the project's pauses: %v", err)
	}
	if asked, want := sortedCopy(merge.asked()), []string{"acme/app#12", "acme/app#9"}; !slices.Equal(asked, want) {
		t.Fatalf("the read asked the forge about %v, want each of the two distinct pull requests once (%v)", merge.asked(), want)
	}
	states := map[int]orchestrator.MergeState{}
	for _, p := range out {
		states[p.PRNumber] = p.PRState
	}
	if len(out) != 5 || states[9] != orchestrator.MergeOpen || states[12] != "" {
		t.Fatalf("the read answered %d pauses with states %v, want the four on pull request 9 open and the one on 12 unknown: a read the forge did not answer leaves the pause to be resumed", len(out), states)
	}
	if paused[4].run == "" {
		t.Fatal("the fixture's fifth pause was not seeded")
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

// The daemon resumes on the pool the pause recorded, so it asks for the slip as
// itself, whatever the run reads. Where the service would refuse the grant, or
// the launch after it, no grant is asked: the grant is what spends the pause.
func TestAPauseTheDaemonResumesGetsItsSlip(t *testing.T) {
	const daemonToken = "fake-daemon-identity-token-not-a-real-credential"
	for name, tc := range map[string]struct {
		launcher   string
		noIdentity bool
		contexts   []string
		slips      int
	}{
		"another person's":                    {launcher: "100000000000000000002", slips: 1},
		"a service account's":                 {launcher: "ci@proj-1234.iam.gserviceaccount.com"},
		"a daemon with no identity":           {launcher: "100000000000000000002", noIdentity: true},
		"a run that reads another repository": {launcher: "100000000000000000002", contexts: []string{"acme/lib"}, slips: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDaemonFixture(t)
			f.appendConfig(t, "credentials_service:\n  url: "+launchCredsURL+"\n"+poolOnlyTable)
			prev := slipGrant
			slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
				return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
			}
			t.Cleanup(func() { slipGrant = prev })
			p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
			if len(tc.contexts) > 0 {
				s := f.runStore(t, p.run)
				ts, err := s.ReadTask(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				ts.ContextRepos = tc.contexts
				if err := s.WriteTask(context.Background(), ts); err != nil {
					t.Fatal(err)
				}
			}

			var asked []credsvc.SlipGrantRequest
			slipGrant = func(ctx context.Context, url string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
				asked = append(asked, req)
				mint, _ := ctx.Value(grantIdentityKey{}).(func(context.Context, string) (personMint, error))
				if mint == nil {
					t.Error("the daemon's resume presents its operator")
				} else if m, err := mint(ctx, url); err != nil || m.Token != daemonToken {
					t.Errorf("the daemon's resume presents %+v, %v", m, err)
				}
				return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
			}
			d, _ := f.daemon(t, "")
			l := &orchestratorPauseLauncher{env: d.env, warn: d.warn, now: time.Now,
				identity: func(context.Context, string) (string, error) { return daemonToken, nil }}
			if tc.noIdentity {
				l.identity = nil
			}
			if _, err := l.Resume(context.Background(), orchestrator.ResumeRequest{Slug: appSlug, Run: p.run, Node: runstore.PauseNode{Launcher: tc.launcher}}); err != nil {
				t.Fatal(err)
			}
			if len(asked) != tc.slips || len(asked) == 1 && (asked[0].Resumes != p.run || len(asked[0].Sources) != 1) {
				t.Errorf("the resume asked for the slips %+v, want %d", asked, tc.slips)
			}
		})
	}
}
