package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// jobsSkewLayerWith parses a layer that writes block as a top-level key, the
// way repoEngine's resolution parses one.
func jobsSkewLayerWith(t *testing.T, block string) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\n"+block),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

// jobsSkewLayer is a project layer that writes the jobs: block with a value in
// it — paused: false, the direction that starts a schedule, and so the one an
// older runner has to be refused for.
func jobsSkewLayer(t *testing.T) *config.ProjectLayer {
	t.Helper()
	return jobsSkewLayerWith(t, "jobs: { catalog_check: { paused: false } }\n")
}

// layerWithJobs is testProjectLayer with extra taken as a top-level jobs:
// block: unlike defaults.rigor the layer file gives the block the root, because
// it is a policy the project sets for all its repositories rather than a default
// a branch may replace.
func layerWithJobs(extra string) string {
	return strings.Replace(testProjectLayer, "gcp_project: proj-1234\n", "gcp_project: proj-1234\n"+extra, 1)
}

// TestJobsSinceIsTheReleaseTheChecklistNames holds jobsSince to the reader that
// states its number: docs/release.md's Before-you-tag bullet.

// TestJobsSinceIsTheReleaseTheJobsBlockShipsIn pins the constant to the release
// the jobs: block ships in. It is written out because the reader above moves
// with it and stays green at any number, and because 0.22.0 is the slot
// docs/periodic-reviews/implementation-plan.md §P7 gives this work, not the
// release after the last tag: v0.20.3 and v0.21.0 ship no such key.

// TestJobsSinceIsTheReleaseTheDocsName: the release the key ships in is what an
// operator reads before they write jobs: into a layer, and both places that say
// it have to name the release the constant does. The layer's schema and
// internal/config's Jobs carried 0.20.0 — a release that shipped without the
// key — which told an operator on a released binary that their layer would
// work, when that runner refuses the layer at bootstrap. Unlike the sibling
// keys' sentences, nothing pinned either one.

// TestUpdateRepoRefusesJobsOnAnOlderBaseImage is jobsSince's gate, the same
// shape as governanceSince's (TestUpdateRepoRefusesGovernanceOnOlderBaseImage):
// the layer is decoded strictly by every release, so a runner older than the
// release that reads it dies at bootstrap on the key, and fugaro update --repo
// refuses to deploy a job that would. The boundary is the constant's own: one
// release below is refused, the constant and one above pass, a base that is not
// a release only warns, and no base at all passes.
//
// The judged half is the key being written and not the block being set: `jobs:`
// with nothing under it, and `jobs: {}`, are lines an older runner's
// KnownFields decoder refuses, so they are refused here too, while a layer that
// writes no key at all asks nothing of the image.

// TestRunRefusesTheLayersJobsOnAnOlderBaseImage is jobsSince's launch gate: the
// judge is the workflow's build record, as it is for every other per-workflow
// image gate, and the boundary is the constant's own. The key is the layer's,
// so the refusal names the layer, every repository it reaches and the one fix
// its operator has — the repository's own file writes nothing about it.

// TestValidateWarnsWhenTheProjectLayerSetsJobs: the layer's key reaches every
// repository of the project, so validate says so and names both ways to move an
// image. A warning rather than a Problem: the layer is valid, and the skew is
// the installation's. The block named is the top-level one: the layer file has
// no defaults.jobs to send its operator to.
