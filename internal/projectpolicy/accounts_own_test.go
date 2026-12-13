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
		got, warns, err := DeriveOwnAccountsAdmitting(
			map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}}, nil,
			map[string]RepoAccount{}, allow)
		if err != nil {
			t.Fatalf("allow_repos %v: %v", allow, err)
		}
		if _, ok := got["ops"]; ok {
			t.Errorf("allow_repos %v: accounts.ops reach = %v, want it left out", allow, got["ops"].Reach())
		}
		if len(warns) == 0 || !strings.Contains(warns[0], "ws") {
			t.Errorf("allow_repos %v: warnings = %v, want one naming the owner", allow, warns)
		}

		every, _, err := DeriveOwnAccountsAdmitting(nil, nil, map[string]RepoAccount{}, allow)
		if err != nil {
			t.Fatalf("allow_repos %v: %v", allow, err)
		}
		for _, ref := range []string{config.ProviderKeyAccount, config.AnthropicKeyAccount} {
			acct, ok := every[ref]
			if !ok {
				continue
			}
			t.Errorf("allow_repos %v: accounts.%s reach = %v, want it left out", allow, ref, acct.Reach())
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

// TestReachWarnsOnUnqualifiedOwner: a pattern whose owner nothing in allow_repos
// names is left out and returned as a warning, never an error — a refusal would
// stall `fugaro update`.
func TestReachWarnsOnUnqualifiedOwner(t *testing.T) {
	got, warns, err := DeriveOwnAccountsAdmitting(
		map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}}, nil,
		map[string]RepoAccount{}, []string{"github/acme/*"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["ops"]; ok {
		t.Errorf("accounts.ops reach = %v, want it left out", got["ops"].Reach())
	}
	if len(warns) == 0 || !strings.Contains(warns[0], "ws") || !strings.Contains(warns[0], "allow_repos") {
		t.Errorf("warnings = %v, want one naming the unqualified owner", warns)
	}
}

// TestReachLeavesOutOwnerOnTwoProviders: a local ws/* whose owner two providers
// name in allow_repos is left out with one warning line, not guessed (O4).
func TestReachLeavesOutOwnerOnTwoProviders(t *testing.T) {
	got, warns, err := DeriveOwnAccountsAdmitting(
		map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}}, nil,
		map[string]RepoAccount{}, []string{"bitbucket/ws/*", "github/ws/*"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["ops"]; ok {
		t.Errorf("accounts.ops reach = %v, want it left out", got["ops"].Reach())
	}
	if len(warns) == 0 || !strings.Contains(warns[0], "bitbucket") || !strings.Contains(warns[0], "github") {
		t.Errorf("warnings = %v, want one naming both providers", warns)
	}
}

// TestPatternMatchedEntryTakesTheQualification: a concrete allow_data_to entry
// whose repos entry names no provider takes the provider a qualifying allow_repos
// pattern gives its owner (R3) — whether the repository is enrolled without one
// or not enrolled at all, the pattern-only case.
func TestPatternMatchedEntryTakesTheQualification(t *testing.T) {
	for _, repos := range []map[string]RepoAccount{
		{"ws/app": {}},
		{},
	} {
		got, _, err := DeriveOwnAccountsAdmitting(
			map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/app"}}}, nil,
			repos, []string{"bitbucket/ws/*"})
		if err != nil {
			t.Fatalf("repos %v: %v", repos, err)
		}
		acct, ok := got["ops"]
		if !ok {
			t.Fatalf("repos %v: account was not published", repos)
		}
		if want := []string{"bitbucket/ws/app"}; !slices.Equal(acct.Reach(), want) {
			t.Errorf("repos %v: accounts.ops reach = %v, want %v", repos, acct.Reach(), want)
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

	// The default account's own pattern is qualified from allow_repos, and only
	// that: its list is what bounds it.
	defaultSecret := config.ClaudeAccountSecret(config.DefaultClaudeAccount)
	got, _, err = DeriveOwnAccountsAdmitting(nil,
		map[string]config.ProjectSecret{defaultSecret: {AllowDataTo: []string{"ws/*"}}},
		repos, []string{"bitbucket/ws/*"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bitbucket/ws/*"}; !slices.Equal(got[config.DefaultClaudeAccount].Reach(), want) {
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
// F20) — while the default account, listed, does not.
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
	if want := []string{"github/acme/app"}; !slices.Equal(got[config.DefaultClaudeAccount].Reach(), want) {
		t.Errorf("accounts.%s reach = %v, want %v", config.DefaultClaudeAccount, got[config.DefaultClaudeAccount].Reach(), want)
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
