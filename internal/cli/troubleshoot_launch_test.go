package cli

//fugaro:labels troubleshoot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/diagnoseagent"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// troubleshoot_launch_test.go is T-TC8's own behaviour: the two halves the tier
// calls (troubleshootCloudPlan, troubleshootLaunchCloud), driven here directly
// so a case is about the launch and not about the tier's order — that is T-TC7's
// file's subject, and it drives both seams with its own.
//
// Every case is the installation a real diagnosis lands in: a checkout of
// acme/app (the scope D2409 resolves), a workflow that is baked (so the launch
// resolves the installation's implicit review-only job rather than a shared
// project job), the credentials service opted in and the review variants the
// review fixture deploys, and the roles node the launch's own gate is judged
// against.

// tcEvidence is the failure the launch is about: the logged command's own two
// fields, as the tier hands them to the plan.
func tcEvidence() diagnoseagent.Evidence {
	return diagnoseagent.Evidence{RunID: "update-20261107183012-48213", Command: "update"}
}

// tcLaunchFixture is the installation a cloud diagnosis is launched into, and
// the plan the tier would launch from it — the real one (troubleshootPlanJob),
// so what the cases below launch is the spec this binary builds and not one
// written in a test.
func tcLaunchFixture(t *testing.T) (*projectJobFixture, troubleshootCloudJob) {
	t.Helper()
	f := newImplicitReviewFixture(t)
	projectJobCheckoutYAML(t, bakedOAuthRepoYAML(t))
	accessRunNode(t, f.launchBudgetFixture, userStored(t, accessOperator, accesslib.RoleOperator, accessRepoA))
	accessRunAs(t, accessOperator)
	return f, tcLaunchPlan(t)
}

// tcLaunchPlan is the plan of the checkout the test is standing in, resolved by
// the seam the tier calls.
func tcLaunchPlan(t *testing.T) troubleshootCloudJob {
	t.Helper()
	job, err := troubleshootCloudPlan(t.Context(), tcEvidence(), cloudOptions{})
	if err != nil {
		t.Fatalf("planning the cloud diagnosis: %v", err)
	}
	return job
}

// tcLaunchAnswers is the platform's answer that the diagnosis's job ran: the
// execution the launch started reaches a terminal state as it starts. Without
// it the fake leaves the execution pending, which is the other outcome and the
// one D2407's sentence is about.
func tcLaunchAnswers(t *testing.T, f *projectJobFixture) {
	t.Helper()
	f.run.OnRun = func(c gcpfake.RunCall) { f.run.SetState(c.Execution, backend.StateSucceeded) }
}

// tcLaunch is one launch of the plan, as the tier makes it.
func tcLaunch(t *testing.T, job troubleshootCloudJob) (string, error) {
	t.Helper()
	return troubleshootLaunchCloud(t.Context(), job.env, job.slug, job.spec)
}

// tcStoredTask is the task a run stored under slug, as the bucket holds it.
func tcStoredTask(t *testing.T, f *cloudFixture, slug, runID string) *task.Spec {
	t.Helper()
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	spec, err := runstore.Open(b, slug, runID).ReadTask(context.Background())
	if err != nil {
		t.Fatalf("the run %s/%s stored no task this build can read: %v", slug, runID, err)
	}
	return spec
}

// TestTroubleshootLaunchAsksForTheOperatorRole is the admit half of the gate
// (F19, RS6a): a credential holding operator at the repository the diagnosis is
// scoped to launches it. The refusal the other role gets is the next case; this
// one is what says the gate asks for operator rather than refusing everybody,
// and it is also the launch's whole happy path: one execution, on the review
// variant, with the task stored.
func TestTroubleshootLaunchAsksForTheOperatorRole(t *testing.T) {
	f, job := tcLaunchFixture(t)
	tcLaunchAnswers(t, f)

	ref, err := tcLaunch(t, job)
	if err != nil {
		t.Fatalf("the operator's diagnosis: %v", err)
	}
	if ref != job.slug+"/"+job.spec.RunID {
		t.Errorf("the launch answered the run %q, want %q", ref, job.slug+"/"+job.spec.RunID)
	}
	if calls := f.run.RunRequests(); len(calls) != 1 {
		t.Errorf("the launch asked Cloud Run for %d executions, want 1", len(calls))
	}
	if stored := tcStoredTask(t, f.cloudFixture, job.slug, job.spec.RunID); stored.Recipe == nil || stored.Recipe.Name != recipe.TroubleshootRecipe {
		t.Errorf("the stored task carries the recipe %+v, want the catalog's %s", stored.Recipe, recipe.TroubleshootRecipe)
	}
}

// TestTroubleshootLaunchRefusedForAViewer is the other half, and the case the
// plan's mutation check names: a credential holding viewer may read a run and
// not start one, so the launch is refused with the gate's own sentence — the
// one that names the role, the repository and the grant that would admit it —
// and nothing of the run exists afterwards.
//
// Mutation (run, restore): drop the requireAccess call from the launch and this
// case fails at the execution it should not have started.
func TestTroubleshootLaunchRefusedForAViewer(t *testing.T) {
	f, job := tcLaunchFixture(t)
	accessRunNode(t, f.launchBudgetFixture, userStored(t, accessViewer, accesslib.RoleViewer, accessRepoA))
	accessRunAs(t, accessViewer)

	_, err := tcLaunch(t, job)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("the viewer's diagnosis: err = %v (exit %d), want a refusal", err, ExitCode(err))
	}
	for _, want := range []string{"nothing was launched", "launching " + accessRepoA, "needs the role operator", "holds the role viewer"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not say %q", err, want)
		}
	}
	if calls := f.run.RunRequests(); len(calls) != 0 {
		t.Errorf("the refused launch asked Cloud Run for %d executions, want none: %v", len(calls), calls)
	}
}

// TestTroubleshootLaunchOutsideACheckoutDeclines is D2409: the scope is the
// working directory's checkout, and a failure that happened outside any
// checkout has no repository to be scoped to. The plan declines before the
// project is even opened, with the reason that names what to do, and the tier
// answers it through the offline path rather than launching a run under some
// other repository.
func TestTroubleshootLaunchOutsideACheckoutDeclines(t *testing.T) {
	t.Chdir(t.TempDir())

	_, err := troubleshootCloudPlan(t.Context(), tcEvidence(), cloudOptions{})
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a plan outside a checkout: err = %v (exit %d), want a refusal", err, ExitCode(err))
	}
	for _, want := range []string{"not a checkout", "fugaro troubleshoot", "checkout"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the decline %q does not say %q", err, want)
		}
	}
}

// TestTroubleshootLaunchSetsItsOwnTimeout is D2407's bound: the diagnosis is
// fifteen minutes long and a fraction of any coding run's cap, written into
// the task's own overrides — the chain's dollar limit, which is what the runner
// hands the gateway as the run's per-run cap, and the run's own clock, which is
// what the platform is handed as the execution's task timeout, with the slack
// every launch's timeout carries.
//
// What the cap must not be is the per-stage ceiling (overrides.max_budget_usd,
// which Spec.Apply writes into agent.max_budget_usd): that is a figure Claude
// Code stops a stage at, outside the gateway, so a diagnosis carrying it alone
// would be bounded by the project's ordinary per-run cap — not by D2407's
// number.
//
// Mutation (run, restore): write no total timeout (or the workflow's own) into
// the spec and the launch is handed the wrong deadline: a diagnosis that hung
// would hold its job for the six hours a coding run is allowed.
func TestTroubleshootLaunchSetsItsOwnTimeout(t *testing.T) {
	f, job := tcLaunchFixture(t)
	tcLaunchAnswers(t, f)

	if job.spec.Overrides.TotalTimeout != troubleshootTimeout.String() {
		t.Errorf("the plan's task carries the total timeout %q, want %q", job.spec.Overrides.TotalTimeout, troubleshootTimeout.String())
	}
	if _, err := tcLaunch(t, job); err != nil {
		t.Fatalf("the diagnosis: %v", err)
	}
	calls := f.run.RunRequests()
	if len(calls) != 1 {
		t.Fatalf("the launch asked Cloud Run for %d executions, want 1", len(calls))
	}
	// The platform's own spelling of the deadline (backend/gcp's run.go): the
	// launcher hands it a duration and the request carries whole seconds.
	want := fmt.Sprintf("%ds", int((troubleshootTimeout+backend.TaskTimeoutSlack)/time.Second))
	if calls[0].Timeout != want {
		t.Errorf("the execution's task timeout is %q, want %q", calls[0].Timeout, want)
	}
	stored := tcStoredTask(t, f.cloudFixture, job.slug, job.spec.RunID).Overrides
	if stored.MaxUSD == nil || *stored.MaxUSD != troubleshootMaxUSD {
		t.Errorf("the stored task caps the run at %v, want %v (overrides.max_usd, the gateway's per-run cap)", stored.MaxUSD, troubleshootMaxUSD)
	}
	if stored.MaxBudgetUSD != nil {
		t.Errorf("the stored task carries the per-stage ceiling %v, and the tier's cap is the run's own (overrides.max_usd)", *stored.MaxBudgetUSD)
	}
}

// tcNamedDefaultFixture is tcLaunchFixture on a project whose default Claude
// account is a named one, in the local config and the published node alike:
// the state Check 680 met on 2026-12-04, where the implicit review-only job
// serves that account and no other.
func tcNamedDefaultFixture(t *testing.T, naming string) (*projectJobFixture, troubleshootCloudJob) {
	t.Helper()
	f := newReviewFixture(t)
	f.appendConfig(t, "default_claude_account: "+naming+"\n")
	publishPolicy(t, f.launchBudgetFixture, reviewImplicitPolicy(t, naming))
	recordGitHubAppID(t)
	projectJobCheckoutYAML(t, projectJobOAuthRepoYAML)
	accessRunNode(t, f.launchBudgetFixture, userStored(t, accessOperator, accesslib.RoleOperator, accessRepoA))
	accessRunAs(t, accessOperator)
	return f, tcLaunchPlan(t)
}

// TestTroubleshootLaunchMarksTheRunForTheReviewVariant is T-TC12's field, which
// is what admits the run to the variant above: the stored task is a mode:
// artifact run of the catalog's troubleshoot recipe carrying the class marker,
// so the runner takes it for a review-class run (projectjob.go's runClass) and
// the launch that wrote the marker starts it on the job that can serve it —
// without it, the launch's own job halts the run at bootstrap (F20).
//
// Mutation (run, restore): drop ReviewClass from the spec and the run is
// refused at bootstrap by the variant its own task selected.
func TestTroubleshootLaunchMarksTheRunForTheReviewVariant(t *testing.T) {
	f, job := tcLaunchFixture(t)
	tcLaunchAnswers(t, f)

	if _, err := tcLaunch(t, job); err != nil {
		t.Fatalf("the diagnosis: %v", err)
	}
	spec := tcStoredTask(t, f.cloudFixture, job.slug, job.spec.RunID)
	if !spec.ReviewClass {
		t.Errorf("the stored task %+v is not marked for the review class", spec)
	}
	if spec.Mode != recipe.ModeArtifact {
		t.Errorf("the stored task's mode is %q, want %q", spec.Mode, recipe.ModeArtifact)
	}
	text, ok := recipe.CatalogText(recipe.TroubleshootRecipe)
	if !ok {
		t.Fatalf("%s is not in the catalog", recipe.TroubleshootRecipe)
	}
	if spec.Recipe == nil || spec.Recipe.YAML != string(text) || spec.Recipe.SHA256 != recipe.Sum(text) {
		t.Errorf("the stored task carries the recipe %+v, want the catalog's own text and hash", spec.Recipe)
	}
	if spec.Validate() != nil {
		t.Errorf("the stored task does not validate: %v", spec.Validate())
	}
}

// TestTroubleshootLaunchRetriesNothing is D2407's "never retries": one
// execution is started, and a job that does not answer within its timeout is
// not launched again — the tier answers with the sentence that names the
// timeout and sends the person to the evidence, and the run the launcher
// started is one Cloud Run execution, not two.
//
// The fake's execution stays pending, which is what a job that never answers
// looks like, and the wait's own bound is shrunk to a millisecond so the case
// does not sleep for fifteen minutes (troubleshootAwait is a variable for
// exactly this).
func TestTroubleshootLaunchRetriesNothing(t *testing.T) {
	f, job := tcLaunchFixture(t)
	old := troubleshootAwait
	troubleshootAwait = time.Millisecond
	t.Cleanup(func() { troubleshootAwait = old })

	ref, err := tcLaunch(t, job)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a diagnosis whose job never answered: ref = %q, err = %v (exit %d), want a refusal", ref, err, ExitCode(err))
	}
	if want := "did not answer within 15 minutes"; !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal %q does not say %q", err, want)
	}
	calls := f.run.RunRequests()
	if len(calls) != 1 {
		t.Errorf("the launch asked Cloud Run for %d executions, want exactly 1", len(calls))
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Errorf("the platform holds %d executions of the diagnosis, want 1", n)
	}
	// The run the launcher started is a run: its reference is answered even
	// though the job did not, because that is where its record is.
	if ref != job.slug+"/"+job.spec.RunID {
		t.Errorf("the refusal answered the run %q, want %q", ref, job.slug+"/"+job.spec.RunID)
	}
}

// TestTroubleshootLaunchWritesNoTaskWhenRefused is the roles gate's whole
// point: it runs before anything is written, so a credential that may not
// launch this repository leaves no task, no claim and no execution behind — the
// bucket the run would live in holds nothing of it.
func TestTroubleshootLaunchWritesNoTaskWhenRefused(t *testing.T) {
	f, job := tcLaunchFixture(t)
	accessRunNode(t, f.launchBudgetFixture, userStored(t, accessViewer, accesslib.RoleViewer, accessRepoA))
	accessRunAs(t, accessViewer)

	if _, err := tcLaunch(t, job); err == nil {
		t.Fatal("the viewer's diagnosis was launched, want a refusal")
	}
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := runstore.Open(b, job.slug, job.spec.RunID).ReadTask(context.Background()); err == nil {
		t.Error("the refused launch stored a task, want the run's prefix untouched")
	}
	// And nothing at all under the repository: a claim, a launch record or a
	// budget token on its own is a launch this gate was supposed to prevent.
	dir := filepath.Join(f.dir, "runs", "runs", filepath.FromSlash(job.slug))
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		entries, _ := os.ReadDir(dir)
		t.Errorf("the refused launch left %s behind (%d entries), want it untouched", dir, len(entries))
	}
}

// TestTroubleshootPlanOpensTheConfigTheFlagNames: the project's config lives
// outside the projects directory and nothing else points at it, so only the
// command's own --config lets the plan open the project.
//
// Mutation (run, restore): openCloud(ctx, cloudOptions{}) in troubleshootPlanJob.
func TestTroubleshootPlanOpensTheConfigTheFlagNames(t *testing.T) {
	tcLaunchFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	moved := filepath.Join(t.TempDir(), "aurora.yaml")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", "")
	job, err := troubleshootCloudPlan(t.Context(), tcEvidence(), cloudOptions{config: moved})
	if err != nil {
		t.Fatalf("planning with --config: %v", err)
	}
	if job.env.lc.Name != "aurora" {
		t.Fatalf("the plan opened project %q, want aurora", job.env.lc.Name)
	}
}

// tcDiagnoseModel is the diagnose model the case below puts on a pool of its
// own: no other rung of the run names it, so a grant that covers it is a grant
// that read the diagnose step's model.
const tcDiagnoseModel = "gpt-5"

// tcDiagnoseLaunchYAML is chainLaunchYAML with the diagnose model written down.
// agent.models.diagnose is a lifted key, so the checkout publishes it as the
// project layer's defaults.agent.models.diagnose (publishFilePins) and the
// launch resolves it the way the runner's diagnoseModel does.
const tcDiagnoseLaunchYAML = `version: 1
project: aurora
git:
  provider: github
  base_branch: main
agent:
  model: claude-sonnet-5-5
  models:
    diagnose: ` + tcDiagnoseModel + `
  review_rounds: 2
workflows:
  web:
    checkout: clone
    commands:
      build: sh build.sh
      test: sh test.sh
    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }
`

// tcDiagnoseTableYAML routes every model the run calls through the team pool and
// the diagnose model through a pool of its own: the state #7053 is about, where
// no other model of the run shares the diagnosis's source.
const tcDiagnoseTableYAML = `model_routing:
    - match: claude-*
      chain:
        - kind: pool
          pool: team
    - match: ` + tcDiagnoseModel + `
      chain:
        - kind: pool
          pool: diagnose
`

// tcDiagnoseRig is the installation the two cases below launch into: the
// fixture's run of acme/app with the diagnose model written down — resolved
// from the project layer, the way a run reads it — and a table that routes it
// through a pool of its own.
func tcDiagnoseRig(t *testing.T) *slipLaunchRig {
	t.Helper()
	r := newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		chainCheckout(t, f.cloudFixture, tcDiagnoseLaunchYAML)
		f.appendConfig(t, tcDiagnoseTableYAML)
	})
	r.spec.ProjectLayer = chainLayer(tcDiagnoseLaunchYAML)
	return r
}

// TestTroubleshootLaunchGrantsTheDiagnoseModelsPool is #7053: the model that
// runs a diagnosis's diagnose step is a model this run calls, so the launch's
// grant must cover the sources its entry reaches, exactly as it does for every
// other rung of the run. Where the table serves the run and no other model
// shares the diagnosis's source, a grant without it is a diagnosis refused at
// its call — after the run has started and the job is paid for.
func TestTroubleshootLaunchGrantsTheDiagnoseModelsPool(t *testing.T) {
	r := tcDiagnoseRig(t)
	text, ok := recipe.CatalogText(recipe.TroubleshootRecipe)
	if !ok {
		t.Fatalf("%s is not in the catalog", recipe.TroubleshootRecipe)
	}
	r.spec.Recipe = &task.Recipe{Name: recipe.TroubleshootRecipe, Source: string(recipe.SourceCatalog), SHA256: recipe.Sum(text), YAML: string(text)}
	r.spec.Mode = recipe.ModeArtifact
	r.spec.ReviewClass = true
	if err := runstore.Open(r.env.bucket.Bucket, appSlug, r.spec.RunID).WriteTask(context.Background(), r.spec); err != nil {
		t.Fatal(err)
	}
	r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	want := creds.GrantSource{Kind: string(routing.KindPool), Pool: "diagnose"}
	if !slices.Contains(r.req.Sources, want) {
		t.Errorf("the grant asked for %+v, want the diagnose model's own pool %+v in it: the diagnosis is refused at its call otherwise", r.req.Sources, want)
	}
}

// tcDiagnoseOwnPoolYAML routes every model the run calls through the team pool
// and the diagnose model through the launcher's own: the state #7147 is about,
// where the model's own entry reaches a source the launch may not take (several
// of the launcher's pools and none designated, D4762) and no other model of the
// run names it.
const tcDiagnoseOwnPoolYAML = `model_routing:
    - match: claude-*
      chain:
        - kind: pool
          pool: team
    - match: ` + tcDiagnoseModel + `
      chain:
        - kind: launcher-pool
`

// TestTroubleshootLaunchKeepsItsSlipWhenTheDiagnoseSourceIsRefused is #7147: the
// teach of #7053 joins the diagnose model to the grant's own list so its source
// is covered, and that must never cost the launch the slip `main`'s grant had.
// The table entry of the model can reach a source the launch may not take at all
// — the launcher's own pool with several held and none designated — where no
// other model of the run names it, and the grant that named it is the whole
// grant refused (CS14).
//
// The launch asks again without the diagnose model's source, which is the run
// it started before the model joined the list, and the request that lands is the
// run's own sources. Before the fix `needed` carried the model's source too, so
// the second ask named it again and the refusal was the launch's own.
func TestTroubleshootLaunchKeepsItsSlipWhenTheDiagnoseSourceIsRefused(t *testing.T) {
	r := newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		chainCheckout(t, f.cloudFixture, tcDiagnoseLaunchYAML)
		f.appendConfig(t, tcDiagnoseOwnPoolYAML)
	})
	r.spec.ProjectLayer = chainLayer(tcDiagnoseLaunchYAML)
	text, ok := recipe.CatalogText(recipe.TroubleshootRecipe)
	if !ok {
		t.Fatalf("%s is not in the catalog", recipe.TroubleshootRecipe)
	}
	r.spec.Recipe = &task.Recipe{Name: recipe.TroubleshootRecipe, Source: string(recipe.SourceCatalog), SHA256: recipe.Sum(text), YAML: string(text)}
	r.spec.Mode = recipe.ModeArtifact
	r.spec.ReviewClass = true
	if err := runstore.Open(r.env.bucket.Bucket, appSlug, r.spec.RunID).WriteTask(context.Background(), r.spec); err != nil {
		t.Fatal(err)
	}
	own := creds.GrantSource{Kind: string(routing.KindLauncherPool)}
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		if slices.Contains(req.Sources, own) {
			return credsvc.SlipGrantResponse{}, &multiplePoolsError{}
		}
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if !slices.Contains(plain, envSlip+"="+fakeSlipID) {
		t.Errorf("the launch handed the job %v, want its slip: the diagnose model's own source must never cost it", plain)
	}
	if r.calls != 2 {
		t.Errorf("the launch made %d grant calls, want two: the second without the diagnose model's source", r.calls)
	}
	if slices.Contains(r.req.Sources, own) {
		t.Errorf("the second grant asked for %+v, want the run's own sources without the diagnose model's: the model's source must never cost the launch its slip", r.req.Sources)
	}
	want := creds.GrantSource{Kind: string(routing.KindPool), Pool: "team"}
	if !slices.Contains(r.req.Sources, want) {
		t.Errorf("the second grant asked for %+v, want the run's own source %+v in it", r.req.Sources, want)
	}
}

// TestRunGrantsNoDiagnoseModelWithoutTheDiagnoseStep: the diagnose model is no
// rung of a run whose recipe holds no diagnose step, and the launch must not
// ask the service for its source. An installation sets agent.models.diagnose for
// the diagnosis `fugaro troubleshoot` may run later; an ordinary coding run
// calls no such model, and a table that routes it nowhere must not refuse the
// run over it.
//
// The task carries the catalog's default recipe, the one a task with no recipe
// resolves to (launchRecipeForLevels), written down here so the case judges
// recipe.UsesDiagnose rather than the nil check beside it: a guard weakened to
// the nil check alone adds the model and turns this red.
func TestRunGrantsNoDiagnoseModelWithoutTheDiagnoseStep(t *testing.T) {
	r := tcDiagnoseRig(t)
	text, ok := recipe.CatalogText(recipe.DefaultName)
	if !ok {
		t.Fatalf("%s is not in the catalog", recipe.DefaultName)
	}
	r.spec.Recipe = &task.Recipe{Name: recipe.DefaultName, Source: string(recipe.SourceCatalog), SHA256: recipe.Sum(text), YAML: string(text)}
	if err := runstore.Open(r.env.bucket.Bucket, appSlug, r.spec.RunID).WriteTask(context.Background(), r.spec); err != nil {
		t.Fatal(err)
	}
	r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	got := creds.GrantSource{Kind: string(routing.KindPool), Pool: "diagnose"}
	if slices.Contains(r.req.Sources, got) {
		t.Errorf("the grant asked for %+v, want no source of the diagnose model: a run of a recipe with no diagnose step calls it never", r.req.Sources)
	}
}
