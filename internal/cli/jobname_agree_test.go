package cli

//fugaro:labels unplaced

import (
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
)

// TestLauncherRunnerInfraAgree is I-JOBNAME's acceptance: the launcher, the
// runner and the installer compute one job name for one (profile, catalog
// entry), and none of them holds a second answer. The name is written, never
// parsed (R2-5), so the only way to know the three agree is to run all three
// over one installation and compare the bytes.
//
// The three read different documents — the installer the local config's
// profiles and the mapping, the launcher and the runner the published policy's
// — so the fixture writes the mapping both places, as `fugaro update`
// leaves a migrated project. A fixture that wrote one and not the other would
// be an installation whose deploy and whose launch disagree, which is the
// defect this test exists to catch rather than to assume away.
func TestLauncherRunnerInfraAgree(t *testing.T) {
	f := newMappedProjectJobFixture(t)
	f.appendConfig(t, "workflow_images:\n  github/acme/app/web: "+projectJobMappedEntry+"\n")
	projectJobCheckout(t)
	job := mappedProjectJob(t, f)

	const run = "20261201-120000-aaaa"
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", run, "Add a feature"); err != nil {
		t.Fatalf("launch: %v", err)
	}
	calls := f.run.RunRequests()
	if len(calls) != 1 {
		t.Fatalf("the launch made %d jobs.run calls (%+v), want one", len(calls), calls)
	}
	launched := calls[0].Job
	if launched != job {
		t.Fatalf("the launch ran on %q, and the fixture registered %q", launched, job)
	}

	// The runner's answer over the published policy the launcher read: the
	// (profile, entry) it places the launched name on. It is read first because
	// the installer's own set is composed from the same catalog the launcher
	// resolved against (F13): the effective one, which is the node's when the
	// config states none.
	p, found, err := projectpolicy.Decode([]byte(projectJobPolicy))
	if err != nil || !found {
		t.Fatalf("the fixture's policy document is not one Decode accepts: %v", err)
	}

	// The installer's set: one job per (profile the local config declares) ×
	// (entry the mapping names, plus the catalog's default).
	lc, err := localcfg.Parse([]byte(readFileString(t, os.Getenv("FUGARO_CONFIG"))))
	if err != nil {
		t.Fatalf("the fixture's local config does not parse: %v", err)
	}
	jobs, err := infra.ProfileJobs(lc, p.ImageCatalog, lc.RunsBucket, false)
	if err != nil {
		t.Fatalf("the installation's profile jobs: %v", err)
	}
	profile, entry, ok := runner.ProfileJobOfPolicy(p, launched)
	if !ok {
		t.Fatalf("the runner places no run on the job the launcher targeted, %s: the installer deploys %v", launched, slices.Sorted(maps.Keys(jobs)))
	}
	if profile != "standard" || entry != projectJobMappedEntry {
		t.Fatalf("the runner places %s on (%s, %s), want (standard, %s)", launched, profile, entry, projectJobMappedEntry)
	}

	// The three agree: the launched name is the one derivation over the pair
	// the runner placed, and the installer's job is the same pair.
	if want := gcp.ProfileJobName(profile, entry); launched != want {
		t.Errorf("the launcher targeted %s, want gcp.ProfileJobName(%s, %s) = %s", launched, profile, entry, want)
	}
	deployed, ok := jobs[launched]
	if !ok {
		t.Fatalf("the installer deploys no job named %s: the set is %v", launched, slices.Sorted(maps.Keys(jobs)))
	}
	if deployed.Profile != profile || deployed.Entry != entry {
		t.Errorf("the installer's job %s is (%s, %s), want (%s, %s)", launched, deployed.Profile, deployed.Entry, profile, entry)
	}

	// And the default entry, which no mapping names: the installer deploys it
	// and the runner places a run on it, so a job one of the two computes and
	// the other does not cannot exist.
	defaultJob := gcp.ProfileJobName("standard", config.DefaultCatalogEntry)
	if _, ok := jobs[defaultJob]; !ok {
		t.Errorf("the installer deploys no job for the default entry %s: the set is %v", defaultJob, slices.Sorted(maps.Keys(jobs)))
	}
	if gotProfile, gotEntry, ok := runner.ProfileJobOfPolicy(p, defaultJob); !ok || gotProfile != "standard" || gotEntry != config.DefaultCatalogEntry {
		t.Errorf("the runner places the default entry's job %s on (%s, %s, %v), want (standard, %s, true)", defaultJob, gotProfile, gotEntry, ok, config.DefaultCatalogEntry)
	}
}
