# Implementation plan: stop a run whose tests need Docker

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

**Status: nothing is implemented; no task is approved, and each needs the owner's explicit go.** Answers that shaped the plan:
- D5070: the run stops at the first match; the agent is not asked to work around it (T3).
- D5071: `environment` is its own class beside `preflight_failed` (T1).
- D5072: the output counts only when the command wrote no test result (T2).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. Hermetic tests, no secret-shaped literal. A test name below that is not in the code today is a new test. A red step assumes the bare new symbol exists, so that the test compiles. A test's failure message names a signature by its index and never prints it: this repository's own runs would match it.
- **Always:** the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` when a doc or skill changes. **Ask first:** a new dependency, any `--json` or run-record field. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a launch gate for an older reader (F13), a setting or off switch.
- The decoupling pass is on (`planning.decoupling: true`); the repository's rigor is `pro` with no area rules.

## Global constraints and review focus

- A command that passes never matches (T2's `TestDockerMissingNeedsAFailure`).
- With any test result in the reports, a signature elsewhere in the output does not count (T2's `TestDockerMissingReadsOnlyFailedTests`).
- The verify record and the test history on disk are byte for byte what they are today (T2's `TestDockerMissingIsNotStored`).
- After a match no stage and no verify starts, skippable stages and later gate steps included, and a queued pause does not suspend the run (T3's `TestNoDockerStopsASkippableStage`, `TestNoDockerAtTheGate`, `TestNoDockerSkipsTheLastVerify`, `TestNoDockerOutranksAPause`).
- Every place the runner makes a verify applies the rule (T3's `TestEveryRunnerVerifyReadsNoDocker`).
- A halt or a cancel recorded first keeps its ending (T3's `TestNoDockerYieldsToAHaltAndACancel`).

## Tasks

One slice. T1, T2 and T5 are inert until T3; T4 is useful alone.

### T1: the `environment` class
- Acceptance: `failure.Environment` (`environment`) is in the vocabulary after `ConfigInvalid`, with `{Kind: KindInfra, Retryable: false, NeedsOwner: true}`; both schemas and the design's table and count agree with it; the stalled rule stops on it with `needs_a_person` and names no setting.
- Files: `internal/failure/failure.go` (its two counts too), `internal/stalled/decide.go` (`needsAPerson`), `internal/stalled/decide_test.go`, `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `docs/failure-classes/design.md` (§3's table and its three counts of the values), `internal/cli/docs_pr_state_test.go` (`fcCountWord`).
- Size: seven files, past the five-file guide on purpose: the pins of F14 fail together, and each edit is a line or two.
- Interfaces: produces `failure.Environment`, used by T3.
- Tests: a `TestDecideTable` row for the class; the existing `TestFailureClassesAreClosedAndPropertyComplete`, `TestResultSchemaFailureClassesAgreeWithGo`, `TestSummarySchemaFailureClassesAgreeWithGo`, `TestDocsFailureClassDesignPinsTheVocabulary`.
- Command: `go test ./internal/failure/ ./internal/stalled/ -count=1 && go test ./schemas/ -run FailureClasses -count=1 && go test ./internal/cli/ -run 'DocsFailureClass|GroupBy' -count=1`
- Red step: the `TestDecideTable` row answers `launch` until the class is in `needsAPerson`.
- Depends on: none.
- Commit: `feat(failure): the environment class`
- Reviewer tier: standard.

### T2: a verify says when Docker is what is missing
- Acceptance: `verify.Run` of any kind, sharded or not, sets `Record.NoDocker` when a command of it failed and matches one of R5's signatures by R3's rule. `NoDocker` is a pointer to the matched test's name, empty when the output matched instead; it is `json:"-"`. The match ignores case, holds across two writes of one stream (standard output and error are matched apart), and does not depend on the stored tail or on the caller's writer.
- Files: `internal/verify/nodocker.go` (new: the signatures and the matching writer), `internal/verify/nodocker_test.go` (new), `internal/verify/junit.go` (match the `message` attribute and the body of every `failure` and `error` while decoding; `TestCase` keeps one `json:"-"` flag), `internal/verify/verify.go`, `internal/verify/shards.go` (`executeShards`, `runBuildShards`).
- Interfaces: produces `Record.NoDocker *string`, used by T3.
- Tests: `TestDockerMissingSignatures` (each one, and in other case), `TestDockerMissingNeedsAFailure`, `TestDockerMissingReadsOnlyFailedTests`, `TestDockerMissingTwoFailuresInOneCase` (the signature in the first), `TestDockerMissingBuildFailureBesideASkip` (an empty failed case and a signature in the output: no match), `TestDockerMissingNeedsAFreshFailure` (F22), `TestDockerMissingSkipBesideACompileError` (D5072: skipped and passed cases, a signature in the output, exit 1: no match), `TestDockerMissingInOutput` (no reports, past the first 1 MiB, before the last stored line, split across writes), `TestDockerMissingPerShard` (each shard with its own `reports`: one fails a plain test, another prints a signature and has no reports), `TestDockerMissingInBuildAndLint`, `TestDockerMissingAfterATimeout` (a failed case matches, the output alone does not), `TestDockerMissingIgnoresAConnectionRefused` (`Connection refused: localhost:4566`), `TestDockerMissingIsNotStored`.
- Command: `go test ./internal/verify/ -run 'DockerMissing|ParseJUnit|Shard|ReadCases' -count=1`
- Red step: `TestDockerMissingSignatures` finds `NoDocker` nil.
- Depends on: none.
- Commit: `feat(verify): a failed verify says when it needed Docker`
- Reviewer tier: standard.

### T3: the run stops there
- Acceptance: when `noDockerDaemon()` holds and a verify the runner made returns `NoDocker`, the run records the reason and `failure.Environment`, cancels the running stage if there is one, and starts no further stage, verify or rerun (R1). It ends as R2 says. The verifies outside a stage (gate and its autofix, digest, commit-reports, rebase) stop there too. The reason is one line within 140 characters (R6): `FooTest needs Docker, which this job does not have: make the repository's tests run without it.`, or `The tests need Docker, …`, `The build needs Docker, …`, `The lint needs Docker, …` with no test name. The setup skill's rule on Docker, in both files that carry it, says a run whose tests need Docker stops.
- Files: `internal/runner/nodocker.go` (the stop and the message, beside T4's predicate), `internal/runner/nodocker_stop_test.go` (new, `package runner_test`: the whole runs), `internal/runner/nodocker_stop_internal_test.go` (new, `package runner`: the rest), `internal/runner/export_test.go` (a `RunHandle` method that records the fault, beside `HaltNow`), `internal/runner/runner.go` (`stageOnce` twice, four returns in `agentLoop`, the condition before `finalVerify`), `internal/runner/yield.go` (`pauseAtStageBoundary`), `internal/runner/gate.go` (`runGate`, `verifyRecord`, `finalVerify`), `internal/runner/verifyserve.go`, `internal/runner/rebase.go`, `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/services-and-images.md`.
- Size: eleven files on purpose: one rule, with a line or two at each place a verify returns or a stage starts. Splitting it would ship a run that stops at some verifies and not at others.
- Interfaces: consumes T1's `failure.Environment`, T2's `Record.NoDocker`, T4's `noDockerDaemon()`.
- Tests, in three kinds, because the harness runs as a local invocation and serves no verify:
  - a served verify, on `verifyserve_test.go`'s `newServed` with a cancel spy as `haltStage` and its own `Deps.Env`: `TestNoDockerServedVerifyStopsTheStage` (reason, class, the stage's cancel; a pass, and a job with `DOCKER_HOST`, cancel nothing);
  - whole runs that record the fault from the agent's step through `RunHandle`: `TestNoDockerStopsTheRun` (no later stage, class, reason, commits pushed to a draft), `TestNoDockerStopsASkippableStage`, `TestNoDockerSkipsTheLastVerify`, `TestNoDockerOutranksAPause`, `TestNoDockerOutranksTheStageTimeout`, `TestNoDockerYieldsToAHaltAndACancel` (recorded before and after the match: status, class and reason, as R1 says);
  - whole runs whose own command prints a signature and fails: `TestNoDockerAtTheLastVerify` (a reported failed test and a `rerun_failed` command: class `environment`, one attempt), `TestNoDockerReplacesAStageTimeout`, `TestNoDockerAtTheGate` (no agent starts, a draft on the empty commit), `TestNoDockerAfterTheAutofix`, `TestNoDockerInARebaseRun` (nothing pushed), `TestNoDockerAfterTheDigestStep` and `TestNoDockerAfterCommitReports` (no review starts, no message taken), `TestNoDockerWithADaemon` (`DOCKER_HOST` set: the run goes on).
  - And `TestNoDockerGateReturnsAtTheMatch` (a direct `runGate` of two steps, as `gate_internal_test.go` calls it, with its own `Deps.Env`), `TestNoDockerReason` (test, build and lint; a long name, a control character, a secret value of the run's: one line within 140 characters), `TestEveryRunnerVerifyReadsNoDocker` (over the source, as `TestEveryRunnerVerifyCallsTheHook` does).
- Command: `go test ./internal/runner/ -run 'NoDocker|RunnerVerify|ServedVerify|FinalVerify|RebaseVerify|DigestStep|CommitReports|LauncherPauses|NoCommitsStill' -count=1 && go test ./plugin/ -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestNoDockerAtTheLastVerify` ends with class `tests_failed`.
- Depends on: T1 (the class), T2 (the match), T4 (the predicate, and two files: `internal/runner/nodocker.go`, `internal/runner/runner.go`).
- Commit: `feat(runner): stop a run whose tests need Docker`
- Reviewer tier: opus, with a mandatory independent review: it decides how a run ends and edits a plugin skill.

### T4: the coder is told not to add tests that need Docker
- Acceptance: `noDockerDaemon()` is true when the job's environment (`jobEnv`) has no `DOCKER_HOST`. When it holds and the run is not a local invocation (R4), `SystemPrompt` carries one rule line, `- This job has no Docker daemon: do not add tests that need one.`; otherwise the prompt is byte for byte today's. Review stages' prompts do not change.
- Files: `internal/runner/nodocker.go` (new: the predicate), `internal/runner/nodocker_test.go` (new), `internal/runner/prompts.go` (`PromptData`, `SystemPrompt`), `internal/runner/runner.go` (`systemPromptData`).
- Interfaces: produces `(*run).noDockerDaemon() bool`, used by T3.
- Tests: `TestPromptSaysNoDocker`, `TestPromptUnchangedWithADaemon` (`DOCKER_HOST` set, and a local invocation), `TestPromptNoDockerIsTheCodersOnly` (no review prompt carries it).
- Command: `go test ./internal/runner/ -run 'TestPrompt|TestSystemPrompt' -count=1`
- Red step: `TestPromptSaysNoDocker` finds no such line.
- Depends on: none.
- Commit: `feat(runner): tell the coder the job has no Docker`
- Reviewer tier: opus, with a mandatory independent review: it changes an agent's prompt.

### T5: the Go converter keeps a dead package's output
- Acceptance: when a package fails with no test result, the `[no test results]` case's failure body is the last 64 KiB of the package's own output. `[build failed]` and every other case are byte for byte what they are today.
- Files: `internal/verify/gotestjunit/main.go` (`add`, `results`, and the comment on `xmlFailure`, which says only the element's presence is read), `internal/verify/gotestjunit/main_test.go`.
- Interfaces: none: T2 reads the body as it reads any failure's.
- Tests: `TestNoTestResultsKeepsThePackageOutput` (a `TestMain` that prints and exits), `TestNoTestResultsBodyIsBounded`, `TestBuildFailedBodyStaysEmpty`.
- Command: `go test ./internal/verify/gotestjunit/ -count=1`
- Red step: `TestNoTestResultsKeepsThePackageOutput` finds an empty body.
- Depends on: none.
- Commit: `feat(gotestjunit): keep the output of a package that died`
- Reviewer tier: standard.

## Parallel execution

### The dependencies broken and kept

- **None broken.** T3 needs one constant from T1, one field from T2 and one method from T4. A contract holding the three would be most of T1 and T4, and T3's tests need T2's matching to be real, so it would add two tasks and a level.
- **Kept:** T3 on T1 (the class), T3 on T2 (its behaviour), T3 on T4 (the predicate and two shared files).

### Levels

| Level | Tasks |
| --- | --- |
| 0 | T1, T2, T4, T5 |
| 1 | T3 |

Critical path: two tasks, T2 → T3 by weight (3.5). The graph read counts tasks alone and prints T1 → T3.

### Shared files

| File | Tasks (in order) |
| --- | --- |
| `internal/runner/runner.go` | T4 → T3 |
| `internal/runner/nodocker.go` | T4 → T3 |

No other file is written by two tasks. Outside this plan, the preflight plan (not merged) writes some of the same files: its Task 3 T1's (F14), its Task 4 `internal/runner/runner.go`, its Task 5 the setup skill. Those pairs do not run at once.

### Contract changes anticipated

None: there is no contract.

## Checks the plan takes

None. T3's last kind of test drives a real `verify.Run` end to end, and the signatures are read from the tools' sources (F9). Checks 1720–1729 stay reserved.

## After-deploy steps

None: the release's `### For operators` stays "run `fugaro update`". Its Highlights say that a run whose tests need Docker now stops at its first failed verify, so a repository that lived with such failures in its drafts sees shorter runs and the new class.

## Considered and declined

- Telling the agent first and stopping at the second match (D5070).
- One class shared with preflight (D5071).
- Matching a refused connection on LocalStack's port, a per-project pattern list, and an off switch (spec, "Not in scope").
- Fixing two holes this found in today's code, each with its own issue: a dead sidecar under a skippable stage (#6719), and a queued pause that hides an ordinary failed stage (#6718). #6718 edits `pauseAtStageBoundary` too: it and T3 do not run at once.
- Reading the whole output when a failed case has no text (F20).
- Stopping the shards after a matching one, and a match for an unparsable report (R8).
- A field on the verify record or the run record for the match: the class and the reason already say it.
- An owner-run live check: see "Checks the plan takes".
