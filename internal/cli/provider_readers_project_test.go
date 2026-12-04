package cli

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// PK6: the CLI's three readers of a provider key — doctor's routing-bundle
// check, the workspace share's kind rule and the repository record's
// ProviderKeysServed fact — see the project's entry (provider-key--<provider>,
// D3670, D3671) where a repository holds no named entry of its own. Before
// this, each asked only C1's per-repository family, so an installation whose
// equal entries `fugaro update` collapsed (PK3) read as serving nobody.
//
// The tests are behavioural: each drives the reader's own door over a bundle
// that holds ONLY the project entry, which is the shape the collapse leaves,
// and asserts the answer the resolver owes it.

// projectProviderEntry is the project's entry key for a provider, built through
// the family's own rule rather than spelled, so a test cannot pass on a key the
// loader and the resolver would disagree about.
func projectProviderEntry(t *testing.T, provider string) string {
	t.Helper()
	key, err := credsvc.ProjectProviderKey(provider)
	if err != nil {
		t.Fatalf("credsvc.ProjectProviderKey(%s): %v", provider, err)
	}
	return key
}

// TestProviderKeysServedStaysOnAfterTheCollapse is R12's first fact after the
// collapse F7 names: the bundle holds the project's entry for the one provider
// this repository's config names and no per-repository entry at all, and the
// record has to stay ON. The resolver serves this repository the project's
// entry where it holds none of its own (credsvc.ResolveProviderKey, D3670), so
// a routed call really reaches a key and the run may keep the fact's promise —
// while a fact read from C1's family alone would say the bundle holds nothing
// and leave the job mounting a key the service is the one holding.
func TestProviderKeysServedStaysOnAfterTheCollapse(t *testing.T) {
	theLoaderReadsProviderEntries(t)
	project := projectProviderEntry(t, providerServedProvider)
	if _, kind, tier, ok := credsvc.CredentialKey(project); !ok || kind != credsvc.KindProviderProject || tier != creds.TierC {
		t.Fatalf("CredentialKey(%s) = (%v, %v, %v), want the project family at tier C: this test's own name is not one the loader reads as the family's", project, kind, tier, ok)
	}

	// The repository's own entry is deliberately absent: the bundle holds the
	// project's one entry, which is what `fugaro update` writes from the
	// project container once it has collapsed the equal per-repository copies.
	got := providerServedRecord(t, providerServedRig(t, "", providerServedProviders,
		providerServedBundle(t, project)).initRig, providerServedPolicy(), config.BudgetObserve)
	if !got.ProviderKeysServedOn() {
		t.Errorf("the bundle holds %s, the project's entry for the one provider %s names, and the record says the repository's provider keys are not served: a call through it reaches the service, so the fact has to be on, and reading C1's per-repository family alone would leave the job mounting a key while the service holds one for it (D3670, F7)", project, providerServedRepo)
	}
}

// TestDoctorSeesAProjectEntry is the routing-bundle check over a bundle whose
// provider credential is held once, for the project (credsvc.ProjectProviderKey),
// rather than per repository (credsvc.RepoCredentialKey). The chain's provider
// source is served by that one entry, so the check's answer is "holds every one
// of them"; reading C1's family alone would warn that the source is missing and
// hand the owner a `secrets set --repo` that writes a copy the collapse removed.
func TestDoctorSeesAProjectEntry(t *testing.T) {
	r := doctorRoutingRig(t, doctorRoutingSources)
	slug := mustSlug("github", "acme/app")
	project := projectProviderEntry(t, "openrouter")
	doc := config.BitbucketSecret + ": " + credsValue(t, "token") + "\n" +
		// The Anthropic source is still served by this repository's own key
		// (copyRepositoryKeys), and the provider source by the project's.
		copyEntryDoc(doctorRoutingEntry(t, slug, config.AnthropicKeyAccount), credsValue(t, "own"), anthropicAPIURL, providerAuthXAPIKey, credsvc.ProviderKeySource{}) +
		copyEntryDoc(project, credsValue(t, "provider"), "https://openrouter.ai/api", providerAuthBearer, credsvc.ProviderKeySource{})
	bundleFixtureFor(t, r.sm, "aurora", []byte(doc))

	o, out := doctorRoutingOutput(t, checkBitbucketTokenFlag)
	cs := checksByID(o, doctorRoutingBundleID)
	if len(cs) != 1 || !cs[0].OK || cs[0].Severity != "info" {
		t.Fatalf("routing-bundle-source = %+v, want one measurement: the project entry %s serves the openrouter source, and the repository's own key serves the Anthropic one:\n%s", cs, project, out)
	}
	if !strings.Contains(cs[0].Problem, "holds every one of them") {
		t.Errorf("the measurement does not say the bundle holds them: %q", cs[0].Problem)
	}
}

// TestTheWorkspaceShareSeesAProjectEntry is the workspace share over the
// project's entry: provider-key--<provider> is a provider key and is offered
// like any model entry (WC1, D2978, F7), exactly as the repository's named
// entry and the single project key are. Reading C1's family alone would answer
// the general "not a credential the workspace can offer its members", which is
// false about a name the workspace's bundle really holds.
func TestTheWorkspaceShareSeesAProjectEntry(t *testing.T) {
	_, _, owner := workspaceOwnerHome(t)
	workspaceAppend(t, owner, workspaceOwnerTable)
	project := projectProviderEntry(t, "openrouter")

	out, _, chainErr := execute(t, "workspace", "share", project, "--workspace", "workspace-alpha", "--projects", "aurora")
	assertNoPrompt(t, out)
	workspaceAssertSavedNotLive(t, "workspace share", out, chainErr)
	if !strings.Contains(out, "offer "+project) {
		t.Errorf("the share of %s does not read as an offer:\n%s", project, out)
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, owner)))
	if err != nil {
		t.Fatalf("%v\n%s", err, readFileString(t, owner))
	}
	entry, ok := workspaceShared(lc)[project]
	if !ok {
		t.Fatalf("the share of %s wrote no entry:\n%s", project, readFileString(t, owner))
	}
	if entry.Kind != localcfg.WorkspaceSharedModel {
		t.Errorf("the entry for %s is kind %q, want %q: a provider key is offered as a model entry, which is what a call spent through one is", project, entry.Kind, localcfg.WorkspaceSharedModel)
	}
}
