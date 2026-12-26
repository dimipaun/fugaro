package cli

//fugaro:labels accounts,update

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// emptyPoolUpdate is the update's policy stage and then its effort stage, on one
// engine, as the run orders them.
func emptyPoolUpdate(t *testing.T, f *projectFixture, edit func(*migrationRig)) (string, *initflow.Result) {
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
	if err != nil {
		t.Fatalf("effort stage: %v\n%s", err, h.out.String())
	}
	return h.out.String() + fmt.Sprintf("%+v", res.Stages), res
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

func TestUpdateInAnAgentSessionPublishesTheEmptyPoolAlone(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := routedPoolFixture(t, heldPoolYAML+removedGoneYAML+"crafts:\n  coder: { effort: high }\n")
	out, _ := emptyPoolUpdate(t, f, func(h *migrationRig) {
		// After the rig: the door has its view of the config by then.
		t.Setenv("CLAUDECODE", "1")
		agentGate(t, h)
	})
	wantEmptied(t, f, out)
	wantGoneRemoved(t, f, out)
	if c := publishedPolicy(t, f).Crafts; c != nil && c.Coder.Effort != "" {
		t.Errorf("an agent's session published the effort %q\n%s", c.Coder.Effort, out)
	}
	if got := publishedPolicy(t, f).Budget.PerRunUSD; got != 5 {
		t.Errorf("per_run_usd %v: the policy stage's own publish was undone\n%s", got, out)
	}
}

// agentGate is the open gate of a managed project's coding agent session.
func agentGate(t *testing.T, h *migrationRig) {
	t.Helper()
	isolateGateCredentials(t)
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
