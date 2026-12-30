package cli

//fugaro:labels init

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/settings"
)

// policyHookRun runs the after-write hook for a policy key: the screen is what
// the person reads and the log what the run kept beside it.
func policyHookRun(t *testing.T) (screen, log string, err error) {
	t.Helper()
	cmd, out, errOut := afterWriteSplit(t)
	err = publishAfterWrite(t.Context(), cmd, afterWriteChange{Key: "orchestrator.max_running", Store: settings.StoreLocal})
	return out.String() + errOut.String(), afterWriteLogs(t), err
}

// plainPolicyWrite is a node whose only difference from the local config is
// the version, so the publish is a migration and no widening.
func plainPolicyWrite(t *testing.T) {
	t.Helper()
	_, db := afterWriteFixture(t)
	db.Set(projectpolicy.PathShared(), rigDerived(v3Node(map[string]any{
		"budget":       map[string]any{"mode": "enforce", "per_run_usd": 5, "max_run_tokens": 100000},
		"orchestrator": map[string]any{"max_running": 7},
	})))
}

// rigDerived gives a node what a publish derives from afterWriteFixture's
// config (one Bitbucket repository, no providers).
func rigDerived(n map[string]any) map[string]any {
	reach := map[string]any{"allow_repos": []string{"bitbucket/acme/sandbox"}}
	n["accounts"] = map[string]any{config.AnthropicKeyAccount: reach, config.ProviderKeyAccount: reach}
	n["bitbucket_token"] = map[string]any{"allow_repos": []string{"bitbucket/acme/sandbox"}, "proxy": true}
	delete(n, "providers")
	return n
}

// derivedV3Node is v3Node holding what a publish derives from the fixture's
// config, so only the migration differs.
func derivedV3Node(extra map[string]any) map[string]any {
	n := v3Node(extra)
	n["accounts"] = fixtureSentinelAccounts()
	n["bitbucket_token"] = map[string]any{"allow_repos": []string{"bitbucket/acme/other"}, "proxy": true}
	n["providers"] = fixtureProviders()
	return n
}

const policyDiffHead = "config/policy/shared: published (version 3)"

func TestPolicyStageAfterAWriteHasNoNote(t *testing.T) {
	plainPolicyWrite(t)
	screen, log, err := policyHookRun(t)
	if err != nil {
		t.Fatalf("the hook failed: %v\n%s", err, screen)
	}
	if strings.Contains(screen, "note:") {
		t.Errorf("a note is on the screen:\n%s", screen)
	}
	if !strings.Contains(log, "note: this rewrites the published policy node") {
		t.Errorf("the note is not in the log:\n%s", log)
	}
}

func TestPolicyStageAfterAWriteLogsItsDiff(t *testing.T) {
	plainPolicyWrite(t)
	screen, log, err := policyHookRun(t)
	if err != nil {
		t.Fatalf("the hook failed: %v\n%s", err, screen)
	}
	if strings.Contains(screen, policyDiffHead) {
		t.Errorf("the diff is on the screen:\n%s", screen)
	}
	if !strings.Contains(log, policyDiffHead) {
		t.Errorf("the diff is not in the log:\n%s", log)
	}
	if !strings.Contains(screen, "policy") {
		t.Errorf("the step line is gone:\n%s", screen)
	}
}

func TestPolicyStageAfterAWriteShowsALoosening(t *testing.T) {
	_, db := afterWriteFixture(t)
	db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"orchestrator": map[string]any{"max_running": 3}}))
	screen, _, err := policyHookRun(t)
	if err == nil {
		t.Fatal("a widening with no terminal published")
	}
	for _, want := range []string{policyDiffHead, "budget.max_run_tokens: 100000 (this machine) -> 0 (published)", "a widening needs a terminal"} {
		if !strings.Contains(screen, want) {
			t.Errorf("the screen does not say %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "note:") {
		t.Errorf("a note is on the screen:\n%s", screen)
	}
}

func TestPolicyStageUnderUpdateIsUnchanged(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), derivedV3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the migration was refused: %v\n%s", err, out)
	}
	for _, want := range []string{policyDiffHead, "note: this rewrites the published policy node"} {
		if !strings.Contains(out, want) {
			t.Errorf("the update does not print %q:\n%s", want, out)
		}
	}
}

// TestPolicyStageAfterAWriteLogsTheManagedNote is the owner's-terminal arm of
// the tail, which the hook (no terminal of its own) never reaches.
func TestPolicyStageAfterAWriteLogsTheManagedNote(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), derivedV3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader(""))
	m, _, err := h.s.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	m.logTo = &log
	m.derivedWarns = []string{"an account is left out of the node"}
	if err := policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, false, true, false, h.s.e.r.conditions(), inflightAsk); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.out.String(), "note:") || strings.Contains(h.out.String(), policyDiffHead) {
		t.Errorf("the note or the diff is on the screen:\n%s", h.out)
	}
	if !strings.Contains(h.out.String(), "an account is left out of the node") {
		t.Errorf("the derivation's warning left the screen:\n%s", h.out)
	}
	if !strings.Contains(log.String(), "note: this rewrites the published policy node") || !strings.Contains(log.String(), policyDiffHead) {
		t.Errorf("the note or the diff is not in the log:\n%s", log.String())
	}
}

// A pool no run can be served by is named on the screen even when the diff is
// in the log (D2608).
func TestPolicyStageAfterAWriteNamesThePoolTheNodeCannotCarry(t *testing.T) {
	r, db := afterWriteFixture(t)
	r.appendConfig(t, "pools:\n  - { name: acme-loose, members: [vertex] }\n")
	db.Set(projectpolicy.PathShared(), rigDerived(staleBudgetNode()))
	screen, log, err := policyHookRun(t)
	if err != nil {
		t.Fatalf("the hook failed: %v\n%s", err, screen)
	}
	const line = "craft_pools acme-loose not published: owner is required"
	if !strings.Contains(screen, line) {
		t.Errorf("the screen does not name the pool:\n%s", screen)
	}
	if !strings.Contains(log, line) {
		t.Errorf("the log does not hold the pool line:\n%s", log)
	}
	if strings.Contains(screen, "note:") {
		t.Errorf("a note is on the screen:\n%s", screen)
	}
}

func TestPolicyStageAfterAWriteKeepsWhatTheMapMigrationDrops(t *testing.T) {
	var screen, log strings.Builder
	m := &policyMigration{
		moved:   []byte("{}"),
		changes: []projectpolicy.Change{{From: 1, To: 2, Note: "republishing is still yours"}},
		dropped: []string{"repo_images: dropped github/acme/gone"},
		logTo:   &log,
	}
	m.show(&screen)
	for _, want := range []string{"dropped github/acme/gone", "republishing is still yours"} {
		if !strings.Contains(screen.String(), want) {
			t.Errorf("the screen does not keep %q:\n%s", want, screen.String())
		}
	}
}

// managedV3Node is a version-3 node in step with updateBudgetRig's config, so
// only the migration differs.
func managedV3Node(more ...string) map[string]any {
	return convergeDerived(v3Node(nil), more...)
}

// convergeDerived gives a node what a publish derives from updateBudgetRig's
// config, plus more (the repositories a richer rig lists).
func convergeDerived(n map[string]any, more ...string) map[string]any {
	n = rigDerived(n)
	reach := map[string]any{"allow_repos": append([]string{"bitbucket/acme/sandbox"}, more...)}
	n["accounts"] = map[string]any{config.AnthropicKeyAccount: reach, config.ProviderKeyAccount: reach}
	n["job_shapes"] = map[string]any{"standard": map[string]any{"cpu": 4, "memory": "8Gi"}}
	n["verifier_accounts"] = []string{"fugaro-verifier@proj-1234.iam.gserviceaccount.com"}
	return n
}
