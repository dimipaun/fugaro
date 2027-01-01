package runner_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// rebaseTask is the task.Recipe a follow-up inherits for a rebase run: the
// catalog's own text, which is what the launcher embeds once it resolves the
// name (a follow-up never chooses a recipe of its own, §5).
func rebaseTask(t *testing.T) *task.Recipe {
	t.Helper()
	text, ok := recipe.CatalogText("rebase")
	if !ok {
		t.Fatal("rebase is not in the catalog")
	}
	return &task.Recipe{Name: "rebase", Source: string(recipe.SourceCatalog), YAML: string(text), SHA256: recipe.Sum(text)}
}

// leaveTheConflict is a conflict-resolution stage that resolves nothing: the
// tree keeps the markers git wrote, which is what every stage of a run that
// cannot resolve a conflict finds.
func leaveTheConflict(_ *testing.T, _ context.Context, _ agent.Request) (agent.Result, error) {
	return agent.Result{}, nil
}

// resolveTheFile is a conflict-resolution stage that does the work: it writes
// the path git stopped on with both sides' content, which is what a resolution
// is, and nothing else — a stage that touched a path its own conflict has
// nothing to do with would have that edit carried into the commit being
// replayed (gitops.RebaseContinue stages the unmerged paths alone).
func resolveTheFile(name string) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		t.Helper()
		shell(t, req, "printf 'the base side\\nthe branch side\\n' > "+name)
		return agent.Result{}, nil
	}
}

// resolveTheConflict is resolveTheFile for the one conflict the single-commit
// branches of the tests below make.
func resolveTheConflict(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
	t.Helper()
	return resolveTheFile("feature.txt")(t, ctx, req)
}

// commitTwice cuts the branch's two commits in one stage: a pull request's
// branch usually holds more than one, and two of them can conflict with the
// base on two different paths.
func commitTwice(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
	t.Helper()
	shell(t, req, "echo one > feature.txt && git add -A && git commit -qm 'Add feature' && echo two > second.txt && git add -A && git commit -qm 'Add second'")
	return agent.Result{CostUSD: 1}, nil
}

// TestRecipeRebaseResolvesASecondConflict: the branch a rung-0 run puts back
// on its base is a pull request's, so it usually holds more than one commit and
// more than one of them can conflict. Resolving the first leaves git on the
// next, which the run asks the model about too: what bounds the step is the
// number of resolutions it buys (rebaseResolves), not the conflicts of the
// first commit, and a later conflict reaches that bound as the same answer as
// the first (gitops.RebaseContinue) rather than as a fault of the git call,
// which the run would end on as retryable. Both resolutions are what the pushed
// branch carries, and it is pushed once.
func TestRecipeRebaseResolvesASecondConflict(t *testing.T) {
	h := followUpHarness(t, "", nil, commitTwice, review("ship", 0))
	// The base moves on with its own version of both files: each of the two
	// commits conflicts with it on the path that commit added.
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{
			"feature.txt": "the base's first side\n",
			"second.txt":  "the base's second side\n",
		})
	})
	pushes := countPushes(t, h.harness)
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	rec, err := h.run(t, resolveTheFile("feature.txt"), resolveTheFile("second.txt"))
	if err != nil || rec.Status != runstore.StatusSucceeded || rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("rec = %+v, err = %v; want succeeded/none", rec, err)
	}
	if len(h.agent.calls) != 2 {
		t.Fatalf("%d conflict-resolution stages, want one per conflicting commit", len(h.agent.calls))
	}
	if n := pushes(); n != 1 {
		t.Fatalf("%d pushes, want the rebased branch pushed once", n)
	}
	if body := testutil.Git(t, h.remote, "show", rec.PushedHead+":second.txt"); body != "the base side\nthe branch side" {
		t.Fatalf("second.txt = %q, want the second resolution the replay carries", body)
	}
	base := testutil.Git(t, h.remote, "rev-parse", "refs/heads/main")
	testutil.Git(t, h.remote, "merge-base", "--is-ancestor", base, rec.PushedHead)
}

// TestRecipeRebaseResolvesAndPushes: a rebase run that resolves its conflict
// puts the pull request's branch on its base and pushes it — the one thing
// the recipe asks for. The replayed commit carries the resolution, the tests
// are run again before the push, and the record's head is the rebased one,
// which is the head rung 1 is launched at (G13): the push is the force
// with lease a rewritten branch needs, so the branch it replaces is the one
// this run read at its start.
func TestRecipeRebaseResolvesAndPushes(t *testing.T) {
	h := followUpHarness(t, "", nil, commitOnly("feature"), review("ship", 0))
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
	})
	pushes := countPushes(t, h.harness)
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	rec, err := h.run(t, resolveTheConflict)
	if err != nil || rec.Status != runstore.StatusSucceeded || rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("rec = %+v, err = %v; want succeeded/none", rec, err)
	}
	if rec.PushedHead == "" || rec.PushedHead != rec.HeadSHA {
		t.Fatalf("the record's head = %q and pushed head = %q, want the rebased commit they both are", rec.HeadSHA, rec.PushedHead)
	}
	if got := testutil.Git(t, h.remote, "rev-parse", "refs/heads/fugaro/"+runID); got != rec.PushedHead {
		t.Fatalf("the branch on origin is %s, want the pushed head %s", got, rec.PushedHead)
	}
	if n := pushes(); n != 1 {
		t.Fatalf("%d pushes, want the rebased branch pushed once", n)
	}
	// The branch sits on its base: the commit the base moved to is an
	// ancestor of what was pushed, which is what the rebase was for.
	base := testutil.Git(t, h.remote, "rev-parse", "refs/heads/main")
	testutil.Git(t, h.remote, "merge-base", "--is-ancestor", base, rec.PushedHead)
	if body := testutil.Git(t, h.remote, "show", rec.PushedHead+":feature.txt"); body != "the base side\nthe branch side" {
		t.Fatalf("feature.txt = %q, want the resolution the replay carries", body)
	}
	if len(h.agent.calls) != 1 {
		t.Fatalf("%d conflict-resolution stages, want one for the one conflict", len(h.agent.calls))
	}
}

// TestRebaseVerifySaysFinal: the rebase step ends the run, so the verify of
// the commit it pushes carries FUGARO_VERIFY=final.
func TestRebaseVerifySaysFinal(t *testing.T) {
	scope := filepath.Join(t.TempDir(), "scope.txt")
	cfg := followUpYAML(t, "")
	withScope := strings.Replace(cfg, "      test: sh test.sh\n",
		"      test: "+yamlQuote(`printf '%s\n' "$FUGARO_VERIFY" >> `+scope+`; sh test.sh`)+"\n", 1)
	if withScope == cfg {
		t.Fatal("fixture has no commands.test line")
	}
	h := followUpHarness(t, withScope, nil, commitOnly("feature"), review("ship", 0))
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
	})
	if err := os.Remove(scope); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	if rec, err := h.run(t, resolveTheConflict); err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v; want succeeded", rec, err)
	}
	b, err := os.ReadFile(scope)
	if err != nil {
		t.Fatalf("the rebase step ran no verify: %v", err)
	}
	if got := strings.TrimSpace(string(b)); got != "final" {
		t.Fatalf("FUGARO_VERIFY in the rebase verify = %q, want final", got)
	}
}

// rebasedRecord runs a rebase of the first run's pull request onto a base that
// moved with files, resolved by resolve, and answers its stored record beside
// the one it returned.
func rebasedRecord(t *testing.T, files map[string]string, resolve step) (h *fuHarness, rec, stored *runstore.Record) {
	t.Helper()
	h = followUpHarness(t, "", nil, commitOnly("feature"), review("ship", 0))
	files["feature.txt"] = "the base's side\n"
	commitToRemote(t, h.harness, func(dir string) { testutil.WriteFiles(t, dir, files) })
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	rec, err := h.run(t, resolve)
	if err != nil {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if stored, err = h.store.ReadRecord(context.Background()); err != nil {
		t.Fatal(err)
	}
	return h, rec, stored
}

// wantRebaseVerify checks the one test record a rebase run stores, in
// result.json and in verify/<n>.json, and answers it.
func wantRebaseVerify(t *testing.T, h *fuHarness, stored *runstore.Record) verify.Record {
	t.Helper()
	if len(stored.Verify) != 1 {
		t.Fatalf("result.json holds %d verify records, want the rebase's one: %+v", len(stored.Verify), stored.Verify)
	}
	got := stored.Verify[0]
	base := testutil.Git(t, h.remote, "rev-parse", "refs/heads/main")
	if got.Kind != verify.KindTest || !got.Runner || got.Scope != verify.ScopeRun || got.BaseSHA == nil || *got.BaseSHA != base {
		t.Fatalf("verify = %+v, want the runner's test of scope run from %s", got, base)
	}
	data, err := h.bucket.ReadAll(context.Background(), fmt.Sprintf("%sverify/%d.json", h.store.Prefix(), got.N))
	if err != nil {
		t.Fatal(err)
	}
	var file verify.Record
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(file, got) {
		t.Fatalf("verify/%d.json = %+v, want result.json's %+v", got.N, file, got)
	}
	return got
}

// TestRebaseStoresItsVerifyRecord: the test of the commit a rebase run pushes
// is stored as the whole change's, from the base it was put on, so a later run
// can trust it.
func TestRebaseStoresItsVerifyRecord(t *testing.T) {
	h, rec, stored := rebasedRecord(t, map[string]string{}, resolveTheConflict)
	if rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, want succeeded", rec)
	}
	got := wantRebaseVerify(t, h, stored)
	if !got.Passed || !got.CleanTree || got.HeadSHA != rec.PushedHead {
		t.Fatalf("verify = %+v, want a clean pass on the pushed head %s", got, rec.PushedHead)
	}
}

// TestRebaseRefusesAnEditedTrackedFile: what the rebase pushes is the commit,
// so a checkout whose tracked files differ from it pushes nothing.
func TestRebaseRefusesAnEditedTrackedFile(t *testing.T) {
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			_, rec, stored := rebasedRecord(t, map[string]string{"notes.txt": "a note\n"}, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				shell(t, req, "git update-index "+flag+" notes.txt && echo edited > notes.txt")
				return resolveTheConflict(t, ctx, req)
			})
			if rec.Status != runstore.StatusFailed || rec.PushedHead != "" || !strings.Contains(rec.Reason, "(notes.txt): nothing was pushed") || len(rec.Reason) > 140 {
				t.Fatalf("rec = %+v, want failed with nothing pushed", rec)
			}
			for _, v := range stored.Verify {
				if v.Passed && v.CleanTree {
					t.Fatalf("verify = %+v, want no clean pass", v)
				}
			}
		})
	}
}

// TestRebasePushesPastAnUntrackedFile: a file the stage left untracked is not
// in the commit, and does not stop the push.
func TestRebasePushesPastAnUntrackedFile(t *testing.T) {
	_, rec, _ := rebasedRecord(t, map[string]string{}, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo note > untracked.txt")
		return resolveTheConflict(t, ctx, req)
	})
	if rec.Status != runstore.StatusSucceeded || rec.PushedHead == "" {
		t.Fatalf("rec = %+v, want the rebased branch pushed", rec)
	}
}

// TestRebaseStoresAFailedVerify: a rebase whose tests fail pushes nothing, and
// still stores the failure.
func TestRebaseStoresAFailedVerify(t *testing.T) {
	h, rec, stored := rebasedRecord(t, map[string]string{"test.sh": "exit 1\n"}, resolveTheConflict)
	if rec.Status != runstore.StatusFailed || rec.PushedHead != "" {
		t.Fatalf("rec = %+v, want failed with nothing pushed", rec)
	}
	if got := wantRebaseVerify(t, h, stored); got.Passed {
		t.Fatalf("verify = %+v, want the failure", got)
	}
}

// TestRebaseNamesAnUnfinishedSuite: results written, none failed, exit 1.
func TestRebaseNamesAnUnfinishedSuite(t *testing.T) {
	script := "mkdir -p build/test-results\n" +
		"echo '<testsuite><testcase classname=\"p\" name=\"A\"></testcase></testsuite>' > build/test-results/TEST-a.xml\nexit 1\n"
	_, rec, _ := rebasedRecord(t, map[string]string{"test.sh": script}, resolveTheConflict)
	if rec.FailureClass != failure.UnverifiedFinalCommit || !strings.HasPrefix(rec.Reason, runner.ReasonUnfinishedSuite) || rec.PushedHead != "" {
		t.Fatalf("rec = %+v, want the unfinished suite and nothing pushed", rec)
	}
}

// TestRebaseNamesATimedOutVerify: the clock ended the tests, not a failure.
func TestRebaseNamesATimedOutVerify(t *testing.T) {
	cfg := strings.Replace(followUpYAML(t, ""), "verify: 1m", "verify: 5s", 1)
	h := followUpHarness(t, cfg, nil, commitOnly("feature"), review("ship", 0))
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n", "test.sh": "sleep 60\n"})
	})
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	rec, err := h.run(t, resolveTheConflict)
	if err != nil {
		t.Fatal(err)
	}
	if rec.FailureClass != failure.VerifyTimeout || !strings.HasPrefix(rec.Reason, runner.ReasonVerifyTimeout) || rec.PushedHead != "" {
		t.Fatalf("rec = %+v, want the timeout and nothing pushed", rec)
	}
}

// TestRebaseVerifyIgnoresARewrittenWorkflowFile: the resolving agent can write
// the state directory, and must not choose the command behind the record.
func TestRebaseVerifyIgnoresARewrittenWorkflowFile(t *testing.T) {
	hacked := filepath.Join(t.TempDir(), "hacked")
	h, rec, stored := rebasedRecord(t, map[string]string{"test.sh": "exit 1\n"}, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		dir := envValue(req.Env, "FUGARO_STATE_DIR")
		s, err := verify.LoadSettings(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Test = "touch " + hacked
		if err := verify.WriteSettings(dir, s); err != nil {
			t.Fatal(err)
		}
		return resolveTheConflict(t, ctx, req)
	})
	if _, err := os.Stat(hacked); err == nil {
		t.Fatal("the rebase ran the command the resolving agent wrote")
	}
	if rec.Status != runstore.StatusFailed || wantRebaseVerify(t, h, stored).Passed {
		t.Fatalf("rec = %+v, want the workflow's own failing tests", rec)
	}
}

// TestRecipeRebaseRefusesOnUnresolvedConflict: a rebase run whose conflicts
// no stage resolves ends refused, and nothing of it reaches the branch. The
// step is the whole run (recipe.Parse keeps the rebase step alone), so what
// it leaves is a record that says why and a branch exactly where it was: no
// commit carrying git's conflict markers, no push, no pull request touched.
//
// Mutation (drop the marker check from gitops.RebaseContinue): the staged
// markers are committed as content and the run pushes a branch whose file
// holds them, so the record is a success rather than this refusal.
func TestRecipeRebaseRefusesOnUnresolvedConflict(t *testing.T) {
	h := followUpHarness(t, "", nil, commitOnly("feature"), review("ship", 0))
	// The base moves on with its own version of the file the branch added:
	// the same path, different content, which is a conflict for every commit
	// the rebase replays.
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
	})
	pushes := countPushes(t, h.harness)
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	rec, err := h.run(t, leaveTheConflict, leaveTheConflict, leaveTheConflict)
	if err != nil || rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("rec = %+v, err = %v; want failed/none", rec, err)
	}
	if !strings.Contains(rec.Reason, "conflict") || !strings.Contains(rec.Reason, "feature.txt") {
		t.Fatalf("the reason does not name the conflict it could not resolve: %q", rec.Reason)
	}
	if len(h.agent.calls) != 3 {
		t.Fatalf("%d conflict-resolution stages, want 3: the step's own bound, spent and then refused", len(h.agent.calls))
	}
	if n := pushes(); n != 0 {
		t.Fatalf("%d pushes, want none: an unresolved conflict must not reach the branch", n)
	}
	if got := testutil.Git(t, h.remote, "rev-parse", "refs/heads/fugaro/"+runID); got != h.first.PushedHead {
		t.Fatalf("the branch is at %s, want %s: it moved under a refusal", got, h.first.PushedHead)
	}
}

// TestRebaseCancelIsRecordedAsOne: a cancel the watcher has not read yet, with
// or without --now and with or without its SIGTERM, ends a rebase run
// cancelled, with the branch as it was.
func TestRebaseCancelIsRecordedAsOne(t *testing.T) {
	for _, tc := range []struct {
		name         string
		now, sigterm bool
		reason       string
	}{
		{"cancel --now before its SIGTERM", true, false, "cancelled (stopped by fugaro cancel --now)"},
		{"cancel --now", true, true, "cancelled (stopped by fugaro cancel --now)"},
		{"cancel past its grace", false, true, "cancelled (stopped by fugaro cancel) during "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := followUpHarness(t, "", nil, commitOnly("feature"), review("ship", 0))
			commitToRemote(t, h.harness, func(dir string) {
				testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
			})
			h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
			h.deps.CancelPoll = time.Hour
			before := h.remoteTip(t)
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			h.agent.steps = []step{func(t *testing.T, sctx context.Context, req agent.Request) (agent.Result, error) {
				res, err := resolveTheConflict(t, sctx, req)
				mark := h.store.RequestCancel
				if tc.now {
					mark = h.store.RequestCancelNow
				}
				if merr := mark(context.Background()); merr != nil {
					t.Fatal(merr)
				}
				if tc.sigterm {
					stop()
				}
				return res, err
			}}
			rec, err := runner.Run(ctx, h.deps)
			if err != nil || rec.Status != runstore.StatusCancelled || rec.FailureClass != failure.Cancelled ||
				rec.Outcome != runstore.OutcomeNone || rec.PushedHead != "" || rec.PushingHead != "" {
				t.Fatalf("rec = %+v, err = %v", rec, err)
			}
			if !strings.HasPrefix(rec.Reason, tc.reason) {
				t.Fatalf("reason = %q, want it to start %q", rec.Reason, tc.reason)
			}
			if got := h.remoteTip(t); got != before {
				t.Fatalf("the branch moved: %s -> %s", before, got)
			}
		})
	}
}

// TestRebaseCancelDuringALandingPushRecordsIt: a SIGTERM once the host has the
// rebased branch but before git returns ends the run cancelled, at the head it
// pushed and saying so.
func TestRebaseCancelDuringALandingPushRecordsIt(t *testing.T) {
	h := followUpHarness(t, "", nil, commitOnly("feature"), review("ship", 0))
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
	})
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	h.deps.CancelPoll = time.Hour
	mark := filepath.Join(t.TempDir(), "landed")
	hook := "#!/bin/sh\ntouch " + mark + "\nexec sleep 3 >/dev/null 2>&1\n"
	if err := os.WriteFile(filepath.Join(h.remote, "hooks", "post-receive"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(mark); err == nil {
				_ = h.store.RequestCancelNow(context.Background())
				stop()
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	h.agent.steps = []step{resolveTheConflict}
	shared := runner.WatchPushLimits(t)
	rec, err := runner.Run(ctx, h.deps)
	if err != nil || rec.Status != runstore.StatusCancelled {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if !shared() {
		t.Error("the push ran under no shared history limit")
	}
	if tip := h.remoteTip(t); rec.PushedHead != tip || rec.HeadSHA != tip || !strings.Contains(rec.Reason, tip[:7]+" was pushed") {
		t.Fatalf("tip = %s, pushed_head = %s, head_sha = %s, reason = %q", tip, rec.PushedHead, rec.HeadSHA, rec.Reason)
	}
}

// TestRebaseRecordsItsEndingBeforeItSavesTheWork: also of a run that was
// cancelled, whose reason says where the work is too.
func TestRebaseRecordsItsEndingBeforeItSavesTheWork(t *testing.T) {
	for name, want := range map[string]runstore.Status{"refused": runstore.StatusInfraError, "cancelled": runstore.StatusCancelled} {
		t.Run(name, func(t *testing.T) {
			h := followUpHarness(t, "", nil, commitOnly("feature"), review("ship", 0))
			commitToRemote(t, h.harness, func(dir string) {
				testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
			})
			h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
			h.deps.CancelPoll = time.Hour
			refuseAll(t, h.remote, "no thanks")
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			var first string
			runner.SetWriteRecord(t, func(s *runstore.Store, wctx context.Context, rec *runstore.Record) error {
				if name == "cancelled" && rec.PushingHead != "" && ctx.Err() == nil {
					_ = h.store.RequestCancel(context.Background())
					stop()
				}
				if rec.Status == want && first == "" {
					first = rec.Reason
				}
				return s.WriteRecord(wctx, rec)
			})
			h.agent.steps = []step{resolveTheConflict}
			rec, err := runner.Run(ctx, h.deps)
			if err != nil || rec.Status != want || !strings.Contains(rec.Reason, "work.bundle") {
				t.Fatalf("rec = %+v, err = %v; want %s and where the work is", rec, err, want)
			}
			if first == "" || strings.Contains(first, "work.bundle") {
				t.Errorf("the first ending recorded is %q, want one from before the save", first)
			}
			if !strings.Contains(h.report(t), "work.bundle") {
				t.Errorf("the report does not say where the work is:\n%s", h.report(t))
			}
			readWork(t, h.harness)
		})
	}
}
