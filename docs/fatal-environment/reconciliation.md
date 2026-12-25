# Reconciliation: stop a run whose tests need Docker

Checked against `main` at `b6e4cdb835`, 2026-12-24. Where this disagrees with [spec.md](spec.md), this wins.

One capability (one rule in the verify, one stop in the runner, one class): no capability map.

## Assumptions

- A1. "The job has no Docker daemon" is a fact the runner reads from its own job environment, never from the checkout or the agent. The image's own `ENV` is part of that environment, so whoever writes the image can switch the rule off; they could change the tests too.
- A2. "Every verify the runner makes" means every call of `verify.Run` in `internal/runner`: `serveVerify`'s, `runGate`'s, `verifyRecord`'s (`verifyOnce`, `verifyAttempt`) and `rebaseStep`'s.
- A3. The rule is Fugaro's own and has no setting, so no config key, schema of a config file or project layer changes.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The runner makes the agent's verify | `verifyServer.serve` (`internal/runner/verifyserve.go`), for a fenced stage |
| Stopping a running stage | `r.haltStage`, the stage's cancel; `watchSidecar` (`internal/runner/compression.go`) records a failure and cancels through it |
| One failure, first one kept, with its class | `failWithClass`; `finalize` reads it back through `failure()` and `failureClass()` |
| No daemon on Cloud Run | `Backend.hasDockerDaemon` and `DockerOnCloudRunError` (`internal/catalog/select.go`): a workflow that declares `needs: [docker]` is refused at launch |
| A job that has a daemon | the Batch backend puts `DOCKER_HOST` in the job's variables only when it mounts the socket (`internal/backend/batch/env.go`) |
| A class only a person can clear | `needsAPerson` (`internal/stalled/decide.go`) |

## Findings

- **F1 Gap.** The run's last verify still runs after a failed stage: `Run` calls `finalVerify` unless the run halted, set `skipPR`, spent its budget, or is a report or replay run, and a recorded failure is none of these. A stopped run would pay for one more whole suite → R1.
- **F2 Wrong.** Cancelling the stage is not enough to stop the run. `review_first` and `triage` are `Skippable`: `stageOnce` turns their error into `skippedError` and the run goes on. The sidecar's stop has the same hole, filed as #6719 → R1.
- **F3 Gap.** The check gate, the digest step and the commit-reports step verify outside any stage, so there is no stage to cancel → R1.
- **F4 Wrong.** "The work so far pushed, the pull request a draft" does not hold for every run. A rebase run pushes nothing when its own tests fail (`rebaseStep`, `endRebase`). A first run with no commit pushes an empty one, its subject the reason, and opens a draft (`finalize`, `CommitEmpty`; `TestNoCommitsStillOpensDraft`) → R2.
- **F5 Gap.** `verify.TestCase` holds no failure text: `junitCase` decodes `failure` and `error` as empty structs. The text has to be read in `ParseJUnit` → R3.
- **F6 Gap.** A verify can run several commands, one per shard. `executeShards` reads each test shard's reports apart, so "the reports name failed tests" must be asked per command, or one shard's failed test would hide another's Docker error. A build and a lint read no reports at all → R3.
- **F7 Gap.** `verify.TestCase` is written to disk for the test history (`writeCases`), so a new field on it must be left out of its JSON → R3.
- **F8 Wrong.** "No `DOCKER_HOST`" also describes `fugaro exec` on a person's machine, where a daemon can be up at the default socket. The prompt line would be false there → R4.
- **F9 Exists.** The signatures are the tools' own words, read in their sources on 2026-12-24: testcontainers-java (the first two), testcontainers-node (`Could not find a working container runtime strategy`), and the Docker client (`Cannot connect to the Docker daemon`; `failed to connect to the docker API` in the newer one). Three more tools have words the list lacks: testcontainers-go (`rootless Docker not found`), docker-py (`Error while fetching server API version`) and testcontainers-dotnet (`Docker is either not running or misconfigured`) → R5.
- **F10 Gap.** The bare name `DockerClientProviderStrategy` is a class name. It is in the stack trace of the two Java messages, which already match, and in any other failure that passes through that class → R5.
- **F11 Gap.** The test name in the message comes from a report the repository's code writes. It can hold control characters or a secret → R6.
- **F12 Exists.** `Retryable` is printed and never acted on. What stops a relaunch is `needsAPerson`, which `Decide` reads before it can land or launch anything.
- **F13 Gap.** A daemon older than the job image reads `environment` as `unclassified` (`internal/runview`), so it may launch one follow-up before `MaxAttempts` stops it. `fugaro update` moves both; no gate is added, by CLAUDE.md's "A writer never judges a reader's release".
- **F14 Rule.** The vocabulary is pinned in one sweep: `failure.Classes()`, both schemas, the table and the count sentence in `docs/failure-classes/design.md`, and `fcCountWord` (`internal/cli/docs_pr_state_test.go`), whose words end at Twenty-Five → T1 does all of it. The preflight check merged first (#6721) and moved these lines: T1 takes the next count and extends the words if they run out.
- **F15 Rule.** The prompt and the plugin skills are security paths, so the tasks that touch them get an Opus review.
- **F16 Gap.** `verify.Run` returns a record on a timeout, with `Passed` false, so the rule has to say what a timeout means → R7.
- **F17 Gap.** `runGate` loops over the check steps and only collects the failures. A recipe holds at most one check step today (`internal/recipe`), so nothing runs after a match yet; the loop still has to return at one → R1.
- **F18 Gap.** `pauseAtStageBoundary` runs before each stage and before `finalVerify`, and asks only about a halt. A pause a launcher queued would suspend the run, lose the reason, and pay for the same verify on resume → R1. An ordinary failed stage has the same hole today, filed as #6718.
- **F19 Gap.** `markCancelled` sets a flag and the reason comes later, so a match in between would end a cancelled run with Docker's sentence. A stage's own timeout, read after the agent returns, would turn a match into a governance halt → R1.
- **F20 Gap.** This repository's Go converter writes a failed case with an empty body, `[no test results]`, when `TestMain` dies (`results`, `internal/verify/gotestjunit/main.go`), and drops the package's own output (`add`). The spec's rule then has no text to match. Reading the whole output instead would be worse: a compile error is an empty `[build failed]` case too, and beside a test that skips itself with Docker's words it would stop a sound run → R3, R9.
- **F21 Gap.** One test case can hold several `failure` elements, and decoding into one field keeps only the last. Keeping every body would also hold a whole report's text in memory → R3.
- **F22 Gap.** A verify can be failed by an earlier failure that did not run again (`compareRerun`), with exit 0. "The command failed" needs its own meaning → R3.
- **F23 Gap.** `serveVerify` gives an unfenced stage no socket (`agentFence`: no gateway, or a stage on an account of its own), `executeShards` runs every shard, and `verify.Run` returns an error and no record for a report it cannot parse → R8.
- **F24 Gap.** A stage with no fence can time out on Docker before the runner's own verify sees it. The first failure is kept (`failWithClass`), so the class would stay `stage_timeout`, on which `Decide` launches a follow-up → R1.
- **F25 Gap.** After the autofix's, the digest's and the commit-reports step's verify, `agentLoop` does more before the next stage: it can take queued messages, and `beforeReview` can record a governance halt → R1.
- **F26 Gap.** By the spec's rule the whole output counts when no test failed. A Maven build whose one module skips its Docker tests, and says so, while another has a compile error would stop as `environment` → D5082.

## Decisions

| # | Question | Answer (owner, 2026-12-24) |
| --- | --- | --- |
| D5080 | Stop at the first match, or tell the agent and stop at the second? | **Stop at the first** (not the recommendation, which was the second). An agent told to work around it would do so in run after run, and nobody would fix the repository |
| D5081 | One class for this and preflight, or two? | **Two** (not the recommendation, which was one): `environment` here, `preflight_failed` for the preflight check |
| D5082 | When no test failed, when does the output count? | **Only when the command wrote no test result at all** (the recommendation; it narrows the spec's rule). A Docker failure that comes after some tests have reported is missed |

## Resolutions

Each has one defensible answer.

- **R1 (F1, F2, F3, F17, F18, F19, F24, F25).** The fault is held on the run, like a halt. It is recorded, with the reason and the class, in one step under `r.mu`. That step does nothing when a halt or a cancel is already there, replaces a failure whose class is `stage_timeout`, and keeps any other earlier failure's reason and class. A halt or a cancel that lands later still wins, as it does over any failed stage today: a halt with its own reason, a cancel with status and class `cancelled` and Docker's reason kept. The fault is read at six points:
  - `stageOnce`, beside the halt check before a stage starts;
  - `stageOnce` after the agent returns, directly after the halt check there, so ahead of the stage's own timeout, a pause and the `Skippable` case, with an error that is not a `skippedError`;
  - `runGate`, which returns at the match; `agentLoop` then returns, before it reads the gate's error;
  - `agentLoop`, which returns after the autofix's verify, the digest step and the commit-reports step, before it reads the step's error;
  - `pauseAtStageBoundary`, which leaves the pause unanswered as it does for a halt;
  - `Run`, before `finalVerify`. `finalVerify` itself makes no second attempt after a match.
- **R2 (F4).** Each run ends the way it ends today when it fails, the empty commit of a first run included. Only the class and the reason are new. In `rebaseStep`'s own verify the class is `environment` in place of `tests_failed`, and nothing is pushed.
- **R3 (F5, F6, F7, F20, F21, F22, F26).** The match is made inside `internal/verify`, per command, for a command that itself failed: a non-zero exit, a timeout, or a failed case in the reports it just wrote.
  - If any case failed, only the failed cases' failure and error text counts, as the spec says.
  - If the command wrote no test result at all, its whole output counts, matched as it streams, unless it timed out (D5082). That covers every build and lint. Each of the two streams has its own matcher.
  - If it wrote results and none failed, nothing counts.
  - The text is matched and dropped while the report is decoded, every `failure` and `error` of a case included. The record carries the answer in one in-memory field (`json:"-"`): matched or not, and the test's name.
- **R4 (F8).** The stop needs only what the spec says: no `DOCKER_HOST` in the job's environment. On a person's machine a match still means Docker could not be reached. The prompt line also needs the run not to be a local invocation (`Deps.Local`).
- **R5 (F9, F10).** The signature list is: `Could not find a valid Docker environment`, `Previous attempts to find a Docker environment failed`, `Could not find a working container runtime strategy`, `rootless Docker not found`, `Error while fetching server API version`, `Docker is either not running or misconfigured`, `Cannot connect to the Docker daemon`, `failed to connect to the docker API`. The bare class name, which the spec lists, is dropped.
- **R6 (F11).** The test name goes through the runner's redaction, then `pluginwire.Printable`, then a clip that keeps the whole line within 140 characters, as `verifySummaryLine` already does for the registry.
- **R7 (F16).** A timed-out command matches only by a failed case's text, and then gets no rerun. Its output does not count: a slow suite that prints a Docker skip is a `verify_timeout`.
- **R8 (F23, F24).** Accepted: a run whose unfenced coder failed first for another reason keeps that class, so one follow-up may still launch; a coder stage with no fence is stopped only by the runner's next verify; the shards after a matching one still run; a report that cannot be parsed gives no record, as today, so no match. A review stage is served a verify too, and a match there ends the run the same way.
- **R9 (F20).** The converter writes the package's own output, its last 64 KiB, into the `[no test results]` case. `[build failed]` stays as it is.

## Hard questions

- **Can a hostile agent use it?** It can write a report that matches, and so end its own run as failed. That also calls a failing test an environment fault and stops the automatic follow-up. The effect is only ever a stop in front of a person: a match never makes a run ready. A pull request's code can do the same to an independent review of it, which then ends with no verdict.
- **Can it stop a run that was fine?** Only a command that failed can match, and a failed test is judged by its own text. What is left is a repository that tests this very error text, and a command that writes no test result, prints the error and fails for another reason. Both accepted.

## Open tensions

None.

## UNVERIFIED

- U1. That a real Gradle or Maven report carries the message inside the failed case's `failure` or `error` text. Issue #6700 quotes the exception as the cause of an `initializationError`, which is where JUnit puts it. The first real stop settles it.
