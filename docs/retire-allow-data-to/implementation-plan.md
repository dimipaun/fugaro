# Implementation plan: retire allow_data_to

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4200–D4204: every Claude account (named, default, key credential) and every model provider serves every repository the project admits. D4209: chain sources' `admit` lists go too. D4210: other secrets keep their lists.
- D4206 (amended after review): the published policy keeps explicit lists that mean every admitted repository. There is no version bump, so no reader of any release breaks. D4207 is moot.
- D4205: only the owner's terminal declares or stores an account on a managed project.
- D4208: D1b goes. D4211: wire formats keep their members with constant values. D4212: the subscription terms' §7.4 names `allow_repos` (S1).

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md`; `.claude/rules/credentials-service.md` for A3, P3a and the `SECURITY.md` edits; `.claude/rules/terraform.md` for `internal/infra/**`; `.claude/rules/website.md` for S1 and S2. A new or changed test file in `internal/cli` carries its `//fugaro:labels`.
- A test name below that is not in the code today is a new test.
- Hermetic tests only. No secret-shaped literal.
- Messages are one short line, under about 140 characters, naming the fix.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; run `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a policy version bump, or any wire-format change beyond D4211. **Never:**
  - a `.github/workflows` edit, or a live cloud call by an agent;
  - deleting the `allow_data_to` struct fields (F11, a later release);
  - changing `MatchRepo` or `AdmitRepo`;
  - editing `docs/licensing/` beyond S1's §7.4 revision.
- Rigor is `pro`. The decoupling pass is on.

## Global constraints and review focus

- No credential ever reaches a repository the project's `allow_repos` doesn't admit. Each of these keeps that check, with a test:
  - `admittedAccounts`, `pairReview` and `Shared` (`internal/credsvc`), unchanged;
  - `providerRepoAllowed` (P1);
  - `sourceAdmits` (P3a);
  - the runner's bootstrap admission (`internal/runner/project.go`), unchanged;
  - `checkProjectJobAccountCovers`, unchanged.
- The writer stays readable by every older binary:
  - accounts are published as `everyRepoReach`'s list (A1);
  - providers as `["*"]`, never `[]` or null (P1);
  - chain sources' `admit` as the project's `allow_repos` (P3b).
- Lists of other secrets (D4210) are untouched: `bitbucket-token`, `workflow_secrets`, and every non-credential `project_secrets` entry.
- `fugaro update` converges an installation at 0.41.x in one run (M3), and stays safe with runs in flight.

## Slices and tasks

### Slice A: `account-reach`

#### A1: publish every account as serving every admitted repository
- Acceptance:
  - `DeriveOwnAccountsAdmitting` publishes every account the config declares (named, default, key credential) with `everyRepoReach`'s list: every enrolled repository plus every qualifying `allow_repos` pattern (D4206). It ignores the account's own list.
  - An account whose derived reach is empty is left off the published profile and the deployed jobs, with one warning line (as #5557's T3 does).
  - `GateAccounts` follows. `policyAccountsRefusal` (F6) admits an account reach whose every entry `pol.AllowRepos` admits (the list `policyReposRefusal` already keeps from widening), including for an account name an agent session adds. Anything wider is still refused.
  - `projectpolicy/accounts.go`'s messages stop naming `accounts allow` (F21).
  - A `bitbucket/*/*` entry warns, once, that it qualifies no reach (F20).
  - The managed publish gate (`project_policy_managed.go`, round 3, probable) also admits exactly two other changes, so an agent session's `update` on a managed project converges: providers' lists becoming `["*"]` (P1, `policyUnjudgedRefusal`), and chain sources' `admit` becoming the project's `allow_repos` (P3b, `policyRoutingTableRefusal`). If `update`'s publish doesn't pass this gate, the task says so and leaves these two alone.
- Files: `internal/projectpolicy/accounts_own.go`, `internal/projectpolicy/accounts.go`, `internal/localcfg/localcfg.go`, `internal/cli/project_policy_managed.go`, `internal/projectpolicy/accounts_every_repo_test.go` (new), `internal/cli/publish_every_repo_test.go` (new).
- Tests:
  - `TestPublishEveryAccountWithEveryRepoReach`
  - `TestPublishDefaultAndKeyCredentialToo`
  - `TestPublishIgnoresTheAccountsOwnList`
  - `TestEmptyReachLeavesTheAccountOffTheProfile`
  - `TestManagedRepublishAcceptsTheDerivedReach`
  - `TestManagedRepublishRefusesAWiderReach`
  - `TestManagedRepublishAdmitsANewAccountWithinAllowRepos`
  - `TestManagedRepublishAdmitsTheDerivedProviderAndChainLists`
  - `TestReleaseBehindDecodesTheDerivedBlock`
- Command: `go test ./internal/projectpolicy/ -run 'TestPublish|TestDeriveOwn|TestEmptyReach|TestReleaseBehind' -count=1 && go test ./internal/cli/ -run 'TestPublish|TestManagedRepublish' -count=1`
- Red step: `TestPublishIgnoresTheAccountsOwnList` fails on main.
- Depends on: none in this plan. Externally, #5557's T3 (`accounts.go`, `localcfg.go`).
- Commit: `feat(policy): publish every account as serving every admitted repository`
- Reviewer tier: opus, with an independent review.

#### A2: the runner's messages stop naming an account's list
- Acceptance: the refusals in `checkProjectJobAccount` and `allowReposSource` (`projectjob.go`), `admitStageAccount` (`agentenv.go`), `accountchoice.go`, `creds_wait.go` and `poolchoice.go` name the project's `allow_repos`, not an account's list (F21). The logic is unchanged.
- Files: `internal/runner/projectjob.go`, `internal/runner/agentenv.go`, `internal/runner/accountchoice.go`, `internal/runner/creds_wait.go`, `internal/runner/poolchoice.go`, `internal/runner/account_messages_test.go` (new).
- Tests: `TestRunnerAccountRefusalNamesAllowRepos`.
- Command: `go test ./internal/runner/ -run 'TestRunnerAccountRefusal' -count=1 && go test ./internal/runner/ -count=1 -timeout 40m`
- Red step: `TestRunnerAccountRefusalNamesAllowRepos` fails on main: the sentence names `allow_data_to`.
- Depends on: none.
- Commit: `fix(runner): account refusals name the project's allow_repos`
- Reviewer tier: standard.

#### A3: the credentials service's message, and U1
- Acceptance:
  - `noAccountServesMessage` (`cascade.go`) no longer names `fugaro accounts allow` (F21).
  - The task reads `pool.go` and `craftsAndPoolSkips` and reports U1. If they apply an account's own list, they switch to the published reach.
- Files: `internal/credsvc/cascade.go`, `internal/credsvc/pool.go` (only if U1 finds a list read there), `internal/credsvc/account_message_test.go` (new).
- Tests: `TestNoAccountServesNamesNoRemovedCommand`.
- Command: `go test ./internal/credsvc/ -count=1`
- Red step: `TestNoAccountServesNamesNoRemovedCommand` fails on main.
- Depends on: none.
- Commit: `fix(credsvc): the no-account message names no removed command`
- Reviewer tier: opus (credentials service).

#### A4a: the local account gates open
- Acceptance:
  - `ClaudeAccount.AllowsData` is true for every repository, and `AllowedClaudeAccounts` returns every declared account.
  - `ProjectSecretReaches` makes the claude-oauth names reach every repository (D4203), and nothing else changes.
  - `craftMemberAdmits` admits every OAuth account.
  - A written list is read and ignored, never refused (F11).
- Files: `internal/config/claude_accounts.go`, `internal/config/project_secrets.go`, `internal/config/pins.go`, `internal/config/account_open_test.go` (new).
- Tests:
  - `TestAccountAllowsEveryRepo`
  - `TestDefaultAccountReachesEveryRepo`
  - `TestOtherProjectSecretsKeepTheirLists`
  - `TestCraftMemberAdmitsEveryAccount`
  - `TestWrittenAccountListIsIgnored`
- Command: `go test ./internal/config/ -run 'TestAccount|TestDefaultAccount|TestOtherProjectSecrets|TestCraftMember|TestWrittenAccountList|TestProjectSecret' -count=1`
- Red step: `TestAccountAllowsEveryRepo` fails on main.
- Depends on: none.
- Commit: `feat(config): every Claude account serves every repository`
- Reviewer tier: opus.

#### A4b: the CLI's messages stop naming the removed commands
- Acceptance: `internal/cli/workspace.go` and `settings_set.go` no longer name `accounts allow` or `deny`, nor ask for an account's list (F21). `checkProjectJobAccountCovers`' refusal (`project_job.go`) names enrolling the repository, or an `allow_repos` pattern with a literal owner (F20), instead of an account's list.
- Files: `internal/cli/workspace.go`, `internal/cli/settings_set.go`, `internal/cli/project_job.go`, `internal/cli/account_messages_test.go` (new).
- Tests: `TestCLIMessagesNameNoRemovedCommand`, `TestStageAccountNeedsNoList`.
- Command: `go test ./internal/cli/ -run 'TestCLIMessagesNameNoRemoved|TestStageAccount|TestWorkspace' -count=1`
- Red step: `TestCLIMessagesNameNoRemovedCommand` fails on main.
- Depends on: none.
- Commit: `fix(cli): messages stop naming accounts allow`
- Reviewer tier: standard.

#### A5: token copies and key credentials need no list
- Acceptance:
  - `projectSecretContainers` makes a container for every declared account, the default one included. `projectAccountMount` never refuses for a missing list (F4).
  - `projectScopeName`, `projectWideAccepted` and `claudeOAuthAccountAllowed` accept every account and key credential. `projectSecretAllowed` shows "any repository".
  - `providerKeyProjectBoundRefusal` goes, with its call sites.
  - `ProjectSecretCandidateFromNode` (`internal/infra/spec.go`) makes the claude-oauth names a project-wide candidate with no list (round 2).
- Files: `internal/infra/tfvars.go`, `internal/infra/projectjobs.go`, `internal/infra/spec.go`, `internal/cli/secrets.go`, `internal/cli/creds.go`, `internal/cli/accounts_add.go`, `internal/cli/token_copies_test.go` (new).
- Tests:
  - `TestContainerForEveryAccount`
  - `TestProjectWideAcceptsAnAccountWithNoList`
  - `TestKeyCredentialStoresWithNoList`
  - `TestUpdateConvergesAProfileNamingAnUnlistedAccount`
  - `TestDefaultTokenIsACandidateWithNoList`
- Command: `go test ./internal/infra/ -run 'TestContainer|TestProjectSecretContainers|TestProjectAccountMount|TestDefaultToken|TestProjectSecretCandidate' -count=1 && go test ./internal/cli/ -run 'TestProjectWide|TestKeyCredential|TestUpdateConvergesAProfile|TestSecrets' -count=1`
- Red step: `TestContainerForEveryAccount` fails on main.
- Depends on: none in this plan. Externally, #5557's T3 and T8 (`projectjobs.go`, `tfvars.go`).
- Commit: `feat(secrets): an account's token is stored project-wide with no list`
- Reviewer tier: opus, with an independent review.

#### A6: the routing migration needs no list
- Acceptance: `routing.Migrate`'s `Account.allowsData`, `providerAllows` and `firstReaching` admit every repository, the default account included. The migration writes no `admit` list, and `update_routing_migrate.go` stops passing lists. So the migration can't re-add what M3 strips.
- Files: `internal/routing/migrate.go`, `internal/cli/update_routing_migrate.go`, `internal/routing/migrate_open_test.go` (new).
- Tests: `TestMigrateAccountsServeEveryRepo`, `TestMigrateDefaultAccountConsents`.
- Command: `go test ./internal/routing/ -run 'TestMigrate' -count=1 && go test ./internal/cli/ -run 'Routing' -count=1`
- Red step: `TestMigrateDefaultAccountConsents` fails on main.
- Depends on: none.
- Commit: `feat(routing): the migration reads no account or provider list`
- Reviewer tier: standard.

### Slice B: `provider-reach`

#### P1: every provider serves every admitted repository
- Acceptance:
  - `ModelProvider.AllowsData` is true, and a written list is read and ignored (F11).
  - D1b goes in this release's readers: `AllowDataToWritten`'s checks in `CheckRouting`, `RoutingClaudeFor` and the node's `validRouting` (D4208).
  - `validProviders` drops the null-list refusal.
  - `providerRepoAllowed` keeps only the `allow_repos` check.
  - For older binaries, the writer publishes every provider with `allow_data_to: ["*"]` in the node (`policyProviders`), never `[]` or null (F19). The job env (`runner.ProvidersFor`) already writes `[repo]`, which older runners accept; it keeps doing so for every provider.
  - `OpenProviders` and its siblings stay until D1.
- Files: `internal/config/providers.go`, `internal/config/routing.go`, `internal/projectpolicy/policy.go`, `internal/credsvc/forward.go`, `internal/runner/providers.go`, `internal/cli/project_cmd.go`, `internal/config/provider_open_test.go` (new), `internal/credsvc/forward_allow_repos_test.go` (new), `internal/projectpolicy/provider_release_behind_test.go` (new).
- Tests:
  - `TestProviderAllowsEveryRepo`
  - `TestRoutingClaudeNeedsNoList`
  - `TestPublishedProviderListIsStar`
  - `TestReleaseBehindPassesD1bOnThePublishedNode`
  - `TestForwardStillGatesAllowRepos`
- Command: `go test ./internal/config/ ./internal/runner/ -run 'TestProvider|TestRouting|TestPublishedProvider' -count=1 && go test ./internal/projectpolicy/ -count=1 && go test ./internal/credsvc/ -run 'TestForward|TestProviderRepoAllowed' -count=1`
- Red step: `TestRoutingClaudeNeedsNoList` fails on main with "allow_data_to is not written".
- Depends on: none.
- Commit: `feat(providers): every provider serves every admitted repository`
- Reviewer tier: opus, with an independent review (data egress).

#### P3a: a chain source is gated by the project's allow_repos
- Acceptance:
  - In `planSource` (`internal/credsvc/chain.go`), `sourceAdmits` decides with `AdmitRepo(shared.AllowRepos, canonical)` and ignores `Source.Admit` (F18). `serveVertex` (`vertex.go`) already calls `runRepoAdmission`, so its `sourceAdmits` call is simply dropped.
  - A chain source still refuses a repository outside `allow_repos`.
  - `infra.ChainSourceServes`, `diagnoseagent`'s chain check and `localcfg/routing.go`'s `Admit` check ignore the list (D4209).
- Files: `internal/credsvc/chain.go`, `internal/credsvc/vertex.go`, `internal/infra/chain_spec.go`, `internal/diagnoseagent/creds.go`, `internal/localcfg/routing.go`, `internal/credsvc/chain_admission_test.go` (new), `internal/infra/chain_spec_admit_test.go` (new).
- Tests: `TestChainSourceGatedByAllowRepos`, `TestChainSourceRefusesOutsideAllowRepos`, `TestChainSourceServesEveryAdmittedRepo`, and `TestChainSourceServesIgnoresAdmit` (infra, new, in `internal/infra/chain_spec_admit_test.go`).
- Command: `go test ./internal/credsvc/ -run 'TestChainSource|TestPlanSource|TestVertex' -count=1 && go test ./internal/infra/ -run 'TestChainSource' -count=1 && go test ./internal/diagnoseagent/ ./internal/localcfg/ -count=1`
- Red step: `TestChainSourceServesEveryAdmittedRepo` fails on main for a source whose `admit` omits the repository.
- Depends on: none.
- Commit: `feat(credsvc): a chain source is gated by the project's allow_repos`
- Reviewer tier: opus, with an independent review (credentials service).

#### P3b: chain sources are written for older readers
- Acceptance:
  - `models add` no longer copies a provider's list into a chain source, and no longer splices `allow_data_to: "*"` into a route.
  - `modelRoutingForPublish` publishes the `admit` of every anthropic, provider and vertex chain source as the project's `allow_repos` entries (pool and launcher-pool sources take none, RT2), so an older credentials service gates by the project's admission (F18).
- Files: `internal/cli/models_add.go`, `internal/cli/init_policy_publish.go`, `internal/cli/models_add_test.go`, `internal/cli/chain_publish_test.go` (new).
- Tests: `TestModelsAddWritesNoList`, `TestPublishedChainAdmitIsAllowRepos`.
- Command: `go test ./internal/cli/ -run 'TestModelsAdd|TestPublishedChainAdmit|TestPolicyPublish' -count=1`
- Red step: `TestPublishedChainAdmitIsAllowRepos` fails on main.
- Depends on: none.
- Commit: `feat(routing): chain sources are published with the project's admission`
- Reviewer tier: standard.

#### D1: the warnings and checks that named a list go
- Acceptance:
  - Doctor's `provider-open-to-every-repository`, `account-reach` and `pool-member-unadmitted` checks go, and `projectAccountJobs` stops citing a list.
  - `noteOpenProviders` goes, as do validate's open-provider warnings and its D1b hint.
  - `OpenProviders`, `OpenToEveryRepo` and `OpenToEveryRepoReason` are deleted.
  - `project_cmd.go`'s `accountText` and `accountReachSets` stop showing a list (F21).
  - The `allow-data-to` status row keeps its id and says, as info, `every Claude account and provider serves <repo>` (D4211).
  - `models ls --json` always writes `allow_data_to: ["*"]` and `open_to_every_repo: true`.
- Files: `internal/cli/doctor.go`, `internal/cli/doctor_render.go`, `internal/cli/init.go`, `internal/cli/validate.go`, `internal/cli/project_status.go`, `internal/cli/models_ls.go`, `internal/cli/project_cmd.go`, `internal/config/providers.go`, `internal/cli/list_warnings_gone_test.go` (new).
- Tests:
  - `TestDoctorHasNoListChecks`
  - `TestUpdatePrintsNoOpenProviderNote`
  - `TestReposStatusAllowDataToIsInfo`
  - `TestModelsLsRouteIsOpen`
  - the existing `TestModelsLs*` and schema tests.
- Command: `go test ./internal/cli/ -run 'TestDoctor|TestUpdatePrintsNoOpen|TestReposStatus|TestModelsLs|TestValidate' -count=1 && go test ./internal/config/ -count=1`
- Red step: `TestDoctorHasNoListChecks` fails on main.
- Depends on: P1 (both write `providers.go` and `project_cmd.go`), A4a (the gates the checks read).
- Commit: `chore(cli): drop the warnings and checks about credential lists`
- Reviewer tier: standard.

### Slice C: `commands-and-migration`

#### M2: only the owner's terminal declares an account on a managed project
- Acceptance: in an agent session on a managed project, `accounts add` and storing an account's token are refused: `an agent session can't add a Claude account here: run fugaro accounts add <name> in your own terminal` (D4205).
- Files: `internal/cli/accounts_managed.go`, `internal/cli/accounts_managed_owner_test.go` (new).
- Tests: `TestAgentSessionCannotAddAnAccount`, `TestOwnerTerminalAddsAnAccount`, `TestEveryCommandRunsWithClosedStdin`.
- Command: `go test ./internal/cli/ -run 'TestAgentSessionCannotAdd|TestOwnerTerminalAdds|TestAccountsAdd|TestEveryCommandRunsWithClosedStdin' -count=1`
- Red step: `TestAgentSessionCannotAddAnAccount` fails on main: a bounded account is accepted.
- Depends on: none.
- Commit: `feat(accounts): an agent session can't add an account on a managed project`
- Reviewer tier: opus (managed fence).

#### M3: update strips the lists, and the release says what changed
- Acceptance:
  - A new `update` step deletes these from this machine's config, with one line: `removed N credential lists: every account, provider and chain source serves every admitted repository`:
    - `claude_accounts.*.allow_data_to`;
    - `providers.*.allow_data_to`;
    - `project_secrets.claude-oauth-token.allow_data_to`;
    - chain sources' `admit` lists.
  - It never touches another secret's list (D4210).
  - An installation at 0.41.x converges in one `update`: the published node then carries every account's derived reach, `["*"]` for providers, and `allow_repos` as every chain source's `admit`.
  - The next release's notes carry a `### For operators` section:
    - run `fugaro update`;
    - every account and provider now serves every admitted repository;
    - an `allow_repos` entry with a wildcard owner gives accounts no reach (F20);
    - a teammate still on 0.41.x who republishes narrows the node back to their own lists until the next `update` on this release.
- Files: `internal/cli/update_strip_lists.go` (new), `internal/cli/init_stages.go`, `internal/cli/update_strip_lists_test.go` (new), the next release's notes under `docs/releases/`.
- Tests:
  - `TestUpdateStripsCredentialLists`
  - `TestUpdateKeepsOtherSecretLists`
  - `TestUpdateStripIsIdempotent`
  - `TestUpdateConvergesTheNodeInOneRun`
  - `TestAgentUpdateOnAManagedProjectConverges`
  - `TestUpdateLeavesARunInFlightRunning`
- Command: `go test ./internal/cli/ -run 'TestUpdateStrip|TestUpdateKeepsOtherSecretLists|TestUpdateConvergesTheNode|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestUpdateStripsCredentialLists` fails on main.
- Depends on: every local reader must ignore a list before `update` removes it, and the publish must already write the new lists:
  - A4a, P1, P3a and A6 (the readers);
  - A1 and P3b (the publish's drift check, `init_policy_publish.go`, republishes what A1 and P3b derive);
  - A5 (round 2: without it, the token copies still need a list, and `projectAccountMount` refuses `update` once the lists are stripped).
- Commit: `feat(update): remove per-credential repository lists from the local config`
- Reviewer tier: standard.

#### M1a: the commands and flags that wrote the lists go
- Acceptance:
  - `fugaro accounts allow` and `deny` are removed: `accounts_allow.go`, their registration, `root.go`'s managed-exempt entries and `report_exempt.go`.
  - `accounts add --repos` and `models provider set --allow-data-to` are removed.
  - `accounts_add_converge.go`, `accounts_rm.go` and `accounts_pool.go` stop showing a list.
  - `scripts/live-checks/lib/fugaro-surface.tsv` drops the lines.
- Files: `internal/cli/accounts.go`, `internal/cli/accounts_allow.go` (deleted), `internal/cli/accounts_add.go`, `internal/cli/accounts_add_converge.go`, `internal/cli/accounts_rm.go`, `internal/cli/accounts_pool.go`, `internal/cli/accounts_switch.go`, `internal/cli/models_provider.go`, `internal/cli/root.go`, `internal/cli/report_exempt.go`, `scripts/live-checks/lib/fugaro-surface.tsv`, and the removed commands' tests.
- Tests: `TestAccountsAllowIsGone`, `TestAccountsAddHasNoRepos`, `TestModelsProviderSetHasNoAllowDataTo`, `TestEveryCommandRunsWithClosedStdin`, and `scripts/live_check_surface_test.go`.
- Command: `go test ./internal/cli/ -run 'TestAccounts|TestModelsProvider|TestEveryCommandRunsWithClosedStdin' -count=1 && go test ./scripts/ -count=1`
- Red step: `TestAccountsAllowIsGone` fails on main.
- Depends on: A5 (`accounts_add.go`), D1 (doctor's checks used `accountsAllowCommand`).
- Commit: `feat(accounts): retire accounts allow, accounts deny and --repos`
- Reviewer tier: standard. It touches about ten files, mostly deletions.

#### M1b: secrets and settings stop writing a credential's list
- Acceptance:
  - `secrets allow`, `secrets deny` and `secrets set --allow-data-to` refuse `claude-oauth-token`: `claude-oauth-token serves every admitted repository; it takes no list`. Other names work as before (D4210).
  - The settings registry marks `claude_accounts.*.allow_data_to` and `providers.*.allow_data_to` retired (`RetiredWhy`), and `schemas/settings.schema.json` is regenerated.
  - D4205's fence on tokens (round 2): in an agent session on a managed project, `secrets set` and the init secrets step (`initsecrets.go`) refuse to store a `claude-oauth-token[-<n>]` value, with the line M2 uses. Until now the account's list bounded that store.
- Files: `internal/cli/secrets_allow.go`, `internal/cli/secrets.go`, `internal/cli/initsecrets.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/secrets_allow_test.go`, `internal/settings/registry_test.go`.
- Tests: `TestSecretsAllowRefusesTheDefaultAccount`, `TestSecretsAllowKeepsOtherNames`, `TestSecretsSetRefusesTheDefaultAccountList`, `TestAgentSessionCannotStoreAnAccountToken`, and the schema tests.
- Command: `go test ./internal/cli/ -run 'TestSecretsAllow|TestSecretsSet|TestAgentSessionCannotStore|TestInitSecrets' -count=1 && go test ./internal/settings/ ./schemas/ -count=1`
- Red step: `TestSecretsAllowRefusesTheDefaultAccount` fails on main.
- Depends on: A5 (both write `secrets.go`).
- Commit: `feat(secrets): the default account's token takes no list`
- Reviewer tier: opus (the managed fence).

### Slice D: `surfaces`

#### S1: docs and the subscription terms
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
- Tests: `go test ./plugin/...`, `TestSkillsNamePaidFlagsThatExist`, `TestCliReference*`, the Docs tests.
- Command: `go test ./plugin/... ./ee/plugincheck/ -count=1 && go test ./internal/cli/ -run Docs -count=1 && go test ./internal/clidoc/... -count=1 && (cd website && npm run check)`
- Red step: `TestSetupSkillLinksMultiModelAndStatesEnforce` fails once M1a has removed `--allow-data-to`.
- Depends on: M1a.
- Commit: `docs(plugin): skills state that credentials carry no repository list`
- Reviewer tier: opus (plugin skills).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | A1, A2, A3, A4a, A4b, A5, A6, P1, P3a, P3b, M2 |
| 2 | D1, M1b, M3 |
| 3 | M1a |
| 4 | S1, S2 |

Critical path: four levels. `fugaro plan graph` names A4a → D1 → M1a → S1; P1 → D1 and A5 → M1a are as long. A1 and A5 also wait for #5557's T3 and T8 to merge.

### The dependencies the plan broke and kept

- Round 1's amendment of D4206 removed the contract task: with no new published shape, A2, A3 and A4b have no interface to wait for and run at level 1.
- No edge was broken; the decoupling pass is on. Every kept edge is behaviour or a shared file:
  - **Behaviour:**
    - M3 needs A4a, P1, P3a and A6, the readers;
    - M3 needs A1 and P3b, the publish, and A5, the token copies;
    - D1 needs A4a.
  - **A shared file:**
    - D1 needs P1 (`providers.go`, `project_cmd.go`);
    - M1a needs A5 (`accounts_add.go`) and D1 (`accountsAllowCommand`);
    - M1b needs A5 (`secrets.go`);
    - S1 and S2 need M1a, and S1 needs M3.

### Shared files

| File | Level 1 | Level 2 | Level 3 | Level 4 |
| --- | --- | --- | --- | --- |
| `internal/projectpolicy/accounts_own.go`, `accounts.go`, `internal/localcfg/localcfg.go`, `internal/cli/project_policy_managed.go` | A1 | | | |
| `internal/runner/projectjob.go`, `agentenv.go`, `accountchoice.go`, `creds_wait.go`, `poolchoice.go` | A2 | | | |
| `internal/credsvc/cascade.go` | A3 | | | |
| `internal/config/claude_accounts.go`, `project_secrets.go`, `pins.go` | A4a | | | |
| `internal/cli/workspace.go`, `settings_set.go`, `project_job.go` | A4b | | | |
| `internal/infra/tfvars.go`, `projectjobs.go`, `spec.go`, `internal/cli/creds.go` | A5 | | | |
| `internal/cli/secrets.go` | A5 | M1b | | |
| `internal/cli/accounts_add.go` | A5 | | M1a | |
| `internal/routing/migrate.go`, `internal/cli/update_routing_migrate.go` | A6 | | | |
| `internal/config/providers.go`, `internal/cli/project_cmd.go` | P1 | D1 | | |
| `internal/config/routing.go`, `internal/projectpolicy/policy.go`, `internal/credsvc/forward.go`, `internal/runner/providers.go` | P1 | | | |
| `internal/credsvc/chain.go`, `vertex.go`, `internal/infra/chain_spec.go`, `internal/diagnoseagent/creds.go`, `internal/localcfg/routing.go` | P3a | | | |
| `internal/cli/models_add.go`, `init_policy_publish.go` | P3b | | | |
| `internal/cli/accounts_managed.go` | M2 | | | |
| `internal/cli/doctor.go`, `doctor_render.go`, `init.go`, `validate.go`, `project_status.go`, `models_ls.go` | | D1 | | |
| `internal/cli/secrets_allow.go`, `initsecrets.go`, `internal/settings/registry.go`, `schemas/settings.schema.json` | | M1b | | |
| `internal/cli/update_strip_lists.go`, `init_stages.go`, `docs/releases/` | | M3 | | |
| `internal/cli/accounts.go`, `accounts_*.go` (rest), `models_provider.go`, `root.go`, `report_exempt.go`, `scripts/live-checks/lib/fugaro-surface.tsv` | | | M1a | |
| `SECURITY.md`, `README.md`, `docs/*.md` (F16), `docs/licensing/subscription-terms.md`, `internal/diagnoseagent/guide.md`, `website/content/security.md`, `website/content/subscription-terms.md` | | | | S1 |
| `plugin/skills/**`, `plugin/setup_skill_test.go`, `website/content/cli-reference.md` | | | | S2 |

No level holds two writers of one file.

### Contract changes anticipated

None.

## Checks

- **Check 1230 (owner-run, after the release and `fugaro update`).**
  - `update` runs once with no refusal and prints the strip line.
  - `grep -n allow_data_to` on the local config finds only other secrets' entries.
  - A new account added with `fugaro accounts add <name>` (no `--repos`) serves `fugaro run --repo <any admitted repo> --token <name>`.
  - A provider with no list serves a routed run, and a chain source serves a repository its old `admit` omitted.
  - A teammate's 0.41.x CLI still reads the policy.

Checks 1231–1239 are reserved and unused.

## After-deploy steps

M3's `### For operators` section.
