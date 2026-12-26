package config

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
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

// TestRetiredGradesKeepAFoldedCommand: yaml re-emits a folded scalar with a
// more-indented line as another value, and a command that read differently
// once the grades were dropped is an executable change nobody made.
func TestRetiredGradesKeepAFoldedCommand(t *testing.T) {
	const rest = "a: >\n  sh test.sh\n    --continued\n  --end\nb:\n  - |1\n     echo hi\n"
	out, dropped, err := dropRetiredGradesBytes([]byte("model_grades: {strong: {model: m}}\n"+rest), "model_grades")
	if err != nil || !dropped || strings.Contains(string(out), "model_grades") {
		t.Fatalf("dropped %v, err %v:\n%s", dropped, err, out)
	}
	var got, want any
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte(rest), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reads as %#v, want %#v:\n%s", got, want, out)
	}
}

// A document no render keeps is refused for that, not for model_grades as an
// unknown field (#6905).
func TestRetiredGradesRenderErrorIsReported(t *testing.T) {
	doc := []byte("model_grades: {strong: {model: m}}\nnote: >+\n\u2028\n")
	if _, dropped, err := dropRetiredGradesBytes(doc, "model_grades"); err == nil || dropped {
		t.Fatalf("dropped %v, err %v, want the render's refusal", dropped, err)
	}
	_, ps := decodeBytes(doc)
	if len(ps) != 1 || ps[0].Path != "model_grades" || !strings.Contains(ps[0].Message, "read back") || strings.Contains(ps[0].Message, "alias") {
		t.Errorf("problems = %v, want the render's refusal at model_grades", ps)
	}
}
