package projectpolicy

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestDeriveOwnAccountsIgnoresProfilesAndRepos: every account is published with
// every enrolled repository (D4206), whatever a profile or a repos entry names.
func TestDeriveOwnAccountsIgnoresProfilesAndRepos(t *testing.T) {
	accounts := map[string]config.ClaudeAccount{
		"ops":  {AllowDataTo: []string{"acme/app"}},
		"solo": {AllowDataTo: []string{"acme/app"}},
	}
	repos := map[string]RepoAccount{
		"acme/app":   {Provider: "github"},
		"acme/tools": {Provider: "github", Accounts: []string{"ops"}},
	}
	got, err := DeriveOwnAccounts(accounts, nil, repos)
	if err != nil {
		t.Fatal(err)
	}
	// Both accounts are published: a profile names neither, which under
	// DeriveAccounts left them out entirely.
	for _, name := range []string{"ops", "solo"} {
		acct, ok := got[name]
		if !ok {
			t.Fatalf("account %q was not published: %v", name, sortedStringKeys(got))
		}
		want := []string{"github/acme/app", "github/acme/tools"}
		if !slices.Equal(acct.Reach(), want) {
			t.Errorf("accounts.%s reach = %v, want %v", name, acct.Reach(), want)
		}
	}
	// And the derived shape is what the node's own rules accept.
	if _, err := decodeNode(t, accountsNode(`{"ops":{"allow_data_to":["github/acme/app"]},"solo":{"allow_data_to":["github/acme/app"]}}`, "")); err != nil {
		t.Fatalf("the derived shape was refused by the node's own rules: %v", err)
	}
}

// TestDeriveOwnAccountsPublishesTheAxisValues: D3804 gives the axis's two
// non-account values their reach without a profile. The project's own Anthropic
// API key is bounded by the project_secrets entry that already decides it; the
// provider key reaches every repository the project enrolls, because its
// credential is the credentials service's own and no entry narrows it; and the
// default account's reach is the project_secrets entry that stores its token
// project-wide. An account with no allow_data_to is left out of the block: the
// release behind refuses an empty list node-wide.
func TestDeriveOwnAccountsPublishesTheAxisValues(t *testing.T) {
	accounts := map[string]config.ClaudeAccount{
		"emptied": {},
	}
	secrets := map[string]config.ProjectSecret{
		config.AnthropicSecret: {AllowDataTo: []string{"acme/app"}},
		config.ClaudeAccountSecret(config.DefaultClaudeAccount): {AllowDataTo: []string{"acme/app", "acme/tools"}},
	}
	repos := map[string]RepoAccount{
		"acme/app":   {Provider: "github"},
		"acme/tools": {Provider: "github"},
		"acme/other": {Provider: "github"},
	}
	got, err := DeriveOwnAccounts(accounts, secrets, repos)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		config.DefaultClaudeAccount: {"github/acme/app", "github/acme/tools"},
		config.AnthropicKeyAccount:  {"github/acme/app"},
		config.ProviderKeyAccount:   {"github/acme/app", "github/acme/other", "github/acme/tools"},
	}
	all := []string{"github/acme/app", "github/acme/other", "github/acme/tools"}
	want["emptied"] = all
	want[config.DefaultClaudeAccount] = all
	if len(got) != len(want) {
		t.Fatalf("derived %v, want the entries %v", sortedStringKeys(got), sortedStringKeys(want))
	}
	for name, list := range want {
		acct, ok := got[name]
		if !ok {
			t.Errorf("accounts.%s is missing", name)
			continue
		}
		if !slices.Equal(acct.Reach(), list) {
			t.Errorf("accounts.%s reach = %v, want %v", name, acct.Reach(), list)
		}
	}
}

// TestReachQualifiesPatternFromLiteralAllowRepos: an account's own workspace
// pattern (ws/*, D3937) is published as the provider-qualified pattern the
// project's allow_repos qualifies its owner with (D3934, R3): a literal
// provider and owner, compared case-folded. A pattern-only repository has no
// repos entry to name its provider, so the allow-list's own pattern is the only
// source. The mutation is publishing the concrete repositories the pattern
// matches (there are none here) or leaving the pattern out: the account then
// reaches nothing.
func TestReachQualifiesPatternFromLiteralAllowRepos(t *testing.T) {
	accounts := map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}}
	got, warns, err := DeriveOwnAccountsAdmitting(accounts, nil, map[string]RepoAccount{}, []string{"BitBucket/WS/*"})
	if err != nil {
		t.Fatal(err)
	}
	acct, ok := got["ops"]
	if !ok {
		t.Fatalf("account %q was not published: %v", "ops", sortedStringKeys(got))
	}
	if want := []string{"bitbucket/ws/*"}; !slices.Equal(acct.Reach(), want) {
		t.Errorf("accounts.ops reach = %v, want %v", acct.Reach(), want)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %v, want none", warns)
	}
}

// TestReachIgnoresWildcardAllowRepos: a bare "*", a wildcard provider and a
// wildcard owner in allow_repos qualify nothing (F19): a wildcard owner would
// admit every workspace, the one widening an account's reach is never meant to
// make. The owner is left out with a warning rather than published.
//
// A wildcard owner must not reach the values that publish allow_repos' patterns
// wholesale either. The provider key and an unlisted Anthropic key reach every
// enrolled repository and take the allow-list's qualifying patterns beside it
// (F20), so a wildcard owner admitted by the qualifier would publish an entry
// naming every workspace on a provider. That is where the owner guard bites: the
// account case above cannot see it, because a wildcard owner qualifies no owner
// either way. With no repository enrolled and no pattern qualifying, the two
// reach nobody and stay out of the block, and no entry of the block has a
// wildcard owner segment.
func TestReachIgnoresWildcardAllowRepos(t *testing.T) {
	for _, allow := range [][]string{{"*"}, {"bitbucket/*/*"}, {"*/ws/*"}} {
		wantWarn := allow[0] != "*"
		got, _, err := DeriveOwnAccountsAdmitting(
			map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}}, nil,
			map[string]RepoAccount{}, allow)
		if err != nil {
			t.Fatalf("allow_repos %v: %v", allow, err)
		}
		if _, ok := got["ops"]; ok {
			t.Errorf("allow_repos %v: accounts.ops reach = %v, want it left out", allow, got["ops"].Reach())
		}

		every, warns, err := DeriveOwnAccountsAdmitting(nil, nil, map[string]RepoAccount{"acme/app": {Provider: "github"}}, allow)
		if err != nil {
			t.Fatalf("allow_repos %v: %v", allow, err)
		}
		if got := len(warns) == 1 && strings.Contains(warns[0], allow[0]); got != wantWarn {
			t.Errorf("allow_repos %v: warnings = %v, want a warning: %v", allow, warns, wantWarn)
		}
		for _, ref := range []string{config.ProviderKeyAccount, config.AnthropicKeyAccount} {
			if got := every[ref].Reach(); !slices.Equal(got, []string{"github/acme/app"}) {
				t.Errorf("allow_repos %v: accounts.%s reach = %v, want the enrolled repository only", allow, ref, got)
			}
		}
		for _, ref := range sortedStringKeys(every) {
			for _, entry := range every[ref].Reach() {
				if segs := strings.Split(entry, "/"); len(segs) >= 2 && strings.Contains(segs[1], "*") {
					t.Errorf("allow_repos %v: accounts.%s reach carries %q, want no wildcard owner", allow, ref, entry)
				}
			}
		}
	}
}

// TestListedKeyReachNeverExceedsItsOwnAllowDataTo: the default account and a
// listed Anthropic key take patterns only from their own
// project_secrets.<s>.allow_data_to (R3, F4): the project's allow_repos patterns
// never widen a list the operator wrote for one credential.
func TestListedKeyReachNeverExceedsItsOwnAllowDataTo(t *testing.T) {
	secrets := map[string]config.ProjectSecret{config.AnthropicSecret: {AllowDataTo: []string{"acme/app"}}}
	repos := map[string]RepoAccount{"acme/app": {Provider: "github"}, "ws/app": {Provider: "bitbucket"}}
	got, _, err := DeriveOwnAccountsAdmitting(nil, secrets, repos, []string{"bitbucket/ws/*"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"github/acme/app"}; !slices.Equal(got[config.AnthropicKeyAccount].Reach(), want) {
		t.Errorf("accounts.%s reach = %v, want %v", config.AnthropicKeyAccount, got[config.AnthropicKeyAccount].Reach(), want)
	}

	// The default account serves every admitted repository, its entry's list
	// notwithstanding (D4206).
	defaultSecret := config.ClaudeAccountSecret(config.DefaultClaudeAccount)
	got, _, err = DeriveOwnAccountsAdmitting(nil,
		map[string]config.ProjectSecret{defaultSecret: {AllowDataTo: []string{"ws/*"}}},
		repos, []string{"bitbucket/ws/*"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bitbucket/ws/*", "bitbucket/ws/app", "github/acme/app"}; !slices.Equal(got[config.DefaultClaudeAccount].Reach(), want) {
		t.Errorf("accounts.%s reach = %v, want %v", config.DefaultClaudeAccount, got[config.DefaultClaudeAccount].Reach(), want)
	}
}

// TestProviderKeyReachTakesAllowReposPatterns: the provider key reaches every
// enrolled repository, and a pattern-admitted one has no repos entry, so the key
// takes the allow-list's qualifying patterns beside the enrolled repositories
// (R3, F4).
func TestProviderKeyReachTakesAllowReposPatterns(t *testing.T) {
	got, _, err := DeriveOwnAccountsAdmitting(nil, nil,
		map[string]RepoAccount{"acme/app": {Provider: "github"}}, []string{"bitbucket/ws/*"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bitbucket/ws/*", "github/acme/app"}
	if !slices.Equal(got[config.ProviderKeyAccount].Reach(), want) {
		t.Errorf("accounts.%s reach = %v, want %v", config.ProviderKeyAccount, got[config.ProviderKeyAccount].Reach(), want)
	}
}

// TestUnlistedAnthropicKeyReachTakesAllowReposPatterns: an Anthropic key no
// project_secrets entry narrows reaches every enrolled repository, so it takes
// the allow-list's qualifying patterns exactly as the provider key does (R3,
// F20), and so does the default account (D4206).
func TestUnlistedAnthropicKeyReachTakesAllowReposPatterns(t *testing.T) {
	defaultSecret := config.ClaudeAccountSecret(config.DefaultClaudeAccount)
	secrets := map[string]config.ProjectSecret{defaultSecret: {AllowDataTo: []string{"acme/app"}}}
	repos := map[string]RepoAccount{"acme/app": {Provider: "github"}}
	got, _, err := DeriveOwnAccountsAdmitting(nil, secrets, repos, []string{"bitbucket/ws/*"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bitbucket/ws/*", "github/acme/app"}
	if !slices.Equal(got[config.AnthropicKeyAccount].Reach(), want) {
		t.Errorf("accounts.%s reach = %v, want %v", config.AnthropicKeyAccount, got[config.AnthropicKeyAccount].Reach(), want)
	}
	if !slices.Equal(got[config.DefaultClaudeAccount].Reach(), want) {
		t.Errorf("accounts.%s reach = %v, want %v", config.DefaultClaudeAccount, got[config.DefaultClaudeAccount].Reach(), want)
	}
}

// TestDeriveOwnAccountsSkipsAProviderlessRepository: a published entry is
// provider-qualified, and no account's list is read (D4206), so a repository
// whose repos entry names no provider is skipped and the derivation still lands, because a
// repos entry that names no provider is a config the read-only commands already
// tolerate (TestReadOnlyCommandsSurviveARepoWithNoProvider) and no account
// named it.
func TestDeriveOwnAccountsSkipsAProviderlessRepository(t *testing.T) {
	if _, err := DeriveOwnAccounts(
		map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"acme/app"}}},
		nil,
		map[string]RepoAccount{"acme/app": {}},
	); err != nil {
		t.Fatalf("an account's own list is not read, so a providerless repository is skipped: %v", err)
	}

	got, err := DeriveOwnAccounts(
		nil,
		map[string]config.ProjectSecret{config.AnthropicSecret: {AllowDataTo: []string{"acme/app"}}},
		map[string]RepoAccount{"acme/app": {Provider: "github"}, "acme/noprov": {}},
	)
	if err != nil {
		t.Fatalf("a providerless repository only the sentinels reach must be skipped: %v", err)
	}
	reach := got[config.ProviderKeyAccount].Reach()
	if !slices.Contains(reach, "github/acme/app") {
		t.Errorf("the provider key's reach = %v, want the enrolled repository that has a provider", reach)
	}
	for _, canonical := range reach {
		if strings.Contains(canonical, "noprov") {
			t.Errorf("the provider key's reach = %v, want no providerless repository", reach)
		}
	}
}
