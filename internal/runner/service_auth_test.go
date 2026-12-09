package runner

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
)

// These are B2.2's runner half (F30): an api-key or oauth run whose job carries
// the credentials service's URL is served by the service, which decides from
// the call's own verified identity what that repository's runs go out on. The
// switch is the URL alone (D2072): B2.3 handed that URL to jobs whose mounts
// were all still there, and B2.7 dropped the mounts behind it, so a run keyed
// on the flip list instead would ignore the URL that arrived first. The planted
// key in the tests below is what holds that: the runner reads the service's
// answer and never the job's own environment.
//
// The runs here are built the way C1.15's own tests build them (svcRun,
// svcSession): the file's auth, the platform's report of the execution, the
// job's environment, and -- where the run's own identity is asked for -- a real
// budget session against internal/gcpfake.

// plantedOAuthToken is the job's own mounted Claude token in these tests: a
// value shaped like nothing, which a switched run must neither reach for nor
// hand to the agent.
const plantedOAuthToken = "PLANTED-OAUTH-MOUNT-NOT-A-TOKEN"

// routedModel is the provider's own ID for the model a routed pin names, as
// the switch renders it (pricing's canonical map). A run that pins it is a run
// with a provider route, which is the case a switched api-key repository
// keeps (R6, D1634).
const routedModel = "anthropic/claude-sonnet-5.5"

// switchedJob is the job of a repository on the switch: the credentials
// service as a stand-in that answers a served call and keeps what it received,
// the metadata server the job's own ID token is minted from, and the two
// environment variables a switched run reads. seen returns the calls the
// service has received.
func switchedJob(t *testing.T) (env []string, seen func() []*http.Request) {
	t.Helper()
	fake, svc := anthropicfake.New(t)
	fake.Func = func(*http.Request, []byte) anthropicfake.Reply {
		rep := anthropicfake.MessageOK("claude-sonnet-5-5", pricing.Usage{Input: 1, Output: 3})
		rep.Header = http.Header{
			gateway.HeaderTier:       []string{gateway.TierB},
			gateway.HeaderCredential: []string{"repo-shared-b"},
		}
		return rep
	}
	meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "job-id-token-from-the-metadata-stand-in")
	}))
	t.Cleanup(meta.Close)
	return []string{
		credentialsServiceURLEnv + "=" + svc.URL,
		metadataHostEnv + "=" + strings.TrimPrefix(meta.URL, "http://"),
	}, fake.Seen
}

// TestSwitchedAPIKeyRunGoesThroughTheService is B2.2's red step: an api-key
// run whose job carries the service's URL takes the service upstream, and the
// key planted in its job's environment is nowhere in it — the gateway is not
// the thing that holds this run's credential any more, the service is (D2071,
// D2072). The plant is the point after B2.7 as much as before it: a job of a
// switched repository mounts no Anthropic key at all, and one that did would be
// answered from the service anyway.
func TestSwitchedAPIKeyRunGoesThroughTheService(t *testing.T) {
	env, _ := switchedJob(t)
	r := svcRun(t, "api-key", func(r *run) {
		r.cfgRes = noAuthResolution()
		r.d.Env = append(env, "ANTHROPIC_API_KEY="+plantedKey)
		r.spend = Spend{Mode: policy.ModeObserve, Prices: pricing.Embedded()}
	})
	r.sess = svcSession(t)

	up, err := r.gatewayUpstream(context.Background())
	if err != nil {
		t.Fatalf("a switched api-key run's upstream: %v", err)
	}
	if up.Kind != gateway.KindService || up.Service == nil || up.BaseURL == "" {
		t.Fatalf("a switched api-key run's upstream is %+v, want the credentials service", up)
	}
	if up.APIKey != "" || up.Token != nil {
		t.Errorf("the upstream carries a credential of the job's own: %+v", up)
	}
	if !r.gatewayOn() {
		t.Error("the gateway is off for a switched api-key run in observe")
	}
	if s := fmt.Sprintf("%+v", up); strings.Contains(s, plantedKey) {
		t.Error("the mounted key reached the upstream")
	}
}

// TestSwitchedOAuthRunStartsTheGateway: an oauth run was the one auth the
// gateway never carried (F30), and on the switch it starts — with the agent's
// environment the switch's shape rather than the mounted token's.
func TestSwitchedOAuthRunStartsTheGateway(t *testing.T) {
	env, seen := switchedJob(t)
	r := svcRun(t, "oauth", func(r *run) {
		r.cfgRes = noAuthResolution()
		r.d.Env = append(env, "CLAUDE_CODE_OAUTH_TOKEN="+plantedOAuthToken)
		r.spend = Spend{Mode: policy.ModeObserve, Prices: pricing.Embedded()}
	})
	r.sess = svcSession(t)

	if !r.gatewayOn() {
		t.Fatal("the gateway is off for a switched oauth run in observe")
	}
	if got := r.servedAuth(); got != config.AuthCascade {
		t.Fatalf("the agent's environment is built as auth %q, want %s: the oauth arm refuses a gateway, and a switched run has one", got, config.AuthCascade)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.startGateway(ctx); err != nil {
		t.Fatalf("the run's own gateway: %v", err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = r.gw.Close(c)
	}()

	// The agent's own environment: the gateway, and never the token planted in
	// the job's own environment.
	agentEnv, _, err := agent.BuildEnv(r.d.Env, agent.EnvSpec{Auth: r.servedAuth(), Gateway: r.gateway()})
	if err != nil {
		t.Fatalf("the agent's environment for a switched oauth run: %v", err)
	}
	joined := strings.Join(agentEnv, "\n")
	if !strings.Contains(joined, "ANTHROPIC_BASE_URL="+r.gateway().BaseURL) {
		t.Errorf("the agent's environment does not point at the gateway: %s", joined)
	}
	if strings.Contains(joined, plantedOAuthToken) {
		t.Error("the mounted token reached the agent's environment")
	}

	if code, body := svcPost(t, r); code != http.StatusOK {
		t.Fatalf("the agent's call was answered %d: %s", code, body)
	}
	if got := seen(); len(got) != 1 {
		t.Fatalf("the credentials service received %d calls, want one", len(got))
	}
}

// TestUnswitchedAPIKeyRunUnchanged: a LOCAL repository that is not on the
// switch is exactly what it was — the gateway holds the run's own key, and no
// declaration is made anywhere (R8, D3764). A cloud run holds no key of its
// own since RA10 (R1): the arms a file's own key builds are a local `fugaro
// exec` run's alone, which is what TestGatewayUpstreamReadsNoAuth pins from the
// other side.
func TestUnswitchedAPIKeyRunUnchanged(t *testing.T) {
	r := svcRun(t, "api-key", func(r *run) {
		r.d.Local = true
		r.rawAuth = "api-key"
		r.d.Env = []string{"ANTHROPIC_API_KEY=" + plantedKey}
		r.spend = Spend{Mode: policy.ModeObserve, Prices: pricing.Embedded()}
	})
	up, err := r.gatewayUpstream(context.Background())
	if err != nil {
		t.Fatalf("an unswitched local api-key run's upstream: %v", err)
	}
	if up.Kind != "anthropic" || up.APIKey != plantedKey || up.Service != nil {
		t.Errorf("an unswitched local api-key run's upstream is %+v, want the run's own key", up)
	}
	if !r.gatewayOn() {
		t.Error("the gateway is off for a local api-key run in observe")
	}
}

// TestUnswitchedOAuthRunHasNoGateway: without the URL, a LOCAL oauth run is the
// run it always was — its own token, no gateway, and nothing asked of the
// credentials service (R8, D3764). An oauth run has no gateway, and only a
// local run still has that credential.
func TestUnswitchedOAuthRunHasNoGateway(t *testing.T) {
	r := svcRun(t, "oauth", func(r *run) {
		r.d.Local = true
		r.rawAuth = "oauth"
		r.d.Env = []string{"CLAUDE_CODE_OAUTH_TOKEN=" + plantedOAuthToken}
		r.spend = Spend{Mode: policy.ModeObserve, Prices: pricing.Embedded()}
	})
	if r.gatewayOn() {
		t.Error("the gateway is on for a local oauth run that is not on the switch")
	}
	if _, err := r.gatewayUpstream(context.Background()); err == nil {
		t.Fatal("an unswitched local oauth run was given an upstream")
	} else if !strings.Contains(err.Error(), "oauth") {
		t.Errorf("the refusal doesn't name the auth: %v", err)
	}
}

// TestGatewayUpstreamReadsNoAuth is RA10's red step (R1): a CLOUD run's
// upstream reads no agent.auth at all. The file below is an api-key one and the
// job's environment carries the key that auth used to hand the gateway — and
// the run's upstream is still the job's own Vertex identity, because the arms a
// file's own key builds are a local `fugaro exec` run's alone (R8, D3764,
// TestUnswitchedAPIKeyRunUnchanged). The planted key is nowhere in it.
//
// A job whose file names no auth of its own is the other half, and it is the
// state a default-branch run is in: it is refused (noAuthRefusal) rather than
// sent to a Vertex identity release 2 grants no job account (X8), with the
// sentence that names the fix the launcher has.
//
// Red today: a cloud api-key run still takes the `case "api-key"` arm and the
// planted key reaches the upstream.
func TestGatewayUpstreamReadsNoAuth(t *testing.T) {
	t.Run("an api-key file's cloud run takes the job's own identity", func(t *testing.T) {
		r := svcRun(t, "api-key", func(r *run) {
			r.d.Env = []string{"ANTHROPIC_API_KEY=" + plantedKey}
			// A test token source: nothing here dials Google, and a fixture's
			// Vertex identity must never be paired with real credentials.
			r.d.VertexTokens = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.placeholder"})
			r.spend = Spend{Mode: policy.ModeObserve, Prices: pricing.Embedded()}
		})
		up, err := r.gatewayUpstream(context.Background())
		if err != nil {
			t.Fatalf("a cloud api-key run's upstream: %v", err)
		}
		if up.Kind != "vertex" || up.Token == nil {
			t.Errorf("a cloud api-key run's upstream is %+v, want the job's own Vertex identity: a cloud run reads no agent.auth (R1)", up)
		}
		if up.APIKey != "" {
			t.Errorf("the upstream carries an API key (%q): the file's auth is a local run's alone", up.APIKey)
		}
		if s := fmt.Sprintf("%+v", up); strings.Contains(s, plantedKey) {
			t.Error("the mounted key reached the upstream of a cloud run")
		}
	})

	t.Run("a file that names no auth and a job with no service is refused", func(t *testing.T) {
		r := svcRun(t, "vertex", func(r *run) {
			r.cfgRes = &config.Resolution{Sources: map[string]string{}}
			r.spend = Spend{Mode: policy.ModeObserve, Prices: pricing.Embedded()}
		})
		_, err := r.gatewayUpstream(context.Background())
		if err == nil {
			t.Fatal("a cloud run whose file names no agent.auth and whose job carries no credentials service was given an upstream: nothing serves it (X8)")
		}
		if err.Error() != noAuthRefusal {
			t.Errorf("the refusal is %q, want %q", err, noAuthRefusal)
		}
	})
}

// TestReviewClassTakesTheServiceUpstream (RA10, R1): the review class's model
// path is its class's and never the file's auth, so a review-class run takes
// the credentials service's upstream whatever agent.auth its file names —
// including the two arms a file's own key used to build (api-key's mounted key
// and vertex's own GCP identity). The pairing the launcher chose is what serves
// the reviewer (RA4's gate), and the job holds no credential of its own (O1).
//
// TestReviewRunIsGatewayOnWhateverItsAuth pins the same fact for the file
// auths a review job is launched with today (oauth, cascade); this half is the
// two arms that would have been built from a file's own key.
func TestReviewClassTakesTheServiceUpstream(t *testing.T) {
	for _, auth := range []string{"api-key", "vertex"} {
		t.Run(auth, func(t *testing.T) {
			r := reviewClassRun(t, auth, policy.ModeEnforce)
			r.d.Env = append(r.d.Env, "ANTHROPIC_API_KEY="+plantedKey)
			r.sess = svcSession(t)

			up, err := r.gatewayUpstream(context.Background())
			if err != nil {
				t.Fatalf("a review class run whose file auth is %s: %v", auth, err)
			}
			if up.Kind != gateway.KindService || up.BaseURL != reviewClassServiceURL {
				t.Fatalf("a review class run's upstream is %+v, want the credentials service's kind and URL: the class's calls are the service's", up)
			}
			if up.APIKey != "" || up.Token != nil {
				t.Errorf("the upstream carries a credential of the job's own: %+v", up)
			}
			if s := fmt.Sprintf("%+v", up); strings.Contains(s, plantedKey) {
				t.Error("the mounted key reached the upstream")
			}
		})
	}
}

// TestSwitchedRunKeepsItsProviderRoute (R6, D1634): a switched api-key
// repository whose pins name a provider-served model still starts its gateway.
// That repository's provider key is the job's own and stays on the runner
// path, so the route the run registers is the provider's own call and every
// other call of the run is the service's (B2.2, F30). Before this the run
// stopped in bootstrap: the service upstream refused the route the run's pins
// oblige it to register, and the sentence said nothing the operator could act
// on.
func TestSwitchedRunKeepsItsProviderRoute(t *testing.T) {
	env, _ := switchedJob(t)
	prices, err := pricing.Embedded().With(pricing.Overrides{
		routedModel: {Rates: pricing.Rates{InputPerM: 1, OutputPerM: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := svcRun(t, "api-key", func(r *run) {
		r.cfgRes = noAuthResolution()
		r.cfg.Agent.Models = config.ModelRoles{Coder: routedModel, Reviewer: "claude-opus-5"}
		r.d.Env = append(env, config.ProviderKeyEnv("openrouter-api-key")+"="+routedProviderKey)
		r.d.Providers = map[string]config.ModelProvider{
			"openrouter": {
				Kind: config.ModelProviderKind, BaseURL: "https://openrouter.ai/api", Auth: "bearer",
				Secret: "openrouter-api-key", Models: []string{routedModel},
			},
		}
		r.spend = Spend{Mode: policy.ModeEnforce, Prices: prices}
	})
	r.sess = svcSession(t)

	if routes, err := r.gatewayRoutes(); err != nil || len(routes) != 1 {
		t.Fatalf("the run's own provider route = %+v (%v), want the one its pins name", routes, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.startGateway(ctx); err != nil {
		t.Fatalf("a switched api-key run that pins a provider-served model: %v", err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = r.gw.Close(c)
	}()
	if !r.routed {
		t.Error("the run's gateway registered no provider route: the job's own key is what serves the model its pins name")
	}
}

// D2071 gave the switch the budget mode as a condition: the gateway is what
// reaches the credentials service and the gateway existed only in observe and
// enforce, so a switched repository whose installation had the mode off was
// refused in bootstrap — the run does not fall back to a mount the
// installation has stopped provisioning for it (D2072, D143). The mode that
// could be off is gone (D3009, R3): a mode left unset is observe, every run is
// accounted for (AB1a's Spend.On) and a switched run has a gateway in every
// mode there is — which is what AB1b makes unconditional for the rest — so
// nothing refuses it any more, and the refusal's own text is left with no
// reader (serviceSwitchModeRefusal, which AB1b deletes). What is pinned here
// is the state that replaced it: a switched run is admitted and its calls have
// a gateway to reach the service through. A local invocation is untouched
// (D149): it is never on the switch.
func TestASwitchedRunIsAdmittedWhateverTheMode(t *testing.T) {
	url := credentialsServiceURLEnv + "=https://creds.example"

	for _, tc := range []struct {
		name string
		auth string
		mode string
	}{
		{"a mode left unset", "api-key", ""},
		{"the word that was a mode", "api-key", "off"},
		{"observe", "oauth", policy.ModeObserve},
		{"enforce", "oauth", policy.ModeEnforce},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := svcRun(t, tc.auth, func(r *run) {
				r.d.Env = []string{url}
				r.spend = Spend{Mode: tc.mode, Prices: pricing.Embedded()}
			})
			if err := r.applyRouting(nil, false); err != nil {
				t.Fatalf("a switched run in mode %q: %v", tc.mode, err)
			}
			if !r.gatewayOn() {
				t.Errorf("a switched run in mode %q has no gateway, so no call of it reaches the credential the installation serves it", tc.mode)
			}
		})
	}

	t.Run("a local run is not on the switch", func(t *testing.T) {
		r := svcRun(t, "api-key", func(r *run) {
			r.d.Local = true
			r.d.Env = []string{url, "ANTHROPIC_API_KEY=" + plantedKey}
			r.spend = Spend{Mode: "off"}
		})
		if err := r.applyRouting(nil, false); err != nil {
			t.Fatalf("a local run was refused for the switch (D149): %v", err)
		}
	})
}
