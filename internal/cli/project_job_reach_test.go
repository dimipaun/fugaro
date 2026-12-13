package cli

//fugaro:labels project

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// TestProjectJobGuardReadsReach is the coverage gate reading the account's own
// record (T4, D3800, D3801, R6): checkProjectJobAccountCovers must read
// Account.Reach(), so a node that carries only allow_data_to — the account's own
// word — bounds the token exactly as the allow_repos mirror does. A reader that
// still read AllowRepos would find no list on such a node and refuse a launch it
// should admit, or admit one it should refuse with an empty list.
//
// Mutation (run, restore): read acct.AllowRepos instead of acct.Reach() in
// checkProjectJobAccountCovers — the first launch below is refused on a node
// carrying only allow_data_to, and the refusal of the second names an empty list.
func TestProjectJobGuardReadsReach(t *testing.T) {
	serving := projectpolicy.Profile{JobProfile: config.JobProfile{
		Provider:       "github",
		ClaudeAccounts: []string{"acme-personal"},
	}}
	// A node carrying only allow_data_to, covering the repository: the guard must
	// admit the launch, reading the account's own list.
	p := &projectpolicy.Policy{Version: projectpolicy.Version, Accounts: map[string]projectpolicy.Account{
		"acme-personal": {AllowDataTo: []string{"github/acme/app"}},
	}}
	if _, err := projectJobAccountFor(p, "standard", serving, "oauth", "acme-personal", "github", "acme/app"); err != nil {
		t.Fatalf("a node carrying only allow_data_to was not read: %v", err)
	}
	// And a node carrying only allow_data_to that does not cover the repository is
	// refused, in the account's own word and with the fix named.
	p.Accounts["acme-personal"] = projectpolicy.Account{AllowDataTo: []string{"github/acme/other"}}
	_, err := projectJobAccountFor(p, "standard", serving, "oauth", "acme-personal", "github", "acme/app")
	if err == nil {
		t.Fatal("a launch onto the job of an account whose allow_data_to does not cover this repository was admitted")
	}
	for _, want := range []string{
		"acme-personal",                               // the account whose token the job holds
		"not on the account's allow_data_to",          // the rule that refused it, in the account's own word
		"accounts.acme-personal.allow_data_to",        // the account's own list, where it stands on the node
		"github/acme/other",                           // the list as published
		"github/acme/app",                             // the repository that is not on it
		"claude_accounts.acme-personal.allow_data_to", // where the list is written, the fix
		"no claim was taken",                          // and that nothing was launched
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
}
