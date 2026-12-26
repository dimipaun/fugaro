# Reconciliation: a paused run is resumed even when a start fails

Checked against `origin/main` at `a88c311734`, 2026-12-25. It wins over [spec.md](spec.md).

One capability, so no capability map.

## Assumptions

- A1. "The daemon" is the resident orchestrator, in the cloud or on a person's machine. `fugaro resume` must not come apart from it.
- A2. "Never started" covers three cases: the platform refused, its answer was lost, and the daemon died between the grant and the launch.
- A3. A pause is still resumed by at most one run. Nothing here weakens that.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Exists | As the issue says. `resumeGrant` (`internal/credsvc/pause.go`) calls `RTDBStore.Resume` (`internal/creds/slips.go`), which writes `resumed_by`, before the slip and long before the launch. Any later ask is refused with `StatusPauseAlreadyResumed`, and `resumeDue` (`internal/orchestrator/resume.go`) skips that in silence. | D5180 |
| F2 | Gap | A transient platform answer is not a refusal. `launchError` (`internal/backend/gcp/run.go`) wraps `ErrRejected` for a 4xx other than 408, 429 and 499; a 429 or a 5xx means the job may have started. Freeing the pause on a refusal alone would miss the likely causes. | D5180 |
| F3 | Exists | One run ID already starts at most once on the launch route. `launchMarkExit` lets the same caller take over a mark that is `ambiguous`, or `starting` and past `launchMarkLease`. `replaceRecord` (`internal/credsvc/identity_record.go`) refuses a claimed ticket and another caller's record. A second execution cannot claim the replaced ticket. | A retry of the same run ID needs no rule for "never started" |
| F4 | Gap | `Resume` refuses even the run that holds the mark, so `fugaro run --retry` of a resume is refused too. | T1 |
| F5 | Gap | The daemon mints a new run ID each tick and records the resumer only after a launch succeeded (`orchestratorPauseLauncher.Resume`). After a failure nothing names the run that holds the mark. | T2 |
| F6 | Gap | `launchRun`'s cleanup deletes a resume's task when nothing reached the backend. The run ID must therefore live outside the task. | T2 uses the resume index |
| F7 | Rule | `ResumeIndexEntry` is create-if-absent, strictly decoded, and sits where the repository's job account can write. It is a hint: the service decides. | No new field. An entry is trusted for a run ID only, D5183 |
| F8 | Gap | `resumersOf` (`internal/cli/runs_prstate.go`) counts a run as the resumer when its task names the pause, started or not. So `pause-overdue` in `doctor` and `update` does not report a pause stranded by a failed start. | D5184, T2 |
| F9 | Wrong | The issue says a context run waits "until someone resumes it by hand". **By hand fails too.** `launchRecord` (`internal/credsvc/launch_start.go`) signs no context repository for a task with `resumes`, and `launchTicketRequest`'s `req.ContextRepos = nil` (`internal/cli/launch_identity.go`) does the same on the ticket route. The task still names them (`resumeTask`), so `cloneContextRepos` (`internal/runner/context_repos.go`) asks for a token `admitContextRepos` refuses, and the run ends at bootstrap with the pause spent. Read in the code, not run. | D5181 |
| F10 | Rule | D3136 gives the orchestrator's class no context repository, and D3189 kept that for a resume. `TestLaunchResumeCarriesNoContextRepos` and `TestLaunchOrchestratorWithContextReposIsRefused` pin it. | D5181 amends both for a resume alone |
| F11 | Exists | The service holds the paused run's signed list: `identitywire.Record.Claims.ContextRepos`, under the paused run's own ID. The job cannot write it. | The source for D5181 |
| F12 | Gap | On a launcher's own `fugaro resume`, `launchAsk` already judges the task's context repositories against that person's viewer role and `allow_repos` (`Scope.Check`), then `launchRecord` drops them. | T3: for that class, sign what was judged |
| F13 | Gap | `resumed_by` refuses a later cancel (`RTDBStore.Cancel`), also when the resumer never started. | Accepted: the retry starts the run, and `fugaro cancel` ends that |
| F14 | Rule | The pause record is decoded strictly by the service, and `ResumeIndexEntry` by every CLI. | No shape changes in either |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5180 | How does the daemon recover a start that failed after the grant? | The service grants again only to the run that already holds the pause, and the daemon retries that run ID. Alternatives: free the pause on a definitive refusal (misses F2 and a crash); grant to a new run after a wait (two runs could continue one chain) | 2026-12-25, Dimi: as recommended |
| D5181 | What does a paused run with context repositories get? | The same access, copied from the service's own record of the paused run and checked against today's `allow_repos`. Amends D3136 and D3189 for a resume. Alternatives: never pause such a run; resume without them | 2026-12-25, Dimi: as recommended |
| D5182 | Which release? | 0.50.0 if it lands in time; it does not hold the cut, else 0.51.0 | 2026-12-25, Dimi: as recommended |

## Resolutions

- **D5180, applied.** `Resume` answers success, and writes nothing, when `resumed_by` is already the asking run. Every other rule is asked first, as today: the launcher, the cancellation, the instant. A second slip for the same run is what an ordinary retry already gets.
- **D5181, applied.**
  - *Orchestrator:* the resumed run is signed the task's list only if every entry is in the paused run's record and in `allow_repos`. An entry outside either refuses the launch; it is never dropped in silence. The ask itself still names none.
  - *Launcher by hand:* the list is judged as on any launch by that person (F12).
  - *Limit, stated in `SECURITY.md`:* the orchestrator's arm does not ask again whether the original launcher may still read the repository. Removing it from `allow_repos` does stop it.
- **D5183.** The resume index entry is written before the grant, so it names the run that will hold the mark. An existing entry's run ID is reused when its task is absent or names this pause; otherwise it is ignored with a warning, as today. A forged entry can at most make this pause's own resume fail, which a job able to write the entry can already do.
- **D5184.** A pause counts as resumed once its resumer has a launch record or a result, in `resumedBy` and in `resumersOf`. Until then the daemon retries and `pause-overdue` reports it.
- **D5185.** While the earlier attempt's launch claim is live (`runstore.ClaimTTL`), a tick starts nothing and prints nothing. The service's `launched` answer means an execution may exist: also not an error.
- **D5186.** A start begun by the daemon and retried by a person, or the reverse, is refused by the service (another caller's record). The message says who can retry: the orchestrator does so on its next tick, or `fugaro resume` by the person who began it.
- **D5187.** No version gate. A newer CLI against an older service meets today's refusals. `fugaro update` deploys the service, and the next tick recovers any pause that has an index entry.

## Open tensions

None.

## Open items

- A pause stranded before this change has no index entry, so nothing can name its run. After T2 `doctor` reports it (D5184); a person continues the work with `fugaro run --pr N`.

## UNVERIFIED

- U1. That a paused run's issuance record outlives `pause.max_pause`. No code that deletes it was found. T3 confirms it; where the record is gone, the launch is refused with a line that says so.
- U2. That a transient Cloud Run error strands a pause in practice. Read in the code, not seen live.
