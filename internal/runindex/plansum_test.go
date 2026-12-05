package runindex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestPlanSummaryShape is the pin on the per-plan summary (C-PLANSUM, D3710):
// its document, its Firestore path and the stub reader the window compiles
// against until the fold's real one lands.
//
// The summary is written by the history job's fold and read by the CLI a person
// runs, and the job's image may lag the CLI behind `fugaro update`, so a field
// that does not survive its own JSON is a field two releases disagree about
// silently -- the reader sees the zero value. The round trip below is what makes
// that a test failure instead, and the key set is the contract
// contract-plansum.md fixes: a tag renamed moves both directions together and
// only the names catch it.
func TestPlanSummaryShape(t *testing.T) {
	at := time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)

	t.Run("summary", func(t *testing.T) {
		want := PlanSummary{
			Plan:      "plans/2026-10-01-example-graph",
			UpdatedAt: at.Add(time.Hour),
			Tasks: map[string]TaskLatest{
				"GW1b": {
					RunID:   "20261120-093000-a1b2",
					State:   runstore.StatusRunning,
					Outcome: runstore.OutcomeReady,
					PR:      3540,
					At:      at,
				},
			},
		}
		roundTrip(t, want)
		keysAre(t, want, []string{"plan", "updated_at", "tasks"})
		keysAre(t, want.Tasks["GW1b"], []string{"run_id", "state", "outcome", "pr", "at"})
	})

	t.Run("a task with no outcome carries none", func(t *testing.T) {
		// The Outcome and PR of a run that recorded neither are *absent*, the way
		// the entry's own fields are: a zero written as a value is a pull request
		// 0 and an outcome nobody can spell, which a reader would have to know to
		// ignore.
		data, err := json.Marshal(TaskLatest{RunID: "20261120-093000-a1b2", State: runstore.StatusSucceeded, At: at})
		if err != nil {
			t.Fatalf("marshalling a task with no outcome: %v", err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatalf("unmarshalling the task as a document: %v", err)
		}
		for _, key := range []string{"outcome", "pr"} {
			if _, ok := doc[key]; ok {
				t.Errorf("a task with no outcome carries %q: %s", key, data)
			}
		}
	})

	t.Run("the document path", func(t *testing.T) {
		// A plan id nests (`plan.IDFromPath` gives `plans/<stem>` and
		// `<dir>/<subdir>`), and a Firestore document id may not contain "/", so
		// the path spells the separators "_". The segment grammar has no "_", so
		// two plan ids cannot land on one document.
		if got, want := PlanSummaryPath("plans/2026-10-01-example-graph"), "planSummary/plans_2026-10-01-example-graph"; got != want {
			t.Errorf("PlanSummaryPath = %q, want %q", got, want)
		}
		if got := PlanSummaryDocumentID("secrets-brokering/image-secrets"); strings.Contains(got, "/") {
			t.Errorf("PlanSummaryDocumentID = %q, want no separator", got)
		}
	})

	t.Run("a plan with no summary is absent, not an error", func(t *testing.T) {
		// The real reader (GF2) answers a plan the index keeps no summary for by
		// leaving it out of the map, and the window then reads that plan the old
		// way (D3710). I-PLANSUM wires this reader in; C-PLANSUM's stub, which
		// answered none for every plan, is gone.
		f := newIndexFixture(t)
		reader, ok := f.read.(PlanSummaryReader)
		if !ok {
			t.Fatal("firestoreReader does not answer summaries")
		}
		got, err := reader.Summaries(context.Background(), []string{"plans/a", "plans/b"})
		if err != nil {
			t.Fatalf("reading summaries from an index that folded none: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("the reader answered %d summaries, want none: a plan it knows none for is absent", len(got))
		}
	})
}
