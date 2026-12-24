# Reconciliation: stop a run whose tests need Docker

Checked against `main` at `b6e4cdb835`, 2026-12-24. Where this disagrees with [spec.md](spec.md), this wins.

One capability (one rule in the verify, one stop in the runner, one class): no capability map.

## Assumptions

- A1. "The job has no Docker daemon" is a fact the runner reads from its own job environment, never from the repository or the agent.
- A2. "Every verify the runner makes" means every call of `verify.Run` in `internal/runner`: `serveVerify`'s, `runGate`'s, `verifyRecord`'s (`verifyOnce`, `verifyAttempt`) and `rebaseStep`'s.
- A3. The rule is Fugaro's own and has no setting, so no config key, schema of a config file or project layer changes.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The runner makes the agent's verify | `verifyServer.serve` (`internal/runner/verifyserve.go`), for a fenced stage |
| Stopping a running stage | `r.haltStage`, the stage's cancel; `stopStageForSidecar` (`internal/runner/compression.go`) records a failure and calls it |
| One failure, first one kept, with its class | `failWithClass`; `finalize` reads it back through `failure()` and `failureClass()` |
| No daemon on Cloud Run | `Backend.hasDockerDaemon` and `DockerOnCloudRunError` (`internal/catalog/select.go`): a workflow that declares `needs: [docker]` is refused at launch |
| A job that has a daemon | the Batch backend puts `DOCKER_HOST` in the job's variables only when it mounts the socket (`internal/backend/batch/env.go`) |
| A class only a person can clear | `needsAPerson` (`internal/stalled/decide.go`) |

## Findings

- **F1 Gap.** The run's last verify still runs after a failed stage: `Run` calls `finalVerify` unless the run halted, set `skipPR` or spent its budget, and a recorded failure is none of these. A stopped run would pay for one more whole suite → R1.
- **F2 Wrong.** Cancelling the stage is not enough to stop the run. `review_first` and `triage` are `Skippable`: `stageOnce` turns their error into `skippedError` and the run goes on. The sidecar's stop has the same hole → R1.
- **F3 Gap.** The check gate, the digest step and the commit-reports step verify outside any stage, so there is no stage to cancel → R1.
- **F4 Wrong.** "The work so far pushed, the pull request a draft" does not hold for every run. A rebase run pushes nothing when its tests fail (`rebaseStep`, `endRebase`), and a run stopped at its check gate may have no commit, so no pull request → R2.
- **F5 Gap.** `verify.TestCase` holds no failure text: `junitCase` decodes `failure` and `error` as empty structs. The text has to be read in `ParseJUnit` → R3.
- **F6 Gap.** A verify can run several commands: `executeShards` and `runBuildShards` run one per shard and read each shard's reports apart. "The reports name failed tests" must be asked per command, or one shard's failed test would hide another's Docker error → R3.
- **F7 Gap.** `verify.TestCase` is written to disk for the test history (`writeCases`), so a new field on it must be left out of its JSON → R3.
- **F8 Wrong.** "No `DOCKER_HOST`" also describes `fugaro exec` on a person's machine, where a daemon can be up at the default socket. The prompt line would be false there → R4.
- **F9 Exists.** The signatures are the tools' own words, read in their sources on 2026-12-24: testcontainers-java (`DockerClientProviderStrategy`: the first two), testcontainers-node (`Could not find a working container runtime strategy`), and the Docker client (`Cannot connect to the Docker daemon`; `failed to connect to the docker API` in the newer one). testcontainers-go says `rootless Docker not found`, which the list lacks → R5.
- **F10 Gap.** The bare name `DockerClientProviderStrategy` is a class name. It is in the stack trace of the two Java messages, which already match, and in any other failure that passes through that class → R5.
- **F11 Gap.** The test name in the message comes from a report the repository's code writes. It can hold control characters or a secret → R6.
- **F12 Exists.** `Retryable` is printed and never acted on. What stops a relaunch is `needsAPerson`, which `Decide` asks first.
- **F13 Gap.** A daemon older than the job image reads `environment` as `unclassified` (`internal/runview`), so it may launch one follow-up before `MaxAttempts` stops it. `fugaro update` moves both; no gate is added, by CLAUDE.md's "A writer never judges a reader's release".
- **F14 Rule.** The vocabulary is pinned in one sweep: `failure.Classes()`, both schemas, the table and the count sentence in `docs/failure-classes/design.md`, and `fcCountWord` (`internal/cli/docs_pr_state_test.go`), whose words end at Twenty-Five → T1 does all of it. The preflight plan's Task 3 edits the same lines: whichever lands second rebases and takes the next count.
- **F15 Rule.** The prompt and the plugin skills are security paths, so the tasks that touch them get an Opus review.
- **F16 Gap.** `verify.Run` returns a record on a timeout, with `Passed` false. A suite that hangs on Docker until its clock runs out is still this fault → R7.

## Decisions

| # | Question | Answer (owner, 2026-12-24) |
| --- | --- | --- |
| D5070 | Stop at the first match, or tell the agent and stop at the second? | **Stop at the first** (not the recommendation, which was the second). An agent told to work around it would do so in run after run, and nobody would fix the repository |
| D5071 | One class for this and preflight, or two? | **Two** (not the recommendation, which was one): `environment` here, `preflight_failed` for the preflight check |

## Resolutions

Each has one defensible answer.

- **R1 (F1, F2, F3).** The fault is held on the run, like a halt, and read at four points: `stageOnce` before a stage starts, `stageOnce` after the agent returns and ahead of the `Skippable` case, the agent loop after `runGate`, and `Run` before `finalVerify`. `finalVerify` itself makes no second attempt after a match.
- **R2 (F4).** Each run ends the way it ends today when it fails: a coding run with commits pushes them to a draft; one with none opens nothing; a rebase run pushes nothing. Only the class and the reason are new. A rebase run's class is `environment` in place of `tests_failed`.
- **R3 (F5, F6, F7).** The match is made inside `internal/verify`, per command: if that command failed and its reports name failed tests, only their failure and error text counts; otherwise its whole output, matched as it streams. The record carries the answer in one in-memory field (`json:"-"`): matched or not, and the test's name. The failure text itself is not kept.
- **R4 (F8).** The stop needs only what the spec says: no `DOCKER_HOST` in the job's environment. On a person's machine a match still means Docker could not be reached. The prompt line also needs the run not to be a local invocation (`Deps.Local`).
- **R5 (F9, F10).** The signature list is: `Could not find a valid Docker environment`, `Previous attempts to find a Docker environment failed`, `Could not find a working container runtime strategy`, `rootless Docker not found`, `Cannot connect to the Docker daemon`, `failed to connect to the docker API`. The bare class name is dropped.
- **R6 (F11).** The test name goes through the runner's redaction, then `pluginwire.Printable`, then a clip that keeps the whole line within 140 characters, as `verifySummaryLine` already does for the registry.
- **R7 (F16).** A verify that timed out counts as failed for this rule, and gets no rerun.

## Hard questions

- **Can a hostile agent use it?** It can write a report that matches, and so end its own run as failed, with a draft. It gains nothing: it can already fail the tests, and a match never makes a run ready.
- **Can it stop a run that was fine?** Only a verify that failed can match, and with reports only a failed test's own text. What is left is a repository that tests this very error text, and a command with no reports that prints the error and fails for another reason. Both accepted.

## Open tensions

None.

## UNVERIFIED

- U1. That a real Gradle or Maven report carries the message inside the failed case's `failure` or `error` text. Issue #6700 quotes the exception as the cause of an `initializationError`, which is where JUnit puts it. The first real stop settles it.
