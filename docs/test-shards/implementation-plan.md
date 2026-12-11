# Implementation plan: a workflow's test is a list of shards

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- Shards in `fugaro.yaml` version 2, beside command-lists' list form; the shape lands in the release that opens version 2 (D3974).
- `when.changed` and `when.env`; variables from `fugaro run --env`, matched against launcher variables only, reserved names refused (D3973).
- The agent's pick through `fugaro verify test --shard`, never on the final verify.
- Intermediate verifies match the change since the last passing verify (D3970); every selected shard runs (D3971).
- `settings` shows a sharded test and never writes one (D3972).

It runs after command-lists: T1 needs command-lists T1 merged, T2 needs its T2, T8 needs its T5. Those are edges across plans, which the graph can't hold: **launch T1, T2 and T8 only once those have merged.** T1 must ship in the release that ships command-lists T1 (D3974).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`: hermetic tests, `//fugaro:labels` on a new test file in an opted-in package, no secret-shaped literal (an `--env` value in a test is a plain word).
- Targeted tests, named in each task; the Docs filter for a doc change.
- Always: build, `gofmt -l .`, `go vet ./...` before each commit; a schema or doc changes with the code that needs it.
- Ask first: a launch gate on the runner's release (only if U1 finds one is needed); a new dependency (none needed: doublestar is in `go.mod`).
- Never: edit `.github/workflows/`; prefix `Record.Failed` IDs (F7); let `--env` values reach the agent's environment, build or lint (R6).

## Global constraints and review focus

- A sharded workflow's `Test` string runs every shard in order (R1), so a reader that ignores shards never runs less. Pinned by T1's `TestShardedTestJoinsEveryShard`.
- The final verify can't be narrowed: a `--shard` pick is refused with `--final`, and a picked record never makes a run ready (F5, R5). Pinned by T3's `TestPickRefusedWithFinal` and T4's `TestPickedRecordNeverReady`.
- `when.env` ignores the job's own environment (F9). Pinned by T3's `TestEnvConditionIgnoresJobEnv`.
- `Record.Failed` keeps its meaning (F7). Pinned by T3's `TestFailedStaysFlat`.
- No message passes 140 characters.

## Tasks

### T1: the shard shape in fugaro.yaml version 2
- Acceptance: a version-2 `test` that is a list of mappings decodes into `Commands.Shards`, and `Commands.Test` is every shard's `run` joined in order; a mixed list, a duplicate or bad name, an invalid glob, a reserved variable (D3973) or an empty `when` list is refused with one line naming the key; `config.Check`'s `./script` check reads each shard's items.
- Files: `internal/config/shards.go` (new), `internal/config/commands.go`, `internal/config/validate.go`, `internal/config/shards_test.go` (new), `schemas/fugaro.schema.json`.
- Interfaces: consumes command-lists T1's version-2 decode and join; produces `config.Shard` (`Name`, `Run`, `When{Changed, Env}`, `Reports`, `RerunFailed`) and `Commands.Shards`.
- Tests: `TestShardDecode`, `TestShardedTestJoinsEveryShard`, `TestShardValidation`, `TestShardScriptCheck`.
- Command: `go test ./internal/config/ -run 'TestShard' -count=1`
- Red step: `TestShardDecode` fails first: a mapping item is refused by command-lists' string-item rule.
- Depends on: none in this graph (command-lists T1, outside it).
- Commit: `config: a version-2 test may be a list of shards (test-shards T1)`
- Reviewer tier: standard.

### T2: the shard shape in the project layer
- Acceptance: a version-2 layer profile's `commands.test` takes T1's shard form with the same rules; a version-1 layer refuses it, naming `version: 2`.
- Files: `internal/config/layer.go`, `internal/config/layer_shards_test.go` (new), `schemas/project-layer.schema.json`.
- Interfaces: consumes T1's decode and validation.
- Tests: `TestLayerProfileShards`, `TestLayerV1RefusesShards`.
- Command: `go test ./internal/config/ -run 'TestLayer.*Shards' -count=1`
- Red step: `TestLayerProfileShards` fails: the layer's per-file rule refuses a mapping.
- Depends on: T1 (it calls T1's validation); command-lists T2 outside the graph.
- Commit: `config: a layer profile's test may be a list of shards (test-shards T2)`
- Reviewer tier: standard.

### T3: shard selection and running in verify
- Acceptance: with shards in its settings, `verify.Run` selects them as R3 says for each scope, runs each in sequence without stopping on a failure (D3971), reads each shard's reports fresh since its start, records `shards` and `picked`, keeps `Failed` flat, and passes with "no shard selected" when nothing ran. `when.env` reads the settings' variables only. A pick is refused with `Final` or `Rerun` and for an unknown name, listing the shards. `timeouts.verify` bounds the whole verify.
- Files: `internal/verify/shards.go` (new), `internal/verify/verify.go`, `internal/verify/shards_test.go` (new).
- Interfaces: produces `verify.Shard`, `Settings.Shards`, `Settings.BaseRef`, `Settings.ShardEnv`, `Options.Pick`, `Record.Shards`, `Record.Picked`. `verify.Shard` is the settings file's own type, so this task needs nothing from T1.
- Tests: `TestSelectFinal`, `TestSelectSinceLastPass`, `TestSelectFailedPerShard`, `TestPickRefusedWithFinal`, `TestEnvConditionIgnoresJobEnv`, `TestFailedStaysFlat`, `TestNoShardSelected`, `TestShardsKeepGoing`.
- Command: `go test ./internal/verify/ -run 'TestSelect|TestPick|TestEnvCondition|TestFailedStaysFlat|TestNoShardSelected|TestShardsKeepGoing' -count=1`
- Red step: `TestSelectFinal` fails: `Run` runs `Settings.Test` whole.
- Depends on: none.
- Commit: `verify: select and run test shards (test-shards T3)`
- Reviewer tier: standard.

### T4: the runner hands shards to verify
- Acceptance: bootstrap writes the workflow's shards, `origin/` + `diffBase()` and the task's `shard_env` into the verify settings; `latestVerifiedTest` skips a picked record; a sharded run whose change touches no shard's paths ends ready with "no shard selected"; U1 is settled, and a launch gate added only if a runner can predate its launcher.
- Files: `internal/runner/runner.go`, `internal/runner/outcome.go`, `internal/runner/shards_test.go` (new), `internal/cli/run_shard_env.go` (new, only if U1 needs a gate).
- Interfaces: consumes T1's `Commands.Shards`, T3's settings fields, T7's `task.Spec.ShardEnv`.
- Tests: `TestBootstrapWritesShards`, `TestPickedRecordNeverReady`, `TestShardedRunNothingSelectedReady`, `TestShardedRunChangedPathRunsShard`.
- Command: `go test ./internal/runner/ -run 'TestBootstrapWritesShards|TestPickedRecordNeverReady|TestShardedRun' -count=1 -timeout 20m`
- Red step: `TestBootstrapWritesShards` fails: the settings carry no shards.
- Depends on: T1 (`Commands.Shards`), T3 (the settings and record fields, in `verify.go`, which T3 edits), T7 (`task.Spec.ShardEnv`, in `task.go`, which T7 edits).
- Commit: `runner: hand a workflow's shards to verify (test-shards T4)`
- Reviewer tier: standard.

### T5: `fugaro verify test --shard`
- Acceptance: `--shard a,b` passes the pick to `verify.Run`; refused with `--final`, `--rerun-failed`, on an unsharded workflow and for an unknown name, each in one line under 140 characters.
- Files: `internal/cli/verify.go`, `internal/cli/verify_shard_test.go` (new), `website/content/cli-reference.md` (regenerated).
- Interfaces: consumes T3's `Options.Pick`.
- Tests: `TestVerifyShardFlag`, `TestVerifyShardRefusals`.
- Command: `go test ./internal/cli/ -run 'TestVerifyShard' -count=1`
- Red step: `TestVerifyShardFlag` fails: unknown flag.
- Depends on: T3 (`Options.Pick`, in `verify.go`).
- Commit: `verify: --shard narrows an intermediate verify (test-shards T5)`
- Reviewer tier: standard.

### T6: reporting the shards
- Acceptance: the run's report, the pull request's status section, `runs show` and `diagnose` list each verify's shards with why they ran (`changed`, `env`, `always`, `picked`) and which were skipped, and say "no shard selected" when none ran; a record with no `shards` renders as today.
- Files: `internal/runner/report.go`, `internal/cli/runs_show.go`, `internal/cli/diagnose.go`, `internal/runner/report_shards_test.go` (new), `internal/cli/runs_show_shards_test.go` (new).
- Interfaces: consumes T3's `Record.Shards`.
- Tests: `TestReportShardLines`, `TestRunsShowShards`, `TestRunsShowNoShardsUnchanged`.
- Command: `go test ./internal/runner/ -run 'TestReportShardLines' -count=1 && go test ./internal/cli/ -run 'TestRunsShow.*Shards' -count=1`
- Red step: `TestReportShardLines` fails: no shard line.
- Depends on: T3 (`Record.Shards`, in `verify.go`).
- Commit: `report: name the shards each verify ran (test-shards T6)`
- Reviewer tier: standard.

### T7: `fugaro run --env`
- Acceptance: `--env NAME=VALUE` (repeatable) writes `shard_env` into the task; a follow-up keeps the chain's map unless it names its own; a malformed pair, a reserved name (D3973) or a name a workflow secret uses is refused, naming it; the help says the values are not secrets.
- Files: `internal/cli/run.go`, `internal/cli/followup.go`, `internal/task/task.go`, `internal/cli/run_shard_env_test.go` (new), `website/content/cli-reference.md` (regenerated).
- Interfaces: produces `task.Spec.ShardEnv` (`shard_env`).
- Tests: `TestRunEnvWritesTask`, `TestRunEnvRefusals`, `TestFollowupKeepsShardEnv`, `TestTaskShardEnvRoundTrip`.
- Command: `go test ./internal/cli/ -run 'TestRunEnv|TestFollowupKeepsShardEnv' -count=1 && go test ./internal/task/ -run TestTaskShardEnv -count=1`
- Red step: `TestRunEnvWritesTask` fails: unknown flag.
- Depends on: none.
- Commit: `run: --env sets variables for test shards (test-shards T7)`
- Reviewer tier: opus with independent review: a launcher value reaching the job.

### T8: settings show a sharded test
- Acceptance: `settings` shows a sharded `commands.test` (workflow and layer profile) as JSON text; `settings set` on it is refused, naming `fugaro.yaml`; U2 is settled and recorded in the PR.
- Files: `internal/cli/settings_read.go`, `internal/cli/settings_write.go`, `internal/cli/settings_shards_test.go` (new).
- Interfaces: consumes T1's `Commands.Shards`.
- Tests: `TestSettingsShowsShards`, `TestSettingsSetRefusesShards`.
- Command: `go test ./internal/cli/ -run 'TestSettings.*Shards' -count=1`
- Red step: `TestSettingsShowsShards` fails: the value shows the joined string.
- Depends on: T1; command-lists T5 outside the graph.
- Commit: `settings: show a sharded test, never write one (test-shards T8)`
- Reviewer tier: standard.

### T9: the agent's prompt names the shards
- Acceptance: on a sharded workflow, the build rule names the shards and says `--shard` narrows an intermediate verify and that the final verify runs the selection; an unsharded workflow's prompt is unchanged byte for byte.
- Files: `internal/runner/prompts.go`, `internal/runner/prompts_shards_test.go` (new).
- Interfaces: consumes T1's `Commands.Shards`.
- Tests: `TestPromptNamesShards`, `TestPromptUnshardedUnchanged`.
- Command: `go test ./internal/runner/ -run 'TestPrompt.*Shard' -count=1`
- Red step: `TestPromptNamesShards` fails.
- Depends on: T1.
- Commit: `prompts: name a workflow's shards to the agent (test-shards T9)`
- Reviewer tier: opus with independent review: an agent's prompt (F12).

### T10: docs and skills
- Acceptance: the `setup` skill turns a CI pipeline's per-path checks into shards; the `working` skill names `--env` and `--shard`; `docs/` and the website show the shard form; Docs tests and `website/` checks pass.
- Files: `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/discovery.md`, `plugin/skills/working/reference/launch.md`, `docs/project-layer.md`, `website/src/**` with its tests. A doc sweep, over five files by design.
- Interfaces: describes T4, T5, T7.
- Tests: `go test ./internal/cli/ -run Docs`, `go test ./plugin/...`, `npm run check` in `website/`.
- Command: `go test ./internal/cli/ -run Docs -count=1 -timeout 40m && go test ./plugin/... -count=1`
- Red step: a plugin test that the skill's `--shard` and `--env` exist fails until T5 and T7 have merged.
- Depends on: T4, T5, T7 (it documents their behaviour and flags).
- Commit: `docs: test shards (test-shards T10)`
- Reviewer tier: opus with independent review: plugin skills (F12).

### T11: Check 1130's script
- Acceptance: the script checks a live sharded repository: a docs-only change runs no shard and ends ready; a change under one shard's paths runs that shard plus the always shards; `--env` adds its shard.
- Files: `scripts/live-checks/check-1130-test-shards.sh` (new), `scripts/live-checks/check-1130-test-shards_test.sh` (new), `docs/gcp-live-checklist.md`.
- Tests: the script's own `_test.sh`.
- Command: `bash scripts/live-checks/check-1130-test-shards_test.sh`
- Red step: the test fails: no script.
- Depends on: T4, T5, T6 (it asserts their behaviour and text).
- Commit: `checks: Check 1130, test shards (test-shards T11)`
- Reviewer tier: standard.
- Owner-run: `scripts/live-checks/check-1130-test-shards.sh`, after the release is installed. No agent runs it.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T3, T7 |
| 2 | T2, T4, T5, T6, T8, T9 |
| 3 | T10, T11 |

Critical path: T1 (or T3, T7) → T4 → T10.

**Contract-first pass** (`planning.decoupling` is on; rigor is `startup`). No edge was broken.
- The edges into T3 carry its fields on `verify.Settings`, `Options` and `Record`, which live in `verify.go`, the file T3 rewrites. A contract would have to own `verify.go`, and T3 couldn't then write it.
- T4 → T7 carries `task.Spec.ShardEnv`, in `task.go`, which T7 edits: the same reason.
- T3 was decoupled from T1 already by its own `verify.Shard` type, so the engine and the config shape start together.
- The edges into T10 and T11 carry behaviour they document or assert.

Edges kept:
- T2, T8, T9 → T1: they read `Commands.Shards`.
- T4 → T1, T3, T7: it wires their fields together.
- T5, T6 → T3: `Options.Pick`, `Record.Shards`.
- T10 → T4, T5, T7; T11 → T4, T5, T6: behaviour.

### Shared files

| File | Writer | Level |
| --- | --- | --- |
| `internal/config/{shards,commands,validate}.go`, `shards_test.go`, `schemas/fugaro.schema.json` | T1 | 1 |
| `internal/verify/{shards,verify}.go`, `shards_test.go` | T3 | 1 |
| `internal/cli/{run,followup}.go`, `internal/task/task.go`, `run_shard_env_test.go`, `website/content/cli-reference.md` | T7 | 1 |
| `internal/config/layer.go`, `layer_shards_test.go`, `schemas/project-layer.schema.json` | T2 | 2 |
| `internal/runner/{runner,outcome}.go`, `shards_test.go`, `internal/cli/run_shard_env.go` | T4 | 2 |
| `internal/cli/verify.go`, `verify_shard_test.go`, `website/content/cli-reference.md` | T5 | 2 |
| `internal/runner/report.go`, `report_shards_test.go`, `internal/cli/{runs_show,diagnose}.go`, `runs_show_shards_test.go` | T6 | 2 |
| `internal/cli/settings_{read,write}.go`, `settings_shards_test.go` | T8 | 2 |
| `internal/runner/prompts.go`, `prompts_shards_test.go` | T9 | 2 |
| `plugin/skills/**`, `docs/project-layer.md`, `website/src/**` | T10 | 3 |
| `scripts/live-checks/check-1130-*`, `docs/gcp-live-checklist.md` | T11 | 3 |

No level holds two writers of one file: `website/content/cli-reference.md` is written by T7 (level 1) and T5 (level 2).

## Estimate

The installed `fugaro plan graph` (0.38.3) printed no estimate line for this plan, only three levels, the critical path T1 → T4 → T10 and T1 as the bottleneck. Any estimate is informational and reserves no budget.

## Checks

Checks 1130–1139 are reserved; 1130 is used.

- **Check 1130** (owner-run, after the release is installed and `update` has run on project fugaro, on a repository whose `fugaro.yaml` is version 2 with shards): a docs-only change runs no shard and ends ready; a change under one shard's paths runs that shard and the always shards; `--env` adds its shard; the report names each. The script is T11's.

## After-deploy steps

None: shards are opt-in, and a file without them changes nothing. Version 2's own steps are command-lists'.

## Later, not in this plan

- Shards in parallel in the container.
- A cache entry's `warm` (#5264) tied to a shard.

## Considered and declined

- The issue's `.fugaro/shards` file for the agent's pick: the agent already runs `fugaro verify test` (F4).
- Naming optional shards at launch instead of variables (owner chose variables).
- Version 3 after command-lists, and a separate `commands.shards` key (owner chose version 2).
- Every verify matching the whole PR's change (D3970), stopping at the first failing shard (D3971), writing a sharded test from `settings` (D3972), any `--env` name (D3973), one release for both plans (D3974).
- Spec §7's image-check work: no image check runs `test` (F6).
- Prefixing failed IDs with the shard (F7).
