package infra

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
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
	coding := `module.project["` + testutil.ProjectJobNamed("standard", "github", "") + `"].google_cloud_run_v2_job.this`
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
		`module.project["` + testutil.ProjectJobNamed("standard", "github", "") + `"].google_storage_bucket_iam_member.job`,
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

// projectProfilesLCBlock is the local config block the project-job tests and
// the installation golden are built with: two profiles, both on GitHub, one
// mounting the GitHub App key and the Anthropic key and one the App key alone,
// plus the project-wide containers they mount.
//
// Both are GitHub's because GitHub is the only provider a shared job may serve
// in phase 3: the owner ruled on 2026-10-15 that a Bitbucket credential cannot
// be scoped to one project's repositories, so Bitbucket stays per-repository
// (plan Task 3.0 step 2, D5 amended). Neither mounts a Claude OAuth token:
// those are person-owned (design D2, §7) and are refused on a shared job until
// phase 5 (TestProjectJobsRefuseAClaudeOAuthToken), so every job runs as no
// account and its name's account segment is empty.
const projectProfilesLCBlock = `project_secrets:
  anthropic-api-key: { allow_data_to: [acme/webapp] }
  github-app-key: { allow_data_to: [acme/webapp] }
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, secrets: [github-app-key, anthropic-api-key] }
  heavy: { provider: github, cpu: 8, memory: 32Gi, timeout_class: 24h, secrets: [github-app-key] }
`

// projectJobRepoLC is the GitHub repository every project-job config records,
// with the GitHub App ID a shared job is built from (the owner's ruling of
// 2026-10-17, plan task 3.5 step 4). It is one line appended to m4LocalConfig's
// repos block — the way spec_test.go appends its Vertex repository — because
// the block is the last key of that config. A project that declares job
// profiles and records no App ID is refused:
// TestProjectJobsNeedAGitHubAppID.
const projectJobRepoLC = "  acme/webapp: { provider: github, base_branch: main, workflows: [web], github_app_id: \"123456789\" }\n"

// projectJobSpec is installationSpecWith for the profiles-bearing config. The
// repository line cannot travel through installationSpecWith's extraLC: it
// belongs inside m4LocalConfig's repos block, and those extras follow the M5
// top-level fields, so a repository put there is a parse error.
func projectJobSpec(t *testing.T) InstallationSpec {
	t.Helper()
	s, err := Installation(parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+projectProfilesLCBlock), InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// projectAccountJobSpec is projectJobSpec with the account axis's config
// (projectAccountAxisLC). It is the fixture of
// internal/infra/testdata/installation-accounts.tfvars.json and of the golden
// plan its script makes, the one plan that holds an account job: the token
// mount it carries and the secret grant beside it.
func projectAccountJobSpec(t *testing.T) InstallationSpec {
	t.Helper()
	s, err := Installation(parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+projectAccountAxisLC), InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// projectAccountLCBlock is the local config block the recomputation test is
// built with: a profile serving no Claude account (an api-key profile, whose
// job's account segment is empty) and one serving a named account and the
// default one, with the project-wide copies both need.
const projectAccountLCBlock = `claude_accounts:
  acme-personal: { allow_data_to: [acme/webapp] }
project_secrets:
  claude-oauth-token: { allow_data_to: [acme/webapp] }
  github-app-key: { allow_data_to: [acme/webapp] }
profiles:
  apikey: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, secrets: [github-app-key] }
  standard: { provider: github, cpu: 1, memory: 2Gi, timeout_class: 1h, allow_repos: [github/acme/webapp], claude_accounts: [acme-personal, default], secrets: [github-app-key] }
`

// keyCredentialAccountAxisLC is the account axis's fixture with a KEY
// credential beside a token account: acme-key is a name `fugaro accounts add
// --type openrouter` declares (MC22, D1670), whose value is stored under the
// credential's own derived secret (config.CredentialSecret) and never under
// acme-key's claude-oauth-token container, and acme-personal is the account
// whose token a job of this profile really holds. The profile lists both,
// because a key credential's claude_accounts entry keeps the meaning it has
// for such a name — the list of repositories the key may be sent to — and only
// the JOB is what the name must not get (config.ClaudeAccountTokenNames).
const keyCredentialAccountAxisLC = `claude_accounts:
  acme-personal: { allow_data_to: [acme/webapp] }
  acme-key: { allow_data_to: [acme/webapp] }
credentials:
  - { name: acme-key, type: openrouter }
project_secrets:
  claude-oauth-token: { allow_data_to: [acme/webapp] }
  github-app-key: { allow_data_to: [acme/webapp] }
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/webapp], claude_accounts: [acme-personal, acme-key], secrets: [github-app-key] }
`

// credentialsServiceLCBlock is the local config block that records the
// installation's credentials service: the block's PRESENCE is the opt-in
// (localcfg.CredentialsService), and its url is both the address a review-only
// job fetches its installation token and its model calls from and the audience
// its callers' ID tokens are minted for.
const credentialsServiceLCBlock = "credentials_service: { url: https://fugaro-credentials-123456789012.us-east5.run.app }\n"

// implicitReviewBaseLC is the installation the tests below are about, with the
// credentials service NOT yet on it: a github project that declares no profile
// at all, carrying the Firebase backend the credentials service's own two facts
// come from (credentialsBudgetLC), so that one fixture answers both halves of
// the claim — whether the job is deployed, and whether the row naming it
// reaches the service.
func implicitReviewBaseLC() string {
	return m4LocalConfig + projectJobRepoLC + m5Additions + credentialsBudgetLC
}

// implicitReviewLC is implicitReviewBaseLC with the credentials service on:
// the owner's requirement of 2026-11-13's project — github, the service on, and
// no profiles block at all, which is the state `fugaro review --pr N` had
// nothing to run on in.
func implicitReviewLC() string { return implicitReviewBaseLC() + credentialsServiceLCBlock }

// implicitReviewProfileLCBlock is the profiles a person adds to an installation
// that declares none: the default profile on the provider no shared job serves,
// and one github profile under a name that is not the implicit job's own. It is
// the shape the transition below is about — a github coding job exists, and
// nothing in the set derives the implicit review job's name or account.
const implicitReviewProfileLCBlock = `profiles:
  standard: { provider: bitbucket, cpu: 2, memory: 8Gi, timeout_class: 6h }
  fast: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h }
`

// projectAccountAxisLC is the account axis's fixture: one named account and
// the default one, both stored project-wide for the repository the config
// records, and one profile serving them both beside the no-account job every
// profile keeps. github-app-key rides along, so an account job's secret_env
// holds a secret that is not a token: the account's token is added beside the
// profile's own mounts, never instead of them.
//
// The profile writes its own allow_repos because it lists accounts (D3): a
// profile that serves accounts must name the repositories it admits exactly,
// and every account it serves must cover them.
const projectAccountAxisLC = `claude_accounts:
  acme-personal: { allow_data_to: [acme/webapp] }
project_secrets:
  claude-oauth-token: { allow_data_to: [acme/webapp] }
  github-app-key: { allow_data_to: [acme/webapp] }
profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/webapp], claude_accounts: [acme-personal, default], secrets: [github-app-key] }
`

// credentialsFixtureImage is the image the fixtures below give the credentials
// service: a release pinned by digest, as Credentials insists (a tag is
// mutable), and a digest of no release at all.
const credentialsFixtureImage = "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-credentials:1.2.3@sha256:9f2c7b1e4d6a8305c1b7e9f2a4d6c8b0e3f5a7c9d1b3e5f7a9c1e3d5b7f9a1c3"

// TestInstallationReviewTfvarsGolden writes the tfvars
// internal/infra/testdata/installation-review.tfvars.json and the golden plan
// scripts/gen-golden-plans.sh makes of it: the installation the implicit
// default review jobs are deployed into — the credentials service ON, no
// profiles block at all, so no shared coding job and nothing for
// `fugaro review --pr N` to have run on — and one review job per provider it
// records a repository of (the fixture's acme/webapp is the github one and
// acme/sandbox the Bitbucket one), carrying no mount and their own service
// accounts.
//
// It is built the way `fugaro update` builds it and not by hand: the
// installation stage's own document (InstallationVars over Installation), with
// the credentials service written into it by the read-modify-write that turns
// the service on (SetCredentialsService) — the block is the deploy's own and
// Installation() deliberately leaves it out. So the fixture cannot claim
// something the deployment would not write, and the golden plan of the
// installation root is planned over exactly the document a run hands Terraform.
//
// Run with -update to rewrite; a change here is a change to what Terraform is
// given.
func TestInstallationReviewTfvarsGolden(t *testing.T) {
	lc := parseLC(t, implicitReviewLC())
	spec, err := Installation(lc, InstallOptions{BudgetBackend: true})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := Credentials(lc, credentialsFixtureImage, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc.URL = lc.CredentialsService.URL
	vars, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	vars, err = SetCredentialsService(vars, svc)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "installation-review.tfvars.json", vars)
}

// A deployed review job keeps its name for ever: a derivation that drifted
// would orphan it. The literals are what gcp.ProjectJobName gave before it
// was deleted (J5d-b21).
func TestReviewJobNameKeepsDeployedNames(t *testing.T) {
	for _, c := range []struct{ profile, provider, account, want string }{
		{"standard", "github", config.DefaultClaudeAccount, "fugaro-p-standard-github-default-rev-04644ca962ed"},
		{"standard", "github", "team-a", "fugaro-p-standard-github-team-a-revi-b5f517757956"},
		{"standard", "bitbucket", config.DefaultClaudeAccount, "fugaro-p-standard-bitbucket-default-491922f654ef"},
		{"Acme/My.App_x", "github", "team-a", "fugaro-p-acme-my-app-x-github-team-a-9587bf6017d4"},
		{"a-very-long-profile-name-that-truncates-xxxxxxxx", "bitbucket", "an-account-with-a-long-name", "fugaro-p-a-very-long-profile-name-th-73c73b6b2b01"},
	} {
		if got := reviewJobName(c.profile, c.provider, c.account); got != c.want {
			t.Errorf("reviewJobName(%q, %q, %q) = %q, want %q", c.profile, c.provider, c.account, got, c.want)
		}
	}
	if got, want := ImplicitReviewJobName("github"), "fugaro-p-standard-github-default-rev-04644ca962ed"; got != want {
		t.Errorf("ImplicitReviewJobName(github) = %q, want %q", got, want)
	}
}
