package cli

//fugaro:labels project

// project_publish_no_tie_test.go is I1's publish half over the state the
// previous release left: a config that named an account on a repository
// (`repos.<r>.claude_accounts`) beside the account's own record. That list is
// the tie the plan removes — it added nothing to the account's reach (F10) — and T9
// folds it away on the next write.
//
// The acceptance is one line of the command's output: a publish prints no pair.
// TestPublishPrintsNoRepositoryAccountPair pins that over a node of this
// release; this file pins it over the project an operator actually upgrades,
// and adds the half that one cannot: what the retired list no longer does — the
// repository that named the account does not publish a reach for it.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// noTiePublishYAML is the account half of the previous release's config: the
// account's own record covers acme/app, which is what the release behind
// mirrored onto the node (D3801). The repository half — the same repository
// naming the account — is written by the test, because the fixture's repos block
// is not where an extra list goes.
const noTiePublishYAML = "claude_accounts:\n" +
	"  ops: { allow_data_to: [acme/app] }\n"

// tieTheRepositoryToTheAccount spells the previous release's repository list:
// the `claude_accounts` key the parse folds away and the update counts off the
// bytes (D3806, T9). It rewrites the fixture's own repos entry, so a change to
// the entry makes this test fail loudly rather than publish an untied project.
func tieTheRepositoryToTheAccount(t *testing.T, f *projectFixture) {
	t.Helper()
	const entry = "  acme/app: { provider: github, workflows: [web] }"
	const tied = "  acme/app: { provider: github, workflows: [web], claude_accounts: [ops] }"
	rewriteProjectExtra(t, f, entry, tied)
}

// TestNoTiePublishPrintsNoPairOverTheRetiredList: the project an operator
// upgrades, published once. The retired repository list is gone from the config
// the parse produced, the publish prints no `admits ` line and no line pairing
// an account with a repository, and the account prints the count its own record
// earns — the reach of acme/app alone, which the repository list does not
// change.
func TestNoTiePublishPrintsNoPairOverTheRetiredList(t *testing.T) {
	f := newProjectFixture(t, noTiePublishYAML)
	tieTheRepositoryToTheAccount(t, f)

	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	if strings.Contains(out, "admits ") {
		t.Errorf("the publish prints a per-repository admission line:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "account ") && strings.Contains(line, "acme/app") {
			t.Errorf("the publish prints a repository beside an account: %q\n%s", line, out)
		}
	}
	if n := strings.Count(out, "account ops: 1 repositories"); n != 1 {
		t.Errorf("the publish prints the account's count %d times, want exactly once: the account's own record reaches acme/app, and the retired list adds nothing:\n%s", n, out)
	}
	// The reach is the account's own record's: the repository that named it does
	// not widen it, which is the half of the tie the publish must not carry into
	// the node.
	p := publishedPolicy(t, f)
	if got := p.Accounts["ops"].Reach(); len(got) != 1 || got[0] != "github/acme/app" {
		t.Errorf("accounts.ops reads as %v, want the account's own repository alone: the repository's claude_accounts list must add nothing to it", got)
	}
}

// TestNoTiePublishDropsTheRetiredListIntoNoReach: the same project with the
// account's own record EMPTY, which is the state the tie existed to hide — the
// account's whole reach was the repository that named it.
//
// Publishing it prints no pair and no count line at all: the account reaches
// nothing, and R4b leaves it out of the node rather than publishing an empty
// list the release behind refuses whole. What the repository's list must not do
// is put the account back on the node.
func TestNoTiePublishDropsTheRetiredListIntoNoReach(t *testing.T) {
	const emptyAccountYAML = "claude_accounts:\n" +
		"  ops: { allow_data_to: [] }\n"
	f := newProjectFixture(t, emptyAccountYAML)
	tieTheRepositoryToTheAccount(t, f)

	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	if strings.Contains(out, "account ops") {
		t.Errorf("the publish prints a line for an account that reaches nothing: the tie's repository list used to give it a reach, and it is dropped:\n%s", out)
	}
	raw, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"ops"`) {
		t.Errorf("the node carries the account the tie gave a reach to: the repository's own list puts no account back on the node:\n%s", raw)
	}
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(f.db.Value(projectpolicy.PathRepo(slug)))
	if err != nil {
		t.Fatal(err)
	}
	// The child may exist (the project's default accounts); it must not name ops.
	if strings.Contains(string(b), `"ops"`) {
		t.Errorf("the child at %s admits the account: the repository's own claude_accounts list authors no admission (T2, R1): %s", projectpolicy.PathRepo(slug), b)
	}
}
