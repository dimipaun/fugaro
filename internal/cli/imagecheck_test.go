package cli

//fugaro:labels imagecheck

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const (
	checkBase    = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc"
	checkRepoURL = "https://bitbucket.org/acme/app.git"
	checkBucket  = "fugaro-runs-proj-1234"
	checkToken   = "bb-token-value"
)

var (
	checkBaseDigest   = "sha256:" + strings.Repeat("1", 64)
	checkLatestDigest = "sha256:" + strings.Repeat("2", 64)
)

// checkFixture is acme/app on Bitbucket, whose clone URL git rewrites to a
// local bare repository serving blobless clones, with the check's Cloud
// Build, registry and bucket pointed at fakes.
type checkFixture struct {
	fb     *gcpfake.Build
	reg    *gcpfake.Registry
	bucket string // file:// URL of the runs bucket's stand-in
	slug   string
	rs     infra.RepoSpec
	work   string // a clone of the remote, to push from
	image  string // untagged
	gitCfg string
}

// checkRemote serves files as acme/app's base branch: https clones of
// checkRepoURL reach it through git's url.insteadOf.
func checkRemote(t *testing.T, files map[string]string) (f *checkFixture) {
	t.Helper()
	testutil.IsolateGit(t)
	bare := testutil.NewRemote(t, files)
	testutil.Git(t, bare, "config", "uploadpack.allowFilter", "true")
	testutil.Git(t, bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	f = &checkFixture{slug: mustSlug("bitbucket", "acme/app"), gitCfg: filepath.Join(t.TempDir(), "gitconfig")}
	f.pointGitAt(t, "file://"+bare)
	f.work = filepath.Join(t.TempDir(), "work")
	testutil.Git(t, filepath.Dir(f.work), "clone", "--quiet", bare, f.work)
	return f
}

// pointGitAt makes git fetch checkRepoURL from url.
func (f *checkFixture) pointGitAt(t *testing.T, url string) {
	t.Helper()
	if err := os.WriteFile(f.gitCfg, []byte("[url \""+url+"\"]\n\tinsteadOf = "+checkRepoURL+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", f.gitCfg)
}

// hookCheck points the check's Cloud Build, registry and bucket at fakes.
func (f *checkFixture) hookCheck(t *testing.T) {
	t.Helper()
	f.fb = gcpfake.NewBuild(t)
	f.reg = gcpfake.NewRegistry(t)
	f.bucket = "file://" + t.TempDir()
	oldBucket, oldEndpoints, oldRegistry := checkOpenBucket, checkEndpoints, checkRegistry
	t.Cleanup(func() { checkOpenBucket, checkEndpoints, checkRegistry = oldBucket, oldEndpoints, oldRegistry })
	checkOpenBucket = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		if url != "gs://"+checkBucket {
			t.Errorf("the check opened %s", url)
		}
		return blobx.Open(ctx, f.bucket)
	}
	checkEndpoints = gcp.Endpoints{CloudBuild: f.fb.URL + "/", NoAuth: true}
	checkRegistry = func() *imagecheck.Registry {
		return &imagecheck.Registry{HTTP: &http.Client{}, Google: &http.Client{}, Endpoint: func(string) string { return f.reg.URL }}
	}
	f.reg.SetManifest("proj-1234/fugaro-base/fugaro-base", "dev-abc", checkBaseDigest)
}

// checkLC is the local config the check job's spec is made from.
func checkLC() *localcfg.Config {
	return &localcfg.Config{
		Version: 1, Name: "aurora", GCPProject: "proj-1234", Region: "us-east5", RunsBucket: checkBucket, BaseImages: map[string]string{"base": checkBase},
		Build: localcfg.Build{MachineType: "E2_HIGHCPU_8"},
		Repos: map[string]localcfg.Repo{"acme/app": {Provider: "bitbucket", BaseBranch: "main", Workflows: []string{"app"}}},
	}
}

func checkFiles() map[string]string {
	files := npmFiles()
	files["fugaro.yaml"] = bitbucketYAML
	return files
}

// seedRecord writes the record a build of the remote's head would have
// written, with latest at its digest.
func (f *checkFixture) seedRecord(t *testing.T) *imagecheck.Record {
	t.Helper()
	testutil.Git(t, f.work, "pull", "--quiet", "--ff-only")
	cfg, _ := config.Parse([]byte(bitbucketYAML))
	tree, err := imagecheck.Open(context.Background(), f.work, "HEAD", nil)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := imagecheck.KeyFiles(cfg, "app", tree)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := imagecheck.ImageConfigHash(cfg, "app", tree)
	if err != nil {
		t.Fatal(err)
	}
	rec := imagecheck.Record{
		Version: imagecheck.RecordVersion, Repo: "acme/app", Workflow: "app", BuiltAt: time.Now().Add(-time.Hour).UTC(), BuildID: "b-old",
		SourceCommit: testutil.Git(t, f.work, "rev-parse", "HEAD"), BaseBranch: "main", KeyFiles: keys, ImageConfigHash: hash,
		BaseRef: checkBase, BaseDigest: checkBaseDigest, Image: f.image, ImageDigest: checkLatestDigest,
		FugaroVersion: Version, TemplateSalt: gcp.TemplateSalt(Version),
	}
	writeImageRecord(t, f.bucket, rec)
	f.reg.SetManifest(strings.SplitN(f.image, "/", 2)[1], "latest", checkLatestDigest)
	return &rec
}

func (f *checkFixture) checkState(t *testing.T, workflow string) *imagecheck.CheckState {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), imagecheck.CheckKey(f.slug, workflow)))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := imagecheck.ParseCheckState(data)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestCheckedWorkflowsExcludesCheckOff pins checkedWorkflows's own rule
// directly: a workflow whose rebuild.check is off is not checked, and every
// other one is. The checkout key retires (CF2c, D3440), so there is no longer
// a workflow the check skips by its mode.
func TestCheckedWorkflowsExcludesCheckOff(t *testing.T) {
	cfg := &config.Config{Workflows: map[string]config.Workflow{
		"web": {},
		"api": {},
		"off": {Rebuild: config.Rebuild{Check: "off"}},
	}}
	if got, want := checkedWorkflows(cfg), []string{"api", "web"}; !slices.Equal(got, want) {
		t.Fatalf("checkedWorkflows = %v, want %v", got, want)
	}
}

// localCheck is a checkout of acme/app whose origin is the https URL, with
// a local config whose Cloud Build endpoint is the fake.
func localCheck(t *testing.T) *checkFixture {
	t.Helper()
	f := checkRemote(t, checkFiles())
	f.hookCheck(t)
	dir := filepath.Join(t.TempDir(), "app")
	testutil.Git(t, filepath.Dir(dir), "clone", "--quiet", checkRepoURL, dir)
	testutil.Git(t, dir, "remote", "set-url", "origin", checkRepoURL)
	t.Chdir(dir)
	// Only the check's clone reaches the remote through the rewrite: the
	// checkout's origin must read as the https URL.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	old := checkLocalEnv
	t.Cleanup(func() { checkLocalEnv = old })
	checkLocalEnv = func() []string { return append(os.Environ(), "GIT_CONFIG_GLOBAL="+f.gitCfg) }
	cf := newCloudFixture(t, "cloud_build: "+f.fb.URL+"/")
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "provider: github", "provider: bitbucket", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	cf.appendConfig(t, "base_images: {base: "+checkBase+"}\n")
	f.bucket = cf.bucket
	cfg, _ := config.Parse([]byte(bitbucketYAML))
	lc := checkLC()
	rs, err := infra.Repo(infra.Inputs{LC: lc, Repo: "acme/app", Cfg: cfg})
	if err != nil {
		t.Fatal(err)
	}
	f.rs, f.image = rs, gcp.ImageName(rs.RegistryPath, f.slug, "app")
	return f
}

// TestLocalCheckNeverSubmits: locally the check only prints its decision,
// even when a trigger fires or it is forced.
func TestLocalCheckNeverSubmits(t *testing.T) {
	f := localCheck(t)
	out, stderr, err := execute(t, "image", "check")
	if err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	if !strings.Contains(out, "app: rebuild") || !strings.Contains(out, imagecheck.ReasonNoRecord) || !strings.Contains(out, "fugaro image build") {
		t.Fatalf("out = %q", out)
	}
	out, _, err = execute(t, "image", "check", "--force", "--dry-run", "--json", "--workflow", "app")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Decisions []imagecheck.Decision `json:"decisions"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Decisions) != 1 || got.Decisions[0].Decision != imagecheck.Rebuild ||
		!slices.Equal(got.Decisions[0].Reasons, []string{imagecheck.ReasonForce, imagecheck.ReasonNoRecord}) {
		t.Fatalf("json = %s, %v", out, err)
	}
	if buildPosts(f.fb) != 0 {
		t.Fatalf("a local check submitted %d builds", buildPosts(f.fb))
	}
	if st := f.checkState(t, "app"); st != nil {
		t.Fatalf("a local check wrote check.json: %+v", st)
	}

	// With the record in place, nothing changed.
	f.seedRecord(t)
	out, _, err = execute(t, "image", "check")
	if err != nil || !strings.Contains(out, "app: skip") {
		t.Fatalf("out = %q, %v", out, err)
	}
}

// TestLocalCheckUsesTheSelectedProjectsLayer: the local check's own
// checkout config must resolve against the project --config (or
// --project/--gcp-project) actually selected, never a flag-blind
// re-selection (loadCheckoutConfig's own fallback, selectedProjectConfig,
// which looks at $FUGARO_PROJECT/$FUGARO_CONFIG and the "exactly one
// project config" default, none of which this test leaves anything for).
// A flag-blind lc=nil forces findLayer into its cache-only mode (decision
// L16's Lenient path) even though the real installation --config names is
// reachable, so a file with no workflows: that needs the project layer
// would wrongly refuse with "needs the project layer" instead of
// resolving it from the (reachable, never actually offline) bucket.
//
// Mutation (run, restore): change runImageCheckLocal's
// loadCheckoutResolved(ctx, "", lc, layerOptions{Lenient: true}) call to
// pass nil instead of lc, and this test fails: the command then refuses
// with "needs the project layer" before ever reaching originRepo.
func TestLocalCheckUsesTheSelectedProjectsLayer(t *testing.T) {
	f := newCloudFixture(t)
	publishedLayer(t, f, testProjectLayer)
	cfgPath := os.Getenv("FUGARO_CONFIG")
	f.appendConfig(t, "base_images: {base: "+checkBase+"}\n")
	layerCheckout(t, f, minimalAnchored)
	// A clean slate: isolateProjects clears $FUGARO_PROJECT/$FUGARO_CONFIG
	// and points XDG at an empty directory, and isolateCache gives the
	// layer cache a directory of its own, so loadCheckoutConfig's
	// flag-blind fallback has nothing to find by name, $FUGARO_*, or
	// "exactly one project config", and nothing cached either — only
	// --config below names the installation at all.
	isolateProjects(t, t.TempDir())
	isolateCache(t)
	_, _, err := execute(t, "image", "check", "--config", cfgPath)
	// The layer resolved fine (no "needs the project layer" refusal): the
	// run reaches past it to the next thing this checkout (acme/other, on
	// GitHub, layerCheckout's own origin) lacks, a GitHub App ID.
	if !strings.Contains(err.Error(), "no GitHub App ID") {
		t.Fatalf("err = %v, want it to fail past the project layer, not at it", err)
	}
}

func TestImageStatusJSON(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	rec := imagecheck.Record{Version: 1, Repo: "acme/app", Workflow: "web", BuiltAt: now.Add(-30 * time.Hour), BuildID: "b0007",
		SourceCommit: "abc123", BaseRef: checkBase, BaseDigest: checkBaseDigest, Image: "img", ImageDigest: checkLatestDigest}
	data, _ := json.Marshal(rec)
	put := func(key string, data []byte) {
		path := filepath.Join(strings.TrimPrefix(f.bucket, "file://"), key)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(imagecheck.RecordKey(appSlug, "web"), data)
	at := now.Add(-2 * time.Hour)
	cs := imagecheck.CheckState{Version: 1, CheckedAt: now.Add(-time.Hour), Decision: imagecheck.RebuildFailedLast,
		Reasons: []string{imagecheck.ReasonBase}, BuildID: "b0008", LastBuildStatus: "FAILURE", LastBuildAt: &at}
	data, _ = cs.Marshal()
	put(imagecheck.CheckKey(appSlug, "web"), data)

	out, stderr, err := execute(t, "image", "status", "--json")
	if err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	var got imageStatusOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(got.Workflows) != 1 {
		t.Fatalf("workflows = %+v", got.Workflows)
	}
	w := got.Workflows[0]
	if w.Repo != "acme/app" || w.Workflow != "web" || w.Image == nil || w.Image.SourceCommit != "abc123" || w.Image.BaseDigest != checkBaseDigest ||
		w.Image.AgeS < 30*3600 || !w.Image.BuiltAt.Equal(rec.BuiltAt) || w.Check == nil || w.Check.Decision != imagecheck.RebuildFailedLast ||
		!slices.Equal(w.Check.Reasons, []string{imagecheck.ReasonBase}) || w.Check.LastBuildStatus != "FAILURE" {
		t.Fatalf("status = %+v, image %+v, check %+v", w, w.Image, w.Check)
	}

	out, _, err = execute(t, "image", "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"acme/app web", "abc123", "30h", "rebuild-failed-last", "base", "FAILURE", "b0008"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}

	// --repo narrows to one repository; one that isn't set up is an error.
	if _, _, err := execute(t, "image", "status", "--repo", "acme/other"); ExitCode(err) != ExitUserError {
		t.Fatalf("unknown repo: %v", err)
	}
}

// fakeRecordBucket makes the record bucket an in-memory one holding a
// record and a failed rebuild for acme/app web, and returns the URLs asked
// to open.
func fakeRecordBucket(t *testing.T) *[]string {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	rec, _ := json.Marshal(imagecheck.Record{Version: 1, Repo: "acme/app", Workflow: "web", BuiltAt: now.Add(-96 * time.Hour), BuildID: "b0007",
		SourceCommit: "abc123", BaseRef: checkBase, BaseDigest: checkBaseDigest, Image: "img", ImageDigest: checkLatestDigest})
	failedAt := now.Add(-20 * time.Hour)
	state := imagecheck.CheckState{Version: 1, CheckedAt: now.Add(-time.Hour), Decision: imagecheck.RebuildFailedLast, Reasons: []string{imagecheck.ReasonBase},
		BuildID: "b0008", LastBuildStatus: "FAILURE", LastBuildAt: &failedAt}
	cs, _ := state.Marshal()
	var opened []string
	prev := openRecordBucket
	openRecordBucket = func(ctx context.Context, u string) (*blobx.Bucket, error) {
		opened = append(opened, u)
		mem := blobx.Wrap(memblob.OpenBucket(nil))
		for key, data := range map[string][]byte{imagecheck.RecordKey(appSlug, "web"): rec, imagecheck.CheckKey(appSlug, "web"): cs} {
			if err := mem.WriteAll(ctx, key, data, nil); err != nil {
				return nil, err
			}
		}
		return mem, nil
	}
	t.Cleanup(func() { openRecordBucket = prev })
	return &opened
}

// With a bucket_url other than the runs bucket, image status and ls read
// the build record where builds write it: the runs bucket.
func TestImageStatusReadsTheRunsBucket(t *testing.T) {
	f := newCloudFixture(t)
	setBucketURL(t, f, "gs://other-bucket")
	opened := fakeRecordBucket(t)
	out, stderr, err := execute(t, "image", "status", "--json")
	if err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	var got imageStatusOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(got.Workflows) != 1 || got.Workflows[0].Image == nil || got.Workflows[0].Image.SourceCommit != "abc123" {
		t.Fatalf("status = %s", out)
	}
	if !slices.Equal(*opened, []string{"gs://unused-bucket"}) {
		t.Fatalf("opened %q, want the runs bucket", *opened)
	}

	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	env := &cloudEnv{lc: lc, bucket: blobx.Wrap(memblob.OpenBucket(nil))}
	defer env.Close()
	w := imageWarnings(context.Background(), env, []string{appSlug}, time.Now().UTC())
	if len(w) != 1 || !strings.Contains(w[0], "the image rebuild of") {
		t.Fatalf("ls warnings = %q", w)
	}
}

// executeJob runs a command as Cloud Run runs a job: CLOUD_RUN_JOB is the one
// fact an entry point reads to know it is one. The project's catalog check job
// is the job left (image_check_catalog_test.go); the repository's own check job
// is gone (D3817).
func executeJob(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	t.Setenv("CLOUD_RUN_JOB", "fugaro-check")
	return execute(t, args...)
}

// The local check resolves the spec from the selected project config alone
// (no installation outputs), and reports the project.
func TestLocalCheckResolvesSpec(t *testing.T) {
	localCheck(t)
	out, stderr, err := execute(t, "image", "check", "--json", "--dry-run")
	if err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	var got struct {
		Project string `json:"project"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Project != "aurora" {
		t.Fatalf("json = %s, %v", out, err)
	}
}
