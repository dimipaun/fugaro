package localcfg

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// patternAccountLC is an account whose allow_data_to names a whole workspace
// (D3937). sample enrolls acme/web on github, so the pattern acme/* matches
// that repository and nothing else.
const patternAccountLC = `claude_accounts:
  team-a: { allow_data_to: [acme/*] }
`

// patternProfileLC is a config whose profile admits the repository the
// pattern matches without naming the account. F22 is why: a profile that lists
// accounts is held to exact, wildcard-free allow_repos, and the legacy union
// derivation (DeriveAccounts) still refuses a pattern in an account such a
// profile names — the issue's pattern-only repository routes its account
// through the credentials service, not a profile's list (U4).
const patternProfileLC = patternAccountLC + `profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/web] }
`

// TestGateAccountsLeavesPatternOut: the deploy gate's accounts block is derived
// with no allow_repos in hand (R7), so a pattern entry in allow_data_to is not
// carried as a pattern. It reaches the concrete enrolled repositories the
// pattern matches — the provider read off each repos entry — and nothing else,
// which is what the retained subset rule (D3805) can decide a profile against.
//
// The mutation is passing the project's allow_repos to the derivation: the gate
// would then carry github/acme/* and this test fails on the pattern it finds.
func TestGateAccountsLeavesPatternOut(t *testing.T) {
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
	for _, entry := range acct.Reach() {
		if strings.Contains(entry, "*") {
			t.Errorf("the gate's reach carries the pattern %q, want none (R7)", entry)
		}
	}
}

// TestGateDoesNotStallOnPatternAccount: an account whose allow_data_to holds a
// workspace pattern stalls neither guard that reads the gate — `fugaro update`'s
// deploy gate (internal/infra's ProjectJobs) and `fugaro project profile`'s
// write guard (projectProfileCheck) both judge a config's profiles with
// projectpolicy.CheckProfiles against lc.GateAccounts. The gate derives the
// accounts block with no allow_repos in hand (R7), so the pattern account is
// carried as the concrete repository it matches and the config loads and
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
