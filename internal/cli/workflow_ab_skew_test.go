package cli

//fugaro:labels workflow

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// workflow_ab_skew_test.go is workflowABSince's half of the plan's second
// Convention, and the reason the constant is not slotSince's: the key is
// fugaro.yaml's — workflows.<name>.ab, the ask for an A/B reviewer arm (O12) —
// while slotSince's is the task's own ab.slot. Every release decodes the file
// with KnownFields, so the block alone is what an older runner refuses, and
// 0.25.0 is tagged — it carries the task's ab.slot and the rules that read it,
// and no config.WorkflowAB — which is why the two keys cannot share a number.

// workflowABConfig is a configuration as the three gates read one: a file whose
// workflows write their own ab: blocks.
func workflowABConfig(blocks map[string]string) *config.Config {
	cfg := &config.Config{Workflows: map[string]config.Workflow{}}
	for name, arm := range blocks {
		cfg.Workflows[name] = config.Workflow{AB: &config.WorkflowAB{ReviewerArm: arm}}
	}
	return cfg
}

// TestWorkflowABSinceHasAReleaseBullet: workflowABSince names 0.26.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does, and the one this constant's own comment claims. The bullet also
// has to say why the constant is not slotSince's: one number for the two keys
// would ship a gate that admits an image whose runner dies at bootstrap on the
// file's key, 0.25.0 being the tagged release that carries the slot and not the
// block.

// TestRecipesSkewRefusesWorkflowABOnOldImage: a configuration that asks for an
// A/B reviewer arm needs a job image whose runner knows the key (B1.4, O12). It
// is not slotSince's gate: the ask is a key of the file the job decodes either
// way, and 0.25.0 is tagged with no config.WorkflowAB, so an image the slot
// gate admits dies at bootstrap on `field ab not found in type
// config.Workflow`. Every workflow of the file that writes a block is judged and
// not only the one the task selects, because the file that fails to decode is
// the whole file; a file that writes none, and one that could not be read at
// all, are gated by nothing; a base image that is not a release cannot be dated,
// so it only warns; and an image at the release or later is not gated.

// TestUpdateRepoRefusesWorkflowABOnAnOlderBaseImage is workflowABSince's gate in
// fugaro update --repo, refuseTriageSkew's shape: a launch from outside a
// checkout reads no fugaro.yaml, so the key the run will find once it has one is
// judged by the operator's own converge, before any cloud effect. The boundary
// is the constant's own: one release below is refused, the constant and one
// above pass, a base that is not a release only warns, and no base at all
// passes.

// TestRunRefusesWorkflowABOnAnOlderBaseImage is workflowABSince's launch gate,
// on a checkout the run reads the file from: the judge is the workflow's build
// record, as it is for every other per-workflow image gate (checkImageSince),
// and the boundary is the constant's own. The refusal names the workflow's key
// and not the task's, which carries no ab block at all here.

// TestRunRefusesANullWorkflowABBlockOnAnOlderBaseImage: `ab:` with nothing
// under it writes the key and decodes to no block at all, so the gate has to
// judge the key and not the block it holds — an older runner's KnownFields
// reader refuses the whole file either way, and a gate that read Workflow.AB
// alone would launch a run that dies at bootstrap on a line the operator did
// write (TestRunRefusesANullGovernanceBlockOnAnOlderBaseImage's case, on this
// key).

// TestWorkflowABNamesReadTheKeyNotTheBlock: the presence of the key is the
// question the gates ask, and the text answers it where the decoded block
// cannot — an explicit null (`ab:`, `ab: null`, `ab: ~`) is one line to a
// runner older than workflowABSince, exactly as setsSecurity's null is to a
// runner older than securitySince. The three spellings resolve to no block at
// all, and every one of them is still named by workflowABNames and warned about
// by workflowABImageWarnings.

// validateWorkflowAB runs fugaro validate on a repository file whose workflows:
// block is workflows, in a directory that is no checkout and has no project
// config: the file's own key is all this judges. It is validateGrades' shape for
// this key, and the file is minimal otherwise so the arm's warning is the one
// read back.
func validateWorkflowAB(t *testing.T, workflows string) (validateOutput, error) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: example\ngit: { provider: github }\n" +
		"agent: {}\nworkflows:\n" + workflows})
	out, _, err := execute(t, "validate", "--json", filepath.Join(dir, "fugaro.yaml"))
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	return doc, err
}

// TestValidateWarnsThatWorkflowABNeedsEveryJobImage: the file is valid — the
// skew is the installation's, not the file's — so validate warns rather than
// refusing, the shape triageImageWarnings has, and names both ways to move an
// image. Each workflow that writes a block is warned about by its own key, and a
// file that writes none is warned about nothing. An ask that is not a review
// level is a Problem and not a warning, which is the other half: the key is
// admitted, its value is still held to the vocabulary.
