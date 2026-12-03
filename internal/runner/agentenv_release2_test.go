package runner

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
)

// TestAJobBuildsTheCascadesEnvironment is X1's runner half (release 2): the
// agent's environment is built from chainServed, and a job's agent is handed
// none of the credentials the runner's own environment holds.
//
// It is the half TestNoCredentialInAnyEnvironment cannot reach: that test
// builds agent.EnvSpec by hand, so it passes on any chainServed the runner has
// — including the release-1 body, which built a job's environment from its own
// document and handed an oauth job the subscription token. This one asks the
// run's own fact and the environment its own methods build, with
// Deps.Local=false so the run is a job rather than a local invocation (the
// harness defaults to local, runner_test.go).
//
// The rows are the three auths a job can carry:
//
//   - an api-key job: chainServed is true, so the environment is the cascade's
//     and the gateway's per-run token stands in for the key — the key the
//     runner holds is in no environment (it is only registered for redaction).
//   - an oauth job: chainServed is true, so its own arm — the one that mounts
//     CLAUDE_CODE_OAUTH_TOKEN — is not the one built. The service does not serve
//     this run, so it has no gateway, and the cascade's environment cannot be
//     built: the shape is refused (and the launcher refuses it before it starts,
//     oauthServiceGate). What must never happen, and did on the release-1 body,
//     is an environment carrying the token.
//   - a vertex job: chainServed is false, the one exception. Its own arm holds
//     no credential either — a Vertex run authenticates with the job's GCP
//     identity — so it keeps the vertex environment, which points Claude Code at
//     the gateway as Vertex. Built as the cascade's instead, its calls would go
//     to a Vertex upstream as an Anthropic client and every one would 404.
func TestAJobBuildsTheCascadesEnvironment(t *testing.T) {
	const (
		gatewayToken = "gw-run-token-0123456789"
		realKey      = "sk-ant-REALKEY-0123456789"
		oauthToken   = "sub-token-0123456789"
		gwURL        = "http://127.0.0.1:1"
	)
	// Every credential a job's own file could name, all in the runner's
	// environment at once, so what is kept out is read off the answer and never
	// off which name a job happens to carry.
	parent := []string{
		"HOME=/home/fugaro", "PATH=/usr/bin",
		"ANTHROPIC_API_KEY=" + realKey,
		"CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken,
		"CLOUD_ML_REGION=us-east5", "ANTHROPIC_VERTEX_PROJECT_ID=proj-1234",
	}
	for _, c := range []struct {
		name string
		auth string
		// gateway is whether this run has one: api-key and vertex do, an oauth
		// run the service does not serve does not.
		gateway bool
		// chainServed is what the run's own fact must answer.
		chainServed bool
		// want are variables the agent's environment must carry, with their
		// values where the value is the point.
		want []string
		// refused is whether the shape has no environment at all.
		refused bool
	}{
		{
			name: "an api-key job", auth: "api-key", gateway: true, chainServed: true,
			want: []string{"ANTHROPIC_BASE_URL=" + gwURL, "ANTHROPIC_API_KEY=" + gatewayToken},
		},
		{
			name: "an oauth job", auth: "oauth", chainServed: true, refused: true,
		},
		{
			name: "a vertex job", auth: "vertex", gateway: true, chainServed: false,
			want: []string{"CLAUDE_CODE_USE_VERTEX=1", "ANTHROPIC_VERTEX_BASE_URL=" + gwURL + "/v1"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &run{d: Deps{Local: false, Env: parent}, cfg: &config.Config{Agent: config.Agent{Auth: c.auth}}}
			if c.gateway {
				r.gwAgent = &agent.Gateway{BaseURL: gwURL, Token: gatewayToken}
			}
			if got := r.chainServed(); got != c.chainServed {
				t.Fatalf("chainServed() = %v, want %v: X1 builds every job's agent as the cascade's, and a vertex job is the one that keeps its own credential-free arm", got, c.chainServed)
			}
			env, _, err := agent.BuildEnv(r.d.Env, agent.EnvSpec{
				Auth: r.servedAuth(), Gateway: r.gateway(), ChainServed: r.chainServed(),
			})
			if c.refused {
				if err == nil {
					t.Fatalf("an oauth job the service does not serve built an environment: %v", env)
				}
				return
			}
			if err != nil {
				t.Fatalf("building the agent's environment: %v", err)
			}
			for _, want := range c.want {
				if !containsEntry(env, want) {
					t.Errorf("the agent's environment lacks %q: %v", want, env)
				}
			}
			for _, gone := range []string{"ANTHROPIC_API_KEY=" + realKey, "CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken} {
				if containsEntry(env, gone) {
					t.Errorf("the agent's environment carries the job's own credential %q: %v", gone, env)
				}
			}
		})
	}
}

// containsEntry reports whether env carries exactly kv.
func containsEntry(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}
