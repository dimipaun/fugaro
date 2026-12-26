package cli

//fugaro:labels accounts,update

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"gopkg.in/yaml.v3"
)

// emptyPoolUpdate is the update's policy stage and then its effort stage, on one
// engine, as the run orders them.
func emptyPoolUpdate(t *testing.T, f *projectFixture, edit func(*migrationRig)) (string, *initflow.Result) {
	t.Helper()
	out, res, err := emptyPoolRun(t, f, edit)
	if err != nil {
		t.Fatalf("effort stage: %v\n%s", err, out)
	}
	return out + fmt.Sprintf("%+v", res.Stages), res
}

// emptyPoolRun is emptyPoolUpdate for a test that expects the stage to fail.
func emptyPoolRun(t *testing.T, f *projectFixture, edit func(*migrationRig)) (string, *initflow.Result, error) {
	t.Helper()
	fakeTerminal(t)
	h := newMigrationRig(t, f, &initOptions{})
	if edit != nil {
		edit(h)
	}
	e := h.s.e
	e.images, e.policy = newImagesStage(e), h.s
	if _, err := h.apply(t, true); err != nil {
		t.Fatalf("policy stage: %v\n%s", err, h.out.String())
	}
	res, err := initflow.Run(t.Context(), []initflow.Stage{newEffortPublishStage(e)}, e.options())
	return h.out.String(), res, err
}

func routedPoolFixture(t *testing.T, yaml string) *projectFixture {
	t.Helper()
	f := newProjectFixture(t, yaml)
	team := map[string]any{"name": "team", "owner": "o@example.com", "members": []any{"a", "gone"}}
	n := poolNode(team)
	n["model_routing"] = map[string]any{"migrated_release": 2, "pools": []any{team},
		"entries": []any{map[string]any{"match": "claude-*", "chain": []any{map[string]any{"kind": "pool", "pool": "team"}}}}}
	f.db.Set(projectpolicy.PathShared(), n)
	return f
}

const removedGoneYAML = "node_removals:\n  craft_credentials: [gone]\n"

func wantEmptied(t *testing.T, f *projectFixture, out string) {
	t.Helper()
	p := publishedPolicy(t, f)
	if got := publishedPool(t, f, "team").Members; len(got) != 0 {
		t.Errorf("craft_pools members %v, want none\n%s", got, out)
	}
	if p.ModelRouting != nil {
		for _, q := range p.ModelRouting.Pools {
			if q.Name == "team" && len(q.Members) != 0 {
				t.Errorf("model_routing.pools members %v, want none\n%s", q.Members, out)
			}
		}
	}
}

func wantGoneRemoved(t *testing.T, f *projectFixture, out string) {
	t.Helper()
	if slices.ContainsFunc(publishedPolicy(t, f).CraftCredentials, func(c config.Credential) bool { return c.Name == "gone" }) {
		t.Errorf("the removed credential is still published\n%s", out)
	}
	if file := readFileString(t, f.path); strings.Contains(file, "node_removals") {
		t.Errorf("the removal is still recorded:\n%s", file)
	}
}

func TestUpdatePublishesAHeldEmptyPool(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := routedPoolFixture(t, heldPoolYAML+removedGoneYAML)
	out, _ := emptyPoolUpdate(t, f, nil)
	wantEmptied(t, f, out)
	wantGoneRemoved(t, f, out)
	before := nodeETag(t, f)
	if out, _ := emptyPoolUpdate(t, f, nil); nodeETag(t, f) != before {
		t.Errorf("a second update wrote the node\n%s", out)
	}
}

// `accounts rm --no-apply`, then an upgrade: nothing goes out while a reader is
// behind, and the next update after it moved publishes it all.
func TestUpdateAfterAnUnappliedAccountsRm(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := routedPoolFixture(t, heldPoolYAML+removedGoneYAML)
	before := publishedPolicy(t, f)
	out, _ := emptyPoolUpdate(t, f, func(h *migrationRig) { seedInstallationTfvars(t, h.s.e, credentialsImageAt("0.1.0")) })
	if got := publishedPool(t, f, "team").Members; !slices.Equal(got, []string{"a", "gone"}) {
		t.Fatalf("members %v published before the service moved\n%s", got, out)
	}
	if len(publishedPolicy(t, f).CraftCredentials) != len(before.CraftCredentials) {
		t.Errorf("a credential left the node early")
	}
	if !strings.Contains(out, "the emptied pool stays as published: the credentials service runs") {
		t.Errorf("no line says why:\n%s", out)
	}
	out, _ = emptyPoolUpdate(t, f, func(h *migrationRig) { seedInstallationTfvars(t, h.s.e, credentialsImageAt("0.50.0")) })
	wantEmptied(t, f, out)
	wantGoneRemoved(t, f, out)
}

// agentFixture is routedPoolFixture with a second pool, only on the node, that
// lists b, and a recorded removal of b beside gone's.
func agentFixture(t *testing.T) *projectFixture {
	t.Helper()
	f := routedPoolFixture(t, "credentials:\n  - { name: a, type: claude-oauth }\npools:\n  - { name: team, owner: o@example.com }\n"+
		"node_removals:\n  craft_credentials:\n    - gone\n    - b\ncrafts:\n  coder: { effort: high }\n")
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	other := map[string]any{"name": "other", "owner": "o@example.com", "members": []any{"b"}}
	n["craft_pools"] = append(n["craft_pools"].([]any), other)
	table := n["model_routing"].(map[string]any)
	table["pools"] = append(table["pools"].([]any), other)
	f.db.Set(projectpolicy.PathShared(), n)
	return f
}

func TestUpdateInAnAgentSessionPublishesTheEmptyPoolAlone(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := agentFixture(t)
	var gcs *gcpfake.GCS
	var runs string
	out, _ := emptyPoolUpdate(t, f, func(h *migrationRig) {
		// After the rig: the door has its view of the config by then.
		t.Setenv("CLAUDECODE", "1")
		gcs, runs = agentGate(t, h), h.s.e.lc.RunsBucketName()
	})
	wantEmptied(t, f, out)
	recs := auditRecords(t, gcs, runs)
	if len(recs) != 1 || recs[0].Command != "fugaro update" {
		t.Errorf("audit records %+v, want the one admission of the pool patch\n%s", recs, out)
	}
	p := publishedPolicy(t, f)
	if got := publishedPool(t, f, "other").Members; !slices.Equal(got, []string{"b"}) {
		t.Errorf("another pool's members %v, want [b]\n%s", got, out)
	}
	var names []string
	for _, c := range p.CraftCredentials {
		names = append(names, c.Name)
	}
	if !slices.Equal(names, []string{"a", "b"}) {
		t.Errorf("credentials %v, want the listed b kept and gone removed\n%s", names, out)
	}
	if file := readFileString(t, f.path); !strings.Contains(file, "craft_credentials:\n    - b\n") || strings.Contains(file, "- gone") {
		t.Errorf("want only b's removal still recorded:\n%s", file)
	}
	if p.Crafts != nil && p.Crafts.Coder.Effort != "" {
		t.Errorf("an agent's session published the effort %q\n%s", p.Crafts.Coder.Effort, out)
	}
	// The policy stage could not publish (b is still listed), and this patch
	// carries nothing else of the file's.
	if got := p.Budget.PerRunUSD; got != 9 {
		t.Errorf("per_run_usd %v, want the published 9\n%s", got, out)
	}
}

// An agent's session writes nothing without the managed gate, or for a caller
// who is not a project admin (#5825).
func TestUpdateInAnAgentSessionWritesNoPoolUnadmitted(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		setup      func(*testing.T, *projectFixture, *migrationRig)
	}{
		{"no managed gate", "update in your own terminal", func(*testing.T, *projectFixture, *migrationRig) {}},
		{"an operator", "you are not a project admin", func(t *testing.T, f *projectFixture, h *migrationRig) {
			agentGate(t, h)
			setConfig(t, f, func(s string) string {
				return s + "terraform:\n  launchers: ['" + policyGateOperator + "']\n  operators: ['" + policyGateAdmin + "']\n"
			})
			userPairAs(t, policyGateOperator)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releaseBuild(t, "0.50.0")
			f := agentFixture(t)
			h := newMigrationRig(t, f, &initOptions{})
			h.s.e.images = newImagesStage(h.s.e)
			tc.setup(t, f, h)
			t.Setenv("CLAUDECODE", "1")
			before := nodeETag(t, f)
			st, err := newEffortPublishStage(h.s.e).Check(t.Context())
			if err != nil || st.State != initflow.Skipped || !strings.Contains(st.Detail, tc.want) {
				t.Errorf("status %+v, %v", st, err)
			}
			if _, err := newEffortPublishStage(h.s.e).Apply(t.Context(), initflow.Env{Yes: true}); err != nil || nodeETag(t, f) != before {
				t.Errorf("the node was written: %v", err)
			}
		})
	}
}

// agentGate is the open gate of a managed project's coding agent session.
func agentGate(t *testing.T, h *migrationRig) *gcpfake.GCS {
	t.Helper()
	isolateGateCredentials(t)
	oldNow := managedGateNow
	managedGateNow = func() time.Time { return managedGateTestNow }
	t.Cleanup(func() { managedGateNow = oldNow })
	gcs, crmFake := gcpfake.NewGCS(t), gcpfake.NewCRM(t)
	gcs.AddBucket(initRunsBucket, initProjectNumber, map[string]string{"fugaro": "managed"})
	crmFake.AddProject(initProject, initProjectNumber)
	gcs.AddProject(initProject, initProjectNumber)
	labelled(crmFake, initProject)
	marker := []byte(fmt.Sprintf(`{"version":1,"gcp_project":%q}`, initProject))
	if err := gcs.Bucket(t, initRunsBucket).Bucket.WriteAll(t.Context(), managed.MarkerObject, marker, nil); err != nil {
		t.Fatal(err)
	}
	g, err := readManagedGate(t.Context(), managedGateEnv{lc: h.s.e.lc, s: managedStorage(t, gcs), crm: managedCRM(t, crmFake)},
		managedGateFacts{Subcommand: "update"})
	if err != nil || !g.managed {
		t.Fatalf("gate: managed %v, %v", g.managed, err)
	}
	h.s.e.r.gate = &initGate{g: g, managed: true}
	return gcs
}

func auditRecords(t *testing.T, gcs *gcpfake.GCS, bucket string) []managedmode.AuditRecord {
	t.Helper()
	recs, err := managedmode.ListAuditRecords(t.Context(), managedStorage(t, gcs), bucket, managedmode.AuditDate(managedGateTestNow))
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// An audit record that cannot be written fails the command (D1014), with the
// pool published and its generation recorded.
func TestUpdateInAnAgentSessionFailsOnAnUnrecordedPool(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := agentFixture(t)
	out, res, err := emptyPoolRun(t, f, func(h *migrationRig) {
		t.Setenv("CLAUDECODE", "1")
		agentGate(t, h).DenyWrites(h.s.e.lc.RunsBucketName(), managedmode.AuditPrefix)
	})
	if err != nil || res.Failed == nil || !strings.Contains(res.Failed.Error, "audit record") {
		t.Errorf("result %+v, %v: want the stage failed on the unwritten audit record\n%s", res, err, out)
	}
	wantEmptied(t, f, out)
	if file := readFileString(t, f.path); !strings.Contains(file, nodeETag(t, f)) {
		t.Errorf("the published generation was not recorded:\n%s", file)
	}
}

// The marks are read again before the write: a project no longer managed by
// then keeps its pool.
func TestUpdateInAnAgentSessionWritesNoPoolAfterTheMarkIsGone(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := agentFixture(t)
	h := newMigrationRig(t, f, &initOptions{})
	h.s.e.images = newImagesStage(h.s.e)
	gcs := agentGate(t, h)
	if err := gcs.Bucket(t, initRunsBucket).Bucket.Delete(t.Context(), managed.MarkerObject); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDECODE", "1")
	before := nodeETag(t, f)
	out, err := newEffortPublishStage(h.s.e).Apply(t.Context(), initflow.Env{Yes: true})
	if err != nil || !out.Warned || nodeETag(t, f) != before {
		t.Errorf("outcome %+v, %v: want the node untouched and a warning", out, err)
	}
}

// The routing table that waited with a pool the node never had goes out with it.
func TestUpdatePublishesTheTableThatWaited(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := newProjectFixture(t, poolCredsYAML+"pools:\n  - { name: fresh, owner: o@example.com }\n"+
		"model_routing:\n  - match: \"claude-*\"\n    chain: [{ kind: pool, pool: fresh }]\n")
	f.db.Set(projectpolicy.PathShared(), poolNode())
	out, _ := emptyPoolUpdate(t, f, nil)
	p := publishedPolicy(t, f)
	if p.ModelRouting == nil || len(p.ModelRouting.Entries) != 1 || len(p.CraftPools) != 1 {
		t.Fatalf("table %+v, pools %+v\n%s", p.ModelRouting, p.CraftPools, out)
	}
}

// What waited because the held build was refused goes out too.
func TestUpdatePublishesTheEditsThatWaited(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := newProjectFixture(t, poolCredsYAML+"pools:\n  - { name: fresh, owner: o@example.com }\n"+
		"node_removals:\n  pools: [old]\n  craft_credentials: [gone]\n"+
		"model_routing:\n  - match: \"claude-*\"\n    chain: [{ kind: pool, pool: fresh }]\n")
	old := map[string]any{"name": "old", "owner": "o@example.com", "members": []any{"a"}}
	n := poolNode(old)
	n["model_routing"] = map[string]any{"migrated_release": 2, "pools": []any{old},
		"entries": []any{map[string]any{"match": "claude-*", "chain": []any{map[string]any{"kind": "pool", "pool": "old"}}}}}
	f.db.Set(projectpolicy.PathShared(), n)
	out, _ := emptyPoolUpdate(t, f, nil)
	p := publishedPolicy(t, f)
	if len(p.CraftPools) != 1 || p.CraftPools[0].Name != "fresh" || p.ModelRouting.Entries[0].Chain[0].Pool != "fresh" {
		t.Errorf("pools %+v, table %+v\n%s", p.CraftPools, p.ModelRouting, out)
	}
	wantGoneRemoved(t, f, out)
}

func TestUpdatePublishesNoHeldPoolFromAStaleFile(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := routedPoolFixture(t, heldPoolYAML)
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	h := newMigrationRig(t, f, &initOptions{})
	h.s.e.images = newImagesStage(h.s.e)
	before := nodeETag(t, f)
	st, err := newEffortPublishStage(h.s.e).Check(t.Context())
	if err != nil || st.State != initflow.Skipped || st.Detail != "the emptied pool stays as published: this machine's config is behind the policy" {
		t.Errorf("status %+v, %v", st, err)
	}
	if _, err := newEffortPublishStage(h.s.e).Apply(t.Context(), initflow.Env{Yes: true}); err != nil || nodeETag(t, f) != before {
		t.Errorf("the node was written from a stale file: %v", err)
	}
}

// A published craft whose access names a removed credential keeps it on the node.
func TestUpdateInAnAgentSessionKeepsACredentialACraftNames(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := agentFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["crafts"] = map[string]any{"coder": map[string]any{"access": "gone"}}
	f.db.Set(projectpolicy.PathShared(), n)
	out, _ := emptyPoolUpdate(t, f, func(h *migrationRig) {
		t.Setenv("CLAUDECODE", "1")
		agentGate(t, h)
	})
	wantEmptied(t, f, out)
	if !slices.ContainsFunc(publishedPolicy(t, f).CraftCredentials, func(c config.Credential) bool { return c.Name == "gone" }) {
		t.Errorf("a credential a craft names left the node\n%s", out)
	}
}

// A hand-written flow list is cleared after the publish, not refused (#6951).
func TestClearReconciledRemovalsFromAFlowList(t *testing.T) {
	for _, src := range []string{
		"node_removals:\n  craft_credentials: [gone, held]\n  pools: [old]\n",
		"node_removals: {craft_credentials: [gone, held], pools: [old]}\n",
	} {
		lc := &localcfg.Config{NodeRemovals: &localcfg.NodeRemovals{CraftCredentials: []string{"gone", "held"}, Pools: []string{"old"}}}
		out, _, err := clearReconciledRemovals([]byte(src), lc, &projectpolicy.Policy{CraftCredentials: []config.Credential{{Name: "held"}}})
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		var got struct {
			R localcfg.NodeRemovals `yaml:"node_removals"`
		}
		if err := yaml.Unmarshal(out, &got); err != nil || !slices.Equal(got.R.CraftCredentials, []string{"held"}) || len(got.R.Pools) != 0 {
			t.Errorf("%q left %q (%v)", src, out, err)
		}
	}
}

// The pool publish's warning is not lost to the efforts that changed with it.
func TestUpdateKeepsThePoolWarningBesideTheEfforts(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := routedPoolFixture(t, heldPoolYAML+"crafts:\n  coder: { effort: high }\n"+
		"terraform:\n  launchers: ['"+policyGateOperator+"']\n  operators: ['"+policyGateAdmin+"']\n")
	userPairAs(t, policyGateOperator)
	out, res := emptyPoolUpdate(t, f, nil)
	if publishedPolicy(t, f).Crafts.Coder.Effort != "high" {
		t.Fatalf("no effort published\n%s", out)
	}
	if st := res.Stages[0]; !st.Warned {
		t.Errorf("stage %+v, want warned\n%s", st, out)
	}
}
