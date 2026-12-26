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
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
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
		if want := "run `fugaro cancel " + run + "`, after any due update"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
		if n := len(c.Problem) + 1 + len(c.Fix); n > 140 {
			t.Errorf("the line is %d characters, want under 140: %s %s", n, c.Problem, c.Fix)
		}
	})

	// Each other kind of pause and the one command that works for it, read off the
	// screen a person sees and off the line `fugaro update` prints.
	for name, tc := range map[string]struct {
		seed func(r *stuckPause)
		want func(r *stuckPause) string
		says string // on the screen, beside the command
	}{
		"held by the run a resume asks for":  {func(r *stuckPause) { r.index(r.next); r.hold(r.next); r.task(r.run) }, (*stuckPause).resume, ""},
		"never held, its resume not started": {func(r *stuckPause) { r.index(r.next); r.task(r.run) }, (*stuckPause).resume, ""},
		"held by one run, indexed as another": {func(r *stuckPause) {
			r.index(r.next)
			r.task(r.run)
			r.hold(wallRunID(r.t, 0, "b8b8"))
		}, (*stuckPause).cancelPause, ""},
		"held by a run that continues another pause": {func(r *stuckPause) {
			r.index(r.next)
			r.hold(r.next)
			r.task(wallRunID(r.t, 0, "b9b9"))
		}, (*stuckPause).cancelPause, ""},
		"the orchestrator began it": {func(r *stuckPause) {
			r.index(r.next)
			r.hold(r.next)
			r.task(r.run)
			r.f.budget.DB.Set(identitywire.PathRecord(appSlug, r.next), map[string]any{"class": identitywire.ClassOrchestrator})
		}, (*stuckPause).cancelPause, "the orchestrator retries it itself; cancel to end it  ["},
		"held by nobody, and it reads another repository": {func(r *stuckPause) { r.readsContext() },
			(*stuckPause).update, "the updated orchestrator resumes it by itself  ["},
		"held by nobody, its task does not decode": {func(r *stuckPause) { r.pausedTask([]byte("{")) }, (*stuckPause).cancelPause, ""},
		"held by nobody, its task is from a newer fugaro": {func(r *stuckPause) { r.pausedTask(r.newer(firstRunSpec(r.run))) },
			(*stuckPause).upgrade, "needs a newer fugaro; to give up, `fugaro cancel 2"},
		"its resume is from a newer fugaro and never started": {func(r *stuckPause) {
			r.index(r.next)
			r.hold(r.next)
			r.put(r.next, r.newer(r.resumeSpec(r.run)))
		}, (*stuckPause).upgrade, "needs a newer fugaro; to give up, `fugaro cancel 2"},
		"its resume never started, and its task does not decode": {func(r *stuckPause) {
			r.index(r.next)
			r.hold(r.next)
			r.put(r.next, []byte("{"))
		}, (*stuckPause).cancelPause, ""},
		"indexed only, and it reads another repository": {func(r *stuckPause) { r.index(r.next); r.readsContext() },
			(*stuckPause).update, "the updated orchestrator resumes it by itself  ["},
		"never held, and it reads another repository": {func(r *stuckPause) { r.index(r.next); r.task(r.run); r.readsContext() },
			(*stuckPause).update, "the updated orchestrator resumes it by itself  ["},
		"started, and never recorded": {func(r *stuckPause) {
			r.index(r.next)
			r.hold(r.next)
			r.task(r.run)
			r.f.budget.DB.Set("creds/launch/"+appSlug+"/"+r.next, map[string]any{"state": "started"})
		}, (*stuckPause).cancelResumer, ""},
		"its launch mark is in a state a newer release wrote": {func(r *stuckPause) {
			r.index(r.next)
			r.hold(r.next)
			r.task(r.run)
			r.f.budget.DB.Set("creds/launch/"+appSlug+"/"+r.next, map[string]any{"state": "later"})
		}, (*stuckPause).cancelResumer, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			r := &stuckPause{t: t, f: f, run: seedPausedRun(t, f, "170500", "b5b5", pauseOverdue+time.Minute), next: wallRunID(t, 0, "b7b7")}
			tc.seed(r)
			want := tc.want(r)
			out, _, _ := execute(t, "doctor")
			if !strings.Contains(out, tc.says) {
				t.Errorf("the screen does not say %q:\n%s", tc.says, out)
			}
			named, after := 0, false
			for l := range strings.Lines(out) {
				if tc.says != "" && strings.Contains(l, tc.says) {
					after = true
					continue
				}
				after = after && strings.HasPrefix(l, "  ")
				if strings.Contains(l, "fugaro resume") || strings.Contains(l, "fugaro cancel") || after && strings.Contains(l, "fix: ") {
					named++
					if !strings.Contains(l, "run `"+want+"`\n") {
						t.Errorf("the screen names another command than %q: %s", want, l)
					}
				}
			}
			if named == 0 {
				t.Errorf("the screen does not name %q:\n%s", want, out)
			}
			c, _ := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID)
			if n := len(c.Problem) + 1 + len(c.Fix); n > 140 {
				t.Errorf("the line is %d characters: %s %s", n, c.Problem, c.Fix)
			}
			if l := pauseOverdueLine(r.figures().overdue); want != r.update() && !strings.Contains(l, "`"+want+"`") || want == r.update() && strings.Contains(l, "fugaro ") || len(l) > 140 {
				t.Errorf("the update's line is %d characters, want %q in it, or no command where the update is it: %s", len(l), want, l)
			}
		})
	}

	t.Run("resumed by a run whose task is from a newer fugaro", func(t *testing.T) {
		f := newCloudFixture(t)
		r := &stuckPause{t: t, f: f, run: seedPausedRun(t, f, "170700", "b5b6", pauseOverdue+time.Minute), next: wallRunID(t, 0, "b7b8")}
		r.index(r.next)
		r.hold(r.next)
		r.put(r.next, r.newer(r.resumeSpec(r.run)))
		if err := runstore.Open(r.bucket().Bucket, appSlug, r.next).WriteLaunch(context.Background(), &runstore.Launch{Version: 1, RunID: r.next, LaunchedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if c, ok := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID); ok {
			t.Errorf("doctor names a pause a healthy run continues: %+v", c)
		}
		if fig := r.figures(); fig.paused != 0 || len(fig.overdue) != 0 {
			t.Errorf("the update counts a pause a healthy run continues: %+v", fig)
		}
	})

	t.Run("held by nobody, and the read of its task fails", func(t *testing.T) {
		f := newCloudFixture(t)
		r := &stuckPause{t: t, f: f, run: seedPausedRun(t, f, "170800", "b5b7", pauseOverdue+time.Minute)}
		gen := genObjectsOf(t, f)
		gen.failing = map[string]bool{runstore.Open(nil, appSlug, r.run).Prefix() + "task.json": true}
		installGenBucket(t, f, gen)
		checks := doctorJSON(t).Checks
		c, _ := doctorCheckByID(checks, pauseOverdueCheckID)
		if want := "run `fugaro doctor` again"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
		if c, _ := doctorCheckByID(checks, pauseUnreadCheckID); !strings.Contains(c.Problem, "the bucket did not answer") {
			t.Errorf("the cause is not said: %+v", c)
		}
		b, err := openRecordBucket(context.Background(), genBucketScheme+"://runs")
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		fig := r.figuresIn(b)
		if len(fig.overdue) != 1 || fig.holderUnread == nil {
			t.Fatalf("figures = %+v, want the pause and the cause", fig)
		}
		for _, l := range []string{pauseOverdueLine(fig.overdue), pauseHoldingLine(fig.overdue)} {
			if !strings.Contains(l, "run `fugaro update` again") || strings.Contains(l, "fugaro resume") || len(l) > 140 {
				t.Errorf("the update's line is %d characters, want the same command again and no resume: %s", len(l), l)
			}
		}
	})

	t.Run("its holder is not this person's to read", func(t *testing.T) {
		f := newCloudFixture(t)
		run := seedPausedRun(t, f, "170600", "b6b6", pauseOverdue+time.Minute)
		f.budget.DB.DenyRead(creds.PathPause(appSlug, run) + "/resumed_by")
		checks := doctorJSON(t).Checks
		if c, ok := doctorCheckByID(checks, pauseUnreadCheckID); ok {
			t.Errorf("a denied read is reported: %+v", c)
		}
		if _, ok := doctorCheckByID(checks, pauseOverdueCheckID); !ok {
			t.Error("the overdue pause is not named")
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

// stuckPause is an overdue pause and the run that was to continue it.
type stuckPause struct {
	t         *testing.T
	f         *cloudFixture
	run, next string
}

func (r *stuckPause) update() string        { return "fugaro update" }
func (r *stuckPause) resume() string        { return "fugaro resume " + task.ShortRun(r.run) }
func (r *stuckPause) cancelPause() string   { return "fugaro cancel " + r.run }
func (r *stuckPause) cancelResumer() string { return "fugaro cancel " + r.next }
func (r *stuckPause) upgrade() string       { return "brew upgrade dimipaun/tap/fugaro" }

// figures is the walk `fugaro update` makes.
func (r *stuckPause) figures() pauseCounts { return r.figuresIn(r.bucket()) }

func (r *stuckPause) figuresIn(b *blobx.Bucket) pauseCounts {
	r.t.Helper()
	db, err := newBudgetClient(context.Background(), r.f.budget.DB.URL, true)
	if err != nil {
		r.t.Fatal(err)
	}
	return pauseFigures(context.Background(), b, db, nil, time.Now())
}

// newer is the task as a release with one more field writes it.
func (r *stuckPause) newer(spec *task.Spec) []byte {
	r.t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		r.t.Fatal(err)
	}
	return append([]byte(`{"later_field":true,`), raw[1:]...)
}

func (r *stuckPause) bucket() *blobx.Bucket {
	r.t.Helper()
	b, err := blobx.Open(context.Background(), r.f.bucket)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { b.Close() })
	return b
}

// readsContext stores the paused run's own task, which names another repository.
func (r *stuckPause) readsContext() {
	r.t.Helper()
	spec := firstRunSpec(r.run)
	spec.ContextRepos = []string{"acme/lib"}
	raw, err := json.Marshal(spec)
	if err != nil {
		r.t.Fatal(err)
	}
	r.pausedTask(raw)
}

func (r *stuckPause) pausedTask(raw []byte) { r.put(r.run, raw) }

func (r *stuckPause) put(run string, raw []byte) {
	r.t.Helper()
	if err := runstore.Open(r.bucket().Bucket, appSlug, run).PutFile(context.Background(), "task.json", raw, "application/json"); err != nil {
		r.t.Fatal(err)
	}
}

// hold is the grant: the service's record names the run.
func (r *stuckPause) hold(run string) {
	r.f.budget.DB.Set(creds.PathPause(appSlug, r.run)+"/resumed_by", run)
}

func (r *stuckPause) index(run string) {
	r.t.Helper()
	if err := runstore.PutResumeIndex(context.Background(), r.bucket().Bucket, runstore.ResumeIndexEntry{
		Slug: appSlug, PausedRun: r.run, Resumer: run, At: time.Now()}); err != nil {
		r.t.Fatal(err)
	}
}

// task stores next's task, which continues the pause of the run named.
func (r *stuckPause) task(resumes string) {
	r.t.Helper()
	if err := runstore.Open(r.bucket().Bucket, appSlug, r.next).CreateTask(context.Background(), r.resumeSpec(resumes)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *stuckPause) resumeSpec(resumes string) *task.Spec {
	spec := firstRunSpec(r.next)
	spec.Branch, spec.PR, spec.PreviousRun, spec.Resumes = "fugaro/"+resumes, 7, resumes, resumes
	return spec
}
