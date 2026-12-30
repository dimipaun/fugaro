package cli

//fugaro:labels launch

// launch_workflow_secrets_test.go is B3's launch refusal (D4033): the world is
// a launch fixture whose checkout declares a workflow secret, and the
// project's allow-list record at creds/projectsecrets says which repositories
// may fetch it. The check reads the record and refuses a launch it leaves out,
// before anything is written or started.

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// launchSecretRepo is the repository every test here launches: its checkout's
// svc workflow declares the one workflow secret the record is asked about.
const launchSecretRepo = "acme/other"

// launchSecretWorkflowYAML is the checkout's fugaro.yaml: svc starts from the
// layer's svc template and declares the one secret this check reads.
const launchSecretWorkflowYAML = minimalAnchored +
	"workflows:\n  svc: { template: svc, secrets: [{name: deploy-token, env: DEPLOY_TOKEN}] }\n"

// launchSecretWorld is a launch fixture of launchSecretRepo whose svc workflow
// declares deploy-token, ready to be launched from its own checkout. It returns
// the fixture and the database the allow-list record lives in.
func launchSecretWorld(t *testing.T) (*cloudFixture, *gcpfake.RTDB) {
	t.Helper()
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	layerCheckout(t, f, launchSecretWorkflowYAML)
	f.run.AddJob(testutil.JobNamed(mustSlug("github", launchSecretRepo), "svc"), "2", "4Gi")
	f.appendConfig(t, "  acme/other: { provider: github, base_branch: main, workflows: [svc] }\n")
	writeBuildRecord(t, f, mustSlug("github", launchSecretRepo), "svc", releaseIdentity)
	return f, f.budget.DB
}

// seedLaunchSecretRule writes name's rule into the installation's allow-list
// record through internal/creds' own writer, the way `fugaro secrets allow`
// does.
func seedLaunchSecretRule(t *testing.T, db *gcpfake.RTDB, name string, rule creds.ProjectSecretRule) {
	t.Helper()
	client, err := newBudgetClient(context.Background(), db.URL, true)
	if err != nil {
		t.Fatalf("opening the installation's budget database: %v", err)
	}
	if err := creds.WriteProjectSecrets(context.Background(), client, func(cur creds.ProjectSecrets, _ bool) (creds.ProjectSecrets, error) {
		return cur.WithRule(name, rule), nil
	}); err != nil {
		t.Fatalf("writing the %s rule: %v", name, err)
	}
}

// TestLaunchRefusesASecretTheRuleLeavesOut is the red step: a launch whose
// workflow declares deploy-token is refused at launch when the record's rule
// for that name lists another repository, with the one line that admits it,
// and nothing is started.
func TestLaunchRefusesASecretTheRuleLeavesOut(t *testing.T) {
	f, db := launchSecretWorld(t)
	seedLaunchSecretRule(t, db, "deploy-token", creds.ProjectSecretRule{Repos: []string{"acme/web"}})

	_, _, err := execute(t, "run", "A task")
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "secrets allow deploy-token acme/other") {
		t.Fatalf("err = %v, want exit 1 naming `fugaro secrets allow deploy-token acme/other`", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none: the refusal is the launch's, before anything starts", n)
	}
}

// TestLaunchPassesASecretWithNoRule: a name the record holds no entry for is
// left as today — no refusal — even though the launch's workflow declares it.
func TestLaunchPassesASecretWithNoRule(t *testing.T) {
	f, db := launchSecretWorld(t)
	seedLaunchSecretRule(t, db, "some-other-token", creds.ProjectSecretRule{Repos: []string{"acme/web"}})

	if _, _, err := execute(t, "run", "A task"); err != nil {
		t.Fatalf("run: %v", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

// TestLaunchSkipsAnUnreadableRecord: a record this release cannot read is not a
// refusal — the launch skips the check with one line naming the failed read,
// and the credentials service still refuses an uncovered fetch at run time.
func TestLaunchSkipsAnUnreadableRecord(t *testing.T) {
	f, db := launchSecretWorld(t)
	db.Set(creds.PathProjectSecrets(), map[string]any{"version": 99, "secrets": map[string]any{}})

	_, errOut, err := execute(t, "run", "A task")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(errOut, "not checked here") || !strings.Contains(errOut, creds.PathProjectSecrets()) {
		t.Errorf("stderr %q lacks the skip note naming the failed read", errOut)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

// TestLaunchWithNoCheckoutSkipsTheCheck: a --repo launch from outside a
// checkout resolves no workflow, so no secret name is known and the check is
// skipped with one line: the launch proceeds even though the record would leave
// it out, and the credentials service is left to refuse the fetch at run time.
// The line is what the guard prints, so removing the guard fails here.
func TestLaunchWithNoCheckoutSkipsTheCheck(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	registerOtherLocally(t, f)
	f.run.AddJob(testutil.JobNamed(mustSlug("github", launchSecretRepo), config.ImplicitWorkflow), "2", "4Gi")
	writeBuildRecord(t, f, mustSlug("github", launchSecretRepo), config.ImplicitWorkflow, releaseIdentity)
	seedLaunchSecretRule(t, f.budget.DB, "deploy-token", creds.ProjectSecretRule{Repos: []string{"acme/web"}})

	_, errOut, err := execute(t, "run", "--repo", launchSecretRepo, "A task")
	if err != nil {
		t.Fatalf("run --repo: %v", err)
	}
	if !strings.Contains(errOut, "not checked here") || !strings.Contains(errOut, "no checkout") {
		t.Errorf("stderr %q lacks the skip note naming the missing checkout", errOut)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
}

// TestTroubleshootLaunchIsNotChecked: the diagnosis launch is exempt, so the
// run that explains an uncovered secret still starts. The same launch without
// the diagnosis recipe is refused, so the exemption is what let it through.
func TestTroubleshootLaunchIsNotChecked(t *testing.T) {
	f, db := launchSecretWorld(t)
	seedLaunchSecretRule(t, db, "deploy-token", creds.ProjectSecretRule{Repos: []string{"acme/web"}})
	env := fileEnv(t, f)
	base := &task.Spec{Version: 1, RunID: "20261008-100000-abcd", Repo: launchSecretRepo, Ref: "main", Workflow: "svc", Task: "x"}

	ordinary := *base
	var warn bytes.Buffer
	if _, err := embedProjectLayer(context.Background(), env, &ordinary, &warn); err == nil {
		t.Fatalf("an ordinary launch was not refused: %q", warn.String())
	}

	diagnosis := *base
	diagnosis.Recipe = &task.Recipe{Name: recipe.TroubleshootRecipe, Source: string(recipe.SourceCatalog)}
	var diagWarn bytes.Buffer
	if _, err := embedProjectLayer(context.Background(), env, &diagnosis, &diagWarn); err != nil {
		t.Fatalf("the diagnosis launch was refused: %v (%q)", err, diagWarn.String())
	}
}

// TestFollowupLaunchRefusesASecretTheRuleLeavesOut: finishLaunch reaches
// embedProjectLayer for a follow-up as it does for a first run, so a follow-up
// of a repository the rule leaves out is refused the same way.
func TestFollowupLaunchRefusesASecretTheRuleLeavesOut(t *testing.T) {
	f, db := launchSecretWorld(t)
	seedLaunchSecretRule(t, db, "deploy-token", creds.ProjectSecretRule{Repos: []string{"acme/web"}})
	seedOtherPR7(t, f)

	_, _, err := execute(t, "run", "--pr", "7")
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "secrets allow deploy-token acme/other") {
		t.Fatalf("err = %v, want exit 1 naming `fugaro secrets allow deploy-token acme/other`", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// seedOtherPR7 stores the run that opened PR 7 of launchSecretRepo, the chain
// a follow-up launch here continues: the same shape the acme/app fixtures seed,
// under launchSecretRepo's own slug.
func seedOtherPR7(t *testing.T, f *cloudFixture) {
	t.Helper()
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	id := wallRunIDAt(0, "090000", "aaaa") // run --pr's window is the wall clock's (runid_test.go)
	s := runstore.Open(b, mustSlug("github", launchSecretRepo), id)
	spec := &task.Spec{Version: 1, RunID: id, Repo: launchSecretRepo, Ref: "main", Workflow: "svc", Task: "x", RequestedBy: "someone@example.com"}
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	c := runstore.NewCost(1, 0.5, runstore.BasisAPIList)
	rec := &runstore.Record{Version: 1, RunID: id, Repo: launchSecretRepo, Workflow: "svc",
		Status: runstore.StatusFailed, Stage: "writeback", Outcome: runstore.OutcomeDraft,
		Branch: "fugaro/" + id, PushedHead: strings.Repeat("1", 40), CostUSD: 1, Cost: &c,
		StartedAt: time.Now().Add(-time.Hour),
		PR:        &runstore.PRRef{Number: 7, URL: "https://github.com/acme/other/pull/7"}}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
}
