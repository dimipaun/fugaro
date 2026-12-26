# Implementation plan: reuse passed tests

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**; each needs the owner's explicit go. The answers that shaped it: D5140 to D5145.

## Conventions

- Always: targeted tests, `docs/ground-rules/`, comments that say why, a message under 140 characters.
- Ask first: any behaviour beyond the reconciliation.
- Never: a change that lets a failed, unclean or picked test count, or a selected one for a file it did not run; a live call by an agent; a secret-shaped literal in a test.
- `internal/runner` is not opted in to test labels. `internal/cli` is: a new test file there carries `//fugaro:labels`.

## Constraints every task inherits

- Any doubt runs the suite: a missing, unreadable or different record is never an error and never ends a run.
- An inherited record never enters `Record.Verify`, `verify/<n>.json` or this run's record numbers (F6).
- The check gate and the rebase step read this run's own records only (F5).

## Review focus

- A record with no `runner` mark makes nothing ready (T2).
- A failed test newer than the pass, on the same commit, wins over the pass, whatever its scope (T2).
- A red test gate on an inherited commit never ends ready without a passing test (T2).
- A pull request retargeted to another base inherits nothing (T2).
- The conflict-resolving agent cannot choose the rebase's test command (T1).
- `fugaro verify test` with uncommitted changes always runs (T3).
- A file no passed test lists always runs, and an inherited selection alone never makes a commit ready (T6).
- A gate an earlier run left red on the commit is a failure, though its record has no `runner` mark (T2).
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
- Acceptance: a follow-up that starts on a commit its chain passed whole runs no last verify there and can end ready; after a new commit, a test the runner makes measures from the inherited pass, and the last verify trusts the chain. Every exclusion in the reconciliation's **Resolutions** holds. A red test gate drops what was inherited, and the last verify runs. `inherited_verify` is written as stated, and `final_verify_reused` is never set to an inherited number. Selections are T6's: until then a selected record is not inherited.
- Files: `internal/runner/inherit.go` (new), `internal/runner/inherit_test.go` (new), `internal/runner/runner.go` (the field, the call, `Decide`, the change-set verdict), `internal/runner/gate.go` (`finalVerify`, `verifyRecord`, `runGate`), `internal/runner/outcome.go` (`latestVerifiedTest`; `chainText` names the run), `internal/runner/outcome_test.go`, `internal/verify/verify.go`, `internal/verify/shards.go`, `internal/verify/shards_test.go`, `internal/runstore/runstore.go`, `schemas/result.schema.json`, `schemas/schemas_test.go`, `SECURITY.md` (D5145, in two or three sentences), `website/content/security.md` (regenerated as `.claude/rules/credentials-service.md` says). Over five files: one accessor, and the readers that must all move to it at once.
- Reuses: `verifiedChainOn`; the walk of `publishedBefore`; `redactAll`.
- Interfaces: produces `runstore.InheritedVerify{RunID string; N int; HeadSHA string; Tests int; Flaky []string; Selected, Total int}` as `Record.InheritedVerify`, JSON `inherited_verify` (`selected` and `total` are omitted when 0); `verify.Record.FromRun string` with `json:"-"`; `verify.ScopeFilterText` and `verify.ShardEnvPairs`, exported from `scopeFilterText` and `shardEnvPairs`; `func (r *run) inheritVerifies(ctx context.Context)`, called in `Run` after `preflight` and before the mode switch; `func (r *run) trustedVerifyRecords() []verify.Record`, the inherited records oldest first and then this run's own; `func (r *run) dropInherited()`.
- Tests: `TestAFollowUpInheritsAPassedTest` (no last verify, ready, the field), `TestAnInheritedPassIsABase` (a fixed lint gate, as `TestTheReportedRunReusesItsSinceVerify`: scope `since` from the start, no last verify), `TestAChainAcrossTwoRunsIsInherited`, `TestAnInheritedOnlyRunIsWalkedPast`, `TestNothingIsInheritedOnAnyDoubt` (a table: unmarked, failed, a later failure of each scope and a picked one, an earlier run's red gate, unclean, picked, another workflow, config, launch variable, scope, publication input or base, a release bump, a redacted value, no config digest, an empty base, a paused run between, one that had itself inherited too, an unreadable record or task, an A/B pair), `TestARedGateDropsTheInheritedPass`, `TestAnotherImageBuildStillInherits`, `TestAnInheritedPassVerifiesTheChangeSetMember`, `TestAFailedTestIsTheLatest`.
- Command: `go test ./internal/runner/ -run 'Inherit|TestAChain|TestAFailedTest|TestVerifyFailed|TestARunEndsWithAFinalVerify|TestTheReportedRun|TestDecide|TestFollowUp' -count=1 && go test ./internal/verify/ ./internal/runstore/ ./schemas/ -run 'Scope|Shard|Record|Schema' -count=1 && go test ./internal/cli/ -run 'Docs|TestWebsiteSecurity' -count=1`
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
- Command: `go test ./internal/runner/ -run 'TestTheStatusSection|TestTheReport|TestAnOwnTest|Verify' -count=1 && go test ./internal/cli/ -run 'TestDiagnose|TestRunsShow|TestLaconic' -count=1`
- Red step: `TestTheStatusSectionNamesTheInheritedRun` fails with "no test run yet".
- Depends on: T2, for the record field.
- Commit: `feat(runner): name the run whose tests a follow-up inherited (#6704)`
- Reviewer tier: standard.

### T5: join them, and prove the reported case
- Acceptance: the served verify reads `trustedVerifyRecords`, for the answer and for the base. End to end: a first run left a draft, a rebase run puts it on a moved base, and a follow-up whose agent commits nothing and calls `fugaro verify test` reviews and ends ready with the test command run once from the rebase run on, in the rebase. The same follow-up with a `check: test` gate runs the gate's command, and after a red gate `fugaro verify test` runs the suite. The docs say it.
- Files: `internal/runner/verifyserve.go`, `internal/runner/inherit_e2e_test.go` (new), `internal/runner/export_test.go`, `docs/design/v1.md` (§4.2, §4.3, and the follow-up's outcome rule, which says "this run's own verification"; §4.3 also says `latestVerifiedTest` never reads a `failed` record, and it now reads one that failed), `docs/run-env.md` (an earlier run's pass may stand for the final verify), `docs/in-run-targeted-verify/README.md` (one line pointing here).
- Reuses: `followUpHarness`, `rebaseTask`, `resolveTheConflict`. The test binary has no fence, so `serveVerify` gives the agent no socket: `export_test.go` gains `RunHandle.ServeVerify`, which calls `startVerifyServer` with a fake freeze.
- Interfaces: consumes T1's stored record, T2's `trustedVerifyRecords` and T3's answer.
- Tests: `TestAFollowUpAfterARebaseDoesNotRerunTheSuite`, `TestTheCheckGateStillRunsAfterAnInheritedPass`, `TestServedVerifyRunsAfterARedGate`, `TestServedVerifyMeasuresFromTheInheritedPass` (a new commit: scope `since`, `base_sha` the inherited head), `TestServedVerifyNamesTheInheritedRun`.
- Command: `go test ./internal/runner/ -run 'TestAFollowUpAfterARebase|TestTheCheckGateStill|TestServed' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestServedVerifyNamesTheInheritedRun` fails: the command ran.
- Depends on: T1, T2 and T3, for their behaviour.
- Commit: `feat(runner): a follow-up on a passed commit goes straight to review (#6704)`
- Reviewer tier: opus with a mandatory independent review (readiness, end to end).

### T6: a selection inherits by file
- Acceptance: with `test_selection` on, a selected record stores the files it was handed, redacted. A verify, the last one and the served one, leaves out the files already passed on HEAD, as the reconciliation's **Files already passed** says, for this run's records and inherited ones; none left runs nothing. A follow-up on a commit whose selection passed runs only the files its own list adds, and ends ready. A failed test on HEAD, an unclean tree or a new commit brings the whole list back. The report says how many files passed before. The gate and `--rerun-failed` are unchanged.
- Files: `internal/runner/selection.go` (`coveredEnd`), `internal/runner/selection_test.go`, `internal/runner/inherit.go`, `internal/runner/inherit_test.go`, `internal/runner/gate.go`, `internal/runner/verifyserve.go`, `internal/runner/verifyserve_test.go`, `internal/runner/runner.go` (`redactRecords`, which must copy the selection it redacts, and caps the lists), `internal/runner/report.go`, `internal/runner/testhistory.go` (a shortened list credits no saved time), `internal/runner/testhistory_test.go`, `internal/verify/verify.go`, `schemas/result.schema.json`, `schemas/schemas_test.go`, `docs/repo-settings.md`, `docs/design/v1.md` (§4.3, and T4's `diagnose --json` field), `docs/test-selector/reconciliation.md` (D5006 points here). Over five files: one rule, its two callers, and the stored field.
- Reuses: the loop of `coveredEnd`, taken out as the one reading of the files passed on HEAD.
- Interfaces: consumes T2's `trustedVerifyRecords` and `inheritVerifies`, and T5's served answer. Produces `RecordSelection.Files` as JSON `files,omitempty`; `RecordSelection.PassedBefore int`, JSON `passed_before,omitempty`, and the same field on `verify.TestSelection`; `func (r *run) passedFiles(ctx context.Context) (files map[string]bool, newest *verify.Record)`.
- Tests: `TestASelectionIsInheritedByFile` (a list with one more file: that file alone runs, ready), `TestAFullyPassedSelectionRunsNothing`, `TestAFailureBringsTheWholeListBack`, `TestASelectedPassIsNoBaseForALaterCommit`, `TestARepeatedSelectionRunsOnlyWhatIsLeft` (one run), `TestAStoredSelectionIsRedacted`, `TestARecordWithNoFilesIsNotInherited` (one an older release wrote), `TestAnInheritedSelectionAloneIsNotReady` (only the reserve left, and a malformed report), `TestStoredFileListsAreCapped`, `TestAnEmptyListWithNoPassStillRuns`, `TestARebaseRunsItsWholeSelection`, `TestAShortenedListSavesNoTime`.
- Command: `go test ./internal/runner/ -run 'Selection|Selected|TestAFullyPassed|TestAFailureBrings|TestARecordWithNoFiles|TestServed|Inherit|TestStoredFile|TestAnEmptyList|TestARebaseRuns|TestAShortened' -count=1 && go test ./internal/verify/ ./schemas/ -run 'Selection|Schema' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestASelectionIsInheritedByFile` fails: the whole list ran.
- Depends on: T2 for the load, T4 for `report.go`, which both write, T5 for the served answer.
- Commit: `feat(runner): a selection inherits the files that already passed (#6704)`
- Reviewer tier: opus with a mandatory independent review (it decides readiness).

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | T1, T2, T3 |
| L1 | T4, T5 |
| L2 | T6 |

Critical path: T2, T5, T6.

**Shared files.** No level holds two writers of one file.

| File | Writers |
| --- | --- |
| `internal/runner/verifyserve.go` | T3 (L0), T5 (L1), T6 (L2) |
| `docs/design/v1.md` | T3 (L0), T5 (L1), T6 (L2) |
| `internal/runner/verifyserve_test.go` | T3 (L0), T6 (L2) |
| `internal/runner/report.go` | T4 (L1), T6 (L2) |
| `internal/runner/inherit.go`, `inherit_test.go`, `runner.go`, `gate.go`, `internal/verify/verify.go`, `schemas/result.schema.json`, `schemas/schemas_test.go` | T2 (L0), T6 (L2) |

**Edges kept.** T2 to T4: only the record field is needed, but a contract for one struct would lengthen the path. T1, T2 and T3 to T5: T5 proves their behaviour together. T2, T4 and T5 to T6: it extends the behaviour of T2 and T5, in the files all three write.

**Edges broken.** None. The decoupling pass is on; no break shortens the path.

**Contract changes anticipated.** None.

**Release order.** T1 lands in the same release as T2, or before it. T2 is safe without T1: it finds no rebase record and runs the suite. It is safe without T5: a served test then runs again, and a failure there wins. T1 to T5 can ship without T6: a workflow with `test_selection` then works as today.

## Estimate

None quoted: in an agent's session `fugaro plan graph` prints its JSON, which holds no estimate line. The read reports three levels and a critical path of three tasks.

## Checks and after-deploy steps

No live check: T5 proves the case hermetically. No operator step: `fugaro update` as always.

## Considered and declined

- Requiring the same image build (D5142).
- Skipping implement, or reviewing inside the rebase run (D5140, D5141).
- A mark that every agent stage was fenced: whoever could forge a record could forge the mark (D5145).
- Storing the file list only in the test history (`tests.json`): it has one row per file for the whole run, not per commit.
- An age limit on a pass: the commit, the configuration and the base decide.
