# Implementation plan: follow-ups after job-model P4 and fixes-after-0.42.2

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4400: watch's dead `profile`/`provider`/`account` go, with no format bump (S2, S3).
- D4401: Check 181 is retired (K1).
- D4402: `update`'s policy stage asks the access gate for an edit and always applies the migration (P1).
- D4403: `repos rm` and the allow-list removal ask nothing (T1).
- D4404: `policy publish --delete` is the owner's own session (T2).
- D4405: D846's typed name in `update` becomes the owner fence; the migration lands anyway (T3).
- D4406: `accounts rm` removes the bundle entry first, keeps today's pool rule, and refuses while a live run is served by the account (A1, A2).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/console.md` (S3), `.claude/rules/credentials-service.md` (S1's `identity_scope.go`). `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name.
- A task that changes a command's help regenerates `website/content/cli-reference.md` (`go run ./ee/clidoc`) in the same commit.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a credential value in a log, message or test, a confirmation prompt (CLAUDE.md, "Fugaro asks for nothing").
- The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- `update` applies the release's migration for every caller: a refused role or an agent session skips only the local edit (P1's `TestUpdatePolicyStageMigratesForACallerTheRolesRefuse`, T3's `TestUpdatePolicyLooseningInAnAgentSessionStillMigrates`).
- No command touched here reads stdin (T4's lint: `pendingSites` empty of these entries; `ClosedStdin` tests).
- `repos rm` still keeps a job a live run is on (T1's `TestReposRmKeepsTheJobARunIsOnAndAsksNothing`).
- A coding agent's session cannot remove the published policy (T2's `TestPolicyPublishDeleteRefusedInAnAgentSession`).
- `accounts rm` never leaves a live run without its credential unnamed, and never leaves an entry no command can remove (A1's `TestAccountsRmRefusesWhileARunIsServedByTheAccount`, `TestAccountsRmRemovesTheBundleEntryFirst`).
- The console still redacts an `account` an older CLI sends (S3 keeps the class).

## Slices and tasks

### Slice S: `stale-wording` (#5816)

#### S1: the comment, the contract doc and two test names stop naming a provider
- Acceptance: the pairing comment in `identity_scope.go` describes `Admits` as it is (the profile defined, the project's `allow_repos`). `contract.md` has no `standard-<provider>` and no provider axis. `TestAdmitsStillGatesProviderAndProjectList` becomes `TestAdmitsStillGatesTheProjectList`, its fixture `{"cpu":2,"memory":"4Gi"}` and its refused rows a repository outside the project list. `TestCheckJobProfileResolvesAnUnnamedWorkflowByItsProvidersDefault` becomes `TestCheckJobProfileRunsAnUnnamedWorkflowOnStandard`. No behaviour change.
- Files: `internal/credsvc/identity_scope.go`, `docs/shared-jobs-default/contract.md`, `internal/projectpolicy/profiles_admission_test.go`, `internal/runner/projectjob_internal_test.go`.
- Tests: the two renamed tests.
- Command: `go test ./internal/projectpolicy/ -run TestAdmits -count=1 && go test ./internal/runner/ -run TestCheckJobProfile -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: none (rename and text); the renamed tests pass before and after.
- Depends on: none.
- Commit: `cleanup: stale provider wording after job-model P4 (#5816)`
- Reviewer tier: light.

#### S2: watch drops the three run-row fields nothing writes
- Acceptance: `watch.JobRef` is `Job` alone; `JSONRun`, `JSONFinished` and `RunRow` lose `Profile`, `Provider` and `Account`; `MergeFacts` copies the job only. The JSON a fixed view produces is byte-identical before and after (a golden of `watch --json` over a row with a job).
- Files: `internal/watch/facts.go`, `internal/watch/json.go`, `internal/watch/build.go`, `internal/watch/tui_test.go`, `internal/cli/watch_test.go`.
- Interfaces: `RunFacts.JobRef` keeps its name; `projectJobIndex.ref` (`project_job.go`) compiles unchanged and is not edited.
- Tests: `TestWatchJSONRunRowHasNoProfileProviderAccount` (new, in `watch_test.go`), existing `TestWatch*` and `internal/watch` tests.
- Command: `go test ./internal/watch/ -count=1 && go test ./internal/cli/ -run 'TestWatch' -count=1`
- Red step: the new test fails today: a row built with every exported field set marshals `profile`, `provider` and `account` keys.
- Depends on: none.
- Commit: `watch: drop the run row's profile, provider and account, which nothing writes (#5816)`
- Reviewer tier: standard.

#### S3: the console contract follows
- Acceptance: `json-contract.md`'s `JSONRun`/`JSONFinished` rows for `profile`/`provider`/`account` are removed, with one line saying the CLI stopped writing them at job-model P4 and that removal changed no byte on the wire (D4400). `schema.ts`'s comment says the four classes stay for a CLI older than this release; the classes themselves stay.
- Files: `console/docs/json-contract.md`, `console/src/shared/schema.ts` (comment only).
- Tests: existing `console/test/unit/schema.test.ts` unchanged and passing; `ee/coordinator/cli` contract test.
- Command: `cd console && npm run typecheck && npm run test:unit -- --maxWorkers=2 schema && cd .. && go test ./ee/coordinator/cli/ -count=1`
- Red step: none (documentation).
- Depends on: none (the wire is identical with or without S2).
- Commit: `console docs: the run row's profile, provider and account are gone (#5816)`
- Reviewer tier: light.

### Slice K: `check181` (#5817)

#### K1: Check 181 is retired
- Acceptance: `scripts/live-checks/check181.sh` and `check181_test.sh` are deleted, with their pair in `scripts/live_checks_test.go` and their entries in `docs/ci-affected-tests/read-map.json`. The Check 181 row and section in `docs/gcp-live-checklist.md` say **RETIRED** (one line: the profile keys and the two publish-side checks it measured are gone; a Bitbucket shared-job check is future work). `docs_checks_180_181_test.go` keeps Check 180's pins and pins the retired line for 181.
- Files: `scripts/live-checks/check181.sh` (deleted), `scripts/live-checks/check181_test.sh` (deleted), `scripts/live_checks_test.go`, `docs/ci-affected-tests/read-map.json`, `docs/gcp-live-checklist.md`, `internal/cli/docs_checks_180_181_test.go`.
- Tests: `TestDocsCheck181IsRetired` (new, in `docs_checks_180_181_test.go`), existing Check 180 pins.
- Command: `go test ./scripts/ -count=1 && go test ./internal/cli/ -run 'Docs' -count=1`
- Red step: `TestDocsCheck181IsRetired` fails today: the checklist says NOT RUN.
- Depends on: none.
- Commit: `live checks: retire Check 181, built on profile keys that are gone (#5817)`
- Reviewer tier: light.

### Slice P: `policy-stage-gate` (#5825)

#### P1: the policy stage asks the access gate for an edit, and always migrates
- Acceptance: before a write that carries a local edit (`pub`, a `derived` member classed "edit", the reseed), `policyMigrationConfirm` asks `settingsAccessGate(ctx, lc, "fugaro update")`. On a refusal or a failed roles read, the stage writes the node with the migration and the migration-class `derived` members only (or nothing, if the migration is empty), prints one warning naming `fugaro project policy publish` for a project admin with the gate's cause, and every later stage runs. A project admin's run is unchanged. `derivedMembers`' members are classed in one named list beside it; a test fails a new member left unclassed (U2). `settings_access.go`'s header and `docs/roles-scopes/spec.md` name no ungated door.
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_access_test.go` (new, `//fugaro:labels`), `internal/cli/settings_access.go` (comment), `docs/roles-scopes/spec.md`.
- Interfaces: consumes `settingsAccessGate` and the `userCallerLookup` fake `TestAccessSettings*` use. Produces `policyMigration.withoutEdit()` (the migration-only write), which T3 calls.
- Tests: `TestUpdatePolicyStageMigratesForACallerTheRolesRefuse`, `TestUpdatePolicyStageSkipsTheEditForACallerTheRolesRefuse`, `TestUpdatePolicyStagePublishesForAProjectAdmin`, `TestUpdatePolicyStageSkipLineCarriesTheGateCause`, `TestDerivedMembersAreAllClassed`; kept: `TestUpdateLeavesARunInFlightRunning`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestUpdatePolicyStage|TestDerivedMembers|TestAccessSettings|TestUpdateLeavesARunInFlightRunning|TestPolicyMigration|Docs' -count=1`
- Red step: the first two tests fail today: the stage publishes the edit for a refused caller.
- Depends on: none in this plan. **External:** fixes-after-0-42-2 A2 (`settings_access.go`, `docs/roles-scopes/spec.md`) and F2 (`init_policy_migrate.go`) merge first.
- Commit: `update: the policy stage asks the same role as policy publish, and always migrates (#5825)`
- Reviewer tier: opus with an independent review (a write guard and the HARD RULE). First read U2.

### Slice T: `typed-deletes` (#5826)

#### T1: `repos rm` and the allow-list removal ask nothing
- Acceptance: `repos rm` and `runProjectReposEdit`'s removal print their warning and proceed, in flight or not, at a terminal or without one, with no read of stdin. A job a live run is on is still kept and named. The `rm` help text promises no confirmation.
- Files: `internal/cli/project_repos_rm.go`, `internal/cli/project_enroll.go`, `internal/cli/project_repos_rm_test.go`, `internal/cli/project_policy_test.go` (its removal assertions), `website/content/cli-reference.md` (generated).
- Tests: `TestReposRmKeepsTheJobARunIsOnAndAsksNothing` (replaces `TestReposRmIsStrictWhileARunIsGoing`), `TestReposRmAsksNothingWithNoTerminal`, `TestReposAllowListRemovalAsksNothing`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestReposRm|TestReposAllowList|TestProjectPolicy|ClosedStdin|TestCliReference' -count=1`
- Red step: `TestReposRmAsksNothingWithNoTerminal` fails today: no terminal is refused.
- Depends on: none in this plan. **External:** fixes-after-0-42-2 C2 (`project_enroll.go`'s help text) merges first.
- Commit: `repos rm: no typed confirmation; a live run's job is still kept (#5826)`
- Reviewer tier: standard.

#### T2: `policy publish --delete` is the owner's own session
- Acceptance: `--delete` is refused in a coding agent's session (the `raiseOwnerOnly` shape: the reason and the owner's command, nothing written). At the owner's terminal it proceeds with no prompt. The in-flight refusal is unchanged.
- Files: `internal/cli/project_cmd.go` (the call site only), `internal/cli/project_policy_test.go`.
- Interfaces: consumes `agentMarker`, `initflow.AgentRefusal`.
- Tests: `TestPolicyPublishDeleteRefusedInAnAgentSession`, `TestPolicyPublishDeleteAsksNothingAtTheOwnersTerminal`; kept: the in-flight refusal test.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestPolicyPublishDelete|TestProjectPolicy|ClosedStdin' -count=1`
- Red step: `TestPolicyPublishDeleteAsksNothingAtTheOwnersTerminal` fails today: it reads the name.
- Depends on: none. `project_policy_test.go` is also T1's: T1 edits its repos-removal tests and T2 its `--delete` tests. Different functions, but one file in one level: **run T2 after T1** (kept edge).
- Commit: `policy publish --delete: the owner's own session, no prompt (#5826)`
- Reviewer tier: opus with an independent review (the allow-list's off switch).

#### T3: D846's typed name in `update` becomes the owner fence
- Acceptance: a loosening publish asks nothing at the owner's terminal. In a coding agent's session the stage writes `withoutEdit()` (P1), prints one line naming `fugaro update` for the owner, and every later stage runs. The grant and the owner's own account-choice waivers stay. `confirmTypedStrict` has no caller in `init_policy_migrate.go`.
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_access_test.go`.
- Interfaces: consumes `policyMigration.withoutEdit()` (P1), `agentMarker`.
- Tests: `TestUpdatePolicyLooseningAsksNothingAtTheOwnersTerminal`, `TestUpdatePolicyLooseningInAnAgentSessionStillMigrates`, `TestUpdatePolicyGrantStaysWaived`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestUpdatePolicy|TestPolicyMigration|TestUpdateLeavesARunInFlightRunning|ClosedStdin' -count=1`
- Red step: `TestUpdatePolicyLooseningAsksNothingAtTheOwnersTerminal` fails today.
- Depends on: P1 (one file, `init_policy_migrate.go`, and its `withoutEdit()`).
- Commit: `update: a loosening publish is the owner's session, and the migration lands anyway (#5826)`
- Reviewer tier: opus with an independent review (ceilings).

#### T4: the typed-confirmation helpers go
- Acceptance: `confirmRemoval`, `confirmRemovalStrict` (`project_cmd.go`), `confirmTyped` and `confirmTypedStrict` (`budget.go`) are deleted, along with their `pendingSites` entries and the comment citing "the ruling of 2026-11-06". `pendingSites` holds only entries of other tasks.
- Files: `internal/cli/project_cmd.go`, `internal/cli/budget.go`, `internal/cli/noprompt_lint_test.go`.
- Tests: the no-prompt lint (`TestNoPrompt*`), `ClosedStdin`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestNoPrompt|ClosedStdin|TestBudget' -count=1 && go build ./... && go vet ./internal/cli/`
- Red step: none (deletion; the build is the check).
- Depends on: T1, T2, T3 (their callers go first; `project_cmd.go` after T2). **External:** fixes-after-0-42-2 C1 (the last `confirmTyped` callers, `noprompt_lint_test.go`).
- Commit: `cli: the typed-confirmation helpers go with their last callers (#5826)`
- Reviewer tier: standard.

#### T5: the documents stop promising a typed name
- Acceptance: `docs/policy-migration.md` (the loosening publish and `--delete`) and any other living document `go test ./internal/cli/ -run Docs` or `git grep "typed confirmation\|project's name"` names for these four sites say what happens now. Release notes and other specs' plans stay as history. At most five documents; more is a finding.
- Files: `docs/policy-migration.md`, the pinned doc tests it moves (`docs_project_policy_reseed_test.go` if it pins a moved sentence).
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documentation).
- Depends on: T4 (documents state shipped behaviour).
- Commit: `docs: deletes and loosening publishes ask no typed name (#5826)`
- Reviewer tier: light.

### Slice A: `accounts-rm-bundle` (#5827)

#### A1: `accounts rm` removes the account's bundle entry
- Acceptance: before the config write, `accounts rm` refuses, writing nothing, while `inFlightRegistry` holds a live entry whose `credential` is the account; the line names the run short IDs and `fugaro runs ls`. Otherwise its first write removes `claude-oauth-token-<acct>` (`config.ClaudeAccountSecret`) from the bundle: `deleteBundleNode`, then `bundleAddVerified`, one verified version. An absent entry is not an error. Then the config write, secret delete and converge run as today. The pool rule is unchanged. The help text says the bundle entry goes too.
- Files: `internal/cli/accounts_rm.go`, `internal/cli/accounts_rm_bundle_test.go` (new, `//fugaro:labels`), `website/content/cli-reference.md` (generated).
- Interfaces: consumes `openBundleStore`, `deleteBundleNode`, `bundleAddVerified`, `inFlightRegistry`, `config.ClaudeAccountSecret`. No new helper in `creds.go`.
- Tests: `TestAccountsRmRemovesTheBundleEntry`, `TestAccountsRmRemovesTheBundleEntryFirst` (a failed config write leaves the bundle without it and a re-run converges), `TestAccountsRmRefusesWhileARunIsServedByTheAccount`, `TestAccountsRmWithNoBundleEntryStillRemoves`; kept: the `accountsRmPoolMember` tests.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestAccountsRm|TestCliReference|ClosedStdin' -count=1`
- Red step: `TestAccountsRmRemovesTheBundleEntry` fails today.
- Depends on: none.
- Commit: `accounts rm: the account's token leaves the credentials bundle too (#5827)`
- Reviewer tier: opus with an independent review (the bundle's writer).

#### A2: the documents follow
- Acceptance: `docs/project-claude-accounts.md`'s "Removing an account" says the bundle entry goes and the in-flight refusal.
- Files: `docs/project-claude-accounts.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documentation).
- Depends on: A1. **External:** fixes-after-0-42-2 F1 (same file) merges first.
- Commit: `docs: accounts rm removes the bundle entry (#5827)`
- Reviewer tier: light.

## Parallel execution

Edges kept (each has its reason in the graph):
- T3 needs P1: one file, `init_policy_migrate.go`, and the `withoutEdit()` it calls.
- T2 needs T1: one file, `project_policy_test.go`.
- T4 needs T1, T2, T3: it deletes the helpers their call sites used; `project_cmd.go` after T2.
- T5 needs T4; A2 needs A1: a document states shipped behaviour.

Levels: **1** S1, S2, S3, K1, P1, T1, A1. **2** T2, T3, A2. **3** T4. **4** T5. Critical path P1, T3, T4, T5 (four tasks, 6.5 units of the sizes in the graph). P1 also waits on fixes-after-0-42-2 A2 and F2, so the path really starts when those merge.

Edges broken: none. T3's edge is a shared file before it is an interface, so a contract would not let the two run side by side. T4 and T5 delete or describe what the others finish. Contract changes anticipated: none.

External waits (another plan's approved tasks, not merged): P1 after A2 and F2; T1 after C2; T4 after C1; A2 after F1.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/init_policy_migrate.go`, `init_policy_access_test.go` | P1, then T3 |
| `internal/cli/settings_access.go`, `docs/roles-scopes/spec.md` | P1 |
| `internal/cli/project_policy_test.go` | T1, then T2 |
| `internal/cli/project_cmd.go` | T2, then T4 |
| `internal/cli/project_repos_rm.go`, `project_repos_rm_test.go`, `project_enroll.go` | T1 |
| `internal/cli/budget.go`, `noprompt_lint_test.go` | T4 |
| `docs/policy-migration.md` | T5 |
| `internal/cli/accounts_rm.go`, `accounts_rm_bundle_test.go` | A1 |
| `docs/project-claude-accounts.md` | A2 |
| `internal/credsvc/identity_scope.go`, `docs/shared-jobs-default/contract.md`, `internal/projectpolicy/profiles_admission_test.go`, `internal/runner/projectjob_internal_test.go` | S1 |
| `internal/watch/facts.go`, `json.go`, `build.go`, `tui_test.go`, `internal/cli/watch_test.go` | S2 |
| `console/docs/json-contract.md`, `console/src/shared/schema.ts` | S3 |
| `scripts/live-checks/check181*.sh`, `scripts/live_checks_test.go`, `docs/ci-affected-tests/read-map.json`, `docs/gcp-live-checklist.md`, `internal/cli/docs_checks_180_181_test.go` | K1 |
| `website/content/cli-reference.md` (generated) | T1, A1 (level 1) |

One exception, kept on purpose: `website/content/cli-reference.md` is generated, and T1 and A1 both regenerate it in level 1. A conflict there is resolved by rerunning `go run ./ee/clidoc`, never by hand.

## Checks the plan takes

None. Retiring Check 181 removes an owner-run check that was never run.

## After-deploy steps

`fugaro update` only. P1 and T3 change what `update` itself does. No task adds a `### For operators` line beyond "run `fugaro update`".

## Considered and declined

- Keeping the three watch fields documented as unwritten (D4400: removed), or adding a version to watch's document to bump (D4400: the wire is unchanged).
- Rewriting Check 181 against the job-model, or only dropping the flags (D4401: retired).
- Stopping `update`, or leaving the policy stage ungated (D4402).
- Refusing `repos rm` while the repository's runs go (D4403): the held-job rule already protects them.
- Letting an agent remove the policy or publish a loosening (D4404, D4405).
- The issue's "refuse while a pool names the account" (D4406, F24), and removing at once while a run is served by the account (D4406).
- A shared bundle-removal helper in `creds.go` for A1: it would put A1 in line behind fixes-after-0-42-2 B2 and C3 for a two-call sequence.
