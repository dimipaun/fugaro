package projectpolicy

import (
	"fmt"
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
)

// DeriveOwnAccounts is the policy's accounts block, derived from each account's
// OWN record and nothing else (docs/no-repo-credential-tie, D3800/D3805): the
// repositories claude_accounts.<n>.allow_data_to names, plus the entries
// project_secrets carries for the default account and the account axis's two
// non-account values. It never reads a profile and never reads a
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
func DeriveOwnAccounts(accounts map[string]config.ClaudeAccount, projectSecrets map[string]config.ProjectSecret, repos map[string]RepoAccount) (map[string]Account, error) {
	out := map[string]Account{}
	for _, ref := range sortedStringKeys(accounts) {
		if msg := config.ValidClaudeAccountRef(ref); msg != "" {
			return nil, fmt.Errorf("projectpolicy: claude_accounts.%s: %s", ref, msg)
		}
		acct := accounts[ref]
		list, err := canonicalReach(repos, acct.AllowsData, true)
		if err != nil {
			return nil, fmt.Errorf("projectpolicy: claude_accounts.%s.allow_data_to: %w", ref, err)
		}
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
	if _, ok := projectSecrets[defaultSecret]; ok {
		list, err := canonicalReach(repos, func(repo string) bool {
			return config.ProjectSecretReaches(projectSecrets, defaultSecret, repo)
		}, false)
		if err != nil {
			return nil, fmt.Errorf("projectpolicy: project_secrets.%s.allow_data_to: %w", defaultSecret, err)
		}
		if len(list) > 0 {
			out[config.DefaultClaudeAccount] = NewAccount(list)
		}
	}
	// The axis's two non-account values (D3804). Each is published only when it
	// reaches at least one enrolled repository: an entry that serves nobody is
	// one no call could ever select.
	for _, ref := range []string{config.AnthropicKeyAccount, config.ProviderKeyAccount} {
		secret := nonAccountSecret(ref)
		list, err := canonicalReach(repos, func(repo string) bool {
			return config.ProjectSecretReaches(projectSecrets, secret, repo)
		}, false)
		if err != nil {
			return nil, fmt.Errorf("projectpolicy: accounts.%s: %w", ref, err)
		}
		if len(list) == 0 {
			continue
		}
		out[ref] = NewAccount(list)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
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
