# The shared job table forgets what the project dropped: reconciliation

Checked against `origin/main` at `31146c3ab` on 2026-12-05, amended after review rounds 1 to 3. **Where this disagrees with [spec.md](spec.md), this wins.**

## Assumptions

- **A1 (amended after review).** "The installation's record" (requirement 1) cannot be the published policy (F3). The nearest record is the document the update's retirement already decides from: this machine's tfvars as `update` composes them (`prepare`, `internal/cli/init.go`), from its own `lc.Profiles` plus every carry. A row follows that document because the job does.
- **A2.** One capability: the scope check found nothing to split.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| Removing a row when its job is gone | The declared-jobs filter in `infra.RefreshCredentialsServiceJobAccounts` (J5b), for the shared and review tables. It runs only when `infra.ProjectJobModelSwitchOn` is true |
| Retiring a dropped profile's job | `internal/cli/update_retire_jobs.go` (issue #3686). On the update and account-switch doors it retires every shared job the document no longer declares, **with or without the switch**, except under `--plan-only` or a gated agent session |
| Keeping a job a run is on | The retirement's in-flight check: a kept project job leaves the state whole and keeps running unmanaged until a later update deletes it (a kept profile job is still carried back, `carryKeptProfileJobs`) |
| The live check | `credsvc.(*Server).pairShared` reads `projectpolicy.Admits` for every shared-class route on the installation scope: git, secrets, storage and model. The ticket route does not (F9) |

## Findings

- **F1 (Exists).** The removal exists: the J5b filter, gated on the job model switch.
- **F2 (Gap, the real defect).** With the switch off, the update's retirement deletes a shared job the document stopped declaring (`ProjectJobRetirements` runs after the switch check whatever its answer), but `forgetRetiredJobAccounts` returns early and the refresh only unions. The job and its service account go; the row stays.
- **F3 (Wrong, requirement 1).** A rule read from the published policy could drop a row whose job the retirement kept for a run in flight, or keep one whose job it deleted. The row must follow the same document as the job.
- **F4 (Rule, requirement 3).** `pairShared` requires both the row's `repos` and the live policy. Asked as D3780.
- **F5 (Exists, CR11).** The review table goes through the same filter on the `project_review_jobs` axis, so the change covers CR11.
- **F6 (Gap, requirement 6).** No test asserts a row's fate with the switch off; `TestSharedTableUnionsDeployedRows` pins the opposite for the refresh, and its comment promises a removal command that does not exist.
- **F7 (Wrong, found in review).** The refresh in `writeCarriedCredentials` (`internal/cli/init_stages.go`) runs in `ensureCredentialsService`, **before** `install` composes this run's `project_jobs`; it judges against the previous run's document (`recordedCredentialsImage`, `wd.PrevVars`). Filtering there would drop the row of a job this run newly declares, and on every door that does not retire (`accounts add`, `accounts alias`, `accounts rm`, setup, `models add`, `image add`/`rm`, apply) nothing would put it back: `pairShared` would refuse a live job until the next update. **The filter must run only after the document is composed, in `forgetRetiredJobAccounts`.** The same reason puts the notice there: that is where a retired job's row drops.
- **F8 (Rule, D3472).** D3472's "no machine's shorter list removes a row" holds for the prepare-time refresh, which stays a union. On the retiring doors the row now follows the retirement, which already acts on this machine's composed document. Whether a machine with fewer profiles can retire a teammate's job is the retirement's question, older than this spec (U2).
- **F9 (Wrong, found in review).** `repos` has a second reader. `credsvc.(*Server).ticketAccountAdmitted` admits a ticket ask when a shared row's address matches and `row.Repos` contains the repository, **before and without** any policy read. So a stale row, or a machine-fallback list that only grows (`unionSharedRepos`), can get a run identity issued for a repository the policy no longer admits on that profile. Spec §1's "a stale row admits nothing the policy refuses" is false for this route. The reach is nil, though: the identity is signed at the claim, and every credential call the run then makes is a shared-class route `pairShared` refuses. The route reads the list alone on purpose: its older arms are decided before the policy is read, so a launch that works today is never refused when the node cannot be read (`TestOldAccountsUnchanged`).

## Resolutions

- **R1 (F1, F2, F7).** `forgetRetiredJobAccounts` holds the shared and review tables to the composed document's declared jobs with the switch off too. The prepare-time refresh stays a union, so a newly declared job's row is never dropped. The per-repository `job_accounts` rule is unchanged.
- **R2 (F7, requirement 5).** The notice is printed by `forgetRetiredJobAccounts`: one line, how many rows dropped and their profiles. No prompt, no flag.
- **R3 (requirement 4).** A job a run is on is carried back before `forgetRetiredJobAccounts` runs, so it stays declared and keeps its row. A door test pins it. When the carry fails ("this machine's record does not name it"), the row drops but the plan refuses the job's delete (`RefuseProjectJobDeletes`), so nothing is applied until the job retires; the switch-on path behaves the same way.
- **R4 (F5).** CR11 is in scope.
- **R5 (spec open question 1).** Moot: the rule reads the composed document, not the published policy.
- **R6 (spec open question 2).** `repos` is read by `pairShared` and by `ticketAccountAdmitted` (F9); see D3780 and D3781.
- **R7 (spec §5).** Hermetic tests assert the tfvars document; the service's environment is rendered from it by the module and is not asserted separately.
- **R8 (requirement 6).** Like the job retirement, the drop happens only on an update or account switch in the owner's terminal: not under `--plan-only`, and not in a gated agent session. Stale rows stay until such an update.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3780 | Should a shared row stop carrying `repos` (spec requirement 3)? | Keep it | **Keep the list** (2026-12-05, as recommended). **Amended after review:** the answer stood on "the live policy bounds it", which F9 showed false for issuing a ticket; the owner confirmed keeping the list on that fact (2026-12-05). |
| D3781 | How to handle F9, the ticket route admitting on the row's list alone? | Route it privately as a possible vulnerability | First answer: **fix it in this plan** (2026-12-05, not the recommendation). **Amended after review:** round 2 traced the reach to nil (F9) and found the fix breaks a pinned rule; the owner then chose **no change, recorded openly** (2026-12-05). No task |
| D3782 | Spec requirement 1 says a shorter local config removes nothing; the plan drops a row when this machine's composed document stops declaring its job. Accept? | Accept: the row goes exactly when the retirement deletes the job | **Row follows the job** (2026-12-05, as recommended). Whether one machine may retire a teammate's job stays U2 |

## Considered and declined

- **Refreshing a fallback row's `repos` from the published policy instead of the union** (spec requirement 3's second option). The union exists so that a machine whose config lacks a teammate's repository does not narrow a row and refuse its runs (Check 580's 403). `pairShared` checks the live policy on every credential call, so the union widens nothing a run can use.
- **The spec's two-machines acceptance test** (§5). By D3782 the row follows the retirement; the two-machine question belongs to the retirement (U2), not to the row.
- **Rewriting `TestSharedTableUnionsDeployedRows`' "kept WHOLE" case** (§5). The prepare-time refresh stays a union (F7), so the case stays true; T1 corrects only its comment.
- **A credentials-service change to the ticket route** (D3781 as amended).

## Open tensions

None.

## Open items

- **O1.** Retiring a stale job with the switch off is already done (F2); spec §4's first out-of-scope item needs no work.

## UNVERIFIED

- **U1.** That the composed document at `forgetRetiredJobAccounts` declares every job this run keeps, on both retiring doors. T2's door tests settle it.
- **U2.** Whether `lc.Profiles` can differ between two machines of one installation, so that one machine's update retires a teammate's shared job. Out of scope; the `docs/job-model` owners can settle it.
