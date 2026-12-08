package config

import (
	"strings"
	"testing"
)

// cascadeYAML is a valid `agent.auth: cascade` file: the credential cascade
// of docs/credentials-service (D133, D150) asked for by a repository, with
// the budget mode on, which is the one shape a cascade workflow may have.
const cascadeYAML = `
version: 1
project: aurora
git: { provider: github }
agent:
  auth: cascade
budget:
  mode: observe
  per_run_usd: 2
workflows:
  server:
    commands:
      build: ./gradlew assemble
      test: ./gradlew test
`

// TestValidateDropsTheRetiredCascadeAuth is X2's reading of Task C1.1's red
// step in release 2: `cascade` is still one of the values AgentAuths holds —
// the vocabulary the migration reads — but a repository's file may no longer
// choose its auth (R3), so a file that writes `agent.auth: cascade` resolves
// with the auth dropped to the default and is refused on the default branch.
// The file as written is still judged, so a misspelt value is still refused at
// agent.auth; a valid one is dropped and decides nothing.
func TestValidateDropsTheRetiredCascadeAuth(t *testing.T) {
	if !KnownAgentAuth(AuthCascade) {
		t.Fatalf("KnownAgentAuth(%q) = false: AgentAuths is the vocabulary the migration reads", AuthCascade)
	}
	cfg, problems := Parse([]byte(cascadeYAML))
	if len(problems) > 0 {
		t.Fatalf("a cascade file was refused at parse time: %s", problemsText(problems))
	}
	if cfg.Agent.Auth == AuthCascade {
		t.Fatalf("agent.auth = %q, want it dropped: the file may no longer choose its auth", cfg.Agent.Auth)
	}
	if _, _, ps := ResolveDefaultBranch([]byte(cascadeYAML), nil); !RefusesRetiredKeys(ps) {
		t.Fatalf("a default branch's cascade file is not refused: %v", ps)
	}
}

// TestLayerRefusesTheRetiredCascadeAuth: a project layer's defaults may not
// set agent.auth either (R3, X2). The key is retired in a layer as it is in a
// repository's file, so a layer that writes it is refused at the path the
// layer writes, whatever value it holds — including the cascade a release-1
// installation set everywhere.
func TestLayerRefusesTheRetiredCascadeAuth(t *testing.T) {
	const text = `version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  agent:
    auth: cascade
`
	_, ps := ParseProjectLayer([]byte(text), LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if got := problemsText(ps); !strings.Contains(got, "defaults.agent.auth") {
		t.Fatalf("a layer defaulting agent.auth to cascade was not refused at defaults.agent.auth: %s", got)
	}
}

// TestCascadeProviderPinIsNotJudgedByTheAuth (the owner's ruling of
// 2026-11-28): a model is served by the provider the project's routing names,
// and a repository's own auth does not decide whether it may pin one. A
// cascade run's provider route carries the credential the cascade chose — the
// gateway attaches it — so a provider-served pin is admitted here like any
// other, and the routing table's chain is what decides whether the call may go
// out. The check that refused it under a non-api-key auth is gone.
func TestCascadeProviderPinIsNotJudgedByTheAuth(t *testing.T) {
	providers := map[string]ModelProvider{"openrouter": okProvider()}
	pins := ModelRoles{Coder: "deepseek/deepseek-v4-flash", Reviewer: "claude-opus-5-5", Background: "claude-haiku-4-5"}
	for _, auth := range []string{"", AuthCascade, "vertex", "oauth"} {
		a := Agent{Auth: auth, Models: pins}
		if got := problemsText(CheckProviderPolicy(a, nil, "dimipaun/fugaro", providers, providerPrices(t))); got != "" {
			t.Errorf("auth %q: a provider-served pin was refused: %s", auth, got)
		}
		if got := problemsText(CheckProviderGateway(a, "", providers, "enforce")); got != "" {
			t.Errorf("auth %q: a provider-served pin was refused under enforce: %s", auth, got)
		}
	}
}
