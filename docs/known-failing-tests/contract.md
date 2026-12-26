# Known-failing tests: the contract

What the tasks of [the plan](implementation-plan.md) build on. The field comments of `config.KnownFailures` and `task.KnownFailures` are the reference.

## Config

`workflows.<name>.known_failures: {workflow, max}` in the repository's `fugaro.yaml`. Absent is off. `workflow` is required; `max` is 0 to 200, and always set once loaded (default 10).

## Task field

`known_failures: {commit, ran_at, tests, fix_ci}`, absent when there is nothing to say.

## What the gate writes

| Launch | Field |
| --- | --- |
| Off, CI green, CI unreadable, or red naming no test | absent |
| At most `max` failing tests | `commit` and `ran_at` of the CI run, `tests` |
| More than `max` | none: the launch is refused |
| `--fix-ci`, or inherited from the run followed | `fix_ci: true` alone |

- `tests` are JUnit case IDs (`verify.TestCase.ID`), as CI named them.
- The gate drops control characters (and U+2028, U+2029) from a name, and omits a name that is not valid UTF-8, left empty or longer than 512 bytes: a cut name matches nothing. The limit counts failures before this.
- A stored list is never reused: every launch reads CI again. Only `fix_ci` is inherited.

## What the runner may rely on

`task.Validate` has passed: at most 200 names, each 1 to 512 bytes of UTF-8 with no control character or line separator; `commit` is empty or lower-case hex; `fix_ci` comes with no `tests`.

The names are still untrusted text: fence them in a prompt. A `[build failed]` or `[no test results]` name may be listed and is never excused.
