package runner

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// The three guards in this package that hold a run's account to the published
// policy read the account's own reach (projectpolicy.Account.Reach), never one
// spelling of it: a node written by the release that carries the mirror and a
// node written by the one that drops it are the same answer. The mirror's own
// case is pinned too, because Reach is what keeps a run bootstrapped on the
// earlier release running against a node that has moved on.
//
// The two tests are the same assertions over the two node shapes: the first
// fails while a guard reads accounts.<name>.allow_repos alone, the second
// fails if the fallback to it is lost.

// reachRun is the run the guards are asked about: one in the no-account job of
// the standard profile, whose token the default account's own reach bounds, for
// the fixture repository every guard can name (github/acme/app).
func reachRun(t *testing.T, p *projectpolicy.Policy) *run {
	t.Helper()
	slug := identitySlug(t, "github", "acme/app")
	spec := &task.Spec{Version: 1, RunID: "20261213-031309-abcd", Repo: "acme/app", Ref: "main",
		Workflow: identityWorkflow, Task: "Add a feature"}
	return accountRun(t, gcp.ProjectJobName("standard", "github", ""), slug, spec, p)
}

// admitsByReach is the three guards' admission over one node: the account's own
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
}

// TestRunnerAdmitsByReach: the node the release after the mirror writes carries
// the account's own allow_data_to alone. Every guard admits on it, so a run
// that reads the node it was launched against keeps its account after the node
// moves on.
func TestRunnerAdmitsByReach(t *testing.T) {
	p := servingPolicy([]string{config.DefaultClaudeAccount}, map[string][]string{
		config.DefaultClaudeAccount: {"github/acme/app"},
	})
	acct := p.Accounts[config.DefaultClaudeAccount]
	acct.AllowDataTo, acct.AllowRepos = acct.AllowRepos, nil
	p.Accounts[config.DefaultClaudeAccount] = acct
	admitsByReach(t, p)
}

// TestRunnerKeepsAccountOnMirrorOnlyNode: the node the earlier release writes
// carries the mirror alone. Reach answers it, so a run bootstrapped on that
// release keeps its account.
func TestRunnerKeepsAccountOnMirrorOnlyNode(t *testing.T) {
	p := servingPolicy([]string{config.DefaultClaudeAccount}, map[string][]string{
		config.DefaultClaudeAccount: {"github/acme/app"},
	})
	admitsByReach(t, p)
}
