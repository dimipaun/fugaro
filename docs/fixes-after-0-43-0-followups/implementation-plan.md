# Implementation plan: follow-ups after 0.43.0, second batch

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. #5893's `creds rm` bullet is fixes-after-0-43-0 B2 (F17), and #5899's review notes are dropped (D4449): neither has a task. Answers that shaped the plan:
- D4440: at a terminal, `--ask` asks about a loosening and `--json` cuts it; `apply` and the chain publish as today (N3).
- D4441: the after-write hook exits non-zero on a warned policy step only (N2).
- D4442: `update`'s layer rewrite keeps `executable=true` only when the profiles are proven unchanged (U1).
- D4443: `removeRetiredProfileKeys` stays ungated, and a test pins what it removes (U2).
- D4444: `accounts rm` removes the token and both review-signing keys (U3).
- D4445: `FUGARO_SHARED_JOB_ACCOUNTS` is retired with the docs (S1, S2).
- D4446: a bulk add whose repositories are all outside the allow-list refuses (A1).
- D4447: the nightly's live legs run untraced (the owner's copy-in) and the dry drivers' windows widen (F1).
- D4448: an untyped `accounts add` is a `claude-oauth` add (E1).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `.claude/rules/credentials-service.md` covers S1 and S3. `.claude/rules/terraform.md` covers S2. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name. A shortened message leaves `internal/cli/testdata/laconic_allowlist.txt` and lowers `laconicAllowlistMax` in the same commit. Comments wrap at about 80 columns.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, a new dependency. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a credential value in a log, message or test, or a confirmation prompt.
- The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- With no person at the terminal (`--json`, no terminal), a loosening is never published; `--ask` is the only door that asks (N3's `TestPolicyLooseningAskAsksAndJSONCuts`).
- A warned policy step is never cleared as answered, by `update` or by the after-write hook (N1's `TestUpdateKeepsAWarnedPolicyStepOwed`, N2's `TestAfterWriteExitsNonZeroOnACutPolicy`). A missing checkout still exits 0 (N2's `TestAfterWriteRepositorySkipStillExitsZero`).
- `update` never publishes a layer whose executable keys changed without `--executable-changes` (U1's `TestUpdateLayerRewriteRefusesAChangedProfile`).
- `removeRetiredProfileKeys` writes only the removal of retired keys (U2's `TestUpdateRetiredProfileKeysWriteNothingElse`).
- `accounts rm` leaves no entry of the account in the bundle, in one verified version (U3's `TestAccountsRmRemovesTheReviewSigningKeys`).
- An installation at the previous release converges after `FUGARO_SHARED_JOB_ACCOUNTS` goes (S2's `TestUpdateConvergesATfvarsWithSharedJobAccounts`).

## Slices and tasks

### Slice N: `no-prompt-nits` (#5891)

#### N1: `update` keeps a warned policy step owed
- Acceptance: `clearAnsweredSteps` calls `applyStepAnswered`, so a warned policy step stays owed. `applyKeptLine` and `applyRunRecord`'s error gain a policy arm that names what the step needs (an admin, or `fugaro update` at a terminal), not `fugaro apply` again.
- Files: `internal/cli/apply.go`, `internal/cli/apply_test.go`.
- Tests: `TestUpdateClearsOnlyTheStagesItRan`, `TestUpdateKeepsAWarnedPolicyStepOwed` (new), `TestApplyKeptLineNamesWhatAPolicyStepNeeds` (new).
- Command: `go test ./internal/cli/ -run 'TestUpdateClearsOnlyTheStagesItRan|TestUpdateKeepsAWarnedPolicyStepOwed|TestApplyKeptLine' -count=1`
- Red step: `TestUpdateKeepsAWarnedPolicyStepOwed` fails today: the step is cleared.
- Depends on: none.
- Commit: `update: a warned policy step stays owed, and the kept line says what it needs (#5891)`
- Reviewer tier: standard.

#### N2: the after-write hook exits non-zero on a warned policy step
- Acceptance: `publishAfterWrite` takes the owed branch when the policy step warned (cut or refused): it exits non-zero, prints the "saved and is not live yet" line and records `chainSave`. A Repository skip keeps exit 0 and its own line (D4441).
- Files: `internal/cli/write_publish.go`, `internal/cli/write_publish_policy_test.go` (new).
- Tests: `TestAfterWriteExitsNonZeroOnACutPolicy`, `TestAfterWriteRepositorySkipStillExitsZero` (new).
- Command: `go test ./internal/cli/ -run 'TestAfterWrite' -count=1`
- Red step: `TestAfterWriteExitsNonZeroOnACutPolicy` fails today: exit 0.
- Depends on: none.
- Commit: `settings: a write whose policy publish was cut exits non-zero (#5891)`
- Reviewer tier: standard.

#### N3: a loosening reads `--ask` and `--json`
- Acceptance: in `policyMigrationConfirm`'s `!admitted` arm, `--json` counts as no person and cuts; `--ask` asks y/N through `confirmStageWrite`; `apply` and the chain at a terminal publish after the "loosens" line as today (D4440). `cutForRefusal` names the refusal's cause in one short clause. The stale comments go (`typedRig` and its unread `"aurora\n"`, `policyEgressWidening`, the "typed at a terminal" comment). The 140-character test stubs `selfCommand` to a full path.
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_migrate_test.go`, `internal/cli/init_policy_publish_test.go`.
- Tests: `TestPolicyLooseningAskAsksAndJSONCuts` (new), `TestPolicyLooseningWithNoTerminalAndNoYesIsCut` (new), `TestPolicyLooseningPrintsTheLoosensLine` (new), `TestUpdatePolicyLooseningWithNoTerminalStillMigrates` (full-path stub), `TestCutForRefusalWarningIsShort` (new).
- Command: `go test ./internal/cli/ -run 'TestPolicyLoosening|TestUpdatePolicyLoosening|TestCutForRefusal|TestUpdatePublishLooserNode|TestCeilingRaised' -count=1`
- Red step: `TestPolicyLooseningAskAsksAndJSONCuts` fails today: `--json` at a terminal publishes.
- Depends on: none.
- Commit: `policy: a loosening at a terminal reads --ask and --json (#5891)`
- Reviewer tier: opus with an independent review (the policy node every run is admitted by).

#### N4: dead options and an unpinned `Pause()`
- Acceptance: `projectSyncOptions.yes` and the two comments that say a `--yes` is registered go. `TestTheLineStaysDownThroughAWholeQuestion` asserts `ok`. A test fails when `initRun.asking`'s `r.rep.Pause()` is removed (mutation-checked, U3). The stale comments in `project_enroll_test.go` go.
- Files: `internal/cli/project_enroll.go`, `internal/cli/init_report_test.go`, `internal/cli/project_enroll_test.go`.
- Tests: `TestTheLineStaysDownThroughAWholeQuestion`, `TestAskingPausesTheLine` (new).
- Command: `go test ./internal/cli/ -run 'TestTheLineStaysDown|TestAskingPausesTheLine|TestProjectSync' -count=1`
- Red step: `TestAskingPausesTheLine` fails with `Pause()` removed (the mutation check, reverted).
- Depends on: none.
- Commit: `cli: drop a dead --yes field; pin the reporter's pause (#5891)`
- Reviewer tier: standard.

#### N5: stale typed-confirmation comments
- Acceptance: no test comment names `confirmTyped`, `confirmTypedStrict`, `confirmRemoval` or a typed confirmation that no longer exists, and no `--delete` test feeds input nothing reads (A4). Comments and fixtures only.
- Files: `internal/cli/managed_untrusted_test.go`, `internal/cli/noprompt_harness_test.go`, `internal/cli/update_repo_blocked_test.go`, `internal/cli/init_test.go`, `internal/cli/project_cmd_test.go`.
- Tests: the files' own tests.
- Command: `go test ./internal/cli/ -run 'TestManaged|TestNoPrompt|TestUpdateRepoBlocked|TestInit|TestProjectCmd' -count=1`
- Red step: none (comments).
- Depends on: none.
- Commit: `tests: drop comments about confirmations that no longer exist (#5891)`
- Reviewer tier: standard.

### Slice R: `removal-nits` (#5892)

The four message tasks share `laconic_allowlist.txt` and `laconic_census_test.go`, so they run R1, R2, R3, R4 in that order.

#### R1: `access_gate.go`'s refusals fit a line
- Acceptance: `accessRefusal` (all arms) and `accessNoCaller` fit about 140 characters once filled with a typical project and repository; their allow-list lines go and `laconicAllowlistMax` drops.
- Files: `internal/cli/access_gate.go`, `internal/cli/access_gate_test.go`, `internal/cli/update_access_test.go`, `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`.
- Tests: `TestLaconicAllowlistOnlyShrinks`, `TestAccessRefusalsAreShort` (new), the file's tests.
- Command: `go test ./internal/cli/ -run 'TestLaconic|TestAccess|TestUpdateAccess' -count=1`
- Red step: `TestAccessRefusalsAreShort` fails today.
- Depends on: none.
- Commit: `access: shorter refusals (#5892)`
- Reviewer tier: opus with an independent review (the roles gate).

#### R2: `settings_access.go`'s refusals, and `--delete` by a repository admin
- Acceptance: `settingsAccessRefused`, `settingsAccessUnreadable`, `settingsAccessNoOrigin` and `settingsAccessUnlistedRepo` fit about 140 characters once filled; their allow-list lines go. A repository-scoped admin is refused `policy publish --delete`.
- Files: `internal/cli/settings_access.go`, `internal/cli/settings_access_test.go`, `internal/cli/user_ls_me_test.go`, `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`.
- Tests: `TestAccessConfigWritesAskTheResolver` (new subtest "project policy publish --delete"), `TestSettingsAccessRefusalsAreShort` (new), `TestLaconicAllowlistOnlyShrinks`.
- Command: `go test ./internal/cli/ -run 'TestLaconic|TestAccessConfigWrites|TestSettingsAccess|TestUserLsMe' -count=1`
- Red step: `TestSettingsAccessRefusalsAreShort` fails today.
- Depends on: R1 (the allow-list and its census).
- Commit: `settings access: shorter refusals; --delete refuses a repository admin (#5892)`
- Reviewer tier: opus with an independent review (the roles gate).

#### R3: `policy publish --delete`'s precondition says what happened
- Acceptance: `deleteProjectPolicy`'s "was being confirmed" message says the node changed since it was read, under 140 characters; its unused `o` goes; its allow-list line goes. Stale comments in `project_policy_test.go` go.
- Files: `internal/cli/project_cmd.go`, `internal/cli/project_policy_test.go`, `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`.
- Tests: `TestProjectPolicyDeleteDeletesUnderTheETagItValidated`, `TestLaconicAllowlistOnlyShrinks`.
- Command: `go test ./internal/cli/ -run 'TestProjectPolicy|TestLaconic' -count=1`
- Red step: none (text).
- Depends on: R2 (the allow-list).
- Commit: `policy publish --delete: the precondition names no confirmation (#5892)`
- Reviewer tier: standard.

#### R4: the other "being confirmed" messages
- Acceptance: the messages in `init_policy_migrate.go`, `update_workspace.go` (two) and `update_route.go` say the node changed since it was read, each under 140 characters; their allow-list lines go and each pinning test changes with its sentence. Seven files, kept whole because each message moves with its pin.
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/update_workspace.go`, `internal/cli/update_route.go`, `internal/cli/init_policy_migrate_test.go`, `internal/cli/init_policy_publish_test.go`, `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`. A pin found in another file is that file's only change.
- Tests: `TestLaconicAllowlistOnlyShrinks`, the pinning tests.
- Command: `go test ./internal/cli/ -run 'TestLaconic|TestUpdatePolicy|TestPolicyMigrat|TestUpdateWorkspace|TestUpdateRoute' -count=1`
- Red step: none (text).
- Depends on: R3 (the allow-list); N3 (`init_policy_migrate.go` and both policy test files).
- Commit: `update: preconditions name no confirmation (#5892)`
- Reviewer tier: standard.

#### R5: the layer refusal fits with a full path
- Acceptance: the layer stage's refusal fits 140 characters with `selfCommand()` = `/opt/homebrew/bin/fugaro`; its test stubs that path.
- Files: `internal/cli/init_layer_stage.go`, `internal/cli/init_layer_stage_test.go`.
- Tests: `TestUpdateLayerStageRefusesExecutableChangesWithoutTheFlag`.
- Command: `go test ./internal/cli/ -run 'TestUpdateLayerStage' -count=1`
- Red step: the test, with the full-path stub, fails today (151 characters).
- Depends on: none.
- Commit: `update: the layer refusal fits a line with a full path (#5892)`
- Reviewer tier: standard.

#### R6: §8 names every door
- Acceptance: `docs/project-layer.md` §8 lists `config publish`, `config rollback`, `settings set|unset --layer project` and the update stage, and says in one sentence that `workflow add|rm` and `settings --layer repo` gate a repository's `fugaro.yaml` the same way.
- Files: `docs/project-layer.md`.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (text).
- Depends on: none.
- Commit: `docs(project-layer): every door the executable flag gates (#5892)`
- Reviewer tier: standard.

### Slice U: `ungated-writers` (#5893)

#### U1: `update`'s layer rewrite proves the profiles unchanged
- Acceptance: `rewriteTheLayer` publishes with `executable=true` only when the rewritten layer's `profiles:` part is byte-equal to the original's; otherwise it refuses as the layer stage does, naming `config publish --executable-changes`. Its comment says why. No role check (D4442).
- Files: `internal/cli/update_layer_routing.go`, `internal/cli/update_layer_routing_test.go`.
- Tests: `TestUpdateRewritesThePublishedLayer`, `TestUpdateLayerRewriteRefusesAChangedProfile` (new).
- Command: `go test ./internal/cli/ -run 'TestUpdateRewritesThePublishedLayer|TestUpdateLayerRewrite|TestUpdateStripsTheRetiredLayerKey|TestARetiredLayerKey' -count=1`
- Red step: `TestUpdateLayerRewriteRefusesAChangedProfile` fails today: it publishes.
- Depends on: none.
- Commit: `update: the layer rewrite publishes only when no executable key changed (#5893)`
- Reviewer tier: opus with an independent review (a write guard).

#### U2: `removeRetiredProfileKeys` writes nothing else
- Acceptance: a test pins that the node written differs from the node read only by retired keys; the function's comment names it a migration-only write that asks no role, as `withoutEdit` (D4443).
- Files: `internal/cli/update_profile_keys.go`, `internal/cli/update_profile_keys_test.go`.
- Tests: `TestUpdateRetiredProfileKeysWriteNothingElse` (new), `TestUpdateRemovesRetiredProfileKeys`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiredProfileKeys|TestUpdateRemovesRetiredProfileKeys|TestUpdateRemovesProfileProvider' -count=1`
- Red step: none (it pins today's behaviour).
- Depends on: none.
- Commit: `update: pin that the retired-key write changes nothing else (#5893)`
- Reviewer tier: opus with an independent review (a policy writer).

#### U3: `accounts rm` removes the review-signing keys
- Acceptance: `accountsRmBundle` removes the token, `…--review-signing` and `…--review-signing-previous` in one verified version; the "last credential" refusal counts what is left after all three go. One line names the keys removed. Removing an account with no keys behaves as today.
- Files: `internal/cli/accounts_rm.go`, `internal/cli/accounts_rm_bundle_test.go`.
- Tests: `TestAccountsRmRemovesTheReviewSigningKeys` (new), `TestAccountsRmRemovesTheBundleEntry`.
- Command: `go test ./internal/cli/ -run 'TestAccountsRm' -count=1`
- Red step: `TestAccountsRmRemovesTheReviewSigningKeys` fails today: the keys stay.
- Depends on: none.
- Commit: `accounts rm: remove the account's review-signing keys too (#5893)`
- Reviewer tier: opus with an independent review (the credentials bundle).

### Slice S: `security-shared-job` (#5894)

#### S2: `FUGARO_SHARED_JOB_ACCOUNTS` goes
- Acceptance: the variable is gone from `credentials_serve.go`, `cover.go`'s allow-list and its stale comment, `infra.CredentialsService.SharedJobAccounts`, both `variables.tf` and `modules/installation/credentials.tf`, and the Terraform test that pinned it. An installation whose saved tfvars still carries `shared_job_accounts` converges (U1); if Terraform refuses it, `update` drops the key from the saved tfvars in this change. Eight files, kept whole: the variable and its pins go in one commit.
- Files: `internal/cli/credentials_serve.go`, `internal/cli/credentials_serve_test.go`, `internal/infra/tf/cover.go`, `internal/infra/tfvars.go`, `deploy/terraform/gcp/modules/installation/credentials.tf`, `deploy/terraform/gcp/modules/installation/variables.tf`, `deploy/terraform/gcp/roots/installation/variables.tf`, `deploy/terraform/terraform_test.go`.
- Tests: `TestUpdateConvergesATfvarsWithSharedJobAccounts` (new), `go test ./internal/infra/tf/`, `go test -tags terraform ./deploy/terraform/ -run Credentials`.
- Command: `go test ./internal/infra/... -count=1 && go test ./internal/cli/ -run 'TestCredentialsServe|TestUpdateConvergesATfvars' -count=1 && go test -tags terraform ./deploy/terraform/ -run Credentials -count=1 && terraform fmt -check -recursive deploy/terraform`
- Red step: `TestUpdateConvergesATfvarsWithSharedJobAccounts` written first against the trimmed module.
- Depends on: none.
- Commit: `credentials service: retire FUGARO_SHARED_JOB_ACCOUNTS (#5894)`
- Reviewer tier: opus with an independent review (Terraform, the credentials service).

#### S3: credsvc tests say what they test
- Acceptance: the tests and helpers of F21 are renamed and their docs say they refuse a caller whose claim does not map to the repository. No assertion changes.
- Files: `internal/credsvc/workflowsecrets_test.go`, `internal/credsvc/review_test.go`, `internal/credsvc/admission_restore_test.go`.
- Tests: `go test ./internal/credsvc/`.
- Command: `go test ./internal/credsvc/ -count=1`
- Red step: none (names).
- Depends on: none.
- Commit: `credsvc: tests no longer name the retired shared class (#5894)`
- Reviewer tier: opus with an independent review (`internal/credsvc`).

#### S1: `SECURITY.md` follows
- Acceptance: no line of `SECURITY.md` describes a shared project job class or `FUGARO_SHARED_JOB_ACCOUNTS`; each pinning test changes with its sentence; `website/content/security.md` is regenerated, not hand-edited.
- Files: `SECURITY.md`, `website/content/security.md` (generated), `internal/cli/docs_security_test.go`.
- Tests: `TestSecurityMdStatesTheCredentialsService`, `TestSecurityMdNamesTheCredentialsServicesKnownLimits`, `TestDocsSecurityMdStatesTheBatchRunsIdentity`, `docs_website_security_test.go`.
- Command: `go run ./internal/clidoc && go test ./internal/cli/ -run 'Docs|TestSecurityMd' -count=1 && (cd website && npm run check)`
- Red step: none (text).
- Depends on: S2 (the document states shipped behaviour). External: fixes-after-0-43-0 B3, which edits the same two files; S1 starts after B3 merges.
- Commit: `SECURITY.md: no shared project job class (#5894)`
- Reviewer tier: opus with an independent review (`SECURITY.md`).

### Slice K: `check670-script` (#5895)

#### K1: Check 670 waits for run 1 and tests every refusal part
- Acceptance: run 1 is polled to a terminal state before step 5 (unmeasured if it never ends, with the reason); the dry driver adds variants that drop "fugaro runs ls" and "nothing was removed", each a finding; both "to confirm" guards, the fake's `rm.asks` branch and `test_a_removal_that_asks_is_a_finding` go.
- Files: `scripts/live-checks/check670.sh`, `scripts/live-checks/check670_test.sh`.
- Tests: `check670_test.sh`.
- Command: `bash scripts/live-checks/check670_test.sh`
- Red step: the new "does not name fugaro runs ls" test fails against the script with that word dropped from its `for want` loop (a mutation, reverted).
- Depends on: none.
- Commit: `check670: wait for run 1; test each part of the refusal (#5895)`
- Reviewer tier: standard.

### Slice A: `bulk-add-tests` (#5896)

#### A1: bulk add refuses zero admitted, and the gaps are tested
- Acceptance: a pattern whose listed repositories are all outside the allow-list refuses, exit 1, naming `--allow-list-only` (D4446); the excluded-project exit 0 stays. Tests cover the zero-admitted refusal's sentence, a typed prefix beating the allow-list, the bulk "no policy is published", a nested name, and a pattern plus a bare `owner/name`.
- Files: `internal/cli/project_enroll_bulk.go`, `internal/cli/project_enroll_bulk_test.go`.
- Tests: `TestReposAddBulkRefusesWhenNothingIsAdmitted`, `TestReposAddBulkTypedPrefixBeatsTheAllowList`, `TestReposAddBulkNoPolicyPublished`, `TestReposAddBulkNestedName`, `TestReposAddBulkPatternAndBareName` (all new), `TestReposAddBulkDoesNotRefuseAProjectWithNoAdmittedRepository`.
- Command: `go test ./internal/cli/ -run 'TestReposAddBulk' -count=1`
- Red step: `TestReposAddBulkRefusesWhenNothingIsAdmitted` fails today: exit 0.
- Depends on: none.
- Commit: `repos add: refuse a bulk add that admits nothing; cover the gaps (#5896)`
- Reviewer tier: standard.

### Slice F: `flaky-live-shards` (#5897)

#### F1: the dry drivers' windows widen
- Acceptance: no dry driver named in F28 sets a window under 30 seconds of wall time where a fake's fault must be seen within it; a poll interval of 0 becomes a short positive one. `live_checks_test.go`'s comment names CI's real `-timeout`. No check script's own logic changes.
- Files: `scripts/live-checks/check343_test.sh`, `scripts/live-checks/check341_test.sh`, `scripts/live-checks/check-740-run-messages_test.sh`, `scripts/live-checks/check-760-runs-ls-speed_test.sh`, `scripts/live_checks_test.go`.
- Tests: the four dry drivers.
- Command: `for t in check343 check341 check-740-run-messages check-760-runs-ls-speed; do bash scripts/live-checks/${t}_test.sh || exit 1; done`
- Red step: none (timing). Each driver passes under `GOMAXPROCS=1 nice -n 19` with a CPU hog running.
- Depends on: none.
- Commit: `scripts: dry drivers wait long enough to see a fault under load (#5897)`
- Reviewer tier: standard.

#### F2: `TestUpdateConvergesTheReleaseBehind` under load
- Acceptance: the test is run with `-race -count=200` at `GOFLAGS=-p=2` alongside a loaded package. If it fails, the cause is fixed and a test pins it. If it never fails, a comment on #5897 records the command and the count, and #5897 stays open for it.
- Files: `internal/cli/update_pin_test.go` (if a cause is found), and what the cause needs.
- Tests: `TestUpdateConvergesTheReleaseBehind`.
- Command: `GOFLAGS=-p=2 go test -race ./internal/cli/ -run 'TestUpdateConvergesTheReleaseBehind$' -count=200`
- Red step: the failing run itself, if any.
- Depends on: none.
- Commit: `update: <the cause> (#5897)`, or none.
- Reviewer tier: standard.

### Slice C: `console-depth-test` (#5898)

#### C1: the depth test asserts behaviour, not the stack
- Acceptance: the `toThrow(RangeError)` precondition goes; the two behavioural assertions stay. The test passes on a worker thread and with `--stack-size=4000`.
- Files: `console/test/unit/source-new-reads.test.ts`.
- Tests: that file.
- Command: `cd console && npm run test:unit -- --maxWorkers=2 test/unit/source-new-reads.test.ts`
- Red step: `node --stack-size=4000` on the old test fails it.
- Depends on: none.
- Commit: `console: the nested-depth test no longer depends on the stack size (#5898)`
- Reviewer tier: standard.

### Slice E: `older-edges` (#5899)

#### E1: an untyped `accounts add` is a `claude-oauth` add
- Acceptance: with no `--type` and no existing credential for the name, `accounts add NAME` writes what `--type claude-oauth` writes: the credential and the pool of one. An existing credential's type is kept. On a project with a routing table the token is then served.
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_add_test.go`, `internal/cli/accounts_routing_test.go`.
- Tests: `TestAccountsAddUntypedIsClaudeOAuth`, `TestAccountsAddUntypedOnARoutingProjectIsServed` (new).
- Command: `go test ./internal/cli/ -run 'TestAccountsAdd' -count=1`
- Red step: `TestAccountsAddUntypedIsClaudeOAuth` fails today: no credential, no pool.
- Depends on: none.
- Commit: `accounts add: no --type means claude-oauth (#5899)`
- Reviewer tier: opus with an independent review (credentials).

#### E2: the `agent.oauth_token` rung is retired
- Acceptance: `claudeAccountChoice` no longer takes a name from `a.OAuthToken` or `co.Agent.OAuthToken`; the runner's dead read in `accountchoice.go` goes. A checkout that still writes the key picks the account as one that does not.
- Files: `internal/cli/run.go`, `internal/cli/launch_no_auth_test.go`, `internal/runner/accountchoice.go`, `internal/runner/accountchoice_test.go`.
- Tests: `TestLaunchIgnoresARetiredOAuthTokenKey` (new), `go test ./internal/runner/ -run AccountChoice`.
- Command: `go test ./internal/cli/ -run 'TestLaunch|TestRunOAuth|TestAccountAlias' -count=1 && go test ./internal/runner/ -run 'AccountChoice' -count=1`
- Red step: `TestLaunchIgnoresARetiredOAuthTokenKey` fails today: the name is taken.
- Depends on: none.
- Commit: `run: the retired agent.oauth_token no longer picks an account (#5899)`
- Reviewer tier: opus with an independent review (credential selection).

#### E3: the texts follow
- Acceptance: `docs/project-claude-accounts.md`, the `default_claude_account` row of `internal/settings/registry.go` and `schemas/settings.schema.json` no longer name `agent.oauth_token` as a rung.
- Files: `docs/project-claude-accounts.md`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/docs_project_named_oauth_tokens_test.go`.
- Tests: `TestDocsProjectClaudeAccountsOperatorGuide`, `go test ./schemas/ -run TestSettingsSchema`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./schemas/ ./internal/settings/ -count=1`
- Red step: none (text).
- Depends on: E2 (the documents state shipped behaviour).
- Commit: `docs: agent.oauth_token is not a rung (#5899)`
- Reviewer tier: standard.

## Parallel execution

Edges kept (each has its reason in the graph):
- R2 needs R1, R3 needs R2, R4 needs R3: one file, `laconic_allowlist.txt` (and its census).
- R4 needs N3: `init_policy_migrate.go` and both policy test files.
- S1 needs S2: the document states shipped behaviour.
- E3 needs E2: the documents state shipped behaviour.

Levels: **1** N1, N2, N3, N4, N5, R1, R5, R6, U1, U2, U3, S2, S3, K1, A1, F1, F2, C1, E1, E2. **2** R2, S1, E3. **3** R3. **4** R4. That is 25 tasks in four levels. Level 1 is 20, at the cap of 20 cloud runs. S1 also waits on fixes-after-0-43-0 B3. The critical path is R1, R2, R3, R4: four short message tasks on one file.

Edges broken: none. Every kept edge is a shared file or a document of shipped behaviour, not an interface, so a contract would not let the two sides run side by side. Contract changes anticipated: none.

If all 25 are launched, that is 25 runs. Eleven are opus-reviewed security paths: N3, R1, R2, U1, U2, U3, S1, S2, S3, E1, E2.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/apply.go`, `apply_test.go` | N1 |
| `internal/cli/write_publish.go`, `write_publish_policy_test.go` | N2 |
| `internal/cli/init_policy_migrate.go`, `init_policy_migrate_test.go`, `init_policy_publish_test.go` | N3, then R4 |
| `internal/cli/init_policy_publish.go` | N3 |
| `internal/cli/project_enroll.go`, `init_report_test.go`, `project_enroll_test.go` | N4 |
| `internal/cli/managed_untrusted_test.go`, `noprompt_harness_test.go`, `update_repo_blocked_test.go`, `init_test.go`, `project_cmd_test.go` | N5 |
| `internal/cli/testdata/laconic_allowlist.txt`, `laconic_census_test.go` | R1, then R2, then R3, then R4 |
| `internal/cli/access_gate.go`, `access_gate_test.go`, `update_access_test.go` | R1 |
| `internal/cli/settings_access.go`, `settings_access_test.go`, `user_ls_me_test.go` | R2 |
| `internal/cli/project_cmd.go`, `project_policy_test.go` | R3 |
| `internal/cli/update_workspace.go`, `update_route.go` | R4 |
| `internal/cli/init_layer_stage.go`, `init_layer_stage_test.go` | R5 |
| `docs/project-layer.md` | R6 |
| `internal/cli/update_layer_routing.go`, `update_layer_routing_test.go` | U1 |
| `internal/cli/update_profile_keys.go`, `update_profile_keys_test.go` | U2 |
| `internal/cli/accounts_rm.go`, `accounts_rm_bundle_test.go` | U3 |
| `internal/cli/credentials_serve.go`, `credentials_serve_test.go`, `internal/infra/tf/cover.go`, `internal/infra/tfvars.go`, `deploy/terraform/gcp/modules/installation/credentials.tf`, `modules/installation/variables.tf`, `roots/installation/variables.tf`, `deploy/terraform/terraform_test.go` | S2 |
| `internal/credsvc/workflowsecrets_test.go`, `review_test.go`, `admission_restore_test.go` | S3 |
| `SECURITY.md`, `website/content/security.md`, `internal/cli/docs_security_test.go` | S1 (after fixes-after-0-43-0 B3) |
| `scripts/live-checks/check670.sh`, `check670_test.sh` | K1 |
| `internal/cli/project_enroll_bulk.go`, `project_enroll_bulk_test.go` | A1 |
| `scripts/live-checks/check343_test.sh`, `check341_test.sh`, `check-740-run-messages_test.sh`, `check-760-runs-ls-speed_test.sh`, `scripts/live_checks_test.go` | F1 |
| `internal/cli/update_pin_test.go` | F2 |
| `console/test/unit/source-new-reads.test.ts` | C1 |
| `internal/cli/accounts_add.go`, `accounts_add_test.go`, `accounts_routing_test.go` | E1 |
| `internal/cli/run.go`, `launch_no_auth_test.go`, `internal/runner/accountchoice.go`, `accountchoice_test.go` | E2 |
| `docs/project-claude-accounts.md`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/docs_project_named_oauth_tokens_test.go` | E3 |

A pin a message task finds in a file another task of its level writes makes it wait for that task.

## Owner-run

- D4447, F27: copy `docs/pending-workflows/ci-live-no-trace.yml.snippet` into `.github/workflows/ci.yml` as its README section says (the `if [ "$TRACE" = true ]` before `traced=(strace …` gains `&& [ "${ONLY:-}" != live ]`), commit, and read the next scheduled `ci`. Then delete the snippet and its section. No agent does this step.

## Checks the plan takes

None new. Checks 1380–1389 are reserved and unused. Check 670's next owner run exercises K1.

## After-deploy steps

`fugaro update` only. S2 changes the credentials service's environment, which the next `update` re-applies. No task adds a `### For operators` line beyond "run `fugaro update`".

## Considered and declined

- `--ask` cutting a loosening like `--json` (D4440). Leaving every flag unread (D4440).
- A Repository skip exiting non-zero from the after-write hook (D4441).
- A lenient `prev` in `publishLayer` for every caller; a role check on the layer rewrite (D4442).
- Gating `removeRetiredProfileKeys` and warning (D4443).
- Keeping the review-signing keys after `accounts rm` (D4444).
- `SECURITY.md` alone, leaving the dead variable rendered (D4445).
- Keeping exit 0 for a bulk add that admits nothing (D4446).
- Fewer live legs or workers (D4447): slower CI, the cause untouched.
- Refusing an untyped add on a routing project only (D4448).
- Wiring `agent.oauth_token` as a rung: it contradicts D4383.
- #5899's review notes (D4449) and #5893's `creds rm` bullet (fixes-after-0-43-0 B2).
