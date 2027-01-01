# Orchestrator reliability: reconciliation

Amends [spec.md](spec.md) against the code at `af605ab4a2`, 2026-12-23. **Where the two disagree, this file wins.** Spec owner: Dimi Paun.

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
| `pr_ready`, `landing` | `PhaseReview`, which also holds drafts and waiting bumps, so readiness is read from the run's outcome; `landing` is new, as an intent on that phase |
| `landed` | `PhaseDone` |
| `failed` | `PhaseFailed` |
| `needs_human` | `PhaseBlocked` with an open decision waiting on a person |
| `paused` | an item's hold |
| Lease with expiry | `Lease` (`LeaseTTL` 90 s) per orchestrator; per-item claims (`ClaimPath`) across orchestrators |
| Heartbeat | the lease's beat |
| Restart safety for starts | the intent is written before the launch and re-issued under the same run ID (`recovery`) |
| Job completion listener and sweep | `Wakes` on the database streams; the cycle interval is the fallback |
| Verdict call | recipe `merge-judge`: no tools, no checkout, its own job; never launched by a daemon |
| Signed review | the credentials service's `/v1/review/sign` and `/v1/review/verify`; a separate review run's `review.json` is signed today and checked by `VerifyReviewArtifact` |
| Dead-run detection | `orchestratorRunView.Runs` folds a started run whose execution ended with no final record |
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
- **F22 (Gap). Items of imported plans and of the backlog are never labelled.** The cycle labels only the state node's items; the loop over the other nodes skips that step. This is a second cause, and a candidate for U2.
- **F8 (Gap). The reason is lost.** Neither the client's error nor the service's audit line carries it.

## Findings on the design

- **F9 (Wrong). State is in the Realtime Database, not Firestore** (D1220). See D4976.
- **F10 (Wrong). No daemon can merge anything.** `orchestratorTriage.Merge` always returns `ErrTriageUncorroborated`: the changed paths it would judge are the job's own claim.
- **F11 (Wrong). The follow-up and escalation steps are not connected.** `Tick.Ladder` and `Tick.Stalled` are set only by tests. Stalled pull requests are never followed up and no engine is ever raised.
- **F12 (Rule). "Ready", "tests passed" and the changed paths come from the container the agent runs in.** The agent runs as the runner's own user, and `SECURITY.md` says runs of one repository can overwrite each other's records. A hijacked agent can forge all three. See D4975 and D4980.
- **F13 (Exists). Signed reviews are already built.** The service signs only for a run whose identity says `review`, once per run. Two pieces are missing: the verify route does not admit the daemon, and nothing ties a signature to the run the daemon launched.
- **F14 (Gap). Bitbucket's `Merge` refuses**, because the adapter has no way to pin the commit (`ErrMergeNoHeadPrecondition`). See D4981.
- **F15 (Gap). Nothing reads conflicts, required reviews or a pull request's files from the host.** `gitprov.PRInfo` has no such field.
- **F16 (Gap). This repository runs no CI on pull requests.** See D4974. The twelve triages that ended `ci_unknown` do not prove it: F24 gives the same answer.
- **F17 (Gap). An approval covers two runs** (`ApprovalAttempts`), and the resident launcher refuses a task that names an engine. See D4977.
- **F18 (Gap). Many failures have no known cause.** Of 1,545 runs in 30 days that did not end ready, 386 failed on the work, 530 on credentials, budget, policy, infrastructure, time or cancellation, and 629 have no usable cause. Of the 412 marked `unclassified`, 138 are a timed-out implement stage and 64 a spent time budget.
- **F19 (Wrong). `fugaro doctor` reports a running daemon as stopped.** `parseLaunchdStatus` lets a later `state = active` line overwrite `state = running`.
- **F20 (Exists). Two orchestrators cannot act on one item**: the claims already stop it. A test for landing is still needed.
- **F23 (Rule). Two documents refuse what they do not know.** The policy's `orchestrator` block and the state node are decoded strictly, so a new member would stop runs in flight and the credentials service of the release behind. New settings are top-level policy keys; new state is one version bump with a migration.
- **F24 (Gap). The daemon cannot read CI.** The GitHub App's read set has no checks permission, the Bitbucket adapter has no such read, and the triage drops the error. "Cannot read" must never pass for "no checks".
- **F25 (Gap). Another run of the repository can tamper with a review.** It can rewrite the review's `task.json` before the service reads it, move the pull request to another base, or overwrite the judge's brief and answer. A forged record can also name a pull request the run never opened.
- **F28 (Gap). A finished review or judge run would finish the item.** The fold moves the phase for every intent that is not a bump, and reads "succeeded, no pull request" as done.
- **F29 (Gap). A publish drops a policy key it does not copy by name** (`buildProjectPolicy`), and an unset key passes the loosening check.
- **F30 (Gap). The merge permission has a hidden half.** The merge mint reads the branch rules first, with Administration: read, and refuses every merge without it. `docs/git-providers.md` does not list it and `doctor` does not check it. Check 542, which covers it, has not run.
- **F31 (Gap). GitHub does not merge a draft**, and only the ladder's code marks one ready.
- **F26 (Wrong). A job can already merge where the host lets it.** A coding run's GitHub token and the daemon's come from one App with the same two write permissions. A branch rule that stops one stops the other. Signed reviews limit what the daemon merges, not what a hijacked job could merge directly. This plan neither adds nor removes that. See O2.
- **F27 (Gap). The phases have no way back.** `failed` and `blocked` cannot reach `review`, and `review` cannot reach `queued`, so neither a judged landing nor a rework could be recorded.
- **F21 (Gap). The only notification sink is the log**, and `fugaro watch` shows nothing about the orchestrator.

## Decisions

All answered by the owner on 2026-12-23.

| # | Question | Answer |
| --- | --- | --- |
| D4970 | Modules and order | `root-causes`, `breaker`, `stall-guard`, `landing`, `next-move`, `agent-interface`. `landing` waits until the first three hold in real use. As recommended |
| D4971 | The existing breaker | Removed. No progress becomes a `degraded` health line plus per-task deadlines; `fugaro update` closes any open breaker question. As recommended |
| D4972 | Ladder or engine climb | **Neither. The judge picks the next move from a list the daemon computes.** The owner's proposal; amends spec §1 and §9 |
| D4973 | When the judge runs | Only on a pull request that is not ready. A ready one was already reviewed. Amends spec §8.1. As recommended |
| D4974 | The CI gate where the host reports no checks | The job's own recorded test pass on that commit counts. A failing check blocks; a pending one waits. As recommended. **Made precise after review**: this applies when the host answers "none", never when the checks cannot be read (F24), and only where the base branch has no checks either: just after a push, "none" can mean "not started" |
| D4975 | Ready pull requests on security paths | Land with no person. **Amended by D4980** after F12 was found |
| D4976 | State store | The Realtime Database stays. As recommended |
| D4977 | What one approval covers | Up to a per-task limit, 5 runs by default, split pieces included, inside the project's caps. As recommended. **Amended 2027-01-01 by the owner:** only a person's approval starts a new count. An agent's session gives the first approval of an item; its later ones go on with the runs left, and once those are used up only the owner approves it again. This narrows D1225 as amended 2026-11-29, which let a session give both ([state-v10.md](state-v10.md)) |
| D4978 | No engines defined | The default engine is used. Where engines exist, `strength` ranks them; "higher" is the next strength, and a run with no engine counts as below the lowest (D4573) |
| D4979 | Split pieces | Inherit the original approval, within its scope and what is left of its limit |
| D4980 | How far to trust a ready pull request | A project setting, the **landing policy** (below). The owner's proposal. **Amended on 2027-01-01**: some paths always wait for a person (below) |
| D4981 | Bitbucket | Re-check the head, then merge, accepting a gap of about a second. **Not the recommendation** (which was to ask a person) |

### The landing policy (D4980)

| Value | A ready pull request lands when |
| --- | --- |
| `in-job` | the job's own review and tests passed |
| `signed-sensitive` (default) | the same, plus a signed separate review if it touches a security path |
| `signed-all` | every pull request has a signed separate review |
| `manual` | a person says so |

The owner confirmed the four names and the default on 2026-12-23. LD10 made the default `signed-sensitive`; it was `manual` until the safeguards had passed. Only a policy node that was read and has no `landing_policy` takes it: a missing or unreadable node, `null` or an unknown value is `manual`. The value lives in the published project policy and never in a repository's `fugaro.yaml`. Moving towards `in-job` needs the owner's own terminal. The other gates apply under every value.

**Always a person (the owner's ruling of 2027-01-01).** A pull request that changes agent instructions, `fugaro.yaml`, `.fugaro/`, CI files, `CODEOWNERS` or `SECURITY.md` waits for a person under every value, even after a signed review that ships: for these, D5461 wins over D4980. The list is `sensitivity.MergeFloor`, by file name in any folder, and both names of a renamed file count. `CODEOWNERS` is on it because it decides the required reviews the gate relies on. A list of changed files that is empty or may be cut counts as touching it. A change whose rigor is `critical`, or could not be read, waits the same way (D2037): the level comes from `fugaro.yaml` at the base and the project's layer, for the files that changed. The tasks that the daemon gave the run that opened the pull request and the last one, and that run's record, only raise it. A task that is gone or was changed counts as unread. The gate decides this before a review starts, so none is paid for. The person's word for that commit (`fugaro orchestrator land`) lands it with no signed review, as under `manual`, and every other gate applies.

**A signed review.** The daemon launches a separate review run at the head. That run's verdict is signed by the credentials service, as any separate review's is today. The daemon lands only when the signature verifies, the run is the one it launched, and repository, pull request, head, base and task digest all match. The daemon compares that digest with the task it wrote, so a rewritten task never counts (F25). A signature proves which run said it, not that the reviewer was right.

**A security path** is one that `sensitivity.Floor`, the project's rows or the repository's own `security:` rows name, read at the base branch.

### The next move (D4972)

Code settles these with no judge:

| What happened | Move |
| --- | --- |
| Infrastructure failure | retry on the same engine, 2 tries (this document's number) |
| Credential, budget or policy stop | ask a person, naming the fix |
| Merge conflict | a rebase run |
| Ready | the landing gates |
| Failed with no pull request | restart on the next engine, or the same one where there is none, while the limit allows; then ask a person |

Everything else goes to the judge, which picks one of the moves the daemon offers:

| Move | Offered when |
| --- | --- |
| land, with follow-ups | tests passed on that head, no open high correctness or security finding, no security path, and the landing policy is not `manual` |
| rework the branch, same or higher engine | runs and budget remain; the same engine at most once |
| restart from the base, same or higher engine | the same limits |
| split | once per task; a piece is never split |
| ask a person | always |

The daemon gives it facts: age, runs and money spent, what the task blocks, whether it gates a release, rigor. Pull request text is untrusted and cannot set them. An invalid answer or a timeout is retried once, then goes to a person. It never lands by default. Each answer is signed for its run, and stored with its facts and head. The limits "the same engine at most once" and "split once" were put to the owner with the design.

## Resolutions

One defensible answer each; not put to the owner.

- R1. Breaker state and health live in one new node, `orchestrator/<id>/health`. The state node is near its size cap, and the subtree's read rule already covers a sibling.
- R2. "Down" is worked out by the reader from a stale lease beat. **The desktop notification for "down" is left out**: nothing suitable runs while the daemon is dead.
- R3. Required reviews are enforced by the host at the merge. A refusal becomes `needs_human` with the host's reason.
- R4. Rate limits and permission errors never raise the engine and never count as work failures.
- R5. The signed review applies to `land` picked by the judge too, under `signed-all`.
- R6. `internal/stalled`, the ladder and the triage's merge path are deleted once `next-move` works, not before.
- R7. The bump work of `docs/prerelease-wait` keeps its behaviour. A pull request waiting on an upstream release is not landed.
- R8. `SECURITY.md` states every loosened trust in the same release: LD5 writes the Bitbucket merge, LD10 the rest. LD7 lands nothing by default until LD10.
- R9. A judge's words are quoted as untrusted wherever a coding run reads them: the judge read a diff anybody could have written.
- R10. `land` by a person supplies the person's word under `manual`. It skips no other gate, and the patch layer refuses it from an agent session.
- R11. State version 8 is raised by `fugaro update`, after the credentials service is deployed. Until then the daemon keeps version 7.
- R12. Until `next-move` ships, a conflict, or a signed review that does not ship, goes to a person.
- R13. A pull request opened before the upgrade has no recorded base. It goes to a person once, naming why.
- R14. The old triage and the decision agent's failed-item cases stop when `next-move` ships, so one thing decides.

## Open tensions

- **T1. `in-job` landing and F12.** Outside security paths, the default policy still lands on a record a hijacked agent could forge. The owner accepted this for those paths. The changed-file list comes from the host, so an agent cannot hide a security path.
- **T2. "Tests passed" is the job's own word wherever the host reports no checks**, under every policy value and on security paths too. A signed review does not cover it. The owner chose this in D4974; CI on pull requests closes it.
- **T3. A short gap on GitHub too.** The merge pins the head, not the base, so a pull request moved to another base after the last read could still land. `SECURITY.md` states it.

## Open items

- O1. Five cloud runs on finished tasks started on 2026-12-23 between 18:25 and 18:32 UTC. Answering the breaker question at that time relaunched items of 12-09 and 12-12. That is the likely cause, not a proven one.
- O2. **A job's token can merge what the daemon can (F26).** The usual answer is a second GitHub App that only the daemon uses, with branch rules that let only it merge. Outside this spec; the owner's to decide.
- O3. LD2, LD5 and LD11 widen what the orchestrator may ask of the credentials service; LD11 includes read access to a repository's whole contents on GitHub. `.claude/rules/credentials-service.md` asks for the owner's go; approving each task is that go.
- O4. The restart of a failed run with no pull request is this document's choice, not a question the owner was asked. The judge cannot take it: its answer is signed only for a pull request.
- O5. The round 3 fixes have had no fourth review; three rounds is the limit.

## UNVERIFIED

- U1. Whether Bitbucket's merge API can pin a commit. The adapter says no; the API was not called. If it can, D4981's gap closes.
- U2. Why no pull request in `dimipaun/fugaro` carries a label. That repository is admitted on one host only, so F6 does not explain it. Most of its runs are not orchestrator items. F22 is a candidate. Task RC8 settles it with one traced call.
- U3. Which Bitbucket permission the merge needs, and whether the installation's credential has it. The owner can read it in the Bitbucket workspace settings.
