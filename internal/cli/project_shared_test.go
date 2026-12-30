package cli

//fugaro:labels project

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/diagnoseagent"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// auroraShared is validShared for project aurora in GCP project proj-1234.
func auroraShared() string {
	return strings.NewReplacer("belong", "aurora", "fugaro-aurora", "proj-1234", "fugaro-belong", "proj-1234").Replace(validShared())
}

// sharedEnd2End is a cloud fixture with no local config at all: the project's
// runs bucket (the fixture's, behind sharedBucketOpener) holds the marker and
// a published config. The shared config can't carry endpoints, so the
// fetched one is pointed at the fixture's fakes through the sharedFetch seam
// after it was fetched and validated for real.
func sharedEnd2End(t *testing.T) *cloudFixture {
	t.Helper()
	return sharedEnd2EndWith(t, auroraShared())
}

// sharedEnd2EndWith is sharedEnd2End with the published bytes the caller
// chose, so a test can hand the reader a file the converge would not write.
func sharedEnd2EndWith(t *testing.T, published string) *cloudFixture {
	t.Helper()
	f := newCloudFixture(t)
	if err := os.Remove(os.Getenv("FUGARO_CONFIG")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", "")
	runs := strings.TrimPrefix(f.bucket, "file://")
	if err := os.WriteFile(filepath.Join(runs, filepath.FromSlash(infra.SharedConfigObject)), []byte(published), 0o644); err != nil {
		t.Fatal(err)
	}
	oldOpen, oldFetch := sharedBucketOpener, sharedFetch
	sharedBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, f.bucket) }
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		c, note, err := fetchSharedConfig(ctx, getenv, now, name, gcp)
		if err == nil {
			c.Bucket = f.bucket
			c.Endpoints = localcfg.Endpoints{Run: f.run.URL + "/", Logging: f.logging.URL + "/", NoAuth: true}
		}
		return c, note, err
	}
	t.Cleanup(func() { sharedBucketOpener, sharedFetch = oldOpen, oldFetch })
	return f
}

// TestSharedConfigCannotSelectTheBatchBackend is the enable's shared half
// (plan 2026-10-19-compute-backend.md Task 10 step 4; the code review of the
// enable). Anyone who can write the runs bucket writes the published file,
// and what holds a `batch:` block to the installation's own provisioning --
// the job image's repository mode, the accounts the block's service_account
// must be one of, the ownership label on every secret it names -- is
// `fugaro doctor`'s, which no launch consults. So the file never selects a
// backend at all: Shared and MergeShared stop publishing the key, and the
// reader refuses it by name besides. Without that, whoever wrote the file
// would move every teammate with no local config onto VMs with an image, an
// account and secrets of their choosing -- the escalation step 4 forbids.
//
// The refusal is the first thing the reader does with the file, so this fails
// before the fixture's fakes are reached and no job is ever created.
func TestSharedConfigCannotSelectTheBatchBackend(t *testing.T) {
	f := sharedEnd2EndWith(t, auroraShared()+"backend: cloud-batch\n")
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))

	_, errOut, err := execute(t, "runs", "ls")
	if err == nil {
		t.Fatalf("a published backend: was obeyed:\n%s", errOut)
	}
	// The key's own refusal, not the net on the decoded values: the joined
	// list of forbidden keys carries "backend" either way, so only the
	// sentence pins which check answered.
	for _, want := range []string{"carries backend:, which is never published", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal must say %q: %v", want, err)
		}
	}
}

func TestLsWithNoLocalConfigUsesTheSharedOne(t *testing.T) {
	f := sharedEnd2End(t)
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))

	out, errOut, err := execute(t, "runs", "ls")
	if err != nil {
		t.Fatalf("ls: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "0 runs") {
		t.Errorf("out = %q", out)
	}
	if !strings.Contains(errOut, "project: aurora (GCP proj-1234)") || !strings.Contains(errOut, "no local config for aurora: using the shared config published to gs://fugaro-runs-proj-1234") {
		t.Errorf("the header must say where the config came from:\n%s", errOut)
	}
	if projects, _ := localcfg.Projects(os.Getenv); len(projects) != 0 {
		t.Errorf("a local config was written: %v", projects)
	}
	if !cacheExistsFor(t, "aurora") {
		t.Errorf("the fetched config was not cached")
	}
}

func cacheExistsFor(t *testing.T, name string) bool {
	t.Helper()
	_, ok := localcfg.LoadSharedCache(os.Getenv, name)
	return ok
}

func TestLsWithNoLocalConfigAndNoGCPProjectAsksForTheLine(t *testing.T) {
	f := sharedEnd2End(t)
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\n"))

	_, _, err := execute(t, "runs", "ls")
	if ExitCode(err) != ExitUserError || err == nil {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	for _, want := range []string{"add `gcp_project: <id>` next to `project:` in fugaro.yaml", "run fugaro project repos add <owner/name> in the checkout"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	// No value is ever suggested for the line.
	if strings.Contains(err.Error(), "proj-1234") {
		t.Errorf("the refusal hints at a GCP project: %v", err)
	}
}

func TestSharedSelectionFlagContradictingTheCheckoutIsRefused(t *testing.T) {
	f := sharedEnd2End(t)
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))

	_, _, err := execute(t, "runs", "ls", "--gcp-project", "other-proj")
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "contradicts this checkout's gcp_project proj-1234") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
}

func TestAnnounceRefusesAGCPProjectOverrideOfTheSharedConfig(t *testing.T) {
	lc, err := ParseShared([]byte(auroraShared()), SharedAnchor{Name: "aurora", GCPProject: "proj-1234", Bucket: "fugaro-runs-proj-1234"})
	if err != nil {
		t.Fatal(err)
	}
	var errOut strings.Builder
	o := cloudOptions{gcpProject: "other-proj", stderr: func() io.Writer { return &errOut }}
	err = announce(o, localcfg.Selection{Name: "aurora", From: "shared config"}, lc)
	if err == nil || !strings.Contains(err.Error(), "can't be pointed at another GCP project") {
		t.Fatalf("err = %v", err)
	}
	if lc.GCPProject != "proj-1234" {
		t.Fatalf("the override was applied: %s", lc.GCPProject)
	}
}

// Review focus: a command that would write the local config, running against a
// shared selection, refuses and creates nothing. The only writers are
// fugaro setup's; loadRepoConfig (update --repo) is the one that selects an
// existing config and writes it back.
func TestWritersRefuseAgainstASharedSelection(t *testing.T) {
	f := sharedEnd2End(t)
	dir := gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n")
	t.Chdir(dir)

	o := &initOptions{}
	o.cloud.sharedOK = true // not reachable from a flag: selectProject alone sets it
	_, path, _, err := loadRepoConfig(context.Background(), o, dir)
	if err == nil || !strings.Contains(err.Error(), "the shared one published by an operator, so it can't be changed here; run fugaro setup to create your own local config") {
		t.Fatalf("path %q, err %v", path, err)
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d", ExitCode(err))
	}
	if projects, _ := localcfg.Projects(os.Getenv); len(projects) != 0 {
		t.Fatalf("a local config appeared: %v", projects)
	}

	// The writer itself never writes to an empty path.
	r := &initRun{o: o, w: &strings.Builder{}}
	lc, _ := ParseShared([]byte(auroraShared()), SharedAnchor{Name: "aurora", GCPProject: "proj-1234", Bucket: "fugaro-runs-proj-1234"})
	if err := r.writeLocalConfig(lc, "", nil, true); err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("writeLocalConfig to an empty path: %v", err)
	}
}

func TestRefuseSharedWrite(t *testing.T) {
	if err := refuseSharedWrite(localcfg.Selection{Name: "aurora", From: "shared config"}); err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("shared: %v", err)
	}
	for _, from := range []string{"checkout", "--config", "only project config"} {
		if err := refuseSharedWrite(localcfg.Selection{Path: "/x", Name: "aurora", From: from}); err != nil {
			t.Errorf("%s: %v", from, err)
		}
	}
}

// fugaro setup keeps working on a machine whose only config is the shared
// one: it selects creating (no fetch, no shared hook) and gets its own path.
func TestInitSelectionNeverUsesTheSharedConfig(t *testing.T) {
	f := sharedEnd2End(t)
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))
	calls := 0
	old := sharedFetch
	sharedFetch = func(ctx context.Context, g func(string) string, n time.Time, name, gcp string) (*localcfg.Config, string, error) {
		calls++
		return old(ctx, g, n, name, gcp)
	}
	t.Cleanup(func() { sharedFetch = old })

	co, err := checkoutProject(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	sel, lc, err := selectNamed(cloudOptions{sharedOK: true}, co, true, "")
	if err != nil || lc != nil || sel.From == "shared config" || sel.Path == "" || calls != 0 {
		t.Fatalf("%+v %v %v calls=%d", sel, lc, err, calls)
	}
	o := &initOptions{}
	_, path, oldData, err := loadInitConfig(context.Background(), o)
	// No config to create from: init says what it still needs, never a path
	// into the shared config.
	if err == nil || path != "" || oldData != nil || !strings.Contains(err.Error(), "there is no project config for aurora yet: pass --gcp-project and --region to create one") {
		t.Fatalf("loadInitConfig: path %q, err %v", path, err)
	}
	if calls != 0 {
		t.Fatalf("init fetched the shared config")
	}
}

// A local config naming the same project always wins over the published one,
// silently, and the hook is not called by selection.
func TestLocalConfigWinsOverTheSharedOne(t *testing.T) {
	f := sharedEnd2End(t)
	writeProject(t, "aurora", "proj-1234")
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))
	calls := 0
	old := sharedFetch
	sharedFetch = func(ctx context.Context, g func(string) string, n time.Time, name, gcp string) (*localcfg.Config, string, error) {
		calls++
		return old(ctx, g, n, name, gcp)
	}
	t.Cleanup(func() { sharedFetch = old })

	var errOut strings.Builder
	sel, lc, err := selectProject(context.Background(), cloudOptions{stderr: func() io.Writer { return &errOut }})
	if err != nil || lc == nil || sel.From != "checkout" || sel.Path == "" || calls != 0 {
		t.Fatalf("%+v %v %v calls=%d", sel, lc, err, calls)
	}
	if strings.Contains(errOut.String(), "shared") {
		t.Fatalf("a local config won noisily: %s", errOut.String())
	}
}

// --config always wins: the checkout's gcp_project never
// contradicts the flag then (Override compares the flag with the selected
// config only).
func TestConfigFileIgnoresTheCheckoutsGCPProject(t *testing.T) {
	f := newCloudFixture(t)
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: other-proj\n"))
	cfg := os.Getenv("FUGARO_CONFIG")
	_, errOut, err := execute(t, "runs", "ls", "--config", cfg, "--gcp-project", "proj-1234")
	if err != nil {
		t.Fatalf("ls: %v\n%s", err, errOut)
	}
	if strings.Contains(errOut, "shared config") {
		t.Errorf("the shared config was used:\n%s", errOut)
	}
	// Override still compares the flag with the selected config.
	_, _, err = execute(t, "runs", "ls", "--config", cfg, "--gcp-project", "other-proj")
	if err == nil || !strings.Contains(err.Error(), "can't be pointed at another GCP project") {
		t.Fatalf("err = %v", err)
	}
}

// With no local config, --gcp-project alone (no line in the checkout) is
// the GCP project to look the shared config up in.
func TestSharedConfigFromTheFlagAlone(t *testing.T) {
	f := sharedEnd2End(t)
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\n"))
	_, errOut, err := execute(t, "runs", "ls", "--gcp-project", "proj-1234")
	if err != nil {
		t.Fatalf("ls: %v\n%s", err, errOut)
	}
	if !strings.Contains(errOut, "using the shared config") {
		t.Errorf("errOut = %s", errOut)
	}
}

// Outside a checkout --project names the project; the bucket's marker still
// has to name it: a marker of another project is refused.
func TestSharedSelectionPassesTheRequestedNameToTheMarkerCheck(t *testing.T) {
	f := sharedEnd2End(t)
	runs := strings.TrimPrefix(f.bucket, "file://")
	if err := os.WriteFile(filepath.Join(runs, filepath.FromSlash(infra.ProjectMarkerObject)), []byte(`{"version":1,"name":"borealis","gcp_project":"proj-1234"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	_, _, err := execute(t, "runs", "ls", "--project", "aurora", "--gcp-project", "proj-1234")
	if err == nil || !strings.Contains(err.Error(), "is project borealis, not aurora") {
		t.Fatalf("err = %v", err)
	}
	if cacheExistsFor(t, "aurora") {
		t.Errorf("a refused marker left a cache")
	}
}

// The offline commands never reach the bucket, with no local config and a
// checkout that names project and gcp_project: they behave as before.
func TestOfflineCommandsNeverFetchTheSharedConfig(t *testing.T) {
	dir := t.TempDir()
	isolateProjects(t, dir)
	oldOpen, oldFetch := sharedBucketOpener, sharedFetch
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		t.Fatal("an offline command opened the runs bucket")
		return nil, nil
	}
	sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
		t.Fatal("an offline command fetched the shared config")
		return nil, "", nil
	}
	t.Cleanup(func() { sharedBucketOpener, sharedFetch = oldOpen, oldFetch })
	t.Chdir(gitCheckout(t, filepath.Join(dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))

	if _, errOut, err := execute(t, "validate"); err != nil && ExitCode(err) != ExitUserError {
		t.Fatalf("validate: %v\n%s", err, errOut)
	}
	if out, _, err := execute(t, "config", "example"); err != nil || !strings.Contains(out, "project:") {
		t.Fatalf("config example: %v\n%s", err, out)
	}
	// budget prices selects through pricesConfig: nothing selectable is a note.
	out, errOut, err := execute(t, "budget", "prices")
	if err != nil || !strings.Contains(errOut, "no project config selected, so the built-in prices only") || !strings.Contains(errOut, "there is no project config for aurora") || out == "" {
		t.Fatalf("budget prices: %v\nstdout %q\nstderr %s", err, out, errOut)
	}
	if strings.Contains(errOut, "gcp_project: <id>") {
		t.Errorf("the offline refusal changed: %s", errOut)
	}
}

// TestTheGCPProjectEnvIsTheThirdResortForAContainerJob: the licence renewal
// job (K4.2) runs in a Cloud Run container — no checkout, no fugaro.yaml, no
// command line — so $FUGARO_GCP_PROJECT, which every job's environment carries
// (platformEnvFor), is the only thing that can name the GCP project whose runs
// bucket holds its installation's published config. Without it the job has
// nothing to fetch, and the review found the fallback with no test at all: no
// test set the variable, so a selectWith that dropped it would have gone on
// passing every other test of this package.
//
// The two resorts a person typed keep winning, which is the other half of the
// same claim and the reason the fallback is cmp.Or's last argument rather than
// its first: on a machine that has a --gcp-project, the environment must not
// move the read to another project.
//
// What is asserted is the fetch's own gcp argument, through the sharedFetch
// seam: the fixture's bucket opener ignores the project name, so a read of the
// wrong project would otherwise look exactly like the right one.
func TestTheGCPProjectEnvIsTheThirdResortForAContainerJob(t *testing.T) {
	sharedEnd2End(t)
	// The job's machine: a container, and the directory it starts in is not a
	// repository. The two names the platform sets are all it has.
	t.Chdir(t.TempDir())
	t.Setenv("FUGARO_PROJECT", "aurora")
	t.Setenv("FUGARO_GCP_PROJECT", "proj-1234")

	var fetched []string
	old := sharedFetch
	sharedFetch = func(ctx context.Context, g func(string) string, n time.Time, name, gcp string) (*localcfg.Config, string, error) {
		fetched = append(fetched, gcp)
		return old(ctx, g, n, name, gcp)
	}
	t.Cleanup(func() { sharedFetch = old })

	out, errOut, err := execute(t, "runs", "ls")
	if err != nil {
		t.Fatalf("a job with no checkout and no flag: %v\n%s", err, errOut)
	}
	if len(fetched) != 1 || fetched[0] != "proj-1234" {
		t.Fatalf("the shared config was fetched for %v, want [proj-1234]: the environment's GCP project is the third resort and the only one a container has", fetched)
	}
	if !strings.Contains(errOut, "project: aurora (GCP proj-1234)") || !strings.Contains(errOut, "using the shared config published to gs://fugaro-runs-proj-1234") {
		t.Errorf("the job must read its installation's published config and say so:\n%s", errOut)
	}
	if !strings.Contains(out, "0 runs") {
		t.Errorf("out = %q", out)
	}

	// The flag is read before the environment: an installation whose project is
	// named on the command line is not moved by a stale variable.
	t.Setenv("FUGARO_GCP_PROJECT", "other-proj")
	fetched = nil
	if _, errOut, err = execute(t, "runs", "ls", "--gcp-project", "proj-1234"); err != nil {
		t.Fatalf("ls --gcp-project with the environment naming another project: %v\n%s", err, errOut)
	}
	if len(fetched) != 1 || fetched[0] != "proj-1234" {
		t.Fatalf("--gcp-project did not win over $FUGARO_GCP_PROJECT: fetched %v", fetched)
	}
}

// Only a command that starts runs reads past a fresh cache.
func TestOnlyALaunchSelectsPastTheFreshCache(t *testing.T) {
	f := sharedEnd2End(t)
	dir := gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n")
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	t.Chdir(dir)
	fetch, id := sharedFetch, recentRunID(t, 0, "abcd")
	var past []bool
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		past = append(past, skipsFreshCache(ctx))
		return fetch(ctx, getenv, now, name, gcp)
	}
	for _, args := range [][]string{{"runs", "ls"}, {"run", "fix it"}, {"resume", id}, {"review", "--pr", "7"}, {"followups", id}, {"followups", id, "--launch"}} {
		past = nil
		_, _, _ = execute(t, args...)
		if want := args[0] != "runs" && (args[0] != "followups" || len(args) == 3); len(past) == 0 || past[0] != want {
			t.Errorf("fugaro %s selected with past-the-cache %v, want %v", args, past, want)
		}
	}
	past = nil
	_, _ = troubleshootPlanJob(t.Context(), diagnoseagent.Evidence{}, cloudOptions{})
	if len(past) == 0 || !past[0] {
		t.Errorf("a cloud diagnosis selected with past-the-cache %v, want true", past)
	}
}
