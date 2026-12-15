package infra

import (
	"maps"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
)

// profileJobsTeamDefaultCatalog is a catalog whose marked default is the team
// entry, with `base` a plain entry beside it: the shape #5530's project has, and
// the one T5's entry set has to answer for. Both are prebuilt, so a job is told
// apart by the reference its own entry carries.
const profileJobsTeamDefaultCatalog = `image_catalog:
  entries:
    - name: base
      source: { kind: image, image: ghcr.io/dimipaun/aurora-base:1.0 }
    - name: team
      default: true
      source: { kind: image, image: ghcr.io/dimipaun/aurora-team:2.0 }
`

// TestProfileJobsBuildFromTheEffectiveCatalog: the deployer builds the entry set
// from the effective catalog (F13) — this machine's when it states one, the
// published node's otherwise — so a catalog whose marked default is the team
// entry deploys one job per profile for `team`, running the team entry's own
// image, and no `base` job beside it. On the release behind the deployer read
// only the workflow mapping, so the base job was the one it built, and it ran
// the marked default's image under the base name (F12): the entry and the image
// disagreed.
//
// The two rows are the two halves of the keep rule, and the second is the gap
// F13 is about: a config that states no catalog at all is not a project with
// none — the node may carry one, the launcher resolves a launch against it, and
// a deployer that read only the file would deploy the `base` job while every
// launch lands on `team`'s, and would then retire the job it did not declare.
//
// Mutation (run, restore): read the config's own catalog (`lc.ImageCatalog`)
// instead of the effective one, as main does — the second row builds a `base`
// job and fails.
func TestProfileJobsBuildFromTheEffectiveCatalog(t *testing.T) {
	const local = m4LocalConfig + projectJobRepoLC + m5Additions + profileJobsProfilesLCBlock
	// The node's catalog, decoded by the same parser the file's goes through,
	// so the two rows are one spelling of one catalog.
	published := parseLC(t, local+profileJobsTeamDefaultCatalog).ImageCatalog
	if published == nil {
		t.Fatal("the fixture no longer states the team-default catalog")
	}
	for _, tc := range []struct {
		name      string
		lc        string
		published *config.Catalog
	}{
		{"the config states the catalog", local + profileJobsTeamDefaultCatalog, nil},
		{"the config states none and the node does", local, published},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := parseLC(t, tc.lc)
			jobs, err := ProfileJobs(lc, tc.published, "fugaro-runs-proj-1234", false)
			if err != nil {
				t.Fatal(err)
			}
			profiles := slices.Sorted(maps.Keys(lc.Profiles))
			if len(jobs) != len(profiles) {
				t.Fatalf("%d jobs, want one per profile for the catalog's marked default: %v", len(jobs), slices.Sorted(maps.Keys(jobs)))
			}
			for _, profile := range profiles {
				job, ok := jobs[gcp.ProfileJobName(profile, "team")]
				if !ok {
					t.Fatalf("no job for (%s, team): the catalog marks team default, so its job is the one the project deploys; the set is %v", profile, slices.Sorted(maps.Keys(jobs)))
				}
				if job.Entry != "team" || job.Image != "ghcr.io/dimipaun/aurora-team:2.0" {
					t.Errorf("the job of (%s, team) is entry %q on %q, want the marked default and its own reference", profile, job.Entry, job.Image)
				}
			}
			if _, ok := jobs[gcp.ProfileJobName(profiles[0], config.DefaultCatalogEntry)]; ok {
				t.Errorf("the project deploys a %s job beside the marked default: the two would run one image under two names (F12)", config.DefaultCatalogEntry)
			}
		})
	}
}

// TestProfileJobsNoCatalogKeepsBase: a project that states no catalog marks no
// default, so it keeps exactly the `base` job it has today — one per profile,
// on the installation's base image. It is the task's own acceptance, and the
// state an installation the catalog has not reached is in.
func TestProfileJobsNoCatalogKeepsBase(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+profileJobsProfilesLCBlock)
	jobs, err := ProfileJobs(lc, nil, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	profiles := slices.Sorted(maps.Keys(lc.Profiles))
	if len(jobs) != len(profiles) {
		t.Fatalf("%d jobs, want one per profile for the base entry alone: %v", len(jobs), slices.Sorted(maps.Keys(jobs)))
	}
	base := lc.BaseImage(config.BaseKind)
	for _, profile := range profiles {
		job, ok := jobs[gcp.ProfileJobName(profile, config.DefaultCatalogEntry)]
		if !ok {
			t.Fatalf("no base job for profile %s: the set is %v", profile, slices.Sorted(maps.Keys(jobs)))
		}
		if job.Entry != config.DefaultCatalogEntry || job.Image != base {
			t.Errorf("the base job of %s is entry %q on %q, want the base entry on the installation's base image %q", profile, job.Entry, job.Image, base)
		}
	}
}
