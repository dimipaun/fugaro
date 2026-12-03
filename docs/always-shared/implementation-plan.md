# Implementation plan: every repository is shared

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: nothing is implemented, and no task is approved**; each task needs the owner's explicit go.

The answers that shaped it (2026-12-02): every workflow maps to the (profile, entry) job `catalog.JobImage` resolves for it, the default entry when it names none (D3680); the mark goes now, without waiting for job-model's switch, and until the switch a baked workflow runs on the per-account shared job with the catalog default image (D3681, which amends the spec's "Order"); the in-checkout update retires a root in every mode but `--plan-only`, as the project-wide walk already does (D3682).

## Conventions

- `CLAUDE.md` and `.claude/rules/terraform.md` apply. No task edits Terraform: the roots and modules stay until ground-rules UO6.
- Targeted tests only (`go test ./internal/cli/ -run '…' -count=1`); `internal/cli` in full takes about 25 minutes.
- Always: the red step first; `go build ./... && gofmt -l . && go vet ./...` before the commit; comments explain why; messages stay under about 140 characters.
- Ask first: any new prompt or confirmation (never: the no-prompt policy); any change to `retireByItself` itself (D3682 changes one call, F5).
- Never: a live cloud action from a run; `.github/workflows/` edits; `--total-timeout`.
- `fugaro update` stays safe with runs in flight: a retirement holds a job with an execution running (`rootRetireHolds`); `TestUpdateLeavesARunInFlightRunning` stays green in every task that touches `internal/cli/init*.go`.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A baked workflow launches on a shared job with no switch and no flag | AS1, `TestLaunchProjectJobServesBakedWorkflows` |
| `update` never applies a per-repository root | AS2, `TestRepoEngineAppliesNoRepoRoot` |
| A failed policy read neither applies nor retires a root (R2) | AS2, `TestRetireHoldsOnAFailedPolicyRead` |
| An agent's update retires the root (D3682) | AS3, `TestAgentUpdateRetiresTheRoot` |
| No `Shared`, `sharedRepo` or `SharedJobBaked` symbol is left | AS4, `go build ./...` and `TestSharedRepoIsTheAdmission` |
| Every workflow has a mapping (D3680) | AS6, `TestUpdateMapsEveryWorkflow` |

## Tasks

### AS1: the launcher drops the checkout gate (F2, D3681)
- Acceptance: `launchProjectJobFor` places a `checkout: baked` workflow on the shared job its profile resolves, exactly as a `clone` one, with `infra.SharedJobBaked` unread; `admitSharedJobBaked` and `TestLaunchProjectJobKeepsBakedWorkflowsOnTheirOwnJob` are deleted.
- Files: `internal/cli/project_job.go`, `internal/cli/project_job_test.go`.
- Interfaces: none produced; it stops reading `infra.SharedJobBaked`.
- Tests: `TestLaunchProjectJobServesBakedWorkflows` (no helper), `TestRunnerCandidatesMatchTheLauncher`.
- Command: `go test ./internal/cli/ -run 'TestLaunchProjectJobServesBakedWorkflows|TestRunnerCandidatesMatchTheLauncher' -count=1`
- Red step: drop `admitSharedJobBaked(t)` from `TestLaunchProjectJobServesBakedWorkflows`; it fails on the per-repository job.
- Depends on: none.
- Commit: `always-shared AS1: a baked workflow launches on the shared job`
- Reviewer tier: standard.

### AS2: update applies no per-repository root (rule 1, rule 4, R1, R2)
- Acceptance: `repoEngine` (`internal/cli/init.go`) takes its enrol-and-retire branch for every repository without reading `spec.Shared`; `retireEnrolledRoots` (`internal/cli/init_retire.go`) drops its `!spec.Shared` skip; `retireSharedRoot` keeps the admission check as `infra.SharedRepo` over the policy it was handed, and on a nil policy from a failed read retires nothing and prints one line naming the read (R2); the three tests stop setting `infra.SharedJobBaked`.
- Files: `internal/cli/init.go`, `internal/cli/init_retire.go`, `internal/cli/init_repo_stage_test.go`, `internal/cli/init_retire_shared_test.go`, `internal/cli/update_retire_root_test.go`.
- Interfaces: none produced; it stops reading `RepoSpec.Shared`.
- Tests: `TestRepoEngineAppliesNoRepoRoot` (new, in `init_repo_stage_test.go`), `TestRetireHoldsOnAFailedPolicyRead` (new, in `init_retire_shared_test.go`), the existing tests of the three files with the flag lines removed, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestRepoEngineAppliesNoRepoRoot|TestRetireHoldsOnAFailedPolicyRead|RetireShared|RetireRoot|RepoStage|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestRepoEngineAppliesNoRepoRoot`, a baked repository with the flag left false, fails: the root is planned.
- Depends on: none.
- Commit: `always-shared AS2: update applies no per-repository root`
- Reviewer tier: opus, independent review (it decides what `update` destroys).

### AS3: the in-checkout update retires in every mode (D3682, F5)
- Acceptance: `repoEngine`'s call to `retireSharedRoot` acts whenever the run is not `--plan-only` — under `--json`, `--non-interactive`, a pipe and an agent's session too — printing the banner and waiting for nothing; `retireByItself` and its other callers are unchanged; the in-flight line for the retirement is printed whenever a root is still deployed.
- Files: `internal/cli/init.go`, `internal/cli/update_in_flight.go`, `internal/cli/init_retire_agent_test.go` (new).
- Interfaces: none.
- Tests: `TestAgentUpdateRetiresTheRoot`, `TestPlanOnlyRetiresNothing`, `TestUpdateInFlightLineNamesEveryStepThatCanReachARun`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestAgentUpdateRetiresTheRoot|TestPlanOnlyRetiresNothing|TestUpdateInFlightLineNamesEveryStepThatCanReachARun|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestAgentUpdateRetiresTheRoot` with `CLAUDECODE` set fails: nothing is retired.
- Depends on: AS2 (one file: `internal/cli/init.go`).
- Commit: `always-shared AS3: every update retires a migrated root`
- Reviewer tier: opus, independent review (a delete path).

### AS4: the mark goes (rule 1, F1, F10)
- Acceptance: `RepoSpec.Shared`, `repoCtx.sharedRepo`, `infra.SharedJobBaked` and `bakedOnSharedJob` are deleted; `TestABakedRepoIsNotMarkedSharedUntilTheSharedJobCarriesItsTools`, `TestSpecMarksASharedRepo` and `TestTheSharedMarkChangesNoTerraformInput` are deleted; `infra.SharedRepo` stays with its admission test; `git grep -n 'SharedJobBaked\|sharedRepo()\|\.Shared {'` finds nothing under `internal/infra` or `internal/cli`.
- Files: `internal/infra/spec.go`, `internal/infra/spec_test.go`.
- Interfaces: removes `RepoSpec.Shared` and `infra.SharedJobBaked`.
- Tests: `TestSharedRepoIsTheAdmission` (the kept half of the deleted tests: admitted, not admitted, nil policy), `go build ./...`.
- Command: `go build ./... && go test ./internal/infra/ -run TestSharedRepoIsTheAdmission -count=1`
- Red step: `TestSharedRepoIsTheAdmission` is written first against `SharedRepo` and passes; the red step is `go build ./...` failing while a reader of the deleted symbols remains.
- Depends on: AS1 and AS2 (the last readers of the symbols leave first; one build).
- Commit: `always-shared AS4: RepoSpec.Shared and SharedJobBaked go`
- Reviewer tier: standard.

### AS5: the documents say it (F9, F10)
- Acceptance: `docs/checkout.md` and `docs/project-layer.md` no longer say a baked workflow keeps its per-repository job; they say every repository runs on its profile's shared job and `update` retires a repository's root in every mode; ground-rules UO6's "Blocked" note names this plan's AS4 and one release after it as its gate.
- Files: `docs/checkout.md`, `docs/project-layer.md`, `docs/ground-rules/implementation-plan.md`.
- Interfaces: none.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (no docs test pins the old wording, F9); the Docs filter must stay green.
- Depends on: AS1, AS3 (behaviour: the documents describe it).
- Commit: `always-shared AS5: the documents say every repository is shared`
- Reviewer tier: standard.

### AS6: every workflow is mapped (D3680, F3)
- Acceptance: IM7's migration maps every workflow of every enrolled repository, not only `jobModelWorkflow`'s: a workflow with `dockerfile:`, `image:` or `checkout: shared` as today; any other to the entry `catalog.JobImage` resolves (its `image_name`, its `needs:` match, the repository map), and to the catalog's default entry when it resolves none or is `checkout: clone`; a workflow that newly maps gets no cleanup diff; a second `update` changes nothing; J2b's entry set (mapping plus default) then deploys a job for every entry in use. J4's gate judges the larger map whole, as it does today.
- Files: `internal/cli/update_job_model_migrate.go`, `internal/cli/update_job_model_migrate_test.go`.
- Interfaces: produces mapping rows in `lc.WorkflowImages`, the shape IM7 already writes.
- Tests: `TestUpdateMapsEveryWorkflow`, `TestUnpinnedWorkflowMapsToTheResolversEntry`, `TestCloneWorkflowMapsToTheDefaultEntry`, `TestUpdateMapsWorkflowImages` (unchanged).
- Command: `go test ./internal/cli/ -run 'TestUpdateMapsEveryWorkflow|TestUnpinnedWorkflowMapsToTheResolversEntry|TestCloneWorkflowMapsToTheDefaultEntry|TestUpdateMapsWorkflowImages' -count=1`
- Red step: `TestUpdateMapsEveryWorkflow` fails: a plain baked workflow has no mapping.
- Depends on: none in this plan. Launch after job-model J4 (#4684) merges, which reads the map this widens.
- Commit: `always-shared AS6: update maps every workflow to its catalog entry`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | AS1, AS2, AS6 |
| 1 | AS3, AS4 |
| 2 | AS5 |

Critical path: AS2 → AS3 → AS5 (three levels). AS4 runs beside AS3.

### Edges broken and kept

No edge was broken; the contract-first pass (decoupling on, rigor `pro`) found none that carries only an interface:
- AS3 needs AS2: one file, `internal/cli/init.go`.
- AS4 needs AS1 and AS2: they delete the last readers of the symbols AS4 deletes; a contract would be the deletion itself.
- AS5 needs AS1 and AS3: the documents describe their behaviour.

### Shared files

| File | Writers | Ordered by |
| --- | --- | --- |
| `internal/cli/init.go` | AS2, AS3 | AS3 needs AS2 |
| `internal/cli/project_job.go` | AS1 | — |
| `internal/infra/spec.go` | AS4 | — |
| `internal/cli/update_job_model_migrate.go` | AS6 | — |

No level holds two writers of one file.

### Estimate

`fugaro plan graph --plan docs/always-shared/implementation-plan.md` read the graph with no refusal: 3 levels, critical path AS2, AS3, AS5, bottleneck AS2. The installed CLI printed no estimate line, so none is quoted; any estimate is informational and reserves no budget.

## After the deploy

- The release carrying AS2 and AS3 says under `### For operators`: run `fugaro update`, which retires every repository's own root (secret containers kept, a job with a run in flight retired by a later update).
- ground-rules UO6 launches one release after the release carrying AS4 (its own external gate); an installation that skips that release is named in UO6's notes (D3457).

## Considered and declined

- Keeping a gate until the switch (D3681's alternative): a gate under another name.
- Changing `retireByItself` itself (F5): it also gates the unmanaged ordinary retirement, which this spec does not reach.
- Mapping unpinned workflows to the default entry only (D3680's alternative): it drops the catalog's per-workflow choice.
