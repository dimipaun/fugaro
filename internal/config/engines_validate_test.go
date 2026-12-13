package config

import (
	"strings"
	"testing"
)

// The engines catalog's rules (docs/engines/spec.md as amended by its
// reconciliation, D4131): every problem config.ValidateEngines refuses, one
// each, naming the key the operator wrote and the fix. The fixtures below are
// the project layer's defaults.engines and defaults.engine, which is where the
// catalog and the pick are written (D4122), so a refusal here is one the load
// itself makes — the wiring in validateLayer is part of what these pin.

// enginesLayer parses a project layer whose defaults: block is body, and
// returns the refusals.
func enginesLayer(t *testing.T, body string) []Problem {
	t.Helper()
	_, ps := ParseProjectLayer([]byte(enginesHead+"defaults:\n"+body), testAnchor)
	return ps
}

// TestEnginesUnknownCraftRefused: an engine's crafts are the five of the
// recipe and no other name, so a misspelt one is refused at the key rather
// than quietly setting nothing.
func TestEnginesUnknownCraftRefused(t *testing.T) {
	ps := enginesLayer(t, "  engines:\n    fast:\n      crafts:\n        wizard: {model: vendor/model-a}\n")
	if got := strings.Join(problemTexts(ps), "\n"); !strings.Contains(got, "defaults.engines.fast.crafts.wizard") {
		t.Errorf("refusals =\n%s\nwant one naming defaults.engines.fast.crafts.wizard", got)
	}
}

// TestEnginesAccessRefused: an engine names a model and never a credential
// (D4131), because the craft's access stays the project's and the routing
// table is what serves the model with it. This is the red step: nothing
// refuses an access in an engine until ValidateEngines exists.
func TestEnginesAccessRefused(t *testing.T) {
	ps := enginesLayer(t, "  engines:\n    fast:\n      crafts:\n        coder: {model: vendor/model-a, access: openrouter-main}\n")
	got := strings.Join(problemTexts(ps), "\n")
	if !strings.Contains(got, "defaults.engines.fast.crafts.coder.access") {
		t.Errorf("refusals =\n%s\nwant one naming defaults.engines.fast.crafts.coder.access", got)
	}
}

// TestEnginesExtendsChainRefused: an engine extends one that extends none, so
// a craft's model reads off it in one step (D4120). An engine extending an
// engine that itself extends another is refused, at the key that wrote the
// second hop.
func TestEnginesExtendsChainRefused(t *testing.T) {
	ps := enginesLayer(t, "  engines:\n"+
		"    base:\n      crafts:\n        coder: {model: vendor/model-a}\n"+
		"    mid:\n      extends: base\n"+
		"    top:\n      extends: mid\n")
	got := strings.Join(problemTexts(ps), "\n")
	if !strings.Contains(got, "defaults.engines.top.extends") {
		t.Errorf("refusals =\n%s\nwant one naming defaults.engines.top.extends", got)
	}
	if strings.Contains(got, "defaults.engines.mid.extends") {
		t.Errorf("refusals =\n%s\nwant no problem for mid, which extends an engine that extends none", got)
	}
}

// TestEnginesExtendsUnknownRefused: extends naming no engine of the catalog is
// refused at the key, naming what the catalog holds.
func TestEnginesExtendsUnknownRefused(t *testing.T) {
	ps := enginesLayer(t, "  engines:\n    fast:\n      extends: nope\n      crafts:\n        coder: {model: vendor/model-a}\n")
	if got := strings.Join(problemTexts(ps), "\n"); !strings.Contains(got, "defaults.engines.fast.extends") {
		t.Errorf("refusals =\n%s\nwant one naming defaults.engines.fast.extends", got)
	}
}

// TestEnginesDefaultMustBeInCatalog: the default, every repositories entry and
// every area's engine name a catalog engine, and a name the catalog does not
// hold is refused at the key that wrote it (D4131).
func TestEnginesDefaultMustBeInCatalog(t *testing.T) {
	ps := enginesLayer(t, "  engines:\n    fast:\n      crafts:\n        coder: {model: vendor/model-a}\n"+
		"  engine:\n"+
		"    default: nope\n"+
		"    repos:\n      acme/web: also-nope\n"+
		"    areas:\n      - name: ui\n        match: 'web/**'\n        engine: still-nope\n")
	got := strings.Join(problemTexts(ps), "\n")
	for _, want := range []string{
		"defaults.engine.default",
		"defaults.engine.repos.acme/web",
		"defaults.engine.areas[0].engine",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("refusals =\n%s\nwant one naming %s", got, want)
		}
	}
}

// TestEnginesBadNameRefused: an engine's name is 1 to 32 of A-Z, a-z, 0-9 and
// '-', the shape `fugaro run --engine` takes and the task carries (D4131).
func TestEnginesBadNameRefused(t *testing.T) {
	for _, name := range []string{"bad.name", strings.Repeat("a", 33), "no space"} {
		ps := enginesLayer(t, "  engines:\n    "+name+":\n      crafts:\n        coder: {model: vendor/model-a}\n")
		if got := strings.Join(problemTexts(ps), "\n"); !strings.Contains(got, "defaults.engines."+name) {
			t.Errorf("name %q: refusals =\n%s\nwant one naming defaults.engines.%s", name, got, name)
		}
	}
}

// TestEnginesMergeJudgeMustMatchCoder: the merge judge runs the coder's slot
// (config.CraftMergeJudge), so a merge-judge model that differs from the
// engine's coder model is refused at the key (D4131).
func TestEnginesMergeJudgeMustMatchCoder(t *testing.T) {
	ps := enginesLayer(t, "  engines:\n    fast:\n      crafts:\n"+
		"        coder: {model: vendor/model-a}\n"+
		"        merge-judge: {model: vendor/model-b}\n")
	if got := strings.Join(problemTexts(ps), "\n"); !strings.Contains(got, "defaults.engines.fast.crafts.merge-judge.model") {
		t.Errorf("refusals =\n%s\nwant one naming defaults.engines.fast.crafts.merge-judge.model", got)
	}
}

// TestEnginesValidCatalogPasses: a catalog that keeps every rule yields no
// problem — a merge judge that matches the coder it inherits included — and
// the exported rule answers the same way the load does, so T7 can call it on a
// write.
func TestEnginesValidCatalogPasses(t *testing.T) {
	l := mustLayer(t, enginesHead+
		"defaults:\n"+
		"  engines:\n"+
		"    fast:\n"+
		"      description: the cheap pair\n"+
		"      crafts:\n"+
		"        coder: {model: vendor/model-a}\n"+
		"        review: {model: vendor/model-b}\n"+
		"        senior-review: {model: vendor/model-c}\n"+
		"        security-review: {model: vendor/model-c}\n"+
		"        merge-judge: {model: vendor/model-a}\n"+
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
	if ps := ValidateEngines(l.Defaults.Engines, l.Defaults.Engine, "defaults.engines", "defaults.engine"); len(ps) > 0 {
		t.Errorf("ValidateEngines on a valid catalog = %v, want none", ps)
	}
}
