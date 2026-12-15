# Implementation plan: retire allow_data_to

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4200–D4204: every Claude account (named, default, key credential) and every model provider serves every repository the project admits. D4209: chain sources' `admit` lists go too. D4210: other secrets keep their lists.
- D4206 and D4207 (both not the recommendation): the published policy says "every repository" with a v16 marker, in one release. Runs in flight on older job images stop.
- D4205: only the owner's terminal declares or stores an account on a managed project.
- D4208: D1b goes. D4211: wire formats keep their members with constant values. D4212: the subscription terms' §7.4 names `allow_repos` (S1).

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md`; `.claude/rules/credentials-service.md` for A3 and the `SECURITY.md` edits; `.claude/rules/terraform.md` for `internal/infra/**`; `.claude/rules/website.md` for S1 and S2. A new or changed test file in `internal/cli` carries its `//fugaro:labels`.
- A test name below that is not in the code today is a new test.
- Hermetic tests only. No secret-shaped literal.
- Messages are one short line, under about 140 characters, naming the fix.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; run `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** any change beyond the lists' meaning to a wire format, or a policy bump past 16. **Never:** a `.github/workflows` edit, a live cloud call by an agent, deleting the `allow_data_to` struct fields (F11, a later release), or editing `docs/licensing/` beyond S1's §7.4 revision (D4212).
- Rigor is `pro`. The decoupling pass is on.

## Global constraints and review focus

- No credential ever reaches a repository the project's `allow_repos` doesn't admit. Each reader that drops a list keeps that check, with a test: `admittedAccounts`, `pairReview`, `Shared`, `providerRepoAllowed`, `checkProjectJobAccount`, `checkProjectJobAccountCovers`.
- Lists of other secrets (D4210) are untouched: `bitbucket-token`, `workflow_secrets`, and every non-credential `project_secrets` entry.
- A reader below v16 refuses a v16 node by name, with the fix line (D4207, U2). It never misreads it.
- `fugaro update` converges an installation at 0.41.x in one run (M3). The break for runs in flight is this release's alone, and the release notes say so (M3).

## Slices and tasks

### Slice A: `account-reach`

#### C1: the v16 account marker
- Acceptance:
  - `projectpolicy.Version` is 16, with a migration from 15 that changes no member.
  - `validReachPattern` accepts `*` from version 16, and only as a list's whole content.
  - `Account.Admits(canonical string) bool` answers true for `["*"]` and matches the list otherwise. The caller still checks the project's `allow_repos`.
  - The job image's version check refuses a v16 node at 15 by name, with the fix line (U2).
  - `docs/release.md`'s version table gains the row.
- Files: `internal/projectpolicy/version.go`, `internal/projectpolicy/migrate.go`, `internal/projectpolicy/accounts.go`, `internal/projectpolicy/account_marker_test.go` (new), `docs/release.md`.
- Tests: `TestAccountMarkerAdmitsEveryRepo`, `TestMarkerRefusedBelowV16`, `TestV15ReaderRefusesV16ByName`, and the existing migration tests.
- Command: `go test ./internal/projectpolicy/ -run 'TestAccountMarker|TestMarkerRefused|TestV15Reader|TestMigrate|TestVersion' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestAccountMarkerAdmitsEveryRepo` fails on main: `*` is refused.
- Depends on: none in this plan. Externally, #5557's T3 (same file, `accounts.go`).
- Commit: `feat(policy): v16, an account's list may say every repository`
- Reviewer tier: opus, with an independent review (`fugaro review --pr N`) before A1–A4b are written against it.

#### A1: publish every account with the marker
- Acceptance:
  - `DeriveOwnAccountsAdmitting` publishes every account the config declares (named, default, key credential) as `["*"]`. It never leaves one out, so `validProfileAccounts` can't refuse over it (F2).
  - `GateAccounts` follows.
  - `policyAccountsRefusal` doesn't read the marker as a widening an agent session made (F6).
  - Providers are published with no `allow_data_to`.
- Files: `internal/projectpolicy/accounts_own.go`, `internal/localcfg/localcfg.go`, `internal/cli/project_policy_managed.go`, `internal/projectpolicy/accounts_own_marker_test.go` (new), `internal/cli/publish_marker_test.go` (new).
- Tests: `TestPublishEveryAccountAsMarker`, `TestPublishDefaultAndKeyCredentialAsMarker`, `TestManagedRepublishAcceptsTheMarker`, `TestPublishProvidersWithoutList`.
- Command: `go test ./internal/projectpolicy/ -run 'TestPublish|TestDeriveOwn' -count=1 && go test ./internal/cli/ -run 'TestPublish|TestManagedRepublish|TestPolicyAccounts' -count=1`
- Red step: `TestPublishEveryAccountAsMarker` fails on main: the account's own list is published.
- Depends on: C1 (the marker). Externally, #5557's T3 (`localcfg.go`).
- Commit: `feat(policy): publish every account as serving every admitted repository`
- Reviewer tier: opus, with an independent review.

#### A2: the runner reads the marker
- Acceptance: `checkProjectJobAccount`, `accountAdmitsRepo`, `stageAccountCandidates` and `admitStageAccount` decide through `Account.Admits` plus the project's `allow_repos`. A repository outside `allow_repos` is still refused.
- Files: `internal/runner/projectjob.go`, `internal/runner/poolchoice.go`, `internal/runner/accountchoice.go`, `internal/runner/agentenv.go`, `internal/runner/account_marker_test.go` (new).
- Tests: `TestRunnerAccountMarkerAdmits`, `TestRunnerMarkerStillGatesAllowRepos`.
- Command: `go test ./internal/runner/ -run 'TestRunnerAccountMarker|TestRunnerMarker|TestCheckProjectJobAccount|TestPoolChoice|TestStageAccount' -count=1`
- Red step: `TestRunnerAccountMarkerAdmits` fails on main: `*` isn't matched.
- Depends on: C1 (interface).
- Commit: `feat(runner): an account's marker admits every allowed repository`
- Reviewer tier: opus.

#### A3: the credentials service reads the marker
- Acceptance:
  - `admittedAccounts`, `pairReview` and `Shared` decide through `Account.Admits` plus the project's `allow_repos`.
  - The task reads `pool.go` and `craftsAndPoolSkips` and reports U1; if they apply an account's reach, they follow too.
- Files: `internal/credsvc/cascade.go`, `internal/credsvc/review.go`, `internal/credsvc/workspace.go`, `internal/credsvc/account_marker_test.go` (new).
- Tests: `TestServiceAccountMarkerAdmits`, `TestServiceMarkerStillGatesAllowRepos`, `TestReviewPairsWithAMarkerAccount`.
- Command: `go test ./internal/credsvc/ -run 'TestServiceAccountMarker|TestServiceMarker|TestReviewPairs|TestAdmittedAccounts' -count=1`
- Red step: `TestServiceAccountMarkerAdmits` fails on main.
- Depends on: C1 (interface).
- Commit: `feat(credsvc): an account's marker admits every allowed repository`
- Reviewer tier: opus, with an independent review.

#### A4a: the local account gates open
- Acceptance:
  - `ClaudeAccount.AllowsData` is true for every repository, and `AllowedClaudeAccounts` returns every declared account.
  - `ProjectSecretReaches` makes `claude-oauth-token` reach every repository (D4203).
  - `craftMemberAdmits` admits every OAuth account.
  - A written list is read and ignored, never refused (F11).
- Files: `internal/config/claude_accounts.go`, `internal/config/project_secrets.go`, `internal/config/pins.go`, `internal/config/account_open_test.go` (new).
- Tests: `TestAccountAllowsEveryRepo`, `TestDefaultAccountReachesEveryRepo`, `TestCraftMemberAdmitsEveryAccount`, `TestWrittenAccountListIsIgnored`.
- Command: `go test ./internal/config/ -run 'TestAccount|TestDefaultAccount|TestCraftMember|TestWrittenAccountList|TestProjectSecret' -count=1`
- Red step: `TestAccountAllowsEveryRepo` fails on main.
- Depends on: none.
- Commit: `feat(config): every Claude account serves every repository`
- Reviewer tier: opus.

#### A4b: the CLI's launch gates follow
- Acceptance: `checkProjectJobAccountCovers` reads `Account.Admits`. `settingsStageAccountRule` no longer refuses over a list. A `--token N` launch on any admitted repository is accepted.
- Files: `internal/cli/project_job.go`, `internal/cli/settings_set.go`, `internal/cli/launch_account_marker_test.go` (new).
- Tests: `TestLaunchAccountMarkerAdmits`, `TestStageAccountNeedsNoList`, `TestTokenLaunchOnAnyAdmittedRepo`.
- Command: `go test ./internal/cli/ -run 'TestLaunchAccountMarker|TestStageAccount|TestTokenLaunch|TestCheckProjectJobAccount' -count=1`
- Red step: `TestLaunchAccountMarkerAdmits` fails on main.
- Depends on: C1 (interface), A4a (behaviour of `AllowedClaudeAccounts`).
- Commit: `feat(cli): launches take any account on any admitted repository`
- Reviewer tier: standard.

#### A5: token copies and key credentials need no list
- Acceptance:
  - `projectSecretContainers` makes a container for every declared account, the default one included. `projectAccountMount` never refuses for a missing list (F4).
  - `projectScopeName`, `projectWideAccepted` and `claudeOAuthAccountAllowed` accept every account and key credential. `projectSecretAllowed` shows "any repository".
  - `providerKeyProjectBoundRefusal` goes, with its call sites.
- Files: `internal/infra/tfvars.go`, `internal/infra/projectjobs.go`, `internal/cli/secrets.go`, `internal/cli/creds.go`, `internal/cli/accounts_add.go`, `internal/cli/token_copies_test.go` (new).
- Tests: `TestContainerForEveryAccount`, `TestProjectWideAcceptsAnAccountWithNoList`, `TestKeyCredentialStoresWithNoList`, `TestUpdateConvergesAProfileNamingAnUnlistedAccount`.
- Command: `go test ./internal/infra/ -run 'TestContainer|TestProjectSecretContainers|TestProjectAccountMount' -count=1 && go test ./internal/cli/ -run 'TestProjectWide|TestKeyCredential|TestUpdateConvergesAProfile|TestSecrets' -count=1`
- Red step: `TestContainerForEveryAccount` fails on main.
- Depends on: none in this plan. Externally, #5557's T3 and T8 (`projectjobs.go`, `tfvars.go`).
- Commit: `feat(secrets): an account's token is stored project-wide with no list`
- Reviewer tier: opus, with an independent review.

#### A6: the routing migration needs no list
- Acceptance: `routing.Migrate`'s `Account.allowsData` and `providerAllows` admit every repository, the default account included. `update_routing_migrate.go` stops passing lists.
- Files: `internal/routing/migrate.go`, `internal/cli/update_routing_migrate.go`, `internal/routing/migrate_open_test.go` (new).
- Tests: `TestMigrateAccountsServeEveryRepo`, `TestMigrateDefaultAccountConsents`.
- Command: `go test ./internal/routing/ -run 'TestMigrate' -count=1 && go test ./internal/cli/ -run 'TestUpdateRoutingMigrate' -count=1`
- Red step: `TestMigrateDefaultAccountConsents` fails on main.
- Depends on: none.
- Commit: `feat(routing): the migration reads no account or provider list`
- Reviewer tier: standard.

### Slice B: `provider-reach`

#### P1: every provider serves every admitted repository
- Acceptance:
  - `ModelProvider.AllowsData` is true, and a written list is read and ignored (F11).
  - D1b goes: `AllowDataToWritten` and its checks in `CheckRouting`, `RoutingClaudeFor` and the node's `validRouting` (D4208).
  - `validProviders` drops the null-list refusal.
  - `providerRepoAllowed` keeps only the `allow_repos` check.
  - `runner.ProvidersFor` returns every provider. `policyProviders` publishes no list.
  - `OpenProviders` and its siblings stay until D1.
- Files: `internal/config/providers.go`, `internal/config/routing.go`, `internal/projectpolicy/policy.go`, `internal/credsvc/forward.go`, `internal/runner/providers.go`, `internal/cli/project_cmd.go`, `internal/config/provider_open_test.go` (new).
- Tests: `TestProviderAllowsEveryRepo`, `TestRoutingClaudeNeedsNoList`, `TestNodeProviderNullListAccepted`, `TestForwardStillGatesAllowRepos`, `TestProvidersForReturnsAll`.
- Command: `go test ./internal/config/ ./internal/runner/ -run 'TestProvider|TestRouting' -count=1 && go test ./internal/projectpolicy/ -run 'TestValidProviders|TestValidRouting' -count=1 && go test ./internal/credsvc/ -run 'TestForward|TestProviderRepoAllowed' -count=1`
- Red step: `TestRoutingClaudeNeedsNoList` fails on main with "allow_data_to is not written".
- Depends on: none.
- Commit: `feat(providers): every provider serves every admitted repository`
- Reviewer tier: opus, with an independent review (data egress).

#### P3: chain sources' admit lists go
- Acceptance:
  - `infra.ChainSourceServes` and `diagnoseagent`'s chain check ignore `Source.Admit` (D4209).
  - `models add` no longer copies a provider's list into a chain source, and no longer splices `allow_data_to: "*"` into a route.
- Files: `internal/infra/chain_spec.go`, `internal/diagnoseagent/creds.go`, `internal/cli/models_add.go`, `internal/infra/chain_admit_test.go` (new), `internal/cli/models_add_test.go`.
- Tests: `TestChainSourceServesEveryRepo`, `TestModelsAddWritesNoList`.
- Command: `go test ./internal/infra/ -run 'TestChainSource' -count=1 && go test ./internal/diagnoseagent/ -count=1 && go test ./internal/cli/ -run 'TestModelsAdd' -count=1`
- Red step: `TestChainSourceServesEveryRepo` fails on main.
- Depends on: none.
- Commit: `feat(routing): a chain source serves every admitted repository`
- Reviewer tier: standard.

#### D1: the warnings and checks that named a list go
- Acceptance:
  - Doctor's `provider-open-to-every-repository`, `account-reach` and `pool-member-unadmitted` checks go, and `projectAccountJobs` stops citing a list.
  - `noteOpenProviders` goes, as do validate's open-provider warnings, its D1b hint and `switchListHint`.
  - `OpenProviders`, `OpenToEveryRepo` and `OpenToEveryRepoReason` are deleted.
  - The `allow-data-to` status row keeps its id and says, as info, `every Claude account and provider serves <repo>` (D4211).
  - `models ls --json` always writes `allow_data_to: ["*"]` and `open_to_every_repo: true`.
- Files: `internal/cli/doctor.go`, `internal/cli/doctor_render.go`, `internal/cli/init.go`, `internal/cli/validate.go`, `internal/cli/project_status.go`, `internal/cli/models_ls.go`, `internal/config/providers.go`, `internal/cli/list_warnings_gone_test.go` (new).
- Tests: `TestDoctorHasNoListChecks`, `TestUpdatePrintsNoOpenProviderNote`, `TestReposStatusAllowDataToIsInfo`, `TestModelsLsRouteIsOpen`, and the existing `TestModelsLs*` and schema tests.
- Command: `go test ./internal/cli/ -run 'TestDoctor|TestUpdatePrintsNoOpen|TestReposStatus|TestModelsLs|TestValidate' -count=1 && go test ./internal/config/ -count=1`
- Red step: `TestDoctorHasNoListChecks` fails on main.
- Depends on: P1 (both write `providers.go`), A4a (the gates the checks read).
- Commit: `chore(cli): drop the warnings and checks about credential lists`
- Reviewer tier: standard.

### Slice C: `commands-and-migration`

#### M2: only the owner's terminal declares an account on a managed project
- Acceptance: in an agent session on a managed project, `accounts add` and storing an account's token are refused: `an agent session can't add a Claude account here: run fugaro accounts add <name> in your own terminal` (D4205).
- Files: `internal/cli/accounts_managed.go`, `internal/cli/accounts_managed_owner_test.go` (new).
- Tests: `TestAgentSessionCannotAddAnAccount`, `TestOwnerTerminalAddsAnAccount`, and `TestEveryCommandRunsWithClosedStdin`.
- Command: `go test ./internal/cli/ -run 'TestAgentSessionCannotAdd|TestOwnerTerminalAdds|TestAccountsAdd|TestEveryCommandRunsWithClosedStdin' -count=1`
- Red step: `TestAgentSessionCannotAddAnAccount` fails on main: a bounded account is accepted.
- Depends on: none.
- Commit: `feat(accounts): an agent session can't add an account on a managed project`
- Reviewer tier: opus (managed fence).

#### M3: update strips the lists, and the release says what breaks
- Acceptance:
  - A new `update` step deletes these from this machine's config, with one line: `removed allow_data_to from N accounts and providers: every one serves every admitted repository`:
    - `claude_accounts.*.allow_data_to`;
    - `providers.*.allow_data_to`;
    - `project_secrets.claude-oauth-token.allow_data_to`;
    - chain sources' `admit` lists.
  - It never touches another secret's list (D4210). A config at 0.41.x converges in one `update`.
  - The next release's notes carry a `### For operators` section:
    - run `fugaro update`, and `brew upgrade` for every teammate;
    - runs in flight on older job images stop at their next policy read (D4207);
    - every account and provider serves every admitted repository.
- Files: `internal/cli/update_strip_lists.go` (new), `internal/cli/init_stages.go`, `internal/cli/update_strip_lists_test.go` (new), the next release's notes under `docs/releases/`.
- Tests: `TestUpdateStripsCredentialLists`, `TestUpdateKeepsOtherSecretLists`, `TestUpdateStripIsIdempotent`.
- Command: `go test ./internal/cli/ -run 'TestUpdateStrip|TestUpdateKeepsOtherSecretLists|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestUpdateStripsCredentialLists` fails on main.
- Depends on: A4a, P1, P3, A6 (behaviour: every local reader ignores a list before `update` removes it).
- Commit: `feat(update): remove per-credential repository lists from the local config`
- Reviewer tier: standard.

#### M1a: the commands and flags that wrote the lists go
- Acceptance:
  - `fugaro accounts allow` and `deny` are removed: `accounts_allow.go`, their registration, `root.go`'s managed-exempt entries and `report_exempt.go`.
  - `accounts add --repos` and `models provider set --allow-data-to` are removed.
  - `accounts_add_converge.go`, `accounts_rm.go` and `accounts_pool.go` stop showing a list.
  - `scripts/live-checks/lib/fugaro-surface.tsv` drops the lines.
- Files: `internal/cli/accounts.go`, `internal/cli/accounts_allow.go` (deleted), `internal/cli/accounts_add.go`, `internal/cli/accounts_add_converge.go`, `internal/cli/accounts_rm.go`, `internal/cli/accounts_pool.go`, `internal/cli/models_provider.go`, `internal/cli/root.go`, `internal/cli/report_exempt.go`, `scripts/live-checks/lib/fugaro-surface.tsv`, and the removed commands' tests.
- Tests: `TestAccountsAllowIsGone`, `TestAccountsAddHasNoRepos`, `TestModelsProviderSetHasNoAllowDataTo`, `TestEveryCommandRunsWithClosedStdin`, and `scripts/live_check_surface_test.go`.
- Command: `go test ./internal/cli/ -run 'TestAccounts|TestModelsProvider|TestEveryCommandRunsWithClosedStdin' -count=1 && go test ./scripts/ -count=1`
- Red step: `TestAccountsAllowIsGone` fails on main.
- Depends on: A5 (`accounts_add.go`), D1 (doctor's checks used `accountsAllowCommand`).
- Commit: `feat(accounts): retire accounts allow, accounts deny and --repos`
- Reviewer tier: standard. This touches about ten files, mostly deletions.

#### M1b: secrets and settings stop writing a credential's list
- Acceptance:
  - `secrets allow`, `secrets deny` and `secrets set --allow-data-to` refuse `claude-oauth-token`: `claude-oauth-token serves every admitted repository; it takes no list`. Other names work as before (D4210).
  - The settings registry marks `claude_accounts.*.allow_data_to` and `providers.*.allow_data_to` retired (`RetiredWhy`), and `schemas/settings.schema.json` is regenerated.
- Files: `internal/cli/secrets_allow.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/secrets_allow_test.go`, `internal/settings/registry_test.go`.
- Tests: `TestSecretsAllowRefusesTheDefaultAccount`, `TestSecretsAllowKeepsOtherNames`, `TestSettingsSchema`.
- Command: `go test ./internal/cli/ -run 'TestSecretsAllow|TestSecretsSet' -count=1 && go test ./internal/settings/ -count=1`
- Red step: `TestSecretsAllowRefusesTheDefaultAccount` fails on main.
- Depends on: A5 (`secrets.go`'s rules it relies on).
- Commit: `feat(secrets): the default account's token takes no list`
- Reviewer tier: standard.

### Slice D: `surfaces`

#### S1: docs
- Acceptance: these docs describe the new rule, their pinned tests change with them in the same diff, and `website/content/security.md` is regenerated:
  - `SECURITY.md`, `README.md`;
  - `docs/project-claude-accounts.md`, `docs/multi-model.md`, `docs/project-layer.md`, `docs/gcp-live-checklist.md`, `docs/troubleshooting-for-agents.md` (and `internal/diagnoseagent/guide.md`), `docs/dogfooding.md`.

  - `docs/licensing/subscription-terms.md` §7.4 reads: "The Customer is solely responsible for deciding which providers it configures and which repositories may use them, for example through the Core's `allow_repos` setting." The status header adds: "and section 7.4 (Third parties the Customer chooses) as revised on <the merge date> to name the `allow_repos` setting, after `allow_data_to` was retired". `website/content/subscription-terms.md` is regenerated (D4212). Nothing else in `docs/licensing/` changes.
- Files: those docs, `docs/licensing/subscription-terms.md`, `website/content/security.md`, `website/content/subscription-terms.md`, and the docs tests in F16.
- Tests: `go test ./internal/cli/ -run Docs`, and `internal/diagnoseagent`'s guide test.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./internal/diagnoseagent/ -count=1 && (cd website && npm run check)`
- Red step: none (a doc change). The pinned tests change with the text.
- Depends on: M1a and M3 (the docs name what they removed and added).
- Commit: `docs: every account and provider serves every admitted repository`
- Reviewer tier: opus (`SECURITY.md`).

#### S2: skills and the command reference
- Acceptance:
  - The plugin's `setup` skill (`SKILL.md`, `reference/decisions.md`, `reference/managed.md`) and the `working` skill's `repos.md` and `diagnose.md` state the new rule and D4205.
  - `plugin/setup_skill_test.go` pins it.
  - `website/content/cli-reference.md` is regenerated.
- Files: those skill files, `plugin/setup_skill_test.go`, `website/content/cli-reference.md`.
- Tests: `go test ./plugin/...`, `TestSkillsNamePaidFlagsThatExist`, the Docs tests.
- Command: `go test ./plugin/... ./ee/plugincheck/ -count=1 && go test ./internal/cli/ -run 'Docs|TestWebsiteCliRef' -count=1 && (cd website && npm run check)`
- Red step: `TestSetupSkillLinksMultiModelAndStatesEnforce` fails once M1a has removed `--allow-data-to`.
- Depends on: M1a.
- Commit: `docs(plugin): skills state that credentials carry no repository list`
- Reviewer tier: opus (plugin skills).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | C1, A4a, A5, A6, P1, P3, M2 |
| 2 | A1, A2, A3, A4b, D1, M1b, M3 |
| 3 | M1a |
| 4 | S1, S2 |

Critical path: four levels. `fugaro plan graph` names A4a → D1 → M1a → S1; A5 → M1a → S1 is as long. C1, A1 and A5 also wait for #5557's T3 and T8 to merge.

### The dependencies the plan broke and kept

- C1 settles the interface (`Account.Admits` and the v16 marker) and is small enough to be the real thing, so the graph holds it as an ordinary task with no stub and no integration task. A2, A3 and A4b need only its interface and run side by side behind it. Without it, each would wait for A1's publish.
- Kept, as behaviour:
  - M3 needs A4a, P1, P3 and A6 (every local reader ignores a list before `update` removes it).
  - A4b needs A4a.
  - A1 needs C1 (it writes the marker).
- Kept, for a shared file:
  - D1 needs P1 (`providers.go`);
  - M1a needs A5 (`accounts_add.go`) and D1 (`accountsAllowCommand`);
  - M1b needs A5 (`secrets.go`);
  - S1 and S2 need M1a.

### Shared files

| File | Level 1 | Level 2 | Level 3 | Level 4 |
| --- | --- | --- | --- | --- |
| `internal/projectpolicy/accounts.go`, `version.go`, `migrate.go` | C1 | | | |
| `internal/config/claude_accounts.go`, `project_secrets.go`, `pins.go` | A4a | | | |
| `internal/infra/tfvars.go`, `projectjobs.go`, `internal/cli/secrets.go`, `creds.go` | A5 | | | |
| `internal/cli/accounts_add.go` | A5 | | M1a | |
| `internal/routing/migrate.go`, `internal/cli/update_routing_migrate.go` | A6 | | | |
| `internal/config/providers.go` | P1 | D1 | | |
| `internal/config/routing.go`, `internal/projectpolicy/policy.go`, `internal/credsvc/forward.go`, `internal/runner/providers.go`, `internal/cli/project_cmd.go` | P1 | | | |
| `internal/infra/chain_spec.go`, `internal/diagnoseagent/creds.go`, `internal/cli/models_add.go` | P3 | | | |
| `internal/cli/accounts_managed.go` | M2 | | | |
| `internal/projectpolicy/accounts_own.go`, `internal/localcfg/localcfg.go`, `internal/cli/project_policy_managed.go` | | A1 | | |
| `internal/runner/projectjob.go`, `poolchoice.go`, `accountchoice.go`, `agentenv.go` | | A2 | | |
| `internal/credsvc/cascade.go`, `review.go`, `workspace.go` | | A3 | | |
| `internal/cli/project_job.go`, `settings_set.go` | | A4b | | |
| `internal/cli/doctor.go`, `doctor_render.go`, `init.go`, `validate.go`, `project_status.go`, `models_ls.go` | | D1 | | |
| `internal/cli/secrets_allow.go`, `internal/settings/registry.go`, `schemas/settings.schema.json` | | M1b | | |
| `internal/cli/update_strip_lists.go`, `init_stages.go`, `docs/releases/` | | M3 | | |
| `internal/cli/accounts.go`, `accounts_*.go` (rest), `models_provider.go`, `root.go`, `report_exempt.go`, `scripts/live-checks/lib/fugaro-surface.tsv` | | | M1a | |
| `SECURITY.md`, `README.md`, `docs/*.md` (F16), `docs/licensing/subscription-terms.md`, `internal/diagnoseagent/guide.md`, `website/content/security.md`, `website/content/subscription-terms.md` | | | | S1 |
| `plugin/skills/**`, `plugin/setup_skill_test.go`, `website/content/cli-reference.md` | | | | S2 |

No level holds two writers of one file.

### Contract changes anticipated

- `R-account-marker`, if `Account.Admits` needs the project's `allow_repos` passed in rather than checked by the caller. It would reach A1, A2, A3 and A4b.

## Checks

- **Check 1230 (owner-run, after the release, `brew upgrade` and `fugaro update`).**
  - `update` runs once with no refusal and prints the strip line.
  - `grep -n allow_data_to` on the local config finds only other secrets' entries.
  - A new account added with `fugaro accounts add <name>` (no `--repos`) serves a run on any admitted repository: `fugaro run --repo <any> --token <name>`.
  - A provider with no list serves a routed run.
  - A teammate's 0.41.x CLI refuses the v16 policy, naming `brew upgrade`.

Checks 1231–1239 are reserved and unused.

## After-deploy steps

M3's `### For operators` section: `fugaro update`, `brew upgrade` for every teammate, and that runs in flight on older job images stop.
