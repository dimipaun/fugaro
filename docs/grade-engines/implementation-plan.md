# Grades pick an engine: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (D4570–D4579). **Nothing is implemented. No task is approved**: each one needs the owner's explicit go. K1 and K2 touch the credentials path and land on the owner's word.

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md`; `.claude/rules/credentials-service.md` (K1, K2). `internal/cli` is opted in to test labels: every new `internal/cli/*_test.go` carries `//fugaro:labels`.
- The CLI reference is generated: a task that changes CLI help runs `go run ./ee/clidoc` and commits `website/content/cli-reference.md`. U1 and C1 both do, so C1 waits for U1.
- D1 edits a plugin skill, so it goes to the security reviewer, and the plugin tests check every flag it names against the CLI.
- Always: targeted tests (`go test <pkg> -run '<names>' -count=1`), `go build ./... && gofmt -l . && go vet ./...`, `go test ./internal/cli/ -run Docs` when a doc or pinned string changes. Hermetic tests, placeholder model IDs (`vendor/model-a`).
- Removal order: each task stops one consumer reading grades. X1a deletes the types only after every reader is gone. M1 reads the old values from raw YAML, never through the types, so the deletion cannot break the migration.
- Never: a version bump of the task format (`model_grade` stays, retired, D4577); a credential on an engine (D4131); a confirmation prompt in update.
- Messages: one line, under about 140 characters.

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| Two engines with one strength are refused at publish, naming both | S1 `TestEnginesStrengthUnique` |
| Rung 2 picks the next strength up; critical, hotfix and a critical-path item pick the highest; no engine or no strength takes the lowest; nothing above refuses | E1 `TestPickEngine*` |
| A rung-2 launch carries the picked engine as `task.Engine` and no grade | O1 `TestLadderLaunchCarriesTheEngine` |
| A task with `model_grade` is refused, naming `--engine` | R1 `TestTaskWithModelGradeIsRefused` |
| `fugaro update` turns grades into `grade-strong`/`grade-strongest` and drops `model_grades`, leaving a run in flight alone | M1 `TestUpdateMigratesGradesToEngines`, `TestGradeMigrationLeavesARunInFlight` |
| A handed access or record that still holds `grades` is read without error, and the member is ignored | K1 `TestResolvedWithGradesReads`, K2 `TestRepoAccessWithGradesReads` |

## Tasks

### S1: engine strength (contract)

- Change: `config.Engine` gains `Strength *int` (`yaml:"strength,omitempty"`), not inherited through `extends`. `ValidateEngines` refuses a strength below 1 and two engines with one strength, naming both. Both schemas describe it.
- Files: `internal/config/engines.go`, `internal/config/engines_validate.go`, `internal/config/engines_validate_test.go`, `schemas/project-layer.schema.json`, `schemas/settings.schema.json`.
- Acceptance: a catalog with unique strengths validates; a duplicate is one problem naming both engines; an engine with no strength is unchanged.
- Verification: `go test ./internal/config/ ./internal/localcfg/ ./schemas/ -run 'Engine|Schema' -count=1`.
- Tier: small.

### E1: the ladder picks an engine (escalation)

- Change: `escalation.Grade` becomes `Pick` (`next`, `highest`). `Row.Grade` becomes `Row.Pick`: `next` for poc, startup and pro, `highest` for critical and hotfix. `r2Grade` becomes `r2Pick`, which raises a critical-path item to `highest`. `Step.Grade` becomes `Step.Pick`. New `PickEngine(strengths map[string]int, current string, p Pick) (string, bool)`, a pure function under D4572 and D4573.
- Files: `internal/escalation/rung.go`, `internal/escalation/thresholds.go`, `internal/escalation/decide.go`, `internal/escalation/pick.go` (new), `internal/escalation/pick_test.go` (new).
- Acceptance: `TestPickEngineNext`, `TestPickEngineHighest`, `TestPickEngineNoBaselineTakesLowest`, `TestPickEngineNothingAboveRefuses`, `TestPickEngineNoStrengthsRefuses`; the decide tests read picks where they read grades.
- Verification: `go test ./internal/escalation/ -count=1`.
- Tier: medium.

### R1: the runner drops grades

- Change: delete `applyGrade` and its call. A task whose `model_grade` is set is refused at bootstrap: "model_grade is retired: launch with --engine NAME (engines with a strength replace grades)". Delete `gradesOf` and the ceiling's grades (`policy.go`), and the challenger arm's grade refusal (`shadow.go`). Rewrite or delete `grade_internal_test.go`.
- Files: `internal/runner/routing.go`, `internal/runner/policy.go`, `internal/runner/shadow.go`, `internal/runner/grade_internal_test.go`, `internal/runner/model_grade_retired_test.go` (new).
- Acceptance: no runner code reads `ModelGrade` except the refusal; a run with no grade is unchanged.
- Verification: `go test -race ./internal/runner/ -run 'TestTaskWithModelGradeIsRefused|TestRouting|TestShadow|TestPolicy' -count=1`.
- Tier: medium.

### K2: the credentials wire stops speaking grades (security path)

- Change: `creds.RepoAccess` reads a `grades` member and ignores it, and never writes one; `AccessForGrade` goes. `HeaderAccessGrade` and `ValidAccessGrade` go from `internal/credsvc/access_wire.go`, and `HeaderAccessGrade` from `internal/gateway/accesswire.go`. Neither header has a reader today (reconciliation F3).
- Files: `internal/creds/repoaccess.go`, `internal/credsvc/access_wire.go`, `internal/gateway/accesswire.go`, their tests.
- Acceptance: a stored record that holds `grades` reads, and the rewrite has no `grades`.
- Verification: `go test ./internal/creds/ ./internal/credsvc/ ./internal/gateway/ -run 'RepoAccess|AccessWire' -count=1`.
- Tier: small.

### U1: the CLI's grade commands go

- Change: delete `fugaro accounts grade` (`accounts_craft.go`). Turn `model_grades.*.access` in `writers_craft_access.go` into a retired writer naming `fugaro engines set --strength`. Drop the grade's model from `launchRunModels` (`run.go`). Regenerate the CLI reference.
- Files: `internal/cli/accounts_craft.go`, `internal/cli/writers_craft_access.go`, `internal/cli/run.go`, `website/content/cli-reference.md`, their tests.
- Acceptance: `fugaro accounts grade` is an unknown command; a launch's model list holds no grade's model.
- Verification: `go test ./internal/cli/ -run 'TestAccounts|TestWriters|TestLaunchRunModels|Docs' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Tier: small.

### U2: publishing stops carrying grades

- Change: `fugaro project policy publish` no longer writes `model_grades` into the node (`project_cmd.go`). The init migrate and publish paths drop their grade handling (`init_policy_migrate.go`, `init_policy_publish.go`), and `sharedcfg.go`'s carrier list drops `model_grades`.
- Files: `internal/cli/project_cmd.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/cli/sharedcfg.go`, their tests.
- Acceptance: a published node has no `model_grades` member.
- Verification: `go test ./internal/cli/ -run 'TestProjectPolicy|TestInitPolicy|TestShared' -count=1`.
- Tier: small.

### C1: engines get a strength from the CLI

- Change: `fugaro engines set NAME --strength N`; `fugaro engines list` prints the strength. Regenerate the CLI reference.
- Files: `internal/cli/engines_set.go`, `internal/cli/engines.go`, `website/content/cli-reference.md`, `internal/cli/engines_strength_test.go` (new).
- Acceptance: the flag writes `defaults.engines.NAME.strength`; a duplicate strength is refused naming the other engine; the list shows it.
- Verification: `go test ./internal/cli/ -run 'TestEngines' -count=1`; `go test ./ee/clidoc/ -count=1`.
- Depends on: S1 (the field), U1 (the CLI reference).
- Tier: small.

### M1: update migrates grades to engines

- Change: a step of `fugaro update` that reads `model_grades` as raw YAML, from the local config and from the project layer's `defaults.model_grades`, and writes `grade-strong` (strength 10) and `grade-strongest` (strength 20), each `crafts: {coder: {model: <grade's model>}}`. It removes both blocks and publishes through the update's own publish step. A name already taken keeps its engine and prints one line; a grade's access prints one line naming `fugaro routing set`. With no grade written, it is silent and does nothing.
- Files: `internal/cli/update_grades_migrate.go` (new), `internal/cli/update.go` (the step), `internal/cli/update_grades_migrate_test.go` (new).
- Acceptance: `TestUpdateMigratesGradesToEngines`, `TestUpdateGradeMigrationNameTaken`, `TestUpdateGradeMigrationIdempotent`, `TestGradeMigrationLeavesARunInFlight`.
- Verification: `go test ./internal/cli/ -run 'TestUpdate.*Grade|TestGradeMigration' -count=1`.
- Depends on: S1.
- Tier: medium.

### L1: the local config retires its grade keys

- Change: `escalation.r2_coder` and `escalation.merge_judge` are read, warned about once ("retired: rung 2 picks an engine by strength") and ignored. `model_grades` is no longer validated or published from the local config; the raw block stays readable only to M1, through the file.
- Files: `internal/localcfg/escalation.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/escalation_retired_test.go` (new).
- Acceptance: a local config with either key loads with one warning; thresholds come from the rigor defaults.
- Verification: `go test ./internal/localcfg/ -count=1`.
- Depends on: E1 (the row's type).
- Tier: small.

### O1: the orchestrator launches rung 2 on an engine

- Change: `LadderRequest.Grade` becomes `LadderRequest.Engine`, filled by `escalation.PickEngine` from the published catalog's strengths and the item's resolved engine (a new read on `LadderSeams`). A refused pick ends the item's turn naming the fix. The launch line says "at engine NAME". The launcher itself stays unwired (reconciliation F2).
- Files: `internal/orchestrator/escalate_launch.go`, `internal/orchestrator/escalate_launch_test.go`.
- Acceptance: `TestLadderLaunchCarriesTheEngine`, `TestLadderPickRefusalNamesTheFix`.
- Verification: `go test ./internal/orchestrator/ -run 'TestLadder|TestEscalate' -count=1`.
- Depends on: E1.
- Tier: small.

### K1: the access resolution stops reading grades (security path)

- Change: `craft.Resolved.Grades` is read and ignored, never written (`access.go`). `LegacyAccess` and the access stub lose their `grade` parameter and grade rule (`legacy.go`, `craft/access_stub.go`), and so do their callers (`runner/access_stub.go`, `cli/update_routing_migrate.go`, whose grade loop also goes).
- Files: `internal/craft/access.go`, `internal/craft/legacy.go`, `internal/craft/access_stub.go`, `internal/runner/access_stub.go`, `internal/cli/update_routing_migrate.go`, their tests.
- Acceptance: a handed access holding `grades` parses; no access path takes a grade.
- Verification: `go test ./internal/craft/ -count=1`; `go test ./internal/runner/ -run 'TestStubAccess|TestAccess' -count=1`; `go test ./internal/cli/ -run 'TestUpdateRouting' -count=1`.
- Depends on: R1 (`internal/runner` is R1's at level 0).
- Tier: medium.

### X2: the policy and the node stop holding grades

- Change: delete `internal/policy/grades.go` and the merge's grade step (`merge.go`). Delete `internal/projectpolicy/modelgrades.go`; the node reader skips a `model_grades` member it meets (the "ignore what you do not know" rule).
- Files: `internal/policy/grades.go`, `internal/policy/merge.go`, `internal/projectpolicy/modelgrades.go`, `internal/projectpolicy/policy.go`, their tests.
- Acceptance: a node published by the previous release, `model_grades` included, decodes.
- Verification: `go test ./internal/policy/ ./internal/projectpolicy/ -count=1`.
- Depends on: R1, U2.
- Tier: small.

### X1a: config deletes the grade types

- Change: delete `internal/config/grades.go` and `Config.ModelGrades`. `model_grades` in a repository file and `defaults.model_grades` in a project layer become lifted keys, dropped and named, pointing at `fugaro engines set --strength` (`lifted.go`); their scope and validation rows go.
- Files: `internal/config/grades.go`, `internal/config/config.go`, `internal/config/layer.go`, `internal/config/validate.go`, `internal/config/lifted.go`, `internal/config/scope.go`.
- Acceptance: `go build ./...` with no grade type left; a file that writes either key loads with the lifted line.
- Verification: `go build ./... && go vet ./...`; `go test ./internal/config/ -count=1`.
- Depends on: R1, K1, K2, U1, U2, M1, L1, X2.
- Tier: medium.

### X1b: schemas, settings and the task field

- Change: drop `model_grades` from `fugaro.schema.json`, `project-layer.schema.json` and `settings.schema.json`, and from `internal/settings` (`meta_agent.go`, `registry.go`). Mark `model_grade` retired in `task.schema.json` and `internal/task/task.go`, whose check now refuses it, naming `--engine`.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/settings.schema.json`, `schemas/task.schema.json`, `internal/settings/meta_agent.go`, `internal/settings/registry.go`, `internal/task/task.go`.
- Acceptance: the schema tests pass; `fugaro settings` lists no grade key.
- Verification: `go test ./schemas/ ./internal/settings/ ./internal/task/ -count=1`; `go test ./internal/cli/ -run 'TestSettings' -count=1`.
- Depends on: X1a.
- Tier: small (seven files, all deletions or one-line edits).

### D1: docs

- Change: the plugin skill's escalation reference names engines and strength instead of grades (`plugin/skills/working/reference/escalation.md`). Add one amendment line each to docs/outer-loop-escalation (D2033 and D2039 are replaced by D4570–D4573) and to docs/engines (`strength`). In `docs/multi-model.md` and `docs/project-layer.md`, the grade rows go. In the PR body, `### For operators` text for the release: run `fugaro update`, which turns grades into engines and says so.
- Files: `plugin/skills/working/reference/escalation.md`, `docs/outer-loop-escalation/reconciliation.md`, `docs/engines/README.md`, `docs/multi-model.md`, `docs/project-layer.md`.
- Acceptance: no live doc says a grade sets a model.
- Verification: `go test ./internal/cli/ -run Docs -count=1`; `go test ./plugin/... -count=1`.
- Depends on: C1, X1b.
- Tier: small.

## Levels and critical path

- Level 0: S1, E1, R1, K2, U1, U2.
- Level 1: C1, M1, L1, O1, K1, X2.
- Level 2: X1a.
- Level 3: X1b.
- Level 4: D1.
- Critical path, length 5: two tied paths, E1 → L1 → X1a → X1b → D1 and R1 → K1 → X1a → X1b → D1. `fugaro plan graph` names the first, with E1 as the bottleneck.

## Contract-first pass

`planning.decoupling` is on. S1 is the contract: the `strength` field is all C1 and M1 need, so they start as soon as it lands. E1 has no edge to S1, because `PickEngine` takes a map of strengths, not the config type. The edges into X1a are kept: a deletion needs every reader gone, which is behaviour, not interface. D1 → C1 is kept because the plugin tests check the flag exists.

## Shared files

| File | Writers, by level |
| --- | --- |
| `website/content/cli-reference.md` | U1 (0), C1 (1), with an edge |
| `schemas/project-layer.schema.json`, `schemas/settings.schema.json` | S1 (0), X1b (3) |
| `internal/runner/*` | R1 (0), K1 (1), with an edge |

## Considered and declined

- Wiring the escalation ladder's launcher in production (F2): its own spec.
- An overlay of the grade's engine on the repository's (spec question 1): declined by D4574.

## Graph read

`fugaro plan graph` reads the graph with no refusal: 15 tasks, 19 edges, 5 levels. No edge is broken by a contract beyond S1, which is a task of its own. The read prints no estimate line for this plan; nothing is reserved either way.
