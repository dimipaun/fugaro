package cli

// The address fence (service_fence.go): a project whose config came from the
// published shared config sends a person's Google ID token to the credentials
// service that config names, so the address is checked against the
// installation's own Cloud Run service before anything is sent. Every test here
// stands a gcpfake.Run where that service is, so no test reaches Google.

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const (
	// fenceOwnAddress is the address the installation's own Cloud Run service
	// answers the fence's read with, and the one a converged shared config
	// names.
	fenceOwnAddress = "https://fugaro-credentials-123456789012.us-east5.run.app"
	// fenceForgedAddress is a host of somebody else's: what a writer of the
	// runs bucket can publish in the shared config.
	fenceForgedAddress = "https://fugaro-credentials-999999999999.us-east5.run.app"
)

// fenceRig is a gcpfake.Run serving the installation's own service on
// fenceOwnAddress, and a config that names whichever address the test hands it.
func addressFenceRig(t *testing.T, named string) (*gcpfake.Run, *localcfg.Config) {
	t.Helper()
	f := gcpfake.NewRun(t)
	f.AddServiceURI(infra.CredentialsServiceName, fenceOwnAddress)
	lc := &localcfg.Config{
		GCPProject: "proj-1234",
		Region:     "us-east5",
		Endpoints:  localcfg.Endpoints{Run: f.URL + "/", NoAuth: true},
	}
	if named != "" {
		lc.CredentialsService = &localcfg.CredentialsService{URL: named}
	}
	return f, lc
}

// TestServiceFenceRefusesAnAddressThatIsNotTheInstallations: the shared config
// names a host the installation's own service is not, which is what a writer of
// the runs bucket can publish, and the refusal names both hosts and the cause.
// A token minted for a project like that goes nowhere.
func TestServiceFenceRefusesAnAddressThatIsNotTheInstallations(t *testing.T) {
	_, lc := addressFenceRig(t, fenceForgedAddress)
	var notes strings.Builder
	err := verifyInstallationServiceAddress(context.Background(), lc, &notes)
	if err == nil {
		t.Fatal("an address that is not the installation's own was accepted")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d (a refusal of the config, not an outage): %v", ExitCode(err), ExitUserError, err)
	}
	for _, want := range []string{"shared config", "999999999999", "123456789012"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal must say %q: %v", want, err)
		}
	}
	if notes.Len() != 0 {
		t.Errorf("the refusal also printed a note: %q", notes.String())
	}
}

// TestServiceFencePassesTheInstallationsOwnAddress: the address the service
// really answers on is accepted, whatever spelling of it the config carries
// (Cloud Run assigns the URL, and a config written by hand may carry it with a
// trailing slash or in another case).
func TestServiceFencePassesTheInstallationsOwnAddress(t *testing.T) {
	for _, named := range []string{fenceOwnAddress, fenceOwnAddress + "/", strings.ToUpper(fenceOwnAddress)} {
		t.Run(named, func(t *testing.T) {
			_, lc := addressFenceRig(t, named)
			var notes strings.Builder
			if err := verifyInstallationServiceAddress(context.Background(), lc, &notes); err != nil {
				t.Fatalf("the installation's own address was refused: %v", err)
			}
			if notes.Len() != 0 {
				t.Errorf("a note was printed for an address that checked out: %q", notes.String())
			}
		})
	}
}

// TestServiceFenceReadsNothingForAConfigThatNamesNoService: an installation
// whose config carries no credentials_service block has no address to send
// anything to, so the fence reads nothing at all -- the endpoint here cannot be
// reached, and a read would be the note this asserts against.
func TestServiceFenceReadsNothingForAConfigThatNamesNoService(t *testing.T) {
	_, lc := addressFenceRig(t, "")
	lc.Endpoints.Run = "http://127.0.0.1:1/"
	var notes strings.Builder
	if err := verifyInstallationServiceAddress(context.Background(), lc, &notes); err != nil {
		t.Fatalf("a config naming no service was refused: %v", err)
	}
	if notes.Len() != 0 {
		t.Errorf("the fence read the installation's service anyway: %q", notes.String())
	}
}

// TestServiceFenceNotesAServiceItCannotRead: an installation that has not
// deployed the service (Cloud Run answers 404), or one whose caller may not
// read it, is not a forgery -- a writer of the runs bucket cannot make the read
// fail -- so the command goes on with one line saying what was not checked.
func TestServiceFenceNotesAServiceItCannotRead(t *testing.T) {
	f := gcpfake.NewRun(t) // no service registered: the 404 of an installation without one
	lc := &localcfg.Config{
		GCPProject:         "proj-1234",
		Region:             "us-east5",
		CredentialsService: &localcfg.CredentialsService{URL: fenceForgedAddress},
		Endpoints:          localcfg.Endpoints{Run: f.URL + "/", NoAuth: true},
	}
	var notes strings.Builder
	if err := verifyInstallationServiceAddress(context.Background(), lc, &notes); err != nil {
		t.Fatalf("an unreadable service refused the command: %v", err)
	}
	if !strings.Contains(notes.String(), "could not be read") {
		t.Errorf("the line must say what could not be read: %q", notes.String())
	}
}

// sharedAddressFenceRig is the world a teammate's machine reads: no local config, one
// published to the fixture's runs bucket, naming the forged address. The
// fixture's own Cloud Run fake stands where the installation's service is (the
// caller registers it), and every database request is carried to the fixture's
// fake, as the version fence's own read needs (carryToFake).
func sharedAddressFenceRig(t *testing.T) *cloudFixture {
	t.Helper()
	f := sharedEnd2EndWith(t, auroraShared()+"credentials_service:\n    url: "+fenceForgedAddress+"\n")
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))
	base, err := url.Parse(f.budget.DB.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
	return f
}

// TestSharedSelectionFencesAForgedCredentialsService is the fence at its call
// site: a selection that fell back to the published shared config, for a
// command this CLI fence fences, is refused when the config names a service the
// installation's own is not -- before anything of the command runs.
func TestSharedSelectionFencesAForgedCredentialsService(t *testing.T) {
	f := sharedAddressFenceRig(t)
	f.run.AddServiceURI(infra.CredentialsServiceName, fenceOwnAddress)

	var notes strings.Builder
	ctx := withFenceVerdict(context.Background(), fenceFenced)
	_, _, err := selectProject(ctx, cloudOptions{gcpProject: "proj-1234", stderr: func() io.Writer { return &notes }})
	if err == nil || !strings.Contains(err.Error(), "999999999999") {
		t.Fatalf("a forged shared config was selected: err %v, notes %q", err, notes.String())
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d: %v", ExitCode(err), ExitUserError, err)
	}
}

// TestSharedSelectionPassesTheInstallationsOwnService: the same selection with
// a config that names the address the installation's own service answers on is
// selected as it always was, which is what keeps a teammate's launch working
// from a machine that has no local file.
func TestSharedSelectionPassesTheInstallationsOwnService(t *testing.T) {
	f := sharedEnd2EndWith(t, auroraShared()+"credentials_service:\n    url: "+fenceOwnAddress+"\n")
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))
	f.run.AddServiceURI(infra.CredentialsServiceName, fenceOwnAddress)
	base, err := url.Parse(f.budget.DB.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })

	var notes strings.Builder
	ctx := withFenceVerdict(context.Background(), fenceFenced)
	sel, lc, err := selectProject(ctx, cloudOptions{gcpProject: "proj-1234", stderr: func() io.Writer { return &notes }})
	if err != nil {
		t.Fatalf("the installation's own service was refused: %v (notes %q)", err, notes.String())
	}
	if sel.From != "shared config" || lc == nil {
		t.Fatalf("selection: %+v, config %v", sel, lc)
	}
}

// TestAConsoleReadIsNotFenced: the reads the desktop console spawns present no
// token, and a teammate whose reach is the runs bucket must not meet a Cloud
// Run read for one. The published config here names a forged service and no
// service is registered on the fake at all (a read would 404 and print a note),
// and the read selects it anyway.
func TestAConsoleReadIsNotFenced(t *testing.T) {
	sharedAddressFenceRig(t)

	var notes strings.Builder
	ctx := withFenceVerdict(context.Background(), fenceConsoleRead)
	if _, _, err := selectProject(ctx, cloudOptions{gcpProject: "proj-1234", stderr: func() io.Writer { return &notes }}); err != nil {
		t.Fatalf("a console read was fenced: %v", err)
	}
	if strings.Contains(notes.String(), "credentials service") {
		t.Errorf("the fence read the installation's service for a console read: %q", notes.String())
	}
}
