package runner

//fugaro:labels core

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const effortVar = "CLAUDE_CODE_EFFORT_LEVEL"

func effortRun(t *testing.T, crafts config.Crafts, providers bool) *run {
	t.Helper()
	s := poolSpec{node: &projectpolicy.Policy{Crafts: &crafts}}
	if providers {
		s.providers, s.env = poolProviders("or-primary"), poolEnv("or-primary")
	}
	r, _ := poolRun(t, s)
	return r
}

func pinsFor(t *testing.T, r *run, stage string) map[string]string {
	t.Helper()
	pins, err := r.applyStageEffort(stage, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	return pins
}

func TestCoderStageGetsCraftEffort(t *testing.T) {
	r := effortRun(t, config.Crafts{Coder: config.Craft{Effort: "high"}}, false)
	for _, stage := range []string{"implement", "fix"} {
		if got := pinsFor(t, r, stage)[effortVar]; got != "high" {
			t.Errorf("%s: %s = %q, want high", stage, effortVar, got)
		}
		r.recordStageEffort(stage)
		if got := r.rec.StageEfforts[stage]; got != "high" {
			t.Errorf("%s: recorded %q, want high", stage, got)
		}
	}
}

func TestNoEffortPinsAuto(t *testing.T) {
	r := effortRun(t, config.Crafts{}, false)
	for _, stage := range []string{"implement", "review_first", "review", "triage", "merge_judge"} {
		if got := pinsFor(t, r, stage)[effortVar]; got != "auto" {
			t.Errorf("%s: %s = %q, want auto so a checkout's effort cannot reach it", stage, effortVar, got)
		}
		r.recordStageEffort(stage)
	}
	if r.rec.StageEfforts != nil {
		t.Errorf("recorded %v, want nothing", r.rec.StageEfforts)
	}
}

func TestCheckoutEffortNeverReachesAStage(t *testing.T) {
	checkout := config.Crafts{Coder: config.Craft{Effort: "max"}}
	for name, crafts := range map[string]config.Crafts{"none": {}, "node": {Coder: config.Craft{Effort: "low"}}} {
		r := effortRun(t, crafts, false)
		r.cfg.Agent.Crafts = checkout
		want := "auto"
		if name == "node" {
			want = "low"
		}
		if got := pinsFor(t, r, "implement")[effortVar]; got != want {
			t.Errorf("%s: %s = %q, want %q", name, effortVar, got, want)
		}
	}
}

func TestInheritedEffortDroppedOnProviderStage(t *testing.T) {
	r := effortRun(t, config.Crafts{Coder: config.Craft{Effort: "high"}}, true)
	r.cfg.Agent.Models.Coder = poolCoderModel
	for _, stage := range []string{"implement", "review_first"} {
		if _, ok := pinsFor(t, r, stage)[effortVar]; ok {
			t.Errorf("%s: a provider-served stage got an effort", stage)
		}
		r.recordStageEffort(stage)
	}
	if r.rec.StageEfforts != nil {
		t.Errorf("recorded %v, want nothing", r.rec.StageEfforts)
	}
}

func TestTriageTakesSeniorEffort(t *testing.T) {
	r := effortRun(t, config.Crafts{Coder: config.Craft{Effort: "low"}, SeniorReview: config.Craft{Effort: "max"}}, false)
	if got := pinsFor(t, r, stageTriage)[effortVar]; got != "max" {
		t.Errorf("triage %s = %q, want senior-review's max", effortVar, got)
	}
}

func TestReviewSummaryEffortFromCraft(t *testing.T) {
	r := effortRun(t, config.Crafts{SeniorReview: config.Craft{Effort: "xhigh"}}, false)
	if _, effort := r.reviewFacts("review"); effort != "xhigh" {
		t.Errorf("review summary effort = %q, want xhigh", effort)
	}
	if _, effort := r.reviewFacts("review_first"); effort != "" {
		t.Errorf("first-line summary effort = %q, want none", effort)
	}
}

func TestReviewArtifactEffortFromCraft(t *testing.T) {
	r := effortRun(t, config.Crafts{SeniorReview: config.Craft{Effort: "medium"}}, false)
	if got := r.artifactReviewEffort(); got != "medium" {
		t.Errorf("artifact effort = %q, want medium", got)
	}
}

func TestRepoLayerEffortNeverReachesAStage(t *testing.T) {
	r := effortRun(t, config.Crafts{}, false)
	r.cfg.Agent.Crafts = config.Crafts{Coder: config.Craft{Effort: "max"}, SeniorReview: config.Craft{Effort: "max"}}
	if got := r.stageCrafts(context.Background())[config.CraftCoder].Effort; got != "" {
		t.Errorf("the repository's effort reached the resolved coder craft: %q", got)
	}
	if got := pinsFor(t, r, "implement")[effortVar]; got != "auto" {
		t.Errorf("the repository's effort reached a stage: %q", got)
	}
}

func managedFile(t *testing.T, r *run) (env map[string]string, deny []string, written bool) {
	t.Helper()
	raw, err := os.ReadFile(r.managedPath())
	if os.IsNotExist(err) {
		return nil, nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Env         map[string]string
		Permissions struct{ Deny []string }
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s.Env, s.Permissions.Deny, true
}

func managedRun(t *testing.T, crafts config.Crafts) *run {
	t.Helper()
	r := effortRun(t, crafts, false)
	r.d.ManagedSettingsPath = filepath.Join(t.TempDir(), "managed-settings.json")
	return r
}

func writeStage(t *testing.T, r *run, stage string) {
	t.Helper()
	if err := r.writeManagedSettings(stage, pinsFor(t, r, stage)); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetOffStagePinsEffortOnly(t *testing.T) {
	r := managedRun(t, config.Crafts{Coder: config.Craft{Effort: "high"}})
	writeStage(t, r, "review")
	if _, _, ok := managedFile(t, r); ok {
		t.Fatal("a stage with no node effort wrote a file")
	}
	writeStage(t, r, "implement")
	env, deny, _ := managedFile(t, r)
	if !maps.Equal(env, map[string]string{effortVar: "high"}) || deny != nil {
		t.Errorf("env = %v, deny = %v, want the effort alone", env, deny)
	}
}

func TestAccountStagePinsEffortOnly(t *testing.T) {
	r := managedRun(t, config.Crafts{SeniorReview: config.Craft{Effort: "max"}})
	r.gwAgent = &agent.Gateway{BaseURL: "http://127.0.0.1:1", Token: "t"}
	r.mixedStages = map[string]string{"review": "team-a"}
	writeStage(t, r, "review")
	env, deny, _ := managedFile(t, r)
	if !maps.Equal(env, map[string]string{effortVar: "max"}) {
		t.Errorf("env = %v, want the effort alone", env)
	}
	if want := agent.DenyRules(true, true); !slices.Equal(deny, want) {
		t.Errorf("deny = %v, want %v", deny, want)
	}
}

func TestCheckoutEnvCannotSetTheEffort(t *testing.T) {
	for _, account := range []string{"", "team-a"} {
		r := managedRun(t, config.Crafts{Coder: config.Craft{Effort: "low"}})
		r.mixedStages = map[string]string{"implement": account}
		dir := filepath.Join(r.d.WorkDir, ".claude")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{"`+effortVar+`":"max"}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		writeStage(t, r, "implement")
		if env, _, _ := managedFile(t, r); env[effortVar] != "low" {
			t.Errorf("account %q: managed %s = %q, want the node's low", account, effortVar, env[effortVar])
		}
	}
}

func TestNoStageInheritsThePreviousPin(t *testing.T) {
	r := managedRun(t, config.Crafts{Coder: config.Craft{Effort: "high"}})
	writeStage(t, r, "implement")
	writeStage(t, r, "review")
	if env, _, _ := managedFile(t, r); env[effortVar] != "" {
		t.Errorf("review inherited %q from implement", env[effortVar])
	}
}

func TestLocalRunWithNoGatewayWritesNoManagedSettings(t *testing.T) {
	r := managedRun(t, config.Crafts{Coder: config.Craft{Effort: "high"}})
	r.d.Local = true
	writeStage(t, r, "implement")
	if _, _, ok := managedFile(t, r); ok {
		t.Error("a local run with no gateway wrote managed settings")
	}
}
