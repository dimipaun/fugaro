package cli

//fugaro:labels doctor

// Requirement 5 of the resume work: `fugaro doctor` names the pause nothing has
// resumed, in one line under 140 characters — the count, the oldest and the
// command that brings it back (`fugaro resume <short id>`), which is the thing
// the 2026-12-06 incident left nobody able to do (contract-pause "Resuming",
// D3186 revisited).
//
// The line is one the reader acts on and never a failure: a chain waiting for a
// launch is not a broken installation, so the check is info and it is in
// doctorActionableInfoIDs, where the default view prints it instead of counting
// it in a pointer line.

import (
	"context"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// seedPausedRun seeds one run that suspended itself dueAgo before now, with the
// credentials service's node beside it (the run's own record says `paused`, the
// node says when its resume was due), and answers its run id.
func seedPausedRun(t *testing.T, f *cloudFixture, hhmmss, hex string, dueAgo time.Duration) string {
	t.Helper()
	at := time.Now().UTC().Truncate(time.Second)
	run := wallRunIDAt(0, hhmmss, hex)
	pausedRun(t, f, run, "", 0, at)
	pausedNode(t, f, run, run, at.Add(-dueAgo), false)
	return run
}

// TestDoctorNamesAPauseNothingHasResumed is the acceptance of the doctor half: a
// pause past pauseOverdue with no resumer is one line naming the oldest and the
// command, and a pause still inside its grace is no line at all.
func TestDoctorNamesAPauseNothingHasResumed(t *testing.T) {
	t.Run("past its grace", func(t *testing.T) {
		f := newCloudFixture(t)
		run := seedPausedRun(t, f, "170000", "a1a1", pauseOverdue+time.Minute)
		// A second pause still inside its grace: the count is the overdue one's
		// alone, and the grace is not a claim the line makes about every pause.
		seedPausedRun(t, f, "170100", "a2a2", time.Minute)

		c, ok := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID)
		if !ok {
			t.Fatalf("doctor reported no %s check on an installation with a pause nothing resumed", pauseOverdueCheckID)
		}
		if c.OK || c.Severity != "info" {
			t.Errorf("%s = %+v, want a failing check of the info severity: a chain got no launch, and nothing of the installation is broken", pauseOverdueCheckID, c)
		}
		if want := "1 paused run is past its resume time and nothing has resumed it"; c.Problem != want {
			t.Errorf("problem = %q, want %q", c.Problem, want)
		}
		if want := "run `fugaro resume " + task.ShortRun(run) + "`"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
		if n := len(c.Problem) + 1 + len(c.Fix); n > 140 {
			t.Errorf("the line is %d characters, want under 140: %s %s", n, c.Problem, c.Fix)
		}
	})

	t.Run("held by a run that never started", func(t *testing.T) {
		f := newCloudFixture(t)
		run := seedPausedRun(t, f, "170400", "a5a5", pauseOverdue+time.Minute)
		f.budget.DB.Set(creds.PathPause(appSlug, run)+"/resumed_by", wallRunID(t, 0, "a7a7"))
		c, _ := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID)
		if want := "run `fugaro update`, then `fugaro cancel " + run + "`"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
		if n := len(c.Problem) + 1 + len(c.Fix); n > 140 {
			t.Errorf("the line is %d characters, want under 140: %s %s", n, c.Problem, c.Fix)
		}
	})

	t.Run("resumed", func(t *testing.T) {
		f := newCloudFixture(t)
		run := seedPausedRun(t, f, "170300", "a4a4", pauseOverdue+time.Minute)
		ctx := context.Background()
		b, _ := blob.OpenBucket(ctx, f.bucket)
		defer b.Close()
		next := wallRunID(t, 0, "a6a6")
		spec := firstRunSpec(next)
		spec.Branch, spec.PR = "fugaro/"+run, 7
		spec.PreviousRun, spec.Resumes = run, run
		s := runstore.Open(b, appSlug, next)
		if err := s.CreateTask(ctx, spec); err != nil {
			t.Fatal(err)
		}
		if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: next, LaunchedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if c, ok := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID); ok {
			t.Errorf("doctor reported %s for a pause a later run resumed\n%+v", pauseOverdueCheckID, c)
		}
	})

	t.Run("still inside its grace", func(t *testing.T) {
		f := newCloudFixture(t)
		seedPausedRun(t, f, "170200", "a3a3", pauseOverdue-time.Minute)
		if c, ok := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID); ok {
			t.Errorf("doctor reported %s for a pause inside its grace, want nothing: a tick may still be on its way\n%+v", pauseOverdueCheckID, c)
		}
	})
}
