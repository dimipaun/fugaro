# The shared job table forgets what the project dropped: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved:** each needs the owner's explicit go. Shaped by R1–R7, D3760 (keep `repos`, amended after review) and D3761 (fix the ticket route here).

## Conventions

- `CLAUDE.md` applies, with `.claude/rules/terraform.md` for `internal/infra/**` and `.claude/rules/credentials-service.md` for `internal/credsvc/**`. Hermetic tests only; no live cloud action by an agent; no secret-shaped literal.
- Targeted tests, never a whole package, then `go build ./... && gofmt -l . && go vet ./...`.
- **Always:** a row leaves only in `forgetRetiredJobAccounts`, over the composed document (R1). **Ask first:** any change to the row's shape or the module variable (D3760 keeps them). **Never:** filter in the prepare-time refresh (F7); drop a row whose job is carried for a run in flight (R3); touch the per-repository `job_accounts` rule.

## Review focus

- A job declared for the first time in a non-retiring door keeps its row (F7): T2's test.
- A run in flight on a shared job keeps its row (R3): T2's test.
- The switch-on behaviour (J5b) is unchanged: `TestAdmissionDropsOnlyForGoneJobs` in T2.
- The ticket route refuses a shared ask the policy does not admit, and answers an unreadable policy as a fault, never as "admitted" (T4).

## Tasks

### T1: a filter that holds the shared and review tables to a document's declared jobs

- Acceptance: a new `infra` function returns the document with every shared and review row whose job it does not declare removed, plus the removed rows; the switch-on path of `RefreshCredentialsServiceJobAccounts` uses it, with unchanged results. The refresh with the switch off is unchanged (still a union); `TestSharedTableUnionsDeployedRows`' comment drops its promise of a removal command.
- Files: `internal/infra/tfvars.go`, `internal/infra/credentials_tables_test.go`, `internal/infra/credentialsvars_test.go`.
- Interfaces: produces the filter (name chosen by the task, e.g. `ForgetUndeclaredJobRows(vars []byte) ([]byte, []CredentialsSharedJob, []CredentialsReviewJob, error)`).
- Tests: new `TestForgetUndeclaredJobRowsDropsSharedAndReviewRows`, `TestForgetUndeclaredJobRowsKeepsDeclaredOnes`; existing `TestSharedTableUnionsDeployedRows`, `TestRefreshCredentialsServiceJobAccountsUnionsTheSharedJobs`, `TestRefreshCredentialsServiceJobAccountsUnionsTheReviewVariants`, `TestCredentialsTablesSorted`.
- Command: `go test ./internal/infra/ -run 'TestForgetUndeclaredJobRows|TestSharedTableUnionsDeployedRows|TestRefreshCredentialsServiceJobAccounts|TestCredentialsTablesSorted' -count=1`
- Red step: the new tests fail to compile on `main` (no such function).
- Depends on: none.
- Commit: `infra: a filter holding the shared and review tables to the declared jobs (CR7, CR11)`
- Reviewer tier: opus, with an independent review: it decides which accounts the credentials service admits.

### T2: update drops a retired job's rows with the switch off, and says so

- Acceptance: with the switch off, `forgetRetiredJobAccounts` applies T1's filter to the composed document and prints one line with the count and profiles of the rows it dropped; a job kept for a run in flight keeps its row; a job newly declared on a non-retiring door (`accounts add`) keeps its row; an installation at the previous release carrying stale rows loses them at its next update; switch-on behaviour is unchanged.
- Files: `internal/cli/update_retire_jobs.go`, `internal/cli/update_retire_jobs_test.go`, `internal/cli/init_credentials_test.go`.
- Interfaces: consumes T1's filter.
- Tests: `TestUpdateRetiresAProjectJobTheConfigStoppedDeclaring` and `TestUpdateKeepsAProjectJobARunIsInFlightOn` (each extended to assert the row), `TestAdmissionDropsOnlyForGoneJobs`, new `TestUpdateDropsStaleSharedRowsFromThePreviousRelease`, new `TestAccountsAddKeepsTheNewSharedJobsRow`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiresAProjectJobTheConfigStoppedDeclaring|TestUpdateKeepsAProjectJobARunIsInFlightOn|TestAdmissionDropsOnlyForGoneJobs|TestUpdateDropsStaleSharedRows|TestAccountsAddKeepsTheNewSharedJobsRow' -count=1`
- Red step: the extended retirement test fails on `main`: the row outlives its job.
- Depends on: T1 (behaviour: the assertions need the filter to drop rows).
- Commit: `update: drop a retired shared job's credentials row with the switch off, in one line`
- Reviewer tier: opus, with an independent review (the update HARD RULE: safe with runs in flight).

### T3: D3472's amendment

- Acceptance: `docs/update-overhaul/reconciliation.md` D3472 carries a dated one-line amendment: on the retiring doors a shared or review row leaves when its job does, per `docs/shared-table-removal`.
- Files: `docs/update-overhaul/reconciliation.md`.
- Tests and command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: none (a documents change).
- Depends on: none.
- Commit: `docs(update-overhaul): D3472 amended by shared-table-removal`
- Reviewer tier: standard.

### T4: the ticket route's shared arm checks the live policy

- Acceptance: `ticketAccountAdmitted` admits a shared row only when `row.Repos` contains the repository **and** `projectpolicy.Admits(row.Profile, canonical)` holds, read through the call's scope; an unreadable policy or an undefined profile is answered as a fault, as `pairShared` does (D143), never as admitted. The job-table and review arms are unchanged. `SECURITY.md` says so in one sentence if it describes the ticket route's arms (and `website/content/security.md` is regenerated with `go run ./internal/clidoc`).
- Files: `internal/credsvc/identity_ticket.go`, `internal/credsvc/identity_ticket_test.go`, `SECURITY.md`, `website/content/security.md`.
- Tests: new `TestTicketRefusesASharedRowThePolicyNoLongerAdmits`, `TestTicketSharedArmFaultsOnAnUnreadablePolicy`; existing `identity_ticket_test.go` shared-arm tests.
- Command: `go test ./internal/credsvc/ -run 'TestTicket' -count=1 && go test ./internal/cli/ -run 'WebsiteSecurity|DocsSecurity' -count=1`
- Red step: `TestTicketRefusesASharedRowThePolicyNoLongerAdmits` fails on `main`: the stale list admits.
- Depends on: none.
- Commit: `credsvc: the ticket route's shared arm requires the live policy too (D3761)`
- Reviewer tier: opus, with an independent review, and the owner's explicit word at landing (a credentials-service path).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T3, T4 |
| 1 | T2 |

**Critical path:** T1 → T2.

**Edges kept:** T2 → T1: T2's tests assert the rows T1's filter drops, so T2 needs its behaviour, not only its signature. A contract would hold one function signature, and both sides would still wait on the behaviour for their tests; the read shows no gain.

**Edges broken:** none. The contract-first pass is on (`planning.decoupling`, rigor startup).

**Merge order:** T1 changes no behaviour alone (the switch-off refresh is unchanged), so it is safe to merge before T2. T4 is independent of both.

| File | Writer |
| --- | --- |
| `internal/infra/tfvars.go`, `credentials_tables_test.go`, `credentialsvars_test.go` | T1 |
| `internal/cli/update_retire_jobs.go`, `update_retire_jobs_test.go`, `init_credentials_test.go` | T2 |
| `docs/update-overhaul/reconciliation.md` | T3 |
| `internal/credsvc/identity_ticket.go`, `identity_ticket_test.go`, `SECURITY.md`, `website/content/security.md` | T4 |

No level holds two writers of one file.

## Estimate

The graph read (`0.34.1`) printed no estimate line: two levels, critical path T1 → T2, no refusal. Any estimate would be informational and reserve no budget.

## Checks and after-deploy steps

No owner-run check: every behaviour is pinned hermetically. After deploy: `fugaro update`, which drops the stale rows itself (T2) and redeploys the service (T4). No `### For operators` step.
