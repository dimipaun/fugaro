package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// servedHarness is passedHarness with its agent's verifies served, as a fenced
// stage's are; before is what each stage does ahead of its one `fugaro verify
// test`, and answers collects what the runner said.
type servedHarness struct {
	*fuHarness
	handle  *runner.RunHandle
	answers []verify.Response
}

func serve(t *testing.T, h *fuHarness) *servedHarness {
	t.Helper()
	s := &servedHarness{fuHarness: h}
	// A unix socket's path is limited to 104 bytes on macOS.
	dir, err := os.MkdirTemp("", "vs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h.deps.StateDir = filepath.Join(dir, "state")
	runner.OnRun(t, func(rh *runner.RunHandle) { s.handle = rh })
	return s
}

func (s *servedHarness) verifies(before func(req agent.Request)) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		stop := s.handle.ServeVerify(ctx, &req)
		defer stop()
		if before != nil {
			before(req)
		}
		resp, err := verify.RunRemote(ctx, envValue(req.Env, verify.SocketEnv), verify.Request{Kind: verify.KindTest})
		if err != nil {
			t.Error(err)
		}
		s.answers = append(s.answers, resp)
		return agent.Result{CostUSD: 1}, nil
	}
}

// countTests makes the workflow's test command leave a line in a file on each run.
func countTests(t *testing.T, cfg string) (counted string, runs func() int) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "runs")
	counted = strings.Replace(cfg, "      test: sh test.sh\n", "      test: echo ran >> "+file+"; sh test.sh\n", 1)
	if counted == cfg {
		t.Fatal("the fixture's test command moved")
	}
	return counted, func() int {
		b, err := os.ReadFile(file)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return strings.Count(string(b), "ran\n")
	}
}

// TestAFollowUpAfterARebaseDoesNotRerunTheSuite is the reported case: a draft
// put back on a base that moved, then a follow-up with nothing to commit.
func TestAFollowUpAfterARebaseDoesNotRerunTheSuite(t *testing.T) {
	cfg, runs := countTests(t, followUpYAML(t, ""))
	h := followUpHarness(t, cfg, nil, implement("feature"), review("changes", 1), idle, review("changes", 1), idle, review("changes", 1))
	if h.first.Outcome != "draft" {
		t.Fatalf("first run = %+v, want a draft", h.first)
	}
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
	})
	before := runs()
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	rebased, err := h.run(t, resolveTheConflict)
	if err != nil || rebased.PushedHead == "" || runs() != before+1 {
		t.Fatalf("rebase = %+v, err = %v, %d tests; want it pushed on one", rebased, err, runs()-before)
	}
	s := serve(t, h)
	h.followUp(t, follow2ID, followID, "Check it.")
	rec, err := h.run(t, s.verifies(nil), review("ship", 0))
	mustReady(t, rec, err)
	if n := runs() - before; n != 1 {
		t.Fatalf("the test command ran %d times from the rebase run on, want once", n)
	}
	if len(h.agent.calls) != 2 {
		t.Fatalf("%d stages, want the implement stage and the review", len(h.agent.calls))
	}
	if len(s.answers) != 1 || !s.answers[0].Passed || !strings.Contains(s.answers[0].Summary, "(from run f001)") {
		t.Fatalf("answers = %+v, want the pass of run %s", s.answers, followID)
	}
	wantInherited(t, rec, rebased)
}

// TestTheCheckGateStillRunsAfterAnInheritedPass: the gate checks the
// repository, not a change, so no earlier pass stands for its command.
func TestTheCheckGateStillRunsAfterAnInheritedPass(t *testing.T) {
	cfg, runs := countTests(t, followUpYAML(t, ""))
	h := followUpHarness(t, cfg, nil, implement("feature"), review("ship", 0))
	mustReady(t, h.first, nil)
	before := runs()
	h.followUpRecipe(t, followID, runID, "Check it.", inlineRecipe("test-and-fix", testAndFixRecipe))
	rec, err := h.run(t, idle, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	wantInherited(t, rec, h.first)
	if n := runs() - before; n != 1 {
		t.Fatalf("the test command ran %d times, want the gate's one", n)
	}
}

func TestServedVerifyRunsAfterARedGate(t *testing.T) {
	h := passedHarness(t)
	s := serve(t, h)
	h.fails(t, "beta")
	h.followUpRecipe(t, followID, runID, "Check it.", inlineRecipe("test-and-fix", testAndFixRecipe))
	rec, err := h.run(t, s.verifies(func(agent.Request) { h.clearFails(t) }), review("ship", 0))
	mustReady(t, rec, err)
	tests := h.testsRun(t)
	if len(tests) != 2 || tests[0].Passed || !tests[1].Passed || tests[1].HeadSHA != h.first.HeadSHA {
		t.Fatalf("tests = %+v, want the gate's failure and the served pass on %s", tests, h.first.HeadSHA)
	}
	if rec.InheritedVerify != nil {
		t.Fatalf("inherited_verify = %+v after a red test gate", rec.InheritedVerify)
	}
}

// TestARedGateDropsTheInheritedPassByItself: the drop is the gate's own and
// needs no record file.
func TestARedGateDropsTheInheritedPassByItself(t *testing.T) {
	h := passedHarness(t)
	s := serve(t, h)
	h.fails(t, "beta")
	h.followUpRecipe(t, followID, runID, "Check it.", inlineRecipe("test-and-fix", testAndFixRecipe))
	rec, err := h.run(t, s.verifies(func(agent.Request) {
		h.clearFails(t)
		if err := os.Remove(filepath.Join(h.deps.StateDir, "verify", "0001.json")); err != nil {
			t.Fatal(err)
		}
	}), review("ship", 0))
	mustReady(t, rec, err)
	if tests := h.testsRun(t); len(tests) != 1 || !tests[0].Passed || rec.InheritedVerify != nil {
		t.Fatalf("tests = %+v, inherited_verify = %+v; want the served pass alone", tests, rec.InheritedVerify)
	}
}

// TestServedVerifyMeasuresFromTheInheritedPass: a new commit is tested, for
// what it changed since the inherited pass.
func TestServedVerifyMeasuresFromTheInheritedPass(t *testing.T) {
	h := passedHarness(t)
	s := serve(t, h)
	h.followUp(t, followID, runID, "Check it.")
	rec, err := h.run(t, s.verifies(func(req agent.Request) {
		shell(t, req, "echo more > more.txt && git add -A && git commit -qm 'Add more'")
	}), review("ship", 0))
	mustReady(t, rec, err)
	tests := h.testsRun(t)
	if len(tests) != 1 || tests[0].Scope != verify.ScopeSince || tests[0].BaseSHA == nil || *tests[0].BaseSHA != h.first.HeadSHA ||
		tests[0].HeadSHA != rec.HeadSHA || rec.HeadSHA == h.first.HeadSHA {
		t.Fatalf("tests = %+v, want one of the new commit since %s", tests, h.first.HeadSHA)
	}
}
