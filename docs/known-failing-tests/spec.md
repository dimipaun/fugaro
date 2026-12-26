# Known-failing tests

Status: draft, awaiting the owner's approval.

## Why

A job that inherits a red test burns budget fixing what it did not break, or ends a draft through no fault of its own. Past a point, a new run is money spent on a bad base.

## Goals

- Jobs are told which tests already fail in CI, and leave them alone.
- Too much breakage stops new launches until CI is under control.

Not goals: fixing CI, detecting tests that fail only in jobs (#6871, #6700).

## Design

- **Source.** The launcher reads the JUnit reports of the latest finished CI run on the base branch, with its own git host login. GitHub first. A cancelled run is skipped for the one before it.
- **Task field.** The failing test names and the CI commit go in the task as a structured field, not only as brief text.
- **Runner.** The agent is told to leave those tests alone. They are left out of the pass/fail verdict, in `fugaro verify` and the final verify, so the PR can be ready. The PR names them.
- **Breaker.** The launch is refused, with the fix printed, when CI has more than N failing tests (default 10, set in `fugaro.yaml`), or CI is red with no readable test names (for example a broken build).
- **Fix runs.** `--fix-ci` launches with no refusal and no ignore list.
- **Unreadable CI** (no access, expired reports): say the cause and launch with no list.
- **Daemon.** Its launches follow the same rules; its credential needs CI read access, granted by the owner.

## Approaches

| Way | Trade-off |
|-----|-----------|
| **Launcher reads CI reports** (chosen) | No CI change where reports are uploaded; the daemon needs read access. |
| CI publishes a list to the bucket | Works for every launcher and host; each repo needs a workflow change and cloud credentials in CI. |
| Launching agent reads logs | Little code, any test tool; plain, console and daemon launches get nothing. |
| Job re-runs failures on the base commit | Exact, no CI access; costs job time. Not chosen: the owner wants CI as the source. |

## Calls made here, to check

- Off unless `fugaro.yaml` names the CI workflow and report artifact.
- A PR with only known failures is ready.
- Green CI means an empty list.
- An older runner ignores the field and ends a draft, so no version gate.

## Known limits

- The list is as fresh as the last CI run.
- Tests are matched by name, so a known-failing test that breaks in a new way is hidden.

## Left to the plan

Task and config schema, console and `--json` display, follow-up runs, shards and reused passed tests, Bitbucket.
