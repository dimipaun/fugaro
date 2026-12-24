# Implementation plan: an accounts command never destroys

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented here. T1 is being built by the session preparing 0.49.0, on the owner's word (D5034). T2 was approved by the owner on 2026-12-24 and starts once T1 is on `main`.

## Conventions

- Always: targeted tests, `//fugaro:labels` on a new test file (`.claude/rules/tests.md`), one-line messages under 140 characters.
- Ask first: any behaviour beyond D5030–D5033 and D5035.
- Never: a confirmation, a new flag, a live cloud action by an agent.

## Review focus

- A repository whose provider only the project layer states (T1).
- A replace, which is a delete too (T2).
- The second apply behind the first (T2, F11).
- A job deleted before the plan (T2, F12).
- The policy still publishes when the installation root is skipped (T2).

## Tasks

### T1: the re-read config is filled
- Acceptance: with the provider stated only by the project layer and a buildable catalog entry, `accounts add`, `rm`, `alias set`, `alias rm` and `switch` each write a non-null `catalog_check` to the installation tfvars. `writeConfig`'s re-read keeps the provider when the file moved mid-run.
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_alias.go`, `internal/cli/accounts_switch.go`, `internal/cli/accounts_rm.go`, `internal/cli/init_install.go`, `internal/cli/accounts_fill_test.go` (new).
- Interfaces: consumes `(*localcfg.Config).FillLike`; produces nothing new.
- Tests: `TestWriteConfigFillsAMovedConfig` (the file moves between the read and the write, and the repository keeps the layer's provider) and `TestAccountsConvergeKeepsTheCatalogCheck`, one case per command. The rig is `newAddRigWith` over `addRigLocal` without the repository's provider, an inline default `image_catalog` entry, and `aurora.repos.yaml` beside the config with `project: aurora`, `gcp_project: proj-1234` and `defaults.git.provider: github` (without the first two the layer is ignored). The `rm` case needs an account no alias or choice key names, written in block style.
- Command: `go test ./internal/cli/ -run 'TestAccountsConvergeKeepsTheCatalogCheck|TestWriteConfigFillsAMovedConfig' -count=1`
- Red step: without the `FillLike` calls each case finds `catalog_check` null.
- Depends on: none.
- Commit: `fix(accounts): the converge reads the config the project layer fills (#6658)`
- Reviewer tier: opus with a mandatory independent review (it decides what an apply destroys).

### T2: the fence
- Acceptance: when an `accounts` command's installation plan holds a delete or a replace, nothing of that plan is applied, no installation job is deleted by API (`accounts rm` still deletes the account's own credentials), no config is written from it, the policy is still published, the D5032 line prints and the last line names `fugaro update`. A plan with no delete applies as today, and `fugaro update` applies the same deleting plan as today.
- Files: `internal/cli/init_install.go`, `internal/cli/accounts_add_converge.go`, `internal/cli/accounts_add.go` (help), `internal/cli/accounts_alias.go`, `internal/cli/accounts_switch.go`, `internal/cli/accounts_rm.go`, `internal/cli/accounts_fence_test.go` (new). Also `internal/cli/init_stages.go`, `internal/cli/update_retire_jobs.go`, `internal/cli/chain.go`, `internal/cli/accounts_switch_test.go`, `docs/project-claude-accounts.md` ("never an update", and "what is left, which is nothing" twice) and `website/content/cli-reference.md` (generated: `go run ./ee/clidoc`). Over five files because each command prints its own last line; the edits are a few lines each.
- Interfaces: consumes `errRootDeferred` and `rootDeferredLine`; produces one predicate on `initOptions`, beside `ownerHand`, naming the four doors, and a fence-held value beside `accountsAddRunStages`' results.
- Tests: `TestAccountsConvergeNeverDeletes` (scripted plans: delete, replace, update only; each command's last line, a key credential's included; a changed intake roster plus a delete; a shrunk roster as the only change, which these commands leave to `update`; a second plan that deletes, which is not applied and prints the second line of D5032; a first credentials-service block plus a delete) and `TestUpdateStillDeletes` (the same deleting plan through `update`). `TestAccountsSwitchAdmitsAJobItCanRetire` is inverted: the switch succeeds and deletes no job.
- Command: `go test ./internal/cli/ -run 'TestAccountsConvergeNeverDeletes|TestUpdateStillDeletes|TestAccountsAdd|TestAccountsRm|TestAccountsAlias|TestAccountsSwitch|Docs' -count=1 && go test ./ee/clidoc -run TestCliReferenceIsCurrent -count=1`
- Red step: before the fence the rig records an `apply` of the deleting plan.
- Depends on: T1. Behaviour, not interface: without T1 the fence would trip on every `accounts` command of a project whose layer states the provider, and leave its installation unconverged each time.
- Commit: `feat(accounts): a converge that would delete is left to fugaro update (#6658)`
- Reviewer tier: opus with a mandatory independent review (a write guard).

## Parallel execution

- Levels: T1, then T2. Critical path: T1, T2.
- Edges broken: none. Edges kept: T1 to T2, for the behaviour named above; they also share five files.
- Shared files: `accounts_add.go`, `accounts_alias.go`, `accounts_switch.go`, `accounts_rm.go` and `init_install.go` are written by both, in different levels.
- Contract changes anticipated: none.

`fugaro plan graph` (0.48.0) reads the graph with no refusal and printed no estimate line.

## Checks

None taken. A live check would have to break an installation to prove anything.

## After deploy

None. `fugaro update` restores an installation already hit (F10).

## Considered and declined

- Fencing every command but `update`, and fix-and-tests only (D5030).
- Fencing the checkout's repository root (D5036).
- Keeping `accounts switch`'s job deletes as the fence's exception (D5035).
- Moving the fill into `localcfg.Parse`: it has no path to find the layer by, and its other callers read bytes back only to check them.
