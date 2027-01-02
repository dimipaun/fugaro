package cli

//fugaro:labels launch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
	secretmanager "google.golang.org/api/secretmanager/v1"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// The join of the route and the launcher (I-launch of docs/job-launch-grant):
// the real launcher, through its real POST and the person-identity re-POST,
// against the real credentials service built by credentialsServiceConfig and
// served over a socket, which starts the execution on the fixture's Cloud Run
// fake. Nothing between the two is stubbed but the identity provider's keys.

const (
	joinLauncher   = "someone@example.com"
	joinViewer     = "viewer@example.com"
	joinRosterSA   = "fugaro-pipeline@proj-1234.iam.gserviceaccount.com"
	joinOverlapSA  = "fugaro-verifier@proj-1234.iam.gserviceaccount.com"
	joinOrchestSA  = "fugaro-orchestrator@proj-1234.iam.gserviceaccount.com"
	joinSub        = "104329501182774832335"
	joinRepoAccess = "github/acme/app"
	joinEntry      = "base"
)

// joinBackend is the platform as the service starts a job on it: it records
// every start and passes it to the fixture's Cloud Run fake.
type joinBackend struct {
	backend.Backend
	mu    sync.Mutex
	specs []backend.LaunchSpec
	err   error
}

func (b *joinBackend) Launch(ctx context.Context, spec backend.LaunchSpec) (backend.ExecutionRef, error) {
	b.mu.Lock()
	b.specs = append(b.specs, spec)
	err := b.err
	b.mu.Unlock()
	if err != nil {
		return backend.ExecutionRef{}, err
	}
	return b.Backend.Launch(ctx, spec)
}

func (b *joinBackend) starts() []backend.LaunchSpec {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.specs)
}

func (b *joinBackend) failWith(err error) {
	b.mu.Lock()
	b.err = err
	b.mu.Unlock()
}

type joinWorld struct {
	t      *testing.T
	f      *cloudFixture
	env    *cloudEnv
	svc    *e2eService
	google *e2eGoogle
	audit  *e2eAudit
	be     *joinBackend
	db     *rtdb.Client
	now    time.Time
	// as is the identity the launcher presents, by service URL.
	as atomic.Value
	// posts counts the POSTs (probes too) that reached the socket.
	posts atomic.Int64
	runs  atomic.Int64

	mu sync.Mutex
	// reqs, statuses and lines are, per POST, the request, the status it was
	// answered with and the audit lines it wrote.
	reqs     []identitywire.LaunchRequest
	statuses []int
	lines    []int
	// beforeLaunch runs before a launch POST (not a probe) reaches the socket.
	beforeLaunch func()
	// mint, when set, is the identity the launcher presents.
	mint func(ctx context.Context, url string) (personMint, error)
	// dropAnswer loses the service's answer to a launch POST: the service has
	// acted and the launcher never hears.
	dropAnswer bool
}

// newJoinWorld builds the fixture installation's credentials service the way a
// deployment does (credentialsServiceConfig over the deployment's environment)
// and points the launcher at it. Only the identity provider's keys are the
// test's own.
func newJoinWorld(t *testing.T) *joinWorld {
	t.Helper()
	return newJoinWorldOn(t, newCloudFixture(t), memEnv)
}

// newJoinWorldOn is newJoinWorld over a fixture the test configured, the
// launcher's environment that open makes of it, and what a deployment of
// another shape has different.
func newJoinWorldOn(t *testing.T, f *cloudFixture, open func(*testing.T, *cloudFixture) *cloudEnv, mutate ...func(*credsvc.Config)) *joinWorld {
	t.Helper()
	w := &joinWorld{t: t, f: f, google: newE2EGoogle(t), audit: &e2eAudit{}, now: time.Now()}
	w.svc = newE2EService(t, "the installation's credentials service", newE2ESide(t, "the installation's"))
	// The published policy maps no workflow to an entry of its own: the service
	// answers a repository's entry (repoEntriesFor) and the launcher a
	// workflow's, and only a workflow the mapping does not name is one they
	// answer alike.
	f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(`{"version":16,"allow_repos":["*"],"job_shapes":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`))
	f.run.AddJob(gcp.ProfileJobName("standard", joinEntry), "2", "4Gi")
	f.run.SetJobTimeout(gcp.ProfileJobName("standard", joinEntry), projectJobTimeout+backend.TaskTimeoutSlack)
	w.env = open(t, f)

	for _, n := range credentialsServiceEnvNames {
		t.Setenv(n, credentialsServeEnv[n])
	}
	t.Setenv(envSignerAccount, "fugaro-signer@proj-1234.iam.gserviceaccount.com")
	t.Setenv(envRunsBucket, "fugaro-runs-proj-1234")
	fakeCredentialsService(t)
	credentialsTest.database = func(context.Context, string, oauth2.TokenSource) (*rtdb.Client, error) {
		return rtdb.New(f.budget.DB.URL, rtdb.Auth{IDToken: func() string { return "" }})
	}
	credentialsTest.secrets = func(context.Context) (*secretmanager.Service, error) { return &secretmanager.Service{}, nil }
	prevCfg, prevBE := openConfigObjectsFn, openLaunchBackendFn
	t.Cleanup(func() { openConfigObjectsFn, openLaunchBackendFn = prevCfg, prevBE })
	openConfigObjectsFn = func(context.Context, string) (credsvc.ConfigObjectReader, error) { return w.env.bucket, nil }
	w.be = &joinBackend{Backend: w.env.be}
	openLaunchBackendFn = func(context.Context, string, string) (backend.Backend, error) { return w.be, nil }

	cfg, err := credentialsServiceConfig(context.Background(), os.Getenv, io.Discard)
	if err != nil {
		t.Fatalf("the deployment's configuration: %v", err)
	}
	w.db = cfg.DB.(*rtdb.Client)
	auth, err := credsvc.NewAuthenticator(credsvc.AuthConfig{
		Project: "aurora", FirebaseProject: "aurora-fp", GCPProject: "proj-1234", Audience: w.svc.address(),
		BatchOn: cfg.Identity.BatchEnabled,
		Keys:    w.google.runs, JobKeys: w.google.jobs, Outcomes: credsvc.RTDBOutcomes{DB: w.db},
		LauncherAccounts:        []string{joinLauncher, joinViewer},
		LauncherServiceAccounts: []string{joinRosterSA, joinOverlapSA},
		VerifierAccounts:        []string{joinOverlapSA},
		PersonAccounts:          []string{joinLauncher},
		OrchestratorAccounts:    []string{joinOrchestSA},
		Now:                     func() time.Time { return w.now },
	})
	if err != nil {
		t.Fatalf("the front door: %v", err)
	}
	cfg.Auth = auth
	cfg.AuditLog = slog.NewJSONHandler(w.audit, nil)
	for _, m := range mutate {
		m(&cfg)
	}
	srv, err := credsvc.NewServer(cfg)
	if err != nil {
		t.Fatalf("the service: %v", err)
	}
	w.svc.answers(srv)

	grants, err := accesslib.Encode([]accesslib.Grant{
		joinGrant(t, "user:"+joinLauncher, accesslib.RoleOperator),
		joinGrant(t, "user:"+joinViewer, accesslib.RoleViewer),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.budget.DB.Set(accesslib.PathNode, json.RawMessage(grants))

	w.as.Store(joinLauncher)
	w.env.identity = func(_ context.Context, url string) (string, error) {
		return w.tokenFor(w.as.Load().(string), url), nil
	}
	prevCall := launchRouteCall
	t.Cleanup(func() { launchRouteCall = prevCall })
	// The launcher's address is the fixture's constant; the socket is this
	// test's, so the one thing rewritten is where the POST goes.
	launchRouteCall = func(ctx context.Context, i *launchIssuer, req identitywire.LaunchRequest, d time.Duration) (int, []byte, error) {
		w.posts.Add(1)
		at := *i
		at.service = w.svc.address()
		w.mu.Lock()
		mint, hook, drop := w.mint, w.beforeLaunch, w.dropAnswer
		w.mu.Unlock()
		if mint != nil {
			at.identity = mint
		}
		if hook != nil && !req.Probe {
			hook()
		}
		before := w.auditLines()
		status, body, err := postLaunchRoute(ctx, &at, req, d)
		w.mu.Lock()
		w.reqs = append(w.reqs, req)
		w.statuses = append(w.statuses, status)
		w.lines = append(w.lines, w.auditLines()-before)
		w.mu.Unlock()
		if drop && !req.Probe {
			return 0, nil, errors.New("the credentials service did not answer")
		}
		return status, body, err
	}
	w.env.lc.CredentialsService.URL = w.svc.address()
	return w
}

func joinGrant(t *testing.T, member string, role accesslib.Role) accesslib.Grant {
	t.Helper()
	scope, err := accesslib.ParseScope(joinRepoAccess)
	if err != nil {
		t.Fatal(err)
	}
	return accesslib.Grant{User: member, Role: role, Scope: scope}
}

// tokenFor is the Google ID token the launcher class presents for the address.
func (w *joinWorld) tokenFor(account, audience string) string {
	claims := map[string]any{
		"iss": "https://accounts.google.com", "aud": audience, "sub": joinSub, "email": account, "email_verified": true,
		"iat": w.now.Unix(), "nbf": w.now.Unix(), "exp": w.now.Add(time.Hour).Unix(),
	}
	return w.google.jobs.sign(w.t, claims)
}

// spec stores a fresh titled task for a run of acme/app and returns it.
func (w *joinWorld) spec(mutate ...func(*task.Spec)) *task.Spec {
	w.t.Helper()
	n := w.runs.Add(1)
	s := &task.Spec{Version: 1, RunID: fmt.Sprintf("%s-a%03x", w.now.UTC().Format("20060102-150405"), n), Repo: "acme/app", Ref: "main", Workflow: "web", Task: "do the thing"}
	for _, m := range mutate {
		m(s)
	}
	if err := runstore.Open(w.env.bucket.Bucket, appSlug, s.RunID).CreateTask(context.Background(), s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *joinWorld) launch(s *task.Spec) (launchResult, error) {
	w.t.Helper()
	return launchRun(context.Background(), w.env, appSlug, s, w.now)
}

func (w *joinWorld) auditLines() int {
	w.audit.mu.Lock()
	defer w.audit.mu.Unlock()
	return strings.Count(w.audit.buf.String(), "\n")
}

// executionsOf is the executions the fixture's Cloud Run holds for the run.
func (w *joinWorld) executions() int { return len(w.f.run.Executions()) }

func (w *joinWorld) wasLaunched(s *task.Spec) bool {
	l, err := runstore.Open(w.env.bucket.Bucket, appSlug, s.RunID).ReadLaunch(context.Background())
	return err == nil && l != nil
}

func (w *joinWorld) hasClaim(s *task.Spec) bool {
	ok, err := w.env.bucket.Exists(context.Background(), runstore.Open(w.env.bucket.Bucket, appSlug, s.RunID).ClaimKey())
	return err == nil && ok
}

func joinEnvMap(env []string) map[string]string {
	out := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		out[k] = v
	}
	return out
}

// TestLaunchEndToEnd: a launch through the route starts exactly one execution
// with the env LaunchEnvFor builds and nothing a caller chose, and records
// launch.json; the stored task has a title; doctor's probe starts nothing.
func TestLaunchEndToEnd(t *testing.T) {
	w := newJoinWorld(t)
	s := w.spec()
	if s.TitleLine() == "" {
		t.Fatal("the stored task has no title")
	}
	res, err := w.launch(s)
	if err != nil {
		t.Log(w.audit.buf.String())
		t.Fatalf("launch: %v", err)
	}
	if res.Status != "launched" || res.Execution == "" {
		t.Fatalf("result = %+v, want a launched run with its execution", res)
	}
	starts := w.be.starts()
	if len(starts) != 1 || w.executions() != 1 {
		t.Fatalf("the service started %d jobs and Cloud Run holds %d executions, want one of each", len(starts), w.executions())
	}
	got := starts[0]
	if got.RunID != s.RunID || got.Job != gcp.ProfileJobName("standard", joinEntry) || len(got.SecretEnv) != 0 {
		t.Fatalf("the start = %+v, want this run on the profile job and no secret env", got)
	}
	env := joinEnvMap(got.Env)
	if env[identitywire.TicketEnv] == "" || env[envCredentialsServiceURL] == "" {
		t.Fatalf("the execution's env lacks the ticket or the service's address: %v", slices.Collect(func(yield func(string) bool) {
			for k := range env {
				if !yield(k) {
					return
				}
			}
		}))
	}
	for k := range env {
		switch k {
		case identitywire.TicketEnv, envCredentialsServiceURL, backend.ServicesEnv, "FUGARO_PROVIDER_KEYS_SERVED", envSlip:
		default:
			if !strings.HasPrefix(k, "FUGARO_") {
				t.Errorf("the execution carries %s, which LaunchEnvFor does not build", k)
			}
		}
	}
	if !w.wasLaunched(s) {
		t.Error("launch.json was not written")
	}
	if !w.hasClaim(s) {
		t.Error("the claim of a launched run is released")
	}
}

// TestLaunchEndToEndTwice: a second launch of the same run starts nothing, and
// neither does a second POST of the very same ask.
func TestLaunchEndToEndTwice(t *testing.T) {
	w := newJoinWorld(t)
	s := w.spec()
	if _, err := w.launch(s); err != nil {
		t.Fatal(err)
	}
	again, err := w.launch(s)
	if err != nil || again.Status != "already-launched" {
		t.Fatalf("a second launch = %+v, %v, want already-launched", again, err)
	}
	// The CLI never POSTs twice; the service must still refuse the second.
	i := &launchIssuer{service: w.svc.address(), now: w.now, identity: w.env.presentedIdentity()}
	req := w.env.routeLaunchRequest(appSlug, s, &launchProjectJob{Profile: "standard", Entry: joinEntry}, time.Hour, nil, nil)
	status, body, err := postLaunchRoute(context.Background(), i, req, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, kind, typ := readRouteAnswer(status, body); kind != lrRefused || typ != identitywire.LaunchLaunched {
		t.Fatalf("a second POST = %d %s, want launched", status, body)
	}
	if n := len(w.be.starts()); n != 1 {
		t.Fatalf("%d starts, want one", n)
	}
}

// TestDoctorProbeEndToEnd: doctor's bare Probe is answered by the real route
// before any field is read, and starts nothing.
func TestDoctorProbeEndToEnd(t *testing.T) {
	w := newJoinWorld(t)
	i := &launchIssuer{service: w.svc.address(), now: w.now, identity: w.env.presentedIdentity()}
	status, body, err := postLaunchRoute(context.Background(), i, identitywire.LaunchRequest{Probe: true}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ans, kind, _ := readRouteAnswer(status, body)
	if kind != lrOK || !ans.Admitted || ans.Execution != "" {
		t.Fatalf("the probe = %d %s, want admitted and no execution", status, body)
	}
	if len(w.be.starts()) != 0 || w.executions() != 0 {
		t.Fatal("a probe started a job")
	}
	// A viewer on the roster is admitted too: the probe asks about the route.
	w.as.Store(joinViewer)
	if status, body, _ = postLaunchRoute(context.Background(), &launchIssuer{service: w.svc.address(), now: w.now, identity: w.env.presentedIdentity()}, identitywire.LaunchRequest{Probe: true}, time.Minute); status != http.StatusOK {
		t.Fatalf("the viewer's probe = %d %s", status, body)
	}
}

// lastLaunch is the last launch POST (not a probe) the socket was sent, the
// status it was answered with and the audit lines it wrote.
func (w *joinWorld) lastLaunch(t *testing.T) (req identitywire.LaunchRequest, status, lines int) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for n := len(w.reqs) - 1; n >= 0; n-- {
		if !w.reqs[n].Probe {
			return w.reqs[n], w.statuses[n], w.lines[n]
		}
	}
	t.Fatal("no launch POST reached the service")
	return
}

// lastPost is the status and audit lines of the last POST, probe or launch.
func (w *joinWorld) lastPost() (status, lines int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(w.reqs) - 1
	return w.statuses[n], w.lines[n]
}

func (w *joinWorld) launchPosts() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, r := range w.reqs {
		if !r.Probe {
			n++
		}
	}
	return n
}

// calls is the starts Cloud Run's fake saw.
func (w *joinWorld) calls(t *testing.T, want int) []gcpfake.RunCall {
	t.Helper()
	got := w.f.run.RunRequests()
	if len(got) != want {
		t.Fatalf("Cloud Run saw %d run calls, want %d", len(got), want)
	}
	return got
}

// TestLaunchEndToEndTheRequestAndTheEnvAreClosed: the request carries only the
// checked fields, and the execution carries no argument and no env beyond what
// LaunchEnvFor builds and FUGARO_RUN, the timeout being the request's plus the
// platform's slack.
func TestLaunchEndToEndTheRequestAndTheEnvAreClosed(t *testing.T) {
	w := newJoinWorld(t)
	s := w.spec()
	if _, err := w.launch(s); err != nil {
		t.Fatal(err)
	}
	req, status, lines := w.lastLaunch(t)
	if status != http.StatusOK || lines != 1 {
		t.Errorf("the launch POST was answered %d and wrote %d audit lines, want 200 and one", status, lines)
	}
	for k := range wireOf(t, req) {
		if !slices.Contains([]string{"slug", "run", "profile", "entry", "timeout_seconds", "services", "slip", "person_slip", "resumes", "attempt", "probe"}, k) {
			t.Errorf("the request carries %q, which is no checked launch field", k)
		}
	}
	if req.Slug != appSlug || req.Run != s.RunID || req.Profile != "standard" || req.Entry != joinEntry || req.TimeoutSeconds <= 0 {
		t.Errorf("the request = %+v, want this run's slug, run, profile, entry and a bound", req)
	}
	call := w.calls(t, 1)[0]
	if len(call.Args) != 0 {
		t.Errorf("the execution was started with args %v", call.Args)
	}
	got := map[string]bool{}
	for k := range call.Env {
		got[k] = true
	}
	want := map[string]bool{"FUGARO_RUN": true, identitywire.TicketEnv: true, envCredentialsServiceURL: true, backend.ServicesEnv: true, config.ProviderKeysServedEnv: true}
	if !maps.Equal(got, want) {
		t.Errorf("the execution's env names = %v, want exactly %v", got, want)
	}
	if call.Env["FUGARO_RUN"] != appSlug+"/"+s.RunID {
		t.Errorf("FUGARO_RUN = %q", call.Env["FUGARO_RUN"])
	}
	if lc := call.Env[envCredentialsServiceURL]; lc != credentialsServeEnv[envCredentialsServiceURL] {
		t.Errorf("the service address = %q, want the deployment's own", lc)
	}
	if call.Timeout != fmt.Sprintf("%ds", int((time.Duration(req.TimeoutSeconds)*time.Second+backend.TaskTimeoutSlack)/time.Second)) {
		t.Errorf("the execution's timeout = %q, want the request's plus the platform's slack", call.Timeout)
	}
}

// TestLaunchEndToEndIdentityWindow pins the window the route issues: the
// request's timeout_seconds, which is the job's own run timeout. The ticket
// path asked for the job's task timeout, backend.TaskTimeoutSlack longer, so
// the run's identity is that much shorter than it was.
func TestLaunchEndToEndIdentityWindow(t *testing.T) {
	w := newJoinWorld(t)
	s := w.spec()
	if _, err := w.launch(s); err != nil {
		t.Fatal(err)
	}
	req, _, _ := w.lastLaunch(t)
	rec, found, err := credsvc.NewIssuanceStore(w.db).Get(context.Background(), appSlug, s.RunID)
	if err != nil || !found {
		t.Fatalf("the run's record: found %v err %v", found, err)
	}
	window := time.Duration(req.TimeoutSeconds) * time.Second
	if got := rec.Claims.FX.Sub(w.now); got < window+token.QueueAllowance+token.Slack-time.Minute || got > window+token.QueueAllowance+token.Slack+time.Minute {
		t.Errorf("the identity expires %v after the launch, want the request's %v plus the queue allowance and slack", got, window)
	}
	job, err := w.env.launchProjectJobFor(context.Background(), appSlug, s)
	if err != nil {
		t.Fatal(err)
	}
	if ticketWindow, _ := w.env.launchIdentityWindow(context.Background(), appSlug, s, job); ticketWindow-window != backend.TaskTimeoutSlack {
		t.Errorf("the ticket path's window is %v and the route's %v: the difference is no longer the platform's slack", ticketWindow, window)
	}
}

// TestLaunchEndToEndShapes: a person, a roster service account, the orchestrator
// (an attempt, and a resume), a follow-up and a review each start exactly one
// execution, with the identity the service issues them.
func TestLaunchEndToEndShapes(t *testing.T) {
	cases := []struct {
		name   string
		as     string
		mutate func(w *joinWorld, s *task.Spec)
		before func(t *testing.T, w *joinWorld, s *task.Spec)
		check  func(t *testing.T, w *joinWorld, s *task.Spec, req identitywire.LaunchRequest, call gcpfake.RunCall)
	}{
		{name: "a person", as: joinLauncher},
		{name: "a roster service account", as: joinRosterSA},
		{
			name: "a follow-up",
			as:   joinLauncher,
			mutate: func(_ *joinWorld, s *task.Spec) {
				s.Branch, s.PR, s.PreviousRun = "fugaro/20260101-000000-0001", 7, "20260101-000000-0001"
			},
			check: func(t *testing.T, w *joinWorld, s *task.Spec, _ identitywire.LaunchRequest, _ gcpfake.RunCall) {
				rec := w.record(t, s)
				if rec.Claims.Branch != s.Branch || !slices.Equal(rec.Claims.PRs, []int{7}) {
					t.Errorf("the follow-up's identity names %q and %v, want its branch and pull request", rec.Claims.Branch, rec.Claims.PRs)
				}
			},
		},
		{
			name: "a review",
			as:   joinLauncher,
			mutate: func(_ *joinWorld, s *task.Spec) {
				s.Mode, s.ReviewPRs = recipe.ModeReview, []int{5}
			},
			check: func(t *testing.T, w *joinWorld, s *task.Spec, _ identitywire.LaunchRequest, call gcpfake.RunCall) {
				if call.Env[runner.EnvReviewJob] != "1" {
					t.Errorf("a review's execution lacks %s", runner.EnvReviewJob)
				}
				if rec := w.record(t, s); rec.Claims.Branch != "" || !slices.Equal(rec.Claims.PRs, []int{5}) {
					t.Errorf("the review's identity names %q and %v, want no branch and its pull request", rec.Claims.Branch, rec.Claims.PRs)
				}
			},
		},
		{
			name: "the orchestrator's resume",
			as:   joinOrchestSA,
			mutate: func(_ *joinWorld, s *task.Spec) {
				s.Resumes, s.Branch, s.PreviousRun = "20260101-000000-0001", "fugaro/20260101-000000-0001", "20260101-000000-0001"
			},
			before: func(t *testing.T, w *joinWorld, s *task.Spec) {
				node := runstore.PauseNode{Launcher: joinLauncher, ResumeAt: w.now.Add(-time.Hour).UnixMilli(), Chain: s.Resumes}
				raw, err := node.Bytes()
				if err != nil {
					t.Fatal(err)
				}
				w.f.budget.DB.Set(runstore.PauseNodePath(appSlug, s.Resumes), json.RawMessage(raw))
				// The service's own record, which the launch reads again at its start.
				w.f.budget.DB.Set(creds.PathPause(appSlug, s.Resumes), creds.Pause{
					Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: joinSub}, ResumeAt: node.ResumeAt, Chain: s.Resumes,
				})
			},
			check: func(t *testing.T, w *joinWorld, s *task.Spec, req identitywire.LaunchRequest, _ gcpfake.RunCall) {
				if req.Resumes != s.Resumes || req.Attempt != "" {
					t.Errorf("the request names resumes %q and attempt %q, want the pause it continues alone", req.Resumes, req.Attempt)
				}
			},
		},
		{
			name: "the orchestrator's attempt",
			as:   joinOrchestSA,
			before: func(t *testing.T, w *joinWorld, s *task.Spec) {
				w.commitAttempt(t, s)
				w.env.issuerAttempt = "wi-1:1"
			},
			check: func(t *testing.T, w *joinWorld, s *task.Spec, req identitywire.LaunchRequest, _ gcpfake.RunCall) {
				if req.Attempt != "wi-1:1" {
					t.Errorf("the request names the attempt %q", req.Attempt)
				}
				if rec := w.record(t, s); rec.Class != identitywire.ClassOrchestrator || rec.Attempt != "wi-1:1" {
					t.Errorf("the record = class %q attempt %q, want the orchestrator's attempt", rec.Class, rec.Attempt)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newJoinWorld(t)
			w.as.Store(tc.as)
			s := w.spec(func(s *task.Spec) {
				if tc.mutate != nil {
					tc.mutate(w, s)
				}
			})
			if tc.before != nil {
				tc.before(t, w, s)
			}
			res, err := w.launch(s)
			if err != nil || res.Status != "launched" {
				t.Fatalf("launch = %+v, %v\n%s", res, err, w.audit.buf.String())
			}
			req, status, lines := w.lastLaunch(t)
			if status != http.StatusOK || lines != 1 || len(w.be.starts()) != 1 {
				t.Fatalf("answered %d, %d audit lines, %d starts, want 200, one and one", status, lines, len(w.be.starts()))
			}
			if tc.check != nil {
				tc.check(t, w, s, req, w.calls(t, 1)[0])
			}
		})
	}
}

func (w *joinWorld) record(t *testing.T, s *task.Spec) identitywire.Record {
	t.Helper()
	rec, found, err := credsvc.NewIssuanceStore(w.db).Get(context.Background(), appSlug, s.RunID)
	if err != nil || !found {
		t.Fatalf("the run's record: found %v err %v", found, err)
	}
	return rec
}

// commitAttempt writes the resident orchestrator's own record with one
// approved item and the attempt that starts the run, as its loop commits it.
func (w *joinWorld) commitAttempt(t *testing.T, s *task.Spec) {
	t.Helper()
	at := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	item := orchestrator.WorkItem{ID: "wi-1", Title: "A work item", Recipe: "standard", RigorTier: "medium", Repo: "acme/app", Brief: "the brief the person approved", Phase: orchestrator.PhaseRunning, RunID: s.RunID, Attempts: 1}
	item.Approved = &orchestrator.Approval{By: joinLauncher, At: at, SpecDigest: orchestrator.SpecDigest(item), Attempts: 2}
	state := orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: "aurora", Role: orchestrator.RoleOrchestrator,
		WorkItems: []orchestrator.WorkItem{item},
		Intents:   []orchestrator.Intent{{ID: orchestrator.IntentID(item.ID, 1), RunID: s.RunID, SpecDigest: orchestrator.SpecDigest(item), ApprovalAt: at, At: at}},
	}
	raw, err := orchestrator.EncodeState(state)
	if err != nil {
		t.Fatal(err)
	}
	path, err := orchestrator.PathState("aurora")
	if err != nil {
		t.Fatal(err)
	}
	w.f.budget.DB.Set(path, json.RawMessage(raw))
}

// markOf is the run's launch mark as the service keeps it, read raw.
func (w *joinWorld) markOf(t *testing.T, s *task.Spec) (state string, found bool) {
	t.Helper()
	var m struct {
		State string `json:"state"`
	}
	found, err := w.db.Get(context.Background(), "creds/launch/"+appSlug+"/"+s.RunID, &m)
	if err != nil {
		t.Fatal(err)
	}
	return m.State, found
}

func (w *joinWorld) socketPosts() int {
	n := 0
	for _, c := range w.svc.reached() {
		if c == "POST "+identitywire.LaunchPath {
			n++
		}
	}
	return n
}

// TestLaunchEndToEndRefused: a typed refusal at each admission step reaches the
// launcher as the type's one fixed line, is a 400 (never a status the launcher
// reads as a door or an absent route), writes one audit line, starts nothing
// and drops the claim; a refused launch leaves no mark.
func TestLaunchEndToEndRefused(t *testing.T) {
	forbidden := &googleapi.Error{Code: http.StatusForbidden, Message: "denied"}
	cases := []struct {
		name   string
		as     string
		mutate func(s *task.Spec)
		prep   func(w *joinWorld, s *task.Spec)
		typ    string
		reason string
		// atProbe is a refusal the probe itself answers.
		atProbe bool
	}{
		{name: "a caller that is also a verifier", as: joinOverlapSA, typ: identitywire.LaunchNotAdmitted, atProbe: true},
		{name: "a viewer", as: joinViewer, typ: identitywire.LaunchNoScope},
		{
			name: "a stale follow-up",
			as:   joinLauncher,
			mutate: func(s *task.Spec) {
				s.Branch, s.PR, s.PreviousRun = "fugaro/99991231-235959-ffff", 7, "99991231-235959-ffff"
			},
			typ: identitywire.LaunchBadAsk,
		},
		{
			name: "a stored task with no title",
			as:   joinLauncher,
			prep: func(w *joinWorld, s *task.Spec) {
				raw, err := json.Marshal(map[string]any{"version": 1, "run_id": s.RunID, "repo": "acme/app", "ref": "main", "workflow": "web", "task": " "})
				if err != nil {
					panic(err)
				}
				key := "runs/" + appSlug + "/" + s.RunID + "/task.json"
				if err := w.env.bucket.Bucket.WriteAll(context.Background(), key, raw, nil); err != nil {
					panic(err)
				}
			},
			typ: identitywire.LaunchNoTitle,
		},
		{
			name: "a job the platform does not have",
			as:   joinLauncher,
			prep: func(w *joinWorld, _ *task.Spec) {
				w.be.failWith(fmt.Errorf("%w: %w", backend.ErrRejected, backend.ErrNotFound))
			},
			typ: identitywire.LaunchNotDeployed,
		},
		{
			name: "a start the platform refuses",
			as:   joinLauncher,
			prep: func(w *joinWorld, _ *task.Spec) { w.be.failWith(fmt.Errorf("%w: quota", backend.ErrRejected)) },
			typ:  identitywire.LaunchRejected,
		},
		{
			name: "a start Cloud Run's IAM refuses",
			as:   joinLauncher,
			prep: func(w *joinWorld, _ *task.Spec) {
				w.be.failWith(fmt.Errorf("%w: %w", backend.ErrRejected, forbidden))
			},
			typ:    identitywire.LaunchRejected,
			reason: identitywire.LaunchRejectedForbidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newJoinWorld(t)
			w.as.Store(tc.as)
			s := w.spec(func(s *task.Spec) {
				if tc.mutate != nil {
					tc.mutate(s)
				}
			})
			if tc.prep != nil {
				tc.prep(w, s)
			}
			_, err := w.launch(s)
			want := routeRefusalErr(tc.typ)
			if tc.reason != "" {
				want = routeRefusalErr(tc.reason)
			}
			if err == nil || err.Error() != want.Error() {
				t.Fatalf("launch error = %v, want the fixed line %q", err, want)
			}
			if len(err.Error()) > 140 {
				t.Errorf("the line is %d characters, want at most 140", len(err.Error()))
			}
			status, lines := w.lastPost()
			if status != http.StatusBadRequest || lines != 1 {
				t.Errorf("the refusal was answered %d with %d audit lines, want 400 and one", status, lines)
			}
			if w.executions() != 0 || w.hasClaim(s) || w.wasLaunched(s) {
				t.Errorf("executions %d, claim held %v, launched %v: a refused launch starts nothing and drops its claim", w.executions(), w.hasClaim(s), w.wasLaunched(s))
			}
			if _, found := w.markOf(t, s); found {
				t.Error("a refused launch left its mark")
			}
			posts := 2
			if tc.atProbe {
				posts = 1
			}
			if n := w.socketPosts(); n != posts {
				t.Errorf("%d POSTs reached the service, want %d", n, posts)
			}
		})
	}
}

// TestLaunchEndToEndLostAnswerRetriesOnce: the service started the run and its
// answer was lost. The launcher keeps its claim and points at --retry. A retry
// is held while the run is going and meets `launched` once it ended, never a
// second execution.
func TestLaunchEndToEndLostAnswerRetriesOnce(t *testing.T) {
	w := newJoinWorld(t)
	s := w.spec()
	w.mu.Lock()
	w.dropAnswer = true
	w.mu.Unlock()
	_, err := w.launch(s)
	if err == nil || !strings.Contains(err.Error(), "--retry") {
		t.Fatalf("a lost answer = %v, want the outcome unknown and --retry", err)
	}
	if !w.hasClaim(s) || w.wasLaunched(s) || len(w.be.starts()) != 1 || w.executions() != 1 {
		t.Fatalf("claim held %v, launched %v, starts %d, executions %d: want the claim kept and the one execution", w.hasClaim(s), w.wasLaunched(s), len(w.be.starts()), w.executions())
	}
	w.mu.Lock()
	w.dropAnswer = false
	w.mu.Unlock()
	retry := w.now.Add(claimTTL + time.Second)
	if _, err := launchRun(context.Background(), w.env, appSlug, s, retry); !errors.As(err, new(*orchestrator.LaunchHeld)) {
		t.Fatalf("the retry over a live run = %v, want it held", err)
	}
	w.f.run.SetState(w.f.run.Executions()[0], backend.StateFailed)
	_, err = launchRun(context.Background(), w.env, appSlug, s, retry)
	if err == nil || err.Error() != routeRefusalErr(identitywire.LaunchLaunched).Error() {
		t.Fatalf("the retry = %v, want the launched line", err)
	}
	if len(w.be.starts()) != 1 || w.executions() != 1 {
		t.Fatalf("starts %d, executions %d after the retry, want exactly one", len(w.be.starts()), w.executions())
	}
	if state, _ := w.markOf(t, s); state != "started" {
		t.Errorf("the mark is %q, want started", state)
	}
}

// TestLaunchEndToEndRetryAfterAnAmbiguousStart: the platform's answer was not
// definitive, so the service keeps the mark `ambiguous` and the launcher its
// claim; the retry takes the mark over and starts the run once.
func TestLaunchEndToEndRetryAfterAnAmbiguousStart(t *testing.T) {
	w := newJoinWorld(t)
	s := w.spec()
	w.be.failWith(errors.New("deadline exceeded"))
	_, err := w.launch(s)
	if err == nil || !strings.Contains(err.Error(), "--retry") {
		t.Fatalf("an ambiguous start = %v, want the outcome unknown and --retry", err)
	}
	if _, status, _ := w.lastLaunch(t); status != http.StatusServiceUnavailable {
		t.Errorf("answered %d, want 503", status)
	}
	if state, _ := w.markOf(t, s); state != "ambiguous" || !w.hasClaim(s) || w.executions() != 0 {
		t.Fatalf("mark %q, claim held %v, executions %d: want ambiguous, kept and none", state, w.hasClaim(s), w.executions())
	}
	w.be.failWith(nil)
	res, err := launchRun(context.Background(), w.env, appSlug, s, w.now.Add(claimTTL+time.Second))
	if err != nil || res.Status != "launched" {
		t.Fatalf("the retry = %+v, %v", res, err)
	}
	if w.executions() != 1 || !w.wasLaunched(s) {
		t.Fatalf("executions %d launched %v, want the one execution and its launch.json", w.executions(), w.wasLaunched(s))
	}
	if state, _ := w.markOf(t, s); state != "started" {
		t.Errorf("the mark is %q, want started", state)
	}
}

// TestLaunchEndToEndKillSwitch: a stopped service starts nothing and leaves no
// mark; the launcher cannot tell it from an unanswered launch, so it keeps its
// claim and points at --retry.
func TestLaunchEndToEndKillSwitch(t *testing.T) {
	w := newJoinWorld(t)
	s := w.spec()
	w.mu.Lock()
	w.beforeLaunch = func() {
		w.f.budget.DB.Set(budget.PathKillGlobal, map[string]any{"on": true, "by": "owner", "at": 1})
	}
	w.mu.Unlock()
	_, err := w.launch(s)
	if err == nil || !strings.Contains(err.Error(), "--retry") {
		t.Fatalf("a stopped service = %v, want --retry", err)
	}
	if _, status, lines := w.lastLaunch(t); status != http.StatusServiceUnavailable || lines != 1 {
		t.Errorf("answered %d with %d audit lines, want 503 and one", status, lines)
	}
	if _, found := w.markOf(t, s); found || w.executions() != 0 || len(w.be.starts()) != 0 {
		t.Errorf("mark found %v, executions %d, starts %d: a stopped service starts nothing", found, w.executions(), len(w.be.starts()))
	}
}

// TestLaunchEndToEndOldServiceIsRefused: a service of a release behind answers
// the probe 404, and the launch is refused in one line naming update, with no
// claim, no execution and no launch POST.
func TestLaunchEndToEndOldServiceIsRefused(t *testing.T) {
	w := newJoinWorld(t)
	w.svc.handler = http.NotFoundHandler()
	s := w.spec()
	_, err := w.launch(s)
	if err == nil || !strings.Contains(err.Error(), "can't take launches yet") || len(strings.ReplaceAll(err.Error(), selfCommand(), "fugaro")) > 140 {
		t.Fatalf("launch = %v, want the one update line", err)
	}
	if w.hasClaim(s) || w.launchPosts() != 0 || len(w.be.starts()) != 0 || w.executions() != 0 {
		t.Errorf("claim %v, launch POSTs %d, service starts %d, executions %d: want nothing started", w.hasClaim(s), w.launchPosts(), len(w.be.starts()), w.executions())
	}
}

// TestLaunchEndToEndDoorRefusal: a caller the service's front door refuses is
// answered 403 at the probe, and the launch says so in one line, before it
// takes a claim.
func TestLaunchEndToEndDoorRefusal(t *testing.T) {
	w := newJoinWorld(t)
	w.as.Store("stranger@example.com")
	s := w.spec()
	_, err := w.launch(s)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "doctor") || len(strings.ReplaceAll(err.Error(), selfCommand(), "fugaro")) > 140 {
		t.Fatalf("a refused caller = %v, want one short line naming 403 and doctor", err)
	}
	if w.hasClaim(s) || w.executions() != 0 || w.launchPosts() != 0 {
		t.Errorf("claim held %v, executions %d, launch POSTs %d: a door refusal starts nothing", w.hasClaim(s), w.executions(), w.launchPosts())
	}
}

// TestLaunchEndToEndRepostCannotStartTwice: the one re-POST under a second
// identity after a 403 starts one execution, and a typed refusal (a 400) is
// never re-POSTed.
func TestLaunchEndToEndRepostCannotStartTwice(t *testing.T) {
	w := newJoinWorld(t)
	stranger := func(ctx context.Context, url string) (personMint, error) {
		return personMint{
			Token:  w.tokenFor("stranger@example.com", url),
			Gcloud: func(context.Context) (string, error) { return w.tokenFor(joinLauncher, url), nil },
		}, nil
	}
	w.mu.Lock()
	w.mint = stranger
	w.mu.Unlock()
	s := w.spec()
	if res, err := w.launch(s); err != nil || res.Status != "launched" {
		t.Fatalf("launch = %+v, %v", res, err)
	}
	if n := w.socketPosts(); n != 4 {
		t.Errorf("%d POSTs reached the service, want the probe and the launch, each twice", n)
	}
	if len(w.be.starts()) != 1 || w.executions() != 1 {
		t.Errorf("starts %d, executions %d, want one", len(w.be.starts()), w.executions())
	}

	// The same pair of identities, and the first one is admitted but refused
	// on scope: a refusal is a 400 and is final.
	w2 := newJoinWorld(t)
	w2.mu.Lock()
	w2.mint = func(ctx context.Context, url string) (personMint, error) {
		return personMint{
			Token:  w2.tokenFor(joinViewer, url),
			Gcloud: func(context.Context) (string, error) { return w2.tokenFor(joinLauncher, url), nil },
		}, nil
	}
	w2.mu.Unlock()
	s2 := w2.spec()
	if _, err := w2.launch(s2); err == nil || err.Error() != routeRefusalErr(identitywire.LaunchNoScope).Error() {
		t.Fatalf("launch = %v, want the no_scope line", err)
	}
	if n := w2.socketPosts(); n != 2 || w2.executions() != 0 {
		t.Errorf("%d POSTs, %d executions, want the probe and one launch POST and nothing started", n, w2.executions())
	}
}

// A workflow the policy pins to its own entry launches on that entry's job:
// the launcher's resolveProfileJob and the service's entry for it agree.
func TestLaunchEndToEndWorkflowPinnedEntry(t *testing.T) {
	const pinned = "pinned"
	w := newJoinWorld(t)
	w.f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(`{"version":16,"allow_repos":["*"],"job_shapes":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}},"workflow_images":{"github/acme/app/web":"`+pinned+`"}}`))
	job := gcp.ProfileJobName("standard", pinned)
	w.f.run.AddJob(job, "2", "4Gi")
	w.f.run.SetJobTimeout(job, projectJobTimeout+backend.TaskTimeoutSlack)
	s := w.spec()
	if _, err := w.launch(s); err != nil {
		t.Log(w.audit.buf.String())
		t.Fatalf("launch: %v", err)
	}
	starts := w.be.starts()
	if len(starts) != 1 || w.executions() != 1 || starts[0].Job != job {
		t.Fatalf("starts = %+v with %d executions, want one execution on %s", starts, w.executions(), job)
	}
}
