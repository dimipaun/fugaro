# Implementation plan: who may start a profile job

Plan only: **no task is approved**, and each one needs the owner's explicit go. It builds [spec.md](spec.md) as
amended by [reconciliation.md](reconciliation.md), against `89494fecb2`, on 2026-12-20. Nothing is implemented.

The answers that shaped it:
- every launch goes through the credentials service (D4601);
- a caller sends the task ID plus checked launch fields, never a command (D4602 as amended by O1, D4607);
- the CLI's direct launch goes at once, which is not the recommendation (O2, D4611);
- Batch is out of scope (O3), and L3 is amended (O4);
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
| No caller chooses a job name, an `args` or an env name | SV1 (`TestLaunchJobMustBeMapped`), SV2 (`TestLaunchSetsNoArgs`) |
| One POST per task ID starts at most one execution | SV2 (`TestLaunchTwiceStartsOnce`), I-launch |
| A ticket ask never replaces a launched record | SVM (`TestTicketRecordPutRacingALaunchMark`) |
| Every refusal line ≤140 characters, with a fixed reason per type | CL1 (`TestLaunchRefusalReasonsAreFixed`) |
| The ticket is never answered to the caller | SV2 (`TestLaunchTicketIsNotAnswered`) |
| A refusal is final | CL1 (`TestLaunchRefusalIsFinal`) |
| No route → refused, fix `fugaro update`, ≤140 characters | CL3 (`TestLaunchWithoutRouteIsRefused`) |
| No Cloud Run launch calls `jobs.run` from the CLI | CL3 (`TestLaunchRunNeverCallsTheBackendForCloudRun`) |
| Every launch stores a titled task | SV1 (`TestLaunchRefusesNoTitle`), I-launch |
| The profile job holds exactly one binding, to one member | TF1 |
| In-flight runs untouched by `update` | TF1 (adds only), UP1 (`TestCleanupTouchesOnlyTheOrchestratorRow`) |

## Slices

1. **The contract**: C-launch.
2. **The service**: SV1, SVM, SV2.
3. **The launcher**: CL1, CL2a, CL2b, CL3. CL1 to CL3 ship in one release.
4. **The grant**: TF1, TF2, UP1.
5. **Doctor**: DR1, DR2.
6. **Join and documents**: I-launch, DOC1, DOC2.

Slice 4 is inert on its own: the service gains a right that nothing uses yet. CL1 adds the route beside the direct
path, so it and the tests' move (CL2a, CL2b) stay green; CL3 removes the direct path (O2).

## Tasks

### C-launch: the route's contract
- Acceptance:
  - `identitywire` declares `LaunchPath = "/v1/launch"`.
  - It declares `LaunchRequest{Slug, Run, Profile, Entry, TimeoutSeconds, Services, Slip, PersonSlip, Resumes,
    Attempt, Probe}`, where every field is a name, a bound or a public handle (D4607). `Attempt` is the orchestrator
    class's `identitywire.AttemptID`, and `Resumes` is orchestrator-only.
  - It declares `LaunchResponse{Execution, Job, LogURL, Admitted}`, the closed refusal types of D4610 and their
    fixed reasons (D4618).
  - The route table entry admits the launcher classes only.
  - `internal/credsvc/launch_stub.go` holds two stubs. One handler answers the contract's "not served" and nothing
    else. One function variable, `LaunchEnvFor(LaunchRequest, Launched) []string`, the env builder D4609 describes,
    returns nil. SV2 gives the builder its body, and I-launch deletes the stubs.
  - `contract-launch.md` states what each side may rely on, and which field the service checks against what.
  - It needs an independent review (`fugaro review --pr N`) before SV1 or CL1 starts.
- Files: `internal/identitywire/launch.go` (new), `internal/identitywire/wire.go` (the route row),
  `internal/credsvc/launch_stub.go` (new), `docs/job-launch-grant/contract-launch.md` (new).
- Tests: `TestLaunchRouteAdmitsLaunchersOnly`, `TestLaunchRequestRoundTrips`, `TestLaunchRequestFieldsAreBounded`.
- Command: `go test ./internal/identitywire/ -run 'TestLaunchRoute|TestLaunchRequest' -count=1`.
- Red step: `RouteFor(LaunchPath)` is not found.
- Depends on: none.
- Commit: `feat(credsvc): the launch route's contract (D4605, D4607, D4610)`.
- Reviewer tier: opus, with an independent review.

### SV1: the route admits and validates
- Acceptance:
  - `POST /v1/launch` is mounted, ahead of the shared run parse.
  - The caller is verified by `launcherCaller`.
  - A probe answers `Admitted` and starts nothing.
  - The service reads `task.json` once, with its generation, and checks the request and D4608 in order from that one
    read. It asks R16. For the orchestrator class it asks `checkOrchestrated` with the request's `attempt`.
  - The job must satisfy `profileJobMapped` (W1). An empty `entry` is refused before `gcp.ProfileJobName` is called.
  - A runtime above `MaxRuntime` is refused. `services` must be in the closed set. Both slips must have the
    slip-id shape. SV1 moves `slipIDUsable` (`internal/cli/run.go`) to `creds.SlipIDUsable`, so the service can use
    it; CL3 replaces the CLI's copy, which leaves no duplicate. `resumes` is refused for any class but the orchestrator.
  - It refuses a roster service account that is also the verifier's or the coordinator's address (D4606, O6).
  - Every outcome writes one audit line.
  - It ends by handing a validated launch to SV2's seam, which returns "not served" until SV2 lands.
  - It corrects the `auth.go` header (F1) and the `maxSlipRuntime` comment (F6).
- Files: `internal/credsvc/launch.go` (new), `internal/credsvc/launch_test.go` (new), `internal/credsvc/server.go`,
  `internal/creds/slipid.go` (new), and two comment-only edits, `internal/credsvc/auth.go` and
  `internal/credsvc/slip.go`. That is six files, two of them comments.
- Tests:
  - `TestLaunchAdmitsTheThreeClasses`, `TestLaunchRefusesJobCallers`, `TestLaunchRefusesNoTitle`;
  - `TestLaunchRefusesOutOfScope`, `TestLaunchOrchestratorNamesTheAttempt`, `TestLaunchResumesIsOrchestratorOnly`;
  - `TestLaunchJobMustBeMapped`, `TestLaunchRefusesAnEmptyEntry`, `TestLaunchRefusesARuntimeAboveTheMax`;
  - `TestLaunchServicesAreTheClosedSet`, `TestLaunchSlipShapes`, `TestLaunchRefusesAForeignSlip`;
  - `TestLaunchReadsTheTaskOnce`, `TestLaunchProbeStartsNothing`, `TestLaunchWritesOneAuditLine`;
  - `TestLaunchRefusesAVerifierOrCoordinatorRosterAccount`.
- Command: `go test ./internal/credsvc/ -run 'TestLaunch' -count=1`.
- Red step: a launcher's POST is answered 404.
- Depends on: C-launch, in prose only. `fugaro plan graph` refuses an edge from a contract's provider to its contract
  unless a broken edge from that provider is recorded, and SV1 broke none. **SV1 starts only after C-launch merges.**
  It writes none of C-launch's files.
- **Owner gate:** none; the owner answered O6 (refuse) on 2026-12-20.
- Commit: `feat(credsvc): the launch route admits a launcher and checks its ask (D4605, D4606, D4608)`.
- Reviewer tier: opus, with an independent review.

### SVM: the launch mark
- Acceptance:
  - `internal/credsvc/launch_mark.go` declares `launchMarkPath` (`creds/launch/<slug>/<run>`, outside the issuance
    record's node), `ErrLaunched` and `launchMarkLease`. Nothing changes in `identitywire` (D4609).
  - The node holds `{caller, state, at, nonce}`, with create-only, ETag-update and ETag-conditioned delete writes. It
    decodes leniently: a state it does not recognise reads as `started`. A mark it cannot decode fails closed as a
    store error.
  - It states D4609's state table as one function, which the tests drive row by row.
  - Inside each attempt of `update`, `Put` and `PutLaunch` read the record's ETag (`GetETag`) first, then the mark,
    then write. `Put` refuses with `ErrLaunched` whenever a mark exists, with or without a record.
  - `PutLaunch(rec, mark)` reads the stored mark inside the compare-and-set, never trusting its argument. It admits
    it only when its nonce is the POST's, its caller is `rec.Caller` and its state is not `started`; a superseded mark
    is `ErrLaunched`. It keeps `Put`'s `ErrClaimed`, caller and `JobID` checks inside the same compare-and-set.
  - `PutLaunch` is declared on a side interface in `launch_mark.go`, as `JobRegistration` is
    (`batchclaim_register.go`), and implemented there for the database store. A store without it answers "not
    served". `identity_config.go` and its stub are untouched.
  - A failed read of the mark fails closed as a store error, in both `Put` and `PutLaunch`.
  - `identity_ticket.go` answers `ErrLaunched` with the existing `identitywire.RefusalRecordTaken` code, D4609's fixed
    message and one audit line. It is not a 503 or a store-error line.
- Files: `internal/credsvc/launch_mark.go` (new), `internal/credsvc/launch_mark_test.go` (new),
  `internal/credsvc/identity_record.go`, `internal/credsvc/identity_record_test.go`, `internal/credsvc/identity_ticket.go`.
- Tests:
  - `TestLaunchMarkIsCreateOnly`, `TestLaunchMarkUnrecognisedStateIsLaunched`, `TestLaunchMarkAmbiguousIsRelaunchable`;
  - `TestLaunchMarkReadFailureFailsClosed`, `TestLaunchMarkUndecodableFailsClosed`;
  - `TestTicketRecordRefusesToReplaceALaunchedRecord`, `TestTicketRecordPutLaunchAdmitsItsOwnMark`,
    `TestTicketRecordPutLaunchKeepsTheClaimAndCallerChecks`, `TestTicketRecordPutLaunchRefusesASupersededMark`;
  - `TestTicketRecordPutRacingALaunchMark`: a hook DB like `countingDB` (`identity_record_test.go`) writes the mark
    and the launch's record between `Put`'s `GetETag` and its write, and `Put` ends `ErrLaunched`;
  - `TestTicketRefusesALaunchedRun`;
  - the existing `TestTicketRecord*` and `TestTicket*`.
- Command: `go test ./internal/credsvc/ -run 'TestLaunchMark|TestTicket' -count=1`.
- Red step: a ticket-route re-issue after a mark replaces the record.
- Depends on: none. SVM declares its own path and error and uses nothing of C-launch's, so it needs no edge. The
  graph would refuse one anyway, as it does for SV1.
- Commit: `feat(credsvc): a launch mark the ticket route respects (D4609)`.
- Reviewer tier: opus, with an independent review. Its design passed O7's review once the plan was fixed.

### SV2: the service starts the profile job
- Acceptance:
  - For a validated launch, the service mints the ticket through the ticket route's own issuance, from the same read
    of the task. The record's `ExpectedAccount` is `identitywire.ProfileJobAccount(cfg.GCPProject)`, from the
    service's config, never from the request.
  - It runs D4609's state machine for one POST: create the mark with a fresh nonce, or take it over (ETag), then
    `PutLaunch`, `Launch` and the terminal write. A POST that loses the create or the takeover answers `launched`.
    `starting` is relaunchable only past `launchMarkLease`.
  - A takeover, of `ambiguous` or of `starting` past the lease, is allowed only when `mark.caller` is this caller.
    Any other caller gets `launched`.
  - Every terminal write reads the mark, checks the nonce, then calls `PutIfMatch` with the ETag it just read. A
    changed nonce means a takeover, and the write yields.
  - `PutLaunch` failures follow D4609: `ErrClaimed` sets `started`; `ErrLaunched` answers `launched`; another caller
    or a registered job deletes the mark only if this POST created it, and refuses; a store error leaves the mark
    `starting`. A definitive refusal deletes only a mark this POST created, and sets one it took over `ambiguous`.
  - Everything from the mark write to the terminal write runs under one deadline of 3 minutes, on
    `context.WithoutCancel(r.Context())`, with `Launch` bounded to 2 minutes inside it. `launchMarkLease` (5 minutes)
    is strictly greater than the deadline.
  - It gives `LaunchEnvFor` its body: D4609's env. The timeout is `timeout_seconds`, and `Launch` adds the slack.
  - It starts the job with `backend.Backend.Launch`, never setting `args`, and maps errors as D4610 says.
  - The ticket is never in the answer and never logged.
  - `server.go`'s `Config` takes a `backend.Backend`, not the concrete Cloud Run type, so a test fake stands in;
    `credentials_serve.go` gives it the Cloud Run backend.
  - It settles U3: it reads the provider-keys marker from what the service holds, or raises R-launch-fields.
- Files: `internal/credsvc/launch_start.go` (new), `internal/credsvc/launch_start_test.go` (new),
  `internal/credsvc/server.go` (`Config`), `internal/credsvc/identity_ticket.go` (the issuance callable in process),
  `internal/cli/credentials_serve.go`.
- Tests:
  - `TestLaunchBuildsTodaysEnv`, `TestLaunchSetsNoArgs`, `TestLaunchTicketIsNotAnswered`, `TestLaunchAddsNoSlack`;
  - `TestLaunchTwiceStartsOnce`, `TestLaunchTwoInterleavedPostsStartOne`, `TestLaunchRefusedClearsTheMark`;
  - `TestLaunchAmbiguousRelaunchesOnce`, `TestLaunchStartingWithinTheLeaseIsLaunched`,
    `TestLaunchStartingPastTheLeaseIsTakenOver`, `TestLaunchTakeoverByAnotherCallerIsLaunched`;
  - `TestLaunchTerminalWriteYieldsToATakeover`, `TestLaunchDeadlineCoversThePost` (a client that disconnects still
    gets the terminal write), `TestLaunchPutLaunchFailure`;
  - `TestLaunchRecordNamesTheProfileJobAccount`, `TestTicketReissueAfterLaunchKeepsTheMarkAndStartsNothing`,
    `TestLaunchMapsRejectedAndUnknown`;
  - the existing `TestTicket*` and `TestCredentialsServe*`.
- Command: `go test ./internal/credsvc/ -run 'TestLaunch|TestTicket' -count=1 && go test ./internal/cli/ -run 'TestCredentialsServe' -count=1`.
- Red step: a validated launch is answered "not served".
- Depends on: SV1 (the validated launch it continues; same handler); SVM (the mark and `PutLaunch`).
- Commit: `feat(credsvc): the credentials service starts the profile job it validated (D4609, D4610)`.
- Reviewer tier: opus, with an independent review. Its design passed O7's review once the plan was fixed.

### CL1: the launcher uses the route
- Acceptance:
  - For a Cloud Run launch, `launchRun` calls the route with the task ID and the launch fields. The caller
    authenticates with the person's or the account's ID token.
  - It no longer asks for the ticket itself.
  - It keeps `catalogDockerOn`'s refusal before the POST: the request has no docker field, and `Launch` refuses
    `spec.Docker`.
  - On success it records `launch.json` as today.
  - On a refusal it drops the claim and prints D4618's line, with the reason fixed for its type.
  - On `unknown` it keeps the claim and points at `--retry`.
  - Its POST timeout is longer than the service's 3-minute launch deadline (D4609), so the CLI does not read a
    launch still in progress as `unknown`.
  - The direct path stays only where the route is absent, so the existing tests stay green until CL3.
  - Batch launches are untouched (O3).
- Files: `internal/cli/run.go`, `internal/cli/launch_route.go` (new), `internal/cli/launch_route_test.go` (new).
- Tests: `TestLaunchThroughTheRoute`, `TestLaunchRefusalIsFinal`, `TestLaunchUnknownKeepsTheClaim`,
  `TestLaunchSendsTheCheckedFields`, `TestLaunchRefusalReasonsAreFixed` (one case per type, each line ≤140),
  `TestLaunchDockerIsRefusedBeforeThePost`, `TestLaunchPostOutlastsTheServiceDeadline`, and the existing `TestRunTitle*`.
- Command: `go test ./internal/cli/ -run 'TestLaunchThrough|TestLaunchRefusal|TestLaunchUnknown|TestLaunchSends|TestLaunchDocker|TestLaunchPost|TestRunTitle' -count=1`.
- Red step: a launch against the stub's server still calls `env.be.Launch`.
- Depends on: C-launch (the wire).
- Commit: `feat(run): launches go through the credentials service (D4601, D4602)`.
- Reviewer tier: opus (it carries the ID token and the claim).

### CL2a: the fake route in the shared launch seam
- Acceptance:
  - `serveTickets` (`cloud_test.go`) and `main_test.go`'s stub of `launchAskTicket` are replaced by one fake route.
  - The fake records the request. It builds the execution's env with the CLI's own builders, which stay until CL3
    and some beyond it (`credentialsServiceLaunchEnv`, `servicesLaunchEnv`, the slip and person-slip env). Then it
    starts the execution on the fixture's `gcpfake` Cloud Run.
  - The tests that read the execution's env keep passing unchanged. I-launch switches the fake to the service's
    `LaunchEnvFor`.
- Files: `internal/cli/cloud_test.go`, `internal/cli/main_test.go`.
- Tests: the existing env-reading tests named in the command.
- Command: `go test ./internal/cli/ -run 'TestServices|TestRunRequestsSlip|TestTheSlip|TestRunFallsBack|TestTheGrantCall|TestASlip|TestALaunch|TestNoGrant|TestNoTokenHeld|TestTheFlagSkips|TestAFailedGrant|TestTheGrantCarries|TestTheLaunchSays|TestAServiceAccountLaunch|TestEveryRunReachesTheService|TestProjectJob|TestSharedJob|TestReviewOnAProfileJob|TestSlipIDNotInTaskFile|TestRunTitle' -count=1`.
- Red step: with the direct path off, a fixture launch starts no execution.
- Depends on: C-launch (the request's shape); CL1 (the route call it fakes).
- Commit: `test(run): one fake credentials service for every launch test`.
- Reviewer tier: standard.

### CL2b: the ticket-ask pins become request pins
- Acceptance:
  - The tests that pinned the launcher's ticket ask now pin the route's request: the same identity facts, the
    attempt and `resumes`.
  - By grep, these are the five files below. Any other file that breaks when the direct path is switched off locally
    joins this task, or a CL2c of at most five files.
- Files: `internal/cli/launch_identity_test.go`, `internal/cli/launch_identity_e2e_test.go`,
  `internal/cli/launch_budget_test.go`, `internal/cli/orchestrator_serve_resume_test.go`,
  `internal/cli/pause_end_to_end_test.go`.
- Tests: the files' own.
- Command: `go test ./internal/cli/ -run 'TestLaunch|TestNotServed|TestResident|TestTicket|TestTheLauncher|TestPolicyExists|TestTheTicket|TestPrecheck|TestRunAttempts|TestNoBudgetCheck|TestPauseEndToEnd|TestABudget|TestBackendWithoutSigner|TestAFailedAsk|TestProxiedRepoPolicyInput|TestProxySince|TestOlderCLI' -count=1`
  (it matches every test of the five files on `origin/main`).
- Red step: a test still reads `ticketAsks` and finds none.
- Depends on: CL2a (the fake that records the request).
- Commit: `test(run): pin the launch's request, not a ticket ask`.
- Reviewer tier: standard.

### CL3: the direct path goes
- Acceptance:
  - `launchRun` never calls `env.be.Launch` for Cloud Run, and no longer asks for a ticket.
  - `credentialsServiceLaunchEnv` stays: `launch_batch.go`, `launch_identity.go` and two other places in `run.go`
    call it, and `docs_check96_test.go` pins it. Only its use on the Cloud Run launch path goes.
  - `catalogDockerOn`'s refusal before the POST stays.
  - The CLI's `slipIDUsable` becomes `creds.SlipIDUsable` (SV1).
  - With no service URL, a 404 or "not served", the launch is refused at once with `this installation can't take
    launches yet: run fugaro update`. It drops the claim and starts nothing (O2, D4611).
  - Cloud Batch keeps `env.be.Launch`.
- Files: `internal/cli/run.go`, `internal/cli/launch_route.go`, `internal/cli/launch_route_test.go`.
- Tests: `TestLaunchWithoutRouteIsRefused`, `TestLaunchRefusalLineIsShort`,
  `TestLaunchRunNeverCallsTheBackendForCloudRun`, and the existing `TestABatchLaunch*`, `TestTheJobIsRegistered*` and
  Docs tests.
- Command: `go test ./internal/cli/ -run 'TestLaunch|TestRun|TestABatchLaunch|TestTheJobIsRegistered|Docs' -count=1`.
- Red step: a launch against a 404 route still starts an execution.
- Depends on: I-launch (the route proven end to end); CL2a, CL2b (the tests that would break).
- **Owner gate:** Check 1451 must PASS first. It runs on a build of `main` after I-launch and TF1, with `fugaro update`
  from that build. If it finds the caller needs `actAs` (U1), TF1's fallback binding lands before CL3. The graph
  format has no owner gate, so this gate is stated here only.
- Commit: `feat(run): no launch starts a Cloud Run job but the credentials service (O2)`.
- Reviewer tier: opus.

### TF1: the service may start each profile job
- Acceptance:
  - `modules/profilejob` binds `fugaroJobRunner` (a literal role path) to `launch_member` when that is not empty.
  - No extra `depends_on`: the root already calls the module with `depends_on = [module.installation]`, which
    creates `fugaroJobRunner`.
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
    that binding. Its `setIamPolicy` carries the etag of the `getIamPolicy` it edited, and a conflict re-reads once
    and then warns.
  - It prints D4613's line when it removed any, and nothing when there was none.
  - A read it cannot make is a warning naming the job, never a refusal.
  - v0.44.0 ships the `gcloud` line (U6, settled), so the task is needed.
- Files: `internal/infra/job_runner_cleanup.go` (new), `internal/infra/job_runner_cleanup_test.go` (new),
  `internal/cli/init_stages.go`.
- Tests: `TestCleanupSendsTheEtagItRead`, `TestCleanupTouchesOnlyTheOrchestratorRow`, `TestCleanupIsQuietWhenThereIsNone`,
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
  - `launch_stub.go` is deleted, `LaunchEnvFor` is SV2's, and CL2a's fake route builds the env with it.
  - One end-to-end test drives `launchRun` → the real route handler → the fake backend, and covers the following:
    - the stored task has a title;
    - the request's fields are checked;
    - the execution carries `FUGARO_RUN`, a ticket and the slip;
    - `launch.json` is written;
    - a second POST starts nothing;
    - a refused launch starts nothing;
    - doctor's probe is answered by the real route.
- Files: `internal/credsvc/launch_stub.go` (deleted), `internal/cli/launch_route_e2e_test.go` (new),
  `internal/cli/cloud_test.go` (the fake's builder).
- Tests: `TestLaunchEndToEnd`, `TestLaunchEndToEndTwice`, `TestLaunchEndToEndRefused`, `TestDoctorProbeEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestLaunchEndToEnd|TestDoctorProbeEndToEnd' -count=1 && go test ./internal/credsvc/ -count=1`.
- Red step: the stub answers "not served" and the launch is refused.
- Depends on: SV2, CL1, CL2a, DR1.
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
- Depends on: CL3, TF1 (they describe the result).
- Commit: `docs(launch): the credentials service starts profile jobs (D4620)`.
- Reviewer tier: light.

### DOC2: SECURITY.md and the release notes
- Acceptance:
  - `SECURITY.md` says what is true of the ticket. The launch route mints it in the service. The ticket route stays
    open to launchers, because Batch launches use it. Anyone with `run.executions.get` can read a Cloud Run ticket
    off the execution until the run claims it, as today (F3).
  - It states D4616's blast radius, the accepted exposure of a launcher launching another's stored task, the launcher's reach (D4615), that a CLI ahead of `fugaro update`
    cannot launch (O2), and that Batch launches are out of scope (O3).
  - The website page is regenerated with `go run ./internal/clidoc`.
  - The release notes' `### For operators` is "run `fugaro update`".
- Files: `SECURITY.md`, `website/content/security.md` (generated), `docs/releases/vX.Y.Z.md`.
- Command: `go test ./internal/cli/ -run 'Docs|TestWebsiteSecurity' -count=1`.
- Depends on: CL3, TF1.
- Commit: `docs(security): the credentials service holds the right to start profile jobs (D4616)`.
- Reviewer tier: opus (`SECURITY.md`).

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | C-launch, SV1, SVM, TF1, TF2, UP1, DR2 (SV1 starts only after C-launch merges) |
| L1 | SV2, CL1, DR1 |
| L2 | CL2a |
| L3 | CL2b, I-launch |
| L4 | CL3, after the owner's Check 1451 |
| L5 | DOC1, DOC2 |

**Critical path:** C-launch → CL1 → CL2a → CL2b → CL3 → DOC1, six levels. O2 made it longer: the direct path can go
only after the launch tests stop depending on it and Check 1451 passes.

### Dependencies broken

- **CL1 → SV2**, **DR1 → SV2** and **CL2a → SV2**, broken by C-launch (integration I-launch). The launcher, doctor
  and the test seam need the route's types, not the handler. The seam builds the env with the CLI's own builders
  until I-launch switches it to `LaunchEnvFor`.

`fugaro plan graph` reads the graph with no refusal: 3 edges broken, 10 kept, 3 tasks added. The critical path goes
from 7 tasks (weight 9.5) to 6 (weight 6.5), and the bottleneck is C-launch.

### Dependencies kept

- **CL1, DR1 → C-launch**: the wire and the probe's shape. SV1, the provider, has no edge (see its task).
- **SV2 → SV1**: the same handler. SV2 continues the launch SV1 validated, which is behaviour, not an interface.
  **SV2 → SVM**: the mark.
- **SV1 → C-launch** is kept in prose only, because the graph refuses the edge (see SV1). SVM uses nothing of
  C-launch's, so it has no edge.
- **CL2a → CL1**: it fakes the route call CL1 makes. **CL2b → CL2a**: the fake records the request.
- **I-launch → SV2, CL1, CL2a, DR1**: it joins them.
- **CL3 → I-launch, CL2a, CL2b**: the route must be proven end to end, and the tests moved, before the direct path
  goes. The owner's Check 1451 also gates CL3 (stated in prose; the graph has no owner gate).
- **DOC1, DOC2 → CL3, TF1**: they describe the result.

### Contract changes anticipated

- **R-launch-fields**: the request gains a field if U3 finds the service cannot read the provider-keys marker. Raised
  by SV2; it reaches CL1, CL2a and I-launch.

### Considered and declined

- `launch-ask.json`, a second stored object for the launch fields: withdrawn by O1.
- The launch mark as a field of `identitywire.Record`: refused, because a strict reader one release behind would fail
  on it (D4609).
- A retry loop on Cloud Run's 403: one final refusal with a fixed reason instead (D4610).
- TF1's `depends_on` on the role: redundant, because the module call already depends on `module.installation`.
- Batch launches through the service: O3. Follow-up: decide whether Batch launches go through the service, in their
  own spec.
- Removing permissions from `fugaroLauncher`: the CLI still uses every one of them (F17).

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/identitywire/launch.go`, `wire.go`, `docs/job-launch-grant/contract-launch.md` | C-launch (L0) |
| `internal/credsvc/launch_stub.go` | C-launch (L0, creates), I-launch (L3, deletes) |
| `internal/credsvc/launch.go`, `launch_test.go`, `auth.go`, `slip.go`, `internal/creds/slipid.go` | SV1 (L0) |
| `internal/credsvc/server.go` | SV1 (L0), SV2 (L1) |
| `internal/credsvc/identity_ticket.go` | SVM (L0), SV2 (L1) |
| `internal/credsvc/launch_mark.go`, `launch_mark_test.go`, `identity_record.go`, `identity_record_test.go` | SVM (L0) |
| `internal/credsvc/launch_start.go`, `launch_start_test.go`, `internal/cli/credentials_serve.go` | SV2 (L1) |
| `internal/cli/run.go`, `launch_route.go`, `launch_route_test.go` | CL1 (L1), CL3 (L4) |
| `internal/cli/cloud_test.go` | CL2a (L2), I-launch (L3) |
| `internal/cli/main_test.go` | CL2a (L2) |
| `internal/cli/launch_identity_test.go`, `launch_identity_e2e_test.go`, `launch_budget_test.go`, `orchestrator_serve_resume_test.go`, `pause_end_to_end_test.go` | CL2b (L3) |
| `deploy/terraform/gcp/modules/profilejob/*`, `roots/installation/main.tf`, `terraform_test.go`, `installation.tftest.hcl`, golden plans | TF1 (L0) |
| `internal/infra/tf/cover.go`, `cover_test.go`, `modules/installation/iam.tf`, `orchestrator.tf` | TF2 (L0) |
| `internal/infra/job_runner_cleanup*.go`, `internal/cli/init_stages.go` | UP1 (L0) |
| `internal/cli/doctor_launcher.go`, `doctor_launcher_test.go`, `doctor.go` | DR1 (L1) |
| `internal/cli/doctor_orchestrator_identity*.go` | DR2 (L0) |
| `internal/cli/launch_route_e2e_test.go` | I-launch (L3) |
| `docs/design/v1.md`, `always-on-orchestrator.md`, `docs/gcp-live-checklist.md` | DOC1 (L5) |
| `SECURITY.md`, `website/content/security.md`, release notes | DOC2 (L5) |

No level holds two writers of one file.

## Checks

- **Check 1451** (owner-run, gates CL3): on a build of `main` after I-launch and TF1, with `fugaro update` from that
  build, a launcher who is not an owner runs `fugaro run
  --title "check 1451" --task-file <brief>`. The run starts, `fugaro doctor` shows `launch-route` admitted, and the
  first launch after an update that added a profile job also starts (U1, U2). If it finds the caller needs `actAs`,
  the fallback is `roles/iam.serviceAccountUser` for the service's account on `fugaro-profile-job`, added to TF1's
  module before CL3.
- **Check 1452** (owner-run): the resident orchestrator starts a queued attempt with no hand grant on any job, and
  `fugaro doctor`'s `orchestrator-identity` shows no extra row.

## After deploy

Nothing beyond `fugaro update` (D4613). DOC2 writes it under `### For operators`.

## Cost

Sixteen tasks. Eleven of them have an opus reviewer, and five of those (C-launch, SV1, SVM, SV2, TF1) also get an
independent review. None is launched until
the owner approves it.
