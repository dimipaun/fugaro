# Reconciliation: repos status job-and-grant on profile jobs

Checked against `origin/main` at fd0be2f91e, 2026-12-15. Wins over [spec.md](spec.md) where they differ.

## Assumptions

- A1. "Profile jobs" is the only job model: `launchProjectJobFor` refuses a launch that resolves to no profile job (`noProfileJobRefusal`, J5d-a), so no per-repository job is ever launched.
- A2. The row's other outcomes (warning when a read fails, the no-credentials-service pass) stay as they are.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Wrong | `reposStatusRowJobGrantOf` (`internal/cli/project_status.go`) looks for a listed job whose `gcp.LabelRepo` label is the repository's slug. A profile job (`internal/infra/profilejobs.go`) carries no repository label, so the row fails for every repository. | Replace the lookup. |
| F2 | Wrong | The failure text blames "a secret with no enabled version" and tells the user to run `update` and store the credential. Neither applies to a profile job; the fix changes nothing. | New problem and fix lines. |
| F3 | Exists | The grant half is already right: it reads the one shared account, `identitywire.ProfileJobAccount`, through `invokerGranted` over `runInvokeRoles`, as `doctor` does (`TestReposStatusJobGrantNamesTheSharedJobAccount`). The issue's "its account holds run.invoker" needs no change. | Keep it. |
| F4 | Exists | The launch computes the job in `launchProjectJobFor` (`internal/cli/project_job.go`): the workflow's `job_profile`, else `runner.ProjectJobDefaultProfile(policy, provider)`; the entry from `policy.WorkflowImages[projectpolicy.WorkflowImageKey(...)]`; the name from `gcp.ProfileJobName(profile, entry)`. The row has none of this. `reposViewWorkflow` carries the entry but not the profile. | One resolution both call (D4231). |
| F5 | Gap | A workflow with no `WorkflowImages` mapping has no profile job: the launch is refused. The row must say that, not "no job". | Own failure line naming the migration (`fugaro update`). |
| F6 | Gap | A repository has several workflows, each possibly on its own job. | D4230. |
| F7 | Gap | The existing test seeds a job labelled with the slug, so it passes today and would hide the fix. | Reseed with `fugaro-p-<profile>-<entry>` (D4232). |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4230 | Which workflows' jobs must be deployed? | Every one; the row names the missing ones. | Every workflow's job, 2026-12-15 (recommended). |
| D4231 | Resolve the job twice (copy the launch's logic) or once? | One pure function the launch and the row both call, so they cannot disagree (the rule `TestLauncherRunnerInfraAgree` already pins for launcher, runner and infra). | Resolution, not asked: one defensible answer. |
| D4232 | Keep the repo-label lookup for unswitched projects? | Drop it: no launch accepts such a project (A1). | Drop it, 2026-12-15 (recommended). |

## Resolutions

- R1. Per workflow, the row resolves `(profile, entry)` as the launch does and looks for `gcp.ProfileJobName(profile, entry)` among the listed jobs, comparing the last path segment of the job's resource name.
- R2. A workflow whose job cannot be resolved because a read failed (policy, document) is a warning, never a failure. One with no mapping (F5) fails with the launch's own refusal sentence, shortened.
- R3. Missing job: problem names the job and the workflows; fix is `fugaro update`. No mention of secrets.
- R4. The grant half and the "no credentials service" pass stay (F3).
- R5. No wire change: `repos status --json` keeps its fields; a new optional `profile` on a workflow of `repos ls --json` is allowed only if D4231's function needs it, and is additive.
- R6. No operator step: a read-only row. The release note is one line under Fixed.

## Open tensions and items

None.

## UNVERIFIED

- U1. Whether the repos view keeps the decoded policy the resolution needs, or the status reads must fetch it. The task settles it from `internal/cli/repos_view.go`; either way one read per command.
