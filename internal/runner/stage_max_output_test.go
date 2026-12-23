package runner

//fugaro:labels core

import (
	"context"
	"strconv"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/recipe"
)

// craftLimitRun is a run whose node holds crafts, with the gateway on and role
// limits of 4096 (coder) and 8192 (reviewer).
func craftLimitRun(t *testing.T, crafts config.Crafts) *run {
	t.Helper()
	r := effortRun(t, crafts, false)
	r.spend.Mode, r.rawAuth = "enforce", "api-key"
	r.cfg.Agent.Models = config.ModelRoles{Coder: "claude-sonnet-5-5", Reviewer: "claude-sonnet-5-5"}
	r.cfg.Agent.MaxOutputTokens = config.RoleTokens{Coder: 4096, Reviewer: 8192}
	return r
}

// wantMaxOutput checks the pin and the gateway's stage limit alike.
func wantMaxOutput(t *testing.T, r *run, stage string, want int64) {
	t.Helper()
	if got := r.stageSpec(stage).MaxOutputTokens; got != want {
		t.Errorf("%s: gateway stage limit = %d, want %d", stage, got, want)
	}
	if got := r.stagePins(stage)["CLAUDE_CODE_MAX_OUTPUT_TOKENS"]; got != strconv.FormatInt(want, 10) {
		t.Errorf("%s: pin = %q, want %d", stage, got, want)
	}
}

func TestCraftMaxOutputReachesTheGateway(t *testing.T) {
	r := craftLimitRun(t, config.Crafts{Coder: config.Craft{MaxOutputTokens: 50000}})
	// review_first's craft inherits the coder's; the senior review sets none.
	for stage, want := range map[string]int64{"implement": 50000, "fix": 50000, "review_first": 50000, "review": 8192} {
		wantMaxOutput(t, r, stage, want)
		r.recordStageMaxOutput(stage)
		if got := r.rec.StageMaxOutput[stage]; got != want {
			t.Errorf("%s: recorded %d, want %d", stage, got, want)
		}
	}
}

func TestTwoCraftsOnOneModelKeepTheirOwnLimits(t *testing.T) {
	r := craftLimitRun(t, config.Crafts{
		Coder:        config.Craft{MaxOutputTokens: 1000},
		SeniorReview: config.Craft{MaxOutputTokens: 2000},
	})
	wantMaxOutput(t, r, "implement", 1000)
	wantMaxOutput(t, r, "review", 2000)
}

func TestCraftMaxOutputBeatsARepositoryRoleTightening(t *testing.T) {
	r := craftLimitRun(t, config.Crafts{Coder: config.Craft{MaxOutputTokens: 50000}})
	r.cfg.Agent.MaxOutputTokens.Coder = 100
	wantMaxOutput(t, r, "implement", 50000)
}

func TestRecipeCapStillWinsOverACraftLimit(t *testing.T) {
	r := craftLimitRun(t, config.Crafts{
		Coder:        config.Craft{MaxOutputTokens: 100000},
		SeniorReview: config.Craft{MaxOutputTokens: 100000},
	})
	r.recipeCap = recipeOutputCap(&recipe.Recipe{Name: runDigestRecipe})
	wantMaxOutput(t, r, "review", runDigestReviewerMaxOutput)
	wantMaxOutput(t, r, "implement", 100000)
}

func TestRunnerIgnoresARepositoryCraftMaxOutput(t *testing.T) {
	r := craftLimitRun(t, config.Crafts{})
	r.cfg.Agent.Crafts = config.Crafts{Coder: config.Craft{MaxOutputTokens: 99}, SeniorReview: config.Craft{MaxOutputTokens: 99}}
	if got := r.stageCrafts(context.Background())[config.CraftCoder].MaxOutput; got != 0 {
		t.Errorf("the repository's limit reached the coder craft: %d", got)
	}
	wantMaxOutput(t, r, "implement", 4096)
}

func TestStageMaxOutputCappedAtTheModelsMax(t *testing.T) {
	r := craftLimitRun(t, config.Crafts{Coder: config.Craft{MaxOutputTokens: 100000}})
	r.spend.Prices = pricing.Embedded()
	r.cfg.Agent.Models.Coder = "claude-haiku-4-5"
	m, ok := r.spend.Prices.Lookup("claude-haiku-4-5")
	if !ok || m.MaxOutputTokens <= 0 || m.MaxOutputTokens >= 100000 {
		t.Fatalf("fixture: haiku's row = %+v", m)
	}
	wantMaxOutput(t, r, "implement", m.MaxOutputTokens)
	r.cfg.Agent.Models.Coder = "claude-unpriced-1"
	wantMaxOutput(t, r, "implement", 100000)
}
