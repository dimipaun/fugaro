package cli

//fugaro:labels project

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func managedNode(accounts map[string][]string, allow ...string) *projectpolicy.Policy {
	p := &projectpolicy.Policy{AllowRepos: allow, Accounts: map[string]projectpolicy.Account{}}
	for name, reach := range accounts {
		p.Accounts[name] = projectpolicy.NewAccount(reach)
	}
	return p
}

func TestManagedRepublishAcceptsTheDerivedReach(t *testing.T) {
	old := managedNode(map[string][]string{"ops": {"github/acme/app"}}, "github/acme/*")
	now := managedNode(map[string][]string{"ops": {"github/acme/app", "github/acme/tools"}}, "github/acme/*")
	if got := policyAccountsRefusal(old, now); got != "" {
		t.Errorf("refused: %s", got)
	}
}

func TestManagedRepublishRefusesAWiderReach(t *testing.T) {
	old := managedNode(map[string][]string{"ops": {"github/acme/app"}}, "github/acme/app")
	now := managedNode(map[string][]string{"ops": {"github/acme/app", "github/other/x"}}, "github/acme/app")
	if got := policyAccountsRefusal(old, now); got == "" {
		t.Error("a reach the allow_repos does not admit was accepted")
	}
}

func TestManagedRepublishJudgesEveryEntryNotOnlyTheFirst(t *testing.T) {
	old := managedNode(map[string][]string{"ops": {"github/acme/app"}}, "github/acme/*")
	now := managedNode(map[string][]string{"ops": {"github/acme/tools", "github/evil/x"}}, "github/acme/*")
	if got := policyAccountsRefusal(old, now); got == "" {
		t.Error("an entry outside allow_repos hid behind an admitted one")
	}
}

func TestManagedRepublishAdmitsANewAccountWithinAllowRepos(t *testing.T) {
	old := managedNode(nil, "github/acme/*")
	now := managedNode(map[string][]string{"fresh": {"github/acme/app"}}, "github/acme/*")
	if got := policyAccountsRefusal(old, now); got != "" {
		t.Errorf("refused: %s", got)
	}
	now = managedNode(map[string][]string{"fresh": {"github/other/app"}}, "github/acme/*")
	if got := policyAccountsRefusal(old, now); got == "" {
		t.Error("a new account outside allow_repos was accepted")
	}
}
