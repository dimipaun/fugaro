package runner

// CS5: Vertex is no longer refused under `enforce` (docs/model-credentials-routing,
// implementation-plan.md). One test per clause of the task's acceptance:
//
//   - TestVertexInAChainIsAcceptedUnderEnforce — a run whose model path is the
//     credentials service's has its Vertex calls made by the service, on the
//     service's own identity and capped as a key's (D3174): neither
//     VertexBudgetRefusal nor the refusal of a pool with a Vertex member fires
//     for it.
//   - TestLegacyVertexIsStillRefusedUnderEnforce — an unmigrated repository
//     whose file still says `auth: vertex` runs on the job's own GCP identity
//     whatever its job carries, so both refusals stand.
//
// The fact both turn on is the run's model path (serviceModelPath) and never
// the service's address on the job: a launch hands the address to a job whose
// document it could not read (internal/cli's credentialsServiceLaunchEnv), so
// a `vertex` run can carry it while its Vertex calls are still the job's own.
// The CLI's halves of the same rule (validate, update --repo) read the local
// config, which a run has no document for, and this release leaves them
// refusing: a `vertex` run never takes the service here (the switch serves it
// none), so a gate lifting the refusal would green-light a run this file's
// TestLegacyVertexIsStillRefusedUnderEnforce refuses. CS6 moves both, and
// internal/cli's TestTheVertexRefusalAgreesWithTheRunner holds the two answers
// on one fixture.

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/recipe"
)

// vertexServiceEnv is the job's entry that says the installation's credentials
// service is where this repository's model calls go
// (credentialsServiceURLEnv).
func vertexServiceEnv() []string {
	return []string{credentialsServiceURLEnv + "=https://creds.example.run.app"}
}

// vertexPool is the pool D1626 refuses under enforce: a subscription beside the
// built-in Vertex credential, which no layer defines (config.CredentialVertex).
func vertexPool() config.Pool {
	return config.Pool{Name: "with-vertex", Members: []string{"acct-one", "vertex"}}
}

// enforceSpend is the mode both clauses are judged under, with a cap so the
// api-key arm of checkBudget does not halt the served run for the reason that
// has nothing to do with Vertex.
func enforceSpend() Spend {
	return Spend{Mode: "enforce", Cap: 5}
}

// vertexRefused reports whether err is one of the two refusals D3174 lifts.
func vertexRefused(err error) bool {
	return err != nil && strings.Contains(err.Error(), VertexBudgetRefusal)
}

// TestVertexInAChainIsAcceptedUnderEnforce (CS5, D3174): a run the service
// serves — its model path is the credentials service's — is no longer refused
// for a chain that names Vertex. The service calls Vertex on its own identity
// and the gateway prices and settles the call as it does a key's, so there is
// no uncapped path for either refusal to be about: the run goes on to the
// checks that judge every other run, and neither of the two refusals is one of
// them.
func TestVertexInAChainIsAcceptedUnderEnforce(t *testing.T) {
	ctx := context.Background()
	// The switch's arm, which is the served path this release has: a served
	// auth whose job carries the address, with a pool naming the credential.
	r, _ := poolRun(t, poolSpec{access: "with-vertex", pools: []config.Pool{vertexPool()},
		creds: poolCreds("acct-one"), model: poolDirectModel, env: vertexServiceEnv()})
	if !r.vertexServedByTheService() {
		t.Fatal("a run whose model path is the credentials service's is not read as served by it")
	}
	r.spend = enforceSpend()
	if err := r.checkBudget(ctx); vertexRefused(err) {
		t.Fatalf("a run the credentials service serves was refused for naming Vertex: %v", err)
	}
	if got := r.vertexPoolRefusal(ctx); got != "" {
		t.Fatalf("a pool listing the built-in vertex was refused for a run the service serves: %q", got)
	}
	// The `vertex` file's own arm, which reaches the same answer the other way:
	// a review class run's model path is the service's (modelAuth), so its
	// Vertex calls are the service's too, whatever its file says.
	r, _ = poolRun(t, poolSpec{auth: "vertex", access: "with-vertex", pools: []config.Pool{vertexPool()},
		creds: poolCreds("acct-one"), model: poolDirectModel, env: vertexServiceEnv()})
	r.spec.Mode = recipe.ModeReview
	r.job = jobTriple{Profile: "standard", Provider: "github", Account: "default-review", Class: classReview}
	if !r.vertexServedByTheService() {
		t.Fatal("a vertex file whose model path is the service's is not read as served by it")
	}
	r.spend = enforceSpend()
	if err := r.checkBudget(ctx); vertexRefused(err) {
		t.Fatalf("a vertex file whose model path is the service's was refused under enforce: %v", err)
	}
	if got := r.vertexPoolRefusal(ctx); got != "" {
		t.Fatalf("a pool listing the built-in vertex was refused for a run the service serves: %q", got)
	}
}

// TestLegacyVertexIsStillRefusedUnderEnforce (CS5, D1626): a vertex run whose
// job carries no credentials service address runs on the job's own GCP
// identity, which nothing caps, so the refusal stands at bootstrap and for a
// pool that lists the credential. A job carrying the address is served: release
// 2 has no job account holding the Vertex permission (X8), so the address is
// the fact and both refusals stand down.
func TestLegacyVertexIsStillRefusedUnderEnforce(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		env    []string
		served bool
	}{
		{"a job with no address", nil, false},
		{"a job carrying the address", vertexServiceEnv(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := poolRun(t, poolSpec{auth: "vertex", model: poolDirectModel, env: tc.env})
			if got := r.vertexServedByTheService(); got != tc.served {
				t.Fatalf("vertexServedByTheService = %v, want %v", got, tc.served)
			}
			r.spend = enforceSpend()
			if err := r.checkBudget(ctx); vertexRefused(err) == tc.served {
				t.Fatalf("checkBudget under enforce: %v (served %v)", err, tc.served)
			}
			r, _ = poolRun(t, poolSpec{auth: "vertex", access: "with-vertex", pools: []config.Pool{vertexPool()},
				creds: poolCreds("acct-one"), model: poolDirectModel, env: tc.env})
			r.spend = enforceSpend()
			got := r.vertexPoolRefusal(ctx)
			if tc.served {
				if got != "" {
					t.Fatalf("a served run's pool listing vertex was refused: %q", got)
				}
				return
			}
			if !strings.Contains(got, VertexBudgetRefusal) || !strings.Contains(got, "with-vertex") || !strings.Contains(got, "vertex") {
				t.Fatalf("a pool listing the built-in vertex was not refused: %q", got)
			}
		})
	}
}
