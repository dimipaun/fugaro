# Implementation plan: an engine has one home

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented. No task is approved**: each needs the owner's explicit go.

Answers that shaped it (owner, 2026-12-25): the home is `<project>.yaml` (D5090); an agent's session is refused up front (D5091); `update` moves the repos file's keys once per machine (D5092).

## Conventions

- `CLAUDE.md`: targeted tests only, hermetic tests, no secret-shaped literal, comments say why, laconic messages, `fugaro update` is the whole upgrade and is safe with runs in flight.
- `.claude/rules/tests.md`: every new or changed `_test.go` in `internal/cli` carries its `//fugaro:labels`.
- Always: the red step first; `go build ./... && gofmt -l . && go vet ./...` before the commit.
- Ask first: a new dependency, a node version bump, a new confirmation step.
- Never: a `.github/workflows` edit, a live cloud action, an owner-run check.

## Global constraints and review focus

- A model or a pick reaches the node from `<project>.yaml` only. No task may add a read of the repos file into the publish (F3).
- No node version bump and no `*Since` gate: the node's shape does not change.
- `update` asks nothing and waits for no run (F16).
- A reader never refuses a repos file for the retired keys (D5097).
- Not tested by any single task, pinned by E1: a second `update` after the move writes nothing.

## Slices

1. **The engine works** (T1, T2): a CLI-set engine reaches the node; `update` converges for an installation that starts clean. Useful alone.
2. **The installation converges** (T3, T4): what 0.44.0 to 0.48.0 wrote to the repos file moves once, then the keys are retired.
3. **Said and proven** (T5, CK1, E1).

## Tasks

### T1: the writers write `<project>.yaml`
- Acceptance: `engines set`, `rm` and `use` edit only the local config (`engines.NAME`, `engine`), each as one `applySettingsEdit` edit holding models, efforts, description, extends and strength together; every check runs before the write; in an agent's session each writes nothing and exits non-zero with the shared refusal (D5091, D5093); `--ask`, the managed step and the layer gate are gone from the three (D5094); `set` with `--craft` or `--extends` replaces the engine whole, efforts included (D5099); `rm`'s pointer check and `enginesCopyFromNode` read and write the local config; after `engines set deep --craft coder=M --effort coder=high` and `project policy publish` the node's `deep` holds the model and the effort.
- Files: `internal/cli/engines_set.go`, `internal/cli/engines_use.go`, `internal/cli/engines_write_test.go`, `internal/cli/engines_strength_test.go`, `internal/cli/craft_effort_test.go`, `internal/cli/craft_effort_e2e_test.go`, `internal/cli/engines_end_to_end_test.go`, `website/content/cli-reference.md` (rendered from the help). Eight: the five test files pin the writers' file and cannot land apart.
- Reuses: `settingsAimedLocalFile`, `refuseSharedWrite`, `settingsReadDocument`, `applySettingsEdit` as `craftEffortWrite` uses them (`internal/cli/models_use.go`); `localcfg.Parse` for the read-back; `yamledit.SetScalar`, `RemoveKey`, `UpsertSeqItemByKey`; `rigorMemberAdd`.
- Interfaces: consumes nothing; produces the local keys T3 merges into and E1 drives.
- Tests: `TestEnginesSetWritesTheLocalConfig` (renamed from `...WritesTheLayer`), `TestEnginesRm*`, `TestEnginesUseRepoAndArea`, `TestEnginesSetStrength*`, `TestEnginesSetEffort`, `TestCraftEffortEndToEnd` (gains the model assertion), new `TestEnginesRefuseAnAgentSessionWhole` (both files unchanged, for set with `--craft` and `--effort`, rm and use).
- Command: `go test ./internal/cli/ -run 'TestEngines|TestCraftEffortEndToEnd|Docs' -count=1`
- Red step: the model assertion in `TestCraftEffortEndToEnd` fails on `main` (F2); `TestEnginesRefuseAnAgentSessionWhole` fails because the repos file is written.
- Depends on: none.
- Commit: `fix(engines): set, rm and use write the local config (D5090, D5091)`
- Reviewer tier: opus, independent review (a write fence).

### T2: an engine the hold empties is not published
- Acceptance: under an effort hold, `publishedEngines` leaves out an engine that holds only efforts when the node has none of that name, and `policyConfigDrift` reports no `engines` row for it; with the hold lifted the engine is published with its efforts (D5095).
- Files: `internal/cli/project_cmd.go`, `internal/cli/update_engines_test.go`.
- Reuses: `withoutEngineEffort`, `effortHeld`.
- Interfaces: none.
- Tests: new `TestUpdateHeldEffortOnlyEngineIsNoDrift`: a local config with an effort-only engine, no hold decided, one `update`, no "still does not carry" error, a second `update` writes no policy.
- Command: `go test ./internal/cli/ -run 'TestUpdateHeldEffortOnlyEngineIsNoDrift|TestUpdateEngines' -count=1`
- Red step: the new test fails on `main` with `engines differs` (#6790).
- Depends on: none.
- Commit: `fix(update): an effort-only engine under the hold is not drift (D5095)`
- Reviewer tier: opus (the policy publish path).

### T3: `update` moves the repos file's engines, once
- Acceptance: a new stage, after the repos-move stage and before the policy stage, under both doors. With no `engines_moved` in the local config it reads `defaults.engines` and `defaults.engine` raw from this machine's repos file, merges them into `engines` and `engine` by D5098, writes the local config, cuts both keys from the repos file, sets `engines_moved: true` and reloads the run's config. It prints one line per engine and per pick moved, one per value the local file overrode, and one line naming each pick that now applies (D5096). With nothing to move it sets the marker and prints nothing. With the marker set it does nothing. A file that will not parse, or a merged catalog `ValidateEngines` refuses, moves nothing, sets no marker, warns with the real cause and lets the run go on. The shared copy drops `engines_moved`.
- Files: `internal/cli/update_engines_move.go` (new), `internal/cli/update_engines_move_test.go` (new), `internal/cli/init_stages.go`, `internal/localcfg/localcfg.go` (`EnginesMoved bool`, `engines_moved`), `internal/localcfg/shared.go`, `internal/localcfg/shared_test.go`, `internal/settings/registry.go` (one `loc` row, writer `update`), `internal/cli/writers_labels.go` (one plumbing label), `schemas/settings.schema.json`. Nine: the last four are forced by `TestRegistryCoversEveryConfigField` and `TestEveryUnwrittenRowCarriesALabelAndAReason`.
- Reuses: `readFileGrades`' raw read, `cutKey`, `writeFileAtomic` and the local-wins order of `fileGrades` (`internal/cli/update_grades_migrate.go`); `localcfg.ReposFile`; `newRereadStage`'s reload; `config.ValidateEngines`.
- Interfaces: consumes the local keys' shape (already `localcfg.Config.Engines`, `.Engine`); produces `engines_moved`.
- Tests: `TestUpdateMovesReposFileEnginesOnce` (the 0.48.0 state: efforts local, models and a pick in the repos file; after one `update` the node carries models and pick, the repos file holds neither key, the marker is set), `TestUpdateEngineMoveLocalWins`, `TestUpdateEngineMoveRunsOnce` (keys added after the marker stay unmoved and unpublished), `TestUpdateEngineMoveBadFileMovesNothing`, `TestSharedDropsEnginesMoved`.
- Command: `go test ./internal/cli/ -run 'TestUpdateMovesReposFileEngines|TestUpdateEngineMove|TestEveryUnwrittenRow' -count=1 && go test ./internal/localcfg/ ./internal/settings/ -run 'Shared|RegistryCovers' -count=1`
- Red step: `TestUpdateMovesReposFileEnginesOnce` fails on `main`: the node carries no model.
- Depends on: none.
- Commit: `feat(update): move the repos file's engines into the local config, once (D5092)`
- Reviewer tier: opus, independent review (what reaches the policy node from a bucket-writable file).

### T4: the repos file's engine keys are retired
- Acceptance: `ParseProjectRepos` cuts `defaults.engines` and `defaults.engine` from the tree before the decode and returns one `IgnoredKeyNote` per block naming `engines` or `engine` in the local config; a broken leftover block refuses nothing; `LayerDefaults.Engines` and `.Engine`, the layer's `ValidateEngines` call, the `layer.defaults.engine*` registry rows, their labels and the schema entries are gone; the two launch messages name `engines.NAME.crafts.CRAFT.model` (F13).
- Files: `internal/config/layer.go`, `internal/config/engines_test.go` and `internal/config/engines_validate_test.go` (the layer cases), `internal/settings/registry.go`, `internal/cli/writers_labels.go`, `schemas/project-repos.schema.json`, `schemas/settings.schema.json`, `internal/cli/claude_gate.go`, `internal/cli/recipes_skew.go`. Nine: one type's removal forces them.
- Reuses: `dropEngineCraftKeys` and `IgnoredKeyNote` (`internal/config/layer.go`); `b49161d6f1` (craft-effort R1) is the same removal for effort.
- Interfaces: none.
- Tests: new `TestLayerDropsRetiredEngineBlocks` (a file with both blocks parses, two notes; a block that breaks a catalog rule still parses), `TestRegistryCoversEveryConfigField`, `TestEveryUnwrittenRowCarriesALabelAndAReason`, the schema tests.
- Command: `go test ./internal/config/ ./internal/settings/ ./schemas/... -run 'Engines|LayerDrops|RegistryCovers|Schema' -count=1 && go test ./internal/cli/ -run 'TestEveryUnwrittenRow|TestEngines' -count=1`
- Red step: `TestLayerDropsRetiredEngineBlocks` fails: a broken block is refused.
- Depends on: T1 (its writers are the last users of `LayerDefaults.Engines`, so the type cannot go before them); T3 (one file: `registry.go`, `writers_labels.go` and `schemas/settings.schema.json` have T3's rows).
- Commit: `refactor(config): the repos file carries no engines (D5097)`
- Reviewer tier: opus (the parse of a bucket-writable file).

### T5: the docs name the one home
- Acceptance: `docs/multi-model.md`'s Engines section says `engines set` writes `engines.NAME` in `<project>.yaml`, that an agent's session is refused, and that `update` moves an older repos file's engines once; `docs/repo-settings.md` no longer documents `defaults.engines` or `defaults.engine` except as retired; `docs/engines/README.md` carries a dated amendment line pointing here; the docs tests pin the new facts.
- Files: `docs/multi-model.md`, `docs/repo-settings.md`, `docs/engines/README.md`, `internal/cli/docs_engines_test.go`.
- Reuses: none (documents).
- Interfaces: none.
- Tests: `TestDocsEnginesNamesTheCommands` (its repo-settings pin becomes the retired wording), the other `Docs` tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: the changed pin fails before the doc edit.
- Depends on: T4 (the repo-settings key table follows the registry rows T4 removes).
- Commit: `docs(engines): an engine's home is the local config`
- Reviewer tier: standard.

### CK1: Check 1720 in the checklist
- Acceptance: `docs/gcp-live-checklist.md` holds Check 1720's row and section, marked owner-run and not run.
- Files: `docs/gcp-live-checklist.md`.
- Reuses: Check 1460's section as the shape.
- Interfaces: none.
- Tests: the checklist's docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (a document).
- Depends on: none.
- Commit: `docs(checklist): Check 1720, an engine reaches the node`
- Reviewer tier: standard.

### E1: end to end
- Acceptance: one test drives the 0.48.0 state through the release: `update` (move, publish, effort stage), then `engines list` shows each engine's models, the node carries the efforts, the repos file parses with no note, a second `update` writes no policy and no file, and `engines set` in an agent's session changes neither file. `TestUpdateLeavesARunInFlightRunning` still passes.
- Files: `internal/cli/engines_one_home_e2e_test.go` (new).
- Reuses: `newProjectFixture`, `newLayerRig`, `publishedPolicy`, `execute` (`internal/cli` test helpers).
- Interfaces: consumes T1 to T4.
- Tests: `TestEnginesOneHomeEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestEnginesOneHomeEndToEnd|TestUpdateLeavesARunInFlightRunning$' -count=1`
- Red step: fails on `main` at the first model read.
- Depends on: T1, T2, T3, T4 (it drives all four).
- Commit: `test(engines): one home, end to end`
- Reviewer tier: standard.

## Parallel execution

Edges: T1 → T4, T3 → T4, T4 → T5, T1/T2/T3/T4 → E1.

| Level | Tasks |
| --- | --- |
| 0 | T1, T2, T3, CK1 |
| 1 | T4 |
| 2 | T5, E1 |

Critical path: T1 → T4 → E1 (T3 → T4 → E1 is as long), three levels.

Shared files, one writer per level:

| File | Writers | Levels |
| --- | --- | --- |
| `internal/settings/registry.go`, `internal/cli/writers_labels.go`, `schemas/settings.schema.json` | T3, T4 | 0, 1 |
| every other file | one task | — |

T1 and T2 share no file: T2 edits `project_cmd.go` and `update_engines_test.go` only.

## Dependencies broken and kept

The contract-first pass is on (`planning.decoupling: true`; the project's rigor default is `startup`). No edge was broken:

- T1 → T4, kept: T4 deletes a type T1's code still uses. That is behaviour, not an interface.
- T3 → T4, kept: three shared files. A contract would not separate two writers of one file.
- T4 → T5, kept: the doc's table follows rows T4 removes.
- E1's edges, kept: it runs the real sides.

Level 0 is four tasks wide without a contract. No contract change is anticipated.

## The graph read

`fugaro plan graph --plan docs/engines-one-home/implementation-plan.md` (0.48.0) reads the graph with no refusal: 7 tasks, 3 levels, critical path T1 → T4 → E1, bottleneck T1, no edge broken. T3 → T4 → E1 is as long.

This build prints no estimate line. Any estimate a later read prints is informational and reserves no budget.

## Checks

- **Check 1720** (owner-run, after the release, on the project where #6790 was seen, never `belong`): `fugaro update` ends with no policy error and names each engine it moved; `fugaro engines list` shows a model for each; a second `fugaro update` publishes nothing. It also settles U1. No agent runs any step of it.

## After deploy

None beyond `fugaro update`.

## Considered and declined

- Keeping the repos file as the home and merging at publish (D5090).
- A managed-gate write for agents (D5091).
- Taking an engine off the node on `engines rm` (O1): its own issue.
