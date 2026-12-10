package cli

//fugaro:labels init

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/imagecheck"
)

// The same repository at a real terminal, with its image already built (a
// build record): the person there is the confirmation the run now takes (T11
// removed --yes), and the run is ready -- exit 0, and nothing for the name in
// the output.
func TestInitRepoProjectWideProviderKeyIsReadyAtATerminal(t *testing.T) {
	r := newProjectKeyRig(t, `["*"]`)
	r.seedRepoSecret(t, "bitbucket-token", []byte("tok"))
	r.seedRepoSecret(t, "probe2-api-key", nil)
	r.seedProjectKey(t, "probe2-api-key")
	r.seedBuildRecord(t, "app")
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, strings.Repeat(initProjectName+"\n", 3), "setup", "--repo")
	if err != nil {
		t.Fatalf("the project-covered key left the run unfinished: %v\n%s\n%s", err, out, errOut)
	}
	assertNoProjectKeyMissing(t, out+errOut, nil)
}

// The other direction, unchanged: the repository's own stored copy is what
// resolves, and the run is ready too.
func TestInitRepoRepoCopyStillWinsAndIsReady(t *testing.T) {
	r := newProjectKeyRig(t, `["*"]`)
	r.seedRepoSecret(t, "bitbucket-token", []byte("tok"))
	r.seedRepoSecret(t, "probe2-api-key", []byte("repo-value"))
	r.seedProjectKey(t, "probe2-api-key")
	r.seedBuildRecord(t, "app")
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, strings.Repeat(initProjectName+"\n", 3), "setup", "--repo")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	assertNoProjectKeyMissing(t, out+errOut, nil)
}

// assertNoProjectKeyMissing is the covered case's whole assertion: the name
// is absent from everything the run prints and everything it carries into
// the result (--json reads the same list), and no missing block exists.
func assertNoProjectKeyMissing(t *testing.T, out string, missing []string) {
	t.Helper()
	for _, m := range missing {
		if strings.Contains(m, "probe2-api-key") {
			t.Errorf("the project-covered key is still listed missing: %q", m)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		// The step's own shape, "name: <the repository container's ID>". The
		// config diff's "-      secret: probe2-api-key" lines are the
		// provider's own config key, not a missing list.
		if strings.Contains(l, "probe2-api-key:") || strings.Contains(l, "secrets set probe2-api-key") {
			t.Errorf("the run still says what is missing: %q", l)
		}
	}
}

// missingLine is the result line naming logical, or "".
func missingLine(missing []string, logical string) string {
	for _, m := range missing {
		if strings.Contains(m, logical) {
			return m
		}
	}
	return ""
}

// probeKeyYAML is a checkout whose only pin is served by the project-shared
// provider probe2, so a run on it never calls Anthropic (the #371 rule,
// config.AnthropicKeyNeeded under an enforcing ceiling).
const probeKeyYAML = "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket }\n" +
	"agent: { models: { coder: probe2/probe-1, reviewer: probe2/probe-1, background: probe2/probe-1 } }\n" +
	"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// workflowSecretCheckoutYAML is probeKeyYAML with the app workflow mounting an
// application secret of its own: the name the owner's workflow_secrets block
// may cover project-wide.
var workflowSecretCheckoutYAML = strings.Replace(probeKeyYAML,
	"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n",
	"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh }, secrets: [{ name: app-signing-key, env: APP_SIGNING_KEY }] }\n", 1)

// newProjectKeyRig is the rig of Check 40 step 40i's shape: an installation
// of aurora, a checkout of acme/sandbox pinning only provider probe2, and
// probe2's allow_data_to given by the caller. The project layer is served
// from a local bucket, so no test reaches a real gs:// URL.
func newProjectKeyRig(t *testing.T, allow string) *initRig {
	t.Helper()
	return newProjectKeyRigWith(t, allow, probeKeyYAML)
}

// newProjectKeyRigWith is newProjectKeyRig with the checkout's own fugaro.yaml
// given by the caller: the shape for a repository that mounts one more secret
// than probeKeyYAML's single provider pin.
func newProjectKeyRigWith(t *testing.T, allow, checkout string) *initRig {
	t.Helper()
	r := newInitRig(t)
	r.installationState(t)
	r.appendConfig(t, "budget: { mode: enforce, per_run_usd: 2 }\n"+
		"providers:\n  probe2:\n    kind: anthropic-compat\n    base_url: https://probe.example\n"+
		"    auth: bearer\n    secret: probe2-api-key\n    models: [\"probe2/*\"]\n    allow_data_to: "+allow+"\n"+
		"base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:0.6.0}\n")
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)}
	r.save(t)
	isolateCache(t)
	layerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(layerDir, "fugaro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(layerDir, "fugaro", "project-layer.yaml"), []byte(testProjectLayer), 0o644); err != nil {
		t.Fatal(err)
	}
	openLayer := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = openLayer })
	layerBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+layerDir) }
	openRecords := openRecordBucket
	t.Cleanup(func() { openRecordBucket = openRecords })
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+t.TempDir())
	}
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkout)
	t.Chdir(dir)
	return r
}

// seedRepoSecret stores the repository's own container of logical, correctly
// labelled, with one enabled version when value is non-nil and with none
// when it is nil (what Terraform's module leaves).
func (r *initRig) seedRepoSecret(t *testing.T, logical string, value []byte) string {
	t.Helper()
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	id := gcp.SecretID(slug, logical)
	r.sm.Seed(id, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: logical}, value)
	return id
}

// seedProjectKey stores the project-wide container of logical, correctly
// labelled for the installation, with one enabled version, and returns its ID.
func (r *initRig) seedProjectKey(t *testing.T, logical string) string {
	t.Helper()
	id := gcp.ProjectSecretID(initProjectName, logical)
	r.sm.Seed(id, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: initProjectName, gcp.LabelSecret: logical}, []byte("project-"+logical))
	return id
}

// seedBuildRecord gives the checkout's workflow a build record in the
// installation's runs bucket, so the run has no billable build to offer.
func (r *initRig) seedBuildRecord(t *testing.T, workflow string) {
	t.Helper()
	slug := mustSlug("bitbucket", "acme/sandbox")
	r.gcs.AddBucket(initRunsBucket, initProjectNumber, map[string]string{gcp.LabelManaged: gcp.ManagedValue})
	w, err := r.gcs.Bucket(t, initRunsBucket).NewWriter(context.Background(), imagecheck.RecordKey(slug, workflow), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(`{"digest":"sha256:` + strings.Repeat("a", 64) + `"}`)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}
