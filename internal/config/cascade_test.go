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
// step in release 2: a repository's file may no longer choose its auth (R3), so
// a file that writes `agent.auth: cascade` is refused on the default branch.
// The file as written is still judged, so a misspelt value is still refused at
// agent.auth, and the drop itself is TestRetiredAuthIsDroppedOnEveryRef's
// (RA20).
func TestValidateDropsTheRetiredCascadeAuth(t *testing.T) {
	if _, problems := Parse([]byte(cascadeYAML)); len(problems) > 0 {
		t.Fatalf("a cascade file was refused at parse time: %s", problemsText(problems))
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
// out. The check that refused it under a non-api-key auth is gone, and so is
// the auth that could have carried one (RA20).
func TestCascadeProviderPinIsNotJudgedByTheAuth(t *testing.T) {
	providers := map[string]ModelProvider{"openrouter": okProvider()}
	a := Agent{Models: ModelRoles{Coder: "deepseek/deepseek-v4-flash", Reviewer: "claude-opus-5-5", Background: "claude-haiku-4-5"}}
	if got := problemsText(CheckProviderPolicy(a, nil, "dimipaun/fugaro", providers, providerPrices(t))); got != "" {
		t.Errorf("a provider-served pin was refused: %s", got)
	}
	if got := problemsText(CheckProviderGateway(a, "", providers, "enforce")); got != "" {
		t.Errorf("a provider-served pin was refused under enforce: %s", got)
	}
}
