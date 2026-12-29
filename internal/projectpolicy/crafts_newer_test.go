package projectpolicy

import "testing"

// A craft a later release publishes is skipped by a reader and refused by a
// writer's strict decode.
func TestCraftBlockFromANewerWriter(t *testing.T) {
	raw := []byte(`{"version": 16,"crafts":{"coder":{"model":"claude-opus-5-5"},"a-later-craft":{"model":"x"}}}`)
	p, _, err := Decode(raw)
	if err != nil || p.Crafts == nil || p.Crafts.Coder.Model != "claude-opus-5-5" {
		t.Errorf("Decode = %+v, %v", p, err)
	}
	if _, _, err := DecodeStrict(raw); err == nil {
		t.Error("DecodeStrict read a craft this writer does not know")
	}
}
