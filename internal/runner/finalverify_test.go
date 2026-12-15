package runner_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// TestARunEndsWithAFinalVerifyOfTheWholeRun is TV2 of
// docs/in-run-targeted-verify at the run level: the verifies the stages ran
// measured the change since the last passing one, and the run ends with one
// verify of the whole run — the selection a repository's commands.test has
// always made — on the commit it ships. It is the record readiness reads
// (latestVerifiedTest), and deleting the run's own call leaves the branch
// with no whole-run verify: that this run still ends ready is the other half
// of the change, and TestReadyPR is where a since record alone would show it.
func TestARunEndsWithAFinalVerifyOfTheWholeRun(t *testing.T) {
	h := oauthHarness(t, "", nil)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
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
	if len(tests) < 2 {
		t.Fatalf("test records = %d, want the stage's and the run's final one", len(tests))
	}
	final := tests[len(tests)-1]
	if final.Scope != verify.ScopeRun {
		t.Fatalf("the run's last test record has scope %q, want %q", final.Scope, verify.ScopeRun)
	}
	if !final.Passed || !final.CleanTree || final.HeadSHA != rec.HeadSHA {
		t.Fatalf("the final verify = %+v, want a passing clean run on the commit the run ships (%s)", final, rec.HeadSHA)
	}
	for _, r := range tests[:len(tests)-1] {
		if r.Scope != verify.ScopeSince {
			t.Fatalf("a stage's verify has scope %q, want %q", r.Scope, verify.ScopeSince)
		}
	}
}

// TestTheReportedRunReusesItsSinceVerify is the #5505 run: one since record
// from the frozen base on the commit the run ships, and no final verify. The
// run records which verify it reused (F8).
func TestTheReportedRunReusesItsSinceVerify(t *testing.T) {
	cfg := gateCfg(t, "lint-fix", 1, `test -n "$FUGARO_VERIFY_BASE"`, "test -f fixed", "touch fixed")
	h := newHarnessFiles(t, cfg, nil, gateFiles("lint-fix", lintFixRecipe))
	var logs bytes.Buffer
	h.deps.Log = runner.NewLogger(&logs)
	rec, err := h.run(t, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeReady || rec.Reason != "" {
		t.Fatalf("record = outcome %s (reason %q), want the ready a verified commit leaves", rec.Outcome, rec.Reason)
	}
	records, err := verify.Records(h.deps.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	reused := 0
	for _, r := range records {
		if r.Kind != verify.KindTest {
			continue
		}
		if r.Scope == verify.ScopeRun {
			t.Fatalf("a final verify ran: %+v", r)
		}
		if r.Scope == verify.ScopeSince && r.HeadSHA == rec.HeadSHA {
			reused = r.N
		}
	}
	if reused == 0 || rec.FinalVerifyReused != reused {
		t.Fatalf("final_verify_reused = %d, want %d, the since record on the final head", rec.FinalVerifyReused, reused)
	}
	if out := logs.String(); !strings.Contains(out, "skipping the run's last verify") {
		t.Fatalf("the log names no skip:\n%s", out)
	}
}
