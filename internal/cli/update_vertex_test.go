package cli

//fugaro:labels project,update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// vertexState is an installation's state whose Vertex half is on; plainState is one that never held Vertex.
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

// TestUpdateTurnsOffVertexNothingAsksFor is #6967: an installation that holds
// Vertex with no record and no route loses it, is told once and records nothing.
func TestUpdateTurnsOffVertexNothingAsksFor(t *testing.T) {
	r := vertexKeepRig(t, vertexState)
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.tfvars(t)["enable_vertex"] != false {
		t.Error("the plan keeps the Vertex nothing asks for")
	}
	if n := vertexRecords(t, r.initRig); n != 0 {
		t.Errorf("%d repositories were recorded as using Vertex", n)
	}
	if n := strings.Count(out, "Vertex AI is turned off"); n != 1 {
		t.Errorf("the update says %d times that Vertex is turned off, want once:\n%s", n, out)
	}
}

// TestReposAddTurnsOffVertexNothingAsksFor: the same for a converging run that
// is not update.
func TestReposAddTurnsOffVertexNothingAsksFor(t *testing.T) {
	r := enrolRig(t)
	r.writeInstallationState(t, vertexState)
	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	if r.tfvars(t)["enable_vertex"] != false || vertexRecords(t, r.initRig) != 0 {
		t.Errorf("Vertex was kept:\n%s\n%s", out, errOut)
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
		"job_shapes": map[string]any{
			projectpolicy.DefaultJobShapeName: map[string]any{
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

// TestUpdateKeepsVertexThePolicyNames: a published route is an explicit ask,
// with or without the role in the state (#7138), and nothing is recorded.
func TestUpdateKeepsVertexThePolicyNames(t *testing.T) {
	ids := []string{enrolledRootsSandbox, enrolledRootsSibling}
	for name, node := range map[string]map[string]any{"route": vertexPolicyNode(t, ids...), "pool": vertexPoolPolicyNode(t, ids...)} {
		for held, state := range map[string]string{"held": vertexState, "lost": plainState} {
			t.Run(name+" "+held, func(t *testing.T) {
				r := vertexKeepRig(t, state)
				r.db.Set(projectpolicy.PathShared(), node)
				out, err := r.update(t)
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				if r.tfvars(t)["enable_vertex"] != true {
					t.Errorf("the plan drops the Vertex the published policy routes to:\n%s", out)
				}
				if strings.Contains(out, "turned off") || vertexRecords(t, r.initRig) != 0 {
					t.Errorf("the update spoke of removal or recorded Vertex:\n%s", out)
				}
			})
		}
	}
}
