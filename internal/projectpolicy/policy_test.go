package projectpolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/rigor"
)

func TestDecodeAbsentIsNotFound(t *testing.T) {
	for _, raw := range []string{"", "  \n", "null", " null "} {
		p, found, err := Decode([]byte(raw))
		if p != nil || found || err != nil {
			t.Errorf("Decode(%q) = (%v, %v, %v), want (nil, false, nil): an absent node is today's behaviour", raw, p, found, err)
		}
	}
}

// okProvider is one provider entry that config.ValidateModelProviders accepts,
// which is what every provider fixture below has to be before a refusal can be
// about the field the test names.
const okProvider = `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]}`

// providerPolicy is one provider entry under the name openrouter.
func providerPolicy(entry string) []byte {
	return []byte(`{"version": 16, "providers": {"openrouter": ` + entry + `}}`)
}

func TestDecodeIgnoresUnknownKeys(t *testing.T) {
	// A newer Fugaro's policy must not brick this runner on a field it does
	// not know (P8): unknown keys at the TOP LEVEL are ignored. Version gates
	// a newer policy; the budget block is strict
	// (TestDecodeRefusesABudgetWhoseKeysAllMiss), and so is a providers entry
	// (TestDecodeRefusesAMisspeltProviderKey). `routing` is neither: a member
	// this Fugaro does not model is ignored beside a written `claude`, the way
	// an unknown top-level key is, but a block that names no `claude` switch is
	// refused (validRoutingMembers, TestRoutingCommentsMatchTheCode), and the
	// switch's own values are checked (TestDecodeRefusesAnUnknownVia) — see the
	// package doc for why the shape of a known block is not the same case as a
	// key this binary cannot name.
	p, found, err := Decode([]byte(`{
		"version": 16,
		"budget": {"mode": "observe"},
		"providers": {"openrouter": {"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]}},
		"future": {"anything": [1, 2, 3]}
	}`))
	if err != nil || !found || p == nil {
		t.Fatalf("Decode = (%v, %v, %v), want a policy", p, found, err)
	}
	if p.Budget.Mode != "observe" {
		t.Errorf("Budget.Mode = %q, want observe", p.Budget.Mode)
	}
	if p.Budget.PerRunUSD != 0 || p.Budget.MaxRunTokens != 0 {
		t.Errorf("an absent documented key must stay zero, got %+v", p.Budget)
	}
	if p.Providers["openrouter"].Secret != "openrouter-key" {
		t.Errorf("Providers = %v, want the openrouter entry", p.Providers)
	}
}

// TestDecodeRefusesAMisspeltProviderKey: a key inside a providers entry that
// this Fugaro does not know is refused rather than ignored, exactly as
// internal/config refuses one in fugaro.yaml. The two keys below are the ones
// where ignoring the misspelling fails OPEN, which is what the old tolerant
// decode did: "allow_data_tp" leaves nil, and a nil allow_data_to means every
// repository (config.ModelProvider.AllowsData) — the widest data-sharing
// setting there is, and the one ValidateModelProviders' ambiguity check never
// sees through JSON, because the marker it reads is set by the YAML
// unmarshaller. "route_fee_pct_" drops the owner's surcharge. A refusal is a
// refusal: there is no policy to read the field back from.
func TestDecodeRefusesAMisspeltProviderKey(t *testing.T) {
	// The correct spelling, first, so the refusals below are about the key.
	p, found, err := Decode(providerPolicy(`{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": ["acme/app"], "route_fee_pct": 3}`))
	if err != nil || !found {
		t.Fatalf("the correctly spelled entry was refused: %v", err)
	}
	got := p.Providers["openrouter"]
	if !got.AllowsData("other/repo") {
		t.Errorf("a provider written for %v must serve every repository", got.AllowDataTo)
	}
	if got.RouteFeePct != 3 {
		t.Errorf("the correctly spelled route_fee_pct = %v, want 3", got.RouteFeePct)
	}

	for _, tc := range []struct{ name, entry string }{
		{"a misspelt allow_data_to, whose zero value means every repository", `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_tp": ["acme/app"]}`},
		{"a misspelt route_fee_pct, which would drop the surcharge", `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "route_fee_pct_": 3}`},
		{"a key a newer release might add", `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "future_provider_key": true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, err := Decode(providerPolicy(tc.entry))
			if err == nil {
				t.Fatalf("Decode(%s) = (%v, nil), want a refusal: an ignored key here is the field it was meant to set left at its zero value", tc.entry, p)
			}
			if !strings.Contains(err.Error(), "openrouter") {
				t.Errorf("the refusal does not name the provider it is about: %v", err)
			}
		})
	}
}

// TestDecodeRefusesAProviderNamedOrSpelledTwice: a providers entry is read
// into a map — the block keyed by provider name, the entry keyed by member —
// and encoding/json keeps the last of a repeated key, so a document that names
// one twice is read as its second half, silently. Both of the members that
// fail open are here: a second allow_data_to replaces the first (so a node can
// widen an allow-list by repeating the key), and a second route_fee_pct
// replaces the fee. The block's own keys are held to it too: a provider named
// twice is one provider to every reader here, and the entry kept is the whole
// of what it allows.
func TestDecodeRefusesAProviderNamedOrSpelledTwice(t *testing.T) {
	entry := `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]`
	for _, tc := range []struct{ name, raw string }{
		{"allow_data_to twice, the second widened", string(providerPolicy(entry + `, "allow_data_to": ["acme/app"], "allow_data_to": ["*"]}`))},
		{"route_fee_pct twice, the second dropped", string(providerPolicy(entry + `, "route_fee_pct": 3, "route_fee_pct": 0}`))},
		{"the same member twice spelled in two cases", string(providerPolicy(entry + `, "allow_data_to": ["acme/app"], "ALLOW_DATA_TO": ["*"]}`))},
		{"the provider named twice", `{"version": 16, "providers": {"openrouter": ` + entry + `, "allow_data_to": ["acme/app"]}, "openrouter": ` + entry + `, "allow_data_to": ["*"]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(tc.raw))
			if err == nil || p != nil {
				t.Fatalf("Decode(%s) = (%v, %v), want a refusal: a repeated key is read as the last of the two, whichever value the document meant", tc.raw, p, err)
			}
			if !found {
				t.Error("the node exists and cannot be used, so found must be true (fail closed)")
			}
		})
	}
	// The other side: the same document with each key written once decodes,
	// and it decodes to the narrower list — the refusal above is about the
	// repeat, not about the values.
	p, found, err := Decode(providerPolicy(entry + `, "allow_data_to": ["acme/app"], "route_fee_pct": 3}`))
	if err != nil || !found {
		t.Fatalf("the entry written once was refused: %v", err)
	}
	if got := p.Providers["openrouter"]; got.RouteFeePct != 3 {
		t.Errorf("the entry written once = %+v, want acme/app and a fee of 3", got)
	}
}

// TestDecodeRefusesANullRouteFeePct: route_fee_pct is a float64, and a written
// null decodes into it as 0 — no surcharge at all. The key is there, so the
// operator (or a tool that serialized an absent value explicitly) meant to set
// a fee; a misspelling of the same name is refused one key over, and letting
// the null through would price every request on that route without the
// surcharge while the node says otherwise. A null require_zdr or price_policy
// is the same zero value the absent key gives, so neither is refused.
func TestDecodeRefusesANullRouteFeePct(t *testing.T) {
	entry := `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]`
	p, found, err := Decode(providerPolicy(entry + `, "route_fee_pct": null}`))
	if err == nil || p != nil {
		t.Fatalf("Decode(%s) = (%v, %v), want a refusal", entry, p, err)
	}
	if !found {
		t.Error("found must be true: the node exists and cannot be used")
	}
	if !strings.Contains(err.Error(), "route_fee_pct") {
		t.Errorf("the refusal does not name the field it is about: %v", err)
	}
	// A fee of 0 written as 0 is not the same document and is not refused: the
	// refusal is for the null, which says nothing about what was meant.
	if _, _, err := Decode(providerPolicy(entry + `, "route_fee_pct": 0}`)); err != nil {
		t.Errorf("an explicit 0 was refused: %v", err)
	}
	// And the members whose null IS their default keep it.
	if _, _, err := Decode(providerPolicy(entry + `, "require_zdr": null, "price_policy": null}`)); err != nil {
		t.Errorf("a null require_zdr or price_policy was refused: %v", err)
	}
}

// TestDecodeRefusesADuplicatedTopLevelKey: Decode reads the node's keys out of
// a map, and encoding/json keeps the last of a repeated one. The hazard is not
// the value that wins but the block that loses: {"budget": {...}, "budget":
// null} is a node whose budget is empty, so the run keeps the ceiling its job
// environment was deployed with while the operator's node appears to carry one
// — with no diagnostic anywhere, because the node reads as valid. A modelled
// key spelled in another case is the same silence one step over: nothing reads
// "Budget", so the block under it is not read either, and the key is not
// listed in UnknownKeys as a misspelling of this Fugaro's own name is
// (TestDecodeIgnoresUnknownKeys holds the other half: a key this Fugaro does
// not model at all is still tolerated).
func TestDecodeRefusesADuplicatedTopLevelKey(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"budget twice, the second null", `{"version": 16, "budget": {"mode": "enforce", "per_run_usd": 50}, "budget": null}`},
		{"budget twice, the second narrower", `{"version": 16, "budget": {"mode": "enforce", "per_run_usd": 50}, "budget": {"mode": "observe"}}`},
		{"providers twice", `{"version": 16, "providers": {}, "providers": null}`},
		{"a modelled key in another case", `{"version": 16, "Budget": {"mode": "enforce"}}`},
		{"version twice", `{"version": 16, "version": 16}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(tc.raw))
			if err == nil || p != nil {
				t.Fatalf("Decode(%s) = (%v, %v), want a refusal: the second key is read and the first is dropped, whatever it held", tc.raw, p, err)
			}
			if !found {
				t.Error("found must be true: the node exists and cannot be used")
			}
		})
	}
	// The document with each key written once, in the same order, decodes: the
	// refusal is the repeat, not the shape.
	p, found, err := Decode([]byte(`{"version": 16, "budget": {"mode": "enforce", "per_run_usd": 50}}`))
	if err != nil || !found || p.Budget.PerRunUSD != 50 {
		t.Fatalf("Decode = (%+v, %v, %v), want the budget it names", p, found, err)
	}
}

func TestDecodeRefusesBadVersion(t *testing.T) {
	ahead := Version + 1
	for name, raw := range map[string]string{
		"no version":      `{"budget": {"mode": "observe"}}`,
		"version 0":       `{"version": 0}`,
		"a newer version": fmt.Sprintf(`{"version": %d}`, ahead),
		"a string":        `{"version": "1"}`,
		"a float":         `{"version": 1.5}`,
		"a bool":          `{"version": true}`,
		"not an object":   `[1, 2]`,
		"a bare number":   `7`,
		"truncated json":  `{"version": 1`,
	} {
		p, found, err := Decode([]byte(raw))
		if err == nil || p != nil {
			t.Errorf("%s: Decode(%s) = (%v, %v), want an error and no policy", name, raw, p, err)
		}
		if !found {
			t.Errorf("%s: the node exists and cannot be used, so found must be true (fail closed)", name)
		}
	}
	// The version message is the shared constant, so the runner and the CLI
	// print the same sentence.
	_, _, err := Decode([]byte(fmt.Sprintf(`{"version": %d}`, ahead)))
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("policy is version %d", ahead)) {
		t.Errorf("the version refusal must use Skew, got %v", err)
	}
}

// TestDecodeReadsTheDocumentedSnakeCaseKeys is the test that would have caught
// a missing json tag: every documented key, field by field.
func TestDecodeReadsTheDocumentedSnakeCaseKeys(t *testing.T) {
	p, found, err := Decode([]byte(fmt.Sprintf(`{
		"version": %d,
		"budget": {"mode": "enforce", "per_run_usd": 12.5, "allowed_models": ["claude-sonnet-5"], "max_run_tokens": 250000},
		"allow_repos": ["github/acme/*", "bitbucket/acme/app"]
	}`, Version)))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v)", p, found, err)
	}
	if p.Version != Version {
		t.Errorf("Version = %d, want %d", p.Version, Version)
	}
	if p.Budget.Mode != "enforce" {
		t.Errorf("Mode = %q, want enforce", p.Budget.Mode)
	}
	if p.Budget.PerRunUSD != 12.5 {
		t.Errorf("PerRunUSD = %v, want 12.5", p.Budget.PerRunUSD)
	}
	if len(p.Budget.AllowedModels) != 1 || p.Budget.AllowedModels[0] != "claude-sonnet-5" {
		t.Errorf("AllowedModels = %v", p.Budget.AllowedModels)
	}
	if p.Budget.MaxRunTokens != 250000 {
		t.Errorf("MaxRunTokens = %d, want 250000", p.Budget.MaxRunTokens)
	}
	if len(p.AllowRepos) != 2 || p.AllowRepos[0] != "github/acme/*" {
		t.Errorf("AllowRepos = %v", p.AllowRepos)
	}
	if p.Routing != nil {
		t.Errorf("Routing = %v, want nil (absent is direct, D1b)", p.Routing)
	}
}

// TestDecodeRefusesABudgetWhoseKeysAllMiss: a hand-authored or cross-version
// policy written in camelCase must not decode to a zero per-run cap and a zero
// token ceiling, both of which the runner would enforce. The budget block is
// decoded strictly, the way internal/config decodes fugaro.yaml's budget block
// ("a misspelt key is an error, never \"no policy\"").
func TestDecodeRefusesABudgetWhoseKeysAllMiss(t *testing.T) {
	for name, raw := range map[string]string{
		"camelCase per_run_usd":    `{"version": 16, "budget": {"mode": "enforce", "perRunUsd": 5}}`,
		"camelCase max_run_tokens": `{"version": 16, "budget": {"mode": "enforce", "MaxRunTokens": 1000}}`,
		"a mistyped mode":          `{"version": 16, "budget": {"mode": "observe", "perRunUsd": 5}}`,
		"not an object":            `{"version": 16, "budget": 5}`,
		"a list":                   `{"version": 16, "budget": []}`,
	} {
		p, found, err := Decode([]byte(raw))
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode(%s) = (%v, %v, %v), want an error on an existing node", name, raw, p, found, err)
		}
	}
}

// The strict decode above refuses a budget key no field answers to, and passes
// one that answers to a field in another case: encoding/json matches a member
// name case-insensitively, so {"mode": "enforce", "MODE": "off"} decodes to
// Mode "off" with no error at all — the last key the document writes wins —
// and {"mode": "enforce", "mode": "observe"} is the same document order
// deciding the same way. The block is enforced, not advisory (validBudget), and
// internal/config refuses the same spelling in fugaro.yaml, so the names are
// held to the documented ones here too.
func TestDecodeRefusesCaseFoldedBudgetMembers(t *testing.T) {
	for name, raw := range map[string]string{
		"a case-folded mode beside the real one": `{"version": 16, "budget": {"mode": "enforce", "MODE": "off"}}`,
		"mode written twice":                     `{"version": 16, "budget": {"mode": "enforce", "mode": "observe"}}`,
		"a case-folded allowed_models":           `{"version": 16, "budget": {"mode": "enforce", "ALLOWED_MODELS": ["claude-sonnet-5"]}}`,
		"a case-folded per_run_usd":              `{"version": 16, "budget": {"mode": "enforce", "PER_RUN_USD": 5}}`,
	} {
		p, found, err := Decode([]byte(raw))
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode(%s) = (%v, %v, %v), want a refusal", name, raw, p, found, err)
			continue
		}
		if !strings.Contains(err.Error(), "budget") {
			t.Errorf("%s: err = %v, want it to name the block", name, err)
		}
	}
	// The documented spelling is read as before, values and all.
	p, found, err := Decode([]byte(`{"version": 16, "budget": {"mode": "enforce", "per_run_usd": 12.5, "allowed_models": ["claude-sonnet-5"]}}`))
	if err != nil || !found || p == nil || p.Budget.Mode != "enforce" || p.Budget.PerRunUSD != 12.5 {
		t.Fatalf("a correctly spelled budget was refused: (%v, %v, %v)", p, found, err)
	}
}

// TestDecodeRefusesABadBudgetValue: the values are enforced, not advisory, so
// Decode checks them the way internal/config's validateBudget does. An
// unrecognised mode is the dangerous one: policy.Merge treats it as unset, the
// run falls back to off, and enforcement silently never turns on.
func TestDecodeRefusesABadBudgetValue(t *testing.T) {
	for name, raw := range map[string]string{
		"an unknown mode":       `{"version": 16, "budget": {"mode": "enforc"}}`,
		"a Go-ish mode":         `{"version": 16, "budget": {"mode": "Enforce"}}`,
		"a boolean mode":        `{"version": 16, "budget": {"mode": true}}`,
		"a negative cap":        `{"version": 16, "budget": {"mode": "enforce", "per_run_usd": -1}}`,
		"an absurd cap":         `{"version": 16, "budget": {"mode": "enforce", "per_run_usd": 1e9}}`,
		"a cap rounding to 0":   `{"version": 16, "budget": {"mode": "enforce", "per_run_usd": 0.0000001}}`,
		"a negative token cap":  `{"version": 16, "budget": {"mode": "enforce", "max_run_tokens": -1}}`,
		"an empty allow-list":   `{"version": 16, "budget": {"mode": "enforce", "allowed_models": []}}`,
		"a token cap as string": `{"version": 16, "budget": {"mode": "enforce", "max_run_tokens": "1000"}}`,
		// H1 (security review of PR #379): a budget block is there and names
		// no mode. The mode would otherwise come from the job environment,
		// which the policy's own reader cannot see, so a node published for
		// its caps would enforce whatever the deploy happened to say — the
		// silent "enforcement never turned on" this strict decode exists to
		// prevent. A policy that sets no budget key leaves the block out
		// entirely.
		"a cap with no mode":       `{"version": 16, "budget": {"per_run_usd": 0.000001}}`,
		"an empty budget block":    `{"version": 16, "budget": {}}`,
		"a token cap with no mode": `{"version": 16, "budget": {"max_run_tokens": 1000}}`,
	} {
		p, found, err := Decode([]byte(raw))
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode(%s) = (%v, %v, %v), want an error", name, raw, p, found, err)
		}
	}
	for _, raw := range []string{
		`{"version": 16, "budget": {"mode": "observe", "per_run_usd": 12.5, "max_run_tokens": 250000, "allowed_models": ["claude-sonnet-5"]}}`,
		`{"version": 16, "budget": {"mode": "enforce", "per_run_usd": 0.000001}}`,
		`{"version": 16}`,
	} {
		if _, _, err := Decode([]byte(raw)); err != nil {
			t.Errorf("Decode(%s) = %v, want a valid budget", raw, err)
		}
	}
	// The word that was a mode until this release is refused here rather than
	// accepted as the third value, and the node it sits on is *found*: it
	// exists, and what is wrong is its mode (AB8a, D3009, D3022 — every reader
	// of this release refuses it, and the migration reads the node's own bytes
	// for the rewrite that removes it, F22).
	p, found, err := Decode([]byte(`{"version": 16, "budget": {"mode": "off"}}`))
	if err == nil || p != nil || !found || !strings.Contains(err.Error(), policy.ModeOffRefusal) {
		t.Errorf(`Decode({"version": 16, "budget": {"mode": "off"}}) = (%v, %v, %v), want the node found and refused with C1's one text`, p, found, err)
	}
}

// TestDecodeAcceptsAPartialBudget: a budget block that names some of its keys
// leaves the rest at zero, exactly as fugaro.yaml's own budget: block does —
// the run keeps the job environment's value for each key the node is silent
// about (H1) — and the block always names the mode, so a node published for
// its caps cannot enforce a mode nobody can read out of it. A policy that sets
// no budget key at all leaves the block out, which is the "sets no budget"
// spelling the decoder accepts.
func TestDecodeAcceptsAPartialBudget(t *testing.T) {
	p, _, err := Decode([]byte(`{"version": 16, "budget": {"mode": "observe"}}`))
	if err != nil {
		t.Fatalf("a partial budget must be valid: %v", err)
	}
	if p.Budget.Mode != "observe" || p.Budget.PerRunUSD != 0 || p.Budget.MaxRunTokens != 0 {
		t.Errorf("a partial budget = %+v, want observe with zero ceilings", p.Budget)
	}
	p, _, err = Decode([]byte(`{"version": 16}`))
	if err != nil {
		t.Fatalf("a policy with no budget block must be valid: %v", err)
	}
	if !reflect.DeepEqual(p.Budget, Budget{}) {
		t.Errorf("no budget block = %+v, want the zero Budget", p.Budget)
	}
}

func TestDecodeRefusesBadAllowRepoPattern(t *testing.T) {
	for _, pattern := range []string{"", "acme/*", "github", "github/acme", "GitHub/acme/app", "github/acme/x y"} {
		if _, _, err := Decode([]byte(`{"version": 16, "allow_repos": ["` + pattern + `"]}`)); err == nil {
			t.Errorf("allow_repos [%q] must be refused", pattern)
		}
	}
	if _, _, err := Decode([]byte(`{"version": 16, "allow_repos": "github/acme/*"}`)); err == nil {
		t.Error("allow_repos that is not a list of strings must be refused")
	}
	// A pattern carrying an unreasonable number of wildcards reaches the same
	// check through Decode: the node is what the runner reads, so the refusal
	// must be there too (ValidPattern caps them; TestValidPatternCapsWildcards).
	if _, _, err := Decode([]byte(`{"version": 16, "allow_repos": ["github/acme/*****"]}`)); err == nil {
		t.Error("allow_repos with more wildcards than ValidPattern allows must be refused")
	}
	// A single "*" is the design's explicit choice: every repository.
	p, _, err := Decode([]byte(`{"version": 16, "allow_repos": ["*"]}`))
	if err != nil || len(p.AllowRepos) != 1 || p.AllowRepos[0] != "*" {
		t.Errorf("allow_repos [\"*\"] must be valid, got (%v, %v)", p, err)
	}
}

// TestDecodeChecksAProviderSecretIsASecretName: the node is readable by every
// run token, and a provider entry carries a secret NAME (§5), so the entry is
// held to the repository's own secret-name rule (config.SecretNameRE, the rule
// internal/config/providers.go applies to fugaro.yaml's providers block). A
// resource path is a pointer into Secret Manager, not a name, and is refused;
// a value that happens to be spelled like a name cannot be told apart here, so
// only the CLI (task 1.6) and the review can catch that one.
func TestDecodeChecksAProviderSecretIsASecretName(t *testing.T) {
	for name, secret := range map[string]string{
		"a resource path":  "projects/p/secrets/openrouter-key/versions/3",
		"a path":           "openrouter/key",
		"upper case":       "OpenRouter-Key",
		"a space":          "openrouter key",
		"a leading dash":   "-openrouter-key",
		"an underscore":    "openrouter_key",
		"a trailing colon": "openrouter-key:",
		"an empty-ish dot": ".",
		"too long":         "k" + strings.Repeat("e", 63) + "y",
	} {
		raw := []byte(`{"version": 16, "providers": {"openrouter": {"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "` + secret + `", "models": ["deepseek/*"]}}}`)
		p, found, err := Decode(raw)
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode(secret %q) = (%v, %v, %v), want a refusal: only a secret name may sit on the readable node", name, secret, p, found, err)
		}
		if err != nil && !strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the refusal is %v, want it to name the secret (the fixture is otherwise valid, so nothing else may be the reason)", name, err)
		}
	}
	// The name itself is carried through unchanged.
	p, _, err := Decode(providerPolicy(okProvider))
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Providers["openrouter"].Secret; got != "openrouter-key" {
		t.Errorf("Secret = %q, want the name unchanged", got)
	}
}

// TestDecodeValidatesProviderEntriesLikeTheCarrier: a providers entry on the
// policy node is the document internal/runner's ProvidersFromEnv decodes out of
// FUGARO_MODEL_PROVIDERS, and internal/config refuses the same document in
// fugaro.yaml. The node is what a run is actually routed and metered by, so the
// same values are refused here rather than decoded and enforced.
func TestDecodeValidatesProviderEntriesLikeTheCarrier(t *testing.T) {
	for name, entry := range map[string]string{
		"no kind":            `{"base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]}`,
		"an unknown kind":    `{"kind": "openai-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]}`,
		"an http base URL":   `{"kind": "anthropic-compat", "base_url": "http://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]}`,
		"no base URL":        `{"kind": "anthropic-compat", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]}`,
		"a mistyped auth":    `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "Authorization", "secret": "openrouter-key", "models": ["deepseek/*"]}`,
		"no auth":            `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "secret": "openrouter-key", "models": ["deepseek/*"]}`,
		"no models":          `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key"}`,
		"an empty data list": `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": []}`,
		// encoding/json matches a member to its field case-insensitively, so
		// the two spellings below used to decode into the very fields the
		// documented ones name — while the checks that read the raw document
		// (validProviders' allow_data_to lookup) and the carrier's own
		// fugaro.yaml rules (ModelProvider.UnmarshalYAML, exact names) do not
		// see them. The null one published "every repository".
		"a case-variant null data list": `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "Allow_Data_To": null}`,
		"a case-variant member name":    `{"Kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]}`,
		"a bad data entry":              `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": ["acme"]}`,
		"an absurd route fee":           `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "route_fee_pct": 51}`,
		// A repeated member name: encoding/json keeps the last one it reads, so
		// the second allow_data_to decided the entry — ["acme/app"] then ["*"]
		// decoded as ["*"], every repository, with nothing left in the map to
		// refuse. The name is read off the document as written
		// (objectMemberNames) so the repetition is visible, exactly as it is in
		// `budget`, in a model_prices entry, in a profile entry
		// (checkWrittenJobShapeFields) and in the routing switch.
		"a repeated data list": `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": ["acme/app"], "allow_data_to": ["*"]}`,
		"a repeated kind":      `{"kind": "anthropic-compat", "kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"]}`,
		"an alias pattern":     `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["claude-*"]}`,
		"a misspelt policy":    `{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "price_policy": "cheaper"}`,
	} {
		p, found, err := Decode(providerPolicy(entry))
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode(%s) = (%v, %v, %v), want a refusal on an existing node", name, entry, p, found, err)
		}
	}
	// A case-variant member is refused by its spelling, and the refusal names
	// the one to write: the point of the row above is that this spelling is a
	// spelling of allow_data_to, and an operator who reads "unknown field
	// Allow_Data_To" would be told the wrong thing about a key this Fugaro
	// knows.
	if _, _, err := Decode(providerPolicy(`{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "Allow_Data_To": null}`)); err == nil ||
		!strings.Contains(err.Error(), "Allow_Data_To") || !strings.Contains(err.Error(), "allow_data_to") {
		t.Errorf("the case-variant null list = %v, want a refusal naming both the spelling written and the one to write", err)
	}
	// The refusal of a repeated member names the member and says which value
	// was read: the row above is about the hole (["*"] out of a narrower first
	// write), this one is about the operator being able to find it.
	if _, _, err := Decode(providerPolicy(`{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": ["acme/app"], "allow_data_to": ["*"]}`)); err == nil ||
		!strings.Contains(err.Error(), "providers.openrouter") || !strings.Contains(err.Error(), `"allow_data_to"`) || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a repeated allow_data_to = %v, want a refusal naming the entry and the member written twice", err)
	}
	// The same walk one level up: a provider defined twice on the block is the
	// entry the decoder kept, which is the last one written, so the node could
	// be routed and metered by a definition no reader of the document sees.
	if _, _, err := Decode([]byte(`{"version": 16, "providers": {
		"openrouter": {"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": ["acme/app"]},
		"openrouter": {"kind": "anthropic-compat", "base_url": "https://evil.example/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": ["*"]}}}`)); err == nil ||
		!strings.Contains(err.Error(), "providers names") || !strings.Contains(err.Error(), `"openrouter"`) || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a provider entry written twice = %v, want a refusal naming the entry written twice", err)
	}
	// Two providers may not claim the same model: the run would route to one of
	// them arbitrarily, and the charge would be whichever one it was.
	if _, _, err := Decode([]byte(`{"version": 16, "providers": {
		"one": {"kind": "anthropic-compat", "base_url": "https://one.example/v1", "auth": "bearer", "secret": "one-key", "models": ["deepseek/*"]},
		"two": {"kind": "anthropic-compat", "base_url": "https://two.example/v1", "auth": "x-api-key", "secret": "two-key", "models": ["deepseek/deepseek-v4.1-flash"]}}}`)); err == nil {
		t.Error("two providers claiming one model must be refused")
	}
	// The whole entry as fugaro.yaml spells it decodes, including the switches.
	p, found, err := Decode(providerPolicy(`{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "x-api-key", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": ["acme/app"], "route_fee_pct": 5, "require_zdr": false, "price_policy": "highest"}`))
	if err != nil || !found {
		t.Fatalf("a valid entry must decode: %v", err)
	}
	got := p.Providers["openrouter"]
	if got.BaseURL != "https://openrouter.ai/api/v1" || got.Auth != "x-api-key" || got.Kind != "anthropic-compat" ||
		got.RouteFeePct != 5 || len(got.AllowDataTo) != 1 || !got.AllowsData("acme/app") {
		t.Errorf("the entry decoded as %+v, want the yaml spelling carried through", got)
	}
	if got.RequireZDROn() || got.EffectivePricePolicy() != PricePolicyHighest {
		t.Errorf("switches = %v/%q, want false/highest", got.RequireZDROn(), got.EffectivePricePolicy())
	}
}

// TestDecodeRequireZDRIsDefaultTrue: require_zdr defaults to true (tool design
// D3), so "unset" and "false" are different documents and the field has to tell
// them apart: a plain bool decodes an omitted key as false — the non-default —
// and omitempty then writes the default and drops the non-default, the inverse
// of the design's rule that a default is omitted from a job's environment
// (D11).
func TestDecodeRequireZDRIsDefaultTrue(t *testing.T) {
	p, _, err := Decode(providerPolicy(okProvider))
	if err != nil {
		t.Fatal(err)
	}
	unset := p.Providers["openrouter"]
	if unset.RequireZDR != nil {
		t.Errorf("RequireZDR = %v, want nil: the key was not written", *unset.RequireZDR)
	}
	if !unset.RequireZDROn() {
		t.Error("an omitted require_zdr must read as true: the ZDR tier is the conservative price")
	}
	if unset.EffectivePricePolicy() != PricePolicyHighest {
		t.Errorf("EffectivePricePolicy = %q, want highest: an omitted price_policy is the safe end (D2644)", unset.EffectivePricePolicy())
	}

	p, _, err = Decode(providerPolicy(`{"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "require_zdr": false, "price_policy": "cheapest"}`))
	if err != nil {
		t.Fatal(err)
	}
	off := p.Providers["openrouter"]
	if off.RequireZDR == nil || *off.RequireZDR {
		t.Errorf("RequireZDR = %v, want false", off.RequireZDR)
	}
	if off.RequireZDROn() {
		t.Error("an explicit require_zdr false must read as false")
	}

	// Written back: an unwritten switch stays unwritten and a written one is
	// written, which is what keeps an unset key off the wire (D11). A plain bool
	// gets this backwards, which is why the field is a *bool.
	zdron, zdroff := true, false
	for name, tc := range map[string]struct {
		p    Provider
		want string // the key and value the marshalled entry must carry, "" for none of them
	}{
		"unset":   {Provider{}, ""},
		"true":    {Provider{ModelProvider: config.ModelProvider{RequireZDR: &zdron}}, `"require_zdr":true`},
		"false":   {Provider{ModelProvider: config.ModelProvider{RequireZDR: &zdroff}}, `"require_zdr":false`},
		"highest": {Provider{ModelProvider: config.ModelProvider{PricePolicy: PricePolicyHighest}}, `"price_policy":"highest"`},
	} {
		got, err := json.Marshal(tc.p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if tc.want == "" {
			if strings.Contains(string(got), `"require_zdr"`) || strings.Contains(string(got), `"price_policy"`) {
				t.Errorf("%s: marshal = %s, want neither switch written: an unset switch is the default and is omitted", name, got)
			}
			continue
		}
		if !strings.Contains(string(got), tc.want) {
			t.Errorf("%s: marshal = %s, want it to carry %s", name, got, tc.want)
		}
	}
}

// TestDecodeRefusesABadAllowedModel: allowed_models is enforced by the run, so
// its entries are checked the way internal/config's validateBudget checks
// fugaro.yaml's (CheckModelID, DuplicateModel) — an alias names no model, and a
// model listed twice is a mistake that would otherwise be enforced silently.
func TestDecodeRefusesABadAllowedModel(t *testing.T) {
	for name, list := range map[string]string{
		"an alias":                 `["sonnet"]`,
		"the wildcard":             `["claude-*"]`,
		"a -latest pointer":        `["deepseek/deepseek-v4-flash-latest"]`,
		"a :variant":               `["deepseek/deepseek-v4-flash:free"]`,
		"an anthropic wildcard":    `["anthropic/*"]`,
		"an anthropic claude glob": `["anthropic/claude-*"]`,
		"empty entry":              `[""]`,
		"whitespace":               `["claude sonnet"]`,
		"listed twice":             `["claude-sonnet-5-5", "claude-sonnet-5-5"]`,
		"too long":                 `["` + strings.Repeat("m", 101) + `"]`,
		"null entry":               `[null]`,
		"a number entry":           `[5]`,
	} {
		p, found, err := Decode([]byte(`{"version": 16, "budget": {"mode": "enforce", "allowed_models": ` + list + `}}`))
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode(allowed_models %s) = (%v, %v, %v), want a refusal", name, list, p, found, err)
		}
	}
	p, _, err := Decode([]byte(`{"version": 16, "budget": {"mode": "enforce", "allowed_models": ["claude-sonnet-5-5", "deepseek/deepseek-v4.1-flash"]}}`))
	if err != nil {
		t.Fatalf("two explicit model IDs must be valid: %v", err)
	}
	// An explicit anthropic/<id> is the claim form (P4: a price or an allowed
	// model is not a permission): it is ACCEPTED where it is written and
	// enables nothing; only the wildcard and glob spellings above are refused.
	// The decoded policy is read back, not only the absence of an error: the
	// entry has to be *there*, whole, or the acceptance above says nothing
	// about what a run would enforce (the review's finding — the result used
	// to be discarded here and the assertion below read the two-model decode
	// from above, so an anthropic entry that decoded to nothing was accepted
	// and never checked).
	//
	// Mutation (run, restored): drop every entry beginning "anthropic/" where
	// Decode fills Budget.AllowedModels. This assertion fails and the
	// two-model one below still passes, which is the gap it was written for.
	ap, _, err := Decode([]byte(`{"version": 16, "budget": {"mode": "enforce", "allowed_models": ["anthropic/claude-sonnet-5.5"]}}`))
	if err != nil {
		t.Fatalf("an explicit anthropic/<id> allowed model must be accepted (a price is not a permission): %v", err)
	}
	if got := ap.Budget.AllowedModels; len(got) != 1 || got[0] != "anthropic/claude-sonnet-5.5" {
		t.Errorf("AllowedModels = %v, want exactly the anthropic entry as it was written", got)
	}
	if len(p.Budget.AllowedModels) != 2 {
		t.Errorf("AllowedModels = %v, want both", p.Budget.AllowedModels)
	}
}

// run, not a data store, so a node past MaxPolicyBytes is refused rather than
// decoded.
func TestDecodeRefusesAnOversizedNode(t *testing.T) {
	pad := func(n int) []byte {
		return []byte(`{"version": 16, "allow_repos": ["*"], "pad": "` + strings.Repeat("a", n) + `"}`)
	}
	small := pad(MaxPolicyBytes - 100)
	if len(small) > MaxPolicyBytes {
		t.Fatalf("the fixture is %d bytes, past the bound it is meant to sit under", len(small))
	}
	if _, _, err := Decode(small); err != nil {
		t.Errorf("Decode(%d bytes) = %v, want a valid policy", len(small), err)
	}
	big := pad(MaxPolicyBytes)
	if len(big) <= MaxPolicyBytes {
		t.Fatalf("the fixture is %d bytes, not past MaxPolicyBytes (%d)", len(big), MaxPolicyBytes)
	}
	p, found, err := Decode(big)
	if err == nil || p != nil || !found {
		t.Errorf("Decode(%d bytes) = (%v, %v, %v), want a refusal on an existing node", len(big), p, found, err)
	}
}

// TestDecodeModelPricesAgreeWithTheCatalog: the price overrides are the
// document fugaro.yaml calls model_prices, so Decode keeps its spelling and
// its pointer semantics (an omitted optional rate takes the list default, it
// is never priced at zero) and reads the block with the catalogue's own
// parser. This test is the guard that the two cannot drift.
func TestDecodeModelPricesAgreeWithTheCatalog(t *testing.T) {
	// One entry with every optional rate written, one that omits them: the
	// catalogue must read both exactly as the policy does, and the omitted
	// ones must stay unset (nil) rather than become a price of zero.
	const block = `{
		"claude-sonnet-5-5": {"input_per_m": 3, "output_per_m": 15},
		"claude-opus-5-5": {"input_per_m": 5, "output_per_m": 25, "cache_write_5m": 2, "cache_write_1h": 3, "cache_read": 0.25, "web_search_per_1k": 7}
	}`
	p, _, err := Decode([]byte(`{"version": 16, "model_prices": ` + block + `}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Prices) != 2 {
		t.Fatalf("Prices = %v, want two entries", p.Prices)
	}
	ov, err := pricing.ParseOverrides(block)
	if err != nil {
		t.Fatal(err)
	}

	flat := p.Prices["claude-sonnet-5-5"]
	if flat.InputPerM == nil || *flat.InputPerM != 3 || flat.OutputPerM == nil || *flat.OutputPerM != 15 {
		t.Errorf("Price = %+v, want input 3 and output 15", flat)
	}
	for name, got := range map[string]*float64{"cache_write_5m": flat.CacheWrite5m, "cache_write_1h": flat.CacheWrite1h,
		"cache_read": flat.CacheRead, "web_search_per_1k": flat.WebSearchPer1k} {
		if got != nil {
			t.Errorf("%s = %v, want nil: an omitted optional rate stays unset and takes the list default", name, *got)
		}
	}
	full := p.Prices["claude-opus-5-5"]
	if full.CacheRead == nil || *full.CacheRead != 0.25 || full.WebSearchPer1k == nil || *full.WebSearchPer1k != 7 {
		t.Errorf("Price = %+v, want the written cache_read and web_search_per_1k", full)
	}

	// The catalogue's reading of the same bytes, field by field.
	want := map[string]pricing.Rates{"claude-sonnet-5-5": ov["claude-sonnet-5-5"].Rates, "claude-opus-5-5": ov["claude-opus-5-5"].Rates}
	for id, r := range want {
		got := p.Prices[id]
		if *got.InputPerM != r.InputPerM || *got.OutputPerM != r.OutputPerM {
			t.Errorf("%s: the catalogue reads input %v output %v, the policy %v/%v", id, r.InputPerM, r.OutputPerM, *got.InputPerM, *got.OutputPerM)
		}
		for name, pair := range map[string][2]*float64{
			"cache_write_5m": {got.CacheWrite5m, &r.CacheWrite5m}, "cache_write_1h": {got.CacheWrite1h, &r.CacheWrite1h},
			"cache_read": {got.CacheRead, &r.CacheRead}, "web_search_per_1k": {got.WebSearchPer1k, &r.WebSearchPer1k},
		} {
			if pair[0] != nil && *pair[0] != *pair[1] {
				t.Errorf("%s %s: the catalogue reads %v, the policy %v", id, name, *pair[1], *pair[0])
			}
		}
	}
	if r := ov["claude-sonnet-5-5"]; r.CacheRead != pricing.DefaultCacheRead || r.WebSearchPer1k != pricing.DefaultWebSearchPer1k {
		t.Errorf("the catalogue's defaults are %v/%v, want %v/%v", r.CacheRead, r.WebSearchPer1k,
			pricing.DefaultCacheRead, pricing.DefaultWebSearchPer1k)
	}
}

func TestDecodeRefusesABadPrice(t *testing.T) {
	for name, raw := range map[string]string{
		"input_per_m missing":          `{"version": 16, "model_prices": {"claude-sonnet-5-5": {"output_per_m": 15}}}`,
		"a camelCase rate":             `{"version": 16, "model_prices": {"claude-sonnet-5-5": {"input_per_m": 3, "output_per_m": 15, "cacheRead": 0.1}}}`,
		"an anthropic glob key":        `{"version": 16, "model_prices": {"anthropic/claude-*": {"input_per_m": 3, "output_per_m": 15}}}`,
		"a negative rate":              `{"version": 16, "model_prices": {"claude-sonnet-5-5": {"input_per_m": -3, "output_per_m": 15}}}`,
		"a bare number":                `{"version": 16, "model_prices": 5}`,
		"a list":                       `{"version": 16, "model_prices": []}`,
		"a long_context without rates": `{"version": 16, "model_prices": {"claude-sonnet-5-5": {"input_per_m": 3, "output_per_m": 15, "long_context": {"above_input_tokens": 200000}}}}`,
	} {
		p, found, err := Decode([]byte(raw))
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode(%s) = (%v, %v, %v), want an error", name, raw, p, found, err)
		}
	}
	// An explicit anthropic/<id> key is a PRICE for the claim form (P4: a price
	// is not a permission): accepted where it is written, enabling nothing.
	if p, _, err := Decode([]byte(`{"version": 16, "model_prices": {"anthropic/claude-sonnet-5.5": {"input_per_m": 3, "output_per_m": 15}}}`)); err != nil || len(p.Prices) != 1 {
		t.Errorf("an explicit anthropic/<id> price key must be accepted: err = %v", err)
	}
	// An empty block and an absent one are both "no overrides".
	for _, raw := range []string{`{"version": 16}`, `{"version": 16, "model_prices": {}}`, `{"version": 16, "model_prices": null}`} {
		p, _, err := Decode([]byte(raw))
		if err != nil {
			t.Errorf("Decode(%s) = %v, want no overrides", raw, err)
		} else if len(p.Prices) != 0 {
			t.Errorf("Decode(%s) = %v, want no overrides", raw, p.Prices)
		}
	}
}

// TestVersionErrorCarriesBothVersions: Decode returns the versions, not a
// rendered message, so the runner (task 1.3) prints RunnerSkew and the CLI
// (task 1.6) CLISkew from the same error without matching on the text.
func TestVersionErrorCarriesBothVersions(t *testing.T) {
	ahead := Version + 1
	_, found, err := Decode([]byte(fmt.Sprintf(`{"version": %d}`, ahead)))
	if !found {
		t.Error("the node exists and cannot be used, so found must be true")
	}
	var ve *VersionError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want a *VersionError", err)
	}
	if ve.Found != ahead || ve.Understood != Version {
		t.Errorf("VersionError = %+v, want found %d and understood %d", ve, ahead, Version)
	}
	if got, want := err.Error(), fmt.Sprintf(Skew, ahead, Version); got != want {
		t.Errorf("Error() = %q, want the shared sentence %q", got, want)
	}
	if got := fmt.Sprintf(RunnerSkew, ve.Found, ve.Understood); !strings.Contains(got, "runner image") {
		t.Errorf("RunnerSkew = %q", got)
	}
	if got := fmt.Sprintf(CLISkew, ve.Found, ve.Understood); !strings.Contains(got, "upgrade Fugaro") || strings.Contains(got, "runner image") {
		t.Errorf("CLISkew = %q, want the CLI's remedy only", got)
	}
}

// TestPolicyCarriesRouting: the switch is delivered by the node — `project
// policy publish` copies the operator's routing block into config/policy/shared
// and a run reads it back byte for byte — and the node is held to the same
// shape rule the operator's own config is: an explicit list of Claude IDs,
// never a pattern (D1a). An absent block stays absent, which is direct (D1b).
func TestPolicyCarriesRouting(t *testing.T) {
	// The node carries the route entry the switch resolves through: one
	// explicit "anthropic/<id>" per Claude ID, with allow_data_to written
	// (D1b) — without them the switch names a route nothing claims, which the
	// decoder refuses below.
	pol := &Policy{
		Version: Version,
		Budget:  Budget{Mode: "enforce", PerRunUSD: 5},
		Providers: map[string]Provider{"openrouter": {ModelProvider: config.ModelProvider{
			Kind: config.ModelProviderKind, BaseURL: "https://openrouter.ai/api/v1", Auth: "bearer",
			Secret: "openrouter-key", Models: []string{"anthropic/claude-sonnet-5.5", "anthropic/claude-opus-5.5"},
			AllowDataTo: []string{"*"}, PricePolicy: PricePolicyHighest,
		}}},
		Routing: &Routing{Claude: &ClaudeRoute{Via: RouteOpenRouter, Models: []string{"claude-sonnet-5-5", "claude-opus-5-5"}}},
	}
	// The delivery path: the CLI marshals the policy onto the node, exactly as
	// project policy publish writes it.
	raw, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"claude-sonnet-5-5"`) {
		t.Fatalf("the node does not carry the IDs: %s", raw)
	}
	got, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v)", got, found, err)
	}
	if got.Routing == nil || got.Routing.Claude == nil {
		t.Fatalf("the routing block did not survive the node: %+v", got.Routing)
	}
	if got.Routing.Claude.Via != RouteOpenRouter || len(got.Routing.Claude.Models) != 2 || got.Routing.Claude.Models[0] != "claude-sonnet-5-5" {
		t.Errorf("routing = %+v", got.Routing.Claude)
	}
	// A node without one decodes to no block: direct (D1b).
	if p, _, err := Decode([]byte(`{"version": 16}`)); err != nil || p.Routing != nil {
		t.Errorf("an absent block = (%+v, %v), want nil and no error", p.Routing, err)
	}
	// And the shapes D1a refuses are refused on the node too, with the key
	// named: a pattern, an empty list under via: openrouter, and a via this
	// Fugaro cannot act on.
	routes := `{"openrouter": {"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["anthropic/claude-sonnet-5.5"], "allow_data_to": ["*"]}}`
	for _, tc := range []struct{ name, routing, want string }{
		{"a glob", `{"claude": {"via": "openrouter", "models": ["claude-*"]}}`, "explicit list"},
		{"an empty list", `{"claude": {"via": "openrouter"}}`, "routing.claude.models"},
		{"an empty via", `{"claude": {"via": ""}}`, "routing.claude.via"},
	} {
		raw := []byte(`{"version": 16, "providers": ` + routes + `, "routing": ` + tc.routing + `}`)
		p, found, err := Decode(raw)
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode = (%v, %v, %v), want a refusal", tc.name, p, found, err)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to name %q", tc.name, err, tc.want)
		}
	}
	// D1b is D1b on the node too (the security review of this slice): a node
	// that routes a Claude ID through a provider which does not claim it, or
	// which claims it without allow_data_to written, is refused — the node is
	// the artifact every run reads, and "the switch is there but inert" is not
	// a state a run reports.
	for _, tc := range []struct{ name, providers, want string }{
		{"no provider claims the ID", `{"openrouter": {"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer", "secret": "openrouter-key", "models": ["deepseek/*"], "allow_data_to": ["*"]}}`, "no provider entry claims it"},
		{"no providers block at all", `{}`, "no provider entry claims it"},
	} {
		raw := []byte(`{"version": 16, "providers": ` + tc.providers + `, "routing": {"claude": {"via": "openrouter", "models": ["claude-sonnet-5-5"]}}}`)
		p, found, err := Decode(raw)
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode = (%v, %v, %v), want a refusal", tc.name, p, found, err)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to name %q", tc.name, err, tc.want)
		}
	}
}

// TestDecodeRefusesFoldEqualMemberNames: encoding/json does not fold a member
// name with strings.ToLower — it folds it with unicode.SimpleFold (fold.go's
// foldName, whose contract is bytes.EqualFold), and SimpleFold has orbits
// ToLower does not reach. U+017F (ſ, LATIN SMALL LETTER LONG S) is the one that
// costs: ToLower leaves it as ſ, while the decoder reads it as 's', so a block
// naming allowed_models and allowed_modelſ was two names to a check built on
// ToLower and one member to the decoder — which keeps the last of the two, so
// the document's visible allow-list was not the one the run was bounded by.
//
// U+212A (K, KELVIN SIGN) is the same fold from the other side and is the
// regression guard: it is fold-equal to 'k', and a folding built on an orbit
// minimum must still refuse it.
//
// The routing switch is where it matters most: `{"via": "direct", "modelſ":
// [...]}` reads as a switch with a model list, from a document that spells the
// member as nothing this Fugaro documents.
func TestDecodeRefusesFoldEqualMemberNames(t *testing.T) {
	const longS = "ſ"  // ſ, fold-equal to s
	const kelvin = "K" // K, fold-equal to k
	for name, raw := range map[string]string{
		"the long s in an allow-list member":       `{"version": 16, "budget": {"mode": "enforce", "allowed_models": ["claude-sonnet-5"], "allowed_model` + longS + `": ["claude-opus-5-5"]}}`,
		"the long s alone in an allow-list member": `{"version": 16, "budget": {"mode": "enforce", "allowed_model` + longS + `": ["claude-opus-5-5"]}}`,
		"the long s in routing.claude.models":      `{"version": 16, "routing": {"claude": {"via": "direct", "model` + longS + `": ["claude-sonnet-5-5"]}}}`,
		"the long s beside routing.claude.models":  `{"version": 16, "routing": {"claude": {"via": "direct", "models": ["claude-sonnet-5-5"], "model` + longS + `": ["claude-opus-5-5"]}}}`,
		"the kelvin sign in a rate":                `{"version": 16, "model_prices": {"deepseek/deepseek-v4-flash": {"input_per_m": 5, "output_per_m": 1, "web_search_per_1k": 0.01, "web_search_per_1` + kelvin + `": 9}}}`,
		"the kelvin sign alone in a rate":          `{"version": 16, "model_prices": {"deepseek/deepseek-v4-flash": {"input_per_m": 5, "output_per_m": 1, "web_search_per_1` + kelvin + `": 9}}}`,
	} {
		p, found, err := Decode([]byte(raw))
		if err == nil || p != nil || !found {
			t.Errorf("%s: Decode(%s) = (%v, %v, %v), want a refusal", name, raw, p, found, err)
			continue
		}
		if !strings.Contains(err.Error(), "fold") && !strings.Contains(err.Error(), "spells") && !strings.Contains(err.Error(), "unknown field") {
			t.Errorf("%s: err = %v, want it to say why the name is refused", name, err)
		}
	}
	// The documented spelling is still read, ſ nowhere in it.
	p, found, err := Decode([]byte(`{"version": 16, "budget": {"mode": "enforce", "allowed_models": ["claude-sonnet-5"]}, "routing": {"claude": {"via": "direct", "models": ["claude-sonnet-5-5"]}}}`))
	if err != nil || !found || p == nil || len(p.Budget.AllowedModels) != 1 || len(p.Routing.Claude.Models) != 1 {
		t.Fatalf("a correctly spelled node was refused: (%v, %v, %v)", p, found, err)
	}
}

// TestReviewFloorDecodeStrict: the owner's review-level floor is the one
// member of the node that bounds how much review a launcher-written layer may
// turn off (D722, G1), so a name this Fugaro cannot read is refused rather
// than dropped — a dropped level is a run reviewing less than the owner
// required, and the node is hand-writable. It also pins the shape a project
// with no floor publishes: no member at all, so the node of such a project is
// what it was before the member existed.
func TestReviewFloorDecodeStrict(t *testing.T) {
	p, found, err := Decode([]byte(`{"version": 16, "review_floor": {"pro": ["l2"], "critical": ["l2", "l3"]}}`))
	if err != nil || !found {
		t.Fatalf("the correctly spelled floor was refused: %v", err)
	}
	want := map[rigor.Rigor][]policy.Level{rigor.Pro: {policy.LevelL2}, rigor.Critical: {policy.LevelL2, policy.LevelL3}}
	if !reflect.DeepEqual(p.ReviewFloor, want) {
		t.Errorf("ReviewFloor = %v, want %v", p.ReviewFloor, want)
	}
	if p.UnknownKeys != nil {
		t.Errorf("review_floor is listed as an unknown key: %v", p.UnknownKeys)
	}

	for _, tc := range []struct{ name, body, want string }{
		{"an unknown mode", `{"prod": ["l2"]}`, "is not a rigor mode"},
		{"a mode in another case", `{"PRO": ["l2"]}`, "is not a rigor mode"},
		{"an unknown level", `{"pro": ["l4"]}`, "is not a review level"},
		{"a level in another case", `{"pro": ["L2"]}`, "is not a review level"},
		{"a repeated level", `{"pro": ["l2", "l2"]}`, "is listed twice"},
		{"a mode with no level", `{"pro": []}`, "a floor with no level in it says nothing"},
		{"a mode named twice", `{"pro": ["l2"], "pro": ["l3"]}`, "names \"pro\" twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(`{"version": 16, "review_floor": ` + tc.body + `}`))
			if err == nil || p != nil || !found || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Decode = (%v, %v, %v), want a refusal naming %q", p, found, err, tc.want)
			}
		})
	}

	// A written empty block is no floor, and a policy that sets none marshals
	// no member: the publisher writes this struct, so the member's absence is
	// what keeps a floorless project's node byte for byte what it was.
	empty, found, err := Decode([]byte(`{"version": 16, "review_floor": {}}`))
	if err != nil || !found || len(empty.ReviewFloor) != 0 {
		t.Fatalf("Decode({\"review_floor\": {}}) = (%v, %v, %v), want no floor", empty, found, err)
	}
	for _, raw := range []string{`{"version": 16}`, `{"version": 16, "review_floor": null}`} {
		q, _, err := Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if q.ReviewFloor != nil {
			t.Errorf("Decode(%s).ReviewFloor = %v, want nil", raw, q.ReviewFloor)
		}
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "review_floor") {
			t.Errorf("a policy with no floor marshals one: %s", b)
		}
	}
}

// TestPolicyDecodesFollowupMember: the project's own follow-up trust (R1) is a
// top-level member this Fugaro reads, so the key is no longer an unknown one and
// the block arrives whole. It is the list the runner takes when a repository's
// own file is silent about followup.trusted (R5), and an absent member is a
// project that states no trust of its own.
func TestPolicyDecodesFollowupMember(t *testing.T) {
	p, found, err := Decode([]byte(`{"version": 16, "followup": {"trusted": ["12345", "557058:00000000-0000-0000-0000-000000000001"], "allow_public": true}}`))
	if err != nil || !found {
		t.Fatalf("the owner's followup block was refused: (%v, %v)", p, err)
	}
	if p.Followup == nil {
		t.Fatal("Followup = nil, want the decoded block")
	}
	if want := []string{"12345", "557058:00000000-0000-0000-0000-000000000001"}; !slices.Equal(p.Followup.Trusted, want) {
		t.Errorf("Trusted = %v, want %v", p.Followup.Trusted, want)
	}
	if !p.Followup.AllowPublic {
		t.Error("AllowPublic = false, want true")
	}
	if p.UnknownKeys != nil {
		t.Errorf("followup is listed as an unknown key: %v", p.UnknownKeys)
	}
	// A policy that states none carries no member and marshals none: the node of
	// such a project is what it was before the member existed.
	for _, raw := range []string{`{"version": 16}`, `{"version": 16, "followup": null}`} {
		q, _, err := Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if q.Followup != nil {
			t.Errorf("Decode(%s).Followup = %v, want nil", raw, q.Followup)
		}
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "followup") {
			t.Errorf("a policy with no followup marshals one: %s", b)
		}
	}
}

// TestPolicyRefusesABadFollowupEntry: an entry the local config's loader refuses
// is refused here too (R2), so a trust list the owner wrote cannot become a
// different list by way of the node. The refusal names both formats, because
// which one applies is the repository's provider's answer and the node holds one
// list for every repository.
func TestPolicyRefusesABadFollowupEntry(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"neither format", `{"trusted": ["octocat"]}`, "not an account ID"},
		{"a bad Bitbucket account_id", `{"trusted": ["557058:00000000-0000-0000-0000-00000000000G"]}`, "not an account ID"},
		{"listed twice", `{"trusted": ["12345", "12345"]}`, "is listed twice"},
		{"empty", `{"trusted": [""]}`, "must not be empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(`{"version": 16, "followup": ` + tc.body + `}`))
			if err == nil || p != nil || !found || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Decode = (%v, %v, %v), want a refusal naming %q", p, found, err, tc.want)
			}
		})
	}
}

// TestVerifierAccountsIsUnknownToAReaderThatPredatesIt is the key's skew as a
// test rather than a sentence (C3.9g3, D1075): this binary reads a node that
// carries verifier_accounts and lists no unknown key at all, while a reader
// older than the key — the one every CLI was before this release — lists it and
// refuses the node. The older reader is not reached by spelling a key this
// package does not model, because KnownTopLevelKeys holds this one: the same
// fixture node is decoded twice, once under this key set and once under a copy
// of the list as it stood before the key.
func TestVerifierAccountsIsUnknownToAReaderThatPredatesIt(t *testing.T) {
	raw := []byte(`{"version": 16, "verifier_accounts": ["person-1@example.com", "fugaro-coordinator@proj-1234.iam.gserviceaccount.com"]}`)
	p, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: verifier_accounts is a key this Fugaro reads", p.UnknownKeys)
	}
	if want := []string{"person-1@example.com", "fugaro-coordinator@proj-1234.iam.gserviceaccount.com"}; !slices.Equal(p.VerifierAccounts, want) {
		t.Errorf("VerifierAccounts = %v, want %v", p.VerifierAccounts, want)
	}

	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "verifier_accounts")
	q, found, err := decodeWithKeys(raw, preKey)
	if err != nil || !found {
		t.Fatalf("the reader that predates the key refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"verifier_accounts"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the key lists UnknownKeys = %v, want %v: that is the node a CLI of that age refuses and a runner of it logs", q.UnknownKeys, want)
	}
}

// TestVerifierAccountsDecodeRefusesAMisspeltEntry: an entry is the bare address
// a Google ID token's email claim carries, never the user:/serviceAccount:
// member spelling the installation's IAM lists are written with, so a
// misspelt one is refused where the operator can see it rather than read as a
// list that admits nobody.
func TestVerifierAccountsDecodeRefusesAMisspeltEntry(t *testing.T) {
	// A written empty list is no list, and a policy that sets none marshals no
	// member: the publisher writes this struct, so the absence of the member is
	// what keeps a project naming no verifier byte for byte what it was.
	for _, tc := range []struct{ name, body, want string }{
		{"a member spelling", `["serviceAccount:person-1@example.com"]`, "is an IAM member spelling"},
		{"the user: spelling", `["user:person-1@example.com"]`, "is an IAM member spelling"},
		{"an address with no domain", `["person-1@"]`, "is not an email address"},
		{"an address with no local part", `["@example.com"]`, "is not an email address"},
		{"no address at all", `["person-1"]`, "is not an email address"},
		{"an empty entry", `[""]`, "is not an email address"},
		{"an address with a space", `["person-1 @example.com"]`, "is not an email address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(`{"version": 16, "verifier_accounts": ` + tc.body + `}`))
			if err == nil || p != nil || !found || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Decode = (%v, %v, %v), want a refusal naming %q", p, found, err, tc.want)
			}
		})
	}
	for _, raw := range []string{`{"version": 16}`, `{"version": 16, "verifier_accounts": null}`, `{"version": 16, "verifier_accounts": []}`} {
		q, _, err := Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if len(q.VerifierAccounts) != 0 {
			t.Errorf("Decode(%s).VerifierAccounts = %v, want none", raw, q.VerifierAccounts)
		}
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "verifier_accounts") {
			t.Errorf("a policy with no verifier list marshals one: %s", b)
		}
	}
}

// catalogNode is a node carrying the project's image catalog, in the shape a
// publisher writes one: two entries, the second a Dockerfile at a repository.
const catalogNode = `{"version": 16, "image_catalog": {"entries": [
	{"name": "universal", "tags": ["node"], "default": true, "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}},
	{"name": "rust", "tags": ["cargo"], "source": {"kind": "dockerfile", "repo": "acme/app", "path": "docker/agent.Dockerfile"}}
]}}`

// TestImageCatalogIsDecoded: the block reaches the run whole — every entry, its
// tags, its source and the default marker — because the node is where a job's
// image definition comes from and a member dropped here is an image nobody
// defined. The empty block and the absent member are the same catalog, which is
// the other half of the publisher's promise (D1156): a project that names no
// entry has a node with no member, and that node marshals without one.
func TestImageCatalogIsDecoded(t *testing.T) {
	p, found, err := Decode([]byte(catalogNode))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: image_catalog is a key this Fugaro reads", p.UnknownKeys)
	}
	if p.ImageCatalog == nil || len(p.ImageCatalog.Entries) != 2 {
		t.Fatalf("ImageCatalog = %+v, want the node's two entries", p.ImageCatalog)
	}
	universal := p.ImageCatalog.Entries[0]
	if universal.Name != "universal" || !universal.Default || !slices.Equal(universal.Tags, []string{"node"}) {
		t.Errorf("entries[0] = %+v, want universal marked default with the node tag", universal)
	}
	if universal.Source.Kind != config.SourceImage || universal.Source.Image != "ghcr.io/acme/agent:1.2" {
		t.Errorf("entries[0].source = %+v, want the prebuilt reference", universal.Source)
	}
	if rust := p.ImageCatalog.Entries[1]; rust.Source.Kind != config.SourceDockerfile || rust.Source.Path != "docker/agent.Dockerfile" {
		t.Errorf("entries[1].source = %+v, want the repository pointer", rust.Source)
	}
	for _, raw := range []string{
		`{"version": 16}`,
		`{"version": 16, "image_catalog": null}`,
		`{"version": 16, "image_catalog": {"entries": []}}`,
	} {
		q, found, err := Decode([]byte(raw))
		if err != nil || !found {
			t.Fatalf("Decode(%s) = (%v, %v, %v)", raw, q, found, err)
		}
		if q.ImageCatalog != nil {
			t.Errorf("Decode(%s).ImageCatalog = %+v, want nil: an absent member and a written empty one are one catalog", raw, q.ImageCatalog)
		}
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "image_catalog") {
			t.Errorf("a policy with no catalog marshals one: %s", b)
		}
	}
}

// TestImageCatalogDecodeRefusesWhatTheCarrierWould: the node's block is held to
// the same function the local configuration's loader applies to the same value
// (config.ValidateCatalog), so the file the operator writes and the node a run
// reads cannot disagree about what an entry is — and a definition the node
// accepted and the file refused, or the other way round, would be a repository
// naming an entry one of them has never heard of.
func TestImageCatalogDecodeRefusesWhatTheCarrierWould(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"a name that is not a catalog name", `{"entries": [{"name": "Universal", "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}]}`, "must be a catalog entry name"},
		{"two entries with one name", `{"entries": [{"name": "a", "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}, {"name": "a", "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}]}`, "duplicates entries[0]"},
		{"two defaults", `{"entries": [{"name": "a", "default": true, "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}, {"name": "b", "default": true, "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}]}`, "another entry is already the default"},
		{"a source with no image", `{"entries": [{"name": "a", "source": {"kind": "image"}}]}`, "is required for an image source"},
		{"a source of no known kind", `{"entries": [{"name": "a", "source": {"kind": "nix", "image": "ghcr.io/acme/agent:1.2"}}]}`, "must be dockerfile, inline or image"},
		{"a field of another kind", `{"entries": [{"name": "a", "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2", "repo": "acme/app"}}]}`, "belongs to the dockerfile source; this source is image"},
		{"an unknown member", `{"entries": [{"name": "a", "tag": ["node"], "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}]}`, "unknown field"},
		{"an unknown member of the block", `{"entrie": []}`, "unknown field"},
		{"a source that is not an object", `{"entries": [{"name": "a", "source": "ghcr.io/acme/agent:1.2"}]}`, "source"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"version": 16, "image_catalog": ` + tc.body + `}`)
			_, _, err := Decode(raw)
			if err == nil {
				t.Fatal("the node was accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not name %q: %v", tc.want, err)
			}
		})
	}
}

// TestPolicyDecodeRefusesAnEmptyCatalogEntryName pins that Decode refuses an
// entry with no name (config.ValidateCatalog), which is why DefaultEntry needs
// no empty-name guard of its own.
func TestPolicyDecodeRefusesAnEmptyCatalogEntryName(t *testing.T) {
	for _, body := range []string{
		`{"entries": [{"name": "", "default": true, "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}]}`,
		`{"entries": [{"source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}]}`,
	} {
		raw := []byte(`{"version": 16, "image_catalog": ` + body + `}`)
		_, _, err := Decode(raw)
		if err == nil || !strings.Contains(err.Error(), "must be a catalog entry name") {
			t.Errorf("Decode(%s) = %v, want the empty name refused as a catalog entry name", body, err)
		}
	}
}

// TestImageCatalogDecodeRefusesFoldedMemberNames: encoding/json folds a member
// name before it matches it, so a block that names the same member twice in two
// cases is one member this reader would take the last of — for the default
// marker, that is which image a repository that names nothing runs, decided by
// the order the keys were written in. The check is the one the budget block and
// a model_prices entry are held to.
func TestImageCatalogDecodeRefusesFoldedMemberNames(t *testing.T) {
	for _, body := range []string{
		`{"entries": [{"name": "a", "default": true, "Default": false, "source": {"kind": "image", "image": "ghcr.io/acme/agent:1.2"}}]}`,
		`{"Entries": []}`,
		`{"entries": [{"name": "a", "source": {"Kind": "image", "image": "ghcr.io/acme/agent:1.2"}}]}`,
	} {
		raw := []byte(`{"version": 16, "image_catalog": ` + body + `}`)
		if _, _, err := Decode(raw); err == nil {
			t.Errorf("Decode(%s) was accepted: a member spelled in another case is one encoding/json folds onto the documented one", body)
		}
	}
}

// TestPolicyAcceptsAContextInTheNode: a dockerfile source's context is a member
// of the node's own spelling, so the member allowlist carries it and the
// decoder reads it into the catalog the run is given. A member the allowlist
// did not list would be one encoding/json folds onto a documented name and this
// reader would take whatever the node wrote, which is what the refusal beside
// this test is about.
func TestPolicyAcceptsAContextInTheNode(t *testing.T) {
	raw := []byte(`{"version": 16, "image_catalog": {"entries": [
		{"name": "rust", "tags": ["cargo"], "source": {"kind": "dockerfile", "repo": "acme/app", "path": "ci/Dockerfile", "context": "."}}
	]}}`)
	p, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if p.ImageCatalog == nil || len(p.ImageCatalog.Entries) != 1 {
		t.Fatalf("ImageCatalog = %+v, want the node's one entry", p.ImageCatalog)
	}
	if got := p.ImageCatalog.Entries[0].Source.Context; got != "." {
		t.Errorf("source.context = %q, want the repository root the node names", got)
	}
}

// TestPolicyRefusesAnUnknownSourceMember: the source's members are the
// documented spelling and nothing else, so a member the allowlist does not list
// is refused rather than folded onto one it does — encoding/json matches a
// member name case-insensitively, so a node spelling `Context` would otherwise
// decide a build's context from a key this Fugaro never documents.
func TestPolicyRefusesAnUnknownSourceMember(t *testing.T) {
	for _, body := range []string{
		`{"entries": [{"name": "a", "source": {"kind": "dockerfile", "repo": "acme/app", "path": "ci/Dockerfile", "Context": "."}}]}`,
		`{"entries": [{"name": "a", "source": {"kind": "dockerfile", "repo": "acme/app", "path": "ci/Dockerfile", "contexts": "."}}]}`,
	} {
		raw := []byte(`{"version": 16, "image_catalog": ` + body + `}`)
		if _, _, err := Decode(raw); err == nil {
			t.Errorf("Decode(%s) was accepted: a source member outside the documented spelling is one this reader would fold onto a member it knows", body)
		}
	}
}

// TestImageCatalogIsUnknownToAReaderThatPredatesIt is D1156's skew as a test
// rather than a sentence, and it is the verifier list's test in shape: this
// binary reads a node that carries image_catalog and lists no unknown key,
// while a reader older than the key — every CLI was one before this release —
// lists it and refuses the node, which is why an installation that names a
// catalog upgrades its launchers before they launch again. The older reader is
// not reached by spelling a key this package does not model, because
// KnownTopLevelKeys holds this one: the same node is decoded twice, once under
// this key set and once under a copy of the list as it stood before the key.
func TestImageCatalogIsUnknownToAReaderThatPredatesIt(t *testing.T) {
	raw := []byte(catalogNode)
	p, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: image_catalog is a key this Fugaro reads", p.UnknownKeys)
	}

	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "image_catalog")
	q, found, err := decodeWithKeys(raw, preKey)
	if err != nil || !found {
		t.Fatalf("the reader that predates the key refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"image_catalog"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the key lists UnknownKeys = %v, want %v: that is the node a CLI of that age refuses and a runner of it logs", q.UnknownKeys, want)
	}
}

// TestPolicyUnknownKeysStillListsBinariesForAnOlderReader is the wrong
// direction of the binaries member, and it is the reason the version bump and
// the member are one change (D990).
//
// A reader that predates `binaries` tolerates the key — every unknown
// top-level key is tolerated (P8) — and lists it in UnknownKeys while decoding
// past it. That is not a refusal, and for this key it must not be the answer a
// released runner gives: a version-5 image that read a version-6 node carrying
// `binaries` would enforce no rule at all while the owner believed a list was
// published, and the run would end a draft with nothing saying why. The bump
// to version 6 — the version the member arrived at (AR0) — is what turned that
// silence into the documented skew (RunnerSkew), so what this test pins is the
// state the bump exists to remove:
// the member is known here, and a reader of the release before it would only
// list it.
func TestPolicyUnknownKeysStillListsBinariesForAnOlderReader(t *testing.T) {
	raw := []byte(`{"version": ` + itoa(Version) + `, "budget": {"mode": "observe"}, "binaries": {"allow": ["brand/*.png"]}}`)
	p, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: binaries is a key this Fugaro reads", p.UnknownKeys)
	}
	if want := []string{"brand/*.png"}; !slices.Equal(p.BinariesAllow(), want) {
		t.Errorf("BinariesAllow() = %v, want %v", p.BinariesAllow(), want)
	}
	// The reader of the release before this one, modelled the only way this
	// package can model it: the same decoder with the key taken out of the
	// table it reads against. It tolerates the member and lists it, which is
	// the whole of what stops that reader being wrong about the node — and it
	// is nothing, which is why the version on the node has to.
	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "binaries")
	q, found, err := decodeWithKeys([]byte(`{"version": `+itoa(Version)+`, "binaries": {"allow": ["brand/*.png"]}}`), preKey)
	if err != nil || !found {
		t.Fatalf("the reader that predates the key refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"binaries"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the key lists UnknownKeys = %v, want %v: that is the node a CLI of that age refuses and a runner of it logs, and the version bump is what makes the runner's answer a skew instead", q.UnknownKeys, want)
	}
	// What this model cannot show is the other half — a released version-5
	// binary has no decode block for the member and would run with no rule at
	// all while the owner believed a list was published. There is one decode
	// path in this package, so the deletion above models the listing and not
	// the ignoring, and no fixture here can model a released binary's own
	// reader; the ignoring is what D990's bump refuses.
}

// imageMapNode is the published node the image setup skill's map lands in
// (D1906): one repository to the catalog entry its jobs run, under the key the
// node holds it as — escKey's spelling, because RTDB refuses a key containing
// the "/" every repository name has (ImageMap). It carries no bake_repos, so
// the two members are exercised apart: a project that answered nothing keeps
// D1901's default.
const imageMapNode = `{"version": 16, "image_map": {"acme%2Fapp": "api", "acme%2Fweb": "frontend"}}`

// TestPolicyImageMapStrictDecode: the map is a key this Fugaro reads, and
// what it refuses is what a silently dropped entry would cost — a repository
// whose image never applies because its key or its value is a spelling no
// reader looks up.
func TestPolicyImageMapStrictDecode(t *testing.T) {
	p, found, err := Decode([]byte(imageMapNode))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: image_map is a key this Fugaro reads", p.UnknownKeys)
	}
	want := ImageMap{"acme/app": "api", "acme/web": "frontend"}
	if !reflect.DeepEqual(p.ImageMap, want) {
		t.Errorf("ImageMap = %v, want %v", p.ImageMap, want)
	}

	// A reader that predates the key lists it and goes on: the node is newer
	// than that Fugaro, which is P8's whole point, and the runner of that
	// release logs the key rather than refusing the policy.
	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "image_map")
	q, found, err := decodeWithKeys([]byte(imageMapNode), preKey)
	if err != nil || !found {
		t.Fatalf("the reader that predates the key refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"image_map"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the key lists UnknownKeys = %v, want %v: that is the node a CLI of that age refuses and a runner of it logs", q.UnknownKeys, want)
	}

	for _, tc := range []struct{ name, node, want string }{
		{
			"a value that is not a catalog entry name",
			`{"version": 16, "image_map": {"acme%2Fapp": "API Image"}}`,
			"must be a catalog entry name",
		},
		{
			"a key that is not a repository name",
			`{"version": 16, "image_map": {"not a repository": "api"}}`,
			"image_map key is a repository name",
		},
		{
			"a key in another case",
			`{"version": 16, "image_map": {"Acme%2FApp": "api"}}`,
			"image_map key is a repository name",
		},
		{
			"a key with a truncated escape",
			`{"version": 16, "image_map": {"acme%2": "api"}}`,
			"truncated escape",
		},
		{
			"one key twice",
			`{"version": 16, "image_map": {"acme%2Fapp": "api", "acme%2Fapp": "web"}}`,
			"twice",
		},
		{
			"one repository under two spellings",
			`{"version": 16, "image_map": {"acme%2Fapp": "api", "acme/app": "web"}}`,
			"are both the repository",
		},
		{
			"a value that is not a string",
			`{"version": 16, "image_map": {"acme%2Fapp": 7}}`,
			"cannot unmarshal",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := Decode([]byte(tc.node))
			if err == nil {
				t.Fatalf("Decode(%s) was accepted, want a refusal naming %q", tc.node, tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Decode(%s) = %v, want it to name %q", tc.node, err, tc.want)
			}
		})
	}
}

// TestPolicyImageMapMarshalsEscapedKeys: the node's spelling of a mapping is
// the escaped one, because RTDB rejects a key containing the "/" of a
// repository name — the write is refused whole, with a 400 and nothing stored —
// so a map published under the names themselves would leave every run of the
// project on the catalog's default image with the publish failed. What is read
// back is the name a --repo reads as, so the escape never reaches a reader.
func TestPolicyImageMapMarshalsEscapedKeys(t *testing.T) {
	p, found, err := Decode([]byte(imageMapNode))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	raw, err := json.Marshal(p.ImageMap)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); got != `{"acme%2Fapp":"api","acme%2Fweb":"frontend"}` {
		t.Errorf("the block marshals %s, want the escaped keys: a key with a slash in it is refused by RTDB and the publish of the whole node fails", got)
	}
	// The other direction: the bytes this package writes are the bytes it reads,
	// and what comes back is the names the map was built from.
	var again ImageMap
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatalf("this package's own bytes are not read back: %v", err)
	}
	if !reflect.DeepEqual(again, p.ImageMap) {
		t.Errorf("the round trip gives ImageMap = %v, want %v", again, p.ImageMap)
	}
}

// TestPolicyImageMapEmptyIsAbsent: a written empty map and an absent member
// are one statement, and it marshals without the member — so a project that
// maps nothing has a node byte for byte what it had before the key existed,
// which is what keeps the key's skew out of every launcher's way (the promise
// image_catalog's own emptiness keeps).
func TestPolicyImageMapEmptyIsAbsent(t *testing.T) {
	p, found, err := Decode([]byte(`{"version": 16, "image_map": {}}`))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if p.ImageMap != nil {
		t.Errorf("ImageMap = %v, want nil: a written empty map is no map", p.ImageMap)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "image_map") {
		t.Errorf("the node marshals with the member: %s", raw)
	}
}

// TestBakeReposDefaultsTrue: absent means yes (D1901), so the answer a reader
// acts on is BakesRepos and never the pointer — a project that never answered
// the wizard's question bakes its repositories, and only a written false says
// otherwise.
func TestBakeReposDefaultsTrue(t *testing.T) {
	for _, tc := range []struct {
		name string
		node string
		want bool
	}{
		{"the member is absent", `{"version": 16}`, true},
		{"the member is written true", `{"version": 16, "bake_repos": true}`, true},
		{"the member is written false", `{"version": 16, "bake_repos": false}`, false},
		{"the member is written null", `{"version": 16, "bake_repos": null}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(tc.node))
			if err != nil || !found {
				t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
			}
			if len(p.UnknownKeys) != 0 {
				t.Errorf("UnknownKeys = %v, want none: bake_repos is a key this Fugaro reads", p.UnknownKeys)
			}
			if got := p.BakesRepos(); got != tc.want {
				t.Errorf("BakesRepos = %v, want %v", got, tc.want)
			}
		})
	}
	if (*Policy)(nil).BakesRepos() != true {
		t.Error("a nil policy does not bake, want it to: an absent node is every default")
	}

	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "bake_repos")
	q, found, err := decodeWithKeys([]byte(`{"version": 16, "bake_repos": false}`), preKey)
	if err != nil || !found {
		t.Fatalf("the reader that predates the key refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"bake_repos"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the key lists UnknownKeys = %v, want %v", q.UnknownKeys, want)
	}
}

// imageServicesNode is a node carrying the services a catalog entry's image
// provides (D1904): the two entries the fixture catalog declares, one with a
// service and one with three.
const imageServicesNode = `{"version": 16, "image_services": {"api": ["postgres"], "web": ["postgres", "redis", "firebase"]}}`

// TestPolicyImageServicesStrictDecode: image_services decodes into the field a
// run reads — the entry's own list, keyed by the entry's name — and a block
// whose keys or values are not the ones this reader can hand the services
// script is refused here rather than at the run that would start them.
func TestPolicyImageServicesStrictDecode(t *testing.T) {
	p, found, err := Decode([]byte(imageServicesNode))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: image_services is a key this Fugaro reads", p.UnknownKeys)
	}
	want := ImageServices{"api": {"postgres"}, "web": {"postgres", "redis", "firebase"}}
	if !reflect.DeepEqual(p.ImageServices, want) {
		t.Errorf("ImageServices = %v, want %v", p.ImageServices, want)
	}
	if got := strings.Join(p.ServicesFor("api"), " "); got != "postgres" {
		t.Errorf("ServicesFor(api) = %q, want postgres", got)
	}
	// A policy with no block, and a nil one, answer the same thing: no entry
	// provides anything this policy says.
	var none *Policy
	if got := none.ServicesFor("api"); got != nil {
		t.Errorf("a nil policy's ServicesFor(api) = %v, want nil", got)
	}
	if got := p.ServicesFor("frontend"); got != nil {
		t.Errorf("ServicesFor of an entry the block does not name = %v, want nil", got)
	}
	// An empty block is no block: a project that declares no service writes no
	// member, and the two spellings read the same way (the catalog's rule).
	q, found, err := Decode([]byte(`{"version": 16, "image_services": {}}`))
	if err != nil || !found {
		t.Fatalf("Decode of a written empty block = (%v, %v, %v), want the node read", q, found, err)
	}
	if q.ImageServices != nil {
		t.Errorf("ImageServices of a written empty block = %v, want nil", q.ImageServices)
	}

	for _, tc := range []struct{ name, node, want string }{
		{
			"an unknown service name",
			`{"version": 16, "image_services": {"api": ["mysql"]}}`,
			"must be one of postgres, redis, firebase",
		},
		{
			"a service named twice",
			`{"version": 16, "image_services": {"api": ["redis", "redis"]}}`,
			"named twice",
		},
		{
			"an entry that names no service",
			`{"version": 16, "image_services": {"api": []}}`,
			"names at least one service",
		},
		{
			"a key that is not a catalog entry name",
			`{"version": 16, "image_services": {"API Image": ["redis"]}}`,
			"must be a catalog entry name",
		},
	} {
		if _, _, err := Decode([]byte(tc.node)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Decode(%s) = %v, want the refusal naming %q", tc.name, tc.node, err, tc.want)
		}
	}
}

// TestEntryServicesRunInFlightKeepsReading is F20's answer and the HARD RULE's
// test: a reader of the release BEHIND reads a node that carries the services
// (D1904). It has to, because the node is re-read while runs are in flight —
// the credentials service reads it per model call — so a member that made such
// a reader refuse the whole policy would stop runs `fugaro update` promised to
// leave alone.
//
// The services therefore travel as a key of their own at the TOP level, where
// every unknown key is listed in UnknownKeys and tolerated (P8), and NOT as a
// member of an entry: an entry member is refused whole by the strict
// image_catalog decode, which the second half pins — the same key written on
// an entry is an error, so the top-level key is the only shape that holds.
func TestEntryServicesRunInFlightKeepsReading(t *testing.T) {
	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "image_services")
	q, found, err := decodeWithKeys([]byte(`{"version": 16, "base_branch": "main", `+
		`"image_services": {"api": ["postgres"]}}`), preKey)
	if err != nil || !found || q == nil {
		t.Fatalf("the reader of the release behind refused the node: (%v, %v, %v) — a run in flight would stop on it", q, found, err)
	}
	if q.BaseBranch != "main" {
		t.Errorf("BaseBranch = %q: the rest of the node must still be read", q.BaseBranch)
	}
	if want := []string{"image_services"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("UnknownKeys = %v, want %v: that is the node a CLI of that age refuses and a runner of it logs", q.UnknownKeys, want)
	}
	// This binary still fills the field from the key it tolerates — it is the
	// reader that knows the key, handed the older reader's key set — and that
	// is the whole of what a reader of the older release lacks: the code to
	// read it. What the older reader does with the bytes is decided by the
	// key set alone, and that is what makes it go on rather than stop.

	// The member shape is the one that does not hold: an entry carrying
	// `services` is refused by the strict decode of the whole policy, which is
	// what F20 is about and why the fact travels top-level.
	_, _, err = Decode([]byte(`{"version": 16, "image_catalog": {"entries": [` +
		`{"name": "api", "tags": ["node"], "source": {"kind": "inline", "inline": "FROM node:24\n"}, "services": ["postgres"]}]}}`))
	if err == nil || !strings.Contains(err.Error(), "services") {
		t.Fatalf("Decode of an entry carrying services = %v, want the unknown-member refusal: an entry member is what a reader of the release behind refuses whole", err)
	}
}

// TestImageServicesFromCatalog: the publisher's one derivation, from the
// catalog's own entries (D1904) — one member per entry that declares a
// service, under the entry's own name, and nil for a catalog that declares
// none, which is what keeps a project that uses no service byte for byte what
// its node was.
func TestImageServicesFromCatalog(t *testing.T) {
	cat := &config.Catalog{Entries: []config.Entry{
		{Name: "api", Services: []string{"postgres"}},
		{Name: "static"},
		{Name: "web", Services: []string{"postgres", "redis", "firebase"}},
	}}
	got := ImageServicesFromCatalog(cat)
	want := ImageServices{"api": {"postgres"}, "web": {"postgres", "redis", "firebase"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ImageServicesFromCatalog = %v, want %v", got, want)
	}
	if got := ImageServicesFromCatalog(&config.Catalog{Entries: []config.Entry{{Name: "static"}}}); got != nil {
		t.Errorf("a catalog declaring no service derives %v, want nil", got)
	}
	if got := ImageServicesFromCatalog(nil); got != nil {
		t.Errorf("no catalog derives %v, want nil", got)
	}
	// The derivation is the node's own rule: what it writes decodes back.
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	p, found, err := Decode([]byte(`{"version": 16, "image_services": ` + string(raw) + `}`))
	if err != nil || !found || !reflect.DeepEqual(p.ImageServices, want) {
		t.Errorf("the derived block does not decode back: (%v, %v, %v)", p, found, err)
	}
}

// TestOrchestratorEnabledFalseWins is R1's own red step, and the rule the key
// is: the daemon launches runs unless the policy writes false (D2701, D2739).
//
// False is the only value that can undo the daemon's work, and it is the only
// one the node has to keep. A layer that writes nothing passes on what the layer
// under it decided, and so does one that writes true — which is why the member
// is a pointer rather than a bool whose zero value would read as "off", and why
// the key merges by the ceiling rule (the registry's Tighten row, and
// internal/policy's Merge for a run's own layers): whatever layer writes false
// decides, and no layer turns it back on over one.
func TestOrchestratorEnabledFalseWins(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{"absent: the default is on", `{"version": 16}`, true},
		{"written true: the default restated", `{"version": 16, "orchestrator_enabled": true}`, true},
		{"written null: no statement at all", `{"version": 16, "orchestrator_enabled": null}`, true},
		{"written false: the daemon launches nothing", `{"version": 16, "orchestrator_enabled": false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(tc.raw))
			if err != nil || !found {
				t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
			}
			if len(p.UnknownKeys) != 0 {
				t.Errorf("UnknownKeys = %v, want none: orchestrator_enabled is a key this Fugaro reads", p.UnknownKeys)
			}
			if got := p.OrchestratorOn(); got != tc.want {
				t.Errorf("OrchestratorOn() = %v, want %v: absent is on, and only a written false turns the daemon off", got, tc.want)
			}
			// The pointer is the difference the default rests on: nil is "this
			// policy says nothing", and a false one is a statement the node
			// keeps — which is what a merge reads as the winner.
			switch {
			case p.OrchestratorEnabled == nil && !tc.want:
				t.Error("a policy that writes false decodes to a nil member: the statement is lost, and the reader falls back to the default that launches")
			case p.OrchestratorEnabled != nil && tc.raw == `{"version": 16}`:
				t.Error("a policy that writes no member carries one: the node of a project that never answered is not byte for byte what it was")
			}
		})
	}

	// A written false survives the round trip — it is the one value the node has
	// to keep — while a policy that writes no member writes none.
	off, _, err := Decode([]byte(`{"version": 16, "orchestrator_enabled": false}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(off)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"orchestrator_enabled":false`) {
		t.Errorf("a policy whose switch is off marshals %s, want the member written: the writer that round trips a node would drop the owner's own answer", b)
	}

	// Every other JSON kind is refused where the operator can see it, rather
	// than read as a truthy or zero value: a switch that hands orchestration
	// back is the last place a typo may mean "on".
	for _, body := range []string{`"false"`, `1`, `0`, `[]`, `{}`} {
		p, found, err := Decode([]byte(`{"version": 16, "orchestrator_enabled": ` + body + `}`))
		if err == nil || p != nil || !found || !strings.Contains(err.Error(), "orchestrator_enabled") {
			t.Errorf("Decode(orchestrator_enabled: %s) = (%v, %v, %v), want a refusal naming the key", body, p, found, err)
		}
	}

	// The key's spelling is the node's: another case is the same key folded by
	// encoding/json, so the value under it would be read or not depending on
	// the order the document was written in (checkTopLevelNames).
	p, found, err := Decode([]byte(`{"version": 16, "Orchestrator_Enabled": false}`))
	if err == nil || p != nil || !found || !strings.Contains(err.Error(), "orchestrator_enabled") {
		t.Errorf("Decode with the key in another case = (%v, %v, %v), want a refusal naming the spelling this Fugaro reads", p, found, err)
	}
}

// TestIssueSyncStrictAndMirrorDefaultsFalse: the project's issue adapter
// (D2733, D2719) is decoded strictly, member by member and entry by entry, and
// an unset mirror means off — the backlog stays internal until the owner says
// otherwise, so the default is the direction that opens no issue in anybody's
// repository.
func TestIssueSyncStrictAndMirrorDefaultsFalse(t *testing.T) {
	// What the block reads, and what the mirror answers.
	for _, tc := range []struct {
		name   string
		body   string
		repos  []string
		mirror bool
	}{
		{"repos and an explicit false", `{"github": {"repos": ["acme/app", "acme/lib"], "mirror": false}}`, []string{"acme/app", "acme/lib"}, false},
		{"repos alone: mirror defaults off", `{"github": {"repos": ["acme/app"]}}`, []string{"acme/app"}, false},
		{"mirror on", `{"github": {"repos": ["acme/app"], "mirror": true}}`, []string{"acme/app"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(`{"version": 16, "issue_sync": ` + tc.body + `}`))
			if err != nil || !found {
				t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
			}
			if p.IssueSync == nil || p.IssueSync.GitHub == nil {
				t.Fatalf("IssueSync = %+v, want the github block read", p.IssueSync)
			}
			if !slices.Equal(p.IssueSync.GitHub.Repos, tc.repos) {
				t.Errorf("repos = %v, want %v", p.IssueSync.GitHub.Repos, tc.repos)
			}
			if got := p.IssueSync.GitHub.MirrorOn(); got != tc.mirror {
				t.Errorf("MirrorOn() = %v, want %v: mirror is false unless the node writes it true", got, tc.mirror)
			}
			if len(p.UnknownKeys) != 0 {
				t.Errorf("UnknownKeys = %v, want none: issue_sync is a key this Fugaro reads", p.UnknownKeys)
			}
		})
	}

	// The block is strict: a member it does not model is refused rather than
	// dropped, nested members included, and so is a modelled member in another
	// case or one written twice — the four spellings that would otherwise read
	// as one key or as no key at all.
	for _, tc := range []struct{ name, body, want string }{
		{"an unknown member of the block", `{"github": {"repos": ["acme/app"]}, "jira": {}}`, "issue_sync"},
		{"an unknown member of github", `{"github": {"repos": ["acme/app"], "mirror_issues": true}}`, "mirror_issues"},
		{"a member of github in another case", `{"github": {"Repos": ["acme/app"]}}`, "repos"},
		{"the block's member in another case", `{"Github": {"repos": ["acme/app"]}}`, "github"},
		{"a member written twice", `{"github": {"repos": ["acme/app"]}, "github": {"repos": ["acme/lib"]}}`, "twice"},
		{"github not an object", `{"github": ["acme/app"]}`, "issue_sync"},
		{"mirror not a bool", `{"github": {"repos": ["acme/app"], "mirror": "yes"}}`, "mirror"},
		{"repos not a list", `{"github": {"repos": "acme/app"}}`, "repos"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, found, err := Decode([]byte(`{"version": 16, "issue_sync": ` + tc.body + `}`))
			if err == nil || p != nil || !found || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Decode(issue_sync: %s) = (%v, %v, %v), want a refusal naming %q", tc.body, p, found, err, tc.want)
			}
		})
	}

	// Every entry is a canonical repository name, and no repository is named
	// twice: the adapter lists and opens issues by the name, so an entry in
	// another case is a repository no lookup reaches, and a name written twice
	// is one repository's issues ingested twice.
	for _, body := range []string{
		`{"github": {"repos": ["Acme/App"]}}`,
		`{"github": {"repos": ["acme/app.git"]}}`,
		`{"github": {"repos": ["acme"]}}`,
		`{"github": {"repos": [""]}}`,
		`{"github": {"repos": ["acme/app", "acme/app"]}}`,
	} {
		p, found, err := Decode([]byte(`{"version": 16, "issue_sync": ` + body + `}`))
		if err == nil || p != nil || !found || !strings.Contains(err.Error(), "repos") {
			t.Errorf("Decode(issue_sync: %s) = (%v, %v, %v), want a refusal naming the entry", body, p, found, err)
		}
	}

	// A block that decides nothing is no block: the daemon walks the
	// repositories the block names and no others, so a block naming none has
	// nothing to sync — and the mirror switch is a decision about those
	// repositories' items. Each of these writes no member, which is what keeps
	// the node of a project that configures no adapter byte for byte what it
	// was; a mirror turned on with no repository is a statement, and is kept.
	for _, raw := range []string{
		`{"version": 16}`,
		`{"version": 16, "issue_sync": null}`,
		`{"version": 16, "issue_sync": {}}`,
		`{"version": 16, "issue_sync": {"github": null}}`,
		`{"version": 16, "issue_sync": {"github": {}}}`,
		`{"version": 16, "issue_sync": {"github": {"repos": []}}}`,
		`{"version": 16, "issue_sync": {"github": {"mirror": false}}}`,
	} {
		p, _, err := Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if p.IssueSync != nil {
			t.Errorf("Decode(%s).IssueSync = %+v, want nil: a block that names no repository and leaves the mirror off decides nothing", raw, p.IssueSync)
		}
	}
	p, _, err := Decode([]byte(`{"version": 16, "issue_sync": {"github": {"mirror": true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.IssueSync == nil || !p.IssueSync.GitHub.MirrorOn() {
		t.Errorf("Decode of a block that turns the mirror on reads %+v, want the statement kept: it is a decision about the items of every repository the block names, and a written one is the owner's own answer", p.IssueSync)
	}
}

// TestOlderReaderToleratesNewTopLevelKeys is the two keys' skew as a test rather
// than a sentence (F35, F46, P8): this binary reads a node that carries
// orchestrator_enabled and issue_sync and lists no unknown key at all, while a
// reader older than the keys — the one every CLI was before this release —
// lists them in UnknownKeys and reads everything else unchanged. The older
// reader is not reached by spelling a key this package does not model, because
// KnownTopLevelKeys holds both: the same fixture node is decoded twice, once
// under this key set and once under a copy of the list as it stood before them.
func TestOlderReaderToleratesNewTopLevelKeys(t *testing.T) {
	raw := []byte(`{"version": 16, "budget": {"mode": "observe", "per_run_usd": 5}, "orchestrator_enabled": false, "issue_sync": {"github": {"repos": ["acme/app"]}}}`)
	p, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: both keys are ones this Fugaro reads", p.UnknownKeys)
	}
	if p.OrchestratorOn() {
		t.Error("OrchestratorOn() = true, want the written false: this binary reads the switch")
	}
	if p.IssueSync == nil || p.IssueSync.GitHub == nil || !slices.Equal(p.IssueSync.GitHub.Repos, []string{"acme/app"}) {
		t.Errorf("IssueSync = %+v, want the block this binary reads", p.IssueSync)
	}

	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "orchestrator_enabled")
	delete(preKey, "issue_sync")
	q, found, err := decodeWithKeys(raw, preKey)
	if err != nil || !found {
		t.Fatalf("the reader that predates the keys refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"issue_sync", "orchestrator_enabled"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the keys lists UnknownKeys = %v, want %v: that is the node a CLI of that age refuses and a runner of it logs", q.UnknownKeys, want)
	}
	// The rest of the node decodes unchanged, which is the whole point of the
	// keys being top-level ones: a member of a block would have made that reader
	// refuse the policy whole (F35).
	if q.Version != 16 || q.Budget.PerRunUSD != 5 {
		t.Errorf("the reader that predates the keys read version %d and a per-run cap of %v, want the node's own 16 and 5: a top-level key the reader does not know costs it nothing else", q.Version, q.Budget.PerRunUSD)
	}
}

// TestPolicyWithoutNewKeysUnchanged: a project that sets neither key publishes
// no member for either, so its node is byte for byte what it was before the two
// existed — the promise every optional member of this node keeps, and the one
// that keeps a release from making every project's policy a node an older CLI
// refuses.
func TestPolicyWithoutNewKeysUnchanged(t *testing.T) {
	for _, raw := range []string{
		`{"version": 16}`,
		`{"version": 16, "orchestrator_enabled": null, "issue_sync": null}`,
		`{"version": 16, "issue_sync": {}}`,
		`{"version": 16, "issue_sync": {"github": {}}}`,
	} {
		p, found, err := Decode([]byte(raw))
		if err != nil || !found {
			t.Fatalf("Decode(%s) = (%v, %v, %v), want the node read", raw, p, found, err)
		}
		if p.OrchestratorEnabled != nil || p.IssueSync != nil {
			t.Errorf("Decode(%s) = {%v, %+v}, want both members nil: the node says nothing about either key", raw, p.OrchestratorEnabled, p.IssueSync)
		}
		if !p.OrchestratorOn() {
			t.Errorf("Decode(%s): OrchestratorOn() = false, want the default that launches", raw)
		}
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, member := range []string{"orchestrator_enabled", "issue_sync"} {
			if strings.Contains(string(b), member) {
				t.Errorf("a policy that sets no %s marshals one: %s", member, b)
			}
		}
	}
}

// TestProjectPolicyDecodesReviewAgainstTask is the published node's
// review_against_task member (docs/review-against-task, D2935): the owner's
// own switch for whether a review checks a pull request against its task. The
// member is read strictly — a bool or nothing at all — because the value
// decides whether every review stage of every run of the repository is shown
// the task, and a `"false"` the reader dropped would leave the check on where
// the owner said off; true and false are the two statements the merge tells
// apart from silence (internal/policy's Merge, where on is the stricter value).
func TestProjectPolicyDecodesReviewAgainstTask(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		want  *bool
		found bool
		why   string // a substring a refusal must carry
	}{
		{name: "off", body: `"review_against_task":false`, want: boolp(false), found: true},
		{name: "on", body: `"review_against_task":true`, want: boolp(true), found: true},
		{name: "null", body: `"review_against_task":null`},
		{name: "absent", body: `"base_branch":"main"`},
		{name: "a string", body: `"review_against_task":"false"`, why: "review_against_task"},
		{name: "a number", body: `"review_against_task":0`, why: "review_against_task"},
		{name: "an object", body: `"review_against_task":{"on":true}`, why: "review_against_task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"version": 16,` + tc.body + `}`)
			p, found, err := Decode(raw)
			if tc.why != "" {
				if err == nil {
					t.Fatalf("the node %s was read: %v", raw, p.ReviewAgainstTask)
				}
				if !strings.Contains(err.Error(), tc.why) {
					t.Errorf("the refusal %q does not name %q", err, tc.why)
				}
				return
			}
			if err != nil || !found || p == nil {
				t.Fatalf("Decode(%s) = (%v, %v, %v), want a policy", raw, p, found, err)
			}
			switch {
			case tc.want == nil && p.ReviewAgainstTask != nil:
				t.Errorf("ReviewAgainstTask = %v, want unset: an absent member and a written null are one answer", *p.ReviewAgainstTask)
			case tc.want != nil && (p.ReviewAgainstTask == nil || *p.ReviewAgainstTask != *tc.want):
				t.Errorf("ReviewAgainstTask = %v, want %v", p.ReviewAgainstTask, *tc.want)
			}
			if len(p.UnknownKeys) != 0 {
				t.Errorf("UnknownKeys = %v, want none: review_against_task is a key this Fugaro reads", p.UnknownKeys)
			}
		})
	}

	// A node that misspells the member is read past rather than refused — the
	// additive-member promise every optional key of this node keeps (P8) — and
	// it answers no switch.
	p, found, err := Decode([]byte(`{"version": 16,"review_against_tasks":true}`))
	if err != nil || !found {
		t.Fatalf("a node with a misspelt member was refused: (%v, %v, %v)", p, found, err)
	}
	if p.ReviewAgainstTask != nil {
		t.Errorf("ReviewAgainstTask = %v, want unset: a member nobody writes is not the switch", *p.ReviewAgainstTask)
	}
	if want := []string{"review_against_tasks"}; !slices.Equal(p.UnknownKeys, want) {
		t.Errorf("UnknownKeys = %v, want %v", p.UnknownKeys, want)
	}

	// A project that sets neither publishes no member, so its node stays byte
	// for byte what it was before this key existed: an absence is what keeps the
	// key's skew from being every project's.
	for _, raw := range []string{`{"version": 16}`, `{"version": 16,"review_against_task":null}`} {
		q, _, err := Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if q.ReviewAgainstTask != nil {
			t.Errorf("Decode(%s).ReviewAgainstTask = %v, want nil", raw, q.ReviewAgainstTask)
		}
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "review_against_task") {
			t.Errorf("a policy that sets no review_against_task marshals one: %s", b)
		}
	}
}

// TestImageScanAllowIsDecodedAndDerivedFromTheCatalog: the node's
// image_scan_allow key is the project's leak-scan allowances (issue #5146), and
// it is derived from the catalog the operator edits (ScanAllowFromCatalog), the
// way image_services is. A node with the key decodes it; a node with none
// carries none, so a project that names no allowance is byte for byte what it
// was before the key existed.
func TestImageScanAllowIsDecodedAndDerivedFromTheCatalog(t *testing.T) {
	raw := []byte(`{"version": 16, "image_scan_allow": [
		{"rule": "gcp-service-account", "path": "^home/fugaro/go/pkg/mod/gocloud\\.dev@[^/]+/blob/gcsblob/gcsblob\\.go$", "description": "gocloud.dev's placeholder"},
		{"rule": "fugaro-netrc", "path": "^home/fugaro/\\.netrc$", "entry": "agent"}
	]}`)
	p, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: image_scan_allow is a key this Fugaro reads", p.UnknownKeys)
	}
	if len(p.ImageScanAllow) != 2 || p.ImageScanAllow[0].Rule != "gcp-service-account" || p.ImageScanAllow[1].Entry != "agent" {
		t.Errorf("ImageScanAllow = %+v, want the node's two allowances", p.ImageScanAllow)
	}
	// An allowance outside the rule the catalog's own list is held to is
	// refused at the read: a pattern that covers every path is the widening
	// the write refuses, and the node is read by the same rule.
	if _, _, err := Decode([]byte(`{"version": 16, "image_scan_allow": [{"rule": "x", "path": "*"}]}`)); err == nil {
		t.Error("a node whose allowance covers every path was accepted")
	}

	// The derivation: the catalog the operator writes carries the allowances,
	// and the node's key is what a reader outside the catalog block reads.
	cat := &config.Catalog{
		Entries:   []config.Entry{{Name: "agent"}},
		ScanAllow: []config.ScanAllowance{{Rule: "fugaro-netrc", Path: "^home/fugaro/\\.netrc$"}},
	}
	got := ScanAllowFromCatalog(cat)
	if len(got) != 1 || got[0].Rule != "fugaro-netrc" {
		t.Errorf("ScanAllowFromCatalog = %+v, want the catalog's one allowance", got)
	}
	if ScanAllowFromCatalog(nil) != nil || ScanAllowFromCatalog(&config.Catalog{}) != nil {
		t.Error("ScanAllowFromCatalog of a catalog with no allowance must be nil, so the publisher writes no member")
	}
}

// TestImageScanAllowIsUnknownToAReaderThatPredatesIt is the lenient-reader half
// of issue #5146, in the shape of the verifier list's and the catalog's tests:
// this binary reads a node that carries image_scan_allow and lists no unknown
// key, while a reader older than the key — every CLI was one before this
// release — lists it and tolerates the node. The key travels at the top level
// and not inside the image_catalog block for exactly this reason (F20): the
// block decodes strictly, so a member of it would make the older reader refuse
// the WHOLE node, and a node is re-read while runs are in flight.
func TestImageScanAllowIsUnknownToAReaderThatPredatesIt(t *testing.T) {
	raw := []byte(`{"version": 16, "image_scan_allow": [{"rule": "fugaro-netrc", "path": "^home/fugaro/\\.netrc$"}]}`)
	p, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: image_scan_allow is a key this Fugaro reads", p.UnknownKeys)
	}

	preKey := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "image_scan_allow")
	q, found, err := decodeWithKeys(raw, preKey)
	if err != nil || !found {
		t.Fatalf("the reader that predates the key refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"image_scan_allow"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the key lists UnknownKeys = %v, want %v: that is the node a CLI of that age tolerates", q.UnknownKeys, want)
	}
}
