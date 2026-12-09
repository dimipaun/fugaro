package cli

import (
	"bytes"
	"context"
	"encoding/json"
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

// TestImageBuildCountsWhatAWatchedBuildSpent: the other direction of the settle
// TestCatalogBuildCountsTheWholeReservationWhenTheWatchIsLost is, and the one
// the caps depend on. Cloud Build reports a finished build's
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
	fb, _, f := catalogBuildWorld(t)
	slug := mustSlug("bitbucket", "acme/app")
	out, stderr, err := executeBuild(t, "image", "build", "tools", "--base", "b:1")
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
	fb, _, f := catalogBuildWorld(t)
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
	_, stderr, err := executeBuildCtx(t, ctx, "image", "build", "tools", "--base", "b:1")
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
	fb, _, f := catalogBuildWorld(t)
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

	_, stderr, err := executeBuild(t, "image", "build", "tools", "--base", "b:1")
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
	fb, _, _ := catalogBuildWorld(t)
	fb.NoResults = true
	out, _, err := executeBuild(t, "image", "build", "tools", "--base", "b:1")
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
// records to the runs bucket: the build account can't write anywhere else, so
// the gate would fail after a whole billable build. The catalog fixture's
// bucket_url already names another bucket.
func TestImageBuildRecordsToTheRunsBucket(t *testing.T) {
	fb, _, _ := catalogBuildWorld(t)
	_, stderr, err := executeBuild(t, "image", "build", "tools", "--base", "b:1")
	if err != nil {
		t.Fatalf("%v (%s)", err, stderr)
	}
	// The catalog arm's record step is handed the bucket as an environment
	// variable of its own step rather than as a substitution (gcp's catalog
	// request), so it is read there.
	if got := catalogBuildStepEnv(t, fb, "catalog-record", "BUCKET="); got != "gs://"+catalogBuildBucket {
		t.Fatalf("the record step's BUCKET is %q, want the runs bucket gs://%s", got, catalogBuildBucket)
	}
	if !strings.Contains(stderr, "gs://"+catalogBuildBucket) || !strings.Contains(stderr, "bucket_url") {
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
	catalogBuildWorld(t)
	out, _, err := executeBuild(t, "image", "build", "tools", "--base", "b:1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	reported(t, out, "tools")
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

	// A project that has published no catalog has nothing to build: the
	// command reads the published node, finds no entry, and refuses before it
	// submits anything (D3817).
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
