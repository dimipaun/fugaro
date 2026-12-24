# Test selector: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins.

**Status: nothing is implemented, and no task is approved.** Each needs the owner's explicit go. Shaped by D5000 (two budgets, 10m and 30m), D5001 (Actions read), D5002 (runs merge), D5003 (a failed end run leaves a draft; not the recommendation) and D5004 (coder's model). D5005-D5017 are resolutions. The spec's phases are kept as slices, but as several task PRs each, not one.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/credentials-service.md` (T9).
- **Always:** `gofmt`, `vet`, hermetic tests (`gcpfake`, `testutil`, `t.TempDir()`), a fake model, `//fugaro:labels` where the package is opted in.
- **Ask first:** a new dependency, a new IAM grant, a new bucket prefix.
- **Never:** edit `.github/workflows/`, a secret-shaped literal, a live cloud action by an agent, delete a failing test.

## Constraints and review focus

| Risk | Pinned by |
| --- | --- |
| The whole suite runs as a fallback | T4, T14 |
| A selector refusal halts a run | T8 |
| Concurrent runs lose history | T3 |
| Artifacts, test names, file paths and summaries are untrusted | T2, T4, T5, T10, T11 |
| A selector call ends the running stage | T8 |
| The agent edits its own selection file | T13 |
| The Actions token reaches the agent | T9 |
| A small loop run stands in for the end run | T13 |
| Update with runs in flight; record formats only gain fields | I1, C1 |

## Slice 1: history

### C1: contract: history, registry and selection shapes
- Acceptance: `RunResult`, `Entry`, `Registry`, `Selection`, interfaces `Store`, `Selector`, `CIRuns` and `Model` func compile; stubs `StubStore` and `StubSelector` return empty values; readers skip unknown fields. Fields include: changed source files (rule 3); PR number and the previous full run's per-test results (D5010); each file's last 20 flaky marks (D5011); misses, cost and the loop/end split (D5008). `CIRuns` also lists the PR numbers merged in a commit range, answered from the run's clone (D5010).
- Files: `internal/testreg/testreg.go`, `internal/testreg/store_stub.go`, `internal/testreg/select_stub.go`, `internal/testreg/testreg_test.go`, `docs/test-selector/contract.md`.
- Interfaces: consumes the code as it is; produces what its acceptance names.
- Tests: `TestRunResultIgnoresUnknownFields`, `TestStubsReturnEmpty`.
- Command: `go test ./internal/testreg/ -count=1`
- Red step: the unknown-field test, before the types exist.
- Depends on: none.
- Commit: `feat(tests): contract: history, registry and selection shapes`
- Reviewer tier: strict (wire format).

### T1: keep JUnit time and file
- Acceptance: `TestCase` carries `Duration` and `File` from `time` and `file`; missing ones are zero.
- Files: `internal/verify/junit.go`, `internal/verify/junit_test.go`.
- Interfaces: consumes the code as it is; produces what its acceptance names.
- Tests: `TestParseJUnitTimeAndFile`.
- Command: `go test ./internal/verify/ -run TestParseJUnit -count=1`
- Red step: the new test.
- Depends on: none.
- Commit: `feat(tests): keep JUnit time and file`
- Reviewer tier: standard.

### T2: map cases to test files
- Acceptance: A Go case, subtest included, maps to its file, `Fuzz` too; other cases map by `file`; an unmapped case is counted, not dropped silently. A JUnit `file` outside the checkout or through a symlink is ignored.
- Files: `internal/testlabels/select.go`, `internal/testreg/cases.go`, `internal/testreg/cases_test.go`.
- Interfaces: consumes T1; produces what its acceptance names.
- Tests: `TestCasesToFiles`.
- Command: `go test ./internal/testreg/ ./internal/testlabels/ -run 'TestCases|TestSelect' -count=1`
- Red step: a Fuzz case that maps to nothing.
- Depends on: T1 (reads the parsed time and file).
- Commit: `feat(tests): map cases to test files`
- Reviewer tier: standard.

### T3: registry store and fold
- Acceptance: Two concurrent folds lose no run's data; a pending file is deleted only after the write that includes it; a fold is idempotent (D5002, D5008, D5011). The registry lives under `cache2/<repo>/_tests/`, which no workflow name can collide with.
- Files: `internal/testreg/store.go`, `internal/testreg/store_test.go`.
- Interfaces: consumes C1; produces what its acceptance names.
- Tests: `TestFoldConcurrent`, `TestFoldIdempotent`.
- Command: `go test ./internal/testreg/ -run TestFold -count=1`
- Red step: two folds over one generation.
- Depends on: C1 (implements `Store`).
- Commit: `feat(tests): registry store and fold`
- Reviewer tier: standard.

### T9: a read-only Actions token
- Acceptance: A separate set with `actions: read` only; run and build tokens are unchanged; an installation without the permission, or a service without the set, yields one line and no failure; the token never reaches the agent's environment; `doctor` names the missing permission (D5001, F3). Only a run of that repository gets it, every other caller is refused and audited; the permission is optional to `doctor` (neither missing-and-failing nor extra); `SECURITY.md` says it also reads workflow logs and artifacts. The route is served to workspace installations too.
- Files: `internal/credsvc/github.go`, `internal/gitprov/github/apptoken.go`, `internal/gitprov/github/installcheck.go`, `internal/gitprov/github/actions_token_test.go`, `docs/git-providers.md`, `internal/credsvc/server.go`, `internal/credsvc/auth.go`, `internal/credsvc/audit.go`, `internal/cli/githubapp.go`, `SECURITY.md`, `website/content/security.md`, `internal/credsvc/scope_workspace.go`.
- Interfaces: consumes the code as it is; produces what its acceptance names.
- Tests: `TestActionsToken*`.
- Command: `go test ./internal/credsvc/ ./internal/gitprov/github/ ./internal/cli/ -run 'ActionsToken|GithubApp|GitHubApp|Docs' -count=1`
- Red step: the set is unknown.
- Depends on: none.
- Commit: `feat(tests): a read-only Actions token`
- Reviewer tier: opus + independent review (credentials).
- Owner-run: in the GitHub App's settings set Actions to Read-only, then accept the request on the installation.

### T10: CI ingest and misses
- Acceptance: Each full run is ingested once; only base-branch runs with `fugaro-junit*` artifacts count; a miss follows D5010 and is counted once; a seeded miss appears by name. A fork's run never counts: the head repository is this one and the event is schedule, dispatch or push.
- Files: `internal/testreg/ingest.go`, `internal/testreg/ingest_test.go`.
- Interfaces: consumes C1, T1, T2; produces what its acceptance names.
- Tests: `TestIngest*`, `TestIngestForkRun`.
- Command: `go test ./internal/testreg/ -run TestIngest -count=1`
- Red step: the seeded miss.
- Depends on: C1 (reads `CIRuns`, writes through `Store`); T1 (parses artifact JUnit); T2 (files CI results per test file (F2)).
- Commit: `feat(tests): CI ingest and misses`
- Reviewer tier: standard.

### T11: GitHub Actions read client
- Acceptance: Lists a workflow's base-branch runs and downloads artifacts from a fake server; size-capped unzip with no path written from an entry name. Returns each run's head repository and event.
- Files: `internal/gitprov/github/actions.go`, `internal/gitprov/github/actions_test.go`.
- Interfaces: consumes C1; produces what its acceptance names.
- Tests: `TestActionsRuns*`.
- Command: `go test ./internal/gitprov/github/ -run ActionsRuns -count=1`
- Red step: a hostile zip entry.
- Depends on: C1 (implements `CIRuns`).
- Commit: `feat(tests): GitHub Actions read client`
- Reviewer tier: opus + independent review (untrusted input).

### T12: runs record per-file history
- Acceptance: Every verify, the agent's included, leaves per-file results; a run writes `tests.json` and a pending copy; a failed write warns and never fails the run; off without the key. Only the history of this run is written; nothing here trusts it.
- Files: `internal/verify/verify.go`, `internal/runner/testhistory.go`, `internal/runner/testhistory_test.go`, `internal/runner/runner.go`.
- Interfaces: consumes C1, T2, T6; produces what its acceptance names.
- Tests: `TestTestHistory*`, `TestTestHistoryWriteFails`.
- Command: `go test ./internal/runner/ -run TestTestHistory -count=1`
- Red step: no `tests.json` after a fake run.
- Depends on: C1 (writes through `Store`); T2 (needs the mapping's results); T6 (is off without the key).
- Commit: `feat(tests): runs record per-file history`
- Reviewer tier: opus (runner write path).

### T17: this repository's full CI uploads JUnit
- Acceptance: `gotestjunit` converts a saved `-json` stream; the staged step uploads `fugaro-junit-<leg>` on full runs only (F4).
- Files: `internal/verify/gotestjunit/main.go`, `internal/verify/gotestjunit/main_test.go`, `docs/pending-workflows/ci-test-junit.yml.snippet`, `docs/pending-workflows/README.md`.
- Interfaces: consumes the code as it is; produces what its acceptance names.
- Tests: `TestConvertStream`.
- Command: `go test ./internal/verify/gotestjunit/ -count=1`
- Red step: the new test.
- Depends on: none.
- Commit: `feat(tests): this repository's full CI uploads JUnit`
- Reviewer tier: opus + independent review (workflow file).
- Owner-run: copy `docs/pending-workflows/ci-test-junit.yml.snippet` into `.github/workflows/ci.yml` and push.

## Slice 2: registry

### T5: lazy summaries and the tree
- Acceptance: An unchanged hash is never summarized twice; at most 200 files a run; a file with no summary stays selectable (D5014). Files are opened without following symlinks, inside the checkout, size-capped.
- Files: `internal/testreg/summarize.go`, `internal/testreg/summarize_test.go`.
- Interfaces: consumes C1; produces what its acceptance names.
- Tests: `TestSummarizeOnce`, `TestSummarizeCap`, `TestSummarizeSymlink`.
- Command: `go test ./internal/testreg/ -run TestSummarize -count=1`
- Red step: a fake model called twice for one hash.
- Depends on: C1 (writes summaries into `Registry` through `Model`).
- Commit: `feat(tests): lazy summaries and the tree`
- Reviewer tier: standard.

## Slice 3: selector

### T4: budgeted selector
- Acceptance: Order is rules 1-4; rule 1 ignores the budget; loop and end lists come from one ranking; a model error yields rules 1-3 and never the whole suite; a path not in the checkout is dropped; empty says so (D5005, D5007, D5011). A known-flaky file is picked only by rule 1. Names and summaries are data: output is only paths from the list. Within rules 2-4 files rank by likelihood per second; one that does not fit is skipped, not a stop; the end list is the loop list plus further fill.
- Files: `internal/testreg/select.go`, `internal/testreg/select_test.go`.
- Interfaces: consumes C1; produces what its acceptance names.
- Tests: `TestSelectOrder`, `TestSelectBudget`, `TestSelectModelFails`.
- Command: `go test ./internal/testreg/ -run TestSelect -count=1`
- Red step: the model-failure test.
- Depends on: C1 (implements `Selector` over `Registry` and `Model`).
- Commit: `feat(tests): budgeted selector`
- Reviewer tier: standard.

### T6: the `test_selection` config key
- Acceptance: `workflows.<n>.test_selection` holds `loop_budget` (10m), `final_budget` (30m) and `full_ci.workflow`; absent means off (D5000, D5009). Registry and scope tests pass. Over five files because those tests require them together. `test_selection` with sharded `commands.test` is refused (D5016).
- Files: `internal/config/config.go`, `internal/config/scope.go`, `schemas/fugaro.schema.json`, `schemas/settings.schema.json`, `internal/settings/registry.go`, `internal/config/test_selection_test.go`, `internal/config/layer.go`, `internal/config/validate.go`, `schemas/project-repos.schema.json`, `docs/repo-settings.md`, `internal/cli/docs_config_management_test.go`, `internal/settings/meta_workflows.go`, `internal/config/scope_test.go`, `internal/cli/testdata/writer_gaps.golden`.
- Interfaces: consumes the code as it is; produces what its acceptance names.
- Tests: `TestTestSelection`, `TestRegistry*`, `TestScopes*`.
- Command: `go test ./internal/config/ ./internal/settings/ ./schemas/ ./internal/cli/ -run 'TestTestSelection|SettingsMeta|TestRegistry|TestScopes|Schema|Docs|WriterConformance' -count=1`
- Red step: parsing the key fails.
- Depends on: none.
- Commit: `feat(tests): the test_selection config key`
- Reviewer tier: standard.

### T7: the `test-selector` craft
- Acceptance: An unset `test-selector` resolves to the coder's model and access (D5004, F13); no release gate. Mechanical and over five files; the closed set fails to compile or test if split.
- Files: `internal/config/craft.go`, `internal/config/scope.go`, `internal/craft/model.go`, `internal/runner/routing.go`, `internal/settings/registry.go`, `schemas/fugaro.schema.json`, `internal/config/layer.go`, `internal/config/lifted.go`, `internal/engine/resolve.go`, `internal/lift/models.go`, `internal/cli/craft.go`, `internal/cli/project_cmd.go`, `internal/cli/init_craft_migrate.go`, `schemas/craft-ls.schema.json`, `schemas/project-repos.schema.json`, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden`, `internal/config/scope_test.go`, `internal/settings/meta_agent.go`, `internal/settings/meta_layer.go`, `internal/settings/meta_single.go`.
- Interfaces: consumes T6; produces what its acceptance names.
- Tests: `TestCraft*`.
- Command: `go test ./internal/config/ ./internal/craft/ ./internal/engine/ ./internal/lift/ ./internal/settings/ ./schemas/ ./internal/cli/ -run 'Craft|SettingsMeta|WriterConformance|Scopes|Schema|Registry' -count=1`
- Red step: resolving `test-selector` fails.
- Depends on: T6 (same scope, registry and schema files).
- Commit: `feat(tests): the test-selector craft`
- Reviewer tier: opus + independent review (model access).

### T8: a direct call that cannot halt the run
- Acceptance: A selector call over the run cap is refused and the run is not halted; `DirectCall` takes its stage name; every other stage halts as before (D5007, F11). Holds under a lease too (`leaseFailure`): no run, repo or global cap refusal halts; a kill switch still does. The call runs beside a live stage, which keeps its model, cap and report. The side call has its own credential, which never reaches the agent; an agent call cannot use the side stage.
- Files: `internal/gateway/ledger.go`, `internal/runner/directcall.go`, `internal/gateway/nohalt_test.go`, `internal/runner/directcall_test.go`, `internal/gateway/lease.go`, `internal/gateway/gateway.go`.
- Interfaces: consumes the code as it is; produces what its acceptance names.
- Tests: `TestNoHaltStage`, `TestDirectCall*`, `TestSideCallKeepsStage`.
- Command: `go test ./internal/gateway/ ./internal/runner/ -run 'TestNoHalt|TestDirectCall|TestSideCall' -count=1`
- Red step: today the call halts the run.
- Depends on: none.
- Commit: `feat(tests): a direct call that cannot halt the run`
- Reviewer tier: opus + independent review (budget guard).

### T13: selection in the run
- Acceptance: `FUGARO_TEST_SELECTION` is set for every test verify with the loop list, and the end list at the last; reselect only when the changed set (dirty and untracked too) changes; the end verify is skipped only per D5006; a failure still ends a draft (D5003); the PR says `Tests: N of M selected` and that full CI is the backstop; compile time is recorded apart. A selected record is never whole-change (`recordChain`, `wholeChangeRecord`); the runner rewrites the selection file from its own memory before the end verify; an empty selection shows `no tests selected` in the verify record and the PR body. An explicit `--verify-run` wins: the variable is not set (D5013). The check gate, the report commit and the digest step run the whole command: no selection (they check the repository, not a change).
- Files: `internal/runner/selection.go`, `internal/runner/gate.go`, `internal/runner/prflow.go`, `internal/verify/verify.go`, `internal/runner/selection_test.go`, `internal/runner/outcome.go`, `internal/runner/verifyserve.go`, `internal/runner/rebase.go`.
- Interfaces: consumes C1, T12, T6, T7, T8; produces what its acceptance names.
- Tests: `TestSelection*`, `TestSelectionTamper`, `TestSelectionEmpty`, `TestSelectionNotForGate`.
- Command: `go test ./internal/runner/ -run TestSelection -count=1`
- Red step: a passing loop record skipping the end verify.
- Depends on: C1 (calls `Selector`); T12 (same files and the changed-run record); T6 (reads the budgets); T7 (resolves the model); T8 (makes the call).
- Commit: `feat(tests): selection in the run`
- Reviewer tier: opus + independent review (verify gate).

### I1: integration: wire store, selector, summaries and ingest
- Acceptance: Stubs are gone; a run over a seeded registry and fake model stays within budget on a change to a core package; model failure runs rules 1-3; a run at the previous release is unaffected. At bootstrap a run ingests new full CI runs and folds pending files; a later run sees both; a failed ingest warns and never fails the run. Ships the Check 1700 and 1701 scripts, their checklist entries and the turn-on steps under `### For operators`. Wires the commit-range answer to the clone.
- Files: `internal/runner/selection.go`, `internal/runner/testhistory.go`, `internal/testreg/store_stub.go`, `internal/testreg/select_stub.go`, `internal/runner/testselect_e2e_test.go`, `scripts/live-checks/check1700.sh`, `scripts/live-checks/check1701.sh`, `docs/gcp-live-checklist.md`, `docs/releases/*.md`, `internal/testreg/testreg_test.go`, `scripts/live-checks/check1700_test.sh`, `scripts/live-checks/check1701_test.sh`, `scripts/live_checks_test.go`.
- Interfaces: consumes T2, T3, T4, T5, T9, T10, T11, T12, T13, T14, T15; produces what its acceptance names.
- Tests: `TestTestSelectionEndToEnd`, `TestTestHistoryBuilds`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/runner/ ./internal/cli/ -run 'TestTestSelectionEndToEnd|TestTestHistoryBuilds|TestUpdateLeavesARunInFlight' -count=1`
- Red step: the end-to-end test with stubs.
- Depends on: T2 (wired together here); T3 (wired together here); T4 (wired together here); T5 (wired together here); T9 (wired together here); T10 (wired together here); T11 (wired together here); T12 (wired together here); T13 (wired together here); T14 (wired together here); T15 (wired together here).
- Commit: `feat(tests): integration: wire store, selector, summaries and ingest`
- Reviewer tier: opus + independent review.

### T14: `fugaro tests filter`
- Acceptance: Prints Go package and `-run` lines; a long list is split and never widened; an empty selection prints nothing and exits 0 with one line on stderr (D5013).
- Files: `internal/cli/tests_cmd.go`, `internal/cli/root.go`, `internal/testreg/filter.go`, `internal/testreg/filter_test.go`, `website/content/cli-reference.md`, `internal/cli/noprompt_harness_test.go`.
- Interfaces: consumes C1, T2; produces what its acceptance names.
- Tests: `TestFilter*`, `TestCoreCommandsAreInTheReference`.
- Command: `go test ./internal/testreg/ ./internal/clidoc/ ./internal/cli/ -run 'TestFilter|TestCoreCommandsAreInTheReference|TestEveryWritingCommandIsClassified|TestEveryCommandRunsWithClosedStdin' -count=1`
- Red step: 400 names in one package.
- Depends on: C1 (reads `Selection`); T2 (needs test names per file).
- Commit: `feat(tests): fugaro tests filter`
- Reviewer tier: standard.

### T18: turn it on for this repository
- Acceptance: `commands.test` uses the selection when `FUGARO_TEST_SELECTION` is set and behaves as today otherwise; both older rules note the override. `CLAUDE.md` says CI runs on dispatch and nightly (F10). Ships the Check 1702 script and its checklist entry.
- Files: `fugaro.yaml`, `plugin/skills/setup/SKILL.md`, `docs/test-level-selection/README.md`, `docs/in-run-targeted-verify/README.md`, `CLAUDE.md`, `scripts/live-checks/check1702.sh`, `docs/gcp-live-checklist.md`, `scripts/live-checks/check1702_test.sh`, `scripts/live_checks_test.go`, `scripts/verify_select_test.go`.
- Interfaces: consumes I1, T14, T17; produces what its acceptance names.
- Tests: `TestVerifyUsesSelection`, `TestSetupSkill*`, Docs.
- Command: `go test ./plugin/ ./internal/cli/ ./scripts -run 'Setup|Docs|TestVerify|LiveCheck' -count=1`
- Red step: `fugaro validate` on the new key.
- Depends on: I1 (needs the behaviour); T14 (the command calls `tests filter`); T17 (CI must upload first).
- Commit: `feat(tests): turn it on for this repository`
- Reviewer tier: opus + independent review (skill, fugaro.yaml).
- Owner-run: cut a release, `brew upgrade`, `fugaro update`; only then merge this task (F14, U3).

## Slice 4: report

### T15: `fugaro tests report`
- Acceptance: Every figure of spec section 3, with `--json` carrying a schema version; caught split by loop and end; a seeded miss appears by name and lowers the catch rate; slowest and flakiest come from the registry.
- Files: `internal/testreg/report.go`, `internal/testreg/report_test.go`, `internal/cli/tests_report.go`, `website/content/cli-reference.md`, `plugin/skills/working/SKILL.md`, `internal/cli/tests_cmd.go`, `internal/cli/root.go`, `internal/cli/noprompt_harness_test.go`.
- Interfaces: consumes C1, T14; produces what its acceptance names.
- Tests: `TestReport*`.
- Command: `go test ./internal/testreg/ ./internal/cli/ -run 'TestReport|TestsReport' -count=1`
- Red step: the seeded miss.
- Depends on: C1 (reads `RunResult`); T14 (same command file and CLI reference).
- Commit: `feat(tests): fugaro tests report`
- Reviewer tier: standard.

### T16: tests section in stored reports
- Acceptance: A stored report has the section when the period has selections: counts only, no name or path from `tests.json` (rule G1, D5017), loaded by the callers from `runs/` alone, beside the `ee` section (F19, F20).
- Files: `internal/digest/tests.go`, `internal/digest/render.go`, `internal/digest/digest.go`, `internal/digest/tests_test.go`, `internal/cli/runs_reports.go`, `internal/cli/runs_digest.go`, `internal/runner/digest.go`.
- Interfaces: consumes T15; produces what its acceptance names.
- Tests: `TestTestsSection`, `TestDigestRendersNoRecordText`.
- Command: `go test ./internal/digest/ ./internal/cli/ ./internal/runner/ -run 'TestTestsSection|RendersNoRecordText|RunsReports|RunsDigest|Digest' -count=1`
- Red step: no section.
- Depends on: T15 (reuses its computation).
- Commit: `feat(tests): tests section in stored reports`
- Reviewer tier: standard.

## Parallel execution

Tasks in one level run at once; no level holds two writers of a file.

| Level | Tasks |
| --- | --- |
| 0 | C1, T1, T6, T8, T9, T17 |
| 1 | T2, T3, T4, T5, T7, T11 |
| 2 | T10, T12, T14 |
| 3 | T13, T15 |
| 4 | T16, I1 |
| 5 | T18 |

**Critical path:** T1 → T2 → T12 → T13 → I1 → T18 . T12 waits on T2's results and T13 edits T12's files, so both stay serial.

| Shared file | Order |
| --- | --- |
| `internal/testreg/store_stub.go` | C1 then I1 |
| `internal/testreg/select_stub.go` | C1 then I1 |
| `internal/testreg/testreg_test.go` | C1 then I1 |
| `internal/config/scope.go` | T6 then T7 |
| `schemas/fugaro.schema.json` | T6 then T7 |
| `schemas/settings.schema.json` | T6 then T7 |
| `internal/settings/registry.go` | T6 then T7 |
| `internal/config/layer.go` | T6 then T7 |
| `schemas/project-repos.schema.json` | T6 then T7 |
| `internal/config/scope_test.go` | T6 then T7 |
| `internal/cli/testdata/writer_gaps.golden` | T6 then T7 |
| `internal/verify/verify.go` | T12 then T13 |
| `internal/runner/testhistory.go` | T12 then I1 |
| `internal/runner/selection.go` | T13 then I1 |
| `internal/cli/tests_cmd.go` | T14 then T15 |
| `internal/cli/root.go` | T14 then T15 |
| `website/content/cli-reference.md` | T14 then T15 |
| `internal/cli/noprompt_harness_test.go` | T14 then T15 |
| `docs/gcp-live-checklist.md` | I1 then T18 |
| `scripts/live_checks_test.go` | I1 then T18 |

## Dependencies broken and kept

Decoupling is on; the repository's rigor is `startup`. C1 breaks ten edges, and I1 re-joins them: T3←T2, T5←T3, T11←T3, T14←T4, T15←T12, T12←T3, T10←T3, T10←T11, T4←T3, T13←T4.

Kept, because the dependent needs behaviour or the same file: T2←T1; T7←T6; T10←T1; T10←T2; T12←T2; T12←T6; T13←T12; T13←T6; T13←T7; T13←T8; T14←T2; T15←T14; T16←T15; T18←I1; T18←T14; T18←T17. I1 also waits on every side it re-joins.

No contract change is anticipated. One would reach T3, T4, T5, T10, T11, T12, T13, T14 and T15.

**Gain** (from `fugaro plan graph`): critical path 7 tasks, weight 15, before; 6 tasks, weight 13, after. Ten edges broken, two tasks added. Fugaro 0.47.0 printed no estimate line for this plan.

## Checks (owner-run)

| Check | Measures |
| --- | --- |
| 1700 | With only `actions: read`, an installation token lists runs and downloads artifacts (U1) |
| 1701 | A run's storage token folds and deletes under `cache2/<repo>/_tests/` (U2) |
| 1702 | A run on this repository changing a core package stays within 10m and 30m of test time |

Each is `bash scripts/live-checks/check<N>.sh`, run by the owner; it prints PASS or FAIL.

## After deploy

Release, then `fugaro update`. To turn selection on: approve the App permission (T9), copy the CI step (T17), add the key (T18). The turn-on steps go in the release notes' `### For operators` (I1).
