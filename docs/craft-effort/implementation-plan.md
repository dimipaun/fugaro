# Effort per craft: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (D4610–D4621). **Nothing is implemented. No task is approved**: each one needs the owner's explicit go.

Answers that shaped it: effort leaves the levels and the task (D4610, D4611 as amended: the task stays version 1); a craft's effort is project-only (D4612); a repository's leftover level effort is an ignored key, never refused (D4614 as amended); an engine craft may set effort alone (D4613); engine beats layers (D4615); `update` rebuilds an older job image before it publishes the first effort (D4620).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: a new or changed test file there carries `//fugaro:labels`.
- Always: targeted tests (`go test <pkg> -run '<names>' -count=1`), `go build ./... && gofmt -l . && go vet ./...`, `go test ./internal/cli/ -run Docs` when a doc or pinned string changes. Hermetic tests, placeholder model IDs (`vendor/model-a`; `claude-opus-5-5` only where an Anthropic ID is the point). Every task updates the existing tests that read what it changes.
- Ask first: any key or field beyond D4617/D4618; any version bump (D4611 rules one out).
- Never: a confirmation prompt; an operator step outside `fugaro update`; a refusal of a repository's committed file that `update` cannot fix (D4614); a live cloud action by an agent (Check 1460 is the owner's).
- Messages: one line, under about 140 characters, including the D4614 note and the lifted `Why` for `agent.crafts.*.effort`.
- Starts after grade-engines lands (F10).
- **The release ships whole (A4)**: no cut while some of these tasks are landed and others are not. Between T7 and T4 a build would move effort into crafts that its runner does not yet read.

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| A project that sets no effort anywhere runs every stage exactly as today | T4 `TestNoEffortSetsNoVariable` |
| A provider-served stage never gets an effort, set or inherited (D4616) | T2 `TestCraftEffortOnProviderModelRefused`, T4 `TestInheritedEffortDroppedOnProviderStage` |
| `ReviewSummary.Effort` and `review.schema.json`'s `reviewer.effort` keep their meaning; A/B reports are unchanged (F11, F17) | T4 `TestReviewSummaryEffortFromCraft`, `TestReviewArtifactEffortFromCraft` |
| A task queued under the previous release (with `review_levels.effort`, or a project layer with `defaults.agent.levels.lN.effort`) still runs, the effort ignored (D4611, D4614) | T3a `TestQueuedTaskWithLevelEffortRuns` (runner-level) |
| A repository whose default branch still carries `agent.levels.lN.effort` keeps running, with one note (D4614) | T3a `TestRepoLevelEffortIgnoredNotRefused` |
| `update` converges an installation at the previous release; older images are rebuilt before the first effort is published; a run in flight is untouched (D4619, D4620) | T7 `TestUpdateConvergesFromLevelEffort`, `TestUpdateRebuildsOldImagesBeforeEffort`, extended `TestUpdateLeavesARunInFlightRunning` |

## Tasks

### C1: the shape

- Change: `config.Craft` gains `Effort string` (`effort,omitempty`). `runstore.Record` gains `StageEfforts map[string]string` (`stage_efforts,omitempty`). `internal/config/scope.go` gains the project-only row for `agent.crafts.*.effort`. Schemas: `effort` (enum `config.Efforts`) on a craft and an engine craft in `schemas/project-layer.schema.json`; `effort` and `effort_from` on a `craft-ls` row; `stage_efforts` in `schemas/result.schema.json`. No behaviour.
- Files: `internal/config/craft.go`, `internal/config/scope.go`, `internal/runstore/runstore.go`, `schemas/project-layer.schema.json`, `schemas/craft-ls.schema.json`, `schemas/result.schema.json`.
- Acceptance: `crafts.coder.effort: high` round-trips through YAML and JSON and passes the layer's scope check; the schema tests pass.
- Command: `go test ./internal/config/ ./internal/runstore/ ./schemas/ -run 'Craft|Scope|Record|Schema' -count=1`.
- Red step: the round-trip test fails before the field exists.
- Depends on: none (after grade-engines lands).
- Commit: `feat(config): a craft's effort and the record's stage efforts (C1, D4617)`.
- Reviewer tier: opus with an independent review (a wire format the console, the runner and the credentials service read).

### T8: the node's crafts are read leniently

- Change: the policy node's `crafts` decode skips an unknown key of a craft and refuses only a known key with a bad value (D4621), with the comment CLAUDE.md asks of a lenient reader. Its readers (`internal/runner/poolchoice.go`, `internal/credsvc/pool.go`) need no change.
- Files: `internal/projectpolicy/policy.go`, `internal/projectpolicy/crafts_lenient_test.go` (new).
- Acceptance: a node whose craft carries `effort` (or any unknown key) parses; a craft with a non-string `model` is still refused.
- Command: `go test ./internal/projectpolicy/ ./internal/credsvc/ -run 'Craft' -count=1`.
- Red step: `TestNodeCraftUnknownKeySkipped` fails on today's `DisallowUnknownFields`.
- Depends on: none.
- Commit: `fix(projectpolicy): skip an unknown key of a published craft (T8, D4621)`.
- Reviewer tier: opus with an independent review (the credentials service reads the node).

### T1: effort resolves per craft

- Change: `craft.Effective` gains `Effort` and `EffortFrom`; `craft.Resolve` answers effort as a third half, narrowest layer first, inheriting through `CraftParent` (D4615). `craft.EffortFor(crafts, stage)` mirrors `ModelFor`. `engine.Resolve` carries an engine's effort over the layers'; `lineupOf` merges a child's craft with its parent's field by field, so an effort-only craft keeps the parent's model, and with none the layers' (D4613).
- Files: `internal/craft/resolve.go`, `internal/craft/model.go`, `internal/engine/resolve.go`, `internal/craft/effort_test.go` (new), `internal/engine/resolve_test.go`.
- Acceptance: review inherits the coder's effort and security-review the senior's; a layer's own effort beats the inherited one; an engine's effort beats every layer; a child engine's `coder: {effort: high}` keeps its parent's coder model; `EffortFrom` names the layer, the parent craft or the engine.
- Command: `go test ./internal/craft/ ./internal/engine/ -run 'Effort|Lineup' -count=1`.
- Red step: `TestReviewInheritsCoderEffort` fails while Resolve has no effort half.
- Depends on: C1 (the field).
- Commit: `feat(craft): resolve effort per craft, engine first (T1, D4613, D4615)`.
- Reviewer tier: standard.

### T2: validation

- Change: in `internal/config/craft_effort.go` (new), called from the existing validators: an effort outside `config.Efforts` is refused; an effort on a craft or engine craft whose own model is provider-served is refused with D725's sentence; a level's own provider model under a craft that carries an effort is a warning (D4616); `ValidateEngines` accepts a craft with effort and no model and refuses one with neither (D4613).
- Files: `internal/config/craft_effort.go` (new), `internal/config/engines_validate.go`, `internal/config/validate.go`, `internal/config/craft_effort_test.go` (new), `internal/config/engines_validate_test.go`.
- Acceptance: the three refusals, the warning and the acceptance, each at the key's own path.
- Command: `go test ./internal/config/ -run 'CraftEffort|Engine' -count=1`.
- Red step: `TestEngineCraftEffortWithoutModelAccepted` fails on today's "names no model".
- Depends on: C1 (the field).
- Commit: `feat(config): validate a craft's effort (T2, D4613, D4616)`.
- Reviewer tier: standard.

### T7: update moves level effort into crafts, after the images

- Change: in update's policy stage, as grade-engines' M1 does for grades: move `defaults.agent.levels.lN.effort` from the local layer file and the published node into `defaults.agent.crafts.<craft>.effort` (l1 → review, l2 → senior-review, l3 → security-review), removing the level key, one line each; a craft that already has an effort keeps it and the line says the level's was dropped (D4619). Before the stage publishes the first craft effort, the images stage rebuilds every job image that predates the release, eagerly, in the same update (D4620, D3445's path). First read whether a run in flight on an older image re-reads the node's crafts after bootstrap (U3, `internal/runner/poolchoice.go`) and pin the answer in the in-flight test.
- Files: `internal/cli/update_effort_migrate.go` (new), `internal/cli/init_policy_migrate.go`, `internal/cli/init_images_catalog.go`, `internal/cli/update_effort_migrate_test.go` (new, labelled), and the file holding `TestUpdateLeavesARunInFlightRunning`.
- Acceptance: `TestUpdateMovesLevelEffortToCrafts`, `TestUpdateLevelEffortCraftAlreadySet`, `TestUpdateLevelEffortIdempotent`, `TestUpdateConvergesFromLevelEffort`, `TestUpdateRebuildsOldImagesBeforeEffort`; `TestUpdateLeavesARunInFlightRunning` passes, extended with a published effort.
- Command: `go test ./internal/cli/ -run 'TestUpdate.*Effort|TestUpdateConverges|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: `TestUpdateMovesLevelEffortToCrafts` fails: the level key survives.
- Depends on: C1 (the field it writes).
- Commit: `feat(update): move review-level effort into crafts, images first (T7, D4619, D4620)`.
- Reviewer tier: opus (update is the whole upgrade).

### T4: the runner gives every stage its craft's effort

- Change: `reviewEffort` becomes `stageEffort`: `craft.EffortFor(r.crafts, stage)` for every stage (coder, reviews, triage, merge judge), then `agent.EffortVars` as today. `reviewFacts` and `artifactReviewEffort` read the same answer, so `ReviewSummary.Effort` and the artifact's `reviewer.effort` keep their meaning; the run writes `Record.StageEfforts`. The stale "Nothing calls it yet" comment on `EffortVars` goes.
- Files: `internal/runner/runner.go`, `internal/runner/craftmodel.go`, `internal/runner/reviewartifact.go`, `internal/agent/env.go`, `internal/runner/stageeffort_test.go` (new), `internal/runner/levels_test.go`.
- Acceptance: an engine with `coder: {effort: high}` sets `CLAUDE_CODE_EFFORT_LEVEL=high` on implement and fix and records it; with no effort nothing is set; a provider stage gets none and records none; review effort comes from the craft.
- Command: `go test -race ./internal/runner/ -run 'StageEffort|TestNoEffortSetsNoVariable|TestInheritedEffortDroppedOnProviderStage|TestReviewSummaryEffortFromCraft|TestReviewArtifactEffortFromCraft' -count=1`.
- Red step: `TestCoderStageGetsCraftEffort` fails: today a non-review stage gets nothing.
- Depends on: C1 (record field), T1 (`EffortFor`; a contract for one function would be nearly T1 itself).
- Commit: `feat(runner): every stage runs at its craft's effort (T4, D4617)`.
- Reviewer tier: opus (the agent's environment).

### T5: the writers

- Change: `fugaro engines set --effort CRAFT=EFFORT` (repeatable); `fugaro models use agent.crafts.<craft>.effort <value>` at `--layer project`, refused at `--layer repo` with the lifted `Why`; `fugaro craft ls` prints effort and where it came from (text and `--json`). Regenerate `website/content/cli-reference.md`.
- Files: `internal/cli/engines_set.go`, `internal/cli/models_use.go`, `internal/cli/writers_models_use.go`, `internal/cli/craft.go`, `internal/cli/craft_effort_test.go` (new, labelled), `website/content/cli-reference.md`.
- Acceptance: each write lands at the key D4618 names and nothing else in the file changes; `craft ls --json` validates against `craft-ls.schema.json`.
- Command: `go test ./internal/cli/ -run 'TestEngines|TestModelsUse|TestCraft|TestWriter' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Red step: `TestEnginesSetEffort` fails on an unknown flag.
- Depends on: C1 (fields), T1 (`craft ls` prints the resolved effort).
- Commit: `feat(cli): set and show a craft's effort (T5, D4618)`.
- Reviewer tier: standard.

### T6: `--review-levels` refuses effort

- Change: `fugaro run --review-levels` refuses an `effort` key with one line naming `agent.crafts.<craft>.effort`; no launcher writes `review_levels.effort`; the task stays version 1 (D4611). The `fugaro run` help and `plugin/skills/working/reference/launch.md` drop the key; regenerate `website/content/cli-reference.md`.
- Files: `internal/cli/run.go`, `plugin/skills/working/reference/launch.md`, `internal/cli/run_review_levels_effort_test.go` (new, labelled), `website/content/cli-reference.md`.
- Acceptance: `TestReviewLevelsEffortRefused`; `TestTaskStaysVersion1`.
- Command: `go test ./internal/cli/ -run 'TestReviewLevels|TestTaskStaysVersion1|Docs' -count=1`; `go test ./plugin/... -count=1`; `go test ./ee/clidoc/ -count=1`.
- Red step: `TestReviewLevelsEffortRefused` fails: today effort is accepted.
- Depends on: T5 (`website/content/cli-reference.md`, one file).
- Commit: `feat(run): --review-levels takes no effort (T6, D4611)`.
- Reviewer tier: opus with an independent review (a plugin skill).

### T3a: config stops honouring level effort

- Change: `config.LevelSetting` keeps accepting an `effort` key, in YAML and in `UnmarshalJSON`, and honours it nowhere (a queued task, an old layer and a repo file still parse). `config.Levels` stops resolving and validating it (`ResolvedLevel.Effort` stays, always empty, until T3d). A repository's `agent.levels.lN.effort` is dropped with one note naming the craft key and is never refused, on any branch, in the `dropIgnoredKeys` shape (D4614); the scope rows for level effort follow.
- Files: `internal/config/levelsetting.go`, `internal/config/levels.go`, `internal/config/retired.go`, `internal/config/scope.go`, `internal/config/level_effort_ignored_test.go` (new), `internal/runner/queued_task_effort_test.go` (new).
- Acceptance: `TestRepoLevelEffortIgnoredNotRefused` (default branch and branch), `TestQueuedTaskWithLevelEffortRuns` (a v1 task with `review_levels.l2.effort` and a layer with `defaults.agent.levels.l2.effort` bootstrap in the runner), the note under 140 characters.
- Command: `go test ./internal/config/ -run 'Level|Retired|Scope|Ignored' -count=1`; `go test ./internal/runner/ -run TestQueuedTaskWithLevelEffortRuns -count=1`.
- Red step: `TestRepoLevelEffortIgnoredNotRefused` fails: today the value is honoured.
- Depends on: T4 (the runner reads the craft's effort first, or review effort would vanish in between), C1 (`scope.go`, one file).
- Commit: `refactor(config): review levels no longer carry effort (T3a, D4610, D4614)`.
- Reviewer tier: standard.

### T3b: the tighten rule's effort branch goes

- Change: the effort branch of `tightenRule`/`nodeRank` in `internal/config/tighten.go` and its copy in `internal/lift/tighten.go` go; the level `effort` property in `schemas/fugaro.schema.json` and `schemas/project-layer.schema.json` is described as accepted and ignored (T3a still reads it).
- Files: `internal/config/tighten.go`, `internal/lift/tighten.go`, `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `internal/config/tighten_test.go`, `internal/lift/tighten_test.go`.
- Acceptance: no tighten rule names effort; the schema tests pass.
- Command: `go test ./internal/config/ ./internal/lift/ ./schemas/ -run 'Tighten|Schema' -count=1`.
- Red step: `TestTightenHasNoEffortRule` fails while the branch exists.
- Depends on: T3a (the level effort is no longer honoured), C1 (`project-layer.schema.json`).
- Commit: `refactor(config): effort is no tighten-only key (T3b, D4612)`.
- Reviewer tier: standard.

### T3c: settings rows follow

- Change: the `agent.levels.lN.effort` and `defaults.agent.levels.lN.effort` rows leave `internal/settings` and `schemas/settings.schema.json`, and craft-effort rows join them; regenerate `writer_gaps.golden`.
- Files: `internal/settings/registry.go`, `internal/settings/meta_agent.go`, `internal/settings/meta_layer.go`, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden`.
- Acceptance: `fugaro settings agent.crafts.coder.effort` answers; the level effort keys are gone.
- Command: `go test ./internal/settings/ ./schemas/ -count=1`; `go test ./internal/cli/ -run 'TestSettings|TestWriterGaps' -count=1`.
- Red step: `TestSettingsCraftEffortRow` fails: no row.
- Depends on: T3a (the keys it retires), C1 (the key it adds).
- Commit: `refactor(settings): craft effort rows replace the level ones (T3c)`.
- Reviewer tier: standard.

### T3d: the resolved field goes

- Change: `config.ResolvedLevel.Effort` goes, with its readers: `recipes_skew.go`, the level-effort branch of `models use` (now refused naming the craft key) and `writers_models_use.go`.
- Files: `internal/config/levels.go`, `internal/cli/recipes_skew.go`, `internal/cli/models_use.go`, `internal/cli/writers_models_use.go`, `internal/cli/models_use_test.go`.
- Acceptance: `go build ./...` with the field gone; `fugaro models use agent.levels.l2.effort high` is refused naming `agent.crafts.senior-review.effort`.
- Command: `go build ./... && go vet ./...`; `go test ./internal/cli/ -run 'TestModelsUse|TestRecipesSkew' -count=1`.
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

- Change: `docs/multi-model.md` ("How the pinned Claude Code takes an effort setting") and `docs/project-layer.md` say effort is a craft's; any docs test pinning a level-effort sentence moves with it (both places); the release notes' `### For operators` is "run `fugaro update`" and what it prints (T7's lines, the image rebuild); Check 1460 joins `docs/gcp-live-checklist.md`.
- Files: `docs/multi-model.md`, `docs/project-layer.md`, `docs/gcp-live-checklist.md`, `docs/releases/vX.Y.Z.md`.
- Acceptance: `go test ./internal/cli/ -run Docs -count=1` passes.
- Depends on: T3b, T3c, T3d, T6, I1 (what the docs describe).
- Commit: `docs: effort is a craft's (D1, Check 1460)`.
- Reviewer tier: standard.
- Owner-run: Check 1460 (reconciliation), after the release.

## Parallel execution

Levels:

- 0: C1, T8
- 1: T1, T2, T7
- 2: T4, T5
- 3: T3a, T6, I1
- 4: T3b, T3c, T3d
- 5: D1

Critical path: C1 → T1 → T4 → T3a → T3b → D1 (6 tasks; T3c or T3d in place of T3b ties it).

Edges kept, with their reasons: C1 → T1, T2, T7, T4, T5 (the fields); T1 → T4, T5 (`craft.EffortFor` and the resolved effort are T1's behaviour; a contract would be nearly T1); T4 → T3a (the runner must read the craft's effort before the level's stops being honoured); T3a → T3b, T3c, T3d (the retirement they follow); T4 → T3d (the runner's readers go first); T5 → T3d and T5 → T6 (one file each); C1 → T3a, T3b, T3c (one file or the key); T4, T5, T7 → I1; T3b, T3c, T3d, T6, I1 → D1. T8 has no edge: a release built from these tasks rebuilds its images (D4620), and T8 makes the next field need no rebuild.

Contract-first pass: on (`planning.decoupling` true); it broke no edge. C1 is an ordinary first task, not a contract: every task needs its fields as real code, and it is small. Considered and declined: a contract for `craft.EffortFor` so T4 could run beside T1 (the stub would be the function).

## Shared files

| File | Writers, by level |
| --- | --- |
| `schemas/project-layer.schema.json` | C1 (0), T3b (4), with an edge |
| `internal/config/scope.go` | C1 (0), T3a (3), with an edge |
| `internal/config/levels.go` | T3a (3), T3d (4), with an edge |
| `internal/cli/models_use.go`, `internal/cli/writers_models_use.go` | T5 (2), T3d (4), with an edge |
| `website/content/cli-reference.md` | T5 (2), T6 (3), with an edge |

No level holds two writers of one file.

## Graph read

`fugaro plan graph --plan docs/craft-effort/implementation-plan.md` (0.44.0) reads the graph without a refusal: 14 tasks in 6 levels, critical path C1 → T1 → T4 → T3a → T3b → D1, bottleneck C1, no edge broken. This build printed no estimate line, so the plan quotes none; an estimate would be informational and reserve no budget.

## Checks

Check 1460 (owner, live): an engine's coder effort reaches the implement stage and the record.

## Considered and declined

- Keeping the task's per-run effort (D4611).
- A repository tighten-only effort (D4612).
- A task format version 2 (D4611 as amended: a bump would fence every older image).
- Lifting the level effort key (D4614 as amended: it would end the runs of every repository still carrying it).
- Two releases or a launch gate for the older images (D4620).
- Effort for the background model (out of scope, spec).
