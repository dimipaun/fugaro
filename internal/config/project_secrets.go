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
	// Proxy is kept declared so an older config still loads strictly; nothing
	// reads it (the credentials service admits by the published node).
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

// RepoProject is the Bitbucket project a repository is in, as Bitbucket
// answers it. The zero value is "no known project" and matches no pattern.
// It lives here because projectpolicy imports this package.
type RepoProject struct {
	Key  string
	UUID string
}

// AllowsDataIn is AllowsData for a caller that knows repo's project: on
// bitbucket, an entry <ws>/<key>/<repo> also admits it (D4740, R1). pins maps
// "<ws>/<key>" to a project UUID; a pinned key matches that UUID only (R5).
func (p ProjectSecret) AllowsDataIn(repo, provider string, project RepoProject, pins map[string]string) bool {
	return p.AllowsData(repo) || provider == "bitbucket" && slices.ContainsFunc(p.AllowDataTo, func(r string) bool {
		return matchProjectEntry(r, repo, project, pins)
	})
}

// matchProjectEntry reports whether one <ws>/<key>/<repo> entry admits repo
// (ws/slug) in project. The workspace and key are literal.
func matchProjectEntry(pattern, repo string, project RepoProject, pins map[string]string) bool {
	ps := strings.Split(pattern, "/")
	if len(ps) != 3 || strings.Contains(ps[0]+ps[1], "*") || !matchRepoPattern(ps[0]+"/"+ps[2], repo) {
		return false
	}
	for k, uuid := range pins {
		if strings.EqualFold(k, ps[0]+"/"+ps[1]) {
			return project.UUID != "" && strings.EqualFold(uuid, project.UUID)
		}
	}
	return ps[1] != "" && strings.EqualFold(ps[1], project.Key)
}

// matchRepoPattern reports whether one allow_data_to entry admits repo
// (owner/name): segment against segment, case-folded, with config.MatchSegment
// as the segment matcher, so a "*" never crosses "/". A pattern with a
// different number of segments than the repository admits nothing, which is
// why "myworkspace/*" does not admit the nested path "myworkspace/a/b". A
// three-segment entry names a project (matchProjectEntry), never a path.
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
	if len(ps) != len(cs) || len(ps) == 3 {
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

// AllowedForProjectSecretIn is AllowedForProjectSecret through AllowsDataIn.
func AllowedForProjectSecretIn(secrets map[string]ProjectSecret, name, repo, provider string, project RepoProject, pins map[string]string) bool {
	p, ok := secrets[name]
	return ok && p.AllowsDataIn(repo, provider, project, pins)
}

// ProjectSecretReaches reports whether repo may use the project-wide copy of a
// reserved secret at all: name's own entry decides where the file carries one
// ("absent or empty means nobody" stays true of a list someone wrote), and
// where it carries none, D2's sweep applies to a name that is in project scope
// by default, which is every repository. The claude-oauth names are the
// exception: they reach every repository whatever an entry lists (D4203),
// since an account's reach is the project's allow_repos. The prefix match also
// answers true for a name no account declares: that is harmless, because the
// token's own admission is checked where it is read, and a name with no secret
// behind it grants nothing.
//
// It is the eligibility half of infra.ProjectSecretCandidate's answer — the
// two legs that do not need an InstallationSpec — spelled once here so a
// second reader gives the same answer the deployer does. That reader is
// projectpolicy.DeriveOwnAccounts, which decides which repositories the project's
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
// The reach of that value's policy list is therefore every repository the
// project enrolls, which is the whole of its bound
// (projectpolicy.DeriveOwnAccounts).
func ProjectSecretReaches(secrets map[string]ProjectSecret, name, repo string) bool {
	if name == ProviderKeySecret || name == ClaudeOAuthToken || strings.HasPrefix(name, ClaudeOAuthTokenPrefix) {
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
// The bare claude-oauth-token and every claude-oauth-token-* name are not
// swept in here: they stay out of ReservedSecrets' project scope, but
// ProjectSecretReaches answers every repository for them (D4203), because a
// Claude account has no list of repositories any more.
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
			if msg := invalidSecretAllowDataTo(r); msg != "" {
				ps = append(ps, Problem{Path: at + ".allow_data_to", Message: msg})
			}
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

// invalidSecretAllowDataTo is the entry rule of project_secrets and
// workflow_secrets alone (R11): invalidAllowDataToEntry's, plus
// <ws>/<key>/<repo>, a Bitbucket project's repositories.
func invalidSecretAllowDataTo(r string) string {
	segs := strings.Split(r, "/")
	if len(segs) != 3 {
		return invalidAllowDataToEntry(r)
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." || !repoPatternSegmentRE.MatchString(s) {
			return fmt.Sprintf("%q must be a Bitbucket project's repositories, as \"myworkspace/KEY/*\"", pluginwire.Printable(r))
		}
	}
	if strings.Contains(segs[0]+segs[1], "*") {
		return fmt.Sprintf("%q: the workspace and project key take no \"*\"; for every project use \"myworkspace/*\"", pluginwire.Printable(r))
	}
	if strings.Count(r, "*") > maxAllowDataToStars {
		return fmt.Sprintf("%q: at most %d \"*\" are allowed", pluginwire.Printable(r), maxAllowDataToStars)
	}
	return ""
}

// reservedSecretList is the four reserved names, sorted, for a message.
func reservedSecretList() string {
	return strings.Join(sortedKeys(ReservedSecrets), ", ")
}
