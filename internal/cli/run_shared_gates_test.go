package cli

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/task"
)

// sharedJobCatalogYAML is a catalog whose default entry the catalog builds, so
// the deploy gives the shared job the shared registry's catalog-<entry>:latest
// (catalogImageOf) and catalogEntryOf matches it by name. The default is what a
// shared project job runs (projectJobImage), which is the image a launch onto
// one is judged by (F15, R7).
const sharedJobCatalogYAML = `image_catalog:
  entries:
    - name: app-default
      tags: [node]
      default: true
      source: { kind: inline, inline: "FROM scratch" }
`

// bakedSharedJobFixture is a shared-job fixture whose web workflow is
// checkout: baked and whose launch therefore lands on the shared job
// (infra.SharedJobBaked, which AS1 deletes): the state AS9's gates are about,
// before the launcher change that makes it the ordinary one.
func bakedSharedJobFixture(t *testing.T, catalog string) *projectJobFixture {
	t.Helper()
	f := newProjectJobFixture(t)
	admitSharedJobBaked(t)
	if catalog != "" {
		f.appendConfig(t, catalog)
	}
	baked := strings.Replace(projectJobRepoYAML, "checkout: clone", "checkout: baked", 1)
	if !strings.Contains(baked, "checkout: baked") {
		t.Fatal("the fixture has no checkout: clone to put a baked workflow in its place")
	}
	projectJobCheckoutYAML(t, baked)
	return f
}

// sharedJobGateSpec is the launch the shared-job gate tests judge: the
// fixture's own repository and workflow, which its local config records.
func sharedJobGateSpec() *task.Spec {
	return &task.Spec{Version: 1, RunID: "20261203-100000-a1b2", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
}

// TestLaunchGatesReadTheTargetJob is F15's red step: deployedCatalogEntry reads
// the job the launch targets, the shared one, and never the per-repository job
// it left behind. The per-repository job is not deployed here (the fixture
// deploys only the shared one), so a launcher that reads it finds no entry and
// this fails; one that reads the shared job finds its catalog entry.
func TestLaunchGatesReadTheTargetJob(t *testing.T) {
	f := bakedSharedJobFixture(t, sharedJobCatalogYAML)
	f.run.SetJob(f.job, nil, catalogImageOf("app-default"))
	env := fileEnv(t, f.cloudFixture)

	entry, ok, _, err := deployedCatalogEntry(context.Background(), env, appSlug, sharedJobGateSpec())
	if err != nil {
		t.Fatalf("a launch placed on a shared job: %v", err)
	}
	if !ok || entry.Name != "app-default" {
		t.Fatalf("deployedCatalogEntry = %q (ok=%v), want the shared job's catalog entry app-default: a launch reads the job it targets, not the per-repository one (F15)", entry.Name, ok)
	}
}

// TestBakedLaunchOnASharedJobReadsNoBuildRecord: a baked launch on a shared job
// in a project with no catalog runs the installation's base image, so the base
// image is the judge and this repository's own build record is never read. The
// record here is stale, so a launcher that reads it refuses; the base image the
// fixture installs is current, so the one that judges that passes.
func TestBakedLaunchOnASharedJobReadsNoBuildRecord(t *testing.T) {
	f := bakedSharedJobFixture(t, "")
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.5.0")
	env := fileEnv(t, f.cloudFixture)

	err := checkImageSince(context.Background(), env, appSlug, sharedJobGateSpec(), "", layeredSince,
		"the project layer", "the project layer", "", io.Discard)
	if err != nil {
		t.Fatalf("a baked launch on a shared job was judged by its per-repository build record: %v", err)
	}
}

// TestBakedLaunchOnASharedJobJudgesItsCatalogEntry: a baked launch on a shared
// job whose project publishes a catalog is judged by the entry the job's image
// is, through checkCatalogEntrySince — the entry's own build record and the
// command that rebuilds it — and never by the per-workflow record or the base
// image. The entry's record is stale, so the refusal must name it.
func TestBakedLaunchOnASharedJobJudgesItsCatalogEntry(t *testing.T) {
	f := bakedSharedJobFixture(t, sharedJobCatalogYAML)
	f.run.SetJob(f.job, nil, catalogImageOf("app-default"))
	writeEntryBaseRecord(t, f.cloudFixture, appSlug, "app-default", "ghcr.io/dimipaun/fugaro-base:0.5.0")
	env := fileEnv(t, f.cloudFixture)

	err := checkImageSince(context.Background(), env, appSlug, sharedJobGateSpec(), "", layeredSince,
		"the project layer", "the project layer", "", io.Discard)
	if err == nil {
		t.Fatal("a baked launch on a shared job whose catalog entry is built on an old base was admitted")
	}
	for _, want := range []string{"app-default", "0.5.0", "fugaro image build app-default"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "fugaro update") {
		t.Errorf("the refusal sends the owner to a command that cannot rebuild the entry: %v", err)
	}
}
