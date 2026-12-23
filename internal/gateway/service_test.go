package gateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
)

// The stand-in for the installation's credentials service is the package's
// own fake upstream, driven by Func: it records every request it is sent and
// answers whatever the case says, which is all a service is to this gateway
// (a URL, an answer, and the headers on both). Its base URL is loopback, so
// checkBaseURL admits it exactly as it admits the fake Anthropic.

// serviceIDToken and serviceRunToken are the two identities a case's calls
// carry, built at run time from the test's name (Convention 2): no literal
// in this file is, or looks like, a credential.
func serviceIDToken(t *testing.T) string {
	t.Helper()
	return "job-id-token-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
}

func serviceRunToken(t *testing.T) string {
	t.Helper()
	return "run-identity-token-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
}

// serviceJob is the Cloud Run job a case's calls report they are in.
const serviceJob = "fugaro-run-job"

// newServiceGateway starts a gateway on the credentials-service upstream
// pointed at base, with the default stage begun. edit changes the options
// before the start.
func newServiceGateway(t *testing.T, base string, edit func(*Options)) *harness {
	t.Helper()
	logs := &logBuf{}
	o := Options{
		Upstream: Upstream{
			Kind: KindService, BaseURL: base,
			Service: &Service{
				IDToken:    func(context.Context) (string, error) { return serviceIDToken(t), nil },
				RunIDToken: func() string { return serviceRunToken(t) },
				Job:        serviceJob,
			},
		},
		Prices: dsPrices(),
		Mode:   Observe,
		Log:    slog.New(slog.NewJSONHandler(logs, nil)),
	}
	if edit != nil {
		edit(&o)
	}
	gw, err := Start(context.Background(), o)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = gw.Close(ctx)
	})
	gw.BeginStage(defaultStage)
	return &harness{t: t, gw: gw, logs: logs}
}

// newServiceStub starts the stand-in service and a gateway pointed at it.
func newServiceStub(t *testing.T, answer func(*http.Request, []byte) anthropicfake.Reply, edit func(*Options)) (*harness, *anthropicfake.Fake) {
	t.Helper()
	f, srv := anthropicfake.New(t)
	f.Func = answer
	return newServiceGateway(t, srv.URL, edit), f
}

// serviceOK is a served Messages call: the model's own answer, and the tier
// and credential name every Messages answer of the contract carries.
func serviceOK(tier, name string) anthropicfake.Reply {
	r := anthropicfake.MessageOK(sonnet, smallUsage)
	r.Header = http.Header{HeaderTier: []string{tier}, HeaderCredential: []string{name}}
	return r
}

// secrets are the values that must never reach the agent, a log line or a
// halt's detail.
func secrets(h *harness, t *testing.T) []string {
	t.Helper()
	return []string{h.gw.Token(), serviceIDToken(t), serviceRunToken(t)}
}

// halted reports whether the run has halted by the time the answer arrived.
// A halt is recorded before the answer that caused it is written, so this is
// a decision and not a race.
func (h *harness) halted() (Halt, bool) {
	select {
	case halt := <-h.gw.Halted():
		return halt, true
	default:
		return Halt{}, false
	}
}

func assertNoSecret(t *testing.T, what, text string, secrets []string) {
	t.Helper()
	for _, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			t.Errorf("%s carries a secret: %q", what, text)
		}
	}
}

// TestServiceUpstreamSendsIDTokenAndRunIdentity: a service call carries the
// job service account's Google ID token as its bearer credential (what Cloud
// Run IAM checks, F30), the run's own identity and the job's name in the
// contract's headers, the model request's own headers -- and no credential of
// the job's own, and not the gateway token.
func TestServiceUpstreamSendsIDTokenAndRunIdentity(t *testing.T) {
	h, f := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return serviceOK(TierA, "repo-a")
	}, nil)

	// The agent sends its own credential and its own identity headers: none
	// of them may travel on, and none may become something the service reads
	// as its own answer to us. The slip's two headers are among them, and
	// this run holds no slip (the stub's Service carries no claim), which is
	// the case where nothing is set over them: a call that presented the
	// agent's slip to the service would be a claim the run never took.
	resp, body := h.post(msg(sonnet, 1000),
		"authorization", "Bearer sk-ant-the-agent-sent-this",
		"x-fugaro-run-identity", "an-agent-written-identity",
		"x-fugaro-tier", "A",
		"x-fugaro-credential", "a-credential-the-agent-invented",
		"x-fugaro-switch", `{"from":"x","to":"y","reason":"exhausted"}`,
		"x-fugaro-slip", "a-slip-the-agent-invented",
		"x-fugaro-slip-claim", "a-claim-the-agent-invented",
		"x-fugaro-provider", "a-provider-the-agent-invented",
		"x-fugaro-person-identity", "a-token-the-agent-invented")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call: %d %s", resp.StatusCode, body)
	}
	seen := f.Seen()
	if len(seen) != 1 {
		t.Fatalf("the service was called %d times", len(seen))
	}
	up := seen[0]
	if up.URL.Path != "/v1/messages" {
		t.Errorf("the service was asked for %s", up.URL.Path)
	}
	if got := up.Header.Get("Authorization"); got != "Bearer "+serviceIDToken(t) {
		t.Errorf("the job's ID token didn't travel as the bearer credential (got %d bytes)", len(got))
	}
	if got := up.Header.Get(HeaderRunIdentity); got != serviceRunToken(t) {
		t.Errorf("the run's identity didn't travel in %s (got %q)", HeaderRunIdentity, got)
	}
	if got := up.Header.Get(HeaderRunJob); got != serviceJob {
		t.Errorf("%s = %q, want %q", HeaderRunJob, got, serviceJob)
	}
	if got := up.Header.Get("x-api-key"); got != "" {
		t.Errorf("the gateway token travelled to the service in x-api-key")
	}
	// The provider's name is one of them (KS5, R2): on a Messages call the
	// route the gateway routed to is the only writer of it, and this call has
	// none -- so the only name that could travel is the agent's, and on the
	// service's side that name is what decides which of the repository's
	// provider keys a call is served with.
	for _, k := range []string{HeaderTier, HeaderCredential, HeaderSwitch, HeaderSlip, HeaderSlipClaim, HeaderProvider, HeaderPersonIdentity} {
		if got := up.Header.Values(k); len(got) > 0 {
			t.Errorf("the agent's %s reached the service as %q", k, got)
		}
	}
	// The gateway token is the agent's credential for us and goes nowhere
	// else, in any header, under any name.
	for k, vs := range up.Header {
		for _, v := range vs {
			assertNoSecret(t, "the service call's "+k, v, []string{h.gw.Token()})
		}
	}
	// The model request's own headers are the ones forwarded, as they are
	// for every other upstream.
	if got := up.Header.Get("anthropic-version"); got != "2023-06-01" {
		t.Errorf("anthropic-version = %q", got)
	}
	if got := up.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	// And nothing about this call reached a log.
	assertNoSecret(t, "the gateway's log", h.logs.String(), secrets(h, t))
	noHalt(t, h)
}

// TestServiceUpstreamReadsTierAndCredential: the tier, the credential's name,
// the owner of the token that served the call and the switch are read off the
// service's answer and handed to the runner's hook -- and dropped before the
// answer is copied on, so the agent never learns its project's credentials.
func TestServiceUpstreamReadsTierAndCredential(t *testing.T) {
	var answers []ServiceAnswer
	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{
			Status: http.StatusOK,
			Header: http.Header{
				HeaderTier:            []string{TierB},
				HeaderCredential:      []string{"repo-shared-b"},
				HeaderCredentialOwner: []string{"104329501182774832335"},
				HeaderSwitch:          []string{`{"from":"repo-a","to":"repo-shared-b","reason":"exhausted"}`},
			},
			Body: anthropicfake.MessageOK(sonnet, smallUsage).Body,
		}
	}, func(o *Options) {
		o.OnServiceAnswer = func(a ServiceAnswer) { answers = append(answers, a) }
	})

	resp, body := h.post(msg(sonnet, 1000))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "msg_fake") {
		t.Errorf("the model's answer didn't reach the agent: %s", body)
	}
	if len(answers) != 1 {
		t.Fatalf("the hook was told about %d answers, want 1", len(answers))
	}
	got := answers[0]
	if got.Tier != TierB || got.Credential != "repo-shared-b" {
		t.Errorf("the answer read back as tier %q credential %q, want B and repo-shared-b", got.Tier, got.Credential)
	}
	if got.CredentialOwner != "104329501182774832335" {
		t.Errorf("the answer read back as owner %q, want the launcher's sub the service named", got.CredentialOwner)
	}
	if got.Switch != `{"from":"repo-a","to":"repo-shared-b","reason":"exhausted"}` {
		t.Errorf("the switch read back as %q", got.Switch)
	}
	if got.Exhausted != nil {
		t.Errorf("a served call was read as exhausted: %+v", got.Exhausted)
	}
	// The agent is told nothing about the credential set (D143): not in the
	// headers, not in the body, not in a log line.
	for _, k := range []string{HeaderTier, HeaderCredential, HeaderCredentialOwner, HeaderSwitch} {
		if vs := resp.Header.Values(k); len(vs) > 0 {
			t.Errorf("the agent's answer carries %s: %q", k, vs)
		}
	}
	assertNoSecret(t, "the agent's answer", body, secrets(h, t))
	if strings.Contains(body, "repo-shared-b") {
		t.Errorf("the agent's answer names the credential: %s", body)
	}
	noHalt(t, h)
}

// TestServiceNeverSentToProviderRoute is D143's other half, on
// TestOAuthNeverSentToProviderRoute's shape: a route beside the service
// upstream must be reachable by a key, and a service call presents the
// credentials service's identity instead of the route's own. The service
// upstream therefore takes no route with NO key of its own -- not at start-up,
// and not from a Route built in code past validation either. What it does take
// is a route that carries a credential source (a run whose provider keys sit on
// the runner path, R6/D1634, the case
// TestSwitchedAPIKeyServiceUpstreamKeepsItsProviderRoutes pins) and a SERVED
// route (a key of the credentials service's, whose calls the service's provider
// route answers -- KS5, route_service_test.go).
func TestServiceNeverSentToProviderRoute(t *testing.T) {
	_, psrv := anthropicfake.New(t, anthropicfake.MessageOK(dsModel, smallUsage))
	svc := func() *Service {
		return &Service{
			IDToken:    func(context.Context) (string, error) { return serviceIDToken(t), nil },
			RunIDToken: func() string { return serviceRunToken(t) },
			Job:        serviceJob,
		}
	}

	// 1. A service upstream takes no route with no key of its own, whatever it
	//    points at.
	for _, base := range []string{psrv.URL + "/api", psrv.URL, "https://api.anthropic.com"} {
		gw, err := Start(context.Background(), Options{
			Upstream: Upstream{Kind: KindService, BaseURL: "https://creds.example", Service: svc()},
			Routes: []Route{{
				Name: "openrouter", Models: []string{"deepseek/*"}, BaseURL: base, Auth: "bearer",
			}},
			Prices: dsPrices(), Mode: Observe,
		})
		if err == nil {
			_ = gw.Close(context.Background())
			t.Errorf("a service upstream with a route to %s started", base)
			continue
		}
		if !strings.Contains(err.Error(), "never reached through the credentials service") || !strings.Contains(err.Error(), "D143") {
			t.Errorf("the refusal of a route to %s does not name the invariant: %v", base, err)
		}
	}

	// 2. The refusal is in validateRoutes' kind switch, where a later edit
	//    could quietly drop it -- and no routes at all stays legal, so the
	//    guard is about the combination and not about the kind.
	r := Route{Name: "openrouter", Models: []string{"deepseek/*"}, BaseURL: psrv.URL + "/api", Auth: "bearer"}
	err := validateRoutes(Upstream{Kind: KindService, BaseURL: "https://creds.example"}, []Route{r})
	if err == nil {
		t.Error("validateRoutes passed a keyless route to a service upstream")
	} else if !strings.Contains(err.Error(), "never reached through the credentials service") {
		t.Errorf("validateRoutes' refusal does not name the invariant: %v", err)
	}
	if err := validateRoutes(Upstream{Kind: KindService, BaseURL: "https://creds.example"}, nil); err != nil {
		t.Errorf("validateRoutes refused a service upstream with no routes: %v", err)
	}
	// And the route it DOES take: one whose key sits on the runner path
	// (R6/D1634), admitted here so the run's gateway starts at all.
	k := Route{Name: "openrouter", Models: []string{"deepseek/*"}, BaseURL: psrv.URL + "/api", Auth: "bearer",
		Credential: func() (string, error) { return "provider-key-" + t.Name(), nil }}
	if err := validateRoutes(Upstream{Kind: KindService, BaseURL: "https://creds.example"}, []Route{k}); err != nil {
		t.Errorf("validateRoutes refused a route carrying its own key beside a service upstream: %v", err)
	}

	// 3. The upstream's own path refuses such a route even if one were
	//    handed to it: the check is where the job's identity is attached,
	//    not only at start-up.
	pr := &Route{Name: "openrouter", BaseURL: psrv.URL + "/api", Auth: "bearer",
		Credential: func() (string, error) { return "provider-key-" + t.Name(), nil }}
	s := &Server{o: Options{Upstream: Upstream{Kind: KindService, BaseURL: "https://creds.example", Service: svc()}}}
	h, err := s.serviceUpstream(context.Background(), route{provider: pr, upstream: psrv.URL + "/api/v1/messages", path: "/v1/messages"}, http.Header{})
	if err == nil {
		t.Fatalf("the service upstream built a request for a provider route, with %v", h)
	}
	if !errors.Is(err, errServiceOnRoute) {
		t.Errorf("the refusal is %v, want errServiceOnRoute", err)
	}
	if h != nil {
		t.Errorf("a refused call wrote %v", h)
	}
}

// TestSwitchedAPIKeyServiceUpstreamKeepsItsProviderRoutes (B2.2, R6/D1634): a
// switched api-key run's service upstream is the one that takes routes. That
// repository's provider keys stay on the runner path and keep their mounts in
// S2, so a model its routes claim is the provider's own call — the provider's
// endpoint, with the job's key — and every other model is the service's. Both
// halves matter: without the routes the run cannot start its gateway at all,
// and a routed call read as the service's answer (it carries no tier) would
// halt the run for an answer that is exactly what R6 keeps on the runner path.
func TestSwitchedAPIKeyServiceUpstreamKeepsItsProviderRoutes(t *testing.T) {
	routedStage := Stage{Name: "implement", Model: dsModel, Background: sonnet}
	cred := func() (string, error) { return providerKey, nil }

	prov, psrv := anthropicfake.New(t, anthropicfake.MessageOK(dsModel, smallUsage))
	h, svc := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return serviceOK(TierB, "repo-shared-b")
	}, func(o *Options) {
		o.Routes = []Route{{
			Name: "openrouter", Models: []string{"deepseek/*"}, BaseURL: psrv.URL + "/api",
			Auth: "bearer", Credential: cred,
		}}
	})
	h.gw.BeginStage(routedStage)

	// The model the route claims: the provider's own endpoint, with the job's
	// key, and no tier to read -- and so no halt.
	if resp, body := h.post(msg(dsModel, 100)); resp.StatusCode != http.StatusOK {
		t.Fatalf("a routed call beside the service: %d %s", resp.StatusCode, body)
	}
	if prov.Count() != 1 || svc.Count() != 0 {
		t.Fatalf("the provider saw %d calls and the service %d, want the provider's one", prov.Count(), svc.Count())
	}
	if got := prov.Seen()[0].Header.Get("Authorization"); got != "Bearer "+providerKey {
		t.Errorf("the provider's call carries %q, want the route's own key", got)
	}
	noHalt(t, h)

	// Every other model is the service's, as it is for a cascade run.
	if resp, body := h.post(msg(sonnet, 100)); resp.StatusCode != http.StatusOK {
		t.Fatalf("a served call: %d %s", resp.StatusCode, body)
	}
	if svc.Count() != 1 {
		t.Fatalf("the service saw %d calls, want the second", svc.Count())
	}
	noHalt(t, h)
}

// TestSwitchedRunUnreachableProviderIsNotAServiceFailure: a routed call that
// cannot reach its provider is answered as any other failed upstream request
// is, and is not a halt for a service this job could not reach (D143): the
// service is up, the provider is not, and the run's other calls still go to
// the service.
func TestSwitchedRunUnreachableProviderIsNotAServiceFailure(t *testing.T) {
	gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	base := gone.URL
	gone.Close()

	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return serviceOK(TierB, "repo-shared-b")
	}, func(o *Options) {
		o.Routes = []Route{{
			Name: "openrouter", Models: []string{"deepseek/*"}, BaseURL: base + "/api",
			Auth: "bearer", Credential: func() (string, error) { return providerKey, nil },
		}}
	})
	h.gw.BeginStage(Stage{Name: "implement", Model: dsModel, Background: sonnet})

	resp, body := h.post(msg(dsModel, 100))
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("a routed call to an unreachable provider: %d %s", resp.StatusCode, body)
	}
	noHalt(t, h)
}

// TestSwitchedRunRetriesARoutedProviderCallOnce: a routed call beside a
// service upstream is the provider's own call, and is retried exactly as the
// same call is when that route sits beside the Anthropic upstream
// (TestALostAttemptOnAProviderRouteIsChargedToo). What sendRetryingOnce skips
// is the *service's* calls -- the service retries those itself, across the
// credentials it holds, and an unreachable service is a halt rather than a
// call this gateway sends again (D143) -- and that is a fact about the calls
// the service answers, not about the route this upstream also carries. R6 and
// D1634 keep a switched api-key repository's provider keys on the runner path
// so its provider calls are the calls they were before the switch; losing the
// one retry on a 429 or a 5xx would be the switch changing them.
func TestSwitchedRunRetriesARoutedProviderCallOnce(t *testing.T) {
	fastRetry(t)
	prov, psrv := anthropicfake.New(t,
		anthropicfake.Error(http.StatusServiceUnavailable, "api_error", "come back later"),
		anthropicfake.MessageOK(dsModel, smallUsage))
	h, svc := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return serviceOK(TierB, "repo-shared-b")
	}, func(o *Options) {
		o.Routes = []Route{{
			Name: "openrouter", Models: []string{"deepseek/*"}, BaseURL: psrv.URL + "/api",
			Auth: "bearer", Credential: func() (string, error) { return providerKey, nil },
		}}
	})
	h.gw.BeginStage(Stage{Name: "implement", Model: dsModel, Background: sonnet})

	resp, body := h.post(msg(dsModel, 100))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a routed call the provider refused once: %d %s, want the retry's 200", resp.StatusCode, body)
	}
	if n := prov.Count(); n != 2 {
		t.Fatalf("the provider saw %d requests, want 2: the call and its one retry", n)
	}
	if n := svc.Count(); n != 0 {
		t.Errorf("the service saw %d calls, want none: the model is the route's", n)
	}
	noHalt(t, h)
}

// noServiceWait spends the bound an unreachable service is waited for before
// the call is made, so the call in the case that follows is a call that meets
// the spent bound: the halt. What a run does *inside* the bound -- wait, and
// resume the stage -- is service_unreachable_test.go's, which is where WS12's
// wait is pinned.
func noServiceWait(t *testing.T) {
	t.Helper()
	old := serviceUnreachableBound
	serviceUnreachableBound = 0
	t.Cleanup(func() { serviceUnreachableBound = old })
}

// TestServiceUnreachableHalts: a job that cannot reach the credentials
// service for the whole of the bound halts the run the way an unreachable
// budget backend does (D143, D2983), and every later call gets the same
// refusal.
func TestServiceUnreachableHalts(t *testing.T) {
	noServiceWait(t)
	// A server that was up and is now gone: the address refuses connections.
	gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	base := gone.URL
	gone.Close()

	h := newServiceGateway(t, base, nil)
	resp, body := h.post(msg(sonnet, 1000))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a call to an unreachable service: %d %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("x-should-retry"); got != "false" {
		t.Errorf("x-should-retry = %q, want false: a halt is not retried", got)
	}
	halt := haltOf(t, h)
	if halt.Reason != ReasonBudgetUnavailable {
		t.Errorf("the halt's reason is %q, want %q", halt.Reason, ReasonBudgetUnavailable)
	}
	if halt.Detail != stateDetailUnreachable {
		t.Errorf("the halt's detail is %q, want %q", halt.Detail, stateDetailUnreachable)
	}
	if !strings.Contains(body, stateDetailUnreachable) {
		t.Errorf("the agent wasn't told why: %s", body)
	}
	assertNoSecret(t, "the halt's answer", body, secrets(h, t))
	assertNoSecret(t, "the abort's log", h.logs.String(), secrets(h, t))

	// Later calls, of either path, get the same halt.
	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
		b := msg(sonnet, 1000)
		if path != "/v1/messages" {
			b = `{"model":"` + sonnet + `","messages":[]}`
		}
		if resp, _ := h.do(h.request(context.Background(), path, b)); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s after the halt: %d, want 403", path, resp.StatusCode)
		}
	}
}

// TestNoInJobFallback is C1.15's red step, and D143 in three parts: a service
// run has no credential of its own to fall back with, an identity it cannot
// present is never replaced by one, and an unreachable service is never
// replaced by another destination.
func TestNoInJobFallback(t *testing.T) {
	t.Run("a service upstream that carries a credential is refused", func(t *testing.T) {
		// Both shapes of an in-job credential the Upstream type can hold. A
		// gateway built with one is refused at Start rather than falling back
		// to it the first time the service cannot answer.
		for _, tc := range []struct {
			name string
			edit func(*Upstream)
		}{
			{"an API key", func(u *Upstream) { u.APIKey = testKey }},
			{"a vertex token source", func(u *Upstream) {
				u.Token = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: testKey})
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				o := Options{
					Upstream: Upstream{Kind: KindService, BaseURL: "https://creds.example",
						Service: &Service{
							IDToken:    func(context.Context) (string, error) { return serviceIDToken(t), nil },
							RunIDToken: func() string { return serviceRunToken(t) },
							Job:        serviceJob,
						}},
					Prices: dsPrices(),
					Mode:   Observe,
				}
				tc.edit(&o.Upstream)
				gw, err := Start(context.Background(), o)
				if err == nil {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_ = gw.Close(ctx)
					t.Fatalf("Start accepted a service upstream with %s (D143)", tc.name)
				}
				if !strings.Contains(err.Error(), "D143") {
					t.Errorf("the refusal doesn't say why: %v", err)
				}
			})
		}
	})

	t.Run("a service upstream that cannot say who it is is refused", func(t *testing.T) {
		// The identities are the reason this kind exists: an upstream with
		// one of them missing is refused at Start, where the mistake is,
		// rather than at the first call.
		for _, tc := range []struct {
			name string
			edit func(*Upstream)
			want string
		}{
			{"no identity at all", func(u *Upstream) { u.Service = nil }, "no identity"},
			{"no job identity", func(u *Upstream) { u.Service.IDToken = nil }, "job identity"},
			{"no run identity", func(u *Upstream) { u.Service.RunIDToken = nil }, "run identity"},
			// The claim is all or nothing (credsvc.verifyCallSlip): a run
			// holding half of one would be refused on every call for a shape
			// this gateway let through, so it is refused here, where the
			// mistake is.
			{"half a slip", func(u *Upstream) { u.Service.SlipID, u.Service.SlipClaim = "a-slip-id", "" }, "half a slip"},
			// The workspace's own slip is held to the same rule, and the two
			// pairs are never carried together: which pair a call travels
			// under is which service it is made to, and a call under one slip
			// of each is a call the two services could not be told apart by
			// (R4).
			{"half the workspace's slip", func(u *Upstream) { u.Service.WorkspaceSlipID, u.Service.WorkspaceSlipClaim = "a-workspace-slip-id", "" }, "half the workspace's slip"},
			{"a member's slip beside the workspace's", func(u *Upstream) {
				u.Service.SlipID, u.Service.SlipClaim = "a-slip-id", "a-claim-secret"
				u.Service.WorkspaceSlipID, u.Service.WorkspaceSlipClaim = "a-workspace-slip-id", "a-workspace-claim-secret"
			}, "a member's slip and the workspace's"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				o := Options{
					Upstream: Upstream{Kind: KindService, BaseURL: "https://creds.example",
						Service: &Service{
							IDToken:    func(context.Context) (string, error) { return serviceIDToken(t), nil },
							RunIDToken: func() string { return serviceRunToken(t) },
							Job:        serviceJob,
						}},
					Prices: dsPrices(),
					Mode:   Observe,
				}
				tc.edit(&o.Upstream)
				gw, err := Start(context.Background(), o)
				if err == nil {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_ = gw.Close(ctx)
					t.Fatalf("Start accepted a service upstream with %s", tc.name)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("the refusal doesn't name what is missing: %v", err)
				}
			})
		}
	})

	t.Run("a run whose identity cannot be presented is not replaced", func(t *testing.T) {
		// The metadata server that mints the job's ID token is gone, so no
		// call can be admitted: the run halts budget_unavailable-style
		// (D143) rather than being answered 502 once per call until its
		// deadline, and nothing of the job's own is reached for.
		h, f := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
			return serviceOK(TierA, "repo-a")
		}, func(o *Options) {
			o.Upstream.Service.IDToken = func(context.Context) (string, error) {
				return "", errors.New("the metadata server said no")
			}
		})
		resp, body := h.post(msg(sonnet, 1000))
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("a call with no job identity: %d %s, want the halt's 403", resp.StatusCode, body)
		}
		if halt := haltOf(t, h); halt.Reason != ReasonBudgetUnavailable || halt.Scope != "run" {
			t.Errorf("the halt is %+v", halt)
		}
		if f.Count() != 0 {
			t.Errorf("the service was called %d times without the job's identity", f.Count())
		}
		if strings.Contains(body, testKey) || strings.Contains(body, "sk-ant") {
			t.Errorf("the refusal carries something key-shaped: %s", body)
		}
		if l := h.gw.Ledger(); l.Used != 0 || l.Reserved != 0 {
			t.Errorf("a call that was never sent was charged: %+v", l)
		}
	})

	t.Run("a run whose own identity is gone is not sent under the job's", func(t *testing.T) {
		h, f := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
			return serviceOK(TierA, "repo-a")
		}, func(o *Options) {
			o.Upstream.Service.RunIDToken = func() string { return "" }
		})
		resp, body := h.post(msg(sonnet, 1000))
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("a call with no run identity: %d %s, want the halt's 403", resp.StatusCode, body)
		}
		if halt := haltOf(t, h); halt.Reason != ReasonBudgetUnavailable || halt.Scope != "run" {
			t.Errorf("the halt is %+v", halt)
		}
		if f.Count() != 0 {
			t.Errorf("the service was called %d times with no run identity", f.Count())
		}
	})

	t.Run("an unreachable service is not replaced", func(t *testing.T) {
		bound(t, 20*time.Millisecond)
		gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		base := gone.URL
		gone.Close()
		// A stand-in for anything a fallback would call: it must see nothing
		// at all, whatever the service does.
		fallback, srv := anthropicfake.New(t)
		fallback.Func = func(*http.Request, []byte) anthropicfake.Reply {
			return serviceOK(TierA, "repo-a")
		}
		defer srv.Close()
		h := newServiceGateway(t, base, nil)
		// Inside the bound the run waits (the wait's own cases are
		// service_unreachable_test.go's), and once the bound is spent the same
		// call is the halt: neither is a destination of its own.
		if resp, body := h.post(msg(sonnet, 1000)); resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("an unreachable service inside the bound: %d %s, want the wait's 503", resp.StatusCode, body)
		}
		noHalt(t, h)
		time.Sleep(25 * time.Millisecond)
		if resp, _ := h.post(msg(sonnet, 1000)); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("an unreachable service past the bound: %d, want the halt's 403", resp.StatusCode)
		}
		haltOf(t, h)
		if fallback.Count() != 0 {
			t.Errorf("%d calls reached a destination that is not the service", fallback.Count())
		}
	})
}

// TestServiceRefusalIsNeverRelayed: what the service says when it refuses is
// fugaro's own text -- it names the project's credentials -- so the agent gets
// a sentence this gateway builds from validated fields, or an answer it can
// retry, and never the service's own body. A model error the service relayed
// is another writer's body and still reaches the agent as it always did.
func TestServiceRefusalIsNeverRelayed(t *testing.T) {
	const serviceSaid = "no credential of repo-secret-name is admitted for this run"
	long := strings.Repeat("x", maxRefusalMessageBytes+1)
	tried := func(n int) string {
		var b strings.Builder
		b.WriteString("[")
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(`{"name":"cred-` + strings.Repeat("a", i%2) + `","tier":"B","reason":"broken"}`)
		}
		return b.String() + "]"
	}

	for _, tc := range []struct {
		name   string
		status int
		body   string
		// want is the status the agent's answer must carry, and halt is
		// whether the run must be halted by it. A relayed body is compared
		// byte for byte.
		want     int
		halt     bool
		detail   string
		relayed  bool
		exhaust  *time.Time
		triedLen int
		// action and resumeAt are what the answer's own action members must
		// read back as: the action the service decided for the run (C3), and
		// the instant a pause carries.
		action   string
		resumeAt *time.Time
	}{
		{
			name: "state_unavailable", status: http.StatusServiceUnavailable,
			body: `{"error":"state_unavailable","message":"` + serviceSaid + `"}`,
			want: http.StatusForbidden, halt: true, detail: refusalDetail(ErrorStateUnavailable),
		},
		{
			name: "unverified_run_identity", status: http.StatusForbidden,
			body: `{"error":"unverified_run_identity","message":"` + serviceSaid + `"}`,
			want: http.StatusForbidden, halt: true, detail: refusalDetail(ErrorUnverifiedRunIdentity),
		},
		{
			name: "unverified_job_identity", status: http.StatusForbidden,
			body: `{"error":"unverified_job_identity","message":"` + serviceSaid + `"}`,
			want: http.StatusForbidden, halt: true, detail: refusalDetail(ErrorUnverifiedJobIdentity),
		},
		{
			// The service's request check refusing the call itself: the 400
			// the service answers, halted with the detail that names what to
			// look at. The service's own sentence is never relayed, so the
			// detail is the only place the operator can learn why.
			name: "request_refused", status: http.StatusBadRequest,
			body: `{"error":"request_refused","message":"` + serviceSaid + `"}`,
			want: http.StatusForbidden, halt: true, detail: refusalDetail(ErrorRequestRefused),
		},
		{
			// A call the service had no credential to offer, and the one
			// detail built from the answer rather than from the type alone:
			// the reasons are what tell the operator which filter removed the
			// candidates, and the names stay in the job's own log
			// (TestServiceNoCandidateCredentialsDetailNamesTheFilter).
			name: "no_candidate_credentials", status: http.StatusServiceUnavailable,
			body: `{"error":"no_candidate_credentials","message":"` + serviceSaid + `","tried":[{"name":"cred-a","tier":"A","reason":"not_admitted"}]}`,
			want: http.StatusForbidden, halt: true,
			detail: noCredentialDetail([]serviceTried{{Name: "cred-a", Tier: TierA, Reason: ReasonNotAdmitted}}),
		},
		{
			// The same refusal with nothing behind it: no credential was
			// dropped because the bundle holds none, and the detail says that
			// rather than sending the operator to a policy that decided
			// nothing.
			name: "no_candidate_credentials with an empty bundle", status: http.StatusServiceUnavailable,
			body: `{"error":"no_candidate_credentials","message":"` + serviceSaid + `"}`,
			want: http.StatusForbidden, halt: true,
			detail: noCredentialDetail(nil),
		},
		{
			// A type this release does not know: the service's own text, and
			// not one this gateway can account a call by.
			name: "a type this release does not know", status: http.StatusForbidden,
			body: `{"error":"a_type_of_a_later_release","message":"` + serviceSaid + `"}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			// A refusal body carrying a field this release does not know is
			// read strictly (Convention 6): a later service's refusal must not
			// arrive at the agent as a relayed body.
			name: "a field this release does not know", status: http.StatusForbidden,
			body: `{"error":"state_unavailable","retry_after":5,"message":"` + serviceSaid + `"}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			name: "something after the JSON value", status: http.StatusForbidden,
			body: `{"error":"state_unavailable","message":"` + serviceSaid + `"}{"error":"x"}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			name: "a message over the contract's bound", status: http.StatusForbidden,
			body: `{"error":"state_unavailable","message":"` + long + `"}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			name: "a tried list over the contract's bound", status: http.StatusForbidden,
			body: `{"error":"state_unavailable","tried":` + tried(maxTriedEntries+1) + `}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			name: "a tried entry that isn't one", status: http.StatusForbidden,
			body: `{"error":"state_unavailable","tried":[{"name":"a b","tier":"B","reason":"broken"}]}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			// The one refusal that is not a halt: the instant is handed to the
			// runner, and the agent is given a retryable answer.
			name: "exhausted_until", status: http.StatusServiceUnavailable,
			body:     `{"error":"exhausted_until","message":"` + serviceSaid + `","reset_at":1800000000000,"tried":[{"name":"cred-a","tier":"A","reason":"exhausted"},{"name":"cred-b","tier":"B","reason":"broken"}]}`,
			want:     http.StatusServiceUnavailable,
			exhaust:  ptrTime(time.UnixMilli(1800000000000).UTC()),
			triedLen: 2,
		},
		{
			name: "exhausted_until with no instant", status: http.StatusServiceUnavailable,
			body: `{"error":"exhausted_until","message":"` + serviceSaid + `"}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			// The action the service decided for the run (C3, R19): the
			// gateway reads it back and hands it over, and the runner is what
			// carries it out. The reset is the same member a wait's answer has
			// always carried.
			name: "exhausted_until with the wait action", status: http.StatusServiceUnavailable,
			body: `{"error":"exhausted_until","message":"` + serviceSaid + `","reset_at":1800000000000,"action":"wait"}`,
			want: http.StatusServiceUnavailable, exhaust: ptrTime(time.UnixMilli(1800000000000).UTC()),
			action: ActionWait,
		},
		{
			name: "exhausted_until with the halt action", status: http.StatusServiceUnavailable,
			body: `{"error":"exhausted_until","message":"` + serviceSaid + `","reset_at":1800000000000,"action":"halt"}`,
			want: http.StatusServiceUnavailable, exhaust: ptrTime(time.UnixMilli(1800000000000).UTC()),
			action: ActionHalt,
		},
		{
			// The pause carries the instant the service will resume the run
			// at, which is the one member the runner does not choose (R8).
			name: "exhausted_until with the pause action", status: http.StatusServiceUnavailable,
			body: `{"error":"exhausted_until","message":"` + serviceSaid + `","reset_at":1800000000000,"action":"pause","resume_at":1800001800000}`,
			want: http.StatusServiceUnavailable, exhaust: ptrTime(time.UnixMilli(1800000000000).UTC()),
			action: ActionPause, resumeAt: ptrTime(time.UnixMilli(1800001800000).UTC()),
		},
		{
			// An action outside the closed set is a value neither side of this
			// contract wrote: the run halts rather than wait for a reset no
			// action named.
			name: "exhausted_until with an action this release does not know", status: http.StatusServiceUnavailable,
			body: `{"error":"exhausted_until","message":"` + serviceSaid + `","reset_at":1800000000000,"action":"suspend"}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			// The instant rides with a pause alone (C3): an answer that names
			// no pause and a resume time is not one this contract could have
			// written, and half of a pause is not acted on.
			name: "exhausted_until with a resume instant and no pause", status: http.StatusServiceUnavailable,
			body: `{"error":"exhausted_until","message":"` + serviceSaid + `","reset_at":1800000000000,"action":"wait","resume_at":1800001800000}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			name: "exhausted_until with a pause and no resume instant", status: http.StatusServiceUnavailable,
			body: `{"error":"exhausted_until","message":"` + serviceSaid + `","reset_at":1800000000000,"action":"pause"}`,
			want: http.StatusForbidden, halt: true, detail: stateDetailUnreadable,
		},
		{
			// A model error the service relayed: another writer's body, and
			// one the agent has always seen.
			name: "a model error the service relayed", status: http.StatusBadRequest,
			body: `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: too big"}}`,
			want: http.StatusBadRequest, relayed: true,
		},
		{
			name: "a body that is not JSON at all", status: http.StatusBadGateway,
			body: `<html>502 Bad Gateway</html>`,
			want: http.StatusBadGateway, relayed: true,
		},
		{
			// A credential's own 403, relayed by the service: the model's
			// answer about the credential, not the platform's about the
			// caller. It reaches the agent, and the run is not stopped by
			// it -- the same status the front door's own 403 arrives with,
			// and the two are told apart by the body's writer.
			name: "a model error the service relayed with a 403", status: http.StatusForbidden,
			body: `{"type":"error","error":{"type":"permission_error","message":"this credential is not permitted to use claude-sonnet-5-5"}}`,
			want: http.StatusForbidden, relayed: true,
		},
		{
			name: "a model error the service relayed with a 401", status: http.StatusUnauthorized,
			body: `{"type":"error","error":{"type":"authentication_error","message":"the credential was rejected"}}`,
			want: http.StatusUnauthorized, relayed: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var answers []ServiceAnswer
			h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
				return anthropicfake.Reply{Status: tc.status, Body: tc.body,
					Header: http.Header{"Content-Type": []string{"application/json"}}}
			}, func(o *Options) {
				o.OnServiceAnswer = func(a ServiceAnswer) { answers = append(answers, a) }
			})

			resp, body := h.post(msg(sonnet, 1000))
			if resp.StatusCode != tc.want {
				t.Fatalf("the agent's answer: %d %s, want %d", resp.StatusCode, body, tc.want)
			}
			// What the service wrote never reaches the agent: not the
			// sentence, not a tried credential's name.
			if strings.Contains(body, serviceSaid) {
				t.Errorf("the service's own sentence reached the agent: %s", body)
			}
			if strings.Contains(body, "cred-a") || strings.Contains(body, "cred-b") {
				t.Errorf("the refusal's tried credentials reached the agent: %s", body)
			}
			if tc.relayed {
				if body != tc.body {
					t.Errorf("a relayed body arrived changed:\n got %s\nwant %s", body, tc.body)
				}
				if len(answers) != 0 {
					t.Errorf("a relayed model error was read as a service answer: %+v", answers)
				}
				if halt, ok := h.halted(); ok {
					t.Errorf("a relayed model error halted the run: %+v", halt)
				}
				return
			}
			if tc.halt {
				halt := haltOf(t, h)
				if halt.Reason != ReasonBudgetUnavailable || halt.Detail != tc.detail {
					t.Errorf("the halt is %q / %q, want %q / %q", halt.Reason, halt.Detail, ReasonBudgetUnavailable, tc.detail)
				}
				assertNoSecret(t, "the halt's answer", body, secrets(h, t))
				return
			}
			// The exhausted answer: handed to the runner, retryable for the
			// agent, and not a halt.
			if len(answers) != 1 || answers[0].Exhausted == nil {
				t.Fatalf("the hook was told %+v, want one exhausted answer", answers)
			}
			if answers[0].Tier != "" || answers[0].Credential != "" {
				t.Errorf("an exhausted answer carries a tier and a name: %+v", answers[0])
			}
			ex := answers[0].Exhausted
			if !ex.ResetAt.Equal(*tc.exhaust) {
				t.Errorf("the reset instant read back as %v, want %v", ex.ResetAt, *tc.exhaust)
			}
			if ex.Action != tc.action {
				t.Errorf("the action read back as %q, want %q", ex.Action, tc.action)
			}
			switch {
			case tc.resumeAt == nil && !ex.ResumeAt.IsZero():
				t.Errorf("an answer the service named no pause on carries a resume instant: %v", ex.ResumeAt)
			case tc.resumeAt != nil && !ex.ResumeAt.Equal(*tc.resumeAt):
				t.Errorf("the resume instant read back as %v, want %v", ex.ResumeAt, *tc.resumeAt)
			}
			if len(ex.Tried) != tc.triedLen {
				t.Fatalf("the tried list read back as %d entries, want %d", len(ex.Tried), tc.triedLen)
			}
			// The entry's own members, where the answer names one: the cases
			// about the action carry none.
			if tc.triedLen > 0 && (ex.Tried[0].Name != "cred-a" || ex.Tried[0].Tier != TierA || ex.Tried[0].Reason != ReasonExhausted) {
				t.Errorf("the first tried entry read back as %+v", ex.Tried[0])
			}
			if got := resp.Header.Get("Retry-After"); got != "" {
				t.Errorf("the exhausted answer carries a Retry-After of its own: %q", got)
			}
			if got := resp.Header.Get("x-should-retry"); got != "true" && got != "" {
				t.Errorf("x-should-retry = %q: the wait is retryable", got)
			}
			if halt, ok := h.halted(); ok {
				t.Errorf("an exhausted answer halted the run: %+v", halt)
			}
		})
	}
}

// TestServiceRequestRefusedDetailNamesTheWayOut: the service's own sentence is
// never relayed (D143), so for the service's request refusal the halt's detail
// is the only place an operator can learn what happened. It is pinned here, and
// not only read back from refusalDetail: it names the refusal type and it points
// at the project's published budget.allowed_models, the likeliest cause. The service's own sentence is not echoed into it
// either, so a detail built from the answer instead of from the type is red.
func TestServiceRequestRefusedDetailNamesTheWayOut(t *testing.T) {
	const serviceSaid = "model claude-opus-5-5 is not pinned for the project's model allow-list"
	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusBadRequest,
			Body:   `{"error":"request_refused","message":"` + serviceSaid + `"}`,
			Header: http.Header{"Content-Type": []string{"application/json"}}}
	}, nil)

	resp, body := h.post(msg(sonnet, 1000))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("the agent's answer: %d %s, want 403", resp.StatusCode, body)
	}
	if strings.Contains(body, serviceSaid) {
		t.Errorf("the service's own sentence reached the agent: %s", body)
	}
	halt := haltOf(t, h)
	if halt.Reason != ReasonBudgetUnavailable {
		t.Errorf("the halt is %q, want %q", halt.Reason, ReasonBudgetUnavailable)
	}
	if !strings.Contains(halt.Detail, ErrorRequestRefused) {
		t.Errorf("the halt's detail is %q, and it must name the refusal type %q", halt.Detail, ErrorRequestRefused)
	}
	if !strings.Contains(halt.Detail, "budget.allowed_models") {
		t.Errorf("the halt's detail is %q, and it must name the project's published budget.allowed_models: "+
			"the service's sentence never reaches the operator, so this is where the way out is named", halt.Detail)
	}
	if strings.Contains(halt.Detail, serviceSaid) {
		t.Errorf("the halt's detail carries the service's own sentence: %q", halt.Detail)
	}
	assertNoSecret(t, "the halt's detail", halt.Detail, secrets(h, t))
}

// TestRequestRefusedRecordsTheServiceReason: the service's own sentence goes on
// the halt for the job log and the run record, bounded and made safe, and still
// never into the agent's answer or the halt's Detail.
func TestRequestRefusedRecordsTheServiceReason(t *testing.T) {
	const serviceSaid = "model claude-opus-5-5 is not pinned for the project's model allow-list"
	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusBadRequest,
			Body:   `{"error":"request_refused","message":"` + serviceSaid + `\u001b[31m"}`,
			Header: http.Header{"Content-Type": []string{"application/json"}}}
	}, nil)

	resp, body := h.post(msg(sonnet, 1000))
	if resp.StatusCode != http.StatusForbidden || strings.Contains(body, serviceSaid) {
		t.Fatalf("the agent's answer: %d %s, want a 403 without the service's sentence", resp.StatusCode, body)
	}
	halt := haltOf(t, h)
	if !strings.HasPrefix(halt.ServiceReason, serviceSaid) {
		t.Errorf("the halt's service reason is %q, want the service's sentence", halt.ServiceReason)
	}
	if strings.ContainsRune(halt.ServiceReason, 0x1b) {
		t.Errorf("the service reason carries an escape: %q", halt.ServiceReason)
	}
	if strings.Contains(halt.Detail, serviceSaid) {
		t.Errorf("the halt's detail carries the service's sentence: %q", halt.Detail)
	}
}

// TestServiceNoCandidateCredentialsDetailNamesTheFilter: a call the service had
// no credential to offer is the one refusal whose detail is built from the
// answer, because which filter removed the candidates IS the diagnosis — the
// repository's own node, the account's allow_repos, the project's allow_repos
// or the repository's recorded auth — and the service's own sentence never
// reaches the agent (D143).
//
// What is built from the answer is the reasons and nothing else: each one is
// rendered as this package's own sentence, and the credential NAMES the service
// considered stay out of the detail, which the agent is shown and the run's
// record keeps. They go to the job's own log (triedLog) instead, which is where
// the run's operator reads them.
func TestServiceNoCandidateCredentialsDetailNamesTheFilter(t *testing.T) {
	const serviceSaid = "no credential is offered to this call, and the state was read; considered and dropped: cred-a (not_admitted), cred-b (broken)"
	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusServiceUnavailable,
			Body: `{"error":"no_candidate_credentials","message":"` + serviceSaid + `","tried":[` +
				`{"name":"cred-a","tier":"A","reason":"not_admitted"},` +
				`{"name":"cred-b","tier":"B","reason":"broken"}]}`,
			Header: http.Header{"Content-Type": []string{"application/json"}}}
	}, nil)

	resp, body := h.post(msg(sonnet, 1000))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("the agent's answer: %d %s, want 403", resp.StatusCode, body)
	}
	if strings.Contains(body, serviceSaid) {
		t.Errorf("the service's own sentence reached the agent: %s", body)
	}
	halt := haltOf(t, h)
	if halt.Reason != ReasonBudgetUnavailable {
		t.Errorf("the halt is %q, want %q", halt.Reason, ReasonBudgetUnavailable)
	}
	for _, want := range []string{
		ErrorNoCandidateCredentials,
		// The filters, each as this package's own sentence, and the documents
		// that decide the admission.
		"not_admitted", "broken",
		"credentials.accounts", "allow_repos", "claude_accounts",
	} {
		if !strings.Contains(halt.Detail, want) {
			t.Errorf("the halt's detail is %q, and it must name %q", halt.Detail, want)
		}
	}
	for _, name := range []string{"cred-a", "cred-b"} {
		if strings.Contains(halt.Detail, name) {
			t.Errorf("the halt's detail names a credential the service considered (%q): the agent has no "+
				"business seeing the set of them (D143), and the run's own log is where they belong", name)
		}
	}
	if logged := h.logs.String(); !strings.Contains(logged, "cred-a (not_admitted)") ||
		!strings.Contains(logged, "cred-b (broken)") {
		t.Errorf("the job's own log does not name what the service considered: %s", logged)
	}
	assertNoSecret(t, "the halt's detail", halt.Detail, secrets(h, t))
	assertNoSecret(t, "the job's log", h.logs.String(), secrets(h, t))
}

func ptrTime(t time.Time) *time.Time { return &t }

// TestServiceCountTokensIsNotAskedForATier: a token count is free and settles
// nothing, so its answer is not read for a tier -- and a service that answers
// one without is not a service this gateway cannot read.
func TestServiceCountTokensIsNotAskedForATier(t *testing.T) {
	var answers []ServiceAnswer
	h, f := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusOK, Body: `{"input_tokens":7}`}
	}, func(o *Options) {
		o.OnServiceAnswer = func(a ServiceAnswer) { answers = append(answers, a) }
	})
	resp, body := h.do(h.request(context.Background(), "/v1/messages/count_tokens",
		`{"model":"`+sonnet+`","messages":[]}`))
	if resp.StatusCode != http.StatusOK || body != `{"input_tokens":7}` {
		t.Fatalf("count_tokens: %d %s", resp.StatusCode, body)
	}
	if f.Count() != 1 {
		t.Errorf("the service was called %d times", f.Count())
	}
	if len(answers) != 0 {
		t.Errorf("a free count was handed to the ledger hook: %+v", answers)
	}
	noHalt(t, h)
}

// TestServiceCountTokensTierIsDropped: a count's answer is copied through
// unread, so the headers the service answers with are dropped here instead.
func TestServiceCountTokensTierIsDropped(t *testing.T) {
	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusOK, Body: `{"input_tokens":7}`,
			Header: http.Header{HeaderTier: []string{TierA}, HeaderCredential: []string{"repo-a"}}}
	}, nil)
	resp, _ := h.do(h.request(context.Background(), "/v1/messages/count_tokens",
		`{"model":"`+sonnet+`","messages":[]}`))
	for _, k := range []string{HeaderTier, HeaderCredential, HeaderSwitch} {
		if vs := resp.Header.Values(k); len(vs) > 0 {
			t.Errorf("the agent's count answer carries %s: %q", k, vs)
		}
	}
}

// TestServiceAnswerIsScrubbedOfTheCallersIdentities: the job's ID token
// travels as the call's bearer credential, and a service that echoes it back
// -- in a relayed body, or in headers this path copies through unread -- must
// not hand it to the agent. The run's own identity is dropped from the answer
// headers for the same reason.
func TestServiceAnswerIsScrubbedOfTheCallersIdentities(t *testing.T) {
	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
		t.Run(path, func(t *testing.T) {
			h, _ := newServiceStub(t, func(r *http.Request, _ []byte) anthropicfake.Reply {
				// The service echoes what it was sent, which is what a hop
				// that renders its own request into an error does -- both
				// identities included: the ID token it was called with and
				// the run's own.
				echo := "echoed " + r.Header.Get("Authorization") + " and " + r.Header.Get(HeaderRunIdentity)
				return anthropicfake.Reply{Status: http.StatusBadRequest,
					Header: http.Header{
						"X-Echoed":        []string{r.Header.Get("Authorization")},
						HeaderRunIdentity: []string{r.Header.Get(HeaderRunIdentity)},
						HeaderCredential:  []string{"repo-a"},
					},
					Body: `{"type":"error","error":{"type":"invalid_request_error","message":"` + echo + `"}}`,
				}
			}, nil)
			b := msg(sonnet, 1000)
			if path != "/v1/messages" {
				b = `{"model":"` + sonnet + `","messages":[]}`
			}
			resp, body := h.do(h.request(context.Background(), path, b))
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
			}
			assertNoSecret(t, "the agent's answer", body, secrets(h, t))
			assertNoSecret(t, "the agent's answer headers", resp.Header.Get("X-Echoed"), secrets(h, t))
			assertNoSecret(t, "the agent's answer headers", resp.Header.Get(HeaderRunIdentity), secrets(h, t))
			if !strings.Contains(body, redacted) {
				t.Errorf("the echoed credential wasn't what was removed: %s", body)
			}
		})
	}
}

// TestServiceFrontDoorRefusalHalts: a 401/403 that is not this contract's own
// refusal is the platform's layer answering -- Cloud Run IAM refusing this
// job's invoker grant, or a proxy in front of the service. Every call this run
// makes would be refused the same way, so it halts budget_unavailable-style
// (D143) rather than being answered once per call, and the platform's own body
// -- which names the project and the caller -- is never relayed to the agent.
func TestServiceFrontDoorRefusalHalts(t *testing.T) {
	const platform = "<html><title>403 Forbidden</title><body>the caller does not have permission on project aurora-fp</body></html>"
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
				return anthropicfake.Reply{Status: status,
					Header: http.Header{"Content-Type": []string{"text/html"}}, Body: platform}
			}, nil)
			resp, body := h.post(msg(sonnet, 1000))
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%d: %d %s, want the halt's 403", status, resp.StatusCode, body)
			}
			halt := haltOf(t, h)
			if halt.Reason != ReasonBudgetUnavailable || halt.Scope != "run" {
				t.Errorf("the halt is %+v", halt)
			}
			if strings.Contains(body, "aurora-fp") || strings.Contains(body, "Forbidden") {
				t.Errorf("the platform's own answer was relayed to the agent: %s", body)
			}
			assertNoSecret(t, "the agent's answer", body, secrets(h, t))
		})
	}

	// The other statuses are untouched: a model error the service relayed is
	// still the agent's to see, and 404 is not a front door refusing a caller.
	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusNotFound, Body: `{"type":"error","error":{"type":"not_found_error","message":"model not found"}}`}
	}, nil)
	resp, body := h.post(msg(sonnet, 1000))
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "model not found") {
		t.Fatalf("a relayed 404: %d %s", resp.StatusCode, body)
	}
	noHalt(t, h)

	// The front door's own JSON, which is not the model's envelope: Google's
	// error shape has no "type":"error" of its own at the top level, and it
	// is the body that names the project and the caller. What decides the
	// halt is the body's writer, not whether it happens to be JSON.
	t.Run("the platform's own JSON", func(t *testing.T) {
		const google = `{"error":{"code":403,"message":"The request was not authenticated on project aurora-fp","status":"PERMISSION_DENIED"}}`
		h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
			return anthropicfake.Reply{Status: http.StatusForbidden,
				Header: http.Header{"Content-Type": []string{"application/json"}}, Body: google}
		}, nil)
		resp, body := h.post(msg(sonnet, 1000))
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%d %s, want the halt's 403", resp.StatusCode, body)
		}
		if halt := haltOf(t, h); halt.Reason != ReasonBudgetUnavailable || halt.Detail != stateDetailUnadmitted {
			t.Errorf("the halt is %+v, want %q / %q", halt, ReasonBudgetUnavailable, stateDetailUnadmitted)
		}
		if strings.Contains(body, "aurora-fp") || strings.Contains(body, "PERMISSION_DENIED") {
			t.Errorf("the platform's own answer was relayed to the agent: %s", body)
		}
	})

	// A body that wears the envelope's outer member but not the error the
	// model API writes inside it. It is not a relay this release can vouch
	// for, and the two mistakes are not equal: a body this gateway refuses
	// to relay costs a run whose credential could have served it, and one it
	// relays wrongly names the project and the caller to the agent. So the
	// envelope has to be there in full.
	t.Run("the outer member without the error's own", func(t *testing.T) {
		const wrapped = `{"type":"error","error":{"code":403,"message":"The request was not authenticated on project aurora-fp","status":"PERMISSION_DENIED"}}`
		h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
			return anthropicfake.Reply{Status: http.StatusForbidden,
				Header: http.Header{"Content-Type": []string{"application/json"}}, Body: wrapped}
		}, nil)
		resp, body := h.post(msg(sonnet, 1000))
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%d %s, want the halt's 403", resp.StatusCode, body)
		}
		if halt := haltOf(t, h); halt.Reason != ReasonBudgetUnavailable || halt.Detail != stateDetailUnadmitted {
			t.Errorf("the halt is %+v, want %q / %q", halt, ReasonBudgetUnavailable, stateDetailUnadmitted)
		}
		if strings.Contains(body, "aurora-fp") {
			t.Errorf("the platform's own answer was relayed to the agent: %s", body)
		}
	})
}

// TestServiceUnreadableAnswerSettlesAtItsReservation: a 2xx this gateway
// cannot account by -- no tier, or a tier the contract would not write -- is a
// model answer the service served, so the run pays for it. It settles at the
// reservation, exactly as an unparsed 2xx does; settling at zero would hand
// the run a whole answer for nothing (mutation M10).
func TestServiceUnreadableAnswerSettlesAtItsReservation(t *testing.T) {
	for _, tc := range []struct {
		name string
		hdr  http.Header
	}{
		{"no tier at all", nil},
		{"a tier the contract would not write", http.Header{HeaderTier: []string{"D"}, HeaderCredential: []string{"repo-a"}}},
		{"a credential name that is not one", http.Header{HeaderTier: []string{TierB}, HeaderCredential: []string{"repo\nb"}}},
		{"a credential owner that is not one", http.Header{HeaderTier: []string{TierB}, HeaderCredential: []string{"repo-a"}, HeaderCredentialOwner: []string{"launcher@example.invalid"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
				r := anthropicfake.MessageOK(sonnet, smallUsage)
				r.Header = tc.hdr
				return r
			}, nil)
			body := msg(sonnet, 1000)
			resp, b := h.post(body)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s: %d %s, want the halt's 403", tc.name, resp.StatusCode, b)
			}
			if halt := haltOf(t, h); halt.Reason != ReasonBudgetUnavailable {
				t.Errorf("the halt is %+v", halt)
			}
			want := worst(t, sonnet, body, 1000, "")
			if got := h.gw.EndStage().Used; got != want {
				t.Errorf("the run was charged %d for an answer the service served, want the reservation %d", got, want)
			}
		})
	}
}

// TestServiceRefusalLongerThanTheContractHalts: a body that claims to be the
// service's own refusal and is longer than any refusal this contract can write
// is refused as one, never relayed and never read as one. The padding is
// whitespace, so the strict reader below would accept the body if the size
// bound were gone -- which is what makes this the test of that bound
// (mutation M15).
func TestServiceRefusalLongerThanTheContractHalts(t *testing.T) {
	refusal := `{"error":"state_unavailable","message":"the service cannot read its state"}`
	h, _ := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusServiceUnavailable,
			Header: http.Header{"Content-Type": []string{"application/json"}},
			Body:   refusal + strings.Repeat(" ", maxServiceRefusalBytes)}
	}, nil)
	resp, body := h.post(msg(sonnet, 1000))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("an over-long refusal: %d %s, want the halt's 403", resp.StatusCode, body)
	}
	halt := haltOf(t, h)
	if halt.Detail != stateDetailUnreadable {
		t.Errorf("the halt's detail is %q; an over-long body is one this gateway cannot read, not one it read as state_unavailable", halt.Detail)
	}
	if strings.Contains(body, "state_unavailable") {
		t.Errorf("the over-long refusal was relayed: %.120s", body)
	}
}

// TestServiceUnreachableAfterTheRequestIsSentIsCharged: the service reads the
// whole request and then closes the connection without answering. The call
// reached the upstream, so the service may have been generating and the run is
// charged the whole reservation -- zero is for a call nothing reached, which
// is the branch above it (mutation M16).
func TestServiceUnreachableAfterTheRequestIsSentIsCharged(t *testing.T) {
	noServiceWait(t)
	h, f := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{DropBeforeHeaders: true}
	}, nil)
	body := msg(sonnet, 1000)
	resp, b := h.post(body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a service that answered nothing: %d %s, want the halt's 403", resp.StatusCode, b)
	}
	if halt := haltOf(t, h); halt.Reason != ReasonBudgetUnavailable || halt.Detail != stateDetailUnreachable {
		t.Errorf("the halt is %+v", halt)
	}
	if f.Count() != 1 {
		t.Fatalf("the service was called %d times", f.Count())
	}
	if got, want := h.gw.EndStage().Used, worst(t, sonnet, body, 1000, ""); got != want {
		t.Errorf("the run was charged %d for a call that reached the service, want the reservation %d", got, want)
	}
}

// TestServiceClientBoundsTheWaitForHeaders: a connection that never answers
// and never fails either would hang the call until the stage's deadline instead
// of the call meeting the bound (D2983). The bound covers the wait for the
// service's response headers and nothing else: the body is a stream the run may
// be waiting on for minutes.
func TestServiceClientBoundsTheWaitForHeaders(t *testing.T) {
	// Start's own wiring, not only the helper: the bound is a fact about the
	// client a service call is made with.
	cl := serviceUpstreamClient(upstreamClient(nil))
	tr, ok := cl.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the service client's transport is %T", cl.Transport)
	}
	if tr.ResponseHeaderTimeout != serviceResponseHeaderTimeout || serviceResponseHeaderTimeout <= 0 {
		t.Fatalf("the service client's response-header bound is %s (default %s)", tr.ResponseHeaderTimeout, serviceResponseHeaderTimeout)
	}

	old := serviceResponseHeaderTimeout
	serviceResponseHeaderTimeout = 100 * time.Millisecond
	defer func() { serviceResponseHeaderTimeout = old }()
	noServiceWait(t)
	h, f := newServiceStub(t, func(*http.Request, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Hold: true} // reads the request and answers nothing
	}, nil)
	resp, b := h.post(msg(sonnet, 1000))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a service that never answered: %d %s, want the halt's 403", resp.StatusCode, b)
	}
	if halt := haltOf(t, h); halt.Detail != stateDetailUnreachable {
		t.Errorf("the halt is %+v", halt)
	}
	// The call was cut, not left running: the fake sees its request end.
	select {
	case <-f.Ended(0):
	case <-time.After(2 * time.Second):
		t.Error("the held call was not cut by the bound")
	}
}

// The cases below are Service.Post's own: the client B3.4's runner fetch calls,
// which carries a call that is not a model call to a route of the credentials
// service and hands its status and answer back. They call the method directly
// rather than through a started gateway, because what they pin is the wire the
// call travels on -- and Post is the one service call that leaves a run before
// any gateway stage exists.

// workflowSecretPostCall is one call a Post case's stand-in received: what it
// was asked for and what it carried.
type workflowSecretPostCall struct {
	method string
	path   string
	header http.Header
	body   string
}

// workflowSecretPostSecrets are the values a refusal on this route must never
// name: the two identities the call itself travels with, and the body it was
// sent with. There is no gateway token here, because a Post case starts no
// gateway and mints none.
func workflowSecretPostSecrets(t *testing.T, body string) []string {
	t.Helper()
	return []string{serviceIDToken(t), serviceRunToken(t), body}
}

// workflowSecretPostStub is the service these cases are pointed at: it records
// every call it receives and answers what the case set. Post is a client of the
// wire and nothing here speaks the route's contract, so the path, the body and
// the answer are the case's own.
type workflowSecretPostStub struct {
	mu     sync.Mutex
	calls  []workflowSecretPostCall
	status int
	answer string
}

func (s *workflowSecretPostStub) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.calls = append(s.calls, workflowSecretPostCall{method: r.Method, path: r.URL.Path, header: r.Header.Clone(), body: string(b)})
		status, answer := s.status, s.answer
		s.mu.Unlock()
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (s *workflowSecretPostStub) seen() []workflowSecretPostCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]workflowSecretPostCall(nil), s.calls...)
}

// workflowSecretService is the identity Post calls are signed with: the job's
// own ID token, the run's identity, the job's name and, when a case holds one,
// the two halves of the run's slip.
func workflowSecretService(t *testing.T, edit func(*Service)) Service {
	t.Helper()
	s := Service{
		IDToken:    func(context.Context) (string, error) { return serviceIDToken(t), nil },
		RunIDToken: func() string { return serviceRunToken(t) },
		Job:        serviceJob,
	}
	if edit != nil {
		edit(&s)
	}
	return s
}

// workflowSecretPath is the route the cases below call. It is the test's own
// and deliberately not the contract's: this package cannot import
// internal/credsvc (credsvc imports this package), so the path and the body are
// the caller's, and what is pinned here is the wire they travel on.
const workflowSecretPath = "/v1/a-route"

// TestWorkflowSecretPostSendsTheCall (B3.4): the fetch's call is the model
// path's call in everything but its route -- the job's own Google ID token as
// the bearer, the run's identity, the job's name, the caller's body and path
// verbatim -- and it carries no credential of the run's own and none of the
// model path's headers.
func TestWorkflowSecretPostSendsTheCall(t *testing.T) {
	const answer = `{"env":"A_VAR","value":"the-answer-this-route-serves"}`
	stub := &workflowSecretPostStub{status: http.StatusOK, answer: answer}
	body := []byte(`{"env":"A_VAR"}`)

	status, got, err := workflowSecretService(t, nil).Post(context.Background(), stub.start(t), workflowSecretPath, body)
	if err != nil || status != http.StatusOK || string(got) != answer {
		t.Fatalf("Post = %d, %q, %v", status, got, err)
	}
	calls := stub.seen()
	if len(calls) != 1 {
		t.Fatalf("the service was called %d times", len(calls))
	}
	call := calls[0]
	if call.method != http.MethodPost || call.path != workflowSecretPath || call.body != string(body) {
		t.Errorf("the service was asked %s %s %q", call.method, call.path, call.body)
	}
	if got := call.header.Get("Authorization"); got != "Bearer "+serviceIDToken(t) {
		t.Errorf("the job's ID token didn't travel as the bearer credential (got %d bytes)", len(got))
	}
	if got := call.header.Get(HeaderRunIdentity); got != serviceRunToken(t) {
		t.Errorf("%s = %q, want the run's identity", HeaderRunIdentity, got)
	}
	if got := call.header.Get(HeaderRunJob); got != serviceJob {
		t.Errorf("%s = %q, want %q", HeaderRunJob, got, serviceJob)
	}
	for _, k := range []string{"x-api-key", HeaderTier, HeaderCredential, HeaderSwitch, HeaderSlip, HeaderSlipClaim} {
		if got := call.header.Values(k); len(got) > 0 {
			t.Errorf("the fetch's call carries %s = %q, which it neither has nor needs", k, got)
		}
	}
	if got := call.header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
}

// TestWorkflowSecretPostCarriesTheSlipsTwoHalves: a run that holds a slip presents
// both halves of it on the fetch, and one that holds half of one presents
// nothing at all -- it is refused before any call is made. A call that carried
// an id with no claim, or a claim with no id, would be a claim the run never
// took, presented to the service as the run's own.
func TestWorkflowSecretPostCarriesTheSlipsTwoHalves(t *testing.T) {
	t.Run("both halves travel", func(t *testing.T) {
		stub := &workflowSecretPostStub{}
		sv := workflowSecretService(t, func(s *Service) { s.SlipID, s.SlipClaim = "slip-1", "slip-claim-1" })
		if _, _, err := sv.Post(context.Background(), stub.start(t), workflowSecretPath, []byte("{}")); err != nil {
			t.Fatal(err)
		}
		calls := stub.seen()
		if len(calls) != 1 {
			t.Fatalf("the service was called %d times", len(calls))
		}
		if id, claim := calls[0].header.Get(HeaderSlip), calls[0].header.Get(HeaderSlipClaim); id != "slip-1" || claim != "slip-claim-1" {
			t.Errorf("the slip travelled as %q / %q", id, claim)
		}
	})

	for _, half := range []struct {
		name         string
		id, claim    string
		halfTheError string
	}{
		{name: "an id with no claim", id: "slip-1", halfTheError: "half a slip"},
		{name: "a claim with no id", claim: "slip-claim-1", halfTheError: "half a slip"},
	} {
		t.Run(half.name, func(t *testing.T) {
			stub := &workflowSecretPostStub{}
			sv := workflowSecretService(t, func(s *Service) { s.SlipID, s.SlipClaim = half.id, half.claim })
			_, _, err := sv.Post(context.Background(), stub.start(t), workflowSecretPath, []byte("{}"))
			if err == nil || !errors.Is(err, errServiceUnidentified) || !strings.Contains(err.Error(), half.halfTheError) {
				t.Fatalf("Post = %v, want a refusal naming %q", err, half.halfTheError)
			}
			if len(stub.seen()) != 0 {
				t.Error("a call with half a slip reached the service")
			}
		})
	}
}

// TestWorkflowSecretPostRefusalsNeverNameTheAnswer: everything that can go wrong
// before the call is answered is one of the run's own refusals, and none of
// them names a value -- the answer does not exist yet, and the caller's body is
// never in one. The three cases are the three the call cannot be sent with: a
// base URL that is not the service's, a job name the service could not read,
// and a path that is not a path.
//
// A refusal the service itself answers is NOT an error: the status and the
// answer are handed back for the caller to read (it relays the contract's own
// code and drops the message beside it).
func TestWorkflowSecretPostRefusalsNeverNameTheAnswer(t *testing.T) {
	const body = `{"env":"A_VAR"}`
	for _, tc := range []struct {
		name string
		base string
		path string
		edit func(*Service)
		want string
	}{
		{name: "a base that is not the service's", base: "http://creds.example.invalid", path: workflowSecretPath, want: "must be https"},
		{name: "a base that is no URL at all", base: "://creds", path: workflowSecretPath, want: "scheme and a host"},
		{name: "a job the service could not read", base: "", path: workflowSecretPath, edit: func(s *Service) { s.Job = "not a job name" }, want: "cannot present its identity"},
		{name: "a path that is not a path", base: "", path: "v1/a-route", want: "isn't a path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &workflowSecretPostStub{}
			base := tc.base
			if base == "" {
				base = stub.start(t)
			}
			sv := workflowSecretService(t, tc.edit)
			_, _, err := sv.Post(context.Background(), base, tc.path, []byte(body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Post = %v, want a refusal naming %q", err, tc.want)
			}
			assertNoSecret(t, "the refusal", err.Error(), workflowSecretPostSecrets(t, body))
			if len(stub.seen()) != 0 {
				t.Error("a call that could not be signed reached the service")
			}
		})
	}

	t.Run("a service that cannot be reached", func(t *testing.T) {
		gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := gone.URL
		gone.Close()
		_, _, err := workflowSecretService(t, nil).Post(context.Background(), url, workflowSecretPath, []byte(body))
		if err == nil || !strings.Contains(err.Error(), "could not be reached") {
			t.Fatalf("Post = %v, want a refusal saying the service could not be reached", err)
		}
		assertNoSecret(t, "the refusal", err.Error(), workflowSecretPostSecrets(t, body))
	})

	t.Run("the service's own refusal is handed back, not raised", func(t *testing.T) {
		const refusal = `{"error":"state_unavailable","message":"the record cannot be read"}`
		stub := &workflowSecretPostStub{status: http.StatusServiceUnavailable, answer: refusal}
		status, answer, err := workflowSecretService(t, nil).Post(context.Background(), stub.start(t), workflowSecretPath, []byte(body))
		if err != nil || status != http.StatusServiceUnavailable || string(answer) != refusal {
			t.Fatalf("Post = %d, %q, %v", status, answer, err)
		}
	})
}

// TestWorkflowSecretPostBoundsTheAnswer: the answer is read to a bound,
// so a route that answers with a stream, or with a body far larger than the one
// value it serves, is an error rather than a value this run keeps reading. The
// error names the bound and never what it read.
func TestWorkflowSecretPostBoundsTheAnswer(t *testing.T) {
	stub := &workflowSecretPostStub{answer: strings.Repeat("a", maxServiceAnswerBytes+1)}
	status, answer, err := workflowSecretService(t, nil).Post(context.Background(), stub.start(t), workflowSecretPath, []byte("{}"))
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("Post = %d, %v, want a refusal naming the bound", status, err)
	}
	if answer != nil || len(answer) != 0 {
		t.Errorf("an over-long answer came back to the caller (%d bytes)", len(answer))
	}
}

// TestWorkflowSecretPostClientHoldsTheHeaderBound: Post's client is the model path's,
// so a service that accepts the connection and never answers is cut by the same
// response-header bound -- a fetch must not sit on a dead connection until the
// run's own deadline. It is asserted on the client itself because the bound is
// ten minutes and a case cannot wait for it.
func TestWorkflowSecretPostClientHoldsTheHeaderBound(t *testing.T) {
	tr, ok := serviceCallClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the Post client's transport is %T", serviceCallClient.Transport)
	}
	if tr.ResponseHeaderTimeout != serviceResponseHeaderTimeout || tr.ResponseHeaderTimeout <= 0 {
		t.Fatalf("the Post client's response-header bound is %s (want %s)", tr.ResponseHeaderTimeout, serviceResponseHeaderTimeout)
	}
	if serviceCallClient.CheckRedirect == nil {
		t.Fatal("the Post client follows redirects, which would carry the job's ID token to whatever host a Location names")
	}
}
