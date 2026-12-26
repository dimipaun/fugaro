# Reconciliation: a paused run is resumed even when a start fails

Checked against `origin/main` at `a88c311734`, 2026-12-25; amended 2026-12-26 after review round 1. It wins over [spec.md](spec.md).

One capability, so no capability map.

## Assumptions

- A1. "The daemon" is the resident orchestrator, in the cloud or on a person's machine. `fugaro resume` must not come apart from it.
- A2. "Never started" covers three cases: the platform refused, its answer was lost, and the daemon died between the grant and the launch.
- A3. A pause is resumed by at most one run that starts. Nothing here weakens that.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Exists | As the issue says. `resumeGrant` (`internal/credsvc/pause.go`) calls `RTDBStore.Resume` (`internal/creds/slips.go`), which writes `resumed_by`, before the slip and long before the launch. Any later ask is refused with `StatusPauseAlreadyResumed`, and `resumeDue` (`internal/orchestrator/resume.go`) skips that in silence. | D5180 |
| F2 | Gap | A transient platform answer is not a refusal. `launchError` (`internal/backend/gcp/run.go`) wraps `ErrRejected` for a 4xx other than 408, 429 and 499; a 429 or a 5xx means the job may have started. Freeing the pause on a refusal alone would miss the likely causes. | D5180 |
| F3 | Exists | One run ID already starts at most once on the launch route, for one caller. `launchMarkExit` lets the same caller take over a mark that is `ambiguous`, or `starting` and past `launchMarkLease`. `replaceRecord` (`internal/credsvc/identity_record.go`) refuses a claimed ticket and another caller's record. A second execution cannot claim the replaced ticket. | A retry of the same run ID needs no rule for "never started" |
| F4 | Gap | `Resume` refuses even the run that holds the mark, so `fugaro run --retry` of a resume is refused too. | T1 |
| F5 | Gap | The daemon mints a new run ID each tick and records the resumer only after a launch succeeded (`orchestratorPauseLauncher.Resume`). After a failure nothing names the run that holds the mark. | T2 |
| F6 | Gap | `launchRun`'s cleanup deletes a resume's task when nothing reached the backend. The run ID must therefore live outside the task. | T2 uses the resume index |
| F7 | Rule | `ResumeIndexEntry` is create-if-absent, strictly decoded, and sits where the repository's job account can write. It is a hint: the service decides. | No new field. An entry is trusted for a run ID only, D5183 |
| F8 | Gap | Four readers count a run as the resumer when its task names the pause, started or not: `resumersOf` (`internal/cli/runs_prstate.go`), the daemon's `resumedBy`, the resumer map of `runs ls` (`internal/cli/runs.go`, which also feeds the follow-up and duplicate guards through `pauseInFlight`) and `watch` (`facts.Resumes`, read by `internal/watch/paused.go`, the console and the mobile feed). So `pause-overdue` misses a stranded pause, and `fugaro run --pr N` can start beside a resume the daemon will retry. | D5184, T2 |
| F9 | Wrong | The issue says a context run waits "until someone resumes it by hand". **By hand fails too.** `launchRecord` (`internal/credsvc/launch_start.go`) signs no context repository for a task with `resumes`, and `launchTicketRequest`'s `req.ContextRepos = nil` (`internal/cli/launch_identity.go`) does the same on the ticket route. The task still names them (`resumeTask`), so `cloneContextRepos` (`internal/runner/context_repos.go`) asks for a token `admitContextRepos` refuses, and the run ends at bootstrap with the pause spent. Read in the code, not run. | D5181 |
| F10 | Rule | D3136 gives the orchestrator's class no context repository, and D3189 kept that for a resume. `TestLaunchResumeCarriesNoContextRepos` and `TestLaunchOrchestratorWithContextReposIsRefused` pin it. | D5181 amends both for a resume alone |
| F11 | Exists | The service holds the paused run's signed list: `identitywire.Record.Claims.ContextRepos`, under the paused run's own ID. The job cannot write it. | The source for D5181 |
| F12 | Gap | On a launcher's own `fugaro resume`, `launchAsk` already judges the task's context repositories against that person's viewer role and `allow_repos` (`Scope.Check`), then `launchRecord` drops them. | The task is job-writable (F16), so the paused run's record bounds this class too: T3 |
| F13 | Gap | `resumed_by` refuses a later cancel (`RTDBStore.Cancel`), also when the resumer never started. | D5188 |
| F14 | Rule | The pause record is decoded strictly by the service, and `ResumeIndexEntry` by every CLI. | No shape changes in either |
| F15 | Rule | `checkResume` (`internal/credsvc/identity_orchestrated.go`) asks only that a pause record exists. A 0.49.0 daemon launches a context run with no grant (`env.noSlip`). Signing its list on that check alone would let an unmarked run and a granted one continue one chain. | D5181's condition, T3 |
| F16 | Rule | A repository's job account can write `runs/<slug>/`, so both the paused run's `task.json` and the index entry are untrusted (`SECURITY.md`). | D5181, D5183 |
| F17 | Gap | `PutResumeIndex` answers nil when an entry exists, so the loser of a race cannot tell. `ReadResumeIndex` answers nil for an entry it cannot decode. | D5183 |
| F18 | Gap | A holder that can never start keeps the pause for good: one whose run was cancelled before launch (`launchRun` answers "was cancelled; start a new one"), one begun by another caller (`launchMarkExit`, `ErrAnotherCaller`), a Batch job already registered (`ErrJobAlreadyRegistered`), a run ID past its age limit. `resolvePR` refuses a follow-up while the pause stands. | D5188, D5184 |
| F19 | Exists | The resumed run's slip names the pause (`Slip.Resumes`), and the run claims it before its first model call (`slipClaim`, `internal/credsvc/slip.go`). | The one place a late start of a cancelled resume is stopped: T5 |
| F20 | Wrong, in the question of D5189 | A service account's run never pauses: `pauseAction` halts it, and the pause request refuses it (`pauseRequestLauncherIsMachine`). | D5189 builds nothing |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5180 | How does the daemon recover a start that failed after the grant? | The service grants again only to the run that already holds the pause, and the daemon retries that run ID. Alternatives: free the pause on a definitive refusal (misses F2 and a crash); grant to a new run after a wait (two runs could continue one chain) | 2026-12-25, Dimi: as recommended |
| D5181 | What does a paused run with context repositories get? | The same access, copied from the service's own record of the paused run and checked against today's `allow_repos`. Amends D3136 and D3189 for a resume. Alternatives: never pause such a run; resume without them | 2026-12-25, Dimi: as recommended |
| D5182 | Which release? | 0.50.0 if it lands in time; it does not hold the cut, else 0.51.0 | 2026-12-25, Dimi: as recommended |
| D5188 | A holder that can never start (F18): how does a person get out? | `fugaro cancel` on the paused run works while the holder has not started; `fugaro run --pr N` continues. Alternatives: `fugaro resume` takes the pause over (stricter locking against two runs on one branch); `doctor` reports it and nothing more | 2026-12-26, Dimi: as recommended |
| D5189 | Do a service account's paused runs keep their context repositories? | Refuse with a reason. Alternative: grant them too | 2026-12-26, Dimi: grant them too (not the recommendation). **Amended after review: there is no such pause (F20), so nothing is built.** Making CI runs pausable is a new feature, not planned here |

## Resolutions

- **D5180, applied.** `Resume` answers success, and writes nothing, when `resumed_by` is already the asking run. Every other rule is asked first, as today: the launcher, the cancellation, the instant. A second slip for the same run is what an ordinary retry already gets.
- **D5181, applied.** One rule for both callers: a resumed run is signed the task's context repositories only when
  - the pause record names this run in `resumed_by` and is not cancelled (F15), and
  - every entry is in the paused run's issuance record and in today's `allow_repos`.

  Anything else refuses the launch; an entry is never dropped in silence. A person's resume is also judged for that person's viewer role, as on any launch. The orchestrator's own ask still names none.
  *Limit, stated in `SECURITY.md`:* the orchestrator's arm does not ask again whether the original launcher may still read the repository. Removing it from `allow_repos` does stop it.
- **D5183.** The index entry is written before the grant and then read back, and the run it names is the one used. If the write or the read-back fails, or the entry cannot be used, nothing is asked for and nothing starts: one line says so. The entry gives a run ID only. The task is always derived again with `resumeTask`; a stored task that differs starts nothing. What a forged entry can do is hold up this repository's own resume; D5188 is the way out.
- **D5184.** One shared rule for the four readers (F8): a pause counts as resumed once its resumer has a launch record, a result or a cancel marker. Until then the pause stands, the guards refuse a follow-up, the daemon retries and `pause-overdue` reports it. `resumed_by` in the JSON keeps its meaning, the run that picked the pause up; the contract's sentence says when that is known.
- **D5185.** The daemon reads the earlier attempt's launch claim before `launchRun`; while it is live (`runstore.ClaimTTL`), the tick starts nothing and prints nothing. The service's `launched` answer means an execution may exist: also not an error.
- **D5186, amended after review.** A start begun by one caller and retried by another is not told apart on the wire, and no wire type is added. `pause-overdue` is the report, and its fix names `fugaro cancel`.
- **D5187.** No version gate. A newer CLI against an older service meets today's refusals. An older daemon against a newer service launches a context run with no grant and is refused, as today (F15).
- **D5188, applied.** The service's cancel admits a pause whose holder's issuance record is absent or unclaimed. It writes the mark, then reads that record again: if it was claimed meanwhile, the answer names the run that is going, to be cancelled itself. `slipClaim` and the launch refuse a run whose slip or task names a cancelled pause. So a late start is stopped before its first model call, and at least one side always sees the other. Only the pause's launcher may cancel, as today (D3197).

## Open tensions

None.

## Open items

- D5189's amended text is for the owner to confirm.
- A pause stranded before this change is reported by `doctor` after T2, and ended with `fugaro cancel` after T5.

## UNVERIFIED

- U1. That a paused run's issuance record outlives `pause.max_pause`. No code that deletes it was found. T3 confirms it; where the record is gone, the launch is refused with a line that says so.
- U2. That a transient Cloud Run error strands a pause in practice. Read in the code, not seen live.
- U3. What Batch answers to a second create of a job name after a cancelled job (`batch.JobID` is fixed by the run ID). Not tested; if it refuses, D5188 is the way out.
