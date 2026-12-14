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

// TestARunWhoseOwnRecordsVerifyTheCommitMakesNoFinalVerify is TV6 of
// docs/in-run-targeted-verify at the run level (D3503): the check gate's
// autofix commits and verifies that commit, so the commit the run ships already
// has a passing record that measured the whole change against the base branch —
// nothing had passed before it, so the record's base is empty and its command
// was handed the commit bootstrap froze, which no ref the agent moves carries
// (test-shards F14). The run's last verify has nothing left to run and is
// skipped, and the log names the record it trusted. The run still ends ready:
// readiness reads the record the chain ends at, not a final verify
// (latestVerifiedTest).
//
// The record read here is the run's own (R8, D3980): a record the agent's own
// `fugaro verify` wrote is never what such a chain runs through. The commands
// below refuse an empty base, because a command handed none answers with a ref
// the agent writes.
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
	verified := false
	for _, r := range records {
		if r.Kind != verify.KindTest {
			continue
		}
		if r.Scope == verify.ScopeRun {
			t.Fatalf("record #%d is a whole-run verify, want none: this run's own records already verify the commit", r.N)
		}
		if r.CleanTree && r.Passed && r.HeadSHA == rec.HeadSHA && r.BaseSHA != nil && *r.BaseSHA == "" {
			verified = true
		}
	}
	if !verified {
		t.Fatalf("no passing record of the whole change on %s among the records, want the autofix's own verify", rec.HeadSHA)
	}
	if out := logs.String(); !strings.Contains(out, "skipping the run's last verify") {
		t.Fatalf("the log does not name the skip:\n%s", out)
	}
}
