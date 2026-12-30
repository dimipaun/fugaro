package runner_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/verify"
)

// The owner's ruling of 2026-12-04 is that flakes are a reality, so the run's
// own last verify (finalVerify, gate.go) tolerates one: it makes at most two
// attempts, re-running the failed tests through commands.rerun_failed and
// re-running the selection once when the suite was still going when its clock
// ran out. These tests drive whole runs whose own test script decides its
// answer, which is the only way to see the two attempts: the fixture's fails
// file is the same on both.
//
// The script reads FUGARO_VERIFY_SCOPE, which is what tells the three
// selections apart — "run" is the run's last verify, "retry" a rerun of the
// tests that failed in it, "since" a stage's own verify.

// flakeSuite is the fixture's suite as a shell fragment: alpha, beta and gamma
// in class pkg.Suite, reported to build/test-results, with "$fails" naming the
// ones that fail. Arguments, when there are any, are the test IDs a rerun hands
// it, the fixture's own rule.
const flakeSuite = `tests="alpha beta gamma"
if [ $# -gt 0 ]; then
  tests=""
  for id in "$@"; do tests="$tests ${id##*.}"; done
fi
mkdir -p build/test-results
out=build/test-results/TEST-suite.xml
status=0
echo '<testsuite name="suite">' > "$out"
for t in $tests; do
  case " $fails " in
    *" $t "*) echo "<testcase classname=\"pkg.Suite\" name=\"$t\"><failure message=\"boom\"/></testcase>" >> "$out"; status=1 ;;
    *) echo "<testcase classname=\"pkg.Suite\" name=\"$t\"/>" >> "$out" ;;
  esac
done
echo '</testsuite>' >> "$out"
exit $status
`

// flakeScript is that suite with beta failing on the selections in scopes: the
// shell pattern of FUGARO_VERIFY_SCOPE values, so "run" is a test that passes
// its rerun and "run|retry" one that fails both.
func flakeScript(scopes string) string {
	return `#!/bin/sh
# beta fails on the selection named below.
fails=""
case "$FUGARO_VERIFY_SCOPE" in ` + scopes + `) fails="beta" ;; esac
` + flakeSuite
}

// flakeUnfinishedScript is the passing suite, whose first last verify reports
// the failed cases named instead. With always, every last verify does.
func flakeUnfinishedScript(always bool, names ...string) string {
	cases := ""
	for _, n := range names {
		cases += `<testcase classname="pkg.Suite" name="` + n + `"><failure message="boom"/></testcase>`
	}
	again := `[ ! -f "$HOME/flake-first" ]`
	if always {
		again = "true"
	}
	return `#!/bin/sh
# The run's last verify does not finish; every other selection passes.
fails=""
if [ "$FUGARO_VERIFY_SCOPE" = run ] && ` + again + `; then
  : > "$HOME/flake-first"
  mkdir -p build/test-results
  echo '<testsuite name="suite">` + cases + `</testsuite>' > build/test-results/TEST-suite.xml
  exit 1
fi
` + flakeSuite
}

// flakeHangScript is the passing suite with the run's last verify hanging
// instead of failing: it sleeps past timeouts.verify, so the record that
// attempt leaves is a timeout with no failure to name. The failing line is the
// one run the first time the marker is absent, and second every time after —
// the same line twice is a suite that hangs on both attempts.
func flakeHangScript(first, second string) string {
	return `#!/bin/sh
# alpha, beta and gamma pass; the run's last verify runs the line below alone.
fails=""
if [ "$FUGARO_VERIFY_SCOPE" = run ]; then
  if [ -f "$HOME/flake-hung" ]; then
    ` + second + `
  else
    : > "$HOME/flake-hung"
    ` + first + `
  fi
fi
` + flakeSuite
}

// flakeCfg is the fixture's config — reviewers, labels, two review rounds —
// with the whole suite in flake.sh: commands.test and commands.rerun_failed
// both run it. wall replaces timeouts.verify when non-empty, for a suite that
// has to hang; without rerun the commands.rerun_failed the fixture carries is
// taken out.
func flakeCfg(t *testing.T, wall string, rerun bool) string {
	t.Helper()
	cfg := prCfg(t, 2, "")
	cfg = strings.Replace(cfg, "test: sh test.sh", "test: sh flake.sh", 1)
	cfg = strings.Replace(cfg, "command: sh test.sh", "command: sh flake.sh", 1)
	if !rerun {
		const block = "      rerun_failed:\n        command: sh flake.sh\n        each: \"{id}\"\n"
		out := strings.Replace(cfg, block, "", 1)
		if out == cfg {
			t.Fatal("this config names no commands.rerun_failed to remove")
		}
		cfg = out
	}
	if wall != "" {
		wallCfg := strings.Replace(cfg, "verify: 1m", "verify: "+wall, 1)
		if wallCfg == cfg {
			t.Fatal("this config names no timeouts.verify to replace")
		}
		cfg = wallCfg
	}
	return cfg
}

// flakeHarness is the PR-flow harness with script committed as flake.sh.
func flakeHarness(t *testing.T, cfg, script string) *harness {
	t.Helper()
	h := newHarnessFiles(t, cfg, nil, map[string]string{"flake.sh": script})
	h.deps.RetryDelay = time.Millisecond
	return h
}

// flakeTestRecords is every test record the run wrote, in the order it wrote
// them.
func flakeTestRecords(t *testing.T, h *harness) []verify.Record {
	t.Helper()
	records, err := verify.Records(h.deps.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	var tests []verify.Record
	for _, r := range records {
		if r.Kind == verify.KindTest {
			tests = append(tests, r)
		}
	}
	if len(tests) == 0 {
		t.Fatal("the run wrote no test record")
	}
	return tests
}

// runScopeTestRecords is the attempts that measured the whole run: the run's
// last verify, and the second one a timeout bought it.
func runScopeTestRecords(tests []verify.Record) []verify.Record {
	var out []verify.Record
	for _, r := range tests {
		if r.Scope == verify.ScopeRun {
			out = append(out, r)
		}
	}
	return out
}

// TestVerifyFlakeRerunsAndCountsAsPassed is item 1 of the ruling: a test that
// failed the run's last verify and passed the rerun is a pass for what
// readiness reads, and the record names it flaky so the tolerance is visible.
func TestVerifyFlakeRerunsAndCountsAsPassed(t *testing.T) {
	h := flakeHarness(t, flakeCfg(t, "", true), flakeScript("run"))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusSucceeded || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v (reason %q), want the run ready: the test passed its own rerun", rec, rec.Reason)
	}
	last := flakeTestRecords(t, h)
	final := last[len(last)-1]
	if !final.Rerun || final.Scope != verify.ScopeRetry {
		t.Fatalf("the run's last test record = %+v, want the rerun of the failed set", final)
	}
	if !final.Passed || final.HeadSHA != rec.HeadSHA || len(final.Failed) != 0 || len(final.Flaky) != 1 || final.Flaky[0] != "pkg.Suite.beta" {
		t.Fatalf("the rerun record = %+v, want beta alone, flaky, on %s", final, rec.HeadSHA)
	}
	pr := onlyPR(t, h.provider)
	if pr.Draft {
		t.Fatalf("PR = %+v, want it ready", pr)
	}
	if !strings.Contains(pr.Body, "flaky: `pkg.Suite.beta`") {
		t.Fatalf("the pull request does not name the flake it tolerated:\n%s", pr.Body)
	}
}

// listCfg is cfg with commands.test as a list of two lines, the suite last.
func listCfg(t *testing.T, cfg string) string {
	t.Helper()
	out := strings.NewReplacer("version: 1\n", "version: 2\n", "build: sh build.sh", "build: [sh build.sh]",
		"test: sh flake.sh", "test: [\"true\", sh flake.sh]").Replace(cfg)
	if !strings.Contains(out, "version: 2\n") || !strings.Contains(out, `test: ["true", sh flake.sh]`) {
		t.Fatalf("the config took no list:\n%s", out)
	}
	return out
}

// TestAnUnfinishedLastVerifyRunsWholeAgain: a rerun counts when the test it
// follows finished, so the second attempt of one that did not is the whole
// selection, and what failed the first time is still recorded flaky.
func TestAnUnfinishedLastVerifyRunsWholeAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		list  bool
		names []string
	}{
		"a list":              {list: true, names: []string{"beta"}},
		"a failed build":      {names: []string{"[build failed]"}},
		"no test results":     {names: []string{"[no test results]"}},
		"a package cut short": {names: []string{"beta", "[incomplete]"}},
	} {
		for _, always := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, again %v", name, always), func(t *testing.T) {
				cfg := flakeCfg(t, "", true)
				if tc.list {
					cfg = listCfg(t, cfg)
				}
				h := flakeHarness(t, cfg, flakeUnfinishedScript(always, tc.names...))
				rec, err := h.run(t, implement("feature"), review("ship", 0))
				if err != nil {
					t.Fatal(err)
				}
				tests := flakeTestRecords(t, h)
				attempts := runScopeTestRecords(tests)
				if len(attempts) != 2 || attempts[0].Incomplete == "" || tests[len(tests)-1].Rerun {
					t.Fatalf("test records = %+v, want two whole attempts and no rerun by name", tests)
				}
				if always {
					if rec.Outcome != runstore.OutcomeDraft || rec.Reason != "tests failing on the final commit" {
						t.Fatalf("outcome %s (%s), want a draft", rec.Outcome, rec.Reason)
					}
					return
				}
				if rec.Outcome != runstore.OutcomeReady {
					t.Fatalf("outcome %s (%s), want ready", rec.Outcome, rec.Reason)
				}
				if got := attempts[1]; !got.Passed || got.Incomplete != "" || len(got.Flaky) != len(tc.names) {
					t.Fatalf("second attempt = %+v, want %v flaky", got, tc.names)
				}
				if pr := onlyPR(t, h.provider); pr.Draft || !strings.Contains(pr.Body, "flaky: `pkg.Suite.") {
					t.Fatalf("PR = %+v, want it ready and naming what it tolerated", pr)
				}
			})
		}
	}
}

// TestVerifyRerunKeepsATestThatFailsTwiceFailed is item 4: the rerun hides
// nothing. A test that fails both attempts is a real failure, and the run ends
// a draft whose reason says the tests failed.
func TestVerifyRerunKeepsATestThatFailsTwiceFailed(t *testing.T) {
	h := flakeHarness(t, flakeCfg(t, "", true), flakeScript("run|retry"))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeDraft ||
		rec.Reason != "tests failing on the final commit" || rec.FailureClass != failure.TestsFailed {
		t.Fatalf("rec = %+v, want the draft a test that failed both attempts leaves", rec)
	}
	records := flakeTestRecords(t, h)
	final := records[len(records)-1]
	if !final.Rerun || final.Passed || len(final.Flaky) != 0 || len(final.Failed) != 1 || final.Failed[0] != "pkg.Suite.beta" {
		t.Fatalf("the rerun record = %+v, want beta still failed and nothing flaky", final)
	}
}

// TestAHaltDuringTheLastVerifyStartsNoRerun: a halt that lands while the last
// verify is running ends the run there, though the verify failed on a test a
// rerun could clear.
func TestAHaltDuringTheLastVerifyStartsNoRerun(t *testing.T) {
	b := newHandleBox(t)
	dir := t.TempDir()
	started, halted := filepath.Join(dir, "started"), filepath.Join(dir, "halted")
	script := strings.Replace(flakeScript("run"), "#!/bin/sh\n", `#!/bin/sh
if [ "$FUGARO_VERIFY_SCOPE" = run ]; then
  : > '`+started+`'
  n=0
  while [ ! -e '`+halted+`' ] && [ $n -lt 600 ]; do sleep 0.05; n=$((n+1)); done
fi
`, 1)
	h := flakeHarness(t, flakeCfg(t, "", true), script)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, err := os.Stat(started); err == nil {
				if !b.h.HaltNow(runCapHalt) {
					t.Error("HaltNow was refused")
				}
				if err := os.WriteFile(halted, nil, 0o600); err != nil {
					t.Error(err)
				}
				return
			}
			select {
			case <-stop:
				t.Error("the last verify never started")
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	close(stop)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusHalted || rec.FailureClass != failure.HaltedBudget {
		t.Fatalf("status %s, class %s; want a run halted on its budget", rec.Status, rec.FailureClass)
	}
	if got := runnerVerifies(t, h); len(got) != 1 || got[0].Rerun {
		t.Errorf("the runner's verifies = %+v, want the one the halt landed in", got)
	}
}

// TestVerifyRerunAfterATimeoutMakesTheRunReady is item 3: a suite still going
// when its clock ran out named no failure, so the run's last verify is made
// once more with the time that is left — and a retry that passes is the pass
// readiness reads.
func TestVerifyRerunAfterATimeoutMakesTheRunReady(t *testing.T) {
	h := flakeHarness(t, flakeCfg(t, "3s", true), flakeHangScript("sleep 60", ":"))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v (reason %q, class %q), want the run ready after the retry", rec, rec.Reason, rec.FailureClass)
	}
	attempts := runScopeTestRecords(flakeTestRecords(t, h))
	if len(attempts) != 2 {
		t.Fatalf("the run made %d whole-run attempts, want the first and the one its timeout bought", len(attempts))
	}
	if !attempts[0].TimedOut || len(attempts[0].Failed) != 0 {
		t.Fatalf("the first attempt = %+v, want it stopped by its own clock with nothing to call failing", attempts[0])
	}
	if !attempts[1].Passed {
		t.Fatalf("the second attempt = %+v, want the pass the retry earned", attempts[1])
	}
}

// TestVerifyRerunAfterATimeoutAloneReadsAsATimeout is the other half of item 3:
// when the retry meets the same clock, the run is still not "tests failing" —
// its reason says the verify ran out of time and its class is verify_timeout,
// which is what tells the reader the setting is the thing to change.
func TestVerifyRerunAfterATimeoutAloneReadsAsATimeout(t *testing.T) {
	h := flakeHarness(t, flakeCfg(t, "3s", true), flakeHangScript("sleep 60", "sleep 60"))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeDraft || rec.Reason != runner.ReasonVerifyTimeout || rec.FailureClass != failure.VerifyTimeout {
		t.Fatalf("rec = %+v (reason %q, class %q), want the draft a verify timeout reads as", rec, rec.Reason, rec.FailureClass)
	}
	attempts := runScopeTestRecords(flakeTestRecords(t, h))
	if len(attempts) != 2 || !attempts[1].TimedOut {
		t.Fatalf("whole-run attempts = %+v, want the run to have made its second one", attempts)
	}
	// A reader of a record written before the class field shipped has only the
	// reason (runview.ClassOf): the sentence this ending writes has to read as
	// the class it chose, or the same run is counted under two names.
	stripped := *rec
	stripped.FailureClass = ""
	if got := runview.ClassOf(&stripped); got != failure.VerifyTimeout {
		t.Fatalf("a reader with no class to read answers %q for the reason %q, want %q", got, rec.Reason, failure.VerifyTimeout)
	}
}

// TestVerifyRerunNeedsCommandsRerunFailed: a repository that configures no
// rerun command cannot re-run a failed set, so the run keeps the old behavior —
// one attempt, the record it leaves. The retry is a repository's, never
// something the engine invents.
func TestVerifyRerunNeedsCommandsRerunFailed(t *testing.T) {
	h := flakeHarness(t, flakeCfg(t, "", false), flakeScript("run"))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeDraft || rec.Reason != "tests failing on the final commit" {
		t.Fatalf("rec = %+v (reason %q), want the draft a failed last verify leaves on its own", rec, rec.Reason)
	}
	tests := flakeTestRecords(t, h)
	for _, r := range tests {
		if r.Rerun || r.Scope == verify.ScopeRetry {
			t.Fatalf("the run reran %+v with no commands.rerun_failed configured", r)
		}
	}
	if n := len(runScopeTestRecords(tests)); n != 1 {
		t.Fatalf("the run made %d whole-run attempts, want the one it always made", n)
	}
}

// TestARerunThatNamesNoTestKeepsTheFirstRunsName: beta fails the last verify,
// and its rerun exits 1 with every reported test passed.
func TestARerunThatNamesNoTestKeepsTheFirstRunsName(t *testing.T) {
	script := strings.Replace(flakeScript("run"), "exit $status", `[ "$FUGARO_VERIFY_SCOPE" != retry ] || exit 1`+"\nexit $status", 1)
	h := flakeHarness(t, flakeCfg(t, "", true), script)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	const want = "the first test run failed pkg.Suite.beta; the rerun failed and named no failed test"
	if rec.Outcome != runstore.OutcomeDraft || rec.Reason != want || rec.FailureClass != failure.UnverifiedFinalCommit {
		t.Fatalf("outcome %s, class %s, reason %q, want a draft and %q", rec.Outcome, rec.FailureClass, rec.Reason, want)
	}
	if tests := flakeTestRecords(t, h); len(runScopeTestRecords(tests)) != 1 || !tests[len(tests)-1].Rerun {
		t.Fatalf("test records = %+v, want one whole attempt and its rerun", tests)
	}
}

// TestALongSecretInTheFirstRunsNameLeavesNoFragment: the reason keeps only the
// end of a long test name, and a cut secret no longer matches the redaction.
func TestALongSecretInTheFirstRunsNameLeavesNoFragment(t *testing.T) {
	const part = "Qz7"
	secret := strings.Repeat(part, 40)
	script := `#!/bin/sh
fails=""
case "$FUGARO_VERIFY_SCOPE" in run|retry)
  mkdir -p build/test-results
  body=""
  [ "$FUGARO_VERIFY_SCOPE" = retry ] || body='<failure message="boom"/>'
  name=alpha
  [ "$FUGARO_VERIFY_SCOPE" = retry ] || name=leak` + secret + `
  echo "<testsuite name=\"suite\"><testcase classname=\"pkg.Suite\" name=\"$name\">$body</testcase></testsuite>" > build/test-results/TEST-suite.xml
  exit 1 ;;
esac
` + flakeSuite
	h := flakeHarness(t, flakeCfg(t, "", true), script)
	h.deps.Env = append(filterEnv(h.deps.Env, "ANTHROPIC_API_KEY"), "ANTHROPIC_API_KEY="+secret)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	const want = "the first test run failed pkg.Suite.leak[REDACTED]; the rerun failed and named no failed test"
	if rec.Reason != want {
		t.Errorf("reason %q, want %q", rec.Reason, want)
	}
	fragment := strings.Repeat(part, 3)
	for name, body := range allObjects(t, h.bucket) {
		if strings.Contains(body, fragment) {
			t.Errorf("%s holds a fragment of the secret", name)
		}
	}
	if pr := onlyPR(t, h.provider); strings.Contains(pr.Title+pr.Body, fragment) {
		t.Error("the pull request holds a fragment of the secret")
	}
}

// TestFinalVerifyRunsAnUnfinishedSuiteAgain: a command that failed with every
// reported test passed gets the second whole attempt.
func TestFinalVerifyRunsAnUnfinishedSuiteAgain(t *testing.T) {
	for _, always := range []bool{false, true} {
		t.Run(fmt.Sprintf("again %v", always), func(t *testing.T) {
			script := strings.Replace(flakeUnfinishedScript(always), `<testsuite name="suite">`,
				`<testsuite name="suite"><testcase classname="pkg.Suite" name="alpha"></testcase>`, 1)
			h := flakeHarness(t, flakeCfg(t, "", true), script)
			rec, err := h.run(t, implement("feature"), review("ship", 0))
			if err != nil {
				t.Fatal(err)
			}
			if tests := flakeTestRecords(t, h); len(runScopeTestRecords(tests)) != 2 || tests[len(tests)-1].Rerun {
				t.Fatalf("test records = %+v, want two whole attempts", tests)
			}
			if !always {
				if rec.Outcome != runstore.OutcomeReady {
					t.Fatalf("outcome %s (%s), want ready", rec.Outcome, rec.Reason)
				}
				return
			}
			if rec.Outcome != runstore.OutcomeDraft || rec.Reason != runner.ReasonUnfinishedSuite || rec.FailureClass != failure.UnverifiedFinalCommit {
				t.Fatalf("rec = %+v, want the unfinished suite's draft", rec)
			}
		})
	}
}
