package runner

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// A repository's own list never reaches a run, for any craft; the node's and
// the engine's do.
func TestCraftLayersClearARepositorysList(t *testing.T) {
	listed := config.Craft{Model: "vendor/a", Models: config.NewModelList("vendor/a", "vendor/b")}
	all := config.Crafts{Coder: listed, Review: listed, SeniorReview: listed, SecurityReview: listed, MergeJudge: listed, TestSelector: listed}
	cfg := &config.Config{}
	cfg.Agent.Crafts = all
	layers := craftLayers(cfg, &projectpolicy.Policy{Crafts: &all}, true, craft.Layer{Name: "engine e", Crafts: all})
	if len(layers) != 3 {
		t.Fatalf("got %d layers, want the engine, the repository and the node", len(layers))
	}
	for _, name := range config.CraftNames {
		if c := layers[1].Crafts.Of(name); c.Models != "" || c.Model != "vendor/a" {
			t.Errorf("the repository's %s = %+v, want its model and no list", name, c)
		}
		for _, i := range []int{0, 2} {
			if c := layers[i].Crafts.Of(name); c != listed {
				t.Errorf("%s's %s = %+v, want %+v", layers[i].Name, name, c, listed)
			}
		}
	}
	if cfg.Agent.Crafts != all {
		t.Error("the run's own configuration was changed")
	}
}
