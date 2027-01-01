package cli

//fugaro:labels settings

// A stage's own account is retired: runs ignore it and `fugaro update` removes
// it. `settings set` refuses the key with the command that replaced it, while a
// file that still holds one loads, reads and can be unset.

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// settingsStageAccounts is the local config the tests below write into.
const settingsStageAccounts = "\nclaude_accounts:\n" +
	"  acme-narrow: { allow_data_to: [acme/app] }\n" +
	"  acme-wide: { allow_data_to: [acme/app, acme/other] }\n" +
	"repos:\n  acme/app: { provider: github }\n  acme/other: { provider: github }\n"

// stageAccountHeld is a file an earlier release wrote, holding the retired key.
const stageAccountHeld = settingsStageAccounts + "stages:\n  review: { claude_account: acme-wide }\n"

// TestSettingsSetRefusesEveryStageAccount: every stage's key is refused, as a
// write and as a dry run, and the file is left as it was.
func TestSettingsSetRefusesEveryStageAccount(t *testing.T) {
	_, localPath := settingsWriteHomeWith(t, stageAccountHeld)
	before := readFileString(t, localPath)
	for _, stage := range config.RunStages {
		key := "stages." + stage + ".claude_account"
		if _, err := settingsUnsetRow(key); err != nil {
			t.Errorf("unset %s is refused: %v", key, err)
		}
		for _, last := range [][]string{{"--layer", "local"}, {"--dry-run"}} {
			_, _, err := execute(t, append([]string{"settings", "set", key, "acme-wide"}, last...)...)
			if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro routing set") {
				t.Fatalf("settings set %s %v = %v, want the refusal naming the routing table", key, last, err)
			}
			if n := len(err.Error()); n > 140 {
				t.Errorf("the refusal is %d characters", n)
			}
		}
	}
	if readFileString(t, localPath) != before {
		t.Error("a refused write changed the local config")
	}
	out, _, err := execute(t, "settings", "get", "stages.review.claude_account")
	if err != nil || !strings.Contains(out, "acme-wide") {
		t.Errorf("the key a file still holds does not read: %v\n%s", err, out)
	}
}

// TestSettingsUnsetTakesAStageAccountAway: unset removes the key a file still holds,
// and the read falls back to the default's own sentence.
func TestSettingsUnsetTakesAStageAccountAway(t *testing.T) {
	_, localPath := settingsWriteHomeWith(t, stageAccountHeld)
	if _, _, err := execute(t, "settings", "unset", "stages.review.claude_account", "--layer", "local"); err != nil {
		t.Fatalf("settings unset: %v", err)
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, localPath)))
	if err != nil {
		t.Fatalf("the edited file does not read back: %v", err)
	}
	if got := lc.ClaudeAccountStages["review"].ClaudeAccount; got != "" {
		t.Errorf("stages.review.claude_account = %q after unset, want the key gone", got)
	}
	out, _, err := execute(t, "settings", "get", "stages.review.claude_account")
	if err != nil {
		t.Fatalf("settings get after unset: %v", err)
	}
	if !strings.Contains(out, "the project's default account") {
		t.Errorf("the row does not fall back to its default sentence:\n%s", out)
	}
}
