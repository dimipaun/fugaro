package task

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestTaskEngineRoundTrips pins Spec.Engine on the task wire (B2): a launch
// that names an engine writes `engine` with the name, the runner reads the same
// name back, and a spec that names none writes no key at all — so a launch
// without --engine is byte-identical to what the previous release wrote, which
// is what lets a project with no engines run exactly as today.
func TestTaskEngineRoundTrips(t *testing.T) {
	spec, err := Parse([]byte(specHead + `,"engine":"V8"}`))
	if err != nil {
		t.Fatalf("a task naming an engine: %v", err)
	}
	if spec.Engine != "V8" {
		t.Fatalf("Parse read engine %q, want %q", spec.Engine, "V8")
	}
	out, err := spec.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var emitted map[string]json.RawMessage
	if err := json.Unmarshal(out, &emitted); err != nil {
		t.Fatal(err)
	}
	if raw, ok := emitted["engine"]; !ok || string(raw) != `"V8"` {
		t.Fatalf("a spec naming an engine marshalled engine as %s (present=%v), want %q", raw, ok, `"V8"`)
	}
	again, err := Parse(out)
	if err != nil {
		t.Fatalf("re-parsing a marshalled engine spec: %v", err)
	}
	if again.Engine != "V8" {
		t.Errorf("round trip read engine %q, want %q", again.Engine, "V8")
	}

	// No engine: no key, and the empty value reads back as none.
	none, err := Parse([]byte(specHead + `}`))
	if err != nil {
		t.Fatalf("a task naming no engine: %v", err)
	}
	if none.Engine != "" {
		t.Errorf("a task naming no engine read engine %q, want empty", none.Engine)
	}
	outNone, err := none.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var emittedNone map[string]json.RawMessage
	if err := json.Unmarshal(outNone, &emittedNone); err != nil {
		t.Fatal(err)
	}
	if _, ok := emittedNone["engine"]; ok {
		t.Errorf("a spec naming no engine marshalled an engine key: %s", outNone)
	}
}

// TestTaskEngineRefusesAModelShape pins the one shape an engine's name may have,
// at both places a task is judged (D4130, D4131): Spec.Validate refuses a value
// that is not 1-32 of [A-Za-z0-9-], so a model ID — which carries '/' or '.' —
// never passes, and schemas/task.schema.json carries the same pattern as its
// own. The two are one rule with two readers, and this holds them together: a
// model spelled in this field is refused where the task is written and again
// where it is read, rather than resolved into a call the owner never chose.
//
// The rule is a shape and no more: a credential reference has the same shape —
// "acme-review", a Claude account name — and passes it, so what refuses a
// credential is the catalog lookup at launch and in the runner (D4130), not
// this pattern. The last accepted name below pins that.
func TestTaskEngineRefusesAModelShape(t *testing.T) {
	base := func(engine string) *Spec {
		s, err := Parse([]byte(specHead + `}`))
		if err != nil {
			t.Fatal(err)
		}
		s.Engine = engine
		return s
	}
	for _, ok := range []string{
		"V8", "V8-secure", "v6", "a", strings.Repeat("a", 32),
		"acme-review", // a credential-shaped name: the pattern does not judge it, the catalog does (D4130)
	} {
		if err := base(ok).Validate(); err != nil {
			t.Errorf("engine %q: %v, want accepted", ok, err)
		}
	}
	for _, bad := range []string{
		"vendor/model-a",          // a model ID: the shape the field must never carry
		"anthropic/claude-opus-5", // another model ID
		"claude-opus-5.1",         // a model ID with a dot
		"a b",                     // a space
		"a_b",                     // an underscore
		"V8 ",                     // a trailing space
		strings.Repeat("a", 33),   // one past the cap
	} {
		if err := base(bad).Validate(); err == nil || !strings.Contains(err.Error(), "engine") {
			t.Errorf("engine %q: err = %v, want a refusal naming engine", bad, err)
		}
	}

	// The schema half of the one rule: its `engine` property is a string whose
	// pattern is task.EngineNameRE, and that pattern refuses a model shape.
	data, err := os.ReadFile("../../schemas/task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	raw, ok := doc.Properties["engine"]
	if !ok {
		t.Fatal("schemas/task.schema.json has no engine property: it is additionalProperties:false and rejects the task a launcher writes")
	}
	var rule struct {
		Type    string `json:"type"`
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal(raw, &rule); err != nil {
		t.Fatal(err)
	}
	if rule.Type != "string" {
		t.Errorf("engine type = %q, want string", rule.Type)
	}
	if rule.Pattern != EngineNameRE.String() {
		t.Errorf("engine pattern %q != task.EngineNameRE %q", rule.Pattern, EngineNameRE.String())
	}
	schema := regexp.MustCompile(rule.Pattern)
	if schema.MatchString("vendor/model-a") {
		t.Error("the schema's engine pattern accepts a model ID")
	}
	if !schema.MatchString("V8") {
		t.Error("the schema's engine pattern refuses a plain name")
	}
}
