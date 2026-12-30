package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testreg"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// selectedServed is a served fixture with test_selection on, whose command
// writes what it was handed to seen.
func selectedServed(t *testing.T) (f *servedFixture, seen string) {
	t.Helper()
	seen = filepath.Join(t.TempDir(), "seen")
	f = newServed(t, `echo "handed=${FUGARO_TEST_SELECTION:+yes}" > `+seen+`; [ -z "$FUGARO_TEST_SELECTION" ] || cat "$FUGARO_TEST_SELECTION" >> `+seen)
	f.r.d.WorkDir, f.r.d.Now = f.repo, time.Now
	f.r.cfg, f.r.spec, f.r.rec = &config.Config{}, &task.Spec{}, &runstore.Record{}
	f.r.wf.TestSelection = &config.TestSelection{}
	f.r.wf.TestSelection.LoopBudget.Duration = config.DefaultTestLoopBudget
	f.r.wf.TestSelection.FinalBudget.Duration = config.DefaultTestFinalBudget
	f.write(t, "other_test.go", "package x\n")
	testutil.Git(t, f.repo, "add", "-A")
	testutil.Git(t, f.repo, "commit", "-qm", "base")
	f.r.verifySettings.BaseSHA = strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
	f.write(t, "new_test.go", "package x\n")
	testutil.Git(t, f.repo, "add", "-A")
	testutil.Git(t, f.repo, "commit", "-qm", "change")
	return f, seen
}

func (f *servedFixture) write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f *servedFixture) verify(t *testing.T) verify.Record {
	t.Helper()
	if resp, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil || resp.Error != "" {
		t.Fatalf("%+v, %v", resp, err)
	}
	recs := f.r.runnerVerifyRecords()
	return recs[len(recs)-1]
}

// TestSelectionCoversTheEnd: a passing selected loop verify is not the whole
// change, and skips the last verify only when it passed every file of it.
func TestSelectionCoversTheEnd(t *testing.T) {
	f, seen := selectedServed(t)
	ctx := context.Background()
	rec := f.verify(t)
	if got := read(t, seen); got != "handed=yes\nnew_test.go\n" {
		t.Fatalf("command saw %q", got)
	}
	if s := rec.TestSelection; s == nil || s.Selected != 1 || s.Total != 2 || s.End {
		t.Fatalf("selection = %+v", rec.TestSelection)
	}
	head, base := rec.HeadSHA, f.r.frozenBase()
	if latestVerifiedTest(f.r.runnerVerifyRecords(), head, base) != nil {
		t.Fatal("a selected loop record stands for the whole change")
	}
	f.r.finalVerify(ctx)
	if f.r.rec.FinalVerifyReused != rec.N || !f.r.finalVerifyRan || len(f.r.runnerVerifyRecords()) != 1 {
		t.Fatalf("reused = %d, records %d", f.r.rec.FinalVerifyReused, len(f.r.runnerVerifyRecords()))
	}
	latest := latestVerifiedTest(f.r.runnerVerifyRecords(), head, base)
	if latest == nil || !latest.Passed || !latest.TestSelection.Covered {
		t.Fatalf("latest = %+v", latest)
	}
	line := testsLine(&runstore.Record{HeadSHA: head, FinalVerifyReused: rec.N, Verify: f.r.runnerVerifyRecords()})
	if !strings.Contains(line, "Tests: 1 of 2 selected; full CI is the backstop") {
		t.Fatalf("line = %q", line)
	}
}

// TestSelectionEndRuns: a selection the loop did not cover runs at the end.
func TestSelectionEndRuns(t *testing.T) {
	f, _ := selectedServed(t)
	f.verify(t)
	// A file the loop did not run: a new commit moves HEAD.
	f.write(t, "later_test.go", "package x\n")
	testutil.Git(t, f.repo, "add", "-A")
	testutil.Git(t, f.repo, "commit", "-qm", "later")
	f.r.finalVerify(context.Background())
	recs := f.r.runnerVerifyRecords()
	end := recs[len(recs)-1]
	if len(recs) != 2 || f.r.rec.FinalVerifyReused != 0 || !end.TestSelection.End || end.TestSelection.Selected != 2 {
		t.Fatalf("records = %+v, selection %+v", recs, end.TestSelection)
	}
	if latest := latestVerifiedTest(recs, end.HeadSHA, f.r.frozenBase()); latest == nil || latest.N != end.N {
		t.Fatal("the last verify does not verify the commit")
	}
}

// TestSelectionReselectsOnChange: the model is asked again only when the
// changed set, untracked files included, differs.
func TestSelectionReselectsOnChange(t *testing.T) {
	f, _ := selectedServed(t)
	ctx, base := context.Background(), f.r.verifySettings.BaseSHA
	f.r.selectTests(ctx, base, false)
	f.r.selectTests(ctx, base, true)
	if f.r.tests.calls != 1 {
		t.Fatalf("calls = %d, want 1", f.r.tests.calls)
	}
	memoryFiles(t, map[string]string{"sys/fs/cgroup/memory/memory.max_usage_in_bytes": "42\n"})
	f.write(t, "untracked_test.go", "package x\n")
	got := f.r.selectTests(ctx, base, false)
	if f.r.tests.calls != 2 || !slices.Equal(got.Files, []string{"new_test.go", "untracked_test.go"}) {
		t.Fatalf("calls = %d, files %v", f.r.tests.calls, got.Files)
	}
	memoryFiles(t, map[string]string{"sys/fs/cgroup/memory/memory.max_usage_in_bytes": "99\n"})
	f.r.closeTestSelection()
	if p := f.r.rec.Stages[0].PeakMemoryBytes; p == nil || *p != 42 {
		t.Fatalf("peak = %v, want the 42 of the last call", p)
	}
	if n := len(f.r.rec.Stages); n != 1 || f.r.rec.Stages[0].Name != selectorStage || *f.r.rec.Stages[0].Calls != 2 {
		t.Fatalf("stages = %+v", f.r.rec.Stages)
	}
	f.write(t, "third_test.go", "package x\n")
	if f.r.selectTests(ctx, base, false); f.r.tests.calls != 2 {
		t.Fatal("a call after the selection was closed")
	}
}

// TestSelectionTamper: the file is rewritten from the runner's memory, and a
// link left in its place is not written through.
func TestSelectionTamper(t *testing.T) {
	f, seen := selectedServed(t)
	f.verify(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.r.d.StateDir, "test-selection")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, path); err != nil {
		t.Fatal(err)
	}
	f.commit(t) // the files passed on the commit before
	f.verify(t)
	if read(t, victim) != "keep" || read(t, seen) != "handed=yes\nnew_test.go\n" {
		t.Fatalf("victim %q, seen %q", read(t, victim), read(t, seen))
	}
}

func TestSelectionEmpty(t *testing.T) {
	f, _ := selectedServed(t)
	f.r.verifySettings.BaseSHA = strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
	rec := f.verify(t)
	if s := rec.TestSelection; s == nil || s.Selected != 0 || rec.Warning != "no tests selected" {
		t.Fatalf("record = %+v", rec)
	}
	f.r.finalVerify(context.Background())
	line := testsLine(&runstore.Record{HeadSHA: rec.HeadSHA, FinalVerifyReused: f.r.rec.FinalVerifyReused, Verify: f.r.runnerVerifyRecords()})
	if !strings.Contains(line, "Tests: no tests selected") {
		t.Fatalf("line = %q", line)
	}
}

// TestSelectionNotForGate: the check gate, the report commit and the digest
// step run the whole command, and so does a launch with its own --verify-run.
func TestSelectionNotForGate(t *testing.T) {
	f, seen := selectedServed(t)
	ctx := context.Background()
	f.r.env = append(os.Environ(), verify.EnvTestSelection+"=inherited")
	f.r.verifyOnce(ctx, verify.KindTest, "the reports", true)
	if got := read(t, seen); got != "handed=\n" {
		t.Fatalf("command saw %q", got)
	}
	f.r.verifySettings.VerifyRun, f.r.verifySettings.VerifyPackages = "TestX", "./x"
	if rec := f.verify(t); rec.TestSelection != nil || read(t, seen) != "handed=\n" {
		t.Fatalf("an explicit scope was selected over: %+v", rec.TestSelection)
	}
}

// TestSelectionFromBase: the branch's fugaro.yaml cannot turn selection on.
func TestSelectionFromBase(t *testing.T) {
	f, _ := selectedServed(t)
	branch := &config.TestSelection{}
	if got := f.r.baseTestSelection(context.Background(), "app", "main", branch); got != nil {
		t.Fatalf("selection = %+v from a base with no fugaro.yaml", got)
	}
}

// narrowLoop leaves the loop budget room for one of two files beside changed
// sources and the last verify's room for both, then verifies the loop as the
// agent's --final would (scope run).
func narrowLoop(t *testing.T) (*servedFixture, string, verify.Record) {
	t.Helper()
	f, _ := selectedServed(t)
	dir := t.TempDir()
	fail := filepath.Join(dir, "fail")
	f.r.verifySettings.Test = `if [ -f ` + fail + ` ]; then mkdir -p r; echo '<testsuite' > r/x.xml; exit 1; fi`
	f.r.verifySettings.Reports = []string{"r/*.xml"}
	f.write(t, ".gitignore", "r/\n")
	f.write(t, "a_test.go", "package x\n")
	f.write(t, "b_test.go", "package x\n")
	testutil.Git(t, f.repo, "add", "-A")
	testutil.Git(t, f.repo, "commit", "-qm", "tests")
	f.r.verifySettings.BaseSHA = strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
	f.write(t, "a.go", "package x\n")
	f.write(t, "b.go", "package x\n")
	testutil.Git(t, f.repo, "add", "-A")
	testutil.Git(t, f.repo, "commit", "-qm", "sources")
	f.r.wf.TestSelection.LoopBudget.Duration = 5 * time.Second
	if resp, err := f.ask(verify.Request{Kind: verify.KindTest, Final: true}); err != nil || resp.Error != "" {
		t.Fatalf("%+v, %v", resp, err)
	}
	rec := f.r.runnerVerifyRecords()[0]
	if !rec.Passed || rec.Scope != verify.ScopeRun || rec.TestSelection.Selected != 1 {
		t.Fatalf("loop record = %+v, %+v", rec, rec.TestSelection)
	}
	return f, fail, rec
}

// TestSelectionLoopIsNeverTheLastVerify: a passing loop record of scope run
// verifies nothing when the last verify leaves no record.
func TestSelectionLoopIsNeverTheLastVerify(t *testing.T) {
	for name, noEnd := range map[string]func(f *servedFixture, fail string){
		"only the reserve is left": func(f *servedFixture, _ string) { f.r.budget.Start = time.Now().Add(-2 * time.Hour) },
		"malformed report": func(_ *servedFixture, fail string) {
			if err := os.WriteFile(fail, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, fail, rec := narrowLoop(t)
			noEnd(f, fail)
			f.r.finalVerify(context.Background())
			if n := len(f.r.runnerVerifyRecords()); n != 1 || f.r.rec.FinalVerifyReused != 0 {
				t.Fatalf("records %d, reused %d", n, f.r.rec.FinalVerifyReused)
			}
			if got := latestVerifiedTest(f.r.runnerVerifyRecords(), rec.HeadSHA, f.r.frozenBase()); got != nil {
				t.Fatalf("latest = %+v", got)
			}
		})
	}
}

// TestSelectionLargerEndListRuns: passing part of the last verify's list on the
// same commit does not skip it, and the rest alone runs.
func TestSelectionLargerEndListRuns(t *testing.T) {
	f, _, loop := narrowLoop(t)
	f.r.finalVerify(context.Background())
	recs := f.r.runnerVerifyRecords()
	if len(recs) != 2 || f.r.rec.FinalVerifyReused != 0 || recs[1].HeadSHA != loop.HeadSHA ||
		recs[1].TestSelection.Selected != 1 || recs[1].TestSelection.PassedBefore != 1 || slices.Equal(recs[1].TestSelection.Files, loop.TestSelection.Files) {
		t.Fatalf("reused %d, records %+v", f.r.rec.FinalVerifyReused, recs)
	}
}

// TestSelectionStaysOutOfTheReserve: no selector call once only the finalize
// reserve is left, and the selection is rules 1-3.
func TestSelectionStaysOutOfTheReserve(t *testing.T) {
	f, _ := selectedServed(t)
	f.r.budget.Start = time.Now().Add(-2 * time.Hour)
	got := f.r.selectTests(context.Background(), f.r.verifySettings.BaseSHA, true)
	if f.r.tests.calls != 0 || !slices.Equal(got.Files, []string{"new_test.go"}) {
		t.Fatalf("calls = %d, files %v", f.r.tests.calls, got.Files)
	}
}

// TestSelectionKeepsFailuresInMemory: deleting the cases files drops no known
// failure from the last verify's list.
func TestSelectionKeepsFailuresInMemory(t *testing.T) {
	f, _ := selectedServed(t)
	f.r.verifySettings.Test = `mkdir -p r; echo '<testsuite><testcase classname="x" name="t" file="other_test.go"><failure message="boom"/></testcase></testsuite>' > r/x.xml; exit 1`
	f.r.verifySettings.Reports = []string{"r/*.xml"}
	f.r.verifySettings.TestHistory = true
	if rec := f.verify(t); rec.Passed {
		t.Fatal("the verify passed")
	}
	if err := os.RemoveAll(filepath.Join(f.r.d.StateDir, "verify-cases")); err != nil {
		t.Fatal(err)
	}
	got := f.r.selectTests(context.Background(), f.r.verifySettings.BaseSHA, true)
	if !slices.Contains(got.Files, "other_test.go") {
		t.Fatalf("files = %v", got.Files)
	}
}

// TestSelectionBaseWins: the base branch's budgets, not the branch's.
func TestSelectionBaseWins(t *testing.T) {
	testutil.IsolateGit(t)
	files := testutil.FixtureFiles(t)
	files["fugaro.yaml"] = strings.Replace(files["fugaro.yaml"], "    secrets:\n", "    test_selection: { loop_budget: 1m, final_budget: 2m }\n    secrets:\n", 1)
	remote := testutil.NewRemote(t, files)
	parent := t.TempDir()
	dir := filepath.Join(parent, "repo")
	testutil.Git(t, parent, "clone", "--quiet", remote, dir)
	repo, err := gitops.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{repo: repo, spec: &task.Spec{}, d: Deps{Log: slog.New(slog.DiscardHandler)}}
	branch := &config.TestSelection{}
	branch.LoopBudget.Duration = 9 * time.Minute
	got := r.baseTestSelection(context.Background(), "app", "main", branch)
	if got == nil || got.LoopBudget.Duration != time.Minute || got.FinalBudget.Duration != 2*time.Minute {
		t.Fatalf("selection = %+v", got)
	}
}

// TestSelectionRestoredFile: a test file deleted at one verify and back, edited
// and failing, at the last is selected again.
func TestSelectionRestoredFile(t *testing.T) {
	f, _ := selectedServed(t)
	f.r.verifySettings.Test = `if grep -qx other_test.go "$FUGARO_TEST_SELECTION" && grep -q FAIL other_test.go; then exit 1; fi`
	commit := func(msg string) {
		testutil.Git(t, f.repo, "add", "-A")
		testutil.Git(t, f.repo, "commit", "-qm", msg)
	}
	if err := os.Remove(filepath.Join(f.repo, "other_test.go")); err != nil {
		t.Fatal(err)
	}
	commit("delete")
	f.verify(t)
	f.write(t, "other_test.go", "package x // FAIL\n")
	commit("restore")
	f.r.finalVerify(context.Background())
	recs := f.r.runnerVerifyRecords()
	if end := recs[len(recs)-1]; len(recs) != 2 || end.Passed || !slices.Contains(end.TestSelection.Files, "other_test.go") {
		t.Fatalf("records = %+v", recs)
	}
}

// TestSelectionKeepsUnplacedFailures: a failure that names no test file, a
// package that did not build say, keeps that verify's files on the list.
func TestSelectionKeepsUnplacedFailures(t *testing.T) {
	for name, command := range map[string]string{
		"build failed": `mkdir -p r; echo '<testsuite><testcase classname="example.com/x" name="[build failed]"><failure message="boom"/></testcase></testsuite>' > r/x.xml; exit 1`,
		"no case":      `exit 1`,
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := selectedServed(t)
			f.r.verifySettings.Test = command
			f.r.verifySettings.Reports = []string{"r/*.xml"}
			commit := func(body string) {
				f.write(t, "other_test.go", body)
				testutil.Git(t, f.repo, "add", "other_test.go")
				testutil.Git(t, f.repo, "commit", "-qm", "other")
			}
			commit("package x // edited\n")
			if rec := f.verify(t); rec.Passed {
				t.Fatal("the verify passed")
			}
			// Back to the base's content: nothing else selects it now.
			commit("package x\n")
			got := f.r.selectTests(context.Background(), f.r.verifySettings.BaseSHA, true)
			if !slices.Contains(got.Files, "other_test.go") {
				t.Fatalf("files = %v", got.Files)
			}
		})
	}
}

// TestSelectionKeepsTimedOutFailures: a verify that timed out keeps both the
// failure its report named and the files it was handed.
func TestSelectionKeepsTimedOutFailures(t *testing.T) {
	f, _ := selectedServed(t)
	// Names a failure in an unchanged test file, then runs out of time.
	f.write(t, "named_test.go", "package x\n")
	testutil.Git(t, f.repo, "add", "-A")
	testutil.Git(t, f.repo, "commit", "-qm", "named")
	f.r.verifySettings.BaseSHA = strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
	f.r.verifySettings.Test = `mkdir -p r; echo '<testsuite><testcase classname="x" name="t" file="named_test.go"><failure message="boom"/></testcase></testsuite>' > r/x.xml; sleep 30`
	f.r.verifySettings.Reports = []string{"r/*.xml"}
	f.r.verifySettings.TimeoutS = 1
	commit := func(body string) {
		f.write(t, "other_test.go", body)
		testutil.Git(t, f.repo, "add", "other_test.go")
		testutil.Git(t, f.repo, "commit", "-qm", "other")
	}
	commit("package x // edited\n")
	if rec := f.verify(t); !rec.TimedOut || len(rec.FailedCases) != 1 {
		t.Fatalf("record = %+v", rec)
	}
	// Back to the base's content: nothing else selects either file now.
	commit("package x\n")
	got := f.r.selectTests(context.Background(), f.r.verifySettings.BaseSHA, true)
	if !slices.Contains(got.Files, "named_test.go") || !slices.Contains(got.Files, "other_test.go") {
		t.Fatalf("files = %v", got.Files)
	}
}

// grow puts files on every later list, as an earlier run's failures would.
func (f *servedFixture) grow(files ...string) {
	f.r.tests.mu.Lock()
	defer f.r.tests.mu.Unlock()
	f.r.tests.failed, f.r.tests.failedRead = append(f.r.tests.failed, files...), true
}

func (f *servedFixture) head(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
}

// inheritSelected gives f an earlier run's selected pass on HEAD.
func (f *servedFixture) inheritSelected(t *testing.T, files ...string) {
	t.Helper()
	f.r.inheritSelections([]verify.Record{{N: 5, Kind: verify.KindTest, Runner: true, HeadSHA: f.head(t), CleanTree: true, Passed: true,
		Tests: 9, Scope: verify.ScopeRun, FromRun: "20261225-120000-ef01",
		TestSelection: &verify.RecordSelection{Selected: len(files), Total: 2, Files: files}}}, f.head(t))
	if len(f.r.inherited) != 1 || f.r.rec.InheritedVerify == nil {
		t.Fatalf("inherited %+v, %+v", f.r.inherited, f.r.rec.InheritedVerify)
	}
}

// TestARepeatedSelectionRunsOnlyWhatIsLeft: within one run, what passed on the
// commit is not run there again, by the agent's verify or the run's last one.
func TestARepeatedSelectionRunsOnlyWhatIsLeft(t *testing.T) {
	f, seen := selectedServed(t)
	first := f.verify(t)
	if err := os.Remove(seen); err != nil {
		t.Fatal(err)
	}
	for _, final := range []bool{false, true} {
		resp := f.mustPass(t, verify.Request{Kind: verify.KindTest, Final: final})
		if want := "fugaro verify test: already passed on " + first.HeadSHA[:7] + " (verify #1); not run again"; resp.Summary != want {
			t.Errorf("final %v: summary = %q, want %q", final, resp.Summary, want)
		}
	}
	if _, err := os.Stat(seen); err == nil || f.seen() != "freeze,resume" {
		t.Fatalf("a repeat ran the command (events %s)", f.seen())
	}
	f.grow("other_test.go")
	rec := f.verify(t)
	if got := read(t, seen); got != "handed=yes\nother_test.go\n" {
		t.Fatalf("command saw %q", got)
	}
	if s := rec.TestSelection; s.Selected != 1 || s.PassedBefore != 1 || !slices.Equal(s.Files, []string{"other_test.go"}) {
		t.Fatalf("selection = %+v", s)
	}
	if line := testsLine(&runstore.Record{HeadSHA: rec.HeadSHA, FinalVerifyReused: rec.N, Verify: f.r.runnerVerifyRecords()}); !strings.Contains(line, "Tests: 1 of 2 selected, 1 passed before;") {
		t.Fatalf("line = %q", line)
	}
	f.r.finalVerify(context.Background())
	recs := f.r.runnerVerifyRecords()
	if s := recs[len(recs)-1].TestSelection; len(recs) != 2 || f.r.rec.FinalVerifyReused != rec.N || !s.Covered || s.Selected != 2 || s.PassedBefore != 0 {
		t.Fatalf("reused %d, selection %+v of %d records", f.r.rec.FinalVerifyReused, s, len(recs))
	}
}

// TestAnUnfinishedLastVerifyThatMovedHEADRunsTheWholeList: the second attempt
// leaves files out only on the commit they passed on.
func TestAnUnfinishedLastVerifyThatMovedHEADRunsTheWholeList(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("moved %v", moved), func(t *testing.T) {
			f, seen := selectedServed(t)
			f.verify(t)
			f.grow("other_test.go")
			once, commit := filepath.Join(t.TempDir(), "once"), "true"
			if moved {
				commit = "git -c user.name=t -c user.email=t@example.com commit --quiet --allow-empty -m moved"
			}
			f.r.verifySettings.Test += "; if [ ! -f '" + once + "' ]; then cp '" + seen + "' '" + once + "'; " + commit + "; kill -9 $$; fi"
			f.r.finalVerify(t.Context())
			recs := f.r.runnerVerifyRecords()
			if len(recs) != 3 || recs[1].TimedOut || recs[1].Incomplete == "" || recs[2].Rerun || !recs[2].Good() || recs[2].HeadSHA != f.head(t) {
				t.Fatalf("records = %+v, want an unfinished attempt and a whole one", recs)
			}
			want, before := "handed=yes\nother_test.go\n", 1
			if got := read(t, once); got != want {
				t.Fatalf("the first attempt saw %q", got)
			}
			if moved {
				want, before = "handed=yes\nnew_test.go\nother_test.go\n", 0
			}
			if got := read(t, seen); got != want || recs[2].TestSelection.PassedBefore != before {
				t.Fatalf("the second attempt saw %q, selection %+v, want %q", got, recs[2].TestSelection, want)
			}
		})
	}
}

// TestAFailureBringsTheWholeListBack: a test that failed on HEAD, whatever it
// measured, ends what passed there before it, in this run or an earlier one.
func TestAFailureBringsTheWholeListBack(t *testing.T) {
	failed := func(edit func(*verify.Record)) func(*testing.T, *servedFixture) {
		return func(t *testing.T, f *servedFixture) {
			v := verify.Record{N: 90, Kind: verify.KindTest, Scope: verify.ScopeSince, CleanTree: true, HeadSHA: f.head(t)}
			edit(&v)
			f.r.noteRunnerVerify(v, false)
		}
	}
	for name, spoil := range map[string]func(*testing.T, *servedFixture){
		"a failure":          failed(func(*verify.Record) {}),
		"a picked failure":   failed(func(v *verify.Record) { v.Picked = true }),
		"a failed rerun":     failed(func(v *verify.Record) { v.Rerun = true }),
		"a dirty failure":    failed(func(v *verify.Record) { v.CleanTree = false }),
		"a selected failure": failed(func(v *verify.Record) { v.TestSelection = &verify.RecordSelection{Selected: 1, Total: 2} }),
		"an unclean tree":    func(t *testing.T, f *servedFixture) { f.write(t, "wip.txt", "x\n") },
		"a new commit":       func(t *testing.T, f *servedFixture) { f.commit(t) },
	} {
		for _, inherited := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, inherited %v", name, inherited), func(t *testing.T) {
				f, seen := selectedServed(t)
				if inherited {
					f.inheritSelected(t, "new_test.go")
				} else {
					f.verify(t)
				}
				f.grow("other_test.go")
				spoil(t, f)
				rec := f.verify(t)
				if got := read(t, seen); got != "handed=yes\nnew_test.go\nother_test.go\n" || rec.TestSelection.PassedBefore != 0 {
					t.Fatalf("command saw %q, selection %+v; want the whole list", got, rec.TestSelection)
				}
			})
		}
	}
}

// TestAnAgentsFailureDropsAnInheritedSelection: a test the agent ran in its own
// process is in no record readiness reads.
func TestAnAgentsFailureDropsAnInheritedSelection(t *testing.T) {
	f, seen := selectedServed(t)
	f.inheritSelected(t, "new_test.go")
	settings := *f.r.verifySettings
	settings.Test = "exit 1"
	if _, err := verify.Run(context.Background(), verify.Options{StateDir: f.r.d.StateDir, Kind: verify.KindTest, Settings: &settings}); err != nil {
		t.Fatal(err)
	}
	f.verify(t)
	if got := read(t, seen); got != "handed=yes\nnew_test.go\n" || f.r.rec.InheritedVerify != nil {
		t.Fatalf("command saw %q, inherited_verify = %+v; want the whole list and nothing inherited", got, f.r.rec.InheritedVerify)
	}
}

// TestAServedFailureDropsAnInheritedSelection: the failed file ran alone, and
// the next verify runs the whole list.
func TestAServedFailureDropsAnInheritedSelection(t *testing.T) {
	f, seen := selectedServed(t)
	f.inheritSelected(t, "new_test.go")
	f.grow("other_test.go")
	pass := f.r.verifySettings.Test
	f.r.verifySettings.Test = pass + "; exit 1"
	if rec := f.verify(t); rec.Passed || read(t, seen) != "handed=yes\nother_test.go\n" || f.r.rec.InheritedVerify != nil {
		t.Fatalf("record = %+v, command saw %q, inherited_verify = %+v", rec, read(t, seen), f.r.rec.InheritedVerify)
	}
	f.r.verifySettings.Test = pass
	if f.verify(t); read(t, seen) != "handed=yes\nnew_test.go\nother_test.go\n" {
		t.Fatalf("command saw %q, want the whole list", read(t, seen))
	}
}

// TestKnownFailuresSelectionCountsWithinTheRun: an excused selected record is
// good for the run that made it, as a whole one is (D5408).
func TestKnownFailuresSelectionCountsWithinTheRun(t *testing.T) {
	f, _ := selectedServed(t)
	f.r.noteRunnerVerify(verify.Record{N: 7, Kind: verify.KindTest, Scope: verify.ScopeSince, CleanTree: true, HeadSHA: f.head(t), Excused: true,
		TestSelection: &verify.RecordSelection{Selected: 1, Total: 2, Files: []string{"new_test.go"}}}, false)
	f.r.finalVerify(context.Background())
	if n := len(f.r.runnerVerifyRecords()); n != 1 || f.r.rec.FinalVerifyReused != 7 {
		t.Fatalf("%d records, reused %d", n, f.r.rec.FinalVerifyReused)
	}
	f.grow("other_test.go")
	if rec := f.verify(t); len(f.r.runnerVerifyRecords()) != 2 || !rec.Passed {
		t.Fatalf("record = %+v, want a second verify that passed", rec)
	}
	if resp := f.mustPass(t, verify.Request{Kind: verify.KindTest}); !strings.Contains(resp.Summary, "only known failures") {
		t.Errorf("summary = %q, want the known failures named", resp.Summary)
	}
}

func TestAnEmptyListWithNoPassStillRuns(t *testing.T) {
	f, seen := selectedServed(t)
	f.r.verifySettings.BaseSHA = f.head(t)
	f.r.finalVerify(context.Background())
	recs := f.r.runnerVerifyRecords()
	if len(recs) != 1 || recs[0].TestSelection.Selected != 0 || read(t, seen) != "handed=yes\n" {
		t.Fatalf("records = %+v, command saw %q", recs, read(t, seen))
	}
}

// TestAnInheritedSelectionAloneIsNotReady: the files another run passed are not
// this run's list until it has checked them against it.
func TestAnInheritedSelectionAloneIsNotReady(t *testing.T) {
	verified := func(f *servedFixture) bool {
		return pushedVerified(f.r.trustedVerifyRecords(), f.head(t), f.r.frozenBase())
	}
	for name, noEnd := range map[string]func(*servedFixture){
		"only the reserve is left": func(f *servedFixture) { f.r.budget.Start = time.Now().Add(-2 * time.Hour) },
		"malformed report": func(f *servedFixture) {
			f.r.verifySettings.Test, f.r.verifySettings.Reports = "mkdir -p r; echo '<testsuite' > r/x.xml", []string{"r/*.xml"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := selectedServed(t)
			f.inheritSelected(t, "new_test.go")
			f.grow("other_test.go")
			noEnd(f)
			f.r.finalVerify(context.Background())
			if n := len(f.r.runnerVerifyRecords()); n != 0 || f.r.rec.FinalVerifyReused != 0 || verified(f) {
				t.Fatalf("%d records, reused %d, verified %v", n, f.r.rec.FinalVerifyReused, verified(f))
			}
		})
	}
	t.Run("its own list passed", func(t *testing.T) {
		f, seen := selectedServed(t)
		f.inheritSelected(t, "new_test.go", "gone_test.go")
		if verified(f) {
			t.Fatal("verified before the run checked its list")
		}
		f.r.finalVerify(context.Background())
		if _, err := os.Stat(seen); err == nil || !verified(f) || !f.r.finalVerifyRan || f.r.rec.FinalVerifyReused != 0 {
			t.Fatalf("ran (%v), verified %v, reused %d", err == nil, verified(f), f.r.rec.FinalVerifyReused)
		}
		if iv := f.r.rec.InheritedVerify; iv.Selected != 1 || iv.Total != 2 {
			t.Fatalf("inherited_verify = %+v, want the run's own list, 1 of 2", iv)
		}
	})
}

func TestAStoredSelectionIsRedacted(t *testing.T) {
	const planted = "planted-value-1234"
	r := &run{secrets: []string{planted}}
	sel := &verify.RecordSelection{Selected: 1, Total: 2, Files: []string{planted + "_test.go"}, PassedBefore: 1}
	mine := verify.Record{Kind: verify.KindTest, Runner: true, TestSelection: sel}
	agents := mine
	agents.Runner = false
	got := r.redactRecords([]verify.Record{mine, agents})
	if f := got[0].TestSelection.Files; len(f) != 1 || strings.Contains(f[0], planted) || got[0].TestSelection.PassedBefore != 1 {
		t.Fatalf("stored = %+v", got[0].TestSelection)
	}
	if got[1].TestSelection.Files != nil {
		t.Fatalf("a record the runner did not make keeps its files: %+v", got[1].TestSelection)
	}
	if sel.Files[0] != planted+"_test.go" {
		t.Fatalf("the run's own record was changed: %+v", sel)
	}
}

// TestStoredFileListsAreCapped: the lists leave the record readable, the newest
// ones first, and one past the cap keeps its counts alone.
func TestStoredFileListsAreCapped(t *testing.T) {
	var files []string
	for i := range 3000 {
		files = append(files, fmt.Sprintf("dir/%04d_test.go", i))
	}
	var records []verify.Record
	for n := range 20 {
		records = append(records, verify.Record{N: n + 1, Kind: verify.KindTest, Runner: true,
			TestSelection: &verify.RecordSelection{Selected: len(files), Total: len(files), Files: files}})
	}
	got := (&run{}).redactRecords(records)
	data, err := json.MarshalIndent(runstore.Record{Verify: got}, "", "  ")
	if err != nil || len(data) > runstore.MaxRecordBytes {
		t.Fatalf("the record takes %d bytes (%v)", len(data), err)
	}
	if last := got[19].TestSelection; len(last.Files) != len(files) {
		t.Fatalf("the newest record keeps %d files", len(last.Files))
	}
	if first := got[0].TestSelection; first.Files != nil || first.Selected != len(files) {
		t.Fatalf("the oldest record = %d files, %d selected", len(first.Files), first.Selected)
	}
}

// TestAShortenedListSavesNoTime: the files left out of it did run.
func TestAShortenedListSavesNoTime(t *testing.T) {
	reg := testreg.Registry{Files: map[string]testreg.Entry{"a_test.go": {Durations: []float64{7}}, "b_test.go": {Durations: []float64{7}}}}
	for name, tc := range map[string]struct {
		sel  verify.RecordSelection
		want float64
	}{
		"whole":            {verify.RecordSelection{Selected: 1, Files: []string{"a_test.go"}}, 7},
		"shortened":        {verify.RecordSelection{Selected: 1, Files: []string{"a_test.go"}, PassedBefore: 1}, 0},
		"covering a list":  {verify.RecordSelection{Selected: 2, Files: []string{"a_test.go"}, Covered: true}, 0},
		"files not stored": {verify.RecordSelection{Selected: 1}, 0},
	} {
		h := testHistory{root: t.TempDir(), redact: func(s string) string { return s }, registry: reg}
		h.split(verify.Record{Kind: verify.KindTest, Runner: true, TestSelection: &tc.sel}, nil)
		if h.res.Loop.SavedSeconds != tc.want {
			t.Errorf("%s: saved %vs, want %vs", name, h.res.Loop.SavedSeconds, tc.want)
		}
	}
}

// TestTestHistoryKeepsAFullCIReasonAlone: a run with nothing else to record
// still says why it did not read full CI.
func TestTestHistoryKeepsAFullCIReasonAlone(t *testing.T) {
	ctx := context.Background()
	store := testreg.BucketStore{Bucket: blobx.Wrap(memblob.OpenBucket(nil)), Slug: "app"}
	for reason, want := range map[string]bool{"": false, "full CI was not read: no token": true} {
		id := fmt.Sprintf("20261021-090000-%04d", len(reason))
		h := testHistory{
			records: func() ([]verify.Record, error) { return nil, nil },
			root:    t.TempDir(), store: store, res: testreg.RunResult{Run: id, FullCIError: reason},
		}
		if err := h.save(ctx); err != nil {
			t.Fatal(err)
		}
		res, err := store.Result(ctx, id)
		if err != nil || (res != nil) != want || (want && res.FullCIError != reason) {
			t.Errorf("reason %q: record %+v, %v", reason, res, err)
		}
	}
}

// TestAMovedHeadGetsTheWholeListOnTheRetry: files are left out for one commit,
// so a retry on another one is handed them all.
func TestAMovedHeadGetsTheWholeListOnTheRetry(t *testing.T) {
	for name, tc := range map[string]struct {
		during, handed string
		good           bool
	}{
		"moved":   {"git -c user.name=x -c user.email=x@example.com commit -q --allow-empty -m moved", "handed=yes\nnew_test.go\nother_test.go\n", false},
		"unmoved": {"true", "handed=yes\nother_test.go\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			f, seen := selectedServed(t)
			f.verify(t)
			f.grow("other_test.go")
			once := filepath.Join(t.TempDir(), "once")
			f.r.verifySettings.TimeoutS = 5
			f.r.verifySettings.Test = `if [ ! -e ` + once + ` ]; then touch ` + once + `; ` + tc.during + `; sleep 30; fi; ` +
				f.r.verifySettings.Test + `; ! grep -q new_test.go "$FUGARO_TEST_SELECTION"`
			f.r.finalVerify(context.Background())
			recs := f.r.runnerVerifyRecords()
			last := recs[len(recs)-1]
			if len(recs) != 3 || !recs[1].TimedOut || last.HeadSHA != f.head(t) || last.Good() != tc.good {
				t.Fatalf("%d records, the last %+v; want good %v", len(recs), last, tc.good)
			}
			if got := read(t, seen); got != tc.handed {
				t.Errorf("the retry saw %q, want %q", got, tc.handed)
			}
		})
	}
}

// TestTreeStateRefusesAMovedHead: a commit made while the tree is read leaves no
// state to trust.
func TestTreeStateRefusesAMovedHead(t *testing.T) {
	f, _ := selectedServed(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir, before := t.TempDir(), f.head(t)
	ref := filepath.Join(f.repo, ".git", strings.TrimSpace(testutil.Git(t, f.repo, "symbolic-ref", "HEAD")))
	testutil.Git(t, f.repo, "commit", "-q", "--allow-empty", "-m", "moved")
	next := f.head(t)
	testutil.Git(t, f.repo, "reset", "-q", "--soft", before)
	shim := `#!/bin/sh
case "$*" in
*"rev-parse HEAD")
	[ ! -e ` + dir + `/read ] || echo ` + next + ` > "` + ref + `"
	touch ` + dir + `/read ;;
esac
exec ` + real + ` "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	at, ok := f.r.treeState(context.Background())
	if ok || at.head != before || f.head(t) != next {
		t.Fatalf("state = %+v, %v; want it refused", at, ok)
	}
}
