# Implementation plan: a paused run is resumed even when a start fails

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**: each needs the owner's explicit go. D5180 to D5182, D5188 and D5189 shaped the plan. It aims at 0.50.0 and does not hold that cut (D5182).

## Conventions

- Always: targeted tests by name; `//fugaro:labels` on a new test file in `internal/cli`; messages under 140 characters; `.claude/rules/credentials-service.md`.
- Ask first: any behaviour beyond D5180 to D5189.
- Never: a new wire field or type, a version gate, a confirmation, a live call by an agent, a secret-shaped literal in a test.

## Review focus

- Two different runs never both hold one pause, whoever asks and in whatever order (T1).
- A retried run ID never yields two working executions (T4).
- The follow-up guard refuses while a resume may still be retried (T2).
- A context repository is signed only for the run the pause record names, from the paused run's own record, while `allow_repos` holds it (T3).
- A forged index entry or task resumes nothing the service would refuse, and launches no task the job wrote (T4).
- A cancel and a late start: at least one sees the other (T5).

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

### T2: a pause counts as resumed once its resumer started
- Acceptance: one shared rule (D5184) answers for `resumersOf`, the daemon's `resumedBy`, the resumer map of `runs ls` and `watch`: a launch record, a result or a cancel marker. With a resumer that has only a task: `pause-overdue` reports the pause, `fugaro run --pr N` and the duplicate guard refuse, `runs ls` and `watch --json` carry no `resumed_by`. A missing resumer task prints no warning. The launch record is read first and the result only when it is absent, so a resumed pause costs one more read.
- Files: `internal/cli/runs_prstate.go`, `internal/cli/runs.go`, `internal/cli/watch_queued.go`, `internal/cli/orchestrator_pause.go`, their tests `internal/cli/runs_prstate_test.go`, `internal/cli/watch_queued_test.go`, `internal/cli/orchestrator_pause_test.go`, `internal/cli/doctor_pause_test.go`, `internal/cli/update_in_flight_test.go` (the last two plant a resumer with a task alone), `console/docs/json-contract.md` (`resumed_by`, twice). Over five files: four readers must change together or they disagree.
- Reuses: `recordedLaunch`, the inputs `readRun` already holds.
- Interfaces: produces the shared rule T4 uses; no JSON field is added or changes meaning.
- Tests: `TestAnUnstartedResumerLeavesThePauseStanding` (one case per reader), `TestAFollowUpIsRefusedWhileAResumeIsUnstarted`, `TestACancelledResumerEndsThePause`, `TestThePauseReadIsOnePassAndNotOneWindowScanPerPause` (its count updated).
- Command: `go test ./internal/cli/ -run 'TestAnUnstartedResumer|TestAFollowUpIsRefusedWhile|TestACancelledResumer|TestAPause|TestThePauseRead|TestDoctorPause|TestUpdateLeaves|Docs' -count=1 && go test ./internal/watch/ -run Paus -count=1`
- Red step: `TestAFollowUpIsRefusedWhileAResumeIsUnstarted` admits the follow-up.
- Depends on: none. Alone it is no worse than today: a stranded pause is reported and still not retried.
- Commit: `fix(runs): a pause is resumed once its resumer started (#6687)`
- Reviewer tier: opus.

### T3: a resumed run is signed its paused run's context repositories
- Acceptance: on the launch route and the ticket route, a run that resumes another is signed the task's context repositories under D5181's two conditions, for the orchestrator's class and for a person's `fugaro resume`; a person's is also judged for their viewer role. A run the pause record does not name, a cancelled pause, an entry outside the paused run's record or `allow_repos`, and a missing or unreadable record (U1) each refuse the launch and start nothing. A resume with no context repositories is signed as today, with or without a grant. An orchestrator's attempt of its own record still gets none. The pinned commit never reaches the claim.
- Files: `internal/credsvc/launch.go`, `internal/credsvc/launch_start.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/identity_orchestrated.go`, `internal/credsvc/launch_test.go`, `internal/credsvc/launch_start_test.go`, `internal/credsvc/identity_orchestrated_test.go`. Over five files: three are the tests that pin D3136's old answer; `TestLaunchResumeCarriesNoContextRepos` is rewritten.
- The check lives in the two routes, which already hold the pause and issuance stores, so `NewOrchestratedScope` keeps its signature. A person's ticket ask names no `resumes`; there the service reads it from the run's slip, and an ask with context repositories and no slip is judged as an ordinary launch.
- Reuses: `launchContextRepos`, `IssuanceStore.Get`, `pauseStore`, `projectpolicy.AdmitRepo`.
- Interfaces: consumes `identitywire.Record.Claims.ContextRepos` of the paused run; produces the claim an ordinary launch has.
- Tests: `TestAResumeCarriesItsPausedRunsContextRepos` (both routes, both classes), `TestAResumeMayNotAddAContextRepo` (both classes), `TestAContextResumeWithNoGrantIsRefused`, `TestAResumeLosesARepoTheProjectDropped`, `TestAResumeWithNoRecordIsRefused`, `TestAnAttemptStillReadsNoContextRepo`.
- Command: `go test ./internal/credsvc/ -run 'TestAResume|TestAContextResume|TestAnAttempt|TestLaunchResume|TestLaunchOrchestrator|TestLaunchContextRepos|TestOrchestrated' -count=1`
- Red step: `TestAResumeCarriesItsPausedRunsContextRepos` reads an empty claim.
- Depends on: none.
- Commit: `fix(credsvc): a resumed run keeps its context repositories (#6687)`
- Reviewer tier: opus with a mandatory independent review (it widens what the orchestrator's class is issued).

### T4: a failed resume is retried as the same run
- Acceptance: the daemon and `fugaro resume` share one helper that writes the index entry before the grant, reads it back and uses the run it names (D5183). The task is derived again each time; a stored one that differs starts nothing. After a start that failed, was lost, or was cut after the grant, the next tick starts that run, once. While its claim is live, or where the service answers `launched`, the tick starts nothing and prints nothing (D5185). If the entry cannot be written, read back or used, nothing is asked for and one line says so.
- Files: `internal/cli/orchestrator_pause.go`, `internal/cli/orchestrator_pause_test.go`, `internal/cli/resume.go`, `internal/cli/resume_test.go`, `internal/runstore/resumeindex.go` (comments: the entry now precedes the launch), `schemas/resume-index.schema.json` (its two sentences that say "launched").
- Reuses: `runstore.PutResumeIndex`, `runstore.ReadResumeIndex`, `resumeTask`, `createTask`'s repeat check, `existingLaunch`, `launchRun`'s claim.
- Interfaces: consumes T2's rule. It relies on T1 in production; its tests drive a fake that grants the holder again.
- Tests: `TestAFailedResumeIsRetriedAsTheSameRun` (a refusal, a 503, a cut after the grant), `TestTwoCallersResumeAsOneRun`, `TestAStartedResumeIsNotStartedAgain`, `TestALiveClaimHoldsTheRetryQuietly`, `TestAForgedIndexEntryStartsNothing`, `TestAForgedTaskIsNotLaunched`, `TestAnUnreadableIndexEntryAsksForNothing`, `TestResumeByHandRetriesItsOwnRun`.
- Command: `go test ./internal/cli/ -run 'TestAFailedResume|TestTwoCallers|TestAStartedResume|TestALiveClaim|TestAForged|TestAnUnreadableIndex|TestResume|TestARefusedResume|TestAPause|TestLaconic|TestMessagesAreLaconic' -count=1 && go test ./internal/runstore/ -run ResumeIndex -count=1`
- Red step: `TestAFailedResumeIsRetriedAsTheSameRun` sees a second run ID.
- Depends on: T2, for its behaviour (without it a kept task reads as resumed and is never retried) and for `orchestrator_pause.go`. It must not ship without T1.
- Commit: `fix(orchestrator): retry a failed resume as the same run (#6687)`
- Reviewer tier: opus with a mandatory independent review.

### T5: cancel ends a pause whose resumer never started
- Acceptance: D5188 as applied. The service's cancel admits a held pause while the holder's issuance record is absent or unclaimed, marks it, then reads that record again; claimed meanwhile, or before, it answers with the run that is going. `slipClaim` refuses a slip that names a cancelled pause, and the launch refuses a task that does. Only the pause's launcher may cancel. Cancelling twice answers as today.
- Files: `internal/creds/slips.go`, `internal/creds/slips_test.go`, `internal/credsvc/pause_cancel.go`, `internal/credsvc/pause_cancel_test.go`, `internal/credsvc/slip.go`, `internal/credsvc/slip_test.go`, `docs/model-credentials-routing/contract-pause.md` ("Cancelling"). Over five files: the mark and the claim that honours it must land together.
- Reuses: `RTDBStore.Cancel`, `IssuanceStore.Get`, the refusals of `slipClaim`.
- Interfaces: the cancel's request and answer types are unchanged; the launch-side refusal goes into T6, which owns `launch.go` after T3.
- Tests: `TestCancelEndsAPauseWhoseResumerNeverStarted`, `TestCancelNamesTheResumerThatIsGoing`, `TestASlipOfACancelledPauseIsNotClaimed`, `TestCancelAndClaimNeverBothPass` (the two orders, driven step by step).
- Command: `go test ./internal/creds/ -run 'TestCancel|TestResumeMark' -count=1 && go test ./internal/credsvc/ -run 'TestCancel|TestASlipOfACancelled|TestPauseCancel|TestAResume' -count=1`
- Red step: `TestCancelEndsAPauseWhoseResumerNeverStarted` is refused as already resumed.
- Depends on: T1, two writers of `internal/creds/slips.go`.
- Commit: `fix(credsvc): cancel ends a pause whose resumer never started (#6687)`
- Reviewer tier: opus with a mandatory independent review.

### T6: end to end, and the documents
- Acceptance: a daemon's resume of a context run takes a slip (the `noSlip` case for context repositories is gone). `fugaro resume` sends the task's list. The launch refuses a task that names a cancelled pause. One test drives grant, launch and claim through the real service handlers for a context run whose first start failed; another cancels a stranded one and starts `fugaro run --pr N`. The fix of `pause-overdue` names `fugaro cancel` where a resumer is recorded and never started. `SECURITY.md` states D5181's rule and limit. D3136 and D3189 carry a note that D5181 amends them.
- Files: `internal/cli/orchestrator_pause.go`, `internal/cli/launch_identity.go`, `internal/cli/doctor.go`, `internal/credsvc/launch.go`, `internal/cli/orchestrator_pause_test.go`, `internal/cli/launch_identity_test.go`, `internal/cli/resume_end_to_end_test.go` (new), `SECURITY.md`, `website/content/security.md` (generated: `go run ./internal/clidoc`), `docs/model-credentials-routing/contract-pause.md` ("Resuming"), `docs/launcher-does-not-mint/contract.md`, `docs/launcher-does-not-mint/reconciliation.md`, `docs/model-credentials-routing/reconciliation.md`, `docs/gcp-live-checklist.md` (Check 1760). Over five files: seven are documents that state the rule being changed.
- Reuses: the rig of `internal/cli/launch_route_e2e_test.go`.
- Interfaces: consumes T3's claims, T4's retry and T5's cancel.
- Tests: `TestAPauseTheDaemonResumesGetsItsSlip` (its context case now expects a slip), `TestAContextRunResumesEndToEnd`, `TestAStrandedPauseIsCancelledAndFollowedUp`, `TestAHandResumeAsksForItsContextRepos`.
- Command: `go test ./internal/cli/ -run 'TestAPauseTheDaemon|TestAContextRunResumes|TestAStrandedPause|TestAHandResume|TestLaunchTicket|TestDoctorPause|Docs' -count=1`
- Red step: `TestAContextRunResumesEndToEnd` ends with an identity that names no context repository.
- Depends on: T3, T4 and T5, for their behaviour: the tests run all three.
- Commit: `fix(orchestrator): resume a run that reads context repositories (#6687)`
- Reviewer tier: opus with a mandatory independent review.

## Parallel execution

- Levels: T1, T2 and T3; then T4 and T5; then T6. Critical path: T2, T4, T6.
- Edges broken: none by a contract. T4 needs only that the grant route keeps its shape, which it does, so no edge is drawn to T1.
- Edges kept: T4 to T2 (behaviour, and one file), T5 to T1 (one file), T6 to T3, T4 and T5 (the integration).
- Shared files, always in different levels: `internal/cli/orchestrator_pause.go` (T2, T4, T6), `internal/creds/slips.go` (T1, T5), `internal/credsvc/launch.go` (T3, T6), `docs/model-credentials-routing/contract-pause.md` (T1, T5, T6).
- Contract changes anticipated: none.

## Checks

- **Check 1760**, run by the owner after the release and `fugaro update`: start a run with `--context owner/name`, `fugaro pause` it, let the orchestrator resume it, and read that the resumed run cloned the context repository and continued the same pull request. A failed start is not provoked live: T6's tests cover it.

## After deploy

None beyond `fugaro update`, which deploys the service.

## Considered and declined

- Freeing the pause when the platform definitively refuses (D5180, F2).
- Granting to a new run after a wait (D5180), or letting `fugaro resume` take a held pause over (D5188).
- Never pausing a context run, or resuming it without the repositories (D5181).
- Asking the original launcher's viewer role again on the orchestrator's resume (D5181's limit): the pause records no address to judge.
- Pausing and resuming a service account's run (D5189, F20): a new feature.
- A wire type that says another caller began the attempt (D5186).
