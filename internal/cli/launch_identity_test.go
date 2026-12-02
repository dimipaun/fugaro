package cli

// A launch asks the installation's credentials service for its run's ticket
// (LM6 of docs/launcher-does-not-mint): these tests hold every way in to that
// ask, to R7's bridge, to the fix a refusal carries, to LM8's gate and to the
// resident service's own ask.
//
// The service is a TLS server and the URL the installation's config carries is
// its own, because the loader holds credentials_service.url to https with a
// host and nothing else: a test cannot point an installation at a plain server,
// and the config the launch reads is a real one. The transport that trusts this
// server's certificate is installed as the process's for the length of the test
// — the call's own client is built from http.DefaultTransport (slipClient) —
// and the identity mint is stubbed, because no test may run gcloud.
//
// The resident half is the one test that mints nothing at all: a container
// presents the token of the account it runs as, which it reads from the
// metadata server, so that test stands a stub metadata server up over the env
// var the mint reads (GCE_METADATA_HOST) and lets residentIdentity run for real.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const (
	// ticketValue is what the fixture's service issues where its ticket route
	// mints. It is one printable value within the bounds a run reads it back
	// under, and it is not a credential: nothing signs it and no running
	// installation would take one.
	ticketValue = "fake-ticket-not-a-real-credential-0000001"
	// ticketIdentity is what the stubbed mint answers: the launcher's own
	// Google ID token as this test has it. It is not a credential either.
	ticketIdentity = "fake-launcher-identity-not-a-real-credential"
	// residentTicketIdentity is what the stub metadata server answers: the
	// token of the account the resident service runs as. Neither is it.
	residentTicketIdentity = "fake-resident-service-identity-not-a-real-credential"
	// ticketRun is the run these tests launch.
	ticketRun = "20261124-090000-abcd"
)

// releaseIdentity is a base image whose runner knows the identity claim
// (identitySince): the job image a launch that holds a ticket needs, and the
// image every launch of these tests but the gate's own must be built from
// (identityGate).
var releaseIdentity = "ghcr.io/dimipaun/fugaro-base:" + identitySince

// ticketAnswer is one route's answer: a status and a body. A status of zero is
// a 200.
type ticketAnswer struct {
	Status int
	Body   string
}

// ticketAsked is one call the service received: the path, the credential it was
// presented and the body it carried.
type ticketAsked struct {
	Path, Authorization, Body string
}

// launchService is an installation's credentials service as a launch test has
// it.
type launchService struct {
	*httptest.Server
	answers map[string]ticketAnswer
	// onAsk, when set, answers a call from the ask itself and not from the
	// path's table: a route whose answer depends on what the caller sent. The
	// strict decoder of a service of the release behind refuses the body field
	// by field, and the body the launcher actually built is the only way to
	// state that answer. It answers EVERY call, unknown paths included, and
	// falls back to the table when it is nil.
	onAsk func(ticketAsked) ticketAnswer

	mu    sync.Mutex
	calls []ticketAsked
}

// newLaunchService starts one and returns it. A route the answers do not name
// is answered 404, which is what a service of the release behind answers an
// unknown path — C1 pins that answer as R7's third trigger, so the zero answers
// map is a service with no ticket route at all.
func newLaunchService(t *testing.T, answers map[string]ticketAnswer) *launchService {
	t.Helper()
	s := &launchService{answers: answers}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)

	prev := http.DefaultTransport
	http.DefaultTransport = s.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = prev })
	return s
}

// serviceURL is the address this installation's config carries for the service:
// the same server, over the https the loader holds the block to.
func (s *launchService) serviceURL() string {
	return strings.Replace(s.URL, "http://", "https://", 1)
}

func (s *launchService) asked() []ticketAsked {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ticketAsked(nil), s.calls...)
}

func (s *launchService) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	asked := ticketAsked{Path: r.URL.Path, Authorization: r.Header.Get("Authorization"), Body: string(body)}
	s.mu.Lock()
	s.calls = append(s.calls, asked)
	ans, known := s.answers[r.URL.Path]
	onAsk := s.onAsk
	s.mu.Unlock()
	if onAsk != nil {
		ans = onAsk(asked)
	} else if !known {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if ans.Status != 0 {
		w.WriteHeader(ans.Status)
	}
	_, _ = io.WriteString(w, ans.Body)
}

// ticketAnswers is what the service answers where its ticket route mints.
func ticketAnswers(expires time.Time) map[string]ticketAnswer {
	return map[string]ticketAnswer{
		identitywire.TicketPath: {Body: `{"ticket":"` + ticketValue + `","expires_at":"` + expires.UTC().Format(time.RFC3339) + `"}`},
	}
}

// ticketNotServed is the service's own answer for a revision whose identity
// half is not configured (R7's second trigger).
var ticketNotServed = ticketAnswer{Status: http.StatusServiceUnavailable, Body: `{"error":"` + identitywire.RefusalNotServed + `"}`}

// ticketRefused is the answer of a service that admits the caller and refuses
// the ask itself.
var ticketRefused = ticketAnswer{Status: http.StatusForbidden, Body: `{"error":"` + identitywire.RefusalIdentityRefused + `"}`}

// ticketAskOf reads one recorded call as this contract's ask.
func ticketAskOf(t *testing.T, a ticketAsked) identitywire.TicketRequest {
	t.Helper()
	var req identitywire.TicketRequest
	if err := json.Unmarshal([]byte(a.Body), &req); err != nil {
		t.Fatalf("the ask the service received is not this contract's: %v (%q)", err, a.Body)
	}
	return req
}

// ticketLaunchRig is one launch on an installation whose config names a
// credentials service.
type ticketLaunchRig struct {
	f    *launchBudgetFixture
	svc  *launchService
	env  *cloudEnv
	spec *task.Spec
	// minted is how many times the launch minted the identity it presents, and
	// waits is the waits it made between the attempts of an ask nothing
	// answered.
	minted int
	waits  []time.Duration
}

// ticketWorld builds one launch's world: the installation, its job image named
// by the build record at base, and the credentials service at url — with svc
// standing there where the test has a server of its own, and nil where the
// answer is something else (an address nothing answers, an installation with no
// service at all). url is "" for an installation whose config carries no block,
// which is R7's first trigger.
//
// A url comes with the repository's own half of the switch, because a launch
// asks the issuer only where the run it starts is handed the address
// (executionServesTheService): the block alone is an installation that carries
// the service and does not serve this repository, which is the launch
// TestLaunchSignsLocallyWhereTheServiceDoesNotServeTheRun builds for itself.
func ticketWorld(t *testing.T, base, url string, svc *launchService) *ticketLaunchRig {
	t.Helper()
	f := newLaunchBudget(t, "enforce")
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", base)
	r := &ticketLaunchRig{f: f, svc: svc}
	if url == "" {
		// R7's first answer, and now a refusal of the launch: the fixture's
		// own installation carries a service, so this world takes it away.
		f.noCredentialsService(t)
	} else {
		f.appendConfig(t, "credentials_service:\n  url: "+url+"\n")
		markRepoCredentialsServiceReady(t, f.cloudFixture)
	}
	prevIdentity, prevSleep, prevSelf := launchIdentity, ticketSleep, selfCommand
	prevAsk := launchAskTicket
	launchAskTicket = func(ctx context.Context, i *launchIssuer, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		return i.askRetry(ctx, req)
	}
	launchIdentity = func(context.Context, string) (personMint, error) {
		r.minted++
		return personMint{Token: ticketIdentity}, nil
	}
	ticketSleep = func(_ context.Context, d time.Duration) error {
		r.waits = append(r.waits, d)
		return nil
	}
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() {
		launchIdentity, ticketSleep, selfCommand, launchAskTicket = prevIdentity, prevSleep, prevSelf, prevAsk
	})
	r.env = fileEnv(t, f.cloudFixture)
	r.spec = raceSpec(t, r.env)
	return r
}

// servedTicketWorld is ticketWorld over a service this test stands up, with the
// installation pointed at it.
func servedTicketWorld(t *testing.T, base string, answers map[string]ticketAnswer) *ticketLaunchRig {
	t.Helper()
	svc := newLaunchService(t, answers)
	return ticketWorld(t, base, svc.serviceURL(), svc)
}

// launch runs the fixture's launch and answers the environment its execution
// was handed.
func (r *ticketLaunchRig) launch(t *testing.T) (map[string]string, error) {
	t.Helper()
	var atLaunch map[string]string
	r.f.run.OnRun = func(c gcpfake.RunCall) { atLaunch = c.Env }
	_, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now())
	return atLaunch, err
}

// bucketObjects is every object in the fixture's runs bucket but the ones its
// setup seeds (the build record, the project layer, the run's task): what a launch
// writes there is the run's own records, and nothing else — the sealed token
// object went with the local mint (LM18).
func bucketObjects(t *testing.T, f *cloudFixture) []string {
	t.Helper()
	var objs []string
	for _, o := range bucketTree(t, filepath.Join(f.dir, "runs")) {
		if strings.HasPrefix(o, "/builds/") || o == "/fugaro/project.json" || o == "/fugaro/config.yaml" || strings.HasSuffix(o, "/task.json") || strings.HasSuffix(o, "/launching") {
			continue
		}
		objs = append(objs, o)
	}
	return objs
}

// ticketLaunchRecord is the run's launch record and whether one exists, which
// is the write R5's order is about.
func ticketLaunchRecord(t *testing.T, env *cloudEnv, run string) (*runstore.Launch, bool) {
	t.Helper()
	l, err := runstore.Open(env.bucket.Bucket, appSlug, run).ReadLaunch(context.Background())
	return l, err == nil
}

// TestLaunchAsksTheIssuerAndSignsNothing: a launch on an installation whose
// credentials service serves the ticket route asks it, presents the launcher's
// own identity, sends the contract's ask built from the run's own parts, puts
// the ticket on the execution under the variable the run claims it by, and
// writes nothing else at all — with this machine's own signer never asked for a
// token.
func TestLaunchAsksTheIssuerAndSignsNothing(t *testing.T) {
	r := servedTicketWorld(t, releaseIdentity, ticketAnswers(time.Now().Add(30*time.Minute)))
	executed, err := r.launch(t)
	// The red step first, and before the error is judged: a launch that minted
	// locally has nothing to say about the rest of this test, and the one fact
	// that tells the two apart is this machine's own signer never being asked.
	if calls := r.f.iam.SignCalls(); len(calls) != 0 {
		t.Fatalf("the launch minted %d tokens with this machine's own signer (%v), want none: the run's identity is the service's ticket (LM6's red step)", len(calls), calls)
	}
	if err != nil {
		t.Fatalf("the launch the service serves a ticket for: %v", err)
	}

	asked := r.svc.asked()
	if len(asked) != 1 || asked[0].Path != identitywire.TicketPath {
		t.Fatalf("the service was asked %v, want the ticket route once", asked)
	}
	if asked[0].Authorization != "Bearer "+ticketIdentity {
		t.Fatalf("the ask was presented %q, want this launcher's own Google ID token", asked[0].Authorization)
	}
	req := ticketAskOf(t, asked[0])
	if req.Slug != appSlug || req.Run != r.spec.RunID {
		t.Fatalf("the ask names %s/%s, want the run this launch is starting (%s/%s)", req.Slug, req.Run, appSlug, r.spec.RunID)
	}
	if req.Account == "" || !strings.HasSuffix(req.Account, "@proj-1234.iam.gserviceaccount.com") {
		t.Fatalf("the ask names the account %q, want the job account this run's execution runs as", req.Account)
	}
	if req.Branch != "fugaro/"+r.spec.RunID {
		t.Fatalf("the ask names the branch %q, want the run's own fugaro/%s", req.Branch, r.spec.RunID)
	}
	if req.MaxRuntimeSeconds <= 0 {
		t.Fatalf("the ask asks for a runtime of %d seconds, want the window this run's job is bounded by", req.MaxRuntimeSeconds)
	}
	if req.Attempt != "" {
		t.Fatalf("the ask names the attempt %q, and a person's launch re-issues none (D3136)", req.Attempt)
	}
	if req.Job != "" {
		t.Fatalf("the ask names the job %q, and a Cloud Run launch creates no Batch job (R18)", req.Job)
	}

	if got := executed[identitywire.TicketEnv]; got != ticketValue {
		t.Fatalf("the execution carries %s=%q, want the ticket the service issued", identitywire.TicketEnv, got)
	}
	if objs := bucketObjects(t, r.f.cloudFixture); len(objs) != 1 || !strings.HasSuffix(objs[0], "/launch.json") {
		t.Fatalf("a launch that holds a ticket wrote %v, want the run's own launch record alone: the ticket is the whole of what the run's identity travels on (R7)", objs)
	}
	if _, ok := ticketLaunchRecord(t, r.env, r.spec.RunID); !ok {
		t.Fatal("the launch was not recorded at the run's own node")
	}
}

// TestLaunchAsksBeforeItWritesTheRun is R5: the ask is made before this launch
// takes its claim, before it writes anything that names the run id where another
// launcher reads, and before any object of the run exists.
func TestLaunchAsksBeforeItWritesTheRun(t *testing.T) {
	r := servedTicketWorld(t, releaseIdentity, ticketAnswers(time.Now().Add(30*time.Minute)))
	var askedAt, objectAt int
	var recordAt bool
	prev := launchHooks.beforeClaim
	launchHooks.beforeClaim = func() {
		askedAt = len(r.svc.asked())
		objectAt = len(bucketObjects(t, r.f.cloudFixture))
		_, recordAt = ticketLaunchRecord(t, r.env, r.spec.RunID)
	}
	t.Cleanup(func() { launchHooks.beforeClaim = prev })

	if _, err := r.launch(t); err != nil {
		t.Fatalf("the launch: %v", err)
	}
	if askedAt != 1 {
		t.Fatalf("the service had been asked %d time(s) by the moment the run's claim was taken, want the ask already made (R5)", askedAt)
	}
	if objectAt != 0 {
		t.Fatalf("%d object(s) of the run existed when the claim was taken, want none", objectAt)
	}
	if recordAt {
		t.Fatal("the run's launch record existed when the claim was taken, and the ask is what has to precede it (R5)")
	}
	if _, ok := ticketLaunchRecord(t, r.env, r.spec.RunID); !ok {
		t.Fatal("the launch was not recorded at the run's own node")
	}
}

// TestLaunchRefusesEveryAnswerThatIsNotATicket: every answer that leaves the
// launch holding no ticket refuses it — LM18 removed the local mint R7's three
// bridge answers used to fall back on. The three, and the service's own
// refusal, which names the code it answered with. Each refusal is before the
// run's claim, so nothing of the run is written and no execution is started.
func TestLaunchRefusesEveryAnswerThatIsNotATicket(t *testing.T) {
	cases := []struct {
		name string
		// answers is what the installation's service replies; a nil map means
		// the installation carries no service block at all (R7's first answer).
		answers map[string]ticketAnswer
		// noService is that installation, whose fix is the root applied with
		// the switch on.
		noService bool
		// want is the refusal's own sentence, in fragments.
		want []string
	}{
		{
			name:    "the service holds no issuer",
			answers: map[string]ticketAnswer{identitywire.TicketPath: ticketNotServed},
			want:    []string{"holds no issuer", identitywire.RefusalNotServed, "fugaro update"},
		},
		{
			name:    "the service is a release behind",
			answers: map[string]ticketAnswer{},
			want:    []string{"a release behind", "does not serve the ticket route", "fugaro update"},
		},
		{
			name:      "no service is configured",
			noService: true,
			want:      []string{"handed no credentials service address", "update --repo"},
		},
		{
			name:    "the service refuses the ask",
			answers: map[string]ticketAnswer{identitywire.TicketPath: ticketRefused},
			want:    []string{identitywire.RefusalIdentityRefused, "another launcher's record for the same run"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r *ticketLaunchRig
			if tc.noService {
				// An installation with no service block at all: R7's first
				// answer, and the one the loader holds to the block's absence.
				r = ticketWorld(t, releaseIdentity, "", nil)
			} else {
				r = servedTicketWorld(t, releaseIdentity, tc.answers)
			}
			executed, err := r.launch(t)
			if err == nil {
				t.Fatal("a launch that holds no ticket went through: its run would have no identity at all")
			}
			if got := ExitCode(err); got != ExitUserError {
				t.Fatalf("exit %d for %v, want %d: every one of these is a person's fix", got, err, ExitUserError)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("the refusal %q does not name %q", err, want)
				}
			}
			if n := len(r.f.iam.SignCalls()); n != 0 {
				t.Fatalf("a refused launch signed %d tokens locally, want none: this fugaro signs nothing itself (R7)", n)
			}
			if n := len(r.f.run.Executions()); n != 0 {
				t.Fatalf("a refused launch started %d execution(s)", n)
			}
			if executed != nil {
				t.Fatalf("a refused launch handed an execution an environment: %v", executed)
			}
			if objs := bucketObjects(t, r.f.cloudFixture); len(objs) != 0 {
				t.Fatalf("a refused launch wrote %v, want nothing of the run", objs)
			}
			if r.svc == nil {
				return
			}
			asked := r.svc.asked()
			if len(asked) != 1 || asked[0].Path != identitywire.TicketPath {
				t.Fatalf("the service was asked %v, want the ticket route once", asked)
			}
		})
	}
}

// TestLaunchRefusesWithTheFixWhenIssuerUnreachable: an installation whose
// service does not answer is not an installation without one. The launch makes
// a bounded retry (R1) and then fails with the reason and the fix — and it
// signs nothing, writes nothing and starts nothing on the way.
func TestLaunchRefusesWithTheFixWhenIssuerUnreachable(t *testing.T) {
	// The address is the installation's own and nothing answers it: the mint is
	// stubbed so that what fails is the call and not this machine's gcloud.
	r := ticketWorld(t, releaseIdentity, "https://127.0.0.1:1", nil)
	executed, err := r.launch(t)
	if err == nil {
		t.Fatal("a launch on an installation whose service does not answer went through")
	}
	if got := ExitCode(err); got != ExitRemoteError {
		t.Fatalf("exit %d for %v, want %d: a service that did not answer is not an operator's mistake", got, err, ExitRemoteError)
	}
	for _, want := range []string{"credentials service could not be reached", "fugaro doctor", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal %q does not name %q", err, want)
		}
	}
	// The retry is made and bounded: one attempt, then the waits ticketWaits
	// names (R1, thirty seconds in all).
	if len(r.waits) != len(ticketWaits) {
		t.Fatalf("the launch waited %v between its attempts, want the %d waits of a bounded retry", r.waits, len(ticketWaits))
	}
	if r.minted != len(ticketWaits)+1 {
		t.Fatalf("the launch minted the identity it presents %d time(s), want one per attempt (%d)", r.minted, len(ticketWaits)+1)
	}
	if n := len(r.f.iam.SignCalls()); n != 0 {
		t.Fatalf("an unreachable service signed %d tokens locally, want none: a retry that exhausted is not a bridge (R7)", n)
	}
	if n := len(r.f.run.Executions()); n != 0 {
		t.Fatalf("the launch started %d execution(s) with no ticket and no mint", n)
	}
	if executed != nil {
		t.Fatalf("the launch handed an execution an environment: %v", executed)
	}
	if objs := bucketObjects(t, r.f.cloudFixture); len(objs) != 0 {
		t.Fatalf("a refused launch wrote %v, want nothing of the run", objs)
	}
	if _, ok := ticketLaunchRecord(t, r.env, r.spec.RunID); ok {
		t.Fatal("a refused launch wrote the run's launch record")
	}
}

// TestLaunchRefusalNamesAnotherCallersRun: the one refusal a person acts on by
// launching something else — the run already holds an identity record this ask
// cannot take — is told with the fix, and it is a refusal and not a bridge.
func TestLaunchRefusalNamesAnotherCallersRun(t *testing.T) {
	r := servedTicketWorld(t, releaseIdentity, map[string]ticketAnswer{identitywire.TicketPath: ticketRefused})
	executed, err := r.launch(t)
	if err == nil {
		t.Fatal("a launch the service refused for the run's own record went through")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("exit %d for %v, want %d: the fix is a run id nobody holds", got, err, ExitUserError)
	}
	for _, want := range []string{identitywire.RefusalIdentityRefused, "another launcher's record for the same run", task.ShortRun(ticketRun), "fugaro doctor"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal %q does not name %q", err, want)
		}
	}
	if n := len(r.f.iam.SignCalls()); n != 0 {
		t.Fatalf("a refused ask signed %d tokens locally, want none", n)
	}
	if n := len(r.f.run.Executions()); n != 0 {
		t.Fatalf("a refused launch started %d execution(s)", n)
	}
	if executed != nil {
		t.Fatalf("a refused launch handed an execution an environment: %v", executed)
	}
}

// TestNotServedRefusesWithTheFix: an installation whose service is deployed
// with no issuer in its revision meets a release skew, and the refusal names it
// — with the one command that converges the two halves, and the diagnosis for a
// refusal that stays — rather than leaving whatever the ask answered in its
// place. Nothing is signed: the local mint is gone (LM18), and IAM is never
// asked.
func TestNotServedRefusesWithTheFix(t *testing.T) {
	r := servedTicketWorld(t, releaseIdentity, map[string]ticketAnswer{identitywire.TicketPath: ticketNotServed})
	r.f.iam.Refuse(403, "PERMISSION_DENIED", "IAM_PERMISSION_DENIED", "Permission 'iam.serviceAccounts.signJwt' denied")
	executed, err := r.launch(t)
	if err == nil {
		t.Fatal("a launch whose service issues no ticket went through")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("exit %d for %v, want %d", got, err, ExitUserError)
	}
	for _, want := range []string{"holds no issuer", identitywire.RefusalNotServed, "fugaro update", "fugaro doctor"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal %q does not name %q", err, want)
		}
	}
	if n := len(r.f.iam.SignCalls()); n != 0 {
		t.Fatalf("a launch that holds no ticket signed %d tokens locally, want none", n)
	}
	if n := len(r.f.run.Executions()); n != 0 {
		t.Fatalf("a refused launch started %d execution(s)", n)
	}
	if executed != nil {
		t.Fatalf("a refused launch handed an execution an environment: %v", executed)
	}
}

// TestLaunchWithATicketRefusesAnOlderImage: LM8's gate. A run that carries a
// ticket and no sealed object stops at bootstrap with no identity at all on a
// runner that does not know the claim, so the launch is refused — after the ask,
// because the ticket is what makes the gate apply (R7) and what a run on the
// bridge is not judged by.
func TestLaunchWithATicketRefusesAnOlderImage(t *testing.T) {
	// The fixture's own build record is a release older than the claim — one
	// below identitySince, and not the node's own release, which is newer than
	// the claim now the policy version moves with it (LM21).
	r := servedTicketWorld(t, "ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, identitySince, -1), ticketAnswers(time.Now().Add(30*time.Minute)))
	executed, err := r.launch(t)
	if err == nil {
		t.Fatal("a launch holding a ticket was admitted on a runner that knows no claim: it would stop at bootstrap with no identity")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("exit %d for %v, want %d: the fix is the operator's own fugaro update", got, err, ExitUserError)
	}
	for _, want := range []string{identitySince, "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal %q does not name %q", err, want)
		}
	}
	if asked := r.svc.asked(); len(asked) != 1 {
		t.Fatalf("the service was asked %v, want the ask made before the gate judges the image", asked)
	}
	if n := len(r.f.run.Executions()); n != 0 {
		t.Fatalf("a refused launch started %d execution(s)", n)
	}
	if _, ok := ticketLaunchRecord(t, r.env, r.spec.RunID); ok {
		t.Fatal("a refused launch wrote the run's launch record")
	}
	if executed != nil {
		t.Fatalf("a refused launch handed an execution an environment: %v", executed)
	}
}

// ticketMetadata is the stub metadata server a resident launch reads its own
// account's token from, and how many times it was read.
type ticketMetadata struct {
	mu    sync.Mutex
	reads int
}

// ticketMetadataServer stands in for the platform's metadata server over the
// env var the mint reads (buildIdentityToken's GCE_METADATA_HOST), so a test
// exercises residentIdentity for real without leaving the process.
func ticketMetadataServer(t *testing.T) *ticketMetadata {
	t.Helper()
	m := &ticketMetadata{}
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Metadata-Flavor") != "Google" || r.URL.Path != buildMetadataIdentityPath {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		m.mu.Lock()
		m.reads++
		m.mu.Unlock()
		_, _ = io.WriteString(w, residentTicketIdentity)
	}))
	t.Cleanup(svc.Close)
	t.Setenv(buildMetadataHostEnv, strings.TrimPrefix(svc.URL, "http://"))
	return m
}

// publishTicketShared writes the installation's shared config into the
// fixture's runs bucket: its credentials service's URL, and — on the
// repository the resident fixtures launch — the record saying whether that
// repository's root was applied with the service on. It is the document a
// container reads both halves of the switch out of, since the config such a
// service holds carries neither (orchestrator_serve.go). ready is that record:
// an apply that ran with the service on, or one that ran with it off and left
// the repository where it was.
//
// The document is the published shape the fleet's own tests use (validShared,
// which ParseShared holds to the registry, the region and the identity of the
// installation that wrote it), read back under the fixture's project name and
// with the runs bucket the anchor will look for: the fixture's config names one
// that is no installation's (`unused-bucket`), because its bucket is a
// directory and no build writes there.
func publishTicketShared(t *testing.T, f *cloudFixture, url string, ready bool) {
	t.Helper()
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(auroraShared(), "runs_bucket: fugaro-runs-proj-1234", "runs_bucket: "+lc.RunsBucketName(), 1)
	if doc == auroraShared() {
		t.Fatal("the published document no longer names the runs bucket this test rewrites")
	}
	const entry = "    aurora/edgeweb:"
	if !strings.Contains(doc, entry) {
		t.Fatal("the published document no longer carries the repository entry this test inserts beside")
	}
	record := "    acme/app: { provider: github, workflows: [web], credentials_service_ready: " + fmt.Sprintf("%t", ready) + " }\n"
	doc = strings.Replace(doc, entry, record+entry, 1)
	doc += "credentials_service: { url: " + url + " }\n"
	writeBucketFile(t, f, infra.SharedConfigObject, doc)
}

// TestResidentLauncherAsksTheIssuer: the resident service's own ask. A resident
// pass re-issues an attempt its node recorded, and its launch asks the
// installation's credentials service for that run's ticket with the attempt
// named (D3136), presenting the token of the account it runs as — the metadata
// server's, because a container holds no gcloud and no person — and reaching the
// service at the URL the installation published, which is the one fact its own
// config does not carry. The execution is handed that same address, because a
// ticket is claimed at the address and a run handed the ticket alone stops at
// bootstrap: the published record is what both halves are read from, the
// service's URL and this repository's record of the root applied with it on.
//
// Mutation (run, restored): read the block alone — the resident's own config,
// which is what the launch did before this fix — and it mints, which is the
// first assertion here.
func TestResidentLauncherAsksTheIssuer(t *testing.T) {
	f := newLauncherFixture(t)
	f.noCredentialsService(t)
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", releaseIdentity)
	svc := newLaunchService(t, ticketAnswers(time.Now().Add(30*time.Minute)))
	publishTicketShared(t, f.cloudFixture, svc.serviceURL(), true)
	meta := ticketMetadataServer(t)
	// The resident launcher presents its own account's token, which is the
	// metadata server's: the person's mint a command uses is never reached, and
	// a launch that fell back to it would fail here with no gcloud at all.
	prevMint, prevSelf, prevAsk := launchIdentity, selfCommand, launchAskTicket
	launchIdentity = func(context.Context, string) (personMint, error) {
		t.Error("a resident launch minted the launcher's own identity, and a container holds no gcloud and no person")
		return personMint{}, context.Canceled
	}
	selfCommand = func() string { return "fugaro" }
	// The resident's ask is the one under test, so it is the real one here.
	launchAskTicket = func(ctx context.Context, i *launchIssuer, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		return i.askRetry(ctx, req)
	}
	t.Cleanup(func() { launchIdentity, selfCommand, launchAskTicket = prevMint, prevSelf, prevAsk })

	const itemID = "p5-1d"
	spec := orchestrator.Spec{ItemID: itemID, Title: "the launcher half", Repo: "acme/app",
		Recipe: "standard", RigorTier: "medium", Brief: "Start the run the node recorded."}
	seedResidentRun(t, f, ticketRun, spec, "dana@example.com")
	state := orchestrator.State{Intents: []orchestrator.Intent{{
		ID: orchestrator.IntentID(itemID, 1), RunID: ticketRun,
	}}}
	pass := residentPass{launch: f.resident(t), state: state}
	var atLaunch map[string]string
	f.run.OnRun = func(c gcpfake.RunCall) { atLaunch = c.Env }

	got, err := pass.Launch(context.Background(), spec, ticketRun)
	if calls := f.iam.SignCalls(); len(calls) != 0 {
		t.Fatalf("the resident launch minted %d tokens with this machine's own signer (%v), want none: the run's identity is the service's ticket", len(calls), calls)
	}
	if err != nil {
		t.Fatalf("the resident launch the service serves a ticket for: %v", err)
	}
	if got != ticketRun {
		t.Fatalf("the resident launcher started %q for the run the node recorded as %q", got, ticketRun)
	}
	if meta.reads == 0 {
		t.Fatal("the resident launch presented no identity from the metadata server: a container has no person's mint")
	}
	asked := svc.asked()
	if len(asked) != 1 || asked[0].Path != identitywire.TicketPath {
		t.Fatalf("the service was asked %v, want the ticket route once", asked)
	}
	if asked[0].Authorization != "Bearer "+residentTicketIdentity {
		t.Fatalf("the resident ask was presented %q, want the token of the account the service runs as", asked[0].Authorization)
	}
	req := ticketAskOf(t, asked[0])
	if req.Attempt != identitywire.AttemptID(orchestrator.IntentID(itemID, 1)) {
		t.Fatalf("the ask names the attempt %q, want the attempt the node recorded (%s)", req.Attempt, orchestrator.IntentID(itemID, 1))
	}
	if len(req.ContextRepos) != 0 {
		t.Fatalf("an orchestrator's ask names the context repositories %v, and D3136 refuses one that names any", req.ContextRepos)
	}
	if req.Slug != appSlug || req.Run != ticketRun {
		t.Fatalf("the ask names %s/%s, want the run the node recorded (%s/%s)", req.Slug, req.Run, appSlug, ticketRun)
	}
	if got := atLaunch[identitywire.TicketEnv]; got != ticketValue {
		t.Fatalf("the execution carries %s=%q, want the ticket the service issued", identitywire.TicketEnv, got)
	}
	if got := atLaunch[envCredentialsServiceURL]; got != svc.serviceURL() {
		t.Fatalf("the execution carries %s=%q, want the address its run claims the ticket at (%s): a ticket with no address stops the run at bootstrap", envCredentialsServiceURL, got, svc.serviceURL())
	}
	if objs := bucketObjects(t, f.cloudFixture); len(objs) != 1 || !strings.HasSuffix(objs[0], "/launch.json") {
		t.Fatalf("a resident launch that holds a ticket wrote %v, want the run's own launch record alone", objs)
	}
}

// TestResidentLauncherRefusesWhereTheServiceDoesNotServeTheRun: the same
// installation — its service is published, so the resident reads a URL — and
// the published record says THIS repository's root was applied with the service
// off, so its job kept every mount it had and the execution would be handed no
// address to claim a ticket at. LM18 removed the local mint the resident used
// to fall back on: the pass refuses the launch, in the same sentence a person's
// launch of that repository meets, and asks the service nothing — this run is
// not one it can serve.
//
// Mutation (run, restored): judge the published service by its URL alone — the
// resident's own arm before this case existed — and the ask is reached: this
// test fails on the refusal it does not make, and on the ask the service
// records.
func TestResidentLauncherRefusesWhereTheServiceDoesNotServeTheRun(t *testing.T) {
	f := newLauncherFixture(t)
	f.noCredentialsService(t)
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", releaseIdentity)
	svc := newLaunchService(t, ticketAnswers(time.Now().Add(30*time.Minute)))
	publishTicketShared(t, f.cloudFixture, svc.serviceURL(), false)
	prevAsk, prevSelf := launchAskTicket, selfCommand
	launchAskTicket = func(ctx context.Context, i *launchIssuer, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		return i.askRetry(ctx, req)
	}
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { launchAskTicket, selfCommand = prevAsk, prevSelf })

	const itemID = "p5-1d"
	spec := orchestrator.Spec{ItemID: itemID, Title: "the launcher half", Repo: "acme/app",
		Recipe: "standard", RigorTier: "medium", Brief: "Start the run the node recorded."}
	seedResidentRun(t, f, ticketRun, spec, "dana@example.com")
	state := orchestrator.State{Intents: []orchestrator.Intent{{
		ID: orchestrator.IntentID(itemID, 1), RunID: ticketRun,
	}}}
	pass := residentPass{launch: f.resident(t), state: state}

	_, err := pass.Launch(context.Background(), spec, ticketRun)
	if err == nil {
		t.Fatal("a resident launch of a repository the switch holds off went through: its run would have no identity at all")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("exit %d for %v, want %d: the fix is the repository's own root applied with the switch on", got, err, ExitUserError)
	}
	for _, want := range []string{"handed no credentials service address", "update --repo"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal %q does not name %q", err, want)
		}
	}
	if asked := svc.asked(); len(asked) != 0 {
		t.Fatalf("the service was asked %v, and this run is handed no address to claim a ticket at", asked)
	}
	if n := len(f.iam.SignCalls()); n != 0 {
		t.Fatalf("a refused launch signed %d tokens locally, want none: this fugaro signs nothing itself", n)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("a refused launch started %d execution(s)", n)
	}
}

// TestLaunchRefusesWhereTheServiceDoesNotServeTheRun: the installation carries
// the service and the switch holds THIS repository off — its root was applied
// with the service off, or its agent.auth is one the service cannot serve under
// the node's mode — so the job kept every mount it had and the execution would
// be handed no address to claim a ticket at. LM18 removed the local mint the
// launch used to fall back on, so the launch refuses, naming the switch and the
// one command that applies it, and asks the service nothing: this run is not
// one that service serves.
//
// The config is built here rather than by ticketWorld, whose url switch turns
// the repository on: the pair a launch is judged by is the block AND the
// repository's own record.
//
// Mutation (run, restored): ask wherever the block exists — the gate this test
// is for, which is what the launch did before it — and the service is asked.
func TestLaunchRefusesWhereTheServiceDoesNotServeTheRun(t *testing.T) {
	r := ticketWorld(t, releaseIdentity, "", nil)
	svc := newLaunchService(t, ticketAnswers(time.Now().Add(30*time.Minute)))
	r.svc = svc
	// The block, and no switch-on record beside it, is the installation that
	// serves other repositories and not this one.
	r.f.appendConfig(t, "credentials_service:\n  url: "+svc.serviceURL()+"\n")
	r.env = fileEnv(t, r.f.cloudFixture)

	executed, err := r.launch(t)
	if err == nil {
		t.Fatal("a launch of a repository the switch holds off went through: its run would have no identity at all")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("exit %d for %v, want %d: the fix is the repository's own root applied with the switch on", got, err, ExitUserError)
	}
	for _, want := range []string{"handed no credentials service address", "update --repo"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal %q does not name %q", err, want)
		}
	}
	if asked := r.svc.asked(); len(asked) != 0 {
		t.Fatalf("the service was asked %v, and this run is handed no address to claim a ticket at", asked)
	}
	if n := len(r.f.iam.SignCalls()); n != 0 {
		t.Fatalf("a refused launch signed %d tokens locally, want none: this fugaro signs nothing itself", n)
	}
	if n := len(r.f.run.Executions()); n != 0 {
		t.Fatalf("a refused launch started %d execution(s)", n)
	}
	if executed != nil {
		t.Fatalf("a refused launch handed an execution an environment: %v", executed)
	}
	if objs := bucketObjects(t, r.f.cloudFixture); len(objs) != 0 {
		t.Fatalf("a refused launch wrote %v, want nothing of the run", objs)
	}
}

// TestTicketRedactRemovesTheTicket: ticketRedact is sealRedact's rule for the
// other secret a launch hands an execution — a backend error may quote the
// request it was given, and the ticket travels in that request — and the result
// still unwraps to the original (a refusal stays ErrRejected).
//
// Mutation (run, restored): make ticketRedact redact nothing — this test fails
// on the ticket it still carries.
func TestTicketRedactRemovesTheTicket(t *testing.T) {
	const value = "fake-ticket-not-a-real-credential-0000001"
	err := ticketRedact(fmt.Errorf("refused env=%s=%s: %w", identitywire.TicketEnv, value, backend.ErrRejected), &launchTicket{value: value})
	if strings.Contains(err.Error(), value) {
		t.Fatalf("the redacted error carries the ticket: %v", err)
	}
	if !errors.Is(err, backend.ErrRejected) {
		t.Fatalf("the redacted error lost its kind: %v", err)
	}
	if ticketRedact(nil, &launchTicket{value: value}) != nil {
		t.Fatal("a nil error is not nil after redaction")
	}
	plain := fmt.Errorf("refused: %w", backend.ErrRejected)
	if got := ticketRedact(plain, nil); got != plain {
		t.Fatalf("a launch with no ticket rewrote its error: %v", got)
	}
}

// TestTicketCarriesPurposeAndJob: the ask carries the three run-scope
// ingredients RS7 adds to it — the workflow the run implements, whether it
// codes or reviews, and the job the launcher landed it on — under the names
// C-RS reads them by, and the purpose follows the branch (F26): `fugaro run`
// asks for the code purpose, and every launch that names no branch — a review,
// an artifact and an evaluate launch alike — asks for the read-only one.
//
// The purpose is what the git token's permission set is chosen by (F5, F6), so
// an ask that named the code purpose for a launch that pushes no branch would
// be a run handed the write set of a branch it never pushes, and the service
// refuses that ask (internal/credsvc's signableClaims, token.Claims.ValidateAt).
//
// Red step, as the plan names it: the request has no purpose at all, and the
// first assertion below is what fails.
func TestTicketCarriesPurposeAndJob(t *testing.T) {
	r := servedTicketWorld(t, releaseIdentity, ticketAnswers(time.Now().Add(30*time.Minute)))
	if _, err := r.launch(t); err != nil {
		t.Fatalf("the launch the service serves a ticket for: %v", err)
	}
	asked := r.svc.asked()
	if len(asked) != 1 {
		t.Fatalf("the service was asked %v, want the ticket route once", asked)
	}
	req := ticketAskOf(t, asked[0])
	if req.Workflow != r.spec.Workflow {
		t.Errorf("the ask names the workflow %q, want the one the run's own task implements (%q): the workflow decides which declared secrets the run may fetch (F16)", req.Workflow, r.spec.Workflow)
	}
	if req.Purpose != identitywire.PurposeCode {
		t.Errorf("the ask names the purpose %q, and a coding launch is the one that pushes its branch: want %q", req.Purpose, identitywire.PurposeCode)
	}
	if req.ProfileJob != "" {
		t.Errorf("the ask names the profile job %q, and no launch of this release lands on one: a profile job is a name once J3 targets it (C-RS)", req.ProfileJob)
	}

	// The wire names, not the Go fields: these are the two sides' contract and
	// a field that does not marshal does not travel. An empty profile job is
	// written not at all, which is the shape the service reads as "the launcher
	// named none".
	var wire map[string]any
	if err := json.Unmarshal([]byte(asked[0].Body), &wire); err != nil {
		t.Fatalf("the ask is not the contract's JSON: %v (%q)", err, asked[0].Body)
	}
	if got, ok := wire["workflow"].(string); !ok || got != r.spec.Workflow {
		t.Errorf("the ask carries its workflow as %v, want %q under `workflow`", wire["workflow"], r.spec.Workflow)
	}
	if got, ok := wire["purpose"].(string); !ok || got != string(identitywire.PurposeCode) {
		t.Errorf("the ask carries its purpose as %v, want %q under `purpose`", wire["purpose"], identitywire.PurposeCode)
	}
	if _, ok := wire["profile_job"]; ok {
		t.Errorf("the ask carries `profile_job` while it names none: an absent claim is written not at all, and the service reads that as the launcher's own word that it landed the run on no profile job")
	}

	// The read-only arms. The spec is the launch's own, mutated one way at a
	// time, and the ask is built the way the launch builds it.
	account := "job@proj-1234.iam.gserviceaccount.com"
	for _, arm := range []struct {
		name string
		mut  func(*task.Spec)
	}{
		{"a review of pull requests", func(s *task.Spec) { s.ReviewPRs = []int{7} }},
		{"an artifact run", func(s *task.Spec) { s.Mode = recipe.ModeArtifact }},
		{"an evaluate run", func(s *task.Spec) { s.Mode = recipe.ModeEvaluate }},
	} {
		spec := *r.spec
		arm.mut(&spec)
		readOnly, err := r.env.launchTicketRequest(context.Background(), appSlug, &spec, account, nil, "")
		if err != nil {
			t.Fatalf("%s asks for no ticket: %v", arm.name, err)
		}
		if readOnly.Branch != "" {
			t.Fatalf("%s names the branch %q, and this arm is the read-only one", arm.name, readOnly.Branch)
		}
		if readOnly.Purpose != identitywire.PurposeReview {
			t.Errorf("%s asks for the purpose %q, want %q: a launch that names no branch pushes nothing, and the write set a coding run is answered with is not its to hold (F6)", arm.name, readOnly.Purpose, identitywire.PurposeReview)
		}
	}
}

// previousTicketAsk is TicketRequest as the release behind declares it (the
// shape before RS7): the three fields this release adds to the ask are not on
// it, and its route reads the body strictly, so it refuses an ask that carries
// them by the name of the first one it does not know. It is spelled here, in
// the test, and not built from the live type: what is being stated is what a
// service that was never updated does, and a struct that grew with the live
// one could not state it.
type previousTicketAsk struct {
	Slug              string                 `json:"slug"`
	Run               string                 `json:"run"`
	Account           string                 `json:"account"`
	Launcher          string                 `json:"launcher"`
	Branch            string                 `json:"branch,omitempty"`
	PullRequests      []int                  `json:"pull_requests,omitempty"`
	ContextRepos      []string               `json:"context_repos,omitempty"`
	MaxRuntimeSeconds int                    `json:"max_runtime_seconds"`
	Attempt           identitywire.AttemptID `json:"attempt,omitempty"`
	Resumes           string                 `json:"resumes,omitempty"`
	Job               identitywire.JobName   `json:"job,omitempty"`
}

// TestLaunchNamesTheUpdateWhenTheServiceDoesNotKnowTheAsk: the ask carries the
// run-scope ingredients RS7 adds, and a credentials service of the release
// behind decodes the ask strictly and knows none of them — so a CLI upgraded
// ahead of the installation is refused on every launch until `fugaro update`
// converges the two halves. The refusal says THAT, because the other sentence
// this code has is for a run whose record already names an identity, and a
// person sent to launch another run id would launch again and be refused
// again: no run id is what is wrong.
//
// The service here is the previous release's own shape, decoded with the same
// strict decoder its route uses, so the refusal is the one an installation
// whose service was never updated really answers with.
func TestLaunchNamesTheUpdateWhenTheServiceDoesNotKnowTheAsk(t *testing.T) {
	svc := newLaunchService(t, nil)
	svc.onAsk = func(a ticketAsked) ticketAnswer {
		var previous previousTicketAsk
		err := identitywire.DecodeStrict([]byte(a.Body), &previous)
		if err == nil {
			t.Fatalf("the ask is one the release behind reads, so this test states nothing: %s", a.Body)
		}
		body, merr := json.Marshal(credsvc.WireError{Error: identitywire.RefusalIdentityRefused, Message: "the ask is not one JSON object of this route's fields: " + err.Error()})
		if merr != nil {
			t.Fatal(merr)
		}
		return ticketAnswer{Status: http.StatusForbidden, Body: string(body)}
	}
	r := ticketWorld(t, releaseIdentity, svc.serviceURL(), svc)

	executed, err := r.launch(t)
	if err == nil {
		t.Fatal("a launch against a service that does not know the ask went through")
	}
	if !errors.Is(err, errLaunchTicketRefused) {
		t.Fatalf("the refusal is %v, want a refusal the operator acts on: a service of the release behind is not one of R7's three bridge answers", err)
	}
	asked := r.svc.asked()
	if len(asked) != 1 {
		t.Fatalf("the service was asked %v, want the ticket route once: a refusal is a decision and is never retried", asked)
	}
	// The ask really carries the ingredients, which is what the service did not
	// know: the strict refusal above is about these two and not about the run.
	req := ticketAskOf(t, asked[0])
	if req.Workflow != r.spec.Workflow || req.Purpose != identitywire.PurposeCode {
		t.Fatalf("the ask carries %q/%q, want the workflow and the purpose this launch names", req.Workflow, req.Purpose)
	}
	for _, want := range []string{"workflow", "newer than the service", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not name %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "Launch a new run") {
		t.Errorf("the refusal %q sends the person to another run id: no run id is what is wrong here", err)
	}
	// Nothing was signed locally (a refusal is not a bridge) and nothing was
	// started.
	if n := len(r.f.iam.SignCalls()); n != 0 {
		t.Fatalf("the launch signed %d tokens locally, want none: a refusal this shape is not one of R7's bridge answers", n)
	}
	if n := len(r.f.run.Executions()); n != 0 {
		t.Fatalf("the launch started %d execution(s) on a refusal", n)
	}
	if executed != nil {
		t.Fatalf("the launch handed an execution an environment: %v", executed)
	}
	if objs := bucketObjects(t, r.f.cloudFixture); len(objs) != 0 {
		t.Fatalf("a refused launch wrote %v, want nothing of the run", objs)
	}
}
