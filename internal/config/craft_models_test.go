package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

var listProviders = map[string]ModelProvider{
	"or":     {BaseURL: "https://openrouter.ai/api", Models: []string{"x/*"}},
	"vendor": {BaseURL: "https://api.vendor.example", Models: []string{"v/*"}},
}

func TestValidateCraftModels(t *testing.T) {
	for name, c := range map[string]struct {
		craft     Craft
		key, want string
	}{
		"no list":             {Craft{Model: "v/a"}, "", ""},
		"good":                {Craft{Models: NewModelList("x/a", "x/b")}, "", ""},
		"filled":              {Craft{Model: "x/a", Models: NewModelList("x/a", "x/b")}, "", ""},
		"another model":       {Craft{Model: "x/b", Models: NewModelList("x/a", "x/b")}, ".model", "not the first"},
		"one model":           {Craft{Models: NewModelList("x/a")}, ".models", "two models or more"},
		"a repeat":            {Craft{Models: NewModelList("x/a", "x/b", "x/a")}, ".models[2]", "repeats"},
		"a comma":             {Craft{Models: NewModelList("x/a", "x/b,x/c")}, ".models[1]", "comma"},
		"an empty ID":         {Craft{Models: NewModelList("", "x/b")}, ".models[0]", "empty"},
		"a space":             {Craft{Models: NewModelList("x/a", "x/ b")}, ".models[1]", "whitespace"},
		"too long":            {Craft{Models: NewModelList("x/a", "x/"+strings.Repeat("b", 99))}, ".models[1]", "100 characters"},
		"no provider":         {Craft{Models: NewModelList("x/a", "claude-opus-5-5")}, ".models[1]", "no OpenRouter provider"},
		"a vendor's own host": {Craft{Models: NewModelList("v/a", "x/b")}, ".models[0]", "no OpenRouter provider"},
	} {
		t.Run(name, func(t *testing.T) {
			for at, ps := range map[string][]Problem{
				"crafts.test-selector":   ValidateCraftModels(Crafts{TestSelector: c.craft}, nil, listProviders),
				"engines.e.crafts.coder": ValidateCraftModels(Crafts{}, Engines{"e": {Crafts: map[string]Craft{"coder": c.craft}}}, listProviders),
			} {
				if c.want == "" {
					if len(ps) != 0 {
						t.Errorf("%s: refused: %v", at, ps)
					}
					continue
				}
				if len(ps) != 1 || ps[0].Path != at+c.key || !strings.Contains(ps[0].Message, c.want) {
					t.Errorf("%s: problems = %v, want one at %s naming %q", at, ps, at+c.key, c.want)
				} else if line := "local config: " + ps[0].Path + ": " + ps[0].Message; len(line) > 140 {
					t.Errorf("message too long: %q", line)
				}
			}
		})
	}
}

func TestCraftModelsMessagesFitALongEngineName(t *testing.T) {
	name := strings.Repeat("e", 32)
	list := NewModelList("x/a", "claude-opus-5-5", "x/b,x/c")
	ps := ValidateCraftModels(Crafts{}, Engines{name: {Crafts: map[string]Craft{CraftSecurityReview: {Models: list}}}}, listProviders)
	if len(ps) != 2 {
		t.Fatalf("problems = %v, want two", ps)
	}
	for _, p := range ps {
		if line := "local config: " + p.Path + ": " + p.Message; len(line) > 140 {
			t.Errorf("%d characters: %q", len(line), line)
		}
	}
}

func TestEngineWithOnlyAListIsValid(t *testing.T) {
	e := Engines{"e": {Crafts: map[string]Craft{"coder": {Models: NewModelList("x/a", "x/b")}}}}
	if ps := ValidateEngines(e, LayerEngine{}, "engines", "engine"); len(ps) != 0 {
		t.Errorf("refused: %v", ps)
	}
}

func TestFillCraftModelsReachesEveryCraft(t *testing.T) {
	list := NewModelList("x/a", "x/b")
	c, e := Crafts{}, Engines{"e": {Crafts: map[string]Craft{}}, "bare": {}}
	eachCraft(&c, nil, func(_ string, cr *Craft) { cr.Models = list })
	for _, name := range CraftNames {
		e["e"].Crafts[name] = Craft{Models: list}
	}
	FillCraftModels(&c, e)
	want := Craft{Model: "x/a", Models: list}
	for _, name := range CraftNames {
		if c.Of(name) != want || e["e"].Crafts[name] != want {
			t.Errorf("%s = %+v and %+v, want %+v", name, c.Of(name), e["e"].Crafts[name], want)
		}
	}
	if ps := CraftModelBesideModels(c, e); len(ps) != 2*len(CraftNames) {
		t.Errorf("%d refusals of both keys, want one per craft", len(ps))
	}
}

func TestDropStrayCraftModels(t *testing.T) {
	list := NewModelList("x/a", "x/b")
	c := Crafts{Coder: Craft{Model: "x/a", Models: list}, Review: Craft{Model: "x/b", Models: list}}
	e := Engines{"e": {Crafts: map[string]Craft{"coder": {Models: list}, "review": {Models: list, Effort: "low"}}}}
	var paths []string
	for _, p := range DropStrayModels(&c, e) {
		paths = append(paths, p.Path)
	}
	if want := []string{"crafts.review.models", "engines.e.crafts.coder.models", "engines.e.crafts.review.models"}; !slices.Equal(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}
	if want := (Crafts{Coder: Craft{Model: "x/a", Models: list}, Review: Craft{Model: "x/b"}}); c != want {
		t.Errorf("crafts = %+v, want %+v", c, want)
	}
	if want := map[string]Craft{"review": {Effort: "low"}}; !reflect.DeepEqual(e["e"].Crafts, want) {
		t.Errorf("engine crafts = %+v, want %+v", e["e"].Crafts, want)
	}
}
