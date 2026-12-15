package infra

// This file holds the survivors of the old project-job deployer: the pieces the
// job model and the retirement still ask for, kept here so that projectjobs.go
// can go whole (J5d-b20). Everything else of that deployer is deleted with it.

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// ImplicitReviewProfile is the profile segment of the installation's implicit
// default review-only jobs (implicitReviewVariant): the ONE review job a project
// has per provider whether or not it declares a profile, deployed for the
// default Claude account. (profile, provider, account) is what the credentials
// service admits a review caller by, so the three segments are the row this
// deployer writes into the service's own table and the one piece 2 of C1
// derives the service's admitted set from, and they are named here rather than
// spelled twice: the account is config.DefaultClaudeAccount, the account a
// review variant's own name spells "default" for (config.ReviewVariantAccount).
//
// It is projectpolicy.DefaultProfileName, the profile a workflow that names
// none runs on: the job serves the repositories of a project that declares no
// profile at all, so it can stand under no other name — and a project whose
// profiles are all Bitbucket ones has no profile that could name it either.
const ImplicitReviewProfile = projectpolicy.DefaultProfileName

// SharedJobProvider reports whether a shared project job serves that git
// provider kind, and it is the one place the answer lives: the deployer
// (ProjectJobs, which skips a profile of a provider it does not serve) and the
// launcher (internal/cli's launchProjectJobFor, which keeps such a repository
// on its per-repository job) both ask it, so the job a launch computes is
// always a job this package deployed.
//
// A skipped profile is not a refused one: the profile is a document the policy
// carries, and skipping it here is what makes "no job is deployed for it" true
// rather than an installation `fugaro update` refuses whole.
//
// Both provider kinds a shared job serves are here since I1
// (docs/shared-jobs-default): the Bitbucket path is built and tested (a job
// that mounts no token and requires the credential proxy, D2302), and the
// tasks of its slice merged behind this list so that a release cut midway
// changed nothing for a Bitbucket project. Admitting a provider here is the
// one-line change that puts its path in service — a provider admitted here is
// served by that path, and this predicate is what tells the launcher the job
// it computed exists.
//
// Every kind of config.Providers is answered — the list is the kinds a
// repository may use — and the test beside this file pins that the two agree,
// so a provider added to that list is not silently given a shared job by a
// forgotten line here.
func SharedJobProvider(provider string) bool {
	return slices.Contains(sharedJobProviders, provider)
}

// sharedJobProviders are the provider kinds a shared project job serves
// (SharedJobProvider). It is a list rather than a comparison so that the test
// can walk it, and it holds kinds of config.Providers. Bitbucket joined it in
// I1, once the credentials service paired a shared job (S2), the runner ran
// one (S3) and the launcher chose one (S4) — a provider admitted before those
// landed would deploy jobs nothing could run on.
var sharedJobProviders = []string{"github", "bitbucket"}

// projectJobImage is the image every shared job of this project runs: the
// project's own answer for a job that names no catalog entry and needs no tag,
// which is what catalog.JobImage gives the empty request (D1900, IS1) — the
// catalog's default entry when the project marks one, and the installation's
// base image when it marks none, which is the image these jobs were deployed
// with before the catalog decided anything.
//
// A profile has no image field (R1), so the catalog's default is the only
// place a project states which image its shared jobs run, and `fugaro update`
// writes one on the pinned base image (D2305) so that a project has an entry
// its jobs run and a place to curate a baked image into. Asking the one
// resolver here rather than spelling the base image is what keeps the
// deployer, the launcher, doctor and the image commands on one answer about
// which image a project's jobs run (F21): the shared job's image and the
// per-repository job's are two answers to the same question, and a second
// spelling of the default in this file is how they would come apart.
//
// The references are this deployer's own, exactly as repoCtx's are: the
// installation's base image stands for both the base and the repository
// reference, because a shared job belongs to no repository and has no derived
// image of its own, and an entry's image is the reference the catalog build
// pushes it to (repoCtx.catalogImage's rule, written once below).
func projectJobImage(lc *localcfg.Config) (string, error) {
	image, _, err := projectJobSelection(lc)
	return image, err
}

// projectJobSelection is projectJobImage with the catalog entry the selection
// chose beside it: empty when the job runs the base image.
func projectJobSelection(lc *localcfg.Config) (image, entry string, err error) {
	host, err := RegistryHost(lc)
	if err != nil {
		return "", "", err
	}
	base := lc.BaseImage(config.BaseKind)
	sel, err := catalog.JobImage(catalog.ImageRequest{Catalog: lc.ImageCatalog, Backend: catalog.Backend(lc.Backend())})
	if err != nil {
		return "", "", userErr("the project's image for its shared jobs: %v", err)
	}
	if sel.Source == catalog.SourceCatalog {
		entry = sel.Entry.Name
	}
	return sel.Image(catalog.Images{
		Base:    base,
		Repo:    base,
		Catalog: func(e config.Entry) string { return catalogEntryImage(host, gcp.SharedRegistryRepoID(), e) },
	}), entry, nil
}

// ProjectJobImage is projectJobImage for a caller outside this package: the
// one fact the retirement of a repository's whole root asks of S10 (D2305,
// M2's structural precondition). A project whose image does not resolve has no
// shared job a repository could run on, so the retirement would take away the
// only job the repository has -- which is the whole reason the precondition is
// asked of this resolver and of no copy of it.
func ProjectJobImage(lc *localcfg.Config) (string, error) { return projectJobImage(lc) }

// catalogEntryImage is where a catalog entry's image is (D1152): a prebuilt
// entry's own reference, and otherwise the installation's one shared registry,
// one image per entry, named catalog-<entry> with the moving :latest tag a job
// spec names. It is repoCtx.catalogImage's rule and the same function, so that
// the reference a repository's job runs and the reference a shared job runs
// cannot come apart.
func catalogEntryImage(registryHost, sharedRegistry string, e config.Entry) string {
	if e.Source.Kind == config.SourceImage {
		return e.Source.Image
	}
	return registryHost + "/" + sharedRegistry + "/" + catalogImagePrefix + e.Name + ":latest"
}

// CredentialsServiceServesProfile is that same answer for a reader outside the
// deployer, and there is exactly one: the launcher, which judges a launch on a
// shared project job with the answer its drop was taken on
// (internal/cli's credentialsServiceLaunchEnv, B5.7). The drop is the
// profile's — a shared job is ONE job for every repository a profile serves,
// so one switched repository takes the model mounts off every repository's
// runs on it — and the address each of those runs is handed has to be the
// profile's for the same reason: judged per repository, a repository of a
// served profile whose own record says off (or whose document the launching
// machine cannot read at all) would be handed no address and would have no
// mount to fall back on either, and its run would die at its first model call
// (G17, D143). So this is the deployer's function, exported, and never a
// second spelling of it: the two answers are one answer, and a profile the
// switch holds off keeps every mount and every accessor on both sides (G9,
// D147).
//
// The launcher asks it of the same two facts the deployer does — the config's
// per-repository records and the profile's own definition — and of no third
// one: a launch on a shared job is judged by the profile even where this
// machine cannot read the repository's document at all, which is a state the
// per-repository path does need a document for. What it does beside this answer
// is not a second one: the installation's URL has to be there to hand anything
// at all, and a run whose auth the service does not serve is told nothing
// whatever the profile says, because it reads none of the service's credentials
// and the address would move its git traffic onto a mint it does not need.
func CredentialsServiceServesProfile(lc *localcfg.Config, pr config.JobProfile) bool {
	if lc == nil || lc.CredentialsService == nil {
		return false
	}
	for _, key := range slices.Sorted(maps.Keys(lc.Repos)) {
		entry := lc.Repos[key]
		if entry.Provider != pr.Provider {
			continue
		}
		if _, err := projectpolicy.Canonical(entry.Provider, key); err != nil {
			continue
		}
		return true
	}
	return false
}

// projectJobAddress is the address of a job of the installation root whose
// module protects it from deletion: a project job's Cloud Run job
// (roots/installation/main.tf calls modules/project as "project", one instance
// per job name, and as "project_review" for the review-only variants of CSR7 —
// the same module over the same axis, so its job is the same resource under
// the second instance's address and is refused the same way), and a job of the
// job model (module.profile_job, one instance per (profile, catalog entry),
// J2b), whose module hard-codes the same protection.
var projectJobAddress = regexp.MustCompile(`^module\.(?:project(?:_review)?|profile_job)\["[^"]+"\]\.google_cloud_run_v2_job\.this$`)

// RefuseProjectJobDeletes refuses a plan that deletes or replaces a job of one
// of those modules, whatever --allow-delete names, and a review-only variant
// with it: the variant is the same module instance under the same axis, it is
// protected from deletion the same way, and a plan that removes the coding job
// of a triple removes its variant too (the variant is derived from the coding
// set, so the profile that disappears takes both).
//
// It is the backstop of the retirement and not the rule it used to be: the
// module protects its job from deletion and, unlike the workflow module
// (modules/workflow/job.tf's allow_job_delete), has no switch to lift it, so a
// job the configuration no longer declares is retired BEFORE the plan is made
// (internal/cli/update_retire_jobs.go: the instance's addresses out of the
// state, the job through the Cloud Run API). What reaches this function is
// therefore a plan deleting a job THIS run did not retire: an init, a
// --plan-only, a state removal that failed, or an instance whose key the
// document still declares and no removal covered. An apply let through would
// destroy the launchers' grants on the job and then fail on the deletion
// protection, leaving the job unlaunchable.
func RefuseProjectJobDeletes(p *tf.Plan) error {
	if p == nil {
		return nil
	}
	var refused []string
	for _, rc := range p.ResourceChanges {
		if projectJobAddress.MatchString(rc.Address) && slices.Contains(rc.Change.Actions, "delete") {
			refused = append(refused, fmt.Sprintf("%s (%s)", rc.Address, strings.Join(rc.Change.Actions, ", ")))
		}
	}
	if len(refused) == 0 {
		return nil
	}
	return userErr("the plan would delete or replace %d job(s) this run did not retire. Nothing was applied; run `fugaro update`, which retires a job the configuration no longer declares — a profile, provider and account for a shared job, a profile and catalog entry for a profile job:\n  %s",
		len(refused), strings.Join(refused, "\n  "))
}
