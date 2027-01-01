package cli

//fugaro:labels models

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// modelsWriteExtra is what the models writes' fixture appends to the project
// config: one route whose models and allow_data_to are block sequences (a flow
// collection is one yamledit refuses to splice — the same refusal `settings set
// --add` has — and these tests need edits that land), the owner's own
// model_prices, an allow-list, a comment above the route, and two recorded
// repositories.
const modelsWriteExtra = `
# the owner's route: the catalog prices the deepseek models it claims
providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    route_fee_pct: 5
    models:
      - deepseek/*
      - vendor/model-x
    allow_data_to:
      - owner/repo-a
model_prices:
  vendor/model-x:
    input_per_m: 1
    output_per_m: 2
  vendor/model-y:
    input_per_m: 3
    output_per_m: 4
budget:
  mode: enforce
  per_run_usd: 10
  allowed_models:
    - claude-sonnet-5-5
    - deepseek/deepseek-v4-flash
    - vendor/model-x
repos:
  owner/repo-a: {}
  owner/repo-b: {}
`

// modelsWriteRoutedExtra is modelsWriteExtra plus the routing table the dry
// run's unchanged case needs: a project that publishes a table reaches its
// models by that table and by nothing else (R1), so the entry is what makes
// `vendor/model-x` a model the file carries end to end — claimed, priced,
// allowed and routed — and the add that names it a change that writes nothing.
const modelsWriteRoutedExtra = modelsWriteExtra + `
model_routing:
  - match: vendor/model-x
    chain:
      - {kind: provider, provider: openrouter, admit: [owner/repo-a]}
`

// modelsWritePinnedExtra is modelsWriteExtra plus the table a project whose own
// checkout pins models has to carry: R22's rule is that every model a run can
// call has an entry, so a project that routes by a table carries one for each
// model modelsWriteRepoYAML pins, and an add of a model beside them is a change
// the table's own checks pass.
const modelsWritePinnedExtra = modelsWriteExtra + `
model_routing:
  - match: deepseek/deepseek-v4-flash
    chain:
      - {kind: provider, provider: openrouter, admit: [owner/repo-a]}
  - match: claude-sonnet-5-5
    chain:
      - {kind: anthropic, admit: [owner/repo-a]}
`

// modelsWriteNoBudgetExtra is the same route with no budget block at all, for
// the rule that an absent budget.allowed_models stays absent (D786).
const modelsWriteNoBudgetExtra = `
providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models:
      - deepseek/*
    allow_data_to:
      - owner/repo-a
repos:
  owner/repo-a: {}
`

// modelsWriteHome is the writes' fixture: project aurora in a config home of
// its own, with modelsWriteExtra appended, and no coding-agent marker set, so a
// write that is meant to land is not refused by the session the test binary
// happens to run in. It returns the config home and the selected project
// config's path.
func modelsWriteHome(t *testing.T) (home, path string) {
	t.Helper()
	return modelsWriteHomeWith(t, modelsWriteExtra)
}

// modelsWriteHomeWith is modelsWriteHome with the caller's own YAML appended to
// the project config.
func modelsWriteHomeWith(t *testing.T, extra string) (home, path string) {
	t.Helper()
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
	home = settingsFixture(t, extra)
	return home, os.Getenv("FUGARO_CONFIG")
}

// modelsWriteRepoYAML is a repository's own file: a provider coder, a Claude
// reviewer and an api-key run, the shape a `models use` write is judged on.
const modelsWriteRepoYAML = `version: 1
project: aurora
git:
  provider: github
agent:
  models:
    coder: deepseek/deepseek-v4-flash
    reviewer: claude-sonnet-5-5
workflows:
  web:
    commands:
      test: go test ./...
      build: go build ./...
`

// modelsWriteRepoPins is a repository's own file pinning the caller's models:
// the shape `models rm`'s warning is read off. An empty model leaves that key
// out, so a file may pin one role and nothing else.
func modelsWriteRepoPins(coder, reviewer, background, vision string) string {
	models := ""
	for _, r := range []struct{ key, model string }{
		{"coder", coder}, {"reviewer", reviewer}, {"background", background}, {"vision", vision},
	} {
		if r.model != "" {
			models += "    " + r.key + ": " + r.model + "\n"
		}
	}
	return `version: 1
project: aurora
git:
  provider: github
agent:
  models:
` + models + `workflows:
  web:
    commands:
      test: go test ./...
      build: go build ./...
`
}

// modelsWriteCheckout remembers a checkout of repo carrying fugaroYAML, the way
// this machine remembers a clone: the repository's own file under the checkout
// directory, recorded for the project. It is not a git repository — a test that
// needs one makes its own (modelsWriteGitCheckout).
func modelsWriteCheckout(t *testing.T, home, repo, fugaroYAML string) string {
	t.Helper()
	settingsInLayersProject(t)
	dir := filepath.Join(home, "checkouts", strings.ReplaceAll(repo, "/", "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fugaro.yaml")
	// The models the file writes are lifted (S1, D3237): config.Resolve drops
	// them, so they are published as aurora's project layer — the copy these
	// reads load (modelsLayer) — and the file is anchored to the project it
	// names, which is what makes it apply.
	if err := os.WriteFile(path, []byte(publishFilePinsHere(t, fugaroYAML)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := localcfg.RecordCheckout(os.Getenv, "aurora",
		localcfg.CheckoutIdentity{Provider: "github", Repo: repo}, dir, time.Now(), checkoutTempRoots()); err != nil {
		t.Fatal(err)
	}
	return path
}

// modelsWriteGitCheckout is modelsWriteCheckout for a real git checkout, with
// the process's working directory moved into it: a `models use` about the
// checkout the working directory is in, and the test that the write is never a
// commit, both need one.
func modelsWriteGitCheckout(t *testing.T, repo, fugaroYAML string) string {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/"+repo+".git")
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(fugaroYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "the repository's files")
	t.Chdir(dir)
	return filepath.Join(dir, "fugaro.yaml")
}

// modelsWriteLocalConfig parses the fixture's project config as the loader
// reads it, so a test asserts on what the file means and not only on its text.
func modelsWriteLocalConfig(t *testing.T, path string) *localcfg.Config {
	t.Helper()
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatalf("%s does not load after the write: %v", path, err)
	}
	return lc
}
