package engine

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// The resolver (docs/engines/implementation-plan.md T3, D4124): which engine a
// run of a repository and its declared paths starts from, in rigor's order —
// the project's default, an area in effect through its match alone, the
// project's entry for the repository, an area whose members name it, and the
// run's own request — and the lineup that name stands for, with `extends` and
// craft inheritance applied. Nothing here judges a model: the names are the
// ranks' answers, and the crafts are the lineup's.

// catalog builds a catalog of the given names, each with one coder model, so a
// resolution's Name is what a rank picked and not what a lineup holds.
func catalog(names ...string) config.Engines {
	out := config.Engines{}
	for _, n := range names {
		out[n] = config.Engine{Crafts: map[string]config.Craft{
			config.CraftCoder: {Model: "vendor/model-a"},
		}}
	}
	return out
}

// TestResolveNoCatalogIsNoEngine pins the first clause of D4124: a project that
// defines no engine resolves to none, whatever its ranks name, and no lineup
// comes with it — the whole of "a project with no engines runs as it did
// before engines existed".
func TestResolveNoCatalogIsNoEngine(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
		req  Request
	}{
		{"nothing at all", Config{}, Request{}},
		{
			"a project that picks from a catalog it does not have",
			Config{Project: "small", ProjectRepos: map[string]string{"acme/web": "large"}},
			Request{Repo: "acme/web"},
		},
		{"a run that asks for one", Config{}, Request{Engine: "small"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, crafts := Resolve(tc.cfg, tc.req)
			if got.Name != "" {
				t.Errorf("Resolve(...).Name = %q, want none: a project with no catalog has no engine", got.Name)
			}
			if crafts != (config.Crafts{}) {
				t.Errorf("Resolve(...) lineup = %+v, want none", crafts)
			}
		})
	}
}

// TestResolveMemberAreaBeatsRepoEntry pins D4124's D3294 amendment: an area
// whose members name the repository answers for a named part of it, so it ranks
// above the project's entry for the whole of it. It is the red step — the
// repository entry winning is the failure this test catches.
func TestResolveMemberAreaBeatsRepoEntry(t *testing.T) {
	cfg := Config{
		Catalog:      catalog("small", "large"),
		Project:      "small",
		ProjectRepos: map[string]string{"acme/web": "large"},
		ProjectAreas: []config.EngineArea{
			{Name: "api", Members: []rigor.Member{{Repo: "acme/web"}}, Engine: "small"},
		},
	}
	got, _ := Resolve(cfg, Request{Repo: "acme/web"})
	if got.Name != "small" {
		t.Errorf("Name = %q, want small: an area naming the repository beats its repo entry", got.Name)
	}
	if got.From != FromArea {
		t.Errorf("From = %q, want %q", got.From, FromArea)
	}
	if got.Area != "api" {
		t.Errorf("Area = %q, want api: the area that decided is named", got.Area)
	}
}

// TestResolveRepoEntryBeatsMatchArea pins the other half of D4124's order: an
// area in effect through its match alone answers for every repository of the
// project, so the project's own entry for this repository outranks it.
func TestResolveRepoEntryBeatsMatchArea(t *testing.T) {
	cfg := Config{
		Catalog: catalog("small", "large"),
		Project: "small",
		ProjectAreas: []config.EngineArea{
			{Name: "ui", Match: "web/**", Engine: "small"},
		},
		ProjectRepos: map[string]string{"acme/web": "large"},
	}
	got, _ := Resolve(cfg, Request{Repo: "acme/web", Paths: []string{"web/x.go"}})
	if got.Name != "large" {
		t.Errorf("Name = %q, want large: the repo entry beats a match-only area", got.Name)
	}
	if got.From != FromRepo {
		t.Errorf("From = %q, want %q", got.From, FromRepo)
	}
	if got.Area != "" {
		t.Errorf("Area = %q, want none: the repo entry is not an area", got.Area)
	}
}

// TestResolveRequestBeatsAll pins D4124's narrowest rank and D4129: the run's
// own request beats every layer, and a name a `--pr` follow-up carried ranks as
// a request with its own word for the record.
func TestResolveRequestBeatsAll(t *testing.T) {
	cfg := Config{
		Catalog:      catalog("small", "large", "huge"),
		Project:      "small",
		ProjectRepos: map[string]string{"acme/web": "large"},
		ProjectAreas: []config.EngineArea{
			{Name: "api", Members: []rigor.Member{{Repo: "acme/web"}}, Engine: "small"},
		},
	}
	got, _ := Resolve(cfg, Request{Repo: "acme/web", Engine: "huge"})
	if got.Name != "huge" || got.From != FromRequest || got.Area != "" {
		t.Errorf("Resolve(...) = %+v, want huge from %q", got, FromRequest)
	}

	carried, _ := Resolve(cfg, Request{Repo: "acme/web", Engine: "huge", Carried: true})
	if carried.Name != "huge" || carried.From != FromCarried {
		t.Errorf("Resolve(...) = %+v, want huge from %q", carried, FromCarried)
	}
}

// TestResolveFirstAreaInFileOrderWins pins D4135: two areas of one rank naming
// different engines have no strictest to fall back on, so the first in file
// order decides — at the member rank and at the match rank alike.
func TestResolveFirstAreaInFileOrderWins(t *testing.T) {
	member := Config{
		Catalog: catalog("small", "large"),
		ProjectAreas: []config.EngineArea{
			{Name: "first", Members: []rigor.Member{{Repo: "acme/web"}}, Engine: "large"},
			{Name: "second", Members: []rigor.Member{{Repo: "acme/web"}}, Engine: "small"},
		},
	}
	if got, _ := Resolve(member, Request{Repo: "acme/web"}); got.Name != "large" || got.Area != "first" {
		t.Errorf("member rank = %+v, want large from first", got)
	}

	match := Config{
		Catalog: catalog("small", "large"),
		ProjectAreas: []config.EngineArea{
			{Name: "a", Match: "web/**", Engine: "small"},
			{Name: "b", Match: "web/**", Engine: "large"},
		},
	}
	if got, _ := Resolve(match, Request{Repo: "acme/web", Paths: []string{"web/x.go"}}); got.Name != "small" || got.Area != "a" {
		t.Errorf("match rank = %+v, want small from a", got)
	}
}

// TestResolveMatchAreaNeedsPaths pins D4137: an engine is settled before the
// coder starts, so there is no diff to read paths off, and with none declared a
// rule in effect through its match alone matches nothing — the layer below it
// decides. A member naming the repository still matches, since a whole-repo
// member is the repository itself.
func TestResolveMatchAreaNeedsPaths(t *testing.T) {
	cfg := Config{
		Catalog: catalog("small", "large"),
		Project: "small",
		ProjectAreas: []config.EngineArea{
			{Name: "ui", Match: "web/**", Engine: "large"},
		},
	}
	if got, _ := Resolve(cfg, Request{Repo: "acme/web"}); got.Name != "small" || got.From != FromProject {
		t.Errorf("no paths = %+v, want small from the project: a match area needs a path", got)
	}
	if got, _ := Resolve(cfg, Request{Repo: "acme/web", Paths: []string{"web/x.go"}}); got.Name != "large" || got.From != FromArea {
		t.Errorf("with a path = %+v, want large from the area", got)
	}
}

// TestResolveExtendsOneLevel pins D4120's `extends` and config.Crafts.Inherited:
// the child's crafts sit over the parent's, craft by craft, and a craft neither
// sets takes the craft it follows — review and the merge judge from the coder,
// the security review from the senior review. It reads the resolver's own
// output (Crafts.Of) and not Crafts.Inherited, which would re-apply the
// inheritance and so stay green even if Lineup stopped filling it.
func TestResolveExtendsOneLevel(t *testing.T) {
	cfg := Config{Catalog: config.Engines{
		"base": {Crafts: map[string]config.Craft{
			config.CraftCoder:  {Model: "vendor/model-a"},
			config.CraftReview: {Model: "vendor/model-b"},
		}},
		"big": {
			Extends: "base",
			Crafts: map[string]config.Craft{
				config.CraftCoder:        {Model: "vendor/model-c"},
				config.CraftSeniorReview: {Model: "vendor/model-d"},
			},
		},
	}}
	_, crafts := Resolve(cfg, Request{Engine: "big"})
	want := map[string]string{
		config.CraftCoder:          "vendor/model-c", // the child's own
		config.CraftReview:         "vendor/model-b", // the parent's
		config.CraftSeniorReview:   "vendor/model-d", // the child's own
		config.CraftSecurityReview: "vendor/model-d", // follows the senior review
		config.CraftMergeJudge:     "vendor/model-c", // follows the coder
	}
	for craft, model := range want {
		if got := crafts.Of(craft).Model; got != model {
			t.Errorf("%s = %q, want %q", craft, got, model)
		}
	}
}

// TestResolveFromNamesTheRank pins Resolved.From and Resolved.Area: each rank
// of D4124's order names itself, and the two area ranks — which share one
// Source value — are told apart by the rule that decided.
func TestResolveFromNamesTheRank(t *testing.T) {
	cases := []struct {
		name     string
		cfg      Config
		req      Request
		wantName string
		wantFrom Source
		wantArea string
	}{
		{
			"the project's default",
			Config{Catalog: catalog("small"), Project: "small"},
			Request{},
			"small", FromProject, "",
		},
		{
			"a match-only area",
			Config{
				Catalog:      catalog("small", "large"),
				Project:      "small",
				ProjectAreas: []config.EngineArea{{Name: "ui", Match: "web/**", Engine: "large"}},
			},
			Request{Paths: []string{"web/x.go"}},
			"large", FromArea, "ui",
		},
		{
			"the repo entry",
			Config{
				Catalog:      catalog("small", "large"),
				Project:      "small",
				ProjectRepos: map[string]string{"acme/web": "large"},
				ProjectAreas: []config.EngineArea{{Name: "ui", Match: "web/**", Engine: "small"}},
			},
			Request{Repo: "acme/web", Paths: []string{"web/x.go"}},
			"large", FromRepo, "",
		},
		{
			"a member area",
			Config{
				Catalog:      catalog("small", "large"),
				Project:      "small",
				ProjectRepos: map[string]string{"acme/web": "small"},
				ProjectAreas: []config.EngineArea{{Name: "api", Members: []rigor.Member{{Repo: "acme/web"}}, Engine: "large"}},
			},
			Request{Repo: "acme/web"},
			"large", FromArea, "api",
		},
		{
			"the request",
			Config{Catalog: catalog("small", "huge"), Project: "small"},
			Request{Engine: "huge"},
			"huge", FromRequest, "",
		},
		{
			"a carried name",
			Config{Catalog: catalog("small", "huge"), Project: "small"},
			Request{Engine: "huge", Carried: true},
			"huge", FromCarried, "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := Resolve(tc.cfg, tc.req)
			if got.Name != tc.wantName || got.From != tc.wantFrom || got.Area != tc.wantArea {
				t.Errorf("Resolve(...) = %+v, want {%q %q %q}", got, tc.wantName, tc.wantFrom, tc.wantArea)
			}
		})
	}
}

func TestLineupEffortOnlyCraftKeepsParentModel(t *testing.T) {
	cat := config.Engines{
		"base": {Crafts: map[string]config.Craft{
			config.CraftCoder:  {Model: "vendor/model-a", Effort: "low"},
			config.CraftReview: {Model: "vendor/model-r"},
		}},
		"kid": {Extends: "base", Crafts: map[string]config.Craft{
			config.CraftCoder: {Effort: "high"},
		}},
	}
	_, l := Resolve(Config{Catalog: cat}, Request{Engine: "kid"})
	if l.Coder.Model != "vendor/model-a" || l.Coder.Effort != "high" {
		t.Errorf("coder = %+v", l.Coder)
	}
	if l.Review.Model != "vendor/model-r" || l.Review.Effort != "high" {
		t.Errorf("review = %+v, want its own model and the coder's effort", l.Review)
	}
	if l.MergeJudge.Effort != "high" {
		t.Errorf("merge-judge effort = %q", l.MergeJudge.Effort)
	}
}

// A child's model replaces the parent's list under extends, a child's list the
// parent's model, and an effort alone leaves both.
func TestLineupChildModelReplacesTheParentsList(t *testing.T) {
	ab, cd := config.NewModelList("vendor/a", "vendor/b"), config.NewModelList("vendor/c", "vendor/d")
	listed := config.Craft{Model: "vendor/a", Models: ab}
	for _, tc := range []struct {
		name          string
		parent, child config.Craft
		want          config.Craft
	}{
		{"a single model", listed, config.Craft{Model: "vendor/c"}, config.Craft{Model: "vendor/c"}},
		{"the list's own first", listed, config.Craft{Model: "vendor/a"}, config.Craft{Model: "vendor/a"}},
		{"another list", listed, config.Craft{Model: "vendor/c", Models: cd}, config.Craft{Model: "vendor/c", Models: cd}},
		{"a list over a model", config.Craft{Model: "vendor/c"}, listed, listed},
		{"an effort alone", listed, config.Craft{Effort: "high"}, config.Craft{Model: "vendor/a", Models: ab, Effort: "high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := Lineup(config.Engines{
				"base": {Crafts: map[string]config.Craft{config.CraftCoder: tc.parent}},
				"kid":  {Extends: "base", Crafts: map[string]config.Craft{config.CraftCoder: tc.child}},
			}, "kid")
			if l.Coder != tc.want {
				t.Errorf("coder = %+v, want %+v", l.Coder, tc.want)
			}
			if l.Review != tc.want {
				t.Errorf("review = %+v, want the coder's %+v", l.Review, tc.want)
			}
		})
	}
}
