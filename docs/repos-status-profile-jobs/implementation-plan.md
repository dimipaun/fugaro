# Implementation plan: repos status job-and-grant on profile jobs

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (F1-F7, D4230-D4232). Nothing is implemented. **No task is approved**; each needs the owner's explicit go.

## Conventions

`CLAUDE.md` and `.claude/rules/tests.md` apply. Always: targeted tests, `gofmt`, `go vet`. Ask first: any change to a `--json` field. Never: a live cloud action, a secret-shaped literal, `.github/workflows/`. The decoupling pass: one task, no edge, nothing to break (`fugaro settings planning.decoupling --json` not consulted; the plan is a single node).

## Review focus

- A repository whose workflows span two profiles: one job missing names only that workflow (T1 test).
- The row and the launch name the same job for one workflow (T1 test over the shared function).
- A failed policy read is a warning, never a failure (T1 test).

## Slice 1

### T1: the row checks the profile jobs a launch would land on
- Acceptance: on a project with profile jobs, the row passes for a repository whose every workflow's `fugaro-p-<profile>-<entry>` job is deployed and whose shared account holds `run.invoker`; it fails naming each workflow with no deployed job, or no mapping, and never mentions a secret.
- Files: `internal/cli/project_job.go`, `internal/cli/project_status.go`, `internal/cli/project_status_test.go`, `internal/cli/repos_view.go` (only if U1 needs it), `docs/releases/` (one Fixed line).
- Interfaces: extracts the profile-and-entry resolution of `launchProjectJobFor` into one function it and the row call; produces the new row sentences.
- Tests: `TestReposStatusJobGrantNamesTheSharedJobAccount` (reseeded with a profile job), plus new `TestReposStatusJobGrantEveryWorkflowJob`, `TestReposStatusJobGrantNoMapping`, `TestReposStatusJobGrantPolicyUnreadIsWarning`; the launch's existing `project_job` tests unchanged.
- Command: `go test ./internal/cli/ -run 'ReposStatusJobGrant|ProjectJob|Docs' -count=1`.
- Red step: the reseeded test fails on today's code (no repo label on the job).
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
