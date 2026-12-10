package cli

//fugaro:labels rigor

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// rigorMembersLayerWith parses a layer whose defaults: block is block, the way
// repoEngine's resolution parses one.
func rigorMembersLayerWith(t *testing.T, block string) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n"+block),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

// rigorMembersLayer is a project layer that writes an area with members — the
// shape LD4 adds — and one that writes the per-repository map beside it.
func rigorMembersLayer(t *testing.T) *config.ProjectLayer {
	t.Helper()
	return rigorMembersLayerWith(t, "  rigor:\n    areas:\n      - name: ui\n        members:\n          - {repo: acme/app, paths: [\"ui/**\"]}\n        level: pro\n")
}

func rigorReposLayer(t *testing.T) *config.ProjectLayer {
	t.Helper()
	return rigorMembersLayerWith(t, "  rigor:\n    repos: { acme/app: pro }\n")
}

// layerWithRigorMembers is testProjectLayer with extra taken under defaults:,
// which is where the layer's rigor block lives.
func layerWithRigorMembers(extra string) string {
	return layerWithDefaults(extra)
}

// TestRigorMembersSinceHasAReleaseBullet: rigorMembersSince names the release
// that ships members: and the repos: map, and that release is not tagged yet,
// so docs/release.md's Before-you-tag list is where a release verifies it
// against the tag actually cut.

// TestRigorMembersSinceIsTheReleaseThatShipsTheKeys pins the constant to the
// release LD4's shape ships in, the way jobsSince is pinned to 0.22.0: the
// bullet test above moves with the constant and stays green at any number.

// TestRigorMembersSinceIsNotAheadOfTheReleaseThatShipsIt is
// TestRigorSpellingSinceIsNotAheadOfTheReleaseThatShipsIt for the second
// constant this work adds: a value above the release that ships the keys
// refuses update --repo and every launch on installations whose base image is
// that very release.

// TestRigorMembersSinceIsTheReleaseTheDocsName: the release the keys ship in is
// what an operator reads before they write members: into a layer, and every
// place that says it has to name the release the constant does.

// TestUpdateRepoRefusesRigorMembersOnAnOlderBaseImage is rigorMembersSince's
// gate, the same shape as jobsSince's
// (TestUpdateRepoRefusesJobsOnAnOlderBaseImage): the layer is decoded strictly
// by every release, so a runner older than the release that reads these keys
// dies at bootstrap on one, and fugaro update --repo refuses to deploy a job
// that would. The boundary is the constant's own: one release below is refused,
// the constant and one above pass, a base that is not a release only warns, and
// no base at all passes.
//
// The judged half is the key being written and not the value it holds:
// `members:` with nothing under it, `members: []` and `repos: {}` are lines an
// older runner's KnownFields decoder refuses, so they are refused here too,
// while a layer that writes neither asks nothing of the image.

// TestRunRefusesTheLayersRigorMembersOnAnOlderBaseImage is rigorMembersSince's
// launch gate: the judge is the workflow's build record, as it is for every
// other per-workflow image gate, and the boundary is the constant's own. Both
// keys are the layer's, so the refusal names the layer, every repository it
// reaches and the one fix its operator has — the repository's own file cannot
// write either key.

// TestRunRefusesTheLayersRigorReposOnAnOlderBaseImage is the same gate for the
// half of the constant a per-repository map writes: one key under defaults.rigor
// and no members list, so the layer-set question is the repos: key's own.

// TestValidateWarnsWhenTheProjectLayerSetsRigorMembers: the keys reach every
// repository of the project, so validate says so and names both ways to move an
// image. A warning rather than a Problem: the layer is valid, and the skew is
// the installation's.
