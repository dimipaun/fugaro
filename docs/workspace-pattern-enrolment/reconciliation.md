# Reconciliation: a workspace pattern is a whole enrolment

Checked against `main` at `47b6cf8379`, 2026-12-10, and re-checked after three independent review rounds. Where this disagrees with [spec.md](spec.md), this wins.

**Numbers taken:** decisions D3930 to D3949 (D3930, D3931, D3932, D3934, D3935 and D3937 used; highest on `main` before: D3911), findings F1 onward, Checks 1110 to 1119 (1110 used; highest before: 1103).

One capability, not decomposed: the three items are one enrolment path, and F4 shows two of them are one change.

## Assumptions

- A1. "A repository the allow-list admits" is `projectpolicy.AdmitRepo(p.AllowRepos, canonical)`, patterns included.
- A2. The rule is provider-neutral. The issue's case is Bitbucket; nothing here is written for Bitbucket alone (U3).
- A3. "The default entry's profile job" is the job named for `config.DefaultCatalogEntry` (`base`): `ProfileJobEntries` always holds it. Which image it runs is `infra.profileJobImages`' rule: `base`'s own reference when the catalog holds a `base` entry of kind image (what `writeDefaultCatalogEntry` writes), else the catalog's marked default (`projectJobImage`). So when another entry (say `node`) is marked default and `base` is an image entry, the `base` job does not run `node`'s image.
- A4. A pattern-admitted repository wants the default image. One that needs a non-default entry is named in `allow_repos` (R2).

## Spec concept, what the repository already has

| Spec | Repository |
| --- | --- |
| Default entry's profile job | Deployed and placed already: `ProfileJobEntries` always holds `base`; the runner's `profileJobCandidates` and the deployer read that set |
| Unmapped workflow refused | `launchProjectJobFor` (`internal/cli/project_job.go`), `noProfileJobRefusal` |
| Mapping dropped on `provider_keys_served: false` (`jobModelUnservedRepo`) | Gone: #5183 (v0.38.1) keeps the mapping always (`jobModelSwitch`) |
| Served fact per repository | `localcfg.Repo.ProviderKeysServed`, `StageAccountServed`, written by `recordCredentialsServiceReady` |
| Secret lists' grammar | `config.invalidAllowDataToEntry`, `matchRepoPattern` |
| Account reach | `projectpolicy.DeriveOwnAccounts` → `canonicalReach`; enforced by the service with `AdmitRepo(acct.Reach(), R)` |

## Findings

- **F1 (Exists).** Item 2's bite is fixed. #5183 removed `jobModelUnservedRepo` and the D3604 gate; `jobModelSwitch` keeps every mapping and only names an unbuilt entry. The per-repository facts remain (F3).
- **F2 (Exists).** Item 1 is launcher-only. The runner places a run and the deployer deploys jobs from `ProfileJobEntries`, which reads `WorkflowImages` only to add entries to a set that always holds `base` (`internal/runner/projectjob.go` `profileJobCandidates`, `internal/infra/profilejobs.go`). Removing a key whose value is `base` therefore changes no job and no placement.
- **F3 (Exists).** `provider_keys_served` and `stage_account_served` feed nothing deployed. Since J5c, `RepoRootSpec` empties the per-repository workflow set before the tfvars, so `repoCtx.providerKeysServed` reaches no job. A profile launch takes the fact from the profile (`credentialsServiceLaunchEnv` → `infra.CredentialsServiceServesProfile`). `StageAccountServed` is always written false.
- **F4 (Gap).** Items 2 and 3 are one change. `DeriveOwnAccounts` publishes an account's reach as the repositories `allow_data_to` names *that have a `repos:` entry with a provider* (`canonicalReach`). The default account's, the Anthropic key's and the provider key's reach is the entries their own `project_secrets.<s>.allow_data_to` reaches (`config.ProjectSecretReaches`), again only over entries. A pattern-only repository reaches no account and no provider key. With item 1 alone, its run launches and halts at the credentials service.
- **F5 (Rule).** The published node refuses a wildcard in `accounts.<n>.allow_data_to` and `allow_repos` on every decode (`validAccounts`, called from the policy decode). A pattern in today's fields breaks every reader at version 13. → D3935.
- **F6 (Rule).** Item 3 reverses D3808 (no-repo-credential-tie, "keep exact", answered 2026-12-08). → D3937.
- **F7 (Exists).** The service and the runner already match patterns. The service admits by `AdmitRepo(shared.AllowRepos, R)` and `AdmitRepo(acct.Reach(), R)` (`internal/credsvc/cascade.go`, `workspace.go`); its Bitbucket read admits by the allow-list (`admittedBodyRepo`). The runner's guards use `AdmitRepo` too. Only the local grammar, the derivation and the decode change.
- **F8 (Gap).** The local matcher is exact: `config.ClaudeAccount.AllowsData` is a case-folded equality. It is the launcher guard's and `canonicalReach`'s test.
- **F9 (Gap).** `update` never reads a pattern-only repository: `readEnrolledRepos` lists the local config's names and the allow-list's concrete names, and returns patterns unexpanded (update-from-anywhere R19). Such a repository gets no mapping and no read of its `fugaro.yaml` from `update`. Its base branch and workflows come from the checkout at launch, which is enough for the default image. A non-default entry needs the repository named (R2).
- **F10 (Exists).** Launch already counts allow-list admission as enrolment (`project_status.go`: "neither this machine's config holds it nor does the published allow-list admit it"; `profileAdmissionRefusal` → `AdmissionRefusal`).
- **F11 (Gap).** `config.ValidateClaudeAccounts` holds `allow_data_to` to `repoSlugRE` (exact). The secret lists use `invalidAllowDataToEntry`.
- **F12 (Gap).** no-repo-credential-tie has unmerged tasks on the same files: T4 (`project_job.go`), T9 (`localcfg.go`), R1 (`accounts.go`, `version.go`, a version bump), T13 (the per-repository children).
- **F13 (Exists).** The Bitbucket token's reach is not this spec's: D3911 (git-credentials-through-service) makes an absent list every repository.
- **F14 (Wrong, in the spec).** "On 0.37 it falls back to the per-account job" no longer applies: J5d-a removed that job, and 0.38.0 refuses.
- **F15 (Gap).** `localcfg.GateAccounts` calls `DeriveOwnAccounts` for the deploy gate (`infra.ProjectJobs`) and the write guard (`projectProfileCheck`). The local config holds no project `allow_repos` (it is the node's top-level member, `putAllowRepos`), and a profile's own `allow_repos` is an optional narrowing, usually absent. The gate checks profiles against accounts, and a profile that names an account must write exact `allow_repos` (`validProfiles`, F22), so the gate has no use for a pattern: it leaves pattern entries out (R7).
- **F16 (Gap).** `repoAdmissions` (`internal/cli/project_cmd.go`) turns every reach entry into a per-repository child with `task.Slug`, which refuses `ws/*`. It runs on `project policy publish`, `update`'s route stage and `project repos rm`. Until no-repo-credential-tie T13 deletes the children, a pattern entry must be skipped there: the children are silent, so skipping one fails closed.
- **F17 (Gap).** There are two publish doors. `project policy publish` keeps the published `workflow_images` when the local map is nil (`project_cmd.go`), and `update` publishes through `workflowImagesForPublish` (`init_policy_publish.go`). D3931's delete must reach both.
- **F18 (Gap).** A version bump is a migration, not a constant. Version 13 (`f514e97471`) touched 29 files: the migration step (`migrateV12ToV13`, the `shapeFreeSteps` row in `internal/projectpolicy/migrate.go`), its tests, `update`'s converge tests and the docs that pin the version.
- **F19 (Gap).** `allow_repos` may hold a bare `*` or a wildcard owner (`github/*/*`, `MatchRepo`). Copying it into an account's reach would carry a form `validAccounts` refuses at every version.
- **F20 (Gap).** The project's Anthropic key is derived like the provider key and the default account (`accounts_own.go`); it takes patterns the same way.
- **F21 (Exists).** A run's own policy read is memoized at bootstrap; the credentials service re-reads the node on every call. `update` already names the window between the node's raise and the service's move (`credentialsWindowOpens`, `update_in_flight.go`). This answers what was U1.
- **F22 (Rule).** A profile that lists accounts (`profiles.<p>.claude_accounts`) must write exact, wildcard-free `allow_repos` (`validProfiles`, strict), so a pattern-only repository can never be on such a profile. The issue's case therefore routes its account through the credentials service, not a profile's list; no-repo-credential-tie retires that list (D3805).

## Resolutions

- **R1 (D3930).** In `launchProjectJobFor`, a workflow with no `workflow_images` key runs on `ProfileJobName(profile, config.DefaultCatalogEntry)` when it states no `dockerfile:` or `image:` block and `catalog.JobImage` answers the entry whose image the `base` job runs under `profileJobImages`' rule (A3): `base` itself, or, where `base` is not an image entry, the marked default, `SourceRepo` or `SourceBase`. The test compares image references, not cases: the workflow's resolved reference must equal the one `profileJobImages` gives `base`, both from the published catalog. A workflow that resolves to any other image (a marked default beside a `base` image entry, or `image_name: base` where `base` is a source entry and another is marked default) is refused, naming the mapping. Anything else is refused in one line: for a repository the allow-list admits only by a pattern, it names the repository to add to `allow_repos` and `fugaro update`; for a named one, `fugaro update`.
- **R2.** A pattern-only repository has no `repos:` entry and needs none for launch, account reach and provider-key reach. `update` keeps reading only concrete names (F9). A non-default entry stays the case that needs the repository named.
- **R3.** A pattern qualifies only from an `allow_repos` pattern whose provider and owner segments are literal, compared case-folded (`bitbucket/ws/*` qualifies `ws/*`; `*`, `*/ws/*` and `bitbucket/*/*` qualify nothing). An owner qualified by two providers is left out with a warning until O4 is answered (fail closed). A concrete `repos:` entry that only a pattern matches (R4) takes the same qualification: it is published only under the provider the pattern's owner qualifies to, and left out when two do. The default account and a listed Anthropic key take patterns only from their own `project_secrets.<s>.allow_data_to`, qualified the same way, so their reach never exceeds their own list (F4). The provider key, always, and an Anthropic key with no `project_secrets` entry reach every enrolled repository (`ProjectSecretReaches`, D3804): they take the qualifying literal-owner `allow_repos` patterns. A bare `*` or wildcard owner in `allow_repos` qualifies nothing (F19). The service intersects with `allow_repos` anyway (F7).
- **R4.** `ClaudeAccount.AllowsData` and its copy `routing.Account.allowsData` (`internal/routing/migrate.go`, read by `update`'s routing migration) move to the secret lists' matcher (`matchRepoPattern`), and `ValidateClaudeAccounts` to `invalidAllowDataToEntry`.
- **R5 (D3931, D3932).** The local config's retired keys (`provider_keys_served`, `stage_account_served`, and every `workflow_images` key whose value is `base`) are stripped by `update` and ignored by the parser, following the retired-key pattern of `foldRetiredRepoSwitch`.
- **R6 (D3935).** Version 14 ships as version 13 did: the migration step and its `shapeFreeSteps` row, the `VersionSince` row, and `update`'s order (the service moves before the node is raised). In flight, the exposure is the window `credentialsWindowOpens` already names (F21).
- **R7.** `GateAccounts` passes no `allow_repos`: pattern entries are left out of the gate's reach and its warnings dropped (F15, F22). With R4, `canonicalReach` still admits the concrete entries a pattern matches.

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D3930 | An unmapped workflow in an admitted repository: what does launch do? | Default entry's job when the workflow states no image or names the default; refuse otherwise, naming the fix (R1) | Also resolve `image_name` to any deployed non-default entry: the launcher picks an image no mapping recorded | **Default job**, 2026-12-10, owner: as recommended. The job is `base`'s (A3) |
| D3931 | Does `update` keep writing `workflow_images` keys whose value is the default entry? | Keep writing: a 0.38.x launcher still finds its key | Stop writing and delete: one rule (absent = default), but a teammate's 0.38.x launcher is refused for every default workflow until they upgrade | **Stop and delete**, 2026-12-10, owner. *Not the recommendation.* Followed through: `update` drops the keys and both publish doors carry the smaller map (F17); an older launcher refuses, naming `fugaro update`, until `brew upgrade`. *Amended after review:* "the default entry" is `base`, the job that always exists (A3, F2). A key naming the marked default under another name stays, because deleting it would remove that entry's jobs, which may hold executions. A `base` key is deleted only where R1 would place that workflow on `base`'s job, or the next launch would be refused for the key just deleted. Removing such a key changes no job, so a run in flight is untouched (O1) |
| D3932 | `provider_keys_served` and `stage_account_served` | Remove: they feed nothing (F3) | Move to one installation-level fact: a second spelling of the profile's answer | **Remove**, 2026-12-10, owner: as recommended |
| D3934 | A local `ws/*` entry names no provider. How is the published entry qualified? | From the provider of each `allow_repos` pattern or `repos:` entry with that owner, as an exact entry takes its entry's provider today | Write `bitbucket/ws/*` in `allow_data_to`: a grammar unlike the secret lists | **From allow_repos**, 2026-12-10, owner: as recommended. *Amended after review:* only patterns with a literal provider and owner qualify, and an owner qualified by two providers is left out until O4 is answered (R3). An owner nothing names is left unpublished and named in one warning line, never a refusal: a refusal would stall `update` |
| D3935 | Where does a pattern go in the published node, given F5? | A new member (`allow_data_patterns`) that older readers ignore: they see the exact list and refuse a pattern-only repository loudly | Patterns in `allow_data_to`, policy version 14 | **Bump the version**, 2026-12-10, owner. *Not the recommendation.* Followed through (R6): `validAccounts` takes a pattern (literal provider and owner) at 14 and refuses one below. Every reader at 13 refuses a 14 node: an older CLI until `brew upgrade`, an older job image at its next bootstrap until its rebuild, and a version-13 service in the window `update` names (F21) |
| D3937 | Amend D3808 so `claude_accounts.<n>.allow_data_to` takes `ws/*`? | Amend: the secret lists' grammar (literal owner, `*` inside a segment, no bare `*`) | Keep exact: item 3 drops and every new repository edits the account | **Amend**, 2026-12-10, owner: as recommended. D3808 is amended; no-repo-credential-tie's reconciliation points here |

## Open tensions and items

- **O1.** Confirm the D3931 and D3934 amendments above (owner).
- **O2.** Order with no-repo-credential-tie (F12). These are separate plans, so there are no graph edges: whichever task merges second rebases. Its T4 and this T1 share `project_job.go`, its T9 shares `localcfg.go` with T3b and T9 here, and its R1 shares T5a's and T5b's files.
- **O3.** no-repo-credential-tie R1 also bumps the version, but it is that plan's release N+1. If it ships in the same release as T5a, the two share 14; if it ships later, R1 takes 15.
- **O4.** An owner named by literal `allow_repos` patterns on two providers (`bitbucket/ws/*` and `github/ws/*`) may be two different principals. The plan leaves such a local `ws/*` out with a warning (R3). Owner: keep that, or publish it once per provider, which lets the reach grow silently when `allow_repos` gains a provider.

## UNVERIFIED

- **U2.** Which of the 66 non-test files that read `lc.Repos` misbehave for a repository with no entry (watch, doctor, budget display). Settled by I1's end-to-end test; each one found is named in its pull request and becomes its own task, not a fix inside I1.
- **U3.** Whether a GitHub pattern (`github/acme/*`) behaves the same end to end. Check 1110 covers Bitbucket only.
- **U4.** Whether the issue's own installation (project belong) names its shared account in a profile's `claude_accounts` (F22). If it does, a pattern-only repository is refused there until no-repo-credential-tie retires that list. Settled by the owner's config or Check 1110.
