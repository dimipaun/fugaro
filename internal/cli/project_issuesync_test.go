package cli

//fugaro:labels orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestProjectIssueSyncOnWritesTheKeyAndOffClearsIt(t *testing.T) {
	f := newProjectFixture(t, "")
	orchestratorNode(t, f, map[string]any{"from_a_newer_writer": map[string]any{"x": 1}})
	setConfig(t, f, func(s string) string { return s + "policy_generation: " + nodeETag(t, f) + "\n" })
	before := len(f.db.Value(projectpolicy.PathShared()).(map[string]any))
	run := func(want string, args ...string) {
		t.Helper()
		out, _, err := execute(t, append([]string{"project", "issue-sync"}, args...)...)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}

	run("issue sync on: acme/app, acme/lib, mirror on", "on", "acme/lib", "Acme/App.git", "acme/app", "--mirror")
	if v, _ := nodeMember(t, f, "issue_sync"); string(v) != `{"github":{"mirror":true,"repos":["acme/app","acme/lib"]}}` {
		t.Fatalf("issue_sync = %s", v)
	}
	if got, want := recordedGeneration(t, f), nodeETag(t, f); got != want {
		t.Errorf("policy_generation = %q, want %q: the next update would re-seed the policy", got, want)
	}
	run("already issue sync on", "on", "acme/app", "acme/lib", "--mirror")

	// The list and the mirror replace what was published.
	run("issue sync on: acme/app\n", "on", "acme/app")
	if v, _ := nodeMember(t, f, "issue_sync"); string(v) != `{"github":{"repos":["acme/app"]}}` {
		t.Fatalf("issue_sync = %s", v)
	}

	run("issue sync off", "off")
	after := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if _, ok := after["from_a_newer_writer"]; !ok || len(after) != before {
		t.Errorf("the node is not what it was before the key: %v", after)
	}
	run("already issue sync off", "off")
}

func TestProjectIssueSyncRefusesABadName(t *testing.T) {
	f := newProjectFixture(t, "")
	orchestratorNode(t, f, nil)
	for _, args := range [][]string{{"on"}, {"on", "https://github.com/acme/app"}} {
		if out, _, err := execute(t, append([]string{"project", "issue-sync"}, args...)...); err == nil {
			t.Errorf("%v was accepted:\n%s", args, out)
		}
	}
	if v, ok := nodeMember(t, f, "issue_sync"); ok {
		t.Errorf("a refused write left issue_sync = %s", v)
	}
}

// TestManagedGateKeepsIssueSyncTheOwners: no rule of the gate judges the key, so
// a session's write is refused and the owner's is made.
func TestManagedGateKeepsIssueSyncTheOwners(t *testing.T) {
	f := newManagedPolicyFixture(t, "")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	_, _, err := execute(t, "project", "issue-sync", "on", "acme/app")
	if err == nil {
		t.Fatal("a session's write was admitted")
	}
	gateRefusal(t, err, policyUnjudgedRule)
	if p := f.policyOf(t); p.IssueSync != nil {
		t.Fatalf("a refused write published %+v", p.IssueSync)
	}
	t.Setenv("CLAUDECODE", "")
	if out, _, err := execute(t, "project", "issue-sync", "on", "acme/app"); err != nil {
		t.Fatalf("the owner's write was refused: %v\n%s", err, out)
	}
	if p := f.policyOf(t); p.IssueSync == nil {
		t.Error("the owner's write published no issue_sync")
	}
}

func TestSettingsSetIssueSyncNamesTheCommand(t *testing.T) {
	settingsWriteHome(t)
	_, _, err := execute(t, "settings", "set", "issue_sync", "acme/app")
	if err == nil || !strings.Contains(err.Error(), "fugaro project issue-sync") {
		t.Fatalf("err = %v, want it to name fugaro project issue-sync", err)
	}
}

// TestRunningDaemonFollowsIssueSync: a change reaches a running daemon on its
// next policy read, and an unchanged one keeps the Runner that holds the
// per-repository cadence (D2742).
func TestRunningDaemonFollowsIssueSync(t *testing.T) {
	f := newIssueFixture(t)
	d, _ := f.daemon(t)
	f.open(t, d)
	ctx := context.Background()
	if d.tick.Issues.Set() {
		t.Fatal("the daemon starts with issue seams, so this test proves nothing")
	}
	publishIssueSync(t, f, true)
	d.refreshCaps(ctx)
	if !d.tick.Issues.Set() {
		t.Fatal("a published issue_sync did not reach the running daemon")
	}
	runner := d.tick.Issues.Sync
	d.refreshCaps(ctx)
	if d.tick.Issues.Sync != runner {
		t.Error("an unchanged issue_sync rebuilt the sync, which forgets its cadence")
	}
	f.db.DenyRead(projectpolicy.PathRulesMarker())
	d.refreshCaps(ctx)
	if d.tick.Issues.Sync != runner {
		t.Error("a policy that could not be read changed the sync")
	}
	f.db.DenyRead("")
	publishPolicy(t, f.launchBudgetFixture, `{"version":16}`)
	d.refreshCaps(ctx)
	if d.tick.Issues.Set() {
		t.Error("a cleared issue_sync is still read")
	}
}
