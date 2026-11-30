package runner

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// The tests in this file are the job-identity decision's own (plan task 3.3):
// the matching, the legacy path and the halts. They call the decision on
// values — matchJobName, and jobIdentity with the memoized policy read
// pre-filled the way projectPolicy would have left it — because that is where
// the security property lives: which (profile, provider, account) a name is,
// and whether a name is a project job at all. The end-to-end half (the order
// before the token and the lease, the computed clone URL, the profile's
// admission through a real run) is in projectjob_test.go, which runs whole
// runs against the fixture.

const identityWorkflow = "app"

// identityRun is a run whose only business is its job identity: the execution
// the platform reported (Deps.Execution, internal/cli's wiring of
// backend.ExecutionFromEnv), the slug the run is bound to (FUGARO_RUN) and the
// task.json it read. The project's policy is filled in as the memoized read
// would leave it (policyRead), so these tests need no database: the read itself
// is task 1.3's own test, and the identity decision needs nothing but the
// decoded node.
//
// The environment is empty rather than the process's own: the identity decision
// reads the backend the job is on from it (jobName, which places a Batch run by
// the deployed job its launch named), and a test that fell back to os.Getenv
// would answer differently on a machine that happened to export FUGARO_BACKEND.
// A test that needs an environment sets it on the run it gets back.
func identityRun(t *testing.T, job, slug string, spec *task.Spec, p *projectpolicy.Policy, found bool) *run {
	t.Helper()
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { _ = b.Close() })
	if spec == nil {
		spec = &task.Spec{Version: 1, RunID: "20260926-221530-abcd", Repo: "acme/app", Ref: "main",
			Workflow: identityWorkflow, Task: "Add a feature"}
	}
	r := &run{
		d:    Deps{Store: runstore.Open(b, slug, spec.RunID), Env: []string{}, Log: slog.New(slog.DiscardHandler)},
		spec: spec,
	}
	if job != "" {
		r.d.Execution = identityExecution(job)
	}
	r.projPolicy = policyRead{done: true, policy: p, found: found}
	return r
}

// identityExecution is a Cloud Run execution name of job, the shape
// backend.ExecutionFromEnv returns: the platform's own output, which is the
// only thing the run reads its job's name from.
func identityExecution(job string) string {
	return "projects/aurora-fp/locations/europe-west1/jobs/" + job + "/executions/" + job + "-aaaaa"
}

// identitySlug is task.Slug for a fixture repository, failing the test rather
// than skipping: every user of it names a repository the fixture's providers
// can spell.
func identitySlug(t *testing.T, provider, repo string) string {
	t.Helper()
	slug, err := task.Slug(provider, repo)
	if err != nil {
		t.Fatal(err)
	}
	return slug
}

// profileOf is one profile of a policy fixture: the provider it pins and the
// Claude accounts it serves, which are the two axes the identity is computed
// from (the account axis is the profile's claude_accounts field,
// config.ProjectJobAccounts — a profile's secrets: can never carry a Claude
// token, so it never names an account).
func profileOf(provider string, accounts ...string) config.JobProfile {
	return config.JobProfile{Provider: provider, ClaudeAccounts: accounts}
}

// policyOf is a published policy carrying these profiles, by name. It is built
// as a value rather than decoded: what the node's decoder accepts is task
// 1.1's own test, and these tests are about which names a policy defines.
func policyOf(profiles map[string]config.JobProfile) *projectpolicy.Policy {
	out := make(map[string]projectpolicy.Profile, len(profiles))
	for name, pr := range profiles {
		out[name] = projectpolicy.Profile{JobProfile: pr}
	}
	return &projectpolicy.Policy{Version: projectpolicy.Version, Profiles: out}
}

// TestJobIdentityMatchesAComputedProjectJobName is the round trip the earlier
// design draft tried to get by parsing a name: the run computes
// gcp.ProjectJobName for every triple its policy defines and adopts the triple
// whose name CLOUD_RUN_JOB is, so the identity is the one the name was
// *written* from, all three axes of it (R2-11).
//
// Mutation (run, restored): make jobIdentity return the profile and provider
// and drop the account, or have projectJobCandidates drop the account segment.
// The named-account case fails alone, which is the axis the job's own service
// account and its Claude token are separated by (design §7).
//
// The two Claude cases are the account axis as the profile states it now
// (claude_accounts), which is what internal/infra deploys the names from: a
// profile listing the default account serves it on its own no-account job, and
// a profile listing a named account gets a job of that account's name. A
// policy still cannot carry the *mount* (projectpolicy.validProfiles refuses a
// profile mounting a Claude OAuth token in secrets:), which is why the axis is
// read from the field and never from the mounts.
func TestJobIdentityMatchesAComputedProjectJobName(t *testing.T) {
	for _, tc := range []struct {
		name     string
		profiles map[string]config.JobProfile
		triple   jobTriple
	}{
		{"an api-key profile runs as no account",
			map[string]config.JobProfile{"standard": profileOf("github")},
			jobTriple{Profile: "standard", Provider: "github", Account: ""}},
		{"a profile serving the default account serves it on its no-account job",
			map[string]config.JobProfile{"standard": profileOf("github", config.DefaultClaudeAccount)},
			jobTriple{Profile: "standard", Provider: "github", Account: ""}},
		{"a profile serving a named account has that account's job",
			map[string]config.JobProfile{"standard": profileOf("bitbucket", "acme-personal")},
			jobTriple{Profile: "standard", Provider: "bitbucket", Account: "acme-personal"}},
		{"a provider is part of the identity",
			map[string]config.JobProfile{"standard": profileOf("bitbucket")},
			jobTriple{Profile: "standard", Provider: "bitbucket", Account: ""}},
		{"a second profile is a second job",
			map[string]config.JobProfile{"standard": profileOf("github"), "fast": profileOf("github")},
			jobTriple{Profile: "fast", Provider: "github", Account: ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policyOf(tc.profiles)
			job := gcp.ProjectJobName(tc.triple.Profile, tc.triple.Provider, tc.triple.Account)
			// The run's own slug is another repository's here on purpose: a
			// project job's identity does not come from the slug, and the
			// binding of the two is a later step of the admission check.
			r := identityRun(t, job, identitySlug(t, "github", "other/repo"), nil, p, true)
			profile, provider, account, err := r.jobIdentity(context.Background())
			if err != nil {
				t.Fatalf("jobIdentity(%s) = %v", job, err)
			}
			got := jobTriple{Profile: profile, Provider: provider, Account: account}
			if got != tc.triple {
				t.Fatalf("jobIdentity = %+v, want %+v (the triple %s was computed from)", got, tc.triple, job)
			}
			if r.job != tc.triple {
				t.Fatalf("the run adopted %+v, want %+v: the matched triple is the run's identity", r.job, tc.triple)
			}
		})
	}
}

// TestRunnerCandidatesIncludeAccountJobs: the set of names the run matches
// CLOUD_RUN_JOB against holds one entry per (profile, provider, account) the
// policy defines, computed by config.ProjectJobAccounts — the same function
// internal/infra deployed the jobs with and internal/cli picks the job to
// launch with — and, beside each of them, the review-only variant of it
// (CSR8), whose account segment is the policy's spelling of that account with
// config.ReviewVariantSuffix on it. A profile serving accounts therefore
// contributes its no-account job and one per account, each with its variant; a
// profile serving none contributes the one job it always had and that job's
// variant; and the default account contributes no coding entry of its own,
// because it rides the no-account job (D5) — while its variant is a job of its
// own, named for the account the policy speaks. The installation's implicit
// review-only job is beside them (implicitReviewCandidates), for each provider
// kind the policy does not derive that name for itself.
//
// Mutation (run, restore): compute one candidate per profile with an empty
// account (the pre-task code), which leaves every account job's name
// uncomputed: a run in one halts with cannotPlaceJob, blaming a stale module
// version for a job the deployer built. Mutation (run, restored): drop the
// review variant from the list. TestReviewJobVariantIsPlaced fails, and every
// review job is one the runner cannot place.
func TestRunnerCandidatesIncludeAccountJobs(t *testing.T) {
	p := policyOf(map[string]config.JobProfile{
		"plain":    profileOf("github"),
		"standard": profileOf("github", "acme-personal", config.DefaultClaudeAccount),
		"other":    profileOf("bitbucket", "acme-work"),
	})
	want := []jobTriple{
		{Profile: "other", Provider: "bitbucket", Account: "", Class: classCoding},
		{Profile: "other", Provider: "bitbucket", Account: "default-review", Class: classReview},
		{Profile: "other", Provider: "bitbucket", Account: "acme-work", Class: classCoding},
		{Profile: "other", Provider: "bitbucket", Account: "acme-work-review", Class: classReview},
		{Profile: "plain", Provider: "github", Account: "", Class: classCoding},
		{Profile: "plain", Provider: "github", Account: "default-review", Class: classReview},
		{Profile: "standard", Provider: "github", Account: "", Class: classCoding},
		{Profile: "standard", Provider: "github", Account: "default-review", Class: classReview},
		{Profile: "standard", Provider: "github", Account: "acme-personal", Class: classCoding},
		{Profile: "standard", Provider: "github", Account: "acme-personal-review", Class: classReview},
		// The installation's own review job on the provider no profile of this
		// policy is on (implicitReviewCandidates): the profile named standard
		// derives the github job's own name, so that one is not added twice.
		{Profile: "standard", Provider: "bitbucket", Account: "default-review", Class: classReview, Implicit: true},
	}
	if got := projectJobCandidates(p); !slices.Equal(got, want) {
		t.Fatalf("projectJobCandidates = %+v, want %+v", got, want)
	}
	// Every candidate's name is one the run places, and none is named for the
	// default account: that name is not one any side computes.
	for _, c := range projectJobCandidates(p) {
		if c.Account == config.DefaultClaudeAccount {
			t.Errorf("the candidate %+v carries the default account: it rides the no-account job, whose account segment is empty", c)
		}
		job := gcp.ProjectJobName(c.Profile, c.Provider, c.Account)
		if got, project, err := matchJobName(job, p, true, identitySlug(t, "github", "other/repo"), identityWorkflow, ""); err != nil || !project || got != c {
			t.Errorf("matchJobName(%s) = %+v, project %v, %v; want the candidate %+v", job, got, project, err, c)
		}
	}
}

// TestJobIdentityIsNotAParser is the R2-5 regression test: a name is matched
// against the names the policy *computes*, never read as a shape. Each case
// gives a name a shape test would misread and asserts both directions — under
// a policy that defines the triple the name was computed from it matches, and
// under one that does not it is not a project job at all. The second direction
// is the one that matters: a shape test would adopt an identity from the bytes.
//
// The four names are the plan's, and each is a way the name's readable part
// lies about the triple: a hyphenated profile ("standard-bitbucket" reads as
// profile "standard", provider "bitbucket"), an account job whose account
// segment is a named account's (a parser cannot tell which side of the last
// hyphen the account begins, and the near miss is the same profile serving a
// different account), a profile long enough that derive truncates the readable
// part, and a per-repository job of a repository whose owner is "p" — stem()
// builds "fugaro-p-<name>-<wf>", which is ProjectJobName's own prefix for a
// profile named after the owner.
//
// Mutation (run, restored): replace the loop over projectJobCandidates with a
// parse of the stem (split on "-", take the second segment as the profile and
// the third as the provider). The legit cases below fail, the repository owner
// named "p" is adopted as a project job, and every case's second direction
// passes for the wrong reason.
func TestJobIdentityIsNotAParser(t *testing.T) {
	// 40 characters: ValidProfileName's longest, so derive's readable part is
	// what gets cut, and the two profiles below share all of the bytes a
	// truncated name would keep.
	long := strings.Repeat("standard", 5)
	longer := long[:len(long)-1] + "x"
	legacySlug := identitySlug(t, "github", "p/app")

	for _, tc := range []struct {
		why string
		job string
		// defines is the policy under which the name is a project job, and
		// triple the identity it must then have. not is a policy (or none)
		// under which the name must not be one.
		defines map[string]config.JobProfile
		triple  jobTriple
		not     map[string]config.JobProfile
	}{
		{
			why:     "a hyphenated profile",
			job:     gcp.ProjectJobName("standard-bitbucket", "bitbucket", ""),
			defines: map[string]config.JobProfile{"standard-bitbucket": profileOf("bitbucket")},
			triple:  jobTriple{Profile: "standard-bitbucket", Provider: "bitbucket", Account: ""},
			not:     map[string]config.JobProfile{"standard": profileOf("bitbucket")},
		},
		{
			why:     "an account job with a named account segment",
			job:     gcp.ProjectJobName("standard", "github", "acme-personal"),
			defines: map[string]config.JobProfile{"standard": profileOf("github", "acme-personal")},
			triple:  jobTriple{Profile: "standard", Provider: "github", Account: "acme-personal"},
			// The same profile serving a different account computes a
			// different name: the account segment is what tells one account's
			// job from another's, and the name a policy does not compute is
			// not one the run may adopt.
			not: map[string]config.JobProfile{"standard": profileOf("github", "acme-work")},
		},
		{
			why:     "a name truncated at Cloud Run's length limit",
			job:     gcp.ProjectJobName(long, "github", ""),
			defines: map[string]config.JobProfile{long: profileOf("github")},
			triple:  jobTriple{Profile: long, Provider: "github", Account: ""},
			not:     map[string]config.JobProfile{longer: profileOf("github")},
		},
		{
			why: "a per-repository job of a repository whose owner is p",
			job: gcp.JobName(legacySlug, gcp.WorkflowVariant(identityWorkflow, "")),
			// A project job of a profile named "p" would be this name's own
			// shape, so the policy that defines one is the near miss: the
			// legacy name must still take the phase-1 path, and it must not
			// be adopted as that profile's job.
			not: map[string]config.JobProfile{"p": profileOf("github")},
		},
	} {
		t.Run(tc.why, func(t *testing.T) {
			if tc.defines != nil {
				got, project, err := matchJobName(tc.job, policyOf(tc.defines), true, legacySlug, identityWorkflow, "")
				if err != nil || !project || got != tc.triple {
					t.Fatalf("matchJobName(%s) = %+v, project %v, %v; want %+v as a project job", tc.job, got, project, err, tc.triple)
				}
			}
			// The same bytes, under a policy that does not compute them.
			p, found := policyOf(tc.not), tc.not != nil
			got, project, err := matchJobName(tc.job, p, found, legacySlug, identityWorkflow, "")
			legacy := tc.defines == nil
			switch {
			case legacy && (err != nil || project):
				t.Fatalf("matchJobName(%s) = %+v, project %v, %v; want the per-repository path, unchanged", tc.job, got, project, err)
			case !legacy && (err == nil || project):
				t.Fatalf("matchJobName(%s) = %+v, project %v, %v; want a halt: this policy computes no such name", tc.job, got, project, err)
			case !legacy && !strings.Contains(err.Error(), tc.job):
				t.Errorf("the refusal does not name the job: %v", err)
			}
		})
	}
}

// TestJobIdentityRefusesAnUnknownProjectJob: a job whose name a policy no
// longer computes — one created by an older module version, or by a newer one
// whose policy this Fugaro cannot read — is a job the run cannot place, and it
// must halt rather than run with no admission at all. The refusal names the job,
// the slug the run is bound to, the workflow, and the profiles the policy does
// define, so a reader can tell which of the two is stale.
//
// Mutation (run, restored): return an empty triple and no error for a name that
// matches no candidate (the phase-1 path), which is the fail-open this test
// exists for — the run would go on with no profile admission and no provider it
// can trust.
func TestJobIdentityRefusesAnUnknownProjectJob(t *testing.T) {
	p := policyOf(map[string]config.JobProfile{"standard": profileOf("github")})
	slug := identitySlug(t, "github", "acme/app")
	job := gcp.ProjectJobName("retired-profile", "github", "")
	r := identityRun(t, job, slug, nil, p, true)
	_, _, _, err := r.jobIdentity(context.Background())
	if err == nil {
		t.Fatalf("jobIdentity(%s) was accepted: a job the policy does not define must halt", job)
	}
	for _, want := range []string{job, slug, identityWorkflow, "standard", "profiles"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("the refusal is not one line: %q", err)
	}
}

// TestLegacyJobNameTakesThePhaseOnePath is the phase-3 regression test
// (finding 5): a per-repository job keeps working, with a policy published,
// whether or not that policy defines a profile — the run's own job is
// recomputed from its slug and the workflow in its task.json and matched, and
// nothing about a profile is adopted.
//
// Mutation (run, restored): make a non-matching name halt whenever a policy is
// published. Every per-repository job on every installation that has published
// a policy stops, including the ones this task must not break.
func TestLegacyJobNameTakesThePhaseOnePath(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	job := gcp.JobName(slug, gcp.WorkflowVariant(identityWorkflow, ""))
	for _, tc := range []struct {
		name  string
		p     *projectpolicy.Policy
		found bool
	}{
		{"no policy published", nil, false},
		{"a policy with no profiles", &projectpolicy.Policy{Version: projectpolicy.Version}, true},
		{"a policy with profiles", policyOf(map[string]config.JobProfile{"standard": profileOf("github")}), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := identityRun(t, job, slug, nil, tc.p, tc.found)
			profile, provider, account, err := r.jobIdentity(context.Background())
			if err != nil || profile != "" || provider != "" || account != "" {
				t.Fatalf("jobIdentity = %q/%q/%q, %v; want the per-repository path with no identity", profile, provider, account, err)
			}
			if _, project := r.projectJob(); project {
				t.Fatal("the run adopted a project job identity from a per-repository job's name")
			}
		})
	}
}

// TestLegacyJobNameOfANamedOAuthRunMatches is B2's regression test, and the
// analogue of the bug internal/cli's cloud.go documents: the deployed job of a
// named OAuth run is JobName(slug, WorkflowVariant(wf, token)), so a run that
// recomputed it with the plain workflow would fail to match its own job and
// halt. task.json carries both the workflow and the token, and both go into the
// recomputation.
//
// Mutation (run, restored): pass spec.Workflow alone to gcp.JobName. This case
// fails, and so does every named-account run of every per-repository job.
func TestLegacyJobNameOfANamedOAuthRunMatches(t *testing.T) {
	slug := identitySlug(t, "bitbucket", "acme/app")
	spec := &task.Spec{Version: 1, RunID: "20260926-221530-abcd", Repo: "acme/app", Ref: "main",
		Workflow: identityWorkflow, OAuthToken: "acme-personal", Task: "Add a feature"}
	job := gcp.JobName(slug, gcp.WorkflowVariant(identityWorkflow, "acme-personal"))
	r := identityRun(t, job, slug, spec, policyOf(map[string]config.JobProfile{"standard": profileOf("bitbucket")}), true)
	if profile, provider, account, err := r.jobIdentity(context.Background()); err != nil || profile != "" || provider != "" || account != "" {
		t.Fatalf("jobIdentity = %q/%q/%q, %v; want the per-repository path: a named OAuth run must match its own job", profile, provider, account, err)
	}
}

// TestLegacyJobNameOfAnEmptyWorkflowIsRefused: a per-repository job's name is
// computed from a workflow, and WorkflowVariant panics on one outside
// config.WorkflowNameRE — an empty string included — so a task.json naming no
// workflow is refused before the variant is computed. The launcher always
// resolves a workflow (internal/cli's resolveWorkflow), so this is a
// hand-written or edited task, and the run stops rather than guessing.
func TestLegacyJobNameOfAnEmptyWorkflowIsRefused(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	spec := &task.Spec{Version: 1, RunID: "20260926-221530-abcd", Repo: "acme/app", Ref: "main", Task: "Add a feature"}
	r := identityRun(t, "fugaro-acme-app-app-0123456789abcdef", slug, spec, nil, false)
	_, _, _, err := r.jobIdentity(context.Background())
	if err == nil {
		t.Fatal("a run whose task.json names no workflow was placed in a job")
	}
	for _, want := range []string{"names no workflow", slug} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q lacks %q", err, want)
		}
	}
}

// TestLegacyJobNameOfAnUnshapeableWorkflowIsRefused: task.Spec.Workflow is
// never shape-checked (config.WorkflowNameRE constrains fugaro.yaml's keys, not
// what reaches the spec), and gcp.WorkflowVariant panics on a name outside it.
// The run refuses instead of crashing — internal/cli's jobWorkflow is the
// shipped precedent — and the recover() is what makes that true for every
// value, not only the two spelled here.
func TestLegacyJobNameOfAnUnshapeableWorkflowIsRefused(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	for _, workflow := range []string{"Not A Workflow", "app/../other", "APP"} {
		spec := &task.Spec{Version: 1, RunID: "20260926-221530-abcd", Repo: "acme/app", Ref: "main",
			Workflow: workflow, Task: "Add a feature"}
		r := identityRun(t, "fugaro-acme-app-app-0123456789abcdef", slug, spec, nil, false)
		_, _, _, err := r.jobIdentity(context.Background())
		if err == nil {
			t.Fatalf("the workflow %q was accepted: it is not a name a job could be built from", workflow)
		}
		if !strings.Contains(err.Error(), "workflow") {
			t.Errorf("the refusal of %q does not say what is wrong: %v", workflow, err)
		}
	}
}

// TestJobIdentityRefusesANameItCannotPlace: a non-empty CLOUD_RUN_JOB that is
// neither a computed project job nor this run's own per-repository job. The
// name may be another installation's or one created by hand; either way the run
// adopts no identity from it, and the refusal names the job, the slug and the
// workflow.
//
// Mutation (run, restored): treat a name that matches nothing as a legacy job.
// The run goes on and clones from a job it cannot place.
func TestJobIdentityRefusesANameItCannotPlace(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	for _, job := range []string{
		"someone-elses-job",
		gcp.JobName(identitySlug(t, "github", "other/repo"), gcp.WorkflowVariant(identityWorkflow, "")),
		gcp.JobName(slug, gcp.WorkflowVariant("other-workflow", "")),
	} {
		t.Run(job, func(t *testing.T) {
			r := identityRun(t, job, slug, nil, policyOf(map[string]config.JobProfile{"standard": profileOf("github")}), true)
			_, _, _, err := r.jobIdentity(context.Background())
			if err == nil {
				t.Fatalf("jobIdentity(%s) was accepted", job)
			}
			for _, want := range []string{job, slug, identityWorkflow} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q lacks %q", err, want)
				}
			}
		})
	}
}

// TestJobIdentityTellsAPolicyWithNoProfilesFromNoPolicy: the refusal's detail
// and its fix are computed from the policy the set came from, and the three
// cases are three different things. A policy that is published and defines no
// profile is not "no policy published": the rules are deployed and the policy
// is there, it just names nothing, so the fix is to publish a policy with the
// profiles (fugaro project policy publish) rather than to deploy rules again.
//
// Mutation (run, restored): drop the `else` branch, so a policy with no
// profiles reports "This project has published no policy". The second case
// below fails.
func TestJobIdentityTellsAPolicyWithNoProfilesFromNoPolicy(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	job := "someone-elses-job"
	for _, tc := range []struct {
		name       string
		p          *projectpolicy.Policy
		found      bool
		wantDetail string
		wantFix    string
	}{
		{"no policy published", nil, false,
			"This project has published no policy", "fugaro project policy publish"},
		{"a policy with no profiles", &projectpolicy.Policy{Version: projectpolicy.Version}, true,
			"This project's published policy defines no job profiles at all", "fugaro project policy publish"},
		{"a policy with profiles", policyOf(map[string]config.JobProfile{"standard": profileOf("github")}), true,
			"This project's published policy defines the job profiles standard", "then `fugaro update` with the current Fugaro"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := identityRun(t, job, slug, nil, tc.p, tc.found)
			_, _, _, err := r.jobIdentity(context.Background())
			if err == nil {
				t.Fatalf("jobIdentity(%s) was accepted", job)
			}
			if !strings.Contains(err.Error(), tc.wantDetail) {
				t.Errorf("the refusal %q lacks %q", err, tc.wantDetail)
			}
			if !strings.Contains(err.Error(), tc.wantFix) {
				t.Errorf("the refusal %q does not point at %q", err, tc.wantFix)
			}
			if tc.found && strings.Contains(err.Error(), "published no policy") {
				t.Errorf("a published policy was reported as no policy at all: %v", err)
			}
		})
	}
}

// TestJobIdentityIsSkippedOutsideCloudRun (R2-9): a run with no Cloud Run
// execution has no job identity to check, so the step does not run at all —
// which is why a docker run, a local invocation and `fugaro exec --provider
// fake` keep the path they have always had, and why the fake provider needs no
// exemption from any of this. A task.json naming no workflow is the sharpest
// form of it: it is refused on Cloud Run (above) and must be ignored here.
func TestJobIdentityIsSkippedOutsideCloudRun(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: "20260926-221530-abcd", Repo: "acme/app", Ref: "main", Task: "Add a feature"}
	r := identityRun(t, "", identitySlug(t, "github", "acme/app"), spec, nil, false)
	r.d.Local = true
	profile, provider, account, err := r.jobIdentity(context.Background())
	if err != nil || profile != "" || provider != "" || account != "" {
		t.Fatalf("jobIdentity = %q/%q/%q, %v; want no identity and no error outside Cloud Run", profile, provider, account, err)
	}
	if _, project := r.projectJob(); project {
		t.Fatal("a run with no Cloud Run execution adopted a project job identity")
	}
}

// TestJobIdentityRefusesAnUnclaimedProcess (review C2): "no Cloud Run
// execution" is a local invocation only when the invocation said so
// (Deps.Local). A process no backend claims is in the cloud, and a job name
// is the one thing its identity could rest on, so with none it halts rather
// than taking the per-repository path with no job binding at all.
func TestJobIdentityRefusesAnUnclaimedProcess(t *testing.T) {
	r := identityRun(t, "", identitySlug(t, "github", "acme/app"), nil, nil, false)
	_, _, _, err := r.jobIdentity(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not a local invocation") {
		t.Fatalf("jobIdentity of an unclaimed process = %v, want a halt", err)
	}
	if _, project := r.projectJob(); project {
		t.Fatal("an unclaimed process adopted a project job identity")
	}
}

// TestJobIdentityRefusesAnUnreadableExecutionName: Deps.Execution is the
// platform's own report, so a value no codec of this build parses is not a job
// name at all. The run halts rather than treating it as "no Cloud Run
// execution", which would skip the identity it is supposed to bind to.
func TestJobIdentityRefusesAnUnreadableExecutionName(t *testing.T) {
	r := identityRun(t, "", identitySlug(t, "github", "acme/app"), nil, nil, false)
	r.d.Execution = "fugaro-acme-app-app-aaaaa" // a bare name, not a resource name
	if _, _, _, err := r.jobIdentity(context.Background()); err == nil {
		t.Fatal("an execution name no backend parses was accepted")
	}
}

// TestCheckJobProfileHoldsTheRunToTheJobItIsIn: the profile a run is *in* is
// the one its Cloud Run job was built for — the matched triple of
// jobIdentity — and the profile its workflow *selects* is the one the launch
// chose the job from. checkJobProfile compares them, so a workflow edited
// after the launch, or a job chosen by hand, stops the run instead of running
// the workflow's work on a job nobody selected for it. A run in a
// per-repository job carries no profile and nothing is compared (R2-9).
//
// Mutation (run, restored): drop the comparison, so checkJobProfile checks
// only that the policy defines the selected name. The second case below runs
// on the "big" job while its workflow selects standard.
func TestCheckJobProfileHoldsTheRunToTheJobItIsIn(t *testing.T) {
	policy := policyOf(map[string]config.JobProfile{"standard": profileOf("github"), "big": profileOf("github")})
	bigJob := gcp.ProjectJobName("big", "github", "")
	slug := identitySlug(t, "github", "acme/app")
	for _, tc := range []struct {
		name    string
		job     string
		wf      config.Workflow
		wantErr bool
	}{
		{"the job of the profile the workflow selects", bigJob, config.Workflow{JobProfile: "big"}, false},
		{"a job of another profile", bigJob, config.Workflow{JobProfile: "standard"}, true},
		{"a job of another profile, selected by omission", bigJob, config.Workflow{}, true},
		{"a per-repository job, whose workflow names no profile", gcp.JobName(slug, gcp.WorkflowVariant(identityWorkflow, "")), config.Workflow{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := identityRun(t, tc.job, slug, nil, policy, true)
			if _, _, _, err := r.jobIdentity(context.Background()); err != nil {
				t.Fatalf("jobIdentity(%s) = %v", tc.job, err)
			}
			err := r.checkJobProfile(context.Background(), identityWorkflow, tc.wf)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("a workflow selecting %q ran in the job %s", tc.wf.JobProfileOrDefault(), tc.job)
				}
				for _, want := range []string{tc.job, "big", tc.wf.JobProfileOrDefault()} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal %q lacks %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("checkJobProfile = %v, want the run to go on", err)
			}
		})
	}
}

// TestCheckJobProfileResolvesAnUnnamedWorkflowByItsProvidersDefault is D2310
// and R8 at run start: a workflow that names no job profile runs on the default
// profile of its repository's provider — `standard` for the project's first
// provider and `standard-<provider>` for another — so a run the launcher placed
// on the second provider's own default job is not halted by a comparison with
// `standard`, which serves the other provider. Before this the two sides
// answered the same question differently — internal/cli's launchProjectJobFor
// resolved the provider's default (ProjectJobDefaultProfile) while this check
// read the omission as `standard` — and a repository of the second provider
// stopped at its first decision, in the job it had just been launched onto.
//
// Mutation (run, restored): read the omission as wf.JobProfileOrDefault()
// again — the first row's run halts in the job the launcher placed it in.
func TestCheckJobProfileResolvesAnUnnamedWorkflowByItsProvidersDefault(t *testing.T) {
	// The project's first provider is Bitbucket — `standard` serves it — and
	// GitHub, enrolled second, has standard-github for its own repositories.
	policy := policyOf(map[string]config.JobProfile{
		"standard":        profileOf("bitbucket"),
		"standard-github": profileOf("github"),
	})
	for _, tc := range []struct {
		name     string
		provider string
		repo     string
		profile  string
		wf       config.Workflow
		wantErr  bool
	}{
		{"the second provider's repository, which names no profile", "github", "acme/app", "standard-github", config.Workflow{}, false},
		{"the first provider's repository, which names no profile", "bitbucket", "acme/bb", "standard", config.Workflow{}, false},
		{"a workflow that names the other provider's default", "github", "acme/app", "standard-github", config.Workflow{JobProfile: "standard"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slug := identitySlug(t, tc.provider, tc.repo)
			job := gcp.ProjectJobName(tc.profile, tc.provider, "")
			r := identityRun(t, job, slug, nil, policy, true)
			if _, _, _, err := r.jobIdentity(context.Background()); err != nil {
				t.Fatalf("jobIdentity(%s) = %v", job, err)
			}
			err := r.checkJobProfile(context.Background(), identityWorkflow, tc.wf)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("a workflow that names no job profile ran in the job of its own provider's default: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("a workflow selecting %q ran in the job %s", tc.wf.JobProfile, job)
			}
			for _, want := range []string{job, tc.wf.JobProfile} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q lacks %q", err, want)
				}
			}
		})
	}
}

// accountsOf is a policy's accounts block as a value: each account with the
// repositories its token may be used by (projectpolicy.Account). Built rather
// than decoded for the reason policyOf is: what the node's own decoder accepts
// is task 1's tests, and what these tests are about is the pair (profile,
// accounts) the credential check reads.
func accountsOf(repos map[string][]string) map[string]projectpolicy.Account {
	out := make(map[string]projectpolicy.Account, len(repos))
	for name, list := range repos {
		out[name] = projectpolicy.Account{AllowRepos: list}
	}
	return out
}

// servingPolicy is a published policy whose standard profile serves the named
// Claude accounts, under an accounts block giving each of them its
// repositories. The profile and the block are built together on purpose: what
// a run of an account's job is bounded by is decided between the two
// (projectpolicy's validProfileAccounts), so a fixture that wrote them apart
// could state a pair no publish would.
func servingPolicy(accounts []string, repos map[string][]string) *projectpolicy.Policy {
	p := policyOf(map[string]config.JobProfile{"standard": profileOf("github", accounts...)})
	p.Accounts = accountsOf(repos)
	return p
}

// accountRun is a run whose job identity is real and whose own task.json is
// the caller's: the platform reports an execution of the job's computed name,
// the policy is filled in as the memoized read leaves it, and the identity is
// matched the way admissionCheck matches it. It fails the test rather than
// returning an error if the name is one the policy does not define — every
// name a test passes here is gcp.ProjectJobName of a triple the policy states.
func accountRun(t *testing.T, job, slug string, spec *task.Spec, p *projectpolicy.Policy) *run {
	t.Helper()
	r := identityRun(t, job, slug, spec, p, true)
	if _, _, _, err := r.jobIdentity(context.Background()); err != nil {
		t.Fatalf("jobIdentity(%s) = %v: the fixture's job name must be one the policy defines", job, err)
	}
	return r
}

// TestRunnerRefusesUncoveredAccount is the runner's own half of D3 and D4
// (plan task 3, design §4.4 rows 8 to 10): a run of an account's job holds
// that account's token for the whole of its run, and the published policy's
// accounts block is the only thing that says which repositories may hold it.
//
// It calls the check on values rather than through a whole run, and
// deliberately: the two rules it pins are unreachable through a decoded node.
// projectpolicy's validProfileAccounts refuses a profile that admits a
// repository its accounts do not cover, and refuses a profile naming an
// account the block does not define, so no published node can state either
// — the refusals here are the fail-closed backstop for a node that reaches a
// run by another road (a hand-written node, a policy written by a newer
// Fugaro, a decoder whose rules are later relaxed), and a backstop nobody can
// reach through the front door is one only a values-level test can hold.
//
// The launcher refuses every one of these before the claim and before the
// budget token (internal/cli's projectJobAccountFor, and its own test), and
// this is the second, independent door: a task.json is a bucket object anybody
// with write access can edit, so what a run holds must be re-decided from the
// policy the run read itself, not from the selection it was handed.
//
// Mutation (run, restored): drop the AdmitRepo arm (admit once the account's
// list has been read). The first case is admitted with a token its account's
// list does not cover. Mutation (run, restored): return nil for a run that is
// not an OAuth one once the job's account matches (skip the list for the runs
// that hold the token without asking for it). The default-account case is
// admitted — a non-OAuth run in a job carrying the default account's token,
// for a repository the token's own list does not cover — and it is the only
// case that fails, which is what makes it the one that pins the rule for the
// runs whose own credential never selects an account.
// Mutation (run, restored): drop the serves arm for an
// OAuth run (admit a job that holds no token at all). The last case is
// admitted as a credential-less OAuth run. Mutation (run, restored): compare
// nothing but the job's account against the profile (drop the
// selection/account comparison). The "another account" case passes the check
// it exists for, and a non-OAuth run in an account job does too.
func TestRunnerRefusesUncoveredAccount(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	const (
		personal = "acme-personal"
		work     = "acme-work"
	)
	// The fixture pair most cases share: the standard profile serves both
	// accounts, each covering the fixture's repository — the state a publish
	// leaves when both accounts' allow_data_to list acme/app.
	serving := servingPolicy([]string{personal, work}, map[string][]string{
		personal: {"github/acme/app"},
		work:     {"github/acme/app"},
	})
	// A note on the job's name: it is gcp.ProjectJobName of the triple, so it
	// carries the account axis the tests below disagree with the run's own
	// selection. gcp.ProjectJobName spells the default account as "" and so
	// does the policy's profile; the accounts block spells it "default".
	job := func(account string) string { return gcp.ProjectJobName("standard", "github", account) }
	for _, tc := range []struct {
		name    string
		policy  *projectpolicy.Policy
		account string // the account axis of the job's name
		selects string // spec.OAuthToken: the account the run's own task chose
		auth    string // the run's resolved agent.auth
		want    []string
	}{
		{
			name: "the account's list does not cover this repository",
			policy: servingPolicy([]string{personal}, map[string][]string{
				personal: {"github/acme/other"},
			}),
			account: personal, selects: personal, auth: "oauth",
			want: []string{job(personal), "claude-oauth-token-" + personal, "accounts." + personal + ".allow_repos",
				"github/acme/other", "github/acme/app", "claude_accounts." + personal + ".allow_data_to"},
		},
		{
			// The default account's token rides the no-account job (D5), so a
			// profile listing it hands that token to every run of that job —
			// including one that is not an OAuth run at all. The list is the
			// token's bound whatever the run's own credential is, which is why
			// the coverage rule is asked of the job's token account and not of
			// the run's selection (and why this case is the one a check that
			// skips non-OAuth runs leaves unrefused).
			name: "a run that is not an OAuth run in the no-account job of a profile whose default list does not cover this repository",
			policy: servingPolicy([]string{personal, config.DefaultClaudeAccount}, map[string][]string{
				personal:                    {"github/acme/app"},
				config.DefaultClaudeAccount: {"github/acme/other"},
			}),
			account: "", selects: "", auth: "api-key",
			want: []string{job(""), config.ClaudeAccountSecret(config.DefaultClaudeAccount),
				"accounts." + config.DefaultClaudeAccount + ".allow_repos", "github/acme/other", "github/acme/app",
				"project_secrets." + config.ClaudeAccountSecret(config.DefaultClaudeAccount) + ".allow_data_to"},
		},
		{
			name: "the policy defines no list for the job's account",
			policy: servingPolicy([]string{personal}, map[string][]string{
				work: {"github/acme/app"},
			}),
			account: personal, selects: personal, auth: "oauth",
			want: []string{job(personal), "claude-oauth-token-" + personal, "accounts." + personal, "bounded"},
		},
		{
			name:   "the run's own credential is another account",
			policy: serving, account: personal, selects: work, auth: "oauth",
			want: []string{job(personal), "claude-oauth-token-" + personal, `"acme-personal"`, `"acme-work"`, "oauth"},
		},
		{
			name: "the run's own credential is the default account",
			policy: servingPolicy([]string{personal}, map[string][]string{
				personal:  {"github/acme/app"},
				"default": {"github/acme/app"},
			}),
			account: personal, selects: "default", auth: "oauth",
			want: []string{job(personal), "claude-oauth-token-" + personal, `"default"`, "oauth"},
		},
		{
			name:   "a run that is not an OAuth run in an account job",
			policy: serving, account: personal, selects: "", auth: "api-key",
			want: []string{job(personal), "claude-oauth-token-" + personal, `"acme-personal"`, `"api-key"`},
		},
		{
			name: "an OAuth run in a job that holds no token at all",
			policy: servingPolicy([]string{personal}, map[string][]string{
				personal: {"github/acme/app"},
			}),
			account: "", selects: personal, auth: "oauth",
			want: []string{job(""), "no Claude token", `"acme-personal"`, `"default"`, "agent.BuildEnv"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := &task.Spec{Version: 1, RunID: "20261018-101010-abcd", Repo: "acme/app", Ref: "main",
				Workflow: identityWorkflow, OAuthToken: tc.selects, Task: "Add a feature"}
			r := accountRun(t, job(tc.account), slug, spec, tc.policy)
			err := r.checkProjectJobAccount(context.Background(), tc.auth)
			if err == nil {
				t.Fatalf("a run of %s with auth %q selecting %q was admitted", job(tc.account), tc.auth, tc.selects)
			}
			for _, want := range append(tc.want, "The run stops") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q lacks %q", err, want)
				}
			}
			if strings.Contains(err.Error(), "\n") {
				t.Errorf("the refusal is not one line: %q", err)
			}
		})
	}
}

// TestRunnerAdmitsTheAccountJobItsOwnConfigSelects is the other half of the
// check: every state a publish can leave must go on running. It is what keeps
// the refusals above from being a blanket refusal of shared jobs — a check
// that admitted nothing would pass every one of them.
//
// The third case is a decision the design makes rather than one this check
// takes (design §4.3, D5): a profile that lists "default" mounts that token
// into its no-account job, and a non-OAuth run of that job is a run the design
// calls legitimate — "such a profile's runs are OAuth or Vertex runs, never
// API-key ones" — so it is documented (SECURITY.md, fugaro doctor) and not
// refused here. It is pinned as a test so the behaviour is a decision and not
// an accident, and so a later change that DOES refuse it has to come back to
// this case and to the documents.
//
// Mutation (run, restored): refuse every job whose profile lists any account
// (the blanket refusal). The first case fails. Mutation (run, restored): drop
// the selection comparison's default-account arm (treat a "default" selection
// as a named account). The second case fails.
func TestRunnerAdmitsTheAccountJobItsOwnConfigSelects(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	serving := servingPolicy([]string{"acme-personal"}, map[string][]string{
		"acme-personal": {"github/acme/app"},
	})
	withDefault := servingPolicy([]string{"acme-personal", "default"}, map[string][]string{
		"acme-personal": {"github/acme/app"},
		"default":       {"github/acme/app"},
	})
	for _, tc := range []struct {
		name    string
		policy  *projectpolicy.Policy
		account string
		selects string
		auth    string
	}{
		{"an OAuth run in its own account's job", serving, "acme-personal", "acme-personal", "oauth"},
		{"an OAuth run whose own credential is the default account, in the profile's no-account job", withDefault, "", "", "oauth"},
		{"the same, with the default account spelled out", withDefault, "", "default", "oauth"},
		{"a run that is not an OAuth run in the no-account job of a profile that serves no token there", serving, "", "", "api-key"},
		{"a run that is not an OAuth run in the no-account job of a profile that lists the default account", withDefault, "", "", "api-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := &task.Spec{Version: 1, RunID: "20261018-101010-abcd", Repo: "acme/app", Ref: "main",
				Workflow: identityWorkflow, OAuthToken: tc.selects, Task: "Add a feature"}
			job := gcp.ProjectJobName("standard", "github", tc.account)
			r := accountRun(t, job, slug, spec, tc.policy)
			if err := r.checkProjectJobAccount(context.Background(), tc.auth); err != nil {
				t.Fatalf("a run of %s with auth %q selecting %q was refused: %v", job, tc.auth, tc.selects, err)
			}
		})
	}
}

// A run in a per-repository job is not this check's business (the legacy path,
// plan task 3.3): there the account is part of the job's own name
// (gcp.WorkflowVariant), the job mounts exactly the selected account's token,
// and the per-repository rules hold unchanged. The check must leave such a run
// alone whatever the policy's accounts block says — a profile's jobs and a
// per-repository job are two different things, and the second must not start
// depending on the first.
//
// Mutation (run, restored): make the check look the profile up for a run with
// no project identity (match the slug's own job name against the policy's
// profiles instead of returning early). The run below is refused.
func TestRunnerLeavesAPerRepositoryJobToTheOldRules(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	serving := servingPolicy([]string{"acme-personal"}, map[string][]string{
		"acme-personal": {"github/acme/other"},
	})
	spec := &task.Spec{Version: 1, RunID: "20261018-101010-abcd", Repo: "acme/app", Ref: "main",
		Workflow: identityWorkflow, OAuthToken: "acme-personal", Task: "Add a feature"}
	r := identityRun(t, gcp.JobName(slug, gcp.WorkflowVariant(identityWorkflow, "acme-personal")), slug, spec, serving, true)
	if _, _, _, err := r.jobIdentity(context.Background()); err != nil {
		t.Fatalf("jobIdentity = %v: a named per-repository job must still match its own name", err)
	}
	if _, project := r.projectJob(); project {
		t.Fatal("the run adopted a project job identity from a per-repository job's name")
	}
	if err := r.checkProjectJobAccount(context.Background(), "oauth"); err != nil {
		t.Fatalf("checkProjectJobAccount = %v, want a per-repository job to be left alone", err)
	}
}

// TestReviewJobVariantIsPlaced (CSR8): a review-marked run sitting in the
// review-only variant of a project job — the name the launcher chose, which is
// credsvc.ReviewJobName's, the deployer's own spelling of the variant — is
// placed, and adopts the triple the variant's name was computed from, the
// account segment included. The identity is the one internal/cli resolved when
// it launched the review (projectJobReviewFor), so the launcher, the deployer
// and the runner name one job rather than three.
//
// Red step: the variant's name is not a candidate the published policy
// computes, so jobIdentity halts with cannotPlaceJob (projectjob.go) — a
// container of the review variant cannot say which job it is in, and a review
// launched once the constant is flipped halts at admission.
//
// Mutation (run, restored): drop the review candidate from
// projectJobCandidates. Both cases fail with the same refusal. Mutation (run,
// restored): drop the empty-account-to-default mapping
// (config.ReviewVariantAccount). The default-account case fails, because
// "default-review" is the name the deployer derives and the one no coding
// triple spells.
func TestReviewJobVariantIsPlaced(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	for _, tc := range []struct {
		name     string
		profiles map[string]config.JobProfile
		account  string // the axis account the variant is of
	}{
		{"a named account's variant", map[string]config.JobProfile{"standard": profileOf("github", "acme-personal")}, "acme-personal"},
		{"the default account's variant", map[string]config.JobProfile{"standard": profileOf("github", config.DefaultClaudeAccount)}, config.DefaultClaudeAccount},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policyOf(tc.profiles)
			// The deployer's own spelling: internal/infra derives the
			// variant's account first (config.ReviewVariantAccount) and names
			// the job with credsvc.ReviewJobName, which is what the launcher
			// launches and what the run has to match.
			job := credsvc.ReviewJobName("standard", "github", config.ReviewVariantAccount(tc.account))
			r := identityRun(t, job, slug, nil, p, true)
			r.review = true
			r.spec.Mode = recipe.ModeReview
			profile, provider, account, err := r.jobIdentity(context.Background())
			if err != nil {
				t.Fatalf("jobIdentity(%s) = %v: the review variant's name must be one the published policy computes", job, err)
			}
			want := config.ReviewVariantAccount(tc.account) + config.ReviewVariantSuffix
			if profile != "standard" || provider != "github" || account != want {
				t.Fatalf("jobIdentity(%s) = %q/%q/%q, want standard/github/%q: the variant's own account segment is the account its name was computed from",
					job, profile, provider, account, want)
			}
			if _, project := r.projectJob(); !project || r.job.Account != account {
				t.Fatalf("the run adopted %+v: the matched candidate is the run's identity", r.job)
			}
		})
	}
}

// TestImplicitReviewJobAdmitsByTheProjectsList is the implicit review job's
// admission and its credential check together, and it succeeds the marker
// TestPlacedImplicitReviewRunStillMeetsTheProfileAdmission that the placement
// landed with: a run in the implicit job is placed (that candidate is the set's)
// and then has to be admitted, and the profile the job's name spells is one a
// policy that declares no profile does not define, so the gates that would read
// it have nothing to read.
//
// The admission is the project's own allow_repos, read with the same matcher and
// worded by the same function the launcher's advisory twin uses (internal/cli's
// allowListRefusal) — a project that admits a repository to its shared jobs
// admits it to this one, and one it never enrolled is refused before any lease
// exists. A profile's own list is deliberately not part of it: the job is not
// the job of any profile this policy defines, and a default profile pinning
// another provider has no list that could admit a github repository at all. The
// credential check is the review arm's, asked before the policy is read: a
// review container holds no token of a profile's, so there is no account for a
// profile to bound.
//
// Mutation (run, restored): ask p.AdmissionRefusal(job.Profile, canonical) for
// the implicit job too, and ask it after the policy read in
// checkProjectJobAccount. Both fail on the project that declares no profiles —
// "the policy defines no job profile, so \"standard\" cannot run" — which is the
// halt this branch removes: the review was launched, claimed, minted and billed,
// and the container refused it a step after placing it.
func TestImplicitReviewJobAdmitsByTheProjectsList(t *testing.T) {
	ctx := context.Background()
	p := &projectpolicy.Policy{Version: projectpolicy.Version, AllowRepos: []string{"github/acme/*"}}
	r := implicitReviewRun(t, gitprov.KindGitHub, "acme/app", p, true)
	if err := r.admissionCheck(ctx); err != nil {
		t.Fatalf("admissionCheck = %v: a repository on the project's allow_repos is admitted to the implicit review job", err)
	}
	if err := r.checkProjectJobAccount(ctx, "oauth"); err != nil {
		t.Fatalf("checkProjectJobAccount = %v: a review job holds no token, and its class is what says so", err)
	}
	err := implicitReviewRun(t, gitprov.KindGitHub, "other/repo", p, true).admissionCheck(ctx)
	if err == nil {
		t.Fatal("a repository this project never enrolled was admitted to the implicit review job")
	}
	for _, want := range []string{"github/other/repo", "allow_repos", "The run stops"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q lacks %q", err, want)
		}
	}
}

// reviewVariantRun is accountRun for a run the launcher marked as a review: the
// platform reports an execution of the review variant's name (the deployer's
// own spelling, credsvc.ReviewJobName), the policy is the caller's, and the run
// carries the marker its class is decided by (spec.Mode == recipe.ModeReview,
// the same field the launcher sends a run to the variant on) and is a review
// for everything else (r.review).
func reviewVariantRun(t *testing.T, profile string, p *projectpolicy.Policy, account string, spec *task.Spec) *run {
	t.Helper()
	slug := identitySlug(t, "github", "acme/app")
	spec.Mode = recipe.ModeReview
	r := identityRun(t, credsvc.ReviewJobName(profile, "github", account), slug, spec, p, true)
	r.review = true
	if _, _, _, err := r.jobIdentity(context.Background()); err != nil {
		t.Fatalf("jobIdentity of the review variant of %q = %v: the fixture's job name must be one the policy defines", account, err)
	}
	return r
}

// TestCodingRunIsNotHandedTheReviewCandidate (CSR8): the two directions of the
// candidate set for a run that is not a review. A coding run in the coding job
// of its account matches that candidate — the shared job is the identity it
// always had — and the review variant's name is not a name a coding run is
// admitted to: it is a name the policy computes, but the candidate it is
// belongs to a class this run is not, so the run halts rather than adopting the
// identity of a container that holds no token and is not for it.
//
// Mutation (run, restored): list the variant for every account and match it
// without asking the run's class — the second case is admitted, and a container
// a launcher never put a coding run in reports itself as the review job.
func TestCodingRunIsNotHandedTheReviewCandidate(t *testing.T) {
	p := servingPolicy([]string{"acme-personal"}, map[string][]string{
		"acme-personal": {"github/acme/app"},
	})
	slug := identitySlug(t, "github", "acme/app")
	coding := gcp.ProjectJobName("standard", "github", "acme-personal")
	r := identityRun(t, coding, slug, nil, p, true)
	profile, provider, account, err := r.jobIdentity(context.Background())
	if err != nil || profile != "standard" || provider != "github" || account != "acme-personal" {
		t.Fatalf("jobIdentity(%s) = %q/%q/%q, %v; want the coding candidate of the account", coding, profile, provider, account, err)
	}

	variant := credsvc.ReviewJobName("standard", "github", "acme-personal")
	r = identityRun(t, variant, slug, nil, p, true)
	if _, _, _, err := r.jobIdentity(context.Background()); err == nil {
		t.Fatalf("a coding run was admitted to the review variant (%s)", variant)
	} else {
		for _, want := range []string{variant, "review-only variant", "neither a review nor a diagnosis", "The run stops"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal %q lacks %q", err, want)
			}
		}
		if strings.Contains(err.Error(), config.ReviewVariantSuffix+"\"") {
			t.Errorf("the refusal reads the class out of the name's suffix: %q", err)
		}
	}
	if _, project := r.projectJob(); project {
		t.Fatal("a coding run adopted the review variant's identity")
	}
}

// TestReviewClassIsDecidedByTheMarkerAndTheJob (CSR8): the other direction of
// the same check, and the pair of TestReviewVariantIsNotTheCodingJob, which is
// the end-to-end test of a run with no review marker in the variant's job. A
// run the launcher marked as a review is refused when it is in the shared
// coding job — the class is the launcher's marker and the job, not anything
// about the job's name — because the shared job's container holds the App key
// and (for a profile serving the default account) a Claude token, and the
// review container exists to be without both.
//
// The refusal names the job the run should have been launched onto, because
// that is the operator's next move, and the two cases are the two spellings of
// the variant's account segment: a named account's variant carries the name
// (acme-personal-review) and the no-account job's carries the policy's own
// spelling of the default account (default-review, config.ReviewVariantAccount
// over the axis's empty string). A message that printed the suffix alone would
// send the operator looking for a job named "-review".
//
// Mutation (run, restored): admit a review run wherever its name matches. This
// run is admitted to the shared job.
func TestReviewClassIsDecidedByTheMarkerAndTheJob(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	for _, tc := range []struct {
		name    string
		serves  []string
		account string
	}{
		{"a named account's coding job", []string{"acme-personal"}, "acme-personal"},
		{"the no-account coding job of a profile serving the default account", []string{config.DefaultClaudeAccount}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policyOf(map[string]config.JobProfile{"standard": profileOf("github", tc.serves...)})
			coding := gcp.ProjectJobName("standard", "github", tc.account)
			variant := gcp.ProjectJobName("standard", "github",
				config.ReviewVariantAccount(tc.account)+config.ReviewVariantSuffix)
			r := identityRun(t, coding, slug, nil, p, true)
			r.review = true
			r.spec.Mode = recipe.ModeReview
			if _, _, _, err := r.jobIdentity(context.Background()); err == nil {
				t.Fatalf("a review run was admitted to the shared coding job (%s)", coding)
			} else {
				for _, want := range []string{coding, variant, "is a review", "review-only variant", "The run stops"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal %q lacks %q", err, want)
					}
				}
			}
			if _, project := r.projectJob(); project {
				t.Fatal("a review run adopted the shared job's identity")
			}
		})
	}
}

// TestReviewClassFieldAdmitsADiagnosisToTheVariant (docs/troubleshoot-cloud
// T-TC12, D2411): the second class marker, and the door it opens. The cloud
// tier of `fugaro troubleshoot` runs a mode: artifact recipe (D2402) on the
// review-only variant (D2403) — the container that mounts no App key and no
// Claude token, and whose model call the credentials service serves as a
// review's — and the mode alone is a coding class, which is exactly what
// checkJobClass refuses. task.Spec.ReviewClass is the launcher's marker that
// says which class that run is; its pair — the same spec with the field unset,
// refused by the variant's own halt — is TestJobClassHaltNamesADiagnosis.
//
// Mutation (run, restored): read the mode alone in runClass. This run is
// refused with the variant's own halt, and no diagnosis can ever start.
func TestReviewClassFieldAdmitsADiagnosisToTheVariant(t *testing.T) {
	p := servingPolicy([]string{"acme-personal"}, map[string][]string{
		"acme-personal": {"github/acme/app"},
	})
	slug := identitySlug(t, "github", "acme/app")
	variant := credsvc.ReviewJobName("standard", "github", "acme-personal")
	spec := &task.Spec{Version: 1, RunID: "20261117-070000-abcd", Repo: "acme/app", Ref: "main",
		Workflow: identityWorkflow, Task: "diagnose the failed command",
		Mode: recipe.ModeArtifact, ReviewClass: true}

	r := identityRun(t, variant, slug, spec, p, true)
	profile, provider, account, err := r.jobIdentity(context.Background())
	if err != nil {
		t.Fatalf("the diagnosis was refused the review-only variant (%s), which is the job D2403 runs it on: %v", variant, err)
	}
	if profile != "standard" || provider != "github" ||
		account != config.ReviewVariantAccount("acme-personal")+config.ReviewVariantSuffix {
		t.Fatalf("jobIdentity(%s) = %q/%q/%q, want the variant's own account segment", variant, profile, provider, account)
	}
	if _, project := r.projectJob(); !project {
		t.Fatal("the diagnosis adopted no identity: the variant's candidate is the job it is in")
	}
}

// TestReviewClassIsTheModeOrTheField (docs/troubleshoot-cloud T-TC12, D2411):
// the class is the mode OR the field, and the mode still wins where the two
// would disagree — so a review is a review whatever the field says, and the
// field is the only thing that makes a mode: artifact run a member of the
// review class. This is the test that keeps the marker from *replacing* the
// mode: a launcher that wrote the field on every launch would still send a
// review to the variant, and a run whose field is absent is classed exactly as
// it was before the field existed.
//
// Mutation (run, restored): read the field alone in runClass. The
// review-with-the-field-unset case is classed as a coding run, and every
// `fugaro review` in flight halts in the variant's job.
func TestReviewClassIsTheModeOrTheField(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  string
		field bool
		want  jobClass
	}{
		{"a review with the field unset", recipe.ModeReview, false, classReview},
		{"a review that carries the field too", recipe.ModeReview, true, classReview},
		{"a diagnosis: the mode alone is a coding run", recipe.ModeArtifact, true, classReview},
		{"an artifact run that is not a diagnosis", recipe.ModeArtifact, false, classCoding},
		{"an implement run", recipe.ModeImplement, false, classCoding},
		{"a spec with no mode at all", "", false, classCoding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &run{spec: &task.Spec{Version: 1, Mode: tc.mode, ReviewClass: tc.field}}
			if got := r.runClass(); got != tc.want {
				t.Errorf("runClass() = %d, want %d (mode %q, review_class %v)", got, tc.want, tc.mode, tc.field)
			}
		})
	}
}

// TestJobClassHaltNamesADiagnosis (docs/troubleshoot-cloud T-TC12, D2411): both
// halt sentences of the class door name the second class. The variant exists
// for a review AND for a diagnosis — the two runs whose container mounts no App
// key and no Claude token — so the sentence a diagnosis reads when it is in the
// wrong job names the job it should have been launched onto (the diagnosis in
// the shared coding job), and the sentence a run of neither class reads in the
// variant says what that job is for rather than calling it a review-only job a
// plain artifact run has no business in.
//
// Mutation (run, restored): leave the two sentences about reviews alone. Both
// halves fail on "a diagnosis" / "nor a diagnosis": the operator reading the
// diagnosis's halt is sent looking for a review that does not exist.
func TestJobClassHaltNamesADiagnosis(t *testing.T) {
	p := servingPolicy([]string{"acme-personal"}, map[string][]string{
		"acme-personal": {"github/acme/app"},
	})
	slug := identitySlug(t, "github", "acme/app")
	coding := gcp.ProjectJobName("standard", "github", "acme-personal")
	variant := credsvc.ReviewJobName("standard", "github", "acme-personal")
	spec := func() *task.Spec {
		return &task.Spec{Version: 1, RunID: "20261117-070000-abcd", Repo: "acme/app", Ref: "main",
			Workflow: identityWorkflow, Task: "diagnose the failed command", Mode: recipe.ModeArtifact, ReviewClass: true}
	}

	r := identityRun(t, coding, slug, spec(), p, true)
	_, _, _, err := r.jobIdentity(context.Background())
	if err == nil {
		t.Fatalf("a diagnosis was admitted to the shared coding job (%s), whose container holds the App key", coding)
	}
	for _, want := range []string{"a review or a diagnosis", coding, variant, "The run stops"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q lacks %q", err, want)
		}
	}

	// The other direction: a mode: artifact run with no marker in the variant,
	// which is the run the field exists to tell apart from a diagnosis.
	plain := spec()
	plain.ReviewClass = false
	r = identityRun(t, variant, slug, plain, p, true)
	_, _, _, err = r.jobIdentity(context.Background())
	if err == nil {
		t.Fatalf("a run of neither class was admitted to the review variant (%s)", variant)
	}
	for _, want := range []string{"neither a review nor a diagnosis", variant, "The run stops"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q lacks %q", err, want)
		}
	}
}

// TestReviewRunAdmitsAJobWithNoToken (CSR8): the review arm of the credential
// check. An OAuth review run in the review variant is admitted although the job
// it is in holds no Claude token at all — config.ProjectJobTokenAccount knows
// the profile's coding jobs only, so the coding arm would refuse it with "this
// job holds no Claude token". A review job's credential is its class's: the
// credentials service mints the read-only installation token and serves the
// reviewer's model calls to the caller it verified (D893 (c), O1), keyed on the
// account the deployment gave the variant, so the run's own selection is not
// what decides it.
//
// Mutation (run, restored): let the token axis answer for the variant (drop the
// review arm). This test fails with the "holds no Claude token" refusal, and no
// review run can ever start.
func TestReviewRunAdmitsAJobWithNoToken(t *testing.T) {
	p := servingPolicy([]string{"acme-personal"}, map[string][]string{
		"acme-personal": {"github/acme/app"},
	})
	spec := &task.Spec{Version: 1, RunID: "20261105-101010-abcd", Repo: "acme/app", Ref: "main",
		Workflow: identityWorkflow, OAuthToken: "acme-personal", Task: "review the pull request"}
	r := reviewVariantRun(t, "standard", p, "acme-personal", spec)
	if err := r.checkProjectJobAccount(context.Background(), "oauth"); err != nil {
		t.Fatalf("an OAuth review run on the review variant was refused: %v", err)
	}
	// The class's own job: the same check on a run with no marker is refused,
	// which is what keeps this arm from being a hole in the coding arm. The
	// marker is the task's mode (runClass), so that is what the fixture clears.
	r.review, r.spec.Mode = false, ""
	if err := r.checkProjectJobAccount(context.Background(), "oauth"); err == nil {
		t.Fatal("a run with no review marker was admitted to the review variant's credential check")
	}
}

// TestReviewRecipeRunOnTheSharedJobIsAdmitted (CSR8, follow-up): the class is
// the job the LAUNCHER puts a run in, and a mode: review recipe launched
// without the variant's marker is not on the variant. `fugaro run --pr N
// --recipe review-only` builds its task with reviewSpec, which sets ReviewPRs
// and leaves Mode empty (internal/cli/run.go), and finishLaunch sends a run to
// the review-only variant on `spec.Mode == recipe.ModeReview` alone — so that
// command runs on the shared coding job today, and its run IS a review for
// everything else (r.review, reviewmode.go: the verdict instead of a comment on
// the pull request it read). Reading the class from ReviewPRs instead of the
// marker refuses a command that works, which is what this case is for.
//
// The second half is the other direction: the same run (ReviewPRs, no Mode) in
// the variant's job is refused, because a job whose container holds no App key
// and no Claude token is not one the launcher puts that run in.
//
// Mutation (run, restored): return classReview for any run with pull requests
// in its task (r.review). The first half fails with "neither a review nor a
// diagnosis", and every `fugaro run --pr N --recipe review-only` on a project's
// shared job halts.
func TestReviewRecipeRunOnTheSharedJobIsAdmitted(t *testing.T) {
	p := servingPolicy([]string{"acme-personal"}, map[string][]string{
		"acme-personal": {"github/acme/app"},
	})
	slug := identitySlug(t, "github", "acme/app")
	// The task reviewSpec builds: Mode is empty (only `fugaro review` writes
	// recipe.ModeReview), and bootstrap sets r.review from these pull requests.
	spec := &task.Spec{Version: 1, RunID: "20261105-101010-abcd", Repo: "acme/app", Ref: "main",
		Workflow: identityWorkflow, Task: "Review pull request 12", ReviewPRs: []int{12}}

	coding := gcp.ProjectJobName("standard", "github", "acme-personal")
	r := identityRun(t, coding, slug, spec, p, true)
	r.review = true
	profile, provider, account, err := r.jobIdentity(context.Background())
	if err != nil {
		t.Fatalf("a mode: review recipe run on the shared coding job (%s) was refused, and that is the job the launcher puts it in: %v", coding, err)
	}
	if profile != "standard" || provider != "github" || account != "acme-personal" {
		t.Fatalf("jobIdentity(%s) = %q/%q/%q, want the coding candidate of the account", coding, profile, provider, account)
	}

	variant := credsvc.ReviewJobName("standard", "github", "acme-personal")
	r = identityRun(t, variant, slug, spec, p, true)
	r.review = true
	if _, _, _, err := r.jobIdentity(context.Background()); err == nil {
		t.Fatalf("a mode: review recipe run was admitted to the review variant (%s), which the launcher never puts it in", variant)
	} else {
		for _, want := range []string{variant, "review-only variant", "neither a review nor a diagnosis", "The run stops"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal %q lacks %q", err, want)
			}
		}
	}
}

// TestProjectJobOfPolicySeesTheVariant (CSR8): the shared candidate set is what
// the runner places with and what internal/cli's watch reads a run's job triple
// from, so the variant's name must answer for the variant's account and the
// coding job's name must still answer with the coding axis. The variant's
// account is the one its name was computed from (team-a-review for team-a) and
// the default account is spelled as the policy speaks it, so a reader is never
// given the axis's empty string for a job whose name carries a name.
//
// Mutation (run, restored): answer with the coding account for a variant's
// name (strip the suffix). The first case fails, and the row a console renders
// for a review run names an account the variant does not carry.
func TestProjectJobOfPolicySeesTheVariant(t *testing.T) {
	p := policyOf(map[string]config.JobProfile{
		"standard": profileOf("github", "team-a", config.DefaultClaudeAccount),
	})
	for _, tc := range []struct {
		name    string
		job     string
		account string
	}{
		{"a named account's variant", credsvc.ReviewJobName("standard", "github", "team-a"), "team-a" + config.ReviewVariantSuffix},
		{"the default account's variant", credsvc.ReviewJobName("standard", "github", config.DefaultClaudeAccount), config.DefaultClaudeAccount + config.ReviewVariantSuffix},
		{"a named account's coding job", gcp.ProjectJobName("standard", "github", "team-a"), "team-a"},
		{"the no-account coding job", gcp.ProjectJobName("standard", "github", ""), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile, provider, account, ok := ProjectJobOfPolicy(p, tc.job)
			if !ok || profile != "standard" || provider != "github" || account != tc.account {
				t.Fatalf("ProjectJobOfPolicy(%s) = %q/%q/%q, %v; want standard/github/%q", tc.job, profile, provider, account, ok, tc.account)
			}
		})
	}
}

// implicitReviewJobName is the name of an installation's implicit default
// review-only job of provider, computed here the way the deployer computes it
// (internal/infra's ImplicitReviewJobName over the deployer's implicit profile
// name and the default account's variant segment). It is written through
// credsvc.ReviewJobName, the deployer's own spelling of a review variant's
// name, because internal/runner may not import the deployer: what this test
// asks is that the runner answers for the name the deployer writes, and one
// statement of it is enough for that.
func implicitReviewJobName(provider string) string {
	return credsvc.ReviewJobName(projectpolicy.DefaultProfileName, provider, config.ReviewVariantAccount(""))
}

// reviewVariantOfTheDefaultProfile is the account segment of that job as a
// matched candidate reports it: the account the variant's name was computed
// from (the policy's spelling of the default account, plus the variant's
// suffix).
const reviewVariantOfTheDefaultProfile = config.DefaultClaudeAccount + config.ReviewVariantSuffix

// implicitReviewRun is a review-marked run in an installation's implicit
// review-only job of provider: the execution the platform reported is that
// job's computed name, the run's own task names the pull request it reviews,
// and the policy is the caller's, nil with found false for a project that has
// published none.
//
// The slug is the repository's under provider and not github's, because this
// job is the one a repository no shared job serves reaches: every Bitbucket
// review is launched onto it, and the runner has to place one whatever provider
// its slug is (the provider of a run in this job is the job's own, read from
// the name — and the name's provider is the one the launch resolved from the
// repository).
func implicitReviewRun(t *testing.T, provider, repo string, p *projectpolicy.Policy, found bool) *run {
	t.Helper()
	slug := identitySlug(t, provider, repo)
	spec := &task.Spec{Version: 1, RunID: "20261114-101010-abcd", Repo: repo, Ref: "main",
		Workflow: identityWorkflow, Mode: recipe.ModeReview, ReviewPRs: []int{7}, Task: "Review pull request #7"}
	r := identityRun(t, implicitReviewJobName(provider), slug, spec, p, found)
	r.review = true
	return r
}

// reviewOnlyPolicy is a project's published policy with no profiles and the
// caller's allow_repos: the node an installation that deploys the implicit
// review jobs has until its owner declares a profile.
func reviewOnlyPolicy(allow ...string) *projectpolicy.Policy {
	return &projectpolicy.Policy{Version: projectpolicy.Version, AllowRepos: allow}
}

// TestImplicitReviewJobIsPlaced (RJ8, finding F6): a review of a repository no
// shared coding job serves — every Bitbucket one, and every repository of a
// project that has published no profile — is launched onto the installation's
// implicit review-only job of the repository's provider, and the run in it is
// placed rather than halted. The name is the deployer's own spelling
// (implicitReviewJobName, which internal/infra's ImplicitReviewJobName computes
// too), so the launch resolution and the placement are the same name by
// construction rather than by a comparison one of them could get wrong: what
// the golden plan pins on the deployer's side is that the job it deploys carries
// the name credsvc.ReviewJobName computes.
//
// The three policies are the three states an installation that has deployed the
// job can be in, and the last two are why the arrival is not the policy's: the
// job is deployed from the installation's own local config, so a review of a
// project that published nothing must still be placed, while a policy that
// published profiles still decides which repositories its own lists admit.
//
// Mutation (run, restored): drop the loop over implicitReviewCandidates from
// matchJobName. Every case halts with cannotPlaceJob. Mutation (run, restored):
// read the admission out of a profile (the coding arm's rule) rather than the
// project's allow_repos for an implicit job. The no-profiles case is refused
// for a profile the policy does not define.
func TestImplicitReviewJobIsPlaced(t *testing.T) {
	for _, provider := range jobProviderKinds {
		t.Run(provider, func(t *testing.T) {
			repo := "acme/app"
			canonical := provider + "/" + repo
			for _, tc := range []struct {
				name  string
				what  string
				p     *projectpolicy.Policy
				found bool
			}{
				{"a policy that defines no profile", "the state the implicit job was built for: no profile exists to be launched onto, and the project's own allow-list is the only one there is", reviewOnlyPolicy(provider + "/acme/*"), true},
				{"no policy at all", "an installation deploys the job from its local config, so a review may arrive before the first publish", nil, false},
				{"a policy whose profiles name other jobs", "a profile of another provider's jobs neither places this run nor admits it", func() *projectpolicy.Policy {
					p := policyOf(map[string]config.JobProfile{"other": profileOf(otherProviderKind(provider))})
					p.AllowRepos = []string{provider + "/acme/*"}
					return p
				}(), true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					r := implicitReviewRun(t, provider, repo, tc.p, tc.found)
					profile, gotProvider, account, err := r.jobIdentity(context.Background())
					if err != nil {
						t.Fatalf("jobIdentity of the implicit review job %s = %v: %s", implicitReviewJobName(provider), err, tc.what)
					}
					if profile != projectpolicy.DefaultProfileName || gotProvider != provider || account != config.ReviewVariantAccount("")+config.ReviewVariantSuffix {
						t.Fatalf("jobIdentity = %q/%q/%q, want %s/%s/%s", profile, gotProvider, account,
							projectpolicy.DefaultProfileName, provider, config.ReviewVariantAccount("")+config.ReviewVariantSuffix)
					}
					if !r.job.Implicit || r.job.Class != classReview {
						t.Fatalf("the run adopted %+v: want the implicit review-only job's own triple", r.job)
					}
					if err := r.admissionCheck(context.Background()); err != nil {
						t.Fatalf("admissionCheck = %v: the project's allow-list admits a review of %s (%s)", err, repo, tc.what)
					}
				})
			}

			// And the allow-list is a gate: a project that admits another
			// repository does not admit this one, and the refusal names it. It
			// is the project's list and not a profile's, which is the half a
			// review job cannot answer any other way (the job no profile
			// defines has no profile admission to fail).
			r := implicitReviewRun(t, provider, repo, reviewOnlyPolicy(provider+"/acme/other"), true)
			err := r.admissionCheck(context.Background())
			if err == nil {
				t.Fatalf("a review of %s was admitted by an allow-list that names only %s/acme/other", canonical, provider)
			}
			for _, want := range []string{canonical, provider + "/acme/other", "allow_repos", "The run stops"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q lacks %q", err, want)
				}
			}
		})
	}
}

// TestImplicitReviewJobIsOneEntryOfTheSet: the implicit candidates are added
// once each and only when the policy does not derive their names itself, so the
// set stays a set of names — the property the round-trip loop of
// TestRunnerCandidatesIncludeAccountJobs and the run's own matching rely on
// (the first candidate a name matches is the identity the run adopts, so a
// duplicate would be an identity decided by the order of the set).
//
// A policy that derives a name itself is the exception, and it is the one case
// where that implicit job is NOT the added candidate: its github profile under
// the default name derives the very same name, and that profile's own candidate
// is the entry — Implicit false, because the gates this flag moves aside are the
// policy's to answer for a job it defines. The bitbucket job is added beside it
// in every case, because no profile of this deployer is ever on bitbucket
// (internal/infra's ProjectJobs skips a provider no shared coding job serves).
//
// Mutation (run, restored): append the candidates unconditionally. The first
// case holds two entries for the github name, and a profile that serves the
// default account has two candidates whose names are equal.
func TestImplicitReviewJobIsOneEntryOfTheSet(t *testing.T) {
	implicit := func(provider string, flag bool) jobTriple {
		return jobTriple{Profile: projectpolicy.DefaultProfileName, Provider: provider,
			Account: reviewVariantOfTheDefaultProfile, Class: classReview, Implicit: flag}
	}
	deriving := policyOf(map[string]config.JobProfile{
		projectpolicy.DefaultProfileName: profileOf(gitprov.KindGitHub, config.DefaultClaudeAccount),
	})
	if got := projectJobCandidates(deriving); len(got) != 3 || !slices.Contains(got, implicit(gitprov.KindGitHub, false)) || slices.Contains(got, implicit(gitprov.KindGitHub, true)) {
		t.Fatalf("projectJobCandidates of a policy that derives the github name = %+v, want the profile's own two candidates and the bitbucket implicit one, with no second copy of the github job", got)
	}
	noProfiles := projectJobCandidates(&projectpolicy.Policy{Version: projectpolicy.Version})
	for _, provider := range jobProviderKinds {
		if !slices.Contains(noProfiles, implicit(provider, true)) {
			t.Fatalf("projectJobCandidates of a policy that declares no profile = %+v, want the installation's own review job of %s: it is the only job such a project has", noProfiles, provider)
		}
	}
	for _, tc := range []struct {
		name     string
		profiles map[string]config.JobProfile
		want     int
	}{
		{"no profiles at all", nil, len(jobProviderKinds)},
		{"a profile on bitbucket", map[string]config.JobProfile{"bb": profileOf(gitprov.KindBitbucket)}, 2 + len(jobProviderKinds)},
		{"a github profile under another name", map[string]config.JobProfile{"fast": profileOf(gitprov.KindGitHub)}, 2 + len(jobProviderKinds)},
		// The no-account job is always on the account axis (config.ProjectJobAccounts
		// opens with the axis's empty account), so a github profile under the
		// default name derives the github implicit job's name whatever accounts it
		// serves beside it — and that profile's own candidates are the entries.
		{"a github profile under the default name that serves a named account", map[string]config.JobProfile{projectpolicy.DefaultProfileName: profileOf(gitprov.KindGitHub, "team-a")}, 4 + len(jobProviderKinds) - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := projectJobCandidates(policyOf(tc.profiles))
			if len(got) != tc.want {
				t.Fatalf("projectJobCandidates = %+v, want %d entries: a policy that does not derive a name still defines the one job a profile-less project has, once", got, tc.want)
			}
			seen := map[string]bool{}
			for _, c := range got {
				name := gcp.ProjectJobName(c.Profile, c.Provider, c.Account)
				if seen[name] {
					t.Errorf("the name %s is in the set twice", name)
				}
				seen[name] = true
			}
		})
	}
}

// otherProviderKind is a provider kind other than kind: the fixture profile of
// the third case above pins it, so the profile its policy defines can never be
// the job the run is in, whatever kind the run is for.
func otherProviderKind(kind string) string {
	for _, k := range jobProviderKinds {
		if k != kind {
			return k
		}
	}
	return kind
}

// TestACodingRunIsNotPlacedInTheImplicitReviewJob (RJ8, and the mutation check
// the plan calls RJ2's): the class rule of a project job's variant, on the job
// no profile defines. The implicit job's container is the review container —
// no App key, no Claude token, a read-only installation token from the
// credentials service — so a run that is not a review may not adopt its
// identity however it got there, and the class is the run's own marker and the
// matched candidate and never the name's suffix read back out.
//
// The second half is the same rule in the direction a review could be sent
// wrong: a review in the implicit job is placed (the case above), and the
// name is not a name a coding run of any profile is admitted to.
//
// Mutation (run, restored): match the implicit names for every run rather than
// asking the class. The coding run below is admitted, and a container that
// holds no credential an ordinary run may use reports itself as a project job.
func TestACodingRunIsNotPlacedInTheImplicitReviewJob(t *testing.T) {
	for _, provider := range jobProviderKinds {
		t.Run(provider, func(t *testing.T) {
			slug := identitySlug(t, provider, "acme/app")
			spec := &task.Spec{Version: 1, RunID: "20261114-101010-abcd", Repo: "acme/app", Ref: "main",
				Workflow: identityWorkflow, Task: "Add a feature"}
			p := &projectpolicy.Policy{Version: projectpolicy.Version, AllowRepos: []string{provider + "/acme/*"}}
			r := identityRun(t, implicitReviewJobName(provider), slug, spec, p, true)
			_, _, _, err := r.jobIdentity(context.Background())
			if err == nil {
				t.Fatalf("a coding run was placed in the implicit review-only job %s", implicitReviewJobName(provider))
			}
			for _, want := range []string{implicitReviewJobName(provider), "review-only variant", "neither a review nor a diagnosis", "The run stops"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q lacks %q", err, want)
				}
			}
			if _, project := r.projectJob(); project {
				t.Fatal("a coding run adopted the implicit review job's identity")
			}
		})
	}
}

// TestForeignJobStillHalts: the implicit candidates are names — the deployer's
// own, computed from the policy's default profile, a provider kind and the
// default account's variant — and every other name a policy that declares no
// profile does not compute still halts. This is the constraint that keeps the
// placement from becoming "any job name is the implicit job": the coding jobs
// of the same profile on either provider (the shared job a project with
// profiles runs on, which a profile-less project deploys no variant of), a name
// created by hand, and this run's own per-repository job, which keeps the
// phase-1 path.
//
// The per-repository case is here rather than only in
// TestLegacyJobNameTakesThePhaseOnePath because it is the one the mutation
// below turns into a wrong identity rather than a refusal: a placement that
// accepted any unknown name as the implicit job would place this run in a job
// the deployer never created, with the implicit job's provider and account.
//
// Mutation (run, restored): drop the name comparison from the candidate match
// (accept every candidate-less name as the implicit job). Every case below but
// the per-repository one is admitted as a review run in the implicit job, and
// TestJobIdentityRefusesANameItCannotPlace fails too.
func TestForeignJobStillHalts(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	p := &projectpolicy.Policy{Version: projectpolicy.Version}
	for _, job := range []string{
		gcp.ProjectJobName(projectpolicy.DefaultProfileName, gitprov.KindGitHub, ""),
		gcp.ProjectJobName(projectpolicy.DefaultProfileName, gitprov.KindBitbucket, ""),
		"someone-elses-job",
	} {
		t.Run(job, func(t *testing.T) {
			r := identityRun(t, job, slug, nil, p, true)
			r.spec.Mode = recipe.ModeReview
			r.review = true
			_, _, _, err := r.jobIdentity(context.Background())
			if err == nil {
				t.Fatalf("jobIdentity(%s) was accepted: a policy that declares no profile computes this name nowhere", job)
			}
			for _, want := range []string{job, "published policy defines no job profiles at all", implicitReviewJobName(gitprov.KindGitHub), implicitReviewJobName(gitprov.KindBitbucket)} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q lacks %q", err, want)
				}
			}
			if _, project := r.projectJob(); project {
				t.Fatal("a run adopted the identity of a job the policy does not compute")
			}
		})
	}
	t.Run("this run's own per-repository job", func(t *testing.T) {
		job := gcp.JobName(slug, gcp.WorkflowVariant(identityWorkflow, ""))
		r := identityRun(t, job, slug, nil, p, true)
		if _, _, _, err := r.jobIdentity(context.Background()); err != nil {
			t.Fatalf("jobIdentity(%s) = %v: a per-repository job keeps the phase-1 path whatever the policy computes", job, err)
		}
		if _, project := r.projectJob(); project {
			t.Fatal("a per-repository job was placed as a project job")
		}
	})
}

// TestTheImplicitReviewNameYieldsToAProfile (RJ8, the collision): a profile the
// published policy defines under the implicit job's own name — the default
// profile name, serving no account, is exactly the name internal/infra composes
// for the implicit job of its provider — is the authority on it, on both sides.
// The deployer deploys the profile's variant and suppresses the implicit
// emission (internal/infra's implicitReviewVariant), so the job of that name is
// the profile's, and the runner must place a run in it as the profile's
// candidate: an implicit triple here would read the project's allow_repos where
// the profile's own list is the gate, which is the narrowing a repository's own
// fugaro.yaml selection is not allowed to undo (design §4.1).
//
// The two lists are the whole of the difference, and the second case is the
// half that proves the first was not vacuous: the profile admits one repository
// of the fixture's project and the project admits both.
//
// Mutation (run, restored): match the implicit candidates before the policy's.
// The implicit triple is adopted, the admission falls back to the project's
// list, and the repository the profile does not admit is admitted.
func TestTheImplicitReviewNameYieldsToAProfile(t *testing.T) {
	const repo = "acme/app"
	pr := profileOf("github")
	pr.AllowRepos = []string{"github/acme/other"}
	// A default profile's list is a record, not a gate (D3421), except where a
	// rule makes it the operator's scope: mounting the Bitbucket credential is
	// one, and it keeps this profile's own list the gate.
	pr.Secrets = []string{config.BitbucketSecret}
	p := policyOf(map[string]config.JobProfile{projectpolicy.DefaultProfileName: pr})
	p.AllowRepos = []string{"github/acme/*"}
	job := implicitReviewJobName("github")
	if gcp.ProjectJobName(projectpolicy.DefaultProfileName, "github", reviewVariantAccount("")) != job {
		t.Fatalf("the fixture's job %s is not the name the implicit candidates compute: this test would not be about a collision", job)
	}

	for _, tc := range []struct {
		name string
		repo string
		want bool
	}{
		{"the repository the profile admits", "acme/other", true},
		{"a repository only the project admits", repo, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := implicitReviewRun(t, "github", tc.repo, p, true)
			err := r.admissionCheck(context.Background())
			if !tc.want {
				if err == nil {
					t.Fatalf("a review of %s was admitted by the profile's own list", tc.repo)
				}
				return
			}
			if err != nil {
				t.Fatalf("admissionCheck = %v", err)
			}
			if r.job.Implicit {
				t.Errorf("the run adopted %+v: the name is one the published policy computes, so it is the profile's own job and its own list is the gate", r.job)
			}
			if r.job.Profile != projectpolicy.DefaultProfileName || r.job.Provider != "github" || r.job.Account != reviewVariantAccount("") {
				t.Errorf("the run adopted %+v, want the profile's own review variant", r.job)
			}
		})
	}
}

// clampConfigYAML is a repository that names no timeouts, which is the shape an
// installation carries when it takes a release's new defaults without editing
// its config: the engine's defaults apply, and this workflow's total is
// whatever the current default is.
const clampConfigYAML = `
version: 1
project: aurora
git:
  provider: github
workflows:
  app:
    commands:
      build: ./gradlew assemble
      test: ./gradlew test
`

// TestClampTotalToJobBoundsTheRunByItsJob is the shared job's clock against the
// run's own, which nothing else compares: the job's Cloud Run task timeout is
// its profile's timeout_class plus backend.TaskTimeoutSlack, the run's clock
// comes from the workflow's timeouts.total, and a profile whose class fitted a
// previous default is now shorter than a repository that took the new one. The
// container is killed at the task timeout whatever the run believes, and a run
// killed before finalize ends with no result and no pull request, so the run
// holds its total to the class.
//
// Mutation (run, restored): return early from clampTotalToJob without touching
// the total. The first case fails — at 90 minutes, which is when the job's own
// class has elapsed, the run is still in its stages and Cloud Run kills it two
// minutes later, before finalize. Removing the cuts that follow it fails the
// case that names each one: the two step caps (a 20m class), and the reserve
// itself (a class of 5m or less, where the reserve that fitted the total no
// longer fits the class).
func TestClampTotalToJobBoundsTheRunByItsJob(t *testing.T) {
	ctx := context.Background()
	cfg, problems := config.Parse([]byte(clampConfigYAML))
	if len(problems) > 0 {
		t.Fatalf("parsing the fixture config: %v", problems)
	}
	_, fresh, err := cfg.SelectWorkflow(identityWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	total := fresh.Timeouts.Total.Duration

	slug := identitySlug(t, "github", "acme/app")
	for _, tc := range []struct {
		name     string
		class    string
		job      string
		override string
		byClass  bool
		want     time.Duration
	}{
		{"the class the previous default fitted", "90m", gcp.ProjectJobName("standard", "github", "acme-personal"), "", true, 90 * time.Minute},
		{"a class above the total", "6h", gcp.ProjectJobName("standard", "github", "acme-personal"), "", true, total},
		{"a per-repository job, whose timeout is derived from this workflow", "90m", gcp.JobName(slug, identityWorkflow), "", false, total},
		{"a run whose own total is the execution's timeout", "90m", gcp.ProjectJobName("standard", "github", "acme-personal"), "2h", false, 2 * time.Hour},
		// A class under the default verify and render caps: left above the
		// total they are caps the job's own clock cuts first, so the step they
		// bound is killed mid-run instead of ending in finalize.
		{"a class under the step caps", "20m", gcp.ProjectJobName("standard", "github", "acme-personal"), "", true, 20 * time.Minute},
		// A class at or under the default reserve: the reserve comes down with
		// the total, or every second the run has left is finalize's and it ends
		// with nothing pushed.
		{"a class at the reserve", "5m", gcp.ProjectJobName("standard", "github", "acme-personal"), "", true, 5 * time.Minute},
		{"a class under the reserve", "4m", gcp.ProjectJobName("standard", "github", "acme-personal"), "", true, 4 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := servingPolicy([]string{"acme-personal"}, map[string][]string{
				"acme-personal": {"github/acme/app"},
			})
			pr := p.Profiles["standard"]
			pr.TimeoutClass = tc.class
			p.Profiles["standard"] = pr
			spec := &task.Spec{Version: 1, RunID: "20261107-101010-abcd", Repo: "acme/app", Ref: "main",
				Workflow: identityWorkflow, Task: "Add a feature"}
			spec.Overrides.TotalTimeout = tc.override
			r := identityRun(t, tc.job, slug, spec, p, true)
			if _, _, _, err := r.jobIdentity(ctx); err != nil {
				t.Fatalf("the run was refused the job %s it was launched as: %v", tc.job, err)
			}
			// The workflow bootstrap resolves: the config, then the task's own
			// overrides, in that order.
			wf := fresh
			if err := spec.Apply(cfg, &wf); err != nil {
				t.Fatalf("applying the task's overrides: %v", err)
			}
			if err := r.clampTotalToJob(ctx, &wf); err != nil {
				t.Fatalf("clampTotalToJob: %v", err)
			}
			if got := wf.Timeouts.Total.Duration; got != tc.want {
				t.Errorf("the run's total is %s, want %s: a workflow at the %s default on this job %s", got, tc.want, total, tc.job)
			}
			// The clamp moves a total, never a relation: config.Validate holds
			// the run to these, and a clamped total that broke one would be
			// refused or run with a reserve that does not fit.
			if res, tot := wf.Timeouts.FinalizeReserve.Duration, wf.Timeouts.Total.Duration; res >= tot {
				t.Errorf("the finalize reserve is %s of a %s total, and it must be less than the total", res, tot)
			}
			if st, tot := wf.Timeouts.Stage.Duration, wf.Timeouts.Total.Duration; st > tot {
				t.Errorf("the stage timeout is %s of a %s total, and it may not exceed the total", st, tot)
			}
			if v, tot := wf.Timeouts.Verify.Duration, wf.Timeouts.Total.Duration; v > tot {
				t.Errorf("the verify timeout is %s of a %s total: a step bounded by it would outlive the job the run is on", v, tot)
			}
			if rd, room := wf.Timeouts.Render.Duration, wf.Timeouts.Total.Duration-wf.Timeouts.FinalizeReserve.Duration; rd > room {
				t.Errorf("the render timeout is %s, and a total of %s leaves %s after the reserve", rd, wf.Timeouts.Total.Duration, room)
			}
			if !tc.byClass {
				return
			}
			class, err := config.ParseDuration(tc.class)
			if err != nil {
				t.Fatal(err)
			}
			// The reserve comes down with the total when it no longer fits in
			// it: a class at or under the workflow's own reserve would leave
			// the run's every remaining second inside finalize, with no stage
			// run and nothing pushed.
			if res := wf.Timeouts.FinalizeReserve.Duration; res >= class {
				t.Errorf("the finalize reserve is %s of the job's own %s class: the run would reach finalize before its first stage", res, class)
			}
			// The property the clamp exists for: at the class's own end the run
			// has reached finalize, so backend.TaskTimeoutSlack is the margin
			// Cloud Run kills the container with and not time the run counted
			// on. The class alone is the bound, not the class plus the slack:
			// finalize has work to do inside it.
			start := time.Now()
			b := Budget{Start: start, Total: wf.Timeouts.Total.Duration,
				Reserve: wf.Timeouts.FinalizeReserve.Duration, Stage: wf.Timeouts.Stage.Duration,
				Now: func() time.Time { return start.Add(class) }}
			if !b.Exhausted() {
				t.Errorf("at the job's %s class the run is still in its stages (finalize begins at %s), and Cloud Run kills the container at %s: the run would end with no result and no pull request",
					class, b.finalizeAt().Sub(start), class+backend.TaskTimeoutSlack)
			}
		})
	}
}

// TestImplicitReviewJobIsNotClampedToAProfilesClass: the clamp bounds a run by
// the class of the shared job it is in, and the installation's implicit default
// review-only job has no class — no published profile states a timeout_class for
// it, and the job the deployment sized at the total a repository workflow that
// names none is given is not the job a policy profile of the same name is. The
// policy here is the case that would read wrong: a project whose default profile
// pins another provider, so its list holds a profile named as this job's name
// spells while the two are different jobs of different providers.
//
// Mutation (run, restored): let the implicit job fall through to
// p.ProfileFor(job.Profile). The case that names a class fails — the run is cut
// to a class its own job was not deployed with.
func TestImplicitReviewJobIsNotClampedToAProfilesClass(t *testing.T) {
	ctx := context.Background()
	cfg, problems := config.Parse([]byte(clampConfigYAML))
	if len(problems) > 0 {
		t.Fatalf("parsing the fixture config: %v", problems)
	}
	_, fresh, err := cfg.SelectWorkflow(identityWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	total := fresh.Timeouts.Total.Duration

	p := policyOf(map[string]config.JobProfile{"standard": profileOf("bitbucket")})
	pr := p.Profiles["standard"]
	pr.TimeoutClass = "20m"
	p.Profiles["standard"] = pr
	r := implicitReviewRun(t, gitprov.KindGitHub, "acme/app", p, true)
	if _, _, _, err := r.jobIdentity(ctx); err != nil {
		t.Fatalf("jobIdentity(%s) = %v", implicitReviewJobName(gitprov.KindGitHub), err)
	}
	wf := fresh
	if err := r.clampTotalToJob(ctx, &wf); err != nil {
		t.Fatalf("clampTotalToJob: %v", err)
	}
	if got := wf.Timeouts.Total.Duration; got != total {
		t.Errorf("the run's total is %s, want %s: the implicit review job states no class, and the profile its name happens to spell is another job's",
			got, total)
	}
	if got := wf.Timeouts.Stage.Duration; got != fresh.Timeouts.Stage.Duration {
		t.Errorf("the run's stage timeout is %s, want %s: nothing is cut on a job the run is not bounded by a class of",
			got, fresh.Timeouts.Stage.Duration)
	}
}
