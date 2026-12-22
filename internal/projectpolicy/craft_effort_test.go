package projectpolicy

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func effortNode(members string) []byte {
	return []byte(`{"version": ` + itoa(Version) + `, ` + members + `}`)
}

const engineEffort = `"engines": {"deep": {"crafts": {"coder": {"model": "claude-opus-5-5", "effort": "%s"}}}}`

func TestNodeCraftsDecodeEffort(t *testing.T) {
	p, found, err := Decode(effortNode(`"crafts": {"coder": {"effort": "high"}, "review": {"effort": "max"}}`))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v), want the node read", found, err)
	}
	if p.Crafts == nil || p.Crafts.Coder.Effort != "high" || p.Crafts.Review.Effort != "max" {
		t.Errorf("crafts = %+v, want the efforts kept", p.Crafts)
	}
	if p.Version != Version {
		t.Errorf("version = %d, want %d: an effort moves no version (D4644)", p.Version, Version)
	}
}

func TestNodeCraftsRefuseBadEffort(t *testing.T) {
	for _, decode := range []func([]byte) (*Policy, bool, error){Decode, DecodeStrict} {
		if _, _, err := decode(effortNode(`"crafts": {"coder": {"effort": "turbo"}}`)); err == nil || !strings.Contains(err.Error(), "effort") {
			t.Errorf("err = %v, want a refusal naming the effort: a top-level craft is strict for every reader", err)
		}
	}
}

func TestNodeEngineEffortReadByLenientReader(t *testing.T) {
	p, _, err := Decode(effortNode(strings.Replace(engineEffort, "%s", "xhigh", 1)))
	if err != nil || p.Engines["deep"].Crafts["coder"].Effort != "xhigh" {
		t.Fatalf("Decode = (%+v, %v), want the engine's effort kept", p, err)
	}
	p, _, err = Decode(effortNode(strings.Replace(engineEffort, "%s", "turbo", 1)))
	if err != nil {
		t.Fatalf("Decode refused a bad engine effort: %v, want it dropped", err)
	}
	if c := p.Engines["deep"].Crafts["coder"]; c.Effort != "" || c.Model != "claude-opus-5-5" {
		t.Errorf("craft = %+v, want the bad effort dropped and the model kept", c)
	}
}

func TestNodeEngineBadEffortRefusedByWriter(t *testing.T) {
	if _, _, err := DecodeStrict(effortNode(strings.Replace(engineEffort, "%s", "turbo", 1))); err == nil || !strings.Contains(err.Error(), "effort") {
		t.Errorf("err = %v, want the writer's strict read to refuse a bad engine effort", err)
	}
	if _, _, err := DecodeStrict(effortNode(strings.Replace(engineEffort, "%s", "low", 1))); err != nil {
		t.Errorf("err = %v, want a valid engine effort read", err)
	}
}

// previousCraft is Craft as the release before C1 had it: the older reader.
type previousCraft struct {
	Model  string `json:"model,omitempty"`
	Access string `json:"access,omitempty"`
}

func TestOlderReaderRefusesNodeEffort(t *testing.T) {
	var doc struct {
		Crafts  map[string]json.RawMessage `json:"crafts"`
		Engines map[string]struct {
			Crafts map[string]json.RawMessage `json:"crafts"`
		} `json:"engines"`
	}
	raw := effortNode(`"crafts": {"coder": {"effort": "high"}}, ` + strings.Replace(engineEffort, "%s", "high", 1))
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	strict := func(b json.RawMessage) error {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		var c previousCraft
		return dec.Decode(&c)
	}
	if err := strict(doc.Crafts["coder"]); err == nil {
		t.Error("an older reader accepted a top-level craft's effort: it is strict for every reader, so the rollout order is T7's (D4644)")
	}
	// An older reader's lenient engines read ignores the unknown member; only
	// the writer's strict read (DecodeStrict) refuses it.
	lenient := json.NewDecoder(bytes.NewReader(doc.Engines["deep"].Crafts["coder"]))
	var c previousCraft
	if err := lenient.Decode(&c); err != nil || c.Model != "claude-opus-5-5" {
		t.Errorf("lenient older read = (%+v, %v), want the model kept and effort ignored", c, err)
	}
}
