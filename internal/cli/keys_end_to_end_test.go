package cli

//fugaro:labels unplaced

// I1's end-to-end test: a provider model served from a key the update copied.
//
// It is the one test that holds every side of C1 together over one run: the
// copy `fugaro update` runs writes the key into the installation's bundle
// (KS12), the credentials service reads the entry back through the accessor the
// bundle fills (KS1; provider_wire_bundle.go is what wires it), the run's
// gateway sends its provider call to the service's provider route (KS5) and the
// service attaches the key the entry holds and forwards to the provider's own
// address (KS4).
//
// # What it proves, and where each claim is read
//
//   - the key the call is served is the copy's and is read from nowhere else:
//     the value the copy read out of the repository's OWN container is exactly
//     what the provider's endpoint receives, the entry's marker names that
//     container (the one the repository's own job mounts), and the job's
//     environment holds no provider key at all — the route the run builds for
//     it is a served one, which carries no credential of the job's.
//   - the call is served and charged what it cost: the provider's own reported
//     figure plus the route's fee, charged to the run and counted under the
//     route that served it.
//   - the same run with a Claude model through the provider is refused, and
//     refused by the gate D150 put there (Check 50): the service's own log
//     names it, the provider's endpoint is never reached, and the run is
//     charged nothing.
//
// # What is faked, and why that is the whole of it
//
// The installation is the policy fixture's — a real local config, the RTDB and
// Firestore fakes, Secret Manager's fake holding the bundle and the
// repository's container, and the update's own copy stage over them — and the
// service is the real credsvc.Server, built exactly as the deployment builds
// one (answers below, field for field as internal/cli/credentials_serve.go).
// What this file stands in for is the two things outside Fugaro a run of an
// installation reaches: the provider's own endpoint (a listener this file's
// transport resolves the provider's host to) and Google (the identities this
// test signs with its own keys).
//
// No line here writes a credential's value down. The value the world generates
// is compared in code and asserted out of every answer and log that is read
// back (assertNoValue).

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/gcpfake"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/pricing/catalog"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runner"
)

// The world's names. The repository is the fixture's own GitHub repository, its
// slug is the one a verified run identity carries (the CLI's own derivation),
// and the job account is a name and never a credential.
var keyE2EAccount = credsvc.ProfileJobAccount(keyE2EFirebase)

const (
	keyE2EProvider  = "openrouter"
	keyE2ERepo      = "acme/app"
	keyE2EProv      = "github"
	keyE2EJobName   = "fugaro-keys-job"
	keyE2EProject   = "aurora"
	keyE2EFirebase  = "proj-1234"
	keyE2EProviderH = "openrouter.ai"
	keyE2EFee       = 5.0
)

// Minted now: the service refuses a run ID past credsvc's maxRunDays.
var keyE2ERun = computeRunID(time.Now(), "aa11")

// The two models the installation's provider claims: one a provider runs (the
// run of the first test) and one Claude's, claimed by the same entry as an
// exact ID (never a pattern) — which is the shape D3000's gate is about, and
// the shape the config admits.
const (
	keyE2EModel  = "deepseek/deepseek-v4-flash"
	keyE2EClaude = "anthropic/claude-sonnet-5.5"
)

// keyE2EReportedUSD is what the fake provider says the served call cost, in USD,
// in the usage object of its answer (OpenRouter's usage.cost, the figure a
// complete call on a provider route settles at, D2640). It is picked between
// the two bounds the settlement is read against and both are asserted where the
// charge is: dearer than the price table's own charge for the usage it reports
// (so the charge is the report and not the table) and far below ten times the
// call's reservation (so it is a price and not a malformed field).
const keyE2EReportedUSD = 0.002

// keyE2EProvidersYAML is the installation's providers block: one provider, a
// route fee the run charges every call of this route with (R1's "the gateway
// keeps its own fee"), and the Claude ID the second test routes through it.
const keyE2EProvidersYAML = "providers:\n" +
	"  " + keyE2EProvider + ":\n" +
	"    kind: anthropic-compat\n" +
	"    base_url: https://" + keyE2EProviderH + "/api/v1\n" +
	"    auth: bearer\n" +
	"    secret: openrouter-key\n" +
	"    models: [\"" + keyE2EModel + "\", \"" + keyE2EClaude + "\"]\n" +
	"    route_fee_pct: 5\n" +
	"    require_zdr: false\n" +
	"    price_policy: highest\n"

// keyE2EModelPricesYAML is the owner's model_prices block for the Claude ID
// the provider claims, and it is a fact about this installation rather than a
// convenience of the test: the built-in provider price catalog is OpenRouter's
// own prices and holds no Claude model at all, so a route that claims one is
// priced by the second way out (P8) — the owner's own number — and without it
// the gateway refuses every call of that route as unpriced (forward.go), which
// is a stop before the gate the second test is about. The rates are the model's
// list prices, which no call of either test is charged at: the first call
// settles on the provider's own report and the second one is refused.
//
// The block is appended to the fixture's config, so it reaches the run the way
// a real one does: `fugaro update` writes model_prices into the job's
// environment (infra.budgetEnv, FUGARO_MODEL_PRICES) and the runner parses it
// back into the table it prices with (runner.Spend), which is the way this
// world reads it too.
const keyE2EModelPricesYAML = "model_prices:\n" +
	"  " + keyE2EClaude + ": { input_per_m: 3, output_per_m: 15 }\n"

// keyE2EUsage is the usage the fake provider answers with: a real, complete
// call's, so the charge is settled on the reported cost beside it rather than
// at the table's estimate for a call that said nothing about what it used.
var keyE2EUsage = pricing.Usage{Input: 1000, Output: 500}

// ---------------------------------------------------------------------------
// The world
// ---------------------------------------------------------------------------

// keyE2EWorld is one installation on the switch: the fixture, the fakes the
// copy wrote through, the run's own identities and what the world outside
// Fugaro saw.
type keyE2EWorld struct {
	t  *testing.T
	f  *projectFixture
	sm *gcpfake.Secrets
	db *rtdb.Client

	google *e2eGoogle
	now    time.Time
	// value is the key the owner stored in the repository's own container: the
	// one this test compares the provider's received credential against, and
	// never printed.
	value string

	// slug is the repository's slug as the copy entered the key for it and as
	// the run's verified identity carries it.
	slug string
	// entry is the bundle's entry as the SERVICE reads it out of the document
	// the copy wrote (credsvc.ReadProviderKey), which is what proves the two
	// sides agree about one document.
	entry credsvc.ProviderKeyEntry
	// providers is the set of providers this run has (runner.ProvidersFor), the
	// one its routes and its gateway are built from.
	providers map[string]config.ModelProvider
	// env is the job's environment: R12's fact, the providers block and the
	// owner's prices, and no provider key at all.
	env []string

	// provider is the provider's own endpoint, reached through this file's
	// transport, and provSrv is the listener behind it.
	provider *anthropicfake.Fake
	provSrv  *providerSrv

	svc *e2eService
	// svcLog is the credentials service's own operator log (credsvc.Config.Log),
	// which is where its refusal lines go.
	svcLog *syncBuf
}

// providerSrv is the address of the fake provider's listener, which the
// transport below resolves the provider's own host to.
type providerSrv struct{ base *url.URL }

// newKeyE2EWorld builds the whole world: the installation, the copy the update
// runs over it, the service over the document the copy left, and the run's own
// identities.
func newKeyE2EWorld(t *testing.T) *keyE2EWorld {
	t.Helper()
	// The copy stage over the fixture's providers block, with no seam in front
	// of copySources: the pairs are the ones the installation's own config
	// answers for, which is what makes the key this copy wrote the one a run of
	// the installation is really served.
	rig := newEnumRigWith(t, keyE2EProvidersYAML, keyE2EModelPricesYAML, nil)
	w := &keyE2EWorld{t: t, f: rig.f, sm: rig.sm, google: newE2EGoogle(t), now: time.Now()}
	w.slug = mustSlug(keyE2EProv, keyE2ERepo)

	// The project's published node: the allow-list the service holds every
	// routed call to is the local config's budget block, so the two models this
	// test calls are named there first.
	rewriteConfigLine(t, "budget: { mode: enforce",
		`budget: { allowed_models: ["`+keyE2EModel+`", "`+keyE2EClaude+`"], mode: enforce`)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("publishing the project's policy: %v", err)
	}

	// The key the owner stored for this repository: it lives in the
	// repository's OWN container, which is the one its job mounts and the one
	// the copy reads first (keyCopy.homes).
	w.value = credsValue(t, "provider-key")
	w.sm.Seed(copyRepoContainerID(w.slug, "openrouter-key"), nil, []byte(w.value))
	w.sm.AllowAccess()

	// The update's copy stage, over the installation's own enumeration and the
	// bundle container the Terraform creates, writes the entry.
	if _, out, err := rig.apply(t); err != nil {
		t.Fatalf("the update's copy of the installation's model keys: %v\n%s", err, out)
	}
	w.entry = bundleEntry(t, w.sm, rig.bundle, w.slug, keyE2EProvider)
	if got, want := w.entry.Source.Container, copyRepoContainerID(w.slug, "openrouter-key"); got != want {
		t.Errorf("the entry's marker names %q, want the repository's own container %q: a copy that read the wider container would enter a key no run of this repository mounts", got, want)
	}
	if w.entry.Value() != w.value {
		t.Fatal("the entry does not hold the value the copy read out of the repository's container")
	}

	lc, err := localcfg.Load(w.f.path)
	if err != nil {
		t.Fatalf("reading back the local config: %v", err)
	}
	// The job's environment as the installation writes it: R12's fact, the
	// providers block of the repositories this job may reach, and the owner's
	// model_prices (infra's budgetEnv and ProvidersEnv are the two writers, and
	// the run reads all three back out of it below).
	providers, err := runner.ProvidersEnv(lc.Providers, keyE2ERepo)
	if err != nil {
		t.Fatalf("the run's providers variable: %v", err)
	}
	prices := pricesEnv(t, lc)
	w.env = []string{
		config.ProviderKeysServedEnv + "=" + config.ServedValue,
		runner.ModelProvidersEnv + "=" + providers,
	}
	if prices != "" {
		w.env = append(w.env, runner.ModelPricesEnv+"="+prices)
	}
	for _, e := range w.env {
		name, _, _ := strings.Cut(e, "=")
		if config.IsProviderKeyEnv(name) {
			t.Fatalf("the job's environment carries %s, and a served repository's job mounts no provider key", name)
		}
	}

	// The routes are the run's own reading of that environment, not a second
	// copy of the config: a job whose providers block admits this repository
	// none is a run with no route to the provider at all, and this test would
	// otherwise build one the run would not have.
	w.providers, err = runner.ProvidersFromEnv(w.envLookup)
	if err != nil {
		t.Fatalf("the run's providers: %v", err)
	}
	if _, ok := w.providers[keyE2EProvider]; !ok {
		t.Fatalf("the run has no route to %s: the job's providers block admits the repository none", keyE2EProvider)
	}

	var srv *httptest.Server
	w.provider, srv = anthropicfake.New(t, anthropicfake.Compat{Cost: keyE2EReportedUSD}.MessageOK(keyE2EModel, keyE2EUsage))
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	w.provSrv = &providerSrv{base: base}
	w.svc = newE2EService(t, "the installation's credentials service", newE2ESide(t, "the installation's"))
	w.db = w.rtdb()
	w.answers(rig.bundle)
	return w
}

// envLookup reads one variable of the job's environment, which is the shape
// every reader of a job's environment takes (runner takes a func, so a test can
// hand it what the job carries).
func (w *keyE2EWorld) envLookup(name string) (string, bool) {
	for _, e := range w.env {
		if k, v, ok := strings.Cut(e, "="); ok && k == name {
			return v, true
		}
	}
	return "", false
}

// rtdb is the fixture's database as a client: the one every store this service
// reads and writes goes through.
func (w *keyE2EWorld) rtdb() *rtdb.Client {
	w.t.Helper()
	db, err := rtdb.New(w.f.db.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		w.t.Fatalf("the fixture database's client: %v", err)
	}
	return db
}

// answers builds the installation's credentials service over the fixture's
// database and the document the copy wrote, field for field as
// internal/cli/credentials_serve.go builds a deployment's.
func (w *keyE2EWorld) answers(bundle string) {
	t := w.t
	auth, err := credsvc.NewAuthenticator(credsvc.AuthConfig{
		Project:         keyE2EProject,
		FirebaseProject: keyE2EFirebase,
		Audience:        w.svc.address(),
		GCPProject:      keyE2EFirebase,
		Keys:            w.google.runs,
		JobKeys:         w.google.jobs,
		Outcomes:        credsvc.RTDBOutcomes{DB: w.db},
		Now:             func() time.Time { return w.now },
	})
	if err != nil {
		t.Fatalf("the fixture's credentials service's front door could not be built: %v", err)
	}
	w.svcLog = &syncBuf{}
	srv, err := credsvc.NewServer(credsvc.Config{
		Auth:            auth,
		AuditLog:        slog.NewTextHandler(w.svc.audit, nil),
		Log:             slog.New(slog.NewTextHandler(w.svcLog, nil)),
		Bundles:         &credsvc.BundleLoader{Source: e2eBundle{w.sm.Latest(bundle)}},
		Policy:          pjPolicy{inner: credsvc.RTDBPolicy{DB: w.db}, repos: []string{chainCanonical(t, keyE2EProv, keyE2ERepo)}},
		State:           &creds.RTDBStore{DB: w.db},
		Kills:           credsvc.RTDBKills{DB: w.db},
		DB:              w.db,
		Probes:          w.db,
		Signs:           w.db,
		Slips:           &creds.RTDBStore{DB: w.db},
		BuildPairs:      &creds.RTDBStore{DB: w.db},
		WorkflowSecrets: credsvc.RTDBWorkflowSecrets{DB: w.db},
		Client:          &http.Client{Transport: keyE2ETransport{t: t, prov: w.provSrv}},
		GCPProject:      keyE2EFirebase,
		Now:             func() time.Time { return w.now },
	})
	if err != nil {
		t.Fatalf("the fixture's credentials service could not be built: %v", err)
	}
	w.svc.answers(srv)
}

// runToken is the run's Firebase ID token: the identity credsvc verifies, whose
// fs and frp claims are the repository's slug and its canonical name — a run
// identity carries both (T8, R1) — and whose fr claim is the run's id.
func (w *keyE2EWorld) runToken() string {
	uid := "r~" + w.slug + "~" + keyE2ERun
	claims := map[string]any{
		"aud":     keyE2EFirebase,
		"iss":     "https://securetoken.google.com/" + keyE2EFirebase,
		"sub":     uid,
		"user_id": uid,
		"fs":      w.slug,
		"fr":      keyE2ERun,
		"frp":     chainCanonical(w.t, keyE2EProv, keyE2ERepo),
		"fp":      keyE2EProject,
		"fb":      "fugaro/" + keyE2ERun,
		"iat":     w.now.Unix(),
		"exp":     w.now.Add(time.Hour).Unix(),
		"fx":      w.now.Add(time.Hour).UnixMilli(),
	}
	maps.Copy(claims, pjClaims("web", chainCanonical(w.t, keyE2EProv, keyE2ERepo)))
	return w.google.runs.sign(w.t, claims)
}

// jobToken is the repository's job account's Google ID token for the service's
// own address, which is the identity Cloud Run IAM admits.
func (w *keyE2EWorld) jobToken() string {
	return w.google.jobs.sign(w.t, map[string]any{
		"iss":            "https://accounts.google.com",
		"aud":            w.svc.address(),
		"sub":            keyE2EAccount,
		"email":          keyE2EAccount,
		"email_verified": true,
		"iat":            w.now.Unix(),
		"nbf":            w.now.Unix(),
		"exp":            w.now.Add(time.Hour).Unix(),
	})
}

// pricesEnv is the owner's model_prices as `fugaro update` writes them into a
// job's environment (infra.budgetEnv): the local config's block, parsed and
// rendered by the same two calls the update makes, "" when the owner priced
// nothing.
func pricesEnv(t *testing.T, lc *localcfg.Config) string {
	t.Helper()
	o, err := lc.Overrides()
	if err != nil {
		t.Fatalf("the owner's model_prices: %v", err)
	}
	v, err := o.Env()
	if err != nil {
		t.Fatalf("the owner's model_prices as a job carries them: %v", err)
	}
	return v
}

// prices is the price table the run's gateway is started with: the one builder
// every surface of this repository prices a model through (config.PriceTable),
// over the job's own providers block — the embedded Claude rows, a row for
// every model the installation's catalog-eligible route claims (which is what
// gives the provider's own model a price at all), and the owner's overrides as
// the job's environment carries them.
//
// Both models this file calls must be in it, and that is the assertion rather
// than an aside: a routed call the table cannot price is never sent
// (CheckPins refuses such a pin at bootstrap and the gateway refuses the call
// as its backstop), so a world whose table lacks one of these rows would fail
// below for a reason that has nothing to do with the wire this file is about.
func (w *keyE2EWorld) prices(t *testing.T) *pricing.Table {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatalf("the shipped price catalog: %v", err)
	}
	raw, _ := w.envLookup(runner.ModelPricesEnv)
	ov, err := pricing.ParseOverrides(raw)
	if err != nil {
		t.Fatalf("the run's model_prices: %v", err)
	}
	tbl, err := config.PriceTable(w.providers, ov, cat, w.now)
	if err != nil {
		t.Fatalf("the run's price table: %v", err)
	}
	for _, m := range []string{keyE2EModel, keyE2EClaude} {
		if _, ok := tbl.Lookup(m); !ok {
			t.Fatalf("the run's price table has no row for %s, and a routed call with no price is never sent: the catalog prices it or the owner's model_prices does", m)
		}
	}
	return tbl
}

// gateway starts the run's own gateway over the service, exactly as
// internal/runner starts one for a run whose model path is the credentials
// service (runner.GatewayOptions): a Service upstream, no key and no table of
// its own, and the one route R12's fact makes the runner build
// (runner.ServedGatewayRoute — a route with no credential of the job's).
func (w *keyE2EWorld) gateway(t *testing.T, model string) *gateway.Server {
	t.Helper()
	jobTok, runTok := w.jobToken(), w.runToken()
	g, err := gateway.Start(context.Background(), gateway.Options{
		Upstream: gateway.Upstream{
			Kind:    gateway.KindService,
			BaseURL: w.svc.address(),
			Service: &gateway.Service{
				IDToken:    func(context.Context) (string, error) { return jobTok, nil },
				RunIDToken: func() string { return runTok },
				Job:        keyE2EJobName,
			},
		},
		Routes: []gateway.Route{runner.ServedGatewayRoute(keyE2EProvider, w.providers[keyE2EProvider])},
		Prices: w.prices(t),
		Mode:   gateway.Enforce,
		Cap:    pricing.Micros(50_000_000),
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("the run's gateway could not be started: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = g.Close(c)
	})
	g.BeginStage(gateway.Stage{Name: "coder", Model: model})
	return g
}

// modelCall is one Messages call through the run's gateway, which is the call
// the run's coder stage makes: the model the stage runs, a max_tokens the
// model's own row bounds, and one message.
func (w *keyE2EWorld) modelCall(t *testing.T, g *gateway.Server, model string) (*http.Response, string) {
	t.Helper()
	body := `{"model":"` + model + `","max_tokens":4000,"messages":[{"role":"user","content":"hello"}]}`
	req, err := http.NewRequest(http.MethodPost, g.URL()+credsvc.MessagesPath, strings.NewReader(body))
	if err != nil {
		t.Fatalf("building the run's model call: %v", err)
	}
	req.Header.Set("x-api-key", g.Token())
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("the run's model call: %v", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	return resp, string(answer)
}

// halt is the halt the run's halt watcher would read, or a failure: a refusal
// this test asserts must stop the run rather than being retried (D143).
func (w *keyE2EWorld) halt(t *testing.T, g *gateway.Server) gateway.Halt {
	t.Helper()
	select {
	case h := <-g.Halted():
		return h
	case <-time.After(10 * time.Second):
		t.Fatal("the refused call did not halt the run, so the run would go on calling a route it is refused")
		return gateway.Halt{}
	}
}

// ---------------------------------------------------------------------------
// The world outside Fugaro
// ---------------------------------------------------------------------------

// keyE2ETransport is the credentials service's view of the world outside
// Fugaro: the one listener its outbound client resolves the provider's own host
// to, and a failure for any other host.
//
// One listener, because the seam is the service's own client: Config.Client's
// transport is where a deployment resolves a host name, so pinning the
// provider's host to a loopback address here is exactly what a test may do and
// what the service cannot tell apart — except that a service reaching any other
// host is a failure, and that is the half this transport is for: a service that
// holds this installation's provider keys must reach nothing on a routed call
// but the address the entry's own base URL names.
type keyE2ETransport struct {
	t    *testing.T
	prov *providerSrv
}

func (h keyE2ETransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if host := r.URL.Hostname(); host != keyE2EProviderH {
		h.t.Errorf("the credentials service reached %s, and a routed call may reach only the provider's own host (%s)", r.URL, keyE2EProviderH)
		return nil, fmt.Errorf("a routed call was addressed to %s, which is not the provider's own host", host)
	}
	c := r.Clone(r.Context())
	c.URL.Scheme, c.URL.Host = h.prov.base.Scheme, h.prov.base.Host
	// The original host is what the fake is standing in for, so the request is
	// labelled with the party it was addressed to rather than with the loopback
	// address it is delivered to.
	c.Host = r.URL.Host
	return http.DefaultTransport.RoundTrip(c)
}

// ---------------------------------------------------------------------------
// The two runs
// ---------------------------------------------------------------------------

// TestAProviderModelIsServedEndToEndFromACopiedKey is I1's first half: the run
// of a repository whose provider keys are served. Its coder stage calls a model
// the installation's provider runs, through the run's own gateway; the gateway
// reaches the credentials service's provider route with the provider's name and
// no key; the service reads the entry the update's copy wrote, attaches the key
// it holds and forwards to the provider — which is served, and charged what it
// cost (the provider's own report plus the route's fee).
//
// Hand mutations this test fails on: the accessor left on the stub (no entry is
// read and the call is refused with provider_not_served); the copy entering the
// project-wide container's value or the wrong repository's (the provider
// receives a value the repository's own container does not hold); the route
// built with a credential of the job's rather than served (the job's
// environment would have to hold one, and this test asserts it holds none); the
// gateway settling the call at the table's estimate instead of the provider's
// report.
func TestAProviderModelIsServedEndToEndFromACopiedKey(t *testing.T) {
	w := newKeyE2EWorld(t)
	g := w.gateway(t, keyE2EModel)

	resp, answer := w.modelCall(t, g, keyE2EModel)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the run's model call is answered %d, want 200: %s", resp.StatusCode, answer)
	}
	if !strings.Contains(answer, "msg_fake") {
		t.Fatalf("the answer the agent read is not the provider's own: %s", answer)
	}

	// What the provider's endpoint was asked for, and with what: the call is
	// the run's own (the model it pinned), the key is the copy's value, and the
	// address is the provider's — the entry's base URL joined with the route's
	// endpoint, on the host the entry names.
	if got := w.provider.Count(); got != 1 {
		t.Fatalf("the provider was called %d times, want exactly once", got)
	}
	seen := w.provider.Seen()[0]
	if got, want := seen.Host, keyE2EProviderH; got != want {
		t.Errorf("the provider's call was addressed to %q, want %q", got, want)
	}
	if got, want := seen.URL.Path, "/api/v1/v1/messages"; got != want {
		t.Errorf("the provider's call reached %q, want the entry's base URL joined with the route's endpoint (%q)", got, want)
	}
	if got, want := seen.Header.Get("Authorization"), "Bearer "+w.value; got != want {
		t.Error("the provider's call did not carry the key the copy entered, under the entry's own auth shape")
	}
	if body := string(w.provider.Body(0)); !strings.Contains(body, keyE2EModel) {
		t.Errorf("the body the provider received does not name the model the run pinned: %s", body)
	}

	// The money: the call settled on the provider's reported cost plus the
	// route's fee — money the run's own budget is charged (the stage's used,
	// and the ledger behind it) under the route that served it.
	//
	// No tier is recorded for it, and that is the shape of every provider
	// call: the tier is what a service's answer to a Messages call carries,
	// and a provider route relays the provider's own answer, which carries
	// none (gateway.serviceAnswer's needTier) — so a provider call settles by
	// its report, is charged, and lands in no tier's counter.
	rep := g.EndStage()
	if rep.Calls != 1 {
		t.Errorf("the stage settled %d calls, want 1", rep.Calls)
	}
	want := pricing.WithFee(pricing.Micros(keyE2EReportedUSD*1e6), keyE2EFee)
	if rep.Reported != pricing.Micros(keyE2EReportedUSD*1e6) {
		t.Errorf("the stage reports %d micros as the provider's own figure, want %d", rep.Reported, pricing.Micros(keyE2EReportedUSD*1e6))
	}
	if rep.Used != want {
		t.Errorf("the stage charged %d micros, want %d (the provider's report %d plus the %g%% route fee): a call that settled at the table's estimate would be a report this test is not reading",
			rep.Used, want, rep.Reported, keyE2EFee)
	}
	if got := rep.ByRoute[keyE2EProvider]; got != want {
		t.Errorf("the route's counter holds %d, want %d", got, want)
	}
	if len(rep.ByTier) != 0 {
		t.Errorf("a relayed provider call recorded a tier: %v", rep.ByTier)
	}
	noHalt(t, g)

	// The run reached the service — once, on the provider route, under the
	// provider's own name — and nothing leaked: the service's own operator log
	// holds no value of the key it attached.
	if got := w.svc.reached(); len(got) != 1 || got[0] != "POST "+credsvc.ProviderRoutePath {
		t.Errorf("the credentials service was reached with %v, want one POST to %s", got, credsvc.ProviderRoutePath)
	}
	assertNoValue(t, w.svcLog.String(), w.value)
}

// TestAClaudeModelThroughAProviderEndToEnd is I1's second half: the same run,
// the same route, the same copied key, and a Claude model. Release A ships
// D150's gate, so the service refuses the call — the provider's endpoint is
// never reached, the run is charged nothing, and the run is HALTED rather than
// told to retry (the refusal is a verdict about the route, not an outage).
//
// The refusal's own sentence names Check 50 in the service's operator log and
// nowhere the agent can read: the halt's detail is the gateway's constant for
// the class (D143), which is what the agent is shown.
func TestAClaudeModelThroughAProviderEndToEnd(t *testing.T) {
	w := newKeyE2EWorld(t)
	g := w.gateway(t, keyE2EClaude)

	resp, answer := w.modelCall(t, g, keyE2EClaude)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("a Claude model through a provider key is served (%d), and this release's gate refuses it: %s", resp.StatusCode, answer)
	}
	h := w.halt(t, g)
	if !strings.Contains(h.Detail, gateway.ErrorStateUnavailable) {
		t.Errorf("the halt names %q, want the class of the refusal the service answered (%s)", h.Detail, gateway.ErrorStateUnavailable)
	}
	if strings.Contains(answer, "Check 50") || strings.Contains(h.Detail, "Check 50") {
		t.Errorf("the agent is told the service's own sentence (%q), and D143 keeps it in the service's log:\n%s", h.Detail, answer)
	}

	// Nothing was spent and nothing was reached: the provider's endpoint was
	// never called, and the stage holds money for nothing.
	//
	// The refusal IS a call the stage counted (one that carried no report and
	// cost nothing): the gateway did send it, and a stage that hid it would
	// report a run whose calls and whose answers do not add up. What must be
	// empty is every figure money is written from.
	if got := w.provider.Count(); got != 0 {
		t.Errorf("the provider was called %d times, and the gate refuses before the key is ever attached", got)
	}
	rep := g.EndStage()
	if rep.Used != 0 || rep.Notional != 0 || rep.Reported != 0 || rep.Overrun != 0 || rep.Unreconciled != 0 {
		t.Errorf("the refused stage reports %+v, want nothing charged, nothing notional and no figure from the provider", rep)
	}
	if len(rep.ByTier) != 0 || len(rep.ByRoute) != 0 || len(rep.ByModel) != 0 {
		t.Errorf("the refused stage wrote money counters: by tier %v, by route %v, by model %v", rep.ByTier, rep.ByRoute, rep.ByModel)
	}
	if rep.UnreportedCalls != 1 {
		t.Errorf("the refused stage counts %d unreported calls, want the one call it sent and got no report for", rep.UnreportedCalls)
	}

	// The refusal is the service's, it is about Check 50, and the operator —
	// and not the agent — is who reads it.
	log := w.svcLog.String()
	if !strings.Contains(log, "Check 50") {
		t.Errorf("the service's own log line does not name the gate that refused the call:\n%s", log)
	}
	if got := w.svc.reached(); len(got) != 1 || got[0] != "POST "+credsvc.ProviderRoutePath {
		t.Errorf("the credentials service was reached with %v, want one POST to %s", got, credsvc.ProviderRoutePath)
	}
	assertNoValue(t, log, w.value)
}

// noHalt fails the test if the gateway halted the stage: a served call is not a
// refusal, and a halt here is the run stopping on a call it was served.
func noHalt(t *testing.T, g *gateway.Server) {
	t.Helper()
	select {
	case h := <-g.Halted():
		t.Fatalf("the run was halted on a served call: %s (%s)", h.Detail, h.Reason)
	default:
	}
}
