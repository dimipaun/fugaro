# Implementation plan: a workflow's build is optional, or a list of shards

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

## Order across plans

The graph holds this plan's edges only. **Launch T3 and T9 only after cache-shards T5 has merged**: it writes `internal/runner/{verifyserve,gate,runner}.go`, and T9's edit to `runGate` must keep its `TestEveryRunnerVerifyCallsTheHook` green. T8's `TestBuildShardsSkipHook` holds without it (F21).

Other plans write the same files, as merge conflicts rather than edges: cache-shards T6 (`schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `docs/design/v1.md`, `docs/project-layer.md`: T4, T12) and T8 (`docs/gcp-live-checklist.md`: T13); cross-repo-context (`internal/runner/{prompts,runner,prflow}.go`, `internal/cli/run.go`: T3, T5, T9, T14). Launch T4 and T12 after cache-shards T6 merges; for the rest, the later task merges `main` in first.

The answers it builds on (owner, 2026-12-15):
- Both of the issue's options: an optional build (slice A) and build shards (slice B).
- Build stays outside readiness; the final verify runs test only (D4330).
- With no build, `fugaro verify build` refuses, as an empty lint does (D4332).
- A build shard's `when.env` selects, and launch values never reach a build command (D4336).
- The pull request's status section gains a build line (D4337, not the recommendation).
- A project-layer profile may write build shards too (D4333, not the recommendation).
- The status build line marks a build on another commit (D4334); the gate's test step runs every test shard (D4335, T15); `lint` joins the result schema's `kind` enum (D4338, T14).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`: hermetic tests, no secret-shaped literal, and `//fugaro:labels` on a new test file in an opted-in package (`internal/cli` is the only one: every `internal/cli` test here extends an existing file).
- Targeted tests, named in each task; `-timeout 40m` on `internal/cli` and `internal/runner`; the Docs filter for a doc change.
- Always: build, `gofmt -l .`, `go vet ./...` before each commit; a schema or doc changes with the code that needs it; no message over 140 characters.
- Ask first: a new dependency (none needed).
- Never: edit `.github/workflows/`; hand `--env` values to a build command (D4336); let a build record count toward readiness (D4330); run an empty build as `sh -c ""` (F2).

## Global constraints and review focus

- The guard lands before the requirement goes (R1): T4 and T6 wait on T1, T2 and T3, so no binary on `main` admits a file with no build while `verify build` would pass it. Pinned by T1's `TestVerifyBuildRefusesEmpty` and T2's `TestLocalSpecSkipsVerifyWithoutBuild`.
- The check gate builds every build shard (F17) and tests every test shard (F23). Pinned by T9's `TestGateBuildRunsEveryShard` and T15's `TestGateTestRunsEveryShard`.
- A sharded build's `Build` string runs every build shard, so a reader that sees only `Build` never builds less (R3, R6). Pinned by T7's `TestBuildShardsJoinEveryShard`.
- Readiness is unchanged (D4330). Pinned by T9's `TestBuildRecordNeverReady`.
- Build shard commands get no selection variables and no launch values (D4336, F7). Pinned by T8's `TestBuildShardEnvNotHanded`.
- The status build line comes from the records the runner holds, never the record files (R8). Pinned by T5's `TestStatusBuildLineIgnoresPlantedRecord` and `TestStatusBuildLineHostileText`.
- A build record's `ShardEnv`, `Scope`, `BaseSHA` and `Selection` stay absent (F18, F22). Pinned by T8's `TestBuildShardEnvNotHanded` and `TestBuildShardRecordFields`.
- A build verify never restores a lazy cache entry (F21). Pinned by T8's `TestBuildShardsSkipHook`.

## Tasks

### T1: verify refuses an empty build
- Acceptance: `verify.Run` with `Kind: build` and a blank `Settings.Build` and no build shards returns the error "this repository does not configure commands.build", writes no record and runs no command. The socket's `verify.Validate` refuses the same request before the runner serves it.
- Files: `internal/verify/verify.go`, `internal/verify/remote.go`, `internal/verify/build_test.go` (new).
- Interfaces: none new.
- Tests: `TestVerifyBuildRefusesEmpty`, `TestValidateRefusesEmptyBuild`, `TestVerifyBuildRunsWhenSet`.
- Command: `go test ./internal/verify/ -run 'TestVerifyBuild|TestValidateRefusesEmptyBuild' -count=1`
- Red step: `TestVerifyBuildRefusesEmpty` fails first: today the empty build records a pass.
- Depends on: none.
- Commit: `verify: refuse a build that is not configured`
- Reviewer tier: standard.

### T2: the local smoke skips an absent build
- Acceptance: on the host, `localSelftestSpec` sets `SkipVerify` when the workflow's build is blank, and `image build --local` prints one line, "verify-build: skipped, no commands.build". An older in-image selftest honours `SkipVerify` already (F19). A set build runs as today.
- Files: `internal/image/local.go`, `internal/image/local_test.go`.
- Interfaces: none new; `SelftestSpec.SkipVerify` exists.
- Tests: `TestLocalSpecSkipsVerifyWithoutBuild`, `TestLocalSpecKeepsVerifyWithBuild`.
- Command: `go test ./internal/image/ -run 'TestLocalSpec' -count=1`
- Red step: `TestLocalSpecSkipsVerifyWithoutBuild` fails: the spec carries `Build: ""` and no skip.
- Depends on: none.
- Commit: `image: the smoke skips verify-build when no build is configured`
- Reviewer tier: standard.

### T3: the prompt knows when there is no build
- Acceptance: `PromptData.BuildConfigured` is set in `systemPromptData`, as `LintConfigured` is. With it false, the build rule names only `fugaro verify test` (and `fugaro verify lint` when lint is configured) and says the workflow has no build. With it true, the prompt is byte-for-byte today's.
- Files: `internal/runner/prompts.go`, `internal/runner/runner.go`, `internal/runner/prompts_build_test.go` (new).
- Interfaces: produces `PromptData.BuildConfigured`, mirroring `LintConfigured`.
- Tests: `TestPromptNoBuild`, `TestPromptNoBuildWithLint`, `TestPromptBuildUnchanged`; the existing `prompts_shards_test.go` and golden tests stay green.
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestPrompt' -count=1`
- Red step: `TestPromptNoBuild` fails: the rule always names `fugaro verify build`.
- Depends on: none.
- Commit: `runner: the prompt's build rule follows whether the workflow has a build`
- Reviewer tier: opus (an agent's prompt, F15).

### T4: schemas: build optional, and build shards
- Acceptance: in `schemas/fugaro.schema.json`, a workflow without `build` validates; `commandsV1.build` may be empty; `commandsV2.build` is `oneOf [commandListOptional, buildShardList]`, where a build shard is the test shard without `reports` and `rerun_failed`; the description no longer says build needs a line. `schemas/project-layer.schema.json` follows for a profile.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go`.
- Interfaces: produces `$defs.buildShardList` and `$defs.buildShard`.
- Tests: `TestFugaroSchemaOptionalBuild`, `TestFugaroSchemaBuildShards` (a build shard with `reports` is invalid), `TestLayerSchemaBuildShards`; the existing rows "an empty build list" (`TestSchemaCommandListsV2`) and "an empty string build" (`TestSchemaCommandStringsV1`) flip to valid; `$defs.commandListRequired`'s description says test only.
- Command: `go test ./schemas/ -run 'Schema' -count=1`
- Red step: `TestFugaroSchemaOptionalBuild` fails on the required list.
- Depends on: T1, T2, T3 (R1: the published shape follows the guards), T7 (the schema accepts build shards only once the decoder does); orders, not interfaces.
- Commit: `schemas: build is optional and takes shards`
- Reviewer tier: standard.

### T5: the status section's build line
- Acceptance: the status section adds after the test text the newest build record from `r.runnerVerifyRecords()`, never from the record files, as a separate part beside `verifyPart`, whose signature stays: "build passed|failed on `<sha>`", with "(tree not clean)" as the test text has it, "(not the pushed head)" when its commit isn't the pushed head (D4334), and "; shards: …" from `ShardSummary`, every piece through `inlineText`. No such record adds nothing; a planted `records/N.json` build record changes nothing. The report's `verifyShardsLine` says "Build shards" for a build record. `runs show` prints a build record's shards (it already does; a test pins it).
- Files: `internal/runner/prflow.go`, `internal/runner/report.go`, `internal/runner/report_build_shards_test.go` (new), `internal/cli/runs_show_shards_test.go`.
- Interfaces: consumes `Record.Shards` on a `Kind: build` record and `runnerVerifyRecords` (both exist).
- Tests: `TestStatusBuildLine`, `TestStatusBuildLineNotClean`, `TestStatusBuildLineOtherHead`, `TestStatusNoBuildLine`, `TestStatusBuildLineIgnoresPlantedRecord`, `TestStatusBuildLineHostileText`, `TestReportBuildShardsLabelled`, `TestRunsShowBuildShards`.
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestStatusBuild|TestStatusNoBuild|TestReportBuildShards|TestReportShard|TestStatusSectionShards' -count=1 && go test -timeout 40m ./internal/cli/ -run 'TestRunsShowBuildShards' -count=1`
- Red step: `TestStatusBuildLine` fails: `verifyPart` skips any record that isn't a test.
- Depends on: none.
- Commit: `runner: the pull request's status section names the newest build`
- Reviewer tier: opus (the status section is what a reader trusts; R8).

### T6: config: build is optional
- Acceptance: `config.Validate` no longer requires `commands.build`; `build: []` at version 2 clears a profile's build (A2). `fugaro validate` prints one note line for a workflow without a build: "<workflow>: no build; verify runs test only". `TestV2EmptyBuildRefused` becomes `TestV2EmptyBuildAccepted`; the two `resolve_test.go` rows expecting "commands.build: is required (set neither …)" retarget to `commands.test`, which profile `bare` doesn't set either, so the profile note keeps its coverage.
- Files: `internal/config/validate.go`, `internal/config/commands_test.go`, `internal/config/resolve_test.go`, `internal/cli/validate.go`, `internal/cli/validate_test.go`.
- Interfaces: none new.
- Tests: `TestV2EmptyBuildAccepted`, `TestProfileBuildClearedByEmptyList` (A2), the resolve rows, `TestValidateNoBuildNote`.
- Command: `go test ./internal/config/ -run 'TestV2EmptyBuild|TestProfileBuildCleared|TestResolve' -count=1 && go test -timeout 40m ./internal/cli/ -run 'TestValidateNoBuildNote' -count=1`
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
- Acceptance: `verify.Settings.BuildShards` (json `build_shards,omitempty`). A build verify with build shards selects with `selectPlans`' rules against `BaseSHA` every time (R4); `--shard` narrows it (`validatePick` accepts build, checking names against `BuildShards`, and still refuses `--final` and `--rerun-failed`); no base or an unreadable change runs every shard; `when.env` matches `ShardEnv`. Each shard runs under `withoutSelection`, gets no launch values and reads no reports. No report warning is written, and `BeforeShards` is never called (F21). The record is `Kind: build` with `Shards` and `Picked` for a pick; `Scope`, `BaseSHA`, `Selection`, `ScopeFilter` and `ShardEnv` stay absent, nothing-selected included; `--rerun-failed` is refused on a sharded build; each shard's why is `changed`, `env`, `always`, `picked` or `all`; nothing selected records a pass whose shards are all skipped. `Options.AllShards` runs every build shard whatever the change, with why `all`, and is in neither `verify.Request` nor a flag (R4's gate rule). The `Selection`, `BaseSHA`, `ShardEnv`, `Record.Shards` and `ShardSummary` comments say what a build record holds and list why `all`.
- Files: `internal/verify/shards.go`, `internal/verify/verify.go`, `internal/verify/build_shards_test.go` (new).
- Interfaces: produces `Settings.BuildShards` and `Options.AllShards`.
- Tests: `TestBuildShardsSelectByChange`, `TestBuildShardsAlwaysWholeChange`, `TestBuildShardPick`, `TestBuildShardNoBaseRunsAll`, `TestBuildShardEnvSelects`, `TestBuildShardEnvNotHanded`, `TestBuildShardRecordFields`, `TestBuildShardsNoneSelected`, `TestBuildShardsAll`, `TestBuildShardsSkipHook`, `TestBuildShardNoReportWarning`, `TestBuildShardRerunRefused`.
- Command: `go test ./internal/verify/ -run 'TestBuildShard' -count=1`
- Red step: `TestBuildShardPick` fails on "--shard only applies to test".
- Depends on: T1 (both write `internal/verify/verify.go`).
- Commit: `verify: build shards, selected by the pull request's change`
- Reviewer tier: standard.

### T9: the runner hands build shards to verify
- Acceptance: bootstrap sets `verify.Settings.BuildShards` from `wf.Commands.BuildShards` through `verifyShards`. The prompt's build rule names the build shards and `fugaro verify build --shard`, as `shardRule` does for test. `runGate` passes `AllShards` for a build step and hands `Settings: r.verifySettings` (F17, F20). A build record never counts toward readiness.
- Files: `internal/runner/runner.go`, `internal/runner/prompts.go`, `internal/runner/gate.go`, `internal/runner/build_shards_test.go` (new).
- Interfaces: consumes `Commands.BuildShards` (T7) and `Settings.BuildShards` (T8).
- Tests: `TestBootstrapHandsBuildShards`, `TestPromptBuildShards`, `TestGateBuildRunsEveryShard`, `TestGateUsesMemorySettings`, `TestBuildRecordNeverReady`.
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestBootstrapHandsBuildShards|TestPromptBuildShards|TestGate|TestBuildRecordNeverReady|TestPromptNamesShards|TestPromptUnshardedUnchanged|TestPromptNoBuild|TestPromptBuildUnchanged|TestEveryRunnerVerifyCallsTheHook' -count=1`
- Red step: `TestBootstrapHandsBuildShards` fails: the settings carry no build shards.
- Depends on: T3 (same files), T7 and T8 (their fields and `AllShards`; kept, see below).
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
- Acceptance: `README.md` and `docs/design/v1.md` say build is optional and may be shards, that build stays outside readiness, how a build shard is selected (the whole change, `when.env` selecting without its value reaching the command, the gate running every shard) and that a cache entry's `shards` names test shards (R7); `docs/project-layer.md` says a profile may set build shards and what an older CLI does with them (R6).
- Files: `README.md`, `docs/design/v1.md`, `docs/project-layer.md`.
- Interfaces: none.
- Tests: the Docs filter.
- Command: `go test -timeout 40m ./internal/cli/ -run Docs -count=1`
- Red step: none (documentation); the Docs tests stay green.
- Depends on: T6, T7, T8, T9, T15 (the shape and behaviour it describes, the gate running every build and test shard included).
- Commit: `docs: build is optional and may be shards`
- Reviewer tier: standard.

### T13: Check 1300, a sharded build live
- Acceptance: `scripts/live-checks/check-1300-build-shards.sh` launches three runs on a scratch repository whose `fugaro.yaml` has two build shards, one with a `when.changed` the brief's change misses. First, a recipe with a `command: build` check step: the gate's build record ran both shards (deterministic). Second, a brief telling the agent to run `fugaro verify build`: its record ran one shard and skipped the other, and the status section's build line names them; when the agent made no build record the script fails with one line saying so. A third workflow with no build ends without a build record and with no build line. `docs/gcp-live-checklist.md` gains Check 1300.
- Files: `scripts/live-checks/check-1300-build-shards.sh` (new), `scripts/live-checks/check-1300-build-shards_test.sh` (new), `scripts/live_checks_test.go`, `docs/gcp-live-checklist.md`.
- Interfaces: none.
- Tests: the script's own `_test.sh` (hermetic, faked CLI), `scripts/live_checks_test.go`, the Docs filter.
- Command: `bash scripts/live-checks/check-1300-build-shards_test.sh && go test ./scripts/ -count=1 && go test -timeout 40m ./internal/cli/ -run Docs -count=1`
- Red step: the `_test.sh` fails until the script exists.
- Depends on: T5, T6, T9 (the behaviour it asserts live).
- Commit: `checks: Check 1300, build shards live`
- Reviewer tier: standard.
- Owner-run: `scripts/live-checks/check-1300-build-shards.sh` from the owner's terminal after the release; no agent runs it.

### T14: help and the result schema
- Acceptance: `fugaro verify --shard` help says "an intermediate test or build verify"; `fugaro run --env` help says each name is matched against a test or build shard's `when.env` and each value reaches test shards' commands alone (F8). In `schemas/result.schema.json` the verify item's `shards` description covers build records and lists why `all`, `shard_env`'s says it is absent on a build (F22), and the `kind` enum gains `lint` (F16, D4338). `website/content/cli-reference.md` is regenerated.
- Files: `internal/cli/verify.go`, `internal/cli/run.go`, `schemas/result.schema.json`, `website/content/cli-reference.md`.
- Interfaces: none.
- Tests: `ee/clidoc`'s reference test, the Docs filter, `schemas`' result cases with a `lint` record row, the website check.
- Command: `go test ./ee/clidoc/ ./schemas/ -count=1 && go test -timeout 40m ./internal/cli/ -run 'TestVerifyShard|TestRunEnv|Docs' -count=1 && (cd website && npm run check)`
- Red step: `ee/clidoc` fails until the reference is regenerated from the new help.
- Depends on: T8 (the behaviour the help states).
- Commit: `cli: --shard and --env help name build shards`
- Reviewer tier: standard.

### T15: the gate tests every test shard
- Acceptance: a recipe's `command: test` check step on a sharded test passes `Options.AllShards`, so every test shard runs, each with why `all`, whatever the change; the record keeps the gate's scope, and readiness is unchanged (R10, D4335). An unsharded test step runs as today.
- Files: `internal/verify/shards.go`, `internal/runner/gate.go`, `internal/verify/all_shards_test.go` (new), `internal/runner/gate_shards_test.go` (new).
- Interfaces: consumes `Options.AllShards` (T8).
- Tests: `TestAllShardsTest`, `TestGateTestRunsEveryShard`, `TestGateUnshardedTestUnchanged`, the existing `TestGate*`, `TestEveryRunnerVerifyCallsTheHook`.
- Command: `go test ./internal/verify/ -run 'TestAllShardsTest' -count=1 && go test -timeout 40m ./internal/runner/ -run 'TestGate|TestEveryRunnerVerifyCallsTheHook' -count=1`
- Red step: `TestGateTestRunsEveryShard` fails: on a first run the gate's `since` verify selects only shards without `when`.
- Depends on: T8 (`AllShards`, and `internal/verify/shards.go`), T9 (`internal/runner/gate.go`).
- Commit: `runner: the check gate tests every test shard`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T3, T5 |
| 2 | T6, T8 |
| 3 | T7, T14 |
| 4 | T4, T9, T10, T11 |
| 5 | T13, T15 |
| 6 | T12 |

Critical path: T1 → T6 → T7 → T9 → T15 → T12, as the graph read reports it (T2 or T3 in T1's place is as long). T6 waits on the three guards (R1), T7 on T6's file, and T15 on T9's.

**Contract-first pass** (`planning.decoupling` is on; rigor is `pro`). No edge was broken.
- T9 → T7 and T9 → T8, T10 → T7 carry only fields. A contract holding `Commands.BuildShards` and `Settings.BuildShards` would need a file of its own, but `Settings` lives in `internal/verify/verify.go`, which T1 and T8 write; and T10 is a leaf off the critical path, so a contract gains nothing for it.
- T4 → T1, T2, T3, T7 and T6 → T1, T2, T3 are landing orders (R1), not interfaces.
- T7 → T6 and T8 → T1 share a file.
- The edges into T11, T12 and T13 carry behaviour they document or assert.

### Shared files

| File | Writer | Level |
| --- | --- | --- |
| `internal/verify/{verify,remote}.go`, `build_test.go` | T1 | 1 |
| `internal/image/local{,_test}.go` | T2 | 1 |
| `internal/runner/prompts.go`, `runner.go`, `prompts_build_test.go` | T3 | 1 |
| `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go` | T4 | 4 |
| `internal/runner/{prflow,report}.go`, `report_build_shards_test.go`, `internal/cli/runs_show_shards_test.go` | T5 | 1 |
| `internal/config/validate.go`, `commands_test.go`, `resolve_test.go`, `internal/cli/validate{,_test}.go` | T6 | 2 |
| `internal/verify/{shards,verify}.go`, `build_shards_test.go` | T8 | 2 |
| `internal/config/{shards,commands,config,validate,layer}.go`, `build_shards_test.go` | T7 | 3 |
| `internal/cli/{verify,run}.go`, `schemas/result.schema.json`, `website/content/cli-reference.md` | T14 | 3 |
| `internal/verify/shards.go`, `internal/runner/gate.go`, `all_shards_test.go`, `gate_shards_test.go` | T15 | 5 |
| `README.md`, `docs/design/v1.md`, `docs/project-layer.md` | T12 | 6 |
| `internal/runner/{runner,prompts,gate}.go`, `build_shards_test.go` | T9 | 4 |
| `internal/cli/settings_{read,set}.go`, `settings_shards_test.go` | T10 | 4 |
| `plugin/skills/{setup,working}/**`, `plugin/setup_skill_test.go` | T11 | 4 |
| `scripts/live-checks/check-1300-*`, `scripts/live_checks_test.go`, `docs/gcp-live-checklist.md` | T13 | 5 |

No level holds two writers of one file; `schemas/schemas_test.go` is written by T4 (level 4) and only run by T14's command.

## Checks

Block 1300–1309; 1300 used. Check 1300 is owner-run (T13).

## After deploy

No operator step: `fugaro update` is the whole upgrade and nothing here changes an installation. The release notes say that before a repository drops `build` or shards it, the installation runs `fugaro update` at that release and every teammate's CLI reaches it, and that a layer profile with build shards needs this for every repository on the layer (R6, D4333); and say a sharded test's check-gate step now runs every test shard (R10). This section is the text the release's notes take; whoever cuts the release copies it.

## Considered and declined

- A final build verify that gates ready (D4330).
- A "no build" record and field (D4332).
- Launch values in build commands (D4336).
- A `since` scope for build verifies: build records aren't chained, and the whole change is what CI would build (R4).
- Website pages beyond the generated `website/content/cli-reference.md` (spec §8): the website has no `fugaro.yaml` reference that shows test shards either; `README.md` and `docs/` carry it.
- An edit to docs/cache-shards: R7 states the scope its R9 already has.
- Splitting T7 (six files): the decode, the field and the validation are one change whose tests read all three.
