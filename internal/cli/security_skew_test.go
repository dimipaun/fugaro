package cli

//fugaro:labels security

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// securitySkewBlock is the block the tests here write: one row of the seven-
// value vocabulary SC7 validates, at the key an older runner's decoder refuses
// whatever it holds.
const securitySkewBlock = "security:\n  patterns:\n    - { name: payments, match: \"internal/payments/**\", category: credentials }\n"

// securitySkewLayer is a project layer that writes a top-level security:
// block, parsed the way repoEngine's resolution parses one.
func securitySkewLayer(t *testing.T) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\nsecurity: { patterns: [ { name: payments, match: \"internal/payments/**\", category: credentials } ], always_level_3: true }\n"),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

// layerWithSecurity is testProjectLayer with extra taken as a top-level
// security: block: the layer file gives the block the root (D1501), because it
// is a policy the project sets for all its repositories rather than a default a
// branch may replace.
func layerWithSecurity(extra string) string {
	return strings.Replace(testProjectLayer, "gcp_project: proj-1234\n", "gcp_project: proj-1234\n"+extra, 1)
}

// TestRunRefusesSecurityOnAnOlderBaseImage is securitySince's launch gate for a
// workflow whose job image is a derived one: a repository whose fugaro.yaml
// writes the security: block onto a job image older than the release that reads
// it is refused before the task is written, rather than deployed to die at
// bootstrap on a key nobody can do anything about any more. The judge is the
// workflow's build record, as it is for every other per-workflow image gate
// (checkImageSince), and the boundary is the constant's own: one release below
// is refused, the constant and one above pass.

// TestRunRefusesAnEmptySecurityBlockOnAnOlderBaseImage: the gate judges the key
// being written and not the rows it holds. `security: {}` decodes to a block
// with no patterns and an explicit `security:` decodes to no block at all, and
// both are lines an older runner's KnownFields decoder refuses exactly like a
// full list — so a gate that read the resolved block would launch a run that
// dies at bootstrap on a line the operator did write.

// TestRunDoesNotGateAFileThatWritesNoSecurity: the gate is the key's, so a
// repository that writes none is never held to securitySince — the shape the
// title gate has (a launch with no --title carries no field to refuse). The
// image here is one release below the constant, so a gate that fired on
// anything but the key would refuse this launch.

// TestRunJudgesTheRefsSecurityFileNotTheWorkingTree: the judge is the file the
// run checks out, not the launcher's tree (cascadeRefConfig's own reason, which
// the auth read has always followed). The checkout below commits one document
// and leaves another in the working tree, once each way round.

// TestRunRefusesTheLayersSecurityOnAnOlderBaseImage: the other file the key can
// be written in is the project layer, and the launch gate judges it too — the
// subject says so, because that block is the operator's to remove and breaks
// every repository of the project whose job image is older, while a
// repository's own file says nothing about it. The key named is the top-level
// one, not defaults.security.

// TestUpdateRepoRefusesSecurityOnOlderBaseImage is securitySince's gate at
// fugaro update --repo, the same shape as rigorSince's
// (TestUpdateRepoRefusesRigorOnOlderBaseImage): the key is decoded strictly by
// every release, so a runner older than the release that reads it dies at
// bootstrap on it, and update --repo refuses to deploy a job that would. The
// boundary is the constant's own: one release below is refused, the constant
// and one above pass, a base that is not a release only warns, and no base at
// all passes.
//
// Each half is the key being written — RepoSecuritySet for the repository's
// file, SetsSecurity for the layer's — and not the rows it holds: security: {}
// is the key absent to this release and an explicit null decodes to no block at
// all, while both are the same line to an older runner's decoder — a rows test
// deploys a job that dies at bootstrap on a line the operator did write.

// TestSecuritySkewNamesTheLayerThatWroteIt: the subject names which file wrote
// the key, because the fix differs. A repository's security: block is the
// repository's to remove; the project layer's is read by every repository of
// the project, and its refusal says so, since every repository whose job image
// is older breaks the same way. The layer's key is the top-level one: a refusal
// that sent its operator to defaults.security would name a line their file
// cannot carry.

// TestRepoEngineRefusesSecurityOnAnOlderBaseImage is gateSecurity at its call
// site in repoEngine, before the plan and before any apply — the half
// TestUpdateRepoRefusesSecurityOnOlderBaseImage cannot reach by calling the
// gate itself, where deleting the call in repoEngine would leave a green suite
// and an older base deploying a job that dies at bootstrap. Both places the key
// can be written are here, the repository's own fugaro.yaml and the project
// layer the checkout resolves over, the pair
// TestRepoEngineRefusesRigorOnAnOlderBaseImage has.

// validateSecurity runs fugaro validate on a repository file whose top level
// carries securityLines, in a directory that is no checkout and has no project
// config: the file's own key is all this judges. It is validateRigor's shape.
func validateSecurity(t *testing.T, securityLines string) (validateOutput, error) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: example\ngit: { provider: github, base_branch: main }\nagent: {}\n" +
		securityLines + "workflows:\n  app: { commands: { build: go build ./..., test: go test ./... } }\n"})
	out, _, err := execute(t, "validate", "--json", filepath.Join(dir, "fugaro.yaml"))
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	return doc, err
}

// TestValidateWarnsThatSecurityNeedsEveryJobImage: the file is valid — the skew
// is the installation's, not the file's — so validate warns rather than
// refusing, the shape rigorImageWarnings has, and names both ways to move an
// image (the installation's base, and a workflow's own). Every spelling of the
// key counts, since it is the key an older runner refuses, and a file that
// writes none is warned about nothing.

// TestValidateWarnsWhenTheProjectLayerSetsSecurity: the layer's key reaches
// every repository of the project, so validate says which of the two wrote it
// and that the fix is the layer's.

// TestSecuritySinceIsTheReleaseTheChecklistNames holds securitySince to
// docs/release.md's Before-you-tag bullet — the reader a release verifies the
// constant against the tag actually cut, the way every other *Since constant
// here has one.

// TestSecuritySinceIsTheReleaseSecurityShipsIn holds the constant to the
// release the security-classification slice is slotted for, which is the
// release jobsSince names: the checklist bullet is verified against the tag
// actually cut, and this is the value it is verified from.

// TestSecuritySchemasSayTheListInForceIsResolved (SC9, D1506, D1511): the two
// schemas' security: description is what an editor shows a person writing the
// key, and both said, until this change, that no run reads either half yet and
// that what a run matches and what `fugaro security paths` prints is still the
// engine's floor of 43 rows. The resolution is what made that false — a run,
// `fugaro security paths` and `fugaro doctor` read the one list in force — so a
// schema still saying the floor alone tells the person writing a row that their
// runs ignore it. The image gate's own sentence is the part of the old text
// that is still true, and both keep it.
//
// The same descriptions said the layer's always_level_3 arrives with a later
// release, which SC10 made false: the switch and the per-run request beside it
// are resolution inputs from 0.23.0 on, and the notWant list below holds the
// sentences they replace — "arrive with a later release" was already there and
// never matched, because the schemas wrote "arrives", so the drift stood while
// the pin passed.
//
// Mutation (verified, run and restored): the two descriptions' "no run reads
// either half yet: what a run matches, and what `fugaro security paths` prints,
// is still the engine's floor of 43 rows" put back, and this fails naming both
// files.
func TestSecuritySchemasSayTheListInForceIsResolved(t *testing.T) {
	for _, path := range []string{"schemas/fugaro.schema.json", "schemas/project-layer.schema.json"} {
		s := readDoc(t, path)
		for _, want := range []string{
			"the readers are what resolve them into the one list in force",
			"`fugaro security paths` prints it and `fugaro doctor` counts it",
			"a job image older than 0.22.0",
		} {
			if !strings.Contains(s, want) {
				t.Errorf("%s lacks %q: the description is what an editor shows a person writing the key, and the readers are what resolve the two layers into the one list in force", path, want)
			}
		}
		for _, notWant := range []string{
			"no run reads either half yet",
			"is still the engine's floor of 43 rows",
			"arrive with a later release",
			"arrive with later releases",
			"arrives with a later release",
			"no run reads it yet",
			"fugaro run has no per-run request",
		} {
			if strings.Contains(s, notWant) {
				t.Errorf("%s still says %q, which the resolution made false: a run, `fugaro security paths` and `fugaro doctor` read the one list in force", path, notWant)
			}
		}
	}
}
