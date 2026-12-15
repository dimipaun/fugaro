package localcfg

import (
	"slices"
	"testing"
)

// gateOwnRecordLC is a config whose account reaches one repository and whose
// profile, on another provider, admits the same owner/name. The account's own
// allow_data_to names acme/web and repos.acme/web says github, so its reach is
// github/acme/web; the profile is a bitbucket one and admits
// bitbucket/acme/web, the same owner/name on the other provider.
const gateOwnRecordLC = `claude_accounts:
  team-a: { allow_data_to: [acme/web] }
profiles:
  standard: { provider: bitbucket, cpu: 2, memory: 4Gi, timeout_class: 6h, allow_repos: [bitbucket/acme/web], claude_accounts: [team-a] }
`

// TestGateAccountsReadsOwnRecordOnly: the gate's accounts block is the account's
// OWN record over the repositories the config enrolls (D3800/D3805), and the
// profile naming the account moves nothing in it (D4191, F3). The retired union
// derivation (DeriveAccounts) qualified the account's list with the NAMING
// PROFILE's provider, so listing team-a on a bitbucket profile put
// bitbucket/acme/web on it; the profile's provider is read by nothing here now,
// and the account reaches github/acme/web alone.
//
// The mutation is putting the union back: the account then carries the naming
// profile's provider beside its own, and the block the deploy gate and the
// `project profile` guard judge disagrees with the account's own record.
func TestGateAccountsReadsOwnRecordOnly(t *testing.T) {
	lc, err := Parse([]byte(sample + gateOwnRecordLC))
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := lc.GateAccounts()
	if err != nil {
		t.Fatalf("GateAccounts: %v", err)
	}
	acct, ok := accounts["team-a"]
	if !ok {
		t.Fatalf("the gate dropped the account the config defines: %v", accounts)
	}
	if want := []string{"github/acme/web"}; !slices.Equal(acct.Reach(), want) {
		t.Errorf("the gate's reach for team-a = %v, want %v: the account's own record, qualified by the repository's own repos entry", acct.Reach(), want)
	}
	for _, entry := range acct.Reach() {
		if entry == "bitbucket/acme/web" {
			t.Errorf("the gate's reach carries %q: the naming profile's provider widened the account's own list", entry)
		}
	}
}
