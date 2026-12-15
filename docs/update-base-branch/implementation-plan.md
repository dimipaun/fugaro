# Implementation plan: update keeps `repos.<r>.base_branch` (#5645)

Builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented; **no task is approved**, each needs the owner's explicit go. Shaped by D4250 (all three callers) and D4251 (fixture file sets `main`).

## Conventions

- Always: targeted tests only; `go build ./... && gofmt -l . && go vet ./...`; `//fugaro:labels` on a new test file in an opted-in package.
- Never: a prompt, a new flag, a change to `repoEntryFrom` or `infra.Inputs`; no secret-shaped literal in a test.
- A fix, so no `docs/status.md` row and no release-notes entry beyond the one `### For operators` line below.

## Tasks

Both tasks run at once: no edge, no shared file. The decoupling pass is moot: there is no edge to break.

### T1: the enrolment pass keeps the entry
- Acceptance: an update where a repository's file sets no base and the local entry names `master` leaves `master`; a file that writes `git.base_branch` still wins.
- Files: `internal/cli/update_repo_records.go`, `internal/cli/update_retire_root_test.go`, `internal/cli/update_base_branch_test.go` (new).
- Interfaces: `config.SetsGitBaseBranch(s.view.YAML)` into `infra.Inputs.FileSetsBaseBranch`.
- Tests: `TestUpdateKeepsANonMainBaseBranch` (new), `TestUpdateWalkEnrolsTheAdmittedRepo` (fixture file writes `git.base_branch: main`).
- Command: `go test ./internal/cli/ -run 'TestUpdateKeepsANonMainBaseBranch|TestUpdateWalkEnrolsTheAdmittedRepo' -count=1`
- Red step: the new test fails first with the entry at `main`.
- Depends on: none.
- Commit: `fix(update): the enrolment pass keeps a repository's base branch (#5645)`
- Reviewer tier: standard.

### T2: the two sibling callers
- Acceptance: `retireEnrolledRoots` and the job-image step build their spec with the file's answer (F3); if either never used the branch, the PR says so (U1).
- Files: `internal/cli/init_retire.go`, `internal/cli/update_jobimages.go`, `internal/cli/update_base_branch_siblings_test.go` (new).
- Interfaces: as T1.
- Tests: one per caller, asserting the spec's `BaseBranch` is the entry's for a file that sets none.
- Command: `go test ./internal/cli/ -run 'TestRetireWalkSpecBaseBranch|TestJobImageSpecBaseBranch' -count=1`
- Red step: each fails first with `main`.
- Depends on: none.
- Commit: `fix(update): the retire and job-image specs keep the base branch (#5645)`
- Reviewer tier: standard.

## Parallel execution

One level: T1 and T2. Critical path: one task. Shared files: none (T1 and T2 touch disjoint files, tests in separate new files).

## Edges

Broken by contract: none. Kept: none.

## After-deploy steps

The release notes' `### For operators`: "run `fugaro update`"; an installation that ran 0.41.2 restores `base_branch` by hand once (U2).
