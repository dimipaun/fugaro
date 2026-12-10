# What the credentials service does when a run's credentials run out: implementation plan

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

**Status: plan only. Nothing is implemented and no task is approved.** Shaped by D3850 to D3853.

## Conventions every task follows

- `CLAUDE.md`'s commands, hermetic tests, targeted `-run`, `gofmt -l .` printing nothing, comments that say why.
- **A field never changes meaning.** `pause.on_exhausted` is a new member; `pause.mode` is retired by removal, never retyped.
- **`fugaro update` is the whole upgrade.** The migration is part of the release, with a test that an installation at policy version 12 converges and that a repeat run republishes nothing.
- **Security paths:** every task here touches the credentials service or policy: reviewer tier is security, and landing needs the owner's word.
- Targeted tests only; one full CI at the end.
- A new test file in a package that opted in to `docs/test-labels/map.json` carries its `//fugaro:labels` line (`.claude/rules/tests.md`).

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| Unset reads as today: a reset past `wait_in_job` pauses | C1 `TestUnsetOnExhaustedIsPause` |
| A list ends in `halt` or `pause` | C1 `TestOnExhaustedMustEndInHaltOrPause` |
| `mode: off` becomes `[halt]`, in place, once | T1 `TestUpdateConvergesFromVersion12` |
| The release behind refuses the new member by name | C1 `TestTheReleaseBehindRefusesOnExhausted` |
| No `fallback` or `wait_threshold` reader remains | T3 `TestNoRetiredCascadeMembersAreRead` |

## Slice 1: halt and pause

### C1: the policy contract
- Acceptance: `projectpolicy.Pause` gains `OnExhausted []string`, validated (steps `halt`, `pause`; the list ends in one of them; `continue:` is refused until T6), the policy `Version` is 13, 
- Files: `internal/projectpolicy/policy.go` (the member, and the validation at 1824 to 1837), `internal/projectpolicy/version.go`, `internal/projectpolicy/pause_test.go`.
- Interfaces: produces `Pause.OnExhaustedSteps()`; consumed by T1, T2, T4, T6.
- Command: `go test ./internal/projectpolicy/ -run 'OnExhausted|Pause' -count=1`
- Depends on: none. Reviewer tier: security.

### T1: the migration inside `fugaro update`
- Acceptance: `migrateV12ToV13` (new, beside `migrateV11ToV12`, `internal/projectpolicy/migrate.go:1286`) writes `on_exhausted: [halt]` where `mode` is `off` and removes `mode`, following `migrateRemovedMode` (`migrate.go:365`); the local config carries the same; a repeat `fugaro update` republishes nothing. `RetiredProfileKeys` and `update_profile_keys.go` hold profile keys only and are not reused.
- Files: `internal/projectpolicy/migrate.go`, `internal/localcfg/localcfg.go`, `internal/cli/update_release13.go` (new), plus the tests it moves: `internal/projectpolicy/migrate_test.go` (line 766), `migrate_off_test.go`, `internal/localcfg/pause_carrier_test.go`, `internal/cli/update_converge_test.go` (1056 to 1128), `init_policy_migrate_test.go`, and the new `internal/cli/update_release13_test.go` with `TestUpdateConvergesFromVersion12` and `TestUpdateStopsRepublishingMode`.
- Command: `go test ./internal/projectpolicy/ -run Migrat -count=1 && go test ./internal/cli/ -run 'TestUpdateConvergesFromVersion12|TestUpdateStopsRepublishingMode|TestUpdateConverge|TestInitPolicyMigrate' -count=1 -timeout 30m`
- Depends on: C1. Reviewer tier: security.

### T2: the service decides from `on_exhausted`
- Acceptance: `pauseSettingsOf` reads the list; `pauseAction` answers halt for `[halt]` beyond `wait_in_job` and pause otherwise; every existing halt rule stays.
- Files: `internal/credsvc/pause.go`, `internal/credsvc/pause_test.go` (`TestPauseOffHaltsRatherThanPauses`, line 410), `internal/credsvc/inflight_test.go`, `internal/runner/projectpolicy_test.go`, `scripts/live-checks/check791_test.sh`.
- Command: `go test ./internal/credsvc/ -run 'Pause|Inflight' -count=1 && go test ./internal/runner/ -run 'ProjectPolicy' -count=1`
- Depends on: C1. Reviewer tier: security.

### T7: the settings surface for `on_exhausted`
- Acceptance: `fugaro settings` reads and writes `pause.on_exhausted` and no longer lists `pause.mode`; the JSON schema row says the same.
- Files: `internal/settings/registry.go`, `internal/settings/meta_single.go`, `internal/cli/settings_set.go`, `schemas/settings.schema.json` (1562), `internal/cli/settings_set_test.go` (2999).
- Command: `go test ./internal/settings/ -count=1 && go test ./internal/cli/ -run 'TestSettingsSet|Schema' -count=1 -timeout 30m && go test ./schemas/ -count=1`
- Depends on: C1. Reviewer tier: security.

### T3a: delete the retired readers in the service
- Acceptance: the credentials service and runner no longer read `credentials.fallback` or `credentials.wait_threshold`; tier B reaches a call only through the chain. The migration code that reads `fallback` for an older node (`update_routing_migrate.go`, `routing/migrate.go`) stays.
- Files: `internal/creds/state.go`, `internal/creds/select.go`, `internal/credsvc/cascade.go`, `internal/runner/creds_wait.go`, `internal/creds/select_test.go`; new test `TestNoRetiredCascadeMembersAreRead`.
- Command: `go test ./internal/creds/ ./internal/credsvc/ ./internal/runner/ -run 'Select|Cascade|CredsWait|TestNoRetiredCascadeMembersAreRead' -count=1 -timeout 30m`
- Depends on: T1, T2. Reviewer tier: security.

### T3b: delete the retired readers in the CLI
- Acceptance: no CLI command reads or writes `fallback` or `wait_threshold` outside the migration code; the golden and allowlist fixtures follow.
- Files: `internal/cli/accounts_cascade.go`, `internal/cli/project_cmd.go`, `internal/cli/project_routing.go`, `internal/cli/settings_cloud.go`, `internal/cli/writers_cascade.go`, `internal/cli/testdata/writer_gaps.golden`, `internal/cli/testdata/laconic_allowlist.txt`.
- Command: `go test ./internal/cli/ -run 'Cascade|ProjectRouting|SettingsCloud|Writer|Laconic' -count=1 -timeout 30m`
- Depends on: T1, T2. Reviewer tier: security.

### T3c: the retired members leave the settings and the schema
- Acceptance: the registry rows `credentials.fallback` and `credentials.wait_threshold` and their schema rows (`schemas/settings.schema.json` 663 and 688) are removed; the publisher stops writing them (`init_policy_publish.go`).
- Files: `internal/settings/registry.go`, `internal/settings/meta_git.go`, `internal/cli/init_policy_publish.go`, `schemas/settings.schema.json`, `internal/settings/registry_test.go`.
- Command: `go test ./internal/settings/ ./schemas/ -count=1 && go test ./internal/cli/ -run 'InitPolicyPublish' -count=1 -timeout 30m`
- Depends on: T1, T7 (both edit the registry and the schema, so they run in order). Reviewer tier: security.

### T4: the repository docs
- Acceptance: the pinned sentences about `pause.mode` and `fallback` read `on_exhausted`, wording and tests together.
- Files: `docs/credentials-service/runbook.md`, `docs/credentials-service/default-on.md`, `docs/project-layer.md`, `docs/model-credentials-routing/contract-pause.md`, `internal/cli/docs_credentials_state_test.go`.
- Command: `go test ./internal/cli/ -run Docs -count=1 -timeout 30m`
- Depends on: C1. Reviewer tier: standard.

### T4b: the website and plugin docs
- Acceptance: the same, for the pages a user reads.
- Files: `website/content/cli-reference.md`, `docs/multi-model.md`, `plugin/skills/working/reference/diagnose.md`.
- Command: `go test ./plugin/ -count=1 && go test ./internal/cli/ -run Docs -count=1 -timeout 30m`, and `npm run check` in `website/`.
- Depends on: C1. Reviewer tier: standard.

## Slice 2: `continue:<token>`

### T5: Check 1040, the extra-usage response
- Acceptance: `scripts/live-checks/check1040.sh` (owner-run) is listed in `liveCheckScripts` (`scripts/live_checks_test.go:823`), drives one call past an account's included usage with extra usage on and prints the status, the unified headers and the billed class; it refuses an agent session.
- Files: `scripts/live-checks/check1040.sh`, `scripts/live_checks_test.go`, `docs/gcp-live-checklist.md`.
- Command: `go test ./scripts/ -run LiveChecks -count=1`
- Depends on: none. Reviewer tier: security.

### T6: `continue:<token>` (gated on Check 1040 and on O1, O2)
- Acceptance: the validator admits `continue:<token>` for a token marked for extra usage; the service serves the call on it instead of recording the exhaustion; the call is recorded under its own route class; `doctor` and `update` name the step as spend outside the budget.
- Files: `internal/projectpolicy/policy.go`, `internal/credsvc/cascade.go`, `internal/credsvc/pause.go`, `internal/runstore/cost.go`, `internal/credsvc/continue_test.go` (new).
- Command: `go test ./internal/credsvc/ ./internal/projectpolicy/ ./internal/runstore/ -run 'Continue|OnExhausted' -count=1`
- Depends on: C1, T2, T3a (`cascade.go`), T5, and the owner's answers to O1 and O2. Reviewer tier: security.

### I1: the three outcomes, end to end
- Acceptance: one test drives a run to pause, to halt and to continue, and reads the decision line, the record and the cost class.
- Files: `internal/cli/pause_end_to_end_test.go`, `internal/cli/testdata/pause_e2e/paused.json`.
- Command: `go test ./internal/cli/ -run 'TestPauseEndToEnd' -count=1 -timeout 30m`
- Depends on: T2, T6. Reviewer tier: security.

## Levels and critical path

| Level | Tasks |
| --- | --- |
| 0 | C1, T5 |
| 1 | T1, T2, T4, T4b, T7 |
| 2 | T3a, T3b, T3c |
| 3 | T6 |
| 4 | I1 |

Critical path: C1, T2, T3a, T6, I1. T5 is an owner-run check and the long pole for slice 2. Slice 1 (C1, T1, T2, T3a to T3c, T4, T4b, T7) ships without it.
## Dependencies broken and kept

`fugaro plan graph` reads the graph with no refusal: 12 tasks, 17 edges, 5 levels, critical path C1, T2, T3a, T6, I1 (5 tasks). It printed JSON with no estimate line, so none is quoted. The decoupling switch (`fugaro settings planning.decoupling`) was not read here, so the pass is not claimed. C1 is the one contract task: T1, T2, T4, T4b and T7 need only the shape of `Pause`, so they run side by side behind it. T3a to T3c stay behind T1 and T2, because deleting the readers needs the migration and the new decision.

## Considered and declined

- `key:` steps in the list (D3850): keys stay in the chain.
- A per-profile level (D3851).
- A wire change (F8): `continue` is the service serving the call.

## Deferred

- **The node the routing migration leaves unfolded.** `retireRelease2` returns early when a node carries no `model_routing` block (`internal/projectpolicy/migrate.go:561`), so `credentials.fallback: auto` survives there — the state `fugaro update` reaches whenever `routingMigrationFor` warns and writes no table (no checkout of the repository on this machine, a config the migrated file would refuse, a name no credential may carry; `internal/cli/update_routing_migrate.go`). The service reads neither retired key after T3a, and tier B reaches a call through the chain alone, so a run on such a node waits or halts where it spent before, with nothing warning. It cannot be converted inside the migration: the table's entries come from the repositories' own models, and an entry-less table routes a call nowhere. The fix is a line in `fugaro update` and `doctor` naming the state — new CLI behaviour, and T3a's brief is deleting the readers, not adding one. Accepted, so F1 of [reconciliation.md](reconciliation.md) folds only the nodes the migration reached.
