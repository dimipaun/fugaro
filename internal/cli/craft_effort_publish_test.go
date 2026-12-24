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

func TestCraftWideningCountsARaisedEffort(t *testing.T) {
	node := func(coder, deep string) *projectpolicy.Policy {
		return &projectpolicy.Policy{
			Crafts:  &config.Crafts{Coder: config.Craft{Model: "m", Effort: coder}},
			Engines: config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftReview: {Effort: deep}}}},
		}
	}
	// review, merge-judge and test-selector follow the coder.
	const all = "crafts coder.effort, crafts review.effort, crafts merge-judge.effort, crafts test-selector.effort"
	for _, tc := range []struct{ was, now, deepWas, deepNow, want string }{
		{"low", "medium", "", "", all},
		{"", "max", "", "", all},
		{"low", "", "", "", all},
		{"", "high", "", "", ""},
		{"max", "low", "", "", ""},
		{"", "", "low", "max", "engines deep review.effort"},
		{"", "", "max", "low", ""},
		{"", "", "low", "", "engines deep review.effort"},
		{"", "", "", "low", ""},
	} {
		got := policyCeilingNames(policyLooseningBetween(node(tc.was, tc.deepWas), node(tc.now, tc.deepNow), nil))
		if got != tc.want {
			t.Errorf("%+v: loosening = %q", tc, got)
		}
	}
}
