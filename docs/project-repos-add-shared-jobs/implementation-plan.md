# Implementation plan: `project repos add` for a shared-job repository

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan: D4270 (remote read), D4271 (`workflow_images` only), D4272 (update's own preamble), D4273 (print the anchor line).

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels`.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, naming the command to run. `repos add` asks for nothing.
- **Always:** the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; `go test ./internal/cli/ -run Docs` when a doc changes. **Never:** a `.github/workflows` edit, a live cloud call by an agent.
- `fugaro update` stays safe with runs in flight (`TestUpdateLeavesARunInFlightRunning`).

## Slices and tasks

### Slice A: `enrol-converge`

#### T1: read a shared-job repository from its remote
- Acceptance:
  - First, a spike: name the reader `update` uses for a repository's `fugaro.yaml` on the remote, or say none exists and what building one needs (a token path is the owner's call). The rest follows from it.
  - Outside the repository's checkout, `repos add bitbucket/<ws>/<repo>` reads the workflows and base branch from `fugaro.yaml` at the base branch on the remote, with the read `update` uses for enrolled repositories (D4270). It enrols with no checkout refusal.
  - A repository that keeps its own root still needs its checkout and is refused naming it (F1).
  - With no checkout, the row and the image step (`reposEnrolmentRow`, `reposEnrolmentImage`) get their workflow definitions from that read, and the stage list does not run the Repository stage, whose condition is the checkout.
  - With no checkout and the `gcp_project` line missing, the plan prints the line to commit and enrols (D4273).
  - The help text and refusal say the checkout is for an own-root repository only (F6).
- Files: `internal/cli/project_enroll_converge.go` (read side only), `internal/cli/project_enroll_remote.go` (new), `internal/cli/project_enroll_remote_test.go` (new), `internal/cli/project_enroll_converge_test.go`.
- Tests: `TestReposAddEnrolsASharedJobRepositoryWithoutACheckout`, `TestReposAddOwnRootRepositoryStillNeedsItsCheckout`, `TestReposAddWithoutCheckoutPrintsTheAnchorLine`.
- Command: `go test ./internal/cli/ -run 'TestReposAdd' -count=1`
- Red step: the first test fails on main with "this command enrols a repository from its own checkout".
- Depends on: none.
- Commit: `fix(repos): enrol a shared-job repository without its checkout`
- Reviewer tier: opus (it reads a repository with a provider token).

#### T3: the enrolment's apply plans what update plans
- Acceptance:
  - `createDefaultProfiles` and `migrateJobModelImages` run for the `repos add` door as they do for `update`: their `doorName() != updateDoor.name` guards admit it, and `makeOnboardingRepoEntry` is called from it (F4). `update` is unchanged.
  - What the add door writes is the smallest set that makes `update` after `add` plan no delete; anything more is reported (open item in the reconciliation).
  - Test first: on a shared-job project, `repos add` and then a plan-only `update` plans no delete and no job named `fugaro-p-standard-<provider>[-<account>]-<hash>` (F4, F7). If the difference proves to be elsewhere, the task reports it and stops.
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/update_job_model_migrate.go`, `internal/cli/init_stages.go`, `internal/cli/project_enroll_apply_parity_test.go` (new).
- Tests: `TestUpdateAfterReposAddPlansNoDelete`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateAfterReposAdd|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestUpdateAfterReposAddPlansNoDelete` fails on main with the legacy jobs.
- Depends on: none.
- Commit: `fix(repos): add runs update's preamble before it plans`
- Reviewer tier: opus (it touches the Terraform plan's inputs).

### Slice B: `enrol-image`

#### T2: write workflow_images and plan profile jobs only
- Acceptance:
  - `reposEnrolmentImage` writes one `workflow_images` key per workflow of the repository and never `repo_images`. A project with `repo_images: {}` keeps it empty (D4271, F3).
  - `reposEnrolmentRunStages` relies on T3's change, so the apply plans profile jobs only (D4272).
  - The plan and the report name `workflow_images`, not `repo_images`.
- Files: `internal/cli/project_enroll_converge.go` (image and stages), `internal/cli/project_enroll_converge_test.go`.
- Tests: `TestReposAddWritesWorkflowImagesNotRepoImages`, `TestReposAddKeepsAnEmptyRepoImagesEmpty`.
- Command: `go test ./internal/cli/ -run 'TestReposAdd' -count=1`
- Red step: both fail on main with a `repo_images` entry.
- Depends on: T1, T3.
- Commit: `fix(repos): add writes workflow_images and plans profile jobs`
- Reviewer tier: sonnet, independent.

#### T4: docs, plugin skill and release note
- Acceptance: the docs and plugin skill name the new behaviour; `docs/releases/` notes `repos add` needs no checkout for a shared-job repository and writes `workflow_images`; `### For operators` is "run `fugaro update`".
- Files: `docs/releases/` (next notes), `website/content/cli-reference.md`, `plugin/skills/setup/SKILL.md`, the help text of `repos add` in `internal/cli/project_enroll.go`.
- Tests: the Docs tests and `plugin/` flag checks.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1 && (cd website && npm run check)`
- Depends on: T2.
- Commit: `docs(repos): add needs no checkout for a shared-job repository`
- Reviewer tier: sonnet, independent.

## Levels and critical path

- Level 0: T1, T3 (no shared file).
- Level 1: T2.
- Level 2: T4.
- Critical path: T1, T2, T4.

## Dependencies

- Broken by contract: none. T2 needs T1's read and T3's guard change as behaviour, not an interface.
- Kept: T2 on T1 and T3, T4 on T2.
- The decoupling pass is on (`planning.decoupling: true`).

## Considered and declined

- Patterns in the allow-lists (#5528, #5217): `retire-allow-data-to`.
- A `--no-apply` default: not asked.
