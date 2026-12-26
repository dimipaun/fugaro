# Known-failing tests: reconciliation

`spec.md` as amended here; where they disagree, this wins. Checked against `origin/main` at `858e95d784`, 2026-12-26.

## Assumptions

- A1. "Failing in CI" means tests that fail in a full CI run on the base branch.
- A2. "Jobs" are coding runs, follow-ups included; review and rebase jobs are not gated.
- A3. A build or lint failure is not excused; only tests are.

## What the repository already has

| Spec concept | Already there |
| --- | --- |
| Reading CI's JUnit reports | `gitprov/github.Actions` (`Runs`, `Artifacts`), `testreg.ArtifactPrefix`, `verify.ParseJUnit` |
| Naming the CI workflow | `test_selection.full_ci.workflow` (`config.FullCI`) |
| A read-only CI token | `credsvc.ActionsTokenPath`, served to runs only |
| A person's read token | `gitprov/github.ServiceReadTokens` |

## Findings

- F1 (Wrong). The launcher has no git host login of its own: it reads through the credentials service (`cli.serviceReadProvider`). `ServiceActionsTokenPath` is served to runs only (`credsvc.actionsToken`). A person needs a new mint.
- F2 (Wrong). An older runner does not ignore a new task field: `task.Parse` refuses the whole spec. The launcher stamps `cli_version` and the runner upgrades in place; `refuseBelowRunnerFloor` covers images too old to.
- F3 (Exists). `testreg.Ingest.read` merges a run's `fugaro-junit*` cases by ID. Reuse it.
- F4 (Gap). This repository uploads JUnit only on scheduled or full-dispatch runs (`ci.yml`). The newest run often has none.
- F5 (Gap). `gitprov.CIRun` carries no conclusion, so "CI is red" cannot be told today.
- F6 (Rule). "A field never changes meaning": `verify.Record.passed` must stay "every test passed".
- F7 (Gap). `fugaro.yaml` is read with `KnownFields`: an older reader refuses a file with a new key.
- F8 (Gap). `test_selection` changes what a run tests; naming a CI workflow there would tie two features together.
- F9 (Gap). A package that fails to build is reported as a case named `[build failed]` or `[no test results]` (`verify.compareRerun`).
- F10 (Gap). Reading needs the App's optional Actions: Read (SECURITY.md) and the credentials service; `Actions` is GitHub only.

## Decisions

| # | Question | Answer (2026-12-26) |
| --- | --- | --- |
| D5400 | Where does the list come from? | CI results, not a re-run on the base commit or a hand-kept list. **Not the recommendation.** |
| D5401 | When are launches refused? | More than `max` failing tests (default 10). `--fix-ci` passes. As recommended. |
| D5402 | How are names read? | From CI's JUnit reports. As recommended. |
| D5403 | Who reads CI and enforces the limit? (F1) | **The launcher.** **Not the recommendation** (the run). Costs a person CI-read mint and each launcher wired. |
| D5404 | CI red, no failing test named? (F5) | Warn and launch with no list. As recommended; replaces the spec's refusal. |

## Resolutions

- D5405. Config is its own key per workflow, `known_failures: {workflow, max}` (F8); unset means off. `max` is 0 to 200, default 10. Added only after `fugaro update` (F7).
- D5406. The list is the newest full run with `fugaro-junit*` reports: this repository, never a fork, `FullCIEvents`, base branch, not cancelled, looking back at most 20 runs. It names that run's commit and date (F4).
- D5407. Task field `known_failures: {commit, ran_at, tests}`. A retry or resume keeps the stored list; a follow-up reads afresh.
- D5408. A test verify is excused when its reports hold at least one failure, every failed ID is listed, and it did not time out. A `[build failed]` or `[no test results]` case is never excused (F9).
- D5409. The record keeps `passed: false` and gains `excused: true` (F6). The run treats excused as good; `fugaro verify` exits 0. A later run never inherits it. Listed tests are not re-run.
- D5410. Test names are untrusted text: capped, control characters dropped, fenced in the prompt.
- D5411. A person gets an `actions: read` token for one repository from a new service route, under the read mint's admission (F1). The service never parses artifacts.
- D5412. Anything unreadable (no service, no permission, Bitbucket, expired report, older service) warns with the cause and launches with no list (F10).
- D5413. `--fix-ci` reads nothing: no refusal, no list, no task field. Any launcher may pass it.
- D5414. A PR whose only failures are listed is ready; its report names them. (Approved with the spec.)

## Open tensions and items

None.

## UNVERIFIED

- U1. That this repository's job and CI reports give one test the same ID. Settled by T3's fixture from a real CI artifact and Check 1800.
- U2. That the resident orchestrator's identity is admitted to the new route. Settled in T4.
- U3. That a launch without a checkout has the repository's `known_failures` at hand. Settled in T5.
