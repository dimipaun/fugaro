# Project config publishing and update locking: implementation plan

**Status: plan only. Nothing is implemented and no task is approved; each task needs the owner's
explicit go by name.** It builds [spec.md](spec.md) as amended by
[reconciliation.md](reconciliation.md), which wins where the two disagree.

The answers that shaped it (all 2026-12-12): the protocol covers the project layer and the shared
config, and the bucket is authoritative for the shared keys (D4090); the merge base is read by
generation from the versioned bucket, with no local base file (D4091); a key-level three-way merge,
conflicts write nothing (D4092); `settings set` keeps applying at once and `fugaro apply` is the
merging publish (D4093); the new commands live under `config` (D4094); `fugaro update` fails fast and
`--wait` waits (D4095, not the recommendation, amends D3465); every converging door takes the lease
(D4096); `fugaro project lease` and `break` (D4097); the Git mirror is built (D4098, not the
recommendation) and pushes through the credentials service (D4099); publish metadata with `--message`
(D4100). After the first review: the project document holds every key but the personal ones,
under a new object name (D4101, R13), and a sensitive key changed in the bucket meets no new gate
(D4102, not the recommendation).

## 1. Conventions every task follows

Point, don't restate: `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/credentials-service.md`
(GM2, GM3, GM5), `.claude/rules/terraform.md` (GM2, if U2 needs a grant),
`docs/no-prompt-policy/`, `docs/design/update-in-flight.md`.

- **Always.** Targeted tests, never a whole package (`internal/cli` takes about 25 minutes). Hermetic:
  `internal/gcpfake`, `t.TempDir()`, no network. A new or changed test file under `internal/cli`
  carries its `//fugaro:labels` (`docs/test-labels/map.json` opts the package in). A doc change runs
  `go test ./internal/cli/ -run Docs -count=1`. A command or flag a plugin skill names changes that
  skill in the same pull request (F20). A new field in a published or `--json` shape is added, never
  retyped. Messages a person reads stay under about 140 characters. A task that adds a command or a
  flag regenerates `scripts/live-checks/lib/fugaro-surface.tsv`
  (`go test ./scripts -run TestLiveCheckCLISurface -update-live-check-surface`) and runs
  `go test ./scripts -run TestLiveCheckCLISurface -count=1`; that file is generated, so two tasks of one
  level may both change it and a conflict in it is resolved by regenerating it, never by hand (F24).
- Before its pull request, a task also runs every existing test in its package that names a
  function it changes (`git grep -l <function> -- '*_test.go'`), not only the tests its Command lists;
  a test it must change joins its Files line.
- **Ask first.** A new dependency (none is planned: the merge uses `gopkg.in/yaml.v3`, already
  required); a Terraform change beyond U2's one grant.
- **Never.** A confirmation step or a wait for input (`lease break` included, R5); a secret-shaped
  literal; a live cloud call from a test or an agent; an edit under `.github/workflows/`; a git
  credential read outside the credentials service (F17); a write by a read command (R9).

## 2. Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A publish never overwrites a generation it has not merged | M2 `TestLayerPublishMergesAMovedBucket`; M3 `TestSharedPublishIsConditional` |
| A conflict writes nothing, to the bucket or the working copy | M2 `TestLayerConflictWritesNothing`; M3 `TestSharedConflictWritesNothing` |
| Every key of `<project>.yaml` is classified, and personal keys are never published nor overwritten by a pull | M0 `TestEveryConfigKeyIsClassified`; M3 `TestPersonalKeysNeverLeaveTheMachine`; M4 `TestPullLeavesPersonalKeys` |
| A CLI of the release behind keeps reading what it read, and cannot delete the project document | M7 `TestLegacyCopyIsTheSharedProjection`; M3 `TestLegacyCopyIsNeverMergeInput` |
| A deletion and a cleared scalar reach the bucket | M3 `TestSharedDeletionPublishes` |
| An installation at the previous release converges with `fugaro update` alone | M3 `TestFirstPublishAdoptsWithTheUnionMerge`, `TestSecondPublishAfterAdoptionDeletesNothing`; M5 `TestUpdateConvergesTheReleaseBehind` |
| The update applies the generations it pinned, whatever is published mid-run | M5b `TestPublishDuringUpdateChangesNothingItApplies` |
| A dead holder's lease expires for a caller that does not wait, by the server's clock | UL1 `TestDeadLeaseExpiresWithoutWaiting`, `TestClientClockSkewDoesNotExpireALiveLease` |
| No converging door runs beside an update on another machine | UL2 `TestEveryConvergingDoorRefusesAHeldLease`; UL4 `TestEveryLockWorkdirsCallerTakesTheLease` |
| `lease break` asks nothing and is refused in an agent session | UL3 `TestLeaseBreakAsksNothing`, `TestLeaseBreakRefusedInAgentSession` |
| The mirror pushes only the bytes published at the named generation | GM2 `TestMirrorCommitsThePublishedBytes`, `TestMirrorRefusesAnUnpublishedGeneration` (a generation the object does not hold, or one of another object) |
| A mirror failure never fails the publish, and stays owed | GM4 `TestMirrorFailureLeavesThePublishAndOwesTheStep` |
| Console discovery is untouched | M6 `TestConfigListUnchangedByPublishing` |

## 3. Slices

1. **publish-merge** (M0, B1, M1, M2, M3, M7, M4, M5, M5b, M5c, M5d, M6): ships the merging publish of both
   documents, `config status|diff|pull`, and the update's pin. Useful alone.
2. **update-lease** (UL1, UL2, UL4, UL3): ships fail-fast, the lease on every converging door, and the lease
   commands. Useful alone, in parallel with slice 1.
3. **config-history** (CH1, CH2, CH3): metadata, history and rollback, after slice 1's integration.
4. **git-mirror** (GM1, GM2, GM3, GM4, GM5): the optional mirror. Every task is a security path.
5. **checks** (K1): the owner-run scripts for Checks 1180 and 1181.

## 4. Tasks

### M0: which keys are personal (tier small)
- Acceptance: `localcfg` holds one table naming every top-level key of `<project>.yaml` as `project` or `personal` (D4101): personal are `user`, `commit_name`, `commit_email`, `endpoints`, `bucket_url`, `registry`, `orchestrator_daemon`, `update_check`, `rigor_pending`, `layer_generation`, `policy_generation`, `project_config_generation`, and M0 decides and states in the table each of `setup_pending`, `personal_workspace_tokens`, `mailbox`, `binaries`, `locations`, `issues`, `secret_rotation_days`, `secret_expires`, `escalation`, `intake`, `mobile_allow`, `profiles` and every other key that may be one machine's; a derived key (recomputed from another) is named derived and is not published; `ProjectPart()` returns the config without the personal keys. A test fails for a `Config` field the table does not name (one direction: a row whose field a later task adds, such as `project_config_generation`, is allowed), so a later key must be classified, and for a project key whose type or comment says it holds a secret value (U4).
- Files: `internal/localcfg/projectkeys.go` (new), `internal/localcfg/projectkeys_test.go` (new).
- Interfaces: produces the table and `ProjectPart`; consumed by M3, M7.
- Tests: `TestEveryConfigKeyIsClassified`, `TestProjectPartDropsPersonalKeys`, `TestNoProjectKeyHoldsASecret`.
- Command: `go test ./internal/localcfg/ -run 'Classified|ProjectPart|HoldsASecret' -count=1`.
- Red step: `TestEveryConfigKeyIsClassified` fails to compile.
- Depends on: none.
- Commit: `localcfg: every config key is the project's or one person's (D4101)`.
- Reviewer tier: opus, independent review (a key wrongly marked project is published to every operator; O3: the owner reads the table).

### B1: reads by generation (tier small)
- Acceptance: `blobx.Bucket.ReadGeneration(ctx, key, gen)` reads a noncurrent version, reports a missing one as `ErrNotExist` and a backend with no generations (`file://`, `mem://`) as `ErrNoGenerations` (R17); `ListVersions(ctx, key)` lists generations newest first with their time and metadata. `gcpfake`'s GCS keeps noncurrent versions, moves an object's `updated` on a metadata patch, and sends a `Date` header from its own clock.
- Files: `internal/blobx/blobx.go`, `internal/blobx/generation_test.go` (new), `internal/gcpfake/gcs.go`, `internal/gcpfake/gcs_test.go`.
- Interfaces: produces `ReadGeneration`, `ListVersions` and the fake's behaviour; consumed by M2, M3, UL1, CH1, CH2.
- Tests: `TestReadGenerationReadsANoncurrentVersion`, `TestReadGenerationMissing`, `TestReadGenerationNoGenerations`, `TestListVersionsNewestFirst`, `TestFakePatchMovesUpdated`, `TestFakeSendsDate`.
- Command: `go test ./internal/blobx/ ./internal/gcpfake/ -run 'ReadGeneration|ListVersions|FakePatchMovesUpdated|FakeSendsDate' -count=1`.
- Red step: `TestReadGenerationReadsANoncurrentVersion` fails to compile.
- Depends on: none.
- Commit: `blobx: read an object at a generation; the fake keeps versions`.
- Reviewer tier: standard.

### M1: the key-level three-way merge (tier medium)
- Acceptance: `internal/configmerge` exports `Merge3(base, ours, theirs []byte) (Result, error)`, `Diff(base, ours []byte) ([]Change, error)`, `Result{Merged []byte; Conflicts []Conflict}`, `Conflict{Path []string; Base, Ours, Theirs string}`, `Side` and `Resolution{All Side; Keys map[string]Side}` with `Resolve(Result, Resolution) ([]byte, error)`. Over YAML mapping nodes: a key changed on one side takes that side; changed on both sides to the same value merges; to different values (including a delete against an edit) is a `Conflict` with all three values; a list is one value; the merged document keeps ours' comments and order and is valid YAML. Anchors, aliases and merge keys are refused, as `checkSharedNode` refuses them.
- Files: `internal/configmerge/configmerge.go` (new), `internal/configmerge/merge.go` (new), `internal/configmerge/merge_test.go` (new), `internal/configmerge/fuzz_test.go` (new).
- Interfaces: produces the functions and types above; consumed by M2, M3, M4, CH2.
- Tests: `TestDifferentKeysMerge`, `TestSameKeySameValueMerges`, `TestSameKeyDifferentValuesConflicts`, `TestDeleteAgainstEditConflicts`, `TestListIsOneValue`, `TestCommentsAndOrderKept`, `TestAliasesRefused`, `TestResolveOursAndTheirs`, `FuzzMerge3` (merging a document with itself is identity).
- Command: `go test ./internal/configmerge/ -run 'Merge|Merges|Conflicts|ListIsOne|Comments|Aliases|Resolve' -count=1 && go test ./internal/configmerge/ -run x -fuzz FuzzMerge3 -fuzztime 30s`.
- Red step: `TestDifferentKeysMerge` fails to compile.
- Depends on: none.
- Commit: `configmerge: the key-level three-way merge (D4092)`.
- Reviewer tier: standard.

### M2: the layer publish merges (tier large)
- Acceptance: `publishLayer` and the update's layer stage read the base at `layer_generation` (B1), merge when the bucket moved (`configmerge.Merge3`), write with `ReplaceIf` on the theirs generation, retry three times (R3), and on a conflict write nothing and print each key with base, ours and theirs, naming `--ours`/`--theirs`. A base the bucket no longer holds refuses naming `fugaro config pull` (D4091). `internal/cli/publish_flags.go` registers `--ours` and `--theirs` (bare: every conflict; `--ours=KEY`: one key, repeatable) on `fugaro apply` and `fugaro config publish`. D854's refuse-and-re-seed goes for the layer; the executable-key gate judges the merged result against the generation it replaces, so another operator's executable change never refuses this publish (R23). Its conflict and retry-exhausted messages keep the phrase "another publisher changed" the existing tests assert; on a backend with no generations (R17) the publish writes as today. The re-seed tests it recasts move from `newLayerRig`'s `file://` bucket onto the gcpfake GCS rig; on `file://` itself D854's re-seed stays.
- Files: `internal/cli/config_publish.go`, `internal/cli/init_layer_stage.go`, `internal/cli/apply.go`, `internal/cli/publish_flags.go` (new), `internal/cli/layer_merge_test.go` (new, labelled), `scripts/live-checks/lib/fugaro-surface.tsv` (regenerated), `internal/cli/init_layer_stage_test.go` (the re-seed tests become merge outcomes).
- Interfaces: consumes M1, B1; produces the merge flags.
- Tests: `TestLayerPublishMergesAMovedBucket`, `TestLayerConflictWritesNothing`, `TestLayerOursResolves`, `TestLayerRetriesThenRefuses`, `TestLayerBaseGoneRefuses`, `TestMergedExecutableChangeStillGated`.
- Command: `go test ./internal/cli/ -run 'TestLayer(PublishMerges|Conflict|Ours|Retries|BaseGone)|TestMergedExecutable|TestPublishRefusesConcurrentPublisher|TestUpdateLayerStageRefusesWhenTheGenerationMovedSinceTheSeed|TestSettingsSetManagedRefusesAStaleLayerByTheGate|TestUpdateLayerStageRefusesWhenThePublishedGenerationIsNewer|TestUpdateLayerStageVerifiesTheReseedItWrote' -count=1`.
- Red step: `TestLayerPublishMergesAMovedBucket` fails: today the stale file is refused.
- Depends on: M1 (the merge), B1 (reads the base by generation).
- Commit: `config publish: the layer merges a moved bucket (D4091, D4092)`.
- Reviewer tier: opus, independent review (the layer carries executable keys).

### M3: the project document publishes by merge (tier large)
- Acceptance: `fugaro/project-config.yaml` (R13) holds `ProjectPart()` of `<project>.yaml`, recorded by `project_config_generation` (R1). A publish reads the base at that generation, merges ours against theirs, writes with `ReplaceIf`, retries three times (R3), writes the merged project keys back into `<project>.yaml` through `yamledit` and never a personal key (R2). A deletion and a cleared scalar publish. The first publish adopts as R7 says, writing the result back. The document carries `<project>.yaml`'s `version`; its read is `localcfg.Parse`, `checkSharedNode`'s shape checks and every value check of `ParseShared` (R13: the six anchors and the `base_images`, `batch` and `budget.firebase_project` bindings), dropping only `sharedForbidden`, `base_branch`, `repos.*.base_branch` and `repos.*.claude_accounts`; unknown top-level keys are split off before `Parse` and carried through the merge (R13); it is never published from an agent session, by any path (R10, D4103): the marker check lives in `publishProjectConfig` itself, computed there with `stdinIsTerminal(os.Stdin)` so no caller changes (R10); a merge equal to theirs writes nothing (R27); `backends opt-out` skips it with one line and `update --publish-config` refuses with one line and a non-zero exit, and the `managed_test.go` row and the `docs/ground-rules/agent-flags.md` row for `--publish-config` change with them; M3 offers a publish conditional on a given generation for M5b (R25); a document that fails it, or one over the size cap the task sets and tests, is never replaced: the publish refuses naming `fugaro config rollback`. The document publishes inside the existing `policy` step, before the node (R14): a settings write already owes it, so no new step; the converge's own publish reaches it through `publishSharedWarn`, and the batch opt-in through `publishSharedOptIn` (R24). A non-default runs bucket publishes no document, as today.
- Files: `internal/cli/projectcfg_publish.go` (new), `internal/localcfg/localcfg.go`, `internal/cli/sharedcfg.go` (`publishSharedWarn` and `publishSharedOptIn` call it; the agent skip is in `publishProjectConfig`, R10, and covers the legacy copy M7 writes), `internal/cli/init_policy_publish.go` (the policy step publishes it first), `internal/cli/projectcfg_merge_test.go` (new, labelled), `internal/cli/managed_test.go` and `docs/ground-rules/agent-flags.md` (one row each). `init.go` and `backends.go` are not touched: the skip lives in the two `sharedcfg.go` functions they call.
- Interfaces: consumes M0, M1, B1; produces `localcfg.Config.ProjectConfigGeneration`, and `publishProjectConfig`.
- Tests: `TestProjectConfigPublishIsConditional`, `TestProjectConfigConflictWritesNothing`, `TestProjectConfigDeletionPublishes`, `TestPersonalKeysNeverLeaveTheMachine`, `TestFirstPublishAdoptsWithTheUnionMerge`, `TestSecondPublishAfterAdoptionDeletesNothing`, `TestAdoptionRaceTheirsWinsAndKeepsABackup`, `TestARefusedDocumentIsNeverReplaced`, `TestLegacyCopyIsNeverMergeInput`, `TestBatchOptInMergesAsAKey`, `TestPolicyStepPublishesTheDocumentFirst`, `TestCustomRunsBucketPublishesNoDocument`, `TestProjectDocumentKeepsEveryAnchorCheck` (feeds `ParseShared`'s refusal fixtures to the new read), `TestBatchOptInReachesTheDocument`, `TestTerraformBlockAndMembersRoundTrip`, `TestUnknownKeyIsCarriedThrough`, `TestProjectConfigNeverPublishedFromAnAgentSession` (`update --publish-config`, `backends opt-out`, `backends use`, the `policy` step of `apply` and of a managed `update`), `TestOwnersIDETerminalIsNotAnAgent`, `TestMergeEqualToTheirsWritesNothing`.
- Command: `go test ./internal/cli/ -run 'TestProjectConfig|TestPersonalKeys|TestFirstPublishAdopts|TestSecondPublishAfterAdoption|TestAdoptionRace|TestARefusedDocument|TestLegacyCopyIsNever|TestBatchOptIn|TestPolicyStepPublishesTheDocumentFirst|TestCustomRunsBucket|TestProjectDocumentKeepsEveryAnchorCheck|TestBatchOptInReaches|TestTerraformBlockAndMembers|TestUnknownKeyIsCarried|TestProjectConfigNeverPublishedFromAnAgent|TestOwnersIDETerminalIsNotAnAgent|TestMergeEqualToTheirsWritesNothing' -count=1 && go test ./internal/localcfg/ -count=1`.
- Red step: `TestProjectConfigPublishIsConditional` fails: there is no such object.
- Depends on: M0 (the personal keys), M1 (the merge), B1 (reads the base by generation).
- Commit: `project config: one bucket-authoritative document, published by merge (D4101, D4092)`.
- Reviewer tier: opus, independent review (the document carries the budget block, routes and credential names).
- After deploy: `### For operators` in the release notes: run `fugaro update`.

### M7: the legacy shared copy follows the document (tier medium)
- Acceptance: every publish of the project document also writes `fugaro/config.yaml` as `Shared()` of `<project>.yaml` after the merge is written back, unconditionally as today, keeping `MergeSharedOptIn`'s rule for the batch opt-in so a withdrawal by a teammate on the release behind survives (R26), so a CLI of the release behind reads what it read (R13, O1). A teammate with no local config bootstraps from `fugaro/project-config.yaml` when it exists, and from the legacy copy when it does not (`fetchSharedConfig`, `selectProject`'s shared path). `publishSharedValue`'s union merge is no longer called by the new CLI after adoption.
- Files: `internal/cli/sharedcfg.go`, `internal/cli/project.go`, `internal/cli/sharedcfg_legacy_test.go` (new, labelled).
- Interfaces: consumes M0, M3.
- Tests: `TestLegacyCopyIsTheSharedProjection`, `TestBootstrapReadsTheProjectDocument`, `TestBootstrapFallsBackToTheLegacyCopy`, `TestOlderReaderAcceptsTheLegacyCopy`, `TestLegacyWithdrawalSurvivesANewPublish`.
- Command: `go test ./internal/cli/ -run 'TestLegacyCopy|TestBootstrapReads|TestBootstrapFallsBack|TestOlderReaderAcceptsTheLegacyCopy|TestLegacyWithdrawalSurvives' -count=1`.
- Red step: `TestBootstrapReadsTheProjectDocument` fails: bootstrap reads only the legacy copy.
- Depends on: M0 (the project keys), M3 (the document it follows).
- Commit: `shared config: the legacy copy follows the project document for one release (R13)`.
- Reviewer tier: opus, independent review.

### M4: `config status`, `config diff` and `config pull` (tier medium)
- Acceptance: `fugaro config status [--json]` prints, per document, whether the working copy has unpublished changes (against the base), whether the bucket moved (one metadata read), and the owed steps (`apply --status`'s list). `config diff [--document layer|project]` prints the key-level changes against the base. `config pull [--ours|--theirs]` merges the published document into the working copy, writes nothing on a conflict, and records the new base. Reads run in an agent session; `pull` writes only this machine's files (R10). One end-to-end test drives two machines (two config homes, one fake bucket): different keys in both documents both land in either order; the same key changed both ways leaves the second refused and nothing written; three `settings set --no-apply` and one `fugaro apply` make one new generation of each document.
- Files: `internal/cli/config_status.go` (new), `internal/cli/configcmd.go`, `internal/cli/config_status_test.go` (new, labelled), `internal/cli/config_merge_end_to_end_test.go` (new, labelled), `scripts/live-checks/lib/fugaro-surface.tsv` (regenerated).
- Interfaces: consumes M1, M2, M3, B1; its pull uses M0's personal keys.
- Tests: `TestStatusShowsUnpublishedAndMoved`, `TestDiffIsKeyLevel`, `TestPullMergesIntoTheWorkingCopy`, `TestPullConflictLeavesTheWorkingCopy`, `TestPullLeavesPersonalKeys`, `TestStatusWritesNothing`, `TestTwoMachinesDifferentKeysBothLand`, `TestTwoMachinesSameKeySecondRefused`, `TestThreeSetsOneGeneration`.
- Command: `go test ./internal/cli/ -run 'TestStatusShowsUnpublished|TestStatusWritesNothing|TestDiffIsKeyLevel|TestPull|TestTwoMachines|TestThreeSetsOneGeneration' -count=1`.
- Red step: `TestStatusShowsUnpublishedAndMoved` fails: no command.
- Depends on: M2, M3 (pull and the end-to-end test run both merge paths).
- Commit: `config: status, diff and pull (D4094)`.
- Reviewer tier: standard.

### M5: the update pins what it reads (tier medium)
- Acceptance: at its plan, `fugaro update` reads both documents once, merges this machine's changes through the publish path, records both generations with `UpdateLease.Pin` (with no lease, names them in the summary only, R19; in an agent session it applies the published bytes and names any unpublished project keys as left for the owner's terminal, R10), and names them in its summary (R6). A conflict refuses at the plan, before any stage, naming `fugaro config pull`. A document of a newer version is applied at the last pulled generation, in one line naming `brew upgrade` (R21). In an agent session, every converge (not only `update`) loads the project keys of the last pulled generation and this machine's personal keys, so no stage applies an unpublished project key (D4105); the view (the bucket's current generation of the document, never the agent's own record, R28) goes in at `initRun.setProject`, which keeps its signature, reads with `r.cmd.Context()` and holds a failed read on `r` for `lockTheDoor` and `runStages` to refuse in one line (every converge door calls it before its engine; the readers it does not cover are M5c's and M5d's); `writeLocalConfig`, which every write of a whole engine `Config` goes through, writes in an agent session only the members the stage changed against the pulled view, onto the file's own bytes, and the three engine reloads (`writeConfig`, `recordBatchBlock`, `imagesStage.record`) keep the pulled view, so the agent's unpublished keys stay in the file for the owner (R28); the view is read from `gs://fugaro-runs-<gcp_project>`, never from the agent's `bucket_url` or `runs_bucket`, and that read decides alone: a document there is the view; none there means the file as today (a custom-bucket installation included); a failed read refuses in one line naming the owner's terminal; the read uses the storage client that honours `endpoints.storage` (R28); with no document in the default bucket (judged by the bucket, never by the record), an agent's converge reads the file as today and says in one line that the owner's own `fugaro update` creates the document. The converge's own mid-run publishes are conditional on the pin and move it forward; one that meets a moved bucket writes nothing, re-merges nothing and leaves `policy` owed in one line (R27). The update-in-flight page gains a row for the pin. The overlay changes `*lc` in place, since `apply` and the write publish keep using their own pointer after `setProject`. Rows added to `docs/design/update-in-flight.md` keep the line `docs_bitbucket_runbook_test.go` cites, or move the citation with them.
- Files: `internal/cli/init.go`, `internal/cli/update_summary.go`, `internal/cli/init_compute.go`, `internal/cli/init_images.go`, `internal/cli/init_layer_stage_test.go` and `internal/cli/update_converge_test.go` (their agent-session rigs move from `file://` to the gcpfake GCS at `gs://fugaro-runs-proj-1234`, as `initRig` does), `internal/cli/managed_test.go` (a case per new agent branch, `TestManagedEveryAgentSiteInInitHasACase`), `internal/cli/update_pin_test.go` (new, labelled), `docs/design/update-in-flight.md`.
- Interfaces: consumes M2, M3, UL1's `Pin`; produces the pinned bytes M5b's stages read.
- Tests: `TestUpdatePinsBothGenerations`, `TestUpdateConflictRefusesBeforeAnyStage`, `TestUpdateConvergesTheReleaseBehind`, `TestUpdateWithNoLeaseStillPins`, `TestAgentUpdateAppliesThePublishedDocument`, `TestNewerDocumentVersionKeepsTheLastPull`, `TestAgentUpdateWithNoDocumentYet`, `TestAgentConvergeAppliesTheLastPulledDocument`, `TestAgentConvergeKeepsUnpublishedKeysInTheFile`, `TestAgentStagesAfterARecordReadThePull`, `TestAgentRepoEnrolmentKeepsUnpublishedKeys`, `TestAgentConvergeWithNoRecordReadsTheBucket`, `TestAgentRecordNamingAnOlderGenerationIsIgnored`, `TestAgentNonDefaultBucketDoesNotReadTheFile`, `TestAgentUnreadableDefaultBucketRefuses`, `TestAgentCustomBucketInstallationReadsTheFile`, `TestMidRunPublishOnAMovedBucketWritesNothing`.
- Command: `go test ./internal/cli/ -run 'TestUpdatePins|TestUpdateConflictRefuses|TestUpdateConvergesTheReleaseBehind|TestUpdateWithNoLease|TestAgentUpdateApplies|TestNewerDocumentVersion|TestAgentUpdateWithNoDocumentYet|TestAgentConvergeAppliesTheLastPulled|TestAgentConvergeKeepsUnpublished|TestAgentStagesAfterARecord|TestAgentRepoEnrolmentKeeps|TestAgentConvergeWithNoRecord|TestAgentRecordNamingAnOlder|TestAgentNonDefaultBucket|TestAgentUnreadableDefaultBucket|TestAgentCustomBucketInstallation|TestUpdateWritesTheMinimalLayerFileInAnAgentsSession|TestUpdateInAnAgentSessionHoldsTheNodeAtItsVersion|TestMidRunPublishOnAMovedBucket|TestManagedEveryAgentSiteInInitHasACase|InFlight' -count=1`.
- Red step: `TestUpdatePinsBothGenerations` fails: nothing is pinned.
- Depends on: M2, M3 (the merge paths), M7 (the release-behind test reads the legacy copy), M4 (its refusal names `config pull`), UL1 (`Pin`), UL2 (one file, `init.go`).
- Commit: `update: pin the generations it applies (R6, R19, R21)`.
- Reviewer tier: standard.

### M5b: the update's stages read the pin (tier medium)
- Acceptance: the layer stage, the mid-run layer read in `update_layer_routing.go` and the policy stage use M5's pinned bytes, never a fresh read; the policy step publishes the project document only on the pinned generation, through M3's conditional publish, and leaves the step owed in one line when the bucket moved (R25). In an agent session the node is built from the last pulled document, and the agent's unpublished project keys are named in one line as waiting for the owner's `fugaro apply` (D4104); `fugaro project policy publish` in an agent session does the same. The update's mid-run publishes themselves are M5's (R27). A policy node that moves mid-run leaves the policy step owed with one line naming `fugaro apply`, and the update otherwise completes (R8); so does a pulled ceiling raise whose policy publish is refused (R20), and a pulled raise still meets the loosening check (F22). `project policy publish --delete` keeps its agent refusal ahead of the view read. `TestAgentMayEnrol` gains the storage endpoint inside the test, leaving the shared `newProjectFixture` alone.
- Files: `internal/cli/init_layer_stage.go`, `internal/cli/update_layer_routing.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go` (`project policy publish`), `internal/cli/managed_test.go` (its new agent branches), `internal/cli/update_pin_stages_test.go` (new, labelled), `internal/cli/project_enroll_test.go` (`TestAgentMayEnrol` adds the gcpfake GCS endpoint itself), `internal/cli/project_policy_managed_test.go` (`TestPolicyPublishUnbuildableGateAdmitsTheAgent` expects the one-line refusal).
- Interfaces: consumes M5's pinned bytes.
- Tests: `TestPublishDuringUpdateChangesNothingItApplies`, `TestLayerRoutingReadsThePin`, `TestPolicyMovedMidRunIsOwed`, `TestRefusedPulledRaiseLeavesOnlyPolicyOwed`, `TestPolicyStepPublishesOnlyThePinnedGeneration`, `TestAgentPolicyStepBuildsFromThePulledDocument`, `TestAgentPolicyPublishBuildsFromThePulledDocument`, `TestPlainUpdateLeavesNothingOwed`, `TestPulledCeilingRaiseMeetsTheLooseningCheck`.
- Command: `go test ./internal/cli/ -run 'TestPublishDuringUpdate|TestLayerRoutingReadsThePin|TestPolicyMovedMidRun|TestRefusedPulledRaise|TestPolicyStepPublishesOnlyThePinned|TestAgentPolicyStepBuilds|TestAgentPolicyPublishBuilds|TestPlainUpdateLeavesNothingOwed|TestManagedEveryAgentSiteInInitHasACase|TestPulledCeilingRaise|InFlight|TestAgentMayEnrol|TestPolicyPublishUnbuildableGateAdmitsTheAgent|TestAgentPolicyDeleteRefused' -count=1`.
- Red step: `TestPublishDuringUpdateChangesNothingItApplies` fails: the layer stage reads the bucket again.
- Depends on: M5 (the pin), GM1 (one file, `init_policy_publish.go`), UL3 (one file, `project_cmd.go`).
- Commit: `update: every stage applies the pinned generation (R8, R20)`.
- Reviewer tier: standard.

### M5c: the agent view's loader and the image refresh (tier medium)
- Acceptance: one loader reads `<project>.yaml` and, in an agent session with a published document, overlays its project keys through the same function M5 calls in `setProject` (R28); the image refresh's reload step and its door's preflight use it, so an image refresh run by an agent, as its own command or as a stage of `update`, applies no unpublished project key.
- Files: `internal/cli/agentview.go` (new), `internal/cli/image_refresh.go`, `internal/cli/image_refresh_steps.go`, `internal/cli/agentview_test.go` (new, labelled).
- Interfaces: consumes M5's pulled view; produces the loader M5d moves the other readers to.
- Tests: `TestAgentImageRefreshReadsThePull`, `TestAgentRefreshStageInsideUpdateReadsThePull`, `TestLoaderReadsTheFileWithNoDocument`.
- Command: `go test ./internal/cli/ -run 'TestAgentImageRefresh|TestAgentRefreshStage|TestLoaderReadsTheFile' -count=1`.
- Red step: `TestAgentImageRefreshReadsThePull` fails: the refresh reads the file.
- Depends on: M5 (the pulled view), UL4 (one file, `image_refresh.go`).
- Commit: `agent sessions: one loader for the pulled view; the image refresh uses it (D4105, R28)`.
- Reviewer tier: opus, independent review (an agent fence).

### M5d: every other reader goes through the loader (tier small)
- Acceptance: `convergeSharedEnrolments`' reload (a `localcfg.Parse`) and the repos removal's read-back use M5c's loader. A source test matches every call of `localcfg.Load`, `LoadProject`, `Select` and `Parse` in `internal/cli` outside the loader against an allowlist keyed by enclosing function, each with its reason class (R28: validates bytes before a write; re-reads to edit key by key, `optProjectIn` included; reads only personal keys, `optInMissing`; read-only report; feeds no converge; door selection that reaches `setProject` first; `policyConfigPath`), and refuses a `writeFileAtomic` or `writeFileAtomicGuarded` of a marshalled `Config` outside `writeLocalConfig` and its allowlist.
- Files: `internal/cli/update_repo_records.go`, `internal/cli/project_repos_rm.go`, `internal/cli/agentview_sources_test.go` (new, labelled).
- Interfaces: consumes M5c's loader.
- Tests: `TestEveryStageReadGoesThroughTheLoader`, `TestEveryConfigWriteIsAllowlisted`, `TestAgentEnrolmentReadsThePull`.
- Command: `go test ./internal/cli/ -run 'TestEveryStageReadGoesThroughTheLoader|TestEveryConfigWriteIsAllowlisted|TestAgentEnrolmentReadsThePull' -count=1`.
- Red step: `TestEveryStageReadGoesThroughTheLoader` fails: `convergeSharedEnrolments` and the repos removal read the file directly.
- Depends on: M5c (the loader).
- Commit: `agent sessions: every stage reads the published view (D4105, R28)`.
- Reviewer tier: standard.

### M6: publish-merge and history docs (tier small)
- Acceptance: `docs/project-layer.md` §7 and §8 describe the merging publish, the new `config` commands and the metadata; `docs/shared-config/spec.md` §1 and §13 say the project document (R13) supersedes the local-wins rule and the first two limits; the `working` skill names `config status` and `config pull`; a test pins that `config list --json` lists the same installations before and after a publish and a pull.
- Files: `docs/project-layer.md`, `docs/shared-config/spec.md`, `plugin/skills/working/SKILL.md`, `internal/cli/docs_project_config_publishing_test.go` (new, labelled).
- Tests: `TestDocsProjectConfigPublishing`, `TestConfigListUnchangedByPublishing`, and the plugin's skill tests.
- Command: `go test ./internal/cli/ -run 'Docs|TestConfigListUnchanged' -count=1 && go test ./plugin/... -count=1`.
- Red step: `TestDocsProjectConfigPublishing` fails until the sentences exist.
- Depends on: M4, M5b, M5c, M7, CH3 (documents them).
- Commit: `docs: publishing the project config`.
- Reviewer tier: opus (a plugin skill).

### UL1: the update fails fast, `--wait` waits (tier medium)
- Acceptance: `fugaro update` with the lease held refuses at once in one line naming the holder and `--wait`; `--wait` keeps today's wait (D4095, amends D3465). A caller that does not wait treats a lease as expired when its `updated` is more than five minutes behind the response's `Date` and takes it over by generation (R4). `UpdateLease.Pin` records the pinned generations (document to generation) as object metadata by a patch, like a renewal, so the generation never moves (R16). `--wait` is registered on `update` alone. The `update` skill and the update-in-flight row say so.
- Files: `internal/infra/updatelease.go`, `internal/infra/updatelease_test.go` (new), `internal/cli/init.go`, `internal/cli/update_lock_test.go`, `docs/design/update-in-flight.md`, `plugin/skills/update/SKILL.md`, `scripts/live-checks/lib/fugaro-surface.tsv` (regenerated).
- Interfaces: consumes B1's fake; produces the refusal, `--wait`, `Pin`.
- Tests: `TestSecondUpdateFailsFast`, `TestWaitFlagWaits`, `TestDeadLeaseExpiresWithoutWaiting`, `TestClientClockSkewDoesNotExpireALiveLease`, `TestPinIsAMetadataPatch`, `TestWaitIsOnlyOnUpdate`, and the existing `TestSecondUpdateWaitsThenSkips`, `TestOtherMachineWaitsOnLease`, `TestSkewedClockKeepsLiveLease`, `TestLeaseExpiresWithoutRenewal`, `TestWaitCappedRefuses` and `TestARenewalIsNotATakeover` moved under `--wait`.
- Command: `go test ./internal/infra/ -run 'Lease|Pin' -count=1 && go test ./internal/cli/ -run 'TestSecondUpdate|TestWaitFlagWaits|TestOtherMachineWaitsOnLease|TestLostLeaseStops|TestSkewedClock|TestWaitIsOnlyOnUpdate|TestLeaseExpires|TestWaitCapped|TestARenewal|InFlight' -count=1 && go test ./plugin/... -count=1`.
- Red step: `TestSecondUpdateFailsFast` fails: the update waits.
- Depends on: B1 (the fake's `updated` and `Date`).
- Commit: `update: fail fast on a held lease, --wait to wait (D4095)`.
- Reviewer tier: opus (a plugin skill).
- After deploy: `### For operators`: a script that runs `fugaro update` while another may run passes `--wait`.

### UL2: every door's lock takes the lease (tier medium)
- Acceptance: `holdUpdateLease` no longer returns early for doors other than `update`, so `initRun.lockTheDoor(ctx, lc)` takes the lease then the workdir locks for every door and refuses at once when the lease is held (R22); the loop-head call in `runStages` (`internal/cli/init.go`) takes it only when a stage off R14's allowlist will run; the doors in `init.go` (the repository door's call included), `apply` with an owed step that is not on R14's allowlist (the layer, the `policy` step, which publishes the project document) and the write publish use it; `apply` of allowlisted steps only, and every read, take none; a step not on the list takes the lease. A `settings set` whose steps meet a held lease saves the change and leaves the steps owed, in one line naming `fugaro apply` (R11). A publish while the lease is held says so in one line (R18). Agent sessions follow `holdUpdateLease`'s existing gate.
- Files: `internal/cli/init.go`, `internal/cli/apply.go`, `internal/cli/write_publish.go`, `internal/cli/converge_lease_test.go` (new, labelled), `internal/cli/update_lock_test.go` (the existing refusal tests it changes), `docs/design/update-in-flight.md`.
- Interfaces: consumes UL1; `lockTheDoor` for every door.
- Tests: `TestEveryConvergingDoorRefusesAHeldLease`, `TestPublishOnlyApplyTakesNoLease`, `TestSettingsSetDuringUpdateOwesTheSteps`, `TestUnknownStepTakesTheLease`, `TestConvergingDoorsUnderTheManagedGate`, `TestPublishDuringUpdateSaysSo`.
- Command: `go test ./internal/cli/ -run 'TestEveryConvergingDoor|TestPublishOnlyApply|TestSettingsSetDuringUpdate|TestUnknownStepTakesTheLease|TestConvergingDoorsUnderTheManagedGate|TestPublishDuringUpdateSaysSo|TestUpdateLeaseUnderTheManagedGate|TestOtherCommandsStillRefuse|TestTheWorkdirLockIsOnlyTheConverges|InFlight' -count=1`.
- Red step: `TestEveryConvergingDoorRefusesAHeldLease` fails for `apply`.
- Depends on: UL1 (one file, `init.go`, and its refusal), M3 (the publish R14's `policy` step runs), M2 (one file, `apply.go`).
- Commit: `converge: the doors take the lease (D4096)`.
- Reviewer tier: standard.

### UL4: the other converges take the lease (tier small)
- Acceptance: `chainApply`, the accounts converge and repos enrolment move to `lockTheDoor`, following R14's allowlist as `apply` does (a `chainApply` owing only publish steps takes no lease); `image refresh`, which takes no lock today, takes it at its command door only, never as a stage inside a run that holds the lease (F25); a source test refuses any `lockWorkdirs` call outside `lockRoots` (R22).
- Files: `internal/cli/chain.go`, `internal/cli/accounts_add_converge.go`, `internal/cli/project_enroll_converge.go`, `internal/cli/image_refresh.go`, `internal/cli/converge_lease_callers_test.go` (new, labelled).
- Interfaces: consumes UL2's `lockTheDoor`.
- Tests: `TestEveryLockWorkdirsCallerTakesTheLease`, `TestImageRefreshTakesTheLease`, `TestImageRefreshStageTakesNoSecondLease`, and the existing `TestTheAccountsConvergeTakesTheWorkdirLock`, `TestTheRepoDoorTakesTheWorkdirLock`.
- Command: `go test ./internal/cli/ -run 'TestEveryLockWorkdirsCaller|TestImageRefreshTakesTheLease|TestImageRefreshStageTakesNoSecondLease|TestTheAccountsConvergeTakesTheWorkdirLock|TestTheRepoDoorTakesTheWorkdirLock' -count=1`.
- Red step: `TestEveryLockWorkdirsCallerTakesTheLease` fails: three callers still call `lockWorkdirs`.
- Depends on: UL2 (the helper).
- Commit: `converge: every other door takes the lease (D4096, R22)`.
- Reviewer tier: standard.

### UL3: `fugaro project lease` and `break` (tier medium)
- Acceptance: `fugaro project lease [--json]` prints the holder's host, pid, command, age (by R4's clock) and pinned generations, or that none is held. `fugaro project lease break` deletes the lease by the generation it read, prints whom it removed, writes a `cmdlog` line, asks nothing, and is refused in a coding agent's session, managed or not (R5). The holder whose lease was broken stops at its next stage (D3478, unchanged).
- Files: `internal/infra/updatelease.go`, `internal/cli/project_lease.go` (new), `internal/cli/project_cmd.go`, `internal/cli/project_lease_test.go` (new, labelled), `scripts/live-checks/lib/fugaro-surface.tsv` (regenerated).
- Interfaces: consumes UL1's body.
- Tests: `TestLeaseShowsHolderAndPin`, `TestLeaseShowsNone`, `TestLeaseBreakAsksNothing`, `TestLeaseBreakRefusedInAgentSession`, `TestLeaseBreakByGeneration`, `TestBrokenHolderStops`.
- Command: `go test ./internal/cli/ -run 'TestLease|TestBrokenHolderStops' -count=1 && go test ./internal/infra/ -run Lease -count=1`.
- Red step: `TestLeaseShowsHolderAndPin` fails: no command.
- Depends on: UL1 (the body; one file).
- Commit: `project lease: show and break the update lease (D4097)`.
- Reviewer tier: standard.

### CH1: publish metadata and `--message` (tier small)
- Acceptance: every layer and project-document write carries object metadata `fugaro-user`, `fugaro-host`, `fugaro-version` and, when given, `fugaro-message` (one line, at most 200 characters); `fugaro apply` and `fugaro config publish` take `--message`/`-m`, registered in `publish_flags.go`.
- Files: `internal/blobx/blobx.go`, `internal/cli/config_publish.go`, `internal/cli/projectcfg_publish.go`, `internal/cli/publish_flags.go`, `internal/cli/publish_metadata_test.go` (new, labelled), `scripts/live-checks/lib/fugaro-surface.tsv` (regenerated).
- Tests: `TestPublishWritesMetadata`, `TestMessageFlagIsOneBoundedLine`.
- Command: `go test ./internal/cli/ -run 'TestPublishWritesMetadata|TestMessageFlag' -count=1 && go test ./internal/blobx/ -count=1`.
- Red step: `TestPublishWritesMetadata` finds no metadata.
- Depends on: M2, M3 (one file each: `config_publish.go`, `publish_flags.go`, `projectcfg_publish.go`), B1 (one file).
- Commit: `publish: record who published each generation (D4100)`.
- Reviewer tier: standard.

### CH2: `config history` (tier medium)
- Acceptance: `fugaro config history [--document layer|project] [--limit N] [--json]` lists generations newest first with time, the metadata CH1 writes (blank for older generations) and a one-line summary of the keys changed from the generation before.
- Files: `internal/cli/config_history.go` (new), `internal/cli/configcmd.go`, `internal/cli/config_history_test.go` (new, labelled), `scripts/live-checks/lib/fugaro-surface.tsv` (regenerated).
- Tests: `TestHistoryNewestFirst`, `TestHistorySummarisesChangedKeys`, `TestHistoryOlderGenerationHasNoAuthor`, `TestHistoryWritesNothing`.
- Command: `go test ./internal/cli/ -run 'TestHistoryNewestFirst|TestHistorySummarises|TestHistoryOlderGeneration|TestHistoryWritesNothing' -count=1`.
- Red step: `TestHistoryNewestFirst` fails: no command.
- Depends on: CH1 (the metadata keys), M4 (one file, `configcmd.go`).
- Commit: `config history: every published generation (D4094)`.
- Reviewer tier: standard.

### CH3: `config rollback` (tier small)
- Acceptance: `fugaro config rollback GEN [--document layer|project] [-m MSG]` reads that generation, writes its project keys into the working copy and never a personal key (R2), and publishes it through the merging path, validated and conditional; a generation the bucket does not hold is refused. Gated as a publish (R10).
- Files: `internal/cli/config_rollback.go` (new), `internal/cli/configcmd.go`, `internal/cli/config_rollback_test.go` (new, labelled), `scripts/live-checks/lib/fugaro-surface.tsv` (regenerated).
- Tests: `TestRollbackPublishesTheOldContent`, `TestRollbackIsValidated`, `TestRollbackUnknownGenerationRefused`, `TestRollbackOfTheProjectDocumentRefusedInAgentSession`, `TestRollbackOfTheLayerFollowsD3425`, `TestRollbackLeavesPersonalKeys`.
- Command: `go test ./internal/cli/ -run TestRollback -count=1`.
- Red step: `TestRollbackPublishesTheOldContent` fails: no command.
- Depends on: CH2 (one file, `configcmd.go`).
- Commit: `config rollback: publish an earlier generation again (D4094)`.
- Reviewer tier: standard.

### GM1: the mirror's destination in the policy node (tier small)
- Acceptance: `<project>.yaml` takes `config_mirror: {repo, dir}`; the policy publish carries it into the node as `reportscommit.go` carries `reports_commit`; a reader that does not know it ignores it (R12); no policy version bump.
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/projectkeys.go` (the key is `project`), `internal/projectpolicy/configmirror.go` (new), `internal/projectpolicy/policy.go`, `internal/projectpolicy/configmirror_test.go` (new), `internal/cli/init_policy_publish.go`.
- Tests: `TestConfigMirrorPublished`, `TestConfigMirrorAbsentIsNothing`, `TestOlderReaderIgnoresConfigMirror`.
- Command: `go test ./internal/projectpolicy/ -run ConfigMirror -count=1 && go test ./internal/cli/ -run 'TestConfigMirrorPublished|PolicyPublish' -count=1`.
- Red step: `TestConfigMirrorPublished` fails: no key.
- Depends on: M0 (the key table its new key joins), M3 (one file, `localcfg.go`).
- Commit: `policy: the config mirror's destination (D4098, R12)`.
- Reviewer tier: opus, independent review (the policy node).

### GM2: the `config-mirror` act, Bitbucket (tier large)
- Acceptance: the person act route serves a third act: operators only, the published node's `config_mirror` as the only destination, the object read by the service at the named generation from the runs bucket (refused when it is not a published generation of that document), one commit of those bytes, as `layer.yaml` or `project-config.yaml` under `dir`, on `fugaro/config-mirror` (created when absent, then appended to; never another branch), rate-limited and audited fail-closed as the other acts; `dir` is held to `personActFileOK` and refused under `.github/` and `.bitbucket` (R15). `internal/creds` carries the act's request (`document`: `layer` or `project`; `generation`; `message`), its answer (`commit`, `branch`) and the client, beside `personact.go`'s. Checks U2 and adds the bucket read grant in Terraform if the service lacks it.
- Files: `internal/credsvc/personact.go`, `internal/credsvc/configmirror.go` (new), `internal/credsvc/configmirror_test.go` (new), `internal/creds/configmirror.go` (new), `internal/creds/configmirror_test.go` (new), `deploy/terraform/gcp/modules/**/*.tf` (only if U2 needs it).
- Tests: `TestMirrorCommitsThePublishedBytes`, `TestMirrorRefusesAnUnpublishedGeneration`, `TestMirrorRefusesNonOperator`, `TestMirrorOnlyToTheNodesRepo`, `TestMirrorAppendsToItsBranch`, `TestMirrorRefusesAWorkflowDir`, `TestMirrorRateLimited`, `TestMirrorAuditFailsClosed`, `TestConfigMirrorClientRoundTrip`.
- Command: `go test ./internal/credsvc/ -run TestMirror -count=1 && go test ./internal/creds/ -run ConfigMirror -count=1` (and `terraform fmt -check -recursive deploy/terraform` plus `go test -tags terraform ./internal/infra/...` if a `.tf` changed).
- Red step: `TestMirrorCommitsThePublishedBytes` fails: unknown act.
- Depends on: GM1 (reads the node's key).
- Commit: `credsvc: the config-mirror act on Bitbucket (D4099)`.
- Reviewer tier: opus, independent review.

### GM3: the `config-mirror` act, GitHub (tier large)
- Acceptance: the same act on a GitHub mirror repository, with an installation token the service mints and never returns; a repository the project's App is not installed on is refused naming the fix (O2).
- Files: `internal/credsvc/personact.go`, `internal/credsvc/configmirror_github.go` (new), `internal/credsvc/configmirror_github_test.go` (new).
- Tests: `TestMirrorGitHubCommitsThePublishedBytes`, `TestMirrorGitHubAppNotInstalled`, `TestMirrorGitHubTokenNeverReturned`.
- Command: `go test ./internal/credsvc/ -run TestMirrorGitHub -count=1`.
- Red step: `TestMirrorGitHubCommitsThePublishedBytes` fails: the act serves Bitbucket only.
- Depends on: GM2 (one file, `personact.go`, and the act it builds).
- Commit: `credsvc: the config-mirror act on GitHub (D4099)`.
- Reviewer tier: opus, independent review.

### GM4: the CLI mirrors each publish (tier medium)
- Acceptance: after a layer or project-document write lands, with `config_mirror` set, the CLI calls the act with the document and the new generation; any failure warns in one line and records a `config-mirror` owed step that `fugaro apply` runs; the publish itself never fails for it. Refused in an agent session as the other acts are. One end-to-end test publishes the layer through a fake bucket and a `credsvc` test server with a fake Bitbucket host and finds one commit of the published bytes on `fugaro/config-mirror`.
- Files: `internal/cli/config_mirror.go` (new), `internal/cli/config_publish.go`, `internal/cli/projectcfg_publish.go`, `internal/apply/steps.go`, `internal/cli/apply.go` (runs the step, like `apply.CatalogBuild`), `internal/cli/config_mirror_test.go` (new, labelled). The step is on R14's no-lease list.
- Tests: `TestPublishCallsTheMirror`, `TestMirrorFailureLeavesThePublishAndOwesTheStep`, `TestApplyRetriesTheMirror`, `TestNoMirrorConfiguredCallsNothing`, `TestPublishMirrorsEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestPublishCallsTheMirror|TestMirrorFailure|TestApplyRetriesTheMirror|TestNoMirrorConfigured|TestPublishMirrorsEndToEnd' -count=1 && go test ./internal/apply/ -count=1`.
- Red step: `TestPublishCallsTheMirror` fails: no call.
- Depends on: GM2 (the act and its client), CH1 (one file each), UL2 (one file, `apply.go`).
- Commit: `publish: mirror each generation, retry through apply (D4098, D4099)`.
- Reviewer tier: opus, independent review.

### GM5: mirror docs and Check 1182 (tier small)
- Acceptance: `SECURITY.md` and `website/content/security.md` name the third act, what bounds it, and that it appends to its branch where the other acts are create-only (R15); the credentials-service docs list it; Check 1182 is in `docs/gcp-live-checklist.md` with a script that publishes one change to a sandbox installation and reads.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/credentials-service/*.md`, `docs/gcp-live-checklist.md`, `scripts/live-checks/check1182.sh` (new), `scripts/live-checks/check1182_test.sh` (new), `scripts/live_checks_test.go` (a `liveCheckScripts` row).
- Tests: the Docs tests, `go test ./scripts`, and `website/`'s `npm run check`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./scripts -count=1 && (cd website && npm run check)`.
- Red step: the security docs test fails until the act is named.
- Depends on: GM4, GM3 (both hosts built), K1 (one file, `gcp-live-checklist.md`).
- Commit: `docs: the config-mirror act and Check 1182`.
- Reviewer tier: opus, independent review.
- Owner-run: Check 1182, `bash scripts/live-checks/check1182.sh`, on a sandbox installation, never `belong`.

### K1: Checks 1180 and 1181 (tier small)
- Acceptance: both checks are in `docs/gcp-live-checklist.md`, each with a script that runs `--dry-run` first and reports PASS, FAIL or a guard stop, and a hermetic test of each script against fake `gcloud` and `fugaro`.
- Files: `docs/gcp-live-checklist.md`, `scripts/live-checks/check1180.sh` (new), `scripts/live-checks/check1181.sh` (new), `scripts/live-checks/check1180_test.sh` (new), `scripts/live-checks/check1181_test.sh` (new), `scripts/live_checks_test.go` (two `liveCheckScripts` rows).
- Tests: `go test ./scripts -count=1`, the Docs tests.
- Command: `go test ./scripts -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the script test fails with no script.
- Depends on: M4, M5, UL3, CH2 (the commands the scripts run).
- Commit: `checks: 1180 and 1181, config publishing and the update lease`.
- Reviewer tier: standard.
- Owner-run: Check 1180 and Check 1181, on a sandbox installation from two machines, never `belong`.

## 5. Parallel execution

### Levels

| Level | Tasks |
| --- | --- |
| 0 | M0, B1, M1 |
| 1 | M2, M3, UL1 |
| 2 | M4, M7, UL2, UL3, CH1, GM1 |
| 3 | M5, UL4, CH2, GM2 |
| 4 | M5b, M5c, CH3, GM3, GM4, K1 |
| 5 | M5d, M6, GM5 |

Critical path (6 tasks): B1 → M2 → CH1 → CH2 → CH3 → M6. It is sequential for two reasons: CH1
writes the same publishers M2 and M3 write, and M4, CH2 and CH3 all register commands in one file,
`internal/cli/configcmd.go`.

### Edges broken and kept

- **None broken.** The contract-first pass ran (`planning.decoupling` is on; the rigor mode is
  `startup`). It drafted two contracts: one for the merge, so M2 and M3 need not wait for M1, and one
  for the mirror act, so GM4 need not wait for GM2. The graph read reported no gain for either
  (critical path weight 10.5 before and after, one task longer after), so both were undone. M1 runs
  beside B1, which M2 and M3 need anyway; GM4 already waits on CH1, which lands after GM2.
- **Kept**, each with its reason in the graph: behaviour the dependent's tests need (M1 and B1 before
  M2 and M3; B1 before UL1; M2 and M3 before M4 and M5; GM1 before GM2; GM2 before GM4), the lease's
  `Pin` (UL1 before M5), the pin (M5 before M5b), the helper (UL2 before UL4), one file (UL1 → UL2 → M5 on `init.go`, UL1 → UL3, M2 and M3 → CH1,
  M4 → CH2 → CH3, GM2 → GM3, CH1 → GM4, K1 → GM5), and docs and checks after what they describe.

### Shared files (no level holds two writers)

| File | Writers (level) |
| --- | --- |
| `internal/cli/init.go` | UL1 (1), UL2 (2), M5 (3) |
| `internal/cli/apply.go` | M2 (1), UL2 (2), GM4 (4) |
| `internal/cli/config_publish.go` | M2 (1), CH1 (2), GM4 (4) |
| `internal/cli/projectcfg_publish.go` | M3 (1), CH1 (2), GM4 (4) |
| `internal/cli/publish_flags.go` | M2 (1), CH1 (2) |
| `internal/cli/init_layer_stage.go` | M2 (1), M5b (4) |
| `internal/cli/configcmd.go` | M4 (2), CH2 (3), CH3 (4) |
| `internal/cli/sharedcfg.go` | M3 (1), M7 (2) |
| `internal/cli/init_policy_publish.go` | M3 (1), GM1 (2), M5b (4) |
| `internal/cli/project_cmd.go` | UL3 (2), M5b (4) |
| `internal/cli/image_refresh.go` | UL4 (3), M5c (4) |
| `internal/cli/managed_test.go` | M3 (1), M5 (3), M5b (4) |
| `internal/cli/init_layer_stage_test.go` | M2 (1), M5 (3) |
| `scripts/live-checks/lib/fugaro-surface.tsv` | generated: M2, M4, UL1, UL3, CH1, CH2, CH3 regenerate it; a conflict is resolved by regenerating, and it is left out of the graph's footprints (§1) |
| `internal/localcfg/localcfg.go` | M3 (1), GM1 (2) |
| `internal/localcfg/projectkeys.go` | M0 (0), GM1 (2) |
| `internal/blobx/blobx.go` | B1 (0), CH1 (2) |
| `internal/infra/updatelease.go` | UL1 (1), UL3 (2) |
| `internal/cli/update_lock_test.go` | UL1 (1), UL2 (2) |
| `internal/credsvc/personact.go` | GM2 (3), GM3 (4) |
| `docs/design/update-in-flight.md` | UL1 (1), UL2 (2), M5 (3) |
| `docs/gcp-live-checklist.md` | K1 (4), GM5 (5) |
| `scripts/live_checks_test.go` | K1 (4), GM5 (5) |
| `plugin/skills/*` | UL1 (1, `update`), M6 (5, `working`) |

### What the graph read reports

`fugaro plan graph --plan docs/project-config-publishing/implementation-plan.md` reads 25 tasks in six
levels with no refusal, and prints:

`ready in 486–2037 min, no history yet for 15 tasks (25 tasks; tiers for 10, seeds for 15; from the cached history of 2026-11-22 07:25 UTC)`

That line is informational and reserves no budget: it is what the tiers and this machine's cached
history predict, and it moves as runs finish.

## 6. Checks the plan takes

Checks 1180–1189 reserved; 1180–1182 used (reconciliation §8). All owner-run, on a sandbox
installation, never `belong`; no agent runs any step of them. K1 writes 1180 and 1181, GM5 writes
1182.

## 7. Considered and declined

- A top-level `fugaro publish`, `pull` and `lock` family (D4094): `apply`, `config` and `project lease`
  already hold the subject.
- A pristine local base file (D4091): the versioned bucket already holds every base.
- Merging the policy node (D4090): it is derived from `<project>.yaml`, whose project keys now merge.
- A gate on sensitive keys arriving from the bucket (D4102, the owner's answer): operators are trusted
  equally; the policy publish's loosening checks stay as they are (M5b pins it).
- Retiring `fugaro/config.yaml` in this plan (R13): a CLI of the release behind still reads it; a
  later release retires it.
- A confirmation on `lease break` (R5): the no-prompt policy.
- The merge contract and the mirror-act contract: drafted, measured by the graph read, no gain (§5).
- A `--force` publish without a base (R7): the first publish adopts instead, so `fugaro update` needs
  no other step.

## 8. Number of runs and worst case

25 tasks, so 25 runs if each lands in one, plus the independent reviews the plan names (M0, M2, M3, M7, GM1
and every git-mirror task). The worst case is the estimate's upper bound in §5; it is a prediction,
not a budget, and the gateway's cap per run still governs each one.
