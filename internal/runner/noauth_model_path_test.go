package runner

// A no-auth run's model path. X2 resolves a file that writes no agent.auth to
// the default `vertex` (config.DefaultAgentAuth), and X8 has taken the Vertex
// permission from every job's account — so such a repository's models are the
// routing table's, and the runner must not build the job's own Vertex identity
// for it, nor ask its environment for the Vertex names the job no longer holds.
//
//   - TestANoAuthRunGoesThroughTheService — a file naming no auth, on a job
//     carrying the service's address, builds the service upstream; its agent's
//     environment is the cascade's and reads no Vertex name.
//   - TestAnUnservedVertexFileKeepsTheJobsIdentity — a file that still writes
//     `auth: vertex` on a job with no address keeps the job's own GCP identity
//     (R3, CS6).
//   - TestNeitherServiceNorNamedAuthIsRefused — a file naming no auth on a job
//     with no address has nothing left to call with and is refused, naming the
//     fix.
//   - TestANoAuthRunsDirectCallNeverAsksForVertexNames — the same run's direct
//     (judge-step) call goes out as an ordinary Anthropic one, on the gateway's
//     per-run token, and is never refused for the CLOUD_ML_REGION and
//     ANTHROPIC_VERTEX_PROJECT_ID names the job does not hold.
//   - TestAVertexFileKeepsItsIdentityWithTheAddress — the same job, but a file
//     that writes `auth: vertex`: the address does not move it, and it keeps
//     the job's own GCP identity (R3).
//   - TestALocalNoAuthRunIsStillRefusedAsAVertexBudget — a local `fugaro exec`
//     run whose file names no auth goes to Vertex on the developer's own
//     credentials, so under enforce it stays refused, never uncapped.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gateway"
)

// noAuthResolution is what config.ResolveKeepingRetired answers for a file that
// writes no agent.auth: X2's default fills the auth in, and the retired notes
// carry no agent.auth entry. An unmigrated file's resolution is its sibling
// (vertexFileResolution).
func noAuthResolution() *config.Resolution {
	return &config.Resolution{Sources: map[string]string{}}
}

// vertexFileResolution is what ResolveKeepingRetired hands back for a file that
// still writes `auth: vertex` (R3): the key is honoured on the ref, so the run's
// auth is the file's own, and it is noted as retired.
func vertexFileResolution() *config.Resolution {
	return &config.Resolution{Sources: map[string]string{},
		Retired: []config.RetiredKeyNote{{Path: "agent.auth"}}}
}

// TestANoAuthRunGoesThroughTheService: a file that names no auth of its own,
// on a job the launch handed the service's address, is the table's run. Its
// upstream is the credentials service; its agent's environment is the cascade's
// and stands on the gateway's own token, and the run's job holds no Vertex name
// at all — which the environment's own build must not demand.
func TestANoAuthRunGoesThroughTheService(t *testing.T) {
	ctx := context.Background()
	r := svcRun(t, "vertex", func(r *run) {
		// No ANTHROPIC_VERTEX_PROJECT_ID and no CLOUD_ML_REGION: the job this
		// run is in holds neither, and nothing of its model path may ask for
		// one.
		r.d.Env = []string{credentialsServiceURLEnv + "=https://creds.example.run.app"}
		r.cfgRes = noAuthResolution()
	})
	r.sess = svcSession(t)

	if !r.vertexThroughService() || !r.serviceModelPath() {
		t.Fatal("a file naming no auth on a job carrying the service's address is not read as the service's")
	}
	if got := r.servedAuth(); got != config.AuthCascade {
		t.Errorf("servedAuth() = %q, want %s", got, config.AuthCascade)
	}
	if !r.chainServed() {
		t.Error("the run's agent is not built as the chain's")
	}
	up, err := r.gatewayUpstream(ctx)
	if err != nil {
		t.Fatalf("gatewayUpstream: %v", err)
	}
	if up.Kind != gateway.KindService || up.Service == nil {
		t.Fatalf("the upstream is %+v, want the credentials service", up)
	}
	if up.Token != nil || up.APIKey != "" {
		t.Errorf("the service upstream carries a credential of the job's own: %+v", up)
	}

	// The agent's environment, built the way the run builds it: the cascade's
	// arm, no Vertex use, and the gateway's per-run token in place of one.
	r.gwAgent = &agent.Gateway{BaseURL: "http://127.0.0.1:1", Token: "gw-run-token"}
	env, _, err := agent.BuildEnv(r.d.Env, agent.EnvSpec{
		Auth: r.servedAuth(), Gateway: r.gateway(), ChainServed: r.chainServed(),
	})
	if err != nil {
		t.Fatalf("building the agent's environment: %v", err)
	}
	if containsEntry(env, "CLAUDE_CODE_USE_VERTEX=1") {
		t.Error("the agent's environment is built as Vertex's: the job holds no Vertex name and the service serves the run")
	}
	if _, err := agent.GatewayVars(r.servedAuth(), *r.gwAgent, r.parentEnv()); err != nil {
		t.Fatalf("the gateway's variables demand a Vertex name this run holds none of: %v", err)
	}
}

// TestAnUnservedVertexFileKeepsTheJobsIdentity: a file that still writes
// `auth: vertex` is the unmigrated repository (R3, CS6). Its job carries no
// service address, and its Vertex calls are the job's own GCP identity — the
// address alone never moves a file that names its auth, which is what the
// unmigrated path rests on.
func TestAnUnservedVertexFileKeepsTheJobsIdentity(t *testing.T) {
	r := withoutCredentialsService(codingRun(t, "vertex", "enforce"))
	r.cfgRes = vertexFileResolution()
	r.sess = svcSession(t)

	if r.vertexThroughService() || r.serviceModelPath() {
		t.Fatal("a file that writes auth: vertex with no service address is read as the service's")
	}
	up, err := r.gatewayUpstream(context.Background())
	if err != nil {
		t.Fatalf("gatewayUpstream: %v", err)
	}
	if up.Kind != "vertex" || up.Token == nil || up.Service != nil {
		t.Errorf("an unmigrated vertex file's upstream is %+v, want the job's own GCP identity", up)
	}
}

// TestNeitherServiceNorNamedAuthIsRefused: a file that names no auth has no
// identity of its own (X2's default is vertex, which no job's account may use,
// X8), and a job with no service address cannot reach the table either. The run
// is refused with the one line that says why, at the upstream, and never refused
// as a Vertex budget (checkBudget) — that sentence names a cause this run does
// not have.
func TestNeitherServiceNorNamedAuthIsRefused(t *testing.T) {
	r := withoutCredentialsService(codingRun(t, "vertex", "enforce"))
	r.cfgRes = noAuthResolution()
	r.sess = svcSession(t)

	if _, err := r.gatewayUpstream(context.Background()); err == nil {
		t.Fatal("a run with no service address and no auth of its own was given an upstream")
	} else if err.Error() != noAuthRefusal {
		t.Errorf("the refusal is %q, want %q", err, noAuthRefusal)
	}
	if err := r.checkBudget(context.Background()); vertexRefused(err) {
		t.Errorf("a run with no auth of its own was refused as a Vertex budget: %v", err)
	}
}

// TestANoAuthRunsDirectCallNeverAsksForVertexNames: a registered step's call is
// built by messages, the request DirectCall makes (directcall.go), and it must
// be spelled as the upstream the gateway was built with — servedAuth — not as
// the file's own auth. On this run those differ: the file names no auth of its
// own, so the run is the service's and must go out as an ordinary Anthropic
// call on the gateway's per-run token. Built from modelAuth it would be spelled
// vertex instead and refused for the CLOUD_ML_REGION and
// ANTHROPIC_VERTEX_PROJECT_ID names this job's environment does not carry.
func TestANoAuthRunsDirectCallNeverAsksForVertexNames(t *testing.T) {
	ctx := context.Background()
	var gotPath, gotKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		gotPath = req.URL.Path
		gotKey = req.Header.Get("x-api-key")
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("content-type", "application/json")
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	r := svcRun(t, "vertex", func(r *run) {
		// No ANTHROPIC_VERTEX_PROJECT_ID and no CLOUD_ML_REGION: the job holds
		// neither, and this call must not ask for one.
		r.d.Env = []string{credentialsServiceURLEnv + "=https://creds.example.run.app"}
		r.cfgRes = noAuthResolution()
	})
	r.gwAgent = &agent.Gateway{BaseURL: srv.URL, Token: "gw-run-token"}
	if got := r.servedAuth(); got != config.AuthCascade {
		t.Fatalf("servedAuth() = %q, want %s", got, config.AuthCascade)
	}

	ans, err := r.messages(ctx, r.gwAgent.BaseURL, r.gwAgent.Token, StepCall{Prompt: "judge this"}, 64)
	if err != nil {
		t.Fatalf("a service-routed no-auth run's direct call was refused: %v", err)
	}
	if ans.Text != "ok" {
		t.Errorf("the answer is %q, want %q", ans.Text, "ok")
	}
	if gotPath != "/v1/messages" {
		t.Errorf("the call went to %q, want the ordinary Anthropic path", gotPath)
	}
	if gotKey != "gw-run-token" {
		t.Errorf("x-api-key = %q, want the gateway's per-run token", gotKey)
	}
	if _, ok := gotBody["anthropic_version"]; ok {
		t.Errorf("the call is spelled as Vertex's: %v", gotBody)
	}
	if gotBody["model"] == nil {
		t.Errorf("the call names no model: %v", gotBody)
	}
}

// TestAVertexFileKeepsItsIdentityWithTheAddress: the launch hands the service's
// address to a `vertex` repository for its workflow secrets (D3326), so the
// address alone is not the fact that moves a run. A file that still writes
// `auth: vertex` is the unmigrated repository and keeps the job's own GCP
// identity (R3, CS6) — the guard vertexNamedByTheFile holds.
func TestAVertexFileKeepsItsIdentityWithTheAddress(t *testing.T) {
	// codingRun's job carries the credentials service's address.
	r := codingRun(t, "vertex", "enforce")
	r.cfgRes = vertexFileResolution()
	r.sess = svcSession(t)

	if r.vertexThroughService() || r.serviceModelPath() {
		t.Fatal("a file that writes auth: vertex is read as the service's just because its job carries the address")
	}
	if got := r.servedAuth(); got != "vertex" {
		t.Errorf("servedAuth() = %q, want vertex", got)
	}
	up, err := r.gatewayUpstream(context.Background())
	if err != nil {
		t.Fatalf("gatewayUpstream: %v", err)
	}
	if up.Kind != "vertex" || up.Token == nil || up.Service != nil {
		t.Errorf("an unmigrated vertex file's upstream is %+v, want the job's own GCP identity", up)
	}
}

// TestALocalNoAuthRunIsStillRefusedAsAVertexBudget: `fugaro exec` is the one
// local run, and it is never the credentials service's (vertexThroughService is
// false for it): a file naming no auth on a developer's machine still means
// Vertex on the developer's own credentials, which nothing caps. Under enforce
// it stays refused — the budget gate's own sentence, before any upstream.
func TestALocalNoAuthRunIsStillRefusedAsAVertexBudget(t *testing.T) {
	r := svcRun(t, "vertex", func(r *run) {
		r.d.Local = true
		r.cfgRes = noAuthResolution()
		r.spend = Spend{Mode: "enforce"}
	})
	if r.vertexThroughService() {
		t.Fatal("a local run is the credentials service's")
	}
	if err := r.checkBudget(context.Background()); !vertexRefused(err) {
		t.Fatalf("a local no-auth run under enforce was not refused as a Vertex budget: %v", err)
	}
}
