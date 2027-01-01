package sensitivity

import "slices"

// MergeFloor is the paths that always need a person before a merge, in every
// project (D5461). It holds only what any repository has; Floor, which the
// reviews read, keeps Fugaro's own folders too.
func MergeFloor() []Pattern { return slices.Clone(mergeFloor) }

// Each `**/x/**` row matches x as a file or a folder at any depth, which is how
// the replay fence reads a path component.
var mergeFloor = []Pattern{
	{Name: "claude-dir", Match: "**/.claude/**", Category: Prompts},
	{Name: "claude-plugin", Match: "**/.claude-plugin/**", Category: Prompts},
	{Name: "claude-md", Match: "**/CLAUDE.md/**", Category: Prompts},
	{Name: "claude-local-md", Match: "**/CLAUDE.local.md/**", Category: Prompts},
	{Name: "agents-md", Match: "**/AGENTS.md/**", Category: Prompts},
	{Name: "skill-md", Match: "**/SKILL.md/**", Category: Prompts},
	// What a skill tells its agent to read beside it.
	{Name: "skill-text", Match: "**/skills/**/*.md", Category: Prompts},
	{Name: "mcp-config", Match: "**/.mcp.json/**", Category: Prompts},
	{Name: "review-brief", Match: "**/.fugaro/**", Category: Prompts},
	{Name: "repo-config", Match: "**/fugaro.yaml/**", Category: Prompts},

	{Name: "git-files", Match: "**/.git*/**", Category: CI},
	{Name: "github", Match: "**/.github/**", Category: CI},
	{Name: "circleci", Match: ".circleci/**", Category: CI},
	{Name: "buildkite", Match: ".buildkite/**", Category: CI},
	{Name: "jenkinsfile", Match: "Jenkinsfile", Category: CI},
	{Name: "travis", Match: ".travis.yml", Category: CI},
	{Name: "azure-pipelines", Match: "azure-pipelines.yml", Category: CI},
	{Name: "gitlab-ci", Match: ".gitlab-ci.yml", Category: CI},
	{Name: "bitbucket-pipelines", Match: "bitbucket-pipelines.yml", Category: CI},

	{Name: "security-policy", Match: "SECURITY.md", Category: Credentials},
}
