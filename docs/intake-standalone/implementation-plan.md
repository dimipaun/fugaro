# The secrets intake deploys on its own: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved:** each needs the owner's explicit go. Shaped by R1–R5, D3770 (`intake.url`, swap as fallback) and D3771 (store before the service exists, and say so).

## Conventions

- `CLAUDE.md` applies, with `.claude/rules/terraform.md` for `internal/infra/**`. Hermetic tests only; no live cloud action by an agent; no secret-shaped literal.
- The update HARD RULE: the intake ships inside `fugaro update`, with no operator step, and a test that an installation at the previous release converges.
- A new local config key gets its settings-registry entry in the same change; a doc that names `credentials_service.url` as the intake's source changes with T3.
- Targeted tests, never a whole package, then `go build ./... && gofmt -l . && go vet ./...`.
- **Always:** the address a person's token goes to comes from the project's own config file, never the published shared one. **Ask first:** any change to `intake.tf` or the intake's grants. **Never:** deploy the intake in an agent's session or from a development build.

## Review focus

- An intake deployed alone gets its own audience (F4): T1.
- A teammate's older config, with no `intake.url`, still reaches the intake by the swap (D3770): T3.
- The selection rule refuses the shared config for the new key as it does for the swap: T3.

## Tasks

### T1: update deploys the intake whatever the credentials service's state

- Acceptance: on an installation with no repository with a workflow, and on one with no Firebase backend, `update` writes an `intake` block and its audience, and no credentials service block; it prints the skipped service and the deployed intake in separate lines; an installation at the previous release with a service and no intake gets one; one with both keeps both unchanged; an agent session or development build deploys neither.
- Files: `internal/cli/init_stages.go`, `internal/cli/init_intake_test.go` (new).
- Interfaces: none new.
- Tests (all new): `TestUpdateDeploysTheIntakeWithNoRepositoryJob`, `TestUpdateDeploysTheIntakeWithNoFirebaseBackend`, `TestUpdateFillsAStandaloneIntakesAudience`, `TestUpdateAddsTheIntakeFromThePreviousRelease`, `TestUpdateKeepsBothServicesUnchanged`, `TestAgentSessionDeploysNoIntake`; and the existing `doctor` intake check run against a standalone intake (U2).
- Command: `go test ./internal/cli/ -run 'TestUpdateDeploysTheIntake|TestUpdateFillsAStandaloneIntake|TestUpdateAddsTheIntake|TestUpdateKeepsBothServices|TestAgentSessionDeploysNoIntake|Intake' -count=1`
- Red step: `TestUpdateDeploysTheIntakeWithNoRepositoryJob` fails on `main`: no `intake` block is written.
- Depends on: none.
- Commit: `update: deploy the secrets intake on its own (CR2)`
- Reviewer tier: opus, with an independent review (a deploy path and an audience).

### T2: the local config records the intake's URL

- Acceptance: `writeConfig` records `intake.url` from the installation's `intake` output whenever it carries one, and removes the key when the output has none; the settings registry lists `intake.url` with its source; `schemas/settings.schema.json` follows the registry if it lists keys.
- Files: `internal/localcfg/localcfg.go`, `internal/cli/init.go`, `internal/settings/registry.go`, `internal/cli/init_intake_config_test.go` (new).
- Interfaces: produces `localcfg.Config.Intake` (`*localcfg.IntakeService` with `URL`).
- Tests (new): `TestWriteConfigRecordsTheIntakeURL`, `TestWriteConfigDropsAGoneIntakeURL`; the registry's own completeness test.
- Command: `go test ./internal/cli/ -run 'TestWriteConfigRecordsTheIntakeURL|TestWriteConfigDropsAGoneIntakeURL' -count=1 && go test ./internal/settings/ -count=1`
- Red step: `TestWriteConfigRecordsTheIntakeURL` fails to compile on `main` (no such field).
- Depends on: none.
- Commit: `localcfg: record the secrets intake's URL (D3770)`
- Reviewer tier: standard.

### T3: `fugaro secrets` reads the recorded address, and says when nothing serves yet

- Acceptance: `secretsIntakeServiceURL` reads `intake.url` from the project's own config file, falls back to the swap of `credentials_service.url` when the key is absent, and refuses the shared config for both; with neither, its refusal names `fugaro update` in one line under 140 characters. After a successful `fugaro secrets set` on an installation with no credentials service, one line says the value is served once `fugaro update` deploys the service (D3771). Docs that name the swap as the only source change with it.
- Files: `internal/cli/secrets_intake.go`, `internal/cli/secrets_intake_test.go`.
- Interfaces: consumes T2's field.
- Tests: new `TestSecretsReadsTheRecordedIntakeURL`, `TestSecretsFallsBackToTheSwap`, `TestSecretsRefusesTheSharedConfigsIntakeURL`, `TestSecretsSetSaysNothingServesYet`; existing intake-URL tests.
- Command: `go test ./internal/cli/ -run 'TestSecrets|IntakeURL' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestSecretsReadsTheRecordedIntakeURL` fails on `main`.
- Depends on: T2 (interface: the field).
- Commit: `secrets: read the intake's own recorded address (CR2, D3770, D3771)`
- Reviewer tier: opus, with an independent review: it decides where a person's token and value are sent.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2 |
| 1 | T3 |

**Critical path:** T2 → T3.

**Edges kept:** T3 → T2. T3 needs only T2's interface (the `localcfg` field), so the contract-first pass considered a contract task holding the field. It would be nearly all of T2's code change, and the graph read shows no gain: the path stays two tasks long either way. Kept.

**Edges broken:** none. The pass is on (`planning.decoupling`, rigor startup).

| File | Writer |
| --- | --- |
| `internal/cli/init_stages.go`, `init_intake_test.go` | T1 |
| `internal/localcfg/localcfg.go`, `internal/cli/init.go`, `internal/settings/registry.go`, `init_intake_config_test.go` | T2 |
| `internal/cli/secrets_intake.go`, `secrets_intake_test.go` | T3 |

No level holds two writers of one file.

## Estimate

The graph read (`0.34.1`) printed no estimate line: two levels, critical path T2 → T3, no refusal. Any estimate would be informational and reserve no budget.

## Checks and after-deploy steps

No owner-run check. After deploy: `fugaro update`, which deploys the intake itself. Each task's pull request adds nothing to `### For operators` beyond that.
