package cli

//fugaro:labels runs

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
)

// A bump try that found no release leaves the pull request's word as it was (R7).
func TestPRStateIgnoresReleasePending(t *testing.T) {
	if prVerdict(runview.Row{Outcome: string(runstore.OutcomeReleasePending)}) {
		t.Error("release_pending says what the pull request is")
	}
}
