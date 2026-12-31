package cli

//fugaro:labels budget,launch,pause,resume

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestHoldEndToEnd holds new runs over the real CLI, credentials service and
// runner, which no other test of a hold joins.
func TestHoldEndToEnd(t *testing.T) {
	t.Run("a running, a new and a paused run", testHoldRuns)
	t.Run("a launch through the service", testHoldLaunchRoute)
}

func testHoldRuns(t *testing.T) {
	ctx := context.Background()
	noAgentSession(t)
	w := pauseWorldUp(t)
	slug := chainSlug(t, chainProviderA, chainAppRepo)
	var (
		running = computeRunID(time.Now(), "9a33")
		waiting = computeRunID(time.Now(), "9a44")
		served  = func(name string) []sharedJobE2EStep {
			return []sharedJobE2EStep{servedStage(name, "pr.md"), review("ship", 0), review("ship", 0)}
		}
	)

	w.markAll(t, time.Hour)
	if rec, err := w.leg(t, w.pauseSpec(t, pauseRunID), exhaustingStage(pauseSession)); err != nil || rec.Status != runstore.StatusPaused {
		t.Fatalf("the first run ended %s, %v, want paused", statusOf(rec), err)
	}
	w.advance(time.Hour + time.Minute)

	spec := w.pauseSpec(t, running)
	slip := w.mint(t, spec)
	holdOK(t, "--reason", "Upgrading")

	// All of it happens under the hold: the identity's claim, the leases, the
	// model calls, the push and the pull request.
	rec, err := runner.Run(ctx, w.deps(t, spec, slip, &pauseAgent{t: t, steps: served("running")}))
	if err != nil || rec.Status != runstore.StatusSucceeded || rec.Outcome != runstore.OutcomeReady || rec.PR == nil {
		t.Fatalf("the running run ended %s, %v: %+v\n%s", statusOf(rec), err, rec, w.svcLog.String())
	}
	leaf := func(what string) int64 { return leafInt(w.f.db.Value(budget.PathRun(slug, running) + "/" + what)) }
	if reserved, released, spent := leaf("reserved"), leaf("released"), leaf("spent"); reserved <= 0 || reserved-released != spent {
		t.Errorf("reserved %d, released %d, spent %d: want a lease taken and settled", reserved, released, spent)
	}
	if !slices.ContainsFunc(rec.Stages, func(s runstore.StageTiming) bool { return s.Source != nil }) {
		t.Errorf("no stage of the running run was served by the service: %+v", rec.Stages)
	}

	w.offGitHost(t)
	runs := filepath.Join(w.f.dir, "runs")
	before := bucketTree(t, runs)
	_, _, err = execute(t, "run", "--repo", chainAppRepo, "--workflow", "app", "--ref", "main", "--run-id", waiting, "# Task: Wait")
	wantHeld(t, err, `new runs are on hold: "Upgrading" (someone, `)
	if after := bucketTree(t, runs); !slices.Equal(before, after) {
		t.Errorf("a held launch stored something: %v, want %v", after, before)
	}

	// An older CLI knows no hold, and asks the service at once.
	next := w.pauseSpec(t, waiting)
	resume := w.pauseSpec(t, pauseResumeID, func(s *task.Spec) {
		s.Branch, s.PR, s.PreviousRun, s.Resumes = "fugaro/"+pauseRunID, pausePR, pauseRunID, pauseRunID
	})
	pause := func() [2]any {
		return [2]any{w.f.db.Value(creds.PathPause(slug, pauseRunID)), w.f.db.Value(runstore.PauseNodePath(slug, pauseRunID))}
	}
	paused := pause()
	for name, s := range map[string]*task.Spec{"new": next, "resume": resume} {
		if _, err := w.askTicket(t, slug, s); err == nil {
			t.Errorf("%s: the service issued a ticket under a hold", name)
		} else {
			wantHeld(t, err, identitywire.LaunchHeldMessage)
		}
		if env, err := runSlipEnv(ctx, w.envOf(), s, slug, chainAppAccount, w.svc.address()); err == nil {
			t.Errorf("%s: the service granted a slip under a hold: %d entries", name, len(env))
		} else {
			wantHeld(t, err, identitywire.LaunchHeldMessage)
		}
	}
	if now := pause(); !reflect.DeepEqual(paused, now) {
		t.Errorf("a held resume changed the pause: %v, want %v", now, paused)
	}

	holdOK(t, "--lift")
	w.onGitHost(t)
	launcher := &pauseLauncher{t: t, w: w}
	if out, err := orchestrator.ResumePauses(ctx, &pauseReader{w: w}, launcher, orchestrator.Caps{}, false, w.now); err != nil || out.Resumed != 1 {
		t.Errorf("after the lift the pass resumed %+v, %v, want one", out, err)
	}
	if rec, err := runstore.Open(w.raw, slug, pauseResumeID).ReadRecord(ctx); err != nil || rec.Status != runstore.StatusSucceeded {
		t.Errorf("the resumed run ended %s, %v", statusOf(rec), err)
	}
	if rec, err := w.leg(t, next, served("waiting")...); err != nil || rec.Status != runstore.StatusSucceeded {
		t.Errorf("after the lift the new run ended %s, %v", statusOf(rec), err)
	}
}

func testHoldLaunchRoute(t *testing.T) {
	w := newJoinWorld(t)
	s := w.spec()
	setHold(w.f.budget.DB, budget.PathHoldGlobal, time.Time{})

	_, err := w.launch(s)
	wantHeld(t, err, holdSays)
	if n := w.posts.Load(); n != 0 {
		t.Errorf("a launch this CLI refuses asked the service %d times", n)
	}

	// An older CLI: its own check never sees the hold.
	_, err = launchRun(withHoldClear(context.Background(), appSlug), w.env, appSlug, s, w.now)
	wantHeld(t, err, identitywire.LaunchHeldMessage)
	if w.posts.Load() == 0 || w.hasClaim(s) || w.wasLaunched(s) || w.executions() != 0 {
		t.Errorf("%d asks, claim %v, launched %v, %d executions: want the service's refusal and nothing started",
			w.posts.Load(), w.hasClaim(s), w.wasLaunched(s), w.executions())
	}

	liftHold(w.f, budget.PathHoldGlobal, time.Now())
	if res, err := w.launch(s); err != nil || res.Status != "launched" || w.executions() != 1 {
		t.Errorf("after the lift: %+v, %v, %d executions, want one launch", res, err, w.executions())
	}
}
