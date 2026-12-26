# Implementation plan: fixes after 0.45.1

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; all 15 tasks approved by the owner on 2026-12-21, none launched.** The fixes join the 0.46.0 list, not its gate (D4808). Answers that shaped the plan:
- D4800, D4801: a creating first run writes `setup_pending: installation` and its member lists before its first apply, and a rerun with that mark and this project's `fugaro_created` label resumes as a first run (S1).
- D4802: the pause carries the rigor and budget answers (S2, S3).
- D4803 (amended after review, confirmed by the owner 2026-12-21): the empty `image_source` is filled before the managed gate, on setup and update; `baseOwner` stays fail-closed (I1).
- D4805 (amended after review): the managed read gains a short reason; the refusal is one line with no project after the command (M1, M2).
- D4806 (changed by the owner, 2026-12-21): `fugaro project orchestrator off|on`; a coding agent's session may run either, and the managed gate admits both (O1, O2).
- D4807: the Bitbucket ref resolves through the person proxy's ref list (C1, C2).
- D4809: Checks 1540 and 1541, owner-run (D1).

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md` (`internal/cli` is the one package opted in to test labels: the new `internal/cli/setup_resume_test.go`, `setup_adminlist_seed_test.go` and `project_orchestrator_test.go` carry `//fugaro:labels`); `.claude/rules/terraform.md` (T1); `.claude/rules/credentials-service.md` (C1 is a client of the person proxy); `.claude/rules/website.md` (O1's CLI reference line).
- Hermetic tests only (`internal/gcpfake`, `internal/testutil`, `httptest`, `t.TempDir()`); no secret-shaped literal.
- **Always:** run the named tests, `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` when a doc changes; `terraform fmt -check -recursive deploy/terraform` for T1. A message a person reads stays under 140 characters.
- **Ask first:** a new wire field or error code (none is planned), a change to a proxy allow-list rule, a change to `baseOwner`.
- **Never:** a `.github/workflows` edit, a live cloud action by an agent, a confirmation prompt, a step `fugaro update` does not do.
- The decoupling pass is on (`planning.decoupling: true`). Seven edges were drawn and all kept (below).

## Global constraints and review focus

- An installation at 0.45.x converges with `fugaro update` alone, including one already refused by the gate for a missing `image_source` (I1's `TestUpdateConvergesWithNoImageSource`); the intake's new wording arrives with its image. The local config is one binary's file, so S2's new member `budget_pending` is a local key, dropped from the shared config like `rigor_pending`.
- A true new machine (no local config, installation complete) still takes `newMachineConfig` (S1's `TestSetupNewMachineStillWritesConfigOnly`); a resume never runs on a project that already carries the managed marker (S1's `TestSetupPendingOnAMarkedProjectConvergesAsUpdate`).
- A resume never replaces the first run's members (S1's `TestSetupResumeKeepsTheFirstRunsMembers`).
- The managed gate's owner check stays fail-closed when no owner can be found (I1's `TestCoverStillRefusesWithNoOwner`); no new owner source is added.
- No proxy rule is widened (C1 uses `CallRefList` only; `internal/gitproxy` is not in its Files).
- `on` clears `orchestrator_enabled`, so an older reader sees an absent key; the command changes no other key of the node (O1's `TestProjectOrchestratorChangesOneKey`).

## Slices and tasks

### Slice S: `setup-resume` (#6108)

#### S1: a failed first apply resumes as a first run
- Acceptance: a creating first run (`--create-project`, with or without `--firebase-project`) writes the local config with `setup_pending: installation` and the run's `terraform.operators`/`admins` just before its first apply, as `pauseBecause` writes `billing`; a `--plan-only` run and the plan pass before the apply write nothing. In the installation stage, a first run whose config carries `setup_pending` and whose project carries this setup's `fugaro_created` label (`r.resumedCreation != ""`) plans and applies the installation with the members the file holds (else `defaultMembers`), instead of `newMachineConfig`; at the Firebase twin (which had no `newMachineConfig` route, F33; #6873 gave it one under `--firebase-project`) the same run applies with those members instead of skipping `defaultMembers`. A config carrying `setup_pending` on a project that already carries the managed marker (only a hand-edited file can hold both) has the stale mark dropped with one info line and converges as an update, with no hand edit. `fugaro update` on a config carrying `setup_pending` refuses in one line naming `fugaro setup`, instead of reaching `newMachineConfig`. `writeConfig` clears the mark and `markCreated` marks the project at the end, as today: through `confirmResumedMark`, so only at a real terminal without `--yes` (an agent session or `--yes` resume applies and leaves the project unmarked, with today's warning). With no config file the path is unchanged (R2). `newMachineConfig`'s comment drops the "creator's own resume" sentence.
- Files: `internal/cli/init_stages.go`, `internal/cli/init_new_machine.go`, `internal/cli/init_project.go`, `internal/cli/setup_resume_test.go` (new, labelled).
- Tests (new): `TestSetupResumesAFailedFirstApply` (state present, `setup_pending: billing`, label `true`, `fakeTerminal`: the apply runs, members default to the caller, the config ends with no `setup_pending`, the project is marked), `TestSetupResumesWithNoPause` (the apply fails: the config holds `setup_pending: installation` and the members; the rerun applies), `TestSetupResumeKeepsTheFirstRunsMembers` (first run with `--operator`/`--admin`, rerun with none: the same lists apply), `TestSetupResumeWithFirebaseProject`, `TestSetupPendingOnAMarkedProjectConvergesAsUpdate`, `TestUpdateOnAPendingConfigNamesSetup`, `TestSetupPlanOnlyWritesNoPending`, `TestSetupNewMachineStillWritesConfigOnly`. Existing: `TestAPausedFirstRun*`, `TestANewMachine*`, `TestMarkCreated*`.
- Command: `go test ./internal/cli/ -run 'TestSetupResume|TestSetupNewMachine|TestSetupPlanOnly|TestUpdateOnAPending|TestAPausedFirstRun|TestANewMachine|TestMarkCreated' -count=1`
- Red step: `TestSetupResumesAFailedFirstApply` fails today with "already exists: a new machine's run writes only a new local config".
- Depends on: I1 (kept: one file, `init_stages.go`; I1 is half a task and unblocks every update of a broken installation, so it goes first).
- Commit: `setup: a failed first apply resumes as a first run (#6108)`
- Reviewer tier: opus (the managed marks and the members an installation applies). The resume's guard is stated in the PR: the label is forgeable, so the resume also needs the local `setup_pending` mark, IAM to apply, and no managed marker; its worst case is the caller's own installation re-applied with the members the file holds.
#### S2: the local config holds a pending budget answer
- Acceptance: `localcfg.Config` gains `BudgetPending` (`budget_pending`, amount and currency, `omitempty`), classed as a local key (`keyhome.go`'s `localKeys`) and dropped from the shared config as `RigorPending` is (`shared.go`), with its schema entry, its settings registry row (`loc("budget_pending", …)` beside `rigor_pending`'s in `internal/settings/registry.go`), its `labelPlumbing` row (`writers_labels.go`) and its `writer_gaps.golden` line. Nothing reads it yet. This is the field S3 writes and reads; it is small enough that it is the contract itself.
- Files: `internal/localcfg/localcfg.go`, `keyhome.go`, `keyhome_test.go`, `shared.go`, `shared_test.go`, `schemas/settings.schema.json`, `internal/settings/registry.go`, `internal/cli/writers_labels.go`, `internal/cli/testdata/writer_gaps.golden`. Nine files, each one line or one row: the places a local key is declared.
- Tests: `TestKeyHomeLocalKeys` (its `want` list gains the key), `TestSharedDropsBudgetPending` (new, in `shared_test.go`), `TestWriterConformance*`, `internal/settings` schema tests.
- Command: `go test ./internal/localcfg/ ./internal/settings/ -count=1 && go test ./internal/cli/ -run 'TestWriterConformance' -count=1`
- Red step: the key-home test's new `want` entry fails until the key is classed.
- Depends on: O1 (kept: one file, `writer_gaps.golden`; S2 rebases onto O1's line change, and S3 waits on S1 anyway).
- Commit: `localcfg: a local budget_pending member (#6108)`
- Reviewer tier: standard.

#### S3: the pause carries the rigor and budget answers
- Acceptance: both pre-apply writes (S1's `installation`, `pauseBecause`'s `billing`) carry the rigor answer into `rigor_pending` and the budget answer into `budget_pending`. `askRigor` and `askBudget` skip when the config holds the answer, and `askBudget` loads the carried amount into `o.budget`/`o.budgetCurrency`, so `budgetFigures` gives the Terraform alert and the marker the same figure; `checkCreateProject` treats a carried amount as the run's own answer, not as an explicit `--budget`. `writeConfig` clears `budget_pending` beside `SetupPending`.
- Files: `internal/cli/init_project.go`, `internal/cli/init_stages.go`, `internal/cli/setup.go`, `internal/cli/init.go`, `internal/cli/setup_resume_test.go`.
- Tests (new): `TestSetupResumeAsksNoAnsweredQuestion` (a paused config with both answers: the wizard asks nothing), `TestSetupResumeBudgetReachesAlertAndMarker`, `TestWriteConfigClearsBudgetPending`. Existing: `TestWizard*`, `TestAPausedFirstRun*`, `TestMarkCreated*`.
- Command: `go test ./internal/cli/ -run 'TestSetupResume|TestWriteConfigClears|TestMarkCreated|TestWizard|TestAPausedFirstRun' -count=1`
- Red step: `TestSetupResumeAsksNoAnsweredQuestion` fails today: the rigor and budget questions are asked.
- Depends on: S1 (kept: S3 extends the pre-apply write S1 adds in `init_stages.go`/`init_project.go` and shares its test file), S2 (kept: S2 is the field and is itself contract-sized).
- Commit: `setup: a paused creation keeps its rigor and budget answers (#6108)`
- Reviewer tier: standard.
### Slice B: `budget-mode-drift` (#6110)

#### B1: an empty local mode reads back as observe
- Acceptance: `policyConfigDrift` compares `publishedMode(lc.BudgetMode())` (R1); a local `mode: ""` against a node holding `observe` reports no drift; `enforce` against `observe` still does; a node with no budget block still reports drift, as today.
- Files: `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_publish_test.go`.
- Tests (new): `TestPolicyDriftEmptyModeIsObserve`, `TestPolicyDriftStillSeesEnforce`, `TestPolicyDriftNoBudgetBlock`. Existing: `TestPolicyConfigDrift*`, `TestAnUnmanagedProjectKeepsItsSeededObserve`.
- Command: `go test ./internal/cli/ -run 'TestPolicyDrift|TestPolicyConfigDrift|TestAnUnmanagedProjectKeepsItsSeededObserve' -count=1`
- Red step: `TestPolicyDriftEmptyModeIsObserve` reports `budget.mode` today.
- Depends on: none.
- Commit: `setup: an empty local budget mode reads back as the observe it publishes (#6110)`
- Reviewer tier: standard.

### Slice M: `not-managed-refusal` (#6112)

#### M1: the managed read gains a short reason
- Acceptance: `managed.ShortReason(reason string) string` maps each not-managed reason `readFact`/`readFactObject` can give (built from the same table of reasons, so a new reason fails a test until it has a short form; it matches each reason by its leading phrase, which `safetext.Field`'s bound never cuts) to a short one, and returns `""` for a reason it does not know (the refusal then prints no parenthesis), for example `no fugaro_managed label`, `no managed marker in the runs bucket`, `the marker names another project`: each at most 45 characters, naming no command, and distinct. The long reasons and `IsManaged`'s signature are unchanged, so no caller is re-plumbed.
- Files: `internal/infra/managed/read.go`, `internal/infra/managed/read_test.go`.
- Tests (new): `TestEveryNotManagedCaseHasAShortReason`, `TestShortReasonOfAnUnknownReasonIsEmpty`. Existing: `TestTheNoLabelReasonNamesNoCommand` and the package's tests.
- Command: `go test ./internal/infra/managed/ -count=1`
- Red step: the new test fails to compile: no `ShortReason`.
- Depends on: none.
- Commit: `managed: each not-managed answer has a short reason (#6112)`
- Reviewer tier: opus (the managed gate's read).
#### M2: the refusal is one line with the fix
- Acceptance: `managedRequired` prints `<project> is not managed (<short>): run fugaro managed flag at your own terminal` (F12a: nothing after the command), with `<short>` from `managed.ShortReason` of the reason it already receives, under 140 characters for a 30-character project ID with `selfCommand` pinned to `fugaro` in the test (a binary run by path prints longer); the command's annotation and D1541 go to the log. Its line leaves `laconic_allowlist.txt` and `laconicAllowlistMax` drops by one. `checkFenceRefusal` and the three tests that pin "run by its owner at their own terminal" pin the new words.
- Files: `internal/cli/managed_require.go`, `internal/cli/managed_require_test.go`, `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`, and one-line pin edits in `internal/cli/image_build_managed_test.go`, `update_budget_mode_test.go`, `update_selfflag_test.go`; `docs/design/update-in-flight.md`, which quotes the old wording. Eight files, seven of them one-line pin edits.
- Tests: `TestManagedRefusalIsOneLine` (new; it pins the whole error as printed, prefix included, and the form with no short reason); every caller of `checkFenceRefusal` (11 files, reached by `-run Managed|Unmanaged|Fence`), `TestMessagesAreLaconic`, `TestLaconicAllowlistOnlyShrinks`, `TestImageBuildUnmanagedIsRefused`, `TestUpdateRefusesUnmanaged`, `TestAnUnmanagedProjectKeepsItsSeededObserve`.
- Command: `go test ./internal/cli/ -run 'Managed|Unmanaged|Fence|TestMessagesAreLaconic|TestLaconicAllowlist|Docs' -count=1`
- Red step: `TestManagedRefusalIsOneLine` fails today on length.
- Depends on: M1 (kept: M2 prints M1's one field; a contract would save half a task off a path that is not critical).
- Commit: `managed: the not-managed refusal is one line with the fix (#6112)`
- Reviewer tier: opus (a managed-gate refusal).

### Slice T: `iam-race` (#6114)

#### T1: the profile-job service account waits for the APIs
- Acceptance: `google_service_account.profile_job` in `deploy/terraform/gcp/roots/installation/main.tf` has `depends_on = [module.installation]` (R3). A test fails any resource or module outside `module.installation` in that root that has no `depends_on` naming it.
- Files: `deploy/terraform/gcp/roots/installation/main.tf`, `internal/infra/installation_test.go`.
- Tests (new): `TestInstallationRootWaitsForTheModule`. Existing: `TestInstallation*`; `go test -tags terraform ./internal/infra/ -run Installation`.
- Command: `go test ./internal/infra/ -run 'TestInstallation' -count=1 && terraform fmt -check -recursive deploy/terraform`
- Red step: the new test names `google_service_account.profile_job` today.
- Depends on: none.
- Commit: `terraform: the profile-job service account waits for the installation's APIs (#6114)`
- Reviewer tier: opus (IAM).

### Slice A: `intake-admin-list` (#6118)

#### A1: a creating setup seeds the roster and writes the admin list
- Acceptance: on setup's creating first run (`e.firstRun()` and `r.res.Created != ""`), and on S1's resume of one (`e.firstRun()` and `r.resumedCreation != ""`; `resumedCreation` alone is set by any `--create-project` rerun over a labelled project, so `firstRun()` is required), the tail step seeds the roster node from the run's own member lists (`migrateAccess`'s existing first-run branch, `seedNode`, landed by `landSeed` with `WriteIfMatch`) once the Firebase stage has made the database, and `writeAdminList` then runs: its door check admits this run, and its `LeftForYou` return does not apply to it, since the list is derived from the roster this same run seeded and an owner step such as a secret's value is not a reason to leave a new project without one; every other guard stays. The object exists after a fresh setup and names the caller as admin (R4). A setup over an existing installation writes no list, as today.
- Files: `internal/cli/update.go`, `internal/cli/update_access.go`, `internal/cli/update_adminlist_test.go`, `internal/cli/setup_adminlist_seed_test.go` (new, labelled).
- Tests (new): `TestCreatingSetupSeedsTheRosterAndWritesTheAdminList`, `TestCreatingSetupAdminListNamesTheCaller`, `TestCreatingSetupWritesTheListWithAnOwnerStepLeft`, `TestResumedSetupWritesTheAdminList`, `TestCreateProjectOverAnExistingInstallationWritesNoList`. Existing: `TestSetupWritesNoAdminList` (its failure text reworded: it is about a setup over an existing installation), `TestAdminList*`.
- Command: `go test ./internal/cli/ -run 'TestCreatingSetup|TestResumedSetup|TestSetupWritesNoAdminList|TestAdminList' -count=1`
- Red step: `TestCreatingSetupSeedsTheRosterAndWritesTheAdminList` finds no roster node and no object today.
- Depends on: none (`TestResumedSetupWritesTheAdminList` drives the tail step with `resumedCreation` set, so it needs no S1 code).
- Commit: `setup: a new project's roster and intake admin list are written by setup (#6118)`
- Reviewer tier: opus (authorization data the intake admits from, and a guard relaxed for one run kind).
#### A2: the intake names a missing admin list
- Acceptance: `BucketAdminList.Admins` returns a sentinel for `blobx.ErrNotExist`, and `(*call).fail` answers it with `state_unavailable` and `the intake's admin list (admin/intake-admins.json) is missing or unreadable: run fugaro update` (R4). Any other read error answers as today.
- Files: `internal/intake/gcp.go`, `internal/intake/server.go`, `internal/intake/server_test.go`.
- Tests (new): `TestIntakeMissingAdminListNamesTheFix`. Existing: `TestAnUnreadableAdminListRefusesEveryCallItGates`, `TestBucketAdminsReadsTheDerivedList`, `TestNonAdmin*`.
- Command: `go test ./internal/intake/ -count=1`
- Red step: the new test gets the catch-all message today.
- Depends on: none.
- Commit: `intake: a missing admin list says so and names the fix (#6118)`
- Reviewer tier: opus (the intake's admission).

### Slice I: `image-source` (#6119)

#### I1: the gate's owner is filled before the gate
- Acceptance: when the config has no `image_source`, the engine's per-stage `setup` (`init_stages.go`) sets `e.lc.ImageSource` to `--image-source` if given, else `mirror.DefaultSources[0]` (not through `e.images`, which is nil on the `--forget`, compute and workspace paths that also call `setup`), ahead of every guard (agent session, plan-only, a base pin `pinsBase` cannot read), so `e.cover()`'s `baseOwner` reads it at the gate. The fill survives `writeConfig`'s `configMoved` reload, so the installation-2 stage's cover reads it too. `imagesStage.record` persists it whenever the file has none, also when the run pins no base kind (D4803, amended). `baseOwner` and `pinBaseFirst` are unchanged. A cover refusal with an empty owner says `no image_source is recorded in the local project config` instead of a path with an empty segment.
- Files: `internal/cli/init_stages.go`, `internal/cli/init_images.go`, `internal/cli/init_images_test.go`, `internal/infra/tf/cover.go`, `internal/infra/tf/cover_test.go`.
- Tests (new): `TestUpdateConvergesWithNoImageSource` (a config with none and a recorded base pin under the pull-through repository, at the owner's terminal and in a managed agent session: the gate admits the three services and the file ends with `image_source`), `TestImagesStageRecordsImageSourceWithNoBaseChange`, `TestImageSourceFillSurvivesTheConfigReload`, `TestForgetPathNeedsNoImagesStage`, `TestCoverStillRefusesWithNoOwner`. Existing: `TestImagesStage*`, `TestPinBaseFirst*`, `TestManagedCover*`, `TestCoverRefuses*`.
- Command: `go test ./internal/cli/ -run 'TestUpdateConvergesWithNoImageSource|TestImageSourceFill|TestForgetPath|TestImagesStage|TestPinBaseFirst|TestManagedCover' -count=1 && go test ./internal/infra/tf/ -run 'TestCover' -count=1`
- Red step: `TestUpdateConvergesWithNoImageSource` is refused by the gate today.
- Depends on: none.
- Commit: `setup, update: the managed gate's image owner is recorded before the gate (#6119)`
- Reviewer tier: opus (the managed gate).
### Slice O: `orchestrator-switch` (#6143)

#### O1: `fugaro project orchestrator off|on`
- Acceptance: `fugaro project orchestrator off --project P` keeps the guards `project policy publish` has (`settingsAccessGate`, `requirePolicyRules`, and `policyPublishGate` → `gate.admit` → `gate.recorded` on a managed project), reads the live node (`readPolicyNode`), patches the one key in the raw JSON so a newer writer's unknown keys survive, and writes it with `db.PutIfMatch` on that read (F35); `on` clears the field (R5); either is a no-op with one line when the node already says so. Both run in a coding agent's session (D4806). A `settings.RegisterWriter` row makes `settings set orchestrator_enabled` name the command, and `writer_gaps.golden` drops its `open:no-writer` line. The CLI reference lists the command.
- Files: `internal/cli/project_orchestrator.go` (new), `internal/cli/project_orchestrator_test.go` (new, labelled), `internal/cli/project_cmd.go`, `internal/cli/writers_table.go`, `internal/cli/testdata/writer_gaps.golden`, `website/content/cli-reference.md`.
- Tests (new): `TestProjectOrchestratorOffWritesFalse`, `TestProjectOrchestratorOnClearsTheField`, `TestProjectOrchestratorChangesOneKey` (the node carries an unknown top-level key, which survives), `TestProjectOrchestratorOnAndOffInAgentSession`, `TestSettingsSetOrchestratorEnabledNamesTheCommand`. Existing: `TestWriterConformance*`, `TestProjectPolicyPublish*`, the website CLI reference docs test.
- Command: `go test ./internal/cli/ -run 'TestProjectOrchestrator|TestSettingsSetOrchestrator|TestWriterConformance|TestProjectPolicyPublish|Docs' -count=1 && (cd website && npm run check)`
- Red step: `TestProjectOrchestratorOffWritesFalse` fails: no such command.
- Depends on: none.
- Commit: `project: orchestrator off|on writes the published switch (#6143)`
- Reviewer tier: opus (a published-policy write).

#### O2: the managed gate admits the switch; the skill names the command
- Acceptance: on a managed project the deterministic gate judges `orchestrator_enabled` (a rule in `policyPublishVerdict`, and the member stripped in `policyWithoutJudgedMembers`, `project_policy_managed.go`): a change of this one member, to `false` or cleared, is admitted in an agent's session (D4806), and a publish that changes it together with an unjudged member is still refused. The orchestrator skill names `fugaro project orchestrator off|on` and says a session runs it when the person asks, replacing "never sets it".
- Files: `internal/cli/project_policy_managed.go`, `internal/cli/project_policy_managed_test.go`, `plugin/skills/orchestrator/SKILL.md`.
- Tests (new): `TestManagedGateAdmitsOrchestratorOff`, `TestManagedGateAdmitsOrchestratorOn`, `TestManagedGateStillRefusesAnUnjudgedMemberBesideIt`. Existing: `TestPolicyPublishManaged*`, the plugin command tests (`go test ./plugin/...`).
- Command: `go test ./internal/cli/ -run 'TestManagedGate|TestPolicyPublishManaged' -count=1 && go test ./plugin/... -count=1`
- Red step: `TestManagedGateAdmitsOrchestratorOff` is refused as an unjudged member today.
- Depends on: O1 (kept: the skill names O1's command, which the plugin tests check against the CLI; the gate rule alone could go first, but the task is small and off the critical path).
- Commit: `managed: the gate admits the orchestrator switch (#6143)`
- Reviewer tier: opus (the managed gate and a plugin skill).

### Slice C: `context-ref-bitbucket` (#6147)

#### C1: the Bitbucket provider resolves a ref
- Acceptance: a new `(*bitbucket.Provider).ResolveRef(ctx, name) (string, error)` lists `/refs?q=name="<name>"` with `"` and `\` escaped in the BBQL string, takes a commit only from an entry whose name equals `<name>` exactly (so a crafted name cannot widen the filter), and returns it, refusing a name that is both a branch and a tag as `ls-remote` does, and a name that matches nothing in one line.
- Files: `internal/gitprov/bitbucket/refs.go` (new), `internal/gitprov/bitbucket/refs_test.go` (new).
- Tests (new): `TestResolveRefBranch`, `TestResolveRefTag`, `TestResolveRefAmbiguous`, `TestResolveRefMissing`, `TestResolveRefUsesTheRefList` (the request is `CallRefList`'s shape, which `internal/gitproxy` admits), `TestResolveRefEscapesTheName`, `TestResolveRefTakesOnlyAnExactName`.
- Command: `go test ./internal/gitprov/bitbucket/ -run 'TestResolveRef' -count=1`
- Red step: the tests fail to compile: no `ResolveRef`.
- Depends on: none.
- Commit: `bitbucket: resolve a branch or tag through the ref list (#6147)`
- Reviewer tier: opus (a credentials-service client).

#### C2: a Bitbucket context ref resolves through the person proxy
- Acceptance: `pinContextRefs` receives the credentials service URL (`lc.CredentialsService.URL`) and the person identity (`serviceReadIdentity`) from both callers (`run.go`, `run_fanout.go`); for `gitprov.KindBitbucket`, `resolveContextRef` opens the repository with `openBitbucketRead` and calls C1's `ResolveRef` through a one-method interface assertion; GitHub keeps `ls-remote`. The refusal "a private Bitbucket repository takes no @ref" goes; an installation with no credentials service URL refuses with `errNoServiceFor`'s line, and a repository the proxy does not admit refuses in one line naming `fugaro project repos add <repo> --allow-list-only`. The `contextRefResolve` seam keeps one signature that the three test files replacing it share.
- Files: `internal/cli/context_ref.go`, `internal/cli/run.go`, `internal/cli/run_fanout.go`, `internal/cli/run_context_ref_test.go`, `internal/cli/run_context_bitbucket_test.go`, `internal/cli/run_fanout_test.go`. Six files; the last three only follow the seam's signature.
- Tests (new): `TestContextRefBitbucketUsesTheProxy` (an `httptest` proxy; no `git` call), `TestFanOutContextRefBitbucketUsesTheProxy`, `TestContextRefBitbucketWithNoService`, `TestContextRefBitbucketNotAdmitted`. Existing: `TestContextRef*`, `TestRunContext*`, `TestFanOutResolvesEachContextRefOnce`, `TestFanOutRefusesAConsumerThatIsAContextRepository`.
- Command: `go test ./internal/cli/ -run 'TestContextRef|TestRunContext|TestFanOut' -count=1`
- Red step: `TestContextRefBitbucketUsesTheProxy` fails today: the anonymous `ls-remote` refusal.
- Depends on: C1 (kept: C2 calls C1's method; a contract would be that one signature, and the pair is off the critical path).
- Commit: `run: a Bitbucket --context ref resolves through the credentials service (#6147)`
- Reviewer tier: opus (a credentials-service client and the launch's identity).
### Slice D: `docs`

#### D1: release note lines and Checks 1540, 1541
- Acceptance: `docs/releases/v0.46.0.md` (created if absent; other 0.46.0 plans write it too, so the task rebases onto whichever landed first) gains one highlight line per issue and, under `### For operators`, "run `fugaro update`". `docs/gcp-live-checklist.md` gains rows 1540 and 1541 and their sections (below), NOT RUN, in the shape of Check 1500.
- Files: `docs/releases/v0.46.0.md`, `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`.
- Command: the same.
- Red step: none (documents).
- Depends on: none in code. The checks are run on the release that carries the fixes.
- Commit: `docs: 0.46.0 notes for the fixes after 0.45.1; Checks 1540, 1541`
- Reviewer tier: light.

## Levels and critical path

| Level | Tasks |
| --- | --- |
| 0 | I1, B1, M1, T1, A1, A2, O1, C1, D1 |
| 1 | S1, S2, M2, O2, C2 |
| 2 | S3 |

Critical path: I1 → S1 → S3 (2.5 by size, three levels). Nine tasks start at once.

## Dependencies broken and kept

- I1 → S1, kept: one file, `init_stages.go`; I1 goes first because it unblocks every update of a broken installation.
- S1 → S3, kept: S3 extends the pre-apply write S1 adds and shares its test file; one change in two reviewable steps.
- S2 → S3, kept: S2 is the one field S3 writes, already contract-sized; a separate contract would be S2 again.
- O1 → S2, kept: one file, `writer_gaps.golden`; S2 is off the critical path (S3 also waits on S1).
- C1 → C2, kept: C2 calls C1's one method; a contract would save a quarter task off a path that is not critical.
- M1 → M2, kept: M2 prints M1's one field; a contract and an integration task would save half a task off a path that is not critical.
- O1 → O2, kept: the skill names O1's command and the plugin tests check it against the CLI.
- None broken. `fugaro plan graph` reads the graph with no refusal; three levels before and after the pass.

## Shared files

| File | Writer |
| --- | --- |
| `internal/cli/init_stages.go` | I1 (level 0), S1 (level 1), S3 (level 2) |
| `internal/cli/init_project.go`, `setup_resume_test.go` | S1, then S3 |
| `internal/cli/init_new_machine.go` | S1 |
| `internal/localcfg/localcfg.go`, `keyhome.go`, `keyhome_test.go`, `shared.go`, `shared_test.go`, `schemas/settings.schema.json`, `internal/settings/registry.go`, `internal/cli/writers_labels.go` | S2 |
| `internal/cli/testdata/writer_gaps.golden` | O1 (level 0), then S2 (level 1) |
| `internal/cli/setup.go`, `internal/cli/init.go` | S3 |
| `internal/cli/init_policy_publish.go`, `init_policy_publish_test.go` | B1 |
| `internal/infra/managed/read.go`, `read_test.go` | M1 |
| `internal/cli/managed_require.go`, `managed_require_test.go`, `testdata/laconic_allowlist.txt`, `laconic_census_test.go`, `image_build_managed_test.go`, `update_budget_mode_test.go`, `update_selfflag_test.go`, `docs/design/update-in-flight.md` | M2 |
| `deploy/terraform/gcp/roots/installation/main.tf`, `internal/infra/installation_test.go` | T1 |
| `internal/cli/update.go`, `update_access.go`, `update_adminlist_test.go`, `setup_adminlist_seed_test.go` | A1 |
| `internal/intake/gcp.go`, `server.go`, `server_test.go` | A2 |
| `internal/cli/init_images.go`, `init_images_test.go`, `internal/infra/tf/cover.go`, `cover_test.go` | I1 (and `init_stages.go`, above) |
| `internal/cli/project_orchestrator.go`, `project_orchestrator_test.go`, `project_cmd.go`, `writers_table.go`, `website/content/cli-reference.md` | O1 (and `writer_gaps.golden`, above) |
| `internal/cli/project_policy_managed.go`, `project_policy_managed_test.go`, `plugin/skills/orchestrator/SKILL.md` | O2 |
| `internal/gitprov/bitbucket/refs.go`, `refs_test.go` | C1 |
| `internal/cli/context_ref.go`, `run.go`, `run_fanout.go`, `run_context_ref_test.go`, `run_context_bitbucket_test.go`, `run_fanout_test.go` | C2 |
| `docs/releases/v0.46.0.md` (shared with other 0.46.0 plans), `docs/gcp-live-checklist.md` | D1 |

No level holds two writers of one file: `init_stages.go` has one writer per level (I1, S1, S3), and `writer_gaps.golden` two (O1, then S2).

## Owner-run checks

- **Check 1540** (owner-run, on the release carrying S1, S2, S3, B1, T1, A1, A2, I1; new sandbox projects, never `belong`):
  1. `fugaro setup --create-project <new-id> --billing-account <acct>` with billing linked. **FACT:** the setup completes; the policy stage passes with no `budget.mode` drift (B1). (A pass does not prove T1, whose bug is a race; T1's proof is its hermetic test.)
  2. On a second new project, interrupt the first apply (Ctrl-C once during the installation step, and let Terraform stop cleanly), then rerun the same command with no `--operator`/`--admin`. **FACT:** the rerun asks no wizard question, applies the installation with the first run's members, and `fugaro managed status --project <new-id>` says managed (S1, S3). If the rerun reports a held state lock instead, record it: that is U4.
  3. `fugaro secrets set <name> --project <new-id>`. **FACT:** it stores the secret (A1).
  4. `fugaro update --project <new-id>`. **FACT:** no managed-gate `cover` refusal; the local config holds `image_source` (I1).
  5. On the project #6119 was filed from (a 0.43 `--create-project` installation with no `image_source`), `fugaro update --project <that-project>`. **FACT:** it converges with no `cover` refusal and the local config ends with `image_source` (I1 on an installation already broken).
  - Restore: delete both sandbox projects.
- **Check 1541** (owner-run, on the release carrying C1 and C2): `fugaro run --repo <ws>/<caller> --context <ws>/<private-upstream>@<branch> --task-file brief.md` on a private Bitbucket repository, then the same with a tag. **FACT:** both launch, and `fugaro runs show <id> --json` names the 40-hex commit of that branch and of that tag. Restore: cancel both runs.

No agent runs any step of either.

## After-deploy steps

None beyond `fugaro update` (D1's `### For operators` line): it brings the intake's new wording with its image and fills a missing `image_source`.

## Considered and declined

- A `time_sleep` after the API enablement, or a module output for it (R3): `depends_on` on the module is what the siblings already use.
- An early `fugaro_managed` label before the first apply (D4800): the resumed run's `markCreated` writes both marks.
- A new intake error code for the missing list (R4): the message changes, the code does not, so no CLI needs a release to read it.
- Admitting `refs/branches/<ref>` and `refs/tags/<ref>` in the proxy (D4807).
- A `baseOwner` fallback to the default owner (D4803): the owner is recorded before the gate instead, so the gate's rule is unchanged.
