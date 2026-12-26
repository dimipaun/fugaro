package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitproxy"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/lift"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/place"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The fugaro update --repo tests run the fugaro binary against the gcpfake
// servers and a fake terraform, from a checkout of the live-test sandbox
// fixture. The fake terraform plans whatever the test scripts; what the
// tests check is what fugaro hands it: the tfvars and imports of each
// plan, the applies, and the calls to the fakes.

const (
	initRepoProject       = "proj-1234"
	initRepoProjectName   = "aurora"
	initRepoProjectNumber = 123456789012
	initRepoRegion        = "us-east5"
	initRepoRunsBucket    = "fugaro-runs-proj-1234"
	initRepoStateBucket   = "fugaro-tfstate-proj-1234"
	initRepoBaseImage     = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-0123abc"
)

var (
	fakeTerraformOnce sync.Once
	fakeTerraformBin  string
	fakeTerraformErr  error
)

// buildFakeTerraform builds internal/infra/tf/faketerraform once per test
// binary.
func buildFakeTerraform(t *testing.T) string {
	t.Helper()
	fakeTerraformOnce.Do(func() {
		dir, err := os.MkdirTemp("", "fugaro-e2e-faketerraform-")
		if err != nil {
			fakeTerraformErr = err
			return
		}
		fakeTerraformBin = filepath.Join(dir, "faketerraform")
		out, err := exec.Command("go", "build", "-o", fakeTerraformBin, "github.com/dimipaun/fugaro/internal/infra/tf/faketerraform").CombinedOutput()
		if err != nil {
			fakeTerraformErr = fmt.Errorf("building the fake terraform: %v\n%s", err, out)
		}
	})
	if fakeTerraformErr != nil {
		t.Fatal(fakeTerraformErr)
	}
	return fakeTerraformBin
}

type initRepoRig struct {
	fugaro, dir, cfg, checkout string
	cfgText                    string

	gcs   *gcpfake.GCS
	ar    *gcpfake.ArtifactRegistry
	iam   *gcpfake.IAM
	crm   *gcpfake.CRM
	run   *gcpfake.Run
	sm    *gcpfake.Secrets
	build *gcpfake.Build
	logs  *gcpfake.Logging
	sched *gcpfake.Scheduler
	su    *gcpfake.ServiceUsage

	builds atomic.Int32
	runs   *blobx.Bucket // the runs bucket, on the GCS fake
	repo   string
	spec   infra.RepoSpec
}

// newInitRepoRig sets up an installation that fugaro setup has applied:
// the runs and state buckets, the installation's state, and a local config
// with its outputs. checkoutYAML replaces the sandbox's fugaro.yaml when
// not empty; origin is the checkout's origin.
func newInitRepoRig(t *testing.T, repo, origin string, edit func(string) string) *initRepoRig {
	t.Helper()
	testutil.IsolateGit(t)
	r := &initRepoRig{
		fugaro: testutil.BuildFugaro(t), dir: t.TempDir(), repo: repo,
		gcs: gcpfake.NewGCS(t), ar: gcpfake.NewArtifactRegistry(t), iam: gcpfake.NewIAM(t), crm: gcpfake.NewCRM(t),
		run: gcpfake.NewRun(t), sm: gcpfake.NewSecrets(t), build: gcpfake.NewBuild(t),
		logs: gcpfake.NewLogging(t), sched: gcpfake.NewScheduler(t), su: gcpfake.NewServiceUsage(t),
	}
	r.crm.AddProject(initRepoProject, initRepoProjectNumber)
	r.gcs.AddProject(initRepoProject, initRepoProjectNumber)
	r.gcs.AddBucket(initRepoRunsBucket, initRepoProjectNumber, map[string]string{"fugaro": "managed"})
	r.gcs.AddBucket(initRepoStateBucket, initRepoProjectNumber, map[string]string{"fugaro": "tfstate"})
	r.runs = r.gcs.Bucket(t, initRepoRunsBucket)
	if err := r.gcs.Bucket(t, initRepoStateBucket).WriteAll(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", []byte(`{"version": 4}`), nil); err != nil {
		t.Fatal(err)
	}

	for _, k := range []string{"XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(k, filepath.Join(r.dir, strings.ToLower(k)))
	}
	for _, k := range []string{"GOOGLE_PROJECT", "GOOGLE_CLOUD_PROJECT", "CLOUDSDK_CORE_PROJECT", "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT", "GODEBUG"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}

	// The local config fugaro setup leaves: the bootstrap's, plus the
	// installation's outputs.
	// It is the project's config, found by the checkout's project:.
	r.cfg = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initRepoProjectName+".yaml")
	if err := os.MkdirAll(filepath.Dir(r.cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	r.cfgText = "version: 1\nname: " + initRepoProjectName + "\ngcp_project: " + initRepoProject + "\nregion: " + initRepoRegion + "\nruns_bucket: " + initRepoRunsBucket + "\n" +
		"registry: " + initRepoRegion + "-docker.pkg.dev/" + initRepoProject + "/fugaro\n" +
		"registry_host: " + initRepoRegion + "-docker.pkg.dev/" + initRepoProject + "\n" +
		"base_images: {base: " + initRepoBaseImage + "}\n" +
		"scheduler_region: us-east4\n" +
		"terraform: { state_bucket: " + initRepoStateBucket + " }\n" +
		"user: test@example.com\n" +
		"endpoints: { run: " + r.run.URL + "/, secret_manager: " + r.sm.URL + "/, cloud_build: " + r.build.URL + "/, storage: " + r.gcs.URL +
		"/storage/v1/, iam: " + r.iam.URL + "/, artifact_registry: " + r.ar.URL + "/, resource_manager: " + r.crm.URL +
		"/, logging: " + r.logs.URL + "/, cloud_scheduler: " + r.sched.URL + "/, service_usage: " + r.su.URL + "/, no_auth: true }\n"
	if err := os.WriteFile(r.cfg, []byte(r.cfgText), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", "")
	t.Setenv("FUGARO_PROJECT", "")

	// The checkout: the sandbox fixture, committed, with its origin.
	r.checkout = filepath.Join(r.dir, "checkout")
	src := filepath.Join(testutil.ModuleRoot(), "deploy", "sandbox")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(b)
	}
	// The checkout names this rig's project, which selects its config; the
	// fixture's own name is the sandbox's.
	files["fugaro.yaml"] = regexp.MustCompile(`(?m)^project: .*\n`).ReplaceAllString(files["fugaro.yaml"], "project: "+initRepoProjectName+"\n")
	if edit != nil {
		files["fugaro.yaml"] = edit(files["fugaro.yaml"])
	}
	if err := os.MkdirAll(r.checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, r.checkout, files)
	testutil.Git(t, r.checkout, "init", "-q")
	testutil.Git(t, r.checkout, "add", "-A")
	testutil.Git(t, r.checkout, "commit", "-qm", "fixture")
	testutil.Git(t, r.checkout, "remote", "add", "origin", origin)

	// The names, from Go, as fugaro update --repo computes them.
	lc, err := localcfg.Parse([]byte(r.cfgText))
	if err != nil {
		t.Fatal(err)
	}
	cfg, problems := config.Parse([]byte(files["fugaro.yaml"]))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	in := infra.Inputs{LC: lc, Repo: repo, Cfg: cfg, RepoURL: origin}
	if cfg.Git.Provider == "github" {
		in.GitHubAppID = "123456"
	}
	if r.spec, err = infra.Repo(in); err != nil {
		t.Fatal(err)
	}

	// The build: its registry exists (the first apply made it), and its
	// promote and record steps leave what a real build leaves: latest in
	// the registry, and the record in the runs bucket.
	r.build.AddRegistry(initRepoProject, initRepoRegion, r.spec.Registry.RepositoryID)
	r.build.Steps = map[string]func(string) error{
		"build": func(string) error { r.builds.Add(1); return nil },
		"promote": func(string) error {
			for _, ws := range r.spec.Workflows {
				r.ar.SetTag(initRepoProject, initRepoRegion, r.spec.Registry.RepositoryID, path.Base(strings.TrimSuffix(ws.Image, ":latest")), "latest")
			}
			return nil
		},
		"record": func(string) error {
			for name := range r.spec.Workflows {
				if err := r.runs.WriteAll(context.Background(), imagecheck.RecordKey(r.spec.Slug, name), []byte("{}"), nil); err != nil {
					return err
				}
			}
			return nil
		},
	}

	// terraform on PATH hands the fake its log and a script chosen by the
	// root it runs in and the number of applies so far, and keeps the
	// tfvars and imports of each plan.
	bin := filepath.Join(r.dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	wrapper := `#!/bin/sh
d='` + r.dir + `'
root=$(basename "$PWD")
n=$(grep -c '"args":\["apply"' "$d/calls.jsonl" 2>/dev/null); n=${n:-0}
s="$d/script-$root-$n.json"; [ -f "$s" ] || s="$d/script-$root.json"
if [ "$1" = plan ]; then cp terraform.tfvars.json "$d/vars-$n.json"; cp imports.tf.json "$d/imports-$n.json"; fi
FAKE_TERRAFORM_LOG="$d/calls.jsonl" FAKE_TERRAFORM_SCRIPT="$(cat "$s" 2>/dev/null)" exec '` + buildFakeTerraform(t) + `' "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r.script(t, "installation", -1, map[string]any{"output": map[string]any{"stdout": installationOutputs(t)}, "show": map[string]any{"stdout": installationStateManaged}})
	r.script(t, "repo", -1, map[string]any{
		"plan":   map[string]any{"exit": 2},
		"show":   map[string]any{"stdout": planJSON(t, planChange("module.repo.google_artifact_registry_repository.images", "create"))},
		"output": map[string]any{"stdout": `{"registry":{"value":"x","type":"string","sensitive":false}}`},
	})
	return r
}

func sandboxRig(t *testing.T) *initRepoRig {
	t.Helper()
	return newInitRepoRig(t, "acme/sandbox", "https://bitbucket.org/acme/sandbox.git", nil)
}

// script writes the fake's script for root after n applies (-1: any).
func (r *initRepoRig) script(t *testing.T, root string, n int, s map[string]any) {
	t.Helper()
	name := "script-" + root + ".json"
	if n >= 0 {
		name = fmt.Sprintf("script-%s-%d.json", root, n)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, name), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func installationOutputs(t *testing.T) string {
	t.Helper()
	vals := map[string]any{
		"project_name":              initRepoProjectName,
		"runs_bucket":               initRepoRunsBucket,
		"registry_host":             initRepoRegion + "-docker.pkg.dev/" + initRepoProject,
		"base_registry":             infra.BaseRegistry,
		"legacy_registry":           infra.LegacyRegistry,
		"scheduler_service_account": infra.SchedulerServiceAccountID + "@" + initRepoProject + ".iam.gserviceaccount.com",
		"role_ids": map[string]string{
			"launcher":        "projects/" + initRepoProject + "/roles/" + infra.RoleLauncher,
			"job_runner":      "projects/" + initRepoProject + "/roles/" + infra.RoleJobRunner,
			"build_submitter": "projects/" + initRepoProject + "/roles/" + infra.RoleBuildSubmitter,
			"tag_mover":       "projects/" + initRepoProject + "/roles/" + infra.RoleTagMover,
		},
		"launchers": []string{},
		"operators": []string{},
		// The module's own output for a fresh installation: the log bucket is
		// in place.For's location for the fixture's region, which is the US
		// multi-region for us-east5 and not `global` (LP6, D3082).
		"log_view":                 "projects/" + initRepoProject + "/locations/" + place.For(initRepoRegion).LogBucket.Where + "/buckets/fugaro/views/fugaro-runs",
		"registry_cleanup_dry_run": true,
	}
	out := map[string]any{}
	for k, v := range vals {
		out[k] = map[string]any{"value": v, "sensitive": false}
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func planChange(addr string, actions ...string) map[string]any {
	parts := strings.Split(addr, ".")
	typ := ""
	for _, p := range parts {
		if strings.HasPrefix(p, "google_") {
			typ, _, _ = strings.Cut(p, "[")
		}
	}
	return map[string]any{"address": addr, "type": typ,
		"change": map[string]any{"actions": actions, "before": map[string]any{}, "after": map[string]any{}}}
}

func planJSON(t *testing.T, changes ...map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"format_version": "1.2", "resource_changes": changes})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type cliResult struct {
	stdout, stderr string
	code           int
}

// logOf is the text of the update log a summary names: Terraform's plan, with
// the attribute paths it highlights, goes to that file and only a step line
// reaches the terminal.
func (r cliResult) logOf(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`\(log: ([^)]+)\)`).FindAllStringSubmatch(r.stdout, -1)
	if len(m) == 0 {
		t.Fatalf("the summary names no log:\n%s", r.stdout)
	}
	b, err := os.ReadFile(m[len(m)-1][1])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (c cliResult) String() string {
	return "exit " + fmt.Sprint(c.code) + "\nstdout:\n" + c.stdout + "\nstderr:\n" + c.stderr
}

// fugaroInit runs fugaro update with args from a directory outside the
// checkout, with no terminal on stdin.
func (r *initRepoRig) fugaroInit(t *testing.T, args ...string) cliResult {
	t.Helper()
	return r.fugaroInitTyped(t, "", args...)
}

// fugaroInitNoTerminal is fugaro update with nobody at a terminal: what a
// coding agent's session or a pipe has, where no step is confirmed.
func (r *initRepoRig) fugaroInitNoTerminal(t *testing.T, args ...string) cliResult {
	t.Helper()
	return r.fugaroInitIn(t, nil, args...)
}

// fugaroInitTyped is fugaro update run at a (pseudo) terminal where typed is
// what the person types, line by line: the typed-only confirmations (a billable
// first image build) are given nowhere else.
func (r *initRepoRig) fugaroInitTyped(t *testing.T, typed string, args ...string) cliResult {
	t.Helper()
	master, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer master.Close()
	defer tty.Close()
	go func() { _, _ = io.Copy(io.Discard, master) }() // the terminal's echo
	if _, err := master.WriteString(typed); err != nil {
		t.Fatal(err)
	}
	return r.fugaroInitIn(t, tty, args...)
}

// convergeCmd is the command every run below invokes, and it is what these
// tests run instead of the retired word: since W1.2 (task W1.2 of
// docs/setup-wizard/implementation-plan.md) the old `init` is a hidden
// tombstone that applies nothing and exits 1, so a run that still named it
// would be that refusal and this package would be red.
//
// The converge `init` used to be is two commands over one engine: `fugaro
// setup`, the first run, which creates, and `fugaro update`, the re-converge of
// an installation that already exists, which creates nothing. `update` is the
// door these tests are about. Every rig below starts from an installation
// newInitRepoRig has already applied — the state bucket's
// installation/default.tfstate and the local config the converge left — so what
// each run exercises is a re-converge, which is update's own contract ("the
// re-converge of an installation ... or, with --repo, for the repository of the
// checkout at PATH"), and it is the door W5.2 renamed this file and its tests
// after (`internal/e2e/update_test.go`, `TestUpdate*`). W5.2 kept
// `TestUpdateBuildsThenDeploys` and `TestUpdateBuildNeedsConfirmation` as
// the only candidates for `TestSetup*`, and that split is the owner's to call
// with W1.3; all 27 run under this one word until then.
//
// The word is one constant in one place because it is one decision: W5.2 moved
// it here and nothing else in the file moved with it. Every assertion below
// stays as it is.
const convergeCmd = "update"

func (r *initRepoRig) fugaroInitIn(t *testing.T, stdin *os.File, args ...string) cliResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// the converge refuses in a coding agent's session, and these tests
	// may be run from one: the markers are cleared, as a person's terminal has none.
	env := os.Environ()
	for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_CODE_REMOTE", "CURSOR_AGENT", "AI_AGENT"} {
		env = append(env, k+"=")
	}
	// The repository is the checkout's own, and these tests mean to onboard
	// it: the one non-interactive opt-in for a repository the local config does
	// not list (the gate itself is tested in internal/cli).
	if slices.Contains(args, "--repo") && !slices.Contains(args, "--print-vars") && !slices.Contains(args, "--plan-only") && !slices.Contains(args, "--forget") && !slices.Contains(args, "--onboard-repo") {
		args = append(slices.Clone(args), "--onboard-repo", r.repo)
	}
	cmd := exec.CommandContext(ctx, r.fugaro, append([]string{convergeCmd}, args...)...)
	cmd.Dir = r.dir
	cmd.Env = hermeticEnv(env)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := cliResult{stdout: stdout.String(), stderr: stderr.String()}
	// gocloud says this when a gs:// bucket is opened without credentials: the
	// rig's endpoints are fakes, and nothing in init may open a real bucket.
	if strings.Contains(res.stderr+res.stdout, "Default Credentials") {
		t.Fatalf("fugaro update tried to open a real gs:// bucket:\n%s\n%s", res.stderr, res.stdout)
	}
	var xe *exec.ExitError
	switch {
	case errors.As(err, &xe):
		res.code = xe.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	return res
}

// calls are the terraform subcommands run so far, as "<root> <subcommand>".
func (r *initRepoRig) calls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.dir, "calls.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c struct {
			Args []string `json:"args"`
			Dir  string   `json:"dir"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		sub := c.Args[0]
		if sub == "state" {
			sub += " " + c.Args[1] + " " + strings.Join(c.Args[len(c.Args)-1:], " ")
		}
		out = append(out, filepath.Base(c.Dir)+" "+sub)
	}
	return out
}

func count(calls []string, call string) int {
	n := 0
	for _, c := range calls {
		if c == call {
			n++
		}
	}
	return n
}

// vars are the tfvars of the plan made after n applies.
func (r *initRepoRig) vars(t *testing.T, n int) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, fmt.Sprintf("vars-%d.json", n)))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// imports are the import addresses of the plan made after n applies,
// with their IDs.
func (r *initRepoRig) imports(t *testing.T, n int) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, fmt.Sprintf("imports-%d.json", n)))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Import []infra.Import `json:"import"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, i := range doc.Import {
		out[i.To] = i.ID
	}
	return out
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

var managedLabels = map[string]string{gcp.LabelManaged: gcp.ManagedValue}

func withLabels(m map[string]string, kv ...string) map[string]string {
	out := maps.Clone(m)
	for i := 0; i < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

// bootstrap seeds exactly what the M4 bootstrap made for the sandbox fixture:
// each job with the M4 labels and the legacy image, its account with the
// legacy display name, the labelled secrets (stored, so with a version),
// the account's conditional grant on the runs bucket, and the accessor
// grants of the job account and of the bootstrap's shared build account.
func (r *initRepoRig) bootstrap(t *testing.T) {
	t.Helper()
	spec := r.spec
	legacyBuild := "serviceAccount:fugaro-build@" + initRepoProject + ".iam.gserviceaccount.com"
	var bucket []gcpfake.Binding
	accessors := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(spec.Workflows)) {
		ws := spec.Workflows[name]
		if ws.LegacyImage == "" {
			t.Fatal("the fixture's local config has no legacy registry")
		}
		saID := testutil.ServiceAccountNamed(ws.Slug, name)
		email := saID + "@" + initRepoProject + ".iam.gserviceaccount.com"
		r.iam.AddServiceAccount(initRepoProject, email, gcp.LegacyJobSADisplayName(ws.Slug, name))
		r.run.SetJob(testutil.JobNamed(ws.Slug, name),
			withLabels(managedLabels, gcp.LabelRepo, spec.Label, gcp.LabelWorkflow, name), ws.LegacyImage+":latest")
		bucket = append(bucket, gcpfake.Binding{Role: "roles/storage.objectUser", Members: []string{"serviceAccount:" + email},
			Condition: &gcpfake.IAMCondition{
				Title:      gcp.BucketConditionTitle(saID),
				Expression: gcp.BucketCondition(initRepoRunsBucket, gcp.JobBucketPrefixes, ws.Slug)}})
		for _, logical := range ws.SecretEnv {
			accessors[logical] = append(accessors[logical], "serviceAccount:"+email)
		}
		for _, logical := range ws.BuildSecrets {
			accessors[logical] = append(accessors[logical], legacyBuild)
		}
	}
	r.gcs.SetBucketPolicy(initRepoRunsBucket, bucket)
	for logical, id := range spec.Secrets {
		r.sm.Seed(id, withLabels(managedLabels, gcp.LabelRepo, spec.Label, gcp.LabelSecret, logical), []byte(secretValue(logical)))
		m := slices.Compact(slices.Sorted(slices.Values(accessors[logical])))
		r.sm.SetPolicy(id, []gcpfake.Binding{{Role: "roles/secretmanager.secretAccessor", Members: m}})
	}
}

// storedSecrets seeds the repository's secrets as fugaro secrets set makes
// them, each with a version, and nothing else.
func (r *initRepoRig) storedSecrets() {
	for logical, id := range r.spec.Secrets {
		r.sm.Seed(id, withLabels(managedLabels, gcp.LabelRepo, r.spec.Label, gcp.LabelSecret, logical), []byte(secretValue(logical)))
	}
}

// requests counts the requests every fake has had.
func (r *initRepoRig) requests() int {
	n := 0
	for _, s := range []*gcpfake.Server{r.gcs.Server, r.crm.Server, r.ar.Server, r.iam.Server, r.run.Server, r.sm.Server, r.build.Server, r.logs.Server, r.sched.Server} {
		n += len(s.Requests())
	}
	return n
}

// noSecretValues checks that no seeded secret value reached the output,
// the local config, or any plan's tfvars and imports.
func (r *initRepoRig) noSecretValues(t *testing.T, res cliResult) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(r.dir, "*-*.json"))
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, r.cfg)
	texts := map[string]string{"stdout": res.stdout, "stderr": res.stderr}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		texts[f] = string(b)
	}
	if len(files) < 3 {
		t.Fatalf("no tfvars or imports to check: %q", files)
	}
	for logical := range r.spec.Secrets {
		for where, text := range texts {
			if strings.Contains(text, secretValue(logical)) {
				t.Errorf("the value of %s reached %s", logical, where)
			}
		}
	}
}

func secretValue(logical string) string { return "planted-value-" + logical }

func (r *initRepoRig) localConfig(t *testing.T) *localcfg.Config {
	t.Helper()
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return lc
}

// A base image outside the installation's base registry is a warning, not
// a refusal: the build account reads only that registry, so its builds
// would fail at the pull.
func TestUpdateWarnsBaseImageOutsideBaseRegistry(t *testing.T) {
	r := sandboxRig(t)
	legacy := strings.Replace(initRepoBaseImage, "/fugaro-base/", "/fugaro/", 1)
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(r.cfgText, initRepoBaseImage, legacy, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.fugaroInit(t, "--repo", r.checkout)
	if res.code != 0 {
		t.Fatal(res)
	}
	if !strings.Contains(res.stdout, "Warning: ") || !strings.Contains(res.stdout, legacy) || !strings.Contains(res.stdout, infra.BaseRegistry) {
		t.Errorf("no warning about the base image:\n%s", res)
	}
	// The one in the base registry passes silently.
	r = sandboxRig(t)
	if res := r.fugaroInit(t, "--repo", r.checkout); res.code != 0 || strings.Contains(res.stdout, "base registry") {
		t.Errorf("a base image in the base registry:\n%s", res)
	}
}

// fugaro update --repo reads the installation's outputs in a directory of its own,
// so the installation's workdir (a fugaro update running meanwhile, or
// terraform run there by hand) keeps its tfvars, imports and saved plan.
func TestUpdateLeavesInstallationWorkdir(t *testing.T) {
	r := sandboxRig(t)
	dir, err := infra.InstallationWorkdir(os.Getenv, initRepoProject)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "gcp", "roots", "installation")
	files := map[string]string{infra.VarsFile: `{"project":"` + initRepoProject + `"}`, infra.ImportsFile: "{}", infra.PlanFile: "a plan"}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, root, files)
	res := r.fugaroInit(t, "--repo", r.checkout)
	if res.code != 0 {
		t.Fatal(res)
	}
	for name, want := range files {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Errorf("the installation workdir's %s = %q, %v; want it untouched", name, got, err)
		}
	}
	if count(r.calls(t), "installation output") != 1 {
		t.Errorf("calls = %q", r.calls(t))
	}
}

// managedInstallation writes the two marks a creating run leaves (the creation
// fact in the runs bucket and the project's label): `fugaro update` stops on an
// installation that carries neither, so a test that means an installation
// already there calls it first.
func (r *initRepoRig) managedInstallation(t *testing.T) {
	t.Helper()
	body, err := managed.Marker{
		Version:    managed.MarkerVersionNoBuilds,
		GCPProject: initRepoProject,
		Budget:     &managed.Budget{Amount: managed.DefaultBudgetAmount, Currency: managed.DefaultBudgetCurrency},
	}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	r.crm.SetLabels(initRepoProject, map[string]string{managed.ProjectLabelKey: managed.ProjectLabelValue})
	if err := r.runs.WriteAll(context.Background(), managed.MarkerObject, body, nil); err != nil {
		t.Fatal(err)
	}
}

// The values the repository of TestUpdateNamesARepositorysLiftedKeys writes for
// itself: the model it runs, the A/B opt-out and the level it reviews at, each
// of them a key release B refuses in a repository's own file (B3, B9, B11 of
// docs/repo-override-rulings).
const (
	liftRepoModel = "claude-haiku-4-5"
	liftRepoRigor = "pro"
)

// liftRepoRecipeName and liftRepoRecipeText are the repository recipe release B
// refuses on the default branch: .fugaro/recipes/<name>, which the run names
// with the publish that has to come first, since no copy of it is in the
// project's store (PR5, D3301).
const (
	liftRepoRecipeName = "nightly"
	liftRepoRecipeText = "version: 1\nname: nightly\nsteps:\n  - review: { max_rounds: 1 }\n"
)

// liftRepoAPI is the repository's own host, in the shape the Bitbucket adapter
// reads: the repository with its default branch, the commit that branch
// resolves to, one file, and the recipes folder with each of its files
// (bitbucket's Repository, Commit, Contents and Tree). It answers from the
// rig's checkout at its head commit, so what the update reads is the repository
// this installation holds, and a request it does not know fails the test rather
// than answering something the run would not have asked for.
type liftRepoAPI struct {
	t      *testing.T
	head   string
	yaml   []byte
	recipe string
}

func (a *liftRepoAPI) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	// The update reads through the credentials service's person proxy, which
	// forwards the REST root unchanged.
	rest := strings.TrimPrefix(req.URL.EscapedPath(), "/v1/bitbucket/proxy")
	// The service's own rules run first, so a shape the real person proxy
	// refuses fails here and not in a live update.
	classified, err := gitproxy.Classify(req.Method, rest, req.URL.Query())
	if err == nil {
		block := &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/acme/sandbox"}, Proxy: true}
		if v := gitproxy.Decide(classified, gitproxy.Identity{Person: true, ReadOnly: true}, "bitbucket/acme/sandbox", block); !v.Allow {
			err = errors.New(v.Reason)
		}
	}
	if err != nil {
		a.t.Errorf("the person proxy refuses %s %s: %v", req.Method, rest, err)
		http.Error(w, "refused", http.StatusBadRequest)
		return
	}
	req.URL.Path = rest
	const base = "/2.0/repositories/acme/sandbox"
	writeJSON := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	raw := func(b []byte) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(b)
	}
	switch {
	case req.URL.Path == base:
		writeJSON(map[string]any{"is_private": true, "mainbranch": map[string]any{"name": "master"}})
	case req.URL.Path == base+"/refs/branches":
		writeJSON(map[string]any{"values": []map[string]any{{"name": "master", "target": map[string]any{"hash": a.head}}}})
	case req.URL.Path == base+"/commit/"+a.head:
		writeJSON(map[string]any{"hash": a.head})
	case req.URL.Path == base+"/src/"+a.head+"/":
		writeJSON(map[string]any{"values": []map[string]any{
			{"path": ".fugaro", "type": "commit_directory"}, {"path": "fugaro.yaml", "type": "commit_file"},
		}})
	case strings.HasSuffix(req.URL.Path, "/.claude/settings.json") || strings.HasSuffix(req.URL.Path, "/docs/backlog/"):
		http.Error(w, "absent", http.StatusNotFound)
	case strings.HasSuffix(req.URL.Path, "/fugaro.yaml") && strings.Contains(req.URL.Path, "/src/"):
		raw(a.yaml)
	case strings.HasSuffix(req.URL.Path, "/.fugaro/recipes/") && strings.Contains(req.URL.Path, "/src/"):
		writeJSON(map[string]any{"values": []map[string]any{
			{"path": ".fugaro/recipes/" + a.recipe + ".yaml", "type": "commit_file", "size": len(liftRepoRecipeText)},
		}})
	case strings.HasSuffix(req.URL.Path, "/.fugaro/recipes/"+a.recipe+".yaml") && strings.Contains(req.URL.Path, "/src/"):
		raw([]byte(liftRepoRecipeText))
	default:
		a.t.Errorf("the update read %s %s, which this repository does not answer", req.Method, req.URL.Path)
		http.Error(w, "unexpected", http.StatusNotFound)
	}
}

// TestUpdateNamesARepositorysLiftedKeys is XB5 end to end: `fugaro update` over
// an installation whose repository writes keys this release refuses and keeps a
// .fugaro/recipes/ folder, read through the repository's own host. The run names
// every one of them — C1's sentence per key, PR5's line per file, with the
// publish that has to come first — and migrates nothing at all: the layer every
// run of the project resolves against is the document the installation
// published, the store holds no recipe, and no migration record is written
// (D3305). The second run says the same thing and leaves the project where it
// stands.
//
// The runs bucket is a directory of the rig's own and not the gs:// fake the
// other tests read through: on a fake endpoint `update` reads nothing of the
// repositories (fakeEndpointsOnGS) and names nothing, so a run against the fake
// could not tell a named repository from a skipped one.
func TestUpdateNamesARepositorysLiftedKeys(t *testing.T) {
	r := newInitRepoRig(t, "acme/sandbox", "https://bitbucket.org/acme/sandbox.git", func(y string) string {
		y = strings.Replace(y, "agent: { review_rounds", "agent: { model: "+liftRepoModel+", review_rounds", 1)
		// The project the repository belongs to: the sandbox fixture names none,
		// because it is committed once and read by every installation, and a
		// repository of a real one names its own — which is what the published
		// layer is checked against below.
		y = strings.Replace(y, "project: "+initRepoProjectName+"\n", "project: "+initRepoProjectName+"\ngcp_project: "+initRepoProject+"\n", 1)
		return y + "ab: { rate: 0 }\nrigor: { default: " + liftRepoRigor + " }\n"
	})
	r.managedInstallation(t)
	// The read goes through the service, so the repository's token is the stored one.
	r.storedSecrets()

	// The repository's default branch: the rig's checkout at its head commit,
	// with the folder recipe release B refuses beside its file.
	testutil.WriteFiles(t, r.checkout, map[string]string{".fugaro/recipes/" + liftRepoRecipeName + ".yaml": liftRepoRecipeText})
	testutil.Git(t, r.checkout, "add", "-A")
	testutil.Git(t, r.checkout, "commit", "-qm", "the recipe the repository still keeps")
	api := &liftRepoAPI{t: t, head: testutil.Git(t, r.checkout, "rev-parse", "HEAD"), recipe: liftRepoRecipeName}
	yaml, err := os.ReadFile(filepath.Join(r.checkout, "fugaro.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	api.yaml = yaml
	// TLS, because credentials_service.url is held to an https URL, and the
	// child trusts the stand-in through SSL_CERT_FILE.
	srv := httptest.NewTLSServer(api)
	defer srv.Close()
	certPath := filepath.Join(r.dir, "credentials-service-cert.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", certPath)
	fakeGcloud(t)

	runs := filepath.Join(r.dir, "runs")
	if err := os.MkdirAll(runs, 0o755); err != nil {
		t.Fatal(err)
	}
	// The layer file a run of the release behind leaves in the config
	// directory: the document the Layer stage publishes, and the one a run of
	// the repository resolves against.
	layerPath := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initRepoProjectName+".repos.yaml")
	shell := []byte("# the owner's own file, so it is no shell and is published\nversion: 1\nproject: " + initRepoProjectName + "\ngcp_project: " + initRepoProject + "\n")
	if err := os.WriteFile(layerPath, shell, 0o600); err != nil {
		t.Fatal(err)
	}
	// The installation's own config at the release behind: the repository it
	// holds, and the bucket its runs record in.
	behind := r.cfgText + "bucket_url: file://" + runs + "\n" +
		"credentials_service:\n  url: " + srv.URL + "\n" +
		"repos:\n  acme/sandbox:\n    provider: bitbucket\n    base_branch: master\n    workflows: [web]\n"
	if err := os.WriteFile(r.cfg, []byte(behind), 0o600); err != nil {
		t.Fatal(err)
	}

	first := r.fugaroInit(t)
	if first.code != 0 {
		t.Fatalf("want exit 0:\n%s\n%s", first.stdout, first.stderr)
	}
	// What the repository still writes, every line of it: C1's sentence per
	// key, and PR5's line for the file no copy of which is in the store.
	named := []string{
		"acme/sandbox: agent.model is the project's choice",
		"acme/sandbox: ab.rate is the project's",
		"acme/sandbox: rigor.default is the project's",
		"acme/sandbox: .fugaro/recipes/" + liftRepoRecipeName + ".yaml has no copy in the project store: run `fugaro recipes publish .fugaro/recipes/" + liftRepoRecipeName + ".yaml` first",
	}
	for _, line := range named {
		if !strings.Contains(first.stdout, line) {
			t.Errorf("the run does not name %q, so a person is not told what this release refuses:\n%s", line, first.stdout)
		}
	}
	// And nothing of the migration: no record, no recipe in the store, and the
	// layer the project resolves against is the document it published.
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	b, err := blobx.Open(context.Background(), "file://"+runs)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if rec, err := b.ReadAll(context.Background(), lift.RecordPath(slug)); err == nil {
		t.Errorf("the run wrote %s, and release B migrates nothing: %s", lift.RecordPath(slug), rec)
	}
	if stored, err := b.ReadAll(context.Background(), recipe.ObjectKey(liftRepoRecipeName)); err == nil {
		t.Errorf("the run published %s into the project's store, and release B migrates nothing: %s", liftRepoRecipeName, stored)
	}
	published, err := b.ReadAll(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatalf("the run published no %s, so the layer stage of this release never ran: %v", config.ReposKey, err)
	}
	layer, ps := config.ParseProjectRepos(published, config.ReposAnchor{Project: initRepoProjectName, GCPProject: initRepoProject})
	if len(ps) > 0 {
		t.Fatalf("the published layer does not read back: %v\n%s", ps, published)
	}
	for _, tc := range []struct{ what, got string }{
		{"defaults.agent.model", layer.Defaults.Agent.Model},
		{"defaults.rigor.repos.acme/sandbox", string(layer.Defaults.Rigor.Repos["acme/sandbox"])},
	} {
		if tc.got != "" {
			t.Errorf("the published layer's %s is %q, and release B migrates no repository value into the project:\n%s", tc.what, tc.got, published)
		}
	}
	if layer.AB != nil && len(layer.AB.Repos) > 0 {
		t.Errorf("the published layer's ab.repos is %+v, and release B moves no opt-out into the project:\n%s", layer.AB, published)
	}
	data, err := os.ReadFile(layerPath)
	if err != nil || !bytes.Equal(data, shell) {
		t.Errorf("the layer file reads\n%s\nwant\n%s\nnothing of the run may reach it", data, shell)
	}

	// The second run: the same lines, and the project byte for byte where the
	// first run left it.
	// The first run rewrites the config without the service block, which only
	// its deploy records.
	cfgNow, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, append(cfgNow, "credentials_service:\n  url: "+srv.URL+"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	second := r.fugaroInit(t)
	if second.code != 0 {
		t.Fatalf("the second run: want exit 0:\n%s\n%s", second.stdout, second.stderr)
	}
	for _, line := range named {
		if !strings.Contains(second.stdout, line) {
			t.Errorf("the second run does not name %q: the naming is what this release does, every time it runs:\n%s", line, second.stdout)
		}
	}
	after, err := b.ReadAll(context.Background(), config.ReposKey)
	if err != nil || !bytes.Equal(after, published) {
		t.Errorf("the second run changed the published layer:\n%s\nwant\n%s", after, published)
	}
	if _, err := b.ReadAll(context.Background(), lift.RecordPath(slug)); err == nil {
		t.Errorf("the second run wrote %s", lift.RecordPath(slug))
	}
}

// stateManaged and stateEmpty are terraform show -json of the
// repository's state before and after state rm (which leaves the outputs).
const (
	stateManaged = `{"format_version":"1.0","values":{"outputs":{"registry":{"value":"x"}},"root_module":{"child_modules":[{"address":"module.repo","resources":[{"address":"module.repo.google_service_account.build"}]}]}}}`
	stateEmpty   = `{"format_version":"1.0","values":{"outputs":{"registry":{"value":"x"}},"root_module":{}}}`
	// installationStateManaged is the installation's state while
	// Terraform manages it.
	installationStateManaged = `{"format_version":"1.0","values":{"outputs":{"runs_bucket":{"value":"x"}},"root_module":{"child_modules":[{"address":"module.installation","resources":[{"address":"module.installation.google_storage_bucket.runs"}]}]}}}`
)

// forgetRig is a sandbox rig whose repository has been applied: its state
// object exists in the (versioned) state bucket and manages resources.
func forgetRig(t *testing.T) (*initRepoRig, *blobx.Bucket, string) {
	t.Helper()
	r := sandboxRig(t)
	r.gcs.SetVersioning(initRepoStateBucket, true)
	state := r.gcs.Bucket(t, initRepoStateBucket)
	key := infra.RepoStatePrefix(r.spec.Slug) + "/default.tfstate"
	if err := state.WriteAll(context.Background(), key, []byte("{}"), nil); err != nil {
		t.Fatal(err)
	}
	r.script(t, "repo", -1, map[string]any{"show": map[string]any{"stdout": stateManaged}})
	// The copy of the root the release behind left in the repository's workdir:
	// the binary ships no repository root any more (UO6), and --forget reads it.
	wd, err := infra.RepoWorkdir(os.Getenv, initRepoProject, r.spec.Slug)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wd, "gcp", "roots", "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	return r, state, key
}

func exists(t *testing.T, b *blobx.Bucket, key string) bool {
	t.Helper()
	ok, err := b.Exists(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// After the installation's --forget (state rm), its state keeps its
// outputs but manages nothing: update --repo refuses to plan against it,
// and says to run fugaro setup first.
func TestUpdateRefusesForgottenInstallation(t *testing.T) {
	r := sandboxRig(t)
	r.script(t, "installation", -1, map[string]any{"output": map[string]any{"stdout": installationOutputs(t)}, "show": map[string]any{"stdout": stateEmpty}})
	res := r.fugaroInit(t, "--repo", r.checkout)
	if res.code != 1 || !strings.Contains(res.stderr, "run fugaro setup first") || !strings.Contains(res.stderr, "forgotten") {
		t.Fatalf("fugaro update --repo on a forgotten installation:\n%s", res)
	}
	if calls := r.calls(t); count(calls, "repo plan") != 0 || count(calls, "repo apply") != 0 {
		t.Errorf("calls = %q, want no plan or apply of the repository", calls)
	}
}

// An installation applied before the tag mover role existed outputs no
// role_ids.tag_mover: update --repo refuses to plan a grant of a role that
// isn't there, and says to run fugaro setup first.
func TestUpdateRefusesInstallationWithoutTagMover(t *testing.T) {
	r := sandboxRig(t)
	var outs map[string]map[string]any
	if err := json.Unmarshal([]byte(installationOutputs(t)), &outs); err != nil {
		t.Fatal(err)
	}
	delete(outs["role_ids"]["value"].(map[string]any), "tag_mover")
	b, err := json.Marshal(outs)
	if err != nil {
		t.Fatal(err)
	}
	r.script(t, "installation", -1, map[string]any{"output": map[string]any{"stdout": string(b)}, "show": map[string]any{"stdout": installationStateManaged}})
	res := r.fugaroInit(t, "--repo", r.checkout)
	if res.code != 1 || !strings.Contains(res.stderr, "run fugaro setup first") || !strings.Contains(res.stderr, "tag_mover") {
		t.Fatalf("fugaro update --repo on an installation without the tag mover role:\n%s", res)
	}
	if calls := r.calls(t); count(calls, "repo plan") != 0 || count(calls, "repo apply") != 0 {
		t.Errorf("calls = %q, want no plan or apply of the repository", calls)
	}
}

// An installation applied before M9a has no project_name: every job
// carries the name, so fugaro update --repo refuses it and names the fix.
func TestUpdateRefusesUnnamedInstallation(t *testing.T) {
	r := sandboxRig(t)
	var outs map[string]map[string]any
	if err := json.Unmarshal([]byte(installationOutputs(t)), &outs); err != nil {
		t.Fatal(err)
	}
	delete(outs, "project_name")
	b, err := json.Marshal(outs)
	if err != nil {
		t.Fatal(err)
	}
	r.script(t, "installation", -1, map[string]any{"output": map[string]any{"stdout": string(b)}, "show": map[string]any{"stdout": installationStateManaged}})
	res := r.fugaroInit(t, "--repo", r.checkout)
	if res.code != 1 || !strings.Contains(res.stderr, "the installation has no project name") || !strings.Contains(res.stderr, "fugaro setup --name "+initRepoProjectName) {
		t.Fatalf("fugaro update --repo on an unnamed installation:\n%s", res)
	}
	if calls := r.calls(t); count(calls, "repo plan") != 0 || count(calls, "repo apply") != 0 {
		t.Errorf("calls = %q, want no plan or apply of the repository", calls)
	}
}

func TestUpdateForget(t *testing.T) {
	r, state, key := forgetRig(t)
	// Without a terminal, nothing is forgotten.
	res := r.fugaroInitNoTerminal(t, "--repo", r.checkout, "--forget")
	if res.code != 1 || count(r.calls(t), "repo state rm module.repo") != 0 || !exists(t, state, key) {
		t.Fatalf("forgot without a confirmation:\n%s\n%q", res, r.calls(t))
	}
	res = r.fugaroInit(t, "--repo", r.checkout, "--forget")
	if res.code != 0 {
		t.Fatal(res)
	}
	calls := r.calls(t)
	if count(calls, "repo state rm module.repo") != 1 || count(calls, "repo plan") != 0 || count(calls, "repo apply") != 0 {
		t.Errorf("calls = %q, want one state rm and no plan or apply", calls)
	}
	if exists(t, state, key) {
		t.Errorf("the repository's state object is still there")
	}
	if !exists(t, state, infra.StatePrefixInstallation+"/default.tfstate") {
		t.Errorf("the installation's state went too")
	}
}

func TestUpdateForgetStateRmFailsKeepsObject(t *testing.T) {
	r, state, key := forgetRig(t)
	r.script(t, "repo", -1, map[string]any{
		"show":     map[string]any{"stdout": stateManaged},
		"state rm": map[string]any{"exit": 1, "stderr": "Error acquiring the state lock"},
	})
	res := r.fugaroInit(t, "--repo", r.checkout, "--forget")
	if res.code != 2 {
		t.Fatalf("want exit 2:\n%s", res)
	}
	if !exists(t, state, key) {
		t.Errorf("the state object was deleted though state rm failed")
	}
}

func TestUpdateForgetRefusesUnversionedStateBucket(t *testing.T) {
	r, state, key := forgetRig(t)
	r.gcs.SetVersioning(initRepoStateBucket, false)
	res := r.fugaroInit(t, "--repo", r.checkout, "--forget")
	if res.code != 1 || !strings.Contains(res.stderr, "no object versioning") {
		t.Fatalf("want exit 1 about versioning:\n%s", res)
	}
	if count(r.calls(t), "repo state rm module.repo") != 0 || !exists(t, state, key) {
		t.Errorf("forgot anyway: %q", r.calls(t))
	}
}

func TestUpdateNeedsInstallation(t *testing.T) {
	r := sandboxRig(t)
	if err := r.gcs.Bucket(t, initRepoStateBucket).Delete(context.Background(), infra.StatePrefixInstallation+"/default.tfstate"); err != nil {
		t.Fatal(err)
	}
	res := r.fugaroInit(t, "--repo", r.checkout)
	if res.code != 1 || !strings.Contains(res.stderr, "run fugaro setup first") {
		t.Fatalf("want exit 1 with run fugaro setup first:\n%s", res)
	}
}

func TestUpdateNeedsFugaroYAML(t *testing.T) {
	r := sandboxRig(t)
	testutil.Git(t, r.checkout, "rm", "-q", "fugaro.yaml")
	res := r.fugaroInit(t, "--repo", r.checkout)
	if res.code != 1 || !strings.Contains(res.stderr, "/fugaro:setup") || !strings.Contains(res.stderr, "fugaro config example") {
		t.Fatalf("want exit 1 pointing at /fugaro:setup:\n%s", res)
	}
}

func TestUpdateRefusesInstallationFlags(t *testing.T) {
	r := sandboxRig(t)
	for _, args := range [][]string{
		{"--repo", r.checkout, "--config-only"},
		{"--repo", r.checkout, "--operator", "user:a@example.com"},
		{"--repo", r.checkout, "--registry-cleanup", "on"},
		{"--repo", r.checkout, "--forget", "--allow-job-delete"},
		{"--repo", r.checkout, "--plan-only", "--print-vars"},
		{"--no-build"},
		{r.checkout},
	} {
		res := r.fugaroInit(t, args...)
		if res.code != 1 {
			t.Errorf("%q: want exit 1:\n%s", args, res)
		}
	}
	if calls := r.calls(t); len(calls) != 0 {
		t.Errorf("terraform ran: %q", calls)
	}
}

// fugaro update --repo with the Storage API disabled fails as a remote error
// at the state bucket, not as "no installation: run fugaro setup first".
func TestUpdateStorageDisabledIsRemote(t *testing.T) {
	r := sandboxRig(t)
	r.su.Disable("storage.googleapis.com", r.gcs.Server)
	res := r.fugaroInit(t, "--repo", r.checkout, "--plan-only")
	if res.code != 2 || !strings.Contains(res.stderr, "state bucket") || strings.Contains(res.stderr, "run fugaro setup first") {
		t.Fatalf("want exit 2 at the state bucket:\n%s", res)
	}
	if len(r.calls(t)) != 0 {
		t.Fatalf("terraform calls %q", r.calls(t))
	}
}

// logNamedIn reads the run log the terminal names ("Log:  PATH" under a
// stage's failure, "Log: PATH" under the summary) when it shows only a line.
func logNamedIn(t *testing.T, stdout string) string {
	t.Helper()
	m := regexp.MustCompile(`Log: +(\S+)`).FindStringSubmatch(stdout)
	if m == nil {
		return ""
	}
	b, err := os.ReadFile(m[1])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
