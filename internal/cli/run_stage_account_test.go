package cli

//fugaro:labels run

import (
	"bytes"
	"strings"
	"testing"
)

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

// TestRunLaunchesWithRetiredStageAccounts: release 2 retired the per-stage
// account choice (D3171), and an operator's file that still names stage
// accounts and a project default (an update that stopped before it stripped
// them) launches, with one note naming the skipped keys and no auth setting.
func TestRunLaunchesWithRetiredStageAccounts(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "default_claude_account: acme-overflow\n"+stageAccountConfig("review", "acme-overflow", "adversarial", "acme-overflow"))
	recipeCheckout(t, f, "", nil)
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	var warned bytes.Buffer
	prevWarn := launchWarn
	launchWarn = &warned
	t.Cleanup(func() { launchWarn = prevWarn })
	if _, _, err := execute(t, "run", "--run-id", "20261205-100000-cccc", "A task"); err != nil {
		t.Fatalf("a project naming stage accounts was refused: %v", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
	if !strings.Contains(warned.String(), "stage accounts are retired") || !strings.Contains(warned.String(), "adversarial, review skipped") {
		t.Errorf("no note naming the skipped stage accounts:\n%s", warned.String())
	}
	if strings.Contains(warned.String(), "agent.auth") {
		t.Errorf("the note names an auth mode:\n%s", warned.String())
	}
}

// TestRunRefusesAStageAccountNamingNoAccount: skipping a retired key is not
// widening it: a stage key naming an account the file does not define is still
// refused at load, with its own cause.
func TestRunRefusesAStageAccountNamingNoAccount(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, stageAccountConfig("review", "acme-nosuch"))
	recipeCheckout(t, f, "", nil)
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	_, _, err := execute(t, "run", "--run-id", "20261205-100000-dddd", "A task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "stages.review.claude_account") || !strings.Contains(err.Error(), "acme-nosuch") {
		t.Fatalf("err = %v, want the load refusal naming stages.review.claude_account and acme-nosuch", err)
	}
	if strings.Contains(err.Error(), "agent.auth") {
		t.Errorf("the refusal names an auth mode: %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}
