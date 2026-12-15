# Implementation plan: more fixes after 0.41.0

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4240: a finished run's lease is freed lazily, by the service, when a refusal is only about leases (B2).
- D4241: a lease hold is named in the cause, never as a new wire reason (B2).
- D4242: a lease-only wait no longer than the lease TTL is waited out in the job (B2).
- D4243: a pause with no pull request resumes from its branch and stored task (C1, C2, C3).
- D4248: the lease release covers the installation scope only (B2).
- D4247: a lease-only wait is waited out in the job once per stage, then the run pauses (B2).
- D4244–D4246 are resolutions: A1, C4, C5. D4244 was amended after review: the stamp is the entry whose image the job runs, and empty only on the base image.

## Conventions

- `CLAUDE.md`, `.claude/rules/credentials-service.md` (B1, B2, C4), `.claude/rules/terraform.md` (A1) and `.claude/rules/tests.md`. A new test file in an opted-in package carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`. **Ask first:** a change to a wire or JSON field's meaning. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a credential value in a log, cause or test, or a new reason in `creds`' tried list (D4241).
- Rigor is `pro`. The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- A lease is only ever dropped for a run whose outcome is written (B2). A live run's lease is never touched, and a failed outcome read keeps the lease (fail closed). Pinned by `TestLeaseOfALiveRunIsKept` and `TestLeaseKeptWhenOutcomeUnreadable`.
- The cause names a run id and a time, never a credential value (B2's `TestHeldCauseNamesNoValue`).
- The resident tick resumes nothing while the budget switch is on or unreadable, or the database clock is unreadable (C4's `TestResidentResumeStopsOnTheSwitch`).
- A resume of a pause that has a pull request behaves exactly as today (C2, C3: `TestResumeWithPRUnchanged`).
- The stamp reaches a profile job only from the deploy, and only for the entry whose image it runs: a job on the base image carries both names empty (A1's `TestProfileJobOnTheBaseImageCarriesNoStamp`).
- A live holder's lease cannot hold a run in the job for ever: one lease-only wait per stage, then a pause (B2's `TestLeaseWaitOncePerStage`, `TestLeaseWaitWithARenewingHolder`).

## Slices and tasks

### Slice A: `image-stamp`

#### A1: a profile job whose image the catalog chose carries that entry's stamp, under both names
- Acceptance: each job `ProfileJobs` returns has its own `Env` copy. It holds `FUGARO_IMAGE_NAME` and `FUGARO_IMAGE_ENTRY` set to the name of the catalog entry whose image the job runs, which is the entry the job image selection chose (a mapped entry missing from the catalog or built from source runs the catalog's default entry, and carries that name); both are written empty only where the job runs the base image, as spec.go does. The shared map is not mutated. The v0.42.0 notes' `### For operators` says "run `fugaro update`". The stale comment in `internal/runner/isolation.go` (`egressEntry`) is corrected.
- Files: `internal/infra/profilejobs.go`, `internal/infra/profilejobs_test.go`, `internal/runner/isolation.go` (comment), `docs/releases/v0.42.0.md`, and the goldens `internal/infra/testdata/installation-{accounts,budget,budget-job,coordinator,eu,viewers}.tfvars.json` and the seven plan goldens `internal/infra/tf/testdata/golden/installation{,-accounts,-adopt,-coordinator,-eu,-managed,-viewers}.plan.json`, regenerated with `scripts/gen-golden-plans.sh` (terraform, jq and the google provider in the plugin cache, per `.claude/rules/terraform.md`; the tfvars goldens with each test's `-update`); each differs in the stamp's key, so they are one change, not thirteen. `internal/infra/jobsurvivors.go` is in it too: `projectJobImage` returns the selection's entry beside the image.
- Interfaces: consumes `ProfileJob.Entry` and what `profileJobImages` decided; produces the job `Env` the tfvars carry. `profileJobImages` returns, beside each image, the entry that selection chose (empty for the base image).
- Tests: `TestProfileJobsCarryTheEntryStamp`, `TestProfileJobFallbackStampsTheDefaultEntry` (a mapped entry missing from the catalog or source-built, with a prebuilt default: the default's name), `TestProfileJobOnTheBaseImageCarriesNoStamp` (the `base` job with no catalog), `TestProfileJobsShareNoEnvMap`, and the golden tests that read the six fixtures (`firebase_test.go`, `projectjobs_test.go`) and the terraform-tagged ones.
- Command: `go test ./internal/infra/ -run 'TestProfileJob|Tfvars|TestInstallation|TestProjectJobs' -count=1` and `go test -tags terraform ./internal/infra/tf/ -run Golden -count=1`.
- Red step: `TestProfileJobsCarryTheEntryStamp` fails today: the env holds neither name.
- Depends on: none.
- Commit: `infra: profile jobs carry their catalog entry's stamp (#5512)`
- Reviewer tier: opus with an independent review (the agent's environment: F6).
- Run as: a local agent (the owner, 2026-12-15): the plan goldens need terraform, jq and the google provider, which a cloud run may not have.

#### A2: doctor names a catalog-backed profile job with no stamp
- Acceptance: a profile job (`LabelEntry`) whose stamp keys are **absent** (deployed before A1) gets a warning saying its image's variables are dropped and the fix (`fugaro update`); a job whose keys are present and empty reads as an info line saying it runs the installation's base image; a stamped one reads as today; the base-image sentence is kept only for a job with no entry label.
- Files: `internal/cli/doctor_imageenv.go`, `internal/cli/doctor_imageenv_test.go`.
- Interfaces: reads the job's labels and env as `doctorImageEnvCheck` does.
- Tests: `TestDoctorImageEnvWarnsOnAnUnstampedProfileJob`, `TestDoctorImageEnvStampedProfileJob`, `TestDoctorImageEnvBaseImageProfileJobIsInfo`, `TestDoctorImageEnvBaseImageSentenceUnchanged`.
- Command: `go test ./internal/cli/ -run 'TestDoctorImageEnv' -count=1`
- Red step: the first test fails today: the job is reported as an info line "runs the installation's base image".
- Depends on: none (it reads the live job, not A1's code).
- Commit: `doctor: an unstamped catalog profile job says its image variables are dropped (#5512)`
- Reviewer tier: standard.

### Slice B: `lease-release`

#### B1: a selection says when the wait is only leases, and whose
- Acceptance: `ExhaustedUntil` carries `LeaseOnly` (every hold on the earliest credential is a lease and no mark stands) and `Holders` (the leases that hold it); both are zero for any other wait, so every existing answer is unchanged.
- Files: `internal/creds/errors.go`, `internal/creds/select.go`, `internal/creds/select_lease_test.go` (new).
- Interfaces: produces the two fields B2 reads; consumes `earliest`, `SlotFrees`, `Marks`.
- Tests: `TestLeaseOnlyWaitIsReported`, `TestMarkAndLeaseIsNotLeaseOnly`, `TestHoldersNamedForTheEarliestCredential`.
- Command: `go test ./internal/creds/ -run 'TestLeaseOnly|TestMarkAndLease|TestHolders' -count=1`
- Red step: the tests fail to compile, then fail on the zero value.
- Depends on: none.
- Commit: `creds: an exhausted answer says when only leases hold the credential (#5516)`
- Reviewer tier: opus with an independent review (credentials).

#### B2: the service frees ended runs' leases, names a lease hold and waits it out in the job
- Acceptance: (1) on an `ExhaustedUntil` with `LeaseOnly`, the service reads each holder's outcome, drops the lease of every ended one and selects once more; the second selection's answer is the call's. (2) `/pause` drops the pausing run's own lease. (3) A lease-only hold is not added to `considered` (the cause's "tried:" tail and the log), and the cause reads `<credential>: held by run <short id> until <time>`; the wire's `Tried` list is unchanged. (4) `pauseAction` waits in the job when the wait is lease-only and no longer than the lease TTL, whatever `wait_in_job` is, once per run and stage (an in-memory record like `pauseBook`); the second lease-only wait in that stage is decided as today (pause, or the halts `pauseAction` already has). A usage-limit wait decides as before. (5) Only an "ended" answer drops a lease; a read error or a bad run id keeps it. The ended check is `Server.ticketRunEnded`, not a second scan. The stale comment in `internal/creds/leases.go` ("owed to C1.10") is corrected.
- Files: `internal/credsvc/cascade.go`, `internal/credsvc/pause.go`, `internal/credsvc/why.go`, `internal/credsvc/leaserelease.go` (new), `internal/credsvc/cascade_lease_test.go` (new), `internal/credsvc/pause_lease_test.go` (new), `internal/creds/leases.go` (comment).
- Interfaces: consumes B1's `LeaseOnly` and `Holders`, `Outcomes.OutcomeExists`, `forgetRun`'s lease path; produces the answer and the decision. The release is the installation scope's only (F27, D4248): an optional release capability on the installation's store, which a workspace store does not implement.
- Tests: `TestLeaseOfAFinishedRunDoesNotBlockTheNext`, `TestLeaseOfALiveRunIsKept`, `TestLeaseKeptWhenOutcomeUnreadable` (including a bad run id), `TestPauseRouteDropsTheRunsLease`, `TestHeldCauseNamesTheHolder`, `TestHeldCauseNamesNoValue`, `TestLeaseHoldNotInConsidered`, `TestLeaseWaitOncePerStage`, `TestLeaseWaitWithARenewingHolder`, `TestLeaseOnlyWaitUnderTheTTLWaitsInJob`, `TestLeaseOnlyWaitOverTheTTLPauses` (a hand-built lease: a real one is at most the TTL away), `TestUsageLimitWaitStillPauses`.
- Command: `go test ./internal/credsvc/ -run 'TestLease|TestHeldCause|TestPauseRouteDrops|TestUsageLimitWait' -count=1`
- Red step: `TestLeaseOfAFinishedRunDoesNotBlockTheNext` fails today: run B is refused until A's lease lapses.
- Depends on: B1 (it reads the fields B1 computes; the contract that would separate them costs more than B1's one unit).
- Commit: `credsvc: a finished run frees its slot, and a lease hold says so (#5516)`
- Reviewer tier: opus with a mandatory independent review (credentials service, a write path).

### Slice C: `resident-resume`

#### C1: a resume task needs no pull request
- Acceptance: `task.Validate` accepts `resumes` with `branch` and `previous_run` and no `pr`, in both rules that refuse it today (`resumes needs branch, pr and previous_run` and `branch, pr and previous_run must be set together`); it still requires `previous_run == resumes` and refuses `resumes` without a branch, and a follow-up that is not a resume still needs all three; a task with `pr` validates as before.
- Files: `internal/task/task.go`, `internal/task/resume_nopr_test.go` (new).
- Interfaces: produces the task shape C2 runs and C3 writes.
- Tests: `TestResumeTaskWithoutPR`, `TestResumeTaskStillNeedsBranchAndPrevious`, `TestNonResumeFollowUpStillNeedsPR`, `TestResumeTaskWithPRUnchanged`.
- Command: `go test ./internal/task/ -run 'TestResumeTask|TestNonResumeFollowUp' -count=1`
- Red step: `TestResumeTaskWithoutPR` fails today with "branch, pr and previous_run must be set together".
- Depends on: none.
- Commit: `task: a resumed run may have no pull request yet (#5519)`
- Reviewer tier: standard.

#### C2: a resumed run with no pull request continues from the branch and opens it
- Acceptance: a run whose task has `resumes` and no `pr` restores the paused run's session, starts on the branch only when its head is the pause record's checkpoint (as `prepareResume` already requires), continues the resumed stage, and opens the pull request at its first push, as a first run does; checkpoints and the early draft stay off for it as they are for any follow-up. With a `pr` it behaves as today. `TestResumeNoPRIdentityMayOpenItsPR` pins that the proxy admits the create from the inherited `fb` (F26). A resume that fails at bootstrap on an image that predates C1 leaves its grant spent (F23); the PR says so.
- Files: `internal/runner/followup.go`, `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/runner/promote.go`, `internal/runner/resume_nopr_test.go` (new), `internal/gitproxy/rules_resume_test.go` (new). `prepareResume` is in `session.go`; `r.follow` is read in about twenty runner files. A touch of `session.go`, `checkpoint.go`, `diffbase.go`, `handback_part.go`, `halt.go` or `refused.go` beyond a line each means the task is two: split it at that point.
- Interfaces: consumes C1's task shape and the pause record's `Checkpoint`.
- Tests: `TestResumeNoPROpensItAtFirstPush`, `TestResumeNoPRStartsOnTheCheckpoint`, `TestResumeNoPRKeepsCheckpointsOff`, `TestResumeNoPRIdentityMayOpenItsPR` (in `internal/gitproxy`, run with `go test ./internal/gitproxy/ -run TestResumeNoPR`), `TestResumeWithPRUnchanged`. Runner tests need a longer timeout: name them, never the package.
- Command: `go test -timeout 20m ./internal/runner/ -run 'TestResumeNoPR|TestResumeWithPR' -count=1`
- Red step: `TestResumeNoPROpensItAtFirstPush` fails today: the task is refused or the run assumes a pull request.
- Depends on: C1 (the task must validate).
- Commit: `runner: a resume with no pull request opens it at its first push (#5519)`
- Reviewer tier: standard.

#### C3: both resume launchers build the task without a pull request
- Acceptance: `fugaro resume` and `orchestratorPauseLauncher.Resume` share one builder (`resume_task.go`) and drop the "paused with no pull request" refusal; with no `pr` they write the branch from the record and leave `pr` unset.
- Files: `internal/cli/resume.go`, `internal/cli/orchestrator_pause.go`, `internal/cli/resume_task.go` (new), `internal/cli/resume_nopr_test.go` (new).
- Interfaces: consumes C1's task shape.
- Tests: `TestResumeBuildsATaskWithNoPR`, `TestOrchestratorResumeNoPR`, `TestResumeWithPRUnchanged` (cli).
- Command: `go test ./internal/cli/ -run 'TestResumeBuilds|TestOrchestratorResume|TestResume' -count=1`
- Red step: both resume tests fail today on the refusal text.
- Depends on: C1 (the stored task must validate).
- Commit: `resume: a pause with no pull request resumes from its branch (#5519)`
- Reviewer tier: standard.

#### C4: the resident tick resumes the pauses that are due
- Acceptance: `residentOrchestrator.tick` calls `orchestrator.ResidentResumes` after `carry`, under the same guards (clock, switch, caps); it builds the pause reader over the service's database and the run bucket of one `open` environment, with a nil PR-state reader, and the launcher with the resident identity; a refusal is one warning line and the pass goes on; the pass line gains a resumed count. The resident identity is already the orchestrator class a resume needs (F18); Check 1242 pins it.
- Files: `internal/cli/orchestrator_serve.go`, `internal/cli/orchestrator_serve_resume.go` (new), `internal/cli/orchestrator_serve_resume_test.go` (new).
- Interfaces: consumes `ResidentResumes`, `orchestratorPauseReader`, `orchestratorPauseLauncher` and `orchestratorWiring.open`; does not edit `orchestrator_pause.go` (C3's). The reader wants a `*rtdb.Client` and the service holds an `orchestratorStore`: the task takes the concrete client from the configuration or says why it cannot.
- Tests: `TestResidentTickResumesADuePause`, `TestResidentResumeStopsOnTheSwitch`, `TestResidentResumeStopsWhenTheClockIsUnreadable`, `TestResidentResumeRefusalIsOneWarning`.
- Command: `go test ./internal/cli/ -run 'TestResidentTick|TestResidentResume' -count=1`
- Red step: `TestResidentTickResumesADuePause` fails today: the tick carries and consumes only.
- Depends on: none.
- Commit: `orchestrator: the resident tick resumes due pauses (#5519)`
- Reviewer tier: opus with a mandatory independent review (the orchestrator's identity at the credentials service, and a spend).
- Owner-run: Check 1242, after C1–C4 are released and `fugaro update` has run.

#### C5: watch names a pause past its resume time
- Acceptance: a paused row whose `resume_at` has passed says so and names `fugaro resume <short id>`; a pause not yet due prints as today; `watch` writes nothing. First read: what `paused.go` prints (U2).
- Files: `internal/watch/paused.go`, `internal/watch/plain.go`, `internal/watch/paused_overdue_test.go` (new).
- Interfaces: reads `ResumeAt` as it is.
- Tests: `TestWatchNamesAnOverduePause`, `TestWatchDuePauseUnchanged`.
- Command: `go test ./internal/watch/ -run 'TestWatch.*Pause' -count=1`
- Red step: `TestWatchNamesAnOverduePause` fails today: nothing is named.
- Depends on: C3 (the command it names must work for a pause with no pull request).
- Commit: `watch: a pause past its resume time names the command (#5519)`
- Reviewer tier: standard.

## Parallel execution

Edges kept (each has the reason in the graph):
- B2 needs B1: it reads the lease-only answer B1 computes.
- C2 and C3 need C1: the stored task must pass validation.
- C5 needs C3: the line it prints names a command that must work.

Levels: **1** A1, A2, B1, C1, C4. **2** B2, C2, C3. **3** C5. The critical path by weight is C1, C2 (4.5 units of the sizes in the graph); by count, C1, C3, C5.

Edges broken: none. The pass found no edge that pays: B1 is one unit and a contract to separate it from B2 costs more; C1 is itself the contract for C2 and C3 (a validation rule of half a unit). The graph read reports no decoupling entries.

The estimate: the installed `fugaro plan graph` (0.41.2) prints the graph and the critical path and no estimate line, so none is quoted. Contract changes anticipated: none.

### Shared files

| File | Writer |
| --- | --- |
| `internal/infra/profilejobs.go`, `jobsurvivors.go`, six tfvars goldens, seven plan goldens | A1 |
| `internal/runner/isolation.go` (comment) | A1 |
| `docs/releases/v0.42.0.md` | A1 |
| `internal/cli/doctor_imageenv.go` | A2 |
| `internal/creds/errors.go`, `select.go` | B1 |
| `internal/creds/leases.go` (comment) | B2 |
| `internal/credsvc/cascade.go`, `pause.go`, `why.go` | B2 |
| `internal/task/task.go` | C1 |
| `internal/runner/followup.go`, `runner.go`, `prflow.go`, `promote.go` | C2 |
| `internal/cli/resume.go`, `orchestrator_pause.go` | C3 |
| `internal/cli/orchestrator_serve.go` | C4 |
| `internal/watch/paused.go`, `plain.go` | C5 |

No level holds two writers of one file.

## Checks the plan takes

Checks 1240, 1241 and 1242 (reconciliation). All owner-run, after the release and `fugaro update`; no agent runs any step.
- 1240: the owner launches a run on a catalog profile job and reads that the image's `ENV` reaches the test command.
- 1241: the owner launches two runs three minutes apart on one token and reads that the second starts.
- 1242: the owner reads a due pause resumed by the resident service, once with a pull request and once without.

## After-deploy steps

`fugaro update` only. A1's `### For operators` entry says so in v0.42.0's notes. B1, B2 and C4 deploy with the credentials service and the orchestrator service that `fugaro update` already redeploys; C2 reaches a job through the image rebuild.

## Considered and declined

- A runner release route and a shorter lease TTL (D4240).
- A `held` wire reason, and a higher `wait_in_job` default (D4241, D4242).
- Relaunching a no-PR pause as a new run, and never pausing a run with no pull request (D4243).
- Moving the `FUGARO_IMAGE_ENTRY` removal into this plan: it stays "the release after the rename" (D4067).
