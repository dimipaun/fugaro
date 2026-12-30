package schemas_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// An editor and CI read the schemas, so they hold a craft's skill list to the
// loader's own name shape and length.
func TestCraftSkillsSchemaAgreesWithTheLoader(t *testing.T) {
	var ten []string
	for i := range config.MaxCraftSkills {
		ten = append(ten, fmt.Sprintf("s%d", i))
	}
	for name, list := range map[string][]string{
		"one": {"edge-review"}, "a plugin's": {"project:go-style"}, "ten": ten, "none": {},
		"eleven": append(slices.Clone(ten), "last"), "a space": {"edge review"},
		"two colons": {"a:b:c"}, "a long half": {strings.Repeat("a", 65)}, "a line break": {"a\nb"},
	} {
		t.Run(name, func(t *testing.T) {
			want := len(config.CraftSkillProblems("agent.crafts", map[string][]string{config.CraftCoder: list})) == 0
			items := make([]any, len(list))
			for i, s := range list {
				items[i] = s
			}
			agent := map[string]any{"crafts": map[string]any{"coder": map[string]any{"skills": items}}}
			repo := yamlInstance(t, []byte("version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  default:\n    commands: { build: make, test: make test }\n")).(map[string]any)
			repo["agent"] = agent
			layer := yamlInstance(t, []byte("version: 1\nproject: aurora\ngcp_project: proj-1234\n")).(map[string]any)
			layer["defaults"] = map[string]any{"agent": agent}
			for file, doc := range map[string]any{"fugaro.schema.json": repo, "project-repos.schema.json": layer} {
				if err := compile(t, file).Validate(doc); (err == nil) != want {
					t.Errorf("%s: accepted = %v, the loader's answer is %v: %v", file, err == nil, want, err)
				}
			}
		})
	}
}
