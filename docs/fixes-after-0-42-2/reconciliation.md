# Reconciliation: fixes after 0.42.2

Amends `spec.md` (issues #5783, #5784, #5786, #5787, #5789, #5791, #5803, #5804, #5805, #5806, #5810, as filed). Where this disagrees with the spec, this wins. Checked against `origin/main` at 493b59d797 (job-model P4, #5813, included) on 2026-12-17.

## Capability map

Eight independent modules (owner approved 2026-12-17). No module needs another's interface; where two write one file the plan orders the writers.

| Module | Issues | Responsibility | Depends on |
| --- | --- | --- | --- |
| `layer-publish` | #5783, #5784 | the two doors that publish the project layer agree on where and on who may | none |
| `creds-rm` | #5786 | a stale untyped Bitbucket token no longer beats a typed one; `fugaro creds rm` removes a Bitbucket token | none |
| `no-prompts` | #5787, #5810 | `repos add` asks nothing; `creds set`'s prompts are readable | none |
| `repo-spelling` | #5789 | every repository argument takes `owner/name` and `provider/owner/name` | none |
| `run-env` | #5791 | a documented, read-only set of run variables in every stage | none |
| `accounts-add-pool` | #5803 | `accounts add` writes a pool that publishes and is served | none |
| `profile-job-launch` | #5804 | a run's credential is chosen by `--pool` and the routing table, never by a named account | none |
| `p5-cleanups` | #5805, #5806 | the managed gate's profile pin, stale comments, one retired-keys list, dead `sharedjob` | none |

## Assumptions

- A1. "The project layer" is the object `config publish` and `update`'s layer stage write; "the policy node" is a different object, out of scope except where named.
- A2. "Every command that takes a repository" (#5789) means the CLI's repository arguments and `--repo` flags, not a repository named inside a file.
- A3. The run variables (#5791) are for a repository's own commands and the agent's Bash tool; the gateway, runner and credentials service read none of them.
- A4. No wire or JSON shape a reader outside the binary consumes changes, except the new stage variables (a new contract, D4388) and the new `fugaro.yaml` key (D4387), both additions.

## Findings

### layer-publish

- **F1 (Exists).** `projectRecipesNote` (`internal/cli/recipes_resolve.go`) refuses a runs bucket not named `fugaro-runs-<gcp>`; `config publish` calls it and rewrites its words with `strings.Replace`. `update`'s layer stage (`layerPlanFor`, `layerStage.publish`, `internal/cli/init_layer_stage.go`) writes to `recordReadURL(lc)` with no such check. The issue's facts hold.
- **F2 (Rule, changes the issue's "Expected").** Layered-config L9 (`docs/layered-config/spec.md`, limit 3) finds a layer only on a default-named bucket: `findLayer` (`internal/cli/layer_resolve.go`) says "the project layer needs the default runs bucket name … so none applies", pinned by `TestFindLayerNonDefaultBucketNameGetsNoLayer`. A launch carries what `findLayer` read, so a layer published to a custom bucket is read by nothing. The anomaly is the update stage publishing there, not `config publish` refusing.
- **F3 (Wrong, latent).** After its write `config publish` names `gs://fugaro-runs-<gcp>` in its done line and to `SaveLayerCache`, whatever bucket it wrote. F1's refusal hides it; D4380 keeps the refusal, so it stays latent.
- **F4 (Exists).** `managed flag` requires the default bucket (`TestManagedFlagNeedsTheDefaultRunsBucket`), and `layerStage.Apply` refuses an agent session for anything but the shell. The HARD RULE's agent clause is not reached by either issue.
- **F5 (Exists, documented gap).** `settingsAccessGate` (`internal/cli/settings_access.go`) guards `config publish`, `config rollback`, `recipes publish|rm` and `project policy publish`; the layer stage asks nothing. `settings_access.go`'s header and `docs/roles-scopes/spec.md` ("What the role check does not cover yet") say so.
- **F6 (Gap).** The policy stage (`internal/cli/init_policy_publish.go`) has the same gap. It carries migrations `update` must apply, so gating it collides with the HARD RULE: out of scope (D4381).
- **F7 (Rule, ordering).** update-executable-changes T1 (D4360, approved, not on main) touches `config_publish.go`, `init_layer_stage.go` and `docs/project-layer.md`, the same files as this module.

### creds-rm

- **F8 (Exists).** `newCredsCmd` (`internal/cli/creds.go`) registers `set` and `ls` only. No command removes a bundle entry; the only deleters are `update`'s own (`deleteBundleNode`, `internal/cli/update_keys.go`).
- **F9 (Exists, the comment's claim).** `repoFiles.bitbucketToken` (`internal/credsvc/workflowsecrets.go`) returns the untyped `bitbucket-token` whenever it is non-empty, before any selection. Every other reader (`bitbucketproxy.go`, `configmirror.go`, `personact.go`, `labelroute_bitbucket.go`, `bitbucketproxy_person.go`) goes through `bundleTokensOf` and the selector, where the untyped entry ranks last. So a stale untyped entry fails every run's workflow-secret read at bootstrap.
- **F10 (Wrong, issue text).** "The service … marks it `broken`": the untyped entry is never marked (`marksItsToken` returns false for `bbtokens.LegacyName`; SECURITY.md agrees). The comment's "skip an entry marked broken" would therefore never skip it; the fix is the selector, not the mark.
- **F11 (Rule).** `bundleAddVerified` is the bundle's single writer (`.claude/rules/credentials-service.md`: "`fugaro creds set`'s writer is the bundle's only one"). `rm` reuses it with `deleteBundleNode` and `credsvc.ParseBundle`; it adds no writer.
- **F12 (Rule, in-flight).** A proxied Bitbucket run holds no token: the selector picks per request over a bundle cached for `BundleCacheTTL`. "A run that already chose the token keeps what it holds" is not literally available; what keeps a run safe is never leaving an admitted repository uncovered. A node record whose bundle key is gone is skipped (`selector.Select`), so removing first is fail-closed.
- **F13 (Exists).** The coverage test exists in `internal/cli/doctor_brokering.go`: `proxiedBitbucketRepos`, `bitbucketTokenAsks`, `walkBitbucketTokens(...).uncovered`. `rm` asks it with the remaining keys.
- **F14 (Gap, resurrection).** `update`'s git copy (`internal/cli/update_git_copies.go`) copies a project `bitbucket-token` Secret Manager container, or a repository's own, into the bundle wherever the bundle lacks it. After `rm`, the next `update` can copy the old value back.
- **F15 (Gap).** A typed token is three records: the bundle entry, the local `bitbucket_tokens` record (`bitbucketStateWriters.writeRecord`) and the state node `creds/tokens/<name>` (which holds a broken mark). Nothing removes the last two.
- **F16 (Wrong, docs).** `docs/gcp-live-checklist.md` (Check 590's restore, and the line after Check 591's premise) tells the owner to run `fugaro creds rm bitbucket-token--<name>`, which does not exist. It becomes true with T-B2.
- **F17 (Gap, follow-up).** `accounts rm` deletes the account's Secret Manager secret but leaves its `claude-oauth-token-<acct>` bundle entry. Model credentials are out of `rm`'s scope (D4386); filed as a follow-up.
- **F18 (Rule).** D3425 keeps `creds` refused to agents (`credsOwnerOnly`), and the managed fence lists `creds set` (`managedFencedCommands`). `creds rm` joins both.

### no-prompts

- **F19 (Exists).** `runProjectReposEnroll` (`internal/cli/project_enroll_converge.go`) and `runProjectReposEnrollBulk` (`project_enroll_bulk.go`) call `confirmTyped(…, yes=false, …)` (`internal/cli/budget.go`), which prints `Type <name> to confirm:` at a terminal. With no terminal it refuses at once (`initflow.NeedsTerminal`), so a closed stdin does not hang; the defect is the prompt itself.
- **F20 (Rule, conflict settled by D4384).** D2403 (`docs/repos-management/reconciliation.md`, 2026-11-15) kept `add`'s typed confirmation; D3425 (`docs/ground-rules/reconciliation.md`, 2026-11-26), the no-prompt spec §1 and CLAUDE.md remove it. repos-add-bulk F9/O1 recorded the same point open.
- **F21 (Wrong, main is red).** The no-prompt lint (`TestNoDecisionReadOutsideTheTwoHelpers`, `internal/cli/noprompt_lint_test.go`) fails on main today: repos-add-bulk T4 (#5802) added the bulk `confirmTyped` caller and did not list it. Run 2026-12-17 on 493b59d797. T-C1 removes the read, which clears it; until then `main` needs a one-line `pendingSites` entry (not this PR's: documents only).
- **F22 (Gap, docs pin the prompt).** `plugin/skills/working/reference/repos.md`, `docs/checkout.md`, `docs/project-layer.md`, `docs/release.md` step 5, `docs/gcp-live-checklist.md` Check 1340 step 2, the `repos add` Short (and so the generated `website/content/cli-reference.md`) say "one (typed) confirmation"; `project_enroll_bulk_test.go` asserts one `⚠ CONFIRM`.
- **F23 (Exists).** Other typed confirmations remain: `confirmRemoval`/`confirmRemovalStrict` (`project_cmd.go`) for allow-list removal, `repos rm` (strict while a run is in flight, D2407) and `policy publish --delete`; `confirmTypedStrict` in `init_policy_migrate.go` (D846). Out of scope (D4385).
- **F24 (Exists, #5787).** `credsSet` (`internal/cli/creds.go`) opens its `Writing …` step before `bitbucketTokenRecord`, whose `bitbucketTokenField` and expiry reads call `readValueIn` directly, not through `stepRun.ask` (`report_step.go`, which pauses the reporter). Only the value read is wrapped. `accounts.go`, `secrets.go`, `secrets_rm.go` already wrap theirs.
- **F25 (Rule, #5787 is rendering only).** The type, coverage and expiry reads are allowed: D1540 keeps a value only a person can supply as a read at the owner's terminal, refusing at once with no terminal and naming the flag; `--json` refuses without asking. The fix keeps every prompt and stops drawing over them.

### repo-spelling

- **F26 (Exists).** `repoArg` (`internal/cli/repo_arg.go`) is the one `--repo` resolver, about 23 call sites (`run`, `runs`, `watch`, `budget`, `accounts`, `secrets`, `settings`, `image …`, `engines use`, `project repos set` and others).
- **F27 (Wrong, root cause).** `repoArg` passes any `task.CanonicalRepo`-valid value through, and that rule allows nested names (`TestRepoArgPassesOwnerNameThrough` pins `group/sub/app`). So `bitbucket/ws/repo` is owner `bitbucket`, and `localcfg.Config.RepoFor` misses the `ws/repo` entry.
- **F28 (Wrong, the message).** `cloudEnv.repoSlug` (`internal/cli/cloud.go`) says "set provider in its repos entry" both for no entry and for an entry with no provider; `followUpsParent` (`followups.go`), `reviewverify.go` and `image_survey.go` repeat it.
- **F29 (Exists).** `repos add` already strips a known provider prefix (`reposEnrolmentName`, `project_enroll_converge.go`). Without a checkout and with no entry, `reposEnrolmentRemote` (`project_enroll_remote.go`) refuses `owner/name`; it never asks the allow-list.
- **F30 (Exists, reusable).** `imageKeySources` (`internal/cli/repo_images_migrate.go`) already answers which providers the allow-list admits for an `owner/name` (`projectpolicy.Canonical` over `config.Providers`, `projectpolicy.AdmitRepo`).
- **F31 (Gap).** A typed prefix that contradicts the entry's provider is dropped silently (`repos add github/ws/repo` on a bitbucket entry enrols as bitbucket).
- **F32 (Exists).** `canonicalRepoArg` (`internal/cli/project_enroll.go`) is a third resolver: bulk named args, `--allow-list-only`, `repos rm`, `user ls --repo`.
- **F33 (Rule).** `config.Providers` is `{github, bitbucket}`, and neither host nests repositories, so stripping a leading provider segment loses nothing real.

### run-env

- **F34 (Exists).** `agent.BuildEnv` (`internal/agent/env.go`) keeps `baseEnv` and layers image env, secrets, `EnvSpec.Set`, the gateway's and `PathPrepend`. Its one production caller is the runner's bootstrap (`internal/runner/runner.go`), stored once in `r.env`; every stage path derives from `r.env` (agent stages via `stageAgentEnv`, served `fugaro verify`, gate lint/test/build/fix, final verify, rebase verify, shards, render, services, cache warm, mutation children). Static values go in the bootstrap set once; per-stage values need one overlay at about four sites.
- **F35 (Wrong, issue detail).** `fugaro run --env` values reach shard commands only (`Spec.ShardEnv` → `shardCommandEnv`), not the agent's Bash or a non-sharded verify.
- **F36 (Exists).** The runner holds every value: `spec.RunID`, `spec.Repo`, `spec.Workflow`, `rec.BaseBranch`, `rec.Branch`, `spec.PR`/`rec.PR`, `rec.Stage`. A first run opens its PR at finalize (`run.ensurePR`), so `FUGARO_PR` is unset through a first run's stages. No run URL exists anywhere.
- **F37 (Exists).** The names are free, and the `FUGARO_` prefix is reserved (`config.ReservedEnvPrefixes`), so an image or `--env` cannot shadow them. Bare `FUGARO` and `CI` are not reserved (`config.ReservedEnvNames`, mirrored in `schemas/fugaro.schema.json`).
- **F38 (Gap, `CI`).** Nothing sets `CI` in a run. Setting it would change the agent's own stages: pnpm and yarn refuse a lockfile change under CI, so an agent's install after editing `package.json` fails; test runners switch retries and `forbidOnly`; `claude` sees it. Reserving `CI` would invalidate a `fugaro.yaml` with `when.env: [CI]` (`config.ShardEnvReserved`), so it stays unreserved and the opt-in sets it last.
- **F39 (Rule).** "A field never changes meaning": names and value sets are a contract. `rec.Stage`'s values are internal (fix numbering), so `FUGARO_STAGE` has its own small fixed vocabulary.
- **F40 (Rule, security).** None is a credential, and the agent can already read the run ID and task. But `FUGARO_BRANCH`/`FUGARO_BASE_BRANCH` on a follow-up of someone else's PR are text another person chose, and refnames may hold `$`, `;` and backticks: the doc says to quote them. No bucket name or `gs://` path is exposed.
- **F41 (Gap, docs).** No user-facing doc lists a stage's environment.

### accounts-add-pool

- **F42 (Exists).** `accounts add` (`internal/cli/accounts_add.go`) declares a pool of one (or a new `--pool`) with `name` and `members` only.
- **F43 (Exists).** `publishedCraftPools` (`internal/cli/project_cmd.go`) drops a pool `config.ValidatePublishedPools` refuses (no owner, not legacy-open). A pool with `cascade`, or with a project principal and no owner, publishes as legacy-open; a pool with an owner publishes as itself.
- **F44 (Exists).** `routing.loneSubscriptionProblems` (`internal/routing/checks.go`) refuses the table through `policyNodeForPublish` (`init_policy_publish.go`), only where a `model_routing` table exists.
- **F45 (Gap).** The "not published" line is printed after `policyNodeForPublish` builds the node, which fails first; `update` names no dropped pool.
- **F46 (Wrong, doc vs code).** D3198 says `accounts add` writes a lone account and `docs/status.md` repeats it; the code writes a pool of one (`TestAccountsAddDefaultsToAPoolOfOneNamedAfterTheAccount`). After release 2 a lone subscription token is exactly what `loneSubscriptionProblems` refuses. D4382 amends D3198.
- **F47 (Rule, owner vs principal).** Since release 2 the service serves a pool only through its `principal` (`poolServesPrincipal`, `internal/credsvc/launcherpool.go`); `Owner` names the administrator and decides nothing about serving (`config.Pool`'s own comment, R21). So the issue's workaround (`--owner` alone) publishes a pool nobody is served from. A person principal is keyed by a Google subject the CLI does not hold; the caller's email is `userCallerLookup` (`accesslib.Caller`).

- **F63 (Rule, owner and principal are two gates).** A pool is checked on two paths. The routing table picks it by `principal` (`poolServesPrincipal`): a project principal serves every launcher whatever the owner says. The slip grant (`grantPool`, `internal/credsvc/slip.go`) checks `config.Pool.Serves` (owner, allowed users, or legacy-open) only for a credential a craft names outright. So "owner = caller + project principal" names an administrator but is not "only the caller"; only a person principal, which the service writes for `--personal`, is.

### profile-job-launch

- **F48 (Wrong, partly).** `projectJobAccountFor` (`internal/cli/project_job.go`) gets its `auth` from `projectJobAgentAuth`, which returns `""` on every success path (R1, D3762). Its `auth == "oauth"` arm is reached only by `TestOAuthAccountRefusalNamesTokenProfileAndFix`. A named OAuth account is stopped earlier in `claudeAccountAllowed` (`internal/cli/run.go`) when the launch read its document, and is silently unused when it read none (no checkout, or a follow-up's inherited name).
- **F49 (Wrong, user-visible).** For the sentinels `anthropic-api-key--project` and `provider-key--project` the refusal reads "…which only an api-key workflow reads, and this run's auth could not be read". `agent.auth` is gone (#4395); the sentence names a cause that does not exist.
- **F50 (Exists).** At run time a profile job's credential is always the service's: `checkProjectJobServed` (`internal/runner/projectjob.go`) is `return nil`; the model path is `serviceUpstream` or Vertex (`gatewayUpstream`); `accountWalkApplies` is false on a served path (D3171). A launch's account choice cannot be honoured whatever it decides.
- **F51 (Exists, where the docs point).** Choosing per run is the slip's: `runSlipEnv` sends `NamedPool = env.runPool`; D3176 (amended 2026-11-21) and CS12 retire `--token` for `--pool`; the project and provider keys are table sources the service already serves (`internal/credsvc/cascade.go`).
- **F52 (Gap).** The `--token` help (`run.go`) and `accounts ls`'s help (`internal/cli/accounts.go`, "…may use with fugaro run --token") still describe per-run account choice. `launchProjectJob.Account` is always `""`.
- **F53 (Rule).** "No credential in a job's name or definition" and "no tie between repos and credentials" (2026-12-08) rule out per-account jobs and any token fetched into the job.
- **F54 (Rule, pinned doc).** `TestDocsProjectLayerSaysWhichGateRefusesAnOAuthLaunch` pins "a run on a project job that selects an account is refused at launch" and "`projectJobAccountFor`" in `docs/project-layer.md`.

### p5-cleanups

- **F55 (Exists, #5805).** `policyWithoutJudgedMembers` (`internal/cli/project_policy_managed.go`) strips several members but not `Profiles`, so a profile change is judged only by `policyUnjudgedRule`, and no test pins it (`TestPolicyPublishManagedRefusesAChangedProfile` does not exist).
- **F56 (Exists, stale comments after P4).** Still stale on 493b59d797: `launchProjectJob`'s `Timeout`/`RunTimeout` and `Account` comments (`project_job.go`: "timeout_class plus that slack", "the per-account job"); `launchIdentityWindow` (`launch_budget.go`: "the profile's timeout_class on the per-account one"); `internal/projectpolicy/version.go`'s Version 3 paragraph ("one job per (profile, provider, account)", the runner's `checkProjectJobAccount`) and Version 2 paragraph (enforced `allow_repos`, profile `secrets`), which keep their history but stop claiming present enforcement.
- **F57 (Exists, already fixed).** `profileJobsText` now prints "one job per (profile, catalog entry)" (P4, #5813). Nothing to do.
- **F58 (Open, resolved).** `accounts.go:79` points at a correct comment on main. The stale text in `accounts.go` is the `ls` help (F52), which T-G1 owns.
- **F59 (Exists).** `internal/sharedjob` has no importer, tests included; P4 edited it, but `TimeoutClass` and its retired fields (`Accounts`, `Secrets`, `AllowRepos`) remain.
- **F60 (Exists).** `projectpolicy.RetiredProfileKeys` (`policy.go`) and `config.RetiredJobProfileKeys` (`config.go`) hold the same five keys, `provider` included after P4; `projectpolicy` already imports `config`.
- **F61 (Gap).** After P4 there is still no test of `removeRetiredLocalProfileKeys`'s `--plan-only` branch, nor of the update step over a flow-style local profile (`TestRewriteFlowProfileKeepsTheProfile` tests the helper only).
- **F62 (Gap).** Test fixtures still write retired keys (`TestPolicyPublishManagedRefusesAWidenedAccountScope`; `projectJobSentinelProfile` in `project_job_test.go`), and the comment above `TestNonOAuthNeverTargetsAccountJob` names another test.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D4380 | #5783: where does a layer live on a non-default runs bucket? (F1–F3) | **Follow L9 everywhere** (2026-12-17, recommended). `update`'s layer stage skips a non-default bucket with `findLayer`'s sentence (one shared helper, replacing `config publish`'s `strings.Replace`); neither door publishes a layer nothing reads. A layer already published there stays as an unread object. Declined: lifting L9 (its own spec) |
| D4381 | #5784: does the layer stage ask `settingsAccessGate`? (F5, F6) | **Yes, skip on refusal** (2026-12-17, recommended). Asked only where the stage would publish a local edit (the edit publish and the rigor-answer publish); seed, shell, reseed and the generation record ask nothing. A refused caller gets one line naming `fugaro config publish` for a project admin, and the rest of `update` runs. `docs/roles-scopes/spec.md` and the `settings_access.go` header then name only the policy node as ungated; the policy stage is a follow-up |
| D4382 | #5803: what does `accounts add` write for a new subscription token's pool? (F42–F47, F63) | **Project principal, no owner** (2026-12-17, recommended; asked three times, after the owner first asked whether the caller should own it and then chose "owner = caller" before F63 showed it does not do that). A new pool of one, or a new `--pool`, gets `principal: {kind: project, id: <project>}` and no owner, so it publishes as legacy-open and every launch is served from it on both paths. Joining an existing pool leaves it alone. A token that is the caller's own is `--personal` (unchanged). Amends D3198; `docs/status.md`'s PL2 line moves with the merge. `update` repairs a config 0.42.2 already wrote (an ownerless, principal-less pool of one whose member is the same-named claude-oauth credential) the same way, and a routing refusal names the dropped pool and its fix. *The repair is the planner's inference, not asked* (HARD RULE: `update` migrates what a release broke): it widens a pool that served nobody to every run, matched by shape, and its line says so (O3) |
| D4383 | #5804: how does a run's account choice reach a profile job? (F48–F53) | **`--pool` and the routing table** (2026-12-17, recommended; D3176 as ruled). The launch stops deriving an account: `projectJobAccountFor` and `launchProjectJob.Account` go. `--token <account>` is refused naming `--pool` (a single account is a pool of one); a sentinel is refused with its real cause, the table serves that key. Declined: the slip carrying a named account (a new admission on a security path, reverses D3176) |
| D4384 | #5810: what replaces `repos add`'s typed confirmation? (F19–F22) | **Nothing: print the plan and proceed** (2026-12-17, recommended). Single and bulk. Amends D2403 and settles repos-add-bulk F9/O1; agents may enrol, as D3425 allows. The pinned docs change in the same task. *Found in review:* the typed read was also what stopped an agent before any write; an agent whose enrolment needs the anchor line (which `reposAnchorGate` refuses to agents) is now refused before any write, so none ends half-enrolled |
| D4385 | #5810: the other typed confirmations? (F23) | **A follow-up issue** (2026-12-17, recommended). `repos rm`, allow-list removal and `policy publish --delete` are irreplaceable deletes under D2405/D2407; their fence is its own design |
| D4386 | #5786: reader fix, `creds rm`, or both? (F8–F18) | **Both; `rm` takes the Bitbucket family only** (2026-12-17, recommended). The reader selects as the git proxy does and falls back to the untyped entry only when no typed token covers. `creds rm bitbucket-token[--<name>]` removes the bundle entry (first), the local record and the state node in one verified bundle write; it refuses when an admitted repository would be left uncovered, and while a Secret Manager container exists that `update`'s git copy would copy back (naming it). Any other name is refused naming its own command. `accounts rm`'s left-behind bundle entry is a follow-up. *Amended after review (2026-12-17):* `proxiedBitbucketRepos` lists only this machine's `lc.Repos`, so "an admitted repository" is checked as the config's Bitbucket repositories plus the published `allow_repos`' concrete names; a wildcard admission cannot be listed and is named in the refusal's line instead. The reader passes over a typed token marked broken (the `broken` mark only, not an exhausted or backed-off state), so a broken typed token falls back to the untyped entry as today |
| D4387 | #5791: `CI=true`? (F38) | **Opt-in, off by default** (2026-12-17, recommended). A new `fugaro.yaml` key sets `CI=true` in every stage; `FUGARO=true` is always set. No repository's runs change on upgrade |
| D4388 | #5791: which variables, with what values? (F36, F39, F40) | **The set as proposed** (2026-12-17, recommended): `FUGARO=true`, `FUGARO_RUN_ID`, `FUGARO_REPO` (owner/name), `FUGARO_WORKFLOW`, `FUGARO_BASE_BRANCH`, `FUGARO_BRANCH`, `FUGARO_PR` (unset until the pull request exists, so through a first run), `FUGARO_STAGE` ∈ {implement, fix, review, plan, render}, and `FUGARO_VERIFY` ∈ {intermediate, final} in verify, gate and shard commands only. No `FUGARO_RUN_URL` (none exists). Bare `FUGARO` joins `ReservedEnvNames`. Names and values are a contract, never renamed; the branch variables are documented as text to quote |
| D4389 | #5789: does a `provider/` prefix supply the provider when no entry exists? (F27–F31) | **No: strip, match, refuse** (2026-12-17, recommended). `repoArg` strips a known provider segment (the helper `reposEnrolmentName` uses), refuses a prefix the entry contradicts naming both, and with no entry names `fugaro project repos add`. `repoSlug` and its sibling sentences tell "no entry" from "entry with no provider". `repos add` without a checkout takes the provider from the entry, then the prefix, then the allow-list (exactly one admit; two are refused naming both spellings) |
| D4390 | #5789: which other resolvers ask the allow-list? (F32) | **Bulk named args only** (2026-12-17, recommended), through the same helper. `repos rm` and `--allow-list-only` cannot: the allow-list is what they change |
| D4391 | #5804: a follow-up, retry or resume of a run that recorded an account or sentinel? | **Run on the table with one info line** (2026-12-17, recommended). A follow-up never fails on history; a freshly typed `--token` is refused as D4383 says |
| D4392 | #5806: `sharedjob.TimeoutClass`? (F59) | **Delete `internal/sharedjob`** (2026-12-17, recommended) |
| D4393 | #5806: which retired-keys list survives, ordered how against P4? (F60) | **P4 already landed** (#5813, the owner's answer 2026-12-17), so nothing orders against it. `config.RetiredJobProfileKeys` survives (resolution: `projectpolicy` already imports `config`) |

## Open tensions and items

- O1. `main` is red on `TestNoDecisionReadOutsideTheTwoHelpers` (F21). T-C1 clears it; if T-C1 waits, `main` needs a one-line `pendingSites` entry for `project_enroll_bulk.go:runProjectReposEnrollBulk` first. Not this PR's (documents only).
- O2. Follow-ups to file when this lands: the policy stage's access gate (F6, D4381); the remaining typed deletes (D4385); `accounts rm` leaving its bundle entry (F17, D4386).
- O3. Confirm D4382's repair (plan task F2; an agent's `update` on a managed project would run it too, widening the pool unasked) (F2) and D4386's amendment after review: both are in the plan as written, and either can be reversed before its task launches.

## Checks taken

Owner-run, none run (block 1350–1359):

| Check | What it measures |
| --- | --- |
| 1350 | on 0.42.2's `rkt` shape, `fugaro update` repairs the pool and publishes; a fresh `accounts add` then `update` publishes, and a run is served from the pool |
| 1351 | `fugaro project repos add bitbucket/<ws>/<repo>` and `<ws>/<repo>` outside a checkout both enrol with no question, and `fugaro run --repo bitbucket/<ws>/<repo>` launches |
| 1352 | `fugaro creds rm bitbucket-token` on an installation that holds a typed covering token: removed, the next run's bootstrap reads its workflow secrets |

## UNVERIFIED

- U1. That image builds on a custom-bucket installation get no layer (the submitter's `LAYER_SHA` comes from `findLayer`). T-A1 reads it before it writes the skip.
- U2. Where `update`'s pool repair belongs: the policy migration's converge or a step before the policy stage. T-F1 decides from the code.
- U3. That `ValidatePools` accepts a project principal whose id is the installation's name. T-F1's test proves it.
- U4. Which command deletes a project `bitbucket-token` Secret Manager container that `update`'s git copy reads (SECURITY.md says `secrets set` refuses git names). T-B2 names it in its refusal or files the gap.
- U5. Whether `repoFiles` serves non-proxied Bitbucket repositories; it decides whether `rm`'s coverage refusal uses `proxiedBitbucketRepos` or every Bitbucket repository. T-B2 reads it.
- U6. How `rigor_security`, `backlog` and `budget_reconcile` resolve `--repo`. T-D1 checks them and routes any non-`repoArg` one through it.
- U7. Whether `fugaro exec` (a local run) goes through the same bootstrap set, and how `mutationChildEnv` filters. T-E1 reads both.
- U8. How Claude Code itself behaves with `CI=true` (only reached through D4387's opt-in).
- U9. Whether `creds_pty_test.go`'s harness animates the reporter; T-C2's test may need the terminal switch forced.
