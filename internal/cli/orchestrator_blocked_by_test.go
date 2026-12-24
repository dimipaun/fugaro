package cli

//fugaro:labels orchestrator

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

func TestStateNamesTheBlockingItem(t *testing.T) {
	f := newOrchestratorFixture(t)
	dependent := func(id string, deps ...string) orchestrator.Op {
		op := workItemUpsert(id, id)
		op.WorkItem.DependsOn = &deps
		return op
	}
	s := seedOrchestratorState(t, f,
		workItemUpsert("stuck", "stuck"), workItemUpsert("fine", "fine"),
		workItemUpsert("blockedok", "blockedok"), workItemUpsert("failed", "failed"), workItemUpsert("failedok", "failedok"),
		dependent("waiting", "stuck", "fine"), dependent("free", "fine"), dependent("behind", "waiting"),
		dependent("gone", "stuck"), dependent("onfailed", "failed"), dependent("onapproved", "blockedok", "failedok"))
	// A standing approval starts a failed item without a person, never a blocked one.
	approve := func(w *orchestrator.WorkItem) {
		w.Approved = &orchestrator.Approval{By: "dimi", SpecDigest: orchestrator.SpecDigest(*w), Attempts: orchestrator.ApprovalAttempts, At: orchestratorTestNow}
	}
	for i := range s.WorkItems {
		switch s.WorkItems[i].ID {
		case "stuck":
			s.WorkItems[i].Phase = orchestrator.PhaseBlocked
		case "blockedok":
			s.WorkItems[i].Phase = orchestrator.PhaseBlocked
			approve(&s.WorkItems[i])
		case "failed":
			s.WorkItems[i].Phase = orchestrator.PhaseFailed
		case "failedok":
			s.WorkItems[i].Phase = orchestrator.PhaseFailed
			approve(&s.WorkItems[i])
		case "gone":
			s.WorkItems[i].Phase = orchestrator.PhaseCancelled
		}
	}
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))

	out, _, err := runOrchestrator(t, "", "orchestrator", "state", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc orchestratorStateDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	for _, item := range doc.Items {
		var want []string
		switch item.ID {
		case "waiting":
			want = []string{"stuck"}
		case "onfailed":
			want = []string{"failed"}
		case "onapproved":
			want = []string{"blockedok"}
		}
		if !slices.Equal(item.BlockedBy, want) {
			t.Errorf("%s: blocked_by %v, want %v", item.ID, item.BlockedBy, want)
		}
	}

	const lines = "waiting is blocked by stuck, which needs a person\nonfailed is blocked by failed, which needs a person\nonapproved is blocked by blockedok, which needs a person\n"
	text, _, err := runOrchestrator(t, "", "orchestrator", "state")
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	if !strings.HasSuffix(text, lines) || strings.Count(text, "is blocked by") != 3 {
		t.Errorf("want the closing lines %q:\n%s", lines, text)
	}
	brief, _, err := runOrchestrator(t, "", "orchestrator", "state", "--brief")
	if err != nil {
		t.Fatalf("%v\n%s", err, brief)
	}
	if strings.Contains(brief, "is blocked by") {
		t.Errorf("--brief is the summary alone:\n%s", brief)
	}
}
