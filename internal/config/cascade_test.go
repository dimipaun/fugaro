package config

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/policy"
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
// Nothing below the drop reads the value, a misspelling included: the key is
// gone before the file is validated, so no value of it is judged.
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

// TestCascadeRefusedWithBudgetOff is the gateway rule a cascade workflow is
// held to: its calls are made by the gateway, so the mode the run has to be one
// this release accounts under, and a word that is not is refused, naming what
// it read. observe and enforce both pass: the cascade needs the gateway to be
// on, not enforcing, because what the gateway does for a cascade run is carry
// the run's credential and its accounting (D143), not cap a provider's dollars.
//
// An unset mode passes as well, and that is the flip AB2 makes here (D3010): a
// mode left unwritten is observe, and observe carries a cascade run's calls
// exactly as enforce does (runner.GatewayOn answers true in every mode, AB1b).
// The empty mode used to be refused as the off it was read as, which refused
// every cascade workflow of an installation that writes no mode — the state
// `fugaro setup` leaves behind. The word that was a mode until this release is
// refused with the one text every door refuses it with (D3022); no document a
// run reads can carry it any more (AB8a: the node's migration is the only
// reader that tolerates it), so that row is the rule's own answer rather than a
// state a repository reaches.
//
// mode is the run's *effective* mode (policy.Merge over the ceiling and the
// file), which is why this is a function of a mode rather than a rule inside
// Validate: a file that writes no budget under an installation whose ceiling
// enforces is a cascade workflow whose gateway is on.
//
// Mutation (run, restored): rank the removed word in policy.ValidMode again —
// the "off" row is accepted and fails, for a run the gateway rule used to
// refuse.
func TestCascadeRefusedWithBudgetOff(t *testing.T) {
	a := Agent{Auth: AuthCascade}
	got := problemsText(CheckCascadeGateway(a, "off"))
	if !strings.Contains(got, "agent.auth") || !strings.Contains(got, "off") {
		t.Errorf("the removed word was not refused at the key that carries it: %s", got)
	}
	if !strings.Contains(got, policy.ModeOffRefusal) {
		t.Errorf("the refusal does not carry the one text every door refuses the word with (%q): %s", policy.ModeOffRefusal, got)
	}
	for _, mode := range []string{"", "observe", "enforce"} {
		if got := problemsText(CheckCascadeGateway(a, mode)); got != "" {
			t.Errorf("mode %q: refused, want accepted: %s", mode, got)
		}
	}
	// Another auth is not this rule's business, whatever the mode.
	for _, auth := range []string{"vertex", "api-key", "oauth"} {
		if got := problemsText(CheckCascadeGateway(Agent{Auth: auth}, "off")); got != "" {
			t.Errorf("auth %q: refused by the cascade rule: %s", auth, got)
		}
	}
}

// TestCascadeRefusedWithAllowPublic is D130's carry-over, from the held
// OAuth reviewer-stage plan (its P6): a follow-up run on a public repository
// is one a commenter who can push branches can steer, and the cascade is the
// auth whose whole point is a shared subscription credential behind it, so
// `followup.allow_public: true` and `agent.auth: cascade` are refused
// together, at the key that has to go. The same allow_public under any other
// auth stays valid: this is a rule about the pair, not about public
// follow-ups.
//
// In release 2 a repository's file may no longer choose its auth (R3), so the
// pair is built in Go rather than parsed out of a file: the rule is read where
// a config carries the auth, which today is this package's own construction.
//
// Mutation (run, restored): drop validateCascadeFollowup's cascade call — the
// refusal's key, "allow_public" and "cascade" all disappear with it. Mutation
// (make it refuse allow_public for every auth instead of only the cascade):
// the negative rows fail, naming the auth the rule has no business refusing.
func TestCascadeRefusedWithAllowPublic(t *testing.T) {
	got := problemsText(validateCascadeFollowup(Agent{Auth: AuthCascade}, Followup{AllowPublic: true}))
	if !strings.Contains(got, "followup.allow_public") {
		t.Fatalf("cascade with followup.allow_public was not refused at followup.allow_public: %s", got)
	}
	for _, want := range []string{"allow_public", "cascade"} {
		if !strings.Contains(got, want) {
			t.Errorf("the refusal does not name %q: %s", want, got)
		}
	}
	for _, auth := range []string{"", "vertex", "api-key", "oauth"} {
		if got := problemsText(validateCascadeFollowup(Agent{Auth: auth}, Followup{AllowPublic: true})); got != "" {
			t.Errorf("auth %q with followup.allow_public was refused: %s", auth, got)
		}
	}
	if got := problemsText(validateCascadeFollowup(Agent{Auth: AuthCascade}, Followup{})); got != "" {
		t.Errorf("the cascade auth with no allow_public was refused: %s", got)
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
