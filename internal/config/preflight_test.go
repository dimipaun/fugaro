package config

import (
	"slices"
	"strings"
	"testing"
)

func TestPreflightUnion(t *testing.T) {
	project := func(items ...string) []PreflightCommand { return preflightOf(SourceProject, items...) }
	repo := func(items ...string) []PreflightCommand { return preflightOf(SourceRepo, items...) }
	for _, tc := range []struct {
		name       string
		layer      *ProjectRepos
		repository []string
		want       []PreflightCommand
	}{
		{"both", &ProjectRepos{Preflight: []string{"a", "b"}}, []string{"c"}, append(project("a", "b"), repo("c")...)},
		{"a repeat across lists", &ProjectRepos{Preflight: []string{"a", "b"}}, []string{"b", "c"}, append(project("a", "b"), repo("c")...)},
		{"a repeat within one", &ProjectRepos{Preflight: []string{"a", "a"}}, nil, project("a")},
		{"an empty repository list", &ProjectRepos{Preflight: []string{"a"}}, []string{}, project("a")},
		{"the repository alone", &ProjectRepos{}, []string{"c"}, repo("c")},
		{"no layer", nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{Layer: tc.layer}
			got := c.Preflight(Workflow{Commands: Commands{Preflight: tc.repository}})
			if !slices.Equal(got, tc.want) {
				t.Errorf("Preflight = %v, want %v", got, tc.want)
			}
		})
	}
}

func preflightOf(source string, items ...string) []PreflightCommand {
	var out []PreflightCommand
	for _, run := range items {
		out = append(out, PreflightCommand{Source: source, Run: run})
	}
	return out
}

func TestPreflightLayerKey(t *testing.T) {
	l := mustLayer(t, layerHead+"preflight: [git lfs version]\n")
	if !slices.Equal(l.Preflight, []string{"git lfs version"}) {
		t.Errorf("Preflight = %q", l.Preflight)
	}
	if sch := compileABSchema(t, "project-repos.schema.json"); !abSchemaAccepts(t, sch, layerHead+"preflight: [git lfs version]\n") {
		t.Error("the schema refuses the key the decoder reads")
	}
	for _, tc := range []struct{ text, want string }{
		{"preflight: git lfs version\n", "preflight: must be a list of commands"},
		{"preflight: 1\n", "preflight: must be a list of commands"},
		{"preflight: {a: ~}\n", "preflight: must be a list of commands"},
		{"preflight: [a, \"  \"]\n", "preflight[1]"},
		{"preflight: [a, ~]\n", "preflight[1]"},
		{"defaults:\n  preflight: [a]\n", "defaults.preflight"},
	} {
		if got := layerProblems(t, layerHead+tc.text); !strings.Contains(got, tc.want) {
			t.Errorf("%q: problems %q, want one containing %q", tc.text, got, tc.want)
		}
		if abSchemaAccepts(t, compileABSchema(t, "project-repos.schema.json"), layerHead+tc.text) {
			t.Errorf("%q: the schema accepts it", tc.text)
		}
	}
}
