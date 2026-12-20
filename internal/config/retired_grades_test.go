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

// TestRetiredGradesKeepAnAnchorTheRestUses: an anchor defined inside the
// dropped grades and used elsewhere in a repository's file still reads (the
// project layer refuses anchors outright).
func TestRetiredGradesKeepAnAnchorTheRestUses(t *testing.T) {
	repo := "model_grades:\n  strong: {model: &pr acme}\nversion: 1\nproject: *pr\ngcp_project: acme-fugaro\ngit: {provider: github}\n" + liftFileWorkflows
	cfg, _, ps := Resolve([]byte(repo), nil)
	if len(ps) > 0 || cfg == nil || cfg.Project != "acme" {
		t.Errorf("the repository file: problems %v", ps)
	}

}
