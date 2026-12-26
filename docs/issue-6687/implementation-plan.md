# Implementation plan: a paused run is resumed even when a start fails

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **All seven tasks were approved by the owner on 2026-12-26**, built by local agents; T7's design was checked independently that day and its text corrected. D5180 to D5182 and D5188 to D5190 shaped the plan. It aims at 0.50.0 and does not hold that cut (D5182).

## Conventions

- Always: targeted tests by name; `//fugaro:labels` on a new test file in `internal/cli`; messages under 140 characters; `.claude/rules/credentials-service.md`.
- Ask first: any behaviour beyond D5180 to D5190.
- Never: a new wire field, a new wire type beyond the one refusal word `resume_refused` (F22), a version gate, a confirmation, a live call by an agent, a secret-shaped literal in a test.

## Review focus

- Two different runs never both hold one pause, whoever asks and in whatever order (T1).
- A retried run ID never yields two working executions (T4).
- The follow-up guard refuses while a resume may still be retried, and there is always a way out (T2 after T5).
- A context repository is signed only for the run the pause record names, from the paused run's own record, while `allow_repos` holds it, on both routes (T3, T7).
- A forged index entry or task resumes nothing the service would refuse, and launches no task the job wrote (T4).
- A run whose pause was cancelled never gets an identity, unless it had claimed one, and then the cancel says so (T5).

## Tasks

### T1: the run that holds a pause may ask again
- Acceptance: `RTDBStore.Resume` answers nil and writes nothing when `resumed_by` is already `by`. `resumeGrant` grants that run a slip under the same rules as the first time, for the orchestrator and for a launcher's own resume. Any other run still gets `StatusPauseAlreadyResumed`. A cancelled pause, one not yet due and another launcher's are refused before the holder is looked at.
- Files: `internal/creds/slips.go`, `internal/creds/slips_test.go`, `internal/credsvc/pause.go`, `internal/credsvc/pause_test.go`, `docs/model-credentials-routing/contract-pause.md` (the **Once** bullet).
- Reuses: `cas` and the existing refusal order.
- Interfaces: the grant's request and answer are unchanged.
- Tests: `TestAResumeIsGrantedAgainToItsOwnRun` (both routes), `TestAResumeIsSingleUse` (unchanged, passes), `TestARegrantRefusesACancelledPause` (a record built by hand until T5 makes the state real), `TestResumeMarkIsIdempotentForItsRun`.
- Command: `go test ./internal/creds/ -run 'TestResumeMark' -count=1 && go test ./internal/credsvc/ -run 'TestAResume|TestARegrant|TestOnlyTheOrchestrator|TestNoResume' -count=1`
- Red step: `TestAResumeIsGrantedAgainToItsOwnRun` gets the already-resumed status.
- Depends on: none.
- Commit: `fix(credsvc): the run that holds a pause may ask for it again (#6687)`
- Reviewer tier: opus with a mandatory independent review (it decides who may continue a person's run).

### T3: a resumed run is signed its paused run's context repositories
- Acceptance: on the launch route, a run that resumes another (the ask, the held slip or the task names a pause) is signed the paused run's recorded list under D5181's conditions, for the orchestrator's class and for a person's `fugaro resume`. A run the pause record does not name, a cancelled pause, an ask, slip and task that name different pauses, a task list wider than the record, an entry outside `allow_repos` or the person's viewer role, and a missing or unreadable record (U1) each refuse and start nothing: with `resume_refused` where the ask holds a slip, with `no_scope` where it holds none (F22). A resume with no context repositories is signed as today, with or without a grant. An orchestrator's attempt of its own record still gets none. The pinned commit never reaches the claim. The ticket route is unchanged.
- Files: `internal/credsvc/launch.go`, `internal/credsvc/launch_start.go`, `internal/identitywire/launch.go` (the word and its reason), `internal/identitywire/launch_test.go`, `internal/credsvc/launch_test.go`, `internal/credsvc/launch_start_test.go`, `internal/credsvc/identity_resume_test.go`, `docs/job-launch-grant/contract-launch.md` (the refusal words). Over five files: four are tests, two of which pin D3136's old answer; `TestLaunchResumeCarriesNoContextRepos` is rewritten.
- `identity_orchestrated.go` is not touched: its check serves both routes and cannot tell them apart. For an orchestrator's resume `launchAsk` passes no context list to `Scope.Check` and judges the recorded list itself, in one helper T7 reuses. A person's recorded list goes through `Scope.Check`.
- Reuses: `launchContextRepos`, `slipIsThisLaunchs`, `IssuanceStore.Get`, `pauseStore`, `Server.admits` (it knows Bitbucket project patterns).
- Interfaces: consumes `identitywire.Record.Claims.ContextRepos` of the paused run; produces `identitywire.LaunchResumeRefused = "resume_refused"` (T5) and `func (s *Server) resumedContext(ctx context.Context, caller IdentityCaller, slug, run, resumes string, asked []string) ([]string, error)` (T7).
- Tests: `TestAResumeCarriesItsPausedRunsContextRepos` (both classes), `TestAResumeMayNotAddAContextRepo` (both classes), `TestAContextResumeWithNoGrantIsRefused`, `TestAResumeWhoseTaskNamesAnotherPauseIsRefused` (another pause; none), `TestAResumeWithNoSlipKeepsTodaysWord`, `TestATicketAskWithResumesAndContextIsRefused` (until T7), `TestAResumeLosesARepoTheProjectDropped`, `TestAResumeWithNoRecordIsRefused`, `TestAnAttemptStillReadsNoContextRepo`.
- Command: `go test ./internal/credsvc/ -run 'TestAResume|TestAContextResume|TestAnAttempt|TestATicketAsk|TestLaunchResume|TestLaunchOrchestrator|TestOrchestrated' -count=1 && go test ./internal/identitywire/ -run Launch -count=1`
- Red step: `TestAResumeCarriesItsPausedRunsContextRepos` reads an empty claim.
- Depends on: none.
- Commit: `fix(credsvc): a resumed run keeps its context repositories (#6687)`
- Reviewer tier: opus with a mandatory independent review (it widens what the orchestrator's class is issued).

### T5: cancel ends a pause whose resumer never started
- Acceptance: D5188 as applied: refuse for a started or claimed holder and name it; else mark, then withdraw the unclaimed issuance record. The launch reads the pause again after `PutLaunch` and before it starts anything; one that is cancelled, missing or unreadable is refused and leaves no record. `RTDBStore.Cancel` returns the record it wrote, and the holder is taken from that. The ticket route's re-read is T7's; until then its grant still follows its record. A failed withdrawal says to run the command again, and a second cancel repeats it. Only the pause's launcher may cancel.
- Files: `internal/creds/slips.go`, `internal/creds/slips_test.go`, `internal/credsvc/pause_cancel.go`, `internal/credsvc/pause_cancel_test.go`, `internal/credsvc/identity_record.go` (withdraw an unclaimed record under its ETag), `internal/credsvc/launch_mark.go` (the method joins `LaunchMarks`, so `IssuanceStore` and its fakes stand), `internal/credsvc/launch_start.go`, `internal/cli/launch_route_e2e_test.go` ("the orchestrator's resume" plants no pause record today), `internal/credsvc/launch_start_test.go`, `docs/model-credentials-routing/contract-pause.md` ("Cancelling"). Over five files: the mark, the withdrawal and the launch that honours them must land together.
- Reuses: `RTDBStore.Cancel`, `GetLaunchMark`, the store's `update`.
- Interfaces: consumes `identitywire.LaunchResumeRefused` (T3). The cancel's request and answer types are unchanged; the run that is going is named in the message.
- Tests: `TestCancelEndsAPauseWhoseResumerNeverStarted` (no record; an unclaimed one; an `ambiguous` mark), `TestCancelNamesTheResumerThatIsGoing` (`started`; claimed), `TestALaunchOfACancelledPauseStartsNothing`, `TestAWithdrawnIdentityCannotBeClaimed`, `TestCancelAgainFinishesAFailedWithdrawal`, `TestCancelAndLaunchInEveryOrder` (driven step by step against grant, launch and identity claim, with a grant between the cancel's read and its mark).
- Command: `go test ./internal/creds/ -run 'TestCancel|TestResumeMark' -count=1 && go test ./internal/credsvc/ -run 'TestCancel|TestACancel|TestOnlyTheLauncherCancels|TestThePauseCancel|TestALaunchOfACancelled|TestAWithdrawn|TestAResume' -count=1 && go test ./internal/cli/ -run TestLaunchEndToEndShapes -count=1`
- Red step: `TestCancelEndsAPauseWhoseResumerNeverStarted` is refused as already resumed.
- Depends on: T1 (both write `internal/creds/slips.go`) and T3 (the refusal word, and `launch_start.go`).
- Commit: `fix(credsvc): cancel ends a pause whose resumer never started (#6687)`
- Reviewer tier: opus with a mandatory independent review.

### T2: a pause counts as resumed once its resumer started
- Acceptance: one shared rule (D5184) answers for `resumersOf`, the daemon's `resumedBy`, the resumer map of `runs ls` and `watch`: a launch record, a result or a cancel marker. With a resumer that has only a task: `pause-overdue` reports the pause, `fugaro run --pr N` and the duplicate guard refuse, `runs ls` and `watch --json` carry no `resumed_by`. A missing resumer task prints no warning. The launch record is read first and the result only when it is absent, so a resumed pause costs one more read.
- Files: `internal/cli/runs_prstate.go`, `internal/cli/runs.go`, `internal/cli/watch_queued.go`, `internal/cli/orchestrator_pause.go`, their tests `internal/cli/runs_prstate_test.go`, `internal/cli/watch_queued_test.go`, `internal/cli/orchestrator_pause_test.go`, `internal/cli/doctor_pause_test.go`, `internal/cli/update_in_flight_test.go` (the last two plant a resumer with a task alone), `internal/cli/followup.go` (`resolvePR`'s refusal names `fugaro cancel`), `console/docs/json-contract.md` (`resumed_by`, twice). Over five files: four readers must change together or they disagree.
- Reuses: `recordedLaunch`, the inputs `readRun` already holds.
- Interfaces: produces the shared rule T4 uses; no JSON field is added or changes meaning.
- Tests: `TestAnUnstartedResumerLeavesThePauseStanding` (one case per reader), `TestAFollowUpIsRefusedWhileAResumeIsUnstarted`, `TestACancelledResumerEndsThePause`, `TestThePauseReadIsOnePassAndNotOneWindowScanPerPause` (its count updated).
- Command: `go test ./internal/cli/ -run 'TestAnUnstartedResumer|TestAFollowUpIsRefusedWhile|TestACancelledResumer|TestAPause|TestThePauseRead|TestDoctorNamesAPause|TestUpdateLeaves|TestUpdateCountsPausedRuns|Docs' -count=1 && go test ./internal/watch/ -run Paus -count=1`
- Red step: `TestAFollowUpIsRefusedWhileAResumeIsUnstarted` admits the follow-up.
- Depends on: T5, for its behaviour: once the guards refuse a follow-up beside an unstarted resume, `fugaro cancel` must already be a way out.
- Commit: `fix(runs): a pause is resumed once its resumer started (#6687)`
- Reviewer tier: opus.

### T4: a failed resume is retried as the same run
- Acceptance: the daemon and `fugaro resume` share one helper that writes the index entry before the grant, reads it back and uses the run it names (D5183). The task is derived again each time. `createTask`'s repeat check compares it with a stored one, all but `project_layer`, `skills`, `run_branch` and `cli_version`, which it adopts as for any retry; any other difference starts nothing. After a start that failed, was lost, or was cut after the grant, the next tick starts that run, once. While its claim is live, or where the service answers `launched`, the tick starts nothing and prints nothing (D5185); `fugaro resume` prints one line, that the run was already launched, and names it. If the entry cannot be written, read back or used, nothing is asked for and one line says so. A refused launch no longer deletes a resume's `task.json`: two launchers may share it, and T2 makes an unstarted one harmless. The claim this launch holds is still released.
- Files: `internal/cli/orchestrator_pause.go`, `internal/cli/orchestrator_pause_test.go`, `internal/cli/resume.go`, `internal/cli/resume_test.go`, `internal/runstore/resumeindex.go` (comments: the entry now precedes the launch), `schemas/resume-index.schema.json` (its two sentences that say "launched"), `internal/cli/run.go` (`launchRun`'s clean-up), `internal/cli/orchestrator_sweep_test.go`, `internal/cli/launch_route.go` and `internal/cli/launch_route_test.go` (`routeRefusalErr` keeps the refusal's word, F23). Over five files: the two commands share the helper, and the word is what makes `launched` quiet.
- Reuses: `runstore.PutResumeIndex`, `runstore.ReadResumeIndex`, `resumeTask`, `createTask`'s repeat check, `existingLaunch`, `launchRun`'s claim.
- Interfaces: consumes T2's rule. It relies on T1 in production; its tests drive a fake that grants the holder again.
- Tests: `TestAFailedResumeIsRetriedAsTheSameRun` (a refusal, a 503, a cut after the grant), `TestTwoCallersResumeAsOneRun`, `TestARefusedResumeKeepsItsTask`, `TestAStartedResumeIsNotStartedAgain`, `TestALiveClaimHoldsTheRetryQuietly`, `TestAForgedIndexEntryStartsNothing`, `TestAForgedTaskIsNotLaunched`, `TestAnUnreadableIndexEntryAsksForNothing`, `TestResumeByHandRetriesItsOwnRun`. `TestAResumesTaskOutlivesAnotherLaunchsClaim` and `TestARefusedResumeLeavesThePauseResumable` are rewritten: the task stays, the claim goes, the pause still reads as unresumed.
- Command: `go test ./internal/cli/ -run 'TestAFailedResume|TestAResumesTask|TestCutLaunch|TestTwoCallers|TestAStartedResume|TestALiveClaim|TestAForged|TestAnUnreadableIndex|TestResume|TestARefusedResume|TestAPause|TestLaconic|TestMessagesAreLaconic' -count=1 && go test ./internal/runstore/ -run ResumeIndex -count=1`
- Red step: `TestAFailedResumeIsRetriedAsTheSameRun` sees a second run ID.
- Depends on: T2, for its behaviour (without it a kept task reads as resumed and is never retried) and for `orchestrator_pause.go`. It must not ship without T1.
- Commit: `fix(orchestrator): retry a failed resume as the same run (#6687)`
- Reviewer tier: opus with a mandatory independent review.

### T7: the same on Batch and local Docker
- Acceptance: a resume whose task lists context repositories, started through a ticket, takes the launch claim, then its grant, then its ticket; any refusal (a failed ask too) releases the claim and starts nothing. `placeLocally` stays before the claim: an image pull must not eat the hold. The asks run after the checks that follow the claim and before `lctx` is created.
  - Its ask names `resumes` and the task's list, a person's too. The service admits `resumes` from a person only when the pause's launcher is that person (the principal, not the address) and `resumed_by` is this run; a service account stays refused.
  - It signs what `resumedContext` answers for the asked list. For the orchestrator `Scope.Check` gets a copy of the ask with no list, as T3 does. An orchestrator's ask with no list is signed as today, unless the paused run's record holds one: then it is refused (a 0.49.0 daemon).
  - After writing the record, an ask that names `resumes` reads the pause again; one cancelled, missing or unreadable is refused, and the record is withdrawn only while its `TicketHash` is this ask's.
  - A refusal is `identity_refused` with its reason, which the CLI prints on Batch too; a failed read is a 503. A Batch registration refused after a resume says the pause may have been cancelled.
  - A local placement refused after the grant falls back to the cloud with a second grant for the same run.
  - A resume with no context repositories also takes the claim first, then its ticket, then its grant, and asks as today: the grant comes last and refuses a cancelled pause. Every launch that is not a resume keeps today's order and ask.
- Files: `internal/cli/run.go`, `internal/cli/launch_identity.go`, `internal/cli/launch_batch.go`, `internal/cli/launch_identity_test.go`, `internal/cli/placement_e2e_test.go` (the fallback test's rig), `internal/credsvc/identity_ticket.go`, `internal/credsvc/identity_config.go` (the caller's principal), `internal/credsvc/identity_callers.go`, `internal/credsvc/identity_resume_test.go`, `internal/identitywire/wire.go` (two comments). Over five files: three are tests, and the order, the ask and its check are only safe together.
- Reuses: `resumedContext` (T3), T5's withdrawal and re-read, `launchSlipEnv`, `launchTicketFor`, `takeClaim`.
- Interfaces: `identitywire.TicketRequest.Resumes` exists; no wire field is added. `IdentityCaller` gains the principal `VerifyLauncher` already answers.
- Tests: `TestATicketResumeClaimsThenAsksItsGrantFirst`, `TestTwoTicketLaunchersOfOneResumeStartOneRun` (with context repositories and without), `TestACancelledPlainResumeStartsNothingOnATicket`, `TestAPersonsTicketMayNameTheirResume`, `TestAPersonsTicketMayNotNameAnothersPause`, `TestATicketResumeIsSignedTheRecordedList`, `TestATicketResumeWithNoListIsRefusedWhereTheRecordHasOne`, `TestATicketOfACancelledPauseIsRefused` (and keeps a newer ask's record), `TestALocalRefusalAfterTheGrantFallsBack`. `TestTicketRefusesAResumeOfAnotherClassOrShape` is rewritten for a person; T3's `TestATicketAskWithResumesAndContextIsRefused` is replaced by `TestATicketResumeMayNotAddAContextRepo` (both classes).
- Command: `go test ./internal/cli/ -run 'TestATicketResume|TestACancelledPlainResume|TestTwoTicketLaunchers|TestALocalRefusal|TestLocalPlacement|TestResidentLauncherAsks|TestLaunchTicket|TestTheTicket|TestTheJobIs|TestTheLaunch' -count=1 && go test ./internal/credsvc/ -run 'TestATicket|TestTicket|TestLocalTicket|TestAPersonsTicket|TestAResume|TestTheIssuer|TestCallerClasses' -count=1 && go test ./internal/identitywire/ -count=1`
- Red step: `TestATicketResumeIsSignedTheRecordedList` reads an empty claim.
- Depends on: T3 (its helper), T5 (the re-read and the withdrawal) and T4: a ticket refused after the grant leaves the pause held, and only T4 retries that run.
- Commit: `fix(launch): a resumed run on Batch or Docker keeps its context repositories (#6687)`
- Reviewer tier: opus with a mandatory independent review.

### T6: end to end, and the documents
- Acceptance: a daemon's resume of a context run takes a slip (the `noSlip` case for context repositories is gone). One test drives grant, launch and claim through the real service handlers for a context run whose first start failed; another cancels a stranded one and, once its launch claim has aged out, starts `fugaro run --pr N`. The fix of `pause-overdue` names `fugaro cancel` where a resumer is recorded and never started. `SECURITY.md` states D5181's rule and limit. D3136 and D3189 carry a note that D5181 amends them.
- Files: `internal/cli/orchestrator_pause.go`, `internal/cli/resume.go`, `internal/cli/runs_prstate.go` (the overdue pause carries its unstarted resumer), `internal/cli/doctor.go`, `internal/cli/doctor_pause_test.go`, `internal/cli/orchestrator_pause_test.go`, `internal/cli/resume_end_to_end_test.go` (new), `SECURITY.md`, `website/content/security.md` (generated: `go run ./internal/clidoc`), `docs/model-credentials-routing/contract-pause.md` ("Resuming"), `docs/launcher-does-not-mint/contract.md`, `docs/launcher-does-not-mint/reconciliation.md`, `docs/model-credentials-routing/reconciliation.md`, `docs/gcp-live-checklist.md` (Check 1770). Over five files: seven are documents that state the rule being changed.
- Reuses: the rig of `internal/cli/launch_route_e2e_test.go`.
- Interfaces: consumes T3's claims, T4's retry and T5's cancel.
- Tests: `TestAPauseTheDaemonResumesGetsItsSlip` (its context case now expects a slip), `TestAContextRunResumesEndToEnd`, `TestAStrandedPauseIsCancelledAndFollowedUp`, `TestAContextRunResumesOnBatchAndLocally`.
- Command: `go test ./internal/cli/ -run 'TestAPauseTheDaemon|TestAContextRunResumes|TestAStrandedPause|TestResume|TestDoctorNamesAPause|Docs' -count=1`
- Red step: `TestAContextRunResumesEndToEnd` ends with an identity that names no context repository.
- Depends on: T4 and T7, for their behaviour; T3 and T5 are below them.
- Commit: `fix(orchestrator): resume a run that reads context repositories (#6687)`
- Reviewer tier: opus with a mandatory independent review.

## Parallel execution

- Levels: T1 and T3 together; T5; T2; T4; T7; T6. Critical path: T3, T5, T2, T4, T7, T6.
- It is nearly a chain because each step must not leave `main` worse than today: the guards may only tighten (T2) once cancel is a way out (T5), and a retry is only reached once an unstarted resumer reads as one (T4 after T2). A contract would not free either: both need the behaviour.
- Edges broken: none. T4 needs only that the grant route keeps its shape, so no edge is drawn to T1.
- Shared files, always in different levels: `internal/cli/launch_route_e2e_test.go` is T5's alone; `internal/cli/run.go` (T4, T7), `internal/credsvc/identity_resume_test.go` (T3, T7), `internal/cli/orchestrator_pause.go` (T2, T4, T6), `internal/cli/runs_prstate.go` (T2, T6), `internal/cli/doctor_pause_test.go` (T2, T6), `internal/cli/resume.go` (T4, T6), `internal/creds/slips.go` (T1, T5), `internal/credsvc/launch_start.go` (T3, T5), `docs/model-credentials-routing/contract-pause.md` (T1, T5, T6).
- Contract changes anticipated: none.

## Checks

- **Check 1770**, run by the owner after the release and `fugaro update`: start a run with `--context owner/name`, `fugaro pause` it, let the orchestrator resume it, and read that the resumed run cloned the context repository and continued the same pull request. A failed start is not provoked live: T6's tests cover it.

## After deploy

None beyond `fugaro update`, which deploys the service.

## Considered and declined

- Freeing the pause when the platform definitively refuses (D5180, F2).
- Granting to a new run after a wait (D5180), or letting `fugaro resume` take a held pause over (D5188).
- Never pausing a context run, or resuming it without the repositories (D5181).
- Asking the original launcher's viewer role again on the orchestrator's resume (D5181's limit): the pause records no address to judge.
- Pausing and resuming a service account's run (D5189, F20): a new feature.
- A wire type that says another caller began the attempt (D5186).
- Refusing the slip instead of withdrawing the identity (F19).
- Counting a held pause as a user of its pool (F24).
