# Test-level selection: reconciliation

`spec.md` as amended here; this document wins where they differ. Checked against `origin/main` at `d295758269`, 2026-12-08.

## Assumptions

- A1. "A run's verify step" is the `commands.test` of the repository's `fugaro.yaml`, run by the runner at each stage and finally (`internal/verify`, `internal/runner`); CI's whole-suite run is untouched and stays the merge gate.
- A2. Stage 1 is a measured stopgap: it ships alone, and stage 2 is planned now but its first task waits for stage 1's measurement (O2c).
- A3. A test label is a name for an area (`doctor`, `budget`), not a test's identity; a file may carry several.
- A4. Only `internal/cli` is labelled in the first pass (943 test files, 43% of the test time); other packages stay package-level until a later change opts them in.

## What the repository already has

| Spec concept | What exists |
| --- | --- |
| Narrow to the affected packages | `scripts/ci-affected` and `internal/ciselect` (reverse import graph plus `docs/ci-affected-tests/read-map.json`); `fugaro.yaml`'s test command calls it |
| Scope of a verify | `FUGARO_VERIFY_SCOPE` and `FUGARO_VERIFY_BASE` (`internal/verify/verify.go`): `since`, `retry`, `run`; `docs/in-run-targeted-verify` (done) |
| Narrowing inside a package | none; `internal/cli` runs as three invocations cut by the first letter of the test name (`^TestU`, `^Test[A-M]`, `^Test[^A-MU]`) beside the tree's own |
| A scheduled full run | the one nightly `ci` full run (`.github/workflows/ci.yml` `schedule`, D3041) beside dispatch; there is no run per push |

## Findings

- **F1 (Exists).** The selector narrows by package; a change inside `internal/cli` selects the whole package, which holds about 43% of the suite's test time and the largest share of its tests (`docs/test-time/measurement.md` counted 7166 over 606 files; it now has 943 test files;  `./scripts` alone is 25% and is out of scope here). *Consequence:* the goal is test-level, below this selector, which stays the first filter.
- **F2 (Exists).** Verify already takes its scope from the engine through environment variables the repository's own command reads. *Consequence:* stage 1 adds two inputs of the same shape and no engine logic about tests (D3830).
- **F3 (Rule).** `fugaro.yaml` records that narrowing inside `internal/cli` by name flakes the update tests: nine wait out 30 s or 60 s deadlines while sharing a test binary with the rest. *Consequence:* D3833; the flake is measured (Check 1023) before stage 2's command relies on it.
- **F4 (Rule).** `CLAUDE.md`: a repository's own behaviour is `fugaro.yaml`'s; the engine stays generic. *Consequence:* the engine passes the launch's filter through as data; which tests it names and how a package is cut stay in `fugaro.yaml` and the selector.
- **F5 (Rule).** A follow-up or review run reads `commands.test` from the base branch and checks out the pull request's own tree. *Consequence:* a scoped launch's variables are harmless to a command that does not read them, and a branch older than the selector gets the full run as before. The new task fields are not harmless to an older runner: `task.Parse` decodes strictly and `schemas/task.schema.json` is closed, so an older runner refuses the whole spec. S1 therefore gates a scoped launch on the job image's release, naming that real cause, as `titlesSince` (`internal/cli/recipes_skew.go`) does: an old reader would refuse loudly, which is the case a gate is allowed for.
- **F6 (Gap).** `internal/cli` has 943 test files and no labels. *Consequence:* T3, a one-time scripted seed from file-name stems. A package opts in through the map (`packages`); in an opted-in package an unlabelled test file fails T1's check, so authors label (D3832), and in a package that has not opted in the selector runs the whole package.
- **F7 (Rule, `amended after review`).** The spec's "nightly full run" exists: `ci.yml` has a scheduled full run (D3041) and a dispatch trigger, and no push trigger (an earlier draft of this document, misled by a stale line in `CLAUDE.md`, called it wrong). *Consequence:* D3835 rides on that run.
- **F8 (Gap).** The task record, `fugaro runs show` and the run report carry no scope for a verify. *Consequence:* S3 records it, so a reader sees that a run's tests were scoped and by what.
- **F9 (Gap).** A fix round does not re-run only the failures. `fugaro verify test` after a failed record on an earlier head already runs `commands.rerun_failed` on the failed IDs, then `commands.test` for the change since (`retryCommand`, `internal/verify/verify.go:524`); the record keeps `failed` (test IDs, `verify.go:176`) and `flaky` (`compareRerun`, `verify.go:590`, which clears a package-level `[build failed]` only by a fresh case of that package). The runner calls it at `internal/runner/gate.go:265` and `gate.go:484`; the agent's own `fugaro verify test` is the same call (`internal/runner/prompts.go:175`). Two gaps: the retry always continues into the since-selection, so a fix round is never failing-only; and the final verify after a failure is also a retry (`verify.go:340` tests `prev` before `Final`), so no verify runs the whole scope on the final commit, and `latestVerifiedTest` (`internal/runner/outcome.go:27`) counts a retry as the whole change. *Consequence:* D3860.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3830 | How does a launcher scope its verify (stage 1)? | Launch flags `--verify-run REGEX` and `--verify-packages LIST`, carried as `FUGARO_VERIFY_RUN` / `FUGARO_VERIFY_PACKAGES`, read by `fugaro.yaml`'s command; a diff outside the named packages or in a shared file falls back to the full selection | **As recommended** (2026-12-08) |
| D3831 | Label granularity | File-level: `//fugaro:labels a,b` at the top of a `_test.go` file | **As recommended** (2026-12-08) |
| D3832 | Who owns the labels and the map | Hand-written map, checked by a generator | **Not the recommendation** (2026-12-08): the owner: "the labels should be maintained as tests are added to the file, maybe via CLAUDE.md rule". So an author labels a test file when adding tests, a `CLAUDE.md` rule says so and a check enforces it (T5); the source-path-to-label map is hand-written and checked (T1), `(default)`: see O1 |
| D3833 | Narrowing and the update tests | Keep `^TestU` in its own invocation; measure first | **As recommended** (2026-12-08) |
| D3834 | An unlabelled file or an unmapped changed file | Resolution, no question: the selector runs the whole package (today's behaviour); a missing label only costs time | n/a |
| D3835 | Where the missed-test report runs | Resolution, no question (F7): each shard of the scheduled and dispatched full run uploads its failed test names (a small `test-failed-*` artifact beside the `test-times-*` and `reads-*` it already uploads), and a follow-on step reads them and compares against what the selector would have chosen for the commits since the last green full run (the aggregating `test` job has no checkout and a five-minute limit, so it is not the place); the workflow is staged, never edited by an agent | n/a |
| D3860 | Between fix rounds, re-run only the failures? | Yes, in the in-job verify only: a non-final test verify after a failed record re-runs only the failed tests (a new scope `failed`, which `latestVerifiedTest` skips as it skips `since`); the final verify after a failure runs the full scope (`run`) once on the final commit, so "tests pass on the final commit" stays true; a package that failed to build, or a failure naming no test, re-runs its whole package; a test that fails once and passes on re-run is recorded in `flaky`, never as fixed; CI on main stays full; builds on S2 (#5074) | **As recommended** (2026-12-09, the owner: "yes, I agree, write it") |

## Open items

- **O1.** Who edits the source-path-to-label map when a source file is added: the author of the change is the recommendation; the owner's answer covered test-file labels only. T5's rule therefore states only the test-file rule until O1 is answered; an unmapped source file costs time (the whole package) and never fails a build.

## UNVERIFIED

- **U1.** Whether a name-narrowed run of `internal/cli` flakes the update tests when they are selected beside others; Check 1023 measures it, owner-run.
- **U2.** How far stage 1 narrows a typical one-area run, and how often a scoped run misses a failure CI finds; Check 1022 measures it over the first scoped runs.
- **U4.** Whether re-running a build-failed package's whole suite fits the step's wall: `scripts/verify-rerun.sh` rebuilds that package's test binary only, because `internal/cli`'s whole suite at `-p 1` is about ten times the wall; S5 measures before it changes that.
- **U3.** How often seeded file-name labels skip a test the change reaches; Check 1024 replays recent commits' labelled selections against full results, before T4 lands.
