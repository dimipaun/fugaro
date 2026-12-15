# Reconciliation: update rewrites `repos.<r>.base_branch` to `main` (#5645)

Checked against `main` on 2026-12-15. Where this disagrees with `spec.md`, this wins.

## Assumptions

- A1. A repository whose `fugaro.yaml` writes no `git.base_branch` takes its branch from the local entry, then the project's (`config.EffectiveBaseBranch`).
- A2. The fix adds no behaviour: a plain update keeps an entry it has no reason to change.

## What the repository already has

| Spec concept | Already there |
| --- | --- |
| "pass `fileSetsBaseBranch(rf)`" | `fileSetsBaseBranch` takes a `resolvedFile`, which the update walk's `repoView` does not carry. `image_refresh.go` answers the same question from the view: `config.SetsGitBaseBranch(view.YAML)` |

## Findings

- F1 (Exists, confirmed). `convergeSharedEnrolments` builds `infra.Repo(infra.Inputs{...})` with no `FileSetsBaseBranch`; nil means the file decides (`infra.Inputs.FileSetsBaseBranch`), so the resolved default `main` wins, and `repoEntryFrom` writes `spec.BaseBranch` over the entry and ignores `existing`. Cause as the issue states.
- F2 (Wrong, the issue's fix needs a change). `fileSetsBaseBranch(rf)` cannot be called here: `servedRepo.view` is a `repoView` with `YAML` and `Cfg`, not a `resolvedFile`. The fix is `sets := config.SetsGitBaseBranch(s.view.YAML)` and `FileSetsBaseBranch: &sets`, as `refreshTargetFor` does.
- F3 (Gap). Two more `infra.Repo` callers pass no `FileSetsBaseBranch`: the retire-roots walk (`init_retire.go`, `retireEnrolledRoots`) and the job-image step (`update_jobimages.go`). Neither writes the entry, but both build a spec with the wrong branch for a `master` repository. Whether the branch changes what they do is UNVERIFIED (U1); the fix is the same line.
- F4 (Rule). `TestUpdateWalkEnrolsTheAdmittedRepo` seeds a wrong base branch and asserts the walk rewrites it to `main`: it pins the bug. It must change with the fix.
- F5 (Gap). The update is "the whole upgrade" and safe in flight: the entry already written wrong on an installation that ran 0.41.2 is not repaired by this fix, which only stops the rewrite. U2.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4250 | Fix the two sibling callers (F3) with the enrolment pass? | All three callers | All three callers, 2026-12-15 |
| D4251 | How does the old test (F4) change? | The fixture file sets `git.base_branch: main`; a new test covers the file-sets-nothing case | As recommended, 2026-12-15 |

## Open items

None.

## UNVERIFIED

- U1. Whether `retireEnrolledRoots` and `update_jobimages.go` use `spec.BaseBranch` for anything beyond the spec. Task T2 reads it and says so in its PR.
- U2. Whether an installation already hit by 0.41.2 is repaired by the next update: with the fix the entry is kept as it is, wrong `main` included. The owner restores `master` by hand, as the issue's workaround says; whether `update` should repair it is not decided here.
