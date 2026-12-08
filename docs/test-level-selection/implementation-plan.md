# Test-level selection: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where they differ. **Nothing is implemented and no task is approved:** each needs the owner's explicit go. Shaped by D3830-D3833 (answered) and D3834-D3835 (resolutions).

Two stages. **Stage 1** (S1-S4, I1, O1c) is the stopgap: a launch scopes its verify with `--verify-run` and `--verify-packages`. **Stage 2** (T1-T6, I2, O2c, O3c) is file-level test labels selected from the diff; T4 waits for Check 1023.

## Conventions

- Follow `CLAUDE.md`: laconic messages, no prompt, no new dependency, comments say why, hermetic tests (`t.TempDir()`, no network), no secret-shaped literal, `git add <paths>`.
- **Always:** the failing test first; the targeted command of the task, never the whole package. **Ask first:** any change to what CI's full run executes. **Never:** edit `.github/workflows/` (T6 stages a file under `docs/pending-workflows/`), narrow CI's merge gate, delete a failing test.
- A field never changes meaning: the new task and run-record fields are additions. Independent readers ignore what they do not know (the new task fields are skipped by an older runner).
- Files over their size limit: `internal/cli/run*.go` and `fugaro.yaml`'s test block are long; a task adds a small function in a new file and calls it.
- Tasks that touch `CLAUDE.md`, a plugin skill or `fugaro.yaml` (the agent's own verify command) are launched at the strictest reviewer tier.

## Global constraints and review focus

| Input or failure mode | Pinned by |
| --- | --- |
| A scoped run misses a failure CI finds | I1 (the diff outside the named packages falls back), O1c (measured) |
| A shared file changes under a scoped run | S2 (the shared-file list; whole selection) |
| A label missing or wrong makes tests silently skip | T2 (unlabelled or unmapped: whole package), I2, T6 (the miss report) |
| The update tests flake when narrowed | D3833, T4 (separate `^TestU`), O2c |
| A follow-up or review run on an older branch | S2 (variables ignored by a command that does not read them), I1 |

## Stage 1: the stopgap

### S1: the launch flags (tier medium)
- Acceptance: the names are fixed in `docs/test-level-selection/verify-scope.md` and as constants in `internal/verify` (`EnvRun` = `FUGARO_VERIFY_RUN`, `EnvPackages` = `FUGARO_VERIFY_PACKAGES`, the task fields `verify_run` / `verify_packages`, the verify record's field `scope_filter`); `fugaro run --verify-run RE --verify-packages ./internal/cli` stores both in the task, and the runner exports them to every verify command of the run (`FUGARO_VERIFY_RUN`, `FUGARO_VERIFY_PACKAGES`); an invalid regex is refused at launch naming the flag; `--verify-run` without `--verify-packages` is refused; a follow-up inherits the chain's scope unless it names its own; the flags are refused for a review job.
- Files: `internal/verify/verify.go` (constants), `internal/cli/run_verify_scope.go` (new), `internal/cli/run.go`, `internal/task/task.go`, `internal/runner/verifyenv.go`, `docs/test-level-selection/verify-scope.md` (new), and their tests.
- Interfaces: produces the names and the exported variables S2, S3 and S4 read.
- Tests: `TestRunVerifyScope*`, `TestTaskVerifyScopeRoundTrip`, `TestRunnerExportsVerifyScope`. Command: `go test ./internal/cli/ ./internal/task/ ./internal/runner/ -run 'VerifyScope' -count=1 -timeout 30m`.
- Red step: a launch with the flags stores nothing today.
- Depends on: none.
- Commit: `run: --verify-run and --verify-packages scope a launch's verify (S1)`.
- Reviewer tier: standard.

### S2: the repository's command reads the scope (tier medium)
- Acceptance: when both variables are set and the diff (`scripts/ci-affected`) reaches no package outside the named list and no shared file (the list lives in `fugaro.yaml` beside the command), the test command runs `go test -run "$FUGARO_VERIFY_RUN"` on the named packages only; otherwise it runs the full selection exactly as today and prints one line saying why the scope was not used (under 120 characters); with neither set it is byte-for-byte today's behaviour.
- Files: `fugaro.yaml` (the test block), `scripts/verify_scope_test.go` (new: runs the block with a fake `go` and a fake selector), `scripts/ci-affected/main.go` only if it needs a `--within` flag (then its test).
- Interfaces: consumes S1's variable names.
- Tests: `TestVerifyScopeCommand*`. Command: `go test ./scripts/ -run 'VerifyScopeCommand' -count=1 -timeout 30m`.
- Red step: the block ignores the variables, so the fake `go` is called with the whole selection.
- Depends on: S1 (the names it reads; the edge is interface only, but the names are two constants and a contract would cost more than the wait).
- Commit: `fugaro.yaml: the test command runs a launch's verify scope (S2)`.
- Reviewer tier: opus, independent (the agent's own verify command).

### S3: the scope is on the record (tier small)
- Acceptance: a verify record carries `scope_filter`; `fugaro runs show` and `fugaro diagnose --json` print it under the verify rows (an addition), and the run's report says "verify scoped to ..." once.
- Files: `internal/verify/record.go`, `internal/runner/report.go`, `internal/cli/diagnose.go`, `internal/cli/runs_show.go`, and their tests; `schemas/` only if the record has a schema there (add the optional field).
- Tests: `TestVerifyRecordScopeFilter`, `TestDiagnoseShowsScopeFilter`. Command: `go test ./internal/verify/ ./internal/runner/ ./internal/cli/ -run 'ScopeFilter' -count=1 -timeout 30m`.
- Depends on: S1 (the names and the value to record).
- Commit: `runs: a verify's scope filter is recorded and shown (S3)`.
- Reviewer tier: standard.

### S4: the plugin says how to scope (tier small)
- Acceptance: `plugin/skills/working/reference/launch.md` names the two flags in the launch section, one short paragraph (when to scope: a task confined to one area; never for a shared file), and the plugin's flag-checking test passes.
- Files: `plugin/skills/working/reference/launch.md`, `plugin/plugin_test.go` only if a test pins the file.
- Tests: `go test ./plugin/ -count=1`.
- Depends on: S1 (the flags must exist for the plugin test).
- Commit: `plugin: the working skill names the verify-scope flags (S4)`.
- Reviewer tier: opus, independent (plugin skill).

### I1: the stage joined (integration; tier small)
- Acceptance: one test launches a fake run with the flags, runs the repository's test block against a fixture tree with a fake `go`, and asserts (a) the scoped filter ran, (b) a diff outside the packages ran the full selection, (c) the record and `runs show` name the filter.
- Files: `internal/e2e/verify_scope_test.go` (new).
- Tests: `TestVerifyScopeEndToEnd`. Command: `go test ./internal/e2e/ -run 'VerifyScopeEndToEnd' -count=1 -timeout 30m`.
- Depends on: S1, S2, S3.
- Commit: `e2e: a scoped launch's verify end to end (I1)`.
- Reviewer tier: standard.

### O1c: Check 1022, how well the stopgap works (owner-run)
- Acceptance: over the first ten scoped launches, record per run the filter, the tests that ran against the whole package's count, and whether CI's full run found a failure the scoped run did not. Written to `docs/test-level-selection/measurement.md`; the gate for stage 2's investment is the owner's reading of it.
- Owner-run: `bash scripts/live-checks/check1022.sh` (written by S4's follower task in the check's own pull request: the script is part of I1's change set).
- Depends on: I1.

## Stage 2: test labels

### T1: the grammar, the parser and the map checks (tier small)
- Acceptance: the grammar and shapes are fixed in `docs/test-level-selection/test-labels.md`: the directive `//fugaro:labels a,b` in the first comment block (labels `[a-z][a-z0-9-]*`), the map `docs/test-labels/map.json` (`{"version":1,"labels":{"doctor":["internal/cli/doctor*.go"]}}`, source globs per label, and `core` for always-run), the selector's output (one line per package: `./internal/cli -run '^(TestA|TestB)$'`, or the bare package for a whole run); `ParseFile` reads a file's labels; `LoadMap` reads and validates the map; the check test fails on a glob matching no file, a label named in the map that no test file carries, a label in a file that the map does not name, and (in a package that opted in) a `_test.go` file with no directive.
- Files: `internal/testlabels/testlabels.go` (types), `internal/testlabels/parse.go`, `internal/testlabels/map.go`, `internal/testlabels/check_test.go`, `docs/test-labels/map.json` (new, starts with `core` only), `docs/test-level-selection/test-labels.md` (new).
- Tests: `TestParseFile*`, `TestLoadMap*`, `TestTestLabelsCheck*`. Command: `go test ./internal/testlabels/ -count=1`.
- Depends on: none.
- Commit: `testlabels: the grammar, parse the directive, read and check the map (T1)`.
- Reviewer tier: standard.

### T2: the selector (tier medium)
- Acceptance: from a diff, `Select` returns for each package: all tests of changed `_test.go` files, all tests of files carrying a label a changed source file maps to, all tests of `core` files; a changed source path matching no glob, or a package with an unlabelled test file and a source change the map cannot place, returns the whole package (D3834); outside labelled packages the selector's answer is today's. Test names come from the files' `func Test` declarations. `scripts/ci-affected` prints the labelled form behind `--tests`; without it its output is unchanged.
- Files: `internal/testlabels/select.go`, `internal/testlabels/select_test.go`, `scripts/ci-affected/main.go`, `scripts/ci-affected/main_test.go`.
- Tests: `TestSelect*`, `TestCIAffectedTests*`. Command: `go test ./internal/testlabels/ ./scripts/ci-affected/ -count=1 -timeout 30m`.
- Red step: a doctor-only diff selects the whole package until labels are read.
- Depends on: T1 (the types and the parser it reads).
- Commit: `testlabels: select a diff's tests by label, whole package on doubt (T2)`.
- Reviewer tier: standard.

### T3: the first labels (tier large; mechanical)
- Acceptance: `scripts/test-labels-seed` writes a `//fugaro:labels` directive into every `_test.go` file of `internal/cli` from its file-name stem family (`doctor_*_test.go` to `doctor`), and appends the matching globs to `docs/test-labels/map.json`; the same run's diff is the review (943 files, no logic changes); T1's check passes on the result.
- Files: `scripts/test-labels-seed/main.go` (new), `docs/test-labels/map.json`, and the `internal/cli/*_test.go` files it edits (mechanical, one commit).
- Tests: `TestSeedLabels` on a fixture tree. Command: `go test ./scripts/test-labels-seed/ ./internal/testlabels/ -count=1`.
- Depends on: T1 (the grammar and the check it must pass).
- Commit: `internal/cli: label every test file by area (T3)`.
- Reviewer tier: standard (a diff that adds a comment line to each file; the seed's test is the review).

### T4: the command uses the selector (tier medium; waits for Check 1023)
- Acceptance: for a package that opted in, `fugaro.yaml`'s test block runs the selector's `-run` regex; `^TestU` tests it selects run in the existing `^TestU` invocation (D3833); S2's scope variables, when set, still win; the full selection is the fallback on any doubt.
- Files: `fugaro.yaml`, `scripts/verify_labels_test.go` (new).
- Tests: `TestVerifyLabelsCommand*`. Command: `go test ./scripts/ -run 'VerifyLabelsCommand' -count=1 -timeout 30m`.
- Depends on: T2 (the selector's output), S2 (one file, one writer at a time), O2c (the flake measurement).
- Commit: `fugaro.yaml: verify runs the labelled selection (T4)`.
- Reviewer tier: opus, independent.

### T5: authors keep the labels (tier small)
- Acceptance: a rule in `CLAUDE.md` ("a new or changed test file carries its `//fugaro:labels`; a new source file gets a map entry") and T1's check run in the package's tests so a missing directive in an opted-in package fails the change's own run.
- Files: `CLAUDE.md`, `.claude/rules/tests.md` (new), `internal/testlabels/optin_test.go` (new).
- Tests: `TestOptedInPackagesAreLabelled`. Command: `go test ./internal/testlabels/ -run 'OptedIn' -count=1`.
- Depends on: T1.
- Commit: `docs: authors label the test files they add (T5)`.
- Reviewer tier: opus, independent (`CLAUDE.md`).

### T6: the missed-test report (tier medium)
- Acceptance: `scripts/test-miss-report` reads a failing full run's failed test names and a commit's diff, runs the selector and prints each failed test the selection would not have run, one line each, exit 0; a staged workflow step under `docs/pending-workflows/ci-test-miss-report.yml.snippet` runs it on a failing `test` job of a push to main and writes the lines to the job summary (D3835).
- Files: `scripts/test-miss-report/main.go` (new), `scripts/test-miss-report/main_test.go`, `docs/pending-workflows/ci-test-miss-report.yml.snippet` (new), its README section.
- Tests: `TestMissReport*`. Command: `go test ./scripts/test-miss-report/ -count=1`.
- Depends on: T2 (the selector it replays).
- Commit: `ci: report the failures a labelled selection would have missed (T6)`.
- Reviewer tier: standard; the snippet is a person's copy-in.

### I2: stage 2 joined (integration; tier small)
- Acceptance: one test on a fixture tree: a doctor-file diff runs only the doctor-labelled and `core` tests; a changed unmapped source file runs the whole package; `^TestU` tests ride their own invocation; the real `internal/cli` labels pass T1's check.
- Files: `internal/e2e/test_labels_test.go` (new).
- Tests: `TestLabelledSelectionEndToEnd`. Command: `go test ./internal/e2e/ -run 'LabelledSelectionEndToEnd' -count=1 -timeout 30m`.
- Depends on: T1, T2, T3, T4.
- Commit: `e2e: a labelled selection end to end (I2)`.
- Reviewer tier: standard.

### O2c: Check 1023, narrowing and the update tests (owner-run)
- Acceptance: twenty runs of `internal/cli` with the update tests selected beside others by name, against twenty of the existing `^TestU` invocation; the result (flaky or not) goes in `docs/test-level-selection/measurement.md` and is U1's answer.
- Owner-run: `bash scripts/live-checks/check1023.sh` (the script is written by S2's follower in its own pull request).
- Depends on: S2.

### O3c: copy in the miss-report step (owner-run)
- Acceptance: the owner copies `docs/pending-workflows/ci-test-miss-report.yml.snippet` into `.github/workflows/ci.yml` as its README section says; an agent never edits the workflow.
- Depends on: T6.

## Parallel execution

Levels (tasks in one level run at once; the owner-run checks O1c, O2c and O3c are not graph nodes):

| Level | Tasks |
| --- | --- |
| 1 | S1, T1 |
| 2 | S2, S3, S4, T2, T3, T5 |
| 3 | I1, T4, T6 |
| 4 | I2 |

The graph's critical path is S1, S2, T4, I2. T4 also waits for Check 1023 (O2c, after S2), so its real start is the owner's measurement. Stage 1 alone ends at I1, then O1c.

### Shared files

| File | Writers, by level |
| --- | --- |
| `fugaro.yaml` | S2 (2), T4 (3) |
| `internal/verify/verify.go` | S1 (1) |
| `docs/test-labels/map.json` | T1 (1), T3 (2) |
| `internal/testlabels/*` | T1 (1), T2 (2), T5 (2: its own file) |
| `scripts/ci-affected/main.go` | S2 (2, only if it needs `--within`), T2 (2) |
| `CLAUDE.md` | T5 (2) |

No level holds two writers of one file.

## The dependencies the plan broke and kept

The contract pass found no edge worth breaking. S2 needs S1's two variable names and the two flags, and T2 and T4 need T1's grammar and the selector's output form, which are interface only; but each interface is a handful of constants or one document, so a contract task would be as large as the work it unblocks and add two integration tasks (the I1 and I2 below are end-to-end tests, not contract integrations). Kept, with their reasons: S2, S3 and S4 need S1's names; T2, T3 and T5 need T1's grammar and parser; T4 needs T2's output, S2's file and Check 1023; T6 needs T2's selector.

`S2` and `T2` both may touch `scripts/ci-affected/main.go`; they are one level apart in writing order only if both need it, so the plan holds `S2`'s change to the repository's command unless a `--within` flag proves necessary, in which case it lands first.

The gain and the graph's estimate are what `fugaro plan graph --plan docs/test-level-selection/implementation-plan.md` prints; quoted in the pull request body, informational, reserving no budget.

## Checks the plan takes

| Check | Measures | Who runs it |
| --- | --- | --- |
| 1022 | Stage 1's narrowing and misses over ten scoped runs (U2) | the owner |
| 1023 | Whether narrowing by name flakes the update tests (U1) | the owner |

## After-deploy steps

None: no release step; O3c is a person's copy-in of a workflow step.

## Considered and declined

Per-test labels (D3831); a coverage-derived map (D3832, an alternative the owner did not choose); changing the full CI run (out of scope).
