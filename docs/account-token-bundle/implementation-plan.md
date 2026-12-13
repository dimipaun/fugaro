# Implementation plan: account tokens reach the credentials bundle

Builds `spec.md` (issue #5285) as amended by `reconciliation.md`. Nothing is implemented. **No task is approved**: each needs the owner's explicit go. The plan is shaped by these answers: D4150 (the update copies a token only where the bundle has none, and warns about the rest), D4151 (`accounts add` writes the bundle too), D4152 (the service warns about and drops a member the bundle does not hold, and only an empty pool refuses, still as `state_unavailable`) and D4153 (`accounts ls`, doctor and repos status report it).

## Conventions

- `CLAUDE.md` and `.claude/rules/credentials-service.md` (for `internal/credsvc/**`) and `.claude/rules/tests.md` apply.
- Every new or changed test file in `internal/cli` carries its `//fugaro:labels` line. A new source file must match a label-map pattern (`update*`, `accounts*`, `creds*`, `doctor*` already exist in `docs/test-labels/map.json`).
- Always: targeted tests named in the task, `go build ./... && gofmt -l . && go vet ./...` clean, and `go test ./internal/cli/ -run Docs` for any doc touched.
- Ask first: a new halt reason, wire field or `Tried` reason (D4152 rules all three out).
- Never: a secret-shaped literal in a test (use `internal/gcpfake` and obvious fakes), a value in any line or log, a prompt (the no-prompt policy), a live cloud action by an agent, or an edit to `.github/workflows/`.
- Every warning a person reads stays under about 140 characters. The long `gcloud … | fugaro creds set …` line goes in the update log and in doctor (R4).

## Global constraints and review focus

- A copy never overwrites an entry the bundle holds (D4150). A1 pins it with a test whose bundle already holds a different value.
- No new reader of bundle values runs in an agent session or run process (R2). A1 inherits `providerKeyOwnerOnly` and `bundleOwnerProbe`. B0 keeps the `readCredentialsBundle` fences, and R1, D1 and P1 read only through B0.
- An unreadable bundle is "unknown", never "absent" (R2). R1 and D1 each pin it.
- No wire or halt change in the service (D4152). S1's test asserts that the refusal body for an empty pool is byte for byte today's.
- Runs in flight are untouched: the copy adds an entry and changes no record a run holds.

## Slices and tasks

### Slice A: the update and `accounts add` write the bundle

#### A1: the owner's update copies each account's token the bundle lacks
- Acceptance:
  - The `credentials-copy` stage reads each Claude account the local config names: aliases resolved once each (R1), and the default account under bare `claude-oauth-token`. Where the bundle holds no entry `claude-oauth-token-<account>` and the account's project container has an enabled version, the stage writes that value into the bundle.
  - An entry the bundle already holds is never replaced, whatever the container holds.
  - The account list is its own source. `copySources` is unchanged, so `update_delete_keys.go` is unaffected (F3).
  - In an agent session, a run process, or for an operator who is not an owner, the stage copies nothing, as it does today for keys. For each account still absent it prints one warning: `<account>: its token is not in the credentials bundle; fugaro doctor prints the fix`. The update log carries the full `gcloud secrets versions access latest --secret <container> | fugaro creds set claude-oauth-token-<account>` line.
  - An account with no container and no entry gets the same warning, without the `gcloud` half.
  - The `idle()` summary counts copied accounts.
  - The stale comments go: the D3015 lines in `update_keys.go` (F1), and the D3604 sentence on `createDefaultProfiles`'s call to `jobModelSwitch` (F2).
  - `docs/credentials-service/default-on.md`'s sentence on the gap now says the update copies the token.
  - An installation at 0.39 whose account token is only in its container converges on one update.
- Files: `internal/cli/update_keys.go`, `internal/cli/update_keys_accounts.go` (new), `internal/cli/update_keys_accounts_test.go` (new), `internal/cli/init_policy_migrate.go`, `docs/credentials-service/default-on.md`.
- Interfaces: consumes `copyContainerNewest`, `providerKeyOwnerOnly`, `bundleOwnerProbe`, `config.ClaudeAccountSecret`, `gcp.ProjectSecretID`, `localcfg.Config.ResolveAccount`. Produces nothing other tasks call.
- Tests: `TestCopyAccountTokenAbsentIsCopied`, `TestCopyAccountTokenBundleWins`, `TestCopyAccountTokenAliasOnce`, `TestCopyAccountTokenDefaultAccount`, `TestCopyAccountTokenAgentSessionWarns`, `TestCopyAccountTokenNoContainerWarns`, `TestCopySourcesExcludesAccounts`.
- Command: `go test ./internal/cli/ -run 'TestCopyAccountToken|TestCopySourcesExcludesAccounts|Docs' -count=1`
- Red step: `TestCopyAccountTokenAbsentIsCopied` fails on main, because the bundle holds no account entry after the stage.
- Depends on: none.
- Commit: `fix(update): copy an account's OAuth token into the credentials bundle when it holds none`
- Reviewer tier: opus with an independent review (credentials).

#### A2: `accounts add` writes a Claude account's token into the bundle
- Acceptance:
  - For a `claude-oauth` account, `fugaro accounts add` writes `claude-oauth-token-<account>` into the bundle where `creds set` would be allowed: the owner's own session, through the same write `credsSet` uses, which adds a version and disables the old one. It keeps writing the project container as today.
  - Where `creds set` is refused, it prints `fugaro creds set claude-oauth-token-<account>` in place of "Nothing else to run".
  - The value is never printed.
- Files: `internal/cli/accounts_add_converge.go`, `internal/cli/accounts_add_converge_test.go`, `internal/cli/creds.go` (only if the write needs exposing as a function).
- Interfaces: consumes the bundle write behind `credsSet` and `credsOwnerOnly`.
- Tests: `TestAccountsAddClaudeOAuthWritesBundle`, `TestAccountsAddClaudeOAuthAgentNamesCredsSet`. The existing "Nothing else to run" tests are updated where they now see the bundle write.
- Command: `go test ./internal/cli/ -run 'TestAccountsAdd' -count=1`
- Red step: `TestAccountsAddClaudeOAuthWritesBundle` fails on main, because the bundle has no entry after the add.
- Depends on: none.
- Commit: `fix(accounts): add writes a Claude account's token into the credentials bundle`
- Reviewer tier: opus with an independent review (credentials).

### Slice B: the service says why

#### S1: the service warns about a pool member the bundle does not hold
- Acceptance:
  - When `poolOfferingOf` drops a member because the bundle holds no entry for it, the service logs one warning naming the account and `fugaro creds set claude-oauth-token-<account>`.
  - It logs at most once per member per loaded bundle, not on every call (R3).
  - The member is still dropped. An emptied pool refuses exactly as today (`state_unavailable`, same body, same empty `tried`; D4152).
  - No value appears in the line.
- Files: `internal/credsvc/pool.go`, `internal/credsvc/pool_test.go`.
- Interfaces: none new; the wire is unchanged.
- Tests: `TestPoolOfferingWarnsAbsentMemberOnce`, `TestPoolOfferingEmptyPoolRefusalUnchanged`.
- Command: `go test ./internal/credsvc/ -run 'TestPoolOffering' -count=1`
- Red step: `TestPoolOfferingWarnsAbsentMemberOnce` fails on main, because no line is logged.
- Depends on: none.
- Commit: `fix(credsvc): warn once about a pool member the bundle does not hold`
- Reviewer tier: opus with an independent review (credentials service).

### Slice C: the reports tell the truth

#### B0: one reader of the bundle's names outside an update
- Acceptance:
  - The fenced read in `(*initRun).readCredentialsBundle` becomes a function that `accounts`, `doctor` and the initRun method all call: names plus whether they were read, the agent-session and run-process refusals, and a warning on an unreadable bundle.
  - The method keeps its memo and its behaviour; existing tests pass unchanged.
- Files: `internal/cli/init_credentials.go`, `internal/cli/creds_bundle_names.go` (new), `internal/cli/creds_bundle_names_test.go` (new).
- Interfaces: produces `credsBundleNames(ctx, lc, terminal bool, warn func(string)) (names map[string]bool, read bool)`.
- Tests: `TestCredsBundleNamesAgentSessionNotRead`, `TestCredsBundleNamesReadsNames`, plus the existing `TestTheRecordFollowsTheRoutingTableChain` and `TestARepositoryWithNoModelMountNeverStopsTheUpdate`.
- Command: `go test ./internal/cli/ -run 'TestCredsBundleNames|TestTheRecordFollowsTheRoutingTableChain|TestARepositoryWithNoModelMountNeverStopsTheUpdate' -count=1`
- Red step: `TestCredsBundleNamesReadsNames` does not compile on main.
- Depends on: none.
- Commit: `refactor(cli): one fenced reader of the credentials bundle's names`
- Reviewer tier: opus (credentials read path).

#### R1: `accounts ls` and `accounts pool ls` show an account not in the bundle
- Acceptance:
  - `accounts ls --json` gives each account's `states.<name>` a new `in_bundle` boolean, and `accounts pool ls --json` gives each member the same field. Both are omitted when the bundle was not read (R2; a new field, so `state` keeps its meaning, F8).
  - The `accounts ls` table shows `not in bundle` beside the state of an absent account.
  - `schemas/accounts-pool-ls.schema.json` gains the optional field.
- Files: `internal/cli/accounts.go`, `internal/cli/accounts_pool.go`, `schemas/accounts-pool-ls.schema.json`, `internal/cli/accounts_test.go`, `internal/cli/accounts_pool_test.go`.
- Interfaces: consumes B0's `credsBundleNames`.
- Tests: `TestAccountsLsInBundleField`, `TestAccountsLsBundleUnreadOmitsField`, `TestAccountsPoolLsInBundleField`.
- Command: `go test ./internal/cli/ -run 'TestAccountsLs|TestAccountsPoolLs' -count=1`
- Red step: `TestAccountsLsInBundleField` fails on main, because there is no field.
- Depends on: B0 (it calls the reader).
- Commit: `feat(accounts): report an account whose token is not in the credentials bundle`
- Reviewer tier: standard.

#### D1: doctor's `account-in-bundle` check
- Acceptance:
  - On an installation with the credentials service, doctor checks every Claude account the local config names against the bundle.
  - An absent account fails, and its fix is the full `gcloud secrets versions access latest --secret <container> | fugaro creds set claude-oauth-token-<account>` line (or the `creds set` alone when no container exists).
  - Where the bundle was not read, the check is unknown and names the person's own `fugaro doctor`.
  - The container checks (`claude-accounts-stored`, `project-account-stored`) are unchanged.
- Files: `internal/cli/doctor.go` (registration only), `internal/cli/doctor_account_bundle.go` (new), `internal/cli/doctor_account_bundle_test.go` (new).
- Interfaces: consumes B0's `credsBundleNames`.
- Tests: `TestDoctorAccountInBundleAbsentFails`, `TestDoctorAccountInBundlePresentPasses`, `TestDoctorAccountInBundleUnread`.
- Command: `go test ./internal/cli/ -run 'TestDoctorAccountInBundle' -count=1`
- Red step: `TestDoctorAccountInBundleAbsentFails` finds no such check on main.
- Depends on: B0 (it calls the reader).
- Commit: `feat(doctor): name an account whose token is not in the credentials bundle`
- Reviewer tier: standard.

#### P1: `credentialsBundleServes` judges accounts, and so does repos status
- Acceptance:
  - `credentialsBundleServes` returns not ready, with a `why` naming the first absent account, when any of its `accounts` is missing from the bundle. Its `record` result is unchanged, so the mounts gate is unaffected (F7).
  - The `credentials-service-ready` row of `fugaro project repos status` says the service does not serve the repository, naming the account and `fugaro doctor`, instead of `the credentials service serves <repo>`.
- Files: `internal/cli/init_credentials.go`, `internal/cli/project_status.go`, `internal/cli/init_credentials_test.go`, `internal/cli/project_status_test.go`.
- Interfaces: reads the names through `readCredentialsBundle`, which B0 refactors.
- Tests: `TestCredentialsBundleServesAccountAbsent`, `TestReposStatusBrokerRowAccountAbsent`, `TestARepositoryWithNoModelMountNeverStopsTheUpdate` (existing, unchanged).
- Command: `go test ./internal/cli/ -run 'TestCredentialsBundleServes|TestReposStatusBrokerRow|TestARepositoryWithNoModelMountNeverStopsTheUpdate' -count=1`
- Red step: `TestCredentialsBundleServesAccountAbsent` fails on main, because the `accounts` argument is ignored.
- Depends on: B0 (one file, `init_credentials.go`).
- Commit: `fix(cli): the credentials service does not serve a repository whose account is not in the bundle`
- Reviewer tier: opus (credentials readiness).

## Parallel execution

Edges kept:
- R1 → B0, D1 → B0: each calls B0's reader. A contract would be the signature plus a stub, nearly the whole of B0, which is a small extraction; breaking the edge is a loss.
- P1 → B0: the same file, `init_credentials.go`.

Edges broken: none (decoupling is on for this repository; no edge passed the test above).

| Level | Tasks |
| --- | --- |
| 1 | A1, A2, S1, B0 |
| 2 | R1, D1, P1 |

Critical path: two tasks. `fugaro plan graph` reads the graph with no refusal and reports 2 levels and the path B0 → D1 (R1 and P1 tie). A1, A2 and S1, which fix the issue's halt, finish at level 1.

Shared files (no level holds two writers of one file):

| File | Tasks |
| --- | --- |
| `internal/cli/init_credentials.go` | B0 (level 1), P1 (level 2) |
| `internal/cli/update_keys.go` | A1 only |
| `internal/cli/accounts_add_converge.go`, `internal/cli/creds.go` | A2 only |
| `internal/cli/accounts.go`, `internal/cli/accounts_pool.go` | R1 only |
| `internal/cli/doctor.go` | D1 only |
| `internal/cli/project_status.go` | P1 only |
| `internal/credsvc/pool.go` | S1 only |

## Checks

From the reserved block (Checks 1190–1199):
- **Check 1190** (owner-run, after the release): the owner needs an installation whose Claude account token is in its project container but not in the bundle. On it, `brew upgrade fugaro && fugaro update` passes when:
  - `fugaro creds ls` lists `claude-oauth-token-<account>`;
  - doctor's `account-in-bundle` check passes;
  - a run's first model call is served.

  It also settles U2. Before the update, `fugaro accounts ls` shows `not in bundle` and doctor names the fix.

## After-deploy steps

None beyond `fugaro update`. The release's `### For operators` says "run `fugaro update`; it copies each Claude account's token into the credentials bundle where the bundle holds none." An agent session's update names the owner's own `fugaro update`.

## Considered and declined

- Holding the job switch until the bundle serves every account: not possible since J5d-a (F2).
- A new `Tried` reason or halt reason naming the missing account: older readers refuse an unknown reason (F6), and D4152 keeps the wire.
- Following newer container versions for account tokens: D4150. A token is rotated with `fugaro creds set` (`docs/credentials-service/runbook.md`).
