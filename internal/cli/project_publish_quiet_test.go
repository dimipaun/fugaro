package cli

//fugaro:labels project

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// accountIdleYAML is accountAdmissionsYAML with a third account that reaches no
// repository: its own allow_data_to is empty. It is the state R4b is about — an
// emptied account — and the node must not carry it, because the release behind
// refuses an empty allow_repos node-wide and every run in flight, the
// credentials service and every older CLI would lose the whole policy over it.
const accountIdleYAML = "claude_accounts:\n" +
	"  ops: { allow_data_to: [acme/app] }\n" +
	"  spare: { allow_data_to: [acme/app] }\n" +
	"  idle: { allow_data_to: [] }\n" +
	"profiles:\n" +
	"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops, spare], allow_repos: [\"github/acme/app\"] }\n"

// TestPublishPrintsNoRepositoryAccountPair — THE RED STEP — is D3803 and F14,
// end to end through the command an operator runs: publishing a project whose
// two accounts both admit one repository prints no line that pairs a repository
// with an account, and no per-repository `admits <slug>` line at all.
//
// What it prints about an account is one COUNT line, `account NAME: N
// repositories`: the number is what says a reach changed, and the repositories
// themselves are `fugaro accounts ls NAME`'s to print. A publish that named them
// is the tie the spec removes (a run's output, and this one is pasted into
// issues, would carry the project's credential map), and the count is the half
// that still shows an operator their reach grew.
//
// The mutation is the release behind's line: print `admits <slug>: ops, spare`
// per repository (and `account NAME: allow_repos github/acme/app` in the diff),
// which this test fails on twice — the `admits ` assertion and the pair.
func TestPublishPrintsNoRepositoryAccountPair(t *testing.T) {
	newProjectFixture(t, accountAdmissionsYAML)
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	if strings.Contains(out, "admits ") {
		t.Errorf("the publish prints a per-repository admission line:\n%s", out)
	}
	// No line carries a repository beside an account. The summary row names the
	// accounts and no repository, so the check is per line and on the pair: a
	// line holding both is the shape D3803 forbids, whatever it calls itself.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "account ") && strings.Contains(line, "acme/app") {
			t.Errorf("the publish prints a repository beside an account: %q\n%s", line, out)
		}
	}
	// And each account prints its count, once: the reach of this fixture is one
	// repository for each of the two, and a publish that printed nothing about
	// the block would leave a changed reach unread (D3803's own reason for the
	// line).
	for _, want := range []string{"account ops: 1 repositories", "account spare: 1 repositories"} {
		if n := strings.Count(out, want); n != 1 {
			t.Errorf("the publish prints %q %d times, want exactly once:\n%s", want, n, out)
		}
	}
}

// TestPublishWritesMirrorAndChildren: what a release N publish writes about the
// accounts and about the children, which are two documents with two readers.
//
// The accounts block carries the allow_repos MIRROR alone (D3801, R4b): the
// release behind decodes an account entry strictly and knows only allow_repos,
// so an allow_data_to written now costs every run in flight, the credentials
// service and every older CLI the whole policy. The account's own list is what
// the mirror mirrors — the two cannot drift (NewAccount) — and the release after
// this one writes allow_data_to and drops the mirror with the Version bump
// (D3802). An emptied account is left OUT of the block rather than published
// with an empty list, for the same reason: the release behind refuses an empty
// allow_repos node-wide.
//
// The children are still written, under config/policy/repos/$slug, and still
// hold the account NAMES only (O4): a workspace service a release behind reads
// them to decide which accounts a repository's run may be handed, and a
// repository no account admits gets none. Nothing about them is printed
// (D3803), which TestPublishPrintsNoRepositoryAccountPair holds.
func TestPublishWritesMirrorAndChildren(t *testing.T) {
	f := newProjectFixture(t, accountIdleYAML)
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	raw, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Accounts map[string]map[string]json.RawMessage `json:"accounts"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// Every entry carries the mirror and never the new field, and the emptied
	// account is not one of them. The two sentinels of the account axis are
	// entries of the block in their own right (D3804), so the check is over
	// every entry the node carries rather than over the two accounts alone.
	for name, entry := range doc.Accounts {
		if _, ok := entry["allow_repos"]; !ok {
			t.Errorf("accounts.%s carries no allow_repos mirror, so the release behind reads no reach for it: %v", name, entry)
		}
		if _, ok := entry["allow_data_to"]; ok {
			t.Errorf("accounts.%s carries allow_data_to, which the release behind refuses whole: %v", name, entry)
		}
	}
	for _, name := range []string{"ops", "spare"} {
		if _, ok := doc.Accounts[name]; !ok {
			t.Fatalf("the published node carries no account %s:\n%s", name, raw)
		}
	}
	if _, ok := doc.Accounts["idle"]; ok {
		t.Errorf("the emptied account is on the node: the release behind refuses an empty allow_repos node-wide, so publishing one costs every run in flight the policy:\n%s", raw)
	}
	// The mirror is the account's own list, qualified with the provider of the
	// repository's own repos entry: reading it back through Reach is the
	// release-behind reader's own path (R6).
	p := publishedPolicy(t, f)
	for _, name := range []string{"ops", "spare"} {
		if got := p.Accounts[name].Reach(); len(got) != 1 || got[0] != "github/acme/app" {
			t.Errorf("accounts.%s reads as %v, want the account's own repository qualified by its repos entry's provider", name, got)
		}
	}
	// The children: acme/app's, exactly the account names and the axis's two
	// non-account values (the provider key serves every repository, and the
	// project's own key reaches them by default), and none for the emptied
	// account. A repository no account and no sentinel admits gets no child.
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(f.db.Value(projectpolicy.PathRepo(slug)))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), `{"credentials":{"accounts":["anthropic-api-key--project","ops","provider-key--project","spare"]}}`; got != want {
		t.Errorf("the child at %s is %s, want %s (the account names only, which is what a workspace service a release behind reads)", projectpolicy.PathRepo(slug), got, want)
	}
	if strings.Contains(string(b), "idle") {
		t.Errorf("the child at %s admits the emptied account: %s", projectpolicy.PathRepo(slug), b)
	}
}

// accountSwapAppYAML and accountSwapOtherYAML are the same project with one
// account's reach moved from one of the fixture's repositories to the other. No
// profile names the account, so the whole of its reach is its own allow_data_to
// and the move is the only difference between the two files.
const accountSwapAppYAML = "claude_accounts:\n" +
	"  ops: { allow_data_to: [acme/app] }\n"

const accountSwapOtherYAML = "claude_accounts:\n" +
	"  ops: { allow_data_to: [acme/other] }\n"

// TestPublishMarksAReachThatMovedAtTheSameCount: the count line is the half of
// D3803 that still shows an operator their reach changed, and a reach can change
// without its count moving. An account that stops admitting one repository and
// starts admitting another reaches exactly as many repositories — and one of
// them is a repository it could not reach before, which is a widening — so a
// diff keyed on the count alone prints nothing about the account whose reach
// moved, in the one place the operator reads it.
//
// The comparison is therefore the account's own Reach() sets, and a set that
// changed at the same size is printed marked as changed. What is printed is
// still the count and never the repositories (F14): the marker says a reach
// moved, not which repositories it moved over — the list is `fugaro accounts ls
// NAME`'s to print, and a line that named them is the tie this task removes.
func TestPublishMarksAReachThatMovedAtTheSameCount(t *testing.T) {
	f := newProjectFixture(t, accountSwapAppYAML)
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	rewriteProjectExtra(t, f, accountSwapAppYAML, accountSwapOtherYAML)
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	if !strings.Contains(out, "~ account ops: 1 repositories (changed)") {
		t.Errorf("the diff says nothing about the account whose reach moved from acme/app to acme/other:\n%s", out)
	}
	// Still a count: the line that marks the move pairs the account with no
	// repository, like every other line of the diff.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "account ") && (strings.Contains(line, "acme/app") || strings.Contains(line, "acme/other")) {
			t.Errorf("the diff prints a repository beside an account: %q\n%s", line, out)
		}
	}
	// The move is the widening the line claims: the repository the account
	// reaches now is admitted by it and the one it left is not.
	other, err := task.Slug("bitbucket", "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(f.db.Value(projectpolicy.PathRepo(other)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"ops"`) {
		t.Errorf("the child at %s does not admit ops, so the marked line is not the widening it says: %s", projectpolicy.PathRepo(other), b)
	}
	app, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(f.db.Value(projectpolicy.PathRepo(app))); strings.Contains(string(got), "ops") {
		t.Errorf("the child at %s still admits ops after the move: %s", projectpolicy.PathRepo(app), got)
	}
}
