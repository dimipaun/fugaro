# Implementation plan: a workflow's test is a list of shards

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go (owner, 2026-12-11: "not yet").

The answers it builds on (owner, 2026-12-11):
- Shards in `fugaro.yaml` version 2, beside command-lists' list form. Every task ships in the release that opens version 2 (D3974, D3978).
- `when.changed` and `when.env`. Variables come from `fugaro run --env` and are matched against launcher variables only. Names in the reserved set are refused (D3973, amended); any other name is accepted and recorded (D3976). There is no launch gate (D3975).
- The agent picks shards with `fugaro verify test --shard`, never on the final verify, whose inputs are the runner's own (D3977).
- Intermediate verifies match the change since the last passing verify (D3970), and every selected shard runs (D3971).
- `settings` shows a sharded test and never writes one; the console shows the CLI's text (D3972, D3979).

## Order across plans

The graph holds this plan's edges only. These waits are on command-lists tasks, which the graph can't hold: **launch each task only after the command-lists tasks it waits on have merged.**

| test-shards task | Waits on command-lists | Why |
| --- | --- | --- |
| T1 | T1, T3 | the version-2 decode and join; both write `schemas/fugaro.schema.json` |
| T2 | T2, T3 | the layer's version 2; `schemas/project-layer.schema.json` |
| T8 | T5 | `settings_read.go`, `settings_write.go` |
| T10 | T8 | the skills, `docs/project-layer.md`, the website |
| T11 | T9 | `docs/gcp-live-checklist.md` |

The command-lists release waits for this plan's tasks (D3978); `docs/command-lists/README.md` says so.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`: hermetic tests, `//fugaro:labels` on a new test file in an opted-in package, no secret-shaped literal (an `--env` value in a test is a plain word).
- Targeted tests, named in each task; the Docs filter for a doc change; `-timeout 40m` on `internal/cli` and `internal/runner`.
- Always: build, `gofmt -l .`, `go vet ./...` before each commit; a schema or doc changes with the code that needs it.
- Ask first: a new dependency (none needed: doublestar is in `go.mod`).
- Never: edit `.github/workflows/`; prefix `Record.Failed` IDs (F7); pass `--env` values into the agent's process environment, build or lint (R6); let the final verify read its inputs from `workflow.json` or from a ref (R8).

## Global constraints and review focus

- A sharded workflow's `Test` string runs every shard in order, each in its own subshell (R1, F19). Pinned by T1's `TestShardedTestJoinsEveryShard`.
- The final verify can't be narrowed by the agent: a pick is refused with `--final`, a picked record never makes a run ready or moves the next base, and the final verify's base and settings are the runner's (F5, F14, F15). Pinned by T3's `TestPickRefusedWithFinal` and `TestLastPassingHeadSkipsPicked`, and T4's `TestPickedRecordNeverReady`, `TestFinalVerifyIgnoresMovedOriginRef` and `TestFinalVerifyIgnoresRewrittenSettings`.
- `when.env` ignores the job's own environment (F9). Pinned by T3's `TestEnvConditionIgnoresJobEnv`.
- `Record.Failed` keeps its meaning, and an unselected shard's old failure doesn't stick (F7, F16). Pinned by T3's `TestFailedStaysFlat` and `TestFinalDropsUnselectedShardFailures`.
- A shard's `rerun_failed` is gated as shell (F13). Pinned by T12.
- No message passes 140 characters.

## Tasks

### T1: the shard shape in fugaro.yaml version 2
- Acceptance: a version-2 `test` that is a list of mappings decodes into `Commands.Shards`, and `Commands.Test` is every shard's joined `run` in a subshell, in order. Refused with one line naming the key: a mixed list, a duplicate or bad name, an invalid glob, an empty `when` list, a variable in `config.ReservedEnvPrefixes`/`ReservedEnvNames` or `FUGARO_*`, `PATH`, `HOME`, `LD_*`. `config.Check`'s `./script` check reads each shard's items.
- Files: `internal/config/shards.go` (new), `internal/config/commands.go`, `internal/config/validate.go`, `internal/config/shards_test.go` (new), `schemas/fugaro.schema.json`.
- Interfaces: consumes command-lists T1's version-2 decode and join; produces `config.Shard` (`Name`, `Run`, `When{Changed, Env}`, `Reports`, `RerunFailed`), `Commands.Shards` and `config.ShardEnvReserved(name) bool`.
- Tests: `TestShardDecode`, `TestShardedTestJoinsEveryShard` (a `cd` in one shard leaves the next in the root), `TestShardValidation`, `TestShardScriptCheck`.
- Command: `go test ./internal/config/ -run 'TestShard' -count=1`
- Red step: `TestShardDecode` fails first: a mapping item is refused by command-lists' string-item rule.
- Depends on: none in the graph (command-lists T1 and T3).
- Commit: `config: a version-2 test may be a list of shards (test-shards T1)`
- Reviewer tier: standard.

### T2: the shard shape in the project layer
- Acceptance: a version-2 layer profile's `commands.test` takes T1's shard form with the same rules; a version-1 layer refuses it, naming `version: 2`.
- Files: `internal/config/layer.go`, `internal/config/layer_shards_test.go` (new), `schemas/project-layer.schema.json`.
- Interfaces: consumes T1's decode and validation.
- Tests: `TestLayerProfileShards`, `TestLayerV1RefusesShards`.
- Command: `go test ./internal/config/ -run 'TestLayer.*Shards' -count=1`
- Red step: `TestLayerProfileShards` fails: the layer's per-file rule refuses a mapping.
- Depends on: T1 (it calls T1's validation); command-lists T2 and T3 outside the graph.
- Commit: `config: a layer profile's test may be a list of shards (test-shards T2)`
- Reviewer tier: standard.

### T3: shard selection and running in verify
- Acceptance:
  - With shards in its settings, `verify.Run` selects them as R3 says for every scope, runs each in sequence without stopping on a failure (D3971), and reads each shard's reports fresh since its start.
  - It records `shards`, `picked` and `shard_env`, keeps `Failed` flat, and passes with "no shard selected" when nothing ran.
  - `when.env` reads the settings' variables only.
  - A pick is refused with `Final` or `Rerun`, and for an unknown name (listing the shards).
  - `lastPassingHead` skips picked records. The final verify compares flaky and failed per shard, over the shards that ran.
  - `rerunCommand` and `retryAfterFailure` use a shard's own `rerun_failed` without needing the workflow's.
  - `Options.Settings`, when set, replaces the file's settings.
  - `timeouts.verify` bounds the whole verify.
- Files: `internal/verify/shards.go` (new), `internal/verify/verify.go`, `internal/verify/shards_test.go` (new).
- Interfaces: produces `verify.Shard`, `Settings.Shards`, `Settings.BaseSHA`, `Settings.ShardEnv`, `Options.Pick`, `Options.Settings`, `Record.Shards`, `Record.Picked`, `Record.ShardEnv`. `verify.Shard` is the settings file's own type, so this task needs nothing from T1.
- Tests: `TestSelectFinal`, `TestSelectSinceLastPass`, `TestSelectFailedPerShard`, `TestRetryShardRerunWithoutWorkflowRerun`, `TestPickRefusedWithFinal`, `TestLastPassingHeadSkipsPicked`, `TestEnvConditionIgnoresJobEnv`, `TestFailedStaysFlat`, `TestFinalDropsUnselectedShardFailures`, `TestNoShardSelected`, `TestShardsKeepGoing`, `TestOptionsSettingsOverrideFile`.
- Command: `go test ./internal/verify/ -run 'TestSelect|TestRetryShard|TestPick|TestLastPassingHeadSkipsPicked|TestEnvCondition|TestFailedStaysFlat|TestFinalDrops|TestNoShardSelected|TestShardsKeepGoing|TestOptionsSettings' -count=1`
- Red step: `TestSelectFinal` fails: `Run` runs `Settings.Test` whole.
- Depends on: none.
- Commit: `verify: select and run test shards (test-shards T3)`
- Reviewer tier: opus with independent review: it decides what a ready pull request was tested with.

### T4: the runner hands shards to verify
- Acceptance:
  - Bootstrap writes the workflow's shards, the base SHA (resolved as `securityBase()` resolves its own, never a ref) and the task's `shard_env` into the verify settings.
  - `finalVerify` passes those settings, `test` included, through `Options.Settings` from memory. Its rerun uses a shard's `rerun_failed` when the workflow has none.
  - `latestVerifiedTest` skips a picked record.
  - A sharded run whose change touches no shard's paths ends ready with "no shard selected".
  - Moving `origin/<base>` or rewriting `workflow.json` in the run doesn't change the final verify's selection or command.
- Files: `internal/runner/runner.go`, `internal/runner/outcome.go`, `internal/runner/gate.go`, `internal/runner/shards_test.go` (new).
- Interfaces: consumes T1's `Commands.Shards`, T3's settings, options and record fields, T7's `task.Spec.ShardEnv`.
- Tests: `TestBootstrapWritesShards`, `TestPickedRecordNeverReady`, `TestShardedRunNothingSelectedReady`, `TestShardedRunChangedPathRunsShard`, `TestFinalVerifyIgnoresMovedOriginRef`, `TestFinalVerifyIgnoresRewrittenSettings`.
- Command: `go test ./internal/runner/ -run 'TestBootstrapWritesShards|TestPickedRecordNeverReady|TestShardedRun|TestFinalVerifyIgnores' -count=1 -timeout 40m`
- Red step: `TestFinalVerifyIgnoresRewrittenSettings` fails first: today's final verify runs the rewritten `test`.
- Depends on: T1 (`Commands.Shards`), T3 (its fields and `Options.Settings` behaviour), T7 (`task.Spec.ShardEnv`).
- Commit: `runner: hand a workflow's shards to verify, final inputs from memory (test-shards T4)`
- Reviewer tier: opus with independent review: the outcome rule and an agent-writable input (F14).

### T5: `fugaro verify test --shard`
- Acceptance: `--shard a,b` passes the pick to `verify.Run`; refused with `--final`, `--rerun-failed`, on an unsharded workflow and for an unknown name, each in one line under 140 characters.
- Files: `internal/cli/verify.go`, `internal/cli/verify_shard_test.go` (new), `website/content/cli-reference.md` (regenerated).
- Interfaces: consumes T3's `Options.Pick`.
- Tests: `TestVerifyShardFlag`, `TestVerifyShardRefusals`.
- Command: `go test ./internal/cli/ -run 'TestVerifyShard' -count=1 -timeout 40m`
- Red step: `TestVerifyShardFlag` fails: unknown flag.
- Depends on: T3 (`Options.Pick` and its refusals).
- Commit: `verify: --shard narrows an intermediate verify (test-shards T5)`
- Reviewer tier: standard.

### T6: reporting the shards
- Acceptance: the run's report, the pull request's status section, `runs show` and `diagnose` list each verify's shards with why they ran (`changed`, `env`, `always`, `picked`), the skipped ones and the launch's variables, and say "no shard selected" when none ran; a record with no `shards` renders as today.
- Files: `internal/runner/report.go`, `internal/cli/runs_show.go`, `internal/cli/diagnose.go`, `internal/runner/report_shards_test.go` (new), `internal/cli/runs_show_shards_test.go` (new).
- Interfaces: consumes T3's `Record.Shards`, `Record.ShardEnv`.
- Tests: `TestReportShardLines`, `TestRunsShowShards`, `TestRunsShowNoShardsUnchanged`.
- Command: `go test ./internal/runner/ -run 'TestReportShardLines' -count=1 -timeout 40m && go test ./internal/cli/ -run 'TestRunsShow.*Shards' -count=1 -timeout 40m`
- Red step: `TestReportShardLines` fails: no shard line.
- Depends on: T3 (the record fields it renders, written by T3's `Run`).
- Commit: `report: name the shards each verify ran (test-shards T6)`
- Reviewer tier: standard.

### T7: `fugaro run --env`
- Acceptance:
  - `--env NAME=VALUE` (repeatable) writes `shard_env` into the task.
  - A follow-up keeps the chain's map unless it names its own, and a `--run-id` repeat compares it.
  - Refused, each naming the cause: a malformed pair, a name `config.ShardEnvReserved` reserves, a name a workflow secret uses, and `--env` on a review recipe. `task.Validate` refuses the same.
  - The orchestrator's launcher classifies the field.
  - The help says the values are not secrets.
- Files: `internal/cli/run.go`, `internal/cli/followup.go`, `internal/task/task.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/run_shard_env_test.go` (new), `website/content/cli-reference.md` (regenerated). Six files: the reference rides with the help text it mirrors.
- Interfaces: produces `task.Spec.ShardEnv` (`shard_env`); consumes T1's `config.ShardEnvReserved`.
- Tests: `TestRunEnvWritesTask`, `TestRunEnvRefusals`, `TestRunEnvRefusedOnReview`, `TestFollowupKeepsShardEnv`, `TestTaskShardEnvValidate`, and the existing orchestrator field-classification test.
- Command: `go test ./internal/cli/ -run 'TestRunEnv|TestFollowupKeepsShardEnv|TestOrchestratorLauncher' -count=1 -timeout 40m && go test ./internal/task/ -run TestTaskShardEnv -count=1`
- Red step: `TestRunEnvWritesTask` fails: unknown flag.
- Depends on: T1 (`config.ShardEnvReserved`, D3973's set in one place).
- Commit: `run: --env sets variables for test shards (test-shards T7)`
- Reviewer tier: opus with independent review: a launcher value reaching the job.

### T8: settings show a sharded test
- Acceptance: `settings` shows a sharded `commands.test` (workflow and layer profile) as JSON text; `settings set` on it is refused, naming `fugaro.yaml`; the PR records what the console shows (U1).
- Files: `internal/cli/settings_read.go`, `internal/cli/settings_write.go`, `internal/cli/settings_shards_test.go` (new).
- Interfaces: consumes T1's `Commands.Shards`.
- Tests: `TestSettingsShowsShards`, `TestSettingsSetRefusesShards`.
- Command: `go test ./internal/cli/ -run 'TestSettings.*Shards' -count=1 -timeout 40m`
- Red step: `TestSettingsShowsShards` fails: the value shows the joined string.
- Depends on: T1; command-lists T5 outside the graph.
- Commit: `settings: show a sharded test, never write one (test-shards T8)`
- Reviewer tier: standard.

### T9: the agent's prompt names the shards
- Acceptance: on a sharded workflow, the build rule names the shards and says `--shard` narrows an intermediate verify and that the final verify runs the selection; an unsharded workflow's prompt is unchanged byte for byte.
- Files: `internal/runner/prompts.go`, `internal/runner/prompts_shards_test.go` (new).
- Interfaces: consumes T1's `Commands.Shards`.
- Tests: `TestPromptNamesShards`, `TestPromptUnshardedUnchanged`.
- Command: `go test ./internal/runner/ -run 'TestPrompt.*Shard' -count=1 -timeout 40m`
- Red step: `TestPromptNamesShards` fails.
- Depends on: T1.
- Commit: `prompts: name a workflow's shards to the agent (test-shards T9)`
- Reviewer tier: opus with independent review: an agent's prompt (F12).

### T10: docs and skills
- Acceptance: the `setup` skill turns a CI pipeline's per-path checks into shards; the `working` skill names `--env` and `--shard`; `docs/` and the website show the shard form; Docs tests, plugin tests and `website/` checks pass.
- Files: `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/discovery.md`, `plugin/skills/working/reference/launch.md`, `docs/project-layer.md`, `website/src/**` with its tests. A doc sweep, over five files by design.
- Interfaces: describes T4, T5, T7.
- Tests: `go test ./internal/cli/ -run Docs`, `go test ./plugin/...`, `npm run check` in `website/`.
- Command: `go test ./internal/cli/ -run Docs -count=1 -timeout 40m && go test ./plugin/... -count=1`
- Red step: the plugin test that a skill's flags exist fails until T5 and T7 have merged.
- Depends on: T4, T5, T7 (it documents their behaviour and flags); command-lists T8 outside the graph.
- Commit: `docs: test shards (test-shards T10)`
- Reviewer tier: opus with independent review: plugin skills (F12).

### T11: Check 1130's script
- Acceptance: the script checks a live sharded repository: a docs-only change runs no shard and ends ready; a change under one shard's paths runs that shard plus the always shards; `--env` adds its shard; the report names each.
- Files: `scripts/live-checks/check-1130-test-shards.sh` (new), `scripts/live-checks/check-1130-test-shards_test.sh` (new), `docs/gcp-live-checklist.md`.
- Tests: the script's own `_test.sh`.
- Command: `bash scripts/live-checks/check-1130-test-shards_test.sh`
- Red step: the test fails: no script.
- Depends on: T4, T6, T7 (it asserts their behaviour and text); command-lists T9 outside the graph.
- Commit: `checks: Check 1130, test shards (test-shards T11)`
- Reviewer tier: standard.
- Owner-run: `scripts/live-checks/check-1130-test-shards.sh`, after the release is installed. No agent runs it.

### T12: the executable gate sees a shard's rerun command
- Acceptance: `config publish --executable-changes` reports a change to a layer profile shard's `rerun_failed` as an executable change, under a per-shard key; an unchanged shard reports nothing.
- Files: `internal/cli/config_publish.go`, `internal/config/scope.go`, `internal/cli/config_publish_shards_test.go` (new).
- Interfaces: consumes T1's `config.Shard`.
- Tests: `TestExecutableKeysShardRerun`.
- Command: `go test ./internal/cli/ -run 'TestExecutableKeysShardRerun' -count=1 -timeout 40m`
- Red step: the test fails: the change publishes without the gate.
- Depends on: T1.
- Commit: `config publish: gate a shard's rerun command (test-shards T12)`
- Reviewer tier: opus with independent review: a write guard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T3 |
| 2 | T2, T5, T6, T7, T8, T9, T12 |
| 3 | T4 |
| 4 | T10, T11 |

Critical path: T1 → T7 → T4 → T10.

**Contract-first pass** (`planning.decoupling` is on; rigor is `startup`). No edge was broken.
- T3 is decoupled from T1 already, by its own `verify.Shard` type, so the engine and the config shape start together.
- T4 needs T3's behaviour (`Options.Settings` replacing the file, the selection its tests assert), not only its fields; a contract would add a task without shortening the path.
- T7 needs T1's reserved-name check so that D3973's set lives in one place; a contract holding that function is nearly the function itself.
- T5 and T6 consume T3's fields, but they sit off the critical path, so a contract gains nothing.
- The edges into T10 and T11 carry behaviour they document or assert.

Edges kept:
- T2, T7, T8, T9, T12 → T1: they call T1's validation, `ShardEnvReserved` or read `Commands.Shards`.
- T4 → T1, T3, T7: it wires their behaviour together.
- T5, T6 → T3: `Options.Pick`, `Record.Shards`.
- T10 → T4, T5, T7; T11 → T4, T6, T7: behaviour.

### Shared files

| File | Writer | Level |
| --- | --- | --- |
| `internal/config/{shards,commands,validate}.go`, `shards_test.go`, `schemas/fugaro.schema.json` | T1 | 1 |
| `internal/verify/{shards,verify}.go`, `shards_test.go` | T3 | 1 |
| `internal/config/layer.go`, `layer_shards_test.go`, `schemas/project-layer.schema.json` | T2 | 2 |
| `internal/cli/verify.go`, `verify_shard_test.go` | T5 | 2 |
| `internal/runner/report.go`, `report_shards_test.go`, `internal/cli/{runs_show,diagnose}.go`, `runs_show_shards_test.go` | T6 | 2 |
| `internal/cli/{run,followup,orchestrator_launcher}.go`, `internal/task/task.go`, `run_shard_env_test.go` | T7 | 2 |
| `internal/cli/settings_{read,write}.go`, `settings_shards_test.go` | T8 | 2 |
| `internal/runner/prompts.go`, `prompts_shards_test.go` | T9 | 2 |
| `internal/cli/config_publish.go`, `internal/config/scope.go`, `config_publish_shards_test.go` | T12 | 2 |
| `website/content/cli-reference.md` | T5, T7 | 2 |
| `internal/runner/{runner,outcome,gate}.go`, `shards_test.go` | T4 | 3 |
| `plugin/skills/**`, `docs/project-layer.md`, `website/src/**` | T10 | 4 |
| `scripts/live-checks/check-1130-*`, `docs/gcp-live-checklist.md` | T11 | 4 |

One file has two writers in one level: `website/content/cli-reference.md`, which T5 and T7 each regenerate from the help. The second to merge regenerates it again on top of the first; no hand edit collides.

## Estimate

The installed `fugaro plan graph` (0.38.3) printed no estimate line for this plan, only four levels, the critical path T1 → T7 → T4 → T10 and T1 as the bottleneck. Any estimate is informational and reserves no budget.

## Checks

Checks 1130–1139 are reserved; 1130 is used.

- **Check 1130** (owner-run, after the release is installed and `update` has run on project fugaro, on a repository whose `fugaro.yaml` is version 2 with shards): a docs-only change runs no shard and ends ready; a change under one shard's paths runs that shard and the always shards; `--env` adds its shard; the report names each. The script is T11's.

## After-deploy steps

None: shards are opt-in, and a file without them changes nothing. Version 2's own steps are command-lists'.

## Later, not in this plan

- Shards in parallel in the container.
- A cache entry's `warm` (#5264) tied to a shard.
- The `landing` skill reads `verify[].head_sha` as "tests pass" without a record's scope or pick: an existing gap for its own follow-up.

## Considered and declined

- The issue's `.fugaro/shards` file for the agent's pick: the agent already runs `fugaro verify test` (F4).
- Naming optional shards at launch instead of variables (owner chose variables).
- Version 3 after command-lists, and a separate `commands.shards` key (owner chose version 2).
- Every verify matching the whole PR's change (D3970), stopping at the first failing shard (D3971), writing a sharded test from `settings` (D3972), D3973's first four-family set (amended), a later release for T3–T12 (D3978).
- A launch gate on the runner's release (D3975), `--env` limited to `when.env` names (D3976), a console task (D3979).
- Leaving the final verify's settings in `workflow.json` and its base a ref (D3977).
- Spec §7's image-check work: no image check runs `test` (F6).
- Prefixing failed IDs with the shard (F7).
