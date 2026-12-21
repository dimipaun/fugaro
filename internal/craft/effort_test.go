package craft

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

func effortLayers() []Layer {
	return []Layer{
		{Name: config.SourceRepo, Crafts: config.Crafts{SecurityReview: config.Craft{Effort: "max"}}},
		{Name: config.SourceProject, Crafts: config.Crafts{
			Coder:        config.Craft{Effort: "medium"},
			SeniorReview: config.Craft{Effort: "high"},
		}},
	}
}

func TestReviewInheritsCoderEffort(t *testing.T) {
	crafts, _ := Resolve(effortLayers(), false)
	for stage, want := range map[string]string{
		"plan": "medium", "review_first": "medium", "merge_judge": "medium",
		"review": "high", "triage": "high", "adversarial": "max",
	} {
		if got, _ := EffortFor(crafts, stage); got != want {
			t.Errorf("EffortFor(%q) = %q, want %q", stage, got, want)
		}
	}
	if e := crafts[config.CraftReview]; e.EffortFrom != InheritedFrom(config.CraftCoder) {
		t.Errorf("review EffortFrom = %q", e.EffortFrom)
	}
	if e := crafts[config.CraftSecurityReview]; e.EffortFrom != SourceRepo {
		t.Errorf("security EffortFrom = %q", e.EffortFrom)
	}
}

func TestOwnEffortBeatsInheritedAndNarrowestLayerWins(t *testing.T) {
	ls := effortLayers()
	ls[0].Crafts.Review = config.Craft{Effort: "low"}
	ls[1].Crafts.Review = config.Craft{Effort: "xhigh"}
	crafts, _ := Resolve(ls, false)
	if got, _ := EffortFor(crafts, "review_first"); got != "low" {
		t.Errorf("review effort = %q, want low", got)
	}
}

func TestNoEffortIsEmpty(t *testing.T) {
	crafts, _ := Resolve(specs(), false)
	if got, name := EffortFor(crafts, "plan"); got != "" || name != config.CraftCoder {
		t.Errorf("EffortFor = (%q, %q)", got, name)
	}
	if got, name := EffortFor(crafts, "nope"); got != "" || name != "" {
		t.Errorf("EffortFor(nope) = (%q, %q)", got, name)
	}
}
