package runner_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
)

// The accounting of the one run the owner's B0 ruling admits
// (docs/mixed-credentials/spec.md §5, §11; task B4). A stage the run's
// stage-scoped Claude OAuth account serves sends its calls straight to
// Anthropic, so the gateway's ledger never sees them and the only figure the
// run has for that stage is Claude Code's own: notional dollars, recorded
// beside the gateway's billed ones, in no cap and in no total.

// accountToken is the account's token where the job mounts it: in the
// runner's own environment, long enough that the redactor registers it
// (registerModelCredentials).
const accountToken = "oauth-token-abcdef"

// accountNode is the published policy node that names the stage account: the
// rung the ruling admits, and the only rung that may opt an api-key run into
// the mix (docs/mixed-credentials/spec.md §11). The fixture's own repository is
// admitted, as any node a run of it reads must admit: a published node that is
// silent about allow_repos admits no repository at all (projectpolicy.AdmitRepo).
func accountNode(account string) string {
	return fmt.Sprintf(`{"version":%d,"allow_repos":["github/acme/*"],"claude_account_stages":{"review":%q}}`, projectpolicy.Version, account)
}

// accountReview is a review stage the account served: it ends the loop with
// its verdict and reports the figure Claude Code has for the stage it paid
// for itself -- a figure the gateway never settled, so it is the only one
// this stage's run ever has.
func accountReview(verdict string, usd float64) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := review(verdict, 0)(t, ctx, req)
		res.CostUSD = usd
		return res, err
	}
}

// boundedStage asserts what bounds a stage the gateway never sees: the
// workflow's own timeouts.stage, and agent.max_budget_usd handed to Claude
// Code as --max-budget-usd. For such a stage those two are the whole of its
// bounds -- no cap of the run's applies, and the run's budget.per_run_usd does
// not bind it (P15) -- so they are pinned on the stage itself rather than on
// the run.
func boundedStage(inner step, within time.Duration, maxUSD float64) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		t.Helper()
		dl, ok := ctx.Deadline()
		if !ok {
			t.Fatal("the stage has no deadline: the workflow's timeouts.stage does not bind it")
		}
		if left := time.Until(dl); left <= 0 || left > within {
			t.Fatalf("the stage's deadline is %v away, want no more than the workflow's timeouts.stage (%v)", left, within)
		}
		if req.MaxBudgetUSD != maxUSD {
			t.Fatalf("the stage's --max-budget-usd is %v, want the workflow's agent.max_budget_usd (%v)", req.MaxBudgetUSD, maxUSD)
		}
		return inner(t, ctx, req)
	}
}

// mixedAccountConfig is the fixture's configuration as the ruling's run has
// it: the coder on the gateway's Claude model and the reviewer on the account,
// with the account stage's own bound and its own budget spelled out.
func mixedAccountConfig(t *testing.T, maxBudgetUSD string, stageWithin string) string {
	t.Helper()
	cfg := gwRolesConfig(t)
	withBudget := strings.Replace(cfg, "  review_rounds: 2\n", "  review_rounds: 2\n  max_budget_usd: "+maxBudgetUSD+"\n", 1)
	if withBudget == cfg {
		t.Fatal("the fixture has no review_rounds line")
	}
	out := strings.Replace(withBudget, "stage: 2m", "stage: "+stageWithin, 1)
	if out == withBudget {
		t.Fatal("the fixture has no timeouts.stage line")
	}
	return out
}

// mixedAccountRun is the whole run the ruling admits, end to end: the
// fixture's repository with an account's token in the job's environment, the
// node that names the account for review, and the backend the policy read and
// the notional counters need.
func mixedAccountRun(t *testing.T, account string) *bk {
	t.Helper()
	// One reply, for the coder's one call: the account stage's own call never
	// reaches the gateway, so a run that made it there would leave this
	// fixture answering a call no stage of it makes.
	g := newGW(t, mixedAccountConfig(t, "3", "30s"), "enforce", "50", out4k())
	g.deps.Env = append(filterEnv(g.deps.Env, "CLAUDE_CODE_OAUTH_TOKEN"), "CLAUDE_CODE_OAUTH_TOKEN="+accountToken)
	return publishPolicy(t, g, accountNode(account))
}

// crossCheckedStage reports whether the run's log carries a cost cross-check
// warning about the named stage.
func crossCheckedStage(logs, stage string) bool {
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, "cost cross-check") && strings.Contains(line, "stage="+stage) {
			return true
		}
	}
	return false
}

// TestModelCredentialsAreRegisteredBeforeBootstrap: the runner registers the
// model credentials its own environment holds (registerModelCredentials) at
// the top of Run, before bootstrap starts the gateway or the first stage. The
// registration does not ride on the stage that happens to use the token
// (docs/mixed-credentials/spec.md §11, "Who holds the token, and when"): a
// mixed run holds the account's token in the runner's environment for the
// whole run, so there must be no stage — the coder's, a review's, or one a
// later recipe adds — whose transcript or log line could carry it because the
// redactor did not know it yet.
//
// The mutation this fails on is moving the call below bootstrap: the token is
// still registered before any stage runs in most orderings, and the run reads
// the same either way — which is exactly why the observation is the run's own
// secret list at the moment Run hands it over.
func TestModelCredentialsAreRegisteredBeforeBootstrap(t *testing.T) {
	h := newHarness(t, "", nil)
	h.deps.Env = append(filterEnv(h.deps.Env, "CLAUDE_CODE_OAUTH_TOKEN"), "CLAUDE_CODE_OAUTH_TOKEN="+accountToken)
	var atStart []string
	runner.OnRun(t, func(r *runner.RunHandle) { atStart = r.Secrets() })
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(atStart, accountToken) {
		t.Fatalf("the run started with a model credential in its environment that the redactor did not know: %v", atStart)
	}
}
