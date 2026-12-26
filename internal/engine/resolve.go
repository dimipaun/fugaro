package engine

import (
	"github.com/bmatcuk/doublestar/v4"
	"github.com/dimipaun/fugaro/internal/config"
)

// Resolve returns the engine a run of req resolves to, in rigor's order
// (D4124), together with the lineup that engine stands for.
//
// The order, weakest first:
//
//	engine.default
//	an area of engine.areas in effect through its match alone
//	engine.repos[req.Repo]
//	an area whose members name req.Repo
//	the run's own request (req.Engine), carried or typed
//
// — and the narrowest rank of them that names an engine of the catalog wins.
// It is a precedence and not a strictest rule: an engine is one lineup and not
// a degree, so a rank replaces what the ones above it named in either
// direction. Within one rank the first area in file order wins (D4135) —
// engines have no strictest to fall back on — which is why ProjectAreas keeps
// its order and is never sorted.
//
// The project's areas are read at the two ranks D3294 gives them, exactly as
// rigor reads its own: a rule that names this repository in a member answers
// for a named part of it and ranks above the project's entry for the whole of
// it, while a rule in effect through its match alone answers for every
// repository of the project and keeps the rank below that entry. The rank
// follows the rule's own shape, so a rule carrying both a match and a member
// naming this repository is read at the member's rank.
//
// A Config with no catalog resolves to no engine, and so does a project whose
// every rank names nothing: a project with no engines runs exactly as it did
// before engines existed. An empty Resolved name is that answer.
//
// The lineup is the named engine's crafts with `extends` applied once — the
// child's models over the parent's, craft by craft — and craft inheritance
// filling the rest (config.Crafts.Inherited). A name the catalog does not hold
// yields the empty lineup: resolution never guesses, and refusing an unknown
// name is the caller's (D4130).
func Resolve(cfg Config, req Request) (Resolved, config.Crafts) {
	if len(cfg.Catalog) == 0 {
		return Resolved{}, config.Crafts{}
	}
	name, from, area := resolveName(cfg, req)
	if name == "" {
		return Resolved{}, config.Crafts{}
	}
	return Resolved{Name: name, From: from, Area: area}, Lineup(cfg.Catalog, name)
}

// resolveName is the order above, weakest rank first, each overwriting the last
// so the narrowest that names an engine of the catalog is what is left. A rank
// that names an engine the catalog lacks is read as one that names none, the
// way rigor ignores a level outside its vocabulary: the pick is validated
// where it is written (T1), so this is the fail-closed reading of a value that
// reached here anyway. The request is the one exception — its name is the
// caller's, so it is reported whether or not the catalog holds it, and the
// caller refuses an unknown one (D4130).
func resolveName(cfg Config, req Request) (string, Source, string) {
	name, from, area := "", Source(""), ""
	if n, ok := catalogName(cfg, cfg.Project); ok {
		name, from = n, FromProject
	}
	if n, a, ok := areaPick(cfg, cfg.ProjectAreas, req, false); ok {
		name, from, area = n, FromArea, a
	}
	if req.Repo != "" {
		if n, ok := catalogName(cfg, cfg.ProjectRepos[req.Repo]); ok {
			name, from, area = n, FromRepo, ""
		}
	}
	if n, a, ok := areaPick(cfg, cfg.ProjectAreas, req, true); ok {
		name, from, area = n, FromArea, a
	}
	if req.Engine != "" {
		name, from, area = req.Engine, FromRequest, ""
		if req.Carried {
			from = FromCarried
		}
	}
	return name, from, area
}

// catalogName reports whether name is an engine the catalog holds. An empty
// name, or one it does not hold, is no pick at all.
func catalogName(cfg Config, name string) (string, bool) {
	if name == "" {
		return "", false
	}
	if _, ok := cfg.Catalog[name]; !ok {
		return "", false
	}
	return name, true
}

// areaPick is the first rule of areas, in file order (D4135), that matches req
// and is of the asked rank — naming, for the member rank, and match-only
// otherwise — returning the engine it names and the rule's own name. A rule
// that matches but names no catalog engine is skipped rather than deciding, so
// the next matching rule of the same rank, or a lower rank, still answers.
func areaPick(cfg Config, areas []config.EngineArea, req Request, naming bool) (string, string, bool) {
	for _, a := range areas {
		if !areaMatches(a, req) || areaNamesRepo(a, req.Repo) != naming {
			continue
		}
		if n, ok := catalogName(cfg, a.Engine); ok {
			return n, a.Name, true
		}
	}
	return "", "", false
}

// areaMatches reports whether a rule is in effect for a run of req: its own
// match glob over the run's declared paths, or a member naming the run's
// repository whose paths the run touched (a member with no paths is the whole
// repository). One of the two is enough — a rule carrying both is a union, the
// shape rigor gives its own areas.
func areaMatches(a config.EngineArea, req Request) bool {
	if a.Match != "" && matchesAny(a.Match, req.Paths) {
		return true
	}
	return areaMatchesMember(a, req)
}

// areaMatchesMember is areaMatches' member half: a member naming the run's
// repository, whose paths the run touched or which names no paths at all.
func areaMatchesMember(a config.EngineArea, req Request) bool {
	if req.Repo == "" {
		return false
	}
	for _, m := range a.Members {
		if m.Repo != req.Repo {
			continue
		}
		if len(m.Paths) == 0 {
			return true
		}
		for _, p := range m.Paths {
			if matchesAny(p, req.Paths) {
				return true
			}
		}
	}
	return false
}

// areaNamesRepo reports whether a rule names repo in a member, whatever paths
// of it the member lists and whether they match: a property of the rule, and
// what D3294 ranks a project rule by. It is a second walk of Members rather
// than a value areaMatches returned, because the two answer different
// questions — whether the rule is in effect, and which rank it is read at.
func areaNamesRepo(a config.EngineArea, repo string) bool {
	if repo == "" {
		return false
	}
	for _, m := range a.Members {
		if m.Repo == repo {
			return true
		}
	}
	return false
}

// matchesAny reports whether pattern matches any of paths. With no paths it
// matches nothing (D4137): an engine is settled before the coder starts, so
// there is no diff to read the paths off, and a rule in effect through its
// match alone has nothing to be in effect for. A pattern the matcher cannot
// read cannot reach here — the config refuses it where it is written — so the
// error is dropped rather than reported.
func matchesAny(pattern string, paths []string) bool {
	if pattern == "" {
		return false
	}
	for _, p := range paths {
		if ok, err := doublestar.Match(pattern, p); err == nil && ok {
			return true
		}
	}
	return false
}

// Lineup is the named engine's crafts with `extends` applied once and craft
// inheritance filled in: the parent's crafts first, the child's over them craft
// by craft and field by field (so an effort-only craft keeps the parent's
// model, D4633; a model brings its list or clears the parent's, D5334), then
// config.Crafts.Inherited over the result so a craft neither set takes the
// craft it follows. A name the catalog does not hold yields the empty lineup;
// an `extends` naming no engine it holds is read as no parent, so the lineup is the child's own crafts — a shape validation refuses
// at publish (T1), and the fail-closed reading of a catalog that reached here
// anyway.
func Lineup(cat config.Engines, name string) config.Crafts {
	e, ok := cat[name]
	if !ok {
		return config.Crafts{}
	}
	merged := map[string]config.Craft{}
	if parent, ok := cat[e.Extends]; ok && e.Extends != "" {
		for craft, c := range parent.Crafts {
			merged[craft] = c
		}
	}
	for craft, c := range e.Crafts {
		m := merged[craft]
		if c.Model != "" {
			m.Model, m.Models = c.Model, c.Models
		}
		if c.Effort != "" {
			m.Effort = c.Effort
		}
		merged[craft] = m
	}
	var out config.Crafts
	for _, craft := range config.CraftNames {
		setCraft(&out, craft, config.Craft{Model: merged[craft].Model, Models: merged[craft].Models, Effort: merged[craft].Effort})
	}
	filled := out
	for _, craft := range config.CraftNames {
		in := out.Inherited(craft)
		setCraft(&filled, craft, config.Craft{Model: in.Model, Models: in.Models, Effort: in.Effort})
	}
	return filled
}

// setCraft sets one craft's model, list and effort in the lineup. A craft name
// outside the closed set is ignored: validation refuses such a key where the
// catalog is written, and a lineup has no field for it.
func setCraft(c *config.Crafts, craft string, v config.Craft) {
	switch craft {
	case config.CraftCoder:
		c.Coder = v
	case config.CraftReview:
		c.Review = v
	case config.CraftSeniorReview:
		c.SeniorReview = v
	case config.CraftSecurityReview:
		c.SecurityReview = v
	case config.CraftMergeJudge:
		c.MergeJudge = v
	case config.CraftTestSelector:
		c.TestSelector = v
	}
}
