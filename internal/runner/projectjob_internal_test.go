package runner

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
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
			job:     gcp.ProfileJobName("standard-bitbucket", config.DefaultCatalogEntry),
			defines: map[string]config.JobProfile{"standard-bitbucket": profileOf("bitbucket")},
			triple:  jobTriple{Profile: "standard-bitbucket", Entry: config.DefaultCatalogEntry},
			not:     map[string]config.JobProfile{"standard": profileOf("bitbucket")},
		},
		{
			why:     "a name truncated at Cloud Run's length limit",
			job:     gcp.ProfileJobName(long, config.DefaultCatalogEntry),
			defines: map[string]config.JobProfile{long: profileOf("github")},
			triple:  jobTriple{Profile: long, Entry: config.DefaultCatalogEntry},
			not:     map[string]config.JobProfile{longer: profileOf("github")},
		},
		{
			why: "a per-repository job of a repository whose owner is p",
			job: gcp.JobName(legacySlug, identityWorkflow),
			// A project job of a profile named "p" would be this name's own
			// shape, so the policy that defines one is the near miss: the name
			// must halt (nothing places a per-repository job any more, J5d-a),
			// and it must not be adopted as that profile's job.
			not: map[string]config.JobProfile{"p": profileOf("github")},
		},
	} {
		t.Run(tc.why, func(t *testing.T) {
			if tc.defines != nil {
				got, project, err := matchJobName(tc.job, policyOf(tc.defines), true)
				if err != nil || !project || got != tc.triple {
					t.Fatalf("matchJobName(%s) = %+v, project %v, %v; want %+v as a project job", tc.job, got, project, err, tc.triple)
				}
			}
			// The same bytes, under a policy that does not compute them.
			p, found := policyOf(tc.not), tc.not != nil
			got, project, err := matchJobName(tc.job, p, found)
			perRepo := tc.defines == nil
			switch {
			case perRepo && (err == nil || project):
				t.Fatalf("matchJobName(%s) = %+v, project %v, %v; want a halt: nothing places a per-repository job any more (J5d-a)", tc.job, got, project, err)
			case !perRepo && (err == nil || project):
				t.Fatalf("matchJobName(%s) = %+v, project %v, %v; want a halt: this policy computes no such name", tc.job, got, project, err)
			case !strings.Contains(err.Error(), tc.job):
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
	job := gcp.ProfileJobName("retired-profile", config.DefaultCatalogEntry)
	r := identityRun(t, job, slug, nil, p, true)
	_, _, _, err := r.jobIdentity(context.Background())
	if err == nil {
		t.Fatalf("jobIdentity(%s) was accepted: a job the policy does not define must halt", job)
	}
	for _, want := range []string{job, "standard", "profiles"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("the refusal is not one line: %q", err)
	}
}

// TestPerRepositoryJobNameIsRefused: the runner stops placing a run in the
// per-repository job of its own slug and workflow (J5d-a). The launcher's
// fallback for a workflow its project's mapping does not name was the last
// caller, and with it gone no installation launches on one, so a run that finds
// itself in one halts instead of adopting no identity at all. The halt is a
// halt with a policy published, with a policy that defines nothing, and with no
// policy at all — the name is not one any side computes any more, whichever way
// the read went.
//
// Mutation (run, restored): return no error for a name that recomputes to
// gcp.JobName(slug, workflow). This test fails, and so does
// TestRunnerLeavesAPerRepositoryJobToTheOldRules.
func TestPerRepositoryJobNameIsRefused(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	job := gcp.JobName(slug, identityWorkflow)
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
			spec := &task.Spec{Version: 1, RunID: "20260926-221530-abcd", Repo: "acme/app", Ref: "main",
				Workflow: identityWorkflow, OAuthToken: "acme-personal", Task: "Add a feature"}
			r := identityRun(t, job, slug, spec, tc.p, tc.found)
			_, _, _, err := r.jobIdentity(context.Background())
			if err == nil {
				t.Fatalf("jobIdentity(%s) was accepted: nothing places a per-repository job any more", job)
			}
			for _, want := range []string{job} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q lacks %q", err, want)
				}
			}
		})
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
		gcp.JobName(identitySlug(t, "github", "other/repo"), identityWorkflow),
		gcp.JobName(slug, "other-workflow"),
	} {
		t.Run(job, func(t *testing.T) {
			r := identityRun(t, job, slug, nil, policyOf(map[string]config.JobProfile{"standard": profileOf("github")}), true)
			_, _, _, err := r.jobIdentity(context.Background())
			if err == nil {
				t.Fatalf("jobIdentity(%s) was accepted", job)
			}
			for _, want := range []string{job} {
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
			"This project's published policy defines no profiles", "fugaro project policy publish"},
		{"a policy with profiles", policyOf(map[string]config.JobProfile{"standard": profileOf("github")}), true,
			"This project's published policy defines the profiles standard", "then `fugaro update` with the current Fugaro"},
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
// the workflow's work on a job nobody selected for it.
//
// Mutation (run, restored): drop the comparison, so checkJobProfile checks
// only that the policy defines the selected name. The second case below runs
// on the "big" job while its workflow selects standard.
func TestCheckJobProfileHoldsTheRunToTheJobItIsIn(t *testing.T) {
	policy := policyOf(map[string]config.JobProfile{"standard": profileOf("github"), "big": profileOf("github")})
	bigJob := gcp.ProfileJobName("big", config.DefaultCatalogEntry)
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
			job := gcp.ProfileJobName(tc.profile, config.DefaultCatalogEntry)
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
		out[name] = projectpolicy.Account{AllowDataTo: list}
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
