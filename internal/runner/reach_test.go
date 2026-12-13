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
// the account's own reach (projectpolicy.Account.Reach), never one spelling of
// it: a node written by the release that carries the mirror and a node written
// by the one that drops it are the same answer. The mirror's own case is pinned
// too, because Reach is what keeps a run bootstrapped on the earlier release
// running against a node that has moved on.
//
// The two tests are the same assertions over the two node shapes: the first
// fails while a guard reads accounts.<name>.allow_repos alone, the second fails
// if the fallback to it is lost.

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
	return accountRun(t, gcp.ProjectJobName("standard", "github", ""), slug, spec, p)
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
	if err := r.admitStageAccount(p, "review", config.DefaultClaudeAccount, "team-b"); err != nil {
		t.Fatalf("admitStageAccount = %v: a repointed stage keeps the account its launch resolved while that account's own list admits this repository", err)
	}
	if err := r.checkProjectJobAccount(ctx); err != nil {
		t.Fatalf("checkProjectJobAccount = %v: the job's token account admits this repository", err)
	}
	if walk := stageAccountCandidates(p, "github/acme/app", false); !slices.Contains(walk, reachNamed) {
		t.Fatalf("the account walk's list %v omits %q: a node that carries the account's own list alone still admits it", walk, reachNamed)
	}
}

// TestRunnerAdmitsByReach: the node the release after the mirror writes carries
// the account's own allow_data_to alone. Every guard admits on it, so a run
// that reads the node it was launched against keeps its account after the node
// moves on.
func TestRunnerAdmitsByReach(t *testing.T) {
	p := reachPolicy()
	for name, acct := range p.Accounts {
		acct.AllowDataTo, acct.AllowRepos = acct.AllowRepos, nil
		p.Accounts[name] = acct
	}
	admitsByReach(t, p)
}

// TestRunnerKeepsAccountOnMirrorOnlyNode: the node the earlier release writes
// carries the mirror alone. Reach answers it, so a run bootstrapped on that
// release keeps its account.
func TestRunnerKeepsAccountOnMirrorOnlyNode(t *testing.T) {
	admitsByReach(t, reachPolicy())
}
