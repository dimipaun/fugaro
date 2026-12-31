package cli

//fugaro:labels run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"
	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/skillset"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// release060 is the first release whose runner reads the project layer
// (layeredSince): the image the layer's own tests use for a job that never
// launches — the build spec (image_layer_test.go, which
// keeps this constant here) and doctor's read (doctor_layer_test.go). A
// fixture that *launches* names releaseIdentity instead: every launch of an
// installation with a database mints a budget token, and the gate that judges
// the image for the token (sealGate) is above this release (AB4, F7).
const release060 = "ghcr.io/dimipaun/fugaro-base:0.6.0"

// registerOtherLocally registers acme/other's provider and (implicit)
// workflow in the fixture's local config.
//
// Without it, resolveWorkflow and repoSlug cannot tell acme/other's workflow
// or git provider from a minimal anchored checkout (no workflows:, no
// git.provider:): both read them from the checkout's fugaro.yaml through
// checkoutConfig, which still calls plain config.Parse (no layer) and so
// fails closed on a minimal file. Task 10 ("every in-checkout command
// resolves through the seam") is what points checkoutConfig at the layer
// too, and is not part of this codebase yet; see the PR description. This
// helper routes around that gap with the local config's own, pre-existing
// repos: mechanism (the same one appSlug/acme-app already uses), so these
// tests still exercise embedProjectLayer itself, which always resolves the
// checkout's fugaro.yaml over the layer on its own.
func registerOtherLocally(t *testing.T, f *cloudFixture) {
	t.Helper()
	f.appendConfig(t, "  acme/other: { provider: github, base_branch: main, workflows: ["+config.ImplicitWorkflow+"] }\n")
}

func TestRunEmbedsTheProjectLayer(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, releaseIdentity)
	// file:// buckets always report generation 0 (internal/blobx), which
	// would let a bug that always embeds 0 pass unnoticed (M9): layerRead is
	// patched to report a distinct generation, the real bytes untouched.
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(ctx context.Context, b *blobx.Bucket) ([]byte, int64, error) {
		data, _, err := read(ctx, b)
		return data, 7, err
	}
	out, errOut, err := execute(t, "run", "--json", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatal(err)
	}
	pl := readSpecOf(t, f, mustSlug("github", "acme/other"), "20261008-100000-abcd").ProjectLayer
	if pl == nil || pl.SHA256 != config.LayerSum([]byte(testProjectLayer)) || pl.YAML != testProjectLayer || pl.Generation != 7 {
		t.Fatalf("task project_layer = %+v", pl)
	}
	for _, want := range []string{"project layer: aurora generation 7", "commands: from template svc (build, test; project layer generation 7)"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr %q lacks %q", errOut, want)
		}
	}
	var res launchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.ProjectLayer == nil || res.ProjectLayer.SHA256 != config.LayerSum([]byte(testProjectLayer)) || res.ProjectLayer.Generation != 7 {
		t.Fatalf("--json project_layer = %+v", res.ProjectLayer)
	}
}

// Review fix (1), mutation M5: the launch line used to check only
// workflows.<w>.commands.test, so a template that sets only commands.build
// (or only commands.rerun_failed) ran shell from the bucket with zero
// announcement. The repository here keeps its own commands.test (overriding
// the template's), so the only run-time key the template actually supplies is
// build.
func TestRunAnnouncesABuildOnlyTemplate(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	layer := strings.Replace(testProjectLayer, "commands: { build: sh build.sh, test: sh test.sh }", "commands: { build: sh build.sh }", 1)
	if layer == testProjectLayer {
		t.Fatal("testProjectLayer's template commands line changed shape")
	}
	publishedLayer(t, f, layer)
	layerCheckout(t, f, minimalAnchored+"workflows:\n  svc: { template: svc, commands: { test: sh test.sh } }\n")
	f.run.AddJob(testutil.JobNamed(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
	f.appendConfig(t, "  acme/other: { provider: github, base_branch: main, workflows: [svc] }\n")
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releaseIdentity)
	_, errOut, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "commands: from template svc (build; project layer generation") {
		t.Errorf("stderr %q lacks the build-only announcement", errOut)
	}
	if strings.Contains(errOut, "(build, test;") || strings.Contains(errOut, "(test;") {
		t.Errorf("stderr %q wrongly folds in commands.test, which the repository overrides", errOut)
	}
}

// Merge of base kind task 9 (commands.lint/commands.fix, generic-tool Task
// 9) into the layered-config work: layerAnnounceKeys originally listed only
// the run-time keys that existed when it was written (build, test,
// rerun_failed), so a template whose only run-time key is commands.lint ran
// shell from the bucket with zero announcement, the exact gap
// TestRunAnnouncesABuildOnlyTemplate above pins for commands.build.
func TestRunAnnouncesALintOnlyTemplate(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	layer := strings.Replace(testProjectLayer, "commands: { build: sh build.sh, test: sh test.sh }", "commands: { lint: sh lint.sh }", 1)
	if layer == testProjectLayer {
		t.Fatal("testProjectLayer's template commands line changed shape")
	}
	publishedLayer(t, f, layer)
	layerCheckout(t, f, minimalAnchored+"workflows:\n  svc: { template: svc, commands: { build: sh build.sh, test: sh test.sh } }\n")
	f.run.AddJob(testutil.JobNamed(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
	f.appendConfig(t, "  acme/other: { provider: github, base_branch: main, workflows: [svc] }\n")
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releaseIdentity)
	_, errOut, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "commands: from template svc (lint; project layer generation") {
		t.Errorf("stderr %q lacks the lint-only announcement", errOut)
	}
}

func TestRunWithoutALayerEmbedsNothing(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	recipeCheckout(t, f, "", nil)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releaseIdentity)
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
		t.Fatal(err)
	}
	if pl := readSpecOf(t, f, mustSlug("github", "acme/other"), "20261008-100000-abcd").ProjectLayer; pl != nil {
		t.Fatalf("task project_layer = %+v", pl)
	}
}

// A repeated --run-id must stay idempotent even though embedProjectLayer
// re-reads the bucket on every call (decision L13, no fresh window): an
// object rewritten with the same bytes gets a new generation, which must
// not make the repeat look like "a different task" (code review finding).
func TestRunRepeatedRunIDToleratesLayerGenerationChange(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, releaseIdentity)
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	var calls int64
	layerRead = func(ctx context.Context, b *blobx.Bucket) ([]byte, int64, error) {
		data, _, err := read(ctx, b)
		calls++
		return data, calls, err // same bytes, a new generation on every read
	}
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatalf("repeated --run-id after the layer's generation changed: %v", err)
	}
	if !strings.Contains(out, "already launched") {
		t.Fatalf("stdout = %q", out)
	}
}

// Review fix (3): a repeated --run-id must stay idempotent even when the
// project layer is genuinely republished (different content, not just a
// new generation of the same bytes) between the first launch and the
// repeat. The stored task is what the job actually reads, so the repeat
// keeps it rather than refusing or silently swapping in the new one.
func TestRunRepeatedRunIDToleratesLayerRepublish(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, releaseIdentity)
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
		t.Fatal(err)
	}
	republished := strings.Replace(testProjectLayer, "model: claude-sonnet-5-5,", "review_rounds: 2, model: claude-sonnet-5-5,", 1)
	writeBucketFile(t, f, config.ReposKey, republished)
	out, errOut, err := execute(t, "run", "--json", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatalf("repeated --run-id after the layer was republished: %v", err)
	}
	var res launchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "already-launched" {
		t.Fatalf("status = %q", res.Status)
	}
	// The repeat's own report must reflect the STORED (original) layer, not
	// whatever it just freshly re-resolved from the republished bucket.
	if res.ProjectLayer == nil || res.ProjectLayer.SHA256 != config.LayerSum([]byte(testProjectLayer)) {
		t.Fatalf("repeat's reported project_layer = %+v, want the original layer's sum", res.ProjectLayer)
	}
	pl := readSpecOf(t, f, mustSlug("github", "acme/other"), "20261008-100000-abcd").ProjectLayer
	if pl == nil || pl.SHA256 != config.LayerSum([]byte(testProjectLayer)) {
		t.Fatalf("the stored task's project_layer changed after a repeat: %+v", pl)
	}
	// The repeat's human-readable stderr line must describe the same
	// adopted (original) layer, not the republished one it briefly saw
	// while re-resolving.
	origShort, newShort := config.LayerSum([]byte(testProjectLayer))[:12], config.LayerSum([]byte(republished))[:12]
	if !strings.Contains(errOut, "project layer: aurora generation") || !strings.Contains(errOut, origShort) {
		t.Errorf("stderr %q lacks the adopted layer's own announcement", errOut)
	}
	if strings.Contains(errOut, newShort) {
		t.Errorf("stderr %q announces the republished layer instead of the one actually adopted", errOut)
	}
}

// Review fix (6), mutation M8: findLayer's cache-fallback note must reach
// the user even through a full fugaro run launch, not just findLayer's own
// tests. The bucket is warmed once, then made unreachable, so the launch
// can only succeed by falling back to the 7-day cache (decision L13).
func TestRunAnnouncesACachedLayerNote(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, releaseIdentity)
	lc := fileEnv(t, f).lc
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, time.Now()); err != nil {
		t.Fatal(err) // warms the cache
	}
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) {
		return nil, 0, &net.OpError{Op: "dial", Err: errors.New("no route to host")}
	}
	_, errOut, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "note: using the cached repo settings of aurora") {
		t.Errorf("stderr %q lacks the cached-copy note", errOut)
	}
}

// Review fix (6), mutation M7: embedProjectLayer must resolve against the
// checkout's own fugaro.yaml when there is one, never always fall back to
// the installation's own project/gcp_project. The checkout here names a
// different project and GCP project than the fixture's installation
// (aurora/proj-1234), with its own layer in a bucket layerBucketOpener
// stands in for.
//
// This calls embedProjectLayer directly, like TestCheckRecipeImage calls
// checkRecipeImage: going through the full fugaro run command would first
// hit openCloud's project selection, which (correctly, but besides this
// test's point) falls back to fetching a *shared config* from the
// checkout's own gcp_project when no local project config matches it
// (internal/cli/project.go's selectWith) — a real, pre-existing mechanism
// unrelated to project layers that would need its own network fake here.
func TestEmbedProjectLayerUsesTheCheckoutsOwnProject(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer) // aurora/proj-1234's; must not be the one embedded
	otherLayer := "version: 1\nproject: otherproj\ngcp_project: proj-9999\ntemplates:\n  x:\n    commands: { build: sh build.sh, test: sh test.sh }\ndefault_template: x\n"
	otherBucket := blobx.Wrap(memblob.OpenBucket(nil))
	if _, err := otherBucket.Create(context.Background(), config.ReposKey, []byte(otherLayer), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		if url == "gs://fugaro-runs-proj-9999" {
			return otherBucket, nil
		}
		return open(ctx, url)
	}
	layerCheckout(t, f, "version: 1\nproject: otherproj\ngcp_project: proj-9999\n")
	env := fileEnv(t, f) // the installation's own: aurora/proj-1234
	spec := &task.Spec{Version: 1, RunID: "20261008-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: config.ImplicitWorkflow, Task: "x"}
	var warn bytes.Buffer
	if _, err := embedProjectLayer(context.Background(), env, spec, &warn); err != nil {
		t.Fatal(err)
	}
	if spec.ProjectLayer == nil || spec.ProjectLayer.SHA256 != config.LayerSum([]byte(otherLayer)) {
		t.Fatalf("spec.ProjectLayer = %+v, want otherproj's own layer, not the installation's", spec.ProjectLayer)
	}
}

// Review fix (6), mutation M10: a follow-up (--pr) must carry the CURRENT
// project layer too (decision L15: a follow-up already re-reads the base
// branch's fugaro.yaml, so it resolves against today's project, not the
// previous run's), not skip embedding because runRun reaches it through
// prSpec rather than newSpec.
func TestRunFollowUpEmbedsTheCurrentProjectLayer(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	seedRoot(t, f, rootID, time.Now().Add(-time.Hour))
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	out, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res launchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.ProjectLayer == nil || res.ProjectLayer.SHA256 != config.LayerSum([]byte(testProjectLayer)) {
		t.Fatalf("follow-up project_layer = %+v", res.ProjectLayer)
	}
}

// Review fix (4): a checkout whose fugaro.yaml exists but can't be read
// (here, it is a directory: a real problem, unlike the ordinary "no
// checkout at all" case) must say so instead of silently resolving against
// the installation's own project as if there were no checkout here. The
// installation's own project happens to be aurora/proj-1234 too, so the
// fallback still finds a layer; the point is that it is announced as a
// fallback, not applied silently.
//
// This calls embedProjectLayer directly (as TestEmbedProjectLayerUsesThe
// CheckoutsOwnProject does): going through the full fugaro run command
// would first hit internal/cli/project.go's checkoutProject, which already
// refuses a fugaro.yaml that is a directory before openCloud even returns,
// for reasons of its own unrelated to project layers.
func TestEmbedProjectLayerAnnouncesAnUnreadableCheckoutFile(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	dir := layerCheckout(t, f, minimalAnchored)
	if err := os.Remove(filepath.Join(dir, "fugaro.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "fugaro.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261008-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: config.ImplicitWorkflow, Task: "x"}
	var warn bytes.Buffer
	if _, err := embedProjectLayer(context.Background(), env, spec, &warn); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warn.String(), "note: could not read") || !strings.Contains(warn.String(), "not a regular file") {
		t.Errorf("warnings %q lack the unreadable-checkout note", warn.String())
	}
	if spec.ProjectLayer == nil {
		t.Fatal("the installation's own layer should still apply as a fallback")
	}
}

// Review fix (must-fix): a checkout that simply has no fugaro.yaml yet
// (os.ErrNotExist) is the ordinary, harmless case checkoutParse (cloud.go)
// already treats the same as "no checkout at all", silently. Unlike the
// directory case above, this one must stay quiet: a missing file is not "a
// real problem", and every fugaro run from such a checkout would otherwise
// print a misleading note on every single launch.
func TestEmbedProjectLayerStaysQuietWithNoFugaroYAMLYet(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	dir := layerCheckout(t, f, minimalAnchored)
	if err := os.Remove(filepath.Join(dir, "fugaro.yaml")); err != nil {
		t.Fatal(err)
	}
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261008-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: config.ImplicitWorkflow, Task: "x"}
	var warn bytes.Buffer
	if _, err := embedProjectLayer(context.Background(), env, spec, &warn); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(warn.String(), "could not read") {
		t.Errorf("warnings %q wrongly flag the ordinary missing-file case", warn.String())
	}
	if spec.ProjectLayer == nil {
		t.Fatal("the installation's own layer should still apply as a fallback")
	}
}

// Review fix (5): when the checkout's fugaro.yaml resolves fine for
// findLayer (which only needs the lenient project:/gcp_project: scalars)
// but fails the full, strict Resolve announceTemplateCommands uses to pick
// out which template applies (an unknown top-level key here), the launch
// still carries the layer (embedProjectLayer already set it), so it must
// say a note instead of silently announcing nothing.
func TestRunAnnouncesWhenLocalResolutionFails(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored+"bogus_key: 1\n")
	registerOtherLocally(t, f)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, releaseIdentity)
	// Since J5d-a the launch decides its job by that document, so one the strict
	// read refuses stops the launch instead of leaving a note.
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if err == nil || !strings.Contains(err.Error(), "bogus_key") {
		t.Fatalf("err = %v, want the launch refused for the unknown key", err)
	}
}

// Round-2 review fix (1), security (decision L16): a launch is strict, never
// lenient like validate/doctor. A bucket that cannot be read, with nothing
// usable cached, must refuse the launch outright: a full fugaro.yaml may
// depend on project defaults a silently-skipped layer would otherwise drop
// without anyone noticing.
func TestRunRefusesWhenTheLayerBucketIsUnreadable(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) {
		return nil, 0, &net.OpError{Op: "dial", Err: errors.New("no route to host")}
	}
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err == nil {
		t.Fatal("launched despite an unreadable project layer bucket with nothing cached")
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// Round-2 review fix (2), B13: the read-error note must go through
// oneLineCLI (collapsed to one line, control characters escaped), the same
// as every other message built from text this codebase does not fully
// trust. readCheckoutFugaroYAML is patched directly, since the real
// config.ReadRegular errors never embed anything but a (safe) path.
func TestEmbedProjectLayerEscapesAReadError(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	read := readCheckoutFugaroYAML
	t.Cleanup(func() { readCheckoutFugaroYAML = read })
	readCheckoutFugaroYAML = func(string) ([]byte, error) {
		return nil, errors.New("line one\x1b[31mESCAPED\x1b[0m\nline two")
	}
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261008-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: config.ImplicitWorkflow, Task: "x"}
	var warn bytes.Buffer
	if _, err := embedProjectLayer(context.Background(), env, spec, &warn); err != nil {
		t.Fatal(err)
	}
	out := warn.String()
	if !strings.Contains(out, "line one") {
		t.Errorf("warnings %q lack the error's first line", out)
	}
	if strings.Contains(out, "line two") {
		t.Errorf("warnings %q wrongly carry a second line", out)
	}
	if strings.ContainsRune(out, '\x1b') {
		t.Errorf("warnings %q contain a raw escape byte", out)
	}
	if !strings.Contains(out, `\u001b`) {
		t.Errorf("warnings %q lack the escaped control character", out)
	}
}

// Round-2 review fix (3), B14: the L7 line is one per distinct template; a
// bug that appended a duplicate would pass every existing assertion, since
// they only use strings.Contains.
func TestRunAnnouncesEachTemplateLineExactlyOnce(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, releaseIdentity)
	_, errOut, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if err != nil {
		t.Fatal(err)
	}
	line := "commands: from template svc (build, test; project layer generation 0)\n"
	if n := strings.Count(errOut, line); n != 1 {
		t.Fatalf("stderr %q has the commands line %d times, want 1", errOut, n)
	}
}

// Merge fix (Task 10/#231 + Task 11): a checked-out launch used to read the
// project layer bucket twice in one command — once through checkoutConfig
// (newSpec's repoSlug calls it to tell the git provider, itself cached per
// command by #231's checkoutParseCache so further checkoutConfig calls in
// the same command don't re-read) and once more, independently, through
// embedProjectLayer. cachedProjectLayer/cacheProjectLayer (cloud.go) now
// share that same per-command cache between the two, so the whole launch
// makes exactly one bucket read.
func TestRunMakesOneLayerBucketRead(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, releaseIdentity)
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	var calls int
	layerRead = func(ctx context.Context, b *blobx.Bucket) ([]byte, int64, error) {
		calls++
		return read(ctx, b)
	}
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("layerRead was called %d times, want 1", calls)
	}
}

// Review fix [high]: cachedProjectLayer/cacheProjectLayer must scope a
// cached resolution to the project config it was resolved under
// (layerCacheScope), never share it across a different, or absent, one. A
// cache entry from checkoutConfig's lenient resolution, made with no
// project selected at all (selectedProjectConfig(ctx) == nil), must never
// stand in for this launch's own strict resolution, whose config names
// another bucket (env.lc, aurora/proj-1234).
func TestEmbedProjectLayerIgnoresACacheEntryFromADifferentProjectSelection(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	root := checkoutRoot(t.Context(), "acme/other") // git's own spelling, which is the cache's key
	env := fileEnv(t, f)                            // this launch's real scope: aurora/proj-1234

	ctx := withCheckoutParseCache(context.Background())
	fake := foundLayer{Layer: &config.ProjectRepos{
		SHA256: "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef", Project: "aurora", GCPProject: "proj-1234"}}
	cacheProjectLayer(ctx, root, nil, fake) // scoped to "no project selected", not env.lc

	spec := &task.Spec{Version: 1, RunID: "20261008-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: config.ImplicitWorkflow, Task: "x"}
	var warn bytes.Buffer
	if _, err := embedProjectLayer(ctx, env, spec, &warn); err != nil {
		t.Fatal(err)
	}
	if spec.ProjectLayer == nil || spec.ProjectLayer.SHA256 != config.LayerSum([]byte(testProjectLayer)) {
		t.Fatalf("spec.ProjectLayer = %+v, want the real published layer, resolved fresh under env.lc's own scope", spec.ProjectLayer)
	}
}

// A launch and runs ls --repo on a machine with no local config find the git
// provider in the published settings, and otherwise say why those are unread
// (#7657).
func TestLaunchFindsTheProviderWithNoLocalConfig(t *testing.T) {
	f := sharedEnd2End(t)
	isolateCache(t)
	fetch := sharedFetch
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		c, note, err := fetch(ctx, getenv, now, name, gcp)
		if err == nil {
			c.Budget.RTDBURL = f.budget.DB.URL
		}
		return c, note, err
	}
	layerServedAt(t, "gs://fugaro-runs-proj-1234", testProjectLayer)
	writeBucketFile(t, f, config.ReposKey, testProjectLayer)
	testutil.Git(t, layerCheckout(t, f, minimalAnchored), "config", "user.email", "someone@example.com")
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, releaseIdentity)
	// The fixture's service takes no launch: the resolved plan is what shows the
	// provider and the template were found.
	_, errOut, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if !strings.Contains(errOut, "commands: from template svc") || (err != nil && !strings.Contains(err.Error(), "can't take launches yet")) {
		t.Fatalf("%v\n%s", err, errOut)
	}
}

func TestRunsLsRepoFindsTheProviderWithNoLocalConfig(t *testing.T) {
	f := sharedEnd2End(t)
	isolateCache(t)
	layerServedAt(t, "gs://fugaro-runs-proj-1234", testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	if out, errOut, err := execute(t, "runs", "ls", "--repo", "acme/other"); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
}

func TestNoProviderNamesTheUnreadSettings(t *testing.T) {
	f := sharedEnd2End(t)
	isolateCache(t)
	unreadLayer(t, nil, &googleapi.Error{Code: 403, Message: "forbidden"})
	layerCheckout(t, f, minimalAnchored)
	for _, args := range [][]string{{"run", "A task"}, {"runs", "ls", "--repo", "acme/other"}} {
		_, _, err := execute(t, args...)
		if err == nil || err.Error() != "project settings: could not be read, no access: ask an admin for a role in proj-1234" || ExitCode(err) != ExitUserError {
			t.Errorf("%v: %v", args, err)
		}
	}
	env := &cloudEnv{lc: &localcfg.Config{}}
	if _, err := reviewHead(t.Context(), env, "acme/other", 7); err == nil || !strings.Contains(err.Error(), "project settings: ") {
		t.Errorf("reviewHead: %v", err)
	}
	testutil.WriteFiles(t, ".", map[string]string{"fugaro.yaml": "version: 1\nproject: aurora\nnope: 1\n"})
	if _, err := env.repoSlug(t.Context(), "acme/other", checkoutOf(t.Context(), "acme/other")); err == nil || !strings.Contains(err.Error(), "does not parse: ") || !strings.Contains(err.Error(), "nope") {
		t.Errorf("a file that does not parse: %v", err)
	}
}

// A launch never goes by what a lenient read could not tell: it reads again,
// strictly, and refuses.
func TestLaunchNeverUsesAnUnknownLayer(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, completeAnchored)
	unreadLayer(t, nil, &googleapi.Error{Code: 403, Message: "forbidden"})
	ctx := withCheckoutParseCache(t.Context())
	if checkoutConfig(ctx, "acme/other") == nil {
		t.Fatal("the lenient read refused a complete file")
	}
	spec := &task.Spec{Version: 1, RunID: "20261008-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: "web", Task: "x"}
	if _, err := embedProjectLayer(ctx, fileEnv(t, f), spec, io.Discard); err == nil || !strings.Contains(err.Error(), "no access") {
		t.Fatalf("err = %v, want the unread settings", err)
	}
}

// With no config selected for the checkout, the launch's own config still
// shares the one read: both name the project's default bucket.
func TestLaunchWithNoSelectedConfigReadsTheSettingsOnce(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	layerCheckout(t, f, minimalAnchored)
	env := fileEnv(t, f)
	env.lc.Bucket = ""
	isolateProjects(t, t.TempDir())
	t.Setenv("FUGARO_CONFIG", "")
	opens := layerServedAt(t, "gs://fugaro-runs-proj-1234", testProjectLayer)
	ctx := withCheckoutParseCache(t.Context())
	if c := checkoutConfig(ctx, "acme/other"); c == nil || c.Git.Provider != "github" {
		t.Fatalf("checkout = %+v", c)
	}
	spec := &task.Spec{Version: 1, RunID: "20261008-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: config.ImplicitWorkflow, Task: "x"}
	if _, err := embedProjectLayer(ctx, env, spec, io.Discard); err != nil || spec.ProjectLayer == nil || *opens != 1 {
		t.Fatalf("%v, layer %v, %d opens", err, spec.ProjectLayer, *opens)
	}
}

func TestRunOutsideACheckoutEmbedsTheInstallationLayer(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
		t.Fatal(err)
	}
	if pl := readSpec(t, f, "20261008-100000-abcd").ProjectLayer; pl == nil || pl.SHA256 != config.LayerSum([]byte(testProjectLayer)) {
		t.Fatalf("task project_layer = %+v", pl)
	}
}

// TestLayerAnnounceKeysCoversEveryExecutableKey (0.7.0 reconciliation):
// every config.ExecutableKeys entry is either one of this launch's run-time
// keys (layerAnnounceKeys, printed by announceTemplateCommands) or an
// image-time one (workflows.*.image.*, which runs later in Cloud Build, not
// as part of this launch; see layerAnnounceKeys' own comment), or env, which is
// no command. A key that is neither falls silently out of the launch-time announcement.
func TestLayerAnnounceKeysCoversEveryExecutableKey(t *testing.T) {
	for _, key := range config.ExecutableKeys {
		bare := strings.TrimPrefix(key, "workflows.*.")
		if strings.HasPrefix(bare, "image.") || bare == "env" {
			continue
		}
		if !slices.Contains(layerAnnounceKeys, bare) {
			t.Errorf("config.ExecutableKeys has %q, which is neither in layerAnnounceKeys nor exempt: classify it", key)
		}
	}
}

func TestLayerAnnouncesCacheWarmOnlyWhenSet(t *testing.T) {
	data := []byte(minimalAnchored + "git: { provider: github }\nworkflows:\n  svc: { template: svc, commands: { build: b, test: t } }\n")
	for name, c := range map[string]struct {
		cache string
		want  bool
	}{
		"set":   {"{ key: [go.sum], paths: [/c], warm: go mod download }", true},
		"unset": {"{ key: [go.sum], paths: [/c] }", false},
	} {
		l, ps := config.ParseProjectRepos([]byte(minimalAnchored+"templates:\n  svc:\n    cache: [ "+c.cache+" ]\ndefault_template: svc\n"), config.ReposAnchor{})
		if len(ps) > 0 {
			t.Fatalf("%s: %v", name, ps)
		}
		var b strings.Builder
		announceTemplateCommands(&b, data, l, "svc", 1)
		if got := strings.Contains(b.String(), "cache.warm"); got != c.want {
			t.Errorf("%s: announced=%v, want %v: %q", name, got, c.want, b.String())
		}
	}
}

// A stored task that never started is the job account's to write: a repeated
// --run-id replaces what the launcher reads itself (#7152).
func TestRunRepeatedRunIDReplacesAPlantedTask(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	slug := mustSlug("github", "acme/other")
	writeBuildRecord(t, f, slug, config.ImplicitWorkflow, releaseIdentity)
	const first, second = "20261008-100000-abcd", "20261008-100001-abcd"
	if _, _, err := execute(t, "run", "--run-id", first, "A task"); err != nil {
		t.Fatal(err)
	}
	planted := readSpecOf(t, f, slug, first)
	planted.RunID = second
	planted.RunBranch = "fugaro/" + second + "--planted"
	planted.ProjectLayer.YAML += "# planted\n"
	planted.ProjectLayer.SHA256 = config.LayerSum([]byte(planted.ProjectLayer.YAML))
	planted.Skills = &skillset.Pin{ManifestSHA256: strings.Repeat("c", 64), Files: []skillset.File{{Plugin: "p", Path: "x", SHA256: strings.Repeat("a", 64), Size: 1, Mode: "0644"}}}
	b, err := blob.OpenBucket(t.Context(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := runstore.Open(b, slug, second).CreateTask(t.Context(), planted); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "run", "--run-id", second, "A task"); err != nil {
		t.Fatal(err)
	}
	got := readSpecOf(t, f, slug, second)
	if got.ProjectLayer.SHA256 != config.LayerSum([]byte(testProjectLayer)) || got.Skills != nil || strings.Contains(got.RunBranch, "planted") {
		t.Errorf("planted fields were adopted: layer %+v, skills %+v, branch %q", got.ProjectLayer, got.Skills, got.RunBranch)
	}
}
