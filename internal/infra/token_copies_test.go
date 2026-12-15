package infra

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestContainerForEveryAccount: a declared account's container needs no list,
// and the default account's follows the profile that names it (D4203).
func TestContainerForEveryAccount(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+`claude_accounts:
  acme-personal: {}
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/webapp], claude_accounts: [acme-personal] }
`)
	// The loader still wants a project_secrets entry for the default account, so the profile names it after the parse.
	pr := lc.Profiles["standard"]
	pr.ClaudeAccounts = append(pr.ClaudeAccounts, config.DefaultClaudeAccount)
	lc.Profiles["standard"] = pr
	got := projectSecretContainers(lc)
	for _, a := range []string{"acme-personal", config.DefaultClaudeAccount} {
		if _, ok := got[config.ClaudeAccountSecret(a)]; !ok {
			t.Errorf("no container for account %q", a)
		}
	}
	for _, a := range []string{"acme-personal", ""} {
		if err := projectAccountMount(lc, "standard", lc.Profiles["standard"], a, map[string]string{}, map[string]string{}, false); err != nil {
			t.Errorf("projectAccountMount(%q) = %v, want nil", a, err)
		}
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

// TestUpdateConvergesAProfileNamingAnUnlistedAccount: the jobs build for a
// profile naming an account whose written list is empty or absent.
func TestUpdateConvergesAProfileNamingAnUnlistedAccount(t *testing.T) {
	jobs := projectJobsFor(t, m4LocalConfig+projectJobRepoLC+m5Additions+`claude_accounts:
  acme-personal: {}
  acme-nobody: { allow_data_to: [] }
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/webapp], claude_accounts: [acme-personal, acme-nobody] }
`)
	if len(jobs) == 0 {
		t.Fatal("no job was built for the profile")
	}
}
