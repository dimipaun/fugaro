# Implementation plan: reuse passed tests

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**; each needs the owner's explicit go. The answers that shaped it: D5140 to D5143.

## Conventions

- Always: targeted tests, `docs/ground-rules/`, comments that say why, a message under 140 characters.
- Ask first: any behaviour beyond the reconciliation.
- Never: a change that lets a failed, unclean, picked or selected test count; a live call by an agent; a secret-shaped literal in a test.
- `internal/runner` is not opted in to test labels. `internal/cli` is: a new test file there carries `//fugaro:labels`.

## Constraints every task inherits

- Any doubt runs the suite: a missing, unreadable or different record is never an error and never ends a run.
- An inherited record never enters `Record.Verify`, `verify/<n>.json` or this run's record numbers (F6).
- The check gate and the rebase step read this run's own records only (F5).

## Review focus

- A forged or edited record cannot make a pull request ready: the `runner` mark, the match and the base are each checked (T2).
- A failed test newer than the pass, on the same commit, wins over the pass (T2).
- A pull request retargeted to another base inherits nothing (T2).
- The conflict-resolving agent cannot choose the rebase's test command (T1).
- `fugaro verify test` with uncommitted changes always runs (T3).
- The check gate's command still runs after an inherited pass (T5).

## Tasks

### T1: a rebase run stores a test record a later run can trust
- Acceptance: a rebase run's `result.json` and `verify/<n>.json` hold its test, marked `runner`, with scope `run`, `base_sha` the base commit it was put on and `head_sha` the pushed head. A `workflow.json` the resolving agent rewrote does not change the command. A run whose tests fail stores its record too.
- Files: `internal/runner/rebase.go`, `internal/runner/rebase_test.go`.
- Reuses: `verifyRecords` and `uploadVerifyRecords`, as `finalize` calls them; `Options.Settings` as `finalVerify` passes it.
- Interfaces: consumes nothing new. The verify takes a copy of `r.verifySettings` with `BaseSHA` set to `baseSHA`, and `Final: true`. The record is set before `storeEnded`, on every ending after the test ran.
- Tests: `TestRebaseStoresItsVerifyRecord` (scope, base, head, mark, the uploaded file), `TestRebaseStoresAFailedVerify`, `TestRebaseVerifyIgnoresARewrittenWorkflowFile`.
- Command: `go test ./internal/runner/ -run 'TestRebase|TestRecipeRebase' -count=1`
- Red step: `TestRebaseStoresItsVerifyRecord` fails: the record holds no verify.
- Depends on: none.
- Commit: `fix(runner): a rebase run stores its test record, from its own settings (#6704)`
- Reviewer tier: opus with a mandatory independent review (a later run's readiness rests on this record).

### T2: a follow-up inherits an earlier run's passed test
- Acceptance: a follow-up that starts on a commit its chain passed runs no last verify there and can end ready; after a new commit, its tests measure from the inherited pass and its last verify trusts the chain. It inherits nothing in every case the reconciliation's **Which records**, **The rule** and **What matches** exclude, for a local run, or for an implement stage with no fence (F10). `inherited_verify` is on the record exactly when something was inherited, and `final_verify_reused` is never set to an inherited number.
- Files: `internal/runner/inherit.go` (new), `internal/runner/inherit_test.go` (new), `internal/runner/runner.go` (the field, the call, `Decide`, the change-set verdict), `internal/runner/gate.go` (`finalVerify`, `verifyRecord`), `internal/runner/prflow.go` (`verifiedHead`), `internal/runner/shadow.go`, `internal/runner/outcome.go` (`chainText` names the run), `internal/verify/verify.go`, `internal/verify/shards.go`, `internal/runstore/runstore.go`, `schemas/result.schema.json`, `schemas/schemas_test.go`. Over five files: one accessor, and the readers that must all move to it at once.
- Reuses: `verifiedChainOn`, `latestVerifiedTest`; the walk of `publishedBefore`; `shardEnvPairs`; `redactAll`.
- Interfaces: produces `runstore.InheritedVerify{RunID string; N int; HeadSHA string; Tests int; Flaky []string}` as `Record.InheritedVerify`, JSON `inherited_verify`; `verify.Record.FromRun string` with `json:"-"`; `verify.ScopeFilterText`, the exported `scopeFilterText`; `func (r *run) inheritVerifies(ctx context.Context)`, called at the end of bootstrap, after `prepareFollowUp` or `prepareResume`; `func (r *run) trustedVerifyRecords() []verify.Record`, the inherited records and then this run's own.
- Tests: `TestAFollowUpInheritsAPassedTest` (no last verify, ready, the field), `TestAnInheritedPassIsABase` (a new commit: scope `since` from the start, no last verify), `TestAChainAcrossTwoRunsIsInherited`, `TestNothingIsInheritedOnAnyDoubt` (a table: unmarked, failed, a later failure, unclean, picked, selected, another workflow, config, launch variable, scope or base, no config digest, an unreadable record, a local run), `TestAnotherImageBuildStillInherits`, `TestAnInheritedPassVerifiesTheChangeSetMember`.
- Command: `go test ./internal/runner/ -run 'Inherit|TestAChainAcross|TestARunEndsWithAFinalVerify|TestTheReportedRun|TestDecide' -count=1 && go test ./internal/verify/ ./internal/runstore/ ./schemas/ -run 'Scope|Shard|Record|Schema' -count=1`
- Red step: `TestAFollowUpInheritsAPassedTest` fails: the suite ran.
- Depends on: none.
- Commit: `feat(runner): a follow-up inherits an earlier run's passed test (#6704)`
- Reviewer tier: opus with a mandatory independent review (it decides readiness).

### T3: a repeated test of a passed commit answers at once
- Acceptance: a served `fugaro verify test`, with or without `--final`, on a clean HEAD this run's records already verify runs no command, does not freeze the agent, writes no record and answers passed with the reconciliation's line. An unclean tree, `--rerun-failed`, `--shard`, build and lint run as today, and so does a commit whose newest test failed.
- Files: `internal/runner/verifyserve.go`, `internal/runner/verifyserve_test.go`, `docs/design/v1.md` (§4.3, one sentence).
- Reuses: `verifiedChainOn`, `verifyServer.state`.
- Interfaces: consumes `runnerVerifyRecords`. Produces `passedAlready(chain []verify.Record) string`, the line.
- Tests: `TestServedVerifyAnswersAtOnceOnAPassedCommit`, `TestServedVerifyRunsOnAnUncleanTree`, `TestServedVerifyRunsAgainAfterAFailure`, `TestServedRerunAndPickStillRun`.
- Command: `go test ./internal/runner/ -run 'TestServed' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestServedVerifyAnswersAtOnceOnAPassedCommit` fails: the command ran twice.
- Depends on: none.
- Commit: `feat(runner): a repeated test of a passed commit answers at once (#6704)`
- Reviewer tier: standard.

### T4: say which run's tests passed
- Acceptance: when the run made no test of its own on the head it reports and that head is the inherited one, the status section reads "tests passed on `<sha>` (from run `<id>`)", with the flaky tests as today, and the report's Tests line and verify table, `diagnose` and `runs show` name the run too. A test of this run's own on that head is shown instead. `runs show --json` and `diagnose --json` carry `inherited_verify`. The run ID and test names are escaped and redacted as a record's text is.
- Files: `internal/runner/prflow.go`, `internal/runner/report.go`, `internal/runner/report_verify_test.go`, `internal/cli/diagnose.go`, `internal/cli/diagnose_test.go`, `internal/cli/runs_show.go`, `internal/cli/runs_show_test.go`. Over five files: one line, in each place a person reads it.
- Reuses: `verifyPart`, `testsLine`, `verifyTable`, `verifyOf`.
- Interfaces: consumes `Record.InheritedVerify` (T2).
- Tests: `TestTheStatusSectionNamesTheInheritedRun`, `TestTheReportNamesTheInheritedRun`, `TestAnOwnTestIsShownOverAnInheritedOne`, `TestDiagnoseNamesTheInheritedRun`, `TestRunsShowNamesTheInheritedRun`.
- Command: `go test ./internal/runner/ -run 'TestTheStatusSection|TestTheReport|TestAnOwnTest|Verify' -count=1 & go test ./internal/cli/ -run 'TestDiagnose|TestRunsShow|TestLaconic' -count=1 & wait`
- Red step: `TestTheStatusSectionNamesTheInheritedRun` fails with "no test run yet".
- Depends on: T2, for the record field, and for `prflow.go`, which both write.
- Commit: `feat(runner): name the run whose tests a follow-up inherited (#6704)`
- Reviewer tier: standard.

### T5: join them, and prove the reported case
- Acceptance: the served verify reads `trustedVerifyRecords`, for the answer and for the base. End to end: a first run left a draft, a rebase run puts it on a moved base, and a follow-up whose agent commits nothing and calls `fugaro verify test` reviews and ends ready with the test command run once in all, in the rebase. The same follow-up with a `check: test` gate runs the gate's command. The docs say it.
- Files: `internal/runner/verifyserve.go`, `internal/runner/inherit_e2e_test.go` (new), `docs/design/v1.md` (§4.2 and §4.3), `docs/in-run-targeted-verify/README.md` (one line pointing here).
- Reuses: `followUpHarness`, `rebaseTask`, `resolveTheConflict`; the served fixture's `startVerifyServer`, since the test binary has no fence.
- Interfaces: consumes T1's stored record, T2's `trustedVerifyRecords` and T3's answer.
- Tests: `TestAFollowUpAfterARebaseDoesNotRerunTheSuite`, `TestTheCheckGateStillRunsAfterAnInheritedPass`, `TestServedVerifyNamesTheInheritedRun`.
- Command: `go test ./internal/runner/ -run 'TestAFollowUpAfterARebase|TestTheCheckGateStill|TestServed' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestServedVerifyNamesTheInheritedRun` fails: the command ran.
- Depends on: T1, T2 and T3, for their behaviour.
- Commit: `feat(runner): a follow-up on a passed commit goes straight to review (#6704)`
- Reviewer tier: opus with a mandatory independent review (readiness, end to end).

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | T1, T2, T3 |
| L1 | T4, T5 |

Critical path: T2, then T5.

**Shared files.** No level holds two writers of one file.

| File | Writers |
| --- | --- |
| `internal/runner/prflow.go` | T2 (L0), T4 (L1) |
| `internal/runner/verifyserve.go`, `docs/design/v1.md` | T3 (L0), T5 (L1) |

**Edges kept.** T2 to T4: only the record field is needed, but a contract for one struct would lengthen the path, and both write `prflow.go`. T1, T2 and T3 to T5: T5 proves their behaviour together.

**Edges broken.** None. The decoupling pass is on; no break shortens the path.

**Contract changes anticipated.** None.

**Release order.** T1 lands in the same release as T2, or before it. T2 is safe without T1: it finds no rebase record and runs the suite.

## Estimate

None quoted: in an agent's session `fugaro plan graph` prints its JSON, which holds no estimate line. The read reports two levels and a critical path of two tasks.

## Checks and after-deploy steps

No live check: T5 proves the case hermetically. No operator step: `fugaro update` as always.

## Considered and declined

- Requiring the same image build (D5142).
- Skipping implement, or reviewing inside the rebase run (D5140, D5141).
- Inheriting selected passes (F8): their file list is not stored, and they are time-budgeted already.
- An age limit on a pass: the commit, the configuration and the base decide.
