# Update overhaul: reconciliation

Checked against `origin/main` at `4e0a5041f` on 2026-11-28. **Where this file and [spec.md](spec.md) disagree, this
file wins.** Every decision below was answered by the owner on 2026-11-28.

## Modules

The spec bundles five capabilities that ship and are verified apart. The owner approved this map (D3460).

| Id | Owns | Depends on |
| --- | --- | --- |
| `noop-update` | R1: a repeat update skips what has not changed; the screen says so | — |
| `version-only-images` | R4: a Fugaro or Claude Code version change rebuilds nothing; the runner floor | ground-rules VS3b, VS4 |
| `secrets-audit` | R5 and the orthogonality principle: the report, no migration | — |
| `update-parallel` | R3: locks per root and per build, a stage graph, progress per task | `noop-update` (the stage file) |
| `project-update` | R2: every repository in one update; `--repo` hidden | ground-rules UO2, update-from-anywhere I1, ground-rules VS3b |

Edges point one way. Much of R2 and R4 is already planned in [ground-rules](../ground-rules/) and
[update-from-anywhere](../update-from-anywhere/); this plan builds on those tasks rather than repeating them.

## Assumptions

- A1. "Project" is the Fugaro project: many repositories, one GCP project, one installation.
- A2. "Image" means a catalog entry's image. Per-repository derived images are off (`repoImagesOff = true` in
  `internal/cli/image.go`, docs/repo-image-removal).
- A3. "The credential service" is `internal/credsvc`, deployed by `update` on every installation.
- A4. "Under a minute" is measured on the owner's machine against project `fugaro`, with no change between the
  two runs and none made by hand in the cloud.
- A5. The Ground Rules Spec is [docs/ground-rules](../ground-rules/); its decisions stand unless one here amends
  it by number.

## What the repository already has

| Spec concept | What exists |
| --- | --- |
| Skip apply on an empty plan | `tf.TF.Plan` (`-detailed-exitcode`), `initRun.installRoot` (F1) |
| Changed / skipped / failed per step | `initflow` states; `--json` `StageResult.State` (F6) |
| One project-level update | Partly: `reconcileRepoJobs` covers every repository; UO2 and I1 plan the rest (F8) |
| Private shallow checkouts | The build's own `--depth 1` clone in Cloud Build; update reads through the forge (F10) |
| Global lock | A local `flock` per project, `infra.LockWorkdirs` (F13) |
| Images built early, in parallel | Catalog builds in the background on one worker; VS3b makes it four (F15) |
| Self-update at job start | Merged: `internal/selfupgrade`, `exec.go` `upgradeToStamp` (F18) |
| Input hash | GCS image records, not labels (F21) |
| `image build --force` | Absent; `image build` always builds; `--force` is on `image check` (F22) |
| Minimum supported version | `required_cli`, for CLIs only (F23) |
| Secrets inventory | `docs/secrets-brokering/secret-readers.md`, Secret Manager readers only (F26) |

## Findings

### noop-update

- **F1. Exists.** Every root is planned with `-detailed-exitcode`, and apply is skipped when nothing changed
  (`tf.TF.Plan`, `initRun.installRoot`; the same in `planRepo`, `init_firebase.go`, `init_compute.go`,
  `workspace_create.go`). `engineStage.Apply` reports such a stage as "No changes".
- **F2. Gap.** Nothing skips the plan itself. `engineStage.Check` returns "plans when applied" unless a stage's
  own skip predicate fires, so each Terraform stage pays `init` and a refreshing `plan` on every run. The
  installation root is planned by three stages (`newInstallationStage`, `newInstallation2Stage`,
  `newCredentialsStage`) and once more by `fillCredentialsAudience`. No input fingerprint exists. D3464.
- **F3. Wrong, as far as the code shows.** Nothing in `deploy/terraform/gcp` changes on every run: no
  `timestamp()`, `random_*`, `uuid()`, `replace_triggered_by` or `terraform_data`, and Cloud Run resources
  ignore `client`. The credentials service gets a revision only on a plan diff. A likely diff source is
  `infra.RefreshCredentialsServiceJobAccounts`: it unions the rows already deployed with rows derived from this
  machine's local config and sorts them, so job and review rows only grow, but the shared table's repositories
  come from `lc.Repos` and flip between two machines. U1; D3472.
- **F4. Exists, partly.** Some stages skip by comparing state: the credentials-service stage compares release
  versions (`servicesImageStale`), the images stage compares digests, the unit stage compares bytes,
  `reconcileRepoJobs` compares job images, `backfillRunSummary` creates only when absent. Service images are
  digest-pinned (`resolveCredentialsImage`).
- **F5. Gap.** `initEngine.writeAdminList` (`update.go`) writes its bucket object on every update by design. The
  tail steps in `initEngine.outcome` print free-form lines, not step lines.
- **F6. Exists, partly.** `initflow` has `done`, `changed`, `skipped` and `failed`, and `--json` keeps them
  apart, but `loop.endStep` draws `done` and `changed` with the same tick. D3474.
- **F7. Gap.** Nothing measures an update's duration. The idempotency tests (`TestUpdateConvergesTwiceAndSaysNoChanges`,
  `TestUpdateSecondRunWritesNothing`, `TestUpdateIsIdempotent`) assert no apply but count no plans. U2.

### project-update

- **F8. Wrong, partly.** A plain update already reaches many repositories for job images: `reconcileRepoJobs`
  (`update_jobimages.go`) reads each one's `fugaro.yaml` and moves its jobs, but it iterates `lc.Repos`, the
  repositories this machine's config lists, not every enrolled one. The repository stage
  (`newRepositoryStage`) still covers only the working directory's checkout, because `enrolledReposImpl`
  (`update_repos_stub.go`) is still the stub. update-from-anywhere I1 replaces it with `readEnrolledRepos`;
  ground-rules UO2 retires the per-repository roots. D3476.
- **F9. Rule.** The spec keeps `--repo` as a hidden escape hatch; the owner's D3420 (ground-rules UO4a,
  approved, not started) deletes it. Today the flag is neither hidden nor deprecated (`newInitCmdWith`). D3461.
- **F10. Exists.** Nothing in `update` needs a checkout. `internal/repofiles` `Read` reads through the forge with
  a token the credentials service mints (`enrolledProvider`). An image build clones its own source in Cloud
  Build (`images/derived/cloudbuild.yaml` step `source`, `--depth 1`; `catalogCloneStepID` in
  `internal/backend/gcp/catalog.go`) with a credential from the service. That clone is the private shallow
  checkout. D3462.
- **F11. Gap.** `reconcileRepoJobs` opens repositories with `openRepoJobFiles = OpenProvider`, the
  environment's provider, not the service mint the spec requires ("Access to repos uses the existing credential
  service path"). Task PU1.
- **F12. Exists.** "Every image that needs rebuilding" is the catalog's stale set (`imagesStage.staleCatalog`).
  ground-rules VS3b (#4264, open) makes it background and four at a time.

### update-parallel

- **F13. Wrong.** The lock is neither per repository nor in the cloud. It is a local `flock` per project
  (`infra.LockWorkdirs`, `WorkdirLockPath` under `XDG_STATE_HOME`), taken by `runInit`, by `repoEngine` when
  not embedded, and by `apply.go`, `chain.go`, `write_publish.go`, `accounts_add_converge.go` and
  `project_enroll_converge.go`. It never waits. It exists because `PrepareWorkdir` rewrites the module tree
  under the project's workdir (`update_lock_test.go`). It does not exclude a second machine.
- **F14. Exists.** Each root has its own state prefix (`StatePrefixInstallation`, `RepoStatePrefix`, …) and the
  GCS state lock (`-lock-timeout=60s` in `internal/infra/tf`). Roots in parallel do not collide on state.
- **F15. Gap.** No lock covers an image. `image_build_lease.go` is a budget reservation. Two updates on two
  machines can build one catalog entry twice.
- **F16. Gap.** Stages run one after another (`initflow`), in the fixed order of `initStages`; the images stage
  starts after the installation and Firebase roots.
- **F17. Rule.** After UO2 and UO6 no per-repository root exists, so "one lock per repo" would guard no
  Terraform. A repository's remaining writes (job moves, records) are idempotent API writes. D3465.

### version-only-images

- **F18. Exists.** Self-upgrade at job start is merged and shipped in v0.30.0 (ground-rules VS0, VS1, VS2, VS5):
  `exec.go` `upgradeToStamp` reads `task.Spec.CLIVersion` and `selfupgrade.Ensure` installs that release,
  checked by sha256. The target is the launching CLI's release (D3441), not "the project's target". D3471.
- **F19. Wrong.** The Fugaro version reaches every rebuild trigger, not only `update`'s:
  - the base image is built per release with `fugaro` baked in (`images/base/Dockerfile`), and catalog images
    build `FROM` it by digest;
  - `gcp.TemplateSalt(version)` hashes the version, and `DecideCatalog` compares the salt and the base;
  - `catalogBaseStale` marks every entry stale on a release; VS3b fixes only this one;
  - on the derived path, off while `repoImagesOff` holds, `triggers` and `refreshVerdict` do the same;
  - `imagecheck.Key` hashes `base:BaseRef@BaseDigest` too, but its only caller (`refreshSharedImages`) is
    refused by `refuseSharedNotShipped`, so it triggers no build today.
- **F20. Gap.** Claude Code is pinned in the base (`CLAUDE_CODE_VERSION` and its sha256 per arch). The epoch
  test (`imagecheck.BaseEpoch`) hashes `images/base`, so a Claude Code bump forces an epoch bump and an eager
  rebuild of everything. D3466.
- **F21. Exists, elsewhere.** Input hashes live in GCS records: `imagecheck.Record` (`KeyFiles` as git blob
  IDs, `ImageConfigHash`, `Key`) and `CatalogRecordState` (`DefinitionSHA256`, `ContextSHA256`, `Epoch`).
  The only labels are revision, created and `dev.fugaro.base.digest`. D3469.
- **F22. Wrong.** `fugaro image build` has no `--force` (`newImageBuildCmd`); it checks no staleness and always
  submits. `--force` is on `image check`. D3470.
- **F23. Gap.** No runner floor exists. `required_cli` fences CLIs, and the runner never reads it. A runner
  older than v0.30.0 refuses a stamped task with a parse error (D3448's window). D3467.
- **F24. Exists.** The base-image epoch (`imagecheck.BaseEpoch`, VS3a) and age staleness (`DefaultMaxAge`, 14
  days) are on main. The nightly rebuild is paused by default (`catalog_check.paused`) and capped at one build
  (`catalogRunBuildCap`); VS4 (#4263, open) unpauses it. D3468.

### secrets-audit

- **F25. Exists.** `docs/secrets-brokering/secret-readers.md` is current and test-enforced
  (`deploy/terraform/secret_readers_test.go`), for Secret Manager readers only. It does not cover KMS keys,
  device storage, local files or environment hand-offs. The audit ([secrets-audit.md](secrets-audit.md)) does.
- **F26. Rule.** "Credentials must never be part of a job's name" is broken today: `infra/projectjobs.go` builds
  one shared job per account a profile serves (`config.ProjectJobAccounts`). model-credentials-routing X6 and
  X7 (release 2) retire it. D3473.
- **F27. Rule.** "No infrastructure may scale with the number of secrets" is broken today:
  `google_secret_manager_secret.project` is `for_each = var.project_secrets`, with operator grants per secret,
  and `modules/project/sa.tf` and `modules/workflow/sa.tf` grant per `job_secret_names`. Adding a project-wide
  secret through config is a Terraform apply. The audit lists it; migration waits on the owner's review.
- **F28. Gap.** "Nearly complete" leaves the largest item open: `config.ServiceHeldSecretNames` is empty, so
  the GitHub App key is still mounted on per-repository jobs, shared jobs and the coordinator. The audit lists
  it with the rest.

### Found by the first review round, 2026-11-28

- **F29. Gap.** A skipped Terraform stage reads no outputs: `initRun.installRoot` reads them after plan or
  apply, and later steps need them (`reconcileRepoJobs` returns when `e.r.res.Outputs` is nil). NU2 caches them
  with the fingerprint.
- **F30. Rule.** The lock is taken at the door on purpose, so a refusal is one line and not a failed stage
  (`init.go`, before the first `PrepareWorkdir`). A binary a release behind takes only the old project-wide
  file; UP1a keeps it fenced by taking that file in shared mode.
- **F31. Gap.** Jobs, builds and the catalog check can write parts of the runs bucket (`locks/`, `runs/`,
  `builds/<slug>/catalog/`), so a lease there could be planted to stop every build. Only operators write the
  state bucket (`google_storage_bucket_iam_member.state`); the lease lives there (UP2).
- **F32. Gap.** After UO2 every update plans the installation root, so two updates still collide: the second is
  refused on one machine and fails after Terraform's 60-second state-lock timeout on another. D3465 amended.
- **F33. Gap.** The nightly catalog job runs as an account that cannot write the state bucket, so it cannot take
  UP2's lease; update and the nightly job can still build one entry at once. O3.

### Found by the second review round, 2026-11-28

- **F34. Wrong (in the first plan).** The enrolled list is not free of one machine's config:
  `readEnrolledRepos` starts from `in.LC.Repos` and adds the published admits, so taking NU4's table from it
  would not make two machines agree. NU4 unions with the deployed rows instead (D3472).
- **F35. Gap.** A fingerprint not tied to the state lets an apply by another command or an older binary go
  unseen for up to 24 hours. The fingerprint names its state's generation (NU1).
- **F36. Gap.** Terraform's state lock lasts one command, so a second machine's update can slip between the first
  one's stages. D3478.
- **F37. Gap.** Locks taken by stages as well as at the door would deadlock one process on itself, and unordered
  waiting locks two updates on each other; a wait with no cap breaks "no command may hang". Locks are taken at
  the door only, in sorted order, and a wait is capped (UP1a, UP1b, UP3).
- **F38. Rule.** `reconcileRepoJobs` runs in an agent session under the managed gate
  (`agentMarker != "" && !gateUnderway()`), where D3352 refuses the service mint, so PU1 keeps today's
  provider there.
- **F39. Gap.** D3468 had no task: VS3b still builds age-stale entries in `update`. VI6 carries it.

## Decisions

All answered 2026-11-28 by the owner.

| # | Module | Question | Answer |
| --- | --- | --- | --- |
| D3460 | all | The module map | As recommended: the five modules above. |
| D3461 | project-update | `--repo`: hide or delete? | As recommended: hide and deprecate it now; delete it two releases later. **Amends D3420**: ground-rules UO4a hides the flag instead of deleting it (its other removals stand); update-from-anywhere U12 deletes it, two releases after UO4a ships. |
| D3462 | project-update | Private checkouts | As recommended, after the owner asked whether a build needs one: it does, and has one, in Cloud Build (F10). No local checkout cache. Update keeps reading through the forge. |
| D3463 | secrets-audit | Where the audit lands | As recommended: [secrets-audit.md](secrets-audit.md) in this pull request. No migration task until the owner rules on it. |
| D3464 | noop-update | How a repeat run gets under a minute | As recommended: a fingerprint per root (rendered tfvars, the embedded module tree, the CLI release) stored beside the root's state after a clean plan or apply. An equal fingerprint skips the plan; a fingerprint older than 24 hours plans anyway, to catch hand edits. The installation root is planned at most once per run. Detailed after review: the hash also covers the Terraform binary's version, and a fingerprint names its state's generation, so an apply by anything else voids it (F35); the once-per-run rule is refined by D3477. |
| D3465 | update-parallel | What replaces the lock | As recommended: a local lock per Terraform root, and a conditional-write lease per catalog entry so no two updaters build one image. Repository writes take no lock. **Amended after review, confirmed by the owner the same day (F32):** the premise of per-repository parallelism goes with UO2, so a second update waits for a held lock, with liveness lines, instead of being refused, and Terraform's state-lock timeout rises to 15 minutes; the waiter then finds nothing to do. The lease lives in the state bucket (F31). |
| D3466 | version-only-images | Claude Code | As recommended: the runner installs the release's pinned Claude Code, checked by sha256, when the image's is older; the epoch ignores the Claude Code pins. |
| D3467 | version-only-images | The runner floor | As recommended: a floor constant, the first release with VS5 (0.30.0). `update` rebuilds a below-floor entry eagerly and waits; a launch onto one is refused in one line naming `fugaro update`. |
| D3468 | version-only-images | Age-based rebuilds | As recommended: kept, in the nightly job only; never in `update`, never on a version. **Amends D3446 and ground-rules VS3b**, whose `update` submits age-stale entries in the background: `update`'s stale set is the epoch (and the floor, D3467) only. *Corrected after review: the first text said it amended nothing.* **Amended 2026-12-04:** the set also holds an entry whose base image names an earlier release than the base the run would build FROM (the 2026-12-04 incident: a catalog project's jobs halted on the release behind's runner while the epoch stood still); a custom base the run never moves is left as it is, and age stays the nightly job's. **Amended 2026-12-05:** the nightly catalog check rebuilds an entry whose record's base image names an earlier release than the job's own base too — reversing the 2026-12-04 amendment's "the nightly job is unchanged" for this one trigger — because the entry holds a runner older than the launcher's stamp and a run on it halts at the identity claim; either base naming no release is carried past (unknown is not older). |
| D3469 | version-only-images | Where the inputs hash lives | As recommended: the record decides; each build also writes `dev.fugaro.inputs=<hash>` as a label. Detailed after review: no record holds one inputs hash, so the label's hash is sha256 over the catalog record's `DefinitionSHA256`, `ContextSHA256` and `Epoch`, added in `CatalogBuildRequest` so the template does not move (VI3). |
| D3470 | version-only-images | `image build --force` | **Resolution.** `image build` already always builds; it is the manual rebuild. No flag is added; the spec's bullet holds as written of `image build`. |
| D3471 | version-only-images | The self-update target | **Resolution.** The launcher's stamp (D3441), with `required_cli` as the CLI floor. "The project's target" is read as that stamp. |
| D3472 | noop-update | The credentials service's churn | **Resolution, amended after review (F34).** The shared table is unioned with the rows already deployed and sorted, as the job and review tables are, so no machine's shorter list removes a row. Check 960 shows the second run's plan first. *First text: inputs from published project data; no such list exists.* **Amended 2026-12-06 by [docs/shared-table-removal](../shared-table-removal/):** on the retiring doors a shared or review row leaves when its job does. The clause that a repository leaves the table only through the command that removes it from the project is struck: no such command exists, a fallback row's repository list still only grows (D3780) and `pairShared` bounds it. |
| D3473 | secrets-audit | The orthogonality principle | **Resolution.** One line in CLAUDE.md's "Things that bite" (OR1). The per-account jobs retire under model-credentials-routing X6/X7; per-secret infrastructure is an audit item. |
| D3474 | noop-update | Step status on screen | **Resolution**, following D3435. A stage that changed nothing draws a distinct "unchanged" mark; the tail steps print step lines. |
| D3475 | update-parallel | Output with parallel stages | **Resolution**, following D3436. A step's line prints when it ends, named; a TTY shows the running steps with elapsed time. **Deferred after review (UP3b):** the loop runs ready stages at once, but the CLI's only applying door sets `Options.SharedState`, which settles a wave one stage at a time (its `initEngine` is one machine's state and is not re-entrant), so `fugaro update` gets the graph's order and account but not yet its concurrency; the concurrency is pinned in `internal/initflow/graph_test.go` and lands for `update` when the engine is per-stage. The images edge still fires under the serial loop (`sortWave` runs the waiving stage first), so its builds precede the installation root's plan. |
| D3476 | project-update | The multi-repository update | **Resolution.** UO2, I1 and VS3b carry it. This plan adds the enrolled list and the service mint for job moves (PU1; under the managed gate an agent session keeps today's provider, F38) and the end-to-end test (PU2). |
| D3477 | noop-update | Installation-root plans on a changing run | As recommended: a repeat run plans it zero times; a changing run plans it once, and once more only when a stage between moved one of its inputs, with the log naming it. Refines D3464 without a stage-order refactor. |
| D3478 | update-parallel | Concurrent updates on two machines | As recommended: a project-wide update lease in the state bucket for the whole run, renewed each minute, expiring on its own if the holder dies; another machine waits on it, capped at 30 minutes, then is refused in one line naming the holder. Extends D3465. |

## Open tensions

None.

## Open items

- O1. The release that deletes `--repo` (update-from-anywhere U12) is two releases after the one that ships
  ground-rules UO4a. No number is named until that release is cut.
- O2. The audit's recommendations wait on the owner's review. No migration task exists in this plan.
- O3. The nightly catalog job does not take UP2's lease (F33), so it and an update can build one entry at
  once. A double build costs one build; the record upload carries no generation precondition
  (`internal/backend/gcp/catalog.go`), so the last writer wins, and both describe a good build. A fix needs a
  lease the job's account can write and builds cannot, and is left for a later plan.
- O4. ground-rules VS3b's open pull request (#4264) keeps age in `update`'s stale set; VI6 removes it after
  VS3b merges (D3468, F39).
- O5. A fingerprint younger than 24 hours hides a change made by hand in the cloud for up to that long; `update`
  no longer reverts drift on every run. This is D3464 as answered, stated here so the owner sees the cost.
- O6. `apply`, `chain`, the after-write hook, `project repos` converge and `accounts add` converge take the
  local lock but not the update lease (D3478), so on another machine they can still run between an update's
  stages, as today. Accepted for this plan; Terraform's state lock still serializes each command.

## UNVERIFIED

- U1. That the credentials service redeploys on a repeat run, and why (F3). Check 960, run by the owner, captures
  the second run's plan.
  **Read 2026-12-08** (the owner's `fugaro update --plan-only` right after a converge, installation `fugaro`): the
  credentials service did not redeploy (`credentials-service` skipped, the recorded image already this release's;
  `installation` unchanged). What ran again was `policy` (the local config still carried `claude_accounts`, fixed by a
  follow-up) and the repository onboarding. One machine, one read: the cross-machine shared-table case is not shown.
- U2. The spec's timings: about 15 minutes for an upgrade, many minutes for a repeat, 9–10 minutes per build.
  Nothing in the repository measures them. Check 960 times the repeat run.
- U3. That a self-upgrade takes seconds. The fetch's timeout is 5 minutes and nothing measures it. Check 961.
- U4. Whether a repository root's plan reads installation outputs, which would order them in the stage graph.
  UP3 settles it in code; after UO6 the question is moot.
