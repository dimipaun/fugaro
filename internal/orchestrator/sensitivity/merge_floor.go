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
	{Name: "agents-override-md", Match: "**/AGENTS.override.md/**", Category: Prompts},
	{Name: "gemini-md", Match: "**/GEMINI.md/**", Category: Prompts},
	{Name: "gemini-dir", Match: "**/.gemini/**", Category: Prompts},
	{Name: "codex-dir", Match: "**/.codex/**", Category: Prompts},
	{Name: "cursor-dir", Match: "**/.cursor/**", Category: Prompts},
	{Name: "cursor-rules", Match: "**/.cursorrules/**", Category: Prompts},
	{Name: "windsurf-dir", Match: "**/.windsurf/**", Category: Prompts},
	{Name: "windsurf-rules", Match: "**/.windsurfrules/**", Category: Prompts},
	{Name: "skill-md", Match: "**/SKILL.md/**", Category: Prompts},
	// A skill's agent reads and runs what lies beside its SKILL.md.
	{Name: "skills-dir", Match: "**/skills/**", Category: Prompts},
	{Name: "plugin-hooks", Match: "**/hooks/hooks.json", Category: Prompts},
	// shortcut: misses the agents and commands of a plugin in a folder of another
	// name, or at the root. A path alone cannot tell those from source folders.
	{Name: "plugin-agents", Match: "**/plugin/agents/**/*.md", Category: Prompts},
	{Name: "plugin-commands", Match: "**/plugin/commands/**/*.md", Category: Prompts},
	{Name: "plugins-agents", Match: "**/plugins/*/agents/**/*.md", Category: Prompts},
	{Name: "plugins-commands", Match: "**/plugins/*/commands/**/*.md", Category: Prompts},
	{Name: "mcp-config", Match: "**/.mcp.json/**", Category: Prompts},
	{Name: "review-brief", Match: "**/.fugaro/**", Category: Prompts},
	{Name: "repo-config", Match: "**/fugaro.yaml/**", Category: Prompts},

	{Name: "git-files", Match: "**/.git*/**", Category: CI},
	{Name: "github", Match: "**/.github/**", Category: CI},
	{Name: "circleci", Match: "**/.circleci/**", Category: CI},
	{Name: "buildkite", Match: "**/.buildkite/**", Category: CI},
	{Name: "jenkinsfile", Match: "**/Jenkinsfile/**", Category: CI},
	{Name: "jenkinsfiles", Match: "**/Jenkinsfile.*/**", Category: CI},
	{Name: "travis", Match: "**/.travis.yml/**", Category: CI},
	{Name: "azure-pipelines", Match: "**/azure-pipelines.yml/**", Category: CI},
	{Name: "azure-pipelines-yaml", Match: "**/azure-pipelines.yaml/**", Category: CI},
	{Name: "azure-pipelines-dir", Match: "**/.azure-pipelines/**", Category: CI},
	{Name: "drone", Match: "**/.drone.yml/**", Category: CI},
	{Name: "woodpecker-dir", Match: "**/.woodpecker/**", Category: CI},
	{Name: "woodpecker", Match: "**/.woodpecker*/**", Category: CI},
	{Name: "appveyor", Match: "**/appveyor.yml/**", Category: CI},
	{Name: "appveyor-dot", Match: "**/.appveyor.yml/**", Category: CI},
	{Name: "cloudbuild", Match: "**/cloudbuild.yaml/**", Category: CI},
	{Name: "cloudbuild-yml", Match: "**/cloudbuild.yml/**", Category: CI},
	{Name: "bitbucket-pipelines", Match: "**/bitbucket-pipelines.yml/**", Category: CI},

	// It names who must review, which the landing gate relies on.
	{Name: "codeowners", Match: "**/CODEOWNERS/**", Category: Guards},
	{Name: "security-policy", Match: "**/SECURITY.md/**", Category: Credentials},
}
