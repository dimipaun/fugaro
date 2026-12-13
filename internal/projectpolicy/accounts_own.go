package projectpolicy

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
)

// DeriveOwnAccounts is DeriveOwnAccountsAdmitting with no allow_repos in hand:
// it is the accounts block derived from each account's own record and nothing
// else (docs/no-repo-credential-tie, D3800/D3805), and every caller that holds
// no allow-list builds and behaves as before (R7).
func DeriveOwnAccounts(accounts map[string]config.ClaudeAccount, projectSecrets map[string]config.ProjectSecret, repos map[string]RepoAccount) (map[string]Account, error) {
	out, _, err := DeriveOwnAccountsAdmitting(accounts, projectSecrets, repos, nil)
	return out, err
}

// DeriveOwnAccountsAdmitting is the policy's accounts block, derived from each
// account's OWN record and nothing else (docs/no-repo-credential-tie,
// D3800/D3805): the repositories claude_accounts.<n>.allow_data_to names, plus
// the entries project_secrets carries for the default account and the account
// axis's two non-account values. It never reads a profile and never reads a
// repos.<r>.claude_accounts list: the account's own allow_data_to is the whole
// of its reach, and no repository or profile widens it.
//
// It replaces DeriveAccounts, which unioned the account's own list with the
// profiles naming it and the repositories naming it. That union is the tie this
// plan removes (spec §goal): a credential's reach is a property of the
// credential, not of the jobs it is mounted on.
//
// The local config spells a repository as owner/name, and a published entry is
// provider-qualified (Canonical), because the run that reads it decides a
// repository of one provider on a job that serves exactly one. The provider is
// read off the repository's own repos entry (RepoAccount.Provider) — the only
// place the local config says which provider a repository is on — and a
// repository the config does not enroll is left off: it is not a repository
// this project serves, so no account needs to reach it.
//
// An account whose allow_data_to is empty is left out of the block: the release
// behind refuses an empty allow_repos node-wide, so publishing one would stall
// every update and cost a run in flight the policy. The empty list the node may
// state (D3807) waits for the release after, with the allow_data_to field.
//
// The two non-account values of the axis (config.AnthropicKeyAccount,
// config.ProviderKeyAccount) are read per D3804: the project's own Anthropic API
// key's reach is the project_secrets entry that already decides it
// (config.ProjectSecretReaches), and the provider key's is every repository the
// project enrolls, because its credential is the credentials service's own,
// held once for the project, and no entry narrows it.
//
// With the project's allow_repos in hand (allowRepos non-nil) an allow_data_to
// entry may be a workspace pattern (D3937): `ws/*` is a whole enrolment, and a
// pattern-only repository has no repos entry to name its provider. Such an
// entry is published as the provider-qualified pattern the allow-list qualifies
// its owner with (D3934, R3): an allow_repos entry whose provider and owner
// segments are literal and whose owner matches, compared case-folded. A
// concrete entry whose repos entry names no provider takes the same
// qualification. An owner nothing qualifies, or one two providers name (O4), is
// left out and named in one warning line — never an error, which would stall
// `fugaro update`. The warnings are returned for the caller to print, one line
// each.
//
// allowRepos nil is the no-allow-list case, and the reason DeriveOwnAccounts can
// delegate here: with no allow-list there is no provider to qualify a pattern
// with, so a pattern is expressed the way it always was — the concrete enrolled
// repositories the account's own matcher admits — and the warnings are empty.
func DeriveOwnAccountsAdmitting(accounts map[string]config.ClaudeAccount, projectSecrets map[string]config.ProjectSecret, repos map[string]RepoAccount, allowRepos []string) (map[string]Account, []string, error) {
	var q *reachQualifier
	if allowRepos != nil {
		q = newReachQualifier(allowRepos)
	}
	out := map[string]Account{}
	var warns []string
	for _, ref := range sortedStringKeys(accounts) {
		if msg := config.ValidClaudeAccountRef(ref); msg != "" {
			return nil, nil, fmt.Errorf("projectpolicy: claude_accounts.%s: %s", ref, msg)
		}
		acct := accounts[ref]
		list, w, err := sourceReach(repos, acct.AllowDataTo, acct.AllowsData, true, q, "claude_accounts."+ref+".allow_data_to")
		if err != nil {
			return nil, nil, fmt.Errorf("projectpolicy: claude_accounts.%s.allow_data_to: %w", ref, err)
		}
		warns = append(warns, w...)
		if len(list) == 0 {
			continue
		}
		out[ref] = NewAccount(list)
	}
	// The default account's reach is project_secrets': "default" is reserved in
	// claude_accounts (it is the unsuffixed claude-oauth-token every repository
	// already uses), so the entry that stores that token project-wide is the one
	// that says which repositories may use it. No entry, no project-wide copy,
	// and no entry in the block.
	defaultSecret := config.ClaudeAccountSecret(config.DefaultClaudeAccount)
	if entry, ok := projectSecrets[defaultSecret]; ok {
		list, w, err := sourceReach(repos, entry.AllowDataTo, func(repo string) bool {
			return config.ProjectSecretReaches(projectSecrets, defaultSecret, repo)
		}, false, q, "project_secrets."+defaultSecret+".allow_data_to")
		if err != nil {
			return nil, nil, fmt.Errorf("projectpolicy: project_secrets.%s.allow_data_to: %w", defaultSecret, err)
		}
		warns = append(warns, w...)
		if len(list) > 0 {
			out[config.DefaultClaudeAccount] = NewAccount(list)
		}
	}
	// The axis's two non-account values (D3804). Each is published only when it
	// reaches at least one enrolled repository: an entry that serves nobody is
	// one no call could ever select.
	for _, ref := range []string{config.AnthropicKeyAccount, config.ProviderKeyAccount} {
		secret := nonAccountSecret(ref)
		admits := func(repo string) bool {
			return config.ProjectSecretReaches(projectSecrets, secret, repo)
		}
		entry, listed := projectSecrets[secret]
		listed = listed && secret != config.ProviderKeySecret
		var list, w []string
		var err error
		if listed {
			// A listed Anthropic key is narrowed by its own allow_data_to, so it
			// takes patterns from that list alone (F4): its reach never exceeds
			// the list the operator wrote for the key.
			list, w, err = sourceReach(repos, entry.AllowDataTo, admits, false, q, "project_secrets."+secret+".allow_data_to")
		} else if q != nil {
			// The provider key, and an Anthropic key no entry narrows, reach
			// every enrolled repository (config.ProjectSecretReaches): they take
			// the allow-list's own qualifying patterns, because a repository the
			// pattern admits has no repos entry of its own to be enrolled by.
			list, w, err = everyRepoReach(repos, q, "accounts."+ref)
		} else {
			list, err = canonicalReach(repos, admits, false)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("projectpolicy: accounts.%s: %w", ref, err)
		}
		warns = append(warns, w...)
		if len(list) == 0 {
			continue
		}
		out[ref] = NewAccount(list)
	}
	slices.Sort(warns)
	warns = slices.Compact(warns)
	if len(out) == 0 {
		return nil, warns, nil
	}
	return out, warns, nil
}

// reachQualifier is the project's allow_repos read as the provider a reach
// entry's owner is qualified to (D3934, R3). Only a pattern — an entry whose
// provider and owner segments are literal and whose name segment is not —
// qualifies, compared case-folded: a bare "*", a wildcard provider ("*/ws/*"),
// a wildcard owner ("bitbucket/*/*") and a concrete repository name
// ("bitbucket/ws/app") qualify nothing (F19). An owner two providers name is
// left in the map with both, so the caller can leave it out and say so (O4).
type reachQualifier struct {
	providers map[string][]string
	// patterns are the allow_repos entries that qualify something, lower-cased:
	// what a value that reaches every enrolled repository publishes beside the
	// enrolled repositories themselves.
	patterns []string
}

func newReachQualifier(allowRepos []string) *reachQualifier {
	q := &reachQualifier{providers: map[string][]string{}}
	seen := map[string]bool{}
	for _, pattern := range allowRepos {
		provider, owner, ok := patternProviderOwner(pattern)
		if !ok {
			continue
		}
		if !slices.Contains(q.providers[owner], provider) {
			q.providers[owner] = append(q.providers[owner], provider)
		}
		if entry := strings.ToLower(pattern); !seen[entry] {
			seen[entry] = true
			q.patterns = append(q.patterns, entry)
		}
	}
	for owner := range q.providers {
		slices.Sort(q.providers[owner])
	}
	slices.Sort(q.patterns)
	return q
}

// qualify is the providers whose literal allow_repos patterns name owner, in
// name order: none, one, or more than one (O4).
func (q *reachQualifier) qualify(owner string) []string {
	return q.providers[strings.ToLower(owner)]
}

// patternProviderOwner reads an allow_repos entry as a qualifier: the provider
// and owner its literal segments name, and ok false when it names none — fewer
// than the three segments a provider-qualified repository has, an empty or
// wildcard provider or owner segment, a provider kind config.Providers does
// not carry, or no wildcard segment at all (F19, D3934).
//
// The last is what keeps a qualifier a pattern: allow_repos also carries
// concrete names (an entry naming one repository outright, R2), and those reach
// that repository alone — reading one as a qualifier would hand every
// same-owner name its provider, republishing a repository the project no longer
// enrolls.
func patternProviderOwner(pattern string) (provider, owner string, ok bool) {
	segs := strings.Split(pattern, "/")
	if len(segs) < 3 {
		return "", "", false
	}
	provider, owner = strings.ToLower(segs[0]), strings.ToLower(segs[1])
	if provider == "" || owner == "" {
		return "", "", false
	}
	if strings.Contains(provider, "*") || strings.Contains(owner, "*") {
		return "", "", false
	}
	if !slices.Contains(config.Providers, provider) {
		return "", "", false
	}
	if !slices.ContainsFunc(segs[2:], func(seg string) bool { return strings.Contains(seg, "*") }) {
		return "", "", false
	}
	return provider, owner, true
}

// ownerOf is a repository name's owner segment, case-folded: the segment an
// allow_repos pattern must name literally to qualify the name.
func ownerOf(name string) string {
	owner, _, _ := strings.Cut(name, "/")
	return strings.ToLower(owner)
}

// sourceReach is the published reach of one source list: a named account's own
// allow_data_to, the default account's project_secrets entry, or a listed
// Anthropic key's entry. With no allow-list in hand (q nil) it is the
// release-behind answer — every enrolled repository admits accepts, under the
// provider its repos entry names — which is what lets DeriveOwnAccounts
// delegate here unchanged.
//
// With an allow-list, a pattern entry is published as the provider-qualified
// pattern the allow-list qualifies its owner with; a concrete entry is
// published under its repos entry's provider, or the one a qualifying
// allow_repos pattern gives its owner when the entry names none. A repository a
// named account's list names and whose repos entry names no provider and no
// pattern qualifies is refused: that list is the credential's reach, and
// dropping an entry from it silently would narrow the reach the operator wrote.
// A pattern entry nothing qualifies, and an enrolled entry whose owner two
// providers qualify (O4), are left out with a warning, never an error — which
// would stall `fugaro update`; a concrete entry that is not enrolled at all and
// nothing qualifies is left off, as it always was.
func sourceReach(repos map[string]RepoAccount, list []string, admits func(repo string) bool, named bool, q *reachQualifier, source string) ([]string, []string, error) {
	if q == nil {
		out, err := canonicalReach(repos, admits, named)
		return out, nil, err
	}
	var out []string
	var warns []string
	for _, entry := range list {
		owner := ownerOf(entry)
		if strings.Contains(entry, "*") {
			providers := q.qualify(owner)
			switch len(providers) {
			case 0:
				warns = append(warns, noQualifierWarning(source, entry, owner))
			case 1:
				qualified := providers[0] + "/" + strings.ToLower(entry)
				if err := ValidPattern(qualified); err != nil {
					warns = append(warns, unpublishedPatternWarning(source, entry, err))
					continue
				}
				out = append(out, qualified)
			default:
				warns = append(warns, twoProvidersWarning(source, entry, owner, providers))
			}
			continue
		}
		key, acct, enrolled := lookupRepo(repos, entry)
		provider := acct.Provider
		if provider == "" {
			providers := q.qualify(owner)
			switch len(providers) {
			case 0:
				if enrolled && named {
					return nil, nil, fmt.Errorf("repos.%s.provider: an account's allow_data_to names this repository, and a published account entry needs the provider named here", key)
				}
				continue
			case 1:
				provider = providers[0]
			default:
				warns = append(warns, twoProvidersWarning(source, entry, owner, providers))
				continue
			}
		}
		name := entry
		if enrolled {
			name = key
		}
		canonical, err := Canonical(provider, name)
		if err != nil {
			return nil, nil, fmt.Errorf("%q is not a repository this block can publish: %v — an accounts entry's list is a provider-qualified repository name, qualified here with the provider of the repository's own repos entry (%s)", name, err, provider)
		}
		out = append(out, canonical)
	}
	slices.Sort(out)
	return slices.Compact(out), warns, nil
}

// everyRepoReach is the reach of a value that serves every enrolled repository
// (the provider key, and the project's Anthropic key where no project_secrets
// entry narrows it): each enrolled repository under its own repos provider, plus
// every allow_repos pattern the allow-list qualifies (R3), because a repository
// the pattern admits is enrolled with no repos entry of its own to be reached
// by.
func everyRepoReach(repos map[string]RepoAccount, q *reachQualifier, source string) ([]string, []string, error) {
	out, warns, err := sourceReach(repos, sortedStringKeys(repos), func(string) bool { return true }, false, q, source)
	if err != nil {
		return nil, nil, err
	}
	out = append(out, q.patterns...)
	slices.Sort(out)
	return slices.Compact(out), warns, nil
}

// lookupRepo finds the repos entry a name names, case-folded the way the
// config's own matcher compares one: the enrolled repository's key (its own
// spelling, which the published canonical name is built from) and entry.
func lookupRepo(repos map[string]RepoAccount, name string) (string, RepoAccount, bool) {
	if acct, ok := repos[name]; ok {
		return name, acct, true
	}
	for _, key := range sortedStringKeys(repos) {
		if strings.EqualFold(key, name) {
			return key, repos[key], true
		}
	}
	return "", RepoAccount{}, false
}

// noQualifierWarning is the one line an owner nothing qualifies is left out
// with: it names where the entry came from, the owner, and the fix.
func noQualifierWarning(source, entry, owner string) string {
	return fmt.Sprintf("%s: %q is left out: no allow_repos pattern names owner %q — add \"<provider>/%s/*\" to the project's allow_repos", source, entry, owner, owner)
}

// twoProvidersWarning is the one line an owner two providers qualify is left
// out with (O4), naming both so the operator can name one.
func twoProvidersWarning(source, entry, owner string, providers []string) string {
	return fmt.Sprintf("%s: %q is left out: allow_repos names owner %q on two providers (%s) — name one provider's pattern", source, entry, owner, strings.Join(providers, ", "))
}

// unpublishedPatternWarning is the one line a pattern entry that cannot be a
// published reach entry is left out with, naming the reason.
func unpublishedPatternWarning(source, entry string, err error) string {
	return fmt.Sprintf("%s: %q is left out: %v", source, entry, err)
}

// canonicalReach is a repository list this block publishes: every repository of
// the project's local config (repos), as the canonical name Canonical spells,
// kept where admits accepts its owner/name slug, sorted and without a repeat.
//
// named says the admitted set is a list a person wrote for one account
// (claude_accounts.<n>.allow_data_to): a repository that list names and whose
// repos entry carries no provider is refused, because that list is the
// credential's reach and dropping an entry from it silently would narrow the
// reach the operator wrote. The reach derived from project_secrets (the default
// account and the axis's two non-account values) skips such a repository
// instead: a repository the config enrolls without a provider is a state the
// read-only commands already tolerate (a repos entry need not name one), and
// the provider key's universe is every enrolled repository, so refusing one
// would stall the publish over a repository no account named.
//
// A repository name Canonical cannot spell is refused either way: an entry of
// this block is provider-qualified, and guessing a provider would publish an
// admission no run of that repository could ever read.
func canonicalReach(repos map[string]RepoAccount, admits func(repo string) bool, named bool) ([]string, error) {
	var list []string
	for _, repo := range sortedStringKeys(repos) {
		if !admits(repo) {
			continue
		}
		provider := repos[repo].Provider
		if provider == "" {
			if named {
				return nil, fmt.Errorf("repos.%s.provider: an account's allow_data_to names this repository, and a published account entry needs the provider named here", repo)
			}
			continue
		}
		canonical, err := Canonical(provider, repo)
		if err != nil {
			return nil, fmt.Errorf("%q is not a repository this block can publish: %v — an accounts entry's list is a provider-qualified repository name, qualified here with the provider of the repository's own repos entry (%s)", repo, err, provider)
		}
		if !slices.Contains(list, canonical) {
			list = append(list, canonical)
		}
	}
	slices.Sort(list)
	return list, nil
}
