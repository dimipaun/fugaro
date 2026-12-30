package orchestrator_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// An approval covers one stored brief: another hash, or a short brief in its
// place, is another spec, and the launch is handed the hash that was approved.
func TestBriefHashIsPartOfTheApprovedSpec(t *testing.T) {
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	one, two := strings.Repeat("1", 64), strings.Repeat("2", 64)
	s, inline := approvedState(t, now)
	write := func(s orchestrator.State, brief, sha *string) orchestrator.State {
		t.Helper()
		return mustApply(t, s, orchestrator.Session, "", now, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Brief, op.BriefSHA256 = brief, sha }))
	}
	summary := s.WorkItems[0].Brief
	stored := write(s, &summary, &one)
	w := stored.WorkItems[0]
	if w.Approved != nil || w.BriefSHA256 != one || orchestrator.SpecDigest(w) == inline {
		t.Fatalf("a stored brief left the approval of the inline one: %+v", w)
	}
	if got := orchestrator.SpecOf(w).BriefSHA256; got != one {
		t.Errorf("the launch is handed the hash %q, want %q", got, one)
	}
	if orchestrator.SpecDigest(write(stored, &summary, &two).WorkItems[0]) == orchestrator.SpecDigest(w) {
		t.Error("two stored briefs digest alike")
	}
	if back := write(stored, &summary, nil).WorkItems[0]; back.BriefSHA256 != "" || orchestrator.SpecDigest(back) != inline {
		t.Errorf("a short brief kept the stored one's hash: %+v", back)
	}
	for name, op := range map[string]orchestrator.Op{
		"no summary": upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.BriefSHA256 = &one }),
		"not a hash": upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Brief, op.BriefSHA256 = &summary, ptr("sha256:"+one) }),
	} {
		if err := orchestrator.ValidatePatch(orchestrator.Patch{BaseRev: 7, Ops: []orchestrator.Op{op}}); !errors.Is(err, orchestrator.ErrInvalid) {
			t.Errorf("%s: err = %v, want %v", name, err, orchestrator.ErrInvalid)
		}
	}
}

// A version 8 node's approvals and intents are still its items' own.
func TestMigrateV8KeepsApprovals(t *testing.T) {
	doc := document(t, readFixture(t))
	doc["schema_version"] = 8
	old := mustDecode(t, remarshal(t, doc), false)
	approval := old.WorkItems[0].Approved.SpecDigest
	got, changed := orchestrator.Migrate(old)
	if !changed || got.SchemaVersion != orchestrator.SchemaVersion {
		t.Fatalf("changed = %v, version = %d", changed, got.SchemaVersion)
	}
	if w := got.WorkItems[0]; w.Approved.SpecDigest != approval || orchestrator.SpecDigest(w) != approval || got.Intents[0].SpecDigest != approval {
		t.Fatalf("approval %s, intent %s, item %s, want %s", w.Approved.SpecDigest, got.Intents[0].SpecDigest, orchestrator.SpecDigest(w), approval)
	}
}
