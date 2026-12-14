# Implementation plan: account tokens reach the credentials bundle

Builds `spec.md` (issue #5285) as amended by `reconciliation.md`. Nothing is implemented. **No task is approved**: each needs the owner's explicit go. The plan is shaped by these answers: D4150 (the update copies a token only where the bundle has none, and warns about the rest), D4151 (`accounts add` writes the bundle too), D4152 (the service warns about and drops a member the bundle does not hold, and only an empty pool refuses, still as `state_unavailable`) D4153 (`accounts ls`, doctor and repos status report it) and D4154 as amended after round 2 (doctor and `accounts ls` read the bundle by default anywhere except an agent session, a run process or http2debug, the console included). Review round 1 reshaped B0 into H1, rewrote P1 and added K1; round 2 fixed P1's read, A2's branches and K1's scope.

## Conventions

- `CLAUDE.md` and `.claude/rules/credentials-service.md` (for `internal/credsvc/**`) and `.claude/rules/tests.md` apply.
- Every new or changed test file in `internal/cli` carries its `//fugaro:labels` line. A new source file must match a label-map pattern (`update*`, `accounts*`, `creds*`, `doctor*` already exist in `docs/test-labels/map.json`).
- Always: targeted tests named in the task, `go build ./... && gofmt -l . && go vet ./...` clean, and `go test ./internal/cli/ -run Docs` for any doc touched.
- Ask first: a new halt reason, wire field or `Tried` reason (D4152 rules all three out).
- Never: a secret-shaped literal in a test (use `internal/gcpfake` and obvious fakes), a value in any line or log, a prompt (the no-prompt policy), a live cloud action by an agent, or an edit to `.github/workflows/`.
- Every warning a person reads stays under about 140 characters. The long `gcloud … | fugaro creds set …` line goes in the update log and in doctor (R4).

## Global constraints and review focus

- A copy never overwrites an entry the bundle holds (D4150). A1 pins it with a test whose bundle already holds a different value.
- No new reader of bundle values runs in an agent session or run process (R2). A1 inherits `providerKeyOwnerOnly` and `bundleOwnerProbe`. R1, R2, D1 and P1 read only through `readCredentialsBundle`, which H1 fences against http2debug too.
- An unreadable bundle is "unknown", never "absent" (R2). R1, R2 and D1 each pin it.
- No wire or halt change in the service (D4152). S1's test asserts that the refusal body for an empty pool is byte for byte today's.
- Runs in flight are untouched: the copy adds an entry and changes no record a run holds.

## Slices and tasks

### Slice A: the update and `accounts add` write the bundle

#### A1: the owner's update copies each account's token the bundle lacks
- Acceptance:
  - The `credentials-copy` stage takes each key of the local config's `ClaudeAccounts`, and the default account where `lc.RunsOnDefaultClaudeAccount()` (R1). Where the bundle holds no `config.ClaudeAccountSecret(name)` entry and the account's project-wide container's latest version is enabled (F12), it adds that value to the bundle.
  - The account rows go into the same document write as the key rows (`copyPlan.document` → `bundleAddVerified` with `p.before`; F11).
  - An entry the bundle already holds is never replaced.
  - A repository-scoped `claude-oauth-token` is never copied.
  - The account list is its own source. `copySources` is unchanged, so `update_delete_keys.go` is unaffected (F3).
  - The `len(pairs) == 0` early return no longer skips the accounts (F11).
  - In an agent session, a run process or a non-owner's update, nothing is read. It prints one line, `account tokens were not checked; your own fugaro update copies them` (R6).
  - In the owner's update, each account still absent gets one warning: `<account>: its token is not in the credentials bundle; fugaro doctor prints the fix`. The update log carries the full `gcloud … | fugaro creds set claude-oauth-token-<account>` line (R4).
  - The `idle()` summary counts copied accounts.
  - The stale D3015 comments in `update_keys.go` (F1) and the D3604 sentence at `createDefaultProfiles`' call to `jobModelSwitch` (F2) go.
  - `docs/credentials-service/default-on.md`'s gap sentence now says the update copies the token.
  - An installation at 0.39 whose account token is only in its container converges on one update.
- Files: `internal/cli/update_keys.go`, `internal/cli/update_keys_accounts.go` (new), `internal/cli/update_keys_accounts_test.go` (new), `internal/cli/init_policy_migrate.go`, `docs/credentials-service/default-on.md`.
- Interfaces: consumes `copyContainerNewest`, `providerKeyOwnerOnly`, `bundleOwnerProbe`, `config.ClaudeAccountSecret`, `gcp.ProjectSecretID`, `localcfg.Config.RunsOnDefaultClaudeAccount`.
- Tests: `TestCopyAccountTokenAbsentIsCopied`, `TestCopyAccountTokenBundleWins`, `TestCopyAccountTokenOneDocumentWrite`, `TestCopyAccountTokenNoKeysStillCopies`, `TestCopyAccountTokenDefaultOnlyWhenRunsOnIt`, `TestCopyAccountTokenDisabledLatestIsAbsent`, `TestCopyAccountTokenAgentSessionOneLine`, `TestCopySourcesExcludesAccounts`.
- Command: `go test ./internal/cli/ -run 'TestCopyAccountToken|TestCopySourcesExcludesAccounts|Docs' -count=1`
- Red step: `TestCopyAccountTokenAbsentIsCopied` fails on main, because the bundle holds no account entry after the stage.
- Depends on: none.
- Commit: `fix(update): copy an account's OAuth token into the credentials bundle when it holds none`
- Reviewer tier: opus with an independent review (credentials).

#### A2: `accounts add` writes a Claude account's token into the bundle
- Acceptance:
  - For a `claude-oauth` account, `fugaro accounts add` also adds `claude-oauth-token-<account>` to the bundle, wherever `fugaro creds set` would accept that name (`credsOwnerOnly`; R5, F13). It uses the write `credsSet` uses (a new version, the old one disabled), with the value `secretsSetProjectWide` already read: there is no second stdin read.
  - It keeps writing the project container as today.
  - In a run process, where `creds set` refuses, it prints `fugaro creds set claude-oauth-token-<account>` in place of "Nothing else to run". An agent session never reaches the store (R5) and is unchanged.
  - No value is printed.
- Files: `internal/cli/accounts_add_converge.go`, `internal/cli/secrets.go` (hand the value back), `internal/cli/creds.go` (expose the write), `internal/cli/accounts_add_converge_test.go`, `internal/cli/accounts_add_agent_test.go`.
- Interfaces: consumes the bundle write behind `credsSet`, and `credsOwnerOnly`.
- Tests: `TestAccountsAddClaudeOAuthWritesBundle`, `TestAccountsAddClaudeOAuthRunProcessNamesCredsSet`, and the existing `TestAccountsAddRotationRerunAsksNothing` and "Nothing else to run" tests, which get a bundle fake where they now see the write.
- Command: `go test ./internal/cli/ -run 'TestAccountsAdd' -count=1`
- Red step: `TestAccountsAddClaudeOAuthWritesBundle` fails on main, because the bundle has no entry after the add.
- Depends on: none.
- Commit: `fix(accounts): add writes a Claude account's token into the credentials bundle`
- Reviewer tier: opus with an independent review (credentials).

### Slice B: the service says why

#### S1: the service warns about a pool member the bundle does not hold
- Acceptance:
  - On the chain path, when `poolOfferingOf` drops a member because the bundle does not hold it (`!ok`), the service logs one warning naming the member and its type. A `claude-oauth` member's line adds `fugaro creds set claude-oauth-token-<account>` (R3). A tier-C drop and a non-spread `claude-oauth` drop stay silent.
  - The warning is logged at most once per member per bundle parse, from a mutex-guarded memo on the `Server`.
  - The member is still dropped. An emptied pool refuses exactly as today: `state_unavailable`, the same body, the same empty `tried` (D4152).
  - No value appears in the line.
- Files: `internal/credsvc/pool.go`, `internal/credsvc/chain.go`, `internal/credsvc/server.go`, `internal/credsvc/pool_test.go`.
- Interfaces: none new; the wire is unchanged.
- Tests: `TestPoolOfferingWarnsAbsentMemberOnce`, `TestPoolOfferingWarnLineByType`, `TestPoolOfferingOtherDropsSilent`, `TestPoolOfferingEmptyPoolRefusalUnchanged`, run with `-race`.
- Command: `go test -race ./internal/credsvc/ -run 'TestPoolOffering' -count=1`
- Red step: `TestPoolOfferingWarnsAbsentMemberOnce` fails on main, because no line is logged.
- Depends on: none.
- Commit: `fix(credsvc): warn once about a pool member the bundle does not hold`
- Reviewer tier: opus with an independent review (credentials service).

### Slice C: the reports tell the truth

#### H1: the bundle read refuses under http2debug
- Acceptance:
  - `(*initRun).readCredentialsBundle` refuses to read under `GODEBUG=http2debug` (`refuseHTTP2Debug`). Like its agent-session refusal, it warns and leaves the record unchanged (F10).
  - Doctor's new read (D1) is the caller this adds a fence to. The update, repos status and `accounts ls`/`pool ls` already refuse on their own way in (F10).
- Files: `internal/cli/init_credentials.go`, `internal/cli/init_credentials_test.go`.
- Interfaces: none new.
- Tests: `TestReadCredentialsBundleRefusesHTTP2Debug`, plus the existing `TestTheRecordFollowsTheRoutingTableChain`.
- Command: `go test ./internal/cli/ -run 'TestReadCredentialsBundleRefusesHTTP2Debug|TestTheRecordFollowsTheRoutingTableChain' -count=1`
- Red step: `TestReadCredentialsBundleRefusesHTTP2Debug` fails on main, because the bundle is read.
- Depends on: none.
- Commit: `fix(cli): the credentials bundle is not read under http2debug`
- Reviewer tier: opus with an independent review (credentials read path).

#### R1: `accounts ls` shows an account not in the bundle
- Acceptance:
  - `accounts ls --json` gives each account's `states.<name>` a new `in_bundle` boolean, read through `readCredentialsBundle` on an `initRun` writing to `io.Discard` (R2, D4154). It is omitted when the bundle was not read. It is a new field, so `state` keeps its meaning (F8).
  - The table shows `not in bundle` beside an absent account's state.
- Files: `internal/cli/accounts.go`, `internal/cli/accounts_test.go`.
- Interfaces: `(*initRun).readCredentialsBundle`, as `reposStatusReads.bundleHolds` calls it.
- Tests: `TestAccountsLsInBundleField`, `TestAccountsLsBundleUnreadOmitsField`.
- Command: `go test ./internal/cli/ -run 'TestAccountsLs' -count=1`
- Red step: `TestAccountsLsInBundleField` fails on main, because there is no field.
- Depends on: none (H1's fence reaches it through the shared function).
- Commit: `feat(accounts): ls reports an account whose token is not in the credentials bundle`
- Reviewer tier: standard.

#### R2: `accounts pool ls --json` shows a member not in the bundle
- Acceptance:
  - Each member of a pool the project holds gets the optional `in_bundle` field, read as in R1.
  - A personal pool's member gets none: its namespace is never in the bundle.
  - `schemas/accounts-pool-ls.schema.json` gains the optional field.
- Files: `internal/cli/accounts_pool.go`, `internal/routing/pools.go` (`PoolMember`), `schemas/accounts-pool-ls.schema.json`, `internal/cli/accounts_pool_test.go`.
- Interfaces: `(*initRun).readCredentialsBundle`.
- Tests: `TestAccountsPoolLsInBundleField`, `TestAccountsPoolLsPersonalNoField`.
- Command: `go test ./internal/cli/ -run 'TestAccountsPoolLs' -count=1`
- Red step: `TestAccountsPoolLsInBundleField` fails on main.
- Depends on: none.
- Commit: `feat(accounts): pool ls reports a member whose token is not in the credentials bundle`
- Reviewer tier: standard.

#### D1: doctor's `account-in-bundle` check
- Acceptance:
  - By default, outside an agent session, a run process and http2debug (D4154 as amended), doctor checks every account A1 copies against the bundle. It reads through `readCredentialsBundle` on an `initRun` writing to `io.Discard`.
  - An absent account fails. Its fix is the full `gcloud secrets versions access latest --secret <container> | fugaro creds set claude-oauth-token-<account>` line, or `creds set` alone when there is no container.
  - Where the bundle was not read, the check is unknown and names the person's own `fugaro doctor`.
  - The container checks are unchanged.
  - The check's short text and fix go in `doctor_render.go`'s table.
- Files: `internal/cli/doctor.go` (registration), `internal/cli/doctor_render.go`, `internal/cli/doctor_account_bundle.go` (new), `internal/cli/doctor_account_bundle_test.go` (new).
- Interfaces: `(*initRun).readCredentialsBundle`.
- Tests: `TestDoctorAccountInBundleAbsentFails`, `TestDoctorAccountInBundlePresentPasses`, `TestDoctorAccountInBundleUnread`.
- Command: `go test ./internal/cli/ -run 'TestDoctorAccountInBundle' -count=1`
- Red step: `TestDoctorAccountInBundleAbsentFails` finds no such check on main.
- Depends on: none.
- Commit: `feat(doctor): name an account whose token is not in the credentials bundle`
- Reviewer tier: standard.

#### P1: repos status says the service does not serve a repository whose account is absent
- Acceptance:
  - The `credentials-service-ready` row (`reposStatusRowBrokerOf`) takes the command's `reposStatusReads` and reads the names `readCredentialsBundle` returns through `reads.run`. `bundleHolds` answers only git names (F7), so the row does not use it.
  - Where a Claude account the repository is served by is not in the bundle, the row says the service does not serve the repository, naming the account and `fugaro doctor`, in place of `the credentials service serves <repo>`.
  - When the bundle is unread, the row says the accounts could not be checked: unknown, not "serves" (R2).
  - `credentialsBundleServes` is not touched (F7).
- Files: `internal/cli/project_status.go`, `internal/cli/project_status_test.go`.
- Interfaces: `reposStatusReads.run.readCredentialsBundle`'s names.
- Tests: `TestReposStatusBrokerRowAccountAbsent`, `TestReposStatusBrokerRowBundleUnread`, `TestReposStatusBrokerRowIgnoresBitbucketAnswer`.
- Command: `go test ./internal/cli/ -run 'TestReposStatusBrokerRow' -count=1`
- Red step: `TestReposStatusBrokerRowAccountAbsent` fails on main, because the row says "serves".
- Depends on: none.
- Commit: `fix(project): repos status names an account whose token is not in the credentials bundle`
- Reviewer tier: standard.

#### K1: SECURITY.md names the new readers
- Acceptance:
  - In `SECURITY.md`, "Cloud keys stay in the cloud" names `fugaro accounts ls`, `fugaro accounts pool ls`, `fugaro doctor` and `fugaro project repos status` as reading the bundle document. It says they read in the person's own process (the console's included), never in an agent session, a run or under http2debug, and that none prints a value (D4154 as amended).
  - It names the update's account-token copy, owner-only, and `accounts add`'s bundle write.
  - It corrects the sentence that says `--check-bitbucket-token` reads no value (F14).
  - `website/content/security.md` is regenerated with `go run ./internal/clidoc`, never edited.
  - `.claude/rules/credentials-service.md`'s bundle-writer sentence names `accounts add` and the update's account copy (R5).
- Files: `SECURITY.md`, `website/content/security.md` (generated), `.claude/rules/credentials-service.md`.
- Tests: the docs tests.
- Command: `go run ./internal/clidoc && go test ./internal/cli/ -run 'Docs|TestWebsiteSecurity' -count=1 && (cd website && npm run check)`
- Red step: none (a document).
- Depends on: A1, A2, H1, R1, R2, D1, P1. The text states what they do, so it lands once they have.
- Commit: `docs(security): accounts ls, doctor and the update read the credentials bundle`
- Reviewer tier: opus (SECURITY.md).

## Parallel execution

Edges kept:
- K1 → A1, A2, H1, R1, R2, D1, P1: the security text describes their behaviour, so it lands after them.

Edges broken: none. Decoupling is on for this repository. Round 1 removed the only shared interface: B0 is gone, because R1, R2 and D1 call `readCredentialsBundle` as repos status already does.

| Level | Tasks |
| --- | --- |
| 1 | A1, A2, S1, H1, R1, R2, D1, P1 |
| 2 | K1 |

Critical path: two tasks. `fugaro plan graph` reads the graph with no refusal and reports 2 levels and the path A1 → K1 (H1, R1 and D1 tie). A1, A2 and S1 fix the issue's halt.

Shared files (no level holds two writers of one file):

| File | Tasks |
| --- | --- |
| `internal/cli/init_credentials.go` | H1 only |
| `internal/cli/update_keys.go`, `internal/cli/init_policy_migrate.go` | A1 only |
| `internal/cli/accounts_add_converge.go`, `internal/cli/secrets.go`, `internal/cli/creds.go`, `internal/cli/accounts_add_agent_test.go` | A2 only |
| `internal/cli/accounts.go` | R1 only |
| `internal/cli/accounts_pool.go`, `internal/routing/pools.go` | R2 only |
| `internal/cli/doctor.go`, `internal/cli/doctor_render.go` | D1 only |
| `internal/cli/project_status.go` | P1 only |
| `internal/credsvc/pool.go`, `chain.go`, `server.go` | S1 only |
| `SECURITY.md`, `website/content/security.md`, `.claude/rules/credentials-service.md` | K1 only |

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
- Making `credentialsBundleServes` judge accounts: its `ready` and `why` are discarded by both callers (F7).
- A separate bundle-names reader (round 1's B0): `readCredentialsBundle` already serves a non-update command (`reposStatusReads`), so a second reader would be a second set of fences.
