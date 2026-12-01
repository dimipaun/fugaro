# Implementation plan: the stalled-pull-request follow-up

Builds `spec.md` as amended by `reconciliation.md` (D3620 to D3624 answered 2026-12-01; D3625 to D3627 open). **Nothing is implemented and no task is approved**; each needs the owner's explicit go. Base `8c09bc2ef`.

## Conventions

`CLAUDE.md`: laconic messages, no prompt, hermetic tests, no `.github/workflows` edit, a field never changes meaning (the run record gains values of `failure_class`, no field is retyped), independent components ignore what they do not know. A security-path change gets the mandatory independent review.

Boundaries. Always: every launch has a title; every follow-up spends under the budget and spawn caps. Ask first: a new policy key. Never: a retry of `no_credential`; a landing on a security path without the person's word; a third attempt.

## Global constraints and review focus

- The same failure class twice stops (pinned by SF2's table test).
- A held-item retry never exceeds 2 (SF2, SF4).
- A hand-launched run is an item with an implicit approval of 2 (SF3).
- Landing off a security path only, on a passing final verify and a ship review (SF2, SF4).

## Slices and tasks

**Slice A: it knows why it stopped.** SF1. **Slice B: it decides.** SF2. **Slice C: it acts.** SF3, SF4. **Slice D: it says so.** SF5, SF6 (wait on D3625, D3626).

### SF1: the failure classes
- Acceptance: a run that ends on a verify timeout, a stage timeout, a crash or a missing credential records `failure_class` `verify_timeout`, `stage_timeout`, `crash` or `no_credential`; every other class is as before.
- Files: `internal/failure/failure.go`, `internal/failure/verify.go`, `internal/failure/failure_test.go`, `schemas/run-summary.schema.json`.
- Interfaces: produces the four class names (`failure.VerifyTimeout`, `StageTimeout`, `Crash`, `NoCredential`).
- Tests: `TestClassifiesATimedOutVerifyStep`, `TestClassifiesAStageTimeout`, `TestClassifiesAMissingCredential`, `TestClassifiesAnAgentCrash`.
- Command: `go test ./internal/failure/ -count=1`.
- Red step: the verify-timeout case classifies as `tests_failed` today.
- Depends on: none.
- Commit: `failure: a verify timeout, a stage timeout, a crash and a missing credential are classes (D3623)`.
- Reviewer tier: standard.

### SF2: the decision
- Acceptance: given a stalled PR's runs in order, `stalled.Decide` returns launch, land or stop(reason, setting): 2 attempts per PR; the same class twice stops and names its setting; `no_credential` never launches; a security path never lands; a passing final verify with a ship review lands.
- Files: `internal/stalled/decide.go` (new), `internal/stalled/decide_test.go` (new).
- Interfaces: consumes run rows (`failure.Class`, outcome, verify, review verdict); produces `Decision`.
- Tests: `TestDecideTable`.
- Command: `go test ./internal/stalled/ -count=1`.
- Red step: the table fails to compile until `Decide` exists.
- Depends on: SF1 (kept: it reads the class names).
- Commit: `stalled: the decision to follow a stalled pull request up, land it or stop (D3622, D3623, D3624)`.
- Reviewer tier: standard.

### SF3: a launch is an item
- Acceptance: `fugaro run` records the work item with an implicit approval of 2 attempts, so the daemon sees it; a launch that already has an approval is unchanged.
- Files: `internal/cli/run.go`, `internal/orchestrator/state.go`, `internal/cli/run_item_test.go` (new).
- Interfaces: produces the item record `nextAttempt` reads.
- Tests: `TestARunLaunchRecordsAnItemWithTwoAttempts`.
- Command: `go test ./internal/cli/ -run TestARunLaunchRecordsAnItem -count=1`.
- Red step: no item exists after a launch today.
- Depends on: none.
- Commit: `run: a launch registers a work item with two attempts (D3620)`.
- Reviewer tier: opus, mandatory independent review (approval is a write guard).

### SF4: the daemon acts
- Acceptance: a daemon tick over an item whose PR is stalled calls `stalled.Decide` and starts the follow-up (`--pr`), lands, or records the stop; one test drives two failures of one class to a stop line.
- Files: `internal/orchestrator/stalled_tick.go` (new), `internal/orchestrator/tick.go`, `internal/orchestrator/stalled_tick_test.go` (new).
- Interfaces: consumes SF2's `Decide` and SF3's item.
- Tests: `TestATickFollowsAStalledPullRequestUp`, `TestTwoVerifyTimeoutsStop`.
- Command: `go test ./internal/orchestrator/ -run 'TestATickFollows|TestTwoVerifyTimeouts' -count=1`.
- Red step: a stalled item starts nothing today.
- Depends on: SF2, SF3 (kept: it calls one and reads the other).
- Commit: `orchestrator: a stalled pull request is followed up, landed or stopped (D3620, D3622, D3624)`.
- Reviewer tier: opus, mandatory independent review.

### SF5: the stop is said (waits on D3625)
- Acceptance: `fugaro orchestrator status` and the orchestrator document carry one line per stopped PR: the class of each attempt and the one setting to change.
- Files: `internal/cli/orchestrator_cmd.go`, `internal/cli/orchestrator_stalled_test.go` (new).
- Tests: `TestStatusNamesAStoppedPullRequest`.
- Command: `go test ./internal/cli/ -run TestStatusNamesAStopped -count=1`.
- Red step: no such line today.
- Depends on: SF4.
- Commit: `status: a stopped pull request names its classes and the setting to change`.
- Reviewer tier: standard.

### SF6: the skill text (waits on D3626)
- Acceptance: the `working` skill tells an agent to follow a stalled PR up, read the class first, at most 2, never on a security path without the person's word; `landing` points to it; the plugin tests pass.
- Files: `plugin/skills/working/SKILL.md`, `plugin/skills/landing/SKILL.md`.
- Tests: `TestPluginSkillsLintClean`.
- Command: `go test ./plugin/ -count=1`.
- Red step: the lint's pinned sentence for the new line.
- Depends on: SF4 (kept: it names the behavior).
- Commit: `skills: follow a stalled pull request up yourself`.
- Reviewer tier: opus, mandatory independent review (plugin skills).

## Parallel execution

Level 0: SF1, SF3. Level 1: SF2. Level 2: SF4. Level 3: SF5, SF6. Critical path SF1, SF2, SF4, SF5.

| File | Tasks |
| --- | --- |
| `internal/orchestrator/tick.go` | SF4 |
| `internal/orchestrator/state.go` | SF3 |
| `internal/cli/run.go` | SF3 |

No level holds two writers of one file.

## Dependencies broken and kept

None broken: each edge needs behavior or a name, not only an interface (SF2 reads SF1's class names, which are the whole of the interface, and a contract task would be larger than SF1). Kept: SF1 to SF2, SF2 and SF3 to SF4, SF4 to SF5 and SF6.

## Estimate

`fugaro plan graph` line: see the pull request body; informational, reserves no budget.

## Checks and after-deploy steps

No owner-run check. After deploy: `fugaro update` (a release-actions entry in SF4's pull request: the daemon's new behavior needs the updated installation).
