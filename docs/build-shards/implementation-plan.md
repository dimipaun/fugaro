# Implementation plan: a workflow's build is optional, or a list of shards

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-15):
- Both of the issue's options: an optional build (slice A) and build shards (slice B).
- Build stays outside readiness; the final verify runs test only (D4310).
- With no build, `fugaro verify build` refuses, as an empty lint does (D4312).
- A build shard's `when.env` selects, and launch values never reach a build command (D4316).
- The pull request's status section gains a build line (D4317, not the recommendation).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`: hermetic tests, no secret-shaped literal, and `//fugaro:labels` on a new test file in an opted-in package (`internal/cli` is the only one: every `internal/cli` test here extends an existing file).
- Targeted tests, named in each task; `-timeout 40m` on `internal/cli` and `internal/runner`; the Docs filter for a doc change.
- Always: build, `gofmt -l .`, `go vet ./...` before each commit; a schema or doc changes with the code that needs it; no message over 140 characters.
- Ask first: a new dependency (none needed).
- Never: edit `.github/workflows/`; hand `--env` values to a build command (D4316); let a build record count toward readiness (D4310); run an empty build as `sh -c ""` (F2).

## Global constraints and review focus

- The guard lands before the requirement goes (R1): T6 waits on T1, T2 and T3, so no binary on `main` admits a file with no build while `verify build` would pass it. Pinned by T1's `TestVerifyBuildRefusesEmpty` and T2's `TestSmokeSkipsAbsentBuild`.
- A sharded build's `Build` string runs every build shard, so a reader that sees only `Build` never builds less (R3, R6). Pinned by T7's `TestBuildShardsJoinEveryShard`.
- Readiness is unchanged (D4310). Pinned by T9's `TestBuildRecordNeverReady`.
- Build shard commands get no selection variables and no launch values (D4316, F7). Pinned by T8's `TestBuildShardEnvNotHanded`.
- Agent-written record text in the new status line goes through `inlineText` (R8). Pinned by T5's `TestStatusBuildLineHostileText`.

## Tasks

### T1: verify refuses an empty build
- Acceptance: `verify.Run` with `Kind: build` and a blank `Settings.Build` and no build shards returns the error "this repository does not configure commands.build", writes no record and runs no command.
- Files: `internal/verify/verify.go`, `internal/verify/build_test.go` (new).
- Interfaces: none new.
- Tests: `TestVerifyBuildRefusesEmpty`, `TestVerifyBuildRunsWhenSet`.
- Command: `go test ./internal/verify/ -run 'TestVerifyBuild' -count=1`
- Red step: `TestVerifyBuildRefusesEmpty` fails first: today the empty build records a pass.
- Depends on: none.
- Commit: `verify: refuse a build that is not configured`
- Reviewer tier: standard.

### T2: the local smoke skips an absent build
- Acceptance: with a workflow whose build is blank, the selftest check list skips `verify-build` and records one line, "verify-build: skipped, no commands.build". A set build runs as today.
- Files: `internal/image/selftest.go`, `internal/image/selftest_test.go`.
- Interfaces: reads the spec's `Build` (`localSelftestSpec` already fills it).
- Tests: `TestSmokeSkipsAbsentBuild`, the existing `verifyBuild` cases.
- Command: `go test ./internal/image/ -run 'TestSmoke|TestSelftest' -count=1`
- Red step: `TestSmokeSkipsAbsentBuild` fails: today the check runs and reports a pass.
- Depends on: none.
- Commit: `image: the smoke skips verify-build when no build is configured`
- Reviewer tier: standard.

### T3: the prompt knows when there is no build
- Acceptance: `PromptData.BuildConfigured` is set from the workflow at bootstrap. With it false, the build rule names only `fugaro verify test` and says the workflow has no build. With it true, the prompt is byte-for-byte today's.
- Files: `internal/runner/prompts.go`, `internal/runner/runner.go`, `internal/runner/prompts_build_test.go` (new).
- Interfaces: produces `PromptData.BuildConfigured`, mirroring `LintConfigured`.
- Tests: `TestPromptNoBuild`, `TestPromptBuildUnchanged`; the existing `prompts_shards_test.go` and golden tests stay green.
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestPrompt' -count=1`
- Red step: `TestPromptNoBuild` fails: the rule always names `fugaro verify build`.
- Depends on: none.
- Commit: `runner: the prompt's build rule follows whether the workflow has a build`
- Reviewer tier: opus (an agent's prompt, F15).

### T4: schemas: build optional, and build shards
- Acceptance: in `schemas/fugaro.schema.json`, a workflow without `build` validates; `commandsV1.build` may be empty; `commandsV2.build` is `oneOf [commandListOptional, buildShardList]`, where a build shard is the test shard without `reports` and `rerun_failed`; the description no longer says build needs a line. `schemas/project-layer.schema.json` follows for a profile.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go`.
- Interfaces: produces `$defs.buildShardList` and `$defs.buildShard`.
- Tests: `TestFugaroSchemaOptionalBuild`, `TestFugaroSchemaBuildShards` (a build shard with `reports` is invalid), `TestLayerSchemaBuildShards`.
- Command: `go test ./schemas/ -run 'Schema' -count=1`
- Red step: `TestFugaroSchemaOptionalBuild` fails on the required list.
- Depends on: none.
- Commit: `schemas: build is optional and takes shards`
- Reviewer tier: standard.

### T5: the status section's build line
- Acceptance: `verifyPart` adds after the test text the newest build record: "build passed|failed on `<sha>`", with "; shards: …" from `ShardSummary`, every piece through `inlineText`. No build record adds nothing. `runs show` and the report print a build record's shards (they already do; tests pin it).
- Files: `internal/runner/prflow.go`, `internal/runner/report_build_shards_test.go` (new), `internal/cli/runs_show_shards_test.go`.
- Interfaces: consumes `Record.Shards` on a `Kind: build` record (exists).
- Tests: `TestStatusBuildLine`, `TestStatusNoBuildLine`, `TestStatusBuildLineHostileText`, `TestReportBuildShards`, `TestRunsShowBuildShards`.
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestStatusBuild|TestStatusNoBuild|TestReportBuildShards' -count=1 && go test -timeout 40m ./internal/cli/ -run 'TestRunsShowBuildShards' -count=1`
- Red step: `TestStatusBuildLine` fails: `verifyPart` skips any record that isn't a test.
- Depends on: none.
- Commit: `runner: the pull request's status section names the newest build`
- Reviewer tier: standard.

### T6: config: build is optional
- Acceptance: `config.Validate` no longer requires `commands.build`; `build: []` at version 2 clears a profile's build (A2). `fugaro validate` prints one note line for a workflow without a build: "<workflow>: no build; verify runs test only". `TestV2EmptyBuildRefused` becomes `TestV2EmptyBuildAccepted`; the two `resolve_test.go` rows expecting "is required (set neither …)" change to accept.
- Files: `internal/config/validate.go`, `internal/config/commands_test.go`, `internal/config/resolve_test.go`, `internal/cli/validate.go`, `internal/cli/validate_test.go`.
- Interfaces: none new.
- Tests: `TestV2EmptyBuildAccepted`, the resolve rows, `TestValidateNoBuildNote`.
- Command: `go test ./internal/config/ -run 'TestV2EmptyBuild|TestResolve' -count=1 && go test -timeout 40m ./internal/cli/ -run 'TestValidateNoBuildNote' -count=1`
- Red step: `TestV2EmptyBuildAccepted` fails on "is required".
- Depends on: T1, T2, T3 (R1: the guards land first; an order, not an interface).
- Commit: `config: commands.build is optional`
- Reviewer tier: standard.

### T7: config: build shards
- Acceptance: a version-2 `build` that is a list of mappings decodes into `Commands.BuildShards`, and `Commands.Build` is `joinShards` of them. A mixed list is refused naming `commands.build`. `validateShards` runs for `commands.build` in workflows and layer profiles; `reports` or `rerun_failed` on a build shard is refused with one line. Names are unique within the build list; a build and a test shard may share a name. `config.Check` reads each build shard's items.
- Files: `internal/config/shards.go`, `internal/config/commands.go`, `internal/config/config.go`, `internal/config/validate.go`, `internal/config/layer.go`, `internal/config/build_shards_test.go` (new).
- Interfaces: produces `Commands.BuildShards []Shard` (yaml `-`, json `BuildShards,omitempty`).
- Tests: `TestBuildShardDecode`, `TestBuildShardsJoinEveryShard`, `TestBuildShardValidation`, `TestBuildShardScriptCheck`, `TestLayerProfileBuildShards`.
- Command: `go test ./internal/config/ -run 'TestBuildShard|TestLayerProfileBuildShards' -count=1`
- Red step: `TestBuildShardDecode` fails: a mapping in `build` is refused by the line rule.
- Depends on: T6 (both write `internal/config/validate.go`).
- Commit: `config: commands.build takes shards`
- Reviewer tier: standard.

### T8: verify: build shard selection
- Acceptance: `verify.Settings.BuildShards` (json `build_shards,omitempty`). A build verify with build shards selects with `selectPlans`' rules against `BaseSHA` every time (R4); `--shard` narrows it (`validatePick` accepts build, checking names against `BuildShards`, and still refuses `--final` and `--rerun-failed`); no base or an unreadable change runs every shard; `when.env` matches `ShardEnv`. Each shard runs under `withoutSelection`, gets no launch values and reads no reports. The record is `Kind: build` with `Shards`; nothing selected records a pass with "no build shard selected". `--shard` help says "test or build".
- Files: `internal/verify/shards.go`, `internal/verify/verify.go`, `internal/verify/build_shards_test.go` (new), `internal/cli/verify.go`, `website/content/cli-reference.md`.
- Interfaces: produces `Settings.BuildShards`.
- Tests: `TestBuildShardsSelectByChange`, `TestBuildShardsAlwaysWholeChange`, `TestBuildShardPick`, `TestBuildShardNoBaseRunsAll`, `TestBuildShardEnvSelects`, `TestBuildShardEnvNotHanded`, `TestBuildShardsNoneSelected`.
- Command: `go test ./internal/verify/ -run 'TestBuildShard' -count=1 && go test -timeout 40m ./internal/cli/ -run 'TestVerifyShard|Docs' -count=1`
- Red step: `TestBuildShardPick` fails on "--shard only applies to test".
- Depends on: T1 (both write `internal/verify/verify.go`).
- Commit: `verify: build shards, selected by the pull request's change`
- Reviewer tier: standard.

### T9: the runner hands build shards to verify
- Acceptance: bootstrap sets `verify.Settings.BuildShards` from `wf.Commands.BuildShards` through `verifyShards`. The prompt's build rule names the build shards and `fugaro verify build --shard`, as `shardRule` does for test. A build record never counts toward readiness.
- Files: `internal/runner/runner.go`, `internal/runner/prompts.go`, `internal/runner/build_shards_test.go` (new).
- Interfaces: consumes `Commands.BuildShards` (T7) and `Settings.BuildShards` (T8).
- Tests: `TestBootstrapHandsBuildShards`, `TestPromptBuildShards`, `TestBuildRecordNeverReady`.
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestBootstrapHandsBuildShards|TestPromptBuildShards|TestBuildRecordNeverReady' -count=1`
- Red step: `TestBootstrapHandsBuildShards` fails: the settings carry no build shards.
- Depends on: T3 (same files), T7 and T8 (their fields; kept, see below).
- Commit: `runner: hand build shards to verify and name them in the prompt`
- Reviewer tier: opus (an agent's prompt, F15).

### T10: settings show a sharded build and never write one
- Acceptance: `settingsCommandValue` returns the shard JSON for a sharded `build`; `runSettingsSet` refuses a write over one with the test refusal's line, naming `commands.build`.
- Files: `internal/cli/settings_read.go`, `internal/cli/settings_set.go`, `internal/cli/settings_shards_test.go`.
- Interfaces: consumes `Commands.BuildShards` (T7).
- Tests: `TestSettingsShowsBuildShards`, `TestSettingsRefusesBuildShardWrite`.
- Command: `go test -timeout 40m ./internal/cli/ -run 'TestSettings.*BuildShard' -count=1`
- Red step: `TestSettingsRefusesBuildShardWrite` fails: the write flattens the shards.
- Depends on: T7 (the field; kept, see below).
- Commit: `settings: show a sharded build, never write one`
- Reviewer tier: standard.

### T11: the skills
- Acceptance: `plugin/skills/setup` turns a CI pipeline's per-path builds into build shards and leaves `build` out when CI has none; `working/reference/launch.md` says build shards narrow `fugaro verify build`, never the final verify. A build-shard example in the setup skill validates.
- Files: `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/discovery.md`, `plugin/skills/working/reference/launch.md`, `plugin/setup_skill_test.go`.
- Interfaces: none.
- Tests: `TestSetupSkillBuildShardExampleValidates`, the plugin flag tests.
- Command: `go test ./plugin/ -count=1`
- Red step: `TestSetupSkillBuildShardExampleValidates` fails until the example is written.
- Depends on: T6, T7 (the example must validate), T8 (`--shard` on build).
- Commit: `plugin: the setup skill writes build shards or leaves build out`
- Reviewer tier: opus (plugin skills, F15).

### T12: docs
- Acceptance: `README.md` and `docs/design/v1.md` say build is optional and may be shards, and that build stays outside readiness; `docs/project-layer.md` says a profile may set build shards; `docs/cache-shards/reconciliation.md` R9 gains "A cache entry's `shards` names test shards" (R7).
- Files: `README.md`, `docs/design/v1.md`, `docs/project-layer.md`, `docs/cache-shards/reconciliation.md`.
- Interfaces: none.
- Tests: the Docs filter.
- Command: `go test -timeout 40m ./internal/cli/ -run Docs -count=1`
- Red step: none (documentation); the Docs tests stay green.
- Depends on: T6, T8 (the behaviour it describes).
- Commit: `docs: build is optional and may be shards`
- Reviewer tier: standard.

### T13: Check 1280, a sharded build live
- Acceptance: `scripts/live-checks/check-1280-build-shards.sh` launches a run on a scratch repository whose `fugaro.yaml` has two build shards and no matching change for one, and asserts the agent's build record ran one shard and skipped the other, and the status section's build line names them; a second workflow with no build asserts `verify build` refuses and the run still ends. `docs/gcp-live-checklist.md` gains Check 1280.
- Files: `scripts/live-checks/check-1280-build-shards.sh` (new), `scripts/live-checks/check-1280-build-shards_test.sh` (new), `docs/gcp-live-checklist.md`.
- Interfaces: none.
- Tests: the script's own `_test.sh` (hermetic, faked CLI).
- Command: `bash scripts/live-checks/check-1280-build-shards_test.sh`
- Red step: the `_test.sh` fails until the script exists.
- Depends on: T5, T6, T9 (the behaviour it asserts live).
- Commit: `checks: Check 1280, build shards live`
- Reviewer tier: standard.
- Owner-run: `scripts/live-checks/check-1280-build-shards.sh` from the owner's terminal after the release; no agent runs it.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T3, T4, T5 |
| 2 | T6, T8 |
| 3 | T7, T12 |
| 4 | T9, T10, T11 |
| 5 | T13 |

Critical path: T1 → T6 → T7 → T9 → T13, as the graph read reports it (T2 or T3 in T1's place is as long). T6 waits on the three guards (R1), and T7 on T6's file.

**Contract-first pass** (`planning.decoupling` is on; rigor is `pro`). No edge was broken.
- T9 → T7 and T9 → T8, T10 → T7 carry only fields. A contract holding `Commands.BuildShards` and `Settings.BuildShards` would need a file of its own, but `Settings` lives in `internal/verify/verify.go`, which T1 and T8 write; and T10 is a leaf off the critical path, so a contract gains nothing for it.
- T6 → T1, T2, T3 is a landing order (R1), not an interface.
- T7 → T6 and T8 → T1 share a file.
- The edges into T11, T12 and T13 carry behaviour they document or assert.

### Shared files

| File | Writer | Level |
| --- | --- | --- |
| `internal/verify/verify.go`, `build_test.go` | T1 | 1 |
| `internal/image/selftest{,_test}.go` | T2 | 1 |
| `internal/runner/prompts.go`, `runner.go`, `prompts_build_test.go` | T3 | 1 |
| `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go` | T4 | 1 |
| `internal/runner/prflow.go`, `report_build_shards_test.go`, `internal/cli/runs_show_shards_test.go` | T5 | 1 |
| `internal/config/validate.go`, `commands_test.go`, `resolve_test.go`, `internal/cli/validate{,_test}.go` | T6 | 2 |
| `internal/verify/{shards,verify}.go`, `build_shards_test.go`, `internal/cli/verify.go`, `website/content/cli-reference.md` | T8 | 2 |
| `internal/config/{shards,commands,config,validate,layer}.go`, `build_shards_test.go` | T7 | 3 |
| `README.md`, `docs/design/v1.md`, `docs/project-layer.md`, `docs/cache-shards/reconciliation.md` | T12 | 3 |
| `internal/runner/{runner,prompts}.go`, `build_shards_test.go` | T9 | 4 |
| `internal/cli/settings_{read,set}.go`, `settings_shards_test.go` | T10 | 4 |
| `plugin/skills/{setup,working}/**`, `plugin/setup_skill_test.go` | T11 | 4 |
| `scripts/live-checks/check-1280-*`, `docs/gcp-live-checklist.md` | T13 | 5 |

No level holds two writers of one file.

## Checks

Block 1280–1289; 1280 used. Check 1280 is owner-run (T13).

## After deploy

No operator step: `fugaro update` is the whole upgrade and nothing here changes an installation. The release notes say a repository that drops `build` or shards it needs every teammate's CLI at that release (R6), and record F16 (`lint` missing from the result schema's `kind` enum) as a follow-up.

## Considered and declined

- A final build verify that gates ready (D4310).
- A "no build" record and field (D4312).
- Launch values in build commands (D4316).
- A `since` scope for build verifies: build records aren't chained, and the whole change is what CI would build (R4).
