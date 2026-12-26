package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/task"
)

// launchBackendFake is the platform as the route starts a job on it.
type launchBackendFake struct {
	backend.Backend
	mu    sync.Mutex
	specs []backend.LaunchSpec
	err   error
	// hook runs inside Launch, after the spec is recorded.
	hook func(ctx context.Context, spec backend.LaunchSpec) error
}

func (f *launchBackendFake) Launch(ctx context.Context, spec backend.LaunchSpec) (backend.ExecutionRef, error) {
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	n := len(f.specs)
	hook, err := f.hook, f.err
	f.mu.Unlock()
	if hook != nil {
		if herr := hook(ctx, spec); herr != nil {
			return backend.ExecutionRef{}, herr
		}
	}
	if err != nil {
		return backend.ExecutionRef{}, err
	}
	return backend.ExecutionRef{Name: fmt.Sprintf("executions/e%d", n), Job: spec.Job, LogURL: "https://logs.example.invalid/e"}, nil
}

func (f *launchBackendFake) launches() []backend.LaunchSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]backend.LaunchSpec(nil), f.specs...)
}

func (f *launchBackendFake) failWith(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

// served lets the route start launches, which every test of the checks that
// come before the start leaves held back.
func (r *launchRig) served(t *testing.T) {
	t.Helper()
	old := launchServed
	launchServed = func() bool { return true }
	t.Cleanup(func() { launchServed = old })
}

func (r *launchRig) mark(t *testing.T) (launchMark, bool) {
	t.Helper()
	m, _, found, err := marksOf(t, r.store).GetLaunchMark(context.Background(), r.slug, r.run)
	if err != nil {
		t.Fatalf("reading the mark: %v", err)
	}
	return m, found
}

// launched starts one launch and answers its 200.
func (r *launchRig) launched(t *testing.T, bearer string, req identitywire.LaunchRequest) identitywire.LaunchResponse {
	t.Helper()
	resp, body := r.post(t, bearer, req)
	var ans identitywire.LaunchResponse
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &ans) != nil || ans.Execution == "" {
		t.Fatalf("the launch is answered %d %s, want 200 with its execution", resp.StatusCode, body)
	}
	return ans
}

func (r *launchRig) recordOf(t *testing.T) identitywire.Record {
	t.Helper()
	rec, found, err := r.store.Get(context.Background(), r.slug, r.run)
	if err != nil || !found {
		t.Fatalf("reading the run's record: found %v err %v", found, err)
	}
	return rec
}

// grantSlip writes the slip this launcher was granted for the run.
func (r *launchRig) grantSlip(t *testing.T, id string) {
	t.Helper()
	sl := creds.Slip{ID: id, Owner: testLauncherSub, Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub},
		Slug: r.slug, Run: r.run, ExpectedAccount: ProfileJobAccount(testFirebase), MaxRuntime: time.Hour}
	if err := r.slips.Create(context.Background(), sl); err != nil {
		t.Fatalf("writing the slip: %v", err)
	}
}

func envOf(spec backend.LaunchSpec) map[string]string {
	out := map[string]string{}
	for _, kv := range spec.Env {
		k, v, _ := strings.Cut(kv, "=")
		out[k] = v
	}
	return out
}

func TestLaunchStartMustConsultServed(t *testing.T) {
	r := newLaunchRig(t)
	r.notServed(t, r.launcherToken(), r.ask())
	if len(r.be.launches()) != 0 {
		t.Fatal("a launch the flag held back started a job")
	}
	if _, found := r.mark(t); found {
		t.Error("a launch the flag held back wrote a mark")
	}
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
}

func TestLaunchWithoutAnIssuerIsNotServed(t *testing.T) {
	r := newLaunchRig(t, func(_ *svc, cfg *Config) { cfg.Identity.Signer = "" })
	r.served(t)
	// The probe and the start ask the same question.
	resp, body := r.post(t, r.launcherToken(), identitywire.LaunchRequest{Probe: true})
	if resp.StatusCode != StatusUnavailable || refusal(t, resp.StatusCode, body).Error != identitywire.RefusalNotServed {
		t.Errorf("a probe with no issuer is answered %d %s, want not_served", resp.StatusCode, body)
	}
	resp, body = r.post(t, r.launcherToken(), r.ask())
	if resp.StatusCode != StatusUnavailable || refusal(t, resp.StatusCode, body).Error != identitywire.RefusalNotServed {
		t.Errorf("a launch with no issuer is answered %d %s, want not_served", resp.StatusCode, body)
	}
	if len(r.be.launches()) != 0 {
		t.Error("a launch with no issuer started a job")
	}
}

func TestLaunchWithoutABackendOrAddressIsNotServed(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"a backend":  func(c *Config) { c.Backend = nil },
		"an address": func(c *Config) { c.BaseURL = "" },
	} {
		r := newLaunchRig(t, func(_ *svc, cfg *Config) { mutate(cfg) })
		r.served(t)
		resp, body := r.post(t, r.launcherToken(), identitywire.LaunchRequest{Probe: true})
		if resp.StatusCode != StatusUnavailable {
			t.Errorf("a probe with no %s is answered %d %s, want not_served", name, resp.StatusCode, body)
		}
		r.notServed(t, r.launcherToken(), r.ask())
	}
}

func TestLaunchBuildsTodaysEnv(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	a := r.ask()
	a.Services = []string{"postgres", "redis"}
	r.grantSlip(t, "slip-1")
	a.Slip, a.PersonSlip = "slip-1", "handle-1"
	ans := r.launched(t, r.launcherToken(), a)
	specs := r.be.launches()
	if len(specs) != 1 {
		t.Fatalf("%d launches, want 1", len(specs))
	}
	spec := specs[0]
	if spec.Job != gcpJob(r) || spec.RunID != r.run || spec.Repo.Slug != r.slug || ans.Job != spec.Job {
		t.Errorf("the job is %q run %q slug %q answered %q, want the mapped job of this run", spec.Job, spec.RunID, spec.Repo.Slug, ans.Job)
	}
	env := envOf(spec)
	for k, want := range map[string]string{
		"FUGARO_CREDENTIALS_SERVICE_URL": testBaseURL, "FUGARO_PROVIDER_KEYS_SERVED": "1", "FUGARO_SLIP": "slip-1",
		"FUGARO_WORKSPACE_SLIP": "handle-1", "FUGARO_SERVICES": "postgres redis",
	} {
		if env[k] != want {
			t.Errorf("%s = %q, want %q", k, env[k], want)
		}
	}
	if env["FUGARO_IDENTITY_TICKET"] == "" {
		t.Error("the execution carries no ticket")
	}
	if _, review := env["FUGARO_REVIEW_JOB"]; review {
		t.Error("a coding run is marked a review")
	}
	r2 := newLaunchRig(t)
	r2.served(t)
	r2.putTask(`{"run_id":"` + r2.run + `","repo":"` + testRepoPath + `","title":"T","mode":"review","review_prs":[7]}`)
	r2.launched(t, r2.launcherToken(), r2.ask())
	if got := envOf(r2.be.launches()[0])["FUGARO_REVIEW_JOB"]; got != "1" {
		t.Errorf("a review run carries FUGARO_REVIEW_JOB=%q, want 1", got)
	}
	if rec := r2.recordOf(t); rec.Claims.Branch != "" || len(rec.Claims.PRs) != 1 || rec.Claims.Purpose != string(identitywire.PurposeReview) {
		t.Errorf("a review's claims: branch %q prs %v purpose %q, want no branch, its pull request, the review purpose", rec.Claims.Branch, rec.Claims.PRs, rec.Claims.Purpose)
	}
}

func gcpJob(r *launchRig) string { return gcp.ProfileJobName(r.profile, r.entry) }

// The job is started with the task ID's env and nothing a caller chose: no
// args, no secret env, and only the names LaunchEnvFor builds.
func TestLaunchSetsNoArgs(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	a := r.ask()
	a.Services = []string{"firebase"}
	r.grantSlip(t, "slip-1")
	a.Slip, a.PersonSlip = "slip-1", "handle-1"
	r.launched(t, r.launcherToken(), a)
	spec := r.be.launches()[0]
	if len(spec.SecretEnv) != 0 || spec.Docker {
		t.Errorf("secret env %v docker %v, want neither", spec.SecretEnv, spec.Docker)
	}
	allowed := map[string]bool{
		"FUGARO_CREDENTIALS_SERVICE_URL": true, "FUGARO_PROVIDER_KEYS_SERVED": true, "FUGARO_SLIP": true,
		"FUGARO_WORKSPACE_SLIP": true, "FUGARO_SERVICES": true, "FUGARO_REVIEW_JOB": true, "FUGARO_IDENTITY_TICKET": true,
	}
	for k := range envOf(spec) {
		if !allowed[k] {
			t.Errorf("the execution carries %s, a name no caller may choose", k)
		}
	}
	// The ask has no field that reaches the env but the closed ones.
	for _, body := range []string{`,"args":["x"]`, `,"env":{"A":"b"}`, `,"job":"fugaro-p-x"`} {
		valid := mustBody(t, r.ask())
		resp, _ := r.identityE2E.post(t, identitywire.LaunchPath, valid[:len(valid)-1]+body+"}", r.launcherToken())
		if resp.StatusCode != StatusRequestRefused {
			t.Errorf("%s is answered %d, want bad_ask", body, resp.StatusCode)
		}
	}
	if len(r.be.launches()) != 1 {
		t.Error("an ask with a caller's field started a job")
	}
}

func TestLaunchAddsNoSlack(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
	if got := r.be.launches()[0].Timeout; got != testAskRuntime {
		t.Errorf("the start carries %v, want the ask's %v: the backend adds its own slack", got, testAskRuntime)
	}
}

func TestLaunchTicketIsNotAnswered(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.be.failWith(nil)
	// A platform error that quotes the request it was given.
	r.be.hook = func(_ context.Context, spec backend.LaunchSpec) error {
		return fmt.Errorf("the platform quotes %v", spec.Env)
	}
	resp, body := r.post(t, r.launcherToken(), r.ask())
	ticket := envOf(r.be.launches()[0])["FUGARO_IDENTITY_TICKET"]
	if ticket == "" {
		t.Fatal("no ticket on the execution")
	}
	if resp.StatusCode != StatusUnavailable || refusal(t, resp.StatusCode, body).Error != identitywire.LaunchUnknown {
		t.Fatalf("an ambiguous start is answered %d %s, want unknown", resp.StatusCode, body)
	}
	if strings.Contains(string(body), ticket) {
		t.Error("the answer carries the ticket")
	}
	if strings.Contains(r.logs.String(), ticket) || strings.Contains(r.audit.String(), ticket) {
		t.Error("the ticket is in a log or an audit line")
	}
	if rec := r.recordOf(t); rec.TicketHash != identitywire.Digest(ticket) {
		t.Error("the record does not hold the digest of the ticket the execution carries")
	}
	// A success answers an execution and no ticket either.
	r.be.hook = nil
	resp, body = r.post(t, r.launcherToken(), r.ask())
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "FUGARO") || strings.Contains(string(body), envOf(r.be.launches()[1])["FUGARO_IDENTITY_TICKET"]) {
		t.Errorf("the success answer %d %s carries env or a ticket", resp.StatusCode, body)
	}
}

func TestLaunchedRedactsItsTicket(t *testing.T) {
	l := Launched{Ticket: "tkt-value-1", URL: "https://svc.example.invalid"}
	var logs strings.Builder
	slog.New(slog.NewTextHandler(&logs, nil)).Info("x", "l", l)
	for _, got := range []string{fmt.Sprint(l), fmt.Sprintf("%+v", l), fmt.Sprintf("%#v", l), fmt.Sprintf("%v", &l), logs.String()} {
		if strings.Contains(got, "tkt-value-1") {
			t.Errorf("%q carries the ticket", got)
		}
	}
}

func TestLaunchWritesTheLaunchedLine(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
	lines := r.lines(t)
	last := lines[len(lines)-1]
	reason, _ := last["reason"].(string)
	for _, want := range []string{r.slug, r.run[len(r.run)-4:], gcpJob(r)} {
		if !strings.Contains(reason, want) {
			t.Errorf("the launched line %q does not name %q", reason, want)
		}
	}
	if last["caller"] != testLauncherAccount || last["status"] != StatusOK {
		t.Errorf("the line names caller %v status %v", last["caller"], last["status"])
	}
	if strings.Contains(reason, envOf(r.be.launches()[0])["FUGARO_IDENTITY_TICKET"]) {
		t.Error("the line carries the ticket")
	}
}

func TestLaunchTwiceStartsOnce(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	r.answered(t, r.serviceAccountToken(testRosterSA), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	if n := len(r.be.launches()); n != 1 {
		t.Errorf("%d executions, want 1", n)
	}
	if m, _ := r.mark(t); m.State != launchStarted {
		t.Errorf("the mark is %q, want started", m.State)
	}
}

func TestLaunchTwoInterleavedPostsStartOne(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	entered, release := make(chan struct{}), make(chan struct{})
	r.be.hook = func(context.Context, backend.LaunchSpec) error {
		close(entered)
		<-release
		return nil
	}
	done := make(chan identitywire.LaunchResponse)
	go func() { done <- r.launched(t, r.launcherToken(), r.ask()) }()
	<-entered
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	close(release)
	<-done
	if n := len(r.be.launches()); n != 1 {
		t.Errorf("%d executions, want 1", n)
	}
}

func TestLaunchRefusedClearsTheMark(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.be.failWith(fmt.Errorf("refused: %w", backend.ErrRejected))
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchRejected)
	if _, found := r.mark(t); found {
		t.Fatal("a refused launch left its mark, so a corrected retry is refused as launched")
	}
	first := r.recordOf(t).TicketHash
	r.be.failWith(nil)
	r.launched(t, r.launcherToken(), r.ask())
	if r.recordOf(t).TicketHash == first {
		t.Error("the retry kept the first attempt's ticket")
	}
}

func TestLaunchAmbiguousRelaunchesOnce(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.be.failWith(errors.New("the connection dropped"))
	r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, identitywire.LaunchUnknown)
	if m, _ := r.mark(t); m.State != launchAmbiguous {
		t.Fatalf("the mark is %q, want ambiguous", m.State)
	}
	// Another caller meets a launched run, never a relaunch.
	r.answered(t, r.serviceAccountToken(testRosterSA), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	r.be.failWith(nil)
	r.launched(t, r.launcherToken(), r.ask())
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	if n := len(r.be.launches()); n != 2 {
		t.Errorf("%d start calls, want the first and one relaunch", n)
	}
}

func TestLaunchStartingWithinTheLeaseIsLaunched(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	if err := marksOf(t, r.store).CreateLaunchMark(context.Background(), r.slug, r.run, launchMark{Caller: testLauncherAccount, State: launchStarting, At: r.now, Nonce: "other"}); err != nil {
		t.Fatal(err)
	}
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	if len(r.be.launches()) != 0 {
		t.Error("a live POST's run was started again")
	}
}

func TestLaunchStartingPastTheLeaseIsTakenOver(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	stale := launchMark{Caller: testLauncherAccount, State: launchStarting, At: r.now.Add(-launchMarkLease - time.Second), Nonce: "dead"}
	if err := marksOf(t, r.store).CreateLaunchMark(context.Background(), r.slug, r.run, stale); err != nil {
		t.Fatal(err)
	}
	r.launched(t, r.launcherToken(), r.ask())
	if m, _ := r.mark(t); m.State != launchStarted || m.Nonce == "dead" {
		t.Errorf("the mark is %+v, want started under the takeover's nonce", m)
	}
}

func TestLaunchTakeoverByAnotherCallerIsLaunched(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	stale := launchMark{Caller: testLauncherAccount, State: launchAmbiguous, At: r.now, Nonce: "dead"}
	if err := marksOf(t, r.store).CreateLaunchMark(context.Background(), r.slug, r.run, stale); err != nil {
		t.Fatal(err)
	}
	r.answered(t, r.serviceAccountToken(testRosterSA), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	r.answered(t, r.launcherTokenOf(testOtherLauncher), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	if m, _ := r.mark(t); m.Nonce != "dead" || len(r.be.launches()) != 0 {
		t.Errorf("another caller took the mark over: %+v, %d starts", m, len(r.be.launches()))
	}
}

func TestLaunchTerminalWriteYieldsToATakeover(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	marks := marksOf(t, r.store)
	r.be.hook = func(ctx context.Context, _ backend.LaunchSpec) error {
		_, etag, _, err := marks.GetLaunchMark(ctx, r.slug, r.run)
		if err != nil {
			return err
		}
		return marks.UpdateLaunchMark(ctx, r.slug, r.run, etag, launchMark{Caller: testLauncherAccount, State: launchStarting, At: r.now, Nonce: "taker"})
	}
	r.launched(t, r.launcherToken(), r.ask())
	if m, _ := r.mark(t); m.Nonce != "taker" || m.State != launchStarting {
		t.Errorf("the mark is %+v: the terminal write overwrote a takeover", m)
	}
	// A refusal yields the same way, and never deletes what it does not own.
	r2 := newLaunchRig(t)
	r2.served(t)
	marks2 := marksOf(t, r2.store)
	r2.be.failWith(fmt.Errorf("refused: %w", backend.ErrRejected))
	r2.be.hook = func(ctx context.Context, _ backend.LaunchSpec) error {
		_, etag, _, _ := marks2.GetLaunchMark(ctx, r2.slug, r2.run)
		return marks2.UpdateLaunchMark(ctx, r2.slug, r2.run, etag, launchMark{Caller: testLauncherAccount, State: launchStarting, At: r2.now, Nonce: "taker"})
	}
	r2.answered(t, r2.launcherToken(), r2.ask(), StatusRequestRefused, identitywire.LaunchRejected)
	if m, found := r2.mark(t); !found || m.Nonce != "taker" {
		t.Errorf("a refusal deleted or rewrote a takeover's mark: %+v found %v", m, found)
	}
}

// A client that disconnects still gets the terminal write, and the start is not
// cancelled with it.
func TestLaunchDeadlineCoversThePost(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var startErr error
	r.be.hook = func(ctx context.Context, _ backend.LaunchSpec) error {
		close(entered)
		<-release
		startErr = ctx.Err()
		return nil
	}
	cctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		body := mustBody(t, r.ask())
		req, _ := http.NewRequestWithContext(cctx, http.MethodPost, r.http.URL+identitywire.LaunchPath, strings.NewReader(body))
		req.Header.Set("Content-Type", contentTypeJSON)
		req.Header.Set("Authorization", "Bearer "+r.launcherToken())
		if resp, err := r.http.Client().Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-entered
	cancel()
	<-done
	close(release)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if m, found := r.mark(t); found && m.State == launchStarted {
			break
		}
		if time.Now().After(deadline) {
			m, _ := r.mark(t)
			t.Fatalf("the mark is %q after the client left, want started", m.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if startErr != nil {
		t.Errorf("the start's context was cancelled with the client: %v", startErr)
	}
}

func TestLaunchPutLaunchFailure(t *testing.T) {
	ctx := context.Background()
	t.Run("a claimed record is a started launch", func(t *testing.T) {
		r := newLaunchRig(t)
		r.served(t)
		r.launched(t, r.launcherToken(), r.ask())
		// A later POST by the same caller after the mark was lost: the record is claimed.
		marks := marksOf(t, r.store)
		_, etag, _, _ := marks.GetLaunchMark(ctx, r.slug, r.run)
		if err := marks.DeleteLaunchMark(ctx, r.slug, r.run, etag); err != nil {
			t.Fatal(err)
		}
		rec := r.recordOf(t)
		if _, err := r.store.Claim(ctx, r.slug, r.run, identitywire.Claim{At: r.now, NonceHash: identitywire.Digest("n"), Account: rec.ExpectedAccount}); err != nil {
			t.Fatalf("claiming: %v", err)
		}
		r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
		if m, _ := r.mark(t); m.State != launchStarted {
			t.Errorf("the mark is %q, want started", m.State)
		}
		if n := len(r.be.launches()); n != 1 {
			t.Errorf("%d starts, want 1", n)
		}
	})
	t.Run("another caller's record is refused and its mark deleted", func(t *testing.T) {
		r := newLaunchRig(t)
		r.served(t)
		other := ticketRecord(testOtherLauncher)
		other.Claims.Slug, other.Claims.Run = budget.Key(r.slug), budget.Key(r.run)
		if err := r.store.Put(ctx, r.slug, r.run, other); err != nil {
			t.Fatal(err)
		}
		r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchNoScope)
		if _, found := r.mark(t); found {
			t.Error("a refused launch left its mark")
		}
		if len(r.be.launches()) != 0 {
			t.Error("a refused launch started a job")
		}
	})
	t.Run("an unreadable mark fails closed", func(t *testing.T) {
		r := newLaunchRig(t)
		r.served(t)
		p, _ := launchMarkPath(r.slug, r.run)
		r.db.Set(p, "not an object")
		r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, ErrorStateUnavailable)
		if len(r.be.launches()) != 0 {
			t.Error("an unreadable mark started a job")
		}
	})
	t.Run("a store that cannot write leaves nothing started", func(t *testing.T) {
		r := newLaunchRig(t)
		r.served(t)
		p, _ := issuancePath(r.slug, r.run)
		r.db.Deny(p)
		r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, ErrorStateUnavailable)
		if len(r.be.launches()) != 0 {
			t.Error("a record that could not be written started a job")
		}
		if m, found := r.mark(t); !found || m.State != launchStarting {
			t.Errorf("the mark is %+v found %v, want starting (relaunchable after the lease)", m, found)
		}
	})
}

func TestLaunchRecordNamesTheProfileJobAccount(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
	rec := r.recordOf(t)
	if rec.ExpectedAccount != ProfileJobAccount(testFirebase) {
		t.Errorf("the record's account is %q, want the profile-job account from the service's config", rec.ExpectedAccount)
	}
	if rec.Caller != testLauncherAccount || rec.Class != identitywire.ClassPerson || rec.Claims.ProfileJob != gcpJob(r) ||
		rec.Claims.Repo != testRepo || rec.Claims.RB != testLauncherAccount || rec.Claims.Branch != "fugaro/"+r.run {
		t.Errorf("the record %+v does not carry the run's own claims", rec)
	}
	if rec.Claims.FX.Before(r.now.Add(testAskRuntime)) {
		t.Errorf("the identity expires at %v, before the run can end", rec.Claims.FX)
	}
}

func TestTicketReissueAfterLaunchKeepsTheMarkAndStartsNothing(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
	before := len(r.lines(t))
	resp, body := r.identityE2E.post(t, identitywire.TicketPath, mustBody(t, r.identityE2E.ask()), r.launcherToken())
	if resp.StatusCode != StatusRequestRefused || refusal(t, resp.StatusCode, body).Error != identitywire.RefusalRecordTaken {
		t.Fatalf("a ticket re-ask is answered %d %s, want record_taken", resp.StatusCode, body)
	}
	if len(r.lines(t))-before != 1 {
		t.Error("the re-ask did not write one line")
	}
	if m, _ := r.mark(t); m.State != launchStarted || len(r.be.launches()) != 1 {
		t.Errorf("the mark is %q with %d starts", m.State, len(r.be.launches()))
	}
}

func TestLaunchMapsRejectedAndUnknown(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		typ    string
		msg    string
	}{
		{"a job nobody deployed", fmt.Errorf("x: %w: %w", backend.ErrNotFound, backend.ErrRejected), StatusRequestRefused, identitywire.LaunchNotDeployed, ""},
		{"a 400", fmt.Errorf("x: %w: %w", backend.ErrRejected, &googleapi.Error{Code: 400}), StatusRequestRefused, identitywire.LaunchRejected, ""},
		{"a 403", fmt.Errorf("x: %w: %w", backend.ErrRejected, &googleapi.Error{Code: 403}), StatusRequestRefused, identitywire.LaunchRejected, identitywire.LaunchRefusalMessage(identitywire.LaunchRejectedForbidden)},
		{"a 500", &googleapi.Error{Code: 500}, StatusUnavailable, identitywire.LaunchUnknown, ""},
		{"a timeout", context.DeadlineExceeded, StatusUnavailable, identitywire.LaunchUnknown, ""},
	}
	for _, c := range cases {
		r := newLaunchRig(t)
		r.served(t)
		r.be.failWith(c.err)
		r.answered(t, r.launcherToken(), r.ask(), c.status, c.typ)
		wantMark := launchAmbiguous
		if c.status == StatusRequestRefused {
			wantMark = ""
		}
		m, found := r.mark(t)
		if (wantMark == "") == found || (found && m.State != wantMark) {
			t.Errorf("%s: mark %+v found %v, want state %q", c.name, m, found, wantMark)
		}
	}
	r := newLaunchRig(t)
	r.served(t)
	r.be.failWith(fmt.Errorf("x: %w: %w", backend.ErrRejected, &googleapi.Error{Code: 403}))
	_, body := r.post(t, r.launcherToken(), r.ask())
	if got := refusal(t, StatusRequestRefused, body).Message; got != identitywire.LaunchRefusalMessage(identitywire.LaunchRejectedForbidden) {
		t.Errorf("a 403 is answered %q, want the fixed forbidden reason", got)
	}
}

func TestLaunchHonoursTheKillSwitches(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.kills.global = true
	r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, ErrorStateUnavailable)
	r.kills.global = false
	r.kills.repos = map[string]bool{r.slug: true}
	r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, ErrorStateUnavailable)
	r.kills.repos = map[string]bool{}
	r.kills.err = errors.New("unreadable")
	r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, ErrorStateUnavailable)
	if len(r.be.launches()) != 0 {
		t.Error("a stopped service started a job")
	}
	if _, found := r.mark(t); found {
		t.Error("a stopped service wrote a mark")
	}
	r.kills.err = nil
	r.launched(t, r.launcherToken(), r.ask())
}

func TestLaunchRefusesARunThatHasEnded(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.db.Set(budget.PathOutcome(budget.Day(r.now), r.slug, r.run), map[string]any{"status": "done"})
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchBadAsk)
	if len(r.be.launches()) != 0 {
		t.Error("a run that has ended was started")
	}
	if _, found := r.mark(t); found {
		t.Error("a refused launch left its mark")
	}
}

func TestLaunchRefusesAFollowUpBranchOfALaterRun(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.putTask(`{"run_id":"` + r.run + `","repo":"` + testRepoPath + `","title":"T","branch":"fugaro/29990101-000000-abcd"}`)
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchBadAsk)
}

// No typed refusal is a status the CLI reads as a door or an absent route.
func TestLaunchRefusalsAreNeverDoorStatuses(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed} {
		if status == StatusRequestRefused || status == StatusUnavailable {
			t.Fatal("the statuses a typed refusal uses are door statuses")
		}
	}
	r.be.failWith(fmt.Errorf("x: %w: %w", backend.ErrRejected, &googleapi.Error{Code: 404}))
	for _, c := range []struct{ err error }{{fmt.Errorf("x: %w: %w", backend.ErrNotFound, backend.ErrRejected)}, {errors.New("down")}, {nil}} {
		rr := newLaunchRig(t)
		rr.served(t)
		rr.be.failWith(c.err)
		resp, _ := rr.post(t, rr.launcherToken(), rr.ask())
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed:
			t.Errorf("a launch is answered %d, a status the CLI reads as a door or an absent route", resp.StatusCode)
		}
	}
}

// A refusal on a mark this POST took over cannot delete it: the attempt it took
// over may have started.
func TestLaunchRefusedTakeoverLeavesTheMarkAmbiguous(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	if err := marksOf(t, r.store).CreateLaunchMark(context.Background(), r.slug, r.run, launchMark{Caller: testLauncherAccount, State: launchAmbiguous, At: r.now, Nonce: "dead"}); err != nil {
		t.Fatal(err)
	}
	r.be.failWith(fmt.Errorf("refused: %w", backend.ErrRejected))
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchRejected)
	if m, found := r.mark(t); !found || m.State != launchAmbiguous {
		t.Errorf("the mark is %+v found %v, want ambiguous", m, found)
	}
}

const resumedRun = "20260101-000000-abcd"

// newResumeRig is a pause of resumedRun this run holds, a grant that holds it as
// the slip "slipresume", and the paused run's own record signed testOtherRepo,
// which the launcher may read.
func newResumeRig(t *testing.T) *launchRig {
	t.Helper()
	r := newLaunchRig(t, func(_ *svc, cfg *Config) {
		cfg.Identity.Scope.(orchestratedScope).pauses.(*pausesFake).held = map[string]bool{testSlug(t, testRepoPath) + " " + resumedRun: true}
	})
	r.served(t)
	r.grantRoles(t, scopeGrant(t, "user:"+testLauncherAccount, accesslib.RoleViewer, testOtherRepo))
	r.putPause(t, func(*creds.Pause) {})
	r.putPausedRecord(t, testOtherRepoPath)
	r.putResumeSlip(t, "slipresume", resumedRun)
	r.putResumeTask(resumedRun, testOtherRepoPath)
	return r
}

func (r *launchRig) grantRoles(t *testing.T, more ...accesslib.Grant) {
	t.Helper()
	doc, err := accesslib.Encode(append([]accesslib.Grant{scopeGrant(t, "user:"+testLauncherAccount, accesslib.RoleOperator, testRepo)}, more...))
	if err != nil {
		t.Fatal(err)
	}
	r.db.Set(accesslib.PathNode, json.RawMessage(doc))
}

func (r *launchRig) putPause(t *testing.T, mutate func(*creds.Pause)) {
	t.Helper()
	p := creds.Pause{Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub},
		ResumeAt: 1, Chain: resumedRun, ResumedBy: r.run}
	mutate(&p)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	r.db.Set(creds.PathPause(r.slug, resumedRun), json.RawMessage(raw))
}

func (r *launchRig) putPausedRecord(t *testing.T, repos ...string) {
	t.Helper()
	if err := r.store.Put(context.Background(), r.slug, resumedRun, identitywire.Record{
		Caller: testLauncherAccount, Class: identitywire.ClassPerson, At: r.now,
		Claims: token.Claims{Slug: r.slug, Run: resumedRun, Repo: testRepo, ContextRepos: repos},
	}); err != nil {
		t.Fatal(err)
	}
}

func (r *launchRig) putResumeSlip(t *testing.T, id, resumes string) {
	t.Helper()
	if err := r.slips.Create(context.Background(), creds.Slip{
		ID: id, Owner: testLauncherSub, Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub},
		Slug: r.slug, Run: r.run, ExpectedAccount: ProfileJobAccount(testFirebase), MaxRuntime: time.Hour, Resumes: resumes,
	}); err != nil {
		t.Fatal(err)
	}
}

func (r *launchRig) putResumeTask(resumes string, contexts ...string) {
	raw, _ := json.Marshal(map[string]any{"run_id": r.run, "repo": testRepoPath, "title": "T", "resumes": resumes, "context_repos": contexts})
	r.putTask(string(raw))
}

// resumeAsks are the two callers' asks of one resume, each with its grant.
func (r *launchRig) resumeAsks() map[string]struct {
	bearer string
	req    identitywire.LaunchRequest
} {
	person, daemon := r.ask(), r.ask()
	person.Slip, daemon.Slip = "slipresume", "slipresume"
	daemon.Resumes = resumedRun
	return map[string]struct {
		bearer string
		req    identitywire.LaunchRequest
	}{"a person": {r.launcherToken(), person}, "the orchestrator": {r.orchestratorToken(), daemon}}
}

// resumeRefused posts both callers' asks and holds each to resume_refused with
// nothing started.
func (r *launchRig) resumeRefused(t *testing.T) {
	t.Helper()
	for who, a := range r.resumeAsks() {
		t.Run(who, func(t *testing.T) {
			r.answered(t, a.bearer, a.req, StatusRequestRefused, identitywire.LaunchResumeRefused)
		})
	}
	r.nothingStarted(t)
}

func (r *launchRig) nothingStarted(t *testing.T) {
	t.Helper()
	if _, found := r.mark(t); found || len(r.be.launches()) != 0 {
		t.Errorf("a refused resume left a mark (%v) or started %d executions", found, len(r.be.launches()))
	}
	if _, found, err := r.store.Get(context.Background(), r.slug, r.run); err != nil || found {
		t.Errorf("a refused resume left a record: %v, %v", found, err)
	}
}

func TestAResumeCarriesItsPausedRunsContextRepos(t *testing.T) {
	for _, who := range []string{"a person", "the orchestrator"} {
		t.Run(who, func(t *testing.T) {
			r := newResumeRig(t)
			// The task asks for less, and pins it: the recorded list is signed.
			r.putPausedRecord(t, testOtherRepoPath, testRepoPath)
			r.putResumeTask(resumedRun, testOtherRepoPath+"@"+strings.Repeat("a", 40))
			a := r.resumeAsks()[who]
			r.launched(t, a.bearer, a.req)
			if got, want := r.recordOf(t).Claims.ContextRepos, []string{testOtherRepoPath, testRepoPath}; !slices.Equal(got, want) {
				t.Errorf("the resume is signed %v, want the paused run's %v", got, want)
			}
		})
	}
}

func TestAResumeMayNotAddAContextRepo(t *testing.T) {
	r := newResumeRig(t)
	r.putResumeTask(resumedRun, testOtherRepoPath, testRepoPath)
	r.resumeRefused(t)
}

func TestAContextResumeWithNoGrantIsRefused(t *testing.T) {
	for name, mutate := range map[string]func(*creds.Pause){
		"held by nobody":     func(p *creds.Pause) { p.ResumedBy = "" },
		"held by another":    func(p *creds.Pause) { p.ResumedBy = "20260101-000000-ffff" },
		"cancelled":          func(p *creds.Pause) { p.Cancelled = true },
		"unreadable (chain)": func(p *creds.Pause) { p.Chain = "" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newResumeRig(t)
			r.putPause(t, mutate)
			r.resumeRefused(t)
		})
	}
}

func TestAResumeWhoseTaskNamesAnotherPauseIsRefused(t *testing.T) {
	for name, named := range map[string]string{"another pause": "20260101-000000-eeee", "none": ""} {
		t.Run(name, func(t *testing.T) {
			r := newResumeRig(t)
			r.putResumeTask(named, testOtherRepoPath)
			r.resumeRefused(t)
			r.putResumeTask(named)
			r.resumeRefused(t)
		})
	}
	t.Run("a slip of no pause", func(t *testing.T) {
		r := newResumeRig(t)
		r.putResumeSlip(t, "slipplain", "")
		a := r.ask()
		a.Slip = "slipplain"
		r.answered(t, r.launcherToken(), a, StatusRequestRefused, identitywire.LaunchResumeRefused)
		r.nothingStarted(t)
	})
	t.Run("an attempt whose task names a pause", func(t *testing.T) {
		r := newResumeRig(t)
		a := r.ask()
		a.Attempt = identitywire.AttemptID(r.orchestratorAttempt(t))
		r.putResumeTask(resumedRun)
		r.answered(t, r.orchestratorToken(), a, StatusRequestRefused, identitywire.LaunchNoScope)
		r.nothingStarted(t)
	})
}

// A 0.49.0 daemon asks with no slip and does not know resume_refused.
func TestAResumeWithNoSlipKeepsTodaysWord(t *testing.T) {
	r := newResumeRig(t)
	r.putPause(t, func(p *creds.Pause) { p.ResumedBy = "" })
	for _, a := range r.resumeAsks() {
		a.req.Slip = ""
		r.answered(t, a.bearer, a.req, StatusRequestRefused, identitywire.LaunchNoScope)
	}
	r.nothingStarted(t)
}

// A resume with no context repositories needs neither a grant nor a record, only
// a pause that stands.
func TestLaunchResumeWithNoContextReposIsSignedAsBefore(t *testing.T) {
	for _, who := range []string{"a person", "the orchestrator"} {
		for _, slip := range []string{"", "slipresume"} {
			t.Run(who+" "+slip, func(t *testing.T) {
				r := newResumeRig(t)
				if slip == "" {
					r.putPause(t, func(p *creds.Pause) { p.ResumedBy = "" })
				}
				r.db.Set(identitywire.PathRecord(r.slug, resumedRun), nil)
				r.putResumeTask(resumedRun)
				a := r.resumeAsks()[who]
				a.req.Slip = slip
				r.launched(t, a.bearer, a.req)
				if got := r.recordOf(t).Claims.ContextRepos; len(got) != 0 {
					t.Errorf("the resume is signed %v, want none", got)
				}
			})
		}
	}
}

// A service with no record store answers its own failure, and judges nothing.
func TestAResumeWithNoRecordStoreIsUnavailable(t *testing.T) {
	r := newResumeRig(t)
	r.server.cfg.Identity.Store = nil
	for _, a := range r.resumeAsks() {
		r.answered(t, a.bearer, a.req, StatusUnavailable, ErrorStateUnavailable)
	}
}

// The launch reads the pause again once its record is written: one that is
// cancelled, missing or unreadable starts nothing and leaves no record.
func TestALaunchOfACancelledPauseStartsNothing(t *testing.T) {
	for name, spoil := range map[string]func(*testing.T, *launchRig){
		"cancelled":  func(t *testing.T, r *launchRig) { r.putPause(t, func(p *creds.Pause) { p.Cancelled = true }) },
		"missing":    func(_ *testing.T, r *launchRig) { r.db.Set(creds.PathPause(r.slug, resumedRun), nil) },
		"unreadable": func(t *testing.T, r *launchRig) { r.putPause(t, func(p *creds.Pause) { p.Chain = "" }) },
	} {
		for _, slip := range []string{"", "slipresume"} {
			t.Run(name+" "+slip, func(t *testing.T) {
				r := newResumeRig(t)
				r.putResumeTask(resumedRun)
				spoil(t, r)
				word := identitywire.LaunchNoScope
				if slip != "" {
					word = identitywire.LaunchResumeRefused
				}
				for _, a := range r.resumeAsks() {
					a.req.Slip = slip
					r.answered(t, a.bearer, a.req, StatusRequestRefused, word)
				}
				r.nothingStarted(t)
			})
		}
	}
	t.Run("a retry of an ambiguous start", func(t *testing.T) {
		r := newResumeRig(t)
		r.putResumeTask(resumedRun)
		a := r.resumeAsks()["a person"]
		r.be.failWith(errors.New("the platform did not answer"))
		r.answered(t, a.bearer, a.req, StatusUnavailable, identitywire.LaunchUnknown)
		r.putPause(t, func(p *creds.Pause) { p.Cancelled = true })
		r.answered(t, a.bearer, a.req, StatusRequestRefused, identitywire.LaunchResumeRefused)
		// The first start may exist, so its mark stays ambiguous.
		if m, _ := r.mark(t); m.State != launchAmbiguous || len(r.be.launches()) != 1 {
			t.Errorf("the mark is %+v after %d starts, want ambiguous and 1", m, len(r.be.launches()))
		}
		if _, found, err := r.store.Get(context.Background(), r.slug, r.run); err != nil || found {
			t.Errorf("the refused retry left a record: %v, %v", found, err)
		}
	})
	t.Run("a newer launch's record is kept", func(t *testing.T) {
		r := newResumeRig(t)
		r.putResumeTask(resumedRun)
		a := r.resumeAsks()["a person"]
		newer := identitywire.Digest("a-newer-ticket")
		r.server.cfg.Slips = &steppedPauses{RTDBStore: r.slips, before: func() {
			rec, _, err := r.store.Get(context.Background(), r.slug, r.run)
			if err != nil {
				t.Error(err)
			}
			rec.TicketHash = newer
			r.db.Set(identitywire.PathRecord(r.slug, r.run), rec)
			r.putPause(t, func(p *creds.Pause) { p.Cancelled = true })
		}}
		r.answered(t, a.bearer, a.req, StatusRequestRefused, identitywire.LaunchResumeRefused)
		if got := r.recordOf(t).TicketHash; got != newer {
			t.Errorf("the record's ticket is %q, want the newer launch's", got)
		}
	})
}

func TestAResumeLosesARepoTheProjectDropped(t *testing.T) {
	r := newResumeRig(t)
	r.db.Set(projectpolicy.PathShared(), json.RawMessage(testPolicyDocAllowRepos(`["`+testRepo+`"]`, `"default": {"allow_repos": ["`+testRepo+`"]}`)))
	r.policy.shared = decodeTestPolicy(t, testPolicyDocAllowRepos(`["`+testRepo+`"]`, `"default": {"allow_repos": ["`+testRepo+`"]}`))
	r.resumeRefused(t)
}

// The person's own viewer role is asked again; the orchestrator holds none to ask.
func TestAResumeOfAPersonWhoLostTheViewerRoleIsRefused(t *testing.T) {
	r := newResumeRig(t)
	r.grantRoles(t)
	asks := r.resumeAsks()
	r.answered(t, asks["a person"].bearer, asks["a person"].req, StatusRequestRefused, identitywire.LaunchResumeRefused)
	r.nothingStarted(t)
	r.launched(t, asks["the orchestrator"].bearer, asks["the orchestrator"].req)
}

func TestAResumeWithNoRecordIsRefused(t *testing.T) {
	for name, node := range map[string]any{"missing": nil, "unreadable": json.RawMessage(`{"not_a_field":1}`)} {
		t.Run(name, func(t *testing.T) {
			r := newResumeRig(t)
			r.db.Set(identitywire.PathRecord(r.slug, resumedRun), node)
			r.resumeRefused(t)
		})
	}
}

// failedPauses is a pause store whose database does not answer.
type failedPauses struct{ *creds.RTDBStore }

func (failedPauses) Pause(_ context.Context, _, run string) (creds.Pause, bool, error) {
	return creds.Pause{}, false, fmt.Errorf("creds: reading the pause of run %q: %w", run, &rtdb.Error{Op: "GET", Path: "pauses", Status: http.StatusServiceUnavailable})
}

type failedRecords struct{ IssuanceStore }

func (failedRecords) Get(context.Context, string, string) (identitywire.Record, bool, error) {
	return identitywire.Record{}, false, &identitywire.StoreError{Path: "issuance", Err: &rtdb.Error{Op: "GET", Path: "issuance"}}
}

// A database that did not answer has not judged the resume: an ask with a slip
// hears that. One with none is a 0.49.0 daemon's, which would keep a claim and a
// task for that answer, so it hears the refusal it knows.
func TestAFailedReadIsNotARefusedResume(t *testing.T) {
	for name, fail := range map[string]func(*launchRig){
		"the pause":                 func(r *launchRig) { r.server.cfg.Slips = failedPauses{r.slips} },
		"the pause, at the start":   func(r *launchRig) { r.putResumeTask(resumedRun); r.server.cfg.Slips = failedPauses{r.slips} },
		"the paused run's own node": func(r *launchRig) { r.server.cfg.Identity.Store = failedRecords{r.server.cfg.Identity.Store} },
	} {
		for who := range newResumeRig(t).resumeAsks() {
			for _, slip := range []string{"slipresume", ""} {
				t.Run(name+" "+who+" "+slip, func(t *testing.T) {
					r := newResumeRig(t)
					fail(r)
					a := r.resumeAsks()[who]
					a.req.Slip = slip
					if slip == "" {
						r.answered(t, a.bearer, a.req, StatusRequestRefused, identitywire.LaunchNoScope)
					} else {
						r.answered(t, a.bearer, a.req, StatusUnavailable, ErrorStateUnavailable)
					}
					r.nothingStarted(t)
				})
			}
		}
	}
}

func TestAnAttemptStillReadsNoContextRepo(t *testing.T) {
	for _, resumes := range []string{"", resumedRun} {
		r := newResumeRig(t)
		a := r.ask()
		a.Attempt = identitywire.AttemptID(r.orchestratorAttempt(t))
		r.putResumeTask(resumes, testOtherRepoPath)
		r.answered(t, r.orchestratorToken(), a, StatusRequestRefused, identitywire.LaunchNoScope)
		r.nothingStarted(t)
	}
}

// The ticket route does not serve a resume's context repositories yet.
func TestATicketAskWithResumesAndContextIsRefused(t *testing.T) {
	r := newResumeRig(t)
	a := r.identityE2E.ask()
	a.Resumes, a.ContextRepos = resumedRun, []string{testOtherRepoPath}
	for bearer, want := range map[string]string{
		r.launcherToken():     identitywire.RefusalIdentityRefused,
		r.orchestratorToken(): identitywire.RefusalNoLaunchScope,
	} {
		resp, body := r.identityE2E.post(t, identitywire.TicketPath, mustBody(t, a), bearer)
		if resp.StatusCode == http.StatusOK || refusal(t, resp.StatusCode, body).Error != want {
			t.Errorf("the ticket ask is answered %d %s, want %s", resp.StatusCode, body, want)
		}
	}
	r.nothingStarted(t)
}

func TestLaunchBranchOnlyForImplementingModes(t *testing.T) {
	const id = "20260101-000000-ab12"
	for mode, want := range map[string]string{"": "fugaro/" + id, recipe.ModeImplement: "fugaro/" + id,
		recipe.ModeReview: "", recipe.ModeArtifact: "", recipe.ModeEvaluate: ""} {
		if got, ok := launchBranch(task.Spec{RunID: id, Mode: mode}); !ok || got != want {
			t.Errorf("mode %q: launchBranch = %q, %v, want %q", mode, got, ok, want)
		}
		// A run_branch is only an implementing run's.
		rb := "fugaro/" + id + "--x"
		if got, ok := launchBranch(task.Spec{RunID: id, Mode: mode, RunBranch: rb}); ok != (want != "") {
			t.Errorf("mode %q: launchBranch with run_branch = %q, %v", mode, got, ok)
		}
	}
}

// A retry pushes the failed run's branch, under its own later run ID.
func TestLaunchBranchOfARetryIsTheFailedRuns(t *testing.T) {
	const first = "fugaro/20260101-000000-ab12"
	spec := task.Spec{RunID: "20260101-010000-cd34", Branch: first, PR: 12, PreviousRun: "20260101-000000-ab12"}
	if got, ok := launchBranch(spec); !ok || got != first {
		t.Errorf("launchBranch = %q, %v, want %q", got, ok, first)
	}
}
