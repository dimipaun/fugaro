# Implementation plan: environment faults

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

**Status: nothing is implemented; all four tasks approved by the owner on 2026-12-27, none launched: work starts on the owner's word.** T3 and T4 still wait for Check 1810. Shaped by D5480 (no rerun on the base commit), D5481 (stop at the second memory kill), D5482 (no new class), D5483 (a cut-off test does not block the count).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. A test name below that is not in the code today is new.
- **Always:** the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` when a doc or schema changes. **Ask first:** a new dependency, a record field this plan does not name. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a configuration key, a new failure class, a gate on an older reader.

## Global constraints and review focus

- A failed test, and a package that did not compile, still end `tests_failed` (T1's `TestClassifiesAnUnfinishedSuite`).
- An unreadable counter changes nothing (T3's `TestMemoryUnreadable`).
- A halt, a cancel and Docker's stop keep their endings (T3 keeps the existing `NoDocker` tests' assertions).
- Every new line a person reads is redacted and at most 140 characters.

## Slice 1: `unfinished-suite`

### T1: a suite that did not finish says so
- Acceptance: R1. A test command that failed, wrote results and named no failed test sets `Incomplete`, gets the last verify's second whole attempt, and ends the run `unverified_final_commit` with the reason `the test suite did not finish: the command failed and named no failed test`.
- Files: `internal/verify/verify.go`, `internal/verify/shards.go`, `internal/verify/incomplete_test.go`, `internal/failure/verify.go`, `internal/failure/failure_test.go`, `internal/runner/outcome.go`, `internal/runner/outcome_test.go`, `internal/runner/finalverify_flake_test.go`, `internal/runner/rebase.go`, `internal/runner/rebase_test.go`, `docs/failure-classes/design.md`.
- Size: eleven files, five of them tests; the class, its reason and its table row are one rule.
- Reuses: `unnamedFailure`, `finished` and `killed` in `internal/verify`; `ReasonVerifyTimeout`'s pattern in `outcome.go`.
- Interfaces: produces two in-memory fields on `verify.Record` (`json:"-"`), set in `verify.go` and `shards.go` from this verify's own reports: `Unfinished bool` (R1's class rule, read by `ClassForVerify`) and `OwnFailure bool` (a test failed by its own name, by A2), used by T3.
- Tests: `TestUnfinishedSuite` (sharded and not; a carried failure; a failed shard with no report beside one that passed; a cut-off test beside `[incomplete]`), `TestClassifiesAnUnfinishedSuite` (with results, killed without, exit 1 without, `[build failed]`, `[no test results]`), `TestDecideNamesAnUnfinishedSuite`, `TestFinalVerifyRunsAnUnfinishedSuiteAgain`, `TestRebaseNamesAnUnfinishedSuite`; `TestAnUnfinishedLastVerifyRunsWholeAgain` keeps its reasons.
- Command: `go test ./internal/verify/ ./internal/failure/ -count=1 && go test ./internal/runner/ -run 'Unfinished|Decide|FinalVerify' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestClassifiesAnUnfinishedSuite` answers `tests_failed`.
- Depends on: none.
- Commit: `feat(failure): a suite that did not finish is not failing tests`
- Reviewer tier: standard.

## Slice 2: `out-of-memory`

### T2: the live check that a job can see a memory kill
- Acceptance: `scripts/live-checks/check1810.sh` launches one sandbox run whose test command records the kill counters and peaks before and after a child is killed for memory, prints which sources moved, and exits 0 only if a kill counter did. The check's Setup puts the probe in as the sandbox repository's test command and takes it out after, as Check 1800's does. Its test runs it against fakes.
- Files: `scripts/live-checks/check1810.sh` (new), `scripts/live-checks/check1810_test.sh` (new), `scripts/live-checks/lib/allow/check1810.gcloud` (new), `scripts/live_checks_test.go`, `docs/gcp-live-checklist.md`, `docs/coordinator/README.md`, `docs/periodic-reviews/README.md`.
- Size: seven files; the last four are the checklist's own pins.
- Reuses: `scripts/live-checks/check1702.sh` as the pattern.
- Tests: `check1810_test.sh`, through `TestLiveCheckScripts`.
- Command: `bash scripts/live-checks/check1810_test.sh && go test ./scripts/ -run TestLiveCheckScripts -timeout 30m -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestLiveCheckScripts` names a script that does not exist.
- Depends on: none.
- Commit: `test(live): Check 1810, a job sees its memory kills`
- Reviewer tier: standard.
- Owner-run: Check 1810, `sh scripts/live-checks/check1810.sh`. One paid run on `sandbox`.

### T3: name a memory kill, stop at the second
- Acceptance: R2, R3 and R4. After the first counted kill the agent's verify answer says `the tests ran out of memory`. The second in a run stops it with class `environment` and `The tests ran out of memory (8Gi, job profile standard): give the workflow a larger job_profile.`, naming the smallest larger profile when there is one. The last verify runs again whole after a counted kill.
- Files: `internal/runner/memory.go` (new), `internal/runner/memory_test.go` (new), `internal/runner/nodocker.go`, `internal/runner/nodocker_stop_internal_test.go`, `internal/runner/verifyserve.go`, `internal/runner/gate.go`, `internal/runner/yield.go`, `internal/runner/rebase.go`, `internal/runner/export_test.go`, `internal/runner/runner.go`, `internal/failure/failure.go` (the class's comment), `docs/failure-classes/design.md`.
- Size: twelve files; the shared stop is renamed at each point that reads it (`stopForEnvironment`, `stoppedForEnvironment`, `errEnvironment`), and lands with its second user.
- Reuses: `stopForDocker`'s body, `noDockerReason`'s clip, `projectpolicy.Policy.ProfileFor`, `backend.MemoryGiB`.
- Interfaces: consumes `Record.OwnFailure` (T1). Produces `readMemory() (kills int64, peak uint64, ok bool)`, from the sources Check 1810 names, used by T4.
- Tests, on fixture files: `TestMemoryKillGoesOnThenStops` (served, at the last verify, with no report, a Go test cut off beside `[incomplete]`), `TestMemoryKillBesideAFailedTest` (in a package that finished: no stop), `TestMemoryKillInARebase`, `TestMemoryUnreadable`, `TestMemoryReasonNamesALargerProfile` (one, none, no profile job); the existing `NoDocker` tests.
- Command: `go test ./internal/runner/ -run 'Memory|NoDocker' -count=1 && go test ./internal/failure/ -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestMemoryKillGoesOnThenStops` ends `unverified_final_commit`.
- Depends on: T2 (behaviour: the owner's answer names the source, or drops this slice); T1 (behaviour: `OwnFailure`; and two files, `rebase.go` and `docs/failure-classes/design.md`).
- Commit: `feat(runner): stop a run whose tests run out of memory`
- Reviewer tier: standard.

### T4: show peak memory
- Acceptance: each stage's timing carries `peak_memory_bytes` when it could be read, sampled while the stage and its verifies run, and absent when not; the run record carries `memory_limit_bytes` when the run has a profile; `diagnose` and the status section print the peak, beside the limit when there is one.
- Files: `internal/runstore/runstore.go` (`StageTiming.PeakMemoryBytes *int64`, `Record.MemoryLimitBytes *int64`), `schemas/result.schema.json`, `internal/runner/memory.go`, `internal/runner/memory_test.go`, `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/cli/diagnose.go`, `internal/cli/diagnose_test.go`.
- Size: eight files; one figure from the reader to its two prints.
- Interfaces: consumes `readMemory` (T3).
- Tests: `TestStagePeakMemory` (read, unreadable), `TestStatusSectionPrintsPeakMemory`, `TestDiagnosePrintsPeakMemory`.
- Command: `go test ./internal/runner/ -run PeakMemory -count=1 && go test ./internal/cli/ -run 'PeakMemory|Docs' -count=1 && go test ./schemas/ ./internal/runstore/ -count=1`
- Red step: `TestStagePeakMemory` finds the field absent.
- Depends on: T3 (behaviour: the reader; and one file, `memory.go`).
- Commit: `feat(diagnose): show each stage's peak memory`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks | Waits for |
| --- | --- | --- |
| 1 | T1, T2 | nothing |
| 2 | T3 | T1, T2 and Check 1810 |
| 3 | T4 | T3 |

Critical path: 3 tasks, T1 or T2, then T3, then T4.

| Shared file | Writers, in level order |
| --- | --- |
| `docs/failure-classes/design.md`, `internal/runner/rebase.go` | T1 (1), T3 (2) |
| `internal/runner/runner.go`, `memory.go`, `memory_test.go` | T3 (2), T4 (3) |

## Dependencies broken and kept

The decoupling pass is on and broke none. T3 waits for a fact only a real job can give, and for what T1 decides. T4 prints what T3 reads; a contract for one function would add two tasks to save one.

The estimate: `fugaro plan graph` prints none in an agent's session, where it answers in JSON. In a terminal, `fugaro plan graph --plan docs/environment-faults/implementation-plan.md` prints it. It is informational and reserves no budget.

## Checks

- **Check 1810** (T2, owner-run, one paid run on `sandbox`): a process in a job can read its memory kills and a peak (U1). Before T3.

## After deploy

None. `fugaro update` is the whole upgrade; an older job image keeps today's behaviour until it is rebuilt.

## Considered and declined

- Rerunning failed tests on the base commit, with its `--on-base` flag and its excused tests: D5480.
- Patterns, a full base run, a repeat breaker, an agent's declaration: out of the spec's scope.
