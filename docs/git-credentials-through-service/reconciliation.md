# Reconciliation: every git credential goes through the credentials service

Checked against `main` at `ec21005ee3`, 2026-12-09; amended after review rounds 1 to 3 (through 2026-12-10) and re-checked against `main` at `5621cfa8f2`. Where this document and `spec.md` disagree, this document wins. Decisions D3900–D3929 and Checks 1100–1109 are this spec's block.

## Assumptions

- A1. "Git credentials" are the Fugaro-held Bitbucket access tokens (`bitbucket-token`, the `bitbucket-token--<name>` family), the GitHub App's private key (`github-app-key`) and the Bitbucket read consumer (`bitbucket-read-consumer`). A person's own `gh` or git login is not a Fugaro credential and is out of scope. Model credentials are out of scope.
- A2. "Through the service" means the credentials service (`internal/credsvc`) holds the value in its bundle and either does the act itself (proxy, label, merge, the new act route) or hands out a short-lived token scoped to one repository. A raw upstream value never leaves the service.
- A3. The workspace service (`bundle_workspace.go`) is a credentials service too: a workspace-routed run that gets its git credential from it already complies. The new person routes live on the installation's service only (R10).
- A4. The credentials service is on for every installation (`fugaro update` deploys it everywhere, CLAUDE.md "Cloud side").
- A5. `fugaro creds set`'s writer is the one path that writes a git credential into the bundle; update's copy (D3904) and `secrets set` (R4) call it rather than add a writer.

## What the repository already has

| Spec concept | Already there |
| --- | --- |
| Service holds the git credential | The bundle (`config.CredentialsBundleSecret`) holds `github-app-key`, `bitbucket-token`, `bitbucket-token--<name>` (D2350) and `bitbucket-read-consumer`; the service reads git values from the bundle only (`internal/credsvc/bundle.go`, `bitbucketproxy.go` `bundleTokensOf`) |
| No job mounts the Bitbucket token | Shared project jobs mount none and require the proxy (`internal/infra/projectjobs.go`, D2302); the per-repository module went with UO6 (D3451, `internal/infra/spec.go`) |
| Run gets a short-lived token | GitHub: `MintPath` (`github.go`). Bitbucket: `BitbucketProxyPrefix` (`bitbucketproxy.go`, `internal/gitproxy`) |
| Person read | GitHub: `GitHubReadPath` (`githubread.go`, `VerifyPersonCaller`, `PersonReadTokenPermissions`). Bitbucket: `BitbucketReadPath` (`bitbucket.go`), minted from the read consumer (`bitbucket.MintAccessToken`), reaching the whole workspace |
| Build | `BuildTokenPath` (`buildtoken.go`) for the project build identity: a GitHub read token or a Bitbucket proxy grant |
| Daemon acts | `MergeMintPath`, `LabelPath`, `IssuePath`, for the orchestrator class (`VerifyOrchestrator`) |
| Copying a value into the bundle | `update_keys.go` (KS12: `copyProviderKeys`, `copyRepositoryKeys`): owner-only probe (D3006), marker (D3014), redaction |
| Retiring copies | `update_retire_copies.go` `retireProjectCopies` (IS13/D3325, KS16) |
| In-flight safety | `update_in_flight.go` `inFlightSteps`, `docs/design/update-in-flight.md` |

## Findings

**Bitbucket**

- F1 (Wrong in the spec, amended after review). No job mounts the Bitbucket token today. What `proxy` still decides is **admission**: the node's `bitbucket_token.{proxy, allow_repos}` (`projectpolicy.DeriveBitbucketToken`, from local `project_secrets.bitbucket-token.{proxy, allow_data_to}`), read by `gitproxy.Decide` (`ReasonProxyOff`), the runner (`sharedJobNeedsTheProxy`), `launch_budget.go` and `update_in_flight.go`. `update_proxy_switch.go` turns it on and extends `allow_data_to` to every project Bitbucket repository, unless `proxy: false` was written; `infra/spec.go` refuses a run when the local entry and the node disagree. With it off, a Bitbucket run halts. `update_proxied.go` `refuseTheProxiedDrop` has no caller.
- F2 (Gap). `fugaro image build <entry>`, `fugaro followups` (the person arm), update's catalog guard and lift read the token from Secret Manager with the person's credentials (`catalog_provider.go` `bitbucketProviderEnv`); `openRepoProvider` has a service arm for GitHub and none for Bitbucket. The proxy's REST allow-list (`internal/gitproxy/rules.go`, `CallUser` to `CallCommentList`) has no file-contents read and no branch list, which `bitbucket.Provider.Contents` and these callers need (found in review round 2).
- F3 (Gap, amended after review). The Bitbucket starter pull request of `fugaro project enroll` reads the repository's own or the project-wide token and pushes with it (`project_enroll_starter.go` `enrolStarterToken`). The GitHub starter and GitHub state saves push with the person's own `gh` login (`stateGitHubHost`), which is not a Fugaro credential (A1). No service route lets a person write.
- F4 (Bug, outside this spec). `enrolStarterHosts(token)` passed the token as the provider kind; on Bitbucket the refusal printed it. Fixed separately and merged, #5164 (owner 2026-12-09).
- F5 (Exists, dead path). A Bitbucket state save (`workspace_state.go` `stateBitbucketHost`) is refused today: both callers pass `""`. Its refusal names `secrets set bitbucket-token`. Its destination is the designated repository and folder (`workspace_wiring.go` `workspaceDesignationFor`: the node's `reports_commit` `{repo, dir}`, `projectpolicy.ReportsCommit`, overridable by the local config or `--repo`), which may be outside the inventory.
- F6 (Gap). `doctor --check-bitbucket-token` opens the service's bundle directly and calls Bitbucket with each token (`doctor_brokering.go` `doctorBundleChecks`).
- F7 (Gap, amended after review). `image_survey.go` and `update_jobimages.go` `checkoutJobRepos` open providers from `os.Environ()` and work only with an exported key. `orchestrator_triage.go` does too, but it is the orchestrator daemon (`orchestratorIdentity`, the merge mint installed): it is the orchestrator class, not a person.
- F8 (Exists). The person read route and the Bitbucket label route (`labelroute_bitbucket.go`) both mint from the read consumer, a second credential whose token reaches the whole workspace. D3903 retires it.

**GitHub**

- F9 (Gap, amended after review). `config.ServiceHeldSecretNames` is `[]`: every shared project job still mounts `github-app-key` (`modules/project`); `providers.FromEnv` does not read it when `FUGARO_CREDENTIALS_SERVICE_URL` is set, and mints in-job from the mount when it is not. `credentialsServiceLaunchEnv` returns nil for a review on purpose (the review deployment carries the address; `run.go`). `CredentialsServiceServesProfile` is the model-mount drop and not this spec's.
- F10 (Gap, amended after review). The coordinator (`ee/coordinator/cli/coordinator.go` `coordinatorAppCredential`) mints from a mounted App key (`coordinator.tf` `coordinator_app_key`, D365) with its own narrow set, `github.CoordinatorTokenPermissions`, which leaves contents out on purpose. `fugaro coordinator settle` (D641) mints a GitHub write token from the same key (`coordinator_settle.go` `coordinatorSettlerFor`, `github.MintSettleToken`; found in review round 3).
- F11 (Gap). App diagnostics sign as the App: `doctor --check-github-app` (`githubapp.go` `checkGitHubApp`, called from `doctor.go`), setup/update's `appPreCheck` (`init.go`), `project sync --github-app-key` (`project_enroll.go` `syncAppKey`, which lists the App's installations).
- F12 (Exists). `githubProviderEnv` reads the key only when the repository is not served (`appliedBuildMountsServed`).

**Both**

- F13 (Gap, amended after review). catalog-builds-are-the-projects E3 (D3817, #5106) is merged: the derived build and the check job's mount are gone. What still mounts a git secret is the setup/update first build (`init.go` `submitAndWait`, `cloudBuildSpec`) and `image.go`, read through `BuildSpec.GitSecretID` (`internal/backend/gcp/build.go`); `CatalogBuildSpec.GitSecretID` is read by nothing (`catalog.go`) but still set by `image_build_catalog.go`, `catalog_provider.go` (`catalogTokenSecretID`) and `catalog_resubmit.go`. The build class stays withdrawn (#4903).
- F14 (Gap). Nothing copies a git value from a Secret Manager copy into the bundle; `secrets set bitbucket-token|github-app-key` writes copies (`secrets.go` `storeSecret`).
- F15 (Rule). Reversed: D145's Bitbucket half and D147's opt-in (credentials-service), D365 (coordinator key), D363 and plan G9 (bitbucket-credentials), D473 (bitbucket-workspace-token), D502, D493/D1275 `--proxy`, plan G9 (secrets-brokering), D2306, and the 2026-11-18 ruling that update never lifts `proxy: false`. D2314 goes: the proxy already picks the narrowest covering token (D2354/D2355).
- F16 (Rule). Docs pin today's behaviour: the `secrets set` help, `docs/git-providers.md`, `SECURITY.md` (and its generated `website/content/security.md`), `docs/project-layer.md`, `docs/dogfooding.md`, `docs/project-claude-accounts.md`, plugin skills.
- F17 (Exists). `modules/workflow` has no instantiating root (only comments name it); a Go guard test still reads it (`deploy/terraform/terraform_test.go` `TestProxiedGitSecretNamesMatchTheModule`), and `internal/config` pins the empty list (`TestServiceHeldSecretNamesAreEmptyUntilTheJobGivesTheAppKeyUp`).
- F18 (Rule, found in review). `.claude/rules/credentials-service.md` says `ServiceHeldSecretNames` stays empty until the owner's go (Checks 94–96, 99) and `ProxiedGitSecretNames` changes only with it, and calls `creds set` the bundle's only writer. The owner's answer to this spec (scope: every git credential, 2026-12-09) is that go; the rule file is edited with the tasks that act on it.
- F20 (Wrong in D3907's premise, found in review round 2). The service has no owner list: the only people it admits are the installation's operators' `user:` members (`modules/installation/credentials.tf` `credentials_read_people`, read as `PersonAccounts`). The coordinator is its own class (`VerifyReadCaller`, `CoordinatorAccount`), not a person.
- F21 (Rule, found in review round 2). The local config is decoded strictly (`localcfg` `KnownFields`): dropping the `proxy` field would make a machine that has not run update fail to load. Other readers of the switch: `doctor_brokering.go`, `secrets_rm.go`, `config/workflow_secrets.go`; `DeriveBitbucketToken` is called from `project_cmd.go`, `project_profile.go`, `init_policy_migrate.go` (`withDerivedMembers`) and `update_proxy_switch.go`, and takes no inventory. The proxy prefix is also answered by a workspace service (`scope_workspace.go` calls `aheadOfTheSharedParse`).
- F19 (Exists, declined). `project sync --bitbucket` uses a token the person types (`syncBitbucketSource`), never a stored one: no change.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3900 | How does a person's push get its credential? | The service does the act | 2026-12-09: as recommended. **Amended after review** (F3: GitHub pushes use the person's own login, not a Fugaro credential): the act route is Bitbucket-only; GitHub keeps the person's login. Owner confirmed the amended text 2026-12-09. |
| D3909 | The act route's token audience (found in review round 3: a person cannot mint a token for the service's URL, `auth.go` `GcloudAudience`) | Accept the gcloud and ADC audiences, as the person read routes do | 2026-12-10: as recommended. The fences are the operators list, the CLI's agent refusal, the fixed branches, create-only, the rate limit and the audit. |
| D3910 | What replaces the coordinator's key for `coordinator settle` | A coordinator-class settle route on the service, bound and audited like the merge mint | 2026-12-10: as recommended. |
| D3908 | Does the act route also carry Bitbucket state saves (dead today)? | Starter only | 2026-12-09: **not the recommendation**: both. The service reads the destination from the published node's `reports_commit` only; the repository may be outside the inventory. |
| D3901 | Per-repository builds and check job | Depend on catalog-builds E3 (D3817) | 2026-12-09: as recommended. |
| D3902 | App diagnostics and the Bitbucket token probe | The service answers them | 2026-12-09: as recommended. |
| D3903 | Person Bitbucket reads | Keep the read consumer | 2026-12-09: **not the recommendation**. "Since we can enforce whatever we want at the proxy level, no read-only token on top of the read-write one": person reads go through the proxy, read-only by its rules; the read consumer goes, and the label route moves to the bundle's tokens. |
| D3904 | A value only in a Secret Manager copy | Copy into the bundle, then retire the copies | 2026-12-09: as recommended. |
| D3905 | A written `proxy: false` | Update removes the key with one line | 2026-12-09: as recommended. |
| D3906 | Releases | Two | 2026-12-09: as recommended. |
| D3911 | Does `bitbucket-token`'s `allow_data_to` keep its own rules (required, non-empty, no bare `*` or `*/*`)? | No: the same default as every other credential | 2026-12-10: as recommended. The rules date from per-job mounts of a one-repository token; the service now holds it and serves a repository only within a token's coverage. Absent or `["*"]` is every repository; a written list narrows; the bare `*` and `*/*` refusals go. |
| D3907 | Who may call the act route | Owners on the people list only | 2026-12-09: as recommended. **Amended after review** (F20: the service has no owner list): the installation's operators, the list the service already holds. Owner confirmed 2026-12-09. |

**Resolutions** (one defensible answer, stated rather than asked):

- R1 (F9). `ServiceHeldSecretNames` gets `github-app-key` and no job mounts it (release 2); `providers.FromEnv`'s keyed GitHub arm goes once every job reaches the service address, from its launch or, for a review, its deployment.
- R2 (F10, amended after review). The coordinator is admitted to `GitHubReadPath` under its own class (`VerifyReadCaller`), minting `CoordinatorTokenPermissions` (no contents), and to the person proxy for Bitbucket reads; `coordinator settle` gets its write token from a coordinator-class settle route (D3910); `coordinator_app_key` goes. Reverses D365.
- R3 (F7, amended after review). `image_survey.go` and `checkoutJobRepos` open providers through `openRepoProvider`; the orchestrator's triage reads through the orchestrator class's existing routes (`orchestrator_mergeread.go`). No command reads an exported key.
- R4 (F14). In release 1, `secrets set bitbucket-token|github-app-key` writes the bundle through `creds set`'s writer, keeping its agent and run refusal; in release 2 it is refused, naming `creds set`.
- R5 (F2, D3903, amended after review). A person read on Bitbucket is a proxy request authenticated as a person (`VerifyPersonCaller`) or the coordinator (`VerifyReadCaller`), marked by its own header and refusing run-identity headers by name, bound to one repository in the inventory, audited per request. `gitproxy` gains read calls for that class only (file contents, branch list, refs); a run's admission is unchanged.
- R6. Every git operation depends on the service: a run halts as today (D143); a local command fails at once with one line naming the service and `fugaro doctor`.
- R7 (F1, F21, D3905, D3911). Admission stops being a switch: the node keeps `bitbucket_token.proxy: true` (the field keeps its meaning, and a reader one release behind still admits) and `allow_repos` is every Bitbucket repository of the project's inventory, narrowed by `project_secrets.bitbucket-token.allow_data_to` only when that list is written and is not `["*"]` (D3911; `DeriveBitbucketToken` takes it); the local `proxy` field stays declared, is ignored by every reader and removed by update; the `infra/spec.go` disagreement refusal goes.
- R8 (D3900, D3907, D3908, D3909). The act route takes the person audiences (`GcloudAudience`, `ADCAudience`, the service's own) as `VerifyPersonCaller` does, admits the operators (`PersonAccounts`), writes only the exact branch families `fugaro/starter-fugaro-yaml` and `fugaro/state-<stamp>`, create-only, no force, base the default branch, never a run branch; a starter writes `fugaro.yaml` in a repository of the inventory; a state save writes under the node's `reports_commit.dir` in its `reports_commit.repo` and nowhere else, so a local or `--repo` designation that differs is refused for Bitbucket in one line naming `fugaro project policy publish`; ten writes per hour per repository per instance, in memory, as `MergeMintPath` (the bound is the limit times the service's maximum instances); a fail-closed audit line. It cannot tell an agent session from its person, so the CLI keeps `agentMarker` refusals before calling it, and no doc claims the route fences agents.
- R9 (D3904, amended after review). A repository's own Bitbucket token is copied as `bitbucket-token--<name>`: `<name>` is the repository's slug folded to the account-name rule (`config.ClaudeAccountNameRE`, at most 31 characters) when that is unique among the installation's names, else the fold's first 24 characters, a dash and six hex characters of the SHA-256 of `workspace/slug`, trimming a trailing dash before the hash so the name stays legal, so two repositories never collide and the loader's duplicate refusal never stops update; a copy already made is recognised by its record's coverage, not its name, so a second update copies nothing; the copy stage runs before the policy publish, so one update serves the token; with a `bitbucket_tokens` record (type repository, coverage that repository) so the proxy selects it. Copying follows `update_keys.go`: owner only; in an agent session or for a non-owner, the step skips with one line naming its cause.
- R10 (A3). The person routes are on the installation's service; a workspace service refuses a person request on the proxy prefix.

## Open tensions and items

- None between answers. The amended D3900 and D3907 were confirmed by the owner on 2026-12-09; D3909 and D3910 were answered on 2026-12-10.
- O3. In release 1 every shared job still mounts `github-app-key`, unread, and the Secret Manager copies stay; release-1 docs say so rather than claim one holder (G16a).

## UNVERIFIED

- U1. Whether Cloud Run lets a started execution keep a deleted secret's environment value. Moot under the retire guard and two releases; Check 1102 settles it.
- U3. Whether the setup/update first build (`init.go` `submitAndWait`) is still reachable on an installation after catalog-builds B2 (update rebuilds every entry itself); G24 settles it: it is deleted if unreachable, else routed through the catalog build.
- U4. Whether a GitHub App installation's permissions are readable with an installation token, or need an App JWT inside the service (which it can sign); G3 settles it.
