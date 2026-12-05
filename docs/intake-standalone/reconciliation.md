# The secrets intake deploys on its own: reconciliation

Checked against `origin/main` at `41d6700e7` on 2026-12-05, amended after review round 1. **Where this disagrees with [spec.md](spec.md), this wins.**

## Assumptions

- **A1.** "Its own facts" (requirement 1) are: a release build outside an agent's session, and an image the run can resolve. Those are the refusals every deploy of the credentials image already has.
- **A2.** One capability: the scope check found nothing to split.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| An intake that stands alone | `modules/installation/intake.tf` is gated on `var.intake` alone and reads only the project, region, runs bucket and launcher lists. The one resource it shares with the service (`secret_lister`) already counts either side. The process (`intakeServiceConfig`, `internal/cli/intake_serve.go`) reads no database and no job table |
| The intake's image | The credentials image: the intake is its `intake serve` subcommand. The deploy path resolves it with `resolveCredentialsImage`; `credentialsResolve` is the memoized form |
| The intake's own URL and people | The root's `intake` output; `fillCredentialsAudience` writes the URL (`infra.SetIntakeURL`) and the workspace roster's people (`renderIntakePeople`, `infra.SetIntakePeople`) |
| Where the client finds it | `intakeURLOf` (`internal/cli/secrets_intake.go`) swaps the first label of `credentials_service.url`. Its callers: `secretsIntakeServiceURL`, `accounts_pool_personal.go` and `offboard.go` (and through it the workspace offboard sweep) |

## Findings

- **F1 (Exists).** The module and the process are already independent of the credentials service. Only the CLI couples them.
- **F2 (the defect).** `deployCredentialsService` (`internal/cli/init_stages.go`) returns when `infra.CredentialsInstallationFacts` refuses or the image does not resolve, before `infra.SetIntake`. Its line names only the service.
- **F3 (Gap, amended after review).** Every later run routes on the `credentials_service` block alone: `recordedCredentialsImage`, the credentials stage's skip, `moveCredentialsImage` and `credentialsResolveBeforeRaise` all return when there is no service block, and `carriedIntake` is reached only through `writeCarriedCredentials`, which needs one. So an intake deployed alone would never have its image moved by a later release, which would break the update HARD RULE.
- **F4 (Gap).** `fillCredentialsAudience` returns when the tfvars carry no service block, and it is what writes the intake's URL and the workspace roster's people. A standalone intake would keep the placeholder audience (`intake_url_unassigned`) and, on a workspace's project, no people: it would admit nobody. Its no-change refusal names `credentials_service.url` only.
- **F5 (Wrong, found in review).** `deployCredentialsService` writes `SetIntake(doc, infra.Intake(pinned))` unconditionally, and `SetIntake` replaces the whole block. When the service arrives later on an installation that already has a standalone intake, the intake's `url` and `people` would be wiped until the next fill.
- **F6 (Gap).** The local config has no intake key: `writeConfig` (`internal/cli/init.go`) records `credentials_service` from the outputs and nothing for the intake, and `intakeURLOf` refuses without `credentials_service.url`. A new key needs its settings-registry row (`internal/settings/registry.go`), the matching `$defs.keyDefaults` entry in `schemas/settings.schema.json` (`TestSettingsSchema`), a line in `internal/cli/testdata/writer_gaps.golden`, and a shape check on load like `validCredentialsServiceURL`.
- **F7 (Gap, the trust rule).** `Config.Shared()` (`internal/localcfg/shared.go`) publishes every field it does not drop, and `ParseShared` decodes strictly. A published `intake.url` would let anyone who can write the runs bucket name where a person's token goes, and would stop every teammate whose Fugaro does not know the key. The key must be dropped by `Shared()` and listed in `sharedForbidden` (`internal/cli/sharedcfg.go`).
- **F8 (Gap, spec open question 1).** Values written through the intake are served only by the credentials service. The writers are `secrets user set` and `secrets shared set` (`secretsIntakeSet`), a workflow's `secrets set` (`secretsSetWorkflowSecret`, `internal/cli/secrets.go`), `accounts pool contribute` and `accounts pool add --personal`. Asked as D3771.
- **F9 (Exists, was U2).** `doctor`'s intake check needs no service block: `doctorSecretManagerChecks` skips only when there is neither a Secret Manager client nor a service, and `doctorIntakeChecks` reads only the IAM policy.
- **F10 (requirement 5).** No run calls the intake (a run holds slips from the credentials service), so deploying it changes nothing a run holds.
- **F11 (Convention).** The deploy path checks the facts before the image resolve so that an installation that cannot carry the service spends no registry read. Deploying the intake regardless adds one resolve (a registry read and its signature check) to every `update` of such an installation.
- **F12 (Rule, another plan).** `docs/credentials-identity-repo` T9 and T13 rewrite `CredentialsInstallationFacts` and `deployCredentialsService` and edit `internal/localcfg/localcfg.go`. Neither plan waits on the other; whichever lands second rebases over the first.

## Resolutions

- **R1 (F2, F3, A1).** The intake is deployed whenever the run may deploy the credentials image and the image resolves (with `credentialsResolve`), independent of `CredentialsInstallationFacts`. Every later run treats an intake block as something to move, like the service's: `recordedCredentialsImage`, the stage skip and `moveCredentialsImage` read the intake's image when there is no service block.
- **R2 (F4).** The fill writes the intake's URL and people whether or not the service block exists, and its no-change refusal has an intake-only form.
- **R3 (F5).** An existing intake block is kept when the service arrives: only its image moves.
- **R4 (requirement 3).** When the service is skipped, `update` prints its line as today and the intake's own line. Under `--plan-only` or a declined apply the line says the intake is planned, not deployed.
- **R5 (requirement 4).** An installation at the previous release with no intake gets one; one with both keeps both; an intake-only one moves its image on the next release. A test each.
- **R6 (requirement 6, F7).** The module is unchanged, so the intake's reach is unchanged and `SECURITY.md` needs no edit. The new key is never published.
- **R7 (F6, D3770).** `intakeURLOf` reads `intake.url` first, so all three callers get it; no caller's selection rule changes.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3770 | Where does `fugaro secrets` read the intake's address? | A new local config key `intake.url`, written by `update` from the outputs, with today's swap as the fallback for a config without the key | **New key, swap as fallback** (2026-12-05, as recommended). Never published (F7) |
| D3771 | What does a write through the intake do before the credentials service exists? | Store the value and say so in one line | **Store it, say so** (2026-12-05, as recommended). **Wording amended after review:** the line names what the service still needs (a repository with a workflow, or the Firebase backend), since `update` alone does not deploy it there, and it is printed by every writer F8 lists |

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- **U1.** Whether an installation with no Firebase backend still exists, given every setup now creates one. The no-Firebase test pins the behaviour either way.
