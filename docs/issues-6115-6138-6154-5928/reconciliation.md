# Reconciliation: four issues (#6115, #6138, #6154, #5928)

Checked against `origin/main` at `96e6e9e80b` on 2026-12-22. Where this document disagrees with `spec.md`, it wins.

## Capability map

The four issues share no code and no consumer: each is its own module, and the plan builds them side by side.

| Module | Issue | Responsibility | Depends on |
| --- | --- | --- | --- |
| `claude-login-hint` | #6115 | `accounts add --claude` keeps the paste and says to clear the scrollback | — |
| `project-destroy` | #6138 | `fugaro project destroy`: retire a project, its cloud side and this machine's files | — |
| `publications` | #6154 | Out of this plan (D4844) | — |
| `policy-fail-closed` | #5928 | An unclassified policy member counts as a loosening; the remaining update stages write with nobody present | — |

## Assumptions

- A1. "The owner" of #6138 is a person at their own terminal who holds the GCP Owner role on the project; no Fugaro code checks the caller's IAM identity, and GCP refuses a delete the caller may not make.
- A2. A project "Fugaro created" is one `setup --create-project` made; a project setup adopted (`fugaro_created=adopted`) was made by the owner and is a project Fugaro was installed into (F12).
- A3. #5928's "fail closed" applies to the policy node's publish only, not to the project layer or to `settings set` at a terminal.
- A4. The output format and flags of `claude setup-token` are Anthropic's and undocumented here (U1).

## Findings

### `claude-login-hint` (#6115)

- **F1 (Rule).** #6115 asks for the pty capture that the accounts-add design considered and the owner declined: D862 was answered on 2026-10-31 with the alternative (a), the login on the owner's own terminal then one hidden paste, knowing the token is printed (`docs/accounts-add/reconciliation.md`, D862 and row E5; `docs/accounts-add/spec.md` §3.1 steps 4 and 5, §3.2 "What this path does not promise"). The issue is a request to reopen D862, not a gap. Answered by D4840: D862 stands.
- **F2 (Exists).** `runClaudeLoginBinary` (`internal/cli/accounts_add_login.go`) runs `claude setup-token` with no shell, inheriting the terminal, and gives the child the real file under any log tee, so no log holds the token. `accountsAddClaudeRun` then falls through to the paste, read by `readHiddenRaw` (`internal/cli/secrets_hidden.go`) through `accountsAddConverge` and `accountsAddStoreSecret` (`internal/cli/accounts_add_converge.go`).
- **F3 (Exists).** `github.com/creack/pty` is in `go.mod` for tests only, and that line is pinned by `consoleGoModRequireBaseline` (`internal/cli/docs_console_boundary_test.go`). With D4840 neither moves.
- **F4 (Gap).** Nothing tells the owner the token is still in the scrollback. One line after "stored" closes the cheap part of the issue (D4840).

### `project-destroy` (#6138)

- **F5 (Gap).** No command retires a project. The `project` family (`newProjectCmd`, `internal/cli/project_cmd.go`) has no destroy, teardown or uninstall. `docs/how-to/offboarding.md` removes one repository by hand, and says registries carry `prevent_destroy`, which D3430 changed (they are recreatable).
- **F6 (Exists).** The destroy machinery exists: `(*TF).PlanDestroy` (`internal/infra/tf/tf.go`), the whole-root retirement (`internal/cli/init_retire.go`, and the `retireWholeRoot` and `retireFromStateOnly` fields in `internal/cli/init.go`) and `PrepareRepoDestroyWorkdir` (`internal/infra/repodestroy.go`), which writes a root with no resources so Terraform plans a destroy from the state alone and `prevent_destroy` in the configuration does not apply. Jobs whose state says `deletion_protection=true` are taken out of the state and deleted through the Cloud Run API. Destroy reuses this pattern.
- **F7 (Wrong).** "The installation and repository roots" are not today's roots. The repository root left the binary (D3451); the roots are `installation`, `firebase`, `compute` and `workspace` (`terraformRoots`, `internal/infra/workdir.go`), plus `fugaro/managed` on a managed project, and `fugaro/repos/<slug>` states only on older installations.
- **F8 (Rule).** The installed-into path deletes what D3430 calls irreplaceable: the runs bucket (`prevent_destroy`, `force_destroy=false`, versioned), the Realtime Database, the secrets (`credentials.tf`, `licence.tf`, `orchestrator.tf`), the state. D3431 allows an irreplaceable delete only in its own command, refused to agents: this is that command. Answered by D4841 (amended after review): what Fugaro made goes.
- **F8a (Gap, found in review).** Setup adopts what it finds: discovery takes any active default Realtime Database instance with no mark (`internal/infra/discover_firebase.go`), the Firestore default database is created over the API (`firestoreStep`, `internal/cli/init_firebase.go`) where it may already exist, and `google_project_iam_member` grants people roles they may have held before. Destroying from state would delete the owner's own data and roles. On the installed-into path the Realtime Database instance and people's grants, which are in the state, are taken out of it and left; the Firestore default database is not in the state (only its indexes are) and is left untouched; destroy names all three (D4841).
- **F8b (Gap, found in review).** The runs bucket and the MCP auth store bucket have `force_destroy = false` (`modules/installation/bucket.tf`, `mcpauth_store.tf`): a destroy from state fails on a non-empty bucket. The buckets are emptied before the roots are destroyed.
- **F9 (Exists).** The state buckets live inside the project and Terraform does not manage them: `fugaro-tfstate-<gcp>` (`StateBucketName`, `internal/infra/tfvars.go`, which takes the config's own state bucket first) and, managed, `fugaro-managed-tfstate-<gcp>` (`ManagedStateBucketName`, `internal/managed/statebucket.go`). A bucket named by the config is deleted only after `CheckStateBucket` (`internal/infra/statebucket.go`) confirms it is this project's and Fugaro's. On the installed-into path they are deleted last; on the created path the project's deletion takes them.
- **F10 (Rule).** The `fugaro_created` label (`CreatedLabelKey`, `internal/infra/projectcreate.go`) is forgeable by anyone with `projects.update` (`docs/more-fixes-after-0-45-1/reconciliation.md` F29; `markCreated` and `confirmResumedMark` in `internal/cli/init.go`). Deleting a whole project on the label alone would let such a person aim destroy at a project. Review found that the creation mark does not prove creation either: `markCreated` writes the same managed fact for a created, an adopted and a resumed project, `fugaro managed flag` writes it on any project, and `Marker` (`internal/infra/managed/marker.go`) has no created field. So the label is what tells created from adopted. Answered by D4842: the owner accepts that (label and mark are enough).
- **F11 (Gap).** The Firebase project can be a separate project (`--firebase-project`, `localcfg` `FirebaseProject`). Deleting the GCP project does not delete it, and `markCreated` never marks it, so it can never carry D4842's evidence (R4).
- **F12 (Exists).** `fugaro_created=adopted` marks a project the owner made and setup moved into; deleting it whole would delete the owner's own project. It takes the installed-into path (A2, D4842).
- **F13 (Wrong).** The machine's files are not the ones the issue lists: in `localcfg.ProjectsDir` they are `<name>.yaml`, `<name>.local.yaml`, `<name>.repos.yaml` (the legacy `<name>.layer.yaml`), `<name>.pending.json` (`apply.PendingFileSuffix`) and the backups `<file>.bak-<stamp>` (`ownBackupRE`, `internal/cli/backup_prune.go`). The project also appears in `checkouts.json`, `update.json`, `default-project.json`, the layer, shared, check and recipe caches, and the Terraform workdirs under the state directory (`InstallationWorkdir`).
- **F14 (Exists).** The orchestrator daemon drops a project whose config is gone: `orchestratorSupervisor.cycle` (`internal/cli/orchestrator_all.go`) lists the projects each cycle and stops the dropped ones (`stopDropped`). Nothing to remove from the login unit. Removing the config before the cloud delete would lose what a failed delete needs to retry (R2).
- **F15 (Exists).** Runs in flight: `runsInFlight` and `inFlightRegistry` (`internal/cli/project_cmd.go`) read the RTDB registry, filtering stale entries.
- **F16 (Gap).** Open pull requests need the host: `runs ls` states cannot tell open from merged. `ListOpenPRLabels` (`internal/gitprov/labels.go`) cannot serve: its `OpenPR` carries no head branch, and on Bitbucket it returns nothing. The provider's `PullRequest(ctx, number)` (`internal/gitprov/gitprov.go`, `PRInfo.State`) works on both hosts: destroy takes the pull request numbers from the project's run records and asks the host for each one's state. Answered by D4848.
- **F17 (Rule).** The issue says destroy "asks nothing". The owner ruled otherwise for this command (D4843, not the recommendation): it reads the Firebase project's ID at the owner's terminal. That is a new exception to the no-prompt policy (`docs/no-prompt-policy/`, D1540, and `CLAUDE.md` "Fugaro asks for nothing", which names typing a name back). The exception, its fence and the lint allowance are recorded where the policy lives (task NP).
- **F18 (Exists).** The agent-session fence is `AgentSessionRefusal` (`internal/cli/agentsession.go`); the no-terminal read is fenced by `initflow.NeedsTerminal`; stdin reads are allow-listed in `internal/cli/noprompt_lint_test.go`.
- **F19 (Exists).** Git credentials to name at the end: `lc.BitbucketTokens[].Name` and each repository's `GitHubAppID`. No GitHub App installation ID is held locally, so destroy names the App, not the installation.
- **F19a (Exists, corrected in round 2).** Membership: `lc.Workspace` names the workspace a project belongs to (a member project is its own GCP project), and `lc.WorkspaceMembers` is the workspace owner's member table, keyed by member projects (`internal/localcfg/localcfg.go`). A teammate's machine on the owner's installation selects the published shared config, which has no file (`refuseSharedWrite`, `internal/cli/project.go`). Destroy refuses in three cases (D4849): the shared config is selected; the member table has any entry; or the project is a member of a workspace, naming `fugaro workspace project rm`.
- **F20 (Gap).** Docs: the CLI reference is generated (`go run ./ee/clidoc`, checked by `TestCliReferenceNamesEveryCommandAndFlag` and `TestCoreCommandsAreInTheReference`); `docs/how-to/offboarding.md` gains the pointer; the plugin's skill test resolves any command a skill names.

### `publications` (#6154)

- **F21 (Rule).** "Artifacts" is taken: the run record's `artifacts` (`Artifacts []ArtifactFile`, `internal/runstore/runstore.go`), outcome `artifacts` in `result.schema.json`, `fugaro artifacts`, recipe `mode: artifact`. Reusing the name retypes a wire field. The owner's remark (2026-12-22): nobody uses artifacts yet, so the meaning may be widened while keeping the current one. Recorded for the separate spec (D4844).
- **F22 (Rule).** Workflow secrets reach the agent's own environment today (`fetchWorkflowSecrets`, `internal/runner/workflowsecrets.go`, then `agent.BuildEnv`), and the build scripts, package hooks and `$HOME` dotfiles a publish would run are the agent's to edit on its branch. A publish credential is therefore exposed to agent-written code whatever the runner does; the boundary is the registry-side deploy user. Recorded for the separate spec (D4844).

### `policy-fail-closed` (#5928)

- **F23 (Exists).** `(*policyMigration).loosening` (`internal/cli/init_policy_publish.go`) compares the fixed `policyCeilingMembers` (budget and orchestrator ceilings, decision models), plus the egress, continue, account, follow-up and craft widenings. Every other member counts as widening nothing. Its doc comment says so on purpose ("none of them is a ceiling a publish raises"); `docs/policy-migration.md` repeats it. Both change with D4845.
- **F24 (Exists).** The members the issue names can loosen: adding a `verifier_accounts` entry admits it, removing a `review_floor` level lowers the floor, lowering a `model_prices` entry lets more through the budget, `bitbucket_api_roots` is an egress target; `routing` moves where calls are served. `policyConfigDrift` already diffs the node member by member, and `projectpolicy.knownTopLevelKeys` lists every member. The fail-closed rule is "a member the owner's edits change, and no classifier of its own covers, is a loosening" (D4845).
- **F24a (Gap, found in review, rewritten in round 2).** `withDerivedMembers` and `derivedMembers` (`internal/cli/init_policy_migrate.go`) copy `bitbucket_token`, `bitbucket_tokens`, `bitbucket_api_roots`, `verifier_accounts` and `accounts` from the local config onto the node before `Migrate`, and `m.node` and `m.pub.pol` are both built from that same base. So a rule that diffs only the owner's edits can never see a first `verifier_accounts` or `bitbucket_api_roots` entry, and a migration-only update (`m.pub == nil`, where `loosening` returns nil) publishes them with nobody present: the fail-open #5928 is about. The judgement is therefore between the **published node migrated with no local-config input** (the `Migrate(raw)` path `withoutEdit` takes) and what this update would write, derived members included, on the migration-only path too. Members the release's migrations write are on both sides and never count: `Migrate`'s own (the version) and the CLI's node migrations outside it, such as `nodeGradeMigration` (`internal/cli/update_grades_migrate.go`, `model_grades` to `engines`), which the baseline applies too (found in round 3). "Differs" is measured on the decoded, normalised member, never on bytes. A member an existing classifier reads (the ceiling members, image egress, pause continue steps, accounts, follow-ups, crafts) is classified only for the parts that classifier reads; the rest of it is judged like an unknown member.
- **F24c (Gap, found in round 3).** Two migrations cannot finish with nobody present under F24a: where `withoutEdit` returns nil because the node needs its derived block (`policyNodeNeedsDerived`: an old Bitbucket allow-list with no token block, a named account with no `accounts` block), and where `Migrate(raw)` fails though `Migrate` of the derived node succeeds. Both fail closed: with no terminal the publish is cut and the update names `fugaro update` (O3).
- **F24d (Gap, found in round 3).** `loosening` also feeds the managed gate (`internal/cli/update_managed.go`) and `refuseGrantsInAnAgentSession`: an agent's `fugaro update` on a managed project is now refused for a derived member during a migration (O3). The image members differ on most updates and are what Check 980's unattended update publishes; they are exempt by D4850, and image egress keeps its own classifier.
- **F24b (Gap, found in review).** With no terminal the migration writes the whole loosening when `grantOnly` (`internal/cli/init_policy_publish.go`) holds, and `grantOnly` treats anything outside the three named classifiers as a grant. The unknown-member loosenings must make `grantOnly` false, or they are waived as grants.
- **F25 (Gap).** The craft-effort publish (`update_effort_publish_stage.go`, landed after #5927) writes the node through `confirmOwnWrite` and never asks `loosening()`: a second fail-open path. Efforts live under the crafts, whose classifier (`policyCraftWidening`) judges credentials, pools and grades but not efforts, so the unknown-member rule never sees a raised effort either: the craft classifier learns it, for crafts' and engines' efforts alike. The stage has no `*policyMigration`, so the classifier it calls is a function over two policies that P1 exposes. Answered by D4847.
- **F26 (Exists).** `cutTo` (`internal/cli/init_policy_migrate.go`) and D4405 (`docs/fixes-after-0-42-2-followups/reconciliation.md`): with no terminal the loosening edit is left out, the migration lands, one line names `fugaro update`. Under D4845 a scripted `settings set model_prices` with no terminal is cut the same way: a behaviour change the docs say.
- **F27 (Exists).** The seven `confirmStageWrite` callers all remain (`init_layer_stage.go` `confirmWrite`, `repo_images_retire.go`, `update_keys.go` `copyPlan.confirm`, `update_route.go`, `update_version_stamp.go`, `init_policy_migrate.go` clone-URL import and `confirmReseed`). All run as `fugaro update` stages, so any can stop Check 980 on an update that has something for it to write. Only the layer's publish loosens: the project layer is every repository's base. The re-seed replaces local edits, after a backup (D854). Answered by D4846.
- **F28 (Gap).** Tests: no `looseningTail` case passes `yes` with no terminal (only the internal converges set it), and none covers `--json` with no terminal, which falls through to `confirmStageWrite` and refuses (`NobodyIsAtTheSession` needs `!c.JSON`).
- **F29 (Wrong).** `confirmWidening` (`internal/cli/update_workspace.go`) prints `⚠ CONFIRM (project …)` before its switch, in every arm, though only the `Ask` arm asks. `confirmStageWrite` prints its banner in the `Ask` arm only: copy that shape.
- **F30 (Exists).** `restoreAsk` (`internal/cli/update_managed.go`) sets `c.Ask`; on an unmanaged project `--ask` with no terminal therefore writes, matching `initflow.AskUnmanaged`. `docs/policy-migration.md` does not say so: one sentence.
- **F31 (Exists).** Nothing in #5928 is fixed on main yet.

## Decisions

| # | Module | Question | Recommendation | Answer (2026-12-22) |
| --- | --- | --- | --- | --- |
| D4840 | `claude-login-hint` | Reopen D862 and capture the token under a pty? | Keep D862; after storing, one line tells the owner to clear the scrollback | **As recommended.** D862 stands; a pty, prefix matching and the Windows question stay closed |
| D4841 | `project-destroy` | On a project Fugaro was installed into, what goes? | Everything: every root destroyed from state with an empty configuration, protected jobs out of state and deleted through the API, buckets emptied, state buckets last | **As recommended** (2026-12-22). **Amended after review, confirmed by the owner the same day:** only what Fugaro made goes. What setup adopted or cannot be shown to have made (the default Realtime Database, the Firestore default database, people's role grants, F8a) is taken out of the state, left, and named in the closing lines |
| D4842 | `project-destroy` | How does destroy know Fugaro created the project? | `fugaro_created=true` **and** the creation mark setup wrote in the runs bucket; `adopted`, or either missing, takes the installed-into path | **As recommended.** Review found the mark proves no creation (F10); asked again on 2026-12-22, the owner ruled label and mark are enough |
| D4843 | `project-destroy` | What must the owner type, with no prompt? | `--project <name>` plus the GCP project ID as an argument | **Not the recommendation:** the owner types the Firebase project's ID (confirmed 2026-12-22: the ID `--firebase-project` takes, not the display name) **at a prompt**, at their own terminal. Recorded as an exception to the no-prompt policy (F17): with no terminal, in an agent's session or under `--json` it refuses at once naming why; a mismatch refuses and deletes nothing |
| D4844 | `publications` | #6154's seven points | — | **Out of this plan**: the owner deals with #6154 separately. F21 and F22 and the owner's naming remark go to that spec |
| D4845 | `policy-fail-closed` | How does `loosening()` fail closed? | Any top-level member that differs and has no classifier counts as a loosening, so a new member fails closed by default | **As recommended.** A scripted `settings set` of such a member with no terminal is now cut, and the docs say so |
| D4846 | `policy-fail-closed` | The seven `confirmStageWrite` callers with no terminal | Six write with one info line (the re-seed names its backup); the project layer's publish is cut and names `fugaro update` | **As recommended** |
| D4847 | `policy-fail-closed` | The craft-effort publish skips the classifier | Route it through the same classifier | **As recommended** |
| D4848 | `project-destroy` | How are the open pull requests listed? | Ask the host, one list per enrolled repository, matched against the project's runs; a host failure prints the repository as unknown and does not refuse | **As recommended.** Amended after review (F16): the host is asked per pull request number the run records hold, not per repository |
| D4849 | `project-destroy` | A workspace with other members, or a member's machine | Refuse, naming the owner; nothing deleted | **As recommended.** Mapped to the code in round 2 (F19a) |
| D4850 | `policy-fail-closed` | Found in review round 2 (F24a): the image members (`image_catalog`, `image_map`, `repo_images`, `workflow_images`) differ on most updates; count them as loosenings? | Exempt them: they publish with nobody present as today, image egress keeps its own classifier; every other member, derived or not, fails closed | **As recommended** (2026-12-22). Check 980 keeps passing |
| D4851 | `policy-fail-closed` | O3: the two unattended cases F24c and F24d stop at the policy step | Exempt what the release's own migration copies of what the node already allowed; a new entry still fails closed | **Not the recommendation** (2026-12-22): accept the stall. Those installations need one `fugaro update` at a terminal; the update says so in one line |
| D4852 | `project-destroy` | O4: Fugaro's own data in the Realtime Database and Firestore destroy leaves | Delete only the paths Fugaro writes; the databases and other data stay | **As recommended** (2026-12-22) |
| D4853 | `project-destroy` | O5: another machine's orchestrator daemon | A follow-up | **As recommended** (2026-12-22): issue #6355 |
| D4854 | `project-destroy` | O1: NP's amendment of `CLAUDE.md` and the no-prompt policy | One `CLAUDE.md` sentence plus a dated amendment in `docs/no-prompt-policy/` | **As recommended** (2026-12-22); the owner sees the exact text in NP's pull request |
| D4960 | `policy-fail-closed` | With no terminal, outside an agent session, what may a command publish? (amends D4845, 2026-12-23) | The member(s) it names or edits | **As recommended.** Entry by entry. A list is the node's, plus what the command adds, minus what it removes (owner, 2026-12-23); what was already waiting is cut, waiting grants included (owner, 2026-12-23: this narrows D1542's "grants are written either way" for such a command); no classifier is waived; `update`, `apply` and agent sessions stay fail-closed |

### D4960: what each command publishes

With no terminal and outside an agent session, beside the release's migration and the image members, a grant command included:

| Command | Its own edit |
|---|---|
| `models provider add`, `set`, `rm`; `models price set`; `models add`, `rm` | its provider, price and routing entries |
| `accounts add`, `rm` | its account and pool entries, and what derives from them |
| `accounts craft`, `access`, `cascade`, `pool` writes | its edit; a classified raise is cut |
| `accounts alias set`, `rm`; `accounts switch` | the account choice it makes; a waiting choice or grant is cut beside it, and no classifier but the account choice's own is waived (D2097) |
| `project binaries allow`, `deny`, `max-bytes` | `binaries` |
| `secrets set` (API root, expiry, rotation) | `bitbucket_api_roots` and what derives from it |
| `settings set`, `unset` (local layer); `project repos set` | the key it set |
| `project repos add` | its entries |
| `image add`, `set`, `rm`; `workspace project add`, `rm`; `workspace cap set` | its edit |
| `models use`, any `--layer project` write | nothing |
| `update`, `setup`, `upgrade`, `apply` | nothing |

## Resolutions

- R1. Destroy refuses while a run is in flight (the issue; F15), naming the count. Before the cloud side it pauses the cloud orchestrator's scheduler job (`google_cloud_scheduler_job.orchestrator_tick`, `modules/installation/orchestrator.tf`) and reads the registry again, since that job or another machine can launch in between.
- R2. Order: refuse checks, inventory, typed ID, then set `orchestrator_daemon: false` in the project's config (the daemon stops at its next cycle, F14), the second in-flight read, then the cloud side (buckets emptied, roots destroyed, state buckets last, F8b, F9), then this machine's files (F13). A cloud failure leaves the config in place for a retry and says so; on a retry, a project already pending deletion and a resource already gone count as done.
- R3. The created path states the 30-day restore window in one line; the installed-into path has none and says so.
- R4. A separate Firebase project is never deleted (it never carries D4842's evidence, F11); only what Fugaro made in it goes, as on the installed-into path, also when the GCP project itself is deleted whole (the firebase root is destroyed from state first, since its state goes with the GCP project), and destroy names the project as a step for the owner.
- R5. Destroy ends with the git credentials to revoke, by name (F19), and the GitHub App by ID.
- R6. #5928's missing tests (F28), the banner (F29) and the `--ask` sentence (F30) have one answer each and are tasks, not decisions.
- R7. Owner ruling, 2026-12-22 (amends D4845): reach added to `provider-key`, `anthropic-key` or `bitbucket_token.allow_repos` is no loosening when the published `allow_repos` already admits the repository, so an enrolment does not stall the next unattended update. Named accounts, and a block the node does not carry, stay strict.

- R7 (the owner's ruling of 2026-12-22, amending F8 and D4841). On the installed-into path destroy also deletes the secrets Fugaro created through the API, which no Terraform state holds: only those whose name and labels are what the creating code writes for this project. Any other that looks like Fugaro's is named as left in place. They go after the roots and before the state buckets; no value is read. On the created path the project's deletion takes them.

## Open tensions and items

All answered on 2026-12-22: O1 by D4854, O3 by D4851, O4 by D4852, O5 by D4853. O2 is recorded, not open: D4842 rests on a forgeable label (F10) by the owner's ruling; someone who may update the project's labels can relabel an adopted project `fugaro_created=true`, and destroy would then delete it whole.

## UNVERIFIED

- U1. Whether `claude setup-token` has a machine-readable output (only relevant if D862 is ever reopened). Anthropic's documentation settles it.
- U2. Whether the default Realtime Database instance can be deleted or only disabled through the API. Settled by Check 1591.
- U3. Whether a project carries a lien that blocks `projects.delete`. Settled by Check 1590.
- U4. Whether `providers` can ever differ in a publish (`policyConfigDrift` leaves it out on purpose). Under D4845 it fails closed either way.
- U5. Whether a run still executing when its project is deleted leaves anything behind; R1 makes it moot for a fresh registry, but a stale entry is filtered.
