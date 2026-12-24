package runner

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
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
	f.write(t, "untracked_test.go", "package x\n")
	got := f.r.selectTests(ctx, base, false)
	if f.r.tests.calls != 2 || !slices.Equal(got.Files, []string{"new_test.go", "untracked_test.go"}) {
		t.Fatalf("calls = %d, files %v", f.r.tests.calls, got.Files)
	}
	f.r.closeTestSelection()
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
// same commit does not skip it.
func TestSelectionLargerEndListRuns(t *testing.T) {
	f, _, loop := narrowLoop(t)
	f.r.finalVerify(context.Background())
	recs := f.r.runnerVerifyRecords()
	if len(recs) != 2 || f.r.rec.FinalVerifyReused != 0 || recs[1].HeadSHA != loop.HeadSHA || recs[1].TestSelection.Selected != 2 {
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
