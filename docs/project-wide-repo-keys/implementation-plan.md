# Implementation plan: follow-up trust and workflow secrets, set once for the project

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- One spec, two modules with no dependency between them: `followup-trust` and `profile-secrets`.
- `followup.trusted` and `followup.allow_public`, as one flat list, live in the local config and are published to the node. The runner reads them from the node, never from the task (R1).
- An older CLI is accepted to refuse until it upgrades: both keys are omitted when unset, and a skew line follows each publish (D4030).
- An agent session is refused a `followup.*` widening at every layer, including a fall-through unset (D4031, not the recommendation).
- Bitbucket: the risk is accepted and documented (D4032).
- The early refusal is at launch, from the RTDB record; `validate` is unchanged (D4033).
- The credentials service's v2 stops reading the repository's file, so the record's rule is the whole gate (R7).
- No runner or plan-time change is needed for delivery: every repository runs on a profile job (F14; D4034 withdrawn).

Planning reads (2026-12-11): `planning.decoupling` is `true`, and the project's rigor default is `startup`, with no per-repository entry. So edges would be broken aggressively. The pass found none to break; see "Edges" below.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md` and `.claude/rules/credentials-service.md` (for `internal/credsvc/**` and `SECURITY.md`) apply. Tests are hermetic. A new test file in `internal/cli` carries `//fugaro:labels`. No secret-shaped literal, and no real account ID in a fixture: use an obvious placeholder (`100000001`, a zero-filled Bitbucket ID).
- Run targeted tests, named in each task. Run the Docs filter for a doc change.
- **Always:** build, `gofmt -l .` and `go vet ./...` before each commit; a pinned doc sentence and its test change together; no message over 140 characters.
- **Ask first:** a policy node version bump (D4030 says none); a new layer `version`; any change to v1 of the workflow-secret route.
- **Never:** edit `.github/workflows/`; put `followup` in the shared config or the task spec; write a secret value into the layer, the node or a log.

## Global constraints and review focus

- A run's trust list comes from the policy node or the repository's file on the base branch, never from launcher-written text (R1). Pinned by A3's `TestFollowupProjectListComesFromTheNodeOnly`.
- The repository wins whole when its file writes the key; an explicit `[]` trusts nobody (R5). Pinned by A3.
- A project entry of the other provider's format is never trusted (R2). Pinned by A3's `TestFollowupProjectListFiltersByProvider`.
- An older runner ignores the node's `followup`, so it trusts fewer people, never more. Nothing tests that across releases; the reconciliation's F1 records it.
- The credentials service serves a workflow secret only under the record's rule for the run token's repository (R7). Pinned by B4's `TestV2ServesAnAdmittedNameTheFileDoesNotDeclare` and `TestV2RefusesANameTheRuleLeavesOut`.
- An agent session cannot widen follow-up trust by `settings`, `update` or `project policy publish`, managed or not (D4031, R12, R18). Pinned by A2 and A4b. A profile secret is fenced from `settings` only (B5). `config publish` and a direct bucket write are not fenced, because whoever writes the layer picks among admitted secrets by the owner's accepted F19.

## Tasks

Module `followup-trust`: A0 to A5. Module `profile-secrets`: B0 and B2 to B6 (B1 folded into B0: the scope flip breaks its tests in the same commit). Both modules: D1.

### A0: the follow-up fields and their checks

- Acceptance:
  - `localcfg.Config` has `Followup *config.Followup` (`yaml:"followup,omitempty"`), and `localcfg` validates it: each `trusted` entry passes `config.ValidFollowupID`, with no duplicates. The refusal names both formats (R2).
  - `projectpolicy.Policy` has `Followup *config.Followup` (`json:"followup,omitempty"`), `followup` is in `knownTopLevelKeys`, and the node decode validates it the same way and refuses a bad entry.
  - `config.ValidFollowupID(id string) bool` accepts an ID valid for either provider, built from the regexes `validateFollowup` already uses (moved, not copied).
  - No other reader or writer uses the fields.
- Files: `internal/localcfg/localcfg.go`, `internal/projectpolicy/policy.go`, `internal/config/validate.go`, `internal/projectpolicy/policy_test.go`, `internal/localcfg/localcfg_test.go`, `internal/config/config_test.go`. Six files: the fields and their checks land together, so no later task builds on an unchecked value.
- Interfaces: produces the two fields and `ValidFollowupID`, which A1, A2, A3 and A4a consume.
- Tests: `TestPolicyDecodesFollowupMember`, `TestPolicyRefusesABadFollowupEntry`, `TestProjectFollowupValidated`, `TestProjectFollowupAcceptsBothProviders`, `TestValidFollowupIDEitherProvider`.
- Command: `go test ./internal/projectpolicy/ ./internal/localcfg/ ./internal/config/ -run 'Followup' -count=1`.
- Red step: `TestPolicyDecodesFollowupMember` fails today, because the key lands in `UnknownKeys`.
- Depends on: none.
- Commit: `project-wide-repo-keys A0: the followup fields of the local config and the policy node`.
- Reviewer tier: opus. It is a wire format the runner trusts.

### A1: the follow-up block is never shared

- Acceptance: `Shared()` strips `followup`, and `ParseShared` refuses it through `sharedForbidden` and `sharedNeverPublished` (R4).
- Files: `internal/localcfg/shared.go`, `internal/cli/sharedcfg.go`, `internal/localcfg/shared_test.go`, `internal/cli/sharedcfg_test.go`.
- Interfaces: consumes A0's field.
- Tests: `TestSharedStripsFollowup`, and the extended `TestSharedConfigRefusesEveryForbiddenSection`.
- Command: `go test ./internal/localcfg/ ./internal/cli/ -run 'SharedStripsFollowup|SharedConfigRefusesEveryForbiddenSection' -count=1`.
- Red step: `TestSharedStripsFollowup` fails, because `Shared()` copies the field.
- Depends on: A0 (the field).
- Commit: `project-wide-repo-keys A1: the owner's followup block is never shared`.
- Reviewer tier: opus. The shared-config fence.

### A2: publish, update drift and the skew line

- Acceptance:
  - `buildProjectPolicy` writes `lc.Followup` when it is set. A local config silent about `followup` keeps the node's value, and `followup: {}` clears it (R13).
  - `loosening()` counts a widened `followup` (the member created, a `trusted` entry added, `allow_public` turned on), so `update`'s policy stage refuses it in an agent session (R12). It is a loosening, not a grant, so `grantOnly()` does not waive the gate for it.
  - `runProjectPolicyPublish` refuses the same widening in an agent session on an unmanaged project too, where no publish gate runs (R18).
  - `policyConfigDrift` reports `followup`, and `reseedPolicyKeys` reseeds it (`setList` for `trusted`).
  - `skewWarning` prints one line, under 140 characters, when the node carries `followup` (D4030).
- Files: `internal/cli/project_cmd.go`, `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd_test.go`, `internal/cli/init_policy_publish_test.go`.
- Interfaces: consumes A0's fields and `ValidFollowupID`. Produces the published member.
- Tests: `TestPublishWritesProjectFollowup`, `TestPublishKeepsFollowupWhenTheFileIsSilent`, `TestPublishClearsFollowupOnAnEmptyBlock`, `TestUpdateInAnAgentSessionRefusesAWidenedFollowup`, `TestPolicyPublishInAnAgentSessionRefusesAWidenedFollowup`, `TestUpdateDriftNamesFollowup`, `TestSkewWarningNamesFollowup`.
- Command: `go test ./internal/cli/ -run 'ProjectFollowup|FollowupWhenTheFileIsSilent|FollowupOnAnEmptyBlock|WidenedFollowup|DriftNamesFollowup|SkewWarningNamesFollowup' -count=1`.
- Red step: `TestPublishWritesProjectFollowup` fails, because the member is absent.
- Depends on: A0 (the fields).
- Commit: `project-wide-repo-keys A2: the owner's followup block is published, drift-checked and skew-warned`.
- Reviewer tier: opus.

### A3: the runner's precedence

- Acceptance:
  - After the config is resolved (`resolveConfig`, and `readBaseConfig` for a follow-up), if `Res.SourceOf("followup.trusted") != SourceRepo` and the node carries `followup.trusted`, the run's list is the node's entries in its provider's format.
  - `allow_public` resolves the same way, on its own.
  - The repository's own file wins whole, and an explicit `[]` trusts nobody.
  - Review mode is untouched (A4 in the reconciliation).
  - `checkPullRequest`'s refusal names `fugaro.yaml` or the project config (R17), under 140 characters.
- Files: `internal/runner/followup.go`, `internal/followup/trust.go`, `internal/runner/followup_test.go`, `internal/followup/select_test.go`.
- Interfaces: consumes A0's node field. Produces `followup.ForProvider(ids []string, provider string) []string`.
- Tests: `TestFollowupProjectListAppliesWhenTheFileIsSilent`, `TestFollowupRepoListWinsWhole`, `TestFollowupExplicitEmptyTrustsNobody`, `TestFollowupProjectListFiltersByProvider`, `TestFollowupProjectAllowPublic`, `TestFollowupProjectListComesFromTheNodeOnly`, `TestFollowupNodeReadFailureStopsTheRun`.
- Command: `go test ./internal/runner/ ./internal/followup/ -run 'Followup' -count=1`.
- Red step: `TestFollowupProjectListAppliesWhenTheFileIsSilent` fails, because a comment by a project-listed account is dropped.
- Depends on: A0 (the node field).
- Commit: `project-wide-repo-keys A3: the runner takes the project's followup trust when the repository's file is silent`.
- Reviewer tier: opus, with an independent review. It decides whose comments steer a run.

### A4a: settings, read and write

- Acceptance:
  - The `followup.trusted` and `followup.allow_public` rows gain the `local` and `policy` layers, never `shared` (R3).
  - `settings set … --layer local` writes the local config and owes the policy publish.
  - `settings get` prints the WINS layer as a run sees it: repo, then the published node, then the default. A local value that differs from the node is shown as unpublished, because the runner never reads the local config (R3).
  - U1 is settled by the code: a string-list key takes only `--add`/`--remove` (`settings set` help), and a list emptied by `--remove` is refused, so `trusted: []` and `followup: {}` are written by hand.
- Files: `internal/settings/registry.go`, `internal/cli/settings_read.go`, `internal/cli/settings_cloud.go`, `internal/cli/settings_set.go`, `internal/cli/settings_set_test.go`, and `schemas/settings.schema.json` if a row's default sentence changes.
- Interfaces: consumes A0's fields.
- Tests: `TestSettingsGetFollowupNamesTheDecidingLayer`, `TestSettingsSetFollowupLocalOwesPublish`, `TestSettingsFollowupNeverShared`.
- Command: `go test ./internal/cli/ ./internal/settings/ ./schemas/ -run 'SettingsGetFollowup|SettingsSetFollowup|SettingsFollowup|SettingsSchema' -count=1`.
- Red step: `TestSettingsSetFollowupLocalOwesPublish` fails, because `--layer local` is refused for a repo-only row.
- Depends on: A0 (the fields).
- Commit: `project-wide-repo-keys A4a: settings read and write the project's followup block`.
- Reviewer tier: standard.

### A4b: the agent-session fence, every layer

- Acceptance:
  - `settingsAgentKeepRefusal` refuses, in an agent session, a `followup.*` write that widens at the `local` or `repo` layer (D4031). Wider is R14's rule: any ID added, or `allow_public` turned on. A repo-layer unset or removal is judged against its fall-through value (local, then the node), and when that value cannot be read the write is refused. The node is read only when the agent-session marker is set, so a write at the owner's own terminal makes no new read.
  - The function's doc comment, which counts "two directions" (D3425), names the third.
  - A narrowing still lands.
  - `TestSettingsSetTheNewTypedRowsAreRefusedInAnAgentSession`'s followup case flips to refused.
  - `run --help` says trust is read "on the base branch" (R6).
- Files: `internal/cli/settings_set.go`, `internal/cli/settings_set_test.go`, `internal/cli/run.go`.
- Interfaces: consumes A4a's local-layer write.
- Tests: `TestAgentSessionRefusedFollowupWideningEveryLayer`, `TestAgentSessionRefusedFollowupFallThroughUnset`, `TestAgentSessionRefusedFollowupPlainValue`, `TestAgentSessionRefusedFollowupUnreadableNode`, `TestAgentSessionFollowupNarrowingLands`, the flipped typed-rows test, and the help-text test if one pins `run --help`.
- Command: `go test ./internal/cli/ -run 'AgentSession.*Followup|TheNewTypedRowsAreRefusedInAnAgentSession' -count=1`.
- Red step: `TestAgentSessionRefusedFollowupWideningEveryLayer` fails, because the repo-layer add lands.
- Depends on: A4a (the local-layer write it fences; also `settings_set.go`, which both edit).
- Commit: `project-wide-repo-keys A4b: an agent session cannot widen follow-up trust at any layer`.
- Reviewer tier: opus. A write guard.

### A5: follow-up trust end to end

- Acceptance: one test drives the owner's local `followup` block through publish into a fake node and `settings get` (which names the policy layer), then through a runner follow-up bootstrap, and shows that a comment by a project-listed account of the repository's provider is selected while one of the other format is not.
- Files: `internal/runner/followup_project_test.go` (new), `internal/cli/settings_followup_project_test.go` (new).
- Interfaces: consumes A1, A2, A3 and A4a.
- Tests: `TestProjectFollowupReachesTheRunner`, `TestProjectFollowupSettingsGetNamesPolicy`.
- Command: `go test ./internal/runner/ ./internal/cli/ -run 'TestProjectFollowup' -count=1`.
- Red step: none possible before A1 to A3; it is written against them.
- Depends on: A1, A2, A3, A4a (it drives all four).
- Commit: `project-wide-repo-keys A5: the project's followup trust reaches a follow-up run`.
- Reviewer tier: opus.

### B0: a profile may declare secrets

- Acceptance:
  - `config.Profile` has `Secrets []Secret` (the type a workflow's `secrets` already uses), and `resolveWorkflows` carries it into the workflow under the overlay's replace-whole rule.
  - `validateProfile` gives a profile's `secrets` the repository file's name and variable checks: reserved names, Claude and Codex names, `credential-*`, and a variable the run reserves. Those checks are inline in `config.Validate`, so B0 extracts them into one helper in `internal/config/validate.go` that both call.
  - The scope row `workflows.*.secrets` becomes `InProfile|InRepo`, and `whySecrets` drops "one repository's Secret Manager entries".
  - `docs/project-layer.md` changes with it, in full for this plan:
    - the §5 secrets row, which `TestScopeTableMatchesDocs` holds equal to the code;
    - the §5 `followup.*` rows, saying the owner's project block is the default;
    - §7's widening sentence, which D4031 makes true;
    - the job shape's `profiles.<p>.secrets`, qualified (R9);
    - an explicit `trusted: []` (R5);
    - §8's "The project layer cannot hold … `secrets`" and its "What already bounds it" paragraph, which gain the record-rule bound (F19).
  - `schemas/project-layer.schema.json` `$defs/profile` allows `secrets`.
  - The tests that the flip breaks change with it: `layer_test.go`'s "secrets are repo-only" and hostile-name cases move their repo-only probe to `followup.trusted` (R11), and `scope_test.go` expects profile or repo.
- Files: `internal/config/layer.go`, `internal/config/scope.go`, `internal/config/resolve.go`, `internal/config/validate.go`, `internal/config/layer_test.go`, `internal/config/scope_test.go`, `schemas/project-layer.schema.json`, `docs/project-layer.md`. Eight files: the scope flip breaks the two test files and the pinned §5 row in the same commit, and the checks it reuses live in `validate.go`.
- Interfaces: produces the field, its checks and its scope, which B2, B5 and B6 consume.
- Tests: `TestScopeTableMatchesDocs`, `TestProfileSecretsMergeIntoTheWorkflow`, `TestProfileSecretsRefuseAReservedName`, `TestProfileSecretsRefuseAReservedVariable` the updated `layer_test.go` and `scope_test.go` cases, the schema test, and the Docs filter.
- Command: `go test ./internal/config/ ./schemas/ -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: `TestProfileSecretsMergeIntoTheWorkflow` fails, because the layer refuses `profiles.p.secrets`.
- Depends on: A0 (one file, `internal/config/validate.go`). The `docs/project-layer.md` rows for `followup.*` are B0's too, so the two modules share documents but no code.
- Commit: `project-wide-repo-keys B0: a project-layer profile may declare workflow secrets`.
- Reviewer tier: opus. Secrets and a format.

### B2: the publish gate and the older-CLI wording

- Acceptance:
  - `projectLayerProblems` refuses a profile secret whose name has no `workflow_secrets` entry, naming the entry to add (R8). Every caller (publish, managed publish, update's layer stage) inherits it.
  - `config publish` prints one skew line when a profile declares `secrets` (D4030).
  - `findLayer`'s refusal, and the same text in `settings_layer.go`, of a key this release scopes out says "or upgrade Fugaro" beside the republish fix (D4030). This helps the release after: a CLI one release behind prints its own text.
- Files: `internal/cli/config_publish.go`, `internal/cli/layer_resolve.go`, `internal/cli/settings_layer.go`, `internal/cli/config_publish_test.go`, `internal/cli/layer_resolve_test.go`.
- Interfaces: consumes B0's field.
- Tests: `TestConfigPublishRefusesAProfileSecretWithNoEntry`, `TestConfigPublishSkewLineForProfileSecrets`, `TestFindLayerScopeRefusalNamesUpgrade`.
- Command: `go test ./internal/cli/ -run 'ProfileSecretWithNoEntry|SkewLineForProfileSecrets|FindLayerScopeRefusalNamesUpgrade' -count=1`.
- Red step: `TestConfigPublishRefusesAProfileSecretWithNoEntry` fails, because the layer publishes.
- Depends on: B0 (the field).
- Commit: `project-wide-repo-keys B2: config publish refuses a profile secret the owner has not declared`.
- Reviewer tier: opus.

### B3: the launch refusal

- Acceptance:
  - At launch, for each secret the resolved workflow declares (from the profile or the repository's own file), a `creds/projectsecrets` rule for the name that leaves this repository out refuses the launch with `fugaro secrets allow NAME owner/repo` (D4033).
  - A name with no rule is left as today.
  - The record is read where the launcher can read it (an owner or operator with a database role). A launcher that cannot read it skips the check with one log line naming the failed read, and the credentials service still refuses at run time.
  - The check sits in `embedProjectLayer` (`run_layer.go`), which `finishLaunch` (run, follow-up, batch, mailbox) and the orchestrator reach with the layer in hand. A launch with no checkout resolves no profile, so its check is skipped with one log line. A retry or a reused task (`finishLaunch` skips `embedProjectLayer` for them) is not re-checked. `troubleshoot`'s launch is exempt, so the run that diagnoses an uncovered secret still starts. In each of these cases the credentials service still refuses at run time. A review job declares no workflow secret and is not checked.
  - `validate` is unchanged.
- Files: `internal/cli/launch_workflow_secrets.go` (new), `internal/cli/launch_workflow_secrets_test.go` (new), `internal/cli/run_layer.go`.
- Interfaces: reads `creds.ProjectSecrets` and the resolved workflow's existing `Secrets`. It needs no B0 field: a repository's own declaration exercises it today.
- Tests: `TestLaunchRefusesASecretTheRuleLeavesOut`, `TestLaunchPassesASecretWithNoRule`, `TestLaunchSkipsAnUnreadableRecord`, `TestLaunchWithNoCheckoutSkipsTheCheck`, `TestTroubleshootLaunchIsNotChecked`, `TestFollowupLaunchRefusesASecretTheRuleLeavesOut`.
- Command: `go test ./internal/cli/ -run 'TestLaunch.*Secret' -count=1`.
- Red step: `TestLaunchRefusesASecretTheRuleLeavesOut` fails, because the launch proceeds.
- Depends on: none.
- Commit: `project-wide-repo-keys B3: a launch is refused a workflow secret its rule leaves out`.
- Reviewer tier: opus.

### B4: the credentials service gates v2 on the record alone

- Acceptance:
  - `workflowSecretByName` no longer reads the repository's file or any workflow. The repository comes from the run token's verified identity, and `projectSecretReadable` decides (R7).
  - The refusal code and text are unchanged, and v1 is unchanged.
  - D3459's file read and per-workflow bound get a "superseded by R7" note in `docs/ground-rules/reconciliation.md`, and `docs/project-workflow-secrets/README.md` says that a layer profile may declare a secret and that the record's rule is the gate.
- Files: `internal/credsvc/workflowsecrets.go`, `internal/credsvc/workflowsecrets_test.go`, `docs/ground-rules/reconciliation.md`, `docs/project-workflow-secrets/README.md`.
- Interfaces: none new. The wire is unchanged.
- Tests: `TestV2ServesAnAdmittedNameTheFileDoesNotDeclare`, `TestV2RefusesANameTheRuleLeavesOut`, `TestV2NeverReadsTheRepositoryFile`, and the existing D3459 tests rewritten.
- Command: `go test ./internal/credsvc/ -run 'WorkflowSecret|V2' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: `TestV2ServesAnAdmittedNameTheFileDoesNotDeclare` fails with `ErrorWorkflowSecretNotAllowed`.
- Depends on: none.
- Commit: `project-wide-repo-keys B4: the credentials service serves a workflow secret by its rule alone`.
- Reviewer tier: opus, with an independent review. It is the credentials service.

### B5: the layer profile's secrets setting

- Acceptance:
  - `layer.profiles.*.secrets` is a settings row: an entry list keyed by `name`, with `widens: true` (R10).
  - An agent session is refused it like every `layer.profiles.*` write, by the existing `settingsProfilesRefusal`, which a test pins for this key.
- Files: `internal/settings/meta_layer.go`, `internal/settings/registry.go`, `internal/cli/settings_set.go`, `schemas/settings.schema.json`, `internal/cli/settings_set_test.go`. `TestSettingsSchema` holds the schema's `keyDefaults` to every row.
- Interfaces: consumes B0's scope.
- Tests: `TestSettingsLayerProfileSecretsRow`, `TestAgentSessionRefusedLayerProfileSecrets`.
- Command: `go test ./internal/settings/ ./internal/cli/ ./schemas/ -run 'LayerProfileSecret|SettingsSchema' -count=1`.
- Red step: `TestSettingsLayerProfileSecretsRow` fails, because the key is unknown.
- Depends on: B0 (the scope). It also waits on A4b, which shares `settings_set.go` and `settings_set_test.go`, and so comes after A4a's `registry.go` too (one file, not behaviour).
- Commit: `project-wide-repo-keys B5: settings write a layer profile's secrets, fenced as a widening`.
- Reviewer tier: standard. It adds no guard.

### B6: a profile secret end to end

- Acceptance:
  - One test publishes a layer whose profile declares a secret and resolves a repository that names only the profile. It shows that the launch passes for a covered repository and refuses an uncovered one.
  - A runner bootstrap on a profile job against a fake credentials service fetches the name by v2 and exports its variable.
- Files: `internal/cli/profile_secrets_e2e_test.go` (new), `internal/runner/workflowsecrets_test.go`.
- Interfaces: consumes B0, B2, B3 and B4.
- Tests: `TestProfileSecretLaunchesAndRefuses`, `TestRunnerFetchesAProfileSecret`.
- Command: `go test ./internal/cli/ ./internal/runner/ -run 'ProfileSecret' -count=1`.
- Red step: none possible before B2 to B4.
- Depends on: B2, B3, B4 (it drives all three; B0 through B2).
- Commit: `project-wide-repo-keys B6: a profile's secret reaches a run`.
- Reviewer tier: opus.

### D1: SECURITY.md, the website and the plugin

- Acceptance:
  - `SECURITY.md` and `website/content/security.md` say the trust list may be the project's, read from the owner-published node, and that a repository's own list wins.
  - They say the project list holds only people with write access to every repository: Bitbucket has no collaborator check, and GitHub's admits an organisation member who may only read (D4032, R15).
  - They say a workflow secret's reach is its record rule: a run of repository X can get every secret the record admits for X, whatever the layer declares, and the layer only chooses which of them the runner exports (F19, R9). The stale "per-repository coding job alone" sentence goes.
  - `plugin/skills/setup/reference/decisions.md` §6 and `plugin/skills/working/reference/followup.md` name the project block.
- Files: `SECURITY.md`, `website/content/security.md`, `plugin/skills/setup/reference/decisions.md`, `plugin/skills/working/reference/followup.md`, `internal/cli/docs_security_test.go`.
- Tests: `go test ./internal/cli/ -run Docs`, `go test ./plugin/...`, and `npm run check` in `website/`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`.
- Red step: a new pinned sentence in `docs_security_test.go` fails first.
- Depends on: A3, A4b and B4. `SECURITY.md` describes these fences only once they are on `main`.
- Commit: `project-wide-repo-keys D1: security and skill docs for project-wide follow-up trust and profile secrets`.
- Reviewer tier: opus (security-reviewer: `SECURITY.md`, plugin skills).

## Parallel execution

Levels (tasks in one level run at once):

| Level | Tasks |
| --- | --- |
| 0 | A0, B3, B4 |
| 1 | A1, A2, A3, A4a, B0 |
| 2 | A4b, A5, B2 |
| 3 | B5, B6, D1 |

Critical path: four levels, on two chains: A0 → A4a → A4b → B5 (or D1), and A0 → B0 → B2 → B6. The first is kept for shared settings files and D1's order. The second is kept because B0 reuses checks in A0's `validate.go` and B2 gates on B0's field.

### Edges

The contract-first pass is on (`planning.decoupling: true`, rigor `startup`) and broke no edge. A1, A2, A3 and A4a wait on A0, and B2 and B5 wait on B0. In each case the interface they need is a struct field and its validation, so the contract would be the whole of A0 or B0: the provider needs it too, and a contract that is the task it unblocks is a loss. A0 and B0 are therefore the first real tasks, each small, and everything else in its module fans out behind it.

Edges kept:
- A1, A2, A3 and A4a on A0: they read the fields A0 adds.
- B2 and B5 on B0: the layer must accept `profiles.<p>.secrets` before a gate or a setting can write one.
- B0 on A0: one file (`internal/config/validate.go`).
- D1 on A3, A4b and B4: the security text describes only fences that exist.
- A4b on A4a: behaviour (it fences the local-layer write A4a creates) and one file.
- B5 on A4b: one file (`internal/settings/registry.go`, `internal/cli/settings_set.go`, `internal/cli/settings_set_test.go`).
- A5 on A1, A2, A3 and A4a; B6 on B2, B3 and B4: end to end.

B3 and B4 depend on nothing: the launch check and the service's gate work on a repository's own declaration today.

### Shared files

| File | Tasks (level) |
| --- | --- |
| `internal/cli/settings_set.go`, `internal/cli/settings_set_test.go` | A4a (1), A4b (2), B5 (3) |
| `internal/settings/registry.go`, `schemas/settings.schema.json` | A4a (1), B5 (3) |
| `internal/config/validate.go` | A0 (0), B0 (1) |
| `internal/runner/workflowsecrets_test.go` | B6 (3) only |

Every other file has one writer. No level holds two writers of one file.

### Graph read

`fugaro plan graph --plan docs/project-wide-repo-keys/implementation-plan.md` (Fugaro 0.39.0, 2026-12-11) reads the graph with no refusal: `levels: 4`, `critical_path: A0, A4a, A4b, B5`, `bottleneck: A0`. No edge was broken, so the path is the same before and after. The read printed no estimate line on this machine. Any estimate is informational and reserves no budget.

## Checks

Checks 1150–1159 are reserved. Two are used, both owner-run; no agent performs any step of them.

- **Check 1150:** a project-wide follow-up trust on the live installation. The owner adds their own account ID with `fugaro settings set followup.trusted --add <id> --layer local`, runs `fugaro update`, and comments on a pull request in a repository whose `fugaro.yaml` sets no `followup.trusted`. The run picks the comment up. Removing the ID and updating again leaves the next comment ignored.
- **Check 1151:** a profile secret on the live installation. The owner adds a `workflow_secrets` entry and a value (`fugaro secrets set NAME`), declares the name in a layer profile and runs `fugaro config publish`, then launches a run on a repository whose file names only that profile. The run's test step sees the variable. An uncovered repository is refused at launch with the `secrets allow` line.

## After-deploy steps

None beyond `fugaro update`, which publishes the node member and the credentials service. The release notes' `### For operators` says that teammates must upgrade their CLI before the owner publishes either key (D4030).

## Considered and declined

- A node version bump for `followup` (D4030): an older runner ignores the member safely, and the older CLI's refusal is the precedent.
- `validate` reading the local config (D4033, D1271 kept).
- A runner change for ignored names (D4034, withdrawn): no live job carries the list.
- Profile secrets at image build time (R16): run time only.
- A cross-release test that an older runner ignores `followup`: it cannot run in one tree. A3's decode tests show the member is optional.
- Removing the dead per-repository secret planning (`infra.Readiness`'s ignored list, `modules/workflow`): outside this spec (F14).
