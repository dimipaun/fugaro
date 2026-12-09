# Implementation plan: no tie between repositories and credentials

**Status: plan only; nothing is implemented; no task approved.** Each task needs the owner's explicit go before any run starts. Every task is a security path (`internal/credsvc`, `internal/projectpolicy`, publish and write guards, `SECURITY.md`): each gets an independent security review (`fugaro review --pr N`), and landing needs the owner's word.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where they differ. Decisions D3800 to D3809 are **unanswered**; the tasks follow the recommendation of each, and "If the owner answers otherwise" says what an answer changes.

It is phased (D3801): **release N** (T1 to T12, I1) adds the account's own record and moves every reader to it, keeping the old field as a mirror and the children written but silent; **release N+1** (R1, T13 to T15) drops the mirror and deletes the children, after one release has shipped and one identity lifetime has passed.

## Conventions every task follows

- Rules files: `CLAUDE.md` (runs-in-flight HARD RULE, "Independent components ignore what they do not know", "A field never changes meaning", "The concepts stay orthogonal"), `.claude/rules/credentials-service.md`. Pointers, not copies.
- **Always:** a failing test first; one commit per task; the pull request names its `T#` and `D#`; run the task's targeted tests; `go build ./... && gofmt -l . && go vet ./...`.
- **Ask first:** any change to which accounts a call may use beyond R1 of the reconciliation; a policy `Version` bump (D3802); a database-rules change (D3809).
- **Never:** a secret-shaped literal in a test; a live cloud action by an agent; an edit outside the task's Files; a message that pairs a repository with an account in publish or update output (D3803); `.github/workflows`.
- Messages are laconic (CLAUDE.md): one line, under about 140 characters.

## Global constraints and review focus

| Failure mode | Pinned by |
| --- | --- |
| an account never serves a repository outside its `allow_data_to`, in the cascade, a pool, a review call and the workspace | T2, T3, I1 |
| a repository removed from the project's `allow_repos` stops being served with no account edit | T2, I1 |
| a run whose repository no account may serve halts `no_candidate_credentials`, naming the repository and the fix, no account list | T2, I1 |
| a run in flight on the previous image keeps its account (it reads the mirror) | T1, T5, I1 |
| a workspace service a release behind keeps serving a member (children still written, silent) | T6, I1 |
| a node with an empty account list does not stall `update` | T1, I1 |
| publish and update print no per-repository line and no repository next to an account | T6, I1 |
| an unknown key in a child or a profile is ignored by every reader, never refused | T1, T2, I1 |

## Slice 1 (release N): the account's own record, every reader moved

### T1: account-record (tier medium)
- Acceptance: `Account` carries `allow_data_to`; `Account.Reach()` returns it, else the old `allow_repos`; `NewAccount(list)` sets both (the mirror, D3801); decode accepts either; the empty list and the removed subset rule take effect with the new field in N+1 (owner, 2026-12-09), so release N publishes the mirror alone, keeps the write-side refusals, and `DeriveOwnAccounts` leaves an emptied account out so it cannot stall `update`; `DeriveOwnAccounts` builds name to repositories from `claude_accounts.<n>.allow_data_to` and `project_secrets` only, with the two sentinels per D3804, never from a profile or `repos.<r>.claude_accounts`. The profile subset rule (`validProfileAccounts`) is removed in N+1 (D3805).
- Files: `internal/projectpolicy/accounts.go`, `internal/projectpolicy/accounts_test.go`, `internal/projectpolicy/accounts_own.go` (new), `internal/projectpolicy/accounts_own_test.go` (new).
- Interfaces: produces `Account.Reach`, `NewAccount`, `DeriveOwnAccounts`, the one reader and writer of the record.
- Tests: `TestAccountReachPrefersAllowDataTo`, `TestAccountDecodesOldFieldOnly`, `TestEmptyAccountDecodes`, `TestDeriveOwnAccountsIgnoresProfilesAndRepos`.
- Command: `go test ./internal/projectpolicy/ -run 'TestAccountReach|TestAccountDecodes|TestEmptyAccount|TestDeriveOwn' -count=1`.
- Red step: `TestDeriveOwnAccountsIgnoresProfilesAndRepos` fails while `DeriveAccounts` unions profile and repository lists.
- Depends on: none.
- Commit: `projectpolicy: the account's own allow_data_to is the published record`.
- Reviewer tier: opus, independent review mandatory (policy decode, wire shape).

### T1b: derive-callers (tier small)
- Acceptance: the accounts-add converge, `project profile` and the project-job deploy call `DeriveOwnAccounts`; the per-account job deploy creates what it creates today (D3805).
- Files: `internal/cli/accounts_add_converge.go`, `internal/cli/project_profile.go`, `internal/infra/projectjobs.go`, `internal/cli/project_profile_reach_test.go` (new). `projectjobs.go` is also touched by job-model J5d-b (O1).
- Tests: `TestProjectProfileDerivesOwnAccounts`; `go test ./internal/infra/ -run TestProjectJobs -count=1`.
- Red step: the profile test fails while a profile's `claude_accounts` still widens the list.
- Depends on: T1 (calls its function).
- Commit: `accounts: derive the published record from the account alone`.
- Reviewer tier: opus.

### T2: service-admits-by-account (tier medium)
- Acceptance: `admittedAccounts` admits an account iff `AdmitRepo(project.allow_repos, canonical)` and `AdmitRepo(account.Reach(), canonical)`; it reads no child; the review class's spelling handling is kept; the `no_candidate_credentials` message names the repository and `fugaro accounts allow` and lists no account (D3807).
- Files: `internal/credsvc/cascade.go`, `internal/credsvc/cascade_reach_test.go` (new).
- Tests: `TestCascadeAdmitsByAccountReach`, `TestCascadeIgnoresAChild`, `TestCascadeRefusesOutsideAllowRepos`, `TestCascadeNoCandidateNamesNoAccount`, and the existing `admittedAccounts` and pool tests.
- Command: `go test ./internal/credsvc/ -run TestCascade -count=1`.
- Red step: `TestCascadeIgnoresAChild` fails while a node with an account list and no child serves nobody.
- Depends on: T1 (kept: needs the field and the reader; see Decoupling).
- Commit: `credsvc: the account's own allow_data_to decides, per call`.
- Reviewer tier: opus, mandatory independent review (admission).

### T3: workspace-admits-by-account (tier small)
- Acceptance: the workspace scope admits a member's account by the member's own account record and `allow_repos`; it reads no child, and `canonicalOfSlug` is not needed (the call's repository is the identity's).
- Files: `internal/credsvc/workspace.go`, `internal/credsvc/scope_workspace.go`, `internal/credsvc/workspace_reach_test.go` (new).
- Tests: `TestWorkspaceAdmitsByAccountReach`; the existing `TestWorkspaceAdmitsEveryAccountInTheOwnersTableAsAPerRepositoryJob` is re-pinned.
- Command: `go test ./internal/credsvc/ -run TestWorkspace -count=1`.
- Red step: the new test fails while `admittedOn` reads the member's child.
- Depends on: T1.
- Commit: `credsvc: the workspace admits a member's account by its own record`.
- Reviewer tier: opus, mandatory.

### T4: launcher-guard-reads-reach (tier small)
- Acceptance: `checkProjectJobAccountCovers` reads `Account.Reach()`; the refusal says the repository is not on the account's `allow_data_to` and what fixes it.
- Files: `internal/cli/project_job.go`, `internal/cli/project_job_reach_test.go` (new).
- Tests: `TestProjectJobGuardReadsReach`, existing `TestCheckProjectJobAccount*`.
- Command: `go test ./internal/cli/ -run 'TestProjectJobGuard|TestCheckProjectJobAccount' -count=1`.
- Red step: fails on a node carrying only `allow_data_to`.
- Depends on: T1.
- Commit: `launch: the per-account job guard reads the account's own list`.
- Reviewer tier: opus.

### T5: runner-guard-reads-reach (tier small)
- Acceptance: `admitStageAccount`, `accountAdmitsRepo` and `checkProjectJobAccount` read `Reach()`, so a run bootstrapped on release N keeps working after the node moves to N+1.
- Files: `internal/runner/agentenv.go`, `internal/runner/poolchoice.go`, `internal/runner/projectjob.go`, `internal/runner/reach_test.go` (new).
- Tests: `TestRunnerAdmitsByReach`, `TestRunnerKeepsAccountOnMirrorOnlyNode`.
- Command: `go test ./internal/runner/ -run 'TestRunnerAdmitsByReach|TestRunnerKeepsAccount' -count=1 -timeout 20m`.
- Red step: fails on a node with the new field only.
- Depends on: T1.
- Commit: `runner: read the account's own reach`.
- Reviewer tier: opus.

### T6: publish-silent (tier medium)
- Acceptance: `project policy publish` and `update` print no `admits <slug>` line and no repository beside an account; each account prints one count line (D3803); the node carries the mirror alone until N+1 (the release behind refuses an unknown field), and no emptied account; the children are still written and tightened, silently, for a workspace service a release behind (D3801); `project repos rm` keeps narrowing a child quietly.
- Files: `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go`, `internal/cli/update_route.go`, `internal/cli/project_repos_rm.go`, `internal/cli/project_publish_quiet_test.go` (new).
- Tests: `TestPublishPrintsNoRepositoryAccountPair`, `TestPublishWritesMirrorAndChildren`, existing `TestTightenAdmissions*` re-pinned.
- Command: `go test ./internal/cli/ -run 'TestPublishPrints|TestPublishWrites|TestTightenAdmissions|TestWidenAdmissions' -count=1`.
- Red step: the first test fails today on the per-repository `admits` lines.
- Depends on: T1 (kept: writes through its constructor, calls its derivation).
- Commit: `publish: no per-repository line; the account's own record carries its list`.
- Reviewer tier: opus.

### T7: accounts-commands-no-profile-coverage (tier small)
- Acceptance: `accounts add`, `allow`, `deny`, `switch`, `managed`, `rm` no longer check or say anything about a profile's `allow_repos` covering an account; `accounts allow/deny` still edit only the account's own `allow_data_to`; `--pool` is unchanged.
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_allow.go`, `internal/cli/accounts_switch.go`, `internal/cli/accounts_managed.go`, `internal/cli/accounts_rm.go` (their tests move with them).
- Tests: existing `TestAccountsAdd*`, `TestAccountsAllow*`, `TestAccountsSwitch*` re-pinned; new `TestAccountsAllowIgnoresProfileLists`.
- Command: `go test ./internal/cli/ -run 'TestAccountsAdd|TestAccountsAllow|TestAccountsSwitch|TestAccountsRm|TestAccountsManaged' -count=1`.
- Red step: the new test fails while `accounts allow` refuses on a profile's list.
- Depends on: none.
- Commit: `accounts: a profile's list is no longer a condition of an account's`.
- Reviewer tier: opus (write guards).

### T8: doctor-reach (tier small)
- Acceptance: `doctorProfileAccountChecks` (check `profile-account-covered`) is gone; one check `account-reach` warns, as a count, when an enrolled repository is covered by no account, naming no account.
- Files: `internal/cli/doctor.go`, `internal/cli/doctor_reach_test.go` (new).
- Tests: `TestDoctorAccountReach`. Command: `go test ./internal/cli/ -run 'TestDoctorAccountReach|TestDoctor.*Account' -count=1`.
- Red step: fails while the old check is the only account check.
- Depends on: none.
- Commit: `doctor: one reach check replaces the profile-account coverage check`.
- Reviewer tier: standard.

### T9: repo-claude-accounts-retired (tier medium)
- Acceptance: `repos.<r>.claude_accounts` and `PolicyRepoAccounts` are gone; a local file that carries the key still loads (the key is ignored); `fugaro update` rewrites the file without it, in place, in the same release, with one count line at most; `repoEntryFrom` stops carrying it (D3806).
- Files: `internal/localcfg/localcfg.go`, `internal/cli/init.go`, `internal/cli/update_drop_repo_accounts.go` (new), `internal/cli/update_drop_repo_accounts_test.go` (new), `internal/cli/update.go`.
- Tests: `TestUpdateDropsRepoClaudeAccounts`, `TestLocalConfigIgnoresRepoClaudeAccounts`.
- Command: `go test ./internal/cli/ ./internal/localcfg/ -run 'TestUpdateDropsRepoClaudeAccounts|TestLocalConfigIgnoresRepo' -count=1`.
- Red step: fails while the key is kept on update.
- Depends on: T1b, T6 (kept: both stop calling `PolicyRepoAccounts`, which this task deletes).
- Commit: `update: the repository's own account list is dropped from the local config`.
- Reviewer tier: opus (migration).

### T10: console-reads-reach (tier small)
- Acceptance: the console screens read the account's `allow_data_to` (falling back to `allow_repos`) and show no repository-to-account pairing; if U2 finds nothing to change, the task is the test that pins it.
- Files: `console/src/renderer/manage/kinds/repos.ts`, `console/src/renderer/manage/kinds/read.ts`, `console/src/renderer/screens/accountkeys.ts`, `console/test/unit/accountkeys-reach.test.ts` (new). Rules: `.claude/rules/console.md`.
- Command: `cd console && npm run typecheck && npm run test:unit -- --maxWorkers=2 accountkeys-reach`.
- Red step: the test fails on a node with the new field only.
- Depends on: T1.
- Commit: `console: read the account's own reach`.
- Reviewer tier: standard.

### T11: docs-phase-1 (tier small)
- Acceptance: the pages describe the account's own list, the call-time rule (R1) and the one count line; no sentence pairs a repository with an account in publish output; pinned sentences change with their tests.
- Files: `docs/project-claude-accounts.md`, `SECURITY.md`, `website/content/security.md`, `website/content/cli-reference.md`, `docs/project-layer.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1` and `cd website && npm run check`.
- Red step: a pinned sentence in a `docs_*_test.go` is changed first and fails.
- Depends on: T1, T2, T6, T7, T9 (documents each).
- Commit: `docs: the account's own allow_data_to is the whole of its reach`.
- Reviewer tier: opus (`SECURITY.md`).

### T12: schemas, plugin skills and the live checklist (tier small)
- Acceptance: `schemas/settings.schema.json` drops `repos.<r>.claude_accounts` and names the account's `allow_data_to`; the setup skill stops teaching profile or repository account lists; the checklist's account entries follow and Checks 1020 and 1021 are added.
- Files: `schemas/settings.schema.json`, `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/decisions.md`, `docs/gcp-live-checklist.md`.
- Command: `go test ./plugin/... ./internal/cli/ -run 'Docs|Skill|Schema' -count=1`.
- Red step: the plugin lint's pinned command and flag lines fail until the skill matches the CLI.
- Depends on: T9 (kept: the schema drops the key T9 retires).
- Commit: `schemas, plugin: no account list on a repository or a profile`.
- Reviewer tier: opus (plugin skills).

### I1: no-tie-end-to-end (tier medium)
- Acceptance: an installation at the previous release (children, `allow_repos` only, a repository-level `claude_accounts`, a run in flight) converges with one `fugaro update`; the run keeps its account; a call for a repository outside every account's list halts `no_candidate_credentials`; a publish prints no pair; nothing is asked.
- Files: `internal/cli/update_no_tie_test.go` (new), `internal/credsvc/no_tie_test.go` (new), `internal/cli/project_publish_no_tie_test.go` (new).
- Command: `go test ./internal/cli/ ./internal/credsvc/ -run 'TestNoTie|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: the first test fails until every code task has merged.
- Depends on: T1, T1b, T2 to T10 (joins every code task).
- Commit: `test: an installation at the previous release converges with no tie`.
- Reviewer tier: opus.

## Slice 2 (release N+1): the mirror and the children go

Starts only after release N has shipped and one identity lifetime has passed (R5); a person says when.

### R1: drop the mirror (tier small)
- Acceptance: `allow_repos` leaves `Account` and its fallback leaves `Reach()`; policy `Version` 13 with its `VersionSince` row (D3802); the image gate refuses a version-13 node to an older job image.
- Files: `internal/projectpolicy/accounts.go`, `internal/projectpolicy/accounts_test.go`, `internal/projectpolicy/version.go`, `internal/projectpolicy/version_test.go`.
- Tests: `TestVersionSinceCoversEveryVersion`, `TestAccountHasNoAllowRepos`. Command: `go test ./internal/projectpolicy/ -run 'TestVersionSince|TestAccount' -count=1`.
- Red step: the version test fails until the row exists.
- Depends on: I1 (kept: phase 2 follows the release; also the later writer of T1's `accounts.go`).
- Commit: `projectpolicy: the account's allow_repos mirror is gone; version 13`.
- Reviewer tier: opus.

### T13: cli-deletes-children (tier medium)
- Acceptance: `update` deletes every `config/policy/repos/$slug` child once, in place, and publish writes none; `project repos rm` has nothing to tighten; the step is idempotent and safe with runs in flight (`docs/design/update-in-flight.md`).
- Files: `internal/cli/project_cmd.go`, `internal/cli/update_route.go`, `internal/cli/project_repos_rm.go`, `internal/cli/update_drop_repo_children.go` (new), `internal/cli/update_drop_repo_children_test.go` (new).
- Command: `go test ./internal/cli/ -run 'TestUpdateDropsRepoChildren|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: fails while the children remain.
- Depends on: R1 (kept).
- Commit: `update: the per-repository admission records are deleted`.
- Reviewer tier: opus (deletes data).

### T14: service-drops-the-child-type (tier medium)
- Acceptance: `RepoPolicy`, `RepoCredentials`, `DecodeRepo`, `RTDBPolicy.Admissions`, the `Admissions` method of the policy reader interface and its remaining uses are gone; a stray child in a database is never read.
- Files: `internal/projectpolicy/policy.go`, `internal/credsvc/server.go`, `internal/credsvc/scope_workspace.go`, `internal/credsvc/workspace.go`, `internal/projectpolicy/policy_repo_gone_test.go` (new). The rules grant stays (D3809).
- Command: `go build ./... && go test ./internal/projectpolicy/ ./internal/credsvc/ -run 'TestPolicyRepoGone|TestCascade|TestWorkspace' -count=1`.
- Red step: the new test fails while the type exists.
- Depends on: R1, T13 (kept: the type goes after its last CLI caller).
- Commit: `credsvc, projectpolicy: the per-repository admission type is gone`.
- Reviewer tier: opus, mandatory.

### T15: docs-phase-2 (tier small)
- Acceptance: the pages and the checklist describe the end state; no sentence mentions a mirror or a child.
- Files: `docs/project-claude-accounts.md`, `SECURITY.md`, `website/content/security.md`, `docs/gcp-live-checklist.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: a pinned sentence is changed first.
- Depends on: T14, T11 (same pages, a later write).
- Commit: `docs: the mirror and the child are gone`.
- Reviewer tier: opus.

## Parallel execution

- **Level 0:** T1, T7, T8. **Level 1:** T1b, T2, T3, T4, T5, T6, T10 (seven at once). **Level 2:** T9. **Level 3:** T11, T12, I1. **Levels 4 to 7 (release N+1):** R1, T13, T14, T15.
- **Critical path (8):** T1, T1b, T9, I1, R1, T13, T14, T15. Sequential because T1 owns the field every reader uses, T9 deletes what T1b and T6 stop calling, and phase 2 waits on a release.
- **Shared files.** No level holds two writers; a later-level writer of an earlier file is a later change:

| File | Writers, in order |
| --- | --- |
| `internal/projectpolicy/accounts.go` | T1 (L0), R1 (L4) |
| `internal/cli/project_cmd.go`, `update_route.go`, `project_repos_rm.go` | T6 (L1), T13 (L5) |
| `internal/credsvc/scope_workspace.go`, `workspace.go` | T3 (L1), T14 (L6) |
| `docs/project-claude-accounts.md`, `SECURITY.md`, `website/content/security.md` | T11 (L3), T15 (L7) |
| `docs/gcp-live-checklist.md` | T12 (L3), T15 (L7) |
| `internal/infra/projectjobs.go` | T1b (L1); also job-model J5d-b (O1) |

## Decoupling

`planning.decoupling` is on for this repository. The candidate edges were T2, T3, T4, T5 and T10 off T1: they need the field and the reader, not the derivation. A contract task for them would be as large as T1 (one small change to one file and its test), and a contract's consumers include T1b and T6, which need a record that exists to compile, so the graph refused the contract form (every consumer of a contract needs a recorded edge to move). The plan **breaks no edge** and keeps T1 first, with T1 doing the contract's work. No pass integration task, no stub, no contract change. `I1` is the end-to-end test, not an integration task of the pass.

## The estimate the graph read printed

The installed `fugaro plan graph` prints the structure and no estimate line: 8 levels, critical path T1, T1b, T9, I1, R1, T13, T14, T15, bottleneck T1. Tiers: 11 small, 7 medium (T1, T2, T6, T9, I1, T13, T14). An estimate a newer build prints is informational and reserves no budget.

## If the owner answers otherwise

| Decision | Effect on the plan |
| --- | --- |
| D3800 keep `allow_repos` | T1 loses the new field; R1, the mirror and T6's mirror write go; phase 2 is T13, T14, T15 only |
| D3801 (b) one release | R1 folds into T1, T13 and T14 into the first release; T5 and T6's mirror go; I1 must prove what a run in flight loses, and the owner accepts it |
| D3802 never | R1 loses `version.go` and its test |
| D3803 (b) or (c) | T6's count line becomes the full list or nothing |
| D3804 keep deriving from profiles | T1 keeps `nonAccountSlugs`; T11 says so |
| D3805 remove the profile key now | T1b grows by the key's removal in validation, `update` and Terraform; it collides with job-model J5d-b |
| D3807 (b) | T1 keeps the empty-list refusal |
| D3809 remove the grant | a rules republish is added to T13 |

## Checks the plan takes

- **Check 1020 (owner-run, after release N).** On project `fugaro`: `fugaro update`; `fugaro project policy publish` prints no `admits` line; a pool run for each repository is served; a run for a repository removed from every account's list halts `no_candidate_credentials` with the fix line. The owner types the commands; no agent runs it.
- **Check 1021 (owner-run, after release N+1).** `fugaro update` from release N converges with the children gone; a run launched before the update finishes on its account.

## After-deploy steps

None beyond `fugaro update`: release N's `### For operators` is "run `fugaro update`", which asks nothing and says in one line that runs in flight are untouched. The cutter writes it at release time (docs/releases/README.md).

## Considered and declined

- A contract task for the record (the graph read: no gain).
- A dependency on credentials-identity-repo T8 to T11 (R3: not needed).
- Removing the profile `claude_accounts` key here (D3805: job-model J5d-b owns it).
- Removing the child's database-rules grant (D3809).
