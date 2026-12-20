# Implementation plan: who may start a profile job

Plan only: **no task is approved**, and each one needs the owner's explicit go. It builds [spec.md](spec.md) as
amended by [reconciliation.md](reconciliation.md), against `89494fecb2`, on 2026-12-20. Nothing is implemented.

The answers that shaped it:
- every launch goes through the credentials service (D4601);
- a caller sends a task ID only (D4602), so the launch inputs are stored as `launch-ask.json` (D4607, O1);
- the grant is per profile job (D4603);
- cancel is unchanged (D4604).

## Conventions

- Security paths: `internal/credsvc/**`, IAM, `cover.go`, `SECURITY.md`. Their tasks get an opus reviewer and an
  independent review, and they land only on the owner's word (`.claude/rules/credentials-service.md`,
  `.claude/rules/terraform.md`).
- Every refusal from a verified caller writes exactly one audit line. No ticket, slip or caller text goes into a
  line or an error.
- Tests are hermetic: `t.TempDir()`, `internal/gcpfake`, `internal/backend/backendtest`, `httptest`. They carry the
  label `docs/test-labels/map.json` gives their file, and contain no secret-shaped literals.
- Terraform tasks run `terraform fmt -check -recursive deploy/terraform`, `validate` and `terraform test` in
  `roots/installation`, regenerate the golden plans with `scripts/gen-golden-plans.sh` and run
  `go test -tags terraform ./internal/infra/...`.
- Never add a field to `task.json` (F5). No prompt anywhere. No `.github/workflows` edit. No live cloud action from
  a run. Messages stay under 140 characters (D4618).
- Rigor is `pro` (no area rules); the contract is reviewed at `critical` because it is an authentication and wire
  shape.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| No caller chooses a job name, an `args` or an env name | SV1 (`TestLaunchComputesTheJob`), SV2 (`TestLaunchSetsNoArgs`) |
| The ticket never leaves the service | SV2 (`TestLaunchTicketIsNotAnswered`) |
| A refusal never falls back to the direct path | CL1 (`TestLaunchRefusalIsFinal`) |
| An older service or none → direct path, one info line | CL1 (`TestLaunchWithoutRouteGoesDirect`) |
| Every launch stores a titled task | SV1 (`TestLaunchRefusesNoTitle`), I-launch |
| The profile job holds exactly one binding, to one member | TF1 |
| In-flight runs untouched by `update` | TF1 (adds only), UP1 (`TestCleanupTouchesOnlyTheOrchestratorRow`) |

## Slices

1. **The contract**: C-launch.
2. **The service**: SV1, SV2.
3. **The launcher**: CL1.
4. **The grant**: TF1, TF2, UP1.
5. **Doctor**: DR1, DR2.
6. **Join and documents**: I-launch, DOC1, DOC2.

Slice 4 is inert on its own: the service gains a right that nothing uses yet. Slices 2 and 3 are inert until
I-launch, because the CLI's direct path stays (D4611).

## Tasks

### C-launch: the route's contract
- Acceptance:
  - `identitywire` declares `LaunchPath = "/v1/launch"`, `LaunchRequest{Slug, Run, Probe}`,
    `LaunchResponse{Execution, Job, LogURL, Admitted}` and the closed refusal types of D4610.
  - The route table entry admits the launcher classes only.
  - `runstore` declares `LaunchAsk{Profile, Entry, TimeoutSeconds, Services, Slip, PersonSlip}`, its object path
    `runs/<slug>/<run>/launch-ask.json`, a writer and a lenient reader.
  - `internal/credsvc/launch_stub.go` answers the contract's "not served" and nothing else.
  - `contract-launch.md` states what each side may rely on.
  - It needs an independent review (`fugaro review --pr N`) before SV1 or CL1 starts.
- Files: `internal/identitywire/launch.go` (new), `internal/identitywire/wire.go` (the route row),
  `internal/runstore/launch_ask.go` (new), `internal/credsvc/launch_stub.go` (new),
  `docs/job-launch-grant/contract-launch.md` (new).
- Tests: `TestLaunchRouteAdmitsLaunchersOnly`, `TestLaunchAskRoundTrips`, `TestLaunchAskReaderIgnoresUnknown`.
- Command: `go test ./internal/identitywire/ ./internal/runstore/ -run 'TestLaunchRoute|TestLaunchAsk' -count=1`.
- Red step: `RouteFor(LaunchPath)` is not found.
- Depends on: none.
- Commit: `feat(credsvc): the launch route's contract (D4605, D4607, D4610)`.
- Reviewer tier: opus, with an independent review.

### SV1: the route admits and validates
- Acceptance:
  - `POST /v1/launch` is mounted, ahead of the shared run parse.
  - The caller is verified by `launcherCaller`.
  - A probe answers `Admitted` and starts nothing.
  - The service reads the task leniently and the launch ask, and checks D4608 in order. It asks R16 and, for the
    orchestrator class, `ReissuableAttempt` by run id (U4).
  - It computes the job with `gcp.ProfileJobName`.
  - Every outcome writes one audit line.
  - It ends by handing a validated launch to SV2's seam, which returns "not served" until SV2 lands.
  - It corrects the `auth.go` header (F1).
- Files: `internal/credsvc/launch.go` (new), `internal/credsvc/launch_test.go` (new), `internal/credsvc/server.go`,
  `internal/credsvc/auth.go` (comment).
- Tests:
  - `TestLaunchAdmitsTheThreeClasses`, `TestLaunchRefusesJobCallers`, `TestLaunchRefusesNoTitle`;
  - `TestLaunchRefusesOutOfScope`, `TestLaunchOrchestratorNeedsTheAttempt`, `TestLaunchComputesTheJob`;
  - `TestLaunchRefusesAForeignSlip`, `TestLaunchRefusesWhenLaunched`, `TestLaunchProbeStartsNothing`;
  - `TestLaunchWritesOneAuditLine`.
- Command: `go test ./internal/credsvc/ -run 'TestLaunch' -count=1`.
- Red step: a launcher's POST is answered 404.
- Depends on: none in the graph. It is the route's provider and is written to `contract-launch.md`; C-launch is a
  half-size patch that lands first, and SV1 rebases on it before its pull request. It writes none of C-launch's files.
- Commit: `feat(credsvc): the launch route admits a launcher and checks its ask (D4605, D4606, D4608)`.
- Reviewer tier: opus, with an independent review.

### SV2: the service starts the profile job
- Acceptance:
  - For a validated launch, the service mints the ticket through the ticket route's own issuance and builds D4609's
    env and timeout.
  - It starts the job with `gcp.Backend.Launch`, never setting `args`.
  - It answers `{execution, job, log_url}`, and maps Cloud Run's errors as D4610 says.
  - The ticket is never answered and never logged.
  - `credentials_serve.go` gives the server a Cloud Run backend for the installation's project and region.
  - It settles U3: it reads the provider-keys marker from what the service holds, or reports that it cannot.
  - It corrects the `maxSlipRuntime` comment (F6).
- Files: `internal/credsvc/launch_start.go` (new), `internal/credsvc/launch_start_test.go` (new),
  `internal/credsvc/identity_ticket.go` (the issuance callable in process), `internal/credsvc/slip.go` (comment),
  `internal/cli/credentials_serve.go`.
- Tests: `TestLaunchBuildsTodaysEnv`, `TestLaunchSetsNoArgs`, `TestLaunchTicketIsNotAnswered`,
  `TestLaunchClampsTheTimeout`, `TestLaunchMapsRejectedAndUnknown`, and the existing `TestIdentityTicket*`.
- Command: `go test ./internal/credsvc/ -run 'TestLaunch|TestIdentityTicket' -count=1 && go test ./internal/cli/ -run 'TestCredentialsServe' -count=1`.
- Red step: a validated launch is answered "not served".
- Depends on: SV1 (the validated launch it continues; same handler).
- Commit: `feat(credsvc): the credentials service starts the profile job it validated (D4609, D4610)`.
- Reviewer tier: opus, with an independent review.

### CL1: the launcher uses the route
- Acceptance:
  - `launchRun` writes `launch-ask.json` after the task, then calls the route with the person's or the account's ID
    token.
  - On success it records `launch.json` as today.
  - On a refusal it drops the claim and prints D4618's line; it never falls back.
  - On `unknown` it keeps the claim and points at `--retry`.
  - With no URL, a 404 or "not served", it launches directly with one info line (D4611).
  - It no longer asks for the ticket itself on the route's path.
- Files: `internal/cli/run.go`, `internal/cli/launch_route.go` (new), `internal/cli/launch_route_test.go` (new).
- Tests: `TestLaunchThroughTheRoute`, `TestLaunchRefusalIsFinal`, `TestLaunchWithoutRouteGoesDirect`,
  `TestLaunchUnknownKeepsTheClaim`, `TestLaunchAskIsWrittenBeforeTheCall`, and the existing `TestLaunchRun*`,
  `TestRunTitle*`.
- Command: `go test ./internal/cli/ -run 'TestLaunchThrough|TestLaunchRefusal|TestLaunchWithout|TestLaunchUnknown|TestLaunchAsk|TestLaunchRun|TestRunTitle' -count=1`.
- Red step: a launch against the stub's server still calls `env.be.Launch`.
- Depends on: C-launch (the wire and `LaunchAsk`).
- Commit: `feat(run): launches go through the credentials service (D4601, D4602, D4611)`.
- Reviewer tier: opus (it carries the ID token and the claim).

### TF1: the service may start each profile job
- Acceptance:
  - `modules/profilejob` binds `fugaroJobRunner` (a literal role path) to `launch_member` when that is not empty.
  - The root passes the service's account as a literal member when the service is on, and `""` otherwise.
  - The static test admits exactly that one binding.
  - The installation `tftest` asserts the member and that no other job binding is planned.
  - The golden plans are regenerated.
- Files: `deploy/terraform/gcp/modules/profilejob/job.tf`, `deploy/terraform/gcp/modules/profilejob/variables.tf`,
  `deploy/terraform/gcp/roots/installation/main.tf`, `deploy/terraform/terraform_test.go`,
  `deploy/terraform/gcp/roots/installation/tests/installation.tftest.hcl`; the generated
  `internal/infra/tf/testdata/golden/**`.
- Tests: `TestTheProfileJobHoldsOnlyTheLaunchGrant` (renamed from `TestTheProfileJobHoldsNothingAndProtectsItself`),
  `TestSharedAccountHasNoGrants`, and the `tftest` run.
- Command: `go test ./deploy/terraform/ -run 'TestTheProfileJob|TestSharedAccount' -count=1 && (cd deploy/terraform/gcp/roots/installation && terraform init -backend=false -lockfile=readonly && terraform test)`.
- Red step: the renamed test finds no binding.
- Depends on: none.
- Commit: `feat(terraform): the credentials service may start each profile job (D4603, D4612)`.
- Reviewer tier: opus, with an independent review.

### TF2: the cover row and the stale comments
- Acceptance:
  - `cover.go`'s `fugaroJobRunner` row is `toCredentials | toAccounts`, and its comment says why.
  - The comments of `iam.tf` (`job_runner`) and `orchestrator.tf` say the service holds the row.
- Files: `internal/infra/tf/cover.go`, `internal/infra/tf/cover_test.go`,
  `deploy/terraform/gcp/modules/installation/iam.tf`, `deploy/terraform/gcp/modules/installation/orchestrator.tf`.
- Tests: `TestJobRunnerRowIsTheCredentialsService`, and the existing `TestCover*`.
- Command: `go test ./internal/infra/tf/ -run 'TestCover|TestJobRunnerRow' -count=1 && terraform fmt -check -recursive deploy/terraform`.
- Red step: a plan binding the role to the service's account warns.
- Depends on: none.
- Commit: `fix(infra): the job-runner row names the credentials service (D4612)`.
- Reviewer tier: opus.

### UP1: update removes the orchestrator's hand grant
- Acceptance:
  - `fugaro update` removes the `fugaroJobRunner` binding of `fugaro-orch` from each profile job's policy, and only
    that binding.
  - It prints D4613's line when it removed any, and nothing when there was none.
  - A read it cannot make is a warning naming the job, never a refusal.
  - It runs only if U6 shows 0.44.0 shipped the `gcloud` line; otherwise the task is dropped.
- Files: `internal/infra/job_runner_cleanup.go` (new), `internal/infra/job_runner_cleanup_test.go` (new),
  `internal/cli/init_stages.go`.
- Tests: `TestCleanupTouchesOnlyTheOrchestratorRow`, `TestCleanupIsQuietWhenThereIsNone`,
  `TestCleanupWarnsOnAnUnreadablePolicy`.
- Command: `go test ./internal/infra/ -run 'TestCleanup' -count=1 && go test ./internal/cli/ -run 'TestUpdateStages' -count=1`.
- Red step: a fake job policy keeps the row after the stage.
- Depends on: none.
- Commit: `fix(update): remove the orchestrator's hand-made job grant (D4613)`.
- Reviewer tier: opus (IAM).

### DR1: doctor asks whether the route can launch
- Acceptance:
  - `launcher-jobs` becomes `launch-route`. It probes the route as the caller and reports admitted or not.
  - For an operator, it reads each profile job's policy for the service's member.
  - A miss is a warning `the credentials service cannot start N profile jobs; run fugaro update`.
  - The old Fix sentence and the `launcherRoleStartsJobs` comment go.
  - Every line is under 140 characters.
- Files: `internal/cli/doctor_launcher.go`, `internal/cli/doctor_launcher_test.go`, `internal/cli/doctor.go`.
- Tests: `TestDoctorLaunchRouteAdmitted`, `TestDoctorLaunchRouteMissingGrantWarns`, `TestDoctorLaunchRouteLinesAreShort`.
- Command: `go test ./internal/cli/ -run 'TestDoctorLaunch|TestDoctorLauncher' -count=1`.
- Red step: a project whose jobs carry the service's binding still reports "a launcher can start 0 of them".
- Depends on: C-launch (the probe's shape).
- Commit: `fix(doctor): check that the credentials service can launch (D4614)`.
- Reviewer tier: standard.

### DR2: orchestrator-identity drops the job-runner row
- Acceptance:
  - The orchestrator's expected table no longer holds `fugaroJobRunner`, and no `gcloud run jobs
    add-iam-policy-binding` line is printed.
  - A `fugaroJobRunner` row on `fugaro-orch` is reported as an extra row, with the fix `fugaro update`.
- Files: `internal/cli/doctor_orchestrator_identity.go`, `internal/cli/doctor_orchestrator_identity_test.go`.
- Tests: `TestOrchestratorIdentityExpectsNoJobRunner`, `TestOrchestratorIdentityExtraJobRunnerSaysUpdate`.
- Command: `go test ./internal/cli/ -run 'TestOrchestratorIdentity|TestDoctorOrchestrator' -count=1`.
- Red step: the check prints the `gcloud` line.
- Depends on: none.
- Commit: `fix(doctor): the orchestrator needs no job grant (D4614)`.
- Reviewer tier: standard.

### I-launch: join the route and the launcher
- Acceptance:
  - `launch_stub.go` is deleted.
  - One end-to-end test drives `launchRun` → the real route handler → the fake backend, and covers the following:
    - the stored task has a title;
    - `launch-ask.json` is read;
    - the execution carries `FUGARO_RUN`, a ticket and the slip;
    - `launch.json` is written;
    - a refused launch starts nothing;
    - doctor's probe is answered by the real route.
- Files: `internal/credsvc/launch_stub.go` (deleted), `internal/cli/launch_route_e2e_test.go` (new).
- Tests: `TestLaunchEndToEnd`, `TestLaunchEndToEndRefused`, `TestDoctorProbeEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestLaunchEndToEnd|TestDoctorProbeEndToEnd' -count=1 && go test ./internal/credsvc/ -count=1`.
- Red step: the stub answers "not served" and the test sees the direct path.
- Depends on: C-launch, SV2, CL1, DR1.
- Commit: `test(credsvc): a launch goes end to end through the credentials service`.
- Reviewer tier: opus.

### DOC1: the design texts and the checks
- Acceptance:
  - `docs/design/v1.md` (Launch IAM, the operators line, the module list, the plan line) says the service starts
    profile jobs.
  - `always-on-orchestrator.md`'s two rows say the same.
  - `docs/gcp-live-checklist.md` gains Checks 1451 and 1452.
  - The pinned doc tests pass.
- Files: `docs/design/v1.md`, `docs/mobile/design/always-on-orchestrator.md`, `docs/gcp-live-checklist.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Depends on: I-launch, TF1 (they describe the result).
- Commit: `docs(launch): the credentials service starts profile jobs (D4620)`.
- Reviewer tier: light.

### DOC2: SECURITY.md and the release notes
- Acceptance:
  - `SECURITY.md` states D4616's blast radius, the launcher's reach (D4615) and O3's Batch answer.
  - The website page is regenerated with `go run ./internal/clidoc`.
  - The release notes' `### For operators` is "run `fugaro update`".
- Files: `SECURITY.md`, `website/content/security.md` (generated), `docs/releases/vX.Y.Z.md`.
- Command: `go test ./internal/cli/ -run 'Docs|TestWebsiteSecurity' -count=1`.
- Depends on: I-launch, TF1.
- Commit: `docs(security): the credentials service holds the right to start profile jobs (D4616)`.
- Reviewer tier: opus (`SECURITY.md`).

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | C-launch, SV1, TF1, TF2, UP1, DR2 |
| L1 | SV2, CL1, DR1 |
| L2 | I-launch |
| L3 | DOC1, DOC2 |

**Critical path:** C-launch → CL1 → I-launch → DOC1, four levels; SV1 → SV2 → I-launch → DOC1 is as heavy (5.5).
SV2 waits for SV1 because it continues the same handler.

### Dependencies broken

- **CL1 → SV2** and **DR1 → SV2**, broken by C-launch (integration I-launch): the launcher and doctor need the
  route's request, answer and refusal types and `LaunchAsk`, not the handler.

`fugaro plan graph` reads the graph with no refusal: 2 edges broken, 3 kept, 4 tasks added (the contract, the
integration and the two anticipated changes). The critical path is 4 tasks either way, and its weight falls from 6.5
to 5.5; the bottleneck is C-launch.

### Dependencies kept

- **CL1, DR1 → C-launch**: the types and the route row. SV1, the provider, has no edge (see its task).
- **SV2 → SV1**: the same handler. SV2 continues the launch SV1 validated, which is behaviour, not an interface.
- **I-launch → C-launch, SV2, CL1, DR1**: it joins them.
- **DOC1, DOC2 → I-launch, TF1**: they describe the result.

### Contract changes anticipated

- **R-launch-ask**: the ask gains a field if U3 finds the service cannot read the provider-keys marker. Raised by SV2;
  it reaches CL1 and I-launch.
- **R-launch-request**: if the owner answers O1 the other way, the ask's members move into `LaunchRequest`. It reaches
  SV1, CL1 and I-launch.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/identitywire/launch.go`, `wire.go`, `internal/runstore/launch_ask.go`, `docs/job-launch-grant/contract-launch.md` | C-launch (L0) |
| `internal/credsvc/launch_stub.go` | C-launch (L0, creates), I-launch (L2, deletes) |
| `internal/credsvc/launch.go`, `launch_test.go`, `server.go`, `auth.go` | SV1 (L0) |
| `internal/credsvc/launch_start.go`, `launch_start_test.go`, `identity_ticket.go`, `slip.go`, `internal/cli/credentials_serve.go` | SV2 (L1) |
| `internal/cli/run.go`, `launch_route.go`, `launch_route_test.go` | CL1 (L1) |
| `deploy/terraform/gcp/modules/profilejob/*`, `roots/installation/main.tf`, `terraform_test.go`, `installation.tftest.hcl`, golden plans | TF1 (L0) |
| `internal/infra/tf/cover.go`, `cover_test.go`, `modules/installation/iam.tf`, `orchestrator.tf` | TF2 (L0) |
| `internal/infra/job_runner_cleanup*.go`, `internal/cli/init_stages.go` | UP1 (L0) |
| `internal/cli/doctor_launcher.go`, `doctor_launcher_test.go`, `doctor.go` | DR1 (L1) |
| `internal/cli/doctor_orchestrator_identity*.go` | DR2 (L0) |
| `internal/cli/launch_route_e2e_test.go` | I-launch (L2) |
| `docs/design/v1.md`, `always-on-orchestrator.md`, `docs/gcp-live-checklist.md` | DOC1 (L3) |
| `SECURITY.md`, `website/content/security.md`, release notes | DOC2 (L3) |

No level holds two writers of one file.

## Checks

- **Check 1451** (owner-run): after the release and `fugaro update`, a launcher who is not an owner runs `fugaro run
  --title "check 1451" --task-file <brief>`. The run starts, `fugaro doctor` shows `launch-route` admitted, and the
  first launch after an update that added a profile job also starts (U1, U2).
- **Check 1452** (owner-run): the resident orchestrator starts a queued attempt with no hand grant on any job, and
  `fugaro doctor`'s `orchestrator-identity` shows no extra row.

## After deploy

Nothing beyond `fugaro update` (D4613). DOC2 writes it under `### For operators`.

## Cost

Twelve tasks (eleven runs if UP1 is dropped), six of them opus with an independent review. None is launched until
the owner approves it.
