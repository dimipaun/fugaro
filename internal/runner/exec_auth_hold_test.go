package runner

// The exec hold (R8, D3764): a local `fugaro exec` run authenticates exactly as
// it does on main, whatever retired agent.auth its file writes. Release 2 drops
// the key on every ref and the drop is silent in the configuration a run
// carries (D3762), so a local run's own auth is read from the document's own
// bytes (config.RetiredAuthOf) and answers modelAuth — the one thing that feeds
// every arm a local run's auth builds (gatewayUpstream, agent.BuildEnv,
// checkBudget's local Vertex refusal). A cloud run never reads it: its file's
// key is dropped and the routing table serves it (RA10, R1).

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// fixtureAuth is the fixture repository's file with agent.auth set to auth: the
// shape a branch a person has not migrated yet still has (R3).
func fixtureAuth(t *testing.T, auth string) []byte {
	t.Helper()
	file := testutil.FixtureFiles(t)["fugaro.yaml"]
	out := strings.Replace(file, "auth: api-key", "auth: "+auth, 1)
	if out == file && auth != "api-key" {
		t.Fatal("the fixture names no agent.auth to replace")
	}
	return []byte(out)
}

// resolvedRun is a run that resolved a document the way a run does
// (resolveConfig): the file's own bytes reach the exec hold for a local run,
// and a cloud run reads none of them.
func resolvedRun(t *testing.T, data []byte, local bool) *run {
	t.Helper()
	r := svcRun(t, "", func(r *run) {
		r.d.Local = local
		r.d.Project = "aurora"
		r.spec = &task.Spec{Version: 1, RunID: "20261207-165119-f6a7", Repo: "acme/app",
			Ref: "main", Workflow: "app", Task: "Add a feature"}
		r.rec = &runstore.Record{}
	})
	cfg, err := r.resolveConfig(data)
	if err != nil {
		t.Fatalf("resolving the file: %v", err)
	}
	r.cfg = cfg
	return r
}

// TestLocalExecKeepsItsAuth (R8, D3764): a local run whose file writes each of
// the four auths builds the upstream and the environment it builds on main,
// while the configuration it carries has had the key dropped like every other
// ref's (D3762). A cloud run with the same file reads none of it.
func TestLocalExecKeepsItsAuth(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		auth string
		// kind is the upstream's kind, "" when gatewayUpstream refuses the arm.
		kind string
		// upErr is the arm's refusal, "" when it builds an upstream.
		upErr string
		// noEnv is whether main builds no environment for the arm at all: a
		// local `fugaro exec` never cascades (D149), so it stops at bootstrap
		// long before an environment is built.
		noEnv bool
		// marker is an environment entry only this arm writes.
		marker string
		// gateway is whether main's run has the gateway on for this auth: the
		// arms that go through one are built with it, and oauth is not.
		gateway bool
	}{
		{auth: "api-key", kind: "anthropic", marker: "ANTHROPIC_API_KEY=gw-run-token", gateway: true},
		{auth: "vertex", kind: "vertex", marker: "CLAUDE_CODE_USE_VERTEX=1", gateway: true},
		{auth: "oauth", upErr: `starting the gateway: auth "oauth" never goes through it`,
			marker: "CLAUDE_CODE_OAUTH_TOKEN=local-token"},
		{auth: "cascade", upErr: "starting the gateway: " + cascadeLocalRefusal().Error(), noEnv: true},
	} {
		t.Run(tc.auth, func(t *testing.T) {
			r := resolvedRun(t, fixtureAuth(t, tc.auth), true)
			r.d.Env = append(r.d.Env,
				"ANTHROPIC_API_KEY=local-key", "CLAUDE_CODE_OAUTH_TOKEN=local-token",
				"ANTHROPIC_VERTEX_PROJECT_ID=aurora-fp", "CLOUD_ML_REGION=europe-west1")
			// A test token source: nothing here dials Google, and a run with a
			// test upstream must never be paired with real credentials.
			r.d.VertexTokens = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.placeholder"})
			if tc.gateway {
				r.gwAgent = &agent.Gateway{BaseURL: "http://127.0.0.1:1", Token: "gw-run-token"}
			}
			// The key is dropped from the config a run carries on every ref
			// (D3762) ...
			if got := r.cfg.Agent.Auth; got != config.DefaultAgentAuth {
				t.Fatalf("the resolved config's auth is %q, want the dropped key's default %s", got, config.DefaultAgentAuth)
			}
			// ... and held for the local run alone, so every arm is main's.
			if got := r.modelAuth(); got != tc.auth {
				t.Fatalf("modelAuth() = %q, want the file's own %q", got, tc.auth)
			}
			if got := r.servedAuth(); got != tc.auth {
				t.Fatalf("servedAuth() = %q, want %q", got, tc.auth)
			}
			up, err := r.gatewayUpstream(ctx)
			switch {
			case tc.upErr != "":
				if err == nil || err.Error() != tc.upErr {
					t.Fatalf("gatewayUpstream = %+v, %v, want %q", up, err, tc.upErr)
				}
			case err != nil:
				t.Fatalf("gatewayUpstream: %v", err)
			case up.Kind != tc.kind:
				t.Fatalf("the upstream is %+v, want kind %q", up, tc.kind)
			}
			if tc.noEnv {
				return
			}
			env, _, err := agent.BuildEnv(r.d.Env, agent.EnvSpec{
				Auth: r.servedAuth(), Gateway: r.gateway(), ChainServed: r.chainServed(),
			})
			if err != nil {
				t.Fatalf("building the agent's environment: %v", err)
			}
			if !containsEntry(env, tc.marker) {
				t.Errorf("the agent's environment lacks %q: %v", tc.marker, env)
			}
		})
	}

	// A cloud run reads none of it: the same file's key is dropped like every
	// other ref's, and the routing table serves the run (RA10, R1).
	cloud := resolvedRun(t, fixtureAuth(t, "oauth"), false)
	if cloud.rawAuth != "" {
		t.Errorf("a cloud run kept the file's raw auth %q", cloud.rawAuth)
	}
	if got := cloud.modelAuth(); got != config.DefaultAgentAuth {
		t.Errorf("a cloud run's modelAuth() = %q, want %s", got, config.DefaultAgentAuth)
	}
	// The two arms the review of RA11 asked this test to pin beside the auth,
	// both read off the same raw auth and so both moved by the hold (R8,
	// D3764): the account walk a local oauth run stands on, and the built-in
	// Vertex member a local vertex run holds and a local api-key run does not.
	// Restoring cfg.Agent.Auth in accountWalkApplies or poolMemberHeld must
	// fail here: a local run's auth is the file's own bytes (modelAuth), never
	// the dropped key the configuration it carries holds (D3762).
	t.Run("the exec hold keeps the account walk and the pool check", func(t *testing.T) {
		localOAuth := resolvedRun(t, fixtureAuth(t, "oauth"), true)
		if !localOAuth.accountWalkApplies() {
			t.Error("a local oauth run does not stand on the account walk: its own subscription is what its stages' accounts are chosen from")
		}
		if cloud.accountWalkApplies() {
			t.Error("a cloud run stands on the account walk: its model path is the vertex arm and the service holds the accounts (D3171)")
		}
		vertexMember := config.PoolMember{Name: "vertex", Type: config.CredentialTypeVertex}
		if resolvedRun(t, fixtureAuth(t, "api-key"), true).poolMemberHeld(vertexMember) {
			t.Error("a local api-key run holds the built-in Vertex member: it authenticates with its own key and holds no service account")
		}
		if !resolvedRun(t, fixtureAuth(t, "vertex"), true).poolMemberHeld(vertexMember) {
			t.Error("a local vertex run does not hold the built-in Vertex member: it authenticates as the developer's own identity, which is what the member names")
		}
	})
}
