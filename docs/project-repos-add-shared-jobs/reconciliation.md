# Reconciliation: `project repos add` for a shared-job repository

Checked against `main` at `1ab6481df1`, 2026-12-15. Where this disagrees with `spec.md` (issue #5662 and its comment), this wins.

## Assumptions

- "Shared-job repository": one whose `fugaro.yaml` keeps no root of its own, so it runs on the project's profile jobs.
- Out of scope: the allow-list patterns and `allow_data_to` (#5528, #5217, `retire-allow-data-to`), and the `workflow_images` line #5530 asked for, except that `repos add` writes it here.

## Findings

- **F1 (Wrong).** The checkout gate is unconditional. `reposEnrolmentRead` (`internal/cli/project_enroll_converge.go:241`) refuses when `checkoutRoot` is empty, before it knows whether the repository keeps a root of its own. For a shared-job repository nothing is deployed from the checkout; step 6 says so (D2312).
- **F2 (Missing).** The workflow list, base branch and image all come from the checkout (`reposEnrolmentRow`, `reposViewWorkflowDefs` in `internal/cli/repos_view.go`). No remote reader is used by `repos add`.
- **F3 (Wrong).** `reposEnrolmentImage` writes `repo_images[<key>]` whenever the row has a catalog entry. It reseeds an emptied map (`plan.imageSeeded`, `enrolImageMap`) and its entry is then missing from the catalog build's Dockerfile source (#5650). A switched workflow reads `workflow_images` (`internal/cli/project_job.go:487`); `repo_images` only serves one the map does not name (`:495`).
- **F4 (Wrong).** The enrolment door (`project repos add`, `project_enroll_converge.go:1181`) skips what `update`'s run does before it plans. `createDefaultProfiles` (`init_policy_migrate.go:2595`) and `migrateJobModelImages` (`update_job_model_migrate.go:108`) return at once unless the door is `update`, so no default profile, catalog entry or job-model mapping is written, and `makeOnboardingRepoEntry` (`init_stages.go:~638`) is not called. The Installation stage plans from a document that differs from `update`'s, the likely cause of the 30 resources and of the 20 deletes at the next update. UNVERIFIED: see below.
- **F5 (Missing).** The anchor step needs the checkout (`reposEnrolmentAnchor`). Without one there is nowhere to write it.
- **F6 (Wrong).** The help text and the refusal say the checkout is where the repository's root is deployed. That is true only for an own-root repository.
- **F7 (Missing).** No test says "`update` after `repos add` plans no delete" for a shared-job project.

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D4270 | How is a shared-job repository's `fugaro.yaml` read without a checkout? | The read `update` makes of every enrolled repository, at the base branch on the remote | The `run --repo` credentials-service read only | **Same read as update**, 2026-12-15, owner (recommended) |
| D4271 | What does `repos add` write about the image? | `workflow_images`, one key per workflow; never create or refill `repo_images` | Write neither, leave it to `update` | **`workflow_images` only**, 2026-12-15, owner (recommended) |
| D4272 | What does the enrolment's apply converge? | `update`'s own preamble (profile jobs, job-model migration), so `update` after `add` deletes nothing | Drop the Installation stage and tell the person to run `update` | **Update's own preamble**, 2026-12-15, owner (recommended) |
| D4273 | No checkout and the anchor line is missing? | Print the line to commit, enrol anyway | Refuse until run from a checkout | **Print the line**, 2026-12-15, owner (recommended) |

Resolutions, no question needed:
- A repository that keeps its own root still needs its checkout, and the refusal stays for it (F1, F6).
- `--allow-list-only` stays as it is.
- Nothing here changes a wire or JSON shape: `workflow_images` and `repo_images` keep their meaning.

## Open tensions and open items

- What the add door may write under D4272: default profiles, the default catalog entry and the job-model mapping all go to this machine's config and publish. T3 settles it with the smallest set that makes `update` after `add` plan no delete, and reports the rest.

## UNVERIFIED

- The reader `fugaro update` uses for an enrolled repository's `fugaro.yaml`. No remote reader of `fugaro.yaml` was found in `internal/cli`: there is `checkoutConfig` (`cloud.go:1013`) and the stored-workflows fallback in `reposViewWorkflowDefs` (`repos_view.go:690`). T1 begins with a spike that names it or builds one, and stops for the owner if that needs a new token path.
- F4's cause. The differences are read in the code; that they explain the 30 resources was not run. T3 starts from a failing test.
- That the 20 deletes at update are exactly the legacy per-account jobs (`fugaro-p-standard-<provider>[-<account>]-<hash>`): taken from the issue.
