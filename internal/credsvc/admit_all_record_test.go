package credsvc

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

// The outage's second cause: a repository whose recorded auth is api-key, with
// no key of its own stored, is still served a Claude call from the installation's
// Claude accounts while the admission switch is on.
func TestAnAPIKeyRecordedRepositoryIsServedTheClaudeAccountsWhenAdmitAllIsOn(t *testing.T) {
	cands := []creds.Credential{
		{Name: "belong", Tier: creds.TierA},
		{Name: "bmb", Tier: creds.TierA},
		{Name: config.AnthropicSecret, Tier: creds.TierB},
	}
	rec := &creds.RepoAuth{Auth: authModeAPIKey}
	for _, on := range []bool{false, true} {
		admitAllAccounts = on
		out, _, err := narrowToRepoAuth(cands, cands, rec, "acme-repo", authModeAPIKey, "")
		a := 0
		for _, c := range out {
			if c.Tier == creds.TierA {
				a++
			}
		}
		if on && (err != nil || a != 2) {
			t.Errorf("admitAll on: got %d tier-A credentials, err %v, want both accounts served", a, err)
		}
		if !on && a != 0 {
			t.Errorf("admitAll off: an api-key record served %d accounts, want none", a)
		}
	}
	admitAllAccounts = false
}
