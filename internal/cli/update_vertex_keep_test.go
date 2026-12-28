package cli

//fugaro:labels project,update

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// vertexState is an installation's state whose Vertex half is on, as 0.49.0
// applied it; plainState is one that never held Vertex.
const (
	vertexState = `{"version":4,"resources":[` +
		`{"mode":"managed","type":"google_project_service","name":"this","instances":[{"index_key":"run.googleapis.com"},{"index_key":"aiplatform.googleapis.com"}]},` +
		`{"mode":"managed","type":"google_project_iam_member","name":"credentials_vertex","instances":[{"index_key":0}]}]}`
	plainState = `{"version":4,"resources":[{"mode":"managed","type":"google_project_service","name":"this","instances":[{"index_key":"run.googleapis.com"}]}]}`
)

// vertexKeepRig is an installation with no routing table and no Vertex record.
func vertexKeepRig(t *testing.T, state string) *enrolledRootsRig {
	t.Helper()
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{enrolledRootsSandbox, enrolledRootsSibling}, proxy: true, yaml: noAuthRootsYAML})
	r.stateBucket()
	r.gcs.Put(initStateBucket, infra.StatePrefixInstallation+"/default.tfstate", []byte(state))
	return r
}

func loadedConfig(t *testing.T, r *initRig) *localcfg.Config {
	t.Helper()
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return lc
}

func vertexRecords(t *testing.T, r *initRig) int {
	t.Helper()
	lc := loadedConfig(t, r)
	if len(lc.ModelRouting) > 0 {
		t.Fatal("the fixture gained a routing table: the table would answer, not the record")
	}
	n := 0
	for _, repo := range lc.Repos {
		if repo.Vertex {
			n++
		}
	}
	return n
}

// TestUpdateRecordsNoVertexByDefault: a project with no routing table that never
// had Vertex records none and is told nothing about it (#6672).
func TestUpdateRecordsNoVertexByDefault(t *testing.T) {
	r := vertexKeepRig(t, plainState)
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := vertexRecords(t, r.initRig); n != 0 {
		t.Errorf("%d repositories were recorded as using Vertex", n)
	}
	if r.tfvars(t)["enable_vertex"] != false {
		t.Error("the installation plans Vertex for a project that never chose it")
	}
	if strings.Contains(out, "Vertex AI") {
		t.Errorf("the update speaks of Vertex:\n%s", out)
	}
}

// TestUpdateKeepsVertexTheInstallationHolds: a project at 0.49.0 whose
// installation reaches Vertex with no record converges on one update, before any
// plan could drop it, and the second update writes nothing (#6672).
func TestUpdateKeepsVertexTheInstallationHolds(t *testing.T) {
	r := vertexKeepRig(t, vertexState)
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := vertexRecords(t, r.initRig); n != 2 {
		t.Errorf("%d of 2 repositories were recorded as using Vertex:\n%s", n, out)
	}
	if r.tfvars(t)["enable_vertex"] != true {
		t.Error("the plan drops the Vertex the installation holds")
	}
	if n := strings.Count(out, "Vertex AI stays on"); n != 1 {
		t.Errorf("the update says %d times that Vertex stays on, want once:\n%s", n, out)
	}
	before := loadedConfig(t, r.initRig)
	if out, err = r.update(t); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if after := loadedConfig(t, r.initRig); !reflect.DeepEqual(after, before) {
		t.Errorf("the second update changed the config:\n%+v\n%+v", before, after)
	}
	if strings.Contains(out, "Vertex AI stays on") || r.tfvars(t)["enable_vertex"] != true {
		t.Errorf("the second update did not find Vertex recorded:\n%s", out)
	}
}

// TestUpdateStopsOnAnUnreadableVertexState: a state this run cannot read is
// never "no Vertex": nothing is planned or recorded, and the line says why.
func TestUpdateStopsOnAnUnreadableVertexState(t *testing.T) {
	r := vertexKeepRig(t, "<html>error</html>")
	out, err := r.update(t)
	if err == nil || !strings.Contains(out+err.Error(), "whether this installation uses Vertex AI is unknown") {
		t.Fatalf("the update did not stop on the unreadable state: %v\n%s", err, out)
	}
	if n := vertexRecords(t, r.initRig); n != 0 {
		t.Errorf("%d repositories were recorded as using Vertex", n)
	}
	if n := len(r.ran(t, "plan")) + len(r.ran(t, "apply")); n != 0 {
		t.Errorf("terraform planned or applied %d times", n)
	}
}

// TestReposAddKeepsVertexTheInstallationHolds is #7084: a machine whose config
// holds no Vertex record while the installation's own state does — a second
// machine with an incomplete config, or records removed by hand — runs
// `project repos add` before the release that dropped the default ever ran its
// update. That command converges the installation's own stage too, so the plan
// it applies must keep the Vertex the state holds: without it the plan destroys
// the credentials service's Vertex role and binding, and no later update
// restores them.
func TestReposAddKeepsVertexTheInstallationHolds(t *testing.T) {
	r := enrolRig(t)
	r.writeInstallationState(t, vertexState)
	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	if r.tfvars(t)["enable_vertex"] != true {
		t.Errorf("the plan drops the Vertex the installation holds:\n%s\n%s", out, errOut)
	}
	if n := vertexRecords(t, r.initRig); n != 2 {
		t.Errorf("%d of 2 repositories were recorded as using Vertex:\n%s", n, out)
	}
}

// vertexPolicyNode is the published policy of an installation whose runs reach
// Vertex: the project's own GCP identity for every Claude model.
func vertexPolicyNode(t *testing.T, repos ...string) map[string]any {
	t.Helper()
	canon := make([]string, 0, len(repos))
	for _, repo := range repos {
		canon = append(canon, canonicalOf(t, repo))
	}
	return map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": canon,
		"profiles": map[string]any{
			projectpolicy.DefaultProfileName: map[string]any{
				"provider": "bitbucket", "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
				"allow_repos": canon,
			},
		},
		"bitbucket_token": map[string]any{"allow_repos": canon, "proxy": true},
		"model_routing": map[string]any{
			"entries": []any{map[string]any{"match": "claude-*", "chain": []any{map[string]any{"kind": "vertex"}}}},
		},
	}
}

// vertexPoolPolicyNode is vertexPolicyNode whose table reaches Vertex through a
// pool: the pool is declared only in craft_pools, the block a reader resolves a
// pool source against, and it holds the built-in Vertex credential.
func vertexPoolPolicyNode(t *testing.T, repos ...string) map[string]any {
	t.Helper()
	node := vertexPolicyNode(t, repos...)
	node["model_routing"] = map[string]any{
		"entries": []any{map[string]any{"match": "claude-*", "chain": []any{map[string]any{"kind": "pool", "pool": "gcp"}}}},
	}
	node["craft_pools"] = []any{map[string]any{"name": "gcp", "owner": "owner@example.com", "members": []any{"vertex"}}}
	return node
}

// TestUpdateRestoresVertexThePolicyNames is #7138: a state that has already lost
// the Vertex API and the credentials service's role — a drop a converging run
// could make before every one of them guarded it (#7084) — is restored by the
// next `fugaro update` where the published policy still routes a model to
// Vertex. The node is what the runs and the credentials service are served by,
// so it is a record that the installation needs the API and the role even where
// this machine's own file holds no table; an installation its policy does not
// route to Vertex is left alone (TestUpdateRecordsNoVertexByDefault).
func TestUpdateRestoresVertexThePolicyNames(t *testing.T) {
	restoreVertexFromThePolicy(t, vertexPolicyNode(t, enrolledRootsSandbox, enrolledRootsSibling))
}

// TestUpdateRestoresVertexThePoolRoutesTo is the same journey through the node's
// other pool block: the table names no Vertex source of its own, it routes every
// Claude model to a pool, and that pool is declared only in `craft_pools` — the
// block internal/credsvc resolves a source of kind pool against (RoutingPools).
// The chain still reaches Vertex, so the state that lost the role gets it back;
// a reader of the key's own list alone would leave it off (#7138).
func TestUpdateRestoresVertexThePoolRoutesTo(t *testing.T) {
	restoreVertexFromThePolicy(t, vertexPoolPolicyNode(t, enrolledRootsSandbox, enrolledRootsSibling))
}

// restoreVertexFromThePolicy is one node's journey: the state has lost Vertex,
// the node still routes to it, and the update restores it and records it. The
// second update finds the record and writes nothing, which is what keeps a
// project that is up to date from being moved by this every time.
func restoreVertexFromThePolicy(t *testing.T, node map[string]any) {
	t.Helper()
	r := vertexKeepRig(t, plainState)
	r.db.Set(projectpolicy.PathShared(), node)
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.tfvars(t)["enable_vertex"] != true {
		t.Errorf("the plan drops the Vertex the published policy routes to:\n%s", out)
	}
	if n := vertexRecords(t, r.initRig); n != 2 {
		t.Errorf("%d of 2 repositories were recorded as using Vertex:\n%s", n, out)
	}
	if n := strings.Count(out, "Vertex AI is back on"); n != 1 {
		t.Errorf("the update says %d times that Vertex is back on, want once:\n%s", n, out)
	}
	before := loadedConfig(t, r.initRig)
	if out, err = r.update(t); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if after := loadedConfig(t, r.initRig); !reflect.DeepEqual(after, before) {
		t.Errorf("the second update changed the config:\n%+v\n%+v", before, after)
	}
	if strings.Contains(out, "Vertex AI is back on") || r.tfvars(t)["enable_vertex"] != true {
		t.Errorf("the second update did not find Vertex recorded:\n%s", out)
	}
}
