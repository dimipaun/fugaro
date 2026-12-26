# Implementation plan: an engine has one home

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented. All 8 tasks were approved by the owner on 2026-12-25**, to be built by local agents on `integration/0.50.0`.

Answers that shaped it (owner, 2026-12-25): the home is `<project>.yaml` (D5090, asked twice); an agent's session is refused up front (D5091); `update` moves the repos file's keys whenever it finds them, with no marker (D5092, the second answer); D5103 confirmed.

## Conventions

- `CLAUDE.md`: targeted tests only, hermetic tests, no secret-shaped literal, comments say why, laconic messages, `fugaro update` is the whole upgrade and is safe with runs in flight.
- `.claude/rules/tests.md`: every new or changed `_test.go` in `internal/cli` carries its `//fugaro:labels`.
- Always: the red step first; `go build ./... && gofmt -l . && go vet ./...` before the commit.
- Ask first: a new dependency, a node version bump, a new confirmation step.
- Never: a `.github/workflows` edit, a live cloud action, an owner-run check.

## Global constraints and review focus

- One source: the publish reads engines from the local config only. No task adds a read of the repos file into the publish.
- No node version bump and no `*Since` gate: the node's shape does not change.
- `update` asks nothing and waits for no run (F16).
- A reader never refuses a repos file for the retired keys (D5097).
- A refusal line is at most 140 characters (D5093).
- Not tested by any single task, pinned by E1: a second `update` after the move writes nothing.

## Slices

1. **The engine works** (T1, T2, T6): a CLI-set engine reaches the node, and the messages name the right key. Useful alone.
2. **The installation converges** (T3, T4): what 0.44.0 to 0.48.0 wrote to the repos file moves, then the keys are retired.
3. **Said and proven** (T5, CK1, E1).

## Tasks

### T1: the writers write `<project>.yaml`
- Acceptance: `engines set`, `rm` and `use` edit only the local config (`engines.NAME`, `engine`), each as one `applySettingsEdit` edit holding models, efforts, description, extends and strength together; every check runs before the write. In an agent's session each checks the session mark first, before any file or cloud read (`enginesCopyFromNode` included), writes nothing, exits non-zero and prints one line of at most 140 characters, also when the edit would change nothing (D5091, D5093). `--ask`, the managed step and the layer gate are gone from the three (D5094). `set` with `--craft` or `--extends` replaces the engine whole, efforts included (D5099). `rm`'s pointer check and `enginesCopyFromNode` read and write the local config. After `engines set deep --craft coder=M --effort coder=high` and `project policy publish` the node's `deep` holds the model and the effort.
- Files: `internal/cli/engines_set.go`, `internal/cli/engines_use.go`, `internal/cli/engines_write_test.go`, `internal/cli/engines_strength_test.go`, `internal/cli/craft_effort_test.go`, `internal/cli/craft_effort_e2e_test.go`, `internal/cli/engines_end_to_end_test.go`, `internal/cli/noprompt_harness_test.go` (`closedStdinEnginesSeed` seeds the repos file), `scripts/live-checks/lib/fugaro-surface.tsv` (lists `--ask` for the three), `website/content/cli-reference.md` (rendered from the help). Ten: the test files and the surface list pin the writers and cannot land apart. `TestCraftEffortEndToEnd` and `TestEnginesSetEffort` take a model no provider of the fixture serves, with a routing entry for it added to the fixture's table (F20). T1 leaves the layer-`access` assertion of `engines_end_to_end_test.go` alone; T4 owns that change.
- Reuses: `settingsAimedLocalFile`, `refuseSharedWrite`, `settingsReadDocument`, `applySettingsEdit` as `craftEffortWrite` uses them (`internal/cli/models_use.go`); `settingsEditConditions` for the session mark; `settingsReparse` for the read-back (already allow-listed in `agentview_sources_test.go`, so T1 adds no entry there); `yamledit.SetScalar`, `RemoveKey`, `UpsertSeqItemByKey`; `rigorMemberAdd`.
- Interfaces: consumes nothing; produces the local keys T3 merges into and E1 drives.
- Tests: `TestEnginesSetWritesTheLocalConfig` (renamed from `...WritesTheLayer`), `TestEnginesRm*`, `TestEnginesUseRepoAndArea`, `TestEnginesSetStrength*`, `TestEnginesSetEffort`, `TestCraftEffortEndToEnd` (gains the model assertion), new `TestEnginesRefuseAnAgentSessionWhole` (set with `--craft` and `--effort`, a bare `--strength`, a no-change set, rm and use: both files unchanged, one line, at most 140 characters), `TestCraftEffortWritesRefuseACodingAgentSession`, the closed-stdin harness rows for the three commands, `TestLiveCheckCLISurface`.
- Command: `go test ./internal/cli/ -run 'TestEngines|TestCraftEffort|ClosedStdin|Docs' -count=1 && go test ./scripts -run TestLiveCheckCLISurface -count=1`
- Red step: the model assertion in `TestCraftEffortEndToEnd` fails on `main` (F2); `TestEnginesRefuseAnAgentSessionWhole` fails because the repos file is written.
- Depends on: none.
- Commit: `fix(engines): set, rm and use write the local config (D5090, D5091)`
- Reviewer tier: opus, independent review (a write fence).

### T2: an engine the hold empties is published when the hold lifts
- Acceptance: under an effort hold, `publishedEngines` leaves out an engine that holds only efforts when the node has none of that name, and `policyConfigDrift` reports no `engines` row for it; `effortsOnto` adds such an engine when the effort stage publishes, so one `update` at a terminal ends with it on the node with its efforts; under `--json` the stage skips it as a loosening and says so (D5095, F23).
- Files: `internal/cli/project_cmd.go`, `internal/cli/update_effort_publish_stage.go`, `internal/cli/update_engines_test.go`.
- Reuses: `withoutEngineEffort`, `effortHeld`, `effortsOnto`, `publishedEnginesCatalog`.
- Interfaces: none.
- Tests: new `TestUpdateHeldEffortOnlyEngineIsNoDrift`: a local config with an effort-only engine, no hold decided, `fakeTerminal`; one `update` returns no "still does not carry" error and the node holds the engine and its effort after the effort stage; a second `update` writes no policy.
- Command: `go test ./internal/cli/ -run 'TestUpdateHeldEffortOnlyEngineIsNoDrift|TestPublishEngines|TestPublishWithoutEnginesUnchanged|TestUpdatePublishingEngines|TestUpdateHoldsEffort|TestEffortHeld' -count=1`
- Red step: the new test fails on `main` with `engines differs` (#6790).
- Depends on: none.
- Commit: `fix(update): an effort-only engine under the hold is not drift (D5095)`
- Reviewer tier: opus (the policy publish path).

### T3: `update` moves the repos file's engines
- Acceptance: a new stage, registered in `internal/initflow` beside the model-prices stage (it needs the Repository stage; the policy stage needs it), under both doors. When this machine's repos file holds `defaults.engines` or `defaults.engine` it reads them raw, merges them into `engines` and `engine` by D5098, writes the local config, cuts both keys from the repos file, reloads the run's config and drops the cached plans of the policy stage and the layer stage. With no local repos file it reads the published layer instead, as `layerPlan.effortAnswer` does, and the layer stage's seed then carries neither key, so one `update` converges (F22). When it seeds from the published layer it writes those bytes minus the two keys as the local repos file, which the layer stage then publishes; `init_layer_stage.go` is not edited. A provider-served model's local effort is dropped and named (D5101); an engine with an unrouted model stays behind with its dependents and is named (D5102). Where the only drift is what the stage moved, the policy stage publishes past a stale `policy_generation` (D5103). Every printed line is at most 140 characters. It prints one line per engine and per pick moved, one per value that lost to the local or the published project file (D5098, per member), one per effort or `access` it did not move, and one line naming each pick that now applies (D5096). With neither key it does nothing and prints nothing. In an agent's session it moves nothing and prints one line (D5100). A file that will not parse, or merged bytes `localcfg.Parse` refuses, moves nothing and the stage warns with the real cause without failing; what the layer stage then does with such a file is its own and unchanged.
- Files: `internal/cli/update_engines_move.go` (new), `internal/cli/update_engines_move_test.go` (new), `internal/cli/init_stages.go`, `internal/initflow/stage.go`, `internal/initflow/groups.go`, `internal/initflow/loop_test.go`, `internal/cli/setup_refusals_test.go`, `internal/cli/testdata/setup_events.golden.ndjson`, `console/test/support/newOpAnswers.ts`, `docs/design/update-in-flight.md`, `internal/cli/update_in_flight_test.go`, `internal/cli/init_policy_migrate.go` (`publishPlanFor`, D5103), `internal/cli/agentview_sources_test.go` (the allow-list entries of its reads). Thirteen: a new stage forces eight of them, as `db9e716836` shows.
- Reuses: `modelPricesStage` and `renameModelPriceKeys` (`internal/cli/update_model_prices.go`) for a local-file rewrite and reload inside `update`; `readFileGrades`' raw read and `cutKey` (`update_grades_migrate.go`); `policyMigrateStage.forget` and `layerStage.forget`, as `reposMoveStage` calls them; `localcfg.ReposFile`; `localcfg.Parse`; `EngineRoutingProblems` with `modelRoutingForPublish` and `routingForPublish`; `publishProjectOnce`'s bucket read for D5098; `migratesTheNodesOwnMap` as D5103's shape.
- Interfaces: consumes the local keys' shape (already `localcfg.Config.Engines`, `.Engine`); produces nothing new.
- Tests: `TestUpdateMovesReposFileEngines` (the 0.48.0 state: efforts local and already in the bucket's project file, models and a pick in the repos file; after one `update` the node carries models and pick and the repos file holds neither key), `TestUpdateEngineMoveLocalWins`, `TestUpdateEngineMoveYieldsToThePublishedProjectFile` (F19: no merge conflict), `TestUpdateEngineMoveBadFileMovesNothing`, `TestUpdateEngineMoveSkipsAnAgentSession`, `TestUpdateEngineMoveDropsAProviderEffort`, `TestUpdateEngineMoveLeavesAnUnroutedEngine` (two engines on one unrouted model; `update` still succeeds), `TestUpdateEngineMovePublishesPastAStaleGeneration`, `TestUpdateEngineMoveWithNoLocalReposFile` (a second `update` writes nothing), `TestRefusalMatrixListsEveryStageTheCLIRegisters`, the initflow loop test, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateMovesReposFileEngines|TestUpdateEngineMove|TestRefusalMatrix|SetupEvents|TestEveryStageReadGoesThroughTheLoader|TestConfigReadsGoThroughTheSeam|Docs|TestUpdateLeavesARunInFlightRunning$' -count=1 && go test ./internal/initflow/ -count=1`
- Red step: `TestUpdateMovesReposFileEngines` fails on `main`: the node carries no model.
- Depends on: none.
- Commit: `feat(update): move the repos file's engines into the local config (D5092)`
- Reviewer tier: opus, independent review (what reaches the policy node, and D854's refusal).

### T4: the repos file's engine keys are retired
- Acceptance: `ParseProjectRepos` cuts `defaults.engines` and `defaults.engine` from the tree before the decode and returns one `IgnoredKeyNote` per block naming `engines` or `engine` in the local config; a broken leftover block refuses nothing. `LayerDefaults.Engines` and `.Engine`, the layer's `ValidateEngines` call, the `layer.defaults.engine*` registry rows with their metadata, scope rows, labels and schema entries are gone, and `settingsLayerDefaultsBlocks` lists neither. The local `engines.*` and `engine.*` rows name `fugaro engines` as their writer. `docs/repo-settings.md` says the two layer keys are retired and where engines live.
- Files: `internal/config/layer.go`, `internal/config/scope.go`, `internal/config/scope_test.go`, `internal/config/engines_test.go`, `internal/config/engines_validate_test.go`, `internal/config/resolve_test.go`, `internal/config/craft_effort_ignored_test.go`, `internal/config/craft_effort_validate_test.go`, `internal/config/craft_max_output_ignored_test.go`, `internal/runner/engine_internal_test.go`, `internal/settings/registry.go`, `internal/settings/meta_layer.go`, `internal/settings/registry_new_rows_test.go`, `internal/cli/writers_labels.go`, `internal/cli/testdata/writer_gaps.golden`, `internal/cli/settings_set.go`, `internal/cli/docs_config_management_test.go` (`cfmRegistryRows`), `docs/config-management/README.md`, `docs/config-management/reconciliation.md`, `schemas/project-repos.schema.json`, `schemas/settings.schema.json`, `docs/repo-settings.md`, `internal/cli/docs_engines_test.go`, `internal/cli/engines_end_to_end_test.go` (its assertion that the layer refuses an engine's `access`: the layer now drops the block), `internal/cli/settings_read.go` (`settingsOwnerCommands`), `internal/settings/registry_test.go` (the family list of `TestRegistryOwnerNamesACommand`). Twenty-six: one type's removal and the registry's pinned count force all of them; none can land apart.
- Reuses: `dropEngineCraftKeys` and `IgnoredKeyNote` (`internal/config/layer.go`); `b49161d6f1` (craft-effort R1) is the same removal for effort.
- Interfaces: none.
- Tests: new `TestLayerDropsRetiredEngineBlocks` (a file with both blocks parses, two notes; a block that breaks a catalog rule still parses), `TestRegistryCoversEveryConfigField`, `TestEveryUnwrittenRowCarriesALabelAndAReason`, the config-management and scope docs tests, `TestDocsEnginesNamesTheCommands` (its repo-settings pin becomes the retired wording), the schema tests.
- Command: `go test ./internal/config/ ./internal/settings/ ./schemas/... -run 'Engines|LayerDrops|Scope|Registry|Schema|CraftEffort|CraftMaxOutput|Resolve' -count=1 && go test ./internal/runner/ -run Engine -count=1 && go test ./internal/cli/ -run 'TestEveryUnwrittenRow|TestWriterConformance|TestSettingsRowsNeverWrite|TestEngines|Docs' -count=1`
- Red step: `TestLayerDropsRetiredEngineBlocks` fails: a broken block is refused.
- Depends on: T1 (its writers are the last users of `LayerDefaults.Engines`, so the type cannot go before them; `engines_end_to_end_test.go` is T1's first); T6 (one file: `schemas/settings.schema.json` carries T6's lifted-row text).
- Commit: `refactor(config): the repos file carries no engines (D5097)`
- Reviewer tier: opus (the parse of a bucket document).

### T5: the docs name the one home
- Acceptance: `docs/multi-model.md`'s Engines section says `engines set` writes `engines.NAME` in `<project>.yaml`, that an agent's session is refused, and that `update` moves an older repos file's engines; `docs/engines/README.md` carries a dated amendment line pointing here; `docs/engines/wire.md` names `engines` in the local config where it said `defaults.engines`; a new docs test pins the three facts. `plugin/skills/working/reference/escalation.md` needs no edit (F24).
- Files: `docs/multi-model.md`, `docs/engines/README.md`, `docs/engines/wire.md`, `internal/cli/docs_engines_one_home_test.go` (new), `docs/rigor-modes/reconciliation.md` (its count of docs test files, 173 to 174).
- Reuses: `readDoc`, `flattenDoc` (`internal/cli` docs tests).
- Interfaces: none.
- Tests: new `TestDocsEnginesOneHome`; the other `Docs` tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestDocsEnginesOneHome` fails before the doc edit.
- Depends on: none.
- Commit: `docs(engines): an engine's home is the local config`
- Reviewer tier: standard.

### T6: the messages name the local key
- Acceptance: no message or help text names `defaults.engines` as where an engine is written or read: the two launch messages name `engines.NAME.crafts.CRAFT.model`, `resolveEngine`'s refusal names `engines` in the local config and `fugaro engines set`; the two `model_grades.*` entries carry `Home: "engines"` (the literal `TestLiftedRowsAreProjectOnly` reads) and a `Why` that names `fugaro engines set --strength`, with the schema's two descriptions following; the comments of the exemption rows in `root.go` and `report_exempt.go` name the local config (F13).
- Files: `internal/cli/claude_gate.go`, `internal/cli/recipes_skew.go`, `internal/cli/run_engine_test.go`, `internal/runner/engine.go`, `internal/config/lifted.go`, `internal/config/lifted_test.go` (`wantLifted`), `schemas/settings.schema.json` (the two `model_grades.*` descriptions), `scripts/live-checks/check-912-lift-refusal_test.sh`, `schemas/task.schema.json` and `schemas/result.schema.json` (descriptions that say `defaults.engines`), `internal/cli/root.go`, `internal/cli/report_exempt.go`. Twelve: text and its pinned copies.
- Reuses: none found (strings; searched `git grep 'defaults\.engines' -- internal scripts`).
- Interfaces: none.
- Tests: `TestEngineModelPassesTheLaunchChecks`, `TestLaunchMirrorsTheEngineWrite`, the runner's engine tests, `TestLiftedRowsAreProjectOnly` and the lifted-key tests, the schema tests, `go test ./scripts`.
- Command: `go test ./internal/cli/ -run 'TestEngineModelPassesTheLaunchChecks|TestLaunchMirrorsTheEngineWrite|Docs' -count=1 && go test ./internal/runner/ -run Engine -count=1 && go test ./internal/config/ ./internal/settings/ ./schemas/... -run 'Lifted|Schema' -count=1 && go test ./scripts -count=1`
- Red step: the changed pins in `run_engine_test.go` fail first.
- Depends on: none (the models these messages name are read from the local config today).
- Commit: `fix(cli): engine messages name the local key (F13)`
- Reviewer tier: standard.

### CK1: Check 1730 in the checklist
- Acceptance: `docs/gcp-live-checklist.md` holds Check 1730's row and section, marked owner-run and not run.
- Files: `docs/gcp-live-checklist.md`.
- Reuses: Check 1460's section as the shape.
- Interfaces: none.
- Tests: the checklist's docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (a document).
- Depends on: none.
- Commit: `docs(checklist): Check 1730, an engine reaches the node`
- Reviewer tier: standard.

### E1: end to end
- Acceptance: one test drives the 0.48.0 state through the release: `update` (move, publish, effort stage) from a state whose bucket project file already holds the effort-only engine, then `engines list` shows each engine's models, the node carries the efforts, the repos file parses with no note, a second `update` writes no policy and no file, and `engines set` in an agent's session changes neither file.
- Files: `internal/cli/engines_one_home_e2e_test.go` (new).
- Reuses: `newProjectFixture`, `newLayerRig`, `publishedPolicy`, `execute` (`internal/cli` test helpers).
- Interfaces: consumes T1 to T4.
- Tests: `TestEnginesOneHomeEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestEnginesOneHomeEndToEnd' -count=1`
- Red step: fails on `main` at the first model read.
- Depends on: T1, T2, T3, T4 (it drives all four).
- Commit: `test(engines): one home, end to end`
- Reviewer tier: standard.

## Parallel execution

Edges: T1 → T4, T6 → T4, T1/T2/T3/T4 → E1.

| Level | Tasks |
| --- | --- |
| 0 | T1, T2, T3, T5, T6, CK1 |
| 1 | T4 |
| 2 | E1 |

Critical path: T1 → T4 → E1, three levels.

Shared files, one writer per level:

| File | Writers | Levels |
| --- | --- | --- |
| `internal/cli/engines_end_to_end_test.go` | T1, T4 | 0, 1 |
| `schemas/settings.schema.json` | T6, T4 | 0, 1 |
| every other file | one task | — |

T2 edits `project_cmd.go`, `update_effort_publish_stage.go` and `update_engines_test.go`; T3 edits none of them. T4 owns `docs/repo-settings.md` and `docs_engines_test.go`; T5 edits neither.

## Dependencies broken and kept

The contract-first pass is on (`planning.decoupling: true`; the project's rigor default is `startup`). No edge was broken:

- T1 → T4, kept: T4 deletes a type T1's code still uses. That is behaviour, not an interface.
- T6 → T4, kept: one file. A contract does not separate two writers of one file.
- E1's edges, kept: it runs the real sides.

Level 0 is six tasks wide without a contract. No contract change is anticipated.

## The graph read

`fugaro plan graph --plan docs/engines-one-home/implementation-plan.md` (0.48.0) reads the graph with no refusal: 8 tasks, 3 levels, critical path T1 → T4 → E1, bottleneck T1, no edge broken.

This build prints no estimate line. Any estimate a later read prints is informational and reserves no budget.

## Checks

- **Check 1730** (owner-run, after the release, on the project where #6790 was seen, never `belong`): `fugaro update` ends with no policy error and names each engine it moved; `fugaro engines list` shows a model for each; a second `fugaro update` moves nothing and publishes no policy beyond a held craft effort. It also settles U1. No agent runs any step of it.

## After deploy

None beyond `fugaro update`. The release's notes are written when it is cut (`docs/releases/README.md`); their `### For operators` is that one command, and `TestDocsEnginesReleaseNotesAskOnlyForUpdate` is the shape.

## Considered and declined

- Keeping the repos file as the home and merging at publish (D5090).
- A managed-gate write for agents (D5091).
- Taking an engine off the node on `engines rm` (O1): its own issue.
- A once-per-machine marker for the move (D5092's first answer): withdrawn after review round 1.
