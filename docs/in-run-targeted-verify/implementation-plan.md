# In-run targeted verification: implementation plan

**Status: plan only. Nothing is implemented and no task is approved; each needs the owner's go by name.** Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

Contract-first pass: the planning switch was read (`fugaro settings planning.decoupling`); TV1 is the contract (two environment names and one record field), so TV2 and TV3 run side by side behind it.

## 1. Conventions

Point, don't restate: `CLAUDE.md`. Targeted tests only. Independent components ignore what they do not know: a command that ignores the two variables behaves as today, and `scope` is an added record field. No confirmation step. No edit under `.github/workflows/`.

## 2. Tasks

### TV1: verify tells its command where to measure from
- Acceptance: `verify.Run` sets `FUGARO_VERIFY_BASE` (the head of the last passing test record that is an ancestor of HEAD, else empty) and `FUGARO_VERIFY_SCOPE` (`since`, or `run` for the final run) in the command's environment, and the record carries `scope`.
- Files: `internal/verify/verify.go`, `internal/verify/verify_test.go`, `internal/cli/verify.go` (`--final`).
- Tests: `TestVerifyPassesTheLastPassingHeadAsBase`, `TestVerifyFinalSetsScopeRun`, `TestVerifyWithoutAPriorRecordSetsNoBase`.
- Command: `go test ./internal/verify/ -run 'TestVerify' -count=1`
- Depends on: none. Reviewer tier: standard. Owner-run: no.

### TV2: the run's last verify is the final one
- Acceptance: before the outcome is decided the runner runs one test verify with scope `run`, and a record of scope `since` never satisfies "tests passed on the final commit" (U1 first).
- Files: `internal/runner/gate.go`, `internal/runner/outcome.go`, their tests.
- Tests: `TestARunEndsWithAFinalVerifyOfTheWholeRun`, `TestASinceRecordDoesNotMakeAPullRequestReady`.
- Command: `go test ./internal/runner/ -run 'TestARunEndsWith|TestASinceRecord' -count=1 -timeout 30m`
- Depends on: TV1. Reviewer tier: security (the ready decision). Owner-run: no.

### TV3: this repository's test command reads them
- Acceptance: `commands.test` measures from `FUGARO_VERIFY_BASE` when it is set and the scope is `since`, and from the base branch otherwise; an unset variable is today's behaviour.
- Files: `fugaro.yaml`, `scripts/verify_select_test.go`.
- Tests: `TestVerifySelectMeasuresFromTheGivenBase`, `TestVerifySelectWithoutABaseIsToday`.
- Command: `go test ./scripts/ -run 'TestVerifySelect' -count=1`
- Depends on: TV1. Reviewer tier: standard. Owner-run: no.

### TV4: cut the compile's memory peak
- Acceptance: the `internal/cli` invocations no longer overlap and the compile is capped (`GOGC`, `-p`, `GOMAXPROCS`); the measured peak of a documents-only change is recorded in `docs/test-time/measurement.md`.
- Files: `fugaro.yaml`, `docs/test-time/measurement.md`.
- Command: `go test ./scripts/ -run 'TestVerifySelect' -count=1`; the peak is measured by a run.
- Depends on: TV3 (same file). Reviewer tier: standard. Owner-run: the measurement run.

### TV5: the docs and the status row
- Acceptance: `docs/design/v1.md` names the two scopes, `docs/status.md` gets the row, and the Docs tests pass.
- Files: `docs/design/v1.md`, `docs/status.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Depends on: TV2, TV3. Reviewer tier: light. Owner-run: no.

### TV6: the final verify trusts a chain of passing records (D3503)
- **Hold (2026-12-14, D4185 of [fixes-after-0-41-0](../fixes-after-0-41-0/reconciliation.md)):** T4 there is built on TV6's branch, and the two merge back to back into one release. Without T4, a `since` verify's base comes from files the agent can write, and a chain over it would let a forged file make a commit verified. No release ships TV6 alone. That plan's T9 then hardens the chain rule.
- Acceptance: `verify.Record` gains `base_sha`, the commit `FUGARO_VERIFY_BASE` named (empty: measured from the base branch); `latestVerifiedTest` also accepts a passing clean-tree record of scope `since` (or its passing failure re-run) whose `base_sha` is itself verified by the same rule, ending at a record with no `base_sha`, every link with the same `scope_filter`; `finalVerify` runs no verify when the head already has one, and logs one line naming the records it trusted. A record written before `base_sha` existed breaks the chain, so the final verify runs.
- Files: `internal/verify/verify.go`, `internal/runner/outcome.go`, `internal/runner/gate.go`, their tests, `schemas/` if the record has one.
- Tests: `TestAChainOfPassingRecordsVerifiesTheCommit` (F7's run as the fixture: whole change and its re-run on A, since-A on B, no final verify on B), `TestAChainWithAFailedLinkRunsTheFinalVerify`, `TestAChainAcrossScopeFiltersRunsTheFinalVerify`, `TestARecordWithoutBaseSHABreaksTheChain`.
- Command: `go test ./internal/verify/ ./internal/runner/ -run 'TestAChain|TestARecordWithoutBaseSHA|TestASinceRecord|TestARunEndsWith' -count=1 -timeout 30m`
- **Limit (TV6's review, 2026-12-14):** the chain reads only the runner's own records (D3980), and the agent's own `fugaro verify` records are not among them, so a run like F7's still makes its final verify. T3 and T4 of [fixes-after-0-41-0](../fixes-after-0-41-0/) close it (D4181: the runner serves the agent's verify).
- Depends on: TV2 (merged). Reviewer tier: security (the ready decision). Owner-run: no.

### TV7: the verify table says what a re-run ran (D3504)
- Acceptance: a record with `rerun` reads "re-ran N of M" in the pull request's verify table, N `len(retried)`, M `tests`; other rows are unchanged; no record field changes. The console's run screen is its own task.
- Files: `internal/runner/report.go`, its test.
- Tests: `TestTheVerifyTableSaysWhatAReRunRan`.
- Command: `go test ./internal/runner/ -run 'TestTheVerifyTable' -count=1 -timeout 30m`
- Depends on: none. Reviewer tier: light. Owner-run: no.

### TV8: a build-failure re-run frees the job's own cache first (D3505)
- Acceptance: before rebuilding a `[build failed]` package, `scripts/verify-rerun.sh` deletes the `GOCACHE` entries written since the job started and keeps the baked ones; a re-run with no `[build failed]` ID touches nothing; the script's header and `docs/test-time/measurement.md` say why (F9).
- Files: `scripts/verify-rerun.sh`, `scripts/verify_rerun_test.go`, `docs/test-time/measurement.md`.
- Tests: `TestVerifyRerunFreesTheJobsOwnCacheOnABuildFailure`, `TestVerifyRerunKeepsTheCacheForATestFailure`.
- Command: `go test ./scripts/ -run 'TestVerifyRerun' -count=1 -timeout 30m`
- Depends on: none. Reviewer tier: standard. Owner-run: no.

## 3. Levels and critical path

L0 TV1. L1 TV2, TV3. L2 TV4, TV5. L3 TV6, TV7, TV8 (added 2026-12-13; the rest is merged; no two share a file). Critical path TV1, TV2, TV5 (TV1, TV3, TV4 is as long). No level holds two writers of one file.
