package infra

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestNoJobPerAccount pins JX7 (docs/job-model/implementation-plan.md): the
// infra plans one job per fugaro.yaml workflow, on the default Claude account,
// and no job, service account or mounted secret per named account (the
// handed-over X7 of docs/model-credentials-routing). A run's stage account
// reaches the credentials service, so no job of the account's own carries its
// token any more, and an installation still holding one converges: the spec
// stops producing it and update retires it.
//
// The named-account axis is unreachable from a repository file: the key that
// named it is gone (X2), so the fixture is an ordinary repository and no job
// is planned for an account of the allow-list.
func TestNoJobPerAccount(t *testing.T) {
	in := repoRootInputs(t, "")
	if !slices.Contains(config.AllowedClaudeAccounts(in.LC.ClaudeAccounts, in.Repo), "bmb") {
		t.Fatal("fixture bug: the local config names no Claude account this repository may use")
	}

	rs, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(rs.Workflows), len(in.Cfg.Workflows); got != want {
		t.Errorf("Repo planned %d jobs, want %d (one per workflow, none per account): %v",
			got, want, slices.Sorted(maps.Keys(rs.Workflows)))
	}
	for key, ws := range rs.Workflows {
		if key != ws.Name {
			t.Errorf("workflow job %q is a variant of %q: the infra plans no job per account", key, ws.Name)
		}
	}
	for logical := range rs.Secrets {
		if strings.HasPrefix(logical, config.ClaudeOAuthTokenPrefix) {
			t.Errorf("the spec plans the named account's secret %q: no job mounts it any more", logical)
		}
	}

	secrets, err := RequiredSecrets(in.Cfg, in.LC, in.Repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, logical := range secrets {
		if strings.HasPrefix(logical, config.ClaudeOAuthTokenPrefix) {
			t.Errorf("RequiredSecrets names the per-account secret %q", logical)
		}
	}

	// WorkflowAccounts is NOT the job set, and Repo's narrowing must not reach
	// it: the credentials service's bundle readiness gate requires the bundle
	// to hold a token for every account it names (init_credentials.go's
	// credentialsBundleServes), because a launch may name another allow-listed
	// account with --token and the service refuses a run whose account it holds
	// no credential for — so the accounts the allow-list admits are still its
	// answer, and only Repo's jobs are the default account's.
	if got := WorkflowAccounts(in.Cfg, in.LC, in.Repo); !slices.Contains(got, "bmb") {
		t.Errorf("WorkflowAccounts = %v, want the allow-listed account bmb: the bundle readiness gate reads this list, and a repository whose bundle lacks that account's token would be recorded served", got)
	}

	// The table is one row per repository and names no workflow (J5d-a): the
	// variant row (web_bmb) is what this checks is gone, and a row that still
	// named a workflow would be one.
	jobs, err := CredentialsJobAccounts(in.LC)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.Workflow != "" {
			t.Errorf("the credentials service's job table plans the row %q: no job per account", j.Workflow)
		}
	}

	// A release-1 installation still holds the variant's job. The spec no
	// longer produces the address, so update retires it (design §2 row A): a
	// retirement deletes the orphaned job with the executions on it.
	const orphan = `module.repo.module.workflow["web_bmb"].google_cloud_run_v2_job.this[0]`
	rets := Retirements([]string{orphan}, rs)
	if len(rets) != 1 || rets[0].Kind != "workflow job" || !strings.Contains(rets[0].Cause, "bmb") {
		t.Errorf("Retirements(%s) = %+v, want the orphaned variant job with bmb in its cause", orphan, rets)
	}
}
