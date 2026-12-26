package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// EngineNameRE is the form of an engine's name: 1 to 32 characters of ASCII
// letters, digits and '-' (D4131). It is the key of the catalog, what
// `fugaro run --engine` takes and what a task carries (task.EngineNameRE,
// which is this rule), and it keeps a model ID — which carries '/' or '.' —
// out of a field that names a catalog entry.
var EngineNameRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)

// EngineNone is the word that clears a pick: written as engine.default or as
// an engine.repos value it states "no engine here", which silence cannot say
// to a publish that only overrides what the file states (D5177). It is never
// an area's engine: an area is cleared by removing its rule. A catalog an
// earlier release wrote may hold an engine of this name and still loads; the
// commands refuse to write a second meaning beside it (D5179).
const EngineNone = "none"

// ValidateEngines reports every rule the engines catalog and the project's pick
// of one break, the shape ValidateModelGrades has: `at` is the catalog block's
// path ("engines" in the local config) and `pickAt` is the pick's ("engine"). Both are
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
//   - a craft's model is a model ID (ModelIDProblem), its effort one of
//     Efforts, and a craft with neither is refused — leaving the craft out is
//     how an engine says it inherits it (D4633: an effort alone is a craft).
//   - extends names an engine of the catalog that extends none (D4120): a
//     chain is a catalog nobody can read a craft's model off.
//   - default, every repos entry and every area's engine name a catalog engine;
//     the default and a repos entry may instead be EngineNone.
//
// What is NOT here is whether a routing entry matches a model, or whether a
// model passes the launch checks: both are asked where the catalog is published
// or a run launched (T2, T4), where the routing is in hand.
func ValidateEngines(engines Engines, pick LayerEngine, at, pickAt string) []Problem {
	var ps []Problem
	for _, name := range sortedKeys(engines) {
		ps = append(ps, validateEngine(engines, name, at)...)
	}
	ps = append(ps, validateEngineStrengths(engines, at)...)
	ps = append(ps, validateEnginePick(pick, engines, pickAt)...)
	return ps
}

// validateEngineStrengths reports a strength below 1 and two engines sharing
// one (D4571): the ladder's pick needs a strict order, so a tie names both.
func validateEngineStrengths(engines Engines, at string) []Problem {
	var ps []Problem
	holder := map[int]string{}
	for _, name := range sortedKeys(engines) {
		s := engines[name].Strength
		if s == nil {
			continue
		}
		path := at + "." + showKey(name) + ".strength"
		if *s < 1 {
			ps = append(ps, Problem{Path: path, Message: "a strength is a whole number from 1 up: raise it, or drop the key"})
			continue
		}
		if other, ok := holder[*s]; ok {
			ps = append(ps, Problem{Path: path, Message: fmt.Sprintf("engines %s and %s share strength %d: give one another strength", showKey(other), showKey(name), *s)})
			continue
		}
		holder[*s] = name
	}
	return ps
}

// validateEngine reports the rules one engine's own block breaks. The catalog
// is handed whole because extends reads a second engine: the one it names.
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
		ps = append(ps, effortValueProblem(cat+".effort", c.Effort)...)
		// A list is ValidateCraftModels's to judge, its first model included.
		if c.Models != "" {
			continue
		}
		if c.Model == "" {
			if c.Effort == "" {
				ps = append(ps, Problem{Path: cat + ".model", Message: "names neither a model nor an effort: set one, or drop the craft to inherit it"})
			}
		} else if msg := ModelIDProblem(c.Model); msg != "" {
			ps = append(ps, Problem{Path: cat + ".model", Message: msg})
		}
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

// validateEnginePick reports the rules the project's pick breaks: its default,
// every repositories entry and every area's engine name a catalog engine
// (D4131). An empty value is not a name and is not refused — the default's ""
// is what a project that names no engine writes, and an area or an entry left
// without one picks nothing. EngineNone is a statement, not a name, where a
// pick can be cleared by a word: the default and a repositories entry.
func validateEnginePick(pick LayerEngine, engines Engines, at string) []Problem {
	var ps []Problem
	if pick.Default != "" && pick.Default != EngineNone {
		if msg := pickEngineProblem(pick.Default, engines); msg != "" {
			ps = append(ps, Problem{Path: at + ".default", Message: msg})
		}
	}
	for _, repo := range sortedKeys(pick.Repos) {
		if name := pick.Repos[repo]; name != "" && name != EngineNone {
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
