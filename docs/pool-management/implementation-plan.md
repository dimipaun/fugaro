# Implementation plan: pool management

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**; each needs the owner's explicit go. The answers that shaped it: D5120 to D5124 and D5133. Every task branches from and lands on `integration/0.50.0` (D5123).

## Conventions

- Always: targeted tests; `//fugaro:labels` on a new test file in an opted-in package (`.claude/rules/tests.md`); messages under 140 characters; `docs/ground-rules/`.
- Ask first: any behaviour beyond the reconciliation.
- Never: a confirmation prompt, a live call by an agent, a secret-shaped literal in a test, a credential in a job's name or definition.
- A task whose help text changes regenerates `website/content/cli-reference.md`. Only T2 and T3 do.

## Review focus

- A refused `accounts rm` has deleted nothing: bundle entry, config and secret are as they were (T6).
- No write leaves an account in neither pool, and no failure between two writes does (T2, T4).
- An empty pool never reaches the published policy while an older release reads it (T1, T7).
- A second publish of an unchanged empty pool writes nothing (T7).
- A rename while a run is live, paused, or served through a designation is refused (T4, T3).
- A caller of the service edits only their own pools, whatever the body says (T4).
- A move to a paid key is always announced (T2, T6).

## Tasks

### C1: the contract for a person's pool edit
- Acceptance: the types compile, the stub refuses with "not built yet" and writes nothing, and the document says what each side may rely on.
- Files: `internal/credsvc/personalpool_edit_wire.go` (new), `internal/cli/accounts_pool_edit_stub.go` (new), `docs/pool-management/contract-personal-edit.md` (new), `internal/credsvc/personalpool_edit_wire_test.go` (new).
- Reuses: the shape of `internal/credsvc/personalpool_wire.go`.
- Interfaces: produces `PersonalPoolEditPath = "/v1/pool/personal/edit"`; `PersonalPoolEditRequest{Op, Pool, To, Rule string; Members []string}`, `Op` one of `add`, `remove`, `rename`, `move` (`Pool` is the pool edited, and for `move` the one left; `To` is the new name or the pool joined; `Rule` goes with `add` alone); `PersonalPoolEditAnswer{Pools []PersonalPoolRecord; Designation string}`, the records as they now stand and `moved`, `kept` or `failed`. In the CLI, `personalPoolEdit(cmd *cobra.Command, req credsvc.PersonalPoolEditRequest) error`, which runs the refusals, makes the call and prints the result; the stub is its first body.
- Tests: `TestPersonalPoolEditWireRefusesAnUnknownOpAndAnExtraField`.
- Command: `go test ./internal/credsvc/ -run TestPersonalPoolEditWire -count=1 && go build ./...`
- Red step: the test does not compile before the types exist.
- Depends on: none.
- Commit: `feat(credsvc): the contract for editing a person's own pools (#6832)`
- Reviewer tier: opus with a mandatory independent review (a wire format of the credentials service).

### T1: the rules allow an empty pool and an idle token
- Acceptance: a config with a pool that has no `members` loads and writes back without the key; it may keep its credential's name (D5125). A token in no pool, a route to an empty pool and a route with no source left are warnings (D5126); a pool with members that cannot serve the model is still a problem. A craft whose access names an empty pool validates. `doctor` prints the warnings as warnings. `emptyPoolHold` gives `effortHold`'s reason.
- Files: `internal/config/craft.go`, `internal/config/craft_test.go`, `internal/config/pins.go`, `internal/config/pins_test.go`, `internal/routing/checks.go`, `internal/routing/checks_test.go`, `internal/cli/doctor_routing.go`, `internal/cli/doctor_routing_test.go`, `internal/cli/empty_pool.go` (new), `internal/cli/empty_pool_test.go` (new), `internal/settings/registry.go`, `schemas/settings.schema.json`. The tests that pin the old refusal: `internal/cli/accounts_pool_check_test.go`, `internal/cli/accounts_switch_test.go`, `internal/cli/init_policy_publish_test.go`, `internal/cli/accounts_add_test.go`. Over five files: one rule, and what pins it.
- Reuses: `routing.Problems`' second result; `effortHold`; `decideEffortHold` for how it is asked outside an update.
- Interfaces: produces `emptyPoolHold(ctx context.Context, lc *localcfg.Config) string` and `emptyPoolWarnings(before, after *localcfg.Config) []string`, D5133's lines for the pools the edit empties.
- Tests: `TestAPoolMayBeEmpty`, `TestAnEmptyPoolMayKeepItsCredentialsName`, `TestAnIdleTokenIsAWarning`, `TestARouteToAnEmptyPoolIsAWarning`, `TestAPoolThatServesNoneOfTheModelIsStillRefused`, `TestEmptyPoolWarningsNameTheNextSource` (a paid one, a free one, none).
- Command: `go test ./internal/config/ ./internal/routing/ ./internal/settings/ ./schemas/ -run 'Pool|Lone|Idle|Route|Settings|Schema' -count=1 & go test ./internal/cli/ -run 'TestEmptyPool|TestDoctorRouting|TestPool|TestAccountsRm|TestAccountsSwitch|TestAccountsAdd|TestLaconic' -count=1 & wait`
- Red step: `TestAPoolMayBeEmpty` fails with "a pool with no members serves nothing".
- Depends on: none.
- Commit: `feat(config): a pool may be empty, and an idle token is a warning`
- Reviewer tier: opus with a mandatory independent review (it relaxes what a published policy may hold).

### T2: take an account out, move an account
- Acceptance: `pool rm P a --shared` leaves the rest in order, or P empty; an account P does not list is refused; `pool rm P --shared` still removes P. `pool move a --to Q [--from P] --shared` is one edit of the file and one publish, with the rules of the reconciliation's **Move**. Both are refused under `emptyPoolHold`, and print `emptyPoolWarnings`. With no terminal both pools of a move are published and nothing else waiting is (D5129). Without `--shared` both call `personalPoolEdit`. `accounts switch` prints `pool rm POOL FROM --shared` for a pooled account, and that command then works on a routed project.
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_move.go` (new), `internal/cli/accounts_pool_move_test.go` (new), `internal/cli/accounts_pool_test.go`, `internal/cli/accounts_switch.go`, `internal/cli/accounts_switch_test.go`, `internal/cli/init_policy_named.go`, `internal/cli/init_policy_named_test.go`, `internal/cli/root.go`, `internal/cli/report_exempt.go`, `internal/cli/noprompt_harness_test.go`, `website/content/cli-reference.md` (generated). Over five files: a new command's rows are pinned in the last four.
- Reuses: `accountsPoolWrite`, `config.ValidatePoolPaths`, `yamledit.RemoveSeqItemFieldByKey`, `namedPool`.
- Interfaces: `afterWriteChange.Named` and `initOptions.named` become `[]*namedPool`; `ownEdit` applies each. Consumes C1's `personalPoolEdit` and T1's two functions.
- Tests: `TestPoolRmTakesOneAccountOut`, `TestPoolRmOfTheLastAccountLeavesThePool`, `TestPoolRmRefusesAnAccountThePoolDoesNotList`, `TestPoolMoveIsOneWrite`, `TestPoolMoveNeedsFromWhenTwoPoolsList`, `TestPoolMoveRefusesTheOtherHalf`, `TestPoolCommandsRefuseAnEmptyPoolBeforeTheUpdate`, `TestNoTerminalPoolMovePublishesBothPools`, `TestAccountsSwitchHintWorksOnARoutedProject`.
- Command: `go test ./internal/cli/ -run 'TestPool|TestNoTerminal|TestOwnEdit|TestAccountsSwitch|TestLaconic|TestMessagesAreLaconic|TestEveryCommand|TestEveryWriting|TestExemptCommands|Docs' -count=1 & go test ./ee/clidoc -run TestCliReferenceIsCurrent -count=1 & wait`
- Red step: `TestPoolRmTakesOneAccountOut` fails on the argument count.
- Depends on: C1, for `personalPoolEdit`; T1, for the rules its tests assert.
- Commit: `feat(accounts): take an account out of a pool, or move it to another`
- Reviewer tier: opus with a mandatory independent review (it changes what a no-terminal publish writes).

### T3: rename a shared pool
- Acceptance: `pool rename OLD NEW --shared` renames the pool in place, with its members, rule, strategy, owner and users, and rewrites every `model_routing` source and craft access that names it; records OLD in `node_removals`; publishes; then moves every designation. It is refused, with the runs listed, while `creds.PoolUsers` finds one, and refused when that read fails. Run again after a failed designation, it finishes. NEW is refused when taken. The one line on `fugaro.yaml` is printed. Without `--shared` it calls `personalPoolEdit`. The help of `accounts rm` says a pool it empties stays.
- Files: `internal/cli/accounts_pool.go` (the registration), `internal/cli/accounts_pool_rename.go` (new), `internal/cli/accounts_pool_rename_test.go` (new), `internal/cli/accounts_rm.go` (the help text alone), `internal/cli/root.go`, `internal/cli/report_exempt.go`, `internal/cli/noprompt_harness_test.go`, `website/content/cli-reference.md` (generated).
- Reuses: `inFlightRegistry` and `task.DisplayRuns` for the list of runs, as `accountsRmServed` does; T2's list of named pools; the block writer of `fugaro routing set`.
- Interfaces: consumes `creds.PoolUsers` and `creds.RenameDesignations` (T4).
- Tests: `TestPoolRenameRewritesRoutesAndCrafts`, `TestPoolRenameRefusesWhileARunMayUseIt` (live and named, live through a designation, paused), `TestPoolRenameRefusesWhenTheRunsCannotBeRead`, `TestPoolRenameFinishesAfterAFailedDesignation`, `TestPoolRenameRefusesATakenName`, `TestNoTerminalPoolRenamePublishesTheWholeRename`.
- Command: T2's.
- Red step: `TestPoolRenameRewritesRoutesAndCrafts` fails: no such command.
- Depends on: T2, for the named pools and the files both write; T4, for the behaviour of `PoolUsers`; T6, for `accounts_rm.go`, which both write.
- Commit: `feat(accounts): rename a shared pool`
- Reviewer tier: opus with a mandatory independent review (it writes other people's designations).

### T4: the service edits a person's pools
- Acceptance: the route does the four edits as D5130 says. Two adds at once keep both members. A move or a rename is one conditional write, so no reader sees the account in neither pool. A rename moves the caller's designation, and refuses while the caller's own run may use the pool. A name the policy publishes, another person's container, a run identity and a service account are refused, as on the old routes, which are unchanged.
- Files: `internal/creds/pool_users.go` (new), `internal/creds/pool_users_test.go` (new), `internal/credsvc/personalpool_edit.go` (new), `internal/credsvc/personalpool_edit_test.go` (new), `internal/credsvc/server.go`, `internal/credsvc/scope_installation.go`, `internal/credsvc/scope_installation_test.go`, `internal/credsvc/scope_workspace_test.go`. Over five files: a new route is listed in the last four.
- Reuses: `personalPoolCaller`, `personalPoolRecord`, `checkPersonalPool`, `cas` in `internal/creds`; `budget.EntryFresh` for a live run.
- Interfaces: consumes C1's wire. Produces `creds.PoolUsers(ctx context.Context, db DB, pool string, owner *routing.Principal, now time.Time) (live, paused []creds.Run, err error)`, `owner` nil for a shared pool, and `creds.RenameDesignations(ctx context.Context, db DB, project, from, to string) (int, error)`.
- Tests: `TestPersonalPoolEditTwoAddsKeepBoth`, `TestPersonalPoolEditMoveIsOneWrite`, `TestPersonalPoolEditRenameMovesTheDesignation`, `TestPersonalPoolEditRefusesAnothersContainer`, `TestPersonalPoolEditRefusesWhileARunMayUseIt`, `TestPoolUsersFindsARunByItsDesignation`, `TestPoolUsersLeavesOutAnEndedRun`.
- Command: `go test ./internal/creds/ -run 'TestPoolUsers|TestDesignation|TestRenameDesignations' -count=1 & go test ./internal/credsvc/ -run 'TestPersonalPool|TestScope|TestAScope' -count=1 & wait`
- Red step: `TestPersonalPoolEditTwoAddsKeepBoth` gets a 404.
- Depends on: C1, for the wire.
- Commit: `feat(credsvc): one atomic edit of a person's own pools (#6832)`
- Reviewer tier: opus with a mandatory independent review (the credentials service).

### T5: a launch says a pool is empty
- Acceptance: a launch is refused as D5127 says, before anything is written; a chain with another source is not. A craft's retired access that names an empty pool stops no run the table can serve (U3).
- Files: `internal/cli/launch_budget.go`, `internal/cli/run_chain_test.go`; `internal/cli/run.go` if U3 needs it.
- Reuses: `chainRoutingGate`, `launchRunModels`.
- Interfaces: none.
- Tests: `TestALaunchOnAnEmptyPoolIsRefused`, `TestALaunchWithASourceAfterAnEmptyPoolGoesOn`, `TestARetiredAccessToAnEmptyPoolStopsNoRun`.
- Command: `go test ./internal/cli/ -run 'TestALaunch|TestARetired|TestRunChain|TestLaconic' -count=1`
- Red step: `TestALaunchOnAnEmptyPoolIsRefused` launches.
- Depends on: T1, whose rules its fixtures need.
- Commit: `feat(run): refuse a launch whose only pool is empty`
- Reviewer tier: standard.

### T6: `accounts rm` keeps the pool and never refuses late
- Acceptance: removing a pool's last account leaves the pool, routed or not, prints `emptyPoolWarnings`, and is refused under `emptyPoolHold`. With a conflict in the project document, an install that would be refused, a no-terminal publish that needs a confirmation, or a published craft that names the account, it refuses first, and the bundle, the file and the secret are untouched (D5131).
- Files: `internal/cli/accounts_rm.go`, `internal/cli/accounts_rm_test.go`, `internal/cli/accounts_pool_check.go`, `internal/cli/accounts_pool_check_test.go`.
- Reuses: `publishProjectConfig` with `DryRun`, `installOptions`, `policyLoosening`, `publishedPolicyOf`.
- Interfaces: consumes T1's two functions. `accountsRmPoolMember` returns the pools it empties beside those it keeps; none is removed.
- Tests: `TestAccountsRmOfTheLastAccountLeavesThePool`, `TestAccountsRmOfARoutedPoolsLastAccount`, `TestAccountsRmDeletesNothingOnALateRefusal` (one case for each of the three), `TestAccountsRmRefusesAPublishedCraftThatNamesIt`.
- Command: `go test ./internal/cli/ -run 'TestAccountsRm|TestPublishRefusal|TestLaconic|TestMessagesAreLaconic' -count=1`
- Red step: `TestAccountsRmDeletesNothingOnALateRefusal` finds the secret deleted.
- Depends on: T1, for the rules its tests assert.
- Commit: `fix(accounts): rm leaves an emptied pool, and refuses before it deletes (#6828, #6829)`
- Reviewer tier: opus with a mandatory independent review (it deletes a credential).

### T7: what a publish says about a pool
- Acceptance: a pool whose config states no strategy keeps the published one, at a terminal and without one (D5121). Under `emptyPoolHold` a pool the file holds empty leaves the published pool as it is, with one line. Publishing an unchanged empty pool a second time writes nothing (D5134).
- Files: `internal/cli/project_cmd.go`, `internal/cli/init_policy_publish_test.go`.
- Reuses: `publishedCraftPools`, beside the owner it already carries.
- Interfaces: consumes `emptyPoolHold`.
- Tests: `TestPublishKeepsThePublishedStrategy`, `TestPublishHoldsAnEmptyPoolBeforeTheUpdate`, `TestPublishOfAnEmptyPoolSettles`.
- Command: `go test ./internal/cli/ -run 'TestPublish|TestNoTerminal' -count=1`
- Red step: `TestPublishKeepsThePublishedStrategy` finds failover.
- Depends on: T1, for the hold and for `init_policy_publish_test.go`, which both write.
- Commit: `fix(policy): a publish keeps a pool's strategy (#6827)`
- Reviewer tier: opus with a mandatory independent review (it changes the published policy).

### T8: a person's own pools use the edit
- Acceptance: with the service's fake, `pool add`, `accounts add`, `pool rm POOL ACCOUNT`, `pool move` and `pool rename` on a person's own pools each make one edit call and never send a whole list; `pool set` still does. An agent's session is refused before a call. A 404 says "run `fugaro update`".
- Files: `internal/cli/accounts_pool_personal.go`, `internal/cli/accounts_pool_personal_edit.go` (new), `internal/cli/accounts_pool_personal_test.go`.
- Reuses: `personalPoolCall`, `secretsIntakeRefusal`, `personalPoolConfig`.
- Interfaces: consumes C1's wire. Produces `personalPoolEditCall`, which I1 puts behind `personalPoolEdit`.
- Tests: `TestPersonalPoolAddSendsOneEdit`, `TestAccountsAddJoinsThePoolByAnEdit`, `TestPersonalPoolEditOnAnOlderService`, `TestPersonalPoolEditRefusesAnAgentSession`.
- Command: `go test ./internal/cli/ -run 'TestPersonalPool|TestAPerson|TestAccountsAdd|TestLaconic' -count=1`
- Red step: `TestPersonalPoolAddSendsOneEdit` sees a whole list sent.
- Depends on: C1, for the wire.
- Commit: `fix(accounts): edit a person's own pool in one call (#6832)`
- Reviewer tier: opus with a mandatory independent review (it stores a person's token).

### T9: Check 631 runs through
- Acceptance: every shared-pool command in the script, its hints and its printed plan has `--shared`; the fake refuses `pool add --owner` and a shared `pool rm` without it; the checklist agrees. The step after `accounts rm` expects the empty pool to stay and clears it.
- Files: `scripts/live-checks/check631.sh`, `scripts/live-checks/check631_test.sh`, `docs/gcp-live-checklist.md`.
- Reuses: the script's own `run_bounded`.
- Interfaces: none.
- Tests: `check631_test.sh`.
- Command: `bash scripts/live-checks/check631_test.sh & go test ./internal/cli/ -run Docs -count=1 & wait`
- Red step: the stricter fake fails the happy path.
- Depends on: none.
- Commit: `fix(checks): Check 631 names the shared pool (#6831)`
- Reviewer tier: standard.

### I1: join the sides, and the documents
- Acceptance: the stub is gone and `personalPoolEdit` calls T8's code; an end-to-end test drives the CLI against the real service handler for add, remove, move and rename, and for two adds at once. The documents say what the commands do.
- Files: `internal/cli/accounts_pool_edit_stub.go` (deleted), `internal/cli/accounts_pool_personal_edit.go`, `internal/cli/pool_management_end_to_end_test.go` (new), `docs/project-claude-accounts.md` (§2, §13), `docs/policy-migration.md`, `docs/gcp-live-checklist.md` (Check 1740), `docs/releases/v0.50.0.md` (its lines, if the file exists by then).
- Reuses: the rig of `internal/cli/personal_pools_default_end_to_end_test.go`.
- Interfaces: consumes all of the above.
- Tests: `TestPoolManagementEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestPoolManagementEndToEnd|TestPersonalPool|Docs' -count=1`
- Red step: the end-to-end test meets the stub's refusal.
- Depends on: C1, T2, T3, T4, T8 (it wires them); T6 and T9, whose text and checklist it edits after.
- Commit: `feat(accounts): pool management, end to end`
- Reviewer tier: opus with a mandatory independent review.

## Parallel execution

- Level 1: C1, T1, T9. Level 2: T2, T4, T5, T6, T7, T8. Level 3: T3. Level 4: I1.
- Critical path: T1, T2, T3, I1.

Edges broken, both by C1 and joined again by I1:

- T2 needed T8: it needs a function to call, not what the call does.
- T8 needed T4: it needs the wire, and its tests use a fake.

The graph carries C1 and I1 as ordinary tasks, with no broken edge recorded: `fugaro plan graph` accepts no edge from a contract's provider, and T4 must wait for the types it compiles against.

Edges kept:

- T2, T5, T6 and T7 on T1: their fixtures hold an empty pool, which only T1's rules load.
- T3 on T2: the named pools' behaviour and three shared files. T3 on T4: its tests assert which runs block. T3 on T6: one file.

Shared files, none within a level:

| File | Writers, by level |
| --- | --- |
| `internal/cli/accounts_pool.go`, `root.go`, `report_exempt.go`, `noprompt_harness_test.go`, `cli-reference.md` | T2 (2), T3 (3) |
| `internal/cli/accounts_rm.go` | T6 (2), T3 (3) |
| `internal/cli/accounts_pool_check_test.go` | T1 (1), T6 (2) |
| `internal/cli/accounts_switch_test.go` | T1 (1), T2 (2) |
| `internal/cli/init_policy_publish_test.go` | T1 (1), T7 (2) |
| `internal/cli/accounts_pool_personal_edit.go` | T8 (2), I1 (4) |
| `docs/gcp-live-checklist.md` | T9 (1), I1 (4) |

Contract changes anticipated: none. A person's pools sit under one node, so a rename and a move are one conditional write of it.

Estimate: `fugaro plan graph` 0.48.0 read the graph with no refusal, four levels and a critical path of four tasks, and printed no estimate line.

## Checks

- Check 1740, run by the owner after the release: on the sandbox, move an account between two shared pools, empty one, launch on it, refill it, rename it, and rename a pool of one's own. It settles U1.

## After deploy

`fugaro update` moves the credentials service and the images; until then the commands that empty a shared pool refuse and name it. No other step.

## Considered and declined

- Publishing an empty pool only under `model_routing.pools`: an update is required instead (D5124).
- A new policy version: nothing new to enforce.
- An alias from the old name to the new one: the rename is refused while a run holds the old name.
- `accounts switch` rewriting the pools itself: its printed command now works.
- Relabelling contributed tokens (D5132).
