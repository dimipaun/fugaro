package infra

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestContainerForEveryAccount: a declared account's container needs no list.
func TestContainerForEveryAccount(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+`claude_accounts:
  acme-personal: {}
`)
	if _, ok := projectSecretContainers(lc)[config.ClaudeAccountSecret("acme-personal")]; !ok {
		t.Error("no container for account acme-personal")
	}
}

// TestDefaultTokenIsACandidateWithNoList: the bare token is a project-wide
// candidate with no project_secrets entry and no list anywhere.
func TestDefaultTokenIsACandidateWithNoList(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+m5Additions)
	if _, ok := ProjectSecretCandidate(lc, config.ClaudeOAuthToken, "acme/sandbox"); !ok {
		t.Error("claude-oauth-token is not a candidate with no list")
	}
}
