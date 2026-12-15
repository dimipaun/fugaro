package localcfg

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// patternAccountLC is an account whose allow_data_to names a whole workspace
// (D3937). sample enrolls acme/web on github, so the pattern acme/* matches
// that repository and nothing else.
const patternAccountLC = `claude_accounts:
  team-a: { allow_data_to: [acme/*] }
`

// patternProfileLC is a config whose profile admits the repository the
// pattern matches without naming the account: the issue's pattern-only
// repository routes its account through the credentials service, not a
// profile's list (U4).
const patternProfileLC = patternAccountLC + `profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/web] }
`

// TestGateAccountsCarriesThePatternAccount: the gate derives the accounts block
// with no allow_repos in hand, so an account whose allow_data_to is a workspace
// pattern (D3937) is carried as the concrete enrolled repositories the pattern
// admits — the account stays IN the block, which is what the membership rule
// reads. Handing the derivation this file's own allow-list would qualify
// nothing (a concrete entry is no qualifier, F19) and drop the account, while
// the publish — which holds the published node's list — keeps it.
//
// The mutation is passing the project's allow_repos to the derivation: the
// account is dropped and this test fails on a gate block the deploy reads as
// "no such account".
func TestGateAccountsCarriesThePatternAccount(t *testing.T) {
	lc, err := Parse([]byte(sample + patternAccountLC))
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := lc.GateAccounts()
	if err != nil {
		t.Fatalf("GateAccounts: %v", err)
	}
	acct, ok := accounts["team-a"]
	if !ok {
		t.Fatalf("the gate dropped the pattern account whole: %v", accounts)
	}
	want := []string{"github/acme/web"}
	if got := acct.Reach(); !slices.Equal(got, want) {
		t.Errorf("the gate's reach = %v, want %v: the concrete entries the pattern matches", got, want)
	}
}

// TestGateDoesNotStallOnPatternAccount: an account whose allow_data_to holds a
// workspace pattern stalls neither guard that reads the gate — `fugaro update`'s
// deploy gate (internal/infra's ProjectJobs) and `fugaro project profile`'s
// write guard (projectProfileCheck) both judge a config's profiles with
// projectpolicy.CheckProfiles against lc.GateAccounts. The pattern account is
// carried as the concrete repository it matches, so the config loads and
// checks.
//
// Before T4 the config would not even load: `ws/*` was refused as "must be a
// repository as owner/name", so this is the state the pattern grammar unlocks.
func TestGateDoesNotStallOnPatternAccount(t *testing.T) {
	lc, err := Parse([]byte(sample + patternProfileLC))
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := lc.GateAccounts()
	if err != nil {
		t.Fatalf("GateAccounts: %v", err)
	}
	profiles := make(map[string]projectpolicy.Profile, len(lc.Profiles))
	for name, pr := range lc.Profiles {
		profiles[name] = projectpolicy.Profile{JobProfile: pr}
	}
	if err := projectpolicy.CheckProfiles(profiles, accounts); err != nil {
		t.Fatalf("the gate stalled on an account whose allow_data_to is a workspace pattern: %v", err)
	}
}

// TestDropUnservedProfileAccountsNamesTheBlockPerRef: the line a dropped
// account prints names the edit that would serve it, and the account decides
// which block that is. A named account's reach is its own claude_accounts
// entry, which `fugaro accounts allow` writes. The default account has no entry
// there — "default" is reserved in claude_accounts, so the command is refused
// for it at once — and its list is the project_secrets entry the name resolves
// to (config.ClaudeAccountSecret), which is the block the line has to name.
func TestDropUnservedProfileAccountsNamesTheBlockPerRef(t *testing.T) {
	// An account serves every repository the project enrols (D4200), so it is
	// unserved only while the config enrols none.
	lc, err := Parse([]byte(strings.Replace(sample, "  acme/web: { provider: github, base_branch: main, workflows: [web] }\n", "", 1) + `claude_accounts:
  team-a: { allow_data_to: [gone/web] }
project_secrets:
  claude-oauth-token: { allow_data_to: [gone/web] }
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/web], claude_accounts: [team-a, default] }
`))
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := lc.GateAccounts()
	if err != nil {
		t.Fatalf("GateAccounts: %v", err)
	}
	profiles := map[string]projectpolicy.Profile{"standard": {JobProfile: lc.Profiles["standard"]}}
	kept, warns := lc.DropUnservedProfileAccounts(profiles, accounts)
	if got := kept["standard"].ClaudeAccounts; len(got) != 0 {
		t.Errorf("profiles.standard.claude_accounts = %v, want both unserved accounts off it", got)
	}
	want := []string{
		"account default serves no repository: set project_secrets.claude-oauth-token.allow_data_to",
		"account team-a serves no repository: run fugaro accounts allow team-a <repo>",
	}
	if !slices.Equal(warns, want) {
		t.Errorf("the drop printed %v, want %v", warns, want)
	}
}

// TestUnservedFixNamesAWritableBlock: the fix a dropped account's line names
// points at a block the operator can actually edit. `fugaro accounts allow` is
// refused at once for "default" (reserved in claude_accounts) and for the
// axis's two non-account values (they are project secrets, D3804), and no
// project_secrets entry may be written for the provider key at all
// (config.ReservedSecrets) — so a line naming one of those would send the
// operator to a command that refuses them.
func TestUnservedFixNamesAWritableBlock(t *testing.T) {
	for _, c := range []struct{ ref, want string }{
		{"team-a", "run fugaro accounts allow team-a <repo>"},
		{config.DefaultClaudeAccount, "set project_secrets.claude-oauth-token.allow_data_to"},
		{config.AnthropicKeyAccount, "set project_secrets." + config.AnthropicSecret + ".allow_data_to"},
		{config.ProviderKeyAccount, "run fugaro project repos add <repo>"},
	} {
		if got := unservedFix(c.ref); got != c.want {
			t.Errorf("unservedFix(%q) = %q, want %q", c.ref, got, c.want)
		}
	}
}
