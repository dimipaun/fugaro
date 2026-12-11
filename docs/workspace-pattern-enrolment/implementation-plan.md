# Implementation plan: a workspace pattern is a whole enrolment

**Status: plan only; nothing is implemented; no task approved.** Each task needs the owner's explicit go before any run starts.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where they differ. Answers that shaped it: D3930 (unmapped workflow → `base`'s job), D3931 (update drops `base` keys, *not the recommendation*, amended after review), D3932 (served keys removed), D3934 (a pattern takes its provider from a literal `allow_repos` pattern, amended after review), D3935 (policy version 14, *not the recommendation*), D3937 (D3808 amended: `allow_data_to` takes patterns).

One release. Its `### For operators` is "run `fugaro update`". The update strips the retired keys, drops the `base` mappings and raises the node to version 14. A teammate on an older CLI is refused until `brew upgrade` (D3931, D3935).

## Conventions every task follows

- Rules: `CLAUDE.md` (the update HARD RULE and runs in flight, "Independent components ignore what they do not know", "A field never changes meaning", "The concepts stay orthogonal", laconic messages), `.claude/rules/credentials-service.md` for T4 to T9 and I1, `.claude/rules/tests.md` (labels). Pointers, not copies.
- **Always:** a failing test first; one commit per task; the pull request names its `T#` and `D#`; the task's targeted tests and `go build ./... && gofmt -l . && go vet ./...`.
- **Ask first:** any reach wider than the project's `allow_repos`; a second policy version bump; a new local-config key.
- **Never:** a secret-shaped literal; a live cloud action by an agent; an edit outside the task's Files; `.github/workflows`; a prompt (no-prompt-policy).

## Global constraints and review focus

| Failure mode | Pinned by |
| --- | --- |
| A workflow with its own image or a non-default entry never runs on the `base` job | T1 |
| Dropping a mapping removes no job and no execution (only `base` keys go) | T2 |
| A version-13 node is carried to 14 by `update` with runs in flight | T5a |
| A bare `*`, a wildcard owner or a wildcard provider never enters an account's reach, locally or in the node | T4, T5b, T6 |
| An account never serves a repository outside `allow_repos` ∩ its own `allow_data_to` | T4, T6, I1 |
| A pattern whose owner nothing qualifies is a warning, never a refusal that stalls `update` | T6, T9 |
| A pattern entry never becomes a per-repository child | T8 |
| An older config file with the retired keys loads, and loses them on its next write | T3b |
| A pattern-only repository launches, gets an account and a provider key, with no `repos:` entry | I1 |

## Slice 1: the launch falls back to the default job (item 1)

### T1: launch-default-fallback (tier small)
- Acceptance: in `launchProjectJobFor`, a workflow with no `workflow_images` key runs on `gcp.ProfileJobName(profile, config.DefaultCatalogEntry)`. That holds when the workflow states no `dockerfile:` or `image:` block and `catalog.JobImage` answers the entry whose image the `base` job runs under `infra.profileJobImages`' rule, compared by image reference (R1). Any other image is refused, naming the mapping. Anything else is refused in one line: for a repository the allow-list admits only by a pattern, the line names the repository to add to `allow_repos` and `fugaro update`; for a named repository, `fugaro update`.
- Files: `internal/cli/project_job.go`, `internal/cli/project_job_default_test.go` (new).
- Tests: `TestUnmappedPlainWorkflowRunsOnBaseJob`, `TestUnmappedOwnImageWorkflowIsRefused`, `TestUnmappedNonDefaultEntryIsRefused`, `TestUnmappedMarkedDefaultBesideBaseImageIsRefused`, `TestUnmappedPinnedBaseSourceEntryBesideOtherDefaultIsRefused`, `TestRefusalNamesAllowReposOnlyForPatternRepo`, and the existing `TestLaunchProjectJob*`.
- Command: `go test ./internal/cli/ -run 'TestUnmapped|TestLaunchProjectJob' -count=1`.
- Red step: `TestUnmappedPlainWorkflowRunsOnBaseJob` fails on today's `noProfileJobRefusal`.
- Depends on: none (no-repo-credential-tie T4 shares the file, O2).
- Commit: `launch: an unmapped workflow runs on the default entry's job (D3930)`.
- Reviewer tier: opus, independent review (the launch picks the job a run executes in).

### T2: update-drops-base-mappings (tier small)
- Acceptance: `jobModelPlans` records no mapping whose entry is `base`. `update` deletes every `workflow_images` key whose value is `base` from the local config where R1 would place that workflow on `base`'s job, and neither publish door merges a deleted key back from the published node (`workflowImagesForPublish`, and `project policy publish` in `project_cmd.go`, F17). A key naming another entry, the marked default included, stays (D3931 as amended). `jobModelSwitch` prints nothing misleading for an empty map.
- Files: `internal/cli/update_job_model_migrate.go`, `internal/cli/update_job_model.go`, `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go`, `internal/cli/update_base_mapping_test.go` (new).
- Tests: `TestUpdateMapsNoBaseEntry`, `TestUpdateDeletesBaseMappings`, `TestUpdateKeepsMarkedDefaultMapping`, `TestUpdateKeepsBaseKeyBesideOtherDefault`, `TestBothPublishDoorsDropDeletedMapping`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateMapsNoBase|TestUpdateDeletesBase|TestUpdateKeepsMarkedDefault|TestUpdateKeepsBaseKey|TestBothPublishDoors|TestUpdateLeavesARunInFlightRunning|TestUpdateSwitches|TestUpdateKeepsTheMapping|TestMigration' -count=1`.
- Red step: `TestUpdateDeletesBaseMappings` fails while the key stays.
- Depends on: T1 (kept: behaviour; without T1 a dropped key is a refused launch).
- Commit: `update: an absent workflow_images key means the base entry (D3931)`.
- Reviewer tier: standard.

## Slice 2: the served keys go (item 2, D3932)

### T3a: served-facts-unwritten (tier small)
- Acceptance: `recordCredentialsServiceReady` writes neither fact, and `init.go` carries neither. `internal/infra/spec.go` drops `providerKeysServed`, `stageAccountServed` and the env they planned into a per-repository workflow spec that no job deploys (F3). A profile launch's env is unchanged (`credentialsServiceLaunchEnv`).
- Files: `internal/cli/init_credentials.go`, `internal/cli/init.go`, `internal/infra/spec.go`, `internal/cli/served_facts_gone_test.go` (new).
- Tests: `TestUpdateWritesNoServedFacts`, `TestProfileLaunchStillCarriesServedEnv`, `TestTheRecordFollowsTheRoutingTableChain`, `TestRepoSpec*`.
- Command: `go test ./internal/cli/ -run 'TestUpdateWritesNoServedFacts|TestProfileLaunchStillCarriesServedEnv|TestTheRecordFollowsTheRoutingTableChain' -count=1 && go test ./internal/infra/ -run TestRepoSpec -count=1`.
- Red step: `TestUpdateWritesNoServedFacts` fails while the record writes `provider_keys_served`.
- Depends on: none.
- Commit: `update: no per-repository served fact is recorded (D3932)`.
- Reviewer tier: opus, independent review (credentials env).

### T3b: served-keys-retired (tier small)
- Acceptance: `localcfg.Repo` loses both fields. A file carrying them loads and loses them on its next write (the `foldRetiredRepoSwitch` pattern), and `shared.go` merges neither. The settings registry and `schemas/settings.schema.json` drop both rows.
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/retired_repo_switch.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/localcfg/retired_served_test.go` (new).
- Tests: `TestRetiredServedKeysLoadAndDrop`, the `internal/settings` package.
- Command: `go test ./internal/localcfg/ -run 'TestRetired' -count=1 && go test ./internal/settings/ -count=1`.
- Red step: `TestRetiredServedKeysLoadAndDrop` fails while the keys round-trip.
- Depends on: T3a (kept: the fields have readers until T3a).
- Commit: `localcfg: provider_keys_served and stage_account_served are retired (D3932)`.
- Reviewer tier: standard.

## Slice 3: an account reaches a workspace (item 3, D3934, D3935, D3937)

### T4: allow-data-to-patterns-local (tier small)
- Acceptance: `ValidateClaudeAccounts` holds `allow_data_to` to `invalidAllowDataToEntry` (literal owner, `*` inside a segment, no bare `*`), and `ClaudeAccount.AllowsData` and `routing.Account.allowsData` match with `matchRepoPattern` (R4). `fugaro accounts allow <a> 'ws/*'` is accepted.
- Files: `internal/config/claude_accounts.go`, `internal/config/claude_accounts_pattern_test.go` (new), `internal/routing/migrate.go`, `internal/routing/allows_pattern_test.go` (new).
- Tests: `TestAccountAllowDataToTakesWorkspacePattern`, `TestAccountAllowDataToRefusesWildcardOwner`, `TestAccountAllowsDataMatchesPattern`, `TestValidateClaudeAccounts*`, `TestRoutingPoolMemberReachesPattern`.
- Command: `go test ./internal/config/ -run 'TestAccountAllow|TestValidateClaudeAccounts' -count=1 && go test ./internal/routing/ -run TestRoutingPoolMemberReachesPattern -count=1`.
- Red step: `TestAccountAllowDataToTakesWorkspacePattern` fails on "must be a repository as owner/name".
- Depends on: none. Inert alone: `canonicalReach` then publishes the concrete entries a pattern matches, never the pattern.
- Commit: `config: claude_accounts allow_data_to takes a workspace pattern (D3937)`.
- Reviewer tier: opus, independent review (credential reach).

### T5a: policy-version-14 (tier medium)
- Acceptance: `Version` is 14. `migrateV13ToV14` is a shape-free step with its `shapeFreeSteps` row and its `VersionSince` row. `update` carries a version-13 node to 14 with runs in flight, with the service moved before the node is raised (R6), and the docs that pin the version say 14. The version-13 bump (`f514e97471`) is the model.
- Files: `internal/projectpolicy/version.go`, `internal/projectpolicy/version_since_test.go`, `internal/projectpolicy/migrate.go`, `internal/projectpolicy/migrate_test.go`, `internal/cli/update_converge_test.go`, and every test and doc that pins the version, which is the stated exception to the five-file rule: today `internal/projectpolicy/` `pause_test.go`, `orchestrator_test.go`, `credentials_test.go`, `mobile_test.go`, `crafts_test.go`, `migrate_off_test.go`, `version_test.go`, `writer_conformance_test.go`; `internal/credsvc/retired_members_test.go`; `internal/cli/update_release13_test.go`, `run_verify_scope_test.go`; and the docs `go test ./internal/cli/ -run Docs` names.
- Tests: `TestVersionSinceCoversEveryVersion`, `TestMigrate*`, `TestUpdateConverges*`, `TestUpdateLeavesARunInFlightRunning`, the Docs tests.
- Command: `go test ./internal/projectpolicy/ -run 'TestVersionSince|TestMigrate' -count=1 && go test ./internal/cli/ -run 'TestUpdateConverges|TestUpdateLeavesARunInFlightRunning|Docs' -count=1`.
- Red step: `TestVersionSinceCoversEveryVersion` fails until the row exists.
- Depends on: none here (no-repo-credential-tie R1, O2 and O3).
- Commit: `projectpolicy: version 14 (D3935)`.
- Reviewer tier: opus, independent review (every reader of the node).

### T5b: account-reach-pattern-decode (tier small)
- Acceptance: at version 14, `validAccounts` accepts a reach entry that is a pattern with a literal provider and owner (`bitbucket/ws/*`). It refuses one below 14, and it refuses a bare `*`, a wildcard provider or a wildcard owner at every version.
- Files: `internal/projectpolicy/accounts.go`, `internal/projectpolicy/accounts_test.go`, `internal/projectpolicy/policy.go` (`validAccounts` takes the node's version from its caller).
- Tests: `TestAccountPatternAtVersion14`, `TestAccountPatternRefusedBelow14`, `TestAccountWildcardOwnerRefused`.
- Command: `go test ./internal/projectpolicy/ -run 'TestAccountPattern|TestAccountWildcard|TestAccount' -count=1`.
- Red step: `TestAccountPatternAtVersion14` fails on "carries a wildcard".
- Depends on: T5a (kept: behaviour; the rule is keyed on version 14).
- Commit: `projectpolicy: an account's reach may be a pattern at version 14 (D3935)`.
- Reviewer tier: opus, independent review (policy decode).

### T6: reach-derives-patterns (tier medium)
- Acceptance: a new `DeriveOwnAccountsAdmitting(accounts, projectSecrets, repos, allowRepos)`. It publishes an account's pattern entry `ws/*` once per provider whose literal `allow_repos` pattern names owner `ws`, compared case-folded (R3, D3934 as amended). An owner nothing qualifies, or one qualified by two providers (O4), is left out and returned in a warning list, never an error. A concrete entry that only a pattern matches takes the same qualification. The default account and a listed Anthropic key take patterns only from their own `project_secrets.<s>.allow_data_to`; the provider key and an unlisted Anthropic key, which reach every enrolled repository, take the qualifying literal-owner `allow_repos` patterns (R3, F4, F20). A bare `*` or wildcard owner in `allow_repos` qualifies nothing (F19). `DeriveOwnAccounts` delegates with no `allowRepos`, so its callers build and behave as before.
- Files: `internal/projectpolicy/accounts_own.go`, `internal/projectpolicy/accounts_own_test.go`.
- Tests: `TestReachQualifiesPatternFromLiteralAllowRepos`, `TestReachIgnoresWildcardAllowRepos`, `TestReachWarnsOnUnqualifiedOwner`, `TestReachLeavesOutOwnerOnTwoProviders` (O4), `TestPatternMatchedEntryTakesTheQualification`, `TestListedKeyReachNeverExceedsItsOwnAllowDataTo`, `TestProviderKeyReachTakesAllowReposPatterns`, `TestUnlistedAnthropicKeyReachTakesAllowReposPatterns`, `TestDeriveOwn*`.
- Command: `go test ./internal/projectpolicy/ -run 'TestReach|TestPatternMatchedEntry|TestListedKeyReach|TestProviderKeyReach|TestUnlistedAnthropicKeyReach|TestDeriveOwn' -count=1`.
- Red step: `TestReachQualifiesPatternFromLiteralAllowRepos` fails while a pattern reaches only entries.
- Depends on: none (its tests call the function directly).
- Commit: `projectpolicy: an account's reach derives workspace patterns (D3934, R3)`.
- Reviewer tier: opus, independent review (credential reach).

### T8: publish-passes-allow-repos (tier small)
- Acceptance: the four publish-side callers (`accounts_add_converge.go`, `init_policy_migrate.go`, `init_policy_publish.go`, `project_cmd.go`) call `DeriveOwnAccountsAdmitting` with the project's `allow_repos` and print T6's warnings in one line each. `repoAdmissions` skips a pattern entry rather than refusing it (F16).
- Files: `internal/cli/accounts_add_converge.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go`, `internal/cli/publish_pattern_reach_test.go` (new).
- Tests: `TestPublishCarriesPatternReach`, `TestRepoAdmissionsSkipsPattern`, `TestPublishWarnsOnUnqualifiedOwner`.
- Command: `go test ./internal/cli/ -run 'TestPublishCarriesPatternReach|TestRepoAdmissionsSkipsPattern|TestPublishWarnsOnUnqualifiedOwner|TestRepoAdmissions' -count=1`.
- Red step: `TestPublishCarriesPatternReach` fails while the callers pass no `allow_repos`.
- Depends on: T6 (its function), T2 (two files: `init_policy_publish.go`, `project_cmd.go`).
- Commit: `publish: an account's reach carries workspace patterns`.
- Reviewer tier: opus, independent review.

### T9: gate-accounts-pattern (tier small)
- Acceptance: `localcfg.GateAccounts` keeps calling `DeriveOwnAccounts` with no `allow_repos` (R7). An account whose `allow_data_to` holds `ws/*` stalls neither `update`'s deploy gate nor `project profile`'s write guard. Its gate reach is the concrete entries the pattern matches, and no pattern.
- Files: `internal/localcfg/gate_pattern_test.go` (new), `internal/infra/projectjobs_pattern_test.go` (new).
- Tests: `TestGateAccountsLeavesPatternOut`, `TestGateDoesNotStallOnPatternAccount`, `TestProjectJobsAcceptsPatternAccount`.
- Command: `go test ./internal/localcfg/ -run 'TestGate' -count=1 && go test ./internal/infra/ -run TestProjectJobsAcceptsPatternAccount -count=1`.
- Red step: none expected after T4; the test pins the behaviour against a later change. Run it first on `main`, where `ws/*` is refused by the local validation.
- Depends on: T4 (behaviour: the pattern grammar and matcher).
- Commit: `localcfg: the deploy gate leaves an account's workspace pattern out`.
- Reviewer tier: opus, independent review.

## Slice 4: end to end

### I1: pattern-only-repository-end-to-end (tier medium)
- Acceptance: a project with `allow_repos: [bitbucket/ws/*]`, an account with `allow_data_to: [ws/*]`, and no `repos:` entry for `ws/new`. It publishes a version-14 node that every reader at this release decodes. The credentials service admits `ws/new` for that account and the provider key, and the launch of `ws/new`'s plain workflow targets `base`'s job. A reader of `lc.Repos` that fails for a repository with no entry (U2) is named in the pull request and filed as a task; I1 does not fix it.
- Files: `internal/cli/workspace_pattern_e2e_test.go` (new), `internal/credsvc/workspace_pattern_test.go` (new).
- Tests: `TestPatternOnlyRepoPublishesAndLaunches`, `TestServiceAdmitsPatternOnlyRepo`.
- Command: `go test ./internal/cli/ -run TestPatternOnlyRepo -count=1 && go test ./internal/credsvc/ -run TestServiceAdmitsPatternOnlyRepo -count=1`.
- Red step: none left once its dependencies merge; it is the end-to-end proof, run first on `main` to see it fail.
- Depends on: T1, T4, T5b, T8, T9 (behaviour: the pieces it joins). I1's own pull request cannot show red, so its red is its run on `main` (round 2, accepted).
- Commit: `workspace patterns: a pattern-only repository launches with an account`.
- Reviewer tier: opus, independent review.

### T7: docs-and-skill (tier small)
- Acceptance: the docs on enrolment, `workflow_images` and account reach say three things: a pattern is a whole enrolment for the default image, a non-default entry needs the repository named, and `allow_data_to` takes `ws/*`. The release notes' `### For operators` is "run `fugaro update`", plus that teammates `brew upgrade` (D3931, D3935). Pinned sentences change with their tests.
- Files: `docs/project-claude-accounts.md`, `docs/project-layer.md`, `plugin/skills/setup/SKILL.md`, the release's notes under `docs/releases/`.
- Tests: the Docs tests and `plugin/`'s.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`.
- Red step: none (docs); a pinned sentence that changes fails first.
- Depends on: I1 (kept: the docs describe merged behaviour).
- Commit: `docs: a workspace pattern is a whole enrolment`.
- Reviewer tier: opus (plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T3a, T4, T5a, T6 |
| 2 | T2, T3b, T5b, T9 |
| 3 | T8 |
| 4 | I1 |
| 5 | T7 |

Critical path: T1 → T2 → T8 → I1 → T7 (five levels).

**Edges kept:**
- T2 needs T1's behaviour.
- T3b needs T3a, because the fields have readers until then.
- T5b needs T5a's version.
- T8 needs T2 for two shared files.
- T9 needs T4's matcher.
- I1 needs the behaviour it joins.
- T7 documents merged behaviour.

**Edges broken:** none. Decoupling is on for this repository (`planning.decoupling: true`, rigor `pro`). One edge carries only an interface: T8 → T6 needs only the new function's signature. Breaking it gains nothing, because T8 also waits on T2 for files and stays at level 3. T6 adds a function rather than changing `DeriveOwnAccounts`, so no level breaks the build.

**External order (no-repo-credential-tie, O2, owner 2026-12-10):** parallel, no graph edges. Whichever task merges second rebases; its R1 takes version 15 later (O3).

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/project_job.go` | T1 (1) |
| `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go` | T2 (2), T8 (3) |
| `internal/cli/init.go`, `init_credentials.go`, `internal/infra/spec.go` | T3a (1) |
| `internal/localcfg/localcfg.go` | T3b (2) |
| `internal/projectpolicy/version.go`, `migrate.go` | T5a (1) |
| `internal/projectpolicy/accounts.go`, `policy.go` | T5b (2) |
| `internal/projectpolicy/accounts_own.go` | T6 (1) |
| `internal/config/claude_accounts.go`, `internal/routing/migrate.go` | T4 (1) |

No level holds two writers of one file.

## Checks the plan takes

- **Check 1110** (owner-run, after the release and `fugaro update` on project belong):
  1. In the pattern-admitted Bitbucket workspace, create a repository holding only a `fugaro.yaml` with one plain workflow.
  2. Make no config change.
  3. In its checkout, write a brief file whose first line is `# Task: Check 1110`, then run `fugaro run --task-file <brief>`.
  
  The account must be named by no profile's `claude_accounts` (F22, U4). It passes when the run starts on `base`'s profile job, its model calls are served by the account whose `allow_data_to` is `<ws>/*`, and it ends with a pull request.

- **Check 1111** (owner-run, after the release and `fugaro update`, on a project whose `allow_repos` admits `github/<org>/*` and whose GitHub App is installed on `<org>`):
  1. Create a repository in `<org>` holding only a `fugaro.yaml` with one plain workflow.
  2. Make no config change.
  3. In its checkout, write a brief file whose first line is `# Task: Check 1111`, then run `fugaro run --task-file <brief>`.

  It passes on the same terms as Check 1110 (U3).

## Considered and declined

- A contract task between T6 and T8: shared files hold T8 at level 3 either way.
- Giving the deploy gate the node's `allow_repos` (R7): a profile that names accounts is exact, so the gate has no use for a pattern.
- Expanding a pattern in `update` by listing the workspace: outside the spec; a non-default entry names its repository instead (R2).
- Exempting the provider key from T5b's wildcard rule: R3 takes keys' patterns from their own lists, literal owners only, which fails closed without an exemption.
- Publishing `allow_repos` patterns as a listed key's reach: it would exceed the key's own `allow_data_to` (round 2). The provider key and an unlisted Anthropic key have no such list (round 3).
