package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// rigorSkewLayer is a project layer that writes defaults.rigor, parsed the way
// repoEngine's resolution parses one.
func rigorSkewLayer(t *testing.T) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n  rigor: { default: critical }\n"),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

// TestUpdateRepoRefusesRigorOnOlderBaseImage is rigorSince's gate, the same
// shape as cascadeSince's (TestInitRepoRefusesCascadeOnOlderBaseImage): the
// rigor: block and defaults.rigor are decoded strictly by every release, so a
// runner older than the release that reads them dies at bootstrap on the key,
// and fugaro update --repo refuses to deploy a job that would. The boundary is
// the constant's own: one release below is refused, the constant and one above
// pass, a base that is not a release only warns, and no base at all passes.
//
// The repository's half is the key being written (RepoRigorSet), not the block
// being set: `rigor:` with nothing under it is a line an older runner's
// KnownFields decoder refuses, so it is refused here too, while a file that
// writes no key at all asks nothing of the image.

// TestRigorSkewNamesTheLayerThatWroteIt: the subject names what wrote the
// key, because the fix differs. A repository's rigor: block is the
// repository's to remove; defaults.rigor in the project layer is read by every
// repository of the project, and its refusal says so, since every repository
// whose job image is older breaks the same way.

// TestRepoEngineRefusesRigorOnAnOlderBaseImage is the gate at its call site,
// before the plan or the apply, for both places the key can be written: the
// repository's own fugaro.yaml, and the project layer the checkout resolves
// over (the file:// bucket findLayer reads, as the cascade's layer test does).

// TestRigorSinceIsTheReleaseTheChecklistAndSchemasName holds rigorSince to the
// three readers that state its number: docs/release.md's Before-you-tag bullet
// and the rigor descriptions of both schemas.

// TestRigorSinceIsTheReleaseRigorShipsIn pins the constant to the release the
// rigor modes ship in. It is written out because the readers above move
// together and stay green with each other at any number.

// configSkewHead and configSkewWorkflow are the repository file the config-key
// launch tests below check out — rigor_skew_test.go's and
// governance_skew_test.go's alike: the workflow svc, whose job the fixture
// has.
const (
	configSkewHead     = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nagent: {}\n"
	configSkewWorkflow = "workflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"
)

// configSkewPins is a configSkewHead whose agent names the three role models,
// for the tests that validate the file with the project's own config in reach:
// the price rules hold in every mode (AB3, D3020), so a file that names no
// model is refused there.
func configSkewPins(head string) string {
	return strings.Replace(head, "agent: {}",
		"agent: { model: claude-sonnet-5-5, models: { background: claude-haiku-4-5 } }", 1)
}

// configSkewCheckout makes the working directory a checkout of acme/other whose
// fugaro.yaml is repoYAML, committed at the ref a launch of it resolves
// (configSkewHead's git.base_branch: develop), and returns the directory.
//
// The commit is the point: both config-key source reads' judge
// (rigorLaunchSources, governanceLaunchSources) is the file the run
// checks out rather than the launcher's working tree (cascadeRefConfig), and a
// checkout with nothing committed leaves readFugaroYAMLAtRef failing, so every
// test that used one fell back to checkoutConfig and exercised the ref read
// nowhere.
func configSkewCheckout(t *testing.T, f *cloudFixture, repoYAML string) string {
	t.Helper()
	testutil.IsolateGit(t)
	f.run.AddJob(gcp.JobName(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	body := anchoredText(repoYAML)
	// The launch reads the committed file, which may decide no model (D3237):
	// the pins it names are the layer's, published below.
	committed, _ := testutil.TakeFilePins(body, config.LiftedKeyPaths())
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": committed, "build.sh": "true\n", "test.sh": "true\n"})
	// The fixture layer prices the run — its agent block names the three roles
	// (S1, D3237: a repository's file may decide no model) — and carries no
	// other lifted key. The keys these tests write in the file are not
	// published with it: a launch gate names the source that wrote one, and a
	// key written in both places is named as both, where a test asserts the
	// file's own (RepoVisionSet and its four siblings read the file as written,
	// so the file's side of the gate is what these tests are about).
	if pinsLayer(body) != "" {
		publishedLayer(t, f, testProjectLayer)
	}
	commitRef(t, dir, "develop")
	commitCheckoutRefs(t, dir)
	t.Chdir(dir)
	return dir
}

// commitRef commits everything in dir and points refs/remotes/origin/<ref> at
// the commit, the ref a launch resolves when no --ref is given and the local
// config registers none: checkoutFugaroYAMLAtRef's first candidate.
func commitRef(t *testing.T, dir, ref string) {
	t.Helper()
	testutil.Git(t, dir, "add", "-A")
	// A checkout helper that committed already (commitCheckoutRefs) leaves
	// nothing staged, and the ref still has to move: an empty commit is what
	// that helper makes too.
	testutil.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "the ref's files")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/"+ref, "HEAD")
}

// TestRunRefusesRigorOnAnOlderBaseImage is rigorSince's launch gate, which
// 0.11.0 shipped without: only fugaro update --repo judged the key (the
// release note's own known limitation), so a launch from a repository whose
// file writes a rigor: block onto a job image older than rigorSince was
// deployed and then died at bootstrap, on a key nobody could do anything about
// any more. The judge is the workflow's build record, as it is for every other
// per-workflow image gate (checkImageSince), and the boundary is the
// constant's own: one release below is refused, the constant and one above
// pass.

// TestRunRefusesANullRigorBlockOnAnOlderBaseImage: `rigor:` with nothing under
// it writes the key and decodes to no block at all, so the gate has to judge
// the key and not the value — an older runner's KnownFields reader refuses the
// whole file either way, and a gate that read RepoRigor alone would launch a
// run that dies at bootstrap on a line the operator did write.

// TestRunRefusesTheLayersRigorOnAnOlderBaseImage: the other layer the key can
// come from is the project layer, and the subject says so — that block is the
// operator's to remove, and it breaks every repository of the project whose
// job image is older, while a repository's own file says nothing about it.

// TestRunDoesNotGateAFileThatWritesNoRigor: the gate is the key's, so a
// repository that writes none is never held to rigorSince — the same shape the
// title gate has (a launch with no --title carries no field to refuse).

// TestRunJudgesTheRefsFileNotTheWorkingTree: the judge is the file the run
// checks out, not the launcher's tree (cascadeRefConfig's own reason, which the
// auth read has always followed). The checkout below commits one document and
// leaves another in the working tree, once each way round: a gate that read the
// tree would refuse a run that carries no rigor at all, and launch one that
// dies at bootstrap on the key.

// validateRigor runs fugaro validate on a repository file whose top level
// carries rigorLines, in a directory that is no checkout and has no project
// config: the file's own key is all this judges.
func validateRigor(t *testing.T, rigorLines string) (validateOutput, error) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: example\ngit: { provider: github, base_branch: main }\nagent: {}\n" +
		rigorLines + "workflows:\n  app: { commands: { build: go build ./..., test: go test ./... } }\n"})
	out, _, err := execute(t, "validate", "--json", filepath.Join(dir, "fugaro.yaml"))
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	return doc, err
}

// TestValidateWarnsThatRigorNeedsEveryJobImage: the file is valid — the skew is
// the installation's, not the file's — so validate warns rather than refusing,
// the shape usesProfiles' profile warning and cloneWorkflowWarnings have, and
// names both ways to move an image (the installation's base, and a workflow's
// own). An explicit null counts: it is the key an older runner refuses.

// TestValidateWarnsWhenTheProjectLayerSetsRigor: the layer's key reaches every
// repository of the project, so validate says which of the two wrote it and
// that the fix is the layer's.

// spellingSkewLayer is a project layer whose rigor block carries one area rule
// written with this release's key, parsed the way repoEngine's resolution
// parses one.
func spellingSkewLayer(t *testing.T) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n  rigor:\n    areas:\n      - {name: db, match: \"db/*\", level: pro}\n"),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

// TestUpdateRepoRefusesTheNewRigorSpellingsOnAnOlderBaseImage is
// rigorSpellingSince's gate, the shape rigorSince's is and for a break that
// gate cannot see: the rigor: key is 0.11.0's and passes every installation
// newer than it, while the two spellings this release adds to that key — an
// area rule's `level:` and the scalar `rigor:` shorthand — are refused at
// bootstrap by every runner older than this release ("field level not found in
// type rigor.Area", "cannot unmarshal !!str into config.Rigor"). The boundary
// is the constant's own: one release below is refused, the constant and one
// above pass, a base that is not a release only warns, and no base at all
// passes.

// TestRigorSpellingSkewNamesTheFileThatWroteIt: the refusal names which file
// wrote which spelling, because the cure differs — the repository's own lines
// are the repository's to rewrite, while the layer's area key is read by every
// repository of the project and only its operator can remove it. The cure it
// names is the spelling every release reads, never the release, which the gate
// cannot move for a file an older image reads.

// TestRepoEngineRefusesTheNewRigorSpellingsOnAnOlderBaseImage is the gate at
// its call site, before the plan or the apply, for both places a spelling can
// be written: the repository's own fugaro.yaml (the scalar shorthand, which
// the lift leaves there) and the project layer the checkout resolves over (the
// area key, which S1 lifts out of the file — D3237, R2).
// The base image is one release below the constant and still newer than
// rigorSince, which is the whole point: the rigor: key gate above passes it.

// TestRunRefusesTheNewRigorSpellingsOnAnOlderBaseImage is the launch's half of
// the same gate, judged on the workflow's build record as every other
// per-workflow image gate is: without it a launch from a checkout whose file
// writes either spelling starts a paid job that dies at bootstrap. A file that
// writes the released key on the same image still launches.
//
// The area key's half is the project layer's (S1, D3237: rigor.areas is lifted
// out of a repository's file, so a file writing it reports nothing and the
// layer is where the spelling is judged — R2); the shorthand is not lifted and
// is still the file's.

// TestRigorSpellingSinceHasAReleaseBullet: rigorSpellingSince names the release
// that ships the two spellings, and that release is not tagged yet, so
// docs/release.md's Before-you-tag list is where a release verifies it against
// the tag actually cut.

// TestRigorSpellingSinceIsNotAheadOfTheReleaseThatShipsIt: the release that
// ships the spellings is this tree's own release or the one the stream makes
// next (one name per minor, and a hotfix is never merged back), and a constant
// above THAT refuses update --repo and every launch on installations whose base
// image is the release that ships it. The direction below it — a constant
// naming an older release, which admits a file an older image dies on — is
// what the bullet above is verified against at the tag actually cut.
