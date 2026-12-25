# Spec: stop a run whose tests need Docker

Owner, 2026-12-24. Addresses ask 1 (Docker is fatal, by default) of [#6700](https://github.com/dimipaun/fugaro/issues/6700). Ask 5 is [preflight](../preflight/spec.md); the others are not in scope here.

## Goal

A run whose verify fails because the job has no Docker daemon ends at that verify, with class `environment` and one line saying what the repository must change. No configuration.

## Why

A Cloud Run job has no Docker daemon, so a test that needs one can never pass there. Today the agent spends the stage finding that out: in #6700, seven test runs of 12 to 14 minutes, ending `stage implement timed out`, class `unclassified`.

The run stops at the first match and does not ask the agent to work around it. A workaround hides the fault in an unrelated pull request, and the next run meets it again; a stop puts it in front of a person once.

## Behaviour

- **Which verifies.** Every verify the runner makes: the agent's `fugaro verify` in a fenced stage (`verifyserve.go`), the gate's, and the run's last. Kinds test, build and lint.
- **When.** The verify failed, its output matches a Docker signature, and the job's environment has no `DOCKER_HOST`. A verify that passes never matches, whatever it printed. A job with `DOCKER_HOST` was promised a daemon, so a failure there is another fault.
- **Signatures.** A fixed list in the code, matched ignoring case:
  - `Could not find a valid Docker environment`
  - `Previous attempts to find a Docker environment failed`
  - `DockerClientProviderStrategy`
  - `Cannot connect to the Docker daemon`
  - `failed to connect to the docker API`
  - `Could not find a working container runtime strategy`
- **Where it looks.** If the JUnit reports name failed tests, only those tests' failure and error text. Otherwise the command's whole output, read as it streams: neither the stored tail nor the capped reply holds all of it. So a Docker error printed beside skipped tests does not stop a run whose real failure is another test.
- **Stop.** The runner records the failure, then cancels the running stage, as it does when the compression sidecar dies (`stopStageForSidecar`). No later stage, retry, resume or failed-test rerun starts. A halt or a cancel recorded first keeps its own ending.
- **Ending.** The ordinary end of a failed run: status `failed`, the work so far pushed, the pull request a draft.
- **Message.** One redacted line of at most 140 characters, a long test name clipped:
  `FooTest needs Docker, which this job does not have: make the repository's tests run without it.`
  With no test name it starts `The tests need Docker`, or `The build needs Docker` or `The lint needs Docker`.
- **Class.** `environment`: kind `infra`, not retryable, needs a person. The stalled-pull-request rule stops on it and does not relaunch.
- **Prompt.** When the job has no `DOCKER_HOST`, the coding stages' prompt gains one line: `This job has no Docker daemon: do not add tests that need one.` It speaks of new tests only, so it does not invite a workaround for old ones.

## Beside `preflight_failed`

Two classes, because they send a person to different places. `preflight_failed`: a command the project listed failed before the agent started; look at that command. `environment`: the runner recognised, in a verify, a fault no change of the agent's was asked to fix; look at the repository. Neither relaunches by itself.

## Accepted

- **A repair run gets one try.** A run sent to remove the Docker dependency must do it before its first verify, or it stops too. No exemption.
- **Each new run pays up to its first verify** until the repository is fixed. The base-line run (ask 3) is what would catch it sooner.
- **Tests the agent runs outside `fugaro verify`** are not seen. The runner's next verify is.
- **A repository that tests its own Docker error text** can match by accident when such a test fails.

## Not in scope

- Connection refused on a port, LocalStack's 4566 included: LocalStack also runs without Docker, so a refusal can be a slow start, a crash or a bug. It belongs to the per-project patterns.
- Per-project patterns, the registry and out-of-memory defaults, the base-line run, the repeat breaker, and the agent's own declaration (asks 2, 3, 4, 6).
- An off switch, and a scan of the repository at launch. A workflow that declares `needs: [docker]` is already refused at launch on Cloud Run.

## Constraints

- A reader that does not know `environment` shows `unclassified`; no format version moves.
- An older job image keeps today's behaviour until it is rebuilt.
- The failure text read from JUnit reports stays in memory: it is not added to the verify record.

## Tests

- Each signature, in a failed test's report: the stage is cancelled, no later stage or verify starts, class, message and draft as above.
- The same in the output with no reports, past the first 1 MiB and before the last stored line.
- A passing verify that prints a signature goes on.
- A signature in the output, and a failed test whose own text has none: the run goes on.
- `DOCKER_HOST` set: no stop and no prompt line.
- A match in the run's last verify: class `environment`, not `tests_failed`, and no rerun.
- A match in a gate's verify, in a build and in a lint.
- A halt, and a cancel, recorded before the match keep their endings.
- A secret in the test name or text is redacted from the reason.
- The stalled rule stops on the class.
- `connection refused` on 4566 alone goes on.

## Left to the builder

File and function names; the exact text each signature's tool prints today, checked against its source; and every list that names the classes (`internal/failure`, `internal/stalled`, the result and run-summary schemas, `docs/failure-classes/design.md`). The setup skill's "No Docker daemon" lines say that such a run now stops.
