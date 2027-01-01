package orchestrator

import (
	"testing"
	"time"
)

// A busy bump waits; it is not a task stuck past its timeout.
func TestStuckAttemptSkipsABump(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	s := State{Intents: []Intent{{ID: "wi-1:2", RunID: "r", At: now.Add(-time.Hour), PR: 12, ReleaseBump: []ReleaseBump{{Name: "java-api"}}}}}
	if it, ok := stuckAttempt(s, RunView{}, WorkItem{ID: "wi-1"}, now); ok {
		t.Fatalf("stuck: %+v", it)
	}
}
