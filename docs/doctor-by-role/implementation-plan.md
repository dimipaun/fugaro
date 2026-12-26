# Implementation plan: doctor by role

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). Nothing is implemented. **No task is approved**; each needs the user's explicit go. Shaped by D5300–D5305.

## Conventions

The repository's `CLAUDE.md` and `.claude/rules/tests.md`. Messages are laconic; tests are targeted and hermetic (`internal/gcpfake`), and a new test file carries `//fugaro:labels` if its package is opted in.

- Always: the targeted command of the task, `gofmt -l .`, `go vet ./internal/cli/`.
- Never: a confirmation prompt; a cloud write on the non-admin path; an audience filter inside `doctorRefusals` (F5301).

## Global constraints and review focus

- Unknown never hides and never skips an upgrade: a failed or missing role read or permission probe behaves as today (D5303). Pinned by T1.
- `--json` only gains fields (D5304). Pinned by T3.
- `--offline`, `--plugin` and `backends use` behave as today (F5301). Pinned by T3.
- The role read and probe run under doctor's stage deadline and never fail a command. Pinned by T1.

## Tasks

### T1: who the caller is
- Acceptance: one function returns the role word (`admin`, `operator`, `viewer`, `none`, or `""` when unknown) and whether the caller may converge. It answers "may not" only when the role was read and is not `admin` **and** `TestIamPermissions` on the Terraform state bucket answered without `storage.objects.create`.
- Files: `internal/cli/caller_role.go` (new), `internal/cli/caller_role_test.go` (new).
- Reuses: `accessJudge`, `accesslib.Self`, `userLsMeRoleWord`; the probe shape of `internal/cli/doctor_bucket.go`; the state bucket default as `--state-bucket` resolves it (`internal/cli/init.go`).
- Interfaces: produces `callerRole(ctx, lc) callerRoleAnswer{Role string; Converges bool}`.
- Tests: admin; operator without and with bucket write; none with bucket write; no backend; unmigrated roster; failed role read; failed probe; no credential.
- Command: `go test ./internal/cli/ -run 'TestCallerRole' -count=1`
- Red step: the operator-without-write case fails before the function exists.
- Depends on: none.
- Commit: `feat(doctor): learn the caller's role`
- Reviewer tier: opus, independent review (credentials, IAM).

### T2: every check has an audience
- Acceptance: a table by ID or prefix as in the reconciliation; longest match wins; an unmatched ID reads `everyone`. A test fails when a check ID literal in non-test source of `internal/cli/doctor*.go` or `internal/preflight` matches no entry.
- Files: `internal/cli/doctor_audience.go` (new), `internal/cli/doctor_audience_test.go` (new).
- Reuses: the prefix lists of `internal/cli/doctor_render.go` (`doctorUpdatePrefixes`, `doctorHasPrefix`).
- Interfaces: produces `doctorAudienceOf(id string) string` returning `everyone`, `runs` or `admin`.
- Tests: the literal scan; `bitbucket-token-valid` (everyone) beside `bitbucket-project-unpinned` (runs); an unknown ID.
- Command: `go test ./internal/cli/ -run 'TestDoctorAudience' -count=1`
- Red step: the scan fails on an empty table.
- Depends on: none.
- Commit: `feat(doctor): give every check an audience`
- Reviewer tier: standard. The reviewer checks each placement against that check's fix (U2).

### T3: doctor shaped by role
- Acceptance: for a caller who may not converge: `terraform` is not run and is reported skipped with the reason; `admin` findings are not shown and never fail; `runs` findings print their title only under an "Ask an admin" block and fail as before; `unread` findings of either audience appear only under `--all`, counted in one line; one line names the role and `--all`. For everyone else the output is unchanged. `--json` gains `role` (omitted when unknown) and `audience` on every check. `--strict` follows the same rules.
- Files: `internal/cli/doctor.go`, `internal/cli/doctor_render.go`, `internal/cli/doctor_role_test.go` (new).
- Reuses: `doctorCheck.Skipped`, `doctorCheck.unread`, `printDoctorNeedsYou`.
- Interfaces: consumes T1, T2.
- Tests: the same fakes as admin, operator and unknown: screen, `--all`, `--json`, exit code; `backends use` refusals unchanged; `--offline` reads no role.
- Command: `go test ./internal/cli/ -run 'TestDoctorRole|TestBackendsUse|TestDoctorRender|TestDoctorOffline' -count=1`
- Red step: an operator with no Terraform on PATH still gets the failing `terraform` check.
- Depends on: T1 (behaviour: the answer), T2 (behaviour: the placements the tests assert).
- Commit: `feat(doctor): ask each caller only for their own work (#6660)`
- Reviewer tier: standard.

### T4: update for a non-admin
- Acceptance: a bare `fugaro update` (no converge flag, no `--check`, `--plan-only`, or other flag that shapes the run) by a caller who may not converge runs the plugin step alone, prints one line saying it updated this machine only, exits 0, and makes no cloud write. It runs before the managed-mode and agent-session refusals. Everyone else, and every flagged run, behaves as today. A run in flight is untouched.
- Files: `internal/cli/update.go`, `internal/cli/init.go`, `internal/cli/update_nonadmin_test.go` (new).
- Reuses: the plugin stage (`internal/cli/init_stages.go`, `pluginStep`).
- Interfaces: consumes T1.
- Tests: operator on a managed and an unmanaged project, at a terminal and in a marked agent session; `--json` output of the personal path; `--repo` unchanged; unknown role unchanged; no write reaches the fake.
- Command: `go test ./internal/cli/ -run 'TestUpdateNonAdmin|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: the operator's `fugaro update` reaches the Terraform stage.
- Depends on: T1 (behaviour).
- Commit: `feat(update): a non-admin updates this machine only`
- Reviewer tier: opus, independent review (the managed gate).

### T5: documents
- Acceptance: the teammate how-to, the CLI reference, the update command's help and the update skill say what a non-admin sees and what `update` does for them.
- Files: `docs/how-to/teammates.md`, `website/content/cli-reference.md`, `plugin/skills/update/SKILL.md`, `internal/cli/update.go` (help), `internal/cli/doctor.go` (help), `internal/cli/docs_doctor_role_test.go` (new), and the release note if one is open (`docs/releases/`): For operators, `fugaro update`.
- Reuses: none; documents.
- Interfaces: consumes T3, T4.
- Tests: the new sentences pinned.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... && (cd website && npm run check)`
- Red step: the pin for the teammate sentence.
- Depends on: T3, T4 (behaviour: it describes what they do).
- Commit: `docs: doctor and update by role`
- Reviewer tier: opus, independent review (plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2 |
| 1 | T3, T4 |
| 2 | T5 |

Critical path: T1 → T3 → T5.

| Shared file | Writers, never in one level |
| --- | --- |
| `internal/cli/doctor.go` | T3 (level 1), T5 (level 2) |
| `internal/cli/update.go` | T4 (level 1), T5 (level 2) |

## Dependencies broken and kept

`planning.decoupling` is on. No edge is broken. T1→T3 and T1→T4 need only a signature, but T1 is one small file: a contract would be nearly the task itself. T2→T3 needs the placements themselves, and T5 describes behaviour.

No contract change is anticipated.

## Estimate

`fugaro plan graph` reads the graph (3 levels; critical path T1, T3, T5; bottleneck T1) and printed no estimate line. Any estimate is informational and reserves no budget.

## Checks

U1 (owner-run, after a release): a launcher's `fugaro doctor` on the live installation names their role. No new after-deploy step: the upgrade is `fugaro update`.
