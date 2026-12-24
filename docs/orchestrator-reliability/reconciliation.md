# Orchestrator reliability: reconciliation

Amends [spec.md](spec.md) against the code at `901e7245a4`, 2026-12-23. **Where the two disagree, this file wins.** Spec owner: Dimi Paun.

## Assumptions

- A1. "The daemon" is `fugaro orchestrator run --all`: one process, one loop per project.
- A2. "Landed" means the pull request is merged on its host.
- A3. "Reliable" is measured by the acceptance criteria of spec §13 and nothing softer.
- A4. The spec's states are behaviour, not names: existing phase names stay (table below).
- A5. Fixes ship in ordinary releases and reach an installation through `fugaro update` alone.

## What the repository already has

| Spec concept | In the code |
| --- | --- |
| `waiting`, `ready` | `PhaseQueued`, told apart by unmet `depends_on` |
| `running` | `PhaseRunning` |
| `pr_ready`, `landing` | `PhaseReview`; `landing` is new, as an intent on that phase |
| `landed` | `PhaseDone` |
| `failed` | `PhaseFailed` |
| `needs_human` | `PhaseBlocked` with an open decision waiting on a person |
| `paused` | an item's hold |
| Lease with expiry | `Lease` (`LeaseTTL` 90 s) per orchestrator; per-item claims (`ClaimPath`) across orchestrators |
| Heartbeat | the lease's beat |
| Restart safety for starts | the intent is written before the launch and re-issued under the same run ID (`recovery`) |
| Job completion listener and sweep | `Wakes` on the database streams; the cycle interval is the fallback |
| Verdict call | recipe `merge-judge`: no tools, no checkout, its own job; never launched by a daemon |
| Engine order | `strength` on an engine; `escalation.PickEngine` |
| Merge pinned to a commit | `gitprov.Provider.Merge` on GitHub, with a token bound to one head by the credentials service |

## Phase 0: why the breaker trips

Evidence: the daemon log (about 2026-12-17 to 2026-12-23), the audit log, the stored state, the credentials service's log.

| Trip (UTC) | Cause |
| --- | --- |
| 12-17 13:01, 12-23 15:36, 18:27, 20:28 | three cycles in a row with **nothing to do**, counted as failures |
| 12-23 18:42 | one task whose title is 168 characters: every launch is refused, and each refusal fails the whole cycle |

- **F1 (Wrong). The breaker is not a dependency breaker.** `Breaker.Observe` counts three empty or failed cycles, then stops all launches until a person answers a question. It never recovers by itself.
- **F2 (Gap). The latest fix works only in part and is not released.** #6526 stops counting idle cycles. It merged after 0.47.0, which the daemon runs, so it is **not yet effective**. It fixes the first row of the table, not the second, and adds no recovery.
- **F3 (Gap). One bad task stops a project.** `orchestrator.MaxTitleRunes` is 200 and `task.MaxTitleRunes` is 100. `carry` returns almost any launch error as the cycle's own.
- **F4 (Gap). An item can wait for ever on a run that does not exist.** The poisoned item reads `running` on a run the bucket has never held. With launches stopped, nothing re-issues or abandons it.
- **F5 (Gap). The log is too thin.** No timestamps; notifications do not name the project; one refusal is repeated thousands of times.

## Phase 0: why labels never land

- **F6 (Wrong). The labels call is made, and refused.** `dimipaun/fugarosandbox` is admitted on both GitHub and Bitbucket, so `labelHostOf` answers `ErrLabelAmbiguousRepository`. The log holds 6,005 refused label listings and 2,791 refused pull-request reads. The client already sends its App ID, which would settle the host; the service does not use it for that.
- **F7 (Gap). The same refusal hides merges.** `orchestratorMergeReader` uses the same route, so those items stay in `review` for ever.
- **F8 (Gap). The reason is lost.** Neither the client's error nor the service's audit line carries it.

## Findings on the design

- **F9 (Wrong). State is in the Realtime Database, not Firestore** (D1220). See D4976.
- **F10 (Wrong). No daemon can merge anything.** `orchestratorTriage.Merge` always returns `ErrTriageUncorroborated`: the changed paths it would judge are the job's own claim.
- **F11 (Wrong). The follow-up and escalation steps are not connected.** `Tick.Ladder` and `Tick.Stalled` are set only by tests. Stalled pull requests are never followed up and no engine is ever raised.
- **F12 (Rule). "Ready", "tests passed" and the changed paths come from the container the agent runs in.** The agent runs as the runner's own user, and `SECURITY.md` says runs of one repository can overwrite each other's records. A hijacked agent can forge all three. See D4975 and D4980.
- **F13 (Exists). The credentials service can tell a review run from a coding run.** A run's ticket carries `Purpose` (`code` or `review`) and `PullRequests`. The purpose covers artifact and judge runs too, so a receipt must also match the pull request and the run ID the daemon launched.
- **F14 (Gap). Bitbucket's `Merge` refuses**, because the adapter has no way to pin the commit (`ErrMergeNoHeadPrecondition`). See D4981.
- **F15 (Gap). Nothing reads conflicts, required reviews or a pull request's files from the host.** `gitprov.PRInfo` has no such field.
- **F16 (Gap). This repository runs no CI on pull requests.** Twelve triages ended `ci_unknown`. See D4974.
- **F17 (Gap). An approval covers two runs** (`ApprovalAttempts`), and the resident launcher refuses a task that names an engine. See D4977.
- **F18 (Gap). Many failures have no known cause.** Of 1,545 runs in 30 days that did not end ready, 386 failed on the work, 530 on credentials, budget, policy, infrastructure, time or cancellation, and 629 have no usable cause. Of the 412 marked `unclassified`, 138 are a timed-out implement stage and 64 a spent time budget.
- **F19 (Wrong). `fugaro doctor` reports a running daemon as stopped.** `parseLaunchdStatus` lets a later `state = active` line overwrite `state = running`.
- **F20 (Exists). Two orchestrators cannot act on one item**: the claims already stop it. A test for landing is still needed.
- **F21 (Gap). The only notification sink is the log**, and `fugaro watch` shows nothing about the orchestrator.

## Decisions

All answered by the owner on 2026-12-23.

| # | Question | Answer |
| --- | --- | --- |
| D4970 | Modules and order | `root-causes`, `breaker`, `stall-guard`, `landing`, `next-move`, `agent-interface`. `landing` waits until the first three hold in real use. As recommended |
| D4971 | The existing breaker | Removed. No progress becomes a `degraded` health line plus per-task deadlines; `fugaro update` closes any open breaker question. As recommended |
| D4972 | Ladder or engine climb | **Neither. The judge picks the next move from a list the daemon computes.** The owner's proposal; amends spec §1 and §9 |
| D4973 | When the judge runs | Only on a pull request that is not ready. A ready one was already reviewed. Amends spec §8.1. As recommended |
| D4974 | The CI gate where the host reports no checks | The job's own recorded test pass on that commit counts. A failing check blocks; a pending one waits. As recommended |
| D4975 | Ready pull requests on security paths | Land with no person. **Amended by D4980** after F12 was found |
| D4976 | State store | The Realtime Database stays. As recommended |
| D4977 | What one approval covers | Up to a per-task limit, 5 runs by default, split pieces included, inside the project's caps. As recommended |
| D4978 | No engines defined | The default engine is used. Where engines exist, `strength` ranks them; "higher" is the next strength |
| D4979 | Split pieces | Inherit the original approval, within its scope and what is left of its limit |
| D4980 | How far to trust a ready pull request | A project setting, the **landing policy** (below). The owner's proposal |
| D4981 | Bitbucket | Re-check the head, then merge, accepting a gap of about a second. **Not the recommendation** (which was to ask a person) |

### The landing policy (D4980)

| Value | A ready pull request lands when |
| --- | --- |
| `in-job` | the job's own review and tests passed |
| `signed-sensitive` (default) | the same, plus a signed separate review if it touches a security path |
| `signed-all` | every pull request has a signed separate review |
| `manual` | a person says so |

The names and the default are this document's, put to the owner in the same conversation; open item O1 asks for confirmation. The value lives in the published project policy and never in a repository's `fugaro.yaml`. Moving towards `in-job` needs the owner's own terminal. The other gates apply under every value.

**A signed review.** The daemon launches a separate review run at the head. That run hands its verdict to the credentials service under its own run identity. The service checks the purpose, the pull request and the run, reads the head from the host, and signs a receipt: run, pull request, head, verdict. The key never leaves the service. The daemon merges only on a valid receipt for the head it is about to merge. A signature proves which run said it, not that the reviewer was right.

### The next move (D4972)

Code settles these with no judge:

| What happened | Move |
| --- | --- |
| Infrastructure failure | retry on the same engine, 2 tries |
| Credential, budget or policy stop | ask a person, naming the fix |
| Merge conflict | a rebase run |
| Ready | the landing gates |

Everything else goes to the judge, which picks one of the moves the daemon offers:

| Move | Offered when |
| --- | --- |
| land, with follow-ups | tests passed on that head, no open high correctness or security finding, no security path, and the landing policy is not `manual` |
| rework the branch, same or higher engine | runs and budget remain; the same engine at most once |
| restart from the base, same or higher engine | the same limits |
| split | once per task; a piece is never split |
| ask a person | always |

The daemon gives it facts: age, runs and money spent, what the task blocks, whether it gates a release, rigor. Pull request text is untrusted and cannot set them. An invalid answer or a timeout is retried once, then goes to a person. It never lands by default. Each answer is stored with its facts and head.

## Resolutions

One defensible answer each; not put to the owner.

- R1. Breaker state and health live in one new node, `orchestrator/<id>/health`. The state node is near its size cap, and the subtree's read rule already covers a sibling.
- R2. "Down" is worked out by the reader from a stale lease beat. **The desktop notification for "down" is left out**: nothing suitable runs while the daemon is dead.
- R3. Required reviews are enforced by the host at the merge. A refusal becomes `needs_human` with the host's reason.
- R4. Rate limits and permission errors never raise the engine and never count as work failures.
- R5. The signed review applies to `land` picked by the judge too, under `signed-all`.
- R6. `internal/stalled`, the ladder and the triage's merge path are deleted once `next-move` works, not before.
- R7. The bump work of `docs/prerelease-wait` keeps its behaviour. A pull request waiting on an upstream release is not landed.
- R8. Every loosened trust is written in `SECURITY.md` in the task that ships it.

## Open tensions

- **T1. `in-job` landing and F12.** Outside security paths, the default policy still lands on a record a hijacked agent could forge. The owner accepted this for those paths. The changed-file list comes from the host, so an agent cannot hide a security path.

## Open items

- O1. The owner confirms the four landing-policy names and the default.
- O2. Five cloud runs on finished tasks started on 2026-12-23 between 18:25 and 18:32 UTC. Answering the breaker question at that time relaunched items of 12-09 and 12-12. That is the likely cause, not a proven one.

## UNVERIFIED

- U1. Whether Bitbucket's merge API can pin a commit. The adapter says no; the API was not called. If it can, D4981's gap closes.
- U2. Why no pull request in `dimipaun/fugaro` carries a label. That repository is admitted on one host only, so F6 does not explain it. Most of its runs are not orchestrator items. Task RC3 settles it with one traced call.
- U3. Which Bitbucket permission the merge needs, and whether the installation's credential has it. The owner can read it in the Bitbucket workspace settings.
