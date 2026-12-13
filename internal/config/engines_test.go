package config

import (
	"reflect"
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
