# Reconciliation: no tie between repositories and credentials

**Owner:** Dimi Paun. Spec received 2026-12-08 ([spec.md](spec.md)). Checked against `origin/main` at `f5227e1402`, 2026-12-08. **Where this disagrees with the spec, this wins.** Citations are file and symbol, never line numbers.

**Numbers taken:** decisions D3800 to D3809 (highest on `main` before: D3789), findings F1 onward, Check 1020 and 1021 (highest before: 1013).

## Assumptions

- A1. "Credentials" means the Claude accounts (`claude_accounts`, the published `accounts` block) and the pool and cascade that choose among them. Provider keys, the project's Anthropic key and Bitbucket tokens have their own allow-lists (`providers.<n>.allow_data_to`, `bitbucket_token.allow_repos`) and stay.
- A2. The project's own `allow_repos` (the enrolment of record) is not a tie: it says which repositories the project serves at all, and the service keeps reading it.
- A3. `allow_data_to` keeps its meaning and its local spelling (`claude_accounts.<name>.allow_data_to`, `fugaro accounts allow/deny`). What goes is every *second* statement of it.
- A4. One release carries the new shape and a second removes the old one (D3801).

## What the repository already has, under other names

| Spec concept | What exists |
| --- | --- |
| the account's own rule `allow_data_to` | `config.ClaudeAccount.AllowDataTo` (local config), the only source of truth; `AllowsData` matches it |
| "from the account's own record" | `projectpolicy.Account` of the published node, `accounts.<name>.allow_repos`: a derived copy of that list, under another name |
| "the repository identity the ticket carries" | the canonical repository claim, signed by the ticket route (credentials-identity-repo T2, #4953) and sent by the launcher (T7, #4965); `admittedAccounts` already receives `canonical` |
| the per-repository record | `projectpolicy.RepoPolicy` at `config/policy/repos/$slug`, written by `repoAdmissions`, `tightenAdmissions`, `widenAdmissions` in `internal/cli/project_cmd.go`, read by `RTDBPolicy.Admissions` |
| "halts with a clear reason" | `no_candidate_credentials` (`ErrorNoCandidateCredentials`, `internal/credsvc/cascade.go`) |

## Findings

- **F1 (Exists).** The service already enforces `allow_data_to`, through a derived copy. `Server.admittedAccounts` (`internal/credsvc/cascade.go`) intersects three published facts: the repository's child, `accounts.<name>.allow_repos` and the project's `allow_repos`. The middle one is the account's list; it is built from `claude_accounts.<name>.allow_data_to` by `DeriveAccounts` (`internal/projectpolicy/accounts.go`). It is the only leg that decides; the child is that list inverted.
- **F2 (Exists, nothing unique).** The child is `repoAdmissions` of the accounts block, inverted (account to repository becomes repository to accounts). Its own doc comment says it is a copy of a fact the shared node holds inverted. What it adds to the intersection: (a) a hand-edited child can narrow below the account's list (nothing documents or supports that); (b) a missing child fails closed, which is the same answer as a missing account entry once the account list is read; (c) it lets the service look up by slug, but `canonical` is already in hand at every call site (`cascade.go`, `chain.go`, `review.go`). The real safety in the neighbourhood is the third leg, the project's `allow_repos`, which closes the `project repos rm` gap; it stays (R2).
- **F3 (Rule).** The child is the part CLAUDE.md's orthogonality rule forbids: a record per repository naming credentials. It is also what prints `admits <slug>: <accounts>` (twice per repository, `tightenAdmissions` and `widenAdmissions`).
- **F4 (Exists, half done).** The service already ignores a profile's `claude_accounts` for admission (the comment on `admittedAccounts`, 2026-12-06; a pool member is admitted by its account's own list, #4963). What still reads profile lists: `DeriveAccounts` (the published list is a union of the account's own list, profiles that name it, and `repos.<r>.claude_accounts`), the subset rule at publish (`validProfileAccounts`), `accounts add/allow/switch/managed`, `doctorProfileAccountChecks`, and the per-account job deploy (`internal/infra/projectjobs.go`).
- **F5 (Gap).** Two readers other than the service use the published list: the launcher (`checkProjectJobAccountCovers`, `internal/cli/project_job.go`) and the runner (`admitStageAccount` in `agentenv.go`, `accountAdmitsRepo` in `poolchoice.go`, `projectjob.go`). A run in flight holds a runner image of the release behind: it reads `accounts.<name>.allow_repos` and, finding none, skips the member or halts. This is why the old field must stay published for one release (D3801).
- **F6 (Gap).** `Account` is strict-decoded and `validAccounts` refuses an empty `allow_repos`, so an older reader refuses a node whose accounts carry only the new field, loudly, and a run in flight on an old image stops. Same cause as F5.
- **F7 (Gap).** The workspace service reads the member's child (`Workspace.admittedOn`, `Admissions` in `internal/credsvc/scope_workspace.go`) and recovers the canonical name by searching the member's account lists for the slug (`canonicalOfSlug`). It is deployed separately from the member's CLI, so it may be a release behind; a child that vanishes under it fails its pool closed (D3801).
- **F8 (Gap).** The non-account sentinels of the axis, the project's Anthropic key and the provider key, take their published list from the *profiles that name them* (`nonAccountSlugs`). With profiles out of the picture that list needs another source (D3804).
- **F9 (Rule).** `docs/job-model/spec.md` retires the profile keys `claude_accounts` and `allow_repos`, the per-account jobs and the service's table, and J5d-b follows by plan edges. Per-account jobs still exist today and are the one place an account's token is mounted into a container, so the launcher guard (F5) stays as long as they do. This plan removes the admission and publish ties and leaves the key's deletion to job-model (D3805).
- **F10 (Exists).** `repos.<r>.claude_accounts` (`localcfg.Repo.ClaudeAccounts`, read by `PolicyRepoAccounts`) only *adds* the repository to an account's published list, after a subset check against the account's own `allow_data_to` (`deriveRepoAccounts`). It can never widen beyond `allow_data_to`; it adds nothing a repository could not get from the account's own list. Bitbucket per-repository jobs derive their token names from `config.AllowedClaudeAccounts` (the account's own list, `internal/infra/spec.go`), not from this key. `repoEntryFrom` carries it across an update today only so that an update does not erase it.
- **F11 (Exists).** Account aliases (`docs/account-aliases`) move the keys that *name* an account (craft, pool, review) and are not a repository tie; they stay. `fugaro accounts allow/deny/add/rm/switch` edit the account's own `allow_data_to`; they stay, minus the profile coverage checks. `--pool` and pool members already use the account's own list (#4963).
- **F12 (Gap).** `credentials-identity-repo` T8 to T11 (service drops the job-account table) wait on a release and one identity lifetime. This plan does not depend on them: `canonical` already reaches `admittedAccounts` by the table-or-claim route. It must be read with them for the workspace path (F7).
- **F13 (Gap).** The database rules grant the repository's run token a read of `config/policy/repos/$slug` (`internal/projectpolicy/version.go`, `RulesVersion` 12). With no child the grant reads nothing. Removing it is a rules republish for no safety gain (D3809).
- **F14 (Wrong, in the spec).** "no publish output or message that pairs a repository with an account" cannot hold for the account's own record: `allow_data_to` *is* a list of repositories on an account, and `fugaro accounts ls` must be able to print it. What goes is publish and update output that is *per repository* (`admits <slug>: ...`) and the child; the account's own list is shown only by the account's own commands (D3803).

## Resolutions

- **R1.** Call-time rule after the change, in the service: for a call about canonical repository `R`, an account is a candidate iff `AdmitRepo(project.allow_repos, R)` and the account's published `allow_data_to` admits `R`. Pools and cascades filter their members by that predicate; nothing else reads a per-repository record.
- **R2.** The project's `allow_repos` leg stays (A2, F2). `project repos rm` therefore still stops a removed repository at once without touching any account.
- **R3.** The ticket's repository is the input; where a ticket carries no claim (an older launcher) the service keeps the resolution it uses today for `canonical`. No new dependency on identity-repo phase 2.
- **R4.** The refusal when no account serves the repository stays class `no_candidate_credentials`, with a message that names the repository and the one command that fixes it, and no list of accounts (D3807).
- **R4b (owner, 2026-12-09).** The release behind refuses an unknown account field and an empty `allow_repos`, so D3801(a), D3805 and D3807 take effect for the new field, the empty list and the subset rule's removal in N+1. Release N publishes the mirror alone and leaves an emptied account out of the node, which removes the 2026-12-08 update stall now.
- **R5.** The migration is `fugaro update`'s and nothing else: it publishes the node with the new field (and the mirror, D3801), stops printing per-repository lines, and in the second release deletes the children and drops the mirror. A migration test starts from an installation at the previous release, with children, with a run in flight (`docs/design/update-in-flight.md`, `TestUpdateLeavesARunInFlightRunning`).
- **R6.** Readers are lenient, writers strict (CLAUDE.md): a reader takes `allow_data_to`, else `allow_repos`, and ignores a child; the writer writes what its release says.

## Decisions

Each answer cell is empty; the owner answers by `AskUserQuestion` and the answer is recorded here with its date.

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D3800 | The published account record's field name: rename `accounts.<name>.allow_repos` to `allow_data_to` (the account's own word), or keep the published name and change only what feeds it? | **Rename.** The owner said "no `allow_repos` on an account"; one word for one thing in the config, the node and the docs. A new name is also what "a field never changes meaning" asks for, since the list now means only the account's own data rule | Keep `allow_repos`: no migration of the field, but the confusing name stays | |
| D3801 | Transition across releases: (a) two releases, the first publishing both names and writing children silently, the second dropping the mirror and deleting children; or (b) one release that cuts at once, ordered service first and policy last. | **(a).** F5 to F7: a run in flight on a previous image reads the old field, and a workspace service a release behind reads the child; (b) stops them. Costs: one release of dual write, no output | (b): simpler, but breaks a run in flight, and `update` must not (the HARD RULE) | |
| D3802 | Policy `Version`: bump to 13 in the first release, in the second, or never? | **In the second**, when the mirror drops: an older job image is then refused the node by the existing image gate instead of failing mid-run; the first release changes nothing an older reader must enforce (CLAUDE.md "unknown is not older") | Bump in the first: fences old images while the mirror makes the bump pointless | |
| D3803 | What publish and update print about accounts: (a) a count line per account (`account NAME: N repositories`), the list only from `fugaro accounts ls NAME`; (b) the full list per account in the diff; (c) nothing. | **(a).** Satisfies F14 (no per-repository line, no pair on the screen) and still shows a changed reach | (b) keeps today's diff of the account record, which names repositories next to an account | |
| D3804 | Reach of the two non-account values of the axis (project's Anthropic key, provider key) once profiles stop naming them: the key's own `project_secrets.<n>.allow_data_to` for the first, every repository the project's `allow_repos` admits for the second. | **As stated.** Matches what the service holds (one project-wide credential; no per-profile narrowing) | Keep deriving them from profiles until job-model removes the key: the tie survives for these two | |
| D3805 | The profile's `claude_accounts` key: remove it in this plan, or only cut every use of it for admission, publish and checks, and leave the key to job-model J5d-b? | **Cut the uses; leave the key.** Per-account jobs still exist and are deployed from it (F4, F9); removing it first breaks job deploy. The publish subset rule (profile `allow_repos` within an account's list) goes: the launcher guard enforces the same thing at launch (F5) | Remove the key now: wider diff, collides with J5d-b (a live task) | |
| D3806 | `repos.<owner/name>.claude_accounts` (local config): remove it, with `update` dropping the key from the local file. | **Remove.** It adds nothing the account's own list does not (F10); a reader of an old file ignores it | Keep as a per-repository narrowing: that is the tie the owner refused | |
| D3807 | An account with an empty `allow_data_to`, and the halt message: (a) `accounts add` still requires a repository, the node may carry an empty list (serves nobody), and the refusal reads `no account may serve OWNER/NAME: run fugaro accounts allow <account> OWNER/NAME`; (b) refuse an empty list everywhere as today. | **(a).** The refusal names the repository and the fix, no account list (R4); an emptied account must not stall `update` (the 2026-12-08 stall) | (b): keeps the node-wide refusal that blocked the owner's update | |
| D3808 | Wildcards in `allow_data_to`: keep exact entries only (today's rule), or admit `owner/*`. | **Keep exact.** No new behaviour in this plan (CLAUDE.md "a fix adds nothing beyond the brief") | Admit patterns: `AdmitRepo` already matches them, but the local `AllowsData` does not | |
| D3809 | The database rules' read grant for `config/policy/repos/$slug`: leave it inert, or remove it with a rules version bump. | **Leave it.** It reads nothing once the children go; removing it is a rules republish for no safety gain | Remove: cleaner rules, one more thing `update` must carry | |

D3808 is amended by [workspace-pattern-enrolment D3937](../workspace-pattern-enrolment/reconciliation.md) (owner, 2026-12-10): `allow_data_to` takes a workspace pattern.

## Open tensions and items

- **O1.** job-model J5d-b (live, #5027 for J5d-a) edits some of the same files (`internal/infra/projectjobs.go`, profile validation). Tasks that touch a file J5d-b also touches name it; whichever merges second rebases. No decision needed unless the owner wants the order fixed.
- **O2.** The console and mobile read the published node. How much of `console/src/renderer/manage/kinds/repos.ts`, `read.ts` and `screens/accountkeys.ts` reads the account's list is UNVERIFIED (U2); the console task checks first and may reduce to a test.
- **O3.** `docs/status.md` rows of `credentials-identity-repo`, `job-model` and `model-credentials-routing` are not edited here.

## Pins and tests that change

Pinned sentences move with their doc, in the doc's own task: `docs/project-claude-accounts.md` (about 37 mentions), `docs/gcp-live-checklist.md` (23), `website/content/cli-reference.md` (35), `website/content/security.md`, `SECURITY.md`, `docs/project-layer.md`, `plugin/skills/setup`, `schemas/settings.schema.json`. The tests that pin them are `internal/cli/docs_*_test.go` (run `-run Docs`), `website/test/*.mjs` and the plugin skill lint. Code tests that change with their task: `TestWorkspaceAdmitsEveryAccountInTheOwnersTableAsAPerRepositoryJob`, the `admittedAccounts` and publish-output tests, `repoAdmissions` and `update_route` tests.

## Security paths

Every task is one: the credentials service and its admission (`internal/credsvc`), the published policy and its decode (`internal/projectpolicy`), write guards and publish (`internal/cli`), `SECURITY.md`. A security reviewer reads each, and landing needs the owner's word.

## UNVERIFIED

- **U1.** Whether the workspace service is deployed by the member's `fugaro update` or by the workspace owner on another cadence. Settles D3801's reason for the mirror's length; the owner knows.
- **U2.** Which console screens read the account list and not just the account's name (O2). A grep by the console task settles it.
- **U3.** Whether the previous release's launcher (`checkProjectJobAccount`) refuses a node with the new field and the mirror present. Believed no (it reads `allow_repos`, which the mirror keeps); the migration test pins it.
- **U4.** Number blocks in open pull requests' documents: only the four open pull requests' titles were read, none is a spec with D numbers.
