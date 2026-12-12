# Project config publishing and update locking: reconciliation

Checked against `origin/main` at `9149a64649` on 2026-12-12. **Where this document disagrees with
[spec.md](spec.md), this document wins.** Nothing here is implemented, and no task is approved.

## 1. Capability map (approved by the owner, 2026-12-12)

The spec bundles parts that ship and are verified apart. Four modules, ids fixed:

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `publish-merge` | Base tracking, the key-level three-way merge, the conditional publish of the project layer and the shared config, `config status`, `config diff`, `config pull`, the update's pinned read | none |
| `update-lease` | The existing update lease: fail-fast by default, taken by every converging door, `fugaro project lease` and `break` | none |
| `config-history` | Publish metadata, `config history`, `config rollback` | `publish-merge` |
| `git-mirror` | The optional mirror of each publish to a Git repository, pushed by the credentials service | `publish-merge` |

Build order: `publish-merge` and `update-lease` side by side, then `config-history` and `git-mirror`.

## 2. Assumptions

- **A1.** "The project YAML" means what an operator edits under `~/.config/fugaro/projects/`:
  `<project>.yaml` (the local project config) and `<project>.layer.yaml` (the local project layer).
  Both are published to the runs bucket, as two objects (F1).
- **A2.** "Admin" means an operator of the installation: a person who can write the runs bucket's
  `fugaro/` prefix and the state bucket (`docs/bucket-iam/spec.md`).
- **A3.** "Schema validation" means the checks each publisher already runs on the exact bytes it
  writes: `ParseShared` for the shared config, the layer's parse and validate for the layer (F12).
- **A4.** "`fugaro set`" means `fugaro settings set` and the other management writers that end in
  owed steps (`rigor set`, `models use`, ...), which share one write path (`docs/project-layer.md` §7).
- **A5.** A Git mirror is an audit copy only; nothing reads it back (spec Part 3, kept).

## 3. What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| Bucket copy of the project YAML | Two objects in `gs://fugaro-runs-<gcp>/`: `fugaro/project-layer.yaml` (`config.LayerKey`) and `fugaro/config.yaml` (`infra.SharedConfigObject`). A third document, the policy node `config/policy/shared` in Firebase, is built from `<project>.yaml` |
| Local working copy | `<project>.yaml` and `<project>.layer.yaml` (`localcfg.LayerFile`) |
| Recorded base generation | `layer_generation` and `policy_generation` in `<project>.yaml` (`localcfg.Config.LayerGeneration`, `PolicyGeneration`; D854). None for the shared config |
| Pristine base copy | None. The bucket is versioned and keeps every old `fugaro/` version (F9), so the base is readable by generation |
| Local-only `set`, then publish | `fugaro settings set --no-apply` saves the change and owes its steps; `fugaro apply` runs every owed step once (`internal/apply`, D1561) |
| `fugaro publish` | `fugaro apply` (owed steps), `fugaro config publish FILE` (the layer), `fugaro update --publish-config` (the shared config), `fugaro project policy publish` (the policy) |
| `fugaro config status` | `fugaro apply --status` (owed steps); `fugaro settings`' `unpublished` state (`stateUnpublished`, `internal/cli/settings_cloud.go`) |
| `fugaro config diff` | `config publish` and the update's layer stage print a diff against the published object, not against the base |
| Three-way merge | None. A stale layer is refused and re-seeded, keeping the local file beside it (`layerStage.reseed`, D854) |
| `fugaro pull` | The update's layer stage seeds or re-seeds `<project>.layer.yaml` (`internal/cli/init_layer_stage.go`) |
| Update lock (lease) | `fugaro/leases/update` in the **state** bucket (`infra.UpdateLeaseObject`; D3465, D3478): create-if-absent, renewed every minute by a metadata patch, expired after five minutes of standing still on the waiter's own clock, takeover by generation, lost lease stops the run at the next stage or Terraform command, released on exit and on a signal (`releaseUpdateLease`) |
| Per-repo update lock | None. `internal/lock` is the one-run-per-branch lock of a run, not an update lock |
| `lock status` / `lock break` | None |
| Object versioning | The runs bucket is versioned (`deploy/terraform/gcp/modules/installation/bucket.tf`, D1545) |
| History, rollback, author metadata, Git mirror | None |

## 4. Findings

- **F1. Wrong.** There is no single "project YAML" in the bucket. The layer and the shared config are
  two objects with two writers and two concurrency models, and a third document (the policy node) is
  derived from `<project>.yaml`. D4090 scopes the protocol.
- **F2. Gap.** The shared config is the spec's lost update. `publishSharedValue`
  (`internal/cli/sharedcfg.go`) reads the published copy, unions it with the local view
  (`localcfg.MergeSharedOptIn`: maps unioned, local wins on a clash, a scalar is taken only when
  non-zero) and writes with an unconditional `Bucket.Put`. A publish between the read and the write is
  lost, and a deletion or a cleared scalar never reaches the bucket (`docs/shared-config/spec.md` §13).
- **F3. Rule.** Goal 1 ("the bucket is the single source of truth") reverses the shared-config design,
  whose non-goal is "Replacing the local config (it stays, and always wins)"
  (`docs/shared-config/spec.md` §1). The owner chose the reversal for the shared keys (D4090).
- **F4. Gap.** Not every key of `<project>.yaml` can be bucket-authoritative. `localcfg.Config.Shared`
  strips `terraform:`, `user:`, `commit_name`, `commit_email`, `endpoints:`, `bucket_url` and
  `registry`, and `ParseShared` refuses `providers:`, the base branches and `build.service_account`
  when read (`docs/shared-config/spec.md` §4: a hostile `base_url` would redirect model traffic). The
  working copy of the shared config is therefore the `Shared()` projection of `<project>.yaml`; the
  rest stays local-only (R2).
- **F5. Exists.** Base tracking for the layer: `layer_generation` and D854's refusal of a stale file.
  The merge replaces the refusal; the record stays.
- **F6. Exists.** The layer publish is already conditional: `publishLayer`
  (`internal/cli/config_publish.go`) writes with a generation precondition, so a concurrent publisher
  is refused, never overwritten (`docs/project-layer.md` §8). What is missing is the merge (D4092).
- **F7. Exists.** Batching. `settings set --no-apply` followed by one `fugaro apply` runs the layer
  stage once, which is one new layer generation. The acceptance criterion "several `set` and one
  `publish` make one generation" holds today through `apply`, and D4093 keeps it that way.
- **F8. Exists, differently.** The update lease (D3465, D3478) is the spec's Part 2 with two
  differences: it lives in the state bucket, which only operators may write (`UpdateLeaseObject`'s
  comment, F31 of `docs/update-overhaul/reconciliation.md`), not in the runs bucket the spec names; and
  a second update waits up to thirty minutes instead of failing fast. D4095 reverses the second.
- **F9. Exists.** History. The runs bucket is versioned, and its noncurrent-version purge rule names
  `runs/`, `cache/`, `cache2/`, `locks/`, `tokens/`, `issues/` and `reports/` only, so every
  noncurrent version of `fugaro/project-layer.yaml` and `fugaro/config.yaml` is kept. Part 3's "enable
  object versioning" needs no change; D4091 builds the merge base on it.
- **F10. Gap.** Only `fugaro update` takes the lease (`holdUpdateLease` returns early for every other
  door). `setup`, `apply`, the accounts converges, the repository door and `image refresh` take only
  `infra.LockWorkdirs`, a lock on this machine's disk (`lockRoots`), so from a second machine they run
  beside an update. D4096.
- **F11. Gap (from D4095).** Fail-fast breaks the lease's expiry rule. Today a lease is expired only
  after the waiter has watched its generation stand still for five minutes; a caller that does not
  wait can never see a dead holder's lease expire, so a crashed update would block every non-waiting
  command until someone passes `--wait`. R4 judges expiry for a non-waiting read by the server's own
  clock.
- **F12. Exists.** Validation before the write: `publishSharedValue` runs `ParseShared` on the exact
  bytes, and the layer is parsed and validated before `publishLayer` writes it.
- **F13. Rule.** `fugaro lock break` "with confirmation" contradicts the no-prompt policy
  (`docs/no-prompt-policy/`, CLAUDE.md "Fugaro asks for nothing"). R5.
- **F14. Gap.** Generation pinning is half there. The layer stage reads the published layer once and
  publishes conditional on that generation, but the update builds the shared config and the policy
  from this machine's `<project>.yaml`, not from the bucket, so "the config generation applied" is
  recorded nowhere. R6.
- **F15. Rule.** HARD RULE: `fugaro update` is the whole upgrade. An installation at the previous
  release has no shared-config record and no merge state; the first update of the new release must
  converge it with no other step. The spec's edge case "refuse to publish without a known base unless
  `--force`" would stop that update. R7.
- **F16. Gap.** A publish during an update. Publish takes no lease (spec, kept), so another machine's
  `fugaro apply` can publish the policy node while an update runs; the update's own policy stage then
  meets a moved ETag and D854 refuses its write. R8.
- **F17. Rule.** The Git mirror pushes to a repository. The owner's ruling of 2026-12-09 routes every
  git credential through the credentials service, with no bypass
  (`docs/git-credentials-through-service/`). D4099 routes the mirror through the service's person act
  route (`internal/credsvc/personact.go`, G2 of that plan, merged).
- **F18. Gap.** The person act route serves Bitbucket only: two acts (a starter and a state save), both
  create-only and ending in a pull request. A mirror appends commits to one branch and must serve
  GitHub too. The mirror adds a third act and a GitHub host (D4099, plan tasks GM2, GM3).
- **F19. Gap.** Console discovery. `fugaro config list --json` lists `localcfg.Projects`: every
  `projects/<name>.yaml` whose `<name>` matches `config.ProjectNameRE`. A base file named
  `<project>.yaml`-like would show as a phantom project; D4091 adds no local file at all, so discovery
  is untouched.
- **F20. Rule.** The plugin skills name commands and flags, and `plugin/` tests check them against
  the CLI. D4095's `--wait` and the new `config` subcommands change the skills in the same pull
  requests (CLAUDE.md, "Plugin").
- **F21. Gap.** Version skew. A teammate on an older CLI still publishes the shared config with the
  union merge and an unconditional write. It keeps other machines' keys (union) but can overwrite a
  same-key change and cannot propagate a deletion. Accepted as a residual for one release; the
  versioned bucket keeps what it overwrote (§7, O1).

## 5. Decisions

| # | Module | Question | Answer (2026-12-12) |
| --- | --- | --- | --- |
| D4090 | publish-merge | Which documents get the publish protocol | **The project layer and the shared config**, as recommended. The bucket is authoritative for the shared keys of `<project>.yaml`; the keys `Shared()` strips and `ParseShared` refuses stay local-only (F4). The policy node stays derived from `<project>.yaml`, behind its ETag and D854 guard |
| D4091 | publish-merge | Where the merge base comes from | **Read by the recorded generation from the versioned bucket**, as recommended. No pristine local copy, no new file under `projects/` (F9, F19). A base generation the bucket no longer holds means no base: the publish refuses and names `fugaro config pull` |
| D4092 | publish-merge | A bucket that moved since the base | **Key-level three-way merge**, as recommended. Different keys merge and publish; a key changed on both sides to different values writes nothing and lists the key with base, ours and theirs. `--ours` or `--theirs` resolves every conflict one way; `--ours KEY` and `--theirs KEY` resolve one key. Replaces D854's refuse-and-re-seed for these two documents |
| D4093 | publish-merge | `settings set` default | **Keep apply-at-once**, as recommended. `--no-apply` plus `fugaro apply` is the batch, and `apply` becomes the merging publish |
| D4094 | publish-merge | Command names | **Under `config` and `apply`**, as recommended. Publish is `fugaro apply` (and `fugaro config publish FILE` for the layer). New: `fugaro config status`, `config diff`, `config pull`, `config history`, `config rollback GEN`. No top-level `publish`, `pull`, `set` or `lock` |
| D4095 | update-lease | A held lease | **Fail fast; `--wait` opts in.** **Not the recommendation.** Amends D3465: `fugaro update` refuses at once, naming the holder and `--wait`; `--wait` keeps today's wait (liveness line a minute, thirty-minute cap) |
| D4096 | update-lease | Which commands take the lease | **Every converging door**, as recommended: `setup` on an existing installation, `apply` when an owed step is not a publish, the accounts converges, the repository door, `image refresh`. Each refuses at once when the lease is held. Read-only commands and a publish take none |
| D4097 | update-lease | Lease admin | **`fugaro project lease`** (holder, host, pid, age, pinned generations) **and `fugaro project lease break`**, as recommended. No confirmation (R5); refused in a coding agent's session; logged |
| D4098 | git-mirror | Build the Git mirror | **Build it, optional.** **Not the recommendation** (which was to decline it). Off unless the project names a mirror repository |
| D4099 | git-mirror | How the mirror pushes (open tension between D4098 and the 2026-12-09 ruling) | **Through the credentials service**, as recommended: a `config-mirror` act on the person act route. The service reads the published object at the named generation itself and commits those bytes, so the caller cannot push arbitrary content. A failed push is an owed step `fugaro apply` retries |
| D4100 | config-history | Publish metadata | **User, host, Fugaro version and an optional message**, as recommended: object metadata on every layer and shared-config write; `--message` on `fugaro apply` and `fugaro config publish` |

## 6. Resolutions (one defensible answer each)

- **R1. Pristine base by generation.** The record for the shared config is a new
  `shared_generation` in `<project>.yaml`, beside `layer_generation` and `policy_generation`. It is a
  field this binary writes and reads (the local config is one machine's file), so adding it needs no
  version bump.
- **R2. The shared config's working copy** is `<project>.yaml`'s `Shared()` projection. A merge result
  is written back into `<project>.yaml` key by key through the comment-preserving editor
  (`internal/yamledit`), touching only shared keys; local-only keys are never published and never
  overwritten by a pull.
- **R3. Retries.** A conditional write that fails again re-reads, re-merges and retries, three times,
  then refuses naming the last generation it saw.
- **R4. Expiry without waiting.** A command that does not wait reads the lease's `updated` time and
  the `Date` header of the same response: both are the storage server's clock, so no client clock is
  compared (D3465's concern was a time another machine wrote). A lease whose `updated` is more than
  the TTL (five minutes) behind that `Date` is expired and taken over by generation, as today.
  `--wait` keeps the watching rule.
- **R5. `lease break` asks nothing.** The no-prompt policy forbids a confirmation. It deletes the lease
  by the generation it read (so it never deletes a lease taken after its read), prints the holder it
  removed, writes a `cmdlog` line, and is refused in a coding agent's session, including a managed
  one: breaking another person's update is the owner's call.
- **R6. Pinning.** At its plan, `fugaro update` reads the layer and the shared config once, merges
  this machine's changes (the same path as `apply`), records the two generations in the lease body
  (`pinned`) and uses those bytes for the whole run. Its summary names both generations. The policy
  node stays built from `<project>.yaml` after that merge.
- **R7. Migration.** On the first publish with no `shared_generation`, the publisher does today's
  union merge once, writes it conditionally on the generation it read, and records the generation; no
  `--force`, nothing asked. The layer keeps D854's existing first-run adoption.
- **R8. A policy node moved mid-update.** The update's policy stage keeps D854's refusal of a moved
  node but does not fail the update: it leaves the policy step owed and prints the one line naming
  `fugaro apply`. Nothing the update pinned changes.
- **R9. Implicit pull.** Only `fugaro update` (at its plan, R6) and `fugaro config pull` pull. Read
  commands never write, as today (`fugaro settings` writes nothing anywhere).
- **R10. Agent sessions.** The merging publish inherits each publisher's gate unchanged: refused in a
  coding agent's session except under the managed gate (D1015(e) still forbids an executable change
  there). `config status`, `diff`, `history` and `project lease` are reads and run anywhere.
  `config pull` writes only this machine's files and is allowed. `config rollback` is a publish.
- **R11. Settings set during an update.** When the lease is held, a `settings set` whose owed steps
  include a converging step saves the change and leaves the steps owed, in one line naming
  `fugaro apply`, instead of failing the write (D4096, D4093).
- **R12. The mirror's destination** is a new `config_mirror: {repo, dir}` in `<project>.yaml`,
  published into the policy node like `reports_commit`, because the service reads its destinations
  from the published node and never from the request. A reader that does not know the member ignores
  it; an older service refuses the unknown act, which fails closed, so no policy version bump.

## 7. Open tensions and open items

- **Tensions.** None open. T1 (D4098 against the 2026-12-09 ruling) was asked and settled by D4099.
- **O1.** F21's version-skew residual is accepted for the release that ships M3; a teammate who has
  not upgraded can still overwrite a same-key change. The release notes' `### For operators` says
  every operator upgrades before publishing.
- **O2.** The GitHub host of the `config-mirror` act (GM3) needs the project's GitHub App installed on
  the mirror repository. Whether the setup or enrol flow should offer that is not decided; GM3 refuses
  with the fix when it is missing.

## 8. Checks taken

Block Checks 1180–1189; 1180–1182 used, owner-run.

- **Check 1180.** Two machines publish the layer and the shared config against a real bucket: different
  keys both land; the same key is refused on the second with nothing written; three `--no-apply` sets
  and one `apply` make one generation. Proves GCS preconditions and noncurrent reads behave as
  `gcpfake` does.
- **Check 1181.** A second update from another machine fails fast naming the holder; `kill -9` the
  first; after five minutes a third update takes over without `--wait`; `fugaro project lease break`
  clears a live lease. Proves R4 on the real server clock (U1).
- **Check 1182.** A publish with `config_mirror` set lands one commit through the service on a
  Bitbucket and a GitHub mirror repository, and a mirror failure leaves an owed step that `apply`
  clears.

## 9. UNVERIFIED

- **U1.** That a metadata patch (the lease's renewal) moves the object's `updated` time on GCS. The GCS
  JSON API documents `updated` as the metadata's modification time; `gcpfake` must model it. Settled
  by Check 1181.
- **U2.** That the credentials service's runtime account can read `fugaro/project-layer.yaml` and
  `fugaro/config.yaml` at a noncurrent generation. Not checked in the Terraform; GM2 checks it and adds
  the grant in `deploy/terraform` if missing (a Terraform change, so `fugaro update` applies it).
- **U3.** That `objectViewer` on the runs bucket (a launcher's grant) can list noncurrent versions for
  `config history`. Believed yes (`storage.objects.list` with `versions=true`); CH2's fake test cannot
  prove it, Check 1180 reads history from a launcher's account.
