# Implementation plan: follow-ups after job-model P4 and fixes-after-0.42.2

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4400: watch's dead `profile`/`provider`/`account` go, with no format bump (S2).
- D4401: Check 181 is retired (K1).
- D4402 (amended twice after review): a caller the roles refuse gets `Migrate` plus the mobile constants, or nothing if the migration needs a derived block; never anything from the local config, the reseed included (P1).
- D4403 (amended after review): `repos rm` and the allow-list removal ask nothing, and refuse while a run they would stop is live (T1, K2).
- D4404: `policy publish --delete` is the owner's own session (T2).
- D4405 (amended after review): D846's typed name goes; with no terminal the loosening is skipped and the migration lands (T3).
- D4406: `accounts rm` asks the access gate up front, refuses a coding agent's session, refuses while a live run is served by the account, removes the bundle entry first, and keeps today's pool rule (A1, A2).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/console.md` (S2), `.claude/rules/credentials-service.md` (S1's `identity_scope.go`). `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name.
- A task that changes a command's help regenerates `website/content/cli-reference.md` (`go run ./ee/clidoc`) in the same commit and runs `go test ./ee/clidoc/`.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a credential value in a log, message or test, a confirmation prompt (CLAUDE.md, "Fugaro asks for nothing").
- The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- `update` applies the release's migration for every caller. A refused role or a run with no terminal skips only the local edit, and a refused caller publishes nothing derived from the local config, `accounts` included (P1's `TestUpdatePolicyStageMigratesForACallerTheRolesRefuse`, `TestUpdatePolicyStageRefusedCallerPublishesNothingDerived`; T3's `TestUpdatePolicyLooseningWithNoTerminalStillMigrates`).
- No command touched here reads stdin (T4: the lint and the `ClosedStdin` tests).
- A removal never fails a live run's next call: it refuses while a run it would stop is live (T1's `TestReposRmRefusesWhileItsRunIsLive`, `TestReposAllowListRemovalRefusesWhileItsRunIsLive`).
- A coding agent's session cannot remove the published policy (T2's `TestPolicyPublishDeleteRefusedInAnAgentSession`).
- `accounts rm` never removes a credential a live run is named as served by, never leaves an entry no command can remove, and is refused to a coding agent (A1's tests).
- The console still redacts an `account` an older CLI sends (S2's `older CLI account is still redacted`).

## Slices and tasks

### Slice S: `stale-wording` (#5816)

#### S1: the comment, the contract doc and two test names stop naming a provider
- Acceptance: the pairing comment in `identity_scope.go` describes `Admits` as it is (the profile defined, the project's `allow_repos`). `contract.md` opens with a banner saying it describes the pre-job-model shapes, pointing at `docs/job-model/`, and its lines 17–18 and 94 no longer describe `standard-<provider>`. `TestAdmitsStillGatesProviderAndProjectList` becomes `TestAdmitsStillGatesTheProjectList`, with the fixture `{"cpu":2,"memory":"4Gi"}` and a refused repository outside the project list. `TestCheckJobProfileResolvesAnUnnamedWorkflowByItsProvidersDefault` becomes `TestCheckJobProfileRunsAnUnnamedWorkflowOnStandard`. No behaviour change.
- Files: `internal/credsvc/identity_scope.go`, `docs/shared-jobs-default/contract.md`, `internal/projectpolicy/profiles_admission_test.go`, `internal/runner/projectjob_internal_test.go`.
- Tests: the two renamed tests.
- Command: `go test ./internal/projectpolicy/ -run TestAdmits -count=1 && go test ./internal/runner/ -run TestCheckJobProfile -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: none (rename and text).
- Depends on: none.
- Commit: `cleanup: stale provider wording after job-model P4 (#5816)`
- Reviewer tier: light.

#### S2: the run row's three dead fields go, on both sides of the contract
- Acceptance: `watch.JobRef` is `Job` alone. `JSONRun`, `JSONFinished` and `RunRow` lose `Profile`, `Provider` and `Account`, and `MergeFacts` copies the job only. The JSON a fixed view produces is byte-identical before and after. `RUN_KEYS`/`FINISHED_KEYS` and the schema test's full-row fixture drop the three. The redaction classes in `schema.ts` stay, and a test feeds an older CLI's row carrying `account` and finds it redacted. `json-contract.md` loses the three rows and names the removal as an exception in its compatibility section (no byte on the wire changed). `live-watch-fields.md` follows. `TestDocsDesktopConsoleContractStatesTheAccountAxis` is retired with the row it pins; `scrub-vocabulary.test.ts` stops expecting the three keys on rows built from `RUN_KEYS`/`FINISHED_KEYS` and keeps them as older-CLI keys. `console/tools/scrub-fixture/scrub.ts` keeps its three rules, unedited, so an older CLI's document still scrubs. One atomic change: tests on each side read the other side's files (F5a), so it is thirteen files and is not split.
- Files: `internal/watch/facts.go`, `internal/watch/json.go`, `internal/watch/build.go`, `internal/watch/tui_test.go`, `internal/cli/watch_test.go`, `internal/cli/docs_release_notes_test.go`, `internal/cli/docs_desktop_console_test.go`, `internal/cli/watch_queued_scan_test.go`, `console/src/shared/schema.ts`, `console/test/unit/schema.test.ts`, `console/test/unit/scrub-vocabulary.test.ts`, `console/docs/json-contract.md`, `docs/console-improvements/live-watch-fields.md`.
- Interfaces: `RunFacts.JobRef` keeps its name; `projectJobIndex.ref` (`project_job.go`) compiles unchanged and is not edited.
- Tests: `TestWatchJSONRunRowHasNoProfileProviderAccount` (new), the schema test's `older CLI account is still redacted` (new), existing `TestWatch*`, `internal/watch`, `schema.test.ts`, `live-watch-fields.test.ts`, the release-notes and desktop-console Docs pins.
- Command: `go test ./internal/watch/ -count=1 && go test ./internal/cli/ -run 'TestWatch|Docs' -count=1 && go test ./ee/coordinator/cli/ -count=1 && cd console && npm run typecheck && npm run test:unit -- --maxWorkers=2 schema live-watch-fields scrub-vocabulary`
- Red step: the new Go test fails today: a row built with every exported field set marshals `profile`, `provider` and `account` keys.
- Depends on: none.
- Commit: `watch: drop the run row's profile, provider and account, which nothing writes (#5816)`
- Reviewer tier: standard.

### Slice K: live checks (#5817, and #5826's Check 670)

#### K1: Check 181 is retired
- Acceptance: `scripts/live-checks/check181.sh` and `check181_test.sh` are deleted, with their pair in `scripts/live_checks_test.go`. `docs/ci-affected-tests/read-map.json` is regenerated (`go run ./scripts/ci-readmap`), not hand-edited. Check 181's row and section in `docs/gcp-live-checklist.md` say **RETIRED**, in one line: the profile keys and the two publish-side checks it measured are gone, and a Bitbucket shared-job check is future work. `docs_checks_180_181_test.go` keeps Check 180's pins and pins the retired line. Check 52's amended note and the numbering note stop pointing at Check 181 as live.
- Files: `scripts/live-checks/check181.sh` (deleted), `scripts/live-checks/check181_test.sh` (deleted), `scripts/live_checks_test.go`, `docs/ci-affected-tests/read-map.json` (generated), `docs/gcp-live-checklist.md`, `internal/cli/docs_checks_180_181_test.go`, `internal/cli/docs_project_centric_test.go` (Check 52's pin).
- Tests: `TestDocsCheck181IsRetired` (new), existing Check 180 pins, the read-map test.
- Command: `go test ./scripts/ ./internal/ciselect/ -count=1 && go test ./internal/cli/ -run 'Docs' -count=1`
- Red step: `TestDocsCheck181IsRetired` fails today: the checklist says NOT RUN.
- Depends on: none in this plan. **External:** fixes-after-0-42-2 C2 (`docs/gcp-live-checklist.md`) merges first.
- Commit: `live checks: retire Check 181, built on profile keys that are gone (#5817)`
- Reviewer tier: light.

#### K2: Check 670 reads the refusal, not a typed name
- Acceptance: Check 670's step for a removal during a live run expects the refusal (D4403: the run IDs, nothing written), then a removal after the run ends that proceeds with no prompt. Its dry driver, its checklist row and its section say the same. It stays NOT RUN.
- Files: `scripts/live-checks/check670.sh`, `scripts/live-checks/check670_test.sh`, `docs/gcp-live-checklist.md`.
- Tests: `check670_test.sh` through `scripts/live_checks_test.go`; the checklist Docs pins.
- Command: `go test ./scripts/ -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the dry driver's refusal case fails until the script expects it.
- Depends on: T1 (the behaviour it reads), K1 (one file, `docs/gcp-live-checklist.md`). **External:** fixes-after-0-42-2 C2 (both scripts).
- Commit: `live checks: Check 670 reads repos rm's refusal during a live run (#5826)`
- Reviewer tier: light.

### Slice P: `policy-stage-gate` (#5825)

#### P1: the policy stage asks the access gate, and a refused caller gets only the migration
- Acceptance: before any node write, the publish and the reseed alike, `policyMigrationConfirm` asks `settingsAccessGate` with the running command's name (`update`, `setup` or the `accounts` door). When the gate refuses, the stage writes `Migrate` of the published node plus the two mobile constants, and nothing from the local config: no `pub` and none of the five config-derived members. If the node needs a derived block it lacks, judged from the node and never from the local config (U2), it writes nothing. It prints one warning, with the gate's cause, saying a project admin's `fugaro update` finishes it, and every later stage runs. A project admin's run is unchanged. `settings_access.go`'s header and `docs/roles-scopes/spec.md` name no ungated door and state the gate's own limit (F37).
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_access_test.go` (new, `//fugaro:labels`), `internal/cli/settings_access.go` (comment), `docs/roles-scopes/spec.md`.
- Interfaces: consumes `settingsAccessGate` and the `userCallerLookup` fake `TestAccessSettings*` use. Produces `policyMigration.withoutEdit()` (the `Migrate`-only write), which T3 calls.
- Tests: `TestUpdatePolicyStageMigratesForACallerTheRolesRefuse` (the mobile constants carried), `TestUpdatePolicyStageRefusedCallerPublishesNothingDerived` (`accounts` and `bitbucket_api_roots` cases), `TestUpdatePolicyStageRefusedCallerWritesNothingWhenABlockIsNeeded` (`bitbucket_token`, with the caller's local config stripped of its Bitbucket token), `TestUpdatePolicyStageReseedIsGated`, `TestUpdatePolicyStagePublishesForAProjectAdmin`, `TestUpdatePolicyStageSkipLineNamesUpdate`; kept: `TestUpdateLeavesARunInFlightRunning`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestUpdatePolicyStage|TestAccessSettings|TestUpdateLeavesARunInFlightRunning|TestUpdatePublish|Docs' -count=1`
- Red step: the first two tests fail today: the stage publishes the edit for a refused caller.
- Depends on: none in this plan. **External:** fixes-after-0-42-2 A2 (`settings_access.go`, `docs/roles-scopes/spec.md`) merges first (F2 merged as #5842).
- Commit: `update: the policy stage asks the same role as policy publish, and always migrates (#5825)`
- Reviewer tier: opus with an independent review (a write guard and the HARD RULE). First read U2, F14–F14c.

### Slice T: `typed-deletes` (#5826)

#### T1: `repos rm` and the allow-list removal ask nothing, and refuse while a run they would stop is live
- Acceptance: neither reads stdin. Both refuse, writing nothing, while a fresh registry entry (`inFlightRegistry`'s filter) is a run whose own repository or one of whose `ContextRepos` the removal stops admitting. A run's `owner/name` is matched against the remaining entries under each provider the allow-list names. The line names the run short IDs and `fugaro runs ls`. Runs that stay admitted do not refuse, and a stale entry does not. Otherwise both proceed after printing the warning, and no warning says a run in flight keeps the policy. The `rm` help text and the plugin's `repos.md` promise no confirmation and let an agent run `rm`.
- Files: `internal/cli/project_repos_rm.go`, `internal/cli/project_enroll.go`, `internal/cli/project_repos_rm_test.go`, `internal/cli/project_policy_test.go` (its removal assertions), `internal/cli/project_enroll_test.go` (`TestAgentMayEnrol`'s `rm` case), `plugin/skills/working/reference/repos.md`, `website/content/cli-reference.md` (generated). Seven files: the skill moves with the CLI (CLAUDE.md, Plugin), and two tests change one assertion each.
- Interfaces: consumes `inFlightRegistry`, `admittedBy`.
- Tests: `TestReposRmRefusesWhileItsRunIsLive` (replaces `TestReposRmIsStrictWhileARunIsGoing`), `TestReposRmRefusesWhileARunReadsItAsContext`, `TestReposRmIgnoresAStaleEntry`, `TestReposRmIgnoresOtherRepositoriesRuns`, `TestReposRmAsksNothingWithNoTerminal`, `TestReposAllowListRemovalRefusesWhileItsRunIsLive`, `TestReposAllowListRemovalAsksNothing`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestReposRm|TestReposAllowList|TestProjectReposRm|TestProjectReposEdit|TestProjectPolicy|TestAgentMayEnrol|ClosedStdin' -count=1 && go test ./ee/clidoc/ ./plugin/... -count=1`
- Red step: `TestReposRmAsksNothingWithNoTerminal` fails today: no terminal is refused.
- Depends on: none in this plan. **External:** fixes-after-0-42-2 C2 (`project_enroll.go`, `plugin/skills/working/reference/repos.md`) and D3 (`project_enroll.go`) merge first.
- Commit: `repos rm: no typed confirmation; refused while the repository's run is live (#5826)`
- Reviewer tier: opus with an independent review (a plugin skill).

#### T2: `policy publish --delete` is the owner's own session
- Acceptance: the existing agent-session refusal (D3430) is unchanged. At the owner's terminal `--delete` proceeds with no prompt, and its line names the project. The in-flight refusal no longer reads the dead `o.yes` and no longer claims a run keeps the policy. The harness's `fugaro project policy publish` marker entry goes with the call site.
- Files: `internal/cli/project_cmd.go` (the call site only), `internal/cli/project_policy_test.go`, `internal/cli/noprompt_harness_test.go`.
- Tests: `TestPolicyPublishDeleteAsksNothingAtTheOwnersTerminal`; kept: `TestAgentPolicyDeleteRefused`, `TestPolicyPublishManagedRefusesDelete`, the in-flight refusal test.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestPolicyPublishDelete|TestAgentPolicyDeleteRefused|TestPolicyPublishManagedRefusesDelete|TestProjectPolicy|ClosedStdin|TestNoDecisionReadOutsideTheTwoHelpers' -count=1`
- Red step: `TestPolicyPublishDeleteAsksNothingAtTheOwnersTerminal` fails today: it reads the name.
- Depends on: T1 (one file, `project_policy_test.go`).
- Commit: `policy publish --delete: the owner's own session, no prompt (#5826)`
- Reviewer tier: opus with an independent review (the allow-list's off switch).

#### T3: D846's typed name in `update` goes
- Acceptance: at a terminal, a loosening publishes with no prompt. With no terminal, the stage writes `withoutEdit()` (P1), prints one line naming `fugaro update` at the owner's terminal, and every later stage runs. The grant and the owner's own account-choice waivers stay. `init_policy_migrate.go` no longer calls `confirmTypedStrict`; `policyRaiseLine` and its `policyOwedError` branch go; the harness's `fugaro update` marker entry goes. The existing typed-name tests become the two below.
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_access_test.go`, `internal/cli/init_policy_publish_test.go`, `internal/cli/policy_loosening_grants_test.go`, `internal/cli/update_pin_stages_test.go`, `internal/cli/noprompt_harness_test.go`. Six files: the existing tests break with the code.
- Interfaces: consumes `policyMigration.withoutEdit()` (P1), `stdinIsTerminal`.
- Tests: `TestUpdatePolicyLooseningAsksNothingAtATerminal`, `TestUpdatePolicyLooseningWithNoTerminalStillMigrates` (no marker set: the cron case), `TestUpdatePolicyGrantStaysWaived`; replaced: `TestUpdatePublishLooserNodeNeedsTheTypedName`, `TestUpdatePublishRaisedGuardrailNeedsTheTypedName`; reworded: `TestRefusedPulledRaiseLeavesOnlyPolicyOwed`, `TestPulledCeilingRaiseMeetsTheLooseningCheck`, `TestFollowupWideningKeepsItsTypedName`, `TestCeilingRaisedWithAGrantKeepsItsTypedName`, `TestGrantMembersAreLoosening`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestUpdatePolicy|TestUpdatePublish|TestRefusedPulledRaise|TestPulledCeilingRaise|TestFollowupWidening|TestCeilingRaisedWithAGrant|TestGrantMembersAreLoosening|TestUpdateLeavesARunInFlightRunning|ClosedStdin|TestNoDecisionReadOutsideTheTwoHelpers' -count=1`
- Red step: `TestUpdatePolicyLooseningAsksNothingAtATerminal` fails today.
- Depends on: P1 (one file, `init_policy_migrate.go`, and its `withoutEdit()`), T2 (one file, `noprompt_harness_test.go`).
- Commit: `update: a loosening publish asks no typed name; with no terminal the migration lands alone (#5826)`
- Reviewer tier: opus with an independent review (ceilings).

#### T4: the typed-confirmation helpers go
- Acceptance: `confirmRemoval`, `confirmRemovalStrict` (`project_cmd.go`), `confirmTyped` and `confirmTypedStrict` (`budget.go`) are deleted. So are the dead `yes` fields (`projectReposOptions`, `projectPolicyPublishOptions`), their `pendingSites` entries and the comment citing "the ruling of 2026-11-06". The two direct test callers go. The comments elsewhere naming `confirmTypedStrict` (F30) are reworded.
- Files: `internal/cli/project_cmd.go`, `internal/cli/budget.go`, `internal/cli/noprompt_lint_test.go`, `internal/cli/init_report_test.go`, `internal/cli/managed_untrusted_test.go`, `internal/cli/project_enroll.go` (the `yes` field), and the comment-only lines in `init.go`, `rigor_floor.go`, `budget_kill_workspace.go`, `update_workspace.go`. Ten files: four are a comment each and two lose one test; the deletion does not compile split.
- Tests: `TestNoDecisionReadOutsideTheTwoHelpers`, `TestLint*`, `TestT7sStagesAskNothingTyped`, `ClosedStdin`, `TestTheLineStaysDownThroughAWholeQuestion` (its `confirmRemoval` use goes); deleted: `TestConfirmTypedStrictBoundsTheNameAndComparesTheNameItself`.
- Command: `go build ./... && go vet ./internal/cli/ && GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestNoDecisionReadOutsideTheTwoHelpers|TestLint|TestT7sStagesAskNothingTyped|ClosedStdin|TestBudget|TestTheLineStaysDown|TestManagedAsk|TestTheApplysRootRefusal|TestTheRootsRefusal' -count=1`
- Red step: none (deletion; the build is the check).
- Depends on: T1, T2, T3 (their call sites go first; `project_cmd.go` after T2, `project_enroll.go` after T1). **External:** fixes-after-0-42-2 C1 (the last `confirmTyped` callers, `noprompt_lint_test.go`).
- Commit: `cli: the typed-confirmation helpers go with their last callers (#5826)`
- Reviewer tier: standard.

#### T5: the documents stop promising a typed name
- Acceptance: `docs/policy-migration.md` (the loosening publish and `--delete`) says what happens now, and so does any other living document that `go test ./internal/cli/ -run Docs` or `git grep "typed confirmation\|project's name"` names for these four sites. `docs/repos-management/reconciliation.md` gets a dated "amended by D4403" line under D2407, and `docs/config-management/reconciliation.md` one under D846 (D4405), as C2 did for D2403. Release notes and other specs' plans stay as history. At most five documents; more is a finding.
- Files: `docs/policy-migration.md`, `docs/repos-management/reconciliation.md`, `docs/config-management/reconciliation.md`, the pinned doc tests a moved sentence needs (`internal/cli/docs_project_policy_reseed_test.go`, `internal/cli/docs_upgrade_test.go`).
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documentation).
- Depends on: T4 (documents state shipped behaviour). **External:** fixes-after-0-42-2 C2 (`docs/repos-management/reconciliation.md`).
- Commit: `docs: deletes and loosening publishes ask no typed name (#5826)`
- Reviewer tier: light.

### Slice A: `accounts-rm-bundle` (#5827)

#### A1: `accounts rm` removes the account's bundle entry
- Acceptance: the existing agent-session refusal (D3425) moves before any read, in its own words (not `credsOwnerOnly`'s "fugaro creds" text). A caller `settingsAccessGate` refuses is refused next, before any write, naming a project admin. Before the config write it refuses, writing nothing, while `inFlightRegistry` holds a live entry whose `credential` is the account; the line names the run short IDs and `fugaro runs ls`. Otherwise its first write removes the account's bundle entry (`claude-oauth-token-<acct>` for an account; for a key credential, an entry under its name if the bundle holds one, U4) with `deleteBundleNode` then `bundleAddVerified`, one verified version. An absent entry is not an error; an unreadable bundle refuses, naming the cause, with nothing written. Then the config write, the secret delete and the converge run as today, and the pool rule is unchanged. The help text says the bundle entry goes too and that the command is the owner's. The stated limits (F32) are in a comment where the registry is read.
- Files: `internal/cli/accounts_rm.go`, `internal/cli/accounts_rm_bundle_test.go` (new, `//fugaro:labels`), `internal/cli/accounts_rm_test.go` (its agent-session cases, and the bundle fake set once in its shared helper so other files that run `rm` need no edit), `website/content/cli-reference.md` (generated).
- Interfaces: consumes `credsOwnerOnly`, `settingsAccessGate`, `openBundleStore`, `deleteBundleNode`, `bundleAddVerified`, `inFlightRegistry`, `config.ClaudeAccountSecret`, `config.CredentialValueSecret`. No new helper in `creds.go`.
- Tests: `TestAccountsRmRemovesTheBundleEntry`, `TestAccountsRmRemovesAKeyCredentialsBundleEntry`, `TestAccountsRmRemovesTheBundleEntryFirst` (a failed config write leaves the bundle without it, and a re-run converges), `TestAccountsRmRefusesWhileARunIsServedByTheAccount`, `TestAccountsRmRefusesAnAgentSessionBeforeAnyRead`, `TestAccountsRmRefusesAnUnreadableBundle`, `TestAccountsRmRefusesACallerTheRolesRefuse`, `TestAccountsRmWithNoBundleEntryStillRemoves`; kept: the `accountsRmPoolMember` tests and `TestAccountsRmTakesAKeyCredentialsOwnContainer`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestAccountsRm|TestAccountsAlias|TestAKeyCredential|TestTheAccountsDoor|TestAccountsPool|TestApply|TestConverge|ClosedStdin' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: `TestAccountsRmRemovesTheBundleEntry` fails today.
- Depends on: none.
- Commit: `accounts rm: the account's token leaves the credentials bundle too (#5827)`
- Reviewer tier: opus with an independent review (the bundle's writer).

#### A2: the documents follow
- Acceptance: `docs/project-claude-accounts.md`'s "Removing an account" says the bundle entry goes, names the in-flight and role refusals, and says the command is the owner's own. `SECURITY.md`'s list of commands that read a secret into memory names `accounts rm`, and `website/content/security.md` is regenerated from it.
- Files: `docs/project-claude-accounts.md`, `SECURITY.md`, `website/content/security.md` (generated).
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./ee/clidoc/ ./internal/clidoc/ -count=1`
- Red step: none (documentation).
- Depends on: A1. **External:** fixes-after-0-42-2 B3 and E4 (`SECURITY.md`) merge first (F1 merged as #5840).
- Commit: `docs: accounts rm removes the bundle entry (#5827)`
- Reviewer tier: opus with an independent review (`SECURITY.md`).

## Parallel execution

Edges kept (each has its reason in the graph):
- T3 needs P1: one file, `init_policy_migrate.go`, and the `withoutEdit()` it calls.
- T2 needs T1: one file, `project_policy_test.go`. T3 needs T2: one file, `noprompt_harness_test.go`.
- T4 needs T1, T2, T3: it deletes the helpers their call sites used, and shares `project_enroll.go` and `project_cmd.go` with them.
- K2 needs T1 (the behaviour it reads) and K1 (one file, `docs/gcp-live-checklist.md`).
- T5 needs T4; A2 needs A1: a document states shipped behaviour.

Levels: **1** S1, S2, K1, P1, T1, A1. **2** T2, K2, A2. **3** T3. **4** T4. **5** T5. `fugaro plan graph` reads 12 tasks in five levels with no refusal. The critical path is T1, T2, T3, T4, T5 (five tasks, 6.5 units of the sizes in the graph; T1 is the bottleneck). P1, T3, T4, T5 is as long in units.

Edges broken: none. Every kept edge is a shared file before it is an interface, so a contract would not let the two sides run side by side. T4 and T5 delete or describe what the others finish. Contract changes anticipated: none.

External waits (approved tasks of `docs/fixes-after-0-42-2/`, not merged): P1 after A2; T1 after C2 and D3; K1, K2 and T5 after C2; T4 after C1; A2 after B3 and E4. F1 and F2 merged after the base (#5840, #5842). So the critical path really starts when those merge.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/init_policy_migrate.go`, `init_policy_access_test.go` | P1, then T3 |
| `internal/cli/settings_access.go`, `docs/roles-scopes/spec.md` | P1 |
| `internal/cli/project_policy_test.go` | T1, then T2 |
| `internal/cli/noprompt_harness_test.go` | T2, then T3 |
| `internal/cli/project_cmd.go` | T2, then T4 |
| `internal/cli/project_enroll.go` | T1, then T4 |
| `internal/cli/managed_untrusted_test.go` | T4 |
| `internal/cli/init_policy_publish_test.go`, `policy_loosening_grants_test.go`, `update_pin_stages_test.go` | T3 |
| `internal/cli/project_repos_rm.go`, `project_repos_rm_test.go`, `project_enroll_test.go`, `plugin/skills/working/reference/repos.md` | T1 |
| `internal/cli/budget.go`, `noprompt_lint_test.go`, `init_report_test.go`, comment lines in `init.go`, `rigor_floor.go`, `budget_kill_workspace.go`, `update_workspace.go` | T4 |
| `docs/policy-migration.md`, `docs/repos-management/reconciliation.md`, `docs/config-management/reconciliation.md` | T5 |
| `internal/cli/accounts_rm.go`, `accounts_rm_bundle_test.go`, `accounts_rm_test.go` | A1 |
| `docs/project-claude-accounts.md`, `SECURITY.md`, `website/content/security.md` (generated) | A2 |
| `internal/credsvc/identity_scope.go`, `docs/shared-jobs-default/contract.md`, `internal/projectpolicy/profiles_admission_test.go`, `internal/runner/projectjob_internal_test.go` | S1 |
| `internal/watch/facts.go`, `json.go`, `build.go`, `tui_test.go`, `internal/cli/watch_test.go`, `docs_release_notes_test.go`, `docs_desktop_console_test.go`, `watch_queued_scan_test.go`, `console/src/shared/schema.ts`, `console/test/unit/schema.test.ts`, `scrub-vocabulary.test.ts`, `console/docs/json-contract.md`, `docs/console-improvements/live-watch-fields.md` | S2 |
| `scripts/live-checks/check181*.sh`, `scripts/live_checks_test.go`, `docs/ci-affected-tests/read-map.json`, `internal/cli/docs_checks_180_181_test.go`, `docs_project_centric_test.go` | K1 |
| `docs/gcp-live-checklist.md` | K1, then K2 |
| `scripts/live-checks/check670.sh`, `check670_test.sh` | K2 |
| `website/content/cli-reference.md` (generated) | T1, A1 (level 1) |

One exception, kept on purpose: `website/content/cli-reference.md` is generated, and T1 and A1 both regenerate it in level 1. A conflict there, including with fixes-after-0-42-2's B2, G1 and G2, is resolved by rerunning `go run ./ee/clidoc`, never by hand. `docs/ci-affected-tests/read-map.json` is generated too, by `go run ./scripts/ci-readmap`.

## Checks the plan takes

None new. K1 retires Check 181 and K2 rewrites Check 670's removal step. Both are owner-run and NOT RUN.

## After-deploy steps

`fugaro update` only. P1 and T3 change what `update` itself does. No task adds a `### For operators` line beyond "run `fugaro update`".

## Considered and declined

- Keeping the three watch fields documented as unwritten, or adding a version to watch's document to bump (D4400).
- Rewriting Check 181 against the job-model, or only dropping the flags (D4401).
- Stopping `update`, leaving the policy stage ungated, or classing each derived member as migration or edit (D4402, amended).
- Removing while a run is live and naming the runs (D4403, amended), and the first answer, print and proceed, which rested on F17's false premise.
- Letting an agent remove the policy (D4404). Proceeding with no fence for an unattended loosening (D4405).
- The issue's "refuse while a pool names the account", removing at once while a run is served by the account, and skipping the bundle step in an agent session (D4406).
- A shared bundle-removal helper in `creds.go` for A1: it would put A1 in line behind fixes-after-0-42-2 B2 and C3 for a two-call sequence.
- `accounts rm` going ahead for a caller the roles refuse, with the dangling-pool risk stated (D4406, F36).
- A refused caller's update skipping the whole policy stage (D4402, second amendment).
- Splitting S2 by side of the contract: each side's tests read the other's files, so a split leaves one level red.
