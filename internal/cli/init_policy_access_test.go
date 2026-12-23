package cli

//fugaro:labels init

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// init_policy_access_test.go is the policy stage's access gate (#5825): a
// caller the roles refuse gets the release's migration of the published node
// and the mobile constants, never anything from their own local config.

const (
	policyGateOperator = "user:operator@example.com"
	policyGateAdmin    = "user:admin@example.com"
)

// policyGateRig is a migration rig whose installation has roles (an operator
// and an admin, from its own config's two lists) and whose caller is member.
func policyGateRig(t *testing.T, f *projectFixture, member string) *migrationRig {
	t.Helper()
	setConfig(t, f, func(s string) string {
		// The fixture's config is version 1: launchers are operators, operators admins.
		return s + "terraform:\n  launchers: ['" + policyGateOperator + "']\n  operators: ['" + policyGateAdmin + "']\n"
	})
	userPairAs(t, member)
	return newMigrationRig(t, f, &initOptions{})
}

// publishedRaw is the node at the shared path as JSON bytes.
func publishedRaw(t *testing.T, f *projectFixture) []byte {
	t.Helper()
	raw, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func nodeCarries(t *testing.T, raw []byte, key string) bool {
	t.Helper()
	b, found, err := jsonMember(raw, key)
	return err == nil && found && !projectpolicy.IsNull(b)
}

// TestUpdatePolicyStageMigratesForACallerTheRolesRefuse: the node is migrated
// and carries the mobile constants, the caller's budget edit is not published,
// and the stage warns once and returns no error.
func TestUpdatePolicyStageMigratesForACallerTheRolesRefuse(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 9}}))
	h := policyGateRig(t, f, policyGateOperator)

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a refused caller failed the stage: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d, want %d:\n%s", got, projectpolicy.Version, out)
	}
	raw := publishedRaw(t, f)
	for _, key := range []string{mobileKey, projectpolicy.MobileCrashReportsKey} {
		if !nodeCarries(t, raw, key) {
			t.Errorf("the migrated node carries no %s", key)
		}
	}
	if p := publishedPolicy(t, f); p.Budget.PerRunUSD != 9 {
		t.Errorf("the refused caller's budget was published: per_run_usd = %v", p.Budget.PerRunUSD)
	}
	if strings.Count(out, "warning: ") != 1 || !strings.Contains(out, "you are not a project admin") || !strings.Contains(out, "ask a project admin to publish them") {
		t.Errorf("no single warning carrying the gate's refusal:\n%s", out)
	}
	if err := h.s.Verify(context.Background()); err != nil {
		t.Errorf("verify after the migration-only write: %v", err)
	}
}

// TestUpdatePolicyStageRefusedCallerPublishesNothingDerived: the members a
// migration derives from the local config stay out of a refused caller's write.
func TestUpdatePolicyStageRefusedCallerPublishesNothingDerived(t *testing.T) {
	for name, tc := range map[string]struct{ extra, key string }{
		"accounts":            {"", accountsKey},
		"bitbucket_api_roots": {"bitbucket_api_roots: [https://api.bitbucket.example/2.0]\n", bitbucketAPIRootsKey},
		"bitbucket_token":     {"", bitbucketTokenKey},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFixture(t, tc.extra)
			f.db.Set(projectpolicy.PathShared(), v3Node(nil))
			h := policyGateRig(t, f, policyGateOperator)
			if out, err := h.apply(t, true); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
				t.Fatalf("the node is version %d, want %d", got, projectpolicy.Version)
			}
			if nodeCarries(t, publishedRaw(t, f), tc.key) {
				t.Errorf("the refused caller's write carries %s from their local config", tc.key)
			}
		})
	}
}

// TestUpdatePolicyStageRefusedCallerWritesNothingWhenABlockIsNeeded: a node
// whose allow-list reaches Bitbucket and carries no token block is left as it
// is, judged from the node alone (the fixture's config would derive a block).
func TestUpdatePolicyStageRefusedCallerWritesNothingWhenABlockIsNeeded(t *testing.T) {
	node := func() map[string]any {
		return v3Node(map[string]any{"allow_repos": []string{"github/acme/app", "bitbucket/acme/other"}})
	}
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), node())
	h := policyGateRig(t, f, policyGateOperator)
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Fatalf("the node was written (version %d) without the block its allow-list needs:\n%s", got, out)
	}
	if strings.Count(out, "warning: ") != 1 || !strings.Contains(out, "left as it is") {
		t.Errorf("no single warning saying the node is left:\n%s", out)
	}
	if err := h.s.Verify(context.Background()); err != nil {
		t.Errorf("verify after writing nothing: %v", err)
	}

	// A derived member is a loosening, so the admin needs a terminal.
	fakeTerminal(t)
	f = newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), node())
	h = policyGateRig(t, f, policyGateAdmin)
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !nodeCarries(t, publishedRaw(t, f), bitbucketTokenKey) {
		t.Error("a project admin's migration did not carry the derived block")
	}
}

// TestUpdatePolicyStageReseedIsGated: a re-seed carrying a migration writes,
// for a refused caller, the migration alone; the local file is not re-seeded
// and records no generation.
func TestUpdatePolicyStageReseedIsGated(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 9}}))
	blockBudgetConfig(t, f)
	h := policyGateRig(t, f, policyGateOperator)

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d, want %d", got, projectpolicy.Version)
	}
	raw := publishedRaw(t, f)
	for _, key := range []string{accountsKey, bitbucketTokenKey} {
		if nodeCarries(t, raw, key) {
			t.Errorf("the gated re-seed's write carries %s from the local config", key)
		}
	}
	file := readFileString(t, f.path)
	if strings.Contains(out, "re-seeded") || !strings.Contains(file, "per_run_usd: 5") {
		t.Errorf("the refused caller's file was re-seeded:\n%s", out)
	}
	if !strings.Contains(file, "policy_generation: etag-from-an-earlier-publish") {
		t.Errorf("the file's generation moved, so its older keys would read as the node's own:\n%s", file)
	}
}

// TestUpdatePolicyStagePublishesForAProjectAdmin: an admitted caller's edit and
// derived members land as before.
func TestUpdatePolicyStagePublishesForAProjectAdmin(t *testing.T) {
	fakeTerminal(t)
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 9}}))
	h := policyGateRig(t, f, policyGateAdmin)

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p := publishedPolicy(t, f); p.Budget.PerRunUSD != 5 {
		t.Errorf("the admin's budget was not published: per_run_usd = %v", p.Budget.PerRunUSD)
	}
	if !nodeCarries(t, publishedRaw(t, f), accountsKey) {
		t.Error("the admin's write carries no derived accounts block")
	}
	if strings.Contains(out, "warning: ") {
		t.Errorf("a warning for an admitted caller:\n%s", out)
	}
}

// TestUpdatePolicyStageSkipLineNamesUpdate: the one line carries the gate's
// own cause and names fugaro update as what finishes it.
func TestUpdatePolicyStageSkipLineNamesUpdate(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"allow_repos": []string{"bitbucket/acme/other"}}))
	setConfig(t, f, func(s string) string {
		return s + "terraform:\n  operators: ['" + policyGateAdmin + "']\n"
	})
	settingsAccessCallerFails(t)
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "warning: ") {
			line = l
		}
	}
	if !strings.Contains(line, "the caller could not be read") || !strings.HasSuffix(line, " update migrates it") || strings.Contains(line, "nothing was written") {
		t.Errorf("the skip line does not carry the gate's cause and name update:\n%s", out)
	}
}

// policyGateManaged is a managed project's update in a coding agent's session
// whose caller holds only an operator grant.
func policyGateManaged(t *testing.T, node map[string]any) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	accessAs(t, db, policyGateOperator,
		projectGrant(accessMember(t, policyGateOperator), accesslib.RoleOperator),
		projectGrant(accessMember(t, policyGateAdmin), accesslib.RoleAdmin))
	db.Set(projectpolicy.PathShared(), node)
	return r, db
}

// policyRecords are the admission records of the policy step.
func policyRecords(t *testing.T, r *initRig) []managedmode.AuditRecord {
	t.Helper()
	var out []managedmode.AuditRecord
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "not behind the published node") {
				out = append(out, rec)
				break
			}
		}
	}
	return out
}

// TestUpdatePolicyStageRefusedCallerUnderTheManagedGate: the managed gate
// judges and records only the document that lands. A node left as it is
// leaves no admission; a migration-only cut records that document's digest.
func TestUpdatePolicyStageRefusedCallerUnderTheManagedGate(t *testing.T) {
	t.Run("nothing written", func(t *testing.T) {
		r, db := policyGateManaged(t, v3Node(map[string]any{"allow_repos": []string{"github/acme/app", "bitbucket/acme/other"}}))
		out, errOut, err := executeStdin(t, "", "update")
		if err != nil {
			t.Fatalf("%v\n%s%s", err, out, errOut)
		}
		if v := nodeVersionOn(t, db); v != 3 {
			t.Errorf("the node is version %d, want it left at 3", v)
		}
		if recs := policyRecords(t, r); len(recs) != 0 {
			t.Errorf("an admission was recorded for a step that wrote nothing: %+v", recs)
		}
	})
	t.Run("migration only", func(t *testing.T) {
		node := v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 9}})
		raw, err := json.Marshal(node)
		if err != nil {
			t.Fatal(err)
		}
		want := (&policyMigration{moved: raw, raw: raw, from: 3}).withoutEdit()
		if want == nil {
			t.Fatal("the fixture's node has no migration-only write")
		}
		r, db := policyGateManaged(t, node)
		out, errOut, err := executeStdin(t, "", "update")
		if err != nil {
			t.Fatalf("%v\n%s%s", err, out, errOut)
		}
		if v := nodeVersionOn(t, db); v != projectpolicy.Version {
			t.Errorf("the node is version %d, want %d", v, projectpolicy.Version)
		}
		recs := policyRecords(t, r)
		if len(recs) != 1 || recs[0].PlanDigest != gateDigest(want.moved) {
			t.Errorf("want one record with the digest of the document that landed (%s): %+v", gateDigest(want.moved), recs)
		}
	})
}

// TestUpdatePolicyStageBitbucketNeedIsForANodeBelowTheFloor: from the
// shape-free floor up the migration keeps the node's Bitbucket state, so a
// node admitting "*" with no block is still migrated for a refused caller.
func TestUpdatePolicyStageBitbucketNeedIsForANodeBelowTheFloor(t *testing.T) {
	star := []string{"*"}
	current := currentPolicyNode()
	current["allow_repos"] = star
	delete(current, "bitbucket_token")
	raw, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if policyNodeNeedsDerived(raw, projectpolicy.ShapeFreeFloor) {
		t.Error("a node at the floor admitting * was judged to need a Bitbucket block")
	}
	if !policyNodeNeedsDerived(raw, projectpolicy.ShapeFreeFloor-1) {
		t.Error("a node below the floor admitting * was not judged to need a Bitbucket block")
	}
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"allow_repos": star}))
	h := policyGateRig(t, f, policyGateOperator)
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if v := nodeVersionOn(t, f.db); v != 3 {
		t.Errorf("a version-3 node admitting * with no block was written (version %d)", v)
	}
}

// TestUpdatePolicyStageRefusedCallerLeavesANodeNamingAnAccount: a node naming
// an account with no accounts block needs one, so it is left as it is.
func TestUpdatePolicyStageRefusedCallerLeavesANodeNamingAnAccount(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"default_claude_account": "other"}))
	h := policyGateRig(t, f, policyGateOperator)
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if v := nodeVersionOn(t, f.db); v != 3 {
		t.Errorf("a node naming an account was written without its accounts block (version %d):\n%s", v, out)
	}
}
