package cli

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// planningSkewLayer parses a layer that writes defaults.planning, the way
// repoEngine's resolution parses one.
func planningSkewLayer(t *testing.T) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n  planning: { decoupling: false }\n"),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

// TestPlanningSinceIsTheReleaseTheChecklistAndSchemasName holds planningSince
// to the three readers that state its number: docs/release.md's Before-you-tag
// bullet and the planning descriptions of both schemas. It also holds the
// bullet to the convergence tests its CD7 sentence records, since those are
// what says the work the sentence describes is in this tree and not owed. The schemas said no
// gate judged the block while the plan's CD7 was unwritten; that switch now
// exists in this tree, so both sentences name the release with it.

// TestPlanningSinceIsTheReleaseTheKeyShipsIn pins the constant to the release
// the planning: block ships in. It is written out because the readers above
// move with it and stay green at any number, and because 0.22.0 is the release
// in flight (docs/release-streams.yaml's CLI stream is at 0.21.0, and
// docs/contract-first-decoupling/implementation-plan.md's CD6 lands the key),
// not the release after the last tag.

// TestUpdateRepoRefusesPlanningOnAnOlderBaseImage is planningSince's gate in
// fugaro update --repo, the same shape as governanceSince's (a key either layer
// may write) and rigorSince's: both files are decoded with KnownFields by every
// release, so a runner older than the key dies at bootstrap on it, and the gate
// refuses to deploy a job that would. The boundary is the constant's own: one
// release below is refused, the constant and one above pass, a base that is not
// a release only warns, and no base at all passes.
//
// The judged half is the key being written and not the value it holds:
// planning.decoupling: false, planning.decoupling: true and an explicit
// `planning:` are the same line to an older runner's decoder.

// TestRunRefusesPlanningOnAnOlderBaseImage is planningSince's launch gate for
// the repository's own half: the judge is the workflow's build record, as it is
// for every other per-workflow image gate (checkImageSince), and the boundary
// is the constant's own. The file is read at the ref the launch resolves, the
// way rigorLaunchSources reads it, so this is the file the run will check out.

// TestRunRefusesANullPlanningBlockOnAnOlderBaseImage: `planning:` with nothing
// under it writes the key and decodes to no block at all, so the gate has to
// judge the key and not the value — an older runner's KnownFields reader
// refuses the whole file either way, and a gate that read the resolved block
// alone would launch a run that dies at bootstrap on a line the operator did
// write.

// TestRunRefusesTheLayersPlanningOnAnOlderBaseImage: the other file the key can
// come from is the project layer's defaults.planning, and the subject says so —
// that block is the operator's to remove and publishing it again fixes every
// repository it reaches, while a repository's own file says nothing about it.

// validatePlanning runs fugaro validate on a repository file whose planning: is
// planningBlock, in a directory that is no checkout and has no project config:
// the file's own key is all this judges. It is validateAuthor's shape for the
// planning key.
func validatePlanning(t *testing.T, planningBlock string) (validateOutput, error) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: example\ngit: { provider: github }\n" + planningBlock +
		"agent: { auth: api-key }\nworkflows:\n  app: { commands: { build: go build ./..., test: go test ./... } }\n"})
	out, _, err := execute(t, "validate", "--json", filepath.Join(dir, "fugaro.yaml"))
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	return doc, err
}

// TestValidateWarnsThatPlanningNeedsEveryJobImage: the file is valid — the skew
// is the installation's, not the file's — so validate warns rather than
// refusing, the shape rigorImageWarnings has, and names both ways to move an
// image (the installation's base, and a workflow's own). Every spelling counts,
// since it is the key an older runner refuses, and a file that writes none is
// warned about nothing.

// TestValidateWarnsWhenTheProjectLayerSetsPlanning: the layer's key reaches
// every repository of the project, so validate says which of the two wrote it
// and that the fix is the layer's.

// TestUpdateConvergesFromThePreviousVersionWithPlanningKey: an installation one
// release behind, in a checkout whose fugaro.yaml writes planning:, reaches this
// release with `fugaro update` alone. The gate judges the base image the
// installation recorded (the previous release's, which is newer than
// planningSince) and lets the run through, so the key costs no second command;
// the point of the test is the other reading — a gate that refused here would
// make writing the key an operator step, and `fugaro update` the one command the
// user is told to run may not be two.
func TestUpdateConvergesFromThePreviousVersionWithPlanningKey(t *testing.T) {
	r := newConvergeRigYAML(t, v7Node(), refreshYAML+"planning: { decoupling: false }\n")
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
}
