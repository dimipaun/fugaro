package cli

//fugaro:labels unplaced

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestNoNodePublishCarriesAModelListYet(t *testing.T) {
	list := config.NewModelList("m", "n")
	lc := &localcfg.Config{
		Crafts: config.Crafts{Coder: config.Craft{Model: "m", Models: list}, TestSelector: config.Craft{Model: "m", Models: list}},
		Engines: config.Engines{"deep": {Crafts: map[string]config.Craft{
			config.CraftCoder:  {Model: "m", Models: list},
			config.CraftReview: {Models: list},
		}}},
	}
	for hold, want := range map[string]config.Crafts{
		"":           {Coder: config.Craft{Model: "m"}, TestSelector: config.Craft{Model: "m"}},
		"old images": {Coder: config.Craft{Model: "m"}},
	} {
		lc.SetEffortHold(hold)
		if got := publishedCrafts(lc, &projectpolicy.Policy{}); got == nil || *got != want {
			t.Errorf("hold %q: crafts = %+v", hold, got)
		}
		cat, _ := publishedEngines(lc, &projectpolicy.Policy{})
		if cs := cat["deep"].Crafts; len(cs) != 1 || cs[config.CraftCoder] != (config.Craft{Model: "m"}) {
			t.Errorf("hold %q: engine crafts = %+v", hold, cs)
		}
	}
	if lc.Engines["deep"].Crafts[config.CraftCoder].Models != list {
		t.Error("the publish changed the local config")
	}
}
