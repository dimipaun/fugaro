package localcfg

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// The engines catalog as the local config states it (docs/engines/spec.md,
// D4120) and the project's pick of one (D4124). The file's own keys are
// `engines` and `engine`, the shapes the project layer's `defaults.engines` and
// `defaults.engine` carry, because the block is config.Engines and
// config.LayerEngine themselves: a catalog written here is the catalog
// published onto the node a run reads it from.
//
// TestEnginesDecodeFromTheLocalConfig: both keys are read whole, exactly as the
// layer's are — internal/config's own test pins the layer half.
func TestEnginesDecodeFromTheLocalConfig(t *testing.T) {
	c, err := Parse([]byte(sample +
		"engines:\n" +
		"  fast:\n" +
		"    description: the cheap pair\n" +
		"    crafts:\n" +
		"      coder: {model: vendor/model-a}\n" +
		"  careful:\n" +
		"    extends: fast\n" +
		"    crafts:\n" +
		"      review: {model: vendor/model-b}\n" +
		"engine:\n" +
		"  default: fast\n" +
		"  repos:\n" +
		"    acme/web: careful\n" +
		"  areas:\n" +
		"    - name: api\n" +
		"      members:\n" +
		"        - {repo: acme/web, paths: ['pkg/api/**']}\n" +
		"      engine: careful\n"))
	if err != nil {
		t.Fatal(err)
	}
	wantEngines := config.Engines{
		"fast": config.Engine{
			Description: "the cheap pair",
			Crafts:      map[string]config.Craft{config.CraftCoder: {Model: "vendor/model-a"}},
		},
		"careful": config.Engine{
			Extends: "fast",
			Crafts:  map[string]config.Craft{config.CraftReview: {Model: "vendor/model-b"}},
		},
	}
	if got := c.Engines; !reflect.DeepEqual(got, wantEngines) {
		t.Errorf("engines = %+v, want %+v", got, wantEngines)
	}
	wantEngine := config.LayerEngine{
		Default: "fast",
		Repos:   map[string]string{"acme/web": "careful"},
		Areas: []config.EngineArea{{
			Name:    "api",
			Members: []rigor.Member{{Repo: "acme/web", Paths: []string{"pkg/api/**"}}},
			Engine:  "careful",
		}},
	}
	if got := c.Engine; !reflect.DeepEqual(got, wantEngine) {
		t.Errorf("engine = %+v, want %+v", got, wantEngine)
	}
}

// TestEnginesValidatedInTheLocalConfig: the read holds both keys to
// config.ValidateEngines, at the path the operator wrote, because a publish
// carries this file's catalog onto the node a run reads it from — an access
// written on a craft (D4131) and a pick naming no catalog engine are refused
// here rather than at the node.
func TestEnginesValidatedInTheLocalConfig(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, msg string }{
		"an access on a craft": {
			sample + "engines:\n  fast:\n    crafts:\n      coder: {model: vendor/model-a, access: acme-main}\n",
			"engines.fast.crafts.coder.access",
		},
		"a default naming no catalog engine": {
			sample + "engine:\n  default: fast\n",
			"engine.default",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want ~%q", err, tc.msg)
			}
		})
	}
}

// TestEnginesAbsentLeavesTheLocalConfigAsBefore: a config that writes neither
// key loads as one always did, which is what every installation of this release
// is until the owner states a catalog.
func TestEnginesAbsentLeavesTheLocalConfigAsBefore(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Engines != nil {
		t.Errorf("engines = %+v, want nil: the config states no catalog", c.Engines)
	}
	if got := c.Engine; !reflect.DeepEqual(got, config.LayerEngine{}) {
		t.Errorf("engine = %+v, want the zero value: the config picks no engine", got)
	}
}
