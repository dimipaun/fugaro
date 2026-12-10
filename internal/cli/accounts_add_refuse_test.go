package cli

//fugaro:labels accounts

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestAccountsAddRefusesAName is the name rule as a table (spec §2.4): the two
// reserved names get their own sentences, and a name that does not match the
// pattern gets the pattern and never itself. Nothing is written either way.
func TestAccountsAddRefusesAName(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"default", `"default" is reserved for the unnamed claude-oauth-token secret`},
		{"bitbucket-token", "this name is reserved"},
		// A name ending in the review-only variant's suffix derives the job
		// name and service account of another account's variant (CSR7,
		// config.ReviewVariantSuffix), so it is refused as a definition here
		// exactly as the loader refuses it in the file.
		{"acme-review", `may not end in "` + config.ReviewVariantSuffix + `"`},
		{"Team-A", "account name must match"},
		{"-lead", "account name must match"},
		{"trail-", "account name must match"},
		{"a--b", "account name must match"},
		{"9lives", "account name must match"},
		{strings.Repeat("a", 32), "account name must be at most 31 characters"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := accountsAddFixture(t, accountsAddLocal)
			before := readFileString(t, path)

			// The name goes after -- because one of the table's own cases
			// starts with a dash, and a name is a name however it begins.
			_, _, err := execute(t, "accounts", "add", "--repos", "acme/app", "--", tc.name)
			if err == nil {
				t.Fatalf("%q was accepted as an account name", tc.name)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
			// The name is untrusted text on its way to a terminal, and the
			// two sentences that do not have to name it do not.
			if tc.name != "default" && strings.Contains(err.Error(), tc.name) {
				t.Errorf("the refusal echoes the name: %v", err)
			}
			if after := readFileString(t, path); after != before {
				t.Errorf("a refused name wrote the file:\n%s", after)
			}
		})
	}
}

// TestAccountsAddIgnoresTheProfileList: a profile's own allow_repos no longer
// decides anything about an account, so this command reaches its write for an
// account narrower than the profile it is added to. The fixture's profile
// admits acme/lib and --repos names only acme/app, which the removed rule
// refused before the file was opened; the declaration is written now, and the
// write's own sentence is printed.
//
// What follows the write — the converge's publish — is the project's own
// decision about the node it publishes, not this command's about the account,
// and it is asserted here only for what it is not: a refusal of this command's
// making. An account's reach is its own allow_data_to (spec §2.1).
func TestAccountsAddIgnoresTheProfileList(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocalTwoRepos)
	ownerAtTheTerminal(t)

	out, _, _ := executeStdin(t, addToken()+"\n", "accounts", "add", "team-a", "--repos", "acme/app")
	if !strings.Contains(out, "declare claude_accounts.team-a.allow_data_to = [acme/app]") {
		t.Fatalf("the command did not reach its write for an account narrower than the profile:\n%s", out)
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatalf("the config this command wrote is one its own loader refuses: %v", err)
	}
	if got := lc.ClaudeAccounts["team-a"].AllowDataTo; !slices.Equal(got, []string{"acme/app"}) {
		t.Errorf("claude_accounts.team-a.allow_data_to = %v, want [acme/app]", got)
	}
	if !slices.Contains(lc.Profiles["standard"].ClaudeAccounts, "team-a") {
		t.Errorf("the profile does not serve the new account: %v", lc.Profiles["standard"].ClaudeAccounts)
	}
}

// TestAccountsAddWithoutACheckoutRequiresRepos: with no --repos and no origin
// remote to take the default from, the command refuses and names --repos and
// the field it fills, rather than declaring an account no policy can bound
// (spec §2.1).
func TestAccountsAddWithoutACheckoutRequiresRepos(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocal)
	before := readFileString(t, path)
	t.Chdir(t.TempDir())

	_, _, err := execute(t, "accounts", "add", "team-a")
	if err == nil {
		t.Fatal("an account with no repositories was declared")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
	}
	for _, want := range []string{"--repos", "allow_data_to"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if after := readFileString(t, path); after != before {
		t.Errorf("a refused repository list wrote the file:\n%s", after)
	}
}
