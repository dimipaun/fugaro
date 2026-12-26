# Implementation plan: pool management

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**; each needs the owner's explicit go. The answers that shaped it: D5120 to D5124 and D5133. D5136 is open: T3 waits for it. Every task branches from and lands on `integration/0.50.0` (D5123).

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
- A held empty pool is published by the end of the update that lifts the hold (T10).
- A renamed pool keeps its owner, users and principal when only the published policy has them (T3).
- A rename while a run is live, paused, or served through a designation is refused (T4, T3).
- A caller of the service edits only their own pools, whatever the body says (T4).
- A move to a paid key is always announced, through a designation too (T1, T2, T6, T8).
- An account only the published policy types is not deleted (T6).

## Tasks

### C1: the contract for a person's pool edit
- Acceptance: the types compile, the stub refuses with "not built yet" and writes nothing, and the document says what each side may rely on.
- Files: `internal/credsvc/personalpool_edit_wire.go` (new), `internal/cli/accounts_pool_edit_stub.go` (new), `docs/pool-management/contract-personal-edit.md` (new), `internal/credsvc/personalpool_edit_wire_test.go` (new).
- Reuses: the shape of `internal/credsvc/personalpool_wire.go`.
- Interfaces: produces `PersonalPoolEditPath = "/v1/pool/personal/edit"`; `PersonalPoolEditRequest{Op, Pool, To, Rule string; Members []string}`, `Op` one of `add`, `remove`, `rename`, `move` (`Pool` is the pool edited, and for `move` the one left; `To` is the new name or the pool joined; `Rule` goes with `add` alone); `PersonalPoolEditAnswer{Pools []PersonalPoolRecord}`, the edited records as they now stand. The document holds D5130's rules for each op. In the CLI, `personalPoolEdit(cmd *cobra.Command, req credsvc.PersonalPoolEditRequest) error`, which runs the refusals, makes the call and prints the result; the stub is its first body.
- Tests: `TestPersonalPoolEditWireRefusesAnUnknownOpAndAnExtraField`.
- Command: `go test ./internal/credsvc/ -run TestPersonalPoolEditWire -count=1 && go build ./...`
- Red step: the test does not compile before the types exist.
- Depends on: none.
- Commit: `feat(credsvc): the contract for editing a person's own pools (#6832)`
- Reviewer tier: opus with a mandatory independent review (a wire format of the credentials service).

### T1: the rules allow an empty pool and an idle token
- Acceptance: a config with a pool that has no `members` loads and writes back without the key; it may keep its credential's name (D5125). A token in no pool, a route to an empty pool and a route with no source left are warnings (D5126); a pool with members that cannot serve the model is still a problem. A craft whose access names an empty pool validates. `doctor` prints the warnings as warnings. `emptyPoolHold` gives `effortHold`'s reason.
- Files: `internal/config/craft.go`, `internal/config/craft_test.go`, `internal/config/pins.go`, `internal/config/pins_test.go`, `internal/routing/checks.go`, `internal/routing/checks_test.go`, `internal/cli/doctor_routing.go`, `internal/cli/doctor_routing_test.go`, `internal/cli/empty_pool.go` (new), `internal/cli/empty_pool_test.go` (new), `internal/settings/registry.go`, `schemas/settings.schema.json`. The tests that pin the old refusal: `internal/cli/accounts_pool_check.go`, `internal/cli/accounts_pool_check_test.go`, `internal/cli/accounts_switch_test.go`, `internal/cli/init_policy_publish_test.go`, `internal/cli/accounts_add_test.go`. Over five files: one rule, and what pins it.
- Reuses: `routing.Problems`' second result; `effortHold`; `decideEffortHold` for how it is asked outside an update.
- Interfaces: produces `emptyPoolHold(ctx context.Context, lc *localcfg.Config) string` and `emptyPoolWarnings(before, after *localcfg.Config, node *projectpolicy.Policy) []string`, D5133's lines for the pools the edit empties, `launcher-pool` routes included.
- Tests: `TestAPoolMayBeEmpty`, `TestAnEmptyPoolMayKeepItsCredentialsName`, `TestAnIdleTokenIsAWarning`, `TestARouteToAnEmptyPoolIsAWarning`, `TestAPoolThatServesNoneOfTheModelIsStillRefused`, `TestEmptyPoolWarningsNameTheNextSource` (a paid one, a free one, none, and a `launcher-pool` route). In `accounts_pool_check_test.go` the case "an account only the node types, in no pool" stays as it is and must still pass: `accountsRmPublishable` asks the published policy itself (F22), an edit of `internal/cli/accounts_pool_check.go` made here so that no level is unsafe.
- Command: `go test ./internal/config/ ./internal/routing/ ./internal/settings/ ./schemas/ -run 'Pool|Lone|Idle|Route|Settings|Schema' -count=1 & go test ./internal/cli/ -run 'TestEmptyPool|TestDoctorRouting|TestPool|TestAccountsRm|TestAccountsSwitch|TestAccountsAdd|TestPolicyPublish|TestPublishRefusal|TestLaconic' -count=1 & wait`
- Red step: `TestAPoolMayBeEmpty` fails with "a pool with no members serves nothing".
- Depends on: none.
- Commit: `feat(config): a pool may be empty, and an idle token is a warning`
- Reviewer tier: opus with a mandatory independent review (it relaxes what a published policy may hold).

### T2: take an account out, move an account
- Acceptance: `pool rm P a --shared` leaves the rest in order, or P empty; an account P does not list is refused; `pool rm P --shared` still removes P. `pool move a --to Q [--from P] --shared` is one edit of the file and one publish, with the rules of the reconciliation's **Move**. Both are refused under `emptyPoolHold`, and print `emptyPoolWarnings`. Without `--shared` both call `personalPoolEdit`. `accounts switch` prints `pool rm POOL FROM --shared` for a pooled account, and that command, then the switch, work on a routed project, for a pool named after its account too (F18).
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_move.go` (new), `internal/cli/accounts_pool_move_test.go` (new), `internal/cli/accounts_pool_test.go`, `internal/cli/accounts_switch.go`, `internal/cli/accounts_switch_test.go`, `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`, `internal/cli/agentview_sources_test.go`, `internal/cli/root.go`, `internal/cli/report_exempt.go`, `internal/cli/noprompt_harness_test.go`, `scripts/live-checks/lib/fugaro-surface.tsv`, `website/content/cli-reference.md` (generated). Over five files: the switch's sentence is pinned in two, and a new command's rows in the last five.
- Reuses: `accountsPoolWrite`, `config.ValidatePoolPaths`, `yamledit.RemoveSeqItemFieldByKey`.
- Interfaces: consumes C1's `personalPoolEdit`, T1's two functions and T7's `[]*namedPool`.
- Tests: `TestPoolRmTakesOneAccountOut`, `TestPoolRmOfTheLastAccountLeavesThePool`, `TestPoolRmRefusesAnAccountThePoolDoesNotList`, `TestPoolMoveIsOneWrite`, `TestPoolMoveNeedsFromWhenTwoPoolsList`, `TestPoolMoveRefusesTheOtherHalf`, `TestPoolCommandsRefuseAnEmptyPoolBeforeTheUpdate`, `TestNoTerminalPoolMovePublishesBothPools`, `TestAccountsSwitchHintWorksOnARoutedProject` (also for a pool of one named after its account).
- Command: `go test ./internal/cli/ -run 'TestPool|TestEveryStageRead|TestEveryConfigWrite|TestNoTerminal|TestOwnEdit|TestAccountsSwitch|TestLaconic|TestMessagesAreLaconic|TestEveryCommand|TestEveryWriting|TestExemptCommands|Docs' -count=1 & go test ./ee/clidoc ./scripts -run 'TestCliReferenceIsCurrent|TestLiveCheckCLISurface' -count=1 & wait`
- Red step: `TestPoolRmTakesOneAccountOut` fails on the argument count.
- Depends on: C1, for `personalPoolEdit`; T1, for the rules its tests assert; T7, for the publish of several named pools.
- Commit: `feat(accounts): take an account out of a pool, or move it to another`
- Reviewer tier: standard.

### T3: rename a shared pool
- Acceptance: `pool rename OLD NEW --shared` does D5128's four steps in order, with its refusals, its rerun and its printed lines. The pool keeps everything either document holds for it, an empty one too. It is refused, with the runs and their launchers listed, while `creds.PoolUsers` finds one, when that read fails, and in an agent's session (D5136). Run again after a stop between any two steps, it finishes, with a live designated run too. It does not call `runAfterWrite`. Without `--shared` it calls `personalPoolEdit`. The help of `accounts rm` says a pool it empties stays.
- Files: `internal/cli/accounts_pool.go` (the registration), `internal/cli/accounts_pool_rename.go` (new), `internal/cli/accounts_pool_rename_test.go` (new), `internal/cli/accounts_pool_test.go` (the list of subcommands), `internal/cli/accounts_rm.go` (the help text alone), `internal/cli/agentview_sources_test.go` (its lists of functions that load or write the config), `internal/cli/root.go`, `internal/cli/report_exempt.go`, `internal/cli/noprompt_harness_test.go`, `scripts/live-checks/lib/fugaro-surface.tsv`, `website/content/cli-reference.md` (generated).
- Reuses: `task.DisplayRuns` for the list of runs, as `accountsRmServed` does; `readPolicyNode`, `checkPolicyBytes` and `PutIfMatch` for the policy's write, as `effortPublishStage.Apply` does; `publishProjectConfig`, and T6's conflict in its dry run; the block writer of `fugaro routing set`.
- Interfaces: consumes `creds.PoolUsers`, `creds.PoolUser`, `creds.PersonalPoolNamed` and `creds.RenameDesignations` (T4).
- Tests: `TestPoolRenameRewritesRoutesAndCrafts`, `TestPoolRenameRefusesWhileARunMayUseIt` (live and named, live through a designation, paused), `TestPoolRenameRefusesWhenTheRunsCannotBeRead`, `TestPoolRenameFinishesAfterAStop` (between each two steps), `TestPoolRenameStoppedAfterThePolicyIsNotReversed` (another publish, then the rerun), `TestAnAgentsPublishAfterAPoolRenameKeepsIt`, `TestPoolRenameRefusesAnUnpublishedMemberEdit` (a held empty pool too), `TestPoolRenameRerunFinishesWithALiveDesignatedRun`, `TestPoolRenameKeepsWhatOnlyThePolicyHolds` (owner, users, principal, `legacy_open`, routes, a craft), `TestPoolRenameOfAPoolOneDocumentHolds`, `TestPoolRenameOfAnUnknownPoolMovesNothing`, `TestPoolRenameRefusesATakenName` (the config, the published policy, a person's own pool), `TestPoolRenameRefusesAnAgentSession`, `TestPoolRenamePublishesNothingElseThatWaits`.
- Command: `go test ./internal/cli/ -run 'TestPool|TestAnAgentsPublish|TestEveryStageRead|TestEveryConfigWrite|TestLaconic|TestMessagesAreLaconic|TestEveryCommand|TestEveryWriting|TestExemptCommands|Docs' -count=1 & go test ./ee/clidoc ./scripts -run 'TestCliReferenceIsCurrent|TestLiveCheckCLISurface' -count=1 & wait`
- Red step: `TestPoolRenameRewritesRoutesAndCrafts` fails: no such command.
- Depends on: T2, for the files both write; T4, for the behaviour of `PoolUsers`; T6, for `accounts_rm.go`, which both write, and for the conflict its dry run reports.
- Commit: `feat(accounts): rename a shared pool`
- Reviewer tier: opus with a mandatory independent review (it writes other people's designations).

### T4: the service edits a person's pools
- Acceptance: the route does the four edits as D5130 says. Two adds at once keep both members. No reader sees an account in neither pool, or a designation of a pool that is gone. An unreadable record beside the edited one survives byte for byte. A rename refuses while the caller's own run may use the pool. A name the policy publishes, another person's container, a run identity and a service account are refused, as on the old routes, which are unchanged.
- Files: `internal/creds/pool_users.go` (new), `internal/creds/pool_users_test.go` (new), `internal/credsvc/personalpool_edit.go` (new), `internal/credsvc/personalpool_edit_test.go` (new), `internal/credsvc/server.go`, `internal/credsvc/scope_installation.go`, `internal/credsvc/scope_installation_test.go`, `internal/credsvc/scope_workspace_test.go`, `internal/credsvc/slip_test.go`, `internal/credsvc/mobile_e2e_test.go`. Over five files: a new route is listed in the last six.
- Reuses: `personalPoolCaller`, `personalPoolRecord`, `checkPersonalPool`, `cas` in `internal/creds`; for an outcome, a day scan of its own in `internal/creds` over the days `Authenticator.checkLive` reads (that method is in `internal/credsvc`, which imports this package).
- Interfaces: consumes C1's wire. Produces `creds.PoolUsers(ctx context.Context, db DB, pool string, owner *routing.Principal, now time.Time) (live, paused []creds.PoolUser, err error)`, where `PoolUser` is a `creds.Run` with its `Launcher routing.Principal`, `owner` nil for a shared pool; `creds.PersonalPoolNamed(ctx context.Context, db DB, name string) (bool, error)`; and `creds.RenameDesignations(ctx context.Context, db DB, project, from, to string, keepOwn bool) (moved, kept int, err error)`: with `keepOwn` it leaves a person who has a pool of their own named `from`. The caller calls it only once the policy holds `to`.
- Tests: `TestPersonalPoolEditTwoAddsKeepBoth`, `TestPersonalPoolEditMoveIsOneWrite`, `TestPersonalPoolEditRenameNeverLeavesADesignationBehind` (stopped at each write, then repeated), `TestPersonalPoolEditRenameRefusesATakenName`, `TestPersonalPoolEditKeepsAnUnreadableSibling`, `TestPersonalPoolEditRenamesAHiddenPool` (its designation stays), `TestRenameDesignationsKeepOwn` (both values), `TestPersonalPoolNamed`, `TestPersonalPoolEditRefusesAnothersContainer`, `TestPersonalPoolEditRefusesWhileARunMayUseIt`, `TestPoolUsersFindsARunByItsDesignation`, `TestPoolUsersLeavesOutWhatEnded` (an outcome, an expired slip, a resumed and a cancelled pause), `TestPoolUsersRefusesABadNeededField`, `TestPoolUsersSkipsAFieldItDoesNotKnow`, `TestPoolUsersFindsAPauseByItsDesignation`.
- Command: `go test ./internal/creds/ -run 'TestPoolUsers|TestDesignation|TestRenameDesignations|TestPersonalPoolNamed' -count=1 & go test ./internal/credsvc/ -run 'TestPersonalPool|TestInstallationScope|TestScope|TestAScope|TestWorkspaceMode|TestServedRoutes|TestMobileE2ETheMount' -count=1 & wait`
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
- Command: `go test ./internal/cli/ -run 'TestALaunch|TestARetired|TestRunGrants|TestLaconic' -count=1`
- Red step: `TestALaunchOnAnEmptyPoolIsRefused` launches.
- Depends on: T1, whose rules its fixtures need.
- Commit: `feat(run): refuse a launch whose only pool is empty`
- Reviewer tier: standard.

### T6: `accounts rm` keeps the pool and never refuses late
- Acceptance: removing a pool's last account leaves the pool, routed or not, prints `emptyPoolWarnings`, and is refused under `emptyPoolHold`. With a conflict in the project document, an install that would be refused, a no-terminal publish that needs a confirmation, a published craft that names the account, or an account only the published policy types, it refuses first, and the bundle, the file and the secret are untouched (D5131).
- Files: `internal/cli/projectcfg_publish.go`, `internal/cli/accounts_rm.go`, `internal/cli/accounts_rm_test.go`, `internal/cli/accounts_pool_check.go`, `internal/cli/accounts_pool_check_test.go`.
- Reuses: `publishProjectConfig` with `DryRun`, `settlePublishedCatalog`, `installOptions`, `policyLoosening`, `publishedPolicyOf`.
- Interfaces: consumes T1's two functions. Produces `projectPublishResult.Conflict error`, set beside `Pending` by a dry run that meets a `projectConflictError` (F32). `accountsRmPoolMember` returns the pools it empties beside those it keeps; none is removed.
- Tests: `TestAccountsRmOfTheLastAccountLeavesThePool`, `TestAccountsRmOfARoutedPoolsLastAccount`, `TestAccountsRmDeletesNothingOnALateRefusal` (one case for each of the three), `TestAccountsRmRefusesAPublishedCraftThatNamesIt`.
- Command: `go test ./internal/cli/ -run 'TestAccountsRm|TestPublishRefusal|TestLaconic|TestMessagesAreLaconic' -count=1`
- Red step: `TestAccountsRmDeletesNothingOnALateRefusal` finds the secret deleted.
- Depends on: T1, for the rules its tests assert.
- Commit: `fix(accounts): rm leaves an emptied pool, and refuses before it deletes (#6828, #6829)`
- Reviewer tier: opus with a mandatory independent review (it deletes a credential).

### T7: what a publish says about a pool
- Acceptance: a pool whose config states no strategy keeps the published one, at a terminal and without one (D5121). While the hold of D5135 stands, a pool the file holds empty leaves the published pool as it is, with one line, and a credential that pool lists stays published and its removal stays recorded; `fugaro update`'s own policy stage holds. Publishing an unchanged empty pool a second time writes nothing (D5134). With no terminal, a publish carries every pool the command names and nothing else waiting (D5129).
- Files: `internal/cli/project_cmd.go`, `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_publish_test.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_named.go`, `internal/cli/init_policy_named_test.go`, `internal/cli/init.go`, `internal/cli/after_write.go`, `internal/cli/accounts_pool.go` (its one `Named:` argument), `internal/localcfg/localcfg.go`. Over five files: the two values are carried through all of them.
- Reuses: `publishedCraftPools`, for every pool the policy holds and outside its `!sharedByProject` branch (F29); `SetEffortHold` and `decideEffortHold` as the pattern of the hold.
- Interfaces: consumes `emptyPoolHold`. `afterWriteChange.Named`, `initOptions.named` and `policyMigration.pool` become `[]*namedPool`, and `ownEdit` applies each. Produces `SetEmptyPoolHold(why string)` and `EmptyPoolHold() (why string, decided bool)` on `localcfg.Config`.
- Tests: `TestPublishKeepsThePublishedStrategy` (an owned pool, and one of the project's own), `TestPublishKeepsACredentialAHeldPoolLists`, `TestPublishHoldsAnEmptyPoolBeforeTheUpdate`, `TestUpdatesPolicyStageHoldsAnEmptyPool`, `TestPublishOfAnEmptyPoolSettles`, `TestNoTerminalPublishCarriesTwoNamedPools`.
- Command: `go test ./internal/cli/ -run 'TestPublish|TestUpdatesPolicyStage|TestNoTerminal|TestOwnEdit' -count=1`
- Red step: `TestPublishKeepsThePublishedStrategy` finds failover.
- Depends on: T1, for the hold and for `init_policy_publish_test.go`, which both write.
- Commit: `fix(policy): a publish keeps a pool's strategy, and holds an empty one (#6827)`
- Reviewer tier: opus with a mandatory independent review (it changes the published policy).

### T8: a person's own pools use the edit
- Acceptance: with the service's fake, `pool add` and `accounts add` on a person's own pools each make one edit call and never send a whole list; `pool set` still does. `personalPoolEditCall` makes the call for each of the four ops, works out the pool when `--from` is left out, and prints D5133's line when a pool is left empty. An agent's session is refused before a call. A 404 says "run `fugaro update`".
- Files: `internal/cli/accounts_pool_personal.go`, `internal/cli/accounts_pool_personal_edit.go` (new), `internal/cli/accounts_pool_personal_test.go`, `internal/cli/accounts_teammate_test.go`, `internal/cli/personal_pools_default_end_to_end_test.go`.
- Reuses: `personalPoolCall`, `secretsIntakeRefusal`, `personalPoolConfig`.
- Interfaces: consumes C1's wire. Produces `personalPoolEditCall`, which I1 puts behind `personalPoolEdit`.
- Tests: `TestPersonalPoolAddSendsOneEdit`, `TestAccountsAddJoinsThePoolByAnEdit`, `TestPersonalPoolEditCallOfEachOp`, `TestPersonalPoolEditSaysAPoolIsEmpty`, `TestPersonalPoolEditOnAnOlderService`, `TestPersonalPoolEditRefusesAnAgentSession`.
- Command: `go test ./internal/cli/ -run 'TestPersonalPool|TestAPerson|TestTeammate|TestAccountsAdd|TestLaconic' -count=1`
- Red step: `TestPersonalPoolAddSendsOneEdit` sees a whole list sent.
- Depends on: C1, for the wire; T4, since `TestPersonalPoolsByDefaultEndToEnd` runs `accounts add` against the real handler.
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

### T10: `fugaro update` publishes a held empty pool
- Acceptance: on an installation at the previous version, one `fugaro update` with an empty pool in the file ends with it empty in the published policy, in both blocks, and with the held removals published and cleared from the file. The policy is readable by the release behind until the images and the service moved. An agent's session does the same and leaves the efforts (D5135).
- Files: `internal/cli/update_effort_publish_stage.go`, `internal/cli/update_empty_pool_publish_test.go` (new).
- Reuses: `effortPublishStage`: its read, its patch under the ETag and its record of the generation; `clearReconciledRemovals`, which already keeps a name the policy still holds.
- Interfaces: consumes T7's `EmptyPoolHold` and T1's `emptyPoolHold`.
- Tests: `TestUpdatePublishesAHeldEmptyPool`, `TestUpdateAfterAnUnappliedAccountsRm`, `TestUpdateInAnAgentSessionPublishesTheEmptyPoolAlone`.
- Command: `go test ./internal/cli/ -run 'TestUpdatePublishes|TestUpdateAfterAn|TestUpdateInAn|TestEffort|TestUpdateEffort|TestLaconic' -count=1`
- Red step: `TestUpdatePublishesAHeldEmptyPool` finds the old members published.
- Depends on: T7, whose hold it lifts.
- Commit: `feat(update): publish an empty pool once every reader can read it`
- Reviewer tier: opus with a mandatory independent review (it changes the published policy).

### I1: join the sides, and the documents
- Acceptance: the stub is gone and `personalPoolEdit` calls T8's code; an end-to-end test drives the CLI against the real service handler for add, remove, move and rename, and for two adds at once. The documents say what the commands do.
- Files: `internal/cli/accounts_pool_edit_stub.go` (deleted), `internal/cli/accounts_pool_personal_edit.go`, `internal/cli/pool_management_end_to_end_test.go` (new), `docs/project-claude-accounts.md` (§2, §13), `docs/policy-migration.md`, `docs/gcp-live-checklist.md` (Check 1740), `docs/releases/v0.50.0.md` (its lines, if the file exists by then).
- Reuses: the rig of `internal/cli/personal_pools_default_end_to_end_test.go`.
- Interfaces: consumes all of the above.
- Tests: `TestPoolManagementEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestPoolManagementEndToEnd|TestPersonalPool|Docs' -count=1`
- Red step: the end-to-end test meets the stub's refusal.
- Depends on: C1, T2, T3, T4, T8 (it wires them); T5, T6, T7, T9 and T10, whose behaviour it documents and whose checklist it edits.
- Commit: `feat(accounts): pool management, end to end`
- Reviewer tier: opus with a mandatory independent review.

## Parallel execution

- Level 1: C1, T1, T9. Level 2: T4, T5, T6, T7. Level 3: T2, T8, T10. Level 4: T3. Level 5: I1.
- Critical path: T1, T7, T2, T3, I1.

One edge is broken, by C1, and joined again by I1: T2 needed T8, but it needs a function to call, not what the call does.

The graph carries C1 and I1 as ordinary tasks and records no broken edge: `fugaro plan graph` accepts none while T4, the contract's provider, waits on C1, and T4 must wait for the types it compiles against.

Edges kept:

- T2, T5, T6 and T7 on T1: their fixtures hold an empty pool, which only T1's rules load.
- T2 on T7: its no-terminal test asserts what the publish writes, and both write `accounts_pool.go`.
- T3 on T2: shared files. T3 on T4: its tests assert which runs block. T3 on T6: the conflict its dry run reports, and one file.
- T8 on T4: an existing test of T8's drives the real handler.
- T10 on T7: it lifts the hold T7 builds.

Shared files, none within a level:

| File | Writers, by level |
| --- | --- |
| `internal/cli/accounts_pool.go` | T7 (2), T2 (3), T3 (4) |
| `internal/cli/accounts_pool_test.go`, `agentview_sources_test.go`, `root.go`, `report_exempt.go`, `noprompt_harness_test.go`, `fugaro-surface.tsv`, `cli-reference.md` | T2 (3), T3 (4) |
| `internal/cli/accounts_rm.go` | T6 (2), T3 (4) |
| `internal/cli/accounts_pool_check.go`, `accounts_pool_check_test.go` | T1 (1), T6 (2) |
| `internal/cli/accounts_switch_test.go` | T1 (1), T2 (3) |
| `internal/cli/init_policy_publish_test.go` | T1 (1), T7 (2) |
| `internal/cli/accounts_pool_personal_edit.go` | T8 (3), I1 (5) |
| `docs/gcp-live-checklist.md` | T9 (1), I1 (5) |

Contract changes anticipated: none. A person's pools sit under one node, so a rename and a move are one conditional write of it.

Estimate: `fugaro plan graph` 0.48.0 read the graph with no refusal, five levels and a critical path of five tasks, and printed no estimate line.

## Checks

- Check 1740, run by the owner after the release: on the sandbox, move an account between two shared pools, empty one, launch on it, refill it, rename it, and rename a pool of one's own. It settles U1, and needs a release build: a development build always holds an empty pool.

## After deploy

`fugaro update` moves the credentials service and the images; until then the commands that empty a shared pool refuse and name it. No other step.

## Considered and declined

- Publishing an empty pool only under `model_routing.pools`: an update is required instead (D5124).
- A new policy version: nothing new to enforce.
- An alias from the old name to the new one: the rename is refused while a run holds the old name.
- `accounts switch` rewriting the pools itself: its printed command now works.
- Relabelling contributed tokens (D5132).
