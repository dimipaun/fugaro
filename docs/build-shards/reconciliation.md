# Reconciliation: a workflow's build is optional, or a list of shards

Checked against `main` at 05b0f57b3a (2026-12-15), re-checked at e4ca199488 in review round 2. Where this file and `spec.md` disagree, this file wins.

One capability in two slices, so there is no capability map: an optional build (slice A) and build shards (slice B). Slice B builds on test shards (docs/test-shards, 14/14 merged), which it reuses.

## What changed from the spec

- **Build stays outside readiness, as today** (D4330). The final verify runs `test` only, now and after this plan. Build shards narrow the builds that already run: the agent's own `fugaro verify build`, a recipe's `command: build` check step, and the local image smoke.
- **With no build, `fugaro verify build` refuses, as an empty lint does** (D4332). There is no "no build" record and no new record field. The agent's prompt says the workflow has no build, and the image smoke skips its build step and says so.
- **A failing build doesn't skip test** (F3). Nothing does that today, so spec §5's "as it is after a failing build today" is dropped.
- **A build shard's `when.env` selects, and its value never reaches a build command** (D4336). test-shards' "never build or lint" promise holds unchanged.
- **A build verify always matches `changed` against the pull request's whole change** (R4). There is no `since` scope for build: build records aren't chained. **The check gate's build runs every build shard** (F17).
- **The pull request's status section gains a build line** (D4337, not the recommendation), from the records the runner holds, never from the record files (R8).
- **Every older reader refuses either form loudly**, the installation's own Cloud Build render and credentials service included (F9). The release notes say so (R6).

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

- **F1 (Wrong).** Spec §3 says the final verify runs the matching build shards. It runs test only: `finalVerify` and `verifyOnce` (`internal/runner/gate.go`) pass `KindTest`, and readiness reads only test records (`latestVerifiedTest` and the chain helpers in `internal/runner/outcome.go` skip any other `Kind`). Build runs in three places: the agent's `fugaro verify build` through the socket (`internal/runner/verifyserve.go`), `runGate` for a recipe's `command: build` step, and the local smoke (`internal/image/selftest.go` `verifyBuild`). Hence D4330.
- **F2 (Gap).** `verify.Run`'s `KindBuild` branch runs `sh -c s.Build` with no empty check. An empty build exits 0 and records a pass, the "bogus pass" its own `KindLint` comment names. Today only `config.Validate`'s "is required" keeps it out. The local smoke would report the same false pass (`verifyBuild`, fed by `internal/image/local.go` `localSelftestSpec`). The guard must land before the requirement goes (R1). Hence D4332.
- **F3 (Wrong).** Spec §5's "the test step is skipped, as it is after a failing build today". `runGate` runs every step and collects each failure, and the agent runs build and test itself. Nothing skips test after a failing build. Dropped: the order and failure rule stays as today.
- **F4 (Gap).** The agent's prompt always says "Build and test only through `fugaro verify build` and `fugaro verify test`" (`buildRule`, `SystemPrompt`). With no build, the agent would meet D4332's refusal on every attempt. A `BuildConfigured` switch, like `LintConfigured`, words the rule for test only. Pinned in `internal/runner/prompts_shards_test.go`. The prompt is a security-reviewed path.
- **F5 (Gap).** The requirement lives in four places: `config.Validate` ("commands.build is required"), `schemas/fugaro.schema.json` (the workflow `allOf` that requires `[build, test]` without a profile, `commandsV1.build` `minLength: 1`, `commandsV2.build` `$ref: commandListRequired`, and the description "build and test need at least one line"), and `schemas/project-layer.schema.json` (the same two shapes). `validateProfile` (`internal/config/layer.go`) never required a profile's build. Pinned by `TestV2EmptyBuildRefused` (`internal/config/commands_test.go`) and two rows of `internal/config/resolve_test.go` ("is required (set neither …)").
- **F6 (Gap).** Only `test` decodes a mapping list: build goes through `commandValue` with lint, fix, render and probe (`Commands.UnmarshalYAML`). `decodeTestValue` and `decodeShardList` hardcode "commands.test mixes lines and shards". `shardKeys` allows `reports` and `rerun_failed`, which a build shard refuses (spec §2). `Commands.Shards` is one field, so build needs its own (`BuildShards`). `config.Check`'s `./script` loop swaps in shard items only for `test`.
- **F7 (Gap).** `validatePick` refuses `--shard` for anything but test ("--shard only applies to test"). `executeShards` hardcodes `Kind: KindTest`, reads JUnit reports, and hands each shard `shardCommandEnv` (selection variables plus the launch's variables). A build shard needs none of the three: `withoutSelection`, no reports, no launch values (D4336). `Run` dispatches `runSharded` only for `KindTest`.
- **F8 (Gap, corrected in review round 2).** `--env` help (`internal/cli/run.go`) says the variable is for "a sharded workflow's test" and its value reaches test shards, "never … build or lint". D4336 keeps the value rule, but a name now also selects build shards, so the help gains that clause (T14). `schemas/task.schema.json` `shard_env` stays as is.
- **F9 (Gap, corrected in review round 1).** Order across binaries. Every older reader refuses loudly, and none builds less:
  - an older CLI's `config.Resolve` refuses a file with no build ("is required") or with build shards (a mapping where a line is expected);
  - Cloud Build's derived image runs `fugaro image render --workflow` from the installation's pinned base (`images/derived/cloudbuild.yaml`), and the daily image check submits the same build, so an installation behind this release refuses either form there;
  - the orchestrator reads the file through `repoConfigAtTheRef` → `resolveRepoConfig` (`internal/cli/project_job.go`) at the installation's release;
  - an older credentials service's `config.RepoOf` decodes strictly without `Validate`: it accepts a missing build, but refuses build shards mid-run ("not a document this release can read", `internal/credsvc/workflowsecrets.go`);
  - a project layer whose profile writes build shards is refused by an older CLI for every repository on that layer (D4333).

  The job runner upgrades itself to the launcher's stamp (`selfupgrade.Ensure`, `task.Spec.CLIVersion`). Hence R6.
- **F10 (Gap, corrected in review round 1).** `prflow.go` `verifyPart` reads only the newest test record, from the record files (`verify.Records`), which the agent can write; no build line exists anywhere in the status section or `report.go`'s `testsLine`. `verifyShardsLine` (`report.go`) and `writeVerify` (`internal/cli/runs_show.go`) print shards for a record of any kind, but `verifyShardsLine` doesn't say which kind, so a build and a test line on one head look alike. `diagnose.go` prints only the last test. The agent's served verifies are held by the runner (`noteRunnerVerify` in `verifyserve.go`, read back by `runnerVerifyRecords`); `runGate`'s are not. Hence D4337 and R8.
- **F17 (Gap, found in review round 1).** The check gate runs before the implement stage (`runGate` in `runner.go`): on a first run the head is the frozen base and the change is empty; on a follow-up it is the pull request's change so far. A gate build selecting by `changed` would run only the shards without `when`, record a pass, and let a check recipe end clean having built nothing. Hence R4's gate rule.
- **F18 (Gap, found in review round 1).** `Record.ShardEnv` is documented as what every shard's command was handed, and `executeShards` always fills it. Under D4336 a build shard is handed nothing, so a build record must leave it empty, or the field changes meaning. The `Selection` and `BaseSHA` comments say "empty/nil on a build" and change with build shards.
- **F19 (Gap, found in review round 1).** The local smoke's selftest runs inside the image (`internal/image/local.go`, `docker run … fugaro image selftest`), and that fugaro may be older than the host's. A guard in `selftest.go` alone would leave an older in-image selftest running `sh -c ""`. The host must set `SkipVerify` (which every selftest honours) when the build is blank.
- **F20 (Gap, pre-existing, found in review round 1).** `runGate` calls `verify.Run` without `Settings`, so it reads `workflow.json` from the state dir rather than the runner's memory.
- **F21 (Gap, found in review round 2).** `runSharded` calls `Options.BeforeShards` with the shard names about to run (#5690), and cache-shards T5 (pending; no runner code sets the hook on `main` yet) wires it to the lazy cache restore on every runner verify. A build verify through that path would restore entries whose `shards` name a test shard of the same name, against cache-shards R9 and R7. A build verify never calls the hook.
- **F22 (Gap, found in review round 2).** `schemas/result.schema.json`'s verify item says `base_sha`, `selection` and `scope` are absent on a build, and that `shard_env` is what every shard's command was handed. A build record keeps the first three absent and `shard_env` absent, and its `shards` description gains build records (T14).
- **F23 (Gap, pre-existing, found in review round 2).** The same hole as F17 exists today for a `command: test` check step on a sharded test: `runGate` runs it as a `since` verify, so on a first run only shards without `when` run, and the gate can end clean having tested nothing. Fixed here by R10 (D4335).
- **F11 (Gap).** `settings` treats `workflows.*.commands.build` and `layer.profiles.*.commands.build` as `TypeString` (`internal/settings/meta_workflows.go`, `meta_layer.go`). `settingsCommandValue` (`internal/cli/settings_read.go`) shows shard JSON only for `test`, and `runSettingsSet` (`internal/cli/settings_set.go`) refuses a write over a sharded `test` only. A sharded build would be flattened by a write. test-shards D3972 applies: show, never write.
- **F12 (Gap).** docs/cache-shards (approved, in progress) keys a lazy cache entry on shard names, which R6 checks by shape against `shardNameRE`. Its R9 says "Tests only". With build and test names in separate namespaces, a name in `cache[].shards` could match a build shard too. R7.
- **F13 (Exists).** The local smoke's `localSelftestSpec` carries no shards and no base, so it runs the fallback string, every shard (spec §7). The catalog smoke sets `SkipVerify`. Nothing to build for §7 beyond D4332's skip.
- **F14 (Exists).** The executable gate (`ExecutableKeys`, `executableKeyValues` in `internal/cli/config_publish.go`) reads `commands.build`'s joined string, which with build shards is the fallback holding every shard's `run`. A build shard has no `rerun_failed`, and a change to `when` alone adds no executable. Nothing to change.
- **F15 (Rule).** The prompt (`prompts.go`) and the plugin skills change. Under the owner's agent routing both get the security reviewer.
- **F16 (Gap, pre-existing).** `schemas/result.schema.json`'s verify `kind` enum is `["build","test"]` and lacks `lint`. Folded into T14 (D4338).

## Resolutions

- **R1. The guard before the requirement goes.** `verify.Run` and the socket's `verify.Validate` (`remote.go`) refuse an empty build as `Run` refuses an empty lint (D4332); the host's `localSelftestSpec` sets `SkipVerify` and prints one line when the workflow has no build (F19); and the prompt gains `BuildConfigured` (F4). These land before `config.Validate` and the schemas stop requiring build (plan: T6 and T4 wait on T1, T2 and T3).
- **R2. Optional build in config.** `config.Validate` no longer requires `commands.build`. The fugaro schema drops `build` from the workflow's required list and lets `commandsV1.build` be empty and `commandsV2.build` take `commandListOptional`, and the layer schema does the same. `fugaro validate` adds one note line, not a warning: "<workflow>: no build; verify runs test only". `config init`'s example keeps its builds.
- **R3. The build shard shape.** In version 2, `build` takes the test shapes: a list of lines or a list of shards, never mixed. `Commands.BuildShards []Shard` (yaml `-`, json `BuildShards,omitempty`) holds them, and `Build` is set to `joinShards(BuildShards)`. The decode generalises `decodeTestValue` over the key name, so the mix error names its own key. `validateShards` runs for `commands.build` in workflows and layer profiles, with `reports` and `rerun_failed` refused on a build shard. Names are unique within the build list. `config.Check` reads each build shard's items.
- **R4. Build selection.** A sharded build verify selects from `Settings.BuildShards` with `selectPlans`' rules against `Settings.BaseSHA`, the whole change, every time; a pick narrows it with `--shard`. No base, or a change that can't be read, runs every build shard (fail closed, as for test). `when.env` matches `Settings.ShardEnv`. Each shard runs under `withoutSelection` with no launch values, reads no reports and writes no report warning (D4336). A build verify never calls `BeforeShards` (F21). The record is `Kind: build` with `Shards` filled and `Picked` set for a pick; `Scope`, `BaseSHA`, `Selection`, `ScopeFilter` and `ShardEnv` stay absent, as on a build today, nothing-selected included (F18, F22): a shard's why (`changed`, `env`, `always`, `picked`, `all`) carries what selected it. Nothing selected runs nothing and records a pass whose `Shards` are all skipped. A build has no rerun, so `--rerun-failed` stays refused. **The check gate's build runs every build shard** (F17): `runGate` asks for all of them (`Options.AllShards`, why `all`; neither `verify.Request` nor a flag carries it, so only the runner sets it), as the smoke runs the fallback string, since the gate checks the repository, not a change. `runGate` also hands its settings from memory (F20).
- **R5. Runner and prompt.** Bootstrap hands `verify.Settings.BuildShards` from `wf.Commands.BuildShards` (`verifyShards`). The prompt's build rule names the build shards and `fugaro verify build --shard`, as `shardRule` does for test.
- **R6. No reader gate** (F9; CLAUDE.md "A writer never judges a reader's release"). Every older reader refuses loudly, and none silently builds less: the fallback string runs every build shard for a reader that sees only `Build`. The release notes say: before a repository drops `build` or shards it, the installation runs `fugaro update` at that release and every teammate's CLI reaches it; and a layer profile with build shards needs that for every repository on the layer (D4333).
- **R7. cache-shards names test shards.** A cache entry's `shards` refers to the workflow's test shards only, as cache-shards' R9 ("Tests only") already scopes it, and a build verify never calls the hook that restores them (F21). No cache code or cache-shards document changes.
- **R8. Reporting.** The status section adds, after the test text, the newest build record the runner holds (`runnerVerifyRecords`), never one from the record files: "build passed|failed on `<sha>`", with "(tree not clean)" as the test text has it and "; shards: …" from `ShardSummary`, every piece through `inlineText` (D4337, F10). A record on a commit other than the pushed head adds "(not the pushed head)" (D4334). No such record adds nothing. A gate build isn't noted by the runner, so it shows in the report's verify table and not in this line. The report's `verifyShardsLine` names the record's kind ("Build shards" or "Shards"). `runs show` already prints a build record's shards; a test pins it.
- **R9. Settings.** `settings` shows a sharded build as it shows a sharded test, and refuses a write over one with the same line, naming `commands.build` (F11, test-shards D3972).
- **R10. The gate tests every test shard** (F23, D4335). A `command: test` check step on a sharded test passes `Options.AllShards` too: every test shard runs, each with why `all`, and the record keeps the gate's scope. Gate records aren't held by the runner, so readiness is unchanged.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4330 | Does the final verify run build shards (F1)? | No: build shards narrow the builds that already run; readiness unchanged | Owner 2026-12-15: no, as today. Build stays outside readiness |
| D4331 | Withdrawn: the build-before-test order was a fact about the code (F3), not a choice | — | — |
| D4332 | What does `fugaro verify build` do with no build (F2)? | Refuse, like lint: no record, no new field; prompt and smoke say so | Owner 2026-12-15: refuse, like lint |
| D4333 | May a project-layer profile write build shards, given an older CLI then refuses every repository on that layer (F9)? | Repository files only in this release; a layer's build stays lines | Owner 2026-12-15: allow in layers too (not the recommendation). R3 holds as written; R6's release note covers the layer |
| D4334 | Does the status build line mark a build on a commit other than the pushed one (R8)? | Yes: "(not the pushed head)" | Owner 2026-12-16: add the marker |
| D4335 | F23, a sharded test's check-gate step that tests nothing on a first run: fix here, file an issue, or a release-note follow-up? | Fix here: the gate's test step runs every test shard (R10) | Owner 2026-12-16: add a task here (T15) |
| D4336 | How far do `--env` variables reach for build shards (F8)? | Selection only; values never reach build commands | Owner 2026-12-15: selection only |
| D4337 | Where do build shards show (F10)? | `runs show` and the report; status section stays test-only | Owner 2026-12-15: also the status section (not the recommendation). R8 |
| D4338 | F16, `lint` missing from the result schema's `kind` enum: fold in, file an issue, or a follow-up? | Fold into T14, which edits that schema | Owner 2026-12-16: fold into T14 |

## Open tensions and items

- None. Every decision is answered.

## UNVERIFIED

- U1. Settled in review round 1: the daily image check submits the derived build, whose render runs the installation's pinned fugaro (F9).
- U2. The console's settings editor wasn't read past a grep for `commands.build` (none). test-shards D3979 says the console shows the CLI's text, which R9's refusal carries.
