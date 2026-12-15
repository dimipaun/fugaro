package infra

import (
	"maps"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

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
// acme/other (no repos entry, so no provider) — the subset rule that once
// refused such a profile is gone (D4191) — and the deploy lands, one job per
// (profile, provider, account).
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
