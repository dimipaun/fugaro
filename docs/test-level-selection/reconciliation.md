# Test-level selection: reconciliation

`spec.md` as amended here; this document wins where they differ. Checked against `origin/main` at `d295758269`, 2026-12-08.

## Assumptions

- A1. "A run's verify step" is the `commands.test` of the repository's `fugaro.yaml`, run by the runner at each stage and finally (`internal/verify`, `internal/runner`); CI's whole-suite run is untouched and stays the merge gate.
- A2. Stage 1 is a measured stopgap: it ships alone, and stage 2 is planned now but its first task waits for stage 1's measurement (O2c).
- A3. A test label is a name for an area (`doctor`, `budget`), not a test's identity; a file may carry several.
- A4. Only `internal/cli` is labelled in the first pass (943 test files, most of the suite); other packages stay package-level until a later change opts them in.

## What the repository already has

| Spec concept | What exists |
| --- | --- |
| Narrow to the affected packages | `scripts/ci-affected` and `internal/ciselect` (reverse import graph plus `docs/ci-affected-tests/read-map.json`); `fugaro.yaml`'s test command calls it |
| Scope of a verify | `FUGARO_VERIFY_SCOPE` and `FUGARO_VERIFY_BASE` (`internal/verify/verify.go`): `since`, `retry`, `run`; `docs/in-run-targeted-verify` (done) |
| Narrowing inside a package | none; `internal/cli` runs as four invocations cut by the first letter of the test name |
| A nightly full run | none: CI runs on pushes to main and by dispatch only |

## Findings

- **F1 (Exists).** The selector narrows by package; a change inside `internal/cli` selects the whole package, which holds most of the 40k tests (`docs/test-time/measurement.md`). *Consequence:* the goal is test-level, below this selector, which stays the first filter.
- **F2 (Exists).** Verify already takes its scope from the engine through environment variables the repository's own command reads. *Consequence:* stage 1 adds two inputs of the same shape and no engine logic about tests (D3830).
- **F3 (Rule).** `fugaro.yaml` records that narrowing inside `internal/cli` by name flakes the update tests: nine wait out 30 s or 60 s deadlines while sharing a test binary with the rest. *Consequence:* D3833; the flake is measured (Check 1023) before stage 2's command relies on it.
- **F4 (Rule).** `CLAUDE.md`: a repository's own behaviour is `fugaro.yaml`'s; the engine stays generic. *Consequence:* the engine passes the launch's filter through as data; which tests it names and how a package is cut stay in `fugaro.yaml` and the selector.
- **F5 (Rule).** A follow-up or review run reads `commands.test` from the base branch and checks out the pull request's own tree. *Consequence:* a scoped launch's variables must be harmless to a command that does not read them (they are), and a branch older than the selector gets the full run as before.
- **F6 (Gap).** `internal/cli` has 943 test files and no labels. *Consequence:* T3, a one-time scripted seed from file-name stems; a file with no label stays whole-package.
- **F7 (Wrong, in the spec).** Stage 2 item 6 says "nightly full run": there is none. *Consequence:* D3835: the miss report rides on a failing `test` job of CI's full run, staged under `docs/pending-workflows/` for the owner to copy in.
- **F8 (Gap).** The task record, `fugaro runs show` and the run report carry no scope for a verify. *Consequence:* S3 records it, so a reader sees that a run's tests were scoped and by what.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3830 | How does a launcher scope its verify (stage 1)? | Launch flags `--verify-run REGEX` and `--verify-packages LIST`, carried as `FUGARO_VERIFY_RUN` / `FUGARO_VERIFY_PACKAGES`, read by `fugaro.yaml`'s command; a diff outside the named packages or in a shared file falls back to the full selection | **As recommended** (2026-12-08) |
| D3831 | Label granularity | File-level: `//fugaro:labels a,b` at the top of a `_test.go` file | **As recommended** (2026-12-08) |
| D3832 | Who owns the labels and the map | Hand-written map, checked by a generator | **Not the recommendation** (2026-12-08): the owner: "the labels should be maintained as tests are added to the file, maybe via CLAUDE.md rule". So an author labels a test file when adding tests, a `CLAUDE.md` rule says so and a check enforces it (T5); the source-path-to-label map is hand-written and checked (T1), `(default)`: see O1 |
| D3833 | Narrowing and the update tests | Keep `^TestU` in its own invocation; measure first | **As recommended** (2026-12-08) |
| D3834 | An unlabelled file or an unmapped changed file | Resolution, no question: the selector runs the whole package (today's behaviour); a missing label only costs time | n/a |
| D3835 | Where the missed-test report runs | Resolution, no question (F7): a step of CI's full run on a failing `test` job, comparing the failures against what the selector would have chosen for that push; the workflow is staged, never edited by an agent | n/a |

## Open items

- **O1.** Who edits the source-path-to-label map when a source file is added: the author of the change (with the file's tests) is the recommendation; the owner's answer covered the test-file labels only. T1's check fails a changed source path matching no glob only in packages that opted in, so an unmapped file costs time and never fails a build.

## UNVERIFIED

- **U1.** Whether a name-narrowed run of `internal/cli` flakes the update tests when they are selected beside others; Check 1023 measures it, owner-run.
- **U2.** How far stage 1 narrows a typical one-area run, and how often a scoped run misses a failure CI finds; Check 1022 measures it over the first scoped runs.
