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

// TestARunWhoseOwnRecordsVerifyTheCommitMakesNoFinalVerify is TV6's skip at the
// run level (D3503). Since T4 the autofix's since record names the frozen base
// rather than "", so TV6's chain no longer ends at it and the final verify runs
// until T9 ends a chain at the frozen base; the test says so.
func TestARunWhoseOwnRecordsVerifyTheCommitMakesNoFinalVerify(t *testing.T) {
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
	// A since record now names the frozen base, so it ends no chain until T9
	// accepts a chain that ends at the frozen base: the final verify runs.
	ranFinal, sinceBased := false, false
	for _, r := range records {
		if r.Kind != verify.KindTest {
			continue
		}
		ranFinal = ranFinal || r.Scope == verify.ScopeRun
		sinceBased = sinceBased || (r.Scope == verify.ScopeSince && r.BaseSHA != nil && *r.BaseSHA != "")
	}
	if !ranFinal || !sinceBased {
		t.Fatalf("final verify ran = %v, since record names the frozen base = %v, want both", ranFinal, sinceBased)
	}
	if out := logs.String(); strings.Contains(out, "skipping the run's last verify") {
		t.Fatalf("the log names a skip before T9:\n%s", out)
	}
}
