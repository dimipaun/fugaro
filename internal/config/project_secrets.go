package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// ProjectSecret is one entry of the local config's project_secrets block:
// the owner's decision to store a reserved secret's value once per project
// and mount it from every repository the entry allow-lists (design
// docs/project-secrets/spec.md §3). It is the same shape as
// ClaudeAccount, and like it, operator-only local config: never
// fugaro.yaml, never the project layer, never published.
//
// Unlike a provider's allow_data_to (§3a, the owner's final ruling), a
// written empty list here means "shared with nobody", unchanged. For
// bitbucket-token alone an absent list, "*" and "*/*" mean every repository
// (D3911). Other entries may carry "*" inside a segment (myworkspace/*,
// myworkspace/api-*) but never a bare "*" and never a wildcard owner: see
// invalidAllowDataToEntry.
type ProjectSecret struct {
	// AllowDataTo are the repositories (owner/name) whose runs may mount
	// this project secret; a written empty list means none, and for
	// bitbucket-token an absent one means every repository. An entry may use "*" inside a
	// segment, never across "/".
	AllowDataTo []string `yaml:"allow_data_to,omitempty" json:"allow_data_to,omitempty"`
	// Proxy is the Bitbucket token's per-installation switch (D493): true when
	// the credentials service forwards that token for the repositories
	// allow_data_to names instead of mounting it on their jobs, so the jobs
	// themselves never hold it (G3, G9). It is accepted on
	// project_secrets.bitbucket-token alone — every other reserved name is
	// mounted and nothing forwards it — and it is deliberately not a
	// per-repository decision: whether the installation runs a proxy is one
	// choice for the whole installation, and the per-repository half is
	// allow_data_to, published as the policy node's bitbucket_token.allow_repos.
	//
	// The field is TRI-STATE (S6's fix, 2026-11-18): an entry that says nothing
	// about the switch and one that writes `proxy: false` are two different
	// states, and the difference is `fugaro update`'s own decision —
	// bitbucketProxyFlip turns the switch on for the first and never lifts the
	// second, so an operator who wrote the hold keeps it (owner ruling
	// 2026-11-18). The off state `fugaro secrets set bitbucket-token
	// --proxy=false` writes is still the key's absence (secretsPolicyValue), so
	// a written false is a hand edit and the hold it spells.
	Proxy *bool `yaml:"proxy,omitempty" json:"proxy,omitempty"`
}

// Proxying reports whether this entry's switch is on. Every reader of the
// switch asks this rather than the field: a written hold is not "on".
func (p ProjectSecret) Proxying() bool { return p.Proxy != nil && *p.Proxy }

// ProxyStated reports whether the entry states the switch at all, which is
// what tells a hold the operator wrote from an entry that says nothing about
// it — the two states `fugaro update` treats differently.
func (p ProjectSecret) ProxyStated() bool { return p.Proxy != nil }

// ProxyFlag is one of the two STATED states of Proxy, for an entry built in
// Go rather than read from a file: true is the switch on, the state the
// Bitbucket proxy flip writes, and false is the hold — the state only a hand
// written `proxy: false` has. The unstated state has no expression here
// because it is the field left alone, a nil. It exists so no call site spells
// the pointer itself, and so a `&true`-shaped literal never stands for a
// setting this tree talks about by name.
func ProxyFlag(on bool) *bool { return &on }

// AllowsData reports whether repo (owner/name) may mount p. Case-folded,
// like ModelProvider.AllowsData and ClaudeAccount.AllowsData, and — unlike
// those two — an entry may use "*" inside a segment, which is how one entry
// serves a whole workspace or a family of repositories (owner ruling,
// 2026-10-27, Bitbucket design D464).
//
// A wildcard means every CURRENT AND FUTURE repository it matches: the list
// is the only gate, and onboarding a repository that matches an entry mounts
// the project copy on it with nothing else to do (SECURITY.md). An entry
// whose owner segment is a wildcard, and the bare "*", admit nothing here
// rather than everything: ValidateProjectSecrets refuses both, and a config
// that reached this function without validation mounts nothing.
func (p ProjectSecret) AllowsData(repo string) bool {
	return slices.ContainsFunc(p.AllowDataTo, func(r string) bool { return matchRepoPattern(r, repo) })
}

// matchRepoPattern reports whether one allow_data_to entry admits repo
// (owner/name): segment against segment, case-folded, with config.MatchSegment
// as the segment matcher, so a "*" never crosses "/". A pattern with a
// different number of segments than the repository admits nothing, which is
// why "myworkspace/*" does not admit the nested path "myworkspace/a/b".
//
// The owner segment must be literal, and that is checked here as well as in
// ValidateProjectSecrets: a pattern like "*/*" would otherwise admit every
// repository of every workspace, the one widening this list is never meant to
// make, and a config file is not always one that has been validated.
func matchRepoPattern(pattern, repo string) bool {
	if pattern == "" || repo == "" {
		return false
	}
	ps, cs := strings.Split(strings.ToLower(pattern), "/"), strings.Split(strings.ToLower(repo), "/")
	if len(ps) != len(cs) {
		return false
	}
	if strings.Contains(ps[0], "*") {
		return false
	}
	for i := range ps {
		// An empty segment names nothing on either side, and "*" matches the
		// empty string: without this, "myworkspace/*" would admit the
		// half-spelled "myworkspace/", which no exact entry ever did.
		if ps[i] == "" || cs[i] == "" {
			return false
		}
		if !MatchSegment(ps[i], cs[i]) {
			return false
		}
	}
	return true
}

// AllowedForProjectSecret reports whether the project_secrets block lists
// repo for name. A name with no entry is never allowed.
func AllowedForProjectSecret(secrets map[string]ProjectSecret, name, repo string) bool {
	p, ok := secrets[name]
	return ok && p.AllowsData(repo)
}

// ProjectSecretReaches reports whether repo may use the project-wide copy of a
// reserved secret at all: name's own entry decides where the file carries one
// ("absent or empty means nobody" stays true of a list someone wrote), and
// where it carries none, D2's sweep applies to a name that is in project scope
// by default, which is every repository.
//
// It is the eligibility half of infra.ProjectSecretCandidate's answer — the
// two legs that do not need an InstallationSpec — spelled once here so a
// second reader gives the same answer the deployer does. That reader is
// projectpolicy.DeriveAccounts, which decides which repositories the project's
// own Anthropic API key may serve on the review path
// (config.AnthropicKeyAccount): the key rides no mount there (the review-only
// variant mounts nothing, O1), so the deployer's own gate is never consulted
// for it, and a policy list that admitted a repository this function refuses
// would be a reach the operator's key entry does not give.
//
// The project's provider key (ProviderKeySecret) is the second name answered
// here that no project_secrets entry can carry: it is deliberately not in
// ReservedSecrets (ProviderKeySecret's comment) and `fugaro secrets set`
// refuses it, so the block above can never list it and ProjectScopeByDefault's
// own answer would be no — for a credential that is in fact the service's own,
// held once for the project, and reaches every repository it is asked about.
// The reach of that value's policy list is therefore the profiles that name it
// and their own allow_repos, which is the whole of its bound
// (projectpolicy.DeriveAccounts).
func ProjectSecretReaches(secrets map[string]ProjectSecret, name, repo string) bool {
	if name == ProviderKeySecret {
		return true
	}
	if _, listed := secrets[name]; listed {
		return AllowedForProjectSecret(secrets, name, repo)
	}
	return ProjectScopeByDefault(name)
}

// ProjectScopeByDefault reports whether name is one of the reserved secrets
// D2 swept into project scope (plan Task 2.1 step 2, design
// docs/project-centric/spec.md §6.3): the names the platform itself mounts,
// so its own rules already decide who may read them. Two of the four are not
// swept in.
//
// The bare claude-oauth-token is the default Claude account's own token,
// refused by name (claudeOAuthAccountRefusal in the CLI) until phase 5
// replaces it, and only a project_secrets entry reaches it today; the whole
// Claude OAuth namespace stays person-owned (design project-centric §7). A
// *named* account's derived secret is not in ReservedSecrets at all; its
// account's own allow_data_to stays its rule, as it already is on main (plan
// Task 2.1 step 2, finding 12).
//
// bitbucket-token is the one name of that kind, and it is never swept in
// (PerRepositorySecret, the owner's ruling of 2026-10-15); an operator who
// holds one workspace or project access token still stores it project-wide by
// hand through an explicit project_secrets entry, which is the whole point of
// the entry (D461/D464, 2026-10-27).
//
// This is the shape question only -- whose project copy Fugaro may speak
// about -- never the eligibility question. Every site that decides project
// scope (infra.ProjectSecretCandidate, the CLI's write path, the CLI's
// listing) asks this one function, so D2 cannot hold at one and not the
// others.
func ProjectScopeByDefault(name string) bool {
	if _, reserved := ReservedSecrets[name]; !reserved {
		return false
	}
	if PerRepositorySecret(name) {
		return false
	}
	return name != ClaudeAccountSecret(DefaultClaudeAccount) && !strings.HasPrefix(name, ClaudeOAuthTokenPrefix)
}

// PerRepositorySecret reports whether name is a reserved secret whose value
// belongs to one repository and can serve no other, so D2's project-scope
// default never applies to it: `fugaro secrets set` and init's secrets stage
// store it in the repository's own copy, and every repository is asked for its
// own value.
//
// Bitbucket is the one such name (BitbucketSecret). Its credential is normally
// a *repository* access token, issued for one repository by design
// (docs/git-providers.md), and the owner ruled on 2026-10-15 that such a token
// cannot be scoped project-wide: Bitbucket stays per-repository by default.
// The name is still the one an operator may store project-wide by hand, when
// they hold one workspace or project access token instead and allow-list the
// repositories it serves (owner ruling, 2026-10-27, Bitbucket design
// D461/D464): that entry, not this default, is what decides it.
// Sweeping the name into project scope unconditionally -- which is what D2 did
// before that ruling -- made the first repository's token answer for every
// other one: fugaro update read the name as covered by the project's copy and
// never prompted for the next repository, whose runs then authenticated with
// another repository's write token and failed.
//
// The GitHub App key is deliberately not here: one App serves a team's
// repositories and is meant to be shared, and SECURITY.md tells an owner who
// needs them separated to use one App per repository. The Anthropic key is the
// project's, not a repository's, in every case.
func PerRepositorySecret(name string) bool { return name == BitbucketSecret }

// ValidateProjectSecrets reports every rule the local config's
// project_secrets block breaks, the same shape as ValidateClaudeAccounts.
// The only key rule is membership in ReservedSecrets (P1): a provider's
// .Secret can never be one of those (ValidateModelProviders refuses it
// unconditionally) and no named claude account's derived secret has that
// shape either, so no collision check against providers/claude_accounts is
// needed -- and one built on ClaudeAccountBySecret would wrongly refuse the
// bare claude-oauth-token, the default account's own name, which this
// block is meant to accept.
func ValidateProjectSecrets(secrets map[string]ProjectSecret) []Problem {
	var ps []Problem
	for _, name := range sortedKeys(secrets) {
		at := "project_secrets." + pluginwire.Printable(name)
		if _, reserved := ReservedSecrets[name]; !reserved {
			ps = append(ps, Problem{Path: at, Message: fmt.Sprintf("%q is not a secret Fugaro stores project-wide: only %s", pluginwire.Printable(name), reservedSecretList())})
		}
		for _, r := range secrets[name].AllowDataTo {
			// D3911: the service serves the token within its coverage, so the
			// every-repository spellings are the default, not a widening.
			if name == BitbucketSecret && (r == "*" || r == "*/*") {
				continue
			}
			if msg := invalidAllowDataToEntry(r); msg != "" {
				ps = append(ps, Problem{Path: at + ".allow_data_to", Message: msg})
			}
		}
		// proxy is the Bitbucket token's switch and nothing else's (D493): it
		// is what the credentials service reads to decide whether to forward
		// that one token, and no other reserved name is forwarded at all. A
		// proxy written on another entry would be a setting nothing reads,
		// which is the failure mode this block's checks exist to prevent — an
		// operator who wrote it believes their installation is proxied.
		if secrets[name].Proxying() && name != BitbucketSecret {
			ps = append(ps, Problem{Path: at + ".proxy", Message: fmt.Sprintf("%s is the Bitbucket token's switch: only project_secrets.%s may set proxy, because the credentials service forwards that token alone — every other reserved name is mounted on the job that needs it (D493)", pluginwire.Printable("proxy"), BitbucketSecret)})
		}
	}
	return ps
}

const (
	// maxAllowDataToStars is the most wildcards one allow_data_to entry may
	// carry. A pattern with more is a typo rather than an intent, and the
	// entry is what decides which repositories mount a project secret.
	maxAllowDataToStars = 2
	// allowDataToOwnerWildcard and allowDataToBareStar are the two sentences
	// the refusals below share, kept as constants so the reason is worded
	// once: an entry that admits every workspace is the widening this list
	// must never make, whichever spelling reaches it.
	allowDataToOwnerWildcard = "the owner segment must be literal: a wildcard owner would mount this value in every workspace, so name the workspace"
	allowDataToBareStar      = `"*" is not accepted: name the repositories this value reaches, or a whole workspace's with "myworkspace/*"`
)

// invalidAllowDataToEntry returns "" when r is a usable
// project_secrets.<name>.allow_data_to entry, else the sentence saying why
// not. An entry names a repository as owner/name and may use "*" inside a
// segment — "myworkspace/*", "myworkspace/api-*" — which is how one entry
// serves a whole workspace or a family of repositories (owner ruling,
// 2026-10-27, Bitbucket design D464).
//
// It is deliberately NARROWER than the published policy's allow_repos, which
// this shares its segment matcher with (projectpolicy.ValidPattern/MatchRepo):
// that list admits a bare "*", admits "*/acme/*", and bounds a pattern by
// character length. This one is a list of repositories a single credential
// reaches, so:
//
//   - the owner segment must be literal, which refuses "*/*" and "*/api" and,
//     with them, the bare "*" — a wildcard owner is every workspace, and the
//     value in question is one owner's credential;
//   - at most two "*" per entry, one per segment at most in practice;
//   - the entry still names exactly two segments, so "myworkspace/a/b" is not
//     an entry at all. A repository path may nest in a task slug, but this
//     list has always been owner/name, and AllowsData matches segment counts
//     (a nested path is admitted by no entry, as it is today).
func invalidAllowDataToEntry(r string) string {
	segs := strings.Split(r, "/")
	if len(segs) != 2 {
		if r == "*" {
			return allowDataToBareStar
		}
		return fmt.Sprintf("%q must be a repository as owner/name (with \"*\" allowed inside a segment, as in \"myworkspace/*\")", pluginwire.Printable(r))
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." || !repoPatternSegmentRE.MatchString(s) {
			return fmt.Sprintf("%q must be a repository as owner/name (with \"*\" allowed inside a segment, as in \"myworkspace/*\")", pluginwire.Printable(r))
		}
	}
	if strings.Contains(segs[0], "*") {
		return fmt.Sprintf("%q: %s", pluginwire.Printable(r), allowDataToOwnerWildcard)
	}
	if n := strings.Count(r, "*"); n > maxAllowDataToStars {
		return fmt.Sprintf("%q has %d \"*\"; at most %d are allowed (a pattern with more is a typo, not an intent)", pluginwire.Printable(r), n, maxAllowDataToStars)
	}
	return ""
}

// reservedSecretList is the four reserved names, sorted, for a message.
func reservedSecretList() string {
	return strings.Join(sortedKeys(ReservedSecrets), ", ")
}
