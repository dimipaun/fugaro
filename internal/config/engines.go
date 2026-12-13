package config

import "github.com/dimipaun/fugaro/internal/rigor"

// The engines catalog (docs/engines/spec.md as amended by its reconciliation,
// D4120): a named block of crafts each set to an exact model ID, defined once
// in the project layer, and the project's own pick of the name a run of one of
// its repositories starts from.
//
// Engines live in the project layer and nowhere else (D4122): a repository's
// file names no engine, because a model choice written in a repository's own
// file is one the repository's branch can change — the reason the five crafts'
// models are lifted to the project (D3237, config.LiftedKeys). A run names a
// name too (`fugaro run --engine`, task.Spec.Engine) and never a model: the
// models come from the published policy node the runner reads, so an edited
// layer file cannot put a model into a run (D4130).

// Engine is one named block of craft models. Its name is the map key of
// Engines, not a field of its own, because the name is what a person types at
// `fugaro run --engine` and what the catalog is keyed by.
type Engine struct {
	// Description is what a person reads in `fugaro engines list`, so two
	// engines of a project can be told apart without reading their models.
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Extends names the engine every craft this one leaves out inherits from,
	// one level only (D4120): an engine that extends an engine that extends one
	// is refused (T1's ValidateEngines), because a chain is a catalog nobody
	// can read a craft's model off.
	Extends string `yaml:"extends,omitempty" json:"extends,omitempty"`
	// Crafts are the models this engine runs, by craft name. The set is closed
	// (config.CraftNames) and a craft holds a model only: an `access` is
	// refused (D4131), because a credential in an engine would be a model
	// choice carrying a grant, and the routing table is what serves the model
	// with the project's own access.
	//
	// A map rather than a struct of the five crafts, so that the two refusals
	// above name the key a person wrote: a struct would take a sixth craft as a
	// field the decoder does not know and report the line rather than the
	// craft.
	Crafts map[string]Craft `yaml:"crafts,omitempty" json:"crafts,omitempty"`
}

// Engines is the catalog: every engine of the project, by name.
type Engines map[string]Engine

// LayerEngine is the project's own choice of engine for its repositories
// (defaults.engine): what a run of every repository of the project starts
// from, unless something narrower says otherwise.
//
// The three members are the ranks rigor already has (D4124), resolved once at
// the runner's bootstrap and never from the run's diff: an engine has to be
// settled before the coder starts, unlike a rigor level, which the diff
// re-resolves. Their order, narrowest last, is Default, an area that matches
// only by Match, Repos, an area whose Members name the repository, and the
// request.
type LayerEngine struct {
	// Default is the engine every repository of the project runs, and "" runs
	// none: a project that names no engine behaves exactly as it did before
	// engines existed.
	Default string `yaml:"default,omitempty" json:"default,omitempty"`
	// Repos is the engine one repository of the project runs, by the
	// "owner/name" a run's own Repo carries — the spelling rigor.repos and a
	// rigor area's members use, so the resolver's answer needs no translation.
	Repos map[string]string `yaml:"repos,omitempty" json:"repos,omitempty"`
	// Areas are the project's own path rules, in the shape defaults.rigor.areas
	// has (LD4): one engine for a named part of the project, matched by
	// repository-relative paths.
	Areas []EngineArea `yaml:"areas,omitempty" json:"areas,omitempty"`
}

// EngineArea is one area rule of defaults.engine: a name, what the rule is
// made of, and the engine it picks.
//
// The members are rigor.Member, the project layer's own spelling of a part of
// the project — a repository, or a repository with the paths of it that are in
// the area — because the two blocks answer the same question about the same
// tree and a second member type would be a second parser for it. A rule may
// also carry Match, the glob shape a rigor area has, which is in effect for
// every repository of the project; the two are a union, and a rule that matches
// by either decides (D4124).
//
// Two areas of one rank naming different engines is not an error and has no
// strictest rule to fall back on: the first in file order wins (D4135), which
// is what `fugaro engines list` prints.
type EngineArea struct {
	Name    string         `yaml:"name,omitempty" json:"name,omitempty"`
	Match   string         `yaml:"match,omitempty" json:"match,omitempty"`
	Members []rigor.Member `yaml:"members,omitempty" json:"members,omitempty"`
	Engine  string         `yaml:"engine,omitempty" json:"engine,omitempty"`
}
