package cli

//fugaro:labels resume

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// noPRRecord rewrites the paused run's record as a run leaves it when it
// suspended before opening a pull request.
func noPRRecord(t *testing.T, s *runstore.Store) {
	t.Helper()
	ctx := context.Background()
	rec, err := s.ReadRecord(ctx)
	if err != nil || rec == nil {
		t.Fatalf("reading the paused record: %v", err)
	}
	rec.PR = nil
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
}

// TestResumeBuildsATaskWithNoPR: `fugaro resume` of a pause with no pull
// request stores a task with the branch and no pr, and starts the run.
func TestResumeBuildsATaskWithNoPR(t *testing.T) {
	r := newResumeRig(t)
	const paused = "20261206-000100-abcd"
	pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))
	b, err := blob.OpenBucket(context.Background(), r.f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	noPRRecord(t, runstore.Open(b, appSlug, paused))

	out, errOut, err := execute(t, "resume", "--json", paused)
	if err != nil {
		t.Fatalf("resume of a pause with no pull request: %v\n%s", err, errOut)
	}
	var doc struct {
		RunID string `json:"run_id"`
		PR    int    `json:"pr"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not a resume result: %v\n%s", err, out)
	}
	next := readSpec(t, r.f, doc.RunID)
	if next.PR != 0 || next.Branch != "fugaro/"+pauseChainRoot() || next.Resumes != paused || next.PreviousRun != paused {
		t.Errorf("task = pr %d branch %q resumes %q previous_run %q; want no pr, the record's branch and the paused run twice",
			next.PR, next.Branch, next.Resumes, next.PreviousRun)
	}
	if n := len(r.f.run.Executions()); n != 1 {
		t.Errorf("%d executions, want one", n)
	}
}

// TestOrchestratorResumeNoPR: the daemon's resume of a pause with no pull
// request builds the same task.
func TestOrchestratorResumeNoPR(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	noPRRecord(t, f.runStore(t, p.run))
	tick := f.tickFor(t, d)

	out, err := orchestrator.ResumePauses(ctx, f.pauses(t, d, nil), tick.Resume, tick.Caps, false, time.Now())
	if err != nil || out.Resumed != 1 {
		t.Fatalf("resumed %d, err %v, refusals %v; want the pause resumed", out.Resumed, err, out.Refused)
	}
	by := f.resumedRun(t, p.run)
	if by == "" {
		t.Fatal("no run names the paused run under `resumes`")
	}
	spec, err := f.runStore(t, by).ReadTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if spec.PR != 0 || spec.Branch != p.branch || spec.PreviousRun != p.run {
		t.Errorf("task = pr %d branch %q previous_run %q; want no pr, %q and %q", spec.PR, spec.Branch, spec.PreviousRun, p.branch, p.run)
	}
}

// TestResumeWithPRUnchanged: a pause with a pull request keeps carrying the
// record's number into the resumed task.
func TestResumeWithPRUnchanged(t *testing.T) {
	ts := &task.Spec{Version: 1, Repo: "acme/app", Branch: "fugaro/x", PreviousRunNewest: true}
	rec := &runstore.Record{Branch: "fugaro/y", PR: &runstore.PRRef{Number: 7}}
	next := resumeTask(ts, rec, "20261206-000100-abcd", "20261206-000200-abcd")
	if next.PR != 7 || next.Branch != "fugaro/x" || next.Resumes != "20261206-000100-abcd" || next.PreviousRun != next.Resumes || next.PreviousRunNewest || next.RunID != "20261206-000200-abcd" {
		t.Errorf("task = %+v; want the record's pr, the task's branch and the pause named twice", next)
	}
	rec.PR = nil
	ts.PR = 7
	if next := resumeTask(ts, rec, "20261206-000100-abcd", "20261206-000200-abcd"); next.PR != 0 {
		t.Errorf("pr = %d for a record with no pull request, want 0", next.PR)
	}
}

// TestDiagnoseNamesAResumeWithNoPR: the follow-up line does not say PR #0.
func TestDiagnoseNamesAResumeWithNoPR(t *testing.T) {
	line := followUpLine(&runstore.FollowUp{PreviousRun: "20261206-000100-abcd"})
	if strings.Contains(line, "#0") || !strings.Contains(line, "no pull request") {
		t.Errorf("line = %q; want a resume with no pull request yet", line)
	}
}

// TestOrchestratorResumeRefusesATaskNamingNobody: with no configured user and
// no requester on the task the resume cannot mint an identity, and it leaves no
// task and no execution behind.
func TestOrchestratorResumeRefusesATaskNamingNobody(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	ctx := context.Background()
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	s := f.runStore(t, p.run)
	spec, err := s.ReadTask(ctx)
	if err != nil || spec == nil {
		t.Fatalf("reading the paused task: %v", err)
	}
	spec.RequestedBy = ""
	if err := s.WriteTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	f.rewriteConfig(t, "\nuser: someone@example.com\n", "\n")
	tick := f.tickFor(t, d)
	execs := len(f.run.Executions())

	out, err := orchestrator.ResumePauses(ctx, f.pauses(t, d, nil), tick.Resume, tick.Caps, false, time.Now())
	if err != nil || out.Resumed != 0 || len(out.Refused) != 1 || !strings.Contains(out.Refused[0].Error(), "names nobody who asked") {
		t.Fatalf("resumed %d, err %v, refusals %v; want one refusal naming nobody who asked", out.Resumed, err, out.Refused)
	}
	if by := f.resumedRun(t, p.run); by != "" {
		t.Errorf("run %s stored a task for the refused resume", by)
	}
	if n := len(f.run.Executions()); n != execs {
		t.Errorf("%d executions, want %d", n, execs)
	}
}

// TestResumeTaskFallsBackToThePausedRunsBranch: no branch on the record or the
// task means the paused run's own default, never the new run's.
func TestResumeTaskFallsBackToThePausedRunsBranch(t *testing.T) {
	next := resumeTask(&task.Spec{Version: 1}, &runstore.Record{}, "20261206-000100-abcd", "20261206-000200-abcd")
	if next.Branch != "fugaro/20261206-000100-abcd" {
		t.Errorf("branch = %q, want fugaro/<paused run>", next.Branch)
	}
}
