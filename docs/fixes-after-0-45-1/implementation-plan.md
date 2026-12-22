# Implementation plan: fixes after 0.45.1

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; no task is approved.** Each task needs the owner's explicit go. The fixes join the 0.46.0 list, not its gate (D4788). Answers that shaped the plan:
- D4780, D4781: a creating first run writes `setup_pending: installation` and its member lists before its first apply, and a rerun with that mark and this project's `fugaro_created` label resumes as a first run (S1).
- D4782: the pause carries the rigor and budget answers (S2).
- D4783 (amended after review, O1): the empty `image_source` is filled before the managed gate, on setup and update; `baseOwner` stays fail-closed (I1).
- D4785 (amended after review): the managed read gains a short reason; the refusal is one line with no project after the command (M1, M2).
- D4786: `fugaro project orchestrator off|on`, with a managed-gate rule that admits `off` (O1, O2).
- D4787: the Bitbucket ref resolves through the person proxy's ref list (C1).
- D4789: Checks 1530 and 1531, owner-run (D1).

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md` (`internal/cli` is the one package opted in to test labels: the new `internal/cli/setup_resume_test.go`, `setup_adminlist_seed_test.go` and `project_orchestrator_test.go` carry `//fugaro:labels`); `.claude/rules/terraform.md` (T1); `.claude/rules/credentials-service.md` (C1 is a client of the person proxy); `.claude/rules/website.md` (O1's CLI reference line).
- Hermetic tests only (`internal/gcpfake`, `internal/testutil`, `httptest`, `t.TempDir()`); no secret-shaped literal.
- **Always:** run the named tests, `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` when a doc changes; `terraform fmt -check -recursive deploy/terraform` for T1. A message a person reads stays under 140 characters.
- **Ask first:** a new wire field or error code (none is planned), a change to a proxy allow-list rule, a change to `baseOwner`.
- **Never:** a `.github/workflows` edit, a live cloud action by an agent, a confirmation prompt, a step `fugaro update` does not do.
- The decoupling pass is on (`planning.decoupling: true`). Three edges were drawn and all kept (below).

## Global constraints and review focus

- An installation at 0.45.x converges with `fugaro update` alone, including one already refused by the gate for a missing `image_source` (I1's `TestUpdateConvergesWithNoImageSource`); the intake's new wording arrives with its image. The local config is one binary's file, so S2's new member `budget_pending` needs only its schema entry.
- A true new machine (no local config, installation complete) still takes `newMachineConfig` (S1's `TestSetupNewMachineStillWritesConfigOnly`); a resume never runs on a project that already carries the managed marker (S1's `TestSetupResumeRefusedOnAMarkedProject`).
- A resume never replaces the first run's members (S1's `TestSetupResumeKeepsTheFirstRunsMembers`).
- The managed gate's owner check stays fail-closed when no owner can be found (I1's `TestCoverStillRefusesWithNoOwner`); no new owner source is added.
- No proxy rule is widened (C1 uses `CallRefList` only; `internal/gitproxy` is not in its Files).
- `on` clears `orchestrator_enabled`, so an older reader sees an absent key; the command changes no other key of the node (O1's `TestProjectOrchestratorChangesOneKey`).

## Slices and tasks

### Slice S: `setup-resume` (#6108)

#### S1: a failed first apply resumes as a first run
- Acceptance: a creating first run (`--create-project`, with or without `--firebase-project`) writes the local config with `setup_pending: installation` and the run's `terraform.operators`/`admins` just before its first apply, as `pauseBecause` writes `billing`. At both first-run sites in `init_stages.go` (the installation stage and its Firebase twin), a first run whose config carries `setup_pending` and whose project carries this setup's `fugaro_created` label (`r.resumedCreation != ""`) plans and applies the installation with the members the file holds (else `defaultMembers`), instead of `newMachineConfig`; when the project already carries the managed marker the resume is refused in one line naming `fugaro update`. `writeConfig` clears the mark and `markCreated` marks the project at the end, as today. With no config file the path is unchanged (R2). `newMachineConfig`'s comment drops the "creator's own resume" sentence.
- Files: `internal/cli/init_stages.go`, `internal/cli/init_new_machine.go`, `internal/cli/init_project.go`, `internal/cli/setup_resume_test.go` (new, labelled).
- Tests (new): `TestSetupResumesAFailedFirstApply` (state present, `setup_pending: billing`, label `true`: the apply runs, members default to the caller, the config ends with no `setup_pending`, the project is marked), `TestSetupResumesWithNoPause` (the apply fails: the config holds `setup_pending: installation` and the members; the rerun applies), `TestSetupResumeKeepsTheFirstRunsMembers` (first run with `--operator`/`--admin`, rerun with none: the same lists apply), `TestSetupResumeWithFirebaseProject`, `TestSetupResumeRefusedOnAMarkedProject`, `TestSetupNewMachineStillWritesConfigOnly`. Existing: `TestAPausedFirstRun*`, `TestANewMachine*`, `TestMarkCreated*`.
- Command: `go test ./internal/cli/ -run 'TestSetupResume|TestSetupNewMachine|TestAPausedFirstRun|TestANewMachine|TestMarkCreated' -count=1`
- Red step: `TestSetupResumesAFailedFirstApply` fails today with "already exists: a new machine's run writes only a new local config".
- Depends on: none.
- Commit: `setup: a failed first apply resumes as a first run (#6108)`
- Reviewer tier: opus (the managed marks and the members an installation applies). The resume's guard is stated in the PR: the label is forgeable, so the resume also needs the local `setup_pending` mark, IAM to apply, and no managed marker; its worst case is the caller's own installation re-applied with the members the file holds.

#### S2: the pause carries the rigor and budget answers
- Acceptance: both pre-apply writes (S1's `installation`, `pauseBecause`'s `billing`) carry the rigor answer into `rigor_pending` and the budget answer into a new local member `budget_pending` (amount and currency, `omitempty`). `askRigor` and `askBudget` skip when the config already holds the answer; `markCreated` uses `budget_pending` when `--budget` is absent and clears it when it writes the marker.
- Files: `internal/localcfg/localcfg.go`, `schemas/settings.schema.json`, `internal/cli/init_project.go`, `internal/cli/init_stages.go`, `internal/cli/setup.go`, `internal/cli/init.go`, `internal/cli/setup_resume_test.go`. Seven files, each a few lines: one change across the two write sites and their two readers.
- Tests (new): `TestSetupResumeAsksNoAnsweredQuestion` (a paused config with both answers: the wizard asks nothing), `TestMarkCreatedUsesAndClearsBudgetPending`. Existing: `TestWizard*`, `TestAPausedFirstRun*`, `TestMarkCreated*`; `internal/localcfg` and `internal/settings` (schema) whole.
- Command: `go test ./internal/cli/ -run 'TestSetupResume|TestMarkCreated|TestWizard|TestAPausedFirstRun' -count=1 && go test ./internal/localcfg/ ./internal/settings/ -count=1`
- Red step: `TestSetupResumeAsksNoAnsweredQuestion` fails today: the rigor and budget questions are asked.
- Depends on: S1 (kept: S2 extends the pre-apply write S1 adds in `init_stages.go`/`init_project.go` and shares its test file).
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
- Acceptance: the managed read's result carries a `Short` reason beside the long one, one per case of `readFact`/`readFactObject` (for example `no fugaro_managed label`, `no managed marker in the runs bucket`, `the marker names another project`), each at most 45 characters, naming no command, and distinct. The long reason is unchanged.
- Files: `internal/infra/managed/read.go`, `internal/infra/managed/read_test.go`.
- Tests (new): `TestEveryNotManagedCaseHasAShortReason`. Existing: `TestTheNoLabelReasonNamesNoCommand` and the package's tests.
- Command: `go test ./internal/infra/managed/ -count=1`
- Red step: the new test fails to compile: no `Short`.
- Depends on: none.
- Commit: `managed: each not-managed answer has a short reason (#6112)`
- Reviewer tier: opus (the managed gate's read).

#### M2: the refusal is one line with the fix
- Acceptance: `managedRequired` prints `<project> is not managed (<short>): run fugaro managed flag at your own terminal` (F12a: nothing after the command), under 140 characters for a 30-character project ID; the command's annotation and D1541 go to the log. Its line leaves `laconic_allowlist.txt` and `laconicAllowlistMax` drops by one. `checkFenceRefusal` and the three tests that pin "run by its owner at their own terminal" pin the new words.
- Files: `internal/cli/managed_require.go`, `internal/cli/managed_require_test.go`, `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`, and one-line pin edits in `internal/cli/image_build_managed_test.go`, `update_budget_mode_test.go`, `update_selfflag_test.go`.
- Tests: `TestManagedRefusalIsOneLine` (new); every caller of `checkFenceRefusal` (11 files, reached by `-run Managed|Unmanaged|Fence`), `TestMessagesAreLaconic`, `TestLaconicAllowlistOnlyShrinks`, `TestImageBuildUnmanagedIsRefused`, `TestUpdateRefusesUnmanaged`, `TestAnUnmanagedProjectKeepsItsSeededObserve`.
- Command: `go test ./internal/cli/ -run 'Managed|Unmanaged|Fence|TestMessagesAreLaconic|TestLaconicAllowlist|SelfFlag' -count=1`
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
- Acceptance: on setup's creating first run, once the Firebase stage has made the database, the roster node is seeded from the run's own member lists (`seedNode`, landed by `landSeed`) and `writeAdminList` then runs (its door check admits this run; every other guard stays), so the object exists after a fresh setup and names the caller as admin (R4). A setup over an existing installation writes no list, as today.
- Files: `internal/cli/update.go`, `internal/cli/update_access.go`, `internal/cli/setup_adminlist_seed_test.go` (new, labelled).
- Tests (new): `TestCreatingSetupSeedsTheRosterAndWritesTheAdminList`, `TestCreatingSetupAdminListNamesTheCaller`. Existing: `TestSetupWritesNoAdminList`, `TestAdminList*`.
- Command: `go test ./internal/cli/ -run 'TestCreatingSetup|TestSetupWritesNoAdminList|TestAdminList' -count=1`
- Red step: `TestCreatingSetupSeedsTheRosterAndWritesTheAdminList` finds no roster node and no object today.
- Depends on: none.
- Commit: `setup: a new project's roster and intake admin list are written by setup (#6118)`
- Reviewer tier: opus (authorization data the intake admits from).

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
- Acceptance: when the config has no `image_source`, `pinBaseFirst` sets it in the run's config to `allow()[0]` before the installation stage's apply (on `update`, which refuses `--image-source`, that is `mirror.DefaultSources[0]`), so the gate's `baseOwner` reads it; `imagesStage.record` persists it whenever the file has none, also when the run pins no base kind (D4783, amended). `baseOwner` is unchanged. A cover refusal with an empty owner says `no image_source is recorded in the local project config` instead of a path with an empty segment.
- Files: `internal/cli/init_images.go`, `internal/cli/init_images_test.go`, `internal/infra/tf/cover.go`, `internal/infra/tf/cover_test.go`.
- Tests (new): `TestUpdateConvergesWithNoImageSource` (a config with none: the gate admits the three services and the file ends with `image_source`), `TestImagesStageRecordsImageSourceWithNoBaseChange`, `TestCoverStillRefusesWithNoOwner`. Existing: `TestImagesStage*`, `TestPinBaseFirst*`, `TestManagedCover*`, `TestCoverRefuses*`.
- Command: `go test ./internal/cli/ -run 'TestUpdateConvergesWithNoImageSource|TestImagesStage|TestPinBaseFirst|TestManagedCover' -count=1 && go test ./internal/infra/tf/ -run 'TestCover' -count=1`
- Red step: `TestUpdateConvergesWithNoImageSource` is refused by the gate today.
- Depends on: none.
- Commit: `setup, update: the managed gate's image owner is recorded before the gate (#6119)`
- Reviewer tier: opus (the managed gate).

### Slice O: `orchestrator-switch` (#6143)

#### O1: `fugaro project orchestrator off|on`
- Acceptance: `fugaro project orchestrator off --project P` reads the live node, sets `orchestrator_enabled: false` and writes it conditionally on that read, changing no other key (F35); `on` clears the field (R5); either is a no-op with one line when the node already says so. `on` is refused in a coding agent's session. A `settings.RegisterWriter` row makes `settings set orchestrator_enabled` name the command, and `writer_gaps.golden` drops its `open:no-writer` line. The CLI reference lists the command.
- Files: `internal/cli/project_orchestrator.go` (new), `internal/cli/project_orchestrator_test.go` (new, labelled), `internal/cli/project_cmd.go`, `internal/cli/writers_table.go`, `internal/cli/testdata/writer_gaps.golden`, `website/content/cli-reference.md`.
- Tests (new): `TestProjectOrchestratorOffWritesFalse`, `TestProjectOrchestratorOnClearsTheField`, `TestProjectOrchestratorChangesOneKey`, `TestProjectOrchestratorOnRefusedInAgentSession`, `TestSettingsSetOrchestratorEnabledNamesTheCommand`. Existing: `TestWriterConformance*`, `TestProjectPolicyPublish*`, the website CLI reference docs test.
- Command: `go test ./internal/cli/ -run 'TestProjectOrchestrator|TestSettingsSetOrchestrator|TestWriterConformance|TestProjectPolicyPublish|Docs' -count=1`
- Red step: `TestProjectOrchestratorOffWritesFalse` fails: no such command.
- Depends on: none.
- Commit: `project: orchestrator off|on writes the published switch (#6143)`
- Reviewer tier: opus (a published-policy write).

#### O2: the managed gate admits off; the skill names the command
- Acceptance: on a managed project the deterministic gate (`project_policy_managed.go`) judges `orchestrator_enabled`: setting it `false` is a tightening it admits in an agent's session; clearing it or setting `true` is a widening it refuses there (D4786). The orchestrator skill names `fugaro project orchestrator off|on` as the owner's command and says a session turns it off only on the owner's word and never on.
- Files: `internal/cli/project_policy_managed.go`, `internal/cli/project_policy_managed_test.go`, `plugin/skills/orchestrator/SKILL.md`.
- Tests (new): `TestManagedGateAdmitsOrchestratorOff`, `TestManagedGateRefusesOrchestratorOn`. Existing: `TestProjectPolicyManaged*`, the plugin command tests (`go test ./plugin/...`).
- Command: `go test ./internal/cli/ -run 'TestManagedGate|TestProjectPolicyManaged' -count=1 && go test ./plugin/... -count=1`
- Red step: `TestManagedGateAdmitsOrchestratorOff` is refused as an unjudged member today.
- Depends on: O1 (kept: the skill names O1's command, which the plugin tests check against the CLI; the gate rule alone could go first, but the task is small and off the critical path).
- Commit: `managed: the gate admits turning the orchestrator off (#6143)`
- Reviewer tier: opus (the managed gate and a plugin skill).

### Slice C: `context-ref-bitbucket` (#6147)

#### C1: a Bitbucket context ref resolves through the person proxy
- Acceptance: a new `(*bitbucket.Provider).ResolveRef(ctx, name)` lists `/refs?q=name="<name>"` and returns the commit, refusing a name that is both a branch and a tag as `ls-remote` does. `pinContextRefs` passes the credentials service URL and the person identity the launch already holds; for `gitprov.KindBitbucket`, `resolveContextRef` opens the repository with `openBitbucketRead` and calls `ResolveRef` through a one-method interface assertion; GitHub keeps `ls-remote`. The refusal "a private Bitbucket repository takes no @ref" goes; a ref that does not exist says so in one line.
- Files: `internal/gitprov/bitbucket/refs.go` (new), `internal/gitprov/bitbucket/refs_test.go` (new), `internal/cli/context_ref.go`, `internal/cli/run_context_ref_test.go`.
- Tests (new): `TestResolveRefBranch`, `TestResolveRefTag`, `TestResolveRefAmbiguous`, `TestResolveRefMissing`, `TestContextRefBitbucketUsesTheProxy` (an `httptest` proxy; no `git` call). Existing: `TestContextRef*`, `TestRunContext*`.
- Command: `go test ./internal/gitprov/bitbucket/ -run 'TestResolveRef' -count=1 && go test ./internal/cli/ -run 'TestContextRef|TestRunContext' -count=1`
- Red step: `TestContextRefBitbucketUsesTheProxy` fails today: the anonymous `ls-remote` refusal.
- Depends on: none.
- Commit: `run: a Bitbucket --context ref resolves through the credentials service (#6147)`
- Reviewer tier: opus (a credentials-service client).

### Slice D: `docs`

#### D1: release note lines and Checks 1530, 1531
- Acceptance: `docs/releases/v0.46.0.md` (created if absent; other 0.46.0 plans write it too, so the task rebases onto whichever landed first) gains one highlight line per issue and, under `### For operators`, "run `fugaro update`". `docs/gcp-live-checklist.md` gains rows 1530 and 1531 and their sections (below), NOT RUN, in the shape of Check 1500.
- Files: `docs/releases/v0.46.0.md`, `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`.
- Command: the same.
- Red step: none (documents).
- Depends on: none in code. The checks are run on the release that carries the fixes.
- Commit: `docs: 0.46.0 notes for the fixes after 0.45.1; Checks 1530, 1531`
- Reviewer tier: light.

## Levels and critical path

| Level | Tasks |
| --- | --- |
| 0 | S1, B1, M1, T1, A1, A2, I1, O1, C1, D1 |
| 1 | S2, M2, O2 |

Critical path: two levels. By size S1 → S2 (2.0) is the longest; M1 → M2 and O1 → O2 are shorter. Ten tasks start at once.

## Dependencies broken and kept

- S1 → S2, kept: S2 extends the pre-apply write S1 adds and shares its test file; one change in two reviewable steps.
- M1 → M2, kept: M2 prints M1's one field; a contract and an integration task would save half a task off a path that is not critical.
- O1 → O2, kept: the skill names O1's command and the plugin tests check it against the CLI.
- None broken. `fugaro plan graph` reads the graph with no refusal; two levels before and after the pass.

## Shared files

| File | Writer |
| --- | --- |
| `internal/cli/init_stages.go`, `init_project.go`, `setup_resume_test.go` | S1, then S2 (level 1) |
| `internal/cli/init_new_machine.go` | S1 |
| `internal/localcfg/localcfg.go`, `schemas/settings.schema.json`, `internal/cli/setup.go`, `internal/cli/init.go` | S2 |
| `internal/cli/init_policy_publish.go`, `init_policy_publish_test.go` | B1 |
| `internal/infra/managed/read.go`, `read_test.go` | M1 |
| `internal/cli/managed_require.go`, `managed_require_test.go`, `testdata/laconic_allowlist.txt`, `laconic_census_test.go`, `image_build_managed_test.go`, `update_budget_mode_test.go`, `update_selfflag_test.go` | M2 |
| `deploy/terraform/gcp/roots/installation/main.tf`, `internal/infra/installation_test.go` | T1 |
| `internal/cli/update.go`, `update_access.go`, `setup_adminlist_seed_test.go` | A1 |
| `internal/intake/gcp.go`, `server.go`, `server_test.go` | A2 |
| `internal/cli/init_images.go`, `init_images_test.go`, `internal/infra/tf/cover.go`, `cover_test.go` | I1 |
| `internal/cli/project_orchestrator.go`, `project_orchestrator_test.go`, `project_cmd.go`, `writers_table.go`, `testdata/writer_gaps.golden`, `website/content/cli-reference.md` | O1 |
| `internal/cli/project_policy_managed.go`, `project_policy_managed_test.go`, `plugin/skills/orchestrator/SKILL.md` | O2 |
| `internal/gitprov/bitbucket/refs.go`, `refs_test.go`, `internal/cli/context_ref.go`, `run_context_ref_test.go` | C1 |
| `docs/releases/v0.46.0.md` (shared with other 0.46.0 plans), `docs/gcp-live-checklist.md` | D1 |

No level holds two writers of one file. I1 fills the owner inside `init_images.go` (`pinBaseFirst`), not in `init_stages.go`, so it does not meet S1.

## Owner-run checks

- **Check 1530** (owner-run, on the release carrying S1, S2, B1, T1, A1, A2, I1; new sandbox projects, never `belong`):
  1. `fugaro setup --create-project <new-id> --billing-account <acct>` with billing linked. **FACT:** the installation applies with no IAM-API 403 (T1); the policy stage passes with no `budget.mode` drift (B1).
  2. On a second new project, interrupt the first apply (Ctrl-C during the installation step), then rerun the same command with no `--operator`/`--admin`. **FACT:** the rerun asks no wizard question, applies the installation with the first run's members, and `fugaro managed status --project <new-id>` says managed (S1, S2).
  3. `fugaro secrets set <name> --project <new-id>`. **FACT:** it stores the secret (A1).
  4. `fugaro update --project <new-id>`. **FACT:** no managed-gate `cover` refusal; the local config holds `image_source` (I1).
  - Restore: delete both sandbox projects.
- **Check 1531** (owner-run, on the release carrying C1): `fugaro run --repo <ws>/<caller> --context <ws>/<private-upstream>@<branch> --task-file brief.md` on a private Bitbucket repository, then the same with a tag. **FACT:** both launch, and `fugaro runs show <id> --json` names the 40-hex commit of that branch and of that tag. Restore: cancel both runs.

No agent runs any step of either.

## After-deploy steps

None beyond `fugaro update` (D1's `### For operators` line): it brings the intake's new wording with its image and fills a missing `image_source`.

## Considered and declined

- A `time_sleep` after the API enablement, or a module output for it (R3): `depends_on` on the module is what the siblings already use.
- An early `fugaro_managed` label before the first apply (D4780): the resumed run's `markCreated` writes both marks.
- A new intake error code for the missing list (R4): the message changes, the code does not, so no CLI needs a release to read it.
- Admitting `refs/branches/<ref>` and `refs/tags/<ref>` in the proxy (D4787).
- A `baseOwner` fallback to the default owner (D4783): the owner is recorded before the gate instead, so the gate's rule is unchanged.
