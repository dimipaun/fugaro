package cli

import (
	"strings"
	"testing"
)

// The account-choice keys are the *operator's*: `default_claude_account` and
// `stages.<stage>.claude_account` are written in the operator's own project
// config and nowhere else, so a repository on the cascade — the one auth whose
// credential the project's credentials service picks from its own tiers — must
// not be refused for them. That is what Check 191 met, and
// config.CascadeSkippedStageAccounts is the rule it asked for. The launch half
// of that exemption went with the per-stage account keys release 2 retires (X2);
// what is left is `fugaro validate`'s own reading.

// cascadeStageAccountProject is the operator's state Check 191 was run
// against: a project config that names accounts for the senior review and the
// adversarial review (the project-wide default and the two stage keys), over
// the database, budget and published switch a cascade validate reads. keys is
// appended to the accounts block the caller passes.
func cascadeStageAccountProject(t *testing.T, accounts, keys string) *launchBudgetFixture {
	t.Helper()
	f := newLaunchBudget(t, "enforce")
	publishPolicy(t, f, cascadePolicyAllowList("enforce"))
	f.appendConfig(t, accounts+keys)
	return f
}

// cascadeMixProject is the project above with one account serving both mixed
// stages, which is the configuration the B0 ruling admits for an api-key run
// and therefore the one a cascade file must be admitted for too.
func cascadeMixProject(t *testing.T) *launchBudgetFixture {
	t.Helper()
	return cascadeStageAccountProject(t, stageAccountAccountsYAML,
		"default_claude_account: acme-overflow\n"+
			stagesBlock("review", "acme-overflow", "adversarial", "acme-overflow"))
}

// TestValidateRefusesARepositoryThatNamesItsOwnStageAccount is the other half
// of the exemption's scope: what is skipped is the *operator's* key, and a
// repository has none to write. The account-choice keys live in the machine's
// project config (localcfg; a shared file that carries them is refused by name),
// so a fugaro.yaml that spells `stages:` — the cascade included — is a file its
// author has put the choice in the wrong place in, and the strict decode
// refuses it rather than reading it as a repository's own declaration.
func TestValidateRefusesARepositoryThatNamesItsOwnStageAccount(t *testing.T) {
	cascadeMixProject(t)
	file := cascadeCLI + "stages:\n  review:\n    claude_account: acme-overflow\n"
	out, _, err := execute(t, "validate", pinnedFile(t, file))
	if ExitCode(err) != ExitUserError {
		t.Fatalf("a fugaro.yaml naming its own stage account: exit %d, want a user refusal\n%s", ExitCode(err), out)
	}
	if !strings.Contains(out, "field stages not found in type config.Config") {
		t.Errorf("the refusal does not say the file has no such key:\n%s", out)
	}
}
