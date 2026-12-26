package projectpolicy

import (
	"fmt"
	"maps"
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/engine"
	"github.com/dimipaun/fugaro/internal/routing"
)

// EngineRoutingProblems reports every model an engine of this node names that
// the node's routing table does not claim, with the path a refusal prints
// (docs/engines, D4131).
//
// It is GradePriceProblems' shape one member over, and the same rule as the one
// the table's own checks put on the crafts and the grades: a model a run can be
// sent to has to be one the table answers, because a run with no entry for its
// model cannot start (R1, R22). An engine is the third place the node names such
// a model — the crafts and the two grades are the others — and it is the one the
// table's own check cannot see, because the models of a catalog are read by this
// package and not by publishedModels: the path below names the engine and the
// craft, which is what the operator wrote and what `fugaro routing` would fix.
//
// Each engine is judged on the lineup a run would really resolve — engine.Resolve
// over the catalog, with the engine named as the project's own pick, so `extends`
// and craft inheritance are applied — rather than on the crafts it spells: an
// engine that extends another runs the parent's models too, and one that names
// only a coder runs its model in every craft that follows the coder. A model two
// engines name is reported once, at the first engine and craft of the catalog's
// own order that reaches it, so a catalog whose models are all unrouted reads as
// one line per model rather than one per craft that inherits it.
//
// A node that names no engine is not asked, and neither is one with no table:
// a project with no engines runs exactly as it did before engines existed, and a
// project that publishes no table reaches its models as it always has, which is
// the state an installation that has not migrated is in (RT4, D3170). The
// table's presence is the gate, and it is ModelRoutingProblems' own: with no
// table nothing is routed and every model is served as it was, so refusing an
// engine's models there would refuse a project the crafts and the grades are
// never asked about either.
func (p *Policy) EngineRoutingProblems() []config.Problem {
	if p == nil || len(p.Engines) == 0 || p.ModelRouting == nil {
		return nil
	}
	table := p.ModelRouting.Entries
	var ps []config.Problem
	seen := make(map[string]bool)
	for _, name := range slices.Sorted(maps.Keys(p.Engines)) {
		_, lineup := engine.Resolve(engine.Config{Catalog: p.Engines, Project: name}, engine.Request{})
		for _, craft := range config.CraftNames {
			model := lineup.Of(craft).Model
			if model == "" || seen[model] {
				continue
			}
			seen[model] = true
			if _, err := routing.Resolve(table, model); err == nil {
				continue
			}
			ps = append(ps, config.Problem{
				Path:    "engines." + name + ".crafts." + craft + ".model",
				Message: fmt.Sprintf("no routing entry matches %s: add one with `fugaro routing`", config.CodeSpan(model)),
			})
		}
	}
	return ps
}

// EngineProblems is what a publisher asks of the catalog it is about to write:
// the catalog's own rules (config.ValidateEngines), then the routing ones. The
// node's decode asks neither, and the local config asks the first of the file
// alone, so a tie or a chain that only the file and the node make together is
// seen nowhere else (D5170).
func (p *Policy) EngineProblems() []config.Problem {
	if p == nil {
		return nil
	}
	var pick config.LayerEngine
	if p.Engine != nil {
		pick = *p.Engine
	}
	return append(config.ValidateEngines(p.Engines, pick, "engines", "engine"), p.EngineRoutingProblems()...)
}
