package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// governanceSkewLayer is a project layer that writes a top-level governance:
// block, parsed the way repoEngine's resolution parses one.
func governanceSkewLayer(t *testing.T) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\ngovernance: { review_ratio: 20 }\n"),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

// layerWithGovernance is testProjectLayer with extra taken as a top-level
// governance: block: unlike defaults.rigor the layer file gives the block the
// root, because it is a policy the project sets for all its repositories
// rather than a default a branch may replace.
func layerWithGovernance(extra string) string {
	return strings.Replace(testProjectLayer, "gcp_project: proj-1234\n", "gcp_project: proj-1234\n"+extra, 1)
}

// TestUpdateRepoRefusesGovernanceOnOlderBaseImage is governanceSince's gate,
// the same shape as rigorSince's
// (TestUpdateRepoRefusesRigorOnOlderBaseImage): the governance: block is
// decoded strictly by every release, so a runner older than the release that
// reads it dies at bootstrap on the key, and fugaro update --repo refuses to
// deploy a job that would. The boundary is the constant's own: one release
// below is refused, the constant and one above pass, a base that is not a
// release only warns, and no base at all passes.
//
// The repository's half is the key being written (RepoGovernanceSet), not the
// block being set: `governance:` with nothing under it is a line an older
// runner's KnownFields decoder refuses, so it is refused here too, while a file
// that writes no key at all asks nothing of the image.

// TestGovernanceSkewNamesTheLayerThatWroteIt: the subject names what wrote the
// key, because the fix differs. A repository's governance: block is the
// repository's to remove; the project layer's is read by every repository of
// the project, and its refusal says so, since every repository whose job image
// is older breaks the same way. The layer's key is the top-level one: a refusal
// that sent its operator to defaults.governance would name a line their file
// cannot carry.

// TestRepoEngineRefusesGovernanceOnAnOlderBaseImage is the gate at its call
// site, before the plan or the apply, for both places the key can be written:
// the repository's own fugaro.yaml, and the project layer the checkout resolves
// over (the file:// bucket findLayer reads, as the cascade's layer test does).

// TestGovernanceSinceIsTheReleaseTheChecklistNames holds governanceSince to
// the reader that states its number: docs/release.md's Before-you-tag bullet.

// TestGovernanceSinceIsTheReleaseGovernanceShipsIn pins the constant to the
// release the governance block ships in. It is written out because the reader
// above moves with it and stays green at any number.

// TestRunRefusesGovernanceOnAnOlderBaseImage is governanceSince's launch gate:
// the judge is the workflow's build record, as it is for every other
// per-workflow image gate (checkImageSince). One release below the constant is
// refused on the governance: block, which is this gate's own boundary.
//
// The pass side of the boundary is the identity floor now, not
// governanceSince's successor: every launch asks the installation's service
// for its ticket (LM18), so no image below identitySince launches at all, and
// the only image that can carry a governance: block into a run is one that
// clears both releases. identitySince is the later of the two.

// TestRunRefusesANullGovernanceBlockOnAnOlderBaseImage: `governance:` with
// nothing under it writes the key and decodes to no block at all, so the gate
// has to judge the key and not the value — an older runner's KnownFields reader
// refuses the whole file either way, and a gate that read Governance alone
// would launch a run that dies at bootstrap on a line the operator did write.

// TestRunRefusesTheLayersGovernanceOnAnOlderBaseImage: the other layer the key
// can come from is the project layer, and the subject says so — that block is
// the operator's to remove, and it breaks every repository of the project whose
// job image is older, while a repository's own file says nothing about it. The
// key named is the top-level one, not defaults.governance.

// TestRunRefusesBothGovernanceKeysOnAnOlderBaseImage is the launch arm where
// the repository's file and the project layer it resolves over both write the
// key: the refusal has to name both, because removing either one alone leaves
// the other behind and the run dies on it just the same. governanceSubject and
// governanceKnows' fromRepo && fromLayer branch is otherwise reached only
// through gateGovernance.

// TestGovernanceOnACoreImageWarns: the skew gate judges the job image's
// release, and this is the other half — a job image new enough to decode
// governance: whose runner is a core build reads the block and enforces
// nothing in it, so the launch says so. A warning and never a refusal: a core
// runner ignores the block (D522), so nothing about the launch breaks, and the
// statement is about what the image does with the block, not about a licence
// (D523). The judge is the job image's edition (R3), which the build record
// carries next to the base_ref the skew gate already reads.
func TestGovernanceOnACoreImageWarns(t *testing.T) {
	f := newCloudFixture(t)
	configSkewCheckout(t, f, configSkewPins(configSkewHead)+"governance: { review_ratio: 3 }\n"+configSkewWorkflow)
	writeEditionBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releasePolicy, EditionCore)
	_, errOut, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatalf("a core job image must be warned about, never refused: %v", err)
	}
	for _, want := range []string{
		"the job image of acme/other workflow svc is a core build of fugaro",
		"reads the governance: block and ignores it",
		imageGateRemedy,
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr %q lacks %q", errOut, want)
		}
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the run launched", n)
	}
}

// TestTaggedImageFromAnUntaggedLauncherDoesNotWarn: the edition a launch
// judges is the JOB IMAGE's, never the launcher's (R3): governance is enforced
// by the fugaro inside the job, so a core CLI built from source that launches
// onto a tagged image has governance enforced and nothing to say about it. The
// launcher in this test is the test binary, which is core.
func TestTaggedImageFromAnUntaggedLauncherDoesNotWarn(t *testing.T) {
	if Edition() != EditionCore {
		t.Fatalf("this test's launcher is %q, so it cannot be the untagged one", Edition())
	}
	f := newCloudFixture(t)
	configSkewCheckout(t, f, configSkewHead+"governance: { review_ratio: 3 }\n"+configSkewWorkflow)
	writeEditionBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releasePolicy, EditionEE)
	_, errOut, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatalf("a launch onto a tagged image must not be refused: %v", err)
	}
	if strings.Contains(errOut, "core build of fugaro") {
		t.Errorf("stderr %q warns about an image whose runner enforces the block", errOut)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the run launched", n)
	}
}

// TestGovernanceOnAnOldImageStillRefuses: the edition half is a warning and
// never a substitute for the refusal. An image older than governanceSince dies
// at bootstrap on the key, so it is refused whatever its record says about its
// edition — and no warning is printed beside a refusal, since nothing was
// launched and there is no run whose behaviour to describe.

// TestTierOnACoreImageWarns: a task's tier is decoded and ignored by a core
// runner exactly as the governance: block is (D522), so a --tier launch onto a
// core image says so too — judged at the same call site, which is why run.go
// needs no change (the tier's own release gate is untouched: this image is a
// current release, so nothing refuses). A launch that asks for no tier on the
// same image says nothing: the warning is about what the run asks for. Neither
// does an image that gate refuses, which is the last two cases here.

// TestCurrentReleaseImageWithNoEditionDoesNotWarn: the edition gate warns about
// one record only — the one that says core. A record written without an edition
// (one from before the field existed, or a hand-written one) is unknown, and an
// unknown image is warned about nothing (design ee-boundary-moves §7, which is
// what every --image-source mirror looks like too). The image is a current
// release, so the skew half says nothing either: a run of this file onto it
// carries no edition sentence on stderr, and validate's only stderr is the skew
// statement about the file, which prints whether or not an image can be judged
// — never an edition warning and never an unresolved note.

// TestValidateWarnsGovernanceOnACoreImage: validate holds no cloud env, so the
// edition half reads the records online, through the road every other command
// takes to an image from a checkout: the project config's client, the origin's
// slug, one read of the workflow's record (design §7). The file is valid
// whichever image it is built for, so this is a warning, and the skew half of
// the same sentence still prints beside it.
//
// --offline makes no such read — the flag promises the command reads neither
// the runs bucket nor the published policy — so the edition is unknown and
// validate says so instead of passing a file whose block needs enforcing as
// though it had looked; the skew half prints there too.

// editionFixSelectConfig, editionFixCheckout, editionFixOriginSlug and
// editionFixBucket are the fixes the four online edition-unresolved notes name
// (editionUnresolved in validate.go), each in the words
// plugin/skills/setup/reference/validation.md promises them in.
const (
	editionFixSelectConfig = "set $FUGARO_PROJECT or $FUGARO_CONFIG, or run fugaro setup to create this project's config"
	editionFixCheckout     = "run validate in the repository's own checkout"
	editionFixOriginSlug   = "run validate in the checkout whose origin names the repository"
	editionFixBucket       = "check that this machine's credentials can read the installation's runs bucket"
)

// TestValidateNamesTheFixInAnEditionUnresolvedNote pins the promise
// plugin/skills/setup/reference/validation.md makes for the online notes: a
// note that says the job images' edition is unresolved names the fix that
// would let the read happen, the way the --offline note names its flag. The
// read fails at four points — no project config selected for the file's
// project, a directory that is no checkout, an origin whose slug cannot be
// resolved, a runs bucket that cannot be opened — and each has its own
// sentence for the operator to follow, so a note that stopped at "unresolved"
// would leave a file whose governance: block needs enforcing for a reason
// nobody could act on.
//
// It is the note's own wording that is pinned, not just the state: the note is
// the only thing this command can offer in each of these cases.
func TestValidateNamesTheFixInAnEditionUnresolvedNote(t *testing.T) {
	for _, tc := range []struct {
		what string
		run  func(t *testing.T) validateOutput
		fix  string
	}{
		{
			what: "no project config is selected for the file's project",
			run: func(t *testing.T) validateOutput {
				// validateGovernance isolates the project configs and judges a
				// file outside its own project's config: nothing is selected,
				// and the read cannot start.
				doc, _ := validateGovernance(t, "governance: { review_ratio: 3 }\n")
				return doc
			},
			fix: editionFixSelectConfig,
		},
		{
			what: "the directory is no checkout",
			run: func(t *testing.T) validateOutput {
				editionProjectConfig(t, "", "")
				t.Chdir(t.TempDir())
				return validateEditionDoc(t, editionRepoFile(t, "aurora"))
			},
			fix: editionFixCheckout,
		},
		{
			what: "the origin's slug cannot be resolved",
			run: func(t *testing.T) validateOutput {
				// The local config and the checkout disagree about the
				// provider, which is the resolution failing with something to
				// say rather than no checkout at all.
				editionProjectConfig(t, "  acme/other: { provider: bitbucket, base_branch: main }\n", "")
				return validateEditionDoc(t, editionCheckout(t, "acme/other", "github"))
			},
			fix: editionFixOriginSlug,
		},
		{
			what: "the runs bucket cannot be opened",
			run: func(t *testing.T) validateOutput {
				editionProjectConfig(t, "  acme/other: { provider: github, base_branch: main }\n", "ftp://bucket")
				return validateEditionDoc(t, editionCheckout(t, "acme/other", "github"))
			},
			fix: editionFixBucket,
		},
	} {
		t.Run(tc.what, func(t *testing.T) {
			doc := tc.run(t)
			note := editionNote(doc)
			if note == "" {
				t.Fatalf("no edition-unresolved note, and the read cannot have happened: %+v", doc.Notes)
			}
			if !strings.HasSuffix(note, "; "+tc.fix) {
				t.Errorf("the note %q does not end in the fix %q", note, tc.fix)
			}
		})
	}
}

// editionNote is the note's message, or "" when the command wrote none.
func editionNote(doc validateOutput) string {
	for _, n := range doc.Notes {
		if n.Path == "governance" && strings.Contains(n.Message, "the job images' edition unresolved") {
			return n.Message
		}
	}
	return ""
}

// editionProjectConfig writes a project config for aurora into a config
// directory of this test's own and selects it, so validate has a project to
// read the job images' records through. repos is the config's repos: block and
// bucket its bucket_url, either of which a case may write to make the read
// fail later than the last.
func editionProjectConfig(t *testing.T, repos, bucket string) {
	t.Helper()
	path := isolateProjects(t, t.TempDir())
	cfg := "version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: unused-bucket\n" +
		"user: someone@example.com\nmax_parallel: 2\nendpoints: { no_auth: true }\n"
	if bucket != "" {
		cfg += "bucket_url: " + bucket + "\n"
	}
	if repos != "" {
		cfg += "repos:\n" + repos
	}
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

// editionRepoFile is a repository file that writes a governance: block — the
// key that makes the edition of the job images worth reading — naming project,
// in a directory of its own.
func editionRepoFile(t *testing.T, project string) string {
	t.Helper()
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: " + project + "\n" +
		"git: { provider: github, base_branch: main }\nagent: { auth: api-key }\n" +
		"governance: { review_ratio: 3 }\n" +
		"workflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"})
	return filepath.Join(dir, "fugaro.yaml")
}

// editionCheckout makes the working directory a checkout whose origin names
// repo and whose file names github as the provider, and returns the file's
// path. provider is what the checkout claims, so a local config that says
// otherwise is the slug resolution failing.
func editionCheckout(t *testing.T, repo, provider string) string {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:"+repo+".git")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: aurora\n" +
		"git: { provider: " + provider + ", base_branch: main }\nagent: { auth: api-key }\n" +
		"governance: { review_ratio: 3 }\n" +
		"workflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"})
	t.Chdir(dir)
	return filepath.Join(dir, "fugaro.yaml")
}

// validateEditionDoc runs validate --json on path and decodes what it wrote.
// A file that carries problems still writes the document, and a note is never
// a problem, so the error is not the thing this reads.
func validateEditionDoc(t *testing.T, path string) validateOutput {
	t.Helper()
	out, _, _ := execute(t, "validate", "--json", path)
	var doc validateOutput
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("validate wrote %q: %v", out, err)
	}
	return doc
}

// TestRunDoesNotGateAFileThatWritesNoGovernance: the gate is the key's, so a
// repository that writes none is never held to governanceSince. The image is a
// current release for the launch's own sake (identitySince), which is the floor
// every launch clears now (LM18) and tells this gate's half of the refusal
// apart from it: nothing here is refused.
func TestRunDoesNotGateAFileThatWritesNoGovernance(t *testing.T) {
	f := newCloudFixture(t)
	configSkewCheckout(t, f, configSkewHead+configSkewWorkflow)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releasePolicy)
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
		t.Fatalf("a file that writes no governance: block must not be gated: %v", err)
	}
}

// validateGovernance runs fugaro validate on a repository file whose top level
// carries governanceLines, in a directory that is no checkout and has no
// project config: the file's own key is all this judges.
func validateGovernance(t *testing.T, governanceLines string) (validateOutput, error) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: example\ngit: { provider: github, base_branch: main }\nagent: { auth: api-key }\n" +
		governanceLines + "workflows:\n  app: { commands: { build: go build ./..., test: go test ./... } }\n"})
	out, _, err := execute(t, "validate", "--json", filepath.Join(dir, "fugaro.yaml"))
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	return doc, err
}

// TestValidateWarnsThatGovernanceNeedsEveryJobImage: the file is valid — the
// skew is the installation's, not the file's — so validate warns rather than
// refusing, the shape rigorImageWarnings has, and names both ways to move an
// image (the installation's base, and a workflow's own). An explicit null
// counts: it is the key an older runner refuses.

// TestValidateWarnsWhenTheProjectLayerSetsGovernance: the layer's key reaches
// every repository of the project, so validate says which of the two wrote it
// and that the fix is the layer's. The block named is the top-level one: the
// layer file has no defaults.governance to send its operator to.

// TestRunJudgesTheRefsGovernanceFileNotTheWorkingTree: the judge is the file the
// run checks out, not the launcher's tree (cascadeRefConfig's own reason, which
// the auth read has always followed). The checkout below commits one document
// and leaves another in the working tree, once each way round.
