package cli

//fugaro:labels update

// update_no_tie_test.go is I1's end-to-end half over the installation the plan
// removes the tie from: the state the previous release left behind, updated
// with one `fugaro update` and nothing else.
//
// That state is four facts at once, and the acceptance names them in one
// sentence: the published node's accounts carry the allow_repos MIRROR alone
// (D3801), the per-repository children a release behind wrote are still under
// config/policy/repos/$slug, the local config still names an account on a
// repository (`repos.<r>.claude_accounts`, the list T9 folds away), and a run of
// the project's repository is in flight across the update.
//
// The tie is the repository-level list that named an account; it added nothing
// the account's own record lacked (F10). This test reads the two halves the owner's rule turns on: the
// account's own record is the whole of its reach, so the run keeps the account
// it was launched against — and upgrading is one command that asks the operator
// nothing about any of it.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// noTieNode is the node the release behind published for this project: the
// account's own record's reach as the MIRROR alone, under the member that
// release could read (D3801, R6), and the account's own list nowhere — a node
// this binary reads through Reach and a release behind reads directly.
func noTieNode() map[string]any {
	n := currentNode()
	n["accounts"] = map[string]any{
		"ops": map[string]any{"allow_repos": []string{"github/acme/app"}},
	}
	return n
}

// noTieChild plants the repository's own node as the release behind wrote it:
// the accounts that release admitted to the repository, under the member it
// spelled. No reader of this release makes one (T2, R1) and this release still
// writes them; an installation that has not updated holds one, which is what
// makes the state the acceptance names and not a state this release can reach.
func noTieChild(t *testing.T, r *convergeRig) {
	t.Helper()
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	r.db.Set(projectpolicy.PathRepo(slug), map[string]any{
		"credentials": map[string]any{"accounts": []string{"ops"}},
	})
}

// tieTheAccountToTheRepository writes the previous release's local config: the
// account's own record, which is what the release behind mirrored onto the node,
// and the repository that named the account as well — the list that added
// nothing to its reach and that T9 folds away on the next write (D3806).
//
// Both halves are the file's own bytes: the file the run reads is the
// installation's copy under XDG (the rig clears FUGARO_CONFIG), and the second
// half is the key the parse folds away, which the update counts off the bytes
// before it parses. It returns the file it wrote, so the test can hold its own
// assertion to a file that really carried the key.
func tieTheAccountToTheRepository(t *testing.T) string {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(b)
	const entry = `  acme/app: { provider: github, workflows: [app, api], github_app_id: "12345" }`
	const tied = `  acme/app: { provider: github, workflows: [app, api], github_app_id: "12345", claude_accounts: [ops] }`
	if !strings.Contains(cfg, entry) {
		t.Fatalf("the rig's repos entry is not the one this ties an account to:\n%s", cfg)
	}
	cfg = strings.Replace(cfg, entry, tied, 1) +
		"claude_accounts:\n  ops: { allow_data_to: [acme/app] }\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// TestNoTieUpdateConvergesTheTiedInstallation is the acceptance: the
// installation above reaches this release with one `fugaro update`, the run in
// flight keeps its account, and nothing about any of it is asked.
//
// The run is a real one — its budget session registered, its record in the runs
// bucket, both written by the previous release — so "the run keeps its account"
// is read off the two documents the run itself holds: its record still reads
// running, and the node still admits the repository its own record names, at the
// account the mirror names. `TestUpdateLeavesARunInFlightRunning` is what pins
// the other half of that claim — that every write the run makes afterwards still
// lands — over a node of this release; this test's subject is the shape the tie
// left behind.
func TestNoTieUpdateConvergesTheTiedInstallation(t *testing.T) {
	r := newConvergeRig(t, noTieNode())
	noTieChild(t, r)
	tied := tieTheAccountToTheRepository(t)
	run := startRunInFlight(t, r)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	// The tie is gone from the config the run wrote, and what the run says about
	// it is a statement with the count (D3806). The check is read off the repos
	// block, because the update writes the file with Config.Marshal: the inline
	// list the fixture wrote comes back block-styled, so the key is recognisable
	// only as a line of the repositories, never as the literal the fixture wrote.
	// The fixture's own bytes are held to carrying the key first, so this
	// assertion cannot pass over a file that never had it.
	cfg := readFileString(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml"))
	if !strings.Contains(reposBlock(tied), "claude_accounts") {
		t.Fatalf("the config the run read names no account on a repository, so the assertion below would hold whatever the update did:\n%s", tied)
	}
	if strings.Contains(reposBlock(cfg), "claude_accounts") {
		t.Errorf("one update left the retired repository-level list in the config:\n%s", cfg)
	}
	if !strings.Contains(out, "claude_accounts dropped from 1 repository") {
		t.Errorf("the update dropped the retired list with no count line:\n%s", out)
	}
	// Nothing is asked. The retire is a statement with a count and never a
	// question, and no stage of the run asks one at all: the harness's own
	// reading of a question in a run's output (askedSomething,
	// closedStdinQuestion) finds none here, which is the acceptance's "nothing
	// is asked" over the installation the tie leaves behind.
	if askedSomething(out) {
		t.Errorf("the update asked the person something, and an upgrade asks nothing (D1540):\n%s", out)
	}

	// The child of the previous release is still on the database and still
	// admits the account: a workspace service a release behind reads it to
	// decide which accounts a repository's run may be handed, so a child that
	// vanished or emptied would fail that member's pool closed while the run in
	// flight holds it (D3801). The run stays silent about it (D3803).
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	child := r.db.Value(projectpolicy.PathRepo(slug))
	if child == nil {
		t.Fatalf("the update took %s away, and the children stay through this release: a workspace service a release behind reads them (D3801)", projectpolicy.PathRepo(slug))
	}
	raw, err := json.Marshal(child)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"ops"`) {
		t.Errorf("the child at %s no longer admits ops, the account the run in flight is launched against: %s", projectpolicy.PathRepo(slug), raw)
	}
	// The run says nothing about the child (D3803): no line of it prints the
	// account beside the repository the child admits it to. The per-repository
	// line D3803 forbids is the publish's `admits <slug>: <accounts>`; the update
	// does print `admits <repo>` for a PROFILE it writes, which is that profile's
	// own allow_repos and names no account.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "admits ") && strings.Contains(line, "ops") {
			t.Errorf("the update prints the account beside a repository (%q), and the child stays silent (D3803):\n%s", line, out)
		}
	}

	// The run keeps its account: the account's own record's reach is still on
	// the node, read the way both a release behind and this one read it, so a
	// call for the run's repository still resolves to an account.
	node := convergeNode(t, r)
	acct, ok := node.Accounts["ops"]
	if !ok {
		t.Fatalf("the update took the account off the node: the run in flight is launched against it, and the reach is the account's own record's\n%s", out)
	}
	if got := acct.Reach(); len(got) != 1 || got[0] != "github/acme/app" {
		t.Errorf("accounts.ops reads as %v after the update, want the account's own repository: the run in flight keeps the account it was launched against", got)
	}
	if !strings.Contains(out, "1 run in flight") {
		t.Errorf("the update did not name the run it applied beside:\n%s", out)
	}
	// And the run's own record is the one it bootstrapped with: no step of an
	// update has a hand on a run's record, so it still reads running, in the
	// stage it started in, for the repository the node above still admits.
	rec, err := run.store.ReadRecord(context.Background())
	if err != nil {
		t.Fatalf("reading the run's record after the update: %v", err)
	}
	if rec.Status != runstore.StatusRunning || rec.Repo != "acme/app" {
		t.Errorf("the run's record reads %+v after the update, want it still running for acme/app: the update waits for no run and changes nothing it holds", rec)
	}
}
