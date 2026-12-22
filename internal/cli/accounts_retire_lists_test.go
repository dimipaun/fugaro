package cli

//fugaro:labels settings,models

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

func subcommandNamed(t *testing.T, path ...string) bool {
	t.Helper()
	c, _, err := NewRootCmd().Find(path)
	return err == nil && c != nil && c.Name() == path[len(path)-1]
}

func TestAccountsAllowIsGone(t *testing.T) {
	for _, name := range []string{"allow", "deny"} {
		if subcommandNamed(t, "accounts", name) {
			t.Errorf("accounts %s is still a command", name)
		}
	}
}

func TestAccountsAddHasNoRepos(t *testing.T) {
	c, _, err := NewRootCmd().Find([]string{"accounts", "add", "--shared"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Flags().Lookup("repos") != nil {
		t.Error("accounts add still takes --repos")
	}
	if strings.Contains(c.Long, "allow_data_to") {
		t.Error("accounts add help still names allow_data_to")
	}
}

func TestModelsProviderSetHasNoAllowDataTo(t *testing.T) {
	c, _, err := NewRootCmd().Find([]string{"models", "provider", "set"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Flags().Lookup("allow-data-to") != nil {
		t.Error("models provider set still takes --allow-data-to")
	}
	if strings.Contains(c.Long, "allow_data_to") {
		t.Error("models provider set help still names allow_data_to")
	}
}

func TestAccountsAddRotationLeavesAPreviousReleasesListAlone(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocalExistingAccount)
	accountsAddCheckout(t, "acme/app")
	ownerAtTheTerminal(t)

	if out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "legacy"); err != nil {
		t.Fatalf("a rotation of an account carrying an earlier release's list was refused: %v\n%s", err, out)
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	if got := lc.ClaudeAccounts["legacy"].AllowDataTo; !slices.Equal(got, []string{"acme/app"}) {
		t.Errorf("the rotation touched the stale list: %v, want it left for update to strip", got)
	}
}
