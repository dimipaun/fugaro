package infra

import (
	"maps"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// projectJobsPatternAccountLC is a config carrying an account whose
// allow_data_to names a whole workspace (D3937). acme/* matches the enrolled
// repository acme/webapp; the profile does not name the account, so the
// pattern is the credentials service's to serve, not a profile's list (F22).
const projectJobsPatternAccountLC = `claude_accounts:
  acme-personal: { allow_data_to: [acme/*] }
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/webapp] }
`

// TestProjectJobsAcceptsPatternAccount: `fugaro update`'s deploy gate does not
// stall on a config carrying an account whose allow_data_to is a workspace
// pattern. The gate derives the accounts block with no allow_repos in hand
// (R7), so the pattern reaches the concrete enrolled repository it matches and
// no pattern; before T4 the config would not load, `ws/*` being refused as
// "must be a repository as owner/name".
func TestProjectJobsAcceptsPatternAccount(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+projectJobsPatternAccountLC)
	jobs, err := ProjectJobs(lc, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatalf("the deploy stalled on an account whose allow_data_to is a workspace pattern: %v", err)
	}
	if !slices.Contains(slices.Sorted(maps.Keys(jobs)), gcp.ProjectJobName("standard", "github", "")) {
		t.Errorf("the deploy built no job for the profile: %v", slices.Sorted(maps.Keys(jobs)))
	}
}
