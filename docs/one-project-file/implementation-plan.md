# Implementation plan: one project file, identical to the bucket's

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go.
It is shaped by D4440 (byte-identical), D4441 (`intake` shared), D4442 (pending keys in
`<project>.local.yaml`) and D4443 (the merge guard against an older CLI's deletion).

## Conventions

- CLAUDE.md and the path rules the touched files load: `.claude/rules/tests.md` (every `*_test.go`),
  `.claude/rules/credentials-service.md` (`SECURITY.md`, `website/content/security.md`).
- `internal/cli` is opted into test labels (`docs/test-labels/map.json`): a new or changed test file
  there carries its `//fugaro:labels`.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and
  `go test ./internal/cli/ -run Docs` when a doc changes. Hermetic tests only (`internal/gcpfake`,
  `t.TempDir()`), with no secret-shaped literal.
- **Ask first:** any change to what the legacy `fugaro/config.yaml` carries (A1), or to the policy node.
- **Never:** add a confirmation step, bump the project document's `version` (F4), edit
  `.github/workflows`, or make a live cloud call from an agent.

## Global constraints and review focus

- A local key never reaches the bucket, and a document's local key never reaches a file (R3). Pinned by O2.
- An older CLI's deletion of a newly shared key does not stand (D4443). Pinned by O4.
- `fugaro update` from a 0.43.x-shaped installation converges with runs in flight, and
  `TestUpdateLeavesARunInFlightRunning` still passes. Pinned by F1.
- After a publish or a pull, `<project>.yaml` is byte-equal to the generation it records (R1). Pinned by O2.

## Slices and tasks

### Slice A: backup-prune

#### P1: prune Fugaro's own backups
- Acceptance: after `backupFile` writes, at most 10 `<path>.bak-<UTC>Z[-N]` files of that path remain:
  the newest by name, then N. Hand-named backups (`.bak-before-x`, `.bak`) are untouched. A failed
  removal is one warning line, and the write still succeeds (R11).
- Files: `internal/cli/init.go` (`backupFile`), `internal/cli/backup_prune.go` (new),
  `internal/cli/backup_prune_test.go` (new).
- Interfaces: none.
- Tests: `TestBackupPruneKeepsNewestTen`, `TestBackupPruneLeavesHandNamed`, `TestBackupPruneFailureWarns`.
- Command: `go test ./internal/cli/ -run 'TestBackupPrune' -count=1`
- Red step: `TestBackupPruneKeepsNewestTen` writes 12 backups and fails while 12 remain.
- Depends on: none.
- Commit: `cli: keep the newest 10 backups of a config file`
- Reviewer tier: standard.

### Slice B: one-file

#### K1: which file a key lives in
- Acceptance: `localcfg.KeyHome(key) (Home, bool)` returns `HomeProject` or `HomeLocal` for every
  top-level key of `Config`, following the spec's table with D4441 and D4442. A test fails when a
  field has no row. `localcfg.IsLocalKey` and `localcfg.NeverWritten` (`bucket_url`, `registry`, R10)
  are its two predicates. `LocalFile(name) (string, error)` returns `projects/<name>.local.yaml`, beside
  `LayerFile`. The old `ProjectKeys` table stays until F1.
- Files: `internal/localcfg/keyhome.go` (new), `internal/localcfg/keyhome_test.go` (new).
- Interfaces: produces `KeyHome`, `IsLocalKey`, `NeverWritten`, `LocalFile`.
- Tests: `TestKeyHomeCoversEveryField`, `TestKeyHomeLocalKeys`, `TestLocalFileName`.
- Command: `go test ./internal/localcfg/ -run 'TestKeyHome|TestLocalFileName' -count=1`
- Red step: `TestKeyHomeCoversEveryField` fails on an empty table.
- Depends on: none.
- Commit: `localcfg: which file each key of a project config lives in`
- Reviewer tier: opus with an independent review (`fugaro review --pr N`), because it decides that
  `intake` is published.

#### O1: the split and the overlay, as functions of a classifier
- Acceptance: `SplitLocal(doc []byte, isLocal func(string) bool) (project, local []byte, err error)`
  moves every local top-level key, and the sub-field `credentials_service.repo_claim_deployed_at`,
  into the local document. It keeps the project document's comments and order, and a value already in
  the local document wins (R4). `OverlayLocal(c *Config, local []byte) (*Config, error)` sets each key
  the local document holds. `SaveSplit(path, localPath string, c *Config, isLocal, neverWritten
  func(string) bool)` writes both files (the local one at mode 0600) and never writes a `neverWritten`
  key (R10). The classifier is a parameter, so O1 needs nothing of K1 and runs beside it.
- Files: `internal/localcfg/localfile.go` (new), `internal/localcfg/localfile_test.go` (new).
- Interfaces: produces `SplitLocal`, `OverlayLocal`, `SaveSplit`.
- Tests: `TestSplitLocalMovesKeys`, `TestSplitLocalKeepsComments`, `TestSplitLocalLocalWins`,
  `TestOverlayLocal`, `TestSaveSplitDropsNeverWritten`.
- Command: `go test ./internal/localcfg/ -run 'TestSplitLocal|TestOverlayLocal|TestSaveSplit' -count=1`
- Red step: `TestSplitLocalMovesKeys` fails before the body exists.
- Depends on: none (the classifier is a parameter).
- Commit: `localcfg: split a project file into its shared and local halves`
- Reviewer tier: standard.

#### O2: publish and pull move bytes
- Acceptance: ours is the file's bytes (`projectOurs` no longer calls `ProjectPart`). The merged bytes
  are written to the bucket and then, whole, to `<project>.yaml`, which replaces `projectWriteBack`'s
  key-by-key write (R2). `config pull` writes the published bytes when the working copy is clean.
  After either, the file is byte-equal to the recorded generation, comments included (R1). No
  respelling of cache prices (R6). `parseProjectDoc` drops a local key with one warning line and
  writes it nowhere (R3). A working copy that still holds a local key has it moved by O1's path before
  the publish. U1 is settled: the licence read either tolerates the newly shared keys or this task
  makes it.
- Files: `internal/cli/projectcfg_publish.go`, `internal/cli/config_status.go`,
  `internal/cli/sharedcfg.go`, `internal/cli/projectcfg_merge_test.go`,
  `internal/cli/config_status_test.go`, `internal/cli/projectcfg_bytes_test.go` (new).
- Interfaces: consumes K1 (`IsLocalKey`) and O1 (`SplitLocal`).
- Tests: `TestPublishFileIsBucketBytes`, `TestPullWritesBucketBytes`, `TestPublishKeepsComments`,
  `TestDocumentLocalKeyDropped`, `TestPublishKeepsCacheSpelling`.
- Command: `go test ./internal/cli/ -run 'TestPublishFileIsBucketBytes|TestPullWritesBucketBytes|TestPublishKeepsComments|TestDocumentLocalKeyDropped|TestPublishKeepsCacheSpelling|TestProjectConfig|TestConfigStatus' -count=1`
- Red step: `TestPublishFileIsBucketBytes` fails while a comment in the file is dropped from the bucket.
- Depends on: K1 (the table), O1 (the split).
- Commit: `cli: the project file is the published document, byte for byte`
- Reviewer tier: opus, because it is the publish path and the defence in R3.

#### O3: the agent's view and the update pin
- Acceptance: an agent session's converge, and `fugaro update`'s pinned read, use the bucket's current
  generation parsed as a document plus `OverlayLocal` of this machine's local file (R9). No call to
  `WithProjectKeysOf` is left. The agent behaviour of D4104 and D4105 is unchanged.
- Files: `internal/cli/agentview.go`, `internal/cli/init.go`, `internal/cli/init_compute.go`,
  `internal/cli/init_images.go`, `internal/cli/update_pin.go`, `internal/cli/update_pin_test.go`.
- Interfaces: consumes K1 (`LocalFile`) and O1 (`OverlayLocal`).
- Tests: the existing `TestUpdatePin*` and agent-view tests, plus `TestAgentViewIsBucketPlusLocal`.
- Command: `go test ./internal/cli/ -run 'TestUpdatePin|TestAgentView' -count=1`
- Red step: `TestAgentViewIsBucketPlusLocal` fails while the view still takes `user` from the document.
- Depends on: K1, O1 (it calls both).
- Commit: `cli: an agent's view is the published document and its own local file`
- Reviewer tier: opus, because it is the agent-session fence of D4103 to D4105.

#### O4: the merge rules for the move
- Acceptance: D4443. When the base holds one of `locations`, `intake`, `secret_expires`,
  `secret_rotation_days`, `issues` or `escalation`, and theirs lacks it, and theirs' `fugaro-version`
  is older than this release or missing, the key is kept from ours. A deletion written by this release
  stands. R5: a converge's publish resolves `locations`, `intake` and `credentials_service` as ours.
- Files: `internal/cli/projectcfg_guard.go` (new), `internal/cli/projectcfg_guard_test.go` (new),
  `internal/cli/projectcfg_publish.go` (the call in `mergeProject`).
- Interfaces: consumes O2's `mergeProject`.
- Tests: `TestOldWriterDeletionKept`, `TestNewWriterDeletionStands`, `TestUnknownWriterDeletionKept`,
  `TestConvergeKeysResolveOurs`.
- Command: `go test ./internal/cli/ -run 'TestOldWriterDeletion|TestNewWriterDeletion|TestUnknownWriterDeletion|TestConvergeKeysResolve' -count=1`
- Red step: `TestOldWriterDeletionKept` fails while the merge deletes `secret_expires`.
- Depends on: O2 (one file, `projectcfg_publish.go`).
- Commit: `cli: an older Fugaro's publish never deletes a newly shared key`
- Reviewer tier: standard.

#### O5: docs, settings and the security text
- Acceptance: SECURITY.md and `website/content/security.md` say that the intake address is published
  to the operator-only project document and refused in the legacy file (F9).
  `docs/project-layer.md` and `website/content/cli-reference.md` describe one file identical to the
  published document, `<project>.local.yaml`, and backup pruning, with no "personal key" wording left.
  `fugaro settings` names the file a local key was read from, and the `--json` layer stays `local`
  (R7). Check 1380 is added to `docs/gcp-live-checklist.md`.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/project-layer.md`,
  `website/content/cli-reference.md`, `internal/cli/settings_read.go`, `docs/gcp-live-checklist.md`.
- Interfaces: consumes K1 (`LocalFile`).
- Tests: `go test ./internal/cli/ -run 'Docs|TestSettingsReadLocalFile'`, and `npm run check` in `website/`.
- Command: `go test ./internal/cli/ -run 'Docs|TestSettingsReadLocalFile' -count=1 && (cd website && npm run check)`
- Red step: `TestSettingsReadLocalFile` fails while `user` is named as read from `<project>.yaml`.
- Depends on: K1 (the settings line names `LocalFile`).
- Commit: `docs: one project file, its local file, and the intake address published`
- Reviewer tier: opus (SECURITY.md).

#### F1: wire Load and Save, retire the key classes, the upgrade
- Acceptance: `localcfg.Load` overlays `<project>.local.yaml` (`OverlayLocal`), and `Save` writes
  through `SaveSplit` with `IsLocalKey` and `NeverWritten`. The `Intake` field comment says the key is
  published to the project document and never to the legacy file (F9). `projectkeys.go` and its test
  are deleted, so `ProjectPart`, `WithProjectKeysOf` and the personal/derived classes are gone, and
  their remaining tests are moved onto `KeyHome`. An installation at 0.43.x shape converges:
  `fugaro update` moves the local keys, publishes the newly shared keys and leaves `<project>.yaml`
  byte-equal to the published document, with runs in flight untouched (R8). The release notes'
  `### For operators` says "run `fugaro update`; teammates upgrade too".
- Files: `internal/localcfg/localcfg.go` (`Load`, `Save`, the `Intake` comment),
  `internal/localcfg/projectkeys.go` and `projectkeys_test.go` (deleted),
  `internal/cli/config_mirror_test.go`, `internal/cli/publish_metadata_test.go`,
  `internal/cli/sharedcfg_legacy_test.go`, `internal/runner/followup_test.go`,
  `internal/cli/update_one_file_test.go` (new), the unreleased release notes.
- Interfaces: ends the old API.
- Tests: `TestUpdateConvergesToOneFile`, `TestUpdateLeavesARunInFlightRunning`, and the moved tests.
- Command: `go test ./internal/cli/ -run 'TestUpdateConvergesToOneFile|TestUpdateLeavesARunInFlightRunning|TestConfigMirror|TestPublishMetadata|TestSharedLegacy' -count=1 && go test ./internal/localcfg/ ./internal/runner/ -run 'KeyHome|Followup|Load|Save' -count=1`
- Red step: `TestUpdateConvergesToOneFile` fails while `user` is still in `<project>.yaml` after the update.
- Depends on: K1, O1, O2, O3, O4, O5 (it deletes what O2 and O3 stop calling, and wires K1 to O1).
- Commit: `one project file: wire the local file, retire the key classes`
- Reviewer tier: opus.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | P1, K1, O1 |
| 1 | O2, O3, O5 |
| 2 | O4 |
| 3 | F1 |

Critical path, as `fugaro plan graph` reads it: K1 → O2 → O4 → F1 (four levels).

### Edges kept, and the break that was undone

- **O2, O3 on K1 and O1.** They call the table and the split or overlay. Both are small and run at
  level 0 side by side, because O1 takes the classifier as a parameter instead of reading K1.
- **O5 on K1.** The settings line names `LocalFile`.
- **O4 on O2.** Both write `projectcfg_publish.go`, and O4 hooks O2's merge.
- **F1 on all.** It deletes what O2 and O3 stop calling and wires K1 to O1.
- **Undone: a contract C1** (the table plus stubs of the split and overlay), with an integration task.
  `fugaro plan graph` read it as no gain: 3 tasks of weight 5.5 before, 4 of weight 6.5 after. The cut
  that does help, the classifier as a parameter, needs no contract.

### Shared files

| File | Writers (level) |
| --- | --- |
| `internal/cli/init.go` | P1 (0), O3 (1) |
| `internal/cli/projectcfg_publish.go` | O2 (1), O4 (2) |
| `internal/localcfg/localcfg.go` | F1 (3) |

No level holds two writers of one file.

## Checks the plan takes

- **Check 1380 (owner-run, after the release).** On `sandbox`: `fugaro update`, then
  `cmp <(gcloud storage cat gs://fugaro-runs-fugaro-sandbox/fugaro/project-config.yaml) ~/.config/fugaro/projects/sandbox.yaml`
  prints nothing. `~/.config/fugaro/projects/sandbox.local.yaml` holds `user` and the generation
  records. `ls ~/.config/fugaro/projects/sandbox.yaml.bak-2* | wc -l` is 10 or fewer.

## After-deploy steps

The release notes' `### For operators`: run `fugaro update`; teammates upgrade too (F1). Nothing else.

## Considered and declined

- **A version bump to fence older CLIs**: jobs on older images would refuse the document (F4).
- **`<project>.pending.json` for the pending keys**: D4442.
- **A setting for the backup count**: R11.
