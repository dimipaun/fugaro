package cli

//fugaro:labels pause

// pause_end_to_end_test.go is I2 of docs/model-credentials-routing: the
// integration proof of slice 6, and the test that made the two stubs C3 left
// behind (internal/runner/suspend_stub.go and
// internal/orchestrator/resume_stub.go) impossible to keep.
//
// What it drives is one chain, end to end, over the fakes and nothing else: a
// run of a migrated installation whose every source is exhausted, so the
// credentials service answers `pause`; the run itself saves its session, pushes
// its checkpoint, posts `/pause`, ends `paused` and releases its budget lease;
// the orchestrator's own pass reads the node the service wrote, finds it due
// once the clock has passed the instant the SERVICE chose, and reissues the
// chain once; and the resumed run reads the paused run's pause.json, restores
// its session, draws on the launcher's own pool and finishes.
//
// The two seams this test exists for are the ones I2 un-stubbed, and neither is
// reachable any other way from here: runner.Suspend runs on the run's own
// exhausted-answer path (internal/runner/creds_wait.go), reached because the
// scripted stage really makes an HTTP call through the run's gateway to the
// real credentials service, and orchestrator.ResumePauses runs on a
// PauseReader/ResumeLauncher this file supplies — the CLI's own daemon wiring
// for those two is a later task's, and a test that waited for it would be
// testing the wrong side.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"
	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repourl"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/watch"
)

// The fixture's own names. Where I1's fixture already has one (chainAppRepo,
// chainAppAccount, chainLauncher) this file uses it, so a run this test drives
// and a run I1 drives cannot disagree about which repository or which account
// they are.
const (
	// pauseRecordedRunID and pauseRecordedResumeID are what the recorded
	// documents call this test's two runs.
	pauseRecordedRunID    = "20261130-120000-9a11"
	pauseRecordedResumeID = "20261130-130000-9a22"
	// pauseOrchestrator is the installation's resident orchestrator: the service
	// account class whose grant is the only one a `resumes` may travel on
	// (D3186, D3189). Its presence in the roster is what makes the service
	// answer `pause` at all (hasOrchestrator), and a world without it is one of
	// the cases that halts at once.
	pauseOrchestrator = "fugaro-orchestrator-1a2b3c@proj-1234.iam.gserviceaccount.com"
	// pauseSession is the work session the scripted stage runs in, which is what
	// the pause saves and the resume restores.
	pauseSession = "1f0b5b7a-6c2e-4d4a-9f3b-2c1d7e8a9b0c"
	// pauseOwner is the person the run was launched by: the slip's launcher, the
	// owner the pause is recorded with, and the person whose pool a resume draws
	// on (D3191). It is the chain fixture's launcher, which the service's roster
	// admits.
	pauseOwner = chainLauncher
	// pausePR is the pull request the chain is on: a resumed run is a follow-up
	// of the run it continues, so its task must name the pull request the paused
	// one paused on (task.Spec.Resumes's own rule).
	pausePR = 7
	// pauseNamedPool is the pool every launch of this fixture names with `--pool`:
	// the migrated installation's own craft pool, which the repository's account
	// is served from (chainInstallationYAML's `pools: [cascade]`). It is named so
	// that the pause the service records carries a pool at all — the record's
	// Pool is the paused launch's `--pool` and nothing else — which is what makes
	// "the resumed run draws on the original launcher's pool" a comparison
	// between two non-empty names rather than between two empty strings (D3191).
	pauseNamedPool = "cascade"
	// pauseTicketRuntime is the runtime the fixture's launch asks each run's
	// identity for: the same six hours the sealed token's own FX carried before
	// LM18. It is well under the service's ceiling (identityMaxRuntime) and past
	// every instant this fixture's clock advances to while a run is live.
	pauseTicketRuntime = 6 * time.Hour
)

// pauseRunID is the run the chain starts at, and pauseResumeID the run the
// orchestrator starts to continue it. Minted now: the service refuses a run ID
// past credsvc's maxRunDays.
var (
	pauseRunID    = computeRunID(time.Now().Add(-time.Hour), "9a11")
	pauseResumeID = computeRunID(time.Now(), "9a22")
)

// pauseWorld is I1's migrated installation with the two things a hermetic run
// over it needs that a deployment gets from the platform (an Identity Toolkit
// that signs the run identities this service verifies, and a metadata server
// that signs the job's own), plus the runs bucket and git host the run is
// driven over.
//
// The clock is I1's own `now` field, read by the service's own
// `func() time.Time { return w.now }` closure: advancing it is one write and
// every side — the service's decision, the runner's clock and every identity
// this fixture mints — moves together.
type pauseWorld struct {
	*chainWorld
	t    *testing.T
	itk  *httptest.Server
	meta *httptest.Server
	iam  *gcpfake.IAMCredentials

	raw    *blob.Bucket
	bucket *blobx.Bucket
	store  *runstore.Store
	// tickets is the identity ticket of each run's launch, by run id: the value
	// the execution carries under identitywire.TicketEnv and the run claims its
	// identity with (LM6, LM7). A launcher of this release signs nothing
	// itself, so a run whose launch was issued no ticket has no identity to
	// claim and stops at bootstrap.
	tickets map[string]string
	remote  string
	prov    *fake.Provider
	work    string
	state   string
	managed string
	logs    *lockedSlogBuf
	// svcLog is the credentials service's own log: the decision line and the
	// continue line the three outcomes are read back from.
	svcLog lockedSlogBuf

	// rewrites is the fixture's git host, held here rather than installed once:
	// a `insteadOf` rewrite of the repository's own origin URL hides the
	// repository from checkoutRoot (git remote get-url applies the rewrite), and
	// the launcher's reads have to run without it.
	rewrites        map[string]string
	gitConfigGlobal string

	// orchestrator is whether the installation has a resident orchestrator, and
	// pauseBlock the published pause settings: both live on the published node,
	// which the service reads at every decision.
	orchestrator bool
	pauseBlock   map[string]any
}

// pauseWorldUp brings the fixture installation up: I1's own world (the previous
// version's config migrated by the real update door, the local config read back,
// the service side built) with the service rebuilt over the same database with
// this file's roster and orchestrator switch.
// pauseJobName is the Cloud Run job the run is in: the profile job the
// published mapping gives the workflow (J5d-a). The service places a run by the
// job its call reports, so this is the name Deps.Execution carries and the
// name the metadata stand-in answers with.
var pauseJobName = gcp.ProfileJobName("standard", "app-web")

func pauseWorldUp(t *testing.T) *pauseWorld {
	t.Helper()
	f, roots := chainInstallation(t)
	chainMigration(t, f)
	w := &pauseWorld{
		chainWorld: chainWorldUp(t, f, roots), t: t,
		iam: gcpfake.NewIAMCredentials(t), logs: &lockedSlogBuf{}, orchestrator: true,
	}
	w.iam.AddSigner(testutil.BudgetSigner)
	// The one seam this fixture moves on the service's side, exactly as
	// launch_identity_e2e_test.go does: where the service's own credential comes
	// from. Every run's identity is signed over this fixture's IAM endpoint, and
	// the claims, the checks and the record are the real code.
	prevSigner := credsvc.IdentitySignerFor
	credsvc.IdentitySignerFor = func(_ context.Context, email string) (token.Signer, error) {
		return token.NewIAMSigner(email,
			oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.fixture"}),
			token.WithIAMEndpoint(w.iam.URL))
	}
	t.Cleanup(func() { credsvc.IdentitySignerFor = prevSigner })
	w.itk = w.identityToolkit()
	w.meta = w.metadataServer()
	w.publish(t)
	w.pauseAnswers()
	// The world's own database records, which `fugaro update` leaves behind: the
	// budget backend the run opens a session against. I1's fixture never needs
	// them, so they are written here rather than in the shared setup.
	micros := func(v budget.Micros) *budget.Micros { return &v }
	f.db.Set(budget.PathMode, "observe")
	f.db.Set(budget.PathLimits, budget.Limits{MaxReserveMicros: micros(5_000_000)})
	f.db.Set(budget.PathCapsGlobal, budget.GlobalCaps{DailyMicros: micros(150_000_000), PerRunMicros: micros(20_000_000)})
	appSlug := chainSlug(t, chainProviderA, chainAppRepo)
	f.db.Set(budget.PathCapsRepo(appSlug), budget.RepoCaps{
		DailyMicros: micros(60_000_000), PerRunMicros: micros(20_000_000), Repo: chainAppRepo})
	// After the seeds above: they replace the config subtree the marker lives in.
	f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	w.host(t)
	return w
}

// publish writes the installation's published node: what the migration wrote,
// with this file's members — the orchestrator switch and the pause block —
// applied on top. mutate is nil for the defaults.
func (w *pauseWorld) publish(t *testing.T, mutate ...func(node map[string]any)) {
	t.Helper()
	node, _ := w.f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if node == nil {
		t.Fatalf("the migration published no policy node at %s, so there is nothing to turn on", projectpolicy.PathShared())
	}
	node["orchestrator_enabled"] = w.orchestrator
	// Every run is in a profile job, which only a profile and the workflow's
	// mapping place (J5d-a).
	// The policy is read now that the run is placed, so its allow-list names the
	// reviewer the layer pins as well.
	if b, ok := node["budget"].(map[string]any); ok {
		b["allowed_models"] = []string{chainModel, "claude-opus-5"}
	}
	if node["workflow_images"] == nil {
		key, err := projectpolicy.WorkflowImageKey(chainProviderA, chainAppRepo, "app")
		if err != nil {
			t.Fatal(err)
		}
		node["job_shapes"] = map[string]any{"standard": map[string]any{"provider": chainProviderA, "cpu": 2, "memory": "4Gi", "timeout_class": "6h"}}
		node["workflow_images"] = map[string]any{strings.ReplaceAll(key, "/", "%2F"): "app-web"}
		// The service holds a ticket's job to the repository's own entry
		// (RS1), so the repository maps to the job its workflow runs in.
		node["repo_images"] = map[string]any{strings.ReplaceAll(chainCanonical(t, chainProviderA, chainAppRepo), "/", "%2F"): "app-web"}
	}
	if w.pauseBlock != nil {
		node["pause"] = w.pauseBlock
	}
	for _, m := range mutate {
		m(node)
	}
	w.f.db.Set(projectpolicy.PathShared(), node)
}

// pauseAnswers builds the installation's credentials service over the fixture's
// database, field for field as internal/cli/credentials_serve.go builds a
// deployment's — I1's own construction (chainWorld.answers) with the one member
// this test adds: the roster of orchestrator accounts, without which no
// installation has an orchestrator and nothing is ever paused (hasOrchestrator).
func (w *pauseWorld) pauseAnswers() {
	t := w.t
	auth, err := credsvc.NewAuthenticator(credsvc.AuthConfig{
		Project:              "aurora",
		FirebaseProject:      "proj-1234",
		Audience:             w.svc.address(),
		GCPProject:           "proj-1234",
		Keys:                 w.google.runs,
		JobKeys:              w.google.jobs,
		Outcomes:             credsvc.RTDBOutcomes{DB: w.db},
		LauncherAccounts:     []string{chainLauncher},
		OrchestratorAccounts: []string{pauseOrchestrator},
		Now:                  func() time.Time { return w.now },
	})
	if err != nil {
		t.Fatalf("the fixture's credentials service's front door could not be built: %v", err)
	}
	scope, err := credentialsIdentityScope(w.db, nil, "aurora")
	if err != nil {
		t.Fatalf("the fixture's launch-scope check could not be built: %v", err)
	}
	srv, err := credsvc.NewServer(credsvc.Config{
		Auth:            auth,
		AuditLog:        slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}),
		Bundles:         &credsvc.BundleLoader{Source: e2eBundle{chainBundleDoc(t)}},
		Policy:          credsvc.RTDBPolicy{DB: w.db},
		State:           &creds.RTDBStore{DB: w.db},
		Kills:           credsvc.RTDBKills{DB: w.db},
		Holds:           credsvc.RTDBHolds{DB: w.db},
		DB:              w.db,
		Probes:          w.db,
		Signs:           w.db,
		Slips:           &creds.RTDBStore{DB: w.db},
		BuildPairs:      &creds.RTDBStore{DB: w.db},
		WorkflowSecrets: credsvc.RTDBWorkflowSecrets{DB: w.db},
		Client:          w.side.outside.client(),
		GCPProject:      "proj-1234",
		Log:             slog.New(slog.NewTextHandler(&w.svcLog, nil)),
		// The identity half (LM18, C1): the issuer a launcher of this release
		// reaches for its run's ticket, and the run for the claim that turns it
		// into a token. Signer is the account the fixture's IAM endpoint signs
		// as (IdentitySignerFor below), the store is the real issuance record
		// (LM1) and the scope is the real launch-scope check (LM23, LM24) built
		// over the same database as the rest of this configuration.
		Identity: credsvc.IdentityConfig{
			Signer:     testutil.BudgetSigner,
			MaxRuntime: identityMaxRuntime,
			Store:      credsvc.NewIssuanceStore(w.db),
			Scope:      scope,
		},
		// The service's own clock, which is the fixture's: the pause's instant
		// and the resume's due date are both compared against it (Config.Now
		// and not AuthConfig's, which is the front door's).
		Now: func() time.Time { return w.now },
	})
	if err != nil {
		t.Fatalf("the fixture's credentials service could not be built: %v", err)
	}
	w.svc.answers(srv)
}

// ---------------------------------------------------------------------------
// The two stand-ins a deployment gets from the platform
// ---------------------------------------------------------------------------

// identityToolkit stands in for Firebase Auth's two calls, which in a
// deployment Google answers and which here must answer tokens the fixture's
// credentials service verifies. gcpfake's own Identity Toolkit signs with an
// HMAC of its own (its idToken), and credsvc.verifyRun reads RS256 against the
// key set `AuthConfig.Keys` publishes — so the exchange is the same exchange
// (the custom token the launcher sealed, the developer claims Firebase
// flattens) and only the signature is this fixture's own.
func (w *pauseWorld) identityToolkit() *httptest.Server {
	t := w.t
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		switch r.URL.Path {
		case "/v1/accounts:signInWithCustomToken":
			var req struct {
				Token string `json:"token"`
			}
			if err := json.Unmarshal(body, &req); err != nil || req.Token == "" {
				writeJSONBody(rw, map[string]any{"error": map[string]any{"code": 400, "message": "MISSING_CUSTOM_TOKEN"}})
				return
			}
			claims, err := tokenPayload(req.Token)
			if err != nil {
				writeJSONBody(rw, map[string]any{"error": map[string]any{"code": 400, "message": "INVALID_CUSTOM_TOKEN"}})
				return
			}
			uid, _ := claims["uid"].(string)
			extra, _ := claims["claims"].(map[string]any)
			writeJSONBody(rw, map[string]any{
				"idToken": w.idToken(uid, extra), "refreshToken": "rt-" + uid,
				"expiresIn": "3600", "isNewUser": true,
			})
		case "/v1/token":
			form, _ := url.ParseQuery(string(body))
			uid := strings.TrimPrefix(form.Get("refresh_token"), "rt-")
			writeJSONBody(rw, map[string]any{
				"access_token": w.idToken(uid, nil), "expires_in": "3600", "token_type": "Bearer",
				"refresh_token": form.Get("refresh_token"), "id_token": w.idToken(uid, nil), "user_id": uid,
			})
		default:
			t.Errorf("the identity toolkit was asked for %s, which is neither of the two calls Firebase Auth answers", r.URL.Path)
			http.NotFound(rw, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// idToken is one run's Firebase ID token as this fixture's service reads it: an
// RS256 token the fixture's own key signs, carrying the standard members Google
// writes with the custom token's developer claims flattened beside them — which
// is what budget/token's sameIdentity holds the exchange's answer to.
func (w *pauseWorld) idToken(uid string, extra map[string]any) string {
	now := w.now
	claims := map[string]any{
		"iss": "https://securetoken.google.com/proj-1234", "aud": "proj-1234",
		"sub": uid, "user_id": uid, "auth_time": now.Unix(),
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"firebase": map[string]any{"identities": map[string]any{}, "sign_in_provider": "custom"},
	}
	for k, v := range extra {
		claims[k] = v
	}
	return w.google.runs.sign(w.t, claims)
}

// metadataServer is the job's metadata server, which a deployment's platform
// serves: the Google ID token the run presents as its job identity, signed by
// the key set the service verifies (AuthConfig.JobKeys) and minted for the
// service's own address — the whole of the check Cloud Run IAM makes.
func (w *pauseWorld) metadataServer() *httptest.Server {
	t := w.t
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "identity") {
			// The platform answers other metadata reads too, and this fixture
			// has nothing to say about them: it answers nothing rather than
			// failing a run over a value none of these cases turns on.
			http.NotFound(rw, r)
			return
		}
		audience := r.URL.Query().Get("audience")
		if audience == "" {
			t.Error("the metadata server was asked for an identity with no audience")
		}
		_, _ = io.WriteString(rw, w.jobToken(chainAppAccount, audience))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ---------------------------------------------------------------------------
// The run's own documents and environment
// ---------------------------------------------------------------------------

// pauseRolePins is the layer's own word about the three role models a run behind
// a gateway must be priced by (config.CheckPins): the repository's file names
// one model and no roles, and a layer that carried that alone would be refused
// at bootstrap before the chain is ever reached. The coder is the chain's own
// model, so the call the scripted stage makes is the call the chain was written
// for; the reviewer is another family's, which D721's guard asks of a layer
// naming both levels (level 1 is the coder's slot).
const pauseRolePins = `version: 1
project: aurora
gcp_project: proj-1234
defaults:
  agent:
    model: ` + chainModel + `
    models: { coder: ` + chainModel + `, reviewer: claude-opus-5, background: claude-haiku-4-5 }
`

// pauseLayer is the project layer the run carries: the repository file's own
// lifted keys, exactly as `fugaro run` builds them (I1's newChainRun), with the
// role models beside them. Since S1 (D3237) the file names no model the merge
// keeps, so what the run calls is the layer's.
func pauseLayer() string {
	return testutil.MergePins(strings.Replace(testProjectLayer, testProjectLayerAgent, "", 1), pauseRolePins)
}

// pauseSpec is the task the launch left: one coding run of acme/app on the chain
// the migration wrote. The options carry what a resume names.
func (w *pauseWorld) pauseSpec(t *testing.T, run string, opts ...func(*task.Spec)) *task.Spec {
	t.Helper()
	layer := pauseLayer()
	spec := &task.Spec{
		Version: 1, RunID: run, Repo: chainAppRepo, Ref: "main", BaseBranch: "main",
		Workflow: "app", Task: "Add the thing", RequestedBy: pauseOwner,
		ProjectLayer: &task.ProjectLayer{YAML: layer, SHA256: config.LayerSum([]byte(layer))},
	}
	for _, o := range opts {
		o(spec)
	}
	return spec
}

// mint launches one run the way `fugaro run` does: the task it leaves in the
// bucket, the identity ticket it asks the fixture's own credentials service for
// and puts on the execution (LM6), and the slip entry the run's environment
// carries, granted over the same service by the launcher's own token.
//
// A resume's slip is minted here too, and on the LAUNCHER's own identity: the
// run's `resumes` sends the ask to the manual resume route, where the service
// holds the caller's principal to the launcher it recorded for that run's pause
// (`fugaro resume`'s own path).
func (w *pauseWorld) mint(t *testing.T, spec *task.Spec) string {
	t.Helper()
	// The launcher stands in the repository's own checkout: the run's document is
	// read at the ref it will check out, from the checkout the launcher is in
	// (cascadeRefConfig, checkoutRoot).
	t.Chdir(w.roots[chainAppRepo])
	w.offGitHost(t)
	defer w.onGitHost(t)
	if w.raw == nil {
		w.raw = memblob.OpenBucket(nil)
		t.Cleanup(func() { _ = w.raw.Close() })
		w.bucket = blobx.Wrap(w.raw)
		w.tickets = map[string]string{}
	}
	slug := chainSlug(t, chainProviderA, chainAppRepo)
	ctx := context.Background()
	w.store = runstore.Open(w.raw, slug, spec.RunID)
	if err := w.store.WriteTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	w.tickets[spec.RunID] = w.ticket(t, slug, spec)

	prevIdentity, prevWarn, prevGrant := slipIdentity, launchWarn, slipGrant
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: w.launcherToken()}, nil }
	// TestMain answers the grant call for every test that is not about the slip
	// itself (main_test.go); this one is, and it issues the real call against
	// the fixture's own service.
	slipGrant = slipGrantOverService
	var warned strings.Builder
	launchWarn = &warned
	t.Cleanup(func() { slipIdentity, launchWarn, slipGrant = prevIdentity, prevWarn, prevGrant })

	env, err := runSlipEnv(ctx, w.envOf(), spec, slug, chainAppAccount, w.svc.address())
	if err != nil {
		t.Fatalf("the launch's slip was refused: %v", err)
	}
	if len(env) != 1 {
		t.Fatalf("the launch hands the run the environment %v, want one entry: a run of a migrated installation is served under a slip (%s)", env, warned.String())
	}
	name, id, _ := strings.Cut(env[0], "=")
	if name != envSlip || !slipIDUsable(id) {
		t.Fatalf("the launch's environment entry is %q, want the run's slip id: %s", env[0], warned.String())
	}
	return env[0]
}

// ticket asks the installation's credentials service for one run's identity
// ticket, exactly as the launcher does (launchTicketFor): the launcher's own
// Google ID token is presented to the fixture's real service, and the ask names
// the run, the account the execution runs as, the branch it works on and the
// workflow it implements — the ingredients the service turns into the record's
// claims (R3, RS7).
//
// LM18 removed the bridge a launcher of the release behind signed a run's
// identity with: there is nothing to mint here, and the one source of a run's
// identity is this ask.
func (w *pauseWorld) ticket(t *testing.T, slug string, spec *task.Spec) string {
	t.Helper()
	ans, err := w.askTicket(t, slug, spec)
	if err != nil {
		t.Fatalf("asking the installation's credentials service for run %s's ticket: %v", spec.RunID, err)
	}
	if ans.Ticket == "" {
		t.Fatalf("the credentials service answered run %s's ask with no ticket: a run with no ticket has no identity to claim (LM6)", spec.RunID)
	}
	return ans.Ticket
}

// askTicket is ticket's ask, for a test the service refuses.
func (w *pauseWorld) askTicket(t *testing.T, slug string, spec *task.Spec) (identitywire.TicketResponse, error) {
	t.Helper()
	// TestMain answers the ticket ask with "not served" for every test that is
	// not about the identity route (main_test.go); this one is, so the ask is
	// the real one against the fixture's own service.
	prevAsk := launchAskTicket
	launchAskTicket = func(ctx context.Context, i *launchIssuer, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		return i.askRetry(ctx, req)
	}
	t.Cleanup(func() { launchAskTicket = prevAsk })
	i := &launchIssuer{service: w.svc.address(), now: w.now,
		identity: func(context.Context, string) (personMint, error) { return personMint{Token: w.launcherToken()}, nil }}
	return launchAskTicket(context.Background(), i, identitywire.TicketRequest{
		Slug: slug, Repo: chainCanonical(t, chainProviderA, chainAppRepo),
		Run: spec.RunID, Account: chainAppAccount, Launcher: pauseOwner,
		Branch: "fugaro/" + spec.RunID, MaxRuntimeSeconds: int(pauseTicketRuntime / time.Second),
		Workflow: spec.Workflow, Purpose: identitywire.PurposeCode,
		ProfileJob: pauseJobName,
	})
}

// envOf is the launch's own environment: the local config the update migrated,
// the pool the launch names (--pool), and a bucket nothing of this reads, since
// the run's document is read out of the checkout the launcher stands in
// (cascadeRefConfig, I1's own env()).
func (w *pauseWorld) envOf() *cloudEnv {
	return &cloudEnv{lc: w.lc, runPool: pauseNamedPool, bucket: blobx.Wrap(memblob.OpenBucket(nil))}
}

// runEnv is the environment the run is handed: what a platform supplies a
// container (a PATH, a HOME, the metadata server's address, the model key the
// agent would be given) plus the three things this installation's job carries —
// the credentials service's address, the identity ticket the launcher was
// issued for this run (LM6) and the slip the launcher was granted.
func (w *pauseWorld) runEnv(t *testing.T, spec *task.Spec, slip string) []string {
	t.Helper()
	ticket, ok := w.tickets[spec.RunID]
	if !ok {
		t.Fatalf("run %s has no identity ticket: a launch of this release signs nothing itself and a run with no ticket stops at bootstrap (LM18)", spec.RunID)
	}
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"ANTHROPIC_API_KEY=test-key",
		"GCE_METADATA_HOST=" + strings.TrimPrefix(w.meta.URL, "http://"),
		providers.EnvCredentialsServiceURL + "=" + w.svc.address(),
		identitywire.TicketEnv + "=" + ticket,
		slip,
	}
}

// deps is the run's dependencies: the fixture's database and identity exchange
// as the project's backend, the provider its pull request is opened through, and
// the deployed job's name as the platform's report of the execution.
func (w *pauseWorld) deps(t *testing.T, spec *task.Spec, slip string, ag agent.Agent) runner.Deps {
	t.Helper()
	// ONE working directory for the whole world and not one per leg: a resumed
	// run restores a session whose record names the working directory it ran in,
	// and a deployment gives the resumed run the same one the paused run had
	// (session.go's own check of SessionMeta.WorkDir).
	if w.work == "" {
		tmp := t.TempDir()
		w.work, w.state = filepath.Join(tmp, "work"), filepath.Join(tmp, "state")
		w.managed = filepath.Join(tmp, "claude-code")
	}
	work, state, managed := w.work, w.state, w.managed
	if err := os.MkdirAll(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	spend, err := runner.SpendFromEnv(func(k string) (string, bool) {
		env := map[string]string{runner.BudgetModeEnv: "observe", runner.MaxRunUSDEnv: "20"}
		v, ok := env[k]
		return v, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	return runner.Deps{
		Store: w.store, OpenProvider: gitprov.Static(w.prov),
		Agent: ag, WorkDir: work, StateDir: state, Env: w.runEnv(t, spec, slip),
		// The repository's own remote, which the launcher puts on the execution:
		// this installation's acme/app runs in the repository's own job, and that
		// job clones the repository's remote and nothing else.
		Remote: w.remote,
		Log:    slog.New(slog.NewTextHandler(w.logs, nil)),
		// A run in the cloud, in the job the fixture's deployer would have built.
		Execution: "projects/proj-1234/locations/us-east5/jobs/" + pauseJobName + "/executions/" + pauseJobName + "-aaaaa",
		Project:   "aurora", Bucket: w.bucket, Now: func() time.Time { return w.now },
		Backend: runner.Backend{
			RTDBURL: w.f.db.URL, APIKey: testutil.BudgetAPIKey,
			// The identity ticket the launch was issued for this run, carried
			// into the run the way BackendFromEnv reads it out of the job's
			// environment: the run claims its identity with it at bootstrap
			// (LM7), and a run with no ticket has no identity at all.
			Ticket: w.tickets[spec.RunID],
			Tune: func(c *budget.Config) {
				c.IdentityURL, c.SecureTokenURL = w.itk.URL, w.itk.URL
				c.HeartbeatEvery, c.RetryEvery, c.CapRetryWait = 30*time.Millisecond, 20*time.Millisecond, 30*time.Millisecond
				c.StaleBackoff, c.KillRestart = 2*time.Millisecond, 100*time.Millisecond
				c.StreamBackoffMin, c.StreamBackoffMax = 10*time.Millisecond, 50*time.Millisecond
				if c.Grace == 0 || c.Grace == budget.DefaultGrace {
					c.Grace = 600 * time.Millisecond
				}
			},
		},
		Spend: spend, CancelPoll: 20 * time.Millisecond,
		ManagedSettingsPath: filepath.Join(managed, "managed-settings.json"),
	}
}

// host is the fixture's git host made local: the bare repository the run clones
// and pushes, and the rewrite that sends every URL the run might compute at it
// (sharedJobE2E's own fixture, over this test's repository).
func (w *pauseWorld) host(t *testing.T) {
	t.Helper()
	// The lifted keys are the layer's (pauseLayer): a default branch that writes
	// one is refused at bootstrap (XB2).
	file, _ := testutil.TakeFilePins(chainAppYAML, config.LiftedKeyPaths())
	files := map[string]string{"fugaro.yaml": file, "build.sh": "echo build\n", "test.sh": "echo test\n"}
	source := testutil.NewRemote(t, files)
	bare := filepath.Join(t.TempDir(), strings.ReplaceAll(chainAppRepo, "/", "-")+".git")
	if err := os.Rename(source, bare); err != nil {
		t.Fatal(err)
	}
	w.remote = bare
	// The run's pull request, which a resumed run continues and therefore reads
	// at its own bootstrap (Spec.Resumes needs branch, pr and previous_run): the
	// chain is one piece of work on one pull request, and the resumed run's task
	// names the one the paused run was on.
	w.prov = &fake.Provider{Repo: chainAppRepo, Remote: bare, State: fake.State{PRs: []fake.PRState{{
		PR:   gitprov.PR{Number: pausePR, URL: "https://github.com/" + chainAppRepo + "/pull/7"},
		Spec: gitprov.PRSpec{Branch: "fugaro/" + pauseRunID, Base: "main", Title: "Add the thing"},
	}}}}
	url, err := repourl.CloneURL(chainProviderA, chainAppRepo, "")
	if err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(t.TempDir(), "no-such-host")
	w.gitConfigGlobal = os.Getenv("GIT_CONFIG_GLOBAL")
	w.rewrites = map[string]string{
		"https://bitbucket.org/":                  absent + "/",
		"git@github.com:" + chainAppRepo + ".git": bare,
		url: bare,
	}
	w.onGitHost(t)
}

// onGitHost puts the fixture's host in place, which is what the run's own clone
// and push go by.
func (w *pauseWorld) onGitHost(t *testing.T) {
	t.Helper()
	urlRewrite(t, w.rewrites)
}

// offGitHost takes it away again, for the launcher's own reads: a rewrite of the
// repository's origin URL is a URL checkoutRoot no longer recognises, and a
// launcher that cannot find its own checkout serves the run no slip.
func (w *pauseWorld) offGitHost(t *testing.T) {
	t.Helper()
	if w.gitConfigGlobal == "" {
		_ = os.Unsetenv("GIT_CONFIG_GLOBAL")
		return
	}
	_ = os.Setenv("GIT_CONFIG_GLOBAL", w.gitConfigGlobal)
}

// ---------------------------------------------------------------------------
// The chain, and what makes it unusable
// ---------------------------------------------------------------------------

// chainNames is every source of the chain the migration wrote for model, as the
// names a mark is written under: a pool's members, a repository's own key.
func (w *pauseWorld) chainNames(t *testing.T, model string) []string {
	t.Helper()
	pol := publishedPolicy(t, w.f)
	if pol.ModelRouting == nil {
		t.Fatal("the published node carries no model_routing")
	}
	entry, ok := routingEntryFor(pol.ModelRouting.Entries, model)
	if !ok {
		t.Fatalf("the published table names no entry for %s", model)
	}
	var names []string
	for _, s := range entry.Chain {
		switch s.Kind {
		case routing.KindPool:
			for _, p := range pol.ModelRouting.Pools {
				if p.Name == s.Pool {
					names = append(names, p.Members...)
				}
			}
		case routing.KindLauncherPool:
			for _, p := range pol.ModelRouting.Pools {
				if p.Name == routing.SharedPool {
					names = append(names, p.Members...)
				}
			}
		case routing.KindAnthropic, routing.KindProvider, routing.KindVertex:
			key, err := credsvc.RepoCredentialKey(chainSlug(t, chainProviderA, chainAppRepo), config.AnthropicKeyAccount)
			if err != nil {
				t.Fatal(err)
			}
			names = append(names, key)
		}
	}
	if len(names) == 0 {
		t.Fatalf("the fixture's chain for %s names no source this test can mark: %v", model, entry.Chain)
	}
	return names
}

// markAll writes one mark over every source of the chain: exhausted until the
// instant away from now, or cleared when away is negative.
func (w *pauseWorld) markAll(t *testing.T, away time.Duration) {
	t.Helper()
	w.markNames(t, w.chainNames(t, chainModel), away)
}

// markNames writes one mark over the named credentials, which is how the chain
// is walked a source at a time: a mark on the chain's first source alone sends
// the next call to the source after it.
func (w *pauseWorld) markNames(t *testing.T, names []string, away time.Duration) {
	t.Helper()
	marks := &creds.RTDBStore{DB: w.db}
	for _, name := range names {
		mark := creds.Mark{State: creds.StateExhausted, Until: w.now.Add(away)}
		if away < 0 {
			mark = creds.Cleared()
		}
		if _, err := marks.UpdateMark(context.Background(), name,
			func(creds.Mark, bool) (creds.Mark, error) { return mark, nil }); err != nil {
			t.Fatalf("writing %s's mark: %v", name, err)
		}
	}
}

// advance moves the world's one clock, which the service's decision, the run's
// own clock and every identity this fixture mints read.
func (w *pauseWorld) advance(d time.Duration) { w.now = w.now.Add(d) }

// ---------------------------------------------------------------------------
// The scripted agent
// ---------------------------------------------------------------------------

// pauseAgent answers the run's stages with this test's steps. internal/runner's
// own fixture agent cannot be reached from here, so this is a spelling of it,
// and the only step that matters is the one that makes a real model call
// through the run's gateway.
type pauseAgent struct {
	t     *testing.T
	steps []sharedJobE2EStep
	calls int
}

func (a *pauseAgent) Run(ctx context.Context, req agent.Request) (agent.Result, error) {
	i := a.calls
	a.calls++
	if i >= len(a.steps) {
		a.t.Errorf("unexpected agent call #%d", i+1)
		return agent.Result{}, fmt.Errorf("no step for agent call %d", i+1)
	}
	return a.steps[i](a.t, ctx, req)
}

// callModel is one Messages call through the run's own gateway: the call the
// agent would make, made out of the environment the run handed the stage. What
// the service decides about it is the whole point, so the answer is read to the
// end and asserted on nowhere here.
func callModel(t *testing.T, req agent.Request) {
	t.Helper()
	base := envValue(req.Env, "ANTHROPIC_BASE_URL")
	key := envValue(req.Env, "ANTHROPIC_API_KEY")
	if base == "" || key == "" {
		t.Fatalf("the stage's environment names no gateway (%q, %q), so the stage cannot call a model at all", base, key)
	}
	body := `{"model":"` + chainModel + `","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`
	httpReq, err := http.NewRequest(http.MethodPost, strings.TrimRight(base, "/")+credsvc.MessagesPath, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("x-api-key", key)
	httpReq.Header.Set("content-type", "application/json")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("the run's model call: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
}

// writeSession leaves the turn's session file where the agent leaves it, under
// HOME's own projects directory (agent.SessionDir): a pause saves the work
// session out of that file and refuses itself when there is none, exactly as
// this stage would be the first thing a resume restores.
func writeSession(t *testing.T, req agent.Request, id string) {
	t.Helper()
	home := envValue(req.Env, "HOME")
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		// The directory the run reads the session out of is the one the run
		// spells, and a temporary HOME on a host that symlinks its own temp
		// root (macOS's /var) is two spellings of one directory: resolving
		// here leaves the file where the other side of the read looks.
		home = resolved
	}
	work := req.Dir
	if resolved, err := filepath.EvalSymlinks(work); err == nil {
		// The run names the session directory after its working directory's
		// real path (session.go sessionDir), so the file goes there too.
		work = resolved
	}
	dir := agent.SessionDir(home, work)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"` + id + `","message":{"role":"user","content":"do the thing"}}` + "\n" +
		`{"type":"assistant","sessionId":"` + id + `","message":{"role":"assistant","content":"on it"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

// exhaustingStage is the stage that meets the exhausted chain: it makes the call
// and hands back the work session, and the run's own reaction to the service's
// answer is what ends it — `paused` where the service suspended it, `halted`
// where it did not.
func exhaustingStage(session string) sharedJobE2EStep {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		t.Helper()
		writeSession(t, req, session)
		callModel(t, req)
		if ctx.Err() != nil {
			// The run stopped this stage because the answer was one it does not
			// wait out, and what the runner reads that stop by is the attempt's
			// own failure: a real agent process is killed at its call and
			// reports an error, so this one does too (runner's stageOnce, which
			// reads the stop's cause beside the error).
			return agent.Result{SessionID: session, CostUSD: 0.1, IsError: true}, ctx.Err()
		}
		return agent.Result{SessionID: session, CostUSD: 0.1}, nil
	}
}

// exhaustingWalk is the stage the chain of the recorded run meets: the chain's
// first source is already dry, so the stage's first call is served by the source
// after it — the fallback C1's `stages[].fallback` and `cost.fallback_usd`
// record, which is what VS4's fixture is about — and the rest of the chain is
// marked dry in the same breath, so the stage's second call is the one the
// service answers `pause` (or `halt`) to.
//
// Two calls and not one, because a recorded document that says a paused run
// fell back has to be a run that really did: a fixture whose fallback mark was
// written by the test would prove nothing about the reader that draws it.
func (w *pauseWorld) exhaustingWalk(session string) sharedJobE2EStep {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		t.Helper()
		writeSession(t, req, session)
		names := w.chainNames(t, chainModel)
		callModel(t, req)
		// The chain's head is dry already (the caller marked it); the call above
		// went out on the source after it. The rest goes dry here, so the call
		// below is the one every source of the chain refuses.
		w.markNames(t, names[1:], time.Hour)
		callModel(t, req)
		if ctx.Err() != nil {
			// The stop's cause beside the attempt's own failure, exactly as
			// exhaustingStage returns them (runner's stageOnce).
			return agent.Result{SessionID: session, CostUSD: 0.1, IsError: true}, ctx.Err()
		}
		return agent.Result{SessionID: session, CostUSD: 0.1}, nil
	}
}

// servedStage is a stage whose call the chain really serves: it calls, commits
// the work the run's recipe owes and writes the hand-back file the run's own
// resolution owes — pr.md on a first run, followup.md on a resumed one, which
// is a follow-up of the run it continues (outcome.go's own lookup) — so the run
// goes on to finalize and end `ready`.
func servedStage(name, handBack string) sharedJobE2EStep {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		t.Helper()
		callModel(t, req)
		shell(t, req, "echo "+name+" > "+name+".txt && git add -A && git commit -qm 'Add "+name+"'")
		if err := os.WriteFile(filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), handBack),
			[]byte("# Add "+name+"\n\nAdds "+name+".txt."), 0o644); err != nil {
			t.Fatal(err)
		}
		return agent.Result{SessionID: pauseSession, CostUSD: 1}, nil
	}
}

// ---------------------------------------------------------------------------
// The orchestrator's two seams
// ---------------------------------------------------------------------------

// pauseReader reads the pauses the credentials service recorded for this
// project: the node the service wrote, the paused run's own record, and the run
// that has resumed it — the three facts orchestrator.PausedRun is made of. It is
// the reader a deployment's daemon is handed; the CLI's own wiring of it is a
// later task's, which is why this file supplies one.
type pauseReader struct{ w *pauseWorld }

func (r *pauseReader) Pauses(context.Context) ([]orchestrator.PausedRun, error) {
	w := r.w
	slug := chainSlug(w.t, chainProviderA, chainAppRepo)
	raw, err := json.Marshal(w.f.db.Value(runstore.PauseNodePath(slug, pauseRunID)))
	if err != nil {
		return nil, err
	}
	status, resumedBy, err := w.recordOf(slug, pauseRunID)
	if err != nil {
		return nil, err
	}
	return []orchestrator.PausedRun{{Slug: slug, Run: pauseRunID, Node: raw, Status: status, ResumedBy: resumedBy}}, nil
}

// recordOf reads the paused run's status out of its own result.json, and the run
// that has resumed it out of the chain — the run whose task names `resumes` with
// its id, which is where the contract puts that mark (contract-pause,
// "Resuming", and the node carries none).
func (w *pauseWorld) recordOf(slug, run string) (runstore.Status, string, error) {
	ctx := context.Background()
	rec, err := runstore.Open(w.raw, slug, run).ReadRecord(ctx)
	if err != nil {
		return "", "", err
	}
	for _, sibling := range []string{pauseResumeID} {
		spec, err := runstore.Open(w.raw, slug, sibling).ReadTask(ctx)
		if err != nil || spec == nil {
			continue
		}
		if spec.Resumes == run {
			return rec.Status, sibling, nil
		}
	}
	return rec.Status, "", nil
}

// pauseLauncher starts the run that continues one paused run: it takes the
// grant as the orchestrator — the only class a `resumes` may travel on — and
// then drives the run, exactly as the daemon's launcher would.
type pauseLauncher struct {
	t      *testing.T
	w      *pauseWorld
	starts int
}

func (l *pauseLauncher) Resume(ctx context.Context, req orchestrator.ResumeRequest) (string, error) {
	l.starts++
	spec := l.w.pauseSpec(l.t, pauseResumeID, func(s *task.Spec) {
		s.Branch = "fugaro/" + req.Run
		s.PR = pausePR
		s.PreviousRun = req.Run
		s.Resumes = req.Run
	})
	// The resumed run continues the stage the pause recorded, and it does so in
	// the session the pause saved: that is what makes it the same piece of work.
	steps := []sharedJobE2EStep{restoredSession(servedStage("implement", "followup.md")), review("ship", 0), review("ship", 0)}
	rec, err := l.w.leg(l.t, spec, steps...)
	if err != nil {
		return pauseResumeID, fmt.Errorf("the resumed run %s ended %s: %w", pauseResumeID, statusOf(rec), err)
	}
	return pauseResumeID, nil
}

// Close is the launcher's other half (ResumeLauncher): these end-to-end cases
// resume a pause whose pull request is open, so nothing asks it to close one —
// and a close here would mean the pass read the pull request's state wrong.
func (l *pauseLauncher) Close(_ context.Context, req orchestrator.ResumeRequest, reason string) error {
	l.t.Errorf("the launcher was asked to close the pause of %s (%s), and these cases resume a pause on an open pull request", req.Run, reason)
	return nil
}

// restoredSession asserts the stage it wraps ran in the session the pause saved,
// which is the whole of what "the resumed run restores the session" means.
func restoredSession(next sharedJobE2EStep) sharedJobE2EStep {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		t.Helper()
		if req.SessionID != pauseSession {
			t.Errorf("the resumed run entered its stage in session %q, want the paused run's own %q: a resume restores the session the pause saved (R18)",
				req.SessionID, pauseSession)
		}
		return next(t, ctx, req)
	}
}

// leg is one run of the chain, driven to its end: the task written into the
// bucket, the slip's environment over it, and the run driven over the fakes. The
// run's slip is minted by the run's own launch (mint) and never handed in: the
// resumed run's slip is the one its own `resumes` asks for, which is the same
// path `fugaro run` and `fugaro resume` take.
func (w *pauseWorld) leg(t *testing.T, spec *task.Spec, steps ...sharedJobE2EStep) (*runstore.Record, error) {
	t.Helper()
	return runner.Run(context.Background(), w.deps(t, spec, w.mint(t, spec), &pauseAgent{t: t, steps: steps}))
}

func statusOf(rec *runstore.Record) string {
	if rec == nil {
		return "nothing"
	}
	return string(rec.Status)
}

// orbToken is the orchestrator's Google ID token: a service account the
// service's roster admits, which is the class a `resumes` grant travels on.
func (w *pauseWorld) orbToken() string {
	// The audience is the service's own URL and not gcloud's: the
	// orchestrator class is the one whose token a person's `gcloud auth
	// print-identity-token` cannot mint at all (credsvc.VerifyOrchestrator).
	return w.jobToken(pauseOrchestrator, w.svc.address())
}

// ---------------------------------------------------------------------------
// The small wire helpers the stand-ins answer with
// ---------------------------------------------------------------------------

func writeJSONBody(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(v)
}

// tokenPayload decodes a JWT's payload without verifying it, which is what the
// stand-in needs: the token it is handed is one this fixture's own signer minted.
func tokenPayload(tok string) (map[string]any, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// leafInt reads one numeric leaf of the fixture database, whose numbers survive
// a JSON round trip as json.Number or float64.
func leafInt(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		return i
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

// ---------------------------------------------------------------------------
// The fixtures of VS3 and VS4, recorded from this run
// ---------------------------------------------------------------------------

// updatePauseFixtures rewrites testdata/pause_e2e/*.json from the run below, the
// way -update-chain-fixtures rewrites I1's. The two documents are VS3's console
// fixture and VS4's mobile one: both were invented before this test existed
// (the console's own fixture test says which of their rows are shapes the
// drawing turns on), and both are replaced by what this run records — the
// console's copy by the feed `internal/watch`'s own writer produces over this
// run's rows, and the mobile one by the service's own node for the pause beside
// the run's own result.json.
var updatePauseFixtures = flag.Bool("update-pause-fixtures", false,
	"rewrite testdata/pause_e2e/*.json from this test's run")

// pauseFixtureDir is where the recorded documents are held, anchored on this
// file for chainFixtureDir's reason (a run of this test is launched from the
// repository's own checkout).
var pauseFixtureDir = func() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "testdata/pause_e2e"
	}
	return filepath.Join(filepath.Dir(file), "testdata", "pause_e2e")
}()

// pauseFixtureInstant is the instant the world's clock is set to before this
// test's run starts, so that everything a recorded document carries from a clock
// — the run's own start, the reset the service computes the resume instant from,
// the record's stages — is the same bytes for the same run. A document recorded
// at the real clock is a different file every run, and a golden compared byte
// for byte has to be the same bytes (chainFixtureInstant's own reason).
var pauseFixtureInstant = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// pauseFixture holds one recorded document to testdata/pause_e2e/<name>, exactly
// as chainFixture holds I1's: -update-pause-fixtures writes it, and without the
// flag a difference is a failure naming the flag.
func pauseFixture(t *testing.T, name string, got []byte) {
	t.Helper()
	got = bytes.ReplaceAll(got, []byte(pauseRunID), []byte(pauseRecordedRunID))
	got = bytes.ReplaceAll(got, []byte(pauseResumeID), []byte(pauseRecordedResumeID))
	path := filepath.Join(pauseFixtureDir, name)
	if *updatePauseFixtures {
		if err := os.MkdirAll(pauseFixtureDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the recorded document %s could not be read (%v): run this test with -update-pause-fixtures to record it", path, err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("%s is not what this run records, so the desktop console's and the mobile app's fixtures of the same names are stale: "+
			"run this test with -update-pause-fixtures and copy the two documents into their fixture directories", path)
	}
}

// recordPauseFixtures writes the two documents VS3 and VS4 read, from this run
// and nothing invented: the paused row of a `watch --json` feed (the console's
// fixture, built by internal/watch's own writer over this run's rows), and the
// paused run's node beside its own result.json (the mobile app's).
//
// One row of the console's feed is recorded and three are not, and the three
// are the shapes the paused drawing turns on and no single hermetic run can
// produce at once (the console's own fixture test): a pause still standing
// (no resumer), a paused row carrying neither the instant nor the resumer, and
// a row whose status this console has never been taught. Their run ids and
// titles are the invented ones the fixture already carried; every fact of the
// recorded row — its run, its repository, its status word, its instant and its
// resumer — is this run's.
func (w *pauseWorld) recordPauseFixtures(t *testing.T, slug string, rec *runstore.Record, node runstore.PauseNode) {
	t.Helper()
	// Every instant a document records is shifted onto the fixture's own clock,
	// which is I1's rule for the same reason: a run's real start is a different
	// number every time this test runs, and a golden compared byte for byte has
	// to be the same bytes. The shift is one number, computed once, so the
	// intervals the record tells — the run's length, the reset's distance — are
	// exactly the ones the run really had.
	//
	// Three members go and are not shifted, because no shift can make them the
	// same bytes twice: the reason carries a wall-clock instant inside its own
	// sentence, and the start and the pushed head are the commit this run made,
	// which is a different sha every time. They are dropped rather than
	// rewritten — a fixture is what a reader is asked about, and none of VS4's
	// reader is asked about a commit.
	out := *rec
	shift := pauseFixtureInstant.Sub(out.StartedAt)
	// Truncated to the second: the fixture is read by a person and compared by
	// a golden, and the sub-second part of a run that lives a moment is a figure
	// neither is asked about — it would only make the reset the run was given
	// read as 12:59:59 instead of the hour it was told.
	at := func(tm time.Time) time.Time { return tm.Add(shift).UTC().Truncate(time.Second) }
	out.StartedAt = at(out.StartedAt)
	out.Reason, out.StartSHA, out.PushedHead = "", "", ""
	if b := out.Budget; b != nil {
		// The budget's day is the real clock's, which rolls at UTC midnight.
		moved := *b
		moved.Day = pauseFixtureInstant.Unix() / 86400
		out.Budget = &moved
	}
	if tm := out.FinishedAt; tm != nil {
		f := at(*tm)
		out.FinishedAt = &f
	}
	if tm := out.Deadline; tm != nil {
		d := at(*tm)
		out.Deadline = &d
	}
	out.Stages = append([]runstore.StageTiming(nil), out.Stages...)
	for i := range out.Stages {
		out.Stages[i].StartedAt = at(out.Stages[i].StartedAt)
	}
	// The reset the service chose is exactly the hour the run was told about
	// (`w.markNames(..., time.Hour)`), placed on the fixture's clock: the
	// interval is the run's own and only the instant it starts from is the
	// fixture's.
	node.ResumeAt = pauseFixtureInstant.
		Add(time.UnixMilli(node.ResumeAt).Sub(rec.StartedAt).Round(time.Second)).UnixMilli()
	// The cause is a sentence with a wall-clock instant inside it, like the
	// record's reason — and unlike the reason it is KEPT, because it is the fact
	// VS4's fixture exists to carry: the instant inside it is shifted onto the
	// fixture's clock and every other byte is the service's own.
	node.Why = shiftCauseInstant(node.Why, at)

	repo := chainCanonical(t, chainProviderA, chainAppRepo)
	title := "Add the thing"
	row := watch.RunRow{
		Run: pauseRunID, Title: title, Stage: string(rec.Status), Outcome: string(rec.Outcome),
		Finished: true, Paused: true, ResumeAt: node.ResumeAt, ResumedBy: pauseResumeID,
		LaunchedBy: pauseOwner,
		// The record's own ending, which a finished row carries: what the run
		// spent, and the instant it ended at.
		Spent: budget.Micros(leafInt(w.f.db.Value(budget.PathRun(slug, pauseRunID) + "/spent"))), HasSpent: true,
		HasAge: true, Age: time.Hour,
	}
	standing := row
	standing.Run, standing.Title = "20261130-115000-4e77", "an older pause of the same chain"
	standing.ResumedBy = ""
	unread := row
	unread.Run, unread.Title = "20261130-113000-1f22", "a pause whose node the reader could not reach"
	unread.ResumedBy, unread.ResumeAt = "", 0
	unknown := row
	unknown.Run, unknown.Title, unknown.Stage = "20261130-112000-6b40", "a status this build has never been taught", "quarantined"
	unknown.Paused, unknown.ResumeAt, unknown.ResumedBy = false, 0, ""

	counted := budget.Micros(leafInt(w.f.db.Value(budget.PathRun(slug, pauseRunID) + "/reserved")))
	spent := budget.Micros(leafInt(w.f.db.Value(budget.PathRun(slug, pauseRunID) + "/spent")))
	daily := budget.Micros(leafInt(w.f.db.Value(budget.PathCapsGlobal + "/dailyMicros")))
	bar := watch.Bar{Has: daily > 0, Used: counted, Cap: daily}
	if bar.Has {
		bar.Percent = float64(counted) / float64(daily) * 100
	}
	view := watch.View{
		Now: pauseFixtureInstant, Day: pauseFixtureInstant.Format("2006-01-02"), Mode: "observe",
		Conn:    watch.Connection{Kind: watch.ConnLive, Age: time.Second},
		Project: watch.ProjectLine{Counted: counted, Spent: spent, Bar: bar, Runs: 1},
		Repos: []watch.RepoBlock{{
			Slug: slug, Name: repo, Counted: counted, Spent: spent, Bar: bar,
			Finished: []watch.RunRow{row, standing, unread, unknown},
		}},
	}
	doc := watch.BuildJSON(w.lc.Name, view)
	feed, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	pauseFixture(t, "paused-run.json", append(feed, '\n'))

	// The mobile app's fixture: the two paths its reader is asked about — the
	// node the service wrote for this run, and a run that never paused — beside
	// the paused run's own result.json, which is the runs bucket's and which the
	// phone cannot read (document.test.js's own note).
	rawRecord, err := json.MarshalIndent(&out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	mobile := struct {
		Note       string          `json:"note"`
		RecordedAt string          `json:"recorded_at"`
		Project    string          `json:"project"`
		Slug       string          `json:"slug"`
		Run        string          `json:"run"`
		Nodes      map[string]any  `json:"nodes"`
		Record     json.RawMessage `json:"record"`
	}{
		Note: "A paused run that fell back, recorded by I2's end-to-end test " +
			"(docs/model-credentials-routing, contract-pause.md C3 and contract-table.md C1). " +
			"`nodes` is a value per path the way fixtures/nodes.js records one, including the paths " +
			"the database answers with nothing (null): the first is what the credentials service wrote " +
			"at paused/<slug>/<run>, the second is a run that never paused. `record` is the paused run's " +
			"own result.json, whose stages[].fallback and cost.fallback_usd are C1's members -- the record " +
			"is the runs bucket's and the phone cannot read it, so the test reads it here and nowhere else. " +
			"The reason, the start sha and the pushed head are dropped: each carries a wall-clock instant or a " +
			"commit of the recording run, so no two recordings of one test are the same bytes with them in.",
		RecordedAt: pauseFixtureInstant.Format(time.RFC3339),
		Project:    w.lc.Name,
		Slug:       slug,
		Run:        pauseRunID,
		Nodes: map[string]any{
			runstore.PauseNodePath(slug, pauseRunID):             node,
			runstore.PauseNodePath(slug, "20261130-111500-ffff"): nil,
		},
		Record: rawRecord,
	}
	mobileDoc, err := json.MarshalIndent(mobile, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	pauseFixture(t, "paused.json", append(mobileDoc, '\n'))
}

// causeInstant is the instant a cause's sentence carries: an RFC3339 UTC stamp
// is the only shape this service writes, in every head it can build (usageLimit
// Why's reset, pauseCause's own sentence), and matching the shape rather than a
// position is what keeps a credential's name from being read as one.
var causeInstant = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z`)

// shiftCauseInstant moves every instant a cause's sentence carries onto the
// fixture's clock, leaving the rest of the sentence as the service wrote it: a
// golden compared byte for byte cannot hold the real clock's second, and the
// sentence is what the fixture is read for. A cause that names no instant is
// returned unchanged.
func shiftCauseInstant(why string, at func(time.Time) time.Time) string {
	return causeInstant.ReplaceAllStringFunc(why, func(s string) string {
		tm, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return s
		}
		return at(tm).Format(time.RFC3339)
	})
}

// ---------------------------------------------------------------------------
// The test
// ---------------------------------------------------------------------------

// TestPauseEndToEnd is I2's own test, and it is the whole of slice 6 over the
// fakes: the chain migrates, a run exhausts it, suspends itself, is reissued by
// the orchestrator once the reset has passed, and finishes on the launcher's own
// pool — with the four ways it does NOT suspend, and the cancel that stops a
// resume, beside it.
func TestPauseEndToEnd(t *testing.T) {
	t.Run("pause and resume", testPauseAndResume)
	t.Run("a run that cannot be paused halts at once", testPauseHaltsAtOnce)
	t.Run("a cancelled pause is not resumed", testPauseCancelled)
	t.Run("on_exhausted: pause, halt and continue", testOnExhaustedOutcomes)
}

// testOnExhaustedOutcomes drives one exhausted chain to each of the three
// outcomes the published on_exhausted list chooses (credsrv-on-exhausted I1) and
// reads each from the service's own decision line, the run's record and, for a
// continued call, its route class.
func testOnExhaustedOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		steps  func(token string, now time.Time) []string
		status runstore.Status
		// decided is the action the decision line names; "" when no pause is
		// decided because the call is served.
		decided string
		cont    bool
	}{
		{"pause", func(string, time.Time) []string { return []string{"pause"} }, runstore.StatusPaused, "pause", false},
		{"halt", func(string, time.Time) []string { return []string{"halt"} }, runstore.StatusHalted, "halt", false},
		{"continue", func(token string, now time.Time) []string {
			return []string{"continue:" + token + "@" + now.Add(time.Hour).UTC().Format(time.RFC3339), "pause"}
		}, runstore.StatusSucceeded, "", true},
		{"a continue behind a halt", func(token string, now time.Time) []string {
			return []string{"halt", "continue:" + token + "@" + now.Add(time.Hour).UTC().Format(time.RFC3339), "pause"}
		}, runstore.StatusHalted, "halt", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := pauseWorldUp(t)
			names := w.chainNames(t, chainModel)
			steps := tc.steps(names[0], w.now)
			w.publish(t, func(node map[string]any) { node["pause"] = map[string]any{"on_exhausted": steps} })
			w.markAll(t, time.Hour)
			stages := []sharedJobE2EStep{exhaustingStage(pauseSession)}
			if tc.cont {
				stages = []sharedJobE2EStep{servedStage("continued", "pr.md"), review("ship", 0), review("ship", 0)}
			}
			rec, err := w.leg(t, w.pauseSpec(t, pauseRunID), stages...)
			if err != nil {
				t.Fatalf("the run ended with %v: %s", err, w.svcLog.String())
			}
			if rec == nil || rec.Status != tc.status {
				t.Fatalf("the run's record says %s, want %s: %s", statusOf(rec), tc.status, w.svcLog.String())
			}
			log := w.svcLog.String()
			if got := strings.Contains(log, "a pause was decided"); got != (tc.decided != "") {
				t.Errorf("decision line present: %v, want %v: a served call decides nothing\n%s", got, tc.decided != "", log)
			}
			if tc.decided != "" && !strings.Contains(log, "action "+tc.decided) {
				t.Errorf("the decision line does not say action %s:\n%s", tc.decided, log)
			}
			if got := strings.Contains(log, "route_class="+runstore.RouteClassContinue); got != tc.cont {
				t.Errorf("route class %q logged: %v, want %v:\n%s", runstore.RouteClassContinue, got, tc.cont, log)
			}
		})
	}
}

// testPauseAndResume is the acceptance's own sentence, in order.
func testPauseAndResume(t *testing.T) {
	ctx := context.Background()
	w := pauseWorldUp(t)
	slug := chainSlug(t, chainProviderA, chainAppRepo)

	// The chain is walked source by source and not emptied in one write: its
	// head — the shared pool's member — is dry with a reset an hour away, so the
	// run's first call is served by the source after it and the record carries a
	// real fallback, and the rest of the chain goes dry at the stage's own second
	// call, which is the one the service answers `pause` to. The chain is
	// exhausted either way by the time the run suspends; what the two writes buy
	// is the fallback VS4's fixture is about (exhaustingWalk).
	names := w.chainNames(t, chainModel)
	w.markNames(t, names[:1], time.Hour)

	// (1) The run meets the exhausted chain, saves its session, pushes its
	// checkpoint, tells the service and ends `paused`.
	spec := w.pauseSpec(t, pauseRunID)
	pausedEntry := w.mint(t, spec)
	rec, err := runner.Run(ctx, w.deps(t, spec, pausedEntry, &pauseAgent{
		t: t, steps: []sharedJobE2EStep{w.exhaustingWalk(pauseSession)}}))
	if err != nil {
		t.Fatalf("the run of the exhausted chain ended with %v, want a suspended run: %s", err, w.logs.String())
	}
	if rec.Status != runstore.StatusPaused {
		t.Fatalf("the run ended %s (outcome %q, reason %q), want paused: the service answered that every source was exhausted and that this run should be suspended",
			rec.Status, rec.Outcome, rec.Reason)
	}

	// (2) Its record is written: the pause.json a resume restores from, naming
	// the work session and the commit the run pushed.
	saved, err := w.store.ReadPause(ctx)
	if err != nil {
		t.Fatalf("reading back the pause the run wrote: %v", err)
	}
	if saved.Session != pauseSession || saved.Checkpoint == "" || saved.Stage == "" {
		t.Errorf("the run's %s names stage %q, session %q and checkpoint %q, want the work session %q, a checkpoint and the stage that was running",
			runstore.PauseFile, saved.Stage, saved.Session, saved.Checkpoint, pauseSession)
	}

	// (3) Its node is written by the SERVICE, and nothing of it is the job's
	// own word: the launcher, the chain and the resume instant are the record of
	// the grant (R8, R19).
	raw := w.f.db.Value(runstore.PauseNodePath(slug, pauseRunID))
	if raw == nil {
		t.Fatalf("the service wrote no node at %s, so nothing would ever resume this run", runstore.PauseNodePath(slug, pauseRunID))
	}
	blob, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	node, err := runstore.ParsePauseNode(blob)
	if err != nil {
		t.Fatalf("the node the service wrote is one this release cannot read: %v\n%s", err, blob)
	}
	if node.Launcher == "" || node.Chain == "" || node.PausedSeconds <= 0 {
		t.Errorf("the node is %s, want a launcher, a chain and a paused time: the service writes its own record of the grant (R19)", blob)
	}
	if want := w.now.Add(time.Hour).UnixMilli(); node.ResumeAt != want {
		t.Errorf("the node's resume instant is %d, want %d: the instant is the SERVICE's own figure, computed from the reset it was told about",
			node.ResumeAt, want)
	}
	if node.Cancelled {
		t.Error("the node is marked cancelled, and nothing has cancelled this pause")
	}

	// (4) Its lease is released: reserved - released == spent, which is what a
	// run that is not working holds.
	leaf := func(what string) int64 { return leafInt(w.f.db.Value(budget.PathRun(slug, pauseRunID) + "/" + what)) }
	reserved, released, spent := leaf("reserved"), leaf("released"), leaf("spent")
	if reserved <= 0 || reserved-released != spent {
		t.Errorf("reserved %d, released %d, spent %d: a suspended run holds a lease it is not using", reserved, released, spent)
	}

	// (5) The pause is not due yet, and the orchestrator's own pass resumes
	// nothing — the reset the SERVICE chose has not passed.
	launcher := &pauseLauncher{t: t, w: w}
	if out, err := orchestrator.ResumePauses(ctx, &pauseReader{w: w}, launcher, orchestrator.Caps{}, false, w.now); err != nil || out.Due != 0 {
		t.Fatalf("the pass before the reset resumed %+v (err %v), want nothing: the resume instant is the service's and it has not passed", out, err)
	}

	// (6) The clock advances past the reset, and the pass reissues the chain
	// once.
	w.advance(time.Hour + time.Minute)
	out, err := orchestrator.ResumePauses(ctx, &pauseReader{w: w}, launcher, orchestrator.Caps{}, false, w.now)
	if err != nil {
		t.Fatalf("the orchestrator's pass failed: %v", err)
	}
	if out.Due != 1 || out.Resumed != 1 {
		t.Fatalf("the pass found %d due and resumed %d (%v), want one and one: the resume instant has passed and nothing has resumed the pause",
			out.Due, out.Resumed, out.Refused)
	}
	if launcher.starts != 1 {
		t.Fatalf("the launcher started %d runs, want one", launcher.starts)
	}

	// (7) The resumed run restored the session, drew on the launcher's own pool
	// and finished.
	rrec, err := runstore.Open(w.raw, slug, pauseResumeID).ReadRecord(ctx)
	if err != nil {
		t.Fatalf("reading the resumed run's record: %v", err)
	}
	if rrec.Status != runstore.StatusSucceeded || rrec.Outcome != runstore.OutcomeReady {
		t.Fatalf("the resumed run ended %s (outcome %q, reason %q), want a run that finished ready: the chain's sources are usable again now the reset has passed",
			rrec.Status, rrec.Outcome, rrec.Reason)
	}
	// The pool the resumed run drew on is read from the run's own record and not
	// from a slip. A slip's content is the service's (D1932), and a file outside
	// internal/credsvc may not reach one at all — internal/creds's own boundary
	// test is what says so, and that is a security rule and not a style one. So
	// what the two slips would have been asked is asserted as the two FACTS they
	// carry out, each from the party that owns it: the pool the PAUSED run's
	// launch named, which is the one the service put on its own node for the
	// pause (the CLI's `--pool` and nothing else), and the source that really
	// served the resumed run's calls, which is the run's own record of what the
	// credentials service answered.
	if node.Pool != pauseNamedPool {
		t.Fatalf("the service's node for the pause names pool %q, want %q: the pool a resume keeps is the one the PAUSED run's launch named, and this fixture names one so that the node carries it at all (D3191)",
			node.Pool, pauseNamedPool)
	}
	var served []routing.SourceName
	for _, st := range rrec.Stages {
		if st.Source != nil {
			served = append(served, *st.Source)
		}
	}
	drew := false
	for _, src := range served {
		if src.Kind == routing.KindPool && src.Name == node.Pool {
			drew = true
		}
	}
	if !drew {
		t.Errorf("the resumed run's calls were served by %+v and none of them by the pool %q the pause's own node names: the pool a resumed run draws on is the one the PAUSED run's launch named (D3191)",
			served, node.Pool)
	}

	// (8) Nothing resumes it a second time: the run that resumed it is on the
	// chain, which is where the contract puts that mark.
	again, err := orchestrator.ResumePauses(ctx, &pauseReader{w: w}, launcher, orchestrator.Caps{}, false, w.now)
	if err != nil {
		t.Fatalf("the pass after the resume failed: %v", err)
	}
	if again.Due != 0 || launcher.starts != 1 {
		t.Errorf("the pass after the resume found %d due and the launcher has started %d runs, want none due and one started: a pause is resumed once (contract-pause, \"Once\")",
			again.Due, launcher.starts)
	}

	// (9) The fixtures VS3 and VS4 read are what this run records, and not the
	// invented documents both shipped with: the paused row of a `watch --json`
	// feed, its node, its record. They are held under testdata/pause_e2e and the
	// console's and the mobile app's copies are made from these bytes, the way
	// I1's two console documents are (consoleDocuments).
	w.recordPauseFixtures(t, slug, rec, *node)
}

// testPauseHaltsAtOnce is the other half of the decision: the four shapes of a
// chain the service will not suspend, each of which ends the run the way a run
// whose credential ran out ends, at its first call and with no pause written.
func testPauseHaltsAtOnce(t *testing.T) {
	cases := []struct {
		name string
		// halted is the run the case drives — the one whose own pause must not
		// be recorded. It is not always the chain's first run: the used-up
		// chain drives the run that CONTINUES a pause, whose predecessor's
		// record is the service's own and stays readable.
		halted string
		run    func(t *testing.T, w *pauseWorld) (*runstore.Record, error)
	}{
		{
			// (a) A hotfix run never waits and never pauses (creds_wait.go): the
			// service may answer `pause`, and the run's own mode is what refuses
			// it.
			name: "a hotfix run", halted: pauseRunID,
			run: func(t *testing.T, w *pauseWorld) (*runstore.Record, error) {
				w.markAll(t, time.Hour)
				spec := w.pauseSpec(t, pauseRunID, func(s *task.Spec) { s.Rigor = rigor.Hotfix })
				return w.leg(t, spec, exhaustingStage(pauseSession))
			},
		},
		{
			// (b) A reset further away than the project's maximum pause is one no
			// resume would reach in time, so the service halts rather than
			// suspends (D3187, D3190).
			name: "a reset past the maximum", halted: pauseRunID,
			run: func(t *testing.T, w *pauseWorld) (*runstore.Record, error) {
				w.markAll(t, projectpolicy.DefaultMaxPause+2*time.Hour)
				return w.leg(t, w.pauseSpec(t, pauseRunID), exhaustingStage(pauseSession))
			},
		},
		{
			// (c) An installation with no resident orchestrator pauses nothing
			// (D3186): a run suspended there would never be resumed.
			name: "an installation with no orchestrator", halted: pauseRunID,
			run: func(t *testing.T, w *pauseWorld) (*runstore.Record, error) {
				w.orchestrator = false
				w.publish(t)
				w.pauseAnswers()
				w.markAll(t, time.Hour)
				return w.leg(t, w.pauseSpec(t, pauseRunID), exhaustingStage(pauseSession))
			},
		},
		{
			// (d) A chain that has already spent the project's whole allowance
			// of suspended time is not suspended again (D3190).
			name: "a chain whose paused time is used up", halted: pauseResumeID,
			run: func(t *testing.T, w *pauseWorld) (*runstore.Record, error) {
				return w.usedUpChainLeg(t)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := pauseWorldUp(t)
			slug := chainSlug(t, chainProviderA, chainAppRepo)
			rec, err := tc.run(t, w)
			// A halt is an OUTCOME and not a failure: the runner records it and
			// Run returns it with a nil error, exactly as a halt at bootstrap
			// does (runner.Run's own reading of bootstrap's HaltError). So the
			// three things this asserts are the record's, and the error is
			// asserted to be absent.
			if err != nil {
				t.Fatalf("the run ended with %v, want a halt recorded on the run: a chain the service will not suspend is an outcome, not a failure", err)
			}
			if rec == nil || rec.Status != runstore.StatusHalted {
				t.Fatalf("the run's record says %s, want halted: this chain is one the service does not suspend", statusOf(rec))
			}
			if rec.Halt == nil || rec.Halt.Reason != runstore.HaltNoCredential {
				t.Errorf("the run halted with %+v, want reason %q: nothing is broken, the chain simply cannot be suspended",
					rec.Halt, runstore.HaltNoCredential)
			}
			if node := w.f.db.Value(runstore.PauseNodePath(slug, tc.halted)); node != nil {
				t.Errorf("the service wrote the node %v, and this chain is one it does not suspend: a pause nothing would resume must not be recorded", node)
			}
		})
	}
}

// usedUpChainLeg drives a chain that has already spent its whole allowance of
// suspended time: a real pause of the chain's first run (so the record the
// resume reads is the service's own, never hand-shaped), then its spent time set
// to the project's maximum and its instant moved into the past, and then the run
// the orchestrator would start to continue it.
func (w *pauseWorld) usedUpChainLeg(t *testing.T) (*runstore.Record, error) {
	t.Helper()
	slug := chainSlug(t, chainProviderA, chainAppRepo)
	w.markAll(t, time.Hour)
	rec, err := w.leg(t, w.pauseSpec(t, pauseRunID), exhaustingStage(pauseSession))
	if err != nil || rec.Status != runstore.StatusPaused {
		t.Fatalf("the chain's first run ended %s with %v, want a suspended run", statusOf(rec), err)
	}
	// The record is read and written as the database's own JSON and not through
	// a store: a file outside internal/credsvc may hold no creds store
	// (internal/creds, TestBoundaryAllowsSlipsOnlyViaService), and this test has
	// no business reading the slip half either way.
	prev, ok := w.f.db.Value(creds.PathPause(slug, pauseRunID)).(map[string]any)
	if !ok {
		t.Fatalf("the pause the service recorded at %s is unreadable", creds.PathPause(slug, pauseRunID))
	}
	prev["paused_seconds"] = int64(projectpolicy.DefaultMaxPause / time.Second)
	// The record goes back through the fixture's own database and not through
	// WritePause: a pause is written once and a second write is refused
	// (creds.ErrPauseExists), and what this case needs is the chain's spent
	// time as the service would have accumulated it over many pauses, which
	// this test cannot drive in one.
	w.f.db.Set(creds.PathPause(slug, pauseRunID), prev)
	// The chain is exhausted again, at the clock the paused time moved it to:
	// the run that continues this pause meets a chain it cannot be served from,
	// and what decides its ending is the allowance the chain has already spent
	// rather than the reset alone.
	w.advance(time.Hour + time.Minute)
	w.markAll(t, time.Hour)
	spec := w.pauseSpec(t, pauseResumeID, func(s *task.Spec) {
		s.Branch = "fugaro/" + pauseRunID
		s.PR = pausePR
		s.PreviousRun = pauseRunID
		s.Resumes = pauseRunID
	})
	return w.leg(t, spec, exhaustingStage(pauseSession))
}

// testPauseCancelled is D3197's own rule: a cancelled pause is still readable as
// the pause it was and is never resumed.
func testPauseCancelled(t *testing.T) {
	ctx := context.Background()
	w := pauseWorldUp(t)
	slug := chainSlug(t, chainProviderA, chainAppRepo)
	w.markAll(t, time.Hour)

	spec := w.pauseSpec(t, pauseRunID)
	rec, err := w.leg(t, spec, exhaustingStage(pauseSession))
	if err != nil || rec.Status != runstore.StatusPaused {
		t.Fatalf("the run ended %s with %v, want a suspended run", statusOf(rec), err)
	}

	// The launcher cancels it, over the service's own route and the launcher's
	// own identity: the act is the launcher's statement about a run it launched.
	w.cancel(t, slug, pauseRunID)

	// The node is still the pause it was — readable, and marked.
	raw := w.f.db.Value(runstore.PauseNodePath(slug, pauseRunID))
	blob, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	node, err := runstore.ParsePauseNode(blob)
	if err != nil {
		t.Fatalf("the node is unreadable after the cancel: %v", err)
	}
	if !node.Cancelled {
		t.Fatalf("the node after the cancel is %s, want the mark D3197 sets", blob)
	}

	// The clock passes the reset, and nothing is resumed.
	w.advance(time.Hour + time.Minute)
	launcher := &pauseLauncher{t: t, w: w}
	out, err := orchestrator.ResumePauses(ctx, &pauseReader{w: w}, launcher, orchestrator.Caps{}, false, w.now)
	if err != nil {
		t.Fatalf("the orchestrator's pass failed: %v", err)
	}
	if out.Due != 0 || out.Resumed != 0 || launcher.starts != 0 {
		t.Errorf("the pass resumed %+v and started %d runs, want nothing: a cancelled pause is never resumed (D3197)", out, launcher.starts)
	}
}

// cancel cancels a pause over the service's own route, as the launcher whose run
// paused: one POST with the launcher's own Google ID token and no run identity,
// which is the whole of the route's shape.
func (w *pauseWorld) cancel(t *testing.T, slug, run string) {
	t.Helper()
	body, err := json.Marshal(credsvc.PauseCancelRequest{Slug: slug, Run: run})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, w.svc.address()+credsvc.PauseCancelPath, strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+w.launcherToken())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("the cancel call: %v", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the cancel is answered %d, want 200: %s", resp.StatusCode, answer)
	}
}
