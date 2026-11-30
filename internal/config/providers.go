package config

import (
	"fmt"
	"math"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"gopkg.in/yaml.v3"
)

// Model providers are the owner's list of non-Anthropic backends a run's
// models may be routed to (design m10-multi-model.md §3). They live in the
// local config, never in fugaro.yaml: a repository can only name a model,
// and the owner decides whether it may reach one. They are not the git
// providers of Providers.

// ModelProviderKind is the only kind of provider in M10: an endpoint that
// accepts Anthropic Messages requests.
const ModelProviderKind = "anthropic-compat"

// MaxRouteFeePct bounds route_fee_pct; a larger fee is a typo.
const MaxRouteFeePct = 50

// The two price policies a provider route may set: which end of the selected
// tier's price range the built-in price catalog charges. They are the config's
// spelling of pricing.CatalogRoute.Policy, and ValidateModelProviders refuses
// anything else.
const (
	PricePolicyCheapest = "cheapest"
	PricePolicyHighest  = "highest"
)

// ModelProvider is one entry of the local config's providers block.
type ModelProvider struct {
	Kind string `yaml:"kind" json:"kind"`
	// BaseURL is https, or http on a loopback host (the fake in tests).
	BaseURL string `yaml:"base_url" json:"base_url"`
	// Auth is how the credential is sent: "bearer" (Authorization) or
	// "x-api-key".
	Auth string `yaml:"auth" json:"auth"`
	// Secret is the logical name of the secret holding the key, never the
	// key itself.
	Secret string `yaml:"secret" json:"secret"`
	// RouteFeePct is added to every charge on this provider; 0 is none.
	RouteFeePct float64 `yaml:"route_fee_pct,omitempty" json:"route_fee_pct,omitempty"`
	// RequireZDR prices the provider's models at the endpoints that hold no
	// data (the built-in price catalog's zdr tier) rather than at every
	// endpoint the model is served by. Unset means true: a route's safe end
	// is the one the owner would have picked. It prices a tier; it does not
	// enforce routing (see PricePolicy).
	RequireZDR *bool `yaml:"require_zdr,omitempty" json:"require_zdr,omitempty"`
	// PricePolicy is which end of the selected tier's price range is charged:
	// "cheapest" or "highest"; unset means highest (PricePolicySet), the
	// end that keeps the charge an upper bound on what the endpoint served
	// can bill. It prices a tier; it does not choose the endpoint OpenRouter
	// serves from, so a call may still be billed at the other end of the
	// range (see docs/multi-model.md §2).
	PricePolicy string `yaml:"price_policy,omitempty" json:"price_policy,omitempty"`
	// Models are the model IDs the provider serves: exact IDs, or a prefix
	// ending in "*" such as "deepseek/*". No two providers may overlap.
	Models []string `yaml:"models" json:"models"`
	// AllowDataTo are the repositories (owner/name) whose code may be sent
	// here. Absent (the zero value) or ["*"] mean every repository (owner
	// ruling, 2026-10-13 and its follow-ups, design
	// docs/project-secrets/spec.md §3a); a list written with no
	// repositories in it -- [] , or the key with nothing under it at all --
	// is refused by ValidateModelProviders as ambiguous.
	AllowDataTo []string `yaml:"allow_data_to,omitempty" json:"allow_data_to,omitempty"`
	// allowDataToWritten records that the YAML gave allow_data_to at all.
	// It exists because a key written with nothing under it (`allow_data_to:`
	// with every entry commented out, or `~`) decodes to the same nil slice
	// as an absent key -- which means every repository -- and only the
	// mapping node can tell the two apart (UnmarshalYAML).
	allowDataToWritten bool
}

// modelProviderType is ModelProvider's own type name, for the unknown-field
// refusal below: UnmarshalYAML has to build the message yaml.v3's strict
// mode would have built, and that mode names the type it was decoding into.
var modelProviderType = reflect.TypeOf(ModelProvider{})

// providerKeys are the yaml keys a providers entry accepts, read from the
// struct's own tags so a new field is picked up without a second list.
var providerKeys = func() map[string]bool {
	out := map[string]bool{}
	t := reflect.TypeOf(ModelProvider{})
	for i := range t.NumField() {
		if tag, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ","); tag != "" && tag != "-" {
			out[tag] = true
		}
	}
	return out
}()

// UnmarshalYAML decodes one providers entry, and refuses a key it does not
// know. That second job is normally yaml.v3's own (Decoder.KnownFields), but
// known fields are a property of a Decoder while decoding through a Node --
// the only way to see a key that was written with nothing under it -- is
// always lenient, so the check is repeated here, with the same message.
func (p *ModelProvider) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: a provider must be a mapping of field to value", node.Line)}}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if k := node.Content[i]; !providerKeys[k.Value] {
			return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: field %s not found in type %s", k.Line, k.Value, modelProviderType)}}
		}
	}
	type plain ModelProvider // no methods: decodes the fields without recursing into this one
	var v plain
	if err := node.Decode(&v); err != nil {
		return err
	}
	*p = ModelProvider(v)
	// A null value is short-circuited by yaml.v3 before any unmarshaler
	// sees it, so the key's presence is read off the node itself: written
	// with nothing under it is not the same state as absent.
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "allow_data_to" {
			p.allowDataToWritten = true
			break
		}
	}
	return nil
}

var (
	providerNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)
	modelPatternRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*\*?$`)
	repoSlugRE     = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	// repoPatternSegmentRE is one segment of a project_secrets allow_data_to
	// entry: repoSlugRE's own charset plus "*", which is a wildcard inside
	// the segment and never crosses "/" (ValidateProjectSecrets,
	// matchRepoPattern). Nothing else gets the wildcard: a provider's and a
	// named account's allow_data_to are exact names or the literal "*".
	repoPatternSegmentRE = regexp.MustCompile(`^[A-Za-z0-9._*-]+$`)
)

// RequireZDROn reports whether the route prices the ZDR-eligible endpoints
// only: true unless require_zdr is false (the PRSettings.EarlyDraftOn shape).
func (p ModelProvider) RequireZDROn() bool { return p.RequireZDR == nil || *p.RequireZDR }

// PricePolicySet is the policy to apply, spelled out: highest when the field
// is unset (D2644, which supersedes the catalog design's ruling that cheapest
// stays the default: the charge is what the caps and the ledger are computed
// from, so the safe end is the one that cannot under-count a call OpenRouter
// serves from a dearer endpoint). It is the value that reaches the price
// table, so the compiler never branches on the empty string.
func (p ModelProvider) PricePolicySet() string {
	if p.PricePolicy == "" {
		return PricePolicyHighest
	}
	return p.PricePolicy
}

// CatalogEligible reports whether the built-in price catalog may price a
// route at baseURL. It is an inference, not a knob: the catalog is generated
// from OpenRouter's public API, so it prices OpenRouter itself (openrouter.ai
// and any subdomain of it) and a loopback address, which is the fake a test
// routes to. A vendor's own endpoint — api.deepseek.com, a Bedrock host — is
// priced by model_prices, because its prices are the vendor's and nothing
// here has read them (design D5, P6).
func CatalogEligible(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai") {
		return true
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Matches reports whether the provider serves model.
func (p ModelProvider) Matches(model string) bool {
	return slices.ContainsFunc(p.Models, func(pat string) bool { return PatternMatches(pat, model) })
}

// AllowsData reports whether repo (owner/name) may send code to p: true for
// every repository when AllowDataTo is nil (the key is absent -- never
// written at all), or when it contains the literal entry "*" (owner ruling,
// 2026-10-13, and its follow-ups, design docs/project-secrets/spec.md
// §3a). A list written with no repositories in it -- [] , or a null key,
// which the unmarshaller marks with allowDataToWritten -- is refused by
// ValidateModelProviders before this method is ever called on valid config.
// Checking the zero value here, rather than len(...) == 0, is deliberate: it
// keeps this method correctly fail-closed (an empty-but-not-absent list
// matches nothing in the ContainsFunc below, and a written-but-null one
// answers false above) even if that validation were ever bypassed.
// Otherwise, an exact, case-insensitive match against a listed repository,
// as before.
func (p ModelProvider) AllowsData(repo string) bool {
	if p.AllowDataTo == nil {
		return !p.allowDataToWritten
	}
	return slices.ContainsFunc(p.AllowDataTo, func(r string) bool { return r == "*" || strings.EqualFold(r, repo) })
}

// OpenToEveryRepo reports whether every repository of the project may use
// p's key and send it code: an absent allow_data_to (the key never written
// at all), or the explicit ["*"] marker -- both mean the same thing (design
// §3a, the owner's ruling). A list written with no repositories in it is
// refused by ValidateModelProviders and is not open.
//
// It exists so the three surfaces that must make this visible -- validate,
// init and doctor -- ask one question, rather than each reading the field:
// before this design an absent list meant nobody, so a config written under
// the old rule silently becomes the widest setting there is.
func (p ModelProvider) OpenToEveryRepo() bool {
	if p.AllowDataTo == nil {
		return !p.allowDataToWritten
	}
	return slices.Contains(p.AllowDataTo, "*")
}

// OpenToEveryRepoReason is why p is open to every repository, as a clause
// for a message whose subject is the provider (validate's Problem.Path,
// init's note, doctor's check), so the three surfaces cannot drift apart in
// wording. The two spellings read differently on purpose: a key never
// written is usually an oversight, while ["*"] is the marker for meaning it.
func (p ModelProvider) OpenToEveryRepoReason() string {
	if p.AllowDataTo == nil {
		return "has no allow_data_to, so every repository of the project may mount its key and send it code (write allow_data_to: [\"*\"] to mean that on purpose, or remove the ambiguity by listing the repositories)"
	}
	return "has allow_data_to: [\"*\"]: every repository of the project may mount its key and send it code, deliberately"
}

// OpenProviders are the providers every repository of the project may use,
// in name order.
func OpenProviders(providers map[string]ModelProvider) []string {
	var out []string
	for _, name := range sortedKeys(providers) {
		if providers[name].OpenToEveryRepo() {
			out = append(out, name)
		}
	}
	return out
}

// PatternMatches reports whether the model pattern (an exact ID, or a prefix
// ending in *) claims model. The gateway's routes use the same function.
func PatternMatches(pat, model string) bool {
	if pre, ok := strings.CutSuffix(pat, "*"); ok {
		return strings.HasPrefix(model, pre)
	}
	return pat == model
}

// PatternsOverlap reports whether some model ID matches both patterns.
func PatternsOverlap(a, b string) bool {
	pa, ga := strings.CutSuffix(a, "*")
	pb, gb := strings.CutSuffix(b, "*")
	switch {
	case ga && gb:
		return strings.HasPrefix(pa, pb) || strings.HasPrefix(pb, pa)
	case ga:
		return strings.HasPrefix(b, pa)
	case gb:
		return strings.HasPrefix(a, pb)
	}
	return a == b
}

// ProviderFor is the provider whose models claim model, if any. The
// providers do not overlap (ValidateModelProviders), so at most one does.
func ProviderFor(providers map[string]ModelProvider, model string) (name string, p ModelProvider, ok bool) {
	for _, n := range sortedKeys(providers) {
		if providers[n].Matches(model) {
			return n, providers[n], true
		}
	}
	return "", ModelProvider{}, false
}

// keyPrefix is how every model provider's API key begins ("sk-ant-…",
// "sk-proj-…", "sk-…"): a .secret value starting with it is a key pasted where
// its name belongs, and is refused rather than stored as a name.
const keyPrefix = "sk-"

// CheckSecretName reports why name is not a secret name, or "" when it is.
//
// It is the rule a document that names a secret holds every name to, and its
// caller is the project policy's profiles (projectpolicy.validProfiles): a
// name is written into a document every run of a shared job can read, where a
// *value* must never be. Neither message echoes the value: this check exists
// because the value may BE a key, and quoting it would print one into a
// terminal, a log or a halt message, which is the leak the check is for.
//
// ValidateModelProviders does not call this function — the providers block
// words its own two refusals ("the key" the provider holds, and the offending
// prefix quoted back) and adds two rules a profile's secrets have no use for
// (a name Fugaro already uses, and two providers claiming one secret). The
// *rules* are shared all the same — SecretNameRE and keyPrefix below are one
// definition for both — and TestTheSecretNameRuleIsOneRule holds the two
// readers to the same verdict on the same names, so the spellings cannot drift
// apart without a test failing.
func CheckSecretName(name string) string {
	switch {
	case name == "":
		return "must be a secret name, and it is empty: a value is never written where its name belongs"
	case !SecretNameRE.MatchString(name):
		return "must be a secret name (lower-case letters, digits and '-'), the name of the secret that holds the value, never the value"
	case strings.HasPrefix(name, keyPrefix):
		// Every model provider's key begins with "sk-", and the rest of a key
		// is lower-case, digits and dashes often enough to pass the name rule
		// above, so a pasted key would otherwise be accepted and published as
		// the name of a secret (ValidateModelProviders' own comment).
		return "looks like an API key, not the name of a secret: a value must never be written where its name belongs"
	}
	return ""
}

// ValidateModelProviders reports every rule the providers block breaks. Paths
// are relative to the local config ("providers.<name>.<field>").
func ValidateModelProviders(providers map[string]ModelProvider) []Problem {
	var ps []Problem
	add := func(path, format string, args ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
	}
	names := sortedKeys(providers)
	secrets := map[string]string{}
	for _, name := range names {
		p := providers[name]
		at := "providers." + name
		if !providerNameRE.MatchString(name) {
			add(at, "provider name must match %s", providerNameRE)
		}
		if name == RouteDirect {
			// The one name the pattern allows and routing cannot carry. A
			// resolved route is the provider entry's *name* (RoutingClaudeFor),
			// and the direct route is spelled with the same string, so a call
			// routed to an entry named "direct" reads as a call that went
			// direct: the resolver fails closed for the name
			// (reservedRouteName), CheckRouting refuses the switch that names a
			// model the entry claims, and a pin carrying the entry's own route
			// ID is refused as a direct pin (internal/config/pins.go). This is
			// that same refusal where the *name* is judged, and it is the one
			// of the three an entry nothing routes to yet reaches: the entry is
			// refused beside its name rather than at the first switch that
			// reads it.
			add(at, "a provider entry may not be named %q: that is the switch's own value for the direct route (routing.claude.via: %s, config.RouteDirect), so a call routed to this entry would read as a call that went direct and the run would halt. Name the entry after the service that serves it (for openrouter-compatible routes, 'openrouter')", name, RouteDirect)
		}
		if p.Kind != ModelProviderKind {
			add(at+".kind", "must be %s", ModelProviderKind)
		}
		if err := checkProviderURL(p.BaseURL); err != nil {
			add(at+".base_url", "%v", err)
		}
		if !slices.Contains([]string{"bearer", "x-api-key"}, p.Auth) {
			add(at+".auth", "must be one of bearer, x-api-key")
		}
		switch {
		case !SecretNameRE.MatchString(p.Secret):
			add(at+".secret", "must be a secret name (lower-case letters, digits and '-'), the name of the secret that holds the key, never the key")
		case strings.HasPrefix(p.Secret, keyPrefix):
			// A secret name may be spelled like one; a key that *is* one is
			// another matter. Every provider's keys start with "sk-" (and
			// the rest of a key is lower-case and dashes often enough to pass
			// the name rule), so a pasted key would otherwise be accepted
			// here, written into the config and stored as the name of a
			// secret — the one thing .secret must never carry.
			//
			// The value is never echoed: this check exists because the value
			// IS a key, and a %q of it would print one into a terminal, a
			// log, a halt message or result.json — the leak the check is
			// for, and the field path already says which value it refuses
			// (M1, the security review of PR #379).
			add(at+".secret", "starts with %q: that is the beginning of an API key, not a secret's name; .secret is the NAME of the secret in Secret Manager that holds the key", keyPrefix)
		case reservedSecretName(p.Secret):
			add(at+".secret", "%q is a secret Fugaro already uses: give the provider key its own name", p.Secret)
		case p.Secret == CredentialsBundleSecret:
			// The credentials service's own bundle container (C1.11's review
			// finding n2), refused here for the reason the other two surfaces
			// refuse it and one more of its own. It is deliberately NOT in
			// ReservedSecrets — nothing mounts it, and its value is not a plain
			// secret a job's environment may carry — so the case above does not
			// catch it, and the name is the platform's just the same: the one
			// document in that container is every model credential the
			// installation holds, the service is its only reader and
			// `fugaro creds set NAME` (C1.25) its only writer.
			//
			// The case is not only about a confusing name. A provider's .secret
			// resolves to a container through internal/infra's
			// projectSecretContainers, which is gcp.ProjectSecretID of the
			// logical name — the same derivation as gcp.CredsBundleSecretID —
			// so this name resolves to the bundle's own container, and a job of
			// every repository the provider allows would mount that document as
			// the provider's key. The value cannot be written by
			// `fugaro secrets set` (that path refuses the name), but it is
			// written by the service's own writer, so the mount would carry
			// every credential the installation holds.
			add(at+".secret", "%q is the credentials service's own bundle container (the platform's): that one document holds every model credential the installation has, and no provider's key may be read from it", p.Secret)
		case HarnessOAuthSecret(p.Secret):
			// A harness's OAuth credential name, bare or in a named
			// namespace: a person's subscription token belongs there
			// (ClaudeOAuthToken, CodexOAuthToken), and a provider's key
			// stored under one would be read as that credential. The Codex
			// half is reserved ahead of the harness (owner ruling of
			// 2026-10-18), and the Claude half closes the same hole on the
			// side that is live: without this case a provider could claim
			// claude-oauth-token-acme, which `fugaro secrets set` refuses to
			// store for anything but a configured, allowed account — so the
			// key could never be written, and every repository the provider
			// allows would mount a secret that does not exist.
			add(at+".secret", "%q is a harness's OAuth credential name (claude-oauth-token or codex-oauth-token, and the names in their -<name> namespaces): that is a person's subscription token, never a provider's key", p.Secret)
		case KeyCredentialSecret(p.Secret):
			// A typed credential's own derived secret name (CredentialSecret,
			// MC22): that container is where the credential's reader looks for
			// the key it spends on a call, so a provider pointing .secret at it
			// would have the credential's key read as the provider's and sent
			// wherever this entry's calls route. The name is derived from the
			// credential and never chosen, so unlike the harness names above
			// there is no provider key an operator could have meant by it.
			add(at+".secret", "names starting %s are a typed credential's own derived secret name (credentials in the local config): that container holds a credential's key, never a provider's", CredentialSecretPrefix)
		default:
			if other, dup := secrets[p.Secret]; dup {
				add(at+".secret", "%q is already the secret of provider %s: each provider has its own key", p.Secret, other)
			} else if other, ok := ReservedProviderSecret(providers, p.Secret); ok && other != name {
				// The conventional name of a *different* provider's key. A
				// provider's own conventional name is fine (other == name);
				// this is a second provider claiming it, which is the same
				// collision as two providers sharing one secret with the
				// capture delayed to the day the first entry's key is
				// renamed to the convention.
				add(at+".secret", "%q is the conventional name of provider %s's key (%s): each provider's key is its own, and the convention reserves that name for it", p.Secret, other, ProviderSecretConvention(other))
			}
			secrets[p.Secret] = name
		}
		if math.IsNaN(p.RouteFeePct) || p.RouteFeePct < 0 || p.RouteFeePct > MaxRouteFeePct {
			add(at+".route_fee_pct", "must be between 0 and %d (a percentage added to every charge)", MaxRouteFeePct)
		}
		if p.PricePolicy != "" && p.PricePolicy != PricePolicyCheapest && p.PricePolicy != PricePolicyHighest {
			add(at+".price_policy", "%q must be one of %s, %s (which end of the built-in price catalog's range to charge; unset means %s)", p.PricePolicy, PricePolicyCheapest, PricePolicyHighest, PricePolicyHighest)
		}
		if len(p.Models) == 0 {
			add(at+".models", "must list the model IDs the provider serves, such as deepseek/*")
		}
		for _, m := range p.Models {
			if msg := CheckModelPattern(m); msg != "" {
				add(at+".models", "%s", msg)
			}
		}
		if len(p.AllowDataTo) == 0 && (p.allowDataToWritten || p.AllowDataTo != nil) {
			// An absent key and ["*"] both mean "every repository", but a
			// list written with nothing in it cannot be told apart from
			// "not decided yet" (design §3a, round 5). That covers [] and
			// the null spellings alike: `allow_data_to:` with every entry
			// commented out, or `~`, decodes to a nil slice -- the same
			// value as an absent key, and the reason unmarshalling reads
			// the key's presence off the node (round 6). Refuse rather
			// than guess.
			add(at+".allow_data_to", "an explicit empty list is ambiguous: write [\"*\"] for any repository, or remove the key entirely")
		}
		for _, r := range p.AllowDataTo {
			if r != "*" && !repoSlugRE.MatchString(r) {
				add(at+".allow_data_to", "%q must be a repository as owner/name (or \"*\" for every repository)", r)
			}
		}
	}
	ps = append(ps, providerOverlapProblems(providers)...)
	return ps
}

// providerOverlapProblems reports every pair of model patterns that a model
// could match in two providers: a model must belong to one provider
// (ProviderFor returns the first match by name), so the overlap is refused.
// It is the rule ValidateModelProviders applies to the local config and
// ApplyClaudeClaims applies to the config a project layer's claims merged
// into, so a claim that collides is refused at config time rather than by a
// gateway that cannot start.
func providerOverlapProblems(providers map[string]ModelProvider) []Problem {
	var ps []Problem
	names := sortedKeys(providers)
	for i, a := range names {
		for _, b := range names[i+1:] {
			for _, pa := range providers[a].Models {
				for _, pb := range providers[b].Models {
					if PatternsOverlap(pa, pb) {
						ps = append(ps, Problem{Path: "providers." + b + ".models", Message: fmt.Sprintf("%q overlaps %q of provider %s: a model must belong to one provider", pb, pa, a)})
					}
				}
			}
		}
	}
	return ps
}

// ProviderKeyEnvPrefix starts the variable a provider's key is mounted as
// in the runner. It is under FUGARO_, which a workflow secret's variable may
// not use (ReservedEnvPrefixes), and the agent's environment is built from
// an allow-list that never includes it.
const ProviderKeyEnvPrefix = "FUGARO_PROVIDER_KEY_"

// SecretEnv is the variable p's key is mounted as in the runner (only the
// runner and its gateway read it; the agent's environment never has it).
func (p ModelProvider) SecretEnv() string { return ProviderKeyEnv(p.Secret) }

// ProviderKeyEnv is the variable the provider secret named secret is
// mounted as: FUGARO_PROVIDER_KEY_ and the name in upper case with '_' for '-'.
func ProviderKeyEnv(secret string) string {
	return ProviderKeyEnvPrefix + strings.ToUpper(strings.ReplaceAll(secret, "-", "_"))
}

// IsProviderKeyEnv reports whether name is a provider key's variable.
func IsProviderKeyEnv(name string) bool {
	return strings.HasPrefix(strings.ToUpper(name), ProviderKeyEnvPrefix)
}

// ModelSecretEnvs are the job variables a model credential is mounted as
// (D145): the Claude OAuth token's and the Anthropic key's, each the value
// ReservedSecrets maps its logical name to. A provider's key is the third —
// IsProviderKeyEnv's namespace, which ReservedEnvPrefixes keeps out of every
// workflow secret's reach — so IsModelSecretEnv is the whole predicate.
//
// The git credential's two variables are deliberately not here: neither is a
// model credential, and which of the two the credentials service holds is a
// different question (ServiceHeldSecretNames, IsServiceHeldSecretName).
var ModelSecretEnvs = []string{ReservedSecrets[ClaudeOAuthToken], ReservedSecrets[AnthropicSecret]}

// IsModelSecretEnv reports whether the job variable name carries a model
// credential: one of ModelSecretEnvs, or a provider key's variable.
//
// It is the model half of the credentials service's rule (D146): once an
// installation opts in, a job's account keeps no secretAccessor on these
// (modules/workflow/sa.tf) because the service holds them (C1.11), and C1.20
// drops the mount. WHICH of them it holds is the arm the repository's root
// plans (IsServiceHeldModelEnv), and the other family the rule covers is a
// name, not a variable (IsServiceHeldSecretName). Terraform cannot ask Go, so
// the same three names are literals in that module's locals, held to this
// function by deploy/terraform's
// TestServiceHeldSecretsMatchTheCredentialsService.
func IsModelSecretEnv(name string) bool {
	return slices.Contains(ModelSecretEnvs, name) || IsProviderKeyEnv(name)
}

// GitHubAppKeySecret is the logical name of the GitHub App's private key: the
// key ReservedSecrets maps to the mount variable, and the one git credential
// D145 moves into the credentials service (C2.1 mints the run's installation
// tokens from it, C2.2 stops the job reading it, and C2.3 takes the job's
// accessor and its mount). It is the name ServiceHeldSecretNames gains in
// C2.2's release, which is what turns C2.3's drop on (review finding F1).
const GitHubAppKeySecret = "github-app-key"

// ServiceHeldSecretNames are the logical secret names whose credential the
// credentials service holds once an installation opts in AND the job's own
// account has given its own copy up (D145): today, none of them.
//
// The GitHub App's private key is the one name that belongs here, and C2.3's
// drop is written for it — the job's secretAccessor on it
// (modules/workflow/sa.tf), the mount (internal/infra's Readiness, the module's
// job.tf) and the mirror of both (RepoSpec.Addresses) — and is inert while this
// list is empty. It stays empty until the job stops READING the key: C2.1 gives
// the service the key (it mints the run's installation tokens) and C2.2 is what
// makes the runner fetch one instead of reading
// FUGARO_GITHUB_APP_PRIVATE_KEY. A job that lost its accessor on a key its
// container still mounted is a job Cloud Run refuses to create, so every GitHub
// run of an installation that opted in would fail — review finding F1 of
// 2026-10-21, and the reason C2.2 and C2.3 ship in one release.
//
// **C2.2's release adds GitHubAppKeySecret here, and that one name is the whole
// switch**: the accessor goes in Terraform and in the mirror held to it
// (deploy/terraform's TestServiceHeldSecretsMatchTheCredentialsService fails if
// only one side moves), and the mount goes with it. Nothing else changes.
//
// The model credentials are not here because a provider's key has no fixed
// logical name — it is whatever the owner's local config calls it — so they are
// identified by their variables (ModelSecretEnvs, IsProviderKeyEnv) and the
// whole question needs both halves. Their half is C1.18's and is already
// landed; the plan sequences their mount drop (C1.20) before the owner turns
// the opt-in on (C1.24), which is what keeps the grant and the mount together
// for them (see the note in modules/workflow/sa.tf).
//
// The Bitbucket token is deliberately absent: D145 leaves it alone, because a
// Bitbucket credential is a repository access token, issued for one repository
// and usable for no other -- and the one workspace or project access token an
// operator may store project-wide reaches many, so neither shape can be minted
// per job (F7, D461).
var ServiceHeldSecretNames = []string{}

// ServiceServedAuths are the agent.auth values whose repositories reach the
// credentials service besides the cascade (B2.1–B2.7, D498): the auths the
// service's own cascade serves a run's model calls for, once the installation
// has opted in, the repository's root has been re-applied with the switch on
// and its budget mode is a gateway one.
//
// It is the FLIP LIST of D2072's second step, not a condition of the switch:
// the switch admits `api-key` and `oauth` from the release that hands them the
// service's address (B2.3), and this list is what decides whether their jobs
// still MOUNT the model credential the service now serves them
// (infra.ModelSecretsServed, dropModelMounts).
//
// IT IS FILLED BY B2.7'S FLIP — the owner's go of 2026-11-18, with Check 193's
// before-flip half and its PASS waived and the check's own runs moved after
// this release (implementation-plan.md, B2.7/B2.8). A switched `api-key` or
// `oauth` repository's job therefore mounts no `ANTHROPIC_API_KEY` and no
// `CLAUDE_CODE_OAUTH_TOKEN` from the release that carries this value, and
// reaches the service for both; the mounts come back for a repository the
// switch does not serve, and a provider's key (`FUGARO_PROVIDER_KEY_*`) is a
// mount no arm of this list ever takes away (R6, D1634: the route that spends
// it forwards the value rather than attaching it). G17's rule is the order
// that made this a list rather than a condition of the switch: a job never
// loses a mount before the service serves that credential to the image it
// runs, which the address hand-out (B2.3) and the launcher's image gate
// (internal/cli's serviceAuthSince) are the two halves of.
//
// A name in it is a name the credentials service can serve a model call under,
// and the two that belong here — "api-key" and "oauth" — are the two whose
// runs the service's cascade and pool serve. `vertex` is not one of them: a
// Vertex workflow's calls go to Vertex AI on the job's own service account,
// which is not a credential this service holds. `cascade` is not one either,
// and never will be: a cascade job has no model mount at all
// (ModelSecretsServed answers `all` for it), so there is no mount for a flip
// to take away.
//
// deploy/terraform's mirror tests hold the module's own lists to this package;
// this one has no Terraform literal to be held to, because the value it feeds
// is the per-repository model_secrets_served input Go writes into the tfvars,
// whose three values ARE held to Go by TestModelSecretsServedValidationMatchesGo.
var ServiceServedAuths = []string{"api-key", "oauth"}

// The three values of the repository root's model_secrets_served input — which
// model secrets the credentials service serves to a job, and therefore which
// of its mounts the module may drop (infra.ModelSecretsServed is the one
// function that answers it; deploy/terraform's
// TestModelSecretsServedValidationMatchesGo holds the module's validation to
// these three).
//
// They are the flip's vocabulary rather than the switch's: `none` is a job the
// service serves no model credential — the switch is off for it, or its auth is
// one no release serves yet — and it keeps every mount, accessor included;
// `anthropic` is a job whose service serves the Claude OAuth token and the
// Anthropic key and nothing else, so those two mounts go and a provider's key
// stays (R6, D1634: a provider key is spent on a route the service forwards
// rather than attaches, and its mount is the run's own); `all` is the cascade's
// job, which mounts no model credential at all.
const (
	ModelSecretServedAll       = "all"
	ModelSecretServedAnthropic = "anthropic"
	ModelSecretServedNone      = "none"
)

// ModelSecretsServedValues are the three values above, for the mirror test
// that holds the module's validation block to them.
var ModelSecretsServedValues = []string{ModelSecretServedAll, ModelSecretServedAnthropic, ModelSecretServedNone}

// IsServiceHeldModelEnv reports whether a job mounting a model credential
// under the variable env is served that credential by the credentials service,
// for a run of the arm the repository's root plans (served, one of the three
// ModelSecretsServed values) — the model half of the rule
// modules/workflow/sa.tf's is_service_held is written from, one variable at a
// time. A job whose mount is served by the service loses both its
// secretAccessor and its mount (the module's job_secret_names, C1.18; Go's
// dropModelMounts, C1.20), so the two halves have to answer the same way and
// both read this function.
//
// The three arms are the flip's own vocabulary (D2072, G17), because the two
// halves of the family are served at different times:
//
//   - all — every model credential the job mounts. That is
//     IsModelSecretEnv's whole predicate, and what this rule was before B2.7
//     gave the other two arms a value: a cascade job mounts none of them
//     (SecretMounts' cascade case), so the arm is inert for it. Its second
//     producer is the routing table (infra.ModelSecretsServed): the job of a
//     repository a chain serves mounts none of them either, which is the arm
//     doing the work there.
//   - anthropic — an `api-key` or `oauth` repository the switch admits: the
//     two names in ModelSecretEnvs (the Claude OAuth token and the Anthropic
//     key) and never a provider key, whose value the run's own route forwards
//     rather than attaches (R6, D1634). stageAccount is that arm's one
//     exception: a mixed stage account's own variant job mounts the account's
//     OAuth token for the `review`, `adversarial` and `triage` stages, which
//     the RUNNER hands straight to Anthropic and the run's gateway never sees,
//     so the service serves no call of theirs and the mount stays — with it
//     the job account's accessor (B0's ruling of 2026-11-04,
//     docs/mixed-credentials/spec.md §11; WorkflowSpec.StageAccount is the
//     fact, and it is api-key's alone: under oauth the account's token is the
//     run's own credential and IS served).
//   - none — a repository the switch holds off: nothing, so every mount stays.
//
// A value this release does not know is answered false as well: fail closed
// toward keeping the mount the run may still read (G17).
func IsServiceHeldModelEnv(env, served string, stageAccount bool) bool {
	switch served {
	case ModelSecretServedAll:
		return IsModelSecretEnv(env)
	case ModelSecretServedAnthropic:
		return slices.Contains(ModelSecretEnvs, env) && !(stageAccount && env == ReservedSecrets[ClaudeOAuthToken])
	}
	return false
}

// IsServiceHeldModelSecret is IsServiceHeldModelEnv asked of a LOGICAL secret
// name rather than of the variable a job mounts it as: whether the credentials
// service serves the model credential to a repository whose root planned the
// arm served (a value of ModelSecretsServedValues). It exists for the readers
// that have a secret's own name and no job, which is every reader of a
// repository's "still missing" list and of the containers its configuration no
// longer mounts.
//
// Two facts answer it, and a caller passes both because neither is enough:
//
//   - the two Claude names (AnthropicSecret, ClaudeOAuthSecret) BY NAME, for
//     the arms that serve them (`all` and `anthropic`; anything else nothing --
//     the fail-closed direction). A container of one of those names is served
//     whether or not the job mounts it, which is what a cascade repository
//     needs: its job mounts no model credential at all, so nothing was dropped
//     and the names are the whole of the evidence.
//   - dropped, the logical names of the model mounts the arm's drop took
//     (infra's ServedModelSecrets, recorded by dropModelMounts as it takes
//     them). This is what answers for a PROVIDER's key, whose logical name is
//     the owner's own (a provider's .secret, or a key credential's derived
//     name) and says nothing by itself about being a model credential: the
//     variable the job mounted it as is the only thing that knows
//     (IsProviderKeyEnv), and dropped is that answer, taken env by env by the
//     same predicate the mount drop and the module's `all` arm read.
//
// A provider's key under `anthropic` is the case the two must not disagree on:
// R6/D1634 keeps its mount (the run's own route forwards the call on it rather
// than attaching the key), so the drop takes no provider key there and none is
// in dropped -- while under `all`, which serves every model credential the job
// mounts, the mount goes and its name is. So a caller asks the arm through
// dropped rather than guessing at the name.
//
// stageAccount is absent because it is a fact of one job and not of the
// repository these readers answer for: the `anthropic` arm it excepts is one no
// repository root is planned with, and a mount it kept is a mount the drop did
// not take, which dropped already says.
func IsServiceHeldModelSecret(served, logical string, dropped []string) bool {
	if slices.Contains(dropped, logical) {
		return true
	}
	if served != ModelSecretServedAll && served != ModelSecretServedAnthropic {
		return false
	}
	return logical == AnthropicSecret || ClaudeOAuthSecret(logical)
}

// IsServiceHeldSecretName reports whether the logical secret name is one the
// credentials service holds for EVERY job of an installation that opted in,
// whatever the arm and whatever variable the job mounts it as
// (ServiceHeldSecretNames, C2.3): C1.11's bundle holds the model credentials
// and C2.1 mints installation tokens from the GitHub App's private key, so a
// name in that list loses the job's secretAccessor and its mount together
// whenever the opt-in is on. It is the name clause of the module's
// is_service_held, and internal/infra's mountsServiceHeldSecret mirrors it.
//
// The list is empty until C2.2's release fills it (review finding F1), so this
// answers false for the App key today and the job keeps the accessor and the
// mount it needs to read the key. Bitbucket's token and a workflow's own
// secret are false whatever they are mounted as (D145) — the proxied
// repository's token is a different list, read per repository
// (ProxiedGitSecretNames).
func IsServiceHeldSecretName(name string) bool {
	return slices.Contains(ServiceHeldSecretNames, name)
}

// VaultSecretClassWorkflow names the class of the secrets a workflow declares
// for itself under `secrets:` — the workflow's OWN secrets, whatever scope
// their containers ended up in, and never the platform's (the git credential,
// the model credentials and a named account's token are classes of their own,
// decided by ReservedSecrets and the local config rather than by a class list).
//
// It is the class VaultFetchedSecretClasses' own member names, and the class
// modules/workflow/sa.tf's clause reads: one class, because S3 (B3.1–B3.10)
// fetches exactly these.
const VaultSecretClassWorkflow = "workflow"

// VaultFetchedSecretClasses are the classes of secret the credentials service
// FETCHES for the job of a repository it serves (B3.8, the S3 flip; D2072's
// rollout shape, G17): a class listed here is fetched, so a switched
// repository's job mounts none of that class's secrets (internal/infra's
// dropVaultMounts) and the runner asks the installation's credentials service
// for their values at bootstrap (B3.4's fetchWorkflowSecrets), which is where
// they come from instead.
//
// G22's shape, one list at a time: this is a class list of its own, and it says
// nothing about ServiceHeldSecretNames (the App key, held for every job of an
// opted-in installation), ProxiedGitSecretNames (one repository's git
// credential, held for that repository alone) or ServiceServedAuths (which
// auths get an arm of the MODEL flip) — three switches that keep their own
// values and their own conditions whatever this one says. The CLASS is what
// this one decides, and a class is a property of the secret rather than of a
// repository: which repositories are switched at all is
// infra.CredentialsServiceServes' answer, read where the drop happens, and the
// same answer the runner reads off its own environment.
//
// It is a list rather than a boolean so that a class can be added or held back
// one at a time, and it carries VaultSecretClassWorkflow alone since the flip's
// second commit filled it — the state this release ships, with the runner half
// (B3.4) a release behind it. The inert state is the empty list and it is what
// the release before this one planned: with it empty nothing is fetched, every
// job keeps every mount it had, and the tree plans and runs exactly what that
// release did (D147's "with it off nothing changes"). Filled, what it moves is
// one mount per workflow secret of a SWITCHED repository, and it moves nothing
// on its own — a repository the switch holds off keeps every mount, before and
// after (G9, G17).
//
// Terraform cannot ask Go, so the same class is a literal in
// modules/workflow/sa.tf's vault_fetched_secret_classes, held to this list by
// deploy/terraform's TestVaultFetchedClassesMatchTheModule, and the two are
// filled in one commit.
//
// What keeps the fill from stranding a run is not this list but two other
// things, both of which have to hold before a run can be launched: `fugaro
// update` writes the repository's workflow-secrets record (B3.1, D2073) before
// the root that drops the mount is applied, so the service has something to
// serve, and the launcher refuses a switched repository's run on a job image
// older than vaultSince (0.26.0, the release whose runner knows the fetch) so
// no run reaches a job that mounts nothing without a runner that can fetch it.
var VaultFetchedSecretClasses = []string{VaultSecretClassWorkflow}

// VaultFetchesClass reports whether the credentials service fetches the secrets
// of this class for the job of a repository it serves. A class this release
// does not know answers false, which is the same answer an empty list gives:
// the mount stays and the job reads it itself.
func VaultFetchesClass(class string) bool {
	return slices.Contains(VaultFetchedSecretClasses, class)
}

// BuildSecretClassGit and BuildSecretClassBuild name the two classes of secret
// a repository's BUILDS read (B4.9, the S4 flip; D2076, D2077).
//
// A build is the one reader that is not a job: it runs in Cloud Build, as the
// repository's build account, and Cloud Build hands it its secrets through the
// request's own availableSecrets rather than through a Cloud Run mount. The
// two classes are what that request carries — the git credential a build
// clones and asks for an installation token with, and each workflow's own
// `secrets:`, which the build step mounts as BuildKit file secrets — and the
// daily image check, which runs as the same build account, reads the git
// credential too.
const (
	// BuildSecretClassGit is the class of the repository's git credential:
	// the provider credential a build's clone reads, the one the check job
	// mounts, and the one the credentials service mints an installation token
	// from (D2076).
	BuildSecretClassGit = "git"
	// BuildSecretClassBuild is the class of a workflow's OWN build secrets
	// (`secrets:`, the class VaultSecretClassWorkflow names for a job's
	// mounts), the ones a build mounts for its build step (D2077).
	BuildSecretClassBuild = "build"
)

// BuildServedSecretClasses are the classes of secret the credentials service
// SERVES to a repository's builds (B4.9, the S4 flip; D2076, D2077): a class
// listed here is served, so a switched repository's build request names none
// of that class's secrets (internal/backend/gcp's BuildRequest), Cloud Build's
// request carries no availableSecrets for them, and the build account keeps no
// secretAccessor (modules/repo/build.tf) — the credential step asks the
// installation's credentials service for the git credential, and for the
// workflow's own build secrets with it (B4.5's fetch), which is where they come
// from instead.
//
// G22's shape, one list at a time, exactly as VaultFetchedSecretClasses is: it
// says nothing about ServiceHeldSecretNames, ProxiedGitSecretNames,
// ServiceServedAuths or VaultFetchedSecretClasses, and which repositories are
// switched at all is infra.CredentialsServiceServes' answer, read where the
// drop happens (internal/infra's spec, and the build paths in internal/cli
// that hand a build its service address).
//
// The class list is a list rather than a boolean so a class can be added or
// held back one at a time, and it carries both classes since the flip's second
// commit filled it — the state this release ships, with B4.5's fetch (which is
// what reads from the service) a release behind it. The inert state is the
// empty list: with it empty no build
// names a service, every request mounts exactly what it mounted before, and
// the tree plans and runs what the release before this one did (D147's "with
// it off nothing changes"). Filled, what it moves is one build account's
// accessor list and one check job's mount per SWITCHED repository, and it
// moves nothing on its own — a repository the switch holds off keeps every
// accessor, every mount and every requested secret, before and after (G9,
// G17).
//
// Terraform cannot ask Go, so the same classes are a literal in
// modules/repo/build.tf's build_served_secret_classes, held to this list by
// deploy/terraform's TestBuildServedClassesMatchTheModule, and the two are
// filled in one commit.
//
// What keeps the fill from stranding a build is the order `fugaro update`
// takes: the repository root that drops the accessor and the mount is applied
// only for a repository whose own switch is on (so the build account may
// invoke the service and the service is deployed), and the request names the
// service's address in the same tfvars answer.
var BuildServedSecretClasses = []string{BuildSecretClassGit, BuildSecretClassBuild}

// BuildServesClass reports whether the credentials service serves the secrets
// of this class to a repository's builds. A class this release does not know
// answers false, which is the same answer an empty list gives: the request
// mounts the secret and the build account keeps the accessor.
func BuildServesClass(class string) bool {
	return slices.Contains(BuildServedSecretClasses, class)
}

// SharedJobClassModel names the one class of secret the credentials service
// serves to a SHARED project job: D145's first family — the model credentials,
// which are identified by the variable each is mounted as and not by a logical
// name (IsModelSecretEnv).
const SharedJobClassModel = "model"

// SharedJobServedClasses are the classes of secret the credentials service
// SERVES to a SHARED project job (B5.7, the S5 flip; D505, D2078): a class
// listed here is served, so a switched profile's shared job mounts none of that
// class's credentials (projectJobMounts, projectAccountMount, and the module's
// own two clauses) and its account keeps no secretAccessor on them
// (modules/project/sa.tf) — and the profile's every account job gives up its
// own account's token with them, which is the mount the class is mostly made of
// on this side.
//
// G22's shape, one list at a time, exactly as VaultFetchedSecretClasses and
// BuildServedSecretClasses are: it says nothing about ServiceHeldSecretNames
// (the GitHub App's key, whose drop is its own flip, #907), ProxiedGitSecretNames
// (a proxied repository's git credential), ServiceServedAuths or the two lists
// above, and which profiles are switched at all is
// projectJobServesTheCredentialsService' answer, read where the drop happens.
//
// The carrying class is the model credentials, and it is the WHOLE class on a
// shared job: a profile's repositories are served as a profile rather than one
// by one (B5.1, B5.2), so there is no per-repository auth arm here as
// ModelSecretServedAll/Anthropic/None is for a repository's own job, and no
// stage-account exception either — the stages that reach Anthropic on their own
// job's token are a repository's, and a shared job mounts the token of the
// ACCOUNT its name carries, which is the run's own credential on every stage.
//
// The App key is deliberately not here, and that is G22 rather than an
// oversight: it is ServiceHeldSecretNames' own name, its drop is that list's
// flip (#907, C2.3) and a job that gave it up before the runner stopped reading
// it is a job whose every GitHub run dies in the credential. Filling this list
// moves no accessor and no mount of the App key — TestFilledSharedJobListKeepsTheAppKey
// pins exactly that.
//
// The class is filled whole and the drop is not: IsSharedJobServedModelEnv
// holds a provider's key back, because nothing serves one yet — see that
// function, and the keys-through-service plan's KS16 for the drop that follows
// there.
//
// The class list is a list rather than a boolean so a class can be added or
// held back one at a time, and it carries the model class since the flip's
// second commit filled it — the state this release, 0.27.0, ships, one release
// after the address did (B5.2). The inert state is the empty list: with it
// empty neither side drops anything, and the tree plans and runs what the
// release before this one did (D147's "with it off nothing changes"). Filled,
// what it moves is the model mounts of one profile's jobs — every job of it,
// one per (profile, provider, account) — and only for a profile whose own
// switch is on, so a profile the switch holds off keeps every mount and every
// accessor, before and after (G9, D147).
//
// The order is what keeps the fill from stranding a run: the profile's
// repositories are admitted to the service (B5.1) and its jobs' accounts may
// invoke it (B5.2, the release the address landed in), which is G17's rule that
// no mount is lost before the service serves that credential to the image the
// job runs. The owner gave the go on 2026-11-18 with the other three flips of
// the chain, waiving B5.6's PASS and moving Check 197's owner-run checks to
// after the flip (B5.8); removing the class is the owner's go read backwards.
//
// Terraform cannot ask Go, so the same class is a literal in
// modules/project/sa.tf's shared_job_served_secret_classes, held to this list
// by deploy/terraform's TestSharedJobServedClassesMatchTheModule, and the two
// are filled in one commit.
var SharedJobServedClasses = []string{SharedJobClassModel}

// SharedJobServesClass reports whether the credentials service serves the
// secrets of this class to a shared project job. A class this release does not
// know answers false, which is the same answer an empty list gives: the job
// mounts the credential and its account keeps the accessor.
func SharedJobServesClass(class string) bool {
	return slices.Contains(SharedJobServedClasses, class)
}

// IsSharedJobServedModelEnv reports whether a shared job's variable carries a
// mount the credentials service serves that job: one of the two NAMED model
// credentials (ModelSecretEnvs — the Claude account token and the Anthropic
// key), while the class list above names "model".
//
// A provider's key is deliberately not dropped here, although it is a model
// credential everywhere else (IsModelSecretEnv): nothing serves one yet. The
// runner reads a provider's key from its own environment (internal/runner's
// ProviderCredential) and the gateway sends a routed call to the provider with
// the job's own key, so a shared job that gave the key up would have no model
// credential at all for a provider-model run. Serving one is the work of the
// keys-through-service plan: KS5 wires the provider route through the service,
// and the drop follows in KS16, whose acceptance, red step and file list are
// written for exactly this state ("the shared job still mounts the profile's
// provider key", docs/keys-through-service/implementation-plan.md, which names
// this flip as what it waits on). Till then a shared job keeps every provider
// key it mounted, and its account keeps the accessor that reads it (R6, D1634).
//
// It is the one predicate both halves of the deployer's drop read
// (projectJobMounts for the profile's own mounts, projectAccountMount for the
// account's token), and the module's own per-mount local is its mirror: the two
// have to answer the same per variable, because a mount the job's account keeps
// no accessor on is a job Cloud Run refuses to create (C2.3).
func IsSharedJobServedModelEnv(env string) bool {
	return SharedJobServesClass(SharedJobClassModel) && slices.Contains(ModelSecretEnvs, env)
}

// ProxiedGitSecretNames are the git credential logical names a job gives up
// once its repository is a PROXIED one: the published node's block admits the
// repository with `proxy: true`, the credentials service fetches the
// credential for the run's git traffic, and the job's own account therefore
// keeps neither the secretAccessor (modules/workflow/sa.tf) nor the mount
// (D500, D502, B1.7).
//
// It is a list of its own rather than a member of ServiceHeldSecretNames, and
// the difference is the condition, not the credential: whether the service
// holds a repository's git credential depends on that repository (G15: the
// published node is the one source of whether it is proxied), while the names
// in ServiceHeldSecretNames are held for every job of an opted-in
// installation. So a name here drops only a job whose repository the fact
// names, and every other Bitbucket repository — of an installation that opted
// in or not — keeps mounting its token and reading it (G9). The fact is per
// repository and never a config value, which is why nothing here takes an
// argument.
//
// The fact has a producer (B1.8b): internal/infra derives
// RepoSpec.BitbucketProxied from the published node — the one `fugaro update
// --repo` reads through the operator's own credentials and hands to infra.Repo
// as Inputs.Policy — the tfvars carry it as the repo object's own
// bitbucket_proxied, and the same derivation refuses a local project_secrets
// entry that disagrees with the node for this repository (G15). The fact is
// false for every repository until the node admits it with `proxy: true` and
// the installation has opted in, so the drop is gated twice: this list names
// the credential, the fact names the repository.
//
// Terraform cannot ask Go, so the same names are a literal in
// modules/workflow/sa.tf's proxied_git_secret_names, held to this list by
// deploy/terraform's TestProxiedGitSecretNamesMatchTheModule, and read beside
// the module's own bitbucket_proxied input.
//
// It is FILLED, and that is B1.13 part two: the flip ships in 0.26.0 — the
// release after the proxy chain's, which is the one `proxySince` names (0.22.0,
// internal/cli/recipes_skew.go), and after 0.23.0, which went out without it;
// the owner released the hold on 2026-11-16 (D500, G1; the plan's B1.13 and
// its S1 row). The module's mirror, the guard test and the
// tftest runs moved in that one commit. Two gates still stand in front of the
// drop, and both are per repository: the installation opted in, and the
// published node's block admits the repository with `proxy: true`. So filling
// this list changed nothing for a repository the node does not admit, and a
// proxied repository's job gives up the mount and the accessor its run no
// longer reads.
//
// There is no version gate on that fill: the drop is compiled in and fires
// wherever the two gates above hold. What keeps it from stranding a proxied
// run is `fugaro update`, which refuses the drop until the bundle holds the
// token and names the one command that stores it (O8).
var ProxiedGitSecretNames = []string{BitbucketSecret}

// ProviderBySecret is the provider whose key is the secret named secret.
// Provider secrets are the owner's, in the local config, so a workflow's own
// secrets cannot be checked against them by Validate: the places that hold
// both (the job spec, secrets set) call this.
func ProviderBySecret(providers map[string]ModelProvider, secret string) (name string, ok bool) {
	for _, n := range sortedKeys(providers) {
		if strings.EqualFold(providers[n].Secret, secret) {
			return n, true
		}
	}
	return "", false
}

func reservedSecretName(s string) bool { _, ok := ReservedSecrets[s]; return ok }

// APIKeySuffix ends a provider key's conventional secret name: a provider
// entry names its key after itself, so the entry `openrouter` stores
// openrouter-api-key and `deepseek` stores deepseek-api-key — the spelling
// docs/multi-model.md §2 writes in its examples, and the one the owner ruled
// for on 2026-10-18.
//
// It is a convention and not a rule, in both directions. A key stored under
// any other name keeps working: nothing is renamed and nothing is migrated,
// and `fugaro validate` and `fugaro doctor` only *warn* about the difference
// (ProviderSecretWarnings). And the conventional name is reserved for that
// provider whatever its .secret is written as (ReservedProviderSecret), so
// nothing else may store a value under it.
const APIKeySuffix = "-api-key"

// ProviderSecretConvention is the secret name the convention gives the
// provider entry named name: name + APIKeySuffix.
func ProviderSecretConvention(name string) string { return name + APIKeySuffix }

// ReservedProviderSecret reports whether secret is the conventional key name
// of one of providers, and which provider that is: the name <p>-api-key
// belongs to p's key, whether or not p's .secret is written that way.
//
// The reason it is reserved rather than merely preferred: a value another
// document stored under it — a workflow's own secret, a profile's mount —
// would become p's key the day p's key is renamed to the convention, so the
// rename would hand the provider a credential somebody else wrote. The
// provider itself is not refused its own name (ProviderBySecret finds it
// first, and ValidateModelProviders holds a provider's .secret to this rule
// only when the name belongs to a *different* entry).
//
// A conventional name the platform already owns is never reserved for a
// provider (conventionUsable): the entry `anthropic` gives anthropic-api-key,
// the direct Anthropic key, and an entry named after a harness family gives a
// name in that family. Neither can ever be the provider's key
// (ValidateModelProviders refuses both as a .secret), and reserving one would
// take the platform's own name away from `secrets set` and init.
func ReservedProviderSecret(providers map[string]ModelProvider, secret string) (name string, ok bool) {
	for _, n := range sortedKeys(providers) {
		if conventionUsable(n) && ProviderSecretConvention(n) == secret {
			return n, true
		}
	}
	return "", false
}

// SecretNameOffConvention says why p's key is not stored under the name the
// convention gives it, as a clause for a message whose subject is the
// provider entry's name (validate's Problem.Path, doctor's check), or "" when
// it is on convention. It is the one wording the two surfaces share, so they
// cannot drift apart about one provider.
//
// It never echoes anything but names: p.Secret is a secret's name, and the
// one thing it must never be is a value (CheckSecretName's rule, which
// ValidateModelProviders applies before this text is ever built).
//
// An entry whose conventional name the provider may not use
// (conventionUsable) is never warned about: the advice would name a secret
// ValidateModelProviders refuses.
func SecretNameOffConvention(name string, p ModelProvider) string {
	want := ProviderSecretConvention(name)
	if p.Secret == want || !conventionUsable(name) {
		return ""
	}
	return fmt.Sprintf("its key is stored under the name %s; the convention names a provider's key after its entry in the local config, so this one's is %s. The key keeps working as it is — nothing is renamed and nothing is migrated — and %s stays reserved for it either way, so a key stored from now on should be %s",
		p.Secret, want, want, want)
}

// conventionUsable reports whether the conventional name of the provider
// entry named name is one a provider's key may have: not a secret the
// platform reserves for itself (ReservedSecrets — the entry `anthropic` gives
// anthropic-api-key) and not a harness's OAuth credential name.
func conventionUsable(name string) bool {
	c := ProviderSecretConvention(name)
	return !reservedSecretName(c) && !HarnessOAuthSecret(c)
}

// CheckWorkflowProviderSecrets refuses a workflow secret whose name belongs to
// a configured provider's key. It is both halves of what
// infra.SecretMounts refuses when a job is built, in the same order, because
// the two names are two different collisions — and the second is the one
// docs/project-secrets/spec.md §3 names as needing exactly this pair of
// documents, "a provider's .Secret is an operator-chosen, open-ended string
// config.Validate ... has no way to know about — only SecretMounts, which has
// both w.Secrets and lc.Providers in scope, can catch that one":
//
//   - the provider's own secret (ProviderBySecret): a workflow declaring
//     `ds-key` while the local config stores deepseek's key under that name
//     would mount the owner's provider credential into the job as the
//     workflow's own variable, which is the provider key leaving the one place
//     it is stored and used.
//   - the conventional name of a provider's key (ReservedProviderSecret):
//     <entry>-api-key belongs to that provider whatever its .secret is written
//     as today, so a value a workflow stored under it would be read as the
//     provider's credential the day the key is renamed to the convention — the
//     rename would hand the provider a credential somebody else wrote.
//
// The order matters and is SecretMounts's: a name that IS a provider's secret
// takes the first branch (a name stored on convention takes both, and "this is
// provider X's key" is the sharper truth about it). Both are refusals rather
// than warnings because `fugaro secrets set` stores a value under neither
// (secrets.go's own two branches, the same order), so a workflow that declared
// one would either mount the owner's key or mount a name that can have no
// version.
//
// It is Validate's own rule for the other reserved names
// (workflows.<name>.secrets[i].name, the same path and the same sentence
// shape), and it lives here rather than in Validate for one reason: both
// collisions are relative to the owner's providers, which are in the local
// config and never in a fugaro.yaml — Validate(c *Config) has no table to
// judge a name against, and the one caller that holds both (`fugaro validate`,
// internal/cli/validate.go) calls this.
//
// The job spec does not call it: internal/infra/spec.go's SecretMounts
// implements the same two refusals inline (spec.go, the loop over
// w.Secrets), because its message is the job's own — it names the workflow and
// refuses at the mount rather than collecting a Problem — and there is one
// rule in two places. internal/infra's
// TestTheSpecAndValidateRefuseTheSameWorkflowSecretNames holds them together:
// it refuses exactly the names this one refuses, so a name cannot pass
// `fugaro validate` and stop a run's job, or be refused at the mount and
// admitted here.
//
// The refusal names the provider and the name, and never a value: a workflow
// secret's Name is a name, but the same field is a place a value has been
// typed before (CheckSecretName's rule).
func CheckWorkflowProviderSecrets(c *Config, providers map[string]ModelProvider) []Problem {
	var ps []Problem
	if len(providers) == 0 {
		return nil
	}
	for _, name := range sortedKeys(c.Workflows) {
		for i, s := range c.Workflows[name].Secrets {
			path := fmt.Sprintf("workflows.%s.secrets[%d].name", showKey(name), i)
			if p, ok := ProviderBySecret(providers, s.Name); ok {
				ps = append(ps, Problem{
					Path: path,
					Message: fmt.Sprintf("%s is the secret of model provider %s in the project's local config: a provider's key is the owner's, stored and mounted by that config alone (fugaro secrets set stores it there and nowhere else), so a workflow declaring it would mount the owner's provider credential into the job as a variable of its own. Name the workflow's own secret something else",
						showKey(s.Name), showKey(p)),
				})
				continue
			}
			p, ok := ReservedProviderSecret(providers, s.Name)
			if !ok {
				continue
			}
			ps = append(ps, Problem{
				Path: path,
				Message: fmt.Sprintf("%s is reserved for model provider %s's key: the convention names a provider's key after its entry in the local config (%s), and that name belongs to that provider whatever its .secret is written as today, so a value stored under it would become the provider's credential the day the key is renamed to the convention. Name the workflow's own secret something else",
					showKey(s.Name), showKey(p), showKey(ProviderSecretConvention(p))),
			})
		}
	}
	return ps
}

// ProviderSecretWarnings are the providers whose key is stored under a name
// the convention does not give it, one Problem per provider, in name order.
// They are warnings and never refusals (the owner's ruling of 2026-10-18):
// the config is valid, the key works, and the entry says what the convention
// would have said differently.
func ProviderSecretWarnings(providers map[string]ModelProvider) []Problem {
	var ps []Problem
	for _, name := range sortedKeys(providers) {
		if msg := SecretNameOffConvention(name, providers[name]); msg != "" {
			ps = append(ps, Problem{Path: "providers." + name + ".secret", Message: msg})
		}
	}
	return ps
}

// ClaudePatterns are the model patterns no provider may claim: Claude goes
// direct to Anthropic, also under the "anthropic/" vendor prefix. One
// explicit ID is the exception, and only one: a route may name it
// (CheckClaudeClaim).
var ClaudePatterns = []string{"claude-*", "anthropic/*"}

// CheckClaudeClaim is the rule for a route entry that overlaps a Claude
// pattern: the problem, or "" when the entry is the one shape a route may
// claim -- an explicit "anthropic/<id>", and nothing else under that prefix
// (design docs/mixed-credentials/spec.md §4, owner ruling 2026-10-14). The
// claim is the entry itself, so this is the whole permission: no separate
// list, no switch. A wildcard ("anthropic/*"), a bare "claude-*" spelling, a
// ":" variant, a "[1m]" spelling or a name the provider-ID grammar rejects is
// still refused, with the message this rule has always had.
//
// It is exported because it is the one place the shape of a claim is written:
// the rule the gateway's routes inherit through CheckModelPattern, and the
// rule a project layer's claim key is judged by (Task 7) are this function,
// not a copy of it.
func CheckClaudeClaim(m string) string {
	// One explicit provider model ID under the prefix, and nothing else. The
	// "*" test is kept deliberately as a second wall: no wildcard is a
	// provider model ID by the pricing grammar, so it is redundant today --
	// but this function *is* the permission, and the grammar it asks is
	// internal/pricing's to widen. A wildcard that ever passed that grammar
	// must still not claim a class of Claude models. The rule also stays
	// readable as the two things the owner ruled out: a class, and a spelling
	// a pin could not name.
	if strings.HasPrefix(m, "anthropic/") && !strings.Contains(m, "*") && pricing.IsProviderModelID(m) {
		return ""
	}
	return fmt.Sprintf("%q would claim Claude models, which go direct to Anthropic", m)
}

// CheckModelPattern is the rule for one entry of a provider's models: a
// model ID, or a prefix ending in *, that claims no Claude model -- no Claude
// pattern, and one explicit ID only when it is a claim (CheckClaudeClaim) --
// and is not too broad. It returns the problem, or "" when the pattern is
// fine. The gateway's routes apply the same rule, so a config that validates
// here always starts there: the rule lives here and nowhere else.
func CheckModelPattern(m string) string {
	if !modelPatternRE.MatchString(m) || len(m) > 100 {
		return fmt.Sprintf("%q must be a model ID, or a prefix ending in * such as deepseek/*", m)
	}
	for _, c := range ClaudePatterns {
		if PatternsOverlap(m, c) {
			return CheckClaudeClaim(m)
		}
	}
	if strings.Count(m, "*") == 1 && len(m) < 3 {
		return fmt.Sprintf("%q is too broad: name a prefix such as deepseek/*", m)
	}
	return ""
}

// CheckProviderBaseURL is the rule for a provider's base URL, shared with
// the gateway: https, or http on a loopback host (tests); a path prefix is
// allowed ("https://openrouter.ai/api"); no credentials, query (not even an
// empty "?"), fragment, escaped path or dot segment.
func CheckProviderBaseURL(s string) error { return checkProviderURL(s) }

func checkProviderURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return fmt.Errorf("%q must be a URL with a scheme and a host, no credentials, query or fragment", s)
	}
	if u.RawPath != "" || strings.ContainsAny(u.Path, "\\%") {
		return fmt.Errorf("%q has an escaped path", s)
	}
	for _, seg := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if seg == "." || seg == ".." {
			return fmt.Errorf("%q has a dot segment", s)
		}
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if ip := net.ParseIP(u.Hostname()); (ip != nil && ip.IsLoopback()) || u.Hostname() == "localhost" {
			return nil
		}
	}
	return fmt.Errorf("%q must be https (http only on a loopback address, for tests)", s)
}

// CheckProviderGateway refuses a provider model unless the budget gateway is
// enforcing. The gateway holds the key and routes the call, so without it the
// call would go to Anthropic; and observe never refuses a call, while a
// provider's calls are real dollars (and an injected agent could send what the
// pins would stop), so the owner's default is enforce. bg is the run's
// effective background model. One problem per pin that names a provider model,
// the vision slot's included when it is set.
//
// The credential is not read here, and no rule of this package refuses a
// provider-served pin for one (the owner's ruling of 2026-11-28; the check that
// did, CheckProviderAuth, is gone — credentials belong to models' CM16, D3007).
// A repository's own agent.auth names the credential its other calls go out on;
// which credential carries a provider's call is the project's routing's to say.
//
// mode is the run's effective budget mode, and the answer is the vocabulary's
// (AB2, R3): an unset mode is observe, not the off it was read as, so a run
// that writes no mode is refused with the sentence that names the mode it
// resolves and what raising it takes. There is no second sentence for an off
// any more — the word is not a mode, and a door that accepts text a person
// wrote refuses it before a run is judged (internal/config's validateBudget,
// D3022).
func CheckProviderGateway(a Agent, bg string, providers map[string]ModelProvider, mode string) []Problem {
	if policy.Mode(mode).Effective() == policy.ModeEnforce {
		return nil
	}
	why := "which needs budget.mode enforce: observe never refuses a call and a provider's calls are real dollars. Set budget.mode: enforce with budget.per_run_usd in the project config and run `fugaro update` (or budget.mode: enforce in fugaro.yaml); `fugaro budget set --global --mode enforce` makes the shared database enforce too (it needs the global --daily and --per-run caps)"
	var ps []Problem
	for _, r := range []struct{ path, model string }{
		{"agent.models.coder", a.ModelFor(RoleCoder)},
		{"agent.models.reviewer", a.ModelFor(RoleReviewer)},
		{"agent.models.background", bg},
		{"agent.models.vision", a.VisionModel()},
	} {
		if _, _, ok := ProviderFor(providers, r.model); ok {
			ps = append(ps, Problem{Path: r.path, Message: fmt.Sprintf("%s is served by a provider, %s", CodeSpan(r.model), why)})
		}
	}
	return ps
}

// CheckProviderPolicy is the repository's side of a provider model (design
// m10-multi-model.md §3): a model ID that is not Claude's (a "vendor/model"
// ID) is accepted in the file's pins (agent.models.*, agent.model) and in its
// budget.allowed_models only when a provider claims it, that provider's
// allow_data_to names repo (owner/name), and it is a plain priced ID (no
// alias, no ":" variant). Otherwise the run is refused before any call. The
// providers are the owner's (local config): a repository cannot add one,
// and an allow-list that merges away a model keeps it out (CheckAllowed).
// allowed is the file's own allow-list, nil when it sets none; prices may be
// nil, which skips the price rule.
func CheckProviderPolicy(a Agent, allowed []string, repo string, providers map[string]ModelProvider, prices *pricing.Table) []Problem {
	var ps []Problem
	check := func(path, model string) {
		if !strings.Contains(model, "/") && !claimed(providers, model) {
			return // a Claude ID or alias: the pin rules are CheckPins'
		}
		name, p, ok := ProviderFor(providers, model)
		switch {
		case !ok:
			ps = append(ps, Problem{Path: path, Message: unclaimedModelRefusal(model)})
		case !p.AllowsData(repo):
			ps = append(ps, Problem{Path: path, Message: fmt.Sprintf("%s is served by provider %s, whose allow_data_to does not name %s: the owner must list the repository in the project config before its code may be sent there", CodeSpan(model), name, CodeSpan(repo))})
		case strings.Contains(model, ":"):
			ps = append(ps, Problem{Path: path, Message: fmt.Sprintf("%s is a variant (a \":\" suffix is another price and routing): name the plain vendor/model ID", CodeSpan(model))})
		case pricing.IsAlias(model):
			ps = append(ps, Problem{Path: path, Message: fmt.Sprintf("%s is not an explicit model ID: name a plain vendor/model ID", CodeSpan(model))})
		case prices != nil:
			if _, ok := prices.Lookup(model); !ok {
				// A model the catalog refused says why — the switch to
				// flip and both ways out (P8) — rather than only naming
				// model_prices.
				msg := fmt.Sprintf("%s has no price: add it under model_prices in the project config", CodeSpan(model))
				if why := prices.Refusal(model); why != "" {
					msg = why
				}
				ps = append(ps, Problem{Path: path, Message: msg})
			}
		}
	}
	for _, r := range []struct{ path, model string }{
		{"agent.models.coder", a.ModelFor(RoleCoder)},
		{"agent.models.reviewer", a.ModelFor(RoleReviewer)},
		{"agent.models.background", a.Models.Background},
		{"agent.models.vision", a.VisionModel()},
		{"agent.model", a.Model},
	} {
		// agent.model is the role models' default: said once, under the role.
		if r.path == "agent.model" && (r.model == a.ModelFor(RoleCoder) || r.model == a.ModelFor(RoleReviewer)) {
			continue
		}
		if r.model != "" {
			check(r.path, r.model)
		}
	}
	for i, m := range allowed {
		check(fmt.Sprintf("budget.allowed_models[%d]", i), m)
	}
	return ps
}

// unclaimedModelRefusal is the refusal for a model no provider route serves.
// A model that would be a claim if a route named it (CheckClaudeClaim's one
// shape) is told the truth about itself instead of being called "not a Claude
// model": it is a Claude model, Claude models go direct to Anthropic, and
// only the owner can change that, by naming that exact ID in a route's models
// in the project config, or in the project layer's claude_models for a route
// the project config already defines. Every other model keeps the original
// wording, whose substring "no provider serves it" three tests read.
func unclaimedModelRefusal(model string) string {
	if CheckClaudeClaim(model) == "" {
		return fmt.Sprintf("%s is a Claude model: Claude models go direct to Anthropic and no provider serves it. Only the owner can change that, by naming that exact ID in a route's models in the project config (or in the project layer's claude_models, for a route the project config already defines), never in fugaro.yaml", CodeSpan(model))
	}
	return fmt.Sprintf("%s is not a Claude model and no provider serves it: providers are set by the owner in the project config, never in fugaro.yaml", CodeSpan(model))
}

func claimed(providers map[string]ModelProvider, model string) bool {
	_, _, ok := ProviderFor(providers, model)
	return ok
}

// NeedsAnthropicKey reports whether a run on this configuration sends a call
// to Anthropic, and so needs the Anthropic API key. The model ID alone decides
// the route, exactly as the gateway decides it (internal/gateway/route.go): a
// model no allowed provider claims goes direct. So a Claude pin, or a model no
// route serves, needs the key, and a repository whose pins are all served by
// providers it may send code to does not (design docs/project-centric/spec.md
// §6.1). repo "" is an unknown repository, which no provider may serve.
//
// A review level's own model is a pin of its own (agent.levels.lN.model,
// ResolveLevels L3.1): it runs in place of the role slot the level sits in
// (runner stageModel, L4.5), so the coder, the reviewer and the background do
// not cover it, and a Claude level model under provider pins is a call to
// Anthropic this rule has to see. A level that names no model runs its slot's,
// which the three already judge, and one that is off has no model to read
// (LevelSetting.validate refuses none beside one).
//
// The vision slot is a pin of its own too, and one a stage runs rather than
// only one a rule judges: a coder that cannot read an image runs it (V7,
// D2002), so a Claude model there under provider pins is a call to Anthropic
// this rule has to see, exactly as a level's own model is. It is read whether
// or not this run's coder would move — the image rate that decides that is the
// price table's, which this rule does not read, and a run that stores a key it
// ends up not needing is the cheap side of that (PinnedModels, which every
// other pin rule already reads, holds the same four).
//
// onAccount are the mix stages a Claude OAuth account serves (the names of
// MixedAccountStages, resolved from the machine's own config by the caller:
// internal/cli's accountStages), and they are the one thing the model IDs
// cannot say. A call such a stage makes goes direct to Anthropic on the
// account's own token and never on the stored key, which is the credential the
// job mounts for it (docs/mixed-credentials/spec.md §11), so the model that
// stage runs is no call this rule asks the key for -- the owner's own
// repository is exactly that case: a provider's coder beside a Claude reviewer
// whose review runs on the account. nil is a run that mixes nothing, and the
// models are then the role, vision and level pins alone.
//
// A level's own model is read through MixedStageModel rather than counted
// outright, because that is the model its stage runs: the two roles and the
// three levels are the same set of models (review and triage run level 2 or the
// reviewer, adversarial level 3 or the reviewer), so an empty onAccount reads
// every one of them just as before, and a stage the account serves is the only
// model this drops.
//
// Callers ask this only where the gateway is on and enforcing: without it a
// provider model is refused (CheckProviderGateway) and every call would go to
// Anthropic, which AnthropicKeyNeeded decides.
func NeedsAnthropicKey(a Agent, providers map[string]ModelProvider, repo string, onAccount []string) bool {
	models := []string{a.ModelFor(RoleCoder), EffectiveBackground(a, providers)}
	if vision := a.VisionModel(); vision != "" {
		// An unset slot is no model at all, and an empty ID matches no route:
		// it is left out rather than counted as the direct call it is not.
		models = append(models, vision)
	}
	if l := a.Levels.L1; l != nil && l.Model != "" {
		models = append(models, l.Model)
	}
	for _, stage := range MixedAccountStages {
		if slices.Contains(onAccount, stage) {
			continue
		}
		if m := MixedStageModel(a, stage); m != "" {
			models = append(models, m)
		}
	}
	for _, model := range models {
		if _, p, ok := ProviderFor(providers, model); !ok || !p.AllowsData(repo) {
			return true
		}
	}
	return false
}

// AnthropicKeyNeeded is the whole rule, and the one both callers ask: does a
// run on this configuration need the Anthropic API key stored? Only an
// api-key run ever does (oauth has its own token, Vertex the job's account),
// and only when a call actually goes to Anthropic: only enforce routes a call
// to a provider (CheckProviderGateway refuses a provider model in any other
// mode), so under any other mode every call goes to Anthropic whatever the
// pins are -- and under enforce it is the pins, exactly as NeedsAnthropicKey
// reads them. mode is the effective one (the project's ceiling merged with the
// file), the same value the runner and validate compute, and onAccount is
// NeedsAnthropicKey's own list of the mix stages a Claude OAuth account serves.
func AnthropicKeyNeeded(a Agent, providers map[string]ModelProvider, repo, mode string, onAccount []string) bool {
	if a.Auth != "api-key" {
		return false
	}
	return mode != policy.ModeEnforce || NeedsAnthropicKey(a, providers, repo, onAccount)
}

// EffectiveBackground is the model of Claude Code's background (haiku-role)
// requests. The file's agent.models.background when set. Otherwise, with a
// coder a provider serves, the coder's own model: the alternative is Claude
// Code's built-in Claude haiku, a hidden call to Anthropic that no pin allows
// and that a run on a provider is not expected to make. With a Claude coder
// it stays unset, as it always was.
func EffectiveBackground(a Agent, providers map[string]ModelProvider) string {
	if a.Models.Background != "" {
		return a.Models.Background
	}
	if coder := a.ModelFor(RoleCoder); claimed(providers, coder) {
		return coder
	}
	return ""
}
