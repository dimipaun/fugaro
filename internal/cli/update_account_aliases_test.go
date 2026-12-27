package cli

//fugaro:labels update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

const oldAliasKeys = `claude_accounts:
  team-b: {}
claude_account_aliases:
  reviewer: team-b # the owner's note
  dflt: default
default_claude_account: reviewer
stages: { review: { claude_account: dflt } }
`

// TestUpdateRetiresAccountAliases: a config an earlier release wrote loads as
// the accounts its aliases stand for, and one `fugaro update`, in the owner's
// terminal or an agent session, writes that into the file.
func TestUpdateRetiresAccountAliases(t *testing.T) {
	for _, agent := range []bool{false, true} {
		t.Run(map[bool]string{false: "owner", true: "agent"}[agent], func(t *testing.T) {
			p := newPinRig(t)
			p.appendConfig(t, oldAliasKeys)
			check := func(when string) {
				t.Helper()
				lc, err := localcfg.Load(p.cfg)
				if err != nil {
					t.Fatalf("%s: %v", when, err)
				}
				// The update itself strips the retired stage keys (D3171).
				if got := lc.ClaudeAccountStages["review"].ClaudeAccount; lc.DefaultClaudeAccount != "team-b" || (got != "default" && (got != "" || when == "before the update")) {
					t.Errorf("%s: keys = %q, %v", when, lc.DefaultClaudeAccount, lc.ClaudeAccountStages)
				}
			}
			check("before the update")
			if agent {
				t.Setenv("CLAUDECODE", "1")
			}
			p.update(t)
			check("after the update")
			file, err := localcfg.ReadConfigFile(p.cfg)
			if err != nil {
				t.Fatal(err)
			}
			for _, gone := range []string{"claude_account_aliases", "reviewer", "dflt"} {
				if strings.Contains(string(file), gone) {
					t.Errorf("%s is still in the file:\n%s", gone, file)
				}
			}
			p.update(t)
			check("after the second update")
		})
	}
}
