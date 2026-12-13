package runner

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/engine"
	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The runner runs the engine a run resolved (docs/engines T5, D4125, D4130,
// D4136): the published node's catalog is the only place its models come from,
// its models reach the slots the run already reads, and the ladder's grade
// still beats it.

// engineNode is a published policy node carrying an engine catalog and the
// project's own picks, as the owner publishes them.
func engineNode(cat config.Engines, picks *config.LayerEngine) policyRead {
	return policyRead{done: true, found: true, policy: &projectpolicy.Policy{Engines: cat, Engine: picks}}
}

// runOnEngine is a run at bootstrap whose published node carries cat and picks:
// the least resolvePolicy reads, at pro, with a catalog to resolve against.
func runOnEngine(t *testing.T, agent config.Agent, cat config.Engines, picks *config.LayerEngine) *run {
	t.Helper()
	r := craftRun(t, agent)
	r.projPolicy = engineNode(cat, picks)
	return r
}

// coderEngine is a catalog naming one engine whose coder is theCraftModel.
func coderEngine() config.Engines {
	return config.Engines{"V8": {Crafts: map[string]config.Craft{
		config.CraftCoder: {Model: theCraftModel},
	}}}
}

// TestEngineBeatsLevelModel is the red step this task was written from: the
// engine is the rung above a level's own model (D4125), so a run with both runs
// the engine's model.
//
// Hand mutations this fails on: writing the engine's level models through
// WriteCraftLevels (it skips a level that wrote one, so the level keeps its
// model); writing them before the role models and craftLevelsRunning (the
// engine's role models are not what FirstLineOn reads).
func TestEngineBeatsLevelModel(t *testing.T) {
	agent := craftAgent(config.Crafts{})
	agent.Levels.L2 = &config.LevelSetting{Model: anotherCraftModel}
	cat := config.Engines{"V8": {Crafts: map[string]config.Craft{
		config.CraftSeniorReview: {Model: theCraftModel},
	}}}
	r := runOnEngine(t, agent, cat, &config.LayerEngine{Default: "V8"})
	bootstrap(t, r)

	if got := r.levelModel(policy.LevelL2); got != theCraftModel {
		t.Errorf("level 2 names %q, want the engine's %q: a resolved engine is the rung above a level's own model", got, theCraftModel)
	}
	if got := r.stageModel("review"); got != theCraftModel {
		t.Errorf("review runs %q, want the engine's %q", got, theCraftModel)
	}
	if got := r.cfg.Agent.Models.Reviewer; got != theCraftModel {
		t.Errorf("agent.models.reviewer = %q, want the engine's %q: the engine's role models are written with the crafts'", got, theCraftModel)
	}
}

// TestGradeBeatsEngine: the ladder's grade is rung 1, above the engine's rung 2,
// and it is applied after the engine and the crafts for exactly that reason
// (D4125).
func TestGradeBeatsEngine(t *testing.T) {
	r := runOnEngine(t, craftAgent(config.Crafts{}), coderEngine(), &config.LayerEngine{Default: "V8"})
	r.spec.ModelGrade = escalation.Strong
	r.policy = policy.Effective{Grades: policy.Grades{
		config.GradeStrong: {Model: anotherCraftModel},
	}}
	if err := r.applyEngine(context.Background()); err != nil {
		t.Fatalf("applyEngine: %v", err)
	}
	applyCraftsOrFail(t, r)
	if got := r.stageModel("implement"); got != theCraftModel {
		t.Fatalf("the coder runs %q before the grade, want the engine's %q", got, theCraftModel)
	}
	if err := r.applyGrade(); err != nil {
		t.Fatalf("applyGrade: %v", err)
	}
	if got := r.stageModel("implement"); got != anotherCraftModel {
		t.Errorf("the coder runs %q, want the grade's %q: a task's grade is the rung above the engine's", got, anotherCraftModel)
	}
}

// TestNoEngineLeavesTheSlotsAsToday: a project that resolves no engine runs
// exactly as it did before engines existed — every slot unchanged, and no
// engine on the record — whether the run has no node, a node with no catalog,
// or a catalog whose picks name nothing (D4126).
func TestNoEngineLeavesTheSlotsAsToday(t *testing.T) {
	plain := craftRun(t, craftAgent(config.Crafts{Coder: config.Craft{Model: theCraftModel}}))
	bootstrap(t, plain)
	want := modelAnswers(plain)
	if plain.rec.Engine != nil {
		t.Fatalf("a run with no node recorded the engine %+v", plain.rec.Engine)
	}
	for _, tt := range []struct {
		name  string
		node  policyRead
		picks *config.LayerEngine
	}{
		{"no node", policyRead{done: true}, nil},
		{"a node with no catalog", engineNode(nil, nil), nil},
		{"a node whose picks name no engine", engineNode(coderEngine(), &config.LayerEngine{}), &config.LayerEngine{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := craftRun(t, craftAgent(config.Crafts{Coder: config.Craft{Model: theCraftModel}}))
			r.projPolicy = tt.node
			bootstrap(t, r)
			if got := modelAnswers(r); !slices.Equal(got, want) {
				t.Errorf("the run resolves\n %v\nwant\n %v\nan engine that resolves to none changes nothing", got, want)
			}
			if r.rec.Engine != nil {
				t.Errorf("the record carries the engine %+v, want none", r.rec.Engine)
			}
		})
	}
}

// TestUnknownEngineRefusesTheRun: a name the published node lacks ends the run
// with outcome none and one line naming it (D4130). The launcher refuses one
// before it writes a task (T4); a run that meets one anyway does not fall back
// to the project's own choice under a name it does not carry.
func TestUnknownEngineRefusesTheRun(t *testing.T) {
	r := runOnEngine(t, craftAgent(config.Crafts{}), coderEngine(), nil)
	r.spec.Engine = "V9"
	err := r.resolvePolicy(context.Background(), r.cfg)
	if err == nil {
		t.Fatal("a run whose task names an engine the node lacks was not refused")
	}
	if !strings.Contains(err.Error(), `"V9"`) {
		t.Errorf("the refusal %q does not name the engine", err.Error())
	}
	if r.rec.Status != runstore.StatusInfraError || r.rec.Outcome != runstore.OutcomeNone || r.rec.FailureClass != failure.ConfigInvalid {
		t.Errorf("the record ended %q/%q/%q, want infra_error/none/config_invalid: a name the node lacks is a known field with a bad value",
			r.rec.Status, r.rec.Outcome, r.rec.FailureClass)
	}
	if !strings.Contains(r.rec.Reason, `"V9"`) {
		t.Errorf("the record's reason %q does not name the engine", r.rec.Reason)
	}
}

// TestRunnerReadsEnginesFromTheNodeOnly: the catalog and the project's picks
// come from the published node and never from the layer the task carries
// (D4130), so an edited local layer file cannot put a model into a run.
func TestRunnerReadsEnginesFromTheNodeOnly(t *testing.T) {
	// The layer the task carries names V8; the node's catalog does not. The
	// name the task carries is refused, and no model of the layer's reaches a
	// slot.
	r := runOnEngine(t, craftAgent(config.Crafts{}), config.Engines{}, nil)
	r.cfg.Layer = &config.ProjectLayer{Defaults: config.LayerDefaults{
		Engines: coderEngine(),
		Engine:  config.LayerEngine{Default: "V8"},
	}}
	r.spec.Engine = "V8"
	err := r.resolvePolicy(context.Background(), r.cfg)
	if err == nil {
		t.Fatal("an engine named only in the layer the task carries was resolved: the node is the only place its models come from")
	}
	if got := r.cfg.Agent.Models.Coder; got == theCraftModel {
		t.Errorf("the coder slot carries %q from the layer the task carries: a run reads the engine's models from the node alone", got)
	}

	// The project's own pick from the layer is not read either: with the node
	// silent, a layer that names a default resolves no engine at all.
	quiet := runOnEngine(t, craftAgent(config.Crafts{}), config.Engines{}, nil)
	quiet.cfg.Layer = &config.ProjectLayer{Defaults: config.LayerDefaults{
		Engines: coderEngine(),
		Engine:  config.LayerEngine{Default: "V8"},
	}}
	bootstrap(t, quiet)
	if quiet.rec.Engine != nil {
		t.Errorf("the record carries the engine %+v from the layer the task carries, want none", quiet.rec.Engine)
	}
	if got := quiet.cfg.Agent.Models.Coder; got == theCraftModel {
		t.Errorf("the coder slot carries %q from the layer the task carries", got)
	}
}

// TestEngineOnAnArmIsRefused: a challenger arm whose engine names the coder
// model is refused, as refuseArm refuses a craft's (D4136): an arm is compared
// by the coder model it names, so an engine that names one is a second answer
// to the question the arm exists to ask.
func TestEngineOnAnArmIsRefused(t *testing.T) {
	r := runOnEngine(t, craftAgent(config.Crafts{}), coderEngine(), &config.LayerEngine{Default: "V8"})
	r.shadow = true
	err := r.applyEngine(context.Background())
	if err == nil {
		t.Fatal("a challenger arm whose engine names the coder model was not refused")
	}
	if r.rec.Status != runstore.StatusFailed || r.rec.Outcome != runstore.OutcomeNone || r.rec.FailureClass != failure.ConfigInvalid {
		t.Errorf("the record ended %q/%q/%q, want failed/none/config_invalid",
			r.rec.Status, r.rec.Outcome, r.rec.FailureClass)
	}
	for _, want := range []string{"challenger arm", "V8", theCraftModel} {
		if !strings.Contains(r.rec.Reason, want) {
			t.Errorf("the reason %q does not name %q", r.rec.Reason, want)
		}
	}
}

// TestRecordCarriesEngine: the record carries the engine the run ran under and
// the rank that chose it (D4126), and none for a run that resolved no engine.
func TestRecordCarriesEngine(t *testing.T) {
	r := runOnEngine(t, craftAgent(config.Crafts{}), coderEngine(), &config.LayerEngine{Default: "V8"})
	bootstrap(t, r)
	if r.rec.Engine == nil {
		t.Fatal("the record carries no engine for a run that resolved one")
	}
	if r.rec.Engine.Name != "V8" || r.rec.Engine.From != string(engine.FromProject) {
		t.Errorf("the record's engine is %+v, want V8 from the project's default", r.rec.Engine)
	}

	plain := craftRun(t, craftAgent(config.Crafts{}))
	bootstrap(t, plain)
	if plain.rec.Engine != nil {
		t.Errorf("the record carries the engine %+v, want none", plain.rec.Engine)
	}
}

// TestEngineFirstLineFollowsTheEngineModels: level 1's own answer is read off
// the coder's role model (Agent.FirstLineOn, first_line_review: auto), so the
// engine's role models have to be in place before the levels are settled
// (D4136) — an engine that moves the coder onto a provider's model turns the
// first-line review on, and level 1 runs the engine's model.
//
// The engine's first-review craft names a model of its own, distinct from the
// coder's, so the level the role models turned on is the level the engine's own
// model reached. Hand mutations this fails on: settling the levels before
// WriteCraftRoles (level 1 is off when the crafts' role models are read, so the
// craft's model never reaches it, and the level resolves to the coder's model
// after) — the engine's coder alone would not show it, because level 1 falls
// back to the coder's model either way.
func TestEngineFirstLineFollowsTheEngineModels(t *testing.T) {
	agent := craftAgent(config.Crafts{})
	agent.FirstLineReview = config.FirstLineAuto
	cat := config.Engines{"V8": {Crafts: map[string]config.Craft{
		config.CraftCoder:  {Model: theCraftModel},
		config.CraftReview: {Model: anotherCraftModel},
	}}}
	r := runOnEngine(t, agent, cat, &config.LayerEngine{Default: "V8"})
	// A provider serves the engine's coder model and none serves the
	// reviewer's, which is what FirstLineOn reads: the role the engine wrote
	// turns level 1 on, where the role the configuration carried would not.
	r.d.Providers = map[string]config.ModelProvider{
		"openrouter-main": {Kind: config.ModelProviderKind, Models: []string{theCraftModel}},
	}
	bootstrap(t, r)

	if !r.levels.L1.On {
		t.Fatalf("level 1 is off with first_line_review: auto and the engine's coder a provider serves: the levels were settled before the engine's role models were written")
	}
	if got := r.levelModel(policy.LevelL1); got != anotherCraftModel {
		t.Errorf("level 1 names %q, want the engine's first-review craft model %q: the levels were settled before the engine's role models were written, so the craft's model never reached the level", got, anotherCraftModel)
	}
	if got := r.stageModel("review_first"); got != anotherCraftModel {
		t.Errorf("review_first runs %q, want the engine's %q", got, anotherCraftModel)
	}
}
