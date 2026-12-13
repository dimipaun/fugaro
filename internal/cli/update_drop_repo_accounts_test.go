package cli

//fugaro:labels update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A config an un-updated machine still holds names the retired per-repository
// claude_accounts: one `fugaro update` loads it, writes the entry without the
// key, and says once how many repositories it dropped it from. A second update
// changes nothing and says nothing (D3806, T9).
func TestUpdateDropsRepoClaudeAccounts(t *testing.T) {
	r := newGrantRig(t)
	stubSelfCommand(t)
	stubIdentityProbe(t, signedAs(grantSigner))
	stubQueuedExecutions(t, 0)
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", "aurora.yaml")
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	const entry = "    acme/sandbox:\n        provider: bitbucket\n"
	old := strings.Replace(string(b), entry, "    acme/sandbox:\n        claude_accounts:\n            - reviewer\n        provider: bitbucket\n", 1)
	if old == string(b) {
		t.Fatal("the rig's repos entry is not the one this rewrites")
	}
	if err := os.WriteFile(cfg, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	out := convergeOn(t, r, []string{"policy-rules-skew"})
	first := readFileString(t, cfg)
	if strings.Contains(first, "claude_accounts") {
		t.Fatalf("one update left the retired key in the config:\n%s", first)
	}
	if !strings.Contains(out, "claude_accounts dropped from 1 repository") {
		t.Errorf("the update dropped the key with no count line:\n%s", out)
	}

	if _, errOut, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Fatalf("the repeat update failed: %v\n%s", err, errOut)
	}
	second := readFileString(t, cfg)
	if got, want := reposBlock(second), reposBlock(first); got != want {
		t.Errorf("a repeat update changed the repositories:\n%s", lineDiff(want, got))
	}
}
