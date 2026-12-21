# Effort per craft: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (D4610–D4619). **Nothing is implemented. No task is approved**: each one needs the owner's explicit go.

Answers that shaped it: effort leaves the levels and the task (D4610, D4611); it is project-only, lifted from repositories (D4612, D4614); an engine craft may set effort alone (D4613); engine beats layers (D4615).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: a new or changed test file there carries `//fugaro:labels`.
- Always: targeted tests (`go test <pkg> -run '<names>' -count=1`), `go build ./... && gofmt -l . && go vet ./...`, `go test ./internal/cli/ -run Docs` when a doc or pinned string changes. Hermetic tests, placeholder model IDs (`vendor/model-a`, `claude-opus-5-5` only where an Anthropic ID is the point).
- Ask first: any key or field beyond D4617/D4618; a version gate on an image release.
- Never: a confirmation prompt; an operator step outside `fugaro update`; a live cloud action by an agent (Check 1460 is the owner's).
- Messages: one line, under about 140 characters.
- Starts after grade-engines lands (F10): it writes `engines_set.go`, `init_policy_migrate.go`, `schemas/project-layer.schema.json` and `internal/runner/*`.

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| A project that sets no effort anywhere runs every stage exactly as today (no `CLAUDE_CODE_EFFORT_LEVEL`) | T4 `TestNoEffortSetsNoVariable` |
| A provider-served stage never gets an effort, set or inherited (D4616) | T2 `TestCraftEffortOnProviderModelRefused`, T4 `TestInheritedEffortDroppedOnProviderStage` |
| `ReviewSummary.Effort` keeps its meaning; A/B reports are unchanged (F11) | T4 `TestReviewSummaryEffortFromCraft` |
| A task written by the previous release (v1, with `review_levels.effort`) still runs (D4611) | T6 `TestV1TaskWithLevelEffortRuns` |
| `fugaro update` converges an installation at the previous release; a run in flight is untouched | T7 `TestUpdateConvergesFromLevelEffort`, existing `TestUpdateLeavesARunInFlightRunning` |

## Tasks

### C1: the shape

- Change: `config.Craft` gains `Effort string` (`yaml/json: effort,omitempty`). `runstore.Record` gains `StageEfforts map[string]string` (`json: stage_efforts,omitempty`). Schemas: `effort` (enum `config.Efforts`) on a craft in `schemas/project-layer.schema.json` (crafts and engine crafts), `effort` and `effort_from` on a row of `schemas/craft-ls.schema.json`, `stage_efforts` in `schemas/result.schema.json`. No behaviour.
- Files: `internal/config/craft.go`, `internal/runstore/runstore.go`, `schemas/project-layer.schema.json`, `schemas/craft-ls.schema.json`, `schemas/result.schema.json`.
- Acceptance: the fields round-trip through YAML and JSON; the schema tests pass.
- Tests / command: `go test ./internal/config/ ./internal/runstore/ ./schemas/ -run 'Craft|Record|Schema' -count=1`.
- Red step: a round-trip test of `crafts.coder.effort: high` fails before the field exists.
- Depends on: none (after grade-engines lands).
- Commit: `feat(config): a craft's effort and the record's stage efforts (C1, D4617)`.
- Reviewer tier: opus with an independent review (a wire format the console and the runner read).

### T1: effort resolves per craft

- Change: `craft.Effective` gains `Effort` and `EffortFrom`; `craft.Resolve` answers effort as a third half, narrowest layer first, inheriting through `CraftParent` (D4615). `craft.EffortFor(crafts, stage)` mirrors `ModelFor` over `stageCraft`. `engine.Resolve` carries an engine craft's effort over the layers', and an engine craft with effort and no model keeps the resolved model (D4613).
- Files: `internal/craft/resolve.go`, `internal/craft/model.go`, `internal/engine/resolve.go`, `internal/craft/effort_test.go` (new), `internal/engine/resolve_test.go`.
- Acceptance: review inherits the coder's effort, security-review the senior's; a layer's own effort beats the inherited one; an engine's effort beats every layer; `EffortFrom` names the layer, the parent or the engine.
- Tests / command: `go test ./internal/craft/ ./internal/engine/ -run 'Effort' -count=1`.
- Red step: `TestReviewInheritsCoderEffort` fails while Resolve has no effort half.
- Depends on: C1 (the field).
- Commit: `feat(craft): resolve effort per craft, engine first (T1, D4613, D4615)`.
- Reviewer tier: standard.

### T2: validation

- Change: a craft's or engine craft's effort outside `config.Efforts` is refused; an effort on a craft whose own model is provider-served is refused with D725's sentence (D4616); `ValidateEngines` accepts a craft with effort and no model and refuses one with neither (D4613). New checks live in `internal/config/craft_effort.go` (new), called from the existing validators.
- Files: `internal/config/craft_effort.go` (new), `internal/config/engines_validate.go`, `internal/config/validate.go`, `internal/config/craft_effort_test.go` (new), `internal/config/engines_validate_test.go`.
- Acceptance: the three refusals and the one acceptance, each at the key's own path.
- Tests / command: `go test ./internal/config/ -run 'CraftEffort|Engine' -count=1`.
- Red step: `TestEngineCraftEffortWithoutModelAccepted` fails on today's "names no model".
- Depends on: C1 (the field).
- Commit: `feat(config): validate a craft's effort (T2, D4613, D4616)`.
- Reviewer tier: standard.

### T4: the runner gives every stage its craft's effort

- Change: `reviewEffort` becomes `stageEffort`: the effort is `craft.EffortFor(r.crafts, stage)` for every stage (coder, reviews, triage, merge judge), then `agent.EffortVars` as today. `reviewFacts` keeps writing `ReviewSummary.Effort`; the run writes each stage's effort into `Record.StageEfforts`. The stale "Nothing calls it yet" comment on `EffortVars` goes.
- Files: `internal/runner/runner.go`, `internal/runner/craftmodel.go`, `internal/agent/env.go`, `internal/runner/stageeffort_test.go` (new), `internal/runner/levels_test.go`.
- Acceptance: an engine with `coder: {effort: high}` sets `CLAUDE_CODE_EFFORT_LEVEL=high` on implement and fix and records it; with no effort nothing is set; a provider stage gets none and records none.
- Tests / command: `go test -race ./internal/runner/ -run 'StageEffort|TestNoEffortSetsNoVariable|TestInheritedEffortDroppedOnProviderStage|TestReviewSummaryEffortFromCraft' -count=1`.
- Red step: `TestCoderStageGetsCraftEffort` fails: today a non-review stage gets nothing.
- Depends on: C1 (record field), T1 (`EffortFor`, the behaviour it reads; a contract for one function would be nearly T1 itself).
- Commit: `feat(runner): every stage runs at its craft's effort (T4, D4617)`.
- Reviewer tier: opus (the agent's environment).

### T5: the writers

- Change: `fugaro engines set --effort CRAFT=EFFORT` (repeatable); `fugaro models use agent.crafts.<craft>.effort <value>` at `--layer project`, refused at `--layer repo` with the lifted note; `fugaro craft ls` prints effort and where it came from (text and `--json`). Regenerate `website/content/cli-reference.md`.
- Files: `internal/cli/engines_set.go`, `internal/cli/models_use.go`, `internal/cli/craft.go`, `internal/cli/craft_effort_test.go` (new, labelled), `website/content/cli-reference.md`.
- Acceptance: each write lands at the key D4618 names and nothing else in the file changes; `craft ls --json` validates against `craft-ls.schema.json`.
- Tests / command: `go test ./internal/cli/ -run 'TestEngines|TestModelsUse|TestCraft' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Red step: `TestEnginesSetEffort` fails on an unknown flag.
- Depends on: C1 (fields), T1 (`craft ls` prints the resolved effort).
- Commit: `feat(cli): set and show a craft's effort (T5, D4618)`.
- Reviewer tier: standard.

### T7: update moves level effort into crafts

- Change: in update's policy stage, as grade-engines' M1 does for grades: read `defaults.agent.levels.lN.effort` from the local layer file and the published node, write it to `defaults.agent.crafts.<craft>.effort` (l1 → review, l2 → senior-review, l3 → security-review), remove the level key, one line each; a craft that already has an effort keeps it and the line says the level's was dropped (D4619). Silent when there is nothing.
- Files: `internal/cli/update_effort_migrate.go` (new), `internal/cli/init_policy_migrate.go`, `internal/cli/update_effort_migrate_test.go` (new, labelled).
- Acceptance: `TestUpdateMovesLevelEffortToCrafts`, `TestUpdateLevelEffortCraftAlreadySet`, `TestUpdateLevelEffortIdempotent`, `TestUpdateConvergesFromLevelEffort`; `TestUpdateLeavesARunInFlightRunning` still passes.
- Tests / command: `go test ./internal/cli/ -run 'TestUpdate.*Effort|TestUpdateConverges|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: `TestUpdateMovesLevelEffortToCrafts` fails: the level key survives.
- Depends on: C1 (the field it writes).
- Commit: `feat(update): move review-level effort into crafts (T7, D4619)`.
- Reviewer tier: opus (update is the whole upgrade).

### T3a: config retires level effort

- Change: `config.LevelSetting` loses `Effort`; `config.Levels`/`ResolvedLevel` lose it and its validation; the effort branch of `tightenRule`/`nodeRank` goes; `agent.levels.l1–l3.effort` and `agent.crafts.*.effort` join `LiftedKeys` with a note naming `fugaro models use agent.crafts.<craft>.effort` (D4612, D4614). The level `effort` property leaves `fugaro.schema.json` and `project-layer.schema.json`'s level block.
- Files: `internal/config/levelsetting.go`, `internal/config/levels.go`, `internal/config/tighten.go`, `internal/config/lifted.go`, `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`.
- Acceptance: a repository's `agent.levels.l2.effort: high` is dropped with the note, never refused, never honoured; the project layer's level effort is refused by validate naming the craft key (update has moved it, T7).
- Tests / command: `go test ./internal/config/ ./internal/lift/ ./schemas/ -run 'Level|Lifted|Tighten|Schema' -count=1`.
- Red step: `TestRepoLevelEffortIsLifted` fails: today the value is honoured.
- Depends on: T4 (the runner stops reading `ResolvedLevel.Effort` first: it would not compile), T7 (a layer must be migratable before validate refuses it), C1 (`project-layer.schema.json` is C1's file; T3a edits it after C1).
- Commit: `refactor(config): effort leaves the review levels (T3a, D4610, D4612)`.
- Reviewer tier: standard.

### T3b: settings and CLI text follow

- Change: the `agent.levels.lN.effort` and `defaults.agent.levels.lN.effort` rows leave `internal/settings` (registry, meta) and gain craft-effort rows; `models use` help no longer says a level's effort lives in the repository; the callers in `budget_preview.go`, `claude_gate.go`, `config_publish_managed.go` stop reading the level effort; regenerate `writer_gaps.golden`.
- Files: `internal/settings/registry.go`, `internal/settings/meta_agent.go`, `internal/settings/meta_layer.go`, `internal/cli/models_use.go`, `internal/cli/testdata/writer_gaps.golden` (and the three callers, each a deletion).
- Acceptance: `fugaro settings agent.crafts.coder.effort` answers; the level effort keys are gone from `fugaro settings` and the settings schema.
- Tests / command: `go test ./internal/settings/ -count=1`; `go test ./internal/cli/ -run 'TestSettings|TestWriterGaps|TestModelsUse|Docs' -count=1`.
- Red step: `TestSettingsCraftEffortRow` fails: no row.
- Depends on: T3a (the field it stops reading), T5 (`models_use.go`, one file).
- Commit: `refactor(settings): craft effort rows replace the level ones (T3b)`.
- Reviewer tier: standard. Eight files, six of them deletions only.

### T6: the task drops level effort

- Change: the task format goes to version 2 (`task.Spec.Version`, `schemas/task.schema.json`); `--review-levels` refuses an `effort` key with one line naming `agent.crafts.<craft>.effort`. Parse is strict (`DisallowUnknownFields`), so a version-1 task's `review_levels.lN.effort` is read into a field kept for that purpose and ignored with one log line (D4611, U1). The `fugaro run` help and `plugin/skills/working/reference/launch.md` drop the key.
- Files: `internal/task/task.go`, `schemas/task.schema.json`, `internal/cli/run.go`, `plugin/skills/working/reference/launch.md`, `internal/task/task_effort_test.go` (new).
- Acceptance: `TestV1TaskWithLevelEffortRuns`, `TestReviewLevelsEffortRefused`, `TestTaskVersion2`.
- Tests / command: `go test ./internal/task/ ./schemas/ -count=1`; `go test ./internal/cli/ -run 'TestRun.*ReviewLevels|Docs' -count=1`; `go test ./plugin/... -count=1`.
- Red step: `TestReviewLevelsEffortRefused` fails: today effort is accepted.
- Depends on: T3a (`LevelSetting` loses the field T6 keeps a v1 shim for).
- Commit: `feat(task): version 2 drops review-level effort (T6, D4611)`.
- Reviewer tier: opus with an independent review (a wire format; plugin skill).

### I1: end to end

- Change: one test from `engines set --effort` to the coder stage's environment and `stage_efforts`, and from a migrated layer to the review stage's.
- Files: `internal/cli/craft_effort_e2e_test.go` (new, labelled).
- Acceptance: `TestCraftEffortEndToEnd` passes.
- Tests / command: `go test ./internal/cli/ -run TestCraftEffortEndToEnd -count=1`.
- Depends on: T4, T5, T7.
- Commit: `test: craft effort end to end (I1)`.
- Reviewer tier: standard.

### D1: docs and the owner check

- Change: `docs/multi-model.md` ("How the pinned Claude Code takes an effort setting") and `docs/project-layer.md` say effort is a craft's; the release notes' `### For operators` is "run `fugaro update`" and what it prints (T7's lines); Check 1460 joins `docs/gcp-live-checklist.md`.
- Files: `docs/multi-model.md`, `docs/project-layer.md`, `docs/gcp-live-checklist.md`, the release's `docs/releases/vX.Y.Z.md`.
- Acceptance: `go test ./internal/cli/ -run Docs -count=1` passes with any pinned sentence moved in both places.
- Depends on: T3b, T6, I1 (what the docs describe).
- Commit: `docs: effort is a craft's (D1, Check 1460)`.
- Reviewer tier: standard.
- Owner-run: Check 1460 (reconciliation), after the release.

## Parallel execution

Levels:

- 0: C1
- 1: T1, T2, T7
- 2: T4, T5
- 3: T3a, I1
- 4: T3b, T6
- 5: D1

Critical path: C1 → T1 → T4 → T3a → T3b → D1 (6 tasks; T6 in place of T3b ties it). T3a waits on T4 because removing `ResolvedLevel.Effort` breaks the runner's build until T4 has moved off it.

Edges kept, with their reasons: T1 → T4 and T1 → T5 (`craft.EffortFor` and the resolved effort are T1's behaviour; a contract for them would be nearly T1); T4 → T3a (build); T7 → T3a (a layer is migratable before validate refuses its key); T3a → T3b, T3a → T6 (the removed field); T5 → T3b (`models_use.go`); T4, T5, T7 → I1 (what it asserts); T3b, T6, I1 → D1.

Contract-first pass: on (`planning.decoupling` true); it broke no edge. C1 is an ordinary first task, not a contract: every task needs its fields as real code, and it is small enough that T1, T2 and T7 start right after it. Considered and declined: a contract for `craft.EffortFor` to run T4 beside T1 (the stub would be the function).

## Shared files

| File | Writers, by level |
| --- | --- |
| `schemas/project-layer.schema.json` | C1 (0), T3a (3), with an edge |
| `internal/cli/models_use.go` | T5 (2), T3b (4), with an edge |
| `internal/config/levels.go` | T3a (3) |

No level holds two writers of one file.

## Graph read

`fugaro plan graph --plan docs/craft-effort/implementation-plan.md` (0.44.0) reads the graph without a refusal: 11 tasks in 6 levels, critical path C1 → T1 → T4 → T3a → T3b → D1, bottleneck C1, no edge broken. This build printed no estimate line, so the plan quotes none; an estimate would be informational and reserve no budget.

## Checks

Check 1460 (owner, live): an engine's coder effort reaches the implement stage and the record.

## Considered and declined

- Keeping the task's per-run effort (declined by D4611).
- A repository tighten-only effort (declined by D4612).
- Effort for the background model (out of scope, spec).
