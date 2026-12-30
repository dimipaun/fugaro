package cli

//fugaro:labels service

// The address fence (service_fence.go): a project whose config came from the
// published shared config sends a person's Google ID token to the credentials
// service that config names, so the address is checked against the
// installation's own Cloud Run service before anything is sent. Every test here
// stands a gcpfake.Run where that service is, so no test reaches Google.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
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

// TestServiceFenceRefusesAServiceTheRegionDoesNotHave is the region a bucket
// writer sets: the read's own input is the region and the region comes from the
// shared config, so naming one this installation has no service in earns Cloud
// Run's 404 -- which is a fact about the config, not an outage, and must refuse
// rather than leave the address the config names unverified (there is nothing
// to compare against, and the address is the writer's).
func TestServiceFenceRefusesAServiceTheRegionDoesNotHave(t *testing.T) {
	f := gcpfake.NewRun(t) // no service registered: Cloud Run's 404
	lc := &localcfg.Config{
		GCPProject:         "proj-1234",
		Region:             "us-east5",
		CredentialsService: &localcfg.CredentialsService{URL: fenceForgedAddress},
		Endpoints:          localcfg.Endpoints{Run: f.URL + "/", NoAuth: true},
	}
	var notes strings.Builder
	err := verifyInstallationServiceAddress(context.Background(), lc, &notes)
	if err == nil {
		t.Fatalf("a region holding no such service let the address through (notes %q)", notes.String())
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d: %v", ExitCode(err), ExitUserError, err)
	}
	for _, want := range []string{"shared config", "999999999999", "us-east5"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal must say %q: %v", want, err)
		}
	}
}

// TestServiceFenceRefusesALocationCloudRunRejects: the same writer's lever with
// a region that is not a location at all, which Cloud Run answers 400 to rather
// than 404. Either way the answer is about the name the read asked, so it
// refuses.
func TestServiceFenceRefusesALocationCloudRunRejects(t *testing.T) {
	lc := &localcfg.Config{
		GCPProject:         "proj-1234",
		Region:             "../elsewhere",
		CredentialsService: &localcfg.CredentialsService{URL: fenceForgedAddress},
	}
	srv := fenceAPIServer(t, http.StatusBadRequest, "Invalid location.")
	lc.Endpoints = localcfg.Endpoints{Run: srv, NoAuth: true}

	var notes strings.Builder
	err := verifyInstallationServiceAddress(context.Background(), lc, &notes)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a rejected location answered %v (exit %d, notes %q), want a refusal", err, ExitCode(err), notes.String())
	}
	if !strings.Contains(err.Error(), "shared config") {
		t.Errorf("the refusal does not name the config it read the region out of: %v", err)
	}
}

// TestServiceFenceNotesAServiceItCannotRead: a read that cannot be answered at
// all -- a permission the caller lacks, a transport the network dropped -- is
// not a forgery, because a writer of the runs bucket can cause neither, so the
// command goes on with one line saying what was not checked.
func TestServiceFenceNotesAServiceItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		run    func(t *testing.T) string
		region string
	}{
		{"the network drops it", func(*testing.T) string { return "http://127.0.0.1:1/" }, "us-east5"},
		{"the caller may not read it", func(t *testing.T) string {
			return fenceAPIServer(t, http.StatusForbidden, "Permission denied.")
		}, "us-east5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, lc := addressFenceRig(t, fenceForgedAddress)
			lc.Region = tc.region
			lc.Endpoints.Run = tc.run(t)
			var notes strings.Builder
			if err := verifyInstallationServiceAddress(context.Background(), lc, &notes); err != nil {
				t.Fatalf("an unanswerable read refused the command: %v", err)
			}
			if !strings.Contains(notes.String(), "could not be read") {
				t.Errorf("the line must say what could not be read: %q", notes.String())
			}
		})
	}
}

// fenceAPIServer stands a Cloud Run endpoint answering one status with one
// error message, for the answers the gcpfake's own arms do not serve.
func fenceAPIServer(t *testing.T, status int, message string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"error":{"code":%d,"message":%q}}`, status, message)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/"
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

// TestAConsoleReadIsNotFenced: selecting a project for a read the desktop
// console spawns sends no token, and a teammate whose reach is the runs bucket
// must not meet a Cloud Run read for it. The published config here names a forged service in a
// region the fixture's project holds none in, so a fence that ran would refuse
// -- and the read selects it anyway.
func TestAConsoleReadIsNotFenced(t *testing.T) {
	sharedAddressFenceRig(t)

	var notes strings.Builder
	ctx := withFenceVerdict(context.Background(), fenceConsoleRead)
	if _, _, err := selectProject(ctx, cloudOptions{gcpProject: "proj-1234", stderr: func() io.Writer { return &notes }}); err != nil {
		t.Fatalf("a console read was fenced: %v", err)
	}
	// The selection's own line ("using the shared config published to …") is
	// expected here; every one of the fence's own messages names the
	// credentials service, so that is what its silence is read as.
	if strings.Contains(notes.String(), "credentials service") {
		t.Errorf("the fence read the installation's service for a console read: %q", notes.String())
	}
}

// TestUpdateReadsOutlastABriefGoogleError: each one-off read an update makes
// is answered 503 once and then as usual, and a refusal is asked only once.
func TestUpdateReadsOutlastABriefGoogleError(t *testing.T) {
	const service = "/services/" + infra.CredentialsServiceName
	for name, read := range map[string]func(lc *localcfg.Config) error{
		"the credentials service's address": func(lc *localcfg.Config) error {
			_, err := installationCredentialsServiceURI(t.Context(), lc)
			return err
		},
		"the serving images": func(lc *localcfg.Config) error {
			if images, _, why := servingImages(t.Context(), lc, infra.CredentialsServiceName); why != "" || len(images) != 1 {
				return fmt.Errorf("%v: %s", images, why)
			}
			return nil
		},
		"the published project config": func(lc *localcfg.Config) error {
			svc, err := agentViewStorage(t.Context(), lc)
			if err != nil {
				return err
			}
			_, err = svc.Objects.Get("b", "o").Context(t.Context()).Do()
			return err
		},
	} {
		for status, want := range map[int]int{http.StatusServiceUnavailable: 2, http.StatusForbidden: 1} {
			t.Run(fmt.Sprintf("%s, %d", name, status), func(t *testing.T) {
				seen := map[string]int{}
				first := ""
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if first == "" {
						first = r.URL.Path
					}
					if seen[r.URL.Path]++; r.URL.Path == first && seen[first] == 1 {
						w.WriteHeader(status)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if strings.HasSuffix(r.URL.Path, service) {
						fmt.Fprint(w, `{"uri":"https://own.example","latestReadyRevision":"r1","traffic":[{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST","percent":100}]}`)
						return
					}
					fmt.Fprint(w, `{"containers":[{"image":"example/image:v1"}]}`)
				}))
				defer srv.Close()
				err := read(&localcfg.Config{GCPProject: "proj-1234", Region: "us-east5",
					Endpoints: localcfg.Endpoints{Run: srv.URL + "/", Storage: srv.URL + "/", NoAuth: true}})
				if (err == nil) != (want == 2) || seen[first] != want {
					t.Errorf("err = %v after %d requests, want %d", err, seen[first], want)
				}
			})
		}
	}
}

// tokensSent records the address every token of a launch is minted for or sent
// to, and answers each ask.
func tokensSent(t *testing.T) *[]string {
	t.Helper()
	var sent []string
	mint := func(_ context.Context, service string) (personMint, error) {
		sent = append(sent, service)
		return personMint{Token: ticketIdentity}, nil
	}
	prevLaunch, prevSlip, prevPerson, prevRead, prevRoute := launchIdentity, slipIdentity, personIDToken, serviceReadIdentity, launchRouteCall
	t.Cleanup(func() {
		launchIdentity, slipIdentity, personIDToken, serviceReadIdentity, launchRouteCall = prevLaunch, prevSlip, prevPerson, prevRead, prevRoute
	})
	launchIdentity, slipIdentity, personIDToken = mint, mint, mint
	serviceReadIdentity = func(ctx context.Context, service, _ string) (personMint, error) { return mint(ctx, service) }
	launchRouteCall = func(ctx context.Context, i *launchIssuer, req identitywire.LaunchRequest, timeout time.Duration) (int, []byte, error) {
		sent = append(sent, i.service)
		return prevRoute(ctx, i, req, timeout)
	}
	return &sent
}

// publishedNaming makes env's config the published one, over an installation
// whose own service is credentialsServiceURL. What it returns republishes the
// config with another address, "" for none.
func publishedNaming(t *testing.T, f *cloudFixture, env *cloudEnv) func(address string) {
	t.Helper()
	f.run.AddServiceURI(infra.CredentialsServiceName, credentialsServiceURL)
	env.lc.MarkPublished()
	start, address := *env.lc, credentialsServiceURL
	prev := sharedFetch
	t.Cleanup(func() { sharedFetch = prev })
	sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
		lc := start
		lc.CredentialsService = nil
		if address != "" {
			lc.CredentialsService = &localcfg.CredentialsService{URL: address}
		}
		return &lc, "", nil
	}
	return func(a string) { address = a }
}

func wantForeignRefused(t *testing.T, what string, err error, sent []string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "999999999999") {
		t.Errorf("%s over a foreign address answered %v, want it refused by name", what, err)
	}
	if len(sent) != 0 {
		t.Errorf("%s over a foreign address sent a token to %v", what, sent)
	}
}

// A mailbox handoff reads the config again, and its address with it.
func TestMailboxHandoffSendsAForeignServiceNothing(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	publish := publishedNaming(t, f, env)
	sent := tokensSent(t)
	handed, _, _ := mailboxFrontAgentBrief(frontAgentGoAnswer("# Task: docs refactor\nMove the guide.", "acme/app", string(rigor.Default), "act-1e5b9c4470da8327", mailboxNowMs()))
	c := &mailboxConsumer{lc: env.lc, env: env}
	publish(fenceForgedAddress)
	_, err := launchBriefFromMailbox(t.Context(), c, handed)
	wantForeignRefused(t, "the handoff", err, *sent)
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions, want none", n)
	}
	publish(credentialsServiceURL)
	if _, err := launchBriefFromMailbox(t.Context(), c, handed); err != nil || len(*sent) == 0 {
		t.Errorf("the handoff over the own address answered %v and sent %v, want a launch", err, *sent)
	}
}

// Every launch of the daemon is held over a foreign address, read once a cycle,
// and starts once the address is right.
func TestDaemonLaunchSendsAForeignServiceNothing(t *testing.T) {
	f, l, req := followUpFixture(t)
	publish := publishedNaming(t, f.cloudFixture, l.base.env)
	fetch, reads := sharedFetch, 0
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		reads++
		return fetch(ctx, getenv, now, name, gcp)
	}
	sent := tokensSent(t)
	ctx := t.Context()
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "Start", Repo: "acme/app", Brief: "Start."}
	const runID = "20261109-101500-abcd"
	launch := func() error { _, err := l.base.Launch(ctx, spec, runID); return err }
	publish(fenceForgedAddress)
	for _, tc := range []struct {
		name   string
		launch func() error
	}{
		{"the check", func() error { return l.base.CheckLaunch(ctx, spec) }},
		{"the launch", launch},
		{"the follow-up", func() error { return l.LaunchFollowUp(ctx, req) }},
	} {
		err := tc.launch()
		wantForeignRefused(t, tc.name, err, *sent)
		if held := new(orchestrator.LaunchHeld); !errors.As(err, &held) || !held.CycleGoesOn || errors.Is(err, orchestrator.ErrFollowUpBusy) {
			t.Errorf("%s answered %v, want it held", tc.name, err)
		}
	}
	if reads != 1 {
		t.Errorf("the refused config was read %d times in one cycle, want once", reads)
	}
	_, err := (&orchestratorPauseLauncher{env: l.base.env, warn: io.Discard, now: time.Now}).resume(ctx, orchestrator.ResumeRequest{Slug: appSlug, Run: req.RunID})
	wantForeignRefused(t, "the resume", err, *sent)
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions, want none", n)
	}
	publish(credentialsServiceURL)
	l.base.newCycle()
	if err := launch(); err != nil || len(*sent) == 0 {
		t.Errorf("the launch over the own address answered %v and sent %v, want a launch", err, *sent)
	}
}

// Each read is checked by itself: an address changed twice, dropped or added.
func TestARereadConfigsAddressIsCheckedEachTime(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	publish := publishedNaming(t, f, env)
	for _, start := range []string{credentialsServiceURL, ""} {
		if start == "" {
			lc := *env.lc
			lc.CredentialsService, env.lc = nil, &lc
		}
		for _, address := range []string{credentialsServiceURL, fenceForgedAddress, credentialsServiceURL, "https://fugaro-credentials-888888888888.us-east5.run.app", ""} {
			publish(address)
			lc, err := env.readConfig(t.Context())
			if own := address == credentialsServiceURL || address == ""; own != (err == nil) {
				t.Errorf("from %q to %q: %v", start, address, err)
			} else if own && configuredCredentialsServiceURL(lc) != address {
				t.Errorf("from %q to %q: read %q", start, address, configuredCredentialsServiceURL(lc))
			}
		}
	}
	fetch := sharedFetch
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		lc, note, err := fetch(ctx, getenv, now, name, gcp)
		b := *lc.Budget
		b.RTDBURL = "https://other-default-rtdb.firebaseio.com"
		lc.Budget = &b
		return lc, note, err
	}
	if _, err := env.readConfig(t.Context()); err == nil || !strings.Contains(err.Error(), "another installation") {
		t.Errorf("another database: %v, want it refused", err)
	}
}

// The daemon is exempt from the fence, so it checks the address itself before
// it takes its lease.
func TestDaemonStartsOnNoForeignService(t *testing.T) {
	f, _ := teammateRig(t, fenceForgedAddress, false)
	sent := tokensSent(t)
	out, _, err := execute(t, "orchestrator", "run", "--once")
	wantForeignRefused(t, "the daemon", err, *sent)
	if strings.Contains(out, "driving it as") || len(f.run.Executions()) != 0 {
		t.Errorf("the daemon drove the id: %q, %d executions", out, len(f.run.Executions()))
	}
}

// Without --once a refused address holds the daemon, which goes on by itself
// once the published config is right.
func TestDaemonGoesOnOnceTheAddressIsRight(t *testing.T) {
	teammateRig(t, fenceForgedAddress, false)
	fetch, reads := sharedFetch, 0
	t.Cleanup(func() { sharedFetch = fetch })
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		lc, note, err := fetch(ctx, getenv, now, name, gcp)
		if reads++; err == nil && reads > 3 {
			lc.CredentialsService.URL = fenceOwnAddress
		}
		return lc, note, err
	}
	var warned strings.Builder
	o := &orchestratorRunOptions{interval: time.Millisecond}
	o.stderr = func() io.Writer { return &warned }
	lc, db, err := openDaemonBudget(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if reads != 4 || lc.CredentialsService.URL != fenceOwnAddress {
		t.Errorf("went on after %d reads with %q, want the fourth and the own address", reads, lc.CredentialsService.URL)
	}
	if n := strings.Count(warned.String(), "nothing is started until the config is right"); n != 1 || !strings.Contains(warned.String(), "999999999999") {
		t.Errorf("said %d times, want once with the cause: %s", n, warned.String())
	}
	reads = 0
	ctx, cancel := context.WithCancel(t.Context())
	o.interval = time.Hour
	time.AfterFunc(50*time.Millisecond, cancel)
	if lc, _, err := openDaemonBudget(ctx, o); lc != nil || err != nil && ctx.Err() == nil {
		t.Errorf("a daemon stopped while it holds answered %v, %v", lc, err)
	}
}
