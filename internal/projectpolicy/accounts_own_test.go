package projectpolicy

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestDeriveOwnAccountsIgnoresProfilesAndRepos: the published block is each
// account's OWN allow_data_to and nothing else (D3800/D3805). DeriveAccounts
// unioned that list with the profiles naming the account and with the
// repositories naming it, which is the tie this plan removes; here an account no
// profile names is still published, and a repository's own claude_accounts entry
// never widens an account. The mutation is reading either source: an account
// would then reach a repository its own list does not name.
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
		want := []string{"github/acme/app"}
		if !slices.Equal(acct.Reach(), want) {
			t.Errorf("accounts.%s reach = %v, want %v", name, acct.Reach(), want)
		}
		if !slices.Equal(acct.AllowRepos, want) {
			t.Errorf("accounts.%s mirror = %v, want %v", name, acct.AllowRepos, want)
		}
	}
	// The repos entry names "ops" for acme/tools, and ops' own allow_data_to
	// does not: the repository must not appear in either account's reach. (The
	// axis's two non-account values legitimately reach every enrolled
	// repository, which is D3804 and a different question.)
	for _, name := range []string{"ops", "solo"} {
		if slices.Contains(got[name].Reach(), "github/acme/tools") {
			t.Errorf("accounts.%s reach = %v, want no repository a repos entry alone names", name, got[name].Reach())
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
	if len(got) != len(want) {
		t.Fatalf("derived %v, want the entries %v", sortedStringKeys(got), sortedStringKeys(want))
	}
	if _, ok := got["emptied"]; ok {
		t.Errorf("accounts.emptied is published, want it left out")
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

// TestDeriveOwnAccountsRefusesAProviderlessRepository: a published entry is
// provider-qualified, so a repository an account's allow_data_to names by hand
// and whose repos entry names no provider is refused — guessing a provider
// would publish an admission no run of that repository could read, and dropping
// the name silently would narrow the reach the operator wrote.
//
// The axis sentinels reach every enrolled repository, so a providerless one is
// a different case: they skip it and the derivation still lands, because a
// repos entry that names no provider is a config the read-only commands already
// tolerate (TestReadOnlyCommandsSurviveARepoWithNoProvider) and no account
// named it.
func TestDeriveOwnAccountsRefusesAProviderlessRepository(t *testing.T) {
	_, err := DeriveOwnAccounts(
		map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"acme/app"}}},
		nil,
		map[string]RepoAccount{"acme/app": {}},
	)
	if err == nil || !strings.Contains(err.Error(), "acme/app") || !strings.Contains(err.Error(), "provider") {
		t.Fatalf("a providerless repository an account names by hand: %v", err)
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
