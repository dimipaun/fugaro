package credsvc

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
)

// This file is PK1's half of the one-provider-key change: the project's provider
// entry family `provider-key--<provider>` (D3670, D3671), the loader that reads
// it, and the resolver (ResolveProviderKey) that serves a run's repository the
// repository's own entry where it holds one and the project's where it does not
// (D3672). The red step is the repository with no entry of its own, refused
// today and served the project's entry now, and the name rule beside it.
//
// The fixtures are the existing ones: a slug is task.Slug's own answer (slugFor)
// and a value is generated (fakeCred), so no test file holds a credential-shaped
// literal or a slug literal a real repository could have.

// projectEntryKeyFor is one member of the project family, for a provider named
// here, computed rather than written down so the test holds the naming rule to
// the tree's own.
func projectEntryKeyFor(t *testing.T, provider string) string {
	t.Helper()
	key, err := ProjectProviderKey(provider)
	if err != nil {
		t.Fatalf("ProjectProviderKey(%s) = %v; the test needs a member of the family to write into a document", provider, err)
	}
	return key
}

// projectEntryDoc is a project provider entry's document body, one field per
// line, in the shape providerValue reads: the credential and the two routing
// facts a call to that provider needs. It carries no copy marker: the project's
// entry is written for the project and copied out of no repository's container.
func projectEntryDoc(t *testing.T, key, value, baseURL, auth string) []byte {
	t.Helper()
	return repoEntryLines(t, key, "key: "+value, "base_url: "+baseURL, "auth: "+auth)
}

// TestAProjectEntryNameIsInjective is the name rule's own claim (D3671): the
// name is built from the provider alone, the provider is read back from it, and
// no two providers share a name — which is what lets one document hold one
// project entry per provider without a key meaning two credentials (R5).
func TestAProjectEntryNameIsInjective(t *testing.T) {
	// Every name the rule builds reads back to the provider it was built from,
	// and two providers never share one. A provider name may hold a doubled dash
	// (providerNameRE admits one), which is why the read-back takes the WHOLE
	// remainder after the prefix rather than splitting it: there is no separator
	// to place.
	providers := []string{"openrouter", "deepseek", "anthropic-api-key", "provider-key", "my--provider", strings.Repeat("p", 20)}
	seen := map[string]string{}
	for _, provider := range providers {
		name, err := ProjectProviderKey(provider)
		if err != nil {
			t.Errorf("ProjectProviderKey(%s): %v; this is a provider name the wire admits", provider, err)
			continue
		}
		if !strings.HasPrefix(name, ProjectProviderPrefix) {
			t.Errorf("ProjectProviderKey(%s) = %s, which is not of the family %s", provider, name, ProjectProviderPrefix)
		}
		if prev, dup := seen[name]; dup {
			t.Errorf("the name %s is built for both %s and %s; the family is injective or one entry serves another provider", name, prev, provider)
		}
		seen[name] = provider
		got, ok := ProjectProviderByKey(name)
		if !ok {
			t.Errorf("ProjectProviderByKey(%s) answered no member of the family; ProjectProviderKey just built it", name)
			continue
		}
		if got != provider {
			t.Errorf("ProjectProviderByKey(%s) = %s, want %s", name, got, provider)
		}
	}

	// The read-back refuses what the naming rule could not have built, whole and
	// with no part, so a name a document holds is a name this rule answers.
	for _, c := range []struct{ key, why string }{
		{ProjectProviderPrefix, "no provider at all"},
		{ProjectProviderPrefix + "OpenRouter", "a provider name the wire rule does not admit"},
		{ProjectProviderPrefix + "open_router", "a provider name the wire rule does not admit"},
		{ProjectProviderPrefix + "1openrouter", "a provider name the wire rule does not admit"},
		{ProjectProviderPrefix + strings.Repeat("p", 21), "a provider name longer than the rule admits"},
		{config.ProviderKeySecret, "the single project key, which is not this family"},
		{"repo-credential--acme-one-0123456789abcdef--openrouter", "another family's name"},
		{"credential-x-key", "another family's name"},
	} {
		provider, ok := ProjectProviderByKey(c.key)
		if ok {
			t.Errorf("ProjectProviderByKey(%s) = %s, true; %s, and the read answers no member of the family", c.key, provider, c.why)
		}
		if provider != "" {
			t.Errorf("ProjectProviderByKey(%s) refused with the provider %s; a refusal answers it empty", c.key, provider)
		}
	}

	// And what the rule refuses to build: the provider names it cannot carry.
	for _, c := range []struct{ provider, why string }{
		{"", "no provider at all"},
		{"OpenRouter", "a provider name the wire rule does not admit"},
		{"open_router", "a provider name the wire rule does not admit"},
		{strings.Repeat("p", 21), "a provider name longer than the rule admits"},
		{projectProviderReservedProvider, "the one provider name whose key is the existing project key (config.ProviderKeyAccount)"},
	} {
		name, err := ProjectProviderKey(c.provider)
		if err == nil {
			t.Errorf("ProjectProviderKey(%s) = %s; %s, and the name is refused rather than built", c.provider, name, c.why)
			continue
		}
		if strings.Contains(err.Error(), "credsvc:") == false {
			t.Errorf("the refusal for %s does not name the package it comes from: %v", c.why, err)
		}
	}

	// The reserved name is not a choice this file makes in a vacuum: it is
	// exactly the one spelling the family must not take, because it is the
	// existing single project key's own spelling (config.ProviderKeyAccount).
	if got, want := ProjectProviderPrefix+projectProviderReservedProvider, config.ProviderKeyAccount; got != want {
		t.Fatalf("the reserved provider makes %s, and the existing project key's spelling is %s; the two must be one string for the refusal to guard the collision it names", got, want)
	}
}

// TestAProjectEntryIsNeverAnAccountOrAnAnthropicKeyName is F33's and F5's guard
// read for the project family: no name it builds may be an account's name or a
// service-served key credential's name, and the one provider name that WOULD
// spell the existing project key is refused (D3671, review S3).
//
// The doubled dash is the family's marker, in the sense every family of the
// document uses one: config.ClaudeAccountNameRE refuses a doubled dash, so no
// name of this family can be spelled as an account's and no account name is
// reserved for it. And `credential-<name>-key` is read as a tier B Anthropic
// key (MC23), so a project entry entered under such a name would be served as
// the project's own key by a service that is already running.
func TestAProjectEntryIsNeverAnAccountOrAnAnthropicKeyName(t *testing.T) {
	// A provider legally NAMED after another credential is the case the marker
	// exists for: "anthropic-api-key" and "provider-key" are both provider names
	// the wire admits, and their project entries must not be read as the keys
	// those bare names spell.
	var names []string
	for _, provider := range []string{"openrouter", "anthropic-api-key", "provider-key", config.ProviderKeySecret, config.AnthropicSecret} {
		// config.AnthropicSecret is "anthropic-api-key" and is a valid provider
		// name; the point is that the entry built for it is a project entry and
		// never the paid key's own document key.
		name, err := ProjectProviderKey(provider)
		if err != nil {
			// A provider name the wire rule does not admit is not this test's
			// subject; it is refused by the name rule's own test.
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		t.Fatal("the test built no project entry name; it means to hold the family to the account and Anthropic keys")
	}
	for _, name := range names {
		if config.ClaudeAccountNameRE.MatchString(name) {
			t.Errorf("%s matches config.ClaudeAccountNameRE; the doubled dash is what keeps the family out of the account namespace", name)
		}
		if config.KeyCredentialSecret(name) {
			t.Errorf("%s is a service-served key credential's name; a project entry under it would be served as an Anthropic key by a service already running (F33)", name)
		}
		if got, ok := config.CredentialBySecret(name); ok {
			t.Errorf("CredentialBySecret(%s) = %s, true; a name of the project family is never a credential's derived secret name (F33)", name, got)
		}
		// The bundle's own reading: whatever kind the loader answers for these
		// names, it is never the model kind, which is the answer that would make
		// the entry a candidate the cascade can select.
		if answer, kind, _, ok := CredentialKey(name); !ok || kind != KindProviderProject || answer != name {
			t.Errorf("CredentialKey(%s) = %q, %q, %v; want the project family's own kind and the document key as its name", name, answer, kind, ok)
		}
		// And the family never spells an account's key either: an account name
		// cannot carry the doubled dash, so its document key cannot be this.
		if strings.HasPrefix(name, config.ClaudeOAuthTokenPrefix) {
			t.Errorf("%s starts like the account family; the marker is what keeps the two apart", name)
		}
	}

	// The provider named "project": its key would be config.ProviderKeyAccount,
	// the existing single project key (ProviderKeySecret), so the rule refuses
	// it rather than making one name mean two credentials (D3671, review S3).
	if _, err := ProjectProviderKey(projectProviderReservedProvider); err == nil {
		t.Errorf("ProjectProviderKey(%q) built a name; it is config.ProviderKeyAccount, the existing project key, and the two would be one entry", projectProviderReservedProvider)
	}
	if _, ok := ProjectProviderByKey(config.ProviderKeyAccount); ok {
		t.Errorf("ProjectProviderByKey(%s) read the existing project key's own spelling as a member of the family", config.ProviderKeyAccount)
	}
	// The existing project key itself is read as it always was and not as this
	// family: the loader's table must not have moved.
	if kind, tier, _ := kindOf(t, config.ProviderKeySecret); kind != KindProvider || tier != creds.TierC {
		t.Errorf("CredentialKey(%s) = %q, %q; want the single project key's own kind and tier", config.ProviderKeySecret, kind, tier)
	}
}

// TestAProjectEntryIsRefusedTwiceForOneProvider: the family's duplicate guard.
// One document holds one project entry per provider (D3671), so a second key for
// the same provider is refused whole as an unknown key — the same shape every
// other family's duplicate is refused in (KindProvider, the named family). The
// refusal names no value.
func TestAProjectEntryIsRefusedTwiceForOneProvider(t *testing.T) {
	key := projectEntryKeyFor(t, "openrouter")
	doc := append([]byte{}, projectEntryDoc(t, key, fakeCred(t, "one"), testProviderBase, providerAuthBearer)...)
	doc = append(doc, projectEntryDoc(t, key, fakeCred(t, "two"), testProviderBase, providerAuthXAPIKey)...)
	_, err := ParseBundle(doc)
	if !errors.Is(err, ErrBundleUnknownKey) {
		t.Fatalf("ParseBundle of one provider's project entry twice = %v, want ErrBundleUnknownKey: a document holds one project entry per provider", err)
	}
	if strings.Contains(err.Error(), key) == false && !strings.Contains(err.Error(), "provider-key") {
		// The refusal names the entry it refused; it is a document key and not
		// a credential, so it is what a refusal may carry.
		t.Errorf("the duplicate refusal does not name the key: %v", err)
	}
}

// TestTheProjectEntryServesARepositoryWithNoEntry is the plan's red step: a
// repository the bundle holds no named entry for is refused by C1's accessor
// today, and the resolver serves it the project's entry instead (D3670, D3671).
func TestTheProjectEntryServesARepositoryWithNoEntry(t *testing.T) {
	slug := slugFor(t, "github", "acme/one")
	key := projectEntryKeyFor(t, "openrouter")
	value := fakeCred(t, "project-openrouter")
	b, err := ParseBundle(projectEntryDoc(t, key, value, testProviderBase, providerAuthBearer))
	if err != nil {
		t.Fatalf("ParseBundle of a document holding one project entry: %v; this family loads or the change cannot converge", err)
	}

	// The accessor's own answer is unchanged: the repository holds no named entry
	// (the red step), and C1's accessor reads only that family.
	if entry, ok := ReadProviderKey(b, slug, "openrouter"); ok {
		t.Errorf("ReadProviderKey answered %+v for a repository with no named entry of its own; the accessor reads the repository family alone", entry)
	}

	// The resolver serves the project's entry, with its value and its two routing
	// facts, and names it under the project family's document key.
	entry, name, ok := ResolveProviderKey(b, slug, "openrouter")
	if !ok {
		t.Fatalf("ResolveProviderKey answered neither entry for a repository the project entry serves (D3670)")
	}
	if name != key {
		t.Errorf("the resolver answered under %s, want the project family's key %s", name, key)
	}
	if entry.Value() != value {
		t.Errorf("the resolver served a value the document does not hold for the project entry")
	}
	if entry.BaseURL != testProviderBase || entry.Auth != providerAuthBearer {
		t.Errorf("the resolver's entry carries base URL %q and auth %q, want the project entry's own", entry.BaseURL, entry.Auth)
	}
	if entry.Slug != slug {
		t.Errorf("the resolver's entry names repository %q, want the served repository %q", entry.Slug, slug)
	}
	// Nothing renders the value: the entry is what a caller logs.
	for _, s := range []string{entry.String(), entry.GoString()} {
		if strings.Contains(s, value) {
			t.Errorf("the entry renders its credential: %q", s)
		}
	}

	// And the offering sees it: ownNamedEntry reads through the resolver, so a
	// repository with no named entry is still offered the provider credential at
	// the reserved third-party tier (D3670).
	c, ok := ownNamedEntry(b, slug, "openrouter", creds.TierC)
	if !ok {
		t.Fatalf("the offering holds no provider credential for a repository the project entry serves")
	}
	if c.Name != key || c.Tier != creds.TierC {
		t.Errorf("the offered credential is %+v, want %s at tier C", c, key)
	}
	// And the offered candidate RESOLVES: entryFor answers the project entry the
	// candidate names, which is what a selected call attaches its value from
	// (D143). Without that last hop the offering would offer a credential the
	// route refuses as "not in the bundle".
	e, ok := entryFor(b, c)
	if !ok {
		t.Fatalf("entryFor(%+v) answered no entry; the project entry the offering holds must resolve to a value", c)
	}
	if e.Value() != value {
		t.Errorf("entryFor answered a value the project entry does not hold")
	}
}

// TestTheProjectEntryIsForwardedToItsOwnProvider is the hop the offering's red
// step stops short of: a project entry the offering selects for a repository
// with none of its own must be forwarded as a PROVIDER call — to the entry's own
// base URL, under the auth shape the entry names, with the entry's own value on
// it — and never to Anthropic's endpoint.
//
// The offering (ownNamedEntry → entryFor) hands the forwarder an entry of
// KindProviderProject, so providerServed must admit that kind in both
// destination and send: without it the provider's key is sent to
// api.anthropic.com as x-api-key and the call fails at the provider it named
// (D3670, D1418). The auth shape is read off the request the provider really
// saw; the fake is where the provider's endpoint is in a hermetic test, since
// the entry's base URL IS its address (Convention 9).
func TestTheProjectEntryIsForwardedToItsOwnProvider(t *testing.T) {
	for _, tc := range []struct{ auth, header, absent string }{
		{providerAuthBearer, "Authorization", "x-api-key"},
		{providerAuthXAPIKey, "x-api-key", "Authorization"},
	} {
		t.Run(tc.auth, func(t *testing.T) {
			up, upSrv := anthropicfake.New(t, anthropicfake.MessageOK(testModel, testUsage))
			base, err := url.Parse(upSrv.URL)
			if err != nil {
				t.Fatalf("the fake's URL is not a URL: %v", err)
			}
			slug := slugFor(t, "github", "acme/one")
			key := projectEntryKeyFor(t, "openrouter")
			value := fakeCred(t, "project-openrouter")
			b, err := ParseBundle(projectEntryDoc(t, key, value, upSrv.URL+"/api", tc.auth))
			if err != nil {
				t.Fatalf("ParseBundle of one project entry: %v", err)
			}

			// The offering's own path: the repository holds no entry, is offered
			// the project's at tier C, and the offered candidate resolves to it.
			c, ok := ownNamedEntry(b, slug, "openrouter", creds.TierC)
			if !ok {
				t.Fatal("the offering holds no project entry for a repository with none of its own (D3670)")
			}
			e, ok := entryFor(b, c)
			if !ok {
				t.Fatal("entryFor answered no entry for the project candidate; a selected call attaches nothing")
			}
			if e.Kind != KindProviderProject {
				t.Fatalf("the offered entry is %q, want the project family %q", e.Kind, KindProviderProject)
			}

			// Where it goes: the entry's own base URL, not Anthropic's.
			cl := providerCall(t, MessagesPath)
			dest, err := (&Server{}).destination(cl, e)
			if err != nil {
				t.Fatalf("destination: %v", err)
			}
			if want := upSrv.URL + "/api" + MessagesPath; dest != want {
				t.Errorf("the project entry's call goes to %q, want the entry's own base %q", dest, want)
			}
			if anthropic := gateway.AnthropicBase(gateway.Upstream{}); strings.HasPrefix(dest, anthropic) {
				t.Errorf("the project entry's call goes to Anthropic's own endpoint (%q); its key is the provider's", anthropic)
			}

			// And how it is sent: the entry's own value under the auth shape it
			// names, on the request the provider really saw.
			s := newSvcWith(t, func(_ *svc, cfg *Config) {
				cfg.Client = &http.Client{Transport: hostRewriter{base: base, rt: http.DefaultTransport}}
			})
			ans, err := s.server.send(context.Background(), cl, e)
			if err != nil {
				t.Fatalf("the project entry's call was not sent: %v", err)
			}
			defer ans.resp.Body.Close()
			if ans.resp.StatusCode != http.StatusOK {
				t.Fatalf("the provider answered %d, want the fake's 200", ans.resp.StatusCode)
			}
			if n := up.Count(); n != 1 {
				t.Fatalf("the provider saw %d requests, want 1", n)
			}
			req := up.Seen()[0]
			want := value
			if tc.auth == providerAuthBearer {
				want = "Bearer " + value
			}
			if got := req.Header.Get(tc.header); got != want {
				t.Errorf("the call carried %s = %q, want the project entry's value under the shape it names", tc.header, got)
			}
			if got := req.Header.Get(tc.absent); got != "" {
				t.Errorf("the call also carried %s = %q: one key, one header", tc.absent, got)
			}
			if got := req.URL.Path; got != "/api"+MessagesPath {
				t.Errorf("the provider was called at %q, want the entry's own prefix and the served path", got)
			}
		})
	}
}

// TestARepositoryEntryOverridesTheProjectEntry is D3672: the repository's own
// entry is the override the resolver prefers, and a repository without one falls
// back to the project's — so a repository whose key differs keeps spending its
// own, and a repository with no entry spends the project's.
func TestARepositoryEntryOverridesTheProjectEntry(t *testing.T) {
	mine := slugFor(t, "github", "acme/one")
	theirs := slugFor(t, "github", "acme/two")
	projectKey := projectEntryKeyFor(t, "openrouter")
	repoKey := repoEntryKeyFor(t, "github", "acme/one", "openrouter")
	projectValue := fakeCred(t, "project-openrouter")
	repoValue := fakeCred(t, "one-openrouter")
	doc := append([]byte{}, projectEntryDoc(t, projectKey, projectValue, testProviderBase, providerAuthBearer)...)
	doc = append(doc, repoEntryDoc(t, repoKey, repoValue, testProviderBase, providerAuthXAPIKey)...)
	b, err := ParseBundle(doc)
	if err != nil {
		t.Fatalf("ParseBundle of a document holding both arms: %v", err)
	}

	entry, name, ok := ResolveProviderKey(b, mine, "openrouter")
	if !ok {
		t.Fatalf("the resolver answered neither entry for a repository that holds its own")
	}
	if name != repoKey {
		t.Errorf("the resolver preferred the key %s, want the repository's own %s (D3672)", name, repoKey)
	}
	if entry.Value() != repoValue || entry.Auth != providerAuthXAPIKey {
		t.Errorf("the resolver served the project's entry for a repository that holds its own: %+v", entry)
	}

	// A repository with no entry of its own is served the project's.
	entry, name, ok = ResolveProviderKey(b, theirs, "openrouter")
	if !ok || name != projectKey || entry.Value() != projectValue {
		t.Errorf("a repository with no entry of its own resolved to %s, %v; want the project entry %s (D3672)", name, ok, projectKey)
	}
}

// TestNeitherEntryIsProviderNotServed is F14(5) read on the resolver: the
// refusal `provider_not_served` means NEITHER a repository entry nor a project
// entry exists, which is the answer that serves nobody.
func TestNeitherEntryIsProviderNotServed(t *testing.T) {
	slug := slugFor(t, "github", "acme/one")
	// The project holds an entry for one provider and none for another.
	b, err := ParseBundle(projectEntryDoc(t, projectEntryKeyFor(t, "openrouter"), fakeCred(t, "project-openrouter"), testProviderBase, providerAuthBearer))
	if err != nil {
		t.Fatalf("ParseBundle: %v", err)
	}
	for _, tc := range []struct{ what, provider string }{
		{"a provider neither the repository nor the project holds", "deepseek"},
		{"a provider name the family's rule refuses", "open_router"},
		{"the reserved provider name", projectProviderReservedProvider},
	} {
		entry, name, ok := ResolveProviderKey(b, slug, tc.provider)
		if ok {
			t.Errorf("ResolveProviderKey(%s, %s) = %s under %s; %s, and the answer is neither entry", slug, tc.provider, entry.Value(), name, tc.what)
		}
		if name != "" || entry.Value() != "" || entry.BaseURL != "" || entry.Auth != "" {
			t.Errorf("a refusal answered a partly filled entry: %+v under %q", entry, name)
		}
	}
	// The single project key (config.ProviderKeySecret) is not this family and
	// does not serve a provider: a document holding it answers neither entry for
	// a routed provider call.
	single, err := ParseBundle(providerKeyDoc(t, testProviderBase, providerAuthBearer))
	if err != nil {
		t.Fatalf("ParseBundle of the single project key: %v", err)
	}
	if _, name, ok := ResolveProviderKey(single, slug, "openrouter"); ok {
		t.Errorf("the single project key resolved a provider call under %s; it is KindProvider and not this family (AK6b)", name)
	}
}

// TestAWorstCaseBundleStillFits is the size guard for the family that replaces
// D3008's one-entry-per-repository shape where a key is shared: the project's
// entries are per provider and carry no slug and no copy marker, so a document
// at the loader's count bound, every entry a project entry at the family's
// longest name and a real key's size, still fits the document's own byte bound.
func TestAWorstCaseBundleStillFits(t *testing.T) {
	const (
		apiKeyBytes = 512
		baseURL     = "https://api.openrouter.ai/api/v1"
	)
	// MaxBundleCredentials project entries, one per distinct provider name. A
	// provider name may be up to 20 bytes (ValidProviderName), and the family's
	// whole key is the prefix and it.
	var doc strings.Builder
	value := strings.Repeat("k", apiKeyBytes)
	for i := 0; i < MaxBundleCredentials; i++ {
		// A distinct provider name of the family's longest shape: 20 bytes, the
		// last two carrying the count in base 26.
		provider := strings.Repeat("p", 18) + string(rune('a'+i/26)) + string(rune('a'+i%26))
		key, err := ProjectProviderKey(provider)
		if err != nil {
			t.Fatalf("ProjectProviderKey(%s): %v", provider, err)
		}
		doc.Write(projectEntryDoc(t, key, value, baseURL, providerAuthBearer))
	}
	raw := []byte(doc.String())
	b, err := ParseBundle(raw)
	if err != nil {
		t.Fatalf("the worst case is refused: %v; the project family must fit the document's own bounds", err)
	}
	if got := b.Len(); got != MaxBundleCredentials {
		t.Fatalf("the worst case holds %d entries, want %d", got, MaxBundleCredentials)
	}
	if len(raw) >= MaxBundleBytes {
		t.Errorf("the worst case is %d bytes and the bundle's own bound is %d; a document at the count bound would be refused", len(raw), MaxBundleBytes)
	}
	if len(raw) >= 56<<10 {
		t.Errorf("the worst case is %d bytes, want well under the %d the bundle and the container both allow: a project entry has grown past what a provider key's facts are", len(raw), MaxBundleBytes)
	}
	// A tie would make the count-bound document hold one entry per distinct
	// provider; the loop's names are distinct, which is what the injective rule
	// guarantees and what keeps the count honest.
	t.Logf("worst case: %d project entries in %d bytes of the %d a secret version holds (%.0f%%)", b.Len(), len(raw), MaxBundleBytes, 100*float64(len(raw))/float64(MaxBundleBytes))
}
