# Effort per craft: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (D4630–D4645). **Amended 2026-12-21 (D4643–D4645): effort lives in the published policy node, never in a layer or a repository; the tasks R1 and P1 are new and T2, T4, T5, T5b, T7 and T1's landing changed. None of those is approved; the other tasks stay approved as they were.** C1 landed on `integration/post-0.45.0`; T1 is built and held.

Answers that shaped it: effort leaves the levels and the task (D4630, D4631 as amended: the task stays version 1); a craft's effort is the node's alone, written in the local config (D4632 as amended, D4643); a repository's leftover level effort is an ignored key, never refused (D4634 as amended); an engine craft may set effort alone (D4633); engine beats layers (D4635); `update` publishes an effort to the node only once no job image predates the release and the credentials service runs it (D4640 extended, D4644); the node carries it (D4641 amended); a level an effort-only block turned on follows the rigor mode (D4642, not the recommendation).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: a new or changed test file there carries `//fugaro:labels`.
- Always: targeted tests (`go test <pkg> -run '<names>' -count=1`), `go build ./... && gofmt -l . && go vet ./...`, `go test ./internal/cli/ -run Docs` when a doc or pinned string changes. Hermetic tests, placeholder model IDs (`vendor/model-a`; `claude-opus-5-5` only where an Anthropic ID is the point). Every task updates the existing tests that read what it changes.
- Ask first: any key or field beyond D4637/D4638; any version bump (D4631 rules one out).
- Never: a confirmation prompt; an operator step outside `fugaro update`; a refusal of a repository's committed file that `update` cannot fix (D4634); a live cloud action by an agent (Check 1460 is the owner's).
- Messages: one line, under about 140 characters, including the D4634 note and the lifted `Why` for `agent.crafts.*.effort`.
- Starts after grade-engines and one-project-file N1–N3 land (F10). N1–N3 rename `schemas/project-repos.schema.json`, `docs/project-layer.md`, `LayerFile` and rewrite `init_layer_stage.go`: a task naming an old path edits its renamed successor.
- **The release ships whole (A4)**: no cut while some of these tasks are landed and others are not. Between T7 and T4 a build would move effort into crafts that its runner does not yet read.

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| A project that sets no effort anywhere runs every stage exactly as today | T4 `TestNoEffortSetsNoVariable` |
| A provider-served stage never gets an effort, set or inherited (D4636) | T2 `TestCraftEffortOnProviderModelRefused`, T4 `TestInheritedEffortDroppedOnProviderStage` |
| `ReviewSummary.Effort` and `review.schema.json`'s `reviewer.effort` keep their meaning; A/B reports are unchanged (F11, F17) | T4 `TestReviewSummaryEffortFromCraft`, `TestReviewArtifactEffortFromCraft` |
| A task queued under the previous release (with `review_levels.effort`, or a project layer with `defaults.agent.levels.lN.effort`) still runs, the effort ignored (D4631, D4634) | T3a `TestQueuedTaskWithLevelEffortRuns` (runner-level) |
| A repository whose default branch still carries `agent.levels.lN.effort` keeps running, with one note (D4634) | T3a `TestRepoLevelEffortIgnoredNotRefused` |
| `update` converges an installation at the previous release; no craft effort is published while a job image predates the release; a run in flight is untouched (D4639, D4640) | T7 `TestUpdateConvergesFromLevelEffort`, `TestUpdateHoldsEffortWhileAnImageIsOld`, extended `TestUpdateLeavesARunInFlightRunning` |
| The node carries an effort, and an older reader's refusal of it is pinned (D4643, D4644) | P1 `TestNodeCraftsDecodeEffort`, `TestOlderReaderRefusesNodeEffort`; T5b `TestPublishedCraftsCarryEffort` |
| An effort in a layer or a repository is ignored with one note, never refused (D4643) | R1 `TestLayerAndRepoCraftEffortIgnored` |
| A run reads effort from the engine and the node only (D4643) | T4 `TestRepoLayerEffortNeverReachesAStage` |
| A level an effort-only block turned on follows the mode, with one line (D4642) | T3a `TestEffortOnlyLevelFollowsMode`, T7 `TestUpdateLevelTurnedOnByEffortFollowsMode` |

## Tasks

### C1: the shape

- Change: `config.Craft` gains `Effort string` (`effort,omitempty`). `runstore.Record` gains `StageEfforts map[string]string` (`stage_efforts,omitempty`). The keys land whole, because the settings registry's reflection tests (`TestRegistryCoversEveryConfigField`, `TestRegistryFugaroYAMLKeysMatchConfigScopes`) require a row for every field and scope row: `internal/config/scope.go` gains one project-only row per craft for `agent.crafts.<craft>.effort`; `LiftedKeys` gains the five `agent.crafts.<craft>.effort` entries (D4632); `internal/settings` gains their rows, including the reflected `crafts.<craft>.effort` of the local config (refused there by T2) and `layer.defaults.engines.*.crafts.*.effort`. Schemas: `effort` (enum `config.Efforts`) on `defaults.agent.crafts` and engine crafts in `schemas/project-repos.schema.json`; `effort` and `effort_from` on a `craft-ls` row; `stage_efforts` in `schemas/result.schema.json`; the rows in `schemas/settings.schema.json`. No behaviour.
- Files: `internal/config/craft.go`, `internal/config/scope.go`, `internal/config/lifted.go`, `internal/runstore/runstore.go`, `internal/settings/registry.go`, `internal/settings/meta_layer.go`, `schemas/project-repos.schema.json`, `schemas/craft-ls.schema.json`, `schemas/result.schema.json`, `schemas/settings.schema.json`. Ten files, each a small addition the registry tests tie together.
- Acceptance: `defaults.agent.crafts.coder.effort: high` round-trips through YAML and JSON and passes the layer's scope check; a repository's `agent.crafts.coder.effort` is lifted; the registry and schema tests pass.
- Command: `go test ./internal/config/ ./internal/runstore/ ./internal/settings/ ./schemas/ -count=1`.
- Red step: the round-trip test fails before the field exists.
- Depends on: none (after grade-engines lands).
- Commit: `feat(config): a craft's effort and the record's stage efforts (C1, D4632, D4637)`.
- Reviewer tier: opus with an independent review (a wire format the console and the runner read).

### R1: effort is the node's alone; C1's layer rows go (new 2026-12-21, approved by the owner 2026-12-21)

- Change: on top of `integration/post-0.45.0` (a new commit, no revert). C1's project-only scope rows for `agent.crafts.<craft>.effort` (`internal/config/scope.go`) become local-config rows (`crafts.<craft>.effort`, `engines.*.crafts.*.effort`); the five `liftedEffort` entries of `LiftedKeys` go; the `layer.defaults.agent.crafts.*.effort` rows (`meta_layer.go`, `layerRow` in `registry.go`) and the `effort` properties C1 added to `schemas/project-repos.schema.json` go; the settings rows and `settings.schema.json` follow. **Kept from C1:** `config.Craft.Effort`, `runstore.Record.StageEfforts`, the `result` and `craft-ls` schemas. Because `Craft.Effort` is the same struct the layer and a repository's `agent.crafts` decode into, an effort there is now dropped with one note naming the local key, never refused, on any branch (`dropIgnoredKeys`, `retired.go`, D4634's shape; D4643). Messages stay under 140 characters.
- Files: `internal/config/scope.go`, `internal/config/lifted.go`, `internal/config/retired.go`, `internal/settings/registry.go`, `internal/settings/meta_layer.go`, `schemas/project-repos.schema.json`, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden`, `internal/config/craft_effort_ignored_test.go` (new).
- Acceptance: `TestLayerAndRepoCraftEffortIgnored` (a layer's and a repository's effort, default branch included, bootstraps with one note and no effect); `TestLiftedKeysNameNoEffort`; the registry and schema tests pass.
- Command: `go test ./internal/config/ ./internal/settings/ ./schemas/ -count=1`; `go test ./internal/cli/ -run 'TestSettings|TestWriterGaps' -count=1`.
- Red step: `TestLayerAndRepoCraftEffortIgnored` fails: C1 lifts the key and ends the run.
- Depends on: C1.
- Commit: `refactor(config): craft effort is the node's, not a layer's (R1, D4643)`.
- Reviewer tier: opus with an independent review (a lifted key and the run-ending rule change).

### P1: the node's crafts and engines read an effort (new 2026-12-21, approved by the owner 2026-12-21)

- Change: `effort` is a known member of a craft in the node: `config.Craft.Effort` (C1) already makes the strict decodes of `crafts` and `engines` accept it, so this task adds what is missing. `ValidateCrafts` holds a top-level craft's effort to `config.Efforts`; the writer's strict read (`DecodeStrict`) refuses a bad engine value while `Decode` drops it (D4645); unknown keys are refused where they were; no top-level key and no `Version` move. **Version question, answered from the code** (D4644): an older reader refuses a node whose top-level `crafts` carries an effort (`DisallowUnknownFields` on every read, `policy.go`) and silently ignores an engine craft's (`engines` is strict for writers only), so by "Unknown is not older" and "A writer never judges a reader's release" there is no bump and no `*Since` gate, and the rollout order is T7's. A test models the older reader with a copy of the previous `Craft` struct under `DisallowUnknownFields`. No credentials-service logic changes (`internal/credsvc/pool.go` resolves access from `p.Crafts`); a test pins that it serves a node whose crafts carry effort.
- Files: `internal/config/craft.go`, `internal/projectpolicy/policy.go`, `internal/projectpolicy/craft_effort_test.go` (new), `internal/credsvc/pool_effort_test.go` (new).
- Acceptance: `TestNodeCraftsDecodeEffort`, `TestNodeCraftsRefuseBadEffort`, `TestNodeEngineEffortReadByLenientReader`, `TestNodeEngineBadEffortRefusedByWriter`, `TestOlderReaderRefusesNodeEffort`, `TestCredsvcServesNodeWithCraftEffort`; the node's version stays `Version`.
- Command: `go test ./internal/config/ ./internal/projectpolicy/ ./internal/credsvc/ -run 'Effort|Crafts' -count=1`.
- Red step: `TestNodeCraftsRefuseBadEffort` fails: a bad value decodes.
- Depends on: C1.
- Commit: `feat(projectpolicy): the node's crafts carry a validated effort (P1, D4644, D4645)`.
- Reviewer tier: **security-reviewer (Opus), independent**: it changes what the credentials service's node decode and its fail-closed read accept.

### T1: effort resolves per craft

- Landing (2026-12-21): T1 as built (`feat/craft-effort-t1`) lands unchanged. It resolves effort across whatever layers `craft.Resolve` is given; that the repository's layer carries none is T4's `craftLayers`, and the resolver's layer fixtures stay valid unit tests. Its hold lifts when the owner says so.

- Change: `craft.Effective` gains `Effort` and `EffortFrom`; `craft.Resolve` answers effort as a third half, narrowest layer first, inheriting through `CraftParent` (D4635). `craft.EffortFor(crafts, stage)` mirrors `ModelFor`. `engine.Resolve` carries an engine's effort over the layers'; `lineupOf` merges a child's craft with its parent's field by field, so an effort-only craft keeps the parent's model, and with none the layers' (D4633).
- Files: `internal/craft/resolve.go`, `internal/craft/model.go`, `internal/engine/resolve.go`, `internal/craft/effort_test.go` (new), `internal/engine/resolve_test.go`.
- Acceptance: with no engine, review inherits the coder's effort and security-review the senior's, and a layer's own effort beats the inherited one; with an engine, its lineup (its own inheritance included) beats every layer, as its model does (D4635); a child engine's `coder: {effort: high}` keeps its parent's coder model; `EffortFrom` names the layer, the parent craft or the engine.
- Command: `go test ./internal/craft/ ./internal/engine/ -run 'Effort|Lineup' -count=1`.
- Red step: `TestReviewInheritsCoderEffort` fails while Resolve has no effort half.
- Depends on: C1 (the field).
- Commit: `feat(craft): resolve effort per craft, engine first (T1, D4633, D4635)`.
- Reviewer tier: standard.

### T2: validation

- Change: in `internal/config/craft_effort.go` (new), called from the existing validators: the local config's `crafts` and `engines.<e>.crafts` **accept** an `effort` (D4643; the refusal D4641 had is gone); an effort outside `config.Efforts` is refused; an effort on a craft or engine craft whose own model is provider-served is refused with D725's sentence; an effort on a model that takes none is a warning, as `effortIgnored` gives a level today; `ValidateEngines` accepts a craft with effort and no model and refuses one with neither (D4633).
- Files: `internal/config/craft_effort.go` (new), `internal/config/engines_validate.go`, `internal/config/validate.go`, `internal/config/craft_effort_test.go` (new), `internal/config/engines_validate_test.go`.
- Acceptance: the refusals (bad value, provider-served model, neither model nor effort), the warning and `TestLocalCraftsAcceptEffort` (top-level and engine crafts), each at the key's own path. `TestLocalCraftsRefuseEffort` is gone. **Changed 2026-12-21, not approved.**
- Command: `go test ./internal/config/ -run 'CraftEffort|Engine' -count=1`.
- Red step: `TestEngineCraftEffortWithoutModelAccepted` fails on today's "names no model".
- Depends on: C1 (the field).
- Commit: `feat(config): validate a craft's effort (T2, D4633, D4636)`.
- Reviewer tier: standard.

### T7: update moves level effort into the local crafts and publishes it to the node, once the images and the credentials service are current

- Change (**changed 2026-12-21, approved by the owner 2026-12-21**): in update's layer stage (`init_layer_stage.go`, which runs after the catalog stage's eager rebuild of every image the release behind built, D3446): move `defaults.agent.levels.lN.effort` from the local layer file and the published layer into the local config's `crafts.<craft>.effort` (D4643; the node is what carries it, and no released layer ever held a craft effort, so none is moved out of one) (l1 → review, l2 → senior-review, l3 → security-review), removing the level key, one line each; a craft that already has an effort keeps it and the line says the level's was dropped (D4639). Where the effort was the only key of a level block, one line names the level and that it now follows the rigor mode, with how to turn it back on (D4642). When a catalog image is still known to predate the release after the rebuild (`catalogStaleSet`: a failed build, a recreation deferred while runs use the registry), the node is published without effort, the local config keeps it, and one line names why; a later update publishes it (D4640). The hold is D4644's, extended to the credentials service: `update`'s policy stage runs before the credentials stage, so the policy stage publishes no effort and a new stage after the catalog and credentials stages publishes it once both conditions hold (U5: the signal for the credentials service is named by this task's agent). An image whose release is unknown (a custom base) is not older: it warns and does not hold. The hold lives in `publishedCrafts` and `publishedEngines` (`project_cmd.go`), which every node publish shares, so `project policy publish` and `config publish` cannot publish a held effort either.
- Files: `internal/cli/update_effort_migrate.go` (new), `internal/cli/update_effort_publish_stage.go` (new), `internal/cli/init_stages.go`, `internal/cli/init_layer_stage.go`, `internal/cli/project_cmd.go`, `internal/cli/update_effort_migrate_test.go` (new, labelled), `internal/cli/update_in_flight_test.go`.
- Acceptance: `TestUpdateMovesLevelEffortToCrafts`, `TestUpdateLevelEffortCraftAlreadySet`, `TestUpdateLevelEffortIdempotent`, `TestUpdateConvergesFromLevelEffort`, `TestUpdateHoldsEffortWhileAnImageIsOld`, `TestUpdateHoldSurvivesASecondUpdate`, `TestPolicyPublishHoldsEffortWhileAnImageIsOld`, `TestEffortPublishedAfterCredentialsStage`, `TestUpdateCustomBaseDoesNotHold`, `TestUpdateLevelTurnedOnByEffortFollowsMode`; `TestUpdateLeavesARunInFlightRunning` passes, extended with a migrated effort.
- Command: `go test ./internal/cli/ -run 'TestUpdate.*Effort|TestUpdateConverges|TestUpdateLeavesARunInFlightRunning|TestUpdateLevelTurnedOn' -count=1`.
- Red step: `TestUpdateMovesLevelEffortToCrafts` fails: the level key survives.
- Depends on: C1 (the field it writes), P1 (the node reads it), T5b (the publisher it holds).
- Commit: `feat(update): move review-level effort into crafts and publish it once readers are current (T7, D4639, D4640, D4642, D4644)`.
- Reviewer tier: opus (update is the whole upgrade).
### T4: the runner gives every stage its craft's effort

- Change: `reviewEffort` becomes `stageEffort`: `craft.EffortFor(r.crafts, stage)` for every stage (coder, reviews, triage, merge judge; triage, which runs no effort today, takes senior-review's, D4637), then `agent.EffortVars` as today. `reviewFacts` and `artifactReviewEffort` read the same answer, so `ReviewSummary.Effort` and the artifact's `reviewer.effort` keep their meaning; the run writes `Record.StageEfforts`. The stale "Nothing calls it yet" comment on `EffortVars` goes. **Changed 2026-12-21, approved by the owner 2026-12-21:** `craftLayers` (`poolchoice.go`) clears `Effort` from the repository's layer (`cfg.Agent.Crafts`, which holds the repo file and the project layer merged), so effort reaches `craft.Resolve` from the engine and the node's `crafts` only (D4643, F24); `TestRepoLayerEffortNeverReachesAStage`.
- Files: `internal/runner/runner.go`, `internal/runner/poolchoice.go`, `internal/runner/craftmodel.go`, `internal/runner/reviewartifact.go`, `internal/agent/env.go`, `internal/runner/stageeffort_test.go` (new), `internal/runner/levels_test.go`, `internal/runner/reviewartifact_test.go`.
- Acceptance: an engine with `coder: {effort: high}` sets `CLAUDE_CODE_EFFORT_LEVEL=high` on implement and fix and records it; with no effort nothing is set; a provider stage gets none and records none; review effort comes from the craft; `TestTriageTakesSeniorEffort`.
- Command: `go test -race ./internal/runner/ -run 'StageEffort|TestNoEffortSetsNoVariable|TestInheritedEffortDroppedOnProviderStage|TestReviewSummaryEffortFromCraft|TestReviewArtifactEffortFromCraft' -count=1`.
- Red step: `TestCoderStageGetsCraftEffort` fails: today a non-review stage gets nothing.
- Depends on: C1 (record field), R1 (the layer's effort is ignored by then), T1 (`EffortFor`; a contract for one function would be nearly T1 itself).
- Commit: `feat(runner): every stage runs at its craft's effort (T4, D4637)`.
- Reviewer tier: opus (the agent's environment).

### T5: the writers

- Change: `fugaro engines set --effort CRAFT=EFFORT` (repeatable); `fugaro models use crafts.<craft>.effort <value>` writes the local config's key (D4643), and `agent.crafts.<craft>.effort` at `--layer project` or `--layer repo` is refused with one line naming it (**changed 2026-12-21, approved by the owner 2026-12-21**); `fugaro craft ls` prints effort and where it came from (text and `--json`). Regenerate `website/content/cli-reference.md`.
- Files: `internal/cli/engines_set.go`, `internal/cli/models_use.go`, `internal/cli/writers_models_use.go`, `internal/cli/craft.go`, `internal/cli/craft_effort_test.go` (new, labelled), `website/content/cli-reference.md`.
- Acceptance: each write lands at the key D4638 names and nothing else in the file changes; `craft ls --json` validates against `craft-ls.schema.json`.
- Command: `go test ./internal/cli/ -run 'TestEngines|TestModelsUse|TestCraft|TestWriter' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Red step: `TestEnginesSetEffort` fails on an unknown flag.
- Depends on: C1 (fields), R1 (the rows its writer declares), T1 (`craft ls` prints the resolved effort).
- Commit: `feat(cli): set and show a craft's effort (T5, D4638)`.
- Reviewer tier: standard.


### T5b: the node carries it; runs show prints it

- Change (**changed 2026-12-21, approved by the owner 2026-12-21**): `publishedCrafts` and `publishedEngines` (`internal/cli/project_cmd.go`) carry a craft's `Effort` to the node, merged field by field with the node's own as model and access are (D4643, D4641 amended); the hold of D4644 is T7's; `fugaro runs show --json` gains `stage_efforts` from the record (adding a field), and `schemas/runs-show.schema.json` with it.
- Files: `internal/cli/project_cmd.go`, `internal/cli/runs_show.go`, `schemas/runs-show.schema.json`, `internal/cli/craft_effort_publish_test.go` (new, labelled).
- Acceptance: `TestPublishedCraftsCarryEffort`, `TestPublishedEnginesCarryEffort`; `TestRunsShowStageEfforts`; the schema test passes.
- Command: `go test ./internal/cli/ -run 'TestPublishedCrafts|TestPublishedEngines|TestRunsShow' -count=1`; `go test ./schemas/ -count=1`.
- Red step: `TestPublishedCraftsCarryEffort` fails: the local effort is not merged over the node's.
- Depends on: C1 (the fields).
- Commit: `feat(cli): the node carries effort; runs show prints stage efforts (T5b, D4643, D4637)`.
- Reviewer tier: opus with an independent review (the node the credentials service reads).
### T6: `--review-levels` refuses effort

- Change: `fugaro run --review-levels` refuses an `effort` key with one line naming `agent.crafts.<craft>.effort`; no launcher writes `review_levels.effort`; the task stays version 1 (D4631). The `--review-levels` help in `run.go` drops the key (the plugin's `launch.md` never named it); regenerate `website/content/cli-reference.md`.
- Files: `internal/cli/run.go`, `internal/cli/run_review_levels_effort_test.go` (new, labelled), `internal/cli/run_review_test.go` (its effort cases), `website/content/cli-reference.md`.
- Acceptance: `TestReviewLevelsEffortRefused`; `TestTaskStaysVersion1` (a guard that passes today and must keep passing).
- Command: `go test ./internal/cli/ -run 'TestReviewLevels|TestTaskStaysVersion1|Docs' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Red step: `TestReviewLevelsEffortRefused` fails: today effort is accepted.
- Depends on: T5 (`website/content/cli-reference.md`, one file).
- Commit: `feat(run): --review-levels takes no effort (T6, D4631)`.
- Reviewer tier: standard.

### T3a: config stops honouring level effort

- Change: `config.LevelSetting` keeps accepting an `effort` key, in YAML and in `UnmarshalJSON`, and honours it nowhere (a queued task, an old layer and a repo file still parse). `config.Levels` stops resolving and validating it (`ResolvedLevel.Effort` stays, always empty, until T3d); `writesLevel`, `writesAKey` and the skew gate's `levelsBlockAsk` (`recipes_skew.go`) stop counting it, so a block with only an effort leaves the level to the rigor mode (D4642) and asks for no levels. A repository's `agent.levels.lN.effort` is dropped with one note naming the craft key (and, for an effort-only block, that the level follows the mode), never refused, on any branch, in the `dropIgnoredKeys` shape (D4634), extended from workflows to the levels.
- Files: `internal/config/levelsetting.go`, `internal/config/levels.go`, `internal/config/resolve.go`, `internal/config/retired.go`, `internal/cli/recipes_skew.go`, `internal/config/level_effort_ignored_test.go` (new), `internal/runner/queued_task_effort_test.go` (new).
- Acceptance: `TestRepoLevelEffortIgnoredNotRefused` (default branch and branch), `TestEffortOnlyLevelFollowsMode`, `TestQueuedTaskWithLevelEffortRuns` (a v1 task with `review_levels.l2.effort` and a layer with `defaults.agent.levels.l2.effort` bootstrap in the runner), the note under 140 characters.
- Command: `go test ./internal/config/ -run 'Level|Retired|Ignored|Resolve' -count=1`; `go test ./internal/runner/ -run TestQueuedTaskWithLevelEffortRuns -count=1`.
- Red step: `TestRepoLevelEffortIgnoredNotRefused` fails: today the value is honoured.
- Depends on: T4 (on `main` between the two, review effort would come from neither the level nor the craft).
- Commit: `refactor(config): review levels no longer carry effort (T3a, D4630, D4634, D4642)`.
- Reviewer tier: standard.
### T3b: the tighten rule's effort branch goes

- Change: the effort branch of `tightenRule`/`nodeRank` in `internal/config/tighten.go` and its copy in `internal/lift/tighten.go` go; the level `effort` property in `schemas/fugaro.schema.json` and `schemas/project-repos.schema.json` is described as accepted and ignored (T3a still reads it).
- Files: `internal/config/tighten.go`, `internal/lift/tighten.go`, `schemas/fugaro.schema.json`, `schemas/project-repos.schema.json`, `internal/config/tighten_test.go`, `internal/lift/tighten_test.go`.
- Acceptance: no tighten rule names effort; the schema tests pass.
- Command: `go test ./internal/config/ ./internal/lift/ ./schemas/ -run 'Tighten|Schema' -count=1`.
- Red step: `TestTightenHasNoEffortRule` fails while the branch exists.
- Depends on: T3a (the level effort is no longer honoured), R1 (`project-repos.schema.json`: C1's craft effort properties go first).
- Commit: `refactor(config): effort is no tighten-only key (T3b, D4632)`.
- Reviewer tier: standard.

### T3c: scope and settings rows say the level effort is ignored

- Change: `LevelSetting` still decodes `effort` (T3a), so the registry's reflection test still walks `agent.levels.lN.effort` and `layer.defaults.agent.levels.lN.effort`: their scope and settings rows stay, marked ignored (the `Scopes.Retired` shape) with the craft key named, rather than deleted; regenerate `writer_gaps.golden`.
- Files: `internal/config/scope.go`, `internal/settings/registry.go`, `internal/settings/meta_agent.go`, `internal/settings/meta_layer.go`, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden`.
- Acceptance: `fugaro settings agent.levels.l2.effort` says the key is ignored and names `agent.crafts.senior-review.effort`; the registry and schema tests pass.
- Command: `go test ./internal/config/ ./internal/settings/ ./schemas/ -count=1`; `go test ./internal/cli/ -run 'TestSettings|TestWriterGaps' -count=1`.
- Red step: `TestSettingsLevelEffortIgnored` fails: today the row describes a live key.
- Depends on: T3a (the keys it marks), T3d (the writers `writers_models_use.go` declares for those rows go first), R1 (the same files).
- Commit: `refactor(settings): level effort rows say ignored (T3c)`.
- Reviewer tier: standard.
### T3d: the resolved field goes

- Change: `config.ResolvedLevel.Effort` goes, with its readers: the level-effort branch of `models use` (now refused naming the craft key) and its writers in `writers_models_use.go`.
- Files: `internal/config/levels.go`, `internal/cli/models_use.go`, `internal/cli/writers_models_use.go`, `internal/cli/models_use_test.go`.
- Acceptance: `go build ./...` with the field gone; `fugaro models use agent.levels.l2.effort high` is refused naming `agent.crafts.senior-review.effort`.
- Command: `go build ./... && go vet ./...`; `go test ./internal/cli/ -run 'TestModelsUse|TestWriterGaps' -count=1`.
- Red step: `TestModelsUseLevelEffortRefused` fails: today the write lands.
- Depends on: T3a (`levels.go`), T5 (`models_use.go`, `writers_models_use.go`), T4 (the runner's readers are gone).
- Commit: `refactor(config): ResolvedLevel loses effort (T3d)`.
- Reviewer tier: standard.

### I1: end to end

- Change: one test from `engines set --effort` to the coder stage's environment and `stage_efforts`, and from a migrated layer to the review stage's.
- Files: `internal/cli/craft_effort_e2e_test.go` (new, labelled).
- Acceptance: `TestCraftEffortEndToEnd` passes.
- Command: `go test ./internal/cli/ -run TestCraftEffortEndToEnd -count=1`.
- Depends on: T4, T5, T7 (what it asserts).
- Commit: `test: craft effort end to end (I1)`.
- Reviewer tier: standard.

### D1: docs and the owner check

- Change: `docs/multi-model.md` (a new "Effort is a craft's" section beside "How the pinned Claude Code takes an effort setting") says effort is a craft's; any docs test pinning a level-effort sentence moves with it (both places); the release notes' `### For operators` is "run `fugaro update`" and what it prints (T7's lines, the hold), and the notes say triage now runs at senior-review's effort (D4637); Check 1460 joins `docs/gcp-live-checklist.md`.
- Files: `docs/multi-model.md`, `docs/gcp-live-checklist.md`, `docs/releases/vX.Y.Z.md`.
- Acceptance: `go test ./internal/cli/ -run Docs -count=1` passes.
- Depends on: T3b, T3c, T3d, T5b, T6, I1 (what the docs describe).
- Commit: `docs: effort is a craft's (D1, Check 1460)`.
- Reviewer tier: standard.
- Owner-run: Check 1460 (reconciliation), after the release.

### E1: a checkout's effort is ignored (new 2026-12-22, approved by the owner 2026-12-22)

- Change: owner ruling "ignore it, node only": a checkout's `.claude/settings.json` `effortLevel` and `env.CLAUDE_CODE_EFFORT_LEVEL` never steer a stage. `applyStageEffort` pins a Claude stage with no craft effort to `CLAUDE_CODE_EFFORT_LEVEL=auto` (`agent.NoEffortVars`: no effort is sent), a provider stage still gets none. Measured on Claude Code 2.1.354: the variable beats the checkout's `effortLevel`, but the checkout's `env` block beats the process variable, and only the managed settings outrank it. The runner writes the pins there only with the gateway on and no stage account serving the stage (`agentenv.go`), so only then does the pin keep both out; a local run without them can still be steered by a checkout's `env` block.
- Files: `internal/runner/runner.go`, `internal/agent/env.go`, `internal/runner/stageeffort_test.go`.
- Acceptance: `TestNoEffortPinsAuto`, `TestCheckoutEffortNeverReachesAStage`.
- Command: `go test ./internal/agent ./internal/runner -run 'StageEffort|EffortVars|TestNoEffortPinsAuto|TestCheckoutEffortNeverReachesAStage' -count=1`.
- Depends on: T4 (the stage's effort), D1 (the docs already say a checkout's effort does not apply).
- Commit: `fix(runner): a checkout's effort cannot steer a stage (E1)`.
- Reviewer tier: opus (the agent's environment).

## Parallel execution

Levels:

- 0: C1
- 1: T1, T2, P1, R1, T5b
- 2: T4, T5, T7
- 3: T3a, T6, I1
- 4: T3b, T3d
- 5: T3c
- 6: D1
- 7: E1

Critical path: C1 → T1 → T4 → T3a → T3d → T3c → D1 (7 tasks; C1 → R1 → T4 is as long, so the tool prints that one).

Edges kept, with their reasons: C1 → T1, T2, T7, T4, T5 (the fields); T1 → T4, T5 (`craft.EffortFor` and the resolved effort are T1's behaviour; a contract would be nearly T1); T4 → T3a (keeps review effort working on `main` between the two); T3a → T3b, T3c, T3d (the retirement they follow); T3d → T3c (the writers of the rows go first); T4 → T3d (the runner's readers go first); T5 → T3d and T5 → T6 (one file each); C1 → T3b, T3c (the same files); C1 → T5b (the fields); T4, T5, T7 → I1; T3b, T3c, T3d, T5b, T6, I1 → D1; T4, D1 → E1 (added 2026-12-22: the stage's effort, and the docs that already state the rule). Added 2026-12-21: C1 → R1, P1 (what they remove or read); R1 → T4, T5, T3b, T3c, D1 (the files and the ignored rule they build on); P1 → T7, D1 (the node reads effort before update publishes one); T5b → T7 (the publisher T7 holds, `project_cmd.go`).

Contract-first pass: on (`planning.decoupling` true); it broke no edge. C1 is an ordinary first task, not a contract: every task needs its fields as real code, and it is small. Considered and declined: a contract for `craft.EffortFor` so T4 could run beside T1 (the stub would be the function).

## Shared files

| File | Writers, by level |
| --- | --- |
| `schemas/project-repos.schema.json` | C1 (0), R1 (1), T3b (4), with an edge |
| `internal/config/scope.go`, `internal/settings/registry.go`, `internal/settings/meta_layer.go`, `schemas/settings.schema.json` | C1 (0), R1 (1), T3c (5), with an edge |
| `internal/cli/project_cmd.go` | T5b (1), T7 (2), with an edge |
| `internal/config/craft.go` | C1 (0), P1 (1), with an edge |
| `internal/config/levels.go` | T3a (3), T3d (4), with an edge |
| `internal/cli/models_use.go`, `internal/cli/writers_models_use.go` | T5 (2), T3d (4), with an edge |
| `website/content/cli-reference.md` | T5 (2), T6 (3), with an edge |

No level holds two writers of one file.

## Graph read

`fugaro plan graph --plan docs/craft-effort/implementation-plan.md` (0.44.0) reads the graph without a refusal: 14 tasks in 7 levels (before the 2026-12-21 amendment, which adds R1 and P1 at level 1 and leaves the critical path unchanged; I re-read it with the same command: 16 tasks, 7 levels), critical path C1 → T1 → T4 → T3a → T3d → T3c → D1, bottleneck C1, no edge broken. This build printed no estimate line, so the plan quotes none; an estimate would be informational and reserve no budget.

## Checks

Check 1460 (owner, live): an engine's coder effort, published to the node, reaches the implement stage and the record.

## Considered and declined

- Keeping the task's per-run effort (D4631).
- A repository tighten-only effort (D4632).
- A task format version 2 (D4631 as amended: a bump would fence every older image).
- Lifting the level effort key (D4634 as amended: it would end the runs of every repository still carrying it).
- Two releases, or a launch gate on the image's release as `SetsMergeJudgeCraft`/`mergeJudgeSince` do for the merge judge (`internal/config/layer.go`) (D4640: the owner chose that `update` makes the images current instead).
- A lenient reader of the policy node's crafts (review round 1's T8, withdrawn after round 2): that reader fails closed on purpose. Still declined after D4643 made the node carry effort: D4644 orders the rollout instead.
- A node version bump or a `*Since` gate for effort (D4644): an older reader refuses loudly or skips only a setting.
- Effort for the background model (out of scope, spec).
