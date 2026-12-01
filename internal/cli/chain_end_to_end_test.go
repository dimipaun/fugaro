package cli

// I1's end-to-end test: the chain serves an installation the update migrated.
//
// It is the one test that holds the two halves of release 1 to each other.
// `fugaro update` migrates a fixture installation at the previous version
// (MG2 → MG1), the node it publishes is the one the credentials service reads,
// and a run of that installation is served by the chain the migration wrote —
// the CLI's own grant, the service's own walk and the run's own gateway, with
// no stub answering any of the three seams C1 and C2 shipped (routing.Resolve,
// credsvc.PublishedTable, credsvc.LauncherPools).
//
// # What it proves, and where each claim is read
//
//   - the coder's calls go out on the FIRST source of its model's chain: the
//     published entry's chain begins with the shared pool, and the call is
//     served from it (X-Fugaro-Source names it, fallback is 0).
//   - an exhausted pool moves the next call to the next source with the step
//     flagged and the paid money counted: the account is marked used up, the
//     call is served by the paid key, the answer's fallback is 1, the step's
//     hook folds that, and the run's ledger counts the call in
//     `cost.fallback_usd`.
//   - a repository not admitted to a source skips it: acme/other names no
//     account of its own, so the pool's only member admits it nothing and its
//     calls are served by the next source.
//   - a person with no pool is served by the next source: a chain whose first
//     source is the launcher's pool, for a launcher that designated none.
//   - the agent's environment holds no credential: the launch's own answer is
//     the slip's id and nothing else, and the run's gateway is built with no key
//     and no table at all.
//
// Everything is hermetic: the fixture's RTDB fake, this file's fakes for
// Anthropic, and the run's identities signed by this test's own keys. No test
// here reads a credential value out of an answer, a log or an error, and no
// value written down is a credential.

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// chainModel is the model both repositories call, and the one the migration
// writes an entry for.
const chainModel = "claude-haiku-4-5"

// chainInstallationYAML is the installation at the previous version: the one
// account both repositories may be served from, the shared pool the cascade
// marker names, and the paid key the cascade falls to. It is the retired
// vocabulary exactly as the release behind writes it.
const chainInstallationYAML = `claude_accounts:
  ada: { allow_data_to: [acme/app] }
credentials:
  - { name: ada, type: claude-oauth }
pools:
  - { name: cascade, members: [ada], cascade: true }
credential_cascade: { fallback: auto }
routing: { claude: { via: cascade } }

profiles:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos: [github/acme/app]
    claude_accounts: [ada]
  standard-bitbucket:
    provider: bitbucket
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos: [bitbucket/acme/other]
`

// chainAppYAML is acme/app's own file: an api-key repository whose coder stage
// goes out on the account ada (the retired walk's mix, D1848). It is the
// repository the migration writes BOTH sources for — the pool and the key —
// which is what lets the exhausted pool land on the key.
const chainAppYAML = "version: 1\nproject: aurora\ngcp_project: " + testutil.PinsGCPProject + "\ngit: { provider: github }\n" +
	"agent:\n  auth: api-key\n  model: " + chainModel + "\n" +
	"  crafts:\n    coder: { access: ada }\n" +
	"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// chainOtherYAML is acme/other's own file: an api-key repository with no
// account of its own, so the pool the chain names has no member that admits it
// and its calls go out on the key.
const chainOtherYAML = "version: 1\nproject: aurora\ngcp_project: " + testutil.PinsGCPProject + "\ngit: { provider: bitbucket }\n" +
	"agent: { auth: api-key, model: " + chainModel + " }\n" +
	"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// chainAppRepo, chainOtherRepo and their two derived names are the fixture's
// repositories: the spellings every document of this test uses, derived by the
// CLI's own functions so the test cannot disagree with a publish about one.
const (
	chainAppRepo   = "acme/app"
	chainOtherRepo = "acme/other"
	chainProviderA = "github"
	chainProviderB = "bitbucket"
)

// The fixture's two job service accounts and the launcher, one per run — a job
// account is bound to the repository its job is a job of, so two repositories
// are two accounts. They are names and never credentials.
const (
	chainAppAccount   = "fugaro-appjob-a1b2c3@proj-1234.iam.gserviceaccount.com"
	chainOtherAccount = "fugaro-otherjob-d4e5f6@proj-1234.iam.gserviceaccount.com"
	chainLauncher     = "someone@example.invalid"
	chainLauncherSub  = "104329501182774832335"
	chainJobName      = "fugaro-chain-job"
)

// chainInstallation is the fixture installation: the project fixture's own
// config with the block above, a checkout of each repository — the migration
// reads the repositories' files from the checkouts this machine holds, and the
// launch reads the run's own document at its ref, so each checkout is a real
// commit at main — and the repository node an installation at the previous
// version holds: the account acme/app's runs are admitted to.
func chainInstallation(t *testing.T) (f *projectFixture, roots map[string]string) {
	t.Helper()
	testutil.IsolateGit(t)
	f = newProjectFixture(t, chainInstallationYAML)
	chainAllowList(t, f)
	roots = map[string]string{}
	appOrigin := "git@github.com:" + chainAppRepo + ".git"
	roots[chainAppRepo] = chainCheckoutAtRef(t, filepath.Join(f.dir, "src", "app"), chainAppYAML, appOrigin)
	checkoutsRemember(t, "aurora", roots[chainAppRepo], "https://github.com/"+chainAppRepo+".git")
	otherOrigin := "git@bitbucket.org:" + chainOtherRepo + ".git"
	roots[chainOtherRepo] = chainCheckoutAtRef(t, filepath.Join(f.dir, "src", "other"), chainOtherYAML, otherOrigin)
	if err := localcfg.RecordCheckout(os.Getenv, "aurora",
		localcfg.CheckoutIdentity{Provider: chainProviderB, Repo: chainOtherRepo},
		roots[chainOtherRepo], time.Now(), checkoutTempRoots()); err != nil {
		t.Fatal(err)
	}
	// The node the installation published for acme/app before this change: the
	// account its runs may be served by. It is what the migrated table's pool is
	// admitted to that repository THROUGH (R20, admittedAccounts) — the pool
	// itself carries no list — and acme/other has none, which is claim 3.
	appSlug := chainSlug(t, chainProviderA, chainAppRepo)
	f.db.Set(projectpolicy.PathRepo(appSlug), map[string]any{
		"credentials": map[string]any{"accounts": []string{"ada"}},
	})
	return f, roots
}

// chainCheckoutAtRef is a checkout of a repository this fixture launches a run
// in: a real commit, an origin remote that names the repository (repoFromOrigin
// reads one back), and the ref a run checks out (`origin/main`, which
// readFugaroYAMLAtRef reads). It is projectJobCheckoutYAMLAt's own shape, over
// a file of this test's — the launch resolves the run's document out of the
// checkout the LAUNCHER stands in, so the fixture has to be one a launcher
// would work in.
func chainCheckoutAtRef(t *testing.T, dir, yaml, origin string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", origin)
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": yaml})
	testutil.Git(t, dir, "add", "fugaro.yaml")
	testutil.Git(t, dir, "commit", "-q", "-m", "the repository's own file")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	return testutil.Git(t, dir, "rev-parse", "--show-toplevel")
}

// chainAllowList puts the model this installation calls into the project's
// published `budget.allowed_models`, which is the list the credentials service
// holds every model call to and refuses a project that publishes none of (the
// owner's ruling of 2026-10-22). It is written into the local config before the
// migration, so the node the update publishes carries it — a real project's
// file names it, and the publish builds the node from the file.
func chainAllowList(t *testing.T, f *projectFixture) {
	t.Helper()
	const budget = "budget: { mode: "
	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), budget) {
		t.Fatalf("the fixture's config no longer carries %q:\n%s", budget, raw)
	}
	added := strings.Replace(string(raw), budget, "budget: { allowed_models: ["+chainModel+"], mode: ", 1)
	if err := os.WriteFile(f.path, []byte(added), 0o600); err != nil {
		t.Fatal(err)
	}
}

// chainSlug is one repository's storage slug, by the CLI's own derivation.
func chainSlug(t *testing.T, provider, repo string) string {
	t.Helper()
	slug, err := task.Slug(provider, repo)
	if err != nil {
		t.Fatalf("task.Slug(%q, %q): %v", provider, repo, err)
	}
	return slug
}

// chainCanonical is one repository's canonical name, in the spelling every
// admission list of the published node uses.
func chainCanonical(t *testing.T, provider, repo string) string {
	t.Helper()
	name, err := projectpolicy.Canonical(provider, repo)
	if err != nil {
		t.Fatalf("projectpolicy.Canonical(%q, %q): %v", provider, repo, err)
	}
	return name
}

// chainMigration runs the update door over the fixture installation and answers
// the node it published.
func chainMigration(t *testing.T, f *projectFixture) *projectpolicy.Policy {
	t.Helper()
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{yes: true})
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("the update refused to migrate the fixture installation: %v\n%s", err, out)
	}
	// The converge's own tail, which writes MG1's answer into the installation's
	// file (initEngine.migrateRouting): the policy stage above publishes the
	// node, and the table reaches the local config here. A real `fugaro update`
	// runs both; the rig drives the stage alone, so the tail is driven here
	// rather than the table being written by this test.
	h.s.e.migrateRouting(&initflow.Result{})
	pol := publishedPolicy(t, f)
	if pol.ModelRouting == nil {
		t.Fatalf("the published node carries no model_routing, so nothing migrated: %s", nodeJSON(t, f, projectpolicy.PathShared()))
	}
	return pol
}

// chainSourceString is one source as a failure message spells it: the kind and
// the name that kind carries, which is what a person reads in `routing ls`.
func chainSourceString(s routing.Source) string {
	switch s.Kind {
	case routing.KindPool:
		return "pool:" + s.Pool
	case routing.KindProvider:
		return "provider:" + s.Provider
	}
	return string(s.Kind)
}

// ---------------------------------------------------------------------------
// The migrated installation as a run sees it
// ---------------------------------------------------------------------------

// chainWorld is the migrated fixture with a credentials service standing in
// front of it, a launcher and a run, and the fakes the service reaches. Every
// piece is built the way the deployment builds it: the service reads the
// fixture's own database for the policy and the slips, the bundle is this
// test's document, and the two identities are signed by this test's keys.
type chainWorld struct {
	t *testing.T
	f *projectFixture
	// roots is each repository's checkout, which the launcher has to stand in
	// for the run's own document to be read (checkoutRoot).
	roots map[string]string
	lc    *localcfg.Config
	db    *rtdb.Client
	side  *e2eSide
	svc   *e2eService

	google  *e2eGoogle
	now     time.Time
	launch  string
	runTok  string
	jobTok  string
	account string
	run     string
	slug    string
}

// chainWorldUp builds the fixture's whole serving side over the database the
// migration wrote.
func chainWorldUp(t *testing.T, f *projectFixture, roots map[string]string) *chainWorld {
	t.Helper()
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatalf("reading back the local config the update migrated: %v", err)
	}
	if len(lc.ModelRouting) == 0 {
		t.Fatalf("the local config the update wrote carries no model_routing block, so a launch of this installation asks its grant for no source of the chain and every call is refused")
	}
	db, err := rtdb.New(f.db.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatalf("the fixture database's client: %v", err)
	}
	w := &chainWorld{t: t, f: f, roots: roots, lc: lc, db: db, google: newE2EGoogle(t), now: time.Now()}
	w.side = newE2ESide(t, "the installation's")
	w.side.promiseAnthropic(t)
	w.svc = newE2EService(t, "the installation's credentials service", w.side)
	w.answers()
	return w
}

// answers builds the installation's credentials service over the fixture's
// database and hands it to the listener, field for field as
// internal/cli/credentials_serve.go builds a deployment's: the same bundle
// loader, the same stores, and the one client every outbound call goes through.
func (w *chainWorld) answers() {
	t := w.t
	auth, err := credsvc.NewAuthenticator(credsvc.AuthConfig{
		Project:          "aurora",
		FirebaseProject:  "proj-1234",
		Audience:         w.svc.address(),
		JobAccounts:      []string{chainAppAccount, chainOtherAccount},
		Keys:             w.google.runs,
		JobKeys:          w.google.jobs,
		Outcomes:         credsvc.RTDBOutcomes{DB: w.db},
		LauncherAccounts: []string{chainLauncher},
		Now:              func() time.Time { return w.now },
	})
	if err != nil {
		t.Fatalf("the fixture's credentials service's front door could not be built: %v", err)
	}
	// The stores are written into the configuration the service is built from
	// rather than into a value this file keeps (internal/creds's boundary scan):
	// this test opens the run's own facts, never a slip.
	srv, err := credsvc.NewServer(credsvc.Config{
		Auth:            auth,
		AuditLog:        slog.NewTextHandler(io.Discard, nil),
		Bundles:         &credsvc.BundleLoader{Source: e2eBundle{chainBundleDoc(t)}},
		Policy:          credsvc.RTDBPolicy{DB: w.db},
		State:           &creds.RTDBStore{DB: w.db},
		Kills:           credsvc.RTDBKills{DB: w.db},
		DB:              w.db,
		Probes:          w.db,
		Signs:           w.db,
		Slips:           &creds.RTDBStore{DB: w.db},
		BuildPairs:      &creds.RTDBStore{DB: w.db},
		WorkflowSecrets: credsvc.RTDBWorkflowSecrets{DB: w.db},
		Client:          w.side.outside.client(),
		JobAccounts: []credsvc.JobAccount{
			{Email: chainAppAccount, Slug: chainSlug(t, chainProviderA, chainAppRepo), Repo: chainCanonical(t, chainProviderA, chainAppRepo)},
			{Email: chainOtherAccount, Slug: chainSlug(t, chainProviderB, chainOtherRepo), Repo: chainCanonical(t, chainProviderB, chainOtherRepo)},
		},
		Repos: map[string]string{
			chainSlug(t, chainProviderA, chainAppRepo):   chainCanonical(t, chainProviderA, chainAppRepo),
			chainSlug(t, chainProviderB, chainOtherRepo): chainCanonical(t, chainProviderB, chainOtherRepo),
		},
	})
	if err != nil {
		t.Fatalf("the fixture's credentials service could not be built: %v", err)
	}
	w.svc.answers(srv)
}

// launcherToken is the launcher's Google ID token, minted for the audience a
// user account can mint at (credsvc.GcloudAudience), which is the class's own
// second audience.
func (w *chainWorld) launcherToken() string {
	return w.google.jobs.sign(w.t, map[string]any{
		"iss":            "https://accounts.google.com",
		"aud":            credsvc.GcloudAudience,
		"sub":            chainLauncherSub,
		"email":          chainLauncher,
		"email_verified": true,
		"iat":            w.now.Unix(),
		"nbf":            w.now.Unix(),
		"exp":            w.now.Add(time.Hour).Unix(),
	})
}

// runToken is one run's Firebase ID token: the run identity credsvc verifies,
// whose fs and fr claims are the repository's slug and the run's id.
func (w *chainWorld) runToken(slug, run string) string {
	uid := "r~" + slug + "~" + run
	return w.google.runs.sign(w.t, map[string]any{
		"aud":     "proj-1234",
		"iss":     "https://securetoken.google.com/proj-1234",
		"sub":     uid,
		"user_id": uid,
		"fs":      slug,
		"fr":      run,
		"fp":      "aurora",
		"fb":      "fugaro/" + run,
		"iat":     w.now.Unix(),
		"exp":     w.now.Add(time.Hour).Unix(),
		"fx":      w.now.Add(time.Hour).UnixMilli(),
	})
}

// jobToken is one repository's job account's Google ID token for the service's
// own address, which is the identity Cloud Run IAM admits.
func (w *chainWorld) jobToken(account, audience string) string {
	return w.google.jobs.sign(w.t, map[string]any{
		"iss":            "https://accounts.google.com",
		"aud":            audience,
		"sub":            account,
		"email":          account,
		"email_verified": true,
		"iat":            w.now.Unix(),
		"nbf":            w.now.Unix(),
		"exp":            w.now.Add(time.Hour).Unix(),
	})
}

// ---------------------------------------------------------------------------
// The grant, the claim and the run's environment
// ---------------------------------------------------------------------------

// chainLaunchRun is one repository's run of the fixture installation: the identities
// it presents, the spec the launcher reads, and the slip it claimed.
type chainLaunchRun struct {
	w       *chainWorld
	run     string
	account string
	slug    string
	repo    string
	prov    string
	env     []string
	slip    string
	claim   string
}

// newChainRun launches one repository's run the way the CLI launches one: the
// spec a launcher builds, the local config the update migrated, and the
// launcher's own environment answer — which is where claim 5 is read.
func (w *chainWorld) newChainRun(prov, repo, account string) *chainLaunchRun {
	t := w.t
	run := "20261129-120000-" + map[string]string{chainAppRepo: "aa11", chainOtherRepo: "bb22"}[repo]
	r := &chainLaunchRun{
		w: w, run: run, account: account, repo: repo, prov: prov,
		slug: chainSlug(t, prov, repo),
	}
	// The run's own document as the launch stores it: since S1 (D3237) a
	// repository's file names no model — `config.Resolve` drops every lifted key
	// before the merge — so the models a run calls are the project layer's, built
	// from the file's own lifted keys exactly as `fugaro run` builds them.
	layer := layerPins(chainAppYAML)
	spec := &task.Spec{Version: 1, RunID: run, Repo: repo, Ref: "main", BaseBranch: "main", Workflow: "web", Task: "x",
		ProjectLayer: &task.ProjectLayer{YAML: layer, SHA256: config.LayerSum([]byte(layer))}}
	prevIdentity, prevWarn, prevGrant := slipIdentity, launchWarn, slipGrant
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: w.launcherToken()}, nil }
	// The grant is the real call over the fixture's own service, which TestMain
	// answers for every other test (main_test.go): this one is about the slip.
	slipGrant = slipGrantOverService
	var warned strings.Builder
	launchWarn = &warned
	t.Cleanup(func() { slipIdentity, launchWarn, slipGrant = prevIdentity, prevWarn, prevGrant })
	// The launcher stands in the repository's own checkout: the run's document
	// is read at the ref it will check out, from the checkout the launcher is
	// in (cascadeRefConfig, checkoutRoot).
	t.Chdir(w.roots[repo])
	models := launchRunModels(context.Background(), w.env(), spec)
	sources := chainGrantSources(w.lc.ModelRouting, models, repo)
	if len(sources) == 0 {
		t.Fatalf("the launch's grant would cover no source of the migrated table for %s: the run's models resolved to %v", repo, models)
	}
	r.env = runSlipEnv(context.Background(), w.env(), spec, r.slug, account, w.svc.address())
	if len(r.env) != 1 {
		t.Fatalf("the launch hands the run the environment %v, want one entry: a run of a migrated installation is served under a slip (%s)", r.env, warned.String())
	}
	name, id, _ := strings.Cut(r.env[0], "=")
	if name != envSlip || !slipIDUsable(id) {
		t.Fatalf("the launch's environment entry is %q, want the run's slip id: %s", r.env[0], warned.String())
	}
	r.slip = id
	r.claim = r.claimSlip()
	return r
}

// env is the launch's own environment over the migrated configuration: the
// local config the update wrote, and a runs bucket nothing of this test writes
// to — the launch reads the run's document out of the checkout it holds, not
// out of the bucket (cascadeRefConfig).
func (w *chainWorld) env() *cloudEnv {
	return &cloudEnv{lc: w.lc, bucket: blobx.Wrap(memblob.OpenBucket(nil))}
}

// claimSlip is the run's own claim: the identity and the job account the slip
// names, presented once, answered the secret every call after carries.
func (r *chainLaunchRun) claimSlip() string {
	t := r.w.t
	body := mustJSON(t, credsvc.SlipClaimRequest{Execution: "exec-" + r.run})
	req, err := http.NewRequest(http.MethodPost, r.w.svc.address()+credsvc.SlipClaimPath, strings.NewReader(body))
	if err != nil {
		t.Fatalf("building the claim call: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.w.jobToken(r.account, r.w.svc.address()))
	req.Header.Set(credsvc.HeaderRunIdentity, r.w.runToken(r.slug, r.run))
	req.Header.Set(credsvc.HeaderRunJob, chainJobName)
	req.Header.Set(credsvc.HeaderSlip, r.slip)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("the claim call: %v", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the claim is answered %d, want 200: %s", resp.StatusCode, answer)
	}
	var ans credsvc.SlipClaimResponse
	if err := json.Unmarshal(answer, &ans); err != nil {
		t.Fatalf("the claim's answer is not one this contract reads: %v", err)
	}
	if ans.ClaimSecret == "" {
		t.Fatal("the claim answered no claim secret")
	}
	return ans.ClaimSecret
}

// gateway starts the run's own gateway over the service, exactly as
// internal/runner starts one for a run whose model path is the credentials
// service (its GatewayOptions): a Service upstream, no key, no table, and the
// two chain hooks.
func (r *chainLaunchRun) gateway(ctx context.Context) (*gateway.Server, *chainAnswers) {
	t := r.w.t
	jobTok := r.w.jobToken(r.account, r.w.svc.address())
	runTok := r.w.runToken(r.slug, r.run)
	var answers chainAnswers
	g, err := gateway.Start(ctx, gateway.Options{
		Upstream: gateway.Upstream{
			Kind:    gateway.KindService,
			BaseURL: r.w.svc.address(),
			Service: &gateway.Service{
				IDToken:    func(context.Context) (string, error) { return jobTok, nil },
				RunIDToken: func() string { return runTok },
				Job:        chainJobName,
				SlipID:     r.slip,
				SlipClaim:  r.claim,
			},
		},
		ChainServed:     gateway.ChainServed(true),
		OnChainAnswer:   answers.fold,
		OnServiceAnswer: answers.answer,
		Prices:          pricing.Embedded(),
		Mode:            gateway.Enforce,
		Cap:             pricing.Micros(50_000_000),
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
	g.BeginStage(gateway.Stage{Name: "coder", Model: chainModel})
	return g, &answers
}

// chainAnswers is the step's own record as the gateway hands it over (CS8): one
// entry per served call, folded from the gateway's concurrent calls.
type chainAnswers struct {
	mu     sync.Mutex
	seen   []gateway.ChainAnswer
	marked bool
	// switched is the run's switch log as the gateway folds it (C1.16): one
	// entry per answer the service moved a call on, in the order the gateway
	// settled them, which is the order the run records them in.
	switched []runstore.Switch
	// badSwitch is the first switch header this test could not read, so a
	// malformed one fails the test instead of vanishing: the fold runs in the
	// gateway's own goroutine and cannot fail there.
	badSwitch error
}

func (a *chainAnswers) fold(ans gateway.ChainAnswer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seen = append(a.seen, ans)
	if ans.Fallback {
		a.marked = true
	}
}

// answer is the gateway's answer hook: the service's switch header read with
// the contract's own reader (credsvc.SwitchHeader's wire type) and the estimate
// the gateway priced beside it, which is what the run's switch log holds.
func (a *chainAnswers) answer(ans gateway.ServiceAnswer) {
	if ans.Switch == "" {
		return
	}
	var s credsvc.Switch
	if err := json.Unmarshal([]byte(ans.Switch), &s); err != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.badSwitch == nil {
			a.badSwitch = fmt.Errorf("the switch header is not one this contract reads: %w", err)
		}
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.switched = append(a.switched, runstore.Switch{From: s.From, To: s.To, Reason: s.Reason,
		CacheMissUSD: ans.SwitchCost.USD, CacheMissUnmeasured: ans.SwitchCost.Unmeasured})
}

// at is how many calls this run has made, which is the mark a stage takes
// before its own calls so from(at) is the stage's.
func (a *chainAnswers) at() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.seen)
}

// from is the chain answers of the calls made since one mark.
func (a *chainAnswers) from(at int) []gateway.ChainAnswer {
	a.mu.Lock()
	defer a.mu.Unlock()
	if at >= len(a.seen) {
		return nil
	}
	return append([]gateway.ChainAnswer(nil), a.seen[at:]...)
}

// switches is the run's switch log, and fails the test if a header the service
// wrote could not be read.
func (a *chainAnswers) switches(t *testing.T) []runstore.Switch {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.badSwitch != nil {
		t.Fatal(a.badSwitch)
	}
	return append([]runstore.Switch(nil), a.switched...)
}

// last is the answer of the call just made.
func (a *chainAnswers) last(t *testing.T) gateway.ChainAnswer {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.seen) == 0 {
		t.Fatal("the gateway handed the step no chain answer at all, so the call's source was never read")
	}
	return a.seen[len(a.seen)-1]
}

// modelCall is one Messages call through the run's gateway, answering the
// service's own chain members with it.
// The three members of the chain's answer — the source that served the call,
// the fallback flag and the served model — are the run's own accounting of
// which of the project's sources a call went out on, which is the set D143
// keeps from the agent: the gateway folds them into the step's record and drops
// them from what the agent is handed (the gateway's dropResponseHeaders). So
// what this call reads of the source is the step's record (chainAnswers.last)
// and never a header of the answer, and the absence asserted here is that drop.
func (r *chainLaunchRun) modelCall(t *testing.T, g *gateway.Server) {
	t.Helper()
	body := `{"model":"` + chainModel + `","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`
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
	answer, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the model call is answered %d, want 200: %s", resp.StatusCode, answer)
	}
	for _, h := range []string{credsvc.HeaderSource, credsvc.HeaderFallback, credsvc.HeaderModel} {
		if got := resp.Header.Get(h); got != "" {
			t.Errorf("the agent's answer carries %s=%q, want it dropped: the source a call was served by is the run's own accounting and is never handed to the agent (D143)", h, got)
		}
	}
}

// exhaust marks one credential used up for longer than a wait, so the pool it
// is the only member of has nothing to serve from now and none to wait for
// inside this run's window: the walk moves on to the chain's next source.
func (w *chainWorld) exhaust(t *testing.T, name string) {
	t.Helper()
	if _, err := (&creds.RTDBStore{DB: w.db}).UpdateMark(context.Background(), name,
		func(creds.Mark, bool) (creds.Mark, error) {
			return creds.Mark{State: creds.StateExhausted, Until: w.now.Add(time.Hour)}, nil
		}); err != nil {
		t.Fatalf("writing %s's mark: %v", name, err)
	}
}

// mustJSON marshals one of the contract's own request types.
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("the contract's own type does not marshal: %v", err)
	}
	return string(b)
}

// ---------------------------------------------------------------------------
// The installation's bundle
// ---------------------------------------------------------------------------

// chainBundleDoc is the installation's bundle as this service reads it: the
// shared pool's one member (a Claude OAuth account, which is what the pool's
// credential is) and each repository's OWN Anthropic key — a repository's key
// is a named entry of the bundle, keyed by its slug (D3008), and the chain
// reads it by the repository's own name.
func chainBundleDoc(t *testing.T) []byte {
	t.Helper()
	doc := []byte(config.ClaudeOAuthTokenPrefix + "ada: " + e2eValue(t, "ada") + "\n")
	for _, repo := range []struct{ prov, name string }{
		{chainProviderA, chainAppRepo}, {chainProviderB, chainOtherRepo},
	} {
		key, err := credsvc.RepoCredentialKey(chainSlug(t, repo.prov, repo.name), config.AnthropicKeyAccount)
		if err != nil {
			t.Fatalf("the bundle key for %s's own Anthropic key: %v", repo.name, err)
		}
		doc = append(doc, []byte(key+":\n  key: "+e2eValue(t, repo.name)+
			"\n  base_url: https://"+e2eAnthropicHost+"\n  auth: x-api-key\n")...)
	}
	return doc
}

// ---------------------------------------------------------------------------

// TestChainEndToEnd is I1's own test, and its two halves are the migration and
// the run it serves.
func TestChainEndToEnd(t *testing.T) {
	ctx := context.Background()
	f, roots := chainInstallation(t)
	pol := chainMigration(t, f)

	entry, ok := routingEntryFor(pol.ModelRouting.Entries, chainModel)
	if !ok {
		t.Fatalf("the migrated table has no entry for %s: %+v", chainModel, pol.ModelRouting.Entries)
	}
	var chain []string
	for _, s := range entry.Chain {
		chain = append(chain, chainSourceString(s))
	}
	if len(entry.Chain) != 2 || entry.Chain[0].Kind != routing.KindPool || entry.Chain[1].Kind != routing.KindAnthropic {
		t.Fatalf("the migrated chain for %s is %v, want the shared pool first and the paid key after it: the pool is the first source a run of this installation goes out on (D3183), and the key is what the cascade falls to", chainModel, chain)
	}
	// The key's admission is per repository (D3182), and it is the set of
	// repositories whose own calls the key is: both are api-key files, and the
	// order is the one the migration writes them in.
	if admit := entry.Chain[1].Admit; len(admit) != 2 || admit[0] != chainAppRepo || admit[1] != chainOtherRepo {
		t.Errorf("the key's admit list is %v, want both api-key repositories in name order: the key is the credential their own stages go out on (D1848)", admit)
	}
	// The pool carries no admission of its own (R20): its members' allow_data_to
	// is what admits a repository, and only ada's names acme/app.
	if admit := entry.Chain[0].Admit; len(admit) != 0 {
		t.Errorf("the pool source carries %v, want none: a pool's admission is its members' own allow_data_to (D3182, R20)", admit)
	}

	w := chainWorldUp(t, f, roots)
	app := w.newChainRun(chainProviderA, chainAppRepo, chainAppAccount)
	other := w.newChainRun(chainProviderB, chainOtherRepo, chainOtherAccount)

	// (a) The coder's calls go out on the first source of its model's chain.
	g, answers := app.gateway(ctx)
	app.modelCall(t, g)
	step := answers.last(t)
	if step.Source.Kind != routing.KindPool || step.Source.Name != routing.SharedPool {
		t.Errorf("acme/app's call was served by %+v, want the shared pool: the chain's first source is the pool the migration wrote (D3183)", step.Source)
	}
	if step.Fallback {
		t.Error("acme/app's call is flagged a fallback, and it was served by the chain's FIRST source")
	}
	if step.Model != chainModel {
		t.Errorf("the step's record names the model %q, want %s: the model that served the call is the one the map spelled for the source", step.Model, chainModel)
	}
	if got := w.svc.reached(); len(got) == 0 {
		t.Error("the credentials service was never reached, so nothing about this run was served by the chain")
	}

	// (b) An exhausted pool moves the next call to the next source, with the
	// step flagged and the paid money counted.
	w.exhaust(t, "ada")
	before := g.Ledger().FallbackUSD
	app.modelCall(t, g)
	step = answers.last(t)
	if step.Source.Kind != routing.KindAnthropic {
		t.Errorf("the call after the pool ran dry was served by %+v, want the paid key: an exhausted pool moves the call to the chain's next source", step.Source)
	}
	if !step.Fallback {
		t.Error("the call served by the SECOND source is not flagged a fallback")
	}
	if !answers.marked {
		t.Error("the step's record never folded a fallback, and a call of it was served by the chain's second source")
	}
	if after := g.Ledger().FallbackUSD; after <= before {
		t.Errorf("the run's ledger counts %d of fallback money after the key served a call, want more than the %d before it: a call on a paid source is real money (C1.16, CS8)", after, before)
	}

	// (c) A repository not admitted to a source skips it: the pool's only member
	// admits acme/app and not acme/other, so acme/other's calls go out on the
	// key — its own admission — and never on the pool.
	if _, err := (&creds.RTDBStore{DB: w.db}).UpdateMark(context.Background(), "ada",
		func(creds.Mark, bool) (creds.Mark, error) { return creds.Cleared(), nil }); err != nil {
		t.Fatalf("clearing ada's mark: %v", err)
	}
	gOther, otherAnswers := other.gateway(ctx)
	other.modelCall(t, gOther)
	otherStep := otherAnswers.last(t)
	if otherStep.Source.Kind != routing.KindAnthropic {
		t.Errorf("acme/other's call was served by %+v, want the paid key: the pool's member admits only acme/app, so the pool is skipped for acme/other (D3182, R20)", otherStep.Source)
	}
	if !otherStep.Fallback {
		t.Error("acme/other's call is not flagged a fallback, and its chain's first source served it nothing")
	}

	// (d) A person with no pool is served by the next source: a chain whose
	// first source is the launcher's pool, for a launcher that designated none.
	if _, err := w.repointChain(t, routing.KindLauncherPool); err != nil {
		t.Fatalf("pointing the chain at the launcher's pool: %v", err)
	}
	gPerson, personAnswers := app.gateway(ctx)
	app.modelCall(t, gPerson)
	personStep := personAnswers.last(t)
	if personStep.Source.Kind != routing.KindAnthropic {
		t.Errorf("the call of a launcher that designated no pool was served by %+v, want the chain's next source: a launcher with no pool is served by the source after it", personStep.Source)
	}
	if !personStep.Fallback {
		t.Error("the call the launcher's pool could not serve is not flagged a fallback")
	}

	// (e) The agent's environment holds no credential: the launch answered one
	// entry, the slip's id, and nothing else.
	for _, r := range []*chainLaunchRun{app, other} {
		if len(r.env) != 1 || !strings.HasPrefix(r.env[0], envSlip+"=") {
			t.Fatalf("the launch hands %s's run the environment %v, want the slip's id alone", r.repo, r.env)
		}
	}
	if strings.Contains(strings.Join(app.env, " "), "key") || strings.Contains(strings.Join(app.env, " "), "token") {
		t.Errorf("the run's environment entry %v names a credential, and a run of a migrated installation holds no key at all", app.env)
	}

	// (f) The console's two documents are recorded from a run of this same
	// installation, so what its screens read is what this chain served. The
	// published chain is put back at the source the migration wrote first: (d)
	// pointed its head at the launcher's pool, which is a fixture for one claim
	// and not the installation's own table.
	w.restoreChain(t, entry.Chain[0])
	runDoc, poolDoc := w.consoleDocuments(t, ctx)
	chainFixture(t, "run-fallback.json", runDoc)
	chainFixture(t, "accounts-pool-ls.json", poolDoc)
}

// ---------------------------------------------------------------------------
// The console's own documents, recorded from this run
// ---------------------------------------------------------------------------

// updateChainFixtures rewrites testdata/chain_e2e/*.json from the run below,
// the way -update rewrites the init golden. The two documents are the console's
// VS1 and VS2 fixtures: the console's own tests read copies of them, under its
// fixtures directory, so a change here is a change there, made in the same
// sweep.
var updateChainFixtures = flag.Bool("update-chain-fixtures", false,
	"rewrite testdata/chain_e2e/*.json from this test's run")

// chainFixtureDir is where the recorded documents are held, anchored on this
// file and not on the working directory: a run of this test is launched from
// the repository's own checkout (newChainRun), so a relative path would write
// the fixtures into it.
var chainFixtureDir = func() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "testdata/chain_e2e"
	}
	return filepath.Join(filepath.Dir(file), "testdata", "chain_e2e")
}()

// chainConsoleUsage is the usage the fake answers the recorded pass's calls
// with: two million tokens in and four hundred thousand out, which the table
// prices at four dollars a call (claude-haiku-4-5, $1 and $5 a million). The
// documents are read for where a run's money went, and the fake's own
// twelve-token answer prices a call at two cents' hundredth: a document whose
// every figure was $0.00 would record nothing about a fallback's cost.
const (
	chainConsoleInTokens  = 2_000_000
	chainConsoleOutTokens = 400_000
	// chainConsoleLimitOn is the ordinal of the recorded pass's call the fake
	// answers with a usage limit: the first call goes out on the shared pool
	// and is served, the second meets the limit and is served by the chain's
	// next source, which is the move the run's switch log records.
	chainConsoleLimitOn = 2
)

// chainFixtureInstant is the instant the recorded documents carry: the run's
// own start, the mark's reset, and nothing else that a clock could move. A
// document recorded at the real clock would be a different file every run, and
// a golden that is compared byte for byte has to be the same bytes for the same
// run.
var chainFixtureInstant = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// chainConsoleTitle is the run's title in the recorded document: the title of
// the work these documents were recorded for.
const chainConsoleTitle = "model-credentials-routing I1: the console's fixtures, recorded from the run"

// promiseChainUsage re-promises the Anthropic host with an answer of this
// usage, for the recorded pass. It is the one host every credential of the
// fixture's chain reaches — the shared pool's OAuth account and each
// repository's own key alike — so the recorded pass's figures are the whole
// run's.
//
// limitOn is the ordinal, from 1, of the call this fake answers with a usage
// limit instead (0 for none). A usage limit is the credential saying it cannot
// serve the call, which is what makes the service move the call on to the
// chain's next source and write the switch the run's record holds; the retry
// after it is answered with the next ordinal's ordinary answer, so the run
// finishes.
func (s *e2eSide) promiseChainUsage(t *testing.T, in, out int, limitOn int) {
	t.Helper()
	var mu sync.Mutex
	at := 0
	s.outside.answer(e2eAnthropicHost, func(*http.Request, []byte) e2eAnswer {
		mu.Lock()
		at++
		ordinal := at
		mu.Unlock()
		if limitOn != 0 && ordinal == limitOn {
			return e2eAnswer{
				status: http.StatusTooManyRequests,
				header: http.Header{"Content-Type": {"application/json"}, "Retry-After": {"3600"}},
				body:   []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"usage limit reached"}}`),
			}
		}
		return e2eAnswer{
			header: http.Header{"Content-Type": {"application/json"}},
			body: []byte(fmt.Sprintf(`{"id":"msg_e2e","type":"message","role":"assistant","model":"%s",`+
				`"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn",`+
				`"usage":{"input_tokens":%d,"output_tokens":%d}}`, e2eModel, in, out)),
		}
	})
}

// consoleDocuments is VS1's and VS2's documents, recorded from a run of this
// installation: the diagnose document the console's Run screen reads (the
// command's own writer, `printDiagnosis`), and the pools document its People &
// access screen reads (the command's own writer, `writeAccountsPoolLsJSON`).
//
// The run is the fixture's own: acme/app on the chain the migration wrote, one
// stage the shared pool serves, one stage the paid key serves after the pool
// ran dry, and one the service answered no call of. Everything in the two
// documents is this run's — the sources, the fallback flags, the switch log,
// the gateway's own money, and the fixture database's own marks and usage — but
// the run's identity (its repository, its title, the instant it started), which
// is the fixture's and not something a hermetic run has. That is what
// "recorded" means here: a document a person reads, whose every routing fact is
// the answer this test's own run got, and never a value invented for the
// console to draw.
func (w *chainWorld) consoleDocuments(t *testing.T, ctx context.Context) (run, pools []byte) {
	t.Helper()
	w.side.promiseChainUsage(t, chainConsoleInTokens, chainConsoleOutTokens, chainConsoleLimitOn)
	rec := w.newChainRun(chainProviderA, chainAppRepo, chainAppAccount)
	g, answers := rec.gateway(ctx)

	// The pool's only member serves the first stage, and it admits acme/app
	// (its own allow_data_to), so the source is the chain's head.
	var stages []runstore.StageTiming
	model := map[string]float64{}
	route := map[string]float64{}
	settle := func(name string, at int, rep gateway.StageReport) {
		stage := runstore.StageTiming{
			Name: name, StartedAt: chainFixtureInstant, Model: chainModel,
			ModelUSD:         rep.Used.USD() + rep.Notional.USD(),
			ModelNotionalUSD: rep.Notional.USD(),
		}
		if rep.Calls > 0 {
			calls, agents := rep.Calls, rep.Agents
			stage.Calls, stage.Agents = &calls, &agents
		}
		for _, ans := range answers.from(at) {
			src := ans.Source
			stage.Source = &src
			if ans.Fallback {
				stage.Fallback = true
			}
		}
		for m, v := range rep.ByModel {
			model[m] += v.USD()
		}
		for r, v := range rep.ByRoute {
			route[r] += v.USD()
		}
		stages = append(stages, stage)
	}

	at := answers.at()
	g.BeginStage(gateway.Stage{Name: "implement", Model: chainModel})
	rec.modelCall(t, g)
	settle("implement", at, g.EndStage())

	// The pool's only member answers the next stage with a usage limit, which
	// is the credential saying it cannot serve the call: the service moves the
	// call to the chain's next source, marks the member used up for the reset
	// the answer named, and writes the switch the run's own log holds. So the
	// recording carries a real move — the one the console's switch panel draws
	// — and not a state this test wrote into the database first.
	at = answers.at()
	g.BeginStage(gateway.Stage{Name: "review-1", Model: chainModel})
	rec.modelCall(t, g)
	settle("review-1", at, g.EndStage())

	// A stage the service answered no call of: no source, no flag, no money.
	g.BeginStage(gateway.Stage{Name: "writeback", Model: chainModel})
	stages = append(stages, runstore.StageTiming{Name: "writeback", StartedAt: chainFixtureInstant, Model: chainModel})
	g.EndStage()

	led := g.Ledger()
	cost := runstore.ModelOnlyCost(led.Used.USD()+led.Notional.USD(), runstore.BasisAPIList).
		WithNotional(led.Notional.USD())
	cost.FallbackUSD = led.FallbackUSD.USD()
	d := &Diagnosis{
		Project: w.lc.Name,
		Row: runview.Row{
			Run: rec.run, RunID: rec.run, Repo: chainCanonical(t, rec.prov, rec.repo),
			Workflow: "app", Recipe: "implement", Title: chainConsoleTitle,
			Status: "succeeded", Stage: "writeback", Outcome: "ready",
			Created: chainFixtureInstant, Terminal: true, Settled: true, Cost: cost,
		},
		Stages: stages, Switches: answers.switches(t),
		Route: route, ModelBy: model,
		ReportPath: "runs/" + rec.slug + "/" + rec.run + "/report.md",
	}
	var runBuf bytes.Buffer
	if err := printDiagnosis(&runBuf, d, true); err != nil {
		t.Fatalf("writing the recorded diagnose document: %v", err)
	}

	// The pools document is the fixture database's own state after that run:
	// the mark the exhausted member carries, the usage the service counted for
	// it, and the pools the migration wrote.
	store := &creds.RTDBStore{DB: w.db}
	marks, err := store.Marks(ctx)
	if err != nil {
		t.Fatalf("reading the marks of the recorded pools document: %v", err)
	}
	usage, err := store.Usages(ctx)
	if err != nil {
		t.Fatalf("reading the usage of the recorded pools document: %v", err)
	}
	leases, err := store.LeasesUnpruned(ctx)
	if err != nil {
		t.Fatalf("reading the leases of the recorded pools document: %v", err)
	}
	figures := poolFiguresFrom(marks, usage, leases, accountsPoolMembers(w.lc.Pools), w.now)
	// The reset the exhausted member carries is the instant the answer named
	// from the fixture's own clock; the document records the fixture's reset
	// instead, for the reason chainFixtureInstant is (chainFixtureInstant).
	for name, f := range figures {
		if !f.nextReset.IsZero() {
			f.nextReset = chainFixtureInstant.Add(time.Hour)
		}
		figures[name] = f
	}
	var poolBuf bytes.Buffer
	if err := writeAccountsPoolLsJSON(&poolBuf, w.lc, w.lc.Pools, figures); err != nil {
		t.Fatalf("writing the recorded pools document: %v", err)
	}
	return runBuf.Bytes(), poolBuf.Bytes()
}

// chainFixture holds one recorded document to testdata/chain_e2e/<name>: the
// bytes the console's copy of the fixture is made from.
func chainFixture(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join(chainFixtureDir, name)
	if *updateChainFixtures {
		if err := os.MkdirAll(chainFixtureDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the recorded document %s could not be read (%v): run this test with -update-chain-fixtures to record it", path, err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("%s is not what this run records, so the console's fixture of the same name is stale: "+
			"run this test with -update-chain-fixtures, copy the two documents into the console's fixtures directory, "+
			"and take the console tests to the figures they now carry", path)
	}
}

// restoreChain puts the published table's first source for the fixture's model
// back to one the migration wrote, after a phase pointed it elsewhere. It
// writes the whole source — the pool's own name included, which is what makes
// the pool a source and not an empty head — through the same published node
// repointChain writes.
func (w *chainWorld) restoreChain(t *testing.T, src routing.Source) {
	t.Helper()
	pol := publishedPolicy(t, w.f)
	replaced := false
	for i, e := range pol.ModelRouting.Entries {
		if e.Match != chainModel {
			continue
		}
		e.Chain[0] = src
		pol.ModelRouting.Entries[i] = e
		replaced = true
	}
	if !replaced {
		t.Fatalf("the published table names no entry for %s", chainModel)
	}
	raw, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	var node map[string]any
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatal(err)
	}
	w.f.db.Set(projectpolicy.PathShared(), node)
}

// repointChain rewrites the published table's first source for the fixture's
// model, so a chain whose head is the launcher's pool can be served. It writes
// through projectpolicy's own path — a published node is a document a person
// edits — and answers the node it read back.
func (w *chainWorld) repointChain(t *testing.T, kind routing.Kind) (*projectpolicy.Policy, error) {
	t.Helper()
	pol := publishedPolicy(t, w.f)
	replaced := false
	for i, e := range pol.ModelRouting.Entries {
		if e.Match != chainModel {
			continue
		}
		e.Chain[0] = routing.Source{Kind: kind}
		pol.ModelRouting.Entries[i] = e
		replaced = true
	}
	if !replaced {
		return nil, fmt.Errorf("the published table names no entry for %s", chainModel)
	}
	raw, err := json.Marshal(pol)
	if err != nil {
		return nil, err
	}
	var node map[string]any
	if err := json.Unmarshal(raw, &node); err != nil {
		return nil, err
	}
	w.f.db.Set(projectpolicy.PathShared(), node)
	return publishedPolicy(t, w.f), nil
}
