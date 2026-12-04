package cli

import (
	"context"
	"strings"
	"testing"
)

// The account-choice keys of the accounts design (docs/accounts-add/spec.md
// §11.1-§11.2) are read here, and the B0 ruling
// (docs/mixed-credentials/spec.md §11) is what bounds the second one: an
// api-key run may name an account for the senior review and the adversarial
// review and no other stage, and it may name one account and not two. Release 2
// retires the per-stage account keys (X2), so what remains is the pair of
// refusals the ruling itself is, and the allow-list that holds wherever the key
// is written.
//
// stagesBlock is a stages: block naming an account for each stage/account
// pair, and stageAccountConfig is claudeAccountsConfig plus one.
func stagesBlock(pairs ...string) string {
	out := "stages:\n"
	for i := 0; i+1 < len(pairs); i += 2 {
		out += "  " + pairs[i] + ":\n    claude_account: " + pairs[i+1] + "\n"
	}
	return out
}

func stageAccountConfig(pairs ...string) string {
	return claudeAccountsConfig + stagesBlock(pairs...)
}

// TestRunRefusesAStageAccountOnTheCodersStage is the B0 ruling's first
// refusal, and the reason it is a refusal rather than a silent no-op: an
// api-key run's coder runs on the provider key the gateway holds, so an
// account named for implement (or review_first, or fix, or plan) would never
// be used, and the operator would believe their coding stage ran on it.
func TestRunRefusesAStageAccountOnTheCodersStage(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, stageAccountConfig("implement", "acme-overflow"))
	recipeCheckout(t, f, "", nil) // agent.auth: api-key
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	_, _, err := execute(t, "run", "--run-id", "20261105-100000-cccc", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want a user refusal", err)
	}
	for _, want := range []string{"implement", "api-key", "review", "adversarial"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestRunRefusesASecondStageAccount is the ruling's "never a second
// provider's key" half read as what it admits: one provider key and one
// Claude account. Two stage keys naming two accounts is one account too many,
// and the launch is refused before anything is started.
func TestRunRefusesASecondStageAccount(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, stageAccountConfig("review", "acme-overflow", "adversarial", "acme-personal"))
	recipeCheckout(t, f, "", nil)
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	_, _, err := execute(t, "run", "--run-id", "20261105-100000-dddd", "A task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "one") {
		t.Fatalf("err = %v, want a refusal naming the one account a mixed run may hold", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestClaudeAccountForHoldsTheDeclaredAccountsToTheAllowList: the allow-list
// covers every declared name, not only the one a launch could resolve. A
// stage account is a name the *run's review stages* will use, so it is checked
// wherever it is written — including a launch that resolves no auth at all
// (no checkout), which is exactly the state that used to skip the check.
func TestClaudeAccountForHoldsTheDeclaredAccountsToTheAllowList(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-elsewhere:\n    allow_data_to: [\"acme/person-1\"]\n"+
		stagesBlock("review", "acme-elsewhere")+"default_claude_account: acme-elsewhere\n")
	env := gcsEnv(t, f)
	_, err := claudeAccountFor(context.Background(), env, "acme/other", "", "", "", nil, nameWritten)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "acme-elsewhere") {
		t.Fatalf("err = %v, want the allow-list refusal", err)
	}
}
