package cli

//fugaro:labels unplaced

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestPublishedCraftsCarryEffort(t *testing.T) {
	node := &projectpolicy.Policy{Crafts: &config.Crafts{
		Coder:  config.Craft{Model: "node-model", Effort: "high"},
		Review: config.Craft{Effort: "low"},
	}}
	lc := &localcfg.Config{Crafts: config.Crafts{
		Coder:  config.Craft{Model: "local-model"},
		Review: config.Craft{Effort: "max"},
	}}
	lc.SetEffortHold("")
	got := publishedCrafts(lc, node)
	if c := got.Of(config.CraftCoder); c.Model != "local-model" || c.Effort != "high" {
		t.Errorf("coder = %+v, want the local model over the node's effort", c)
	}
	if c := got.Of(config.CraftReview); c.Effort != "max" {
		t.Errorf("review effort = %q, want the local one over the node's", c.Effort)
	}
}

func TestPublishedEnginesCarryEffort(t *testing.T) {
	lc := &localcfg.Config{Engines: config.Engines{
		"deep": {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "m", Effort: "high"}}},
	}}
	lc.SetEffortHold("")
	cat, _ := publishedEngines(lc, &projectpolicy.Policy{})
	if got := cat["deep"].Crafts[config.CraftCoder].Effort; got != "high" {
		t.Errorf("engine coder effort = %q, want high", got)
	}
}
