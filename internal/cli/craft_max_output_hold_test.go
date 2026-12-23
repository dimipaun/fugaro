package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestPublishCarriesNoEngineCraftMaxOutput(t *testing.T) {
	lc := &localcfg.Config{Engines: config.Engines{"deep": {Crafts: map[string]config.Craft{
		config.CraftCoder:  {Model: "m", MaxOutputTokens: 3000},
		config.CraftReview: {MaxOutputTokens: 4000},
	}}}}
	lc.SetEffortHold("")
	cat, _ := publishedEngines(lc, &projectpolicy.Policy{})
	if cs := cat["deep"].Crafts; len(cs) != 1 || cs[config.CraftCoder] != (config.Craft{Model: "m"}) {
		t.Errorf("engine crafts = %+v", cs)
	}
	if lc.Engines["deep"].Crafts[config.CraftCoder].MaxOutputTokens != 3000 {
		t.Error("the publish changed the local config")
	}
	want := []string{
		"engines.deep.crafts.coder.max_output_tokens is not published: set crafts.coder.max_output_tokens",
		"engines.deep.crafts.review.max_output_tokens is not published: set crafts.review.max_output_tokens",
	}
	if got := engineMaxOutputWarns(lc); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("warns = %q", got)
	}
}

func TestHeldPublishCarriesNoCraftMaxOutput(t *testing.T) {
	lc := &localcfg.Config{Crafts: config.Crafts{Coder: config.Craft{Model: "m", MaxOutputTokens: 1000}, Review: config.Craft{MaxOutputTokens: 2000}}}
	lc.SetEffortHold("old images")
	got := publishedCrafts(lc, &projectpolicy.Policy{})
	if want := (config.Crafts{Coder: config.Craft{Model: "m"}}); got == nil || *got != want {
		t.Errorf("held: crafts = %+v", got)
	}
	lc.SetEffortHold("")
	if got := publishedCrafts(lc, &projectpolicy.Policy{}); got == nil || *got != lc.Crafts {
		t.Errorf("not held: crafts = %+v", got)
	}
}

// A node that carries a limit is converged whether the file is silent about it,
// states another half of the craft, or is held: no drift, nothing loosened.
func TestConvergedCraftMaxOutputShowsNoDriftAndNoLoosening(t *testing.T) {
	node := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: config.Craft{Model: "m", MaxOutputTokens: 1000}, Review: config.Craft{MaxOutputTokens: 2000}}}
	for name, crafts := range map[string]config.Crafts{
		"silent":      {},
		"model only":  {Coder: config.Craft{Model: "m"}},
		"same limits": *node.Crafts,
	} {
		for _, hold := range []string{"", "old images"} {
			lc := &localcfg.Config{Crafts: crafts, Budget: &localcfg.Budget{}}
			lc.SetEffortHold(hold)
			for _, d := range policyConfigDrift(lc, node, nil) {
				if d.Member == "crafts" {
					t.Errorf("%s, hold %q: drift %+v", name, hold, d)
				}
			}
			after := &projectpolicy.Policy{Crafts: publishedCrafts(lc, node)}
			if got := policyLooseningBetween(node, after, lc); len(got) != 0 {
				t.Errorf("%s, hold %q: loosening %+v", name, hold, got)
			}
		}
	}
}

func TestEffortStagePublishesCraftMaxOutput(t *testing.T) {
	rg := newEffortRig(t)
	rg.e.lc.Crafts.Coder.Effort = ""
	rg.e.lc.Crafts.Review.MaxOutputTokens = 2000
	limit := func() int64 {
		raw, _ := rg.nodeRaw(t, rg.e)
		node, ok, err := projectpolicy.Decode(raw)
		if err != nil || !ok {
			t.Fatalf("node does not decode: %v", err)
		}
		if node.Crafts == nil {
			return 0
		}
		return node.Crafts.Review.MaxOutputTokens
	}
	seedInstallationTfvars(t, rg.e, credentialsImageAt("0.1.0"))
	rg.run(t)
	if got := limit(); got != 0 {
		t.Fatalf("held: the node carries limit %d", got)
	}
	seedInstallationTfvars(t, rg.e, credentialsImageAt(releaseVersion()))
	rg.run(t)
	if got := limit(); got != 2000 {
		t.Errorf("the node's review limit = %d, want 2000", got)
	}
	writes := rg.nodeWrites()
	rg.run(t)
	if rg.nodeWrites() != writes {
		t.Errorf("a second run wrote the node again")
	}
}
