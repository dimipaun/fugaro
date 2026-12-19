# Grades pick an engine: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (D4570–D4579). **Nothing is implemented. No task is approved**: each one needs the owner's explicit go. K1 and K2 touch the credentials path and land on the owner's word.

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md`; `.claude/rules/credentials-service.md` (K1, K2). `internal/cli` is opted in to test labels: every new `internal/cli/*_test.go` carries `//fugaro:labels`.
- The CLI reference is generated: a task that changes CLI help runs `go run ./ee/clidoc` and commits `website/content/cli-reference.md`. U1 and C1 both do, so C1 waits for U1.
- D1 edits a plugin skill, so it goes to the security reviewer, and the plugin tests check every flag it names against the CLI.
- Always: targeted tests (`go test <pkg> -run '<names>' -count=1`), `go build ./... && gofmt -l . && go vet ./...`, `go test ./internal/cli/ -run Docs` when a doc or pinned string changes. Hermetic tests, placeholder model IDs (`vendor/model-a`).
- Expand, then contract: the tree builds after every task. E1 adds the engine pick beside the grade, and nothing renames or deletes a type another task still uses. Each consumer stops reading grades in its own task. X1a, X1b and X1c delete the types only after every reader is gone. M1 reads the old values as raw YAML and JSON, never through the types, so the deletion cannot break the migration. X1a keeps a file that still holds `model_grades` loadable: the local config and the project layer decode strictly (`KnownFields`), so X1a folds the key away before the strict decode, as `foldRetiredRepoAccounts` does for a retired key today (`internal/localcfg/localcfg.go`). The policy node keeps `model_grades` in its known keys, read and ignored, and the shared config's fence keeps forbidding it.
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
| A local config, project layer or published node that still holds `model_grades` loads, with one line where a person reads it | X1a `TestLocalConfigWithModelGradesLoads`, `TestLayerWithModelGradesLoads`, X2 `TestNodeWithModelGradesDecodes` |
| A handed access or record that still holds `grades` is read without error, and the member is ignored | K1 `TestResolvedWithGradesReads`, K2 `TestRepoAccessWithGradesReads` |

## Tasks

### S1: engine strength (contract)

- Change: `config.Engine` gains `Strength *int` (`yaml:"strength,omitempty"`), not inherited through `extends`. `ValidateEngines` refuses a strength below 1 and two engines with one strength, naming both.
- Files: `internal/config/engines.go`, `internal/config/engines_validate.go`, `internal/config/engines_validate_test.go`, `schemas/project-layer.schema.json`, `schemas/settings.schema.json` (the `strength` property only).
- Acceptance: a catalog with unique strengths validates; a duplicate is one problem naming both engines; an engine with no strength is unchanged.
- Verification: `go test ./internal/config/ ./internal/localcfg/ ./schemas/ -run 'Engine|Schema' -count=1`.
- Tier: small.

### E1: the ladder's engine pick (escalation, expand)

- Change: add `escalation.Pick` (`next`, `highest`) with `KnownPick`; `Row.Pick` (`next` for poc, startup and pro; `highest` for critical and hotfix), checked beside `KnownGrade` in the row validation (`decide.go`); `Step.Pick`; and `r2Pick`, which raises a critical-path item to `highest`. Add `PickEngine(strengths map[string]int, current string, p Pick) (string, bool)`, a pure function under D4572 and D4573. `Grade`, `Row.Grade`, `Step.Grade` and `r2Grade` stay, still filled, until X1c.
- Files: `internal/escalation/rung.go`, `internal/escalation/thresholds.go`, `internal/escalation/decide.go`, `internal/escalation/pick.go` (new), `internal/escalation/pick_test.go` (new).
- Acceptance: `TestPickEngineNext`, `TestPickEngineHighest`, `TestPickEngineNoBaselineTakesLowest`, `TestPickEngineNothingAboveRefuses`, `TestPickEngineNoStrengthsRefuses`, `TestRowRefusesAnUnknownPick`; the existing decide and threshold tests pass unchanged.
- Verification: `go test ./internal/escalation/ -count=1`.
- Tier: small.

### L1: the local config's escalation keys retire

- Change: `escalation.r2_coder` and `escalation.merge_judge` stay as decoded fields, marked retired, and are read by nothing: one warning ("retired: rung 2 picks an engine by strength"), and the rigor row is no longer overridden. `badEscalationGrade`, `escalationGradeNames`, `escalationGrade` and `EscalationMergeJudge` go, so nothing in `internal/localcfg` names `escalation.Grade`. `localcfg.Config.ModelGrades` is not touched here (X1a).
- Files: `internal/localcfg/escalation.go`, `internal/localcfg/escalation_test.go`, `internal/localcfg/escalation_retired_test.go` (new).
- Acceptance: `TestRetiredEscalationKeysWarnOnce`; thresholds come from the rigor defaults; `git grep -n 'escalation.Grade' -- internal/localcfg` finds nothing.
- Verification: `go test ./internal/localcfg/ -run 'Escalation' -count=1`.
- Tier: small.

### R1: the runner drops grades

- Change: delete `applyGrade` and its call. A run whose task names `model_grade` is refused at bootstrap: "model_grade is retired: launch with --engine NAME". This is the only refusal; a stored task keeps decoding (X1c). Delete `gradesOf` and the ceiling's grades (`policy.go`), and the challenger arm's grade refusal (`shadow.go`). Delete `grade_internal_test.go`; in `craftmodel_test.go`, `engine_internal_test.go`, `shadow_test.go` and `poolchoice_internal_test.go`, drop the grade cases and write any task grade as a string literal, never `escalation.Strong`, which X1c deletes.
- Files: `internal/runner/routing.go`, `internal/runner/policy.go`, `internal/runner/shadow.go`, `internal/runner/grade_internal_test.go`, `internal/runner/model_grade_retired_test.go` (new), and the four tests above.
- Acceptance: `TestTaskWithModelGradeIsRefused`; no runner code reads `ModelGrade` except the refusal; a run with no grade is unchanged.
- Verification: `go test -race ./internal/runner/ -run 'TestTaskWithModelGradeIsRefused|TestRouting|TestShadow|TestCraft|TestEngine|TestPool' -count=1`.
- Tier: medium.

### K2: the credentials wire stops speaking grades (security path)

- Change: `creds.RepoAccess` reads a `grades` member and ignores it, and never writes one; `AccessForGrade` goes. `HeaderAccessGrade` and `ValidAccessGrade` go from `internal/credsvc/access_wire.go`, and `HeaderAccessGrade` from `internal/gateway/accesswire.go`. Neither header has a reader today (reconciliation F3).
- Files: `internal/creds/repoaccess.go`, `internal/creds/repoaccess_test.go`, `internal/credsvc/access_wire.go`, `internal/credsvc/access_wire_test.go`, `internal/gateway/accesswire.go`.
- Acceptance: `TestRepoAccessWithGradesReads` (new): a stored record that holds `grades` reads, and the rewrite has none.
- Verification: `go test ./internal/creds/ -run 'TestTheRecord|TestRepoAccess' -count=1`; `go test ./internal/credsvc/ -run 'TestTheAccessHeader|TestTheGatewayAndTheService' -count=1`; `go build ./internal/gateway/`.
- Tier: small.

### U1: the CLI's grade commands go

- Change: delete `fugaro accounts grade` (`accounts_craft.go`; `TestGradeAccessIsRetired` goes). Turn `model_grades.*.access` in `writers_craft_access.go` into a retired writer naming `fugaro engines set --strength`. Drop the grade's model from `launchRunModels` (`run.go`). Delete the release gates `taskGradeSince` and `modelGradesSince` (`recipes_skew.go`) with `task_grade_skew_test.go`, `model_grades_skew_test.go` and the grade cases of `dead_keys_skew_test.go`. Update the grade rows of `accounts_routing_test.go` and of `testdata/writer_gaps.golden`. `orchestrator_launcher.go`'s refusal of `model_grade` stays. Regenerate the CLI reference.
- Files: `internal/cli/accounts_craft.go`, `internal/cli/writers_craft_access.go`, `internal/cli/run.go`, `internal/cli/recipes_skew.go`, `internal/cli/testdata/writer_gaps.golden`, `website/content/cli-reference.md`, and the tests above.
- Acceptance: `fugaro accounts grade` is an unknown command; a launch's model list holds no grade's model.
- Verification: `go test ./internal/cli/ -run 'TestAccounts|TestCraftAccess|TestWriter|TestLaunchRunModels|Skew|Docs' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Tier: medium.

### U2: publishing stops carrying grades

- Change: `fugaro project policy publish` no longer writes `model_grades` into the node (`project_cmd.go`), and the init migrate and publish paths drop their grade handling (`init_policy_migrate.go`, `init_policy_publish.go`). Nothing in them reads `localcfg.Config.ModelGrades` afterwards, `sharedcfg.go:746` included. `sharedForbidden` keeps `model_grades`: it fences a bucket file an admin can write. `settings_set.go` drops `model_grades` from its layer blocks and `escalation.modes.*.r2_coder`. `TestUpdateKeepsAHandWrittenModelGrades` (`update_converge_test.go`) becomes a test that publish drops the block.
- Files: `internal/cli/project_cmd.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/cli/sharedcfg.go`, `internal/cli/settings_set.go`; tests `project_policy_test.go`, `project_reconcile_test.go`, `sharedcfg_test.go`, `policy_loosening_grants_test.go`, `init_policy_publish_test.go`, `init_policy_migrate_test.go`, `update_converge_test.go`.
- Acceptance: a published node has no `model_grades` member; `fugaro settings set` refuses a grade key as unknown; the shared fence still refuses `model_grades`.
- Verification: `go test ./internal/cli/ -run 'TestProjectPolicy|TestReconcile|TestPublishShared|TestInitConfig|TestGrant|TestFollowup|TestCeiling|TestUpdatePublishes|TestUpdatePolicyStage|TestUpdateMigratesAV3|TestUpdateMigration|TestUpdateKeeps|TestSettingsSet' -count=1`.
- Tier: medium.

### X1b: settings rows go

- Change: in `internal/settings`, the `layer.defaults.model_grades.*` rows (`meta_layer.go`) and the grade, `model_grades.*`, `r2_coder` and `merge_judge` rows (`meta_agent.go`, including `metaEscalationGrades`; `registry.go`) go, with `registry_test.go` and their lines in `testdata/writer_gaps.golden`.
- Files: `internal/settings/meta_layer.go`, `internal/settings/meta_agent.go`, `internal/settings/registry.go`, `internal/settings/registry_test.go`, `internal/cli/testdata/writer_gaps.golden`.
- Acceptance: `fugaro settings` lists no grade key; nothing in `internal/settings` names `escalation.Grade`.
- Verification: `go test ./internal/settings/ -count=1`; `go test ./internal/cli/ -run 'TestSettings|TestWriter' -count=1`.
- Depends on: U1 (the golden file), U2 (`settings_set.go` reads these rows).
- Tier: small.

### C1: engines get a strength from the CLI

- Change: `fugaro engines set NAME --strength N`; `fugaro engines list` prints the strength. Regenerate the CLI reference.
- Files: `internal/cli/engines_set.go`, `internal/cli/engines.go`, `website/content/cli-reference.md`, `internal/cli/engines_strength_test.go` (new).
- Acceptance: the flag writes `defaults.engines.NAME.strength`; a duplicate strength is refused naming the other engine; the list shows it.
- Verification: `go test ./internal/cli/ -run 'TestEngines' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Depends on: S1 (the field), U1 (the CLI reference).
- Tier: small.

### M1: update migrates grades to engines

- Change: the migration runs inside update's policy stage, on the copy of the local config `policyMigrateStage.plan` hands `routingForPublish` (`init_policy_migrate.go`, `update_routing_migrate.go`), so the node the stage publishes already holds the engines. It reads `model_grades` as raw YAML from the local config file and from the project layer file the stage publishes (`defaults.model_grades`), and, when neither has one, the published node's raw `model_grades` member (`readPolicyNode`). It writes `grade-strong` (strength 10) and `grade-strongest` (strength 20), each `crafts: {coder: {model: <grade's model>}}`, and removes the blocks it read. A name already taken keeps its engine and prints one line. A strength already taken (10 or 20) leaves the migrated engine without a strength and prints one line naming `fugaro engines set grade-strong --strength N`, so nothing is lost and the publish is not refused; a grade's access prints one line naming `fugaro routing set`. With no grade anywhere it is silent and does nothing. It changes nothing a run in flight holds: each run carries its own copy of the layer, and none carries a grade from the ladder (F2).
- Files: `internal/cli/update_grades_migrate.go` (new), `internal/cli/init_policy_migrate.go` (the hook in the stage's plan), `internal/cli/update_grades_migrate_test.go` (new).
- Acceptance: `TestUpdateMigratesGradesToEngines`, `TestUpdateGradeMigrationNameTaken`, `TestUpdateGradeMigrationStrengthTaken`, `TestUpdateGradeMigrationIdempotent`, `TestUpdateGradeMigrationFromTheNode`, `TestUpdateConvergesFromGrades`; `TestUpdateLeavesARunInFlightRunning` still passes.
- Verification: `go test ./internal/cli/ -run 'TestUpdate.*Grade|TestUpdateConverges|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Depends on: S1 (the field), U2 (`init_policy_migrate.go`).
- Tier: medium.

### O1: the orchestrator launches rung 2 on an engine

- Change: `LadderRequest.Grade` becomes `LadderRequest.Engine`, filled by `escalation.PickEngine` from `Step.Pick`. The catalog's strengths and the item's resolved engine come through a new `LadderSeams` read; resolving the item's engine is that seam's implementer's job, and the launcher is still unwired (F2). A refused pick ends the item's turn naming the fix. The launch line says "at engine NAME". The `LadderRequest` comment says the engine, like the grade before it, belongs to the ladder run's own task and never to the item's approved spec; the attempt launcher's refusal of an engine (`orchestrator_launcher.go`) is about the item's attempts and stays.
- Files: `internal/orchestrator/escalate_launch.go`, `internal/orchestrator/escalate_launch_test.go`.
- Acceptance: `TestLadderLaunchCarriesTheEngine`, `TestLadderPickRefusalNamesTheFix`.
- Verification: `go test ./internal/orchestrator/ -run 'TestLadder' -count=1`.
- Depends on: E1.
- Tier: small.

### K1: the access resolution stops reading grades (security path)

- Change: `craft.Resolved.Grades` is read and ignored, never written (`access.go`). `LegacyInput.Grades` goes, and `LegacyAccess`, `Resolver.AccessFor` and the access stub lose their `grade` parameter and grade rule (`legacy.go`, `access.go`, `craft/access_stub.go`). Their callers follow: `runner/access_stub.go`, `cli/update_routing_migrate.go` (whose grade loop and `LegacyInput.Grades` write also go) and `credsvc/access_key_test.go`.
- Files: `internal/craft/access.go`, `internal/craft/legacy.go`, `internal/craft/access_stub.go`, `internal/runner/access_stub.go`, `internal/cli/update_routing_migrate.go`, `internal/credsvc/access_key_test.go`, and their own tests.
- Acceptance: `TestResolvedWithGradesReads`: a handed access holding `grades` parses; no access path takes a grade.
- Verification: `go test ./internal/craft/ -count=1`; `go test ./internal/runner/ -run 'TestTheStubAccessor' -count=1`; `go test ./internal/credsvc/ -run 'Access' -count=1`; `go test ./internal/cli/ -run 'TestMigrationReads|TestUpdateMigratesToTheTable' -count=1`.
- Depends on: R1 (`internal/runner` is R1's at level 0), M1 (`update_routing_migrate.go`'s seam M1 uses).
- Tier: medium.

### X2: the policy and the node stop holding grades

- Change: delete `internal/policy/grades.go`, `Layer.Grades` (`policy.go`) and the merge's grade step (`merge.go`). Delete `internal/projectpolicy/modelgrades.go` and `Policy.ModelGrades`, but keep `model_grades` in `knownTopLevelKeys`, read and ignored: a node the previous release published still decodes, and update, launch and publish do not refuse it as an unknown key. The V6 to V7 comments in `projectpolicy/version.go` and `migrate.go` stay.
- Files: `internal/policy/grades.go`, `internal/policy/policy.go`, `internal/policy/merge.go`, `internal/projectpolicy/modelgrades.go`, `internal/projectpolicy/policy.go`, their tests.
- Acceptance: `TestNodeWithModelGradesDecodes`: such a node decodes with no unknown key.
- Verification: `go test ./internal/policy/ ./internal/projectpolicy/ -count=1`; `go test ./internal/cli/ -run 'TestUpdateMigratesAV3|TestUpdatePolicyStage' -count=1`.
- Depends on: R1, U2, M1 (M1 reads the raw member before this deletes the typed one).
- Tier: small.

### X1a: config deletes the grade types

- Change: delete `internal/config/grades.go`, `Config.ModelGrades`, the project layer's `Defaults.ModelGrades` and `localcfg.Config.ModelGrades` (with `shared.go`'s line and `projectkeys.go`'s row). Before the strict decode, the project layer and the local config fold `model_grades` away with one line naming `fugaro update`: a new top-level fold in `localcfg.go` (the `foldRetiredRepoAccounts` family) and the same fold in `ParseProjectLayer` (`layer.go`). `model_grades` in a repository file stays a lifted key, now pointing at `fugaro engines set --strength` (`lifted.go`). Their scope and validation rows go. Update the `dead_keys`, `lifted_*`, `retired_*` and `scope_*` tests, `internal/testutil/pins_test.go`, `localcfg/cascade_carrier_test.go` and `cli/sharedcfg_test.go`'s grade line.
- Files: `internal/config/grades.go`, `internal/config/config.go`, `internal/config/layer.go`, `internal/config/validate.go`, `internal/config/lifted.go`, `internal/config/scope.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/projectkeys.go`, and the tests above.
- Acceptance: `go build ./...` with no grade type left; `TestLocalConfigWithModelGradesLoads`, `TestLayerWithModelGradesLoads`; a repository file that writes `model_grades` loads with the lifted line.
- Verification: `go build ./... && go vet ./...`; `go test ./internal/config/ ./internal/localcfg/ ./internal/testutil/ -count=1`; `go test ./internal/cli/ -run 'TestPublishShared|TestInitConfig|TestUpdate.*Grade|TestUpdateConvergesFromGrades' -count=1`, so M1's raw reads are checked after the fold.
- Depends on: R1, K1, K2, U1, U2, M1, X2, X1b.
- Tier: large.

### X1c: the ladder and the task contract

- Change: delete `escalation.Grade`, `Grades`, `KnownGrade`, `Strong`, `Strongest`, `Row.Grade`, `Step.Grade` and `r2Grade` (`rung.go`, `thresholds.go`, `decide.go`), and their cases in `decide_test.go` and `thresholds_test.go`. `task.Spec.ModelGrade` becomes a plain string marked retired (`task.go`): `Validate` accepts any value so a stored task keeps decoding, and `GradeList` goes. `testdata/task/valid/model-grade.json` stays valid; `invalid/model-grade-unknown.json` is deleted here and comes back under `valid/` in X1d, with the schema that admits it.
- Files: `internal/escalation/rung.go`, `internal/escalation/thresholds.go`, `internal/escalation/decide.go`, `internal/task/task.go`, `testdata/task/invalid/model-grade-unknown.json`, and the tests above.
- Acceptance: `TestStoredTaskWithModelGradeDecodes`; nothing names `escalation.Grade`.
- Verification: `go build ./... && go vet ./...`; `go test ./internal/escalation/ ./internal/task/ -count=1`.
- Depends on: R1, U1, L1, O1, X1b.
- Tier: small.

### X1d: schemas

- Change: drop `model_grades` from `fugaro.schema.json`, `project-layer.schema.json` and `settings.schema.json`, and mark `model_grade` retired in `task.schema.json`, dropping its enum. Add `testdata/task/valid/model-grade-unknown.json` (the file X1c deleted). Update `schemas/schemas_test.go`. `run-summary.schema.json` keeps its description.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/settings.schema.json`, `schemas/task.schema.json`, `schemas/schemas_test.go`, `testdata/task/valid/model-grade-unknown.json` (new).
- Acceptance: the schema tests pass.
- Verification: `go test ./schemas/ -count=1`.
- Depends on: X1a, X1c.
- Tier: small.

### V1: owner checks

- Change: checks 885, 910, 911 and 912 name `model_grades` (as a retired or lifted key, and `settings set model_grades.strong.model`). Update each script and its `_test.sh` to the new lifted line and to `fugaro engines set --strength`, and note it in their `docs/gcp-live-checklist.md` rows. No check is added.
- Files: `scripts/live-checks/check-885-retired-keys.sh`, `scripts/live-checks/check-910-lift-snapshot.sh`, `scripts/live-checks/check-911-lift-compare.sh`, `scripts/live-checks/check-912-lift-refusal.sh`, their `_test.sh` files, `docs/gcp-live-checklist.md`.
- Acceptance: each `_test.sh` passes against the new wording.
- Verification: `for t in scripts/live-checks/check-885-retired-keys_test.sh scripts/live-checks/check-910-lift-snapshot_test.sh scripts/live-checks/check-911-lift-compare_test.sh scripts/live-checks/check-912-lift-refusal_test.sh; do bash "$t" || exit 1; done`.
- Depends on: X1a, C1.
- Tier: small.

### D1: docs

- Change: the plugin skill's escalation reference names engines and strength instead of grades (`plugin/skills/working/reference/escalation.md`). Add one amendment line each to docs/outer-loop-escalation (D2033 and D2039 are replaced by D4570–D4573) and to docs/engines (`strength`). In `docs/multi-model.md` (around lines 343, 358 and 382) and `docs/project-layer.md`, the grade rows go, with the sentences `docs_project_layer_test.go` and `docs_config_management_test.go` pin. In the PR body, `### For operators` text for the release: run `fugaro update`, which turns grades into engines and says so.
- Files: `plugin/skills/working/reference/escalation.md`, `docs/outer-loop-escalation/reconciliation.md`, `docs/engines/README.md`, `docs/multi-model.md`, `docs/project-layer.md`, `internal/cli/docs_project_layer_test.go`, `internal/cli/docs_config_management_test.go`.
- Acceptance: no live doc says a grade sets a model.
- Verification: `go test ./internal/cli/ -run Docs -count=1`; `go test ./plugin/... -count=1`.
- Depends on: C1, X1d.
- Tier: small.

## Levels and critical path

- Level 0: S1, E1, L1, R1, K2, U1, U2.
- Level 1: C1, M1, O1, X1b.
- Level 2: K1, X2, X1c.
- Level 3: X1a.
- Level 4: X1d, V1.
- Level 5: D1.
- Critical path, length 6: S1 → M1 → K1 → X1a → X1d → D1 (tied with U2 → M1 → …). `fugaro plan graph` names S1 as the bottleneck.

## Contract-first pass

`planning.decoupling` is on. S1 is the contract: the `strength` field is all C1 and M1 need, so they start as soon as it lands. E1 is an expansion, so nothing waits for a rename: `PickEngine` takes a map of strengths, not the config type, and `Grade` stays until X1c. The edges into X1a, X1c and X1d are kept: a deletion needs every reader gone, which is behaviour, not interface. M1 → U2 and K1 → M1 are kept because they share a file. D1 → C1 is kept because the plugin tests check the flag exists.

## Release

The whole plan ships in one release, and no build is cut between U2 and M1: U2 stops publishing `model_grades`, and only M1 carries a grade held in the node into an engine.

## Shared files

| File | Writers, by level |
| --- | --- |
| `website/content/cli-reference.md` | U1 (0), C1 (1), with an edge |
| `internal/cli/testdata/writer_gaps.golden` | U1 (0), X1b (1), with an edge |
| `internal/cli/init_policy_migrate.go` | U2 (0), M1 (1), with an edge |
| `internal/cli/update_routing_migrate.go` | K1 (2), after M1, which reads it only |
| `schemas/project-layer.schema.json`, `schemas/settings.schema.json` | S1 (0), X1d (4) |
| `internal/escalation/{rung,thresholds,decide}.go` | E1 (0), X1c (2) |
| `internal/localcfg/escalation*.go`, `internal/localcfg/localcfg.go` | L1 (0), X1a (3) |
| `internal/runner/*` | R1 (0), K1 (2), with an edge |

## Considered and declined

- Wiring the escalation ladder's launcher in production (F2): its own spec.
- An overlay of the grade's engine on the repository's (spec question 1): declined by D4574.
- A second refusal of `model_grade` in task validation: it would make stored tasks unreadable. The runner's bootstrap refusal is the only one.
- Dropping `model_grades` from the policy node's known keys or the shared fence: either would refuse or admit what the previous release wrote.
- Historical contract docs that still describe `model_grades` (`docs/contracts/config-ownership.md`, `docs/credentials-belong-to-models/contract-access.md`, `docs/outer-loop-escalation/README.md`, `docs/repo-override-rulings/contract-lift-keys.md`): no test pins them; a follow-up at most.

## Review rounds

Round 1 found: verification names that matched no test; strict decoders that would refuse an unmigrated file before update could migrate it; a rename at level 0 that broke the build until level 3, now expand then contract; files and tests no task owned; and where M1 runs. Its reading that D4574 contradicts the ladder's "never changes the spec" rule was checked and does not hold: that rule is about the item's approved attempt, and O1 rewords the comment.

Round 3 found: a task fixture moved before the schema admitted it (now in X1d); a strength the owner already uses would collide with the migrated engines (now left unset with one line); M1's raw reads were not rechecked after X1a's fold; and L1's task text did not name the helpers it removes.

Round 2 found: the node's known keys and the shared fence must keep `model_grades`; the fold needs a new top-level member; four build breaks in the order (L1 against U2 and K1, settings rows after the deletions, and a converge test two tasks wrote), now fixed by moving the local config's field to X1a, the settings rows to X1b before the deletions, and the test to U2; and the unowned `access_key_test.go`, golden file, docs tests and owner-check scripts.

## Graph read

`fugaro plan graph` reads the graph with no refusal: 18 tasks, 31 edges, 6 levels, critical path S1 → M1 → K1 → X1a → X1d → D1. No edge is broken by a contract beyond S1, which is a task of its own. The read prints no estimate line for this plan; nothing is reserved either way.
