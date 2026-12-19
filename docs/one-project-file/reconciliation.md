# One project file: reconciliation

Checked against `origin/main` at `449273308d` on 2026-12-18; amended after review rounds 1 to 3 the same day. **Where this document disagrees with
[spec.md](spec.md), this document wins.** Nothing here is implemented, and no task is approved.

## 1. Capability map (approved by the owner, 2026-12-18)

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `backup-prune` | Keep the newest 10 Fugaro-written backups per file; never touch a hand-named one | none |
| `one-file` | `<project>.yaml` byte-identical to `fugaro/project-config.yaml`; the local keys in `<project>.local.yaml`; the upgrade in `fugaro update` | none |
| `repos-rename` | The project layer becomes the project's repo settings: `<project>.repos.yaml`, `fugaro/project-repos.yaml`, `fugaro config repos` (added 2026-12-18, §10) | `one-file` |

`backup-prune` and `one-file` build side by side; `repos-rename` follows `one-file`.

## 2. Assumptions

- **A1.** "The shared file" is `fugaro/project-config.yaml` (`infra.ProjectConfigObject`). The
  legacy `fugaro/config.yaml` (`infra.SharedConfigObject`, built by `localcfg.Shared`) is out of
  scope and keeps its own filter, as the spec says.
- **A2.** Only operators write the runs bucket's `fugaro/` prefix (`docs/bucket-iam/spec.md` §3), as
  project-config-publishing's A2 already assumes.
- **A3.** "Byte-identical" holds at rest: when `fugaro config status` reports nothing unpublished for
  the project document (F5).
- **A4.** `<project>.local.yaml` is this machine's own, written and read by one binary end to end.

## 3. What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The key classes | `localcfg.ProjectKeys` (`internal/localcfg/projectkeys.go`, D4101): project, personal, derived |
| Filter on publish | `Config.ProjectPart`, called from `projectOurs`, `projectWriteBack`'s helpers and `readBootstrap`'s `parseProjectDoc` (`internal/cli/projectcfg_publish.go`, `internal/cli/sharedcfg.go`) and `update_pin.go` |
| Overlay for an agent session | `Config.WithProjectKeysOf` (`internal/cli/agentview.go`, `init.go`, `init_compute.go`, `init_images.go`, `update_pin.go`; D4104, D4105, R28 of project-config-publishing) |
| Key-by-key write-back | `recordProjectConfig` and `projectWriteBack` (R2 of project-config-publishing): never touch a personal key |
| Respelled cache prices | `withoutCacheSpellings` (`internal/localcfg/shared.go`, D2646) |
| Stripped sub-field | `credentials_service.repo_claim_deployed_at` (`withoutRepoClaimDeployRecord`; written in `internal/cli/init_credentials.go`) |
| A file beside the config | `<project>.layer.yaml` (`localcfg.LayerFile`) and `<project>.pending.json` (`apply.PendingFileSuffix`): a project name has no dot (`config.ProjectNameRE`), so `localcfg.Projects` never reads either as a project |
| Backups | One helper, `backupFile` (`internal/cli/init.go`), 19 callers; `<path>.bak-<UTC>Z`, then `-1`, `-2` on a collision; nothing prunes |
| Writer's release on each publish | Object metadata `fugaro-version` (`publishContext`, `internal/cli/publish_flags.go`; D4100) |
| Settings provenance | `internal/settings/registry.go` layers; `LayerLocal` is `<project>.yaml` |
| Writers of the file | No `localcfg.Save`. Whole-config writers: `initRun.writeLocalConfig`, `optProjectIn` (`init_orchestrator_stage.go`), `userSave` (`user.go`), `restoreRun.writeConfig` (`restore.go`); about 40 `yamledit` edits across `internal/cli` (`accounts_*.go`, `config_publish.go`, `init_policy_publish.go`, `init_layer_stage.go`, `init_credentials.go`, `init_project.go`, `settings_set.go` and others) |
| Readers of the file | `localcfg.Load`, plus the direct reads that `agentview_sources_test.go` inventories in `loaderReadAllow` (with `configWriteAllow` for the writers) |

## 4. Findings

- **F1. Exists.** The spec's "games with the fields" are the five mechanisms in §3's first five rows.
  The table of key classes stays, reduced to two homes (project, local), and says only which file
  a key lives in. Every filter on the publish path goes.
- **F2. Wrong.** The spec keeps the old cache spelling "until no supported reader needs it". No reader
  of the project document needs it: every release since v0.26.0 reads all three spellings
  (`localcfg.ModelPrice`, D2646, commit `0823c6feb4`), and the document is younger than that. The
  project document carries whatever spelling the person wrote. The legacy `fugaro/config.yaml`
  keeps `withoutCacheSpellings` (A1). R6.
- **F3. Gap: an older CLI deletes the newly shared keys.** A 0.43.x CLI builds its side of the merge
  with `ProjectPart`, which drops `locations`, `intake`, `secret_expires`, `secret_rotation_days`,
  `issues` and `escalation` (personal in its table). Against a base that holds them, it publishes their
  deletion (`configmerge.mergeValue`: ours missing, theirs equal to base). A newer CLI then accepts
  that deletion the same way. D4486.
- **F4. Rule: no version gate.** Jobs build their config from the project document
  (`readBootstrap` with `project` set, `jobBootstrap`), so raising the document's `version` would make
  every job on an older image refuse it (`checkProjectDocument`'s `errProjectNewer`). CLAUDE.md:
  "A writer never judges a reader's release". The keys that become shared are all fields that 0.43.x
  already knows, so an older reader parses the document without refusing it. Its `parseProjectDoc` then drops all six keys through `ProjectPart`, which is harmless. F3 is handled in the merge instead.
- **F5. Gap: identical only at rest.** An unpublished change (`settings set --no-apply`, an agent
  session's edit that waits for the owner's `fugaro apply`, D4104) makes the file differ from the bucket
  until it is published. That is the working copy by design. R1.
- **F6. Gap: comments.** Today the publish uploads `ProjectPart().Marshal()`, which drops comments.
  `configmerge.Merge3` keeps ours' comments and order. With ours being the file's own bytes, the merged
  bytes are written to the bucket and to the file alike. R2.
- **F7. Gap: a local key in the document.** `parseProjectDoc` applies `ProjectPart` as defence in depth,
  so a `user` or `endpoints` in a document never reaches a teammate or a job. With the file written
  from the bucket's bytes, a local key in the document would also land in `<project>.yaml` and then be
  moved over this machine's own `user` by the load-time move (R4). R3.
- **F8. Gap: keys a converge writes from the cloud.** `locations` (`infra.ObserveLocations`), `intake`
  and `credentials_service` (installation root outputs) are written by each machine's own converge.
  Shared, two machines can observe different values: a read one cannot make reports `mixed`. R5.
- **F9. Rule: intake's security note.** `localcfg.Config.Intake`'s comment, `sharedForbidden` and
  SECURITY.md (F7 of intake-standalone) say the key is never published, because a launcher could name
  its own host. That reason is the legacy shared file's: the project document is operator-only (A2),
  and D4102 trusts operators equally. D4484 publishes it. `sharedForbidden` keeps it for the legacy
  file. This is a security path: its task gets the opus reviewer.
- **F10. Exists: discovery.** `<project>.local.yaml` has a dot in the stem, so `localcfg.Projects`
  skips it with no change, and the console discovers projects unchanged.
- **F11. Gap: settings provenance.** `fugaro settings` names `LayerLocal` for a key read from
  `<project>.yaml`. A local key now reads from `<project>.local.yaml`. R7.
- **F12. Rule: upgrade.** CLAUDE.md's HARD RULE: `fugaro update` does the whole move, safe with runs in
  flight, and an installation at the previous version converges, with a test. R4, R8.
- **F13. Rule: superseded rulings.** project-config-publishing's R2 (key-by-key write-back), D4101's
  three classes and the `WithProjectKeysOf` form of D4104/D4105 (R28) are superseded. Their behaviour
  stays: an agent never publishes, and an agent's converge reads the bucket's current generation plus
  its own local file. R9.

- **F14. Wrong (the first plan): there is no `Save`.** §3 lists the file's writers and readers. Once
  the local keys leave `<project>.yaml`, every whole-config writer would write them back, and every
  direct reader would miss them. One read and one write seam is needed, and every reader and writer
  goes through it (R13). *Found in review round 1.*
- **F15. Gap: a document's local key lands in the local file.** If a pulled or merged document that
  carries `endpoints` were written whole and then split (R4), its value would persist in this machine's
  `<project>.local.yaml`. `checkProjectDocument` with `project` set does not refuse local keys. R3 (amended).
- **F16. Gap: the overlay could admit a project key.** An overlay that sets every key the local file
  holds would let a project key written there (by an agent: `budget`, `terraform`) shadow the published
  value and bypass D4104/D4105. R14.
- **F17. Gap: the guard's inputs.** `ReadMaxStrict` returns no object metadata. A clean pull bypasses
  `mergeProject`. A dev build's `Version` is `dev` (`internal/cli/root.go`). R12 (amended).
- **F18. Gap: the intake host.** `validIntakeURL` checks only the `fugaro-intake-` prefix, so
  `https://fugaro-intake-x.evil.com` passes. Once the value is published (D4484), one operator's value
  reaches every teammate. D4487.
- **F19. Gap: YAML the old publish normalised.** The old publish uploaded `Marshal` output, so anchors
  or tags in the file never reached the bucket. With the file's own bytes, `checkProjectDocument`
  refuses them, and the publish is a skip with one warning line naming the cause. R2.

- **F20. Gap: the first publish of a formerly personal key conflicts.** A base from before the move
  lacks `issues`, `escalation`, `secret_expires` and `secret_rotation_days`. When two machines hold
  different values, the second machine's merge (base missing, ours and theirs differ) is a conflict, and
  its `fugaro update` stops. R15. *Review round 2.*
- **F21. Rule: a newer teammate's key.** `localcfg.Parse` decodes strictly (`KnownFields`). A
  byte-identical pull writes a key a newer release published into `<project>.yaml`, so every command's
  `Load` would refuse the file. Today `projectOurs` keeps such keys in the bucket only. R16. *Review round 2.*
- **F22. Gap: the first update in an agent session.** `publishProjectConfig` returns early in an agent
  session, so the six newly shared keys are not published there. An agent's view (bucket plus local
  file, R9) would lose them until the owner publishes. R17. *Review round 2.*
- **F23. Gap: write order.** If `WriteConfigFile` dies between its two writes, writing the project half
  first would lose `user`, `project_config_generation` and `node_removals`. R18. *Review round 2.*
- **F24. Gap: what the publish changes.** `projectOurs` fills `registry_host`, drops `batch.secrets`
  and sets `batch.opt_in`. With byte-identity, these must be edits to the file. R19. *Review round 2.*
- **F25. Gap: writers outside the inventory.** `applySettingsEdit` (`settings_write.go`, the real
  `settings set` writer), `update_budget_off.go`, `update_catalog_guard.go`, `update_release13.go`,
  `update_layer_routing.go`, `init.go`'s `nameFromOutputs`, `newProjectConfig`, `refreshLocalOptIn` and
  `writeConfig`, and `update_pin.go`'s `agentMinimalWrite` write the file. Today's allowlist test sees
  only `localcfg` reads and marshalled-`Config` writes. *Review round 2; tasks S1, S2, O3.*

## 5. Decisions

| # | Module | Question | Answer (2026-12-18) |
| --- | --- | --- | --- |
| D4483 | one-file | Byte-identical or key-identical | **Byte-identical**, as recommended: a pull writes the bucket's bytes, a publish uploads the file's bytes, comments included |
| D4484 | one-file | `intake`: shared or local | **Shared**, as recommended. An operator who edits it redirects teammates' tokens until their next update rewrites it from the installation output (R5); operators are trusted equally (D4102) |
| D4485 | one-file | Where `setup_pending`, `rigor_pending` and `node_removals` go | **`<project>.local.yaml`**, as recommended; amends the spec's `pending.json`. One new file, one migration; `internal/apply`'s document is unchanged |
| D4486 | one-file | An older CLI's publish deletes the newly shared keys (F3) | **Guard in the merge**, as recommended. A newer CLI's merge reads one of the six keys missing from a document whose `fugaro-version` is older than the move's release, or unknown, as not deleted, and keeps ours. A deletion a newer CLI publishes carries its own version, so it stands. *Mechanics amended after review round 1 (F17, R12); the intent is unchanged. A missing or unknown version keeps the key and prints its cause; it never refuses (CLAUDE.md, "Unknown is not older")* |
| D4487 | one-file | Tighten `validIntakeURL` now that `intake` is published (F18) | **Require a `.run.app` host besides the prefix**, as recommended (asked after review round 1). Fugaro never deploys the intake behind a custom domain. The check is on `u.Hostname()`, so a port cannot change it |

The spec's other choices were the owner's on 2026-12-18 and are taken as written: the key
disposition table (with D4484 and D4485 amending it), and backups kept at 10.

## 6. Resolutions

- **R1. "Identical" is checked at rest.** After a publish or a pull, `<project>.yaml` holds exactly the
  generation's bytes. The one exception is a pull on which D4486's guard keeps a key: the file then holds it and the bucket does not, so `config status` names it unpublished and the next publish restores it. `fugaro config status` names any difference as unpublished, as it does today.
- **R2. The publish.** Ours is the file's bytes. The merge runs on whole documents, and the merged bytes
  are written to the bucket (conditionally, as today) and then to `<project>.yaml` (through
  `writeFileAtomic`, backed up first). A pull writes the bucket's bytes, or the three-way merge's bytes
  when the working copy has changes, as today.
- **R3. A local key never crosses (amended after review rounds 1 and 3, F15).** A publish whose
  working copy carries a local key moves it to `<project>.local.yaml` first (R4). A document read from
  the bucket that carries a local key or a `NeverWritten` key (only a hostile or broken writer, or a
  later release that moved a key) has that key dropped before anything else reads it: the job
  bootstrap, the agent view, a pull and a publish. One warning line names the key and
  `fugaro config rollback`. The key is never written to any file, and nothing refuses or stops an
  update. A publish therefore republishes the document without it. R4's move never runs on bytes that
  came from the bucket.
- **R4. The move on load.** `localcfg.Load` reads `<project>.yaml`, then overlays
  `<project>.local.yaml`. When it finds a local key in `<project>.yaml` (a file from before the move, or one an older binary on this machine wrote), the next write moves it into
  `<project>.local.yaml` and removes it from `<project>.yaml`. A value already in the local file wins.
  It never refuses the file.
- **R5. Converge-written keys.** For `locations`, `intake` and `credentials_service`, a converge's publish resolves its own value as ours, but only for a key it read from the cloud in this run (`configmerge.Resolution` by key), so two
  machines never deadlock on a conflict. The last converge's view is the published one.
- **R6. No respelling** for the project document (F2).
- **R7. Settings provenance.** `LayerLocal` keeps its name and `--json` value and covers both of this
  machine's files. The human line names the file a key was read from.
- **R8. The upgrade.** The first `fugaro update` on the new release does R4's move, publishes the
  newly shared keys through the normal merge (D4486 protects them), rewrites `<project>.yaml` from the published bytes, and prunes every backup group in `projects/` (R11). Its `### For operators` line is "run `fugaro update`". It touches no run.
- **R9. The agent session's view.** It is the bucket's current generation parsed as a document, plus
  this machine's `<project>.local.yaml`. It replaces `WithProjectKeysOf` with the same effect (D4104,
  D4105, R28 stand).
- **R10. Derived keys.** `bucket_url` and `registry` are never added to either file; one the file already holds is
  kept on a write (amended 2026-12-19, as the owner accepted); the loader reads them from an old file and computes
  them otherwise.
- **R11. Pruning.** After `backupFile` writes, it removes all but the newest 10 files matching
  `<path>.bak-<YYYYMMDDTHHMMSSZ>` or `<path>.bak-<YYYYMMDDTHHMMSSZ>-<N>`. Order is by the timestamp
  in the name, then N. A removal that fails is one warning line, never an error. No setting controls it.
- **R12. The guard (amended after review round 1, F17).** A constant `moveRelease` is the release
  that ships the move. When the base held one of the six keys and the document read lacks it, the
  guard lists the object versions after the base (`ListVersions`, which carries the metadata). If any
  of them has a `fugaro-version` older than `moveRelease`, or missing, or not a release (`dev`), it
  keeps ours and prints one line naming the key and the writer. It runs on the publish merge and on
  the clean-pull path. It judges only the first version after the base that lacks the key, so a deletion a newer CLI wrote stands even when an older CLI published after it (amended after review round 3). When `ListVersions` fails (a reader with no list grant), it keeps ours and prints one line naming the failure. Removing the guard is a backlog item once no supported release predates the move.
- **R13. One seam (review round 1, F14).** `localcfg.ReadConfigFile(path)` returns `<project>.yaml`
  with `<project>.local.yaml`'s keys joined in. `localcfg.WriteConfigFile(path, data)` splits by
  `KeyHome` and writes both files, each backed up. `Load` uses the read. Every whole-config writer, every
  `yamledit` writer and every direct reader of the file goes through the two. They keep editing one
  joined document, so their own code does not change shape.
- **R14. The overlay is local keys only (F16; amended after review round 3).** A project key in `<project>.local.yaml` is refused
  with its name. `credentials_service` is admitted only as a mapping whose sole key is `repo_claim_deployed_at`; any other sub-key, `url` above all, is refused by name. It is a file this binary owns end to end, so a strict read is right.

- **R15. The first publish of a newly shared key (F20).** For the six keys of D4486, when the base
  lacks the key and both sides hold different values, theirs wins and the differing value is listed (for a key R5 covers that this converge read from the cloud, R5 wins),
  as R7 of project-config-publishing does for a first publish. It never stops an update.
- **R16. Unknown keys (F21).** The read of the joined document sets aside the top-level keys of the
  project half that this release does not know, with one warning line, before the strict decode, as
  `checkProjectDocument` already does. `WriteConfigFile` carries the existing file's unknown top-level
  keys through, so a whole-config writer never deletes a newer teammate's key. The local file stays
  strict (A4).
- **R17. An agent session's first update (F22; bounded after review round 3).** While the bucket's current generation was written by a release before `moveRelease`, or carries no version, and lacks a newly shared key,
  the agent's view keeps that key from `<project>.yaml`. The owner's next `fugaro apply` or update
  publishes it, as D4104 already says for an agent's project-key changes.
- **R18. Write order (F23).** `WriteConfigFile` writes the local half first, then the project half,
  each atomically. A crash between them leaves a local key in both files, and R4's move settles it
  with the local file's value winning.
- **R19. The converge's own edits (F24).** `registry_host`, `batch.secrets` and `batch.opt_in` become
  edits the converge writes to the file through the seam before it publishes. The publish then uploads
  the file's project half unchanged.

## 7. Open tensions and open items

No open tensions.

Open after the last review round (not fixed: each is a limit, not a defect of this plan):

- **O1.** R16 sets aside unknown top-level keys only. A newer release's unknown nested field still
  fails the strict `Load` after a byte-identical pull. Today's key-by-key write-back carries the same
  risk, so this plan does not widen it.

## 8. Checks taken

Block Check 1380–1389; Check 1380 used (owner-run, in the plan).

## 9. UNVERIFIED

None. U1 (the licence reader) was settled in review round 1: it reads the document through
`selectWith`, `readBootstrap` and `parseProjectDoc`, the path O2 owns.

## 10. Amendment, 2026-12-18: the project layer becomes the repo settings

The owner asked why the layer file is named for its place in the merge (`layered-config/spec.md` §3)
rather than for what it holds. It holds the `fugaro.yaml` defaults and profiles every repository of the
project inherits, so it is renamed to say so. It stays a file of its own: its readers (Cloud Build's
render step and the daily check job, through `builds/<slug>/`) must never see the project config, its
keys only default where the project config's ceiling only tightens, and its sha256 must not move on
every converge.

| # | Module | Question | Answer (2026-12-18) |
| --- | --- | --- | --- |
| D4480 | repos-rename | How far the rename goes | **Everything**: the local file, the bucket object, the per-repository copies, the command, the `image render` flags, the schema, the Go identifiers and the current docs. No dual write: the owner waived in-flight safety for this rename |
| D4481 | repos-rename | JSON names other components read (`task.json`'s `project_layer`, the config mirror's document `layer`, `--json`'s `layer` value) | **Kept**, as recommended: no format version bump, no console change |
| D4482 | repos-rename | The term | **"repo settings"**, as recommended. Local file `<project>.repos.yaml`; bucket `fugaro/project-repos.yaml`; copies `builds/<slug>/project-repos.yaml`; command `fugaro config repos`; doc `docs/repo-settings.md` |

Resolutions:

- **R20. The move in `fugaro update`.** A stage before the Layer stage moves the file: `.layer.yaml`
  to `.repos.yaml` when only the old one exists; when both exist it keeps `.repos.yaml` and names the
  old file in one warning line. In the bucket, when only `fugaro/project-layer.yaml` exists, it first
  runs today's pull-merge against the old object if the recorded `layer_generation` is not its current
  one, then copies the current bytes to the new key, records the new object's generation, and deletes
  the old object and every `builds/<slug>/project-layer.yaml`. The next publish in the same update
  writes the new copies. A failed step is one warning line naming the object; the next update retries it.
- **R21. Names that stay.** The word "layer" stays where it names a rank of the merge (the `--layer`
  flag of `fugaro settings`, the `layer` values of `--json`, `(set by project)` errors) and in the D4481
  wire names. Specs, plans and reconciliations already merged are history and are not edited.
- **R22. An older CLI.** A teammate's older CLI no longer finds `fugaro/project-layer.yaml` and resolves
  as a project with no layer. Accepted under D4480; the release notes' `### For operators` says every
  operator upgrades.
- **R23. The IAM condition.** `credentials_config_condition`
  (`deploy/terraform/gcp/modules/installation/credentials.tf`) names `fugaro/project-repos.yaml` instead
  of the old object; `fugaro update` applies it. The config mirror's git file becomes `repos.yaml`.

Number blocks taken for this amendment: D4480–D4489 (D4480–D4482 used; the highest on `main` was
D4479); Check 1381 from this plan's block.
