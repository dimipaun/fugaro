package cli

//fugaro:labels config

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func layerFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "project-repos.yaml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func bucketText(t *testing.T, f *cloudFixture, key string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, "runs", filepath.FromSlash(key)))
	if err != nil {
		return ""
	}
	return string(data)
}

// Review Focus 4.
func TestPublishRefusedInAgentSession(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	t.Setenv("CLAUDECODE", "1")
	_, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "your own terminal") {
		t.Fatalf("err = %v", err)
	}
	if bucketText(t, f, config.ReposKey) != "" {
		t.Fatal("published from an agent session")
	}
}

// Nothing reads a per-repository copy of the settings: a publish writes the one
// object (#7632).
func TestPublishWritesTheObjectAlone(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	out, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if err != nil || !strings.Contains(out, "published the repo settings of aurora") {
		t.Fatalf("out %q, err %v", out, err)
	}
	if bucketText(t, f, config.ReposKey) != testProjectLayer || bucketText(t, f, reposCopyKey(appSlug)) != "" {
		t.Fatal("the object is not the published text, or a repository's copy was written")
	}
}

// TestConfigPublishAsksNothing: the publish path is handed no confirmation at
// all — the caller that has one is the layer stage, not this command — so the
// write lands with no terminal and no --yes, and the sentence naming what was
// published is the whole of what a person reads (D1540).
func TestConfigPublishAsksNothing(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	out, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if err != nil {
		t.Fatalf("config publish: %v\n%s", err, out)
	}
	assertNoPrompt(t, out)
	if bucketText(t, f, config.ReposKey) != testProjectLayer {
		t.Error("the layer was not published")
	}
}

// Review Focus 4, decision L7.
func TestPublishRefusesExecutableChangeWithoutFlag(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	_, errOut, err := execute(t, "config", "publish", layerFile(t, testProjectLayer))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "run again with --executable-changes") ||
		!strings.Contains(errOut, "EXECUTABLE CHANGES") || !strings.Contains(errOut, `template svc: commands.test: "" -> "sh test.sh"`) {
		t.Fatalf("stderr %q, err %v", errOut, err)
	}
	if bucketText(t, f, config.ReposKey) != "" {
		t.Fatal("published without the flag")
	}
	if _, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer)); err != nil {
		t.Fatal(err)
	}
	// A change outside the executable keys needs no flag.
	v2 := strings.Replace(testProjectLayer, "model: claude-sonnet-5-5,", "review_rounds: 2, model: claude-sonnet-5-5,", 1)
	if _, errOut, err := execute(t, "config", "publish", layerFile(t, v2)); err != nil || strings.Contains(errOut, "EXECUTABLE") {
		t.Fatalf("stderr %q, err %v", errOut, err)
	}
}

// Review Focus 4.
func TestPublishRefusesConcurrentPublisher(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	noAgentSession(t)
	race := layerPublishRace
	t.Cleanup(func() { layerPublishRace = race })
	other := strings.Replace(testProjectLayer, "model: claude-sonnet-5-5,", "review_rounds: 3, model: claude-sonnet-5-5,", 1)
	layerPublishRace = func(context.Context, *blobx.Bucket) { writeBucketFile(t, f, config.ReposKey, other) }
	v2 := strings.Replace(testProjectLayer, "model: claude-sonnet-5-5,", "review_rounds: 2, model: claude-sonnet-5-5,", 1)
	_, _, err := execute(t, "config", "publish", layerFile(t, v2))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "another publisher changed") {
		t.Fatalf("err = %v", err)
	}
	if bucketText(t, f, config.ReposKey) != other {
		t.Fatal("the concurrent publisher's object was overwritten")
	}
}

func TestPublishRefusesAnInvalidLayer(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	_, _, err := execute(t, "config", "publish", layerFile(t, layerWithDefaults("  budget: { per_run_usd: 1 }\n")))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "nothing was published") || !strings.Contains(err.Error(), "budget.per_run_usd may only be set in: repo") {
		t.Fatalf("err = %v", err)
	}
}

// TestConfigPublishRefusesATemplateSecretWithNoEntry: a template secret's name
// must have a workflow_secrets entry in the owner's config, or the value
// reaches no repository (R8). The publish refuses it, naming the entry to add,
// and the same layer publishes once the entry is there.
func TestConfigPublishRefusesATemplateSecretWithNoEntry(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	layer := layerWithTemplates(t, "    secrets: [{ name: nexus-username, env: NEXUS_USERNAME }]\n")
	_, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, layer))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "workflow_secrets.nexus-username") {
		t.Fatalf("err = %v", err)
	}
	if bucketText(t, f, config.ReposKey) != "" {
		t.Fatal("a template secret with no workflow_secrets entry was published")
	}
	f.appendConfig(t, "workflow_secrets:\n  nexus-username: { allow_data_to: [acme/app] }\n")
	if _, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, layer)); err != nil {
		t.Fatalf("a covered template secret was refused: %v", err)
	}
}

// TestConfigPublishSkewLineForTemplateSecrets: a layer that declares a template
// secret is refused whole by a Fugaro one release behind, so the publish says
// so once, after the write (D4030).
func TestConfigPublishSkewLineForTemplateSecrets(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	f.appendConfig(t, "workflow_secrets:\n  nexus-username: { allow_data_to: [acme/app] }\n")
	layer := layerWithTemplates(t, "    secrets: [{ name: nexus-username, env: NEXUS_USERNAME }]\n")
	_, errOut, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, layer))
	if err != nil {
		t.Fatalf("config publish: %v\n%s", err, errOut)
	}
	if !strings.Contains(errOut, layerSecretsOrEnvSkew) {
		t.Fatalf("no skew line for template secrets: %q", errOut)
	}
}

func TestPublishPlainEnvNeedsTheFlag(t *testing.T) {
	for name, tc := range map[string]struct{ layer, line string }{
		"project":  {testProjectLayer + "env: { REGISTRY_URL: https://registry.example.com }\n", `project: env.REGISTRY_URL: unset -> "https://registry.example.com"`},
		"template": {layerWithTemplates(t, "    env: { REGISTRY_USERNAME: ci-user }\n"), `env.REGISTRY_USERNAME: unset -> "ci-user"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			isolateCache(t)
			publishedLayer(t, f, testProjectLayer)
			noAgentSession(t)
			_, errOut, err := execute(t, "config", "publish", layerFile(t, tc.layer))
			if !errors.Is(err, errExecutableRefused) || !strings.Contains(errOut, tc.line) {
				t.Fatalf("without the flag: stderr %q, err %v", errOut, err)
			}
			t.Setenv("CLAUDECODE", "1")
			if _, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, tc.layer)); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "your own terminal") {
				t.Fatalf("in an agent's session: err = %v", err)
			}
			if bucketText(t, f, config.ReposKey) != testProjectLayer {
				t.Fatal("a refused publish changed the layer")
			}
			noAgentSession(t)
			_, errOut, err = execute(t, "config", "publish", "--executable-changes", layerFile(t, tc.layer))
			if err != nil || bucketText(t, f, config.ReposKey) != tc.layer {
				t.Fatalf("with the flag: stderr %q, err %v", errOut, err)
			}
			if !strings.Contains(errOut, layerSecretsOrEnvSkew) {
				t.Errorf("no skew line: %q", errOut)
			}
		})
	}
}

// A claim is judged here, against the installation config's whole route
// table: a run cannot (it routes by its own repository's
// FUGARO_MODEL_PROVIDERS, which holds only the providers that list that
// repository, so an undefined name and one this repository may not use look
// alike). A name nothing defines is refused here, before it reaches every
// repository of the project.
func TestPublishRefusesAClaimForAnUndefinedProvider(t *testing.T) {
	const id = "anthropic/claude-sonnet-5.5"
	const route = "  openrouter:\n    kind: anthropic-compat\n    base_url: https://openrouter.ai/api\n    auth: bearer\n    secret: openrouter-api-key\n    models: [\"deepseek/*\"]\n"
	publish := func(t *testing.T, routes, claim string, extra ...string) (*cloudFixture, string, error) {
		t.Helper()
		f := newCloudFixture(t)
		isolateCache(t)
		publishedLayer(t, f, "")
		noAgentSession(t)
		f.appendConfig(t, "providers:\n"+routes)
		args := append([]string{"config", "publish"}, extra...)
		out, _, err := execute(t, append(args, layerFile(t, testProjectLayer+"claude_models:\n  "+claim))...)
		return f, out, err
	}

	// A name the installation config does not define.
	f, _, err := publish(t, route, `nosuch: ["`+id+`"]`+"\n")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "nothing was published") ||
		!strings.Contains(err.Error(), "claude_models.nosuch") || !strings.Contains(err.Error(), "does not define") {
		t.Fatalf("err = %v", err)
	}
	if bucketText(t, f, config.ReposKey) != "" {
		t.Fatal("a claim for an undefined provider was published")
	}
	// The same claim against a route that is defined (and does not collide;
	// an installation config whose own routes overlapped could not have been
	// loaded at all — ValidateModelProviders refuses it first) publishes:
	// the rule refuses the bad layer, not the feature.
	f, out, err := publish(t, route, `openrouter: ["`+id+`"]`+"\n", "--executable-changes")
	if err != nil || !strings.Contains(out, "published the repo settings") {
		t.Fatalf("a valid claim was refused: %v %s", err, out)
	}
	if !strings.Contains(bucketText(t, f, config.ReposKey), id) {
		t.Fatal("the published layer does not carry the claim")
	}
}

// A launcher's publish is refused with the admin-role text before any
// write (stand-in for bucket-iam plan Task 6's own test on operator_write.go,
// not yet merged; see operatorWriteErr in layer_copy.go).
func TestPublishLayerRefusedAsLauncher(t *testing.T) {
	ctx := context.Background()
	fake := gcpfake.NewGCS(t)
	fake.DenyWrites("fugaro-runs-proj-1234", "fugaro/")
	b := fake.Bucket(t, "fugaro-runs-proj-1234")
	l, ps := config.ParseProjectRepos([]byte(testProjectLayer), config.ReposAnchor{})
	if len(ps) > 0 {
		t.Fatalf("fixture layer is invalid: %v", ps)
	}
	var w bytes.Buffer
	_, err := publishRepos(ctx, &w, b, l, true, nil, layerRecord{}, nil)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "admin role") {
		t.Fatalf("err = %v", err)
	}
	if _, _, rerr := b.Read(ctx, config.ReposKey); !errors.Is(rerr, blobx.ErrNotExist) {
		t.Fatalf("something was written: %v", rerr)
	}
}

func TestPublishDoesNotWarnAboutOldImages(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	writeBuildRecord(t, f, appSlug, "web", release050)
	_, errOut, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if err != nil || strings.Contains(errOut, "runs a job image built from") {
		t.Fatalf("an old image is no longer warned about (CV3): stderr %q, err %v", errOut, err)
	}
}

// Review Focus 4: a mutation that aliases prev to the new layer (instead
// of parsing the stored old object) would make executableChanges always
// compare a layer to itself, finding zero changes forever after the first
// publish, silently defeating the whole --executable-changes gate. The
// banner must also show both the old and the new value of the changed key.
func TestPublishSecondReplaceStillGatesAnExecutableChange(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	if _, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer)); err != nil {
		t.Fatal(err)
	}
	v2 := strings.Replace(testProjectLayer, "test: sh test.sh", "test: sh test2.sh", 1)
	if v2 == testProjectLayer {
		t.Fatal("the fixture did not change")
	}
	_, errOut, err := execute(t, "config", "publish", layerFile(t, v2))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--executable-changes") ||
		!strings.Contains(errOut, `commands.test: "sh test.sh" -> "sh test2.sh"`) {
		t.Fatalf("stderr %q, err %v", errOut, err)
	}
	if bucketText(t, f, config.ReposKey) != testProjectLayer {
		t.Fatal("a replace was published without the flag")
	}
}

// Review Focus 4: the object appears between publishRepos's read (which
// found nothing) and its write (Create, not Replace): the write must
// still be refused, not silently become a replace of someone else's
// first publish.
func TestPublishRefusesAFirstPublishRace(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	race := layerPublishRace
	t.Cleanup(func() { layerPublishRace = race })
	layerPublishRace = func(context.Context, *blobx.Bucket) { writeBucketFile(t, f, config.ReposKey, testProjectLayer) }
	_, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "another publisher changed") {
		t.Fatalf("err = %v", err)
	}
}

// Review Focus 4: the old object is untrusted and never validated before
// this publish runs; it must never be echoed (it may hold a credential a
// hand edit put there), and never diffed against.
func TestPublishWithAnInvalidOldObjectSkipsTheDiffAndStillGates(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	writeBucketFile(t, f, config.ReposKey, "version: 1\nproject: aurora\ngcp_project: proj-1234\nbogus: sk-ant-"+strings.Repeat("a", 20)+"\n")
	_, errOut, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if err != nil {
		t.Fatalf("err = %v, stderr %s", err, errOut)
	}
	_, log := onlyLog(t, "config-publish")
	if !strings.Contains(log, "the published layer is invalid") || !strings.Contains(log, "every executable key counts as changed") {
		t.Fatalf("log %q", log)
	}
	if strings.Contains(errOut, "sk-ant-") || strings.Contains(log, "sk-ant-") {
		t.Fatalf("a credential from the unparsed old object was echoed: %s", errOut)
	}
}

// Review Focus 4: lineDiff's longest-common-subsequence table is
// O(len(a's lines) * len(b's lines)); two large objects of short lines
// must not build it.
func TestPublishSkipsTheDiffWhenTooLargeToCompareSafely(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	old := strings.Repeat("# old padding\n", 1500) + testProjectLayer
	publishedLayer(t, f, old)
	noAgentSession(t)
	next := strings.Repeat("# new padding\n", 1500) + testProjectLayer
	_, errOut, err := execute(t, "config", "publish", layerFile(t, next))
	if err != nil {
		t.Fatalf("err = %v, stderr %s", err, errOut)
	}
	_, log := onlyLog(t, "config-publish")
	if !strings.Contains(log, "diff is skipped") {
		t.Fatalf("log %q", log)
	}
	if strings.Contains(log, "old padding") || strings.Contains(log, "new padding") {
		t.Fatalf("a full diff was built despite the size: %s", log)
	}
}

func TestCappedDiffTextIsNonEmptyWhenContentDiffers(t *testing.T) {
	got := cappedDiffText("a: 1\n", "a: 2\n")
	if strings.TrimSpace(got) == "" {
		t.Fatal("empty diff for differing text")
	}
}

func TestCappedDiffTextSkipsWhenTooLarge(t *testing.T) {
	a := strings.Repeat("a\n", 1500)
	b := strings.Repeat("b\n", 1500)
	got := cappedDiffText(a, b)
	if !strings.Contains(got, "diff is skipped") {
		t.Fatalf("got %q", got)
	}
}

// localLayerPath is the conventional local repo settings file of the fixture's
// project: the project's own name under the config home's projects/
// directory, beside its project config.
func localLayerPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", "aurora.repos.yaml")
}

// unreadableLayerFile writes path as a file this CLI does not read — kind is
// "symlink" (a symlink to a regular layer file) or "oversize" (past the layer
// size limit) — and returns the phrase its refusal carries. Both are refused by
// readReposFile (config.ReadRegular), the one read every publish door and the
// update stage make, so both doors must say the same thing about them.
func unreadableLayerFile(t *testing.T, path, kind string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	switch kind {
	case "symlink":
		target := filepath.Join(t.TempDir(), "layer-target.yaml")
		if err := os.WriteFile(target, []byte(testProjectLayer), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return "is a symbolic link"
	default:
		big := append([]byte(testProjectLayer), bytes.Repeat([]byte("# padding\n"), int(config.ReposMaxBytes)/len("# padding\n")+1)...)
		if err := os.WriteFile(path, big, 0o600); err != nil {
			t.Fatal(err)
		}
		return "is larger than"
	}
}

// unreadableLayerKinds is the two kinds unreadableLayerFile writes, as the
// table the doors' tests walk.
var unreadableLayerKinds = []string{"symlink", "oversize"}

// TestConfigPublishRefusesADanglingSymlink: the defaulted path is read with
// readReposFile, so a symlink that points nowhere gets the refusal the update
// stage gives the same file — never "there is no local repo settings file ... run
// fugaro update", which would send the owner to the command that refuses it.
func TestConfigPublishRefusesADanglingSymlink(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	noAgentSession(t)
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone.yaml"), localLayerPath(t)); err != nil {
		t.Fatal(err)
	}
	_, _, err := execute(t, "config", "publish")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "is a symbolic link") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), selfCommand()+" update") {
		t.Errorf("a dangling symlink is reported as a missing file: %v", err)
	}
	if bucketText(t, f, config.ReposKey) != testProjectLayer {
		t.Fatal("the published layer moved")
	}
}

// TestConfigPublishWithNoFilePublishesTheLocalLayer: the FILE argument
// defaults to the one conventional local repo settings file (D830), so the explicit
// door and the update stage publish the same bytes from the same path.
func TestConfigPublishWithNoFilePublishesTheLocalLayer(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	path := localLayerPath(t)
	if err := os.WriteFile(path, []byte(testProjectLayer), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "config", "publish", "--executable-changes")
	if err != nil || !strings.Contains(out, "published the repo settings of aurora") {
		t.Fatalf("publishing without FILE: %v\n%s", err, out)
	}
	if bucketText(t, f, config.ReposKey) != testProjectLayer {
		t.Fatal("the local repo settings file was not what was published")
	}
}

// TestConfigPublishRefusesWhenTheLocalFileDoesNotExist: the defaulted path has
// no flag to correct, so the refusal names the command that seeds one.
func TestConfigPublishRefusesWhenTheLocalFileDoesNotExist(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	noAgentSession(t)
	_, _, err := execute(t, "config", "publish")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro update") || strings.Contains(err.Error(), "--") {
		t.Fatalf("err = %v", err)
	}
	if bucketText(t, f, config.ReposKey) != testProjectLayer {
		t.Fatal("the published layer moved")
	}
}

// TestConfigPublishRecordsTheGenerationItWroteAt: the explicit door records the
// generation it published at (D854), so an edit made afterwards reads as a
// local edit to publish and not as another machine's copy.
func TestConfigPublishRecordsTheGenerationItWroteAt(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	path := localLayerPath(t)
	if err := os.WriteFile(path, []byte(testProjectLayer), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "config", "publish", "--executable-changes"); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	if lc.LayerGeneration == "" {
		t.Fatal("the publish at the local repo settings file recorded no generation")
	}
	// The owner edits the file afterwards: still the published generation, so
	// the state is a local edit, not a stale copy.
	if err := os.WriteFile(path, []byte(strings.Replace(testProjectLayer, "sh test.sh", "sh test-all.sh", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	st := localLayerState(lc, "aurora", mustPublishedLayer(t, f), 0)
	st.Generation, _ = strconv.ParseInt(lc.LayerGeneration, 10, 64)
	if !st.Unpublished || st.Cause != layerLocalEdit {
		t.Fatalf("after an edit the state is %+v, want a local edit", st)
	}
	// A FILE kept somewhere else is not what this machine will read back, so
	// publishing it records nothing: a record that claimed it was would hide the
	// difference D854's refusal exists to find. The record is first moved to a
	// value this door would not write — a file:// bucket reports generation 0
	// for every object, so a record this door WRITES by mistake would otherwise
	// be the value already there.
	cfgPath := os.Getenv("FUGARO_CONFIG")
	setConfigJoined(t, cfgPath, func(s string) string {
		return regexp.MustCompile(`layer_generation: "?0"?`).ReplaceAllString(s, `layer_generation: "5"`)
	})
	other := filepath.Join(t.TempDir(), "elsewhere-layer.yaml")
	if err := os.WriteFile(other, []byte(testProjectLayer+"governance: { review_ratio: 20 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "config", "publish", other); err != nil {
		t.Fatalf("publishing a FILE kept somewhere else: %v\n%s", err, out)
	}
	if bucketText(t, f, config.ReposKey) != testProjectLayer+"governance: { review_ratio: 20 }\n" {
		t.Fatal("the FILE kept somewhere else was not what was published")
	}
	after, err := localcfg.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if after.LayerGeneration != "5" {
		t.Errorf("publishing a FILE kept somewhere else recorded generation %q over 5", after.LayerGeneration)
	}
}

// mustPublishedLayer reads the fixture's published object as the bucket holds
// it, for the state assertions above.
func mustPublishedLayer(t *testing.T, f *cloudFixture) *config.ProjectRepos {
	t.Helper()
	l, ps := config.ParseProjectRepos([]byte(bucketText(t, f, config.ReposKey)), config.ReposAnchor{})
	if len(ps) > 0 {
		t.Fatalf("the published layer is invalid: %v", ps)
	}
	return l
}

// TestConfigLayerPrintsTheLocalPathAndItsUnpublishedState: `config repos` names
// the one local repo settings file and says, in the shared word, whether it is the
// object it just printed.
func TestConfigLayerPrintsTheLocalPathAndItsUnpublishedState(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	noAgentSession(t)
	layerCheckout(t, f, minimalAnchored)
	path := localLayerPath(t)
	if err := os.WriteFile(path, []byte(testProjectLayer), 0o600); err != nil {
		t.Fatal(err)
	}
	// The door that publishes the local repo settings file records the generation it
	// wrote at, so the edit below is one this machine made and not an unknown.
	if _, _, err := execute(t, "config", "publish", "--executable-changes"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "config", "repos")
	if err != nil || !strings.Contains(out, "local repo settings file: "+path) || strings.Contains(out, "unpublished") {
		t.Fatalf("in step: %v\n%s", err, out)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(testProjectLayer, "sh test.sh", "sh test-all.sh", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute(t, "config", "repos")
	if err != nil || !strings.Contains(out, "unpublished") || !strings.Contains(out, layerLocalEdit) ||
		!strings.Contains(out, "fugaro update") {
		t.Fatalf("unpublished: %v\n%s", err, out)
	}
	// A published layer with no local file is a state with a remedy, and this
	// door is where the owner reads it: the line names the command that seeds
	// the file, not only the fact that it is missing.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute(t, "config", "repos")
	if err != nil || !strings.Contains(out, "local repo settings file: "+path+" (does not exist") ||
		!strings.Contains(out, selfCommand()+" update") {
		t.Fatalf("missing local repo settings file: %v\n%s", err, out)
	}
	// The same two files through this door: it prints the reason it does not
	// read them, never "does not exist" with the seed remedy update refuses.
	for _, kind := range unreadableLayerKinds {
		t.Run(kind, func(t *testing.T) {
			path := localLayerPath(t)
			reason := unreadableLayerFile(t, path, kind)
			out, _, err := execute(t, "config", "repos")
			if err != nil || !strings.Contains(out, "local repo settings file: "+path+" (not read: ") ||
				!strings.Contains(out, reason) {
				t.Fatalf("a local repo settings file this CLI does not read: %v\n%s", err, out)
			}
			if strings.Contains(out, "does not exist") {
				t.Errorf("a file this CLI does not read is reported as absent:\n%s", out)
			}
		})
	}
}

func TestConfigPublishDetailsGoToTheLog(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	out, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, hidden := range []string{"copied to", "gs://", "sha256", "generation"} {
		if strings.Contains(out, hidden) {
			t.Errorf("the screen holds %q:\n%s", hidden, out)
		}
	}
	if !strings.Contains(out, "published the repo settings of aurora") {
		t.Errorf("the screen does not say the layer is published:\n%s", out)
	}
	_, log := onlyLog(t, "config-publish")
	for _, want := range []string{"gs://fugaro-runs-proj-1234/fugaro/project-repos.yaml", "sha256"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}
}

func TestPublishLayerSplitKeepsTheBannerOnScreen(t *testing.T) {
	r := newLayerMergeRig(t)
	next := strings.Replace(testProjectLayer, "test: sh test.sh", "test: sh test2.sh", 1)
	l := parseLayerOrFatal(t, next)
	var screen, log bytes.Buffer
	if _, err := publishLayerSplit(context.Background(), &screen, &log, r.b, l, true, nil, layerRecord{lc: r.lc, file: r.file}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(screen.String(), "EXECUTABLE CHANGES") || !strings.Contains(screen.String(), "test2.sh") {
		t.Errorf("the banner is not on the screen:\n%s", screen.String())
	}
	if strings.Contains(screen.String(), "replacing the repo settings") || strings.Contains(log.String(), "EXECUTABLE") {
		t.Errorf("screen %q, log %q: the diff belongs to the log and the banner to the screen", screen.String(), log.String())
	}
	if !strings.Contains(log.String(), "replacing the repo settings (sha256 ") || !strings.Contains(log.String(), "test2.sh") {
		t.Errorf("the log lacks the replacement and its diff:\n%s", log.String())
	}
}

func TestPublishLayerSplitKeepsTheNotesAndTheConflictOnScreen(t *testing.T) {
	r := newLayerMergeRig(t)
	l := parseLayerOrFatal(t, testProjectLayer)
	var screen, log bytes.Buffer
	if _, err := publishLayerSplit(context.Background(), &screen, &log, r.b, l, false, nil, layerRecord{lc: r.lc, file: r.file}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(screen.String(), "already has this exact layer") {
		t.Errorf("the note is not on the screen: %q", screen.String())
	}

	r = newLayerMergeRig(t)
	r.moveBucket(t, layerWithRounds("3"))
	l = parseLayerOrFatal(t, layerWithRounds("2"))
	screen.Reset()
	log.Reset()
	_, err := publishLayerSplit(context.Background(), &screen, &log, r.b, l, false, nil, layerRecord{lc: r.lc, file: r.file}, nil)
	if err == nil || !strings.Contains(screen.String(), "base ") || strings.Contains(log.String(), "base ") {
		t.Fatalf("the conflict must stay on the screen: err %v, screen %q, log %q", err, screen.String(), log.String())
	}
}

func TestPublishLayerSplitLogsTheMirror(t *testing.T) {
	svc := newMirrorService(t, nil)
	r, _ := mirrorRig(t, svc, true)
	l := parseLayerOrFatal(t, layerWithRounds("4"))
	var screen, log bytes.Buffer
	if _, err := publishLayerSplit(context.Background(), &screen, &log, r.b, l, false, nil, layerRecord{lc: r.lc, file: r.file}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(screen.String(), "mirrored") || !strings.Contains(log.String(), "mirrored the ") {
		t.Errorf("screen %q, log %q: the success belongs to the log", screen.String(), log.String())
	}

	svc.status = http.StatusServiceUnavailable
	r, _ = mirrorRig(t, svc, true)
	l = parseLayerOrFatal(t, layerWithRounds("5"))
	screen.Reset()
	log.Reset()
	if _, err := publishLayerSplit(context.Background(), &screen, &log, r.b, l, false, nil, layerRecord{lc: r.lc, file: r.file}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(screen.String(), "published but not mirrored") || strings.Contains(log.String(), "not mirrored") {
		t.Errorf("screen %q, log %q: a mirror's warning stays on the screen", screen.String(), log.String())
	}
}

func TestPublishLayerSplitLogsTheMergeAndTheRecord(t *testing.T) {
	r := newLayerMergeRig(t)
	r.moveBucket(t, layerWithRigor("critical"))
	cfg := filepath.Join(t.TempDir(), "aurora.yaml")
	if err := os.WriteFile(cfg, []byte("name: aurora\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.file, []byte(layerWithRounds("2")), 0o600); err != nil {
		t.Fatal(err)
	}
	l := parseLayerOrFatal(t, layerWithRounds("2"))
	var screen, log bytes.Buffer
	if _, err := publishLayerSplit(context.Background(), &screen, &log, r.b, l, false, nil, layerRecord{lc: r.lc, file: r.file, path: cfg}, nil); err != nil {
		t.Fatal(err)
	}
	if screen.Len() != 0 {
		t.Errorf("the screen holds %q", screen.String())
	}
	for _, want := range []string{"merged the published layer into", "recorded the published repo settings' generation"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, log.String())
		}
	}
}

// publishWithRepos runs `config publish` of the fixture's layer over a local
// config whose repositories are exactly repos (one "name: provider" per entry),
// and returns what the screen said.
func publishWithRepos(t *testing.T, repos map[string]string) (string, error) {
	t.Helper()
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	path := os.Getenv("FUGARO_CONFIG")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const old = "repos:\n  acme/app: { provider: github, base_branch: main, workflows: [web] }\n"
	if !strings.Contains(string(raw), old) {
		t.Fatal("the fixture's repos block moved")
	}
	block := "repos:\n"
	if len(repos) == 0 {
		block = "repos: {}\n"
	}
	for _, name := range slices.Sorted(maps.Keys(repos)) {
		block += "  " + name + ": { provider: " + repos[name] + ", workflows: [web] }\n"
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), old, block, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	return out, err
}

func TestConfigPublishSaysHowManyRepositoriesReadIt(t *testing.T) {
	out, err := publishWithRepos(t, map[string]string{"acme/a": "github", "acme/b": "github", "acme/c": "github"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "published the repo settings of aurora, 3 repositories read it\n") {
		t.Errorf("the layer step does not say 3 repositories read it:\n%s", out)
	}
}

func TestConfigPublishCountIsSingularForOne(t *testing.T) {
	out, err := publishWithRepos(t, map[string]string{"acme/a": "github"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "published the repo settings of aurora, 1 repository read it\n") {
		t.Errorf("the layer step does not say 1 repository read it:\n%s", out)
	}
}

func TestConfigPublishWithNoReposHasNoCount(t *testing.T) {
	out, err := publishWithRepos(t, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "published the repo settings of aurora\n") || strings.Contains(out, "read it") {
		t.Errorf("a project with no repositories says who read it:\n%s", out)
	}
}
