package runner_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob"
	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const (
	bkSignerEmail = "fugaro-token-signer@aurora-fp.iam.gserviceaccount.com"
	// bkAPIKey is the web API key the fake identity toolkit accepts: the
	// harness's own database key, so the key the run's environment names and
	// the key the fake takes are one string and not two literals that agree.
	bkAPIKey = testutil.BudgetAPIKey
	bkRB     = "dev@example.invalid"
)

// bkHeartbeatEvery is the fixture's session cadence. It is the registry's beat
// and, since the runner's keep-warm request reads the session's own interval
// (slipBeatEvery), the run's too -- so a test about either reads this number
// rather than the 15 s a real run keeps.
const bkHeartbeatEvery = 30 * time.Millisecond

// bk is a run against the budget backend's fakes: a database seeded as
// fugaro update --firebase-project leaves it, Firebase Auth, a credentials
// service stand-in answering the run's claim, and the identity the run runs
// on.
type bk struct {
	*gw
	tb     *testing.T
	db     *gcpfake.RTDB
	iam    *gcpfake.IAMCredentials
	itk    *gcpfake.IdentityToolkit
	bucket *blobx.Bucket
	// auths counts the git credential requests the fixture's provider has
	// received (countAuths). Nil until a test — admissionRun always does —
	// installs the counter.
	auths *int

	mu sync.Mutex
	// claim is the token the claim route is answered with, and claims is how
	// many claims the service stand-in has answered: the run's identity is
	// taken once, and what the fixture's tests read is the service's own
	// account of it and not the run's.
	claim  string
	claims int
	// trust answers the run's question who holds a Fugaro role, trustAsks is
	// what each asked; nil is a service without that route.
	trust     func(ids []string) anthropicfake.Reply
	trustAsks [][]string
	served    int
	// script is the fake's own scripted replies, kept so a test that makes
	// this fixture's run an unswitched one can hand them back to the fake
	// (unswitched).
	script  []anthropicfake.Reply
	secrets []string
	// tier is the tier the stand-in service settles a scripted call by: B (money
	// the run paid) unless the run is a subscription one (oauthBK), whose calls
	// are the plan's and notional.
	tier string
}

// newBK is newGW with the backend: RTDB caps are $20 per run, $60 per
// repository day and $150 per project day, the largest lease $5, and the
// project's mode is mode.
func newBK(t *testing.T, cfg, mode, capUSD string, script ...anthropicfake.Reply) *bk {
	t.Helper()
	g := newGW(t, cfg, mode, capUSD, script...)
	return attachBackend(t, g, mode)
}

func attachBackend(t *testing.T, g *gw, mode string) *bk {
	t.Helper()
	if g.budget == nil {
		t.Fatal("attachBackend needs a harness whose job carries a budget database (newHarnessFiles, testutil.NewBudget): a body that asked for none (noBudget) is a run with no database for it to attach")
	}
	b := &bk{gw: g, tb: t}
	// The harness's own database, not a second one: the address the run's
	// environment carries (g.budget, testutil.NewBudget) is the address this
	// run is pointed at, so a test seeds and reads the one database the run
	// wrote into.
	b.db = g.budget.DB
	b.iam = gcpfake.NewIAMCredentials(t)
	b.iam.AddSigner(bkSignerEmail)
	b.itk = gcpfake.NewIdentityToolkit(t, b.iam, g.budget.APIKey, "aurora-fp")
	b.db.Set("fugaro/project", "aurora")
	b.db.Set(budget.PathMode, mode)
	micros := func(v budget.Micros) *budget.Micros { return &v }
	b.db.Set(budget.PathLimits, budget.Limits{MaxReserveMicros: micros(5_000_000)})
	b.db.Set(budget.PathCapsGlobal, budget.GlobalCaps{DailyMicros: micros(150_000_000), PerRunMicros: micros(20_000_000)})
	b.db.Set(budget.PathCapsRepo(repoSlug), budget.RepoCaps{DailyMicros: micros(60_000_000), PerRunMicros: micros(20_000_000), Repo: "acme/app"})
	// The published policy a profile job needs: the marker the owner's rules
	// deploy, and the node (fixtureJobPolicy) that names the profile the run's
	// job is and admits the fixture's repository. A test about another node
	// publishes its own over it (policyRun, admissionRunCfg, publishPolicy).
	b.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	b.db.Set(projectpolicy.PathShared(), json.RawMessage(fixtureJobPolicy))
	b.bucket = withBucket(g.harness)
	// A project job's clone URL is computed from the policy (cloneURL) and not
	// read from the job's environment (FUGARO_REMOTE stops being read on a
	// project job), so the fixture makes the URL the run will compute resolve
	// into its own bare repository — the same make-local every profile-job test
	// does for itself (projectHost).
	projectHost(t, b)
	// A run whose job carries an identity is a job run, and its job names the
	// installation's credentials service: `fugaro exec` is a local invocation
	// that claims nothing and is handed no service address at all (D149), so
	// the harness's own local coordinates are replaced here
	// (cascade_notional_test.go's newCascade, the same fields).
	//
	// The service this run claims its identity at is the fixture's own
	// upstream: a job whose environment names the service is a *switched*
	// repository's job (B2.2, F30), so its model calls go to that address
	// too, and one host answering both the claim and the model calls is
	// exactly what a real run of a switched repository meets. That is why
	// Deps.GatewayUpstream -- the plain test redirect an *unswitched* run's
	// upstream is given -- is cleared, and why the scripted answers carry the
	// two headers a served call is settled by (servedAnswer).
	//
	// A harness that already names a service of its own keeps it: newCascade
	// points the run at the fixture's upstream itself, and a vertex run's
	// address is the one thing its auth is handed (D3326) -- the claim then
	// travels that harness's own route to the fake, which is where these
	// answers are scripted.
	if g.up == "" && envValue(g.deps.Env, runner.CredentialsServiceURLEnv) == "" {
		// A harness with no upstream of its own gets the stand-in service: the
		// claim is answered there, and no model call is expected of it.
		fake, srv := anthropicfake.New(t)
		g.fake, g.up = fake, srv.URL
	}
	g.deps.Local = false
	g.deps.Project = "aurora"
	// The run is in a profile job (J5d-a): nothing places a per-repository job
	// any more, so the name the platform reports is fixtureProfileJob's, and
	// the project's published policy — which this fixture publishes below — is
	// what places it.
	g.deps.Execution = cloudRunExecution(fixtureProfileJob())
	g.deps.GatewayUpstream = ""
	if envValue(g.deps.Env, runner.CredentialsServiceURLEnv) == "" {
		g.deps.Env = append(g.deps.Env, runner.CredentialsServiceURLEnv+"="+g.up)
	}
	// The job's own Google ID token is what the claim presents, and a job reads
	// it from the metadata server. A harness that already stands one up keeps
	// its own answer (newCascade), so the token a test reads off a claim is the
	// one that harness's stand-in wrote.
	if envValue(g.deps.Env, runner.MetadataHostEnv) == "" {
		meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, jobIDTokenFixture)
		}))
		t.Cleanup(meta.Close)
		g.deps.Env = append(g.deps.Env, runner.MetadataHostEnv+"="+strings.TrimPrefix(meta.URL, "http://"))
	}
	script, n := g.fake.Script, 0
	b.script = script
	g.fake.Script = nil
	own := g.fake.Func
	g.fake.Func = func(r *http.Request, body []byte) anthropicfake.Reply {
		if rep, ok := b.claimRoute(t, r); ok {
			return rep
		}
		if r.URL.Path == creds.FollowUpTrustPath {
			return b.trustRoute(t, r, body)
		}
		if own != nil {
			// A harness that answers the model calls itself (newCascade) keeps
			// its answers: the claim above is the only route this adds.
			return own(r, body)
		}
		b.mu.Lock()
		i := n
		n++
		b.served++
		b.mu.Unlock()
		if i >= len(script) {
			t.Errorf("anthropicfake: unexpected request %d: %s %s", i, r.Method, r.URL)
			return anthropicfake.Error(http.StatusInternalServerError, "unexpected_request", "unexpected request")
		}
		return servedAnswerAt(script[i], b.tier)
	}
	g.deps.Backend = runner.Backend{
		RTDBURL: b.db.URL, APIKey: bkAPIKey,
		Tune: func(c *budget.Config) {
			c.IdentityURL, c.SecureTokenURL = b.itk.URL, b.itk.URL
			c.HeartbeatEvery, c.RetryEvery, c.CapRetryWait = bkHeartbeatEvery, 20*time.Millisecond, 30*time.Millisecond
			c.StaleBackoff, c.KillRestart = 2*time.Millisecond, 100*time.Millisecond
			c.StreamBackoffMin, c.StreamBackoffMax = 10*time.Millisecond, 50*time.Millisecond
			if c.Grace == 0 || c.Grace == budget.DefaultGrace {
				c.Grace = 600 * time.Millisecond
			}
			old := c.Register
			c.Register = func(s string) { b.mu.Lock(); b.secrets = append(b.secrets, s); b.mu.Unlock(); old(s) }
		},
	}
	b.mint(time.Now())
	b.ticket()
	return b
}

// claimRoute answers the run's claim when this is the claim route, and reports
// whether it was: the fixture's one account of what the service answered a
// claim with, so a test that replaces the fake's Func keeps this as its first
// arm and the run's identity is answered wherever the test's own route is what
// the fake does.
func (b *bk) claimRoute(t *testing.T, r *http.Request) (anthropicfake.Reply, bool) {
	t.Helper()
	if r.URL.Path != identitywire.ClaimPath {
		return anthropicfake.Reply{}, false
	}
	b.mu.Lock()
	b.claims++
	claim := b.claim
	b.mu.Unlock()
	return claimAnswer(t, claim), true
}

// trustRoute answers the run's question who holds a Fugaro role.
func (b *bk) trustRoute(t *testing.T, r *http.Request, body []byte) anthropicfake.Reply {
	t.Helper()
	var req creds.FollowUpTrustRequest
	if err := json.Unmarshal(body, &req); err != nil {
		t.Errorf("the trust question is %s: %v", body, err)
	}
	if r.Header.Get(gateway.HeaderRunIdentity) == "" || r.Header.Get(gateway.HeaderRunJob) == "" {
		t.Errorf("the trust question names no run: %v", r.Header)
	}
	b.mu.Lock()
	b.trustAsks = append(b.trustAsks, req.IDs)
	b.mu.Unlock()
	if b.trust == nil {
		return anthropicfake.Error(http.StatusNotFound, "not_found", "no such route")
	}
	return b.trust(req.IDs)
}

// unswitched makes the fixture's job one that names no credentials service:
// the shape an installation whose repository was never switched to one has
// (D147, B2.2). Its model calls are the job's own credential's and the
// fixture's fake upstream is where they go, exactly as they were before the
// switch, so a run of this shape claims nothing and nothing it is answered is
// settled by a tier.
func (b *bk) unswitched() {
	b.tb.Helper()
	b.deps.Env = filterEnv(b.deps.Env, runner.CredentialsServiceURLEnv)
	b.deps.GatewayUpstream = b.up
	b.fake.Func = nil
	b.fake.Script = b.script
}

// servedAnswer is one of the fixture's scripted replies as the credentials
// service answers it: tier B and the credential's name beside the model's own
// body (C1.16), so the call settles as money the run paid for -- the tier's own
// answer is what decides that, and a tier-A call is notional and settles
// nothing. A scripted reply that already names a tier keeps it.
func servedAnswer(rep anthropicfake.Reply) anthropicfake.Reply {
	return servedAnswerAt(rep, "")
}

// servedAnswerAt is servedAnswer with the tier the call settles by ("" is B).
func servedAnswerAt(rep anthropicfake.Reply, tier string) anthropicfake.Reply {
	if tier == "" {
		tier = gateway.TierB
	}
	h := rep.Header
	if h == nil {
		h = http.Header{}
	}
	if h.Get(gateway.HeaderTier) == "" {
		h.Set(gateway.HeaderTier, tier)
	}
	if h.Get(gateway.HeaderCredential) == "" {
		h.Set(gateway.HeaderCredential, bkCredential)
	}
	rep.Header = h
	return rep
}

// bkCredential is the name the service stand-in answers a served call with: a
// name of the contract's own shape and no credential of any kind.
const bkCredential = "fixture-shared-b"

// envOf is a lookup over a map, as BackendFromEnv takes one.
func envOf(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

// jobIDTokenFixture is what the fixture's metadata server answers: the job's
// own Google ID token, the one thing the claim presents beside the ticket
// (LM7). It is not a credential of any kind.
const jobIDTokenFixture = "fake-job-id-token-not-a-credential"

// bkTicket is the ticket the fixture's launcher was issued for the run. It is
// a fixture's own value and no credential of any kind.
const bkTicket = "fake-ticket-27d0b6a5-not-a-credential"

// mint gives the run the identity its claim is answered with, minted now: what
// a launcher of this release does at launch is ask the installation's
// credentials service for it, and the record the service reads is this one's
// claims (LM6, LM18).
func (b *bk) mint(at time.Time) {
	b.tb.Helper()
	b.mintSealed(repoSlug, runID, at)
}

// mintSealed gives the fixture's runs the identity for slug/run minted at at:
// the claims the service's record carries, which is what the run holds its own
// slug and run to.
func (b *bk) mintSealed(slug, run string, at time.Time) {
	b.tb.Helper()
	b.mu.Lock()
	b.claim = b.mintToken(slug, run, at)
	b.mu.Unlock()
}

// ticket puts the launch's ticket on the run, as a launcher of this release
// leaves it (Backend.Ticket and the execution variable it came from).
func (b *bk) ticket() {
	b.tb.Helper()
	b.deps.Backend.Ticket = bkTicket
	b.deps.Env = append(filterEnv(b.deps.Env, identitywire.TicketEnv), identitywire.TicketEnv+"="+bkTicket)
}

// noTicket clears both: a launch that left this run nothing to claim.
func (b *bk) noTicket() {
	b.deps.Backend.Ticket = ""
	b.deps.Env = filterEnv(b.deps.Env, identitywire.TicketEnv)
}

// claimToken is the token the stand-in answers a claim with: the identity the
// run's records carry.
func (b *bk) claimToken() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.claim
}

// claimCount is the number of claims the service stand-in answered: a run
// takes its identity once, whatever it does with it afterwards.
func (b *bk) claimCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.claims
}

// mintToken is slug/run's custom token, minted at at and left nowhere.
func (b *bk) mintToken(slug, run string, at time.Time) string {
	b.tb.Helper()
	signer, err := token.NewIAMSigner(bkSignerEmail, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.launcher"}), token.WithIAMEndpoint(b.iam.URL))
	if err != nil {
		b.tb.Fatal(err)
	}
	tok, err := token.MintAt(context.Background(), signer, token.Claims{Slug: slug, Run: run, FX: token.ExpiryFX(at, 3*time.Hour), FP: "aurora", RB: bkRB}, at)
	if err != nil {
		b.tb.Fatal(err)
	}
	return tok
}

// mintPlain is slug/run's custom token minted now, for a test that plants a
// plaintext object Fugaro itself never writes.
func mintPlain(t *testing.T, b *bk, slug, run string) string {
	t.Helper()
	return b.mintToken(slug, run, time.Now())
}

func (b *bk) registered() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.secrets...)
}

func (b *bk) num(path string) int64 {
	b.tb.Helper()
	switch v := b.db.Value(path).(type) {
	case nil:
		return 0
	case json.Number:
		n, _ := v.Int64()
		return n
	}
	b.tb.Fatalf("%s = %#v", path, b.db.Value(path))
	return 0
}

func (b *bk) day() int64 { return budget.Day(time.Now()) }

func (b *bk) runLeaf(leaf string) int64 { return b.num(budget.PathRun(repoSlug, runID) + "/" + leaf) }
func (b *bk) repoLeaf(leaf string) int64 {
	return b.num(budget.PathSpendRepo(b.day(), repoSlug) + "/" + leaf)
}
func (b *bk) globalLeaf(leaf string) int64 {
	return b.num(budget.PathSpendGlobal(b.day()) + "/" + leaf)
}

func (b *bk) outcome() map[string]any {
	m, _ := b.db.Value(budget.PathOutcome(b.day(), repoSlug, runID)).(map[string]any)
	return m
}

func (b *bk) entry() map[string]any {
	m, _ := b.db.Value(budget.PathAgent(repoSlug, runID)).(map[string]any)
	return m
}

// waitUntil polls cond.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// allObjects reads every object of the runs bucket.
func allObjects(t *testing.T, b *blob.Bucket) map[string]string {
	t.Helper()
	out := map[string]string{}
	it := b.List(nil)
	for {
		o, err := it.Next(context.Background())
		if err != nil {
			break
		}
		data, err := b.ReadAll(context.Background(), o.Key)
		if err != nil {
			t.Fatal(err)
		}
		out[o.Key] = string(data)
	}
	return out
}

func killSwitch(on bool) budget.Kill {
	return budget.Kill{On: on, By: "admin@example.invalid", Reason: "runaway spend", At: time.Now().UnixMilli()}
}

// stepWithKill commits work, then turns the switch on and blocks until the
// run stops the stage.
func killMidStage(db *gcpfake.RTDB, path string) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo partial > partial.txt && git add -A && git commit -qm partial")
		db.Set(path, killSwitch(true))
		<-ctx.Done()
		return agent.Result{CostUSD: 0.1}, ctx.Err()
	}
}

var _ = strings.Contains
var _ = testutil.Git

// upstream is how many model calls reached the fixture's upstream, the claim
// the run makes there first not among them.
func (b *bk) upstream() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.served
}

// claimed is how many claims the fixture's service has answered.
func (b *bk) claimed() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.claims
}
