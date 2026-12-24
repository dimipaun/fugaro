# Implementation plan: a teammate stores their own token with no local config

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**: each needs the owner's explicit go. D5050 to D5052 shaped the plan.

## Conventions

- Always: targeted tests, `//fugaro:labels accounts` on a new test file, messages under 140 characters.
- Ask first: any behaviour beyond D5050 to D5055.
- Never: a new flag, a confirmation, a change to what the shared config publishes, a live call by an agent, a secret-shaped literal in a test.

## Review focus

- An agent's session is refused before anything is fetched (T1).
- In a checkout of project B with only A configured, nothing reaches A (T1).
- The CLI fence and the address fence both run on the shared path (T1, T2).
- `--shared` still selects as before, and never writes on a shared config (T1).
- A failed shared read is an error, never an empty list (T2).

## Tasks

### T1: the personal writes select as `fugaro run` does
- Acceptance: with no local config, in a checkout with `project:` and `gcp_project:`, `accounts add`, `accounts pool add` and `accounts pool rm` reach the services the shared config names and write no local config. With only A configured, in B's checkout, they act on B. An agent's session is refused with no fetch. A shared config whose service address is not the installation's is refused before any call. `--shared` answers as today.
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_personal.go`, `internal/localcfg/select.go`, `internal/localcfg/select_shared_test.go`, `internal/cli/accounts_teammate_test.go` (new), `internal/cli/testdata/laconic_allowlist.txt` (one line out), `docs/how-to/teammates.md` and `docs/project-claude-accounts.md` (one sentence each). Over five files: the last three are one-line edits.
- Interfaces: consumes `selectProject`; produces nothing new.
- Tests: `TestTeammateStoresTheirOwnToken` (one case per command, on the `sharedFetch` seam with `fakeIntakeCalls` and `fakePersonalPool`), `TestPersonalAddFollowsTheCheckout` (F5), `TestTeammateAgentSessionFetchesNothing`, `TestTeammateTamperedAddressIsRefused`, `TestSelectSharedCallerWithNoConfig`.
- Command: `go test ./internal/localcfg/ -run TestSelect -count=1 && go test ./internal/cli/ -run 'TestTeammate|TestPersonalAdd|TestAccountsAdd|TestAPerson|TestNobodyElse|TestSharedOnly|TestSharedPool|TestPoolRm|TestLaconic|Docs' -count=1`
- Red step: `TestTeammateStoresTheirOwnToken` fails with "no project config".
- Depends on: none.
- Commit: `fix(accounts): a teammate with no local config stores their own token (#6668)`
- Reviewer tier: opus with a mandatory independent review (it decides where a person's token is sent).

### T2: `accounts pool ls` reads the shared config
- Acceptance: with no local config, in such a checkout, `accounts pool ls` lists the person's own pools and prints the D5052 line; `--json` carries `personal_pools` and puts the line on stderr. A failed shared read exits non-zero. With nothing selected outside a checkout it answers as today.
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_teammate_test.go`, `website/content/cli-reference.md` (generated: `go run ./ee/clidoc`), `docs/gcp-live-checklist.md` (Check 1710).
- Interfaces: consumes `selectProject`; produces nothing new.
- Tests: `TestTeammateListsTheirOwnPools` (table and `--json`), `TestPoolLsSaysAFailedSharedRead`; `TestPoolLsSaysWhenNobodySelectedAProject` passes unchanged.
- Command: `go test ./internal/cli/ -run 'TestTeammate|TestPoolLs|TestAccountsPool|Docs' -count=1 && go test ./ee/clidoc -run TestCliReferenceIsCurrent -count=1`
- Red step: `TestTeammateListsTheirOwnPools` finds an empty project.
- Depends on: T1, for `internal/cli/accounts_pool.go` and the new test file, which both write.
- Commit: `fix(accounts): pool ls shows a teammate's own pools (#6668)`
- Reviewer tier: opus with a mandatory independent review (it sends the person's ID token to a published address).

## Parallel execution

- Levels: T1, then T2. Critical path: T1, T2.
- Edges broken: none. The pass is on (`planning.decoupling`); T2 needs no interface of T1, so a contract would not free it. Edge kept: T1 to T2, two writers of the same files.
- Shared files: `internal/cli/accounts_pool.go` and `internal/cli/accounts_teammate_test.go`, in different levels.
- Contract changes anticipated: none.

## Checks

- **Check 1710**, run by the owner or a teammate, after the release: on a machine or user account with no Fugaro config, signed in as a launcher or operator, in a checkout with `gcp_project:`, `fugaro accounts add claude-a1 --claude` stores the token, `fugaro accounts pool ls` shows `mine` walking it, and no project config was written. Restore: `fugaro accounts pool rm mine`. The token's container stays.

## After deploy

None. The change is in the CLI: `brew upgrade` is enough.

## Considered and declined

- Falling back to the shared config only where there is no local one (D5050).
- `--project` and `--gcp-project` on the personal commands (D5051).
- Changing `settingsSelection` itself: its other callers write the local config (F12).
- Publishing `intake.url`: the address is derived without it (F6).
- Listing the shared pools from the policy node: a new read, and nobody asked for it.
