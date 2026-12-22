package cli

//fugaro:labels accounts

import (
	"strings"
	"testing"

	managedmode "github.com/dimipaun/fugaro/internal/managed"
)

// TestAgentSessionCannotAddAnAccount: with no list to bound an account, an agent
// session on a managed project declares nothing and stores no token, whatever
// the account's reach (D4205). The refusal is one line and is recorded.
func TestAgentSessionCannotAddAnAccount(t *testing.T) {
	r := newManagedAddRig(t, addRigLocal, addMarksManaged)
	writes := r.secretWrites(t)
	before := readFileString(t, r.cfg)
	t.Setenv(accountsAddAgent, "1")

	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-a")
	if err == nil {
		t.Fatalf("an agent session added an account:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
	}
	if err.Error() != accountsAddRefusalAgent {
		t.Errorf("the refusal is:\n%q\nwant:\n%q", err.Error(), accountsAddRefusalAgent)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the file changed under a refused session:\n%s", after)
	}
	if len(writes.created) != 0 || len(writes.added) != 0 {
		t.Errorf("a token was stored: created %v, added %v", writes.created, writes.added)
	}
	recs := r.audits(t)
	if len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused || recs[0].AgentMarker != accountsAddAgent {
		t.Errorf("the refusal left %+v, want one refused record naming the session's marker", recs)
	}
}

// TestOwnerTerminalAddsAnAccount: the same command at the owner's own terminal
// declares the account and stores its token, with nothing asked.
func TestOwnerTerminalAddsAnAccount(t *testing.T) {
	r := newManagedAddRig(t, addRigLocal, addMarksManaged)
	writes := r.secretWrites(t)
	ownerAtTheTerminal(t)

	out, _, err := executeOwnerStdin(t, ownerAddStdin(), "accounts", "add", "--shared", "team-a")
	if err != nil {
		t.Fatalf("the owner's own terminal was refused: %v\n%s", err, out)
	}
	acct, ok := r.addLocal(t).ClaudeAccounts["team-a"]
	if !ok {
		t.Errorf("claude_accounts.team-a was not declared")
	}
	if len(acct.AllowDataTo) != 0 {
		t.Errorf("claude_accounts.team-a.allow_data_to = %v, want none: an account carries no list", acct.AllowDataTo)
	}
	if len(writes.created)+len(writes.added) == 0 {
		t.Errorf("the owner's token was not stored")
	}
	if strings.Contains(out, "agent session") {
		t.Errorf("the owner read the agent refusal:\n%s", out)
	}
}
