package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// The cloud diagnosis's pre-flight (T-TC1, D2401): the launch path's own
// judgement of the spec a diagnosis would launch, read without launching any
// of it.

const preflightRun = "20261116-150000-tc0a"

// preflightSpec is the task a cloud diagnosis would launch: a mode: artifact
// run of the repository the failed command ran in, carrying the recipe the
// tier's own launch names.
func preflightSpec() *task.Spec {
	return &task.Spec{Version: 1, RunID: preflightRun, Repo: "acme/app", Ref: "main",
		Workflow: "web", Task: "diagnose a failed run", Mode: recipe.ModeArtifact,
		Recipe: &task.Recipe{Name: "troubleshoot"}}
}

// preflightRepoYAML is the fixture repository's fugaro.yaml on the workflow a
// diagnosis is judged on: checkout: baked. The fixture publishes no profile, so
// the repository's provider has no shared job and the diagnosis keeps the
// per-repository job, whose derived image the image gates judge from its build
// record (checkImageSince). A baked workflow on a project that does serve the
// repository runs on a shared job instead, whose image is the catalog default
// or the installation's base image (projectJobImage), judged by that.
func preflightRepoYAML() string {
	return strings.Replace(projectJobRepoYAML, "checkout: clone", "checkout: baked", 1)
}

// preflightArtifactRecipe is the recipe text T-TC3 will ship as the catalog's
// troubleshoot entry, spelled as far as this task needs it: a mode: artifact
// recipe with a render step, so the render arm still judges it once T-TC11
// narrows that arm to the recipes that render.
const preflightArtifactRecipe = "version: 1\nname: troubleshoot\nmode: artifact\n" +
	"outputs: { globs: [out/*.md] }\nsteps:\n  - render: {}\n"

// preflightFixture is the installation a diagnosis is judged against: a
// checkout of acme/app on a baked workflow, the base image this release's, and
// the two facts the review-only variant's checks read — the credentials service
// published in the local config, and the installation's own record of that
// service at the release that admits the review job's own caller.
func preflightFixture(t *testing.T, mode string) *launchBudgetFixture {
	t.Helper()
	f := newLaunchBudget(t, mode)
	f.appendConfig(t, "base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:"+nodeRelease+" }\n")
	isolateState(t)
	writeInstallationServiceImage(t, os.Getenv("XDG_STATE_HOME"), initProject, reviewAdmissionSince)
	projectJobCheckoutYAML(t, preflightRepoYAML())
	return f
}

// preflightSlug is the slug the launcher stores a repository's runs under: the
// fixture's own derivation, so a case that launches the Bitbucket repository
// names the same slug the launch would.
func preflightSlug(repo string) string {
	if repo == proxiedRepo {
		return mustSlug("bitbucket", repo)
	}
	return mustSlug("github", repo)
}

// preflight runs the pre-flight once over the fixture's own environment.
func runPreflight(t *testing.T, f *launchBudgetFixture, spec *task.Spec) error {
	t.Helper()
	env := fileEnv(t, f.cloudFixture)
	slug := preflightSlug(spec.Repo)
	return troubleshootLaunchPath(context.Background(), env, &runOptions{repo: spec.Repo}, slug,
		runstore.Open(env.bucket.Bucket, slug, spec.RunID), spec)
}

// preflightRuns is the fixture's runs bucket, the directory bucketTree walks.
func preflightRuns(f *cloudFixture) string { return filepath.Join(f.dir, "runs") }

// TestTroubleshootPreflightRefusesWhatTheLaunchRefuses is T-TC1's red step: a
// case per gate, each breaking one fact of a healthy installation and asserting
// that the gate's own sentence comes back. Every case fails while the block is
// not called, because the pre-flight then returns nil for a launch the launch
// itself would refuse.
//
// The last five cases are the checks the launch's own block does not carry for
// this spec: the review-only variant's image and the installation's admission
// of it sit inside `if spec.Mode == recipe.ModeReview`, which a mode: artifact
// spec never enters, and the three checks only checkReviewLaunch makes are in
// no block at all.

// TestTroubleshootPreflightRefusesAnImageThatCannotRunTheStep is T-TC6's red
// step: the diagnose step is a step kind no job image older than diagnoseSince
// knows, and the tier's launch runs the catalog recipe that holds it, so the
// runner of such an image refuses the whole recipe at bootstrap — after the
// container was started and the bundle uploaded — rather than skipping the
// step. The pre-flight refuses the diagnosis at the person's terminal instead,
// naming the release that carries the step and the update that brings the
// image to it (F18, D2401).
//
// The boundary is the constant's own, on both judges the launch has: one
// release below it is refused, the constant itself is admitted, and a base
// image that is not a release is not judged at all — the rule every gate here
// takes for an image whose runner cannot be shown.

// TestTroubleshootPreflightLaunchesNothing: the judgement is reads alone. No
// job is asked for, no execution exists, no token is minted and not one object
// of the runs bucket is written or removed — which is what lets the tier be
// reached before a person has spent anything on it.
func TestTroubleshootPreflightLaunchesNothing(t *testing.T) {
	f := preflightFixture(t, "off")
	f.appendConfig(t, "credentials_service: { url: "+credentialsServiceFixtureURL+" }\n")
	before := bucketTree(t, preflightRuns(f.cloudFixture))
	spec := preflightSpec()
	if err := runPreflight(t, f, spec); err != nil {
		t.Fatalf("the pre-flight refused a healthy installation: %v", err)
	}
	if calls := f.run.RunRequests(); len(calls) != 0 {
		t.Fatalf("the pre-flight asked the backend to start %d jobs: %+v", len(calls), calls)
	}
	if execs := f.run.Executions(); len(execs) != 0 {
		t.Fatalf("the pre-flight started %d executions: %v", len(execs), execs)
	}
	if signs := f.iam.SignCalls(); len(signs) != 0 {
		t.Fatalf("the pre-flight minted a budget token: %+v", signs)
	}
	if after := bucketTree(t, preflightRuns(f.cloudFixture)); !slices.Equal(before, after) {
		t.Errorf("the pre-flight changed the runs bucket:\nbefore: %v\nafter:  %v", before, after)
	}
}

// removeBucketFile deletes one object from the fixture's file:// runs bucket.
func removeBucketFile(t *testing.T, f *cloudFixture, key string) {
	t.Helper()
	path := filepath.Join(f.dir, "runs", filepath.FromSlash(key))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// The cloud tier's decline (T-TC2, D2401): the one line a person reads when the
// cloud diagnosis is the tier that declined, and the tier the document records
// for what is left.

// TestTroubleshootDeclineNamesTheTierAndTheReason: the line says which tier
// declined, carries the gate's reason, and says what follows it. The value the
// document's tier field carries is pinned here as well: a reader outside this
// binary (the console, the history) tells the tiers apart by it, so it is a word
// that cannot drift.
func TestTroubleshootDeclineNamesTheTierAndTheReason(t *testing.T) {
	reason := errors.New("the launch path refused it: the job image is older than the published policy")
	line := troubleshootDeclineCloud(reason)
	for _, want := range []string{
		"the cloud diagnosis is not available",
		reason.Error(),
		"evidence follows",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("the decline does not say %q: %q", want, line)
		}
	}
	if troubleshootTierEvidence != "evidence" {
		t.Errorf("the tier the document records for a declined cloud diagnosis is %q, want %q", troubleshootTierEvidence, "evidence")
	}
}

// TestTroubleshootDeclineKeepsTheGateSentence: the reason is the gate's own
// sentence, quoted and not reworded. A stale job image's refusal is read out of
// the pre-flight itself, so the two are tied together: whatever the gate says —
// the command that fixes it among it — is what a person reads, and a paraphrase
// here would fail the moment the gate's wording moved.
func TestTroubleshootDeclineKeepsTheGateSentence(t *testing.T) {
	f := preflightFixture(t, "off")
	f.appendConfig(t, "credentials_service: { url: "+credentialsServiceFixtureURL+" }\n")
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.1.0")
	err := runPreflight(t, f, preflightSpec())
	if err == nil {
		t.Fatal("the pre-flight admitted a stale job image")
	}
	line := troubleshootDeclineCloud(err)
	if !strings.Contains(line, err.Error()) {
		t.Fatalf("the decline reworded the gate's sentence:\ngate:    %v\ndecline: %s", err, line)
	}
	for _, fix := range []string{"fugaro update", "in your own terminal window"} {
		if !strings.Contains(line, fix) {
			t.Errorf("the fix the gate names does not survive verbatim, %q is not in: %s", fix, line)
		}
	}
}

// TestTroubleshootDeclinePrintsOneLine: the whole decline is one line, so that
// no terminal wraps a newline into a second sentence of its own. A reason that
// carries a newline is the case that matters — a gate sentence is one line
// today, and the decline must not be the thing that hands the printer two.
func TestTroubleshootDeclinePrintsOneLine(t *testing.T) {
	line := troubleshootDeclineCloud(errors.New("the launch path refused it\nand this is a second line nobody wrote"))
	if strings.ContainsAny(line, "\r\n") {
		t.Fatalf("the decline is more than one line: %q", line)
	}
	if !strings.Contains(line, "the launch path refused it") {
		t.Fatalf("the decline dropped the reason: %q", line)
	}
}
