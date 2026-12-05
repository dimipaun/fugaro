# Coupling and rigidity audit: the class S pass

Base commit `8b83d2ae9`. Produced by `claude -p --agent coupling-auditor` (Read, Grep and Glob only) in a clean worktree; the worktree's `git status --porcelain --ignored` was unchanged across the run. The executor ran the `git log` checks below and screened for R4 and R7 before committing. Temporary: RP merges this into `report.md` and deletes it.


Base commit: `8b83d2ae9`, read in this worktree. `docs/coupling-rigidity-audit/inventory.md` was written at `b2487d16e`. I checked every inventory line I cite again at `8b83d2ae9`, and those lines have not moved.

Calibration (class S side): **present.** The repository table still exists at `8b83d2ae9`. Its class S side is CR-S1 below. The class C side is the calibration finding: see CR-C (the repository table).

## Inventory rows (the inputs this pass traced; numbers are inventory.md's)

| # | Process or service | Input | Producer | Producer runs | Data changes | Consumers |
|---|---|---|---|---|---|---|
| 7 | Credentials service (CS) | env `FUGARO_JOB_ACCOUNTS` | `infra.CredentialsJobAccounts` (`internal/infra/tfvars.go:997`). First write: `deployCredentialsService` (`internal/cli/init_stages.go:1943`). Later writes: `writeCarriedCredentials` (`:1493`) through `RefreshCredentialsServiceJobAccounts` (`tfvars.go:1125`, a union). Removal: `ForgetRetiredRepoJobAccounts` (`tfvars.go:1354`), only when the switch is on (`internal/cli/init_retire.go:903`) | U (every `fugaro setup` and `fugaro update`) and enrolment. Skipped in an agent session and on a dev build (`init_stages.go:1425-1432`, `:2827-2833`) | each repository or workflow enrolment | `credentialsServiceConfig` reads it once at start (`internal/cli/credentials_serve.go:829`) into `Config.Repos` (`:1071`), the launch scope (`:972`) and `AuthConfig.JobAccounts` (`:894`) |
| 9 | CS | env `FUGARO_REVIEW_JOB_ACCOUNTS` | `RefreshCredentialsServiceJobAccounts`, review half (`tfvars.go:1186-1233`), a union | U | each profile, provider or account change | `credentialsServiceReviewJobAccounts` |
| 10 | CS | env `FUGARO_SHARED_JOB_ACCOUNTS` | the same function, shared half (`tfvars.go:1234-1327`), a union with `unionSharedRepos` (`:1678`) | U | each profile or `allow_repos` change | `pairShared` (`internal/credsvc/review.go:593`) |
| 13, 14, 19 | CS, intake | env `FUGARO_PERSON_ACCOUNTS`, `FUGARO_LAUNCHER_ACCOUNTS`, `FUGARO_ROSTER_SERVICE_ACCOUNTS` | `deriveAccess` (`internal/cli/update_access.go:890`) reads `config/admin/access` at update time into `spec.Launchers` and `spec.Operators` (`:918-921`) | U | each `fugaro user grant`, `revoke` or `offboard` (live writes to the node) | `credentialsServiceLaunchers` (`credentials_serve.go:1561`), `credsvc.NewLaunchers` (`internal/credsvc/launchers.go:100`) |
| 20 | CS | env `FUGARO_IMPLICIT_ADMINS` | `credentialsServiceIdentity` (`tfvars.go:859-863`) from **this machine's** `terraform.budget_admins`. It is replaced, not unioned (`tfvars.go:1411-1419`) | U | each budget-admin edit, on each machine | `credentialsIdentityScope` (`credentials_serve.go:1769`) |
| 24 | CS | database `config/policy/shared` | `fugaro project policy publish`, the policy stage | per owner action | each policy edit | `pairShared` reads it **live** on every call (`review.go:609-613`) |
| 33 | Mobile service | env `FUGARO_JOB_ACCOUNTS` (`deploy/terraform/gcp/modules/installation/mobile_service.tf:233`) | same as row 7 | U | as row 7 | `mobileServiceConfig` requires the name (`internal/cli/credentials_mobile.go:96`) |
| new | CS deployer | the job model switch, `infra.ProjectJobModelSwitchOn(lc)` | the local config | U | once per installation | decides the table's row shape (`tfvars.go:998-1010`) and the refresh rule, union or declared filter (`tfvars.go:1148-1152`, `:1218`, `:1315`) |
| new | CS deployer | the declared project jobs in the previous tfvars (`DeclaredProjectJobs`) | the last apply | U | U | the only path that removes review and shared rows (`tfvars.go:1218-1233`, `:1315-1327`) |
| new | CS | the enrolment command's stage list `reposEnrolmentStageList` (`internal/cli/project_enroll_converge.go:1376`): Policy, Installation, Repository | `fugaro` repository enrolment | per enrolment | per enrolment | the Installation stage calls `ensureCredentialsService` (`init_stages.go:2491`). That refreshes row 7 and applies it, so each enrolment makes a new CS revision |

## Findings, in rank order

### CR-S1: the repository table is rendered into `FUGARO_JOB_ACCOUNTS` at deploy time and read once at start, so every enrolment needs an installation apply and a new revision
- **Class:** S. See CR-C (the repository table) for the class C side.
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
  - *Consumer that refuses a repository not yet in the table:* `pairShared` answers "the run identity's repository is not one this installation's jobs serve" (`internal/credsvc/review.go:602-604`).
  - *Tests:* `TestRefreshCredentialsServiceJobAccountsUnionsTheInstallationsJobs` (`internal/infra/credentialsvars_test.go:519`) pins that the refresh is the only path that puts a new repository's row into the table. Its comment says "No other command can put the row there" (`:505-506`). That pins intent: the design is to deploy the table.
  - *Documents:* `.claude/rules/credentials-service.md:16` says the service "is deployed for every installation". `SECURITY.md:142` describes the switch. Neither justifies a table fixed at deploy time.
  - *Repo-coupling audit:* the producer is RC77 (`docs/repo-coupling-audit/report.md:263`, "Owned: M2").
- **Rests on:** code, and documents for the owner. Read at `8b83d2ae9`.
- **Who hits it:**
  - Every repository or workflow enrolment, through `fugaro update` or the enrolment command. Each one applies the installation root and makes a new revision of the credentials service and of the mobile service.
  - Until that apply lands, a run of the new repository is refused at the service, and the refusal does not name the missing apply (`review.go:604`).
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
- **Confidence:** high on the code. To settle it, confirm the run-route refusal text for a per-repository job account missing from the table (see UNVERIFIED).

### CR-S2: the review and shared job tables only grow; the refresh unions and never removes (F9, classified against D3472)
- **Class:** S.
- **Evidence:**
  - *The union:*
    - review table: `RefreshCredentialsServiceJobAccounts` (`internal/infra/tfvars.go:1200-1212`);
    - shared table: `:1264-1314`, with `unionSharedRepos` (`:1678`) for rows that fall back to the machine's repositories (`:1300-1307`);
    - job table: the same union (`:1167-1180`).
  - *Removal paths:* there are two, and both need the job model switch.
    - the declared-jobs filter (`tfvars.go:1218-1233`, `:1315-1327`, gated by `ProjectJobModelSwitchOn` at `:1148`);
    - `ForgetRetiredRepoJobAccounts` (`:1354`). It touches only `job_accounts` rows that name a workflow, and its caller returns early when the switch is off (`internal/cli/init_retire.go:903`).
  - A grep over non-test Go under `internal/` finds no other writer of `shared_job_accounts` (only `tfvars.go:1251-1326`).
  - *Tests:* `TestSharedTableUnionsDeployedRows` (`internal/infra/credentials_tables_test.go:34`). At `:112-138` it pins that "a row for a profile the config no longer names at all is kept WHOLE".
    - That is intent for D3472's first half. It is also drift: the comment's promise that "a repository leaves the table only through the command that removes it from the project" (`:113-115`) has no such command behind it when the switch is off.
  - *Documents:* D3472 (`docs/update-overhaul/reconciliation.md:207`): "the shared table is unioned with the rows already deployed and sorted … so no machine's shorter list removes a row; a repository leaves it only through the command that removes it from the project (NU4)".
- **Rests on:** both. Read at `8b83d2ae9`.
- **D3472 classification:**
  - **The first half holds:** two machines with different `lc.Repos` or `lc.Profiles` cannot remove each other's rows, and sorting stops revision churn (`TestCredentialsTablesSorted`, `credentials_tables_test.go:211`).
  - **The second half has lapsed:** with the switch off, no command removes a review or shared row. A deleted profile's row, and the job account it names, stay in the service's admission tables for the installation's lifetime.
  - The table also keeps a static copy of each profile's `allow_repos`, which the service already reads live from the published policy (`internal/credsvc/review.go:609-628`, `p.Admits`).
- **Who hits it:** owners who remove a profile, provider or account, or narrow a machine-fallback profile, on an installation whose job model switch is off. Nothing tells them: no message, and the row stays.
- **Verdict:** real defect for the removal half; deliberate for the "no machine removes another's row" half, as D3472 decides.
  - The trust cost is bounded for the shared class: `pairShared` re-checks the live policy on every call, and a profile the policy no longer defines is refused (`review.go:613-619`).
- **Seam:**
  - Where it can live: the published policy node (`config/policy/shared`) already holds profiles and `allow_repos` and is read live, and the declared-jobs record (`DeclaredProjectJobs`) already says which jobs exist.
  - Who writes them: the owner through policy publish, and update's installation apply.
  - What stays static: the invoker IAM grant on each shared or review job account.
  - Risk: a run in flight on a job whose row is removed. That is the hazard `rootRetireHolds` guards for the job table (`init_retire.go:880-887`).
- **Owner:** update-overhaul NU4 (D3472) is landed and has no removal task. `docs/credentials-identity-repo` does not mention these two tables (a grep of the directory finds no `shared_job_accounts` or `review_job_accounts`). Effectively none.
- **Confidence:** high that no removal path exists with the switch off. Medium on the trust cost for the review class (see UNVERIFIED).

### CR-S3: the launcher, person and roster-service-account classes are copied into the service's environment at update time, so a grant waits for `fugaro update`
- **Class:** S.
- **Evidence:**
  - `deriveAccess` (`internal/cli/update_access.go:890-921`) reads `config/admin/access` only during update.
  - The module renders `var.launcher_accounts` (`deploy/terraform/gcp/modules/installation/credentials.tf:887-893`) and the intake's copy.
  - The process reads it once (`credentialsServiceLaunchers`, `internal/cli/credentials_serve.go:1561`; `credsvc.NewLaunchers`, `launchers.go:100`).
  - `fugaro user grant` prints "run fugaro update … for the change to reach them" (`internal/cli/user_grant.go:765-769`).
  - The module's own comment says "a member the roster dropped is refused from the next update on" (`credentials.tf:880`).
  - `internal/infra/launchers.go:1-9` says the class and the IAM invoker grant must name the same people.
- **Rests on:** both. Read at `8b83d2ae9`.
- **Who hits it:** every team member added with `fugaro user grant` (operators). The message names the cause and the fix.
- **Verdict:** deliberate boundary.
- **Why it stays:**
  - `SECURITY.md:198` sets the rule: Cloud Run grants the invoker per service, and the in-process class read from `FUGARO_LAUNCHER_ACCOUNTS` and `FUGARO_PERSON_ACCOUNTS` "is the only fence between a member and the service's other routes". `SECURITY.md:192` states the intake's list "lags a role change until the next update".
  - The reason still holds: the IAM invoker grant is Terraform. A class read live would admit people IAM does not, or the reverse.
  - The price of moving it: the admission list would move from Terraform-applying operators to anyone who can write `config/admin/access`, which includes database admins who write past the rules (`SECURITY.md:174`, `:198`).
  - The workspace service already accepted that price: it re-reads its roster every 60 s (`SECURITY.md:196`).
- **Owner:** none.
- **Confidence:** medium. Settled by an owner ruling on whether the installation's service should follow the workspace's 60-second re-read.

### CR-S4: the implicit admins in the service's launch scope come from the updating machine's own `terraform.budget_admins`, replaced on each update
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

### CR-S5: reported privately
Class S; area: the credentials service and intake launcher class (FUGARO_LAUNCHER_ACCOUNTS).

### CR-S6: reported privately
Class S; area: the credentials service's review-job table.

## Table

| id | class | verdict | one line | owner |
|---|---|---|---|---|
| CR-S1 | S | real defect | repository table fixed at deploy, read once; each enrolment means an apply and new revisions (see CR-C, the repository table) | `docs/credentials-identity-repo`; RC77 (M2) |
| CR-S2 | S | real defect (the removal half of D3472 lapsed) | review and shared tables only grow; no removal with the switch off (F9) | NU4/D3472 landed; no removal plan |
| CR-S3 | S | deliberate boundary | launcher and person classes copied into env; a grant waits for update | none (`SECURITY.md:192`, `:198`) |
| CR-S4 | S | unclear | implicit admins follow the last updating machine's `budget_admins` | none |
| CR-S5 | S | reported privately | reported privately | reported privately |
| CR-S6 | S | reported privately | reported privately | reported privately |

## Areas not covered
- The workspace credentials service (`deploy/terraform/gcp/roots/workspace/main.tf`; the workspace path in `credentialsServiceConfig`). It is the existing decoupled seam (F11) and waits for the second pass.
- The services and jobs listed under inventory.md's "Not covered": coordinator, orchestrator, history, licence, voice, reports, catalog check, the runner inside project and profile jobs, per-repository roots, and the Firebase and compute roots.
- The launcher's budget, ledger and runs-bucket reads on the launch path.
- Class C. That is PC's pass.

## UNVERIFIED
- Whether a repository enrolled from an agent session prints "fugaro run --repo … is ready" (`project_enroll_converge.go:1404`) while the table refresh was skipped (`init_stages.go:1425`). I did not trace the report's stage states.
- Whether `credsvc.BundleLoader`'s cache expires. `SECURITY.md:146` says "a short cache". I did not read the code.
- Whether the shared table's rows still matter once the job model switch is on in every live installation. I did not check which installations have it on.

## The three findings to read first
1. CR-S1: the repository table, class S side.
2. CR-S2: F9 against D3472.
3. CR-S3: the launcher class, as a boundary.

## git log needed
- `docs/coupling-rigidity-audit/inventory.md`
- `docs/update-overhaul/reconciliation.md`
- `internal/infra/tfvars.go`
- `internal/infra/credentials_tables_test.go`
- `internal/infra/credentialsvars_test.go`
- `docs/credentials-identity-repo/implementation-plan.md`
- `.claude/rules/credentials-service.md`
- `SECURITY.md`
- `deploy/terraform/gcp/modules/installation/credentials.tf`
- `deploy/terraform/gcp/modules/installation/mobile_service.tf`
- `docs/repo-coupling-audit/report.md`

## Inputs the inventory missed
- The job model switch (`infra.ProjectJobModelSwitchOn(lc)`). It decides the table's row shape and whether the refresh unions or filters (`internal/infra/tfvars.go:998-1010`, `:1148`).
- The declared project jobs in the previous tfvars (`DeclaredProjectJobs`). This is the only removal path for review and shared rows (`tfvars.go:1218`, `:1315`).
- The enrolment command as a producer of row 7: `reposEnrolmentStageList` (`internal/cli/project_enroll_converge.go:1376`) runs the Installation stage, which calls `ensureCredentialsService` (`internal/cli/init_stages.go:2491`). So each enrolment re-applies the table and makes a new revision. Row 37 lists only its local-config write.
- That `terraform.budget_admins` (row 20) is per machine and does **not** come from the access node (`internal/cli/update_access.go:918-921`), unlike rows 13 and 14.
- That `pairShared` reads the published policy live (`internal/credsvc/review.go:609`) as a second gate behind row 10. Row 24 lists the policy node but not this consumer.


## git log checked

Last commit touching each path the pass marked, at the base commit:

- .claude/rules/credentials-service.md: 72801529a 2026-12-01 credsvc: no ticket and no registration where Batch is off (BR22) (#4571)
- deploy/terraform/gcp/modules/installation/credentials.tf: 72801529a 2026-12-01 credsvc: no ticket and no registration where Batch is off (BR22) (#4571)
- deploy/terraform/gcp/modules/installation/mobile_service.tf: c9a18190e 2026-11-20 terraform: a public mobile service beside credsvc with its own signer account (D2782, F31
- docs/coupling-rigidity-audit/inventory.md: 8b83d2ae9 2026-12-05 coupling-rigidity-audit P0: the first-pass inventory (#4890)
- docs/credentials-identity-repo/implementation-plan.md: f47ea63e8 2026-12-05 docs(credentials-identity-repo): spec, reconciliation and implementation plan (#4883)
- docs/repo-coupling-audit/report.md: ebc8d3563 2026-11-26 checks: record the owner's passes of 890 and 900 (0.29.5) (#4166)
- docs/update-overhaul/reconciliation.md: 2a5092822 2026-12-04 update: rebuild catalog images left on an earlier release's base (#4771)
- internal/infra/credentials_tables_test.go: 913d1fdf6 2026-12-01 update-overhaul NU4: the credentials service's shared table only grows between machines (
- internal/infra/credentialsvars_test.go: feff13ded 2026-12-04 job-model JX7: the infra plans no job per account (#4791)
- internal/infra/tfvars.go: 458269f89 2026-12-05 provider-routes-onboarding T1: the bundle refusal says its next step, providerKeyFacts na
- SECURITY.md: 7c371ba57 2026-12-04 always-shared AS5b: the security text says every repository is shared (#4783)
