package cli

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// model_grades_skew_test.go is E2's half of the plan's second Convention: a key
// a strict decoder refuses on an older runner needs its "Needs fugaro X.Y.Z"
// gate in the release that adds it. The two model grades have one home now —
// the project layer's defaults.model_grades, a repository's own grade models
// having left its file (config.LiftedKeys) — so the gate is judged from the key
// being written rather than the grade it holds.

// gradesLayerParsed parses a layer that writes defaults.model_grades, the way
// repoEngine's resolution parses one.
func gradesLayerParsed(t *testing.T) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n  model_grades:\n    strong: { model: anthropic/claude-sonnet-5.5 }\n"),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

// TestModelGradesSinceIsTheReleaseTheKeyShipsIn pins the constant to the
// release the key ships in, and to the number the policy version E2 bumps names
// for the same release: a runner whose reader knows defaults.model_grades is
// the runner whose node walk carries version 7 forward, and the two numbers
// moving apart would send an operator to a release that does not carry one of
// them. It is written out because every other reader moves with the constant
// and stays green at any number (docs/release-streams.yaml has 0.23.0 current
// and Uakari 0.24.0 next, so it is the release the key ships in).

// TestModelGradesSinceHasAReleaseBullet: modelGradesSince names 0.24.0, which
// is not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does, and the one this constant's own comment claims. The test above
// pins the constant to the release this work is slotted for, and it stays green
// at any number: what a release that cut the key elsewhere would have to move
// is this constant, and the bullet is where the person cutting it reads that.

// TestUpdateRepoRefusesModelGradesOnAnOlderBaseImage is modelGradesSince's gate
// in fugaro update --repo: the layer is decoded with KnownFields by every
// release, so a runner older than the key dies at bootstrap on it, and the gate
// refuses to deploy a job that would. The boundary is the constant's own: one
// release below is refused, the constant and one above pass, a base that is not
// a release only warns, and no base at all passes.
//
// The judged half is the key being written and not the grade it holds: a
// defaults.model_grades with nothing under it, one grade and two are the same
// line to an older runner's decoder.

// TestRunRefusesModelGradesOnAnOlderBaseImage is modelGradesSince's launch gate:
// the judge is the workflow's build record, as it is for every other
// per-workflow image gate (checkImageSince), and the boundary is the constant's
// own. The key has one home now — the project layer's defaults.model_grades, a
// repository's own grade models having left its file (config.LiftedKeys) — so
// the layer is what the gate reads.

// TestRunRefusesANullGradesBlockOnAnOlderBaseImage: `defaults.model_grades: {}`
// writes the key and holds no grade at all, so the gate judges the key and not
// the value — an older runner's KnownFields reader refuses the layer either way,
// and a gate that read the resolved block alone would launch a run that dies at
// bootstrap on a line the operator did write. The layer's own validator refuses
// a null block ("must be a mapping"), so the empty mapping is what this can be.

// TestRunRefusesTheLayersModelGradesOnAnOlderBaseImage is the same gate's
// message: the subject says which file wrote the key, because that block is the
// operator's to remove and publishing the layer again fixes every repository it
// reaches, while a repository's own file says nothing about it.

// validateGrades runs fugaro validate on a repository file whose model_grades is
// gradesBlock, in a directory that is no checkout and has no project config: the
// file's own key is all this judges. It is validatePlanning's shape for the
// grades key, and the file is minimal otherwise so the grades warning is the one
// read back.
func validateGrades(t *testing.T, gradesBlock string) (validateOutput, error) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: example\ngit: { provider: github }\n" + gradesBlock +
		"agent: { auth: api-key }\nworkflows:\n  app: { commands: { build: go build ./..., test: go test ./... } }\n"})
	out, _, err := execute(t, "validate", "--json", filepath.Join(dir, "fugaro.yaml"))
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	return doc, err
}

// TestValidateDoesNotGateARepositorysGradesOnAnImage: a repository's own grade
// models left its file (config.LiftedKeys), so validate warns about the job
// images for the layer's key alone (the test below) — every spelling of the key
// in the file, since it is the key an older runner refuses, is warned about
// nothing here. A grade that names no
// model is a Problem and not a warning, which is the other half: the key is
// admitted, its value is still held to the craft rules.

// TestValidateWarnsWhenTheProjectLayerSetsModelGrades: the layer's key reaches
// every repository of the project, so validate says which of the two wrote it
// and that the fix is the layer's.

// TestPolicyPreviousVersionConverges is E2's own convergence test, the one
// CLAUDE.md's HARD RULE asks of every format task: an installation at the
// previous policy version, in a checkout whose fugaro.yaml writes model_grades,
// reaches this release with `fugaro update` alone — nothing else, and no second
// command for the key or for the node. The node the fixture carries is version 7
// (v7Node), the version the release before this one leaves behind, so the policy
// stage has to carry it forward as well as move the rules generation, the base
// image and the plugin.
//
// Nothing gates the file's key: a repository's own grade models are dropped and
// named by the lift (DK1, config.LiftedKeys), and the gate judges the project
// layer's defaults.model_grades, which this fixture's layer writes none of. The
// other reading is the point — a gate that refused here would make writing the
// key an operator step, and `fugaro update` is the one command the user is told
// to run.
func TestPolicyPreviousVersionConverges(t *testing.T) {
	r := newConvergeRigYAML(t, v7Node(), refreshYAML+
		"model_grades:\n  strong: { model: anthropic/claude-sonnet-5.5, access: ai-gateway-main }\n")
	if got := storedNodeVersion(t, r); got != 7 {
		t.Fatalf("the fixture's node is version %d, want the release before this one's 7: this is not the installation the test is about", got)
	}

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if got := convergeNode(t, r).Version; got != projectpolicy.Version {
		t.Errorf("after the update the published node is version %d, want this binary's %d: the policy stage is what carries it forward", got, projectpolicy.Version)
	}
}

// TestPolicyConvergesFromABaseImageThatPredatesGrades is the convergence the
// test above cannot reach: an installation whose recorded base image is older
// than modelGradesSince, which is what a person upgrading from the release
// before the key has, in a checkout whose fugaro.yaml writes model_grades.
// TestPolicyPreviousVersionConverges records 1.2.2, above the constant, so it
// would pass whether or not the images stage had moved it.
//
// `fugaro update` still converges in one run, and nothing in the repository
// stage refuses the file's key on the way: a repository's own grade models are
// dropped and named by the lift (DK1, config.LiftedKeys) and the grades gate
// judges the project layer, which this fixture writes none of. The second
// assertion is the images stage's own: a predated base image is moved onto this
// release, never a refusal.
