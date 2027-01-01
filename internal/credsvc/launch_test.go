package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// launchTasksFake is the runs bucket as the launch route reads it.
type launchTasksFake struct {
	objs  map[string][]byte
	reads int
}

func (f *launchTasksFake) ReadMax(_ context.Context, key string, _ int) ([]byte, int64, error) {
	f.reads++
	raw, ok := f.objs[key]
	if !ok {
		return nil, 0, blobx.ErrNotExist
	}
	return raw, 7, nil
}

func (f *launchTasksFake) ReadGeneration(context.Context, string, int64) ([]byte, error) {
	return nil, blobx.ErrNotExist
}

type launchRig struct {
	*identityE2E
	tasks   *launchTasksFake
	slips   *creds.RTDBStore
	be      *launchBackendFake
	profile string
	entry   string
}

func newLaunchRig(t *testing.T, mutate ...func(*svc, *Config)) *launchRig {
	t.Helper()
	tasks := &launchTasksFake{objs: map[string][]byte{}}
	be := &launchBackendFake{}
	var slips *creds.RTDBStore
	e := newIdentityE2E(t, append([]func(*svc, *Config){func(_ *svc, cfg *Config) {
		slips = &creds.RTDBStore{DB: cfg.DB.(*rtdb.Client)}
		cfg.Slips = slips
		cfg.ConfigObjects = tasks
		cfg.Backend = be
		cfg.BaseURL = testBaseURL
	}}, mutate...)...)
	// The checks that come before the start are held to their own tests, so the
	// start is held back until a test serves it (launch_start_test.go).
	old := launchServed
	launchServed = func() bool { return false }
	t.Cleanup(func() { launchServed = old })
	jobs := profileJobsFor(decodeTestPolicy(t, testPolicyDoc()), testRepo)
	if len(jobs) == 0 {
		t.Fatal("the fixture's policy maps the repository to no profile job")
	}
	r := &launchRig{identityE2E: e, tasks: tasks, slips: slips, be: be, profile: jobs[0].Profile, entry: jobs[0].Entry}
	r.putTask(`{"run_id":"` + e.run + `","repo":"` + testRepoPath + `","title":"A task"}`)
	return r
}

func (r *launchRig) putTask(doc string) {
	r.tasks.objs["runs/"+r.slug+"/"+r.run+"/task.json"] = []byte(doc)
}

func (r *launchRig) ask() identitywire.LaunchRequest {
	return identitywire.LaunchRequest{
		Slug: r.slug, Run: r.run, Profile: r.profile, Entry: r.entry,
		TimeoutSeconds: int(testAskRuntime / time.Second),
	}
}

func (r *launchRig) post(t *testing.T, bearer string, req identitywire.LaunchRequest) (*http.Response, []byte) {
	t.Helper()
	return r.identityE2E.post(t, identitywire.LaunchPath, mustBody(t, req), bearer)
}

// answered checks one whole answer and that it wrote exactly one audit line.
func (r *launchRig) answered(t *testing.T, bearer string, req identitywire.LaunchRequest, status int, code string) {
	t.Helper()
	before := len(r.lines(t))
	resp, body := r.post(t, bearer, req)
	if resp.StatusCode != status {
		t.Fatalf("the launch is answered %d, want %d: %s", resp.StatusCode, status, body)
	}
	if got := refusal(t, status, body).Error; got != code {
		t.Errorf("the answer is %q, want %q: %s", got, code, body)
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed:
		t.Errorf("a typed answer is %d, which the CLI reads as a door or an absent route", status)
	}
	if got := len(r.lines(t)) - before; got != 1 {
		t.Errorf("the call wrote %d audit lines, want exactly 1", got)
	}
	if strings.Contains(string(body), r.slug) || len(refusal(t, status, body).Message) > 140 {
		t.Errorf("the answer echoes the ask or is over 140 characters: %s", body)
	}
}

func (r *launchRig) notServed(t *testing.T, bearer string, req identitywire.LaunchRequest) {
	t.Helper()
	r.answered(t, bearer, req, StatusUnavailable, identitywire.RefusalNotServed)
}

func (r *launchRig) orchestratorAttempt(t *testing.T) string {
	t.Helper()
	item := orchestratedItem("wi-1", testRepoPath)
	r.record.state = orchestrator.State{
		WorkItems: []orchestrator.WorkItem{item},
		Intents:   []orchestrator.Intent{orchestratedAttempt(item, 1, r.run, "")},
	}
	return "wi-1:1"
}

func TestLaunchAdmitsTheThreeClasses(t *testing.T) {
	r := newLaunchRig(t)
	r.notServed(t, r.launcherToken(), r.ask())
	r.notServed(t, r.serviceAccountToken(testRosterSA), r.ask())
	orch := r.ask()
	orch.Attempt = identitywire.AttemptID(r.orchestratorAttempt(t))
	r.notServed(t, r.orchestratorToken(), orch)
}

func TestLaunchRefusesJobCallers(t *testing.T) {
	r := newLaunchRig(t)
	for name, tok := range map[string]string{"a job": r.jobToken(), "a stranger": r.personToken("stranger@example.invalid")} {
		before := len(r.lines(t))
		resp, body := r.post(t, tok, r.ask())
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s is answered %d, want 403: %s", name, resp.StatusCode, body)
		}
		if len(r.lines(t)) != before {
			t.Errorf("%s: a caller nothing verified owes no audit line", name)
		}
	}
	if r.tasks.reads != 0 {
		t.Error("a refused caller's launch read the task")
	}
}

func TestLaunchRefusesNoTitle(t *testing.T) {
	r := newLaunchRig(t)
	r.putTask(`{"run_id":"` + r.run + `","repo":"` + testRepoPath + `","task":"  "}`)
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchNoTitle)
	r.putTask(`{"run_id":"` + r.run + `","repo":"` + testRepoPath + `","task":"# Task: Fix it\nbody"}`)
	r.notServed(t, r.launcherToken(), r.ask())
}

func TestLaunchRefusesOutOfScope(t *testing.T) {
	r := newLaunchRig(t)
	viewer := r.launcherTokenOf(testNoScopeLauncher)
	r.answered(t, viewer, r.ask(), StatusRequestRefused, identitywire.LaunchNoScope)
	// A run nobody wrote answers the same, so the answer teaches nothing.
	delete(r.tasks.objs, "runs/"+r.slug+"/"+r.run+"/task.json")
	r.answered(t, viewer, r.ask(), StatusRequestRefused, identitywire.LaunchNoScope)
	// A task of another repository is no run of this slug.
	r.putTask(`{"run_id":"` + r.run + `","repo":"acme/other","title":"T"}`)
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchNoScope)
}

func TestLaunchOrchestratorNamesTheAttempt(t *testing.T) {
	r := newLaunchRig(t)
	tok := r.orchestratorToken()
	r.answered(t, tok, r.ask(), StatusRequestRefused, identitywire.LaunchNoScope)
	both := r.ask()
	both.Attempt, both.Resumes = identitywire.AttemptID(r.orchestratorAttempt(t)), r.run
	r.answered(t, tok, both, StatusRequestRefused, identitywire.LaunchNoScope)
	unknown := r.ask()
	unknown.Attempt = "wi-9:1"
	r.answered(t, tok, unknown, StatusRequestRefused, identitywire.LaunchNoScope)
	bad := r.ask()
	bad.Attempt = "no-colon"
	r.answered(t, tok, bad, StatusRequestRefused, identitywire.LaunchBadAsk)
}

func TestLaunchResumesIsOrchestratorOnly(t *testing.T) {
	r := newLaunchRig(t)
	for _, tok := range []string{r.launcherToken(), r.serviceAccountToken(testRosterSA)} {
		a := r.ask()
		a.Resumes = r.run
		r.answered(t, tok, a, StatusRequestRefused, identitywire.LaunchBadAsk)
		a = r.ask()
		a.Attempt = "wi-1:1"
		r.answered(t, tok, a, StatusRequestRefused, identitywire.LaunchBadAsk)
	}
	a := r.ask()
	a.Resumes = "../x"
	r.answered(t, r.orchestratorToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
}

func TestLaunchJobMustBeMapped(t *testing.T) {
	r := newLaunchRig(t)
	a := r.ask()
	a.Entry = "not-an-entry"
	r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
	a = r.ask()
	a.Profile = "no-such-profile"
	r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
	if gcp.ProfileJobName(r.profile, r.entry) == "" {
		t.Fatal("the fixture's own job has no name")
	}
}

func TestLaunchRefusesAnEmptyEntry(t *testing.T) {
	r := newLaunchRig(t)
	a := r.ask()
	a.Entry = ""
	r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
}

func TestLaunchRefusesARuntimeAboveTheMax(t *testing.T) {
	r := newLaunchRig(t)
	a := r.ask()
	a.TimeoutSeconds = int(testMaxRuntime/time.Second) + 1
	r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
	a.TimeoutSeconds = int(testMaxRuntime / time.Second)
	r.notServed(t, r.launcherToken(), a)
	a.TimeoutSeconds = 0
	r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
}

func TestLaunchServicesAreTheClosedSet(t *testing.T) {
	r := newLaunchRig(t)
	a := r.ask()
	a.Services = []string{"postgres", "redis", "firebase"}
	r.notServed(t, r.launcherToken(), a)
	for _, bad := range [][]string{{"mysql"}, {"redis", "redis"}, {"postgres", "redis", "firebase", "x"}} {
		a.Services = bad
		r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
	}
}

func TestLaunchSlipShapes(t *testing.T) {
	r := newLaunchRig(t)
	for _, bad := range []string{"has space", strings.Repeat("a", creds.MaxSlipIDBytes+1), "tab\there"} {
		a := r.ask()
		a.Slip = bad
		r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
		a = r.ask()
		a.PersonSlip = bad
		r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
	}
	a := r.ask()
	a.PersonSlip = "handle-1"
	r.notServed(t, r.launcherToken(), a)
}

func TestLaunchRefusesAForeignSlip(t *testing.T) {
	r := newLaunchRig(t)
	account := ProfileJobAccount(testFirebase)
	person := routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}
	write := func(id string, mutate func(*creds.Slip)) {
		sl := creds.Slip{ID: id, Owner: testLauncherSub, Launcher: person, Slug: r.slug, Run: r.run, ExpectedAccount: account, MaxRuntime: time.Hour}
		mutate(&sl)
		if err := r.slips.Create(context.Background(), sl); err != nil {
			t.Fatalf("writing the slip: %v", err)
		}
	}
	write("slipother", func(sl *creds.Slip) { sl.Run = "20260101-000000-abcd" })
	write("slipacct", func(sl *creds.Slip) { sl.ExpectedAccount = "other-job@aurora-dev.iam.gserviceaccount.com" })
	write("slipwho", func(sl *creds.Slip) { sl.Launcher = routing.Principal{Kind: routing.PrincipalPerson, ID: "42"} })
	write("slipslug", func(sl *creds.Slip) { sl.Slug = testSlug(t, testOtherRepoPath) })
	write("slipgood", func(*creds.Slip) {})
	tok := r.launcherToken()
	for _, id := range []string{"slipother", "slipacct", "slipwho", "slipslug", "slipmissing"} {
		a := r.ask()
		a.Slip = id
		r.answered(t, tok, a, StatusRequestRefused, identitywire.LaunchBadAsk)
	}
	good := r.ask()
	good.Slip = "slipgood"
	r.notServed(t, tok, good)
	r.notServed(t, r.serviceAccountToken(testRosterSA), r.ask())
}

func TestLaunchReadsTheTaskOnce(t *testing.T) {
	r := newLaunchRig(t)
	r.notServed(t, r.launcherToken(), r.ask())
	if r.tasks.reads != 1 {
		t.Errorf("the route read task.json %d times, want 1", r.tasks.reads)
	}
}

func TestLaunchProbeStartsNothing(t *testing.T) {
	r := newLaunchRig(t)
	resp, body := r.post(t, r.launcherToken(), identitywire.LaunchRequest{Probe: true})
	if resp.StatusCode != StatusUnavailable || refusal(t, resp.StatusCode, body).Error != identitywire.RefusalNotServed {
		t.Fatalf("a probe while the start is the stub is answered %d %s, want not_served", resp.StatusCode, body)
	}
	r.served(t)
	before := len(r.lines(t))
	resp, body = r.post(t, r.launcherToken(), identitywire.LaunchRequest{Probe: true})
	var ans identitywire.LaunchResponse
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &ans) != nil || !ans.Admitted || ans.Execution != "" {
		t.Fatalf("the probe is answered %d %s, want admitted and nothing started", resp.StatusCode, body)
	}
	if r.tasks.reads != 0 || len(r.lines(t))-before != 1 {
		t.Errorf("a probe read the task (%d reads) or wrote %d lines", r.tasks.reads, len(r.lines(t))-before)
	}
	resp, body = r.post(t, r.jobToken(), identitywire.LaunchRequest{Probe: true})
	if resp.StatusCode == http.StatusOK {
		t.Errorf("a job caller's probe is answered: %s", body)
	}
}

func TestLaunchWritesOneAuditLine(t *testing.T) {
	r := newLaunchRig(t)
	r.notServed(t, r.launcherToken(), r.ask())
	lines := r.lines(t)
	last := lines[len(lines)-1]
	if last["caller"] != testLauncherAccount {
		t.Errorf("the line names caller %v, want the verified launcher", last["caller"])
	}
	for _, field := range []string{"run", "repository"} {
		if last[field] != "" {
			t.Errorf("the line carries %s %v: the ask's own bytes are not values this service verified", field, last[field])
		}
	}
	valid := mustBody(t, r.ask())
	for _, bad := range []string{"{", valid[:len(valid)-1] + `,"args":["a"]}`, valid[:len(valid)-1] + `,"env":{"A":"b"}}`, valid + " {}", `{"job":"fugaro-p-x"}`} {
		before := len(r.lines(t))
		resp, body := r.identityE2E.post(t, identitywire.LaunchPath, bad, r.launcherToken())
		if resp.StatusCode != StatusRequestRefused || refusal(t, resp.StatusCode, body).Error != identitywire.LaunchBadAsk {
			t.Errorf("%q is answered %d %s, want bad_ask", bad, resp.StatusCode, body)
		}
		if len(r.lines(t))-before != 1 {
			t.Errorf("%q wrote %d lines, want 1", bad, len(r.lines(t))-before)
		}
	}
}

func TestLaunchRefusesAVerifierOrCoordinatorRosterAccount(t *testing.T) {
	for name, cfgAuth := range map[string]func(*AuthConfig){
		"a verifier":  func(c *AuthConfig) { c.VerifierAccounts = []string{testRosterSA} },
		"coordinator": func(c *AuthConfig) { c.CoordinatorAccount = testRosterSA },
	} {
		r := newLaunchRig(t, func(s *svc, cfg *Config) {
			ac := AuthConfig{
				Project: testProject, FirebaseProject: testFirebase, Audience: testAudience, GCPProject: testFirebase,
				Keys: s.keys, JobKeys: s.jobKeys, Outcomes: RTDBOutcomes{DB: s.db},
				LauncherAccounts:        []string{testLauncherAccount},
				LauncherServiceAccounts: []string{testRosterSA},
				Now:                     func() time.Time { return s.now },
			}
			cfgAuth(&ac)
			auth, err := NewAuthenticator(ac)
			if err != nil {
				t.Fatalf("%s: the authenticator: %v", name, err)
			}
			cfg.Auth, s.auth = auth, auth
		})
		r.answered(t, r.serviceAccountToken(testRosterSA), r.ask(), StatusRequestRefused, identitywire.LaunchNotAdmitted)
		r.notServed(t, r.launcherToken(), r.ask())
	}
}

func TestLaunchRefusesATaskOfAnotherRun(t *testing.T) {
	r := newLaunchRig(t)
	r.putTask(`{"run_id":"20260101-000000-abcd","repo":"` + testRepoPath + `","title":"T"}`)
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchBadAsk)
}

// The orchestrator's class is judged by its own record and meets the
// allow-list here and nowhere else.
func TestLaunchOrchestratorMeetsTheAllowList(t *testing.T) {
	r := newLaunchRig(t)
	a := r.ask()
	a.Attempt = identitywire.AttemptID(r.orchestratorAttempt(t))
	doc := strings.Replace(testPolicyDoc(), `"allow_repos": ["`+testRepo+`", "`+testOtherRepo+`"],`, `"allow_repos": ["`+testOtherRepo+`"],`, 1)
	r.db.Set(projectpolicy.PathShared(), json.RawMessage(doc))
	r.policy.shared = decodeTestPolicy(t, doc)
	r.answered(t, r.orchestratorToken(), a, StatusRequestRefused, identitywire.LaunchNoScope)
}

func (r *launchRig) putContextTask(repo string) {
	r.putTask(`{"run_id":"` + r.run + `","repo":"` + testRepoPath + `","title":"T","context_repos":["` + repo + `"]}`)
}

// The ticket route refuses an orchestrator ask that names a context
// repository, so the launch route does too.
func TestLaunchOrchestratorWithContextReposIsRefused(t *testing.T) {
	r := newLaunchRig(t)
	a := r.ask()
	a.Attempt = identitywire.AttemptID(r.orchestratorAttempt(t))
	r.notServed(t, r.orchestratorToken(), a)
	r.putContextTask(testOtherRepoPath)
	r.answered(t, r.orchestratorToken(), a, StatusRequestRefused, identitywire.LaunchNoScope)
}

func TestLaunchContextReposAreJudgedForView(t *testing.T) {
	r := newLaunchRig(t)
	r.putContextTask(testRepoPath)
	r.notServed(t, r.launcherToken(), r.ask())
	r.putContextTask(testOtherRepoPath)
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchNoScope)
}

func TestLaunchScopeFaultIsUnavailable(t *testing.T) {
	r := newLaunchRig(t, func(_ *svc, cfg *Config) {
		cfg.Identity.Scope = &fakeTicketScope{fault: &ScopeFault{What: "the records", Err: errors.New("down")}}
	})
	r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, ErrorStateUnavailable)
}

// classesOnly hides the authenticator's HoldsVerifierOrCoordinator.
type classesOnly struct {
	Verifier
	a *Authenticator
}

func (c classesOnly) VerifyServiceAccountLauncher(ctx context.Context, tok string) (LauncherCaller, error) {
	return c.a.VerifyServiceAccountLauncher(ctx, tok)
}

func (c classesOnly) VerifyOrchestrator(ctx context.Context, tok string) (string, error) {
	return c.a.VerifyOrchestrator(ctx, tok)
}

func TestLaunchAuthenticatorWithoutTheOverlapAnswerIsUnavailable(t *testing.T) {
	r := newLaunchRig(t, func(s *svc, cfg *Config) {
		cfg.Auth = classesOnly{Verifier: s.auth, a: s.auth}
	})
	r.answered(t, r.serviceAccountToken(testRosterSA), r.ask(), StatusUnavailable, ErrorStateUnavailable)
	r.notServed(t, r.launcherToken(), r.ask())
}

const testBaseURL = "https://creds.example.invalid"

func TestABatchAskIsRefusedUntilItIsServed(t *testing.T) {
	if identitywire.LaunchBackendBatch != backend.CloudBatch {
		t.Errorf("LaunchBackendBatch is %q, want %q", identitywire.LaunchBackendBatch, backend.CloudBatch)
	}
	r := newLaunchRig(t)
	a := r.ask()
	a.Backend = identitywire.LaunchBackendBatch
	r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
	a.Backend, a.Docker = "", true
	r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
}
