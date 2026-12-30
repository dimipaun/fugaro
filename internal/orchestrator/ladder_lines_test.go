package orchestrator

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/escalation"
)

// TestLadderRunLinesNameWhatTheLadderWrites: a line left out reads as a run of
// somebody else's.
func TestLadderRunLinesNameWhatTheLadderWrites(t *testing.T) {
	w := WorkItem{ID: "wi-1", Escalation: &Escalation{}}
	want := []string{EntryID(w.ID, ladderTransition(w, escalation.Step{Rung: escalation.R2}))}
	for range escalation.MaxRebases {
		want = append(want, EntryID(w.ID, ladderTransition(w, escalation.Step{Rung: escalation.R0})))
		w.Escalation.Transitions = append(w.Escalation.Transitions, Transition{To: escalation.R0, HeadSHA: "head"})
	}
	if got := LadderRunLines(w.ID); !slices.Equal(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}
