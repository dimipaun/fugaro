package runner

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing/catalog"
	"github.com/dimipaun/fugaro/internal/recipe"
)

const (
	judgeOwnModel   = "vendor/model-b"
	judgeProvModel  = "deepseek/deepseek-v4-pro"
	judgeClaudeID   = "claude-fable-5-1"
	judgeRoutedID   = "anthropic/claude-fable-5.1"
	judgeNoModelErr = "the judge stage runs %q, want %q"
)

// judgeCraftRun is a judge run at bootstrap: the recipe holds the judge step
// and the merge-judge craft names model (or none).
func judgeCraftRun(t *testing.T, model string) *run {
	t.Helper()
	r := craftRun(t, craftAgent(config.Crafts{MergeJudge: config.Craft{Model: model}}))
	r.rcp = judgeRecipe()
	applyCraftsOrFail(t, r)
	return r
}

// TestJudgeWithoutCraftRunsTheCoderModel: a project that names no judge model
// runs the judge on the coder's slot, as before.
func TestJudgeWithoutCraftRunsTheCoderModel(t *testing.T) {
	r := judgeCraftRun(t, "")
	if got := r.stageModel(stageMergeJudge); got != coderRoleModel {
		t.Errorf(judgeNoModelErr, got, coderRoleModel)
	}
}

// TestJudgeCraftNamesItsOwnModel: the judge craft's model is the judge's, and
// the coder's slot stays the coder's.
func TestJudgeCraftNamesItsOwnModel(t *testing.T) {
	r := judgeCraftRun(t, judgeOwnModel)
	if got := r.stageModel(stageMergeJudge); got != judgeOwnModel {
		t.Errorf(judgeNoModelErr, got, judgeOwnModel)
	}
	if got := r.stageModel("implement"); got != coderRoleModel {
		t.Errorf("implement runs %q, want the coder's %q: the judge's model moves no other stage", got, coderRoleModel)
	}
}

// TestJudgeCraftOnARunWithoutTheJudgeStepIsIgnored: a recipe that never judges
// leaves the model unread, so no route, check or key is spent on it.
func TestJudgeCraftOnARunWithoutTheJudgeStepIsIgnored(t *testing.T) {
	r := craftRun(t, craftAgent(config.Crafts{MergeJudge: config.Craft{Model: judgeOwnModel}}))
	r.rcp = &recipe.Recipe{Steps: []recipe.Step{{Kind: recipe.StepPlan}}}
	applyCraftsOrFail(t, r)
	if r.judgeModel != "" {
		t.Errorf("a run with no judge step carries the judge model %q", r.judgeModel)
	}
	if got := CraftJudgeModel(r.stageCrafts(nil), nil); got != "" {
		t.Errorf("CraftJudgeModel with no recipe = %q, want none", got)
	}
}

// TestJudgeModelOffTheAllowListRefuses: the judge's model is judged by the
// allow-list under the key the owner wrote it under.
func TestJudgeModelOffTheAllowListRefuses(t *testing.T) {
	r := judgeCraftRun(t, judgeOwnModel)
	allowed := func(models ...string) []config.Problem {
		return r.checkModels(func(a config.Agent) []config.Problem {
			return config.CheckAllowed(a, policy.Effective{AllowedModels: models}, nil, nil, nil)
		})
	}
	ps := allowed(coderRoleModel, reviewerRoleModel, "claude-haiku-4-5")
	if len(ps) != 1 || ps[0].Path != judgeModelPath {
		t.Fatalf("problems = %+v, want one under %s", ps, judgeModelPath)
	}
	if ps := allowed(coderRoleModel, reviewerRoleModel, "claude-haiku-4-5", judgeOwnModel); len(ps) != 0 {
		t.Errorf("an allowed judge model drew problems %+v", ps)
	}
}

// TestJudgeModelGetsARoute: a provider only the judge's model names still gets
// its route, and a run with no judge step reads no key for it.
func TestJudgeModelGetsARoute(t *testing.T) {
	r := diagnoseRouteRun(false, "")
	r.judgeModel = judgeProvModel
	routes, err := r.gatewayRoutes()
	if err != nil {
		t.Fatalf("gatewayRoutes: %v", err)
	}
	if len(routes) != 1 || routes[0].Name != "openrouter" {
		t.Fatalf("routes = %+v, want the judge model's own route", routes)
	}
	r.judgeModel = ""
	if routes, _ := r.gatewayRoutes(); len(routes) != 0 {
		t.Errorf("routes = %+v, want none without a judge model", routes)
	}
}

// TestJudgeModelIsRouted: routing.claude rewrites the judge's Claude ID as it
// does every other pin.
func TestJudgeModelIsRouted(t *testing.T) {
	r := routedRun(t, &config.RoutingClaude{Via: config.RouteOpenRouter, Models: []string{judgeClaudeID}}, "claude-sonnet-5-5", "claude-opus-5")
	r.cfg.Agent.Models.Background = "claude-opus-5"
	r.judgeModel = judgeClaudeID
	if err := r.applyRouting(r.projPolicy.policy, true); err != nil {
		t.Fatalf("applyRouting: %v", err)
	}
	if got := r.stageModel(stageMergeJudge); got != judgeRoutedID {
		t.Errorf(judgeNoModelErr, got, judgeRoutedID)
	}
	if got := r.stageModel("implement"); got != "claude-sonnet-5-5" {
		t.Errorf("implement runs %q: the switch did not name it", got)
	}
}

// TestJudgeModelThatIsAPinIsJudgedOnce: a judge on the coder's own model draws
// the coder's problem alone, not a second one under the judge's key.
func TestJudgeModelThatIsAPinIsJudgedOnce(t *testing.T) {
	r := judgeCraftRun(t, coderRoleModel)
	ps := r.checkModels(func(a config.Agent) []config.Problem {
		return config.CheckAllowed(a, policy.Effective{AllowedModels: []string{reviewerRoleModel, "claude-haiku-4-5"}}, nil, nil, nil)
	})
	if len(ps) != 1 || ps[0].Path != coderPinPath {
		t.Errorf("problems = %+v, want the coder's alone", ps)
	}
}

// judgeRouteRun is a judge run whose merge-judge craft names model, on a
// provider that claims only the models matching claim.
func judgeRouteRun(t *testing.T, model, claim string) *run {
	t.Helper()
	r := judgeCraftRun(t, model)
	r.spec.Repo = "acme/app"
	r.d.Providers = map[string]config.ModelProvider{
		"openrouter": {
			Kind: config.ModelProviderKind, BaseURL: "https://openrouter.ai/api", Auth: "bearer",
			Secret: "openrouter-api-key", Models: []string{claim},
		},
	}
	return r
}

// TestJudgeModelWithoutAPriceRowIsRefused: the pin check the run makes under a
// budget (CheckPins) judges the judge's model through the same bootstrap read
// as the coder's, at the key the owner wrote it under.
func TestJudgeModelWithoutAPriceRowIsRefused(t *testing.T) {
	r := judgeRouteRun(t, judgeOwnModel, "vendor/*")
	prices, err := r.priceTable(nil)
	if err != nil {
		t.Fatalf("priceTable: %v", err)
	}
	ps := r.checkModels(func(a config.Agent) []config.Problem { return config.CheckPins(a, prices) })
	if len(ps) != 1 || ps[0].Path != judgeModelPath || !strings.Contains(ps[0].Message, judgeOwnModel) {
		t.Fatalf("problems = %+v, want one under %s naming %s", ps, judgeModelPath, judgeOwnModel)
	}
	if ps := judgeRouteRun(t, "claude-opus-5-5", "vendor/*").checkModels(func(a config.Agent) []config.Problem { return config.CheckPins(a, prices) }); len(ps) != 0 {
		t.Errorf("a priced judge model drew problems %+v", ps)
	}
}

// TestJudgeModelOnARouteTheRepositoryHasNoClaimForIsRefused: a judge model no
// provider the repository may use claims is refused at bootstrap, as the
// coder's is, rather than sent direct to Anthropic on an ID it cannot answer.
func TestJudgeModelOnARouteTheRepositoryHasNoClaimForIsRefused(t *testing.T) {
	r := judgeRouteRun(t, judgeOwnModel, "other/*")
	err := r.checkProviderModels()
	if err == nil || !strings.Contains(err.Error(), "the models are not approved for this repository") ||
		!strings.Contains(err.Error(), judgeModelPath) || !strings.Contains(err.Error(), judgeOwnModel) {
		t.Fatalf("err = %v, want the judge's model refused under %s", err, judgeModelPath)
	}
	if err := judgeRouteRun(t, judgeOwnModel, "vendor/*").checkProviderModels(); err != nil && strings.Contains(err.Error(), judgeModelPath) && !strings.Contains(err.Error(), "has no price") {
		t.Errorf("a provider that claims the model still refused the judge's route: %v", err)
	}
}

// TestJudgeSlotIsAPin: the routing switch reads the judge's model through
// pinSlots, so a judge left out of it would run a model the switch never saw.
func TestJudgeSlotIsAPin(t *testing.T) {
	r := judgeCraftRun(t, judgeOwnModel)
	for _, s := range r.pinSlots() {
		if s.get() == judgeOwnModel {
			return
		}
	}
	t.Errorf("no pin slot reads the judge's model %q", judgeOwnModel)
}

// TestBootstrapStaleCatalogCoversTheJudgeModel: the pre-flight stale-catalog
// check and the pin warning both see a judge model no pin names.
func TestBootstrapStaleCatalogCoversTheJudgeModel(t *testing.T) {
	const m = "deepseek/deepseek-v4-flash"
	r := judgeRouteRun(t, m, "deepseek/*")
	f, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	f.CheckedAt = "2026-01-01"
	tbl, err := config.PriceTable(r.d.Providers, nil, f, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if row, ok := tbl.Lookup(m); !ok || row.Catalog == nil || !row.Catalog.Stale {
		t.Fatalf("the fixture row is not stale: %+v", row)
	}
	if !catalogStale(tbl, r.namedModels()) {
		t.Error("a stale judge model no pin names did not mark the run stale")
	}
	if catalogStale(tbl, r.cfg.Agent.PinnedModels()) {
		t.Fatal("the pins alone are stale: the test says nothing")
	}
	var found bool
	for _, w := range r.pinWarnings(tbl) {
		found = found || (w.Path == judgeModelPath && w.Code == config.CodeCatalogPrice)
	}
	if !found {
		t.Errorf("no catalog warning under %s: %v", judgeModelPath, r.pinWarnings(tbl))
	}
}
