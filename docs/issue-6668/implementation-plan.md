# Implementation plan: a teammate stores their own token with no local config

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**: each needs the owner's explicit go. D5060 to D5062 shaped the plan.

## Conventions

- Always: targeted tests, `//fugaro:labels accounts` on a new test file, messages under 140 characters.
- Ask first: any behaviour beyond D5060 to D5065.
- Never: a new flag, a confirmation, a change to what the shared config publishes, a live call by an agent, a secret-shaped literal in a test.

## Review focus

- An agent's session is refused before anything is fetched (T1).
- In a checkout of project B with only A configured, nothing reaches A (T1).
- The CLI fence and the address fence both run on the shared path (T1, T2).
- Both published files: the project document (with `intake:` and `pools:`) and the legacy file (T1, T2).
- `--shared` still selects as before, and never writes on a shared config (T1).
- A failed shared read is an error, never an empty list (T2).

## Tasks

### T1: the personal writes select as `fugaro run` does
- Acceptance: with no local config, in a checkout with `project:` and `gcp_project:`, `accounts add`, `accounts pool add` and `accounts pool rm` reach the services the shared config names and write no local config. With only A configured, in B's checkout, they act on B. An agent's session is refused with no fetch. Where the caller can read the installation's own service, a published `credentials_service.url` that is not it is refused before any call; where they cannot, one note prints and the command goes on (F7). `--shared` answers as today. Every `selectProject` command with no config and no checkout prints the new D5065 sentence.
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_personal.go`, `internal/localcfg/select.go`, `internal/localcfg/select_shared_test.go`, `internal/cli/accounts_teammate_test.go` (new), `internal/cli/testdata/laconic_allowlist.txt` (one line out), `internal/cli/laconic_census_test.go` (`laconicAllowlistMax` down by one), `docs/how-to/teammates.md` (F13) and `docs/project-claude-accounts.md` (§2's "Without `--shared`" sentence: it needs no local config in a checkout). Over five files: the last four are one-line edits.
- Interfaces: consumes `selectProject`; produces nothing new.
- Tests: `TestTeammateStoresTheirOwnToken` (one case per command and published file; the project-document case writes `infra.ProjectConfigObject` with `intake:` and asserts that address is used), `TestPersonalAddFollowsTheCheckout` (F5), `TestTeammateAgentSessionFetchesNothing`, `TestTeammateTamperedAddressIsRefused`, `TestSelectSharedCallerWithNoConfig`.
  The rig is `sharedEnd2EndWith`, `f.run.AddServiceURI(infra.CredentialsServiceName, ...)` (without it the fence refuses the good case), `fakeIntakeCalls`, `fakePersonalPool`, `fakePersonalPoolRead` and a fake of `accountsPoolPersonalRmDo` (unfaked, each mints a real gcloud identity). `sharedEnd2EndWith` writes the legacy file alone, so the project document is written by the test.
- Command: `go test ./internal/localcfg/ -run TestSelect -count=1 && go test ./internal/cli/ -run 'TestTeammate|TestPersonalAdd|TestAccountsAdd|TestAPerson|TestNobodyElse|TestSharedOnly|TestSharedPool|TestPoolRm|TestPoolAdd|TestPoolWrites|TestAccountsPool|TestPersonalPoolsByDefaultEndToEnd|TestLaconic|TestMessagesAreLaconic|Docs' -count=1`
- Red step: `TestTeammateStoresTheirOwnToken` fails with "no project config".
- Depends on: none.
- Commit: `fix(accounts): a teammate with no local config stores their own token (#6668)`
- Reviewer tier: opus with a mandatory independent review (it decides where a person's token is sent).

### T2: `accounts pool ls` reads the shared config
- Acceptance: with no local config, in such a checkout, `accounts pool ls` lists the person's own pools and the shared pools the published config carries, or prints the D5062 line where it carries none; `--json` carries both and puts the line on stderr. A failed shared read exits non-zero. With nothing selected outside a checkout it answers as today.
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_teammate_test.go`, `website/content/cli-reference.md` (generated: `go run ./ee/clidoc`), `docs/project-claude-accounts.md` (the "All three are **offline**" sentence of §13, F15), `docs/gcp-live-checklist.md` (Check 1710).
- Interfaces: consumes `selectProject`; produces nothing new.
- Tests: `TestTeammateListsTheirOwnPools` (table and `--json`, for a project document with `pools:` and for the legacy file), `TestPoolLsSaysAFailedSharedRead`; `TestPoolLsSaysWhenNobodySelectedAProject` passes unchanged. The rig is T1's with `fakePersonalList`, a `budgetTransport` fake and a `gcpfake.NewSecrets` endpoint: with `pools:` present, `--json` otherwise opens the real database host and Secret Manager.
- Command: `go test ./internal/cli/ -run 'TestTeammate|TestPoolLs|TestAccountsPool|TestPersonalPoolsByDefaultEndToEnd|TestLaconic|TestMessagesAreLaconic|Docs' -count=1 && go test ./ee/clidoc -run TestCliReferenceIsCurrent -count=1`
- Red step: `TestTeammateListsTheirOwnPools` finds an empty project.
- Depends on: T1, for `internal/cli/accounts_pool.go` and the new test file, which both write; they also share `docs/project-claude-accounts.md`.
- Commit: `fix(accounts): pool ls shows a teammate's own pools (#6668)`
- Reviewer tier: opus with a mandatory independent review (it sends the person's ID token to a published address).

## Parallel execution

- Levels: T1, then T2. Critical path: T1, T2.
- Edges broken: none. The pass is on (`planning.decoupling`); T2 needs no interface of T1, so a contract would not free it. Edge kept: T1 to T2, two writers of the same files.
- Shared files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_teammate_test.go` and `docs/project-claude-accounts.md`, in different levels.
- Contract changes anticipated: none.

## Checks

- **Check 1710**, run by the owner or a teammate, after the release: on a machine or user account with no Fugaro config and no Fugaro cache, signed in as a launcher or operator, in a checkout with `gcp_project:`, `fugaro accounts add claude-a1 --claude` stores the token, `fugaro accounts pool ls` shows `mine` walking it and the project's shared pools (an installation still on the legacy `fugaro/config.yaml` prints the D5062 line instead; the check records which file it has), and no project config was written. Restore: `fugaro accounts pool rm mine`. The token's container stays.

## After deploy

None. The change is in the CLI: `brew upgrade` is enough.

## Considered and declined

- Falling back to the shared config only where there is no local one (D5060).
- `--project` and `--gcp-project` on the personal commands (D5061).
- Changing `settingsSelection` itself: its other callers write the local config (F12).
- Fencing `intake.url` against the installation's own service (D5063): #6691.
- Listing the shared pools from the policy node on an installation with the legacy file alone: a new read for a state `fugaro update` ends.
- Rewording two more refusals: `$FUGARO_PROJECT` outside a checkout names `--gcp-project`, which these commands lack, and a checkout with no `gcp_project:` ends on `fugaro setup --config-only`, after naming the line to add. Every cloud command prints both.
