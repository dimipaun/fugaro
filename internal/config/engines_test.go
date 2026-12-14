package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/rigor"
)

// The engines catalog (docs/engines/spec.md, D4120) and the project's pick of
// one (D4124): defaults.engines and defaults.engine of the project layer, and
// the same two keys of the local config (internal/localcfg's own test). What
// these two pin is that both keys decode to the types every catalog and run
// task codes against, and that a layer which writes neither reads exactly as it
// did before they existed — the whole of B1, which is why the models in them
// are never judged here: validating a catalog is T1's (config.ValidateEngines).

const enginesHead = "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"

// TestEnginesDecodeFromTheLayer: the catalog is read whole — a description, an
// extends, and the crafts a map keyed by craft name — and so is the pick: the
// default, the per-repository entries and the area rules, whose members are
// rigor's own Member so that the two blocks of the project layer which talk
// about parts of it parse the same way.
func TestEnginesDecodeFromTheLayer(t *testing.T) {
	l := mustLayer(t, enginesHead+
		"defaults:\n"+
		"  engines:\n"+
		"    fast:\n"+
		"      description: the cheap pair\n"+
		"      crafts:\n"+
		"        coder: {model: vendor/model-a}\n"+
		"        review: {model: vendor/model-b}\n"+
		"    careful:\n"+
		"      extends: fast\n"+
		"      crafts:\n"+
		"        review: {model: vendor/model-c}\n"+
		"        merge-judge: {model: vendor/model-a}\n"+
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
		"          - {repo: acme/web, paths: ['pkg/api/**']}\n"+
		"        engine: fast\n")

	wantEngines := Engines{
		"fast": Engine{
			Description: "the cheap pair",
			Crafts: map[string]Craft{
				CraftCoder:  {Model: "vendor/model-a"},
				CraftReview: {Model: "vendor/model-b"},
			},
		},
		"careful": Engine{
			Extends: "fast",
			Crafts: map[string]Craft{
				CraftReview:     {Model: "vendor/model-c"},
				CraftMergeJudge: {Model: "vendor/model-a"},
			},
		},
	}
	if got := l.Defaults.Engines; !reflect.DeepEqual(got, wantEngines) {
		t.Errorf("defaults.engines = %+v, want %+v", got, wantEngines)
	}

	wantEngine := LayerEngine{
		Default: "fast",
		Repos:   map[string]string{"acme/web": "careful"},
		Areas: []EngineArea{
			{Name: "ui", Match: "web/**", Engine: "careful"},
			{Name: "api", Members: []rigor.Member{
				{Repo: "acme/api"},
				{Repo: "acme/web", Paths: []string{"pkg/api/**"}},
			}, Engine: "fast"},
		},
	}
	if got := l.Defaults.Engine; !reflect.DeepEqual(got, wantEngine) {
		t.Errorf("defaults.engine = %+v, want %+v", got, wantEngine)
	}
}

// TestEnginesAbsentDecodesAsBefore: a layer that writes neither key reads as one
// that always did — no catalog, no pick, and no problem — because a project
// with no engines runs and displays exactly as it did before them.
func TestEnginesAbsentDecodesAsBefore(t *testing.T) {
	l := mustLayer(t, enginesHead+"defaults:\n  rigor:\n    default: pro\n")
	if l.Defaults.Engines != nil {
		t.Errorf("defaults.engines = %+v, want nil: the layer writes no catalog", l.Defaults.Engines)
	}
	if got := l.Defaults.Engine; !reflect.DeepEqual(got, LayerEngine{}) {
		t.Errorf("defaults.engine = %+v, want the zero value: the layer picks no engine", got)
	}
	// A written block of either key is admitted, which is what the red step
	// was about: the strict decoder refuses a defaults. key the table does not
	// know, and both of these are new to it.
	for _, body := range []string{
		"defaults:\n  engines: {}\n",
		"defaults:\n  engine: {}\n",
		"defaults:\n  engines:\n    fast:\n      crafts: {coder: {model: vendor/model-a}}\n",
	} {
		if _, ps := ParseProjectLayer([]byte(enginesHead+body), testAnchor); len(ps) > 0 {
			t.Errorf("%s: %v, want a layer this reader admits", body, ps)
		}
	}
}

// TestEngineReposEscapeTheirKeysOnTheNode: defaults.engine.repos reaches the
// published node with every repository name escaped for an RTDB key, and reads
// back as the name a person wrote. A repository name carries a "/", which RTDB
// refuses in a key — it rejects the write of the whole node with a 400 and
// stores nothing — so a project that picks an engine for one repository could
// otherwise not publish its catalog at all.
func TestEngineReposEscapeTheirKeysOnTheNode(t *testing.T) {
	pick := LayerEngine{Repos: EngineRepos{"acme/app": "large", "a.b#c": "small"}}
	raw, err := json.Marshal(pick)
	if err != nil {
		t.Fatal(err)
	}
	// The escaped keys are the literal budget.Key (internal/budget/model.go)
	// produces, and projectpolicy's escKey with it: internal/cli's
	// TestPublishEnginesCarriesThem pins the three copies equal, which is what
	// keeps a repository one spelling across the node, the paths and the rules.
	var wire map[string]map[string]string
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"acme%2Fapp": "large", "a%2Eb%23c": "small"}
	if !reflect.DeepEqual(wire["repos"], want) {
		t.Errorf("the node's repos member = %v, want %v: a key RTDB accepts", wire["repos"], want)
	}
	var back LayerEngine
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Repos, pick.Repos) {
		t.Errorf("the node read back as %v, want %v", back.Repos, pick.Repos)
	}
	// A node written by hand with the name as a person spells it is read as
	// that, and a project that picks no repository writes no member.
	var hand LayerEngine
	if err := json.Unmarshal([]byte(`{"repos":{"acme/app":"large"}}`), &hand); err != nil {
		t.Fatal(err)
	}
	if got := hand.Repos["acme/app"]; got != "large" {
		t.Errorf("a hand-written node read %q for acme/app, want large", got)
	}
	if b, err := json.Marshal(LayerEngine{}); err != nil || strings.Contains(string(b), "repos") {
		t.Errorf("an empty pick marshalled to %s (%v), want no repos member", b, err)
	}
	// A key that is not one this package wrote is reported rather than read as
	// the bytes it holds: the reader would otherwise silently miss the
	// repository the operator picked an engine for.
	var bad LayerEngine
	if err := json.Unmarshal([]byte(`{"repos":{"acme%2":"large"}}`), &bad); err == nil {
		t.Error("a key ending in a truncated escape was read, want the error")
	}
}
