package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The engines catalog's rules (docs/engines/spec.md as amended by its
// reconciliation, D4131): every problem config.ValidateEngines refuses, one
// each, naming the key the operator wrote and the fix. The fixtures are the
// local config's engines and engine blocks, the one place the catalog and the
// pick are written (D5090).

// enginesDoc is the two blocks of body as the local config decodes them.
func enginesDoc(t *testing.T, body string) (Engines, LayerEngine) {
	t.Helper()
	var doc struct {
		Engines Engines     `yaml:"engines"`
		Engine  LayerEngine `yaml:"engine"`
	}
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Engines, doc.Engine
}

// enginesProblems is what the rule refuses of body.
func enginesProblems(t *testing.T, body string) []Problem {
	t.Helper()
	cat, pick := enginesDoc(t, body)
	return ValidateEngines(cat, pick, "engines", "engine")
}

// TestEnginesUnknownCraftRefused: an engine's crafts are the five of the
// recipe and no other name, so a misspelt one is refused at the key rather
// than quietly setting nothing.
func TestEnginesUnknownCraftRefused(t *testing.T) {
	ps := enginesProblems(t, "  engines:\n    fast:\n      crafts:\n        wizard: {model: vendor/model-a}\n")
	if got := strings.Join(problemTexts(ps), "\n"); !strings.Contains(got, "engines.fast.crafts.wizard") {
		t.Errorf("refusals =\n%s\nwant one naming engines.fast.crafts.wizard", got)
	}
}

// TestEnginesAccessRefused: an engine names a model and never a credential
// (D4131), because the craft's access stays the project's and the routing
// table is what serves the model with it. It walks CraftNames, so a craft
// added without the refusal fails here rather than slipping an access in.
func TestEnginesAccessRefused(t *testing.T) {
	for _, name := range CraftNames {
		ps := enginesProblems(t, "  engines:\n    fast:\n      crafts:\n        "+name+": {model: vendor/model-a, access: openrouter-main}\n")
		got := strings.Join(problemTexts(ps), "\n")
		if want := "engines.fast.crafts." + name + ".access"; !strings.Contains(got, want) {
			t.Errorf("craft %s: refusals =\n%s\nwant one naming %s", name, got, want)
		}
	}
}

// TestEnginesExtendsChainRefused: an engine extends one that extends none, so
// a craft's model reads off it in one step (D4120). An engine extending an
// engine that itself extends another is refused, at the key that wrote the
// second hop.
func TestEnginesExtendsChainRefused(t *testing.T) {
	ps := enginesProblems(t, "  engines:\n"+
		"    base:\n      crafts:\n        coder: {model: vendor/model-a}\n"+
		"    mid:\n      extends: base\n"+
		"    top:\n      extends: mid\n")
	got := strings.Join(problemTexts(ps), "\n")
	if !strings.Contains(got, "engines.top.extends") {
		t.Errorf("refusals =\n%s\nwant one naming engines.top.extends", got)
	}
	if strings.Contains(got, "engines.mid.extends") {
		t.Errorf("refusals =\n%s\nwant no problem for mid, which extends an engine that extends none", got)
	}
}

// TestEnginesExtendsUnknownRefused: extends naming no engine of the catalog is
// refused at the key, naming what the catalog holds.
func TestEnginesExtendsUnknownRefused(t *testing.T) {
	ps := enginesProblems(t, "  engines:\n    fast:\n      extends: nope\n      crafts:\n        coder: {model: vendor/model-a}\n")
	if got := strings.Join(problemTexts(ps), "\n"); !strings.Contains(got, "engines.fast.extends") {
		t.Errorf("refusals =\n%s\nwant one naming engines.fast.extends", got)
	}
}

// TestEnginesDefaultMustBeInCatalog: the default, every repositories entry and
// every area's engine name a catalog engine, and a name the catalog does not
// hold is refused at the key that wrote it (D4131).
func TestEnginesDefaultMustBeInCatalog(t *testing.T) {
	ps := enginesProblems(t, "  engines:\n    fast:\n      crafts:\n        coder: {model: vendor/model-a}\n"+
		"  engine:\n"+
		"    default: nope\n"+
		"    repos:\n      acme/web: also-nope\n"+
		"    areas:\n      - name: ui\n        match: 'web/**'\n        engine: still-nope\n")
	got := strings.Join(problemTexts(ps), "\n")
	for _, want := range []string{
		"engine.default",
		"engine.repos.acme/web",
		"engine.areas[0].engine",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("refusals =\n%s\nwant one naming %s", got, want)
		}
	}
}

// TestValidateEnginesAcceptsNoneAsAPick: `none` is the word that clears the
// default and a repository's pick, and never an area's engine; a catalog that
// already holds an engine of that name still loads (D5177, D5179).
func TestValidateEnginesAcceptsNoneAsAPick(t *testing.T) {
	catalog := "  engines:\n    fast:\n      crafts:\n        coder: {model: vendor/model-a}\n"
	if ps := enginesProblems(t, catalog+"  engine:\n    default: none\n    repos:\n      acme/web: none\n"); len(ps) != 0 {
		t.Errorf("none as the default and a repos value is refused: %v", problemTexts(ps))
	}
	if ps := enginesProblems(t, "  engine:\n    default: none\n"); len(ps) != 0 {
		t.Errorf("none with an empty catalog is refused: %v", problemTexts(ps))
	}
	ps := enginesProblems(t, catalog+"  engine:\n    areas:\n      - name: ui\n        match: 'web/**'\n        engine: none\n")
	if got := strings.Join(problemTexts(ps), "\n"); !strings.Contains(got, "engine.areas[0].engine") {
		t.Errorf("none as an area's engine: refusals =\n%s", got)
	}
	// An engine an earlier release let be named none must not fail the load.
	if ps := enginesProblems(t, "  engines:\n    none:\n      crafts:\n        coder: {model: vendor/model-a}\n  engine:\n    default: none\n"); len(ps) != 0 {
		t.Errorf("an existing engine named none is refused: %v", problemTexts(ps))
	}
}

// TestEnginesBadNameRefused: an engine's name is 1 to 32 of A-Z, a-z, 0-9 and
// '-', the shape `fugaro run --engine` takes and the task carries (D4131).
func TestEnginesBadNameRefused(t *testing.T) {
	for _, name := range []string{"bad.name", strings.Repeat("a", 33), "no space"} {
		ps := enginesProblems(t, "  engines:\n    "+name+":\n      crafts:\n        coder: {model: vendor/model-a}\n")
		if got := strings.Join(problemTexts(ps), "\n"); !strings.Contains(got, "engines."+name) {
			t.Errorf("name %q: refusals =\n%s\nwant one naming engines.%s", name, got, name)
		}
	}
}

// TestEnginesMergeJudgeMayDifferFromCoder: an engine's merge-judge names its
// own model, with or without a coder beside it.
func TestEnginesMergeJudgeMayDifferFromCoder(t *testing.T) {
	for name, crafts := range map[string]string{
		"differs":  "        coder: {model: vendor/model-a}\n        merge-judge: {model: vendor/model-b}\n",
		"no coder": "        merge-judge: {model: vendor/model-b}\n",
	} {
		ps := enginesProblems(t, "  engines:\n    fast:\n      crafts:\n"+crafts)
		if len(ps) > 0 {
			t.Errorf("%s: refusals = %v, want none", name, problemTexts(ps))
		}
	}
}

// TestEnginesValidCatalogPasses: a catalog that keeps every rule yields no
// problem, a merge judge with a model of its own included. It is the rule the
// writers call on a write.
func TestEnginesValidCatalogPasses(t *testing.T) {
	ps := enginesProblems(t, ""+
		"  engines:\n"+
		"    fast:\n"+
		"      description: the cheap pair\n"+
		"      crafts:\n"+
		"        coder: {model: vendor/model-a}\n"+
		"        review: {model: vendor/model-b}\n"+
		"        senior-review: {model: vendor/model-c}\n"+
		"        security-review: {model: vendor/model-c}\n"+
		"        merge-judge: {model: vendor/model-e}\n"+
		"    careful:\n"+
		"      extends: fast\n"+
		"      crafts:\n"+
		"        review: {model: vendor/model-d}\n"+
		"  engine:\n"+
		"    default: fast\n"+
		"    repos:\n"+
		"      acme/web: careful\n"+
		"    areas:\n"+
		"      - name: ui\n"+
		"        match: 'web/**'\n"+
		"        engine: careful\n"+
		"      - name: api\n"+
		"        members:\n"+
		"          - {repo: acme/api}\n"+
		"        engine: fast\n")
	if len(ps) > 0 {
		t.Errorf("ValidateEngines on a valid catalog = %v, want none", ps)
	}
}

// TestEnginesStrengthUnique: the ladder orders the catalog by strength
// (D4571), so two engines with one strength are one refusal naming both, a
// strength below 1 is refused, and an engine with none is unchanged.
func TestEnginesStrengthUnique(t *testing.T) {
	ok := enginesProblems(t, "  engines:\n"+
		"    fast:\n      strength: 10\n      crafts:\n        coder: {model: vendor/model-a}\n"+
		"    big:\n      strength: 20\n      crafts:\n        coder: {model: vendor/model-b}\n"+
		"    plain:\n      crafts:\n        coder: {model: vendor/model-c}\n")
	if len(ok) > 0 {
		t.Errorf("unique strengths: refusals = %v, want none", problemTexts(ok))
	}
	dup := problemTexts(enginesProblems(t, "  engines:\n"+
		"    fast:\n      strength: 10\n      crafts:\n        coder: {model: vendor/model-a}\n"+
		"    big:\n      strength: 10\n      crafts:\n        coder: {model: vendor/model-b}\n"))
	if len(dup) != 1 || !strings.Contains(dup[0], "big") || !strings.Contains(dup[0], "fast") {
		t.Errorf("duplicate strength: refusals = %v, want one naming big and fast", dup)
	}
	low := strings.Join(problemTexts(enginesProblems(t, "  engines:\n    fast:\n      strength: 0\n      crafts:\n        coder: {model: vendor/model-a}\n")), "\n")
	if !strings.Contains(low, "engines.fast.strength") {
		t.Errorf("strength 0: refusals =\n%s\nwant one naming engines.fast.strength", low)
	}
}

func problemTexts(ps []Problem) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		if p.Path == "" {
			out = append(out, p.Message)
			continue
		}
		out = append(out, p.Path+": "+p.Message)
	}
	return out
}
