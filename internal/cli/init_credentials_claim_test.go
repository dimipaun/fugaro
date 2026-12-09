package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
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
// update this gate is about, and the release it names — the phase-1 one — is
// the constant itself (repoClaimSince), asserted as the rig's own record is
// read back.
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

// TestCredentialsPhaseTwoGateRefusesAMachineWithNoClaimDeployRecord is T9's second
// case: a machine whose config records no claim-signing deploy is refused the
// service's move and told which release to update to first. The record is one
// machine's own fact (T13) and is never published, so a second machine of one
// installation (U6) — this rig's config, which carries the service's address
// from the shared config and no time beside it — is exactly the state that has
// to go through the phase-1 release first.
//
// The refusal is a line and not a failure, and it is asked before the resolve:
// the tfvars keep the image they have, the rest of the update converges, and
// the operator's own ADC is not spent on cosign and the registry for a move
// that will not be made.
func TestCredentialsPhaseTwoGateRefusesAMachineWithNoClaimDeployRecord(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("update", r.credentialsRefAt("1.2.4")),
		installationServicePlan(intakeServiceShape(), "update", r.credentialsRefAt("1.2.4"))...)...)
	credentialsOutputs(t, r)
	// The installation this machine finds: the service its teammate deployed, on
	// the phase-1 release's image, with the intake the same pin moves beside it —
	// so the move this gate refuses is the run's only resolve.
	seedBothServices(t, r, oldCredentialsRef("1.2.3"), nil)
	seedNoRepoClaimRecord(t, r)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the refusal of the phase-2 gate is a line and not a failure of the run: %v\n%s", err, s)
	}
	want := "the credentials service's image is not moved: no claim-signing deploy is recorded here — update to " + repoClaimSince + " first"
	if !strings.Contains(s, want) {
		t.Errorf("the update does not refuse the move with the release to update to first:\nwant: %s\n%s", want, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != oldCredentialsRef("1.2.3") {
		t.Errorf("credentials_service.image = %v, want %s left as it stands: the write this gate refuses is the desired state, and writing it would deploy the phase-2 service on this run's own apply\n%s", got, oldCredentialsRef("1.2.3"), s)
	}
	if r.resolveCalls != 0 || r.arCalls != 0 {
		t.Errorf("the update resolved %d image(s) and read %d back, want none: the gate is asked before the resolve\n%s", r.resolveCalls, r.arCalls, s)
	}
}

// TestCredentialsPhaseTwoGateRefusesAMachineThatNeverRanPhaseOne is the same refusal
// where the service is not yet in the installation's tfvars: a machine whose
// config says the installation HAS a service (the block a previous run of this
// machine wrote) and whose own files carry none — the state in which this
// release's deploy would be the phase-2 service arriving at an installation
// another machine already deployed.
func TestCredentialsPhaseTwoGateRefusesAMachineThatNeverRanPhaseOne(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("create", r.credentialsRefAt("1.2.4")),
		installationServicePlan(intakeServiceShape(), "create", r.credentialsRefAt("1.2.4"))...)...)
	credentialsOutputs(t, r)
	seedNoRepoClaimRecord(t, r)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the refusal of the phase-2 gate is a line and not a failure of the run: %v\n%s", err, s)
	}
	want := "the credentials service is not deployed: no claim-signing deploy is recorded here — update to " + repoClaimSince + " first"
	if !strings.Contains(s, want) {
		t.Errorf("the update does not refuse the deploy with the release to update to first:\nwant: %s\n%s", want, s)
	}
	if _, ok := r.tfvars(t)["credentials_service"]; ok {
		t.Errorf("the installation's tfvars carry a credentials service this run deployed against its own gate:\n%v", r.tfvars(t)["credentials_service"])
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
// by the gate itself. The second update below is the other end: with the runs
// gone, the same installation moves.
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
	seedRunsInFlight(t, r, map[string]budget.AgentEntry{
		// Before the record, and dateless: both count.
		"20260101-040000-1111": {Repo: "acme/sandbox", Stage: "implement", StartedAt: at.Add(-time.Hour).UnixMilli()},
		"20260101-050000-2222": {Repo: "acme/sandbox", Stage: "implement"},
		// After it: a run minted by the claim-signing service itself, which the
		// phase-2 service serves.
		"20260103-040000-3333": {Repo: "acme/sandbox", Stage: "implement", StartedAt: at.Add(time.Hour).UnixMilli()},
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
