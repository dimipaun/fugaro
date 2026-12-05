# The secrets intake deploys on its own: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved:** each needs the owner's explicit go. Shaped by R1–R10, D3770 (`intake.url`, swap as fallback, never published), D3771 (store before the service exists, and say what it still needs), D3772 and D3773 (every command that sends a token or endpoint to a configured address refuses the published shared config).

## Conventions

- `CLAUDE.md` applies, with `.claude/rules/terraform.md` for `internal/infra/**`. Hermetic tests only; no live cloud action by an agent; no secret-shaped literal.
- The update HARD RULE: the intake ships inside `fugaro update`, with no operator step, a test that an installation at the previous release converges, and `TestUpdateLeavesARunInFlightRunning` still passing.
- A message a person reads stays under about 140 characters; `internal/cli/testdata/laconic_allowlist.txt` only shrinks.
- Targeted tests, never a whole package, then `go build ./... && gofmt -l . && go vet ./...`.
- **Always:** the address a person's token goes to comes from the project's own config file, never the published shared one. **Ask first:** any change to `intake.tf` or the intake's grants. **Never:** deploy the intake in an agent's session or from a development build (F16); publish `intake.url`.
- **Another plan:** `docs/credentials-identity-repo` T9 and T13 edit the same functions and `internal/localcfg/localcfg.go` (F12). Whichever lands second rebases over the first.

## Review focus

- An intake deployed alone gets its audience and people (F4), moves its image on the next release (F3), and keeps its block when the service arrives (F5): T1.
- `intake.url` is never published, from its first release (R9): T4 before T2.
- No command sends a token or an endpoint to an address read from the shared config (D3772, D3773): T6–T8.
- A teammate's older config reaches the intake by the swap (D3770): T3.

## Tasks

### T1: update deploys, moves and fills the intake whatever the credentials service's state

- Acceptance: in `ensureCredentialsService`'s no-service branch, an installation with no repository with a workflow, or with no Firebase backend, gets an `intake` block (seeded with `lc.Intake.URL` when present), and an intake block whose image is stale gets the current one; an up-to-date block resolves nothing; a failed resolve leaves the block and prints one line; the fill writes the intake's URL and people with or without a service block and prints the intake's line once, "planned" under `--plan-only` or a declined apply; the service arriving keeps the intake's `url` and `people`; an installation at the previous release with a service and no intake gets one; one with both is unchanged; an agent session or development build deploys neither. Comments corrected: `moveCredentialsImage`'s intake rationale, `fillCredentialsAudience`'s doc, and `CarriedIntake`'s reference to `ensureIntakeBlock` (`internal/infra/tfvars.go`).
- Files: `internal/cli/init_stages.go`, `internal/cli/init_intake_test.go` (new), `internal/cli/init_credentials_test.go`, `internal/infra/tfvars.go` (comment only).
- Interfaces: consumes T4's field, to seed the URL.
- Tests (new unless noted): `TestUpdateDeploysTheIntakeWithNoRepositoryJob`, `TestUpdateWithoutAFirebaseBackendDeploysOnlyTheIntake` (renames and extends `TestUpdateWithoutAFirebaseBackendDeploysNothing`), `TestUpdateFillsAStandaloneIntakesAudienceAndPeople`, `TestUpdateMovesAStandaloneIntakesImage`, `TestIntakeResolvesOnlyWhenStale` (counts `resolveCalls`), `TestIntakeResolveFailureKeepsTheBlock`, `TestServiceArrivingKeepsTheIntakeBlock`, `TestUpdateAddsTheIntakeFromThePreviousRelease`, `TestUpdateKeepsBothServicesUnchanged`, `TestAgentSessionDeploysNoIntake`, `TestPlanOnlySaysTheIntakeIsPlanned`, `TestDeclinedApplySaysTheIntakeIsPlanned`; existing `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateDeploysTheIntake|TestUpdateWithoutAFirebaseBackend|TestUpdateFillsAStandaloneIntake|TestUpdateMovesAStandaloneIntake|TestIntakeResolve|TestServiceArrivingKeepsTheIntakeBlock|TestUpdateAddsTheIntakeFromThePreviousRelease|TestUpdateKeepsBothServicesUnchanged|TestAgentSessionDeploysNoIntake|TestPlanOnlySaysTheIntakeIsPlanned|TestDeclinedApplySaysTheIntakeIsPlanned|TestUpdateLeavesARunInFlightRunning|TestLaconicAllowlistOnlyShrinks' -count=1`
- Red step: `TestUpdateDeploysTheIntakeWithNoRepositoryJob` fails on T4's branch: no `intake` block is written.
- Depends on: T4 (interface: the field).
- Commit: `update: deploy, move and fill the secrets intake on its own (CR2)`
- Reviewer tier: opus, with an independent review (a deploy path, an audience and the update HARD RULE). Tier `large`.

### T4: the intake's address: a field that is never published

- Acceptance: `localcfg.Config.Intake` (`*localcfg.IntakeService` with `URL`) exists; the loader refuses a value R8 refuses; `Config.Shared()` drops it; `sharedForbidden` lists `intake`, so a published shared file carrying it is refused by name; `MergeShared` gains nothing.
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/shared_test.go`, `internal/cli/sharedcfg.go`, `internal/cli/sharedcfg_validate_test.go`.
- Interfaces: produces the field.
- Tests (new): `TestLoadRefusesAMalformedIntakeURL` and `TestSharedDropsTheIntake` (in `shared_test.go`), `TestParseSharedRefusesAnIntakeKey`.
- Command: `go test ./internal/localcfg/ -run 'TestLoadRefusesAMalformedIntakeURL|TestSharedDropsTheIntake' -count=1 && go test ./internal/cli/ -run TestParseSharedRefusesAnIntakeKey -count=1`
- Red step: the tests fail to compile on `main` (no such field).
- Depends on: none.
- Commit: `localcfg: the intake's address, never published (D3770, R9)`
- Reviewer tier: opus, with an independent review (the trust rule for where a token goes).

### T2: update records the intake's URL

- Acceptance: `writeConfig` records `intake.url` from the installation's `intake` output whenever it carries one, removes the key when it has none, and refuses an output R8 refuses; the settings registry, `schemas/settings.schema.json`, `internal/cli/writers_labels.go` and `writer_gaps.golden` list the key.
- Files: `internal/cli/init.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/writers_labels.go`, `internal/cli/testdata/writer_gaps.golden`, `internal/cli/init_intake_config_test.go` (new).
- Interfaces: consumes T4's field.
- Tests: new `TestWriteConfigRecordsTheIntakeURL`, `TestWriteConfigDropsAGoneIntakeURL`, `TestWriteConfigRefusesABadIntakeOutput`; existing `TestSettingsSchema`, `TestWriterConformanceTheOwnerWritesTheKey`, `TestWriterConformanceStrict`.
- Command: `go test ./internal/cli/ -run 'TestWriteConfigRecordsTheIntakeURL|TestWriteConfigDropsAGoneIntakeURL|TestWriteConfigRefusesABadIntakeOutput|TestWriterConformance' -count=1 && go test ./internal/settings/ -run 'Registry|Rows' -count=1 && go test ./schemas -run TestSettingsSchema -count=1`
- Red step: `TestWriteConfigRecordsTheIntakeURL` fails on T4's branch: nothing writes the key.
- Depends on: T4 (interface: the field).
- Commit: `update: record the secrets intake's URL (D3770)`
- Reviewer tier: standard.

### T3: the client reads the recorded address

- Acceptance: `intakeURLOf` reads `intake.url` first and falls back to the swap of `credentials_service.url`, so `fugaro secrets` and `offboard` reach a standalone intake; with neither, its refusal names `fugaro update` in one line under 140 characters.
- Files: `internal/cli/secrets_intake.go`, `internal/cli/secrets_intake_test.go`, `internal/cli/testdata/laconic_allowlist.txt` (the messages it rewrites).
- Interfaces: consumes T4's field.
- Tests: new `TestIntakeURLReadsTheRecordedKey`, `TestIntakeURLFallsBackToTheSwap`, `TestSecretsSetReachesAStandaloneIntake` (end to end, spec §5); existing `TestIntakeAddressIsTheServicesOwnLabelOver`.
- Command: `go test ./internal/cli/ -run 'TestIntakeURL|TestIntakeAddress|TestSecretsSetReachesAStandaloneIntake|TestLaconicAllowlistOnlyShrinks' -count=1`
- Red step: `TestIntakeURLReadsTheRecordedKey` fails on T4's branch.
- Depends on: T4 (interface: the field).
- Commit: `secrets: read the intake's own recorded address (CR2, D3770)`
- Reviewer tier: opus, with an independent review: it decides where a person's token and value are sent.

### T5: a value stored before the service exists says what it waits for

- Acceptance: after a successful write through the intake on an installation whose local config has no credentials service, `secrets user set`, `secrets shared set`, a workflow's `secrets set` and `accounts pool contribute` print one line on stderr: the value is served once the credentials service is deployed, naming what `CredentialsInstallationFacts` still refuses (R10). Nothing is printed when the service exists.
- Files: `internal/cli/secrets_intake.go`, `internal/cli/secrets.go`, `internal/cli/secrets_intake_test.go`.
- Interfaces: none new.
- Tests (new): `TestIntakeWriteSaysWhatItWaitsFor` (one case per writer), `TestIntakeWriteSaysNothingWithTheService`.
- Command: `go test ./internal/cli/ -run 'TestIntakeWriteSays' -count=1`
- Red step: `TestIntakeWriteSaysWhatItWaitsFor` fails on `main`: no line.
- Depends on: T3 (one file: `secrets_intake.go` and its test).
- Commit: `secrets: say what a stored value waits for (D3771)`
- Reviewer tier: standard.

### T6: one refusal of a shared-config selection, and offboard uses it

- Acceptance: one helper in a new file refuses a selection that came from the published shared config, in one line naming `--config`; `offboard` calls it right after `selectProject`, before any IAM or roster write. `secretsIntakeServiceURL`'s own refusal is left as it is (T3 and T5 own that file).
- Files: `internal/cli/selection_guard.go` (new), `internal/cli/selection_guard_test.go` (new), `internal/cli/offboard.go`, `internal/cli/offboard_test.go`.
- Interfaces: produces the helper.
- Tests (new): `TestSharedSelectionIsRefused`, `TestOffboardRefusesTheSharedConfigBeforeAnyWrite` (asserts no IAM, roster or intake call); existing `TestOffboard*`.
- Command: `go test ./internal/cli/ -run 'TestSharedSelectionIsRefused|TestOffboard' -count=1`
- Red step: `TestOffboardRefusesTheSharedConfigBeforeAnyWrite` fails on `main`.
- Depends on: none.
- Commit: `offboard: refuse a project selected from the shared config (D3772)`
- Reviewer tier: opus, with an independent review (where an admin's token goes).

### T7: the launch ticket and mobile pairing use the refusal

- Acceptance: the launch paths that call `ticketServiceURL` (`launch_identity.go`, `launch_batch.go`) and `pairMobileEndpoint` refuse a project selected from the shared config, through T6's helper. A caller whose selection can never be the shared config is recorded in the pull request, not changed.
- Files: `internal/cli/launch_identity.go`, `internal/cli/launch_batch.go`, `internal/cli/pair_invite.go`, `internal/cli/launch_identity_test.go`, `internal/cli/pair_invite_test.go`.
- Interfaces: consumes T6's helper.
- Tests (new): `TestLaunchTicketRefusesTheSharedConfig`, `TestBatchLaunchRefusesTheSharedConfig`, `TestPairRefusesTheSharedConfig`.
- Command: `go test ./internal/cli/ -run 'TestLaunchTicketRefusesTheSharedConfig|TestBatchLaunchRefusesTheSharedConfig|TestPairRefusesTheSharedConfig' -count=1`
- Red step: `TestLaunchTicketRefusesTheSharedConfig` fails on `main`.
- Depends on: T6 (interface: the helper).
- Commit: `launch, pair: refuse a project selected from the shared config (D3773)`
- Reviewer tier: opus, with an independent review.

### T8: review-verify and the catalog reads use the refusal

- Acceptance: `reviewverify.go`, `catalog_provider.go`, `image_build_catalog.go` and `image.go`, where they send a token to `configuredCredentialsServiceURL`, refuse a project selected from the shared config through T6's helper. A caller whose selection can never be the shared config is recorded, not changed.
- Files: `internal/cli/reviewverify.go`, `internal/cli/catalog_provider.go`, `internal/cli/image_build_catalog.go`, `internal/cli/image.go`, `internal/cli/reviewverify_test.go`, `internal/cli/catalog_provider_test.go`.
- Interfaces: consumes T6's helper.
- Tests (new): `TestReviewVerifyRefusesTheSharedConfig`, `TestCatalogReadRefusesTheSharedConfig`.
- Command: `go test ./internal/cli/ -run 'TestReviewVerifyRefusesTheSharedConfig|TestCatalogReadRefusesTheSharedConfig' -count=1`
- Red step: `TestReviewVerifyRefusesTheSharedConfig` fails on `main`.
- Depends on: T6 (interface: the helper).
- Commit: `review, catalog: refuse a project selected from the shared config (D3773)`
- Reviewer tier: opus, with an independent review.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T4, T6 |
| 1 | T1, T2, T3, T7, T8 |
| 2 | T5 |

**Critical path:** T4 → T3 → T5, with T4 → T1 (tier large) beside it.

**Edges kept:**
- T1 → T4, T2 → T4, T3 → T4: all need only T4's interface (the field). T4 is already that small contract: the field, its shape check and its never-published rule, with no writer and no reader. Ordering T4 first is what closes the publication window (R9).
- T7 → T6, T8 → T6: the same, for the helper. T6 is the contract and also fixes `offboard`.
- T5 → T3: one file (`secrets_intake.go` and its test).

**Edges broken:** none beyond making T4 and T6 the contracts. The pass is on (`planning.decoupling`, rigor startup).

| File | Writer |
| --- | --- |
| `internal/cli/init_stages.go`, `init_intake_test.go`, `init_credentials_test.go`, `internal/infra/tfvars.go` | T1 |
| `internal/localcfg/localcfg.go`, `shared.go`, `shared_test.go`, `internal/cli/sharedcfg.go`, `sharedcfg_validate_test.go` | T4 |
| `internal/cli/selection_guard.go`, `selection_guard_test.go`, `offboard.go`, `offboard_test.go` | T6 |
| `internal/cli/init.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/writers_labels.go`, `writer_gaps.golden`, `init_intake_config_test.go` | T2 |
| `internal/cli/secrets_intake.go`, `secrets_intake_test.go` | T3 (level 1), T5 (level 2) |
| `internal/cli/testdata/laconic_allowlist.txt` | T3 |
| `internal/cli/launch_identity.go`, `launch_batch.go`, `pair_invite.go`, `launch_identity_test.go`, `pair_invite_test.go` | T7 |
| `internal/cli/reviewverify.go`, `catalog_provider.go`, `image_build_catalog.go`, `image.go`, `reviewverify_test.go`, `catalog_provider_test.go` | T8 |
| `internal/cli/secrets.go` | T5 |

No level holds two writers of one file.

## Estimate

The graph read (`0.34.1`) printed no estimate line: three levels, critical path T4 → T3 → T5, no refusal. Any estimate would be informational and reserve no budget.

## Checks and after-deploy steps

No owner-run check. After deploy: `fugaro update`, which deploys the intake itself. Each task's pull request adds nothing to `### For operators` beyond that. A teammate given a config written after T2 needs that release first (F14).
