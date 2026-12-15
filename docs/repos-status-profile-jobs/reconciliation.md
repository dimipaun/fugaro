# Reconciliation: repos status job-and-grant on profile jobs

Checked against `origin/main` at fd0be2f91e, 2026-12-15; amended 2026-12-16 (D4233). Wins over [spec.md](spec.md) where they differ.

## Assumptions

- A1. "Profile jobs" is the only job model: `launchProjectJobFor` refuses a launch that resolves to no profile job (`noProfileJobRefusal`, J5d-a), so no per-repository job is ever launched.
- A2. The row's other outcomes (warning when a read fails, the no-credentials-service pass) stay as they are.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Wrong | `reposStatusRowJobGrantOf` (`internal/cli/project_status.go`) looks for a listed job whose `gcp.LabelRepo` label is the repository's slug. A profile job (`internal/infra/profilejobs.go`) carries no repository label, so the row fails for every repository. | Replace the lookup. |
| F2 | Wrong | The failure text blames "a secret with no enabled version" and tells the user to run `update` and store the credential. Neither applies to a profile job; the fix changes nothing. | New problem and fix lines. |
| F3 | Exists | The grant half is already right: it reads the one shared account, `identitywire.ProfileJobAccount`, through `invokerGranted` over `runInvokeRoles`, as `doctor` does (`TestReposStatusJobGrantNamesTheSharedJobAccount`). The issue's "its account holds run.invoker" needs no change. | Keep it. |
| F4 | Exists | The launch computes the job in `launchProjectJobFor` (`internal/cli/project_job.go`): the workflow's `job_profile`, else `runner.ProjectJobDefaultProfile(policy, provider)`; the entry from the published `policy.WorkflowImages[projectpolicy.WorkflowImageKey(...)]`; the name from `gcp.ProfileJobName(profile, entry)`. The row has none of this. `reposViewWorkflow.Entry` is the local catalog resolver's answer (`catalog.JobImage`), a different source from the published mapping, so the row must not reuse it. | One resolution both call (D4231), over the published policy. |
| F5 | Gap | A workflow with no `WorkflowImages` key is not refused by that alone: it runs on `config.DefaultCatalogEntry` when `workflowRunsTheBaseJobImage`, and is refused (`noDefaultJobImageRefusal`) otherwise. A workflow naming its own image or dockerfile is refused until `update` maps it. The base fallback is the common case after migration. It is today's rule: enrolment T6 replaces it (D4233), and T1 builds on the rule T6 delivers, so the unmapped case is whatever the shared resolution then answers. | The shared resolution carries the fallback and both refusals; the row passes for the fallback. |
| F8 | Gap | The launch reads `job_profile` from the repository's `fugaro.yaml` at the launch's ref. `reposViewWorkflowDefs` reads the local checkout, or only workflow names from the local config with an empty `config.Workflow{}`, which loses `job_profile`; a repository not on this machine has no workflows at all. | With no readable document the row cannot resolve and says so (R2): a warning, never a pass over zero workflows. |
| F9 | Gap | The launch also refuses on profile admission (`profileAdmissionRefusal`), a provider/`sharedJobProvider` mismatch and an undefined profile. | The row mirrors the profile-undefined and provider mismatch refusals through the shared resolution; no status row checks admission today, and this row leaves it out on purpose: it asks whether the job exists, not whether the repository may use it. |
| F6 | Gap | A repository has several workflows, each possibly on its own job. | D4230. |
| F7 | Gap | The existing test seeds a job labelled with the slug, so it passes today and would hide the fix. | Reseed with `fugaro-p-<profile>-<entry>` (D4232). |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4230 | Which workflows' jobs must be deployed? | Every one; the row names the missing ones. | Every workflow's job, 2026-12-15 (recommended). |
| D4231 | Resolve the job twice (copy the launch's logic) or once? | One pure function the launch and the row both call, so they cannot disagree (the rule `TestLauncherRunnerInfraAgree` already pins for launcher, runner and infra). | Resolution, not asked: one defensible answer. |
| D4233 | Order against the enrolment plan's T6 (`docs/enrolment-after-0-41-0`), which deletes `workflowRunsTheBaseJobImage` and resolves an unmapped workflow through `catalog.JobImage`? | T1 after T6, on its resolution. | T1 after enrolment T6, 2026-12-16 (recommended). |
| D4232 | Keep the repo-label lookup for unswitched projects? | Drop it: no launch accepts such a project (A1). | Drop it, 2026-12-15 (recommended). |

## Resolutions

- R1. Per workflow, the row resolves `(profile, entry)` as the launch does and looks for `gcp.ProfileJobName(profile, entry)` among the listed jobs, comparing the last path segment of the job's resource name.
- R2. A repository whose policy or `fugaro.yaml` cannot be read, or that has no workflow to read (F8), is a warning saying which read, never a pass or a failure. A workflow the launch refuses (F5, F9) fails with that refusal's sentence, shortened.
- R3. Missing job: problem names the job and the workflows; fix is `fugaro update`. No mention of secrets.
- R4. The grant half and the "no credentials service" pass stay (F3).
- R5. No wire change: `repos status --json` keeps its fields; a new optional `profile` on a workflow of `repos ls --json` is allowed only if D4231's function needs it, and is additive.
- R3a. `reposViewWorkflowDefs` returns names with an empty `config.Workflow{}` when it has no checkout and full definitions when it has one; T1 makes it say which (a returned flag), so names alone are a warning (R2, F8).
- R4a. The pass text names every deployed job, not "its job".
- R6. No operator step: a read-only row. The release note is one bullet in the next release's notes file, whose version the task takes from the notes folder.

## Open tensions and items

None.

## UNVERIFIED

- U1. Whether the repos view keeps the decoded published policy (F4), or the status reads must fetch it. The task settles it from `internal/cli/repos_view.go`; either way one read per command.
- U2. Whether the shared resolution can take the policy and the workflow document as arguments, leaving the launch's I/O (policy read, auth, account axis) where it is. The task settles it.
