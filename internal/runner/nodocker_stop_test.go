package runner_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// The failure messages here print the reason and the class, and never a
// report, a log tail or a pull request's body: those hold the signature.
const (
	needsDockerCmd = "echo 'Cannot connect to the Docker daemon'; exit 1"
	fooReason      = "x.FooTest needs Docker, which this job does not have: make the repository's tests run without it."
	testsReason    = "The tests need Docker, which this job does not have: make the repository's tests run without it."
)

// thenNoDocker runs s, then has the run record that a verify of x.FooTest
// needed Docker, and returns as an agent killed under its stage does.
func thenNoDocker(b *handleBox, s step) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if _, err := s(t, ctx, req); err != nil {
			t.Error(err)
		}
		if !b.h.StopForDocker("x.FooTest.initializationError") {
			t.Error("the match was not recorded")
		}
		return blockUntilDone(t, ctx, req)
	}
}

func nothing(*testing.T, context.Context, agent.Request) (agent.Result, error) {
	return agent.Result{}, nil
}

// testCmd is cfg with cmd in place of the fixture's commands.test.
func testCmd(t *testing.T, cfg, cmd string) string {
	t.Helper()
	out := strings.Replace(cfg, "      test: sh test.sh\n", "      test: "+yamlQuote(cmd)+"\n", 1)
	if out == cfg {
		t.Fatal("fixture has no commands.test line")
	}
	return out
}

func withTimeouts(t *testing.T, cfg, timeouts string) string {
	t.Helper()
	out := strings.Replace(cfg, "timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }", timeouts, 1)
	if out == cfg {
		t.Fatal("fixture has no timeouts line")
	}
	return out
}

// wantNoDocker is the ending of a stopped run: failed, class environment,
// reason, and a draft (want outcome).
func wantNoDocker(t *testing.T, rec *runstore.Record, err error, outcome runstore.Outcome, reason string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusFailed || rec.Outcome != outcome || rec.FailureClass != failure.Environment || rec.Reason != reason {
		t.Fatalf("status %s, outcome %s, class %s, reason %q; want failed, %s, environment, %q",
			rec.Status, rec.Outcome, rec.FailureClass, rec.Reason, outcome, reason)
	}
}

func wantCalls(t *testing.T, h *harness, n int) {
	t.Helper()
	if len(h.agent.calls) != n {
		t.Fatalf("%d agent calls, want %d", len(h.agent.calls), n)
	}
}

// runnerVerifies is the verifies the runner made itself.
func runnerVerifies(t *testing.T, h *harness) []verify.Record {
	t.Helper()
	all, err := verify.Records(h.deps.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(r verify.Record) bool { return !r.Runner })
}

// noReviewAsked fails t when the run gets as far as asking for a review.
func noReviewAsked(t *testing.T) {
	t.Helper()
	runner.ResetStageHook(t)
	if err := runner.SetStageHook(runner.StageFuncs{
		Timeout:  func(runner.StageView) time.Duration { return 0 },
		TimedOut: func(runner.StageView) runner.StageDecision { return runner.StageDecision{} },
		Stopped:  func(runner.StageView) runner.StageDecision { return runner.StageDecision{} },
		Before: func(v runner.StageView) runner.StageDecision {
			t.Errorf("the run went on to stage %s", v.Stage)
			return runner.StageDecision{}
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestNoDockerStopsTheRun(t *testing.T) {
	b := newHandleBox(t)
	h := newHarness(t, "", nil)
	rec, err := h.run(t, thenNoDocker(b, implement("feature")))
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, fooReason)
	wantCalls(t, h, 1)
	if !onlyPR(t, h.provider).Draft {
		t.Error("the pull request is not a draft")
	}
	if !fileInTree(t, h.remote, "fugaro/"+runID, "feature.txt") {
		t.Error("the work so far was not pushed")
	}
}

func TestNoDockerStopsASkippableStage(t *testing.T) {
	b := newHandleBox(t)
	h := newHarness(t, firstLineCfg(t, 2, "  first_line_review: on\n"), nil)
	rec, err := h.run(t, implement("feature"), thenNoDocker(b, review("ship", 0)))
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, fooReason)
	if got := stageNames(rec); !eq(got, "implement", "review_first") {
		t.Fatalf("stages = %v, want none after the first line", got)
	}
}

func TestNoDockerSkipsTheLastVerify(t *testing.T) {
	b := newHandleBox(t)
	h := newHarness(t, "", nil)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if n := len(runnerVerifies(t, h)); n != 1 {
		t.Fatalf("setup: an ordinary run made %d last verifies, want 1", n)
	}
	h = newHarness(t, "", nil)
	rec, err = h.run(t, implement("feature"), thenNoDocker(b, review("ship", 0)))
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, fooReason)
	if n := len(runnerVerifies(t, h)); n != 0 {
		t.Errorf("%d verifies after the match, want none", n)
	}
}

func TestNoDockerOutranksAPause(t *testing.T) {
	svc := &pauseService{}
	b := pauseRun(t, svc)
	b.messagesOn()
	runner.SetCredsWait(t, noWait(t))
	box := newHandleBox(t)
	const text = "the run's launcher asked it to suspend itself"
	rec, err := b.run(t,
		withSession(implement("feature"), "", pauseSessionBody),
		b.duringFlag(runID, text, []string{runmsg.FlagPause}, thenNoDocker(box, review("ship", 0))))
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, fooReason)
	if n := len(svc.asked()); n != 0 {
		t.Errorf("%d /pause calls, want none", n)
	}
	if d := delivery(t, rec, 1); d.State != runmsg.StateUndelivered {
		t.Errorf("the ask is %s, want undelivered", d.State)
	}
}

// The stage's own bound ends the agent first and would halt the run; the match
// was read before the agent returned.
func TestNoDockerOutranksTheStageTimeout(t *testing.T) {
	runner.ResetStageHook(t)
	none := func(runner.StageView) runner.StageDecision { return runner.StageDecision{} }
	if err := runner.SetStageHook(runner.StageFuncs{
		Timeout: func(runner.StageView) time.Duration { return time.Second },
		TimedOut: func(runner.StageView) runner.StageDecision {
			t.Error("the stage was read as timed out")
			return runner.StageDecision{Halt: true, Reason: runstore.HaltExpectedExceeded, Detail: "too slow"}
		},
		Stopped: none, Before: none,
	}); err != nil {
		t.Fatal(err)
	}
	b := newHandleBox(t)
	h := newHarness(t, "", nil)
	rec, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		<-ctx.Done()
		return thenNoDocker(b, nothing)(t, ctx, req)
	})
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, fooReason)
	wantCalls(t, h, 1)
}

func TestNoDockerYieldsToAHaltAndACancel(t *testing.T) {
	runner.SetStrictHaltCheck(t)
	halt := func(b *handleBox) bool { return b.h.HaltNow(runCapHalt) }
	cancel := func(b *handleBox) bool { return b.h.MarkCancelled() }
	match := func(b *handleBox) bool { return b.h.StopForDocker("x.FooTest.initializationError") }
	const haltReason = "halted: run_cap: run spent $5.00 of $5.00"
	for _, tc := range []struct {
		name          string
		first, second func(*handleBox) bool
		secondHolds   bool
		status        runstore.Status
		class         failure.Class
		reason        string
	}{
		{"a halt, then the match", halt, match, false, runstore.StatusHalted, failure.HaltedBudget, haltReason},
		{"the match, then a halt", match, halt, true, runstore.StatusHalted, failure.HaltedBudget, haltReason},
		{"a cancel, then the match", cancel, match, false, runstore.StatusCancelled, failure.Cancelled, "cancelled during implement"},
		{"the match, then a cancel", match, cancel, true, runstore.StatusCancelled, failure.Cancelled, fooReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newHandleBox(t)
			h := newHarness(t, "", nil)
			// The poll must not mark the cancel before the step does.
			h.deps.CancelPoll = 200 * time.Millisecond
			rec, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				if _, err := commitOnly("feature")(t, ctx, req); err != nil {
					t.Fatal(err)
				}
				if !tc.first(b) || tc.second(b) != tc.secondHolds {
					t.Errorf("the second event held: want %v", tc.secondHolds)
				}
				if tc.status == runstore.StatusHalted {
					return agent.Result{}, nil
				}
				if err := h.store.RequestCancel(context.Background()); err != nil {
					t.Fatal(err)
				}
				return blockUntilDone(t, ctx, req)
			})
			if err != nil {
				t.Fatal(err)
			}
			if rec.Status != tc.status || rec.FailureClass != tc.class || rec.Reason != tc.reason {
				t.Fatalf("status %s, class %s, reason %q; want %s, %s, %q", rec.Status, rec.FailureClass, rec.Reason, tc.status, tc.class, tc.reason)
			}
			wantCalls(t, h, 1)
			if n := len(runnerVerifies(t, h)); n != 0 {
				t.Errorf("%d verifies after the match, want none", n)
			}
		})
	}
}

// noDockerScript is a suite that reports x.FooTest as failed for want of
// Docker on the run's last verify and on its rerun.
const noDockerScript = `#!/bin/sh
fails=""
case "$FUGARO_VERIFY_SCOPE" in run|retry)
  mkdir -p build/test-results
  echo '<testsuite><testcase classname="x.FooTest" name="initializationError"><error message="Could not find a valid Docker environment"/></testcase></testsuite>' > build/test-results/TEST-suite.xml
  exit 1 ;;
esac
` + flakeSuite

func TestNoDockerAtTheLastVerify(t *testing.T) {
	h := flakeHarness(t, flakeCfg(t, "", true), noDockerScript)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, fooReason)
	if n := len(runnerVerifies(t, h)); n != 1 {
		t.Errorf("%d last verifies, want one attempt", n)
	}
}

func TestNoDockerWithADaemon(t *testing.T) {
	h := flakeHarness(t, flakeCfg(t, "", true), noDockerScript)
	h.deps.Env = append(filterEnv(h.deps.Env, "DOCKER_HOST"), "DOCKER_HOST=unix:///var/run/docker.sock")
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.FailureClass != failure.TestsFailed {
		t.Errorf("class = %s, want tests_failed", rec.FailureClass)
	}
	if n := len(runnerVerifies(t, h)); n != 2 {
		t.Errorf("%d last verifies, want the rerun too", n)
	}
}

// An unfenced coder can spend its stage on Docker before the runner sees it.
func TestNoDockerReplacesAStageTimeout(t *testing.T) {
	cfg := withTimeouts(t, testCmd(t, testutil.FixtureFiles(t)["fugaro.yaml"], needsDockerCmd),
		"timeouts: { total: 2m, stage: 1s, verify: 30s, finalize_reserve: 10s }")
	h := newHarness(t, cfg, nil)
	rec, err := h.run(t, blockUntilDone)
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, testsReason)
}

func TestNoDockerAtTheGate(t *testing.T) {
	cfg := gateCfg(t, "test-and-fix", 2, needsDockerCmd, "", "")
	h := newHarnessFiles(t, cfg, nil, gateFiles("test-and-fix", testAndFixRecipe))
	rec, err := h.run(t)
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, testsReason)
	wantCalls(t, h, 0)
	if !onlyPR(t, h.provider).Draft {
		t.Error("the pull request is not a draft")
	}
	if got := testutil.Git(t, h.remote, "rev-list", "--count", "main..refs/heads/fugaro/"+runID); got != "1" {
		t.Errorf("%s commits, want the one empty commit", got)
	}
	if got := lastCommitMsg(t, h.remote, "refs/heads/fugaro/"+runID); got != "fugaro: "+testsReason {
		t.Errorf("the empty commit's subject = %q", got)
	}
	if n := len(runnerVerifies(t, h)); n != 1 {
		t.Errorf("%d verifies, want the gate's alone", n)
	}
}

func TestNoDockerAfterTheAutofix(t *testing.T) {
	const cmd = "if [ -f fixed ]; then " + needsDockerCmd + "; fi; sh test.sh"
	t.Run("a first run", func(t *testing.T) {
		noReviewAsked(t)
		cfg := gateCfg(t, "lint-fix", 1, cmd, "test -f fixed", "touch fixed")
		h := newHarnessFiles(t, cfg, nil, gateFiles("lint-fix", lintFixRecipe))
		rec, err := h.run(t)
		wantNoDocker(t, rec, err, runstore.OutcomeDraft, testsReason)
		wantCalls(t, h, 0)
		if !fileInTree(t, h.remote, "fugaro/"+runID, "fixed") {
			t.Error("the autofix commit was not pushed")
		}
	})
	t.Run("a follow-up takes no message", func(t *testing.T) {
		h := followUpHarness(t, testCmd(t, followUpYAMLWithLintFix(t, "test -f fixed", "touch fixed"), cmd), nil)
		h.messagesOn()
		h.followUpWithRecipe(t, followID, runID, "Rename the helper.", embeddedTask("lint-fix", lintFixRecipe))
		h.tell(t, followID, "use the existing helper")
		rec, err := h.run(t)
		wantNoDocker(t, rec, err, runstore.OutcomeDraft, testsReason)
		wantCalls(t, h.harness, 0)
		if d := delivery(t, rec, 1); d.State != runmsg.StateUndelivered {
			t.Errorf("the message is %s, want undelivered", d.State)
		}
	})
}

func TestNoDockerInARebaseRun(t *testing.T) {
	cfg := testCmd(t, followUpYAML(t, ""), "if grep -qs 'the base side' feature.txt; then "+needsDockerCmd+"; fi; sh test.sh")
	h := followUpHarness(t, cfg, nil, commitOnly("feature"), review("ship", 0))
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
	})
	pushes := countPushes(t, h.harness)
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	rec, err := h.run(t, resolveTheConflict)
	wantNoDocker(t, rec, err, runstore.OutcomeNone, testsReason)
	if n := pushes(); n != 0 {
		t.Errorf("%d pushes, want none", n)
	}
	if n := len(runnerVerifies(t, h.harness)); n != 1 {
		t.Errorf("%d verifies, want the step's alone", n)
	}
}

func TestNoDockerAfterTheDigestStep(t *testing.T) {
	noReviewAsked(t)
	spec := digestSpec()
	h := newHarnessFiles(t, testCmd(t, testutil.FixtureFiles(t)["fugaro.yaml"], needsDockerCmd), spec, nil)
	clk := digestClock(h)
	digestGCSBucket(t, h, spec)
	digestRecord(t, h.bucket, repoSlug, "20261020-101500-aaaa", clk.Now().AddDate(0, 0, -1), 1.5, nil)
	spec.DigestRuns = []string{"20261020-101500-aaaa"}
	h.setSpec(t, spec)
	rec, err := h.run(t)
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, testsReason)
	stoppedAfterItsStep(t, h, rec)
}

func TestNoDockerAfterCommitReports(t *testing.T) {
	noReviewAsked(t)
	b := policyRun(t, testCmd(t, gwConfig(t, ""), needsDockerCmd), "off", "", commitReportsPolicy("acme/app", ""))
	b.setSpec(t, commitReportsSpec(commitReportsObject(t, b.harness, "2026/2026-10-19.md", "# the project's report\n")))
	rec, err := b.run(t)
	wantNoDocker(t, rec, err, runstore.OutcomeDraft, testsReason)
	stoppedAfterItsStep(t, b.harness, rec)
}

// stoppedAfterItsStep is a report run that ended at its step's verify: the
// step's commit pushed, no agent and no second verify.
func stoppedAfterItsStep(t *testing.T, h *harness, rec *runstore.Record) {
	t.Helper()
	wantCalls(t, h, 0)
	if got := stageNames(rec); len(got) != 1 {
		t.Errorf("stages = %v, want the step alone", got)
	}
	if n := len(runnerVerifies(t, h)); n != 1 {
		t.Errorf("%d verifies, want the step's alone", n)
	}
	if got := testutil.Git(t, h.remote, "rev-list", "--count", "main..refs/heads/fugaro/"+runID); got != "1" {
		t.Errorf("%s commits, want the step's", got)
	}
}
