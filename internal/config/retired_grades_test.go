package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestLayerWithModelGradesLoads: a project layer that still writes
// defaults.model_grades loads, the block folded away; fugaro update removes it
// from the file (docs/grade-engines D4577).
func TestLayerWithModelGradesLoads(t *testing.T) {
	l, ps := ParseProjectRepos([]byte(liftLayerHead+"defaults:\n  model_grades:\n    strong: {model: proj-5, access: pool-a}\n  agent: {model: proj-6}\n"), ReposAnchor{Project: "acme", GCPProject: "acme-fugaro"})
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

// hostileGrades are a model_grades block holding an alias cycle, and one whose
// aliases expand tenfold per level (a few hundred bytes, a million nodes),
// both used outside the block the fold drops.
func hostileGrades(prefix string) map[string]string {
	bomb := prefix + "model_grades:\n  l0: &l0 [x, x, x, x, x, x, x, x, x, x]\n"
	for i := 1; i <= 6; i++ {
		bomb += fmt.Sprintf("  l%d: &l%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*l%d, ", i-1), 10), ", "))
	}
	return map[string]string{
		"cycle": prefix + "model_grades: &x\n  a: *x\nzzz: *x\n",
		"bomb":  bomb + "zzz: *l6\n",
	}
}

// TestRetiredGradesRefuseHostileAliases: a repository file whose dropped
// grades hold an alias cycle or an alias bomb is refused quickly, never a
// crash or an expansion (every reader of a fugaro.yaml folds the grades).
func TestRetiredGradesRefuseHostileAliases(t *testing.T) {
	for name, doc := range hostileGrades("") {
		start := time.Now()
		if _, _, ps := Resolve([]byte(doc), nil); len(ps) == 0 {
			t.Errorf("%s: the file was accepted", name)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: took %s", name, d)
		}
	}
}

// TestLayerWithModelGradesSaysSo: the parse keeps that the layer wrote grades,
// so a caller can name fugaro update; a layer without them says nothing.
func TestLayerWithModelGradesSaysSo(t *testing.T) {
	a := ReposAnchor{Project: "acme", GCPProject: "acme-fugaro"}
	l, ps := ParseProjectRepos([]byte(liftLayerHead+"defaults:\n  model_grades:\n    strong: {model: proj-5}\n"), a)
	if len(ps) > 0 || !l.HadModelGrades {
		t.Errorf("HadModelGrades = %v, problems %v, want true", l != nil && l.HadModelGrades, ps)
	}
	l, ps = ParseProjectRepos([]byte(liftLayerHead+"defaults:\n  agent: {model: proj-6}\n"), a)
	if len(ps) > 0 || l.HadModelGrades {
		t.Errorf("a layer with no grades: HadModelGrades = %v, problems %v", l != nil && l.HadModelGrades, ps)
	}
}
