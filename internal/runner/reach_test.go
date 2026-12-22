package runner

import (
	"context"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// The four guards in this package that hold a run's account to the published
// policy — the three admission checks and the account walk's own list — read
// the account's own reach (projectpolicy.Account.Reach), never a spelling of
// it: the record has one member (R1), and the retired allow_repos a node of the
// release behind carries is folded in at decode. So a guard reading Reach keeps
// a run bootstrapped on that release running against a node that has moved on.
//
// The test fails while a guard reads accounts.<name>.allow_repos alone, which
// no node this release writes carries.

// reachNamed is the named account the walk must list. The default account rides
// the walk's list whatever the node says, so only a named one shows whether the
// walk admitted it.
const reachNamed = "acme-personal"

// reachPolicy is the node both tests judge: the standard profile serves the
// default account and the named one, and each account's own list admits the
// fixture repository every guard can name (github/acme/app).
func reachPolicy() *projectpolicy.Policy {
	return servingPolicy([]string{reachNamed, config.DefaultClaudeAccount}, map[string][]string{
		reachNamed:                  {"github/acme/app"},
		config.DefaultClaudeAccount: {"github/acme/app"},
	})
}

// reachRun is the run the guards are asked about: one in the no-account job of
// the standard profile, whose token the default account's own reach bounds, for
// the fixture repository every guard can name.
func reachRun(t *testing.T, p *projectpolicy.Policy) *run {
	t.Helper()
	slug := identitySlug(t, "github", "acme/app")
	spec := &task.Spec{Version: 1, RunID: "20261213-031309-abcd", Repo: "acme/app", Ref: "main",
		Workflow: identityWorkflow, Task: "Add a feature"}
	return accountRun(t, gcp.ProfileJobName("standard", config.DefaultCatalogEntry), slug, spec, p)
}

// admitsByReach is the four guards' admission over one node: the account's own
// list admits this repository to every one of them.
func admitsByReach(t *testing.T, p *projectpolicy.Policy) {
	t.Helper()
	ctx := context.Background()
	r := reachRun(t, p)
	if admits, err := r.accountAdmitsRepo(ctx, config.DefaultClaudeAccount); err != nil || !admits {
		t.Fatalf("accountAdmitsRepo = %v, %v: the account's own list admits this repository", admits, err)
	}
	if err := r.admitStageAccount(ctx, p, "review", config.DefaultClaudeAccount, "team-b"); err != nil {
		t.Fatalf("admitStageAccount = %v: a repointed stage keeps the account its launch resolved while that account's own list admits this repository", err)
	}
	if err := r.checkProjectJobAccount(ctx); err != nil {
		t.Fatalf("checkProjectJobAccount = %v: the job's token account admits this repository", err)
	}
	if walk, err := stageAccountCandidates(ctx, p, nil, "github/acme/app", false); err != nil || !slices.Contains(walk, reachNamed) {
		t.Fatalf("the account walk's list %v omits %q: a node that carries the account's own list alone still admits it", walk, reachNamed)
	}
}

// TestRunnerAdmitsByReach: the node carries the account's own allow_data_to
// alone (R1), and every guard admits on it, so a run that reads the node it was
// launched against keeps its account after the node moves on.
func TestRunnerAdmitsByReach(t *testing.T) {
	admitsByReach(t, reachPolicy())
}
