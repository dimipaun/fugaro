package projectpolicy

import (
	"strings"
	"testing"
)

// routedEnginesNode is a node at this version carrying a catalog and a table
// that claims one of the catalog's three models: `small`'s coder is routed, its
// senior review is not, and `large`'s coder — the model it spells over the
// `small` it extends — is not either. `large` inherits `small`'s senior review,
// so the second problem is one the catalog names through `extends` and never
// spells itself.
func routedEnginesNode() []byte {
	return []byte(`{"version": ` + itoa(Version) + `, "budget": {"mode": "observe"},` +
		`"engines": {` +
		`"small": {"crafts": {"coder": {"model": "vendor/model-a"}, "senior-review": {"model": "vendor/model-b"}}},` +
		`"large": {"extends": "small", "crafts": {"coder": {"model": "vendor/model-c"}}}},` +
		`"engine": {"default": "small"},` +
		`"model_routing": {"entries": [{"match": "vendor/model-a", "chain": [{"kind": "anthropic"}]}]}}`)
}

// fullyRoutedEnginesNode is enginesNode with a table that claims every model its
// catalog names, so nothing about the engines is left for the routing check to
// report.
func fullyRoutedEnginesNode() []byte {
	return []byte(`{"version": ` + itoa(Version) + `, "budget": {"mode": "observe"},` +
		`"engines": {` +
		`"small": {"crafts": {"coder": {"model": "vendor/model-a"}, "senior-review": {"model": "vendor/model-b"}}},` +
		`"large": {"extends": "small", "crafts": {"coder": {"model": "vendor/model-c"}}}},` +
		`"engine": {"default": "small"},` +
		`"model_routing": {"entries": [{"match": "vendor/*", "chain": [{"kind": "anthropic"}]}]}}`)
}

// TestPublishEnginesRefusesAnUnroutedModel is the rule task T2 publishes by
// (D4131): a model an engine names that no entry of the node's table matches is
// a model a run of that engine cannot call, and the problem the publisher
// refuses on names the engine, the craft and the command that writes the entry
// — never the resolver's sentence from inside a run.
//
// The two problems are one per model and not one per craft: the catalog's own
// order is read, `large` before `small`, and a craft whose model another craft
// already named is not reported twice, so a catalog whose every model inherits
// from the coder reads as the models it really names.
func TestPublishEnginesRefusesAnUnroutedModel(t *testing.T) {
	p, found, err := Decode(routedEnginesNode())
	if err != nil || !found || p == nil {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	ps := p.EngineRoutingProblems()
	if len(ps) != 2 {
		t.Fatalf("EngineRoutingProblems = %+v, want the two models the table does not claim", ps)
	}
	for i, want := range []struct{ path, model string }{
		{"engines.large.crafts.coder.model", "vendor/model-c"},
		{"engines.large.crafts.senior-review.model", "vendor/model-b"},
	} {
		if ps[i].Path != want.path {
			t.Errorf("problem %d path = %q, want %q: the refusal names the engine and the craft a person wrote", i, ps[i].Path, want.path)
		}
		for _, part := range []string{want.model, "fugaro routing"} {
			if !strings.Contains(ps[i].Message, part) {
				t.Errorf("problem %d message %q does not name %q", i, ps[i].Message, part)
			}
		}
	}
	if strings.Contains(ps[0].Message+ps[1].Message, "vendor/model-a") {
		t.Errorf("the check reports the model the table claims: %+v", ps)
	}

	// The three states that are not this rule: a catalog the table claims whole,
	// a project that names no engine, and one that publishes no table at all —
	// the last the gate ModelRoutingProblems itself reads, since with no table
	// nothing is routed and every model is served as it was.
	q, _, err := Decode(fullyRoutedEnginesNode())
	if err != nil {
		t.Fatal(err)
	}
	if got := q.EngineRoutingProblems(); len(got) != 0 {
		t.Errorf("a catalog the table claims whole is reported: %+v", got)
	}
	noEngines, _, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "budget": {"mode": "observe"},` +
		`"model_routing": {"entries": [{"match": "vendor/model-a", "chain": [{"kind": "anthropic"}]}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := noEngines.EngineRoutingProblems(); len(got) != 0 {
		t.Errorf("a project that names no engine is reported: %+v", got)
	}
	noTable, _, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "budget": {"mode": "observe"},` +
		`"engines": {"small": {"crafts": {"coder": {"model": "vendor/model-a"}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := noTable.EngineRoutingProblems(); len(got) != 0 {
		t.Errorf("a project that publishes no table is reported: %+v", got)
	}
	var nilPolicy *Policy
	if got := nilPolicy.EngineRoutingProblems(); got != nil {
		t.Errorf("a nil node is reported: %+v", got)
	}
}

// TestEngineProblemsNamesAStrengthTie: the node's decode asks the catalog no
// rule, so the publisher's check is the one place a tie is seen, and it is
// seen with no routing table too.
func TestEngineProblemsNamesAStrengthTie(t *testing.T) {
	one := 1
	p, _, err := Decode(routedEnginesNode())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"large", "small"} {
		e := p.Engines[name]
		e.Strength = &one
		p.Engines[name] = e
	}
	ps := p.EngineProblems()
	if len(ps) != 3 || ps[0].Path != "engines.small.strength" || !strings.Contains(ps[0].Message, "share strength 1") {
		t.Fatalf("EngineProblems = %+v, want the tie, then the two unrouted models", ps)
	}
	if ps[1].Path != "engines.large.crafts.coder.model" {
		t.Errorf("problem 1 path = %q, want the routing problems after the catalog's", ps[1].Path)
	}
	p.ModelRouting = nil
	if ps := p.EngineProblems(); len(ps) != 1 || ps[0].Path != "engines.small.strength" {
		t.Errorf("EngineProblems with no table = %+v, want the tie alone", ps)
	}
	if ps := (*Policy)(nil).EngineProblems(); ps != nil {
		t.Errorf("a nil policy reports %+v", ps)
	}
}
