# Implementation plan: removing one pool member

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

Nothing is implemented. **No task is approved**: each needs the owner's explicit go. D5090 to D5092 shaped the plan.

## Conventions

- Always: targeted tests, `//fugaro:labels accounts` on a new test file, messages under 140 characters (a routing problem's own text excepted).
- Ask first: any behaviour beyond D5090 to D5094.
- Never: a confirmation, a change to the credentials service or its wire format, a live call by an agent, a secret-shaped literal in a test.

## Review focus

- A refused `accounts rm` has deleted nothing: the bundle entry, the config and the secret are as they were (T1).
- A config left by the old deadlock (saved without the member, not published) is still finished by `accounts rm` (T1).
- `pool add` with no terminal does not publish another member waiting in the file, and does not drop one only the node has (T2).
- A config that already has a routing problem can still be repaired by the pool commands (T3).

## Tasks

### T1: `accounts rm` drops the member, and checks before it deletes
- Acceptance: with pool `paid: [a, b]`, `accounts rm a` leaves `[b]` in the file and on the node, removes the account and its secret, and its sentence names the pool and the member kept. It does so for every such pool, and for a key credential. When the table the publish would write has a problem (the emptied pool is still routed; the members left do not serve a routed model), it refuses with "nothing was written", and the bundle, the file and the secret are untouched.
- Files: `internal/cli/accounts_rm.go`, `internal/cli/accounts_rm_test.go`, `internal/cli/accounts_pool_check.go` (new), `internal/cli/accounts_pool_check_test.go` (new), `internal/cli/init_policy_publish.go` (the routing problems of a build, made callable), `internal/cli/testdata/laconic_allowlist.txt` (the old refusal's line out) and `internal/cli/laconic_census_test.go` (`laconicAllowlistMax` down by one). Over five files: the last two are one-line edits.
- Reuses: `yamledit.UpsertSeqItemListByKey`; `readPolicyNode`, `buildProjectPolicy`, `modelRoutingForPublish` and `ModelRoutingProblems`, the calls `policyNodeForPublish` makes.
- Interfaces: produces `poolEditProblems(ctx context.Context, before, after *localcfg.Config) (introduced, all []routing.Problem)`, both empty where the check cannot be made, and `poolEditRefusal(problems []routing.Problem) error`, nil for none. Two problems are the same when `Code`, `Path` and `Message` are. `accountsRmPlan` gains the pools it drops the member from.
- Tests: `TestAccountsRmDropsTheMemberFromAPoolThatKeepsOthers`, `TestAccountsRmDropsAKeyMember`, `TestAccountsRmRefusesARoutedPoolItWouldEmpty` (the secret seeded by `r.add`, as in `TestAccountsRmDeletesTheSecretAndConverges`), `TestAccountsRmRefusesAPoolLeftServingNothing`, `TestAccountsRmFinishesASavedDrop`, `TestPoolEditProblems`. The first two replace `TestAccountsRmRefusesWhileAPoolStillListsTheCredential` and `TestAccountsRmRefusesAPoolMember`.
- Command: `go test ./internal/cli/ -run 'TestAccountsRm|TestPoolEditProblems|TestLaconic|TestMessagesAreLaconic' -count=1`
- Red step: `TestAccountsRmDropsTheMemberFromAPoolThatKeepsOthers` fails with "is still a member of"; `TestAccountsRmRefusesARoutedPoolItWouldEmpty` finds the secret deleted.
- Depends on: none.
- Commit: `fix(accounts): rm drops the account from its pools, and checks before it deletes (#6677)`
- Reviewer tier: opus with a mandatory independent review (it deletes a credential).

### T2: `pool add` adds, `pool set` replaces
- Acceptance: `pool add P c` on `[a, b]` leaves `[a, b, c]`, shared or own; `pool add P b` changes nothing; `pool set P b a` leaves `[b, a]`. `pool set` refuses a pool that does not exist and an empty list, with nothing written. With no terminal, the node gets D5094's list. `accounts switch` and the `pools.*.members` settings row print `pool set`.
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_personal.go`, `internal/cli/init_policy_named.go`, `internal/cli/accounts_switch.go`, `internal/cli/writers_pools.go`, `internal/cli/root.go` and `internal/cli/report_exempt.go` (the command's rows); the tests `accounts_pool_test.go`, `accounts_pool_personal_test.go`, `accounts_pool_owner_test.go`, `accounts_switch_test.go`, `init_policy_named_test.go` and `noprompt_harness_test.go` in `internal/cli/`; `docs/project-claude-accounts.md` (§13), `docs/policy-migration.md`, `website/content/cli-reference.md` (generated: `go run ./ee/clidoc`) and `scripts/live-checks/lib/fugaro-surface.tsv` (generated: `go test ./scripts -run TestLiveCheckCLISurface -update-live-check-surface`). Over five files: a new command must enter every registry in the change that adds it.
- Reuses: `personalPoolWithMember` for the union; `accountsPoolWrite`; `accountsPoolPersonalReadDo`.
- Interfaces: `namedPool` gains `adds []string`, the members an `add` names; `pool set` keeps `members` in `keys`.
- Tests: `TestPoolAddKeepsTheMembersItDoesNotName`, `TestPoolSetReplacesTheWholeMemberListInPlace` (today's `TestPoolAddReplacesTheWholeMemberListInPlace`, moved), `TestPoolSetRefusesAnUnknownPoolAndAnEmptyList`, `TestPersonalPoolAddAndSet`, `TestNoTerminalPoolAddPublishesOnlyTheNamedMember` (a second waiting member stays out; a member only the node has stays). `TestAPersonCreatesTheirOwnPool`, `TestNoTerminalPoolAddPublishesTheWaitingNamedMember` and `TestPoolArgvFillsTheSegmentPlaceholder` change their expected lists.
- Command: `go test ./internal/cli/ -run 'TestPool|TestAccountsPool|TestAPerson|TestPersonalPool|TestNoTerminal|TestOwnEdit|TestAccountsSwitch|TestConfigOwnership|TestLaconic|TestMessagesAreLaconic|TestEveryCommand|TestEveryMutating|TestExemptCommands|TestJSONFixture|Docs' -count=1`, and beside it `go test ./internal/settings/ ./ee/clidoc ./scripts -run 'Writer|TestCliReferenceIsCurrent|TestLiveCheckCLISurface' -count=1`
- Red step: `TestPoolAddKeepsTheMembersItDoesNotName` finds `[c]`.
- Depends on: none.
- Commit: `feat(accounts): pool add adds, pool set replaces the list (#6677)`
- Reviewer tier: opus with a mandatory independent review (it changes what a no-terminal publish writes).

### T3: the pool commands check first, and the documents say it all
- Acceptance: on a project with a routing table, `pool set` that leaves a token in no pool, and `pool rm --shared` of a routed pool or of a token's only pool, refuse with the reason and the fix, and the file is unchanged. A pool edit on a config that already has another routing problem still goes through. The help of `accounts rm` and §2 of `docs/project-claude-accounts.md` say what happens to the account's pools.
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_check_test.go`, `internal/cli/accounts_rm.go` (the help text alone), `docs/project-claude-accounts.md`, `website/content/cli-reference.md` (generated).
- Reuses: T1's check, called where both shared writes have their bytes and have written nothing.
- Interfaces: consumes `poolEditProblems` and `poolEditRefusal` (T1), and `pool set` (T2).
- Tests: `TestPoolSetRefusesToStrandAToken`, `TestPoolRmRefusesARoutedPool`, `TestPoolEditRepairsOneProblemAtATime`.
- Command: `go test ./internal/cli/ -run 'TestPool|TestAccountsPool|TestAccountsRm|TestLaconic|TestMessagesAreLaconic|Docs' -count=1`, and beside it `go test ./ee/clidoc -run TestCliReferenceIsCurrent -count=1`
- Red step: `TestPoolSetRefusesToStrandAToken` finds the file changed.
- Depends on: T1, for the check's behaviour; T2, for `pool set` and `internal/cli/accounts_pool.go`, which both write.
- Commit: `fix(accounts): pool set and pool rm refuse what the publish would (#6677)`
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
