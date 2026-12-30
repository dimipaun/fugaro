package cli

//fugaro:labels unplaced

import (
	"context"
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

// TestLaunchWithNoBaseEntry pins that a project whose catalog marks no default
// and holds no `base` entry still launches: the launcher resolves the base job,
// the runner places a run on it and the installer deploys it.
//
// Mutation (run, restore): drop config.DefaultCatalogEntry from
// Policy.DefaultEntry's fallback and the three disagree.
func TestLaunchWithNoBaseEntry(t *testing.T) {
	newProjectJobFixture(t)
	lc, err := localcfg.Parse([]byte(readFileString(t, os.Getenv("FUGARO_CONFIG")) +
		"image_catalog:\n  entries:\n    - name: team\n      source: { kind: image, image: ghcr.io/acme/team:1.0 }\n"))
	if err != nil {
		t.Fatalf("the fixture's config with a catalog of one non-default entry: %v", err)
	}
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 1 {
		t.Fatalf("the fixture lost its catalog: %+v", lc.ImageCatalog)
	}
	p, found, err := projectpolicy.Decode([]byte(`{"version":16,"allow_repos":["github/acme/*"],` +
		`"job_shapes":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`))
	if err != nil || !found {
		t.Fatalf("policy: %v", err)
	}

	profile, entry, err := resolveProfileJob(context.Background(), lc, nil, p, "web", config.Workflow{}, "github", "acme/app")
	if err != nil {
		t.Fatalf("the launch is refused: %v", err)
	}
	if profile != "standard" || entry != config.DefaultCatalogEntry {
		t.Fatalf("the launch resolves (%s, %s), want (standard, %s)", profile, entry, config.DefaultCatalogEntry)
	}
	job := gcp.ProfileJobName(profile, entry)
	if gp, ge, ok := runner.ProfileJobOfPolicy(p, job); !ok || gp != profile || ge != entry {
		t.Errorf("the runner places %s on (%s, %s, %v), want (%s, %s, true)", job, gp, ge, ok, profile, entry)
	}
	jobs, err := infra.ProfileJobs(lc, p, lc.RunsBucket, false)
	if err != nil {
		t.Fatalf("the installer: %v", err)
	}
	if _, ok := jobs[job]; !ok {
		t.Errorf("the installer deploys no job %s: the set is %v", job, slices.Sorted(maps.Keys(jobs)))
	}
}
