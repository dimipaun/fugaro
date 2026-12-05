# The shared job table forgets what the project dropped: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved:** each needs the owner's explicit go. Shaped by R1–R8, D3760 (keep `repos`, confirmed after review), D3761 (no ticket-route change) and D3762 (the row follows the job).

## Conventions

- `CLAUDE.md` applies, with `.claude/rules/terraform.md` for `internal/infra/**`. Hermetic tests only; no live cloud action by an agent; no secret-shaped literal.
- Targeted tests, never a whole package, then `go build ./... && gofmt -l . && go vet ./...`.
- **Always:** a row leaves only in `forgetRetiredJobAccounts`, over the composed document (R1). **Ask first:** any change to the row's shape or the module variable (D3760 keeps them). **Never:** filter in the prepare-time refresh (F7); drop a row whose job is carried for a run in flight (R3); touch the per-repository `job_accounts` rule.

## Review focus

- A job declared for the first time in a non-retiring door keeps its row (F7): T2's test.
- A run in flight on a shared job keeps its row (R3): T2's test.
- The switch-on behaviour (J5b) is unchanged: `TestAdmissionDropsOnlyForGoneJobs` in T2.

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

- Acceptance: with the switch off, `forgetRetiredJobAccounts` applies T1's filter to the composed document; with the switch on or off it prints one line with the count and profiles of the rows it dropped, and nothing when none drop (with the switch on, it runs T1's filter over the found rows first to name them, since the refresh returns only bytes); a job kept for a run in flight keeps its row; a job newly declared on a non-retiring door (`accounts add`) keeps its row; an installation at the previous release carrying stale rows loses them at its next update; switch-on behaviour is unchanged.
- Files: `internal/cli/update_retire_jobs.go`, `internal/cli/update_retire_jobs_test.go`, `internal/cli/accounts_add_converge_test.go`.
- Interfaces: consumes T1's filter.
- Tests: `TestUpdateRetiresAProjectJobTheConfigStoppedDeclaring` and `TestUpdateKeepsAProjectJobARunIsInFlightOn` (each extended to assert the row), `TestAdmissionDropsOnlyForGoneJobs`, new `TestUpdateDropsStaleSharedRowsFromThePreviousRelease`, new `TestAccountsAddKeepsTheNewSharedJobsRow`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiresAProjectJobTheConfigStoppedDeclaring|TestUpdateKeepsAProjectJobARunIsInFlightOn|TestAdmissionDropsOnlyForGoneJobs|TestUpdateDropsStaleSharedRows|TestAccountsAddKeepsTheNewSharedJobsRow' -count=1`, then the regression sweep `go test ./internal/cli/ -run 'Credentials|ReviewJob|RetireJob' -count=1` (it covers `TestUpdateKeepsAnOptedInInstallationsServiceUnchanged`, `TestTheDeployRunDeploysTheImplicitReviewJob`, `update_review_job_test.go` and any test pinning `update`'s whole output)
- Red step: the extended retirement test fails on `main`: the row outlives its job. `retireJobsRig` deploys no `credentials_service` block, so the task adds a switch-off seeding helper beside `seedJobTableRecord` first; without it the assertion passes vacuously. `TestAccountsAddKeepsTheNewSharedJobsRow` is a guard that passes on `main`: it sets a release `Version`, since the prepare refresh is skipped on a development build.
- Depends on: T1 (behaviour: the assertions need the filter to drop rows).
- Commit: `update: drop a retired job's shared and review rows with the switch off, in one line`
- Reviewer tier: opus, with an independent review (the update HARD RULE: safe with runs in flight).

### T3: D3472's amendment

- Acceptance: `docs/update-overhaul/reconciliation.md` D3472 carries a dated amendment: on the retiring doors a shared or review row leaves when its job does, per `docs/shared-table-removal`; and its clause "a repository leaves it only through the command that removes it from the project" is struck, since a fallback row's list still only grows (D3760) and `pairShared` bounds it.
- Files: `docs/update-overhaul/reconciliation.md`.
- Tests and command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: none (a documents change).
- Depends on: none.
- Commit: `docs(update-overhaul): D3472 amended by shared-table-removal`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T3 |
| 1 | T2 |

**Critical path:** T1 → T2.

**Edges kept:** T2 → T1: T2's tests assert the rows T1's filter drops, so T2 needs its behaviour, not only its signature. A contract would hold one function signature, and both sides would still wait on the behaviour for their tests; the read shows no gain.

**Edges broken:** none. The contract-first pass is on (`planning.decoupling`, rigor startup).

**Merge order:** T1 changes no behaviour alone (the switch-off refresh is unchanged), so it is safe to merge before T2.

| File | Writer |
| --- | --- |
| `internal/infra/tfvars.go`, `credentials_tables_test.go`, `credentialsvars_test.go` | T1 |
| `internal/cli/update_retire_jobs.go`, `update_retire_jobs_test.go`, `accounts_add_converge_test.go` | T2 |
| `docs/update-overhaul/reconciliation.md` | T3 |

No level holds two writers of one file.

## Estimate

The graph read (`0.34.1`) printed no estimate line: two levels, critical path T1 → T2, no refusal. Any estimate would be informational and reserve no budget.

## Checks and after-deploy steps

No owner-run check: every behaviour is pinned hermetically. After deploy: `fugaro update`, which drops the stale rows itself (T2). No `### For operators` step.
