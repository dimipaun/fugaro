package runner_test

import (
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
