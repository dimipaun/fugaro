# The secrets intake deploys on its own: reconciliation

Checked against `origin/main` at `41d6700e7` on 2026-12-05. **Where this disagrees with [spec.md](spec.md), this wins.**

## Assumptions

- **A1.** "Its own facts" (requirement 1) are: a release build outside an agent's session, and an image the run can resolve. Those are the refusals every deploy of the credentials image already has.
- **A2.** One capability: the scope check found nothing to split.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| An intake that stands alone | `modules/installation/intake.tf` is gated on `var.intake` alone and reads only the project, region, runs bucket and launcher lists. The process (`intakeServiceConfig`, `internal/cli/intake_serve.go`) reads no database and no job table |
| The intake's image | The credentials image: the intake is its `intake serve` subcommand. `credentialsResolve` (memoized) resolves it |
| The intake's own URL | The root's `intake` output; `infra.SetIntakeURL` writes it into the tfvars as the audience |
| Where the client finds it | `intakeURLOf` (`internal/cli/secrets_intake.go`) swaps the first label of `credentials_service.url` |

## Findings

- **F1 (Exists).** The module and the process are already independent of the credentials service (table above). Only the CLI couples them.
- **F2 (the defect).** `deployCredentialsService` (`internal/cli/init_stages.go`) returns when `infra.CredentialsInstallationFacts` refuses or the image does not resolve, before `infra.SetIntake`. The refusal's line names only the service.
- **F3 (Gap).** `carriedIntake` takes the intake's image from the credentials service's block (`infra.CredentialsServiceImageOf`), so an installation with no service block never gets an intake on an upgrade either.
- **F4 (Gap, not in the spec).** `fillCredentialsAudience` returns at once when the tfvars carry no credentials service block, and it is what writes the intake's URL as its audience. A standalone intake would be deployed with the placeholder audience (`intake_url_unassigned`) and admit nobody. The audience fill must handle the intake alone.
- **F5 (Gap).** The local config has no intake key: `writeConfig` (`internal/cli/init.go`) records `credentials_service` from the outputs and nothing for the intake, and `intakeURLOf` refuses without `credentials_service.url`. The settings registry (`internal/settings/registry.go`) lists `credentials_service.url`, so a new key gets its own entry.
- **F6 (Gap, spec open question 1).** Values written through the intake are served only by the credentials service. Before it exists they wait in Secret Manager. Asked as D3771.
- **F7 (Exists, spec open question 2).** The intake's grants read `var.launchers`, `var.launcher_accounts` and the runs bucket, none from the credentials service block. One resource is shared (`intake.tf`'s `count = local.intake_on || local.credentials_service_on`), and it already counts either side.
- **F8 (requirement 5).** No run calls the intake (a run holds slips from the credentials service), so deploying it changes nothing a run holds.

## Resolutions

- **R1 (F2, F3, A1).** The intake is written into the tfvars whenever the run may deploy the credentials image and the image resolves, before and independent of `CredentialsInstallationFacts`. `carriedIntake` resolves the image itself when no service block carries one.
- **R2 (F4).** The audience fill writes the intake's URL whether or not the service block exists.
- **R3 (requirement 3).** When the service is skipped, `update` prints its line as today, and the intake's state in its own line.
- **R4 (requirement 4).** An installation at the previous release with no intake gets one at its next `update`; one that has both keeps both unchanged. A test each.
- **R5 (requirement 6).** The module is unchanged, so the intake's reach is unchanged; `SECURITY.md` needs no edit.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3770 | Where does `fugaro secrets` read the intake's address? | A new local config key `intake.url`, written by `update` from the outputs, with today's swap as the fallback for a config without the key | **New key, swap as fallback** (2026-12-05, as recommended) |
| D3771 | What does `fugaro secrets set` do before the credentials service exists? | Store the value and say in one line that it is served once `fugaro update` deploys the service | **Store it, say so** (2026-12-05, as recommended) |

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- **U1.** Whether an installation with no Firebase backend still exists, given every setup now creates one. The no-Firebase test pins the behaviour either way.
- **U2.** Whether `doctor`'s `secrets-intake` check (`internal/cli/doctor_brokering.go`) assumes a credentials service block. T1's tests run it on a standalone intake.
