package config

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/rigor"
)

// The engines catalog (docs/engines/spec.md as amended by its reconciliation,
// D4120): a named block of crafts each set to an exact model ID, defined once
// in the project's local config, and the project's own pick of the name a run of one of
// its repositories starts from.
//
// Engines live in the local config and nowhere else (D4122, D5090): a repository's
// file names no engine, because a model choice written in a repository's own
// file is one the repository's branch can change — the reason the five crafts'
// models are lifted to the project (D3237, config.LiftedKeys). A run names a
// name too (`fugaro run --engine`, task.Spec.Engine) and never a model: the
// models come from the published policy node the runner reads, so an edited
// file cannot put a model into a run (D4130).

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
	// Strength orders the catalog for the escalation ladder's rung 2, which
	// picks the next strength up (D4571). Unique across the catalog and not
	// passed down by extends: an engine with none is never escalated to.
	Strength *int `yaml:"strength,omitempty" json:"strength,omitempty"`
}

// Engines is the catalog: every engine of the project, by name.
type Engines map[string]Engine

// LayerEngine is the project's own choice of engine for its repositories
// (the local config's engine): what a run of every repository of the project starts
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
	Repos EngineRepos `yaml:"repos,omitempty" json:"repos,omitempty"`
	// Areas are the project's own path rules, in the shape defaults.rigor.areas
	// has (LD4): one engine for a named part of the project, matched by
	// repository-relative paths.
	Areas []EngineArea `yaml:"areas,omitempty" json:"areas,omitempty"`
}

// IsZero keeps a pick whose only statement is an empty areas list in a saved
// file: omitempty alone would drop the block, and the cleared list with it.
func (e LayerEngine) IsZero() bool {
	return e.Default == "" && len(e.Repos) == 0 && e.Areas == nil
}

// MarshalYAML writes `areas: []` for a list stated empty: it is what removing
// the last rule leaves, and a publish reads it as "no areas" where it reads a
// file with no list as "the node's" (D5179).
func (e LayerEngine) MarshalYAML() (any, error) {
	type plain LayerEngine
	if e.Areas == nil || len(e.Areas) > 0 {
		return plain(e), nil
	}
	return struct {
		Default string       `yaml:"default,omitempty"`
		Repos   EngineRepos  `yaml:"repos,omitempty"`
		Areas   []EngineArea `yaml:"areas"`
	}{e.Default, e.Repos, e.Areas}, nil
}

// EngineRepos is engine.repos: the engine one repository of the
// project runs, by the "owner/name" a run's own Repo carries.
//
// A map type of its own rather than map[string]string for the published node's
// sake. A repository name carries a "/", which RTDB refuses in a key: the write
// of the whole node is rejected with a 400 and nothing is stored, so an engine
// whose project picks one for a repository could not be published at all. The
// node therefore holds the map under escRepoKey(name), as it holds a model ID
// under model_prices and a repository under image_map.
//
// The escape lives in the two JSON methods rather than in a step a writer has
// to remember: every JSON form of a LayerEngine is then a document RTDB
// accepts, and the two directions cannot drift apart. The local config is YAML,
// which these methods do not touch — a person writes and reads
// `repos: {acme/app: large}` there as the doc shows.
type EngineRepos map[string]string

// MarshalJSON writes the map with every repository name escaped for an RTDB key.
func (r EngineRepos) MarshalJSON() ([]byte, error) {
	out := make(map[string]string, len(r))
	for repo, name := range r {
		out[escRepoKey(repo)] = name
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads it back: a key this package wrote is unescaped to the
// repository name, and one carrying no escape is taken as it stands, so a node
// written by hand with a real repository name in it is read as that.
func (r *EngineRepos) UnmarshalJSON(data []byte) error {
	var raw map[string]string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		*r = nil
		return nil
	}
	out := make(EngineRepos, len(raw))
	for key, name := range raw {
		repo, err := unescRepoKey(key)
		if err != nil {
			return err
		}
		out[repo] = name
	}
	*r = out
	return nil
}

// escRepoKey escapes one key for RTDB: RTDB forbids . $ # [ ] / and ASCII
// control characters in a key, each becomes %XX (uppercase hex), and % itself
// is escaped so that no two inputs collide and unescRepoKey inverts escRepoKey.
// It is byte-for-byte budget.Key (internal/budget/model.go) and
// projectpolicy's escKey, neither of which can be imported here: budget imports
// this package.
func escRepoKey(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' || c == '.' || c == '$' || c == '#' || c == '[' || c == ']' || c == '/' || c < 0x20 || c == 0x7f {
			fmt.Fprintf(&b, "%%%02X", c)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// unescRepoKey inverts escRepoKey, reporting a key that ends in a truncated or
// malformed escape rather than reading it as the bytes it holds.
func unescRepoKey(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+3 > len(s) {
			return "", fmt.Errorf("engine.repos: key %q ends in a truncated escape", s)
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", fmt.Errorf("engine.repos: key %q has a bad escape %q", s, s[i:i+3])
		}
		b.WriteByte(byte(v))
		i += 2
	}
	return b.String(), nil
}

// EngineArea is one area rule of engine: a name, what the rule is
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
