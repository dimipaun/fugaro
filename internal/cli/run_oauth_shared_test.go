package cli

//fugaro:labels run

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// An OAuth launch onto a shared project job (plan task 3.4a, the owner's ruling
// of 2026-10-17, replaced by task 3's gate — design §4.4 rows 4 to 6): a shared
// project job may serve a named Claude account, because each account has a job
// of its own whose container holds that account's token (config.ProjectJobAccounts,
// internal/infra's ProjectJobs). What remains refused is everything that would
// put a run on a job whose credential is not the run's own:
//
//   - an OAuth launch whose account the selected profile serves no job for —
//     including the default account on a profile that does not list `default`,
//     whose job mounts no token at all (design §4.4 rows 5 and 9);
//   - a launch whose repository the account's own policy list does not cover
//     (rows 3 and 4);
//   - a non-OAuth launch onto an account job, which is the runner's own half
//     (row 6).
//
// Every one of them is refused where the job is decided, before the claim,
// before the budget token and before any Cloud Run call, and the refusal is
// scoped to shared project jobs: a repository that still has its own job — one
// of an installation that has published no profile for its provider, which is
// what keeps a workflow off a shared job since D2304 (the profile decides the
// job, not the workflow's checkout) — launches an OAuth run exactly as it
// always has.

// TestOAuthAccountRefusalNamesTokenProfileAndFix is the gate's text: a profile
// serves no account of its own (job-model P5), so an oauth run and an axis
// value are refused where the job is decided, naming the account and the
// profile, and every other run targets the profile's one job.
//
// Mutation (run, restore): drop the `auth == "oauth"` arm from
// projectJobAccountFor, and the oauth rows are admitted onto a job whose
// credential the run's own configuration did not choose.
func TestOAuthAccountRefusalNamesTokenProfileAndFix(t *testing.T) {
	cases := []struct {
		name   string
		auth   string
		acct   string
		refuse bool
	}{
		{name: "an oauth workflow on the default account", auth: "oauth", refuse: true},
		{name: "an oauth workflow on a named account", auth: "oauth", acct: "acme-personal", refuse: true},
		{name: "an api-key workflow naming the project key", auth: "api-key", acct: config.AnthropicKeyAccount, refuse: true},
		{name: "a vertex workflow naming the project key", auth: "vertex", acct: config.AnthropicKeyAccount, refuse: true},
		{name: "an api-key workflow", auth: "api-key"},
		{name: "a vertex workflow with a stale selection", auth: "vertex", acct: "acme-personal"},
		{name: "no auth resolved", auth: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := projectJobAccountFor("standard", c.auth, c.acct)
			if !c.refuse {
				if err != nil || got != "" {
					t.Fatalf("projectJobAccountFor = %q, %v; want the profile's one job", got, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v (%d), want a user error", err, ExitCode(err))
			}
			account := c.acct
			if account == "" {
				account = config.DefaultClaudeAccount
			}
			msg := err.Error()
			for _, want := range []string{account, "nothing was launched"} {
				if !strings.Contains(msg, want) {
					t.Errorf("the refusal does not name %q: %v", want, err)
				}
			}
			if len(msg) > 200 {
				t.Errorf("the refusal is %d characters: %v", len(msg), err)
			}
		})
	}
}

// TestOAuthLaunchOnALegacyJobIsUnchanged is the ruling's second test: the
// refusal is scoped to shared project jobs, so an OAuth run whose workflow
// keeps a per-repository job — here the project has published no profile for
// its provider, so its workflows keep the jobs of their own (D2304: the job
// model is the profile's decision and not the workflow's checkout) — launches
// exactly as it did, on the job of its own (slug, workflow, account) variant.
//
// Mutation (run, restore): refuse every OAuth launch instead of only the ones
// that target a shared job — this launch stops, and the run's own job, the one
// that mounts its account's token, is never used.
