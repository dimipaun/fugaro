# Implementation plan: a paused run is resumed even when a start fails

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**: each needs the owner's explicit go. D5180 to D5182 shaped the plan. It aims at 0.50.0 and does not hold that cut (D5182).

## Conventions

- Always: targeted tests by name; `//fugaro:labels` on a new test file in `internal/cli`; messages under 140 characters; `.claude/rules/credentials-service.md`.
- Ask first: any behaviour beyond D5180 to D5187.
- Never: a new wire field or type, a version gate, a confirmation, a live call by an agent, a secret-shaped literal in a test.

## Review focus

- Two different runs never both hold one pause, whoever asks and in whatever order (T1).
- A retried run ID never yields two working executions (T2).
- A cancelled pause is not resumed by a retry (T1).
- A forged index entry resumes nothing the service would refuse (T2).
- The orchestrator's class gets a context repository only from the service's own record of the paused run, and only while `allow_repos` holds it (T3).
- A run that is not a resume is signed exactly what it is today (T3).

## Tasks

### T1: the run that holds a pause may ask again
- Acceptance: `RTDBStore.Resume` answers nil and writes nothing when `resumed_by` is already `by`. `resumeGrant` grants that run a slip under the same rules as the first time, for the orchestrator and for a launcher's own resume. Any other run still gets `StatusPauseAlreadyResumed`. A cancelled pause, one not yet due and another launcher's are refused before the holder is looked at.
- Files: `internal/creds/slips.go`, `internal/creds/slips_test.go`, `internal/credsvc/pause.go`, `internal/credsvc/pause_test.go`, `docs/model-credentials-routing/contract-pause.md` (the **Once** bullet).
- Reuses: `cas` and the existing refusal order.
- Interfaces: consumes nothing; produces no new shape. The grant's request and answer are unchanged.
- Tests: `TestAResumeIsGrantedAgainToItsOwnRun` (both routes), `TestAResumeIsSingleUse` (unchanged, passes), `TestARegrantRefusesACancelledPause`, `TestResumeMarkIsIdempotentForItsRun`.
- Command: `go test ./internal/creds/ -run 'TestResumeMark' -count=1 && go test ./internal/credsvc/ -run 'TestAResume|TestARegrant|TestOnlyTheOrchestrator|TestNoResume' -count=1`
- Red step: `TestAResumeIsGrantedAgainToItsOwnRun` gets the already-resumed status.
- Depends on: none.
- Commit: `fix(credsvc): the run that holds a pause may ask for it again (#6687)`
- Reviewer tier: opus with a mandatory independent review (it decides who may continue a person's run).

### T2: a failed resume is retried as the same run
- Acceptance: the daemon and `fugaro resume` write the resume index entry before the grant, and reuse the run ID of an entry whose task is absent or names the pause (D5183). A stored task is reused as it is; a deleted one is written again under the same ID. After a start that failed, was lost, or was cut after the grant, the next tick starts that run, once. While its claim is live, or where the service answers `launched`, the tick starts nothing and prints nothing (D5185). A pause counts as resumed only once its resumer has a launch record or a result, so `pause-overdue` reports a stranded one (D5184). Where the other caller began the attempt, one line says who can retry (D5186).
- Files: `internal/cli/orchestrator_pause.go`, `internal/cli/orchestrator_pause_test.go`, `internal/cli/resume.go`, `internal/cli/resume_test.go`, `internal/cli/runs_prstate.go`, `internal/cli/runs_prstate_test.go` (new if absent), `internal/runstore/resumeindex.go` (its comments: the entry now precedes the launch). Over five files: the last is comments, and the two commands share one helper that must land with both callers.
- Reuses: `runstore.PutResumeIndex`, `runstore.ReadResumeIndex`, `recordedLaunch`, `existingLaunch`, `createTask`, `launchRun`'s claim.
- Interfaces: consumes the grant route as it is today; it relies on T1's behaviour in production, and its tests drive a fake that grants the holder again. Produces nothing new.
- Tests: `TestAFailedResumeIsRetriedAsTheSameRun` (a refusal, a 503, a cut after the grant), `TestAStartedResumeIsNotStartedAgain`, `TestALiveClaimHoldsTheRetryQuietly`, `TestAForgedIndexEntryIsIgnored`, `TestAnUnstartedResumerLeavesThePauseOverdue`, `TestResumeByHandRetriesItsOwnRun`, `TestResumeByHandOfTheDaemonsAttemptSaysWho`.
- Command: `go test ./internal/cli/ -run 'TestAFailedResume|TestAStartedResume|TestALiveClaim|TestAForgedIndex|TestAnUnstartedResumer|TestResume|TestARefusedResume|TestAPause|TestThePauseRead|TestLaconic|TestMessagesAreLaconic' -count=1 && go test ./internal/runstore/ -run ResumeIndex -count=1`
- Red step: `TestAFailedResumeIsRetriedAsTheSameRun` sees a second run ID.
- Depends on: none. It must not ship without T1.
- Commit: `fix(orchestrator): retry a failed resume as the same run (#6687)`
- Reviewer tier: opus with a mandatory independent review.

### T3: a resumed run is signed its paused run's context repositories
- Acceptance: on the launch route and the ticket route, for the orchestrator's class and an ask that names `resumes`, the run's identity carries the task's context repositories when each is in the paused run's issuance record and in the published `allow_repos`; one outside either refuses the launch and starts nothing. The orchestrator's ask still names none itself, and an attempt of its own record still gets none. A launcher's own resume is signed the list its scope check judged (F12). A missing or unreadable record of the paused run refuses with a line that says so (U1). The entry's pinned commit never reaches the claim, as today.
- Files: `internal/credsvc/launch.go`, `internal/credsvc/launch_start.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/identity_orchestrated.go`, `internal/credsvc/launch_test.go`, `internal/credsvc/launch_start_test.go`, `internal/credsvc/identity_orchestrated_test.go`. Over five files: three are the tests that pin D3136's old answer, `TestLaunchResumeCarriesNoContextRepos` among them, which is rewritten.
- Reuses: `launchContextRepos`, `IssuanceStore.Get`, `projectpolicy.AdmitRepo`.
- Interfaces: consumes the paused run's `identitywire.Record.Claims.ContextRepos`; produces the same claim an ordinary launch has. On the ticket route the orchestrator's ask names no list, so the service signs the paused run's recorded one.
- Tests: `TestAResumeCarriesItsPausedRunsContextRepos` (both routes), `TestAResumeMayNotAddAContextRepo`, `TestAResumeLosesARepoTheProjectDropped`, `TestAResumeWithNoRecordIsRefused`, `TestAnAttemptStillReadsNoContextRepo`, `TestAHandResumeIsJudgedForItsContextRepos`.
- Command: `go test ./internal/credsvc/ -run 'TestAResume|TestAnAttempt|TestAHandResume|TestLaunchResume|TestLaunchOrchestrator|TestLaunchContextRepos|TestOrchestrated' -count=1`
- Red step: `TestAResumeCarriesItsPausedRunsContextRepos` reads an empty claim.
- Depends on: none.
- Commit: `fix(credsvc): a resumed run keeps its context repositories (#6687)`
- Reviewer tier: opus with a mandatory independent review (it widens what the orchestrator's class is issued).

### T4: the resumes ask for them, end to end, and the documents
- Acceptance: a daemon's resume of a context run takes a slip (the `noSlip` case for context repositories is gone) and starts a run whose identity names them. `fugaro resume` sends the task's list, so its run is served them too. One test drives grant, launch and claim through the real service handlers, for a context run whose first start failed. `SECURITY.md` says what the orchestrator's class is issued on a resume, and D5181's limit. D3136 and D3189 carry a note that D5181 amends them.
- Files: `internal/cli/orchestrator_pause.go`, `internal/cli/orchestrator_pause_test.go`, `internal/cli/launch_identity.go`, `internal/cli/launch_identity_test.go`, `internal/cli/resume_end_to_end_test.go` (new), `SECURITY.md`, `website/content/security.md` (generated: `go run ./internal/clidoc`), `docs/model-credentials-routing/contract-pause.md`, `docs/launcher-does-not-mint/contract.md`, `docs/launcher-does-not-mint/reconciliation.md`, `docs/model-credentials-routing/reconciliation.md`, `docs/gcp-live-checklist.md` (Check 1760). Over five files: seven are documents that state the rule being changed.
- Reuses: the rig of `internal/cli/launch_route_e2e_test.go`.
- Interfaces: consumes T1's grant, T2's retry and T3's claims.
- Tests: `TestAPauseTheDaemonResumesGetsItsSlip` (its context case now expects a slip), `TestAContextRunResumesEndToEnd`, `TestAHandResumeAsksForItsContextRepos`.
- Command: `go test ./internal/cli/ -run 'TestAPauseTheDaemon|TestAContextRunResumes|TestAHandResume|TestLaunchTicket|Docs' -count=1`
- Red step: `TestAContextRunResumesEndToEnd` ends with an identity that names no context repository.
- Depends on: T1, T2 and T3, for their behaviour: the test runs all three. T2 also writes `orchestrator_pause.go`.
- Commit: `fix(orchestrator): resume a run that reads context repositories (#6687)`
- Reviewer tier: opus with a mandatory independent review.

## Parallel execution

- Levels: T1, T2 and T3 together; then T4. Critical path: T2, T4.
- Edges broken: none by a contract. T2 needs only that the grant route keeps its shape, which it does, so no edge was drawn to T1.
- Edges kept: T4 to T1, T2 and T3. T4 is the integration and needs their behaviour.
- Shared files: `internal/cli/orchestrator_pause.go` (T2, T4) and `docs/model-credentials-routing/contract-pause.md` (T1, T4), in different levels.
- Contract changes anticipated: none.

## Checks

- **Check 1760**, run by the owner after the release and `fugaro update`: start a run with `--context owner/name`, `fugaro pause` it, let the orchestrator resume it, and read that the resumed run cloned the context repository and continued the same pull request. A failed start is not provoked live: T4's test covers it.

## After deploy

None beyond `fugaro update`, which deploys the service.

## Considered and declined

- Freeing the pause when the platform definitively refuses (D5180, F2).
- Granting to a new run after a wait (D5180).
- Never pausing a context run, or resuming it without the repositories (D5181).
- Asking the original launcher's viewer role again on the orchestrator's resume (D5181's limit): the pause records no address to judge.
- Letting a cancel end a pause whose resumer never started (F13).
- Finding the holder of a pause stranded before this change (Open items).
