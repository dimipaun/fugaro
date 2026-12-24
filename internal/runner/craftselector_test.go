package runner

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
)

// The selector's call runs the coder slot unless the test-selector craft names
// a model of its own.
func TestCraftSelectorStageModel(t *testing.T) {
	for _, tc := range []struct {
		own  string
		want string
	}{
		{"", "claude-graded"},
		{"claude-cheap", "claude-cheap"},
	} {
		crafts, _ := craft.Resolve([]craft.Layer{{Name: craft.SourceLocal, Crafts: config.Crafts{
			Coder:        config.Craft{Model: "claude-coder"},
			TestSelector: config.Craft{Model: tc.own},
		}}}, false)
		cfg := &config.Config{}
		cfg.Agent.Models.Coder = "claude-graded" // the slot after a grade moved it
		r := &run{cfg: cfg, selectorModel: craftSelectorModel(crafts)}
		if got := r.stageModel(selectorStage); got != tc.want {
			t.Errorf("own %q: stageModel = %q, want %q", tc.own, got, tc.want)
		}
		if got := stageCraft(selectorStage); got != config.CraftTestSelector {
			t.Errorf("stageCraft = %q", got)
		}
	}
}
