# Implementation plan: every repository is shared

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: nothing is implemented, and no task is approved**; each task needs the owner's explicit go.

The answers that shaped it: every workflow maps to the (profile, entry) job `catalog.JobImage` resolves for it, the default entry when it names none (D3680); the mark goes without a per-installation gate, and until job-model's switch a baked workflow runs on the per-account shared job with the catalog default image — the launcher change waiting only for J4 (#4684) to merge (D3681, amended after review); every update but `--plan-only` retires a repository's root, the typed confirmations dropped, in an agent's session too (D3682, amended after review and asked again 2026-12-03). The baked-only keys keep the existing `ignoredRepoKeys` warning, widened to every shared launch (R3); they are never refused. Review round 2 added the launch gates (AS9), the image a workflow with no entry runs (R7) and the managed gate's admission on the retirement (R8).

## Conventions

- `CLAUDE.md` and `.claude/rules/terraform.md` apply. No task edits Terraform: the roots and modules stay until ground-rules UO6.
- Targeted tests only; `internal/cli` in full takes about 25 minutes.
- Always: the red step first; `go build ./... && gofmt -l . && go vet ./...` before the commit; comments explain why; messages stay under about 140 characters.
- Ask first: any new prompt or confirmation (the no-prompt policy); any change to `retireByItself` or to the unmanaged ordinary retirement (out of scope, F5).
- Never: a live cloud action from a run; `.github/workflows/` edits; `--total-timeout`.
- `fugaro update` stays safe with runs in flight: a retirement holds a job with an execution running (`rootRetireHolds`); `TestUpdateLeavesARunInFlightRunning` stays green in every task touching `internal/cli/init*.go`.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A baked workflow launches on a shared job with no flag | AS1, `TestLaunchProjectJobServesBakedWorkflows` |
| A launch never targets a per-repository job that is gone (R4) | AS8, `TestLaunchRefusesAGoneRepoJob` |
| `update` never applies a per-repository root | AS2, `TestRepoEngineAppliesNoRepoRoot` |
| A nil policy neither applies nor retires a root (R2) | AS2, `TestRetireHoldsOnANilPolicy` |
| An agent's update retires the root; `--plan-only` does not (D3682) | AS3, `TestAgentUpdateRetiresTheRoot`, `TestPlanOnlyRetiresNothing` |
| A root whose account no shared job serves is held (R5) | AS3, `TestRetireHoldsAnAccountNoProfileServes` |
| No `Shared`, `sharedRepo` or `SharedJobBaked` symbol is left | AS4 |
| The baked-only keys warn (R3) | AS7, `TestIgnoredKeysWarnOnEverySharedLaunch` |
| The launch gates judge the job the launch targets | AS9, `TestLaunchGatesReadTheTargetJob` |
| A retirement plan beyond its own deletes is refused (R8) | AS3, `TestRetireRefusesAPlanBeyondItsDeletes` |
| Every workflow has a mapping (D3680) | AS6, `TestUpdateMapsEveryWorkflow` |

## Tasks

### AS1: the launcher drops the checkout gate (F2, D3681)
- Acceptance: `launchProjectJobFor` places a `checkout: baked` workflow on the shared job its profile resolves, exactly as a `clone` one, with `infra.SharedJobBaked` unread; `admitSharedJobBaked` and `TestLaunchProjectJobKeepsBakedWorkflowsOnTheirOwnJob` are deleted; the tests whose baked fixtures assumed the per-repository job are moved to the shared job; the file's comments that say a baked workflow keeps its job are rewritten.
- Files: `internal/cli/project_job.go`, `internal/cli/project_job_test.go`, `internal/cli/troubleshoot_preflight_test.go`, `internal/cli/run_oauth_shared_test.go`.
- Interfaces: none produced; it stops reading `infra.SharedJobBaked`.
- Tests: `TestLaunchProjectJobServesBakedWorkflows` (no helper), `TestRunnerCandidatesMatchTheLauncher`, and the tests of the two fixture files.
- Command: `go test ./internal/cli/ -run 'TestLaunchProjectJobServesBakedWorkflows|TestRunnerCandidatesMatchTheLauncher|TestTroubleshootPreflight|TestOAuth' -count=1`
- Red step: drop `admitSharedJobBaked(t)` from `TestLaunchProjectJobServesBakedWorkflows`; it fails on the per-repository job.
- Depends on: AS9 (behaviour: the gates must judge the target job before a baked launch targets a shared one). **External:** job-model J4 (#4684) merged, so that `main` publishes the workflow map only for a switched installation (F8).
- Commit: `always-shared AS1: a baked workflow launches on the shared job`
- Reviewer tier: standard.

### AS2: update applies no per-repository root (rule 1, rule 4, R1, R2)
- Acceptance: `repoEngine` (`internal/cli/init.go`) takes its enrol-and-retire branch for every repository without reading `spec.Shared`; `retireEnrolledRoots` (`internal/cli/init_retire.go`) drops its `!spec.Shared` skip; `retireSharedRoot` keeps the admission check as `infra.SharedRepo` over the policy it was handed, and on a nil policy (a failed read, or no `budget.rtdb_url`) retires nothing and prints one line naming the cause (R2); the three tests stop setting `infra.SharedJobBaked`; the comments naming the mark in `init.go` and `init_repo_stage_test.go` are rewritten.
- Files: `internal/cli/init.go`, `internal/cli/init_retire.go`, `internal/cli/init_repo_stage_test.go`, `internal/cli/init_retire_shared_test.go`, `internal/cli/update_retire_root_test.go`.
- Interfaces: none produced; it stops reading `RepoSpec.Shared`.
- Tests: `TestRepoEngineAppliesNoRepoRoot` (new, `init_repo_stage_test.go`), `TestRetireHoldsOnANilPolicy` (new, `init_retire_shared_test.go`), and the existing `TestOnboardingASharedRepoAppliesNoTerraform`, `TestUpdateRetiresEveryRepoRoot`, `TestRetiredRootKeepsSecretContainers`, `TestRetireWaitsOnInFlight`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestRepoEngineAppliesNoRepoRoot|TestRetireHoldsOnANilPolicy|TestOnboardingASharedRepoAppliesNoTerraform|TestUpdateRetiresEveryRepoRoot|TestRetiredRootKeepsSecretContainers|TestRetireWaitsOnInFlight|TestRepoStage|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestRepoEngineAppliesNoRepoRoot`, a baked repository with the flag left false, fails: the root is planned.
- Depends on: AS1 (behaviour: a baked repository's root is retired only once its launches go to the shared job).
- Commit: `always-shared AS2: update applies no per-repository root`
- Reviewer tier: opus, independent review (it decides what `update` destroys).

### AS3: every update retires, and holds what a shared job cannot serve (D3682, R5, R8)
- Acceptance: `retireSharedRoot` drops its `canType` hold and its typed questions (`retireConfirm`, and `retireConsent`'s typed half), prints its banner and retires in every run but `--plan-only`, in an agent's session, under `--json` and `--non-interactive`; it keeps the managed gate's admission and audit record (`retireAdmit`, `retireRecorded`), and a plan beyond the retirement's own deletes (`notCovered`) is refused with one line (R8); `retireManaged`'s own path is unchanged; `rootRetireHolds` also holds a repository unless its profile's jobs serve every account `localcfg.Repo.ClaudeAccounts` lists, naming each one left out (R5); `retireByItself` and the unmanaged ordinary retirement are unchanged; `docs/design/update-in-flight.md`'s retirement row says it runs in every update; the file's stale comments are rewritten.
- Files: `internal/cli/init_retire.go`, `docs/design/update-in-flight.md`, `internal/cli/init_retire_agent_test.go` (new).
- Interfaces: none.
- Tests: `TestAgentUpdateRetiresTheRoot`, `TestPlanOnlyRetiresNothing`, `TestRetireHoldsAnAccountNoProfileServes`, `TestRetireRefusesAPlanBeyondItsDeletes`, `TestRetireAllowDeleteIsTheRetirementsOwnDeletes`, `TestUpdateLeavesARunInFlightRunning`, the Docs filter.
- Command: `go test ./internal/cli/ -run 'TestAgentUpdateRetiresTheRoot|TestPlanOnlyRetiresNothing|TestRetireHoldsAnAccountNoProfileServes|TestRetireRefusesAPlanBeyondItsDeletes|TestRetireAllowDeleteIsTheRetirementsOwnDeletes|TestUpdateLeavesARunInFlightRunning|Docs' -count=1`
- Red step: `TestAgentUpdateRetiresTheRoot` with `CLAUDECODE` set fails: the `canType` hold retires nothing.
- Depends on: AS2 (one file: `internal/cli/init_retire.go`).
- Commit: `always-shared AS3: every update retires a migrated root (D3682)`
- Reviewer tier: opus, independent review (a delete path with no confirmation).

### AS4: the mark goes (rule 1, F1, F10)
- Acceptance: `RepoSpec.Shared`, `repoCtx.sharedRepo`, `infra.SharedJobBaked` and `bakedOnSharedJob` are deleted; `TestABakedRepoIsNotMarkedSharedUntilTheSharedJobCarriesItsTools`, `TestSpecMarksASharedRepo`, `TestTheSharedMarkChangesNoTerraformInput` and `TestARepoNoProfileAdmitsIsUnmarked` are deleted or rewritten onto `SharedRepo`; the comments naming the mark in `init_policy_migrate.go`, `review.go` and `update_default_entry_test.go` are rewritten; `git grep -n 'SharedJobBaked\|sharedRepo()\|RepoSpec.Shared\|spec.Shared' -- 'internal/**/*.go'` finds nothing.
- Files: `internal/infra/spec.go`, `internal/infra/spec_test.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/review.go`, `internal/cli/update_default_entry_test.go`.
- Interfaces: removes `RepoSpec.Shared` and `infra.SharedJobBaked`.
- Tests: `TestSharedRepoIsTheAdmission` (new: admitted, not admitted, nil policy), `go build ./...`.
- Command: `go build ./... && go test ./internal/infra/ -run TestSharedRepoIsTheAdmission -count=1`
- Red step: the acceptance's `git grep` finds the symbols.
- Depends on: AS1, AS2, AS3 (they remove the other readers and comments the grep finds; one build).
- Commit: `always-shared AS4: RepoSpec.Shared and SharedJobBaked go`
- Reviewer tier: standard.

### AS5: the documents (F9)
- Acceptance: `docs/checkout.md`, `docs/project-layer.md` and `docs/git-providers.md` say every repository runs on its profile's shared job and `update` retires a repository's root in every update; `TestDocsStateBitbucketSharedJobIsolation` pins the new sentence; ground-rules UO6's "Blocked" note names this plan's AS4, plus one release, as its gate.
- Files: `docs/checkout.md`, `docs/project-layer.md`, `docs/git-providers.md`, `internal/cli/docs_project_wide_git_test.go`, `docs/ground-rules/implementation-plan.md`.
- Interfaces: none.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: rewrite the pinned sentence in `TestDocsStateBitbucketSharedJobIsolation` first; it fails until `docs/git-providers.md` carries it.
- Depends on: AS3 (behaviour: the documents describe it).
- Commit: `always-shared AS5: the documents say every repository is shared`
- Reviewer tier: standard.

### AS5b: the security text (F9)
- Acceptance: `SECURITY.md` and `website/content/security.md` no longer say a `baked` workflow keeps its own job; the two say the same thing.
- Files: `SECURITY.md`, `website/content/security.md`.
- Interfaces: none.
- Tests: the Docs filter and the website checks.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: none; both must stay green.
- Depends on: AS3 (behaviour).
- Commit: `always-shared AS5b: the security text says every repository is shared`
- Reviewer tier: opus, independent review (`SECURITY.md`).

### AS6: every workflow is mapped (D3680, F3)
- Acceptance: IM7's migration maps every workflow of every enrolled repository, not only `jobModelWorkflow`'s: a workflow with `dockerfile:`, `image:` or `checkout: shared` as today; any other to the entry `catalog.JobImage` resolves (its `image_name`, its `needs:` match, the repository map); a workflow it answers `SourceRepo` or `SourceBase` for maps to the project's default image (`projectJobImage`: the catalog default, or the base image with none), keeping `defaultSetAside`'s warning (R7); a workflow that newly maps gets no cleanup diff; a second `update` changes nothing; J2b's entry set (mapping plus default) then deploys a job for every entry in use, and J4's gate judges the larger map whole.
- Files: `internal/cli/update_job_model_migrate.go`, `internal/cli/update_job_model_migrate_test.go`.
- Interfaces: produces rows of `lc.WorkflowImages`, the shape IM7 writes.
- Tests: `TestUpdateMapsEveryWorkflow`, `TestUnpinnedWorkflowMapsToTheResolversEntry`, `TestCloneWorkflowMapsToTheDefaultEntry`, `TestRepoSourceWorkflowMapsToTheDefaultImage`, `TestUpdateMapsWorkflowImages`.
- Command: `go test ./internal/cli/ -run 'TestUpdateMapsEveryWorkflow|TestUnpinnedWorkflowMapsToTheResolversEntry|TestCloneWorkflowMapsToTheDefaultEntry|TestRepoSourceWorkflowMapsToTheDefaultImage|TestUpdateMapsWorkflowImages' -count=1`
- Red step: `TestUpdateMapsEveryWorkflow` fails: a plain baked workflow has no mapping.
- Depends on: **external**: job-model J4 (#4684) merged, whose gate reads the map this widens.
- Commit: `always-shared AS6: update maps every workflow to its catalog entry`
- Reviewer tier: standard.

### AS7: the ignored keys warn on every shared launch (R3, F13, F18)
- Acceptance: `catalog.ignoredRepoKeys`' warning is given for every workflow that carries `image:`, `dockerfile:` or `rebuild:` and resolves to a shared job, whatever the resolver's source, and names `fugaro image add`, under 140 characters; `update` prints it through `printWorkflowWarnings` and `fugaro validate` prints it too; nothing is refused; no second warning helper is added.
- Files: `internal/catalog/select.go`, `internal/catalog/select_test.go`, `internal/config/validate.go`, `internal/cli/validate_test.go`.
- Interfaces: none new; job-model IM1 rewords this warning instead of adding one.
- Tests: `TestIgnoredKeysWarnOnEverySharedLaunch`, `TestIgnoredKeysAreNeverRefused`, `TestValidatePrintsIgnoredKeys`.
- Command: `go test ./internal/catalog/ -run 'TestIgnoredKeys' -count=1 && go test ./internal/cli/ -run TestValidatePrintsIgnoredKeys -count=1`
- Red step: `TestIgnoredKeysWarnOnEverySharedLaunch` fails for a workflow the resolver answers `SourceRepo` for.
- Depends on: AS1 (behaviour: the keys are ignored only once a baked workflow lands on a shared job). **External:** job-model IM1 writes `internal/config/validate.go`; whichever lands second rebases.
- Commit: `always-shared AS7: the ignored keys warn on every shared launch`
- Reviewer tier: standard.

### AS8: no launch targets a gone per-repository job (R4, F11)
- Acceptance: where `launchProjectJobFor` answers the per-repository job, the launch reads that job through `jobImageReader` before the claim and before any token is minted, and refuses with one line naming `fugaro update` when the job is not deployed; a backend that keeps no deployed job (Batch) is skipped; a per-repository job a retirement held launches as today.
- Files: `internal/cli/run.go`, `internal/cli/project_job_gone_test.go` (new).
- Interfaces: none.
- Tests: `TestLaunchRefusesAGoneRepoJob`, `TestLaunchKeepsAHeldRepoJob`, `TestLaunchSkipsTheReadOnBatch`.
- Command: `go test ./internal/cli/ -run 'TestLaunchRefusesAGoneRepoJob|TestLaunchKeepsAHeldRepoJob|TestLaunchSkipsTheReadOnBatch' -count=1`
- Red step: `TestLaunchRefusesAGoneRepoJob` fails: the launch takes the claim and fails at Cloud Run.
- Depends on: AS9 (one file: `internal/cli/run.go`).
- Commit: `always-shared AS8: a launch never targets a gone per-repository job`
- Reviewer tier: standard.

### AS9: the launch gates read the job the launch targets (F15)
- Acceptance: `deployedCatalogEntry` reads the job `launchProjectJobFor` chose (the shared job's name when it chose one, `gcp.JobName(slug, variant)` otherwise); `checkImageSince` and the gates `launchWorkflowShape` feeds (`proxyGate`, `serviceAuthGate`, `providerServedGate`, `vaultGate`) judge a launch onto a shared job as a shared launch, not by the workflow's checkout; a launch onto a per-repository job is judged as today.
- Files: `internal/cli/run.go`, `internal/cli/recipes_skew.go`, `internal/cli/run_shared_gates_test.go` (new).
- Interfaces: none.
- Tests: `TestLaunchGatesReadTheTargetJob`, `TestBakedLaunchOnASharedJobReadsNoBuildRecord`.
- Command: `go test ./internal/cli/ -run 'TestLaunchGatesReadTheTargetJob|TestBakedLaunchOnASharedJobReadsNoBuildRecord' -count=1`
- Red step: `TestLaunchGatesReadTheTargetJob` fails: `deployedCatalogEntry` reads the per-repository job of a launch placed on a shared one.
- Depends on: none (before AS1 every baked launch targets its per-repository job, so nothing changes until AS1).
- Commit: `always-shared AS9: the launch gates judge the job the launch targets`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | AS9, AS6 (AS6 after job-model J4 merges) |
| 1 | AS1 (after job-model J4 merges), AS8 |
| 2 | AS2, AS7 |
| 3 | AS3 |
| 4 | AS4, AS5, AS5b |

Critical path: AS9, AS1, AS2, AS3, AS4 (five levels). `fugaro plan graph` has no external gate, so it reports AS1 and AS6 ready while both wait on #4684.

### Edges broken and kept

No edge was broken; the contract-first pass (decoupling on, rigor `pro`) found none that carries only an interface:
- AS1 needs AS9, AS2 needs AS1, AS7 needs AS1: behaviour (the gates judge the target job before a baked launch moves; a root goes only once its launches go elsewhere; the keys are ignored only once a baked workflow moves).
- AS3 needs AS2, AS8 needs AS9: one file each.
- AS4 needs AS1, AS2 and AS3: they remove the other readers and comments AS4's grep finds; a contract would be the deletion itself.
- AS5 and AS5b need AS3: the documents describe it.

### Shared files

| File | Writers | Ordered by |
| --- | --- | --- |
| `internal/cli/run.go` | AS9, AS8 | AS8 needs AS9 |
| `internal/cli/project_job.go` | AS1 | — |
| `internal/cli/init.go` | AS2 | — |
| `internal/cli/init_retire.go` | AS2, AS3 | AS3 needs AS2 |
| `internal/infra/spec.go` | AS4 | — |
| `internal/cli/update_job_model_migrate.go` | AS6 | — |
| `internal/catalog/select.go` | AS7 | — |

No level holds two writers of one file. Across plans: `internal/config/validate.go` (AS7) is also written by job-model IM1.

### Estimate

`fugaro plan graph --plan docs/always-shared/implementation-plan.md` read the graph with no refusal. The installed CLI printed no estimate line, so none is quoted; any estimate is informational and reserves no budget.

## After the deploy

- The release carrying AS2 and AS3 says under `### For operators`: run `fugaro update`; it retires every repository's own root with no question (secret containers kept; a job with a run in flight, or a repository with an account no profile serves, is named and retired by a later update), and a teammate's older CLI is refused until `brew upgrade` (R6).
- ground-rules UO6 launches one release after the release carrying AS4 (its own external gate); an installation that skips that release is named in UO6's notes (D3457).

## Considered and declined

- Keeping a gate until the switch (D3681's alternative): a gate under another name.
- Keeping the typed confirmations, or keeping the registry in an agent's update (D3682's alternatives, 2026-12-03).
- Changing `retireByItself` itself (F5): it also gates the unmanaged ordinary retirement, which this spec does not reach.
- Mapping unpinned workflows to the default entry only (D3680's alternative).
- Review round 2's "a required-version gate for older CLIs": the stamp already does it (R6).
- Review round 1's "AS6's publish test may change" (`update_job_model_migrate_test.go`, the publish case): it tests `workflowImagesForPublish`, which AS6 does not touch.
