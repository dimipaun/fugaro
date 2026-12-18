# One project file: reconciliation

Checked against `origin/main` at `449273308d` on 2026-12-18. **Where this document disagrees with
[spec.md](spec.md), this document wins.** Nothing here is implemented, and no task is approved.

## 1. Capability map (approved by the owner, 2026-12-18)

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `backup-prune` | Keep the newest 10 Fugaro-written backups per file; never touch a hand-named one | none |
| `one-file` | `<project>.yaml` byte-identical to `fugaro/project-config.yaml`; the local keys in `<project>.local.yaml`; the upgrade in `fugaro update` | none |

The two build side by side.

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
| Backups | One helper, `backupFile` (`internal/cli/init.go`), 20 callers; `<path>.bak-<UTC>Z`, then `-1`, `-2` on a collision; nothing prunes |
| Writer's release on each publish | Object metadata `fugaro-version` (`publishContext`, `internal/cli/publish_flags.go`; D4100) |
| Settings provenance | `internal/settings/registry.go` layers; `LayerLocal` is `<project>.yaml` |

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
  that deletion the same way. D4443.
- **F4. Rule: no version gate.** Jobs build their config from the project document
  (`readBootstrap` with `project` set, `jobBootstrap`), so raising the document's `version` would make
  every job on an older image refuse it (`checkProjectDocument`'s `errProjectNewer`). CLAUDE.md:
  "A writer never judges a reader's release". The keys that become shared are all fields that 0.43.x
  already knows, so an older reader takes them as they are. F3 is handled in the merge instead.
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
  and D4102 trusts operators equally. D4441 publishes it. `sharedForbidden` keeps it for the legacy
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

## 5. Decisions

| # | Module | Question | Answer (2026-12-18) |
| --- | --- | --- | --- |
| D4440 | one-file | Byte-identical or key-identical | **Byte-identical**, as recommended: a pull writes the bucket's bytes, a publish uploads the file's bytes, comments included |
| D4441 | one-file | `intake`: shared or local | **Shared**, as recommended. An operator who edits it redirects teammates' tokens until their next update rewrites it from the installation output (R5); operators are trusted equally (D4102) |
| D4442 | one-file | Where `setup_pending`, `rigor_pending` and `node_removals` go | **`<project>.local.yaml`**, as recommended; amends the spec's `pending.json`. One new file, one migration; `internal/apply`'s document is unchanged |
| D4443 | one-file | An older CLI's publish deletes the newly shared keys (F3) | **Guard in the merge**, as recommended. A newer CLI's merge reads one of the six keys missing from a document whose `fugaro-version` is older than the move's release, or unknown, as not deleted, and keeps ours. A deletion a newer CLI publishes carries its own version, so it stands |

The spec's other choices were the owner's on 2026-12-18 and are taken as written: the key
disposition table (with D4441 and D4442 amending it), and backups kept at 10.

## 6. Resolutions

- **R1. "Identical" is checked at rest.** After a publish or a pull, `<project>.yaml` holds exactly the
  generation's bytes. `fugaro config status` names any difference as unpublished, as it does today.
- **R2. The publish.** Ours is the file's bytes. The merge runs on whole documents, and the merged bytes
  are written to the bucket (conditionally, as today) and then to `<project>.yaml` (through
  `writeFileAtomic`, backed up first). A pull writes the bucket's bytes, or the three-way merge's bytes
  when the working copy has changes, as today.
- **R3. A local key never crosses.** A publish whose working copy carries a local key moves it to
  `<project>.local.yaml` first, which is R4's move. A document that carries one (only a hostile or
  broken writer could do that) has the key dropped on read, with one warning line naming it. That is
  the read's defence in depth (F7), and it never writes the key anywhere.
- **R4. The move on load.** `localcfg.Load` reads `<project>.yaml`, then overlays
  `<project>.local.yaml`. When it finds a local key in `<project>.yaml` (a file from before the move, or
  one written by a teammate's older CLI on an older machine), the next write moves it into
  `<project>.local.yaml` and removes it from `<project>.yaml`. A value already in the local file wins.
  It never refuses the file.
- **R5. Converge-written keys.** For `locations`, `intake` and `credentials_service`, a converge's
  publish resolves its own freshly read value as ours (`configmerge.Resolution` by key), so two
  machines never deadlock on a conflict. The last converge's view is the published one.
- **R6. No respelling** for the project document (F2).
- **R7. Settings provenance.** `LayerLocal` keeps its name and `--json` value and covers both of this
  machine's files. The human line names the file a key was read from.
- **R8. The upgrade.** The first `fugaro update` on the new release does R4's move, publishes the
  newly shared keys through the normal merge (D4443 protects them), rewrites `<project>.yaml` from the
  published bytes, and prunes backups. Its `### For operators` line: "run `fugaro update`; teammates
  upgrade too". It touches no run.
- **R9. The agent session's view.** It is the bucket's current generation parsed as a document, plus
  this machine's `<project>.local.yaml`. It replaces `WithProjectKeysOf` with the same effect (D4104,
  D4105, R28 stand).
- **R10. Derived keys.** `bucket_url` and `registry` are never written to either file; the loader still
  reads them from an old file and computes them otherwise.
- **R11. Pruning.** After `backupFile` writes, it removes all but the newest 10 files matching
  `<path>.bak-<YYYYMMDDTHHMMSSZ>` or `<path>.bak-<YYYYMMDDTHHMMSSZ>-<N>`. Order is by the timestamp
  in the name, then N. A removal that fails is one warning line, never an error. No setting controls it.
- **R12. The guard's lifetime.** D4443's guard reads the writer's version from the object metadata
  `fugaro-version`. Removing it is a follow-up once no supported release predates the move.

## 7. Open tensions and open items

None.

## 8. Checks taken

Block Check 1380–1389; Check 1380 used (owner-run, in the plan).

## 9. UNVERIFIED

- **U1.** The licence reader (`internal/backend/gcp/names.go`, `licenceReadObjects`) reads the project
  document. It was not checked whether it parses the newly shared keys or only reads the object's
  presence. Settled by reading that path in the one-file task that owns `sharedcfg.go`.
