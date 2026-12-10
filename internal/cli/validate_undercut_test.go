package cli

//fugaro:labels validate

import (
	"testing"
)

// undercutCheckout is a checkout of a project whose owner priced a catalog
// model by hand: the route claims the deepseek models the built-in catalog
// prices, and the cache read the file sets is the caller's — 0.0042 of a 0.14
// input is $0.000588 per million tokens, below the $0.002 the catalog's
// cheapest zdr endpoint charges for the same dimension.
func undercutCheckout(t *testing.T, cacheRead string) (out, errOut string, err error) {
	t.Helper()
	f := newCloudFixture(t)
	isolateCache(t)
	f.appendConfig(t, "providers:\n  openrouter:\n    kind: anthropic-compat\n    base_url: https://openrouter.ai/api\n    auth: bearer\n    secret: openrouter-api-key\n    models: [\"deepseek/*\"]\n"+
		"model_prices:\n  deepseek/deepseek-v4.1-flash: { input_per_m: 0.14, output_per_m: 0.42, cache_read: "+cacheRead+" }\n")
	repo := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: github }\nbudget: { mode: enforce, per_run_usd: 2 }\n" +
		"agent:\n  model: claude-sonnet-5-5\n  models: { reviewer: claude-opus-5-5, background: claude-haiku-4-5 }\n" +
		"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	layerCheckout(t, f, repo)
	return execute(t, "validate")
}
