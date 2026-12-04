package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// testSigner is the signer the fixture's installation mints through: the
// harness's own (testutil.BudgetSigner), which is the account its config block
// names and the one the fixture's fake IAM Credentials API signs as.
const testSigner = testutil.BudgetSigner

// launchBudgetFixture is a cloud fixture whose project has the budget
// backend: an RTDB fake this file seeds, the harness's signer and the IAM
// Credentials fake that signs as it.
type launchBudgetFixture struct {
	*cloudFixture
	db  *gcpfake.RTDB
	iam *gcpfake.IAMCredentials
}

func newLaunchBudget(t *testing.T, mode string) *launchBudgetFixture {
	t.Helper()
	return newLaunchBudgetWith(t, mode)
}

// newLaunchBudgetWith is newLaunchBudget with extra members written into its
// budget block, which is where an installation's own per-run caps live: the
// token cap (budget.max_run_tokens) is the one a chain read has no database
// counterpart for, and the one a test about an unreadable ledger turns on.
func newLaunchBudgetWith(t *testing.T, mode string, members ...string) *launchBudgetFixture {
	t.Helper()
	f := &launchBudgetFixture{cloudFixture: newCloudFixture(t)}
	f.db, f.iam = f.cloudFixture.budget.DB, f.cloudFixture.iam
	extra := ""
	for _, m := range members {
		extra += m + ", "
	}
	f.appendConfig(t, "budget: { mode: "+mode+", per_run_usd: 5, "+extra+"firebase_project: proj-1234, rtdb_url: "+f.db.URL+", token_signer: "+testSigner+
		", firebase_api_key: "+settingsFakeAPIKey+" }\n")
	f.db.Set("fugaro/project", "aurora")
	// The database a real installation runs against carries Fugaro's own mark
	// (init wrote it): a writer that asks the shared ownership check refuses a
	// database it cannot tell is this installation's, and every fixture is the
	// installation these commands are run for, not one somebody else's config
	// points at.
	f.db.Set(budget.PathMark, auroraMark())
	f.db.Set("config/mode", "enforce")
	seedLaunchCaps(f.db)
	// The job image's runner is a current release's: a launch that mints is
	// judged against it (the seal gate, sealSince), and a launch under a
	// published policy is judged against it too (policyImageGate, releasePolicy)
	// — a fixture that published this release's node onto an older image is a
	// run that halts at bootstrap, which is the state that gate refuses.
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", releasePolicy)
	return f
}

const budgetRun = "20261002-100000-abcd"

// launchReadIsNotTheBudget reports whether one of a launch's database calls is
// a read it makes whatever the budget's mode is, and is therefore not a budget
// read: the project policy's node, which the launch's own admission and skew
// gates read (plan task 1.5 step 4), and the roles node, which its role check
// reads (plan task RS6a). Two tests below pin that a launch whose budget is off
// — or whose pre-check was skipped — makes no other call: no cap, no kill
// switch, no lease, no token.
// The launch also reads the project layer a repository's file resolves over
// (S1) and registers the work item with the orchestrator (#4595), whose store
// is checked as this database's own first (the marker, the root, the state):
// none of them is a cap, a kill switch or a lease.
func launchReadIsNotTheBudget(r gcpfake.Request) bool {
	if strings.HasPrefix(r.Path, "/orchestrator/") {
		return r.Method == "GET" || r.Method == "PUT"
	}
	if r.Method != "GET" {
		return false
	}
	for _, part := range []string{"config/policy/", "policyRules", accesslib.PathNode, "/fugaro/project.json", "/fugaro/mark.json"} {
		if strings.Contains(r.Path, part) {
			return true
		}
	}
	return r.Path == "/.json"
}

func runBudget(t *testing.T, extra ...string) (string, string, error) {
	t.Helper()
	return execute(t, append([]string{"run", "--repo", "acme/app", "--run-id", budgetRun, "Add a feature"}, extra...)...)
}

func TestLaunchRefusesAStaleRunIDOnAFollowUp(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	env := memEnv(t, f.cloudFixture)
	writeBuildRecordInto(t, env, appSlug, "web", releasePolicy)
	stale := &task.Spec{Version: 1, RunID: "20991231-000000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web",
		Branch: "fugaro/20991231-120000-abcd", PR: 42, PreviousRun: "20991231-120000-abcd"}
	if _, err := launchRun(context.Background(), env, appSlug, stale, time.Now()); err == nil {
		t.Fatalf("a follow-up whose run id sorts before its branch's was launched: the branch it names was created after the run itself")
	}
	if asks := askedTickets(t, f.service); len(asks) != 0 {
		t.Fatalf("a refused launch asked the service %d times for an identity: %v", len(asks), asks)
	}

	// The same follow-up under a run id after that run's is admitted, and the
	// identity it asks for names the branch it continues.
	fresh := *stale
	fresh.RunID = "20991231-130000-abcd"
	if _, err := launchRun(context.Background(), env, appSlug, &fresh, time.Now()); err != nil {
		t.Fatal(err)
	}
	if ask := oneAskedTicket(t, f.cloudFixture); ask.Branch != stale.Branch {
		t.Fatalf("the ask names branch %q, want the branch it continues %q", ask.Branch, stale.Branch)
	}
}

// newOffModeBudget is the launch fixture of an installation that has a budget
// database — with the signer it mints through and the caps a launch is
// pre-checked against — and whose config spells the mode off. Under AB4 the
// mode decides nothing about the mint, so the spelling that used to mean "mint
// nothing" is deliberately the one these tests use: what they vary instead is
// what the database holds (a published policy, and how it answers), and every
// one of them mints a token whatever they find there.
func newOffModeBudget(t *testing.T) *launchBudgetFixture {
	t.Helper()
	return newLaunchBudgetWith(t, "off")
}

// The launcher mints for every launch of a configuration that names a budget
// database — whatever the local mode says and whether or not a policy is
// published (AB4, F7) — and this test pins the three shapes that used to be
// told apart by the policy read: nothing published (the launch that minted
// nothing before), a published policy (the run's identity, and the job's own
// environment left alone), and a database with no signer to mint with (still
// the one refusal, because the identity is what the run is given).
//
// The runner's "budget off, no token" path stays a legacy installation rather
// than a hole for a different reason now: an installation with no database
// mints nothing and is refused at the launch instead (budgetBackendOn).
func TestTheLauncherMintsWhateverTheModeAndThePolicy(t *testing.T) {
	// The fixture's own block is the shape under test, so a subtest that wants
	// another one REPLACES it: the config carries one budget key, and appending
	// a second is a file this program cannot read (appendConfig's own note).
	budget := func(f *launchBudgetFixture) string {
		return "budget: { mode: off, per_run_usd: 5, firebase_project: proj-1234, rtdb_url: " + f.db.URL + ", token_signer: " + testSigner +
			", firebase_api_key: " + settingsFakeAPIKey + " }\n"
	}
	// The allow-list admits the fixture's repository: a published policy with
	// an empty allow_repos is deny-all (plan task 1.5), so a policy that names
	// no repository would refuse the launch before the ask these subtests are
	// about.
	policy := `{"version":9,"budget":{"mode":"enforce","per_run_usd":5},"allow_repos":["github/acme/*"]}`

	t.Run("nothing published, an ask", func(t *testing.T) {
		f := newOffModeBudget(t)
		setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"), budget(f))
		if _, _, err := runBudget(t); err != nil {
			t.Fatal(err)
		}
		ask := oneAskedTicket(t, f.cloudFixture)
		if ask.Slug != appSlug || ask.Run != budgetRun {
			t.Fatalf("the ask names %s/%s, want this run (%s/%s): a policy is not what makes a launch ask the service for its identity (AB4, F7)", ask.Slug, ask.Run, appSlug, budgetRun)
		}
	})
	t.Run("a policy, an ask", func(t *testing.T) {
		f := newOffModeBudget(t)
		setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"), budget(f))
		f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
		f.db.Set(projectpolicy.PathShared(), json.RawMessage(policy))
		var env map[string]string
		f.run.OnRun = func(c gcpfake.RunCall) { env = c.Env }
		if _, _, err := runBudget(t); err != nil {
			t.Fatal(err)
		}
		if ask := oneAskedTicket(t, f.cloudFixture); ask.Slug != appSlug || ask.Run != budgetRun {
			t.Fatalf("the ask names %s/%s, want this run (%s/%s)", ask.Slug, ask.Run, appSlug, budgetRun)
		}
		// M2: the launch hands this execution the ticket, and the ticket is the
		// run request's, not the job's deployment (that environment is update
		// --repo's, and internal/infra pins that it never carries one). The
		// launch is not the deploy: the job's own environment is the one the
		// mode was deployed with, and the launcher does not rewrite it to the
		// policy's mode. What the policy decides is the runner's mode, which it
		// reads with the identity the ticket stands for.
		if v := env[identitywire.TicketEnv]; v != ticketValue {
			t.Fatalf("%s is %q, want the ticket the service issued", identitywire.TicketEnv, v)
		}
		if env[runner.BudgetModeEnv] == "enforce" {
			t.Fatalf("the launcher rewrote the job's %s to the policy's", runner.BudgetModeEnv)
		}
	})
	t.Run("no signer, a refusal", func(t *testing.T) {
		f := newOffModeBudget(t)
		setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"), "budget: { mode: off, per_run_usd: 5, rtdb_url: "+f.db.URL+", firebase_api_key: "+settingsFakeAPIKey+" }\n")
		_, _, err := runBudget(t)
		if err == nil || !strings.Contains(err.Error(), "budget.token_signer") {
			t.Fatalf("err = %v, want the missing-signer refusal", err)
		}
		if launchedAny(f) {
			t.Fatal("the run was launched without a budget identity")
		}
	})
}

// The launch reads the policy once. Two things read it on this path: the gate,
// before anything of the launch exists, and the mint decision, because a
// published policy is what makes a token necessary whatever the local mode is.
// Two reads are two chances for an owner to change the node under one launch,
// on the launch that mints a run its identity, so both go through the launch's
// one memoized read (policyReadOnce) and the database sees a single GET of the
// node. (The runner reads it again in its own process; that read is the one
// that counts.)
//
// Mutation (run, restored): read it directly in launchPolicyGates again
// (projectPolicyRead instead of env.policy.read) — the count below becomes 2
// and this test fails.
func TestLaunchReadsThePolicyOnce(t *testing.T) {
	f := newOffModeBudget(t)
	setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"), "budget: { mode: off, per_run_usd: 5, rtdb_url: "+f.db.URL+", token_signer: "+testSigner+
		", firebase_api_key: "+settingsFakeAPIKey+" }\n")
	publishPolicy(t, f, `{"version":9,"budget":{"mode":"enforce","per_run_usd":5},"allow_repos":["*"]}`)
	if _, _, err := runBudget(t); err != nil {
		t.Fatal(err)
	}
	reads := 0
	for _, r := range f.db.Requests() {
		if r.Method == http.MethodGet && strings.Contains(r.Path, projectpolicy.PathShared()) {
			reads++
		}
	}
	if reads != 1 {
		t.Fatalf("%d reads of %s in one launch, want 1: the gate and the mint decision must not be admitted against two different policies", reads, projectpolicy.PathShared())
	}
}

// L2 of the PR #379 review, the first mutation no test caught: the CLI must
// not read a denied read of a published policy as "no policy here". The
// marker is deployed, so a policy may exist, and the database refuses the node
// to this operator — the rules were changed out from under it. Reading that as
// an absent node would launch the run with no budget identity at all, and the
// run would then go on with the project's policy unread and unenforced.
//
// A second mutation lives here, and this test carries the observable that
// catches it: swallowing the error in the launch gate (launchPolicyGates) so
// the launch goes on. Nothing else tells the two apart — the mint's own read
// then fails with the same message and the same exit code, no token is
// written and no execution is created either way. What differs is where the
// launch stopped: with the gate swallowing, createTask has already run, so the
// run's task.json is in the bucket. No stored task is this gate's promise
// ("a refused launch leaves nothing behind at all"), and it is asserted below.
func TestLaunchRefusesADeniedPolicyRead(t *testing.T) {
	f := newOffModeBudget(t)
	setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"), "budget: { mode: off, per_run_usd: 5, rtdb_url: "+f.db.URL+", token_signer: "+testSigner+
		", firebase_api_key: "+settingsFakeAPIKey+" }\n")
	f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.db.Set(projectpolicy.PathShared(), json.RawMessage(`{"version":9,"budget":{"mode":"enforce","per_run_usd":5}}`))
	f.db.DenyRead(projectpolicy.PathShared())
	_, _, err := runBudget(t)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want a refusal (the policy node is published and cannot be read)", err)
	}
	// The remedy is the plain update, not --firebase-project: the rules stage
	// is what deploys the generation the marker is about (init_rules_stage.go).
	for _, want := range []string{projectpolicy.PathShared(), projectpolicy.PathRulesMarker(), "fugaro update", "rules stage"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if launchedAny(f) {
		t.Fatal("a denied read of a published policy launched the run")
	}
	if storedTask(t, f.cloudFixture) {
		t.Error("the refused launch stored a task: the gate read the policy after createTask had run")
	}
}

// Carried review item (b), the CLI half: the decoder reports the top-level
// keys nobody reads, the runner logs them and goes on (an image cannot be
// upgraded mid-run), and the CLI — which the operator can upgrade — refuses
// them, because a misspelt key is a policy the owner believes he set.
func TestLaunchRefusesAPolicyKeyThisFugaroDoesNotKnow(t *testing.T) {
	f := newOffModeBudget(t)
	setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"), "budget: { mode: off, per_run_usd: 5, rtdb_url: "+f.db.URL+", token_signer: "+testSigner+
		", firebase_api_key: "+settingsFakeAPIKey+" }\n")
	f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.db.Set(projectpolicy.PathShared(), json.RawMessage(`{"version":9,"allow_repo":["acme/*"]}`))
	_, _, err := runBudget(t)
	if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "allow_repo") {
		t.Fatalf("err = %v, want a refusal naming the unknown key", err)
	}
	// The refusal names the node itself, and policyReadErr must leave it alone:
	// re-prefixing it printed the same path twice ("config/policy/shared:
	// config/policy/shared lists ...").
	if n := strings.Count(err.Error(), projectpolicy.PathShared()); n != 1 {
		t.Errorf("the refusal names %s %d times, want once: %v", projectpolicy.PathShared(), n, err)
	}
	// The newer release is a binary the operator installs, and `fugaro
	// upgrade` never replaces the binary it runs: the refusal names the
	// package manager's command, with the update that follows it.
	if !strings.Contains(err.Error(), "brew upgrade dimipaun/tap/fugaro") {
		t.Errorf("the refusal does not name the binary upgrade: %v", err)
	}
	if strings.Contains(err.Error(), "fugaro upgrade") {
		t.Errorf("the refusal sends the operator to fugaro upgrade, which never upgrades fugaro itself: %v", err)
	}
	if launchedAny(f) {
		t.Fatal("the run was launched with a policy this Fugaro does not understand")
	}
}

// The branch of the CLI's policy read no test reached (the review of PR #379): a
// policy node the database handed over and this Fugaro could not read is the
// project's own published data, so it is the user's error (exit 1) — the class
// dbErr and checkDBProject use for a bad node in the same database. It used to
// fall through to remote (exit 2), which sends the operator to the dashboard
// for a policy he wrote himself.
func TestLaunchClassifiesAMalformedPolicyAsTheUsersOwnError(t *testing.T) {
	for name, node := range map[string]string{
		"a budget the decoder refuses": `{"version":9,"budget":{"mode":"nonsense"}}`,
		"a node with no version":       `{"budget":{"mode":"enforce"}}`,
		"not a JSON object":            `["budget"]`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newOffModeBudget(t)
			setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"), "budget: { mode: off, per_run_usd: 5, rtdb_url: "+f.db.URL+", token_signer: "+testSigner+
				", firebase_api_key: "+settingsFakeAPIKey+" }\n")
			f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
			f.db.Set(projectpolicy.PathShared(), json.RawMessage(node))
			_, _, err := runBudget(t)
			if err == nil || ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v (exit %d), want the user's own error (exit %d)", err, ExitCode(err), ExitUserError)
			}
			if !strings.Contains(err.Error(), projectpolicy.PathShared()) {
				t.Errorf("the refusal does not name the node to fix: %v", err)
			}
			if launchedAny(f) {
				t.Fatal("a launch read a policy it cannot parse and launched the run anyway")
			}
		})
	}
}

// The other half of the same split: an outage is remote (exit 2) — the launch
// cannot see whether the project has a policy at all, and nothing the operator
// writes in the policy would help. It fails closed, like dbErr.
func TestLaunchClassifiesAnUnreachablePolicyReadAsRemote(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	// The port stays held and every connection is dropped: a closed port can be
	// taken by another test's server between the close and the launch.
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	f := newOffModeBudget(t)
	setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"), "budget: { mode: off, per_run_usd: 5, rtdb_url: http://"+addr+", token_signer: "+testSigner+
		", firebase_api_key: "+settingsFakeAPIKey+" }\n")
	_, _, err = runBudget(t)
	if err == nil || ExitCode(err) != ExitRemoteError {
		t.Fatalf("err = %v (exit %d), want a remote failure (exit %d)", err, ExitCode(err), ExitRemoteError)
	}
	if launchedAny(f) {
		t.Fatal("the run was launched without seeing the project's policy")
	}
}

// policyExists reads the published node the way planRepo does — the memoized
// read, then exists — for a gate that only asks whether something is there.
func policyExists(t *testing.T, f *projectFixture, node any) (bool, error) {
	t.Helper()
	f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.db.Set(projectpolicy.PathShared(), node)
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	var once policyReadOnce
	return once.exists(context.Background(), lc)
}

// A node written in an older version is published: the gate planRepo passes
// readies the repository's jobs to read a policy, and the policy stage of the
// same `fugaro update` migrates that node in place. Classifying it as "no
// policy, but an error" is what stopped the run at the repository stage, one
// stage before the migration, with the delete-and-publish remedy — a second
// command for a node this one was about to rewrite.
func TestPolicyExistsCountsAnOlderVersionNode(t *testing.T) {
	f := newProjectFixture(t, "")
	found, err := policyExists(t, f, v3Node(nil))
	if err != nil {
		t.Fatalf("an older published node was refused, so the gates before the policy stage stop the run: %v", err)
	}
	if !found {
		t.Error("an older published node was read as no policy at all, so Readiness's D11 gate would ready the jobs for a project with no policy to read")
	}
}

// The direction that stays a refusal: a node ahead of the binary is one no
// stage of this run can read or migrate, so the gate still stops it — with the
// remedy that fits it (upgrade Fugaro), not with a node this binary could
// write over.
func TestPolicyExistsRefusesANewerNode(t *testing.T) {
	f := newProjectFixture(t, "")
	found, err := policyExists(t, f, map[string]any{"version": projectpolicy.Version + 1})
	if err == nil {
		t.Fatal("a node written by a newer Fugaro was accepted as one this binary can go on with")
	}
	if found {
		t.Error("the refusal reports the node as an ordinary published policy")
	}
	if !strings.Contains(err.Error(), "upgrade Fugaro") {
		t.Errorf("the refusal does not carry the remedy for a node ahead of the binary: %v", err)
	}
}

// And a node no version words is not an older node: nothing migrates it, so
// the gate keeps refusing it, naming the node.
func TestPolicyExistsRefusesAMalformedNode(t *testing.T) {
	for name, node := range map[string]json.RawMessage{
		"not a JSON object":                json.RawMessage(`["budget"]`),
		"no version at all":                json.RawMessage(`{"budget":{"mode":"enforce"}}`),
		"a version that is not an integer": json.RawMessage(`{"version":"three"}`),
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFixture(t, "")
			found, err := policyExists(t, f, node)
			if err == nil || found {
				t.Fatalf("found = %v, err = %v, want a refusal", found, err)
			}
			if !strings.Contains(err.Error(), projectpolicy.PathShared()) {
				t.Errorf("the refusal does not name the node to fix: %v", err)
			}
		})
	}
}

// TestTheTicketIsHandedToTheExecutionAndToNothingElse: the ticket is the run's
// identity until it claims it, and it is handed to ONE place — the execution's
// own environment, under the contract's name (identitywire.TicketEnv, M2). It
// is not in the job's definition, not in a logging request, not printed and
// not written to the database: every one of those is a reader that outlives the
// claim the ticket dies at.
func TestTheTicketIsHandedToTheExecutionAndToNothingElse(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	var env map[string]string
	f.run.OnRun = func(c gcpfake.RunCall) { env = c.Env }
	out, errOut, err := runBudget(t)
	if err != nil {
		t.Fatal(err)
	}
	secret := ticketValue
	if env[identitywire.TicketEnv] != secret {
		t.Fatalf("%s is %q, want the ticket the service issued", identitywire.TicketEnv, env[identitywire.TicketEnv])
	}
	for _, r := range f.run.Requests() {
		if strings.HasSuffix(r.Path, ":run") {
			continue
		}
		if strings.Contains(string(r.Body), secret) || strings.Contains(r.Path+r.Query, secret) {
			t.Fatalf("the ticket reached the jobs.run request %s %s", r.Method, r.Path)
		}
	}
	for _, r := range f.logging.Requests() {
		if strings.Contains(string(r.Body), secret) {
			t.Fatalf("the ticket reached a logging request")
		}
	}
	if strings.Contains(out+errOut, secret) {
		t.Fatal("the ticket was printed")
	}
	for _, r := range f.db.Requests() {
		if strings.Contains(string(r.Body)+r.Path+r.Query, secret) {
			t.Fatal("the ticket reached the database")
		}
	}
	// The launcher's own database calls carry no ticket either (the
	// pre-check acts as the person; here no_auth sends nothing).
	for _, c := range f.db.Credentials() {
		if strings.TrimSpace(c) != "" {
			t.Fatalf("credentials sent to the database fake: %q", c)
		}
	}
}

func launchedAny(f *launchBudgetFixture) bool {
	n := 0
	for _, r := range f.run.Requests() {
		if strings.HasSuffix(r.Path, ":run") {
			n++
		}
	}
	return n > 0
}

func TestPrecheckKilledRefuses(t *testing.T) {
	for _, node := range []string{"config/kill/global", budget.PathKillRepo(appSlug)} {
		f := newLaunchBudget(t, "enforce")
		f.db.Set(node, map[string]any{"on": true, "by": "boss@example.com", "reason": "incident \x1b[31m 42", "at": time.Now().UnixMilli()})
		_, errOut, err := runBudget(t)
		if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "kill switch") || !strings.Contains(err.Error(), "--no-budget-check") {
			t.Fatalf("%s: err = %v", node, err)
		}
		if strings.Contains(err.Error()+errOut, "\x1b") {
			t.Fatal("terminal controls from the kill reason reached the message")
		}
		if launchedAny(f) || len(askedTickets(t, f.service)) != 0 {
			t.Fatalf("a refused launch asked for an identity or launched (%s)", node)
		}
	}
}

func TestPrecheckKilledRefusesInObserve(t *testing.T) {
	f := newLaunchBudget(t, "observe")
	f.db.Set("config/mode", "observe")
	f.db.Set("config/kill/global", map[string]any{"on": true})
	if _, _, err := runBudget(t); ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v", err)
	}
}

func TestPrecheckNoCapRefuses(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.db.Set("config/caps/defaults", nil)
	_, _, err := runBudget(t)
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "no_cap") {
		t.Fatalf("err = %v", err)
	}
	if launchedAny(f) || len(askedTickets(t, f.service)) != 0 {
		t.Fatal("asked or launched")
	}
}

func TestPrecheckLowHeadroomRefuses(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	// $0.10 left of the repository's $50 day.
	f.db.Set(budget.PathSpendRepo(today(), appSlug), map[string]any{"counted": 49_900_000})
	_, errOut, err := runBudget(t)
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "repo_daily_cap") {
		t.Fatalf("err = %v", err)
	}
	// That counter is past 80% of the same cap, and the refusal is what
	// speaks: nothing warns beside a launch that is not starting.
	if strings.Contains(errOut, "past 80% warns") {
		t.Fatalf("a refused launch carried the 80%% warning: %q", errOut)
	}
	// Exactly the minimum left passes.
	f.db.Set(budget.PathSpendRepo(today(), appSlug), map[string]any{"counted": 49_750_000})
	if _, _, err := runBudget(t); err != nil {
		t.Fatalf("$0.25 of headroom is enough: %v", err)
	}
}

// TestRunAttemptsBudgetPrecheckCountsAllAtOnce pins the ruling item 4 of the
// design generic-tool review (2026-10-13): a best-of-N batch leases N *
// budget.MinLaunchHeadroom once, before any attempt, instead of one
// MinLaunchHeadroom lease per attempt (which would let a batch with
// headroom for only its first attempt start, then halt attempts 2..N one
// at a time). $0.25 is TestPrecheckLowHeadroomRefuses's own boundary for a
// single run; two attempts need $0.50.
func TestRunAttemptsBudgetPrecheckCountsAllAtOnce(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	setMaxParallel(t, 5)
	f.db.Set(budget.PathSpendRepo(today(), appSlug), map[string]any{"counted": 49_750_000}) // $0.25 left
	_, _, err := execute(t, "run", "--repo", "acme/app", "--attempts", "2", "task")
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "repo_daily_cap") || !strings.Contains(err.Error(), "needs headroom for all 2") {
		t.Fatalf("err = %v", err)
	}
	if launchedAny(f) {
		t.Fatal("a batch refused by the budget must not launch any of it")
	}
	f.db.Set(budget.PathSpendRepo(today(), appSlug), map[string]any{"counted": 49_500_000}) // $0.50 left
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--attempts", "2", "task"); err != nil {
		t.Fatalf("$0.50 of headroom is enough for 2 attempts: %v", err)
	}
}

// TestRunAttemptsBudgetNotesPrintOncePerBatch pins the rest of item 4: the
// budget pre-check's notes (and, in TestRunAttemptsBudgetNoBudgetCheckWarnsOnce,
// the --no-budget-check warning) print once for the whole batch, not once
// per attempt — observe mode's advisory note is the simplest way to force
// Precheck to return a Note on a launch it still allows. The counter that
// leaves too little headroom for that note is past 80% of the same cap, so
// the launch carries the 80% warning too, and it is counted the same way.
func TestRunAttemptsBudgetNotesPrintOncePerBatch(t *testing.T) {
	f := newLaunchBudget(t, "observe")
	setMaxParallel(t, 5)
	f.db.Set("config/mode", "observe")
	f.db.Set(budget.PathSpendRepo(today(), appSlug), map[string]any{"counted": 49_900_000})
	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--attempts", "3", "task")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"budget: the project is in observe mode", "budget: the repository's daily cap"} {
		if n := strings.Count(errOut, want); n != 1 {
			t.Fatalf("%q printed %d times for a 3-attempt batch, want 1: %q", want, n, errOut)
		}
	}
	if n := strings.Count(errOut, "budget: "); n != 2 {
		t.Fatalf("the batch carried %d budget notes, want 2, one each: %q", n, errOut)
	}
	if !launchedAny(f) {
		t.Fatal("observe must still launch")
	}
}

// TestRunAttemptsBudgetNoBudgetCheckWarnsOnce is
// TestRunAttemptsBudgetNotesPrintOncePerBatch's --no-budget-check half.
func TestRunAttemptsBudgetNoBudgetCheckWarnsOnce(t *testing.T) {
	newLaunchBudget(t, "enforce")
	setMaxParallel(t, 5)
	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--attempts", "3", "--no-budget-check", "task")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(errOut, "--no-budget-check"); n != 1 {
		t.Fatalf("the --no-budget-check warning printed %d times for a 3-attempt batch, want 1: %q", n, errOut)
	}
}

func TestPrecheckGlobalHeadroom(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.db.Set(budget.PathSpendGlobal(today()), map[string]any{"counted": 99_900_000})
	_, errOut, err := runBudget(t)
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "global_daily_cap") {
		t.Fatalf("err = %v", err)
	}
	// Past 80% of the project's cap, but the refusal is what speaks.
	if strings.Contains(errOut, "past 80% warns") {
		t.Fatalf("a refused launch carried the 80%% warning: %q", errOut)
	}
}

func TestPrecheckObserveWarnsOnly(t *testing.T) {
	f := newLaunchBudget(t, "observe")
	f.db.Set("config/mode", "observe")
	f.db.Set(budget.PathSpendRepo(today(), appSlug), map[string]any{"counted": 49_900_000})
	_, errOut, err := runBudget(t)
	if err != nil || !strings.Contains(errOut, "observe") || !launchedAny(f) {
		t.Fatalf("observe must launch with a note: %v / %q", err, errOut)
	}
}

func TestPrecheckForeignProjectRefuses(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.db.Set("fugaro/project", "other")
	if _, _, err := runBudget(t); ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "foreign_project") {
		t.Fatalf("err = %v", err)
	}
	f.db.Set("fugaro/project", nil)
	if _, _, err := runBudget(t); ExitCode(err) != ExitUserError {
		t.Fatalf("an unmarked database must refuse: %v", err)
	}
}

func TestPrecheckUnreadableExits2(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.db.Refuse(503, "UNAVAILABLE", "", "down")
	_, _, err := runBudget(t)
	if ExitCode(err) != ExitRemoteError || err == nil || !strings.Contains(err.Error(), "fail closed") {
		t.Fatalf("err = %v", err)
	}
	if launchedAny(f) || len(askedTickets(t, f.service)) != 0 {
		t.Fatal("an unreadable database must not launch or ask for an identity")
	}
}

func TestNoBudgetCheckSkipsOnlyPrecheck(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.db.Set("config/kill/global", map[string]any{"on": true})
	_, errOut, err := runBudget(t, "--no-budget-check")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "--no-budget-check") {
		t.Fatalf("the skip is not announced: %q", errOut)
	}
	// The ask still happens, and the pre-check's own reads did not: the only
	// calls left are the policy read the launch makes for itself (its
	// admission and skew gates, plan task 1.5 step 4) and the roles node the
	// launch's role check reads (plan task RS6a), never a cap, a kill switch
	// or a lease.
	if len(askedTickets(t, f.service)) != 1 || !launchedAny(f) {
		t.Fatal("the skip must still ask for the run's identity and launch")
	}
	for _, r := range f.db.Requests() {
		if !launchReadIsNotTheBudget(r) {
			t.Fatalf("--no-budget-check skipped the pre-check, but the launch made a budget read: %s %s", r.Method, r.Path)
		}
	}
}

// The pre-check and the mint are the database's, not the mode's (AB4, F7):
// `budget.mode: off` with a database and a signer is a launch like any other
// now, and the three modes are pinned together here because the point is that
// they are the same launch. What the mode used to buy — no database call at
// all, no token — is gone: the pre-check reads the database (the kill switch
// below is on, so the launch is refused for it) and, with the switch off, the
// same launch asks the service for the run's identity.
func TestABudgetOffInstallationChecksAndAsksLikeAnyOther(t *testing.T) {
	for _, mode := range []string{"off", "observe", "enforce"} {
		t.Run(mode, func(t *testing.T) {
			f := newLaunchBudget(t, mode)
			f.db.Set("config/kill/global", map[string]any{"on": true})
			_, errOut, err := runBudget(t)
			if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "kill switch") {
				t.Fatalf("err = %v (%s), want the pre-check's kill-switch refusal: every launch of an installation with a database is pre-checked", err, errOut)
			}
			if launchedAny(f) || len(askedTickets(t, f.service)) != 0 {
				t.Fatal("a refused launch asked for an identity or launched")
			}
			g := newLaunchBudget(t, mode)
			if _, _, err := runBudget(t); err != nil {
				t.Fatal(err)
			}
			if len(askedTickets(t, g.service)) != 1 {
				t.Fatal("a launch of an installation with a budget database asked the service for no identity")
			}
		})
	}
}

func TestBackendWithoutSignerIsRefused(t *testing.T) {
	f := newCloudFixture(t)
	db := gcpfake.NewRTDB(t)
	f.appendConfig(t, "budget: { mode: observe, rtdb_url: "+db.URL+" }\n")
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", budgetRun, "--no-budget-check", "Add a feature")
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "token_signer") {
		t.Fatalf("err = %v", err)
	}
}

// TestAFailedAskReleasesTheClaimAndLeavesNothing: an ask the service does not
// answer is the launch's own retryable refusal, and the claim it took before
// asking has to go back with it — a claim held by a launch that never started
// is a run no other launch of the same id can start.
func TestAFailedAskReleasesTheClaimAndLeavesNothing(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	good := launchAskTicket
	launchAskTicket = func(context.Context, *launchIssuer, identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		return identitywire.TicketResponse{}, &ticketUnanswered{err: errors.New("the service did not answer")}
	}
	_, _, err := runBudget(t)
	if err == nil || !strings.Contains(err.Error(), "the service did not answer") {
		t.Fatalf("err = %v, want the ask's own error", err)
	}
	if launchedAny(f) {
		t.Fatal("a failed ask launched the run")
	}
	launchAskTicket = good
	if _, _, err := runBudget(t); err != nil {
		t.Fatalf("the claim was not released: %v", err)
	}
}

func TestPrecheckSkippedForAnAlreadyLaunchedRun(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	if _, _, err := runBudget(t); err != nil {
		t.Fatal(err)
	}
	f.db.Set("config/kill/global", map[string]any{"on": true})
	out, _, err := runBudget(t, "--json")
	if err != nil || !strings.Contains(out, "already-launched") {
		t.Fatalf("a repeated run id must report its launch, not be refused: %q, %v", out, err)
	}
	if n := len(askedTickets(t, f.service)); n != 1 {
		t.Fatalf("a repeated run id asked the service for an identity again: %d", n)
	}
}

// askedWindow is the window the launcher asked the service to issue this run's
// identity for, as the time it reaches from the ask.
func askedWindow(t *testing.T, f *launchBudgetFixture, launch time.Time) time.Time {
	t.Helper()
	return launch.Add(time.Duration(oneAskedTicket(t, f.cloudFixture).MaxRuntimeSeconds) * time.Second)
}

// The identity's window follows the TARGET job's task timeout, not the
// longest of every Fugaro job.
func TestTheAskedWindowFollowsTheTargetJobTimeout(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target time.Duration
		other  time.Duration
		want   time.Duration // fx - launch, before queueing and slack
	}{
		{"short target, long other job", 30 * time.Minute, 30 * time.Hour, 30 * time.Minute},
		{"long target, short other job", 6 * time.Hour, 20 * time.Minute, 6 * time.Hour},
		{"no timeout on the job: Cloud Run's 10m default", 0, 30 * time.Hour, 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			other := gcp.JobName("github--acme-other", "svc")
			f.run.AddJob(other, "1", "512Mi")
			f.run.SetJobTimeout(other, tc.other)
			if tc.target > 0 {
				f.run.SetJobTimeout(gcp.JobName(appSlug, "web"), tc.target)
			}
			start := time.Now()
			if _, _, err := runBudget(t); err != nil {
				t.Fatal(err)
			}
			got := askedWindow(t, f, start).Sub(start)
			lo := tc.want
			if got < lo || got > lo+2*time.Minute {
				t.Fatalf("the asked window is %v, want about %v", got, lo)
			}
		})
	}
}

// TestTheAskedWindowFollowsTheNamedAccountJobTimeout is review finding #1's
// audit of every other place that derives a job from a workflow without the
// account token: the ask used to read the DEFAULT account's job timeout
// (e.be.TaskTimeout(ctx, slug, spec.Workflow)) even for a named run, which
// actually starts gcp.WorkflowVariant(spec.Workflow, spec.OAuthToken) — a
// distinct job that can have its own, different timeout. Fixed: the ask reads
// the variant job's timeout.
func TestTheAskedWindowFollowsTheNamedAccountJobTimeout(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.appendConfig(t, "claude_accounts:\n  acme-personal:\n    allow_data_to: [acme/app]\n")
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", releaseIdentity) // at once named tokens' and the ask's
	variant := gcp.WorkflowVariant("web", "acme-personal")
	f.run.AddJob(gcp.JobName(appSlug, variant), "4", "8Gi")
	f.run.SetJobTimeout(gcp.JobName(appSlug, variant), 30*time.Minute)
	f.run.SetJobTimeout(gcp.JobName(appSlug, "web"), 6*time.Hour) // the default account's job: must not be read

	start := time.Now()
	if _, _, err := runBudget(t, "--token", "acme-personal"); err != nil {
		t.Fatal(err)
	}
	got := askedWindow(t, f, start).Sub(start)
	want := 30 * time.Minute
	if got < want || got > want+2*time.Minute {
		t.Fatalf("the asked window is %v, want about %v (the named job's timeout, not the default job's 6h)", got, want)
	}
}

// TestLaunchWarnsAtEightyPercent: a launch whose repository or project daily
// counter has passed 80% of its cap prints one budget: warning line and
// launches anyway (R5); 79.9% prints none. The repository's cap here is the
// $50 default, the project's the $100 global one.
func TestLaunchWarnsAtEightyPercent(t *testing.T) {
	for _, tc := range []struct {
		counted int64
		want    bool
	}{
		{39_950_000, false}, // 79.9% of the repository's $50 day
		{40_000_000, true},  // exactly 80%
	} {
		f := newLaunchBudget(t, "enforce")
		f.db.Set(budget.PathSpendRepo(today(), appSlug), map[string]any{"counted": tc.counted})
		_, errOut, err := runBudget(t)
		if err != nil {
			t.Fatalf("%d counted: %v", tc.counted, err)
		}
		warned := strings.Contains(errOut, "budget: the repository's daily cap")
		if warned != tc.want {
			t.Fatalf("counted %d: warned = %v, want %v:\n%s", tc.counted, warned, tc.want, errOut)
		}
		if !launchedAny(f) {
			t.Fatalf("counted %d: the warning must not stop the launch", tc.counted)
		}
	}
	// The project's own cap warns beside the repository's.
	f := newLaunchBudget(t, "enforce")
	f.db.Set(budget.PathSpendGlobal(today()), map[string]any{"counted": 82 * usd1})
	_, errOut, err := runBudget(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "budget: the project's daily cap") || !strings.Contains(errOut, "$82.00 of $100.00") {
		t.Fatalf("the project's warning is missing:\n%s", errOut)
	}
}

// TestLaunchNotesAZeroCapInObserve: under enforce a zero daily cap refuses the
// launch, and the refusal is what speaks; under observe the launch happens,
// and there it carries the same 100% note `fugaro budget show` prints and
// watch's bar draws for a zero cap — the three surfaces agree that zero is a
// cap, not an unset one.
func TestLaunchNotesAZeroCapInObserve(t *testing.T) {
	f := newLaunchBudget(t, "observe")
	f.db.Set("config/mode", "observe")
	f.db.Set(budget.PathCapsRepo(appSlug), map[string]any{"repo": "acme/app", "dailyMicros": 0})
	_, errOut, err := runBudget(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "budget: the repository's daily cap: $0.00 of $0.00 counted (100.0%)") {
		t.Fatalf("a zero cap drew no note:\n%s", errOut)
	}
	if !launchedAny(f) {
		t.Fatal("observe must still launch")
	}
}

// TestProxiedRepoPolicyInput: update --repo hands infra.Repo the node it read,
// an empty node when it read that the project published none, and nil when it
// read nothing — a failed read, or a config with no database address, where
// projectPolicyRead also answers not-found. Only the empty node judges the
// operator's project_secrets entry, so the no-address case must stay nil.
func TestProxiedRepoPolicyInput(t *testing.T) {
	withDB := &localcfg.Config{Budget: &localcfg.Budget{RTDBURL: "http://127.0.0.1:1"}}
	node := &projectpolicy.Policy{BitbucketToken: &projectpolicy.BitbucketToken{Proxy: true}}
	if got := repoPolicyInput(withDB, node, true, nil); got != node {
		t.Errorf("a node read = %v, want the node", got)
	}
	if got := repoPolicyInput(withDB, nil, false, nil); got == nil || got.BitbucketToken != nil {
		t.Errorf("no node published = %v, want an empty node", got)
	}
	if got := repoPolicyInput(withDB, nil, false, errors.New("unreachable")); got != nil {
		t.Errorf("a failed read = %v, want nil", got)
	}
	for name, lc := range map[string]*localcfg.Config{
		"no budget block":     {},
		"no database address": {Budget: &localcfg.Budget{}},
	} {
		if got := repoPolicyInput(lc, nil, false, nil); got != nil {
			t.Errorf("%s = %v, want nil: no node was read", name, got)
		}
	}
}

// proxiedRepo is the Bitbucket repository the launches below are for, and
// proxiedServiceURL the installation's credentials service as the fixture's
// local config names it. Nothing is called at the address: what these tests
// are about is decided from the two documents a launcher reads (the local
// config's block and the published node), not from the service.
const proxiedRepo = "workspace-a/repo-a"
const proxiedServiceURL = "https://fugaro-credentials-abc-uc.a.run.app"

// proxiedBlock is the credentials_service block that opts an installation in
// (credentialsServiceLaunchEnv is what puts its address on a repository's
// job), and proxiedPolicy the published node that admits proxiedRepo with
// proxy: true — the ONE source of that half (G15), and the pair that makes a
// run of the repository proxied.
const proxiedBlock = "credentials_service: { url: " + proxiedServiceURL + " }\n"
const proxiedPolicy = `{"version":9,"allow_repos":["bitbucket/workspace-a/repo-a"],"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/repo-a"],"proxy":true}}`
const notProxiedPolicy = `{"version":9,"allow_repos":["bitbucket/workspace-a/repo-a"],"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/repo-a"],"proxy":false}}`

// proxiedPolicyOtherRepo is a node that brokers Bitbucket access (proxy: true)
// but names another repository in its bitbucket_token block: the launch's own
// allow-list admits proxiedRepo, so nothing else refuses it, and what the two
// halves of proxiedness disagree about is only whether THIS repository's runs
// are brokered (G15's AdmitRepo, proxiedRepo's last check).
const proxiedPolicyOtherRepo = `{"version":9,"allow_repos":["bitbucket/workspace-a/repo-a"],"bitbucket_token":{"allow_repos":["bitbucket/workspace-b/repo-b"],"proxy":true}}`

// addProxiedRepo enrolls proxiedRepo in a launch fixture: the local config
// entry (inside the repos block the fixture writes, which is why the file is
// rewritten rather than appended to), the credentials_service block `block` --
// "" is an installation that carries no service, the other half of
// proxiedness -- the deployed job and the build record of its job image, whose
// base image is `base`. switchOn is the repository's own half of the service's
// decision, the record `fugaro credentials enable` leaves in this entry: off,
// the launch hands the job no service address however the installation and the
// published node are set up, and the run it starts holds the repository's
// ordinary token (G9).
func addProxiedRepo(t *testing.T, f *launchBudgetFixture, base, block string, switchOn bool) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	anchor := "  acme/app: { provider: github, base_branch: main, workflows: [web] }\n"
	if !strings.Contains(string(data), anchor) {
		t.Fatalf("the fixture's config no longer enrolls its own repository as this helper expects (%q is missing): the entry below would land outside the repos block", anchor)
	}
	entry := "  " + proxiedRepo + ": { provider: bitbucket, workflows: [app]"
	if switchOn {
		entry += ""
	}
	updated := strings.Replace(string(data), anchor, anchor+entry+" }\n", 1)
	updated = strings.Replace(updated, "credentials_service:\n  url: "+credentialsServiceURL+"\n", "", 1)
	updated += block
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	slug := mustSlug("bitbucket", proxiedRepo)
	f.run.AddJob(gcp.JobName(slug, "app"), "4", "8Gi")
	writeBuildRecord(t, f.cloudFixture, slug, "app", base)
}

// proxiedLaunchSpec is the task these tests launch: the Bitbucket repository,
// on the workflow its local config entry names.
func proxiedLaunchSpec() (string, *task.Spec) {
	return mustSlug("bitbucket", proxiedRepo), &task.Spec{Version: 1, RunID: budgetRun, Repo: proxiedRepo, Ref: "main", Workflow: "app", Task: "Add a feature"}
}

// TestLaunchRefusesProxiedRunOnOldImage is G14's first half: a run of a
// proxied repository is not launched onto a job image whose runner predates
// the proxy. The job such a run starts holds no Bitbucket token (G1 — the
// flip takes the mount off it), so a runner that knows no forwarder has no
// credential to reach Bitbucket with and dies at bootstrap with a repository
// it cannot even clone. The judge is the one every *Since gate uses, against
// the release whose runner carries the proxy (proxySince, which is the release
// after the one the work was first slotted for and not the plan's spent 0.15.0
// number).
//
// The gate is called directly rather than through `fugaro run`, the way the
// Batch half below is and for a reason of the same kind: the pair of node and
// image a row's refusal needs — an image older than proxySince, and a node
// this reader reads — is one no launch has. policyImageGate (run_allowlist.go)
// judges every readable node's version against the release its image carries,
// and the oldest version this reader reads is version 5, whose release is
// 0.23.0: a launch on an image older than proxySince is refused there first,
// with its own sentence. The lockstep this test exists for is unchanged, and
// it is asserted here where it lives.
//
// The cases beside it are what makes the refusal proxiedness' and not the
// image's: a repository the published node does not proxy is admitted on the
// very same image (G9), and a proxied repository on an image at proxySince or
// later is admitted too. The rows between them take each half of proxiedness
// away on its own — a node that brokers Bitbucket access but does not admit
// this repository, an installation that carries no service, and a repository
// whose own switch is off — because a launch that is not proxied is judged by
// every gate it always was and refused by none of them (G9): a regression
// there would refuse every ordinary Bitbucket launch on every image older than
// proxySince, which today is every image installed. The switch's row is the
// one the published node alone cannot see: the node brokers this repository
// and the installation carries the service, but the launch writes no
// FUGARO_CREDENTIALS_SERVICE_URL onto a job whose repository has not been
// enabled for it, so the run holds the repository's ordinary token and the
// refusal's claim that it holds none would be false.
func TestLaunchRefusesProxiedRunOnOldImage(t *testing.T) {
	const old = "ghcr.io/dimipaun/fugaro-base:0.20.3"
	for _, tc := range []struct {
		name     string
		policy   string
		block    string
		base     string
		switchOn bool
		refused  bool
	}{
		{"the node proxies the repository", proxiedPolicy, proxiedBlock, old, true, true},
		{"the node does not proxy it", notProxiedPolicy, proxiedBlock, old, true, false},
		{"the node proxies another repository, not this one", proxiedPolicyOtherRepo, proxiedBlock, old, true, false},
		{"the job image is at the proxy's release", proxiedPolicy, proxiedBlock, "ghcr.io/dimipaun/fugaro-base:" + proxySince, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			strictServedGates(t)
			addProxiedRepo(t, f, tc.base, tc.block, tc.switchOn)
			publishPolicy(t, f, tc.policy)
			_, _, err := execute(t, "run", "--repo", proxiedRepo, "--run-id", budgetRun, "Add a feature")
			slug := mustSlug("bitbucket", proxiedRepo)
			switch {
			case tc.refused && err == nil:
				t.Fatal("a proxied repository's run was launched onto a job image whose runner predates the proxy: it would start with no credential and no forwarder to reach Bitbucket with (G1, G14)")
			case tc.refused && err != nil:
				for _, want := range []string{proxySince, "Bitbucket proxy", "proxy: true", "credentials service"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				if launchedAny(f) {
					t.Error("the refused launch started an execution")
				}
				if storedTaskFor(t, f.cloudFixture, slug) {
					t.Error("the refused launch stored a task")
				}
			case !tc.refused && err != nil && imageGateOnly(err, tc.base):
				// Every node this reader reads is version 5 or later, whose release
				// (0.23.0) carries the proxy, so an image older than that is
				// refused by policyImageGate before any proxy question. What these
				// rows hold is that the refusal is that gate's and not the proxy's.
				return
			case !tc.refused && err != nil:
				t.Fatalf("a launch that is not proxied (or is on a current image) was refused: %v", err)
			}
		})
	}
}

// TestLaunchRefusesProxiedRunOnBatch is G14's second half: a proxied
// repository's run is never launched on cloud-batch. A Batch task runs as the
// installation's VM account, which is not an account the credentials service
// admits as a repository's job, and Batch takes its secrets from the
// installation's own config rather than from the job — so a run there could
// not reach the service at all, while its job no longer mounts the token.
//
// The gate reads the backend out of the job's environment, which a launch
// carries rather than a test's config, so it is called with the env a
// launcher's own would carry (backendNamed, as checkArtifactLaunch's tests
// do). What refuses is proxiedness and the backend together: the same gate
// admits the same launch on the Cloud Run backend, and a repository the node
// does not proxy is not refused on either.
func TestLaunchRefusesProxiedRunOnBatch(t *testing.T) {
	const current = "ghcr.io/dimipaun/fugaro-base:" + proxySince
	for _, tc := range []struct {
		name    string
		policy  string
		backend backend.Codec
		refused bool
	}{
		{"a proxied repository on Batch", proxiedPolicy, backend.BatchCodec(), true},
		{"a proxied repository on Cloud Run", proxiedPolicy, backend.CloudRunCodec(), false},
		{"a repository the node does not proxy, on Batch", notProxiedPolicy, backend.BatchCodec(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			strictServedGates(t)
			addProxiedRepo(t, f, current, proxiedBlock, true)
			publishPolicy(t, f, tc.policy)
			slug, spec := proxiedLaunchSpec()
			// fileEnv, not memEnv: the build record the image gate reads is
			// written into the fixture's file bucket, which is where
			// recordReadURL sends a launch whose bucket_url is off GCS.
			env := fileEnv(t, f.cloudFixture)
			env.be = backendNamed{codec: tc.backend}
			err := env.proxyGate(context.Background(), slug, spec, "", false, io.Discard)
			switch {
			case tc.refused && err == nil:
				t.Fatal("a proxied repository's run was admitted on cloud-batch: it would start with no token on its job and no account the credentials service admits (G14)")
			case tc.refused:
				for _, want := range []string{"cloud-batch", "credentials service", proxiedRepo} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
			case err != nil:
				t.Fatalf("a launch that is not proxied (or is not on Batch) was refused: %v", err)
			}
		})
	}
}

// TestLaunchRefusesASwitchedAPIKeyRunOnAnOldImage is B2.7's own gate (D2072,
// G17): a repository the flip has taken the model mounts off is not launched
// onto a job image whose runner predates the service half of the switch. The
// job such a run starts carries neither ANTHROPIC_API_KEY nor
// CLAUDE_CODE_OAUTH_TOKEN (B2.7's flip, internal/infra's dropModelMounts), so
// a runner that cannot call the credentials service for them holds no
// credential at all: it dies at its first model call with nothing to fall back
// to (D143).
//
// The judge is the one every *Since gate uses, against the release whose
// runner carries the service half (serviceAuthSince — B2.2's gatewayUpstream
// and ServiceSwitchedAuth, which is the release BEFORE the flip's own), and
// the rows are the switch's conditions taken one at a time: both auths the
// list carries are refused on the image below it, and a repository whose
// record says its root was never applied with the service on and an
// installation that carries no service are admitted — a launch the service
// does not serve keeps every mount and is judged by every gate it always was
// (G9, G17).
//
// The row that carries a published node whose budget mode is off — the mode
// that left a cascade run without a gateway — is the one that stops at the
// node's own reader rather than here: the mode is no condition of the switch
// any more (AB15), but off is not a mode this release has (D3009), so the
// node's reader refuses it with the one text every door refuses the word with
// (D3022, AB2). It therefore runs on the current release, where no *Since gate
// stands in the way, and the fix it names is the update's rewrite of the node
// (AB8b, F26).
//
// The admitted rows end at policyImageGate rather than at the launch, the way
// TestLaunchRefusesProxiedRunOnOldImage's do and for the same reason: every
// node this reader reads is policy version 5 or later, whose release is newer
// than the image those rows run on, so the launch is refused by that gate
// afterwards. What they hold is that the refusal is not this gate's (this
// gate's sentence is the only one that names serviceAuthSince) — and the row
// on the current release, which reaches the backend, holds the other end: the
// same repository, on an image this gate is old for, is launched.
func TestLaunchRefusesASwitchedAPIKeyRunOnAnOldImage(t *testing.T) {
	const old = "ghcr.io/dimipaun/fugaro-base:0.24.0"
	const atFlip = "ghcr.io/dimipaun/fugaro-base:" + serviceAuthSince
	for _, tc := range []struct {
		name    string
		yaml    string
		auth    string
		base    string
		block   string
		mode    string
		ready   bool
		refused bool
	}{
		{"a switched api-key repository on an image below the flip", apiKeyLaunchYAML, config.AuthAPIKey, old, proxiedBlock, "enforce", true, true},
		{"a switched oauth repository on an image below the flip", oauthLaunchYAML, config.AuthOAuth, old, proxiedBlock, "enforce", true, true},
		{"the published node still says the removed budget mode", apiKeyLaunchYAML, "", releasePolicy, proxiedBlock, "off", true, false},
		{"the job image is at the flip's release", apiKeyLaunchYAML, "", atFlip, proxiedBlock, "enforce", true, false},
		{"the job image is the current release", apiKeyLaunchYAML, "", releasePolicy, proxiedBlock, "enforce", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			strictServedGates(t)
			if tc.block != "" {
				f.appendConfig(t, tc.block)
			}
			publishPolicy(t, f, cascadePolicyWithMode(tc.mode))
			projectJobCheckoutYAML(t, tc.yaml)
			writeBuildRecord(t, f.cloudFixture, appSlug, "web", tc.base)
			_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", budgetRun, "Add a feature")
			switch {
			case tc.refused && err == nil:
				t.Fatal("a repository whose model mounts the flip has taken off was launched onto a job image whose runner cannot read them from the credentials service: it would halt at its first model call with no key and no account of its own (D2072, G17)")
			case tc.refused:
				for _, want := range []string{serviceAuthSince, "model credential is brokered", tc.auth, "job mounts neither the Anthropic key nor the Claude OAuth token", "fugaro update"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				if launchedAny(f) {
					t.Error("the refused launch started an execution")
				}
				if storedTaskFor(t, f.cloudFixture, appSlug) {
					t.Error("the refused launch stored a task")
				}
			case policy.Mode(tc.mode).Removed():
				if err == nil {
					t.Fatal("a published node that still says the word that was a budget mode was launched: this release has no such mode (D3009), so the node's own reader refuses it, and what serves this repository again is the update's rewrite of the node, not a run")
				}
				for _, want := range []string{projectpolicy.PathShared(), policy.ModeOffRefusal} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				if launchedAny(f) {
					t.Error("the refused launch started an execution")
				}
				if storedTaskFor(t, f.cloudFixture, appSlug) {
					t.Error("the refused launch stored a task")
				}
			case !tc.refused && err != nil && imageGateOnly(err, tc.base):
				return
			case !tc.refused && err != nil:
				t.Fatalf("a launch this gate does not judge was refused: %v", err)
			case !launchedAny(f):
				t.Error("a launch this gate does not judge started no execution")
			}
		})
	}
}

// launchProviderRoute is the machine's own providers table with one route that
// admits the fixture's repository: the set R12's fact is a universal over, and
// what KS13's gate reads to know this repository really names a provider
// credential (mixRoutes, the local config's table with the document's claims
// over it). It claims no Claude ID of the repository's pins, so nothing about
// KS20's refusal is in play here.
const launchProviderRoute = "providers:\n  openrouter:\n    kind: anthropic-compat\n    base_url: https://openrouter.ai/api\n" +
	"    auth: bearer\n    secret: openrouter-api-key\n    models: [\"deepseek/*\"]\n" +
	"    allow_data_to: [acme/app]\n"

// markRepoProviderKeysServed writes R12's first fact on the fixture's own
// repository, the way a project owner's `fugaro update --repo` leaves it
// (KS19): the value internal/infra plans config.ProviderKeysServedEnv from, and
// the one KS13's launch gate reads. It is markRepoCredentialsServiceReady's
// shape with the fact beside the switch, and it appends, so a fixture may write
// both.
func markRepoProviderKeysServed(t *testing.T, f *cloudFixture) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const repo = "  acme/app: { provider: github, base_branch: main, workflows: [web]"
	if !strings.Contains(string(data), repo) {
		t.Fatalf("the fixture's local config no longer holds %q:\n%s", repo, data)
	}
	served := strings.Replace(string(data), repo, repo+", provider_keys_served: true", 1)
	if err := os.WriteFile(path, []byte(served), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestAnOlderImageIsRefusedAtLaunch is KS13's own gate (R5, R10, R12): a
// repository whose job holds no provider key of its own — R12's first fact, on
// the record a project owner's `fugaro update --repo` wrote (KS19) — is not
// launched onto a job image whose runner predates the credentials service as
// that key's source (providerServedSince, release A, KS5). The job such a run
// starts mounts no model credential at all (KS13's drop), so a runner that does
// not know the fact and the route behind it has nothing to make a provider call
// with and no mount of its own to fall back on: it dies at the provider, with
// the launch already paid for (R10).
//
// The judge is the one every *Since gate uses, against release A — the release
// that carries the runner half, the fact's reader in internal/runner and the
// gateway's provider route — and the rows are the gate's conditions taken one
// at a time: a repository whose record carries the fact, whose machine names a
// provider route for it and whose execution really is handed the service's
// address is refused on the image below release A, while a record carrying no
// fact (release A's own state, where every mount was still there), a repository
// the machine names no provider route for (the universal's empty case, which
// loses no mount), the repository's own switch off and an installation that
// carries no service are admitted — none of them holds a mountless job, and
// each is judged by every gate it always was (G9, G17).
//
// The admitted rows end at policyImageGate rather than at the launch, the way
// TestLaunchRefusesASwitchedAPIKeyRunOnAnOldImage's do and for the same reason:
// every node this reader reads is policy version 5 or later, whose release is
// newer than the image those rows run on (the row on release A's own image,
// which reaches the backend, holds the other end).
func TestAnOlderImageIsRefusedAtLaunch(t *testing.T) {
	const old = "ghcr.io/dimipaun/fugaro-base:0.29.5"
	const atReleaseA = "ghcr.io/dimipaun/fugaro-base:" + providerServedSince
	for _, tc := range []struct {
		name      string
		providers bool
		base      string
		block     string
		fact      bool
		ready     bool
		refused   bool
	}{
		{"a brokered provider key on an image below release A", true, old, proxiedBlock, true, true, true},
		{"the record carries no provider fact", true, old, proxiedBlock, false, true, false},
		{"the machine names no provider route for the repository", false, old, proxiedBlock, true, true, false},
		{"the job image is release A's", true, atReleaseA, proxiedBlock, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			strictServedGates(t)
			if tc.block != "" {
				f.appendConfig(t, tc.block)
			}
			if tc.providers {
				f.appendConfig(t, launchProviderRoute)
			}
			publishPolicy(t, f, cascadePolicyWithMode("enforce"))
			projectJobCheckoutYAML(t, apiKeyLaunchYAML)
			if tc.fact {
				markRepoProviderKeysServed(t, f.cloudFixture)
			}
			writeBuildRecord(t, f.cloudFixture, appSlug, "web", tc.base)
			_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", budgetRun, "Add a feature")
			switch {
			case tc.refused && err == nil:
				t.Fatal("a repository whose record says its provider keys are served was launched onto a job image whose runner cannot take a provider key from the credentials service: the job mounts none, so the run would die at its first provider call with no key of its own (KS13, R10, R12)")
			case tc.refused:
				for _, want := range []string{providerServedSince, "provider keys are brokered", "job mounts no provider credential", "fugaro update"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				if launchedAny(f) {
					t.Error("the refused launch started an execution")
				}
				if storedTaskFor(t, f.cloudFixture, appSlug) {
					t.Error("the refused launch stored a task")
				}
			case !tc.refused && err != nil && imageGateOnly(err, tc.base):
				return
			case !tc.refused && err != nil:
				t.Fatalf("a launch this gate does not judge was refused: %v", err)
			case !launchedAny(f):
				t.Error("a launch this gate does not judge started no execution")
			}
		})
	}
}

// tableOtherRepoYAML routes a repository's models to a source that admits
// another repository alone: the table is published and this repository is on
// the release-1 bridge (ChainServes false), which is the state X1's gate leaves
// alone — its job keeps every mount, and an older image of it runs as its file
// says (R25).
const tableOtherRepoYAML = `model_routing:
    - match: claude-*
      chain:
        - kind: anthropic
          admit:
            - other/repo
`

// tableLaunchYAML is the repository file X1's gate is judged for: `agent.auth:
// vertex`, the one auth the credentials service's bridge does not serve
// (infra.CredentialsServiceServes admits cascade, api-key and oauth), so a
// refusal on this path is the table's own gate's and never serviceAuthGate's
// bridge arm. It is oauthLaunchYAML's shape with the one word the auth differs
// in, which is what the two files it is compared with carry too.
const tableLaunchYAML = `version: 1
project: aurora
git: { provider: github }
agent:
  auth: vertex
workflows:
  web: { commands: { build: sh build.sh, test: sh test.sh } }
`

// TestAnOlderImageIsRefused is X1's own gate (release 2): a repository the
// project's routing table serves is not launched onto a job image whose runner
// predates the table (tableServedSince, release 1). From release 1's flips on
// the job of such a repository mounts no model credential of its own at all —
// what its mounts are derived from is the table and not its `agent.auth`
// (infra.CredentialsServiceServesChains, the switch dropModelMounts reads) — so
// a runner that knows neither the table nor the service that serves its chain
// makes every call on a key and a token that are not there, with the launch
// already paid for.
//
// The judge is the one every *Since gate uses, against release 1 — the release
// whose runner carries the table and the flips that take the mounts away — and
// the rows are the gate's condition taken apart: a repository a source of the
// table admits is refused on the image below it, while a published table that
// admits another repository alone (the release-1 bridge, where every mount
// stays) and a project that publishes no table at all are admitted — neither
// holds a mountless job, and each is judged by every gate it always was (R25) —
// and the row on release 1's own image holds the other end.
//
// The admitted rows end at policyImageGate rather than at the launch, the way
// TestAnOlderImageIsRefusedAtLaunch's do and for the same reason: every node
// this reader reads is policy version 5 or later, whose release is newer than
// the image those rows run on.
func TestAnOlderImageIsRefused(t *testing.T) {
	const old = "ghcr.io/dimipaun/fugaro-base:0.31.7"
	const atRelease1 = "ghcr.io/dimipaun/fugaro-base:" + tableServedSince
	for _, tc := range []struct {
		name    string
		table   string
		base    string
		refused bool
	}{
		{"a table-served repository on an image below release 1", chainTableYAML, old, true},
		{"the table admits another repository alone", tableOtherRepoYAML, old, false},
		{"the project publishes no table", "", old, false},
		{"the job image is release 1's", chainTableYAML, atRelease1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			strictServedGates(t)
			f.appendConfig(t, proxiedBlock)
			if tc.table != "" {
				f.appendConfig(t, tc.table)
			}
			publishPolicy(t, f, cascadePolicyWithMode("enforce"))
			projectJobCheckoutYAML(t, tableLaunchYAML)
			writeBuildRecord(t, f.cloudFixture, appSlug, "web", tc.base)
			_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", budgetRun, "Add a feature")
			switch {
			case tc.refused && err == nil:
				t.Fatal("a repository whose project's routing table serves it was launched onto a job image whose runner predates the table: its job mounts no model credential of its own, so the run would die at its first model call with no key and no account to fall back on (X1, R25)")
			case tc.refused:
				for _, want := range []string{tableServedSince, "routing table serves", "job mounts no model credential", "fugaro update"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				if launchedAny(f) {
					t.Error("the refused launch started an execution")
				}
				if storedTaskFor(t, f.cloudFixture, appSlug) {
					t.Error("the refused launch stored a task")
				}
			case !tc.refused && err != nil && imageGateOnly(err, tc.base):
				return
			case !tc.refused && err != nil:
				t.Fatalf("a launch this gate does not judge was refused: %v", err)
			case !launchedAny(f):
				t.Error("a launch this gate does not judge started no execution")
			}
		})
	}
}

// TestTableServedGateLeavesAReviewLaunchAlone: a review launch is not judged by
// X1's gate, because the table takes no mount away from one. A review run does
// not run on the repository's own job at all: it runs on the review-only
// variant, whose container mounts nothing and is told the service's address by
// its own deployment (O1, internal/infra's reviewVariant) — the same shape the
// vault gate leaves alone. Its own model path is still the service's (CSR13),
// judged by serviceAuthGate's other arm (serviceAuthSince), so exempting this
// arm refuses nothing a review run is served by. So the same fixture that is
// refused as an ordinary launch is admitted as a review one, and the mode is
// the only difference between the two calls.
func TestTableServedGateLeavesAReviewLaunchAlone(t *testing.T) {
	const old = "ghcr.io/dimipaun/fugaro-base:0.31.7"
	f := newLaunchBudget(t, "enforce")
	strictServedGates(t)
	f.appendConfig(t, proxiedBlock)
	f.appendConfig(t, chainTableYAML)
	publishPolicy(t, f, cascadePolicyWithMode("enforce"))
	projectJobCheckoutYAML(t, tableLaunchYAML)
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", old)
	env := fileEnv(t, f.cloudFixture)
	slug, spec := appSlug, &task.Spec{Version: 1, RunID: budgetRun, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
	if err := env.tableServedGate(context.Background(), slug, spec, "", false, io.Discard); err == nil {
		t.Fatal("the ordinary launch of a table-served repository was admitted on an image below release 1: its job mounts no model credential of its own, so the image has to know the table — and the review half below only means anything because this half refuses first")
	}
	spec.Mode = recipe.ModeReview
	if err := env.tableServedGate(context.Background(), slug, spec, "", false, io.Discard); err != nil {
		t.Errorf("a review launch of the same repository was refused by the table's gate: a review run mounts no model credential of its own and its job carries no table, so the table takes nothing away from it (O1): %v", err)
	}
}

// TestOAuthServiceGateRefusesAnUnservedOAuthLaunch is X1's launcher half: this
// release's runner builds every job's agent as the cascade's (agentenv's
// chainServed), so a job's agent holds no subscription token of its own. An
// `oauth` repository the credentials service does not serve has no gateway to
// reach the service through, so the run would stop at its first stage with
// nothing to call with; the launch is refused — before the claim and the task —
// with the update that deploys the service, rather than started and paid for.
//
// Its two ends are the servable repository, whose job is handed the service's
// address (credentialsServiceLaunchEnv) and is admitted, and the review launch,
// which is not judged at all: a review run's variant carries the address from
// its own deployment (O1) — the same exemption the table's gate gives it.
func TestOAuthServiceGateRefusesAnUnservedOAuthLaunch(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
	f := newLaunchBudget(t, "enforce")
	strictServedGates(t)
	projectJobCheckoutYAML(t, oauthLaunchYAML)
	spec := &task.Spec{Version: 1, RunID: budgetRun, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
	if err := fileEnv(t, f.cloudFixture).oauthServiceGate(context.Background(), spec); err != nil {
		t.Fatalf("an oauth repository this installation's service serves was refused: %v", err)
	}
	f.noCredentialsService(t)
	env := fileEnv(t, f.cloudFixture)
	err := env.oauthServiceGate(context.Background(), spec)
	if err == nil {
		t.Fatal("an oauth launch with no credentials service was admitted: this release's runner hands a job's agent no subscription token of its own (X1), so the run would stop at its first stage with nothing to call with")
	}
	for _, want := range []string{"oauth", "credentials service", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	spec.Mode = recipe.ModeReview
	if err := env.oauthServiceGate(context.Background(), spec); err != nil {
		t.Errorf("a review launch of an oauth repository was refused by the oauth gate: a review run's variant carries the service's address from its own deployment (O1): %v", err)
	}
}

// vaultLaunchYAML is oauthLaunchYAML's shape with the one thing B3.8's gate
// reads and no other launch test declares: a workflow whose own `secrets:`
// names a value. The declaration is the whole of the worked half — the gate
// refuses the launch where the WORKFLOW declares a secret, and leaves every
// repository whose workflow declares none alone — and what the flip really
// takes off such a repository's job is Go's dropVaultMounts, pinned by
// internal/infra's TestFilledVaultListDropsWorkflowMountsAndAccessors.
const vaultLaunchYAML = `version: 1
project: aurora
git: { provider: github }
agent:
  auth: api-key
workflows:
  web:
    commands: { build: sh build.sh, test: sh test.sh }
    secrets: [{ name: sandbox-probe, env: SANDBOX_PROBE }]
`

// noRetiredAuth is one of the launch fixtures above with the retired agent.auth
// key taken out: release 2 refuses a file that still writes it at a
// default-branch launch (X2), so a test whose subject is a later gate drops the
// key first.
func noRetiredAuth(yaml string) string {
	return strings.Replace(yaml, "agent:\n  auth: api-key\n", "", 1)
}

// TestLaunchRefusesAVaultRunOnAnOldImage is B3.8's own gate (G17): a
// repository whose workflow secrets the flip has taken the mounts of is not
// launched onto a job image whose runner predates the fetch. The job such a run
// starts mounts none of the workflow's own `secrets:` (Go's dropVaultMounts),
// so a runner that does not know to ask the credentials service for them has no
// value for a declared variable at all: it stops at bootstrap, before any
// model call and with the launch already paid for (D143).
//
// The judge is the one every *Since gate uses, against the release whose runner
// carries the fetch (vaultSince — B3.4's fetchWorkflowSecrets, which is the
// release BEFORE the flip's own), and the rows are the gate's conditions taken
// one at a time: a switched repository declaring a secret is refused on the
// image below that release, and a repository whose record says its root was
// never applied with the service on, an installation that carries no service
// and a workflow declaring no secret are admitted — none of them loses a mount
// to the flip, and each is judged by every gate it always was (G9, G17).
//
// The row that carries a published node whose budget mode is off is the one
// that stops at the node's own reader rather than here: the mode is no
// condition of the switch any more (AB15), but off is not a mode this release
// has (D3009), so the launch is refused with the one text every door refuses
// the word with (D3022, AB2), and the fix is the update's rewrite of the node
// (AB8b, F26).
//
// The admitted rows end at policyImageGate rather than at the launch, the way
// TestLaunchRefusesASwitchedAPIKeyRunOnAnOldImage's do and for the same reason:
// every node this reader reads is policy version 5 or later, whose release is
// newer than the image the refused rows run on, so a launch on that image is
// refused by that gate afterwards. What they hold is that the refusal is not
// this gate's (this gate's sentence is the only one that names vaultSince) —
// and the row on the current release, which reaches the backend, holds the
// other end: the same repository, on an image this gate is old for, is
// launched.
//
// Every row that admits an image is on this release's own base (vaultNameSince,
// the release this flip ships in), because the fetch's own release is no longer
// enough for this repository: the by-name half of the gate refuses a 0.26.0
// image too (IS6, TestLaunchRefusesImageBelowNameFetch), and a row left at
// releasePolicy would be reading that sentence rather than the one it is
// about.
func TestLaunchRefusesAVaultRunOnAnOldImage(t *testing.T) {
	const old = "ghcr.io/dimipaun/fugaro-base:0.25.0"
	const atName = "ghcr.io/dimipaun/fugaro-base:" + vaultNameSince
	vault, apiKey := noRetiredAuth(vaultLaunchYAML), noRetiredAuth(apiKeyLaunchYAML)
	for _, tc := range []struct {
		name    string
		yaml    string
		base    string
		block   string
		mode    string
		ready   bool
		refused bool
	}{
		{"a switched repository whose workflow declares a secret, on an image below the fetch", vault, old, proxiedBlock, "enforce", true, true},
		{"the workflow declares no secret", apiKey, old, proxiedBlock, "enforce", true, false},
		{"the published node still says the removed budget mode", vault, atName, proxiedBlock, "off", true, false},
		{"the job image is the current release", vault, atName, proxiedBlock, "enforce", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			strictServedGates(t)
			if tc.block != "" {
				f.appendConfig(t, tc.block)
			}
			publishPolicy(t, f, cascadePolicyWithMode(tc.mode))
			projectJobCheckoutYAML(t, tc.yaml)
			writeBuildRecord(t, f.cloudFixture, appSlug, "web", tc.base)
			_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", budgetRun, "Add a feature")
			switch {
			case tc.refused && err == nil:
				t.Fatal("a repository whose workflow secrets the flip has taken the mounts off was launched onto a job image whose runner cannot fetch them from the credentials service: the run would stop at bootstrap over a declared secret it has no value for (G17)")
			case tc.refused:
				for _, want := range []string{vaultSince, "workflow secrets are brokered", "job mounts none of the workflow's own secrets", "fugaro update"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				if launchedAny(f) {
					t.Error("the refused launch started an execution")
				}
				if storedTaskFor(t, f.cloudFixture, appSlug) {
					t.Error("the refused launch stored a task")
				}
			case policy.Mode(tc.mode).Removed():
				if err == nil {
					t.Fatal("a published node that still says the word that was a budget mode was launched: this release has no such mode (D3009), so the node's own reader refuses it, and what serves this repository again is the update's rewrite of the node, not a run")
				}
				for _, want := range []string{projectpolicy.PathShared(), policy.ModeOffRefusal} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				if launchedAny(f) {
					t.Error("the refused launch started an execution")
				}
				if storedTaskFor(t, f.cloudFixture, appSlug) {
					t.Error("the refused launch stored a task")
				}
			case !tc.refused && err != nil && imageGateOnly(err, tc.base):
				return
			case !tc.refused && err != nil:
				t.Fatalf("a launch this gate does not judge was refused: %v", err)
			case !launchedAny(f):
				t.Error("a launch this gate does not judge started no execution")
			}
		})
	}
}

// TestVaultGateLeavesAReviewLaunchAlone: a review launch is not judged by
// B3.8's gate, because the flip takes no mount away from one. A review run does
// not run on the repository's own job at all: it runs on the review-only
// variant, whose container mounts nothing and is told the service's address by
// its own deployment (O1, internal/infra's reviewVariant) — the plan's words
// for this task are "review runs unchanged". So the same fixture that is
// refused as an ordinary launch is admitted as a review one, and the mode is
// the only difference between the two calls.
func TestVaultGateLeavesAReviewLaunchAlone(t *testing.T) {
	const old = "ghcr.io/dimipaun/fugaro-base:0.25.0"
	f := newLaunchBudget(t, "enforce")
	strictServedGates(t)
	f.appendConfig(t, proxiedBlock)
	publishPolicy(t, f, cascadePolicyWithMode("enforce"))
	projectJobCheckoutYAML(t, noRetiredAuth(vaultLaunchYAML))
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", old)
	env := fileEnv(t, f.cloudFixture)
	slug, spec := appSlug, &task.Spec{Version: 1, RunID: budgetRun, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
	if err := env.vaultGate(context.Background(), slug, spec, "", false, io.Discard); err == nil {
		t.Fatal("the ordinary launch of a switched repository declaring a secret was admitted on an image below the fetch: the flip is filled (config.VaultFetchedSecretClasses carries workflow) and the run's job mounts none of the workflow's own secrets, so the image has to know the fetch — and the review half below only means anything because this half refuses first")
	}
	spec.Mode = recipe.ModeReview
	if err := env.vaultGate(context.Background(), slug, spec, "", false, io.Discard); err != nil {
		t.Errorf("a review launch of the same repository was refused by the vault gate: a review run holds no workflow secret of its own and mounts none, so the flip takes nothing away from it (O1): %v", err)
	}
}

// TestVaultSinceHasAReleaseBullet: vaultSince names 0.26.0, the release that
// carries the runner half — B3.4's fetchWorkflowSecrets and the route B3.2
// answers it on — and NOT the release the flip itself ships in, which is the
// pair D2072 splits across two releases as serviceAuthSince's does. The number
// is one release off from the obvious answer, so docs/release.md's
// Before-you-tag list is what holds it to the release actually cut and stops it
// sliding onto the flip's own release, which would refuse a 0.26.0 image whose
// runner fetches correctly. Nothing in the code ties the number the gate
// refuses on to the release whose runner reads the service.
//
// The pinned phrases are that account: the runner half by name, the release the
// flip ships in, and the "refuses too late" failure a value below 0.26.0 buys.
func TestVaultSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `vaultSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no vaultSince bullet: the checklist is where a release verifies the constant, and this constant is one release off from the flip it is for")
	}
	if !strings.Contains(bullet, "currently `\""+vaultSince+"\"`") {
		t.Errorf("docs/release.md's vaultSince bullet does not carry the constant's release (%q)", vaultSince)
	}
	for _, want := range []string{"fetchWorkflowSecrets", "not the release the flip ships in", "0.26.0 image is the oldest one that can carry both halves", "refuses too late"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's vaultSince bullet does not say %q", want)
		}
	}
}

// TestProxySinceHasAReleaseBullet: proxySince names 0.22.0, the release that
// carries the runner half, so docs/release.md's Before-you-tag list is what
// holds the constant to the release actually cut — the job every other *Since
// constant's bullet does, and the only thing that would catch the plan's spent
// 0.15.0 number coming back. Nothing else ties the number the gate refuses on
// to the release whose runner serves Bitbucket through the forwarder.
//
// The pinned phrases are the bullet's account of why the number is not 0.21.0:
// that release was tagged without the runner half, and the flip in
// internal/infra has no image-version condition of its own, so a bullet that
// lost the fact and kept only "not tagged yet" would pin a sentence that reads
// as true of any future release and would let the value slide back onto the one
// image this gate has to refuse.
func TestProxySinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `proxySince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no proxySince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+proxySince+"\"`") {
		t.Errorf("docs/release.md's proxySince bullet does not carry the constant's release (%q)", proxySince)
	}
	for _, want := range []string{"bitbucket_token", "proxy: true", "0.21.0 was tagged", "without the runner half"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's proxySince bullet does not say %q", want)
		}
	}
}

// TestServiceAuthSinceHasAReleaseBullet: serviceAuthSince names 0.25.0, the
// release that carries the runner half — B2.2's gatewayUpstream and
// ServiceSwitchedAuth — and NOT the release the flip itself ships in
// (0.26.0, B2.7), which is the pair D2072 splits across two releases. The
// number is one release off from the obvious answer, so docs/release.md's
// Before-you-tag list is the only thing that holds it to the release actually
// cut and stops it sliding onto the flip's own release, which would refuse a
// 0.25.0 image whose runner serves such a run correctly. Nothing in the code
// ties the number the gate refuses on to the release whose runner reads the
// service.
//
// The pinned phrases are that account: the runner half by name, the release
// the flip ships in, and the "refuses too late" failure a value below 0.25.0
// buys.
func TestServiceAuthSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `serviceAuthSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no serviceAuthSince bullet: the checklist is where a release verifies the constant, and this constant is one release off from the flip it is for")
	}
	if !strings.Contains(bullet, "currently `\""+serviceAuthSince+"\"`") {
		t.Errorf("docs/release.md's serviceAuthSince bullet does not carry the constant's release (%q)", serviceAuthSince)
	}
	for _, want := range []string{"gatewayUpstream", "ServiceSwitchedAuth", "not the release the flip ships in", "0.25.0 image is the oldest one that can carry both halves", "refuses too late"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's serviceAuthSince bullet does not say %q", want)
		}
	}
}

// imageGateOnly reports whether err is policyImageGate's refusal of a node
// the image at base is older than, with none of the proxy refusal's words.
// The node's own release is what the image has to reach
// (projectpolicy.VersionSince), so a row whose fixture names an image older
// than it reads the image gate's refusal whatever else that row is about.
func imageGateOnly(err error, base string) bool {
	tag := base[strings.LastIndex(base, ":")+1:]
	if strings.Contains(err.Error(), identityKnows) {
		return newer(identitySince, tag)
	}
	if !strings.Contains(err.Error(), "needs a job image whose runner knows policy version") {
		return false
	}
	if strings.Contains(err.Error(), "Bitbucket proxy") {
		return false
	}
	return newer(nodeRelease, tag)
}

// TestOlderCLIIsToldToUpgrade is LM21's own guarantee (D3124): the release an
// identity-issuing installation publishes moves the policy version, and a CLI
// of the release behind — one that understands the version before this
// release's — refuses the node with the sentence the launch gate words
// (policySkewRefusal, which launchPolicyGates refuses a launch with before the
// execution is created), naming the release it has to reach. That is the whole
// of what the bump buys: the older CLI signs a run's identity with the very
// grant this release takes away, so the launch must stop at the read of the
// policy rather than at a signer that no longer exists.
//
// The binary behind is built here rather than launched, because a test cannot
// install another release's CLI: the two versions in the error are the whole of
// what tells the readers apart (VersionError's Found and Understood), and the
// gate's answer is a function of them and of the table. What the release that
// introduced the version is named from is projectpolicy.VersionSince, so a bump
// that forgot its row fails here as it fails TestVersionSinceCoversEveryVersion
// — the message would name no release at all.
func TestOlderCLIIsToldToUpgrade(t *testing.T) {
	rel, ok := projectpolicy.VersionRelease(projectpolicy.Version)
	if !ok {
		t.Fatalf("projectpolicy.VersionSince has no row for Version %d: a node ahead of an older CLI is answered with the release that introduced it, and a bump without its row tells the operator to upgrade to a release they already run", projectpolicy.Version)
	}
	ve := &projectpolicy.VersionError{Found: projectpolicy.Version, Understood: projectpolicy.Version - 1}
	msg := policySkewRefusal(ve).Error()
	for _, want := range []string{
		fmt.Sprintf(projectpolicy.Skew, ve.Found, ve.Understood),
		"upgrade Fugaro",
		"brew upgrade dimipaun/tap/fugaro",
		"fugaro update",
		fmt.Sprintf("policy version %d arrived in fugaro %s", ve.Found, rel),
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("policySkewRefusal of a version-%d node over a version-%d binary does not say %q: %s", ve.Found, ve.Understood, want, msg)
		}
	}
	// And not the remedies of the other states: the node is ahead of the
	// reader, so nothing here deletes it or rewrites it in place, and the image
	// is not what is behind.
	for _, bad := range []string{"publish --delete", "rewrites the node in place", "refresh the runner image", policySince} {
		if strings.Contains(msg, bad) {
			t.Errorf("policySkewRefusal of a version-%d node over a version-%d binary says %q, which is another state's remedy: %s", ve.Found, ve.Understood, bad, msg)
		}
	}
}
