# Implementation plan: follow-ups after 0.44.0

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. #5985 items 1 and 4 have no task here; they are grade-engines L1, X1b, R1 and U1 (D4666). Answers that shaped the plan:
- D4660, D4661: `project use` saves a default project; an agent session never reads it and cannot set it (P1 to P4).
- D4662, D4663 (both amended after review): `localcfg` fills an entry's missing `provider` from the layer's `defaults.git.provider`, and its missing `base_branch` from the config's own `base_branch`, when it loads. `Marshal` leaves out a value equal to the fill (E1, E1b, E2). D4668: a machine with no layer at all gets today's refusal.
- D4664, D4667: the service and the launcher share one per-workflow rule; the refusal is short and has a fix line (W1 to W4).
- D4665: the ADC quota project pays for the first enables, after a preflight (C1, C2).
- D4669: the Claude gate and the `--attach` line read every model a run calls, not only the pins and levels (J4).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `.claude/rules/credentials-service.md` covers W2. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels`. Every new file this plan names is already matched by `docs/test-labels/map.json` (`repo`, `project`, `doctor`, `init`), so no task edits the map.
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name. A message shortened out of `internal/cli/testdata/laconic_allowlist.txt` leaves it in the same commit and lowers `laconicAllowlistMax`.
- A change to `website/content/cli-reference.md` is regenerated with `go run ./ee/clidoc`, never edited by hand.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc or help text changes. **Ask first:** a change to a wire field's meaning, a new dependency. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a credential value in a log, message or test, or a confirmation prompt.
- The decoupling pass is on (`planning.decoupling: true`); rigor resolves to `pro`.

## Global constraints and review focus

- A `workflow_images` key that `update` drops always resolves, at the launch and at the service, to the entry it named (K1's `TestUpdateDropsAKeyNamingTheMarkedDefault`, W2's `TestTicketFallsThroughADroppedWorkflowKey`).
- A `dockerfile:` or `image:` workflow's key, a pinned workflow's key and a key under an unread repository are never dropped (K1).
- `doctor` never reports a false OK because a key is gone (K1's `TestDoctorBrokeringChecksTheMarkedDefaultsJob`).
- The service admits exactly the job `JobEntryFor` names for the ask's repository and workflow, and nothing wider (W2). The launcher never launches a job the service would refuse (W3).
- No reader ever sees an entry without `provider` that it saw with one before, whether it reads the local file, an agent's published view or the shared config: each fills (E1's `TestLoadFillsAndMarshalLeavesOut`, `TestWithPublishedFills`; E1b's `TestAgentViewFillsProvider`, `TestSharedConfigFillsProvider`). The one exception is D4668's machine with no layer at all, which gets today's refusal (E1's `TestLoadWithNoLayerFileOrCacheLeavesItEmpty`). Changing `defaults.git.provider` later moves every entry that has no `provider` of its own; that is the point of leaving it out.
- An agent session never reads or writes the saved default (P1's `TestSelectIgnoresTheDefaultInAnAgentSession`, P2's `TestProjectUseRefusedInAnAgentSession`). The owner's own IDE terminal is not an agent session, and an IDE tool call with no terminal is (P1's `TestSelectReadsTheDefaultInAnIDETerminal`, `TestSelectIDEMarkerWithNoTerminalIsAnAgent`); a caller that does not say whether it has a terminal counts as none. The default never beats `byOrigin` (P1's `TestSelectByOriginBeatsTheDefault`).
- `setup --create-project` sends no `services enable` billed to the new project before Service Usage is on there (C2's `TestCreateProjectFirstEnablesBillTheQuotaProject`).

## Slices and tasks

### Slice K: `wi-keys` (#5901)

#### K1: `update` drops redundant and stale `workflow_images` keys
- Acceptance: in `jobModelPlans`'s `!jobModelWorkflow(w)` branch, a key whose workflow pins no entry and resolves to an entry equal to both the plan's default entry and the published node's `DefaultEntry()` is dropped, as a `base` key is today (F3). A key under a repository `update` read, whose workflow is not in that view's `Cfg.Workflows`, is dropped. A key under an unread repository, a pinned key and an own-image workflow's key are kept. The "until T5" comments go. `doctor_brokering.go` checks the jobs of `Policy.ProfileJobEntries`, not only those `lc.WorkflowImages` names. The redundancy test is one exported-in-package predicate, `workflowKeyRedundant`, which K2 reuses.
- Files: `internal/cli/update_job_model_migrate.go`, `internal/cli/update_job_model_migrate_test.go`, `internal/cli/update_base_mapping_test.go`, `internal/cli/doctor_brokering.go`, `internal/cli/doctor_brokering_test.go`.
- Interfaces: produces `workflowKeyRedundant(w config.Workflow, entry, planDefault, nodeDefault string) bool`.
- Tests: `TestUpdateDropsAKeyNamingTheMarkedDefault`, `TestUpdateDropsTheKeyOfARemovedWorkflow`, `TestUpdateKeepsAnOwnImageWorkflowsDefaultKey`, `TestUpdateKeepsAKeyWhenTheTwoDefaultsDiffer`, `TestDoctorBrokeringChecksTheMarkedDefaultsJob` (all new); `TestUpdateKeepsMarkedDefaultMapping`, `TestUpdateKeepsTheResolvedEntrysJobDeclared` and `TestCloneWorkflowMapsToTheDefaultEntry` change to the new rule; `TestUpdateKeepsAPublishedWorkflowImageForAnUnreadRepository` and `TestUpdateKeepsBaseKeyBesideOtherDefault` stay as they are.
- Command: `go test ./internal/cli/ -run 'TestUpdateDrops|TestUpdateKeeps|TestCloneWorkflow|TestDoctorBrokering' -count=1`
- Red step: `TestUpdateDropsAKeyNamingTheMarkedDefault` fails today, because the key is kept.
- Note: the doctor check reads the project's whole set, so it may check a job a repository does not use; it never misses one.
- Depends on: none.
- Commit: `update: drop workflow_images keys the launch resolves anyway, and keys of removed workflows (#5901)`
- Reviewer tier: standard.

#### K2: `repos add` writes no redundant key
- Acceptance: `reposEnrolmentImage` skips a key `workflowKeyRedundant` calls redundant, and still records the entry in `plan.imageEntries`. A project with one marked-default image gets no `workflow_images` from `repos add`. The help text, the CLI reference and the plugin's repos reference say a key is written only where a workflow's image differs from the default.
- Files: `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_converge_test.go`, `internal/cli/project_enroll_apply_parity_test.go`, `internal/cli/project_enroll.go`, `website/content/cli-reference.md` (regenerated), `plugin/skills/working/reference/repos.md`.
- Tests: `TestReposAddWritesNoKeyForTheMarkedDefault` (new); `TestReposAddWritesWorkflowImagesNotRepoImages` and `TestReposAddDoorMapsWorkflowImagesLikeUpdate` change; the plugin and Docs tests.
- Command: `go test ./internal/cli/ -run 'TestReposAdd|Docs|TestCliReference' -count=1 && go test ./plugin/ -count=1`
- Red step: `TestReposAddWritesNoKeyForTheMarkedDefault` fails today.
- Depends on: K1 (it reuses `workflowKeyRedundant`, and the parity test compares with `update`'s new rule).
- Commit: `repos add: write a workflow_images key only where it differs from the default (#5901)`
- Reviewer tier: opus with an independent review (it touches a plugin skill reference).

### Slice C: `create-project` (#5915)

#### C1: infra: a quota-project preflight, Service Usage first, and the propagation retry
- Acceptance: `infra.QuotaProjectAPIsOff(ctx, pc, quota string) ([]string, error)` (new) returns, of the APIs F10 names (Cloud Resource Manager, Firebase, Cloud Billing, Service Usage), those that are off on `quota`. `serviceusage.googleapis.com` is enabled before `ProjectBillingAPIs`. A `SERVICE_DISABLED` for Service Usage on the quota project itself counts as "off"; a `PERMISSION_DENIED` is returned as an error of its own kind, not as "off". `infra.PropagationRetries` (new) holds the schedule `resourceManagerRetries` uses today (5s, 10s, 15s, then 30s five times). `infra.RetryUserProjectDenied(ctx, call)` (new) retries a call on that schedule while it answers `USER_PROJECT_DENIED`, and gives up with the error it last saw. `EnableService` is unchanged. The package comment's quota paragraph says who pays for the first enables.
- Files: `internal/infra/projectcreate.go`, `internal/infra/apis.go`, `internal/infra/projectcreate_test.go`, `internal/infra/apis_test.go`.
- Interfaces: produces `QuotaProjectAPIsOff`, `PropagationRetries`, `RetryUserProjectDenied` and `EnableForProject`'s new order.
- Tests: `TestQuotaProjectAPIsOffNamesEachOne`, `TestQuotaProjectServiceUsageOffCountsAsOff`, `TestQuotaProjectPermissionDeniedIsNotOff`, `TestRetryUserProjectDeniedGivesUp`, `TestEnableForProjectStartsWithServiceUsage` (all new); `TestCreateSequence`, `TestAPIDisabledNamesQuotaProject`.
- Command: `go test ./internal/infra/ -run 'TestQuotaProject|TestRetryUserProjectDenied|TestEnableForProject|TestCreateSequence|TestAPIDisabled' -count=1`
- Red step: the new tests do not compile until the functions exist.
- Depends on: none.
- Commit: `infra: a quota-project preflight, Service Usage first, a propagation retry (#5915)`
- Reviewer tier: standard.

#### C2: setup: run the preflight before anything is created; the quota project pays for the first enables
- Acceptance: `projectStage.Apply` runs the preflight before `ReadProject` on a create. Any API off prints one line naming `gcloud services enable <apis> --project <quota>` and stops, with nothing created. A preflight read that is refused (`PERMISSION_DENIED`) or fails warns in one line and carries on, as today. With no ADC quota project at all, it names `gcloud auth application-default set-quota-project`. The quota project is read with `adcInfo` (`GOOGLE_CLOUD_QUOTA_PROJECT`, then the ADC file's `quota_project_id`); tests point `GOOGLE_APPLICATION_CREDENTIALS` at a file in `t.TempDir()`. `resourceManagerRetries` is replaced by `infra.PropagationRetries`. `billToProject` enables Service Usage and `ProjectBillingAPIs` through the clients with no quota override (the ADC quota project pays), then switches `s.pc` to the new project. Every call billed to the created project (the Firebase add and verify, the billing link) runs through `RetryUserProjectDenied`. The test asserts through the `newClients` seam that the enables use the client built with no quota override, since `gcpfake` sends no quota header. Check 27's prerequisite names all four APIs, and Check 1470 is added.
- Files: `internal/cli/init_project.go`, `internal/cli/init_project_test.go`, `internal/cli/init.go`, `internal/cli/init_apis_test.go`, `docs/gcp-live-checklist.md`.
- Tests: `TestCreateProjectPreflightNamesTheQuotaProjectLine`, `TestCreateProjectWithNoQuotaProjectNamesSetQuotaProject`, `TestCreateProjectFirstEnablesBillTheQuotaProject`, `TestCreateProjectPreflightRefusedReadCarriesOn`, `TestCreateProjectRetriesUserProjectDeniedOnFirebase` (all new); `TestCreatedProjectIsEnabledForItsOwnBilling` (the enable paths stay under `/projects/<new>/`); the `resourceManager` tests in `init_apis_test.go`.
- Command: `go test ./internal/cli/ -run 'TestCreateProject|TestCreatedProject|TestResourceManager|Docs' -count=1`
- Red step: `TestCreateProjectFirstEnablesBillTheQuotaProject` fails today: the enables carry the new project as their quota project.
- Depends on: C1 (it calls `QuotaProjectAPIsOff`, `PropagationRetries` and `RetryUserProjectDenied`, and relies on the new enable order).
- Commit: `setup: --create-project reaches billing with no manual enable (#5915)`
- Reviewer tier: standard.
- Owner-run: Check 1470 (below).

### Slice E: `entry-keys` (#5917)

#### E1: `localcfg` fills what the project says, and leaves it out on write
- Acceptance: `Load` and `LoadProject` read `defaults.git.provider` from the layer file beside the config (`LayerFile`), else the layer cache (`LoadLayerCache`). They fill each entry's empty `Provider` with it, and each entry's empty `BaseBranch` with the config's own `BaseBranch` when that is set, and they remember both values. `(*Config).Marshal` leaves out an entry's `provider` equal to the remembered layer default, and its `base_branch` equal to the config's `BaseBranch`. With neither, there is no provider fill and no provider strip: the config loads and writes as today (D4668). `(*Config).FillRepoDefaults(layerProvider string)` (new) is the one fill, and it also turns on the `Marshal` strip: the `Config` keeps the value it filled from, so a copy (`out := *c`, `WithPublished`) fills and strips the same way. `Load` and `LoadProject` call it; `WithPublished` fills the result from the value the receiver kept. A `Parse` or `ParseJoined` site that only reads a file and writes it back stays unfilled on purpose, and is therefore never stripped either. A nil or empty layer value fills and strips nothing. A config never loaded (built in memory) is written in full. An entry whose provider differs from the default keeps it. `Repo.Provider`'s doc states the order.
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/keyhome.go`, `internal/localcfg/repo_defaults.go` (new), `internal/localcfg/repo_defaults_test.go` (new).
- Interfaces: produces `FillRepoDefaults`, the load-time fill and the `Marshal` strip.
- Tests: `TestLoadFillsAndMarshalLeavesOut`, `TestLoadFillsFromTheLayerCache`, `TestLoadWithNoLayerFileOrCacheLeavesItEmpty`, `TestWithPublishedFills`, `TestACopyStripsLikeItsSource`, `TestMarshalKeepsADifferentProvider`, `TestMarshalKeepsABranchWhenTheConfigNamesNone`, `TestLoadMarshalRoundTripIsStable`, `TestMarshalOfAnUnloadedConfigIsFull` (all new).
- Command: `go test ./internal/localcfg/ -run 'TestLoad|TestMarshal|TestWithPublished' -count=1`
- Red step: `TestLoadFillsAndMarshalLeavesOut` fails today: the provider stays empty after load.
- Depends on: none.
- Commit: `localcfg: an entry states only the provider and base branch that differ from the project's (#5917)`
- Reviewer tier: standard.

#### E1b: the published copy's readers fill too
- Acceptance: `parseProjectDoc` (`sharedcfg.go`, the shared-config read) and the agent view (`pullAgentView`, `agentPolicyView` in `update_pin.go`) call `FillRepoDefaults` with the layer provider (the local layer file, else the cache), and so does `reloadWritten` (`agentview.go`), which hands the config to the next repository in the same `update`. The three places that compare one config's `Marshal` output with another's (`withMemoryChanges` in `projectcfg_publish.go`; `unpublishedProjectKeys` and `agentMinimalWrite` in `update_pin.go`) compare two filled configs, so an unchanged config shows no difference. The task also checks whether a cloud job reads `Repo.Provider` from the shared config, which has no layer file or cache in a container; if one does, it fills from the published layer it already reads online, and otherwise the pull request says none does. A `--repo` command in an agent session, and a shared-config selection, resolve an entry whose published copy has no `provider`. With no layer at all, the existing refusal names `repos.<name>.provider`.
- Files: `internal/cli/sharedcfg.go`, `internal/cli/update_pin.go`, `internal/cli/agentview.go`, `internal/cli/repos_entry_published_test.go` (new).
- Tests: `TestAgentViewFillsProvider`, `TestSharedConfigFillsProvider`, `TestPublishedEntryWithNoLayerRefusesAsToday`, `TestUnchangedConfigShowsNoUnpublishedRepos`, `TestAgentMinimalWriteLeavesReposAlone`, `TestPublishMemoryCompareIgnoresTheFill`, `TestReloadWrittenFills` (all new).
- Command: `go test ./internal/cli/ -run 'TestAgentViewFills|TestSharedConfigFills|TestPublishedEntryWithNoLayer|TestUnchangedConfigShows|TestAgentMinimalWrite|TestPublishMemoryCompare|TestReloadWrittenFills' -count=1`
- Red step: `TestAgentViewFillsProvider` fails before this task: the view's entry has no provider.
- Depends on: E1 (it calls `FillRepoDefaults`, which is E1's core; a stub would be the same size).
- Commit: `cli: an agent's view and the shared config fill an entry's provider from the layer (#5917)`
- Reviewer tier: standard.

#### E2: the writers and their tests follow
- Acceptance: `repos add` (single and bulk) and `update` leave out the keys E1 strips, through `Marshal`, and re-adding a repository is a no-op. An installation whose entries all state both keys converges on its next `update`: the redundant keys go and nothing else changes. The "never guessed" comment in `config_publish.go` goes, and the `repos add` row in `docs/project-layer.md` says what an entry states. A writer found to bypass `Marshal` is reported in the pull request, not fixed here.
- Files: `internal/cli/project_enroll_converge_test.go`, `internal/cli/repos_entry_defaults_test.go` (new), `internal/cli/config_publish.go`, `docs/project-layer.md`.
- Tests: `TestReposAddLeavesOutTheLayerProvider`, `TestReposAddLeavesOutTheProjectBaseBranch`, `TestReposAddAgainIsANoOp`, `TestUpdateConvergesAnEntryStatingBothKeys` (all new); the `enrolledRigLocal` fixtures change.
- Command: `go test ./internal/cli/ -run 'TestReposAdd|TestProjectEnroll|TestUpdateConvergesAnEntry|Docs' -count=1`
- Red step: `TestReposAddLeavesOutTheLayerProvider` fails before E1.
- Depends on: E1 (behaviour: the writers rely on its strip); E1b (behaviour: a published copy without `provider` must be readable before a writer produces one); K2 (one file, `project_enroll_converge_test.go`).
- Commit: `repos add, update: write only what differs from the project's (#5917)`
- Reviewer tier: standard.

### Slice P: `project-default` (#5919)

#### P1: the saved default in the selection order
- Acceptance: `localcfg.DefaultProjectPath` (new) is `state/default-project.json` under the config directory. `ReadDefaultProject` and `WriteDefaultProject` (new) read and write `{"project": "<name>"}`, and the write refuses a name with no project config. `selector.run` reads it only in the several-configs branch, after `byOrigin` and before the refusal, with `From` set to `"default project"`. A default naming a missing config is skipped and leaves a `Note`. `SelectInput` gains `Terminal bool` (stdin is a terminal), and the selector decides the agent session itself with `agentenv.Session(in.Getenv, in.Terminal) != ""`, as the CLI's other fences do. Its zero value counts as no terminal, so a caller that does not set it fails closed: an IDE marker there reads as an agent. A nil `Getenv` counts as an agent session too. In an agent session the default is never read. An agent session's refusal names `--project <name>` or `FUGARO_PROJECT=<name>`.
- Files: `internal/localcfg/select.go`, `internal/localcfg/default_project.go` (new), `internal/localcfg/select_test.go`, `internal/localcfg/default_project_test.go` (new).
- Interfaces: produces `DefaultProjectPath`, `ReadDefaultProject`, `WriteDefaultProject`, and the `From` value `"default project"`.
- Tests: `TestSelectByOriginBeatsTheDefault`, `TestSelectDefaultProjectAfterFugaroConfig`, `TestSelectDefaultProjectInsteadOfTheRefusal`, `TestSelectIgnoresTheDefaultInAnAgentSession`, `TestSelectReadsTheDefaultInAnIDETerminal`, `TestSelectIDEMarkerWithNoTerminalIsAnAgent`, `TestSelectNilGetenvIsAnAgent`, `TestSelectDanglingDefaultLeavesANote`, `TestWriteDefaultProjectRefusesAnUnknownName` (all new); the existing `TestSelect*` pass unchanged.
- Command: `go test ./internal/localcfg/ -run 'TestSelect|TestWriteDefaultProject|TestReadDefaultProject' -count=1`
- Red step: `TestSelectDefaultProjectInsteadOfTheRefusal` fails today: several configs still refuse.
- Depends on: none.
- Commit: `localcfg: a saved default project, after every other selector, never in an agent session (#5919)`
- Reviewer tier: standard.

#### P2: `fugaro project use`
- Acceptance: `fugaro project use NAME` writes the default and prints one line. `fugaro project use` prints the default and where it comes from, or that none is set. `project use NAME` in an agent session (`agentMarker(getenv, stdinTerminal)`, as the other owner-only doors) is refused in one line and writes nothing; reading still works there. `--json` gives `{project, path}`. The owner's several-configs refusal names `fugaro project use <name>` beside `--project`. The `--project` help lists the default in the chain. The CLI reference is regenerated. The setup skill is unchanged: an agent still passes `--project`.
- Files: `internal/cli/project_use.go` (new), `internal/cli/project_use_test.go` (new), `internal/cli/project_cmd.go`, `internal/localcfg/select.go`, `internal/cli/cloud.go`, `website/content/cli-reference.md` (regenerated).
- Tests: `TestProjectUseWritesTheDefault`, `TestProjectUseWithNoNamePrintsTheSource`, `TestProjectUseRefusedInAnAgentSession`, `TestProjectUseRefusesAnUnknownProject` (all new); `TestCliReferenceNamesEveryCommandAndFlag`, `TestCliReferenceInventsNothing`, the plugin tests.
- Command: `go test ./internal/cli/ -run 'TestProjectUse|TestCliReference|Docs' -count=1 && go test ./internal/localcfg/ -run TestSelect -count=1 && go test ./plugin/ -count=1`
- Red step: `TestProjectUseWritesTheDefault` fails: there is no such command.
- Depends on: P1 (it writes what P1 reads, and edits P1's refusal); K2 (one file, `cli-reference.md`).
- Commit: `project use: set the default project for commands outside a checkout (#5919)`
- Reviewer tier: standard.

#### P3: `doctor` names the default
- Acceptance: `doctor` prints one line when a default is set, and a warning naming `fugaro project use` when it names a missing project config. Nothing is printed when none is set.
- Files: `internal/cli/doctor.go`, `internal/cli/doctor_project_default_test.go` (new).
- Tests: `TestDoctorNamesTheDefaultProject`, `TestDoctorWarnsOnADanglingDefault` (both new).
- Command: `go test ./internal/cli/ -run 'TestDoctorNamesTheDefault|TestDoctorWarnsOnADangling' -count=1`
- Red step: both fail: doctor prints nothing about it.
- Depends on: P1 (it reads `ReadDefaultProject`; P1 is a small task off the critical path, so a contract gains nothing).
- Commit: `doctor: name the saved default project, and warn when it is dangling (#5919)`
- Reviewer tier: standard.

#### P4: the callers say whether there is a terminal
- Acceptance: the three callers of `localcfg.Select` (`project.go`, `settings_read.go`, `settings_set.go`) set `SelectInput.Terminal` from the stdin-terminal fact they already hold, so the owner's IDE terminal reads the default.
- Files: `internal/cli/project.go`, `internal/cli/settings_read.go`, `internal/cli/settings_set.go`, `internal/cli/project_default_select_test.go` (new).
- Tests: `TestSelectFromAnIDETerminalReadsTheDefault`, `TestSettingsFromAnIDETerminalReadsTheDefault` (both new).
- Command: `go test ./internal/cli/ -run 'TestSelectFromAnIDETerminal|TestSettingsFromAnIDETerminal' -count=1`
- Red step: both fail before this task: the zero value reads an IDE marker as an agent.
- Depends on: P1 (it sets P1's field; a stub would be the field itself).
- Commit: `cli: tell the project selector whether a person is at the terminal (#5919)`
- Reviewer tier: standard.

### Slice W: `credsvc-workflow` (#5958)

#### W1: one rule for a workflow's entry
- Acceptance: `(*projectpolicy.Policy).JobEntryFor(provider, repo, workflow string) string` (new) returns `WorkflowImages[WorkflowImageKey(provider, repo, workflow)]` when the key is present and non-empty, else the `repo_images` (or `image_map`) member, else `DefaultEntry()`. An empty workflow skips the first step.
- Files: `internal/projectpolicy/workflowimages.go`, `internal/projectpolicy/workflowimages_test.go` (new).
- Interfaces: produces `JobEntryFor`.
- Tests: `TestJobEntryForWorkflowKeyWins`, `TestJobEntryForFallsBackToRepoImages`, `TestJobEntryForFallsBackToTheDefault`, `TestJobEntryForEmptyWorkflow` (all new).
- Command: `go test ./internal/projectpolicy/ -run TestJobEntryFor -count=1`
- Red step: the tests do not compile until the method exists.
- Depends on: none.
- Commit: `projectpolicy: JobEntryFor, the entry a repository's workflow runs on (#5958)`
- Reviewer tier: opus with an independent review: the service's admission rests on it.

#### W2: the service admits the workflow's job
- Acceptance: `repoEntriesFor` takes the workflow and returns `JobEntryFor`'s one entry. The ticket path passes `TicketRequest.Workflow`; the run-scoped path in `github.go` passes `RunScope.Workflow`. The stale "left to RS7 and IM7" comment goes. The refusals carry D4667's texts, each for its own cause, and the ticket's is under 140 characters including `requestRefused`. Each refusal writes one audit line and never echoes the job's name. A dropped key falls through to the old rule. The in-flight window F23b names is stated in the pull request.
- Files: `internal/credsvc/identity_scope.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/github.go`, `internal/credsvc/identity_ticket_test.go`, and the call sites `export_test.go`, `deployed_jobs_test.go` and `server_test.go` in `internal/credsvc` (compile fixes only).
- Tests: `TestTicketAdmitsTheWorkflowImagesJob`, `TestTicketRefusesAnotherWorkflowsJob`, `TestTicketFallsThroughADroppedWorkflowKey` (on a repository with a `repo_images` member), `TestTicketRefusesAnUnadmittingProfileWithItsOwnReason`, `TestTicketRefusesAProfileThatDoesNotAdmitTheRepo` (profile `elsewhere`), `TestRunScopeAdmitsTheWorkflowImagesJob`, `TestTicketRefusalIsShortAndNamesUpdate` (all new); `TestTicketRefusesJobNotMapped` and `TestProfileJobsForAreDeployedJobs`.
- Command: `go test ./internal/credsvc/ -run 'TestTicket|TestRunScope|TestProfileJobsFor' -count=1`
- Red step: `TestTicketAdmitsTheWorkflowImagesJob` fails today: the service refuses it.
- Depends on: W1 (it calls `JobEntryFor`, which is about ten lines; a stub would be the same size).
- Commit: `credsvc: admit the job the published policy maps the run's workflow to (#5958)`
- Reviewer tier: opus with an independent review (`fugaro review --pr N`); a security path, landed only on the owner's word.

#### W3: the launcher refuses a job the service cannot back
- Acceptance: after `resolveProfileJob` picks an entry, the launch compares it with the published node's `JobEntryFor` for the same repository and workflow. When they differ (a local `repo_images` or catalog, or a pin `update` has not published), the launch refuses in one line naming `fugaro update`, before any ticket is asked for. A node that cannot be read, or no published policy, refuses nothing here: the launch goes on and the service decides, as today. `TestTicketRefusalPrintsTheServiceReason` uses D4667's ticket text and asserts the service's part of the line; the CLI's own prefix is the laconic census's to bound.
- Files: `internal/cli/project_job.go`, `internal/cli/project_job_backed_test.go` (new), `internal/cli/launch_identity_test.go`.
- Tests: `TestLaunchRefusesAJobThePublishedNodeDoesNotMap`, `TestLaunchAllowsAPublishedWorkflowKey`, `TestLaunchAllowsTheDefaultAfterAKeyIsDropped`, `TestLaunchWithAnUnreadableNodeCarriesOn` (all new); `TestTicketRefusalPrintsTheServiceReason`.
- Command: `go test ./internal/cli/ -run 'TestLaunchRefusesAJob|TestLaunchAllows|TestTicketRefusalPrints' -count=1`
- Red step: `TestLaunchRefusesAJobThePublishedNodeDoesNotMap` fails today: the launch goes ahead and the service refuses it.
- Depends on: W1 (as W2).
- Commit: `launch: refuse a profile job the published policy does not map, naming fugaro update (#5958)`
- Reviewer tier: opus with an independent review: it sits in front of the service's admission.

#### W4: the security documents say "repository and workflow"
- Acceptance: `SECURITY.md`'s "The launcher chooses the job" paragraph, and `website/content/security.md` with it, say the ticket and every credentials call refuse a job that is not the (profile, entry) the policy gives that repository and workflow, and that the workflow is the launcher's word like the job.
- Files: `SECURITY.md`, `website/content/security.md`, `internal/cli/docs_security_test.go`.
- Tests: the Docs tests; `npm run check` in `website/`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: none; a documents task.
- Depends on: W2 (the documents state shipped behaviour).
- Commit: `security: the service maps a repository's workflow to its job (#5958)`
- Reviewer tier: opus with an independent review (`SECURITY.md`); landed only on the owner's word.

### Slice J: `judge-nits` (#5985)

#### J1: the stale `mergeJudgeSince` comments
- Acceptance: no comment says `mergeJudgeSince`. The comment blocks in `recipes_skew_test.go` that describe the removed `TestMergeJudgeSince…` and `TestMergeJudgeCraftSince…` tests go.
- Files: `internal/config/config.go`, `internal/config/layer.go`, `internal/config/resolve.go`, `internal/cli/recipes_skew_test.go`.
- Tests: none new; the build and vet.
- Command: `go build ./... && go vet ./internal/config/ ./internal/cli/ && ! git grep -n mergeJudgeSince -- internal`
- Red step: the `git grep` finds matches today.
- Depends on: none.
- Commit: `config: drop comments that name mergeJudgeSince (#5985)`
- Reviewer tier: standard.

#### J2: pin and stale-catalog warnings cover the diagnose and judge models
- Acceptance: `config.PinWarnings` warns for an unpinned diagnose model, and the runner warns for an unpinned judge model. The bootstrap `catalogStale` check gets every model `modelAgents` gathers (levels, diagnose, judge), not only `PinnedModels()`.
- Files: `internal/config/pins.go`, `internal/config/pins_test.go`, `internal/runner/gateway.go`, `internal/runner/judgemodel_test.go`.
- Tests: `TestPinWarningsCoverTheDiagnoseModel`, `TestBootstrapStaleCatalogCoversTheJudgeModel` (both new); `TestPinWarningsCoverALevelModel`.
- Command: `go test ./internal/config/ -run TestPinWarnings -count=1 && go test ./internal/runner/ -run 'TestBootstrapStaleCatalog|TestJudge' -count=1`
- Red step: `TestPinWarningsCoverTheDiagnoseModel` fails today.
- Depends on: none.
- Commit: `runner: pin and stale-catalog warnings cover the diagnose and judge models (#5985)`
- Reviewer tier: standard.

#### J3: the budget row names the judge model on a judge run
- Acceptance: `(*run).registryEntry` sets `Coder` to `r.judgeModel` when `recipe.UsesMergeJudge(r.rcp)` and the judge model is set, and to the coder model otherwise.
- Files: `internal/runner/budget_session.go`, `internal/runner/budget_entry_internal_test.go`.
- Tests: `TestRegistryEntryNamesTheJudgeModel` (new).
- Command: `go test ./internal/runner/ -run TestRegistryEntry -count=1`
- Red step: it fails today: the row names the coder.
- Depends on: none.
- Commit: `runner: the live budget row names the judge model on a judge run (#5985)`
- Reviewer tier: standard.

#### J4: the Claude gate and the `--attach` line read every model a run calls
- Acceptance: `claudeGatePins` names a Claude model claimed by a provider that admits the repository when it is the merge judge's, a craft's role or level model, an engine's level model or the diagnose model, not only a pin or a level's own model. Each is read as the launch resolves it (`launchCraftWrites`, `runner.CraftJudgeModel`), reused, not restated. `attachProviders` reads the same set, minus diagnose, so a provider that claims only the judge or a level is named. A model already counted earns no second line; nothing that today reads nothing starts refusing.
- Files: `internal/cli/claude_gate.go`, `internal/cli/claude_gate_test.go`, `internal/cli/run_attach.go`, `internal/cli/run_attach_test.go`, `internal/cli/recipes_skew.go` (only to share the resolution).
- Tests: `TestClaudeGateNamesTheJudgeModel`, `TestClaudeGateNamesACraftModel`, `TestClaudeGateNamesAnEngineLevelModel`, `TestClaudeGateNamesTheDiagnoseModel`, `TestAttachProvidersNamesTheJudgeAndLevelProviders` (all new); the existing `claude_gate_test.go` and `run_attach_test.go` tests.
- Command: `go test ./internal/cli/ -run 'TestClaudeGate|TestAttachProvider|TestLaunchCraft' -count=1`
- Red step: `TestClaudeGateNamesTheJudgeModel` fails today: the judge's model is not read.
- Depends on: none.
- Commit: `cli: the Claude gate and the attach line read every model a run calls (#5985)`
- Reviewer tier: standard.

## Parallel execution

Edges kept (each has its reason in the graph):
- K2 needs K1: it reuses `workflowKeyRedundant`, and the parity test reads `update`'s new rule.
- C2 needs C1; E1b needs E1; P3 and P4 need P1; W2 and W3 need W1: each needs a small function or field the other builds. That is the whole of the provider task, so a contract and its stub would be the same size and shorten nothing.
- E2 needs E1 and E1b, and W4 needs W2: behaviour. The writers rely on E1's strip, a published copy without `provider` must be readable before a writer produces one, and the documents state shipped behaviour.
- P2 needs P1: it writes the file P1 reads, and edits P1's refusal.
- File edges: E2 needs K2 (`project_enroll_converge_test.go`); P2 needs K2 (`cli-reference.md`).

Levels: **1** K1, C1, E1, P1, W1, J1, J2, J3, J4. **2** K2, C2, E1b, P3, P4, W2, W3. **3** E2, P2, W4. That is 19 tasks in three levels. The critical path is three tasks long: K1, K2, then E2 or P2; E1, E1b, E2; and W1, W2, W4.

Edges broken: none. The decoupling pass ran on every edge. Each interface-only edge's provider is one small function with its own tests, so a contract task would cost as much as the task it splits; each other edge is behaviour or a shared file. `fugaro plan graph` reads three levels and a critical path of three tasks. Contract changes anticipated: none.

If all 19 are launched, that is 19 runs. Five are opus-reviewed: W1, W2, W3 and W4 on the credentials path, and K2 for its plugin skill reference.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/update_job_model_migrate.go`, `update_job_model_migrate_test.go`, `update_base_mapping_test.go`, `doctor_brokering.go`, `doctor_brokering_test.go` | K1 |
| `internal/cli/project_enroll_converge.go`, `project_enroll_apply_parity_test.go`, `project_enroll.go`, `plugin/skills/working/reference/repos.md` | K2 |
| `internal/cli/project_enroll_converge_test.go` | K2, then E2 |
| `website/content/cli-reference.md` | K2, then P2 |
| `internal/infra/projectcreate.go`, `apis.go`, `projectcreate_test.go`, `apis_test.go` | C1 |
| `internal/cli/init_project.go`, `init_project_test.go`, `init.go`, `init_apis_test.go`, `docs/gcp-live-checklist.md` | C2 |
| `internal/localcfg/localcfg.go`, `keyhome.go`, `repo_defaults.go`, `repo_defaults_test.go` | E1 |
| `internal/cli/sharedcfg.go`, `update_pin.go`, `agentview.go`, `repos_entry_published_test.go` | E1b |
| `internal/cli/repos_entry_defaults_test.go`, `config_publish.go`, `docs/project-layer.md` | E2 |
| `internal/localcfg/select.go` | P1, then P2 |
| `internal/localcfg/default_project.go`, `select_test.go`, `default_project_test.go` | P1 |
| `internal/cli/project_use.go`, `project_use_test.go`, `project_cmd.go`, `cloud.go` | P2 |
| `internal/cli/doctor.go`, `doctor_project_default_test.go` | P3 |
| `internal/cli/project.go`, `settings_read.go`, `settings_set.go`, `project_default_select_test.go` | P4 |
| `internal/projectpolicy/workflowimages.go`, `workflowimages_test.go` | W1 |
| `internal/credsvc/identity_scope.go`, `identity_ticket.go`, `github.go`, `identity_ticket_test.go`, `export_test.go`, `deployed_jobs_test.go`, `server_test.go` | W2 |
| `internal/cli/project_job.go`, `project_job_backed_test.go`, `launch_identity_test.go` | W3 |
| `SECURITY.md`, `website/content/security.md`, `internal/cli/docs_security_test.go` | W4 |
| `internal/config/config.go`, `layer.go`, `resolve.go`, `internal/cli/recipes_skew_test.go` | J1 |
| `internal/config/pins.go`, `pins_test.go`, `internal/runner/gateway.go`, `judgemodel_test.go` | J2 |
| `internal/runner/budget_session.go`, `budget_entry_internal_test.go` | J3 |
| `internal/cli/claude_gate.go`, `claude_gate_test.go`, `run_attach.go`, `run_attach_test.go`, `recipes_skew.go` | J4 |

## Checks

Check 1470 is the owner's live check of C1 and C2. On a fresh `--gcp-project` ID, with an ADC quota project that has the four APIs on, one `fugaro setup --create-project` reaches the billing step with no `gcloud services enable` and no rerun. With one of the four turned off on the quota project, the preflight prints the single `gcloud services enable` line and creates nothing. It settles U2. **Owner-run; no agent runs any step of it.** C2 writes its entry in `docs/gcp-live-checklist.md`.

Checks 1471 to 1479 are reserved and unused.

## After deploy

`### For operators` is "run `fugaro update`". Its write leaves out the redundant entry keys (E1), and K1 drops the redundant `workflow_images` keys. W2 and W3 ship in the same release, so the launcher never sends the service an ask the service would refuse.
