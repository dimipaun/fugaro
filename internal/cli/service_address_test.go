package cli

//fugaro:labels service

// A command that is not fenced sends the person's token only for some lookups,
// so the address a published config names is checked there (checkSharedAddress).
// Each test runs the command over a config published with a server of the test's
// own: once as the installation's own service, once as a foreign one.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// addressedService is the server a published config names. It counts the
// requests that carried the person's token.
type addressedService struct {
	*httptest.Server
	mu     sync.Mutex
	tokens int
}

func newAddressedService(t *testing.T) *addressedService {
	t.Helper()
	s := &addressedService{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Authorization"), gcloudTokenFixture) {
			s.mu.Lock()
			s.tokens++
			s.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == identitywire.LaunchPath:
			_ = json.NewEncoder(w).Encode(identitywire.LaunchResponse{Admitted: true})
		case r.URL.Path == creds.PersonProjectsPath:
			_, _ = io.WriteString(w, `{"repositories":[{"repository":"bitbucket/acme/app","key":"CORE","uuid":"{11111111-1111-1111-1111-111111111111}"}]}`)
		case strings.Contains(r.URL.Path, "/pullrequests/"):
			_, _ = io.WriteString(w, `{"id":7,"state":"MERGED","title":"t"}`)
		default:
			http.Error(w, "{}", http.StatusNotFound)
		}
	}))
	t.Cleanup(s.Close)
	trusting := http.DefaultTransport.(*http.Transport).Clone()
	trusting.TLSClientConfig = s.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	was := http.DefaultTransport
	http.DefaultTransport = trusting
	t.Cleanup(func() { http.DefaultTransport = was })
	// The mint is the real one, over a gcloud that answers a fixture.
	personADCDocumentStub(t, "")
	(&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: gcloudTokenFixture}).use(t)
	return s
}

func (s *addressedService) got() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens
}

// publishFixture turns the fixture's local config into the published one, naming
// service, and leaves this machine with none. own is whether run holds service
// as the installation's own. The working directory becomes a checkout of the
// project when checkout is set; else the one there gets the project's file.
func (s *addressedService) publishFixture(t *testing.T, path string, run *gcpfake.Run, own, checkout bool) {
	t.Helper()
	address := fenceOwnAddress
	if own {
		address = s.URL
	}
	run.AddServiceURI(infra.CredentialsServiceName, address)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", "")
	moved := filepath.Join(t.TempDir(), "published.yaml")
	if err := os.WriteFile(moved, data, 0o600); err != nil {
		t.Fatal(err)
	}
	was, bucket := sharedFetch, "file://"+t.TempDir()
	t.Cleanup(func() { sharedFetch = was })
	sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
		lc, err := localcfg.Load(moved)
		if err != nil {
			return nil, "", err
		}
		lc.CredentialsService = &localcfg.CredentialsService{URL: s.URL}
		lc.Endpoints.Run = run.URL + "/"
		if lc.Bucket == "" {
			lc.Bucket = bucket
		}
		return lc, "", nil
	}
	const project = "version: 1\nproject: aurora\ngcp_project: proj-1234\n"
	if checkout {
		t.Chdir(gitCheckout(t, filepath.Join(t.TempDir(), "app"), project))
		return
	}
	writeCheckoutFile(t, checkoutDir(t), "fugaro.yaml", project)
}

// wantTokens asserts what reached the service, and that a refusal is said once.
func (s *addressedService) wantTokens(t *testing.T, own bool, said string) {
	t.Helper()
	n := strings.Count(said, "someone may have edited it")
	switch {
	case own && (s.got() == 0 || n != 0):
		t.Errorf("the own service got %d tokens, and the refusal was said %d times: %s", s.got(), n, said)
	case !own && s.got() != 0:
		t.Errorf("a foreign address got %d tokens", s.got())
	case !own && n != 1:
		t.Errorf("the refusal was said %d times, want once: %s", n, said)
	}
}

func eachAddress(t *testing.T, test func(t *testing.T, own bool)) {
	t.Run("own", func(t *testing.T) { test(t, true) })
	t.Run("foreign", func(t *testing.T) { test(t, false) })
}

func TestDoctorSendsAForeignServiceNothing(t *testing.T) {
	eachAddress(t, func(t *testing.T, own bool) {
		s, r := newAddressedService(t), newDoctorRig(t)
		addLocalLines(t, r, "repos:\n  acme/app: { provider: github, base_branch: main, workflows: [web], github_app_id: \"123\" }\n")
		was := launchRouteCall
		launchRouteCall = postLaunchRoute
		t.Cleanup(func() { launchRouteCall = was })
		s.publishFixture(t, r.cfgPath, r.run, own, true)
		out, _, err := execute(t, "doctor", "--json", "--check-github-app")
		var doc doctorOutput
		if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
			t.Fatalf("%v: %s", jerr, out)
		}
		c, ok := doctorCheckByID(doc.Checks, "launch-route")
		if !ok || c.OK != own || !own && (err == nil || c.Severity == "warning" || c.Severity == "info") {
			t.Errorf("launch-route = %+v (%v), doctor answered %v", c, ok, err)
		}
		if app, ok := doctorCheckByID(doc.Checks, "github-app:acme/app"); !ok || app.OK || !own && !strings.Contains(app.Problem, "may have edited it") {
			t.Errorf("github-app = %+v (%v)", app, ok)
		}
		if len(doc.Checks) < 5 {
			t.Errorf("doctor stopped after %d checks", len(doc.Checks))
		}
		s.wantTokens(t, own, c.Problem)
	})
}

// watch looks no pull request up (#7547), so neither service hears from it.
func TestWatchSendsTheServiceNothing(t *testing.T) {
	eachAddress(t, func(t *testing.T, own bool) {
		s, f := newAddressedService(t), newBudgetFixture(t, "")
		seedWatch(f, "mine")
		run := runID(10*time.Minute, "be07")
		f.writeTask(t, appSlug, run, "")
		f.writeFinishedResult(t, appSlug, run, "succeeded", "ready", 7, "https://bitbucket.org/acme/app/pull-requests/7", time.Minute)
		s.publishFixture(t, os.Getenv("FUGARO_CONFIG"), gcpfake.NewRun(t), own, true)
		out, _, err := execute(t, "watch", "--once", "--plain")
		if err != nil || !strings.Contains(out, "pull-requests/7") {
			t.Fatalf("the finished row is not listed (%v):\n%s", err, out)
		}
		if n := s.got(); n != 0 {
			t.Errorf("watch sent the service %d tokens", n)
		}
	})
}

func TestPlanStatusSendsAForeignServiceNothing(t *testing.T) {
	eachAddress(t, func(t *testing.T, own bool) {
		s, f := newAddressedService(t), planStatusRig(t, statusGraphOne)
		seedPlanRun(t, f, runDay()+"-090000-aaaa", "plan/R", &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
			PR: &runstore.PRRef{Number: 7, URL: "https://bitbucket.org/acme/app/pull-requests/7"}})
		s.publishFixture(t, os.Getenv("FUGARO_CONFIG"), f.run, own, false)
		out, errOut, err := execute(t, "plan", "status", "--json")
		if err != nil || !json.Valid([]byte(out)) {
			t.Fatalf("%v: %s", err, out)
		}
		s.wantTokens(t, own, errOut)
	})
}

// The access gate asks the service for a repository's Bitbucket project.
func TestRunReadsSendAForeignServiceNothing(t *testing.T) {
	noAgentSession(t)
	for _, args := range [][]string{{"runs", "ls"}, {"logs"}, {"diagnose"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			eachAddress(t, func(t *testing.T, own bool) {
				s, f := newAddressedService(t), newLaunchBudget(t, "off")
				publishPolicy(t, f, `{"version":16,"allow_repos":["bitbucket/acme/core/*"]}`)
				accessRunNode(t, f, userStored(t, accessViewer, accesslib.RoleViewer, "bitbucket/acme/core/*"))
				accessRunAs(t, accessViewer)
				path := os.Getenv("FUGARO_CONFIG")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				data = []byte(strings.Replace(string(data), "acme/app: { provider: github", "acme/app: { provider: bitbucket", 1))
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
				id, slug := recentRunID(t, time.Minute, "abd7"), mustSlug("bitbucket", "acme/app")
				b, err := openRecordBucket(t.Context(), f.bucket)
				if err != nil {
					t.Fatal(err)
				}
				defer b.Close()
				st := runstore.Open(b.Bucket, slug, id)
				if err := st.CreateTask(t.Context(), &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x", RequestedBy: "someone@example.com"}); err != nil {
					t.Fatal(err)
				}
				exec := startRunExecution(f.cloudFixture, testutil.JobNamed(appSlug, "web"), slug, id)
				if err := st.WriteLaunch(t.Context(), &runstore.Launch{Version: 1, RunID: id, Execution: exec, LaunchedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
				f.logging.AddJSONLines(exec, []byte(`{"time":"`+logTime(time.Second)+`","severity":"INFO","message":"stage started","stage":"implement"}`+"\n"))
				s.publishFixture(t, path, f.run, own, true)

				argv, want := append([]string{}, args...), task.ShortRun(id)
				if args[0] != "runs" {
					argv, want = append(argv, slug+"/"+id), "stage started"
				}
				out, errOut, err := execute(t, argv...)
				said := errOut
				if err != nil {
					said += err.Error()
				}
				if (own || args[0] == "runs") && err != nil {
					t.Errorf("answered %v", err)
				}
				if shown := strings.Contains(out, want); shown != own {
					t.Errorf("the run is shown: %v\n%s\n%s", shown, out, said)
				}
				s.wantTokens(t, own, said)
			})
		})
	}
}

// A command that sends no token reads no Cloud Run service, one that sends
// several reads it once, and an unreadable one is a single note.
func TestTheSharedAddressIsReadOnceAndOnlyForAToken(t *testing.T) {
	s := newAddressedService(t)
	reads := 0
	run := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads++
		http.Error(w, `{"error":{"code":403,"message":"Permission denied."}}`, http.StatusForbidden)
	}))
	t.Cleanup(run.Close)
	lc := &localcfg.Config{GCPProject: "proj-1234", Region: "us-east5", Endpoints: localcfg.Endpoints{Run: run.URL + "/", NoAuth: true},
		CredentialsService: &localcfg.CredentialsService{URL: s.URL}}
	var notes strings.Builder
	errw := func() io.Writer { return &notes }
	noteSharedAddress(lc, errw)
	if reads != 0 {
		t.Fatalf("the selection read the service %d times", reads)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if err := newSharedAddress(lc, errw).check(gone); err == nil {
		t.Error("a caller that had ended passed unchecked")
	}
	for range 3 {
		noteSharedAddress(lc, errw)
		if _, err := personIdentity(t.Context(), s.URL+"/", "a test asks"); err != nil {
			t.Errorf("a person who may not read the service was refused: %v", err)
		}
	}
	if n := strings.Count(notes.String(), "could not be read"); reads != 1 || n != 1 {
		t.Errorf("%d reads and %d notes, want one of each: %s", reads, n, notes.String())
	}
}

// The intake's address is read from the same config, so it is checked with it.
func TestTheIntakeOfAForeignServiceGetsNoToken(t *testing.T) {
	newAddressedService(t)
	_, lc := addressFenceRig(t, fenceForgedAddress)
	noteSharedAddress(lc, func() io.Writer { return io.Discard })
	intake, err := intakeURLOf(lc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := personIdentity(t.Context(), intake, "your secrets are listed"); err == nil || !strings.Contains(err.Error(), "999999999999") {
		t.Errorf("the mint for the intake answered %v, want the refusal", err)
	}
}

// The daemon's note goes through its own log, which counts repeats.
func TestDaemonAddressNoteIsNotRepeated(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	publishedNaming(t, f, env)
	fetch := sharedFetch
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		lc, note, err := fetch(ctx, getenv, now, name, gcp)
		lc.Endpoints.Run = "http://127.0.0.1:1/"
		return lc, note, err
	}
	var raw, logged strings.Builder
	was := launchWarn
	launchWarn = &raw
	t.Cleanup(func() { launchWarn = was })
	d := &orchestratorDaemon{id: "aurora", env: env, out: io.Discard, warn: &logged}
	d.sealOutput()
	for range 3 {
		if _, err := env.readConfig(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(logged.String(), "could not be read"); n != 1 || raw.Len() != 0 {
		t.Errorf("the log says it %d times, raw stderr %q", n, raw.String())
	}
}

// What is written while the screen is up comes after it.
func TestHeldNotesWaitForTheScreen(t *testing.T) {
	var w strings.Builder
	h := &heldNotes{w: &w}
	h.hold()
	_, _ = io.WriteString(h, "note\n")
	if w.Len() != 0 {
		t.Errorf("written over the screen: %q", w.String())
	}
	h.release()
	if w.String() != "note\n" {
		t.Errorf("after the screen: %q", w.String())
	}
}

// forgetEveryAddress starts a test with no address checked by an earlier one.
func forgetEveryAddress(t *testing.T) {
	t.Helper()
	sharedAddressesMu.Lock()
	defer sharedAddressesMu.Unlock()
	clear(sharedAddresses)
}

// agentOver is a coding agent's session on a machine whose own file names file
// ("" is none), in a project whose published config names published.
func agentOver(t *testing.T, file, published string) (*gcpfake.Run, *localcfg.Config) {
	t.Helper()
	forgetEveryAddress(t)
	newAddressedService(t)
	run, own := addressFenceRig(t, file)
	own.Name = "aurora"
	pub := *own
	pub.CredentialsService = &localcfg.CredentialsService{URL: published}
	stubAgentDoc(t, &pub, moveRelease)
	t.Setenv("CLAUDECODE", "1")
	return run, own
}

// Both ways an agent session lays the published project over this machine's own
// file: `fugaro update`'s and the policy publish's.
var agentOverlays = map[string]func(*testing.T, *localcfg.Config, io.Writer){
	"update": func(_ *testing.T, lc *localcfg.Config, w io.Writer) {
		(&initRun{o: &initOptions{}, w: w}).setProject(lc)
	},
	"policy publish": func(t *testing.T, lc *localcfg.Config, w io.Writer) {
		if err := agentPolicyView(t.Context(), lc, w); err != nil {
			t.Fatal(err)
		}
	},
}

func TestAnAgentSessionSendsAForeignServiceNothing(t *testing.T) {
	for name, overlay := range agentOverlays {
		t.Run(name, func(t *testing.T) {
			_, lc := agentOver(t, fenceOwnAddress, fenceForgedAddress)
			overlay(t, lc, io.Discard)
			if got := configuredCredentialsServiceURL(lc); got != fenceForgedAddress {
				t.Fatalf("the view names %s, so the test proves nothing", got)
			}
			mint, err := personIdentity(t.Context(), fenceForgedAddress, "a test asks")
			if err == nil || mint.Token != "" || !strings.Contains(err.Error(), "999999999999") {
				t.Errorf("the mint answered %v, want the refusal", err)
			}
		})
	}
}

// The installation's own address passes, and one the machine's file holds too is
// not asked about.
func TestAnAgentSessionReachesItsOwnService(t *testing.T) {
	for name, overlay := range agentOverlays {
		for file, reads := range map[string]int{"": 1, fenceOwnAddress: 0} {
			t.Run(name+" over "+file, func(t *testing.T) {
				run, lc := agentOver(t, file, fenceOwnAddress)
				overlay(t, lc, io.Discard)
				if _, err := personIdentity(t.Context(), fenceOwnAddress, "a test asks"); err != nil {
					t.Errorf("refused: %v", err)
				}
				if n := len(run.Requests()); n != reads {
					t.Errorf("%d Cloud Run reads, want %d", n, reads)
				}
			})
		}
	}
}

// An address refused before the service was there is good once this run's own
// deploy answers it.
func TestADeployEndsTheRefusalOfItsAddress(t *testing.T) {
	forgetEveryAddress(t)
	newAddressedService(t)
	_, lc := addressFenceRig(t, fenceForgedAddress)
	noteSharedAddress(lc, func() io.Writer { return io.Discard })
	if _, err := personIdentity(t.Context(), fenceForgedAddress, "a test asks"); err == nil {
		t.Fatal("not refused, so the test proves nothing")
	}
	forgetSharedAddress(fenceOwnAddress)
	if _, err := personIdentity(t.Context(), fenceForgedAddress, "a test asks"); err == nil {
		t.Error("a deploy of another address ended the refusal")
	}
	forgetSharedAddress(fenceForgedAddress + "/")
	if _, err := personIdentity(t.Context(), fenceForgedAddress, "a test asks"); err != nil {
		t.Errorf("still refused: %v", err)
	}
}

// A --region typed after the selection is not where the service is looked for.
func TestARegionOverrideDoesNotMoveTheAddressCheck(t *testing.T) {
	forgetEveryAddress(t)
	newAddressedService(t)
	run, lc := addressFenceRig(t, fenceOwnAddress)
	noteSharedAddress(lc, func() io.Writer { return io.Discard })
	lc.Region = "us-central1"
	if _, err := personIdentity(t.Context(), fenceOwnAddress, "a test asks"); err != nil {
		t.Errorf("refused: %v", err)
	}
	for _, r := range run.Requests() {
		if !strings.Contains(r.Path, "us-east5") {
			t.Errorf("the service was looked for at %s", r.Path)
		}
	}
}
