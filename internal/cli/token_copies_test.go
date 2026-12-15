package cli

//fugaro:labels accounts

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestProjectWideAcceptsAnAccountWithNoList: no list bounds an account's token
// (D4203), so the project-wide store takes it and the listing says any
// repository.
func TestProjectWideAcceptsAnAccountWithNoList(t *testing.T) {
	lc := &localcfg.Config{ClaudeAccounts: map[string]config.ClaudeAccount{"acme-team": {}, "acme-none": {AllowDataTo: []string{}}}}
	for _, name := range []string{config.ClaudeOAuthToken, "claude-oauth-token-acme-team", "claude-oauth-token-acme-none"} {
		if !projectWideAccepted(lc, name) {
			t.Errorf("projectWideAccepted(%q) = false", name)
		}
		if !projectScopeName(lc, name, "") {
			t.Errorf("projectScopeName(%q) = false", name)
		}
		if got := projectSecretAllowed(lc, name); len(got) != 1 || got[0] != "any repository" {
			t.Errorf("projectSecretAllowed(%q) = %v", name, got)
		}
	}
	if projectWideAccepted(lc, "claude-oauth-token-nobody") {
		t.Error("an undeclared account was accepted")
	}
}

// TestKeyCredentialStoresWithNoList: a declared key credential's derived name
// is accepted project-wide with no claude_accounts list.
func TestKeyCredentialStoresWithNoList(t *testing.T) {
	lc := &localcfg.Config{Credentials: []config.Credential{{Name: "team-a", Type: "openrouter"}}}
	if name := config.CredentialSecret("team-a"); !projectWideAccepted(lc, name) {
		t.Errorf("projectWideAccepted(%q) = false", name)
	}
}
