package projectpolicy

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

var everyRepoRepos = map[string]RepoAccount{
	"acme/app":   {Provider: "github"},
	"acme/tools": {Provider: "github"},
}

func TestPublishEveryAccountWithEveryRepoReach(t *testing.T) {
	accounts := map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"acme/app"}}, "solo": {}}
	got, _, err := DeriveOwnAccountsAdmitting(accounts, nil, everyRepoRepos, []string{"bitbucket/ws/*"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bitbucket/ws/*", "github/acme/app", "github/acme/tools"}
	for _, name := range []string{"ops", "solo"} {
		if !slices.Equal(got[name].Reach(), want) {
			t.Errorf("accounts.%s reach = %v, want %v", name, got[name].Reach(), want)
		}
	}
}

func TestPublishDefaultAndKeyCredentialToo(t *testing.T) {
	secrets := map[string]config.ProjectSecret{
		config.ClaudeAccountSecret(config.DefaultClaudeAccount): {AllowDataTo: []string{"acme/app"}},
	}
	got, _, err := DeriveOwnAccountsAdmitting(nil, secrets, everyRepoRepos, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"github/acme/app", "github/acme/tools"}
	for _, name := range []string{config.DefaultClaudeAccount, config.AnthropicKeyAccount, config.ProviderKeyAccount} {
		if !slices.Equal(got[name].Reach(), want) {
			t.Errorf("accounts.%s reach = %v, want %v", name, got[name].Reach(), want)
		}
	}
}

func TestPublishIgnoresTheAccountsOwnList(t *testing.T) {
	list := func(l ...string) map[string]config.ClaudeAccount {
		return map[string]config.ClaudeAccount{"ops": {AllowDataTo: l}}
	}
	a, _, _ := DeriveOwnAccountsAdmitting(list("acme/app"), nil, everyRepoRepos, []string{"bitbucket/ws/*"})
	b, _, _ := DeriveOwnAccountsAdmitting(list("ws/*", "nowhere/x"), nil, everyRepoRepos, []string{"bitbucket/ws/*"})
	if !slices.Equal(a["ops"].Reach(), b["ops"].Reach()) || len(a["ops"].Reach()) != 3 {
		t.Errorf("reach depends on the account's own list: %v vs %v", a["ops"].Reach(), b["ops"].Reach())
	}
}

func TestEmptyReachLeavesTheAccountOffTheProfile(t *testing.T) {
	got, _, err := DeriveOwnAccountsAdmitting(map[string]config.ClaudeAccount{"ops": {}}, nil, map[string]RepoAccount{}, []string{"github/acme/*"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"github/acme/*"}; !slices.Equal(got["ops"].Reach(), want) {
		t.Errorf("a qualifying pattern is a reach: %v, want %v", got["ops"].Reach(), want)
	}
	got, _, _ = DeriveOwnAccountsAdmitting(map[string]config.ClaudeAccount{"ops": {}}, nil, map[string]RepoAccount{}, nil)
	if _, ok := got["ops"]; ok {
		t.Errorf("an account with no reach is published: %v", got["ops"].Reach())
	}
}

func TestPublishWarnsOnceOnAWildcardProviderOrOwner(t *testing.T) {
	_, warns, err := DeriveOwnAccountsAdmitting(map[string]config.ClaudeAccount{"ops": {}}, nil, everyRepoRepos, []string{"bitbucket/*/*", "github/acme/*"})
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "bitbucket/*/*") {
		t.Errorf("warnings = %v, want one naming bitbucket/*/*", warns)
	}
}

func TestReleaseBehindDecodesTheDerivedBlock(t *testing.T) {
	got, _, err := DeriveOwnAccountsAdmitting(map[string]config.ClaudeAccount{"ops": {}}, nil, everyRepoRepos, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeNode(t, accountsNode(`{"ops":{"allow_data_to":["`+strings.Join(got["ops"].Reach(), `","`)+`"]}}`, "")); err != nil {
		t.Fatalf("the derived block is refused by the node's own rules: %v", err)
	}
}
