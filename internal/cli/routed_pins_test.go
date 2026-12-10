package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

// routedPinsProject is a project config whose switch routes claude-sonnet-5-5
// through one entry, priced only under the canonical ID: the route's own ID
// (anthropic/claude-sonnet-5.5) has no row, so every pin the switch rewrites is
// a model the run cannot price.
const routedPinsProject = `budget: { mode: enforce, per_run_usd: 5 }
providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["anthropic/claude-sonnet-5.5"]
    allow_data_to: ["acme/app"]
model_prices:
  "claude-sonnet-5-5": { input_per_m: 3, output_per_m: 15 }
`

// validateOnlyAgentModel runs validate over a file that names one Claude model
// and nothing else: agent.model answers for the coder and the reviewer both
// (config.Agent.ModelFor), and no background is written, so a run derives the
// background from the coder.
func validateOnlyAgentModel(t *testing.T, via string) (string, string, error) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	projectRouting(t, routedPinsProject+"routing:\n  claude:\n    via: "+via+"\n    models: [claude-sonnet-5-5]\n")
	inCheckoutOf(t, "acme/app")
	const agent = "agent:\n  model: claude-sonnet-5-5\nworkflows:"
	return execute(t, "validate", writeConfig(t, strings.Replace(cliMinimalYAML, "workflows:", agent, 1)))
}
