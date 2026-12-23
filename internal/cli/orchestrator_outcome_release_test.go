package cli

//fugaro:labels orchestrator

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

func TestOrchestratorOutcomeReleasePending(t *testing.T) {
	done, got := orchestratorOutcome(&runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReleasePending})
	if !done || got != orchestrator.OutcomeReleasePending {
		t.Fatalf("done %v, outcome %q", done, got)
	}
}
