package config

import (
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestAccountAllowsEveryRepo(t *testing.T) {
	for _, a := range []ClaudeAccount{{}, {AllowDataTo: []string{"acme/other"}}} {
		if !a.AllowsData("acme/web") {
			t.Errorf("%+v refused a repository", a)
		}
	}
	accounts := map[string]ClaudeAccount{"b": {}, "a": {AllowDataTo: []string{"x/y"}}}
	if got := AllowedClaudeAccounts(accounts, "acme/web"); !slices.Equal(got, []string{DefaultClaudeAccount, "a", "b"}) {
		t.Errorf("AllowedClaudeAccounts = %v", got)
	}
}

func TestDefaultAccountReachesEveryRepo(t *testing.T) {
	for _, name := range []string{ClaudeOAuthToken, ClaudeAccountSecret("work")} {
		if !ProjectSecretReaches(nil, name, "acme/web") {
			t.Errorf("%s did not reach a repository", name)
		}
		listed := map[string]ProjectSecret{name: {AllowDataTo: []string{"x/y"}}}
		if !ProjectSecretReaches(listed, name, "acme/web") {
			t.Errorf("%s with a list did not reach a repository", name)
		}
	}
}

func TestOtherProjectSecretsKeepTheirLists(t *testing.T) {
	listed := map[string]ProjectSecret{BitbucketSecret: {AllowDataTo: []string{"x/y"}}}
	if ProjectSecretReaches(listed, BitbucketSecret, "acme/web") {
		t.Error("a listed secret reached an unlisted repository")
	}
	if !ProjectSecretReaches(listed, BitbucketSecret, "x/y") {
		t.Error("a listed secret missed its repository")
	}
	if ProjectSecretReaches(nil, BitbucketSecret, "acme/web") {
		t.Error("an unlisted per-repository secret reached a repository")
	}
}

func TestCraftMemberAdmitsEveryAccount(t *testing.T) {
	a := CraftAccess{Repo: "acme/web", Accounts: map[string]ClaudeAccount{"w": {AllowDataTo: []string{"x/y"}}}}
	for _, name := range []string{"w", "absent"} {
		if !craftMemberAdmits(PoolMember{Type: CredentialTypeClaudeOAuth, Name: name}, a) {
			t.Errorf("account %s was not admitted", name)
		}
	}
}

func TestWrittenAccountListIsIgnored(t *testing.T) {
	var a ClaudeAccount
	if err := yaml.Unmarshal([]byte("allow_data_to: [x/y]\n"), &a); err != nil {
		t.Fatal(err)
	}
	if !a.AllowsData("acme/web") {
		t.Error("a written list narrowed the account")
	}
}
