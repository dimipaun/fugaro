# Known-failing tests: implementation plan

Builds `spec.md` as amended by `reconciliation.md`. **Nothing is implemented and no task is approved**; each needs the owner's explicit go. Shaped by D5400 to D5404.

## Conventions

- `CLAUDE.md` and `.claude/rules/` apply. Targeted tests only; hermetic.
- Always: additive wire fields; messages to people under 140 characters. Ask first: a new dependency. Never: a confirmation prompt, a `.github/workflows` edit.
- Constraints: `max` default 10, range 0 to 200; look back 20 runs; a failing read never refuses a launch.
- Implied failure modes: a fork's run (T3), a crash that writes no report (T6), a name with control characters (T3), an older service (T5).

## Tasks

### C1: contract (config key and task field)
- Acceptance: `known_failures` parses and validates; a task round-trips `known_failures` and `task.Validate` caps the count (200), name length and control characters; `contract.md` states what the gate writes and the runner may rely on.
- Files: `internal/config/config.go`, `internal/task/task.go`, `internal/config/validate.go`, `internal/config/scope.go`, `internal/settings/registry.go`, `internal/settings/meta_workflows.go`, `schemas/fugaro.schema.json`, `schemas/settings.schema.json`, `schemas/task.schema.json`, `docs/known-failing-tests/contract.md` (new), tests beside them. Forced edits of one new key.
- Reuses: `config.FullCI`, `task.Spec`.
- Interfaces: produces the config key and the task field.
- Tests: `TestKnownFailuresConfig`, `TestKnownFailuresTaskRoundTrip`.
- Command: `go test ./internal/config ./internal/task ./internal/settings ./schemas -run 'KnownFailures|Schema|Registry' -count=1`
- Red step: the config test fails on an unknown key.
- Depends on: none. Commit: `feat(known-failures): contract`. Reviewer: standard.

### T3: read the failing tests from CI
- Acceptance: D5406 holds, including a newer red run with no reports; forks and cancelled runs are skipped.
- Files: `internal/testreg/latest.go` (new), `internal/testreg/ingest.go`, `internal/gitprov/ciruns.go`, `internal/gitprov/github/actions.go`, `internal/testreg/latest_test.go` (new).
- Reuses: `Ingest.read`, `ArtifactPrefix`.
- Interfaces: produces `testreg.Latest(ctx, CIRuns, repo, workflow, branch) (Failures, error)`; adds `CIRun.Conclusion`.
- Tests: `TestLatestFailures`. Command: `go test ./internal/testreg ./internal/gitprov/github -run 'LatestFailures|Actions' -count=1`
- Red step: the stub returns nothing for a fixture with two failures.
- Depends on: none. Commit: `feat(testreg): latest CI failures`. Reviewer: standard.

### T4: a person's CI-read token
- Acceptance: D5417 holds; the token is `actions: read` for that repository only; refusals are audited; SECURITY.md says so.
- Files: `internal/credsvc/github.go`, `internal/credsvc/server.go` (`routeAct`, path list, not-found text), `internal/credsvc/scope_workspace.go`, `internal/credsvc/audit.go`, `internal/gitprov/github/personactions.go` (new), `SECURITY.md`, `website/content/security.md`, tests beside them.
- Reuses: the read mint's admission; `ServiceReadTokens`; `ActionsTokenPermissions`.
- Interfaces: produces `github.PersonActionsTokens`, a `gitprov.TokenSource`.
- Tests: `TestPersonActionsToken`. Command: `go test ./internal/credsvc ./internal/gitprov/github -run PersonActions -count=1 && go test ./internal/cli -run Docs -count=1`
- Red step: the route answers not found.
- Depends on: none. Commit: `feat(credsvc): person CI-read token`. Reviewer: opus, mandatory independent review.

### T5: the launch gate
- Acceptance: a launch over `max` is refused in one line naming the count and `--fix-ci`; under it the task carries the list; unreadable CI warns and launches; review jobs, dry probes and `troubleshoot` are untouched; `--fix-ci` is recorded and inherited (D5407, D5413, D5415).
- Files: `internal/cli/known_failures.go` (new), `internal/cli/run.go`, `internal/cli/known_failures_test.go` (new), `website/content/cli-reference.md` (generated), `plugin/skills/working/reference/launch.md`, `docs/design/v1.md`.
- Reuses: `followUpsProvider`'s service path. Called from the launch path beside `freshLaunchGates`, not inside it (`troubleshoot_preflight.go` and `run_fanout.go` probe with it); `repeatTaskBytes` ignores the field.
- Interfaces: takes the reader as a function field returning `task.KnownFailures` in `known_failures.go` (nil means warn and launch); writes the task field.
- Tests: `TestKnownFailuresGate` with a fake reader. Command: `go test ./internal/cli ./plugin -run 'KnownFailures|Skill|Docs' -count=1`
- Red step: an over-limit fixture launches.
- Depends on: C1. Commit: `feat(run): refuse on broken CI, --fix-ci`. Reviewer: opus, mandatory (skills, launch path).

### T6: excuse listed failures in a run
- Acceptance: D5408 and D5409 hold in the served and final verify; an excused run ends ready; a later run does not inherit it.
- Files: `internal/verify/verify.go`, `internal/runner/gate.go`, `internal/runner/outcome.go`, `internal/runner/verifyserve.go`, `internal/runner/rebase.go`, `internal/runner/selection.go`, `internal/runner/report.go`, `internal/verify/shards.go`, `internal/failure/verify.go`, `internal/cli/verify.go`, `internal/cli/runs_show.go`, `schemas/result.schema.json`, `internal/runner/known_failures_test.go` (new). Every reader of `Passed` moves to one method, so they land together.
- Reuses: `verify.Settings` held by the runner (in memory, not `workflow.json`).
- Tests: `TestKnownFailuresExcused` (table: listed, one new, build failed, timeout, no report, a crashed shard beside a listed one; no re-run of listed tests).
- Command: `go test ./internal/verify ./internal/runner -run KnownFailures -count=1`
- Red step: a listed-only failure ends a draft.
- Depends on: C1. Commit: `feat(runner): excuse known failures`. Reviewer: opus, mandatory.

### T7: tell the agent and the reader
- Acceptance: the prompt fences the names and says to leave them; the PR report names the excused tests.
- Files: `internal/runner/prompts.go`, `internal/runner/report.go`, their tests.
- Reuses: the prompts' untrusted-text fencing.
- Tests: `TestKnownFailuresPrompt`, `TestKnownFailuresReport`. Command: `go test ./internal/runner -run KnownFailures -count=1`
- Red step: the prompt lacks the names.
- Depends on: T6 (`excused` handling in the report's inputs). Commit: `feat(runner): name known failures`. Reviewer: opus, mandatory (prompt).

### I1: integration
- Acceptance: with a fake service and fake Actions, `fugaro run` reads through the minted token and writes the list; the daemon holds a refused item without an open intent (D5416); the reader field is wired to `testreg.Latest` and `PersonActionsTokens`. Check U3.
- Files: `internal/cli/known_failures.go`, `internal/cli/known_failures_e2e_test.go` (new), `internal/cli/orchestrator_launcher.go`, `internal/orchestrator/launch.go`.
- Reuses: `internal/gcpfake`, the credsvc test server.
- Tests: `TestKnownFailuresEndToEnd`. Command: `go test ./internal/cli -run KnownFailures -count=1`
- Red step: the unwired gate writes no list.
- Depends on: T3, T4, T5, T6. Commit: `feat(known-failures): wire the launcher`. Reviewer: opus, mandatory.

### T8: release note, status, live check
- Acceptance: `### For operators` says run `fugaro update` and, per repository that turns it on, grant the App Actions: Read once.
- Files: `docs/releases/v<next>.md`, `docs/status.md`, `docs/gcp-live-checklist.md`.
- Command: `go test ./internal/cli -run Docs -count=1`. Red step: none (documents). Reuses, tests: none.
- Depends on: I1, T7. Commit: `docs(known-failures): operator note`. Reviewer: standard.
- Owner-run: Check 1800: with a red full CI on a sandbox repository, run `fugaro run` there; the pull request names the excused tests (U1).

## Parallel execution

Levels: C1, T3, T4; then T5, T6; then T7, I1; then T8.

| File | Writers, by level |
| --- | --- |
| `internal/cli/known_failures.go` | T5, I1 |

Edges broken by C1: T5 on T3, T5 on T4, T6 on T5 (each needs a shape, not behavior). Edges kept: T6 to T7 (same report); T3, T4, T5, T6 to I1; I1 and T7 to T8. Contract changes anticipated: none; one would reach T5 and T6.

## Estimate

`fugaro plan graph` (0.49.0) reports 3 edges broken, 2 kept, weighted path 10.5 before and 6.5 after. It printed no time or cost estimate line.
