package runner

//fugaro:labels core

import (
	"context"
	"testing"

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

func TestNoEffortSetsNoVariable(t *testing.T) {
	r := effortRun(t, config.Crafts{}, false)
	for _, stage := range []string{"implement", "review_first", "review", "triage", "merge_judge"} {
		if _, ok := pinsFor(t, r, stage)[effortVar]; ok {
			t.Errorf("%s: %s is set with no effort anywhere", stage, effortVar)
		}
		r.recordStageEffort(stage)
	}
	if r.rec.StageEfforts != nil {
		t.Errorf("recorded %v, want nothing", r.rec.StageEfforts)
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
	if _, ok := pinsFor(t, r, "implement")[effortVar]; ok {
		t.Error("the repository's effort reached a stage")
	}
}
