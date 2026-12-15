package infra

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// profileJobsProfilesLCBlock is the two profiles the profile-job tests are
// built with: one of the size a shared job is usually given and one heavier,
// so a job's cpu and memory are told apart from another's.
const profileJobsProfilesLCBlock = `profiles:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h }
  heavy: { provider: github, cpu: 8, memory: 32Gi, timeout_class: 24h }
`

// profileJobsMappingLCBlock is the project layer's workflow-to-image mapping
// (IM7, F29): the second entry the profile jobs exist for, beside the
// catalog's default one. Its key is a repository and a workflow of the
// project, its value a catalog entry's name.
const profileJobsMappingLCBlock = `workflow_images:
  github/acme/webapp/web: fast
`

// profileJobsCatalogLCBlock is the catalog the tests are built with: both
// entries prebuilt (references this installation builds nothing from), so a
// job of each is told apart by the reference its own entry carries.
const profileJobsCatalogLCBlock = `image_catalog:
  entries:
    - name: base
      default: true
      source: { kind: image, image: ghcr.io/dimipaun/aurora-base:1.0 }
    - name: fast
      source: { kind: image, image: ghcr.io/dimipaun/aurora-fast:2.0 }
`

// profileJobEntryImages is what each entry's reference is, from the catalog
// above: a job's image is the one its own entry names.
var profileJobEntryImages = map[string]string{
	"base": "ghcr.io/dimipaun/aurora-base:1.0",
	"fast": "ghcr.io/dimipaun/aurora-fast:2.0",
}

// profileJobConfig is the config the tests below parse: the repository the
// App-bearing configs record, the two profiles, the mapping and the catalog.
func profileJobConfig(t *testing.T) string {
	t.Helper()
	return m4LocalConfig + projectJobRepoLC + m5Additions +
		profileJobsProfilesLCBlock + profileJobsMappingLCBlock + profileJobsCatalogLCBlock
}

// TestOneJobPerProfileEntry: the installer deploys one job per (profile the
// config declares) × (catalog entry the project's mapping names, plus the
// catalog's default entry), on the job model's own shape — and the name, the
// entry set and the environment are the ones the runner and the launcher
// compute, so a name one side builds and the other does not cannot exist.
//
// What the job is NOT is half of the claim, and each absence is a decision the
// spec states: no secret mount and no forge environment (items 2 and 5: a run
// holds nothing, and its credentials come from the identity it claims), no
// service account of its own (the one profile-job account is the root's), no
// bucket condition, and no task timeout that could bound a run — the job's is
// Cloud Run's maximum, and the run's own is written on the execution at launch
// (item 6).
func TestOneJobPerProfileEntry(t *testing.T) {
	lc := parseLC(t, profileJobConfig(t))
	jobs, err := ProfileJobs(lc, nil, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}

	// The entry set is the one function the runner places a run with: the
	// deployer may not hold a second answer to which entries exist.
	entries := (&projectpolicy.Policy{
		WorkflowImages: projectpolicy.WorkflowImages(lc.WorkflowImages),
	}).ProfileJobEntries()
	if want := []string{config.DefaultCatalogEntry, "fast"}; !slices.Equal(entries, want) {
		t.Fatalf("the entry set is %q, want %q: the mapping's entry beside the catalog's default", entries, want)
	}
	profiles := slices.Sorted(maps.Keys(lc.Profiles))
	if len(jobs) != len(profiles)*len(entries) {
		t.Fatalf("%d jobs, want one per (profile, entry): %d × %d = %d",
			len(jobs), len(profiles), len(entries), len(profiles)*len(entries))
	}

	env := projectJobEnv(lc, "fugaro-runs-proj-1234", false)
	for _, profile := range profiles {
		pr := lc.Profiles[profile]
		for _, entry := range entries {
			name := gcp.ProfileJobName(profile, entry)
			job, ok := jobs[name]
			if !ok {
				t.Errorf("no job named %s (gcp.ProfileJobName for (%s, %s)); the set is %v", name, profile, entry, slices.Sorted(maps.Keys(jobs)))
				continue
			}
			if job.Profile != profile || job.Entry != entry || job.Job != name {
				t.Errorf("%s is %+v; want the profile, the entry and the name it is keyed by", name, job)
			}
			if want := profileJobEntryImages[entry]; job.Image != want {
				t.Errorf("%s runs %q, want %q: the reference its own catalog entry carries", name, job.Image, want)
			}
			if job.CPU != strconv.Itoa(pr.CPU) || job.Memory != pr.Memory {
				t.Errorf("%s is %s/%s, want the profile's own %d/%s: a job is its profile's size",
					name, job.CPU, job.Memory, pr.CPU, pr.Memory)
			}
			if want := int(gcp.MaxTaskTimeout / time.Second); job.TaskTimeoutS != want {
				t.Errorf("%s has a task timeout of %ds, want Cloud Run's maximum, %ds: the run's own timeout is written on the execution at launch, so the job's must decide nothing",
					name, job.TaskTimeoutS, want)
			}
			// The environment is the installation's own and nothing else: no
			// GitHub App ID (a profile job carries no forge), no credentials
			// service address in the definition (the launch's environment adds it,
			// with the run's identity), no redaction list for mounts it does not have,
			// and no FUGARO_CREDENTIALS_SERVED — a run in a profile job is
			// served by the name it is in, not by a variable (J1).
			// plus the stamp of the entry whose image it runs (A1).
			want := maps.Clone(env)
			want[ImageNameEnv], want[LegacyImageEntryEnv] = entry, entry
			if !reflect.DeepEqual(job.Env, want) {
				t.Errorf("%s carries %v, want the installation's own environment and its stamp: %v", name, job.Env, want)
			}
		}
	}
}

// TestProfileJobEntriesWithNoCatalog: a project that publishes no catalog has
// no entry to look a mapping's name up in, and nothing is refused for it: the
// default entry's job runs the project's own image (the installation's base
// image, which is what a job that names no entry runs today), and a mapped
// entry's job runs the same one — the mapping is inert until the release that
// requires every mapped entry's image to be built (J4).
func TestProfileJobEntriesWithNoCatalog(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+
		profileJobsProfilesLCBlock+profileJobsMappingLCBlock)
	jobs, err := ProfileJobs(lc, nil, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 4 {
		t.Fatalf("%d jobs: %v", len(jobs), slices.Sorted(maps.Keys(jobs)))
	}
	base := lc.BaseImage(config.BaseKind)
	for _, job := range jobs {
		if job.Image != base {
			t.Errorf("%s runs %q, want the installation's base image %q", job.Job, job.Image, base)
		}
	}
}

// TestProfileJobOfAnUnbuiltEntryRunsTheProjectImage: an entry built from a
// source has no :latest until its build lands, and the update's migration
// builds it best-effort, so its job must not name that image before the switch
// (J4): Cloud Run refuses a job whose image is missing, and `fugaro update`
// would fail on an installation whose build was skipped.
func TestProfileJobOfAnUnbuiltEntryRunsTheProjectImage(t *testing.T) {
	catalog := `image_catalog:
  entries:
    - name: base
      default: true
      source: { kind: image, image: ghcr.io/dimipaun/aurora-base:1.0 }
    - name: fast
      source: { kind: dockerfile, repo: acme/app, path: .fugaro/fast.Dockerfile }
`
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+
		profileJobsProfilesLCBlock+profileJobsMappingLCBlock+catalog)
	jobs, err := ProfileJobs(lc, nil, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	want := profileJobEntryImages["base"]
	for _, job := range jobs {
		if job.Image != want {
			t.Errorf("%s (entry %s) runs %q, want the project image %q", job.Job, job.Entry, job.Image, want)
		}
	}
}

// TestProfileJobsNeedAProfile: an installation whose local config declares no
// profile gets no profile job at all — the map is nil, the tfvars key is
// absent and the root creates nothing, so the plan of an installation the job
// model has not reached is unchanged. An entry alone is not a job: the entry
// axis is multiplied by the profiles.
func TestProfileJobsNeedAProfile(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+m5Additions+profileJobsMappingLCBlock+profileJobsCatalogLCBlock)
	jobs, err := ProfileJobs(lc, nil, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("a config with no profile composed %v", slices.Sorted(maps.Keys(jobs)))
	}
	if jobs != nil {
		t.Error("the set is an empty map rather than nil: the tfvars key would then be written")
	}
}

// TestOldProjectJobsUnchanged: release N deploys the job model's jobs BESIDE
// the per-account ones and changes nothing about them. The old sets are
// composed by the old functions, the two sets share no name, and every field a
// per-account job is deployed with is still there.
//
// The mapping is what the entry axis is built from, so a config that adds one
// is the change that could move the old sets: this composes the same config
// with and without it and holds every per-account job equal.
func TestOldProjectJobsUnchanged(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	withMapping := parseLC(t, profileJobConfig(t))
	withoutMapping := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+
		profileJobsProfilesLCBlock+profileJobsCatalogLCBlock)

	coding, err := ProjectJobs(withMapping, bucket, false)
	if err != nil {
		t.Fatal(err)
	}
	review, err := ProjectReviewJobs(withMapping, bucket, false)
	if err != nil {
		t.Fatal(err)
	}
	bareCoding, err := ProjectJobs(withoutMapping, bucket, false)
	if err != nil {
		t.Fatal(err)
	}
	bareReview, err := ProjectReviewJobs(withoutMapping, bucket, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(coding, bareCoding) {
		t.Errorf("the project jobs moved with the workflow mapping:\n%+v\nwant\n%+v", coding, bareCoding)
	}
	if !reflect.DeepEqual(review, bareReview) {
		t.Errorf("the review variants moved with the workflow mapping:\n%+v\nwant\n%+v", review, bareReview)
	}
	if len(coding) == 0 || len(review) == 0 {
		t.Fatalf("the fixture deploys no per-account job (%d coding, %d review): this test would assert nothing", len(coding), len(review))
	}

	// And the spec the installation root is planned from composes none of
	// them (J5d-b15), only the profile jobs.
	s, err := Installation(withMapping, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.ProjectJobs) != 0 || len(s.ProjectReviewJobs) != 0 {
		t.Errorf("the installation composes per-account jobs: %+v, %+v", s.ProjectJobs, s.ProjectReviewJobs)
	}
	if len(s.ProfileJobs) == 0 {
		t.Fatal("the installation carries no profile job: the profiles and the mapping are what J2b deploys")
	}
	for name, job := range s.ProfileJobs {
		if other, clash := s.ProjectJobs[name]; clash {
			t.Errorf("%s is both a project job (%s/%s) and the profile job of (%s, %s)",
				name, other.Profile, other.Account, job.Profile, job.Entry)
		}
		if _, clash := s.ProjectReviewJobs[name]; clash {
			t.Errorf("%s is both a review variant and the profile job of (%s, %s)", name, job.Profile, job.Entry)
		}
		if !strings.HasPrefix(name, "fugaro-p-") {
			t.Errorf("%s is not a profile job name: they all start with \"fugaro-p-\" (gcp.ProfileJobName)", name)
		}
	}
	// A per-account job keeps every field the release behind deploys it with:
	// a profile job is a job BESIDE it and never a rewording of it.
	for name, job := range s.ProjectJobs {
		if job.SecretEnv == nil || job.ServiceAccount.AccountID == "" || job.BucketCondition.Expression == "" || job.Provider == "" {
			t.Errorf("the project job %s lost a field release N deploys it with: %+v", name, job)
		}
	}
}

// profileJobStateDoc is an installation root's state (issue #3686's shape,
// J2b's second family): one instance of modules/profilejob per job name given,
// each holding the job alone — a profile job owns no service account and no
// grant of its own, it runs on the one account the root creates — with the
// name, the region, the labels and the deletion_protection the module writes.
func profileJobStateDoc(names ...string) string {
	var res []string
	var mods []string
	for _, name := range names {
		mods = append(mods, `"module.profile_job[\"`+name+`\"]"`)
		res = append(res, `{"address": "module.profile_job[\"`+name+`\"].google_cloud_run_v2_job.this", "mode": "managed", "type": "google_cloud_run_v2_job", "name": "this",
       "values": {"name": "`+name+`", "location": "us-east5", "deletion_protection": true,
                  "labels": {"fugaro": "managed", "fugaro_profile": "standard", "fugaro_entry": "base"}}}`)
	}
	var children []string
	for i, mod := range mods {
		children = append(children, `{"address": `+mod+`, "resources": [`+res[i]+`]}`)
	}
	return `{"format_version": "1.0", "values": {"root_module": {"child_modules": [` + strings.Join(children, ",") + `]}}}`
}

// profileJobsStateOf reads that state.
func profileJobsStateOf(t *testing.T, names ...string) *tf.State {
	t.Helper()
	var st tf.State
	if err := json.Unmarshal([]byte(profileJobStateDoc(names...)), &st); err != nil {
		t.Fatal(err)
	}
	return &st
}

// TestProfileJobRetirementsNameThePairTheDocumentDropped: the retirement walks
// the job model's own axis too (J2b). A profile job is one instance of
// modules/profilejob per (profile, catalog entry), its module hard-codes the
// same deletion_protection a project job's does, and a pair the configuration
// stops declaring — a profile removed from the local config, an entry dropped
// from the project layer's mapping — is the same plan: an apply that would
// destroy what the instance owned and then fail on the protection. So the
// instance the document dropped is a retirement, with the words that say which
// pair it was, and the one the document still declares is not.
func TestProfileJobRetirementsNameThePairTheDocumentDropped(t *testing.T) {
	gone := gcp.ProfileJobName("legacy", "base")
	kept := gcp.ProfileJobName("standard", "base")
	vars := []byte(`{"profile_jobs": {` + quote(kept) + `: {"profile": "standard", "entry": "base", "job": ` + quote(kept) + `}}}`)

	rets, err := ProjectJobRetirements(vars, profileJobsStateOf(t, gone, kept))
	if err != nil {
		t.Fatal(err)
	}
	want := `module.profile_job[` + quote(gone) + `].google_cloud_run_v2_job.this`
	if len(rets) != 1 || rets[0].Address != want {
		t.Fatalf("the retirement names %+v; want the one instance the document dropped, %s", rets, want)
	}
	if rets[0].Kind != ProfileJobRetiredKind || rets[0].Cause != ProfileJobRetiredCause {
		t.Errorf("the retirement is %+v; want it named a %s for the reason %q", rets[0], ProfileJobRetiredKind, ProfileJobRetiredCause)
	}
	if !ProfileJobAddress(rets[0].Address) {
		t.Errorf("%s is not read as a profile job's address", rets[0].Address)
	}
	if !slices.Equal(ProjectJobInstanceNames(rets), []string{gone}) {
		t.Errorf("the instances are %v; want the dropped pair's name alone", ProjectJobInstanceNames(rets))
	}
	if n := ProjectJobInstanceNames(rets, ProjectJobAxis); len(n) != 0 {
		t.Errorf("the project axis of the retirement is %v; want none: the axes are kept apart", n)
	}
	if !slices.Contains(ProjectJobInstanceNames(rets, ProfileJobAxis), gone) {
		t.Errorf("the profile axis of the retirement does not name %s: %v", gone, ProjectJobInstanceNames(rets, ProfileJobAxis))
	}

	// The axes are kept apart in the other direction too: a name the project
	// axis declares is not a profile job of that name, and the instance the
	// document dropped stays a retirement.
	shared := []byte(`{"project_jobs": {` + quote(gone) + `: {"profile": "legacy", "provider": "github", "account": "", "job": ` + quote(gone) + `}}}`)
	rets, err = ProjectJobRetirements(shared, profileJobsStateOf(t, gone))
	if err != nil {
		t.Fatal(err)
	}
	if len(rets) != 1 || !ProfileJobAddress(rets[0].Address) {
		t.Errorf("the retirement is %+v; want the profile instance alone: project_jobs says nothing about it", rets)
	}
	// And nothing is a retirement when the document declares the pair.
	declared := []byte(`{"profile_jobs": {` + quote(gone) + `: {"profile": "legacy", "entry": "base", "job": ` + quote(gone) + `}}}`)
	if rets, err = ProjectJobRetirements(declared, profileJobsStateOf(t, gone)); err != nil || len(rets) != 0 {
		t.Errorf("the retirement is %+v (err %v); want none for a pair the document declares", rets, err)
	}
}

// TestProfileJobsCarryTheEntryStamp: a job whose image the catalog chose
// carries that entry's name under both stamp names, the same value for one
// release (D4067).
//
// Mutation (run, restore): drop the two stamp assignments in ProfileJobs, and
// this fails.
func TestProfileJobsCarryTheEntryStamp(t *testing.T) {
	jobs, err := ProfileJobs(parseLC(t, profileJobConfig(t)), nil, "fugaro-runs-proj-1234", false)
	if err != nil || len(jobs) == 0 {
		t.Fatalf("jobs %d, err %v", len(jobs), err)
	}
	for _, j := range jobs {
		if j.Env[ImageNameEnv] != j.Entry || j.Env[LegacyImageEntryEnv] != j.Entry {
			t.Errorf("%s stamps %q and %q, want both %q", j.Job, j.Env[ImageNameEnv], j.Env[LegacyImageEntryEnv], j.Entry)
		}
	}
}

// TestProfileJobFallbackStampsTheDefaultEntry: an entry the mapping names that
// the catalog lacks, or builds from a source, runs the default entry's image,
// so its stamp is the default's name and not its own.
//
// Mutation (run, restore): stamp the job's own entry instead of the selection's
// in ProfileJobs; the "fast" job then claims an image it does not run.
func TestProfileJobFallbackStampsTheDefaultEntry(t *testing.T) {
	const local = m4LocalConfig + projectJobRepoLC + m5Additions + profileJobsProfilesLCBlock + profileJobsMappingLCBlock
	for name, extra := range map[string]string{
		"missing": profileJobsTeamDefaultCatalog,
		"source-built": "image_catalog:\n  entries:\n    - name: team\n      default: true\n      source: { kind: image, image: ghcr.io/dimipaun/aurora-team:2.0 }\n" +
			"    - name: fast\n      source: { kind: inline, inline: \"FROM scratch\\n\" }\n",
	} {
		t.Run(name, func(t *testing.T) {
			jobs, err := ProfileJobs(parseLC(t, local+extra), nil, "fugaro-runs-proj-1234", false)
			if err != nil {
				t.Fatal(err)
			}
			j := jobs[gcp.ProfileJobName("standard", "fast")]
			if j.Job == "" {
				t.Fatalf("no fast job in %v", slices.Sorted(maps.Keys(jobs)))
			}
			if j.Image != "ghcr.io/dimipaun/aurora-team:2.0" || j.Env[ImageNameEnv] != "team" || j.Env[LegacyImageEntryEnv] != "team" {
				t.Errorf("fast runs %q stamped %q/%q, want the default's image and the name team", j.Image, j.Env[ImageNameEnv], j.Env[LegacyImageEntryEnv])
			}
		})
	}
}

// TestProfileJobOnTheBaseImageCarriesNoStamp: with no catalog the job runs the
// base image, which no entry chose: both names are present and empty, as
// spec.go writes them, so an image's own ENV cannot stand in.
//
// Mutation (run, restore): stamp the job's entry name unconditionally; the
// base job then claims the entry "base" and this fails.
func TestProfileJobOnTheBaseImageCarriesNoStamp(t *testing.T) {
	jobs, err := ProfileJobs(parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+profileJobsProfilesLCBlock), nil, "fugaro-runs-proj-1234", false)
	if err != nil || len(jobs) == 0 {
		t.Fatalf("jobs %d, err %v", len(jobs), err)
	}
	for _, j := range jobs {
		for _, k := range []string{ImageNameEnv, LegacyImageEntryEnv} {
			if v, ok := j.Env[k]; !ok || v != "" {
				t.Errorf("%s: %s = %q (present %v), want present and empty", j.Job, k, v, ok)
			}
		}
	}
}

// TestProfileJobsShareNoEnvMap: each job owns its map, so a later write to one
// job's env reaches no other.
//
// Mutation (run, restore): assign the shared base map to Env without
// maps.Clone; the stamps overwrite each other and the write below shows in all.
func TestProfileJobsShareNoEnvMap(t *testing.T) {
	jobs, err := ProfileJobs(parseLC(t, profileJobConfig(t)), nil, "fugaro-runs-proj-1234", false)
	if err != nil || len(jobs) < 2 {
		t.Fatalf("jobs %d, err %v", len(jobs), err)
	}
	names := slices.Sorted(maps.Keys(jobs))
	jobs[names[0]].Env["PROBE"] = "x"
	for _, n := range names[1:] {
		if _, ok := jobs[n].Env["PROBE"]; ok {
			t.Errorf("%s shares %s's env map", n, names[0])
		}
	}
}
