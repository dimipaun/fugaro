# Project config publishing and update locking: implementation plan

**Status: plan only. Nothing is implemented and no task is approved; each task needs the owner's
explicit go by name.** It builds [spec.md](spec.md) as amended by
[reconciliation.md](reconciliation.md), which wins where the two disagree.

The answers that shaped it (all 2026-12-12): the protocol covers the project layer and the shared
config, and the bucket is authoritative for the shared keys (D4070); the merge base is read by
generation from the versioned bucket, with no local base file (D4071); a key-level three-way merge,
conflicts write nothing (D4072); `settings set` keeps applying at once and `fugaro apply` is the
merging publish (D4073); the new commands live under `config` (D4074); `fugaro update` fails fast and
`--wait` waits (D4075, not the recommendation, amends D3465); every converging door takes the lease
(D4076); `fugaro project lease` and `break` (D4077); the Git mirror is built (D4078, not the
recommendation) and pushes through the credentials service (D4079); publish metadata with `--message`
(D4080).

## 1. Conventions every task follows

Point, don't restate: `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/credentials-service.md`
(GM2, GM3, GM5), `.claude/rules/terraform.md` (GM2, if U2 needs a grant),
`docs/no-prompt-policy/`, `docs/design/update-in-flight.md`.

- **Always.** Targeted tests, never a whole package (`internal/cli` takes about 25 minutes). Hermetic:
  `internal/gcpfake`, `t.TempDir()`, no network. A new or changed test file under `internal/cli`
  carries its `//fugaro:labels` (`docs/test-labels/map.json` opts the package in). A doc change runs
  `go test ./internal/cli/ -run Docs -count=1`. A command or flag a plugin skill names changes that
  skill in the same pull request (F20). A new field in a published or `--json` shape is added, never
  retyped. Messages a person reads stay under about 140 characters.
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
| Local-only keys (`terraform:`, `user:`, `providers:`, base branches, ...) are never published and never overwritten by a pull | M3 `TestLocalOnlyKeysNeverLeaveTheMachine`; M4 `TestPullLeavesLocalOnlyKeys` |
| A deletion and a cleared scalar reach the bucket | M3 `TestSharedDeletionPublishes` |
| An installation at the previous release converges with `fugaro update` alone | M3 `TestFirstPublishAdoptsWithTheUnionMerge`; M5 `TestUpdateConvergesTheReleaseBehind` |
| The update applies the generations it pinned, whatever is published mid-run | M5 `TestPublishDuringUpdateChangesNothingItApplies` |
| A dead holder's lease expires for a caller that does not wait, by the server's clock | UL1 `TestDeadLeaseExpiresWithoutWaiting`, `TestClientClockSkewDoesNotExpireALiveLease` |
| No converging door runs beside an update on another machine | UL2 `TestEveryConvergingDoorRefusesAHeldLease` |
| `lease break` asks nothing and is refused in an agent session | UL3 `TestLeaseBreakAsksNothing`, `TestLeaseBreakRefusedInAgentSession` |
| The mirror pushes only the bytes published at the named generation | GM2 `TestMirrorCommitsThePublishedBytes`, `TestMirrorRefusesAnUnpublishedGeneration` |
| A mirror failure never fails the publish, and stays owed | GM4 `TestMirrorFailureLeavesThePublishAndOwesTheStep` |
| Console discovery is untouched | M6 `TestConfigListUnchangedByPublishing` |

## 3. Slices

1. **publish-merge** (B1, M1, M2, M3, M4, M5, M6): ships the merging publish of both
   documents, `config status|diff|pull`, and the update's pin. Useful alone.
2. **update-lease** (UL1, UL2, UL3): ships fail-fast, the lease on every converging door, and the lease
   commands. Useful alone, in parallel with slice 1.
3. **config-history** (CH1, CH2, CH3): metadata, history and rollback, after slice 1's integration.
4. **git-mirror** (GM1, GM2, GM3, GM4, GM5): the optional mirror. Every task is a security path.
5. **checks** (K1): the owner-run scripts for Checks 1170 and 1171.

## 4. Tasks

### B1: reads by generation (tier small)
- Acceptance: `blobx.Bucket.ReadGeneration(ctx, key, gen)` reads a noncurrent version and reports a missing one as `ErrNotExist`; `ListVersions(ctx, key)` lists generations newest first with their time and metadata. `gcpfake`'s GCS keeps noncurrent versions, moves an object's `updated` on a metadata patch, and sends a `Date` header from its own clock.
- Files: `internal/blobx/blobx.go`, `internal/blobx/generation_test.go` (new), `internal/gcpfake/gcs.go`, `internal/gcpfake/gcs_test.go`.
- Interfaces: produces `ReadGeneration`, `ListVersions` and the fake's behaviour; consumed by M2, M3, UL1, CH1, CH2.
- Tests: `TestReadGenerationReadsANoncurrentVersion`, `TestReadGenerationMissing`, `TestListVersionsNewestFirst`, `TestFakePatchMovesUpdated`, `TestFakeSendsDate`.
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
- Commit: `configmerge: the key-level three-way merge (D4072)`.
- Reviewer tier: standard.

### M2: the layer publish merges (tier large)
- Acceptance: `publishLayer` and the update's layer stage read the base at `layer_generation` (B1), merge when the bucket moved (`configmerge.Merge3`), write with `ReplaceIf` on the theirs generation, retry three times (R3), and on a conflict write nothing and print each key with base, ours and theirs, naming `--ours`/`--theirs`. A base the bucket no longer holds refuses naming `fugaro config pull` (D4071). `internal/cli/publish_flags.go` registers `--ours` and `--theirs` (bare: every conflict; with `KEY`: one key, repeatable) on `fugaro apply` and `fugaro config publish`. D854's refuse-and-re-seed goes for the layer; the executable-key gate runs on the merged result.
- Files: `internal/cli/config_publish.go`, `internal/cli/init_layer_stage.go`, `internal/cli/apply.go`, `internal/cli/publish_flags.go` (new), `internal/cli/layer_merge_test.go` (new, labelled).
- Interfaces: consumes M1, B1; produces the merge flags.
- Tests: `TestLayerPublishMergesAMovedBucket`, `TestLayerConflictWritesNothing`, `TestLayerOursResolves`, `TestLayerRetriesThenRefuses`, `TestLayerBaseGoneRefuses`, `TestMergedExecutableChangeStillGated`.
- Command: `go test ./internal/cli/ -run 'TestLayer(PublishMerges|Conflict|Ours|Retries|BaseGone)|TestMergedExecutable' -count=1`.
- Red step: `TestLayerPublishMergesAMovedBucket` fails: today the stale file is refused.
- Depends on: M1 (the merge), B1 (reads the base by generation).
- Commit: `config publish: the layer merges a moved bucket (D4071, D4072)`.
- Reviewer tier: opus, independent review (the layer carries executable keys).

### M3: the shared config publish merges (tier large)
- Acceptance: `<project>.yaml` records `shared_generation` (R1). `publishSharedValue` merges ours = `Shared()` against the base at that generation and theirs, writes with `ReplaceIf`, retries (R3), writes the merged shared keys back into `<project>.yaml` through `yamledit` and never touches a local-only key (R2). A deletion and a cleared scalar publish. With no record it does today's union merge once, conditionally, and records the generation (R7). A settings write to a shared key owes a `shared-config` step that `fugaro apply` runs (`internal/apply/steps.go`). `publishSharedWarn`'s signature is unchanged, so the converge's call sites in `init.go` are not edited. `ParseShared` still runs on the exact bytes.
- Files: `internal/cli/sharedcfg.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/apply/steps.go`, `internal/cli/shared_merge_test.go` (new, labelled).
- Interfaces: consumes M1, B1; produces `localcfg.Config.SharedGeneration` and the `shared-config` step.
- Tests: `TestSharedPublishIsConditional`, `TestSharedConflictWritesNothing`, `TestSharedDeletionPublishes`, `TestLocalOnlyKeysNeverLeaveTheMachine`, `TestFirstPublishAdoptsWithTheUnionMerge`, `TestSharedKeyOwesAPublish`.
- Command: `go test ./internal/cli/ -run 'TestShared(PublishIs|Conflict|Deletion|KeyOwes)|TestLocalOnlyKeys|TestFirstPublishAdopts' -count=1 && go test ./internal/localcfg/ ./internal/apply/ -count=1`.
- Red step: `TestSharedPublishIsConditional` fails: today's write is an unconditional `Put`.
- Depends on: M1, B1 (as M2).
- Commit: `shared config: a conditional, merging publish (D4070, D4072)`.
- Reviewer tier: opus, independent review (the shared config carries the budget block).
- After deploy: `### For operators` in the release notes: run `fugaro update`; every operator upgrades before publishing (O1).

### M4: `config status`, `config diff` and `config pull` (tier medium)
- Acceptance: `fugaro config status [--json]` prints, per document, whether the working copy has unpublished changes (against the base), whether the bucket moved (one metadata read), and the owed steps (`apply --status`'s list). `config diff [--shared]` prints the key-level changes against the base. `config pull [--ours|--theirs]` merges the published document into the working copy, writes nothing on a conflict, and records the new base. Reads run in an agent session; `pull` writes only this machine's files (R10). One end-to-end test drives two machines (two config homes, one fake bucket): different keys in both documents both land in either order; the same key changed both ways leaves the second refused and nothing written; three `settings set --no-apply` and one `fugaro apply` make one new generation of each document.
- Files: `internal/cli/config_status.go` (new), `internal/cli/configcmd.go`, `internal/cli/config_status_test.go` (new, labelled), `internal/cli/config_merge_end_to_end_test.go` (new, labelled).
- Interfaces: consumes M1, M2, M3, B1.
- Tests: `TestStatusShowsUnpublishedAndMoved`, `TestDiffIsKeyLevel`, `TestPullMergesIntoTheWorkingCopy`, `TestPullConflictLeavesTheWorkingCopy`, `TestPullLeavesLocalOnlyKeys`, `TestStatusWritesNothing`, `TestTwoMachinesDifferentKeysBothLand`, `TestTwoMachinesSameKeySecondRefused`, `TestThreeSetsOneGeneration`.
- Command: `go test ./internal/cli/ -run 'TestStatus|TestDiffIsKeyLevel|TestPull|TestTwoMachines|TestThreeSetsOneGeneration' -count=1`.
- Red step: `TestStatusShowsUnpublishedAndMoved` fails: no command.
- Depends on: M2, M3 (pull and the end-to-end test run both merge paths).
- Commit: `config: status, diff and pull (D4074)`.
- Reviewer tier: standard.

### M5: the update pins and merges what it reads (tier large)
- Acceptance: at its plan, `fugaro update` reads both documents once, merges this machine's changes through the publish path, records both generations with `UpdateLease.Pin`, applies those bytes for the whole run, and names them in its summary (R6). A conflict refuses at the plan, before any stage, naming `fugaro config pull`. A policy node that moves mid-run leaves the policy step owed with one line naming `fugaro apply`, and the update otherwise completes (R8). The update-in-flight page gains a row for the pin.
- Files: `internal/cli/init.go`, `internal/cli/init_layer_stage.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/update_summary.go`, `internal/cli/update_pin_test.go` (new, labelled), `docs/design/update-in-flight.md`.
- Interfaces: consumes M2, M3, UL1's `Pin`.
- Tests: `TestUpdatePinsBothGenerations`, `TestPublishDuringUpdateChangesNothingItApplies`, `TestUpdateConflictRefusesBeforeAnyStage`, `TestPolicyMovedMidRunIsOwed`, `TestUpdateConvergesTheReleaseBehind`.
- Command: `go test ./internal/cli/ -run 'TestUpdatePins|TestPublishDuringUpdate|TestUpdateConflictRefuses|TestPolicyMovedMidRun|TestUpdateConvergesTheReleaseBehind|InFlight' -count=1`.
- Red step: `TestPublishDuringUpdateChangesNothingItApplies` fails: the layer stage reads the bucket again.
- Depends on: M2, M3 (the merge paths), UL1 (`Pin`), UL2 (one file, `init.go`).
- Commit: `update: pin the generations it applies (R6, R8)`.
- Reviewer tier: standard.

### M6: publish-merge and history docs (tier small)
- Acceptance: `docs/project-layer.md` §7 and §8 describe the merging publish, the new `config` commands and the metadata; `docs/shared-config/spec.md` §13 marks its first two limits as superseded by this folder; the `working` skill names `config status` and `config pull`; a test pins that `config list --json` lists the same installations before and after a publish and a pull.
- Files: `docs/project-layer.md`, `docs/shared-config/spec.md`, `plugin/skills/working/SKILL.md`, `internal/cli/docs_project_config_publishing_test.go` (new, labelled).
- Tests: `TestDocsProjectConfigPublishing`, `TestConfigListUnchangedByPublishing`, and the plugin's skill tests.
- Command: `go test ./internal/cli/ -run 'Docs|TestConfigListUnchanged' -count=1 && go test ./plugin/... -count=1`.
- Red step: `TestDocsProjectConfigPublishing` fails until the sentences exist.
- Depends on: M4, M5, CH3 (documents them).
- Commit: `docs: publishing the project config`.
- Reviewer tier: opus (a plugin skill).

### UL1: the update fails fast, `--wait` waits (tier medium)
- Acceptance: `fugaro update` with the lease held refuses at once in one line naming the holder and `--wait`; `--wait` keeps today's wait (D4075, amends D3465). A caller that does not wait treats a lease as expired when its `updated` is more than five minutes behind the response's `Date` and takes it over by generation (R4). The lease body gains `pinned` (document to generation) and `UpdateLease.Pin` rewrites it under the holder's generation. The `update` skill and the update-in-flight row say so.
- Files: `internal/infra/updatelease.go`, `internal/infra/updatelease_test.go`, `internal/cli/init.go`, `internal/cli/update_lock_test.go`, `docs/design/update-in-flight.md`, `plugin/skills/update/SKILL.md`.
- Interfaces: consumes B1's fake; produces the refusal, `--wait`, `Pin`.
- Tests: `TestSecondUpdateFailsFast`, `TestWaitFlagWaits`, `TestDeadLeaseExpiresWithoutWaiting`, `TestClientClockSkewDoesNotExpireALiveLease`, `TestPinKeepsTheHoldersGeneration`, and the existing `TestSecondUpdateWaitsThenSkips` moved under `--wait`.
- Command: `go test ./internal/infra/ -run 'Lease|Pin' -count=1 && go test ./internal/cli/ -run 'TestSecondUpdate|TestWaitFlagWaits|TestOtherMachineWaitsOnLease|TestLostLeaseStops|TestSkewedClock|InFlight' -count=1 && go test ./plugin/... -count=1`.
- Red step: `TestSecondUpdateFailsFast` fails: the update waits.
- Depends on: B1 (the fake's `updated` and `Date`).
- Commit: `update: fail fast on a held lease, --wait to wait (D4075)`.
- Reviewer tier: opus (a plugin skill).
- After deploy: `### For operators`: a script that runs `fugaro update` while another may run passes `--wait`.

### UL2: every converging door takes the lease (tier medium)
- Acceptance: `setup` on an existing installation, `apply` with an owed step that is not a publish, the accounts converges, the repository door and `image refresh` take the lease and refuse at once when it is held; `apply` of publish steps only, and every read, take none. A `settings set` whose steps meet a held lease saves the change and leaves the steps owed, in one line naming `fugaro apply` (R11). Agent sessions follow `holdUpdateLease`'s existing gate.
- Files: `internal/cli/init.go`, `internal/cli/apply.go`, `internal/cli/write_publish.go`, `internal/cli/converge_lease_test.go` (new, labelled), `docs/design/update-in-flight.md`.
- Interfaces: consumes UL1.
- Tests: `TestEveryConvergingDoorRefusesAHeldLease`, `TestPublishOnlyApplyTakesNoLease`, `TestSettingsSetDuringUpdateOwesTheSteps`, `TestUpdateLeaseUnderTheManagedGate`.
- Command: `go test ./internal/cli/ -run 'TestEveryConvergingDoor|TestPublishOnlyApply|TestSettingsSetDuringUpdate|TestUpdateLeaseUnderTheManagedGate|InFlight' -count=1`.
- Red step: `TestEveryConvergingDoorRefusesAHeldLease` fails for `apply`.
- Depends on: UL1 (one file, `init.go`, and its refusal).
- Commit: `converge: every door that changes the installation takes the lease (D4076)`.
- Reviewer tier: standard.

### UL3: `fugaro project lease` and `break` (tier medium)
- Acceptance: `fugaro project lease [--json]` prints the holder's host, pid, command, age (by R4's clock) and pinned generations, or that none is held. `fugaro project lease break` deletes the lease by the generation it read, prints whom it removed, writes a `cmdlog` line, asks nothing, and is refused in a coding agent's session, managed or not (R5). The holder whose lease was broken stops at its next stage (D3478, unchanged).
- Files: `internal/infra/updatelease.go`, `internal/cli/project_lease.go` (new), `internal/cli/project_cmd.go`, `internal/cli/project_lease_test.go` (new, labelled).
- Interfaces: consumes UL1's body.
- Tests: `TestLeaseShowsHolderAndPin`, `TestLeaseShowsNone`, `TestLeaseBreakAsksNothing`, `TestLeaseBreakRefusedInAgentSession`, `TestLeaseBreakByGeneration`, `TestBrokenHolderStops`.
- Command: `go test ./internal/cli/ -run 'TestLease|TestBrokenHolderStops' -count=1 && go test ./internal/infra/ -run Lease -count=1`.
- Red step: `TestLeaseShowsHolderAndPin` fails: no command.
- Depends on: UL1 (the body; one file).
- Commit: `project lease: show and break the update lease (D4077)`.
- Reviewer tier: standard.

### CH1: publish metadata and `--message` (tier small)
- Acceptance: every layer and shared-config write carries object metadata `fugaro-user`, `fugaro-host`, `fugaro-version` and, when given, `fugaro-message` (one line, at most 200 characters); `fugaro apply` and `fugaro config publish` take `--message`/`-m`, registered in `publish_flags.go`.
- Files: `internal/blobx/blobx.go`, `internal/cli/config_publish.go`, `internal/cli/sharedcfg.go`, `internal/cli/publish_flags.go`, `internal/cli/publish_metadata_test.go` (new, labelled).
- Tests: `TestPublishWritesMetadata`, `TestMessageFlagIsOneBoundedLine`.
- Command: `go test ./internal/cli/ -run 'TestPublishWritesMetadata|TestMessageFlag' -count=1 && go test ./internal/blobx/ -count=1`.
- Red step: `TestPublishWritesMetadata` finds no metadata.
- Depends on: M2, M3 (one file each: `config_publish.go`, `publish_flags.go`, `sharedcfg.go`), B1 (one file).
- Commit: `publish: record who published each generation (D4080)`.
- Reviewer tier: standard.

### CH2: `config history` (tier medium)
- Acceptance: `fugaro config history [--shared] [--limit N] [--json]` lists generations newest first with time, the metadata CH1 writes (blank for older generations) and a one-line summary of the keys changed from the generation before.
- Files: `internal/cli/config_history.go` (new), `internal/cli/configcmd.go`, `internal/cli/config_history_test.go` (new, labelled).
- Tests: `TestHistoryNewestFirst`, `TestHistorySummarisesChangedKeys`, `TestHistoryOlderGenerationHasNoAuthor`, `TestHistoryWritesNothing`.
- Command: `go test ./internal/cli/ -run TestHistory -count=1`.
- Red step: `TestHistoryNewestFirst` fails: no command.
- Depends on: CH1 (the metadata keys), M4 (one file, `configcmd.go`).
- Commit: `config history: every published generation (D4074)`.
- Reviewer tier: standard.

### CH3: `config rollback` (tier small)
- Acceptance: `fugaro config rollback GEN [--shared] [-m MSG]` reads that generation, writes it into the working copy, and publishes it through the merging path, validated and conditional; a generation the bucket does not hold is refused. Gated as a publish (R10).
- Files: `internal/cli/config_rollback.go` (new), `internal/cli/configcmd.go`, `internal/cli/config_rollback_test.go` (new, labelled).
- Tests: `TestRollbackPublishesTheOldContent`, `TestRollbackIsValidated`, `TestRollbackUnknownGenerationRefused`, `TestRollbackRefusedInAgentSession`.
- Command: `go test ./internal/cli/ -run TestRollback -count=1`.
- Red step: `TestRollbackPublishesTheOldContent` fails: no command.
- Depends on: CH2 (one file, `configcmd.go`).
- Commit: `config rollback: publish an earlier generation again (D4074)`.
- Reviewer tier: standard.

### GM1: the mirror's destination in the policy node (tier small)
- Acceptance: `<project>.yaml` takes `config_mirror: {repo, dir}`; the policy publish carries it into the node as `reportscommit.go` carries `reports_commit`; a reader that does not know it ignores it (R12); no policy version bump.
- Files: `internal/localcfg/localcfg.go`, `internal/projectpolicy/configmirror.go` (new), `internal/projectpolicy/policy.go`, `internal/projectpolicy/configmirror_test.go` (new), `internal/cli/init_policy_publish.go`.
- Tests: `TestConfigMirrorPublished`, `TestConfigMirrorAbsentIsNothing`, `TestOlderReaderIgnoresConfigMirror`.
- Command: `go test ./internal/projectpolicy/ -run ConfigMirror -count=1 && go test ./internal/cli/ -run 'TestConfigMirrorPublished|PolicyPublish' -count=1`.
- Red step: `TestConfigMirrorPublished` fails: no key.
- Depends on: none.
- Commit: `policy: the config mirror's destination (D4078, R12)`.
- Reviewer tier: opus, independent review (the policy node).

### GM2: the `config-mirror` act, Bitbucket (tier large)
- Acceptance: the person act route serves a third act: operators only, the published node's `config_mirror` as the only destination, the object read by the service at the named generation from the runs bucket (refused when it is not a published generation of that document), one commit of those bytes under `dir` on `fugaro/config-mirror` (created when absent, then appended to; never another branch), rate-limited and audited fail-closed as the other acts. `internal/creds` carries the act's request (`document`: `layer` or `shared`; `generation`; `message`), its answer (`commit`, `branch`) and the client, beside `personact.go`'s. Checks U2 and adds the bucket read grant in Terraform if the service lacks it.
- Files: `internal/credsvc/personact.go`, `internal/credsvc/configmirror.go` (new), `internal/credsvc/configmirror_test.go` (new), `internal/creds/configmirror.go` (new), `internal/creds/configmirror_test.go` (new), `deploy/terraform/gcp/modules/**/*.tf` (only if U2 needs it).
- Tests: `TestMirrorCommitsThePublishedBytes`, `TestMirrorRefusesAnUnpublishedGeneration`, `TestMirrorRefusesNonOperator`, `TestMirrorOnlyToTheNodesRepo`, `TestMirrorAppendsToItsBranch`, `TestMirrorRateLimited`, `TestMirrorAuditFailsClosed`, `TestConfigMirrorClientRoundTrip`.
- Command: `go test ./internal/credsvc/ -run TestMirror -count=1 && go test ./internal/creds/ -run ConfigMirror -count=1` (and `terraform fmt -check -recursive deploy/terraform` plus `go test -tags terraform ./internal/infra/...` if a `.tf` changed).
- Red step: `TestMirrorCommitsThePublishedBytes` fails: unknown act.
- Depends on: GM1 (reads the node's key).
- Commit: `credsvc: the config-mirror act on Bitbucket (D4079)`.
- Reviewer tier: opus, independent review.

### GM3: the `config-mirror` act, GitHub (tier large)
- Acceptance: the same act on a GitHub mirror repository, with an installation token the service mints and never returns; a repository the project's App is not installed on is refused naming the fix (O2).
- Files: `internal/credsvc/personact.go`, `internal/credsvc/configmirror_github.go` (new), `internal/credsvc/configmirror_github_test.go` (new).
- Tests: `TestMirrorGitHubCommitsThePublishedBytes`, `TestMirrorGitHubAppNotInstalled`, `TestMirrorGitHubTokenNeverReturned`.
- Command: `go test ./internal/credsvc/ -run TestMirrorGitHub -count=1`.
- Red step: `TestMirrorGitHubCommitsThePublishedBytes` fails: the act serves Bitbucket only.
- Depends on: GM2 (one file, `personact.go`, and the act it builds).
- Commit: `credsvc: the config-mirror act on GitHub (D4079)`.
- Reviewer tier: opus, independent review.

### GM4: the CLI mirrors each publish (tier medium)
- Acceptance: after a layer or shared-config write lands, with `config_mirror` set, the CLI calls the act with the document and the new generation; any failure warns in one line and records a `config-mirror` owed step that `fugaro apply` runs; the publish itself never fails for it. Refused in an agent session as the other acts are. One end-to-end test publishes the layer through a fake bucket and a `credsvc` test server with a fake Bitbucket host and finds one commit of the published bytes on `fugaro/config-mirror`.
- Files: `internal/cli/config_mirror.go` (new), `internal/cli/config_publish.go`, `internal/cli/sharedcfg.go`, `internal/apply/steps.go`, `internal/cli/config_mirror_test.go` (new, labelled).
- Tests: `TestPublishCallsTheMirror`, `TestMirrorFailureLeavesThePublishAndOwesTheStep`, `TestApplyRetriesTheMirror`, `TestNoMirrorConfiguredCallsNothing`, `TestPublishMirrorsEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestPublishCallsTheMirror|TestMirrorFailure|TestApplyRetriesTheMirror|TestNoMirrorConfigured|TestPublishMirrorsEndToEnd' -count=1 && go test ./internal/apply/ -count=1`.
- Red step: `TestPublishCallsTheMirror` fails: no call.
- Depends on: GM2 (the act and its client), CH1 (one file each).
- Commit: `publish: mirror each generation, retry through apply (D4078, D4079)`.
- Reviewer tier: opus, independent review.

### GM5: mirror docs and Check 1172 (tier small)
- Acceptance: `SECURITY.md` and `website/content/security.md` name the third act and what bounds it; the credentials-service docs list it; Check 1172 is in `docs/gcp-live-checklist.md` with a script that only reads.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/credentials-service/*.md`, `docs/gcp-live-checklist.md`, `scripts/live-checks/check-1172.sh` (new).
- Tests: the Docs tests and `website/`'s `npm run check`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`.
- Red step: the security docs test fails until the act is named.
- Depends on: GM4, GM3 (both hosts built), K1 (one file, `gcp-live-checklist.md`).
- Commit: `docs: the config-mirror act and Check 1172`.
- Reviewer tier: opus, independent review.
- Owner-run: Check 1172, `bash scripts/live-checks/check-1172.sh`, on a sandbox installation, never `belong`.

### K1: Checks 1170 and 1171 (tier small)
- Acceptance: both checks are in `docs/gcp-live-checklist.md`, each with a script that runs `--dry-run` first and reports PASS, FAIL or a guard stop, and a hermetic test of the 1170 script against fake `gcloud` and `fugaro`.
- Files: `docs/gcp-live-checklist.md`, `scripts/live-checks/check-1170.sh` (new), `scripts/live-checks/check-1171.sh` (new), `scripts/live-checks/check-1170_test.sh` (new).
- Tests: `go test ./scripts -count=1`, the Docs tests.
- Command: `go test ./scripts -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the script test fails with no script.
- Depends on: M4, M5, UL3 (the commands the scripts run).
- Commit: `checks: 1170 and 1171, config publishing and the update lease`.
- Reviewer tier: standard.
- Owner-run: Check 1170 and Check 1171, on a sandbox installation from two machines, never `belong`.

## 5. Parallel execution

### Levels

| Level | Tasks |
| --- | --- |
| 0 | B1, M1, GM1 |
| 1 | M2, M3, UL1, GM2 |
| 2 | M4, UL2, UL3, CH1, GM3 |
| 3 | M5, CH2, GM4 |
| 4 | CH3, K1 |
| 5 | M6, GM5 |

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
  `Pin` (UL1 before M5), one file (UL1 → UL2 → M5 on `init.go`, UL1 → UL3, M2 and M3 → CH1,
  M4 → CH2 → CH3, GM2 → GM3, CH1 → GM4, K1 → GM5), and docs and checks after what they describe.

### Shared files (no level holds two writers)

| File | Writers (level) |
| --- | --- |
| `internal/cli/init.go` | UL1 (1), UL2 (2), M5 (3) |
| `internal/cli/apply.go` | M2 (1), UL2 (2) |
| `internal/cli/config_publish.go` | M2 (1), CH1 (2), GM4 (3) |
| `internal/cli/sharedcfg.go` | M3 (1), CH1 (2), GM4 (3) |
| `internal/cli/publish_flags.go` | M2 (1), CH1 (2) |
| `internal/cli/init_layer_stage.go` | M2 (1), M5 (3) |
| `internal/cli/configcmd.go` | M4 (2), CH2 (3), CH3 (4) |
| `internal/apply/steps.go` | M3 (1), GM4 (3) |
| `internal/localcfg/localcfg.go` | GM1 (0), M3 (1) |
| `internal/blobx/blobx.go` | B1 (0), CH1 (2) |
| `internal/infra/updatelease.go` | UL1 (1), UL3 (2) |
| `internal/credsvc/personact.go` | GM2 (1), GM3 (2) |
| `docs/design/update-in-flight.md` | UL1 (1), UL2 (2), M5 (3) |
| `docs/gcp-live-checklist.md` | K1 (4), GM5 (5) |
| `plugin/skills/*` | UL1 (1, `update`), M6 (5, `working`) |

### What the graph read reports

`fugaro plan graph --plan docs/project-config-publishing/implementation-plan.md` reads 19 tasks in six
levels with no refusal, and prints:

`ready in 366–1557 min, no history yet for 12 tasks (19 tasks; tiers for 7, seeds for 12; from the cached history of 2026-11-22 07:25 UTC)`

That line is informational and reserves no budget: it is what the tiers and this machine's cached
history predict, and it moves as runs finish.

## 6. Checks the plan takes

Checks 1170–1179 reserved; 1170–1172 used (reconciliation §8). All owner-run, on a sandbox
installation, never `belong`; no agent runs any step of them. K1 writes 1170 and 1171, GM5 writes
1172.

## 7. Considered and declined

- A top-level `fugaro publish`, `pull` and `lock` family (D4074): `apply`, `config` and `project lease`
  already hold the subject.
- A pristine local base file (D4071): the versioned bucket already holds every base.
- Merging the policy node (D4070): it is derived from `<project>.yaml`, whose shared part now merges.
- A confirmation on `lease break` (R5): the no-prompt policy.
- The merge contract and the mirror-act contract: drafted, measured by the graph read, no gain (§5).
- A `--force` publish without a base (R7): the first publish adopts instead, so `fugaro update` needs
  no other step.

## 8. Number of runs and worst case

19 tasks, so 19 runs if each lands in one, plus the independent reviews the plan names (M2, M3, GM1
and every git-mirror task). The worst case is the estimate's upper bound in §5; it is a prediction,
not a budget, and the gateway's cap per run still governs each one.
