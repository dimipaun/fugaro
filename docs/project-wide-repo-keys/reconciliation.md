# Reconciliation: follow-up trust and workflow secrets, set once for the project

Checked against `main` at fd1b7686c7 (2026-12-11). Where this file and `spec.md` disagree, this file wins.

There are two modules (owner, 2026-12-11), with no dependency between them. They share only documents and ship in one release.

| Module id | Responsibility | Depends on |
| --- | --- | --- |
| `followup-trust` | An owner-only `followup` block in the local config, published as a policy node member; the runner's precedence; settings | none |
| `profile-secrets` | `secrets` in a layer profile, the publish gate, the launch refusal, the credentials service's gate, the runner's fetch | none |

## What changed from the spec

- **Older CLIs do not ignore the new keys** (F1, F12). Once a project publishes either key, a CLI one release behind refuses that project's launches, publishes and updates until it is upgraded. This is accepted, as for `review_floor` and `credentials`. Both keys are omitted when unset, a skew line follows the publish, and the layer's refusal says to upgrade (D4030).
- **The agent-session fence covers every layer** (D4031, not the recommendation). An agent session is refused a `followup.*` widening in the local config **and** in a repository's file, including an unset that falls back to a wider project value. This flips the test that lets a repo-layer `--add` land today, and makes §7's sentence true.
- **The early refusal is at launch only, from the RTDB record** (D4033). `fugaro validate` stays as it is (D1271 kept). Spec B4 is narrowed.
- **The credentials service stops reading the repository's file for v2** (F15). Skipping the declared-name check alone is not enough. With the file read gone, the record's rule is the whole gate (D3459's file read is superseded, and its other clauses stand).
- **No plan-time or runner change for delivery** (F14). Every repository runs on a profile job (always-shared, 0.34.0), which fetches each declared name from the credentials service. D4034 was asked about a per-repository path no installation deploys any more and is withdrawn.

## Assumptions

- A1. "Project config" in the issue is the operator's local project config (`localcfg.Config`), the file `base_branch` and `review_floor` live in. It is not the shared config or the project layer.
- A2. "The §5 row" is the key-scope table, `docs/project-layer.md` §5 "Where each key may be set", pinned by `TestScopeTableMatchesDocs`. It is not the policy-members table.
- A3. "A profile" in part B is the project layer's workflow template (`config.Profile`). It is not the local config's job shape (`config.JobProfile`, settings key `job_profiles.*`), which already has a `secrets []string`.
- A4. Review mode keeps its own trust (`author_association`); the project list does not reach it.

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| Owner-only key published to the node | `base_branch` and `review_floor`: `localcfg.Config` field, `Shared()` strips it, `buildProjectPolicy` writes it, `knownTopLevelKeys` and a decode branch in `projectpolicy` |
| Runner reads a node member | `(*run).projectPolicy` (`internal/runner/projectpolicy.go`), memoized, read before `readBaseConfig` and `prepareFollowUp` on every cloud run, and fail-closed on a read error. `review_floor` is merged in `runner/policy.go` |
| "The file writes the key" | `config.Resolution.SourceOf(key) == SourceRepo`. A list is one leaf, null is skipped, and the layer cannot set `followup.*` (`InRepo`) |
| A list replaces whole | `overlay` (`internal/config/resolve.go`) |
| Runner fetches a declared name | `fetchWorkflowSecrets` / `declaredSecrets` (`internal/runner`) take the names from the resolved config, layer merged |
| Which repos a shared secret reaches | `creds/projectsecrets` RTDB record (`creds.ProjectSecrets`), written by `secrets allow/deny` and seeded by `update` from `workflow_secrets` |

### followup-trust

- **F1 (Wrong).** Spec Constraints: "an older reader ignores what it does not know". That holds for the runner (`runner/projectpolicy.go` logs unknown keys) but not for the CLI. `policyReadWith` (`internal/cli/launch_budget.go`), `publishedPolicyOf` and `refuseUnknownPolicyKeys` (`project_cmd.go`), `refuseMigrationUnknownKeys` (`init_policy_migrate.go`) and `update_workspace.go` all refuse a node with unknown keys. The precedent is `skewWarning` (`project_cmd.go`): `review_floor` and `credentials` accepted it, with no version bump (`projectpolicy/version.go` has no entry for either). → D4030.
- **F2 (Wrong).** The spec copies `base_branch`'s path. But `base_branch` reaches the runner through `task.Spec.BaseBranch`, which a launcher writes. Spec A4 already reads from the node, as `review_floor` does, and the plan keeps that: no task field.
- **F3 (Gap).** A flat list needs its own validator. `validateFollowup` (`internal/config/validate.go`) is per provider, with per-provider hints. GitHub `^[1-9][0-9]{0,19}$` and Bitbucket `^[0-9]{1,10}:[0-9a-f-]{36}$|^[0-9a-f]{24}$` never overlap: a 24-digit string is Bitbucket's only, since GitHub stops at 20. So "a valid ID for some provider" plus the runner's per-provider filter is sound.
- **F4 (Gap).** Settings rows are keyed by exact key (`settings.Lookup`), and `followup.trusted` is already the repo row. No row today has layers repo, local and policy with replace precedence. `sharedWithLocal` adds `shared`, which is wrong here. `settings get` (`settings_read.go`, `settings_cloud.go`) shows a policy value only for policy-only rows or ceilings. The existing row must gain the `local` and `policy` layers, and the WINS column must learn this precedence.
- **F5 (Rule).** `docs/project-layer.md` §7 says a `followup.*` widening "is the owner's own step: a coding agent's session is refused it". `settingsAgentKeepRefusal` (`settings_set.go`) refuses only budget and `allow_data_to` widenings, and `TestSettingsSetTheNewTypedRowsAreRefusedInAnAgentSession` asserts that a repo-layer `followup.trusted --add` lands. → D4031.
- **F6 (Gap).** With a project list, a repo-layer `settings unset followup.trusted` (or unsetting `allow_public: false`) hands the decision to the project's value, which may be wider. Spec A6 calls a removal safe; it is not when it falls through. → D4031.
- **F7 (Open).** Bitbucket marks every comment `Collaborator: true` (`gitprov/bitbucket/comments.go`), so `followup.trusted` is the only gate there (`followup.Trust.Allows`). A project list lets a listed account steer follow-ups in repositories it cannot write to. → D4032.
- **F8 (Exists).** Shared-config handling has two patterns. `review_floor` sits in `sharedForbidden` and `sharedNeverPublished` (`cli/sharedcfg.go`); `base_branch` gets an explicit `bad(...)` in `ParseShared`. `followup` follows `review_floor`'s pattern.
- **F9 (Exists).** `update` drift and reseed: `policyConfigDrift` and `reseedPolicyKeys` (`init_policy_publish.go`) take one entry each. A new member needs no migration without a version bump (`projectpolicy/migrate.go`).
- **F10 (Gap).** An explicit `trusted: []` in a repository's file is "written", so it wins with nobody trusted. That is the overlay's rule; the docs must say so.
- **F11 (Wrong, drift).** `run --help` (`internal/cli/run.go`) says trust is read "on the PR's own branch". `readBaseConfig` reads it from the base branch.

### profile-secrets

- **F12 (Wrong).** The layer is not ignored by an older CLI either. `ParseProjectLayer` runs `scopeProblems(..., InProfile)` before its strict decode. An older CLI's row `workflows.*.secrets: InRepo` refuses `profiles.<p>.secrets`, and `findLayer` words that as "ask an operator to publish a valid one", which is the wrong fix. One layer serves every repository, so every launch and update from an older CLI fails. The job image is bridged: the runner upgrades itself to the launcher's stamp (D3441, D3446). The credentials service and the console never parse the layer. → D4030.
- **F13 (Exists).** The runner needs no change to see a profile name. `fetchWorkflowSecrets` and `declaredSecrets` read the resolved config, and v2 asks by name, with the variable mapped runner-side (`keepWorkflowSecret`).
- **F14 (Exists; corrected after the owner's question).** `declaredSecrets` skips a name on `FUGARO_IGNORED_SECRETS` (`runner.IgnoredSecretsVar`), which `infra.Readiness` and `ignoredRepoSecret` (`internal/infra`) still compute. But that list goes only into a per-repository job's environment. always-shared (0.34.0) put every repository on a profile job, and no root deploys `modules/workflow` (`deploy/terraform/gcp/roots/` holds compute, firebase, installation and workspace). A profile job (`infra.ProfileJob`) carries no ignored list and fetches every declared name, so a profile secret reaches it with no change. The leftover per-repository secret planning is dead code, and removing it is outside this spec.
- **F15 (Wrong).** Spec B5 frames the change as dropping the declared-name check. In `workflowSecretByName` (`credsvc/workflowsecrets.go`), v2 reads the repository's raw default-branch file (`repoWorkflowSecrets`, `config.RepoOf`). A repository whose file names only a profile has no `workflows.<w>` entry, so the read answers NotAllowed. The runner then falls back to v1 (`workflowSecretByEnv`), which refuses with `workflowSecretOtherWorkflow`. v2 must skip the file read entirely and gate on `projectSecretReadable` (the record's `Allows(name, owner/name)` and the intake marker). "Names with no entry keep today's behaviour" is vacuous: `projectSecretReadable` already refuses a name with no rule.
- **F16 (Gap).** Spec B4's "today only the credentials service refuses" holds (F14). But the allow list the service enforces is the RTDB record, not `lc.WorkflowSecrets`. `secrets allow --all-repos` writes only the record, `update` seeds a rule only when it is absent, and a teammate's local config may lack the block. → D4033.
- **F17 (Rule).** Spec B4 would have `validate` read the local config. D1271 (`docs/project-workflow-secrets/reconciliation.md`) declined that because the answer differs per machine. → D4033.
- **F18 (Exists).** Publish gate home: `projectLayerProblems(data, lc)` (`cli/config_publish.go`) already has the local config and is shared by publish, the managed publish, `update`'s layer stage, `init` and `troubleshoot`. `localcfg` already refuses a `workflow_secrets` key that another source claims (`ValidateWorkflowSecrets`, the provider checks), so the gate needs only "has an entry" plus the repo file's name and variable checks (`config.Validate`'s secret rules, `CheckWorkflowProviderSecrets`).
- **F19 (Gap; corrected in review round 1).** The publish gate is advisory: a bucket writer can write the layer directly. The real bound is the record's rule (F15). This **is** wider than today. A v2 fetch now also needs the name in the repository's default-branch file, which takes a merge (D3459). After R7, a run of repository X can get every secret the record admits for X, and a launcher or bucket writer decides which of them reach the agent's environment by declaring them in the layer. D3459's per-workflow bound goes with it. The owner accepted this ("`allow_data_to` alone"), and `SECURITY.md` must say it plainly. The variable stays bounded: `config.Resolve` re-runs `Validate` on the merged config, so a reserved variable (`PATH`, `LD_*`, `GIT_*`, `FUGARO_*`, a provider's) is refused in the runner too.
- **F20 (Gap).** Settings: `layer.profiles.*.<key>` rows exist (`settings/meta_layer.go`, `registry.go`, `cli/settings_set.go`), but none for `secrets`. It mirrors `workflows.*.secrets` (an entry list keyed by `name`, `widens: true`). `executableChanges` (`config_publish.go`) does not gate secrets, and need not: a secret is not executable.
- **F21 (Gap).** `schemas/project-layer.schema.json` `$defs/profile` has `additionalProperties: false`, so it needs `secrets`.
- **F22 (Rule).** Name collision: `profiles.<p>.secrets` means the job shape in `docs/project-layer.md` (the shared-job rows) and in D1266's text. The docs must qualify both from now on; the settings keys already differ (`layer.profiles.*.secrets` against `job_profiles.*.secrets`).
- **F23 (Rule).** `SECURITY.md` already says the service "serves a per-repository coding job alone", which is stale: `ClassProfileJob` is served. It is rewritten with B5.
- **F24 (Gap).** Tests use `secrets` as the probe for a repo-only key: `config/layer_test.go` ("secrets are repo-only", and the hostile-profile-name cases). They need another repo-only key, such as `followup.trusted`, which stays repo-only in the layer.

## Decisions

Numbers D4030–D4049; D4030–D4034 used (D4034 withdrawn).

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| Spec | One spec or two; `allow_public` too; list shape; what gates a profile secret's fetch | One spec; both keys; one flat list; `allow_data_to` alone | Owner, 2026-12-11: as recommended, before the spec was written (`spec.md` header). The gate answer was **reconfirmed on 2026-12-12** after review round 1 found it wider than the spec said (F19): a layer writer picks among the admitted secrets, and the per-workflow bound goes. Keep it, and document it |
| D4030 | An older CLI refuses a project whose node carries `followup` or whose layer carries a profile `secrets` (F1, F12) | Accept, as with `review_floor`: both keys omitted when unset, a `skewWarning` line after publish for each, and the layer's scope refusal for a key a newer release allows says to upgrade Fugaro, not to republish | Owner, 2026-12-11: as recommended. Precedent, and no version bump for a field an old runner ignores safely |
| D4031 | Where the agent-session refusal for a `followup.*` widening applies (F5, F6) | The local layer only; fix §7 to match the code | Owner, 2026-12-11: **every layer, not the recommendation.** `settingsAgentKeepRefusal` refuses a `followup.*` widening in an agent session at the local and repo layers: an `--add`, `allow_public true`, and an unset or removal whose fall-through value is wider. The landing test flips; §7 becomes true as written |
| D4032 | Bitbucket has no collaborator check, so a project list reaches repos a listed account cannot write to (F7) | Accept and document: the project list holds only people with write access to every repository of the project, and a repository narrows it with its own list | Owner, 2026-12-11: as recommended |
| D4033 | Where the early refusal of an uncovered repository lives (F16, F17) | At launch, from the RTDB record the service enforces, with the `fugaro secrets allow NAME owner/repo` line; `validate` unchanged (D1271 kept) | Owner, 2026-12-11: as recommended. Spec B4 narrowed |
| D4034 | The runner silently skips a declared name the last `update` planned as ignored (F14) | Fetch from the credentials service whatever the ignored list says | Owner, 2026-12-11: as recommended. **Withdrawn the same day** after the owner asked why per-repository jobs still came up: always-shared removed them, a profile job carries no ignored list and already fetches every declared name, so there is nothing to decide |

## Resolutions

These have one defensible answer each.

- **R1 (F2).** The runner reads `followup` from the node. No task field, and the launcher never carries it.
- **R2 (F3).** The local config's validator takes an entry that is a valid ID for any provider and names both formats in its refusal. The runner uses the entries in its repository's provider's format.
- **R3 (F4; amended in review round 3).** One settings row per key: `followup.trusted` and `followup.allow_public` gain the `local` and `policy` layers. The WINS column shows what a run gets: repo if the file writes it, then the published node, then the default. A local value that differs from the node is shown as unpublished. `followup` never joins `shared`.
- **R4 (F8, F9).** Shared, update and reseed follow `review_floor`: `sharedForbidden` and `sharedNeverPublished`, a `policyConfigDrift` entry, and a `reseedPolicyKeys` case (`setList` for `trusted`).
- **R5 (F10).** The docs state that an explicit `trusted: []` in a repository's file trusts nobody, whatever the project says.
- **R6 (F11).** `run --help` says "on the base branch". It is fixed in T-A4's help line.
- **R7 (F15).** For v2, `workflowSecretByName` no longer reads the repository's file, or any workflow. The repository comes from the run token's verified identity, and the record's rule decides. A refusal still fails the run with the `fugaro secrets allow NAME owner/repo` line (`refusedWorkflowSecret`). v1 (by variable) is unchanged. D3459's file read and its per-workflow bound are superseded (F19). The rest stands: the repository comes from the signed token, and the record is never read on a parse error.
- **R8 (F18, F21).** `projectLayerProblems` refuses a profile secret whose name has no `workflow_secrets` entry, or that fails the repo file's name or variable checks. The schema gains `secrets` on `$defs/profile`.
- **R9 (F19, F22, F23).** `SECURITY.md` states that the record is the bound: a run of X can get every secret the record admits for X, and the layer only chooses which the runner exports. It also rewrites the stale "per-repository coding job alone" sentence. `docs/project-layer.md` qualifies the job shape's `profiles.<p>.secrets`.
- **R10 (F20).** `layer.profiles.*.secrets` gets a settings row, an entry list keyed by `name` with `widens: true`. An agent session is already refused every `layer.profiles.*` write (`settingsProfilesRefusal`), and only managed projects take writes, so the row needs no new fence.
- **R11 (F24).** The layer tests' repo-only probe moves to another repo-only key.

- **R12 (review round 1).** `update` is a path around D4031. An agent session may run `fugaro update` on a managed project, and its policy stage refuses only what `loosening()` collects (`policyLoosening`, `policyAccountWidening`, `policyCraftWidening` in `init_policy_publish.go`). A widened `followup` is added there: the member created, a `trusted` entry added, or `allow_public` turned on. `project policy publish` already fails closed on a changed member it does not judge.
- **R13 (review round 1).** A local config silent about `followup` publishes the node's value unchanged, as `review_floor` does (`keepReviewFloor`), so a teammate's machine never erases the project list. The owner removes the list by writing an explicit empty block, `followup: {}`.
- **R14 (review round 1; amended in round 3).** "Wider" in D4031 means the write adds any ID the current value lacks, or turns `allow_public` on. A string-list key has no set mode in `settings` (U1). When the fall-through value cannot be read (the node is unreadable in the session), the write is refused: a guard fails closed.
- **R15 (review round 1).** GitHub's collaborator check admits an organisation `MEMBER`, who may only read a repository. D4032's documentation therefore covers both providers: the project list holds only people with write access to every repository.
- **R16 (review round 1).** Profile secrets are for run time only. The catalog image build's `_SECRET_ENVS` (`images/derived/cloudbuild.yaml`) is not fed from a profile; that would be its own spec.
- **R17 (review round 1).** `checkPullRequest`'s refusal names `fugaro.yaml` only. With a project value it names either place.

- **R18 (review round 2).** On an unmanaged project, `project policy publish` runs no gate, so an agent session that edits the local file could publish a wider `followup`. `runProjectPolicyPublish` refuses it there too, by R14's rule. That makes D4031's "every layer" hold on every path that writes the node.

- **Accepted, review round 3.** An agent session can hand-edit the owner's local `followup`, and the owner's own next `update` publishes it without asking, as it does a grant (`init_policy_publish.go`). The fence is on the agent's own `settings`, `update` and `publish`, not on the file.

## Open tensions

None. D4031 departs from the recommendation, and nothing else pulls against it: both new local-layer writes (D4031 and R10) are fenced in an agent session the same way.

## Open items

None. The two modules share no interface, and inside `profile-secrets` the wire between the service and the runner does not change: v2 keeps its request, its answer and its refusal code.

## UNVERIFIED

- **U1 (settled in review round 3: no; a string-list key takes only `--add`/`--remove`).** Whether `settings set followup.trusted <list>` (set mode, not `--add`) is accepted for a list key today. The `followup-trust` settings task settles it.
