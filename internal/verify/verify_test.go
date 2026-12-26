package verify

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

type fixture struct {
	stateDir, repoDir, failsFile string
}

func setup(t *testing.T) fixture {
	t.Helper()
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, testutil.FixtureFiles(t))
	parent := t.TempDir()
	repoDir := filepath.Join(parent, "repo")
	testutil.Git(t, parent, "clone", "--quiet", remote, repoDir)
	f := fixture{stateDir: t.TempDir(), repoDir: repoDir, failsFile: filepath.Join(t.TempDir(), "fails")}
	t.Setenv("FIXTURE_FAILS_FILE", f.failsFile)
	err := WriteSettings(f.stateDir, Settings{
		RepoDir:     repoDir,
		Build:       "sh build.sh",
		Test:        "sh test.sh",
		RerunFailed: &config.RerunFailed{Command: "sh test.sh", Each: "{id}"},
		Reports:     []string{"build/test-results/*.xml"},
		// A workflow that named its reports, which is what the warning text
		// below distinguishes from one that was handed the defaults.
		ReportsDeclared: true,
		TimeoutS:        60,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) fails(t *testing.T, names string) {
	t.Helper()
	if err := os.WriteFile(f.failsFile, []byte(names), 0o644); err != nil {
		t.Fatal(err)
	}
}

// lint rewrites the fixture's commands.lint, everything else as setup left it.
func (f fixture) lint(t *testing.T, cmd string) {
	t.Helper()
	err := WriteSettings(f.stateDir, Settings{
		RepoDir: f.repoDir, Build: "sh build.sh", Test: "sh test.sh", Lint: cmd,
		RerunFailed: &config.RerunFailed{Command: "sh test.sh", Each: "{id}"},
		Reports:     []string{"build/test-results/*.xml"}, TimeoutS: 60,
		ReportsDeclared: true,
	})
	if err != nil {
		t.Fatal(err)
	}
}

// noRerun rewrites the fixture's settings without commands.rerun_failed, which
// is what makes a verify after a failure fall back to measuring the change
// since the last passing record rather than retry the failures.
func (f fixture) noRerun(t *testing.T) {
	t.Helper()
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.RerunFailed = nil
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, f fixture, kind Kind, rerun bool) Record {
	t.Helper()
	rec, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: kind, Rerun: rerun, Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// scoped rewrites the fixture's settings with a launch's verify scope, the
// task's verify_run/verify_packages the runner hands to every test verify.
func (f fixture) scoped(t *testing.T, verifyRun, verifyPackages string) {
	t.Helper()
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.VerifyRun, s.VerifyPackages = verifyRun, verifyPackages
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
}

// TestVerifyRecordScopeFilter: a test verify of a launch that scoped its verify
// records the scope filter — the -run expression and the packages it applies to
// — so a reader of the record can say a run's tests were scoped and by what. An
// unscoped test verify records none, and a build selects nothing and records
// none even when the task carries a scope.
func TestVerifyRecordScopeFilter(t *testing.T) {
	f := setup(t)
	f.scoped(t, "^TestDoctor", "./internal/cli")
	if rec := run(t, f, KindTest, false); rec.ScopeFilter != "-run ^TestDoctor on ./internal/cli" {
		t.Fatalf("scope_filter = %q, want the launch's scope", rec.ScopeFilter)
	}
	if build := run(t, f, KindBuild, false); build.ScopeFilter != "" {
		t.Fatalf("a build recorded a scope filter: %q", build.ScopeFilter)
	}
	f.scoped(t, "", "")
	if rec := run(t, f, KindTest, false); rec.ScopeFilter != "" {
		t.Fatalf("an unscoped test verify recorded %q", rec.ScopeFilter)
	}
}

func TestBuildPassAndFail(t *testing.T) {
	f := setup(t)
	if rec := run(t, f, KindBuild, false); !rec.Passed || rec.N != 1 {
		t.Fatalf("passing build = %+v", rec)
	}
	t.Setenv("FIXTURE_BUILD_EXIT", "1")
	if rec := run(t, f, KindBuild, false); rec.Passed || rec.ExitCode != 1 || rec.N != 2 {
		t.Fatalf("failing build = %+v", rec)
	}
}

// TestLintPassAndFail: KindLint runs Settings.Lint, not Build or Test, and
// --rerun-failed, which only applies to Test, is refused for it.
func TestLintPassAndFail(t *testing.T) {
	f := setup(t)
	f.lint(t, "exit 1")
	if rec := run(t, f, KindLint, false); rec.Passed || rec.ExitCode != 1 || rec.Kind != KindLint {
		t.Fatalf("failing lint = %+v", rec)
	}
	f.lint(t, "exit 0")
	if rec := run(t, f, KindLint, false); !rec.Passed {
		t.Fatalf("passing lint = %+v", rec)
	}
	if _, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindLint, Rerun: true, Stdout: io.Discard, Stderr: io.Discard}); err == nil || !strings.Contains(err.Error(), "--rerun-failed only applies to test") {
		t.Fatalf("lint --rerun-failed err = %v", err)
	}
}

// TestLintRefusesWhenNotConfigured: unlike build and test, commands.lint is
// optional; running "" through sh -c would exit 0 and record a bogus pass,
// so KindLint must refuse outright instead, whether commands.lint is unset
// or only whitespace.
func TestLintRefusesWhenNotConfigured(t *testing.T) {
	f := setup(t) // setup never sets Lint: it defaults to ""
	if _, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindLint, Stdout: io.Discard, Stderr: io.Discard}); err == nil || !strings.Contains(err.Error(), "does not configure commands.lint") {
		t.Fatalf("unset lint err = %v", err)
	}
	f.lint(t, "   ")
	if _, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindLint, Stdout: io.Discard, Stderr: io.Discard}); err == nil || !strings.Contains(err.Error(), "does not configure commands.lint") {
		t.Fatalf("whitespace-only lint err = %v", err)
	}
}

func TestTestParsesReports(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	rec := run(t, f, KindTest, false)
	if rec.Passed || rec.Tests != 3 || rec.Failures != 1 || !slices.Equal(rec.Failed, []string{"pkg.Suite.beta"}) {
		t.Fatalf("record = %+v", rec)
	}
	head := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	if rec.HeadSHA != head || !rec.CleanTree {
		t.Fatalf("head=%s clean=%v, want %s true (build/ is ignored)", rec.HeadSHA, rec.CleanTree, head)
	}
	if strings.Contains(rec.Summary(), "no JUnit reports") {
		t.Fatalf("summary warns although reports were found: %s", rec.Summary())
	}
}

func TestRerunMarksFlaky(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	f.fails(t, "")
	rec := run(t, f, KindTest, true)
	if !rec.Passed || !rec.Rerun || rec.Tests != 3 || len(rec.Failed) != 0 || !slices.Equal(rec.Flaky, []string{"pkg.Suite.beta"}) {
		t.Fatalf("rerun record = %+v", rec)
	}
}

// TestRerunClearsAPackageResultItsPackageOutgrew: a package that produced no
// case at all is recorded as one bracketed case -- gotestjunit's
// "[build failed]" or "[no test results]" -- which no later report can name
// again, so read by name alone it stayed failed for every rerun, a final
// verify among them that follows a fix for that very build. The package's own
// cases speak for it instead. A package that is broken again writes its
// bracketed case afresh, and that one stands.
func TestRerunClearsAPackageResultItsPackageOutgrew(t *testing.T) {
	prev := []string{"pkg.[build failed]", "pkg.Suite.beta", "quiet.[no test results]", "boom.[build failed]"}
	cases := []TestCase{
		{ID: "pkg.Suite.alpha"},
		{ID: "pkg.Suite.beta"},
		{ID: "boom.[build failed]", Failed: true},
	}
	flaky, failed := compareRerun(prev, cases)
	if want := []string{"pkg.[build failed]", "pkg.Suite.beta"}; !slices.Equal(flaky, want) {
		t.Fatalf("flaky = %v, want %v", flaky, want)
	}
	if want := []string{"quiet.[no test results]", "boom.[build failed]"}; !slices.Equal(failed, want) {
		t.Fatalf("failed = %v, want %v", failed, want)
	}
}

// TestRerunKeepsAnIncompletePackage: the rerun command writes the [incomplete]
// case again beside the named test that passed, and a whole test of the package
// clears it.
func TestRerunKeepsAnIncompletePackage(t *testing.T) {
	prev := []string{"pkg.TestB", "pkg.[incomplete]"}
	flaky, failed := compareRerun(prev, []TestCase{{ID: "pkg.TestB"}, {ID: "pkg.[incomplete]", Failed: true}})
	if !slices.Equal(flaky, prev[:1]) || !slices.Equal(failed, prev[1:]) {
		t.Errorf("after a rerun: flaky = %v, failed = %v", flaky, failed)
	}
	flaky, failed = compareRerun(prev, []TestCase{{ID: "pkg.TestA"}, {ID: "pkg.TestB"}})
	if !slices.Equal(flaky, prev) || len(failed) != 0 {
		t.Errorf("after a whole test: flaky = %v, failed = %v", flaky, failed)
	}
}

func TestRerunStillFailing(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	rec := run(t, f, KindTest, true)
	if rec.Passed || len(rec.Flaky) != 0 || !slices.Equal(rec.Failed, []string{"pkg.Suite.beta"}) {
		t.Fatalf("rerun record = %+v", rec)
	}
}

func TestRerunRequiresSameCommit(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	testutil.WriteFiles(t, f.repoDir, map[string]string{"new.txt": "x\n"})
	testutil.Git(t, f.repoDir, "add", "-A")
	testutil.Git(t, f.repoDir, "commit", "--quiet", "-m", "change")
	_, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Stdout: io.Discard, Stderr: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "current commit") {
		t.Fatalf("err = %v", err)
	}
}

func TestTestIgnoresStaleReports(t *testing.T) {
	f := setup(t)
	stale := filepath.Join(f.repoDir, "build", "test-results", "TEST-old.xml")
	testutil.WriteFiles(t, f.repoDir, map[string]string{
		"build/test-results/TEST-old.xml": `<testsuite><testcase classname="old" name="broken"><failure/></testcase></testsuite>`,
	})
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if rec := run(t, f, KindTest, false); !rec.Passed || rec.Tests != 3 {
		t.Fatalf("stale report was counted: %+v", rec)
	}
}

func TestDirtyTreeRecordedForAnyTrackedEdit(t *testing.T) {
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			f := setup(t)
			name := strings.Split(testutil.Git(t, f.repoDir, "ls-files"), "\n")[0]
			testutil.Git(t, f.repoDir, "update-index", flag, name)
			testutil.WriteFiles(t, f.repoDir, map[string]string{name: "edited\n"})
			if rec := run(t, f, KindTest, false); rec.CleanTree {
				t.Fatalf("record = %+v, want a tree that is not clean", rec)
			}
		})
	}
}

func TestDirtyTreeRecorded(t *testing.T) {
	f := setup(t)
	testutil.WriteFiles(t, f.repoDir, map[string]string{"untracked.txt": "x\n"})
	rec := run(t, f, KindTest, false)
	if rec.CleanTree {
		t.Fatal("CleanTree = true with an untracked file")
	}
	if !strings.Contains(rec.Summary(), "not clean") {
		t.Fatalf("summary does not warn about the dirty tree: %s", rec.Summary())
	}
}

func TestRecordsInOrder(t *testing.T) {
	f := setup(t)
	run(t, f, KindBuild, false)
	run(t, f, KindTest, false)
	recs, err := Records(f.stateDir)
	if err != nil || len(recs) != 2 || recs[0].N != 1 || recs[0].Kind != KindBuild || recs[1].Kind != KindTest {
		t.Fatalf("records = %+v, %v", recs, err)
	}
}

func TestRerunCommandQuotes(t *testing.T) {
	got := RerunCommand(config.RerunFailed{Command: "./gradlew test", Each: "--tests {id}"}, []string{"a.B.c", "it's"})
	want := `./gradlew test --tests 'a.B.c' --tests 'it'\''s'`
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// scriptFile stores body as a shell script outside the checkout, so running it
// leaves the tree clean, and returns the command that runs it.
func scriptFile(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return "sh " + path
}

// rerunWith replaces the fixture's rerun command with script.
func rerunWith(t *testing.T, f fixture, script string) {
	t.Helper()
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.RerunFailed = &config.RerunFailed{Command: scriptFile(t, "rerun.sh", script), Each: "{id}"}
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
}

// testWith replaces the fixture's commands.test with script.
func testWith(t *testing.T, f fixture, script string) {
	t.Helper()
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Test = scriptFile(t, "test.sh", script)
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
}

// selection makes the fixture's commands.test record the two variables the
// engine hands it, in a file outside the checkout, and returns that file.
func selection(t *testing.T, f fixture) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "selection")
	testWith(t, f, "printf '%s|%s\\n' \"$FUGARO_VERIFY_BASE\" \"$FUGARO_VERIFY_SCOPE\" > "+shellQuote(out)+"\n")
	return out
}

// selectionAndSuite is selection with the fixture's own suite run after it, so
// the record carries the test cases a comparison needs as well as the selection
// the command saw.
func selectionAndSuite(t *testing.T, f fixture) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "selection")
	testWith(t, f, "printf '%s|%s\\n' \"$FUGARO_VERIFY_BASE\" \"$FUGARO_VERIFY_SCOPE\" > "+shellQuote(out)+"\nsh test.sh\n")
	return out
}

// readSelection is what the command saw: base and scope, either of which may
// be empty.
func readSelection(t *testing.T, out string) (base, scope string) {
	t.Helper()
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	base, scope, ok := strings.Cut(strings.TrimSpace(string(data)), "|")
	if !ok {
		t.Fatalf("the command recorded %q, want base|scope", data)
	}
	return base, scope
}

// readRerun is what a failed verify's rerun command saw: the base and scope it
// was handed and the test ids it was given, space-joined.
func readRerun(t *testing.T, out string) (base, scope, args string) {
	t.Helper()
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(strings.TrimSpace(string(data)), "|", 3)
	if len(parts) != 3 {
		t.Fatalf("the rerun command recorded %q, want base|scope|args", data)
	}
	return parts[0], parts[1], parts[2]
}

// commit makes a commit so HEAD moves past the record measured before it.
func commit(t *testing.T, f fixture, name string) {
	t.Helper()
	testutil.WriteFiles(t, f.repoDir, map[string]string{name: "x\n"})
	testutil.Git(t, f.repoDir, "add", "-A")
	testutil.Git(t, f.repoDir, "commit", "--quiet", "-m", name)
}

// TestVerifyPassesTheLastPassingHeadAsBase: an in-between test verify is told
// to measure the change from the head of the last passing test record on a
// commit this HEAD contains, and that its scope is `since`.
func TestVerifyPassesTheLastPassingHeadAsBase(t *testing.T) {
	f := setup(t)
	run(t, f, KindTest, false)
	passing := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commit(t, f, "change.txt")

	out := selection(t, f)
	rec := run(t, f, KindTest, false)
	base, scope := readSelection(t, out)
	if base != passing || scope != string(ScopeSince) {
		t.Fatalf("the command saw base=%q scope=%q, want %q and %q", base, scope, passing, ScopeSince)
	}
	if rec.Scope != ScopeSince {
		t.Fatalf("record scope = %q, want %q", rec.Scope, ScopeSince)
	}
	if rec.BaseSHA == nil || *rec.BaseSHA != passing {
		t.Fatalf("record base = %v, want the last passing head the command was handed, %q", rec.BaseSHA, passing)
	}
}

// TestVerifyBaseIsTheLastPassingRecordNotTheLastOne: a failing test record
// newer than the passing one is no place to measure from, so the search walks
// past it to the commit that did pass. The retry is what turns that failing
// record into a base in its own right, so this is the fallback a repository
// without commands.rerun_failed keeps.
func TestVerifyBaseIsTheLastPassingRecordNotTheLastOne(t *testing.T) {
	f := setup(t)
	run(t, f, KindTest, false)
	passing := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commit(t, f, "change.txt")
	f.fails(t, "beta")
	if rec := run(t, f, KindTest, false); rec.Passed {
		t.Fatal("the fixture test passed although beta was set to fail")
	}
	f.noRerun(t)
	commit(t, f, "later.txt")

	out := selection(t, f)
	run(t, f, KindTest, false)
	if base, _ := readSelection(t, out); base != passing {
		t.Fatalf("the command saw base=%q, want the passing record's head %q", base, passing)
	}
}

// TestVerifyWithoutAPriorRecordSetsNoBase: with nothing that passed to measure
// from, the base is empty — which is what a command reads as "measure from the
// base branch" — and the scope still says the verify was an in-between one.
func TestVerifyWithoutAPriorRecordSetsNoBase(t *testing.T) {
	f := setup(t)
	out := selection(t, f)
	rec := run(t, f, KindTest, false)
	base, scope := readSelection(t, out)
	if base != "" || scope != string(ScopeSince) {
		t.Fatalf("the command saw base=%q scope=%q, want no base and %q", base, scope, ScopeSince)
	}
	if rec.Scope != ScopeSince {
		t.Fatalf("record scope = %q, want %q", rec.Scope, ScopeSince)
	}
	// The record names the command's own answer, so a reader can chain it
	// without reading the words: empty is a measurement of the whole change
	// (D3503, TV6), which is a different thing from no base at all.
	if rec.BaseSHA == nil || *rec.BaseSHA != "" {
		t.Fatalf("record base = %v, want an empty base the command was handed, present and not nil", rec.BaseSHA)
	}
}

// TestVerifyWithNoPassingHeadHandsTheFrozenBase: an in-between verify with
// nothing that passed to measure from measured the whole change, and a command
// handed no base answers with one of its own — this repository's own falls back
// to origin/<base>, a ref the agent writes (test-shards F14). So the command is
// handed the commit bootstrap froze instead — the same base the final verify is
// handed (D3981) — and the record names it in base_sha (F7).
func TestVerifyWithNoPassingHeadHandsTheFrozenBase(t *testing.T) {
	f := setup(t)
	frozen := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commit(t, f, "change.txt")

	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.BaseSHA = frozen
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	// The ref a command would fall back to, moved onto the work: nothing this
	// verify hands its command may move with a ref the agent writes.
	testutil.Git(t, f.repoDir, "update-ref", "refs/remotes/origin/main", "HEAD")

	out := selection(t, f)
	rec := run(t, f, KindTest, false)
	base, scope := readSelection(t, out)
	if base != frozen || scope != string(ScopeSince) {
		t.Fatalf("the command saw base=%q scope=%q, want the frozen base %q and %q", base, scope, frozen, ScopeSince)
	}
	if rec.BaseSHA == nil || *rec.BaseSHA != frozen {
		t.Fatalf("record base = %v, want the frozen base the command was handed", rec.BaseSHA)
	}
}

// TestVerifyBaseSkipsARecordOffTheBranch: a passing record an amend left
// behind measures a tree this HEAD no longer contains, so it is skipped and
// the command is handed no base at all.
func TestVerifyBaseSkipsARecordOffTheBranch(t *testing.T) {
	f := setup(t)
	commit(t, f, "change.txt")
	run(t, f, KindTest, false)
	// A message the amend changes is what makes it a different commit: the
	// same tree and message within one second would hash to the record's own
	// head and prove nothing.
	testutil.Git(t, f.repoDir, "commit", "--quiet", "--amend", "-m", "amended")

	out := selection(t, f)
	run(t, f, KindTest, false)
	if base, scope := readSelection(t, out); base != "" || scope != string(ScopeSince) {
		t.Fatalf("the command saw base=%q scope=%q, want the off-branch record skipped", base, scope)
	}
}

// TestVerifyFinalSetsScopeRun: the run's final verify measures the whole
// change against the base branch, so it is told so and is handed the base SHA
// bootstrap froze (D3981) rather than the empty base of an in-between verify.
func TestVerifyFinalSetsScopeRun(t *testing.T) {
	f := setup(t)
	run(t, f, KindTest, false)
	commit(t, f, "change.txt")
	baseSHA := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")

	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.BaseSHA = baseSHA
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}

	out := selection(t, f)
	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Final: true, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	base, scope := readSelection(t, out)
	if base != baseSHA || scope != string(ScopeRun) {
		t.Fatalf("the command saw base=%q scope=%q, want the settings' base %q and %q", base, scope, baseSHA, ScopeRun)
	}
	if rec.Scope != ScopeRun || !rec.Passed {
		t.Fatalf("record = %+v, want a passing record of scope %q", rec, ScopeRun)
	}
	if rec.BaseSHA == nil || *rec.BaseSHA != baseSHA {
		t.Fatalf("record base = %v, want the base branch commit the command was handed, %q", rec.BaseSHA, baseSHA)
	}
}

// TestVerifyFinalOnlyAppliesToATestRun: only a test measures a selection, so
// --final is refused for build and lint, and for a rerun, which runs the
// previous run's failures and no selection of its own.
func TestVerifyFinalOnlyAppliesToATestRun(t *testing.T) {
	f := setup(t)
	for _, c := range []struct {
		kind  Kind
		rerun bool
		want  string
	}{
		{KindBuild, false, "--final only applies to test"},
		{KindLint, false, "--final only applies to test"},
		{KindTest, true, "--final does not apply to --rerun-failed"},
	} {
		_, err := Run(context.Background(), Options{
			StateDir: f.stateDir, Kind: c.kind, Rerun: c.rerun, Final: true, Stdout: io.Discard, Stderr: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("--final with %s rerun=%v: err = %v, want %q", c.kind, c.rerun, err, c.want)
		}
	}
}

// TestVerifyRerunMakesTheFailuresItsSelection: a rerun runs the tests that
// failed rather than a selection of its own, but it is a selection all the
// same — what it measures is the failure list, so it is handed what the failing
// record measured from and its scope, and its record names both the failures it
// re-ran and what it measured. The failing record here is a `since` one, so the
// rerun keeps `since` rather than claiming `retry`: `retry` stands for the whole
// change only when the verify it clears the failures of does, and a rerun of a
// `since` (or `failed`) record would otherwise count as the final commit's
// verified test (latestVerifiedTest, internal/runner). This is what changed in
// the old TestVerifyRerunMakesNoSelectionOfItsOwn, which pinned the opposite: a
// rerun was handed neither variable and recorded no scope, and the step after a
// failure had nothing to measure from but the whole change (D3501, run 9c22).
//
// The base is what that record was handed, not the commit it ran on (D3503,
// TV6): clearing a `since` verify's failures accounts for the change since
// that verify's own base, which is the link a commit's verification is read
// from. Here the failing record had no passing record to measure from, so its
// base is empty and the rerun is handed the whole change — the pair of records
// is the chain's end.
func TestVerifyRerunMakesTheFailuresItsSelection(t *testing.T) {
	f := setup(t)
	// The case an agent's own `fugaro verify` puts a rerun in: the outer verify's
	// choice is already in the environment, and the rerun must not pass it on.
	t.Setenv(EnvScope, string(ScopeSince))
	t.Setenv(EnvBase, strings.Repeat("a", 40))
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	failing := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	out := filepath.Join(t.TempDir(), "selection")
	rerunWith(t, f, "printf '%s|%s\\n' \"$FUGARO_VERIFY_BASE\" \"$FUGARO_VERIFY_SCOPE\" > "+shellQuote(out)+"\n")
	// The environment carries the pair an outer verify left, which is the
	// environment this process has when the verify step's own test run is what
	// started this test: the rerun must still be handed neither.
	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Rerun: true, Stdout: io.Discard, Stderr: io.Discard,
		Env: append(os.Environ(), inheritedSelection...),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Rerun {
		t.Fatalf("record = %+v, want a rerun", rec)
	}
	if base, scope := readSelection(t, out); base != "" || scope != string(ScopeSince) {
		t.Fatalf("the rerun command saw base=%q scope=%q, want no base — the failing record had none — and %q", base, scope, ScopeSince)
	}
	if rec.Scope != ScopeSince || !slices.Equal(rec.Retried, []string{"pkg.Suite.beta"}) {
		t.Fatalf("rerun record = %+v, want scope %q retrying the failed test", rec, ScopeSince)
	}
	if rec.HeadSHA != failing {
		t.Fatalf("rerun record head = %q, want the commit it ran on, %q", rec.HeadSHA, failing)
	}
	if rec.BaseSHA == nil || *rec.BaseSHA != "" {
		t.Fatalf("rerun record base = %v, want the failing record's own base, which was empty", rec.BaseSHA)
	}
	if rec.Selection != selectionFailed {
		t.Fatalf("rerun record selection = %q, want %q", rec.Selection, selectionFailed)
	}
}

// TestVerifyRerunOfAFailedRecordIsNotVerified: a rerun of a between-rounds
// `failed` verify keeps the scope `failed` instead of claiming `retry`. Its
// failures are not the whole change's — the change since the failing head was
// never run — so clearing them does not make the commit verified, and the
// record must never be read as the final commit's verified test
// (latestVerifiedTest, internal/runner). The record still names the failures it
// re-ran and what it measured.
func TestVerifyRerunOfAFailedRecordIsNotVerified(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	commit(t, f, "fix.txt")
	// The fix round re-runs the failure and it still fails, so the rerun has a
	// failure to re-run on this same commit.
	if rec := run(t, f, KindTest, false); rec.Scope != ScopeFailed {
		t.Fatalf("the fix round = %+v, want scope %q", rec, ScopeFailed)
	}

	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Rerun: true, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Rerun || !slices.Equal(rec.Retried, []string{"pkg.Suite.beta"}) {
		t.Fatalf("rerun record = %+v, want a rerun of the failed test", rec)
	}
	if rec.Scope != ScopeFailed {
		t.Fatalf("rerun record scope = %q, want %q: a rerun of a failed-only verify never stands for the whole change", rec.Scope, ScopeFailed)
	}
	if rec.Selection != selectionFailed {
		t.Fatalf("rerun record selection = %q, want %q", rec.Selection, selectionFailed)
	}
}

// TestVerifyRerunOfAWholeChangeRecordRetries: the rerun keeps `retry` — the
// scope that stands for the whole change — only when the record it clears the
// failures of did: the run's last verify (`run`) failed, so its rerun leaves
// the failures the only tests unaccounted for and the commit verified.
func TestVerifyRerunOfAWholeChangeRecordRetries(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	if rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Final: true, Stdout: io.Discard, Stderr: io.Discard,
	}); err != nil || rec.Scope != ScopeRun {
		t.Fatalf("the run's last verify = %+v (err %v), want scope %q", rec, err, ScopeRun)
	}
	f.fails(t, "")

	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Rerun: true, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Scope != ScopeRetry {
		t.Fatalf("rerun record scope = %q, want %q: the whole change was verified before the rerun", rec.Scope, ScopeRetry)
	}
	if !rec.Passed || !slices.Equal(rec.Flaky, []string{"pkg.Suite.beta"}) {
		t.Fatalf("rerun record = %+v, want the failure cleared and flaky", rec)
	}
}

// TestVerifyFailedOnlyBetweenRounds: between fix rounds a test verify that
// follows a failure on an earlier head runs commands.rerun_failed on the failed
// IDs and nothing else — the repository's own test command does not run — and
// records the scope `failed` with the selection the failures are. The record
// must not stand for the whole change: the change since the failing head was
// never run (latestVerifiedTest, internal/runner).
func TestVerifyFailedOnlyBetweenRounds(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	failing := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commit(t, f, "fix.txt")
	f.fails(t, "")

	// The repository's own test command must not run: a marker proves it. The
	// rerun command records the ids and the selection it was handed.
	ranTest := filepath.Join(t.TempDir(), "ran-test")
	testWith(t, f, "touch "+shellQuote(ranTest)+"\n")
	out := filepath.Join(t.TempDir(), "rerun")
	rerunWith(t, f, "printf '%s|%s|%s\\n' \"$FUGARO_VERIFY_BASE\" \"$FUGARO_VERIFY_SCOPE\" \"$*\" > "+shellQuote(out)+"\n")

	rec := run(t, f, KindTest, false)
	if rec.Scope != ScopeFailed {
		t.Fatalf("record scope = %q, want %q", rec.Scope, ScopeFailed)
	}
	if !slices.Equal(rec.Retried, []string{"pkg.Suite.beta"}) {
		t.Fatalf("record retried = %v, want the failed test", rec.Retried)
	}
	if rec.Selection != selectionFailed {
		t.Fatalf("record selection = %q, want %q", rec.Selection, selectionFailed)
	}
	if _, err := os.Stat(ranTest); err == nil {
		t.Fatal("the repository's own test command ran in a fix round, which re-runs only the failures")
	}
	base, scope, args := readRerun(t, out)
	if scope != string(ScopeFailed) || base != failing {
		t.Fatalf("the rerun command saw base=%q scope=%q, want %q and %q", base, scope, failing, ScopeFailed)
	}
	if args != "pkg.Suite.beta" {
		t.Fatalf("the rerun command was handed %q, want only the failed test", args)
	}
}

// TestVerifyFlakyIsNotFixed: a test that failed the first verify and passes the
// fix round's re-run is recorded flaky, never silently dropped as fixed — the
// record names it so a reader sees a flake was tolerated, and it is not left in
// the failures.
func TestVerifyFlakyIsNotFixed(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	commit(t, f, "fix.txt")
	f.fails(t, "")

	rec := run(t, f, KindTest, false)
	if rec.Scope != ScopeFailed {
		t.Fatalf("record scope = %q, want %q", rec.Scope, ScopeFailed)
	}
	if !slices.Equal(rec.Flaky, []string{"pkg.Suite.beta"}) {
		t.Fatalf("flaky = %v, want the test that failed before and passes now", rec.Flaky)
	}
	if slices.Contains(rec.Failed, "pkg.Suite.beta") {
		t.Fatalf("a test that failed before and passes now is still failed: %+v", rec)
	}
	if !rec.Passed {
		t.Fatalf("record = %+v, want the re-run failure cleared", rec)
	}
}

// TestVerifyPackageFailureRerunsPackage: a package-level id — "[build failed]"
// or "[no test results]", what a package that never produced a case writes —
// goes to commands.rerun_failed exactly as the record holds it, in the
// gotestjunit shape, and that command is what re-runs the package (scripts/
// verify-rerun.sh parses the bracketed id). The id names no case a later report
// can carry, so only a fresh case of that package clears it (compareRerun);
// here the re-run writes the package's case, and the bracketed result reads
// flaky rather than failed.
func TestVerifyPackageFailureRerunsPackage(t *testing.T) {
	f := setup(t)
	failing := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	if err := writeRecord(f.stateDir, &Record{
		Kind: KindTest, HeadSHA: failing, CleanTree: true, ExitCode: 1, Passed: false,
		Tests: 1, Failures: 1, Failed: []string{"pkg.[build failed]"},
	}); err != nil {
		t.Fatal(err)
	}
	commit(t, f, "fix.txt")

	out := filepath.Join(t.TempDir(), "rerun")
	rerunWith(t, f, "printf '%s' \"$*\" > "+shellQuote(out)+"\n"+
		"mkdir -p build/test-results\n"+
		"printf '%s\\n' '<testsuite name=\"suite\"><testcase classname=\"pkg.Suite\" name=\"alpha\"/></testsuite>' > build/test-results/TEST-rerun.xml\n")

	rec := run(t, f, KindTest, false)
	if rec.Scope != ScopeFailed {
		t.Fatalf("record scope = %q, want %q", rec.Scope, ScopeFailed)
	}
	argsData, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(argsData)); got != "pkg.[build failed]" {
		t.Fatalf("the rerun command was handed %q, want the raw gotestjunit id the record holds", got)
	}
	if !slices.Equal(rec.Flaky, []string{"pkg.[build failed]"}) || len(rec.Failed) != 0 {
		t.Fatalf("record = %+v, want the build-failed package cleared and flaky", rec)
	}
}

// TestVerifyRetryNeedsAChangeSinceTheFailingRecord: a failure on the current
// commit has nothing committed since it, so a fix round re-running only the
// failures would measure nothing. The verify then runs the repository's own
// test command, the selection it would have run before a failing step could
// hand it anything, and re-runs the failures by name not at all.
func TestVerifyRetryNeedsAChangeSinceTheFailingRecord(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	marker := filepath.Join(t.TempDir(), "delta")
	testWith(t, f, "touch "+shellQuote(marker)+"\n")
	f.fails(t, "")

	rec := run(t, f, KindTest, false)
	if rec.Scope != ScopeSince || len(rec.Retried) != 0 {
		t.Fatalf("record = %+v, want no retry from a record on this commit", rec)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the repository's own test command did not run")
	}
}

// TestVerifyFinalOnTheFailingRecordsCommitRunsTheWholeSelection: the same
// holds for the run's last verify, which is the one the tests of
// internal/runner's log tail read: with the failing record on the final commit
// its command is the repository's own, so the tail in the draft report is the
// suite's output rather than a re-run of the failures.
func TestVerifyFinalOnTheFailingRecordsCommitRunsTheWholeSelection(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	marker := filepath.Join(t.TempDir(), "delta")
	testWith(t, f, "touch "+shellQuote(marker)+"\n")
	f.fails(t, "")

	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Final: true, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Scope != ScopeRun || len(rec.Retried) != 0 {
		t.Fatalf("record = %+v, want the whole change and no retry", rec)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the repository's own test command did not run")
	}
}

// TestVerifyFinalAfterFailureIsFullScope: the run's last verify runs the whole
// change against the base branch even after an earlier verify failed, so "tests
// passed on the final commit" stays a statement about the whole selection
// (latestVerifiedTest, internal/runner). It re-runs nothing by name — the
// record's Retried is empty — but a test that failed earlier and passes now is
// still recorded flaky.
func TestVerifyFinalAfterFailureIsFullScope(t *testing.T) {
	f := setup(t)
	// The failing record on an earlier head re-ran one failure by name, so it
	// counts one test. The final verify runs the whole three-test selection, so
	// its counts are that selection's, never the earlier record's.
	failing := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	if err := writeRecord(f.stateDir, &Record{
		Kind: KindTest, HeadSHA: failing, CleanTree: true, ExitCode: 1, Passed: false,
		Tests: 1, Failures: 1, Failed: []string{"pkg.Suite.beta"},
	}); err != nil {
		t.Fatal(err)
	}
	commit(t, f, "fix.txt")
	f.fails(t, "")

	out := selectionAndSuite(t, f)
	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Final: true, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if base, scope := readSelection(t, out); base != "" || scope != string(ScopeRun) {
		t.Fatalf("the command saw base=%q scope=%q, want the whole selection and %q", base, scope, ScopeRun)
	}
	if rec.Scope != ScopeRun {
		t.Fatalf("record scope = %q, want %q", rec.Scope, ScopeRun)
	}
	if len(rec.Retried) != 0 {
		t.Fatalf("the final verify re-ran failures by name: %v", rec.Retried)
	}
	if rec.Tests != 3 {
		t.Fatalf("record tests = %d, want the whole selection's 3, not the earlier failing record's count", rec.Tests)
	}
	if !slices.Equal(rec.Flaky, []string{"pkg.Suite.beta"}) {
		t.Fatalf("record flaky = %v, want the test that failed before and passes now, never dropped as fixed", rec.Flaky)
	}
	if !rec.Passed {
		t.Fatalf("record = %+v, want the full selection to pass", rec)
	}
}

// TestVerifySinceSkipsAFailedRecord: a passing failed-only record certified the
// failures it re-ran, not the change since the failing record's head, so a
// later in-between verify measures from the last head whose tree was certified
// as a whole and never from the failed-only record — otherwise the fix
// committed after the failure would be short by the tests it changed.
func TestVerifySinceSkipsAFailedRecord(t *testing.T) {
	f := setup(t)
	// The last whole-change head: an in-between verify that passes.
	run(t, f, KindTest, false)
	passing := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commit(t, f, "one.txt")
	// A change that fails, on its own head.
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	commit(t, f, "fix.txt")
	// The fix round re-runs only the failure and passes.
	f.fails(t, "")
	if rec := run(t, f, KindTest, false); rec.Scope != ScopeFailed || !rec.Passed {
		t.Fatalf("the fix round = %+v, want a passing record of scope %q", rec, ScopeFailed)
	}
	commit(t, f, "two.txt")

	out := selection(t, f)
	run(t, f, KindTest, false)
	if base, scope := readSelection(t, out); base != passing || scope != string(ScopeSince) {
		t.Fatalf("the command saw base=%q scope=%q, want the certified head %q and %q", base, scope, passing, ScopeSince)
	}
}

// TestVerifyWithoutARerunCommandMakesNoRetry: a repository that cannot re-run
// a failure makes no failed-only verify, so the verify after one measures the
// change since the last passing record the way it always did.
func TestVerifyWithoutARerunCommandMakesNoRetry(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	f.noRerun(t)
	commit(t, f, "change.txt")

	out := selection(t, f)
	rec := run(t, f, KindTest, false)
	if base, scope := readSelection(t, out); scope != string(ScopeSince) {
		t.Fatalf("the command saw base=%q scope=%q, want no failed-only verify (scope %q)", base, scope, ScopeSince)
	}
	if rec.Scope != ScopeSince || len(rec.Retried) != 0 {
		t.Fatalf("record = %+v, want no failed-only verify", rec)
	}
}

// TestVerifyRetryRequiresTheFailingRecordOnTheBranch: a failing record an
// amend left off the branch names a commit this HEAD no longer contains, so the
// fix round cannot follow it and the failed-only verify does not happen.
func TestVerifyRetryRequiresTheFailingRecordOnTheBranch(t *testing.T) {
	f := setup(t)
	commit(t, f, "change.txt")
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	f.fails(t, "")
	testutil.Git(t, f.repoDir, "commit", "--quiet", "--amend", "-m", "amended")

	rec := run(t, f, KindTest, false)
	if rec.Scope != ScopeSince || len(rec.Retried) != 0 {
		t.Fatalf("record = %+v, want no retry from a record off the branch", rec)
	}
}

// inheritedSelection is what an outer verify leaves in a command's
// environment: a base commit and a scope. A command that makes no selection of
// its own must never see either.
var inheritedSelection = []string{
	EnvBase + "=0123456789012345678901234567890123456789",
	EnvScope + "=" + string(ScopeRun),
}

// TestVerifyBuildMakesNoSelectionOfItsOwn: a build chooses nothing, so the
// pair an outer verify left in the environment reaches neither its command nor
// its record.
func TestVerifyBuildMakesNoSelectionOfItsOwn(t *testing.T) {
	f := setup(t)
	out := filepath.Join(t.TempDir(), "selection")
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Build = scriptFile(t, "build.sh", "printf '%s|%s\\n' \"$FUGARO_VERIFY_BASE\" \"$FUGARO_VERIFY_SCOPE\" > "+shellQuote(out)+"\n")
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindBuild, Stdout: io.Discard, Stderr: io.Discard,
		Env: append(os.Environ(), inheritedSelection...),
	})
	if err != nil {
		t.Fatal(err)
	}
	if base, scope := readSelection(t, out); base != "" || scope != "" {
		t.Fatalf("the build command saw base=%q scope=%q, want neither", base, scope)
	}
	if rec.Scope != "" {
		t.Fatalf("build record scope = %q, want none", rec.Scope)
	}
}

// TestVerifyLintMakesNoSelectionOfItsOwn: a lint chooses nothing, so the pair
// an outer verify left in the environment reaches neither its command nor its
// record.
func TestVerifyLintMakesNoSelectionOfItsOwn(t *testing.T) {
	f := setup(t)
	out := filepath.Join(t.TempDir(), "selection")
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Lint = scriptFile(t, "lint.sh", "printf '%s|%s\\n' \"$FUGARO_VERIFY_BASE\" \"$FUGARO_VERIFY_SCOPE\" > "+shellQuote(out)+"\n")
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindLint, Stdout: io.Discard, Stderr: io.Discard,
		Env: append(os.Environ(), inheritedSelection...),
	})
	if err != nil {
		t.Fatal(err)
	}
	if base, scope := readSelection(t, out); base != "" || scope != "" {
		t.Fatalf("the lint command saw base=%q scope=%q, want neither", base, scope)
	}
	if rec.Scope != "" {
		t.Fatalf("lint record scope = %q, want none", rec.Scope)
	}
}

// TestVerifySelectionSurvivesAnInheritedOne: a verify an outer verify started
// must hand its command its own base and scope, never the ones the outer one
// left in the environment.
func TestVerifySelectionSurvivesAnInheritedOne(t *testing.T) {
	f := setup(t)
	out := selection(t, f)
	_, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Stdout: io.Discard, Stderr: io.Discard,
		Env: append(os.Environ(), EnvBase+"=0123456789012345678901234567890123456789", EnvScope+"="+string(ScopeRun)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if base, scope := readSelection(t, out); base != "" || scope != string(ScopeSince) {
		t.Fatalf("the command saw base=%q scope=%q, want this verify's own answer", base, scope)
	}
}

// TestRerunSkippedIsNotFlaky: a previously failed test that the rerun
// reports as skipped never actually re-ran, so it must stay failed rather
// than be counted as a flaky pass.
func TestRerunSkippedIsNotFlaky(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	rerunWith(t, f, `mkdir -p build/test-results
echo '<testsuite><testcase classname="pkg.Suite" name="beta"><skipped/></testcase></testsuite>' > build/test-results/TEST-suite.xml
`)
	rec := run(t, f, KindTest, true)
	if rec.Passed || len(rec.Flaky) != 0 || !slices.Equal(rec.Failed, []string{"pkg.Suite.beta"}) {
		t.Fatalf("rerun record = %+v", rec)
	}
}

// TestRerunWithoutReportsFailsClosed: a rerun that exits 0 but leaves no
// fresh reports proves nothing, so every previous failure stays failed.
func TestRerunWithoutReportsFailsClosed(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	run(t, f, KindTest, false)
	rerunWith(t, f, "exit 0\n")
	rec := run(t, f, KindTest, true)
	if rec.Passed || len(rec.Flaky) != 0 || !slices.Equal(rec.Failed, []string{"pkg.Suite.beta"}) {
		t.Fatalf("rerun record = %+v", rec)
	}
}

// TestTestWithoutReportsWarns: a test run that leaves no fresh reports says
// so in its summary, since its counts are then meaningless.
func TestTestWithoutReportsWarns(t *testing.T) {
	f := setup(t)
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Test = "true"
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	rec := run(t, f, KindTest, false)
	if want := "no JUnit reports found under build/test-results/*.xml"; !strings.Contains(rec.Summary(), want) {
		t.Fatalf("summary %q lacks %q", rec.Summary(), want)
	}
}

// TestTestWithoutDeclaredReportsSaysSo: a workflow that named no report paths
// was handed config.DefaultReports, whose Java-shaped globs it never wrote, so
// the warning has to say what is the case rather than name a scan nobody
// configured.
func TestTestWithoutDeclaredReportsSaysSo(t *testing.T) {
	f := setup(t)
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Test, s.Reports, s.ReportsDeclared = "true", config.DefaultReports(), false
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	summary := run(t, f, KindTest, false).Summary()
	if want := "this workflow declares no test report paths, so the record carries no test counts"; !strings.Contains(summary, want) {
		t.Fatalf("summary %q lacks %q", summary, want)
	}
	if strings.Contains(summary, "no JUnit reports found under") {
		t.Fatalf("summary names report globs the workflow never declared: %s", summary)
	}
}

// TestTimeoutKillsWithinGrace: a verify command that ignores SIGTERM is
// SIGKILLed after a grace shorter than the agent group's 10s, so that when
// the agent's stage is killed, `fugaro verify` still has time to kill its own
// test group before it is itself SIGKILLed.
func TestTimeoutKillsWithinGrace(t *testing.T) {
	f := setup(t)
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Test, s.TimeoutS = "trap '' TERM; sleep 30", 1
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	rec := run(t, f, KindTest, false)
	if d := time.Since(start); d >= 10*time.Second {
		t.Fatalf("verify took %s to kill a SIGTERM-ignoring command; want under the agent's 10s grace", d)
	}
	if !rec.TimedOut || rec.Passed {
		t.Fatalf("record = %+v", rec)
	}
}

func TestLogTailKeepsLastOutput(t *testing.T) {
	f := setup(t)
	err := WriteSettings(f.stateDir, Settings{
		RepoDir: f.repoDir, Test: "sh test.sh", Reports: []string{"build/test-results/*.xml"}, TimeoutS: 60,
		// One pipe for both streams: separate stdout and stderr pipes are
		// copied concurrently, so their relative order in the tail is not
		// deterministic (TestLogTailCapturesStderr covers stderr alone).
		Build: `exec 2>&1; i=0; while [ $i -lt 100 ]; do echo "step $i"; i=$((i+1)); done; echo "error: boom" >&2; exit 1`,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := run(t, f, KindBuild, false)
	tail, err := LogTail(f.stateDir, rec.N)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(tail, "\n")
	if len(lines) != 40 || lines[len(lines)-1] != "error: boom" || lines[0] != "step 61" {
		t.Fatalf("tail has %d lines, first %q, last %q", len(lines), lines[0], lines[len(lines)-1])
	}
	// The tail is stored beside the records, not among them, so numbering
	// and Records are unaffected.
	if rec2 := run(t, f, KindBuild, false); rec2.N != 2 {
		t.Fatalf("second record N = %d, want 2", rec2.N)
	}
	if recs, err := Records(f.stateDir); err != nil || len(recs) != 2 {
		t.Fatalf("records = %+v, %v", recs, err)
	}
}

func TestLogTailCapturesStderr(t *testing.T) {
	f := setup(t)
	err := WriteSettings(f.stateDir, Settings{
		RepoDir: f.repoDir, Test: "sh test.sh", Reports: []string{"build/test-results/*.xml"}, TimeoutS: 60,
		Build: `echo "error: boom" >&2; exit 1`,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := run(t, f, KindBuild, false)
	if tail, err := LogTail(f.stateDir, rec.N); err != nil || tail != "error: boom" {
		t.Fatalf("tail = %q, %v; want the stderr line", tail, err)
	}
}

func TestLogTailMissingIsEmpty(t *testing.T) {
	if tail, err := LogTail(t.TempDir(), 7); err != nil || tail != "" {
		t.Fatalf("tail = %q, %v", tail, err)
	}
}

func TestClearStateRemovesLogs(t *testing.T) {
	f := setup(t)
	rec := run(t, f, KindBuild, false)
	if err := ClearState(f.stateDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(logPath(f.stateDir, rec.N)); !os.IsNotExist(err) {
		t.Fatalf("verify log survived ClearState: %v", err)
	}
}

// TestLogTailKeepsLongLines checks that stored lines are not clipped to the
// published width: the runner redacts them first and clips them after, so
// a secret straddling the published cut is still redacted whole.
func TestLogTailKeepsLongLines(t *testing.T) {
	f := setup(t)
	err := WriteSettings(f.stateDir, Settings{
		RepoDir: f.repoDir, Test: "sh test.sh", Reports: []string{"build/test-results/*.xml"}, TimeoutS: 60,
		Build: `printf '%01000d\n' 0; exit 1`,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := run(t, f, KindBuild, false)
	tail, err := LogTail(f.stateDir, rec.N)
	if err != nil {
		t.Fatal(err)
	}
	if tail != strings.Repeat("0", 1000) {
		t.Fatalf("tail is %d bytes, want the whole 1000-byte line", len(tail))
	}
}

func withFrozenBase(t *testing.T, f fixture) string {
	t.Helper()
	frozen := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.BaseSHA = frozen
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	return frozen
}

func runnerRun(t *testing.T, f fixture, o Options) Record {
	t.Helper()
	o.StateDir, o.Kind, o.Runner, o.Stdout, o.Stderr = f.stateDir, KindTest, true, io.Discard, io.Discard
	rec, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestARecordCarriesItsBase(t *testing.T) {
	f := setup(t)
	frozen := withFrozenBase(t, f)
	commit(t, f, "a.txt")
	first := run(t, f, KindTest, false)
	if first.BaseSHA == nil || *first.BaseSHA != frozen {
		t.Fatalf("first base = %v, want %q", first.BaseSHA, frozen)
	}
	commit(t, f, "b.txt")
	second := run(t, f, KindTest, false)
	if second.BaseSHA == nil || *second.BaseSHA != first.HeadSHA {
		t.Fatalf("second base = %v, want the first record's head %q", second.BaseSHA, first.HeadSHA)
	}
}

func TestAForgedRecordFileDoesNotSetTheBase(t *testing.T) {
	f := setup(t)
	frozen := withFrozenBase(t, f)
	commit(t, f, "a.txt")
	head := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	if err := writeRecord(f.stateDir, &Record{Kind: KindTest, Passed: true, CleanTree: true, HeadSHA: head, Scope: ScopeRun}); err != nil {
		t.Fatal(err)
	}
	rec := runnerRun(t, f, Options{})
	if rec.BaseSHA == nil || *rec.BaseSHA != frozen {
		t.Fatalf("base = %v, want the frozen %q, not the forged record's head", rec.BaseSHA, frozen)
	}
}

func TestAFailedScopeRecordKeepsItsOwnBase(t *testing.T) {
	f := setup(t)
	withFrozenBase(t, f)
	f.fails(t, "beta")
	failed := run(t, f, KindTest, false)
	commit(t, f, "fix.txt")
	rec := runnerRun(t, f, Options{Held: []Record{failed}})
	if rec.Scope != ScopeFailed || rec.BaseSHA == nil || *rec.BaseSHA != failed.HeadSHA {
		t.Fatalf("record = scope %q base %v, want %q based on %q", rec.Scope, rec.BaseSHA, ScopeFailed, failed.HeadSHA)
	}
}

func TestARerunTakesItsPreviousRecordFromHeld(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	failed := run(t, f, KindTest, false)
	// The record file names the failure, yet the runner reads only Held.
	if _, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Runner: true, Stdout: io.Discard, Stderr: io.Discard}); err == nil {
		t.Fatal("a runner rerun with nothing held ran")
	}
	rec := runnerRun(t, f, Options{Rerun: true, Held: []Record{failed}})
	if !rec.Rerun || !slices.Equal(rec.Retried, []string{"pkg.Suite.beta"}) {
		t.Fatalf("record = %+v, want a rerun of the held failure", rec)
	}
}

func TestARerunCarriesItsPreviousBase(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	failed := run(t, f, KindTest, false)
	other := "0123456789abcdef"
	failed.Scope, failed.BaseSHA = ScopeRun, &other
	rec := runnerRun(t, f, Options{Rerun: true, Held: []Record{failed}})
	if rec.BaseSHA == nil || *rec.BaseSHA != other {
		t.Fatalf("rerun base = %v, want the previous record's %q", rec.BaseSHA, other)
	}
}
