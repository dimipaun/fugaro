# Implementation plan: follow-ups after 0.44.0

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. #5985 items 1 and 4 have no task here; they are grade-engines L1, X1b, R1 and U1 (D4646). Answers that shaped the plan:
- D4640, D4641: `project use` saves a default project; an agent session never reads it and cannot set it (P1, P2, P3).
- D4642, D4643: a repository entry leaves out `base_branch` and `provider` when they equal the project's. Readers fall back to the entry, then `defaults.git.provider`, then the project's only forge (E1 to E4b).
- D4644, D4647: the service and the launcher share one per-workflow rule; the refusal is short and has a fix line (W1 to W3).
- D4645: the ADC quota project pays for the first enables, after a preflight (C1, C2).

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
- No entry is written without `provider` before every reader falls back (E4a and E4b wait on E2 and E3).
- An agent session never reads or writes the saved default (P1's `TestSelectIgnoresTheDefaultInAnAgentSession`, P2's `TestProjectUseRefusedInAnAgentSession`).
- `setup --create-project` sends no `services enable` billed to the new project before Service Usage is on there (C2's `TestCreateProjectFirstEnablesBillTheQuotaProject`).

## Slices and tasks

### Slice K: `wi-keys` (#5901)

#### K1: `update` drops redundant and stale `workflow_images` keys
- Acceptance: in `jobModelPlans`'s `!jobModelWorkflow(w)` branch, a key whose workflow pins no entry and resolves to the plan's default entry is dropped, as a `base` key is today. A key under a repository `update` read, whose workflow is not in that view's `Cfg.Workflows`, is dropped. A key under an unread repository, a pinned key and an own-image workflow's key are kept. The "until T5" comments go. `doctor_brokering.go` checks the jobs of `Policy.ProfileJobEntries`, not only those `lc.WorkflowImages` names. The redundancy test is one exported-in-package predicate, `workflowKeyRedundant`, which K2 reuses.
- Files: `internal/cli/update_job_model_migrate.go`, `internal/cli/update_job_model_migrate_test.go`, `internal/cli/update_base_mapping_test.go`, `internal/cli/doctor_brokering.go`, `internal/cli/doctor_brokering_test.go`.
- Interfaces: produces `workflowKeyRedundant(w config.Workflow, entry, defaultEntry string) bool`.
- Tests: `TestUpdateDropsAKeyNamingTheMarkedDefault`, `TestUpdateDropsTheKeyOfARemovedWorkflow`, `TestUpdateKeepsAnOwnImageWorkflowsDefaultKey`, `TestUpdateMarkedDefaultAgreesWithPolicyDefault` (U1), `TestDoctorBrokeringChecksTheMarkedDefaultsJob` (all new); `TestUpdateKeepsMarkedDefaultMapping`, `TestUpdateKeepsTheResolvedEntrysJobDeclared` and `TestCloneWorkflowMapsToTheDefaultEntry` change to the new rule; `TestUpdateKeepsAPublishedWorkflowImageForAnUnreadRepository` and `TestUpdateKeepsBaseKeyBesideOtherDefault` stay as they are.
- Command: `go test ./internal/cli/ -run 'TestUpdateDrops|TestUpdateKeeps|TestUpdateMarkedDefault|TestCloneWorkflow|TestDoctorBrokering' -count=1`
- Red step: `TestUpdateDropsAKeyNamingTheMarkedDefault` fails today, because the key is kept.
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
- Reviewer tier: security (it touches a plugin skill reference).

### Slice C: `create-project` (#5915)

#### C1: infra: a quota-project preflight, Service Usage first, and the propagation retry
- Acceptance: `infra.QuotaProjectAPIsOff(ctx, pc, quota string) ([]string, error)` (new) returns, of the APIs F10 names (Cloud Resource Manager, Firebase, Cloud Billing, Service Usage), those that are off on `quota`. `serviceusage.googleapis.com` is enabled before `ProjectBillingAPIs`. `EnableService` retries a `USER_PROJECT_DENIED` on the schedule `resourceManagerRetries` uses, and gives up with the error it last saw. The package comment's quota paragraph says who pays for the first enables.
- Files: `internal/infra/projectcreate.go`, `internal/infra/apis.go`, `internal/infra/projectcreate_test.go`, `internal/infra/apis_test.go`.
- Interfaces: produces `QuotaProjectAPIsOff` and `EnableForProject`'s new order.
- Tests: `TestQuotaProjectAPIsOffNamesEachOne`, `TestEnableServiceRetriesUserProjectDenied`, `TestEnableForProjectStartsWithServiceUsage` (all new); `TestCreateSequence`.
- Command: `go test ./internal/infra/ -run 'TestQuotaProject|TestEnableService|TestEnableForProject|TestCreateSequence' -count=1`
- Red step: `TestEnableServiceRetriesUserProjectDenied` fails today, on the first 403.
- Depends on: none.
- Commit: `infra: preflight the ADC quota project, enable Service Usage first, retry a propagating owner binding (#5915)`
- Reviewer tier: standard.

#### C2: setup: run the preflight before anything is created; the quota project pays for the first enables
- Acceptance: `projectStage.Apply` runs the preflight before `ReadProject` on a create. Any API off prints one line naming `gcloud services enable <apis> --project <quota>` and stops, with nothing created. With no ADC quota project at all, it names `gcloud auth application-default set-quota-project`. `billToProject` enables Service Usage and `ProjectBillingAPIs` through the clients with no quota override (the ADC quota project pays), then switches `s.pc` to the new project. Check 27's prerequisite names all four APIs, and Check 1470 is added.
- Files: `internal/cli/init_project.go`, `internal/cli/init_project_test.go`, `docs/gcp-live-checklist.md`.
- Tests: `TestCreateProjectPreflightNamesTheQuotaProjectLine`, `TestCreateProjectWithNoQuotaProjectNamesSetQuotaProject`, `TestCreateProjectFirstEnablesBillTheQuotaProject` (all new); `TestCreatedProjectIsEnabledForItsOwnBilling` (the enable paths stay under `/projects/<new>/`); `TestAPIDisabledNamesQuotaProject`.
- Command: `go test ./internal/cli/ -run 'TestCreateProject|TestCreatedProject|TestAPIDisabled|Docs' -count=1`
- Red step: `TestCreateProjectFirstEnablesBillTheQuotaProject` fails today: the enables carry the new project as their quota project.
- Depends on: C1 (it calls `QuotaProjectAPIsOff` and relies on the new enable order).
- Commit: `setup: --create-project reaches billing with no manual enable (#5915)`
- Reviewer tier: standard.
- Owner-run: Check 1470 (below).

### Slice E: `entry-keys` (#5917)

#### E1: one provider fallback
- Acceptance: `repoProvider(lc *localcfg.Config, layerDefault, repo string) (string, error)` (new) returns, in order: the entry's `provider`; the layer's `defaults.git.provider`; the project's only forge (F18: every `allow_repos` entry names one literal provider, and every entry that states a provider states it). With none of them it returns an error that names `repos.<name>.provider`. It is pure: the caller passes the layer value.
- Files: `internal/cli/repo_provider.go` (new), `internal/cli/repo_provider_test.go` (new).
- Interfaces: produces `repoProvider`.
- Tests: `TestRepoProviderOrder`, `TestRepoProviderSoleForge`, `TestRepoProviderWildcardProviderIsNotSole`, `TestRepoProviderNoneRefuses` (all new).
- Command: `go test ./internal/cli/ -run 'TestRepoProvider' -count=1`
- Red step: the tests do not compile until the function exists.
- Depends on: none.
- Commit: `cli: one provider fallback for a repository entry with none (#5917)`
- Reviewer tier: standard.

#### E2: launches and `config publish` read the fallback
- Acceptance: `cloudEnv.repoSlug` and `providerFix` fall back through `repoProvider` before the checkout's `git.provider`. The `config publish` fan-out uses `env.repoSlug`, and its "never guessed" comment goes. A `--repo` launch outside a checkout of an entry without `provider` resolves its slug.
- Files: `internal/cli/cloud.go`, `internal/cli/config_publish.go`, `internal/cli/repo_provider_readers_test.go` (new).
- Tests: `TestRepoSlugFallsBackToTheLayerDefault`, `TestRepoSlugFallsBackToTheSoleForge`, `TestConfigPublishFanOutUsesTheFallback` (all new).
- Command: `go test ./internal/cli/ -run 'TestRepoSlug|TestConfigPublishFanOut' -count=1`
- Red step: `TestRepoSlugFallsBackToTheLayerDefault` fails today, with the "not known here" refusal.
- Depends on: E1 (it calls `repoProvider`; a stub would be the same size as E1).
- Commit: `cli: a launch and config publish resolve an entry's provider from the project (#5917)`
- Reviewer tier: standard.

#### E3: accounts and `repos ls` read the fallback
- Acceptance: `localcfg.(*Config).PolicyRepos` takes the fallback provider and uses it for an entry without one, so `DeriveOwnAccounts` gets every repository's provider. `reposViewLocalOf` spells an entry without `provider` through `repoProvider`.
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/policy_repos_test.go` (new), `internal/cli/repos_view.go`, `internal/cli/repos_view_test.go`, plus each caller of `PolicyRepos` that the compiler names.
- Tests: `TestPolicyReposFillsTheFallbackProvider` (new), `TestReposViewSpellsAnEntryWithNoProvider` (new).
- Command: `go test ./internal/localcfg/ ./internal/cli/ -run 'TestPolicyRepos|TestReposView' -count=1`
- Red step: `TestReposViewSpellsAnEntryWithNoProvider` fails today: the entry "cannot be spelled".
- Depends on: E1 (as E2).
- Commit: `cli: accounts and repos ls resolve an entry's provider from the project (#5917)`
- Reviewer tier: standard.

#### E4a: `repos add` leaves out what the project already says
- Acceptance: `reposEnrolmentEntry` and the bulk add leave `base_branch` out when it equals the project's (or `main` when the project names none), and `provider` out when it equals `repoProvider`'s fallback. `reposEntryMerge` and `reposEntryEqual` treat an absent key as the fallback, so re-adding is idempotent. `projectGitHubAppID` reads the provider through `repoProvider`. The `repos add` row in `docs/project-layer.md` says so.
- Files: `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_converge_test.go`, `internal/cli/project_enroll_bulk.go`, `docs/project-layer.md`.
- Tests: `TestReposAddLeavesOutTheProjectBaseBranch`, `TestReposAddLeavesOutTheProjectProvider`, `TestReposAddKeepsADifferentProvider`, `TestReposAddAgainIsANoOp` (all new); the `enrolledRigLocal` fixtures change.
- Command: `go test ./internal/cli/ -run 'TestReposAdd|TestProjectEnroll|Docs' -count=1`
- Red step: `TestReposAddLeavesOutTheProjectBaseBranch` fails today.
- Depends on: E2 and E3 (no entry loses `provider` before every reader falls back); K2 (one file, `project_enroll_converge.go` and its test).
- Commit: `repos add: an entry states only the provider and base branch that differ from the project's (#5917)`
- Reviewer tier: standard.

#### E4b: `update` leaves out what the project already says
- Acceptance: `repoEntryFrom` and `recordCredentialsServiceReady` apply E4a's rule. `localcfg.Repo.Provider`'s doc states the fallback order. An installation whose entries all state both keys converges: one `update` leaves out the redundant ones and changes nothing else.
- Files: `internal/cli/init.go`, `internal/cli/init_credentials.go`, `internal/localcfg/localcfg.go`, `internal/cli/init_repo_entry_test.go` (new).
- Tests: `TestUpdateLeavesOutTheProjectBaseBranch`, `TestUpdateLeavesOutTheProjectProvider`, `TestUpdateConvergesAnEntryStatingBothKeys` (all new).
- Command: `go test ./internal/cli/ -run 'TestUpdateLeavesOut|TestUpdateConvergesAnEntry' -count=1`
- Red step: `TestUpdateLeavesOutTheProjectBaseBranch` fails today.
- Depends on: E2 and E3 (as E4a); E3 (one file, `localcfg.go`).
- Commit: `update: an entry states only the provider and base branch that differ from the project's (#5917)`
- Reviewer tier: standard.

### Slice P: `project-default` (#5919)

#### P1: the saved default in the selection order
- Acceptance: `localcfg.DefaultProjectPath` (new) is `state/default-project.json` under the config directory. `ReadDefaultProject` and `WriteDefaultProject` (new) read and write `{"project": "<name>"}`, and the write refuses a name with no project config. `selector.run` takes it after `$FUGARO_CONFIG` and before the only config, with `From` set to `"default project"`. A default naming a missing config is skipped and leaves a `Note`. `SelectInput` carries whether this is an agent session (`agentenv.Present`), and then the default is never read. An agent session's several-configs refusal names `--project` only.
- Files: `internal/localcfg/select.go`, `internal/localcfg/default_project.go` (new), `internal/localcfg/select_test.go`, `internal/localcfg/default_project_test.go` (new).
- Interfaces: produces `DefaultProjectPath`, `ReadDefaultProject`, `WriteDefaultProject`, and the `From` value `"default project"`.
- Tests: `TestSelectDefaultProjectRanksAfterFugaroConfig`, `TestSelectDefaultProjectBeforeTheOnlyConfig`, `TestSelectIgnoresTheDefaultInAnAgentSession`, `TestSelectDanglingDefaultLeavesANote`, `TestWriteDefaultProjectRefusesAnUnknownName` (all new); the existing `TestSelect*` pass unchanged.
- Command: `go test ./internal/localcfg/ -run 'TestSelect|TestWriteDefaultProject|TestReadDefaultProject' -count=1`
- Red step: `TestSelectDefaultProjectBeforeTheOnlyConfig` fails today: several configs still refuse.
- Depends on: none.
- Commit: `localcfg: a saved default project, after every explicit selector, never in an agent session (#5919)`
- Reviewer tier: standard.

#### P2: `fugaro project use`
- Acceptance: `fugaro project use NAME` writes the default and prints one line. `fugaro project use` prints the default and where it comes from, or that none is set. `project use NAME` in an agent session is refused in one line and writes nothing; reading still works there. `--json` gives `{project, path}`. The owner's several-configs refusal names `fugaro project use <name>` beside `--project`. The `--project` help lists the default in the chain. The CLI reference is regenerated. The setup skill is unchanged: an agent still passes `--project`.
- Files: `internal/cli/project_use.go` (new), `internal/cli/project_use_test.go` (new), `internal/cli/project_cmd.go`, `internal/localcfg/select.go`, `internal/cli/cloud.go`, `website/content/cli-reference.md` (regenerated).
- Tests: `TestProjectUseWritesTheDefault`, `TestProjectUseWithNoNamePrintsTheSource`, `TestProjectUseRefusedInAnAgentSession`, `TestProjectUseRefusesAnUnknownProject` (all new); `TestCliReferenceNamesEveryCommandAndFlag`, `TestCliReferenceInventsNothing`, the plugin tests.
- Command: `go test ./internal/cli/ -run 'TestProjectUse|TestCliReference|Docs' -count=1 && go test ./internal/localcfg/ -run TestSelect -count=1 && go test ./plugin/ -count=1`
- Red step: `TestProjectUseWritesTheDefault` fails: there is no such command.
- Depends on: P1 (it writes what P1 reads, and edits P1's refusal); K2 (one file, `cli-reference.md`); E2 (one file, `cloud.go`).
- Commit: `project use: set the default project for commands outside a checkout (#5919)`
- Reviewer tier: standard.

#### P3: `doctor` names the default
- Acceptance: `doctor` prints one line when a default is set, and a warning naming `fugaro project use` when it names a missing project config. Nothing is printed when none is set.
- Files: `internal/cli/doctor.go`, `internal/cli/doctor_project_default_test.go` (new).
- Tests: `TestDoctorNamesTheDefaultProject`, `TestDoctorWarnsOnADanglingDefault` (both new).
- Command: `go test ./internal/cli/ -run 'TestDoctorNamesTheDefault|TestDoctorWarnsOnADangling' -count=1`
- Red step: both fail: doctor prints nothing about it.
- Depends on: P1 (it reads `ReadDefaultProject`; a stub would be most of P1).
- Commit: `doctor: name the saved default project, and warn when it is dangling (#5919)`
- Reviewer tier: standard.

### Slice W: `credsvc-workflow` (#5958)

#### W1: one rule for a workflow's entry
- Acceptance: `(*projectpolicy.Policy).JobEntryFor(provider, repo, workflow string) string` (new) returns `WorkflowImages[WorkflowImageKey(provider, repo, workflow)]` when the key is present and non-empty, else the `repo_images` (or `image_map`) member, else `DefaultEntry()`. An empty workflow skips the first step.
- Files: `internal/projectpolicy/workflowimages.go`, `internal/projectpolicy/workflowimages_test.go`.
- Interfaces: produces `JobEntryFor`.
- Tests: `TestJobEntryForWorkflowKeyWins`, `TestJobEntryForFallsBackToRepoImages`, `TestJobEntryForFallsBackToTheDefault`, `TestJobEntryForEmptyWorkflow` (all new).
- Command: `go test ./internal/projectpolicy/ -run TestJobEntryFor -count=1`
- Red step: the tests do not compile until the method exists.
- Depends on: none.
- Commit: `projectpolicy: JobEntryFor, the entry a repository's workflow runs on (#5958)`
- Reviewer tier: opus with an independent review: the service's admission rests on it.

#### W2: the service admits the workflow's job
- Acceptance: `repoEntriesFor` takes the workflow and returns `JobEntryFor`'s one entry. The ticket path passes `TicketRequest.Workflow`; the run-scoped path in `github.go` passes `RunScope.Workflow`. The stale "left to RS7 and IM7" comment goes. Both refusals carry D4647's text, and the ticket's is under 140 characters including `requestRefused`. Each refusal writes one audit line and never echoes the job's name. A dropped key falls through to the old rule.
- Files: `internal/credsvc/identity_scope.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/github.go`, `internal/credsvc/identity_ticket_test.go`.
- Tests: `TestTicketAdmitsTheWorkflowImagesJob`, `TestTicketRefusesAnotherWorkflowsJob`, `TestTicketFallsThroughADroppedWorkflowKey`, `TestTicketRefusesAProfileThatDoesNotAdmitTheRepo` (profile `elsewhere`), `TestRunScopeAdmitsTheWorkflowImagesJob`, `TestTicketRefusalIsShortAndNamesUpdate` (all new); `TestTicketRefusesJobNotMapped` and `TestProfileJobsForAreDeployedJobs`.
- Command: `go test ./internal/credsvc/ -run 'TestTicket|TestRunScope|TestProfileJobsFor' -count=1`
- Red step: `TestTicketAdmitsTheWorkflowImagesJob` fails today: the service refuses it.
- Depends on: W1 (it calls `JobEntryFor`, which is about ten lines; a stub would be the same size).
- Commit: `credsvc: admit the job the published policy maps the run's workflow to (#5958)`
- Reviewer tier: opus with an independent review (`fugaro review --pr N`); a security path, landed only on the owner's word.

#### W3: the launcher refuses a job the service cannot back
- Acceptance: after `resolveProfileJob` picks an entry, the launch compares it with the published node's `JobEntryFor` for the same repository and workflow. When they differ (a local `repo_images` or catalog, or a pin `update` has not published), the launch refuses in one line naming `fugaro update`, before any ticket is asked for. `TestTicketRefusalPrintsTheServiceReason` uses D4647's ticket text.
- Files: `internal/cli/project_job.go`, `internal/cli/project_job_backed_test.go` (new), `internal/cli/launch_identity_test.go`.
- Tests: `TestLaunchRefusesAJobThePublishedNodeDoesNotMap`, `TestLaunchAllowsAPublishedWorkflowKey`, `TestLaunchAllowsTheDefaultAfterAKeyIsDropped` (all new); `TestTicketRefusalPrintsTheServiceReason`.
- Command: `go test ./internal/cli/ -run 'TestLaunchRefusesAJob|TestLaunchAllows|TestTicketRefusalPrints' -count=1`
- Red step: `TestLaunchRefusesAJobThePublishedNodeDoesNotMap` fails today: the launch goes ahead and the service refuses it.
- Depends on: W1 (as W2).
- Commit: `launch: refuse a profile job the published policy does not map, naming fugaro update (#5958)`
- Reviewer tier: opus with an independent review: it sits in front of the service's admission.

### Slice J: `judge-nits` (#5985)

#### J1: the stale `mergeJudgeSince` comments
- Acceptance: no comment and no test name says `mergeJudgeSince`. The two tests in `recipes_skew_test.go` are renamed for what they check.
- Files: `internal/config/config.go`, `internal/config/layer.go`, `internal/config/resolve.go`, `internal/cli/recipes_skew_test.go`.
- Tests: the renamed tests.
- Command: `go build ./... && go test ./internal/cli/ -run 'TestMergeJudge' -count=1 && ! git grep -n mergeJudgeSince -- internal`
- Red step: the `git grep` finds matches today.
- Depends on: none.
- Commit: `config: drop comments that name mergeJudgeSince (#5985)`
- Reviewer tier: standard.

#### J2: pin and stale-catalog warnings cover the diagnose and judge models
- Acceptance: `config.PinWarnings` warns for an unpinned diagnose model, and the runner warns for an unpinned judge model. The bootstrap `catalogStale` check gets every model `modelAgents` gathers (levels, diagnose, judge), not only `PinnedModels()`.
- Files: `internal/config/pins.go`, `internal/config/pins_test.go`, `internal/runner/gateway.go`, `internal/runner/judgemodel_test.go`.
- Tests: `TestPinWarningsCoverTheDiagnoseModel`, `TestBootstrapStaleCatalogCoversTheJudgeModel` (both new); `TestPinWarningsCoverALevelModel`.
- Command: `go test ./internal/config/ -run TestPinWarnings -count=1 && go test ./internal/runner/ -run 'TestBootstrapStaleCatalog|TestCraftJudgeModel' -count=1`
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

## Parallel execution

Edges kept (each has its reason in the graph):
- K2 needs K1: it reuses `workflowKeyRedundant`, and the parity test reads `update`'s new rule.
- C2 needs C1; E2 and E3 need E1; P3 needs P1; W2 and W3 need W1: each needs a small function the other builds. That function is the whole of the provider task, so a contract and its stub would be the same size and shorten nothing.
- E4a and E4b need E2 and E3: behaviour, not interface. An entry written without `provider` before every reader falls back breaks launches and account derivation.
- P2 needs P1: it writes the file P1 reads, and edits P1's refusal.
- File edges: E4a needs K2 (`project_enroll_converge.go` and its test); E4b needs E3 (`localcfg.go`); P2 needs K2 (`cli-reference.md`) and E2 (`cloud.go`).

Levels: **1** K1, C1, E1, P1, W1, J1, J2, J3. **2** K2, C2, E2, E3, P3, W2, W3. **3** E4a, E4b, P2. That is 18 tasks in three levels. The critical path is three tasks long, and there are three such paths: E1, E3, E4b; K1, K2, E4a; P1 or E1, then E2 or K2, then P2.

Edges broken: none. The decoupling pass ran on every edge. Each interface-only edge's provider is one small function with its own tests, so a contract task would cost as much as the task it splits; each other edge is behaviour or a shared file. `fugaro plan graph` reads three levels and a critical path of three tasks (E1, E2, E4a), with E1 as the bottleneck. Contract changes anticipated: none.

If all 18 are launched, that is 18 runs. Four are opus-reviewed: W1, W2 and W3 on the credentials path, and K2 for its plugin skill reference.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/update_job_model_migrate.go`, `update_job_model_migrate_test.go`, `update_base_mapping_test.go`, `doctor_brokering.go`, `doctor_brokering_test.go` | K1 |
| `internal/cli/project_enroll_converge.go`, `project_enroll_converge_test.go` | K2, then E4a |
| `internal/cli/project_enroll_apply_parity_test.go`, `project_enroll.go`, `plugin/skills/working/reference/repos.md` | K2 |
| `website/content/cli-reference.md` | K2, then P2 |
| `internal/infra/projectcreate.go`, `apis.go`, `projectcreate_test.go`, `apis_test.go` | C1 |
| `internal/cli/init_project.go`, `init_project_test.go`, `docs/gcp-live-checklist.md` | C2 |
| `internal/cli/repo_provider.go`, `repo_provider_test.go` | E1 |
| `internal/cli/cloud.go` | E2, then P2 |
| `internal/cli/config_publish.go`, `repo_provider_readers_test.go` | E2 |
| `internal/localcfg/localcfg.go` | E3, then E4b |
| `internal/localcfg/policy_repos_test.go`, `internal/cli/repos_view.go`, `repos_view_test.go` | E3 |
| `internal/cli/project_enroll_bulk.go`, `docs/project-layer.md` | E4a |
| `internal/cli/init.go`, `init_credentials.go`, `init_repo_entry_test.go` | E4b |
| `internal/localcfg/select.go` | P1, then P2 |
| `internal/localcfg/default_project.go`, `select_test.go`, `default_project_test.go` | P1 |
| `internal/cli/project_use.go`, `project_use_test.go`, `project_cmd.go` | P2 |
| `internal/cli/doctor.go`, `doctor_project_default_test.go` | P3 |
| `internal/projectpolicy/workflowimages.go`, `workflowimages_test.go` | W1 |
| `internal/credsvc/identity_scope.go`, `identity_ticket.go`, `github.go`, `identity_ticket_test.go` | W2 |
| `internal/cli/project_job.go`, `project_job_backed_test.go`, `launch_identity_test.go` | W3 |
| `internal/config/config.go`, `layer.go`, `resolve.go`, `internal/cli/recipes_skew_test.go` | J1 |
| `internal/config/pins.go`, `pins_test.go`, `internal/runner/gateway.go`, `judgemodel_test.go` | J2 |
| `internal/runner/budget_session.go`, `budget_entry_internal_test.go` | J3 |

The callers of `PolicyRepos` that E3 updates are found by the compiler. If one is in a file another level-2 task writes, E3 waits for that task.

## Checks

Check 1470 is the owner's live check of C1 and C2. On a fresh `--gcp-project` ID, with an ADC quota project that has the four APIs on, one `fugaro setup --create-project` reaches the billing step with no `gcloud services enable` and no rerun. With one of the four turned off on the quota project, the preflight prints the single `gcloud services enable` line and creates nothing. It settles U2. **Owner-run; no agent runs any step of it.** C2 writes its entry in `docs/gcp-live-checklist.md`.

Checks 1471 to 1479 are reserved and unused.

## After deploy

`### For operators` is "run `fugaro update`". E4b's `update` leaves out the redundant keys, and K1's drops the redundant `workflow_images` keys. W2 and W3 ship in the same release, so the launcher never sends the service an ask the service would refuse.
