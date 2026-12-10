package cli

//fugaro:labels unplaced

// E1 of docs/one-provider-key: an installation at the PREVIOUS shape — one
// `repo-credential--<slug>--<provider>` entry per repository for a provider
// whose key they all share, plus a repository's own Anthropic key under its
// `--project` entry (config.AnthropicKeyAccount) — reaches the new shape with
// `fugaro update` alone: the ONE project entry `provider-key--<provider>`
// (D3671) written once for the project, the equal repository entries collapsed
// (D3672), and a repository whose own value differs kept as the override the
// reader prefers and named in one line. A run's routed provider call is then
// served from the project entry (the resolver, D3670), and a second update
// changes nothing.
//
// The convergence these tests drive is the update's own stage: `fugaro update`
// registers newCredentialsCopyStage (init_stages.go) immediately after the
// stage that deploys the credentials service, and h.apply runs that stage
// exactly as the door does — the whole of what `fugaro update` does to the
// bundle. The installation is the copy fixture's: a real local config, the
// Secret Manager fake holding the bundle and the containers, and a Cloud Run
// fake answering "no credentials service is deployed here" (the guard has no
// deployed service to refuse the document, and the write lands as every other
// writer's of the same document does).
//
// The red step is PK3 reverted: the copy that once re-created one equal
// repository entry per repository on every run leaves the previous shape in
// place — the project entry is not written, the four OpenRouter entries stand,
// and the resolver serves each repository its own entry rather than the
// project's. Every assertion about a value goes through assertNoValue: the
// convergence moves credentials and compares them in memory, and the one thing
// it may never do is print one (F9).

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
)

// e1Repos is the four repositories of the previous-shape installation, each
// holding an OpenRouter entry of the same value and, for one of them, an
// Anthropic key of its own under the `--project` entry.
var e1Repos = []string{"acme/app", "acme/sandbox", "acme/tools", "acme/labs"}

// ownPairFor is copyOwnPair over a stated repository: the pair of a key a
// repository holds as its OWN (config.AnthropicKeyAccount, D3008), whose one
// home is the repository's own container. The fixture declares no repository of
// e1Repos, so a test builds the pair the way copyRepositoryKeys does for each.
func ownPairFor(t *testing.T, repo string) keyCopy {
	t.Helper()
	slug := mustSlug("github", repo)
	entry, err := credsvc.RepoCredentialKey(slug, config.AnthropicKeyAccount)
	if err != nil {
		t.Fatal(err)
	}
	return keyCopy{
		container:  config.AnthropicSecret,
		repoID:     gcp.SecretID(slug, config.AnthropicSecret),
		entry:      entry,
		baseURL:    anthropicAPIURL,
		auth:       providerAuthXAPIKey,
		repo:       repo,
		credential: config.AnthropicKeyAccount,
		own:        true,
	}
}

// e1PreviousShape is one installation at the previous shape: the four
// repositories' OpenRouter entries (values[i] under e1Repos[i]) and one
// repository's own Anthropic key under its `--project` entry, equal to the
// project's anthropic-api-key. It answers the pairs and the document, and it
// seeds the containers the convergence reads: the project-wide OpenRouter
// container with the shared value, and the one repository's own Anthropic
// container.
func e1PreviousShape(t *testing.T, values []string, anthropic string) (*copyRig, []keyCopy) {
	t.Helper()
	pairs := make([]keyCopy, 0, len(e1Repos)+1)
	var doc strings.Builder
	for i, repo := range e1Repos {
		p := providerPairFor(t, repo)
		pairs = append(pairs, p)
		doc.WriteString(entryDocFor(p, values[i]))
	}
	own := ownPairFor(t, e1Repos[0])
	pairs = append(pairs, own)
	doc.WriteString(entryDocFor(own, anthropic))
	// The project's own Anthropic key, the entry the repository's `--project`
	// entry collapses into (D3673): a plain scalar under the project's name.
	doc.WriteString(config.AnthropicSecret + ": " + anthropic + "\n")

	// The project entry is written from the project-wide container, so it is
	// seeded with the shared value; and the one repository's own Anthropic
	// container holds the key its `--project` entry carries. The project's key
	// reaches that repository alone (project_secrets), which is what lets its
	// equal entry collapse.
	extra := "project_secrets:\n  " + config.AnthropicSecret + ": { allow_data_to: [" + e1Repos[0] + "] }\n"
	h := newProviderRigWith(t, projectProvidersYAML, extra, []byte(doc.String()), pairs...)
	h.sm.Seed(copyContainerID("openrouter-key"), nil, []byte(values[0]))
	h.sm.Seed(gcp.SecretID(mustSlug("github", e1Repos[0]), config.AnthropicSecret), nil, []byte(anthropic))
	return h, pairs
}

// TestAnInstallationAtThePreviousShapeConverges is E1's acceptance: the
// previous shape reaches the new one with the update's own copy, a routed
// provider call is served from the project entry, a differing entry survives
// and is reported, and a second update changes nothing.
func TestAnInstallationAtThePreviousShapeConverges(t *testing.T) {
	t.Run("the equal entries converge and a run is served the project entry", func(t *testing.T) {
		shared := credsValue(t, "shared")
		anthropic := credsValue(t, "anthropic")
		values := []string{shared, shared, shared, shared}
		h, pairs := e1PreviousShape(t, values, anthropic)

		oc, out, err := h.apply(t)
		if err != nil {
			t.Fatalf("the convergence of an installation at the previous shape failed: %v", err)
		}
		assertNoValue(t, out, shared, anthropic)
		if !oc.Changed {
			t.Fatalf("the convergence wrote the project entry and collapsed the equal repository entries, and reports no change: %+v", oc)
		}
		// The ONE project entry holds the shared value (D3671), written once for
		// the project and not once per repository.
		if got, ok := projectProviderValue(t, h.sm, h.bundle, "openrouter"); !ok || got != shared {
			t.Errorf("the project entry does not hold the shared value (found=%v, %d bytes, want %d): the project's provider key is entered once for the project (D3671)", ok, len(got), len(shared))
		}
		// Every equal repository entry is gone, and so is the repository's own
		// Anthropic `--project` entry, which collapsed into the project's key.
		for i, p := range pairs {
			if _, found := repoEntryValue(t, h.sm, h.bundle, p.entry); found {
				t.Errorf("the entry %s survives (repository %s): it was proved equal to the project entry in memory and is redundant (D3672, D3673)", p.entry, e1Repos[i%len(e1Repos)])
			}
		}
		// The project's own Anthropic key is not a second writer's to move: it
		// holds what it held (D3673).
		if held, ok := bundleOf(t, h.sm, h.bundle).Lookup(config.AnthropicSecret); !ok || held.Value() != anthropic {
			t.Errorf("the project's anthropic-api-key was moved by the convergence: the collapse deletes the repository's own entry and never rewrites the project's")
		}
		// A run's routed provider call is served from the project entry: the
		// resolver answers the project entry's document key for a repository
		// whose own entry was collapsed (D3670, R5).
		b := bundleOf(t, h.sm, h.bundle)
		wantKey, err := credsvc.ProjectProviderKey("openrouter")
		if err != nil {
			t.Fatal(err)
		}
		for _, repo := range e1Repos {
			entry, key, ok := credsvc.ResolveProviderKey(b, mustSlug("github", repo), "openrouter")
			if !ok {
				t.Fatalf("the resolver serves %s no entry, and the project entry %s is in the document: a routed call of that repository has to reach a key (D3670)", repo, wantKey)
			}
			if key != wantKey {
				t.Errorf("the resolver answered %s for %s, want the project entry %s: a repository whose own entry was collapsed is served the project's (D3672)", key, repo, wantKey)
			}
			if entry.Value() != shared {
				t.Errorf("the entry the resolver serves %s holds %d bytes, want the shared %d: the project entry is what serves it", repo, len(entry.Value()), len(shared))
			}
		}
		if !strings.Contains(oc.Detail, "collapsing 5 equal repository entries") {
			t.Errorf("the run says %q, want the four OpenRouter entries and the one Anthropic entry named in the count: every equal entry the convergence deleted is one it proved equal", oc.Detail)
		}

		// A second update of the same installation changes nothing: the project
		// entry is already there and no repository entry comes back (F16).
		first := h.adds()
		oc2, out2, err := h.apply(t)
		if err != nil {
			t.Fatalf("the second update failed: %v", err)
		}
		assertNoValue(t, out2, shared, anthropic)
		if oc2.Changed {
			t.Errorf("the second update moved the bundle: %+v", oc2)
		}
		if second := h.adds() - first; second != 0 {
			t.Errorf("the second update added %d version(s) of the bundle, want none: a repeat update changes nothing (F16)", second)
		}
		for _, p := range pairs {
			if _, found := repoEntryValue(t, h.sm, h.bundle, p.entry); found {
				t.Errorf("the second update re-created the repository entry %s the project entry already serves (F16)", p.entry)
			}
		}
	})

	t.Run("a differing entry survives and is reported", func(t *testing.T) {
		shared, ownValue := credsValue(t, "shared"), credsValue(t, "own")
		anthropic := credsValue(t, "anthropic")
		// Three repositories share the project's value; the fourth holds a key
		// of its own, which differs.
		values := []string{shared, shared, shared, ownValue}
		h, pairs := e1PreviousShape(t, values, anthropic)

		oc, out, err := h.apply(t)
		if err != nil {
			t.Fatalf("the convergence over a differing entry failed: %v", err)
		}
		assertNoValue(t, out, shared, ownValue, anthropic)
		if !oc.Changed {
			t.Fatalf("the convergence kept one entry, collapsed three and wrote the project entry, and reports no change: %+v", oc)
		}
		if got, ok := projectProviderValue(t, h.sm, h.bundle, "openrouter"); !ok || got != shared {
			t.Errorf("the project entry does not hold the shared value (found=%v, want %d bytes): the project's container decides it (D3671)", ok, len(shared))
		}
		// The three equal entries are gone; the differing one is kept as the
		// override the reader prefers (D3672).
		for i, p := range pairs[:len(e1Repos)-1] {
			if _, found := repoEntryValue(t, h.sm, h.bundle, p.entry); found {
				t.Errorf("the equal entry %s survives (repository %s): it holds what the project entry holds", p.entry, e1Repos[i])
			}
		}
		diff := pairs[len(e1Repos)-1]
		if got, ok := repoEntryValue(t, h.sm, h.bundle, diff.entry); !ok || got != ownValue {
			t.Errorf("the differing entry for %s was not kept (found=%v, %d bytes, want %d): the reader prefers a repository's own entry and the convergence may not delete it (D3672)", diff.repo, ok, len(got), len(ownValue))
		}
		// The run names the repository whose own key it keeps and why, and
		// prints no value.
		if !strings.Contains(out, "acme/labs") || !strings.Contains(out, "differs") {
			t.Errorf("the run does not name the repository whose entry it keeps and why: %q", out)
		}
		// And the resolver serves the override to that repository, the project
		// entry to the others: the document the run left is the one the service
		// routes by (D3670, D3672).
		b := bundleOf(t, h.sm, h.bundle)
		if entry, key, ok := credsvc.ResolveProviderKey(b, mustSlug("github", diff.repo), "openrouter"); !ok || key != diff.entry || entry.Value() != ownValue {
			t.Errorf("the resolver serves %s %s (ok=%v), want its own entry %s: a repository whose value differs keeps its own key (D3672)", diff.repo, key, ok, diff.entry)
		}
		projectKey, err := credsvc.ProjectProviderKey("openrouter")
		if err != nil {
			t.Fatal(err)
		}
		if _, key, ok := credsvc.ResolveProviderKey(b, mustSlug("github", e1Repos[0]), "openrouter"); !ok || key != projectKey {
			t.Errorf("the resolver serves %s %s (ok=%v), want the project entry %s: the collapsed repository is served the project's (D3670)", e1Repos[0], key, ok, projectKey)
		}
	})
}
