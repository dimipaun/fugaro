package cli

//fugaro:labels init

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestUpdateMovesTheServiceWithRunsInFlight: runs in flight and paused never
// hold the credentials service's image back, with or without the record an
// earlier release wrote.
func TestUpdateMovesTheServiceWithRunsInFlight(t *testing.T) {
	for name, seed := range map[string]func(*testing.T, *imagesRig){
		"no record": func(t *testing.T, r *imagesRig) {
			seedNoRepoClaimRecord(t, r)
			registerInstallation(t, r.initRig)
		},
		"a record of 2026": seedRepoClaimDeploy,
	} {
		t.Run(name, func(t *testing.T) {
			r := credentialsRigAt(t, "1.2.4")
			r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
			credentialsOutputs(t, r)
			seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
			seed(t, r)
			fakeRunsBucket(t)
			startPausedRunWith(t, r.db, false, runstore.StatusPaused, time.Now().Add(time.Hour))
			seedRunsInFlight(t, r, map[string]budget.AgentEntry{
				"20251101-040000-1111": {Repo: "acme/sandbox", Stage: "implement", UpdatedAt: time.Now().UnixMilli()},
			})

			out, errOut, err := executeStdin(t, "", "update")
			s := out + errOut
			if err != nil {
				t.Fatalf("update: %v\n%s", err, s)
			}
			if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRefAt("1.2.4") {
				t.Errorf("credentials_service.image = %v, want %s\n%s", got, r.credentialsRefAt("1.2.4"), s)
			}
		})
	}
}

// TestUpdateOnAFreshWorkdirDeploysThisReleaseWithRunsInFlight: an older live
// image, an unreadable one and a split roll-out all end on this release's.
func TestUpdateOnAFreshWorkdirDeploysThisReleaseWithRunsInFlight(t *testing.T) {
	for name, tc := range map[string]struct {
		denied bool
		live   []string
	}{
		"older":      {false, []string{credentialsImage("1.2.3")}},
		"unreadable": {true, []string{credentialsImage("1.2.3")}},
		"split":      {false, []string{credentialsImage("1.2.3"), credentialsImage("1.2.4")}},
	} {
		t.Run(name, func(t *testing.T) {
			r, _, _ := freshWorkdirOnAnOlderService(t, "update", tc.denied)
			r.run.SetServiceImages(infra.CredentialsServiceName, tc.live...)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("update: %v\n%s", err, out+errOut)
			}
			if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRefAt("1.2.4") {
				t.Errorf("credentials_service.image = %v, want %s", got, r.credentialsRefAt("1.2.4"))
			}
		})
	}
}

// seedRunsInFlight plants the runs in flight as the registry holds them: one
// entry per run under its repository's key, the shape budget.Session.Start
// writes and the sweeper's removal clears. StartedAt is milliseconds since the
// epoch, and an entry that names none is one no reader can date.
func seedRunsInFlight(t *testing.T, r *imagesRig, runs map[string]budget.AgentEntry) {
	t.Helper()
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	byRun := map[string]any{}
	for id, entry := range runs {
		byRun[id] = entry
	}
	r.db.Set("agents", map[string]any{budget.Key(slug): byRun})
}

// seedNoRepoClaimRecord writes this machine's config the way a machine that
// never ran a phase-1 release has it: the credentials service's block — the
// address its teammate's shared config carries — with no deploy time beside it.
func seedNoRepoClaimRecord(t *testing.T, r *imagesRig) {
	t.Helper()
	rewriteRigConfig(t, r, func(lc *localcfg.Config) {
		lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
	})
}

// TestUpdateOnAFreshWorkdirWithNoClaimRecordDeploysTheRecordedService is Check
// 980's failure: no saved tfvars, a config that records the service and no
// claim time. The run used to print "not deployed" and plan the service and its
// bundle away (prevent_destroy then failed the apply). It now composes the
// block from the config, and every apply carries it.
func TestUpdateOnAFreshWorkdirWithNoClaimRecordDeploysTheRecordedService(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("update", r.credentialsRefAt("1.2.4")),
		installationServicePlan(intakeServiceShape(), "update", r.credentialsRefAt("1.2.4"))...)...)
	credentialsOutputs(t, r)
	seedNoRepoClaimRecord(t, r)
	applies := r.captureApplies(t)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update from a fresh workdir failed: %v\n%s", err, s)
	}
	if strings.Contains(s, "the credentials service is not deployed") {
		t.Errorf("the update skipped a service the config records:\n%s", s)
	}
	ran := capturedApplies(t, applies, "installation")
	if len(ran) == 0 {
		t.Fatalf("no apply of the installation root:\n%s", s)
	}
	for i, doc := range ran {
		if m, _ := doc["credentials_service"].(map[string]any); m == nil {
			t.Errorf("apply %d carries no credentials_service block: the plan destroys the service", i+1)
		}
	}
	svc := credentialsServiceEntry(t, r)
	if got := svc["image"]; got != r.credentialsRefAt("1.2.4") {
		t.Errorf("credentials_service.image = %v, want %s\n%s", got, r.credentialsRefAt("1.2.4"), s)
	}
	if got := svc["url"]; got != credentialsServiceURL {
		t.Errorf("credentials_service.url = %v, want the recorded %s", got, credentialsServiceURL)
	}
}

// TestUpdateOnAFreshWorkdirStopsWhenTheRecordedServiceCannotBeComposed is (a):
// every refusal of the deploy path on a machine whose config records the
// service stops the run, with or without a claim time — here a resolve that
// failed for a reason other than cosign, which used to be "not deployed".
func TestUpdateOnAFreshWorkdirStopsWhenTheRecordedServiceCannotBeComposed(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	seedNoRepoClaimRecord(t, r)
	r.resolveErr = errors.New("the registry refused the read")
	assertFreshWorkdirStops(t, r, "cannot update the credentials service: the credentials service's image: the registry refused the read; nothing was changed")
}

// recordServicesAtThisRelease makes a rig whose config records the credentials
// service over a workdir with no block one that can converge: the run composes
// both blocks from the config at this release, with the addresses the outputs
// report. Call it before registerInstallation copies the config.
func recordServicesAtThisRelease(t *testing.T, r *imagesRig) {
	t.Helper()
	publishCredentialsImage(t, r, r.version)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) {
		lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
		lc.Intake = &localcfg.IntakeService{URL: intakeServiceURL}
	})
	credentialsOutputs(t, r)
}

func assertFreshWorkdirStops(t *testing.T, r *imagesRig, want string) {
	t.Helper()
	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err == nil {
		t.Fatalf("the update went on with no block for a recorded service:\n%s", s)
	}
	got := ErrorText(err)
	if !strings.Contains(got, want) {
		t.Errorf("the refusal is %q, want %q\n%s", got, want, s)
	}
	if n := len([]rune(strings.SplitN(got, "\n", 2)[0])); n > 140 {
		t.Errorf("the refusal is %d characters, want 140 at most: %q", n, got)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("terraform applied %d time(s) before the refusal:\n%s", n, s)
	}
}

// TestUpdateReadsWhoHoldsAPauseNoTaskNames: an older release
// deletes the task of a resume that failed after its grant, so the service's own
// resumed_by is the one record of it (issue 6990), and the update names the
// command that ends or continues it.
func TestUpdateReadsWhoHoldsAPauseNoTaskNames(t *testing.T) {
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	mark := creds.PathPause(slug, pausedRunID) + "/resumed_by"
	objectOf := func(run, name string, v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		records[runstore.Open(nil, slug, run).Prefix()+name] = string(raw)
	}
	object := func(name string, v any) { objectOf(resumedRunID, name, v) }
	pausedTask := func(contextRepos ...string) {
		spec := firstRunSpec(pausedRunID)
		spec.ContextRepos = contextRepos
		objectOf(pausedRunID, "task.json", spec)
	}
	const unread = "a paused run's resume could not be read, so it is counted: "
	resume, cancel := "so run `fugaro resume "+task.ShortRun(pausedRunID)+"`", "; after the update, run `fugaro cancel "+pausedRunID+"`"
	upgrade := "so run `brew upgrade dimipaun/tap/fugaro`; to give up, `fugaro cancel " + pausedRunID + "`"
	for name, tc := range map[string]struct {
		seed func(r *imagesRig)
		says string
		not  string
	}{
		"held, never started": {func(r *imagesRig) { r.db.Set(mark, resumedRunID) }, cancel, "fugaro resume"},
		"held, its claim aged out": {func(r *imagesRig) {
			r.db.Set(mark, resumedRunID)
			object("launching", runstore.Claim{Holder: "h", At: time.Now().Add(-2 * runstore.ClaimTTL)})
		}, cancel, "fugaro resume"},
		"held, being launched now": {func(r *imagesRig) {
			r.db.Set(mark, resumedRunID)
			object("launching", runstore.Claim{Holder: "h", At: time.Now()})
		}, resume, "fugaro cancel"},
		"held and started": {func(r *imagesRig) {
			r.db.Set(mark, resumedRunID)
			object("launch.json", runstore.Launch{Version: 1, RunID: resumedRunID, LaunchedAt: time.Now().Add(-24 * time.Hour)})
		}, "", "past its resume time"},
		"held by nobody": {func(*imagesRig) { pausedTask() }, resume, "fugaro cancel"},
		// The daemon up to 0.49.0 asks no grant for it and deletes its own task, so
		// it waits for the service this update brings.
		"held by nobody, and it reads another repository": {func(*imagesRig) { pausedTask("acme/lib") },
			"the updated orchestrator resumes it by itself", "fugaro resume"},
		"held by nobody, its task unreadable": {func(*imagesRig) {
			records[runstore.Open(nil, slug, pausedRunID).Prefix()+"task.json"] = "{"
		}, "so run `fugaro cancel " + pausedRunID + "`", "fugaro resume"},
		"held by nobody, its task from a newer fugaro": {func(*imagesRig) {
			pausedTask()
			key := runstore.Open(nil, slug, pausedRunID).Prefix() + "task.json"
			records[key] = `{"later_field":true,` + records[key][1:]
		}, upgrade, "fugaro resume"},
		// No upgrade clears this one, so the way to give up must be named.
		"held by nobody, its task valid JSON and no task": {func(*imagesRig) {
			records[runstore.Open(nil, slug, pausedRunID).Prefix()+"task.json"] = `{"note":1}`
		}, upgrade, "fugaro resume"},
		"the record cannot be read": {func(r *imagesRig) {
			r.db.Set(mark, resumedRunID)
			r.db.DenyRead(mark)
		}, unread, "fugaro cancel"},
	} {
		t.Run(name, func(t *testing.T) {
			r := credentialsRigAt(t, "1.2.4")
			r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
			credentialsOutputs(t, r)
			seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
			seedRepoClaimDeploy(t, r)
			fakeRunsBucket(t)
			startPausedRunWith(t, r.db, false, runstore.StatusPaused, pausedRunAt)
			tc.seed(r)

			want := r.credentialsRefAt("1.2.4")
			// Twice: a later update still names the command.
			for n := range 2 {
				out, errOut, err := executeStdin(t, "", "update")
				s := out + errOut
				if err != nil {
					t.Fatalf("update %d: %v\n%s", n+1, err, s)
				}
				if got := credentialsServiceEntry(t, r)["image"]; got != want {
					t.Errorf("update %d: credentials_service.image = %v, want %s\n%s", n+1, got, want, s)
				}
				if !strings.Contains(s, tc.says) || strings.Contains(s, tc.not) {
					t.Errorf("update %d: want %q said and %q not:\n%s", n+1, tc.says, tc.not, s)
				}
			}
		})
	}
}

// TestAStrandedPausesLinesAreShort: the two doors name the command that works on
// a stranded pause, and each line stays under 140 characters.
func TestAStrandedPausesLinesAreShort(t *testing.T) {
	cancel := "`fugaro cancel " + pausedRunID + "`"
	for want, stranded := range map[string]overduePause{
		"after the update, run " + cancel:                       {cancel: pausedRunID},
		"itself; to give up, run " + cancel + " after updating": {cancel: pausedRunID, retried: true},
		"by itself": {updateFirst: true},
		"run `brew upgrade dimipaun/tap/fugaro`; to give up, " + cancel: {newer: true},
	} {
		stranded.slug, stranded.run, stranded.at = "s", pausedRunID, pausedRunAt
		for _, overdue := range [][]overduePause{{stranded}, append([]overduePause{stranded}, make([]overduePause, 98)...)} {
			if line := pauseOverdueLine(overdue); len(line) > 140 || !strings.Contains(line, want) {
				t.Errorf("%d characters, want %q in it: %s", len(line), want, line)
			}
		}
	}
	line := pauseUnreadProblem(pauseCounts{holderUnread: errors.New(strings.Repeat("x", 200))}) + " run `fugaro doctor` again"
	if len(line) > 140 {
		t.Errorf("%d characters: %s", len(line), line)
	}
}

// blockRunsBucketReads takes the rig's runs bucket away for the rest of the
// test: every read of it fails, the way an installation whose bucket this
// machine cannot reach fails it.
func blockRunsBucketReads(t *testing.T) {
	t.Helper()
	prev := openRecordBucket
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, errors.New("the runs bucket could not be opened")
	}
	t.Cleanup(func() { openRecordBucket = prev })
}

// seedLaunchedRun plants a run as the runs bucket holds it: the launch.json a
// launching CLI writes at LAUNCH, and — when the run has ended — the record
// whose status says so. It is what the gate dates a run by that the registry
// has no entry for, its bootstrap not having run yet.
func seedLaunchedRun(t *testing.T, slug, runID string, at time.Time, status runstore.Status) {
	t.Helper()
	launch, err := json.Marshal(runstore.Launch{
		Version: 1, RunID: runID, Backend: "cloud-run",
		Execution: runID, Job: "fugaro-run", LaunchedAt: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	store := runstore.Open(nil, slug, runID)
	if records == nil {
		records = map[string]string{}
	}
	records[store.Prefix()+"launch.json"] = string(launch)
	if status == "" {
		return
	}
	rec, err := json.Marshal(runstore.Record{Version: 1, RunID: runID, Repo: "acme/sandbox", Status: status})
	if err != nil {
		t.Fatal(err)
	}
	records[store.Prefix()+"result.json"] = string(rec)
}

// fakeRunsBucket serves the runs bucket from the fixture's own records map, the
// way the converge rigs do (update_converge_test.go's convergeRig): a run
// fixture writes its record through a store of its own, and this is the opener
// that serves it to every later reader.
func fakeRunsBucket(t *testing.T) {
	t.Helper()
	records = map[string]string{}
	prev := openRecordBucket
	openRecordBucket = openFakeRecords
	t.Cleanup(func() { openRecordBucket = prev })
}

// TestUpdateWithAnUnresolvableImageNeverPlansTheDeployedServiceAway: this
// machine's config records the service it deployed and the intake, its workdir
// holds no tfvars, and cosign is missing. The run used to print "not deployed"
// and plan the service away (prevent_destroy then failed the apply); it now
// stops before any plan.
func TestUpdateWithAnUnresolvableImageNeverPlansTheDeployedServiceAway(t *testing.T) {
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("create", r.credentialsRef()),
		installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)...)
	credentialsOutputs(t, r)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) {
		lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL, RepoClaimDeployedAt: repoClaimDeployAt}
		lc.Intake = &localcfg.IntakeService{URL: intakeServiceURL}
	})
	r.resolveErr = errors.New("verifying the signature of ghcr.io/x/fugaro-credentials: cosign is not installed: install cosign to verify the credentials service's image")

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err == nil {
		t.Fatalf("the update went on with no block for a deployed service:\n%s", s)
	}
	if !strings.Contains(s+err.Error(), "brew install cosign") {
		t.Errorf("the refusal does not name the cause and the fix:\n%s", s)
	}
	if _, ok := r.tfvars(t)["credentials_service"]; ok {
		t.Errorf("tfvars carry a credentials service the run could not resolve")
	}
}

// The preflight: a missing tool is one line at the door, before the lease and
// before any write.
func TestUpdateRefusesAtTheDoorWithoutCosignWhenTheServiceIsRecorded(t *testing.T) {
	r := credentialsRig(t)
	credentialsOutputs(t, r)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) {
		lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL, RepoClaimDeployedAt: repoClaimDeployAt}
	})
	cosignOnPath = func() bool { return false }
	t.Cleanup(func() { cosignOnPath = func() bool { return true } })
	before := readFileString(t, r.cfg)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err == nil || !strings.Contains(err.Error(), "cosign is not on PATH") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("update with no cosign on a machine that records the service: err = %v\n%s", err, s)
	}
	if len(r.ran(t, "apply")) != 0 || len(r.ran(t, "plan")) != 0 {
		t.Errorf("terraform ran before the refusal:\n%s", s)
	}
	if _, serr := os.Stat(filepath.Join(r.root(), infra.VarsFile)); serr == nil {
		t.Errorf("the refusal came after a write of the installation's tfvars")
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the local config changed before the refusal")
	}
}

func TestUpdateWithoutCosignIsNotRefusedWhenTheServiceWasNeverRecorded(t *testing.T) {
	r := credentialsRig(t)
	credentialsOutputs(t, r)
	cosignOnPath = func() bool { return false }
	t.Cleanup(func() { cosignOnPath = func() bool { return true } })
	if _, errOut, err := executeStdin(t, "", "update"); err != nil && strings.Contains(err.Error(), "cosign is not on PATH") {
		t.Fatalf("a machine that never had the service was refused for cosign: %v\n%s", err, errOut)
	}
}

func TestUpdateRefusesAtTheDoorWithoutTerraform(t *testing.T) {
	r := credentialsRig(t)
	before := readFileString(t, r.cfg)
	t.Setenv("PATH", t.TempDir())
	_, _, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(err.Error(), "needs terraform") {
		t.Fatalf("update with no terraform: err = %v", err)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the local config changed before the refusal")
	}
}

// TestUpdateOnAFreshWorkdirKeepsEveryBlockTheStateHolds is the owner's machine
// end to end: no tfvars, a config that records the service and the intake, and
// outputs that carry the credentials service, the intake and the orchestrator.
// Every apply carries all three blocks, so nothing of them is planned away.
func TestUpdateOnAFreshWorkdirKeepsEveryBlockTheStateHolds(t *testing.T) {
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRef())...)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.save(t)
	r.script["show -json"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"child_modules":[{"address":"module.installation","resources":[{"address":"module.installation.google_service_account.orchestrator[0]"}]}]}}}`}
	r.save(t)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) {
		lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL, RepoClaimDeployedAt: repoClaimDeployAt}
		lc.Intake = &localcfg.IntakeService{URL: intakeServiceURL}
	})
	applies := r.captureApplies(t)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("update from a fresh workdir failed: %v\n%s", err, s)
	}
	ran := capturedApplies(t, applies, "installation")
	if len(ran) == 0 {
		t.Fatalf("no apply of the installation root:\n%s", s)
	}
	for i, doc := range ran {
		for _, k := range []string{"credentials_service", "intake", "orchestrator"} {
			if m, _ := doc[k].(map[string]any); m == nil {
				t.Errorf("apply %d carries no %s block: the plan deletes what the state holds", i+1, k)
			}
		}
	}
}

// TestTheDoorRefusesAMissingTerraformBeforeTakingTheLease proves the door's own
// check: the lease is a cloud write, so a run that cannot run terraform must be
// refused before it.
func TestTheDoorRefusesAMissingTerraformBeforeTakingTheLease(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	t.Setenv("PATH", t.TempDir())
	e := rigEngine(t, r, &initOptions{yes: true, door: updateDoor.name})
	unlock, err := e.r.lockTheDoor(t.Context(), e.lc)
	if err == nil {
		unlock()
		t.Fatal("the door opened with no terraform on PATH")
	}
	if !strings.Contains(ErrorText(err), "needs terraform") {
		t.Errorf("the refusal is %q", ErrorText(err))
	}
	if _, _, ok := leaseOf(t, r); ok {
		t.Error("the door took the update lease before it checked for terraform")
	}
}

// TestTheDoorRefusesAMissingCosignBeforeTakingTheLease is the terraform test's
// twin: the cosign check sits before the lease, which is a cloud write.
func TestTheDoorRefusesAMissingCosignBeforeTakingTheLease(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	e := rigEngine(t, r, &initOptions{yes: true, door: updateDoor.name})
	e.lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL, RepoClaimDeployedAt: repoClaimDeployAt}
	cosignOnPath = func() bool { return false }
	t.Cleanup(func() { cosignOnPath = func() bool { return true } })
	unlock, err := e.r.lockTheDoor(t.Context(), e.lc)
	if err == nil {
		unlock()
		t.Fatal("the door opened with no cosign on PATH for a recorded service")
	}
	if !strings.Contains(ErrorText(err), "cosign is not on PATH") {
		t.Errorf("the refusal is %q", ErrorText(err))
	}
	if _, _, ok := leaseOf(t, r); ok {
		t.Error("the door took the update lease before it checked for cosign")
	}
}

// blockRunEndpointRE is runEndpointRE for the config as the rig rewrites it
// (one key per line): the flow form's pattern would run on into the next key.
var blockRunEndpointRE = regexp.MustCompile(`\brun: [^,}\n]+`)

// liveServices points the rig's Cloud Run endpoint at the jobs fake itself,
// which answers a service's revisions (SetServiceImages), and with denied makes
// every service read a refused credential.
func liveServices(t *testing.T, r *imagesRig, denied bool) {
	t.Helper()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if denied && strings.Contains(req.URL.Path, "/services/") {
			http.Error(w, `{"error":{"code":403,"message":"denied","status":"PERMISSION_DENIED"}}`, http.StatusForbidden)
			return
		}
		r.run.Config.Handler.ServeHTTP(w, req)
	}))
	t.Cleanup(front.Close)
	path := os.Getenv("FUGARO_CONFIG")
	if path == "" {
		path = installationConfigPath()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, blockRunEndpointRE.ReplaceAll(b, []byte("run: "+front.URL+"/")), 0o600); err != nil {
		t.Fatal(err)
	}
}

// freshWorkdirOnAnOlderService is a fresh workdir whose config records both
// services, two runs in flight and no claim record, over services that run the
// release behind's image: the update the live-image carry is about.
func freshWorkdirOnAnOlderService(t *testing.T, action string, denied bool) (*imagesRig, string, string) {
	t.Helper()
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan(action, r.credentialsRefAt("1.2.4")),
		installationServicePlan(intakeServiceShape(), action, r.credentialsRefAt("1.2.4"))...)...)
	credentialsOutputs(t, r)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) {
		lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
		lc.Intake = &localcfg.IntakeService{URL: intakeServiceURL}
	})
	seedRunsInFlight(t, r, map[string]budget.AgentEntry{
		"20261101-040000-1111": {Repo: "acme/sandbox", Stage: "implement", UpdatedAt: time.Now().UnixMilli()},
		"20261101-050000-2222": {Repo: "acme/sandbox", Stage: "review", UpdatedAt: time.Now().UnixMilli()},
	})
	liveServices(t, r, denied)
	creds, intake := credentialsImage("1.2.3"), strings.Replace(credentialsImage("1.2.3"), "fugaro-credentials", "fugaro-intake", 1)
	r.run.SetServiceImages(infra.CredentialsServiceName, creds)
	r.run.SetServiceImages(infra.IntakeServiceName, intake)
	return r, creds, intake
}

// TestAgentSessionOnAFreshWorkdirCarriesTheLiveImage: a session resolves
// nothing and writes the block at the live image when the plan then changes
// neither service.
func TestAgentSessionOnAFreshWorkdirCarriesTheLiveImage(t *testing.T) {
	r, live, _ := freshWorkdirOnAnOlderService(t, "no-op", false)
	t.Setenv("CLAUDECODE", "1")

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut + newestLog(t, "update")
	if err != nil && !strings.Contains(s, "left for you") {
		t.Fatalf("the session's update failed: %v\n%s", err, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != live {
		t.Errorf("credentials_service.image = %v, want the live %s\n%s", got, live, s)
	}
	if r.resolveCalls != 0 || r.arCalls != 0 {
		t.Errorf("the session resolved %d image(s) and read %d back", r.resolveCalls, r.arCalls)
	}
}

// TestAgentSessionOnAFreshWorkdirStopsWhenTheBlockWouldChangeTheService: the
// block holds more than the image, so a plan that changes a service is the
// owner's to apply. The rig is a managed one whose gate admits the plan.
func TestAgentSessionOnAFreshWorkdirStopsWhenTheBlockWouldChangeTheService(t *testing.T) {
	r, _, _ := freshWorkdirOnAnOlderService(t, "update", false)
	t.Setenv("CLAUDECODE", "1")

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut + newestLog(t, "update")
	if err == nil && !strings.Contains(s, "run fugaro update at your own terminal") {
		t.Fatalf("the session went on over a plan that changes the service:\n%s", s)
	}
	if !strings.Contains(s, "this run deploys nothing and the plan changes ") || !strings.Contains(s, "run fugaro update at your own terminal") {
		t.Errorf("the stop does not name the change and the owner's command:\n%s", s)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("terraform applied %d time(s)", n)
	}
}

// TestFreshWorkdirIntakeCarriesItsOwnLiveImage: the intake's block names the
// image the intake runs, which is not the credentials service's.
func TestFreshWorkdirIntakeCarriesItsOwnLiveImage(t *testing.T) {
	r, creds, intake := freshWorkdirOnAnOlderService(t, "no-op", false)
	r.run.SetServiceImages(infra.IntakeServiceName, strings.Replace(intake, "1.2.3", "1.2.2", 1))
	intake = strings.Replace(intake, "1.2.3", "1.2.2", 1)
	t.Setenv("CLAUDECODE", "1")

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut + newestLog(t, "update")
	if err != nil && !strings.Contains(s, "left for you") {
		t.Fatalf("the session's update failed: %v\n%s", err, s)
	}
	in, _ := r.tfvars(t)["intake"].(map[string]any)
	if in == nil || in["image"] != intake {
		t.Errorf("intake.image = %v, want its own live %s (not the service's %s)", in["image"], intake, creds)
	}
}

// TestUpdateOnAFreshWorkdirCarriesANewerLiveImage: a service already past this
// binary is carried as it runs, and never rolled back to this
// release's image.
func TestUpdateOnAFreshWorkdirCarriesANewerLiveImage(t *testing.T) {
	r, _, _ := freshWorkdirOnAnOlderService(t, "update", false)
	newer := credentialsImage("1.2.5")
	r.run.SetServiceImages(infra.CredentialsServiceName, newer)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update failed: %v\n%s", err, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != newer {
		t.Errorf("credentials_service.image = %v, want the live %s", got, newer)
	}
}

// TestCarriedBlockPlanChangeFailsClosed: every change to a resource of either
// service, or one that runs the credentials image, is named.
func TestCarriedBlockPlanChangeFailsClosed(t *testing.T) {
	change := func(addr, action string) *tf.Plan {
		return &tf.Plan{ResourceChanges: []tf.ResourceChange{{Address: "module.installation." + addr, Change: tf.Change{Actions: []string{action}}}}}
	}
	for _, addr := range []string{
		"google_cloud_run_v2_service.credentials[0]",
		"google_cloud_run_v2_service.intake[0]",
		"google_cloud_run_v2_service_iam_member.orchestrator_credentials_invoker[0]",
		"google_project_iam_member.mobile_credentials_reader",
		"google_cloud_run_v2_service.mobile[0]",
		"google_cloud_run_v2_service_iam_member.profile_job_invoker[\"a\"]",
	} {
		if carriedBlockPlanChange(change(addr, "update")) == "" {
			t.Errorf("a change to %s is not named", addr)
		}
		if got := carriedBlockPlanChange(change(addr, "no-op")); got != "" {
			t.Errorf("a no-op on %s is named: %s", addr, got)
		}
	}
	if got := carriedBlockPlanChange(change("google_storage_bucket.runs", "update")); got != "" {
		t.Errorf("an unrelated change is named: %s", got)
	}
}
