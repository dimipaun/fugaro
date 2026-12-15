# repos status: job-and-grant fails every repository on a project with profile jobs

Owner: Dimi Paun. Issue #5529, as written.

**0.41.0, `fugaro project repos status <repo>` on a project whose launches run on profile jobs.** Every enrolled repository fails the `job-and-grant` row, including ones whose runs succeed:

```
job-and-grant: bitbucket/<ws>/<repo> has no job in us-east5: the readiness gate plans none for a workflow mounting a secret with no enabled version, so an enrolment can look complete and a launch still be refused
fugaro: a repository's enrolment has a failing row; see above
```

`reposStatusRowJobGrantOf` (`internal/cli/project_status.go`) looks for a job labelled with the repository's slug. After the job switch (`job switch: launches move to the profile jobs`), `update` deletes the per-repository jobs, and only `fugaro-p-<profile>-<entry>-…` jobs remain. None carries a repository label, so the row can never pass. Its cause (a secret with no enabled version) and its fix (`fugaro update` in the checkout) are both wrong here; following the fix changes nothing.

Because `status` exits non-zero on this row, it can't be used to confirm an enrolment.

**Ask:** on a project with profile jobs, the row checks the job a launch of this repository would land on. That is the profile job for the repository's profile and its workflow's catalog entry (`gcp.ProfileJobName`, as `project_job.go` resolves it). It passes when that job is deployed and its account holds `run.invoker` on the credentials service.

