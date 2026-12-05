# The secrets intake deploys on its own: reconciliation

Checked against `origin/main` at `41d6700e7` on 2026-12-05, amended after review rounds 1 and 2. **Where this disagrees with [spec.md](spec.md), this wins.**

## Assumptions

- **A1.** "Its own facts" (requirement 1) are: a release build outside an agent's session, and an image the run can resolve. Those are the refusals every deploy of the credentials image already has.
- **A2.** One capability: the scope check found nothing to split.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| An intake that stands alone | `modules/installation/intake.tf` is gated on `var.intake` alone and reads only the project, region, runs bucket and launcher lists. The one resource it shares with the service (`secret_lister`) already counts either side. The process (`intakeServiceConfig`, `internal/cli/intake_serve.go`) reads no database and no job table |
| The intake's image | The credentials image: the intake is its `intake serve` subcommand. The deploy path resolves it with `resolveCredentialsImage`; `credentialsResolve` is the memoized form |
| The intake's own URL and people | The root's `intake` output; `fillCredentialsAudience` writes the URL (`infra.SetIntakeURL`) and the workspace roster's people (`renderIntakePeople`, `infra.SetIntakePeople`) |
| Where the client finds it | `intakeURLOf` (`internal/cli/secrets_intake.go`) swaps the first label of `credentials_service.url`. Its callers: `secretsIntakeServiceURL`, `accounts_pool_personal.go` and `offboard.go`. `secretsIntakeServiceURL` refuses a project selected from the published shared config; the other two do not |

## Findings

- **F1 (Exists).** The module and the process are already independent of the credentials service. Only the CLI couples them.
- **F2 (the defect).** `deployCredentialsService` (`internal/cli/init_stages.go`) returns when `infra.CredentialsInstallationFacts` refuses or the image does not resolve, before `infra.SetIntake`. Its line names only the service.
- **F3 (Gap, amended after review).** Every later run routes on the `credentials_service` block alone: `recordedCredentialsImage`, the credentials stage's skip, `moveCredentialsImage` and `credentialsResolveBeforeRaise` all return when there is no service block, and `carriedIntake` is reached only through `writeCarriedCredentials`, which needs one. So an intake deployed alone would never have its image moved by a later release, which would break the update HARD RULE. Those functions cannot simply learn to read an intake block: about a dozen callers (`credentialsMoveHeld`, `orchestratorToWrite`, the version stamp, the image-map retirement, the identity minter rows) read a non-nil document as "the service exists", `ensureCredentialsService` deploys the service only when it is nil, and `moveCredentialsImage`'s refreshes refuse a document with no service block.
- **F4 (Gap).** `fillCredentialsAudience` returns when the tfvars carry no service block, and it is what writes the intake's URL and the workspace roster's people. A standalone intake would keep the placeholder audience (`intake_url_unassigned`) and, on a workspace's project, no people: it would admit nobody. Its no-change refusal names `credentials_service.url` only.
- **F5 (Wrong, found in review).** `deployCredentialsService` writes `SetIntake(doc, infra.Intake(pinned))` unconditionally, and `SetIntake` replaces the whole block. When the service arrives later on an installation that already has a standalone intake, the intake's `url` and `people` would be wiped until the next fill.
- **F6 (Gap).** The local config has no intake key: `writeConfig` (`internal/cli/init.go`) records `credentials_service` from the outputs and nothing for the intake, and `intakeURLOf` refuses without `credentials_service.url`. A new key needs its settings-registry row (`internal/settings/registry.go`), the matching `$defs.keyDefaults` entry in `schemas/settings.schema.json` (`TestSettingsSchema`), a line in `internal/cli/testdata/writer_gaps.golden`, and a shape check on load like `validCredentialsServiceURL`.
- **F7 (Gap, the trust rule).** `Config.Shared()` (`internal/localcfg/shared.go`) publishes every field it does not drop, and `ParseShared` decodes strictly. A published `intake.url` would let anyone who can write the runs bucket name where a person's token goes, and would stop every teammate whose Fugaro does not know the key. The key must be dropped by `Shared()` and listed in `sharedForbidden` (`internal/cli/sharedcfg.go`).
- **F8 (Gap, spec open question 1).** Values written through the intake are served only by the credentials service. The writers that can reach a standalone intake are `secrets user set` and `secrets shared set` (`secretsIntakeSet`), a workflow's `secrets set` (`secretsSetWorkflowSecret`, `internal/cli/secrets.go`) and `accounts pool contribute`. `accounts pool add --personal` cannot: it reads the pool record from the credentials service first (`personalPoolServiceURL`). The shared writers and `offboard` also need the derived admin list, which `update` publishes only with the Firebase backend, so on an installation without one only `secrets user set` succeeds. Asked as D3771.
- **F9 (Exists, was U2).** `doctor`'s intake check needs no service block: `doctorSecretManagerChecks` skips only when there is neither a Secret Manager client nor a service, and `doctorIntakeChecks` reads only the IAM policy.
- **F10 (requirement 5).** No run calls the intake (a run holds slips from the credentials service), so deploying it changes nothing a run holds.
- **F11 (Convention).** The deploy path checks the facts before the image resolve so that an installation that cannot carry the service spends no registry read. Deploying the intake regardless adds one resolve (a registry read and its signature check) to every `update` of such an installation.
- **F12 (Rule, another plan).** `docs/credentials-identity-repo` T9 and T13 rewrite `CredentialsInstallationFacts` and `deployCredentialsService` and edit `internal/localcfg/localcfg.go`. Neither plan waits on the other; whichever lands second rebases over the first.
- **F13 (Gap, found in review).** `fugaro offboard` selects its project with `selectProject`, which can fall back to the published shared config, and then sends the admin's Google ID token to the address `intakeURLOf` derives, with no shared-config refusal. Anyone who can write the runs bucket can publish a `credentials_service.url` whose swap points at a host of theirs, and collect an offboarding admin's token, which is replayable at the real intake for about an hour (`SECURITY.md`). `fugaro secrets` refuses that selection; `offboard` does not. Asked as D3772.
- **F14 (Rule).** `localcfg.Parse` decodes strictly, so a config carrying `intake.url` is refused by a Fugaro older than T2's release. That is the rule for every new local config key: a teammate handed the owner's file upgrades first.

## Resolutions

- **R1 (F2, F3, A1, amended after review).** `recordedCredentialsImage`, the stage skip, `moveCredentialsImage` and `credentialsResolveBeforeRaise` stay as they are. In `ensureCredentialsService`'s no-service branch, which every update of such an installation runs, the image is resolved once (`credentialsResolve`) whatever `CredentialsInstallationFacts` answers: an intake block whose image is stale (`credentialsImageStale`) gets `SetIntakeImage`, and no block gets `SetIntake`. The intake reads no published node (`carriedIntake`'s comment), so moving it before the policy stage is safe; T1 corrects `moveCredentialsImage`'s comment, which implies otherwise.
- **R2 (F4).** The fill writes the intake's URL and people whether or not the service block exists, and its no-change refusal has an intake-only form.
- **R3 (F5).** An existing intake block is kept when the service arrives: only its image moves.
- **R4 (requirement 3).** When the service is skipped, `update` prints its line as today and the intake's own line. Under `--plan-only` or a declined apply the line says the intake is planned, not deployed.
- **R5 (requirement 4).** An installation at the previous release with no intake gets one; one with both keeps both; an intake-only one moves its image on the next release. A test each.
- **R6 (requirement 6, F7).** The module is unchanged, so the intake's reach is unchanged and `SECURITY.md` needs no edit. The new key is never published.
- **R7 (F6, D3770).** `intakeURLOf` reads `intake.url` first, so `fugaro secrets` and `offboard` get it. `accounts pool add --personal` keeps needing the service (F8).
- **R8 (T2's shape check).** The loader requires `intake.url` to be https with a leading `fugaro-intake-` host label, as tight as the swap's own output.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3770 | Where does `fugaro secrets` read the intake's address? | A new local config key `intake.url`, written by `update` from the outputs, with today's swap as the fallback for a config without the key | **New key, swap as fallback** (2026-12-05, as recommended). Never published (F7) |
| D3771 | What does a write through the intake do before the credentials service exists? | Store the value and say so in one line | **Store it, say so** (2026-12-05, as recommended). **Wording amended after review:** the line names what the service still needs (a repository with a workflow and the Firebase backend), since `update` alone does not deploy it there, and it is printed by every writer F8 lists that can reach the intake |
| D3772 | How to handle F13, `offboard` sending a token to an address read from the published shared config? | Report it privately first | **Fix it openly in this plan** (2026-12-05, not the recommendation): every caller of `intakeURLOf` refuses a project selected from the shared config, in T3 |

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- **U1.** Whether an installation with no Firebase backend still exists, given every setup now creates one. The no-Firebase test pins the behaviour either way.
