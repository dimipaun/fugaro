package credsvc

import (
	"errors"
	"strings"
)

// The project's provider key family: one entry per provider for the whole
// project, `provider-key--<provider>`, read by a run's repository where the
// repository holds no named entry of its own (D3670, D3671). It lives beside
// C1's per-repository family (RepoCredentialPrefix, R2, D3008), which a
// repository's own entry — a differing key — still uses as its override
// (D3672), and beside the existing single project key config.ProviderKeySecret
// (KindProvider, AK6b), which it never spells: `provider-key` with no provider
// half is that entry and this family always carries one.
//
// It is a family of its own rather than a reuse of KindProvider's one key for
// the reason U1 leaves open — whether the single project key can hold several
// providers is unverified — and because a document key has to say which
// provider the entry is for. The marker is the doubled dash, as it is for every
// family (RepoCredentialPrefix, config.ProviderKeyAccount): it puts every name
// of this family outside config.ClaudeAccountNameRE, so no entry of it can be
// spelled as an account's name and no account name is reserved for it.

// ProjectProviderPrefix is the family a project-wide provider credential is
// entered under: the prefix and the provider's name. It is deliberately not
// projectProviderReservedProvider's own spelling: `provider-key--` ends where
// the provider's name begins, so there is no ambiguity to split on — the name
// after the prefix is the whole provider (ProjectProviderByKey).
const ProjectProviderPrefix = "provider-key--"

// projectProviderReservedProvider is the one provider name this family refuses:
// "project", because ProjectProviderPrefix+"project" is config.ProviderKeyAccount,
// the account axis's spelling of the existing single project key
// (ProviderKeySecret). Building it would make this family's entry and that
// spelling one name, and one name meaning two credentials is what no family of
// the document may do (R5). It is a resolution of D3671's own name rule.
const projectProviderReservedProvider = "project"

// ProjectProviderKey is the bundle key the project's provider credential is
// entered under: ProjectProviderPrefix and the provider's own name — the same
// name a call's header carries (HeaderProvider) and ValidProviderName holds.
//
// It refuses the two names it cannot build from rather than building one out of
// them: a name ValidProviderName does not admit could not be a provider a run
// pins, and projectProviderReservedProvider is config.ProviderKeyAccount — the
// existing single project key — which this family must never spell. Neither
// refusal repeats the name it refused: a provider's name is a config name, but
// this file's refusals are read on the service side, where the package's own
// no-echo rule holds (wire.go's header), and a name that reached an error is a
// name that reached a log.
func ProjectProviderKey(provider string) (string, error) {
	if !ValidProviderName(provider) || provider == projectProviderReservedProvider {
		return "", errors.New("credsvc: a project provider entry needs a provider name of the shape the wire carries, and not the one name the existing project key already spells")
	}
	return ProjectProviderPrefix + provider, nil
}

// ProjectProviderByKey is ProjectProviderKey read backwards: the provider a
// member of the family holds, and whether the key is one of the family at all.
// It is what the bundle loader reads a document key with (CredentialKey extends
// it) and what the resolver builds the project half of a name with
// (ResolveProviderKey).
//
// The whole name after the prefix is the provider, and that is what makes the
// rule injective without a separator to split on: ProjectProviderKey builds
// exactly one name per provider, and the prefix is fixed, so no two providers
// share a name. A name the rule could not have built — a provider ValidProviderName
// does not admit, or the reserved projectProviderReservedProvider — answers
// false rather than a part.
func ProjectProviderByKey(key string) (provider string, ok bool) {
	provider, found := strings.CutPrefix(key, ProjectProviderPrefix)
	if !found || !ValidProviderName(provider) || provider == projectProviderReservedProvider {
		return "", false
	}
	return provider, true
}

// ResolveProviderKeyFunc is the resolver's signature: the entry a run's
// repository is served a provider's key with, the DOCUMENT KEY that entry is
// held under, and whether either exists.
//
// The document key travels beside the entry because the two arms answer
// different keys — a repository's own entry is `repo-credential--<slug>--<provider>`
// (RepoCredentialKey), the project's is `provider-key--<provider>`
// (ProjectProviderKey) — and what a caller speaks (an audit line, an answer's
// credential header, the offering's candidate name) is the document key, which
// carries which arm answered (R5). The signature mirrors ReadProviderKey's two
// answers — the entry, or none — with the name made explicit, because the
// accessor's own entry holds no document key and the resolver serves two keys.
type ResolveProviderKeyFunc func(b *Bundle, slug, provider string) (entry ProviderKeyEntry, key string, ok bool)

// ResolveProviderKey is the accessor the service reads a provider's key
// through, and it is C1's accessor widened by this family: it answers the
// repository's own named entry where the bundle holds one (ReadProviderKey,
// R2, D3008), else the project's entry where it holds one (D3670, D3671), else
// none.
//
// It is a variable for ReadProviderKey's own reason: the sides written against
// the resolver's signature — the offering, the route, the readers — run before
// the bundle is wired to it, and a test that wants the offering to see an entry
// swaps the answer for its own (withProviderKeys replaces ReadProviderKey,
// which the resolver's repository arm reads; a test may replace this assignment
// in its place). provider_wire_bundle.go is the one file that assigns it.
//
// Its argument is never nil, and it answers "neither entry" rather than
// dereferencing anything for a bundle that holds neither arm.
var ResolveProviderKey ResolveProviderKeyFunc

// resolveProviderKey is ResolveProviderKey read against a parsed bundle: the
// repository's own entry first — read through ReadProviderKey so a test's swap
// of that accessor keeps working — and the project's only where the repository
// holds none.
//
// The repository arm is tried for ANY credential name, because a repository's
// own Anthropic key (config.AnthropicKeyAccount, D3008) is a member of C1's
// family too; the project arm is guarded by ProjectProviderKey, which refuses
// that account spelling the way it refuses any name ValidProviderName does not
// admit — there is no project-wide Anthropic entry of this family, the
// project's Anthropic key being config.AnthropicSecret (KindModel), which the
// chain's own `anthropic` source reads (anthropicSource, R4).
func resolveProviderKey(b *Bundle, slug, provider string) (ProviderKeyEntry, string, bool) {
	if entry, ok := ReadProviderKey(b, slug, provider); ok {
		name, err := RepoCredentialKey(slug, provider)
		if err != nil {
			return ProviderKeyEntry{}, "", false
		}
		return entry, name, true
	}
	name, err := ProjectProviderKey(provider)
	if err != nil {
		return ProviderKeyEntry{}, "", false
	}
	e, ok := b.projectProvider(provider)
	if !ok {
		return ProviderKeyEntry{}, "", false
	}
	return ProviderKeyEntry{
		Slug:       slug,
		Credential: provider,
		BaseURL:    e.baseURL,
		Auth:       e.auth,
		Source:     e.source,
		value:      e.value,
	}, name, true
}
