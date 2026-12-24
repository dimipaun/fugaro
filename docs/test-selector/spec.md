# Task: Select the tests most likely to break, within a time budget

## Problem

AI-written suites grow without limit. In-run verify takes hours and times out, and full CI per PR no longer keeps up. Selecting every test a change *could* affect often selects nearly the whole suite.

## Goal

A run tests what is **likely** to break, within a fixed time budget, as a careful developer would. Full CI catches the rest, and we fix forward.

Three parts: a **test registry**, a **budgeted selector** and a **test report**.

## Owner's decisions

- Likely to break, not possibly affected. A missed failure is acceptable.
- Go live at once. No shadow mode. Measure the catch rate instead.
- Do not prune or rewrite the test suite.
- Must scale to 60,000+ tests.
- Fugaro stays generic: this works for any repository, with repo-specific parts in `fugaro.yaml`.

This overrides, for repositories that turn it on, the existing rule that a selection may never run less than the change can break (`docs/test-level-selection/`, `docs/in-run-targeted-verify/`), including the run's final verify.

## What exists (read first)

| Piece | Where |
| --- | --- |
| Package selection by import graph and read map | `scripts/ci-affected`, `internal/ciselect` |
| File-level test labels, `-run` filters | `internal/testlabels`, `docs/test-labels/map.json` |
| Verify records: counts, failed, flaky, duration | `internal/verify`, `internal/runstore` |
| JUnit writer with per-test `time` | `internal/verify/gotestjunit` |
| JUnit reader, which drops `time` | `internal/verify/junit.go` |
| Verify and rerun commands | `fugaro.yaml`, `scripts/verify-rerun.sh` |
| Stored reports | `internal/digest`, `internal/cli/runs_reports.go` |

This repository has about 26,000 Go test and fuzz functions in 3,086 files, not counting subtests or other languages.

## 1. Registry

One entry per **test file**. Three levels: area, directory, file. Each area and directory has a one-line summary, so a model reads only the branches it opens.

| Field | Source |
| --- | --- |
| path, content hash, test names | the checkout |
| summary (one line: what it tests) | a cheap model; rewritten only when the hash changes |
| duration (recent median, seconds) | JUnit |
| runs, failures, flaky count | verify records, full CI |
| last real (non-flaky) failure, and the source files changed with it | verify records, full CI |

Rules:

- Nobody edits it by hand.
- Store it in the runs bucket, per repository, not in git: no merge conflicts, no churn.
- Summaries are keyed by content hash, so concurrent writes are harmless.
- History is append-only per run. Aggregation never loses a concurrent run's data.
- A file with no summary is still selectable by path and test names.
- The first build of summaries is lazy (areas the selector opens) and capped in cost.

## 2. Selector

Input: the diff, the task brief, the registry. Output: an ordered list of test files with one reason each.

Fill the budget (default 5 minutes of test time, configurable) in this order:

1. Test files the change adds or edits. Always run, even over budget.
2. Test files next to the changed source (`x.go` → `x_test.go`, or the language's equivalent).
3. Test files that failed before when these source files changed.
4. A model's picks: it walks the registry tree and ranks by likelihood of breaking.

Within 2–4, prefer high likelihood per second. A slow test must earn its place. Known-flaky tests are picked only under 1.

- The model is a new `test-selector` craft on a cheap model, through the gateway, under the run's budget.
- Reselect only when the set of changed files changes.
- If the model fails or the budget refuses it, run 1–3. **Never fall back to the whole suite.**
- An empty selection is reported as "no tests selected", never as a pass with no comment.

Wiring:

- Turned on per workflow in `fugaro.yaml` (for example `test_selection: { budget: 5m }`). Off: behaviour is unchanged.
- The runner hands the selection to the test command as a file. The command turns it into its runner's filter. For Go, reuse `internal/testlabels` to build package plus `-run` lines; split long lists across invocations rather than widening to the whole package.
- The rerun of failed tests is unchanged.
- The PR body says `Tests: N of M selected` and that full CI is the backstop.
- The budget covers test time. Compile time is extra and large for packages like `internal/cli`; record it separately.

## 3. Report

`fugaro tests report` (with `--json`), and a tests section in the stored reports. Per period and repository:

- Tests selected per run, against the whole suite.
- Time spent, and time saved (estimated from registry durations).
- **Caught**: a selected test failed in a run.
- **Missed**: a test passed in the previous full CI run, fails in this one, is not flaky, and no run merged in between selected it.
- Catch rate: caught / (caught + missed).
- Each miss by test name. It also enters the history, so the selector learns it.
- Selector cost.
- The 20 slowest and 20 flakiest test files.

A full CI run covering several PRs cannot name which one broke a test. Count the miss once, against the range.

## Phases (one PR each)

| # | Deliver | Done when |
| --- | --- | --- |
| 1 | Keep JUnit `time`; collect per-file duration and pass/fail/flaky history; ingest full CI results | History builds up from real runs and CI with no manual step |
| 2 | Registry tree and lazy summaries | An unchanged file is never summarized twice; tested with a fake model |
| 3 | Selector, craft, config, wiring; turn it on for this repository | A run stays within budget on a change to a core package; model failure runs 1–3 |
| 4 | Report | A seeded miss appears by name and lowers the catch rate |

## Constraints

- Follow `CLAUDE.md` and `docs/ground-rules/`.
- `fugaro update` alone must deliver any new config, permission or job change, safely with runs in flight.
- Record and JSON formats only gain fields.
- Hermetic tests. No new dependency without asking.
- Never edit `.github/workflows/`; stage changes under `docs/pending-workflows/`.
- Update the plugin skills and docs for any new command or config key.

## Settle before coding phase 1

Write a short plan under `docs/test-selector/` that answers these. Recommendations in brackets.

1. **How do full CI results reach the registry?** [The runner reads the latest full run's test artifacts at bootstrap with its git credential. Check that the credential may read Actions artifacts; unverified.]
2. **Who aggregates history, and under which bucket prefix and IAM?** [One writer, the project's scheduled job. Check what each account may write today.]
3. **How often does full CI run?** Misses surface only then. Here CI is dispatch-only plus a nightly full run. [Keep the nightly.]
4. **Does a release still require a full run on the tag's commit?** [Yes.]
