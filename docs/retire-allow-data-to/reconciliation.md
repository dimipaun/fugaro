# Reconciliation: retire allow_data_to

Checked against `main` at `5150dbd73f`, 2026-12-14. Where this disagrees with `spec.md`, this wins.

## Capability map

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `account-reach` | Every Claude account (named, default, key credential) serves every repository the project admits: the local gates, the published v16 marker, and every reader of it (CLI, runner, credentials service), plus the token copies a profile's jobs need | none |
| `provider-reach` | Every model provider and every chain source serves every admitted repository; D1b and the "open provider" warnings go | none |
| `commands-and-migration` | The commands and flags that wrote the lists go, `update` strips the keys from the local config, and the managed fence changes | `account-reach`, `provider-reach` |
| `surfaces` | Docs, skills, schemas' prose, the settings registry, the live-check surface and the console's dead branches | `commands-and-migration` |

**Cross-plan edge.** `enrolment-after-0-41-0` (PR #5557) T3 removes the publish-side subset rule and deletes `DeriveAccounts`, in `internal/projectpolicy/accounts.go` and `internal/localcfg/localcfg.go`. This plan's C1 and A1 edit the same files, so they start after #5557's T3 merges.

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

  So "every repository" needs a new published shape (D4206).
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
- **F5 (Gap).** The routing migration (`internal/routing/migrate.go`: `Account.allowsData`, `poolReaches`; fed by `update_routing_migrate.go`) has its own matcher and passes the default account no consent at all.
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
- **F17 (Rule).** `docs/licensing/subscription-terms.md` §7.4 (the legal text, generated into `website/content/subscription-terms.md`) names "the Core's `allow_data_to` setting". The header records counsel's approval and the owner's later revision of §7.3. No test pins the sentence. Settled by D4212.

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D4200 | Accounts' `allow_data_to` | — (the owner's call, D4196 in #5557) | — | **Retired**, 2026-12-14, owner: every Claude account serves every repository the project admits |
| D4201 | A warning for an account that serves everything? | No | Warn | **No**, 2026-12-14, owner (D4197 in #5557) |
| D4202 | Providers' `allow_data_to` | — (the owner's call, D4198 in #5557) | — | **Retired**, 2026-12-14, owner; the "open provider" warnings go |
| D4203 | The default account (`project_secrets.claude-oauth-token`)? | Same rule | Keep its list | **Same rule**, 2026-12-14, owner: as recommended |
| D4204 | Key credentials (`--type anthropic\|openrouter`)? | Same as providers | Keep their lists | **Same as providers**, 2026-12-14, owner: as recommended |
| D4205 | The managed fence with no list (F13) | Only the owner's terminal declares or stores an account; an agent session is refused with the line to run | Agents may declare | **Owner's terminal only**, 2026-12-14, owner: as recommended |
| D4206 | How the published policy says "every repository" (F2, F3) | A derived list (`everyRepoReach`), no bump | A new marker, policy v16 | **New marker, v16**, 2026-12-14, owner. *Not the recommendation.* `accounts.<n>.allow_data_to: ["*"]` means every repository the project admits, from version 16 on. A reader below 16 refuses the node |
| D4207 | v16 against the in-flight rule | Two releases: readers learn the marker first | One release with update holding the write; or one release accepting the break | **One release, accept the break**, 2026-12-14, owner. *Not the recommendation.* A run in flight on an older job image stops at its next policy read. This amends CLAUDE.md's in-flight rule for this release only, and the release notes say so |
| D4208 | D1b (F8) | Drop it: `routing.claude` is itself the choice | Keep an explicit opt-in | **Drop it**, 2026-12-14, owner: as recommended |
| D4209 | Chain sources' `admit` lists (F9) | Retire them too | Keep them | **Retire them**, 2026-12-14, owner: as recommended |
| D4210 | Other secrets' lists (A2) | Keep them | Retire them too | **Keep them**, 2026-12-14, owner: as recommended |
| D4212 | The subscription terms' §7.4 (F17) | Revise it in this plan: "…deciding which providers it configures and which repositories may use them, for example through the Core's `allow_repos` setting." The header records the revision, as it did §7.3's | Counsel first; or other wording | **Revise in the plan**, 2026-12-14, owner: as recommended |
| D4211 | Wire formats (F15) | Keep the members with constant values: `["*"]` and `true`, and the status row as info | Remove the members and bump to v2 | **Constant values**, 2026-12-14, owner: as recommended |

Resolutions (one defensible answer each):
- The struct fields stay, read and ignored, for this release (F11).
- With v16, the writer publishes providers with no `allow_data_to`. A reader below 16 refuses the node anyway (D4207), so nothing is gained by writing `["*"]` for D1b.
- The block publishes every account the config declares, named, default and key credential, as `["*"]`. It never leaves one out, which removes F2's membership refusal.

## Open tensions and open items

- **Cross-plan edge**: C1 and A1 wait for #5557's T3.

## UNVERIFIED

- **U1.** Whether the credentials service's `pool.go` or `craftsAndPoolSkips` apply account reach to Tier B key credentials outside the cascade, chain and workspace paths. A3's task checks this and reports it.
- **U2.** The exact function that refuses a newer node in a job image. `internal/projectpolicy/version.go`'s comments name `policyImageGate`, which isn't a symbol on `main`. C1 finds the gate and pins that a v15 reader refuses a v16 node by name, with the fix line (`brew upgrade`, then `fugaro update`).
