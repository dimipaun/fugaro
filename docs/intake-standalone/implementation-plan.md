# The secrets intake deploys on its own: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved:** each needs the owner's explicit go. Shaped by R1–R8, D3770 (`intake.url`, swap as fallback, never published), D3771 (store before the service exists, and say what it still needs) and D3772 (every caller of the intake's address refuses the shared config).

## Conventions

- `CLAUDE.md` applies, with `.claude/rules/terraform.md` for `internal/infra/**`. Hermetic tests only; no live cloud action by an agent; no secret-shaped literal.
- The update HARD RULE: the intake ships inside `fugaro update`, with no operator step, and a test that an installation at the previous release converges.
- A message a person reads stays under about 140 characters; `internal/cli/testdata/laconic_allowlist.txt` only shrinks (`TestLaconicAllowlistOnlyShrinks`).
- Targeted tests, never a whole package, then `go build ./... && gofmt -l . && go vet ./...`.
- **Always:** the address a person's token goes to comes from the project's own config file, never the published shared one. **Ask first:** any change to `intake.tf` or the intake's grants. **Never:** deploy the intake in an agent's session or from a development build; publish `intake.url`.
- **Another plan:** `docs/credentials-identity-repo` T9 and T13 edit the same functions (F12). Whichever lands second rebases over the first.

## Review focus

- An intake deployed alone gets its audience and people (F4) and moves its image on the next release (F3): T1.
- The service arriving keeps the intake's `url` and `people` (F5): T1.
- A forged `intake:` in the published shared file is refused (F7): T4.
- A teammate's older config reaches the intake by the swap (D3770): T3.
- No caller sends a token to an address read from the published shared config (D3772): T3.
- The image move stays in the no-service branch and no `recordedCredentialsImage` caller changes meaning (R1): T1.

## Tasks

### T1: update deploys, moves and fills the intake whatever the credentials service's state

- Acceptance: on an installation with no repository with a workflow, and on one with no Firebase backend, `update` writes an `intake` block, its audience and (on a workspace's project) its people, and no service block; the intake's own line reads "deployed" or, under `--plan-only` or a declined apply, "planned"; an intake-only installation at the release behind has its intake image moved; an intake-only installation keeps its `url` and `people` when the service arrives; an installation at the previous release with a service and no intake gets one; one with both keeps both unchanged; an agent session or development build deploys neither. The image is resolved once per run (`credentialsResolve`).
- Files: `internal/cli/init_stages.go` (`ensureCredentialsService`'s no-service branch, `deployCredentialsService`, `fillCredentialsAudience`, and `moveCredentialsImage`'s comment), `internal/cli/init_intake_test.go` (new), `internal/cli/init_credentials_test.go` (`TestUpdateWithoutAFirebaseBackendDeploysNothing` rewritten: it now deploys the intake). Every new message stays under 140 characters, so the laconic allowlist is not touched.
- Interfaces: none new.
- Tests (new): `TestUpdateDeploysTheIntakeWithNoRepositoryJob`, `TestUpdateDeploysTheIntakeWithNoFirebaseBackend`, `TestUpdateFillsAStandaloneIntakesAudienceAndPeople`, `TestUpdateMovesAStandaloneIntakesImage`, `TestServiceArrivingKeepsTheIntakeBlock`, `TestUpdateAddsTheIntakeFromThePreviousRelease`, `TestUpdateKeepsBothServicesUnchanged`, `TestAgentSessionDeploysNoIntake`, `TestPlanOnlySaysTheIntakeIsPlanned`.
- Command: `go test ./internal/cli/ -run 'TestUpdateDeploysTheIntake|TestUpdateFillsAStandaloneIntake|TestUpdateMovesAStandaloneIntake|TestServiceArrivingKeepsTheIntakeBlock|TestUpdateAddsTheIntakeFromThePreviousRelease|TestUpdateKeepsBothServicesUnchanged|TestAgentSessionDeploysNoIntake|TestPlanOnlySaysTheIntakeIsPlanned|TestUpdateWithoutAFirebaseBackend|TestLaconicAllowlistOnlyShrinks' -count=1`
- Red step: `TestUpdateDeploysTheIntakeWithNoRepositoryJob` fails on `main`: no `intake` block is written.
- Depends on: none.
- Commit: `update: deploy, move and fill the secrets intake on its own (CR2)`
- Reviewer tier: opus, with an independent review (a deploy path, an audience and the update HARD RULE). Tier `large`.

### T2: the local config records the intake's URL

- Acceptance: `writeConfig` records `intake.url` from the installation's `intake` output whenever it carries one and removes the key when it has none; the loader refuses a value that is not https with a leading `fugaro-intake-` host label (R8); the settings registry, `schemas/settings.schema.json` and `writer_gaps.golden` list the key.
- Files: `internal/localcfg/localcfg.go`, `internal/cli/init.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden`.
- Interfaces: produces `localcfg.Config.Intake` (`*localcfg.IntakeService` with `URL`).
- Tests: new `TestWriteConfigRecordsTheIntakeURL`, `TestWriteConfigDropsAGoneIntakeURL`, `TestLoadRefusesAMalformedIntakeURL` (in the existing `init`/`localcfg` test files); existing `TestSettingsSchema`, `TestWriterConformanceTheOwnerWritesTheKey`.
- Command: `go test ./internal/cli/ -run 'TestWriteConfigRecordsTheIntakeURL|TestWriteConfigDropsAGoneIntakeURL|TestWriterConformanceTheOwnerWritesTheKey' -count=1 && go test ./internal/localcfg/ -run TestLoadRefusesAMalformedIntakeURL -count=1 && go test ./internal/settings/ -run 'Registry|Rows' -count=1 && go test ./schemas -run TestSettingsSchema -count=1`
- Red step: `TestWriteConfigRecordsTheIntakeURL` fails to compile on `main` (no such field).
- Depends on: none.
- Commit: `localcfg: record the secrets intake's URL (D3770)`
- Reviewer tier: standard.

### T3: the client reads the recorded address

- Acceptance: `intakeURLOf` reads `intake.url` first and falls back to the swap of `credentials_service.url`, so `fugaro secrets` and `offboard` reach a standalone intake; with neither, its refusal names `fugaro update` in one line under 140 characters. Every caller of `intakeURLOf` (`fugaro secrets`, `offboard`, `accounts pool add --personal`) refuses a project selected from the published shared config, as `secretsIntakeServiceURL` does today (D3772). The comments on `secretsIntakeServiceURL` and the offboard sweep, and the `secrets … set` help text (regenerated into `website/content/cli-reference.md`), stop naming the swap as the only source.
- Files: `internal/cli/secrets_intake.go`, `internal/cli/secrets_intake_test.go`, `internal/cli/offboard.go`, `internal/cli/offboard_test.go`, `internal/cli/accounts_pool_personal.go` (the refusal), `website/content/cli-reference.md` (regenerated), `internal/cli/testdata/laconic_allowlist.txt` (the messages it rewrites).
- Interfaces: consumes T2's field.
- Tests: new `TestIntakeURLReadsTheRecordedKey`, `TestIntakeURLFallsBackToTheSwap`, `TestSecretsSetReachesAStandaloneIntake` (end to end, spec §5), `TestOffboardReachesAStandaloneIntake`, `TestOffboardRefusesTheSharedConfig`; existing `TestIntakeAddressIsTheServicesOwnLabelOver` and `TestOffboard*`; the CLI-reference docs test.
- Command: `go test ./internal/cli/ -run 'TestIntakeURL|TestIntakeAddress|TestSecretsSetReachesAStandaloneIntake|TestOffboard|TestLaconicAllowlistOnlyShrinks|Docs' -count=1`
- Red step: `TestIntakeURLReadsTheRecordedKey` fails on `main`.
- Depends on: T2 (interface: the field).
- Commit: `secrets: read the intake's own recorded address, never from the shared config (CR2, D3770, D3772)`
- Reviewer tier: opus, with an independent review: it decides where a person's token and value are sent.

### T4: the intake's address is never published

- Acceptance: `Config.Shared()` drops `Intake`; `sharedForbidden` lists `intake`, so a published shared file carrying it is refused by name; `MergeShared` gains nothing.
- Files: `internal/localcfg/shared.go`, `internal/localcfg/shared_test.go`, `internal/cli/sharedcfg.go`, `internal/cli/sharedcfg_validate_test.go`.
- Interfaces: consumes T2's field.
- Tests (new): `TestSharedDropsTheIntake`, `TestParseSharedRefusesAnIntakeKey`.
- Command: `go test ./internal/localcfg/ -run TestSharedDropsTheIntake -count=1 && go test ./internal/cli/ -run TestParseSharedRefusesAnIntakeKey -count=1`
- Red step: on T2's branch, `TestSharedDropsTheIntake` fails: the field is published by default.
- Depends on: T2 (interface: the field).
- Commit: `sharedcfg: never publish the intake's address (D3770)`
- Reviewer tier: opus, with an independent review (the trust rule for where a token goes).

### T5: a value stored before the service exists says what it waits for

- Acceptance: after a successful write through the intake on an installation whose local config has no credentials service, `secrets user set`, `secrets shared set`, a workflow's `secrets set` and `accounts pool contribute` print one line: the value is served once the credentials service is deployed, which needs a repository with a workflow and the Firebase backend. Nothing is printed when the service exists.
- Files: `internal/cli/secrets_intake.go` (the user, shared and contribute writers), `internal/cli/secrets.go`, `internal/cli/secrets_intake_test.go`.
- Interfaces: none new.
- Tests (new): `TestIntakeWriteSaysWhatItWaitsFor` (one case per writer), `TestIntakeWriteSaysNothingWithTheService`.
- Command: `go test ./internal/cli/ -run 'TestIntakeWriteSays' -count=1`
- Red step: `TestIntakeWriteSaysWhatItWaitsFor` fails on `main`: no line.
- Depends on: T3 (same files: `secrets_intake.go`, `secrets_intake_test.go`).
- Commit: `secrets: say what a stored value waits for (D3771)`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2 |
| 1 | T3, T4 |
| 2 | T5 |

**Critical path:** T2 → T3 → T5 (the read reports it).

**Edges kept:**
- T3 → T2 and T4 → T2: both need only T2's interface (the `localcfg` field). A contract holding the field would be nearly all of T2's code, and the graph read shows no gain. Kept.
- T5 → T3: one file (`secrets_intake.go` and its test), not a dependency of substance.

**Edges broken:** none. The pass is on (`planning.decoupling`, rigor startup).

| File | Writer |
| --- | --- |
| `internal/cli/init_stages.go`, `init_intake_test.go`, `init_credentials_test.go` | T1 |
| `internal/cli/testdata/laconic_allowlist.txt` | T3 |
| `internal/localcfg/localcfg.go`, `internal/cli/init.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden` | T2 |
| `internal/cli/secrets_intake.go`, `secrets_intake_test.go` | T3 (level 1), T5 (level 2) |
| `internal/cli/offboard.go`, `offboard_test.go`, `accounts_pool_personal.go`, `website/content/cli-reference.md` | T3 |
| `internal/localcfg/shared.go`, `shared_test.go`, `internal/cli/sharedcfg.go`, `sharedcfg_validate_test.go` | T4 |
| `internal/cli/secrets.go` | T5 |

No level holds two writers of one file.

## Estimate

The graph read (`0.34.1`) printed no estimate line: three levels, critical path T2 → T3 → T5, no refusal. Any estimate would be informational and reserve no budget.

## Checks and after-deploy steps

No owner-run check. After deploy: `fugaro update`, which deploys the intake itself. Each task's pull request adds nothing to `### For operators` beyond that.
