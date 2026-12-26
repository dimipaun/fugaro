package config

import (
	"strings"
	"testing"
)

var effortProviders = map[string]ModelProvider{"or": {Models: []string{"vendor/*"}}}

func TestCraftEffortValidation(t *testing.T) {
	crafts := Crafts{Coder: Craft{Model: "claude-opus-5-5", Effort: "high"}, Review: Craft{Effort: "turbo"}, SeniorReview: Craft{Model: "vendor/model-a", Effort: "low"}}
	engines := Engines{"e": {Crafts: map[string]Craft{"coder": {Effort: "max"}, "review": {Model: "vendor/model-a", Effort: "low"}}}}
	errs, _ := CraftEffortProblems(crafts, engines, effortProviders)
	got := strings.Join(problemTexts(errs), "\n")
	for _, want := range []string{"crafts.review.effort", "crafts.senior-review.effort", "engines.e.crafts.review.effort"} {
		if !strings.Contains(got, want) {
			t.Errorf("no refusal at %s:\n%s", want, got)
		}
	}
	if strings.Contains(got, "crafts.coder") || len(errs) != 3 {
		t.Errorf("refusals = %d, want 3 and none for the valid coder:\n%s", len(errs), got)
	}
	for _, p := range errs {
		if len(p.Message) > 140 {
			t.Errorf("message too long: %q", p.Message)
		}
	}
}

func TestCraftEffortOnProviderModelRefused(t *testing.T) {
	errs, _ := CraftEffortProblems(Crafts{Coder: Craft{Model: "vendor/model-a", Effort: "low"}}, nil, effortProviders)
	if len(errs) != 1 || !strings.Contains(errs[0].Message, "provider or serves vendor/model-a") {
		t.Errorf("errs = %v", errs)
	}
}

func TestCraftEffortOnModelTakingNoneWarns(t *testing.T) {
	errs, warns := CraftEffortProblems(Crafts{Coder: Craft{Model: "claude-haiku-4-5", Effort: "low"}}, nil, nil)
	if len(errs) != 0 || len(warns) != 1 {
		t.Errorf("errs = %v, warns = %v", errs, warns)
	}
}

func TestCraftEffortMessagesPrintNoControlCharacter(t *testing.T) {
	errs, warns := CraftEffortProblems(Crafts{
		Coder:  Craft{Model: "vendor/a\x1b[2J\nb", Effort: "low"},
		Review: Craft{Model: "claude-haiku-4-5\x1b[2J", Effort: "low"},
	}, nil, effortProviders)
	if len(errs) != 1 || len(warns) != 1 {
		t.Fatalf("errs = %v, warns = %v, want one of each", errs, warns)
	}
	for _, p := range append(errs, warns...) {
		if strings.ContainsAny(p.Message, "\x1b\n") {
			t.Errorf("a control character is printed: %q", p.Message)
		}
	}
}

func TestLocalCraftsAcceptEffort(t *testing.T) {
	errs, warns := CraftEffortProblems(Crafts{Coder: Craft{Effort: "high"}, Review: Craft{Model: "claude-opus-5-5", Effort: "low"}}, Engines{"e": {Crafts: map[string]Craft{"coder": {Effort: "high"}}}}, nil)
	if len(errs)+len(warns) != 0 {
		t.Errorf("errs = %v, warns = %v", errs, warns)
	}
}

func TestEngineCraftEffortWithoutModelAccepted(t *testing.T) {
	ok := Engines{"e": {Crafts: map[string]Craft{"coder": {Effort: "high"}}}}
	if ps := ValidateEngines(ok, LayerEngine{}, "engines", "engine"); len(ps) != 0 {
		t.Errorf("an effort-only craft is refused: %v", ps)
	}
	neither := Engines{"e": {Crafts: map[string]Craft{"coder": {}}}}
	ps := ValidateEngines(neither, LayerEngine{}, "engines", "engine")
	if len(ps) != 1 || ps[0].Path != "engines.e.crafts.coder.model" || len(ps[0].Message) > 140 {
		t.Errorf("a craft with neither: %v", ps)
	}
	bad := Engines{"e": {Crafts: map[string]Craft{"coder": {Effort: "turbo"}}}}
	if ps := ValidateEngines(bad, LayerEngine{}, "engines", "engine"); len(ps) != 1 || ps[0].Path != "engines.e.crafts.coder.effort" {
		t.Errorf("a bad engine effort: %v", ps)
	}
}
