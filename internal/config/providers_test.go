package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"gopkg.in/yaml.v3"
)

// TestProvidersAreTheGitprovKinds keeps config.Providers in step with the
// provider kinds gitprov implements.
func TestProvidersAreTheGitprovKinds(t *testing.T) {
	want := []string{gitprov.KindGitHub, gitprov.KindBitbucket}
	if got := slices.Sorted(slices.Values(Providers)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Fatalf("config.Providers = %v, gitprov kinds = %v", Providers, want)
	}
}

// TestRequireZDRDefaultsTrue pins the default of the route's first switch: a
// provider that says nothing prices the ZDR-eligible endpoints, because the
// safe end of a marketplace route is the one the owner would have picked, and
// only an explicit false prices every endpoint (design D3, D9).
func TestRequireZDRDefaultsTrue(t *testing.T) {
	var p ModelProvider
	if !p.RequireZDROn() {
		t.Error("an unset require_zdr is not on")
	}
	no := false
	p.RequireZDR = &no
	if p.RequireZDROn() {
		t.Error("require_zdr: false is on")
	}
	yes := true
	p.RequireZDR = &yes
	if !p.RequireZDROn() {
		t.Error("require_zdr: true is off")
	}
}

// TestPricePolicyDefaultsHighest pins the second switch's default and its
// effective value: unset means highest (D2644, which supersedes the catalog
// design's ruling 3 — the charge is what the caps and the ledger are computed
// from, so the safe end is the one that cannot under-count a call), spelled
// out so the compiler of a catalog row never sees the empty string.
func TestPricePolicyDefaultsHighest(t *testing.T) {
	var p ModelProvider
	if got := p.PricePolicySet(); got != PricePolicyHighest {
		t.Errorf("an unset price_policy is %q, want %q", got, PricePolicyHighest)
	}
	p.PricePolicy = PricePolicyCheapest
	if got := p.PricePolicySet(); got != PricePolicyCheapest {
		t.Errorf("price_policy: cheapest is %q", got)
	}
	if PricePolicyCheapest != "cheapest" || PricePolicyHighest != "highest" {
		t.Errorf("the policy names are %q/%q, want cheapest/highest: they are the config's own spelling", PricePolicyCheapest, PricePolicyHighest)
	}
}

// TestValidateModelProvidersRefusesUnknownPolicy pins that a typo in
// price_policy is a validate problem naming the provider and the field, not a
// route that silently prices the wrong end of the range.
func TestValidateModelProvidersRefusesUnknownPolicy(t *testing.T) {
	for _, policy := range []string{"", PricePolicyCheapest, PricePolicyHighest} {
		p := okProvider()
		p.PricePolicy = policy
		if ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p}); len(ps) != 0 {
			t.Errorf("price_policy %q: %s", policy, problemsText(ps))
		}
	}
	p := okProvider()
	p.PricePolicy = "cheapest-ish"
	ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p})
	if len(ps) == 0 {
		t.Fatal("an unknown price_policy was accepted")
	}
	got := problemsText(ps)
	for _, want := range []string{"providers.openrouter.price_policy", "cheapest", "highest", "cheapest-ish"} {
		if !strings.Contains(got, want) {
			t.Errorf("the problem does not name %q: %s", want, got)
		}
	}
}

// TestCatalogEligible pins which routes the built-in price catalog may price:
// OpenRouter itself (any subdomain) and a loopback fake in a test. Everything
// else is a vendor's own endpoint, priced by model_prices (design D5, P6).
func TestCatalogEligible(t *testing.T) {
	for url, want := range map[string]bool{
		"https://openrouter.ai/api/v1": true,
		"https://openrouter.ai":        true,
		"https://api.openrouter.ai/v1": true,
		"https://openrouter.ai.evil.t": false,
		"https://notopenrouter.ai/api": false,
		"http://127.0.0.1:8123":        true,
		"http://[::1]:8123":            true,
		"http://localhost:8123":        true,
		"https://api.deepseek.com/api": false,
		"https://api.deepseek.com":     false,
		"https://bedrock-runtime.aws":  false,
		"":                             false,
		"openrouter.ai":                false,
	} {
		if got := CatalogEligible(url); got != want {
			t.Errorf("CatalogEligible(%q) = %v, want %v", url, got, want)
		}
	}
}

func TestAllowsDataEmptyMeansAnyRepo(t *testing.T) {
	for _, p := range []ModelProvider{{}, {AllowDataTo: nil}, {AllowDataTo: []string{}}} {
		if !p.AllowsData("acme/anything") {
			t.Fatalf("AllowsData(%+v) = false, want true", p)
		}
	}
}

func TestAllowsDataWildcardMeansAnyRepo(t *testing.T) {
	p := ModelProvider{AllowDataTo: []string{"*"}}
	for _, repo := range []string{"acme/app", "ANYONE/anything"} {
		if !p.AllowsData(repo) {
			t.Errorf("AllowsData(%q) = false, want true (explicit [\"*\"] marker)", repo)
		}
	}
}

func TestValidateModelProvidersRefusesExplicitEmptyList(t *testing.T) {
	// MUST-FIX 2, orchestrator's ruling (round 5): an absent key and ["*"]
	// both mean "any repository," but an EXPLICIT allow_data_to: [] is
	// ambiguous (did the operator mean "any repo" or "I haven't decided
	// yet") and must be refused, not silently accepted as either meaning.
	p := okProvider()
	p.AllowDataTo = []string{} // non-nil, explicit, zero-length -- NOT the same input as omitting the key
	ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p})
	if len(ps) == 0 {
		t.Fatal("an explicit allow_data_to: [] was accepted; it must be refused (write [\"*\"] or remove the key)")
	}
	if !strings.Contains(problemsText(ps), "ambiguous") {
		t.Fatalf("problems = %q, want a message naming the ambiguity", problemsText(ps))
	}
	// The absent-key case (the zero value, never touched) must still be
	// accepted -- this test would also catch a mutation that refused BOTH
	// states instead of only the explicit one.
	if ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": okProvider()}); len(ps) != 0 {
		t.Fatalf("an absent allow_data_to (the zero value) was wrongly refused too: %+v", ps)
	}
}

// TestProviderAllowDataToSpellings is the round-6 ruling: every spelling of
// "written, but with no repositories listed" is the same ambiguity as an
// explicit [], and is refused the same way. The dangerous ones are the null
// spellings -- `allow_data_to:` with every entry commented out, or `~` --
// which YAML gives the same Go value as an absent key, and which therefore
// used to mean "every repository" by accident (design §3a: absent, or
// ["*"], is every repository).
func TestProviderAllowDataToSpellings(t *testing.T) {
	const body = "kind: anthropic-compat\nbase_url: https://openrouter.ai/api\nauth: bearer\n" +
		"secret: openrouter-api-key\nmodels: [\"deepseek/*\"]\n"
	for name, tc := range map[string]struct {
		tail    string
		anyRepo bool
		refused bool
	}{
		"absent":              {"", true, false},
		"wildcard":            {"allow_data_to: [\"*\"]\n", true, false},
		"listed":              {"allow_data_to: [acme/app]\n", true, false},
		"explicit empty list": {"allow_data_to: []\n", false, true},
		"null":                {"allow_data_to:\n", false, true},
		"tilde":               {"allow_data_to: ~\n", false, true},
		"only comments":       {"allow_data_to:\n  # - acme/app\n", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			var p ModelProvider
			if err := yaml.Unmarshal([]byte(body+tc.tail), &p); err != nil {
				t.Fatal(err)
			}
			ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p})
			if tc.refused {
				if len(ps) != 1 || ps[0].Path != "providers.openrouter.allow_data_to" {
					t.Fatalf("%s: problems = %q, want one refusal of allow_data_to", name, problemsText(ps))
				}
				if !strings.Contains(ps[0].Message, "ambiguous") {
					t.Fatalf("%s: the refusal does not name the ambiguity: %q", name, ps[0].Message)
				}
				return
			}
			if len(ps) != 0 {
				t.Fatalf("%s: refused though it must be accepted: %q", name, problemsText(ps))
			}
			if got := p.AllowsData("acme/anything"); got != tc.anyRepo {
				t.Errorf("%s: AllowsData(acme/anything) = %v, want %v", name, got, tc.anyRepo)
			}
		})
	}
	// Reading the mapping node to tell a null from an absent key must not
	// cost the decoder's own strictness: an unknown field is still refused,
	// and still names the type, as yaml.v3's KnownFields does.
	var p ModelProvider
	err := yaml.Unmarshal([]byte(body+"api_key: sk-secret\n"), &p)
	if err == nil || !strings.Contains(err.Error(), "api_key") || !strings.Contains(err.Error(), "not found in type") {
		t.Fatalf("an unknown provider field: %v", err)
	}
}

func TestValidateModelProvidersAcceptsWildcardEntry(t *testing.T) {
	p := okProvider()
	p.AllowDataTo = []string{"*"}
	if ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p}); len(ps) != 0 {
		t.Fatalf("the explicit [\"*\"] marker was refused: %+v", ps)
	}
	p.AllowDataTo = []string{"*", "acme/app"}
	if ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p}); len(ps) != 0 {
		t.Fatalf("a mixed list with \"*\" was refused: %+v", ps)
	}
}

// A `.secret` that holds an API key used to be accepted whenever the key was
// spelled like a name (lower-case letters, digits and dashes), which is how
// most providers' keys begin. Every one of them starts with "sk-", so a value
// that does is refused as the key it is, not stored as the name of a secret.
func TestValidateModelProvidersRefusesAKeyWhereItsNameBelongs(t *testing.T) {
	for _, key := range []string{"sk-ant-abc123", "sk-proj-0123456789", "sk-or-v1-deadbeef"} {
		p := okProvider()
		p.Secret = key
		ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p})
		if len(ps) == 0 {
			t.Fatalf("%q was accepted as a secret name", key)
		}
		if !strings.Contains(problemsText(ps), "beginning of an API key") {
			t.Fatalf("problems = %q, want the key-pasted-here message", problemsText(ps))
		}
		// M1 (security review of PR #379): the whole point of the check is
		// that the value IS a key, so the refusal names the field and the
		// "sk-" it starts with, never the value — this text reaches a
		// terminal, a log, a halt message and result.json.
		if strings.Contains(problemsText(ps), key) {
			t.Fatalf("problems = %q: the refusal printed the key", problemsText(ps))
		}
	}
	// A name that merely contains the prefix is a name: only the beginning of
	// the value is the key's.
	p := okProvider()
	p.Secret = "openrouter-sk-key"
	if ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p}); len(ps) != 0 {
		t.Fatalf("a name containing the prefix was refused: %+v", ps)
	}
}

// TestClaimMustBeExplicit pins the whole claim rule (Review Focus 2): the
// opt-in is one literal "anthropic/<id>" route entry, and the entry is the
// permission. A wildcard over the prefix, a bare claude-* spelling, a
// variant, a bracketed context window and an over-length ID all stay refused
// with the message this rule has always carried; a well-formed explicit ID is
// accepted, by a route's models here and (through the gateway's own call to
// CheckModelPattern) by the gateway's routes too.
func TestClaimMustBeExplicit(t *testing.T) {
	for _, m := range []string{
		"anthropic/claude-sonnet-5.5", "anthropic/claude-opus-5.5",
		"deepseek/*", "openai/gpt-5*",
	} {
		if msg := CheckModelPattern(m); msg != "" {
			t.Errorf("CheckModelPattern(%q) = %q, want accepted", m, msg)
		}
	}
	for _, m := range []string{
		"anthropic/*", "anthropic/claude-*", "claude-*", "claude-sonnet-5-5",
		"anthropic/claude-sonnet-5.5:free", "anthropic/claude-sonnet-5.5[1m]",
		// A padded route entry is refused too: the pattern rule and the claim
		// rule read the same string the YAML carried, with nothing trimmed.
		"anthropic/claude-sonnet-5.5 ", "anthropic\t/claude-sonnet-5.5",
		// Over CheckModelPattern's own 100-character bound, which refuses it
		// before the claim rule ever looks: pricing.IsProviderModelID is the
		// grammar alone and carries no bound of its own (Task 4).
		"anthropic/" + strings.Repeat("a", 100),
	} {
		if msg := CheckModelPattern(m); msg == "" {
			t.Errorf("CheckModelPattern(%q) = accepted, want refused", m)
		}
	}
	// The message a refused claim meets is the one it always did: the gateway
	// reads it, and a claim is not a licence to widen it.
	if msg := CheckModelPattern("anthropic/*"); !strings.Contains(msg, "would claim Claude models, which go direct to Anthropic") {
		t.Errorf("the refusal reads %q", msg)
	}
}

// TestCheckClaudeClaimIsOneShape: the exported helper is the rule, spelled
// once, so a later writer (the project layer's claim key) judges a claim by
// asking it rather than by repeating the grammar.
func TestCheckClaudeClaimIsOneShape(t *testing.T) {
	for _, m := range []string{"anthropic/claude-sonnet-5.5", "anthropic/claude-opus-5.5"} {
		if msg := CheckClaudeClaim(m); msg != "" {
			t.Errorf("CheckClaudeClaim(%q) = %q, want accepted", m, msg)
		}
	}
	for _, m := range []string{
		"anthropic/*", "anthropic/claude-*", "claude-*", "claude-sonnet-5-5", "anthropic/",
		"anthropic/claude-sonnet-5.5:free", "anthropic/claude-sonnet-5.5[1m]",
		"anthropic/Claude-Opus", "deepseek/deepseek-v4-flash",
		// Whitespace is not part of the grammar and is never trimmed away:
		// the helper is the rule, and Task 7 calls it directly on a layer
		// value, so a padded spelling is judged here and not by whoever
		// parsed the YAML. A space, a tab, a newline and a zero-width space,
		// on either side of an otherwise perfect claim.
		"anthropic/claude-sonnet-5.5 ", " anthropic/claude-sonnet-5.5",
		"\tanthropic/claude-sonnet-5.5", "anthropic/claude-sonnet-5.5\t",
		"anthropic/claude-sonnet-5.5\n", "\nanthropic/claude-sonnet-5.5",
		"anthropic/claude-sonnet-5.5\u200b",
	} {
		if msg := CheckClaudeClaim(m); msg == "" {
			t.Errorf("CheckClaudeClaim(%q) = accepted, want refused", m)
		}
	}
}

// TestTheSecretNameRuleIsOneRule: CheckSecretName (the project policy's
// profiles hold every secret name to it) and ValidateModelProviders (the
// providers block) are two readers with two wordings and one rule —
// SecretNameRE and keyPrefix. This test is what holds them together: for
// every name the shared rule refuses, the providers block refuses it too, and
// for every name it accepts the providers block accepts it (the provider-only
// rules — a name Fugaro already uses, two providers claiming one secret — are
// outside the comparison, which is the point: they are the provider path's
// own, and a profile's secrets do not have them).
//
// The mutation is a reader that keeps its own copy of the rule: give either
// one a regex or a prefix the other does not have and the verdicts part.
func TestTheSecretNameRuleIsOneRule(t *testing.T) {
	for _, name := range []string{
		"openrouter-api-key", "deploy-key", "a", "sk-ant-abc123", "sk-or-v1-deadbeef",
		"UpperCase", "with_underscore", "has space", "", "trailing-",
	} {
		shared := CheckSecretName(name)
		p := okProvider()
		p.Secret = name
		ps := ValidateModelProviders(map[string]ModelProvider{"openrouter": p})
		if shared != "" && len(ps) == 0 {
			t.Errorf("CheckSecretName refuses %q and the providers block accepts it", name)
		}
		if shared == "" && len(ps) != 0 && !strings.Contains(problemsText(ps), "already") {
			t.Errorf("CheckSecretName accepts %q and the providers block refuses it: %s", name, problemsText(ps))
		}
	}
}

// TestModelSecretEnvsAreTheReservedOnes: the variables a model credential is
// mounted as are the reserved names themselves, never a second spelling of
// them. A rename of a reserved key that left ModelSecretEnvs behind would
// make the credentials service's job-account rule (modules/workflow/sa.tf)
// drop the accessor for a variable no job has, while the renamed one kept it.
//
// The mutation is ModelSecretEnvs built from a literal instead of
// ReservedSecrets: the two then part as soon as a reserved key is renamed.
func TestModelSecretEnvsAreTheReservedOnes(t *testing.T) {
	want := map[string]string{ClaudeOAuthToken: "CLAUDE_CODE_OAUTH_TOKEN", AnthropicSecret: "ANTHROPIC_API_KEY"}
	if len(ModelSecretEnvs) != len(want) {
		t.Fatalf("ModelSecretEnvs = %v, want the two reserved model credentials", ModelSecretEnvs)
	}
	for _, env := range ModelSecretEnvs {
		found := ""
		for _, logical := range []string{ClaudeOAuthToken, AnthropicSecret} {
			if ReservedSecrets[logical] == env {
				found = logical
			}
		}
		if found == "" {
			t.Errorf("ModelSecretEnvs holds %q, which no reserved model credential maps to", env)
			continue
		}
		if env != want[found] {
			t.Errorf("ReservedSecrets[%s] = %q, want %q", found, env, want[found])
		}
	}
}

// TestIsModelSecretEnv is the MODEL half of the credentials service's rule
// (C1.18): the two reserved model variables and every provider key's
// namespace, and nothing else. Both git credentials are deliberately out —
// this predicate is about model credentials, and it says nothing about which
// of the two the service holds: Bitbucket's token stays with the job (D145),
// the GitHub App key does not (C2.3), and IsServiceHeldSecretName is where that
// difference lives.
//
// The mutation is IsProviderKeyEnv's prefix read case-sensitively, or a third
// name added to ModelSecretEnvs: either one drops an accessor from a job that
// still mounts the secret, or keeps one for a secret the service holds.
func TestIsModelSecretEnv(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want bool
	}{
		{"CLAUDE_CODE_OAUTH_TOKEN", true},
		{"ANTHROPIC_API_KEY", true},
		{ProviderKeyEnv("openrouter-api-key"), true},
		{ProviderKeyEnvPrefix + "OPENROUTER_API_KEY", true},
		{"FUGARO_PROVIDER_KEY", false},           // the prefix alone is not a key
		{"FUGARO_BITBUCKET_TOKEN", false},        // the git credentials are not model credentials
		{"FUGARO_GITHUB_APP_PRIVATE_KEY", false}, // ... neither of them
		{"FUGARO_BITBUCKET_TOKEN ", false},       // no trailing space is trimmed into a match
		{"SANDBOX_PROBE", false},
		{"", false},
	} {
		if got := IsModelSecretEnv(tc.env); got != tc.want {
			t.Errorf("IsModelSecretEnv(%q) = %v, want %v", tc.env, got, tc.want)
		}
	}
}

// TestServiceHeldSecretNamesHoldTheAppKey pins the switch G20 turned: the list
// is exactly the App key's reserved name, so no job mounts it and a rename of
// the reserved key cannot leave the list behind.
func TestServiceHeldSecretNamesHoldTheAppKey(t *testing.T) {
	if len(ServiceHeldSecretNames) != 1 || ServiceHeldSecretNames[0] != GitHubAppKeySecret {
		t.Fatalf("ServiceHeldSecretNames = %v, want [%s]", ServiceHeldSecretNames, GitHubAppKeySecret)
	}
	if env := ReservedSecrets[GitHubAppKeySecret]; env != "FUGARO_GITHUB_APP_PRIVATE_KEY" {
		t.Errorf("ReservedSecrets[%s] = %q, want the App key's mount variable", GitHubAppKeySecret, env)
	}
}

// TestIsServiceHeldSecretName is the rule's other family (C2.3): a LOGICAL
// name the service holds for every job of an installation that opted in,
// whatever variable the job mounts it as — the GitHub App's private key.
//
// D145's exceptions must stay false either way: Bitbucket's token and a
// workflow's own secret are not the service's to hold.
func TestIsServiceHeldSecretName(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{GitHubAppKeySecret, true},
		{BitbucketSecret, false},
		{"npm-token", false},
		{"some-provider-key", false},
		{ClaudeOAuthToken, false},
		{"", false},
	} {
		if got := IsServiceHeldSecretName(tc.name); got != tc.want {
			t.Errorf("IsServiceHeldSecretName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestProviderBaseURLRefusalNeverPrintsUserinfo(t *testing.T) {
	for _, s := range []string{
		"https://fakeuser:fakepass@example.com/x",
		"http://fakeuser:fakepass@example.com/x",
		"https://fakeuser:fakepass@example.com:badport/x",
		"https://fakeuser:fakepass@example.com/a/../x",
		" https://fakeuser:fakepass@example.com/x",
		"https://fakeuser:fake/pass@example.com/x",
		"https://fakeuser:fake#pass@example.com/x",
		"fakeuser:fakepass@example.com/x",
		"fakepass@example.com",
		"//fakeuser:fakepass@example.com/x",
		"https:/fakeuser:fakepass@example.com/x",
		"see fk0:fakepass@h and https://v:q@example.com",
		"u0:fake://pass@h/x",
		"fkuser://fkpass@example.com",
		"fk.Z99://fkuser@example.com",
		"fk ://fkuser@example.com",
		"fk\t://fkuser@example.com",
		"fkuser:fakepass@h and https://v:q@h2",
		"see https://fakeuser:fakepass@example.com/x and https://other:otherpass@example.org",
	} {
		err := CheckProviderBaseURL(s)
		if err == nil {
			t.Fatalf("%q: want a refusal", s)
		}
		for _, secret := range []string{"fakeuser", "fakepass", "fake/pass", "fake#pass", "otherpass", "pass@", "q@", "fkpass", "fkuser"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("%q: refusal prints %q: %v", s, secret, err)
			}
		}
	}
}

func TestRedactURL(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"https://example.com/api", "https://example.com/api"},
		{"https://u:p@example.com/x", "https://example.com/x"},
		{"https://u:p/q@example.com/x", "https://example.com/x"},
		{"u:p@example.com/x", "example.com/x"},
		{" https://u:p@h/x", "https://h/x"},
		{"tok@api.example.com", "api.example.com"},
		{"https://a:b@h/x and https://c:d@h2", "https://h2"},
		{"see fk0:fakepass@h and https://v:q@example.com", "example.com"},
		{"u0:pa://ss0@h/x", "h/x"},
		{"fkuser://fkpass@h", "h"},
		{"fk.Z99://x@h", "h"},
		{"fk\t://x@h", "h"},
		{"HTTPS://u:p@h", "HTTPS://h"},
	} {
		if got := RedactURL(tc.in); got != tc.want {
			t.Errorf("RedactURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRedactURLsIn(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"no url here", "no url here"},
		{"sa@x.iam.gserviceaccount.com", "sa@x.iam.gserviceaccount.com"},
		{"git@github.com:o/r", "git@github.com:o/r"},
		{"--service-address=https://tok@h/x", "--service-address=https://h/x"},
		{"unknown shorthand flag: 'b' in -base-url=https://u:p@h", "unknown shorthand flag: 'b' in -base-url=https://h"},
		{"exchange_url \"https://u:p@h\" must be https", "exchange_url \"https://h\" must be https"},
		{"a  https://u:p@h\n\tb", "a  https://h\n\tb"},
		{"https://h/x then mail me@x", "https://h/x then mail me@x"},
		{"-base-url=https://h?key=fktoken", "-base-url=https://h"},
		{"see https://h/v1#fktoken now", "see https://h/v1 now"},
		{"\"https://u:a?b@h/x?key=t\" must be", "\"https://h/x must be"},
	} {
		if got := RedactURLsIn(tc.in); got != tc.want {
			t.Errorf("RedactURLsIn(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRedactURLQuery(t *testing.T) {
	for in, want := range map[string]string{"https://h/v1?key=t": "https://h/v1", "https://u:p@h#t": "https://h", "u:a?b@h/x": "h/x", "https://h/v1": "https://h/v1"} {
		if got := RedactURLQuery(in); got != want {
			t.Errorf("RedactURLQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProviderBaseURLRefusalDropsTheQuery(t *testing.T) {
	for _, s := range []string{"https://h/v1?key=fkquerytok", "https://h/v1#fkquerytok", "https://u:a?fkquerytok@h/v1?key=fkquerytok"} {
		err := CheckProviderBaseURL(s)
		if err == nil || strings.Contains(err.Error(), "fkquerytok") || !strings.Contains(err.Error(), "https://h/v1") {
			t.Errorf("%q: %v", s, err)
		}
	}
}
