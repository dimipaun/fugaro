// Package engine resolves which engine a run's repository starts from.
//
// An engine is a named block of craft models defined once in the project layer
// (docs/engines/spec.md, D4120). A run reaches one by name — the project's own
// choice in defaults.engine, or `fugaro run --engine` — and never by naming a
// model: the models come from the published policy node (D4130), so the layer
// the task carries cannot put a model into a run.
//
// This file is the vocabulary alone: the types every catalog and run task
// codes against, and the closed set of ranks a resolution may name.
package engine

import (
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
)

// Source is the rank an engine came from (D4124). It mirrors rigor.Layer — the
// same six values for the same six ranks — so a run record, the PR body and a
// status line spell a rank the way rigor's is spelled, and `reached` becomes
// `carried`.
type Source string

const (
	// FromDefault is Fugaro's own answer, which for engines is no engine at
	// all: a project that defines no engine resolves to none, so a resolution
	// never names it and a run shows no engine line (T8). rigor's FromDefault
	// carries the built-in mode where this one has nothing to name, and the
	// value stays in the vocabulary because a record's own `from` is bounded
	// by Sources.
	FromDefault Source = "default"
	// FromProject is defaults.engine.default: the engine every repository of
	// the project starts from unless something narrower says otherwise.
	FromProject Source = "project"
	// FromArea is an area rule of defaults.engine that decided it, whether by
	// its Match glob or by a member naming the run's repository (D4124). The
	// two ranks are one value: Resolved.Area says which rule it was, and a
	// reader that needs the rank reads the rule.
	FromArea Source = "area"
	// FromRepo is defaults.engine.repos: the engine the project names for one
	// repository of it.
	FromRepo Source = "repo"
	// FromRequest is the engine this run asked for (`fugaro run --engine`).
	FromRequest Source = "request"
	// FromCarried is an engine the launch took from a record rather than one
	// its caller typed on this run: what a `--pr` follow-up keeps from the
	// pull request's latest run (D4129). It ranks as a request.
	FromCarried Source = "carried"
)

// Sources is every value a resolution's From may take. It is the closed set one
// place names, so that a reader of a resolution checks against it rather than
// against a list of its own that would drift from it the day a rank is added: a
// run record is an object the job can write, and B3's internal/runstore bounds
// the `from` it reads back by this list. The values are in no rank order: each
// Source constant says the rank it names.
var Sources = []Source{FromDefault, FromProject, FromArea, FromRepo, FromRequest, FromCarried}

// Known reports whether s is a rank a resolution may name.
func Known(s Source) bool { return slices.Contains(Sources, s) }

// Config is the engine configuration of one run (D4130): the catalog, and the
// project's own picks from it.
//
// It is built from the published policy node and never from the layer a task
// carries, so an edited layer file cannot put a model into a run. The catalog
// is one map rather than the layer's separate blocks because resolution reads
// it whole: a name a rank picks is looked up in it, and an engine that extends
// another is read from it too.
type Config struct {
	// Catalog is the project's engines, by name; nil means the project
	// defines none, and resolution then answers no engine at all.
	Catalog config.Engines
	// Project is defaults.engine.default: the engine every repository of the
	// project starts from; "" sets none.
	Project string
	// ProjectRepos is defaults.engine.repos: the engine the project names for
	// one repository of it, by the "owner/name" a run's own Repo carries; nil
	// sets none.
	ProjectRepos map[string]string
	// ProjectAreas is defaults.engine.areas: the project's own path rules, in
	// file order — the order D4135 resolves two areas of one rank by, so the
	// list's order is part of the answer and a reader may not sort it.
	ProjectAreas []config.EngineArea
}

// Request is what the run itself asks for.
type Request struct {
	// Engine is the engine the run's task names (`fugaro run --engine`); ""
	// asks for none. It is the narrowest rank of all.
	Engine string
	// Carried marks an Engine the launch took from a record rather than one
	// its caller typed on this run (D4129): the engine a `--pr` follow-up
	// keeps from the pull request's latest run. It ranks as a request.
	Carried bool
	// Repo is the repository the run works on, as "owner/name", the spelling
	// the project layer's repos map and an area's members carry.
	Repo string
	// Paths are the repository-relative paths the run declared, which are what
	// an area's Match is matched against. With none, a rule that matches only
	// by Match matches nothing (D4137): an engine has to be settled before the
	// coder starts, so there is no diff to read the paths off.
	Paths []string
}

// Resolved is one resolution: the engine's name, the rank that decided it, and
// the area rule that picked it (D4124).
type Resolved struct {
	// Name is the resolved engine's name; it is never empty.
	Name string
	// From is the rank that set Name.
	From Source
	// Area is the name of the area rule that decided it, and "" for the ranks
	// that are not an area. It is what lets a run record and a status line say
	// which rule governed the run rather than only which engine it ran.
	Area string
}
