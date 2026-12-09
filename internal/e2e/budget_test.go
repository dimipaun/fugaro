package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The budget backend end to end: the real fugaro binary as `fugaro exec`,
// the gateway against a fake model API, and the project's Firebase side
// (database, token exchange) played by the gcpfake servers. The launcher's
// part is played by the test: it asks the installation's credentials service
// for the run's identity and puts the ticket it was issued on the execution.

const (
	e2eSigner = "fugaro-token-signer@aurora-fp.iam.gserviceaccount.com"
	e2eSonnet = "claude-sonnet-5-5"
	e2eHaiku  = "claude-haiku-4-5"
)

// e2eBudgetSlug is the storage slug of the fixture repository acme/app for the
// kind its own fugaro.yaml pins: a run launched for a slug and a task that name
// different repositories is refused, so the rig's run is named the way a launch
// of this repository names it.
var e2eBudgetSlug = mustSlug("github", "acme/app")

// e2eWorkflow is the workflow the fixture repository declares and the job the
// rig's runs are in was deployed for.
const e2eWorkflow = "app"

// e2eExecution is the execution the rig's runs are: the job the installation
// deployed this repository's workflow into, and the name Cloud Run gives one
// execution of it. It is the platform's own report of what this process is,
// and not a credential.
var e2eExecution = backend.ExecID{
	GCPProject: "aurora-fp", Region: "us-east5",
	Job: gcp.ProfileJobName("standard", cloudEntry), Name: "fugaro-budget-e2e-x7k2p",
}

type budgetRig struct {
	t      *testing.T
	db     *gcpfake.RTDB
	itk    *gcpfake.IdentityToolkit
	iam    *gcpfake.IAMCredentials
	upstr  *anthropicfake.Fake
	bucket string // directory
	svc    *claimStandIn
	claude string
	rec    runstore.Record
	exit   int
	out    string
}

func e2eBudgetConfig(t *testing.T, auth string) string {
	t.Helper()
	cfg := testutil.FixtureFiles(t)["fugaro.yaml"]
	out := strings.Replace(cfg, "  review_rounds: 2\n", `  review_rounds: 2
  model: `+e2eSonnet+`
  models: { coder: `+e2eSonnet+`, reviewer: `+e2eSonnet+`, background: `+e2eHaiku+` }
  max_output_tokens: { coder: 4096, reviewer: 4096 }
`, 1)
	if out == cfg {
		t.Fatal("fixture has no review_rounds line")
	}
	// The pins are the rig's whichever auth it runs: the service is this run's
	// upstream either way (F30), so the gateway prices its calls and a model it
	// cannot price stops the run at bootstrap.
	if auth == "oauth" {
		swapped := strings.Replace(out, "auth: api-key", "auth: oauth", 1)
		if swapped == out {
			t.Fatal("fixture has no auth line")
		}
		out = swapped
	}
	return out
}

// runBudget runs the scenario. onStart, when set, runs once the fake agent
// has started (the test's chance to act mid-run).
func runBudget(t *testing.T, auth, mode, script string, onStart func(r *budgetRig), replies ...anthropicfake.Reply) *budgetRig {
	t.Helper()
	testutil.IsolateGit(t)
	r := &budgetRig{t: t}
	files := testutil.FixtureFiles(t)
	files["fugaro.yaml"] = e2eBudgetConfig(t, auth)
	files, layer := liftPins(files)
	remote := testutil.NewRemote(t, files)
	fugaro := testutil.BuildFugaro(t)
	r.claude = testutil.FakeClaude(t, script)
	tmp := t.TempDir()
	r.bucket = filepath.Join(tmp, "bucket")
	if err := os.MkdirAll(r.bucket, 0o755); err != nil {
		t.Fatal(err)
	}
	budgetDB := testutil.NewBudget(t)
	r.db = budgetDB.DB
	r.iam = gcpfake.NewIAMCredentials(t)
	r.iam.AddSigner(e2eSigner)
	r.itk = gcpfake.NewIdentityToolkit(t, r.iam, testutil.BudgetAPIKey, "aurora-fp")
	var up *httptest.Server
	r.upstr, up = anthropicfake.New(t, replies...)
	m := func(v budget.Micros) *budget.Micros { return &v }
	r.db.Set("fugaro/project", "aurora")
	r.db.Set(budget.PathMode, mode)
	r.db.Set(budget.PathLimits, budget.Limits{MaxReserveMicros: m(5_000_000)})
	r.db.Set(budget.PathCapsGlobal, budget.GlobalCaps{DailyMicros: m(150_000_000), PerRunMicros: m(20_000_000)})
	r.db.Set(budget.PathCapsRepo(e2eBudgetSlug), budget.RepoCaps{DailyMicros: m(60_000_000), PerRunMicros: m(20_000_000)})
	publishProfilePolicy(r.db)

	// The launcher: ask the installation's credentials service for this run's
	// identity, and hand the execution the ticket it was issued (LM6, LM18).
	// The service is the stand-in above, and the identity it answers is the one
	// this signer mints -- the launcher's own half of what the service does.
	signer, err := token.NewIAMSigner(e2eSigner, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.launcher"}), token.WithIAMEndpoint(r.iam.URL))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tok, err := token.MintAt(context.Background(), signer, token.Claims{Slug: e2eBudgetSlug, Run: runID, FX: token.ExpiryFX(now, time.Hour), FP: "aurora", RB: "dev@example.invalid"}, now)
	if err != nil {
		t.Fatal(err)
	}
	r.svc = newClaimStandIn(t)
	r.svc.identity(tok)
	meta := newMetadataStandIn(t)
	// A switched repository's job reaches one host for both its identity and
	// its model calls: the installation's credentials service holds the
	// credential and is the run's upstream, so the fake that answers the script
	// is the service, and its first arm is the claim.
	answers := replies
	var served int
	var mu sync.Mutex
	r.upstr.Script = nil
	r.upstr.Func = func(req *http.Request, body []byte) anthropicfake.Reply {
		if rep, ok := r.svc.reply(req, body); ok {
			return rep
		}
		mu.Lock()
		i := served
		served++
		mu.Unlock()
		if i >= len(answers) {
			t.Errorf("the credentials service was asked for something that is not a claim or a storage token: %s %s", req.Method, req.URL)
			return anthropicfake.Reply{Status: http.StatusInternalServerError}
		}
		return e2eServed(auth, answers[i])
	}

	// The task and the project layer, as the launcher left them in the bucket
	// before it started this execution: this run is a job of the installation,
	// so what it implements and the pins it runs under are read off the bucket
	// and not handed to it on the command line. The task names the workflow
	// because the job it is in does: a per-repository job's name is computed
	// from the slug and the workflow it was deployed for.
	var tk map[string]any
	if err := json.Unmarshal(taskJSON(t, layer), &tk); err != nil {
		t.Fatal(err)
	}
	tk["workflow"] = e2eWorkflow
	taskBytes, err := json.Marshal(tk)
	if err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(r.bucket, "runs", e2eBudgetSlug, runID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "task.json"), taskBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(tmp, "claude-code")
	if err := os.MkdirAll(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	providerState := filepath.Join(tmp, "provider.json")
	ctx, cancel := context.WithTimeout(context.Background(), childTimeout)
	defer cancel()
	args := []string{"exec", "--bucket", "file://" + r.bucket, "--run", e2eBudgetSlug + "/" + runID,
		"--workdir", filepath.Join(tmp, "work"), "--remote", remote, "--state-dir", filepath.Join(tmp, "state"),
		"--provider", "fake", "--provider-state", providerState, "--claude", r.claude, "--cancel-poll", "100ms",
		"--budget-identity-url", r.itk.URL,
		// The managed settings' real path is the image's, and this rig is not
		// the image: the run writes them where the rig can read them, which the
		// loopback service below is what lets it do.
		"--managed-settings", filepath.Join(managed, "managed-settings.json")}
	cmd := exec.CommandContext(ctx, fugaro, args...)
	env := append([]string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "GIT_CONFIG_GLOBAL=" + cloneRewrite(t, tmp, remote), "GIT_CONFIG_NOSYSTEM=1",
		"FUGARO_BUDGET_MODE=" + mode, "FUGARO_BUDGET_GRACE=5s",
		// The job's own names: this process is a Cloud Run execution of the
		// repository's job and not a local invocation (D149), so `fugaro exec`
		// reads the run's identity from the launch's ticket rather than the
		// developer's own credentials.
		"CLOUD_RUN_EXECUTION=" + e2eExecution.Name, "CLOUD_RUN_JOB=" + e2eExecution.Job,
		"FUGARO_GCP_PROJECT=" + e2eExecution.GCPProject, "FUGARO_REGION=" + e2eExecution.Region,
		"FUGARO_PROJECT=aurora",
		"FIXTURE_FAILS_FILE=" + filepath.Join(tmp, "fails"),
		identitywire.TicketEnv + "=" + psTicketFixture,
		// The service is the fake's own address: the address a run's model
		// calls go to is the service's when the installation has one, so the
		// claim and the calls are answered by the one host.
		"FUGARO_CREDENTIALS_SERVICE_URL=" + up.URL,
		"GCE_METADATA_HOST=" + meta,
	}, budgetDB.Env()...)
	if auth == "oauth" {
		env = append(env, "CLAUDE_CODE_OAUTH_TOKEN=oauth-e2e-token-abcdef")
	} else {
		env = append(env, "ANTHROPIC_API_KEY=sk-ant-e2e-0123456789abcdefghijklmnop")
	}
	cmd.Env = env
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGQUIT) }
	cmd.WaitDelay = 5 * time.Second
	started := make(chan struct{})
	if onStart != nil {
		callsFile := filepath.Join(filepath.Dir(r.claude), "calls.jsonl")
		go func() {
			defer close(started)
			deadline := time.Now().Add(agentStartTimeout)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(callsFile); err == nil {
					onStart(r)
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Errorf("the agent never started")
		}()
	} else {
		close(started)
	}
	out, runErr := cmd.CombinedOutput()
	<-started
	r.out = string(out)
	t.Logf("fugaro exec output (err=%v):\n%s", runErr, out)
	if cmd.ProcessState == nil {
		t.Fatalf("fugaro exec never started: %v", runErr)
	}
	r.exit = cmd.ProcessState.ExitCode()
	data, err := os.ReadFile(filepath.Join(r.bucket, "runs", e2eBudgetSlug, runID, "result.json"))
	if err != nil {
		t.Fatalf("no result.json: %v\n%s", err, out)
	}
	if err := json.Unmarshal(data, &r.rec); err != nil {
		t.Fatal(err)
	}
	if _, err := fake.Load(providerState); err != nil {
		t.Fatal(err)
	}
	return r
}

// e2eServed is one scripted answer as the credentials service answers it: the
// tier and the credential that answered beside the model's own body, which is
// what decides that the call settles as money the run paid for. An answer that
// already names a tier keeps it.
// e2eServed marks one model answer as the credentials service's, with the tier
// the credential that served it sits on: the installation's shared key for an
// api-key repository (tier B, priced and counted against the caps) and its own
// Claude account for an oauth one (tier A, whose dollars are notional, C1.16).
func e2eServed(auth string, rep anthropicfake.Reply) anthropicfake.Reply {
	if rep.Header == nil {
		rep.Header = http.Header{}
	}
	if rep.Header.Get(gateway.HeaderTier) == "" {
		tier, cred := gateway.TierB, "fixture-shared-b"
		if auth == "oauth" {
			tier, cred = gateway.TierA, "fixture-claude-account"
		}
		rep.Header.Set(gateway.HeaderTier, tier)
		rep.Header.Set(gateway.HeaderCredential, cred)
	}
	return rep
}

func (r *budgetRig) num(path string) int64 {
	r.t.Helper()
	switch v := r.db.Value(path).(type) {
	case nil:
		return 0
	case json.Number:
		n, _ := v.Int64()
		return n
	}
	r.t.Fatalf("%s = %#v", path, r.db.Value(path))
	return 0
}

func TestCloudBudgetRunWithFakes(t *testing.T) {
	// One model call of $0.04 through the gateway, then a clean run.
	impl := `{"shell":"echo feature > feature.txt && git add -A && git commit -qm 'Add feature' && fugaro verify test; printf 'Add feature\\n\\nAdds feature.txt.\\n' > \"$FUGARO_STATE_DIR/pr.md\"","api":[{"model":"` + e2eSonnet + `","max_tokens":4000}],"cost":1}`
	r := runBudget(t, "api-key", "enforce", `{"calls":[`+impl+`,`+reviewShip+`]}`, nil,
		anthropicfake.MessageOK(e2eSonnet, pricing.Usage{Output: 4000}))
	if r.exit != 0 || r.rec.Status != runstore.StatusSucceeded || r.rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("exit %d, record %+v", r.exit, r.rec)
	}
	day := budget.Day(time.Now())
	if r.rec.Budget == nil || r.rec.Budget.Mode != "enforce" || r.rec.Budget.GrantedMicros == 0 {
		t.Fatalf("budget record = %+v", r.rec.Budget)
	}
	if got := r.num(budget.PathRun(e2eBudgetSlug, runID) + "/spent"); got != 40_000 {
		t.Fatalf("spent = %d, want the call's $0.04", got)
	}
	if got := r.num(budget.PathSpendGlobal(day) + "/counted"); got != 40_000 {
		t.Fatalf("global counted = %d: the unused lease must be released", got)
	}
	if out, _ := r.db.Value(budget.PathOutcome(day, e2eBudgetSlug, runID)).(map[string]any); out == nil || out["status"] != "succeeded" {
		t.Fatalf("outcome = %v", out)
	}
	if r.db.Value(budget.PathAgent(e2eBudgetSlug, runID)) != nil {
		t.Fatal("the registry entry survived the run")
	}
	// The run's identity was claimed once, with the ticket this launch was
	// issued, and the claim carried this machine's own identity token -- the
	// metadata stand-in's answer, which is what the service admits a claim by.
	if asks := r.svc.claims(); len(asks) != 1 || asks[0].Ticket != psTicketFixture {
		t.Fatalf("the run's claims = %+v, want one claim of the launch's own ticket (LM7)", asks)
	}
	// And nothing of the run's identity is in the bucket: neither the ticket
	// nor the token the claim was answered with.
	err := filepath.WalkDir(r.bucket, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, _ := os.ReadFile(p)
		if strings.Contains(string(data), testutil.BudgetAPIKey) || strings.Contains(string(data), "eyJ") || strings.Contains(string(data), psTicketFixture) {
			t.Errorf("%s holds a Firebase credential or the run's identity", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.out, testutil.BudgetAPIKey) || strings.Contains(r.out, psTicketFixture) {
		t.Fatal("the API key or the launch's ticket is in the run's output")
	}
}

func TestCloudBudgetKillMidRun(t *testing.T) {
	impl := `{"shell":"echo feature > feature.txt && git add -A && git commit -qm 'Add feature'","sleep_s":60}`
	start := time.Now()
	r := runBudget(t, "api-key", "observe", `{"calls":[`+impl+`]}`, func(r *budgetRig) {
		time.Sleep(300 * time.Millisecond) // the kill streams are up by now
		r.db.Set(budget.PathKillGlobal, budget.Kill{On: true, By: "admin@example.invalid", Reason: "e2e", At: time.Now().UnixMilli()})
	})
	if r.exit != 0 || r.rec.Status != runstore.StatusHalted || r.rec.Outcome != runstore.OutcomeDraft ||
		r.rec.Halt == nil || r.rec.Halt.Reason != runstore.HaltKillSwitch || r.rec.Halt.Scope != "global" {
		t.Fatalf("exit %d, record %+v, halt %+v", r.exit, r.rec, r.rec.Halt)
	}
	if d := time.Since(start); d > 40*time.Second {
		t.Fatalf("the kill took %s to stop the run", d)
	}
}

func TestCloudBudgetOAuthNotional(t *testing.T) {
	// A run on the installation's own Claude account: it reaches the model
	// through the credentials service like every switched run (F30), the
	// service answers on its own subscription (tier A), and what such a call
	// costs is notional -- recorded against the repository and spent against no
	// cap (C1.16, D140).
	impl := `{"shell":"echo feature > feature.txt && git add -A && git commit -qm 'Add feature' && fugaro verify test; printf 'Add feature\\n\\nAdds feature.txt.\\n' > \"$FUGARO_STATE_DIR/pr.md\"","api":[{"model":"` + e2eSonnet + `","max_tokens":4000}],"cost":1}`
	r := runBudget(t, "oauth", "enforce", `{"calls":[`+impl+`,`+reviewShip+`]}`, nil,
		anthropicfake.MessageOK(e2eSonnet, pricing.Usage{Output: 4000}))
	if r.exit != 0 || r.rec.Status != runstore.StatusSucceeded {
		t.Fatalf("exit %d, record %+v", r.exit, r.rec)
	}
	day := budget.Day(time.Now())
	if got := r.num(budget.PathRun(e2eBudgetSlug, runID) + "/notional"); got != 40_000 {
		t.Fatalf("notional = %d, want the call's $0.04", got)
	}
	if got := r.num(budget.PathSpendGlobal(day) + "/counted"); got != 0 {
		t.Fatalf("an oauth run counted %d against the caps", got)
	}
	if got := r.num(budget.PathByModel(day, e2eBudgetSlug, e2eSonnet) + "/out"); got != 4000 {
		t.Fatalf("byModel out = %d", got)
	}
}
