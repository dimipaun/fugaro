package cli

//fugaro:labels update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// This file is PK3 of docs/one-provider-key: the convergence the copy of
// `fugaro update` makes of the bundle's provider entries (D3670–D3676). The
// machinery it drives is update_keys.go's; what these tests pin is the SHAPE it
// leaves the document in — one project entry per provider, a repository entry
// only where the repository's own value differs, equal entries deleted after an
// in-memory comparison, the value the most per-repository entries hold where no
// project container holds the key, a tie that writes nothing, and the
// last-serving-entry proof the route and the cascade answer.
//
// Every assertion about a value goes through assertNoValue: the convergence
// moves credentials and compares them in memory, and the one thing it may never
// do is print one (F9).

// providerPairFor is a provider pair over a repository the fixture does not
// declare, so a test can put more per-repository entries in front of the
// convergence than the two-repository fixture holds (the majority and tie tests
// need three). Its container is the fixture provider's own `secret`, and its
// two routing facts are that provider's declaration — the pair is built the way
// copyProviderKeys builds one, only for a repository of the test's own.
func providerPairFor(t *testing.T, repo string) keyCopy {
	t.Helper()
	slug := mustSlug("github", repo)
	entry, err := credsvc.RepoCredentialKey(slug, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	return keyCopy{
		container:  "openrouter-key",
		repoID:     gcp.SecretID(slug, "openrouter-key"),
		projectID:  gcp.ProjectSecretID(initProjectName, "openrouter-key"),
		entry:      entry,
		baseURL:    "https://openrouter.ai/api/v1",
		auth:       providerAuthBearer,
		repo:       repo,
		credential: "openrouter",
	}
}

// newProviderRig is the stage over an installation whose bundle a test states
// and whose pairs a test puts in front of the machinery (withCopySources), so a
// provider can be given repositories the fixture does not declare. It is the
// provider-half counterpart of newCopyRig, which drives ONE pair over a
// container the test seeds.
func newProviderRig(t *testing.T, doc []byte, pairs ...keyCopy) *copyRig {
	t.Helper()
	return newProviderRigWith(t, projectProvidersYAML, "", doc, pairs...)
}

// newProviderRigWith is newProviderRig over a stated providers block and the
// blocks a test needs beside it (copyFixtureWithBlocks).
func newProviderRigWith(t *testing.T, providers, extra string, doc []byte, pairs ...keyCopy) *copyRig {
	t.Helper()
	f, sm, svc := copyFixtureWithBlocks(t, providers, extra)
	bundle := bundleFixtureFor(t, sm, initProjectName, doc)
	sm.AllowAccess()
	withCopySources(t, pairs...)
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	cmd := NewRootCmd()
	cmd.SetOut(out)
	cmd.SetErr(&syncBuf{})
	cmd.SetIn(strings.NewReader(""))
	run := newInitRun(cmd, &initOptions{door: updateDoor.name})
	run.setProject(lc)
	return &copyRig{f: f, sm: sm, svc: svc, s: newCredentialsCopyStage(&initEngine{r: run, lc: lc, path: f.path}),
		cmd: cmd, out: out, bundle: bundle}
}

// projectProviderValue is the value the document holds under a provider's
// project entry (provider-key--<provider>, D3671), read out of the raw document
// because the loader indexes that family outside byName, and whether the entry
// is there at all.
func projectProviderValue(t *testing.T, sm *gcpfake.Secrets, bundle, provider string) (string, bool) {
	t.Helper()
	raw := sm.Latest(bundle)
	if raw == nil {
		t.Fatalf("the bundle %s holds no version", bundle)
	}
	_, root, err := bundleNodes(raw)
	if err != nil {
		t.Fatalf("the document this run left does not parse: %v\n%s", err, raw)
	}
	name, err := credsvc.ProjectProviderKey(provider)
	if err != nil {
		t.Fatal(err)
	}
	value, _, _, ok := bundleProviderEntry(root, name)
	return value, ok
}

// repoEntryValue is the value the document holds under one repository entry, or
// whether it holds one: the raw read the convergence itself makes, told apart
// from the loader's Lookup (which does not reach the family).
func repoEntryValue(t *testing.T, sm *gcpfake.Secrets, bundle, entry string) (string, bool) {
	t.Helper()
	raw := sm.Latest(bundle)
	if raw == nil {
		t.Fatalf("the bundle %s holds no version", bundle)
	}
	_, root, err := bundleNodes(raw)
	if err != nil {
		t.Fatalf("the document this run left does not parse: %v\n%s", err, raw)
	}
	return bundleDocEntryValue(root, entry)
}

// entryDocFor is copyEntryDoc over a pair and a value: the document fragment one
// per-repository entry is seeded with, spelled as the service's loader reads it.
// The entry carries the copy's own marker (a container and a version), because
// these entries stand for the ones KS12's copy wrote: the convergence counts an
// entry the copy did not write as an override and no source for the project
// value (R4, D3672), so a test that seeded a marker-less one would be asking the
// majority question of an entry the count refuses to read.
func entryDocFor(pair keyCopy, value string) string {
	return copyEntryDoc(pair.entry, value, pair.baseURL, pair.auth,
		credsvc.ProviderKeySource{Container: pair.container, Version: "1"})
}

// TestUpdateCollapsesEqualProviderEntriesIntoTheProjectEntry: a project-wide
// container holds the key and the bundle holds a per-repository entry for each
// repository that holds the same value. The run writes the project entry from
// the container and DELETES both equal repository entries — the shape D3672
// leaves — and it reads each value back to prove the equality before it deletes
// anything (F16).
func TestUpdateCollapsesEqualProviderEntriesIntoTheProjectEntry(t *testing.T) {
	value := credsValue(t, "shared")
	appSlug, otherSlug := mustSlug("github", "acme/app"), mustSlug("bitbucket", "acme/other")
	appEntry, err := credsvc.RepoCredentialKey(appSlug, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	otherEntry, err := credsvc.RepoCredentialKey(otherSlug, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	baseURL, auth := "https://openrouter.ai/api/v1", providerAuthBearer
	doc := []byte(copyEntryDoc(appEntry, value, baseURL, auth, credsvc.ProviderKeySource{}) +
		copyEntryDoc(otherEntry, value, baseURL, auth, credsvc.ProviderKeySource{}))

	h := newEnumRig(t, projectProvidersYAML, doc)
	h.sm.Seed(copyContainerID("openrouter-key"), nil, []byte(value))

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the convergence over equal repository entries failed: %v", err)
	}
	assertNoValue(t, out, value)
	if !oc.Changed {
		t.Fatalf("the convergence wrote the project entry and deleted two equal entries and reports no change: %+v", oc)
	}
	if n := h.adds(); n != 1 {
		t.Errorf("the convergence added %d version(s) of the bundle, want one: the project entry and both deletions are one document", n)
	}
	if got, ok := projectProviderValue(t, h.sm, h.bundle, "openrouter"); !ok || got != value {
		t.Errorf("the project entry does not hold the project-wide container's value (found=%v, %d bytes, want %d): the project entry is the one every repository without an override is served (D3671)", ok, len(got), len(value))
	}
	for _, entry := range []string{appEntry, otherEntry} {
		if _, found := repoEntryValue(t, h.sm, h.bundle, entry); found {
			t.Errorf("the entry %s survives: its value was proved equal to the project entry's in memory and it is redundant (D3672)", entry)
		}
	}
	if !strings.Contains(oc.Detail, "collapsing 2 equal repository entries") {
		t.Errorf("the run says %q, want the two collapsed entries named in the count", oc.Detail)
	}
}

// TestUpdateKeepsADifferingEntryAndSaysWhy: one repository's entry holds a value
// the project entry does not, so it is kept as the override the reader prefers
// (D3672), while the equal one beside it is deleted. The kept entry is named in
// one line and no value is printed.
func TestUpdateKeepsADifferingEntryAndSaysWhy(t *testing.T) {
	projectValue, ownValue := credsValue(t, "project"), credsValue(t, "own")
	appSlug, otherSlug := mustSlug("github", "acme/app"), mustSlug("bitbucket", "acme/other")
	appEntry, err := credsvc.RepoCredentialKey(appSlug, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	otherEntry, err := credsvc.RepoCredentialKey(otherSlug, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	baseURL, auth := "https://openrouter.ai/api/v1", providerAuthBearer
	doc := []byte(copyEntryDoc(appEntry, ownValue, baseURL, auth, credsvc.ProviderKeySource{}) +
		copyEntryDoc(otherEntry, projectValue, baseURL, auth, credsvc.ProviderKeySource{}))

	h := newEnumRig(t, projectProvidersYAML, doc)
	h.sm.Seed(copyContainerID("openrouter-key"), nil, []byte(projectValue))

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the convergence over a differing entry failed: %v", err)
	}
	assertNoValue(t, out, projectValue, ownValue)
	if !oc.Changed {
		t.Fatalf("the convergence kept one entry, deleted another and wrote the project entry, and reports no change: %+v", oc)
	}
	if got, ok := repoEntryValue(t, h.sm, h.bundle, appEntry); !ok || got != ownValue {
		t.Errorf("the differing entry was not kept (found=%v, %d bytes, want %d): the reader prefers a repository's own entry and the convergence may not delete it (D3672)", ok, len(got), len(ownValue))
	}
	if _, found := repoEntryValue(t, h.sm, h.bundle, otherEntry); found {
		t.Errorf("the equal entry %s survives: it holds what the project entry holds and is redundant", otherEntry)
	}
	if !strings.Contains(out, "acme/app") || !strings.Contains(out, "differs") {
		t.Errorf("the run does not name the repository whose entry it keeps and why: %q", out)
	}
}

// TestUpdateNeverDeletesTheLastServingEntry: a repository the provider's
// allow_data_to does not admit is one the route refuses before it reads the
// bundle (F14(2)), so the project entry does not serve it and its own entry is
// the last one that does. The run keeps that entry even where its value equals
// the project entry's — the route's own predicate is the test of serving (T1,
// M3), not the copy's equality alone.
func TestUpdateNeverDeletesTheLastServingEntry(t *testing.T) {
	value := credsValue(t, "shared")
	// openrouter admits acme/app alone, so the project entry serves acme/app and
	// not acme/other.
	providers := strings.Replace(projectProvidersYAML, "    models: [\"deepseek/*\"]\n", "    models: [\"deepseek/*\"]\n    allow_data_to: [\"acme/app\"]\n", 1)
	app := providerPairFor(t, "acme/app")
	other := providerPairFor(t, "acme/other")
	doc := []byte(entryDocFor(app, value) + entryDocFor(other, value))

	h := newProviderRigWith(t, providers, "", doc, app, other)
	h.sm.Seed(copyContainerID("openrouter-key"), nil, []byte(value))

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the convergence over a repository the provider does not admit failed: %v", err)
	}
	assertNoValue(t, out, value)
	if !oc.Changed {
		t.Fatalf("the convergence wrote the project entry and collapsed the served entry, and reports no change: %+v", oc)
	}
	if _, found := repoEntryValue(t, h.sm, h.bundle, app.entry); found {
		t.Errorf("the entry for the served repository %s survives: the project entry serves it, so it is redundant", app.repo)
	}
	if got, ok := repoEntryValue(t, h.sm, h.bundle, other.entry); !ok || got != value {
		t.Errorf("the entry for %s, which the project entry does not serve, was deleted (found=%v, want %d bytes): it is the last entry that serves that repository (T1, M3)", other.repo, ok, len(value))
	}
	if !strings.Contains(out, "acme/other") || !strings.Contains(out, "does not serve") {
		t.Errorf("the run does not name the repository the project entry does not serve and why: %q", out)
	}
}

// TestTheCopyDoesNotRecreateADeletedEqualEntry: an installation already
// converged — the project entry holds the key and no repository entry is left —
// is left exactly as it is. The copy that once re-created every repository entry
// on each update (F16) now writes none: the repositories are served by the
// project entry and no version of the bundle is added.
func TestTheCopyDoesNotRecreateADeletedEqualEntry(t *testing.T) {
	value := credsValue(t, "served")
	baseURL, auth := "https://openrouter.ai/api/v1", providerAuthBearer
	name, err := credsvc.ProjectProviderKey("openrouter")
	if err != nil {
		t.Fatal(err)
	}
	doc := []byte(copyEntryDoc(name, value, baseURL, auth, credsvc.ProviderKeySource{}))

	h := newEnumRig(t, projectProvidersYAML, doc)
	h.sm.Seed(copyContainerID("openrouter-key"), nil, []byte(value))

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the convergence over an already-converged bundle failed: %v", err)
	}
	assertNoValue(t, out, value)
	if oc.Changed {
		t.Errorf("the convergence moved an already-converged bundle: %+v", oc)
	}
	if n := h.adds(); n != 0 {
		t.Errorf("the convergence added %d version(s) over an already-converged bundle, want none: a repeat update changes nothing (F16)", n)
	}
	for _, slug := range []string{mustSlug("github", "acme/app"), mustSlug("bitbucket", "acme/other")} {
		entry, err := credsvc.RepoCredentialKey(slug, "openrouter")
		if err != nil {
			t.Fatal(err)
		}
		if _, found := repoEntryValue(t, h.sm, h.bundle, entry); found {
			t.Errorf("the convergence re-created the repository entry %s the project entry already serves (F16): the deleted equal entry must not come back", entry)
		}
	}
}

// TestARepeatUpdateChangesNothing: two updates over the same installation leave
// the same document. The first converges the per-repository entries into the
// project entry; the second finds the project entry already there and adds no
// version at all (F16).
func TestARepeatUpdateChangesNothing(t *testing.T) {
	value := credsValue(t, "shared")
	appSlug, otherSlug := mustSlug("github", "acme/app"), mustSlug("bitbucket", "acme/other")
	appEntry, err := credsvc.RepoCredentialKey(appSlug, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	otherEntry, err := credsvc.RepoCredentialKey(otherSlug, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	baseURL, auth := "https://openrouter.ai/api/v1", providerAuthBearer
	doc := []byte(copyEntryDoc(appEntry, value, baseURL, auth, credsvc.ProviderKeySource{}) +
		copyEntryDoc(otherEntry, value, baseURL, auth, credsvc.ProviderKeySource{}))

	h := newEnumRig(t, projectProvidersYAML, doc)
	h.sm.Seed(copyContainerID("openrouter-key"), nil, []byte(value))

	if _, _, err := h.apply(t); err != nil {
		t.Fatalf("the first convergence failed: %v", err)
	}
	first := h.adds()
	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the second convergence failed: %v", err)
	}
	assertNoValue(t, out, value)
	if oc.Changed {
		t.Errorf("the second update moved the bundle: %+v", oc)
	}
	if second := h.adds() - first; second != 0 {
		t.Errorf("the second update added %d version(s), want none: a repeat update changes nothing (F16)", second)
	}
}

// TestUpdateWritesTheMostCommonValueAndNamesTheOverrides: no project-wide
// container holds the key, and the per-repository entries disagree — two hold
// one value and one holds another. The run writes the value MOST entries hold as
// the project entry, collapses the two that are equal to it, keeps the differing
// one as an override and names it in one line, and prints no value (D3676, F17).
func TestUpdateWritesTheMostCommonValueAndNamesTheOverrides(t *testing.T) {
	common, odd := credsValue(t, "common"), credsValue(t, "odd")
	pairs := []keyCopy{providerPairFor(t, "acme/one"), providerPairFor(t, "acme/two"), providerPairFor(t, "acme/three")}
	doc := []byte(entryDocFor(pairs[0], common) + entryDocFor(pairs[1], common) + entryDocFor(pairs[2], odd))

	h := newProviderRig(t, doc, pairs...)

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the convergence with no project container failed: %v", err)
	}
	assertNoValue(t, out, common, odd)
	if !oc.Changed {
		t.Fatalf("the convergence wrote the project entry from the majority value and reports no change: %+v", oc)
	}
	if got, ok := projectProviderValue(t, h.sm, h.bundle, "openrouter"); !ok || got != common {
		t.Errorf("the project entry does not hold the value most entries hold (found=%v, %d bytes, want %d): the majority decides the project value where no container holds it (D3676, F17)", ok, len(got), len(common))
	}
	for _, pair := range pairs[:2] {
		if _, found := repoEntryValue(t, h.sm, h.bundle, pair.entry); found {
			t.Errorf("the entry for %s survives: it holds the majority value and is collapsed into the project entry", pair.repo)
		}
	}
	if got, ok := repoEntryValue(t, h.sm, h.bundle, pairs[2].entry); !ok || got != odd {
		t.Errorf("the differing entry for %s was not kept (found=%v, want %d bytes): a minority repository keeps its own key, which the reader prefers (F17)", pairs[2].repo, ok, len(odd))
	}
	if !strings.Contains(out, "acme/three") || !strings.Contains(out, "differs") {
		t.Errorf("the run does not name the repository whose own key it keeps: %q", out)
	}
}

// TestATieWritesNothingAndNamesIt: the per-repository entries hold three
// different values, so no value is the majority and none can be written as the
// project entry. The run writes nothing, deletes nothing, and names the tie in
// one line (D3676, F17): the count never picks a key for a repository whose own
// differs.
func TestATieWritesNothingAndNamesIt(t *testing.T) {
	a, b, c := credsValue(t, "a"), credsValue(t, "b"), credsValue(t, "c")
	pairs := []keyCopy{providerPairFor(t, "acme/one"), providerPairFor(t, "acme/two"), providerPairFor(t, "acme/three")}
	doc := []byte(entryDocFor(pairs[0], a) + entryDocFor(pairs[1], b) + entryDocFor(pairs[2], c))

	h := newProviderRig(t, doc, pairs...)

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the convergence over a tie failed: %v", err)
	}
	assertNoValue(t, out, a, b, c)
	if oc.Changed {
		t.Errorf("the convergence moved the bundle over a tie: it may write no project entry and delete no entry (D3676): %+v", oc)
	}
	if n := h.adds(); n != 0 {
		t.Errorf("the convergence added %d version(s) over a tie, want none", n)
	}
	if _, ok := projectProviderValue(t, h.sm, h.bundle, "openrouter"); ok {
		t.Errorf("the convergence wrote a project entry over a tie: no value is the majority, so none may be chosen")
	}
	for i, pair := range pairs {
		want := []string{a, b, c}[i]
		if got, ok := repoEntryValue(t, h.sm, h.bundle, pair.entry); !ok || got != want {
			t.Errorf("the entry for %s was not left as it was (found=%v): a tie writes and deletes nothing", pair.repo, ok)
		}
	}
	if !strings.Contains(oc.Detail, "no majority") {
		t.Errorf("the run does not name the tie: %q", oc.Detail)
	}
}

// TestTheLastServingProofUsesTheCascadesPredicateForTheAnthropicHalf: the
// repository's own Anthropic key (…--anthropic-api-key--project) collapses into
// the project's anthropic-api-key where the values are equal AND the project
// entry reaches the repository, and is kept where it does not. The reach is the
// cascade's own predicate — ProjectSecretReaches, whose reader is
// ownKeyBeforeTheProjects — so a repository the project's key does not reach
// keeps the entry that serves it (D3673, T1, M3).
func TestTheLastServingProofUsesTheCascadesPredicateForTheAnthropicHalf(t *testing.T) {
	value := credsValue(t, "anthropic")
	appSlug, otherSlug := mustSlug("github", "acme/app"), mustSlug("bitbucket", "acme/other")
	appEntry, err := credsvc.RepoCredentialKey(appSlug, config.AnthropicKeyAccount)
	if err != nil {
		t.Fatal(err)
	}
	otherEntry, err := credsvc.RepoCredentialKey(otherSlug, config.AnthropicKeyAccount)
	if err != nil {
		t.Fatal(err)
	}
	// The project's key reaches acme/app alone: the project_secrets entry lists
	// it, so ProjectSecretReaches answers false for acme/other.
	extra := "project_secrets:\n  " + config.AnthropicSecret + ": { allow_data_to: [acme/app] }\n"
	doc := []byte(config.AnthropicSecret + ": " + value + "\n" +
		copyEntryDoc(appEntry, value, anthropicAPIURL, providerAuthXAPIKey, credsvc.ProviderKeySource{}) +
		copyEntryDoc(otherEntry, value, anthropicAPIURL, providerAuthXAPIKey, credsvc.ProviderKeySource{}))

	h := newEnumRigWith(t, projectProvidersYAML, extra, doc)

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the convergence over the Anthropic half failed: %v", err)
	}
	assertNoValue(t, out, value)
	if !oc.Changed {
		t.Fatalf("the convergence collapsed one equal Anthropic entry and reports no change: %+v", oc)
	}
	if _, found := repoEntryValue(t, h.sm, h.bundle, appEntry); found {
		t.Errorf("the Anthropic entry for acme/app survives: the project entry reaches it and the values are equal, so it is redundant (D3673)")
	}
	if got, ok := repoEntryValue(t, h.sm, h.bundle, otherEntry); !ok || got != value {
		t.Errorf("the Anthropic entry for acme/other was deleted (found=%v): the project's key does not reach it, so its own entry is the last one that serves it (ProjectSecretReaches, ownKeyBeforeTheProjects)", ok)
	}
	if held, ok := bundleOf(t, h.sm, h.bundle).Lookup(config.AnthropicSecret); !ok || held.Value() != value {
		t.Errorf("the project's anthropic-api-key was not left as it is: the convergence is not a second writer of the project's own entry")
	}
	if !strings.Contains(out, "does not reach") || !strings.Contains(out, "acme/other") {
		t.Errorf("the run does not name the repository the project's key does not reach and the predicate that says so: %q", out)
	}
}
