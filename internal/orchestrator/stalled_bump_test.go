package orchestrator

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/stalled"
)

func TestStalledRunClassesSkipsBumpTries(t *testing.T) {
	got := stalledRunClasses([]stalled.Run{
		{Class: failure.TestsFailed},
		{Class: failure.Cancelled, Outcome: runstore.OutcomeReleasePending},
		{Class: failure.HaltedBudget, ReleaseBump: true},
	})
	if got != string(failure.TestsFailed) {
		t.Errorf("classes %q, want %q", got, failure.TestsFailed)
	}
}
