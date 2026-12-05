# Coupling and rigidity audit: the first-pass report

Base commit `8b83d2ae9`. Produced by the `coupling-auditor` agent (Read, Grep and Glob only) in two
passes: class C (#4891) and class S (#4892), merged here. Each pass's worktree was unchanged across the
agent's run; the executor ran the `git log` checks below and screened for R4 and R7. The inputs the
passes added are folded into [inventory.md](inventory.md).

Findings are ranked by R3 ([implementation-plan.md](implementation-plan.md), Formats). CR10 and CR11 were
first held back for private reporting and stay last, outside the ranking; the owner ruled on 2026-12-05
that neither needs it. Among operator findings, frequency decides first: a roster change (CR4, CR5) is more common than a profile removal (CR7).

## Findings

### CR1: the repository table: the credentials service, its key bundle, the intake and launches cannot exist until a repository with a workflow does

- **class:** C. The concepts are **credentials** (the credentials service, its key bundle and its callers) and **repositories** (the local config's repositories with a workflow, which are themselves **jobs**). Cites **RC77** (`docs/repo-coupling-audit/report.md:263`, "Owned: M2"), which is still live.
- **evidence: the guards.** The list may still be incomplete.
  1. **`infra.CredentialsJobAccounts`** (`internal/infra/tfvars.go:997`) builds the table from `lc.Repos` entries that have a workflow. At 1020-1021 it refuses an empty one: "the installation has no repository job to bind the credentials service to (the local config names no repository with a workflow) …". `credentialsInstallation` (918) calls it, and so do **`infra.CredentialsInstallationFacts`** (907-910), `infra.Credentials` (793, 797) and `RefreshCredentialsServiceJobAccounts` (1125, 1163).
  2. **The installation module's `credentials_service` validation** (`deploy/terraform/gcp/modules/installation/variables.tf:718-735`) requires `length(var.credentials_service.job_accounts) > 0` (722). Small drift: the error text says "with all three set", but the condition at 723-725 admits an empty workflow.
  3. **`credentials.tf:733-734`** renders `FUGARO_JOB_ACCOUNTS = jsonencode(var.credentials_service.job_accounts)`. **`mobile_service.tf:233-234`** renders the same value.
  4. **`serveCredentials`** (`internal/cli/credentials_serve.go:165`) calls `credentialsServiceConfig` (636). That function requires all seven names, `FUGARO_JOB_ACCOUNTS` included (656-665, list at 446-450), and calls **`credentialsServiceJobAccounts`** (829 → 1909). That function refuses an empty table at 1920-1921 ("FUGARO_JOB_ACCOUNTS names no job … Nothing was started"). The build class is derived from the same rows (1971), so a repository's builds are admitted only where it has a workflow row.
  5. **`credsvc.NewServer`** (`internal/credsvc/server.go:1083`; guard at 1173-1197): "credsvc: the service has no repository table, so it can bind no run to a repository". Unless a resolver is handed in.
  6. **`credsvc.NewAuthenticator`** (`internal/credsvc/auth.go:748`; case at 762-770): "no job service account of any class".
  7. **The deployer stage `deployCredentialsService`** (`internal/cli/init_stages.go:1943`). It prints "the credentials service is not deployed: <refusal>" and returns at 1948-1950, so neither the service nor the intake block is written (CR2).
  8. **`bundleNextStep`** (`internal/cli/creds.go:441-446`, wired at 428). With no repository job it ends the missing-container refusal with "merge fugaro.yaml, run `fugaro setup`, then set the key". This is the ordering signal: the bundle container is `count = local.credentials_service_on` (`credentials.tf:208-209`).
  9. **`internal/cli/doctor_brokering.go`**: `doctorCredentialsServiceDeployed` (205). The info line at 209 says the service "needs the installation's Firebase backend and at least one repository job". At 217 it reads `infra.CredentialsJobAccounts`.
  10. **The mobile service requires the variable without using it.** `mobileServiceConfig` (`internal/cli/credentials_mobile.go:94`) loops over every name in `credentialsServiceEnvNames` (96-100). The file never reads `envJobAccounts`; grep finds only `env[envRTDBURL]`, `env[envFirebaseFP]` and `env[envProject]`. Three other required names go unused too (`FUGARO_GCP_PROJECT`, `FUGARO_REGION`, `FUGARO_CREDENTIALS_SERVICE_URL`). On top of that, `mobile_service_on` exists only with the credentials service block (`mobile_service.tf:86`).
  11. Guards beyond the brief's list:
      - The launch scope, `identity_scope.go:165-167`: "this installation has no repository %q". The launcher turns this into `launch_identity.go:717`, which blames the roster: "the roster the service verifies against names the repositories each caller may launch".
      - Shared profile jobs: `internal/infra/projectjobs.go:409-411` refuses the whole installation spec when the facts fail and no CS URL is recorded.
      - The profile-job account's derivation (CR9).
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
- **confidence:** high on the code.
- **class S side:** CR3. The table is rendered at `update` and read once at start, and with the job model switch off the refresh unions without ever removing (`tfvars.go:1167-1179`).

### CR2: the secrets intake is deployed only beside the credentials service, so it inherits the repository table and the Firebase backend

- **class:** C. The concepts are the **secrets intake** (a credentials entry point that holds no bundle and no database) on one side, and **repositories** (through CR1) plus the credentials service's block on the other.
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

### CR3: the repository table is rendered into `FUGARO_JOB_ACCOUNTS` at deploy time and read once at start, so every enrolment needs an installation apply and a new revision
- **Class:** S. The class C side is CR1.
- **Evidence:**
  - *Read once at start:*
    - `credentialsServiceConfig` (`internal/cli/credentials_serve.go:829`) calls `credentialsServiceJobAccounts` (`:1909`), which builds `Config.Repos` (`:1071`), the launch scope's `repos` (`:972` into `credentialsIdentityScope`, `:1769`) and `AuthConfig.JobAccounts` (`:894`).
    - Nothing re-reads it. The package's own comment says "this command still reads no policy … keeps the service's start-up independent of the installation's state (D143)" (`:610-616`).
  - *Rendered:*
    - `deploy/terraform/gcp/modules/installation/credentials.tf:732-735` (`jsonencode(var.credentials_service.job_accounts)`).
    - The mobile service gets the same value (`mobile_service.tf:233-234`), so it also takes a revision on each table change.
  - *Producer:*
    - `infra.CredentialsJobAccounts` (`internal/infra/tfvars.go:997`) over `lc.Repos`.
    - `RefreshCredentialsServiceJobAccounts` (`:1125`) through `writeCarriedCredentials` (`internal/cli/init_stages.go:1493`).
    - `ensureCredentialsService` (`:1424`), called from the Installation stage (`:2491`, `:2701`).
    - Enrolment runs that stage too (`project_enroll_converge.go:1376-1378`).
  - *Static gate:* the table refresh is skipped in an agent session and on a dev build (`init_stages.go:1425-1432`; `newCredentialsStage` `:2827-2833`).
  - *A consumer that refuses a repository not yet in the table (the shared-class route; the per-repository run route's refusal was not read):* `pairShared` answers "the run identity's repository is not one this installation's jobs serve" (`internal/credsvc/review.go:602-604`).
  - *Tests:* `TestRefreshCredentialsServiceJobAccountsUnionsTheInstallationsJobs` (`internal/infra/credentialsvars_test.go:519`) pins that the refresh is the only path that puts a new repository's row into the table. Its comment says "No other command can put the row there" (`:505-506`). That pins intent: the design is to deploy the table.
  - *Documents:* `.claude/rules/credentials-service.md:16` says the service "is deployed for every installation". `SECURITY.md:142` describes the switch. Neither justifies a table fixed at deploy time.
  - *Repo-coupling audit:* the producer is RC77 (`docs/repo-coupling-audit/report.md:263`, "Owned: M2").
- **Rests on:** code, and documents for the owner. Read at `8b83d2ae9`.
- **Who hits it:**
  - Every repository or workflow enrolment, through `fugaro update` or the enrolment command. Each one applies the installation root and makes a new revision of the credentials service and of the mobile service.
  - Until that apply lands, a shared-class call for the new repository is refused at the service, and that refusal does not name the missing apply (`review.go:604`).
- **Verdict:** real defect.
  - D143's reason (start-up must not depend on database state) is about **starting**. It does not require the repository list to be frozen for the process's lifetime.
  - The same process already reads the published policy live on every call (`review.go:609`; `credsvc.RTDBPolicy`, `credentials_serve.go:990`).
- **Seam:**
  - Where it can live: the published policy node (`config/policy/shared`, `config/policy/repos/<slug>`), already read per call through `credsvc.RTDBPolicy`. Its writers are the owner's `fugaro project policy publish` and update's policy stage.
  - The existing plan: `docs/credentials-identity-repo` signs the repository into the run identity and checks `AdmitRepo` per call (T3-T7), then drops `Config.Repos` (T8 at `implementation-plan.md:89-91`).
  - What stays static: each job account's Cloud Run invoker grant (IAM, Terraform).
  - Risks:
    - runs in flight across the switch: the plan waits one identity lifetime, 169 h 5 min (`implementation-plan.md:5`, T9 `:96`);
    - skew between the CLI and the service;
    - trust moves to whoever can write the policy node. Database admins write past the rules (`SECURITY.md:174`, `:198`).
- **Owner:** `docs/credentials-identity-repo` (plan only, no task approved, `implementation-plan.md:3`); RC77 (M2).
  - T9 still renders `CredentialsJobAccounts` as a possibly empty table (`implementation-plan.md:96`).
  - So the job-account half of the static env survives that plan for installations whose switch is off.
- **Confidence:** high on the code.

### CR4: the launcher, person and roster-service-account classes are copied into the service's environment at update time, so a grant waits for `fugaro update`
- **Class:** S.
- **Evidence:**
  - `deriveAccess` (`internal/cli/update_access.go:890-921`) reads `config/admin/access` only during update.
  - The module renders `var.launcher_accounts` (`deploy/terraform/gcp/modules/installation/credentials.tf:887-893`) and the intake's copy.
  - The process reads it once (`credentialsServiceLaunchers`, `internal/cli/credentials_serve.go:1561`; `credsvc.NewLaunchers`, `launchers.go:100`).
  - `fugaro user grant` prints "run fugaro update … for the change to reach them" (`internal/cli/user_grant.go:765-769`).
  - `internal/infra/launchers.go:1-9` says the class and the IAM invoker grant must name the same people.
- **Rests on:** both. Read at `8b83d2ae9`.
- **Who hits it:** every team member added with `fugaro user grant` (operators). The message names the cause and the fix.
- **Verdict:** deliberate boundary.
- **Why it stays:**
  - `SECURITY.md:198` sets the rule: Cloud Run grants the invoker per service, and the in-process class read from `FUGARO_LAUNCHER_ACCOUNTS` and `FUGARO_PERSON_ACCOUNTS` "is the only fence between a member and the service's other routes".
  - The reason still holds: the IAM invoker grant is Terraform. A class read live would admit people IAM does not, or the reverse.
  - The price of moving it: the admission list would move from Terraform-applying operators to anyone who can write `config/admin/access`, which includes database admins who write past the rules (`SECURITY.md:174`, `:198`).
- **Owner:** none.
- **Confidence:** medium. Settled by an owner ruling on whether this class should be read live.

### CR5: the launcher class is rendered from the roster into both the credentials service and the intake

- **class:** C (candidate). The concepts are **people/access** (the roster) and **credentials** (who may ask the services).
- **evidence:**
  - `credentialsServiceLaunchers` (`internal/cli/credentials_serve.go:1561`) is read at 701 (CS) and at `internal/cli/intake_serve.go:207`.
  - The module writes the IAM invoker set and the process class from one expression: `intake.tf:80, 101, 106` and inventory rows 14, 15, 35.
  - The empty-class rule is at `credentials_serve.go:697-704`.
- **rests on:** both, read at `8b83d2ae9`.
- **who hits it:** operators, on each roster change. A change waits for `update`; that is the class S side (CR4).
- **verdict:** deliberate boundary.
- **why it stays:** `SECURITY.md:254` defines the people classes as admission lists, where an empty list "is a statement rather than a missing gate". The code keeps the IAM grant and the process class as one list, so they "can never drift" (`intake.tf:96-100`). Making it dynamic would move admission from an owner-applied IAM-paired list to a database node that more principals can write. That widens who decides who reaches every model credential.
- **owner:** none needed. The workspace-roster half (`intake_people`) belongs to the workspace pass.
- **confidence:** high for the C verdict.

### CR6: the implicit admins in the service's launch scope come from the updating machine's own `terraform.budget_admins`, replaced on each update
- **Class:** S.
- **Evidence:**
  - `credentialsServiceIdentity` (`internal/infra/tfvars.go:859-863`) builds the list from `lc.Terraform.BudgetAdmins`.
  - `RefreshCredentialsServiceIdentity` (`:1434`) replaces it. It does not union (`:1411-1419`).
  - `deriveAccess` updates `Operators` and `Admins` from the access node and leaves `BudgetAdmins` alone (`internal/cli/update_access.go:918-921`; no `BudgetAdmins` match in that file).
  - The value is rendered as `FUGARO_IMPLICIT_ADMINS` (`credentials.tf:999`) and read once into `credentialsIdentityScope` (`credentials_serve.go:795`, `:972`).
- **Rests on:** code. Read at `8b83d2ae9`.
- **Who hits it:** operators on installations updated from more than one machine. The service's implicit-admin set follows whichever machine applied last. Nothing tells them.
- **Verdict:** unclear. No seed covers a per-machine source for this list. The code's stated goal is to match the CLI's own launch gate on that same machine (`tfvars.go:865-874`). Whether matching across machines is required is a rule nobody has written.
- **Seam:** the access node `config/admin/access`, which `deriveAccess` already reads at update time. Owner-written.
  - Risk: it changes who the issuer admits.
- **Owner:** none.
- **Confidence:** medium. Settled by whether `terraform.budget_admins` is meant to be per machine.

### CR7: the shared job table only grows; the refresh unions and never removes (F9, classified against D3472)
- **Class:** S.
- **Evidence:**
  - *The union:*
    - shared table: `RefreshCredentialsServiceJobAccounts` (`internal/infra/tfvars.go:1264-1314`), with `unionSharedRepos` (`:1678`) for rows that fall back to the machine's repositories (`:1300-1307`);
    - job table: the same union (`:1167-1180`).
  - *Removal paths:* there are two, and both need the job model switch.
    - the declared-jobs filter (`tfvars.go:1315-1327`, gated by `ProjectJobModelSwitchOn` at `:1148`);
    - `ForgetRetiredRepoJobAccounts` (`:1354`). It touches only `job_accounts` rows that name a workflow, and its caller returns early when the switch is off (`internal/cli/init_retire.go:903`).
  - A grep over non-test Go under `internal/` finds no other writer of `shared_job_accounts` (only `tfvars.go:1251-1326`).
  - *Tests:* `TestSharedTableUnionsDeployedRows` (`internal/infra/credentials_tables_test.go:34`). At `:112-138` it pins that "a row for a profile the config no longer names at all is kept WHOLE".
    - That is intent for D3472's first half. It is also drift: the comment's promise that "a repository leaves the table only through the command that removes it from the project" (`:113-115`) has no such command behind it when the switch is off.
  - *Documents:* D3472 (`docs/update-overhaul/reconciliation.md:207`): "the shared table is unioned with the rows already deployed and sorted … so no machine's shorter list removes a row; a repository leaves it only through the command that removes it from the project (NU4)".
- **Rests on:** both. Read at `8b83d2ae9`.
- **D3472 classification:**
  - **The first half holds:** two machines with different `lc.Repos` or `lc.Profiles` cannot remove each other's rows, and sorting stops revision churn (`TestCredentialsTablesSorted`, `credentials_tables_test.go:211`).
  - **The second half has lapsed:** with the switch off, no command removes a shared row. A deleted profile's row stays in the table for the installation's lifetime.
  - The table also keeps a static copy of each profile's `allow_repos`, which the service already reads live from the published policy (`internal/credsvc/review.go:609-628`, `p.Admits`).
- **Who hits it:** owners who remove a profile, provider or account, or narrow a machine-fallback profile, on an installation whose job model switch is off. Nothing tells them: no message, and the row stays.
- **Verdict:** real defect for the removal half; deliberate for the "no machine removes another's row" half, as D3472 decides.
- **Seam:**
  - Where it can live: the published policy node (`config/policy/shared`) already holds profiles and `allow_repos` and is read live, and the declared-jobs record (`DeclaredProjectJobs`) already says which jobs exist.
  - Who writes them: the owner through policy publish, and update's installation apply.
  - What stays static: the invoker IAM grant on each shared job account.
  - Risk: a run in flight on a job whose row is removed. That is the hazard `rootRetireHolds` guards for the job table (`init_retire.go:880-887`).
- **Owner:** update-overhaul NU4 (D3472) is landed and has no removal task. `docs/credentials-identity-repo` does not mention this table (a grep of the directory finds no `shared_job_accounts`). Effectively none.
- **Confidence:** high that no removal path exists with the switch off.

### CR8: the managed-deployer identity: one switch gates seven roles, and operators gate impersonation

- **class:** C (candidate). The concepts are **managed projects** and **access** (operators).
- **evidence:**
  - `deploy/terraform/gcp/modules/installation/deployer.tf:1-68` (rationale) and `:70` (account).
  - `var.managed_deployer_scoped` gates the seven `fmgd-`-fenced roles.
  - `fugaro_deployer_token_creator` is `for_each = toset(var.operators)` (501-514).
  - `SECURITY.md:192, 467` refer to the managed deployer.
- **rests on:** both, read at `8b83d2ae9`.
- **who hits it:** operators only.
- **verdict:** unclear. The seed `SECURITY.md` says its fence "has not been measured", and D75 and `deployer.tf` are not seeds; the class C label is doubtful (access and managed projects are not concepts of the orthogonality rule).
- **reason given:** D75 (`deployer.tf:1-4`, `docs/managed-projects`), the managed-deployer fence spec and `SECURITY.md`. The one switch gates one identity's own roles, so there is no second concept. Impersonation scoped to operators is the fence itself. Moving it to runtime data would let a database writer grant `serviceAccountTokenCreator` on an account with project-wide create.
- **owner:** none.
- **confidence:** medium.

### CR9: the profile job's account is derived from the job-account rows' email domain, not from the installation's GCP project

- **class:** C. The concepts are **jobs** (the profile job's admission) and **repositories** (the rows of `FUGARO_JOB_ACCOUNTS`).
- **evidence:**
  - `NewAuthenticator` computes `profileJobProject := accountProject(configuredJobAccountEmails(cfg))` (`internal/credsvc/auth.go:754`) and builds the profile-job account from it (1162-1165).
  - `configuredJobAccountEmails` (`identity_ticket.go:757-770`) and `accountDomain` (705-718) return "" when there are no rows.
  - The ticket route admits a profile job only when its domain equals `installationAccountDomain()` (`identity_ticket.go:641-646`, function at 695-697). With no rows, it is "".
  - The comment at 685-689 justifies not using `AuthConfig.Project` because that is the Fugaro project. But the process already holds `FUGARO_GCP_PROJECT` (`credentials_serve.go:721, 829`).
  - Tests: not checked.
- **rests on:** code, read at `8b83d2ae9`.
- **who hits it:** nobody today, because CR1's guards keep the table non-empty. `configuredJobAccountEmails` folds the job, shared, review and repository-build rows, so the account is empty only when every class is; whether that can happen once T8/T9 let the service start with an empty table is not settled.
- **verdict:** unclear. The reason given ("no project to hold an ask's account to") lapsed once `FUGARO_GCP_PROJECT` became a required input. This tightens admission rather than widening it, so it is not a trust weakening.
- **seam:** `FUGARO_GCP_PROJECT`, written by Terraform `var.project`, which never changes (inventory row 2). It is already required and already read. Main risk: mixing the Fugaro project and the GCP project, which the existing comment warns about.
- **owner:** `docs/credentials-identity-repo` T8 removes the `NewAuthenticator` check (`implementation-plan.md:90`). No task's acceptance names `accountDomain` or `profileJobAccountAdmitted`.
- **confidence:** low. A hermetic test with an empty table and a profile-job ask would settle it; the plan's T12 is the natural place.

### CR10: a revoked launcher keeps the slip route and the intake until the next `fugaro update`

- **class:** S. The launcher class is derived from the access node at deploy time and read once.
- **evidence:** `fugaro user revoke` and `offboard` write `config/admin/access` at once. `FUGARO_LAUNCHER_ACCOUNTS` (the credentials service's and the intake's launcher class), `FUGARO_ROSTER_SERVICE_ACCOUNTS` and the invoker grants are re-derived only by `fugaro update` (`internal/cli/update_access.go`, `initEngine.deriveAccess`; `deploy/terraform/gcp/modules/installation/credentials.tf:880`, "refused from the next update on"). The ticket route's launch scope reads the access node live (`credsvc.RTDBAccess`, `internal/cli/credentials_serve.go:1779`). The workspace service re-reads its roster every 60 seconds (`SECURITY.md`, "A workspace's own slip").
- **verdict:** known and accepted (owner, 2026-12-05): a revoke takes effect at the next `fugaro update`. `SECURITY.md` now says so.
- **owner:** none.

### CR11: review-job rows outlive their profile while the job model switch is off

- **class:** S. The review table is a union of the deployed rows and the derived ones.
- **evidence:** `RefreshCredentialsServiceJobAccounts` (`internal/infra/tfvars.go:1181-1233`) drops a review row only when the job record is declared (the job model switch on). With it off, a row whose profile or provider the config no longer names stays. `pairReview` (`internal/credsvc/review.go:504`) re-checks the row's account against the published policy on every call (`admittedAccounts`, `reviewAccountName`), so a removed or withdrawn account admits nothing.
- **verdict:** cleanup, not a fence gap (owner, 2026-12-05). A stale row can only serve an account that is still admitted to the repository.
- **owner:** none by name; the job model switch removes the rows.

## Findings table

| id | class | verdict | one line | owner |
| --- | --- | --- | --- | --- |
| CR1 | C | real defect | the repository table: the credentials service, bundle, intake and launches wait on a repository with a workflow | `docs/credentials-identity-repo` T8–T10; RC77 (M2); plan omits `creds.go`, launch message, mobile |
| CR2 | C | real defect | the secrets intake is deployed only beside the credentials service | none by name (T9 helps indirectly) |
| CR3 | S | real defect | repository table fixed at deploy, read once; each enrolment means an apply and new revisions (class C side: CR1) | `docs/credentials-identity-repo`; RC77 (M2) |
| CR4 | S | deliberate boundary | launcher and person classes copied into env; a grant waits for update | none (`SECURITY.md:192`, `:198`) |
| CR5 | C | deliberate boundary | the launcher class rendered from the roster into CS and intake | `SECURITY.md` |
| CR6 | S | unclear | implicit admins follow the last updating machine's `budget_admins` | none |
| CR7 | S | real defect (the removal half of D3472 lapsed) | the shared table only grows; no removal with the switch off (F9) | NU4/D3472 landed; no removal plan |
| CR8 | C | unclear | managed-deployer identity: one switch, operator-scoped impersonation | D75, `SECURITY.md` |
| CR9 | C | unclear | the profile job's account is derived from the job-account rows' domain | `docs/credentials-identity-repo` T8 (not named) |
| CR10 | S | known, accepted | a revoked launcher keeps the slip route and the intake until the next `fugaro update` | none |
| CR11 | S | cleanup | review-job rows outlive their profile while the job model switch is off | none (the job model switch) |

## Areas not covered

- The workspace credentials service and workspace mode (`deploy/terraform/gcp/roots/workspace/main.tf`; the workspace path in `credentialsServiceConfig`). It is the existing decoupled seam (F11; its empty-table start is cited as the seam for CR1) and waits for the second pass.
- The coordinator job and front door (candidate: `variables.tf:581-582` requires at least one repository when `deploy_job`; see RC66, RC71).
- The orchestrator, history, licence, voice, reports and catalog-check jobs.
- The Batch compute root (`internal/infra/compute.go:333`, "at least one run account": RC107).
- Per-repository roots, the Firebase root, and the runner inside project and profile jobs.
- The mobile service's database nodes and the mobile app.
- The launcher's budget, ledger and runs-bucket reads on the launch path.

## UNVERIFIED

- Whether `credsvc.AuthConfig` has, or could take, a GCP-project field (CR9). Its struct was not read.
- Whether any test pins the intake being skipped on a project with no repository (CR2).
- Whether `mobile_service.tf` renders `FUGARO_IMPLICIT_ADMINS`, which `mobileServiceConfig` reads at line 141.
- Whether the owner plan's T12 end-to-end test drives a profile-job ask with an empty table.
- Whether `fugaro secrets set` always goes through the intake or only for roster persons.
- Whether a repository enrolled from an agent session prints "fugaro run --repo … is ready" (`project_enroll_converge.go:1404`) while the table refresh was skipped (`init_stages.go:1425`). Not traced.
- Whether `credsvc.BundleLoader`'s cache expires. `SECURITY.md:146` says "a short cache". Not read.
- Whether the shared table's rows still matter once the job model switch is on in every live installation. Not checked.
- Inventory line numbers for rows not spot-checked at `8b83d2ae9`.

## git log checked

Last commit touching each path a pass marked, at the base commit:

- .claude/rules/credentials-service.md: 72801529a 2026-12-01 credsvc: no ticket and no registration where Batch is off (BR22) (#4571)
- deploy/terraform/gcp/modules/installation/credentials.tf: 72801529a 2026-12-01 credsvc: no ticket and no registration where Batch is off (BR22) (#4571)
- deploy/terraform/gcp/modules/installation/mobile_service.tf: c9a18190e 2026-11-20 terraform: a public mobile service beside credsvc with its own signer account (D2782, F31) (#3245)
- deploy/terraform/gcp/modules/installation/variables.tf: 7a88367f6 2026-12-04 job-model J5c: no per-repository job is planned (#4792)
- docs/coupling-rigidity-audit/inventory.md: 8b83d2ae9 2026-12-05 coupling-rigidity-audit P0: the first-pass inventory (#4890)
- docs/credentials-identity-repo/implementation-plan.md: f47ea63e8 2026-12-05 docs(credentials-identity-repo): spec, reconciliation and implementation plan (#4883)
- docs/credentials-identity-repo/reconciliation.md: f47ea63e8 2026-12-05 docs(credentials-identity-repo): spec, reconciliation and implementation plan (#4883)
- docs/repo-coupling-audit/report.md: ebc8d3563 2026-11-26 checks: record the owner's passes of 890 and 900 (0.29.5) (#4166)
- docs/update-overhaul/reconciliation.md: 2a5092822 2026-12-04 update: rebuild catalog images left on an earlier release's base (#4771)
- internal/cli/credentials_mobile.go: cf262c1a3 2026-12-05 mobile identity: wire the signer, verifier, credsvc and app together (#4858)
- internal/infra/credentials_tables_test.go: 913d1fdf6 2026-12-01 update-overhaul NU4: the credentials service's shared table only grows between machines (D3472) (#4581)
- internal/infra/credentialsvars_test.go: feff13ded 2026-12-04 job-model JX7: the infra plans no job per account (#4791)
- internal/infra/tfvars.go: 458269f89 2026-12-05 provider-routes-onboarding T1: the bundle refusal says its next step, providerKeyFacts names a working command (#4842)
- SECURITY.md: 7c371ba57 2026-12-04 always-shared AS5b: the security text says every repository is shared (#4783)

## Three findings to read first

1. CR1: the repository table, class C (the calibration case; the gaps in the owner plan's file lists).
2. CR2: the secrets intake (every new project; unnamed in the `update` output).
3. CR3: the repository table, class S (every enrolment applies the installation and makes new revisions).

Calibration: passed
