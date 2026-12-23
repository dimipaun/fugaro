package orchestrator_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// contextDoc is the fixture with wi-1 naming wi-2 through @item and
// publications_from, both items moved to repositories that make it valid.
func contextDoc(t *testing.T) map[string]any {
	t.Helper()
	doc := document(t, readFixture(t))
	up := workItemAt(t, doc, 1)
	up["repo"] = "owner/upstream"
	w := workItemAt(t, doc, 0)
	w["context"] = []any{"owner/upstream@item:wi-2", "owner/lib@main", "owner/docs"}
	w["publish"] = []any{"java-api"}
	w["publications_from"] = []any{"wi-2:java-api"}
	return doc
}

func TestWorkItemContextRoundTrip(t *testing.T) {
	p, err := orchestrator.DecodePatch([]byte(`{"base_rev":0,"ops":[{"op":"work_item_upsert","work_item":{"id":"b","title":"t","repo":"Owner/Repo","recipe":"standard","rigor_tier":"small","brief":"b","context":["Owner/Lib@main"],"publish":["api"]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	s := orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: "aurora", Role: orchestrator.RoleOrchestrator}
	next, err := orchestrator.Apply(s, p, orchestrator.Actor{Class: orchestrator.Session, Name: "owner", Now: compatNow})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := orchestrator.EncodeState(next)
	if err != nil {
		t.Fatal(err)
	}
	patchSch := compileSchema(t, "../../schemas/orchestrator-patch.schema.json")
	pj, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(pj))
	if err != nil {
		t.Fatal(err)
	}
	if err := patchSch.Validate(inst); err != nil {
		t.Fatalf("the patch schema refuses the new fields: %v", err)
	}
	back, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatal(err)
	}
	w := back.WorkItems[0]
	if !reflect.DeepEqual(w.Context, []string{"owner/lib@main"}) || !reflect.DeepEqual(w.Publish, []string{"api"}) {
		t.Fatalf("context = %v, publish = %v", w.Context, w.Publish)
	}
	empty := w
	empty.PublicationsFrom = []string{}
	if orchestrator.SpecDigest(empty) != orchestrator.SpecDigest(w) {
		t.Fatal("an empty list and an absent one digest differently")
	}
}

func TestWorkItemContextPinsOnIntent(t *testing.T) {
	doc := contextDoc(t)
	it := listAt(t, doc, "intents")[0].(map[string]any)
	it["context"] = []any{"owner/upstream@" + strings.Repeat("a", 40)}
	it["publication_inputs"] = []any{map[string]any{"name": "java-api", "version": "1.2.0-abc", "run": "20261107-090000-abcd"}}
	s, err := orchestrator.DecodeState(remarshal(t, doc))
	if err != nil {
		t.Fatal(err)
	}
	stateSch := compileSchema(t, "../../schemas/orchestrator-state.schema.json")
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(remarshal(t, doc)))
	if err != nil {
		t.Fatal(err)
	}
	if err := stateSch.Validate(inst); err != nil {
		t.Fatalf("the state schema refuses the new fields: %v", err)
	}
	c := s.Clone()
	c.Intents[0].Context[0] = "changed"
	c.Intents[0].PublicationInputs[0].Name = "changed"
	if s.Intents[0].Context[0] == "changed" || s.Intents[0].PublicationInputs[0].Name == "changed" {
		t.Fatal("Clone shares an intent's pins")
	}
	it["context"] = []any{"owner/upstream@item:wi-2"}
	if _, err := orchestrator.DecodeState(remarshal(t, doc)); err == nil {
		t.Fatal("an unpinned entry on an intent was read")
	}
}

func TestValidateItemRefs(t *testing.T) {
	if _, err := orchestrator.DecodeState(remarshal(t, contextDoc(t))); err != nil {
		t.Fatal(err)
	}
	for name, set := range map[string][2]any{
		"unknown item":        {"context", "owner/upstream@item:nope"},
		"cross orchestrator":  {"context", "owner/upstream@item:other/wi-2"},
		"itself":              {"context", "owner/repo@item:wi-1"},
		"repository mismatch": {"context", "owner/other@item:wi-2"},
		"empty ref":           {"context", "owner/lib@"},
		"not a repository":    {"context", "lib"},
		"from unknown item":   {"publications_from", "nope:api"},
		"from itself":         {"publications_from", "wi-1:api"},
		"from cross":          {"publications_from", "other/wi-2:api"},
		"bad name":            {"publish", "Java_API"},
	} {
		doc := contextDoc(t)
		workItemAt(t, doc, 0)[set[0].(string)] = []any{set[1]}
		if _, err := orchestrator.DecodeState(remarshal(t, doc)); err == nil {
			t.Errorf("%s: %v was read", name, set[1])
		}
	}
}

// An item another names only through context or publications_from stays: the
// document would not read back without it.
func TestValidateItemRefsHoldTheUpstream(t *testing.T) {
	for _, field := range []string{"context", "publications_from"} {
		doc := contextDoc(t)
		w := workItemAt(t, doc, 0)
		delete(w, "context")
		delete(w, "publications_from")
		w[field] = []any{map[string]string{"context": "owner/upstream@item:wi-2", "publications_from": "wi-2:java-api"}[field]}
		s, err := orchestrator.DecodeState(remarshal(t, doc))
		if err != nil {
			t.Fatal(err)
		}
		if !s.WorkItems[0].Names("wi-2") {
			t.Errorf("%s does not name its upstream", field)
		}
	}
}

// A v5 node's approvals and intents are still its items' own.
func TestMigrateV5KeepsApprovals(t *testing.T) {
	doc := document(t, readFixture(t))
	doc["schema_version"] = 5
	old := mustDecode(t, remarshal(t, doc), false)
	w := old.WorkItems[0]
	v5 := orchestrator.SpecDigestV5(w)
	old.WorkItems[0].Approved.SpecDigest = v5
	old.Intents[0].SpecDigest = v5

	got, changed := orchestrator.Migrate(old)
	if !changed || got.SchemaVersion != orchestrator.SchemaVersion {
		t.Fatalf("changed = %v, version = %d", changed, got.SchemaVersion)
	}
	want := orchestrator.SpecDigest(w)
	if want == v5 {
		t.Fatal("the new fields are not in the digest")
	}
	if got.WorkItems[0].Approved.SpecDigest != want || got.Intents[0].SpecDigest != want {
		t.Fatalf("approval %s, intent %s, want %s", got.WorkItems[0].Approved.SpecDigest, got.Intents[0].SpecDigest, want)
	}
}
