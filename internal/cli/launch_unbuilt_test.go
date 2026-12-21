package cli

//fugaro:labels launch

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const unbuiltLine = "no image built yet: run fugaro image build node, then fugaro update; nothing started"

// unbuiltWorld is a project whose marked default entry `node` is built from a
// source and has no build record, with the job of entry deployed.
func unbuiltWorld(t *testing.T, deployed string) *projectJobFixture {
	t.Helper()
	f := newUnmappedProjectJobFixtureEntry(t, `"github/acme/app"`, deployed)
	f.appendConfig(t, unmappedMarkedDefaultCatalogYAML)
	projectJobCheckout(t)
	return f
}

func wantLine(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if strings.Contains(err.Error(), "run `fugaro update` in its checkout") || strings.Contains(err.Error(), "profile job is not deployed") {
		t.Fatalf("err = %v, the old line is still there", err)
	}
}

func TestLaunchMissingJobOnAnUnbuiltEntryNamesTheBuild(t *testing.T) {
	f := unbuiltWorld(t, config.DefaultCatalogEntry)
	const id = "20261221-090000-aaaa"
	err := unmappedLaunch(t, id)
	wantLine(t, err, unbuiltLine)
	if ExitCode(err) != ExitUserError || len(err.Error()) > 140 {
		t.Fatalf("exit %d, %d chars: %v", ExitCode(err), len(err.Error()), err)
	}
	if c, cerr := launchClaimOf(t, f.cloudFixture, id); !errors.Is(cerr, runstore.ErrNotFound) {
		t.Fatalf("a refused launch took the claim (%v): %+v", cerr, c)
	}
}

func TestLaunchNotDeployedOnAnUnbuiltEntryNamesTheBuild(t *testing.T) {
	f := unbuiltWorld(t, "node")
	f.route.launch = func(identitywire.LaunchRequest) (int, []byte) { return routeRefusal(identitywire.LaunchNotDeployed) }
	err := unmappedLaunch(t, "20261221-090001-aaaa")
	wantLine(t, err, unbuiltLine)
	if len(err.Error()) > 140 || len(f.run.RunRequests()) != 0 {
		t.Fatalf("%d chars, %d runs: %v", len(err.Error()), len(f.run.RunRequests()), err)
	}
}

func TestLaunchNotFoundOnAnUnbuiltEntryNamesTheBuild(t *testing.T) {
	f := unbuiltWorld(t, "node")
	f.route.probe = func(identitywire.LaunchRequest) (int, []byte) { return routeAbsent() }
	job := gcp.ProfileJobName("standard", "node")
	launchHooks.beforeClaim = func() { f.run.RemoveJob(job) }
	t.Cleanup(func() { launchHooks.beforeClaim = nil })
	err := unmappedLaunch(t, "20261221-090002-aaaa")
	wantLine(t, err, unbuiltLine[:strings.Index(unbuiltLine, "; nothing")])
	if !strings.Contains(err.Error(), "fugaro run --retry") {
		t.Fatalf("err = %v, want the retry wrapper kept", err)
	}
}

func TestLaunchNotDeployedOnABuiltEntryKeepsItsLine(t *testing.T) {
	f := unbuiltWorld(t, "node")
	writeCatalogRecord(t, f.cloudFixture, appSlug, "node", "sha256:"+strings.Repeat("d", 64))
	f.route.launch = func(identitywire.LaunchRequest) (int, []byte) { return routeRefusal(identitywire.LaunchNotDeployed) }
	err := unmappedLaunch(t, "20261221-090003-aaaa")
	reason, _ := identitywire.LaunchReason(identitywire.LaunchNotDeployed)
	if err == nil || err.Error() != identitywire.LaunchRefusalMessage(reason) {
		t.Fatalf("err = %v, want the fixed line", err)
	}
}

func TestLaunchNamesTheImageEntryNotTheJobEntry(t *testing.T) {
	f := unbuiltWorld(t, "node")
	publishPolicy(t, f.launchBudgetFixture, unmappedRepoImagesPolicy(`"github/acme/app"`, "github/acme/app", "base"))
	// base's job runs the marked default's image, which is node's.
	writeCatalogRecord(t, f.cloudFixture, appSlug, "base", "sha256:"+strings.Repeat("d", 64))
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	env := &cloudEnv{lc: lc}
	got := env.unbuiltImageFix(t.Context(), &launchProjectJob{Name: gcp.ProfileJobName("standard", "base"), ProfileJob: true, Entry: "base"})
	if !strings.Contains(got, "no image built yet: run fugaro image build node") {
		t.Fatalf("fix = %q, want node (the image), not base (the job)", got)
	}
}

func TestLaunchNotDeployedKeepsItsLineWhenTheReadFails(t *testing.T) {
	f := unbuiltWorld(t, "node")
	prev := openRecordBucket
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) { return nil, errors.New("denied") }
	t.Cleanup(func() { openRecordBucket = prev })
	f.route.launch = func(identitywire.LaunchRequest) (int, []byte) { return routeRefusal(identitywire.LaunchNotDeployed) }
	err := unmappedLaunch(t, "20261221-090004-aaaa")
	reason, _ := identitywire.LaunchReason(identitywire.LaunchNotDeployed)
	if err == nil || err.Error() != identitywire.LaunchRefusalMessage(reason) {
		t.Fatalf("err = %v, want the fixed line", err)
	}
}

func TestLaunchLineOfALongEntryStaysUnder140(t *testing.T) {
	f := newUnmappedProjectJobFixtureEntry(t, `"github/acme/app"`, "node")
	long := strings.Repeat("a", 40)
	f.appendConfig(t, "image_catalog:\n  entries:\n    - name: "+long+"\n      source: { kind: inline, inline: \"ARG FUGARO_BASE\\nFROM ${FUGARO_BASE}\\n\" }\n      default: true\n")
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	fix := (&cloudEnv{lc: lc}).unbuiltImageFix(t.Context(), &launchProjectJob{Name: gcp.ProfileJobName("standard", long), ProfileJob: true, Entry: long})
	if !strings.Contains(fix, long) || len(fix+"; nothing started") > 140 {
		t.Fatalf("fix = %q (%d with the suffix)", fix, len(fix+"; nothing started"))
	}
}

func TestLaunchThatSucceedsReadsNoRecord(t *testing.T) {
	f := unbuiltWorld(t, "node")
	_ = f
	prev := openRecordBucket
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) {
		t.Error("a launch that succeeded opened the record bucket")
		return nil, errors.New("unexpected")
	}
	t.Cleanup(func() { openRecordBucket = prev })
	if err := unmappedLaunch(t, "20261221-090005-aaaa"); err != nil {
		t.Fatal(err)
	}
}
