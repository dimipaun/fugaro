package config

import "testing"

// TestLayerWithModelGradesLoads: a project layer that still writes
// defaults.model_grades loads, the block folded away; fugaro update removes it
// from the file (docs/grade-engines D4577).
func TestLayerWithModelGradesLoads(t *testing.T) {
	l, ps := ParseProjectLayer([]byte(liftLayerHead+"defaults:\n  model_grades:\n    strong: {model: proj-5, access: pool-a}\n  agent: {model: proj-6}\n"), LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("the layer was refused: %v", ps)
	}
	if l.Defaults.Agent.Model != "proj-6" {
		t.Errorf("defaults.agent.model = %q, want the rest of the layer read", l.Defaults.Agent.Model)
	}
	if string(l.Raw) == "" || l.SHA256 != LayerSum(l.Raw) {
		t.Error("the layer's bytes and sum are not the file's own")
	}
}
