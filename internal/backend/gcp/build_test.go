package gcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cloudbuild "google.golang.org/api/cloudbuild/v1"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

// repoRegistry is slug's own image registry in proj-1234.
func repoRegistry(slug string) string {
	return "us-east5-docker.pkg.dev/proj-1234/" + RegistryRepoID(slug)
}

// TestEveryBuildIsBoundedByTheEstimatorsClock: the two numbers a submitted
// build is bounded by are the two the budget reasons about — the timeout the
// estimate is computed from, and the queue wait the lease's deadline adds to
// it. A build bounded by anything else would be a build the estimator never
// priced, so the request is pinned against internal/budget's constants and not
// against a second copy of the two numbers here.
func TestEveryBuildIsBoundedByTheEstimatorsClock(t *testing.T) {
	timeout, queue := strconv.Itoa(budget.MaxBuildSeconds), strconv.Itoa(budget.MaxBuildQueueSeconds)
	b, err := CatalogBuildRequest("proj-1234", catalogBuildSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	if b.Timeout != timeout+"s" || b.QueueTtl != queue+"s" {
		t.Errorf("the request carries timeout %q and queue TTL %q, want %ss and %ss", b.Timeout, b.QueueTtl, timeout, queue)
	}
}

// step is the request's step id, or fails the test.
func step(t *testing.T, b *cloudbuild.Build, id string) *cloudbuild.BuildStep {
	t.Helper()
	for _, st := range b.Steps {
		if st.Id == id {
			return st
		}
	}
	t.Fatalf("the request has no step %s", id)
	return nil
}

func TestRegistryExists(t *testing.T) {
	slug := catalogSlug(t)
	fb := gcpfake.NewBuild(t)
	b, err := NewBuilder(context.Background(), Options{GCPProject: "proj-1234", Endpoints: Endpoints{CloudBuild: fb.URL + "/", NoAuth: true}}, "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	reg := repoRegistry(slug)
	if ok, err := b.RegistryExists(context.Background(), reg); err != nil || ok {
		t.Fatalf("a missing registry: %v, %v", ok, err)
	}
	fb.AddRegistry("proj-1234", "us-east5", RegistryRepoID(slug))
	if ok, err := b.RegistryExists(context.Background(), reg); err != nil || !ok {
		t.Fatalf("an existing registry: %v, %v", ok, err)
	}
	fb.ForbidRegistries = true
	if _, err := b.RegistryExists(context.Background(), reg); !errors.Is(err, ErrRegistryUnchecked) {
		t.Errorf("a 403 = %v, want ErrRegistryUnchecked", err)
	}
	if _, err := b.RegistryExists(context.Background(), "us-east5-docker.pkg.dev/other-proj/"+RegistryRepoID(slug)); err == nil {
		t.Error("a registry of another project was looked up")
	}
}

// serveBuildClass fills the class list with the build's own class for one
// test: the shipped list withdrew it (no build account may mint the ID token
// the service asks for), and the mechanism stays tested for its return.
func serveBuildClass(t *testing.T) {
	t.Helper()
	saved := config.BuildServedSecretClasses
	config.BuildServedSecretClasses = []string{config.BuildSecretClassGit, config.BuildSecretClassBuild}
	t.Cleanup(func() { config.BuildServedSecretClasses = saved })
}

// TestCatalogBuildNamesNoSecretWhenServed pins the one build the flip never
// moves (B4.9, D147): a request with no mount at all is left alone whatever
// the class list says, and a catalog entry's build is that request — its
// credential step fetches its git credential from the service like a
// repository's, so it has no secret to move and the flip changes nothing for
// it.
func TestCatalogBuildNamesNoSecretWhenServed(t *testing.T) {
	serveBuildClass(t)
	spec := catalogBuildSpec(t)
	b, err := CatalogBuildRequest("proj-1234", spec)
	if err != nil {
		t.Fatal(err)
	}
	if b.AvailableSecrets != nil {
		t.Errorf("a catalog build's request carries %+v, want no secret at all: the class list moving a secret cannot move one a catalog entry's build never named (IS8, D3330)", b.AvailableSecrets)
	}
	for _, st := range b.Steps {
		if st.SecretEnv != nil {
			t.Errorf("step %q carries secretEnv %v, want none: a catalog entry's build reads its git credential from the service, not from a mount (IS8, D3330)", st.Id, st.SecretEnv)
		}
	}
	if got := b.Substitutions["_SECRET_ENVS"]; got != "" {
		t.Errorf("a catalog build's _SECRET_ENVS = %q, want the empty value it always had: an entry's build is handed no secret of the entry's (D2311, B9)", got)
	}
}

func TestSubmitCatalogAndWait(t *testing.T) {
	spec := catalogBuildSpec(t)
	fb := gcpfake.NewBuild(t)
	b, err := NewBuilder(context.Background(), Options{GCPProject: "proj-1234", Endpoints: Endpoints{CloudBuild: fb.URL + "/", NoAuth: true}}, "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.SubmitCatalog(context.Background(), spec)
	if err != nil || res.ID == "" || res.LogURL == "" || res.Image != spec.Image+":latest" {
		t.Fatalf("SubmitCatalog = %+v, %v", res, err)
	}
	last := fb.Last()
	if subs, _ := last["substitutions"].(map[string]any); subs["_REPO_URL"] != spec.RepoURL {
		t.Fatalf("the fake got %v", last)
	}
	for _, r := range fb.Requests() {
		if r.Method == "POST" && !strings.HasPrefix(r.Path, "/v1/projects/proj-1234/locations/us-east5/builds") {
			t.Errorf("submitted to %s", r.Path)
		}
	}
	done, err := b.Wait(context.Background(), res.ID, 0)
	if err != nil || done.Status != "SUCCESS" || done.Digest == "" || done.ID != res.ID {
		t.Fatalf("Wait = %+v, %v", done, err)
	}
	fb.Outcome = "FAILURE"
	res, _ = b.SubmitCatalog(context.Background(), spec)
	done, err = b.Wait(context.Background(), res.ID, 0)
	if err == nil || done.Status != "FAILURE" || !strings.Contains(err.Error(), "FAILURE") || !strings.Contains(err.Error(), done.LogURL) {
		t.Fatalf("failed build = %+v, %v", done, err)
	}
}

func TestWaitRetriesTransientErrors(t *testing.T) {
	defer func(n int, d time.Duration) { waitRetries, waitRetryBase = n, d }(waitRetries, waitRetryBase)
	waitRetries, waitRetryBase = 3, time.Millisecond
	spec := catalogBuildSpec(t)
	fb := gcpfake.NewBuild(t)
	b, err := NewBuilder(context.Background(), Options{GCPProject: "proj-1234", Endpoints: Endpoints{CloudBuild: fb.URL + "/", NoAuth: true}}, "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.SubmitCatalog(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}

	// A few 503s and 429s in a row are ridden out.
	fb.FailGets = 2
	if done, err := b.Wait(context.Background(), res.ID, 0); err != nil || done.Status != "SUCCESS" {
		t.Fatalf("Wait after 503s = %+v, %v", done, err)
	}
	fb.FailGets, fb.FailGetCode = 3, http.StatusTooManyRequests
	if done, err := b.Wait(context.Background(), res.ID, 0); err != nil || done.Status != "SUCCESS" {
		t.Fatalf("Wait after 429s = %+v, %v", done, err)
	}

	// Past the limit it gives up, saying the build may still be running.
	fb.FailGets, fb.FailGetCode = 10, 0
	_, err = b.Wait(context.Background(), res.ID, 0)
	if err == nil || !strings.Contains(err.Error(), "may still be running") || !strings.Contains(err.Error(), res.ID) {
		t.Fatalf("Wait past the retry limit = %v", err)
	}

	// A 4xx other than 408/429 is not retried.
	fb.FailGets, fb.FailGetCode = 10, http.StatusForbidden
	before := len(fb.Requests())
	if _, err := b.Wait(context.Background(), res.ID, 0); err == nil || len(fb.Requests()) != before+1 {
		t.Fatalf("a 403 was retried (%d calls) or accepted: %v", len(fb.Requests())-before, err)
	}

	// A SUCCESS without pushed-image results has no digest, and no error.
	fb.FailGets, fb.NoResults = 0, true
	if done, err := b.Wait(context.Background(), res.ID, 0); err != nil || done.Status != "SUCCESS" || done.Digest != "" {
		t.Fatalf("Wait without results = %+v, %v", done, err)
	}
}

// TestRegistryLookupNotThroughRealCloudBuildOverride: a real (authenticated)
// Cloud Build endpoint override, such as a regional one, serves no Artifact
// Registry, so the lookup keeps Google's own endpoint; only a fake (no_auth)
// serves both.
func TestRegistryLookupNotThroughRealCloudBuildOverride(t *testing.T) {
	if got := registryEndpoint(Endpoints{CloudBuild: "https://us-east5-cloudbuild.googleapis.com/"}); got != "" {
		t.Errorf("an authenticated Cloud Build override sends Artifact Registry lookups to %q", got)
	}
	if got := registryEndpoint(Endpoints{CloudBuild: "http://127.0.0.1:9/", NoAuth: true}); got != "http://127.0.0.1:9/" {
		t.Errorf("the fake's endpoint = %q", got)
	}
}

// TestWaitReadsStepOutputDigest: the build pushes the candidate itself, so
// Cloud Build reports no images; Wait reads the pushed digest from the
// build step's output, and promote's, which says when a newer record kept
// latest where it was. Without step outputs it falls back to the pushed
// images.
func TestWaitReadsStepOutputDigest(t *testing.T) {
	spec := catalogBuildSpec(t)
	fb := gcpfake.NewBuild(t)
	b, err := NewBuilder(context.Background(), Options{GCPProject: "proj-1234", Endpoints: Endpoints{CloudBuild: fb.URL + "/", NoAuth: true}}, "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.SubmitCatalog(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	done, err := b.Wait(context.Background(), res.ID, 0)
	latest := fb.Tag(spec.Image, "latest")
	if err != nil || latest == "" || done.Digest != latest || done.Image != spec.Image+":latest" || done.Superseded {
		t.Fatalf("Wait = %+v, %v; latest is %q", done, err, latest)
	}

	// A superseded build: its digest, but latest is not it.
	fb.Steps = map[string]func(dir string) error{"catalog-pin": func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "superseded"), nil, 0o644)
	}}
	res, err = b.SubmitCatalog(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	done, err = b.Wait(context.Background(), res.ID, 0)
	if err != nil || done.Digest != fb.Tag(spec.Image, "candidate-"+res.ID) || done.Digest == latest || !done.Superseded || done.Image != spec.Image {
		t.Fatalf("superseded Wait = %+v, %v", done, err)
	}
	if fb.Tag(spec.Image, "latest") != latest {
		t.Errorf("a superseded build moved latest to %s", fb.Tag(spec.Image, "latest"))
	}

	// An older build form that pushed through images: reports results.images.
	fb.Steps, fb.NoStepOutputs = nil, true
	res, _ = b.SubmitCatalog(context.Background(), spec)
	done, err = b.Wait(context.Background(), res.ID, 0)
	if err != nil || done.Digest == "" || done.Image != spec.Image+":latest" {
		t.Fatalf("Wait from results.images = %+v, %v", done, err)
	}
}

// TestTemplateSalt: the salt is the digest of the embedded cloudbuild.yaml and
// nothing else, so a Fugaro release that changes no build step leaves every
// catalog record matching and fires no rebuild (D3468). The v2: prefix tells it
// from the one a release before wrote, which covers the version too — that one
// still moves with it, which is what lets the check recompute it.
func TestTemplateSalt(t *testing.T) {
	a := TemplateSalt("1.2.3")
	if a != TemplateSalt("1.2.4") || !strings.HasPrefix(a, TemplateSaltV2Prefix) || !templateSaltRE.MatchString(a) {
		t.Fatalf("TemplateSalt = %q, %q", a, TemplateSalt("1.2.4"))
	}
	v1 := TemplateSaltV1("1.2.3")
	if v1 == TemplateSaltV1("1.2.4") || len(v1) != 64 || !templateSaltRE.MatchString(v1) || strings.HasPrefix(v1, TemplateSaltV2Prefix) {
		t.Fatalf("TemplateSaltV1 = %q, %q", v1, TemplateSaltV1("1.2.4"))
	}
}

// TestBuilderStatus: one builds get, without waiting; a build Cloud Build
// doesn't know is ErrBuildNotFound.
func TestBuilderStatus(t *testing.T) {
	fb := gcpfake.NewBuild(t)
	fb.FailStep = "smoke"
	b, err := NewBuilder(context.Background(), Options{GCPProject: "proj-1234", Endpoints: Endpoints{CloudBuild: fb.URL + "/", NoAuth: true}}, "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.SubmitCatalog(context.Background(), catalogBuildSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := b.Status(context.Background(), res.ID); err != nil || st != "FAILURE" {
		t.Fatalf("Status = %q, %v", st, err)
	}
	if _, err := b.Status(context.Background(), "b9999"); !errors.Is(err, ErrBuildNotFound) {
		t.Fatalf("unknown build: %v", err)
	}
	if _, err := b.Status(context.Background(), "../x"); err == nil {
		t.Fatal("a path in the build ID was accepted")
	}
	if !IsDigest("sha256:"+strings.Repeat("0", 64)) || IsDigest("sha256:x") {
		t.Fatal("IsDigest")
	}
}

// TestBuilderCancel: one builds cancel, for the build named and no other path.
func TestBuilderCancel(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "refused") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"id":"b0001","status":"CANCELLED"}`))
	}))
	t.Cleanup(srv.Close)
	b, err := NewBuilder(context.Background(), Options{GCPProject: "proj-1234", Endpoints: Endpoints{CloudBuild: srv.URL + "/", NoAuth: true}}, "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Cancel(context.Background(), "b0001"); err != nil {
		t.Fatal(err)
	}
	if err := b.Cancel(context.Background(), "refused"); err == nil {
		t.Error("a refused cancel is no error")
	}
	if err := b.Cancel(context.Background(), "../x"); err == nil {
		t.Error("a path in the build ID was accepted")
	}
	want := []string{
		"POST /v1/projects/proj-1234/locations/us-east5/builds/b0001:cancel",
		"POST /v1/projects/proj-1234/locations/us-east5/builds/refused:cancel",
	}
	if !slices.Equal(got, want) {
		t.Errorf("requests %q, want %q", got, want)
	}
}

// TestCatalogDockerfileStep: the step a catalog build reads its copied
// Dockerfile with (PIC3's copy, PIC4's first step). The key is derived from
// the entry's name here and never taken from the caller, so a request cannot
// point the step at another object in the runs bucket, and the script follows
// the build's own rule for the values it reads (images/derived/cloudbuild.yaml:
// values arrive through env: and are read as quoted "$$VAR", never as a
// ${…} the request would substitute textually).
func TestCatalogDockerfileStep(t *testing.T) {
	key, err := config.CatalogDockerfileKey("agent")
	if err != nil {
		t.Fatal(err)
	}
	st, err := CatalogDockerfileStep("gs://fugaro-runs-proj-1234", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if st.Id != catalogDockerfileStepID || st.Entrypoint != "bash" || st.Name == "" {
		t.Fatalf("step = %+v", st)
	}
	if want := []string{"BUCKET=gs://fugaro-runs-proj-1234", "KEY=" + key}; !slices.Equal(st.Env, want) {
		t.Fatalf("env = %v, want %v", st.Env, want)
	}
	// Reading the copy needs no secret and no shared volume: the step is the
	// build account reading its own bucket, and one that mounted either would
	// be a wider read path than the copy needs.
	if len(st.SecretEnv) != 0 || len(st.Volumes) != 0 {
		t.Fatalf("secretEnv = %v, volumes = %v", st.SecretEnv, st.Volumes)
	}
	if len(st.Args) != 2 || st.Args[0] != "-c" {
		t.Fatalf("args = %v", st.Args)
	}
	script := st.Args[1]
	if strings.Contains(script, "${") {
		t.Fatalf("the script holds a substitution the request would rewrite: %q", script)
	}
	for _, read := range []string{`"$$BUCKET"`, `"$$BUCKET/$$KEY"`} {
		if !strings.Contains(script, read) {
			t.Fatalf("the script does not read %s: %q", read, script)
		}
	}
	if !strings.Contains(script, "/workspace/context/Dockerfile") {
		t.Fatalf("the script does not write the Dockerfile into the context: %q", script)
	}
	// The context is readable by the later steps, which run as other users,
	// and writable only by this one (it writes the Dockerfile as itself).
	if !strings.Contains(script, "install -d -m 0755 /workspace/context") || strings.Contains(script, "0777") {
		t.Fatalf("the context directory's mode: %q", script)
	}
	for _, bucket := range []string{"", "fugaro-runs-proj-1234", "gs://", "gs://runs/prefix", "gs://runs-proj-1234/"} {
		if _, err := CatalogDockerfileStep(bucket, "agent"); err == nil {
			t.Errorf("the bucket %q was accepted", bucket)
		}
	}
	for _, name := range []string{"", "Agent", "a/b", "..", "agent/../agent", "agent\n", "-agent", strings.Repeat("a", 41)} {
		if _, err := CatalogDockerfileStep("gs://fugaro-runs-proj-1234", name); err == nil {
			t.Errorf("the name %q was accepted", name)
		}
	}
	// The refusal names the entry it is about — an operator copying a
	// definition has no entry index to look one up — and the name it prints
	// is escaped, so a name carrying a control character cannot land raw in
	// the log the refusal is written to.
	_, err = CatalogDockerfileStep("gs://fugaro-runs-proj-1234", "Agent")
	if err == nil || !strings.Contains(err.Error(), "Agent") {
		t.Fatalf("the refusal does not name the entry: %v", err)
	}
	_, err = CatalogDockerfileStep("gs://fugaro-runs-proj-1234", "agent\nname")
	if err == nil || !strings.Contains(err.Error(), `agent\u000aname`) {
		t.Fatalf("the refusal does not name the entry: %v", err)
	}
	if strings.ContainsAny(err.Error(), "\n\r") {
		t.Fatalf("the refusal carries the raw name: %q", err)
	}
}
