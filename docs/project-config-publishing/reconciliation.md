# Project config publishing and update locking: reconciliation

Checked against `origin/main` at `9149a64649` on 2026-12-12; amended the same day after the first review round and the owner's answers D4101 and D4102. **Where this document disagrees with
[spec.md](spec.md), this document wins.** Nothing here is implemented, and no task is approved.

## 1. Capability map (approved by the owner, 2026-12-12)

The spec bundles parts that ship and are verified apart. Four modules, ids fixed:

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `publish-merge` | Base tracking, the key-level three-way merge, the conditional publish of the project layer and the project document (`fugaro/project-config.yaml`, R13), `config status`, `config diff`, `config pull`, the update's pinned read | none |
| `update-lease` | The existing update lease: fail-fast by default, taken by every converging door, `fugaro project lease` and `break` | none |
| `config-history` | Publish metadata, `config history`, `config rollback` | `publish-merge` |
| `git-mirror` | The optional mirror of each publish to a Git repository, pushed by the credentials service | `publish-merge` |

Build order: `publish-merge` and `update-lease` side by side, then `config-history` and `git-mirror`.

## 2. Assumptions

- **A1.** "The project YAML" means what an operator edits under `~/.config/fugaro/projects/`:
  `<project>.yaml` (the local project config) and `<project>.layer.yaml` (the local project layer).
  Both are published to the runs bucket (F1). After D4101, every key of `<project>.yaml` but the
  personal ones is the project's and is published.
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
  (`docs/shared-config/spec.md` §1). The owner chose the reversal for every project key (D4090, as
  amended by D4101).
- **F4. Gap (amended after review).** The shared copy is a narrow projection. `localcfg.Config.Shared`
  strips `terraform:`, `user:`, `commit_name`, `commit_email`, `endpoints:`, `bucket_url` and
  `registry`, and `ParseShared` refuses every section in `sharedForbidden` (`internal/cli/sharedcfg.go`):
  about 55 top-level sections, among them `providers`, `routing`, `model_routing`, `claude_accounts`,
  `credentials`, `pools`, `crafts`, `project_secrets`, `workflow_secrets`, `bitbucket_tokens`,
  `image_catalog`, `repo_images`, `review_floor`, `workspace`, `orchestrator` and `reports_commit`. Many
  reach teammates only through the policy node, built from one machine's file. *First text: it named
  only `providers:`, the base branches and `build.service_account` as refused, and the owner's first
  answer to the follow-up question ("add these three") rested on that list; corrected and asked again
  (D4101).*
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
- **F21. Gap (amended after review).** Version skew. A CLI of the release behind refuses a
  `fugaro/config.yaml` carrying any `sharedForbidden` section, whole, and its publisher replaces a copy
  it refuses with its own view (O18 of `docs/batch-run-identity/reconciliation.md`). A broadened `fugaro/config.yaml`
  would lock every older teammate out and be overwritten by their next update, and the new CLI would
  then merge that narrow copy as a mass deletion. R13 puts the project's document under a new name.
- **F22. Gap (found in review).** Budget values and prices travel from the bucket into the policy node:
  the node's ceilings and prices are built from the local `lc.Budget` and `policyPrices(lc)`
  (defined in `internal/cli/project_cmd.go`, called from `internal/cli/init_policy_publish.go`), and after a pull those are whatever an operator published.
  `model_prices` is not one of `policyCeilingMembers`, so a lowered price is not flagged as a
  loosening. D4102 accepts this: no new gate; the policy publish's existing loosening checks stay as
  they are, and M5 pins that a pulled ceiling raise still meets them.
- **F23. Gap (found in review).** After a one-time adoption the base is the merged document; unless
  that result is written back into `<project>.yaml`, the next publish reads every key this machine
  lacked as deleted and publishes the deletions. R7 writes it back.
- **F24. Gap (found in review).** `scripts/live-checks/lib/fugaro-surface.tsv` is generated from the
  command tree (`TestLiveCheckCLISurface`), so every task that adds a command or flag changes it. A
  conflict in it is resolved by regenerating it (plan §1).
- **F25. Gap (found in review; corrected in round 2).** Seven converging paths take the workdir lock
  through `initRun.lockWorkdirs` (`internal/cli/init.go`): the doors, `apply`, `chainApply`
  (`chain.go`), the accounts converge, the repository door, repos enrolment and the write publish.
  `image refresh` takes no lock at all. Every caller moves to one helper that takes both the workdir
  lock and the lease (R22), and `image refresh` takes it too.
- **F26. Wrong (found in review).** A rewrite of the lease body makes a new generation, and the holder
  judges a takeover by generation alone, so a `Pin` that rewrites the body would read as its own lease
  lost. R16.

## 5. Decisions

| # | Module | Question | Answer (2026-12-12) |
| --- | --- | --- | --- |
| D4090 | publish-merge | Which documents get the publish protocol | **The project layer and the shared config**, as recommended. The policy node stays derived from `<project>.yaml`, behind its ETag and D854 guard. **Amended by D4101** (which keys the shared document holds) |
| D4091 | publish-merge | Where the merge base comes from | **Read by the recorded generation from the versioned bucket**, as recommended. No pristine local copy, no new file under `projects/` (F9, F19). A base generation the bucket no longer holds means no base: the publish refuses and names `fugaro config pull`. *Amended 2026-12-28 (#7224): where this machine's settings equal the published ones there is nothing to lose, so the publish goes on and the published copy stands* |
| D4092 | publish-merge | A bucket that moved since the base | **Key-level three-way merge**, as recommended. Different keys merge and publish; a key changed on both sides to different values writes nothing and lists the key with base, ours and theirs. `--ours` or `--theirs` resolves every conflict one way; `--ours=KEY` and `--theirs=KEY` (repeatable) resolve one key. *Spelling corrected in review: a space form is read as a positional argument.* Replaces D854's refuse-and-re-seed for these two documents |
| D4093 | publish-merge | `settings set` default | **Keep apply-at-once**, as recommended. `--no-apply` plus `fugaro apply` is the batch, and `apply` becomes the merging publish |
| D4094 | publish-merge | Command names | **Under `config` and `apply`**, as recommended. Publish is `fugaro apply` (and `fugaro config publish FILE` for the layer). New: `fugaro config status`, `config diff`, `config pull`, `config history`, `config rollback GEN`. No top-level `publish`, `pull`, `set` or `lock` |
| D4095 | update-lease | A held lease | **Fail fast; `--wait` opts in.** **Not the recommendation.** Amends D3465: `fugaro update` refuses at once, naming the holder and `--wait`; `--wait` keeps today's wait (liveness line a minute, thirty-minute cap) |
| D4096 | update-lease | Which commands take the lease | **Every converging door**, as recommended: `setup` on an existing installation, `apply` when an owed step is not a publish, the accounts converges, the repository door, `image refresh`. Each refuses at once when the lease is held. Read-only commands and a publish take none |
| D4097 | update-lease | Lease admin | **`fugaro project lease`** (holder, host, pid, age, pinned generations) **and `fugaro project lease break`**, as recommended. No confirmation (R5); refused in a coding agent's session; logged |
| D4098 | git-mirror | Build the Git mirror | **Build it, optional.** **Not the recommendation** (which was to decline it). Off unless the project names a mirror repository |
| D4099 | git-mirror | How the mirror pushes (open tension between D4098 and the 2026-12-09 ruling) | **Through the credentials service**, as recommended: a `config-mirror` act on the person act route. The service reads the published object at the named generation itself and commits those bytes, so the caller cannot push arbitrary content. A failed push is an owed step `fugaro apply` retries |
| D4100 | config-history | Publish metadata | **User, host, Fugaro version and an optional message**, as recommended: object metadata on every layer and shared-config write; `--message` on `fugaro apply` and `fugaro config publish` |
| D4101 | publish-merge | What the bucket-authoritative project document holds (asked after F4 was corrected) | **Every key of `<project>.yaml` except the personal ones**, as recommended: `user`, `commit_name`, `commit_email`, `endpoints`, this machine's daemon and pending state, the generation records, and derived keys. M0's table decides each key. Supersedes the owner's first answer to the follow-up ("add `terraform`, `providers` and `base_branch`"), which rested on the wrong list in F4's first text |
| D4102 | publish-merge | A sensitive key changed in the bucket by any operator | **No gate.** **Not the recommendation** (which was an `--accept-sensitive` flag like `--executable-changes`). Operators are trusted equally: routes, credential names, the review floor, base branches and the Terraform lists change for every teammate at their next pull or update. The policy publish's existing loosening checks are unchanged (F22) |
| D4103 | publish-merge | Whether an agent session may publish the project document (asked after round 5 found `update --publish-config` and `backends opt-out` publish the shared config from agent sessions today) | **Never, from any agent session**, as recommended. Both paths skip it with one line naming the command for the owner's terminal. Narrows D3425's admission of `--publish-config` for the shared document; the layer keeps D3425 |
| D4104 | publish-merge | What an agent session's policy step builds the node from (asked after round 6: a node built from the agent's local file while the document stays unpublished is reverted by the next teammate update) | **The last pulled document; the agent's project-key changes wait for the owner's own `fugaro apply`**, as recommended. Narrows today: a managed agent's `settings set` of a project key no longer goes live by itself *Amended after review (round 12): "the last pulled document" is the bucket's current generation, never the agent's own record, so an agent cannot choose its view (R28).* |
| D4105 | publish-merge | What the other stages of an agent session's converge read (asked after round 7: installation, compute and images stages would apply the agent's unpublished keys, reverted by the next teammate update) | **The last pulled document, for every stage**, as recommended. The project keys of the config a converge loads in an agent session are those of the generation it last pulled; personal keys stay local *Amended after review (round 12): "the last pulled document" is the bucket's current generation, never the agent's own record, so an agent cannot choose its view (R28).* |

## 6. Resolutions (one defensible answer each)

- **R1. Pristine base by generation.** The record for the project document is a new
  `project_config_generation` in `<project>.yaml`, beside `layer_generation` and `policy_generation`,
  and is itself personal (a field this binary writes and reads, so no version bump).
- **R2. The working copy** of the project document is `<project>.yaml` without its personal keys
  (D4101). A merge result is written back into `<project>.yaml` key by key through the
  comment-preserving editor (`internal/yamledit`), never touching a personal key; a pull never
  overwrites one.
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
- **R6. Pinning.** At its plan, `fugaro update` reads the layer and the project document once, merges
  this machine's changes (the same path as `apply`), records the two generations on the lease by a
  metadata patch (R16) and uses those bytes for the whole run. Its summary names both generations. The policy
  node stays built from `<project>.yaml` after that merge.
- **R7. Migration (amended after review).** The first publish with no `project_config_generation`
  creates `fugaro/project-config.yaml` with `ifGenerationMatch=0` from this machine's working copy,
  unioned with the legacy `fugaro/config.yaml` as today's merge does, and writes the result back into
  `<project>.yaml` (F23). A machine that loses that race adopts the published document: its keys win
  (the bucket is the source of truth), this machine's differing values are listed and its file is
  kept as a backup beside it, as every settings write already keeps one. It merges with an empty base:
  a key only this machine has is added and published conditionally, a key both have with different
  values takes the published value and is listed. No `--force`, nothing asked.
  The layer kept D854's first-run adoption until 2026-12-25; `update` now refuses an unrecorded file
  that differs and names the keys (owner, #6736).
- **R8. A policy node moved mid-update.** The update's policy stage keeps D854's refusal of a moved
  node but does not fail the update: it leaves the policy step owed and prints the one line naming
  `fugaro apply`. Nothing the update pinned changes.
- **R9. Implicit pull.** Only `fugaro update` (at its plan, R6) and `fugaro config pull` pull. Read
  commands never write, as today (`fugaro settings` writes nothing anywhere).
- **R10. Agent sessions (amended in rounds 2 and 5).** The layer publishes in an agent session
  except an executable change (D3425), as today. The project document is never published from any
  agent session, managed or not, by any path (D4103). Today the shared config is skipped under a
  marker by `publishSharedConfig`, but three paths publish it from an agent session:
  `update --publish-config` (calls `publishSharedWarn` directly, `internal/cli/init.go`; admitted
  by D3425, a row in `managed_test.go` and in `docs/ground-rules/agent-flags.md`) and
  `backends opt-out` and `backends use` (no agent fence on the publish; both reach `publishSharedOptIn` in
  `internal/cli/backends.go`). The marker
  check lives in `publishProjectConfig` itself, the one function every path ends in (the two
  wrappers, the `policy` step of `apply` and of a managed `update`, `config rollback`), computed
  there as other commands do (`agentMarker(os.Getenv, stdinIsTerminal(os.Stdin))`), so the owner's
  own IDE terminal is not taken for an agent and no caller's signature changes.
  `backends opt-out` saves the opt-out locally and says in one line that it was not published;
  `update --publish-config`, an explicit request to publish, refuses with that one line and a
  non-zero exit, as it does today when nothing is written. In an agent session the policy node is
  built from the last pulled document, so an agent's project-key change waits, named in one line,
  for the owner's own `fugaro apply` (D4104), and so does `fugaro project policy publish`. Every
  other stage an agent session runs reads the same last pulled document (D4105). *Round 2's text said the skip
  was already total; round 5 found the two paths.*
  `config status`, `diff`, `history` and `project lease` are reads and run anywhere.
  `config pull` writes only this machine's files and is allowed. `config rollback` is a publish.
- **R11. Settings set during an update.** When the lease is held, a `settings set` whose owed steps
  include a converging step saves the change and leaves the steps owed, in one line naming
  `fugaro apply`, instead of failing the write (D4096, D4093).
- **R12. The mirror's destination** is a new `config_mirror: {repo, dir}` in `<project>.yaml`,
  published into the policy node like `reports_commit`, because the service reads its destinations
  from the published node and never from the request. A reader that does not know the member ignores
  it; an older service refuses the unknown act, which fails closed, so no policy version bump.
- **R13. A new object for the new meaning.** The project document is
  `fugaro/project-config.yaml`, carrying `<project>.yaml`'s own `version` (today 3), never a version of its own (`localcfg.Parse`
  folds a version-1 or -2 document's legacy lists (`foldLegacyLists`, `foldLegacyMemberAccounts`), so a
  smaller number would turn operators into admins), read by its own parse: unknown top-level keys are split off first (`localcfg.Parse`
  decodes with `KnownFields(true)`), then `localcfg.Parse`, the shape checks of `checkSharedNode`,
  and every value check `ParseShared` runs (the anchors: name, GCP project, runs bucket, registry
  host, log view and `image_source`; and the bindings of `base_images.*`, `batch.image`,
  `batch.boot_image`, `batch.network`, `batch.subnetwork`, `batch.service_account`, `batch.secrets`
  and `budget.firebase_project` to the project). Dropped are only `sharedForbidden` and the
  never-published refusals D4101 lifts (`base_branch`, `repos.*.base_branch`,
  `repos.*.claude_accounts`); each is named in M3. *Round 3's text named six checks; round 4 found the
  rest, which would otherwise let a published document send teammates' batch VMs to another project.* The
  document is written by teammates' CLIs of other releases, so the split-off keys are carried through
  the merge untouched (CLAUDE.md, "Independent components ignore what they do not
  know"); only a known key with a bad value refuses. `fugaro/config.yaml` keeps its
  meaning for one release: each publish also writes it, unconditionally as today, as `Shared()` of
  `<project>.yaml` after the merge is written back (so derived and shared-only keys such as
  `base_images`, `build` and `compute_prices` stay in it), so a teammate on the release behind keeps reading it; the new CLI never reads it as
  merge input after adoption. Its retirement is a later release's task. A document that fails its
  read on a known key, or is oversized, is never replaced: the publish refuses naming
  `fugaro config rollback`; a rollback carries the unknown keys of the generation it restores. The
  batch opt-in fact (R15 of `docs/batch-run-identity/reconciliation.md`) becomes an ordinary key: its explicit writers
  change it as ours, and the merge carries it.
- **R14. Which `apply` steps take no lease** is an allowlist: the layer, the `policy` step and the
  `config-mirror` retry (GM4; it changes no infrastructure). The
  project document publishes inside the `policy` step, before the node (local and shared writes already
  owe `policy`, `settings.layerSteps`), so no new step or initflow stage is added; the converge's own
  publish reaches it through `publishSharedWarn` (`internal/cli/sharedcfg.go`). An installation whose
  runs bucket is not the default name publishes no project document, as today's shared config does not
  (`publishSharedValue`). Every other step, including one this list does not know, takes the lease.
- **R15. The mirror's file names** are fixed (`layer.yaml`, `project-config.yaml` under `dir`); `dir`
  is held to `personActFileOK` and refused under `.github/` and `.bitbucket`. The act appends to an
  existing branch, unlike the route's create-only acts, and SECURITY.md says so.
- **R16. `Pin` is a metadata patch** on the lease object, like a renewal: it moves the
  metageneration, never the generation, so the holder's own lease is not read as lost.
- **R17. A backend with no generations** (`file://`, `mem://`) answers `ReadGeneration` with
  `ErrNoGenerations`; a publish there has no base, writes as today and says so.

- **R18. A publish while an update runs** (the spec's optional warning, found missing in review). When
  the lease is held, a publish says in one line that an update is running against the generations it
  pinned and that this change applies at the next update; it waits for nothing.
- **R19. An update with no lease** (an unmanaged agent session's skip, no state bucket, a non-busy
  acquire error that warns and goes on): the update still reads and applies the pinned bytes and names
  their generations in its summary; only the record in the lease is skipped.
- **R20. A pulled ceiling raise whose policy publish was refused.** Each teammate's update applies the
  pulled document, runs every stage, and leaves only the policy step owed, in one line naming the
  owner's `fugaro apply` (as R8 does for a moved node); it never refuses the update.
- **R21. A `ConfigVersion` bump.** It happens only for a reshape an older reader would misread
  silently (CLAUDE.md: a version gate only where an old reader would do the wrong thing). A CLI that
  meets a document of a newer version neither publishes nor pulls it, says so in one line naming
  `brew upgrade`, and its update applies the last generation it pulled; an equal or older version
  reads as R13 says.
- **R22. The lease's helper (amended in round 6).** No new helper: `initRun.lockTheDoor(ctx, lc)`
  (`internal/cli/init.go`) already takes the lease and then the workdir locks, for `update` only,
  because `holdUpdateLease` returns early for every other door. UL2 lifts that early return and moves
  the doors in `init.go` (the repository door's call included), `apply` and the write publish to
  `lockTheDoor`; UL4 moves `chainApply`, the accounts converge and repos enrolment, and adds it to
  `image refresh` at its command door only (never as a stage inside a run that holds the lease). A
  source test then refuses any `lockWorkdirs` call outside `lockRoots`.
- **R23. The layer's executable-key gate after a merge** judges the merged result against the
  generation it replaces (theirs), so another operator's executable change never refuses an agent's
  publish of its own keys.
- **R24. Every shared-config writer moves.** `publishSharedWarn` (the converge) and
  `publishSharedOptIn` (the batch opt-in written by `internal/cli/backends.go`) both reach the project
  document; neither calls the union merge after adoption.
- **R25. The update's policy step and the pin.** During an update the policy step publishes the
  project document only conditional on the pinned generation; when the bucket moved, it leaves the
  step owed in one line naming `fugaro apply`, as R8 does, and builds the node from the pinned bytes.
- **R26. The legacy copy keeps a withdrawal.** M7's write of `fugaro/config.yaml` keeps
  `MergeSharedOptIn`'s rule for the batch opt-in (`internal/localcfg/shared.go`): the published
  copy's value wins on an ordinary publish, so a teammate on the release behind who withdrew Batch is
  never turned back to `in` by a newer CLI's publish.
- **R27. An update's own publishes.** The converge's mid-run publishes (the five callers of
  `publishSharedConfig`: `writeConfig`, `imagesStage.record`, `recordBatchBlock`, `writeRepoConfig`,
  `forgetSharedRepo`) become merges: a merge
  equal to theirs writes nothing, and inside an update each write is conditional on the pinned
  generation and moves the pin forward, so a plain update leaves nothing owed and adds a generation to
  `config history` only when it changed a key. When that conditional write fails because the bucket
  moved, the update does not re-merge and writes nothing back; it leaves `policy` owed in one line, as
  R25 does, so later stages still apply the pinned generation.
- **R28. An agent session's view and its file (amended in round 9).** In an agent session the
  converge's engine holds the last pulled document's project keys (D4105) while `<project>.yaml`
  keeps the agent's unpublished ones (D4104). Every write of a whole `Config` the engine holds goes
  through `initRun.writeLocalConfig` (`internal/cli/init.go`; eleven callers: `writeConfig`,
  `refreshLocalOptIn`, the repository door's `writeRepoConfig` and `forgetSharedRepo`,
  `recordBatchBlock`, `imagesStage.record`, the credentials, policy-migrate, project-pause, stages and
  routing-migrate writers). In an agent session it writes only the members the stage changed against
  the pulled view, each whole, onto the file's current bytes, and leaves every other member as the
  file has it. The other writers of the file (about 25: the generation records, `rewriteLocal*`,
  `settings` writes, `userSave`, restore, the update migrations, `optProjectIn`) edit the file's own
  bytes key by key or re-read it first, so they keep the agent's members already; a source test
  refuses a `writeFileAtomic` of a marshalled `Config` outside `writeLocalConfig` and a named
  allowlist. The reads are closed the same way, by one seam rather than a list (rounds 9 to 11 each found
  another reader): in an agent session every read of `<project>.yaml` in `internal/cli` that feeds a
  stage goes through one loader that overlays the published project keys. *Amended in round 12:* the
  view is the bucket's current generation of the document, judged by the bucket and never by the
  agent's own `project_config_generation` record, which the agent can edit (deleting it, or naming an
  older generation, must not put its file live); "no document yet" likewise means the bucket holds
  none. *Round 13:* which bucket is fixed too: in an agent session the view is read from
  `gs://fugaro-runs-<gcp_project>`, the anchor `publishSharedValue` already uses, never from the
  agent's own `bucket_url` or `runs_bucket` (which the agent can edit). *Round 14:* that read decides
  alone. The default bucket holds a document: it is the view, whatever the file says. It holds none
  (a project that has not published one yet): the converge reads the file as today. (A managed
  project always has the default runs bucket, `managed_flag.go`, so no managed installation lacks one.)
  The read uses the storage client that honours `endpoints.storage`, as the managed read's
  `c.Storage` does. It fails (no storage reachable at the default name): the agent session refuses in one line naming the owner's terminal, never
  falling back to the file. Limit: `endpoints.storage` stays honoured for the fake, so an
  agent running its own storage fake already controls all of the converge's storage I/O; that case
  is not covered. This keeps D4104 and D4105's intent (an agent's project keys wait for the owner) where "the
  last pulled document" would let the agent choose the view. A source test matches every call of
  `localcfg.Load`, `localcfg.LoadProject`, `localcfg.Select` and `localcfg.Parse` in `internal/cli`
  outside the loader, against an allowlist keyed by enclosing function, each entry with its reason:
  validates bytes it is about to write; re-reads the file to edit it key by key (`optProjectIn` and the
  generation records among them; read through the overlay they would write pulled keys over the
  agent's); reads only personal keys (`optInMissing`); read-only report (`doctor`); feeds no converge (the
  orchestrator's cycle, workspace reads, `config list`); door selection
  that reaches `setProject` before any stage (`selectProject`'s callers; `refreshPreflight`, which uses
  the config before `setProject`, moves to the loader); path lookup (`policyConfigPath`). The overlay
  is one function: M5 builds it inside `initRun.setProject`, which keeps its signature and reads the
  bucket with `r.cmd.Context()`, holding a failed read on `r` for `lockTheDoor` and `runStages` to
  refuse in one line; M5c's loader wraps the same function. Known readers it moves: the image refresh's reload step
  (`image_refresh_steps.go`, used as a stage inside `update`) and its door's preflight
  (`refreshPreflight`, before `setProject`), `convergeSharedEnrolments`' reload (a `localcfg.Parse`) and the repos
  removal's read-back (`project_repos_rm.go`). `chainApply` and enrolment already reach `setProject`. The engine reloads from a write (`writeConfig`'s `*lc, old = *fresh, cur` and
  later `*lc = next`, `recordBatchBlock`'s `s.e.lc = &next`, `imagesStage.record`'s
  `s.e.lc = &engine`) keep the pulled view and take only their stage's members. The source test on
  writes matches `writeFileAtomic` and `writeFileAtomicGuarded`. With no document published yet (the first update of this release,
  before the owner's own run), an agent session's converge
  reads the file as today, builds the node from it, and says in one line that the owner's own
  `fugaro update` creates the document.

## 7. Open tensions and open items

- **Tensions.** None open. T1 (D4098 against the 2026-12-09 ruling) was asked and settled by D4099.
- **O1.** Version skew after R13: a teammate on the release behind keeps reading and writing the
  legacy `fugaro/config.yaml`, which the new CLI no longer merges from, so an older CLI's publish
  cannot reach the project document. What an older teammate cannot see is any key outside the legacy
  projection, as today; and an older CLI's `setup` or `apply` takes no lease (D4096 ships with this
  release). Accepted; no operator step.
- **O2.** The GitHub host of the `config-mirror` act (GM3) needs the project's GitHub App installed on
  the mirror repository. Whether the setup or enrol flow should offer that is not decided; GM3 refuses
  with the fix when it is missing.
- **O3.** M0's table of personal keys is the owner's to read in M0's pull request: a key wrongly
  marked project is published to every operator.
- **O4–O7** (left by round 3) were settled after it, at the owner's word to go on reviewing: R20,
  R21, R22, and the task splits M5/M5b and UL2/UL4. GM1, GM2, UL1, GM5, K1, M5 (eleven, two of them test rigs), M5b (nine) and M3 (eight) stay
  over five files, each with one-line rows or a doc beside its code.

## 8. Checks taken

Block Checks 1180–1189; 1180–1182 used, owner-run.

- **Check 1180.** Two machines publish the layer and the project document against a real bucket: different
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
  `fugaro/project-config.yaml` (and the layer) at a noncurrent generation. Not checked in the Terraform; GM2 checks it and adds
  the grant in `deploy/terraform` if missing (a Terraform change, so `fugaro update` applies it).
- **U3.** That `objectViewer` on the runs bucket (a launcher's grant) can list noncurrent versions for
  `config history`. Believed yes (`storage.objects.list` with `versions=true`); CH2's fake test cannot
  prove it, Check 1180 reads history from a launcher's account.
- **U4.** That no field of `<project>.yaml` holds a secret value (the design says names only, as
  `project_secrets` and `workflow_secrets` do). M0's table test checks every field's type and
  comment; a field that does hold one is personal.

