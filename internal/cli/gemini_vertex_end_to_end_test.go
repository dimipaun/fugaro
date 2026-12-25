package cli

//fugaro:labels unplaced

// GV4's end-to-end test: a coder stage runs on a mapped Gemini model through
// the chain, and the project's Vertex answers it.
//
// It is the whole path and no stub on any of it. The project's published node
// carries the table — read through the service's own RTDB reader, so the entry,
// its admission and the allow-list are the ones an operator would publish —
// the credentials service is the real credsvc.Server over a fake database and a
// loopback listener, the run is served by the gateway the runner builds for a
// service-served repository, and the world outside is a fake: Vertex's own
// publisher endpoint on one loopback listener, and the service's identity a
// service-account file whose token endpoint is another.
//
// What it proves, and where each claim is read:
//
//   - the call goes to Vertex's GOOGLE publisher, at the region the service
//     runs in and under the map's own spelling of the model (GV3) — not under
//     the canonical id the agent asked with, which is the mistake this wire
//     makes easy (the fake Vertex's URL and body).
//   - it is made on the SERVICE's own identity: the access token of the
//     service-account file this test planted, never the agent's key.
//   - the answer the agent reads is a streamed Anthropic answer with a tool
//     call in it, translated back from Vertex's GenerateContentResponse (GV2).
//   - the step's own record names the source, the model and no fallback, and
//     the gateway drops all three from what the agent is handed (D143).
//   - the call is priced at the Gemini row and settled against the run's cap:
//     the ledger's dollars are the table's own figure for the tokens the
//     translated answer reported.
//   - a cap that cannot hold the call refuses it before the service — and so
//     before Vertex — is reached at all.
//
// The models, the fake Vertex's answer and the region are this file's own
// values; the answer's shape is the one credsvc's recorded pair pins
// (internal/credsvc/testdata/vertex_gemini_stream/stream_tool_call.google.json),
// and the tool call's thought signature is that pair's value. Nothing here is,
// or looks like, a credential: every value is generated at run time by
// e2eValue, and the one token the assertions read is the fake's own answer.

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/task"
)

var gvJobAccount = credsvc.ProfileJobAccount(gvFirebase)

const (
	// gvRepo, gvProvider, gvProject and gvFirebase are the installation the run
	// belongs to: the repository its job account is bound to, and the fugaro and
	// Firebase project names its run identity is verified against.
	gvRepo     = "acme/app"
	gvProvider = "github"
	gvProject  = "aurora"
	gvFirebase = "proj-1234"
	// gvJob and gvJobAccount are the run's job: the name it presents and the
	// service account Cloud Run IAM admits, which is what binds the call to one
	// repository.
	gvJob = "fugaro-gemini-job"
	// gvModel is the canonical id the coder's calls name, gvSpelling is how the
	// map writes it on Vertex, and gvRegion and gvGCPProject are the two facts a
	// Vertex call is built from (FUGARO_REGION, FUGARO_GCP_PROJECT).
	gvModel       = "google/gemini-3-flash"
	gvSpelling    = "gemini-3-flash"
	gvRegion      = "europe-west4"
	gvGCPProject  = "vertex-proj"
	gvVertexHost  = gvRegion + "-aiplatform.googleapis.com"
	gvVertexPath  = "/v1/projects/" + gvGCPProject + "/locations/" + gvRegion + "/publishers/google/models/" + gvSpelling
	gvPattern     = "google/gemini-*"
	gvInputTokens = 700
	// gvOutputTokens is what the answer's last chunk reports as generated:
	// candidatesTokenCount 30 plus thoughtsTokenCount 100, as the recorded pair
	// writes it.
	gvOutputTokens = 130
)

// Minted now: the service refuses a run ID past credsvc's maxRunDays.
var gvRun = computeRunID(time.Now(), "e4b7")

// gvCallBody is one coder call: a Gemini model, the caller's own `stream`
// member and a tool with an object schema — the members a harness really sends
// and the translation must carry.
const gvCallBody = `{"model":"` + gvModel + `","max_tokens":1024,"stream":true,` +
	`"tools":[{"name":"read_file","description":"read a file",` +
	`"input_schema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}],` +
	`"messages":[{"role":"user","content":"read a.txt"}]}`

// gvStreamAnswer is what the fake Vertex answers a streamGenerateContent with:
// the JSON array Vertex's Google publisher streams, holding a text part, a
// functionCall part with the thought signature Gemini 3 checks, and a last chunk
// that reports the usage this call is priced by.
const gvStreamAnswer = `[` +
	`{"candidates":[{"content":{"role":"model","parts":[{"text":"Reading "}]},"index":0}],` +
	`"usageMetadata":{"promptTokenCount":700,"totalTokenCount":700}},` +
	`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"read_file","args":{"path":"a.txt"}},` +
	`"thoughtSignature":"dmVydGV4LWdlbWluaS0zLXRob3VnaHQtc2lnbmF0dXJlLTAwMDE="}]},"index":0}]},` +
	`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"STOP","index":0}],` +
	`"usageMetadata":{"promptTokenCount":700,"candidatesTokenCount":30,"thoughtsTokenCount":100,"totalTokenCount":830},` +
	`"responseId":"gv4-stream"}]`

// ---------------------------------------------------------------------------
// The installation as a run sees it
// ---------------------------------------------------------------------------

// vertexWorld is one installation serving a Gemini model from its own Vertex:
// the published node, the service over it, the world outside and the two
// identities of a run.
type vertexWorld struct {
	t      *testing.T
	db     *gcpfake.RTDB
	client *rtdb.Client
	side   *e2eSide
	svc    *e2eService
	google *e2eGoogle
	now    time.Time
	slug   string
	repo   string
	// token is the access token the fake Google token endpoint issues, which is
	// what every Vertex call must carry: it is the service's own identity and
	// the one fact that says the call was not made on the agent's key.
	token string
}

// vertexWorldUp builds the whole serving side: a fake database with the node an
// operator publishes, the credentials service over it, and the two fakes the
// service reaches — Vertex's Google publisher and the token endpoint its own
// identity comes from.
func vertexWorldUp(t *testing.T) *vertexWorld {
	t.Helper()
	w := &vertexWorld{t: t, now: time.Now()}
	w.slug = gvSlug(t)
	w.repo = gvCanonical(t)
	w.db = gcpfake.NewRTDB(t)
	client, err := rtdb.New(w.db.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatalf("the fixture database's client: %v", err)
	}
	w.client = client
	w.db.Set(projectpolicy.PathShared(), vertexSharedNode())
	w.side = newE2ESide(t, "the installation's")
	w.svc = newE2EService(t, "the installation's credentials service", w.side)
	w.google = newE2EGoogle(t)

	// The world outside this service's own two parties: Vertex's Google
	// publisher for the region the service runs in, which answers the recorded
	// wire, and the token endpoint the service's own identity is minted at.
	w.side.outside.allow(t, gvVertexHost)
	w.side.outside.answer(gvVertexHost, func(*http.Request, []byte) e2eAnswer {
		return e2eAnswer{status: http.StatusOK, body: []byte(gvStreamAnswer)}
	})
	w.token = vertexIdentity(t)

	w.answers()
	return w
}

// vertexSharedNode is the project's published node: the allow-list that pins the
// Gemini model (the one model rule this service holds every call to), the
// repository, and the table GV4 is about — one entry answering the canonical
// Gemini IDs through the project's Vertex, admitted to this repository on the
// source itself (D3182).
func vertexSharedNode() json.RawMessage {
	return json.RawMessage(`{"version": ` + strconv.Itoa(projectpolicy.Version) + `,` +
		`"budget": {"mode": "enforce", "per_run_usd": 5, "allowed_models": ["` + gvModel + `"]},` +
		`"allow_repos": ["` + gvCanonicalRaw() + `"],` +
		`"model_routing": {"entries": [{"match": "` + gvPattern + `", "chain": ` +
		`[{"kind": "vertex", "admit": ["` + gvCanonicalRaw() + `"]}]}]}}`)
}

// vertexIdentity points Application Default Credentials at a credential file of
// this test's own: a service-account key whose token endpoint is a loopback
// fake, so the token every Vertex call carries is this test's answer and the
// service's own identity is a fact the assertions can read. The file is the
// only seam this needs — vertexTokenFor is credsvc's, and everything above it
// (the header build, the scrub of the caller's own tokens) is the real code.
func vertexIdentity(t *testing.T) string {
	t.Helper()
	token := e2eValue(t, "vertex-token")
	tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "token_type": "Bearer", "expires_in": 3600})
	}))
	t.Cleanup(tok.Close)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("the fixture's service-account key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("the fixture's service-account key: %v", err)
	}
	pk := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	cred, err := json.Marshal(map[string]string{
		"type": "service_account", "project_id": gvGCPProject, "private_key_id": "gv4",
		"private_key": string(pk), "client_email": "vertex-service@vertex-proj.iam.gserviceaccount.com",
		"token_uri": tok.URL,
	})
	if err != nil {
		t.Fatalf("the fixture's service-account file: %v", err)
	}
	path := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(path, cred, 0o600); err != nil {
		t.Fatalf("writing the fixture's service-account file: %v", err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", path)
	t.Setenv("FUGARO_GCP_PROJECT", gvGCPProject)
	t.Setenv("FUGARO_REGION", gvRegion)
	return token
}

// answers builds the installation's credentials service over the fixture's
// database, as internal/cli/credentials_serve.go builds a deployment's: the
// same bundle loader, the same stores, the one client every outbound call goes
// through, and the caller table that binds a job account to its repository.
func (w *vertexWorld) answers() {
	t := w.t
	cfg := e2eBaseConfig(w.svc, w.side, w.client)
	cfg.Policy = pjPolicy{inner: cfg.Policy, repos: []string{w.repo}}
	auth, err := credsvc.NewAuthenticator(credsvc.AuthConfig{
		Project:         gvProject,
		FirebaseProject: gvFirebase,
		Audience:        w.svc.address(),
		GCPProject:      gvFirebase,
		Outcomes:        credsvc.RTDBOutcomes{DB: w.client},
		Keys:            w.google.runs,
		JobKeys:         w.google.jobs,
		Now:             func() time.Time { return w.now },
	})
	if err != nil {
		t.Fatalf("the fixture's credentials service's front door could not be built: %v", err)
	}
	cfg.GCPProject = gvFirebase
	cfg.Auth = auth
	srv, err := credsvc.NewServer(cfg)
	if err != nil {
		t.Fatalf("the fixture's credentials service could not be built: %v", err)
	}
	w.svc.answers(srv)
}

// ---------------------------------------------------------------------------
// The run: its two identities and its gateway
// ---------------------------------------------------------------------------

// gvSlug is the repository's storage slug, by the CLI's own derivation, and
// gvCanonical its canonical name, in the spelling an admission list uses.
func gvSlug(t *testing.T) string {
	t.Helper()
	slug, err := task.Slug(gvProvider, gvRepo)
	if err != nil {
		t.Fatalf("task.Slug(%q, %q): %v", gvProvider, gvRepo, err)
	}
	return slug
}

func gvCanonical(t *testing.T) string {
	t.Helper()
	name, err := projectpolicy.Canonical(gvProvider, gvRepo)
	if err != nil {
		t.Fatalf("projectpolicy.Canonical(%q, %q): %v", gvProvider, gvRepo, err)
	}
	return name
}

// gvCanonicalRaw is the same name for a hand-written node, which cannot call
// gvCanonical (it is built before a *testing.T is in hand).
func gvCanonicalRaw() string { return gvProvider + "/" + gvRepo }

// runToken is the run's Firebase ID token: the identity credsvc verifies, whose
// fs and frp claims are the repository's slug and its canonical name — a run
// identity carries both (T8, R1) — and whose fr claim is the run's id.
func (w *vertexWorld) runToken() string {
	claims := map[string]any{
		"aud":     gvFirebase,
		"iss":     "https://securetoken.google.com/" + gvFirebase,
		"sub":     "r~" + w.slug + "~" + gvRun,
		"user_id": "r~" + w.slug + "~" + gvRun,
		"fs":      w.slug,
		"fr":      gvRun,
		"frp":     gvCanonical(w.t),
		"fp":      gvProject,
		"fb":      "fugaro/" + gvRun,
		"iat":     w.now.Unix(),
		"exp":     w.now.Add(time.Hour).Unix(),
		"fx":      w.now.Add(time.Hour).UnixMilli(),
	}
	maps.Copy(claims, pjClaims("web", w.repo))
	return w.google.runs.sign(w.t, claims)
}

// jobToken is the job account's Google ID token for the service's own address,
// which is the identity Cloud Run IAM admits.
func (w *vertexWorld) jobToken() string {
	return w.google.jobs.sign(w.t, map[string]any{
		"iss":            "https://accounts.google.com",
		"aud":            w.svc.address(),
		"sub":            gvJobAccount,
		"email":          gvJobAccount,
		"email_verified": true,
		"iat":            w.now.Unix(),
		"nbf":            w.now.Unix(),
		"exp":            w.now.Add(time.Hour).Unix(),
	})
}

// gateway starts the run's own gateway over the service, exactly as
// internal/runner starts one for a run whose model path is the service: a
// Service upstream, no key and no table, the two chain hooks, and the cap the
// run was launched with.
func (w *vertexWorld) gateway(ctx context.Context, cap pricing.Micros) (*gateway.Server, *chainAnswers) {
	t := w.t
	jobTok, runTok := w.jobToken(), w.runToken()
	var answers chainAnswers
	g, err := gateway.Start(ctx, gateway.Options{
		Upstream: gateway.Upstream{
			Kind:    gateway.KindService,
			BaseURL: w.svc.address(),
			Service: &gateway.Service{
				IDToken:    func(context.Context) (string, error) { return jobTok, nil },
				RunIDToken: func() string { return runTok },
				Job:        gvJob,
			},
		},
		ChainServed:     gateway.ChainServed(true),
		OnChainAnswer:   answers.fold,
		OnServiceAnswer: answers.answer,
		Prices:          pricing.Embedded(),
		Mode:            gateway.Enforce,
		Cap:             cap,
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("the run's gateway could not be started: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = g.Close(c)
	})
	g.BeginStage(gateway.Stage{Name: "coder", Model: gvModel})
	return g, &answers
}

// modelCall is the coder's call through the run's gateway. The three members of
// the chain's answer are the run's own accounting of which source served, which
// D143 keeps from the agent: the gateway folds them into the step's record and
// drops them from what the agent is handed, so what a test reads of the source
// is answers.last and never a header here.
func (w *vertexWorld) modelCall(t *testing.T, g *gateway.Server) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, g.URL()+credsvc.MessagesPath, strings.NewReader(gvCallBody))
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
	answer, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, h := range []string{credsvc.HeaderSource, credsvc.HeaderFallback, credsvc.HeaderModel} {
		if got := resp.Header.Get(h); got != "" {
			t.Errorf("the agent's answer carries %s=%q, want it dropped: the source a call was served by is the run's own accounting and is never handed to the agent (D143)", h, got)
		}
	}
	return resp, string(answer)
}

// ---------------------------------------------------------------------------

// TestGeminiOnVertexEndToEnd is GV4's own test.
func TestGeminiOnVertexEndToEnd(t *testing.T) {
	ctx := context.Background()
	w := vertexWorldUp(t)

	t.Run("a coder stage runs on a Gemini model through the chain", func(t *testing.T) {
		g, answers := w.gateway(ctx, pricing.Micros(50_000_000))
		resp, body := w.modelCall(t, g)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the coder's call is answered %d, want 200: %s", resp.StatusCode, body)
		}
		if got := w.svc.reached(); len(got) == 0 {
			t.Error("the credentials service was never reached, so nothing about this run was served by the chain")
		}

		// The call Vertex received: the Google publisher, at the region this
		// installation runs in, under the map's own spelling of the model.
		call := w.side.outside.callTo(t, gvVertexHost, ":"+"streamGenerateContent")
		if call.path != gvVertexPath+":streamGenerateContent" {
			t.Errorf("Vertex was asked for %q, want %q: which publisher and which spelling a model is sent under is the "+
				"checked-in map's answer, and the canonical id the agent asked with is not Vertex's own id for it",
				call.path, gvVertexPath+":streamGenerateContent")
		}
		if call.auth != "Bearer "+w.token {
			t.Errorf("Vertex's Authorization is not the service's own access token: a Vertex call is served on the " +
				"service's identity and out of no credential of the run's")
		}
		for _, want := range []string{`"functionDeclarations"`, `"contents"`, `"read_file"`} {
			if !strings.Contains(call.body, want) {
				t.Errorf("the request Vertex received carries no %s: the call reached the publisher untranslated: %s", want, call.body)
			}
		}
		if strings.Contains(call.body, gvModel) || strings.Contains(call.body, `"model"`) {
			t.Errorf("the request Vertex received names a model in its body: this publisher takes the model from the path "+
				"alone, and the id that reached it is the canonical one rather than the map's spelling: %s", call.body)
		}

		// The answer the agent reads: Vertex's own answer translated back into
		// the stream a harness reads, with the tool call in it and the usage the
		// call is priced by.
		for _, want := range []string{`"type":"tool_use"`, `"name":"read_file"`, `"type":"message_start"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the agent's answer carries no %s, so this is not the streamed Anthropic answer the translation "+
					"writes: %s", want, body)
			}
		}
		if !strings.Contains(body, `"input_tokens":`+strconv.Itoa(gvInputTokens)) ||
			!strings.Contains(body, `"output_tokens":`+strconv.Itoa(gvOutputTokens)) {
			t.Errorf("the agent's answer does not report the usage the answer carried (%d in, %d out), so the gateway "+
				"priced a call nobody measured: %s", gvInputTokens, gvOutputTokens, body)
		}

		// The step's own record: the source, the model, and the fallback flag.
		step := answers.last(t)
		if step.Source != (routing.SourceName{Kind: routing.KindVertex}) {
			t.Errorf("the step's record names the source %+v, want the project's Vertex: the table's entry names one "+
				"source and it is the one that served", step.Source)
		}
		if step.Fallback {
			t.Error("the step's record flags a fallback, and the chain's FIRST source served the call")
		}
		if step.Model != gvModel {
			t.Errorf("the step's record names the model %q, want %q: the canonical id is what the gateway prices the call by",
				step.Model, gvModel)
		}

		// Priced and settled against the cap: the run's dollars are the Gemini
		// row's own figure for the tokens the answer reported.
		m, ok := pricing.Embedded().Lookup(gvModel)
		if !ok {
			t.Fatalf("the price table has no row for %s, so a run calling it could not be priced at all", gvModel)
		}
		want := m.Rates.Cost(pricing.Usage{Input: gvInputTokens, Output: gvOutputTokens})
		ledger := g.Ledger()
		if ledger.Used != want {
			t.Errorf("the run's ledger counts %d µ$ for the call, want %d: the answer reported %d in and %d out, and the "+
				"priced row is the one the model ID names", ledger.Used, want, gvInputTokens, gvOutputTokens)
		}
		if ledger.Granted != pricing.Micros(50_000_000) {
			t.Errorf("the ledger grants %d µ$, want the run's cap (50000000): a settled call is charged against the cap "+
				"the run was launched with", ledger.Granted)
		}
		if ledger.FallbackUSD != 0 {
			t.Errorf("the run's ledger counts %d µ$ of fallback money, want none: the chain's first source served the call",
				ledger.FallbackUSD)
		}
	})

	t.Run("a cap that cannot hold the call refuses it before Vertex", func(t *testing.T) {
		// The call's worst case is far over this cap, so the gateway refuses it
		// itself — before the service, and therefore before Vertex — and the run
		// is halted rather than served under a cap nobody could keep.
		g, _ := w.gateway(ctx, pricing.Micros(100))
		resp, body := w.modelCall(t, g)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("the call is answered %d under a cap of 100 µ$, want 403: %s", resp.StatusCode, body)
		}
		if n := len(w.side.outside.answered()); n != 1 {
			t.Errorf("Vertex saw %d calls, want the one the first gateway made: a call the run's cap cannot hold is refused "+
				"before the credentials service is asked, so nothing of it reaches Vertex", n)
		}
		if got := g.Ledger().Used; got != 0 {
			t.Errorf("the refused call left %d µ$ in the ledger, want none: nothing was served", got)
		}
	})
}
