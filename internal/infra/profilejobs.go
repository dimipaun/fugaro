package infra

import (
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// ProfileJob is one profile job: one entry of the installation root's
// profile_jobs, keyed by its Cloud Run job name (design docs/job-model/spec.md
// items 2 and 5; plan task J2b). The tagged fields are the Terraform module's
// object type, exactly.
//
// It is the whole of what a job of the job model is, and each absent field is
// a decision rather than an omission (spec items 2, 5 and 6): no repository
// and no workflow — the run identity carries both — no forge and no account,
// which are the run's claims, no service account of its own (the one profile
// job account is the root's, and the module is handed it), no secret_env and
// no bucket condition, because a run holds nothing and opens what it needs on
// the storage token it claims, and no timeout of its own: the job's task
// timeout is Cloud Run's maximum, and the launcher writes the run's own
// timeout on the execution (F1, F13, F25).
type ProfileJob struct {
	Profile string `json:"profile"`
	// Entry is the catalog entry this job's image is, and the second half of
	// its name (F13). It is always set: every profile job carries the entry it
	// runs, the catalog's default one included.
	Entry string `json:"entry"`
	Job   string `json:"job"`
	Image string `json:"image"`
	CPU   string `json:"cpu"`
	// Memory is the profile's memory, as Cloud Run spells it ("8Gi").
	Memory string `json:"memory"`
	// TaskTimeoutS is Cloud Run's maximum task timeout (gcp.MaxTaskTimeout),
	// the longest a job may be given: the run's own timeout is written on the
	// execution at launch, and it is always shorter than this, so the job's
	// value never bounds a run — it is there because Cloud Run requires one,
	// and the maximum is the value that decides nothing.
	TaskTimeoutS int               `json:"task_timeout_s"`
	Env          map[string]string `json:"env"`
}

// ProfileJobs is the installation's profile jobs, by job name: one job per
// (profile the local config declares) × (catalog entry the project's
// repo_images and workflow_images maps name, plus the entry the catalog marks
// default), which is the set the policy's profile names and the entry set
// multiply to (projectpolicy.ProfileJobEntries, the one function the runner
// places a run with, J1).
//
// The profiles are the local config's, sorted, exactly as the per-account jobs
// are composed from them, and they are filtered by nothing: a profile a shared
// project job does not serve still has its profile job, because a profile job
// serves every repository its profile admits whatever the provider — a run's
// forge and repository are claims the launcher makes, not a property of the
// job (F25) — and a profile whose per-account job is carried has its profile
// job all the same, because a profile job carries no App ID and nothing else a
// carry exists to preserve.
//
// An installation that declares no profile gets no job at all: the map is nil,
// the tfvars key is left out and the root creates nothing, so the plan of an
// installation the job model has not reached is unchanged.
//
// bucket and vertex are the installation's, computed by Installation, so the
// environment is the one the rest of the installation is built with. Nothing
// here reads a repository, and nothing here reads a secret: the set is a
// function of the profiles, the maps and the catalog.
//
// published is the project's published policy node, which the caller reads and
// hands in (F13): internal/infra holds no client that could read it, exactly as
// it holds none for a repository's spec (Inputs.Policy). The effective catalog
// and repo_images are then this machine's when it states them and the node's
// otherwise, which is the answer the launcher and the runner resolve a launch
// against (workflow_images is the two merged, as a publish merges them), so the
// deployer and the launcher name one job set and neither
// retires the other's jobs. nil is a caller that read no node (--print-vars, or
// a read that failed): the installation's own config is then the whole of what
// this run knows.
func ProfileJobs(lc *localcfg.Config, published *projectpolicy.Policy, bucket string, vertex bool) (map[string]ProfileJob, error) {
	if lc == nil || len(lc.JobShapes) == 0 {
		return nil, nil
	}
	// The entry set is the runner's own function, asked of the effective
	// catalog and the local config's maps: the default entry is in the set
	// whether the maps name it or not, and every repo_images and
	// workflow_images entry is beside it (F12, F13). A name the deployer
	// computed and the runner did not (or the other way round) would be a job
	// nobody places, or a placement onto a job that was never deployed.
	// A publish merges this map with the node's, so another machine's entry
	// keeps its job.
	repoImages := projectpolicy.RepoImages(lc.RepoImages)
	if published != nil && (lc.RepoImages == nil || len(lc.RepoImages) > 0) {
		repoImages = maps.Clone(published.RepoImages)
		if repoImages == nil {
			repoImages = projectpolicy.RepoImages{}
		}
		maps.Copy(repoImages, lc.RepoImages)
	}
	var workflowImages projectpolicy.WorkflowImages
	if published != nil {
		workflowImages = published.WorkflowImages
	}
	entries := (&projectpolicy.Policy{
		ImageCatalog:   lc.ImageCatalogEffective(publishedCatalog(published)),
		RepoImages:     repoImages,
		WorkflowImages: lc.WorkflowImagesEffective(workflowImages),
	}).ProfileJobEntries()
	images, err := profileJobImages(lc, published, entries)
	if err != nil {
		return nil, err
	}
	// One environment for every job of the installation: projectJobEnv is a
	// function of the installation alone — no profile, provider or account
	// enters it — and no job changes the map it is handed.
	base := projectJobEnv(lc, bucket, vertex)
	names := slices.Sorted(maps.Keys(lc.JobShapes))
	out := make(map[string]ProfileJob, len(names)*len(entries))
	for _, profile := range names {
		pr := lc.JobShapes[profile]
		for _, entry := range entries {
			job := gcp.ProfileJobName(profile, entry)
			// The stamp is the entry whose image the job runs, under both names
			// for one release (D4067); each job owns its map.
			env := maps.Clone(base)
			env[ImageNameEnv] = images[entry].entry
			env[LegacyImageEntryEnv] = images[entry].entry
			// addProfileJob rather than an assignment: two (profile, entry)
			// pairs whose names derive to the same Cloud Run name would
			// otherwise deploy one job of the two, silently — the plan would
			// carry one instance and the runner would place runs of both pairs
			// on it.
			if err := addProfileJob(out, ProfileJob{
				Profile:      profile,
				Entry:        entry,
				Job:          job,
				Image:        images[entry].image,
				CPU:          strconv.Itoa(pr.CPU),
				Memory:       pr.Memory,
				TaskTimeoutS: int(gcp.MaxTaskTimeout / time.Second),
				Env:          env,
			}); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// addProfileJob adds j to the job set, refusing a name two (profile, entry)
// pairs derive (addProjectJob's rule, over this set's axis): the name is what
// the runner matches and the launcher targets, so a collision would deploy one
// pair's job and place the other pair's runs on it — a run of a repository
// whose catalog entry is another one's gets the wrong toolchain, and nothing
// downstream says so.
func addProfileJob(out map[string]ProfileJob, j ProfileJob) error {
	if o, dup := out[j.Job]; dup {
		return userErr("job_shapes.%s: the job-shape job of the catalog entry %q derives the job name %s, and the job of the entry %q already holds it: two jobs must never share a name. Rename one catalog entry and run fugaro update again",
			j.Profile, j.Entry, j.Job, o.Entry)
	}
	out[j.Job] = j
	return nil
}

// profileJobImages is the image of every entry of the set, by entry name,
// with the entry each runs.
//
// An entry the project's effective catalog holds runs its own reference
// (catalogEntryImage, the same function a repository's job and a per-account
// job resolve an entry through, so the reference of one entry cannot come
// apart from the reference another job of the project runs it as). Every other
// name — the default entry of a project that marks no catalog entry, and an
// entry the mapping names before its catalog entry exists — is
// projectJobImage: the project's own answer for a job that names no entry,
// which is the catalog's default entry and the installation's base image when
// the project states neither.
//
// Only an entry that names a prebuilt image runs its own reference. One built
// from a source has no :latest until its build lands, the update's migration
// builds it best-effort, and a job naming a missing image is refused by Cloud
// Run: such an entry runs projectJobImage until the switch (J4) requires its
// build.
//
// Nothing is refused for an entry the catalog does not hold: the mapping is
// inert until the switch (J4), which is the release that requires every mapped
// entry's image to be built, and a refusal here would stop an installation
// that converges today.
// profileJobImage is one entry's image and the catalog entry that image is,
// empty only for the base image.
type profileJobImage struct{ image, entry string }

func profileJobImages(lc *localcfg.Config, published *projectpolicy.Policy, entries []string) (map[string]profileJobImage, error) {
	cat := lc.ImageCatalogEffective(publishedCatalog(published))
	eff := *lc
	eff.ImageCatalog = cat
	out := make(map[string]profileJobImage, len(entries))
	for _, entry := range entries {
		e, ok := catalogEntryNamed(cat, entry)
		if !ok {
			// Another machine's entry, mapped on the node.
			e, ok = catalogEntryNamed(publishedCatalog(published), entry)
		}
		if !ok || e.Source.Kind != config.SourceImage {
			image, chosen, err := projectJobSelection(&eff)
			if err != nil {
				return nil, err
			}
			out[entry] = profileJobImage{image, chosen}
			continue
		}
		host, err := RegistryHost(lc)
		if err != nil {
			return nil, err
		}
		out[entry] = profileJobImage{catalogEntryImage(host, gcp.SharedRegistryRepoID(), e), e.Name}
	}
	return out, nil
}

func publishedCatalog(p *projectpolicy.Policy) *config.Catalog {
	if p == nil {
		return nil
	}
	return p.ImageCatalog
}

// catalogEntryNamed is the catalog's entry with this name, and whether it has
// one. It is internal/catalog's own lookup, spelled here because that one is
// unexported and the deployer asks a question the resolver's interface does
// not: which reference the entry NAME stands for, whatever a workflow's tags
// or the catalog's default would choose.
func catalogEntryNamed(c *config.Catalog, name string) (config.Entry, bool) {
	if c == nil {
		return config.Entry{}, false
	}
	for _, e := range c.Entries {
		if e.Name == name {
			return e, true
		}
	}
	return config.Entry{}, false
}
