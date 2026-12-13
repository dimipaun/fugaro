# Reconciliation: account tokens reach the credentials bundle

Checked against `origin/main` at `7deee01d39` (2026-12-13, after v0.40.0). The bug the issue reports on 0.39.0 is still on that commit. **Where this file disagrees with `spec.md`, this file wins.**

## Assumptions

- A1. "The accounts those jobs draw on" means every Claude account the local config names (`config.ClaudeAccountTokenNames`, aliases resolved by `localcfg.Config.ResolveAccount`), including the default account whose entry is the bare `claude-oauth-token`. Working out which pools a profile job reaches would be a second reading of the routing table for no gain: an account nobody routes to costs one bundle entry.
- A2. The fix ships in the next CLI release and converges an installation at any earlier version, including 0.37 and 0.39.x, with `fugaro update` alone (the CLAUDE.md HARD RULE).
- A3. D3001 and D3006 still stand: only the owner's update copies, in memory on the owner's machine, and nothing is printed or logged with a value in it.

One capability; no capability map.

## What the spec asks, and what the repository already has

| Spec | Repository |
| --- | --- |
| Update copies the token from the account's container | `credentials-copy` (`newCredentialsCopyStage`, `internal/cli/update_keys.go`) copies provider and repository Anthropic keys only. The GitHub App key copy `gitCopyRepoAppKey` (`internal/cli/update_git_copies.go`, D4004) is the pattern: the first value found, and the bundle always wins |
| "The owner's update already reads containers" | Yes: `copyContainerNewest`, behind `providerKeyOwnerOnly` and `bundleOwnerProbe` (`internal/cli/owner_probe.go`) |
| Accounts `ls` reports not servable | `accountsStates` reads RTDB marks only; no bundle read |
| Doctor reports it | `claudeAccountsStoredCheck` and `projectAccountStoredCheck` read container metadata only |
| Repos status reports it | `reposStatusRowBrokerOf` reads only whether `lc.CredentialsService` is set |
| A clear refusal | `no_candidate_credentials` exists (`credsvc.ErrorNoCandidateCredentials`); the chain path never sends it |

## Findings

- **F1 (Wrong about the scope of D3015).** The code comment on `copySources` and in the `update_keys.go` header says account tokens "cannot be" copied because a scalar entry has no marker. Seen alongside the D3015 text in `docs/keys-through-service/reconciliation.md`, D3015 only fixes the entry name: one entry per account. A1, D3001 and R4 of that spec put account tokens in the update's copy. A marker is only needed to follow *newer* container versions (D3014). A copy that writes only an **absent** entry never overwrites a person's value, so it needs no marker. The App-key copy works that way already. `docs/credentials-service/default-on.md` records the gap as known.
- **F2 (Gap).** `jobModelSwitch` (`internal/cli/update_job_model.go`), called from `createDefaultProfiles`, runs before the stage loop and checks nothing about credentials. It cannot be held any more: J5d-a removed the per-account job a withheld mapping fell back to (that file's header). Its caller's comment in `init_policy_migrate.go` still describes the D3604 gate and is stale. So the copy has to come after the switch, in the stage loop. Between the switch and the `credentials-copy` stage, a new launch on an affected installation still halts. That window is short, and the closing warning (D4150) covers a copy that did not happen.
- **F3 (Gap).** `copySources` is also read by `update_delete_keys.go`, which retires copied containers. Adding accounts to `copySources` would put account containers into that path. The account copy must be its own source list. Today the KS15 retirement already deletes a project-wide account container once the bundle holds its name (`copiedModelNames`, `update_retire_copies.go`), so after the copy the container retires on the path that exists. That is today's behaviour, unchanged.
- **F4 (Gap, same root cause).** `fugaro accounts add` for a `claude-oauth` account stores the token only in the project container (`accountsAddStoreSecret` → `secretsSetProjectWide`, `accounts_add_converge.go`), then prints "Nothing else to run: fugaro run --token X is ready." On profile jobs that account is never served. Settled by D4151.
- **F5 (Wrong: "nothing warns").** The service drops a pool member that the bundle does not hold with no trace at all: `poolOfferingOf` (`internal/credsvc/pool.go`) `continue`s and records no tried entry. `planSources` (`chain.go`) skips an empty source, and the walk ends with `creds.ErrNoCredential`. `refuseSelection` (`cascade.go`) sends that as `state_unavailable`, and the gateway (`internal/gateway/service.go`) halts with `budget_unavailable`. This explains the empty `tried=` in the issue.
- **F6 (Rule).** The issue's item 3 asks for a refusal that names the account. A new `Tried.Reason` value would break older readers: `validateTried` (`internal/credsvc/wire.go`) refuses a reason outside the closed set, and both sides run it, so an older gateway would refuse the whole body. That conflicts with "Independent components ignore what they do not know". The gateway also deliberately keeps credential names out of the halt text the agent sees (the comment on `case ErrorNoCandidateCredentials`). D4152 avoids both.
- **F7 (Gap).** `credentialsBundleServes` (`internal/cli/init_credentials.go`) takes an `accounts` argument and ignores it, so `recordCredentialsServiceReady` marks a repository ready with its accounts absent. The mounts gate (`refuseTheMountsDrop`, `update_mounts_gate.go`) uses only its `record` result, so making it judge accounts changes `ready` and `why`, not the gate.
- **F8 (Rule).** `accounts ls --json` carries `states.<name>.state` (`accountState`), whose values are the marks `internal/creds` stores and which the console reads. "Not in the bundle" is not a mark. A new state value would change that field's meaning, so the fact goes in a new field (D4153).
- **F9 (Gap).** Doctor's account checks point at the container fix (`fugaro secrets set claude-oauth-token-<n>`, `fugaro accounts add`), never at `fugaro creds set`. On a profile-job installation that fix no longer serves anything.

## Decisions

| # | Question | Recommendation | Answer (2026-12-13) |
| --- | --- | --- | --- |
| D4150 | How the update puts account tokens into the bundle (F1, F2, F3) | Copy if absent: the owner's update reads each account's container (newest enabled version) and writes `claude-oauth-token-<account>` only where the bundle has no entry, using the same owner gates as `credentials-copy`. Any account still absent afterwards (agent session, operator, empty container) gets one warning line with the exact `gcloud secrets versions access latest --secret <container> \| fugaro creds set claude-oauth-token-<account>`. The switch is not held (F2). Alternatives: warn only (a manual step on every upgrade), or also follow newer versions (needs a marker; could overwrite a person's `creds set`) | **Copy if absent**, as recommended |
| D4151 | `accounts add` for a Claude account (F4) | Where `creds set` is allowed (the owner's own session), also write the bundle entry. Anywhere else, print the `creds set` line instead of "Nothing else to run" | **Write the bundle too**, as recommended |
| D4152 | The service's answer when a pool names accounts the bundle does not hold (F5, F6) | Answer `no_candidate_credentials`, name the absent accounts and the fix only in the logs, and keep the halt reason `budget_unavailable` | **Not the recommendation.** Warn in the service's log about each member the bundle does not hold, and drop it from the pool. Only when the pool is left empty does the service answer, and it keeps `state_unavailable`, as today. No wire, halt-text or halt-reason change. The warning names the account and `fugaro creds set claude-oauth-token-<account>`. The run's halt text stays as the issue quotes it, and doctor and `accounts ls` (D4153) are where the person sees the cause |
| D4153 | Where an account missing from the bundle shows (F7, F8, F9) | `accounts ls` and `accounts pool ls --json` get a new `in_bundle` field, and the table shows "not in bundle". Doctor gets an `account-in-bundle` check with the fix line. `credentialsBundleServes` judges the accounts, so the repos-status row `credentials-service-ready` stops saying "serves" | **ls, doctor, repos status**, as recommended |

Resolutions (one defensible answer):

- R1. The copy covers aliases: it resolves through `ResolveAccount` and copies each underlying account once, as `copiedModelNames` does. The default account's entry is bare `claude-oauth-token`, read from its `project_secrets` container.
- R2. Every new reader of the bundle's names goes through the fences `(*initRun).readCredentialsBundle` already keeps: no read in an agent session or a run process, and a warning instead. When the bundle is not read, `in_bundle` is omitted and doctor reports the account as unknown, never as absent ("Unknown is not older"). This is narrower than `creds ls`, which an agent session may run, and it adds no new reader of values to an agent's process.
- R3. The service's warning (D4152) is logged once per bundle load per absent member, not on every call. The text names no value.
- R4. The full fix line carries a long container ID: the update's warning (D4150) names the account and `fugaro doctor`; the update log and doctor's `account-in-bundle` check print the whole `gcloud … | fugaro creds set …` line, so the warning stays under 140 characters.

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- U1. How long the window in F2 really lasts on an installation (switch to `credentials-copy`). It is a few stages in one process, and it would be settled by timing an update log. It doesn't change the design.
- U2. Whether the project container of a 0.37-era account ever holds a version that `copyContainerNewest` reads differently, such as a disabled latest with an older enabled one. Check 1190 settles it on the owner's installation.
