package localcfg

import (
	"strings"
	"testing"
)

func TestRetireAccountAliases(t *testing.T) {
	const accounts = "claude_accounts:\n  a: {}\n"
	for name, tc := range map[string]struct{ in, want string }{
		"block, comments kept": {
			accounts + "# mine\nclaude_account_aliases:\n  r: a\ndefault_claude_account: r # keep\nstages:\n  review:\n    claude_account: r\n",
			accounts + "default_claude_account: a # keep\nstages:\n  review:\n    claude_account: a\n",
		},
		"flow":                   {accounts + "claude_account_aliases: {r: a}\nstages: {review: {claude_account: r}}\n", "claude_account: a"},
		"an account's name wins": {accounts + "claude_account_aliases:\n  a: b\ndefault_claude_account: a\n", "default_claude_account: a\n"},
		"no block":               {accounts + "default_claude_account: a\n", accounts + "default_claude_account: a\n"},
	} {
		out, err := RetireAccountAliases([]byte(tc.in))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(string(out), tc.want) || strings.Contains(string(out), aliasesKey) {
			t.Errorf("%s:\n%s", name, out)
		}
	}
}
