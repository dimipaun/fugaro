# Spec: One project file, identical to the bucket's

## Context

Today `~/.config/fugaro/projects/<project>.yaml` and the published project document
`gs://fugaro-runs-<gcp>/fugaro/project-config.yaml` differ by design. A table of key classes
(`internal/localcfg/projectkeys.go`, D4101) splits the file: project keys are published, personal
and derived keys are not. `ProjectPart()` drops keys on publish, `WithProjectKeysOf()` overlays
them for an agent session, a sub-field (`credentials_service.repo_claim_deployed_at`) is stripped,
and `model_prices` cache prices are respelled on publish (D2646).

An audit on 2026-12-18 of the owner's two installations found the two copies matching key by key,
apart from these local-only keys: the three generation records, `locations`,
`orchestrator_daemon`, `intake` and `credentials_service.repo_claim_deployed_at`, plus the respelled
cache prices. Nothing was wrong, but the filtering is a standing source of confusion and code.

Separately, every settings write leaves a `*.bak-<timestamp>` backup beside the file and nothing
prunes them: the owner's `projects/` folder holds 608 files (3.8 MB).

## Goals

1. `<project>.yaml` is **byte-identical** to `fugaro/project-config.yaml` (owner, 2026-12-18):
   a pull writes the bucket's bytes, a publish validates and uploads the file's bytes, comments
   included. No key filtering, no respelling, no overlay.
2. A key that describes the project or the installation is in the shared file.
3. A key that is truly one machine's or one person's moves to a new
   `<project>.local.yaml` beside it.
4. Pending state moves to the existing `<project>.pending.json`.
5. Keys nobody needs in the file are dropped.
6. Backups Fugaro writes are pruned automatically.

## Key disposition (proposal)

| Key | Today | Proposal |
| --- | --- | --- |
| `user`, `commit_name`, `commit_email`, `endpoints`, `orchestrator_daemon`, `update_check` | personal | `<project>.local.yaml` |
| `policy_generation`, `layer_generation`, `project_config_generation` | personal | `<project>.local.yaml` (merge-base bookkeeping) |
| `setup_pending`, `rigor_pending`, `node_removals` | personal | `<project>.pending.json` (owed state, beside the owed steps) |
| `credentials_service.repo_claim_deployed_at` | stripped on publish | `<project>.local.yaml` |
| `secret_expires`, `secret_rotation_days`, `issues`, `escalation` | personal | shared |
| `locations` | personal | shared (an installation fact); or dropped if every converge re-reads it from the cloud |
| `intake` | personal (security, R9 of project-config-publishing) | **open: owner decision.** Recommendation: shared, since only operators write the project document and operators are trusted equally (D4102) |
| `bucket_url`, `registry` | derived | dropped from the file; computed in memory |
| `model_prices` cache spelling | respelled on publish | one spelling in both copies: the spelling the bucket carries today, until no supported reader needs it |

## Backup pruning

- Every Fugaro-written backup (`<file>.bak-<UTC timestamp>Z`, with or without a `-N` suffix) is
  pruned after each write that makes one: keep the newest 10 per file.
- A backup a person named by hand (any other suffix) is never touched.
- The first `fugaro update` on the new release prunes the existing pile the same way.

## Upgrade

`fugaro update` does the whole move with no other step (HARD RULE in CLAUDE.md): split the file,
move the pending keys, publish the newly shared keys through the normal merging publish, rewrite
`<project>.yaml` from the bucket's bytes, prune backups. Safe with runs in flight.

Mixed versions: a teammate's older CLI may write personal keys back into `<project>.yaml`. The new
CLI moves them out on load (into the local file or pending file), never refuses the file, and never
publishes them.

## Must keep working

- Console project discovery off `projects/` (skip `*.local.yaml` as it skips `*.layer.yaml`).
- The three-way merge, conflicts, history, rollback and the Git mirror of project-config-publishing,
  now on whole documents.
- An agent session still never publishes the project document (D4103).
- The policy node is still built from the project document.
- The legacy `fugaro/config.yaml` is out of scope.

## Acceptance

- After `fugaro update`, `<project>.yaml` and `fugaro/project-config.yaml` are byte-identical on
  every operator's machine, and `<project>.local.yaml` holds only the local keys.
- `ProjectPart`, `WithProjectKeysOf` and the class table's personal/derived rows are gone.
- A settings write leaves at most 10 timestamped backups of a file; hand-named ones remain.
