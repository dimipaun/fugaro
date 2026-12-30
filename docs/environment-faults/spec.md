# Spec: a suite that died is not failing tests

Owner: Dimi Paun, 2026-12-27. For [#6700](https://github.com/dimipaun/fugaro/issues/6700), its comment on memory. Ask 1 is built ([fatal-environment](../fatal-environment/spec.md)), and so is ask 5 ([preflight](../preflight/spec.md)); [known-failing-tests](../known-failing-tests/spec.md) covers tests that are red in CI.

## Goal

A run whose test suite died says so, and says when memory killed it. No configuration.

## Why

In the follow-up of #6700 the test JVM was killed for memory three times. The run ended `tests_failed` with no failing test, and nothing in it named memory.

## 1. A suite that did not finish

A test command that failed, wrote test results and named no failed test is never `tests_failed`. The class is `unverified_final_commit`, and the reason is `the test suite did not finish: the command failed and named no failed test`. When the run's first attempt named a failed test and its rerun names none, the reason is `the first test run failed <test>; the rerun failed and named no failed test`.

A command that wrote no results at all stays `tests_failed`: a workflow with no report paths looks the same.

## 2. Out of memory

- **Evidence.** The kernel killed a process for memory while the verify ran. Memory near the limit alone is not evidence: it is shown, never acted on.
- **When it counts.** The verify failed and no single test failed by its own name.
- **First time.** The agent is told that the suite was killed for memory, and goes on. The run's last verify is run again whole.
- **Second time in the run.** The run stops with class `environment`:
  `The tests ran out of memory (8Gi, job profile standard): give the workflow a larger job_profile.` It names a larger profile when the project has one.
- **Shown.** `diagnose` and the pull request's status section carry each stage's peak memory and the job's limit.
- **Unreadable evidence** says nothing and changes nothing.

## Not in scope

- Rerunning failed tests on the base commit, in any form. The owner dropped it: too fuzzy.
- Patterns over verify output, a full base-line run, a repeat breaker, and a way for the agent to declare a fault.
- Raising a job's memory automatically.

## Constraints

- No new class and no new configuration key. New record fields are optional; no format version moves.
- Everything lives in the job image: an older one keeps today's behaviour until it is rebuilt.
- Docker's stop, a halt and a cancel keep their own endings.

## Unverified

That a process in a Cloud Run job can read the kernel's memory-kill count and a peak. Part 2 needs an owner-run check in a real job **before** it is built.

## Tests

- Results written, exit 1, no failed test: `unverified_final_commit`. No results written: `tests_failed`.
- A memory kill once: goes on. Twice: stops. A memory kill beside a test that failed by its own name: no stop.
