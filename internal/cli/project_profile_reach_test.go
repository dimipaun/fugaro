package cli

import (
	"strings"
	"testing"
)

// projectProfileReachExtra is a config whose account reaches one repository and
// whose profile, on another provider, admits the same owner/name. The account's
// own allow_data_to names acme/widgets, and repos.acme/widgets says the
// repository is a github one, so the account's reach is github/acme/widgets and
// nothing else. The profile's provider is bitbucket, and its allow_repos names
// bitbucket/acme/widgets — a repository the account's own record does not reach.
//
// Under the old derivation the profile's claude_accounts made the difference:
// projectpolicy.DeriveAccounts qualified the account's list with the NAMING
// PROFILE's provider, so listing the account on a bitbucket profile widened its
// reach to bitbucket/acme/widgets and the edit published. The account's record
// is what decides now (D3800/D3805), so the profile changes nothing about the
// account's list and the edit is refused.
const projectProfileReachExtra = `
claude_accounts:
  team-a:
    allow_data_to:
      - acme/widgets
repos:
  acme/widgets:
    provider: github
profiles:
  standard:
    provider: bitbucket
    cpu: 2
    memory: 4Gi
    timeout_class: 6h
    allow_repos:
      - bitbucket/acme/widgets
`

// TestProjectProfileDerivesOwnAccounts: `project profile` judges an edit against
// the accounts block the account's OWN record derives, not one a profile widens
// (D3800/D3805). The fixture publishes with the account left off the profile, so
// the refusal names the change the command was asked for: the profile's
// claude_accounts must not qualify the account's reach, and a profile listing an
// account whose own allow_data_to does not cover the profile's repositories is
// refused, with nothing written.
//
// The mutation is calling DeriveAccounts here again: it qualifies the account's
// list with the naming profile's provider, the bitbucket list then appears on
// the account, and the edit lands a config the account's own record does not
// admit.
func TestProjectProfileDerivesOwnAccounts(t *testing.T) {
	_, path := modelsWriteHomeWith(t, projectProfileReachExtra)
	before := readFileString(t, path)
	out, _, err := execute(t, "project", "profile", "set", "standard", "claude_accounts", "team-a")
	if err == nil {
		t.Fatalf("the write landed a profile whose repositories the account's own record does not reach:\n%s", out)
	}
	for _, want := range []string{"would not publish as a policy", "team-a", "bitbucket/acme/widgets"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if after := readFileString(t, path); after != before {
		t.Errorf("a refused write changed the file:\n%s", after)
	}
}
