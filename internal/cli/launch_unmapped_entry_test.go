package cli

//fugaro:labels project

// T6 of docs/enrolment-after-0-41-0/ (D4193, D4194, F10, F11, F20): a workflow
// the project's mapping does not name is resolved the way the deployer and
// `update`'s migration resolve one — the repository's entry from repo_images,
// then the workflow's tags or its image_name:, then the catalog's marked
// default — and the launch lands on that entry's job. Where the installation
// has not deployed it, the launch is refused before the claim, naming the one
// command that deploys it. The tests below pin the two ways the entry is
// answered, the refusal and its timing, and that the status row a person reads
// reports the same entry.

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// launchClaimOf reads the launch claim a run's own store holds, out of the
// fixture's bucket: the object a launch writes after its existence read and
// before it calls the backend, and the one a refusal must leave unwritten
// (D4194).
func launchClaimOf(t *testing.T, f *cloudFixture, id string) (*runstore.Claim, error) {
	t.Helper()
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	return runstore.Open(b, appSlug, id).ReadClaim(ctx)
}

// TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry is D4193's own case: a
// workflow the project's mapping does not name, in a project whose catalog
// marks another entry default, runs on the marked default's job — the job
// `fugaro update` deployed for it (T5, D4195) — and not on the base entry's.
//
// The base job is deployed here as well, and that is what makes this the red
// step the plan names: main refuses nothing and lands the run on the base job
// (`fugaro-p-standard-base-…`), because the fallback it reads asks whether the
// workflow's image equals the base job's, and a project whose `base` is built
// from a source runs the marked default's image on it — the two are equal and
// the base job is the answer. The entry the launch computed is the fact the
// two releases differ on.
//
// Mutation (run, restore): answer an unmapped workflow with
// config.DefaultCatalogEntry (the old fallback), and this fails naming the
// base job; resolve the entry but name the job with it and the run starts on
// a job the installation has not deployed.
func TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry(t *testing.T) {
	f := newUnmappedProjectJobFixtureEntry(t, `"github/acme/app"`, "node")
	deployProfileJob(t, f, config.DefaultCatalogEntry)
	f.appendConfig(t, unmappedMarkedDefaultCatalogYAML)
	publishMarkedDefaultNode(t, f)
	projectJobCheckout(t)

	if err := unmappedLaunch(t, "20261215-090000-aaaa"); err != nil {
		t.Fatalf("a launch of a workflow the project's mapping does not name: %v", err)
	}
	want := gcp.ProfileJobName("standard", "node")
	calls := f.run.RunRequests()
	if len(calls) != 1 || calls[0].Job != want {
		t.Fatalf("the launch ran on %+v, want one call on the marked default entry's job %s (D4193, F10)", calls, want)
	}
}

// TestLaunchUnmappedWorkflowReadsRepoImages is D4193's first answer: the
// project's own repository map beats the catalog's default, so a repository
// `repo_images` gives an entry runs that entry's job even where the catalog
// marks another one default. The workflow itself names neither an image_name:
// nor a needs:, so the map is the whole of the answer.
//
// Mutation (run, restore): resolve the unmapped workflow through the catalog's
// default alone (skip req.mappedEntry) — this launch lands on `base`'s job
// while the project's own map gives the repository `node`.
func TestLaunchUnmappedWorkflowReadsRepoImages(t *testing.T) {
	f := newUnmappedProjectJobFixtureEntry(t, `"github/acme/app"`, "node")
	publishPolicy(t, f.launchBudgetFixture, unmappedRepoImagesPolicy(`"github/acme/app"`, "github/acme/app", "node"))
	f.appendConfig(t, unmappedDefaultBaseCatalogYAML)
	projectJobCheckout(t)

	if err := unmappedLaunch(t, "20261215-090001-aaaa"); err != nil {
		t.Fatalf("a launch of a workflow the project's repository map gives an entry: %v", err)
	}
	want := gcp.ProfileJobName("standard", "node")
	calls := f.run.RunRequests()
	if len(calls) != 1 || calls[0].Job != want {
		t.Fatalf("the launch ran on %+v, want one call on the mapped entry's job %s (D4193, F10)", calls, want)
	}
}

// TestLaunchRefusesAMissingJobBeforeTheClaim is D4194 and F20: a computed entry
// whose job the installation has not deployed is refused in one line naming the
// one command that deploys it, and it is refused before the claim and before
// the backend is asked to start anything. A computed entry set cannot tell
// whether a job exists (F20), which is why the launch asks the backend.
//
// The world is the one above with the marked default's job taken away: the
// launch computes `node`'s job and finds none. Nothing is started, and the
// run's claim object is unwritten — a refusal that spent the claim would leave
// the repository's next launch refused for a run nobody can see.
//
// Mutation (run, restore): move the read past hook(launchBeforeClaim) — the
// claim is written and the assertion on it fails; report the refusal without
// the entry — the line no longer names the job to deploy.
func TestLaunchRefusesAMissingJobBeforeTheClaim(t *testing.T) {
	f := newUnmappedProjectJobFixtureEntry(t, `"github/acme/app"`, config.DefaultCatalogEntry)
	f.appendConfig(t, unmappedMarkedDefaultCatalogYAML)
	publishMarkedDefaultNode(t, f)
	writeCatalogRecord(t, f.cloudFixture, appSlug, "node", "sha256:"+strings.Repeat("d", 64))
	projectJobCheckout(t)

	const id = "20261215-090002-aaaa"
	err := unmappedLaunch(t, id)
	if err == nil {
		t.Fatal("the launch went through, and the installation has no job for the entry the workflow runs")
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("the refusal is not a user error (exit %d): %v", ExitCode(err), err)
	}
	want := "acme/app needs the node job: run `fugaro update` in its checkout"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("the refusal does not say %q: %v", want, err)
	}
	if n := len(f.run.RunRequests()); n != 0 {
		t.Fatalf("a refused launch asked Cloud Run for %d job(s)", n)
	}
	if c, cerr := launchClaimOf(t, f.cloudFixture, id); !errors.Is(cerr, runstore.ErrNotFound) {
		t.Fatalf("a refused launch took the launch claim (%v): %+v", cerr, c)
	}
}

// TestReposStatusImageMapIsTheLaunchAnswer is F11's other half: the `image-map`
// row a person reads reports the entry the launch's own resolution returns, so
// the row and the run cannot describe two images for one workflow. The entry is
// computed here through the launcher's own two functions over the same node and
// the same machine's config the command reads, and the row's sentence is held
// to it.
//
// Mutation (run, restore): report the row's entry from a second resolution —
// the catalog's default entry rather than the resolver's answer — and this
// fails naming the entry it got.
func TestReposStatusImageMapIsTheLaunchAnswer(t *testing.T) {
	f := newProjectFixture(t, "")
	statusImageMapNode(t, f.db)

	// The fixture is not a whole installation, so other rows of the document
	// fail and the command exits nonzero: this test reads one row of the
	// document, the way the enrolment tests do.
	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	row := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowImage)

	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	req := jobImageRequest(lc, publishedPolicy(t, f), config.Workflow{}, "github", "acme/app")
	want, _, err := jobImageEntry(req, jobImageDefaultEntry(req.Catalog, req.Backend))
	if err != nil {
		t.Fatal(err)
	}
	if want != "team" {
		t.Fatalf("the fixture's launch resolves %q, want the marked default entry team", want)
	}
	if !strings.Contains(row.Problem, "the project image catalog's entry "+want+", chosen by the catalog's default entry") {
		t.Fatalf("the image-map row says %q, want the entry the launch resolves (%s)", row.Problem, want)
	}
}

// TestReposStatusImageMapRowNamesTheLaunchsJob is the other half of F11: where
// the resolver names no catalog entry — a catalog that marks no default, which
// is the SourceRepo answer — the launch still lands on a job, the base entry's,
// and the row must name the same entry. A row saying "the image this project
// builds for it" while the launch names the base entry's job sends a person to
// an image no job of this repository runs (D4193, F10).
//
// Mutation (run, restore): report the row's entry from row.ImageEntry alone —
// the pre-fix rule — and this fails, the row naming no entry at all.
func TestReposStatusImageMapRowNamesTheLaunchsJob(t *testing.T) {
	f := newProjectFixture(t, "")
	statusImageMapNodeUnmarked(t, f.db)

	out, _, _ := execute(t, "project", "repos", "status", "github/acme/app", "--json")
	row := statusRowIn(t, statusDocOf(t, out), "github/acme/app", reposStatusRowImage)

	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	req := jobImageRequest(lc, publishedPolicy(t, f), config.Workflow{}, "github", "acme/app")
	entry, _, err := jobImageEntry(req, jobImageDefaultEntry(req.Catalog, req.Backend))
	if err != nil {
		t.Fatal(err)
	}
	if entry != config.DefaultCatalogEntry {
		t.Fatalf("the launch resolves %q, want the base entry with no catalog default marked", entry)
	}
	if !strings.Contains(row.Problem, "the project image catalog's entry "+entry) {
		t.Fatalf("the image-map row says %q, want the entry the launch's job is named for (%s)", row.Problem, entry)
	}
}

// statusImageMapNode publishes the node `project repos status` resolves the
// fixture's image from: `team` is the marked default and no map names the
// repository, which is the state a launch of a workflow the project's mapping
// does not name resolves D4193's last answer in.
func statusImageMapNode(t *testing.T, db *gcpfake.RTDB) {
	t.Helper()
	statusImageMapNodeWith(t, db, true)
}

// statusImageMapNodeUnmarked is the same node with no entry marked default: the
// resolver answers SourceRepo for the repository, and the launch falls back to
// the base entry's job (jobImageDefaultEntry).
func statusImageMapNodeUnmarked(t *testing.T, db *gcpfake.RTDB) {
	t.Helper()
	statusImageMapNodeWith(t, db, false)
}

func statusImageMapNodeWith(t *testing.T, db *gcpfake.RTDB, markedDefault bool) {
	t.Helper()
	team := map[string]any{
		"name": "team", "tags": []string{"node"},
		"source": map[string]any{"kind": "inline", "inline": "FROM scratch\n"},
	}
	if markedDefault {
		team["default"] = true
	}
	db.Set(projectpolicy.PathShared(), map[string]any{
		"version":     projectpolicy.Version,
		"budget":      map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"github/acme/app"},
		"image_catalog": map[string]any{"entries": []any{
			map[string]any{
				"name": "base", "tags": []string{"node"},
				"source": map[string]any{"kind": "inline", "inline": "FROM scratch\n"},
			},
			team,
		}},
	})
}
