package runner

// RA9 (docs/retire-agent-auth): a cloud run's agent environment reads no auth
// of the file's own. The runner's two environment builders — agentenv.go,
// which decides chainServed and resolves the stage accounts, and directcall.go,
// which spells a registered step's own call — ask the run's model path
// (modelAuth) and the upstream's (servedAuth), never r.cfg.Agent.Auth. What a
// cloud run's environment is, then, is the served arm (ChainServed) or the
// vertex arm, as `vertex` resolves today, and it gains no credential (A2, R1);
// the api-key and oauth arms agent.BuildEnv and GatewayVars keep are a local
// `fugaro exec` run's alone (R8, D3764).

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
)

// TestCloudRunEnvironmentReadsNoFileAuth: the files that build a cloud run's
// agent environment read no auth the file writes, and the environment they
// build is the served arm or the vertex arm, holding none of the file's
// credentials. The source half is what fails when a builder reaches for
// r.cfg.Agent.Auth directly; the behavioral half pins the two arms reading the
// run's model path delivers.
//
// There is one arm per row and no auth loop (RA27, R1): a cloud run reads no
// agent.auth, so its environment is the vertex arm where its job carries no
// credentials service and the served arm where it does — the file's key makes
// no difference to either.
func TestCloudRunEnvironmentReadsNoFileAuth(t *testing.T) {
	for _, name := range []string{"agentenv.go", "directcall.go"} {
		assertReadsNoFileAuth(t, name)
	}

	const (
		gatewayToken = "gw-run-token-0123456789"
		realKey      = "sk-ant-REALKEY-0123456789"
		oauthToken   = "sub-token-0123456789"
		gwURL        = "http://127.0.0.1:1"
	)
	// Every credential a file could name, all in the runner's environment at
	// once, so what is kept out is read off the answer and never off which name
	// a run happens to carry.
	parent := []string{
		"HOME=/home/fugaro", "PATH=/usr/bin",
		"ANTHROPIC_API_KEY=" + realKey,
		"CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken,
		"CLOUD_ML_REGION=us-east5", "ANTHROPIC_VERTEX_PROJECT_ID=proj-1234",
	}
	for _, c := range []struct {
		name string
		// served is whether this job carries the credentials service's address,
		// which is the whole of what tells the two arms apart (serviceModelPath).
		served bool
		// file is the retired auth the file writes, dropped on every ref: it
		// changes neither arm (R1).
		file string
	}{
		{name: "a job with no service is the vertex arm", file: "api-key"},
		{name: "a job the service serves is the served arm", served: true, file: config.AuthCascade},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Deps.Local is false: a cloud run, never a local invocation.
			r := svcRun(t, c.file, func(r *run) {
				if c.served {
					r.cfgRes = noAuthResolution()
					r.d.Env = append(parent, credentialsServiceURLEnv+"=https://creds.example")
				} else {
					r.d.Env = parent
				}
			})
			r.gwAgent = &agent.Gateway{BaseURL: gwURL, Token: gatewayToken}
			if got := r.chainServed(); got != c.served {
				t.Fatalf("chainServed() = %v, want %v: a cloud run is the served arm where its job carries the service and the vertex arm where it does not (A2, R1)", got, c.served)
			}
			env, _, err := agent.BuildEnv(r.d.Env, agent.EnvSpec{
				Auth: r.servedAuth(), Gateway: r.gateway(), ChainServed: r.chainServed(),
			})
			if err != nil {
				t.Fatalf("building the agent's environment: %v", err)
			}
			for _, gone := range []string{"ANTHROPIC_API_KEY=" + realKey, "CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken} {
				if containsEntry(env, gone) {
					t.Errorf("the cloud run's environment carries a credential the file names (%q): %v", gone, env)
				}
			}
			if c.served {
				if !containsEntry(env, "ANTHROPIC_API_KEY="+gatewayToken) {
					t.Errorf("a cloud run's environment is not the served arm's, which stands on the gateway's per-run token: %v", env)
				}
			} else if !containsEntry(env, "CLAUDE_CODE_USE_VERTEX=1") {
				t.Errorf("a vertex cloud run's environment is not the vertex arm: %v", env)
			}
		})
	}
}

// assertReadsNoFileAuth fails if the named file of this package reads the
// run's own file auth — a selector named Auth off something that names Agent,
// the shape retired_readers_guard_test.go sweeps for across the tree. A cloud
// run's environment builder may ask modelAuth or servedAuth; the file's raw
// auth is read in one place and nowhere else (R8, D3764).
func assertReadsNoFileAuth(t *testing.T, name string) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, nil, 0)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Auth" {
			return true
		}
		var b strings.Builder
		if err := printer.Fprint(&b, fset, sel.X); err != nil {
			return true
		}
		if strings.Contains(b.String(), "Agent") {
			t.Errorf("%s:%d reads the file's auth (%s.Auth): a cloud run's environment reads the run's model path (modelAuth) or the upstream's (servedAuth), never r.cfg.Agent.Auth (R8, D3764)",
				name, fset.Position(sel.Pos()).Line, b.String())
		}
		return true
	})
}
