# Implementation plan: removing one pool member

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. T1, T2 and T3 are approved (2026-12-25, Dimi); none is started. D5090 to D5092 shaped the plan.

## Conventions

- Always: targeted tests, `//fugaro:labels accounts` on a new test file, messages under 140 characters (a routing problem's own text excepted).
- Ask first: any behaviour beyond D5090 to D5094.
- Never: a confirmation, a change to the credentials service or its wire format, a live call by an agent, a secret-shaped literal in a test.

## Review focus

- The check judges the edit in an agent's session, not the published config (T1, T3).
- A refused `accounts rm` has deleted nothing: the bundle entry, the config and the secret are as they were (T1).
- A config left by the old deadlock (saved without the member, not published) is still finished by `accounts rm` (T1).
- `pool add` with no terminal does not publish another member waiting in the file, and does not drop one only the node has (T2).
- A config that already has a routing problem can still be repaired by the pool commands (T3).

## Tasks

### T1: `accounts rm` drops the member, and checks before it deletes
- Acceptance: with pool `paid: [a, b]`, `accounts rm a` leaves `[b]` in the file and on the node, removes the account and its secret, and its sentence names the pool and the member kept. It does so for every such pool, and for a key credential. When the publish would refuse the result, it refuses first with "nothing was written", and the bundle, the file and the secret are untouched. The cases: the emptied pool is still routed, with and without a published node; the members left do not serve a routed model; a pool only the node holds lists the account, with its other members defined here and not; the node is newer than the file.
- Files: `internal/cli/accounts_rm.go`, `internal/cli/accounts_rm_test.go`, `internal/cli/accounts_pool_check.go` (new), `internal/cli/accounts_pool_check_test.go` (new), `internal/cli/testdata/laconic_allowlist.txt` (the old refusal's line out), `internal/cli/laconic_census_test.go` (`laconicAllowlistMax` down by one), and Check 631, whose `step_rm_refusal` expects the old refusal: `scripts/live-checks/check631.sh`, `scripts/live-checks/check631_test.sh` and its section and table row in `docs/gcp-live-checklist.md` (which keep naming `accounts pool rm`: `docs_model_crafts_checks_test.go` pins it). Over five files: the rest pin the sentence this task removes.
- Reuses: `yamledit.UpsertSeqItemListByKey`; `policyMigrateStage.plan`, on an engine over `newInitRun`, with the project set but **not** through `setProject` (its agent overlay hides the edit), and without `installOptions` (`plan` reads no spec). `plan` may change the config it is given, so it gets its own copy, parsed with `localcfg.ParseAt(os.Getenv, path, doc)` as `nameOwnEdit` does: `TestEveryStageReadGoesThroughTheLoader` refuses a new caller of `Parse` or `ParseJoined`. `plan` applies `routingForPublish`; a 0.42.2 pool of one must still pass, as it does in the stage (`givePoolsOfOneTheProject`).
- Interfaces: produces `publishRefusal(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config, path string, doc []byte) (newer bool, err error)`. `err` is the stage's reason, worded as D5092 says, and nil when the publish of `doc` would be planned or skipped; `newer` is true when the node is newer than the file, which `accounts rm` alone refuses on. `accounts rm` words the node-only pool itself, from the published node, before it asks, and only where `node_removals.pools` does not name the pool. `accountsRmPlan` gains the pools it drops the member from.
- Tests: `TestAccountsRmDropsTheMemberFromAPoolThatKeepsOthers`, `TestAccountsRmDropsAKeyMember`, `TestAccountsRmDeletesNothingThePublishWouldRefuse` (one case per state above, the secret seeded by `r.add`), `TestAccountsRmFinishesASavedDrop`, `TestAccountsRmTwoStrandedTokensNameAPool`, `TestAccountsRmPassesAPoolRemovalStillWaiting`, `TestPublishRefusalPassesAPoolOfOne`. The first two replace `TestAccountsRmRefusesWhileAPoolStillListsTheCredential` and `TestAccountsRmRefusesAPoolMember`.
- Command: `go test ./internal/cli/ -run 'TestAccountsRm|TestPublishRefusal|TestEveryStage|TestLaconic|TestMessagesAreLaconic|Docs' -count=1`, and beside it `bash scripts/live-checks/check631_test.sh`
- Red step: `TestAccountsRmDropsTheMemberFromAPoolThatKeepsOthers` fails with "is still a member of"; `TestAccountsRmDeletesNothingThePublishWouldRefuse` finds the secret deleted.
- Depends on: none.
- Commit: `fix(accounts): rm drops the account from its pools, and checks before it deletes (#6677)`
- Reviewer tier: opus with a mandatory independent review (it deletes a credential).

### T2: `pool add` adds, `pool set` replaces
- Acceptance: `pool add P c` on `[a, b]` leaves `[a, b, c]`, shared or own; `pool add P b` changes nothing; `pool set P b a` leaves `[b, a]`. `pool set` refuses a pool that does not exist and an empty list, with nothing written. With no terminal, the node gets D5094's list. `accounts switch` and the `pools.*.members` settings row print `pool set`; for a pool of one, the switch prints it with TO.
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_personal.go`, `internal/cli/init_policy_named.go`, `internal/cli/accounts_switch.go`, `internal/cli/writers_pools.go`, `internal/cli/root.go` and `internal/cli/report_exempt.go` (the command's rows); the tests `accounts_pool_test.go`, `accounts_pool_personal_test.go`, `accounts_pool_owner_test.go`, `accounts_switch_test.go`, `init_policy_named_test.go`, `noprompt_harness_test.go` and `agentview_sources_test.go` (a row for a new function that parses the config) in `internal/cli/`; `docs/project-claude-accounts.md` (§13, whose sentence that an agent's session is refused the shared writes is false today: D3425), `docs/policy-migration.md`, `internal/credsvc/personalpool_route.go` (one comment: the whole-list idiom is `pool set`'s now), the skills `plugin/skills/setup/reference/managed.md` and `plugin/skills/working/SKILL.md` (they list the pool commands), `website/content/cli-reference.md` (generated: `go run ./ee/clidoc`) and `scripts/live-checks/lib/fugaro-surface.tsv` (generated: `go test ./scripts -run TestLiveCheckCLISurface -update-live-check-surface`). Over five files: a new command must enter every registry in the change that adds it.
- Reuses: `personalPoolWithMember` for the union; `accountsPoolWrite`; `accountsPoolPersonalReadDo`.
- Interfaces: `namedPool` gains `adds []string`, the members an `add` names, and `into` takes the node before the merge as well; `pool set` keeps `members` in `keys`. In `accounts_switch.go` only the command handed to the sentence changes, never the sentence: its line in `laconic_allowlist.txt` is T1's file.
- Tests: `TestPoolAddKeepsTheMembersItDoesNotName`, `TestPoolSetReplacesTheWholeMemberListInPlace` (today's `TestPoolAddReplacesTheWholeMemberListInPlace`, moved), `TestPoolSetRefusesAnUnknownPoolAndAnEmptyList`, `TestPersonalPoolAddAndSet`, `TestNoTerminalPoolAddPublishesOnlyTheNamedMember` (a second waiting member stays out; a member only the node has stays, also when the file does not hold the pool), `TestAccountsSwitchNamesPoolSet`. `TestAPersonCreatesTheirOwnPool`, `TestNoTerminalPoolAddPublishesTheWaitingNamedMember`, `TestPoolArgvFillsTheSegmentPlaceholder` and `TestPoolWritersAreRegisteredAndDisjoint` change what they expect.
- Command: `go test ./internal/cli/ -run 'TestPool|TestAccountsPool|TestAPerson|TestPersonalPool|TestNoTerminal|TestOwnEdit|TestAccountsSwitch|TestConfigOwnership|TestLaconic|TestMessagesAreLaconic|TestEveryCommand|TestEveryStage|TestEveryWriting|TestEveryMutating|TestExemptCommands|TestJSONFixture|Docs' -count=1`, and beside it `go test ./internal/settings/ ./ee/clidoc ./scripts ./plugin/... -run 'Writer|TestCliReferenceIsCurrent|TestLiveCheckCLISurface|Skill' -count=1`
- Red step: `TestPoolAddKeepsTheMembersItDoesNotName` finds `[c]`.
- Depends on: none.
- Commit: `feat(accounts): pool add adds, pool set replaces the list (#6677)`
- Reviewer tier: opus with a mandatory independent review (it changes what a no-terminal publish writes).

### T3: the pool commands check first, and the documents say it all
- Acceptance: on a project with a routing table, with `--shared`: `pool set` that leaves a token in no pool, `pool rm` of a routed pool or of a token's only pool, and `pool add` of a member the table's rules refuse, each refuse with the reason, and the file is unchanged. An edit of a config the publish already refuses is saved, and the publish then names what is still wrong, as today. The help of `accounts rm` and §2 of `docs/project-claude-accounts.md` say what happens to the account's pools.
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_check_test.go`, `internal/cli/accounts_rm.go` (the help text alone), `docs/project-claude-accounts.md`, `website/content/cli-reference.md` (generated).
- Reuses: T1's `publishRefusal`, asked in `accountsPoolWrite` of `settingsEdit.New`, and of `Old` only when `New` is refused. It takes the bytes and parses them itself. The hint naming `accounts rm` is added here, not in `publishRefusal`.
- Interfaces: consumes `publishRefusal` (T1) and `pool set` (T2).
- Tests: `TestPoolSetRefusesToStrandAToken`, `TestPoolSetRefusesToStrandATokenInAnAgentSession`, `TestPoolRmRefusesARoutedPool`, `TestPoolAddRefusesAMemberTheTableRefuses` (an OpenRouter member whose provider claims a routed Claude model), `TestPoolEditRepairsOneProblemAtATime`.
- Command: `go test ./internal/cli/ -run 'TestPool|TestAccountsPool|TestAccountsRm|TestNoTerminal|TestLaconic|TestMessagesAreLaconic|Docs' -count=1`, and beside it `go test ./ee/clidoc -run TestCliReferenceIsCurrent -count=1`
- Red step: `TestPoolSetRefusesToStrandAToken` finds the file changed.
- Depends on: T1, for the check's behaviour; T2, for `pool set` and `internal/cli/accounts_pool.go`, which both write.
- Commit: `fix(accounts): the pool commands refuse what the publish would (#6677)`
- Reviewer tier: standard.

## Parallel execution

- Levels: T1 and T2 together, then T3. Critical path: T2, T3 by size (T1, T3 is as long in tasks).
- Edges broken: none. The pass is on (`planning.decoupling`). T1 to T3 is behaviour: T3's tests assert what the check finds. T2 to T3 is one file and the new command.
- Shared files: `accounts_rm.go` and `accounts_pool_check_test.go` (T1, T3); `accounts_pool.go`, `docs/project-claude-accounts.md` and `cli-reference.md` (T2, T3). None is shared within a level: T1 leaves the help text to T3 so that it does not regenerate `cli-reference.md` beside T2.
- Contract changes anticipated: none.

Estimate: `fugaro plan graph` 0.48.0 read the graph with no refusal and printed no estimate line.

## Checks

None. The rig runs the real publish and the real delete against fakes; a live check would delete a real token to learn nothing more.

## After deploy

No step: the change is in the CLI. The release notes must say that `accounts pool add` now adds, and that `accounts pool set` replaces.

## Considered and declined

- `pool add --replace` (D5090).
- Adding `--owner`, `--rule` and the rest to `pool set`: `pool add` sets them.
- Making `--allow-user` additive: not asked for.
- A command that drops one shared member and keeps the account: `pool set` does it.
- Fixing `accounts switch` for a pooled account (O1).
- A check of the routing table alone (F14).
