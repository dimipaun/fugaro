# Implementation plan: one project file, identical to the bucket's

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go.
It is shaped by D4483 (byte-identical), D4484 (`intake` shared), D4485 (pending keys in
`<project>.local.yaml`), D4486 (the merge guard against an older CLI's deletion) and D4487 (the intake
host must be `.run.app`). Reshaped after review round 1: the read and write seam (R13) comes before
the publish work.

## Conventions

- CLAUDE.md and the path rules the touched files load: `.claude/rules/tests.md` (every `*_test.go`),
  `.claude/rules/credentials-service.md` (`SECURITY.md`, `website/content/security.md`), `.claude/rules/website.md` (`website/**`).
- `internal/cli` is opted into test labels (`docs/test-labels/map.json`): a new or changed test file
  there carries its `//fugaro:labels`, and a new source file with no glob gets a map entry.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and
  `go test ./internal/cli/ -run Docs` when a doc changes. Hermetic tests only (`internal/gcpfake`,
  `t.TempDir()`), with no secret-shaped literal.
- **Ask first:** any change to what the legacy `fugaro/config.yaml` carries (A1), or to the policy node.
- **Never:** add a confirmation step, bump the project document's `version` (F4), edit
  `.github/workflows`, or make a live cloud call from an agent.

## Global constraints and review focus

- A local key never reaches the bucket, and a document's local key never reaches a file (R3). Pinned by O2.
- A project key in `<project>.local.yaml` is refused, never overlaid (R14). Pinned by O1, S1 and O3.
- An older CLI's deletion of a newly shared key does not stand, on a publish or a pull (D4486, R12).
  Pinned by O4.
- Every reader and writer of `<project>.yaml` goes through the seam (R13). Pinned by S2's allowlist test.
- `fugaro update` from a 0.43.x-shaped installation converges with runs in flight, and
  `TestUpdateLeavesARunInFlightRunning` still passes. Pinned by F1.
- After a publish or a pull, `<project>.yaml` is byte-equal to the generation it records, apart from
  R1's exception. Pinned by O2.

## Slices and tasks

### Slice A: backup-prune

#### P1: prune Fugaro's own backups
- Acceptance: after `backupFile` writes, at most 10 `<path>.bak-<UTC>Z[-N]` files of that path remain,
  the newest by timestamp, then by N as a number (`-10` after `-9`). `fugaro update` prunes every
  backup group in `projects/` once at its start. Hand-named backups (`.bak-before-x`, `.bak`) are never
  touched. A failed removal is one warning line, and the write still succeeds (R11).
- Files: `internal/cli/init.go` (`backupFile`), `internal/cli/backup_prune.go` (new),
  `internal/cli/backup_prune_test.go` (new), `internal/cli/update.go` (the one call),
  `docs/test-labels/map.json` (a glob for the new file).
- Interfaces: none.
- Tests: `TestBackupPruneKeepsNewestTen`, `TestBackupPruneOrdersSuffixNumerically`,
  `TestBackupPruneLeavesHandNamed`, `TestBackupPruneFailureWarns`, `TestUpdatePrunesBackupGroups`.
- Command: `go test ./internal/cli/ -run 'TestBackupPrune|TestUpdatePrunesBackupGroups' -count=1`
- Red step: `TestBackupPruneKeepsNewestTen` writes 12 backups and fails while 12 remain.
- Depends on: none.
- Commit: `cli: keep the newest 10 backups of a config file`
- Reviewer tier: standard.

### Slice B: one-file

#### K1: which file a key lives in
- Acceptance: `localcfg.KeyHome(key) (Home, bool)` returns `HomeProject` or `HomeLocal` for every
  top-level key of `Config`, following the spec's table with D4484 and D4485. A test fails when a field
  has no row. `localcfg.IsLocalKey` and `localcfg.NeverWritten` (`bucket_url`, `registry`, R10) are its
  two predicates, and the sub-field `credentials_service.repo_claim_deployed_at` is local.
  `LocalFile(getenv, name) (string, error)` returns `projects/<name>.local.yaml`, beside `LayerFile`. The old
  `ProjectKeys` table stays until F1.
- Files: `internal/localcfg/keyhome.go` (new), `internal/localcfg/keyhome_test.go` (new).
- Interfaces: produces `KeyHome`, `IsLocalKey`, `NeverWritten`, `LocalFile`.
- Tests: `TestKeyHomeCoversEveryField`, `TestKeyHomeLocalKeys`, `TestLocalFileName`.
- Command: `go test ./internal/localcfg/ -run 'TestKeyHome|TestLocalFileName' -count=1`
- Red step: `TestKeyHomeCoversEveryField` fails on an empty table.
- Depends on: none.
- Commit: `localcfg: which file each key of a project config lives in`
- Reviewer tier: opus with an independent review (`fugaro review --pr N`), because it decides that
  `intake` is published.

#### O1: the split and the join, as functions of a classifier
- Acceptance: `SplitLocal(doc []byte, isLocal func(string) bool) (project, local []byte, err error)`
  moves every local top-level key, and the local sub-field, into the local document. It keeps the
  project document's comments and order (R4).
  `JoinLocal(project, local []byte, isLocal func(string) bool) ([]byte, error)` returns one document, and a local key's value wins over the project's (R4). It
  refuses a key of the local document that `isLocal` rejects, naming it, and admits `credentials_service` only with `repo_claim_deployed_at` as its sole key (R14). Both take the classifier
  as a parameter, so O1 needs nothing of K1 and runs beside it.
- Files: `internal/localcfg/localfile.go` (new), `internal/localcfg/localfile_test.go` (new).
- Interfaces: produces `SplitLocal`, `JoinLocal`.
- Tests: `TestSplitLocalMovesKeys`, `TestSplitLocalKeepsComments`, `TestSplitLocalLocalWins`,
  `TestJoinLocalRefusesProjectKey`, `TestJoinLocalRefusesCredentialsServiceURL`, `TestSplitJoinRoundTrip`.
- Command: `go test ./internal/localcfg/ -run 'TestSplitLocal|TestJoinLocal|TestSplitJoin' -count=1`
- Red step: `TestSplitLocalMovesKeys` fails before the body exists.
- Depends on: none.
- Commit: `localcfg: split a project file into its shared and local halves`
- Reviewer tier: standard.

#### S1: the read and write seam, and the whole-config writers
- Acceptance: `localcfg.ReadConfigFile(path)` returns `JoinLocal` of `<project>.yaml` and
  `<project>.local.yaml`, with `IsLocalKey`. `localcfg.WriteConfigFile(path, data)` writes `SplitLocal`'s
  halves (the local one at mode 0600) and never adds a `NeverWritten` key; one the file already holds is kept (R13, R10). `localcfg.Load`
  reads through `ReadConfigFile`. The four whole-config writers (`initRun.writeLocalConfig`,
  `optProjectIn`, `userSave`, `restoreRun.writeConfig`) back up and write through `WriteConfigFile`. A
  file from before the move has its local keys moved on its next write (R4). The local half is written first (R18). Unknown top-level keys of the project half are set aside before the strict decode, with one warning line, and carried through on a write (R16). `init.go`'s `nameFromOutputs`, `newProjectConfig`, `refreshLocalOptIn` and `writeConfig` go through the seam. `validIntakeURL` also requires a `.run.app` host (D4487).
- Files: `internal/localcfg/localcfg.go` (`Load`, `validIntakeURL`), `internal/localcfg/configfile.go`
  (new), `internal/localcfg/configfile_test.go` (new), `internal/cli/init.go` (`writeLocalConfig`),
  `internal/cli/init_orchestrator_stage.go`, `internal/cli/user.go`, `internal/cli/restore.go`,
  `internal/cli/agentview_sources_test.go` (the entries for these writers).
- Interfaces: consumes K1 and O1; produces `ReadConfigFile`, `WriteConfigFile`.
- Tests: `TestLoadJoinsLocalFile`, `TestWriteConfigFileSplits`, `TestOldFileMovesLocalKeysOnWrite`,
  `TestWriteDropsNeverWritten`, `TestLocalFileProjectKeyRefused`, `TestIntakeURLMustBeRunApp`, `TestUnknownProjectKeyIgnoredOnLoad`, `TestWriteCarriesUnknownKeys`, `TestWriteLocalHalfFirst`, and the existing `TestUser*`, `TestRestore*` and `TestSetup*`.
- Command: `go test ./internal/localcfg/ -run 'TestLoadJoins|TestWriteConfigFile|TestOldFileMoves|TestWriteDrops|TestLocalFileProjectKey|TestIntakeURL|TestUnknownProjectKey|TestWriteCarries|TestWriteLocalHalf' -count=1 && go test ./internal/cli/ -run 'TestUser|TestRestore|TestSetup|TestEveryConfigWriteIsAllowlisted|TestEveryStageReadGoesThroughTheLoader' -count=1`
- Red step: `TestWriteConfigFileSplits` fails while `user` is still written to `<project>.yaml`.
- Depends on: K1 (the table), O1 (the split and the join).
- Landed as #5963 with its Files widened by the readers and writers its reviews found: `accounts_rm.go`, `apply.go`, `budget_stops.go`, `config_publish.go`, `creds_bitbucket.go`, `creds_rm.go`, `image_catalog.go`, `init_compute.go`, `init_credentials.go`, `init_images.go`, `init_layer_stage.go`, `init_policy_migrate.go`, `init_policy_publish.go`, `init_stages.go`, `project_enroll_bulk.go`, `project_enroll_converge.go`, `projectcfg_publish.go`, `secrets_rm.go`, `settings_read.go`, `settings_set.go`, `settings_write.go`, `update_budget_off.go`, `update_in_flight.go`, `update_model_prices.go`, `update_pool_principal.go`, `update_profile_keys.go`, `update_proxy_key.go`, `update_repo_records.go`, `update_routing_migrate.go` (all `internal/cli/`).
- Commit: `localcfg: one read and one write for the project file and its local half`
- Reviewer tier: opus (the intake host rule).

#### S2: every other reader and writer through the seam
- Acceptance: every direct read of `<project>.yaml` in `loaderReadAllow` and every `yamledit` writer of
  it goes through `ReadConfigFile` and `WriteConfigFile`. That covers `policy_generation`,
  `layer_generation`, `node_removals`, `rigor_pending`, `repo_claim_deployed_at`, `setup_pending`,
  `update_check`, `commit_name`, `commit_email`, `user`, `orchestrator_daemon`, `secret_*`,
  `escalation` and `issues`. The exceptions are the files O2, O3 and O5 own (`projectcfg_publish.go`,
  `config_status.go`, `config_rollback.go`, `sharedcfg.go`, `agentview.go`, `init_compute.go`,
  `init_images.go`, `update_pin.go`, `settings_read.go`) and `init.go`, which S1 and O3 own.
  It also covers `applySettingsEdit` (`settings_write.go`) and the update steps in `update_budget_off.go`, `update_catalog_guard.go`, `update_release13.go` and `update_layer_routing.go` (F25). `agentview_sources_test.go` names the seam and fails on a new direct read or write, including a raw `os.ReadFile` or `writeFileAtomic` of the config path. A `settings set commit_name` lands in the local file. Mechanical, and over five files: one reviewable
  pattern applied file by file.
- Files (all under `internal/cli/`): `accounts_add.go`, `accounts_alias.go`, `accounts_craft.go`, `accounts_pool.go`, `accounts_rm.go`, `accounts_switch.go`, `backends.go`, `chain.go`, `config_list.go`, `config_publish.go`, `creds_bitbucket.go`, `creds_rm.go`, `doctor.go`, `escalation.go`, `image_catalog.go`, `image_refresh_steps.go`, `init_credentials.go`, `init_layer_stage.go`, `init_new_machine.go`, `init_policy_migrate.go`, `init_policy_publish.go`, `init_project.go`, `init_stages.go`, `models_add.go`, `models_write.go`, `orchestrator_all.go`, `project.go`, `project_enroll_bulk.go`, `project_enroll_converge.go`, `project_repos_rm.go`, `rigor_floor.go`, `routing.go`, `secrets.go`, `secrets_expiry.go`, `secrets_rm.go`, `settings_set.go`, `settings_write.go`, `update_budget_off.go`, `update_catalog_guard.go`, `update_layer_routing.go`, `update_model_prices.go`, `update_pool_principal.go`, `update_profile_keys.go`, `update_proxy_key.go`, `update_release13.go`, `update_routing_migrate.go`, `workspace.go`, `workspace_project_rm.go`, `workspace_wiring.go`, `agentview_sources_test.go`.
- Interfaces: consumes S1.
- Tests: `TestConfigReadsGoThroughTheSeam` (in `agentview_sources_test.go`), `TestSettingsSetLocalKeyLandsInLocalFile`, the existing `TestEveryStageReadGoesThroughTheLoader` and `TestEveryConfigWriteIsAllowlisted`, and the existing tests of each touched command.
- Command: `go test ./internal/cli/ -run 'TestConfigReadsGoThroughTheSeam|TestEveryStageReadGoesThroughTheLoader|TestEveryConfigWriteIsAllowlisted|TestSettingsSet|TestAccounts|TestSecrets|TestEscalation|TestPolicyPublish|TestUpdate[A-Za-z]*Layer|TestConfigPublish' -count=1`
- Red step: `TestSettingsSetLocalKeyLandsInLocalFile` fails while `applySettingsEdit` writes `commit_name` to `<project>.yaml`.
- Also carries what S1's reviews left it (#5963): a test per call site of the apply and bulk-enrolment bases; the budget-off test asserts the local half; `agentMinimalWrite` stops parsing strictly; the raw readers `update_release13`, `update_catalog_guard`, `applyPolicyReseed`, `importPolicyNodeCloneURLs`, `doctor.go` and `unadmitted_repos.go` go through the seam; a local key removed from a pre-split file no longer reappears after a crash between the two writes; `init_project.go` (~775) backs up a stray local half before it replaces it; a local half holding a key this release does not know is not refused as a project key.
- Depends on: S1 (the seam).
- Commit: `cli: every reader and writer of the project file goes through one seam`
- Reviewer tier: standard.

#### O2: publish and pull move bytes
- Acceptance: ours is the file's project half (`projectOurs` no longer calls `ProjectPart`). The merged
  bytes are written to the bucket and then, whole, to `<project>.yaml`, replacing
  `projectWriteBack`'s key-by-key write (R2). `config pull` writes the published bytes when the working
  copy is clean, and `config rollback` takes the same path. After either, the file is byte-equal to the
  recorded generation, comments included (R1). No respelling of cache prices (R6). A document from the bucket that carries a local or `NeverWritten` key has the key dropped, with one warning line naming it, on the bootstrap, the agent view, a pull and a publish; it is never written to a file and never stops an update (R3). `projectFirstDocument`,
  `withoutUnknownKeys`, `projectKeyTexts` and `parseProjectDoc` use `KeyHome` instead of `ProjectPart`
  or `ProjectKeyOf`. A file with YAML anchors or tags is a publish skip with one warning line (F19). `projectOurs` no longer edits the document: `registry_host`, `batch.secrets` and `batch.opt_in` are the converge's edits to the file (R19). The tests' personal-key fixtures (`projPersonalKeys`) in `projectcfg_merge_test.go` and `config_status_test.go` move into a local file.
- Files: `internal/cli/projectcfg_publish.go`, `internal/cli/config_status.go`,
  `internal/cli/config_rollback.go`, `internal/cli/sharedcfg.go`, `internal/cli/projectcfg_merge_test.go`,
  `internal/cli/config_status_test.go`, `internal/cli/projectcfg_bytes_test.go` (new),
  `internal/cli/agentview_sources_test.go` (the entries for these files).
- Interfaces: consumes K1 and S1.
- Tests: `TestPublishFileIsBucketBytes`, `TestPullWritesBucketBytes`, `TestPublishKeepsComments`,
  `TestDocumentLocalKeyDroppedOnPull`, `TestUpdateNotStoppedByDocumentLocalKey`, `TestBootstrapDropsDocumentLocalKey`,
  `TestPublishKeepsCacheSpelling`, `TestRollbackWritesBucketBytes`, `TestPublishUploadsFileUnchanged`, and the existing `TestStatus*`, `TestDiff*`, `TestPullMergesIntoTheWorkingCopy`,
  `TestProjectPublishCallsTheMirror`, `TestPublishWritesMetadata`, `TestBootstrap*`, `TestLegacy*`.
- Command: `go test ./internal/cli/ -run 'TestPublishFileIsBucketBytes|TestPullWritesBucketBytes|TestPublishKeepsComments|TestDocumentLocalKey|TestUpdateNotStoppedByDocumentLocalKey|TestBootstrap|TestPublishKeepsCacheSpelling|TestRollback|TestProjectConfig|TestStatus|TestDiff|TestPullMerges|TestPublishUploadsFileUnchanged|TestProjectPublishCallsTheMirror|TestPublishWritesMetadata|TestLegacy|TestConfigReadsGoThroughTheSeam' -count=1`
- Red step: `TestPublishFileIsBucketBytes` fails while a comment in the file is dropped from the bucket.
- Depends on: S2 (`agentview_sources_test.go`; every other writer must be on the seam before the
  publish writes the file whole).
- Commit: `cli: the project file is the published document, byte for byte`
- Reviewer tier: opus, because it is the publish path and R3's defence.

#### O3: the agent's view and the update pin
- Acceptance: an agent session's converge, and `fugaro update`'s pinned read, use the bucket's current
  generation joined with this machine's local file through `JoinLocal` (R9, R14).
  `unpublishedProjectKeys` and `agentMinimalWrite` (`update_pin.go`) work on project halves through `KeyHome`. While the bucket's current generation predates `moveRelease` (or carries no version) and lacks a newly shared key, the view keeps it from `<project>.yaml` (R17). The personal-key fixtures in `update_pin_test.go` move into a local file. No call to
  `WithProjectKeysOf` or `ProjectPart` is left in these files. The agent behaviour of D4104 and D4105
  is unchanged.
- Files: `internal/cli/agentview.go`, `internal/cli/init.go` (the converge's view),
  `internal/cli/init_compute.go`, `internal/cli/init_images.go`, `internal/cli/update_pin.go`,
  `internal/cli/update_pin_test.go`, `internal/cli/agentview_sources_test.go` (the entries for these files).
- Interfaces: consumes O1 (`JoinLocal`) and K1.
- Tests: the existing `TestUpdatePin*`, `TestAgent*Pull*`, `TestEveryStageReadGoesThroughTheLoader` and `TestEveryConfigWriteIsAllowlisted`, plus `TestAgentViewIsBucketPlusLocal`, `TestAgentViewRefusesProjectKeyInLocalFile` (with a `credentials_service.url` case) and `TestAgentViewKeepsUnpublishedSharedKey`.
- Command: `go test ./internal/cli/ -run 'TestUpdatePin|TestAgent|TestEveryStageReadGoesThroughTheLoader|TestEveryConfigWriteIsAllowlisted|TestConfigReadsGoThroughTheSeam' -count=1`
- Red step: `TestAgentViewRefusesProjectKeyInLocalFile` fails while a `budget` in the local file reaches the view.
- Depends on: O2 (`agentview_sources_test.go`, one file).
- Commit: `cli: an agent's view is the published document and its own local file`
- Reviewer tier: opus, because it is the agent-session fence of D4103 to D4105.

#### O4: the merge rules for the move
- Acceptance: D4486 and R12. When the base held one of `locations`, `intake`, `secret_expires`,
  `secret_rotation_days`, `issues` or `escalation` and the document read lacks it, the guard lists the
  versions after the base and judges the first one that lacks the key. If it has a `fugaro-version` older than the constant `moveRelease`, or
  missing, or not a release, the key is kept from ours, with one line naming the key and the writer.
  This runs on the publish merge and on the clean pull. A deletion written at or after `moveRelease`
  stands. R5: a converge's publish resolves `locations`, `intake` and `credentials_service` as ours only
  for a key it read from the cloud in this run. R15: for the six keys, a base that lacks the key and two differing values resolve to theirs, with the value listed, never a conflict; for a key R5 covers that was read this run, R5 wins. When `ListVersions` fails, the guard keeps ours and prints one line naming the failure (R12).
- Files: `internal/cli/projectcfg_guard.go` (new), `internal/cli/projectcfg_guard_test.go` (new),
  `internal/cli/projectcfg_publish.go` (the call in `mergeProject`), `internal/cli/config_status.go`
  (the call on the clean pull).
- Interfaces: consumes O2's `mergeProject` and pull.
- Tests: `TestOldWriterDeletionKept`, `TestOldWriterDeletionKeptOnPull`, `TestPostMoveDeletionStands`,
  `TestUnknownWriterDeletionKept`, `TestDevWriterDeletionKept`, `TestConvergeKeysResolveOursOnlyWhenRead`, `TestFirstSharedValueTheirsWins`, `TestGuardKeepsOursWhenListFails`, `TestPostMoveDeletionStandsAfterOldPublish`, `TestFreshConvergeKeyBeatsFirstPublish`.
- Command: `go test ./internal/cli/ -run 'TestOldWriterDeletion|TestPostMoveDeletion|TestUnknownWriterDeletion|TestDevWriterDeletion|TestConvergeKeysResolve|TestFirstSharedValue|TestGuardKeepsOurs|TestFreshConvergeKey' -count=1`
- Red step: `TestOldWriterDeletionKept` fails while the merge deletes `secret_expires`.
- Depends on: O2 (two files, `projectcfg_publish.go` and `config_status.go`).
- Commit: `cli: an older Fugaro's publish never deletes a newly shared key`
- Reviewer tier: opus (it decides whether `intake` is kept).

#### O5: docs, settings and the security text
- Acceptance: `SECURITY.md` and `website/content/security.md` say that the intake address is published
  to the operator-only project document, must be a `.run.app` host, and is refused in the legacy file (F9, D4487). They also say the limit: the rule does not tie the address to this installation's own service. `docs/project-layer.md` and `website/content/cli-reference.md` describe one file
  identical to the published document, `<project>.local.yaml`, and backup pruning, with no "personal
  key" wording left. `fugaro settings` names the file a local key was read from, and the `--json`
  layer stays `local` (R7). Check 1380 is added to `docs/gcp-live-checklist.md`.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/project-layer.md`,
  `website/content/cli-reference.md`, `internal/cli/settings_read.go`, `docs/gcp-live-checklist.md`.
- Interfaces: consumes K1 (`LocalFile`) and S1 (`ReadConfigFile`).
- Tests: `TestSettingsReadLocalFile`, the Docs tests, and `npm run check` in `website/`.
- Command: `go test ./internal/cli/ -run 'Docs|TestSettingsReadLocalFile' -count=1 && (cd website && npm run check)`
- Red step: `TestSettingsReadLocalFile` fails while `user` is named as read from `<project>.yaml`.
- Depends on: S1 (the seam it reads through).
- Commit: `docs: one project file, its local file, and the intake address published`
- Reviewer tier: opus (SECURITY.md).

#### F1: retire the key classes, and the upgrade
- Acceptance: `projectkeys.go` and its test are deleted, so `ProjectPart`, `WithProjectKeysOf`,
  `ProjectKeyOf` and the personal/derived classes are gone, and their remaining tests are moved onto
  `KeyHome`. The `Intake` field comment says the key is published to the project document and never
  to the legacy file (F9). An installation at 0.43.x shape converges: `fugaro update` moves the local
  keys, publishes the newly shared keys and leaves `<project>.yaml` byte-equal to the published
  document, with runs in flight untouched (R8). A managed agent session's first update keeps the six keys in its view (R17), with a test. A backlog item records the removal of D4486's guard (R12). The release notes' `### For operators` says "run `fugaro update`".
- Files: `internal/localcfg/projectkeys.go` and `projectkeys_test.go` (deleted),
  `internal/localcfg/localcfg.go` (the `Intake` comment), `internal/cli/config_mirror_test.go`,
  `internal/cli/publish_metadata_test.go`, `internal/cli/sharedcfg_legacy_test.go`, `internal/cli/update_one_file_test.go` (new), a new `docs/backlog/` item, the unreleased
  release notes.
- Interfaces: ends the old API.
- Tests: `TestUpdateConvergesToOneFile`, `TestAgentUpdateKeepsSharedKeys`, `TestUpdateLeavesARunInFlightRunning`, and the moved tests.
- Command: `go test ./internal/cli/ -run 'TestUpdateConvergesToOneFile|TestAgentUpdateKeepsSharedKeys|TestUpdateLeavesARunInFlightRunning|TestProjectPublishCallsTheMirror|TestPublishWritesMetadata|TestBootstrap|TestLegacy|Backlog' -count=1 && go test ./internal/localcfg/ -run 'KeyHome' -count=1`
- Red step: `TestUpdateConvergesToOneFile` fails while `user` is still in `<project>.yaml` after the update.
- Depends on: O3, O4, O5 (it deletes what they stop calling), P1 (the update prunes).
- Commit: `one project file: retire the key classes, converge an older installation`
- Reviewer tier: opus.

### Slice C: repos-rename (added 2026-12-18; reconciliation §10, D4480–D4482)

**Not approved.** The approval of the rest of this plan does not cover N1–N3.

#### N1: rename the project layer to the repo settings, and move it
- Acceptance: `localcfg.ReposFile` returns `projects/<name>.repos.yaml` (`LayerFile` is gone).
  `config.ReposKey` is `fugaro/project-repos.yaml` and `config.ReposCopyKey(slug)` is
  `builds/<slug>/project-repos.yaml`. `fugaro config layer` is `fugaro config repos`;
  `fugaro image render`'s `--layer-bucket`, `--layer-slug` and `--layer-sha256` are `--repos-bucket`,
  `--repos-slug` and `--repos-sha256`, and `images/derived/cloudbuild.yaml` passes the new flags. The
  layer cache directory is `project-repos/`. Go identifiers say `Repos` where they named this artifact
  (`ParseProjectLayer`, `LayerMaxBytes`, `readLayerFile`, `publishLayer`, …), never where "layer" is a
  rank of the merge (R21). `schemas/project-layer.schema.json` is `schemas/project-repos.schema.json`.
  The D4481 wire names are unchanged. `fugaro update` moves the file and the objects (R20). The IAM
  condition and the config mirror file follow (R23). User-facing lines say "repo settings".
- Files: `internal/config/layer.go`, `internal/config/resolve.go`, `internal/config/ab.go`,
  `internal/localcfg/localcfg.go`, `internal/localcfg/layercache.go`, `internal/cli/*layer*.go`,
  `internal/cli/config_publish.go`, `internal/cli/config_status.go`, `internal/cli/image.go`,
  `internal/cli/init.go`, `internal/cli/update_repos_move.go` (new), `internal/credsvc/configmirror.go`,
  `deploy/terraform/gcp/modules/installation/credentials.tf` and its `.tftest.hcl`,
  `images/derived/cloudbuild.yaml`, `schemas/`, `website/content/cli-reference.md` (generated), and the
  touched packages' tests.
- Interfaces: consumes F1's finished seam; produces `ReposFile`, `ReposKey`, `ReposCopyKey`.
- Tests: `TestUpdateMovesLayerFile`, `TestUpdateKeepsReposFileWhenBothExist`,
  `TestUpdateMovesLayerObject`, `TestUpdateMergesBeforeMove`, `TestConfigReposCommand`, the renamed
  `TestConfigLayer*`, `TestImageRender*` and `TestConfigMirror*`, and the terraform test.
- Command: `go test ./internal/cli/ -run 'TestUpdateMoves|TestUpdateKeepsReposFile|TestUpdateMergesBeforeMove|TestConfigRepos|TestImageRender|TestConfigMirror|TestConfigPublish|TestUpdateLeavesARunInFlightRunning' -count=1 && go test ./internal/config/ ./internal/localcfg/ ./internal/credsvc/ -count=1 && go test -tags terraform ./internal/infra/... -run Credentials -count=1`
- Red step: `TestUpdateMovesLayerFile` fails while `.layer.yaml` is still read.
- Depends on: F1 (`localcfg.go`, `config_status.go`, `init.go` and the update path).
- Commit: `cli: the project layer is the project's repo settings`
- Reviewer tier: opus (the IAM condition and the move).

#### N2: the current docs and the website
- Acceptance: `docs/project-layer.md` is `docs/repo-settings.md`, and every link to it follows
  (`website/src/pages/docs.astro`, `website/src/components/Benefits.astro`). `README.md`, `SECURITY.md`,
  `website/content/security.md` and the current docs (`docs/*.md`: `multi-model`, `release`, `recipes`,
  `gcp-setup`, `gcp-live-checklist`, `project-claude-accounts`, `troubleshooting-for-agents`,
  `rigor-modes`, `triage`) say "repo settings", `<project>.repos.yaml` and `fugaro config repos`.
  Merged specs and plans are not edited (R21). Pinned sentences change with their tests.
- Files: the docs above, the two website links, `internal/cli/docs_*_test.go`, `website/test/*.mjs`.
- Interfaces: consumes N1's command name.
- Tests: the Docs tests and `npm run check` in `website/`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: a Docs test that names `docs/repo-settings.md` fails before the move.
- Depends on: N1 (the command and file names the docs cite).
- Commit: `docs: the project layer is the project's repo settings`
- Reviewer tier: opus (`SECURITY.md`).

#### N3: the plugin skills
- Acceptance: `plugin/skills/**` say "repo settings", `<project>.repos.yaml` and `fugaro config repos`;
  the plugin tests that check named commands and flags pass.
- Files: `plugin/skills/**`, `plugin/setup_skill_test.go`, `plugin/parallelism_decoupling_test.go`.
- Interfaces: consumes N1's command name.
- Tests: `go test ./plugin/...`.
- Command: `go test ./plugin/... -count=1`
- Red step: the plugin's command check fails on `fugaro config repos` before N1.
- Depends on: N1.
- Commit: `plugin: the project layer is the project's repo settings`
- Reviewer tier: opus (plugin skills).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | P1, K1, O1 |
| 1 | S1 |
| 2 | S2, O5 |
| 3 | O2 |
| 4 | O3, O4 |
| 5 | F1 |
| 6 | N1 |
| 7 | N2, N3 |

Critical path, as `fugaro plan graph` reads it: K1 → S1 → S2 → O2 → O3 → F1 (six levels; O4 runs beside O3).

### Edges kept, and the break that was undone

- **S1 on K1 and O1.** The seam calls the table and the split. K1 and O1 run side by side, because O1
  takes the classifier as a parameter.
- **S2 on S1, and O5 on S1.** They call the seam.
- **O2 on S2.** Both write `agentview_sources_test.go`. Also, every writer must be on the seam before
  the publish writes the file whole, or a local key written by an unrouted writer would be published.
- **O3 on O2.** Both write `agentview_sources_test.go`.
- **O4 on O2.** Both write `projectcfg_publish.go` and `config_status.go`, and O4 hooks O2's merge and pull.
- **F1 on O3, O4, O5 and P1.** It deletes what they stop calling, and its upgrade test covers the
  prune and the guard.
- **Undone: a contract C1** (the table plus stubs of the split and the overlay), with an integration
  task. `fugaro plan graph` read it as no gain. The cut that helps, the classifier as a parameter,
  needs no contract. The order at levels 3 and 4 comes from shared files and from R3's ordering
  (behaviour), not from an interface, so no contract breaks it.

### Shared files

| File | Writers (level) |
| --- | --- |
| `internal/cli/init.go` | P1 (0), S1 (1), O3 (4) |
| `internal/localcfg/localcfg.go` | S1 (1), F1 (5) |
| `internal/cli/agentview_sources_test.go` | S1 (1), S2 (2), O2 (3), O3 (4) |
| `internal/cli/projectcfg_publish.go` | O2 (3), O4 (4) |
| `internal/cli/config_status.go` | O2 (3), O4 (4) |

No level holds two writers of one file.

## Checks the plan takes

- **Check 1380 (owner-run, after the release).** On `sandbox`: `fugaro update`, then
  `cmp <(gcloud storage cat gs://fugaro-runs-fugaro-sandbox/fugaro/project-config.yaml) ~/.config/fugaro/projects/sandbox.yaml`
  prints nothing. `~/.config/fugaro/projects/sandbox.local.yaml` holds `user` and the generation
  records. `ls ~/.config/fugaro/projects/sandbox.yaml.bak-2* | wc -l` is 10 or fewer.

- **Check 1381 (owner-run, after the release).** On `sandbox`: `fugaro update`, then
  `ls ~/.config/fugaro/projects/sandbox.layer.yaml` fails, `~/.config/fugaro/projects/sandbox.repos.yaml` exists,
  `gcloud storage ls gs://fugaro-runs-fugaro-sandbox/fugaro/project-repos.yaml` lists it and
  `gcloud storage ls gs://fugaro-runs-fugaro-sandbox/fugaro/project-layer.yaml` fails.

## After-deploy steps

The release notes' `### For operators`: run `fugaro update` (F1). Nothing else.

## Considered and declined

- **A version bump to fence older CLIs:** jobs on older images would refuse the document (F4).
- **`<project>.pending.json` for the pending keys:** D4485.
- **A setting for the backup count:** R11.
- **One task per reader or writer:** S2 is one mechanical pattern over many files, and the allowlist
  test that proves it is one file.
