package cli

//fugaro:labels image

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// buildPosts are the builds submitted to the fake.
func buildPosts(fb *gcpfake.Build) int {
	n := 0
	for _, r := range fb.Requests() {
		if r.Method == "POST" {
			n++
		}
	}
	return n
}

// appImage is acme/app's image in its own registry.
func appImage() string {
	slug := mustSlug("bitbucket", "acme/app")
	return gcp.ImageName("us-east5-docker.pkg.dev/proj-1234/"+gcp.RegistryRepoID(slug), slug, "app")
}

// readImageRecord reads acme/app's app record from the file bucket, or nil.
func readImageRecord(t *testing.T, bucket string) *imagecheck.Record {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(strings.TrimPrefix(bucket, "file://"), imagecheck.RecordKey(mustSlug("bitbucket", "acme/app"), "app")))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	r, err := imagecheck.ParseRecord(data)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// writeImageRecord puts r in the file bucket as acme/app's app record.
func writeImageRecord(t *testing.T, bucket string, r imagecheck.Record) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(strings.TrimPrefix(bucket, "file://"), imagecheck.RecordKey(mustSlug("bitbucket", "acme/app"), "app"))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// headCommit is the checkout's HEAD and its committer time.
func headCommit(t *testing.T) (string, time.Time) {
	t.Helper()
	at, err := time.Parse(time.RFC3339, testutil.Git(t, ".", "show", "-s", "--format=%cI", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	return testutil.Git(t, ".", "rev-parse", "HEAD"), at
}

// TestImageRecordNeedsGate: record refuses to write without the gate's
// read, and does nothing when the gate found a newer record.
func TestImageRecordNeedsGate(t *testing.T) {
	checkoutWith(t, npmFiles())
	testutil.Git(t, ".", "remote", "set-url", "origin", "https://github.com/acme/app.git")
	ws, bucket := t.TempDir(), "file://"+t.TempDir()
	if _, stderr, err := execute(t, "image", "render", "--workflow", "app", "--cloud-outputs", ws); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	testutil.WriteFiles(t, ws, map[string]string{"image-digest": "sha256:" + strings.Repeat("1", 64) + "\n", "base-digest": "b@sha256:" + strings.Repeat("2", 64) + "\n"})
	args := []string{"image", "record", "--in", filepath.Join(ws, "record.json"), "--digest-from", filepath.Join(ws, "image-digest"),
		"--base-digest-from", filepath.Join(ws, "base-digest"), "--image", "img", "--base", "b:1", "--build-id", "b1", "--slug", "acme-app-0123456789abcdef", "--bucket", bucket}
	if _, _, err := execute(t, args...); err == nil || !strings.Contains(err.Error(), "gate") {
		t.Fatalf("record without the gate: %v", err)
	}
	testutil.WriteFiles(t, ws, map[string]string{"superseded": ""})
	if _, _, err := execute(t, args...); err != nil {
		t.Fatalf("record when superseded: %v", err)
	}
	if entries, _ := os.ReadDir(strings.TrimPrefix(bucket, "file://")); len(entries) != 0 {
		t.Errorf("a superseded record step wrote %v", entries)
	}
	// A digest that isn't one is refused.
	if err := os.Remove(filepath.Join(ws, "superseded")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "image", "gate", "--record", filepath.Join(ws, "record.json"), "--slug", "acme-app-0123456789abcdef", "--bucket", bucket); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, ws, map[string]string{"image-digest": "latest\n"})
	if _, _, err := execute(t, args...); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("record with a bad digest: %v", err)
	}
}

// TestImageRenderCloudOutputs: the render step writes the smoke's
// selftest spec and the record's source side next to the Dockerfile.
func TestImageRenderCloudOutputs(t *testing.T) {
	checkoutWith(t, npmFiles())
	testutil.Git(t, ".", "remote", "set-url", "origin", "https://github.com/acme/app.git")
	ws := t.TempDir()
	out, stderr, err := execute(t, "image", "render", "--workflow", "app", "--cloud-outputs", ws)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(out, "FROM ${FUGARO_BASE}") {
		t.Errorf("the Dockerfile is not on stdout: %q", out)
	}
	commit, at := headCommit(t)
	var spec image.SelftestSpec
	data, err := os.ReadFile(filepath.Join(ws, "selftest.json"))
	if err != nil || json.Unmarshal(data, &spec) != nil {
		t.Fatalf("selftest.json = %s, %v", data, err)
	}
	if want := (image.SelftestSpec{Base: "base", RepoDir: "/work/repo", Commit: commit, Origin: "https://github.com/acme/app.git",
		CheckInit: true, CheckHardening: true, SkipVerify: true, Tools: "critical", Mise: true, CheckMiseCache: true}); !reflect.DeepEqual(spec, want) {
		t.Errorf("selftest.json = %+v\nwant %+v", spec, want)
	}
	data, err = os.ReadFile(filepath.Join(ws, "record.json"))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := imagecheck.ParseRecord(data)
	if err != nil {
		t.Fatal(err)
	}
	lockID := testutil.Git(t, ".", "rev-parse", "HEAD:package-lock.json")
	if rec.Repo != "acme/app" || rec.Workflow != "app" || rec.SourceCommit != commit || !rec.SourceCommitTime.Equal(at) || rec.BaseBranch != "main" ||
		!maps.Equal(rec.KeyFiles, map[string]string{"package-lock.json": lockID}) || len(rec.ImageConfigHash) != 64 ||
		rec.FugaroVersion != Version || rec.TemplateSalt != gcp.TemplateSalt(Version) || time.Since(rec.BuiltAt) > time.Minute || rec.Version != 1 ||
		rec.Image != "" || rec.ImageDigest != "" || rec.Adopted {
		t.Errorf("record.json = %+v", rec)
	}
	// The edition of the binary rendering this record, which is the base
	// image's own: the launch-side warnings judge the job image by it
	// (imagecheck.Record.Edition). The test binary is core, which is what a
	// build without the ee tag writes.
	if rec.Edition != EditionCore {
		t.Errorf("record.json edition = %q, want %q", rec.Edition, EditionCore)
	}
	// The render step runs the BASE image's own fugaro, so this field is the
	// base's statement that its runner reads the sealed budget token: the
	// statement the seal gate trusts for a development base (sealDevRefusal).
	if !rec.SealedBudgetToken {
		t.Error("record.json does not say this runner reads the sealed budget token")
	}
	for name, want := range map[string]string{"source-commit": commit + "\n", "built-at": rec.BuiltAt.Format(time.RFC3339) + "\n"} {
		if got, _ := os.ReadFile(filepath.Join(ws, name)); string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// TestImageRenderCloudOutputsUseGitBlobIDs: the record's key-file IDs are
// git's own, which the check reads from the branch's tree, even when the
// checkout's bytes differ from the blob's (an eol=crlf attribute here).
func TestImageRenderCloudOutputsUseGitBlobIDs(t *testing.T) {
	files := npmFiles()
	files[".gitattributes"] = "package-lock.json text eol=crlf\n"
	files["package-lock.json"] = "{\n  \"name\": \"app\",\n  \"lockfileVersion\": 3,\n  \"requires\": true,\n  \"packages\": {\"\": {\"name\": \"app\"}}\n}\n"
	checkoutWith(t, files)
	testutil.Git(t, ".", "remote", "set-url", "origin", "https://github.com/acme/app.git")
	if data, _ := os.ReadFile("package-lock.json"); !strings.Contains(string(data), "\r\n") {
		t.Fatalf("the checkout did not apply the attribute: %q", data)
	}
	ws := t.TempDir()
	if _, stderr, err := execute(t, "image", "render", "--workflow", "app", "--cloud-outputs", ws); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	data, err := os.ReadFile(filepath.Join(ws, "record.json"))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := imagecheck.ParseRecord(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := testutil.Git(t, ".", "rev-parse", "HEAD:package-lock.json"); rec.KeyFiles["package-lock.json"] != want {
		t.Errorf("key file ID = %s, want git's %s", rec.KeyFiles["package-lock.json"], want)
	}
}

// TestImageRecordKeepsSealedBudgetToken: the record step writes what render
// said about the seal, unchanged. Dropping it would only make the seal gate
// warn (the safe direction), but the field is the one statement a
// development base makes about the seal, so losing it is pinned too.
//
// Mutation (run, restored): clear rec.SealedBudgetToken in the record step —
// this test fails.
func TestImageRecordKeepsSealedBudgetToken(t *testing.T) {
	checkoutWith(t, npmFiles())
	testutil.Git(t, ".", "remote", "set-url", "origin", "https://bitbucket.org/acme/app.git")
	ws, bucket := t.TempDir(), "file://"+t.TempDir()
	if _, stderr, err := execute(t, "image", "render", "--workflow", "app", "--cloud-outputs", ws); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	testutil.WriteFiles(t, ws, map[string]string{"image-digest": "sha256:" + strings.Repeat("1", 64) + "\n", "base-digest": "b@sha256:" + strings.Repeat("2", 64) + "\n"})
	slug := mustSlug("bitbucket", "acme/app")
	if _, _, err := execute(t, "image", "gate", "--record", filepath.Join(ws, "record.json"), "--slug", slug, "--bucket", bucket); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "image", "record", "--in", filepath.Join(ws, "record.json"), "--digest-from", filepath.Join(ws, "image-digest"),
		"--base-digest-from", filepath.Join(ws, "base-digest"), "--image", "img", "--base", "b:1", "--build-id", "b1", "--slug", slug, "--bucket", bucket); err != nil {
		t.Fatal(err)
	}
	rec := readImageRecord(t, bucket)
	if rec == nil || !rec.SealedBudgetToken {
		t.Fatalf("the recorded record lost sealed_budget_token: %+v", rec)
	}
}

// TestImageRecordKeepsEdition: the same for the edition, which is the whole
// carrier of the launch-side warning a core job image gets (design
// ee-boundary-moves §7): the record step re-marshals what render and gate read
// and wrote, so a field dropped there would silence every edition warning with
// nothing else failing. The test binary is a build without the ee tag, which is
// what a core image's own render step writes.
//
// Mutation (run, restored): clear rec.Edition in the record step — this test
// fails.
func TestImageRecordKeepsEdition(t *testing.T) {
	checkoutWith(t, npmFiles())
	testutil.Git(t, ".", "remote", "set-url", "origin", "https://bitbucket.org/acme/app.git")
	ws, bucket := t.TempDir(), "file://"+t.TempDir()
	if _, stderr, err := execute(t, "image", "render", "--workflow", "app", "--cloud-outputs", ws); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	testutil.WriteFiles(t, ws, map[string]string{"image-digest": "sha256:" + strings.Repeat("1", 64) + "\n", "base-digest": "b@sha256:" + strings.Repeat("2", 64) + "\n"})
	slug := mustSlug("bitbucket", "acme/app")
	if _, _, err := execute(t, "image", "gate", "--record", filepath.Join(ws, "record.json"), "--slug", slug, "--bucket", bucket); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "image", "record", "--in", filepath.Join(ws, "record.json"), "--digest-from", filepath.Join(ws, "image-digest"),
		"--base-digest-from", filepath.Join(ws, "base-digest"), "--image", "img", "--base", "b:1", "--build-id", "b1", "--slug", slug, "--bucket", bucket); err != nil {
		t.Fatal(err)
	}
	rec := readImageRecord(t, bucket)
	if rec == nil || rec.Edition != EditionCore {
		t.Fatalf("the recorded record's edition = %+v, want %q", rec, EditionCore)
	}
}
