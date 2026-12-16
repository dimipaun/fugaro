package runner_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// fillWarm fills the test cache and counts its own runs in $HOME/warm.log.
const fillWarm = `echo run >> "$HOME/warm.log"; mkdir -p "$HOME/.fugaro-test-cache"; echo deps > "$HOME/.fugaro-test-cache/pkg.tgz"`

// warmYAML is cacheYAML's entry with the warm command (single-quoted in the file).
func warmYAML(t *testing.T, warm string) string {
	t.Helper()
	out := strings.Replace(cacheYAML, `paths: ["~/.fugaro-test-cache"] }`, `paths: ["~/.fugaro-test-cache"], warm: '`+warm+`' }`, 1)
	if out == cacheYAML {
		t.Fatal("cacheYAML has no entry to warm")
	}
	return out
}

type warmFixture struct {
	h    *harness
	logs *bytes.Buffer
	clk  *testClock
	home string
}

func newWarmFixture(t *testing.T, yaml string) *warmFixture {
	t.Helper()
	return newWarmFixtureFor(t, yaml, nil)
}

func newWarmFixtureFor(t *testing.T, yaml string, spec *task.Spec) *warmFixture {
	t.Helper()
	h := newHarnessFiles(t, yaml, spec, map[string]string{".gitignore": "build/\nignored.txt\n"})
	withBucket(h)
	h.deps.BaseImage = "base@sha256:abc"
	f := &warmFixture{h: h, logs: &bytes.Buffer{}, clk: newClock(), home: envValue(h.deps.Env, "HOME")}
	h.deps.Now = f.clk.Now
	h.deps.Log = slog.New(slog.NewTextHandler(f.logs, nil))
	return f
}

func (f *warmFixture) runs(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.home, "warm.log"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "run\n")
}

func (f *warmFixture) archives(t *testing.T) []string {
	t.Helper()
	var keys []string
	it := f.h.bucket.List(&blob.ListOptions{Prefix: "cache/"})
	for obj, err := it.Next(context.Background()); err == nil; obj, err = it.Next(context.Background()) {
		keys = append(keys, obj.Key)
	}
	return keys
}

func (f *warmFixture) startObject(t *testing.T) string {
	t.Helper()
	return cacheObjectAt(t, "", "base@sha256:abc", f.h.files["README.md"], f.clk.Now())
}

func (f *warmFixture) exists(t *testing.T, key string) bool {
	t.Helper()
	ok, err := f.h.deps.Bucket.Exists(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// TestWarmSeedsAMiss: a miss runs the warm before the first stage, and its
// archive exists, under the start key, by the time the agent starts.
//
// Mutation (run, restore): drop the r.warmCaches call in bootstrap; the warm
// never runs and this test fails.
func TestWarmSeedsAMiss(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm))
	var seen bool
	first := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		seen = f.exists(t, f.startObject(t)) && f.runs(t) == 1
		return implement("feature")(t, ctx, req)
	}
	if _, err := f.h.run(t, first, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatalf("no archive under the start key, or no single warm run, before the first stage:\n%s", f.logs)
	}
	if !strings.Contains(f.logs.String(), "cache written after warm") {
		t.Fatalf("no write line:\n%s", f.logs)
	}
}

// TestWarmEntryNotWrittenAtEnd: an entry with a warm is written only by its
// eager save, even when the agent changed the key file.
//
// Mutation (run, restore): drop the `s.entry.Warm != ""` skip in writeback;
// the end of the run writes a second archive and this test fails.
func TestWarmEntryNotWrittenAtEnd(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm))
	if _, err := f.h.run(t, fillCache(f.h, "a new lockfile\n"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got := f.archives(t); len(got) != 1 || got[0] != f.startObject(t) {
		t.Fatalf("archives = %v, want only %s", got, f.startObject(t))
	}
}

// TestWarmSkippedOnAHit: an exact hit runs no warm and writes nothing.
//
// Mutation (run, restore): drop the `s.missed` condition in warmCaches; the
// second run warms again and this test fails.
func TestWarmSkippedOnAHit(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm))
	if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	secondRun(t, f.h)
	if _, err := f.h.run(t, implement("again"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if n := f.runs(t); n != 1 {
		t.Fatalf("warm ran %d times over a miss and a hit, want 1", n)
	}
}

// TestWarmSkippedOnARestoreError: a restore that failed on anything but
// not-found warms and writes nothing, since the archive may exist.
//
// Mutation (run, restore): set `missed` on the restore-error arm in
// restoreCaches; the warm runs and this test fails.
func TestWarmSkippedOnARestoreError(t *testing.T) {
	runner.SetRestoreCache(t, func(context.Context, *cache.Store, string, []cache.Root) (bool, error) {
		return false, os.ErrPermission
	})
	f := newWarmFixture(t, warmYAML(t, fillWarm))
	if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if n := f.runs(t); n != 0 || len(f.archives(t)) != 0 {
		t.Fatalf("warm ran %d times, archives %v, want neither after a restore error", n, f.archives(t))
	}
}

// TestWarmRunsAfterAFallback: a fallback restore is still a miss, so the warm
// runs on top of it and seeds the start key.
func TestWarmRunsAfterAFallback(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm))
	f.h.deps.CacheRoot = "cache2/"
	e := cacheEntry(t, warmYAML(t, fillWarm))
	period := cache.Period(e.RolloverOrDefault(), f.clk.Now())
	id := cache.EntryOf(e, "base@sha256:abc", runner.ToolchainHash(config.Image{}), period)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "old.tgz"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := &cache.Store{Bucket: f.h.deps.Bucket, Slug: repoSlug, Workflow: "app", Root: "cache2/", Entry: id}
	if _, err := old.Save(context.Background(), "oldkey", []string{src}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if n := f.runs(t); n != 1 {
		t.Fatalf("warm ran %d times after a fallback, want 1:\n%s", n, f.logs)
	}
	if !strings.Contains(f.logs.String(), "cache restored from fallback") || !f.exists(t, cacheObjectAt(t, "cache2/", "base@sha256:abc", f.h.files["README.md"], f.clk.Now())) {
		t.Fatalf("no fallback, or no archive under the start key:\n%s", f.logs)
	}
}

// TestWarmFailureWritesNothing: a failing warm warns, writes nothing and the
// run carries on.
//
// Mutation (run, restore): save even when the exit code is not 0; an archive
// appears and this test fails.
func TestWarmFailureWritesNothing(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm+`; exit 3`))
	rec, err := f.h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v: a failing warm must not fail the run", rec, err)
	}
	if got := f.archives(t); len(got) != 0 {
		t.Fatalf("a failed warm wrote %v", got)
	}
	if !strings.Contains(f.logs.String(), "cache warm failed") || !strings.Contains(f.logs.String(), "exit_code=3") {
		t.Fatalf("no warning with the exit code:\n%s", f.logs)
	}
}

// TestWarmOutputIsRedacted: the tail a failed warm logs passes the redactor.
//
// Mutation (run, restore): write the warm's output to the tail without
// agent.NewRedactor; the secret's value reaches the log and this test fails.
func TestWarmOutputIsRedacted(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, `echo "the secret is $FIXTURE_FAILS_FILE"; exit 1`))
	if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.logs.String(), "the secret is") {
		t.Fatalf("the warm's output is not in the warning:\n%s", f.logs)
	}
	if strings.Contains(f.logs.String(), f.h.failsFile) {
		t.Fatalf("the secret's value is in the log:\n%s", f.logs)
	}
}

// treeAtStart records, from inside the first stage, what the checkout looked
// like when the agent got it.
type treeAtStart struct {
	test, junk, ignored string
	junkErr, ignoredErr error
	gone                map[string]error
	branch              string
}

func (s *treeAtStart) step(next step) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		data, _ := os.ReadFile(filepath.Join(req.Dir, "test.sh"))
		s.test = string(data)
		_, s.junkErr = os.Stat(filepath.Join(req.Dir, "junk.txt"))
		_, s.ignoredErr = os.Stat(filepath.Join(req.Dir, "ignored.txt"))
		cmd := exec.Command("git", "symbolic-ref", "--short", "HEAD")
		cmd.Dir = req.Dir
		out, _ := cmd.Output()
		s.branch = strings.TrimSpace(string(out))
		s.gone = map[string]error{}
		for _, n := range []string{"staged.txt", "late.txt", "c.txt"} {
			_, s.gone[n] = os.Stat(filepath.Join(req.Dir, n))
		}
		return next(t, ctx, req)
	}
}

// TestWarmRevertsTrackedChanges: tracked files a warm changed go back to HEAD.
//
// Mutation (run, restore): drop the checkout of the tracked paths in
// undoWarmChanges; test.sh reaches the agent changed and this test fails.
func TestWarmRevertsTrackedChanges(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm+`; echo changed >> test.sh`))
	var s treeAtStart
	if _, err := f.h.run(t, s.step(implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if s.test != f.h.files["test.sh"] {
		t.Fatalf("test.sh reached the agent as %q, want HEAD's", s.test)
	}
	if !strings.Contains(f.logs.String(), "tracked=1") {
		t.Fatalf("no warning with the counts:\n%s", f.logs)
	}
}

// TestWarmRemovesNewUnignoredFiles: an untracked, un-ignored path a warm
// created is removed; an ignored one stays.
//
// Mutation (run, restore): drop the RemoveAll loop in undoWarmChanges; junk.txt
// reaches the agent and this test fails.
func TestWarmRemovesNewUnignoredFiles(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm+`; echo x > junk.txt; echo y > ignored.txt`))
	var s treeAtStart
	if _, err := f.h.run(t, s.step(implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !os.IsNotExist(s.junkErr) {
		t.Fatalf("junk.txt reached the agent: %v", s.junkErr)
	}
	if s.ignoredErr != nil {
		t.Fatalf("the ignored file did not stay: %v", s.ignoredErr)
	}
	if !strings.Contains(f.logs.String(), "untracked=1") {
		t.Fatalf("no warning with the counts:\n%s", f.logs)
	}
}

// warmLeavesNothing runs a warm and fails when the agent sees any of gone, or
// the tracked test.sh changed.
func warmLeavesNothing(t *testing.T, warm string, gone ...string) {
	t.Helper()
	f := newWarmFixture(t, warmYAML(t, fillWarm+"; "+warm))
	var s treeAtStart
	if _, err := f.h.run(t, s.step(implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	for _, n := range gone {
		if !os.IsNotExist(s.gone[n]) {
			t.Errorf("%s reached the agent: %v", n, s.gone[n])
		}
	}
	if s.test != f.h.files["test.sh"] {
		t.Errorf("test.sh reached the agent as %q", s.test)
	}
	if s.branch != "fugaro/"+runID {
		t.Errorf("the agent starts on branch %q", s.branch)
	}
	if strings.Contains(f.logs.String(), "may have left changes") {
		t.Errorf("the undo failed:\n%s", f.logs)
	}
}

// TestWarmUndoesStagedFiles: a new file the warm staged, beside a tracked
// change, is gone too, and the revert of the tracked file still happens.
//
// Mutation (run, restore): drop the `reset` in undoWarmChanges; the checkout
// of the tracked paths fails on the staged one and this test fails.
func TestWarmUndoesStagedFiles(t *testing.T) {
	warmLeavesNothing(t, `echo x > staged.txt; git add staged.txt; echo changed >> test.sh`, "staged.txt")
}

// TestWarmUndoesAGitignoreEdit: a file made ignored by a .gitignore the warm
// edited is still removed.
//
// Mutation (run, restore): list the untracked paths before the tracked revert
// in undoWarmChanges; late.txt is still ignored then and survives.
func TestWarmUndoesAGitignoreEdit(t *testing.T) {
	warmLeavesNothing(t, `echo late.txt >> .gitignore; echo y > late.txt`, "late.txt")
}

// TestWarmUndoesACommit: a commit the warm made is undone.
//
// Mutation (run, restore): reset to HEAD instead of the HEAD recorded before
// the warm; the commit stays and this test fails.
func TestWarmUndoesACommit(t *testing.T) {
	warmLeavesNothing(t, `echo z > c.txt; git add c.txt; git -c user.name=t -c user.email=t@example.invalid commit -qm warm`, "c.txt")
}

// TestWarmUndoesACommitWithAShaNamedFile: a file named after HEAD's sha must
// not make the reset ambiguous.
//
// Mutation (run, restore): drop the "--" after the sha in the reset; git
// refuses the ambiguous argument, the commit stays and this test fails.
func TestWarmUndoesACommitWithAShaNamedFile(t *testing.T) {
	warmLeavesNothing(t, `h=$(git rev-parse HEAD); echo z > "$h"; echo z > c.txt; git add c.txt "$h"; git -c user.name=t -c user.email=t@example.invalid commit -qm warm`, "c.txt")
}

// TestWarmUndoesSkipWorktreeChanges: a tracked file flagged skip-worktree and
// then changed is still reverted.
//
// Mutation (run, restore): drop the dropIndex call; the flag survives the
// reset, hides test.sh from the revert and this test fails.
func TestWarmUndoesSkipWorktreeChanges(t *testing.T) {
	warmLeavesNothing(t, `git update-index --skip-worktree test.sh; echo changed >> test.sh`)
}

// TestWarmUndoesABranchSwitch: a warm that checks out another branch and
// commits there leaves the agent on the run's branch.
//
// Mutation (run, restore): drop the symbolic-ref restore; HEAD stays on the
// other branch and this test fails.
func TestWarmUndoesABranchSwitch(t *testing.T) {
	warmLeavesNothing(t, `git checkout -q -b other; echo z > c.txt; git add c.txt; git -c user.name=t -c user.email=t@example.invalid commit -qm warm`, "c.txt")
}

// TestWarmSymlinkedRootIsNotSaved: a warm that replaces a cache root with a
// symlink exits 0 and still saves nothing.
//
// Mutation (run, restore): drop the cache.CheckLinks guard before the eager
// save; Save's own refusal still writes nothing, but the guard's line is gone
// and this test fails.
func TestWarmSymlinkedRootIsNotSaved(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, `rm -rf "$HOME/.fugaro-test-cache"; mkdir "$HOME/real"; echo s > "$HOME/real/f"; ln -s "$HOME/real" "$HOME/.fugaro-test-cache"`))
	if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got := f.archives(t); len(got) != 0 {
		t.Fatalf("an archive was written through a symlinked root: %v", got)
	}
	// Save refuses a linked root too; the guard before it is what says so first.
	if !strings.Contains(f.logs.String(), "cache not written") {
		t.Fatalf("the link guard did not refuse the save:\n%s", f.logs)
	}
}

// TestWarmSaveSkippedOnCancel: a run cancelled before the eager save saves nothing.
//
// Mutation (run, restore): drop the cancel check before saveCacheLogged in
// warmEntry; a save is attempted and this test fails.
func TestWarmSaveSkippedOnCancel(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm))
	saves := runner.CountSaveCalls(t)
	runner.SetWarmRun(t, func(ctx context.Context, _ procgroup.Cmd) (int, error) {
		_ = f.h.store.RequestCancel(context.Background())
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Second):
			t.Error("the cancel never reached the run")
		}
		return 0, nil
	})
	rec, err := f.h.run(t, blockUntilDone)
	if err != nil || rec.Status != runstore.StatusCancelled {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if *saves != 0 {
		t.Fatalf("a cancelled run saved %d times after its warm", *saves)
	}
}

// TestWarmSaveOutsideTheBound: the eager save is bounded by the run's budget
// alone, so a save slower than the warms' bound still lands (D3979).
//
// Mutation (run, restore): save on the warms' bound context instead of the
// run's; the slow save is cut off and this test fails.
func TestWarmSaveOutsideTheBound(t *testing.T) {
	f := newWarmFixture(t, warmYAML(t, fillWarm))
	runner.SetRestoreBound(t, 400*time.Millisecond)
	runner.SetSlowSave(t, 900*time.Millisecond)
	if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !f.exists(t, f.startObject(t)) {
		t.Fatalf("the slow eager save did not land:\n%s", f.logs)
	}
}

// twoWarmsYAML is cacheYAML with a second entry, each with its own warm.
func twoWarmsYAML(t *testing.T, first, second string) string {
	t.Helper()
	out := strings.Replace(cacheYAML, `      - { key: [README.md], paths: ["~/.fugaro-test-cache"] }`,
		`      - { key: [README.md], paths: ["~/.fugaro-test-cache"], warm: '`+first+`' }
      - { key: [README.md], paths: ["~/.fugaro-test-cache-2"], warm: '`+second+`' }`, 1)
	if out == cacheYAML {
		t.Fatal("cacheYAML has no entry to warm")
	}
	return out
}

// TestWarmsShareOneBound: the warms of one run share the restore bound, so a
// slow first warm leaves none of it to the second.
//
// Mutation (run, restore): give each warm its own restoreBound context; the
// second warm runs and this test fails.
func TestWarmsShareOneBound(t *testing.T) {
	f := newWarmFixture(t, twoWarmsYAML(t, `sleep 30`, `echo second >> "$HOME/second.log"`))
	runner.SetRestoreBound(t, time.Second)
	start := time.Now()
	if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "second.log")); !os.IsNotExist(err) {
		t.Fatalf("the second warm ran after the shared bound passed: %v", err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("the run took %s: the first warm was not cut at the bound", d)
	}
	if !strings.Contains(f.logs.String(), "the shared restore time bound") {
		t.Fatalf("the timeout warning does not name the shared bound:\n%s", f.logs)
	}
}

// TestWarmTimeoutIsVerify: each warm gets timeouts.verify.
//
// Mutation (run, restore): drop the timeouts.verify context in warmEntry; the
// warm runs to the (much longer) restore bound and this test fails.
func TestWarmTimeoutIsVerify(t *testing.T) {
	yaml := strings.Replace(warmYAML(t, `sleep 60`), "verify: 1m", "verify: 1s", 1)
	f := newWarmFixture(t, yaml)
	start := time.Now()
	if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 25*time.Second {
		t.Fatalf("the run took %s: the warm was not cut at timeouts.verify", d)
	}
	if !strings.Contains(f.logs.String(), "cache warm timed out") {
		t.Fatalf("no timeout warning:\n%s", f.logs)
	}
}

// TestReviewRunNeverWarms: a review run restores, warms and writes nothing,
// whatever its entry carries.
func TestReviewRunNeverWarms(t *testing.T) {
	f := newWarmFixtureFor(t, warmYAML(t, fillWarm), reviewTaskSpec("reviewonly", reviewOnlyYAML, 7))
	runner.SetWarmRun(t, func(context.Context, procgroup.Cmd) (int, error) {
		t.Error("a review run ran a cache warm")
		return 0, nil
	})
	f.h.deps.CacheRoot = "cache2/"
	pushReviewBranch(t, f.h, "feature", func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"README.md": "a different lockfile, from the fork\n"})
	})
	addPR(f.h, 7, "feature", "")
	if _, err := f.h.run(t, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if n := f.runs(t); n != 0 {
		t.Fatalf("a review run warmed %d times", n)
	}
}
