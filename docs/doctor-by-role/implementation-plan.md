# Implementation plan: doctor by role

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). Nothing is implemented. **No task is approved**; each needs the user's explicit go. Shaped by D5300–D5307.

## Conventions

The repository's `CLAUDE.md` and `.claude/rules/tests.md`. Messages are laconic; tests are targeted and hermetic (`internal/gcpfake`), and a new test file carries `//fugaro:labels` if its package is opted in.

- Always: the targeted command of the task, `gofmt -l .`, `go vet ./internal/cli/`.
- Never: a confirmation prompt; a cloud write on the non-admin path; an audience filter inside `doctorRefusals` (F5301).

## Global constraints and review focus

- Unknown never hides and never skips an upgrade: a failed or missing role read or permission probe behaves as today (D5303). Pinned by T1.
- `--json` only gains fields (D5304). Pinned by T3.
- `--offline`, `--plugin` and `backends use` behave as today (F5301). Pinned by T3.
- The role read and probe are bounded by their own context deadline and never fail a command. Pinned by T1.
- U1 is settled by the owner after the release (Check 1290); until then a failed probe means unknown, which is safe.

## Tasks

### T1: who the caller is
- Acceptance: one function returns the role word (`admin`, `operator`, `viewer`, `none`, or `""` when unknown) and whether the caller may converge. It answers "may not" only when the role was read and is not `admin` **and** `TestIamPermissions` on the Terraform state bucket answered without `storage.objects.create`.
- Files: `internal/cli/caller_role.go` (new), `internal/cli/caller_role_test.go` (new), `internal/gcpfake/gcs.go` (its `testPermissions` always answers 200; let a test fail it), `docs/gcp-live-checklist.md` (Check 1290, owner-run).
- Reuses: `accessJudge`, `accesslib.Self`, `userLsMeRoleWord`; the probe shape of `internal/cli/doctor_bucket.go`; the state bucket default as `--state-bucket` resolves it (`internal/cli/init.go`).
- Interfaces: produces `callerRole(ctx, lc) callerRoleAnswer{Member string; Role string; Converges bool}`.
- Owner-run: Check 1290.
- Tests: admin; operator without and with bucket write; none with bucket write; no backend; unmigrated roster; failed role read; failed probe; no credential.
- Command: `go test ./internal/cli/ -run 'TestCallerRole' -count=1`
- Red step: the operator-without-write case fails before the function exists.
- Depends on: none.
- Commit: `feat(doctor): learn the caller's role`
- Reviewer tier: opus, independent review (credentials, IAM).

### T2: every check has an audience
- Acceptance: a table by ID or prefix as in the reconciliation; matched as that section says. A test fails when an ID of `doctorCensus` or `doctorFmtIDPrefixes` matches no entry (`project status` rows are not doctor's and are excluded by name).
- Files: `internal/cli/doctor_audience.go` (new), `internal/cli/doctor_audience_test.go` (new).
- Reuses: `doctorCensus`, `doctorFmtIDPrefixes` (`internal/cli/doctor_titles_test.go`), `doctorHasPrefix`.
- Interfaces: produces `doctorAudienceOf(id string) string` returning `everyone`, `runs` or `admin`.
- Tests: the census; `bitbucket-token-valid--x` (everyone) beside `bitbucket-project-unpinned` (runs); an unknown ID.
- Command: `go test ./internal/cli/ -run 'TestDoctorAudience' -count=1`
- Red step: the census test fails on an empty table.
- Depends on: none.
- Commit: `feat(doctor): give every check an audience`
- Reviewer tier: standard. The reviewer checks each placement against that check's fix (U2).

### T3: doctor shaped by role
- Acceptance: for a caller who may not converge: `terraform` is not run and is reported skipped with the reason; `admin` findings are not shown and never fail; `runs` findings print their title only under an "Ask an admin" block and fail as before; `unread` findings of either audience appear only under `--all`, counted in one line, and never fail; every failed read listed in F5309 sets `unread`; no `runs` or `admin` item reaches the update block, Needs you, Yours to decide, the verdict counts or the summary; the skipped notice does not say `--offline`; `--security` prints the sweep as today (D5307); one line names the role and `--all`; the ok line is never printed beside an Ask an admin item or a counted unread finding (it says "nothing to do"). For everyone else the output is unchanged. `--json` gains `role` (omitted when unknown) and `audience` on every check. `--strict` follows the same rules.
- Files: `internal/cli/doctor.go`, `internal/cli/doctor_render.go`, `internal/preflight/preflight.go` and `google.go` (mark a failed read), `internal/cli/doctor_launcher.go`, `internal/cli/doctor_imageenv.go`, `internal/cli/doctor_job_mounts.go`, `internal/cli/doctor_brokering.go`, `internal/cli/doctor_role_test.go` (new). The role is read before the `terraform` probe, ahead of `runDoctorPhases`.
- Reuses: `doctorCheck.Skipped`, `doctorCheck.unread`, `printDoctorNeedsYou`.
- Interfaces: consumes T1, T2.
- Tests: a `runs` finding alone prints no ok line; the same fakes as admin, operator and unknown: screen, `--all`, `--security`, `--json`, exit code; a launcher whose billing read is a 403; `backends use` refusals unchanged; `--offline` reads no role.
- Command: `go test ./internal/cli/ -run 'TestDoctorRole|TestBackendsUse|TestDoctorScreen|TestDoctorDefault|TestDoctorSummary|TestDoctorSecurity|TestDoctorJSON|TestDoctorOffline' -count=1`
- Red step: an operator with no Terraform on PATH still gets the failing `terraform` check.
- Depends on: T1 (behaviour: the answer), T2 (behaviour: the placements the tests assert).
- Commit: `feat(doctor): ask each caller only for their own work (#6660)`
- Reviewer tier: standard.

### T4: update for a non-admin
- Acceptance: for a caller who may not converge, `fugaro update` with only the flags in the reconciliation's allow-list runs the plugin step and re-renders an installed login unit (D5306: no unit stays no unit, no local config write except `orchestrator_daemon: true` when a one-project unit is rewritten (D5309), a step left for the person exits 1), prints one line naming the account, the role and that the project was not updated, and makes no cloud write. The flags are checked before any role read, and `refuseHTTP2Debug` runs before the shared selection. A failed step exits 1, a skip prints its reason, `--json` prints an `initResult` carrying the line in `Notices`. An old CLI is refused by the stamp on the shared selection too. It works with the shared config only, on managed and unmanaged projects, at a terminal and in a marked agent session, with the order of the reconciliation. Everyone else and every other flag behave as today.
- Files: `internal/cli/update.go`, `internal/cli/init.go`, `internal/cli/update_nonadmin_test.go` (new). The fake grants no permission by default, so tests that drive `update` as a stored non-admin take the new path: grant the state bucket once in `updateRig` (`internal/cli/update_test.go`), which covers `TestUpdatePolicyStageRefusedCallerUnderTheManagedGate` and `TestAGroupOnlyInstallationTakesItsFirstGrant`. `TestRevokeIsNotUndoneByAStaleDerive` (`update_access_test.go`) holds grants-node reads by count: add one leading `HoldNext` for the new role read.
- Reuses: `pluginStep` (`internal/cli/init_plugin_stage.go`) with `leavesThisMachinesPluginAlone`; `newUpdateUnitStage` (`internal/cli/update_unit_stage.go`); `selectWith` with `sharedOK` (`internal/cli/project.go`).
- Interfaces: consumes T1.
- Tests: operator with a local config and with the shared config only; managed and unmanaged; agent session; `--json`; `--repo` and `--gcp-project` unchanged; unknown role unchanged; a stale unit is re-rendered, a one-project unit also opts its project in, and no unit stays no unit; below the stamp with the shared config only; no write reaches the fake.
- Command: `go test ./internal/cli/ -run 'TestUpdateNonAdmin|TestUpdateLeavesARunInFlightRunning|TestUpdatePolicyStageRefusedCallerUnderTheManagedGate|TestAGroupOnlyInstallationTakesItsFirstGrant|TestRevokeIsNotUndoneByAStaleDerive' -count=1`
- Red step: the operator with only the shared config is refused "there is no project config".
- Depends on: T1 (behaviour).
- Commit: `feat(update): a non-admin updates this machine only`
- Reviewer tier: opus, independent review (the managed gate).

### T5: documents
- Acceptance: the teammate how-to, the CLI reference, the update command's help and the update skill say what a non-admin sees and what `update` does for them.
- Files: `docs/how-to/teammates.md`, `website/content/cli-reference.md`, `plugin/skills/update/SKILL.md`, `internal/cli/update.go` (help), `internal/cli/doctor.go` (help, and `doctorCheck.Skipped`'s comment: a skip is no longer only `--offline`'s), `internal/cli/docs_doctor_role_test.go` (new), and the release note if one is open (`docs/releases/`): For operators, `fugaro update`.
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
