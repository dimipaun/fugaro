# Reconciliation: follow-ups after job-model P4 and fixes-after-0.42.2

Checked against `main` at `4a0b172b79` on 2026-12-17. Where this disagrees with `spec.md`, this wins.

## Capability map

Five issues, each an independent fix. Approved by the owner 2026-12-17.

| Module | Issue | Responsibility | Depends on |
| --- | --- | --- | --- |
| `stale-wording` | #5816 | Text, test names and dead JSON fields still naming a profile's provider | none |
| `check181` | #5817 | The owner-run Check 181, built on profile keys and checks that no longer exist | none |
| `policy-stage-gate` | #5825 | `update`'s policy stage asks the same role as `project policy publish` | none |
| `typed-deletes` | #5826 | The typed project-name confirmations left after D4384 | none (shares `init_policy_migrate.go` with `policy-stage-gate`) |
| `accounts-rm-bundle` | #5827 | `accounts rm` removes the account's bundle entry | none |

No arrows between modules. They share files only, with each other and with tasks from `docs/fixes-after-0-42-2/` that are approved and not merged yet (A2, B3, C1, C2, D3, F1, F2). The plan orders tasks by those files.

## Assumptions

- "Removed profile flags" (#5817) means the flags job-model P4 (#5813) and P5 (#5800) took out of `project profile add`. A profile is now `cpu` and `memory` (`config.JobProfile`).
- "A fence that keeps the deletion to the owner's own session" (#5826) means the shape `raiseOwnerOnly` already has (`internal/cli/budget.go`): refused in a coding agent's session with the owner's command named, and no prompt at the owner's terminal.
- "Safe for in-flight runs" (#5827) means a live run is never left with a credential gone under it without being named. The run registry's `credential` (`budget.AgentEntry.Credential`) is how a live run's account is known.

## Findings

### stale-wording

- **F1 (Done).** `sharedjob.BitbucketProfile` is gone: #5829 (`4a0b172b79`) deleted `internal/sharedjob`. Nothing left to do for this item.
- **F2 (Stale).** `internal/credsvc/identity_scope.go` (comment above the pairing set, ~line 481) says the gate is "`projectpolicy.Admits`, the provider and the project's allow_repos and the profile's list". `Admits` (`internal/projectpolicy/profiles.go`) is now "the profile is defined, and the project's `allow_repos` admits the repository". Both the provider and the profile's list are stale.
- **F3 (Stale, whole file).** `docs/shared-jobs-default/contract.md` lines 17–18 and 94 still describe `standard-<provider>` defaults (D2310, R8). More of the file describes shapes that are gone: the provider axis (34, 42, 51, 57, 62, 78, 91, 103, 107), the `BitbucketProfile` row (27), `gcp.ProjectJobName` (37, 91, deleted; only `ProfileJobName` is left, `names.go:187`), and `Secrets`/`TimeoutClass` (45, 57, 126). Editing out the provider alone would not leave a coherent document. #5829 touched the file but left these lines.
- **F4 (Stale).** `TestAdmitsStillGatesProviderAndProjectList` (`internal/projectpolicy/profiles_admission_test.go`) has a fixture carrying `provider`, `timeout_class` and `allow_repos`, all retired keys. What it really proves is the project list. `TestCheckJobProfileResolvesAnUnnamedWorkflowByItsProvidersDefault` (`internal/runner/projectjob_internal_test.go`) proves the opposite of its name: an unnamed workflow runs on `standard` whatever the forge. `docs/enrolment-after-0-41-0/implementation-plan.md` cites the first name, as a historical plan.
- **F5 (Wider than the issue).** No code path sets `watch.JobRef`'s `Profile`, `Provider` or `Account`. `projectJobIndex.ref` (`internal/cli/project_job.go`) returns `JobRef{Job: job}`, and `watch_queued.go` is the only place `RunFacts` is built. The issue named `provider` only; `profile` and `account` are dead too. All three are `omitempty`, so no document the CLI writes carries them today.
- **F5a (Pins).** Tests on both sides read the structs and docs. `console/test/unit/schema.test.ts` (~818–828) requires `RUN_KEYS`/`FINISHED_KEYS` (`console/src/shared/schema.ts:1344`) to equal `json.go`'s tags, and its fixture carries the three keys. `console/test/unit/live-watch-fields.test.ts` matches `docs/console-improvements/live-watch-fields.md` against `json.go`. `internal/cli/docs_release_notes_test.go` (~284–293) asserts both structs carry the keys. `docs_desktop_console_test.go` (~770) fails if `json-contract.md` names a field that does not exist. The removal is one atomic change across Go, console and docs.
- **F6 (Rule).** The contract rule (`console/docs/json-contract.md`, "Compatibility rule") says removing a field bumps the document's format version. Watch's `JSONDoc` (`internal/watch/json.go`) has no version member. Removing keys that are never written changes no byte on the wire, so there is nothing to bump (D4400). The removal is still a departure from "this contract only grows", so the compatibility section records it as a named exception.
- **F7 (Consumers).** On the console side: `console/src/shared/schema.ts` classes `job`, `profile`, `provider` and `account` for redaction, and the comment beside them describes the (profile, provider) pair. No renderer reads `row.profile` or `row.provider`. `console/src/renderer/screens/run.ts` and `live.ts` already say the CLI names no provider.
- **F28 (Keep the redaction class).** `schema.ts` gives `account` the `person` class, so the recorder redacts it. A CLI from before this release can still send `account`, and the console accepts it. The class stays even after the field leaves the contract, so an older CLI's value is still redacted.

### check181

- **F8 (Wider than the issue).** `scripts/live-checks/check181.sh` `step_profile` passes `--provider bitbucket` and `--timeout-class 6h`. It then reads the profile's `provider`, `secrets` and `allow_repos`, and runs `project profile set … secrets ""`. All are retired keys (`config.RetiredJobProfileKeys`).
- **F9 (Dead steps).** `step_subset_refusal` and `step_mount_refusal` test `CheckBitbucketProfileRepos` and `CheckSharedJobProfile`. Neither function exists on `main`; #5565 dropped the subset rule, and P4/P5 dropped profile secrets. Check 181's subject ("a Bitbucket profile that mounts no credential", the allow-list refusal "at publish, at deploy and at the proxy") no longer describes the system.
- **F10 (Status).** `docs/gcp-live-checklist.md` lists Check 181 as **USER-RUN, NOT RUN**. Nothing passed is lost by retiring it.
- **F11 (Pins).** These pin the check: `scripts/live_checks_test.go` (the `check181.sh`/`check181_test.sh` pair), `internal/cli/docs_checks_180_181_test.go`, `docs/ci-affected-tests/read-map.json` and the checklist's row and section. `docs/bitbucket-workspace-token/` cites it as history.

### policy-stage-gate

- **F12 (Exists).** `settingsAccessGate` (`internal/cli/settings_access.go`) gates `config publish`, `config rollback`, `project policy publish`, `recipes publish` and `recipes rm`. `update`'s policy stage (`policyMigrationConfirm`, `internal/cli/init_policy_migrate.go`) asks it nowhere. The file's header says so.
- **F13 (Shape).** One write carries both halves: `policyMigration.moved` (the release's `Migrate` output plus the members `withDerivedMembers` derives from the local config) and `pub` (the node the local config states, built on the migrated node). Gating the stage means splitting what one write carries.
- **F14 (Derived members, amended after rounds 1 and 2).** The stage builds `Migrate(withDerivedMembers(raw, lc))` (`init_policy_migrate.go:257`). It keeps the result only when `Migrate` reports changes (`moved, changes = nil, nil` at ~259–268), so derived members travel only with a migration. `withDerivedMembers` (1460) adds seven members. Five come from the local config: the Bitbucket token blocks, `bitbucket_api_roots`, the verifier accounts and `accounts`. Two are constants, `mobile` and `mobile_crash_reports` (~1508–1530). `derivedMembers` (1397) reports four of the seven. A refused caller edits that local config, so the five are widenings it could publish.
- **F14a (Reseed and gate, amended after round 2).** The reseed path sets `pub` to nil (`publishPlanFor`, ~798) and `confirmReseed` writes `m.moved`, which carries the derived members. So the reseed is a door for the same widenings. `settingsAccessGate` admits a caller when the roles cannot be read ("no roles", `settings_access.go` ~293–307); it refuses only on a role refusal or a failed identity lookup.
- **F14b (A Migrate-only node can break runs).** The comment above `withDerivedMembers` (~1448) says a migrated node without its `bitbucket_token` block makes the project's Bitbucket runs fail closed. A node written without the mobile constants reads as mobile off. So a refused caller cannot simply get `Migrate(raw)`.
- **F14c (Also unapplied).** The image-map migration and the first publish ride `pub` (~319–331, `firstPolicyPublish`). A refused caller applies neither.
- **F15 (Order).** fixes-after-0-42-2 A2 (approved, not merged) edits `settings_access.go`'s header and `docs/roles-scopes/spec.md` to say only the policy node is ungated. F2 (approved, not merged) edits `init_policy_publish.go` and `init_policy_migrate.go`. This module runs after both.

### typed-deletes

- **F16 (Exists).** The typed reads left are `confirmRemoval`/`confirmRemovalStrict` (`internal/cli/project_cmd.go`), called by `project_repos_rm.go`, `project_enroll.go` (the allow-list removal) and `project_cmd.go` (`policy publish --delete`). There is also `confirmTypedStrict` (`budget.go`), called by `init_policy_migrate.go` for D846's loosening publish. Separately, `confirmTyped` has two callers, `project_enroll_converge.go` and `project_enroll_bulk.go`, which fixes-after-0-42-2 C1 removes.
- **F17 (A live run is disturbed, amended after review).** `repos rm` keeps a job a live run is executing (`reposRemovalHeld`). But the credentials service reads the policy on every call: `admittedAccounts` (`internal/credsvc/cascade.go:547`), `forward.go` (~1606), `github.go`, `bitbucketproxy.go` each call `AdmitRepo(shared.AllowRepos, …)`. So removing a repository fails its running runs' next model or git call, as `project_cmd.go`'s own comment says ("removing an allowed repository stops its runs"). The removal warnings at `project_enroll.go:680–689` print the opposite ("a run in flight keeps the policy until it finishes"). `TestReposRmIsStrictWhileARunIsGoing` pins the prompt today.
- **F18 (Exists).** `policy publish --delete` already refuses while runs are in flight ("wait for them (fugaro runs ls), then repeat it"). Its typed name is the only thing left.
- **F19 (Who D846 guards, amended after review).** In D846's update branch, `confirmTypedStrict` guards a ceiling raise, a removed member, a wider model list or a first node. A coding agent never reaches it. A session the managed gate does not admit gets `AgentError` first (`init_policy_migrate.go:2113–2119`), and an admitted one skips the branch (`else if !admitted`). What it guards is a person at an unmanaged project's terminal, and automation with no terminal and no marker (cron, CI, ssh).
- **F20 (Unrecorded basis).** The `pendingSites` comment in `internal/cli/noprompt_lint_test.go` cites "the ruling of 2026-11-06", and no document records it. It goes when the entries go.
- **F21 (Order).** fixes-after-0-42-2 C1 edits `noprompt_lint_test.go`. C2 edits `project_enroll.go`, `docs/gcp-live-checklist.md`, `docs/repos-management/reconciliation.md` and `check670.sh`/`check670_test.sh`. D3 edits `project_enroll.go`. All are approved and not merged.
- **F29 (Check 670).** The owner-run Check 670 (`scripts/live-checks/check670.sh` lines 7, 19, 51 and its dry driver; **NOT RUN**) measures `repos rm`'s strict confirmation under a live run. It must follow D4403.
- **F30 (More callers).** Two tests call the helpers directly: `init_report_test.go:828` (`confirmRemoval`) and `managed_untrusted_test.go:402` (`confirmTypedStrict`). `noprompt_harness_test.go` marks both call sites (lines 823, 834), and each marker check fails once its call site goes. The existing typed-name tests are `TestUpdatePublishLooserNodeNeedsTheTypedName` and `TestUpdatePublishRaisedGuardrailNeedsTheTypedName` (`init_policy_publish_test.go`), plus `policy_loosening_grants_test.go` and `managed_untrusted_test.go`. Comments naming `confirmTypedStrict` sit in `init.go`, `rigor_floor.go`, `budget_kill_workspace.go` and `update_workspace.go`.
- **F31a (More false sentences).** `--delete`'s own in-flight refusal (`project_cmd.go` ~3845) says "a run that is mid-flight keeps the policy until it finishes", which F17 shows is false. `plugin/skills/working/reference/repos.md` (line 67) says `rm` is behind one confirmation, and line 11 tells the agent to let the user run `rm`.
- **F31b (Which runs a removal stops).** A run also reads other repositories as context (`AgentEntry.ContextRepos`), admitted against `allow_repos` (`identity_scope.go` ~257–262, `githubread.go` ~251). `reposRemovalRuns` (`project_repos_rm.go` ~451–466) reads the registry raw, with no `budget.EntryFresh` filter, unlike `inFlightRegistry`. `AgentEntry.Repo` is `owner/name` with no provider, while allow-list entries are `provider/owner/…`.
- **F31 (Dead flags).** `projectReposOptions.yes` (`project_enroll.go:85`) and `projectPolicyPublishOptions.yes` (`project_cmd.go`) are never set. The second still sits in `--delete`'s in-flight refusal (`inflight > 0 && !o.yes`).

### accounts-rm-bundle

- **F22 (Exists).** `runAccountsRm` (`internal/cli/accounts_rm.go`) writes the config, then deletes the Secret Manager secret (`accountsRmDelete`, which restores the config if the delete fails), then records the chain and converges. Nothing touches the bundle.
- **F23 (Exists).** The bundle's writer is `bundleAddVerified` (`internal/cli/creds.go`). `deleteBundleNode` (`update_keys.go`) takes a key off the document. fixes-after-0-42-2 B2 builds `creds rm` from the same two. `accountsAddBundleWrite` is the add side.
- **F24 (Pool rule exists).** `accountsRmPoolMember` already refuses an account that is a member of a pool with other members. It removes a pool the account was the only member of, and records it in `node_removals.pools`. `accounts add` writes a pool of one (D4382), so the issue's "refuse while a pool names it" would refuse every `rm` after an `add` (D4406).
- **F25 (Routes).** A route's source is `{kind, name}`, where the kind is one of `routing.Kinds` (anthropic, provider, vertex, pool, launcher-pool). A route reaches an account only through a pool, so the pool rule covers routes.
- **F26 (Copy-back).** `update`'s account copy (`copyAccountSources`, `update_keys_accounts.go`) copies each account the config lists from Secret Manager into the bundle. Removing the bundle entry first, before the config write, makes a failed `rm` safe to re-run. While the config still lists the account, `update` may copy the entry back, and the re-run removes it again. The other order can leave an orphaned entry that no command removes (`creds rm` takes the Bitbucket family only, D4386).
- **F27 (In flight).** Model credentials are re-read on every call, so removing the entry fails the next call of a run served by the account. `inFlightRegistry` (`project_cmd.go`) gives the live entries, and each has a `Credential`, the account's name (`credsvc` `bundle.go` → `cascade.go` → `runner.go` ~1650).
- **F32 (Limits of that read).** `Credential` is written only after a cascade run's first answered call (`runner.go` ~1640–1650). A run that has bootstrapped but has no answer yet reads `""`. There is also a window between the read and the write. Both are stated limits: the refusal covers every run the registry can name.
- **F33 (Key credentials).** `accounts rm` also removes a key credential (`config.CredentialValueSecret`, `TestAccountsRmTakesAKeyCredentialsOwnContainer`). `update`'s account copy skips key credentials (`update_keys_accounts.go` ~95–98), so whether the bundle holds one under its name is U4.
- **F35 (SECURITY.md).** `SECURITY.md:69` lists the commands that read a secret into memory. `accounts rm` joins them once it rewrites the bundle; `website/content/security.md` is generated from it (`internal/clidoc/secdoc.go`).
- **F36 (rm runs the policy stage).** `accounts rm` converges through the policy stage (`inflightAnswer` comment, `init_policy_migrate.go` ~2160–2170). If P1's gate refuses the caller, the pool removal is not published, while A1 has already removed the bundle entry.
- **F34 (Agent sessions).** The bundle's writers refuse a coding agent's session (`credsOwnerOnly`, `creds.go:130`): writing the bundle means reading every credential. `accounts rm` admits a managed project's agent session today (`accounts_rm.go` ~243).

## Decisions

Block D4400–D4419 (D4400–D4406 used).

| # | Question | Answer |
| --- | --- | --- |
| D4400 | #5816: the dead `profile`/`provider`/`account` on watch's run rows (F5–F7) | **Remove; no format bump** (2026-12-17). The owner first chose "remove, bump format" over the recommendation to keep the fields and document them, then took "no bump" once F6 showed the document has no version and the keys are never on the wire. They leave `watch.JobRef`, `JSONRun`, `JSONFinished`, `RunRow`, the console's `schema.ts` and `json-contract.md`. `job` stays |
| D4401 | #5817: Check 181 (F8–F11) | **Retire it** (2026-12-17, not the recommendation, which was to rewrite it against the job-model). The script, its dry driver and its pins go. The checklist keeps the row, marked retired with the reason. A new Bitbucket shared-job check is future work if wanted |
| D4402 | #5825: the policy stage and a caller the roles refuse (F12–F15, F14a–F14c) | **The migration always lands, the edit is skipped** (2026-12-17, recommended). *Amended after round 1, answered "only Migrate() lands"; amended again after round 2 (F14a, F14b), answered 2026-12-17: **migrate safely or not at all** (recommended).* A caller the gate refuses writes `Migrate` of the published node plus the two mobile constants, for the publish and the reseed alike. Nothing derived from the local config is written, and `pub` is skipped, so the image-map migration and a first publish wait too (F14c). If the migration needs a derived block the node lacks, nothing is written. The refusal is the gate's own (a role refusal or a failed identity lookup), asked with the running command's name. One line, with the gate's cause, says a project admin's `fugaro update` finishes it (no other command: HARD RULE), and every later stage runs. Same shape as D4381. `docs/roles-scopes/spec.md` and the `settings_access.go` header then name no ungated door |
| D4403 | #5826: `repos rm` and the allow-list removal (F16, F17) | ~~Print and proceed~~. *Amended after review, re-asked and answered 2026-12-17 (F17: the policy is read on every call):* **Refuse while its runs go** (recommended). Nothing is asked. While a live run belongs to a repository the removal would stop admitting, the removal is refused, writing nothing, with the run IDs and `fugaro runs ls`. Otherwise it proceeds with no prompt. The false "a run in flight keeps the policy" sentences go (F31a). *Resolutions after round 2 (F31b):* a run counts if the repository is its own or one of its `ContextRepos`; the registry is read through `inFlightRegistry`'s freshness filter; a run's `owner/name` is matched against the remaining entries under each provider the allow-list names. Agents may run both (spec §4). Amends D2407's "strict confirmation" half; D2407's "never disturbed" stands |
| D4404 | #5826: `policy publish --delete` (F18) | **Owner-session fence** (2026-12-17, recommended). Refused in a coding agent's session, naming the owner's command. At the owner's terminal it proceeds with no prompt. The in-flight refusal stays |
| D4405 | #5826: D846's typed name in `update` (F19) | ~~Owner fence for an agent session~~. *Amended after review, re-asked and answered 2026-12-17 (F19: no agent reaches it):* **No terminal: skip the edit** (recommended). At a terminal a loosening publishes with no prompt. With no terminal (cron, CI), the loosening edit is skipped as in D4402: the migration is written, and one line names `fugaro update` at the owner's terminal. D846's two existing waivers (a grant, the owner's own account choice) stay waived |
| D4406 | #5827: the pool rule and in-flight runs (F24–F27) | **Keep today's pool rule, refuse while a live run is served by the account** (2026-12-17, both recommended). `accounts rm` removes `claude-oauth-token-<acct>` from the bundle through `deleteBundleNode` and `bundleAddVerified`, as its first write. It refuses while `inFlightRegistry` holds a live entry whose `credential` is the account, naming the runs and `fugaro runs ls`; nothing is written. The issue's "refuse while a pool names it" is declined (F24). *Added after review, answered 2026-12-17 (F34):* **a coding agent's session is refused before any write** (recommended): `accounts rm` becomes the owner's own command, like `creds set`. *Added after round 2, answered 2026-12-17 (F36):* **`accounts rm` asks `settingsAccessGate` up front** (recommended), before any write. *Resolution (F33):* a key credential's bundle entry goes the same way. *Stated limits (F32):* a run not yet answered, and the read-to-write window |

Resolutions (one defensible answer, not asked):
- F2, F3, F4: fix the comment and the contract doc, and rename both tests by what they prove. The historical citation in `docs/enrolment-after-0-41-0/` stays.
- F3: `contract.md` gets a banner saying it describes the pre-job-model shapes and pointing at `docs/job-model/`. Its own provider lines are fixed where a reader would act on them (17–18, 94).
- F31: the dead `yes` fields go with the helpers. `--delete`'s in-flight refusal becomes unconditional.
- T2's refusal and line name the project they act on, and its in-flight sentence loses the false claim (F31a): the typed name also caught a delete run in the wrong project.
- F20: removing the `pendingSites` entries removes the unrecorded citation. No ruling to write.
- F26: the bundle entry goes first, before the config write.

## Open tensions and items

None open. D4401 departs from the recommendation; the plan follows it. D4402, D4403 and D4405 were amended after review round 1, and D4402 again after round 2; each amendment was put to the owner and answered the same day. D4406 gained the agent-session and gate answers.

## Checks taken

None. Block 1360–1369 is reserved and unused. Retiring Check 181 (D4401) frees no number.

## UNVERIFIED

- U1. Which job deletes a job `repos rm` kept for a live run, once the run ends. `CLAUDE.md` says `update`'s retirement deletes an orphaned job; it was not traced for a `repos rm` remnant. D4403 does not depend on it: the kept job is today's behaviour.
- U2. The exact test for "the migration needs a derived block the node lacks" (D4402). P1 takes it as: a member `withDerivedMembers` would add from the local config is absent from the published node. If that skips every refused caller's migration on a real installation shape, P1 reports it.
- U4. Whether the bundle holds a key credential under its name (F33). A1 removes it if present and reports what it found.
- U3. Whether `RunRow`'s three fields feed a TUI or text column. `git grep` finds no reader outside `facts.go` and `json.go`; S2 confirms at build time.
