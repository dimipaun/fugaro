# The shared job table forgets what the project dropped: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved:** each needs the owner's explicit go. Shaped by R1–R7 and D3760 (keep `repos`).

## Conventions

- `CLAUDE.md` applies, with `.claude/rules/terraform.md` for `internal/infra/**`. Hermetic tests only (`internal/gcpfake`, `t.TempDir()`); no live cloud action by an agent; no secret-shaped literal.
- Targeted tests, never a whole package: `go test ./internal/infra/ -run '<names>' -count=1`, `go test ./internal/cli/ -run '<names>' -count=1`; then `go build ./... && gofmt -l . && go vet ./...`.
- **Always:** a row leaves only when the same run's document stops declaring its job (R1). **Ask first:** any change to `pairShared`, the module variable or the row's shape (D3760 keeps them). **Never:** drop a row whose job is carried for a run in flight (R4); touch the per-repository `job_accounts` rule.

## Review focus

- A run in flight on a shared job keeps its row (R4): T2's test.
- The switch-on behaviour (J5b) is unchanged: `TestAdmissionDropsOnlyForGoneJobs` still passes in T1.
- Every door that refreshes composes the job keys in full (U1): T2's door test.

## Tasks

### T1: the refresh holds the shared and review tables to the declared jobs, switch or not

- Acceptance: `infra.RefreshCredentialsServiceJobAccounts` drops a shared or review row whose job the document does not declare, with the switch off as well as on. The per-repository table is unchanged.
- Files: `internal/infra/tfvars.go`, `internal/infra/credentials_tables_test.go`, `internal/infra/credentialsvars_test.go`.
- Interfaces: the function's signature is unchanged.
- Tests: `TestSharedTableUnionsDeployedRows` (its "kept WHOLE" case rewritten to the new rule, and its comment no longer promising a command), new `TestRefreshDropsSharedAndReviewRowsOfUndeclaredJobsWithTheSwitchOff`, `TestRefreshKeepsARowWhoseJobIsCarried`, and the existing `TestRefreshCredentialsServiceJobAccountsUnionsTheSharedJobs`, `TestRefreshCredentialsServiceJobAccountsUnionsTheReviewVariants`, `TestCredentialsTablesSorted`.
- Command: `go test ./internal/infra/ -run 'TestSharedTableUnionsDeployedRows|TestRefresh|TestCredentialsTablesSorted' -count=1`
- Red step: the new switch-off test fails on `main`, where the stale row survives.
- Depends on: none.
- Commit: `infra: hold the shared and review tables to the declared jobs with the switch off (CR7, CR11)`
- Reviewer tier: opus, with an independent review: it decides which accounts the credentials service admits.

### T2: update drops the retired jobs' rows in the same run, and says so

- Acceptance: with the switch off, an update that retires a shared job leaves no row for it; a job kept for a run in flight keeps its row; `writeCarriedCredentials` prints one line naming how many rows dropped and their profiles; an installation at the previous release carrying stale rows loses them at its next update.
- Files: `internal/cli/update_retire_jobs.go`, `internal/cli/init_stages.go`, `internal/cli/update_retire_jobs_test.go`.
- Interfaces: consumes T1's behaviour.
- Tests: `TestUpdateRetiresAProjectJobTheConfigStoppedDeclaring` and `TestUpdateKeepsAProjectJobARunIsInFlightOn` (each extended to assert the row), new `TestUpdateDropsStaleSharedRowsFromThePreviousRelease`, new `TestSetupRefreshKeepsEverySharedRowItDeclares` (U1).
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiresAProjectJobTheConfigStoppedDeclaring|TestUpdateKeepsAProjectJobARunIsInFlightOn|TestUpdateDropsStaleSharedRows|TestSetupRefreshKeepsEverySharedRow|TestAdmissionDropsOnlyForGoneJobs' -count=1`
- Red step: the extended retirement test fails on `main`: the row outlives its job.
- Depends on: T1 (behaviour: the assertions need the refresh to drop the row).
- Commit: `update: drop a retired shared job's credentials row with the switch off, in one line`
- Reviewer tier: opus, with an independent review (the update HARD RULE: safe with runs in flight).

### T3: D3472's amendment

- Acceptance: `docs/update-overhaul/reconciliation.md` D3472 carries a dated one-line amendment: a shared or review row leaves when its job does, per `docs/shared-table-removal`.
- Files: `docs/update-overhaul/reconciliation.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`.
- Command: the same.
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

**Edges kept:** T2 → T1, because T2's tests assert the rows T1's refresh drops: behaviour, not an interface. T1's signature does not change, so there is no shape for a contract to settle.

**Edges broken:** none. The contract-first pass is on (`planning.decoupling`, rigor startup); the one edge carries behaviour.

| File | Writer |
| --- | --- |
| `internal/infra/tfvars.go`, `credentials_tables_test.go`, `credentialsvars_test.go` | T1 |
| `internal/cli/update_retire_jobs.go`, `init_stages.go`, `update_retire_jobs_test.go` | T2 |
| `docs/update-overhaul/reconciliation.md` | T3 |

No level holds two writers of one file.

## Estimate

The graph read (`0.34.1`) printed no estimate line: two levels, critical path T1 → T2, no refusal. Any estimate would be informational and reserve no budget.

## Checks and after-deploy steps

No owner-run check: every behaviour is pinned hermetically. After deploy: `fugaro update`, which drops the stale rows itself (T2). T2's pull request adds no `### For operators` step.
