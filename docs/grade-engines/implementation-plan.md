# Grades pick an engine: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (D4570–D4579). **Nothing is implemented. No task is approved**: each one needs the owner's explicit go. K1 and K2 touch the credentials path and land on the owner's word.

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md`; `.claude/rules/credentials-service.md` (K1, K2). `internal/cli` is opted in to test labels: every new `internal/cli/*_test.go` carries `//fugaro:labels`.
- The CLI reference is generated: a task that changes CLI help runs `go run ./ee/clidoc` and commits `website/content/cli-reference.md`. U1 and C1 both do, so C1 waits for U1.
- D1 edits a plugin skill, so it goes to the security reviewer, and the plugin tests check every flag it names against the CLI.
- Always: targeted tests (`go test <pkg> -run '<names>' -count=1`), `go build ./... && gofmt -l . && go vet ./...`, `go test ./internal/cli/ -run Docs` when a doc or pinned string changes. Hermetic tests, placeholder model IDs (`vendor/model-a`).
- Expand, then contract: the tree builds after every task. E1 adds the engine pick beside the grade, and nothing renames or deletes a type another task still uses. Each consumer stops reading grades in its own task. X1a, X1b and X1c delete the types only after every reader is gone. M1 reads the old values as raw YAML and JSON, never through the types, so the deletion cannot break the migration. L1 and X1a keep a file that still holds `model_grades` loadable: both decoders are strict (`KnownFields`), so a dropped field would refuse the file before M1 could migrate it.
- Each task updates the tests its change breaks; the ones the review found are listed per task.
- Never: a version bump of the task format (`model_grade` stays, retired, D4577); a credential on an engine (D4131); a confirmation prompt in update.
- Messages: one line, under about 140 characters.

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| Two engines with one strength are refused at publish, naming both | S1 `TestEnginesStrengthUnique` |
| Rung 2 picks the next strength up; critical, hotfix and a critical-path item pick the highest; no engine or no strength takes the lowest; nothing above refuses | E1 `TestPickEngine*` |
| A rung-2 launch carries the picked engine as `task.Engine` and no grade | O1 `TestLadderLaunchCarriesTheEngine` |
| A run whose task names `model_grade` is refused at bootstrap, naming `--engine`; a stored task with one still decodes | R1 `TestTaskWithModelGradeIsRefused`, X1c `TestStoredTaskWithModelGradeDecodes` |
| `fugaro update` turns grades into `grade-strong`/`grade-strongest` and drops `model_grades`; an installation at the previous release converges; a run in flight is left alone | M1 `TestUpdateMigratesGradesToEngines`, `TestUpdateConvergesFromGrades`, existing `TestUpdateLeavesARunInFlightRunning` |
| A local config or project layer that still holds `model_grades` loads, with one line | L1 `TestLocalConfigWithModelGradesLoads`, X1a `TestLayerWithModelGradesLoads` |
| A handed access or record that still holds `grades` is read without error, and the member is ignored | K1 `TestResolvedWithGradesReads`, K2 `TestRepoAccessWithGradesReads` |

## Tasks

### S1: engine strength (contract)

- Change: `config.Engine` gains `Strength *int` (`yaml:"strength,omitempty"`), not inherited through `extends`. `ValidateEngines` refuses a strength below 1 and two engines with one strength, naming both. Both schemas describe it.
- Files: `internal/config/engines.go`, `internal/config/engines_validate.go`, `internal/config/engines_validate_test.go`, `schemas/project-layer.schema.json`, `schemas/settings.schema.json`.
- Acceptance: a catalog with unique strengths validates; a duplicate is one problem naming both engines; an engine with no strength is unchanged.
- Verification: `go test ./internal/config/ ./internal/localcfg/ ./schemas/ -run 'Engine|Schema' -count=1`.
- Tier: small.

### E1: the ladder's engine pick (escalation, expand)

- Change: add `escalation.Pick` (`next`, `highest`), `Row.Pick` (`next` for poc, startup and pro; `highest` for critical and hotfix), `Step.Pick`, and `r2Pick`, which raises a critical-path item to `highest`. Add `PickEngine(strengths map[string]int, current string, p Pick) (string, bool)`, a pure function under D4572 and D4573. `Grade`, `Row.Grade`, `Step.Grade` and `r2Grade` stay, still filled, until X1c.
- Files: `internal/escalation/rung.go`, `internal/escalation/thresholds.go`, `internal/escalation/decide.go`, `internal/escalation/pick.go` (new), `internal/escalation/pick_test.go` (new).
- Acceptance: `TestPickEngineNext`, `TestPickEngineHighest`, `TestPickEngineNoBaselineTakesLowest`, `TestPickEngineNothingAboveRefuses`, `TestPickEngineNoStrengthsRefuses`; `Decide` fills `Step.Pick` beside `Step.Grade`; the existing decide and threshold tests pass unchanged.
- Verification: `go test ./internal/escalation/ -count=1`.
- Tier: small.

### L1: the local config retires its grade keys

- Change: `escalation.r2_coder` and `escalation.merge_judge` are read, warned about once ("retired: rung 2 picks an engine by strength") and ignored; `R2Coder` stops overriding the rigor row. `model_grades` becomes a retired key folded on read (the `foldRetiredServedFacts` pattern): the file still loads, one line names `fugaro update`, and nothing validates or publishes it. Its `projectkeys.go` row goes. M1 reads the block from the file itself.
- Files: `internal/localcfg/escalation.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/projectkeys.go`, `internal/localcfg/grades_retired_test.go` (new); also `escalation_test.go` and `cascade_carrier_test.go`.
- Acceptance: `TestLocalConfigWithModelGradesLoads`, `TestRetiredEscalationKeysWarnOnce`; thresholds come from the rigor defaults.
- Verification: `go test ./internal/localcfg/ -count=1`.
- Tier: medium.

### R1: the runner drops grades

- Change: delete `applyGrade` and its call. A run whose task names `model_grade` is refused at bootstrap: "model_grade is retired: launch with --engine NAME". This is the only refusal; a stored task keeps decoding (X1c). Delete `gradesOf` and the ceiling's grades (`policy.go`), and the challenger arm's grade refusal (`shadow.go`). Delete `grade_internal_test.go`; update `craftmodel_test.go`, `engine_internal_test.go`, `shadow_test.go` and `poolchoice_internal_test.go`.
- Files: `internal/runner/routing.go`, `internal/runner/policy.go`, `internal/runner/shadow.go`, `internal/runner/grade_internal_test.go`, `internal/runner/model_grade_retired_test.go` (new), and the four tests above.
- Acceptance: no runner code reads `ModelGrade` except the refusal; a run with no grade is unchanged.
- Verification: `go test -race ./internal/runner/ -run 'TestTaskWithModelGradeIsRefused|TestRouting|TestShadow|TestCraft|TestEngine|TestPool' -count=1`.
- Tier: medium.

### K2: the credentials wire stops speaking grades (security path)

- Change: `creds.RepoAccess` reads a `grades` member and ignores it, and never writes one; `AccessForGrade` goes. `HeaderAccessGrade` and `ValidAccessGrade` go from `internal/credsvc/access_wire.go`, and `HeaderAccessGrade` from `internal/gateway/accesswire.go`. Neither header has a reader today (reconciliation F3).
- Files: `internal/creds/repoaccess.go`, `internal/creds/repoaccess_test.go`, `internal/credsvc/access_wire.go`, `internal/credsvc/access_wire_test.go`, `internal/gateway/accesswire.go`.
- Acceptance: `TestRepoAccessWithGradesReads`: a stored record that holds `grades` reads, and the rewrite has none.
- Verification: `go test ./internal/creds/ -run 'TestTheRecord|TestRepoAccess' -count=1`; `go test ./internal/credsvc/ -run 'TestTheAccessHeader|TestTheGatewayAndTheService' -count=1`; `go build ./internal/gateway/`.
- Tier: small.

### U1: the CLI's grade commands go

- Change: delete `fugaro accounts grade` (`accounts_craft.go`; `TestGradeAccessIsRetired` goes). Turn `model_grades.*.access` in `writers_craft_access.go` into a retired writer naming `fugaro engines set --strength`. Drop the grade's model from `launchRunModels` (`run.go`). Delete the release gates `taskGradeSince` and `modelGradesSince` (`recipes_skew.go`) with `task_grade_skew_test.go`, `model_grades_skew_test.go` and the grade cases of `dead_keys_skew_test.go`. `orchestrator_launcher.go`'s refusal of `model_grade` stays. Regenerate the CLI reference.
- Files: `internal/cli/accounts_craft.go`, `internal/cli/writers_craft_access.go`, `internal/cli/run.go`, `internal/cli/recipes_skew.go`, `website/content/cli-reference.md`, and the tests above.
- Acceptance: `fugaro accounts grade` is an unknown command; a launch's model list holds no grade's model.
- Verification: `go test ./internal/cli/ -run 'TestAccounts|TestCraftAccess|TestWriters|TestLaunchRunModels|Skew|Docs' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Tier: medium.

### U2: publishing and settings writes stop carrying grades

- Change: `fugaro project policy publish` no longer writes `model_grades` into the node (`project_cmd.go`). The init migrate and publish paths drop their grade handling (`init_policy_migrate.go`, `init_policy_publish.go`). `sharedcfg.go`'s carrier list drops `model_grades`. `settings_set.go` drops `model_grades` from its layer blocks and `escalation.modes.*.r2_coder`.
- Files: `internal/cli/project_cmd.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/cli/sharedcfg.go`, `internal/cli/settings_set.go`; tests `project_policy_test.go`, `project_reconcile_test.go`, `sharedcfg_test.go`, `policy_loosening_grants_test.go`, `init_policy_*_test.go`.
- Acceptance: a published node has no `model_grades` member; `fugaro settings set` refuses a grade key as unknown.
- Verification: `go test ./internal/cli/ -run 'TestProjectPolicy|TestReconcile|TestPublishShared|TestInitConfig|TestGrant|TestFollowup|TestCeiling|TestUpdatePublishes|TestUpdatePolicyStage|TestUpdateMigratesAV3|TestUpdateMigration|TestSettingsSet' -count=1`.
- Tier: medium.

### C1: engines get a strength from the CLI

- Change: `fugaro engines set NAME --strength N`; `fugaro engines list` prints the strength. Regenerate the CLI reference.
- Files: `internal/cli/engines_set.go`, `internal/cli/engines.go`, `website/content/cli-reference.md`, `internal/cli/engines_strength_test.go` (new).
- Acceptance: the flag writes `defaults.engines.NAME.strength`; a duplicate strength is refused naming the other engine; the list shows it.
- Verification: `go test ./internal/cli/ -run 'TestEngines' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Depends on: S1 (the field), U1 (the CLI reference).
- Tier: small.

### M1: update migrates grades to engines

- Change: a step of `fugaro update` that runs before the policy publish step (the publish `routingForPublish` feeds, `update_routing_migrate.go`), so the node it publishes already holds the engines. It reads `model_grades` as raw YAML from the local config and the project layer's `defaults.model_grades`, and, when neither has one, the published node's `model_grades` member as raw JSON. It writes `grade-strong` (strength 10) and `grade-strongest` (strength 20), each `crafts: {coder: {model: <grade's model>}}`, and removes the blocks it read. A name already taken keeps its engine and prints one line; a grade's access prints one line naming `fugaro routing set`. With no grade anywhere it is silent and does nothing. It changes nothing a run in flight holds: each run carries its own copy of the layer, and none carries a grade from the ladder (F2).
- Files: `internal/cli/update_grades_migrate.go` (new), `internal/cli/update.go` (the step), `internal/cli/update_grades_migrate_test.go` (new), `internal/cli/update_converge_test.go`.
- Acceptance: `TestUpdateMigratesGradesToEngines`, `TestUpdateGradeMigrationNameTaken`, `TestUpdateGradeMigrationIdempotent`, `TestUpdateGradeMigrationFromTheNode`, `TestUpdateConvergesFromGrades`; `TestUpdateLeavesARunInFlightRunning` still passes.
- Verification: `go test ./internal/cli/ -run 'TestUpdate.*Grade|TestUpdateConverges|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Depends on: S1.
- Tier: medium.

### O1: the orchestrator launches rung 2 on an engine

- Change: `LadderRequest.Grade` becomes `LadderRequest.Engine`, filled by `escalation.PickEngine` from `Step.Pick`. The catalog's strengths and the item's resolved engine come through a new `LadderSeams` read; resolving the item's engine is that seam's implementer's job, and the launcher is still unwired (F2). A refused pick ends the item's turn naming the fix. The launch line says "at engine NAME". The `LadderRequest` comment says the engine, like the grade before it, belongs to the ladder run's own task and never to the item's approved spec; the attempt launcher's refusal of an engine (`orchestrator_launcher.go`) is about the item's attempts and stays.
- Files: `internal/orchestrator/escalate_launch.go`, `internal/orchestrator/escalate_launch_test.go`.
- Acceptance: `TestLadderLaunchCarriesTheEngine`, `TestLadderPickRefusalNamesTheFix`.
- Verification: `go test ./internal/orchestrator/ -run 'TestLadder|TestEscalate' -count=1`.
- Depends on: E1.
- Tier: small.

### K1: the access resolution stops reading grades (security path)

- Change: `craft.Resolved.Grades` is read and ignored, never written (`access.go`). `LegacyInput.Grades` goes, and `LegacyAccess` and the access stub lose their `grade` parameter and grade rule (`legacy.go`, `craft/access_stub.go`). Their callers follow: `runner/access_stub.go`, and `cli/update_routing_migrate.go`, whose grade loop and `LegacyInput.Grades` write also go.
- Files: `internal/craft/access.go`, `internal/craft/legacy.go`, `internal/craft/access_stub.go`, `internal/runner/access_stub.go`, `internal/cli/update_routing_migrate.go`, their tests.
- Acceptance: `TestResolvedWithGradesReads`: a handed access holding `grades` parses; no access path takes a grade.
- Verification: `go test ./internal/craft/ -count=1`; `go test ./internal/runner/ -run 'TestTheStubAccessor' -count=1`; `go test ./internal/cli/ -run 'TestMigrationReads|TestUpdateMigratesToTheTable' -count=1`.
- Depends on: R1 (`internal/runner` is R1's at level 0).
- Tier: medium.

### X2: the policy and the node stop holding grades

- Change: delete `internal/policy/grades.go`, `Layer.Grades` (`policy.go`) and the merge's grade step (`merge.go`). Delete `internal/projectpolicy/modelgrades.go`; the node reader skips a `model_grades` member it meets (the "ignore what you do not know" rule). The V6 to V7 comments in `projectpolicy/version.go` and `migrate.go` stay.
- Files: `internal/policy/grades.go`, `internal/policy/policy.go`, `internal/policy/merge.go`, `internal/projectpolicy/modelgrades.go`, `internal/projectpolicy/policy.go`, their tests.
- Acceptance: `TestNodeWithModelGradesDecodes`: a node published by the previous release, `model_grades` included, decodes.
- Verification: `go test ./internal/policy/ ./internal/projectpolicy/ -count=1`.
- Depends on: R1, U2.
- Tier: small.

### X1a: config deletes the grade types

- Change: delete `internal/config/grades.go` and `Config.ModelGrades`. `model_grades` in a repository file stays a lifted key, now pointing at `fugaro engines set --strength` (`lifted.go`). `defaults.model_grades` in a project layer, which has no lift, becomes a retired member the strict decoder skips with one line naming `fugaro update` (`layer.go`). Their scope and validation rows go. Update the `dead_keys`, `lifted_*`, `retired_*` and `scope_*` tests and `internal/testutil/pins_test.go`.
- Files: `internal/config/grades.go`, `internal/config/config.go`, `internal/config/layer.go`, `internal/config/validate.go`, `internal/config/lifted.go`, `internal/config/scope.go`, and the tests above.
- Acceptance: `go build ./...` with no grade type left; `TestLayerWithModelGradesLoads`; a repository file that writes `model_grades` loads with the lifted line.
- Verification: `go build ./... && go vet ./...`; `go test ./internal/config/ ./internal/testutil/ -count=1`.
- Depends on: R1, K1, K2, U1, U2, M1, L1, X2.
- Tier: medium.

### X1c: the ladder and the task contract

- Change: delete `escalation.Grade`, `Grades`, `KnownGrade`, `Row.Grade`, `Step.Grade` and `r2Grade` (`rung.go`, `thresholds.go`, `decide.go`), and their cases in `decide_test.go` and `thresholds_test.go`. `task.Spec.ModelGrade` becomes a plain string marked retired (`task.go`): `Validate` accepts any value so a stored task keeps decoding, and `GradeList` goes. `testdata/task/valid/model-grade.json` stays valid; `invalid/model-grade-unknown.json` moves to `valid/`.
- Files: `internal/escalation/rung.go`, `internal/escalation/thresholds.go`, `internal/escalation/decide.go`, `internal/task/task.go`, `testdata/task/invalid/model-grade-unknown.json`, and the tests above.
- Acceptance: `TestStoredTaskWithModelGradeDecodes`; nothing outside `task.go` names `escalation.Grade`.
- Verification: `go build ./... && go vet ./...`; `go test ./internal/escalation/ ./internal/task/ -count=1`.
- Depends on: R1, U1, L1, O1.
- Tier: small.

### X1b: schemas and settings

- Change: drop `model_grades` from `fugaro.schema.json`, `project-layer.schema.json` and `settings.schema.json`, and mark `model_grade` retired in `task.schema.json`. In `internal/settings`, the `layer.defaults.model_grades.*` rows (`meta_layer.go`), the grade, `r2_coder` and `merge_judge` rows (`meta_agent.go`, `registry.go`) go, with `registry_test.go`. Update `schemas/schemas_test.go`. `run-summary.schema.json` keeps its description.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/settings.schema.json`, `schemas/task.schema.json`, `internal/settings/meta_layer.go`, `internal/settings/meta_agent.go`, `internal/settings/registry.go`, and the tests above.
- Acceptance: the schema tests pass; `fugaro settings` lists no grade key.
- Verification: `go test ./schemas/ ./internal/settings/ -count=1`; `go test ./internal/cli/ -run 'TestSettings' -count=1`.
- Depends on: X1a.
- Tier: small (all deletions or one-line edits).

### V1: owner checks

- Change: checks 885, 910, 911 and 912 assert on `model_grades` as a retired or lifted key. Update their scripts and `_test.sh` files to the new lifted line, and note it in their `docs/gcp-live-checklist.md` rows. No check is added.
- Files: `scripts/live-checks/check-885-retired-keys.sh`, `check-910-lift-snapshot.sh`, `check-911-lift-compare.sh` (test only), `check-912-lift-refusal.sh`, their `_test.sh` files, `docs/gcp-live-checklist.md`.
- Acceptance: each `_test.sh` passes against the new wording.
- Verification: `for t in scripts/live-checks/check-{885,910,911,912}-*_test.sh; do bash "$t" || exit 1; done`.
- Depends on: X1a.
- Tier: small.

### D1: docs

- Change: the plugin skill's escalation reference names engines and strength instead of grades (`plugin/skills/working/reference/escalation.md`). Add one amendment line each to docs/outer-loop-escalation (D2033 and D2039 are replaced by D4570–D4573) and to docs/engines (`strength`). In `docs/multi-model.md` (around lines 343, 358 and 382) and `docs/project-layer.md`, the grade rows go. In the PR body, `### For operators` text for the release: run `fugaro update`, which turns grades into engines and says so.
- Files: `plugin/skills/working/reference/escalation.md`, `docs/outer-loop-escalation/reconciliation.md`, `docs/engines/README.md`, `docs/multi-model.md`, `docs/project-layer.md`.
- Acceptance: no live doc says a grade sets a model; `docs_project_layer_test.go` and `docs_config_management_test.go` pass.
- Verification: `go test ./internal/cli/ -run Docs -count=1`; `go test ./plugin/... -count=1`.
- Depends on: C1, X1b.
- Tier: small.

## Levels and critical path

- Level 0: S1, E1, L1, R1, K2, U1, U2.
- Level 1: C1, M1, O1, K1, X2.
- Level 2: X1a, X1c.
- Level 3: X1b, V1.
- Level 4: D1.
- Critical path, length 5: R1 → K1 → X1a → X1b → D1 (and R1 → X2 → X1a → X1b → D1).

## Contract-first pass

`planning.decoupling` is on. S1 is the contract: the `strength` field is all C1 and M1 need, so they start as soon as it lands. E1 is an expansion, so nothing waits for a rename: `PickEngine` takes a map of strengths, not the config type, and `Grade` stays until X1c. The edges into X1a, X1b and X1c are kept: a deletion needs every reader gone, which is behaviour, not interface. D1 → C1 is kept because the plugin tests check the flag exists.

## Shared files

| File | Writers, by level |
| --- | --- |
| `website/content/cli-reference.md` | U1 (0), C1 (1), with an edge |
| `schemas/project-layer.schema.json`, `schemas/settings.schema.json` | S1 (0), X1b (3) |
| `internal/escalation/{rung,thresholds,decide}.go` | E1 (0), X1c (2) |
| `internal/runner/*` | R1 (0), K1 (1), with an edge |

## Considered and declined

- Wiring the escalation ladder's launcher in production (F2): its own spec.
- An overlay of the grade's engine on the repository's (spec question 1): declined by D4574.
- A second refusal of `model_grade` in task validation: it would make stored tasks unreadable. The runner's bootstrap refusal is the only one.

## Review rounds

Round 1 found: verification names that matched no test; strict decoders that would refuse an unmigrated file before update could migrate it; a rename at level 0 that broke the build until level 3, now expand then contract; files and tests no task owned (`policy.Layer.Grades`, settings rows, `projectkeys.go`, the release gates in `recipes_skew.go`, owner checks, task fixtures); and where M1 runs. Its reading that D4574 contradicts the ladder's "never changes the spec" rule was checked and does not hold: that rule is about the item's approved attempt, and O1 rewords the comment.

## Graph read

`fugaro plan graph` reads the graph with no refusal: 17 tasks, 23 edges, 5 levels, critical path R1 → K1 → X1a → X1b → D1, bottleneck R1. No edge is broken by a contract beyond S1, which is a task of its own. The read prints no estimate line for this plan; nothing is reserved either way.
