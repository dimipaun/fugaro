# Implementation plan: a workspace pattern is a whole enrolment

**Status: plan only; nothing is implemented; no task approved.** Each task needs the owner's explicit go before any run starts.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where they differ. Answers that shaped it: D3930 (unmapped workflow → default entry's job), D3931 (update drops default-entry keys, *not the recommendation*), D3932 (served keys removed), D3934 (a pattern takes its provider from `allow_repos`), D3935 (policy version 14, *not the recommendation*), D3937 (D3808 amended: `allow_data_to` takes patterns).

One release. Its `### For operators` is "run `fugaro update`": it strips the retired keys, drops the default-entry mappings and publishes a version-14 node. A teammate on an older CLI is refused until `brew upgrade` (D3931, D3935).

## Conventions every task follows

- Rules: `CLAUDE.md` (the update HARD RULE and runs in flight, "Independent components ignore what they do not know", "A field never changes meaning", "The concepts stay orthogonal", laconic messages), `.claude/rules/credentials-service.md` for T4 to T6 and I1, `.claude/rules/tests.md` (labels). Pointers, not copies.
- **Always:** a failing test first; one commit per task; the pull request names its `T#` and `D#`; the task's targeted tests and `go build ./... && gofmt -l . && go vet ./...`.
- **Ask first:** any reach wider than the project's `allow_repos`; a second policy version bump; a new local-config key.
- **Never:** a secret-shaped literal; a live cloud action by an agent; an edit outside the task's Files; `.github/workflows`; a prompt (no-prompt-policy).

## Global constraints and review focus

| Failure mode | Pinned by |
| --- | --- |
| A workflow with its own image or a non-default entry never runs on the default job | T1 |
| A run in flight keeps running across the update (no runner reads the mapping; version 14 is not re-read mid-run, U1) | T2, T5, I1 |
| An account never serves a repository outside `allow_repos` ∩ its own `allow_data_to` | T4, T6, I1 |
| A local `ws/*` whose owner no `allow_repos` pattern or entry names is a publish refusal naming the owner (D3934) | T6 |
| A bare `*` or a wildcard owner is refused locally and in the node | T4, T5 |
| An older config file with the retired keys loads, and loses them on its next write | T3b |
| A pattern-only repository launches, gets an account and a provider key, with no `repos:` entry | I1 |

## Slice 1: the launch falls back to the default job (item 1)

### T1: launch-default-fallback (tier small)
- Acceptance: in `launchProjectJobFor`, a workflow with no `workflow_images` key runs on `gcp.ProfileJobName(profile, defaultEntry)` when it states no `dockerfile:` or `image:` and `catalog.JobImage` answers the default entry, `SourceRepo` or `SourceBase` (R1). Otherwise it is refused in one line naming the repository to add to `allow_repos` and `fugaro update`. The default entry is `jobModelDefaultEntry`'s answer, so the mapping and the launch cannot disagree.
- Files: `internal/cli/project_job.go`, `internal/cli/project_job_default_test.go` (new).
- Tests: `TestUnmappedPlainWorkflowRunsOnDefaultJob`, `TestUnmappedOwnImageWorkflowIsRefused`, `TestUnmappedNonDefaultEntryIsRefused`, and the existing `TestLaunchProjectJob*`.
- Command: `go test ./internal/cli/ -run 'TestUnmapped|TestLaunchProjectJob' -count=1`.
- Red step: `TestUnmappedPlainWorkflowRunsOnDefaultJob` fails on today's `noProfileJobRefusal`.
- Depends on: none here. no-repo-credential-tie T4 also writes `project_job.go`: whichever merges second rebases.
- Commit: `launch: an unmapped workflow runs on the default entry's job (D3930)`.
- Reviewer tier: opus, independent review (the launch picks the job a run executes in).

### T2: update-drops-default-mappings (tier small)
- Acceptance: `jobModelPlans` records no mapping whose entry is the default; `update` deletes every `workflow_images` key whose value is the default entry from the local config, and the publish carries the smaller map (`workflowImagesForPublish` does not merge a deleted key back from the published node). `jobModelSwitch` prints nothing misleading for an empty map. A run in flight is untouched.
- Files: `internal/cli/update_job_model_migrate.go`, `internal/cli/update_job_model.go`, `internal/cli/init_policy_publish.go`, `internal/cli/update_default_mapping_test.go` (new).
- Tests: `TestUpdateMapsNoDefaultEntry`, `TestUpdateDeletesDefaultMappings`, `TestPublishDropsDeletedMapping`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateMapsNoDefault|TestUpdateDeletesDefault|TestPublishDropsDeleted|TestUpdateLeavesARunInFlightRunning|TestUpdateSwitches|TestUpdateKeepsTheMapping|TestMigration' -count=1`.
- Red step: `TestUpdateDeletesDefaultMappings` fails while the key stays.
- Depends on: T1 (kept: behaviour. Without T1 a dropped key is a refused launch).
- Commit: `update: an absent workflow_images key means the default entry (D3931)`.
- Reviewer tier: standard.

## Slice 2: the served keys go (item 2, D3932)

### T3a: served-facts-unwritten (tier small)
- Acceptance: `recordCredentialsServiceReady` writes neither fact; `init.go` carries neither; `internal/infra/spec.go` drops `providerKeysServed`, `stageAccountServed` and the env they planned into a per-repository workflow spec that no job deploys (F3). A profile launch's env is unchanged (`credentialsServiceLaunchEnv`).
- Files: `internal/cli/init_credentials.go`, `internal/cli/init.go`, `internal/infra/spec.go`, `internal/cli/served_facts_gone_test.go` (new).
- Tests: `TestUpdateWritesNoServedFacts`, `TestProfileLaunchStillCarriesServedEnv`, `go test ./internal/infra/ -run TestRepoSpec -count=1`.
- Command: `go test ./internal/cli/ -run 'TestUpdateWritesNoServedFacts|TestProfileLaunchStillCarriesServedEnv|TestTheRecordFollowsTheRoutingTableChain' -count=1 && go test ./internal/infra/ -run TestRepoSpec -count=1`.
- Red step: `TestUpdateWritesNoServedFacts` fails while the record writes `provider_keys_served`.
- Depends on: none.
- Commit: `update: no per-repository served fact is recorded (D3932)`.
- Reviewer tier: opus, independent review (credentials env).

### T3b: served-keys-retired (tier small)
- Acceptance: `localcfg.Repo` loses both fields; a file carrying them loads and loses them on its next write (the `foldRetiredRepoSwitch` pattern); `shared.go` merges neither; the settings registry and `schemas/settings.schema.json` drop both rows.
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/retired_repo_switch.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/localcfg/retired_served_test.go` (new).
- Tests: `TestRetiredServedKeysLoadAndDrop`, `go test ./internal/settings/ -count=1`.
- Command: `go test ./internal/localcfg/ -run 'TestRetired' -count=1 && go test ./internal/settings/ -count=1`.
- Red step: `TestRetiredServedKeysLoadAndDrop` fails while the keys round-trip.
- Depends on: T3a (kept: the fields have readers until T3a). no-repo-credential-tie T9 also writes `localcfg.go`.
- Commit: `localcfg: provider_keys_served and stage_account_served are retired (D3932)`.
- Reviewer tier: standard.

## Slice 3: an account reaches a workspace (item 3, D3934, D3935, D3937)

### T4: allow-data-to-patterns-local (tier small)
- Acceptance: `ValidateClaudeAccounts` holds `allow_data_to` to `invalidAllowDataToEntry` (literal owner, `*` inside a segment, no bare `*`); `ClaudeAccount.AllowsData` matches with `matchRepoPattern`. `fugaro accounts allow <a> 'ws/*'` is accepted.
- Files: `internal/config/claude_accounts.go`, `internal/config/claude_accounts_pattern_test.go` (new).
- Tests: `TestAccountAllowDataToTakesWorkspacePattern`, `TestAccountAllowDataToRefusesWildcardOwner`, `TestAccountAllowsDataMatchesPattern`.
- Command: `go test ./internal/config/ -run 'TestAccountAllow|TestValidateClaudeAccounts' -count=1`.
- Red step: `TestAccountAllowDataToTakesWorkspacePattern` fails on "must be a repository as owner/name".
- Depends on: none. Inert alone: `canonicalReach` then publishes the concrete entries a pattern matches, never the pattern.
- Commit: `config: claude_accounts allow_data_to takes a workspace pattern (D3937)`.
- Reviewer tier: opus, independent review (credential reach).

### T5: policy-version-14 (tier small)
- Acceptance: first, settle U1 and record the answer in the pull request: does a running job re-read the node after bootstrap? If it does, the run keeps its bootstrap read. `Version` is 14 with its `VersionSince` row; `validAccounts` accepts a pattern (`ValidPattern`, literal owner segment, provider-qualified) at version 14 and still refuses one at 13 and below; a bare `*` is refused at every version.
- Files: `internal/projectpolicy/version.go`, `internal/projectpolicy/version_test.go`, `internal/projectpolicy/accounts.go`, `internal/projectpolicy/accounts_test.go`.
- Tests: `TestVersionSinceCoversEveryVersion`, `TestAccountPatternAtVersion14`, `TestAccountPatternRefusedBelow14`, `TestAccountBareStarRefused`.
- Command: `go test ./internal/projectpolicy/ -run 'TestVersionSince|TestAccountPattern|TestAccountBareStar' -count=1`.
- Red step: `TestAccountPatternAtVersion14` fails on "carries a wildcard".
- Depends on: none here. no-repo-credential-tie R1 writes the same four files and also bumps the version: one of them takes 14 and the other uses it (O3).
- Commit: `projectpolicy: version 14, an account's reach may be a pattern (D3935)`.
- Reviewer tier: opus, independent review (policy decode, every reader).

### T6: reach-publishes-patterns (tier medium)
- Acceptance: `DeriveOwnAccounts` takes the project's `allow_repos`. An account's pattern entry `ws/*` is published once per provider whose `allow_repos` patterns or `repos:` entries name owner `ws` (D3934); an owner none names is a refusal naming it. The provider key's reach is that provider's `allow_repos`, patterns included (R3). The default account's reach takes `project_secrets` patterns the same way. Exact entries keep today's derivation.
- Files: `internal/projectpolicy/accounts_own.go`, `internal/projectpolicy/accounts_own_test.go`.
- Tests: `TestReachQualifiesPatternFromAllowRepos`, `TestReachRefusesUnknownOwner`, `TestProviderKeyReachIsAllowRepos`, `TestDefaultAccountReachTakesPattern`, the existing `TestDeriveOwn*`.
- Command: `go test ./internal/projectpolicy/ -run 'TestReach|TestProviderKeyReach|TestDefaultAccountReach|TestDeriveOwn' -count=1`.
- Red step: `TestReachQualifiesPatternFromAllowRepos` fails while a pattern reaches only entries.
- Depends on: none (its tests call the function directly; the node accepting the output is I1's to prove).
- Commit: `projectpolicy: an account's reach publishes workspace patterns (D3934, R3)`.
- Reviewer tier: opus, independent review (credential reach).

## Slice 4: end to end

### I1: pattern-only-repository-end-to-end (tier medium)
- Acceptance: the five callers pass the project's `allow_repos` to `DeriveOwnAccounts`. A project with `allow_repos: [bitbucket/ws/*]`, an account with `allow_data_to: [ws/*]` and no `repos:` entry for `ws/new` publishes a version-14 node that every reader at this release decodes. The credentials service admits `ws/new` for that account and the provider key. The launch of `ws/new`'s plain workflow targets the default entry's job. Each `lc.Repos` reader found failing for a repository with no entry (U2) is fixed here or named in the pull request.
- Files: `internal/cli/accounts_add_converge.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go`, `internal/localcfg/localcfg.go`, `internal/cli/workspace_pattern_e2e_test.go` (new), `internal/credsvc/workspace_pattern_test.go` (new).
- Tests: `TestPatternOnlyRepoPublishesAndLaunches`, `TestServiceAdmitsPatternOnlyRepo`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestPatternOnlyRepo|TestUpdateLeavesARunInFlightRunning' -count=1 && go test ./internal/credsvc/ -run TestServiceAdmitsPatternOnlyRepo -count=1`.
- Red step: `TestPatternOnlyRepoPublishesAndLaunches` fails while the callers pass no `allow_repos`.
- Depends on: T1 (launch), T4, T5, T6 (behaviour: the pieces it joins), T2 (one file: `init_policy_publish.go`), T3b (one file: `localcfg.go`).
- Commit: `workspace patterns: a pattern-only repository launches with an account`.
- Reviewer tier: opus, independent review.

### T7: docs-and-skill (tier small)
- Acceptance: the docs on enrolment, `workflow_images` and account reach say: a pattern is a whole enrolment for the default image; a non-default entry needs the repository named; `allow_data_to` takes `ws/*`. The release notes' `### For operators` is "run `fugaro update`", plus that teammates `brew upgrade` (D3931, D3935). Pinned sentences change with their tests.
- Files: `docs/project-claude-accounts.md`, `docs/project-layer.md`, `plugin/skills/setup/SKILL.md`, `docs/releases/` (the release's notes), the docs tests the change trips.
- Tests: `go test ./internal/cli/ -run Docs -count=1`, `go test ./plugin/... -count=1`.
- Command: as Tests.
- Red step: none (docs); a pinned sentence that changes fails first.
- Depends on: I1 (kept: the docs describe merged behaviour).
- Commit: `docs: a workspace pattern is a whole enrolment`.
- Reviewer tier: opus (plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T3a, T4, T5, T6 |
| 2 | T2, T3b |
| 3 | I1 |
| 4 | T7 |

Critical path: T1 → T2 → I1 → T7 (four levels). T3a → T3b → I1 is as long.

**Edges kept:** T2 needs T1's behaviour (a dropped key must still launch); T3b needs T3a (the fields have readers until then); I1 needs T1, T4, T5 and T6's behaviour, and T2 and T3b for one file each; T7 documents merged behaviour.

**Edges broken:** none. Decoupling is on for this repository (`planning.decoupling: true`, rigor `pro`). T4, T5 and T6 had looked like a chain, but none needs another's interface or behaviour: each is tested alone, and only I1 needs all three. No remaining edge carries only an interface.

**External order (no-repo-credential-tie):** its T4 writes `project_job.go` (T1), T9 writes `localcfg.go` (T3b, I1), R1 writes T5's four files. Whichever merges second rebases; T5 and R1 share the one bump to 14 (O3).

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/project_job.go` | T1 (1) |
| `internal/cli/init_policy_publish.go` | T2 (2), I1 (3) |
| `internal/cli/init.go`, `init_credentials.go`, `internal/infra/spec.go` | T3a (1) |
| `internal/localcfg/localcfg.go` | T3b (2), I1 (3) |
| `internal/projectpolicy/accounts.go`, `version.go` | T5 (1) |
| `internal/projectpolicy/accounts_own.go` | T6 (1) |
| `internal/config/claude_accounts.go` | T4 (1) |

No level holds two writers of one file.

## Checks the plan takes

- **Check 1110** (owner-run, after the release and `fugaro update` on project belong): create a repository in the pattern-admitted Bitbucket workspace holding only a `fugaro.yaml` with one plain workflow, make no config change, and launch a task in its checkout with `fugaro run --title "Check 1110" --brief <file>`. Passes when the run starts on the default entry's profile job, its model calls are served by the account whose `allow_data_to` is `<ws>/*`, and it ends with a pull request.

## Considered and declined

- A contract task between T6 and its five callers: I1 wires them anyway, and a contract plus stub would cost more than the one level it saves.
- Expanding a pattern in `update` by listing the workspace: outside the spec; a non-default entry names its repository instead (R2).
