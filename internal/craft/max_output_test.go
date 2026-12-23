package craft

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

func TestCraftMaxOutputInheritsFromItsParent(t *testing.T) {
	crafts, _ := Resolve([]Layer{
		{Name: SourceLocal, Crafts: config.Crafts{Review: config.Craft{Model: "m"}}},
		{Name: config.SourceProject, Crafts: config.Crafts{
			Coder:          config.Craft{MaxOutputTokens: 1000},
			SeniorReview:   config.Craft{MaxOutputTokens: 2000},
			SecurityReview: config.Craft{MaxOutputTokens: 3000},
		}},
	}, false)
	for stage, want := range map[string]int64{
		"plan": 1000, "review_first": 1000, "merge_judge": 1000,
		"review": 2000, "triage": 2000, "adversarial": 3000,
	} {
		if got, _ := MaxOutputFor(crafts, stage); got != want {
			t.Errorf("MaxOutputFor(%q) = %d, want %d", stage, got, want)
		}
	}
	if got := crafts[config.CraftReview].MaxOutputFrom; got != InheritedFrom(config.CraftCoder) {
		t.Errorf("review MaxOutputFrom = %q", got)
	}
	if got := crafts[config.CraftSecurityReview].MaxOutputFrom; got != config.SourceProject {
		t.Errorf("security MaxOutputFrom = %q", got)
	}
}

func TestCraftMaxOutputUnsetIsZero(t *testing.T) {
	crafts, _ := Resolve(specs(), false)
	if got, name := MaxOutputFor(crafts, "review_first"); got != 0 || name != config.CraftReview {
		t.Errorf("MaxOutputFor = (%d, %q)", got, name)
	}
	if from := crafts[config.CraftReview].MaxOutputFrom; from != "" {
		t.Errorf("MaxOutputFrom = %q, want empty", from)
	}
	if got, name := MaxOutputFor(crafts, "nope"); got != 0 || name != "" {
		t.Errorf("MaxOutputFor(nope) = (%d, %q)", got, name)
	}
}
