package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestModelListRoundTrips(t *testing.T) {
	for _, ids := range [][]string{nil, {"a"}, {"x/a", "y/b"}, {"b", "a"}, {"a,b", "c\nd", "", `"<e>`}} {
		in := Craft{Models: NewModelList(ids...)}
		if got := in.Models.IDs(); !slices.Equal(got, ids) {
			t.Errorf("IDs() = %q, want %q", got, ids)
		}
		var fromYAML, fromJSON Craft
		y, err := yaml.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		j, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(y, &fromYAML); err != nil || fromYAML != in {
			t.Errorf("YAML %q reads back as %+v, %v", y, fromYAML, err)
		}
		if err := json.Unmarshal(j, &fromJSON); err != nil || fromJSON != in {
			t.Errorf("JSON %s reads back as %+v, %v", j, fromJSON, err)
		}
	}
	j, _ := json.Marshal(Craft{Model: "a", Models: NewModelList("a", "b")})
	if want := `{"model":"a","models":["a","b"]}`; string(j) != want {
		t.Errorf("JSON = %s, want %s", j, want)
	}
	for _, doc := range []string{`{"models":[]}`, `{"models":null}`} {
		var fromJSON, fromYAML Craft
		if err := json.Unmarshal([]byte(doc), &fromJSON); err != nil || fromJSON != (Craft{}) {
			t.Errorf("JSON %s reads as %+v, %v", doc, fromJSON, err)
		}
		if err := yaml.Unmarshal([]byte(doc), &fromYAML); err != nil || fromYAML != (Craft{}) {
			t.Errorf("YAML %s reads as %+v, %v", doc, fromYAML, err)
		}
	}
	var c Craft
	if yaml.Unmarshal([]byte("models: a"), &c) == nil || json.Unmarshal([]byte(`{"models":"a"}`), &c) == nil {
		t.Error("a scalar reads as a list")
	}
}

func TestCraftYAMLLeavesOutTheFilledModel(t *testing.T) {
	got, err := yaml.Marshal(Crafts{Coder: Craft{Model: "a", Access: "p", Models: NewModelList("a", "b")}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "coder:\n    access: p\n    models:\n        - a\n        - b\n"; string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestCraftWithoutModelsEncodesAsBefore(t *testing.T) {
	c := Crafts{Coder: Craft{Model: "m", Access: "p", Effort: "high", MaxOutputTokens: 5}, Review: Craft{Model: "r"}}
	y, err := yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if want := "coder:\n    model: m\n    access: p\n    effort: high\n    max_output_tokens: 5\nreview:\n    model: r\n"; string(y) != want {
		t.Errorf("YAML:\n%s\nwant:\n%s", y, want)
	}
	j, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"coder":{"model":"m","access":"p","effort":"high","max_output_tokens":5},"review":{"model":"r"},"senior-review":{},"security-review":{},"merge-judge":{}}`; string(j) != want {
		t.Errorf("JSON = %s\nwant %s", j, want)
	}
}

func TestInheritedModelAndListMoveTogether(t *testing.T) {
	list := NewModelList("a", "b")
	c := Crafts{Coder: Craft{Model: "a", Models: list}, MergeJudge: Craft{Model: "m"}, TestSelector: Craft{Models: NewModelList("x", "y")}}
	for name, want := range map[string]Craft{
		CraftReview:       {Model: "a", Models: list},
		CraftMergeJudge:   {Model: "m"},
		CraftTestSelector: {Models: NewModelList("x", "y")},
	} {
		if got := c.Inherited(name); got != want {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
}

func TestRepositoryCraftModelsIsIgnoredWithANote(t *testing.T) {
	doc := []byte(liftFileHead + "agent: {crafts: {coder: {models: [a, b]}}}\n" + liftFileWorkflows)
	for name, run := range map[string]func([]byte, *ProjectRepos) (*Config, *Resolution, []Problem){"Resolve": Resolve, "ResolveDefaultBranch": ResolveDefaultBranch} {
		cfg, res, ps := run(doc, nil)
		if len(ps) > 0 {
			t.Fatalf("%s: refused: %v", name, ps)
		}
		if got := cfg.Agent.Crafts.Coder; got != (Craft{}) {
			t.Errorf("%s: a run carries %+v", name, got)
		}
		wantModelsNote(t, res.IgnoredKeys, "agent.crafts.coder.models")
	}
}

func TestLayerCraftModelsIsCleared(t *testing.T) {
	layer := mustLayer(t, liftLayerHead+"defaults: {agent: {crafts: {review: {model: m, models: [a, b]}}}}\n")
	if got := layer.Defaults.Agent.Crafts.Review; got != (Craft{Model: "m"}) {
		t.Errorf("the parsed layer keeps %+v", got)
	}
	wantModelsNote(t, layer.ignored, "defaults.agent.crafts.review.models")
}

func wantModelsNote(t *testing.T, notes []IgnoredKeyNote, path string) {
	t.Helper()
	if len(notes) != 1 || notes[0].Path != path || len(notes[0].Why) > 140 || !strings.HasSuffix(notes[0].Why, ".models in the local config") {
		t.Errorf("notes = %+v, want one for %s", notes, path)
	}
}
