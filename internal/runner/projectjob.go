package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/repourl"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The run's job identity (plan task 3.3, design §4.1 and §12a items 1 and 2).
//
// Under the project-centric model one Cloud Run job is shared by every
// repository admitted to a profile, so the job a run is in no longer names one
// repository: the run has to know *which* job it is in to know which provider
// it may clone from, which admission list holds it and where its clone comes
// from. That identity is the (profile, catalog entry) the job's own name
// was computed from (gcp.ProfileJobName), and the run gets it
// by computing every name the published policy defines and matching
// CLOUD_RUN_JOB against them — never by parsing the name (R2-5: derive
// truncates the readable part, profile names hold hyphens, an api-key job's
// account segment is empty and "fugaro-p-" is also the legacy stem of an owner
// named "p", so a shape test would misread a per-repository job as a project
// job and halt it).
//
// jobTriple is one profile job's identity: the (profile, catalog entry) its
// name was computed from (J1, spec item 2). A zero value is not an identity:
// it is what a run on no project job has, and r.job.Profile == "" is how every
// reader tells the two apart.
type jobTriple struct {
	Profile string
	Entry   string
}

// jobClass is which class of run this is: a coding run, or a review or a
// diagnosis (CSR8). It is a property of the run's own markers (runClass) and
// never of a job name.
//
// classCoding is the zero value deliberately.
type jobClass int

const (
	classCoding jobClass = iota
	classReview
)

// runClass is the class this run is: review (or diagnosis) or coding.
//
// The markers are the launcher's own and never anything the job's environment
// says, so a container cannot be told which class it is by the name it was
// started under. There are two, and either is enough:
//
//   - spec.Mode == recipe.ModeReview, which is the mode finishLaunch sends a
//     run to the variant on (internal/cli/run.go). It is the task's mode and
//     not the pull requests it names: `fugaro run --pr N --recipe review-only`
//     carries ReviewPRs with an empty Mode and is launched onto the shared
//     coding job, so its run is a review (r.review, reviewmode.go) on the
//     coder's container, and only `fugaro review` — the class whose container
//     mounts no App key and no Claude token — carries the mode.
//   - spec.ReviewClass, the diagnosis launch's marker (docs/troubleshoot-cloud
//     D2411): the cloud tier of `fugaro troubleshoot` runs a mode: artifact
//     recipe (D2402) on the same credential-less variant (D2403), and the mode
//     alone would make it a coding-class run the variant's doors halt. The
//     mode still wins where the two would disagree — a mode: review spec is a
//     review whatever this field says — task.Validate refuses the field
//     outside mode: artifact, and resolveRecipe refuses a spec carrying it
//     against a recipe that holds no diagnose step (runner.go), so no other
//     run claims the class.
//
// Every reader of the class reads it here, the model path (reviewClassRun,
// gateway.go) included, so a diagnosis admitted by the second marker is served
// as a review is, without any reader being taught what a diagnosis is.
func (r *run) runClass() jobClass {
	if r.spec.Mode == recipe.ModeReview || r.spec.ReviewClass {
		return classReview
	}
	return classCoding
}

// projectJob is the identity this run adopted, and whether the job it is in is
// a shared project job at all. A run that is not on a project job keeps phase
// 1's rules: the provider comes from the slug and the repository, only the
// project's allow_repos applies, and the clone URL is the job's environment's.
//
// A profile job is a project job — the shared kind of the model, and the only
// one that survives J5 — so this answers true for it too, and it is the two
// axes a profile job does not carry that its readers ask about separately
// (jobTriple.profileJob, runKind).
func (r *run) projectJob() (jobTriple, bool) {
	return r.job, r.job.Profile != ""
}

// profileJob reports whether this identity is a profile job: a job of (profile,
// catalog entry), which carries no provider, no account and no review twin
// (J1, spec item 2). The entry is what says so, because the entry is the axis
// only a profile job's name has.
func (t jobTriple) profileJob() bool { return t.Entry != "" }

// name is the profile job's own name, as the platform reported it and as a
// message spells it: gcp.ProfileJobName of the pair, written and never parsed
// (R2-5). The zero value of a run on no project job is named by nothing and
// never reaches a message: every reader asks for this behind projectJob().
func (t jobTriple) name() string {
	return gcp.ProfileJobName(t.Profile, t.Entry)
}

// reviewClassJob reports whether the review class's model path may be served
// from this job: any profile job.
//
// A profile job carries no review twin (spec item 2), so a review is a run on
// an ordinary profile job and not a job of its own (spec item 7): its identity
// is what says review, and the class is the run's own marker (r.runClass).
// A profile job mounts no model credential and no Claude token at all, so
// there is no coding class's credential for a review run to be taking instead.
func (t jobTriple) reviewClassJob() bool {
	return t.profileJob()
}

// runKind is the git provider kind this run may act as, and whether it can
// name one at all. A profile job's name carries a profile and a catalog entry
// and no forge (spec item 2, J1), so the kind is derived from the run's own
// identity: the storage slug it was launched with and the repository its task
// names (providerForSlug).
//
// A slug no kind produces answers ok = false, and the caller refuses: the slug
// and the repository disagree, and no guess at the kind is a placement.
func (r *run) runKind() (string, bool) {
	return providerForSlug(r.d.Store.Slug(), r.spec.Repo)
}

// jobIdentity computes and matches this run's job identity, and is the run's
// whole identity decision (plan task 3.3 step 1). It is called once, from
// admissionCheck, which is the one place that runs for a run with a Cloud Run
// execution and before any git credential exists.
//
// It returns the (profile, provider, account) of a matched per-account project
// job — the provider and the account empty on a profile job, whose identity is
// its profile and its catalog entry — or three empty strings and no error for a
// run in a per-repository job (the phase-1 path) and for a run with no Cloud Run
// execution at all. An error is a halt: a job the run cannot place is a job it
// may not adopt an identity from.
//
// The published policy is read here (memoized, so it is the same read the rest
// of the run uses: one node, one decode, one token take) because the set of
// names to compute *is* the policy: every profile it defines — with the
// profile's own provider and the account its mounts name on the per-account
// jobs, and with every catalog entry in use on the profile jobs (F13, J1's
// half of the job model).
func (r *run) jobIdentity(ctx context.Context) (profile, provider, account string, err error) {
	job, err := r.jobName()
	if err != nil {
		return "", "", "", err
	}
	if job == "" {
		// No Cloud Run execution: no job identity to bind to (R2-9). A docker
		// run, a local invocation and `fugaro exec --provider fake` never
		// reach this, which is also why the fake provider needs no exemption.
		return "", "", "", nil
	}
	p, found, err := r.projectPolicy(ctx)
	if err != nil {
		return "", "", "", err
	}
	id, project, err := matchJobName(job, p, found)
	if err != nil {
		return "", "", "", err
	}
	if !project {
		// A matched name with no identity. Nothing reaches this today —
		// matchJobName halts every name it does not compute a job triple for
		// (J5d-a) — and it is here so that a candidate set that ever admits a
		// name without a triple returns without adopting one.
		return "", "", "", nil
	}
	r.job = id
	return id.Profile, "", "", nil
}

// jobName is the name of the deployed job this run is a run of — the one name
// the run is placed by (matchJobName) and the one it reports to the credentials
// service (serviceIdentities) — and "" when the run has no job to name at all,
// which is the local invocation alone.
//
// On Cloud Run it is read from the platform's own report of the run's execution
// (Deps.Execution, which internal/cli fills from backend.ExecutionFromEnv) and
// not from the environment: a launcher can override any job env var, and the
// job's name is the one thing about the job a launcher cannot write (finding 4,
// 12a item 1). Deps.Execution carries the name the platform returned, and
// ExecutionFromEnv refuses an empty CLOUD_RUN_JOB before any of this runs
// (internal/backend's codec), so "no name" here means "not on Cloud Run" — and
// "not on Cloud Run" is local only when the invocation said so (Deps.Local).
// A process no backend claims is in the cloud (backend.Platform.InCloud fails
// closed) and has no job name to place, so it can neither adopt a project
// job's identity nor be told apart from one: it halts here, before any git
// credential (review C2).
//
// On Batch the platform reports no deployed job. A Batch job is created per run
// and named after the run (batch.JobID, design compute-backend.md §2.4), so the
// name such a report carries — FUGARO_BATCH_JOB, written by the launch
// (internal/backend/batch/env.go) — is one no deployer and no policy ever
// computed, and a run placed by it would end at cannotPlaceJob (F9). What a
// Batch job carries instead is the name of the deployed job its run stands in
// for (backend.DeployedJobEnv, R6): the very name CLOUD_RUN_JOB carries for a
// run on Cloud Run — gcp.ProfileJobName(profile, entry) — because the deployed job is the job the run's identity, its
// admission and its clone URL are all read from, and on Batch the launch is
// what knows which one that is (BR8 writes it). The name is therefore
// launcher-forgeable, exactly like FUGARO_RUN and FUGARO_BATCH_JOB, where the
// Cloud Run name is not, and the difference is deliberate rather than
// overlooked: everything this name decides is what the run believes about
// itself, while what bounds a Batch run is the job it is really on — whose
// service account the credentials service verifies every call by, reading no
// header for it (auth.go's verifyJob, C3.9), and whose container the platform
// mounts before the run starts.
//
// The backend is the one the platform's own signal claims, asked through
// backend.DetectPlatform: Cloud Run's CLOUD_RUN_EXECUTION first, Batch's
// BATCH_TASK_INDEX and BATCH_TASK_COUNT second, and neither for a process no
// platform claims. It is never a FUGARO_* variable, and never the shape of the
// name the run was handed. Both of those are the launcher's: FUGARO_BACKEND is
// written into the job definition, and Deps.Execution is composed by the codec
// out of FUGARO_GCP_PROJECT and FUGARO_REGION beside the platform's own
// CLOUD_RUN_JOB and CLOUD_RUN_EXECUTION, so a launcher that wrote a slash into
// the project or the region leaves a name that does not parse as a Cloud Run
// execution at all. A branch that read either of those would let that launcher
// take the Batch path on Cloud Run and choose the run's identity — its
// provider, its admission, its clone URL (finding 4, 12a item 1). Asking Cloud
// Run first is what closes it:
// a Cloud Run job whose definition also carries the Batch pair is placed by the
// job the platform put it in, and a Batch task whose launcher wrote
// CLOUD_RUN_EXECUTION into it stops on its own job id (cannotPlaceJob) rather
// than adopting an identity.
func (r *run) jobName() (string, error) {
	if r.d.Execution == "" {
		if r.d.Local {
			return "", nil
		}
		return "", fmt.Errorf("this run reports no Cloud Run execution and is not a local invocation (fugaro exec --task-file): a process no backend claims is in the cloud, and with no job name it cannot be placed in the job it is in, so it adopts no identity and is not admitted. The run stops before any git credential is requested; check that the job's environment carries the platform's own variables (CLOUD_RUN_JOB, CLOUD_RUN_EXECUTION)")
	}
	// The Batch branch is taken on the platform's own signal alone — the pair
	// Batch injects into every task — and Cloud Run's is asked first, so a Cloud
	// Run job whose definition also carries that pair is still placed by the job
	// the platform put it in (the paragraph above). On Batch the name the
	// platform reports is the run's own job id, which is not an identity
	// (batchDeployedJob).
	if backend.DetectPlatform(r.jobEnv).Backend() == backend.CloudBatch {
		return r.batchDeployedJob()
	}
	job, err := backend.JobOf(r.d.Execution)
	if err != nil {
		return "", fmt.Errorf("the execution this run reports (%s) cannot be read back into a job name: %w", r.d.Execution, err)
	}
	return job, nil
}

// batchDeployedJob is the deployed job a Batch run stands in for, read from the
// job's own environment (backend.DeployedJobEnv): the name the launch wrote
// there because nothing else on the VM names it (jobName's third paragraph).
//
// An environment that carries none is refused rather than placed: with no name
// the run cannot be told which job's identity it may adopt, and a run that
// placed itself some other way — by its own Batch job id, by its slug — would
// be taking a provider, an admission list and a clone URL from a name nobody
// wrote (R2-5). The state it names is a launch older than the release that
// writes the variable, which is why the fix is an update rather than anything
// the run can read.
func (r *run) batchDeployedJob() (string, error) {
	job := r.jobEnv(backend.DeployedJobEnv)
	if job == "" {
		return "", fmt.Errorf("this run's job is on the cloud-batch backend (%s is %q) and its environment names no deployed job (%s is not set): a Batch job is created per run and named after the run, so nothing on its VM names the job the run stands in for, and with no name the run cannot be placed in the job it is in — it adopts no identity and is not admitted. The launcher writes that name (batch-run-identity R6); a launch older than the release that writes it carries none, so update the Fugaro that launches this repository's runs (brew upgrade dimipaun/tap/fugaro, then fugaro update) and launch it again. The run stops before any git credential is requested",
			backend.BackendEnv, backend.CloudBatch, backend.DeployedJobEnv)
	}
	return job, nil
}

// matchJobName decides which job job is, on values alone: the triple of the
// profile job whose computed name it is (project = true), or a halt.
//
// A profile job is the only kind of project job (spec item 2): the name it
// carries is (profile, catalog entry) and nothing else (F13), matched against
// the names the published policy computes and never parsed (R2-5). A name that
// is not one, a retired per-account or per-repository job included, is a halt
// rather than a job the run is told it is in.
func matchJobName(job string, p *projectpolicy.Policy, found bool) (jobTriple, bool, error) {
	if found {
		if profile, entry, ok := ProfileJobOfPolicy(p, job); ok {
			return jobTriple{Profile: profile, Entry: entry}, true, nil
		}
	}
	return jobTriple{}, false, cannotPlaceJob(job, p, found)
}

// profileJobCandidates is every (profile, catalog entry) the published policy's
// project deploys a profile job for (J1, spec item 2): each profile the policy
// defines, and each catalog entry in use — projectpolicy.ProfileJobEntries,
// which is the default entry every workflow that names none runs (F13) plus
// every entry the project's workflow mapping names (IM7).
//
// The entries come from that one function and not from a rule of this file's
// own: the installer deploys this set (J2b) and the launcher targets it (J3),
// so a name one of the three computes and another does not is a run that halts
// in the job it is in, or a job nobody places. The set is computed once per run
// from the one policy read, and its size is the plan's cost note taken one
// axis further: N profiles × E entries of string comparisons, no regex and no
// prefix test.
//
// The triple a match produces carries the pair and nothing else — no provider,
// no account, no class — because that is what the name encodes (R2-5: a name is
// matched against computed names, never parsed). A profile job's forge, its
// repository and its purpose are the run's own identity's (runKind,
// r.runClass): the name holds no forge, no account, no repository and no review
// twin to read one from.
//
// A policy of nil — a project that has published none — has no profile to
// compute a name from and answers nothing here, which is the phase-2
// installation the per-account and per-repository paths keep serving.
func profileJobCandidates(p *projectpolicy.Policy) []jobTriple {
	if p == nil {
		return nil
	}
	names := p.ProfileNames()
	if len(names) == 0 {
		return nil
	}
	entries := p.ProfileJobEntries()
	out := make([]jobTriple, 0, len(names)*len(entries))
	for _, name := range names {
		for _, entry := range entries {
			out = append(out, jobTriple{Profile: name, Entry: entry})
		}
	}
	return out
}

// ProfileJobOfPolicy is the (profile, catalog entry) of the profile job named
// job that the published policy's project deploys, and whether it deploys one.
// It is what matchJobName places a run with, over profileJobCandidates, so a
// reader outside this package cannot disagree with the runner about which
// profile job a name is, and never parses the name back (R2-5).
//
// It is a function of its own and not ProjectJobOfPolicy's answer: the two are
// separate namespaces (C-JOBNAME — a profile job's name hashes the pair under
// its own "profile\0" domain), and the readers that show a run's job put a
// per-account triple on a row whose contract keeps profile and provider
// present together, a pair a profile job's name carries neither half of.
//
// ok is false for a name no profile of the policy computes: a per-account job,
// a per-repository job, another installation's, or one a policy no longer
// describes. p may be nil, which is a project that has published no policy and
// so deploys no profile job.
func ProfileJobOfPolicy(p *projectpolicy.Policy, job string) (profile, entry string, ok bool) {
	if p == nil || job == "" {
		return "", "", false
	}
	for _, c := range profileJobCandidates(p) {
		if gcp.ProfileJobName(c.Profile, c.Entry) == job {
			return c.Profile, c.Entry, true
		}
	}
	return "", "", false
}

// ProjectJobDefaultProfile is the profile a workflow that names no job profile
// runs on, for a job serving provider, and "" when the policy defines none for
// that provider.
//
// It is the provider-default rule of D2310 and R8: a project that mixes
// providers has one default profile per provider, the project's own default
// (`standard`) for the first of them and `standard-<provider>` for another, so
// a workflow's silence resolves against the provider of the repository it is
// written in and not against one profile every repository would land on. The
// provider is read on both sides of the rule rather than trusted from the
// name: a profile called `standard-bitbucket` whose provider is github is not
// the Bitbucket default, and a policy that defines one is a policy whose
// repository the launch keeps on its per-repository job.
//
// It is exported because the launcher and the runner's candidate logic answer
// the same question over the same policy and must agree (contract.md: they
// answer `JobChoice` "name for name"). internal/cli's launchProjectJobFor
// calls it for a workflow that names no profile and computes the job's name
// from the profile it returns, and this package's candidate set
// (projectJobCandidates) is the set of names that answer holds over, so the
// launcher can only compute a name the runner places. A return of "" is the
// choice of no profile: the policy defines no profile for the repository's
// provider at all, and the launch keeps the per-repository job it has always
// had.
//
// p may be nil, which is a project that has published no policy and so has no
// default for any provider.
func ProjectJobDefaultProfile(p *projectpolicy.Policy, provider string) string {
	if p == nil || provider == "" {
		return ""
	}
	if pr, err := p.ProfileFor(projectpolicy.DefaultProfileName); err == nil && pr.Provider == provider {
		return projectpolicy.DefaultProfileName
	}
	named := projectpolicy.DefaultProfileName + "-" + provider
	if pr, err := p.ProfileFor(named); err == nil && pr.Provider == provider {
		return named
	}
	return ""
}

// cannotPlaceJob is the halt for a non-empty CLOUD_RUN_JOB that is not a profile
// job the published policy defines: another installation's job, a retired
// per-account or per-repository job, a job of a module version the policy no
// longer describes, or one created by hand. None of them is an identity the
// run may adopt, so it stops, naming the job and the profile jobs this
// project's policy does define.
//
// The fix is a command either way: publishing the policy where there is none,
// and the plain `fugaro update` where there is one and the job is stale (no
// flag: a run holds no config to read the project from).
func cannotPlaceJob(job string, p *projectpolicy.Policy, found bool) error {
	detail := "This project has published no policy, so it defines no profile job"
	fix := "The fix is `fugaro doctor`, then `fugaro project policy publish` with the profiles this project's fugaro.yaml defines"
	if found {
		if names := p.ProfileNames(); len(names) > 0 {
			detail = fmt.Sprintf("This project's published policy defines the profiles %s, and a project job is a profile job: gcp.ProfileJobName of one of them and a catalog entry of the project's image catalog", strings.Join(names, ", "))
			fix = "The fix is `fugaro doctor`, then `fugaro update` with the current Fugaro, whose first apply is the one that deploys this project's jobs from that policy"
		} else {
			detail = "This project's published policy defines no profiles, so it defines no profile job"
		}
	}
	return fmt.Errorf("this run is in the Cloud Run job %s, and that is not a profile job of this project's policy: a job the run cannot place may be another installation's, a retired job, a job of a module version this policy no longer describes, or one created by hand, and the run adopts no identity from it. %s. %s",
		job, detail, fix)
}

// checkProjectCheckoutOrigin settles the checkout a project job works on when
// its image already holds one: it is the run's own repository's, it is put into
// a state this run wrote, and only then does anything fetch through it (D2308,
// review F22). Every other repository the image baked is removed before the
// agent starts (D2309, review F23) — this job class's half of it, the other
// being openBakedCheckout's. A run in a per-repository job, and a work
// directory with no checkout at all, pass: the first is the admission's own
// case (openBakedCheckout), and the second clones.
//
// The guard this replaces refused every checkout a project job's image held
// (review C5), because a project job's image was the base one and baked none —
// so any checkout was something the run did not make, and its .git/config,
// which also holds push URLs, url rewrites and hooks, was code the profile's
// credential would have run. The job model no longer decides that: a project
// job runs the project's catalog image (S10), whose generated stages bake the
// checkout of every repository the entry serves (D2301), and the entry's own
// Dockerfile may clone into the work directory besides. What replaces the
// refusal is the reset gitops' ResetBakedGit performs — the configuration
// replaced by one the run writes, the hooks removed, the replace refs and
// grafts dropped, the build's leftovers cleaned — so what a run works on is a
// checkout whose configuration, hooks and refs are the run's own, whichever
// stage put the files there. A checkout whose origin is not this run's
// repository is refused before that reset, as it was before: no origin can
// vouch for a checkout of another repository.
//
// Which checkout it is comes from bakedProjectCheckout, and it is read before
// the provider is opened, so every refusal below is a run that requested no git
// credential and fetched nothing.
func (r *run) checkProjectCheckoutOrigin(ctx context.Context, remote string) error {
	_, project := r.projectJob()
	if !project {
		return nil
	}
	// The provider this run may act as, which is the job's own on a per-account
	// job and the run's identity's on a profile one (runKind).
	kind, ok := r.runKind()
	if !ok {
		// Unreachable: admissionCheck refused a run whose slug and repository
		// name no one repository under any kind before any checkout was opened,
		// and it is the same derivation both times. The empty kind stays
		// fail-closed: remoteAdmissionErr compares the checkout's origin
		// against a kind no host belongs to.
		kind = ""
	}
	// A tree this run may not work on goes and the run clones its own (CF1,
	// D3440): the refusal a guard below writes is this run's answer to a
	// checkout the image holds that is not one it can use, and it is the same
	// answer openBakedCheckout gives one. A local invocation keeps the refusal
	// instead and stops (discardBakedCheckout, F24).
	//
	// Only a refusal about the tree goes that way. What settleProjectCheckout
	// fails with besides those is the run's own machinery — the repositories the
	// image baked beside this run's, which it could not remove, and a state
	// directory that would sit inside the checkout the agent works in — and that
	// ends the run rather than sending it to clone its own: neither is a tree to
	// log a line about and clone over, and both end the run in openBakedCheckout,
	// which asks the same questions of the other job class.
	err := r.settleProjectCheckout(ctx, kind, remote)
	if err == nil {
		return nil
	}
	var unusable treeUnusable
	if !errors.As(err, &unusable) {
		return err
	}
	return r.discardBakedCheckout(ctx, err)
}

// treeUnusable marks the failures of settleProjectCheckout that are about the
// tree the image holds and not about the run's own machinery: the checkout is
// another repository's, it cannot be read, or it cannot be reset. Those are the
// ones this run answers by discarding the tree and cloning its own (CF1, D3440),
// and the marker is what tells them from the rest. It wraps, so the text a
// reader of the run's log sees is the refusal's own — why the tree went, not
// that a marker carried it — and errors.Is and errors.As keep answering what
// they answered before it existed.
type treeUnusable struct{ err error }

func (e treeUnusable) Error() string { return e.err.Error() }

func (e treeUnusable) Unwrap() error { return e.err }

// settleProjectCheckout is checkProjectCheckoutOrigin's own work, split out so
// that the caller decides what a "no" does (discardBakedCheckout). Two kinds of
// failure come out of it, and treeUnusable is what tells them apart: the
// refusals about the tree this project job's image holds — is it one this run can
// use? — which the caller answers by discarding it, and the failures of the run's
// own machinery, which end the run instead.
//
// "No" from the two returns below is the quietest one: the image holds no
// checkout of this run's repository at all — a project job's image bakes the
// project's repositories and this run's is not among them — so the run clones
// its own, and the clone path is the absence of a usable bake and nothing else
// (openCheckout reads r.cloned, D3440, F35).
func (r *run) settleProjectCheckout(ctx context.Context, kind, remote string) error {
	if err := r.removeOtherBakedRepos(); err != nil {
		return err
	}
	dir := r.bakedProjectCheckout()
	if dir == "" {
		// No checkout: the run clones remote.
		r.cloned = true
		return nil
	}
	repo, err := gitops.Open(dir, nil)
	if err != nil {
		// Not a checkout after all: the run clones remote.
		r.cloned = true
		return nil
	}
	origin, err := strip(repo).BakedGitOrigin(ctx)
	if err != nil {
		return treeUnusable{fmt.Errorf("the checkout this run found at %s cannot be reset to the state this run works from: %w", dir, err)}
	}
	// The image's own configuration is not the run's, and its origin is the one
	// line of it this run quotes: registered before anything can print it, as
	// the job's remote and a work-directory checkout's are (bootstrap).
	r.addRemoteSecrets(origin)
	if err := remoteAdmissionErr(origin, kind, r.spec.Repo, r.d.Store.Slug()); err != nil {
		return treeUnusable{fmt.Errorf("the checkout this run found at %s is not this run's repository (origin %s): %w", dir, remoteDisplay(origin), err)}
	}
	if err := strip(repo).ResetBakedGit(ctx, remote, r.bakedHooksDir()); err != nil {
		return treeUnusable{fmt.Errorf("the checkout this run found at %s cannot be reset to the state this run works from: %w", dir, err)}
	}
	if dir == r.d.WorkDir {
		return nil // already the work directory: there is nothing to adopt
	}
	// The image may hold a second checkout, in the work directory the run
	// started in — a hand-written entry's own clone (D1208) beside the per-slug
	// stage an engine-generated one writes (D2301) — and it is verified here,
	// before this run works from the per-slug one: the guard this run replaces
	// refused a work-directory checkout of another repository, and a second one
	// left unchecked would readmit exactly that — the read of /work/repo C5's
	// refusal was about — because the run adopts the per-slug directory and
	// never looks at the work directory again.
	if err := r.refuseForeignWorkDirCheckout(ctx, kind); err != nil {
		return treeUnusable{err}
	}
	// From here the checkout this run works on is this one, as it is for a
	// per-repository job that adopts its own baked path (openBakedCheckout),
	// and for the same reason: everything bootstrap reads of the checkout from
	// now on — which remote the agent's git and the push name, which tree a
	// stage runs in — reads this directory.
	if err := stateDirOutsideCheckout(dir, r.d.StateDir); err != nil {
		return err
	}
	r.d.WorkDir = dir
	// The record's image has to name the commit this run's checkout is at, and
	// the read bootstrap made ran while the work directory held no checkout of
	// this run's — where imageInfo falls back to the commit the image's own
	// record names, which belongs to whichever repository the image was built
	// from. Read here, after the adoption and before the sync below moves the
	// checkout off the baked commit, as openBakedCheckout's adoption does.
	if sha := r.bakedHead(ctx); sha != "" {
		if r.rec.Image == nil {
			r.rec.Image = &runstore.ImageInfo{}
		}
		r.rec.Image.BakedCommit = sha
	}
	return nil
}

// bakedProjectCheckout is the checkout a project job's image holds for this
// run, or the empty string when it holds none and the run clones.
//
// The directory the image baked this run's own repository at is preferred: it
// is the one an engine-generated bake stage writes (runner.BakedDir), which is
// the stage D2308 trusts, and it is the layout imagebake guarantees — the
// generated stages bake at a per-slug path and never at /work/repo, so a
// hand-written entry's own clone sits in the work directory beside it. That
// clone is taken when there is no per-slug checkout — a derived image whose
// Dockerfile clones is a definition D1208 leaves to its author — and it is
// reset like the baked one, since the guard this replaces refused it for the
// same reason it refused any other.
func (r *run) bakedProjectCheckout() string {
	for _, dir := range []string{BakedDir(r.d.WorkDir, r.d.Store.Slug()), r.d.WorkDir} {
		if _, err := gitops.Open(dir, nil); err == nil {
			return dir
		}
	}
	return ""
}

// refuseForeignWorkDirCheckout refuses a checkout of another repository in the
// work directory this run started in, when the checkout it adopts is the
// per-slug directory beside it (review F25).
//
// Which checkout is adopted is a preference, not an exclusion: an image whose
// entry both bakes the per-slug path and clones into its own WORKDIR holds a
// checkout of each, and the guard above reads only the one it adopts. The other
// is a checkout of another repository whenever the entry serves one, and a run
// that adopts the per-slug directory works from there — the agent's stages run
// in it, and nothing reads the work directory again — so the refusal has to be
// made here or it is not made at all.
//
// A checkout of this run's own repository in the work directory is left where
// it is: it is the source this run holds a grant over, and what the run works
// on is the checkout it reset and adopted.
func (r *run) refuseForeignWorkDirCheckout(ctx context.Context, kind string) error {
	repo, err := gitops.Open(r.d.WorkDir, nil)
	if err != nil {
		return nil // no checkout beside this run's own: the run adopts what it found
	}
	origin, err := strip(repo).BakedGitOrigin(ctx)
	if err != nil {
		return fmt.Errorf("the checkout this run found at %s cannot be verified as this run's: %w", r.d.WorkDir, err)
	}
	r.addRemoteSecrets(origin)
	if err := remoteAdmissionErr(origin, kind, r.spec.Repo, r.d.Store.Slug()); err != nil {
		return fmt.Errorf("the checkout this run found at %s is not this run's repository (origin %s): %w", r.d.WorkDir, remoteDisplay(origin), err)
	}
	return nil
}

// removeOtherBakedRepos removes every directory the image baked beside this
// run's own (D2309, review F23): a catalog image bakes the checkout of every
// repository its entry serves (D2301), so leaving them in place would let this
// run's agent read a repository this run holds no grant over and works on none
// of. Only the directory named by this run's storage slug stays — the run's own
// repository's, whichever stage baked it.
//
// Both job classes call it, each from the function that settles its checkout:
// checkProjectCheckoutOrigin for a project job, openBakedCheckout for a
// per-repository one. The read F23 names is a property of the shared image's
// layout (D1900: the per-repository class runs the project's catalog image too)
// and not of the job class, so neither class leaves a sibling for its agent.
// The call is before the checkout decision either way: a run that finds no
// baked checkout of its own clones, and the other repositories the image baked
// are no more its to read for that. The one run that reaches neither call is a
// per-repository job whose storage slug derives no provider kind
// (providerForSlug): it adopts no baked directory either, so the layout this
// removal is about is not the layout it runs in.
//
// The directories are found by their position beside the work directory, so
// before anything is removed the run has to be able to show that directory is
// the job image's own (review F24). A caller supplies a local invocation's
// (exec's --workdir, whose default only happens to spell the path a job image's
// WORKDIR does), and the directory beside a caller's is the caller's too —
// holding their own directories and files, not all of them repositories — so a
// local run removes nothing at all. Deps.Local is that distinction and the one
// place it is read: its zero value means the run is in the cloud, in a job the
// platform placed, whose work directory the job's image chose and no caller did.
// That is the layout this removal and D2309's read are about.
func (r *run) removeOtherBakedRepos() error {
	if r.d.Local {
		return nil
	}
	root := filepath.Join(filepath.Dir(r.d.WorkDir), BakedRepoRoot)
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the baked repositories at %s: %w", root, err)
	}
	keep := r.d.Store.Slug()
	for _, entry := range entries {
		if entry.Name() == keep {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("removing %s, which the image baked for a repository this run is not for: %w", path, err)
		}
	}
	return nil
}

// bakedHooksDir is the directory a reset baked checkout points core.hooksPath
// at: an empty directory this run owns, so no hook the image's build installed
// runs for this run — on the agent's commits, whose stamp pass-throughs chain
// to whatever the checkout configures (writeStampHooks), or anywhere else.
//
// It is under the state directory, the one place of the run's own that is
// outside the checkout (stateDirOutsideCheckout), and ResetBakedGit empties and
// re-makes it, so a file an earlier execution of the job left in it is not one
// a later hook reaches.
func (r *run) bakedHooksDir() string {
	return filepath.Join(r.d.StateDir, "baked-hooks")
}

// cloneURL is where this run clones from (design §4.1(1), plan task 3.3 step
// 3).
//
// On a project job it is computed, never read: task.json's repository, the
// provider the job's own name pins, and the project's clone URL for that
// repository when the policy names one. FUGARO_REMOTE is not consulted at all
// — it is a launcher-writable value (12a item 2, D10) and a shared job sets
// none, so a launcher that overrides it must not be able to point the run at
// another repository. The URL that comes back was checked against the same
// rules the deployer applies (repourl.CloneURL, one function for both), so a
// project job cannot clone from anything but its own repository.
//
// A run in a per-repository job keeps the phase-1 answer: the origin of a
// checkout already in the work directory, else the job's FUGARO_REMOTE.
//
// A cloud run in that class whose bake went — the tree the image held was
// another repository's or could not be read, so discardBakedCheckout removed it
// (CF1, D3440) — and whose environment names no remote at all has neither: the
// deployer writes FUGARO_REMOTE only on a job whose image holds no checkout of
// this repository (a clone or shared workflow's, a prebuilt entry's), so a job
// whose image baked one carries none, and the bake was the only thing that named
// the repository. Its URL is computed instead, on the same three inputs and
// through the same helper the project-job branch calls (policyCloneURL) —
// task.json's repository, the provider kind this run's own slug derives, and the
// project's clone URL for the repository when the policy names one
// (repourl.CloneURL, which refuses anything that is not this repository's URL on
// its provider's host) — so a run that falls back clones its own repository and
// can be sent nowhere else, and only one whose tree went does (r.bakeDiscarded):
// what a local invocation and a job that still holds its bake clone from is
// their caller's or their job's to name (F24), and such a run stops with
// "FUGARO_REMOTE is empty" rather than reaching for a URL nothing of its own
// named.
func (r *run) cloneURL(ctx context.Context) (string, error) {
	job, project := r.projectJob()
	if project {
		// The kind is the run's own on a profile job and the job's own name's
		// on a per-account one (runKind): task.json's repository, that
		// kind and the policy's clone URL are the three inputs either way.
		kind, ok := r.runKind()
		if !ok {
			// Unreachable: admissionCheck refused a run whose slug and
			// repository name no one repository under any kind, and it runs
			// before anything is cloned.
			return "", fmt.Errorf("this run is in the project job %s, and the slug it was launched with is not the slug of the repository its task names under any provider kind, so this run has no clone URL to compute", job.name())
		}
		return r.policyCloneURL(ctx, kind, fmt.Sprintf("on the job profile %q", job.Profile))
	}
	if remote := r.originURL(ctx); remote != "" {
		return remote, nil
	}
	if !r.bakeDiscarded {
		return "", nil
	}
	kind, ok := providerForSlug(r.d.Store.Slug(), r.spec.Repo)
	if !ok {
		return "", nil
	}
	return r.policyCloneURL(ctx, kind, "under "+kind)
}

// policyCloneURL is where the run of one repository clones it from under one
// provider kind: task.json's repository, that kind, and the project's clone URL
// for the repository when the policy names one. Both job classes compute their
// URL this way — a project job's kind is the one its name pins, a per-repository
// run's the one its own slug derives (cloneURL) — so both are checked against the
// same rules the deployer applies (repourl.CloneURL, one function for both) and
// neither can clone from anything but its own repository. where names the kind
// in the error, each class in its own terms: the job's profile, or the slug's.
func (r *run) policyCloneURL(ctx context.Context, kind, where string) (string, error) {
	p, found, err := r.projectPolicy(ctx)
	if err != nil {
		return "", err
	}
	custom := ""
	if found {
		canonical, err := projectpolicy.Canonical(kind, r.spec.Repo)
		if err != nil {
			return "", fmt.Errorf("the repository this run is for cannot be named in the project's policy: %w", err)
		}
		custom = p.CloneURL(canonical)
	}
	url, err := repourl.CloneURL(kind, r.spec.Repo, custom)
	if err != nil {
		return "", fmt.Errorf("the clone URL of this run's repository %s: %w", where, err)
	}
	return url, nil
}

// checkProjectJobAccount is the account door of a run in a project job. Every
// project job is a profile job, which mounts no Claude token, no App key and no
// forge env (spec items 2 and 5): every credential of its runs is the
// credentials service's, chosen per run from the run's own identity (RS1, F4),
// so the account axis has no answer for it (checkProjectJobServed).
func (r *run) checkProjectJobAccount(ctx context.Context) error {
	job, project := r.projectJob()
	if !project {
		return nil
	}
	return r.checkProjectJobServed(job)
}

// checkProjectJobServed is checkProjectJobAccount's arm for a job whose model
// credentials the credentials service serves: a per-account job whose container
// the service serves (projectJobServed), and every profile job — a profile job
// mounts no model credential and no Claude token at all (spec items 2 and 5),
// so its run has nothing to authenticate a model call with either, every
// credential of it is the service's, chosen per run from the run's own identity
// (RS1, F4), and the account axis names no job for it.
//
// The coding arm's rules are each refused for a reason that does not hold here,
// and the first is what this arm exists for:
//
//   - The job holds no Claude token, so the account axis has nothing to be
//     about. The axis is a statement about the token a job mounts
//     (config.ProjectJobTokenAccount), and the class's mounts are exactly what
//     the service took away — so comparing the run's own credential against
//     the job's account would refuse every run of a job that is doing what it
//     was deployed to do. Which credential serves a call is the credentials
//     service's answer now, walked from the project's routing table (R2: the
//     in-job gateway holds no key and no table).
//   - The account's allow_repos list is not read either, for the same reason:
//     it is the bound on a token's blast radius (D3), and there is no token
//     here. Which repositories may reach which credential is the table's
//     admissions, which the service refuses a call by.
//   - And the run is admitted, which is the arm a `vertex` file takes (R1): a
//     run of a served job reaches its model by the path its own configuration
//     walks — the service's address in the execution's environment, or the
//     job's own GCP identity — and a run that reaches neither is refused
//     upstream instead (noAuthRefusal), with the sentence that names the fix
//     the launcher has.
func (r *run) checkProjectJobServed(job jobTriple) error {
	return nil
}

// claudeAccountOf is a selection as a job's account axis and the policy's
// accounts block spell it: the default account and no selection at all are both
// the empty account (internal/cli's projectJobAccount is the launcher's copy of
// this rule, and config.ProjectJobAccounts/ProjectJobTokenAccount are the same
// spelling).
func claudeAccountOf(selected string) string {
	if selected == config.DefaultClaudeAccount {
		return ""
	}
	return selected
}

// selectedName is a selection as a message spells it, "" included: the default
// account is the name of the account a run with no selection uses.
func selectedName(selected string) string {
	if selected == "" {
		return config.DefaultClaudeAccount
	}
	return selected
}
