# Implementation plan: follow-ups from the 0.45.0 batch

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. The orchestrator-grant item is job-launch-grant's (R17) and has only a pointer task (M6). Answers that shaped the plan:
- D4680 (not the recommendation): every grade item is planned here and waits for grade-engines to land on `main` (G1–G5).
- D4681: G1 joins the 0.45.0 gate.
- D4682: the rebase push gets a rebase-aware read-only guard; this amends cloud-skills-plugins F20 (K1).
- D4683 (not the recommendation), D4693, D4694: a non-file or undecodable `fugaro.yaml` at the start commit refuses the push; an unreadable start commit stops the run at bootstrap (K4).
- D4684: a mismatched LFS cache entry is deleted on the generation read (K5).
- D4685: a plain `project policy publish` refuses while grades remain (G2).
- D4686: `engines set --strength` copies a node-only engine into the file (G3).
- D4687: the base pin the first apply deployed is recorded right then (P2).
- D4688: scheme-less redaction covers `user:pass@` only (M1).
- D4689: `update` writes the split when it finds a pre-split file (O3).
- D4690: `update --config-only` and adopt read the outputs with no `prepare` (M3).
- D4691: the grade migration lines go into `warnings` (G5).
- D4692: the staged `console-unit-nightly.yml` is dropped (M5).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal: a URL with userinfo in a test uses an obvious placeholder (`u:p@`).
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name. A message on `internal/cli/testdata/laconic_allowlist.txt` that a task shortens leaves the list in the same commit.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, a new dependency. **Never:** a `.github/workflows` edit (M5 stages a snippet), a live cloud action by an agent, a credential value in a log, message or test, or a confirmation prompt.
- grade-engines lands before the 0.45.0 cut and also touches `init.go`, `init_stages.go`, `projectcfg_publish.go`, `config/layer.go`, `localcfg`'s config files and `yamledit`: O1–O4, M3 and P2 start after it lands, or rebase on it.
- A `grade-edges` task starts only once grade-engines is on `main`, and re-checks its finding there first; one already fixed closes with a note in the pull request.
- The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- No push of a coding run carries a read-only change the run did not restore, the rebase push included (K1's `TestRebasePushRestoresAReadonlyPathThePRNeverChanged`, `TestRebasePushRefusesAReadonlyPathBothSidesChanged`).
- The read-only guard never turns itself off without refusing (K4's `TestReadonlyGitlinkConfigRefusesThePush`, `TestReadonlyUndecodableConfigRefusesThePush`, `TestUnreadableStartStopsAtBootstrap`).
- A cache entry is deleted only at the generation the run read and found wrong (K5's `TestLFSCacheDeletesAMismatchedEntryAtItsGeneration`).
- One `fugaro update` migrates grades on a project with no node (G1's `TestUpdateFirstPublishMigratesGradesOnly`).
- A rebase never pushes an agent's edit to a read-only path (K1's `TestRebasePushRestoresAnAgentEditToAPROnlyPath`).
- A forged LFS pointer cannot make a run delete a good cache entry (K5's `TestLFSCacheForgedPointerSizeDeletesNothing`).
- No path publishes a node that silently loses grades (G2's `TestProjectPolicyPublishRefusesWhileGradesRemain`).
- The R3 local-key fence keeps a test that fails when it is removed, after yamledit accepts block-scalar tabs (O4).
- The local config never names a base pin other than the one the jobs run (P2's `TestImagesFailureAfterFirstApplyRecordsTheDeployedPin`).
- No `user:pass@` reaches the terminal or the command log, in any of the issue's shapes (M1, M2).

## Slices and tasks

### Slice K: `runner-guards`

#### K1: the rebase push is guarded
- Acceptance: before `verify.Run` in `rebaseStep`, the guard reads `readonly_paths` from the old head's and the new base's `fugaro.yaml` (the union) and checks every matching path changed in diff(`baseSHA`, new head) or in diff(fork, old head) (R0): a path the pull request never changed (fork..old head) is reset to `baseSHA`'s content; a path only the pull request changed must equal the old head's content, else it is restored to it; a path both the pull request and the base changed refuses the rebase push in one line naming the path. Restores are one commit. The globs are read per commit, not through `readonlyGlobs`' single cache, and a base `fugaro.yaml` that is not a regular file or does not decode refuses the rebase push as K4's start-commit case does. `head` is re-read after the restore, so the verified commit is the pushed one. `--write-readonly` still exempts. cloud-skills-plugins `reconciliation.md` F20 says the rebase push is guarded (D4682).
- Files: `internal/runner/rebase.go`, `internal/runner/readonly.go`, `internal/runner/rebase_test.go`, `docs/cloud-skills-plugins/reconciliation.md`.
- Tests: `TestRebasePushRestoresAReadonlyPathThePRNeverChanged`, `TestRebasePushRestoresAnAgentEditToAPROnlyPath`, `TestRebasePushReadsTheBasesNewReadonlyPaths`, `TestRebasePushRefusesAnUndecodableBaseConfig`, `TestRebasePushRefusesAReadonlyPathBothSidesChanged`, `TestRebasePushKeepsTheBasesReadonlyChange` (including a base change the agent reverted), `TestRebasePushWriteReadonlyExempts` (all new); `TestRecipeRebaseResolvesAndPushes`, `TestRecipeRebaseResolvesASecondConflict`.
- Command: `go test ./internal/runner -run 'TestRebasePush|TestRecipeRebase|TestReadonly' -count=1`
- Red step: `TestRebasePushRestoresAReadonlyPathThePRNeverChanged` fails today: the change is pushed.
- Depends on: none.
- Commit: `runner: the rebase push restores read-only paths against the new base (#6064)`
- Reviewer tier: opus with an independent review (a push guard).

#### K2: the restored-paths footer survives a resume
- Acceptance: `runstore.Record` gains `readonly_restored` (`[]string`, `omitempty`), written from `r.readonlyRestored`; `prepareResume` seeds `r.readonlyRestored` from the previous record, so a resumed run that opens the pull request carries `readonlyFooter`. `schemas/result.schema.json` gains the field. An ordinary follow-up does not inherit it (R1).
- Files: `internal/runstore/runstore.go`, `internal/runner/runner.go`, `internal/runner/session.go`, `schemas/result.schema.json`, `internal/runner/resume_test.go`.
- Tests: `TestResumeKeepsTheReadonlyFooter` (new); the schema tests.
- Command: `go test ./internal/runner ./internal/runstore ./schemas -run 'Resume|Readonly|Schema' -count=1`
- Red step: `TestResumeKeepsTheReadonlyFooter` fails today: the description has no footer.
- Depends on: none.
- Commit: `runner: a resumed run keeps the read-only footer (#6064)`
- Reviewer tier: standard.

#### K3: pin the fork-point read and the merge base's commit-graph guard
- Acceptance: a test fails when `sameAsABase` excuses a path whose fork-point read failed (made real by deleting the tree object only the merge base holds). A test fails when `-c core.commitGraph=false` is removed from `MergeBase` (`forgeCommitGraph` grows to forge parents). U1: a test shows whether `TreeEntry` reads a forged tree through an agent-written commit-graph; if it does, `TreeEntry` gains the same flag and the test pins it.
- Files: `internal/runner/readonly_internal_test.go`, `internal/gitops/changedpaths_test.go`, `internal/gitops/gitops.go` (only if U1 holds).
- Tests: `TestReadonlyForkPointReadFailureExcusesNothing`, `TestMergeBaseIgnoresCommitGraph`, `TestTreeEntryIgnoresCommitGraph` (all new).
- Command: `go test ./internal/runner -run TestReadonly -count=1 && go test ./internal/gitops -run 'TestMergeBase|TestTreeEntry' -count=1`
- Red step: each test fails with its guard removed (the mutation check, reverted).
- Depends on: none.
- Commit: `gitops: pin the merge base and tree reads against a forged commit-graph (#6064)`
- Reviewer tier: opus with an independent review (the push guard's inputs).

#### K4: the read-only guard fails closed on its edges
- Acceptance: a `fugaro.yaml` at the start commit that is not a regular file (gitlink, tree, symlink) or does not decode refuses the push in one line naming the path and what to fix; the result is cached so the line prints once (D4683, D4694). When `CommitOf` fails for a coding run the guard would cover (not review, evaluate, `--write-readonly` or no-repository), the run stops at bootstrap, before the agent, in one line saying the start commit could not be read (D4693). The test reaches that branch through a start-commit reader the run takes as a field (the seam), faked to fail.
- Files: `internal/runner/readonly.go`, `internal/runner/runner.go`, `internal/runner/readonly_internal_test.go`.
- Tests: `TestReadonlyGitlinkConfigRefusesThePush`, `TestReadonlySymlinkConfigRefusesThePush`, `TestReadonlyUndecodableConfigRefusesThePush`, `TestUnreadableStartStopsAtBootstrap` (all new); `TestReadonlyGlobsReadFailureFailsClosed`, `TestReadonlyGlobsNoConfig`.
- Command: `go test ./internal/runner -run 'TestReadonly|TestUnreadableStart' -count=1`
- Red step: `TestUnreadableStartStopsAtBootstrap` fails today: the run goes on and pushes unguarded.
- Depends on: K1 (`readonly.go`), K2 (`runner.go`), K3 (`readonly_internal_test.go`).
- Commit: `runner: the read-only guard refuses rather than switch itself off (#6064)`
- Reviewer tier: opus with an independent review (a push guard).

#### K5: the LFS cache drops a poisoned entry and streams
- Acceptance: a new `blobx` exact read hands back the generation it read; `GetFileExactly` and its callers are unchanged. On `ErrMismatch` only (R3a), `restoreLFS` deletes the entry with `DeleteIf` on that generation, and the create-only save refills it; a generation that moved is left alone (D4684). `ErrTooLarge` and a size-driven `ErrChanged` skip as today, so a forged pointer size cannot wipe a good entry. On a driver whose `DeleteIf` compares bytes, an object over `MaxReadBytes` is skipped. `lfsPointers` streams `cat-file --batch` through `StdoutPipe` and a `bufio.Reader`. `lfsCacheBound` becomes injectable for its test.
- Files: `internal/blobx/blobx.go`, `internal/blobx/blobx_test.go`, `internal/runner/lfscache.go`, `internal/runner/lfscache_test.go`.
- Tests: `TestGetFileExactlyReturnsTheGeneration` (new), `TestLFSCacheDeletesAMismatchedEntryAtItsGeneration`, `TestLFSCacheLeavesAMovedGeneration`, `TestLFSCacheForgedPointerSizeDeletesNothing`, `TestLFSGitWaitDelay`, `TestLFSCacheTimesOut`, `TestLFSPointerSizeBoundary` (all new); `TestLFSCacheSkipsPoisoned`, `TestLFSCacheSaveIsCreateOnly`.
- Command: `go test ./internal/blobx -run TestGetFileExactly -count=1 && go test ./internal/runner -run 'TestLFS' -count=1`
- Red step: `TestLFSCacheDeletesAMismatchedEntryAtItsGeneration` fails today: the entry stays.
- Depends on: none.
- Commit: `runner: a poisoned LFS cache entry is deleted at its generation (#6064)`
- Reviewer tier: opus with an independent review (shared cache writes on the run's token).

#### K6: the skills set refuses a bad `plugin.json` and a `fugaro` pin
- Acceptance: `Collect` refuses a `plugin.json` that is not a JSON object, in one line naming the plugin. `validateFiles` refuses plugin `fugaro`, so `ParseManifest`, `task.Spec.Validate` and the launch refuse; `project` stays allowed (R4).
- Files: `internal/skillset/publish.go`, `internal/skillset/publish_test.go`, `internal/skillset/skillset.go`, `internal/skillset/skillset_test.go`.
- Tests: `TestPublishRefusesANonObjectPluginJSON` (new), `TestSkillsPinRefusesUnsafePluginAndMode` (extended).
- Command: `go test ./internal/skillset ./internal/task -run 'TestPublish|TestSkillsPin|Pin' -count=1`
- Red step: `TestPublishRefusesANonObjectPluginJSON` fails today: the set publishes.
- Depends on: none.
- Commit: `skillset: refuse a non-object plugin.json and a pinned fugaro plugin (#6064)`
- Reviewer tier: opus with an independent review (plugin skills).

#### K7: review, artifact and evaluate runs skip the skills download
- Acceptance: `layOutSkills` lays the skills out exactly when a stage of the run gets `PluginDirs`, by the same predicate; coding, rebase, follow-up and resume runs lay them out as today; review, artifact and evaluate runs return at once (R4).
- Files: `internal/runner/skills.go`, `internal/runner/skills_test.go`.
- Tests: `TestReviewRunDoesNotLayOutSkills`, `TestArtifactRunDoesNotLayOutSkills`, `TestEvaluateRunDoesNotLayOutSkills`, `TestRebaseRunLaysOutSkills` (new); `TestRunnerLaysOut*`.
- Command: `go test ./internal/runner -run 'TestRunnerLaysOut|RunDoesNotLayOutSkills' -count=1`
- Red step: `TestReviewRunDoesNotLayOutSkills` fails today: the pin is downloaded.
- Depends on: none.
- Commit: `runner: only coding runs download the project's skills (#6064)`
- Reviewer tier: standard.

#### K8: the image smoke proves a plugin hook fires
- Acceptance: `images/smoke.sh` loads a temporary plugin with a `SessionStart` hook through `--plugin-dir` and checks the hook's marker file. If the hook cannot fire without a model credential, K8 says so in cloud-skills-plugins U1 and leaves the proof to Check 1430. Checks 1430 and 1431 gain summary-table rows in `docs/gcp-live-checklist.md` like 1432's (R5).
- Files: `images/smoke.sh`, `docs/gcp-live-checklist.md`.
- Tests: `TestBaseImageSmoke` (docker tag); the Docs tests.
- Command: `go test -tags docker ./images -run TestBaseImageSmoke -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the smoke fails with the hook's marker check pointed at a hook that does not write it.
- Depends on: none.
- Commit: `images: the smoke proves a --plugin-dir hook fires (#6064)`
- Reviewer tier: standard.
- Owner-run: Checks 1430, 1431 and 1432, as the checklist gives them.

### Slice G: `grade-edges` (after grade-engines lands)

#### G1: one update migrates grades on a project with no node (0.45.0 gate)
- Acceptance: the first publish also fires when grades migrated in this run (R7), so a file whose only node-only content is grades publishes the first node. `firstPolicyPublish` carries `grades` and `gradeWarns`, so `settleGrades` removes the grade blocks in the same update. `TestUpdatePublishesTheFirstPolicyNodeForTheCascadeAndTheGrades` is renamed to what its fixture holds (R9). `docs/releases/v0.45.0.md` (created if absent) says in one line to upgrade every machine that publishes before it publishes again, and not to use `--delete` for that refusal (R6).
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_migrate_test.go`, `docs/releases/v0.45.0.md`.
- Tests: `TestUpdateFirstPublishMigratesGradesOnly`, `TestUpdateFirstPublishWithNoGradesIsUnchanged` (new).
- Command: `go test ./internal/cli/ -run 'TestUpdateFirstPublish|TestUpdate.*Grade|TestUpdatePublishesTheFirstPolicyNode' -count=1`
- Red step: `TestUpdateFirstPublishMigratesGradesOnly` fails on grade-engines as landed: no node is published.
- Depends on: none in this plan. External: grade-engines on `main`.
- Commit: `update: one update migrates grades on a project with no node (#6064)`
- Reviewer tier: opus with an independent review (the policy node).

#### G2: a plain policy publish refuses while grades remain
- Acceptance: `fugaro project policy publish` refuses in one line naming `fugaro update` when the node or the files still hold `model_grades`; nothing is written. `--delete` is unaffected. `TestProjectPolicyPublishDropsTheModelGrades` becomes the refusal test (D4685, amending grade-engines D4577).
- Files: `internal/cli/project_cmd.go`, `internal/cli/project_policy_test.go`.
- Tests: `TestProjectPolicyPublishRefusesWhileGradesRemain` (renamed from `TestProjectPolicyPublishDropsTheModelGrades`).
- Command: `go test ./internal/cli/ -run 'TestProjectPolicyPublish' -count=1`
- Red step: the renamed test fails before the change: the grades are dropped.
- Depends on: none in this plan. External: grade-engines on `main`.
- Commit: `policy publish: refuse while grades wait for update (#6064)`
- Reviewer tier: opus with an independent review (the policy node).

#### G3: `--strength` works on a node-only engine
- Acceptance: when the engine is not in the layer file, `runEnginesSetStrength` reads the published engine and writes it whole into the file with the new strength; an engine on neither refuses as today (D4686).
- Files: `internal/cli/engines_set.go`, `internal/cli/engines_strength_test.go`.
- Tests: `TestEnginesSetStrengthCopiesANodeOnlyEngine`, `TestEnginesSetStrengthUnknownEngineRefuses` (new); `TestEnginesSetStrengthAloneKeepsTheCrafts`.
- Command: `go test ./internal/cli/ -run 'TestEnginesSetStrength' -count=1`
- Red step: `TestEnginesSetStrengthCopiesANodeOnlyEngine` fails today: "not in this file".
- Depends on: none in this plan. External: grade-engines on `main`.
- Commit: `engines set: --strength on an engine only the node holds (#6064)`
- Reviewer tier: standard.

#### G4: a layer file with grades says so, and update removes them
- Acceptance: `config.ParseProjectLayer` keeps the dropped flag on `ProjectLayer`; `internal/cli/layer_resolve.go` prints one warning naming `fugaro update` (R8). A converge test runs `update` over a layer file with grades and finds `defaults.model_grades` gone.
- Files: `internal/config/layer.go`, `internal/config/retired_grades_test.go`, `internal/cli/layer_resolve.go`, `internal/cli/update_grades_layer_test.go` (new).
- Tests: `TestLayerWithModelGradesSaysSo` (new), `TestUpdateRemovesGradesFromTheLayerFile` (new), `TestLayerWithModelGradesLoads`.
- Command: `go test ./internal/config/ -run 'TestLayerWithModelGrades' -count=1 && go test ./internal/cli/ -run 'TestUpdateRemovesGradesFromTheLayerFile' -count=1`
- Red step: `TestLayerWithModelGradesSaysSo` fails today: the load is silent.
- Depends on: none in this plan. External: grade-engines on `main`; one-project-file N1 (renames `ParseProjectLayer` and `LayerFile`).
- Commit: `config: a layer file that still holds grades says so (#6064)`
- Reviewer tier: standard.

#### G5: the grade migration lines reach `--json`
- Acceptance: the "not migrated", "strength taken" and "differs" lines go into `initResult.Warnings` as well as the screen, so `update --json` names the unmigrated grade's model (D4691).
- Files: `internal/cli/update_grades_migrate.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/update_grades_json_test.go` (new).
- Tests: `TestUpdateJSONNamesAnUnmigratedGradesModel` (new).
- Command: `go test ./internal/cli/ -run 'TestUpdateJSONNamesAnUnmigratedGrade|TestUpdate.*Grade' -count=1`
- Red step: the new test fails today: `warnings` is empty.
- Depends on: G1 (`init_policy_migrate.go`).
- Commit: `update: the grade migration's lines reach --json (#6064)`
- Reviewer tier: standard.

### Slice O: `project-file`

#### O1: the merge's refusals and notice name the right verb
- Acceptance: `mergeProject` returns its refusals with no verb; `publishProjectOnce` prefixes "nothing was published", `planRead` "nothing was pulled", and `planRead`'s `TrimPrefix` goes. On a pull, the R15 line reads "kept the published K; this machine's V was replaced" (R11).
- Files: `internal/cli/projectcfg_publish.go`, `internal/cli/config_status.go`, `internal/cli/projectcfg_merge_test.go`, `internal/cli/config_status_test.go`.
- Tests: `TestPullRefusalSaysNothingWasPulled`, `TestPullKeptPublishedValueSaysReplaced` (new); `TestFirstSharedValueTheirsWins`.
- Command: `go test ./internal/cli/ -run 'TestPull|TestFirstSharedValueTheirsWins|TestProjectConfigMerge' -count=1`
- Red step: `TestPullKeptPublishedValueSaysReplaced` fails today: "was not published".
- Depends on: none in this plan. External: one-project-file N1 (`config_status.go`).
- Commit: `config pull: say pulled, not published (#6064)`
- Reviewer tier: standard.

#### O2: the seam's comments state their limits
- Acceptance: `keepNeverWritten`, `recordProjectConfig`, `projectHalf`, `withoutTopLevel`, `localcfg.WriteConfigHalves` and `splitForWrite`'s comments say when the bytes are re-rendered (a derived key reinserted, a remover's fallback, `SplitLocal`'s `repo_claim_deployed_at` move, an unknown key); the project-file paragraph of the settings doc (`docs/repo-settings.md` after one-project-file N2) names the exception in one sentence (A1). Comments and doc only.
- Files: `internal/cli/projectcfg_publish.go`, `internal/localcfg/configfile.go`, `internal/localcfg/localfile.go`, `docs/repo-settings.md`.
- Tests: none new; the Docs tests.
- Command: `go build ./... && go test ./internal/cli/ -run Docs -count=1`
- Red step: none (comments).
- Depends on: O1 (`projectcfg_publish.go`), O4 (the comments state what O4 leaves). External: one-project-file N2 (the doc's new name).
- Commit: `localcfg: comments say when the project file is re-rendered (#6064)`
- Reviewer tier: standard.

#### O3: a real update with a skipped publish keeps local keys local
- Acceptance: `update` writes the split when it finds a file in the one-file shape, even when nothing else changes (D4689). A test runs `fugaro update` on the rig (publish `Skipped` by its fake endpoints) with local keys inline: afterwards no `localcfg.IsLocalKey` key is in the project file, they are in `LocalHalfPath`, and nothing was written to the bucket. An agent-session case (`AgentMarker`) does the same.
- Files: `internal/cli/init.go`, `internal/cli/update_one_file_test.go`.
- Tests: `TestUpdateSkippedPublishKeepsLocalKeysLocal`, `TestUpdateInAnAgentSessionKeepsLocalKeysLocal` (new); `TestUpdateConvergesToOneFile`.
- Command: `go test ./internal/cli/ -run 'TestUpdateConvergesToOneFile|TestUpdateSkippedPublish|TestUpdateInAnAgentSessionKeepsLocalKeys' -count=1`
- Red step: `TestUpdateSkippedPublishKeepsLocalKeysLocal` fails today: the keys stay inline.
- Depends on: M3 (`init.go`). External: one-project-file N1 (`init.go`).
- Commit: `update: split a one-file config even when nothing else changes (#6064)`
- Reviewer tier: opus with an independent review (the local-key fence).

#### O4: yamledit accepts a tab inside a block scalar
- Acceptance: `checkIndentationTabs` skips the content lines of a literal or folded block scalar past its content indent; a tab at a block scalar's own indentation is still refused (R12). The check agrees with `yaml.v3` on `|2`, `|+`, `>-` and a whitespace-only line holding a tab before the first content line, each pinned. The five fence tests of F21 get a trigger that still makes the line splice refuse (or test `renderedWithout` directly), and each still fails when the fence is removed (mutation-checked).
- Files: `internal/yamledit/inspect.go`, `internal/yamledit/yamledit_test.go`, `internal/cli/projectcfg_bytes_test.go`.
- Tests: `TestRefusals` (new cases), `TestTabInsideABlockScalarIsAccepted` (new); `TestLocalKeyFenceHoldsOnATabInABlockScalar` (renamed to its new trigger), `TestDerivedKeyCutNeverChangesAFoldedValue`, `TestDerivedKeyCutRefusesWhatNoRenderKeeps`, `TestPublishRefusesABucketDocumentNoCutKeeps`, `TestRecordRefusesAMergeNoCutKeeps`.
- Command: `go test ./internal/yamledit/ -count=1 && go test ./internal/cli/ -run 'TestLocalKeyFence|TestDerivedKeyCut|TestPublishRefusesABucketDocument|TestRecordRefusesAMerge|TestSettingsSet' -count=1`
- Red step: `TestTabInsideABlockScalarIsAccepted` fails today: `ReasonTabIndentation`.
- Depends on: none.
- Commit: `yamledit: a tab inside a block scalar is content (#6064)`
- Reviewer tier: opus with an independent review (the R3 fence's tests).

### Slice P: `update-pin`

#### P1: `fillAudienceFirst`'s guards are tested
- Acceptance: `TestFillAudienceFirstKeepsItsGuards` drives an agent session, plan-only and a declined Firebase step (tfvars unchanged, `audienceFirst` false each) and a positive control that writes the URL. `managed_test.go`'s `"init_stages.go fillAudienceFirst"` moves from `outsideAgentSites` to `propertyAgentSites` with the test's name (R13).
- Files: `internal/cli/update_one_plan_test.go`, `internal/cli/managed_test.go`.
- Tests: `TestFillAudienceFirstKeepsItsGuards` (new), `TestManaged*`.
- Command: `go test ./internal/cli/ -run 'TestFillAudienceFirstKeepsItsGuards|TestVersionChangePlansInstallationOnce|TestManaged' -count=1`
- Red step: each guard subtest fails with its guard removed (the mutation check, reverted).
- Depends on: none.
- Commit: `update: pin fillAudienceFirst's guards (#6064)`
- Reviewer tier: standard.

#### P2: the deployed base pin is recorded at once
- Acceptance: when `pinBaseFirst` returns ok, the installation stage installs with `next`, and sets `e.lc = next` only once that install returned with no error and no stop (with `ImageSource` as `record` sets it), so `writeConfig` records the pin and the repinned `ImageCatalog` the first apply deployed, before the images stage runs. The images stage's base item (`basePinItem`, read from `e.lc`) then shows no base change, and `record`'s "pointed elsewhere" and "newer" guards still hold. A "no" to the images stage no longer says "nothing was pinned" (D4687). U3 is settled by the test.
- Files: `internal/cli/init_stages.go`, `internal/cli/init_images.go`, `internal/cli/update_base_pin_test.go` (new).
- Tests: `TestImagesFailureAfterFirstApplyRecordsTheDeployedPin`, `TestImagesNoAfterFirstApplySaysThePinStands`, `TestFailedFirstApplyKeepsTheOldPinRecorded` (new); `TestBasePinFailureKeepsTheFirstApplyOnTheOldPin`, `TestPinBaseFirstKeepsItsGuards`, `TestVersionChangePlansInstallationOnce`.
- Command: `go test ./internal/cli/ -run 'TestImagesFailureAfterFirstApply|TestImagesNoAfterFirstApply|TestFailedFirstApply|TestBasePinFailure|TestPinBaseFirst|TestVersionChangePlansInstallationOnce' -count=1`
- Red step: `TestImagesFailureAfterFirstApplyRecordsTheDeployedPin` fails today: the config names the old pin.
- Depends on: none.
- Commit: `update: record the base pin the first apply deployed (#6064)`
- Reviewer tier: opus with an independent review (base-image trust).

### Slice M: `leaks-and-misc`

#### M1: redaction covers the issue's URL shapes
- Acceptance: `RedactURLIn` and `RedactURLsIn` redact a scheme-less `user:pass@host` (a `:` before the `@`, cut at the last `@` before the host, as `RedactURL` does, so `u:p@ss@h`, `u:pa/ss@h` and `u:p?x@h` leak nothing; an email or `git@host:path` stays, D4688, R14a), userinfo before a later `://`, and a quoted URL whose userinfo holds a space (`"https://u:p ss@h"`), each pinned. `redactArgv` redacts a `user:pass@` element anywhere in argv, a one-dash `-base-url=` included. A terminal test pairs a spaced `--base-url` with userinfo.
- Files: `internal/config/providers.go`, `internal/config/redact_url_fuzz_test.go`, `internal/cli/report_invocation_log.go`, `internal/cli/url_leaks_test.go`.
- Tests: `TestRedactURLNeverLeaksTheUserinfo` (new templates), `TestRedactArgvURLs` (new cases), `TestURLUserinfoNeverReachesTheTerminalOrTheLog` (new cases).
- Command: `go test ./internal/config/ -run 'TestRedactURL' -count=1 && go test ./internal/cli/ -run 'TestURLUserinfo|TestRedactArgvURLs' -count=1`
- Red step: the scheme-less case fails today: `u:p@h` passes through.
- Depends on: none.
- Commit: `redact: scheme-less userinfo, a later scheme and a spaced quoted URL (#6064)`
- Reviewer tier: opus with an independent review (credential leaks).

#### M2: the RTDB URL error carries no userinfo, and `review.go` names the routing table
- Acceptance: `rtdb.ValidateURL`'s error no longer carries the raw value, so neither it nor `localcfg`'s `budget.rtdb_url` line can print userinfo (A2, R14). `newReviewCmd`'s help, `reviewOptions`' comment and `checkReviewAccountState`'s refusal point at the routing table (`fugaro accounts`, pools), not `agent.oauth_token` (R15).
- Files: `internal/rtdb/client.go`, `internal/rtdb/client_test.go`, `internal/localcfg/localcfg_test.go`, `internal/cli/review.go`, `internal/cli/review_token_test.go`.
- Tests: `TestValidateURLErrorCarriesNoUserinfo`, `TestBudgetRTDBURLLineCarriesNoUserinfo`, `TestReviewHelpNamesTheRoutingTable` (new).
- Command: `go test ./internal/rtdb/ ./internal/localcfg/ -run 'URL' -count=1 && go test ./internal/cli/ -run 'TestReview' -count=1`
- Red step: `TestValidateURLErrorCarriesNoUserinfo` fails today: the raw value is in the error.
- Depends on: none.
- Commit: `cli: two URL error sites redact; review names the routing table (#6064)`
- Reviewer tier: opus with an independent review (credential leaks).

#### M3: `update --config-only` reads outputs and nothing else
- Acceptance: config-only and adopt get the installation outputs from backend init and output alone: they write the backend config `prepare` writes today and nothing else of it, so no tfvars write, no `refinedJobs`, no registry call, no history warning (D4690). Every other `readOutputs` caller is unchanged; U2 is settled by checking none relied on the refined write from these two modes.
- Files: `internal/cli/init.go`, `internal/cli/init_new_machine.go`, `internal/cli/init_config_only_test.go` (new).
- Tests: `TestConfigOnlyMakesNoRegistryCall`, `TestConfigOnlyWritesNoTfvars` (new); `TestInitConfigOnly*`, `TestAdoptModeWritesConfigOnly`.
- Command: `go test ./internal/cli/ -run 'TestConfigOnly|TestInitConfigOnly|TestAdoptMode|TestForgetAndConfigOnly' -count=1`
- Red step: `TestConfigOnlyMakesNoRegistryCall` fails today: the history tag is read.
- Depends on: none in this plan. External: one-project-file N1 (`init.go`).
- Commit: `update --config-only: read the outputs, touch nothing else (#6064)`
- Reviewer tier: standard.

#### M4: two logs in one second both open
- Acceptance: on `EEXIST`, `OpenLog` moves the stamp one second forward and tries again, a few times, still `O_EXCL` and root-confined; the name format and every parser stay (R16).
- Files: `internal/report/logsink.go`, `internal/report/logsink_test.go`.
- Tests: `TestOpenLogTwiceInOneSecondKeepsBoth` (new); `TestOpenLog*`.
- Command: `go test ./internal/report/ ./internal/cmdlog/ -count=1`
- Red step: the new test fails today: the second open keeps no log.
- Depends on: none.
- Commit: `report: a second log in the same second takes the next one (#6064)`
- Reviewer tier: standard.

#### M5: console unit tests in `ci.yml`, staged
- Acceptance: `ciselect.Output` gains `Console`, true when a changed path is under `console/` or `internal/cli/`, or on a full run (raw paths, not the Go graph). `docs/pending-workflows/ci-console-unit.yml.snippet` (new) adds a `console=` output to `select` and an `ubuntu-latest` `console-unit` job (`npm ci --ignore-scripts`, `npm run test:unit`, `contents: read`), not named in `scripts/release-gate.sh`; its README section says what to copy.
- Files: `internal/ciselect/select.go`, `internal/ciselect/select_test.go`, `docs/pending-workflows/ci-console-unit.yml.snippet` (new), `docs/pending-workflows/README.md`.
- Tests: `TestSelectConsoleFromRawPaths` (new); the Docs tests that read `docs/pending-workflows`.
- Command: `go test ./internal/ciselect/ -count=1 && go test ./internal/cli/ -run 'Docs|TestConsoleTestsWorkflow' -count=1`
- Red step: `TestSelectConsoleFromRawPaths` fails today: no `Console` output.
- Depends on: none.
- Commit: `ci-select: a console output, and the ci.yml job staged (#6064)`
- Reviewer tier: opus with an independent review (a CI file).
- Owner-run: copy `docs/pending-workflows/ci-console-unit.yml.snippet` into `.github/workflows/ci.yml` as its README section says, then `gh workflow run ci --ref main`.

#### M7: the staged console nightly goes
- Acceptance: `docs/pending-workflows/console-unit-nightly.yml` and its README section go (D4692); `website/README.md`'s count and list of pending workflows, `website/test/readme.mjs` and `internal/cli/docs_desktop_console_test.go` follow.
- Files: `docs/pending-workflows/console-unit-nightly.yml` (deleted), `docs/pending-workflows/README.md`, `website/README.md`, `website/test/readme.mjs`, `internal/cli/docs_desktop_console_test.go`.
- Tests: `TestConsoleTestsWorkflowIsStagedAndPinned`, the website README test.
- Command: `go test ./internal/cli/ -run 'Docs|TestConsoleTestsWorkflow' -count=1 && (cd website && npm run check)`
- Red step: none (a removal; the pins move with it).
- Depends on: M5 (`docs/pending-workflows/README.md`).
- Commit: `pending-workflows: drop the console nightly; ci.yml runs the suite (#6064)`
- Reviewer tier: opus with an independent review (a CI file).

#### M6: the orchestrator grant points at job-launch-grant
- Acceptance: `docs/doctor-output/reconciliation.md` U1 gains one line: settled by #6005, the rest owned by job-launch-grant UP1 and DR2 (R17).
- Files: `docs/doctor-output/reconciliation.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (a doc line).
- Depends on: none.
- Commit: `docs(doctor-output): the orchestrator grant is job-launch-grant's (#6064)`
- Reviewer tier: standard.

## Parallel execution

Edges kept (each has its reason in the graph):
- K4 needs K1: one file, `internal/runner/readonly.go`.
- K4 needs K2: one file, `internal/runner/runner.go`.
- K4 needs K3: one file, `internal/runner/readonly_internal_test.go`.
- O2 needs O1: one file, `internal/cli/projectcfg_publish.go`.
- O2 needs O4: the comments state the re-render paths O4 leaves.
- O3 needs M3: one file, `internal/cli/init.go`.
- G5 needs G1: one file, `internal/cli/init_policy_migrate.go`.
- M7 needs M5: one file, `docs/pending-workflows/README.md`.
- G1–G4 wait for grade-engines on `main` (external, D4680).
- O1, O3, M3 and G4 wait for one-project-file N1, and O2 for N2 (external: both rename what these tasks touch; both are in the 0.45.0 gate).

Levels: **1** K1, K2, K3, K5, K6, K7, K8, O1, O4, P1, P2, M1, M2, M3, M4, M5, M6 (17; O1 and M3 also wait for one-project-file N1). **2** K4, O2, O3, M7. After grade-engines lands: **1** G1, G2, G3, G4; **2** G5. That is 26 tasks. Inside this plan the critical path is two levels (K1 then K4, O1/O4 then O2, M3 then O3); the longest wait is external: grade-engines, then G1, then G5. G1 is in the 0.45.0 gate (D4681): it lands after grade-engines and before the cut.

`fugaro plan graph` reads the graph with no refusal: two levels, critical path G1 then G5, bottleneck G1. Edges broken: none. Every kept edge is a shared file or a document of what another task leaves, not an interface, so a contract would let no pair run side by side. Contract changes anticipated: none.

If all 26 are launched, that is 26 runs. Fourteen are opus-reviewed: K1, K3, K4, K5, K6, G1, G2, O3, O4, P2, M1, M2, M5, M7.

### Shared files

| File | Writer |
| --- | --- |
| `internal/runner/rebase.go`, `rebase_test.go`, `docs/cloud-skills-plugins/reconciliation.md` | K1 |
| `internal/runner/readonly.go` | K1, then K4 |
| `internal/runner/readonly_internal_test.go` | K3, then K4 |
| `internal/gitops/changedpaths_test.go`, `gitops.go` | K3 |
| `internal/runner/runner.go` | K2, then K4 |
| `internal/runstore/runstore.go`, `internal/runner/session.go`, `resume_test.go`, `schemas/result.schema.json` | K2 |
| `internal/blobx/blobx.go`, `blobx_test.go`, `internal/runner/lfscache.go`, `lfscache_test.go` | K5 |
| `internal/skillset/publish.go`, `publish_test.go`, `skillset.go`, `skillset_test.go` | K6 |
| `internal/runner/skills.go`, `skills_test.go` | K7 |
| `images/smoke.sh`, `docs/gcp-live-checklist.md` | K8 |
| `internal/cli/init_policy_migrate.go` | G1, then G5 |
| `internal/cli/init_policy_migrate_test.go`, `docs/releases/v0.45.0.md` | G1 |
| `internal/cli/project_cmd.go`, `project_policy_test.go` | G2 |
| `internal/cli/engines_set.go`, `engines_strength_test.go` | G3 |
| `internal/config/layer.go`, `retired_grades_test.go`, `internal/cli/layer_resolve.go`, `update_grades_layer_test.go` | G4 |
| `internal/cli/update_grades_migrate.go`, `update_grades_json_test.go` | G5 |
| `internal/cli/projectcfg_publish.go` | O1, then O2 |
| `internal/cli/config_status.go`, `projectcfg_merge_test.go`, `config_status_test.go` | O1 |
| `internal/localcfg/configfile.go`, `localfile.go`, `docs/repo-settings.md` | O2 |
| `internal/cli/init.go` | M3, then O3 |
| `internal/cli/update_one_file_test.go` | O3 |
| `internal/yamledit/inspect.go`, `yamledit_test.go`, `internal/cli/projectcfg_bytes_test.go` | O4 |
| `internal/cli/update_one_plan_test.go`, `managed_test.go` | P1 |
| `internal/cli/init_stages.go`, `init_images.go`, `update_base_pin_test.go` | P2 |
| `internal/config/providers.go`, `redact_url_fuzz_test.go`, `internal/cli/report_invocation_log.go`, `url_leaks_test.go` | M1 |
| `internal/rtdb/client.go`, `client_test.go`, `internal/localcfg/localcfg_test.go`, `internal/cli/review.go`, `review_token_test.go` | M2 |
| `internal/cli/init_new_machine.go`, `init_config_only_test.go` | M3 |
| `internal/report/logsink.go`, `logsink_test.go` | M4 |
| `internal/ciselect/select.go`, `select_test.go`, `docs/pending-workflows/ci-console-unit.yml.snippet` | M5 |
| `docs/pending-workflows/README.md` | M5, then M7 |
| `docs/pending-workflows/console-unit-nightly.yml`, `website/README.md`, `website/test/readme.mjs`, `internal/cli/docs_desktop_console_test.go` | M7 |
| `docs/doctor-output/reconciliation.md` | M6 |


## Checks

None taken: the block 1480–1489 is reserved and unused. K8 adds summary rows for the existing Checks 1430 and 1431.

## Owner-run

- Checks 1430, 1431 and 1432 (K8), as `docs/gcp-live-checklist.md` gives them.
- Copy M5's snippet into `.github/workflows/ci.yml`.

## After deploy

- G1: the 0.45.0 notes carry the line that every publishing machine upgrades before it publishes again (R6). No other task needs an operator step: `fugaro update` stays the whole upgrade.

## Considered and declined

- Fixing grade item 1 on the grade-engines branch (the recommendation for D4680): the owner put it here, gated instead (D4681).
- A node version bump for `strength` (F13): ruled out by "a writer never judges a reader's release".
- A first publish for a file-only engine catalog with no grades (R7, narrowed in review): not this issue's item; a follow-up if wanted.
- A structured `unmigrated_grades` field (D4691): the existing `warnings` carries it.
- Restoring a rolled-back pin or a third plan (D4687): records the deployed pin instead.
