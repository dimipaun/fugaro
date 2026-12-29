package cli

//fugaro:labels run

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestAttachRunProvidersReadsTheCraftsAndEngines pins that the attach line is
// fed the crafts' and engines' models, not only the agent block's.
func TestAttachRunProvidersReadsTheCraftsAndEngines(t *testing.T) {
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: "us-east5",
		Repos:     map[string]localcfg.Repo{"acme/app": {Provider: "github"}},
		Providers: map[string]config.ModelProvider{"gw": {Models: []string{"engine-*"}}}}
	lc.Engines = config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftSecurityReview: {Model: "engine-1"}}}}
	cfg, _, _ := config.Resolve([]byte("version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: github }\nbudget: { mode: enforce, per_run_usd: 10 }\nagent: {}\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"), nil)
	if got := attachRunProviders(lc, cfg, "acme/app"); !slices.Contains(got, "gw") {
		t.Fatalf("attachRunProviders = %v, want the engine's provider", got)
	}
}
