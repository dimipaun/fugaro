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

// init_credentials_claim_test.go is T9's own tests: the phase-2 gate of
// docs/credentials-identity-repo (R1, D3820), which stops this release from
// putting a credentials service that resolves a repository from the signed
// claim ALONE on an installation whose claim-signing deploy is unrecorded or
// whose runs from before that deploy are still in flight
// (init_stages.go's credentialsClaimHeld).
//
// The rigs are the credentials ones and their version scale is the fixtures': a
// rig at 1.2.4 whose installation carries 1.2.3's credentials image is the
// update this gate is about.
//
// What the gate must also never do is in here: it refuses neither the run nor
// the installation, asks nothing and waits for nothing (CLAUDE.md's HARD RULE;
// TestUpdateLeavesARunInFlightRunning is the requirement it must not break).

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

// TestCredentialsPhaseTwoGateLetsTheFirstDeployThrough is T9's first case: an
// installation that has no credentials service yet gets one from this release,
// and the gate is not asked at all — nothing was ever minted by a service, so
// there is no run of it whose repository the dropped table could strand.
//
// The runs in flight are there to make that a claim and not an accident of an
// empty registry: they would count against the move (they are dated, and one of
// them is dateless, which counts too), and the deploy goes ahead over them.
func TestCredentialsPhaseTwoGateLetsTheFirstDeployThrough(t *testing.T) {
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("create", r.credentialsRef()),
		installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)...)
	credentialsOutputs(t, r)
	seedRunsInFlight(t, r, map[string]budget.AgentEntry{
		"20261101-040000-1111": {Repo: "acme/sandbox", Stage: "implement", StartedAt: time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC).UnixMilli()},
		"20261101-050000-2222": {Repo: "acme/sandbox", Stage: "review"},
	})

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update of an installation that has no credentials service failed: %v\n%s", err, s)
	}
	for _, banned := range []string{"the credentials service is not deployed", "the credentials service's image is not moved"} {
		if strings.Contains(s, banned) {
			t.Errorf("the update refused a step over a service that does not exist yet (%q):\n%s", banned, s)
		}
	}
	svc := credentialsServiceEntry(t, r)
	if got := svc["image"]; got != r.credentialsRef() {
		t.Errorf("credentials_service.image = %v, want %s: an installation with no service has nothing this gate is about, so its first deploy is this release's service\n%s", got, r.credentialsRef(), s)
	}
	jobs, _ := svc["job_accounts"].([]any)
	if len(jobs) != 1 {
		t.Errorf("credentials_service.job_accounts = %v, want the installation's one repository job: the first deploy is an ordinary one and the gate is not what composes it\n%s", svc["job_accounts"], s)
	}
}

// TestCredentialsPhaseTwoGateMovesAServiceWithNoClaimRecordWhenNoRunIsInFlight
// is the migration of a service from before 0.36.0, or one a second machine
// updates (U6): no claim-signing deploy is recorded here, so no run can be
// dated, and the gate counts every run in flight. With none, nothing minted
// before the claim can be stranded, so the image moves and the record is
// stamped after the move — with no older release to run first.
func TestCredentialsPhaseTwoGateMovesAServiceWithNoClaimRecordWhenNoRunIsInFlight(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("update", r.credentialsRefAt("1.2.4")),
		installationServicePlan(intakeServiceShape(), "update", r.credentialsRefAt("1.2.4"))...)...)
	credentialsOutputs(t, r)
	seedBothServices(t, r, oldCredentialsRef("1.2.3"), nil)
	seedNoRepoClaimRecord(t, r)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update of a service with no claim record and no run in flight failed: %v\n%s", err, s)
	}
	if strings.Contains(s, "is not moved") {
		t.Errorf("the move was refused with no run in flight:\n%s", s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRefAt("1.2.4") {
		t.Errorf("credentials_service.image = %v, want %s\n%s", got, r.credentialsRefAt("1.2.4"), s)
	}
	assertClaimStamped(t, r)
}

// TestCredentialsPhaseTwoGateHoldsTheMoveWithNoClaimRecordAndRunsInFlight: with
// no record, every run in flight may predate the claim, so the move is held —
// a line, not a failure, and the tfvars keep the image they have.
func TestCredentialsPhaseTwoGateHoldsTheMoveWithNoClaimRecordAndRunsInFlight(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
	seedNoRepoClaimRecord(t, r)
	seedRunsInFlight(t, r, map[string]budget.AgentEntry{
		// Dated far after any deploy: with no record, it still counts.
		"20261101-040000-1111": {Repo: "acme/sandbox", Stage: "implement", StartedAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli()},
	})

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the refusal of the phase-2 gate is a line and not a failure of the run: %v\n%s", err, s)
	}
	want := "the credentials service's image is not moved: 1 run in flight and no claim-signing deploy recorded: update once they end"
	if !strings.Contains(s, want) {
		t.Errorf("want: %s\n%s", want, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != oldCredentialsRef("1.2.3") {
		t.Errorf("credentials_service.image = %v, want %s left as it stands\n%s", got, oldCredentialsRef("1.2.3"), s)
	}
	if rec := localConfigOf(t, r).CredentialsService.RepoClaimDeployedAt; rec != "" {
		t.Errorf("a claim deploy was recorded (%s) for a service that did not move", rec)
	}
}

// TestUpdateOnAFreshWorkdirWithNoClaimRecordDeploysTheRecordedService is Check
// 980's failure: no saved tfvars, a config that records the service and no
// claim time. The run used to print "not deployed" and plan the service and its
// bundle away (prevent_destroy then failed the apply). With no run in flight it
// now composes the block from the config, every apply carries it, and the
// claim time is stamped after the move.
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
	assertClaimStamped(t, r)
}

// TestUpdateOnAFreshWorkdirWithNoClaimRecordStopsOnAnUnreadableCount: a count
// that could not be read is not zero (unknown is not older), so the run stops
// naming the failed read.
func TestUpdateOnAFreshWorkdirWithNoClaimRecordStopsOnAnUnreadableCount(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	seedNoRepoClaimRecord(t, r)
	blockRunsBucketReads(t)
	assertFreshWorkdirStops(t, r, "cannot update the credentials service: the runs in flight could not be read: the runs bucket could not be opened")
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

func assertClaimStamped(t *testing.T, r *imagesRig) {
	t.Helper()
	rec := localConfigOf(t, r).CredentialsService.RepoClaimDeployedAt
	if _, err := time.Parse(time.RFC3339, rec); err != nil {
		t.Errorf("credentials_service.repo_claim_deployed_at = %q, want the time of this move: %v", rec, err)
	}
}

// TestCredentialsPhaseTwoGateCountsTheRunsFromBeforeTheClaimDeploy is T9's third case
// and D3820's own shape: the gate is a count of runs, never a clock. A run that
// started before the recorded deploy can carry no repository claim — no
// identity minted before that deploy names one — and the phase-2 service
// resolves a repository from nothing else (R1), so any such run still in flight
// refuses the move.
//
// The count is exact and it is the registry's own: a run that started after the
// record does not count, a dateless entry does (it cannot be shown to be newer,
// and the gate may not read it as one), and the paused chains are added on top
// by the gate itself. The runs bucket is served empty by the rig, so the count
// here is the registry's alone; what a launch record adds is the next test. The
// second update below is the other end: with the runs gone, the same
// installation moves.
func TestCredentialsPhaseTwoGateCountsTheRunsFromBeforeTheClaimDeploy(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
	seedRepoClaimDeploy(t, r) // 2026-01-02T03:04:05Z
	at, err := time.Parse(time.RFC3339, repoClaimDeployAt)
	if err != nil {
		t.Fatal(err)
	}
	beat := time.Now().UnixMilli()
	seedRunsInFlight(t, r, map[string]budget.AgentEntry{
		// Before the record, and dateless: both count.
		"20260101-040000-1111": {Repo: "acme/sandbox", Stage: "implement", StartedAt: at.Add(-time.Hour).UnixMilli(), UpdatedAt: beat},
		"20260101-050000-2222": {Repo: "acme/sandbox", Stage: "implement", UpdatedAt: beat},
		// A heartbeat gone cold is a run that ended without deleting its entry.
		"20260101-060000-4444": {Repo: "acme/sandbox", Stage: "implement", StartedAt: at.Add(-time.Hour).UnixMilli(), UpdatedAt: beat - int64(time.Hour/time.Millisecond)},
		// After it: a run minted by the claim-signing service itself, which the
		// phase-2 service serves.
		"20260103-040000-3333": {Repo: "acme/sandbox", Stage: "implement", StartedAt: at.Add(time.Hour).UnixMilli(), UpdatedAt: beat},
	})

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the refusal of the phase-2 gate is a line and not a failure of the run: %v\n%s", err, s)
	}
	want := "the credentials service's image is not moved: 2 runs in flight started before the claim-signing deploy"
	if !strings.Contains(s, want) {
		t.Errorf("the update does not refuse the move with the count of the runs from before the recorded deploy:\nwant: %s\n%s", want, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != oldCredentialsRef("1.2.3") {
		t.Errorf("credentials_service.image = %v, want %s left as it stands\n%s", got, oldCredentialsRef("1.2.3"), s)
	}

	// And the installation is not one this gate holds forever: the runs end,
	// and the next update moves the service onto this release's image.
	seedRunsInFlight(t, r, nil)
	if _, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("the update after the runs ended failed: %v\n%s", err, errOut)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRefAt("1.2.4") {
		t.Errorf("credentials_service.image = %v, want %s: with no run from before the recorded deploy in flight, the gate lets the move through\n", got, r.credentialsRefAt("1.2.4"))
	}
}

// TestCredentialsPhaseTwoGateCountsThePausedChains is the gate's third case over the
// runs a pause still holds: a chain that suspended before the claim-signing
// deploy and resumes after this update runs on the identity it was launched
// with (R12, PR12), so it is in flight here exactly the way it is in the
// update door's own count.
//
// The fixture is update_in_flight_test.go's own paused run, planted in this
// rig's database and runs bucket: the pause's node, the run's record and the
// saved session, which is what pauseFigures reads a standing pause off.
func TestCredentialsPhaseTwoGateCountsThePausedChains(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
	seedRepoClaimDeploy(t, r)
	fakeRunsBucket(t)
	startPausedRunWith(t, r.db, false, runstore.StatusPaused, time.Now().Add(time.Hour))

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the refusal of the phase-2 gate is a line and not a failure of the run: %v\n%s", err, s)
	}
	want := "the credentials service's image is not moved: 1 run in flight started before the claim-signing deploy"
	if !strings.Contains(s, want) {
		t.Errorf("the update does not count the paused chain among the runs from before the recorded deploy:\nwant: %s\n%s", want, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != oldCredentialsRef("1.2.3") {
		t.Errorf("credentials_service.image = %v, want %s left as it stands\n%s", got, oldCredentialsRef("1.2.3"), s)
	}
}

// TestCredentialsPhaseTwoGateSkipsAPauseWhoseResumeNeverStarted: release 0.49.0
// leaves such a pause standing for good, and only the service this update brings
// can end it, so the gate must let the image move (issue 6687).
func TestCredentialsPhaseTwoGateSkipsAPauseWhoseResumeNeverStarted(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
	seedRepoClaimDeploy(t, r)
	fakeRunsBucket(t)
	startPausedRunWith(t, r.db, false, runstore.StatusPaused, pausedRunAt)
	plantResumer(t, resumedRunID, pausedRunID, false)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("update: %v\n%s", err, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRefAt("1.2.4") {
		t.Errorf("credentials_service.image = %v, want %s: a stranded pause holds the service back for good\n%s", got, r.credentialsRefAt("1.2.4"), s)
	}
	if want := "`fugaro resume " + task.ShortRun(pausedRunID) + "`"; !strings.Contains(s, want) {
		t.Errorf("the update does not name the stranded pause, want %q:\n%s", want, s)
	}
}

// TestCredentialsPhaseTwoGateReadsWhoHoldsAPauseNoTaskNames: an older release
// deletes the task of a resume that failed after its grant, so the service's own
// resumed_by is the one record of it (issue 6990). Only a pause that is held and
// that nothing started or is starting lets the image move.
func TestCredentialsPhaseTwoGateReadsWhoHoldsAPauseNoTaskNames(t *testing.T) {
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
	upgrade := "holds it back: run `brew upgrade dimipaun/tap/fugaro`; to give up, `fugaro cancel " + pausedRunID + "`"
	for name, tc := range map[string]struct {
		seed  func(r *imagesRig)
		moves bool
		says  string
		not   string
	}{
		"held, never started": {func(r *imagesRig) { r.db.Set(mark, resumedRunID) }, true, cancel, "fugaro resume"},
		"held, its claim aged out": {func(r *imagesRig) {
			r.db.Set(mark, resumedRunID)
			object("launching", runstore.Claim{Holder: "h", At: time.Now().Add(-2 * runstore.ClaimTTL)})
		}, true, cancel, "fugaro resume"},
		"held, being launched now": {func(r *imagesRig) {
			r.db.Set(mark, resumedRunID)
			object("launching", runstore.Claim{Holder: "h", At: time.Now()})
		}, false, resume, "fugaro cancel"},
		"held and started": {func(r *imagesRig) {
			r.db.Set(mark, resumedRunID)
			object("launch.json", runstore.Launch{Version: 1, RunID: resumedRunID, LaunchedAt: time.Now().Add(-24 * time.Hour)})
		}, true, "", "past its resume time"},
		"held by nobody": {func(*imagesRig) { pausedTask() }, false, resume, "fugaro cancel"},
		// The daemon up to 0.49.0 asks no grant for it and deletes its own task, so
		// it waits for the service this update brings.
		"held by nobody, and it reads another repository": {func(*imagesRig) { pausedTask("acme/lib") }, true,
			"the updated orchestrator resumes it by itself", "fugaro resume"},
		"held by nobody, its task unreadable": {func(*imagesRig) {
			records[runstore.Open(nil, slug, pausedRunID).Prefix()+"task.json"] = "{"
		}, false, "holds it back: run `fugaro cancel " + pausedRunID + "`", "fugaro resume"},
		"held by nobody, its task from a newer fugaro": {func(*imagesRig) {
			pausedTask()
			key := runstore.Open(nil, slug, pausedRunID).Prefix() + "task.json"
			records[key] = `{"later_field":true,` + records[key][1:]
		}, false, upgrade, "fugaro resume"},
		// No upgrade clears this one, so the way to give up must be named.
		"held by nobody, its task valid JSON and no task": {func(*imagesRig) {
			records[runstore.Open(nil, slug, pausedRunID).Prefix()+"task.json"] = `{"note":1}`
		}, false, upgrade, "fugaro resume"},
		"the record cannot be read": {func(r *imagesRig) {
			r.db.Set(mark, resumedRunID)
			r.db.DenyRead(mark)
		}, false, unread, "fugaro cancel"},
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

			want := oldCredentialsRef("1.2.3")
			if tc.moves {
				want = r.credentialsRefAt("1.2.4")
			}
			// Twice: a pause that holds the first update back must not be one that
			// every later update waits for too.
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

// TestAHeldBackUpdateNamesNoResumeOfAContextRun: beside a pause the gate waits
// for, the service stays at 0.49.0, where a resume of the context run would lose
// its work. The pause that holds the service is the one named.
func TestAHeldBackUpdateNamesNoResumeOfAContextRun(t *testing.T) {
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	const other = "20261109-043000-3c4d"
	for name, tc := range map[string]struct {
		due  time.Time
		says string
	}{
		"a pause still waiting":     {time.Now().Add(time.Hour), "held by a pause that still stands"},
		"an ordinary overdue pause": {pausedRunAt.Add(time.Minute), "the overdue paused run 3c4d holds it back: run `fugaro resume 3c4d`"},
	} {
		t.Run(name, func(t *testing.T) {
			r := credentialsRigAt(t, "1.2.4")
			r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
			credentialsOutputs(t, r)
			seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
			seedRepoClaimDeploy(t, r)
			fakeRunsBucket(t)
			startPausedRunWith(t, r.db, false, runstore.StatusPaused, pausedRunAt)
			plant := func(run, object string, v any) {
				raw, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				records[runstore.Open(nil, slug, run).Prefix()+object] = string(raw)
			}
			spec := firstRunSpec(pausedRunID)
			spec.ContextRepos = []string{"acme/lib"}
			plant(pausedRunID, "task.json", spec)
			plant(other, "task.json", firstRunSpec(other))
			plant(other, "result.json", &runstore.Record{Version: 1, RunID: other, Repo: "acme/app", Workflow: "app",
				Status: runstore.StatusPaused, Stage: "implement", Outcome: runstore.OutcomeNone})
			raw, err := (&runstore.PauseNode{Launcher: inFlightOwner, ResumeAt: tc.due.UnixMilli(), Chain: other}).Bytes()
			if err != nil {
				t.Fatal(err)
			}
			r.db.Set(runstore.PauseNodePath(slug, other), json.RawMessage(raw))

			out, errOut, err := executeStdin(t, "", "update")
			s := out + errOut
			if err != nil {
				t.Fatalf("update: %v\n%s", err, s)
			}
			if got := credentialsServiceEntry(t, r)["image"]; got != oldCredentialsRef("1.2.3") {
				t.Fatalf("the image moved to %v past a pause the gate waits for\n%s", got, s)
			}
			for _, want := range []string{"image is not moved: 1 run in flight", "the updated orchestrator resumes", tc.says} {
				if !strings.Contains(s, want) {
					t.Errorf("want %q said:\n%s", want, s)
				}
			}
			if strings.Contains(s, "fugaro resume "+task.ShortRun(pausedRunID)) {
				t.Errorf("the context run's resume is named while the service is old:\n%s", s)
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

// TestCredentialsPhaseTwoGateCountsARunStillLaunching is the acceptance's second
// state: a run that is still launching — or one whose own entry in the registry
// appears after the recorded deploy because its bootstrap has not run yet. A
// run's repository claim is fixed at LAUNCH and not at its bootstrap, so the
// launch record is the document that dates such a run, and a run the registry
// cannot date at all is exactly the one the dropped table would strand.
//
// The bucket dates one run the registry cannot (still launching), one the
// registry dates after the deploy but whose launch is before it (the same run,
// counted once), one launched after the deploy (counts for nothing) and one
// launched before it that has ended (not in flight).
func TestCredentialsPhaseTwoGateCountsARunStillLaunching(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	fakeRunsBucket(t)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
	seedRepoClaimDeploy(t, r)
	// The deploy is ahead of the launches so that a recent one is "before" it
	// and still inside the launch grace.
	at := time.Now().UTC().Add(10 * time.Minute)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) {
		lc.CredentialsService.RepoClaimDeployedAt = at.Format(time.RFC3339)
	})
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	// The runs were minted just now, so the walk's own window (backend.MaxRunTime
	// plus its slack) lists them.
	mint := time.Now().UTC().Format("20060102-150405")
	seedLaunchedRun(t, slug, mint+"-aa01", at.Add(-11*time.Minute), "")
	seedLaunchedRun(t, slug, mint+"-aa02", at.Add(-11*time.Minute), "")
	seedLaunchedRun(t, slug, mint+"-aa03", at.Add(time.Hour), "")
	seedLaunchedRun(t, slug, mint+"-aa04", at.Add(-11*time.Minute), runstore.StatusSucceeded)
	// Runs that died long ago: a record stuck at running or never written, and
	// a registry entry whose heartbeat went cold. None is in flight.
	seedLaunchedRun(t, slug, mint+"-aa05", at.Add(-3*time.Hour), "")
	seedLaunchedRun(t, slug, mint+"-aa06", at.Add(-3*time.Hour), runstore.StatusRunning)
	seedRunsInFlight(t, r, map[string]budget.AgentEntry{
		mint + "-aa02": {Repo: "acme/sandbox", Stage: "implement", StartedAt: at.Add(time.Hour).UnixMilli(), UpdatedAt: time.Now().UnixMilli()},
		mint + "-aa05": {Repo: "acme/sandbox", Stage: "implement", StartedAt: at.Add(-3 * time.Hour).UnixMilli(), UpdatedAt: at.Add(-3 * time.Hour).UnixMilli()},
	})

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the refusal of the phase-2 gate is a line and not a failure of the run: %v\n%s", err, s)
	}
	want := "the credentials service's image is not moved: 2 runs in flight started before the claim-signing deploy"
	if !strings.Contains(s, want) {
		t.Errorf("the update does not count the runs the runs bucket launched before the recorded deploy:\nwant: %s\n%s", want, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != oldCredentialsRef("1.2.3") {
		t.Errorf("credentials_service.image = %v, want %s left as it stands: a run launched before the deploy carries no repository claim, and the phase-2 service resolves one from nothing else\n%s", got, oldCredentialsRef("1.2.3"), s)
	}
}

// TestCredentialsPhaseTwoGateRefusesWhenTheRunsBucketCannotBeRead is the count
// the gate could not make. The runs bucket is the registry's second source
// (the launching runs), and it is refused exactly as the registry's own
// unreadable read is: a count that could not be read is a refusal too, because
// the run the walk cannot see may be one launched before the deploy.
//
// The rig's runs bucket is served by the rig (credentialsRigAt) and taken back
// here, so the open fails the way it does for an installation whose bucket this
// machine cannot reach.
func TestCredentialsPhaseTwoGateRefusesWhenTheRunsBucketCannotBeRead(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	blockRunsBucketReads(t)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
	seedRepoClaimDeploy(t, r)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the refusal of the phase-2 gate is a line and not a failure of the run: %v\n%s", err, s)
	}
	want := "the credentials service's image is not moved: the runs in flight could not be read"
	if !strings.Contains(s, want) {
		t.Errorf("the update reads a count off a runs bucket it could not open instead of refusing the move:\nwant: %s\n%s", want, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != oldCredentialsRef("1.2.3") {
		t.Errorf("credentials_service.image = %v, want %s left as it stands: a run the gate could not date is not a run it may drop the table under\n%s", got, oldCredentialsRef("1.2.3"), s)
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

// TestUpdateOnAFreshWorkdirCarriesTheLiveImageWhileRunsAreInFlight: Check 980's
// stop is gone. The block goes in at the image the service runs, the run says it
// did not move it, and the update goes on with the runs untouched.
func TestUpdateOnAFreshWorkdirCarriesTheLiveImageWhileRunsAreInFlight(t *testing.T) {
	r, live, _ := freshWorkdirOnAnOlderService(t, "update", false)
	applies := r.captureApplies(t)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update stopped over runs in flight: %v\n%s", err, s)
	}
	if !strings.Contains(s, "the credentials service's image is not moved: 2 runs in flight") {
		t.Errorf("the run did not say the image was not moved:\n%s", s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != live {
		t.Errorf("credentials_service.image = %v, want the live %s", got, live)
	}
	ran := capturedApplies(t, applies, "installation")
	if len(ran) == 0 {
		t.Fatalf("no apply of the installation root:\n%s", s)
	}
	for i, doc := range ran {
		if m, _ := doc["credentials_service"].(map[string]any); m == nil {
			t.Errorf("apply %d carries no credentials_service block", i+1)
		}
	}
	if rec := localConfigOf(t, r).CredentialsService.RepoClaimDeployedAt; rec != "" {
		t.Errorf("a claim deploy was recorded (%s) for a service that did not move", rec)
	}
}

// TestUpdateOnAFreshWorkdirStopsWhenTheLiveImageIsUnreadable: a failed read of
// the service is not "nothing to carry"; the run stops naming the read.
func TestUpdateOnAFreshWorkdirStopsWhenTheLiveImageIsUnreadable(t *testing.T) {
	r, _, _ := freshWorkdirOnAnOlderService(t, "update", true)
	assertFreshWorkdirStops(t, r, "cannot update the credentials service: the read of the service that serves this bundle failed")
}

// TestFreshWorkdirStopsOnATrafficSplit: two serving images have no one image to
// carry, and the oldest would roll the newer revision back.
func TestFreshWorkdirStopsOnATrafficSplit(t *testing.T) {
	r, live, _ := freshWorkdirOnAnOlderService(t, "update", false)
	r.run.SetServiceImages(infra.CredentialsServiceName, live, credentialsImage("1.2.4"))
	assertFreshWorkdirStops(t, r, "cannot update the credentials service: its traffic is split between images")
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

// TestRunsBeforeTheClaimDeployCountsADatedLaunchWithNoRecord: with no claim
// record the zero instant counts every run, dated or not (F34).
func TestRunsBeforeTheClaimDeployCountsADatedLaunchWithNoRecord(t *testing.T) {
	dated := []launchedRun{{slug: "s", runID: "r1", at: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}}
	if got := runsBeforeTheClaimDeploy(nil, dated, time.Time{}); got != 1 {
		t.Errorf("a dated launch record with no claim record counts %d, want 1", got)
	}
	agents := map[string]map[string]budget.AgentEntry{"s": {"r2": {StartedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli()}}}
	if got := runsBeforeTheClaimDeploy(agents, dated, time.Time{}); got != 2 {
		t.Errorf("a dated entry and a dated launch with no claim record count %d, want 2", got)
	}
}

// TestUpdateOnAFreshWorkdirCarriesANewerLiveImage: a service already past this
// binary is carried as it runs, with the line, and never rolled back to this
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
	if !strings.Contains(s, "the credentials service's image is not moved: 2 runs in flight") {
		t.Errorf("no 'not moved' line:\n%s", s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != newer {
		t.Errorf("credentials_service.image = %v, want the live %s", got, newer)
	}
}

// TestUpdateOnAFreshWorkdirWithTheLiveImageAtThisReleaseDeploysWithoutTheGate:
// the live image is this release's, so runs in flight hold nothing back.
func TestUpdateOnAFreshWorkdirWithTheLiveImageAtThisReleaseDeploysWithoutTheGate(t *testing.T) {
	r, _, _ := freshWorkdirOnAnOlderService(t, "update", false)
	r.run.SetServiceImages(infra.CredentialsServiceName, credentialsImage("1.2.4"))

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update failed: %v\n%s", err, s)
	}
	if strings.Contains(s, "is not moved") {
		t.Errorf("the gate held a service already at this release:\n%s", s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRefAt("1.2.4") {
		t.Errorf("credentials_service.image = %v, want %s", got, r.credentialsRefAt("1.2.4"))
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

// TestUpdateServiceHeldNamesTheHold: a pause that is due and that a hold keeps
// from resuming is one the "update once they end" line alone would leave a
// person waiting for.
func TestUpdateServiceHeldNamesTheHold(t *testing.T) {
	const says = "paused runs cannot resume while new runs are on hold: "
	pausedSlug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	on := map[string]any{"on": true}
	for name, tc := range map[string]struct {
		due  time.Time
		path string
		lift string
	}{
		"held and due":                   {pausedRunAt, budget.PathHoldGlobal, "fugaro project hold --lift\n"},
		"its repository held and due":    {pausedRunAt, budget.PathHoldRepo(pausedSlug), "fugaro project hold --lift --repo acme/app\n"},
		"its repository not listed":      {pausedRunAt, budget.PathHoldRepo(pausedSlug), "fugaro project hold --lift --repo\n  run it in a checkout of " + pausedSlug + "\n"},
		"another repository held":        {pausedRunAt, budget.PathHoldRepo("gh-acme-other"), ""},
		"held, nothing due":              {time.Now().Add(time.Hour), budget.PathHoldGlobal, ""},
		"not held":                       {pausedRunAt, "", ""},
		"held and due, the gate is open": {pausedRunAt, budget.PathHoldGlobal, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := credentialsRigAt(t, "1.2.4")
			r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
			credentialsOutputs(t, r)
			seedCredentialsService(t, r, oldCredentialsRef("1.2.3"))
			seedRepoClaimDeploy(t, r)
			if !strings.HasSuffix(name, "not listed") {
				rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Repos["acme/app"] = localcfg.Repo{Provider: "github"} })
			}
			fakeRunsBucket(t)
			startPausedRunWith(t, r.db, false, runstore.StatusPaused, tc.due)
			open := strings.HasSuffix(name, "is open")
			if open {
				plantResumer(t, resumedRunID, pausedRunID, false)
			}
			if tc.path != "" {
				r.db.Set(tc.path, on)
			}
			out, errOut, err := executeStdin(t, "", "update")
			s := out + errOut
			if err != nil {
				t.Fatalf("update: %v\n%s", err, s)
			}
			if strings.Contains(s, "image is not moved: 1 run in flight") == open {
				t.Fatalf("the gate's answer changed:\n%s", s)
			}
			// The log follows the summary, and repeats what the screen said.
			screen, _, _ := strings.Cut(out, "SUMMARY")
			if tc.lift == "" && strings.Contains(s, says) || tc.lift != "" && strings.Count(screen, says+tc.lift) != 1 {
				t.Errorf("want %q on the screen once:\n%s", tc.lift, s)
			}
		})
	}
}
