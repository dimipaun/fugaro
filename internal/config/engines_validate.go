package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// EngineNameRE is the form of an engine's name: 1 to 32 characters of ASCII
// letters, digits and '-' (D4131). It is the key of defaults.engines, what
// `fugaro run --engine` takes and what a task carries (task.EngineNameRE,
// which is this rule), and it keeps a model ID — which carries '/' or '.' —
// out of a field that names a catalog entry.
var EngineNameRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)

// ValidateEngines reports every rule the engines catalog and the project's pick
// of one break, the shape ValidateModelGrades has: `at` is the catalog block's
// path ("defaults.engines" in the project layer, "engines" in the local
// config) and `pickAt` is the pick's ("defaults.engine", "engine"). Both are
// asked here because a pick that names no catalog engine is a rule about the
// catalog the pick is written against, and the two blocks are one statement of
// the project's engines.
//
// The rules (docs/engines/spec.md as amended by its reconciliation, D4131):
//
//   - an engine's name is EngineNameRE.
//   - a craft is one of config.CraftNames, and a craft outside the five is
//     refused at the key rather than quietly setting no slot.
//   - a craft names a model and never an access: the craft's access stays the
//     project's and the routing table serves the model with it (D4131).
//   - a craft's model is a model ID (ModelIDProblem), and a craft the engine
//     writes with no model at all is refused — leaving the craft out is how an
//     engine says it inherits it.
//   - extends names an engine of the catalog that extends none (D4120): a
//     chain is a catalog nobody can read a craft's model off.
//   - merge-judge, where the engine sets one, is the coder's model, because the
//     judge runs the coder's slot (config.CraftMergeJudge, D4131).
//   - default, every repos entry and every area's engine name a catalog engine.
//
// What is NOT here is whether a routing entry matches a model, or whether a
// model passes the launch checks: both are asked where the catalog is published
// or a run launched (T2, T4), where the routing is in hand.
func ValidateEngines(engines Engines, pick LayerEngine, at, pickAt string) []Problem {
	var ps []Problem
	for _, name := range sortedKeys(engines) {
		ps = append(ps, validateEngine(engines, name, at)...)
	}
	ps = append(ps, validateEnginePick(pick, engines, pickAt)...)
	return ps
}

// validateEngine reports the rules one engine's own block breaks. The catalog
// is handed whole because two of them — extends and the merge judge's model —
// read a second engine: the one extends names, and the coder a merge judge
// must equal once the engine's crafts and its parent's are folded together.
func validateEngine(engines Engines, name, at string) []Problem {
	e := engines[name]
	base := at + "." + showKey(name)
	var ps []Problem
	if !EngineNameRE.MatchString(name) {
		ps = append(ps, Problem{Path: base, Message: "an engine's name is 1 to 32 characters of A-Z, a-z, 0-9 and '-': rename it, and update the default, the repositories and the areas that name it"})
	}
	if e.Extends != "" {
		if msg := extendsProblem(engines, name, e.Extends); msg != "" {
			ps = append(ps, Problem{Path: base + ".extends", Message: msg})
		}
	}
	for _, craft := range sortedKeys(e.Crafts) {
		c := e.Crafts[craft]
		cat := base + ".crafts." + showKey(craft)
		if !slices.Contains(CraftNames, craft) {
			ps = append(ps, Problem{Path: cat, Message: fmt.Sprintf("not a craft: an engine sets a model for one of %s — rename it, or drop it", strings.Join(CraftNames, ", "))})
			continue
		}
		if c.Access != "" {
			ps = append(ps, Problem{Path: cat + ".access", Message: "an engine names a model, never an access: the craft's access stays the project's and the routing table serves the model with it — drop the key"})
		}
		if c.Model == "" {
			ps = append(ps, Problem{Path: cat + ".model", Message: "names no model: an engine sets the exact model ID each craft of it runs — name one, or drop the craft to inherit it"})
		} else if msg := ModelIDProblem(c.Model); msg != "" {
			ps = append(ps, Problem{Path: cat + ".model", Message: msg})
		}
	}
	if msg := mergeJudgeProblem(engines, name); msg != "" {
		ps = append(ps, Problem{Path: base + ".crafts." + CraftMergeJudge + ".model", Message: msg})
	}
	return ps
}

// extendsProblem is the rule an engine's extends is held to: the name is
// another engine of the catalog, and that engine extends none (D4120). An
// engine that extends itself is refused by the same rule — it is the shortest
// chain — with its own sentence, because "extends itself" is the mistake.
func extendsProblem(engines Engines, name, target string) string {
	if target == name {
		return "an engine cannot extend itself: name another engine, or drop the key"
	}
	parent, ok := engines[target]
	if !ok {
		if len(engines) == 0 {
			return "names no engine: the catalog defines none yet — define the engine it should extend, or drop the key"
		}
		return fmt.Sprintf("names no engine of the catalog: name one of %s, or drop the key", strings.Join(sortedKeys(engines), ", "))
	}
	if parent.Extends != "" {
		return fmt.Sprintf("extends %s, which itself extends %s: an engine may extend only one that extends none — flatten the chain", showKey(target), showKey(parent.Extends))
	}
	return ""
}

// mergeJudgeProblem is D4131's rule for the merge judge: it runs the coder's
// slot (config.CraftMergeJudge), so its model is the engine's coder model.
// Both are read with extends and craft inheritance applied, because the slot
// the judge runs is filled with the model the engine finally resolves to and
// not the one its own block spells.
func mergeJudgeProblem(engines Engines, name string) string {
	coder, judge := engineCoderAndJudge(engines, name)
	switch {
	case judge == coder:
		return ""
	case coder == "":
		return "the merge judge runs the coder's slot, and this engine's coder names no model: set the coder's model, or drop the key"
	default:
		return fmt.Sprintf("the merge judge runs the coder's slot, so it must be the coder's model %s: set it to that, or drop the key", coder)
	}
}

// engineCoderAndJudge is the engine's coder and merge-judge models with its
// parent's crafts folded under it and craft inheritance applied: the coder
// inherits from nobody, and the merge judge follows it (Crafts.Inherited walks
// the same craftParent chain the resolver does, so the two cannot drift).
func engineCoderAndJudge(engines Engines, name string) (coder, judge string) {
	e := engines[name]
	merged := map[string]Craft{}
	if parent, ok := engines[e.Extends]; ok {
		for k, v := range parent.Crafts {
			merged[k] = v
		}
	}
	for k, v := range e.Crafts {
		merged[k] = v
	}
	var crafts Crafts
	for craft, v := range merged {
		switch craft {
		case CraftCoder:
			crafts.Coder = v
		case CraftReview:
			crafts.Review = v
		case CraftSeniorReview:
			crafts.SeniorReview = v
		case CraftSecurityReview:
			crafts.SecurityReview = v
		case CraftMergeJudge:
			crafts.MergeJudge = v
		}
	}
	return crafts.Inherited(CraftCoder).Model, crafts.Inherited(CraftMergeJudge).Model
}

// validateEnginePick reports the rules the project's pick breaks: its default,
// every repositories entry and every area's engine name a catalog engine
// (D4131). An empty value is not a name and is not refused — the default's ""
// is what a project that names no engine writes, and an area or an entry left
// without one picks nothing.
func validateEnginePick(pick LayerEngine, engines Engines, at string) []Problem {
	var ps []Problem
	if pick.Default != "" {
		if msg := pickEngineProblem(pick.Default, engines); msg != "" {
			ps = append(ps, Problem{Path: at + ".default", Message: msg})
		}
	}
	for _, repo := range sortedKeys(pick.Repos) {
		if name := pick.Repos[repo]; name != "" {
			if msg := pickEngineProblem(name, engines); msg != "" {
				ps = append(ps, Problem{Path: at + ".repos." + showKey(repo), Message: msg})
			}
		}
	}
	for i, area := range pick.Areas {
		if area.Engine == "" {
			continue
		}
		if msg := pickEngineProblem(area.Engine, engines); msg != "" {
			ps = append(ps, Problem{Path: fmt.Sprintf("%s.areas[%d].engine", at, i), Message: msg})
		}
	}
	return ps
}

// pickEngineProblem is the one sentence a name written where an engine is
// PICKED is refused with: the catalog does not hold it. The name is not echoed
// — it is untrusted text and the path already says which key wrote it.
func pickEngineProblem(name string, engines Engines) string {
	if _, ok := engines[name]; ok {
		return ""
	}
	if len(engines) == 0 {
		return "names no engine: the catalog defines none yet — define the engine, or drop the key"
	}
	return fmt.Sprintf("names no engine of the catalog: name one of %s, or drop the key", strings.Join(sortedKeys(engines), ", "))
}
