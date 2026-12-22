# Implementation plan: personal pools by default

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; all 15 tasks approved by the owner on 2026-12-21, none launched, scheduled for 0.46.0.** Answers that shaped the plan:
- D4760, R1, R2, R3a, R8a: a person's only non-empty personal pool serves their runs with no designation (S1).
- D4762, R3: two or more pools and no designation are refused at the slip grant (S2) and at the call (S1).
- D4770, R3b: the grant pins the pool it resolved in the slip, so a pool added mid-run never disturbs a running or resumed run (S2). R3c: a launcher with no pool is not counted as a fallback (S1).
- D4767, D4768 (amended after review): two new routes, list and remove (C1, S3, L2).
- D4761, R4–R6: personal by default, `--shared` for the config, pool `mine` by default and reserved (L1).
- D4763–D4766, D4769, R9 (amended), R10, R10a, R10b, R13, R13a: `update` puts `launcher-pool` first and enforces the budget where needed, before the publish, and names the caps in its summary (V1, B1, U1).
- R7: messages gain `--shared` (L3a, L3b). R8: the doctor check retires (X1).

**The budget caps (T1, R13).** Where a project's budget mode was never chosen, `update` writes $5/run, $50/day and $20/day per repository where unset, and runs past them halt. The update's end summary names those figures in its To do on every update until an owner sets them, and the release note leads with them.

## Conventions

- `CLAUDE.md`, `.claude/rules/credentials-service.md`, `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: a new test file there carries `//fugaro:labels` (`docs/test-labels/map.json`).
- Hermetic tests only (`httptest`, `internal/gcpfake`, `t.TempDir()`); no secret-shaped literal (a token in a test is a plain word such as `tok`).
- **Always:** the named tests, then `go build ./... && gofmt -l . && go vet ./...`; `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** any change to a slip's or a designation's stored shape. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a prompt or confirmation step (`docs/no-prompt-policy/`), `--total-timeout`.
- Messages a person reads stay under about 140 characters.
- The decoupling pass is on (`planning.decoupling: true`, rigor `pro`). It breaks one edge (below).

## Global constraints and review focus

- A run is served only from a pool its verified launcher owns, or from a project pool (R12). The sole-pool read keys on the slip's verified subject and honours `poolHeldByNode` (S1).
- Two or more pools and no designation never reach a paid source silently, at the grant or at the call (S1, S2).
- The two new routes take no owner field, refuse every class but a launcher, refuse an agent session client-side, and are parsed ahead of the shared parse (S3, L2).
- The insert widens no IAM grant: `launcher-pool` does not turn Vertex on (V1).
- The caps `update` writes are in its end summary's To do, by figure, until an owner sets them (B1, R13).
- `update` never fails on the new steps and never rewrites a budget mode an owner chose (B1, U1).
- An installation at the previous release converges in one `update`, and a second changes nothing (U1); a run in flight keeps running (`TestUpdateLeavesARunInFlightRunning`).
- A config that already holds a shared pool `mine` still loads (L1).
- `accounts pool ls --json` keeps `pools` meaning project pools; your own go in `personal_pools` (L2).

## Slices and tasks

### Slice S: `service`

#### C1: the list and remove routes' shapes
- Acceptance: `internal/credsvc/personalpool_wire.go` (new) declares `PersonalPoolListPath = "/v1/pool/personal/list"`, `PersonalPoolRmPath = "/v1/pool/personal/rm"`, `PersonalPoolListRequest{}` (empty body), `PersonalPoolListAnswer{Pools []PersonalPoolRecord}`, `PersonalPoolRmRequest{Pool string}` and `PersonalPoolRmAnswer{Pool string; Removed bool}`. No handler: the server answers 404 until S3. A short contract note opens the file: no owner field, no value, keyed on the verified subject, launcher class only.
- Files: `internal/credsvc/personalpool_wire.go` (new), `internal/credsvc/personalpool_wire_test.go` (new).
- Interfaces: produces the shapes S3 and L2 use.
- Tests: `TestPersonalPoolWireShapesAreStable` (pins the paths and the JSON names).
- Command: `go test ./internal/credsvc/ -run TestPersonalPoolWireShapesAreStable -count=1`
- Red step: the test fails to compile before the file exists.
- Depends on: none.
- Commit: `credsvc: the personal pool list and remove shapes (D4767, D4768)`
- Reviewer tier: opus, independent review (a credentials-service wire shape).

#### S1: the sole personal pool serves with no designation
- Acceptance: `LauncherPool` with no `named` and no designation for this project answers the caller's personal pool when exactly one non-empty one exists in this project (D4760, R1, R2), unless the published node holds that name (`poolHeldByNode`, R8a). With two or more it answers a typed error the walk turns into a refusal with D4762's line, never a fallback (R3a). A designation that resolves to nothing stays none (R2). `first` follows R3c's one definition: a `launcher-pool` source that is not covered by the grant or resolved no pool does not count as the chain's first source. One helper, `personalPoolsOf(ctx, db, principal, project)`, lists the subject's pools under `creds/personal_pools/<subject>/`; a record that does not decode counts and is never served (R3a). S2 uses the helper.
- Files: `internal/credsvc/launcherpool.go`, `internal/credsvc/personalpool_route.go` (the helper beside `readPersonalPool`), `internal/credsvc/chain.go` (the walk's refusal), `internal/credsvc/launcherpool_test.go`.
- Tests (new): `TestSolePersonalPoolServesWithoutADesignation`, `TestTwoPersonalPoolsRefuseTheCall`, `TestAnEmptyPersonalPoolIsNotCounted`, `TestAnUnreadableRecordCountsAndIsNotServed`, `TestADesignationWinsOverTheSolePool`, `TestAStaleDesignationStaysNone`, `TestTheSolePoolNeverShadowsAPublishedName`, `TestSolePoolIsNeverAnotherPersons`, `TestNoPoolOfYourOwnIsNotAFallback`, `TestAnUncoveredLauncherPoolIsNotAFallback` (a slip-less run), `TestYourExhaustedPoolStillFallsBack`. Existing: `TestAForgedRequesterGetsNothing`, `TestNoDesignationIsNone` (its subtests change: a person with one pool is no longer none), `TestLauncherPool*`.
- Command: `go test ./internal/credsvc/ -run 'TestLauncherPool|TestNoDesignationIsNone|TestSolePersonalPool|TestTwoPersonalPools|TestAnEmptyPersonalPool|TestAnUnreadableRecord|TestADesignationWins|TestAStaleDesignation|TestTheSolePoolNever|TestSolePoolIsNever|TestNoPoolOfYourOwn|TestAnUncoveredLauncherPool|TestYourExhaustedPool|TestAForgedRequester|TestChain' -count=1`
- Red step: `TestSolePersonalPoolServesWithoutADesignation` fails today (`found` false).
- Depends on: none.
- Commit: `credsvc: a person's only personal pool serves their runs (D4760)`
- Reviewer tier: opus, independent review; land only on the owner's word.

#### S2: two pools and no designation are refused at the grant
- Acceptance: `POST /v1/slip` whose sources include `launcher-pool`, with no `named_pool`, from a person with no designation for this project and two or more non-empty personal pools, is refused with one line: `you have N pools of your own: choose one with fugaro accounts pool designate POOL` (R3). A grant that resolved the sole personal pool records it in `SlipChain`'s new `resolved_pool` field; the walk serves it through `LauncherPool`'s named path for the slip's life (D4770, R3b). A pause records it in `creds.Pause`, and the resume grant re-pins it.
- Files: `internal/credsvc/slip.go`, `internal/creds/slip_chain.go` (the field), `internal/creds/slips.go` (`Pause`), `internal/credsvc/chain.go` (the walk reads it), `internal/credsvc/pause.go` (writer and resume grant), `internal/credsvc/slip_test.go`. Six files: the pin and its resume are one change.
- Tests (new): `TestGrantRefusesTwoPoolsWithNoDesignation`, `TestGrantServesOnePoolWithNoDesignation`, `TestGrantKeepsAResumesPool`, `TestGrantPinsTheResolvedPool`, `TestADesignationIsNotPinned`, `TestASecondPoolMidRunKeepsThePinnedPool`, `TestAPinnedPoolSurvivesAPauseAndResume` (through a real pause record), `TestAPinnedPoolNeverShadowsAPublishedName`, `TestASlipWithoutAPinResolvesPerCall`, `TestASlipWithoutTheFieldStillDecodes`. Existing: `TestPoolShapesAreStable` (in `internal/creds`, the slip's shape).
- Command: `go test ./internal/credsvc/ -run 'TestGrant|TestSlip|TestASecondPoolMidRun|TestAPinnedPool|TestADesignationIsNotPinned|TestASlipWithoutAPin|TestASlipWithoutTheField|TestChain|TestPause' -count=1 && go test ./internal/creds/ -run 'TestPoolShapesAreStable|TestSlip' -count=1`
- Red step: `TestGrantRefusesTwoPoolsWithNoDesignation` fails today (the grant succeeds).
- Depends on: S1 (calls `personalPoolsOf`, and both write `chain.go`: kept); own-pool-grant G1 lands first, since both rewrite `grantPool` ([D4781](../own-pool-grant/reconciliation.md)).
- Commit: `credsvc: two pools of your own are refused at launch; the grant pins the pool it resolved (D4762, D4770)`
- Reviewer tier: opus, independent review; land only on the owner's word.

#### S3: the list and remove routes
- Acceptance: both routes are served to the launcher class alone, key on the caller's verified subject, honour the stop switches and the not-migrated check (`personalPoolCaller`, `personalPoolReady`), and are listed in `aheadOfTheSharedParse`, the server's route table, `routeAct` and its 404 sentence. List answers the caller's pools in this project (names, rules, members). Remove deletes the caller's own pool and a designation that named it in one `Patch`, and answers `Removed: false` for a name the caller does not hold. Each writes one audit line.
- Files: `internal/credsvc/personalpool_route.go`, `internal/credsvc/server.go`, `internal/credsvc/scope_installation.go`, `internal/credsvc/personalpool_route_test.go`, `internal/credsvc/mobile_e2e_test.go` (the cross-class list).
- Tests (new): `TestPersonalPoolListAnswersOnlyTheCallersPools`, `TestPersonalPoolRmRemovesOnlyTheCallersPool`, `TestPersonalPoolRmClearsItsDesignationAtomically`, `TestPersonalPoolRoutesRefuseAnOwnerField`, `TestPersonalPoolRoutesRefuseEveryOtherClass` (service account, run identity, job, orchestrator), `TestPersonalPoolRoutesHonourTheStopSwitches`. Existing: the cross-class sweep in `mobile_e2e_test.go`.
- Command: `go test ./internal/credsvc/ -run 'TestPersonalPool|TestMobile' -count=1`
- Red step: the list test gets 404 today.
- Depends on: S1 (one file, `personalpool_route.go`, kept). It serves C1's shapes; C1 is at level 0, so they exist when S3 starts.
- Commit: `credsvc: list and remove a person's own pools (D4767, D4768)`
- Reviewer tier: opus, independent review; land only on the owner's word.

### Slice L: `cli`

#### L1: personal by default, `--shared`, pool `mine`
- Acceptance: R4–R6. `accounts add NAME` stores the token through the intake and joins `--pool` (default `mine`), creating the pool if it is missing. `accounts pool add` is personal by default. `--shared` is today's config path, unchanged. `--personal` is gone. The R5 flags without `--shared` are refused naming it. `mine` is refused on the three shared write paths, and the loader still loads it. The messages and help text in these files that describe the shared path name `--shared` (R7).
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_personal.go`, `internal/cli/accounts_add_test.go`, `internal/cli/accounts_pool_personal_test.go`, `internal/cli/accounts_pool_test.go`.
- Tests (new): `TestAccountsAddDefaultsToYourOwnPoolMine`, `TestAccountsAddCreatesMineWhenMissing`, `TestSharedOnlyFlagsNeedShared`, `TestSharedPoolMineIsRefusedOnWrite`, `TestASharedPoolNamedMineStillLoads`. Existing, moved under `--shared`: `TestAccountsAdd*`, `TestAccountsPool*`.
- Command: `go test ./internal/cli/ -run 'TestAccountsAdd|TestAccountsPool|TestSharedOnlyFlags|TestSharedPoolMine|TestASharedPoolNamedMine|TestNoMessageHandsOverAFollowedUpCommand' -count=1`
- Red step: `TestAccountsAddDefaultsToYourOwnPoolMine` fails today (it declares a project account).
- Depends on: none.
- Commit: `cli: a pool is your own unless --shared; the default is mine (D4761)`
- Reviewer tier: standard.

#### L2: `accounts pool ls` and `rm` read and remove your own pools
- Acceptance: `ls` prints the project's pools, then the caller's own under a heading, read from `PersonalPoolListPath`. `--json` keeps `pools` for project pools and adds `personal_pools` (a new key, D4768 amended). With no reachable service, or in an agent session, it prints the shared pools and one line saying your own were not read. `rm NAME` removes the caller's own pool and refuses an agent session (`secretsIntakeRefusal`, R12a); `rm NAME --shared` is today's.
- Files: `internal/cli/accounts_pool.go`, `internal/cli/accounts_pool_personal.go`, `internal/cli/accounts_pool_personal_test.go`.
- Tests (new): `TestPoolLsShowsYourOwnPools`, `TestPoolLsJSONKeepsPoolsForTheProject`, `TestPoolLsWithoutTheServiceSaysSo`, `TestPoolLsInAnAgentSessionSkipsYourOwn`, `TestPoolRmRemovesYourOwn`, `TestPoolRmRefusesAnAgentSession`.
- Command: `go test ./internal/cli/ -run 'TestPoolLs|TestPoolRm|TestAccountsPool' -count=1`
- Red step: `TestPoolLsShowsYourOwnPools` fails today.
- Depends on: C1 (shapes), L1 (the same three files, kept).
- Commit: `cli: accounts pool ls and rm see your own pools (D4767, D4768)`
- Reviewer tier: opus, independent review (a path that removes what a person's runs are served from).

#### L3a: account commands' next steps name `--shared`
- Acceptance: R7 for the account commands: every message and help line naming `accounts add` or `accounts pool add` for a project account reads with `--shared`.
- Files: `internal/cli/accounts_switch.go`, `internal/cli/accounts_rm.go`, `internal/cli/accounts_craft.go`, `internal/cli/accounts_managed.go`, `internal/cli/creds.go`; pins in `accounts_craft_test.go`, `accounts_managed_test.go`, `accounts_add_key_test.go`, `secrets_allow_test.go`, `init_craft_migrate_test.go`, `init_policy_publish_test.go` (all `internal/cli/`).
- Tests: the pins in those six files, updated; `TestNoMessageHandsOverAFollowedUpCommand`.
- Command: `go test ./internal/cli/ -run 'TestNoMessageHandsOverAFollowedUpCommand|TestAccountsSwitch|TestAccountsRm|TestAccountsCraft|TestAccountsManaged|TestAccountsAddKey|TestSecretsAllow|TestInitCraftMigrate|TestInitPolicyPublish|TestCreds' -count=1`
- Red step: the updated pins fail until the strings change. It lands after L1, because a line naming `--shared` before the flag exists sends a person to a refused flag.
- Depends on: L1 (the flag the lines name must exist first: behaviour, kept).
- Commit: `cli: an account command's next step names --shared`
- Reviewer tier: standard.

#### L3b: the other next steps and descriptions name `--shared`
- Acceptance: R7 for the rest: `initsecrets.go`, `update_routing_migrate.go` (`routingNoAccountWarn`), `workspace_project_status.go` (both lines), the writers registry `writers_pools.go`, and the command descriptions in `root.go` and `report_exempt.go` (the map keys stay; the descriptions say what each command now writes).
- Files: `internal/cli/initsecrets.go`, `internal/cli/update_routing_migrate.go`, `internal/cli/workspace_project_status.go`, `internal/cli/writers_pools.go`, `internal/cli/root.go`, `internal/cli/report_exempt.go`; pins in `update_routing_migrate_test.go`, `accounts_add_test.go` (L1 edits it at level 0).
- Tests: the pins in those two files, updated; `TestNoMessageHandsOverAFollowedUpCommand`; `TestUpdateMigrates*`.
- Command: `go test ./internal/cli/ -run 'TestNoMessageHandsOverAFollowedUpCommand|TestUpdateMigrates|TestInitSecrets|TestWriters' -count=1`, plus `TestAccountsAdd`.
- Red step: the updated pins fail until the strings change. It lands after L1, because a line naming `--shared` before the flag exists sends a person to a refused flag.
- Depends on: L1 (as L3a).
- Commit: `cli: next steps and descriptions name --shared for a project account`
- Reviewer tier: standard. Six files, each a one-line string change.

#### X1: retire doctor's `routing-launcher-pool`
- Acceptance: R8. The check, its title and its tests are gone; the line in `doctor_routing.go` that names `accounts pool add` reads with `--shared`. No other doctor check changes.
- Files: `internal/cli/doctor_routing.go`, `internal/cli/doctor_titles.go`, `internal/cli/doctor_routing_test.go`.
- Tests: `TestDoctorRouting*`, `TestNoMessageHandsOverAFollowedUpCommand`.
- Command: `go test ./internal/cli/ -run 'TestDoctorRouting|TestNoMessageHandsOverAFollowedUpCommand' -count=1`
- Red step: none (a removal); the remaining tests pass.
- Depends on: L1 (the flag the line names must exist first: behaviour, kept).
- Commit: `doctor: retire the launcher-pool check personal pools made wrong`
- Reviewer tier: standard.

### Slice U: `update`

#### V1: `launcher-pool` reaches Vertex only through a pool that holds it
- Acceptance: R10b. `chainSourceReachesVertex` answers true for `launcher-pool` only where a published pool a launcher could designate has a Vertex member. A table with `launcher-pool` and no such pool enables no Vertex API and no Vertex permission.
- Files: `internal/infra/chain_spec.go`, `internal/infra/chain_spec_test.go`.
- Tests (new): `TestLauncherPoolReachesVertexOnlyThroughAVertexPool`, `TestNarrowingVertexPlansNothingDestructive` (an installation that had Vertex only through `launcher-pool` gets no API disable or grant removal planned). Existing: `TestTheServiceIsPlannedVertexWhereNamed`, `TestSpecFromTheTable`, `TestNoJobAccountHoldsVertex`.
- Command: `go test ./internal/infra/ -run 'TestLauncherPoolReachesVertex|TestTheServiceIsPlannedVertexWhereNamed|TestSpecFromTheTable|TestNoJobAccountHoldsVertex' -count=1`
- Red step: the new test fails today (true for any `launcher-pool`).
- Depends on: none.
- Commit: `infra: the launcher's pool turns Vertex on only through a Vertex pool`
- Reviewer tier: opus, independent review (IAM).

#### B1: enforce the budget for a chain that needs it
- Acceptance: one function, `enforceBudgetForLauncherPool`, called before the publish (R10a). In order: read `config/modeSet` and whether the project is managed; in the one step that raises the mode from not-enforce, write `config/mode = enforce`, the caps ($5/run, $50/day global, $20/day per-repository default, each only where unset), `config/capsSet = update` and `config/modeSet = update` in one atomic `Patch`; then `lc.Budget` (`mode: enforce`, `per_run_usd: 5` where unset), so the same update publishes it. A cap is never written alone. It answers `skipped` with its cause (an owner's mode, a `budget.mode` stated in the local config, an unmanaged project, no budget database, a failed write), and never fails `update`. Each write prints one line, and one in-flight line says a running run meets the caps at its next lease. A second function, `capsStillUpdates`, reads `config/capsSet` and adds the To do item (`r.owe`) naming the figures and `fugaro budget set` while it says `update` (R13, R13a). `fugaro budget set` stamps `config/capsSet = owner` on any cap it writes.
- Files: `internal/budget/model.go` (`PathCapsSet`), `internal/cli/budget.go` (the stamp), `internal/cli/update_budget_mode.go`, `internal/cli/update_budget_mode_test.go`, `internal/cli/update_in_flight.go` (the in-flight line).
- Tests (new): `TestUpdateSummaryNamesTheCapsItWrote` (the To do holds the figures on this and later updates; gone once an owner sets a cap), `TestBudgetSetStampsTheCapsAsTheOwners`, `TestBudgetForLauncherPoolWritesOnlyWhatIsUnset`, `TestBudgetForLauncherPoolNeverWritesACapAlone`, `TestBudgetForLauncherPoolWritesTheDatabaseFirst` (a failed database write leaves `lc.Budget` untouched and answers skipped), `TestBudgetForLauncherPoolWritesModeAndCapsAtomically` (a failed `Patch` leaves mode, caps and both records as they were), `TestBudgetForLauncherPoolKeepsAnExplicitLocalMode`, `TestBudgetForLauncherPoolKeepsAnOwnersMode`, `TestBudgetForLauncherPoolSkipsUnmanaged`, `TestBudgetForLauncherPoolSkipsWithNoDatabase`, `TestBudgetForLauncherPoolSaysItsInFlightLine`. Existing: `TestUpdateRaisesASeededObserveToEnforce`, `TestAnOwnerChosenObserveIsNeverRaised`, `TestUpdateIsANoOpAfterTheRaise`, `TestUpdateLeavesASeededObserveWhenTheCapsAreMissing`, `TestUpdateLeavesARunInFlightRunning`, `TestBudget*` in `internal/budget`.
- Command: `go test ./internal/cli/ -run 'TestBudgetForLauncherPool|TestUpdateSummaryNamesTheCaps|TestBudgetSetStamps|TestUpdateRaises|TestAnOwnerChosenObserve|TestUpdateIsANoOpAfterTheRaise|TestUpdateLeavesASeededObserve|TestUpdateLeavesARunInFlightRunning' -count=1 && go test ./internal/budget/ -count=1`
- Red step: the first test fails to compile.
- Depends on: none.
- Commit: `update: enforce the budget a launcher-pool chain needs (D4764, D4765, D4769)`
- Reviewer tier: opus, independent review (a write that halts runs if wrong).

#### U1: `update` puts `launcher-pool` first
- Acceptance: R9 (amended), R10, R10a. Before `routingMigrationFor` (so the same update publishes it), `update` inserts `launcher-pool` at the head of each Claude chain lacking it in `lc.ModelRouting`, calling B1 where R17 would otherwise fire, and skipping that entry with one line when B1 skipped. At the tail it calls `capsStillUpdates` (R13a). One in-flight line: runs re-read the table at their next call. A second `update` changes nothing.
- Files: `internal/cli/update_launcher_pool.go` (new), `internal/cli/update_launcher_pool_test.go` (new, labelled), `internal/cli/init_stages.go` (the call after `gateRun` and before `routingMigrationFor`, and the tail call), `internal/cli/update_in_flight.go` (its in-flight line; B1 writes it at level 0).
- Tests (new): `TestLauncherPoolGoesFirstInClaudeChains`, `TestLauncherPoolLeavesNonClaudeChains` (a `pool` chain for a non-Claude model, a provider-only chain, and a catch-all `*` entry), `TestLauncherPoolInsertKeepsAnOwnersMode`, `TestLauncherPoolInsertIsIdempotent`, `TestLauncherPoolInsertEnablesNoVertex`, `TestUpdateConvergesAPreviousInstallationOnLauncherPool` (one update publishes the table and the budget). Existing: `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestLauncherPool|TestUpdateConvergesAPreviousInstallationOnLauncherPool|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: the first test fails to compile.
- Depends on: B1 (calls it: behaviour, kept), V1 (the insert must not widen IAM: behaviour, kept).
- Commit: `update: a person's own pool goes first in every Claude chain (D4763)`
- Reviewer tier: opus, independent review.

### Slice I: `integration`

#### I1: end to end
- Acceptance: one in-process test drives `accounts add claude-a1` (pool `mine` created), `accounts pool ls` (shows it under `personal_pools`), a grant and a model call served from `mine` with no designation, a second pool added while the first run is in flight (its pinned pool keeps serving it, D4770) and the D4762 refusal for a new grant, `accounts pool rm` back to one and a new run served again.
- Files: `internal/cli/personal_pools_default_end_to_end_test.go` (new, labelled).
- Tests: `TestPersonalPoolsByDefaultEndToEnd`.
- Command: `go test ./internal/cli/ -run TestPersonalPoolsByDefaultEndToEnd -count=1`
- Red step: fails until every side has landed.
- Depends on: C1, S1, S2, S3, L1, L2 (the broken edge's integration).
- Commit: `cli: personal pools by default, end to end`
- Reviewer tier: opus, independent review.

### Slice D: `docs`

#### D1: security and contract text
- Acceptance: `SECURITY.md` and `website/content/security.md`: the personal-pool paragraph adds the sole-pool rule, the two routes keyed on the verified subject, and the refusal of two pools (R12). `docs/model-credentials-routing/contract-pools.md`, and any other sentence under `docs/model-credentials-routing/` a docs test pins saying "no designation is none", state R2's order.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/model-credentials-routing/contract-pools.md`, `docs/model-credentials-routing/reconciliation.md` (if pinned).
- Tests: `go test ./internal/cli/ -run 'Docs' -count=1`; `cd website && npm run check`.
- Depends on: S1, S2, S3 (the text states their behaviour).
- Commit: `docs: a person's only pool serves their runs`
- Reviewer tier: opus, independent review (SECURITY.md).

#### D2: CLI docs, skills, release note, Check 1520
- Acceptance: the plugin setup skill and `decisions.md` name `--shared` for a project account and `fugaro accounts add NAME` for your own. `docs/project-claude-accounts.md` follows. The generated `website/content/cli-reference.md` and `scripts/live-checks/lib/fugaro-surface.tsv` are regenerated. The release note gains a highlight and a `### For operators` entry that leads with the caps: where none were set, `fugaro update` now enforces the budget at $5/run, $50/day and $20/day per repository, and runs past them halt; change them with `fugaro budget set`. Then: it puts `launcher-pool` first in Claude chains. `docs/gcp-live-checklist.md` gains Check 1520, NOT RUN: owner runs `fugaro accounts add claude-a1` on a fresh member account, launches one run, and reads `fugaro diagnose <id> --json` for a stage source of kind `launcher-pool`.
- Files: `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/decisions.md`, `docs/project-claude-accounts.md`, `website/content/cli-reference.md`, `scripts/live-checks/lib/fugaro-surface.tsv`, the release note, `docs/gcp-live-checklist.md`.
- Tests: `go test ./plugin/... -count=1`; `go test ./scripts -run TestLiveCheckCLISurface -count=1`; `go test ./internal/cli/ -run Docs -count=1`; `cd website && npm run check`.
- Depends on: L1, L2, L3a, L3b, X1, U1 (the text names their flags and lines).
- Commit: `docs: your own pool by default; --shared for the project's`
- Reviewer tier: security reviewer (plugin skills).
- Owner-run: Check 1520 after the release.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | C1, S1, L1, V1, B1 |
| 1 | S2, S3, L2, L3a, L3b, X1, U1 |
| 2 | I1, D1, D2 |

**Edges kept**, each a behaviour or a shared file: S1→S2 (helper), S1→S3 (`personalpool_route.go`), L1→L2 (three files), L1→L3a, L1→L3b, L1→X1 (the flag the lint needs), B1→U1 and V1→U1 (U1 calls B1; the insert must not widen IAM), sides→D1/D2 (the text states the behaviour).

**Edge broken:** S3→L2. L2 needs only the list and remove shapes, so C1 settles them and L2 builds against an `httptest` fake. I1 rejoins the sides.

**The gain** (`fugaro plan graph`): the longest path was 4 tasks, weight 7.5 (S1 → S3 → L2 → I1); after the break it is 3 tasks, weight 6.5. One edge broken, seventeen kept, two tasks added (C1, I1).

**Critical path:** B1 → U1 → D2; B1 is the bottleneck.

**Shared files, by level:**

| File | Writers | Levels |
| --- | --- | --- |
| `internal/credsvc/personalpool_route.go` | S1, S3 | 0, 1 |
| `internal/credsvc/chain.go` | S1, S2 | 0, 1 |
| `internal/cli/accounts_pool.go`, `accounts_pool_personal.go`, `accounts_pool_personal_test.go` | L1, L2 | 0, 1 |
| `internal/cli/init_stages.go` | U1 | 1 |
| `internal/cli/update_in_flight.go` | B1, U1 | 0, 1 |
| `internal/cli/update_routing_migrate.go`, `update_routing_migrate_test.go` | L3b | 1 |
| `internal/cli/accounts_add_test.go` | L1, L3b | 0, 1 |
| `internal/cli/doctor_routing.go`, `doctor_titles.go` | X1 | 1 |
| `internal/credsvc/personalpool_wire.go` | C1 only (contract) | 0 |

No level holds two writers of one file.

**Contract changes anticipated:** none recorded in the graph. If S3 finds the list answer needs a field, it raises a contract change task that reaches S3 and L2.

## Checks

- **Check 1520** (owner-run, after the release): one member, one `fugaro accounts add`, one run served from `mine`. Numbers 1520–1529 are reserved; only 1520 is used.

## After deploy

`fugaro update` is the whole of it (D2's `### For operators` entry). It inserts the source and may enforce the budget; no other step.

## Considered and declined

- Recommended and not taken: the table stays the admin's (D4763); insert only where R17 allows (D4764); skip unless the caps are set (D4769). Their costs are in T1.
- `fugaro run --pool <your own pool>` (O1, F15): out of scope, follow-up #6161.
