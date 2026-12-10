# Reconciliation: a workspace pattern is a whole enrolment

Checked against `main` at `47b6cf8379`, 2026-12-10. Where this disagrees with [spec.md](spec.md), this wins.

**Numbers taken:** decisions D3930 to D3949 (D3930, D3931, D3932, D3934, D3935 and D3937 used; highest on `main` before: D3911), findings F1 onward, Checks 1110 to 1119 (1110 used; highest before: 1103).

One capability, not decomposed: the three items are one enrolment path, and F4 shows two of them are one change.

## Assumptions

- A1. "A repository the allow-list admits" is `projectpolicy.AdmitRepo(p.AllowRepos, canonical)`, patterns included.
- A2. The rule is provider-neutral. The issue's case is Bitbucket; nothing here is written for Bitbucket alone (U3).
- A3. "The default entry" is the entry `jobModelDefaultEntry` resolves: the catalog's default, else `config.DefaultCatalogEntry`.
- A4. A pattern-admitted repository wants the default image. One that needs a non-default entry is named in `allow_repos` (R2).

## Spec concept, what the repository already has

| Spec | Repository |
| --- | --- |
| Default entry's profile job | Deployed and placed already: `ProfileJobEntries` always holds the default entry; the runner's `profileJobCandidates` reads it |
| Unmapped workflow refused | `launchProjectJobFor` (`internal/cli/project_job.go`), `noProfileJobRefusal` |
| Mapping dropped on `provider_keys_served: false` (`jobModelUnservedRepo`) | Gone: #5183 (v0.38.1) keeps the mapping always (`jobModelSwitch`) |
| Served fact per repository | `localcfg.Repo.ProviderKeysServed`, `StageAccountServed`, written by `recordCredentialsServiceReady` |
| Secret lists' grammar | `config.invalidAllowDataToEntry`, `matchRepoPattern` |
| Account reach | `projectpolicy.DeriveOwnAccounts` → `canonicalReach`; enforced by the service with `AdmitRepo(acct.Reach(), R)` |

## Findings

- **F1 (Exists).** Item 2's bite is fixed. #5183 removed `jobModelUnservedRepo` and the D3604 gate; `jobModelSwitch` keeps every mapping and only names an unbuilt entry. The per-repository facts remain (F3).
- **F2 (Exists).** Item 1 is launcher-only. The installer deploys a profile job for the default entry on every installation (`ProfileJobEntries`), and the runner places a run on it (`profileJobCandidates`). No runner or `internal/infra` code reads `WorkflowImages` for placement.
- **F3 (Exists).** `provider_keys_served` and `stage_account_served` feed nothing deployed. Since J5c, `RepoRootSpec` empties the per-repository workflow set before the tfvars, so `repoCtx.providerKeysServed` reaches no job. A profile launch takes the fact from the profile (`credentialsServiceLaunchEnv` → `infra.CredentialsServiceServesProfile`). `StageAccountServed` is always written false.
- **F4 (Gap).** Items 2 and 3 are one change. `DeriveOwnAccounts` publishes an account's reach as the repositories `allow_data_to` names *that have a `repos:` entry with a provider* (`canonicalReach`), and the provider key's reach as every repository with an entry. A pattern-only repository reaches no account and no provider key. With item 1 alone, its run launches and halts at the credentials service.
- **F5 (Rule).** The published node refuses a wildcard in `accounts.<n>.allow_data_to` and `allow_repos` on every decode (`validAccounts`, called from the policy decode), so a pattern in today's fields breaks every reader at version 13. → D3935.
- **F6 (Rule).** Item 3 reverses D3808 (no-repo-credential-tie, "keep exact", answered 2026-12-08). → D3937.
- **F7 (Exists).** The service already matches patterns. It admits by `AdmitRepo(shared.AllowRepos, R)` and `AdmitRepo(acct.Reach(), R)` (`internal/credsvc/cascade.go`, `workspace.go`). Its Bitbucket read admits by the allow-list (`admittedBodyRepo`). Only the derivation and the decode change.
- **F8 (Gap).** The local matcher is exact: `config.ClaudeAccount.AllowsData` is a case-folded equality. It is the launcher guard's and `canonicalReach`'s test.
- **F9 (Gap).** `update` never reads a pattern-only repository: `readEnrolledRepos` lists the local config's names and the allow-list's concrete names, and returns patterns unexpanded (update-from-anywhere R19). Such a repository gets no mapping and no read of its `fugaro.yaml` from `update`. Its base branch and workflows come from the checkout at launch, which is enough for the default image. A non-default entry needs the repository named (R2).
- **F10 (Exists).** Launch already counts allow-list admission as enrolment (`project_status.go`: "neither this machine's config holds it nor does the published allow-list admit it"; `profileAdmissionRefusal` → `AdmissionRefusal`).
- **F11 (Gap).** `config.ValidateClaudeAccounts` holds `allow_data_to` to `repoSlugRE` (exact). The secret lists use `invalidAllowDataToEntry`.
- **F12 (Gap).** no-repo-credential-tie has unmerged tasks on the same files: T4 (launcher guard reads reach), T5 (runner guard), T9 (`repos.<r>.claude_accounts` retired), R1 (drop the mirror). They write `accounts.go` and `accounts_own.go`, which this plan's account tasks write too.
- **F13 (Exists).** The Bitbucket token's reach is not this spec's: D3911 (git-credentials-through-service) makes an absent list every repository.
- **F14 (Wrong, in the spec).** "On 0.37 it falls back to the per-account job" no longer applies: J5d-a removed that job, and 0.38.0 refuses.

## Resolutions

- **R1 (D3930).** In `launchProjectJobFor`, a workflow with no `workflow_images` key runs on `ProfileJobName(profile, defaultEntry)` when it states no `dockerfile:` or `image:` block and `catalog.JobImage` answers the default entry, `SourceRepo` or `SourceBase`. Anything else is refused: `<repo> workflow "<w>" runs a non-default image: add <provider>/<owner>/<name> to allow_repos, then run fugaro update`.
- **R2.** A pattern-only repository has no `repos:` entry and needs none for launch, account reach and provider-key reach. `update` keeps reading only concrete names (F9). A non-default entry stays the case that needs the repository named.
- **R3.** The provider key's reach becomes the project's `allow_repos` for that provider, patterns included, as D3804 already answered ("every repository the project's `allow_repos` admits"). The code's narrower "every enrolled repository" goes. The service intersects with `allow_repos` anyway (F7), so this widens nothing the project does not admit.
- **R4.** `ClaudeAccount.AllowsData` moves to the secret lists' matcher (`matchRepoPattern`), and `ValidateClaudeAccounts` to `invalidAllowDataToEntry`.
- **R5 (D3931, D3932).** The local config's retired keys (`provider_keys_served`, `stage_account_served`, and every `workflow_images` key whose value is the default entry) are stripped by `update` and ignored by the parser, following the retired-key pattern of #4893.

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D3930 | An unmapped workflow in an admitted repository: what does launch do? | Default entry's job when the workflow states no image or names the default; refuse otherwise, naming the fix (R1) | Also resolve `image_name` to any deployed non-default entry: the launcher picks an image no mapping recorded | **Default job**, 2026-12-10, owner: as recommended |
| D3931 | Does `update` keep writing `workflow_images` keys whose value is the default entry? | Keep writing: a 0.38.x launcher still finds its key | Stop writing and delete: one rule (absent = default), but a teammate's 0.38.x launcher is refused for every default workflow until they upgrade | **Stop and delete**, 2026-12-10, owner. *Not the recommendation.* Followed through: `update` drops the keys and the publish carries the smaller map. A run in flight is unaffected, since no runner code reads the mapping (F2). An older launcher refuses, naming `fugaro update`, until `brew upgrade` |
| D3932 | `provider_keys_served` and `stage_account_served` | Remove: they feed nothing (F3) | Move to one installation-level fact: a second spelling of the profile's answer | **Remove**, 2026-12-10, owner: as recommended |
| D3934 | A local `ws/*` entry names no provider. How is the published entry qualified? | From the provider of each `allow_repos` pattern or `repos:` entry with that owner, as an exact entry takes its entry's provider today | Write `bitbucket/ws/*` in `allow_data_to`: a grammar unlike the secret lists | **From allow_repos**, 2026-12-10, owner: as recommended. An owner with no admitting pattern or entry is a publish refusal naming the owner |
| D3935 | Where does a pattern go in the published node, given F5? | A new member (`allow_data_patterns`) that older readers ignore: they see the exact list and refuse a pattern-only repository loudly | Patterns in `allow_data_to`, policy version 14 | **Bump the version**, 2026-12-10, owner. *Not the recommendation.* Followed through: version 14, its `VersionSince` row, `validAccounts` takes a pattern at 14 (owner segment literal, as R4). Every reader at 13 refuses a 14 node: an older CLI until `brew upgrade`, an older job image until its rebuild (the 0.38.0 bump to 13 took the same path), and a run in flight only if it re-reads the node (U1) |
| D3937 | Amend D3808 so `claude_accounts.<n>.allow_data_to` takes `ws/*`? | Amend: the secret lists' grammar (literal owner, `*` inside a segment, no bare `*`) | Keep exact: item 3 drops and every new repository edits the account | **Amend**, 2026-12-10, owner: as recommended. D3808 is amended; no-repo-credential-tie's reconciliation gets a pointer here |

## Open tensions and items

- **O1.** D3935 and the in-flight HARD RULE meet at U1. If a run in flight re-reads the policy node, version 14 refuses it, and the version task must make the run keep its bootstrap read. The task's acceptance holds `TestUpdateLeavesARunInFlightRunning`.
- **O2.** Ordering with no-repo-credential-tie (F12). This plan's account tasks follow its T9 and R1 on the shared files; edges in the plan.
- **O3.** no-repo-credential-tie R1 also bumps the policy version and writes the same four files as T5. Both land in one bump to 14; whichever merges second takes the other's row.

## UNVERIFIED

- **U1.** Whether a running job re-reads the policy node after bootstrap (a lease, a review stage, the gateway). Settled by reading `internal/runner`'s policy reads; the version task does it first.
- **U2.** Which of the 65 non-test files that read `lc.Repos` misbehave for a repository with no entry (watch, doctor, budget display). Settled by the integration task's end-to-end test; each one found is a line in that task, not a new decision.
- **U3.** Whether a GitHub pattern (`github/acme/*`) behaves the same end to end. Check 1110 covers Bitbucket only.
