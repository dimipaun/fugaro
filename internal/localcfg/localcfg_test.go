package localcfg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const sample = `version: 1
name: aurora
gcp_project: my-project
region: us-central1
runs_bucket: my-runs
registry: us-central1-docker.pkg.dev/my-project/fugaro
repos:
  acme/web: { provider: github, base_branch: main, workflows: [web] }
`

func TestParseDefaults(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxParallel != 20 || c.Build.MachineType != "E2_HIGHCPU_8" || c.BucketURL() != "gs://my-runs" || c.BuildRegion() != "us-central1" {
		t.Fatalf("defaults = %+v", c)
	}
	if r := c.Repos["acme/web"]; r.Provider != "github" || r.BaseBranch != "main" || len(r.Workflows) != 1 {
		t.Fatalf("repo = %+v", r)
	}
	if err := c.Override("my-project", "europe-west1"); err != nil {
		t.Fatal(err)
	}
	if c.GCPProject != "my-project" || c.Region != "europe-west1" || c.BuildRegion() != "europe-west1" {
		t.Fatalf("override = %+v", c)
	}
}

func TestParseRejects(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, msg string }{
		"unknown field": {sample + "colour: blue\n", "colour"},
		"bad project":   {strings.Replace(sample, "my-project\n", "My_Project\n", 1), "gcp_project"},
		"no bucket":     {strings.Replace(sample, "runs_bucket: my-runs\n", "", 1), "runs_bucket"},
		"bad repo":      {sample + "  nope: { workflows: [web] }\n", "owner/name"},
		"bad workflow":  {sample + "  acme/api: { workflows: [Web] }\n", "workflow"},
		"bad parallel":  {sample + "max_parallel: -1\n", "max_parallel"},
		"bad provider":  {sample + "  acme/api: { provider: githbu, workflows: [web] }\n", "must be one of github, bitbucket"},
		"fake provider": {sample + "  acme/api: { provider: fake, workflows: [web] }\n", "must be one of github, bitbucket"},
		// A craft's model is a model ID in this file as it is in fugaro.yaml,
		// and this is the file the installation's crafts are written in.
		"bad craft model":     {sample + "crafts:\n  coder: {model: \"claude opus\"}\n", "crafts.coder.model"},
		"long craft model":    {sample + "crafts:\n  coder: {model: \"" + strings.Repeat("m", 101) + "\"}\n", "crafts.coder.model"},
		"bad craft access":    {sample + "crafts:\n  coder: {access: \"Not A Name\"}\n", "crafts.coder.access"},
		"bad credential type": {sample + "credentials:\n  - {name: acme-main, type: openai}\n", "not yet"},
		"pool of nobody":      {sample + "pools:\n  - {name: acme-pool, members: [acme-nowhere]}\n", "no credential of this name"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want ~%q", err, tc.msg)
			}
		})
	}
}

func TestProjectPathsAndLoad(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"HOME": dir}
	get := func(k string) string { return env[k] }
	d, err := ProjectsDir(get)
	if err != nil || d != filepath.Join(dir, ".config", "fugaro", "projects") {
		t.Fatalf("ProjectsDir = %q, %v", d, err)
	}
	env["XDG_CONFIG_HOME"] = filepath.Join(dir, "xdg")
	p, err := ProjectPath(get, "aurora")
	if err != nil || p != filepath.Join(dir, "xdg", "fugaro", "projects", "aurora.yaml") {
		t.Fatalf("ProjectPath = %q, %v", p, err)
	}
	if _, err := ProjectPath(get, "../x"); err == nil {
		t.Fatal("ProjectPath accepted a name that isn't a project name")
	}
	if _, err := ProjectsDir(func(string) string { return "" }); err == nil {
		t.Fatal("no HOME, no XDG_CONFIG_HOME: ProjectsDir succeeded")
	}
	// A Windows shell sets USERPROFILE and no HOME. Before UserDir that was
	// "neither XDG_CONFIG_HOME nor HOME is set", i.e. no config directory at
	// all for a Windows user (F5); the profile is the fallback that decides
	// the path, and the %APPDATA% rule above it is pinned by
	// TestConfigDirFollowsThePlatform, which runs the Windows rule here.
	profile := t.TempDir()
	onlyProfile := func(k string) string {
		if k == "USERPROFILE" {
			return profile
		}
		return ""
	}
	got, err := ProjectsDir(onlyProfile)
	if err != nil || got != filepath.Join(profile, ".config", "fugaro", "projects") {
		t.Fatalf("ProjectsDir with only USERPROFILE = %q, %v", got, err)
	}
	if _, _, err := LoadProject(get, "aurora"); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), "fugaro setup") {
		t.Fatalf("missing file: %v", err)
	}
	writeFile(t, p, sample)
	c, path, err := LoadProject(get, "aurora")
	if err != nil || c.GCPProject != "my-project" || c.Name != "aurora" || path != p {
		t.Fatalf("LoadProject = %+v, %q, %v", c, path, err)
	}
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Parse(data); err != nil || again.RunsBucket != "my-runs" || again.Name != "aurora" || again.GCPProject != "my-project" {
		t.Fatalf("round trip = %+v, %v", again, err)
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The local config of before project configs had project: for the GCP
// project; it is refused, saying what to do.
func TestParseOldProjectKey(t *testing.T) {
	old := strings.Replace(strings.Replace(sample, "gcp_project:", "project:", 1), "name: aurora\n", "", 1)
	_, err := Parse([]byte(old))
	for _, want := range []string{"`project:` is now `gcp_project:`", "projects/<name>.yaml", "name: <name>", "§13.1"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want one saying %q", err, want)
		}
	}
	// Even beside the new keys.
	if _, err := Parse([]byte(sample + "project: my-project\n")); err == nil || !strings.Contains(err.Error(), "gcp_project") {
		t.Fatalf("both keys: err = %v", err)
	}
}

func TestParseRequiresName(t *testing.T) {
	if _, err := Parse([]byte(strings.Replace(sample, "name: aurora\n", "", 1))); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("no name: err = %v", err)
	}
	for _, bad := range []string{"Aurora", "-a", "a_b", strings.Repeat("a", 41)} {
		if _, err := Parse([]byte(strings.Replace(sample, "name: aurora", "name: "+bad, 1))); err == nil || !strings.Contains(err.Error(), "name") {
			t.Errorf("name %q: err = %v", bad, err)
		}
	}
	if _, err := Parse([]byte(strings.Replace(sample, "gcp_project: my-project\n", "", 1))); err == nil || !strings.Contains(err.Error(), "gcp_project") {
		t.Fatalf("no gcp_project: err = %v", err)
	}
}

// projects/<name>.yaml holds project <name>: a file whose name: says
// another is refused, never loaded as either.
func TestLoadProjectNameMustMatchFile(t *testing.T) {
	xdg := t.TempDir()
	get := func(k string) string { return map[string]string{"XDG_CONFIG_HOME": xdg}[k] }
	writeFile(t, filepath.Join(xdg, "fugaro", "projects", "borealis.yaml"), sample)
	_, _, err := LoadProject(get, "borealis")
	if err == nil || !strings.Contains(err.Error(), "aurora") || !strings.Contains(err.Error(), "borealis") {
		t.Fatalf("err = %v, want one naming both", err)
	}
}

func TestProjectsListsYAMLOnly(t *testing.T) {
	xdg := t.TempDir()
	get := func(k string) string { return map[string]string{"XDG_CONFIG_HOME": xdg}[k] }
	if names, err := Projects(get); err != nil || len(names) != 0 {
		t.Fatalf("no directory: %v, %v", names, err)
	}
	// A projects path that can't be listed is an error, not "none".
	notDir := t.TempDir()
	writeFile(t, filepath.Join(notDir, "fugaro", "projects"), "")
	if names, err := Projects(func(k string) string { return map[string]string{"XDG_CONFIG_HOME": notDir}[k] }); err == nil {
		t.Fatalf("projects is a file: %v, nil", names)
	}
	dir := filepath.Join(xdg, "fugaro", "projects")
	for _, f := range []string{"borealis.yaml", "aurora.yaml", "aurora.yaml.bak", "aurora.yaml.bak-20260930T000000Z", "notes.txt", "Bad_Name.yaml"} {
		writeFile(t, filepath.Join(dir, f), sample)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub.yaml"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(xdg, "fugaro", "config.yaml"), sample)
	// A symlink to a project config is one; to a directory or nowhere, not.
	elsewhere := filepath.Join(t.TempDir(), "cyan.yaml")
	writeFile(t, elsewhere, sample)
	for link, target := range map[string]string{"cyan.yaml": elsewhere, "dirlink.yaml": t.TempDir(), "dangling.yaml": filepath.Join(t.TempDir(), "gone")} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	names, err := Projects(get)
	if err != nil || strings.Join(names, ",") != "aurora,borealis,cyan" {
		t.Fatalf("Projects = %v, %v", names, err)
	}
}

// --gcp-project names the GCP project a project config already names: it
// can't point the config at another one.
func TestOverrideGCPProjectMustAgree(t *testing.T) {
	c, _ := Parse([]byte(sample))
	err := c.Override("other-project", "")
	if err == nil || !strings.Contains(err.Error(), "other-project") || !strings.Contains(err.Error(), "my-project") || c.GCPProject != "my-project" {
		t.Fatalf("another GCP project: err = %v, config %s", err, c.GCPProject)
	}
	if err := c.Override("my-project", "us-east5"); err != nil || c.Region != "us-east5" {
		t.Fatalf("the same GCP project: %v, region %s", err, c.Region)
	}
	if err := c.Override("", ""); err != nil {
		t.Fatalf("no flags: %v", err)
	}
}

func TestMe(t *testing.T) {
	testutil.IsolateGit(t)
	// IsolateGit points GIT_CONFIG_GLOBAL at os.DevNull, which git cannot
	// take a write lock on (it needs to create a sibling .lock file). Point
	// it at a writable temp file instead so this test's own
	// `git config --global` below can succeed; this keeps the developer's
	// real global config out of the test, same as IsolateGit intends.
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	// Me runs `git config user.email`, which is the merged config: the
	// checkout this test runs in is a repository, so a user.email set in its
	// own .git/config would answer over the temp global above. A GIT_DIR of a
	// directory that is no repository takes the checkout's config out of the
	// read, so only the global this test wrote answers.
	t.Setenv("GIT_DIR", t.TempDir())
	c, _ := Parse([]byte(sample + "user: someone@example.com\n"))
	if me, err := c.Me(context.Background()); err != nil || me != "someone@example.com" {
		t.Fatalf("Me = %q, %v", me, err)
	}
	c, _ = Parse([]byte(sample))
	testutil.Git(t, "", "config", "--global", "user.email", "git@example.com")
	if me, err := c.Me(context.Background()); err != nil || me != "git@example.com" {
		t.Fatalf("Me from git = %q, %v", me, err)
	}
}

// With no_auth unset the CLI sends the operator's ADC bearer token to each
// endpoint, so only https, or plain http to this machine (fakes), is
// allowed.
func TestParseEndpoints(t *testing.T) {
	for _, ok := range []string{"https://run.example.com/", "http://127.0.0.1:8080/", "http://localhost:9/", "http://[::1]:9/"} {
		if _, err := Parse([]byte(sample + "endpoints: { run: \"" + ok + "\" }\n")); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://run.example.com/", "http://127.0.0.1.evil.example/", "ftp://127.0.0.1/", "https://user:pw@run.example.com/", "run.example.com", "https:///x"} {
		if _, err := Parse([]byte(sample + "endpoints: { logging: \"" + bad + "\" }\n")); err == nil || !strings.Contains(err.Error(), "endpoints.logging") {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
	// The endpoints only fugaro update uses, and endpoints.batch and
	// endpoints.compute -- the Batch API root the opener hands to
	// internal/backend/batch, whose clientOptions attaches that same token to
	// it (internal/cli/cloud.go's cloudOpeners), and the Compute Engine root
	// `fugaro doctor` reads a Batch installation's facts through, which
	// doctorAPIOpts attaches it to as well -- are checked the same way. One
	// field is set per iteration, so the sum is that field's own value.
	for _, field := range []string{"batch", "compute", "storage", "iam", "artifact_registry", "resource_manager", "cloud_scheduler", "service_usage"} {
		c, err := Parse([]byte(sample + "endpoints: { " + field + ": \"http://127.0.0.1:9/\" }\n"))
		if err != nil {
			t.Errorf("%s: %v", field, err)
		} else if e := c.Endpoints; e.Batch+e.Compute+e.Storage+e.IAM+e.ArtifactRegistry+e.ResourceManager+e.CloudScheduler+e.ServiceUsage != "http://127.0.0.1:9/" {
			t.Errorf("%s: endpoints = %+v", field, e)
		}
		if _, err := Parse([]byte(sample + "endpoints: { " + field + ": \"http://example.com/\" }\n")); err == nil || !strings.Contains(err.Error(), "endpoints."+field) {
			t.Errorf("%s: plain http elsewhere: err = %v", field, err)
		}
	}
}

// The Firestore endpoints are checked like identity_toolkit.
func TestParseFirestoreEndpoints(t *testing.T) {
	for _, field := range []string{"firestore", "firebase_rules", "identity_toolkit", "cloud_asset"} {
		if _, err := Parse([]byte(sample + "endpoints: { " + field + ": \"http://127.0.0.1:9\" }\n")); err != nil {
			t.Errorf("%s: %v", field, err)
		}
		for _, bad := range []string{"http://example.com/", "https://u:p@example.com/", "firestore.googleapis.com"} {
			if _, err := Parse([]byte(sample + "endpoints: { " + field + ": \"" + bad + "\" }\n")); err == nil || !strings.Contains(err.Error(), "endpoints."+field) {
				t.Errorf("%s %s: err = %v", field, bad, err)
			}
		}
	}
}

// --project and --region go into resource paths: they are validated like
// the config's own values.
func TestOverrideValidates(t *testing.T) {
	for _, tc := range [][2]string{{"x/../y", ""}, {"", "us-east5/../x"}, {"My_Project", ""}} {
		c, _ := Parse([]byte(sample))
		if err := c.Override(tc[0], tc[1]); err == nil {
			t.Errorf("Override(%q, %q) accepted", tc[0], tc[1])
		}
	}
}

// A price override for a region replaces the list price there, and says so;
// other regions keep the list price.
func TestPricesOverride(t *testing.T) {
	c, err := Parse([]byte(sample + "compute_prices:\n  us-east5: { vcpu_second_usd: 0.00001, gib_second_usd: 0.000001 }\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, ok := c.PriceOverride("us-east5")
	if !ok || got.VCPUSecondUSD != 0.00001 || got.GiBSecondUSD != 0.000001 || got.Source != "local override" {
		t.Fatalf("us-east5 = %+v, %v", got, ok)
	}
	if got, ok := c.PriceOverride("us-central1"); ok {
		t.Fatalf("us-central1 = %+v, want no override (the list price)", got)
	}
}

func TestPricesValidation(t *testing.T) {
	ok := "0.00001"
	for name, tc := range map[string]struct{ vcpu, gib, region, path string }{
		"zero":     {"0", ok, "us-east5", "compute_prices.us-east5.vcpu_second_usd"},
		"negative": {ok, "-0.00001", "us-east5", "compute_prices.us-east5.gib_second_usd"},
		"nan":      {".nan", ok, "us-east5", "compute_prices.us-east5.vcpu_second_usd"},
		"infinite": {ok, ".inf", "us-east5", "compute_prices.us-east5.gib_second_usd"},
		"too high": {"1.0", ok, "us-east5", "compute_prices.us-east5.vcpu_second_usd"},
		"unset":    {ok, "", "us-east5", "compute_prices.us-east5.gib_second_usd"},
		"region":   {ok, ok, "Mars", "compute_prices: \"Mars\""},
	} {
		t.Run(name, func(t *testing.T) {
			entry := "vcpu_second_usd: " + tc.vcpu
			if tc.gib != "" {
				entry += ", gib_second_usd: " + tc.gib
			}
			_, err := Parse([]byte(sample + "compute_prices:\n  " + tc.region + ": { " + entry + " }\n"))
			if err == nil || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("err = %v, want one naming %s", err, tc.path)
			}
		})
	}
}

// build.service_account is no longer how builds run: it still parses, so
// an older config keeps working, but it is reported.
func TestBuildServiceAccountDeprecated(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil || len(c.Warnings()) != 0 {
		t.Fatalf("plain config: warnings %v, err %v", c.Warnings(), err)
	}
	c, err = Parse([]byte(sample + "build: { service_account: fugaro-build@my-project.iam.gserviceaccount.com }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if w := c.Warnings(); len(w) != 1 || !strings.Contains(w[0], "build.service_account") || !strings.Contains(w[0], "deprecated") {
		t.Fatalf("warnings = %v", w)
	}
}

// vertex records that a repository's agent authenticates through Vertex
// AI, so fugaro update enables the API.
func TestRepoVertex(t *testing.T) {
	c, err := Parse([]byte(sample + "  acme/api: { provider: github, vertex: true, workflows: [web] }\n"))
	if err != nil || !c.Repos["acme/api"].Vertex {
		t.Fatalf("%+v, %v", c, err)
	}
	if !c.UsesVertex() {
		t.Error("a vertex repository: UsesVertex is false")
	}
	c, err = Parse([]byte(sample))
	if err != nil || c.UsesVertex() {
		t.Fatalf("no vertex repository: %v, %v", c.UsesVertex(), err)
	}
}

func TestGitHubAppIDValidation(t *testing.T) {
	for _, id := range []string{"1", "123456", "12345678901234567890"} {
		c, err := Parse([]byte(sample + "  acme/api: { provider: github, github_app_id: \"" + id + "\", workflows: [web] }\n"))
		if err != nil || c.Repos["acme/api"].GitHubAppID != id {
			t.Errorf("%s: %+v, %v", id, c, err)
		}
	}
	for _, id := range []string{"", "abc", "12 3", "-1", "123456789012345678901", "0x1f"} {
		_, err := Parse([]byte(sample + "  acme/api: { provider: github, github_app_id: \"" + id + "\", workflows: [web] }\n"))
		if id == "" {
			if err != nil {
				t.Errorf("empty (unset) refused: %v", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "repos.acme/api: github_app_id") {
			t.Errorf("%q: err = %v", id, err)
		}
	}
}

func TestRegistryHostValidation(t *testing.T) {
	c, err := Parse([]byte(sample + "registry_host: us-central1-docker.pkg.dev/my-project\n"))
	if err != nil || c.RegistryHost != "us-central1-docker.pkg.dev/my-project" {
		t.Fatalf("good host: %+v, %v", c, err)
	}
	for name, host := range map[string]string{
		"other project": "us-central1-docker.pkg.dev/other-project",
		"with registry": "us-central1-docker.pkg.dev/my-project/fugaro",
		"not docker":    "us-central1-pkg.dev/my-project",
		"no region":     "docker.pkg.dev/my-project",
		"scheme":        "https://us-central1-docker.pkg.dev/my-project",
	} {
		if _, err := Parse([]byte(sample + "registry_host: " + host + "\n")); err == nil || !strings.Contains(err.Error(), "registry_host") {
			t.Errorf("%s (%s): err = %v", name, host, err)
		}
	}
}

// A config that sets no backend defaults to Cloud Run (design
// m11-setup-and-skills.md §7: no second backend yet, so only that name
// validates).
func TestBackendDefaultsToCloudRun(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil || c.Backend() != backend.CloudRun {
		t.Fatalf("Backend() = %q, %v, want %q", c.Backend(), err, backend.CloudRun)
	}
	c, err = Parse([]byte(sample + "backend: cloud-run\n"))
	if err != nil || c.Backend() != backend.CloudRun {
		t.Fatalf("explicit cloud-run: %q, %v", c.Backend(), err)
	}
	if _, err := Parse([]byte(sample + "backend: ecs-fargate\n")); err == nil || !strings.Contains(err.Error(), "backend") {
		t.Fatalf("err = %v, want it to name backend", err)
	}
}

// Cloud Batch is a backend this build accepts as a name, and what makes a
// Batch run safe is not this file: it is `fugaro doctor`'s gate, which refuses
// an installation that selects the name until its provisioning, IAM, logs,
// cost and reaper checks all pass (design compute-backend.md §4.4, §8.1 task
// 9). This test is the acceptance TestCloudBatchIsRefused became in the enable
// task (plan 2026-10-19-compute-backend.md Task 10): the refusal it replaced
// held the name back while the tasks that make a Batch run safe were unwritten
// (design §8.1 Task 2), and every one of them -- the opener and its config,
// the offline and live checks, the reaper's role and its provisioning, the
// reaper itself -- is merged. What did NOT change with it is the artifact
// boundary Global Constraint 13 leaves standing: `artifacts:` is not a key of
// this file (an artifact-producing run is a recipe's `mode: artifact`), so
// that refusal lives in internal/cli's validate_batch.go and the launch's own
// gate, and its cases are there.
func TestCloudBatchIsAccepted(t *testing.T) {
	if backend.CloudBatch != "cloud-batch" {
		t.Fatalf("backend.CloudBatch = %q: the constant and the config value must not drift", backend.CloudBatch)
	}
	c, err := Parse([]byte(sample + "backend: " + backend.CloudBatch + "\n"))
	if err != nil {
		t.Fatalf("backend: %s is refused: %v", backend.CloudBatch, err)
	}
	if c.Backend() != backend.CloudBatch {
		t.Fatalf("Backend() = %q, want %s: the name must select what the operator wrote rather than fall back to %s", c.Backend(), backend.CloudBatch, backend.CloudRun)
	}
	if c.BackendName != backend.CloudBatch {
		t.Fatalf("BackendName = %q, want the name as written", c.BackendName)
	}
	// An unknown name is still refused, and the refusal names both backends
	// this build knows, so the fix is in the message.
	_, err = Parse([]byte(sample + "backend: ecs-fargate\n"))
	if err == nil || !strings.Contains(err.Error(), "not a known backend") {
		t.Fatalf("err = %v, want an unknown backend", err)
	}
	if err != nil && (!strings.Contains(err.Error(), backend.CloudRun) || !strings.Contains(err.Error(), backend.CloudBatch)) {
		t.Fatalf("err = %q, want it to name both known backends", err)
	}
}

// The batch block is what the Cloud Batch backend reads (plan
// 2026-10-19-compute-backend.md Task 8 step 2): the installation facts a run's
// VM and job are built and placed from, which internal/cli/cloud.go's Batch
// opener turns into internal/backend/batch.Options. Nothing selects that
// opener — `backend: cloud-batch` is refused above — so this block changes
// nothing about what runs; it is what the seam's second implementation would
// be opened from, and it is validated where it is written.
const batchSample = "batch:\n" +
	"  image: us-central1-docker.pkg.dev/my-project/fugaro/fugaro:1.2\n" +
	"  machine_type: e2-standard-4\n" +
	"  boot_image: projects/my-project/global/images/family/fugaro-base\n" +
	"  network: projects/my-project/global/networks/fugaro\n" +
	"  subnetwork: projects/my-project/regions/us-central1/subnetworks/fugaro\n" +
	"  service_account: fugaro-runs@my-project.iam.gserviceaccount.com\n" +
	"  secrets:\n" +
	"    ANTHROPIC_API_KEY: projects/my-project/secrets/anthropic-api-key\n" +
	"    GITHUB_TOKEN: projects/my-project/secrets/github-token/versions/7\n" +
	"  socket_gid: 412\n" +
	"  task_timeout: 1h30m\n"

// TestBatchSectionReadsEveryField: each field of the block reaches the config
// as written, because a field the opener cannot read is a run launched with a
// default rather than with the installation's fact.
func TestBatchSectionReadsEveryField(t *testing.T) {
	c, err := Parse([]byte(sample + batchSample))
	if err != nil {
		t.Fatal(err)
	}
	b := c.Batch
	if b == nil {
		t.Fatal("the batch block was not read")
	}
	for _, f := range []struct{ name, got, want string }{
		{"image", b.Image, "us-central1-docker.pkg.dev/my-project/fugaro/fugaro:1.2"},
		{"machine_type", b.MachineType, "e2-standard-4"},
		{"boot_image", b.BootImage, "projects/my-project/global/images/family/fugaro-base"},
		{"network", b.Network, "projects/my-project/global/networks/fugaro"},
		{"subnetwork", b.Subnetwork, "projects/my-project/regions/us-central1/subnetworks/fugaro"},
		{"service_account", b.ServiceAccount, "fugaro-runs@my-project.iam.gserviceaccount.com"},
	} {
		if f.got != f.want {
			t.Errorf("batch.%s = %q, want %q", f.name, f.got, f.want)
		}
	}
	if b.SocketGID != 412 {
		t.Errorf("batch.socket_gid = %d, want 412 (the gid Check 57a read off the boot image)", b.SocketGID)
	}
	if want := map[string]string{
		"ANTHROPIC_API_KEY": "projects/my-project/secrets/anthropic-api-key",
		"GITHUB_TOKEN":      "projects/my-project/secrets/github-token/versions/7",
	}; !reflect.DeepEqual(b.Secrets, want) {
		t.Errorf("batch.secrets = %v, want %v", b.Secrets, want)
	}
	if d := c.BatchTaskTimeout(); d != 90*time.Minute {
		t.Errorf("BatchTaskTimeout() = %v, want the written 1h30m", d)
	}
	// The default is the same one Cloud Run's jobs get, so turning the backend
	// on does not silently change how long a run may take.
	plain, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if plain.Batch != nil {
		t.Error("a config with no batch block has one")
	}
	if d := plain.BatchTaskTimeout(); d != backend.MaxRunTime {
		t.Errorf("BatchTaskTimeout() with no block = %v, want backend.MaxRunTime (%v)", d, backend.MaxRunTime)
	}
	// The image is the credentials service's to read off the deployed job, so a
	// block without one parses.
	if _, err := Parse([]byte(sample + strings.Replace(batchSample, "  image: us-central1-docker.pkg.dev/my-project/fugaro/fugaro:1.2\n", "", 1))); err != nil {
		t.Errorf("a batch block with no image was refused: %v", err)
	}
	// Leaving the key out is how a config takes the default; writing 0 is not
	// (TestBatchSectionValidation below).
	if c, err := Parse([]byte(sample + strings.Replace(batchSample, "  task_timeout: 1h30m\n", "", 1))); err != nil {
		t.Fatal(err)
	} else if d := c.BatchTaskTimeout(); d != backend.MaxRunTime {
		t.Errorf("BatchTaskTimeout() with no task_timeout = %v, want the default", d)
	}
	// The ceiling is the largest timeout a config may write, and not a
	// refusal in disguise: at exactly backend.MaxRunTime the reaper's two
	// sources agree, so the boundary itself is accepted (the case above the
	// boundary is TestBatchSectionValidation's).
	if c, err := Parse([]byte(sample + strings.Replace(batchSample, "task_timeout: 1h30m", "task_timeout: "+backend.MaxRunTime.String(), 1))); err != nil {
		t.Errorf("a task_timeout of exactly backend.MaxRunTime (%v) was refused: %v", backend.MaxRunTime, err)
	} else if d := c.BatchTaskTimeout(); d != backend.MaxRunTime {
		t.Errorf("BatchTaskTimeout() = %v, want the written %v", d, backend.MaxRunTime)
	}
}

// TestBatchSectionValidation: every field is refused in the spelling the
// backend could not use, named by the key it was written under, and accepted
// in the spelling it could. The backend re-checks the same values where it is
// opened (internal/backend/batch's checkNetwork, checkDocker,
// checkServiceAccount); this is the copy that fails at parse, where the
// operator can still see which line to fix.
func TestBatchSectionValidation(t *testing.T) {
	replace := func(old, new string) string {
		s := strings.Replace(batchSample, old, new, 1)
		if s == batchSample {
			t.Fatalf("the test's own sample does not contain %q", old)
		}
		return sample + s
	}
	for name, tc := range map[string]struct{ yaml, msg string }{
		"untagged image":   {replace("fugaro:1.2", "fugaro"), "batch.image"},
		"spaced image":     {replace("fugaro:1.2", "fugaro 1.2"), "batch.image"},
		"cloud build type": {replace("e2-standard-4", "E2_HIGHCPU_8"), "batch.machine_type"},
		"bare boot image":  {replace("projects/my-project/global/images/family/fugaro-base", "fugaro-base"), "batch.boot_image"},
		"generation boot image": {
			replace("projects/my-project/global/images/family/fugaro-base", "projects/my-project/global/images/fugaro-base-v3"),
			"batch.boot_image",
		},
		"bare network": {replace("projects/my-project/global/networks/fugaro", "default"), "batch.network"},
		"other project network": {
			replace("projects/my-project/global/networks/fugaro", "projects/other/global/networks/fugaro"),
			"batch.network",
		},
		"bare subnetwork": {replace("projects/my-project/regions/us-central1/subnetworks/fugaro", "fugaro-subnet"), "batch.subnetwork"},
		"account id not an email": {
			replace("fugaro-runs@my-project.iam.gserviceaccount.com", "fugaro-runs"),
			"batch.service_account",
		},
		"negative gid": {replace("socket_gid: 412", "socket_gid: -1"), "batch.socket_gid"},
		// The secrets cases name the entry by position, never by its key: a
		// key that failed the environment-variable-name rule may itself be a
		// secret's value, so neither message repeats what it refused (the
		// assertions below hold both halves of that).
		"secret key with a dash": {
			replace("    ANTHROPIC_API_KEY:", "    ANTHROPIC-API-KEY:"),
			"batch.secrets: entry 1 of 2",
		},
		"secret value instead of a name": {
			replace("projects/my-project/secrets/anthropic-api-key", "sk-ant-not-a-secret-name"),
			"batch.secrets: entry 1 of 2",
		},
		"secret in another project's name shape": {
			replace("projects/my-project/secrets/anthropic-api-key", "my-project/anthropic-api-key"),
			"batch.secrets: entry 1 of 2",
		},
		"zero timeout":     {replace("task_timeout: 1h30m", "task_timeout: 0s"), "batch.task_timeout"},
		"negative timeout": {replace("task_timeout: 1h30m", "task_timeout: -5m"), "batch.task_timeout"},
		// A timeout past a run's own ceiling is refused, and this is the
		// reaper's requirement rather than a cap for its own sake: a run can
		// never be given more than backend.MaxRunTime (--total-timeout is
		// capped there), so a job sized longer is headroom no run can use --
		// while the reaper that runs from its own Cloud Run job's environment
		// has no config to read the number from and derives its bound from the
		// ceiling (internal/cli/reaper.go). The two would disagree about when
		// a live run has ended, and the disagreement deletes a running job.
		"timeout past a run's ceiling": {replace("task_timeout: 1h30m", "task_timeout: 30h"), "batch.task_timeout"},
		// An unparsable duration is refused by the decoder, which the two
		// spellings of a duration in this file share (config.Duration): the
		// message names the value and the syntax, not the key.
		"bad timeout": {replace("task_timeout: 1h30m", "task_timeout: soon"), "invalid duration \"soon\""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want it to name %s", err, tc.msg)
			}
		})
	}
	// Neither refusal may quote what it refused, on either side of the map: a
	// value written where a name belongs is the case this section exists to
	// catch, and a message that printed it would put the value in a log or a
	// terminal. The key slot needs this as much as the value slot -- an
	// environment variable name and an access key id can be spelled
	// identically, so a refused key may be the value (the same rule
	// internal/backend/batch/batch.go's checkSecrets follows).
	for _, tc := range []struct{ name, old, new, value string }{
		{"value in the name slot", "projects/my-project/secrets/anthropic-api-key", "sk-ant-not-a-secret-name", "sk-ant-not-a-secret-name"},
		{"value in the key slot", "    ANTHROPIC_API_KEY:", "    sk-ant-api03-EXAMPLE:", "sk-ant-api03-EXAMPLE"},
	} {
		err := func() error { _, err := Parse([]byte(replace(tc.old, tc.new))); return err }()
		if err == nil {
			t.Fatalf("%s: a secret's value was accepted", tc.name)
		}
		if strings.Contains(err.Error(), tc.value) {
			t.Errorf("%s: the refusal quotes the secret value: %v", tc.name, err)
		}
	}
	// A key that is spelled like a legal environment variable name is still
	// checked, and still accepted: nothing here can tell an access key id from
	// a variable's name when the two are spelled the same, which is the
	// limitation internal/backend/batch/batch.go's checkSecrets documents.
	// What the refusal above must never do is repeat it.
	if _, err := Parse([]byte(replace("    ANTHROPIC_API_KEY:", "    AKIAIOSFODNN7EXAMPLE:"))); err != nil {
		t.Errorf("a key spelled like an environment variable name is refused, and it may be one: %v", err)
	}
	// The refusal of a bad key does not name the other entry either: the
	// sample's GITHUB_TOKEN is a name here, so a message that mentioned it
	// would be quoting a key nobody refused.
	if _, err := Parse([]byte(replace("    ANTHROPIC_API_KEY:", "    sk-ant-api03-EXAMPLE:"))); err != nil &&
		strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Errorf("the key-slot refusal names another entry: %v", err)
	}
	// A missing gid is not a broken gid: 0 is the recorded state "this
	// installation has no socket", which the backend refuses a Docker run
	// against (internal/backend/batch's checkDocker).
	if _, err := Parse([]byte(replace("socket_gid: 412", "socket_gid: 0"))); err != nil {
		t.Errorf("socket_gid: 0 is refused: %v", err)
	}
}

// TestBatchSectionDoesNotSelectTheBackend: the block is what the opener reads,
// not what selects it. An installation that writes the whole section and no
// `backend` key still runs on Cloud Run, and `backend` is the one key that
// selects the other name (TestCloudBatchIsAccepted above).
func TestBatchSectionDoesNotSelectTheBackend(t *testing.T) {
	c, err := Parse([]byte(sample + batchSample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Backend() != backend.CloudRun {
		t.Fatalf("a config with a batch block selects %q, want %s", c.Backend(), backend.CloudRun)
	}
	// The whole section with the name on the line above it is the installation
	// an operator enables, and it parses: what refuses it, when it is not
	// provisioned, is `fugaro doctor` and not this file.
	if c, err := Parse([]byte(sample + batchSample + "backend: " + backend.CloudBatch + "\n")); err != nil || c.Backend() != backend.CloudBatch {
		t.Fatalf("the batch section with backend: %s parses to %v, %v, want it accepted and selected", backend.CloudBatch, c, err)
	}
	// And the block must not be a way to smuggle a second selection path in:
	// there is one key that names a backend, and it is `backend`. A `backend`
	// written *under* batch: is an unknown field of the block.
	if _, err := Parse([]byte(sample + batchSample + "  backend: cloud-batch\n")); err == nil || !strings.Contains(err.Error(), "backend") {
		t.Fatalf("err = %v, want batch.backend refused as an unknown field of the block", err)
	}
}

// The other fields fugaro update records: each is checked for shape.
func TestM5FieldsValidation(t *testing.T) {
	const good = "terraform:\n  state_bucket: fugaro-tfstate-my-project\n  alert_email: ops@example.com\n" +
		"  launchers: [\"user:a@example.com\", \"group:devs@example.com\"]\n  operators: [\"serviceAccount:ci@my-project.iam.gserviceaccount.com\", \"domain:example.com\"]\n" +
		"log_view: projects/my-project/locations/global/buckets/fugaro/views/runs\nscheduler_region: us-east4\n"
	c, err := Parse([]byte(sample + good))
	if err != nil {
		t.Fatal(err)
	}
	if c.Terraform.StateBucket != "fugaro-tfstate-my-project" || c.Terraform.AlertEmail != "ops@example.com" ||
		len(c.Terraform.Operators) != 2 || len(c.Terraform.Admins) != 2 ||
		c.LogView != "projects/my-project/locations/global/buckets/fugaro/views/runs" || c.SchedulerRegion != "us-east4" {
		t.Fatalf("parsed = %+v", c)
	}
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Parse(data); err != nil || again.Terraform.StateBucket != c.Terraform.StateBucket || again.LogView != c.LogView {
		t.Fatalf("round trip = %+v, %v", again, err)
	}
	for name, tc := range map[string]struct{ yaml, msg string }{
		"state bucket": {"terraform: { state_bucket: Bad_Bucket }\n", "terraform.state_bucket"},
		"alert email":  {"terraform: { alert_email: nobody }\n", "terraform.alert_email"},
		// Both spellings come back as the version-1 list they are: v1's
		// `launchers` folds into this version's operators, v1's `operators`
		// into its admins (foldLegacyLists).
		"launcher":         {"terraform: { launchers: [\"a@example.com\"] }\n", "terraform.operators"},
		"operator":         {"terraform: { operators: [\"owner:a@example.com\"] }\n", "terraform.admins"},
		"log view":         {"log_view: projects/my-project/buckets/fugaro/views/runs\n", "log_view"},
		"log view project": {"log_view: projects/My_Project/locations/global/buckets/fugaro/views/runs\n", "log_view"},
		"scheduler region": {"scheduler_region: us_east4\n", "scheduler_region"},
		"unknown field":    {"terraform: { bucket: x }\n", "bucket"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(sample + tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want ~%q", err, tc.msg)
			}
		})
	}
}

// An M4 config, without any of the new fields, marshals without them.
func TestM4ConfigMarshalsWithoutM5Fields(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"terraform", "compute_prices", "log_view", "scheduler_region", "registry_host", "github_app_id", "vertex"} {
		if strings.Contains(string(data), field) {
			t.Errorf("marshalled M4 config has %s:\n%s", field, data)
		}
	}
}

// Image builds record in the runs bucket, the only bucket a build account
// may write, whatever bucket_url says; with no runs_bucket, a gs://
// bucket_url names it, as fugaro update reads it.
func TestRecordBucketURL(t *testing.T) {
	for _, c := range []struct{ runs, bucketURL, want string }{
		{"fugaro-runs-x", "", "gs://fugaro-runs-x"},
		{"fugaro-runs-x", "gs://other-bucket", "gs://fugaro-runs-x"},
		{"fugaro-runs-x", "file:///tmp/runs", "gs://fugaro-runs-x"},
		{"", "gs://fugaro-runs-y", "gs://fugaro-runs-y"},
		{"", "file:///tmp/runs", ""},
	} {
		lc := &Config{RunsBucket: c.runs, Bucket: c.bucketURL}
		if got := lc.RecordBucketURL(); got != c.want {
			t.Errorf("runs_bucket %q, bucket_url %q: %q, want %q", c.runs, c.bucketURL, got, c.want)
		}
	}
}

// TestUnsetModeIsObserve: the installation's own config answers observe for a
// mode it does not write, whether it writes no budget block at all or writes
// one without a mode (AB2, R3, D3010). Unset used to mean off here, which is
// the reading this release ends: an installation with no mode has a gateway
// and a budget, and it refuses nothing (spec §2, §7).
//
// The word that was a mode until this release is the one exception, and it is
// the migration's: such a file still loads for `fugaro update` to rewrite it,
// and this answer echoes it as written rather than landing on observe, so the
// update's listing can name what it will remove (F22, AB8b). No reader but
// that listing and the rewrite itself asks this answer for it.
func TestUnsetModeIsObserve(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.BudgetMode() != BudgetObserve || c.Budget != nil {
		t.Fatalf("no block: mode %q, budget %+v", c.BudgetMode(), c.Budget)
	}
	if o, err := c.Overrides(); err != nil || len(o) != 0 {
		t.Fatalf("overrides = %v, %v", o, err)
	}
	c, err = Parse([]byte(sample + "budget: { per_run_usd: 5 }\n"))
	if err != nil || c.BudgetMode() != BudgetObserve {
		t.Fatalf("empty mode: %q, %v", c.BudgetMode(), err)
	}
	for _, mode := range []string{"observe", "enforce"} {
		c, err := Parse([]byte(sample + "budget: { mode: " + mode + ", per_run_usd: 5 }\n"))
		if err != nil || c.BudgetMode() != mode || c.Budget.PerRunUSD != 5 {
			t.Fatalf("%s: %q, %v", mode, c.BudgetMode(), err)
		}
	}
	// observe accounts only without a cap.
	if _, err := Parse([]byte(sample + "budget: { mode: observe }\n")); err != nil {
		t.Fatalf("observe without a cap: %v", err)
	}
	// The word is answered as written, and only so that the update can rewrite
	// it: it is not the mode the readers act on.
	c, err = Parse([]byte(sample + "budget: { mode: off, per_run_usd: 5 }\n"))
	if err != nil {
		t.Fatalf("a config that says the word no longer loads, so nothing could rewrite it (F22): %v", err)
	}
	if c.BudgetMode() != "off" {
		t.Fatalf("mode %q, want the word as written", c.BudgetMode())
	}
	if got := policy.Mode(c.BudgetMode()).Effective(); got != BudgetObserve {
		t.Errorf("the word resolves to %q, want %q: there is no off to act on", got, BudgetObserve)
	}
}

// TestUpdateCheckEnabled pins all three states: absent (on), explicit
// true (on), explicit false (off). Only "false" being tested before left
// a flipped condition (`*c.UpdateCheck` without the `||`, or an inverted
// `!*c.UpdateCheck`) free to survive for the "explicit true" case.
//
// Mutation: changing UpdateCheckEnabled's body to `return c.UpdateCheck ==
// nil` (dropping `|| *c.UpdateCheck`) makes "explicit true" wrongly report
// disabled.
func TestUpdateCheckEnabled(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if !c.UpdateCheckEnabled() {
		t.Error("no update_check key: UpdateCheckEnabled() = false, want true")
	}
	c, err = Parse([]byte(sample + "update_check: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.UpdateCheckEnabled() {
		t.Error("update_check: true: UpdateCheckEnabled() = false, want true")
	}
	c, err = Parse([]byte(sample + "update_check: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.UpdateCheckEnabled() {
		t.Error("update_check: false: UpdateCheckEnabled() = true, want false")
	}
}

func TestBudgetValidation(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, msg string }{
		"unknown mode":          {"budget: { mode: strict, per_run_usd: 5 }\n", "budget.mode"},
		"enforce without cap":   {"budget: { mode: enforce }\n", "per_run_usd"},
		"enforce zero cap":      {"budget: { mode: enforce, per_run_usd: 0 }\n", "per_run_usd"},
		"negative cap":          {"budget: { mode: observe, per_run_usd: -1 }\n", "per_run_usd"},
		"NaN cap":               {"budget: { mode: enforce, per_run_usd: .nan }\n", "per_run_usd"},
		"infinite cap":          {"budget: { mode: enforce, per_run_usd: .inf }\n", "per_run_usd"},
		"cap rounds to nothing": {"budget: { mode: enforce, per_run_usd: 0.0000001 }\n", "rounds to nothing"},
		"cap over 100000":       {"budget: { mode: enforce, per_run_usd: 100000.01 }\n", "per_run_usd"},
		"unknown field":         {"budget: { mode: observe, per_run: 5 }\n", "per_run"},
		"price without rates":   {"model_prices: { claude-sonnet-5-5: { cache_read: 0.1 } }\n", "input_per_m"},
		"negative price":        {"model_prices: { claude-sonnet-5-5: { input_per_m: -1, output_per_m: 10 } }\n", "claude-sonnet-5-5"},
		"negative image rate":   {"model_prices: { claude-sonnet-5-5: { input_per_m: 1, output_per_m: 10, image_tokens: -1 } }\n", "image_tokens"},
		"alias key":             {"model_prices: { sonnet: { input_per_m: 1, output_per_m: 10 } }\n", "alias"},
		"unknown price field":   {"model_prices: { claude-sonnet-5-5: { input_per_m: 1, output_per_m: 10, tokens: 3 } }\n", "tokens"},
		"two keys one model":    {"model_prices: { claude-haiku-4-5: { input_per_m: 1, output_per_m: 5 }, 'claude-haiku-4-5@20251001': { input_per_m: 1, output_per_m: 5 } }\n", "both price"},
		"half a tier":           {"model_prices: { claude-x-1: { input_per_m: 1, output_per_m: 5, long_context: { above_input_tokens: 200000, input_per_m: 2 } } }\n", "long_context"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(sample + tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.msg)
			}
		})
	}
	if _, err := Parse([]byte(sample + "budget: { mode: enforce, per_run_usd: 100000 }\n")); err != nil {
		t.Fatalf("the largest cap: %v", err)
	}
}

func TestModelPricesDefaults(t *testing.T) {
	c, err := Parse([]byte(sample + `model_prices:
  claude-sonnet-5-5: { input_per_m: 3, output_per_m: 15 }
  claude-mine-1:
    input_per_m: 1
    output_per_m: 5
    cache_write_5m: 1.5
    cache_read: 0
    long_context: { above_input_tokens: 200000, input_per_m: 2, output_per_m: 8 }
`))
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.Overrides()
	if err != nil || len(o) != 2 {
		t.Fatalf("overrides = %v, %v", o, err)
	}
	r := o["claude-sonnet-5-5"]
	if r.InputPerM != 3 || r.OutputPerM != 15 || r.CacheWrite5m != 1.25 || r.CacheWrite1h != 2 || r.CacheRead != 0.1 || r.WebSearchPer1k != 10 || r.LongContext != nil {
		t.Fatalf("defaults = %+v", r)
	}
	r = o["claude-mine-1"]
	if r.CacheWrite5m != 1.5 || r.CacheWrite1h != 2 || r.CacheRead != 0 || r.WebSearchPer1k != 10 {
		t.Fatalf("explicit values = %+v", r)
	}
	if lc := r.LongContext; lc == nil || lc.AboveInputTokens != 200000 || lc.InputPerM != 2 || lc.OutputPerM != 8 {
		t.Fatalf("long_context = %+v", r.LongContext)
	}
	// What the config says survives a write and a read.
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("round trip: %v\n%s", err, data)
	}
	if o2, err := back.Overrides(); err != nil || len(o2) != 2 || o2["claude-mine-1"].CacheRead != 0 {
		t.Fatalf("round trip overrides = %v, %v", o2, err)
	}
}

func TestModelPricesCarryAnImageRate(t *testing.T) {
	c, err := Parse([]byte(sample + `model_prices:
  deepseek/deepseek-v4.1-flash: { input_per_m: 0.3, output_per_m: 1.2, image_tokens: 6000 }
  claude-mine-1: { input_per_m: 1, output_per_m: 5, image_tokens: 0 }
`))
	if err != nil {
		t.Fatalf("a project that prices a model's images: %v", err)
	}
	o, err := c.Overrides()
	if err != nil {
		t.Fatal(err)
	}
	if got := o["deepseek/deepseek-v4.1-flash"].ImageTokens; got == nil || *got != 6000 {
		t.Fatalf("image_tokens = %v, want 6000", got)
	}
	// An explicit zero is a value, not an omission: it says the model takes
	// no image, exactly as the table's own 0 does.
	if got := o["claude-mine-1"].ImageTokens; got == nil || *got != 0 {
		t.Fatalf("image_tokens = %v, want an explicit 0", got)
	}
	// What the config says survives a write and a read.
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("round trip: %v\n%s", err, data)
	}
	o2, err := back.Overrides()
	if err != nil {
		t.Fatalf("round trip overrides: %v", err)
	}
	if got := o2["deepseek/deepseek-v4.1-flash"].ImageTokens; got == nil || *got != 6000 {
		t.Fatalf("round trip image_tokens = %v, want 6000", got)
	}
	// The zero is written and read back too: a Marshal that dropped it would
	// turn "this model takes no image" into "keep the ceiling it had".
	if got := o2["claude-mine-1"].ImageTokens; got == nil || *got != 0 {
		t.Fatalf("round trip image_tokens = %v, want the explicit 0", got)
	}
}

// perMLocalSample is the owner's own file with the cache prices written the
// way a provider's page prints them, in dollars per million tokens (D2646),
// at the version this release writes.
const perMLocalSample = `version: 2
name: aurora
gcp_project: my-project
region: us-central1
runs_bucket: my-runs
model_prices:
  claude-mine-1:
    input_per_m: 10
    output_per_m: 50
    cache_read_per_m: 1
    cache_write_5m_per_m: 12.5
    cache_write_1h_per_m: 20
`

// TestPerMConvertsToMultiplier: the owner's file may price a model's cache in
// dollars per million tokens, the way every list price it was copied from is
// printed. Loading folds the three per-million keys into the multiplier
// fields ModelPrice already carries, so what the binary reads — the policy
// node's prices, the shared copy and the job's FUGARO_MODEL_PRICES — is the
// multiplier under the old name, and a write back out keeps the spelling the
// owner chose (D2646 as amended).
func TestPerMConvertsToMultiplier(t *testing.T) {
	c, err := Parse([]byte(perMLocalSample))
	if err != nil {
		t.Fatalf("a file pricing the cache in dollars per million: %v", err)
	}
	mp := c.ModelPrices["claude-mine-1"]
	for _, tc := range []struct {
		key  string
		got  *float64
		want float64
	}{
		{"cache_read", mp.CacheRead, 0.1},
		{"cache_write_5m", mp.CacheWrite5m, 1.25},
		{"cache_write_1h", mp.CacheWrite1h, 2},
	} {
		if tc.got == nil || *tc.got != tc.want {
			t.Errorf("%s = %v, want the multiplier %g", tc.key, tc.got, tc.want)
		}
	}
	o, err := c.Overrides()
	if err != nil {
		t.Fatal(err)
	}
	r := o["claude-mine-1"]
	if r.InputPerM != 10 || r.OutputPerM != 50 || r.CacheRead != 0.1 || r.CacheWrite5m != 1.25 || r.CacheWrite1h != 2 {
		t.Fatalf("the rates a run gets = %+v", r)
	}
	// The env the gateway reads is the multipliers under the old names: the
	// job's wire is not where a new spelling may appear.
	env, err := o.Env()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env, `"cache_read":0.1`) || !strings.Contains(env, `"cache_write_5m":1.25`) || !strings.Contains(env, `"cache_write_1h":2`) {
		t.Errorf("FUGARO_MODEL_PRICES = %s, want the three multipliers under the old names", env)
	}
	for _, bad := range []string{"cache_read_per_m", "cache_write_5m_per_m", "cache_write_1h_per_m", "cache_read_mult", "cache_write_5m_mult", "cache_write_1h_mult"} {
		if strings.Contains(env, bad) {
			t.Errorf("FUGARO_MODEL_PRICES = %s, and the job's wire carries no new spelling: %s is in it", env, bad)
		}
	}
	// What the owner wrote survives a write and a read: the file keeps the
	// per-million keys, and never both spellings of one dimension.
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cache_read_per_m: 1\n", "cache_write_5m_per_m: 12.5\n", "cache_write_1h_per_m: 20\n"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("marshal = %s, want it to carry %q", data, want)
		}
	}
	for _, bad := range []string{"cache_read:", "cache_read_mult:", "cache_write_5m:", "cache_write_5m_mult:"} {
		if strings.Contains(string(data), bad) {
			t.Errorf("marshal = %s, want no second spelling %q", data, bad)
		}
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("round trip: %v\n%s", err, data)
	}
	o2, err := back.Overrides()
	if err != nil {
		t.Fatalf("round trip overrides: %v", err)
	}
	if back := o2["claude-mine-1"]; back.CacheRead != r.CacheRead || back.CacheWrite5m != r.CacheWrite5m || back.CacheWrite1h != r.CacheWrite1h {
		t.Fatalf("round trip rates = %+v, want %+v", back, r)
	}
}

// localFileWithPrices is the owner's own file — at the version this release
// writes, which is what makes it his rather than the published copy — with the
// model_prices body given, indented under the key.
func localFileWithPrices(body string) string {
	return "version: 2\nname: aurora\ngcp_project: my-project\nregion: us-central1\nruns_bucket: my-runs\nmodel_prices:\n" + body
}

// oneEntry is the smallest priced entry these tests build their documents
// from: a model the table does not have, at $10 in and $50 out per million.
const oneEntry = "  claude-mine-1:\n    input_per_m: 10\n    output_per_m: 50\n"

// TestTwoSpellingsRefused: one price written twice is a validation error
// naming both keys, for every dimension and every pair of its three
// spellings: the loader answers which number the owner meant by refusing
// rather than by picking one (D2646).
func TestTwoSpellingsRefused(t *testing.T) {
	for _, tc := range []struct{ name, keys string }{
		{"old and per_m", "cache_read: 0.1\n    cache_read_per_m: 1\n"},
		{"mult and per_m", "cache_read_mult: 0.1\n    cache_read_per_m: 1\n"},
		{"old and mult", "cache_read: 0.1\n    cache_read_mult: 0.1\n"},
		{"write old and per_m", "cache_write_5m: 1.25\n    cache_write_5m_per_m: 12.5\n"},
		{"write mult and per_m", "cache_write_1h_mult: 2\n    cache_write_1h_per_m: 20\n"},
		{"all three", "cache_write_1h: 2\n    cache_write_1h_mult: 2\n    cache_write_1h_per_m: 20\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(localFileWithPrices(oneEntry + "    " + tc.keys)))
			if err == nil {
				t.Fatal("an entry that writes one price twice is accepted")
			}
			first := strings.SplitN(tc.keys, ":", 2)[0]
			for _, want := range []string{"claude-mine-1", first} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("err = %v, want it to name %q", err, want)
				}
			}
		})
	}
	// A per-million price with no input price to read it against is refused
	// by name too: the division has nothing to divide by.
	_, err := Parse([]byte(localFileWithPrices("  claude-mine-1:\n    output_per_m: 50\n    cache_read_per_m: 1\n")))
	if err == nil || !strings.Contains(err.Error(), "cache_read_per_m") || !strings.Contains(err.Error(), "input_per_m") {
		t.Fatalf("err = %v, want one naming cache_read_per_m and input_per_m", err)
	}
}

// TestOldCacheReadWarns: the old cache keys still mean what they always
// meant — a multiple of input_per_m — and the owner's file is told so, in a
// note naming the key that says it (D2646). A file that writes only the new
// names draws nothing.
func TestOldCacheReadWarns(t *testing.T) {
	c, err := Parse([]byte(localFileWithPrices(oneEntry + "    cache_read: 0.1\n    cache_write_5m: 1.25\n")))
	if err != nil {
		t.Fatal(err)
	}
	w := c.Warnings()
	if len(w) != 2 {
		t.Fatalf("warnings = %v, want one per old key", w)
	}
	joined := strings.Join(w, "\n")
	for _, want := range []string{"model_prices.claude-mine-1.cache_read", "cache_read_mult", "cache_read_per_m", "model_prices.claude-mine-1.cache_write_5m", "cache_write_5m_mult"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings = %v, want %q in them", w, want)
		}
	}
	o, err := c.Overrides()
	if err != nil {
		t.Fatal(err)
	}
	if r := o["claude-mine-1"]; r.CacheRead != 0.1 || r.CacheWrite5m != 1.25 || r.CacheWrite1h != 2 {
		t.Fatalf("rates = %+v, want the old keys read as the multipliers they are", r)
	}
	// Neither the new names nor a file that writes none of the old keys is
	// deprecated.
	for _, tc := range []struct{ name, prices string }{
		{"named multipliers", "    cache_read_mult: 0.1\n    cache_write_5m_mult: 1.25\n"},
		{"per million", "    cache_read_per_m: 1\n    cache_write_1h_per_m: 20\n"},
		{"none at all", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse([]byte(localFileWithPrices(oneEntry + tc.prices)))
			if err != nil {
				t.Fatal(err)
			}
			if w := c.Warnings(); len(w) != 0 {
				t.Fatalf("warnings = %v, want none", w)
			}
		})
	}
}

// TestSharedKeepsOldSpelling: what this machine publishes is the multipliers
// under the old names, whatever the owner's own file spells, so a teammate
// whose Fugaro is older than the file reads the document it knows (D2646 as
// amended). The name the owner wrote stays in his own file.
func TestSharedKeepsOldSpelling(t *testing.T) {
	local, err := Parse([]byte(perMLocalSample))
	if err != nil {
		t.Fatal(err)
	}
	published, err := Parse([]byte(`version: 1
name: aurora
gcp_project: my-project
region: us-central1
runs_bucket: my-runs
model_prices:
  claude-other-1: { input_per_m: 10, output_per_m: 50, cache_read: 0.1 }
  claude-other-2: { input_per_m: 10, output_per_m: 50, cache_read_mult: 0.1 }
`))
	if err != nil {
		t.Fatalf("the published copy of another machine: %v", err)
	}
	for name, c := range map[string]*Config{
		"Shared":      local.Shared(),
		"MergeShared": MergeShared(published, local),
	} {
		t.Run(name, func(t *testing.T) {
			data, err := c.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			mp := c.ModelPrices["claude-mine-1"]
			if mp.CacheRead == nil || *mp.CacheRead != 0.1 || mp.CacheWrite5m == nil || *mp.CacheWrite5m != 1.25 || mp.CacheWrite1h == nil || *mp.CacheWrite1h != 2 {
				t.Errorf("%s: multipliers = %+v, want the ones the owner's file implies", name, mp)
			}
			if !strings.Contains(string(data), "cache_read: 0.1\n") {
				t.Errorf("%s = %s, want the multiplier under the old name", name, data)
			}
			for _, bad := range []string{"cache_read_per_m", "cache_read_mult", "cache_write_5m_per_m", "cache_write_1h_per_m"} {
				if strings.Contains(string(data), bad) {
					t.Errorf("%s = %s, and the new name %s must not be published", name, data, bad)
				}
			}
		})
	}
	// An entry the published copy already spelled with the new name goes back
	// out under the old one: the published document carries one spelling, and
	// it is the one a teammate's older Fugaro reads without refusing the file.
	merged := MergeShared(published, local)
	if got := merged.ModelPrices["claude-other-2"]; got.CacheRead == nil || *got.CacheRead != 0.1 || got.CacheReadMult != nil {
		t.Fatalf("the published entry = %+v, want the multiplier under the old name alone", got)
	}
	mergedData, err := merged.Marshal()
	if err != nil || !strings.Contains(string(mergedData), "cache_read: 0.1\n") || strings.Contains(string(mergedData), "cache_read_mult") {
		t.Fatalf("the republished copy = %s (%v), want the old name", mergedData, err)
	}
	// The owner's own file keeps the spelling he wrote.
	data, err := local.Marshal()
	if err != nil || !strings.Contains(string(data), "cache_read_per_m: 1\n") {
		t.Fatalf("the local file = %s (%v), want the dollars-per-million key it wrote", data, err)
	}
}

// TestSharedCopyNoWarning: the old keys in the published copy are the design,
// not a deprecation, so reading one draws no note — while the same keys in
// the owner's own file do. What tells the two apart is the version: every
// shared document is SharedVersion, because Shared stamps it that way for the
// teammate whose Fugaro is older than the file, and a local file this release
// has written is ConfigVersion.
func TestSharedCopyNoWarning(t *testing.T) {
	local, err := Parse([]byte(localFileWithPrices(oneEntry + "    cache_read: 0.1\n")))
	if err != nil {
		t.Fatal(err)
	}
	if w := local.Warnings(); len(w) != 1 {
		t.Fatalf("the owner's own file: warnings = %v, want the one note", w)
	}
	data, err := local.Shared().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "version: 1\n") {
		t.Fatalf("the published copy = %s, want it at SharedVersion", data)
	}
	shared, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if w := shared.Warnings(); len(w) != 0 {
		t.Fatalf("the published copy: warnings = %v, want none", w)
	}
	o, err := shared.Overrides()
	if err != nil || o["claude-mine-1"].CacheRead != 0.1 {
		t.Fatalf("the published copy reads as the multiplier: %v, %v", o["claude-mine-1"], err)
	}
}

func TestBudgetTokensAndModelsValidation(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, msg string }{
		"negative tokens":   {"budget: { max_run_tokens: -1 }\n", "max_run_tokens"},
		"empty list":        {"budget: { allowed_models: [] }\n", "allowed_models"},
		"alias":             {"budget: { allowed_models: [sonnet] }\n", "alias"},
		"latest alias":      {"budget: { allowed_models: [claude-sonnet-latest] }\n", "alias"},
		"empty entry":       {"budget: { allowed_models: [claude-sonnet-5-5, ''] }\n", "allowed_models[1]"},
		"space in entry":    {"budget: { allowed_models: ['claude-sonnet-5-5 '] }\n", "whitespace"},
		"duplicate entry":   {"budget: { allowed_models: [claude-sonnet-5-5, claude-sonnet-5-5] }\n", "listed twice"},
		"comma in entry":    {"budget: { allowed_models: ['claude-a,claude-b'] }\n", "allowed_models[0]"},
		"bogus mode":        {"budget: { mode: ENFORCE }\n", "budget.mode"},
		"tokens not number": {"budget: { max_run_tokens: lots }\n", "lots"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(sample + tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.msg)
			}
		})
	}
	c, err := Parse([]byte(sample + "budget: { max_run_tokens: 500000, allowed_models: [claude-sonnet-5-5, claude-haiku-4-5@20251001] }\n"))
	if err != nil || c.Budget.MaxRunTokens != 500000 || len(c.Budget.AllowedModels) != 2 {
		t.Fatalf("valid: %+v, %v", c.Budget, err)
	}
	// The two keys hold with the block's mode left out, which the answer reads
	// as observe (AB2, D3010).
	if c.BudgetMode() != BudgetObserve {
		t.Errorf("mode = %q", c.BudgetMode())
	}
}

func TestBudgetRTDBURLValidated(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://aurora-fp-default-rtdb.firebaseio.com": true,
		"http://aurora.firebaseio.com":                  false,
		"https://evil.example.com":                      false,
		"https://user@x.firebaseio.com":                 false,
		"http://127.0.0.1:9":                            false, // loopback only with no_auth
	} {
		c := &Config{Budget: &Budget{RTDBURL: url}}
		var problems []string
		c.validateBudget(func(f string, a ...any) { problems = append(problems, fmt.Sprintf(f, a...)) })
		if got := len(problems) == 0; got != ok {
			t.Errorf("%s: ok=%v, problems %v", url, got, problems)
		}
	}
	c := &Config{Budget: &Budget{RTDBURL: "http://127.0.0.1:9"}, Endpoints: Endpoints{NoAuth: true}}
	c.validateBudget(func(f string, a ...any) { t.Errorf("loopback with no_auth refused: "+f, a...) })
}

const firebaseBudget = `budget:
  mode: observe
  firebase_project: aurora-fp
  rtdb_url: https://aurora-fp-default-rtdb.firebaseio.com
  firebase_api_key: AIzaSyA0123456789abcdefghijklmnopqrstu
  token_signer: fugaro-token-signer@aurora-fp.iam.gserviceaccount.com
  unreachable_grace: 3m
`

func TestLocalConfigBudgetFirebaseKeys(t *testing.T) {
	c, err := Parse([]byte(sample + firebaseBudget + "terraform: { budget_admins: [\"user:boss@example.com\"] }\n"))
	if err != nil {
		t.Fatal(err)
	}
	b := c.Budget
	if b.FirebaseProject != "aurora-fp" || b.RTDBURL != "https://aurora-fp-default-rtdb.firebaseio.com" ||
		b.FirebaseAPIKey != "AIzaSyA0123456789abcdefghijklmnopqrstu" || b.TokenSigner != "fugaro-token-signer@aurora-fp.iam.gserviceaccount.com" ||
		b.Grace != 3*time.Minute || !slices.Equal(c.Terraform.BudgetAdmins, []string{"user:boss@example.com"}) {
		t.Fatalf("budget = %+v, admins %v", b, c.Terraform.BudgetAdmins)
	}
	// It writes back and reads again unchanged.
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(out)
	if err != nil || !reflect.DeepEqual(again.Budget, c.Budget) || !slices.Equal(again.Terraform.BudgetAdmins, c.Terraform.BudgetAdmins) {
		t.Fatalf("round trip: %v\n%s\n%+v", err, out, again.Budget)
	}
	for name, body := range map[string]string{
		"unknown key":     "budget: { mode: observe, firebase_projct: x }\n",
		"project":         "budget: { firebase_project: NOT-A-PROJECT }\n",
		"api key":         "budget: { firebase_api_key: \"has space\" }\n",
		"signer":          "budget: { token_signer: someone@example.com }\n",
		"grace too small": "budget: { unreachable_grace: 1s }\n",
		"grace too large": "budget: { unreachable_grace: 24h }\n",
		"grace above 3m":  "budget: { unreachable_grace: 10m }\n",
		"heartbeat":       "budget: { heartbeat: 15s }\n",
		"admin domain":    "terraform: { budget_admins: [\"domain:example.com\"] }\n",
		"admin wildcard":  "terraform: { budget_admins: [\"user:*@example.com\"] }\n",
		"admin bare":      "terraform: { budget_admins: [boss@example.com] }\n",
	} {
		if _, err := Parse([]byte(sample + body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBurnAlertConfigStrict(t *testing.T) {
	c, err := Parse([]byte(sample + "watch: { burn_alert_usd_per_hour: 12.5 }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if a := c.BurnAlert(); a == nil || *a != 12_500_000 {
		t.Fatalf("alert = %v", a)
	}
	if c, err = Parse([]byte(sample + "watch: { burn_alert_usd_per_hour: 0 }\n")); err != nil || c.BurnAlert() == nil || *c.BurnAlert() != 0 {
		t.Fatalf("0 is a valid alert: %v %v", c.BurnAlert(), err)
	}
	if c, err = Parse([]byte(sample)); err != nil || c.BurnAlert() != nil {
		t.Fatalf("unset must stay nil: %v %v", c.BurnAlert(), err)
	}
	for name, y := range map[string]string{
		"negative": "watch: { burn_alert_usd_per_hour: -1 }\n",
		"nan":      "watch: { burn_alert_usd_per_hour: .nan }\n",
		"inf":      "watch: { burn_alert_usd_per_hour: .inf }\n",
		"huge":     "watch: { burn_alert_usd_per_hour: 1e9 }\n",
		"string":   "watch: { burn_alert_usd_per_hour: fast }\n",
		"unknown":  "watch: { burn_alert: 1 }\n",
	} {
		if _, err := Parse([]byte(sample + y)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestProviderDecodeStrict(t *testing.T) {
	base := "name: belong\ngcp_project: edge-devel-dimi\nregion: us-east5\nruns_bucket: belong-runs\nrepos: {}\n"
	good := base + `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    route_fee_pct: 5.5
    models: ["deepseek/*"]
    allow_data_to: [edgeappinc/fugarosandbox, dimipaun/fugaro]
`
	c, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Providers["openrouter"]; p.Secret != "openrouter-api-key" || p.RouteFeePct != 5.5 || !p.AllowsData("dimipaun/fugaro") {
		t.Errorf("decoded provider = %+v", p)
	}
	if _, err := Parse([]byte(strings.Replace(good, "auth: bearer", "auth: bearer\n    api_key: sk-secret", 1))); err == nil {
		t.Error("an unknown provider field (api_key) was accepted")
	}
	if _, err := Parse([]byte(strings.Replace(good, "https://openrouter.ai/api", "http://openrouter.ai/api", 1))); err == nil || !strings.Contains(err.Error(), "providers.openrouter.base_url") {
		t.Errorf("plain http accepted or unnamed: %v", err)
	}
}

// TestProviderAllowDataToWrittenEmpty: through the operator's own door
// (`fugaro validate`, `fugaro update`): a provider whose allow_data_to was
// written with nothing under it -- an emptied block, a bare key, a `~`, or
// an explicit [] -- is refused at config-load time, because a null key
// decodes to the same nil slice as an absent one, which means every
// repository. Absent and ["*"] stay accepted (design §3a).
func TestProviderAllowDataToWrittenEmpty(t *testing.T) {
	base := "name: belong\ngcp_project: edge-devel-dimi\nregion: us-east5\nruns_bucket: belong-runs\nrepos: {}\n"
	head := base + `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["deepseek/*"]
`
	for name, tc := range map[string]struct {
		tail    string
		anyRepo bool
		refused bool
	}{
		"absent":              {"", true, false},
		"wildcard":            {"    allow_data_to: [\"*\"]\n", true, false},
		"listed":              {"    allow_data_to: [acme/app]\n", true, false},
		"explicit empty list": {"    allow_data_to: []\n", false, true},
		"null":                {"    allow_data_to:\n", false, true},
		"tilde":               {"    allow_data_to: ~\n", false, true},
		"only comments":       {"    allow_data_to:\n      # - acme/app\n", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := Parse([]byte(head + tc.tail))
			if tc.refused {
				if err == nil {
					t.Fatalf("a written-but-empty allow_data_to was accepted (anyRepo %v)", c.Providers["openrouter"].AllowsData("acme/anything"))
				}
				for _, want := range []string{"providers.openrouter.allow_data_to", "ambiguous", "[\"*\"]"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("err = %v, want it to mention %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := c.Providers["openrouter"].AllowsData("acme/anything"); got != tc.anyRepo {
				t.Errorf("AllowsData(acme/anything) = %v, want %v", got, tc.anyRepo)
			}
		})
	}
}

func TestClaudeAccountsDecodeStrict(t *testing.T) {
	base := "name: belong\ngcp_project: edge-devel-dimi\nregion: us-east5\nruns_bucket: belong-runs\nrepos: {}\n"
	good := base + `claude_accounts:
  acme-personal:
    allow_data_to: [edgeappinc/fugarosandbox, dimipaun/fugaro]
`
	c, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if a := c.ClaudeAccounts["acme-personal"]; !a.AllowsData("dimipaun/fugaro") {
		t.Errorf("decoded claude account = %+v", a)
	}
	if _, err := Parse([]byte(strings.Replace(good, "allow_data_to:", "secret: claude-oauth-token-acme-personal\n    allow_data_to:", 1))); err == nil {
		t.Error("an unknown claude_accounts field (secret) was accepted")
	}
	// Validate's wiring: a reserved or malformed name is refused, not
	// silently dropped (config.ValidateClaudeAccounts's own rules are
	// tested in internal/config; this only proves the call is wired in).
	bad := base + "claude_accounts:\n  default: {}\n"
	if _, err := Parse([]byte(bad)); err == nil || !strings.Contains(err.Error(), "claude_accounts.default") {
		t.Errorf("a reserved claude account name was accepted: %v", err)
	}
}

// TestClaudeAccountsDuplicateKeyRefused: two claude_accounts entries with
// the same name must not let the second silently win (a bucket writer or a
// hand-edited file repeating a key to mean something different from what a
// reviewer sees once). yaml.v3 already refuses a repeated mapping key by
// default; this pins that behavior for claude_accounts specifically, the
// same way ParseShared's own sharedTopLevel checks a repeated key.
func TestClaudeAccountsDuplicateKeyRefused(t *testing.T) {
	base := "name: belong\ngcp_project: edge-devel-dimi\nregion: us-east5\nruns_bucket: belong-runs\nrepos: {}\n"
	dup := base + "claude_accounts:\n  acme-personal:\n    allow_data_to: [acme/one]\n  acme-personal:\n    allow_data_to: [acme/two]\n"
	if _, err := Parse([]byte(dup)); err == nil {
		t.Fatal("a repeated claude_accounts key was accepted")
	} else if !strings.Contains(err.Error(), "acme-personal") {
		t.Errorf("the refusal does not name the repeated key: %v", err)
	}
}

func TestParseOldBaseImageKey(t *testing.T) {
	ref := "us-east5-docker.pkg.dev/p/fugaro-base/fugaro-web-node:dev-1"
	_, err := Parse([]byte(sample + "base_image: " + ref + "\n"))
	if err == nil {
		t.Fatal("a leftover base_image was accepted")
	}
	for _, want := range []string{"`base_image: " + ref + "` is now `base_images: {base: " + ref + "}`", "one base image per base kind"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	// Through Load, the message names the file as well.
	path := filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(path, []byte(sample+"base_image: "+ref+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "base_images: {base: "+ref+"}") {
		t.Errorf("Load error = %v", err)
	}
}

func TestBaseImages(t *testing.T) {
	c, err := Parse([]byte(sample + "base_images: { base: reg/fugaro-base:1 }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseImage("base") != "reg/fugaro-base:1" || c.BaseImage("history") != "" {
		t.Errorf("BaseImage = %v", c.BaseImages)
	}
	for name, yaml := range map[string]string{
		"unknown kind": "base_images: { rust: reg/x:1 }\n",
		"empty ref":    "base_images: { base: \"\" }\n",
		"spaces":       "base_images: { base: \"reg/x:1 reg/y:2\" }\n",
	} {
		if _, err := Parse([]byte(sample + yaml)); err == nil || !strings.Contains(err.Error(), "base_images") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// TestBaseImagesLegacyKindNamesTheMigrationDoc: a base_images key that is
// not a base kind (go, java-services, web-node included: each was removed
// in 0.7.0, not just any unrecognized string) names config.MigrationDoc,
// the same as the analogous base: refusals in config.Validate (validate.go,
// layer.go).
func TestBaseImagesLegacyKindNamesTheMigrationDoc(t *testing.T) {
	if _, err := Parse([]byte(sample + "base_images: { web-node: reg/x:1 }\n")); err == nil || !strings.Contains(err.Error(), config.MigrationDoc) {
		t.Errorf("err = %v, want it to name %s", err, config.MigrationDoc)
	}
}

// TestLocalConfigRefusesLegacyBaseImageKeys: the refusal of a base_images
// key of a removed kind names the exact key (base_images.<kind>), the fix
// (fugaro image refresh) and config.MigrationDoc.
func TestLocalConfigRefusesLegacyBaseImageKeys(t *testing.T) {
	for _, kind := range []string{"go", "web-node", "java-services"} {
		_, err := Parse([]byte(sample + "base_images:\n  " + kind + ": us-east5-docker.pkg.dev/p/fugaro-base/fugaro-" + kind + ":0.6.0\n"))
		if err == nil || !strings.Contains(err.Error(), "base_images."+kind) || !strings.Contains(err.Error(), "fugaro image refresh") ||
			!strings.Contains(err.Error(), config.MigrationDoc) {
			t.Errorf("%s: err = %v", kind, err)
		}
	}
}

// TestLocalConfigRefusesUnknownBaseImageKey: a base_images key that was
// never a base at all (not one of config.LegacyBaseKinds) is refused as
// "unknown base kind", not with the 0.7.0 removal message, which would
// falsely claim the cut removed it.
func TestLocalConfigRefusesUnknownBaseImageKey(t *testing.T) {
	_, err := Parse([]byte(sample + "base_images:\n  rust: us-east5-docker.pkg.dev/p/fugaro-base/fugaro-rust:0.6.0\n"))
	if err == nil || !strings.Contains(err.Error(), "base_images.rust") || !strings.Contains(err.Error(), `unknown base kind "rust"`) ||
		strings.Contains(err.Error(), "removed in 0.7.0") || strings.Contains(err.Error(), config.MigrationDoc) {
		t.Errorf("err = %v", err)
	}
}

func TestParseBaseImageFlag(t *testing.T) {
	for in, want := range map[string][2]string{
		"us-east5-docker.pkg.dev/p/fugaro-base/fugaro-base:dev-abc":      {"base", "us-east5-docker.pkg.dev/p/fugaro-base/fugaro-base:dev-abc"},
		"ghcr.io/dimipaun/fugaro-base@sha256:" + strings.Repeat("a", 64): {"base", "ghcr.io/dimipaun/fugaro-base@sha256:" + strings.Repeat("a", 64)},
		"base=reg/my-own-image:3":                                        {"base", "reg/my-own-image:3"}, // an explicit kind beats the name
	} {
		kind, ref, err := ParseBaseImageFlag(in)
		if err != nil || kind != want[0] || ref != want[1] {
			t.Errorf("%q = %q, %q, %v; want %v", in, kind, ref, err, want)
		}
	}
	for _, bad := range []string{"reg/some-image:1", "rust=reg/x:1", "base=", "reg/fugaro-rust:1", "go=reg/x:1"} {
		if _, _, err := ParseBaseImageFlag(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestBaseImageNameKind(t *testing.T) {
	for ref, want := range map[string]string{
		"ghcr.io/dimipaun/fugaro-base:1": "base", "reg/fugaro-base/fugaro-base:dev-a": "base",
		"reg/my-image:1": "", "reg/fugaro-rust:1": "", "ghcr.io/dimipaun/fugaro-go:1": "",
	} {
		if got := BaseImageNameKind(ref); got != want {
			t.Errorf("%s: kind %q, want %q", ref, got, want)
		}
	}
}

// A config with the project-creation endpoint and adopt mode's installation
// switches loads, and one of an older init (neither) still does.
func TestConfigWithEndpointAndAdoptKeysLoads(t *testing.T) {
	base := "version: 1\nname: belong\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: fugaro-runs-proj-1234\n"
	lc, err := Parse([]byte(base + "endpoints: { firebase_management: http://127.0.0.1:1/ }\nterraform: { registry_cleanup: on, no_log_isolation: true, budget_backend: true }\n"))
	if err != nil || lc.Endpoints.FirebaseManagement == "" || lc.Terraform.RegistryCleanup != "on" || !lc.Terraform.NoLogIsolation || !lc.Terraform.BudgetBackend {
		t.Fatalf("%+v, %v", lc, err)
	}
	if _, err := Parse([]byte(base)); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse([]byte(base + "terraform: { registry_cleanup: sometimes }\n")); err == nil {
		t.Error("a bad cleanup mode was accepted")
	}
}

// TestRepoBaseBranchValidated: a repo's base_branch reaches git, Cloud
// Build and `fugaro run`'s ref, so even a local config refuses a hostile
// one, by the same rule as fugaro.yaml's git.base_branch.
func TestRepoBaseBranchValidated(t *testing.T) {
	for _, ok := range []string{"main", "release/1.2", "dev_x"} {
		if _, err := Parse([]byte(strings.Replace(sample, "base_branch: main", "base_branch: "+ok, 1))); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{`"--upload-pack=x"`, `"main\n"`, `"a..b"`, `"$(id)"`, `"x y"`, `"\e[31m"`, `".hidden"`, `"main.lock"`, `"/x"`} {
		_, err := Parse([]byte(strings.Replace(sample, "base_branch: main", "base_branch: "+bad, 1)))
		if err == nil || !strings.Contains(err.Error(), "base_branch") {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
	// No base_branch at all is fine (the checkout's is used).
	if _, err := Parse([]byte(strings.Replace(sample, "base_branch: main, ", "", 1))); err != nil {
		t.Errorf("no base_branch: %v", err)
	}
}

// TestBuildBlockValidated: build.region goes into Cloud Build resource
// paths and build.machine_type into the build request.
func TestBuildBlockValidated(t *testing.T) {
	for _, ok := range []string{"build: { region: us-east5 }", "build: { machine_type: E2_HIGHCPU_32 }", "build: { machine_type: e2-medium }"} {
		if _, err := Parse([]byte(sample + ok + "\n")); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []struct{ yaml, want string }{
		{`build: { region: "us-east5/../../../projects/evil-proj/locations/us-east5" }`, "build.region"},
		{`build: { region: "x?alt=json#" }`, "build.region"},
		{`build: { region: "US-EAST5" }`, "build.region"},
		{`build: { machine_type: "E2 HIGHCPU" }`, "build.machine_type"},
		{`build: { machine_type: "x/../y" }`, "build.machine_type"},
		{`build: { machine_type: "` + strings.Repeat("A", 41) + `" }`, "build.machine_type"},
	} {
		if _, err := Parse([]byte(sample + bad.yaml + "\n")); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: err = %v", bad.yaml, err)
		}
	}
}

// TestRoutingInTheLocalConfig: the operator's config is the first definition
// site of the routing switch, so a switch it cannot act on is refused at load
// — a glob (D1a: an explicit list, never a pattern), a via it does not know,
// and a route no provider entry claims (D1b: openrouter resolves to a provider
// or it does not resolve at all). A valid switch loads, and an absent one is
// direct.
func TestRoutingInTheLocalConfig(t *testing.T) {
	if c, err := Parse([]byte(sample)); err != nil || c.Routing != nil {
		t.Fatalf("an absent switch: c.Routing = %+v, err = %v; want nil and no error", c.Routing, err)
	}
	ok := sample + "routing:\n  claude:\n    via: direct\n"
	c, err := Parse([]byte(ok))
	if err != nil {
		t.Fatalf("via: direct: %v", err)
	}
	if c.Routing == nil || c.Routing.Claude.ViaValue() != config.RouteDirect || len(c.Routing.Claude.Models) != 0 {
		t.Fatalf("via: direct: routing = %+v", c.Routing)
	}
	// A block with no Claude entry loads and means nothing here — it names no
	// route, so this loader reads it as it reads an absent block — but it is not
	// a statement that the switch is off: the surface that would act on it is
	// `project policy publish`, which refuses to turn an active node route off
	// unless the operator says so (the review of PR #414, and
	// TestProjectPolicyPublishRefusesARoutingBlockThatSaysNothing is where that
	// half lives: this package holds no policy node).
	for _, tc := range []struct{ name, block string }{
		{"an empty block", "routing: {}\n"},
		{"a claude with no value", "routing:\n  claude:\n"},
	} {
		c, err := Parse([]byte(sample + tc.block))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if c.Routing == nil || c.Routing.Claude != nil {
			t.Errorf("%s: routing = %+v, want a block that names no Claude switch", tc.name, c.Routing)
		}
	}
	for _, tc := range []struct{ name, block, msg string }{
		{"a glob", "routing:\n  claude:\n    via: openrouter\n    models: [claude-*]\n", "explicit list"},
		{"an unknown via", "routing:\n  claude:\n    via: somewhere-else\n    models: [claude-sonnet-5-5]\n", "routing.claude.via"},
		{"an empty list", "routing:\n  claude:\n    via: openrouter\n", "routing.claude.models"},
		{"an unclaimed route", "routing:\n  claude:\n    via: openrouter\n    models: [claude-sonnet-5-5]\n", "no provider entry claims it"},
	} {
		if _, err := Parse([]byte(sample + tc.block)); err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: err = %v, want a refusal naming %q", tc.name, err, tc.msg)
		}
	}

	// The positive case, and the reason the refusals above mean anything: a
	// config that *enables* the switch loads, from the file, and the one
	// resolver takes the model to the route that claims it. Without this case a
	// rule that refuses everything would pass, and "openrouter can never be
	// turned on" would be true of this package by accident (the security review
	// of this slice asked for exactly this test).
	claim := "providers:\n" +
		"  openrouter-claude:\n" +
		"    kind: anthropic-compat\n" +
		"    base_url: https://openrouter.ai/api/v1\n" +
		"    auth: bearer\n" +
		"    secret: openrouter-claude-key\n" +
		"    models: [\"anthropic/claude-sonnet-5.5\"]\n" +
		"    allow_data_to: [\"*\"]\n"
	routed, err := Parse([]byte(sample + claim + "routing:\n  claude:\n    via: openrouter\n    models: [claude-sonnet-5-5]\n"))
	if err != nil {
		t.Fatalf("a config that enables the switch was refused: %v", err)
	}
	route, sent, resolved := config.RoutingClaudeFor(routed.Routing.Claude, "claude-sonnet-5-5", routed.Providers)
	if !resolved || route != "openrouter-claude" || sent != "anthropic/claude-sonnet-5.5" {
		t.Errorf("RoutingClaudeFor = (%q, %q, %v), want the route entry's name and its own ID", route, sent, resolved)
	}
	// The same config with the model left out of the list is direct: the list
	// is the opt-in, not the route.
	if route, sent, resolved := config.RoutingClaudeFor(routed.Routing.Claude, "claude-opus-5-5", routed.Providers); !resolved || route != config.RouteDirect || sent != "claude-opus-5-5" {
		t.Errorf("an unlisted model = (%q, %q, %v), want the direct route", route, sent, resolved)
	}
}

// TestProjectBaseBranchValidated: the installation config's top-level
// base_branch is the project's default base branch, a sibling of repos:, so
// it reaches git, Cloud Build and a run's ref exactly as a repo's does and
// is held to the same rule. The refusal names the layer the value came
// from, because the same word is a per-repo key one level down.
func TestProjectBaseBranchValidated(t *testing.T) {
	c, err := Parse([]byte(sample + "base_branch: trunk\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseBranch != "trunk" {
		t.Errorf("BaseBranch = %q, want trunk", c.BaseBranch)
	}
	for _, ok := range []string{"main", "release/1.2", "dev_x"} {
		if _, err := Parse([]byte(sample + "base_branch: " + ok + "\n")); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{`"--upload-pack=x"`, `"main\n"`, `"a..b"`, `"$(id)"`, `"x y"`, `"/x"`} {
		_, err := Parse([]byte(sample + "base_branch: " + bad + "\n"))
		if err == nil || !strings.Contains(err.Error(), "the project's default base branch") {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
	// No project base_branch at all is fine: the checkout's or main is used.
	if c, err := Parse([]byte(sample)); err != nil || c.BaseBranch != "" {
		t.Errorf("no base_branch: %v, %q", err, c.BaseBranch)
	}
}

// TestProjectFollowupValidated: the project's follow-up trust (R1) is a local
// config key a publish copies into the node, so this file holds it to the node's
// own rule — an entry is a valid ID for either provider, with no duplicates —
// and refuses a bad one here rather than at the next publish or, worse, at the
// next run. A config that states no block carries none.
func TestProjectFollowupValidated(t *testing.T) {
	c, err := Parse([]byte(sample + "followup:\n  trusted: [\"12345\"]\n  allow_public: true\n"))
	if err != nil {
		t.Fatalf("the owner's followup block was refused: %v", err)
	}
	if c.Followup == nil || !slices.Equal(c.Followup.Trusted, []string{"12345"}) || !c.Followup.AllowPublic {
		t.Fatalf("Followup = %+v", c.Followup)
	}
	for _, tc := range []struct{ id, want string }{
		{"octocat", "not an account ID"},
		{"01234567", "not an account ID"},
		{"557058:00000000-0000-0000-0000-00000000000G", "not an account ID"},
		{"", "must not be empty"},
	} {
		_, err := Parse([]byte(sample + "followup:\n  trusted: [\"" + tc.id + "\"]\n"))
		if err == nil || !strings.Contains(err.Error(), "followup.trusted[0]") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err = %v, want a refusal at followup.trusted[0] naming %q", tc.id, err, tc.want)
		}
	}
	if _, err := Parse([]byte(sample + "followup:\n  trusted: [\"12345\", \"12345\"]\n")); err == nil || !strings.Contains(err.Error(), "listed twice") {
		t.Errorf("a duplicate entry: err = %v", err)
	}
	if c, err := Parse([]byte(sample)); err != nil || c.Followup != nil {
		t.Errorf("no followup block: err = %v, Followup = %+v", err, c.Followup)
	}
}

// TestProjectFollowupAcceptsBothProviders: one project-wide list serves
// repositories of both providers, so this file accepts an entry that is a valid
// ID for either — GitHub's numeric user ID or Bitbucket's account_id — even
// though no provider is known here (R2). The runner filters by provider at run
// time.
func TestProjectFollowupAcceptsBothProviders(t *testing.T) {
	for _, id := range []string{
		"1",
		"12345678901234567890",
		"557058:00000000-0000-0000-0000-000000000001",
		"5b10ac8d82e05b22cc7d4ef5",
	} {
		if _, err := Parse([]byte(sample + "followup:\n  trusted: [\"" + id + "\"]\n")); err != nil {
			t.Errorf("%q refused by the local config: %v", id, err)
		}
	}
}

// TestBitbucketAPIRootsParse: the owner's Bitbucket API-root allow-list is a
// local config key (D474), and this file's decoder is strict — a key it does
// not know refuses the whole document — so the list is unreadable until the
// field exists. It is carried as it is written, and it is dropped from the
// published shared config: the rule a root is held to is the node's
// (projectpolicy.ValidBitbucketAPIRoots), applied where the node is built
// (the publish calls projectpolicy.Decode through checkPolicyBytes), so there
// is no second copy of it here to drift from that one.
func TestBitbucketAPIRootsParse(t *testing.T) {
	c, err := Parse([]byte(sample + "bitbucket_api_roots: [https://api.bitbucket.example/2.0]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"https://api.bitbucket.example/2.0"}; !slices.Equal(c.BitbucketAPIRoots, want) {
		t.Errorf("BitbucketAPIRoots = %v, want %v", c.BitbucketAPIRoots, want)
	}
	if none, err := Parse([]byte(sample)); err != nil {
		t.Fatal(err)
	} else if none.BitbucketAPIRoots != nil {
		t.Errorf("a config that lists no root carries %v", none.BitbucketAPIRoots)
	}
	if s := c.Shared(); s.BitbucketAPIRoots != nil {
		t.Errorf("Shared() carries bitbucket_api_roots = %v, and it is published through the policy node instead", s.BitbucketAPIRoots)
	}
	if c.BitbucketAPIRoots == nil {
		t.Error("Shared() cleared the receiver's own list")
	}
}

// TestSecretRotationRecordRefused: the operator's rotation record — the period
// doctor measures against and the dates it reports — is refused at load rather
// than at doctor. A period or a date this file cannot use would turn into a
// check that silently says nothing: doctor reads a malformed date as a name it
// has no fact about, so the secret the operator recorded would drop out of the
// sweep without a word. Whether the name exists is doctor's to find; the shape
// is this document's, beside the other shape rules, and the refusal names the
// entry it read.
func TestSecretRotationRecordRefused(t *testing.T) {
	c, err := Parse([]byte(sample + "secret_rotation_days: 30\nsecret_expires:\n  bitbucket-token: \"2026-11-05\"\n"))
	if err != nil {
		t.Fatalf("the operator's own record was refused: %v", err)
	}
	if c.SecretRotationDays != 30 || c.SecretExpires["bitbucket-token"] != "2026-11-05" || len(c.SecretExpires) != 1 {
		t.Errorf("the record read as %d day(s) and %v", c.SecretRotationDays, c.SecretExpires)
	}
	// Zero is how the record says "no period", and it is what an absent key says
	// too: only a period doctor could measure against a negative age is refused.
	for _, ok := range []string{"secret_rotation_days: 0\n", ""} {
		c, err := Parse([]byte(sample + ok))
		if err != nil || c.SecretRotationDays != 0 {
			t.Errorf("%q: (%d, %v), want no period and no error", ok, c.SecretRotationDays, err)
		}
	}
	for _, tc := range []struct{ name, body, want string }{
		{"a negative period", "secret_rotation_days: -1\n", "secret_rotation_days must be zero or more days"},
		{"a period no age is outside", "secret_rotation_days: -30\n", "secret_rotation_days must be zero or more days"},
		{"a date in the operator's own spelling", "secret_expires:\n  bitbucket-token: \"05/11/2026\"\n", `secret_expires.bitbucket-token is not a date (YYYY-MM-DD)`},
		{"a date with a one-digit day", "secret_expires:\n  bitbucket-token: \"2026-11-5\"\n", "is not a date"},
		{"a date that does not exist", "secret_expires:\n  bitbucket-token: \"2026-02-30\"\n", "is not a date"},
		{"a date that is a number", "secret_expires:\n  bitbucket-token: 20261105\n", "is not a date"},
		{"a name with nothing in it", "secret_expires:\n  \"\": \"2026-11-05\"\n", "secret_expires has an entry with no secret name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse([]byte(sample + tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse = (%+v, %v), want an error naming %q", c, err, tc.want)
			}
			if strings.Contains(err.Error(), "05/11/2026") || strings.Contains(err.Error(), "2026-11-5") {
				t.Errorf("the refusal echoes the value: %v", err)
			}
		})
	}
}

// TestReviewFloorDecodeStrict is D722's owner half: the floor is a closed
// vocabulary twice over — the modes rigor names and the three levels — and
// both are refused at load, never dropped. A misspelt mode or level read as
// "no floor for that mode" would be a run that reviews less than the owner
// asked for, and nothing downstream can tell the misspelling from a mode the
// owner meant to leave alone.
func TestReviewFloorDecodeStrict(t *testing.T) {
	c, err := Parse([]byte(sample + "review_floor:\n  pro: [l2]\n  critical: [l2, l3]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string][]string{"pro": {"l2"}, "critical": {"l2", "l3"}}; !reflect.DeepEqual(c.ReviewFloor, want) {
		t.Fatalf("ReviewFloor = %v, want %v", c.ReviewFloor, want)
	}
	floor, err := c.ReviewFloorPolicy()
	if err != nil {
		t.Fatal(err)
	}
	if want := map[rigor.Rigor][]policy.Level{rigor.Pro: {policy.LevelL2}, rigor.Critical: {policy.LevelL2, policy.LevelL3}}; !reflect.DeepEqual(floor, want) {
		t.Errorf("ReviewFloorPolicy = %v, want %v", floor, want)
	}
	if none, err := Parse([]byte(sample)); err != nil {
		t.Fatal(err)
	} else if f, err := none.ReviewFloorPolicy(); err != nil || f != nil {
		t.Errorf("a config that sets no floor gives (%v, %v), want (nil, nil)", f, err)
	}

	// The key written with no mode under it is the other way to say "none",
	// and it is the spelling `fugaro project policy publish` reads as "take
	// the node's floor away on purpose" — an absent key keeps the node's floor
	// (internal/cli's buildProjectPolicy). The two differ in the field and not
	// in the floor: a written empty object is a non-nil empty map, an absent
	// key a nil one, and both parse to no floor.
	if empty, err := Parse([]byte(sample + "review_floor: {}\n")); err != nil {
		t.Fatal(err)
	} else if empty.ReviewFloor == nil {
		t.Error("a written empty object read as an absent key, so a publish cannot tell 'drop the floor' from silence about it")
	} else if f, err := empty.ReviewFloorPolicy(); err != nil || f != nil {
		t.Errorf("review_floor: {} gives (%v, %v), want (nil, nil)", f, err)
	}

	// Every name the vocabulary does not hold, and every shape of a floor that
	// says nothing, is a load error.
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"an unknown mode", "review_floor:\n  prod: [l2]\n", "is not a rigor mode"},
		{"a mode in another case", "review_floor:\n  Pro: [l2]\n", "is not a rigor mode"},
		{"an unknown level", "review_floor:\n  pro: [l4]\n", "is not a review level"},
		{"a level in another case", "review_floor:\n  pro: [L2]\n", "is not a review level"},
		{"a level that is a number", "review_floor:\n  pro: [2]\n", "is not a review level"},
		{"a repeated level", "review_floor:\n  pro: [l2, l2]\n", "is listed twice"},
		{"a mode with no level", "review_floor:\n  pro: []\n", "a floor with no level in it says nothing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse([]byte(sample + tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse = (%v, %v), want an error naming %q", c, err, tc.want)
			}
			// And the refusal is the loader's, not the node's: the same value
			// never reaches the publisher, which would otherwise write a floor
			// the runner then reads as a smaller one.
			if c != nil {
				if f, err := c.ReviewFloorPolicy(); err == nil {
					t.Errorf("ReviewFloorPolicy = (%v, nil), want the same refusal", f)
				}
			}
		})
	}
}

// TestReviewFloorNotInShared: the floor is the owner's, and it reaches a run
// through the policy node — which only the owner writes and the runner fails
// closed on — never through the shared config a launcher can write. Shared()
// drops it the way it drops update_check and base_branch, and MergeShared
// never takes it back from a published object: a floor in the runs bucket's
// shared file would be the launcher the floor exists to bind, setting it
// (docs/bucket-iam/spec.md §10 L1, L2).
func TestReviewFloorNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + "review_floor:\n  pro: [l2]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := c.Shared(); s.ReviewFloor != nil {
		t.Errorf("Shared() carries review_floor = %v, and it is published through the policy node instead", s.ReviewFloor)
	}
	if c.ReviewFloor == nil {
		t.Error("Shared() cleared the receiver's own floor")
	}
	published, err := Parse([]byte(sample + "review_floor:\n  critical: [l3]\n"))
	if err != nil {
		t.Fatal(err)
	}
	// The published object is the other machine's: its floor is dropped by
	// Shared before the merge sees it, so it cannot come back either.
	if merged := MergeShared(published, c); merged.ReviewFloor != nil {
		t.Errorf("MergeShared carried review_floor = %v from the published object", merged.ReviewFloor)
	}
	if b, err := c.Shared().Marshal(); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(b), "review_floor") {
		t.Errorf("the published file names review_floor:\n%s", b)
	}
}

// TestLayerFileIsTheProjectNameUnderProjects: the one local layer file is the
// project's own name, with .repos.yaml, beside its config (D830) — the path is
// a convention and nothing records it.
func TestLayerFileIsTheProjectNameUnderProjects(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"XDG_CONFIG_HOME": filepath.Join(dir, "xdg")}
	get := func(k string) string { return env[k] }
	p, err := ReposFile(get, "aurora")
	if err != nil || p != filepath.Join(dir, "xdg", "fugaro", "projects", "aurora.repos.yaml") {
		t.Fatalf("ReposFile = %q, %v", p, err)
	}
	// A name that is not a single path element would put the file, which
	// `fugaro update` writes as the owner's own layer, anywhere on the
	// machine — the same refusal ProjectPath makes.
	for _, name := range []string{"../x", "a/b", "", "Aurora", "-x", "x-", strings.Repeat("a", 41)} {
		if _, err := ReposFile(get, name); err == nil {
			t.Errorf("ReposFile accepted %q", name)
		}
	}
}

// TestTheLayerFileIsNeverAProject: the layer file sits in the projects/
// directory beside the project configs, so an installation that ends `fugaro
// update` with one must still hold exactly one project. A project name cannot
// contain a dot (config.ProjectNameRE), and the file's stem has one.
func TestTheLayerFileIsNeverAProject(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"XDG_CONFIG_HOME": filepath.Join(dir, "xdg")}
	get := func(k string) string { return env[k] }
	projects, err := ProjectsDir(get)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "aurora.yaml"), []byte("name: aurora\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	layer, err := ReposFile(get, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layer, []byte("version: 1\nproject: aurora\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Projects(get)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "aurora" {
		t.Errorf("Projects = %q with a layer file beside the project config, want [aurora]", got)
	}
}

// TestAProjectNamedLayerIsNotTheLayerFile: `foo-layer` is a project name, so
// project foo's layer file must not be project `foo-layer`'s config — nor the
// other way round, with `foo-layer`'s own layer file read as project `foo`'s.
func TestAProjectNamedLayerIsNotTheLayerFile(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"XDG_CONFIG_HOME": filepath.Join(dir, "xdg")}
	get := func(k string) string { return env[k] }
	projects, err := ProjectsDir(get)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "foo-layer.yaml"), []byte("name: foo-layer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Projects(get)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "foo-layer" {
		t.Fatalf("Projects = %q, want [foo-layer]", got)
	}
	foo, err := ReposFile(get, "foo")
	if err != nil {
		t.Fatal(err)
	}
	named, err := ReposFile(get, "foo-layer")
	if err != nil {
		t.Fatal(err)
	}
	if foo == named || foo == filepath.Join(projects, "foo-layer.yaml") {
		t.Errorf("project foo's layer file is %q, which is project foo-layer's config", foo)
	}
	if named != filepath.Join(projects, "foo-layer.repos.yaml") {
		t.Errorf("project foo-layer's layer file is %q", named)
	}
}

// TestLocalcfgDecodesTheAccountChoiceBlockStrictly is D873's block (spec
// §11.1): the project's default account, the per-stage overrides and the auto
// switch decode by name, and the block is held to the same strict decode as
// every other one — an unknown field inside it is an error, and so is a value
// the file's own reference rule refuses, because a key that names an account
// names a name a profile may carry. A name this file does not define is refused
// on the same terms, and the valid case below therefore defines the account it
// names.
func TestLocalcfgDecodesTheAccountChoiceBlockStrictly(t *testing.T) {
	defined := "claude_accounts:\n  team-b:\n    allow_data_to: [acme/web]\n"
	c, err := Parse([]byte(sample + defined + "default_claude_account: team-b\nclaude_account_auto: true\nstages:\n  review:\n    claude_account: team-b\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.DefaultClaudeAccount != "team-b" || !c.ClaudeAccountAuto {
		t.Errorf("decoded = %q, %v", c.DefaultClaudeAccount, c.ClaudeAccountAuto)
	}
	if got := c.ClaudeAccountStages["review"].ClaudeAccount; got != "team-b" {
		t.Errorf("stages.review.claude_account = %q, want team-b", got)
	}
	if c, err := Parse([]byte(sample)); err != nil {
		t.Fatal(err)
	} else if c.DefaultClaudeAccount != "" || c.ClaudeAccountAuto || len(c.ClaudeAccountStages) != 0 {
		t.Errorf("unset must stay unset: %q, %v, %v", c.DefaultClaudeAccount, c.ClaudeAccountAuto, c.ClaudeAccountStages)
	}
	for name, y := range map[string]string{
		"unknown field in the block":           "stages:\n  review:\n    account: team-b\n",
		"unknown field beside the key":         "claude_accounts_auto: true\n",
		"not a bool":                           "claude_account_auto: maybe\n",
		"not a reference":                      "default_claude_account: Team-B\n",
		"a reserved name":                      "stages:\n  review:\n    claude_account: bitbucket-token\n",
		"an over-long name":                    "default_claude_account: " + strings.Repeat("a", 32) + "\n",
		"an account this file does not define": "stages:\n  review:\n    claude_account: team-z\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(sample + defined + y))
			if err == nil {
				t.Fatal("accepted")
			}
			if name == "an account this file does not define" && !strings.Contains(err.Error(), "is not defined here") {
				t.Errorf("the refusal does not say the account is undefined: %v", err)
			}
		})
	}
}

// TestAccountChoiceKeysRefuseTheProjectsAnthropicKey: the account-choice keys
// ask a run's stages to choose an account, and neither of the account axis's
// non-account values is one — the sentinel this test is named after (the
// project's own Anthropic API key) and the provider key AK6a added beside it.
// config.ValidClaudeAccountRef admits both, because a profile's
// claude_accounts entry may name either, and these two keys are the second
// reader of those values — so without a refusal of its own each fell through to
// the defined-account lookup and was refused with "define it as claude_accounts:
// {anthropic-api-key--project: {allow_data_to: [owner/name]}}", the one entry
// config.ValidateClaudeAccounts refuses: one refusal naming what the other
// forbids, and no move the operator can make.
//
// What the test pins is the remedy. The sentence names the key the operator
// edits and tells them to drop it, and it names no claude_accounts entry. Both
// values are read in one loop because the rule is one rule
// (config.NonAccountChoiceMessage answers them together).
//
// Mutation (run, restore): drop the AxisNonAccountValue arm in choiceRefProblem
// — both keys go back to the lookup's sentence and every subtest goes red.
func TestAccountChoiceKeysRefuseTheProjectsAnthropicKey(t *testing.T) {
	for _, value := range []string{config.AnthropicKeyAccount, config.ProviderKeyAccount} {
		for _, tc := range []struct{ name, yaml, key string }{
			{"the project default", "default_claude_account: " + value + "\n", "default_claude_account"},
			{"a stage's own", "stages:\n  review:\n    claude_account: " + value + "\n", "stages.review.claude_account"},
		} {
			t.Run(value+"/"+tc.name, func(t *testing.T) {
				_, err := Parse([]byte(sample + tc.yaml))
				if err == nil {
					t.Fatalf("a config naming %s for %s was accepted: no job mounts this value as a Claude account", value, tc.key)
				}
				for _, banned := range []string{"claude_accounts", "allow_data_to"} {
					if strings.Contains(err.Error(), banned) {
						t.Errorf("the refusal names %q: %v — the account lookup's sentence prescribes claude_accounts: {%s: {allow_data_to: [owner/name]}}, an entry config.ValidateClaudeAccounts refuses, so it is a remedy nobody can carry out", banned, err, value)
					}
				}
				if !strings.Contains(err.Error(), tc.key) {
					t.Errorf("the refusal does not name the key the operator edits (%s): %v", tc.key, err)
				}
				if !strings.Contains(err.Error(), "drop the key") {
					t.Errorf("the refusal does not name the move that works (dropping the key): %v", err)
				}
			})
		}
	}
}

// TestVerifierAccountsDecode is the member's own shape: the operator's list of
// the addresses that may ask the credentials service's verify route, written
// where the policy node is built from and never in a reviewed repository's
// fugaro.yaml. The entries are bare addresses, and the node's rule — the one
// check both writers are held to — refuses the member spellings the
// installation's IAM lists are written with.
func TestVerifierAccountsDecode(t *testing.T) {
	c, err := Parse([]byte(sample + "verifier_accounts: [person-1@example.com, fugaro-coordinator@proj-1234.iam.gserviceaccount.com]\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"person-1@example.com", "fugaro-coordinator@proj-1234.iam.gserviceaccount.com"}
	if c.VerifierAccounts == nil || !slices.Equal(*c.VerifierAccounts, want) {
		t.Errorf("VerifierAccounts = %v, want %v", verifiersOf(c), want)
	}
	// The key absent is not the same value as the key written empty: the first
	// keeps what the node publishes, the second clears it (the rule below).
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if silent.VerifierAccounts != nil {
		t.Errorf("a config that says nothing about the list = %v, want nil", silent.VerifierAccounts)
	}
	empty, err := Parse([]byte(sample + "verifier_accounts: []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if empty.VerifierAccounts == nil || len(*empty.VerifierAccounts) != 0 {
		t.Errorf("VerifierAccounts = %v, want a written empty list", verifiersOf(empty))
	}
	for _, body := range []string{
		"verifier_accounts: [serviceAccount:person-1@example.com]\n",
		"verifier_accounts: [person-1]\n",
	} {
		if _, err := Parse([]byte(sample + body)); err == nil || !strings.Contains(err.Error(), "verifier_accounts") {
			t.Errorf("Parse(%q) = %v, want a refusal naming the entry", body, err)
		}
	}
}

// TestVerifierAccountsRuleKeepsTheNodesListWhenTheConfigIsSilent is one half of
// the one rule both writers apply (C3.9g1's tfvars writer and C3.9g3's
// publisher), stated once because the list reaches the service by two paths: a
// second operator whose config predates the key must neither publish a node
// without the list nor render the service's variable null, which would empty a
// route another machine set up. The other half is below: deletion is not how a
// route is turned off, so a written empty list is the spelling that clears it.
func TestVerifierAccountsRuleKeepsTheNodesListWhenTheConfigIsSilent(t *testing.T) {
	published := []string{"person-1@example.com"}
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := silent.VerifierAccountsEffective(published); !slices.Equal(got, published) {
		t.Errorf("a silent config takes %v, want the published %v", got, published)
	}
	stated, err := Parse([]byte(sample + "verifier_accounts: [person-2@example.com]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := stated.VerifierAccountsEffective(published), []string{"person-2@example.com"}; !slices.Equal(got, want) {
		t.Errorf("a config that states a list takes %v, want %v", got, want)
	}
}

func TestVerifierAccountsRuleTakesAnExplicitEmptyList(t *testing.T) {
	empty, err := Parse([]byte(sample + "verifier_accounts: []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := empty.VerifierAccountsEffective([]string{"person-1@example.com"}); len(got) != 0 {
		t.Errorf("a written empty list takes %v, want none: it is how the route is turned off on purpose", got)
	}
}

// TestVerifierAccountsNotInShared: the list is the operator's own, and the
// shared config is the file any launcher with objectAdmin on the runs bucket
// can write — a launcher who could write this list could admit its own address
// to the verify route. It is dropped here for bitbucket_api_roots' reason, and
// internal/cli's ParseShared refuses the key besides.
func TestVerifierAccountsNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + "verifier_accounts: [person-1@example.com]\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.VerifierAccounts != nil {
			t.Errorf("%s: verifier_accounts = %v", name, got.VerifierAccounts)
		}
		out, err := got.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(out), "verifier_accounts") {
			t.Errorf("%s: output carries verifier_accounts:\n%s", name, out)
		}
	}
	if len(verifiersOf(c)) != 1 {
		t.Error("Shared/MergeShared cleared the local list")
	}
}

// verifiersOf reads the verifier list out of a config for an assertion: the
// field is a pointer so that the owner's empty list survives a write, and a
// bare %v on the pointer would print its address instead of the list.
func verifiersOf(c *Config) []string {
	if c.VerifierAccounts == nil {
		return nil
	}
	return *c.VerifierAccounts
}

// catalogYAML is an operator's image catalog in the shape the spec writes one:
// two entries, one marked default, so a test can tell which entry it read and
// whether the marker survived.
const catalogYAML = `image_catalog:
  entries:
    - name: universal
      tags: [node]
      default: true
      source: { kind: image, image: ghcr.io/acme/agent:1.2 }
    - name: rust
      tags: [cargo]
      source: { kind: dockerfile, repo: acme/web, path: docker/agent.Dockerfile }
`

// TestLocalConfigCatalogIsDecodedAndKept is the other half of this task's red
// step: the local configuration gains the member, and a config that carries a
// catalog is decoded rather than dropped or refused by strict decoding. What it
// carries is the whole entry — the source's kind, the tags and the default
// marker — because the publisher copies this value into the node and a member
// lost here is an image no job can be built from.
func TestLocalConfigCatalogIsDecodedAndKept(t *testing.T) {
	c, err := Parse([]byte(sample + catalogYAML))
	if err != nil {
		t.Fatalf("a config carrying a catalog was refused: %v", err)
	}
	if c.ImageCatalog == nil || len(c.ImageCatalog.Entries) != 2 {
		t.Fatalf("image_catalog = %+v, want the file's two entries", c.ImageCatalog)
	}
	universal := c.ImageCatalog.Entries[0]
	if universal.Name != "universal" || !universal.Default {
		t.Errorf("entries[0] = %+v, want universal marked default", universal)
	}
	if !slices.Equal(universal.Tags, []string{"node"}) {
		t.Errorf("entries[0].tags = %v, want [node]", universal.Tags)
	}
	if universal.Source.Kind != config.SourceImage || universal.Source.Image != "ghcr.io/acme/agent:1.2" {
		t.Errorf("entries[0].source = %+v, want the prebuilt reference the file names", universal.Source)
	}
	rust := c.ImageCatalog.Entries[1]
	if rust.Source.Kind != config.SourceDockerfile || rust.Source.Repo != "acme/web" {
		t.Errorf("entries[1].source = %+v, want the repository and path the file names", rust.Source)
	}
	// The file's own catalog is what a publish sends, whether the node has one
	// or not (ImageCatalogEffective): a stated catalog is never silently
	// replaced by the node's, which is the direction the keep rule must never
	// move for this shape — the operator who edits the file means the edit.
	if got := c.ImageCatalogEffective(nil); got != c.ImageCatalog {
		t.Errorf("a config that states a catalog takes %+v, want its own", got)
	}
	if got := c.ImageCatalogEffective(&config.Catalog{Entries: []config.Entry{{Name: "other"}}}); got != c.ImageCatalog {
		t.Errorf("a config that states a catalog takes %+v, want its own over the node's", got)
	}
	// It is written back, so the file the operator reads is the file this
	// Fugaro parsed.
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "image_catalog") {
		t.Errorf("the marshalled config has no image_catalog:\n%s", out)
	}
	// The member is held to the node's own rule, the way the verifier list and
	// the floor are: config.ValidateCatalog is the one function both carriers
	// apply, so a file this loader accepts is one the node's decoder accepts.
	if _, err := Parse([]byte(sample + "image_catalog:\n  entries:\n    - name: Universal\n      source: { kind: image, image: ghcr.io/acme/agent:1.2 }\n")); err == nil {
		t.Error("a catalog entry with an illegal name was accepted")
	}
	if _, err := Parse([]byte(sample + "image_catalog:\n  entries:\n    - name: a\n      source: { kind: image }\n")); err == nil {
		t.Error("a source with no image was accepted")
	}
}

// TestLocalConfigCatalogKeepsThePublishedOneWhenSilent: the keep rule this
// task is about (D1140, D1156). A machine whose file says nothing about the
// catalog must not publish a node without the operator's — a teammate's config
// or a CI box's would leave every repository that names an entry with nothing
// to run — while a file that writes an empty catalog is how the published one
// is taken away on purpose, and a project with no catalog at either end
// publishes no member at all.
func TestLocalConfigCatalogKeepsThePublishedOneWhenSilent(t *testing.T) {
	published := &config.Catalog{Entries: []config.Entry{{
		Name: "universal", Default: true,
		Source: config.Source{Kind: config.SourceImage, Image: "ghcr.io/acme/agent:1.2"},
	}}}
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := silent.ImageCatalogEffective(published); got != published {
		t.Errorf("a silent config takes %+v, want the published catalog", got)
	}
	if got := silent.ImageCatalogEffective(nil); got != nil {
		t.Errorf("a silent config beside a node with no catalog takes %+v, want nothing published", got)
	}
	stated, err := Parse([]byte(sample + catalogYAML))
	if err != nil {
		t.Fatal(err)
	}
	if got := stated.ImageCatalogEffective(published); got != stated.ImageCatalog {
		t.Errorf("a config that states a catalog takes %+v, want its own", got)
	}
	empty, err := Parse([]byte(sample + "image_catalog: { entries: [] }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := empty.ImageCatalogEffective(published); got != nil {
		t.Errorf("a written empty catalog takes %+v, want none: it is how a published catalog is removed on purpose", got)
	}
}

// TestImageCatalogNotInShared: the catalog is the owner's and travels the
// verifier list's way. The shared config is the file any launcher with
// objectAdmin on the runs bucket can write, and the catalog is what decides
// which image a run's job executes in and which Dockerfile a build fetches, so
// a launcher who could write this key would be choosing the code every
// teammate's runs run. internal/cli's ParseShared refuses the key besides.
func TestImageCatalogNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + catalogYAML))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.ImageCatalog != nil {
			t.Errorf("%s: image_catalog = %+v", name, got.ImageCatalog)
		}
		out, err := got.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(out), "image_catalog") {
			t.Errorf("%s: output carries image_catalog:\n%s", name, out)
		}
	}
	if c.ImageCatalog == nil {
		t.Error("Shared/MergeShared cleared the local catalog")
	}
}

// imageMapYAML is the map and the bake switch as `fugaro image map set` and
// `fugaro settings set` write them, on the sample's own repository, mapped to
// the catalog fixture's own entry name.
const imageMapYAML = `image_map:
  acme/web: universal
bake_repos: false
`

// TestLocalConfigImageMapAndBakeSwitchDecode: the two keys the node's members
// are read from (D1901, D1906) are this file's own, strict decoding carries
// them, and the switch is a pointer so a written false is told from silence.
func TestLocalConfigImageMapAndBakeSwitchDecode(t *testing.T) {
	c, err := Parse([]byte(sample + imageMapYAML))
	if err != nil {
		t.Fatalf("a config carrying the map and the switch: %v", err)
	}
	if got := c.ImageMap["acme/web"]; got != "universal" {
		t.Errorf("image_map = %v, want the entry the file names for acme/web", c.ImageMap)
	}
	if c.BakeRepos == nil {
		t.Fatal("BakeRepos = nil, want the written false: an absent key and a written true are one statement, and only a written false says anything")
	}
	if *c.BakeRepos {
		t.Errorf("BakeRepos = %v, want false", *c.BakeRepos)
	}
}

// TestLocalConfigImageMapHeldToTheNodesRule: the map is copied into the policy
// node, so this loader holds it to the node's own pair of rules — the key is a
// repository name in the canonical form a --repo is looked up by, and the value
// is a catalog entry name. A file this loader accepted while the node refused
// it would be a mapping that never reaches a run.
func TestLocalConfigImageMapHeldToTheNodesRule(t *testing.T) {
	for _, tc := range []struct{ name, yaml, wants string }{
		{"a key that is not a repository name", "image_map:\n  acme: universal\n", "an image_map key is a repository name"},
		{"a key in another case", "image_map:\n  Acme/Web: universal\n", "an image_map key is a repository name"},
		{"a value that is not an entry name", "image_map:\n  acme/web: Universal\n", config.CatalogNameMessage},
		{"a value that is empty", "image_map:\n  acme/web: \"\"\n", config.CatalogNameMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(sample + tc.yaml))
			if err == nil {
				t.Fatalf("%s was accepted, and the node refuses it", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wants) {
				t.Errorf("the refusal = %v, want it to name %q", err, tc.wants)
			}
		})
	}
	// And the empty map is not one of them: a written map with no entry is how
	// a published mapping is taken away on purpose (ImageMapEffective).
	if _, err := Parse([]byte(sample + "image_map: {}\n")); err != nil {
		t.Errorf("a written empty map was refused: %v", err)
	}
	// The key of that refusal is this file's own text, and the check it failed
	// is exactly the one a key of any character fails: it is printed escaped,
	// the way every other name this loader refuses is, so a direction mark
	// cannot reorder the line it appears on.
	const bidi = "\u202e" // RIGHT-TO-LEFT OVERRIDE
	_, err := Parse([]byte(sample + "image_map:\n  \"acme/" + bidi + "app\": universal\n"))
	if err == nil {
		t.Fatal("a key carrying a direction mark was accepted")
	}
	if strings.Contains(err.Error(), bidi) {
		t.Errorf("the refusal prints the key's direction mark raw: %q", err.Error())
	}
	if !strings.Contains(err.Error(), `image_map.acme/\u202eapp`) {
		t.Errorf("the refusal does not name the key escaped: %q", err.Error())
	}
}

// TestLocalConfigImageMapKeepsThePublishedOneWhenSilent: the keep rule the
// catalog has, for the catalog's reason (D1906). A machine whose file says
// nothing about the map must not publish a node that unmaps every repository —
// every job would fall back to the default entry — while a written empty map is
// how a published one is taken away on purpose, and a project that maps nothing
// at either end publishes no member at all.
func TestLocalConfigImageMapKeepsThePublishedOneWhenSilent(t *testing.T) {
	published := map[string]string{"acme/web": "universal"}
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := silent.ImageMapEffective(published); !reflect.DeepEqual(got, published) {
		t.Errorf("a silent config takes %v, want the published map", got)
	}
	if got := silent.ImageMapEffective(nil); got != nil {
		t.Errorf("a silent config beside a node with no map takes %v, want nothing published", got)
	}
	stated, err := Parse([]byte(sample + imageMapYAML))
	if err != nil {
		t.Fatal(err)
	}
	if got := stated.ImageMapEffective(published); !reflect.DeepEqual(got, stated.ImageMap) {
		t.Errorf("a config that states a map takes %v, want its own", got)
	}
	empty, err := Parse([]byte(sample + "image_map: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := empty.ImageMapEffective(published); got != nil {
		t.Errorf("a written empty map takes %v, want none: it is how a published map is removed on purpose", got)
	}
}

// repoImagesYAML is the repository-to-image map as L11 writes it (D3370,
// D3371), on the sample's own repository at its provider.
const repoImagesYAML = `repo_images:
  github/acme/web: universal
`

// TestLocalRepoImagesDecoded: the member the node's map is published from
// (D3371) is this file's own, strict decoding carries it under its canonical
// provider/owner/name keys, and the loader holds it to the node's rule as T0's
// decode does — a key the node refuses is refused here, and a key at a provider
// this release does not serve is kept (R10), so a later release that adds one
// cannot make this loader refuse the node.
func TestLocalRepoImagesDecoded(t *testing.T) {
	c, err := Parse([]byte(sample + repoImagesYAML))
	if err != nil {
		t.Fatalf("a config carrying repo_images: %v", err)
	}
	if got := c.RepoImages["github/acme/web"]; got != "universal" {
		t.Errorf("repo_images = %v, want the entry the file names for github/acme/web", c.RepoImages)
	}
	// The provider is held to its SHAPE (task.ValidProvider) and not to
	// config.Providers (R10): a well-shaped key at a provider this release does
	// not know is kept and serves nothing, never refused.
	unknown, err := Parse([]byte(sample + "repo_images:\n  gitlab/acme/web: universal\n"))
	if err != nil {
		t.Fatalf("a key at a provider this release does not serve was refused: %v", err)
	}
	if unknown.RepoImages["gitlab/acme/web"] != "universal" {
		t.Errorf("repo_images = %v, want the unknown provider's key kept (R10)", unknown.RepoImages)
	}
	for _, tc := range []struct{ name, yaml, wants string }{
		{"a key with no provider", "repo_images:\n  acme/web: universal\n", "a repo_images key is <provider>/<owner>/<name>"},
		{"a key in another case", "repo_images:\n  github/Acme/Web: universal\n", "a repo_images key is <provider>/<owner>/<name>"},
		{"a provider that is not a shape", "repo_images:\n  GitHub/acme/web: universal\n", "a repo_images key is <provider>/<owner>/<name>"},
		{"a value that is not an entry name", "repo_images:\n  github/acme/web: Universal\n", config.CatalogNameMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(sample + tc.yaml))
			if err == nil {
				t.Fatalf("%s was accepted, and the node refuses it", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wants) {
				t.Errorf("the refusal = %v, want it to name %q", err, tc.wants)
			}
		})
	}
	// The key is this file's own text, escaped the way every other refused name
	// is, so a direction mark cannot reorder the line it appears on.
	const bidi = "‮" // RIGHT-TO-LEFT OVERRIDE
	_, err = Parse([]byte(sample + "repo_images:\n  \"github/acme/" + bidi + "web\": universal\n"))
	if err == nil {
		t.Fatal("a key carrying a direction mark was accepted")
	}
	if strings.Contains(err.Error(), bidi) {
		t.Errorf("the refusal prints the key's direction mark raw: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "repo_images.github/acme/\\u202eweb") {
		t.Errorf("the refusal does not name the key escaped: %q", err.Error())
	}
	// A written map with no entry is how a published mapping is taken away on
	// purpose (RepoImagesEffective), not a refusal.
	if _, err := Parse([]byte(sample + "repo_images: {}\n")); err != nil {
		t.Errorf("a written empty map was refused: %v", err)
	}
}

// TestEffectivePrefersAnyRepoImages is R2's order and the constraint the lift
// hangs on: any repo_images wins over any image_map — this file's first, then
// the node's — and the legacy map is read only when neither place carries
// repo_images, this file's first again. The node's half is T0's
// projectpolicy.Policy.EffectiveRepoImages, and this reader is what fills
// catalog.ImageRequest's RepoImages or LegacyMap.
func TestEffectivePrefersAnyRepoImages(t *testing.T) {
	local := func(t *testing.T, yaml string) *Config {
		t.Helper()
		c, err := Parse([]byte(sample + yaml))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	nodeNew := &projectpolicy.Policy{RepoImages: projectpolicy.RepoImages{"github/acme/web": "node-new"}}
	nodeOld := &projectpolicy.Policy{ImageMap: map[string]string{"acme/web": "node-old"}}
	// The red step: a local image_map beside a node repo_images reads the
	// node's, because any repo_images wins over any image_map.
	got, fromRepo := local(t, imageMapYAML).RepoImagesEffective(nodeNew)
	if !fromRepo || !reflect.DeepEqual(got, map[string]string{"github/acme/web": "node-new"}) {
		t.Errorf("a local image_map beside a node repo_images reads (%v, %v), want the node's repo_images", got, fromRepo)
	}
	// This file's repo_images wins over the node's, and over a node image_map.
	got, fromRepo = local(t, repoImagesYAML).RepoImagesEffective(nodeNew)
	if !fromRepo || !reflect.DeepEqual(got, map[string]string{"github/acme/web": "universal"}) {
		t.Errorf("a local repo_images beside a node repo_images reads (%v, %v), want this file's", got, fromRepo)
	}
	got, fromRepo = local(t, repoImagesYAML).RepoImagesEffective(nodeOld)
	if !fromRepo || !reflect.DeepEqual(got, map[string]string{"github/acme/web": "universal"}) {
		t.Errorf("a local repo_images beside a node image_map reads (%v, %v), want this file's repo_images", got, fromRepo)
	}
	// The legacy map, and only then: the node's when this file is silent, this
	// file's when it states one.
	got, fromRepo = local(t, "").RepoImagesEffective(nodeOld)
	if fromRepo || !reflect.DeepEqual(got, map[string]string{"acme/web": "node-old"}) {
		t.Errorf("a silent config beside a node image_map reads (%v, %v), want the node's legacy map", got, fromRepo)
	}
	got, fromRepo = local(t, imageMapYAML).RepoImagesEffective(nodeOld)
	if fromRepo || !reflect.DeepEqual(got, map[string]string{"acme/web": "universal"}) {
		t.Errorf("a local image_map beside a node image_map reads (%v, %v), want this file's", got, fromRepo)
	}
	// A written empty repo_images takes the node's away on purpose, and no
	// legacy map is read behind it.
	got, fromRepo = local(t, "repo_images: {}\n").RepoImagesEffective(nodeNew)
	if !fromRepo || len(got) != 0 {
		t.Errorf("a written empty repo_images beside a node repo_images reads (%v, %v), want nothing and no legacy map", got, fromRepo)
	}
	// Nothing anywhere, and a node this machine has none of.
	if got, fromRepo = local(t, "").RepoImagesEffective(nil); got != nil || fromRepo {
		t.Errorf("a silent config beside no node reads (%v, %v), want nothing", got, fromRepo)
	}
}

// TestLocalConfigBakeSwitchKeepsThePublishedOneWhenSilent: the switch's own
// keep rule. A machine whose config predates the key must not publish a node
// that turns baking off for the project, and a written true and a written false
// are both this machine's answer and both win over the node's.
func TestLocalConfigBakeSwitchKeepsThePublishedOneWhenSilent(t *testing.T) {
	yes, no := true, false
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := silent.BakeReposEffective(&no); got != &no {
		t.Errorf("a silent config takes %v, want the published switch", got)
	}
	if got := silent.BakeReposEffective(nil); got != nil {
		t.Errorf("a silent config beside a node with no switch takes %v, want nothing published", got)
	}
	stated, err := Parse([]byte(sample + "bake_repos: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := stated.BakeReposEffective(&yes); got != stated.BakeRepos || *got {
		t.Errorf("a config that writes false takes %v, want its own false", got)
	}
	on, err := Parse([]byte(sample + "bake_repos: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := on.BakeReposEffective(&no); got != on.BakeRepos || !*got {
		t.Errorf("a config that writes true takes %v, want its own true", got)
	}
}

// TestLocalConfigTriageKeepsThePublishedSwitchWhenSilent: the triage switch's
// keep rule (D1854), which is the bake switch's with a sharper cost on the
// wrong reading: a machine whose config predates the key must not publish a
// node that turns the stage back on for every run of the project, and a written
// false is this machine's own answer and wins over the node's. A written true
// is an answer too — the node carries what the file states — and it is the one
// value that changes nothing for a reader (absent and true are one statement,
// config.Agent.TriageOn).
func TestLocalConfigTriageKeepsThePublishedSwitchWhenSilent(t *testing.T) {
	yes, no := true, false
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := silent.TriageEffective(&no); got != &no {
		t.Errorf("a silent config takes %v, want the published switch", got)
	}
	if got := silent.TriageEffective(nil); got != nil {
		t.Errorf("a silent config beside a node that states no switch takes %v, want nothing published", got)
	}
	off, err := Parse([]byte(sample + "triage: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := off.TriageEffective(&yes); got != off.Triage || *got {
		t.Errorf("a config that writes false takes %v, want its own false: the switch only ever moves down", got)
	}
	on, err := Parse([]byte(sample + "triage: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := on.TriageEffective(&no); got != on.Triage || !*got {
		t.Errorf("a config that writes true takes %v, want its own true", got)
	}
	// The key is modelled, so a value that is not a switch is refused where it
	// is written rather than published half-read.
	if _, err := Parse([]byte(sample + "triage: nope\n")); err == nil {
		t.Error("a local config whose triage is a word was accepted")
	}
}

// TestImageMapAndBakeSwitchNotInShared: the map and the switch are the owner's
// and travel the catalog's way, one step stronger: the map decides what code
// each repository's jobs execute, so a launcher who could write it into the
// runs bucket's shared file would be choosing what every teammate's runs run,
// and one who could write the switch could turn baking off for everyone from
// one file. internal/cli's ParseShared refuses both keys besides. The
// repository-to-image map travels the same way for the same reason, one member
// over (R7).
func TestImageMapAndBakeSwitchNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + imageMapYAML + repoImagesYAML))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.ImageMap != nil {
			t.Errorf("%s: image_map = %v", name, got.ImageMap)
		}
		if got.RepoImages != nil {
			t.Errorf("%s: repo_images = %v", name, got.RepoImages)
		}
		if got.BakeRepos != nil {
			t.Errorf("%s: bake_repos = %v", name, got.BakeRepos)
		}
		out, err := got.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, key := range []string{"image_map", "repo_images", "bake_repos"} {
			if strings.Contains(string(out), key) {
				t.Errorf("%s: output carries %s:\n%s", name, key, out)
			}
		}
	}
	if c.ImageMap == nil || c.RepoImages == nil || c.BakeRepos == nil {
		t.Error("Shared/MergeShared cleared the local map or the local switch")
	}
}

// TestTriageSwitchNotInShared: the triage switch is the owner's for the floor's
// reason (D1854): the stage decides which of a review round's findings hold a
// pull request back, so a launcher who could write the switch into the runs
// bucket's shared file would be waving every teammate's runs past them.
// internal/cli's ParseShared refuses the key besides.
func TestTriageSwitchNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + "triage: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.Triage != nil {
			t.Errorf("%s: triage = %v, want it dropped: a launcher may not write the project's switch", name, got.Triage)
		}
		out, err := got.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(out), "triage") {
			t.Errorf("%s: the marshalled config carries the switch:\n%s", name, out)
		}
	}
	if c.Triage == nil || *c.Triage {
		t.Error("Shared/MergeShared cleared the local switch on the config it was given")
	}
}

// TestClaudeAccountStageSegmentMustBeARunStage: A1 left the stage segment
// unvalidated because no closed vocabulary of run stages existed yet
// (docs/accounts-add/spec.md §11.1 — "a segment that is not a stage is refused
// rather than silently never applying"). config.RunStages is that vocabulary,
// and this pins that the loader now holds the segment to it: a segment naming
// no stage a run spends a model call on is refused, and every stage that is one
// is accepted, so the refusal cannot be widened into refusing real stages.
//
// The api-key half of §11 is deliberately NOT here: which stage may take an
// account depends on the run's auth, which this file does not carry. That
// rule is the retired stage-account mix rule, and it fires at the launch and in
// `fugaro validate`.
func TestClaudeAccountStageSegmentMustBeARunStage(t *testing.T) {
	defined := "claude_accounts:\n  team-b:\n    allow_data_to: [acme/web]\n"
	for _, stage := range config.RunStages {
		t.Run("accepts "+stage, func(t *testing.T) {
			c, err := Parse([]byte(sample + defined + "stages:\n  " + stage + ":\n    claude_account: team-b\n"))
			if err != nil {
				t.Fatal(err)
			}
			if got := c.ClaudeAccountStages[stage].ClaudeAccount; got != "team-b" {
				t.Errorf("stages.%s.claude_account = %q, want team-b", stage, got)
			}
		})
	}
	// implement is a stage and a legal segment; the api-key ruling that refuses
	// it is the launch's, not the loader's.
	if _, err := Parse([]byte(sample + defined + "stages:\n  implement:\n    claude_account: team-b\n")); err != nil {
		t.Errorf("stages.implement.claude_account refused at load: %v", err)
	}
	for _, segment := range []string{"bootstrap", "render", "finalize", "writeback", "provision", "Review", "review_first_extra"} {
		t.Run("refuses "+segment, func(t *testing.T) {
			_, err := Parse([]byte(sample + defined + "stages:\n  " + segment + ":\n    claude_account: team-b\n"))
			if err == nil {
				t.Fatal("accepted a segment that names no stage")
			}
			if !strings.Contains(err.Error(), "is not a stage of a run") || !strings.Contains(err.Error(), segment) {
				t.Errorf("the refusal does not name the segment and the vocabulary: %v", err)
			}
		})
	}
}

// workspaceSample is `sample` with a whole membership: the membership key, the
// pin beside it, and the workspace owner's own two blocks. It is the base every
// workspace validation case below edits one value of.
const workspaceSample = sample + `workspace: workspace-alpha
workspace_pin:
  firebase_project: project-ws
  issuer: https://securetoken.google.com/project-ws
  assertion_key: marker-assertion-key
  service_account: marker-workspace@project-ws.iam.gserviceaccount.com
`

// TestLocalcfgRefusesASecondWorkspaceKey: the membership is a SCALAR (D1291).
// A project is in at most one workspace -- the cap and the credential pool both
// need a unique owner for a project, and "which of N workspaces' headroom
// applies" has no answer a reader can act on -- so a list is refused by the
// decode rather than read as a project in two of them.
func TestLocalcfgRefusesASecondWorkspaceKey(t *testing.T) {
	if _, err := Parse([]byte(sample + "workspace: [workspace-alpha, workspace-beta]\n")); err == nil {
		t.Fatal("a list of workspaces was accepted")
	}
	if _, err := Parse([]byte(workspaceSample)); err != nil {
		t.Fatalf("one workspace was refused: %v", err)
	}
}

// TestPinRefusesAnIssuerThatIsNotTheProjectsSecuretokenIssuer: the signature is
// verified against Google's one published set of Firebase signing keys, the
// same document for every project, so "the keys the pinned project publishes"
// is not a thing that exists. What tells one project's tokens from another's is
// the pair aud/iss, and a pin whose two halves disagree is a typo the load
// refuses rather than a member that trusts something narrower.
func TestPinRefusesAnIssuerThatIsNotTheProjectsSecuretokenIssuer(t *testing.T) {
	for name, tc := range map[string]struct{ issuer, msg string }{
		"another project": {"https://securetoken.google.com/other-project", "must be \"https://securetoken.google.com/project-ws\""},
		"no scheme":       {"securetoken.google.com/project-ws", "must be"},
		"google":          {"https://accounts.google.com", "must be"},
		"empty":           {"", "workspace_pin must carry"},
	} {
		t.Run(name, func(t *testing.T) {
			yaml := strings.Replace(workspaceSample, "  issuer: https://securetoken.google.com/project-ws\n", "  issuer: "+tc.issuer+"\n", 1)
			if _, err := Parse([]byte(yaml)); err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want ~%q", err, tc.msg)
			}
		})
	}
	// The one issuer the project does mint is accepted, which is what makes the
	// four cases above about the pair and not about the key.
	if _, err := Parse([]byte(workspaceSample)); err != nil {
		t.Fatalf("the project's own issuer was refused: %v", err)
	}
}

// TestWorkspacePinAndMembershipAreOneStatement: the key and the pin are written
// together by `workspace add` and read together here. A pin with no membership
// is a trust nothing acts on, and a membership with half a pin is a member
// whose admission depends on which half is absent -- both are refused rather
// than read as a member that trusts less than the file says.
func TestWorkspacePinAndMembershipAreOneStatement(t *testing.T) {
	pinOnly := strings.Replace(workspaceSample, "workspace: workspace-alpha\n", "", 1)
	if _, err := Parse([]byte(pinOnly)); err == nil || !strings.Contains(err.Error(), "workspace_pin is set and workspace names no workspace") {
		t.Fatalf("a pin with no membership: %v", err)
	}
	for _, key := range []string{
		"  firebase_project: project-ws\n",
		"  issuer: https://securetoken.google.com/project-ws\n",
		"  assertion_key: marker-assertion-key\n",
		"  service_account: marker-workspace@project-ws.iam.gserviceaccount.com\n",
	} {
		yaml := strings.Replace(workspaceSample, key, "", 1)
		if _, err := Parse([]byte(yaml)); err == nil || !strings.Contains(err.Error(), "workspace_pin must carry firebase_project, issuer, assertion_key and service_account together") {
			t.Errorf("a pin without %q: %v", strings.TrimSpace(key), err)
		}
	}
	// The four values are held to their own shapes: a Firebase project is a GCP
	// project ID and the service account is an IAM address.
	for name, tc := range map[string]struct{ yaml, msg string }{
		"bad firebase project": {strings.Replace(workspaceSample, "firebase_project: project-ws", "firebase_project: Project_WS", 1), "is not a GCP project ID"},
		"bad service account":  {strings.Replace(workspaceSample, "service_account: marker-workspace@project-ws.iam.gserviceaccount.com", "service_account: marker-workspace", 1), "is not a service account address"},
		"bad workspace name":   {strings.Replace(workspaceSample, "workspace: workspace-alpha", "workspace: Workspace_Alpha", 1), "is not a project name"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want ~%q", err, tc.msg)
			}
		})
	}
}

// TestWorkspaceMemberEntryValidation: one entry per member, keyed by the
// member's Fugaro project name, and each value held to the shape the
// workspace's own service resolves a caller by.
func TestWorkspaceMemberEntryValidation(t *testing.T) {
	entry := func(fields string) string {
		return sample + "workspace_members:\n  aurora:\n" + fields
	}
	account := func(fields string) string {
		return entry("    job_service_accounts:\n      - account: marker-job@aurora-gcp.iam.gserviceaccount.com\n" + fields)
	}
	whole := account("        repos: [marker-org/aurora]\n    database_region: europe-west1\n    firebase_project: aurora-fb\n    fp: aurora\n    exchange_url: https://exchange.example.com/v1\n")
	if _, err := Parse([]byte(whole)); err != nil {
		t.Fatalf("a whole entry was refused: %v", err)
	}
	for name, tc := range map[string]struct{ yaml, msg string }{
		"nothing at all":           {entry(""), "declares nothing"},
		"a list twice":             {entry("    repos: [owner/repo-a, owner/repo-a]\n"), "lists owner/repo-a twice"},
		"a bad repo":               {entry("    repos: [nope]\n"), "must look like owner/name"},
		"a bad account":            {entry("    job_service_accounts:\n      - account: marker-job\n        repos: [marker-org/aurora]\n"), "is not a service account address"},
		"an account twice":         {entry("    job_service_accounts:\n      - account: a@b.iam.gserviceaccount.com\n        repos: [marker-org/aurora]\n      - account: a@b.iam.gserviceaccount.com\n        repos: [marker-org/aurora]\n"), "lists a@b.iam.gserviceaccount.com twice"},
		"a repo that is a pattern": {account("        repos: [marker-org/*]\n"), "must look like owner/name"},
		"a repo twice":             {account("        repos: [marker-org/aurora, marker-org/aurora]\n"), "lists marker-org/aurora twice"},
		"a bad region":             {account("        repos: [marker-org/aurora]\n    database_region: Europe-West1\n"), "is not a region name"},
		"a bad firebase":           {entry("    firebase_project: Aurora_FB\n"), "is not a GCP project ID"},
		"a GCP project as fp":      {entry("    fp: aurora-gcp\n"), ""},
		"a bad fp":                 {entry("    fp: Aurora\n"), "is not a project name"},
		"a plain http url":         {entry("    exchange_url: http://exchange.example.com/v1\n"), "must be an https URL"},
		"a url with userinfo":      {entry("    exchange_url: https://person-1@exchange.example.com/v1\n"), "must be an https URL"},
		"a url with no host":       {entry("    exchange_url: https:///v1\n"), "must be an https URL"},
		"a bad member name":        {sample + "workspace_members:\n  Aurora:\n    fp: aurora\n", "is not a project name"},
		"a localhost exchange":     {entry("    exchange_url: https://localhost:8080/v1\n"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if tc.msg == "" {
				if err != nil {
					t.Fatalf("a value the loader accepts was refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want ~%q", err, tc.msg)
			}
		})
	}
	// An entry whose account names no repository is read rather than refused,
	// and the narrow reading is the point: it is exactly what
	// foldLegacyMemberAccounts writes for a version-2 file, which named the
	// member's accounts and never their jobs, so a load that refused it would
	// leave every command in that project — `fugaro update` among them —
	// unable to read the file the release behind wrote. The service holds a
	// run's verified slug to this list, so an account with none is served
	// nothing; `fugaro workspace project add` is where writing one is refused.
	none, err := Parse([]byte(account("")))
	if err != nil {
		t.Fatalf("an account that names no repos was refused: %v", err)
	}
	if got := (*none.WorkspaceMembers)["aurora"].JobAccounts; len(got) != 1 ||
		got[0].Account != "marker-job@aurora-gcp.iam.gserviceaccount.com" || len(got[0].Repos) != 0 {
		t.Fatalf("job accounts = %+v, want the account with no repositories", got)
	}
}

// TestWorkspaceSharedEntryIsOneOfTwoDeclarations: a written entry states the
// members it may be served to, and there are exactly two ways to say it — the
// list of projects it names, or the key that offers it to every member of the
// workspace (D2977, contract C3's rule 5). The loader asks the pair the way the
// node's own reader does, so a file that says both, or neither, is refused here
// rather than reaching the writer: an entry read as one of the two when the
// owner wrote the other is a pool wider or narrower than the declaration beside
// it.
func TestWorkspaceSharedEntryIsOneOfTwoDeclarations(t *testing.T) {
	doc := func(fields string) string {
		return sample + "workspace_shared:\n  anthropic-api-key:\n" + fields
	}
	for name, tc := range map[string]struct{ yaml, msg string }{
		"both declarations":   {doc("    kind: model\n    all_members: true\n    projects: [aurora]\n"), "carries both all_members and projects"},
		"neither declaration": {doc("    kind: model\n"), "names no project and does not offer the credential to every member"},
		"the members it names": {
			doc("    kind: model\n    projects: [aurora]\n"), ""},
		"every member": {doc("    kind: model\n    all_members: true\n"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if tc.msg == "" {
				if err != nil {
					t.Fatalf("a declaration the loader accepts was refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want ~%q", err, tc.msg)
			}
		})
	}
	// The key is read INTO the entry and not only accepted: what the writer
	// publishes is the declaration the owner wrote, so an entry carrying it
	// carries no projects beside it.
	c, err := Parse([]byte(doc("    kind: model\n    all_members: true\n")))
	if err != nil {
		t.Fatal(err)
	}
	sh := (*c.WorkspaceShared)["anthropic-api-key"]
	if !sh.AllMembers || len(sh.Projects) != 0 {
		t.Fatalf("the entry is %+v, want all_members with no projects", sh)
	}
}

// TestVersionTwoMemberAccountsFold: a version-2 file spells
// `workspace_members.*.job_service_accounts` as a list of service account
// addresses and this release reads a list of entries carrying the address and
// its repositories (ConfigVersion 3, R6, D2992), so the document's own version
// is what tells the two shapes apart and a version-2 document is folded rather
// than refused: a config the release behind wrote must keep parsing, and every
// command in that project — `fugaro update` above all — reads it through Parse.
func TestVersionTwoMemberAccountsFold(t *testing.T) {
	doc := func(version, table string) string {
		return strings.Replace(sample, "version: 1", "version: "+version, 1) +
			"workspace_members:\n  aurora:\n    fp: aurora\n" + table
	}
	// The address the version-2 file states becomes the account, and the fold
	// states nothing more: the old file never said which job the account is,
	// and filling the repositories in from the member's own list would hand
	// the account a reach its owner never declared — the shared project job is
	// exactly the case where the two differ.
	c, err := Parse([]byte(doc("2", "    job_service_accounts:\n      - marker-job@aurora-gcp.iam.gserviceaccount.com\n")))
	if err != nil {
		t.Fatalf("a version-2 member row was refused: %v", err)
	}
	if c.Version != ConfigVersion {
		t.Errorf("the folded document is read as version %d, want %d", c.Version, ConfigVersion)
	}
	accounts := (*c.WorkspaceMembers)["aurora"].JobAccounts
	if len(accounts) != 1 || accounts[0].Account != "marker-job@aurora-gcp.iam.gserviceaccount.com" || len(accounts[0].Repos) != 0 {
		t.Fatalf("job accounts = %+v, want the address with no repositories", accounts)
	}
	// An entry the version-2 file already wrote in this shape is left exactly
	// as it is, repositories and all: the fold moves a spelling, and a table
	// that is already this shape is not one it has anything to say about.
	table := "    job_service_accounts:\n" +
		"      - marker-job@aurora-gcp.iam.gserviceaccount.com\n" +
		"      - account: marker-second@aurora-gcp.iam.gserviceaccount.com\n" +
		"        repos: [marker-org/aurora]\n"
	c, err = Parse([]byte(doc("2", table)))
	if err != nil {
		t.Fatalf("a version-2 row already in this shape was refused: %v", err)
	}
	if accounts = (*c.WorkspaceMembers)["aurora"].JobAccounts; len(accounts) != 2 ||
		len(accounts[0].Repos) != 0 || len(accounts[1].Repos) != 1 || accounts[1].Repos[0] != "marker-org/aurora" {
		t.Fatalf("job accounts = %+v, want the folded address and the entry the file wrote", accounts)
	}
	// The fold is the ONE reader of the old shape, and it reads it from the
	// version alone: a document that says this version carries this version's
	// shape, so an address left in the list there is refused by the decode
	// rather than quietly read as an entry with no account at all.
	if _, err := Parse([]byte(doc(fmt.Sprintf("%d", ConfigVersion), "    job_service_accounts:\n      - marker-job@aurora-gcp.iam.gserviceaccount.com\n"))); err == nil {
		t.Fatal("a bare address in a document at this version was accepted")
	}
}

// TestWorkspaceCapRefusesAnAmountTheFileCannotState: the block's presence is
// the claim that there is a ceiling, so a block that states one states an
// amount the workspace's credentials can actually spend against. The unit below
// the file is the integer micro-dollar the budget database stores, so the
// smallest cap the file can state is 0.000001.
func TestWorkspaceCapRefusesAnAmountTheFileCannotState(t *testing.T) {
	for name, tc := range map[string]struct{ amount, msg string }{
		"zero":        {"0", "less than one micro-dollar"},
		"negative":    {"-1", "must be a number from 0 to 100000"},
		"too large":   {"100001", "must be a number from 0 to 100000"},
		"a sub-micro": {"0.0000001", "less than one micro-dollar"},
	} {
		t.Run(name, func(t *testing.T) {
			yaml := sample + "workspace_cap:\n  monthly: " + tc.amount + "\n"
			if _, err := Parse([]byte(yaml)); err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want ~%q", err, tc.msg)
			}
		})
	}
	// The block states its amount: a block with no monthly key is not a cap of
	// nothing, it is a shape the file does not have.
	if _, err := Parse([]byte(sample + "workspace_cap: {}\n")); err == nil {
		t.Fatal("a cap block with no amount was accepted")
	}
	c, err := Parse([]byte(sample + "workspace_cap:\n  monthly: 0.000001\n"))
	if err != nil {
		t.Fatalf("the smallest cap the file can state was refused: %v", err)
	}
	if c.WorkspaceCap == nil || c.WorkspaceCap.Monthly != 0.000001 {
		t.Fatalf("cap = %+v", c.WorkspaceCap)
	}
}

// TestWorkspaceKeysAreLocalOnly: the membership, the pin, the member table, the
// cap and the owner's shared list are this machine's own -- a launcher who could
// write one into the runs bucket's shared file would be choosing which workspace
// reaches this project's runs, aiming this project's exchange, and handing this
// project's credentials to whoever the list names -- so Shared drops all five
// and a published file that carries one is refused.
func TestWorkspaceKeysAreLocalOnly(t *testing.T) {
	lc, err := Parse([]byte(workspaceSample +
		"workspace_members:\n  aurora:\n    fp: aurora\nworkspace_cap:\n  monthly: 50\n" +
		"workspace_shared:\n  anthropic-api-key:\n    kind: model\n    projects: [aurora]\n"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := lc.Shared().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"workspace:", "workspace_pin", "workspace_members", "workspace_cap", "workspace_shared", "marker-assertion-key", "project-ws", "anthropic-api-key"} {
		if strings.Contains(string(out), forbidden) {
			t.Errorf("the published file carries %q:\n%s", forbidden, out)
		}
	}
	if _, err := Parse(out); err != nil {
		t.Errorf("the published file does not read back: %v", err)
	}
}

// TestIssuesNudgeKeysDecodeStrictly: the issues block is where the Issues
// section's nudge thresholds are set (T-IS15 of docs/troubleshoot-issue/, F14),
// and it decodes the way every block here does. A key the file leaves out is
// the default's, a key the block does not have is refused rather than ignored,
// and a figure the section cannot use is refused where it is written — a
// threshold below one day or one occurrence is not a firmer line, it is the
// same line for everyone.
func TestIssuesNudgeKeysDecodeStrictly(t *testing.T) {
	zero := &Config{}
	if zero.NudgeAfterDays() != DefaultIssuesNudgeAfterDays || zero.NudgeRecurrence() != DefaultIssuesNudgeRecurrence {
		t.Fatalf("a config that writes no issues block answers %d and %d, want the defaults %d and %d",
			zero.NudgeAfterDays(), zero.NudgeRecurrence(), DefaultIssuesNudgeAfterDays, DefaultIssuesNudgeRecurrence)
	}
	c, err := Parse([]byte(sample + "issues:\n  nudge_after_days: 14\n  nudge_recurrence: 5\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.NudgeAfterDays() != 14 || c.NudgeRecurrence() != 5 {
		t.Errorf("thresholds = %d and %d, want 14 and 5", c.NudgeAfterDays(), c.NudgeRecurrence())
	}
	// One key written, the other left to its default: the block is two
	// settings, not one value.
	if c, err = Parse([]byte(sample + "issues: { nudge_after_days: 30 }\n")); err != nil {
		t.Fatal(err)
	}
	if c.NudgeAfterDays() != 30 || c.NudgeRecurrence() != DefaultIssuesNudgeRecurrence {
		t.Errorf("with only nudge_after_days written: %d and %d, want 30 and the default %d",
			c.NudgeAfterDays(), c.NudgeRecurrence(), DefaultIssuesNudgeRecurrence)
	}
	// One is the boundary validate accepts: a day's wait and a single
	// occurrence are figures the section can use, where zero and below are not.
	if c, err = Parse([]byte(sample + "issues: { nudge_after_days: 1, nudge_recurrence: 1 }\n")); err != nil {
		t.Fatalf("thresholds of one: %v", err)
	}
	if c.NudgeAfterDays() != 1 || c.NudgeRecurrence() != 1 {
		t.Errorf("thresholds = %d and %d, want 1 and 1", c.NudgeAfterDays(), c.NudgeRecurrence())
	}
	for name, y := range map[string]string{
		"unknown block field": "issues: { firm_after: 3 }\n",
		"misnamed key":        "issues: { nudge_after_day: 3 }\n",
		"zero days":           "issues: { nudge_after_days: 0 }\n",
		"negative days":       "issues: { nudge_after_days: -1 }\n",
		"zero recurrence":     "issues: { nudge_recurrence: 0 }\n",
		"negative recurrence": "issues: { nudge_recurrence: -2 }\n",
		"days as a string":    "issues: { nudge_after_days: soon }\n",
		"nested under a list": "issues: [nudge_after_days]\n",
	} {
		if _, err := Parse([]byte(sample + y)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestLocalConfigCloneURLsDecode: the block is read as the operator wrote it —
// keyed by the canonical repository name a run looks the entry up by, under the
// spelling of the file and not the node's escaping (D842).
func TestLocalConfigCloneURLsDecode(t *testing.T) {
	c, err := Parse([]byte(sample + "clone_urls:\n  github/acme/app: https://github.com/acme/app\n"))
	if err != nil {
		t.Fatalf("a config carrying the block: %v", err)
	}
	if got := c.CloneURLs["github/acme/app"]; got != "https://github.com/acme/app" {
		t.Errorf("clone_urls = %v, want the URL the file names for github/acme/app", c.CloneURLs)
	}
}

// TestLocalConfigCloneURLsKeepsThePublishedBlockWhenSilent: the block's own keep
// rule, written out the way the map's is (ImageMapEffective). A machine whose
// config predates the key must not publish a node that takes the project's clone
// URLs away, and a written empty block is how the operator says there are none
// on purpose — which is the only spelling that removes the published one.
func TestLocalConfigCloneURLsKeepsThePublishedBlockWhenSilent(t *testing.T) {
	published := map[string]string{"github/acme/app": "https://github.com/acme/app"}
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := silent.CloneURLsEffective(published); !reflect.DeepEqual(got, published) {
		t.Errorf("a silent config takes %v, want the published block", got)
	}
	if got := silent.CloneURLsEffective(nil); got != nil {
		t.Errorf("a silent config beside a node with no block takes %v, want nothing published", got)
	}
	stated, err := Parse([]byte(sample + "clone_urls:\n  github/acme/app: https://github.com/acme/app\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := stated.CloneURLsEffective(published); !reflect.DeepEqual(got, stated.CloneURLs) {
		t.Errorf("a config that states a block takes %v, want its own", got)
	}
	empty, err := Parse([]byte(sample + "clone_urls: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := empty.CloneURLsEffective(published); got != nil {
		t.Errorf("a written empty block takes %v, want none: it is how a published block is removed on purpose", got)
	}
}

// TestCloneURLsNotInShared: the block is the owner's policy — the URL is where
// a run clones from, and a launcher who could write it into the runs bucket's
// shared file would be choosing the code every teammate's runs execute — so it
// travels the image map's way and never reaches the shared file.
// internal/cli's ParseShared refuses the key besides.
func TestCloneURLsNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + "clone_urls:\n  github/acme/app: https://github.com/acme/app\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.CloneURLs != nil {
			t.Errorf("%s: clone_urls = %v", name, got.CloneURLs)
		}
		out, err := got.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(out), "clone_urls") {
			t.Errorf("%s: output carries clone_urls:\n%s", name, out)
		}
	}
	if c.CloneURLs == nil {
		t.Error("Shared/MergeShared cleared the local block")
	}
}

// TestLocalConfigRefusesAnUnreadableBinariesPattern: the block's own rule is
// projectpolicy's (ValidBinariesAllow / ValidBinariesMaxBytes), applied at load
// and never after it, and a misspelt pattern is a refusal rather than a rule
// that quietly admits nothing (AR1, spec.md §2.1). It is the same rule the
// node's decode applies, so a file this loader accepts is one the published
// node can carry: a second spelling of the pattern rule is how one lock comes
// to mean two things.
func TestLocalConfigRefusesAnUnreadableBinariesPattern(t *testing.T) {
	for name, block := range map[string]string{
		"an absolute path":        "allow: [/etc/passwd]",
		"a parent component":      "allow: ['../elsewhere/**']",
		"an empty entry":          "allow: ['']",
		"a blank entry":           "allow: ['   ']",
		"an unreadable glob":      "allow: ['brand/[.png']",
		"a cap of zero":           "allow: ['brand/*.png'], max_bytes: 0",
		"a cap above the ceiling": "allow: ['brand/*.png'], max_bytes: 3145728",
		"a negative cap":          "allow: ['brand/*.png'], max_bytes: -1",
	} {
		if _, err := Parse([]byte(sample + "binaries: {" + block + "}\n")); err == nil {
			t.Errorf("%s: the file loaded, and a grant the owner misspells must be refused where it is written — an entry the matcher cannot read is a rule that admits nothing while looking like one", name)
		}
	}
	// The half that must not be refused: the entry the design's own draft took
	// for an unreadable one is a readable pattern (F15), and the ceiling itself
	// is the highest cap a project may write.
	c, err := Parse([]byte(sample + "binaries: {allow: ['website/public/**.png', 'brand/*.png'], max_bytes: 2097152}\n"))
	if err != nil {
		t.Fatalf("a block the rule accepts was refused: %v", err)
	}
	if c.Binaries == nil || len(c.Binaries.Allow) != 2 || c.Binaries.MaxBytes != 2097152 {
		t.Errorf("binaries = %+v, want the two globs and the ceiling the file names", c.Binaries)
	}
}

// TestLocalConfigBinariesKeepsThePublishedBlockWhenSilent is the keep rule
// written out the way the clone URLs' is (BinariesEffective, D987): a machine
// whose config says nothing keeps the node's block — a teammate's file that
// predates the key, or an owner who declined to set one, must not publish a node
// that takes the owner's admission away — a stated block replaces it, and a
// written empty block is how the admission is taken away on purpose.
func TestLocalConfigBinariesKeepsThePublishedBlockWhenSilent(t *testing.T) {
	published := &projectpolicy.Binaries{Allow: []string{"brand/*.png"}, MaxBytes: 1048576}
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := silent.BinariesEffective(published); got != published {
		t.Errorf("a silent config takes %+v, want the published block", got)
	}
	if got := silent.BinariesEffective(nil); got != nil {
		t.Errorf("a silent config beside a node with no block takes %+v, want no member published at all", got)
	}
	stated, err := Parse([]byte(sample + "binaries: {allow: ['assets/*.webp'], max_bytes: 4096}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := stated.BinariesEffective(published); got != stated.Binaries {
		t.Errorf("a config that states a block takes %+v, want its own", got)
	}
	empty, err := Parse([]byte(sample + "binaries: {allow: []}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := empty.BinariesEffective(published); got != nil {
		t.Errorf("a written empty block takes %+v, want none: it is how a published admission is taken away on purpose", got)
	}
}

// TestBinariesNotInShared: the block is the owner's own grant over the bytes a
// run's agent may add, and the shared config is a file the launcher writes — a
// launcher that could write it would be admitting its own payload (D986, F11,
// localcfg's Config.Shared), which is the one thing the rule exists to refuse.
// internal/cli's ParseShared refuses the key besides.
func TestBinariesNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + "binaries: {allow: ['brand/*.png']}\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.Binaries != nil {
			t.Errorf("%s: binaries = %+v", name, got.Binaries)
		}
		out, err := got.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(out), "binaries") {
			t.Errorf("%s: output carries binaries:\n%s", name, out)
		}
	}
	if c.Binaries == nil {
		t.Error("Shared/MergeShared cleared the local block")
	}
}

// TestLocalConfigReportsCommitIsHeldToTheNodeRule: the designated repository is
// the owner's own word about where every report of the project lands (D2750,
// D2751; periodic-reviews R14), and the file that carries it is held to the
// same rule the policy node's decode applies (projectpolicy.ValidReportsCommit)
// rather than to a second one written here — a block this file accepted while
// the node refused it, or the other way round, would be a repository whose
// reports are committed or not depending on which door the block came through.
// A block that names no repository is refused because it reads as a
// designation and designates nothing, and a folder that is absolute or walks
// out of the checkout is refused because it would put a report, and the commit
// that carries it, somewhere no report run may write.
func TestLocalConfigReportsCommitIsHeldToTheNodeRule(t *testing.T) {
	for name, block := range map[string]string{
		"a block naming only the folder":    "dir: docs/reports",
		"a repo that is not owner/name":     "repo: reports",
		"a repo with a .. segment":          "repo: acme/../etc",
		"an absolute folder":                "repo: acme/reports, dir: /etc/fugaro",
		"a folder with a .. segment":        "repo: acme/reports, dir: ../elsewhere",
		"a member the block does not model": "repo: acme/reports, folder: docs",
	} {
		if _, err := Parse([]byte(sample + "reports_commit: {" + block + "}\n")); err == nil {
			t.Errorf("%s: the file loaded, and a designation the node refuses must be refused where the owner writes it — a publish is not where it should surface", name)
		}
	}
	c, err := Parse([]byte(sample + "reports_commit: {repo: acme/reports, dir: docs/reports}\n"))
	if err != nil {
		t.Fatalf("a block the rule accepts was refused: %v", err)
	}
	if c.ReportsCommit == nil || c.ReportsCommit.Repo != "acme/reports" || c.ReportsCommit.Dir != "docs/reports" {
		t.Errorf("reports_commit = %+v, want the repository and folder the file names", c.ReportsCommit)
	}
	// The one spelling this file accepts and the node does not: a written block
	// that names nothing is how an owner takes a published designation away, so
	// refusing it here would leave that act with no spelling at all. `{}` and a
	// block whose members are written empty are the same block to this file —
	// both name no repository — and both are kept as written.
	empty, err := Parse([]byte(sample + "reports_commit: {}\n"))
	if err != nil {
		t.Fatalf("a written empty block was refused: %v — it is the spelling that takes a published designation away (D987)", err)
	}
	if empty.ReportsCommit == nil || !empty.ReportsCommit.SetsNothing() {
		t.Errorf("reports_commit = %+v, want the written block kept as the empty one it is", empty.ReportsCommit)
	}
	blank, err := Parse([]byte(sample + "reports_commit: {repo: ''}\n"))
	if err != nil {
		t.Fatalf("a written block with an empty repo was refused: %v — it names no repository, which is the empty block in another spelling", err)
	}
	if blank.ReportsCommit == nil || !blank.ReportsCommit.SetsNothing() {
		t.Errorf("reports_commit = %+v, want the block kept and read as naming nothing", blank.ReportsCommit)
	}
}

// TestLocalConfigReportsCommitKeepsThePublishedBlockWhenSilent is the keep rule
// written out the way the binaries block's is (ReportsCommitEffective, D987): a
// machine whose config says nothing keeps the node's designation — a teammate's
// file that predates the key, or an owner who declined to set one, must not
// publish a node that designates nothing and stops the project's reports from
// being committed at all — a stated block replaces it, and a written empty
// block takes it away on purpose.
func TestLocalConfigReportsCommitKeepsThePublishedBlockWhenSilent(t *testing.T) {
	published := &projectpolicy.ReportsCommit{Repo: "acme/reports", Dir: "docs/reports"}
	silent, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := silent.ReportsCommitEffective(published); got != published {
		t.Errorf("a silent config takes %+v, want the published designation", got)
	}
	if got := silent.ReportsCommitEffective(nil); got != nil {
		t.Errorf("a silent config beside a node that designates nothing takes %+v, want no member published at all", got)
	}
	stated, err := Parse([]byte(sample + "reports_commit: {repo: acme/elsewhere}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := stated.ReportsCommitEffective(published); got != stated.ReportsCommit {
		t.Errorf("a config that states a block takes %+v, want its own", got)
	}
	empty, err := Parse([]byte(sample + "reports_commit: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := empty.ReportsCommitEffective(published); got != nil {
		t.Errorf("a written empty block takes %+v, want none: it is how a published designation is taken away on purpose", got)
	}
}

// TestReportsCommitNotInShared: the member decides which repository every
// report of the project is committed into, and the shared config is a file the
// launcher writes — a launcher that could write it would be aiming the
// project's reports at a repository of its own choosing, which is the one
// decision D2751 keeps to the owner. internal/cli's ParseShared refuses the key
// besides.
func TestReportsCommitNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + "reports_commit: {repo: acme/reports}\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.ReportsCommit != nil {
			t.Errorf("%s: reports_commit = %+v", name, got.ReportsCommit)
		}
		out, err := got.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(out), "reports_commit") {
			t.Errorf("%s: output carries reports_commit:\n%s", name, out)
		}
	}
	if c.ReportsCommit == nil {
		t.Error("Shared/MergeShared cleared the local block")
	}
}

func TestConfigMirrorNotInShared(t *testing.T) {
	c, err := Parse([]byte(sample + "config_mirror: {repo: acme/config}\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.ConfigMirror != nil {
			t.Errorf("%s: config_mirror = %+v", name, got.ConfigMirror)
		}
	}
}

// TestURLRefusalsNeverEchoTheUserinfo: a service_address or exchange_url
// refused for its userinfo is named without it, since a token typed there is
// the value the refusal must not print.
func TestURLRefusalsNeverEchoTheUserinfo(t *testing.T) {
	for _, yaml := range []string{
		workspaceSample + "  service_address: https://fkuser:fakepass@workspace.example.com\n",
		workspaceSample + "  service_address: https://fktoken@workspace.example.com\n",
		sample + "workspace_members:\n  aurora:\n    exchange_url: https://fkuser:fakepass@exchange.example.com/v1\n",
	} {
		_, err := Parse([]byte(yaml))
		if err == nil || !strings.Contains(err.Error(), "example.com") {
			t.Fatalf("err = %v, want a refusal naming the host", err)
		}
		for _, leak := range []string{"fkuser", "fakepass", "fktoken"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("the refusal prints %q: %v", leak, err)
			}
		}
	}
}

func TestLocalCraftEffort(t *testing.T) {
	base := "name: belong\ngcp_project: edge-devel-dimi\nregion: us-east5\nruns_bucket: belong-runs\nrepos: {}\n"
	providers := "providers:\n  or:\n    kind: anthropic-compat\n    base_url: https://or.example/api\n    auth: bearer\n    secret: or-key\n    models: [\"vendor/*\"]\n"
	if c, err := Parse([]byte(base + "crafts:\n  coder: {effort: high}\nengines:\n  e: {crafts: {coder: {effort: low}}}\n")); err != nil {
		t.Fatalf("an effort is refused: %v", err)
	} else if len(c.Warnings()) != 0 {
		t.Errorf("warnings = %v", c.Warnings())
	}
	if _, err := Parse([]byte(base + providers + "crafts:\n  coder: {model: vendor/model-a, effort: high}\n")); err == nil || !strings.Contains(err.Error(), "crafts.coder.effort") {
		t.Errorf("an effort on a provider model: %v", err)
	}
	c, err := Parse([]byte(base + "crafts:\n  coder: {model: claude-haiku-4-5, effort: high}\n"))
	if err != nil || len(c.Warnings()) != 1 {
		t.Errorf("err = %v, warnings = %v", err, c.Warnings())
	}
}

func TestBudgetRTDBURLLineCarriesNoUserinfo(t *testing.T) {
	c := &Config{Budget: &Budget{RTDBURL: "https://u:p@db.firebaseio.com"}}
	var lines []string
	c.validateBudget(func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	if len(lines) == 0 {
		t.Fatal("a URL with userinfo was accepted")
	}
	for _, l := range lines {
		if strings.Contains(l, "u:p") {
			t.Errorf("the line carries the userinfo: %q", l)
		}
	}
}
