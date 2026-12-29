package cli

//fugaro:labels orchestrator

// The daemon's own identity at the installation's credentials service (F19, O2;
// orchestrator_identity.go): the account it mints as, the audience it mints
// for, the refusals a machine that cannot mint one gets, and the two callers
// that present the result — the label route (its own file's tests) and the
// merge mint a provider's ready and merge calls are made with (E10b).
//
// No test here runs a real gcloud or mints a real credential: the mint is a Go
// token source built from application-default credentials, and both seams it is
// built through (orchestratorDefaultCredentials and
// orchestratorImpersonatedIDToken) are replaced here. The machine's own
// credentials cannot be read by accident: TestMain points
// GOOGLE_APPLICATION_CREDENTIALS at a path that does not exist (main_test.go),
// and every test that does not need the gcloud seams forbids them.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// The installation these tests are about: a project, and the account the
// module creates in it, which is the one address the service's orchestrator
// class holds.
const (
	identityURL     = "https://fugaro-credentials-abc-uc.a.run.app"
	identityProject = "proj-1234"
	identityAccount = infra.OrchestratorAccountID + "@" + identityProject + ".iam.gserviceaccount.com"

	// identityADCToken and identityMintedToken are what the two seams hand the
	// mint: obviously fixtures, because a token is a credential and a literal
	// shaped like a real one is a defect whether or not it is one.
	identityADCToken    = "a-fixture-adc-access-token"
	identityMintedToken = "a-fixture-daemon-id-token"
)

// gcloudForbidden makes the daemon's gcloud process seams fail the test if the
// mint reaches them: the daemon mints in-process from application-default
// credentials, so it runs no gcloud and looks none up on PATH.
func gcloudForbidden(t *testing.T) {
	t.Helper()
	oldLookPath, oldRun := reviewGcloudLookPath, reviewGcloudRun
	reviewGcloudLookPath = func(string) (string, error) {
		t.Error("the daemon looked up gcloud on PATH: it mints from application-default credentials in-process")
		return "", errors.New("gcloud was looked up")
	}
	reviewGcloudRun = func(context.Context, ...string) ([]byte, error) {
		t.Error("the daemon ran gcloud: it mints from application-default credentials in-process")
		return nil, errors.New("gcloud was run")
	}
	t.Cleanup(func() { reviewGcloudLookPath, reviewGcloudRun = oldLookPath, oldRun })
}

// orchestratorMintStub replaces the two seams the mint's token source is built
// through: the application-default credentials lookup and impersonate's ID
// token source. It records how many times each was asked and the config the
// second was given, which is the whole of what the daemon's identity rests on.
type orchestratorMintStub struct {
	adcErr    error
	adcCalls  int
	cfgCalls  int
	cfg       impersonate.IDTokenConfig
	source    func(context.Context) oauth2.TokenSource
	sourceErr error
}

func (s *orchestratorMintStub) use(t *testing.T) *orchestratorMintStub {
	t.Helper()
	oldADC, oldImp := orchestratorDefaultCredentials, orchestratorImpersonatedIDToken
	orchestratorDefaultCredentials = func(context.Context, ...string) (*google.Credentials, error) {
		s.adcCalls++
		if s.adcErr != nil {
			return nil, s.adcErr
		}
		return &google.Credentials{TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: identityADCToken})}, nil
	}
	orchestratorImpersonatedIDToken = func(ctx context.Context, cfg impersonate.IDTokenConfig, _ ...option.ClientOption) (oauth2.TokenSource, error) {
		s.cfgCalls++
		s.cfg = cfg
		if s.sourceErr != nil {
			return nil, s.sourceErr
		}
		if s.source != nil {
			return s.source(ctx), nil
		}
		return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: identityMintedToken}), nil
	}
	t.Cleanup(func() { orchestratorDefaultCredentials, orchestratorImpersonatedIDToken = oldADC, oldImp })
	return s
}

// fixedTokenSource is a token source a test answers Token from, and it can be
// made to wait for a context: that is how the mint's deadline is measured
// without a network.
type fixedTokenSource struct {
	tok  *oauth2.Token
	err  error
	wait context.Context
}

func (s *fixedTokenSource) Token() (*oauth2.Token, error) {
	if s.wait != nil {
		<-s.wait.Done()
		return nil, s.wait.Err()
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.tok, nil
}

// TestOrchestratorIDTokenIsTheDaemonsOwnImpersonatedMint is the rule the whole
// path rests on: the token has to be the DAEMON's and not the operator's, and
// it has to be minted for the service's own URL — the audience the class checks
// (credsvc's VerifyOrchestrator) — which is what impersonate.IDTokenSource's
// TargetPrincipal and Audience give it, with IncludeEmail for the email claim an
// impersonated mint leaves out by default and the service looks the caller up
// by. It mints from the machine's application-default credentials, in-process:
// no gcloud is run and none is looked up.
func TestOrchestratorIDTokenIsTheDaemonsOwnImpersonatedMint(t *testing.T) {
	gcloudForbidden(t)
	s := (&orchestratorMintStub{source: func(ctx context.Context) oauth2.TokenSource {
		if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > reviewIdentityTimeout {
			t.Errorf("the token source was built with no deadline inside reviewIdentityTimeout (%v): %v, %v", reviewIdentityTimeout, dl, ok)
		}
		return &fixedTokenSource{tok: &oauth2.Token{AccessToken: "the-daemons-token"}}
	}}).use(t)
	id := orchestratorIdentity{account: identityAccount, url: identityURL}

	tok, err := orchestratorIDToken(context.Background(), id)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if tok != "the-daemons-token" {
		t.Errorf("the mint answered %q, want the trimmed token", tok)
	}
	if s.adcCalls != 1 {
		t.Errorf("the mint read application-default credentials %d times, want exactly once", s.adcCalls)
	}
	if s.cfgCalls != 1 {
		t.Errorf("the mint built %d token sources, want exactly one", s.cfgCalls)
	}
	want := impersonate.IDTokenConfig{Audience: identityURL, TargetPrincipal: identityAccount, IncludeEmail: true}
	if s.cfg.Audience != want.Audience || s.cfg.TargetPrincipal != want.TargetPrincipal || s.cfg.IncludeEmail != want.IncludeEmail || len(s.cfg.Delegates) != 0 {
		t.Errorf("the mint impersonated %+v, want %+v", s.cfg, want)
	}
}

// TestOrchestratorIDTokenRefusesWithoutAUsableCredential: every state in which
// the daemon cannot present its own identity is one refusal naming what to run,
// and none of them carries a value: the token is a credential.
//
// The impersonation refusal is the one that matters most here: this
// installation grants nobody the right to mint a token for its daemon account
// on purpose, so the refusal has to say which grant makes it work rather than
// leaving the operator with a daemon that labels nothing. A machine with no
// application-default credentials at all is a DIFFERENT refusal, and it is one
// line naming the one login that answers it.
//
// Mutation (run, restore): return the raw output where the checks refuse — a
// token that is not one header value reaches the service's Authorization
// header, which is the request a header-splitting value would corrupt.
func TestOrchestratorIDTokenRefusesWithoutAUsableCredential(t *testing.T) {
	id := orchestratorIdentity{account: identityAccount, url: identityURL}
	for _, tc := range []struct {
		name string
		stub *orchestratorMintStub
		want []string
	}{
		{"no application-default credentials", &orchestratorMintStub{adcErr: errors.New("no adc")},
			[]string{"application-default login"}},
		{"the impersonation is refused", &orchestratorMintStub{source: func(context.Context) oauth2.TokenSource {
			return &fixedTokenSource{err: errors.New("impersonate: status code 403: refused")}
		}}, []string{"could not be minted", identityAccount, "roles/iam.serviceAccountTokenCreator", "fugaro update", "application-default login"}},
		{"an empty answer", &orchestratorMintStub{source: func(context.Context) oauth2.TokenSource {
			return &fixedTokenSource{tok: &oauth2.Token{AccessToken: "  "}}
		}}, []string{"no usable token"}},
		{"an answer with a newline inside", &orchestratorMintStub{source: func(context.Context) oauth2.TokenSource {
			return &fixedTokenSource{tok: &oauth2.Token{AccessToken: "one\ntwo"}}
		}}, []string{"no usable token"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gcloudForbidden(t)
			tc.stub.use(t)
			tok, err := orchestratorIDToken(context.Background(), id)
			if ExitCode(err) != ExitUserError {
				t.Fatalf("mint = %q, %v, want a user error", tok, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			}
			if tok != "" {
				t.Errorf("the refused mint answered %q, want no token at all", tok)
			}
			if strings.Contains(err.Error(), "403") {
				t.Errorf("the refusal carries the impersonation's own words: %v", err)
			}
		})
	}

	// The no-application-default-credentials refusal is the one line a person
	// with no login reads, and it is short: what the daemon needs, and the one
	// command that gives it.
	t.Run("the no-credentials refusal is one short line", func(t *testing.T) {
		gcloudForbidden(t)
		(&orchestratorMintStub{adcErr: errors.New("no adc")}).use(t)
		_, err := orchestratorIDToken(context.Background(), id)
		if err == nil {
			t.Fatal("a machine with no application-default credentials answered no refusal")
		}
		if n := len(err.Error()); n > 140 {
			t.Errorf("the refusal is %d characters, want under 140: %q", n, err.Error())
		}
		if !strings.Contains(err.Error(), "`gcloud auth application-default login`") {
			t.Errorf("the refusal does not name the one command to run: %v", err)
		}
	})
}

// TestOrchestratorIDTokenRespectsTheContextDeadline: the mint is bounded by the
// caller's context and by reviewIdentityTimeout, and a source that never answers
// is refused rather than held. It is the property the gcloud child had when
// CommandContext killed it, kept for the in-process mint.
func TestOrchestratorIDTokenRespectsTheContextDeadline(t *testing.T) {
	gcloudForbidden(t)
	(&orchestratorMintStub{source: func(ctx context.Context) oauth2.TokenSource {
		return &fixedTokenSource{wait: ctx}
	}}).use(t)
	id := orchestratorIdentity{account: identityAccount, url: identityURL}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	tok, err := orchestratorIDToken(ctx, id)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("mint = %q, %v, want a user error", tok, err)
	}
	if tok != "" {
		t.Errorf("a mint that ran out of time answered %q", tok)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the mint held for %s after its context was done, want it to return at the deadline", elapsed)
	}
}

// TestOrchestratorIDTokenSourceBoundsTheRealImpersonationCall drives the REAL
// impersonate.IDTokenSource — the one orchestratorIDTokenSource builds — against
// a transport that never answers, and pins the two halves of the bound the
// library leaves to its caller: it builds its request with http.NewRequest and
// never applies the context it was handed (idtoken.go), so the mint's context
// has to be stamped onto the request, and the client's own Timeout stands as the
// backstop under that. The deadline test above measures the stub seam; this one
// measures the library, where deleting either half leaves the call unbounded and
// no other test green.
func TestOrchestratorIDTokenSourceBoundsTheRealImpersonationCall(t *testing.T) {
	gcloudForbidden(t)
	oldADC, oldImp, oldBase := orchestratorDefaultCredentials, orchestratorImpersonatedIDToken, orchestratorTransportBase
	orchestratorDefaultCredentials = func(context.Context, ...string) (*google.Credentials, error) {
		return &google.Credentials{TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: identityADCToken})}, nil
	}
	orchestratorImpersonatedIDToken = impersonate.IDTokenSource
	started := make(chan struct{})
	orchestratorTransportBase = blockingTransport{started: started}
	t.Cleanup(func() {
		orchestratorDefaultCredentials, orchestratorImpersonatedIDToken, orchestratorTransportBase = oldADC, oldImp, oldBase
	})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	src, err := orchestratorIDTokenSource(ctx, orchestratorIdentity{account: identityAccount, url: identityURL})
	if err != nil {
		t.Fatalf("building the impersonation source: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := src.Token(); done <- err }()
	select {
	case <-started:
	case <-time.After(reviewIdentityTimeout):
		t.Fatal("the impersonation call never reached the transport")
	}
	start := time.Now()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a call that never answered returned a token")
		}
		if elapsed := time.Since(start); elapsed > reviewIdentityTimeout/2 {
			t.Errorf("the call ran %s past its own context, want it stopped at the deadline", elapsed)
		}
	case <-time.After(reviewIdentityTimeout):
		t.Fatal("the impersonation call outlived reviewIdentityTimeout: the mint's context reaches no request and nothing bounds the client")
	}
}

// TestOrchestratorBaseClientPinsTheMintsTimeBound pins the one bound that does
// not depend on the transport honouring a context: impersonate builds its
// request with http.NewRequest, so a transport that ignored the request's
// context — a proxy, a middleware — would leave the call unbounded if this
// Timeout were zero, and a zero Timeout means no bound at all.
func TestOrchestratorBaseClientPinsTheMintsTimeBound(t *testing.T) {
	c := orchestratorBaseClient(context.Background(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: identityADCToken}), "")
	if c.Timeout != reviewIdentityTimeout {
		t.Fatalf("the mint's client has Timeout %v, want %v: it is the only bound left when nothing honours the request's context", c.Timeout, reviewIdentityTimeout)
	}
}

// blockingTransport never answers: it reports that the request arrived and then
// waits for the request's own context, which is the only thing that can stop it
// — what the library's request would do against an endpoint that never replies.
// A request whose context was never stamped waits for ever.
type blockingTransport struct{ started chan struct{} }

func (b blockingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-req.Context().Done()
	return nil, req.Context().Err()
}

// TestOrchestratorMintSendsTheQuotaProjectTheLibraryLeavesOff drives the REAL
// impersonate.IDTokenSource against a transport that records what it sends. The
// library's client comes in through option.WithHTTPClient, which htransport
// returns unchanged, so the X-Goog-User-Project header its own transport would
// have filled — from the client option, GOOGLE_CLOUD_QUOTA_PROJECT, or the ADC
// file's quota_project_id — never leaves, and iamcredentials refuses an
// end-user credential with no quota project in words that blame the operators'
// TokenCreator grant instead. The mint's own transport sets it, and this is the
// test that reads it off the request.
func TestOrchestratorMintSendsTheQuotaProjectTheLibraryLeavesOff(t *testing.T) {
	gcloudForbidden(t)
	for _, tc := range []struct {
		name    string
		account string
		adcJSON string
		env     string
		want    string
	}{
		{"the installation's project, over both others", identityAccount, `{"quota_project_id":"adc-quota"}`, "env-quota", identityProject},
		{"GOOGLE_CLOUD_QUOTA_PROJECT over the ADC file", "someone@example.com", `{"quota_project_id":"adc-quota"}`, "env-quota", "env-quota"},
		{"the ADC file's own quota_project_id", "someone@example.com", `{"quota_project_id":"adc-quota"}`, "", "adc-quota"},
		{"nothing to send, and so no header", "someone@example.com", `{}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldADC, oldImp, oldBase := orchestratorDefaultCredentials, orchestratorImpersonatedIDToken, orchestratorTransportBase
			orchestratorDefaultCredentials = func(context.Context, ...string) (*google.Credentials, error) {
				return &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: identityADCToken}),
					JSON:        []byte(tc.adcJSON),
				}, nil
			}
			orchestratorImpersonatedIDToken = impersonate.IDTokenSource
			rec := &mintHeaderTransport{token: identityMintedToken}
			orchestratorTransportBase = rec
			t.Cleanup(func() {
				orchestratorDefaultCredentials, orchestratorImpersonatedIDToken, orchestratorTransportBase = oldADC, oldImp, oldBase
			})
			t.Setenv(orchestratorQuotaProjectEnv, tc.env)

			src, err := orchestratorIDTokenSource(context.Background(), orchestratorIdentity{account: tc.account, url: identityURL})
			if err != nil {
				t.Fatalf("building the impersonation source: %v", err)
			}
			tok, err := src.Token()
			if err != nil {
				t.Fatalf("the impersonation call: %v", err)
			}
			if tok.AccessToken != identityMintedToken {
				t.Fatalf("the mint answered %q, want the token the transport sent", tok.AccessToken)
			}
			if got := rec.sent.Get(orchestratorQuotaProjectHeader); got != tc.want {
				t.Errorf("the mint sent X-Goog-User-Project %q, want %q: an end-user credential with no quota project is a call iamcredentials refuses", got, tc.want)
			}
		})
	}
}

// mintHeaderTransport answers the mint with a token and records the headers of
// the request the real impersonate library built, so a test reads what went on
// the wire with no network.
type mintHeaderTransport struct {
	token string
	sent  http.Header
}

func (r *mintHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.sent = req.Header.Clone()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"token":"` + r.token + `"}`)),
		Request:    req,
	}, nil
}

// TestOrchestratorIDTokenCachesNothingPastTheCallsOwnToken: the daemon asks the
// token source per call and holds no token of its own, so no call can present
// one the library has let expire. It is deliberately not a cache: a remembered
// token would be one presented until this code learned it was dead, and the
// library's source is already the one that knows the expiry.
func TestOrchestratorIDTokenCachesNothingPastTheCallsOwnToken(t *testing.T) {
	gcloudForbidden(t)
	s := (&orchestratorMintStub{}).use(t)
	id := orchestratorIdentity{account: identityAccount, url: identityURL}

	for i := 0; i < 2; i++ {
		if tok, err := orchestratorIDToken(context.Background(), id); err != nil || tok != identityMintedToken {
			t.Fatalf("mint %d = %q, %v, want the token", i, tok, err)
		}
	}
	if s.adcCalls != 2 || s.cfgCalls != 2 {
		t.Errorf("two calls read credentials %d times and built %d sources, want one of each per call: nothing is held between calls", s.adcCalls, s.cfgCalls)
	}
}

// holdOrchestratorWorkdir writes the installation workdir this machine holds
// for project: the installation root's own terraform.tfvars.json, with the
// resident orchestrator's block in it (held) or without it. It is written where
// `fugaro update` plans the root, which is where the daemon reads it
// (orchestratorBlockHeld), and the fixtures give every test an $XDG_STATE_HOME
// of its own, so this is one test's installation and no other's.
//
// Nothing else in the document matters to what these tests are about: the block
// is the installation's own statement that it opted in (infra.OrchestratorRecorded),
// and no reader of the identity reads a field inside it.
func holdOrchestratorWorkdir(t *testing.T, project string, held bool) {
	t.Helper()
	dir, err := infra.InstallationWorkdir(os.Getenv, project)
	if err != nil {
		t.Fatalf("the fixture's installation workdir: %v", err)
	}
	doc := map[string]any{"project": project}
	if held {
		doc[infra.OrchestratorKey] = map[string]any{
			"account_id":        infra.OrchestratorAccountID,
			"firebase_project":  "fp-2",
			"signer_account_id": infra.SignerAccountID,
			"service":           "fugaro-orchestrator",
			"image":             "ghcr.io/dimipaun/fugaro-base@sha256:0000000000000000000000000000000000000000000000000000000000000000",
			"rtdb_url":          "https://proj-1234.firebasedatabase.app",
			"scheduler_job":     "fugaro-orchestrator-tick",
			"scheduler_region":  "us-east5",
		}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := infra.WorkdirVarsPath(dir, "installation")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestOrchestratorIdentityOfIsTheInstallationsOwn records the two halves the
// daemon presents and where each comes from: the URL from the config
// `fugaro update` publishes it into, and the account from the project that
// config names — the same derivation `fugaro doctor`'s orchestrator-identity
// check makes, because the module's account ID is one literal — read ONLY where
// the installation's workdir carries the orchestrator block, because that is
// the record the account is created from and nothing else creates it. Either
// missing is an incomplete identity (`none`), and never a value guessed at.
func TestOrchestratorIdentityOfIsTheInstallationsOwn(t *testing.T) {
	svc := &localcfg.CredentialsService{URL: identityURL}
	for _, tc := range []struct {
		name string
		lc   *localcfg.Config
		held bool
		want orchestratorIdentity
	}{
		{"no config at all", nil, true, orchestratorIdentity{}},
		{"a project, a service and the block", &localcfg.Config{GCPProject: identityProject, CredentialsService: svc}, true,
			orchestratorIdentity{account: identityAccount, url: identityURL}},
		{"no project", &localcfg.Config{CredentialsService: svc}, true, orchestratorIdentity{url: identityURL}},
		{"no service", &localcfg.Config{GCPProject: identityProject}, true, orchestratorIdentity{account: identityAccount}},
		// The installation that names a service and holds no block: the account
		// is never composed (it would be one no project holds), so the identity
		// is incomplete — none — and the URL it does carry is a half no caller
		// presents on its own.
		{"no block", &localcfg.Config{GCPProject: identityProject, CredentialsService: svc}, false, orchestratorIdentity{url: identityURL}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holdOrchestratorWorkdir(t, identityProject, tc.held)
			got := orchestratorIdentityOf(tc.lc)
			if got != tc.want {
				t.Errorf("orchestratorIdentityOf = %+v, want %+v", got, tc.want)
			}
			if want := tc.want.account == "" || tc.want.url == ""; got.none() != want {
				t.Errorf("none() = %v for %+v, want %v", got.none(), got, want)
			}
		})
	}
}

// TestAnInstallationWithoutTheOrchestratorBlockGetsNoIdentity: the installation
// the local config describes and the installation the module built are two
// records, and this is the second one's own test. An installation that names a
// credentials service but whose workdir carries no orchestrator block has no
// daemon account — the module creates none without the block — so the daemon
// has no identity: it builds NO label seams at all (nothing to ask the route
// with, nothing to ask it about), it installs no merge mint on the providers
// its triage opens, and it runs the mint never.
//
// What that buys is the state a daemon on such an installation is in today, and
// it is why the identity is derived from the file rather than from the config's
// project alone: the account name composes just as well there as anywhere, and
// every cycle would then spend a gcloud impersonation of an address no project
// holds — a refusal or a timeout, once per repository per tick, for the life of
// the daemon, where before this identity existed there was silence.
func TestAnInstallationWithoutTheOrchestratorBlockGetsNoIdentity(t *testing.T) {
	f := newLabelFixture(t, labelPR(7, ""))
	f.openRun(t, labelRunA, 7)
	running := labelItem("wi-1", orchestrator.PhaseRunning, labelRunA, "forge-labels", 1)
	f.seed(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		Rev:           1,
		AgentID:       orchestratorTestID,
		Role:          orchestrator.RoleOrchestrator,
		WorkItems:     []orchestrator.WorkItem{running},
		Intents:       []orchestrator.Intent{labelAttempt(running, 1, labelRunA, "")},
	})
	d, out := f.daemon(t)
	// The fixture's installation has opted in; this is the one that has not.
	holdOrchestratorWorkdir(t, d.lc.GCPProject, false)

	if id := orchestratorIdentityOf(d.lc); !id.none() {
		t.Fatalf("an installation that holds no orchestrator block gave the daemon the identity %+v: the account it names is one the module creates on no installation", id)
	}
	if seams := orchestratorLabelSeams(d); seams.Labelers != nil || seams.PRs != nil || seams.Log != nil {
		t.Errorf("the daemon built label seams (%+v) for an installation with no daemon account: every call they make would be a mint for an address no project holds", seams)
	}

	// A whole cycle of the real tick, with a running item whose pull request is
	// open and labelled nothing: nothing is asked of the service, nothing of the
	// mint, and no line is written — a daemon that said something here would say
	// it again on every cycle, for ever.
	f.open(t, d)
	f.step(t, d)

	if len(f.mint.asked) != 0 {
		t.Errorf("the daemon minted %d times for an installation with no orchestrator block: the mint is a gcloud impersonation of an account that does not exist, and it would run once per repository per tick", len(f.mint.asked))
	}
	if calls := labelCalls(f.host); len(calls) != 0 {
		t.Errorf("the daemon called the label route %q for an installation with no daemon account", calls)
	}
	if lines := f.service.identities(); len(lines) != 0 {
		t.Errorf("the route was presented %q by a daemon with no identity", lines)
	}
	// The cycle's other noise is the triage's (this fixture records no GitHub
	// App ID, so it says so once), and what must not be in it is a line about
	// labels: with no seams the syncer never runs at all, where a daemon that
	// built them for an account no project holds would write its refusal once
	// per repository on every tick for ever.
	if got := out.String(); strings.Contains(strings.ToLower(got), "label") {
		t.Errorf("the daemon wrote %q: an installation with no orchestrator block is in this state for ever, and this is the per-tick line that must not exist", got)
	}
}

// TestAnInstallationWithoutTheOrchestratorBlockInstallsNoMergeMint: the other
// caller of the same identity (E10b, E16/D2049). The triage installs the
// service's gated mint on the providers it opens, and an installation with no
// daemon account has no mint to install: the provider keeps the credential it
// holds, and its merge refuses with ErrNoMergeMint rather than presenting a
// token the installation cannot mint.
func TestAnInstallationWithoutTheOrchestratorBlockInstallsNoMergeMint(t *testing.T) {
	withLabelIdentity(t)
	f := newLabelFixture(t)
	d, _ := f.daemon(t)
	holdOrchestratorWorkdir(t, d.lc.GCPProject, false)

	p := &mintRecordingProvider{}
	orchestratorUseMergeMint(p, d.env, labelRepo, orchestratorIdentityOf(d.lc))
	if p.mint != nil {
		t.Error("a provider took a merge mint on an installation whose daemon has no account to mint with")
	}
}

// TestOrchestratorIdentityTokenIsNilWithoutAService: an installation that
// cannot say which account the daemon is, or which service to present it to,
// gets no mint at all rather than one whose every call would be refused — the
// state every installation without a credentials service is in, and the reason
// a daemon there builds no label seams and installs no merge mint.
func TestOrchestratorIdentityTokenIsNilWithoutAService(t *testing.T) {
	gcloudForbidden(t)
	(&orchestratorMintStub{}).use(t)
	for _, id := range []orchestratorIdentity{
		{},
		{account: identityAccount},
		{url: identityURL},
	} {
		if tok := orchestratorIdentityToken(id); tok != nil {
			t.Errorf("orchestratorIdentityToken(%+v) is not nil: an incomplete identity would have a caller present a token no revision answers to", id)
		}
	}
	tok := orchestratorIdentityToken(orchestratorIdentity{account: identityAccount, url: identityURL})
	if tok == nil {
		t.Fatal("orchestratorIdentityToken is nil for a whole identity")
	}
	got, err := tok(context.Background())
	if err != nil || got != identityMintedToken {
		t.Errorf("the seam minted %q, %v, want the mint's own token", got, err)
	}
}

// TestTheDaemonMintsForItsOwnAccountAndAudience: the label route's whole path
// runs on the identity DERIVED from the installation's own records — the
// account of the config's project and the URL of the service it names — so a
// daemon that minted as somebody else, or for another service's audience, is a
// token the service refuses whoever presents it.
func TestTheDaemonMintsForItsOwnAccountAndAudience(t *testing.T) {
	f := newLabelFixture(t, labelPR(7, ""))
	f.openRun(t, labelRunA, 7)
	running := labelItem("wi-1", orchestrator.PhaseRunning, labelRunA, "forge-labels", 1)
	f.seed(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		Rev:           1,
		AgentID:       orchestratorTestID,
		Role:          orchestrator.RoleOrchestrator,
		WorkItems:     []orchestrator.WorkItem{running},
		Intents:       []orchestrator.Intent{labelAttempt(running, 1, labelRunA, "")},
	})
	d, _ := f.daemon(t)
	f.open(t, d)
	f.step(t, d)

	if len(f.mint.asked) == 0 {
		t.Fatal("the daemon wrote labels without minting an identity")
	}
	want := orchestratorIdentity{
		account: infra.OrchestratorAccountID + "@" + d.lc.GCPProject + ".iam.gserviceaccount.com",
		url:     f.service.srv.URL,
	}
	for i, got := range f.mint.asked {
		if got != want {
			t.Fatalf("mint %d was asked for %+v, want %+v", i, got, want)
		}
	}
}

// TestLabelRouteRefusesWhenTheMintRefuses: a daemon with a service configured
// and no identity to present is a refusal the daemon REPORTS, never a cycle
// that quietly writes no label. The host is not called at all — a call this
// daemon cannot authenticate is one no host should see — and the refusal
// reaches the daemon's own warning stream.
func TestLabelRouteRefusesWhenTheMintRefuses(t *testing.T) {
	f := newLabelFixture(t, labelPR(7, ""))
	f.openRun(t, labelRunA, 7)
	running := labelItem("wi-1", orchestrator.PhaseRunning, labelRunA, "forge-labels", 1)
	f.seed(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		Rev:           1,
		AgentID:       orchestratorTestID,
		Role:          orchestrator.RoleOrchestrator,
		WorkItems:     []orchestrator.WorkItem{running},
		Intents:       []orchestrator.Intent{labelAttempt(running, 1, labelRunA, "")},
	})
	d, out := f.daemon(t)
	f.open(t, d)
	f.mint.err = userErr("the daemon's own Google ID token could not be minted")

	f.step(t, d)

	if calls := labelCalls(f.host); len(calls) != 0 {
		t.Errorf("the host was called %q: a call the daemon cannot authenticate is one the service would refuse", calls)
	}
	if len(f.service.identities()) != 0 {
		t.Errorf("the service was presented %q for a mint that refused", f.service.identities())
	}
	if line := out.String(); !strings.Contains(line, "could not be minted") {
		t.Errorf("the daemon said nothing about the mint that refused:\n%s", line)
	}
}

// mintRecordingProvider is a provider that takes a merge mint. The fake host's
// own provider deliberately does not (internal/gitprov/fake implements
// gitprov.MintExempt: a double holds no credential for a host to bind a merge
// token to), so a double that answers this question is the only way to ask it.
// Its embedded interface is never called — nothing here makes a provider call.
type mintRecordingProvider struct {
	gitprov.Provider
	mint gitprov.MergeMinter
}

var _ gitprov.MergeMintSetter = (*mintRecordingProvider)(nil)

func (p *mintRecordingProvider) UseMergeMint(m gitprov.MergeMinter) { p.mint = m }

// TestTheMergeMintIsTheServicesAndPresentsTheDaemonIdentity: the credential a
// provider's ready and merge calls take is the service's mint, presented with
// the daemon's own identity and signed as the App this installation records for
// the repository — the same seam the label route uses, and the reason the two
// are wired from one identity.
func TestTheMergeMintIsTheServicesAndPresentsTheDaemonIdentity(t *testing.T) {
	var (
		path     string
		bearer   string
		body     creds.MergeMintRequest
		answered bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, bearer = r.URL.Path, r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		answered = true
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      "the-merge-token",
			"expires_at": time.Now().Add(time.Hour).UTC(),
			"repository": body.Repository,
		})
	}))
	t.Cleanup(srv.Close)

	withLabelIdentity(t)
	f := newLabelFixture(t)
	d, _ := f.daemon(t)
	d.lc.CredentialsService = &localcfg.CredentialsService{URL: srv.URL}
	p := &mintRecordingProvider{}
	orchestratorUseMergeMint(p, d.env, labelRepo, orchestratorIdentityOf(d.lc))
	if p.mint == nil {
		t.Fatal("the provider was given no merge mint: a merge would refuse with ErrNoMergeMint on an installation that can mint one")
	}
	const head = "0123456789abcdef0123456789abcdef01234567"
	tok, expires, err := p.mint.MintMerge(context.Background(), labelRepo, 7, head)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if !answered {
		t.Fatal("the mint never reached the service")
	}
	if path != creds.MergeMintPath {
		t.Errorf("the mint called %s, want the route the service serves (%s)", path, creds.MergeMintPath)
	}
	if bearer != "Bearer "+labelIdentity {
		t.Errorf("the service was presented %q, want the daemon's own identity", bearer)
	}
	if body.Repository != labelRepo || body.Number != 7 || body.HeadSHA != head || body.AppID != labelAppID {
		t.Errorf("the mint's request is %+v, want %s #7 at %s signed as App %s", body, labelRepo, head, labelAppID)
	}
	if tok != "the-merge-token" || !expires.After(time.Now()) {
		t.Errorf("the mint answered %q expiring %s, want the service's own token", tok, expires)
	}
}

// TestAProviderWithNoAppIDTakesNoMergeMint: the installation records the App
// each repository's token is signed as, and a repository it records none for
// gets no mint rather than one that would sign as an App nobody named. The
// merge there refuses — the provider was given no credential — which is the
// truthful answer rather than a call the service refuses one round trip later.
func TestAProviderWithNoAppIDTakesNoMergeMint(t *testing.T) {
	withLabelIdentity(t)
	f := newLabelFixture(t)
	d, _ := f.daemon(t)
	repo := d.lc.Repos[labelRepo]
	repo.GitHubAppID = ""
	d.lc.Repos[labelRepo] = repo

	p := &mintRecordingProvider{}
	orchestratorUseMergeMint(p, d.env, labelRepo, orchestratorIdentityOf(d.lc))
	if p.mint != nil {
		t.Error("a repository this installation records no App ID for was given a merge mint")
	}
}

// TestAnExemptProviderIsLeftAlone: a host with no merge mint to gate keeps the
// credential it already holds (gitprov's MintExempt — Bitbucket, and the fake's
// own provider), so installing one would be handing a host a mint its merge
// path does not take.
func TestAnExemptProviderIsLeftAlone(t *testing.T) {
	withLabelIdentity(t)
	f := newLabelFixture(t)
	d, _ := f.daemon(t)
	exempt := &fake.Provider{Repo: labelRepo}
	if _, ok := gitprov.Provider(exempt).(gitprov.MergeMintSetter); ok {
		t.Fatal("the fake provider takes a merge mint, so this test's premise is wrong")
	}
	orchestratorUseMergeMint(exempt, d.env, labelRepo, orchestratorIdentityOf(d.lc))
	if err := exempt.MergeMintExemption(); !errors.Is(err, gitprov.ErrMintNotApplicable) {
		t.Errorf("the exempt provider answers %v, want ErrMintNotApplicable", err)
	}
}

// TestTheTriageInstallsTheMergeMintOnTheProviderItOpens (E10b): the provider
// the daemon's triage opens a repository with is the one a merge is made
// through, so the mint has to be on it before it is asked anything — not on a
// second provider opened somewhere else, and not left for a later cycle.
func TestTheTriageInstallsTheMergeMintOnTheProviderItOpens(t *testing.T) {
	withLabelIdentity(t)
	f := newLabelFixture(t)
	d, _ := f.daemon(t)
	rec := &mintRecordingProvider{}
	tr := &orchestratorTriage{
		env: d.env, id: d.id, identity: orchestratorIdentityOf(d.lc),
		open:   func(context.Context, string, string) (gitprov.Provider, []string, error) { return rec, nil, nil },
		opened: map[string]gitprov.Provider{}, warned: map[string]bool{},
	}
	p, err := tr.provider(context.Background(), labelRepo)
	if err != nil {
		t.Fatalf("opening the provider: %v", err)
	}
	if p != gitprov.Provider(rec) {
		t.Fatalf("the triage answered %T, want the provider it opened", p)
	}
	if rec.mint == nil {
		t.Error("the provider the triage opened took no merge mint")
	}
}
