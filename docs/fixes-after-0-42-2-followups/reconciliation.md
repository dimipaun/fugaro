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

No arrows between modules. They share files only, and so do tasks from `docs/fixes-after-0-42-2/` that are approved and not merged yet (A2, C1, C2, F1, F2, G1, G2). The plan orders tasks by those files.

## Assumptions

- "Removed profile flags" (#5817) means the flags job-model P4 (#5813) and P5 (#5800) took out of `project profile add`. A profile is now `cpu` and `memory` (`config.JobProfile`).
- "A fence that keeps the deletion to the owner's own session" (#5826) means the shape `raiseOwnerOnly` already has (`internal/cli/budget.go`): refused in a coding agent's session with the owner's command named, and no prompt at the owner's terminal.
- "Safe for in-flight runs" (#5827) means a live run is never left with a credential gone under it without being named. The run registry's `credential` (`budget.AgentEntry.Credential`) is how a live run's account is known.

## Findings

### stale-wording

- **F1 (Done).** `sharedjob.BitbucketProfile` is gone: #5829 (`4a0b172b79`) deleted `internal/sharedjob`. Nothing left to do for this item.
- **F2 (Stale).** `internal/credsvc/identity_scope.go` (comment above the pairing set, ~line 481) says the gate is "`projectpolicy.Admits`, the provider and the project's allow_repos and the profile's list". `Admits` (`internal/projectpolicy/profiles.go`) is now "the profile is defined, and the project's `allow_repos` admits the repository". Both the provider and the profile's list are stale.
- **F3 (Stale).** `docs/shared-jobs-default/contract.md` lines 17–18 and 94 still describe `standard-<provider>` defaults (D2310, R8). Line 34 ("one per (profile, provider, account)"), 42, 78 and 91 describe a provider axis too. #5829 touched this file but did not fix these lines.
- **F4 (Stale).** `TestAdmitsStillGatesProviderAndProjectList` (`internal/projectpolicy/profiles_admission_test.go`) has a fixture carrying `provider`, `timeout_class` and `allow_repos`, all retired keys. What it really proves is the project list. `TestCheckJobProfileResolvesAnUnnamedWorkflowByItsProvidersDefault` (`internal/runner/projectjob_internal_test.go`) proves the opposite of its name: an unnamed workflow runs on `standard` whatever the forge. `docs/enrolment-after-0-41-0/implementation-plan.md` cites the first name, as a historical plan.
- **F5 (Wider than the issue).** No code path sets `watch.JobRef`'s `Profile`, `Provider` or `Account`. `projectJobIndex.ref` (`internal/cli/project_job.go`) returns `JobRef{Job: job}`, and `watch_queued.go` is the only place `RunFacts` is built. The issue named `provider` only; `profile` and `account` are dead too. All three are `omitempty`, so no document the CLI writes carries them today.
- **F6 (Rule).** The contract rule (`console/docs/json-contract.md`, "Compatibility rule") says removing a field bumps the document's format version. Watch's `JSONDoc` (`internal/watch/json.go`) has no version member. Removing keys that are never written changes no byte on the wire, so there is nothing to bump (D4400).
- **F7 (Consumers).** On the console side: `console/src/shared/schema.ts` classes `job`, `profile`, `provider` and `account` for redaction, and the comment beside them describes the (profile, provider) pair. No renderer reads `row.profile` or `row.provider`. `console/src/renderer/screens/run.ts` and `live.ts` already say the CLI names no provider.
- **F8a (Keep the redaction class).** `schema.ts` gives `account` the `person` class, so the recorder redacts it. A CLI from before this release can still send `account`, and the console accepts it. The class stays even after the field leaves the contract, so an older CLI's value is still redacted.

### check181

- **F8 (Wider than the issue).** `scripts/live-checks/check181.sh` `step_profile` passes `--provider bitbucket` and `--timeout-class 6h`. It then reads the profile's `provider`, `secrets` and `allow_repos`, and runs `project profile set … secrets ""`. All are retired keys (`config.RetiredJobProfileKeys`).
- **F9 (Dead steps).** `step_subset_refusal` and `step_mount_refusal` test `CheckBitbucketProfileRepos` and `CheckSharedJobProfile`. Neither function exists on `main`; #5565 dropped the subset rule, and P4/P5 dropped profile secrets. Check 181's subject ("a Bitbucket profile that mounts no credential", the allow-list refusal "at publish, at deploy and at the proxy") no longer describes the system.
- **F10 (Status).** `docs/gcp-live-checklist.md` lists Check 181 as **USER-RUN, NOT RUN**. Nothing passed is lost by retiring it.
- **F11 (Pins).** These pin the check: `scripts/live_checks_test.go` (the `check181.sh`/`check181_test.sh` pair), `internal/cli/docs_checks_180_181_test.go`, `docs/ci-affected-tests/read-map.json` and the checklist's row and section. `docs/bitbucket-workspace-token/` cites it as history.

### policy-stage-gate

- **F12 (Exists).** `settingsAccessGate` (`internal/cli/settings_access.go`) gates `config publish`, `config rollback`, `project policy publish`, `recipes publish` and `recipes rm`. `update`'s policy stage (`policyMigrationConfirm`, `internal/cli/init_policy_migrate.go`) asks it nowhere. The file's header says so.
- **F13 (Shape).** One write carries both halves: `policyMigration.moved` (the release's migration plus `derived`, the top-level members derived from the local config) and `pub` (the node the local config states, built on the migrated node). `generations` switches to the reseed (D854). Gating the stage therefore means splitting what one write carries.
- **F14 (Edge).** Some `derived` members are the migration itself: they move a key from the local config into the node (PL3, D2607's credentials block). Others republish an edit. The task has to sort each `derived` member into "migration" or "edit". The gate skips only edits.
- **F15 (Order).** fixes-after-0-42-2 A2 (approved, not merged) edits `settings_access.go`'s header and `docs/roles-scopes/spec.md` to say only the policy node is ungated. F2 (approved, not merged) edits `init_policy_publish.go` and `init_policy_migrate.go`. This module runs after both.

### typed-deletes

- **F16 (Exists).** The typed reads left are `confirmRemoval`/`confirmRemovalStrict` (`internal/cli/project_cmd.go`), called by `project_repos_rm.go`, `project_enroll.go` (the allow-list removal) and `project_cmd.go` (`policy publish --delete`). There is also `confirmTypedStrict` (`budget.go`), called by `init_policy_migrate.go` for D846's loosening publish. Separately, `confirmTyped` has two callers, `project_enroll_converge.go` and `project_enroll_bulk.go`, which fixes-after-0-42-2 C1 removes.
- **F17 (D2407 is already met).** `repos rm` keeps a job a live run is executing: `reposRemovalHeld` prints "kept: … stays until they end". A run keeps the policy it bootstrapped under. So the typed name adds no protection for a run in flight; the held-job rule is the fence. `TestReposRmIsStrictWhileARunIsGoing` pins the prompt today.
- **F18 (Exists).** `policy publish --delete` already refuses while runs are in flight ("wait for them (fugaro runs ls), then repeat it"). Its typed name is the only thing left.
- **F19 (Rule).** In D846's update branch, `confirmTypedStrict` guards a ceiling raise, a removed member, a wider model list or a first node. For a cap raise in `budget`, D1542 already chose `raiseOwnerOnly`.
- **F20 (Unrecorded basis).** The `pendingSites` comment in `internal/cli/noprompt_lint_test.go` cites "the ruling of 2026-11-06", and no document records it. It goes when the entries go.
- **F21 (Order).** fixes-after-0-42-2 C1 edits `noprompt_lint_test.go`, and C2 edits `project_enroll.go` (help text). Both are approved and not merged.

### accounts-rm-bundle

- **F22 (Exists).** `runAccountsRm` (`internal/cli/accounts_rm.go`) writes the config, then deletes the Secret Manager secret (`accountsRmDelete`, which restores the config if the delete fails), then records the chain and converges. Nothing touches the bundle.
- **F23 (Exists).** The bundle's writer is `bundleAddVerified` (`internal/cli/creds.go`). `deleteBundleNode` (`update_keys.go`) takes a key off the document. fixes-after-0-42-2 B2 builds `creds rm` from the same two. `accountsAddBundleWrite` is the add side.
- **F24 (Pool rule exists).** `accountsRmPoolMember` already refuses an account that is a member of a pool with other members. It removes a pool the account was the only member of, and records it in `node_removals.pools`. `accounts add` writes a pool of one (D4382), so the issue's "refuse while a pool names it" would refuse every `rm` after an `add` (D4403).
- **F25 (Routes).** A route's source is `{kind, name}`, where the kind is one of `routing.Kinds` (anthropic, provider, vertex, pool, launcher-pool). A route reaches an account only through a pool, so the pool rule covers routes.
- **F26 (Copy-back).** `update`'s account copy (`copyAccountSources`, `update_keys_accounts.go`) copies each account the config lists from Secret Manager into the bundle. Removing the bundle entry first, before the config write, makes a failed `rm` safe to re-run. While the config still lists the account, `update` may copy the entry back, and the re-run removes it again. The other order can leave an orphaned entry that no command removes (`creds rm` takes the Bitbucket family only, D4386).
- **F27 (In flight).** Model credentials are re-read on every call, so removing the entry fails the next call of a run served by the account. `inFlightRegistry` (`project_cmd.go`) gives the live entries, and each has a `Credential`.

## Decisions

Block D4400–D4419 (D4400–D4406 used).

| # | Question | Answer |
| --- | --- | --- |
| D4400 | #5816: the dead `profile`/`provider`/`account` on watch's run rows (F5–F7) | **Remove; no format bump** (2026-12-17). The owner first chose "remove, bump format" over the recommendation to keep the fields and document them, then took "no bump" once F6 showed the document has no version and the keys are never on the wire. They leave `watch.JobRef`, `JSONRun`, `JSONFinished`, `RunRow`, the console's `schema.ts` and `json-contract.md`. `job` stays |
| D4401 | #5817: Check 181 (F8–F11) | **Retire it** (2026-12-17, not the recommendation, which was to rewrite it against the job-model). The script, its dry driver and its pins go. The checklist keeps the row, marked retired with the reason. A new Bitbucket shared-job check is future work if wanted |
| D4402 | #5825: the policy stage and a caller the roles refuse (F12–F15) | **The migration always lands, the edit is skipped** (2026-12-17, recommended). `update` asks `settingsAccessGate` only where the write would carry a local-config edit (`pub`, an edit-class `derived` member, the reseed). A refused caller, or a failed roles read, gets one line naming `fugaro project policy publish` for a project admin and carrying the gate's own cause. The node is written with the migration alone, and every later stage runs. Same shape as D4381. `docs/roles-scopes/spec.md` and the `settings_access.go` header then name no ungated door |
| D4403 | #5826: `repos rm` and the allow-list removal (F16, F17) | **Print and proceed** (2026-12-17, recommended). No typed name, in flight or not. The held-job rule is D2407's fence, now pinned by a test. Agents may run both (spec §4). Amends D2407's "strict confirmation" half |
| D4404 | #5826: `policy publish --delete` (F18) | **Owner-session fence** (2026-12-17, recommended). Refused in a coding agent's session, naming the owner's command. At the owner's terminal it proceeds with no prompt. The in-flight refusal stays |
| D4405 | #5826: D846's typed name in `update` (F19) | **Owner fence; the migration lands anyway** (2026-12-17, recommended). At the owner's terminal a loosening publishes with no prompt. In a coding agent's session the loosening edit is skipped like a D4402 refusal, the migration is written, and one line names `fugaro update` for the owner. D846's two existing waivers (a grant, the owner's own account choice) stay waived |
| D4406 | #5827: the pool rule and in-flight runs (F24–F27) | **Keep today's pool rule, refuse while a live run is served by the account** (2026-12-17, both recommended). `accounts rm` removes `claude-oauth-token-<acct>` from the bundle through `deleteBundleNode` and `bundleAddVerified`, as its first write. It refuses while `inFlightRegistry` holds a live entry whose `credential` is the account, naming the runs and `fugaro runs ls`; nothing is written. The issue's "refuse while a pool names it" is declined (F24) |

Resolutions (one defensible answer, not asked):
- F2, F3, F4: fix the comment and the contract doc, and rename both tests by what they prove. The historical citation in `docs/enrolment-after-0-41-0/` stays.
- F14: each `derived` member is classed by whether a release's migration puts it there. The class is a named list beside `derivedMembers`, with a test that a new member must be classed.
- F20: removing the `pendingSites` entries removes the unrecorded citation. No ruling to write.
- F26: the bundle entry goes first, before the config write.

## Open tensions and items

None open. D4401 departs from the recommendation; the plan follows it.

## Checks taken

None. Block 1360–1369 is reserved and unused. Retiring Check 181 (D4401) frees no number.

## UNVERIFIED

- U1. Which job deletes a job `repos rm` kept for a live run, once the run ends. `CLAUDE.md` says `update`'s retirement deletes an orphaned job; it was not traced for a `repos rm` remnant. D4403 does not depend on it: the kept job is today's behaviour.
- U2. Whether any `derived` member other than PL3's and the credentials block's is migration-class (F14). T-P1 reads `derivedMembers` and lists them.
- U3. Whether `RunRow`'s three fields feed a TUI or text column. `git grep` finds no reader outside `facts.go` and `json.go`; S2 confirms at build time.
