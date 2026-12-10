package infra

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// projectJobsReachRepoLC is the bitbucket repository the account below reaches,
// beside projectJobRepoLC's github one: the provider of the account's own
// repository is what qualifies its reach.
const projectJobsReachRepoLC = "  acme/widgets: { provider: bitbucket, base_branch: master, workflows: [web] }\n"

// projectJobsReachLC is a config whose account reaches one repository and whose
// profile, on another provider, admits the same owner/name. The account's own
// allow_data_to names acme/widgets, and repos.acme/widgets says bitbucket, so
// its reach is bitbucket/acme/widgets and nothing else. The profile's provider
// is github and its allow_repos names github/acme/widgets — a repository the
// account's own record does not reach.
//
// Under projectpolicy.DeriveAccounts the profile's claude_accounts made the
// difference: the account's list was qualified with the NAMING PROFILE's
// provider, so listing the account on a github profile widened its reach to
// github/acme/widgets and the deploy accepted the profile. The account's record
// is what decides now (D3800/D3805), so the deploy refuses a profile that
// admits a repository the account does not.
const projectJobsReachLC = `claude_accounts:
  team-a: { allow_data_to: [acme/widgets] }
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/widgets], claude_accounts: [team-a] }
`

// TestProjectJobsDeriveOwnAccounts: the project-job deploy judges a profile
// against the accounts block the account's OWN record derives, not one a
// profile widens (D3800/D3805) — the same rule `project profile` holds an edit
// to. The fixture's repository is enrolled (bitbucket), so gateAccounts leaves
// it to the record alone, and a profile of another provider admitting the same
// owner/name must not be covered by it: the deploy refuses.
//
// The mutation is re-pointing the gate at
// projectpolicy.DeriveAccounts(... PolicyRepoAccounts()) again: the profile's
// provider then reappears on the account, the profile is covered, the deploy
// lands, and this test fails on a deploy that accepts what the account's own
// record does not admit.
func TestProjectJobsDeriveOwnAccounts(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+projectJobsReachRepoLC+m5Additions+projectJobsReachLC)
	_, err := ProjectJobs(lc, "fugaro-runs-proj-1234", false)
	if err == nil {
		t.Fatalf("the deploy accepted a profile admitting a repository the account's own record does not reach")
	}
	for _, want := range []string{"team-a", "github/acme/widgets"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
}

// projectJobsRemovedRepoLC is the state `fugaro project repos rm` leaves
// behind: the profile still names the repository the removal dropped, and the
// account's own allow_data_to still reaches it, because the removal deletes
// repos.<key> and touches nothing else (T6 narrows the profile's list; until
// then both stand). acme/webapp stays enrolled, so the account's own record —
// which acme/other cannot be on, having no repos entry to read a provider
// from — still carries the account.
const projectJobsRemovedRepoLC = `claude_accounts:
  team-a: { allow_data_to: [acme/other, acme/webapp] }
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/other, github/acme/webapp], claude_accounts: [team-a] }
`

// TestProjectJobsConvergeAfterARepositoryIsRemoved: `fugaro update` converges a
// config a `fugaro project repos rm` left behind, whose profile still admits
// the repository the removal dropped. The account's own record cannot carry
// acme/other (no repos entry, so no provider), and the retained subset rule
// (D3805) judged against that record alone would stall update on a repository
// the record cannot see. gateAccounts widens the rule with the union the
// publisher still writes, and the deploy lands, one job per (profile, provider,
// account).
func TestProjectJobsConvergeAfterARepositoryIsRemoved(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+projectJobsRemovedRepoLC)
	jobs, err := ProjectJobs(lc, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatalf("update refused a config a repos rm left behind: %v", err)
	}
	if _, ok := jobs[gcp.ProjectJobName("standard", "github", "team-a")]; !ok {
		t.Errorf("the deploy built no job for the profile and account the config still names: %v", slices.Sorted(maps.Keys(jobs)))
	}
}
