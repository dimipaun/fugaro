package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/task"
)

// R12's two facts, at the door that decides them (KS19,
// docs/keys-through-service/reconciliation.md F31 and F32).
//
// The owner's own `fugaro update --repo` is the one command that can read what
// each fact is about — the bundle's entries, the release the deployed service
// is on, the project's published allow-list, and the stage accounts this
// repository mixes — so it decides both and records them on that repository's
// entry in the local config, beside the switch that was already there. The
// repository root's plan then hands each fact to the job from that record
// (internal/infra's TestTheJobCarriesTheFactFromTheRecord), and the run reads
// it out of its own job (C1's names, internal/config/provider_served.go).
//
// Every test here drives the door's own call, as the switch's tests do
// (update_switch_test.go): the repository door is `fugaro update --repo`, and
// what it leaves on the entry is what the plan of that same run reads.

// providerServedRepo is the repository these tests drive the record for: the
// one the rigs' local config holds.
const providerServedRepo = "acme/sandbox"

// providerServedProvider is the one model provider the fixtures below allow
// this repository to send its code to, and so the one credential R12's first
// fact owes an entry for.
const providerServedProvider = "openrouter"

// providerServedDoc is the checkout document the door reads: the api-key
// repository whose provider key the service may take over (R6, D1634 — a
// switched api-key run goes on mounting its provider key until a fact says
// otherwise, which is the whole of what this record is for).
const providerServedDoc = "bitbucket"

// providerServedProviders is the local config's providers block: one provider
// allowed to this repository, which is the set runner.ProvidersFor answers and
// therefore the set of credentials the fact is read over.
const providerServedProviders = `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["deepseek/*"]
    allow_data_to: [acme/sandbox]
`

// providerServedStageAccount is the local config's one mix (B0,
// docs/mixed-credentials/spec.md §11): an account this repository's review
// stage goes out on instead of its provider key, admitted to this repository by
// its own allow_data_to — the account infra.MixedStageAccounts answers with,
// which is the whole of R12's "the record names a stage account".
const providerServedStageAccount = `claude_accounts:
  bmb: { allow_data_to: [acme/sandbox] }
stages:
  review: { claude_account: bmb }
`

// providerServedPolicy is the published node R12's third condition reads: a
// project that publishes an allow-list. The models are the ones the fixture's
// provider serves, and the mode is one the service serves an api-key
// repository under — the switch's own fourth condition, which the door is
// handed the same way the repository stage hands it (policyBudgetMode of the
// node it read).
func providerServedPolicy() *projectpolicy.Policy {
	return &projectpolicy.Policy{Budget: projectpolicy.Budget{
		Mode:          config.BudgetObserve,
		AllowedModels: []string{"deepseek/*"},
	}}
}

// providerServedBundle is the bundle document a run reads: the project's own
// Anthropic key — what the switch's readiness is read from for an api-key
// repository — and one entry per name, which is how a test says what the
// service holds.
func providerServedBundle(t *testing.T, entries ...string) string {
	t.Helper()
	doc := config.AnthropicSecret + ": " + credsValue(t, "model") + "\n"
	for _, name := range entries {
		doc += name + ": " + credsValue(t, "entry") + "\n"
	}
	return doc
}

// providerServedRig is the installation the door reads either fact on: the
// credentials service deployed under image, the extra local config the fact's
// own conditions need, and the bundle the fake hands back.
//
// image is where the second condition of BOTH facts is stated: the release the
// installation's own record names, which is the release of the service a run
// of it would call (installationServiceRelease, recipes_skew.go).
// An image of "" is the rig's OWN release — what an installation an update of
// THIS release applied holds (credentialsRef) — so a test that is not about the
// release condition says nothing about it.
func providerServedRig(t *testing.T, image, extra, bundle string) *imagesRig {
	t.Helper()
	r := credentialsRig(t)
	if image == "" {
		image = r.credentialsRef()
	}
	if extra != "" {
		r.appendConfig(t, extra)
	}
	seedCredentialsService(t, r, image)
	putSwitchBundle(t, r.initRig, []byte(bundle))
	return r
}

// providerServedRecord runs the repository door's own call over the rig and
// answers the entry it left on the local config, which is the value the plan of
// that same run is built from (infra.Repo reads it out of in.LC).
func providerServedRecord(t *testing.T, r *initRig, pol *projectpolicy.Policy, mode string) localcfg.Repo {
	t.Helper()
	_, entry := providerServedRun(t, r, pol, mode)
	return entry
}

// providerServedRun is providerServedRecord with the run that made the record,
// for the test that reads what the run said about it (e.r.res.Warnings).
//
// pol and mode are what the door read before it: the published node, and the
// budget mode out of it (policyBudgetMode) — R12's third condition and the
// switch's fourth, both of which the repository stage has in hand by the time
// it calls this.
func providerServedRun(t *testing.T, r *initRig, pol *projectpolicy.Policy, mode string) (*initEngine, localcfg.Repo) {
	t.Helper()
	e := rigEngine(t, r, &initOptions{yes: true})
	cfg, problems := config.Parse([]byte(checkoutYAML(providerServedDoc, config.AuthAPIKey, "aurora", "")))
	if cfg == nil {
		t.Fatalf("the fixture's fugaro.yaml does not parse: %v", problems)
	}
	e.r.recordCredentialsServiceReady(t.Context(), e.lc, switchOutputs(), cfg, pol, providerServedRepo,
		cfg.Git.Provider, cfg.Agent.Auth, infra.WorkflowAccounts(cfg, e.lc, providerServedRepo), mode)
	entry, ok := e.lc.Repos[providerServedRepo]
	if !ok {
		t.Fatalf("the door left no entry for %s: %v", providerServedRepo, e.lc.Repos)
	}
	return e, entry
}

// providerServedWebYAML is the checkout document the mount half of these tests
// plans a spec from: providerServedRun's own document with the one workflow the
// rig's local config lists (newInitRig's repos entry), so the repository root
// read below is the one the repository stage's own run would plan.
const providerServedWebYAML = "version: 1\nproject: aurora\ngit: { provider: bitbucket }\nagent: {}\nworkflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// providerServedEngine is the run the door's own call is made in, over the
// rig's local config, with the checkout's document parsed. A test that has to
// prepare the installation first — TestNoDatabaseKeepsItsMounts empties
// budget.rtdb_url, which is the whole of what "no database" means to the read
// (policyReadWith) — does it on e.lc between this call and providerServedDoor.
func providerServedEngine(t *testing.T, r *initRig) (*initEngine, *config.Config) {
	t.Helper()
	// The base image the repository root's daily check job needs before it will
	// plan at all, in the installation's own base registry (the rig's config
	// names none: nothing else here builds a root).
	r.appendConfig(t, "base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc}\n")
	e := rigEngine(t, r, &initOptions{yes: true})
	cfg, problems := config.Parse([]byte(providerServedWebYAML))
	if cfg == nil {
		t.Fatalf("the fixture's fugaro.yaml does not parse: %v", problems)
	}
	return e, cfg
}

// providerServedDoor is the repository stage's own three lines — repoPolicyRead,
// repoPolicyInput, recordCredentialsServiceReady (init.go) — over the node the
// caller read, and it answers the entry the run left on the local config.
func providerServedDoor(t *testing.T, e *initEngine, cfg *config.Config, pol *projectpolicy.Policy, mode string) localcfg.Repo {
	t.Helper()
	e.r.recordCredentialsServiceReady(t.Context(), e.lc, switchOutputs(), cfg, pol, providerServedRepo,
		cfg.Git.Provider, cfg.Agent.Auth, infra.WorkflowAccounts(cfg, e.lc, providerServedRepo), mode)
	entry, ok := e.lc.Repos[providerServedRepo]
	if !ok {
		t.Fatalf("the door left no entry for %s: %v", providerServedRepo, e.lc.Repos)
	}
	return entry
}

// providerServedMounts is the model credentials the repository root plans for
// this repository's one job, from the record the same run left on the local
// config: the tie between the door's answer and what a job is given, which is
// what R10 is about. infra.Repo reads the record out of in.LC and the node out
// of in.Policy, and both are the ones this run read.
func providerServedMounts(t *testing.T, lc *localcfg.Config, cfg *config.Config, pol *projectpolicy.Policy) []string {
	t.Helper()
	spec, err := infra.Repo(infra.Inputs{LC: lc, Repo: providerServedRepo, Cfg: cfg, Policy: pol,
		RepoURL: "https://bitbucket.org/acme/sandbox.git", Installation: switchOutputs()})
	if err != nil {
		t.Fatalf("the repository root does not plan: %v", err)
	}
	ws, ok := spec.Workflows["web"]
	if !ok {
		t.Fatalf("the root plans no web job: %d workflows", len(spec.Workflows))
	}
	var out []string
	for env, logical := range ws.SecretEnv {
		if config.IsModelSecretEnv(env) {
			out = append(out, env+"="+logical)
		}
	}
	slices.Sort(out)
	return out
}

// providerServedProviderKey is the mount this repository's one provider key
// takes in the job, built through the rule that names it rather than spelled
// (config.ProviderKeyEnv), so a test cannot pass on a variable the job and the
// gateway would disagree about.
func providerServedProviderKey() string {
	return config.ProviderKeyEnv("openrouter-api-key") + "=openrouter-api-key"
}

// publishNode writes the project's policy node with the budget block given and
// the rules marker that makes it visible to a reader (projectpolicy.Read): the
// node a project published, as the repository door's own read finds it. The
// allow-list is R12's third condition, so a node without one would answer this
// test's question for the wrong reason.
func publishNode(t *testing.T, r *imagesRig, mode string) {
	t.Helper()
	r.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	r.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": projectpolicy.Version,
		"budget": map[string]any{
			"mode":           mode,
			"per_run_usd":    9,
			"allowed_models": []string{"claude-sonnet-5-5"},
		},
	})
}

// theLoaderReadsProviderEntries puts this tree in the state the release that
// lands KS1 leaves it in: the bundle's loader knows C1's named-provider family
// (providerEntriesLoaderShipped), which is what the release providerEntriesSince
// names ships.
//
// Every fact below is recorded in that world, because a bundle holding a member
// of the family is not readable at all before it — the loader refuses the WHOLE
// document at such a key (credsvc.ErrBundleUnknownKey), so the door takes no
// reading from one while this tree's loader has no arm for the family, and the
// fact and the switch alike are left as the last reading wrote them
// (TestProviderEntriesSinceIsTheLoaderThisTreeBuilds is where this tree's own
// state, and that refusal, are read). The lever is
// config.ServiceHeldSecretNames' own: the release is one variable, and it is
// back where it was when the test ends.
func theLoaderReadsProviderEntries(t *testing.T) {
	t.Helper()
	shipped := providerEntriesLoaderShipped
	providerEntriesLoaderShipped = true
	t.Cleanup(func() { providerEntriesLoaderShipped = shipped })
}

// theLoaderDoesNotReadProviderEntries puts the tree in the state before the
// arm landed, so the gate's refusal stays pinned now that the tree ships it.
func theLoaderDoesNotReadProviderEntries(t *testing.T) {
	t.Helper()
	shipped := providerEntriesLoaderShipped
	providerEntriesLoaderShipped = false
	t.Cleanup(func() { providerEntriesLoaderShipped = shipped })
}

// providerEntry is C1's own name for this repository's key at that provider
// (credsvc.RepoCredentialKey), built through the rule rather than spelled, so a
// test cannot pass on a key the copy and the loader would disagree about.
func providerEntry(t *testing.T, provider string) string {
	t.Helper()
	slug, err := task.Slug(providerServedDoc, providerServedRepo)
	if err != nil {
		t.Fatal(err)
	}
	key, err := credsvc.RepoCredentialKey(slug, provider)
	if err != nil {
		t.Fatalf("credsvc.RepoCredentialKey(%s, %s): %v", slug, provider, err)
	}
	return key
}

// boolWord is the spelling a bool takes in the config a test writes by hand.
func boolWord(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// TestProviderEntriesSinceIsTheLoaderThisTreeBuilds is the tie the release
// constant and this tree's loader have to keep, and the reason the reading is
// gated at all: the bundle's loader refuses a document carrying a key it does
// not know, and it refuses the WHOLE document (credsvc.ErrBundleUnknownKey
// answers the document and not the entry), so a bundle holding one of C1's
// entries is served only by a service whose loader has the family's arm — and
// the service a release ships is built from that release's own tree.
//
// The gate is not a value to remember: it is read here against the loader's own
// key rule (credsvc.CredentialKey, the rule internal/credsvc/bundle.go reads
// every document key with), so the tree that lands KS1 and forgets the gate
// fails here, and so does one that flips the gate without the arm.
//
// What the gate itself does with such a bundle is pinned where the fact is
// recorded, on the rig that already holds one
// (TestTheFactIsRecordedWhenEveryProviderEntryIsThere's first arm): nothing is
// written from it while the loader cannot read the family, which is what
// origin/main answered this same document with.
func TestProviderEntriesSinceIsTheLoaderThisTreeBuilds(t *testing.T) {
	key := providerEntry(t, providerServedProvider)
	if !strings.HasPrefix(key, credsvc.RepoCredentialPrefix) {
		t.Fatalf("%s is not a key of C1's family %s: this test is about what this tree's loader knows of the keys that family spells", key, credsvc.RepoCredentialPrefix)
	}
	_, _, _, known := credsvc.CredentialKey(key)
	if known != providerEntriesLoaderShipped {
		t.Errorf("credsvc.CredentialKey answers %v for %s, a key of C1's family, and providerEntriesLoaderShipped — what readCredentialsBundle gates the whole reading on, and what providerEntriesSince's claim that a service reads the family rests on — is %v: a tree whose loader has no arm for the family can build no service that reads a document holding one, and a switch or a fact recorded as if it could names a service that refuses every call of the installation", known, key, providerEntriesLoaderShipped)
	}
}

// providerServedOffWord is the word R13's budget-off row was written for, and
// the word this tree reads as "not a budget mode any more" (policy.Mode.Removed,
// D3009). It is spelled once, here, and every arm below asks the vocabulary
// about it rather than comparing to a literal.
const providerServedOffWord = "off"

// TestTheRecordFollowsTheRoutingTableChain pins the door's switch after RA7:
// the record and the bundle's readiness decide on the routing table's chain arm
// (infra.CredentialsServiceServesChains), where the release-1 bridge they
// replaced answered false for every resolved checkout — the retired key is
// dropped by the time a document is read, so no repository was ever recorded
// served and a provider-key mount was never dropped. A chain-served repository
// now records the fact true and its provider key leaves the job, so the three
// arms below hold that: a table that admits the repository records true, one
// that admits none records false, and a bundle without the App key answers the
// readiness reading false with the reason that names it.
//
// Mutation (make the record the installed fact alone — line 840 as
// `serves := installed`, or line 611 as `served := lc.CredentialsService !=
// nil`): arm 1 records true where no chain admits the repository, or arm 2
// records true where the table admits a different one, and both fail here.
func TestTheRecordFollowsTheRoutingTableChain(t *testing.T) {
	theLoaderReadsProviderEntries(t)
	admits := routing.Table{{Match: "*", Chain: []routing.Source{
		{Kind: routing.KindAnthropic, Admit: []string{providerServedRepo}},
	}}}
	admitsAnother := routing.Table{{Match: "*", Chain: []routing.Source{
		{Kind: routing.KindAnthropic, Admit: []string{"acme/other"}},
	}}}
	cfg, problems := config.Parse([]byte(checkoutYAML("github", config.DefaultAgentAuth, "aurora", "")))
	if cfg == nil {
		t.Fatalf("the fixture's fugaro.yaml does not parse: %v", problems)
	}
	// The bundle's own key for this repository's provider entry: keyed by the
	// repository's digest AT ITS GIT PROVIDER (task.Slug), which is github here
	// and not the bitbucket slug providerEntry builds.
	ghSlug, err := task.Slug(cfg.Git.Provider, providerServedRepo)
	if err != nil {
		t.Fatal(err)
	}
	ghEntry, err := credsvc.RepoCredentialKey(ghSlug, providerServedProvider)
	if err != nil {
		t.Fatalf("credsvc.RepoCredentialKey(%s, %s): %v", ghSlug, providerServedProvider, err)
	}

	// Arm 1: a chain admits the repository and the bundle holds what its run
	// would ask the service for — the App key a GitHub run mints with and the
	// provider entry the reading counts — so the fact is recorded true.
	r := providerServedRig(t, "", providerServedProviders,
		providerServedBundle(t, config.GitHubAppKeySecret, ghEntry))
	credentialsGitHubRepo(t, r)
	e := rigEngine(t, r.initRig, &initOptions{yes: true})
	e.lc.ModelRouting = admits
	if got := providerServedDoor(t, e, cfg, providerServedPolicy(), config.BudgetObserve); got.ProviderKeysServed == nil || !*got.ProviderKeysServed {
		t.Errorf("a chain the table admits the repository to recorded ProviderKeysServed %v, want true: the switch is the chain arm now (infra.CredentialsServiceServesChains) and the bundle holds the key and the entry, so the job's provider key leaves it (R12)", got.ProviderKeysServed)
	}

	// Arm 2: the table admits another repository, so the service serves this one
	// nothing and the fact is false — the value the record always wrote before
	// RA7, which must stay the answer for a repository no chain admits.
	r2 := providerServedRig(t, "", providerServedProviders,
		providerServedBundle(t, config.GitHubAppKeySecret, ghEntry))
	credentialsGitHubRepo(t, r2)
	e2 := rigEngine(t, r2.initRig, &initOptions{yes: true})
	e2.lc.ModelRouting = admitsAnother
	if got := providerServedDoor(t, e2, cfg, providerServedPolicy(), config.BudgetObserve); got.ProviderKeysServed == nil || *got.ProviderKeysServed {
		t.Errorf("a table that admits no chain of the repository recorded ProviderKeysServed %v, want false: no chain of it serves this repository, so its job keeps the key it mounts", got.ProviderKeysServed)
	}
	// Arm 2b: the bundle's own readiness takes the chain's answer too — the same
	// repository, whose bundle holds everything a run would ask for, is still
	// not ready, because no chain of the table serves it.
	readyNoChain, _, _ := e2.r.credentialsBundleServes(t.Context(),
		credentialsServiceProbe(e2.lc, switchOutputs()), providerServedPolicy(),
		providerServedRepo, "", nil, cfg.Git.Provider)
	if readyNoChain {
		t.Errorf("the reading answered ready for a repository no chain of the table admits: its served arm is the chain's (infra.CredentialsServiceServesChains), so a repository the table does not serve is never reported ready")
	}

	// Arm 3: the App key the readiness half needs is absent, so the reading is
	// not ready and its third answer names what is missing.
	r3 := providerServedRig(t, "", providerServedProviders,
		providerServedBundle(t, ghEntry))
	credentialsGitHubRepo(t, r3)
	e3 := rigEngine(t, r3.initRig, &initOptions{yes: true})
	e3.lc.ModelRouting = admits
	ready, record, why := e3.r.credentialsBundleServes(t.Context(),
		credentialsServiceProbe(e3.lc, switchOutputs()), providerServedPolicy(),
		providerServedRepo, "", nil, cfg.Git.Provider)
	if !record {
		t.Fatalf("the bundle was read but the reading answered record=false: %q", why)
	}
	if ready {
		t.Errorf("a bundle holding no App key answered ready, want false: a GitHub run mints its installation token there and opens the provider keyless, so its job keeps the App key's mount (F29)")
	}
	if !strings.Contains(why, "GitHub App key") {
		t.Errorf("the reading answered why = %q, want the App key named: the person reads the cause of the mount that stayed", why)
	}
}
