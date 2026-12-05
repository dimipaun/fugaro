# Coupling and rigidity audit: the class C pass

Base commit `8b83d2ae9`. Produced by `claude -p --agent coupling-auditor` (Read, Grep and Glob only) in a clean worktree; the worktree's `git status --porcelain --ignored` was unchanged across the run. The executor ran the `git log` checks below and screened for R4 and R7 before committing. Temporary: RP merges this into `report.md` and deletes it.


Base commit: `8b83d2ae9` (this worktree). I read only tracked files and ran no commands.
Calibration: applicable. The repository table is present at `8b83d2ae9`, and it is CR-C1 below, with every guard the brief names.

## Inventory rows

`docs/coupling-rigidity-audit/inventory.md` (rows 1–51, read at `b2487d16e`) is the baseline. At `8b83d2ae9` I re-read the rows this pass relies on, and their cited lines have not moved: rows 7, 14, 33, 35, 50 and 51. Below are the rows I traced, plus the inputs the inventory lacks (marked **new**).

| Process or service | Input | Producer | Producer runs | Data changes | Consumers |
| --- | --- | --- | --- | --- | --- |
| Credentials service (CS) | env `FUGARO_JOB_ACCOUNTS` (required in installation mode, `credentialsServiceEnvNames`, `internal/cli/credentials_serve.go:446-450`) | `var.credentials_service.job_accounts` from `infra.CredentialsJobAccounts` (`internal/infra/tfvars.go:997`), rendered at `deploy/terraform/gcp/modules/installation/credentials.tf:733-734` | every `setup`/`update` (U) | each repository or workflow enrolment | `credentialsServiceJobAccounts` (`credentials_serve.go:1909`): job accounts, the repository table, repository build accounts |
| CS | `credsvc.AuthConfig` rows: the profile-job account derived from the rows' shared email domain (**new**: `internal/credsvc/auth.go:754`, `internal/credsvc/identity_ticket.go:736-770`) | the same rows as above | U | each enrolment | `NewAuthenticator` guard (`auth.go:762`); `profileJobAccountAdmitted` (`identity_ticket.go:641`) |
| CS launch scope | `LaunchScopeConfig.Repos` (**new** as a launcher-facing refusal: `internal/credsvc/identity_scope.go:165-167`) | the same table | U | each enrolment | ticket route; the launcher's message at `internal/cli/launch_identity.go:716-717` |
| Mobile service | the seven required names (`internal/cli/credentials_mobile.go:96-100`); only `FUGARO_PROJECT`, `FUGARO_RTDB_URL` and `FUGARO_FIREBASE_PROJECT` are used, plus optional `FUGARO_IMPLICIT_ADMINS` (line 141) and the mobile deployment node (line 121) | `mobile_service.tf:233-234` renders the table; the switch is `mobile_service_on = credentials_service_on && var.enable_mobile_service` (line 86) | U | as CS | `mobileServiceConfig` |
| Secrets intake | whether the intake block is written at all (**new**) | `deployCredentialsService` (`internal/cli/init_stages.go:1943`; returns at 1948-1950 before `infra.SetIntake` at 2009); `carriedIntake` (`init_stages.go:1595`, which needs `infra.CredentialsServiceImageOf` at 1599-1601) | U | each enrolment (through the repository table); once per Firebase setup | `var.intake` → `intake.tf:37` `intake_on` |
| Launcher, person side (`fugaro secrets set`) | the intake's URL, derived from the local config's `credentials_service.url` by swapping the service name (**new**: `secretsIntakeServiceURL`, `internal/cli/secrets_intake.go:662`, rationale at 630-641) | `writeConfig` from the CS apply outputs | U | once | the intake client |
| `fugaro creds set` | `infra.CredentialsNamesRepositoryJob` (`tfvars.go:1034`) | the local config | per call | each enrolment | `bundleNextStep` (`internal/cli/creds.go:441-446`) |
| Deployer code | `infra.CredentialsInstallationFacts` (`tfvars.go:907`) | the local config | U | each enrolment | `deployCredentialsService` (`init_stages.go:1948`); shared profile jobs (`internal/infra/projectjobs.go:409-411`) |
| Installation module | `var.coordinator.repos` must be non-empty when `deploy_job` (**new**: `deploy/terraform/gcp/modules/installation/variables.tf:581-582`) | `infra.Coordinator` / `CoordinatorRepos` (`internal/infra/firebase.go:172, 218`) | U | each enrolment | coordinator job (not classified here, see "Areas not covered") |
| CS, intake | env `FUGARO_LAUNCHER_ACCOUNTS` | `var.launcher_accounts` (+ `intake_people` for the intake, `intake.tf:106`) | U | each roster change | `credentialsServiceLaunchers` (`credentials_serve.go:1561`, read at 701; `internal/cli/intake_serve.go:207`) |
| Deployer identity | `var.managed_deployer_scoped`, `var.operators` | tfvars | U | once per project; each admin change | `deployer.tf:70`, `:501-514` |

## Findings (rank order)

### CR-C1: the repository table: the credentials service, its key bundle, the intake and launches cannot exist until a repository with a workflow does

- **class:** C. The concepts are **credentials** (the credentials service, its key bundle and its callers) and **repositories** (the local config's repositories with a workflow, which are themselves **jobs**). Cites **RC77** (`docs/repo-coupling-audit/report.md:263`, "Owned: M2"), which is still live.
- **evidence: the guards.** The list may still be incomplete.
  1. **`infra.CredentialsJobAccounts`** (`internal/infra/tfvars.go:997`) builds the table from `lc.Repos` entries that have a workflow. At 1020-1021 it refuses an empty one: "the installation has no repository job to bind the credentials service to (the local config names no repository with a workflow) …". `credentialsInstallation` (918) calls it, and so do **`infra.CredentialsInstallationFacts`** (907-910), `infra.Credentials` (793, 797) and `RefreshCredentialsServiceJobAccounts` (1125, 1163).
  2. **The installation module's `credentials_service` validation** (`deploy/terraform/gcp/modules/installation/variables.tf:718-735`) requires `length(var.credentials_service.job_accounts) > 0` (722). Small drift: the error text says "with all three set", but the condition at 723-725 admits an empty workflow.
  3. **`credentials.tf:733-734`** renders `FUGARO_JOB_ACCOUNTS = jsonencode(var.credentials_service.job_accounts)`. **`mobile_service.tf:233-234`** renders the same value.
  4. **`serveCredentials`** (`internal/cli/credentials_serve.go:165`) calls `credentialsServiceConfig` (636). That function requires all seven names, `FUGARO_JOB_ACCOUNTS` included (656-665, list at 446-450), and calls **`credentialsServiceJobAccounts`** (829 → 1909). That function refuses an empty table at 1920-1921 ("FUGARO_JOB_ACCOUNTS names no job … Nothing was started"). The build class is derived from the same rows (1971), so a repository's builds are admitted only where it has a workflow row.
  5. **`credsvc.NewServer`** (`internal/credsvc/server.go:1083`; guard at 1173-1197): "credsvc: the service has no repository table, so it can bind no run to a repository". Unless a resolver is handed in.
  6. **`credsvc.NewAuthenticator`** (`internal/credsvc/auth.go:748`; case at 762-770): "no job service account of any class".
  7. **The deployer stage `deployCredentialsService`** (`internal/cli/init_stages.go:1943`). It prints "the credentials service is not deployed: <refusal>" and returns at 1948-1950, so neither the service nor the intake block is written (CR-C2).
  8. **`bundleNextStep`** (`internal/cli/creds.go:441-446`, wired at 428). With no repository job it ends the missing-container refusal with "merge fugaro.yaml, run `fugaro setup`, then set the key". This is the ordering signal: the bundle container is `count = local.credentials_service_on` (`credentials.tf:208-209`).
  9. **`internal/cli/doctor_brokering.go`**: `doctorCredentialsServiceDeployed` (205). The info line at 209 says the service "needs the installation's Firebase backend and at least one repository job". At 217 it reads `infra.CredentialsJobAccounts`.
  10. **The mobile service requires the variable without using it.** `mobileServiceConfig` (`internal/cli/credentials_mobile.go:94`) loops over every name in `credentialsServiceEnvNames` (96-100). The file never reads `envJobAccounts`; grep finds only `env[envRTDBURL]`, `env[envFirebaseFP]` and `env[envProject]`. Three other required names go unused too (`FUGARO_GCP_PROJECT`, `FUGARO_REGION`, `FUGARO_CREDENTIALS_SERVICE_URL`). On top of that, `mobile_service_on` exists only with the credentials service block (`mobile_service.tf:86`).
  11. Guards beyond the brief's list:
      - The launch scope, `identity_scope.go:165-167`: "this installation has no repository %q". The launcher turns this into `launch_identity.go:717`, which blames the roster: "the roster the service verifies against names the repositories each caller may launch".
      - Shared profile jobs: `internal/infra/projectjobs.go:409-411` refuses the whole installation spec when the facts fail and no CS URL is recorded.
      - The profile-job account's derivation (CR-C3).
- **Producer:** `infra.Credentials` on first deploy; `writeCarriedCredentials` → `RefreshCredentialsServiceJobAccounts` on later runs (inventory row 7). The producer runs on every `setup`/`update`. The data changes with each repository enrolment.
- **Tests that pin it (intent):**
  - `internal/credsvc/newserver_jobaccounts_test.go:32` `TestServerBindsAnEmptyJobTableOnlyThroughAResolver`
  - `deploy/terraform/gcp/roots/installation/tests/installation.tftest.hcl:3445` `credentials_service_job_table_must_not_be_empty`
  - `internal/cli/credentials_serve_test.go:601`
  - `internal/cli/creds_test.go:1272`, which pins the merge, setup, key ordering word for word
  - `internal/cli/doctor_brokering_test.go:2359`
  - `internal/infra/tf/credentials_golden_test.go:193`

  `internal/cli/init_credentials_test.go:1357` pins only the Firebase half of the deploy skip. **Drift:** no test calls `mobileServiceConfig`, so its requirement of the unused name is unpinned.
- **Documents:**
  - The guard comments cite D143: `auth.go:769`, `server.go:1178`, `credentials_serve.go:577-579`, `variables.tf:687-690`.
  - `.claude/rules/credentials-service.md:16` and `SECURITY.md:142` say "`fugaro update` deploys it on every installation". The code contradicts that (reconciliation F8).
  - `SECURITY.md:254`: "an empty list is a statement rather than a missing gate".
- **rests on:** both code and documents, read at `8b83d2ae9`.
- **who hits it:**
  - **Every new project.** `fugaro setup`/`update` prints "the credentials service is not deployed: the installation has no repository job …". `fugaro creds set` refuses with "… merge fugaro.yaml, run `fugaro setup`, then set the key".
  - **Every repository change.** A person launching a newly enrolled repository before the next `update` gets the `launch_identity.go:717` refusal, which names the roster and not the table.
  - **Operators only:** the Cloud Logging line "FUGARO_JOB_ACCOUNTS names no job".
- **verdict:** real defect. The stated reason, D143's "a service that admits nobody is one an operator would read as healthy while every run halted", has lapsed on three counts:
  1. Every other class list starts empty and admits nobody: verifiers, persons, launchers, review, shared, build and orchestrator (`credentials_serve.go:679-766`). `SECURITY.md:254` calls that the fail-closed state.
  2. With no repository job there is no run to halt.
  3. The same binary already starts with an empty table in workspace mode (`credentials_serve.go:461-472`; `server.go:1173` resolver arm). The owner's own plan calls dropping the `NewAuthenticator` check "a loosening of D143" (`docs/credentials-identity-repo/reconciliation.md:24`, F13).

  The documents that say the service is deployed "on every installation" lag the code.
- **seam:** the published policy node `config/policy` (`internal/projectpolicy/paths.go`), which `credsvc.RTDBPolicy` already reads live on each call (inventory row 24; `server.go:941`). It is written by `fugaro project policy publish` and the update's policy-migrate stage (owner or admin), plus a repository claim signed into the run identity: the owner plan's `AdmitRepo`/T7 route. The workspace mode's published-node resolver (F11) is the existing precedent.
  - What stays static as IAM: per-repository job accounts' `run.invoker` grants on installations whose job-model switch is off (reconciliation F13).
  - Main risks: identities in flight without the claim, which is why the owner plan waits a 169 h window (T9); and CLI/service release skew.
- **owner:** `docs/credentials-identity-repo` (T8, T9, T10; `implementation-plan.md:89-105`), plus RC77 (M2). The plan exists, but its file lists omit:
  - `internal/cli/creds.go`. `bundleNextStep` reads `CredentialsNamesRepositoryJob` directly, so T9 making the facts pass leaves the ordering message in place.
  - The `launch_identity.go:717` wording.
  - The mobile service's unused requirement. F13 says "needs no change", which is true only because `[]` is a non-empty string.
- **confidence:** high on the code. Running `git log` on the documents (below) would settle whether "every installation" was ever true.
- **class S side:** for the PS pass to file as `CR-S<n>: the repository table …`. The table is rendered at `update` and read once at start, and the refresh unions without ever removing (`tfvars.go:1167-1179`). Cross-link both ways.

### CR-C2: the secrets intake is deployed only beside the credentials service, so it inherits the repository table and the Firebase backend

- **class:** C. The concepts are the **secrets intake** (a credentials entry point that holds no bundle and no database) on one side, and **repositories** (through CR-C1) plus the credentials service's block on the other.
- **evidence:**
  - `deployCredentialsService` returns at `internal/cli/init_stages.go:1948-1950` before `infra.SetIntake` (2009). The comment at 2005-2008 itself says the intake "holds no bundle and no database, so the facts CredentialsInstallationFacts refused above are the service's alone".
  - `carriedIntake` (`init_stages.go:1595-1611`) adds the intake only where `infra.CredentialsServiceImageOf` finds a CS block (1599-1601). Its call site is 1544-1548.
  - The intake process reads no job accounts, no Firebase setting and no database: `intakeServiceConfig`, `internal/cli/intake_serve.go:182-189, 195-227`.
  - The module itself is independent: `intake.tf:37` gates on `var.intake != null` alone.
  - Client side, `secretsIntakeServiceURL` (`internal/cli/secrets_intake.go:662`; 630-641) derives the intake's address from `credentials_service.url`.
  - Tests: not checked (UNVERIFIED).
- **rests on:** code, read at `8b83d2ae9`.
- **who hits it:** every new project with no repository with a workflow, or with no Firebase backend. `update` prints only "the credentials service is not deployed: …". The intake's absence is never named in that line. A later `fugaro secrets set` through the intake meets either a missing `credentials_service.url` or a 404.
- **verdict:** real defect. The only reason given is shared packaging ("one pin of one image", `init_stages.go:1532-1534`), and that does not require the service's facts. No seed document covers it.
- **seam:** the intake's own block `var.intake`, already independent in the module, together with the intake URL output the apply already returns (inventory row 48). That output can be written into the local config by `writeConfig`, which is owned by `setup`/`update`. The invoker grant (`intake.tf:101`) stays static as IAM. Main risk: one more running service on a project without a Firebase backend. Its trust boundary is unchanged, because the intake's reach is Secret Manager names under `fugaro_u_`/`fugaro_p_` and one bucket object.
- **owner:** none by name. `docs/credentials-identity-repo` T9 ("the key bundle container and the service deploy with no repository") would remove the repository half indirectly. The Firebase half and the URL derivation stay.
- **confidence:** medium-high. A test that updates a project with no repository and asserts no `intake` key in tfvars would settle it.

### CR-C3: the profile job's account is derived from the repository rows' email domain, not from the installation's GCP project

- **class:** C. The concepts are **jobs** (the profile job's admission) and **repositories** (the rows of `FUGARO_JOB_ACCOUNTS`).
- **evidence:**
  - `NewAuthenticator` computes `profileJobProject := accountProject(configuredJobAccountEmails(cfg))` (`internal/credsvc/auth.go:754`) and builds the profile-job account from it (1162-1165).
  - `configuredJobAccountEmails` (`identity_ticket.go:757-770`) and `accountDomain` (705-718) return "" when there are no rows.
  - The ticket route admits a profile job only when its domain equals `installationAccountDomain()` (`identity_ticket.go:641-646`, function at 695-697). With no rows, it is "".
  - The comment at 685-689 justifies not using `AuthConfig.Project` because that is the Fugaro project. But the process already holds `FUGARO_GCP_PROJECT` (`credentials_serve.go:721, 829`).
  - Tests: not checked.
- **rests on:** code, read at `8b83d2ae9`.
- **who hits it:** nobody today, because CR-C1's guards keep the table non-empty. It becomes live when the owner's T8/T9 let the service start with an empty table. Profile-job runs on an installation with no repository row would then be refused at the ticket route as "not admitted", with no cause named.
- **verdict:** real defect, latent. The reason given ("no project to hold an ask's account to") lapsed once `FUGARO_GCP_PROJECT` became a required input. This tightens admission rather than widening it, so it is not a trust weakening.
- **seam:** `FUGARO_GCP_PROJECT`, written by Terraform `var.project`, which never changes (inventory row 2). It is already required and already read. Main risk: mixing the Fugaro project and the GCP project, which the existing comment warns about.
- **owner:** `docs/credentials-identity-repo` T8 removes the `NewAuthenticator` check (`implementation-plan.md:90`). No task's acceptance names `accountDomain` or `profileJobAccountAdmitted`.
- **confidence:** medium. A hermetic test with an empty table and a profile-job ask would settle it; the plan's T12 is the natural place.

### CR-C4: the launcher class is rendered from the roster into both the credentials service and the intake

- **class:** C (candidate). The concepts are **people/access** (the roster) and **credentials** (who may ask the services).
- **evidence:**
  - `credentialsServiceLaunchers` (`internal/cli/credentials_serve.go:1561`) is read at 701 (CS) and at `internal/cli/intake_serve.go:207`.
  - The module writes the IAM invoker set and the process class from one expression: `intake.tf:80, 101, 106` and inventory rows 14, 15, 35.
  - The empty-class rule is at `credentials_serve.go:697-704`.
- **rests on:** both, read at `8b83d2ae9`.
- **who hits it:** operators, on each roster change. The class lags until `update`, which is the class S side and belongs to the PS pass.
- **verdict:** deliberate boundary.
- **why it stays:** `SECURITY.md:254` defines the people classes as admission lists, where an empty list "is a statement rather than a missing gate". The code keeps the IAM grant and the process class as one list, so they "can never drift" (`intake.tf:96-100`). Making it dynamic would move admission from an owner-applied IAM-paired list to a database node that more principals can write. That widens who decides who reaches every model credential.
- **owner:** none needed. The workspace-roster half (`intake_people`) belongs to the workspace pass.
- **confidence:** high for the C verdict.

### CR-C5: the managed-deployer identity: one switch gates seven roles, and operators gate impersonation

- **class:** C (candidate). The concepts are **managed projects** and **access** (operators).
- **evidence:**
  - `deploy/terraform/gcp/modules/installation/deployer.tf:1-68` (rationale) and `:70` (account).
  - `var.managed_deployer_scoped` gates the seven `fmgd-`-fenced roles.
  - `fugaro_deployer_token_creator` is `for_each = toset(var.operators)` (501-514).
  - `SECURITY.md:192, 467` refer to the managed deployer.
- **rests on:** both, read at `8b83d2ae9`.
- **who hits it:** operators only.
- **verdict:** deliberate boundary.
- **why it stays:** D75 (`deployer.tf:1-4`, `docs/managed-projects`), the managed-deployer fence spec and `SECURITY.md`. The one switch gates one identity's own roles, so there is no second concept. Impersonation scoped to operators is the fence itself. Moving it to runtime data would let a database writer grant `serviceAccountTokenCreator` on an account with project-wide create.
- **owner:** none needed.
- **confidence:** high.

## Table

| id | class | verdict | one line | owner |
| --- | --- | --- | --- | --- |
| CR-C1 | C | real defect | the repository table: the credentials service, bundle, intake and launches wait on a repository with a workflow | `docs/credentials-identity-repo` T8–T10; RC77 (M2); plan omits `creds.go`, launch message, mobile |
| CR-C2 | C | real defect | the secrets intake is deployed only beside the credentials service | none by name (T9 helps indirectly) |
| CR-C3 | C | real defect (latent) | the profile job's account is derived from repository rows' domain | `docs/credentials-identity-repo` T8 (not named) |
| CR-C4 | C | deliberate boundary | the launcher class rendered from the roster into CS and intake | `SECURITY.md` |
| CR-C5 | C | deliberate boundary | managed-deployer identity: one switch, operator-scoped impersonation | D75, `SECURITY.md` |

## Areas not covered

- The workspace credentials service and workspace mode (F11; its empty-table start is cited as the seam for CR-C1).
- The coordinator job and front door (candidate: `variables.tf:581-582` requires at least one repository when `deploy_job`; see RC66, RC71).
- The orchestrator, history, licence, voice, reports and catalog-check jobs.
- The Batch compute root (`internal/infra/compute.go:333`, "at least one run account": RC107).
- Per-repository roots, the Firebase root, the runner, and the mobile service's database nodes and mobile app.
- Class S throughout (PS pass).

## UNVERIFIED

- Whether `credsvc.AuthConfig` has, or could take, a GCP-project field (CR-C3). I did not read its struct.
- Whether any test pins the intake being skipped on a project with no repository (CR-C2).
- Whether `mobile_service.tf` renders `FUGARO_IMPLICIT_ADMINS`, which `mobileServiceConfig` reads at line 141.
- Whether the owner plan's T12 end-to-end test drives a profile-job ask with an empty table.
- Whether `fugaro secrets set` always goes through the intake or only for roster persons.
- Inventory line numbers for rows I did not spot-check at `8b83d2ae9`.

## Three findings to read first

1. CR-C1 (calibration; the gaps in the owner plan's file lists).
2. CR-C3 (latent; would break the owner plan's phase 2).
3. CR-C2 (every new project; unnamed in the `update` output).

## git log needed

- `.claude/rules/credentials-service.md`
- `SECURITY.md`
- `docs/credentials-identity-repo/implementation-plan.md`
- `docs/credentials-identity-repo/reconciliation.md`
- `docs/coupling-rigidity-audit/inventory.md`
- `deploy/terraform/gcp/modules/installation/variables.tf`
- `deploy/terraform/gcp/modules/installation/mobile_service.tf`
- `internal/cli/credentials_mobile.go`

## Inputs the inventory missed

- The intake's deploy gate: `deployCredentialsService` returns before `infra.SetIntake` (`internal/cli/init_stages.go:1948-1950, 2009`), and `carriedIntake` needs the CS image (`init_stages.go:1595-1611`).
- The intake URL derived from `credentials_service.url` (`internal/cli/secrets_intake.go:662`).
- The profile-job account derived from the rows' domain (`internal/credsvc/auth.go:754`; `internal/credsvc/identity_ticket.go:641, 695-770`).
- The launch scope's repository-table refusal and its roster-blaming message on the launcher (`internal/credsvc/identity_scope.go:165-167`; `internal/cli/launch_identity.go:716-717`).
- The mobile service's actual consumption: 3 of the 7 names, plus `FUGARO_IMPLICIT_ADMINS` and the mobile deployment node (`internal/cli/credentials_mobile.go:96-149`). Row 33 lists only the seven.
- The repository build class derived from `FUGARO_JOB_ACCOUNTS` (`internal/cli/credentials_serve.go:1971`).
- `var.coordinator.repos` non-empty validation (`deploy/terraform/gcp/modules/installation/variables.tf:581-582`).

PRIVATE: none

---

Not checked: tests for CR-C2 and CR-C3, the `AuthConfig` fields, and the coordinator guard; all are listed under UNVERIFIED. Risk to know: CR-C3 would make the owner plan's phase 2 refuse profile-job runs on a project with no repository row, unless T8 or T12 catches it.

## git log checked

Last commit touching each path the pass marked, at the base commit:

- .claude/rules/credentials-service.md: 72801529a 2026-12-01 credsvc: no ticket and no registration where Batch is off (BR22) (#4571)
- deploy/terraform/gcp/modules/installation/mobile_service.tf: c9a18190e 2026-11-20 terraform: a public mobile service beside credsvc with its own signer account (D2782, F31
- deploy/terraform/gcp/modules/installation/variables.tf: 7a88367f6 2026-12-04 job-model J5c: no per-repository job is planned (#4792)
- docs/coupling-rigidity-audit/inventory.md: 8b83d2ae9 2026-12-05 coupling-rigidity-audit P0: the first-pass inventory (#4890)
- docs/credentials-identity-repo/implementation-plan.md: f47ea63e8 2026-12-05 docs(credentials-identity-repo): spec, reconciliation and implementation plan (#4883)
- docs/credentials-identity-repo/reconciliation.md: f47ea63e8 2026-12-05 docs(credentials-identity-repo): spec, reconciliation and implementation plan (#4883)
- internal/cli/credentials_mobile.go: cf262c1a3 2026-12-05 mobile identity: wire the signer, verifier, credsvc and app together (#4858)
- SECURITY.md: 7c371ba57 2026-12-04 always-shared AS5b: the security text says every repository is shared (#4783)
