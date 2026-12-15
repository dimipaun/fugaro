package infra

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestSharedJobProviderIsTheProvidersList: SharedJobProvider is the one place
// "a shared project job serves this provider" is decided, and both sides of it
// ask — the deployer skips a profile it does not serve and the launcher keeps
// such a repository on its per-repository job — so the two can never disagree
// about which jobs exist. Every kind a repository may use is answered, and the
// served list holds kinds of config.Providers: a provider added to that list is
// not silently given a shared job by a forgotten line here, which is the
// mutation this test is for.
func TestSharedJobProviderIsTheProvidersList(t *testing.T) {
	// Both kinds a repository may use are served since I1: the slice that
	// built the Bitbucket path merged behind this list (a job that mounts no
	// token, requires the credential proxy, D2302, and is proven end to end),
	// and I1 is the line that put it in service. A provider kind is admitted
	// here only with its whole path built — the job the deployer builds, the
	// credential the job does not hold and the launcher that chooses the job —
	// which is why the expectation is written out rather than derived: a third
	// kind added to config.Providers must fail here, not be silently served.
	served := []string{"github", "bitbucket"}
	for _, kind := range config.Providers {
		want := slices.Contains(served, kind)
		if got := SharedJobProvider(kind); got != want {
			t.Errorf("SharedJobProvider(%q) = %v, want %v", kind, got, want)
		}
	}
	if SharedJobProvider("") || SharedJobProvider("fake") || SharedJobProvider("gitlab") {
		t.Error("SharedJobProvider answers true for a kind that is not a provider: a run with no provider, the tests' fake kind and a host nobody serves must all keep their per-repository job")
	}
	if len(sharedJobProviders) == 0 {
		t.Fatal("no provider is served, so every profile is skipped and no project job is ever deployed")
	}
	for _, kind := range sharedJobProviders {
		if !slices.Contains(config.Providers, kind) {
			t.Errorf("sharedJobProviders names %q, which is not a provider kind of config.Providers (%v)", kind, config.Providers)
		}
	}
}

// The delete of a project job is refused before the apply whatever
// --allow-delete names, with the run that settles it named (plan task 3.2's
// fix round, review item 4; issue #3686 made `fugaro update` retire such a job
// before the plan, so what reaches this refusal is a job THIS run did not
// retire — an init, a --plan-only, a state removal that failed). The module
// protects the job from deletion and has no allow_job_delete, unlike the
// workflow module: an apply let through would destroy the launchers' grants on
// the job and then fail on the deletion protection.
//
// The review-only variant of a project job is refused with it (the owner's
// ruling of 2026-11-04): it is the same module instance over the same axis
// (CSR7), protected from deletion the same way, and a profile that disappears
// takes the coding job and its variant in one plan — so a variant the guard
// did not name would be the one project job an apply could still destroy.
//
// A job of the job model (J2b) is refused the same way: modules/profilejob
// hard-codes the same deletion_protection, its one instance per (profile,
// catalog entry) is the same plan when the pair leaves the configuration, and
// `fugaro update` retires it before the plan (internal/cli's
// update_retire_jobs.go walks both families).
//
// Mutation (run, restore): drop the `(?:_review)?` from projectJobAddress, or
// the "module.project_review[" prefix from installation.go's hints — the
// variant's branches below fail (the refusal does not fire, or the delete
// comes back with no hint at all). Dropping `profile_job` from the module
// pattern fails the profile branch the same way.
func TestProjectJobDeletesThisRunDidNotRetireAreRefused(t *testing.T) {
	coding := `module.project["` + gcp.ProjectJobName("standard", "github", "") + `"].google_cloud_run_v2_job.this`
	variant := `module.project_review["` + reviewJobName("standard", "github", config.DefaultClaudeAccount) + `"].google_cloud_run_v2_job.this`
	profile := `module.profile_job["` + gcp.ProfileJobName("standard", "base") + `"].google_cloud_run_v2_job.this`
	for _, job := range []string{coding, variant, profile} {
		for _, acts := range [][]string{{"delete"}, {"delete", "create"}, {"create", "delete"}} {
			p := &tf.Plan{ResourceChanges: []tf.ResourceChange{{Address: job, Change: tf.Change{Actions: acts}}}}
			err := RefuseProjectJobDeletes(p)
			if err == nil {
				t.Fatalf("%v of %s is not refused", acts, job)
			}
			for _, want := range []string{job, "this run did not retire", "fugaro update", "retires a job the configuration no longer declares"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v: err = %v, want it to name %q", acts, err, want)
				}
			}
		}
		if hints := DeleteHints(planDeleting(job), nil); len(hints) != 1 || !strings.Contains(hints[0], "profiles") {
			t.Errorf("deleting %s: hints = %v, want one naming the local config's profiles", job, hints)
		}
	}
	// Anything else the module holds may still be replaced with
	// --allow-delete (a grant whose condition changed, say), and a plan that
	// deletes no project job is untouched.
	for _, addr := range []string{
		`module.project["` + gcp.ProjectJobName("standard", "github", "") + `"].google_storage_bucket_iam_member.job`,
		`module.project_review["` + reviewJobName("standard", "github", config.DefaultClaudeAccount) + `"].google_storage_bucket_iam_member.job`,
		"module.installation.google_cloud_run_v2_job.history[0]",
	} {
		if err := RefuseProjectJobDeletes(planDeleting(addr)); err != nil {
			t.Errorf("deleting %s: %v", addr, err)
		}
	}
}

// TestServesProfileIgnoresProfileAllowRepos: a profile's own list no longer
// decides whether the service serves it (D4190); a recorded repository of the
// profile's provider does.
func TestServesProfileIgnoresProfileAllowRepos(t *testing.T) {
	lc := &localcfg.Config{
		CredentialsService: &localcfg.CredentialsService{},
		Repos:              map[string]localcfg.Repo{"acme/three": {Provider: "github"}},
	}
	pr := config.JobProfile{Provider: "github", AllowRepos: []string{"github/acme/one"}}
	if !CredentialsServiceServesProfile(lc, pr) {
		t.Error("a profile whose list omits the recorded repository is not served")
	}
	pr.Provider = "bitbucket"
	if CredentialsServiceServesProfile(lc, pr) {
		t.Error("a profile of another provider than any recorded repository is served")
	}
}
