# The shared job table forgets what the project dropped: reconciliation

Checked against `origin/main` at `31146c3ab` on 2026-12-05. **Where this disagrees with [spec.md](spec.md), this wins.**

## Assumptions

- **A1.** "The installation's record" (requirement 1) means the installation's own tfvars document, the one `fugaro update` plans from. Its `project_jobs` and `project_review_jobs` keys name the shared jobs the installation still has, carries included.
- **A2.** One capability: the scope check found nothing to split.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| Removing a row when its job is gone | The declared-jobs filter in `infra.RefreshCredentialsServiceJobAccounts` (J5b), for the shared and review tables. It runs only when `infra.ProjectJobModelSwitchOn` is true |
| Retiring a dropped profile's job | `internal/cli/update_retire_jobs.go` (issue #3686). It retires every shared job the document no longer declares, **with or without the switch** |
| Keeping a job a run is on | The retirement's in-flight check and carry (`carryKeptProjectJobs`): a kept job stays declared, so its row would stay too |
| The live check | `credsvc.(*Server).pairShared` reads `projectpolicy.Admits` on every call |

## Findings

- **F1 (Exists).** The removal the spec asks for already exists. It is the J5b filter, gated on the job model switch. The spec's "no command removes a row" is true only because of that gate.
- **F2 (Gap, the real defect).** With the switch off, `update` already retires the shared job of a triple the config stopped declaring (`ProjectJobRetirements`, called before the switch check matters). But `forgetRetiredJobAccounts` returns early when the switch is off, and the refresh only unions. So the job is deleted and its row stays: the table admits an account whose job is gone. CR7's "the table only grows" is this.
- **F3 (Wrong, requirement 1).** The spec has the published policy decide. The retirement decides from the tfvars document (A1), so a rule read from the policy could drop a row whose job the retirement kept for a run in flight, or keep one whose job it deleted. The row must follow the job: the same document, the same declared set.
- **F4 (Rule, requirement 3).** `pairShared` requires both the row's `repos` and the live policy to admit a repository, and its comment says both gates are needed. Dropping `repos` changes the service, the module variable and a wire format. Asked as D3760.
- **F5 (Exists, CR11).** The review table is filtered by the same code on the `project_review_jobs` axis, so the change covers CR11 for free.
- **F6 (Gap, requirement 6).** No test today asserts a row's fate with the switch off. `TestSharedTableUnionsDeployedRows` pins the opposite: "a row for a profile the config no longer names at all is kept WHOLE". It is rewritten, not deleted.
- **F7 (Gap, requirement 5).** The refresh runs in every door through `writeCarriedCredentials` (`internal/cli/init_stages.go`), not only in `update`. That is where a row first drops, so the one-line notice belongs there.
- **F8 (Rule, D3472).** D3472's first half (no machine's shorter list removes a row) is narrowed, not broken: a row goes only when the same run's document stops declaring its job, which is when the retirement deletes the job anyway. Whether a machine with fewer profiles can retire a teammate's job is the retirement's question, older than this spec (U2).

## Resolutions

- **R1 (F1, F2, F3).** Apply the declared-jobs filter to the shared and review tables whether or not the switch is on. A row lives exactly as long as the document declares its job. The per-repository `job_accounts` table is unchanged: its rows are dropped by the root's own retirement (J5c).
- **R2 (F2).** `forgetRetiredJobAccounts` runs with the switch off too, so the rows of jobs this run retired go in the same run.
- **R3 (F7, requirement 5).** `writeCarriedCredentials` prints one line when rows drop: how many, and the profiles. No prompt, no flag.
- **R4 (requirement 4).** Safe with runs in flight by construction: a job a run is on is carried back into the document, so it stays declared and its row stays. A test pins it.
- **R5 (F5).** CR11 is in scope.
- **R6 (spec open question 1).** Moot: the rule reads the document, not the published policy.
- **R7 (spec open question 2).** `repos` is read only by the credentials service (`pairShared`, its first gate); see D3760.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3760 | Should a shared row stop carrying `repos` (spec requirement 3)? | Keep it: the two-gate design is deliberate, and dropping it is a credentials and wire-format change | **Keep the list** (2026-12-05, as recommended). The machine-fallback union stays; the live policy bounds it |

## Open tensions

None.

## Open items

- **O1.** Retiring a stale job with the switch off is already done (F2), so spec §4's first out-of-scope item needs no work.

## UNVERIFIED

- **U1.** That every door calling `writeCarriedCredentials` (setup, update, onboarding, the account switch) composes `project_jobs` and `project_review_jobs` in full before the refresh. With the switch on the filter already runs in all of them, which suggests yes. T2's door test settles it.
- **U2.** Whether `lc.Profiles` can differ between two machines of one installation, so that one machine's update retires a teammate's shared job. Out of scope: this spec only makes the row follow the job. The `docs/job-model` owners can settle it.
