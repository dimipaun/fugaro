package orchestrator_test

import (
	"reflect"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// A v6 node's approvals and intents are still its items' own after Migrate.
func TestMigrateV6KeepsApprovals(t *testing.T) {
	doc := document(t, readFixture(t))
	doc["schema_version"] = 6
	old := mustDecode(t, remarshal(t, doc), false)
	approval := old.WorkItems[0].Approved.SpecDigest

	got, changed := orchestrator.Migrate(old)
	if !changed || got.SchemaVersion != orchestrator.SchemaVersion {
		t.Fatalf("changed = %v, version = %d", changed, got.SchemaVersion)
	}
	w := got.WorkItems[0]
	if w.Approved.SpecDigest != approval || orchestrator.SpecDigest(w) != approval || got.Intents[0].SpecDigest != approval {
		t.Fatalf("approval %s, intent %s, item %s, want %s", w.Approved.SpecDigest, got.Intents[0].SpecDigest, orchestrator.SpecDigest(w), approval)
	}
}

func TestBumpStateNotDigested(t *testing.T) {
	s := mustDecode(t, readFixture(t), true)
	w := s.WorkItems[0]
	want := orchestrator.SpecDigest(w)
	w.Bump = &orchestrator.BumpState{Tries: 2, NextAt: 1, Done: true, Bumped: true}
	if orchestrator.SpecDigest(w) != want {
		t.Fatal("bump moved the spec digest")
	}
	s.WorkItems[0] = w
	c := s.Clone()
	c.WorkItems[0].Bump.Tries = 3
	if w.Bump.Tries != 2 {
		t.Fatal("Clone shares an item's bump")
	}
}

func TestIntentBumpFields(t *testing.T) {
	bumpDoc := func() (doc, item, intent map[string]any) {
		doc = document(t, readFixture(t))
		item = workItemAt(t, doc, 0)
		item["bump"] = map[string]any{"tries": 1, "next_at": 1800000000, "done": true, "bumped": true}
		intent = listAt(t, doc, "intents")[0].(map[string]any)
		intent["pr"] = 12
		intent["release_bump"] = []any{map[string]any{"name": "java-api"}}
		intent["publication_inputs"] = []any{map[string]any{"name": "java-api", "version": "1.2.0-abc", "run": "20261107-090000-abcd", "repo": "owner/upstream", "pr": 7}}
		return doc, item, intent
	}
	doc, _, _ := bumpDoc()
	s, err := orchestrator.DecodeState(remarshal(t, doc))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := compileSchema(t, "../../schemas/orchestrator-state.schema.json").Validate(jsonValue(t, raw)); err != nil {
		t.Fatalf("the state schema refuses the new fields: %v", err)
	}
	back, err := orchestrator.DecodeState(raw)
	if err != nil || !reflect.DeepEqual(back, s) {
		t.Fatalf("round trip: %v", err)
	}
	c := s.Clone()
	c.Intents[0].ReleaseBump[0].Name = "changed"
	if s.Intents[0].ReleaseBump[0].Name != "java-api" {
		t.Fatal("Clone shares an intent's release_bump")
	}

	input := func(it map[string]any) map[string]any { return it["publication_inputs"].([]any)[0].(map[string]any) }
	for name, spoil := range map[string]func(item, it map[string]any){
		"negative pr":       func(_, it map[string]any) { it["pr"] = -1 },
		"bad bump name":     func(_, it map[string]any) { it["release_bump"] = []any{map[string]any{"name": "Java_API"}} },
		"bump not an input": func(_, it map[string]any) { it["release_bump"] = []any{map[string]any{"name": "other"}} },
		"input repo":        func(_, it map[string]any) { input(it)["repo"] = "lib" },
		"input repo ref":    func(_, it map[string]any) { input(it)["repo"] = "owner/lib@main" },
		"input pr":          func(_, it map[string]any) { input(it)["pr"] = -1 },
		"negative tries":    func(item, _ map[string]any) { item["bump"] = map[string]any{"tries": -1} },
	} {
		doc, item, intent := bumpDoc()
		spoil(item, intent)
		if _, err := orchestrator.DecodeState(remarshal(t, doc)); err == nil {
			t.Errorf("%s was read", name)
		}
	}
}

func TestAttemptSpecCarriesBump(t *testing.T) {
	s := mustDecode(t, readFixture(t), true)
	it := &s.Intents[0]
	it.PR = 12
	it.ReleaseBump = []orchestrator.ReleaseBump{{Name: "java-api"}}
	spec := orchestrator.AttemptSpec(s, s.WorkItems[0], it.RunID)
	if spec.PR != 12 || !reflect.DeepEqual(spec.ReleaseBump, it.ReleaseBump) {
		t.Fatalf("spec = %+v", spec)
	}
}
