// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See ee/LICENSE for the terms.

package ab

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/routing"
)

// The fixtures are the owner's side of the checks: a provider route that
// claims deepseek/* and names the sandbox repository, a project routing table
// whose chains reach that repository, a table that prices the challenger, and a
// repository whose coder is a Claude model under an enforced budget. That is
// the shape D556 admits a challenger in; every test below changes one thing
// about it and reads the refusal.
const (
	admitRepo       = "acme/sandbox"
	admitOtherRepo  = "acme/other"
	admitChampion   = "claude-sonnet-5-5"
	admitChallenger = "deepseek/chat-x"
	admitClaudeAlt  = "claude-opus-5-5"
)

func admitProviders() map[string]config.ModelProvider {
	return map[string]config.ModelProvider{"openrouter": {
		Kind: config.ModelProviderKind, BaseURL: "https://openrouter.ai/api", Auth: "bearer",
		Secret: "openrouter-api-key", Models: []string{"deepseek/*"}, AllowDataTo: []string{admitRepo},
	}}
}

// admitProvidersClosed is the same route with allow_data_to naming another
// repository: the owner opened the provider, but not to this repository's code
// (F18).
func admitProvidersClosed() map[string]config.ModelProvider {
	ps := admitProviders()
	p := ps["openrouter"]
	p.AllowDataTo = []string{admitOtherRepo}
	ps["openrouter"] = p
	return ps
}

func admitPrices() *pricing.Table {
	return &pricing.Table{Models: map[string]pricing.Model{
		admitChallenger: {ID: admitChallenger, Rates: pricing.Rates{InputPerM: 1, OutputPerM: 2}},
	}}
}

// admitConfig is the repository's own file as the launch reads it: a GitHub
// repository whose coder is a Claude model and which writes no auth (a
// repository has none, F19), and no budget block at all — the mode and the
// allow-list are the project's, which is the ordinary shape (a file writes a
// budget block only to tighten one).
func admitConfig() config.Config {
	return config.Config{
		Git:   config.Git{Provider: gitprov.KindGitHub},
		Agent: config.Agent{Model: admitChampion},
	}
}

// admitPolicy is the run's own merge (internal/policy) for that file: the
// project config's enforce, and no allow-list written anywhere. It is the
// answer the runner re-reads at bootstrap, and the one Admit is given.
func admitPolicy() policy.Effective { return policy.Effective{Mode: policy.ModeEnforce} }

func admitLayer(challengers ...string) config.AB {
	return config.AB{Challengers: challengers}
}

// admitTable is the project's routing table as the launch reads it (RT4): the
// entry that matches the challenger's model reaches it by the route this
// repository is admitted to, and the Claude models by a source of their own. A
// repository the table serves reaches its models by that table and by nothing
// else (R1, R2), which is why it is the fixture's own shape.
func admitTable() routing.Table {
	return routing.Table{
		{Match: "deepseek/*", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter", Admit: []string{admitRepo}}}},
		{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindAnthropic, Admit: []string{admitRepo}}}},
	}
}

// admit is Admit with the fixtures above and no service-held key, which is the
// shape every test but the credentials service's own starts from.
func admit(cfg config.Config, layer config.AB, eff policy.Effective, providers map[string]config.ModelProvider, prices *pricing.Table) (string, bool, string) {
	return Admit(cfg, layer, admitRepo, admitTable(), eff, providers, prices, false)
}

// admitBridge is the same launch on a repository the table does not serve: the
// release-1 bridge (R25), where the arm every run from the default branch takes
// answers — a provider-served challenger is refused and a direct model passes
// to the gateway check behind it (R1, RA19).
func admitBridge(cfg config.Config, layer config.AB, eff policy.Effective, providers map[string]config.ModelProvider, prices *pricing.Table) (string, bool, string) {
	return Admit(cfg, layer, admitRepo, nil, eff, providers, prices, false)
}

// TestAdmitTakesTheFirstChallengerThatPasses is the happy path: the list is
// the owner's priority order, so the first model that clears every check is
// the one the pair runs, and the ones before it are skipped rather than
// ending the search.
func TestAdmitTakesTheFirstChallengerThatPasses(t *testing.T) {
	model, ok, why := admit(admitConfig(), admitLayer(admitChampion, "openai/gpt-9", admitChallenger, admitClaudeAlt),
		admitPolicy(), admitProviders(), admitPrices())
	if !ok || model != admitChallenger || why != "" {
		t.Fatalf("Admit = %q %v %q, want %q admitted with no reason", model, ok, why, admitChallenger)
	}
	// A well-formed Claude ID needs no provider, no allow_data_to and no
	// price row: the checks are about egress, and Claude goes direct. A
	// project layer cannot name one today — validateAB holds every challenger
	// to config.CheckModelPattern, which refuses a "claude-*" ID as a claim on
	// Claude models — so the challengers of a real installation are provider
	// models; the case is here because it is what the checks answer, and the
	// bare alias a layer *can* name is refused below (TestAdmitRefusesAlias).
	model, ok, why = admit(admitConfig(), admitLayer(admitClaudeAlt), admitPolicy(), nil, nil)
	if !ok || model != admitClaudeAlt || why != "" {
		t.Errorf("a direct model was refused: %q %v %q", model, ok, why)
	}
}

// TestAdmitReadsTheRunsMergedPolicy is the source of two of the answers: the
// budget mode and the allow-list are the run's own merge (internal/policy),
// not the repository file's budget block. A file that writes no mode is the
// ordinary shape — the mode lives in the project config — and a file that
// writes a looser one is only one of the layers, so the file's own block is
// never the answer. The mode is the bridge arm's question and the arm refuses a
// provider-served challenger before it is asked (R1, RA19), so what a file's
// block can no longer do is admit one on a bridge.
func TestAdmitReadsTheRunsMergedPolicy(t *testing.T) {
	if model, ok, why := admit(admitConfig(), admitLayer(admitChallenger), admitPolicy(), admitProviders(), admitPrices()); !ok || model != admitChallenger || why != "" {
		t.Errorf("a file with no mode, under a run that enforces: Admit = %q %v %q, want %q", model, ok, why, admitChallenger)
	}
	// The file observes; the project's ceiling is enforce and the merge takes
	// the stricter one.
	cfg := admitConfig()
	cfg.Budget = &config.Budget{Mode: policy.ModeObserve}
	if model, ok, why := admit(cfg, admitLayer(admitChallenger), admitPolicy(), admitProviders(), admitPrices()); !ok || model != admitChallenger || why != "" {
		t.Errorf("a file that observes under a run that enforces: Admit = %q %v %q, want %q", model, ok, why, admitChallenger)
	}
	// The same file on the bridge: the arm refuses the challenger whatever the
	// mode, so a file that observes admits nothing there either.
	eff := admitPolicy()
	eff.Mode = policy.ModeObserve
	if model, ok, why := admitBridge(cfg, admitLayer(admitChallenger), eff, admitProviders(), admitPrices()); ok || model != "" || why != ReasonNeedsAPIKey {
		t.Errorf("a file that observes on the bridge: Admit = %q %v %q, want no model and %q", model, ok, why, ReasonNeedsAPIKey)
	}
}

// TestAdmitRefusesAlias is the pin rule of a run under a budget, asked at
// launch: config.CheckPins refuses an alias coder ("opus is an alias: with a
// budget, name a model ID"), and a sampled run always has a budget (D573), so
// an alias challenger would be halted at bootstrap — after its daily pair slot
// and a job execution were spent. It is refused here instead, and it is the
// only Claude-direct challenger a layer can carry, since config.CheckModelPattern
// refuses a "claude-*" ID.
func TestAdmitRefusesAlias(t *testing.T) {
	for _, model := range []string{"opus", "sonnet", "haiku", "default", "best"} {
		if got, ok, why := admit(admitConfig(), admitLayer(model), admitPolicy(), admitProviders(), admitPrices()); ok || got != "" || why != ReasonVariant {
			t.Errorf("%s: Admit = %q %v %q, want no model and %q", model, got, ok, why, ReasonVariant)
		}
	}
	// The refusal is the alias rule and not a ":" variant alone: a "-latest"
	// pointer is an alias too, and the plain ID a run may name is not.
	if got, ok, why := admit(admitConfig(), admitLayer("claude-opus-5-5-latest"), admitPolicy(), nil, nil); ok || got != "" || why != ReasonVariant {
		t.Errorf("a -latest pointer: Admit = %q %v %q, want %q", got, ok, why, ReasonVariant)
	}
	if got, ok, why := admit(admitConfig(), admitLayer(admitClaudeAlt), admitPolicy(), nil, nil); !ok || got != admitClaudeAlt {
		t.Errorf("a plain Claude ID: Admit = %q %v %q, want it admitted", got, ok, why)
	}
}

// TestAdmitRefusesUnroutedChallenger is the egress rule of D556 and F18: a
// challenger reaches only a provider the repository could already use, so a
// model no route serves, or one whose route's allow_data_to does not name the
// repository, is refused rather than sent.
func TestAdmitRefusesUnroutedChallenger(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		providers   map[string]config.ModelProvider
	}{
		{"no provider claims it", "openai/gpt-9", admitProviders()},
		{"the route does not name the repository", admitChallenger, admitProvidersClosed()},
		// A variant of a model the route does not serve this repository is
		// unrouted, not a variant: the reason is asked in the policy's own
		// order, and where the code may go is the sharper truth about it.
		{"a variant of a model the route does not serve here", admitChallenger + ":free", admitProvidersClosed()},
	} {
		model, ok, why := admit(admitConfig(), admitLayer(tc.model), admitPolicy(), tc.providers, admitPrices())
		if ok || model != "" || why != ReasonUnrouted {
			t.Errorf("%s: Admit = %q %v %q, want no model and %q", tc.name, model, ok, why, ReasonUnrouted)
		}
	}
}

// TestAdmitRefusesUnpricedChallenger pins the price rule: the run's gateway
// charges every call from the table, so a model it cannot price is refused
// rather than guessed at. A table that prices the model admits it, which is
// what makes the refusal the price rule and not something else.
func TestAdmitRefusesUnpricedChallenger(t *testing.T) {
	empty := &pricing.Table{Models: map[string]pricing.Model{}}
	if model, ok, why := admit(admitConfig(), admitLayer(admitChallenger), admitPolicy(), admitProviders(), empty); ok || model != "" || why != ReasonUnpriced {
		t.Errorf("Admit = %q %v %q, want no model and %q", model, ok, why, ReasonUnpriced)
	}
	if model, ok, why := admit(admitConfig(), admitLayer(admitChallenger), admitPolicy(), admitProviders(), admitPrices()); !ok || model != admitChallenger || why != "" {
		t.Errorf("a priced challenger was refused: %q %v %q", model, ok, why)
	}
}

// TestAdmitRefusesDisallowedModel is the run's allow-list, which is the
// intersection the merge computes (internal/policy's intersectAllowList): a
// repository may only tighten the project's, so the list that answers is the
// one the run re-reads at bootstrap, and an entry a ceiling drops is not on
// it. The file's own list is not the answer — a file naming the challenger
// under a merge that leaves it out is refused here and at bootstrap, which is
// the pair slot and the job execution this check exists to save.
func TestAdmitRefusesDisallowedModel(t *testing.T) {
	eff := admitPolicy()
	eff.AllowedModels = []string{admitChampion}
	if model, ok, why := admit(admitConfig(), admitLayer(admitChallenger), eff, admitProviders(), admitPrices()); ok || model != "" || why != ReasonNotAllowed {
		t.Errorf("Admit = %q %v %q, want no model and %q", model, ok, why, ReasonNotAllowed)
	}
	eff.AllowedModels = []string{admitChampion, admitChallenger}
	if model, ok, why := admit(admitConfig(), admitLayer(admitChallenger), eff, admitProviders(), admitPrices()); !ok || model != admitChallenger || why != "" {
		t.Errorf("a listed challenger was refused: %q %v %q", model, ok, why)
	}
	cfg := admitConfig()
	cfg.Budget = &config.Budget{AllowedModels: []string{admitChallenger}}
	eff.AllowedModels = []string{admitChampion}
	if model, ok, why := admit(cfg, admitLayer(admitChallenger), eff, admitProviders(), admitPrices()); ok || model != "" || why != ReasonNotAllowed {
		t.Errorf("the file lists it and the merge does not: Admit = %q %v %q, want %q", model, ok, why, ReasonNotAllowed)
	}
}

// TestAdmitSkipsChampionModel pins D555: the pair differs in the coder model,
// so a challenger that is the champion's own coder is no challenger at all.
// It is skipped, not fatal — a list that names it first still finds the model
// behind it — and a list that names nothing else admits nothing.
func TestAdmitSkipsChampionModel(t *testing.T) {
	if model, ok, why := admit(admitConfig(), admitLayer(admitChampion, admitChallenger), admitPolicy(), admitProviders(), admitPrices()); !ok || model != admitChallenger {
		t.Errorf("Admit = %q %v %q, want the challenger behind the champion's own model", model, ok, why)
	}
	model, ok, why := admit(admitConfig(), admitLayer(admitChampion), admitPolicy(), admitProviders(), admitPrices())
	if ok || model != "" || why != ReasonChampionModel {
		t.Errorf("Admit = %q %v %q, want no model and %q", model, ok, why, ReasonChampionModel)
	}
}

// TestAdmitRefusesAProviderOnTheBridge pins the arm the bridge's answer is:
// where the table does not serve the repository, a provider-served challenger
// is refused whatever the budget mode — the arm every run from the default
// branch takes, kept once the credential read is gone (R1, RA19) — while a
// direct model needs none of it and is admitted under any mode.
func TestAdmitRefusesAProviderOnTheBridge(t *testing.T) {
	for _, mode := range []string{"", "off", policy.ModeObserve, policy.ModeEnforce} {
		eff := admitPolicy()
		eff.Mode = mode
		if model, ok, why := admitBridge(admitConfig(), admitLayer(admitChallenger), eff, admitProviders(), admitPrices()); ok || model != "" || why != ReasonNeedsAPIKey {
			t.Errorf("mode %q: Admit = %q %v %q, want no model and %q", mode, model, ok, why, ReasonNeedsAPIKey)
		}
	}
	eff := admitPolicy()
	eff.Mode = policy.ModeObserve
	if model, ok, why := admitBridge(admitConfig(), admitLayer(admitClaudeAlt), eff, admitProviders(), admitPrices()); !ok || model != admitClaudeAlt || why != "" {
		t.Errorf("a direct model under observe was refused: %q %v %q", model, ok, why)
	}
}

// TestAdmitReadsAnEmptyModeAsObserve: the mode handed to the provider check is
// read through the one vocabulary that answers what a mode string means
// (docs/always-a-budget/contract-mode.md, C1), so a merge that set no mode is
// observe and not off. Before the vocabulary this file read an empty mode as
// off, which is what this test goes red on. The answer is the gateway check's
// and the arm refuses a provider-served challenger before that check is
// reached (R1, RA19), so no reading of the mode admits one on a bridge.
func TestAdmitReadsAnEmptyModeAsObserve(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"", policy.ModeObserve},
		// The word that was a mode is a literal here: the constants that named
		// it are deleted (I1, D3009), and what this row holds it to is the
		// reading the vocabulary gives it (C1).
		{"off", policy.ModeObserve},
		{policy.ModeObserve, policy.ModeObserve},
		{policy.ModeEnforce, policy.ModeEnforce},
	} {
		if got := policyMode(policy.Effective{Mode: tc.mode}); got != tc.want {
			t.Errorf("policyMode(%q) = %q, want %q", tc.mode, got, tc.want)
		}
	}
	// The challenger's own answer under an empty mode on the bridge, where the
	// arm answers before the mode is asked, so the reading above is the one the
	// gateway check would be given and not the one that refuses here.
	eff := admitPolicy()
	eff.Mode = ""
	if model, ok, why := admitBridge(admitConfig(), admitLayer(admitChallenger), eff, admitProviders(), admitPrices()); ok || model != "" || why != ReasonNeedsAPIKey {
		t.Errorf("mode \"\": Admit = %q %v %q, want no model and %q", model, ok, why, ReasonNeedsAPIKey)
	}
}

// TestTheArmsAgentCarriesNoAuth: a challenger's arm is the run judged on the
// challenger's model in the coder slot and nothing else, so the agent a launch
// judges carries no auth. The layer below writes one on purpose and the file is
// made to write each retired value, so both halves are about the read being
// gone rather than about no value being set (F19, RA19): the launch's judged
// agent carries none, and the admission answers the same way on the bridge
// whatever the repository's file writes — which it does not while any arm but
// the one every run takes is still read.
func TestTheArmsAgentCarriesNoAuth(t *testing.T) {
	layer := &config.ProjectLayer{Defaults: config.LayerDefaults{Agent: config.LayerAgent{Auth: "vertex"}}}
	if got := launchAgent(config.Config{Layer: layer}); got.Auth != "" {
		t.Errorf("the launch's judged agent carries auth %q, want none", got.Auth)
	}
	for _, auth := range []string{"", "vertex", "oauth", "api-key"} {
		cfg := admitConfig()
		cfg.Agent = config.Agent{Model: admitChampion, Auth: auth}
		if model, ok, why := admitBridge(cfg, admitLayer(admitChallenger), admitPolicy(), admitProviders(), admitPrices()); ok || model != "" || why != ReasonNeedsAPIKey {
			t.Errorf("a file writing %q: Admit = %q %v %q, want no model and %q", auth, model, ok, why, ReasonNeedsAPIKey)
		}
	}
}

// TestAdmitSkipsBitbucket pins the v1 limit A2.1 states: a challenger's clone
// needs a read-only installation token, and Bitbucket has none, so a Bitbucket
// repository is never sampled however good its challenger is.
func TestAdmitSkipsBitbucket(t *testing.T) {
	cfg := admitConfig()
	cfg.Git.Provider = gitprov.KindBitbucket
	if model, ok, why := admit(cfg, admitLayer(admitChallenger), admitPolicy(), admitProviders(), admitPrices()); ok || model != "" || why != ReasonBitbucket {
		t.Errorf("Admit = %q %v %q, want no model and %q", model, ok, why, ReasonBitbucket)
	}
}

// TestAdmitSkipsServiceHeldKey is the other half of A2.1's read-only rule, the
// one a GitHub repository meets where the App's key is the credentials
// service's: the job opens its provider keyless, so it can sign no JWT and
// mints no read-only installation token, and the arm is refused before the
// clone (internal/gitprov/github's GitAuthReadOnly, reached from runner.go's
// mintGitAuth). The launch knows the fact — it is what decides whether the job
// is handed the service's address — so it is refused here rather than after a
// daily pair slot and a job execution.
func TestAdmitSkipsServiceHeldKey(t *testing.T) {
	if model, ok, why := Admit(admitConfig(), admitLayer(admitChallenger), admitRepo, nil, admitPolicy(), admitProviders(), admitPrices(), true); ok || model != "" || why != ReasonServiceHeldKey {
		t.Errorf("Admit = %q %v %q, want no model and %q", model, ok, why, ReasonServiceHeldKey)
	}
	// It is the read-only mint that is missing and not the challenger: the
	// same launch on a job holding its own App key admits.
	if model, ok, why := admit(admitConfig(), admitLayer(admitChallenger), admitPolicy(), admitProviders(), admitPrices()); !ok || model != admitChallenger {
		t.Errorf("a job holding its own App key: Admit = %q %v %q, want %q", model, ok, why, admitChallenger)
	}
}

// TestAdmitNeedsAChallenger pins the empty cases: a layer that names none, and
// a layer whose only entry is empty, admit nothing and say so.
func TestAdmitNeedsAChallenger(t *testing.T) {
	for _, layer := range []config.AB{admitLayer(), admitLayer("")} {
		if model, ok, why := admit(admitConfig(), layer, admitPolicy(), admitProviders(), admitPrices()); ok || model != "" || why != ReasonNoChallenger {
			t.Errorf("layer %+v: Admit = %q %v %q, want no model and %q", layer, model, ok, why, ReasonNoChallenger)
		}
	}
}

// TestAdmitAgreesWithTheProviderPolicy holds the reason vocabulary to the rule
// it classifies: a provider reason is config.CheckProviderPolicy's own
// refusal, read a second time, so the two must answer the same question the
// same way. Every model here is one no other check refuses (a plain ID and an
// enforced budget), so a disagreement can only be this pair's.
func TestAdmitAgreesWithTheProviderPolicy(t *testing.T) {
	cfg, providers, prices, eff := admitConfig(), admitProviders(), admitPrices(), admitPolicy()
	for _, model := range []string{admitChallenger, "openai/gpt-9", "deepseek/chat-x:free", "deepseek/unpriced", admitClaudeAlt} {
		agent := config.Agent{Models: config.ModelRoles{Coder: model}}
		ps := config.CheckProviderPolicy(agent, nil, admitRepo, providers, prices)
		_, ok, why := admit(cfg, admitLayer(model), eff, providers, prices)
		switch {
		case len(ps) > 0 && ok:
			t.Errorf("%s: Admit admitted a model CheckProviderPolicy refuses: %v", model, ps)
		case len(ps) > 0 && why != ReasonUnrouted && why != ReasonVariant && why != ReasonUnpriced:
			t.Errorf("%s: CheckProviderPolicy refuses it but Admit said %q", model, why)
		case len(ps) == 0 && !ok:
			t.Errorf("%s: CheckProviderPolicy admits it but Admit said %q", model, why)
		}
	}
}

// TestAdmitReadsTheChain pins the table's arm of the admission (RT6): where the
// project publishes one, the entry that matches the challenger's model and the
// sources of its chain that admit this repository are the answer. A model no
// entry matches, or one whose winning entry admits this repository nowhere, is
// refused — the chain is where the call goes out, never wherever a credential
// is around (R22) — and a table that does not serve this repository at all
// (absent, or serving only other repositories: infra.ChainServes) is the
// release-1 bridge, where the arm every run from the default branch takes
// decides (R1, R25).
func TestAdmitReadsTheChain(t *testing.T) {
	table := routing.Table{{
		Match: "deepseek/*",
		Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter", Admit: []string{admitRepo}}},
	}}
	if model, ok, why := Admit(admitConfig(), admitLayer(admitChallenger), admitRepo, table, admitPolicy(), admitProviders(), admitPrices(), false); !ok || model != admitChallenger || why != "" {
		t.Errorf("a chain that admits the repository: Admit = %q %v %q, want %q", model, ok, why, admitChallenger)
	}
	observe := admitPolicy()
	observe.Mode = policy.ModeObserve
	// The same launch with no table is the bridge, and the arm every run from
	// the default branch takes is its answer (R1, RA19): a provider-served
	// challenger is refused there whatever the mode, so it is the chain above
	// that admits and not an arm of the credential.
	if model, ok, why := Admit(admitConfig(), admitLayer(admitChallenger), admitRepo, nil, admitPolicy(), admitProviders(), admitPrices(), false); ok || model != "" || why != ReasonNeedsAPIKey {
		t.Errorf("with no table under enforce: Admit = %q %v %q, want no model and %q", model, ok, why, ReasonNeedsAPIKey)
	}
	if model, ok, why := Admit(admitConfig(), admitLayer(admitChallenger), admitRepo, nil, observe, admitProviders(), admitPrices(), false); ok || model != "" || why != ReasonNeedsAPIKey {
		t.Errorf("with no table under observe: Admit = %q %v %q, want no model and %q", model, ok, why, ReasonNeedsAPIKey)
	}
	// No entry of the table matches the model.
	unmatched := routing.Table{{
		Match: "openai/*",
		Chain: []routing.Source{{Kind: routing.KindAnthropic, Admit: []string{admitRepo}}},
	}}
	if model, ok, why := Admit(admitConfig(), admitLayer(admitChallenger), admitRepo, unmatched, admitPolicy(), admitProviders(), admitPrices(), false); ok || model != "" || why != ReasonUnrouted {
		t.Errorf("a model no entry matches: Admit = %q %v %q, want no model and %q", model, ok, why, ReasonUnrouted)
	}
	// A table whose every source is admitted to another repository does not
	// govern this repository's runs (infra.ChainServes): MG1's migration leaves
	// a repository it cannot place on the release-1 bridge (R25, D3196), the
	// run proceeds, and the challenger meets the arm rather than being refused
	// as unrouted for a table that is not in force here.
	closed := routing.Table{{
		Match: "deepseek/*",
		Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter", Admit: []string{admitOtherRepo}}},
	}}
	if model, ok, why := Admit(admitConfig(), admitLayer(admitChallenger), admitRepo, closed, admitPolicy(), admitProviders(), admitPrices(), false); ok || model != "" || why != ReasonNeedsAPIKey {
		t.Errorf("a table that serves only another repository is not in force here: Admit = %q %v %q, want no model and %q", model, ok, why, ReasonNeedsAPIKey)
	}
	// And the refusal for such a repository is the arm's and not the table's:
	// under observe the same challenger meets the same arm.
	if model, ok, why := Admit(admitConfig(), admitLayer(admitChallenger), admitRepo, closed, observe, admitProviders(), admitPrices(), false); ok || model != "" || why != ReasonNeedsAPIKey {
		t.Errorf("a table that serves only another repository leaves the arm to answer: Admit = %q %v %q, want no model and %q", model, ok, why, ReasonNeedsAPIKey)
	}
	// The most specific entry wins (D3172), so it is the exact entry's chain
	// that answers and not the prefix's: the two disagree about the repository,
	// and the model is refused.
	twins := routing.Table{
		{Match: "deepseek/*", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter", Admit: []string{admitRepo}}}},
		{Match: admitChallenger, Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter", Admit: []string{admitOtherRepo}}}},
	}
	if model, ok, why := Admit(admitConfig(), admitLayer(admitChallenger), admitRepo, twins, admitPolicy(), admitProviders(), admitPrices(), false); ok || model != "" || why != ReasonUnrouted {
		t.Errorf("the winner's chain is the one asked: Admit = %q %v %q, want no model and %q", model, ok, why, ReasonUnrouted)
	}
}
