# Implementation plan: a person's commits are theirs

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

**Status: plan only. Nothing is implemented and no task is approved; each needs the owner's explicit go.** Shaped by D5490 (a mark in `launch.json`), D5491 (the retry stays, on an untouched pull request) and D5492 (the gate and the runner's check).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. A test name below that is not in the code today is new.
- **Always:** the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` when a doc or schema changes. **Ask first:** a record field this plan does not name, a new dependency. **Never:** a new member in the task file (D4827), a configuration key, a question to the user, a `.github/workflows` edit, a live cloud action by an agent.

## Global constraints and review focus

- A run that is not a follow-up behaves exactly as today (T4's `TestAFirstRunChecksNothing`).
- A release bump, the ladder's rebase and a new approval still launch on a pull request that moved on (T1's `TestTheGateCoversRetriesOnly`).
- Bitbucket answers 12-digit commit names: every comparison with the host goes through `gitprov.SameCommit` (T1's `TestAPersonsPushStopsTheRetry`).
- Every read that fails protects the commit: no launch, a commit more on the list, no allowance, no push.
- Every line a person reads is redacted and at most 140 characters.

## Slice 1: `gate`

### T1: a retry starts only on an untouched pull request
- Acceptance: R1 and R2. A retry, its re-issue and the ladder's `escalate` start nothing when the host's head is not the last pushed head, or when the newest launched run that is not a review is not the item's own. The item ends blocked, with no approval left and one of these notes: `PR #12 has commits no run pushed; continue it with fugaro run --pr 12`, `run ab12 on PR #12 is not this item's; continue it with fugaro run --pr 12`. An unreadable head, or no recorded `pushed_head`, is `ErrFollowUpBusy`.
- Files: `internal/orchestrator/followup_launch.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/retry_pr_test.go`, `internal/cli/orchestrator_followup.go`, `internal/cli/orchestrator_followup_test.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_test.go`, `internal/cli/orchestrator_ladder_launch.go`, `internal/cli/orchestrator_run.go`, `plugin/skills/working/reference/followup.md`.
- Size: ten files, three of them tests; the request, its two callers and the one launcher are one rule.
- Reuses: `resolvePR` (`Runs[0]`, `Previous`), `followUpRefused` and `followUpBusy`, `itemRunIDs`, `orchestratorTriage.provider` for the host, `gitprov.SameCommit`.
- Interfaces: `FollowUpRequest` gains `Retry bool` and `Own []string`. `Starter.launch` fills them from the state: `Retry` when an earlier attempt that is not a bump stands under the intent's approval. The ladder's launcher sets `Retry` for `escalate` alone. `orchestratorLauncher` gains `pullRequest func(ctx context.Context, repo string, pr int) (gitprov.PRInfo, error)`, set in `orchestrator_run.go`; nil answers busy for a retry.
- Tests: `TestAPersonsPushStopsTheRetry` (GitHub's and Bitbucket's commit names), `TestALaterRunStopsTheRetry` (by hand, ended ready and draft), `TestTheItemsOwnRunsDoNotStopTheRetry` (its ladder rebase, its resumed attempt, a later review), `TestAnUnreadHeadWaits` (busy, blocked after 24 hours), `TestTheGateCoversRetriesOnly`, `TestAStoppedRetryIsNotPlannedAgain` (two cycles, one after a restart).
- Command: `go test ./internal/orchestrator/ -run 'Retry|FollowUp' -count=1 && go test ./internal/cli/ -run 'StopsTheRetry|StopTheRetry|UnreadHeadWaits|TheGateCovers|OrchestratorFollowUp|ResidentF' -count=1 && go test ./plugin/ -count=1`
- Red step: `TestAPersonsPushStopsTheRetry` launches the follow-up.
- Depends on: none.
- Commit: `fix(orchestrator): do not retry on a pull request that moved on (#7345)`
- Reviewer tier: opus; it guards a person's work.

### T2: `fugaro run` says it retries, and marks a person's own text
- Acceptance: R3 and D5490. A launch recorded as a work item prints `If it fails, a running orchestrator retries it once, unless the pull request has moved on.` on stderr, and nothing when it was not recorded. `fugaro run --pr N` with text or `--task-file`, and without `--review-run`, writes `person_instructed: true` to `launch.json`. The daemon, the ladder and `--retry` never write it. A resume copies the paused run's.
- Files: `internal/cli/run.go`, `internal/cli/run_item_test.go`, `internal/cli/resume_task.go`, `internal/cli/followup_test.go`, `internal/cli/followup_resume_nopr_test.go`, `internal/runstore/launch.go`, `plugin/skills/working/reference/launch.md`.
- Size: seven files, two of them tests; both halves are what one launch says about itself, and both edit `run.go`.
- Reuses: `withIssuerAttempt`'s pattern, a per-launch fact carried on the context into `launchRun`.
- Interfaces: produces `runstore.Launch.PersonInstructed bool` (`json:"person_instructed,omitempty"`), read by T4.
- Tests: `TestALaunchSaysItIsRetried` (recorded, not recorded, absent from `--json`'s stdout), `TestAPersonsTextIsMarked` (text, `--task-file`, no text, `--review-run`, `--retry`), `TestAResumeKeepsTheMark`.
- Command: `go test ./internal/cli/ -run 'ALaunchSaysItIsRetried|APersonsTextIsMarked|AResumeKeepsTheMark|ARunLaunchRecords|Docs' -count=1 && go test ./internal/runstore/ ./plugin/ -count=1`
- Red step: `TestALaunchSaysItIsRetried` finds no line.
- Depends on: none.
- Commit: `feat(run): say that a launch is retried, and mark a person's own text (#7345)`
- Reviewer tier: standard.

## Slice 2: `push-check`

### T3: know which commits are a person's
- Acceptance: R4. A follow-up's and a resume's record carries `follow_up.person_commits`, full commit names, oldest first: the previous record's list and what was added since its `pushed_head`, without merges and without commits of the base branch. With no list on the previous record it walks back through `previous_run`; a record it cannot read, or a `pushed_head` no longer on the branch, makes every commit left unexplained a person's. A rebase run's record holds the new names. The follow-up's system prompt names the commits, at most 20 and then a count, and says they are part of the change and not judged against the brief.
- Files: `internal/runner/personcommits.go` (new), `internal/runner/personcommits_test.go` (new), `internal/runner/followup.go`, `internal/runner/session.go`, `internal/runner/rebase.go`, `internal/runstore/runstore.go`, `schemas/result.schema.json`, `schemas/schemas_test.go`, `internal/followup/prompt.go`, `internal/followup/prompt_test.go`.
- Size: ten files, three of them tests; the list, its record field and the lines that show it.
- Reuses: `Store.Sibling` and `ReadRecord`; `sessionGit`; `followup.SystemPromptLines`, which the implement and fix stages both carry; `MaxMovedCommits` for the bound.
- Interfaces: produces `runstore.FollowUp.PersonCommits []string` (`json:"person_commits,omitempty"`) and, in memory, `run.follow.personCommits []string`, both read by T4 and T5.
- Tests: `TestPersonCommits` (two follow-ups with a person's commits before each; a base merge; no list; an unreadable record; a force-push; a commit under the launcher's own name made by a run), `TestPersonCommitsSurviveARebase` (clean and through a conflict), `TestAResumeKeepsPersonCommits`, `TestSystemPromptNamesPersonCommits`.
- Command: `go test ./internal/runner/ -run 'PersonCommits' -count=1 && go test ./internal/followup/ ./internal/runstore/ ./schemas/ -count=1`
- Red step: `TestPersonCommits` finds the field absent.
- Depends on: none.
- Commit: `feat(runner): record which commits are a person's (#7345)`
- Reviewer tier: opus; it edits an agent's prompt.

### T4: never push over a person's commit
- Acceptance: R5, R6 and R8. `run.push` refuses a commit in which a file change of a listed commit, in place when the run started, applies forward and not in reverse. A run marked `person_instructed` may have undone it by the end of its implement stage, and no later. A refused run ends `failed`, outcome `draft`, class `unclassified`, reason `the run undid a person's commit 1a2b3c4 (app.go), so nothing was pushed`; its work is saved, the pull request keeps its state and gets one note. A check that cannot run refuses too, and says so.
- Files: `internal/gitops/undone.go` (new), `internal/gitops/undone_test.go` (new), `internal/runner/undone.go` (new), `internal/runner/undone_test.go` (new), `internal/runner/cancelnow.go`, `internal/runner/followup.go`, `internal/runner/rebase.go`, `internal/runner/prflow.go`, `plugin/skills/working/reference/followup.md`.
- Size: nine files, two of them tests; one rule at the one push, its two endings and the stage boundary it reads.
- Reuses: `TrackedChanges`' temporary index and its neutral git settings; `saveWork`; `endRebase`; the note `pushFollowUp` posts for a foreign tip; `Store.ReadLaunch`.
- Interfaces: consumes `run.follow.personCommits` (T3) and `Launch.PersonInstructed` (T2). Produces `func (r *Repo) Undone(ctx context.Context, commits []string, start, head string) ([]UndoneChange, error)` with `type UndoneChange struct{ Commit, Path string }`, and `errUndone` in the runner.
- Tests: `TestUndone` (every row of the spec's table; a binary file; a new file deleted; a commit already undone at the start), `TestAFixRoundsRevertIsNotPushed` (with and without the mark), `TestAPersonMayAskForARevert`, `TestAnUnmarkedImplementRevertIsNotPushed`, `TestAPauseDoesNotPushARevert`, `TestARebaseThatDropsAPersonsCommitIsNotPushed`, `TestAnUnreadCheckIsNotPushed`, `TestAFirstRunChecksNothing`.
- Command: `go test ./internal/gitops/ -run Undone -count=1 && go test ./internal/runner/ -run 'NotPushed|NotPushARevert|MayAskForARevert|AFirstRunChecksNothing' -count=1 && go test ./plugin/ -count=1`
- Red step: `TestAFixRoundsRevertIsNotPushed` pushes the revert.
- Depends on: T3 (behaviour: the list it checks; and two files, `followup.go` and `rebase.go`); T2 (interface: one field; T2 is one level up already); T1 (one file: `followup.md`).
- Commit: `fix(runner): never push over a person's commit (#7345)`
- Reviewer tier: opus; a write guard.

### T5: a person's commit is not out of scope
- Acceptance: R7. On a follow-up, the review prompts of all three levels name the person's commits and say they are part of the change, made after the brief. A `beyond` or `differs` finding on a file that only listed commits changed is recorded as a deferral of source `person`, shown on the pull request, never handed to a fix round, and does not hold back `ready`: in every mode, with a judge and without. A finding with another scope or none, and one on a file a run changed too, is handled as today.
- Files: `internal/runner/personfindings.go` (new), `internal/runner/personfindings_test.go` (new), `internal/runner/triage_stage.go`, `internal/runner/outcome.go`, `internal/runner/runner.go`, `internal/runstore/runstore.go`, `internal/runstore/runstore_test.go`, `schemas/result.schema.json`.
- Size: eight files, two of them tests; one rule from the round to the record.
- Reuses: `triageOutcome` and `triageRound`, the one answer the three levels read; `rememberDeferred`; `withDeferred`; `ChangedPathsBetween`.
- Interfaces: consumes `run.follow.personCommits` (T3). Produces `runstore.TriageSourcePerson` (`person`).
- Tests: `TestAScopeFindingOnAPersonsCommitIsDeferred` (no judge, a judge that would block, an unconfigured repository; at each level), `TestAPersonsBugIsStillFixed`, `TestAMixedFileIsHandledAsToday`, `TestReviewPromptNamesPersonCommits`.
- Command: `go test ./internal/runner/ -run 'PersonsCommitIsDeferred|PersonsBugIsStillFixed|MixedFileIsHandled|ReviewPromptNamesPersonCommits|Triage' -count=1 && go test ./internal/runstore/ ./schemas/ -count=1`
- Red step: `TestAScopeFindingOnAPersonsCommitIsDeferred` starts a fix round.
- Depends on: T3 (behaviour: the list; and two files, `runstore.go` and `result.schema.json`).
- Commit: `fix(review): a person's commit is not out of scope (#7345)`
- Reviewer tier: opus; an agent's prompt and readiness.

## Parallel execution

| Level | Tasks | Waits for |
| --- | --- | --- |
| 1 | T1, T2, T3 | nothing |
| 2 | T4, T5 | T3; T4 also T1 and T2 |

Critical path: 2 tasks, T3 then T4.

| Shared file | Writers, in level order |
| --- | --- |
| `plugin/skills/working/reference/followup.md` | T1 (1), T4 (2) |
| `internal/runner/followup.go`, `internal/runner/rebase.go` | T3 (1), T4 (2) |
| `internal/runstore/runstore.go`, `schemas/result.schema.json` | T3 (1), T5 (2) |

## Dependencies broken and kept

The decoupling pass is on and broke none. T4 and T5 act on the list T3 builds, and share files with it. T4 needs only a field of T2, and a contract for it would add two tasks and shorten nothing: T4 waits for T3 anyway.

The estimate: `fugaro plan graph` prints none in an agent's session, where it answers in JSON. In a terminal, `fugaro plan graph --plan docs/persons-commits/implementation-plan.md` prints it. It is informational and reserves no budget.

## Checks

None is taken. Every part is proved without an account, on the fake host and scratch repositories.

## After deploy

None. `fugaro update` is the whole upgrade. An older job image has the gate and not the push check until it is rebuilt.

## Considered and declined

- Refusing any pull request a person pushed to (D5492): it breaks "push a small commit, then continue".
- Allowing every implement stage to undo, or none (D5490).
- A new failure class for the refused push: `unclassified` with its reason is what a rebase that pushes nothing uses.
- Registering a follow-up launched by hand as a work item: the gate reads the pull request's runs.
- Catching every partial rewrite of a person's lines: the spec leaves it out.
