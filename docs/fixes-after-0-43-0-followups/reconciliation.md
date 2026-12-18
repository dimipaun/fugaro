# Reconciliation: follow-ups after 0.43.0, second batch

Checked against `main` at `be24820671` on 2026-12-18. Where this disagrees with `spec.md`, this wins.

## Capability map

Nine issues, one module each. They share no interface, only files, which the plan orders. Map approved by the owner, 2026-12-18.

| Module | Issue | Responsibility | Depends on |
| --- | --- | --- | --- |
| `no-prompt-nits` | #5891 | The no-prompt T3/T4 leftovers: owed steps, the after-write exit, loosening flags, tests | none |
| `removal-nits` | #5892 | Refusal lengths, the scoped-admin test, stale "being confirmed" wording, the layer doors | none |
| `ungated-writers` | #5893 | `update`'s two policy/layer writers, `accounts rm`'s signing keys | none |
| `security-shared-job` | #5894 | `SECURITY.md`, the dead shared-job variable, stale credsvc test names | external: fixes-after-0-43-0 B3 (`SECURITY.md`) |
| `check670-script` | #5895 | Check 670's script and its dry driver | none |
| `bulk-add-tests` | #5896 | `repos add` bulk: tests and the zero-admitted refusal | none |
| `flaky-live-shards` | #5897 | The nightly's `scripts-live` legs and one intermittent test | owner: copy a staged workflow line |
| `console-depth-test` | #5898 | One console unit test's environment-dependent precondition | none |
| `older-edges` | #5899 | Untyped `accounts add`, the retired `agent.oauth_token` rung | none |

## Assumptions

- A1. "Cut" a loosening (D4440) means what `policyMigration.cutTo` does today: migrate the node without the local edits and warn.
- A2. "The kept-step line" (#5891) is `applyKeptLine` and `applyRunRecord`'s final error in `internal/cli/apply.go`.
- A3. "The shared gate refusal texts" (#5892) are the templates in `access_gate.go` and `settings_access.go` that more than one command prints.
- A4. The "8 places" of stale T4 test comments (#5891) cannot be matched to a list. The plan sweeps every test comment that names a deleted helper (`confirmTyped`, `confirmTypedStrict`, `confirmRemoval`) or a typed confirmation, which covers any eight.

## Findings

### no-prompt-nits (#5891)

- **F1 (Present).** `(*initEngine).clearAnsweredSteps` (`internal/cli/apply.go`) calls `applyAnswered(st)` with its own copy of the Repository-skip rule, never `applyStepAnswered`. A cut loosening returns `Outcome{Changed: true, Warned: true}`, which `applyAnswered` reads as answered, so the owed policy step is cleared. `TestUpdateClearsOnlyTheStagesItRan` (`apply_test.go`) is the test to extend.
- **F2 (Present).** `publishAfterWrite` (`internal/cli/write_publish.go`) takes the owed branch only on an error, `res.Failed` or `res.Left`. A warned policy stage sets none, so the hook exits 0 with no "saved and is not live yet" line and no `chainSave` record. That contradicts `afterWriteNotLive`'s doc (D2614: "the command exits non-zero"). `afterWriteKept` would catch it but is never reached on this path, and it also counts a Repository skip (D4441).
- **F3 (Present, security path).** `policyMigrationConfirm` (`internal/cli/init_policy_migrate.go`), in the `!admitted` arm, tests only `stdinIsTerminal(cmd.InOrStdin())`, never `c.Ask`, `c.JSON` or `c.NonInteractive`. The arm above it uses `initflow.PersonAtTheTerminal(c)`. `--non-interactive` is not a flag: `fugaro apply` and the chain set `nonInteractive` themselves. **Found in review:** `c.JSON` is not only the person's `--json`. `publishAfterWrite` (`write_publish.go`), `accounts_add_converge.go` and `project_enroll_converge.go` run the stages with `asJSON: true`, so `settings set`, `accounts add` and `repos add` at a terminal would read as `--json`; the person's own flag is `boolFlag(cmd, "json")`, as `askAtTerminal` (`managed_ask.go`) reads it. And the arm passes `restoreAsk(c, c.Ask && managed)`: `--ask` asks only on a managed project today. This is the policy node every run is admitted by (D4440).
- **F4 (Present, test gap).** Every no-terminal loosening test passes `Env.Yes`, so `confirmStageWrite`'s `NeedsTerminal` refusal after `cutTo` is never reached. No test contains "this publish loosens", "this publishes the project's first policy node" or `looseningWhy`.
- **F5 (Present).** `applyKeptLine` ends "Run `fugaro apply` again…", and `applyRunRecord`'s error says "…still owed; run `fugaro apply` again". Neither is true for a warned policy step: a refused caller needs an admin, and a widening with no terminal needs `fugaro update` at a terminal (as `cutTo`'s own warning says). There are already Repository and WorkspaceProject arms; a policy arm is missing. The WorkspaceProject arm (on the allow-list) still says the step is confirmed "by the name typed at its terminal" (found in review).
- **F6 (Present, comments).** `typedRig` (`init_policy_publish_test.go`) still describes typing the project's name and feeds `"aurora\n"`, which nothing reads. `policyEgressWidening` (`init_policy_publish.go`) mentions "the typed-name waivers". Another comment in `init_policy_publish_test.go` says "the project's name typed at a terminal did not confirm the publish".
- **F7 (Present).** `TestUpdatePolicyLooseningWithNoTerminalStillMigrates` stubs `selfCommand` to `fugaro`. The warning is 139 characters there and 157 with `/opt/homebrew/bin/fugaro`. `cutForRefusal` puts the whole `settingsAccessRefused` text (over 300 characters) into its warning.
- **F8 (Present, T4).** `deleteProjectPolicy` (`project_cmd.go`) never reads `o`. `projectSyncOptions.yes` (`project_enroll.go`) is dead, and its comment and `runProjectSync`'s doc say a `--yes` is registered; nothing registers one. `TestTheLineStaysDownThroughAWholeQuestion` (`init_report_test.go`) drops `askAtTerminal`'s `ok`. Nothing pins `initRun.asking`'s `r.rep.Pause()`: the `\r\x1b[K` the test expects can come from the run writer's own take-down (not mutation-checked, U3).
- **F9 (Present, comments).** Test comments still name deleted helpers or a typed confirmation: `managed_untrusted_test.go` (`TestManagedFlagProjectNumberErrorIsBounded`), `project_enroll_test.go`, `noprompt_harness_test.go`, `project_policy_test.go`, `update_repo_blocked_test.go`, `init_test.go`, `project_cmd_test.go`, and (found in review) `budget_kill_workspace_test.go`, `project_enroll_converge_test.go`. `--delete` tests in `project_policy_test.go` and `update_version_stamp_gate_test.go` still feed `"aurora\n"`.

### removal-nits (#5892)

- **F10 (Present, security path).** Shared gate refusals over 140 characters before their placeholders are filled: `accessRefusal` (project and repository arms) and `accessNoCaller` (`access_gate.go`); `settingsAccessRefused` (both arms), `settingsAccessUnreadable`, `settingsAccessNoOrigin`, `settingsAccessUnlistedRepo` (`settings_access.go`), between 164 and 395. `settingsAccessRefused` and `settingsAccessUnreadable` also carry "(finding F19)" / "(finding F21)", internal labels a message may not carry (found in review). `accessNoCaller`'s text is pinned in `user_ls_me_test.go`. Each is on `internal/cli/testdata/laconic_allowlist.txt`. A shortened one leaves the list and `laconicAllowlistMax` (`laconic_census_test.go`) drops with it, or `TestLaconicAllowlistOnlyShrinks` fails. Pinned fragments: `access_gate_test.go`, `update_access_test.go` ("needs admin at project scope"), `user_ls_me_test.go`, `settings_access_test.go`. This is the roles gate (F19/F21 of its own plan).
- **F11 (Present, test gap).** `TestAccessConfigWritesAskTheResolver` (`settings_access_test.go`) has a "project policy publish" subtest, but nothing tests `policy publish --delete` by a repository-scoped admin.
- **F12 (Present).** "changed while this … was being confirmed" names a step that no longer exists: `deleteProjectPolicy` (`project_cmd.go`, allowlist), `init_policy_migrate.go` (allowlist), `update_workspace.go` (two, allowlist), `update_route.go` (allowlist). Pinned by `init_policy_publish_test.go`, `init_policy_migrate_test.go` and `project_policy_test.go`.
- **F13 (Present).** The layer stage's refusal (`init_layer_stage.go`) is 127 characters plus `selfCommand()`: 151 with a Homebrew path. `TestUpdateLayerStageRefusesExecutableChangesWithoutTheFlag` checks the length but stubs nothing, so it measures the test binary's own `os.Args[0]`.
- **F14 (Present, doc).** `docs/project-layer.md` §8 says `--executable-changes` gates `config publish` and the update stage only. `config rollback` (`config_rollback.go`) and `settings set|unset --layer project` (`settings_set.go`) gate it too. `workflow add|rm` (`workflowExecutableRefusal`) gates a repository's `fugaro.yaml`, not the project layer. No test pins the sentence.

### ungated-writers (#5893)

- **F15 (Present, security path).** `rewriteTheLayer` (`update_layer_routing.go`) calls `publishLayer(..., true, ...)`. Its reason: the old layer no longer parses, so the gate would count every executable key as changed. What it strips is `config.RetiredKeyNotes`' `defaults.` paths only (today `defaults.agent.auth`), never `profiles:`, where every `config.ExecutableKeys` member lives. Nothing checks that. It asks no role either; the layer stage asks `settingsAccessGate`. #5857's `withoutEdit` is the precedent for a migration-only write going ahead without the role (D4442).
- **F16 (Present, security path).** `removeRetiredProfileKeys` (`update_profile_keys.go`) writes `projectpolicy.PathShared()` with `PutIfMatch` after `budgetDBUnadopted` and `agentMarker` only, no `settingsAccessGate` (`policy publish` asks one). It removes keys this release no longer reads and, **found in review**, whole unused `standard-<provider>` profiles (`projectpolicy.RemoveProfiles(out, e.forgeDefaultsGone)`) (D4443).
- **F17 (Wrong in detail; planned elsewhere).** `creds rm` does not remove the entry and leave the copy: `credsRmCopyBack` refuses first and removes nothing. fixes-after-0-43-0 (#5900, merged) task B2 (D4421) replaces that refusal with the disable itself. No task here.
- **F18 (Present, security path).** `accountsRmBundle` (`accounts_rm.go`) removes only the token entry. The account's review-signing keys, `config.ReviewSigningKeySecret`/`ReviewSigningKeyPreviousSecret` (`claude-oauth-token-<acct>--review-signing` and `…-previous`, written by `creds set --generate`), stay, and no command can remove them afterwards (`creds rm` is Bitbucket-only). The issue's "`accounts add --review-signing`" is wrong: no such flag. fixes-after-0-42-2-followups A1 did not cover them. Removing them stops that account's verdicts verifying; `docs/c39-review-identity/spec.md` §6.3 already names re-reviewing the head as the remedy for a retired key (D892). `accountsRmBundle`'s "the bundle's last credential" refusal counts one entry going.

### security-shared-job (#5894)

- **F19 (Present, security path).** `SECURITY.md` describes the retired shared project job class on 19 lines, not two, including `FUGARO_SHARED_JOB_ACCOUNTS`. Pinned in `docs_security_test.go` by `TestSecurityMdStatesTheCredentialsService`, `TestSecurityMdNamesTheCredentialsServicesKnownLimits` and `TestDocsSecurityMdStatesTheBatchRunsIdentity`. `docs_website_security_test.go` holds `website/content/security.md` to it; that page is generated by `go run ./internal/clidoc`. fixes-after-0-43-0 B3 (not yet merged) also edits `SECURITY.md` and `docs_security_test.go`.
- **F20 (Present; dead variable).** No code reads `FUGARO_SHARED_JOB_ACCOUNTS` since #5564/#5592. It is still declared (`envSharedJobAccounts`, `credentials_serve.go`), allowed (`internal/infra/tf/cover.go`), carried (`infra.CredentialsService.SharedJobAccounts`, `tfvars.go`, `omitempty`; **corrected in review:** `infra.ForgetUndeclaredJobRows` reads and rewrites it, and `update_retire_jobs.go` uses `[]infra.CredentialsSharedJob`), declared in both `variables.tf` (installation module and root), rendered (`modules/installation/credentials.tf`) and pinned (`deploy/terraform/terraform_test.go`, `roots/installation/tests/installation.tftest.hcl`, the golden plans `internal/infra/tf/testdata/golden/installation-credentials.plan.json` and `installation-mobile.plan.json` with `credentials_golden_test.go`, `internal/infra/credentials_tables_test.go`, `internal/infra/testdata/installation-credentials.tfvars.json`). Stale prose (found in review): `update_retire_jobs_test.go`, `init_credentials_test.go`, `accounts_add_converge_test.go`, `internal/credsvc/tables_contract_test.go`, Check 96 (`scripts/live-checks/check96.sh`, `shared_job_env_stop`, pinned by `docs_check96_test.go`), `docs/credentials-service/runbook.md`, `docs/multi-model.md`, `docs/git-providers.md`. A Terraform path (`.claude/rules/terraform.md`).
- **F21 (Present, tests).** #5870 (`a2e2899e16`) left stale names and docs in `internal/credsvc`: `TestWorkflowSecretsRefusesSharedReviewLauncherAndPersonCallers` and its "a shared project job" label, the "a shared project job" subtest of `TestWorkflowSecretsV2RefusesEachOtherClass` (`workflowsecrets_test.go`), and the fixture helpers `newSharedCodingSvc`, `sharedRunToken`, `sharedRunTokenOf`, `sharedJobToken` (`review_test.go`, used by `admission_restore_test.go`).

### check670-script (#5895)

- **F22 (Present).** The script is Check 670 (`scripts/live-checks/check670.sh`, retired-Check-181's successor, #5876). Step 5 is `step_removal`; run 1 is `step_run` (`RUN1_ID`), which says "It is not waited for here". The CLI refuses a removal while any run it would stop is live, run 1 included, so the check can fail for a reason that is not a finding.
- **F23 (Present, test gap).** `check670_test.sh`'s fake has only `rm.norun` (drops the short ID). Nothing drops "fugaro runs ls" or "nothing was removed" from the refusal.
- **F24 (Present).** Two `grep -qF -- "to confirm"` guards in `step_removal` are dead: `project repos rm` prompts for nothing since #5872, and stdin is `/dev/null`. Only the fake's `rm.asks` branch and `test_a_removal_that_asks_is_a_finding` keep one alive. A prompt would surface as the step's timeout anyway.

### bulk-add-tests (#5896)

- **F25 (Present, gap).** `runProjectReposEnrollBulk` (`project_enroll_bulk.go`) refuses "nothing was enrolled: see the lines above" only when a line was skipped or unread. A pattern whose listed repositories are all outside the allow-list leaves no line, prints `bulkNotAdmittedDetail`'s note and exits 0 (D4446). The one test reaching the refusal asserts `err != nil` only. `TestReposAddBulkDoesNotRefuseAProjectWithNoAdmittedRepository` pins exit 0 for an excluded Bitbucket project, a different case.
- **F26 (Present, test gaps).** Untested: a typed prefix beating the allow-list (`enrolProvider` returns `typed` before `allowListProviders`); the bulk "no policy is published for project %s" refusal (`requirePolicyRules` may refuse first, and the test settles which); a nested name; a pattern plus a bare `owner/name`. `project_enroll_bulk_test.go` already carries `//fugaro:labels project`.

### flaky-live-shards (#5897)

- **F27 (Exists, unapplied).** Every recent scheduled `ci` fails `scripts-live` legs; dispatches pass. Only the schedule sets `trace=true`, and the shard then runs `go test` under `strace -f`. The fix is already staged: `docs/pending-workflows/ci-live-no-trace.yml.snippet` and its README section (since 2026-12-04, `cdbe73865b`), not copied in: `ci.yml`'s `if [ "$TRACE" = true ]` before `traced=(strace …` has no `ONLY != live` clause. The failures in run 50276998419 are injected faults going unseen (`expected exit N, got 0`), not timeouts.
- **F28 (Present).** Several dry drivers set windows of 0 to 6 seconds: `check343_test.sh` (`CHECK343_SETTLE_SECONDS=5`), `check341_test.sh` (`CHECK341_WAIT_MINUTES=1`, poll 0), `check-740-run-messages_test.sh` (2, 2, 6, 3 seconds), `check-760-runs-ls-speed_test.sh` (1 second, with a sleeping fake). The checks themselves are deadline-based (`SECONDS`). `scripts/live_checks_test.go`'s comment still says "CI's -timeout 20m"; CI uses 40m. The legs are `packScriptsLiveLegs = 6` (`internal/ciselect/pack.go`), which a run may edit.
- **F29 (Unexplained).** `TestUpdateConvergesTheReleaseBehind` (`update_pin_test.go`) has no sleep, timeout or `t.Parallel`; it swaps the package globals `sharedBucketOpener` and `openRecordBucket`. It did not fail in run 50276998419. Its cause is not found (U2).

### console-depth-test (#5898)

- **F30 (Present).** `console/test/unit/source-new-reads.test.ts`, "counts a line nested deeper than a recursive serializer can write", asserts as a precondition that `JSON.stringify` throws `RangeError` at depth 20 000. That depends on the stack size, not on `lineLength` (`console/src/source/new-reads.ts`, via the iterative `stringifyDeep`): on a worker thread or with `--stack-size=4000` it does not throw. The behavioural assertions (two lines, the last `end`) are what the test is for.

### older-edges (#5899)

- **F31 (Present, security path).** `runAccountsAdd` (`accounts_add.go`) takes the type only from `--type`. With none and no existing credential, `accountsAddSecretType` returns `""`: only `claude_accounts.<name>` is written, the value is still stored as a Claude OAuth token (`config.ClaudeAccountSecret`), and no pool of one is made (that needs `claude-oauth`). On a project with a routing table, the next config write's `deriveCraftCredentials` adds the credential but no pool, and `loneSubscriptionProblems` (`internal/routing/checks.go`) refuses a table whose lone account no call is served by (inferred, U4). Nothing reads `ModelRouting` here (D4448).
- **F32 (Rule: D4383; security path).** `agent.oauth_token` is not a rung waiting to be wired. It is retired (`config/scope.go`, `RetiredWhy: whyRetiredAccount`; refused on the default branch, dropped elsewhere by `dropRetiredKeys`). Two readers survive: `claudeAccountChoice` (`internal/cli/run.go`) still takes a name from `a.OAuthToken` via `config.AgentOf`, which reads raw bytes and so skips the drop, or from `co.Agent.OAuthToken` when the ref is unreadable; and `internal/runner/accountchoice.go` reads `r.cfg.Agent.OAuthToken`, always empty after `Resolve` (dead). Stale texts: `docs/project-claude-accounts.md` (§1 and the `claude_accounts` set-stage section, which contradict its own routing section), the `default_claude_account` row in `internal/settings/registry.go`, and the same text in `schemas/settings.schema.json`. `docs/accounts-add/spec.md` is a historical spec and stays.
- **F33 (Not found).** No merged job-model PR, comment, review or issue carries review notes labelled B2, B3, P1, A1, E4 or S2. The labels match task ids in `docs/fixes-after-0-42-2/` and `docs/fixes-after-0-42-2-followups/` (D4449).

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4440 | What `--ask`, `--json` and the no-person doors do with a policy loosening at a terminal (F3) | `--ask` asks y/N (its exemption); `--json` counts as no person and cuts; `fugaro apply` and the chain at a terminal publish as today, the owner's own command | **As recommended.** 2026-12-18. **Amended after review** (F3), confirmed by the owner 2026-12-18: only the `--json` the person typed cuts (`boolFlag`), so `settings set`, `accounts add` and `repos add` at a terminal publish as today; `--ask` asks where it is honoured now (a managed project) |
| D4441 | Which after-write outcomes exit non-zero (F2) | A warned (cut or refused) policy step only, with the "saved and is not live yet" line; a missing checkout keeps exit 0 and its own line | **Warned policy only.** 2026-12-18 |
| D4442 | `update`'s layer rewrite publishing with `executable=true` (F15) | Keep `true`, but prove first that the `profiles:` part is unchanged; if it differs, refuse as the layer stage does. No role check: a migration-only write, as #5857 allows | **Prove, keep true.** 2026-12-18 |
| D4443 | `removeRetiredProfileKeys` writing the policy with no admin check (F16) | Stays ungated as a migration-only write (#5857's precedent); a test pins that it removes retired keys and nothing else | **Stay ungated, pinned.** 2026-12-18. **Amended after review** (F16), confirmed by the owner 2026-12-18: it also removes the unused forge-default profiles; the test pins "retired keys plus the profiles `forgeDefaultsGone` names, nothing else" |
| D4444 | `accounts rm` and the account's review-signing keys (F18) | Remove the token and both keys in one verified bundle version; that account's verdicts stop verifying, and re-reviewing the head is the remedy (D892) | **Remove all three.** 2026-12-18 |
| D4445 | `SECURITY.md` only, or also the dead variable (F19, F20) | Both: rewrite the docs, and retire `FUGARO_SHARED_JOB_ACCOUNTS` from the code, `cover.go`, the tfvars field and the Terraform modules; it lands with the next `fugaro update`, and nothing reads it | **Docs and the variable.** 2026-12-18 |
| D4446 | A bulk add whose listed repositories are all outside the allow-list (F25) | Refuse, exit 1, naming `--allow-list-only`; the excluded-project case pinned at exit 0 stays | **Refuse.** 2026-12-18 |
| D4447 | The flaky nightly `scripts-live` legs (F27, F28) | Skip strace on the live legs (a workflow line, staged, the owner copies it) and widen the tiny dry-driver windows | **Untraced live legs and wider windows.** 2026-12-18. The workflow line was found already staged (F27) after the answer: no new staging, only the owner's copy-in |
| D4448 | Untyped `accounts add NAME` (F31) | Infer `claude-oauth` when the name has no credential, on every project: it writes the credential and the pool of one, as `--type claude-oauth` does | **Infer claude-oauth.** 2026-12-18 |
| D4449 | #5899's unfindable review notes (F33) | Drop the bullet; the owner refiles with the notes' text if they still matter | **Drop; the owner refiles.** 2026-12-18 |

## Resolutions (one defensible answer)

- #5891's T4 items (F8, F9): `o` and `projectSyncOptions.yes` go with their false comments; the dropped `ok` is asserted; a mutation-checked test pins `Pause()`. Every stale typed-confirmation comment goes (A4).
- #5891's length test (F7) stubs `selfCommand` to a full path, and `cutForRefusal` names the refusal's cause in one short clause, not the whole gate text.
- #5891's kept line (F5): a policy arm names what the step needs (an admin, or `fugaro update` at a terminal). The WorkspaceProject arm's typed-name clause goes in R3, on the allow-list chain.
- #5892 (F10): every shared gate refusal fits about 140 characters once filled with a typical project and repository; the allow-list shrinks with it.
- #5892 (F12): "was being confirmed" becomes "changed since it was read" (or the like) in all five messages, each under 140 characters.
- #5892 (F13): the refusal fits 140 characters with a full-path `selfCommand()`, and its test stubs one.
- #5892 (F14): §8 lists the project-layer doors (`config publish`, `config rollback`, `settings set|unset --layer project`, the update stage) and says in one sentence that `workflow add|rm` and `settings --layer repo` gate a repository's `fugaro.yaml` the same way.
- #5893's `creds rm` bullet (F17): fixes-after-0-43-0 B2.
- #5894's other readers (F20): Check 96's script and doc sentence, the runbook, `docs/multi-model.md` and `docs/git-providers.md` stop naming the variable (S4).
- #5894 (F21): the tests and helpers are renamed to what they test now (a caller whose claim does not map to the repository), with no behaviour change.
- #5895 (F22–F24): run 1 is polled to a terminal state before step 5 (unmeasured if it never ends); the dry driver gains the missing refusal variants; the dead guards, the `rm.asks` branch and its test go.
- #5897 (F29): one task tries to reproduce it under load (`-count` and `-race` at `-p=2`); it fixes the cause if found and otherwise records the attempt on #5897, which stays open.
- #5898 (F30): the `RangeError` precondition goes; the behavioural assertions stay.
- #5899 (F32): the rung is retired, not wired (D4383): `claudeAccountChoice`'s two `OAuthToken` arms and the runner's dead read go, and the three stale texts follow.

## Open tensions and items

- O1 (settled 2026-12-18): the owner confirmed D4440 and D4443 as amended after review.

## UNVERIFIED

- U1 (settled in review). Terraform 1.17.3 accepts a saved tfvars carrying `credentials_service.shared_job_accounts` against a type without it: the extra attribute is dropped. `update` needs no code for it; S2a pins it in `installation.tftest.hcl`.
- U2. The cause of `TestUpdateConvergesTheReleaseBehind`'s intermittency (F29). F2 settles it or records the attempt.
- U3. Whether removing `initRun.asking`'s `Pause()` leaves `TestTheLineStaysDownThroughAWholeQuestion` passing (F8). N4's mutation check settles it.
- U4. That an untyped add on a routing project ends in `loneSubscriptionProblems` (F31), inferred from code. E1's red test settles it.
- U5. That strace causes the nightly failures (F27). The staged snippet's README says so; the next scheduled run after the owner copies it in confirms it.
