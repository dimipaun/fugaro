# Implementation plan: repos status job-and-grant on profile jobs

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (F1-F7, D4230-D4232). Nothing is implemented. **No task is approved**; each needs the owner's explicit go.

## Conventions

`CLAUDE.md` and `.claude/rules/tests.md` apply. Always: targeted tests, `gofmt`, `go vet`. Ask first: any change to a `--json` field. Never: a live cloud action, a secret-shaped literal, `.github/workflows/`. The decoupling pass: one task, no edge, nothing to break (`fugaro settings planning.decoupling --json` not consulted; the plan is a single node).

## Review focus

- A repository whose workflows span two profiles: one job missing names only that workflow (T1 test).
- The row and the launch name the same job for one workflow (T1: both call the shared function).
- A workflow on the base fallback passes, one with its own image fails (T1).
- A failed policy read is a warning, never a failure (T1 test).

## Slice 1

### T1: the row checks the profile jobs a launch would land on
- Acceptance: on a project with profile jobs, the row passes for a repository whose every workflow's `fugaro-p-<profile>-<entry>` job is deployed and whose shared account holds `run.invoker`; it fails naming each workflow whose job is not deployed or that the launch refuses, passes for a workflow on the base fallback (F5), warns when a read is missing (F8), and never mentions a secret.
- Files: `internal/cli/project_job.go`, `internal/cli/project_status.go`, `internal/cli/project_status_test.go`, `internal/cli/repos_view.go` (only if U1 needs it), the next release's notes in `docs/releases/` (one bullet).
- Interfaces: extracts the pure part of `launchProjectJobFor` (profile, mapping or base fallback, refusals, `gcp.ProfileJobName`) into one function taking the policy and the workflow document, which the launch and the row both call (F4, F5, F9, U2); produces the new row sentences.
- Tests: `TestReposStatusJobGrantNamesTheSharedJobAccount` (reseeded with a profile job), plus new `TestReposStatusJobGrantEveryWorkflowJob` (two profiles, one job missing), `TestReposStatusJobGrantBaseFallbackPasses`, `TestReposStatusJobGrantOwnImageFails`, `TestReposStatusJobGrantUnreadIsWarning` (policy unreadable; no workflow), each built on `viewCatalogNodeBase` extended with a published `WorkflowImages` and a second profile; the launch's existing `project_job` tests and `TestLauncherRunnerInfraAgree` unchanged and still green.
- Command: `go test ./internal/cli/ -run 'ReposStatusJobGrant|ProjectJob|LauncherRunnerInfraAgree|Docs' -count=1`.
- Red step: the reseeded test and each new pass-case test fail on today's code (no repo label on the job); the unread-warning test fails because today's row reads no policy.
- Depends on: none.
- Commit: `fix(repos status): job-and-grant checks the profile jobs a launch lands on`.
- Reviewer tier: standard.
- Owner-run: none.

## Parallel execution

One task, one level; the critical path is T1. Shared files: T1 alone writes its files.

## Dependencies

Broken by contract: none. Kept: none.

## Estimate

`fugaro plan graph` (0.41.0) reads the graph with no refusal, one level, critical path T1, and prints no estimate line. Nothing here reserves a budget.

## Checks and after-deploy steps

No check taken (Checks 1240-1249 reserved, none used). No after-deploy step: the row is read-only. Considered and declined: a second task for the doc line.
