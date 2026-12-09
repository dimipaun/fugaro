package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// checkoutWith creates a remote holding files, clones it, and makes the
// clone the working directory.
func checkoutWith(t *testing.T, files map[string]string) string {
	t.Helper()
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, files)
	parent := t.TempDir()
	dir := filepath.Join(parent, "app")
	testutil.Git(t, parent, "clone", "--quiet", remote, dir)
	t.Chdir(dir)
	return dir
}

// npmFiles is a Node checkout with an npm lockfile and no dependencies.
func npmFiles() map[string]string {
	return map[string]string{
		"fugaro.yaml":       cliMinimalYAML,
		"package.json":      `{"name":"app","private":true}`,
		"package-lock.json": `{"name":"app","lockfileVersion":3,"requires":true,"packages":{"":{"name":"app"}}}`,
	}
}

func TestImageRenderGenerated(t *testing.T) {
	checkoutWith(t, npmFiles())
	out, _, err := execute(t, "image", "render")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"FROM ${FUGARO_BASE}", "# Dependency warm-up for package-lock.json.\nRUN npm ci\n", "finalize-checkout /work/repo"} {
		if !strings.Contains(out, want) {
			t.Errorf("render output lacks %q:\n%s", want, out)
		}
	}
}

func TestImageRenderRepositoryDockerfile(t *testing.T) {
	const df = "ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\nRUN git clone \"$REPO_URL\" /work/repo\n"
	files := npmFiles()
	files["fugaro.yaml"] = strings.Replace(cliMinimalYAML, "{ commands:", "{ dockerfile: .fugaro/app.Dockerfile, commands:", 1)
	files[".fugaro/app.Dockerfile"] = df
	checkoutWith(t, files)
	out, stderr, err := execute(t, "image", "render")
	if err != nil {
		t.Fatal(err)
	}
	if out != df || !strings.Contains(stderr, "uses the repository Dockerfile .fugaro/app.Dockerfile") {
		t.Fatalf("stdout %q, stderr %q", out, stderr)
	}
}

func TestImageRenderNeedsCheckout(t *testing.T) {
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	_, _, err := execute(t, "image", "render")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "not inside a git checkout") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
}

func TestImageRenderReportsConfigProblems(t *testing.T) {
	files := npmFiles()
	files["fugaro.yaml"] = strings.Replace(cliMinimalYAML, "github", "gitlab", 1)
	checkoutWith(t, files)
	_, _, err := execute(t, "image", "render")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "git.provider: must be one of github, bitbucket") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
}

// `fugaro image render` is exempt from --json, because
// its output is the Dockerfile itself. Its help text says so.
func TestImageRenderHelpNotesJSONExemption(t *testing.T) {
	cmd := newImageRenderCmd()
	if !strings.Contains(cmd.Long, "--json") {
		t.Fatalf("image render help does not mention the --json exemption: %q", cmd.Long)
	}
}

// executeStdin is execute with stdin.
func executeStdin(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var out, errOut bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(NormalizeArgs(args))
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// TestImageSelftestCommand checks the stdin and stdout contract; the checks
// themselves are covered in internal/image.
func TestImageSelftestCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // keep the developer's own ~/.docker and ~/.npmrc out of it
	if _, _, err := executeStdin(t, "{not json", "image", "selftest"); err == nil || !strings.Contains(err.Error(), "reading the selftest spec") {
		t.Fatalf("err = %v", err)
	}
	spec := `{"base":"base","repo_dir":"` + filepath.Join(t.TempDir(), "missing") + `","commit":"abc"}`
	out, _, err := executeStdin(t, spec, "image", "selftest")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	var rep image.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("stdout is not a report: %v\n%s", err, out)
	}
	for _, c := range rep.Checks {
		if c.Name == "checkout" && !c.OK && !rep.Passed {
			return
		}
	}
	t.Fatalf("want a failed checkout check, got %+v", rep)
}

// TestImageBuildLocalPrintsJSON pins the JSON contract of
// `image build --local --json`: the field names and the smoke report a reader
// outside this binary consumes. The docker-tagged tests used to pin it by
// running the command and unmarshalling its stdout; they drive the machinery in
// process now (the command's --local arm is behind the door D1900 shut), so the
// printing is pinned here, without Docker.
func TestImageBuildLocalPrintsJSON(t *testing.T) {
	res := &image.LocalResult{Image: "app:local", Base: "fugaro-base:1.2.3", Dockerfile: "generated",
		Commit: "c0ffee", Origin: "https://github.com/acme/app.git",
		Smoke: &image.Report{Passed: true, Checks: []image.Check{{Name: "checkout", OK: true}}}}
	var out bytes.Buffer
	if err := printImageResult(&out, res, true); err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
	}
	for _, key := range []string{"image", "base", "dockerfile", "commit", "origin", "smoke"} {
		if _, ok := got[key]; !ok {
			t.Errorf("JSON lacks %q:\n%s", key, out.String())
		}
	}
	if _, ok := got["error"]; ok {
		t.Errorf("a successful build prints an empty error:\n%s", out.String())
	}
	var smoke image.Report
	if err := json.Unmarshal(got["smoke"], &smoke); err != nil || !smoke.Passed || len(smoke.Checks) != 1 || smoke.Checks[0].Name != "checkout" {
		t.Errorf("smoke = %s, %v", got["smoke"], err)
	}

	// A build that failed carries the error for the reader, on the same object.
	res.Error = "docker build failed (its output is above)"
	out.Reset()
	if err := printImageResult(&out, res, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"error": "docker build failed (its output is above)"`) {
		t.Errorf("json = %s", out.String())
	}
}

func TestImageBuildLocalRejectsRepo(t *testing.T) {
	_, _, err := execute(t, "image", "build", "--local", "--repo", "acme/app")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--repo applies to Cloud Build") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
}

func TestImageBuildDevBuildNeedsBase(t *testing.T) {
	checkoutWith(t, npmFiles())
	_, _, err := execute(t, "image", "build", "--local")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "development build") || !strings.Contains(err.Error(), "--base") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
}

func TestImageBuildReportsConfigProblems(t *testing.T) {
	files := npmFiles()
	files["fugaro.yaml"] = strings.Replace(cliMinimalYAML, "github", "gitlab", 1)
	checkoutWith(t, files)
	_, _, err := execute(t, "image", "build", "--local", "--base", "fugaro-base:dev")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro.yaml has 1 problem(s)") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
}

// bitbucketYAML is cliMinimalYAML on Bitbucket, with one workflow secret.
var bitbucketYAML = strings.Replace(strings.Replace(cliMinimalYAML, "provider: github", "provider: bitbucket", 1),
	"{ commands:", "{ secrets: [{ name: npm-token, env: NPM_TOKEN }], commands:", 1)

// cloudBuildCheckout is a Bitbucket checkout of acme/app whose origin is
// https, with a local config pointing at a Cloud Build fake. The local
// config's repos entry is switched to Bitbucket to match. The repository's
// image registry exists unless bare.
func cloudBuildCheckout(t *testing.T, bare bool) (*gcpfake.Build, *cloudFixture) {
	t.Helper()
	files := npmFiles()
	files["fugaro.yaml"] = bitbucketYAML
	dir := checkoutWith(t, files)
	testutil.Git(t, dir, "remote", "set-url", "origin", "https://bitbucket.org/acme/app.git")
	fb := gcpfake.NewBuild(t)
	sm := gcpfake.NewSecrets(t)
	f := newCloudFixture(t, "cloud_build: "+fb.URL+"/", "secret_manager: "+sm.URL+"/")
	f.sm = sm
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "provider: github", "provider: bitbucket", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if !bare {
		fb.AddRegistry("proj-1234", "us-east5", gcp.RegistryRepoID(mustSlug("bitbucket", "acme/app")))
	}
	// Every build of this fixture leases its cost before it is submitted (T4),
	// so the installation's budget database, its caps and the price lookup are
	// part of what a checkout that can build is.
	buildBudgetWorld(t, f)
	return fb, f
}

// cloudBuildSpec's GitSecretID is the parameter it is given, never
// rs.Secrets[ws.GitSecret] looked up inside again (N1): the repository's own
// copy is not what Readiness may have resolved the logical name to, so a
// regression to the old internal read would submit every build naming a
// secret ID the build account may not be granted.
func TestCloudBuildSpecUsesPassedGitSecretID(t *testing.T) {
	cfg, problems := config.Parse([]byte(bitbucketYAML))
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	rs := infra.RepoSpec{Name: "acme/app", Slug: mustSlug("bitbucket", "acme/app"), Provider: "bitbucket",
		RepoURL:   "https://bitbucket.org/acme/app.git",
		Workflows: map[string]infra.WorkflowSpec{"app": {}},
		Secrets:   map[string]string{"bitbucket-token": "repo-scoped-id"}}
	spec, err := cloudBuildSpec(rs, cfg, "app", "b:1", "E2_HIGHCPU_8", "gs://runs", "project-wide-id")
	if err != nil {
		t.Fatal(err)
	}
	if spec.GitSecretID != "project-wide-id" {
		t.Fatalf("GitSecretID = %q, want the parameter project-wide-id (not the repository's own %q)", spec.GitSecretID, rs.Secrets["bitbucket-token"])
	}
}

// cloudBuildCheckoutWithProjectSecret is cloudBuildCheckout with
// bitbucket-token allow-listed project-wide for acme/app, the repository's
// own container present with no enabled version, the project copy holding
// one, and the build account granted member of it when granted is true.
// It returns the fixture, the fake's Cloud Build and the two secret IDs.
func cloudBuildCheckoutWithProjectSecret(t *testing.T, granted bool) (*cloudFixture, *gcpfake.Build, string, string) {
	t.Helper()
	fb, f := cloudBuildCheckout(t, false)
	// The B1 cases are about the Git credential a build reads from the project's
	// secret, which is the repository whose root was applied with the service
	// OFF: a served repository's build clones keyless and names no secret.
	f.noCredentialsService(t)
	f.appendConfig(t, "project_secrets:\n  bitbucket-token:\n    allow_data_to: [acme/app]\n")
	slug := mustSlug("bitbucket", "acme/app")
	repoID, projectID := gcp.SecretID(slug, "bitbucket-token"), gcp.ProjectSecretID("aurora", "bitbucket-token")
	f.sm.Seed(repoID, nil, nil) // created, no enabled version: a build cannot read it
	f.sm.Seed(projectID, nil, []byte("project-token"))
	if granted {
		sa := "serviceAccount:" + gcp.BuildServiceAccountID(slug) + "@proj-1234.iam.gserviceaccount.com"
		f.sm.SetPolicy(projectID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{sa}}})
	}
	return f, fb, repoID, projectID
}

// gitSecretVersionName is the availableSecrets versionName a build naming
// secret ID id sends.
func gitSecretVersionName(id string) string {
	return "projects/proj-1234/secrets/" + id + "/versions/latest"
}

// availableGitSecret is the credential versionName of the last request the
// fake Cloud Build saw.
func availableGitSecret(t *testing.T, fb *gcpfake.Build) string {
	t.Helper()
	secrets, _ := fb.Last()["availableSecrets"].(map[string]any)
	sm, _ := secrets["secretManager"].([]any)
	first, _ := sm[0].(map[string]any)
	s, _ := first["versionName"].(string)
	return s
}

// B1: a standalone fugaro image build resolves the provider credential's ID
// from live state (the repository's own copy has no version, so the project
// copy wins) and, when the build account's own grant already names that
// same ID, submits the build naming it -- no refusal.
func TestRunImageBuildCloudResolvesLiveAndMatchesGrant(t *testing.T) {
	_, fb, repoID, projectID := cloudBuildCheckoutWithProjectSecret(t, true)
	if _, _, err := executeBuild(t, "image", "build", "--base", "b:1"); err != nil {
		t.Fatal(err)
	}
	if got := availableGitSecret(t, fb); got != gitSecretVersionName(projectID) {
		t.Fatalf("availableSecrets names %q, want the project-wide copy %q (the repository's own %q has no version)", got, projectID, repoID)
	}
}

// B1: a repository override stored after the last apply makes the live
// resolution prefer the repository's own ID while the build account's grant
// still names the project copy. The build is refused, naming both IDs,
// before anything is submitted (a build submitted on the wrong ID fails its
// clone at the end, long after it was billed).
func TestRunImageBuildCloudRefusesOnGrantMismatch(t *testing.T) {
	f, fb, repoID, projectID := cloudBuildCheckoutWithProjectSecret(t, true)
	// The override: a version stored for the repository's own copy after
	// the last apply, so the live resolution now prefers it -- while the
	// grant the apply fixed still names the project copy.
	f.sm.Seed(repoID, nil, []byte("repo-token"))
	_, _, err := executeBuild(t, "image", "build", "--base", "b:1")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), repoID) || !strings.Contains(err.Error(), projectID) || !strings.Contains(err.Error(), "update in") {
		t.Fatalf("exit %d, err %v: want a refusal naming both %s and %s and fugaro update --repo", ExitCode(err), err, repoID, projectID)
	}
	if len(fb.Requests()) != 0 {
		t.Errorf("a build was submitted anyway: %v", fb.Requests())
	}
}

// B1's third outcome, the one a naive "" == mismatch implementation would
// get wrong: nothing has ever granted the build account either candidate
// (the pre-first-apply state), but the repository's own copy does have an
// enabled version, so the build proceeds on it rather than being refused.
// Refusing here would block every repository's genuinely first build.
func TestRunImageBuildCloudProceedsWhenNothingGrantedYet(t *testing.T) {
	f, fb, repoID, _ := cloudBuildCheckoutWithProjectSecret(t, false)
	f.sm.Seed(repoID, nil, []byte("repo-token")) // the repository's own copy, versioned
	if _, _, err := executeBuild(t, "image", "build", "--base", "b:1"); err != nil {
		t.Fatalf("a first build was refused: %v", err)
	}
	if got := availableGitSecret(t, fb); got != gitSecretVersionName(repoID) {
		t.Fatalf("availableSecrets names %q, want the live-resolved %q", got, repoID)
	}
}

func TestImageBuildCloud(t *testing.T) {
	fb, _ := cloudBuildCheckout(t, false)
	const base = "us-east5-docker.pkg.dev/proj-1234/fugaro/fugaro-base:dev-abc"
	out, _, err := executeBuild(t, "image", "build", "--base", base)
	if err != nil {
		t.Fatal(err)
	}
	slug := mustSlug("bitbucket", "acme/app")
	image := gcp.ImageName("us-east5-docker.pkg.dev/proj-1234/"+gcp.RegistryRepoID(slug), slug, "app")
	// The sentence is the step's own line now (CL6), so it is one line of the
	// account rather than the whole of stdout.
	if !strings.Contains(out, "built "+image+"@sha256:") {
		t.Fatalf("output = %q", out)
	}
	subs, _ := fb.Last()["substitutions"].(map[string]any)
	if subs["_REPO_URL"] != "https://bitbucket.org/acme/app.git" || subs["_FUGARO_BASE"] != base || subs["_WORKFLOW"] != "app" ||
		subs["_GIT_USER"] != "x-token-auth" || subs["_SECRET_ENVS"] != "NPM_TOKEN" || subs["_BASE_BRANCH"] != "main" {
		t.Fatalf("substitutions = %v", subs)
	}
	if sa, _ := fb.Last()["serviceAccount"].(string); sa != "projects/proj-1234/serviceAccounts/"+gcp.BuildServiceAccountID(slug)+"@proj-1234.iam.gserviceaccount.com" {
		t.Fatalf("serviceAccount = %q", sa)
	}
}

func TestImageBuildCloudNoWait(t *testing.T) {
	fb, _ := cloudBuildCheckout(t, false)
	out, _, err := executeBuild(t, "image", "build", "--no-wait", "--base", "b:1")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range fb.Requests() {
		if r.Method == "GET" && strings.Contains(r.Path, "/builds/") {
			t.Errorf("--no-wait polled the build: %s", r.Path)
		}
	}
	if !strings.Contains(out, "submitted") {
		t.Errorf("output = %q", out)
	}
}

// A --no-wait build returns before anything knows how long it runs, so its
// whole reservation is recorded and that write is the command's last act. When
// that write fails the run still names the build: nothing waited for it, so it
// is running and billing from here on, and this command is the only thing that
// ever knew which build it is (G8 — the failure block carries the context a
// reader needs, and a settle that failed must not be the reason the only line
// naming the build is lost with it).
func TestImageBuildNoWaitSettleFailureNamesTheBuild(t *testing.T) {
	fb, f := cloudBuildCheckout(t, false)
	// The settle's own write, and only it: the lease a take writes carries no
	// "settled" key, so the build is submitted first and this failure lands
	// after it — the state the test is about.
	f.db.DenyKeys("settled")

	out, errOut, err := executeBuild(t, "image", "build", "--no-wait", "--base", "b:1")
	if err == nil {
		t.Fatalf("the build's spend could not be recorded and the command exited zero:\n%s%s", out, errOut)
	}
	if buildPosts(fb) != 1 {
		t.Fatalf("submitted %d builds, want the one the failure is about\n%s%s", buildPosts(fb), out, errOut)
	}
	if !strings.Contains(out, "submitted Cloud Build build ") {
		t.Errorf("the failed run never names the build it submitted and is still billing:\n%s", out)
	}
}

func TestImageBuildCloudRepoMustBeTheCheckout(t *testing.T) {
	fb, _ := cloudBuildCheckout(t, false)
	_, _, err := executeBuild(t, "image", "build", "--base", "b:1", "--repo", "acme/other")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if len(fb.Requests()) != 0 {
		t.Error("a build for another repository reached Cloud Build")
	}
}

func TestImageBuildCloudFailureIsRemote(t *testing.T) {
	fb, _ := cloudBuildCheckout(t, false)
	fb.Outcome = "FAILURE"
	out, _, err := executeBuild(t, "image", "build", "--base", "b:1")
	// The submission's own "log:" line is the run's output now — the log's, and
	// the terminal's under --verbose — so what a failed build shows is the
	// reporter's block: the step that failed, the error naming the build, and
	// the path the run's full output is in, which holds that line (G8, D1352).
	if ExitCode(err) != ExitRemoteError || !strings.Contains(out, markFailed+" app") || !strings.Contains(out, "Log:  ") {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, out)
	}
	if log := writesALog(t, "image-build"); !strings.Contains(log, "submitted; log: ") {
		t.Errorf("the run's full output does not hold the build's own submitted line:\n%s", log)
	}
}

// TestImageBuildCloudDigestUnknown: a SUCCESS without pushed-image results
// still built and pushed the tag, so it is a success, but the output says
// the digest is unknown rather than printing an empty one.
// TestImageBuildCountsTheWholeReservationWhenTheWatchIsLost: a wait that gives
// up is not a build that ended. Wait fails both for a build that finished badly
// — whose status is terminal — and for one whose status could not be read, and
// the second is a build that may still be running, which is what its own error
// says (internal/backend/gcp's Wait). The lease has to settle that one like
// --no-wait: the whole reservation, because Cloud Build goes on billing and the
// minute this command watched is not what the build costs.
//
// Mutation (run, restore): settle on "the wait returned an error" (waited true,
// which is what all three arms did) and this test fails with 15 600 µ$ counted —
// one minute at the lease's rate, with the rest of the reservation handed back
// to the day's caps while the build is still spending it.
func TestImageBuildCountsTheWholeReservationWhenTheWatchIsLost(t *testing.T) {
	fb, f := cloudBuildCheckout(t, false)
	// The first status read is refused, and a 403 is not something Wait retries:
	// the watch gives up at once, over a build Cloud Build is still running.
	fb.FailGets, fb.FailGetCode = 1, http.StatusForbidden
	_, stderr, err := executeBuild(t, "image", "build", "--base", "b:1")
	if err == nil {
		t.Fatalf("a build whose status could not be read succeeded:\n%s", stderr)
	}
	if ExitCode(err) != ExitRemoteError || !strings.Contains(err.Error(), "may still be running") {
		t.Fatalf("exit %d, err %v: want the lost watch's own error", ExitCode(err), err)
	}
	if buildPosts(fb) != 1 {
		t.Fatalf("the build was submitted %d times, want the one the lost watch is about", buildPosts(fb))
	}
	wholeReservationCounted(t, f.db, mustSlug("bitbucket", "acme/app"), "for a build whose watch was lost")
}

// TestImageBuildCountsWhatAWatchedBuildSpent: the other direction of the settle
// above, and the one the caps depend on. Cloud Build reports a finished build's
// status, image and log and no billed time, so the watch's own clock is the
// measurement (buildSpend, image_build_lease.go): the minutes it saw, at the
// rate the lease was taken at, capped at what the lease holds. What the day
// counts for a build that ended is that figure — the whole reservation is the
// fixed hour the build was allowed to cost, and the caps are what stands in
// place of the confirmation T4 removed (D1543), so a completed build that moved
// them by nothing, or by the whole hour, is the defect this pins.
//
// Mutation (run, restore): `return 0` from buildSpend's watched half and the day
// counts 0 µ$ for a build that ran; `return unspent` there and it counts the
// whole 936 000 µ$ reservation — measured, both of them, by putting each in and
// running this file's settle tests: nothing but this test and TestBuildSpend
// moves, because the build is reported as built, the lease as settled and the
// exit code zero either way.
func TestImageBuildCountsWhatAWatchedBuildSpent(t *testing.T) {
	fb, f := cloudBuildCheckout(t, false)
	slug := mustSlug("bitbucket", "acme/app")
	out, stderr, err := executeBuild(t, "image", "build", "--base", "b:1")
	if err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	if !strings.Contains(out, " built ") {
		t.Fatalf("output = %q: this test is about a build that ended, so it has to be one this command watched to SUCCESS", out)
	}
	if buildPosts(fb) != 1 || buildGets(fb) == 0 {
		t.Fatalf("the build was submitted %d times and its status read %d times, want the one submission this command waited on", buildPosts(fb), buildGets(fb))
	}
	// Hermetically the wait lasts milliseconds, and Cloud Build bills a partial
	// minute as a whole one: the figure is the first minute of the lease's hour.
	rate := buildRate(t)
	countedOnTheDay(t, f.db, slug, rate.MicrosPerMinute,
		"for a build this command watched to SUCCESS: the minute the watch measured is what it spent, while the whole reservation is what the arms that never watched one leave")
	// And the rest of the reservation is back with the caps: the lease keeps
	// what the build spent and reads as settled.
	var leases map[string]budget.BuildLease
	client, err := newBudgetClient(context.Background(), f.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get(context.Background(), budget.PathBuildLeases(slug), &leases); err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 {
		t.Fatalf("%d build leases are in the database, want the one this build took: %v", len(leases), leases)
	}
	for id, l := range leases {
		if l.State != budget.BuildLeaseSettled || l.Settled != rate.MicrosPerMinute || l.Released != l.Reserved-l.Settled {
			t.Errorf("the lease %s reads %s with %d µ$ settled and %d µ$ released of its %d µ$ reservation, want it settled for the first minute (%d µ$) with the rest given back",
				id, l.State, l.Settled, l.Released, l.Reserved, rate.MicrosPerMinute)
		}
	}
}

// buildGets are the build status reads the fake served: what tells a test that
// the watch of a build is under way. The submission itself is a POST to the
// builds collection, which this does not count.
func buildGets(fb *gcpfake.Build) int {
	n := 0
	for _, r := range fb.Requests() {
		if r.Method == "GET" && strings.Contains(r.Path, "/builds/") {
			n++
		}
	}
	return n
}

// TestImageBuildSettlesItsLeaseWhenTheContextIsCancelled: the interrupt a
// person sends during a build — Ctrl-C, SIGTERM, SIGHUP, which
// cmd/fugaro/main.go's signalContext turns into a cancelled command context,
// leaving the process alive until the command returns — reaches the settle
// that closes the lease, because that settle runs after the wait the interrupt
// broke. Made on that cancelled context the write fails at once, and what it
// leaves is worse than a missing line: the lease stays OPEN, and once its
// deadline passes the next command's reclaim releases it whole
// (imageCost.reclaim), counting 0 µ$ for a build Cloud Build is still running.
// The closing write is therefore made on a context of its own (leaseWriteCtx),
// and this is the test that really cancels the command's context, rather than
// handing the settle a context that was never live.
//
// Mutation (run, restore): drop the WithoutCancel from leaseWriteCtx and the
// day counters stay at 0 while the lease node reads open — the reviewer's own
// reproduction of this finding.
func TestImageBuildSettlesItsLeaseWhenTheContextIsCancelled(t *testing.T) {
	fb, f := cloudBuildCheckout(t, false)
	// WORKING is not terminal, so the watch polls it for as long as it is
	// allowed to: the build never ends and only the interrupt stops the watch.
	fb.Outcome = "WORKING"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The interrupt arrives once the build is out and being watched: by then
	// Cloud Build has it and bills for it whatever this command does next.
	go func() {
		for buildGets(fb) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	_, stderr, err := executeBuildCtx(t, ctx, "image", "build", "--base", "b:1")
	if err == nil {
		t.Fatalf("a build whose watch was interrupted succeeded:\n%s", stderr)
	}
	if ExitCode(err) != ExitRemoteError || !strings.Contains(err.Error(), "may still be running") {
		t.Fatalf("exit %d, err %v: want the interrupted watch's own error", ExitCode(err), err)
	}
	if buildPosts(fb) != 1 {
		t.Fatalf("the build was submitted %d times, want the one the interrupt is about", buildPosts(fb))
	}
	slug := mustSlug("bitbucket", "acme/app")
	wholeReservationCounted(t, f.db, slug, "for a build interrupted while this command watched it")
	// And the lease is closed, not left open for a later command's reclaim.
	var leases map[string]budget.BuildLease
	client, err := newBudgetClient(context.Background(), f.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get(context.Background(), budget.PathBuildLeases(slug), &leases); err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 {
		t.Fatalf("%d build leases are in the database, want the one build's this test read: %v", len(leases), leases)
	}
	for id, l := range leases {
		if l.State != budget.BuildLeaseSettled {
			t.Errorf("the lease %s reads %q, want %q: an interrupt is not a reason to leave a submitted build's reservation open for the next command to give back",
				id, l.State, budget.BuildLeaseSettled)
		}
	}
}

// TestImageBuildWithoutABudgetBackendBuildsUncounted: the installation of an
// owner who never ran `fugaro update --firebase-project` has no budget backend
// at all, and its builds take no lease — there is no ledger to write a
// reservation into, no cap to judge the build against, and no permission on the
// Cloud Billing catalog the price is read from (billing-price-spike.md §1.2),
// so the lookup must not run there. The build is still submitted: a run has
// proceeded on such a project all along (launch_budget.go), and the command
// that would otherwise refuse is `fugaro update`'s own checkout stage, whose
// step 4 rebuilds stale images — a refusal there would be an operator step the
// one upgrade command is not allowed to need (HARD RULE).
//
// Mutation (run, restore): let openBuildLease fall through to budgetDBFor on
// this installation and the build fails with the operator sentence and 0 posts;
// delete the note and the one line that says the build is uncounted is gone.
func TestImageBuildWithoutABudgetBackendBuildsUncounted(t *testing.T) {
	fb, f := cloudBuildCheckout(t, false)
	dropBudgetBackend(t, f)
	// What the spike's §1.2 forbids is the *call*, not a wrong answer from it:
	// a lookup that ran here would be a request the installation holds no
	// permission for, so the failure is the assertion.
	was := newBuildPricer
	newBuildPricer = func(string, budget.CatalogCreds) buildPricer {
		t.Error("the Cloud Billing price lookup ran on an installation with no budget backend")
		return fakePricer{book: pricedBook()}
	}
	t.Cleanup(func() { newBuildPricer = was })

	_, stderr, err := executeBuild(t, "image", "build", "--base", "b:1")
	if err != nil {
		t.Fatalf("a build on an installation with no budget backend failed: %v\n%s", err, stderr)
	}
	for _, want := range []string{"has no Firebase budget backend", "this build takes no lease and nothing counts its cost",
		"fugaro update --firebase-project proj-1234"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if buildPosts(fb) != 1 {
		t.Fatalf("the build was submitted %d times, want the one build this installation cannot lease", buildPosts(fb))
	}
	// The database the fixture's block pointed at is still up, and it is the
	// one place a lease would have gone: nothing may be in it.
	slug := mustSlug("bitbucket", "acme/app")
	if v := f.db.Value(budget.PathBuildLeases(slug)); v != nil {
		t.Errorf("a build with no lease to take wrote %v at %s", v, budget.PathBuildLeases(slug))
	}
	if v := f.db.Value(budget.PathSpendRepo(today(), slug)); v != nil {
		t.Errorf("a build with nothing reserved counted %v at %s", v, budget.PathSpendRepo(today(), slug))
	}
}

func TestImageBuildCloudDigestUnknown(t *testing.T) {
	fb, _ := cloudBuildCheckout(t, false)
	fb.NoResults = true
	out, _, err := executeBuild(t, "image", "build", "--base", "b:1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "@ ") || strings.HasSuffix(strings.TrimSpace(out), "@") || !strings.Contains(out, "digest unknown") {
		t.Errorf("output = %q", out)
	}
}

// The build always records to the runs bucket, the only bucket its account
// may write; ls and image status read it there too. A bucket_url off GCS
// (a test's local stand-in for the runs bucket) is read in its place, and
// any bucket_url other than the runs bucket gets a warning from the build.
func TestBuildRecordBucketAgreesWithReaders(t *testing.T) {
	for _, c := range []struct {
		bucketURL, read string
		note            bool
	}{
		{"", "gs://fugaro-runs-x", false},
		{"gs://fugaro-runs-x", "gs://fugaro-runs-x", false},
		{"gs://other-bucket", "gs://fugaro-runs-x", true},
		{"gs://other-bucket/prefix", "gs://fugaro-runs-x", true},
		{"file:///tmp/runs", "file:///tmp/runs", true},
	} {
		lc := &localcfg.Config{RunsBucket: "fugaro-runs-x", Bucket: c.bucketURL}
		if got := lc.RecordBucketURL(); got != "gs://fugaro-runs-x" {
			t.Errorf("bucket_url %q: the build records to %s, want the runs bucket", c.bucketURL, got)
		}
		if got := recordReadURL(lc); got != c.read {
			t.Errorf("bucket_url %q: ls and image status read %s, want %s", c.bucketURL, got, c.read)
		}
		if note := buildRecordNote(lc); (note != "") != c.note {
			t.Errorf("bucket_url %q: note %q, want one: %v", c.bucketURL, note, c.note)
		}
	}
}

// With a bucket_url other than the runs bucket, fugaro image build still
// sends the runs bucket as the record's bucket: the build account can't
// write anywhere else, so the gate would fail after a whole billable build.
func TestImageBuildRecordsToTheRunsBucket(t *testing.T) {
	fb, f := cloudBuildCheckout(t, false)
	setBucketURL(t, f, "gs://other-bucket")
	_, stderr, err := executeBuild(t, "image", "build", "--base", "b:1")
	if err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	subs, _ := fb.Last()["substitutions"].(map[string]any)
	if subs["_BUCKET"] != "gs://unused-bucket" {
		t.Fatalf("_BUCKET = %v, want the runs bucket gs://unused-bucket", subs["_BUCKET"])
	}
	if !strings.Contains(stderr, "gs://unused-bucket") || !strings.Contains(stderr, "bucket_url") {
		t.Errorf("no warning about bucket_url: %q", stderr)
	}
}

// setBucketURL points the fixture's local config at bucket_url u, with fake
// application default credentials, which gocloud reads (but never uses) to
// open a gs:// bucket.
func setBucketURL(t *testing.T, f *cloudFixture, u string) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "bucket_url: "+f.bucket, "bucket_url: "+u, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	adc := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(adc, []byte(`{"type":"authorized_user","client_id":"x","client_secret":"y","refresh_token":"z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adc)
	// A gs:// bucket can't be read here, so the project-name check (which
	// reads fugaro/project.json from it) is answered from its cache, as if
	// it had passed a moment ago.
	if err := localcfg.SaveNameCheck(os.Getenv, "aurora", localcfg.NameCheck{GCPProject: "proj-1234", RunsBucket: u, CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// TestImageBuildWritesALog: `fugaro image build` keeps a log (D1352), one step
// for the image it built, and what was the run's own progress line — the Cloud
// Build submission, which names the build's log — is in that log rather than on
// the screen.
func TestImageBuildWritesALog(t *testing.T) {
	cloudBuildCheckout(t, false)
	out, _, err := executeBuild(t, "image", "build", "--base", "b:1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	reported(t, out, "app")
	log := writesALog(t, "image-build")
	for _, want := range []string{"submitted; log:", "built "} {
		if !strings.Contains(log, want) {
			t.Errorf("the log holds no %q line:\n%s", want, log)
		}
	}
	if strings.Contains(out, "submitted; log:") {
		t.Errorf("the default view still prints the run's own progress line:\n%s", out)
	}
}

// TestRepoImageCommandsRefused: the per-repository image commands are gone
// (job-model IM5; D1190, D1199, D1200), so every one of them refuses and its
// refusal names image_name: — the forward path, the catalog entry a workflow
// points at — rather than answering D1900's notice and exiting 0. The derived
// build's machinery stays in the tree (fugaro update converges a release-behind
// installation with it), so the tests of that machinery open the door
// (TestMain) and this is the one that reads it as the CLI ships it.
func TestRepoImageCommandsRefused(t *testing.T) {
	if !repoImagesOffShipped {
		t.Error("the CLI ships with the per-repository image commands refused: the refusal is the release's behaviour, not a switch this test sets")
	}
	useVersion(t, "0.5.1")
	useSelf(t)
	noProjectLayerBucket(t)
	t.Cleanup(func() { repoImagesOff = false })
	repoImagesOff = true

	for _, args := range [][]string{
		{"image", "build", "--local"},
		{"image", "check"},
		{"image", "refresh"},
		{"image", "promote", "acme/app"},
	} {
		out, _, err := executeStdin(t, "", args...)
		if err == nil {
			t.Errorf("%v was answered %q, want a refusal", args, out)
			continue
		}
		if !strings.Contains(err.Error(), "image_name") {
			t.Errorf("%v's refusal does not name image_name: %v", args, err)
		}
	}

	// The repository's daily check job is deployed on a cloud that ran the
	// repository's own image, and Cloud Scheduler starts it on a schedule, so
	// the --job arm must not fail the execution: a non-zero exit would fail
	// every daily run and send the owner the check-job alert. It exits 0 with
	// one line naming image_name, where the commands a person runs refuse.
	t.Run("the check job does not fail the execution", func(t *testing.T) {
		out, _, err := executeStdin(t, "", "image", "check", "--job")
		if err != nil {
			t.Fatalf("image check --job exited non-zero (%v): a scheduled execution must not fail\n%s", err, out)
		}
		if !strings.Contains(out, "image_name") {
			t.Errorf("the check job's notice does not name image_name: %q", out)
		}
	})

	// A project with no catalog is the build's fallthrough arm: the command
	// opens the cloud to read the catalog, finds none, and refuses before it
	// submits anything.
	fb, _ := cloudBuildCheckout(t, false)
	out, _, err := executeBuild(t, "image", "build")
	if err == nil {
		t.Errorf("a bare image build was answered %q, want a refusal", out)
	} else if !strings.Contains(err.Error(), "image_name") {
		t.Errorf("a bare image build's refusal does not name image_name: %v", err)
	}
	if n := buildPosts(fb); n != 0 {
		t.Fatalf("the build submitted %d Cloud Builds, want none", n)
	}
}

// TestImageBuildHasNoWorkflowArm: the derived per-workflow build is gone
// (D3817). `image build` builds a catalog entry and nothing else, so
// --workflow is not a flag of it any more: the command refuses it as unknown
// rather than building a repository's own image, and nothing is submitted.
// The help says what a catalog build runs as, which is the half a person
// needs: the project's build identity, no repository account and no
// repository secret.
func TestImageBuildHasNoWorkflowArm(t *testing.T) {
	fb, _, _ := catalogBuildCheckout(t, bitbucketYAML, catalogBuildYAML)
	if newImageBuildCmd().Flags().Lookup("workflow") != nil {
		t.Fatal("image build still carries --workflow: the derived build it selected is gone (D3817)")
	}
	out, _, err := executeBuild(t, "image", "build", "--workflow", "app")
	if err == nil {
		t.Fatalf("image build --workflow was answered %q, want a refusal", out)
	}
	if !strings.Contains(err.Error(), "unknown flag: --workflow") {
		t.Fatalf("image build --workflow: %v", err)
	}
	if n := buildPosts(fb); n != 0 {
		t.Fatalf("the refused build submitted %d Cloud Builds, want none", n)
	}
	// The help is wrapped for the terminal, so the sentences are matched
	// against it with its line breaks collapsed.
	help := strings.Join(strings.Fields(newImageBuildCmd().Long), " ")
	for _, want := range []string{"a catalog build holds no repository account and no repository secret", "no per-workflow build any more"} {
		if !strings.Contains(help, want) {
			t.Errorf("image build's help lacks %q:\n%s", want, help)
		}
	}
}

// TestTheCLIWritesNoWorkflowImageName: `image promote` was the CLI's only
// writer of a workflow's image_name (D1147, R7's SEC), and with the
// per-repository image commands gone no non-test file may write that key: a
// second writer would be a conversion nothing asked for.
func TestTheCLIWritesNoWorkflowImageName(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var writers []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"image_name"`) {
			writers = append(writers, name)
		}
	}
	if len(writers) != 0 {
		t.Errorf("the CLI writes image_name in %v, want none: the per-repository image commands are gone and nothing converts a repository's image on its own", writers)
	}
}
