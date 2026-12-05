# The shared job table forgets what the project dropped

**Owner:** Dimi Paun. **Date:** 2026-12-05. **Fixes:** CR7 of `docs/coupling-rigidity-audit/report.md`.

## 1. Problem

The credentials service admits a shared project job by a row in `credentials_service.shared_job_accounts`: one row per (profile, provider, account), with the repositories that profile serves. `fugaro update` rebuilds the table as the union of the rows already deployed and the rows this machine's config derives (`RefreshCredentialsServiceJobAccounts`, `internal/infra/tfvars.go`). The union is deliberate (D3472): a machine whose config is shorter than a teammate's must not remove the teammate's rows.

A row leaves only through the declared-jobs filter, and that filter runs only once the installation has moved to the job model (`ProjectJobModelSwitchOn`). Until then nothing removes a row. A deleted profile, provider or account stays in the table, and in the service's environment, for the installation's lifetime. A machine-fallback row's repository list can only grow. D3472's promise that "a repository leaves it only through the command that removes it from the project" has no command behind it.

This is not a fence gap: `pairShared` re-checks every call against the published policy (`projectpolicy.Admits`), so a stale row admits nothing the policy refuses. It is state that only grows, and a second, static copy of `allow_repos` that drifts from the live one.

## 2. Goal

A shared row lives exactly as long as the installation still has its job, on every installation, before and after the job model switch.

## 3. Requirements

1. **The installation's record decides, never one machine's config.** A row is removed only when the installation itself no longer has it: its profile is gone from the published policy, or its provider or account is no longer one the published profile names. A shorter local config removes nothing; D3472's first half stays.
2. **Independent of the job model switch.** The removal works with the switch off. With it on, the declared-jobs filter keeps working as today.
3. **No static copy of what the service reads live.** Either the row stops carrying `repos` (the service already reads `allow_repos` from the policy on every call), or it is refreshed from the published policy rather than unioned. The reconciliation picks one; the first is preferred if nothing else reads the list.
4. **Safe with runs in flight** (the update HARD RULE). Removing a row may refuse only a call the service already refuses today. A run on a job whose profile was deleted is already refused at `pairShared`, so dropping its row changes no answer. Anything that would change an answer for a running run is out of scope.
5. **Quiet.** One line in `update`'s output when rows are removed: how many, and the profile names. No prompt, no flag.
6. **Converges.** An installation at the previous release, carrying stale rows, loses them at its next `fugaro update`, with a test.

## 4. Out of scope

- Retiring the stale shared job itself (the Cloud Run job and its service account) with the switch off. That is `docs/job-model`'s retirement path; say in the reconciliation whether it needs the same fix.
- The review table (CR11), unless the same change covers it for free.
- The repository table (CR1, CR3): `docs/credentials-identity-repo`.

## 5. Acceptance

- A hermetic test: an installation with the switch off, a profile deleted from the published policy, then `update`. The row is gone from the tfvars and the service's environment.
- A hermetic test: two machines with different `lc.Profiles`. Neither removes a row the other's still-published profile owns.
- `TestSharedTableUnionsDeployedRows`' "kept WHOLE" case is rewritten to the new rule, and its comment no longer promises a command that does not exist.
- `docs/update-overhaul/reconciliation.md` D3472 gets a one-line amendment naming this spec.

## 6. Open questions

1. Is the published policy always readable at the refresh? If not, the refresh keeps every row (fail safe toward admitting what the policy decides anyway) and says so in one line.
2. Does anything besides the service read a shared row's `repos`?
