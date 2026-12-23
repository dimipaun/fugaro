package cli

//fugaro:labels unplaced

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestPublishCarriesNoCraftMaxOutputYet(t *testing.T) {
	lc := &localcfg.Config{
		Crafts: config.Crafts{Coder: config.Craft{Model: "m", MaxOutputTokens: 1000}, Review: config.Craft{MaxOutputTokens: 2000}},
		Engines: config.Engines{"deep": {Crafts: map[string]config.Craft{
			config.CraftCoder:  {Model: "m", MaxOutputTokens: 3000},
			config.CraftReview: {MaxOutputTokens: 4000},
		}}},
	}
	for _, hold := range []string{"", "old images"} {
		lc.SetEffortHold(hold)
		got := publishedCrafts(lc, &projectpolicy.Policy{})
		if want := (config.Crafts{Coder: config.Craft{Model: "m"}}); got == nil || *got != want {
			t.Errorf("hold %q: crafts = %+v", hold, got)
		}
		cat, _ := publishedEngines(lc, &projectpolicy.Policy{})
		if cs := cat["deep"].Crafts; len(cs) != 1 || cs[config.CraftCoder] != (config.Craft{Model: "m"}) {
			t.Errorf("hold %q: engine crafts = %+v", hold, cs)
		}
	}
	if lc.Engines["deep"].Crafts[config.CraftCoder].MaxOutputTokens != 3000 {
		t.Error("the publish changed the local config")
	}
}
