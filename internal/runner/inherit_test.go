package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

const follow3ID = "20260927-110000-f003"

// passedHarness is a first run that ended ready on its own whole test, with a
// lint that a lint gate has to fix.
func passedHarness(t *testing.T) *fuHarness {
	t.Helper()
	cfg := strings.Replace(followUpYAML(t, ""), "      rerun_failed:\n",
		"      lint: test -f fixed\n      fix: touch fixed\n      rerun_failed:\n", 1)
	h := followUpHarness(t, cfg, nil, implement("feature"), review("ship", 0))
	mustReady(t, h.first, nil)
	return h
}

func inlineRecipe(name, text string) *task.Recipe {
	return &task.Recipe{Name: name, Source: string(recipe.SourceProject), SHA256: recipe.Sum([]byte(text)), YAML: text}
}

// testsRun is the test records the harness's last run left.
func (h *fuHarness) testsRun(t *testing.T) []verify.Record {
	t.Helper()
	all, err := verify.Records(h.deps.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	var tests []verify.Record
	for _, r := range all {
		if r.Kind == verify.KindTest {
			tests = append(tests, r)
		}
	}
	return tests
}

func wantInherited(t *testing.T, rec *runstore.Record, from *runstore.Record) {
	t.Helper()
	pass := from.Verify[len(from.Verify)-1]
	iv := rec.InheritedVerify
	if iv == nil || iv.RunID != from.RunID || iv.N != pass.N || iv.HeadSHA != from.HeadSHA || iv.Tests != pass.Tests ||
		iv.Selected != 0 || iv.Total != 0 {
		t.Fatalf("inherited_verify = %+v, want verify #%d of run %s on %s", iv, pass.N, from.RunID, from.HeadSHA)
	}
}

func TestAFollowUpInheritsAPassedTest(t *testing.T) {
	h := passedHarness(t)
	h.followUp(t, followID, runID, "Check it.")
	rec, err := h.run(t, idle, review("ship", 0))
	mustReady(t, rec, err)
	if tests := h.testsRun(t); len(tests) != 0 {
		t.Fatalf("the suite ran on a commit the run before passed: %+v", tests)
	}
	wantInherited(t, rec, h.first)
	if rec.FinalVerifyReused != 0 || len(rec.Verify) != 0 {
		t.Fatalf("final_verify_reused = %d, verify = %+v: an inherited record is none of this run's", rec.FinalVerifyReused, rec.Verify)
	}
	stored, err := h.store.ReadRecord(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantInherited(t, stored, h.first)
}

// TestAnInheritedPassIsABase: a test on a new commit measures from the inherited
// pass, and the two stand for the run's last verify.
func TestAnInheritedPassIsABase(t *testing.T) {
	h := passedHarness(t)
	h.followUpRecipe(t, followID, runID, "Check it.", inlineRecipe("lint-fix", lintFixRecipe))
	rec, err := h.run(t, idle, review("ship", 0))
	mustReady(t, rec, err)
	tests := h.testsRun(t)
	if len(tests) != 1 || tests[0].Scope != verify.ScopeSince || tests[0].BaseSHA == nil || *tests[0].BaseSHA != h.first.HeadSHA {
		t.Fatalf("tests = %+v, want the one since %s", tests, h.first.HeadSHA)
	}
	if rec.FinalVerifyReused != tests[0].N {
		t.Fatalf("final_verify_reused = %d, want this run's own #%d", rec.FinalVerifyReused, tests[0].N)
	}
	wantInherited(t, rec, h.first)
}

// TestAChainAcrossTwoRunsIsInherited: the middle run tested only its own change,
// so its pass stands with the first run's behind it.
func TestAChainAcrossTwoRunsIsInherited(t *testing.T) {
	h := passedHarness(t)
	h.followUpRecipe(t, followID, runID, "Check it.", inlineRecipe("lint-fix", lintFixRecipe))
	middle, err := h.run(t, idle, review("ship", 0))
	mustReady(t, middle, err)
	h.followUp(t, follow2ID, followID, "Check it.")
	rec, err := h.run(t, idle, review("ship", 0))
	mustReady(t, rec, err)
	if tests := h.testsRun(t); len(tests) != 0 {
		t.Fatalf("the suite ran: %+v", tests)
	}
	wantInherited(t, rec, middle)
}

func TestAnInheritedOnlyRunIsWalkedPast(t *testing.T) {
	h := passedHarness(t)
	for _, run := range [][2]string{{followID, runID}, {follow2ID, followID}, {follow3ID, follow2ID}} {
		h.followUp(t, run[0], run[1], "Check it.")
		rec, err := h.run(t, idle, review("ship", 0))
		mustReady(t, rec, err)
		if tests := h.testsRun(t); len(tests) != 0 {
			t.Fatalf("the suite ran in %s: %+v", run[0], tests)
		}
		wantInherited(t, rec, h.first)
	}
}

// TestAFailedRunThatPushedNothingIsNotSkipped: a rebase run fails the tests of
// the commit the first run passed and pushes nothing, so a follow-up still names
// the first run and its task does not say that run is the newest.
func TestAFailedRunThatPushedNothingIsNotSkipped(t *testing.T) {
	h := passedHarness(t)
	h.fails(t, "beta")
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	failed, err := h.run(t)
	if err != nil || failed.PushedHead != "" || len(failed.Verify) != 1 || failed.Verify[0].Passed || failed.Verify[0].HeadSHA != h.first.HeadSHA {
		t.Fatalf("rebase = %+v, err = %v, want a failed test of %s and no push", failed, err, h.first.HeadSHA)
	}
	notNewest := func(s *task.Spec) { s.PreviousRunNewest = false }
	h.followUpRecipe(t, follow2ID, runID, "Check it.", nil, notNewest)
	rec, err := h.run(t, idle, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeDraft || rec.InheritedVerify != nil || len(h.testsRun(t)) == 0 {
		t.Fatalf("rec = %+v, err = %v, want a draft on its own failed test", rec, err)
	}
}

// TestARedGateDropsTheInheritedPass: the gate's failure is in no record
// readiness reads, so what it contradicts must go.
func TestARedGateDropsTheInheritedPass(t *testing.T) {
	for name, tc := range map[string]struct {
		clear bool
		tests int
	}{
		"fixed since":   {true, 2},
		"still failing": {false, 3},
	} {
		t.Run(name, func(t *testing.T) {
			h := passedHarness(t)
			h.fails(t, "beta")
			h.followUpRecipe(t, followID, runID, "Check it.", inlineRecipe("test-and-fix", testAndFixRecipe))
			rec, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				if tc.clear {
					h.clearFails(t)
				}
				return agent.Result{CostUSD: 1}, nil
			}, review("ship", 0))
			tests := h.testsRun(t)
			if len(tests) != tc.tests {
				t.Fatalf("tests = %+v, want %d", tests, tc.tests)
			}
			// The gate tests the whole change: the inherited pass is no base for it.
			if base := testutil.Git(t, h.remote, "rev-parse", "refs/heads/main"); tests[0].BaseSHA == nil || *tests[0].BaseSHA != base {
				t.Fatalf("the gate's test = %+v, want it from the frozen base %s", tests[0], base)
			}
			if rec.InheritedVerify != nil {
				t.Fatalf("inherited_verify = %+v after a red test gate", rec.InheritedVerify)
			}
			if tc.clear {
				mustReady(t, rec, err)
			} else if err != nil || rec.Outcome != runstore.OutcomeDraft {
				t.Fatalf("rec = %+v, err = %v, want a draft", rec, err)
			}
		})
	}
}

// TestAnAgentsFailedTestDropsTheInheritedPass: a test the agent ran in its own
// process is in no record readiness reads, so what it contradicts must go. The
// run's last verify then decides.
func TestAnAgentsFailedTestDropsTheInheritedPass(t *testing.T) {
	for name, tc := range map[string]struct {
		fixed, dirty bool
		older        bool // the failure is on the first commit of a two-run chain
		spent        bool // no time is left for a last verify
		tests        int
	}{
		"still failing": {tests: 3},
		"fixed since":   {fixed: true, tests: 2},
		"a dirty tree":  {fixed: true, dirty: true, tests: 2},
		"an older link": {fixed: true, older: true, tests: 2},
		"no time left":  {fixed: true, spent: true, tests: 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := passedHarness(t)
			id, previous := followID, runID
			if tc.older {
				h.followUpRecipe(t, followID, runID, "Check it.", inlineRecipe("lint-fix", lintFixRecipe))
				middle, err := h.run(t, idle, review("ship", 0))
				mustReady(t, middle, err)
				id, previous = follow2ID, followID
			}
			var handle *runner.RunHandle
			runner.OnRun(t, func(rh *runner.RunHandle) { handle = rh })
			h.fails(t, "beta")
			h.followUp(t, id, previous, "Check it.")
			rec, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				scratch := filepath.Join(req.Dir, "scratch.txt")
				if tc.dirty {
					if err := os.WriteFile(scratch, []byte("x\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if tc.older {
					shell(t, req, "git checkout -q --detach "+h.first.HeadSHA)
				}
				verifyTest(t, ctx, req)
				if tc.older {
					shell(t, req, "git checkout -q -")
				}
				if tc.dirty {
					if err := os.Remove(scratch); err != nil {
						t.Fatal(err)
					}
				}
				if tc.fixed {
					h.clearFails(t)
				}
				return agent.Result{CostUSD: 1}, nil
			}, then(review("ship", 0), func(*testing.T, agent.Request) {
				if tc.spent {
					handle.SpendBudget()
				}
			}))
			tests := h.testsRun(t)
			if len(tests) != tc.tests || tests[0].Passed || tests[0].CleanTree == tc.dirty || tests[0].HeadSHA != h.first.HeadSHA {
				t.Fatalf("tests = %+v, want %d, the first failed on %s", tests, tc.tests, h.first.HeadSHA)
			}
			if rec.InheritedVerify != nil {
				t.Fatalf("inherited_verify = %+v after a failed test of its commit", rec.InheritedVerify)
			}
			if tc.fixed && !tc.spent {
				mustReady(t, rec, err)
			} else if err != nil || rec.Outcome != runstore.OutcomeDraft {
				t.Fatalf("rec = %+v, err = %v, want a draft", rec, err)
			}
		})
	}
}

// TestAnInheritedPassVerifiesTheChangeSetMember: the settle step reads the
// member's verified mark, and the commit is as tested as a run's own.
func TestAnInheritedPassVerifiesTheChangeSetMember(t *testing.T) {
	h := passedHarness(t)
	h.followUpRecipe(t, followID, runID, "Check it.", nil, func(s *task.Spec) { s.ChangeSet = changeSetFor(runID) })
	rec, err := h.run(t, idle, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	wantInherited(t, rec, h.first)
	m, err := runstore.Open(h.bucket, repoSlug, runID).ReadChangeSetMember(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Verdict != runstore.VerdictShip || m.HeadSHA != h.first.HeadSHA || !m.Verified {
		t.Fatalf("member = %+v, want the inherited commit shipped and verified", m)
	}
}
