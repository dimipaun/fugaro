# Reconciliation: retire allow_data_to

Checked against `main` at `5150dbd73f`, 2026-12-14. Amended after review rounds 1–3, the same day. Where this disagrees with `spec.md`, this wins.

## Capability map

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `account-reach` | Every Claude account (named, default, key credential) serves every repository the project admits: the local gates, the published derived list (D4206), the messages that named a list, and the token copies a profile's jobs need | none |
| `provider-reach` | Every model provider and every chain source serves every admitted repository; D1b and the "open provider" warnings go | none |
| `commands-and-migration` | The commands and flags that wrote the lists go, `update` strips the keys from the local config, and the managed fence changes | `account-reach`, `provider-reach` |
| `surfaces` | Docs, skills, schemas' prose, the settings registry and the live-check surface. The console's dead branches are a follow-up | `commands-and-migration` |

**Cross-plan edge.** `enrolment-after-0-41-0` (PR #5557) T3 removes the publish-side subset rule and deletes `DeriveAccounts` (`internal/projectpolicy/accounts.go`, `internal/localcfg/localcfg.go`), and its T8 edits `internal/infra/tfvars.go`. This plan's A1 and A5 edit those files, so they start after #5557's T3 and T8 merge.

## Assumptions

- A1. "Every repository the project admits" is the project's `allow_repos`, checked as it is today. A credential never reaches past it.
- A2. A project secret that is not a credential of the model path keeps its list (D4210): a database password, `bitbucket-token`, and every `workflow_secrets` entry.
- A3. The Anthropic API key (`anthropic-api-key--project`) and the provider key already reach every repository (the D2 sweep, `ProviderKeySecret`), so they need nothing.

## Findings

### account-reach

- **F1 (Exists).** Today an absent or empty account list means **nobody**, everywhere:
  - the local gates: `config.ClaudeAccount.AllowsData` and `AllowedClaudeAccounts` (`internal/config/claude_accounts.go`), `craftMemberAdmits` (`pins.go`), and `settingsStageAccountRule` (`internal/cli/settings_set.go`);
  - the launch gate `claudeAccountMembership` (`run.go`) and `internal/diagnoseagent/creds.go`;
  - the default account through `ProjectSecretReaches` (`internal/config/project_secrets.go`), because `ProjectScopeByDefault` excludes the claude-oauth namespace.
- **F2 (Rule).** The published block can't say "every repository":
  - `validReachPattern` (`internal/projectpolicy/accounts.go`) refuses `*` at every version.
  - `validAccounts` refuses an empty list on the write side.
  - `accountOf` reads an entry with no member as nil, which admits nobody.
  - `DeriveOwnAccountsAdmitting` (`accounts_own.go`) leaves an account with an empty reach out of the block, and `validProfileAccounts`, which runs on every `Decode`, then refuses a profile naming it.

  The readers themselves already accept `*`: `projectpolicy.MatchRepo` returns true for a bare `"*"` (`match.go`), and every reader goes through `AdmitRepo`. Only decoding blocks it. A shipped reader's `validAccounts` refuses `*` whatever the version, so publishing it breaks every older binary (round 1). D4206 therefore publishes a derived list instead.
- **F3 (Exists).** The published reach has readers in two separately deployed binaries.
  - **Runner** (`internal/runner`):
    - `checkProjectJobAccount` (`projectjob.go`) halts the run;
    - `accountAdmitsRepo` (`poolchoice.go`) skips the member;
    - `stageAccountCandidates` (`accountchoice.go`) leaves the account out;
    - `admitStageAccount` (`agentenv.go`) passes when the entry is missing and halts when the repository is outside the reach.
  - **Credentials service** (`internal/credsvc`):
    - `admittedAccounts` (`cascade.go`) filters Tier A;
    - `pairReview` (`review.go`);
    - `Shared` (`workspace.go`).
  - **CLI:** `checkProjectJobAccountCovers` (`internal/cli/project_job.go`) is the launch's own check.
- **F4 (Gap).** A profile's token copies depend on the list.
  - `projectSecretContainers` (`internal/infra/tfvars.go`) makes a `claude-oauth-token[-<n>]` container only for an account with a non-empty list.
  - `projectAccountMount` (`projectjobs.go`) then refuses `update` for a profile naming an account with no container.
  - `ProjectSecretCandidateFromNode` (`spec.go`) makes the project copy a candidate only through `AllowsData`.
  - `projectScopeName`, `projectWideAccepted` and `claudeOAuthAccountAllowed` (`internal/cli/secrets.go`) refuse to store a token or key credential project-wide without a list.
  - `providerKeyProjectBoundRefusal` (`creds.go`) refuses an OpenRouter key credential whose provider is open.
- **F5 (Gap).** The routing migration (`internal/routing/migrate.go`: `Account.allowsData` and `providerAllows`; fed by `update_routing_migrate.go`) has its own matcher and passes the default account no consent at all.
- **F6 (Rule).** `project_policy_managed.go`'s `policyAccountsRefusal` refuses an agent session's republish that widens an account's reach. The v16 marker widens every account once.

### provider-reach

- **F7 (Exists).** Every provider gate goes through `config.ModelProvider.AllowsData` (`internal/config/providers.go`). Absent already means every repository there, in every release. The readers outside it are:
  - `providerRepoAllowed` (`internal/credsvc/forward.go`), which also ANDs the project's `allow_repos`;
  - `CheckProviderPolicy` and `NeedsAnthropicKey` (`providers.go`);
  - `craftMemberAdmits`;
  - `copyProviderKeys` (`update_keys.go`);
  - `run_attach.go`, `claude_gate.go`, `secrets.go`, `infra/spec.go`;
  - `ee/ab/admit.go`'s `providerReason`.
- **F8 (Rule).** D1b: a Claude model routed through a provider needs the provider's list written (`AllowDataToWritten`, `internal/config/routing.go`). This is checked by:
  - `CheckRouting` and `RoutingClaudeFor`;
  - `validate.go`;
  - the node's `validRouting` (`internal/projectpolicy/policy.go`).

  It doesn't follow from `AllowsData`, so it goes by itself (D4208).
- **F9 (Gap).** The `model_routing` chain's sources carry their own exact-match `admit` lists:
  - `routing.Source.Admit` (`internal/routing/table.go`);
  - read by `infra.ChainSourceServes` (`chain_spec.go`) and `diagnoseagent/creds.go`;
  - filled by `models add`, which copies the provider's list (`models_add.go`).

  Copying `["*"]` into an exact-match list would admit nobody (D4209).
- **F10 (Exists).** The "open provider" warnings come from `doctorOpenProvidersCheck` (`doctor.go`, with its id in `doctor_render.go`), `noteOpenProviders` (`init.go`), `validate.go` and the `allow-data-to` status row (`project_status.go`). They all ask `OpenProviders` / `OpenToEveryRepo` / `OpenToEveryRepoReason`.
- **F11 (Rule).** The strict decoders refuse an unknown member: `ModelProvider.UnmarshalYAML`, `decodeProviders` and `ProvidersFromEnv` for providers, and `accountCarrier` for accounts. So the struct fields stay, read and ignored, until `update` has stripped the keys from every local config. Removing the fields is a later release.

### commands-and-migration

- **F12 (Exists).** The writers:
  - `fugaro accounts allow` and `deny` (`accounts_allow.go`, registered in `accounts.go`, `root.go`'s managed-exempt list and `report_exempt.go`);
  - `accounts add --repos` (`accounts_add.go`, `accounts_add_converge.go`);
  - `models provider set --allow-data-to` (`models_provider.go`);
  - `models add`'s splice of `allow_data_to: "*"`;
  - `secrets allow` and `secrets set --allow-data-to` accept `claude-oauth-token` (`secrets_allow.go`, `secrets.go`).

  `scripts/live-checks/lib/fugaro-surface.tsv` lists the commands, and `scripts/live_check_surface_test.go` pins it.
- **F13 (Gap).** The managed fence (`accounts_managed.go`: `accountsAddRules`, `accountsAddRefusal`, `accountsAddTokenConfirmation`) admits an agent session's account only because the account is bounded to the checkout. D4205 replaces that with a refusal.
- **F14 (Exists).** Display surfaces that name the lists:
  - `accounts_rm.go` and `accounts_pool.go`;
  - doctor's `account-reach` and `pool-member-unadmitted` checks;
  - `projectAccountJobs`;
  - `project_cmd.go`'s `accountText` and `accountReachSets`;
  - the settings registry rows `claude_accounts.*.allow_data_to` and `providers.*.allow_data_to` (`internal/settings/registry.go`). Their "nobody" default is wrong today for providers.

### surfaces

- **F15 (Rule).** Wire formats:
  - `models ls --json` (v1) requires the route's `allow_data_to` and `open_to_every_repo`, and the console requires them too (`console/src/shared/schema.ts`).
  - `project repos status --json`'s `allow-data-to` row id is a stable contract (`console/docs/json-contract.md`).

  D4211 keeps both, with constant values. The settings schema retires the two rows through `RetiredWhy`, with no bump.
- **F16 (Exists).** Docs pinned by tests:
  - `SECURITY.md`, `docs/project-claude-accounts.md`, `docs/multi-model.md`, `docs/project-layer.md` and `docs/gcp-live-checklist.md` (pinned by `docs_project_named_oauth_tokens_test.go`, `docs_mixed_credentials_test.go`, `docs_project_layer_test.go` and `docs_project_centric_test.go`);
  - `README.md`, `docs/troubleshooting-for-agents.md` (mirrored in `internal/diagnoseagent/guide.md`) and `docs/dogfooding.md`;
  - the plugin's `setup` skill and its `decisions.md` and `managed.md`, and the `working` skill's `repos.md` and `diagnose.md`, with `plugin/setup_skill_test.go` pinning `--allow-data-to`;
  - `website/content/cli-reference.md` and `security.md`, which are generated.
- **F18 (Gap, review 1).** In the credentials service's chain path, the only repository gate is a chain source's own `admit` list: `sourceAdmits` (`internal/credsvc/chain.go`), called from `planSource`'s arms and from `vertex.go`. Removing the list without a replacement would make every chain source refuse every repository, or admit every one. So new readers gate a chain source by the project's `allow_repos` (`AdmitRepo(shared.AllowRepos, canonical)`), while the writer keeps publishing `admit` as the project's `allow_repos` entries for older readers (`modelRoutingForPublish`, `internal/cli/init_policy_publish.go`).
- **F19 (Rule, review 1).** With no version bump, older binaries still run D1b. The writer keeps publishing a provider's `allow_data_to` as `["*"]`, never `[]` or null, in the node (`policyProviders`). The job env (`runner.ProvidersFor`) already writes `[repo]`, which older runners accept. New readers ignore it.
- **F20 (Gap).** The limit of the derived list (`everyRepoReach`, `accounts_own.go`): an `allow_repos` entry whose provider or owner is a wildcard qualifies no reach. Such a project's accounts reach its enrolled repositories and its literal-owner patterns only, and the derivation warns once per entry. The release notes say so.
- **F21 (Exists, review 1).** Messages that name a list or the removed commands:
  - the credentials service's `noAccountServesMessage` (`cascade.go`);
  - the runner's `checkProjectJobAccount` refusal and `allowReposSource` (`projectjob.go`), `creds_wait.go` and `poolchoice.go`;
  - `internal/cli/workspace.go`, `settings_set.go`, `doctor.go` and `project_cmd.go`'s `accountText` and `accountReachSets`;
  - `projectpolicy/accounts.go`.
- **F17 (Rule).** `docs/licensing/subscription-terms.md` §7.4 (the legal text, generated into `website/content/subscription-terms.md`) names "the Core's `allow_data_to` setting". The header records counsel's approval and the owner's later revision of §7.3. No test pins the sentence. Settled by D4212.

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D4200 | Accounts' `allow_data_to` | — (the owner's call, D4196 in #5557) | — | **Retired**, 2026-12-14, owner: every Claude account serves every repository the project admits |
| D4201 | A warning for an account that serves everything? | No | Warn | **No**, 2026-12-14, owner (D4197 in #5557) |
| D4202 | Providers' `allow_data_to` | — (the owner's call, D4198 in #5557) | — | **Retired**, 2026-12-14, owner; the "open provider" warnings go |
| D4203 | The default account (`project_secrets.claude-oauth-token`)? | Same rule | Keep its list | **Same rule**, 2026-12-14, owner: as recommended |
| D4204 | Key credentials (`--type anthropic\|openrouter`)? | Same as providers | Keep their lists | **Same as providers**, 2026-12-14, owner: as recommended |
| D4205 | The managed fence with no list (F13; round 2: also `secrets set` and `initsecrets`, where the list was the only bound on storing a token) | Only the owner's terminal declares or stores an account; an agent session is refused with the line to run | Agents may declare | **Owner's terminal only**, 2026-12-14, owner: as recommended |
| D4206 | How the published policy says "every repository" (F2, F3) | A derived list (`everyRepoReach`), no bump | A new marker, policy v16 | **New marker, v16**, 2026-12-14, owner. *Not the recommendation.* **Amended after review, 2026-12-14, owner: derived list, no bump** (the recommendation). Round 1 found the break wider than runs in flight: unrebuilt job images halt at bootstrap, and an older workspace credentials service refuses the node. Every declared account is published with `everyRepoReach`'s list (F20) |
| D4207 | v16 against the in-flight rule | Two releases: readers learn the marker first | One release with update holding the write; or one release accepting the break | **One release, accept the break**, 2026-12-14, owner. *Not the recommendation.* **Moot after D4206's amendment:** no bump, no break, and the in-flight rule holds unchanged |
| D4208 | D1b (F8) | Drop it: `routing.claude` is itself the choice | Keep an explicit opt-in | **Drop it**, 2026-12-14, owner: as recommended |
| D4209 | Chain sources' `admit` lists (F9) | Retire them too | Keep them | **Retire them**, 2026-12-14, owner: as recommended |
| D4210 | Other secrets' lists (A2) | Keep them | Retire them too | **Keep them**, 2026-12-14, owner: as recommended |
| D4212 | The subscription terms' §7.4 (F17) | Revise it in this plan: "…deciding which providers it configures and which repositories may use them, for example through the Core's `allow_repos` setting." The header records the revision, as it did §7.3's | Counsel first; or other wording | **Revise in the plan**, 2026-12-14, owner: as recommended |
| D4211 | Wire formats (F15) | Keep the members with constant values: `["*"]` and `true`, and the status row as info | Remove the members and bump to v2 | **Constant values**, 2026-12-14, owner: as recommended |

Resolutions (one defensible answer each):
- The struct fields stay, read and ignored, for this release (F11).
- The writer keeps publishing lists that older readers read correctly: accounts as `everyRepoReach`'s list, providers as `["*"]` (F19), and chain sources' `admit` as the project's `allow_repos` (F18). This release's readers ignore the provider and chain lists, and the account list already means every admitted repository.
- The block publishes every account the config declares, named, default and key credential. One whose derived reach is empty (nothing enrolled, no qualifying pattern) is left off the published profile and the deployed jobs with a warning, as #5557's T3 does.
- `MatchRepo` and `AdmitRepo` don't change: `allow_repos` and the Bitbucket lists use them too.

## Open tensions and open items

- **Cross-plan edge**: A1 and A5 wait for #5557's T3 and T8.
- **Round 3, probable:** whether an agent session's `update` on a managed project passes `policyPublishVerdict`. If it does, P1's providers change and P3b's `admit` rewrite would be refused (`policyUnjudgedRefusal`, `policyRoutingTableRefusal`). A1 admits exactly those values in the managed gate, and M3 pins `TestAgentUpdateOnAManagedProjectConverges`. The first run confirms the path.
- **Follow-ups, no task:**
  - the console's dead "none" and list branches (`console/src/renderer/screens/projects.ts`);
  - stale messages in `models_use.go`, `ee/ab/admit.go` (`providerReason`), `config/account_aliases.go` and `project_routing.go`;
  - a `docs/status.md` row when the plan merges.

## UNVERIFIED

- **U1.** Whether the credentials service's `pool.go` or `craftsAndPoolSkips` apply account reach to Tier B key credentials outside the cascade, chain and workspace paths. A3's task checks this and reports it.
- **U2.** Moot: no version bump (D4206 as amended). For the record, the runner's refusal of a newer node is `unreadablePolicy` / `policyReadError` (`internal/runner/projectpolicy.go`). `policyImageGate` was removed in #4739.
