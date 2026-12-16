# Reconciliation: a workflow's build is optional, or a list of shards

Checked against `main` at 05b0f57b3a (2026-12-15). Where this file and `spec.md` disagree, this file wins.

One capability in two slices, so there is no capability map: an optional build (slice A) and build shards (slice B). Slice B builds on test shards (docs/test-shards, 14/14 merged), which it reuses.

## What changed from the spec

- **Build stays outside readiness, as today** (D4310). The final verify runs `test` only, now and after this plan. Build shards narrow the builds that already run: the agent's own `fugaro verify build`, a recipe's `command: build` check step, and the local image smoke.
- **With no build, `fugaro verify build` refuses, as an empty lint does** (D4312). There is no "no build" record and no new record field. The agent's prompt says the workflow has no build, and the image smoke skips its build step and says so.
- **A failing build doesn't skip test** (F3). Nothing does that today, so spec §5's "as it is after a failing build today" is dropped.
- **A build shard's `when.env` selects, and its value never reaches a build command** (D4316). test-shards' "never build or lint" promise holds unchanged.
- **A build verify always matches `changed` against the pull request's whole change** (R4). There is no `since` scope for build: build records aren't chained.
- **The pull request's status section gains a build line** (D4317, not the recommendation).

## Assumptions

- A1. "A verify" in spec §1 and §3 means every `fugaro verify build` a run makes: the agent's, a check gate step's, and the local smoke's (F1).
- A2. `build: []` at version 2 means "no build", and in a workflow it clears a profile's build, as D3954 already lets `[]` clear lint, fix, render and probe. A YAML null sets nothing, so it can't clear one (`internal/config/resolve.go` `overlay`).
- A3. A build shard's name and a test shard's name live in separate namespaces (spec §2). A cache entry's `shards` (docs/cache-shards) names test shards only (R7).

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| A shard list, its decode, validation and fallback string | `config.Shard`, `decodeTestValue`, `validateShards(p, shards)`, `joinShards` (`internal/config/shards.go`), all taking the path or list as an argument |
| Selection by `changed` / `env` / always, and a pick | `selectPlans`, `pickPlans`, `envSelected`, `globsSelected`, `validatePick` (`internal/verify/shards.go`) |
| A base no agent-written ref can move | `Settings.BaseSHA`, frozen at bootstrap by `(*run).verifyBase` (`internal/runner/runner.go`) |
| Per-shard results on a record | `Record.Shards []ShardResult`; `ShardSummary`, `ShardEnvText` don't read `Kind` |
| An optional command that refuses when absent | `verify.Run`'s `KindLint` branch: "this repository does not configure commands.lint" |
| A prompt switch for an absent command | `PromptData.LintConfigured` (`internal/runner/prompts.go`) |
| A gate step on a missing command | `gateCommandProblems` (`internal/runner/gate.go`): "check step needs commands.build" |

- **F1 (Wrong).** Spec §3 says the final verify runs the matching build shards. It runs test only: `finalVerify` and `verifyOnce` (`internal/runner/gate.go`) pass `KindTest`, and readiness reads only test records (`latestVerifiedTest` and the chain helpers in `internal/runner/outcome.go` skip any other `Kind`). Build runs in three places: the agent's `fugaro verify build` through the socket (`internal/runner/verifyserve.go`), `runGate` for a recipe's `command: build` step, and the local smoke (`internal/image/selftest.go` `verifyBuild`). Hence D4310.
- **F2 (Gap).** `verify.Run`'s `KindBuild` branch runs `sh -c s.Build` with no empty check. An empty build exits 0 and records a pass, the "bogus pass" its own `KindLint` comment names. Today only `config.Validate`'s "is required" keeps it out. The local smoke would report the same false pass (`verifyBuild`, fed by `internal/image/local.go` `localSelftestSpec`). The guard must land before the requirement goes (R1). Hence D4312.
- **F3 (Wrong).** Spec §5's "the test step is skipped, as it is after a failing build today". `runGate` runs every step and collects each failure, and the agent runs build and test itself. Nothing skips test after a failing build. Dropped: the order and failure rule stays as today.
- **F4 (Gap).** The agent's prompt always says "Build and test only through `fugaro verify build` and `fugaro verify test`" (`buildRule`, `SystemPrompt`). With no build, the agent would meet D4312's refusal on every attempt. A `BuildConfigured` switch, like `LintConfigured`, words the rule for test only. Pinned in `internal/runner/prompts_shards_test.go`. The prompt is a security-reviewed path.
- **F5 (Gap).** The requirement lives in four places: `config.Validate` ("commands.build is required"), `schemas/fugaro.schema.json` (the workflow `allOf` that requires `[build, test]` without a profile, `commandsV1.build` `minLength: 1`, `commandsV2.build` `$ref: commandListRequired`, and the description "build and test need at least one line"), and `schemas/project-layer.schema.json` (the same two shapes). `validateProfile` (`internal/config/layer.go`) never required a profile's build. Pinned by `TestV2EmptyBuildRefused` (`internal/config/commands_test.go`) and two rows of `internal/config/resolve_test.go` ("is required (set neither …)").
- **F6 (Gap).** Only `test` decodes a mapping list: build goes through `commandValue` with lint, fix, render and probe (`Commands.UnmarshalYAML`). `decodeTestValue` and `decodeShardList` hardcode "commands.test mixes lines and shards". `shardKeys` allows `reports` and `rerun_failed`, which a build shard refuses (spec §2). `Commands.Shards` is one field, so build needs its own (`BuildShards`). `config.Check`'s `./script` loop swaps in shard items only for `test`.
- **F7 (Gap).** `validatePick` refuses `--shard` for anything but test ("--shard only applies to test"). `executeShards` hardcodes `Kind: KindTest`, reads JUnit reports, and hands each shard `shardCommandEnv` (selection variables plus the launch's variables). A build shard needs none of the three: `withoutSelection`, no reports, no launch values (D4316). `Run` dispatches `runSharded` only for `KindTest`.
- **F8 (Gap).** `--env` help (`internal/cli/run.go`) and `schemas/task.schema.json` `shard_env` say the variables reach test shards, "never build or lint". D4316 keeps that, so neither text changes, but the selection rule for build shards goes in the docs.
- **F9 (Gap).** Order across binaries. A file with no build, or with build shards, is refused by an older CLI's `config.Resolve` ("is required", or "cannot unmarshal" for a mapping in `build`). Command-lists F2's other readers don't refuse: the credentials service's `config.RepoOf` decodes without `Validate`, and Cloud Build and the orchestrator don't parse `fugaro.yaml`. The job runner upgrades itself to the launcher's stamp (`selfupgrade.Ensure`, `task.Spec.CLIVersion`). So the failure is a loud refusal on an older teammate's CLI, never a silent wrong build (R6).
- **F10 (Gap).** `prflow.go` `verifyPart` reads only the newest test record, and no build line exists anywhere in the status section or `report.go`'s `testsLine`. `verifyShardsLine` (`report.go`), `writeVerify` (`internal/cli/runs_show.go`) and `diagnose.go`'s verify block print shards for a record of any kind. Hence D4317 for the status section, and only a test for the others.
- **F11 (Gap).** `settings` treats `workflows.*.commands.build` and `layer.profiles.*.commands.build` as `TypeString` (`internal/settings/meta_workflows.go`, `meta_layer.go`). `settingsCommandValue` (`internal/cli/settings_read.go`) shows shard JSON only for `test`, and `runSettingsSet` (`internal/cli/settings_set.go`) refuses a write over a sharded `test` only. A sharded build would be flattened by a write. test-shards D3972 applies: show, never write.
- **F12 (Gap).** docs/cache-shards (approved, in progress) keys a lazy cache entry on shard names, which R6 checks by shape against `shardNameRE`. Its R9 says "Tests only". With build and test names in separate namespaces, a name in `cache[].shards` could match a build shard too. R7.
- **F13 (Exists).** The local smoke's `localSelftestSpec` carries no shards and no base, so it runs the fallback string, every shard (spec §7). The catalog smoke sets `SkipVerify`. Nothing to build for §7 beyond D4312's skip.
- **F14 (Exists).** The executable gate (`ExecutableKeys`, `executableKeyValues` in `internal/cli/config_publish.go`) reads `commands.build`'s joined string, which with build shards is the fallback holding every shard's `run`. A build shard has no `rerun_failed`, and a change to `when` alone adds no executable. Nothing to change.
- **F15 (Rule).** The prompt (`prompts.go`) and the plugin skills change. Under the owner's agent routing both get the security reviewer.
- **F16 (Gap, pre-existing).** `schemas/result.schema.json`'s verify `kind` enum is `["build","test"]` and lacks `lint`. Not this plan's brief: recorded as a follow-up.

## Resolutions

- **R1. The guard before the requirement goes.** `verify.Run` refuses an empty build as it refuses an empty lint (D4312), the local smoke skips `verify-build` with one line when the workflow has no build, and the prompt gains `BuildConfigured` (F4). These land before `config.Validate` and the schemas stop requiring build (plan edge T1 → T4).
- **R2. Optional build in config.** `config.Validate` no longer requires `commands.build`. The fugaro schema drops `build` from the workflow's required list and lets `commandsV1.build` be empty and `commandsV2.build` take `commandListOptional`, and the layer schema does the same. `fugaro config validate` adds one note line, not a warning: "no build: verify runs test only". `config init`'s example keeps its builds.
- **R3. The build shard shape.** In version 2, `build` takes the test shapes: a list of lines or a list of shards, never mixed. `Commands.BuildShards []Shard` (yaml `-`, json `BuildShards,omitempty`) holds them, and `Build` is set to `joinShards(BuildShards)`. The decode generalises `decodeTestValue` over the key name, so the mix error names its own key. `validateShards` runs for `commands.build` in workflows and layer profiles, with `reports` and `rerun_failed` refused on a build shard. Names are unique within the build list. `config.Check` reads each build shard's items.
- **R4. Build selection.** A sharded build verify selects from `Settings.BuildShards` with `selectPlans`' rules against `Settings.BaseSHA`, the whole change, every time; a pick narrows it with `--shard`. No base, or a change that can't be read, runs every build shard (fail closed, as for test). `when.env` matches `Settings.ShardEnv`. Each shard runs under `withoutSelection` with no launch values and reads no reports (D4316). The record is `Kind: build` with `Shards` filled. Nothing selected runs nothing, records a pass with "no build shard selected" as its selection, and prints that line. A build has no rerun, so `--rerun-failed` stays refused.
- **R5. Runner and prompt.** Bootstrap hands `verify.Settings.BuildShards` from `wf.Commands.BuildShards` (`verifyShards`). The prompt's build rule names the build shards and `fugaro verify build --shard`, as `shardRule` does for test.
- **R6. No reader gate** (F9; CLAUDE.md "A writer never judges a reader's release"). An older CLI refuses loudly, and no reader can silently build less: the fallback string runs every build shard for a reader that sees only `Build`. The release notes say a repository that drops `build` or shards it needs every teammate's CLI at that release.
- **R7. cache-shards names test shards.** A cache entry's `shards` refers to the workflow's test shards only, as its R9 already scopes it. This plan adds that sentence to `docs/cache-shards/reconciliation.md` R9 and changes no cache code.
- **R8. Reporting.** The status section's `verifyPart` adds, after the test line, the newest build record: "build passed|failed on `<sha>`", with "; shards: …" from `ShardSummary`, every piece through `inlineText` (D4317). No build record adds nothing: a workflow with no build shows no build line. `runs show`, `diagnose` and the report already print a build record's shards; a test pins each.
- **R9. Settings.** `settings` shows a sharded build as it shows a sharded test, and refuses a write over one with the same line, naming `commands.build` (F11, test-shards D3972).

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4310 | Does the final verify run build shards (F1)? | No: build shards narrow the builds that already run; readiness unchanged | Owner 2026-12-15: no, as today. Build stays outside readiness |
| D4311 | Withdrawn: the build-before-test order was a fact about the code (F3), not a choice | — | — |
| D4312 | What does `fugaro verify build` do with no build (F2)? | Refuse, like lint: no record, no new field; prompt and smoke say so | Owner 2026-12-15: refuse, like lint |
| D4313–D4315 | Not used: R6, R4's pick and R7 each had one defensible answer | — | — |
| D4316 | How far do `--env` variables reach for build shards (F8)? | Selection only; values never reach build commands | Owner 2026-12-15: selection only |
| D4317 | Where do build shards show (F10)? | `runs show` and the report; status section stays test-only | Owner 2026-12-15: also the status section (not the recommendation). R8 |

## Open tensions and items

- None. Every decision is answered.

## UNVERIFIED

- U1. The daily image-check job's path through `fugaro.yaml` was not traced. If it runs `config.Validate` at an older release, it would refuse a file with no build. Settled by reading that job's config read; T4's agent checks it.
- U2. The console's settings editor wasn't read past a grep for `commands.build` (none). test-shards D3979 says the console shows the CLI's text, which R9's refusal carries.
