package runner

import (
	"slices"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/policy"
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
		r := &run{cfg: cfg, selectorModel: CraftSelectorModel(crafts)}
		if got := r.stageModel(selectorStage); got != tc.want {
			t.Errorf("own %q: stageModel = %q, want %q", tc.own, got, tc.want)
		}
		if got := stageCraft(selectorStage); got != config.CraftTestSelector {
			t.Errorf("stageCraft = %q", got)
		}
	}
}

// selectorCraftRun is a run at bootstrap whose test-selector craft names model
// (or none), with test_selection on or off.
func selectorCraftRun(t *testing.T, model string, on bool) *run {
	t.Helper()
	r := craftRun(t, craftAgent(config.Crafts{TestSelector: config.Craft{Model: model}}))
	if on {
		r.wf.TestSelection = &config.TestSelection{}
	}
	applyCraftsOrFail(t, r)
	return r
}

func TestCraftSelectorModelIsHeldOnlyWithSelectionOn(t *testing.T) {
	for _, tc := range []struct {
		own, want string
		on        bool
	}{
		{judgeOwnModel, judgeOwnModel, true},
		{judgeOwnModel, "", false},
		{"", "", true},
	} {
		if got := selectorCraftRun(t, tc.own, tc.on).selectorModel; got != tc.want {
			t.Errorf("own %q, on %v: selectorModel = %q, want %q", tc.own, tc.on, got, tc.want)
		}
	}
}

func TestCraftSelectorModelIsChecked(t *testing.T) {
	ps := selectorCraftRun(t, judgeOwnModel, true).checkModels(func(a config.Agent) []config.Problem {
		return config.CheckAllowed(a, policy.Effective{AllowedModels: []string{coderRoleModel, reviewerRoleModel, "claude-haiku-4-5"}}, nil, nil, nil)
	})
	if len(ps) != 1 || ps[0].Path != selectorModelPath {
		t.Errorf("problems = %+v, want one under %s", ps, selectorModelPath)
	}
}

func TestCraftSelectorModelGetsARoute(t *testing.T) {
	r := diagnoseRouteRun(false, "")
	r.selectorModel = judgeProvModel
	routes, err := r.gatewayRoutes()
	if err != nil || len(routes) != 1 || routes[0].Name != "openrouter" {
		t.Fatalf("routes = %+v, %v, want the selector model's own", routes, err)
	}
	r.selectorModel = ""
	if routes, _ := r.gatewayRoutes(); len(routes) != 0 {
		t.Errorf("routes = %+v, want none without a selector model", routes)
	}
}

func TestCraftSelectorStageIsAPoolStageOnlyWithSelectionOn(t *testing.T) {
	for _, on := range []bool{false, true} {
		if got := slices.Contains(selectorCraftRun(t, "", on).poolStages(), selectorStage); got != on {
			t.Errorf("on %v: the selector's stage in poolStages = %v", on, got)
		}
	}
}

// The repository's file states no craft effort or output limit a stage reads,
// for any craft (D4643, D4923).
func TestCraftLayersDropTheRepositorysEffortAndLimit(t *testing.T) {
	for _, name := range config.CraftNames {
		cfg := &config.Config{}
		if err := yaml.Unmarshal([]byte(name+": { effort: high, max_output_tokens: 5 }\n"), &cfg.Agent.Crafts); err != nil {
			t.Fatal(err)
		}
		layers := craftLayers(cfg, nil, false, craft.Layer{})
		if c := layers[0].Crafts.Of(name); c.Effort != "" || c.MaxOutputTokens != 0 {
			t.Errorf("%s keeps %+v from the repository's file", name, c)
		}
	}
}
