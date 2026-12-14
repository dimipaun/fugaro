package cli

//fugaro:labels run

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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

// TestOAuthAccountRefusalNamesTokenProfileAndFix is the gate's text: one
// function decides both halves — the account a launch may target and the
// refusal of the ones it may not — and every refusal names the account, the
// token and the profile it is about, while nothing else is refused at all.
//
// Mutation (run, restore): read the run's selection without the profile's own
// job set — `if !slices.Contains(...)` dropped from projectJobAccountFor — and
// the oauth rows naming an account the profile serves no job for stop being
// refused: the launch is admitted onto a job whose token the run's own
// configuration did not choose.
func TestOAuthAccountRefusalNamesTokenProfileAndFix(t *testing.T) {
	serving := projectpolicy.Profile{JobProfile: config.JobProfile{
		Provider:       "github",
		ClaudeAccounts: []string{"acme-personal", config.DefaultClaudeAccount},
	}}
	plain := projectpolicy.Profile{JobProfile: config.JobProfile{Provider: "github"}}
	p := &projectpolicy.Policy{Version: projectpolicy.Version, Accounts: map[string]projectpolicy.Account{
		"acme-personal":             {AllowDataTo: []string{"github/acme/app"}},
		config.DefaultClaudeAccount: {AllowDataTo: []string{"github/acme/app"}},
	}}
	cases := []struct {
		name    string
		auth    string
		acct    string
		profile projectpolicy.Profile
		want    string // the account the launch targets; "" is the no-account job
		refuse  bool
	}{
		{name: "an oauth workflow on the default account, which the profile serves", auth: "oauth", profile: serving},
		{name: "an oauth workflow on a named account the profile serves", auth: "oauth", acct: "acme-personal", profile: serving, want: "acme-personal"},
		{name: "an oauth workflow on the default account of a profile that does not list it", auth: "oauth", profile: plain, refuse: true},
		{name: "an oauth workflow on a named account of a profile that serves none", auth: "oauth", acct: "acme-personal", profile: plain, refuse: true},
		// A named account is only ever selected by a workflow whose auth is
		// oauth (claudeAccountAllowed, run.go), and spec.OAuthToken is empty
		// for the default account (run.go sets it only for another one), so a
		// selected name on a non-oauth run is refused before this gate. What
		// the gate itself must not do is put such a run on an account job: the
		// job a run is launched on is chosen by the run's own credential, and
		// nothing a task.json or a flag carries can move it there.
		{name: "an api-key workflow", auth: "api-key", profile: serving},
		{name: "a vertex workflow with a stale selection", auth: "vertex", acct: "acme-personal", profile: serving},
		{name: "no auth resolved", auth: "", profile: serving},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := projectJobAccountFor(p, "standard", c.profile, c.auth, c.acct, "github", "acme/app")
			if !c.refuse {
				if err != nil {
					t.Fatalf("no Claude account is refused here, so the launch is admitted: %v", err)
				}
				if got != c.want {
					t.Fatalf("the launch targets the account %q, want %q", got, c.want)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v (%d), want a user error", err, ExitCode(err))
			}
			msg := err.Error()
			for _, want := range []string{"standard", "claude_accounts", "CLAUDE_CODE_OAUTH_TOKEN", "no claim was taken"} {
				if !strings.Contains(msg, want) {
					t.Errorf("the refusal does not name %q: %v", want, err)
				}
			}
			account := c.acct
			if account == "" {
				account = config.DefaultClaudeAccount
			}
			if !strings.Contains(msg, account) || !strings.Contains(msg, config.ClaudeAccountSecret(account)) {
				t.Errorf("the refusal does not name the account %q and its token %s: %v", account, config.ClaudeAccountSecret(account), err)
			}
			// It names the setting, never the file that carries it: the profile
			// a launch runs on is the published policy's, and the account list
			// is the project's local config's, so blaming fugaro.yaml would
			// send the operator to the wrong place.
			if strings.Contains(msg, "fugaro.yaml") {
				t.Errorf("the refusal blames a file for a setting it cannot attribute: %v", err)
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
