package agent

// X1 (release 2): the subscription token's old path goes
// (docs/model-credentials-routing, implementation-plan.md). One test per clause
// of the task's acceptance:
//
//   - TestNoCredentialInAnyEnvironment — no environment this function builds
//     carries a subscription token or a model key, whatever the auth and
//     whatever a workflow declares.
//
// The third clause — the release-1 branch of a job's environment is deleted —
// is the same fact from the other side: with EnvSpec.ChainServed the whole of
// what a job's environment is (runner.agentenv's chainServed), the arm that
// built a job's environment from its own document, and the declared-mount path
// behind it, are gone.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestNoCredentialInAnyEnvironment (X1): a declared mount of a model credential
// reaches no environment, whatever auth a repository's file still names and
// whatever fact the run carries. The subscription token and the key are the
// credential the run's own auth delivers — the gateway's per-run token where
// one stands in (AB1b), the run's own where the file names one — and never
// something a hidden secret-list length decides. A declaration that would mount
// one is refused rather than mounted, which is the direction the point closest
// to the real credential fails in.
//
// Red step: on the release-1 branch the declaration loop asked its
// model-credential rule only of the cascade spelling, so every row below whose
// auth is not the cascade's reaches the environment with the job's own key or
// subscription token in it.
func TestNoCredentialInAnyEnvironment(t *testing.T) {
	token := "oauth-" + strings.ReplaceAll(t.Name(), "/", "-")
	key := "key-" + strings.ReplaceAll(t.Name(), "/", "-")
	parent := []string{"PATH=/bin",
		"ANTHROPIC_API_KEY=" + key, "CLAUDE_CODE_OAUTH_TOKEN=" + token,
		"CLOUD_ML_REGION=us-east5", "ANTHROPIC_VERTEX_PROJECT_ID=x1-project"}

	// Every auth a document can spell, with and without the chain's own fact: a
	// job reaches this function with the chain set (the runner passes it for
	// every job, X1), and the release-1 shapes are kept as the rows that must
	// hold anyway. The four spellings are the arms below and no others.
	for _, auth := range []string{"oauth", "api-key", "vertex", config.AuthCascade} {
		for _, declared := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"} {
			for _, chain := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/chain=%v", auth, declared, chain), func(t *testing.T) {
					env, secretValues, err := BuildEnv(parent, EnvSpec{Auth: auth, ChainServed: chain,
						Gateway: testGateway, Secrets: []string{declared}})
					if err != nil {
						if env != nil || secretValues != nil {
							t.Fatalf("a refused declaration built env %v, secrets %v", env, secretValues)
						}
						return
					}
					// What may stand in ANTHROPIC_API_KEY is the gateway's own
					// per-run token and nothing else (AB1b, the api-key and
					// cascade arms): the real key is registered for redaction
					// and reaches no environment, and a vertex run routes by
					// ANTHROPIC_VERTEX_BASE_URL instead of by a key.
					if got := envValue(env, "ANTHROPIC_API_KEY"); got != "" && got != testGateway.Token {
						t.Errorf("ANTHROPIC_API_KEY = %q, want the gateway's token or no key at all", got)
					}
					if got := envValue(env, "CLAUDE_CODE_OAUTH_TOKEN"); got != "" {
						t.Errorf("CLAUDE_CODE_OAUTH_TOKEN = %q, want no subscription token", got)
					}
					for _, kv := range env {
						if strings.Contains(kv, token) || strings.Contains(kv, key) {
							t.Errorf("a declared mount put a model credential in the environment: %s", kv)
						}
					}
					// An environment was really built, and it is the gateway's:
					// no row here is admitted into an environment with no
					// routing under it.
					if envValue(env, "ANTHROPIC_BASE_URL") == "" && envValue(env, "ANTHROPIC_VERTEX_BASE_URL") == "" {
						t.Errorf("the environment carries no routing variable: %v", env)
					}
				})
			}
		}
	}
}

// The boundary this test must not cross is the local invocation, which release
// 2 leaves exactly as it was: `fugaro exec` runs on the developer's own
// credentials and its document's auth is the whole of its model path (D149,
// D3073). TestAnOAuthRunIsUnchanged (env_always_test.go) pins that shape, and
// every environment this file builds is a job's.
