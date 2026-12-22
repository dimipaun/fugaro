package cli

//fugaro:labels project

import (
	"strings"
	"testing"
	"time"
)

func continueBlock(days int) string {
	at := time.Now().AddDate(0, 0, days).UTC().Format(time.RFC3339)
	return "pause:\n  on_exhausted: [\"continue:alice@" + at + "\", pause]\n"
}

// TestPolicyPublishContinueIsTheOwnersOwnStep: through the real command, an
// agent session never adds a continue step (managed or not), and the owner's
// publish is held to the 90-day cap; each leaves the node unmoved.
func TestPolicyPublishContinueIsTheOwnersOwnStep(t *testing.T) {
	f := newProjectFixture(t, "")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the owner's own publish was refused: %v\n%s", err, out)
	}
	withStorageEndpoint(t, f)
	before := nodeOf(t, f.db)

	rewriteProjectConfig(t, f, continueBlock(30))
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := executeStdin(t, "", "project", "policy", "publish"); err == nil ||
		!strings.Contains(err.Error(), "extra-usage") || !strings.Contains(err.Error(), "coding agent") {
		t.Fatalf("an agent session was not refused for a continue step: %v", err)
	}
	if nodeOf(t, f.db) != before {
		t.Error("the refused agent session moved the node")
	}
	t.Setenv("CLAUDECODE", "")

	rewriteProjectConfig(t, f, continueBlock(200))
	if _, _, err := executeStdin(t, "", "project", "policy", "publish"); err == nil || !strings.Contains(err.Error(), "90 days") {
		t.Fatalf("a 200-day expiry was not refused naming the cap: %v", err)
	}
	if nodeOf(t, f.db) != before {
		t.Error("the refused far expiry moved the node")
	}
}

func continueDeadBlock(days int) string {
	at := time.Now().AddDate(0, 0, days).UTC().Format(time.RFC3339)
	return "pause:\n  on_exhausted: [halt, \"continue:alice@" + at + "\", pause]\n"
}

// TestPolicyPublishRefusesAgentWakingADeadContinue: the owner may publish a
// continue step behind a halt (dead); an agent session that removes the halt
// makes it live, which is refused, while keeping it behind the halt is not.
func TestPolicyPublishRefusesAgentWakingADeadContinue(t *testing.T) {
	f := newProjectFixture(t, "")
	withStorageEndpoint(t, f)
	rewriteProjectConfig(t, f, continueDeadBlock(30))
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the owner's dead step was refused: %v\n%s", err, out)
	}
	before := nodeOf(t, f.db)

	t.Setenv("CLAUDECODE", "1")
	rewriteProjectConfig(t, f, continueBlock(30))
	if _, _, err := executeStdin(t, "", "project", "policy", "publish"); err == nil ||
		!strings.Contains(err.Error(), "extra-usage") {
		t.Fatalf("an agent session was not refused for waking a dead continue step: %v", err)
	}
	if nodeOf(t, f.db) != before {
		t.Error("the refused agent session moved the node")
	}
}
