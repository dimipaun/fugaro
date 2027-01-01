package sensitivity_test

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
)

func mergeCovers(path string, rows []sensitivity.Pattern) bool {
	return len(sensitivity.Match([]string{path}, rows)) > 0
}

func TestMergeFloorHoldsNoFolderOfFugaros(t *testing.T) {
	for _, row := range sensitivity.MergeFloor() {
		if msg := row.Validate(); msg != "" {
			t.Errorf("%s: %s", row.Name, msg)
		}
	}
	for _, path := range []string{
		"internal/creds/a.go", "internal/orchestrator/a.go", "ee/a.go", "mobile/a.ts",
		"console/src/main/a.ts", "deploy/terraform/a.tf", "images/Dockerfile", "plugin/hooks/a.md",
		"scripts/release.sh", "website/package.json", "docs/pending-workflows/a.yml",
		"src/main.go", "README.md",
	} {
		if mergeCovers(path, sensitivity.MergeFloor()) {
			t.Errorf("%s needs a person in every project", path)
		}
	}
}

func TestMergeFloorCoversNestedAgentInstructions(t *testing.T) {
	for _, path := range []string{
		"CLAUDE.md", "a/b/CLAUDE.md", "a/claude.md", "a/CLAUDE.local.md", "a/AGENTS.md",
		"a/.claude/rules/x.md", "a/.claude", "a/.claude-plugin/p.json", "a/.mcp.json",
		"SKILL.md", "a/b/SKILL.md", "a/skills/x/reference/y.md",
		"a/.fugaro/x.yaml", "a/fugaro.yaml", ".gitignore", "a/.gitattributes", "a/.github/workflows/ci.yml",
		"SECURITY.md", ".circleci/config.yml", ".buildkite/pipeline.yml", "Jenkinsfile", ".travis.yml",
		"azure-pipelines.yml", ".gitlab-ci.yml", "bitbucket-pipelines.yml",
	} {
		if !mergeCovers(path, sensitivity.MergeFloor()) {
			t.Errorf("%s does not need a person", path)
		}
	}
}

// The categories a person always reads, by every file that belongs to one, in any
// folder and any letter case.
func TestMergeFloorCoversEachCategory(t *testing.T) {
	for _, path := range []string{
		"SECURITY.md", "docs/SECURITY.md", ".github/SECURITY.md", "CODEOWNERS", "docs/CODEOWNERS", ".github/CODEOWNERS",
		"CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", "AGENTS.override.md", "GEMINI.md", ".mcp.json",
		".claude/settings.json", ".cursorrules", ".cursor/rules/a.mdc", ".gemini/settings.json", ".codex/config.toml",
		".windsurfrules", ".windsurf/rules/a.md", ".github/copilot-instructions.md",
		".claude-plugin/plugin.json", "skills/x/SKILL.md", "skills/x/scripts/run.py", "skills/x/data.json", "hooks/hooks.json",
		"plugin/agents/a.md", "plugin/commands/a.md", "plugins/x/agents/a.md", "plugins/x/commands/a.md",
		"fugaro.yaml", ".fugaro/recipes/a.yaml",
		".github/workflows/ci.yml", ".gitlab-ci.yml", "bitbucket-pipelines.yml", ".circleci/config.yml", ".buildkite/pipeline.yml", ".travis.yml",
		"Jenkinsfile", "Jenkinsfile.release", "azure-pipelines.yml", "azure-pipelines.yaml", ".azure-pipelines/a.yml", ".drone.yml",
		".woodpecker.yml", ".woodpecker.yaml", ".woodpecker/a.yml", "appveyor.yml", ".appveyor.yml", "cloudbuild.yaml", "cloudbuild.yml",
	} {
		for _, p := range []string{path, "a/b/" + path, strings.ToUpper(path), "a/" + strings.ToLower(path)} {
			if !mergeCovers(p, sensitivity.MergeFloor()) {
				t.Errorf("%s does not need a person", p)
			}
		}
	}
	for _, path := range []string{
		"agents/a.md", "commands/a.md", "src/agents/a.go", "src/commands/a.md", "plugin/src/a.ts", "plugins/x/a.ts", "plugin/agents/a.go",
		"hooks/useThing.ts", "src/skills.go", "src/security.go", "docs/jenkins.md", "src/codeowners.go", "docs/agents-guide.md",
		"src/cursor/a.go", "src/codex/a.go", "deploy/cloudbuild/a.tf", "docs/gemini.txt", "Makefile",
	} {
		if mergeCovers(path, sensitivity.MergeFloor()) {
			t.Errorf("%s needs a person in every project", path)
		}
	}
}

// Every row of Floor is in the merge floor or written in this repository's own
// fugaro.yaml, so nothing the floor covers merges here without a person.
func TestThisRepositoryCoversTheWholeFloor(t *testing.T) {
	data, err := os.ReadFile("../../../fugaro.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, problems := config.Parse(data)
	if len(problems) > 0 || cfg.Security == nil {
		t.Fatalf("fugaro.yaml has no readable security block: %v", problems)
	}
	own := map[string]bool{}
	for _, row := range cfg.Security.Patterns {
		own[row.Match] = true
	}
	sample := strings.NewReplacer("**", "a/b", "*", "x")
	for _, row := range sensitivity.Floor() {
		if !own[row.Match] && !mergeCovers(sample.Replace(row.Match), sensitivity.MergeFloor()) {
			t.Errorf("fugaro.yaml has no security row for %s (%s)", row.Match, row.Name)
		}
	}
}
