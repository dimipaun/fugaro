package runner_test

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestKnownFailuresExcusedRun: a run whose only failing test is listed ends
// ready, and its records still say the tests did not pass (D5408, D5409).
func TestKnownFailuresExcusedRun(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app", Task: "Add a feature",
		KnownFailures: &task.KnownFailures{Tests: []string{"pkg.Suite.beta"}}}
	h := newHarness(t, "", spec)
	h.fails(t, "beta")
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("outcome = %s, reason %q", rec.Outcome, rec.Reason)
	}
	if got := finalTest(t, rec); got.Passed || !got.Excused || got.Rerun {
		t.Fatalf("final test = %+v", got)
	}
}

// TestKnownFailuresAndAnUnfinishedVerify: known failures alone buy no second
// whole attempt, and beside an unfinished package the second one decides.
func TestKnownFailuresAndAnUnfinishedVerify(t *testing.T) {
	for name, tc := range map[string]struct {
		list     bool
		first    []string // what the first last verify names, beside its beta
		attempts int
		ready    bool
	}{
		"finished":              {attempts: 1, ready: true},
		"an unfinished package": {first: []string{"beta", "[build failed]"}, attempts: 2, ready: true},
		"a list":                {list: true, attempts: 1},
	} {
		t.Run(name, func(t *testing.T) {
			spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app", Task: "Add a feature",
				KnownFailures: &task.KnownFailures{Tests: []string{"pkg.Suite.beta"}}}
			script := flakeScript("*")
			if tc.first != nil {
				script = strings.Replace(flakeUnfinishedScript(false, tc.first...), "tests=\"alpha", "fails=beta\ntests=\"alpha", 1)
			}
			cfg := flakeCfg(t, "", true)
			if tc.list {
				cfg = listCfg(t, cfg)
			}
			h := newHarnessFiles(t, cfg, spec, map[string]string{"flake.sh": script})
			rec, err := h.run(t, implement("feature"), review("ship", 0))
			if err != nil {
				t.Fatal(err)
			}
			tests := flakeTestRecords(t, h)
			if n := len(runScopeTestRecords(tests)); n != tc.attempts || tests[len(tests)-1].Rerun || (rec.Outcome == runstore.OutcomeReady) != tc.ready {
				t.Fatalf("outcome %s (%s), %d whole attempts, records %+v", rec.Outcome, rec.Reason, n, tests)
			}
		})
	}
}
