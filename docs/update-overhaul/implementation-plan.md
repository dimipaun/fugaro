# Update overhaul: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no
task is approved: each needs the owner's explicit go.** Decisions D3460–D3478 were all answered on 2026-11-28.

This plan builds on two others and does not repeat them:
- ground-rules **UO2** (every repository on shared jobs), **UO4a** (now hides `--repo`, D3461), **VS3b**
  (#4264, background builds, four at a time; amended by D3468) and **VS4** (#4263, the nightly rebuild);
- update-from-anywhere **I1** (every enrolled repository read through the forge) and **U12** (deletes
  `--repo` two releases after UO4a ships, D3461).

A task that waits on one of them, or on an owner-run check, says so under "Waits outside this plan" and is not
launched before it lands.

## Conventions

- `CLAUDE.md`, and `.claude/rules/terraform.md` for `internal/infra/**`, `.claude/rules/credentials-service.md`
  for NU4 and PU1.
- **The update HARD RULE.** Every task that changes `update` keeps it safe with runs in flight
  (`TestUpdateLeavesARunInFlightRunning` stays green) and converges an installation the release before left:
  no fingerprint yet plans as today; a catalog record with the old salt fires nothing; a binary a release behind
  on the same machine is still fenced from the new one's workdirs.
- **Fugaro asks for nothing.** No task adds a prompt. Waiting on another update's lock (UP1b) prints liveness
  lines and asks nothing. A refusal (VI5) is one line with its fix.
- **Laconic output.** Every new line on screen passes `TestMessagesAreLaconic`
  (`internal/cli/laconic_census_test.go`); the allowlist only shrinks.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, a fake Terraform; no secret-shaped literal.
- Targeted tests, never a whole package: each task's command below.
- Boundaries. **Always**: the red test first; the decision numbers in the commit. **Ask first**: a new
  dependency, a change to a stored record's schema, a Terraform variable. **Never**: a live cloud action by an
  agent; an edit under `.github/workflows/`; a deletion of a failing test.
- Rigor is `startup` for this repository, and the decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A repeat update plans no root, applies nothing, makes no mutating Cloud Run admin call and writes no bucket or RTDB object other than its own update lease (UP1b) | NU3 |
| A skipped root's outputs come from the cache written with its fingerprint, so later stages see what a plan would have read | NU2 |
| A fingerprint is written only after a clean apply or an empty plan: never on a plan-only run, a refused or stopped apply, or one with a deferred change (D3450, D3456) | NU2 |
| A fingerprint's age is the object's server time, and an age below zero is stale | NU1 |
| A fingerprint names the generation of its root's state; any apply that moves the state, by any command or machine, voids it | NU1 |
| A fingerprint, a lease or a record is written only where the run may write the cloud: in an agent session, only under the managed gate, as `writeAdminList` does today | NU2, UP1b, UP2 |
| A repeat run plans the installation root zero times; a changing run plans it once, and once more only when a stage between moved one of its inputs, with the log naming that input (D3477) | NU2 |
| A second update, on this machine or another, waits for the first and then finds nothing to do; a wait is capped at 30 minutes and then refused in one line naming the holder | UP1a, UP1b |
| Locks are taken only at the door, in sorted order; no stage takes one, so neither one process nor two updates can deadlock | UP1b, UP3 |
| Two machines' updates never build one catalog entry twice, and no job or build account can plant a lease | UP2 |
| A Claude-Code-only change fires no catalog rebuild trigger; a Fugaro-version-only change fires none in the nightly job or `image check`, but `update` rebuilds a catalog entry whose base names an earlier release than the base the run would build FROM (amended 2026-12-04) | VI1, VI4a, VI6 |
| An upgraded `claude` binary is checked by sha256 and lands in a read-only directory that the per-stage check covers | VI4a, VI4b |
| A runner below the floor never receives a task | VI5 |
| Outside an agent session under the managed gate, job moves cover every enrolled repository and never read one with the environment's credential; under the gate they keep today's `lc.Repos` and provider | PU1 |
| `update`'s own stale set is the epoch, the floor and a base image from an earlier release than the base the run would build FROM, never age (D3468, amended 2026-12-04) | VI6 |

## Slices

1. **A repeat update is a no-op** (`noop-update`): NU1, NU2, NU3, NU5, NU6, then NU4.
2. **A version change rebuilds nothing** (`version-only-images`): VI1, VI3, VI4a, VI4b, VI5, VI6.
3. **Concurrent and parallel update** (`update-parallel`): UP1a, UP1b, UP2, UP3.
4. **One update for the project** (`project-update`): PU1, PU2.
5. **Rules and docs** (`secrets-audit`, all): OR1, DOCU.

The secrets audit itself is [secrets-audit.md](secrets-audit.md), in this pull request (D3463); its migration
waits on the owner's review and has no task here.

**Considered and declined.** A task changing `imagecheck.Key` (it hashes the base release). Its only caller,
`refreshSharedImages`, is refused by `refuseSharedNotShipped`, so the key triggers no build today; a change
would also need a new `KeyVersion`. The derived per-workflow path (`triggers`, `refreshVerdict`) is left as it
is while `repoImagesOff` holds; docs/repo-image-removal retires it.

## Tasks

### NU1: fingerprints are computed and stored
- Acceptance: `internal/infra/fingerprint.go` defines `Fingerprint{Root, Hash string; Outputs json.RawMessage}`,
  `FingerprintStore` (`Read(ctx, root) (Fingerprint, time.Time, bool, error)`, where the time is the object's
  `Updated`; `Write(ctx, Fingerprint) error`) and `ComputeFingerprint`; a fingerprint carries the generation of
  its root's state object when it was written, and reads as stale once the state's generation has moved (one
  metadata read); the hash covers the rendered tfvars,
  the embedded module tree of that root, the CLI release and the Terraform binary's version; equal inputs give
  equal hashes on two machines; any one input moving changes it; the GCS store reads and writes
  `fugaro/<root>/fingerprint.json` in the state bucket (operators only, `google_storage_bucket_iam_member.state`)
  with a generation precondition; an `Updated` in the future reads as stale.
- Files: `internal/infra/fingerprint.go` (new), `internal/infra/fingerprint_store.go` (new),
  `internal/infra/fingerprint_test.go` (new).
- Interfaces: produces the types and the store NU2 calls.
- Tests: `TestFingerprintStable`, `TestFingerprintMovesOnTfvars`, `TestFingerprintMovesOnModules`,
  `TestFingerprintMovesOnRelease`, `TestFingerprintMovesOnTerraform`, `TestFingerprintStoreRoundTrip`,
  `TestFutureFingerprintIsStale`, `TestForeignApplyVoidsFingerprint`.
- Command: `go test ./internal/infra/ -run 'TestFingerprint|TestFutureFingerprintIsStale|TestForeignApplyVoidsFingerprint' -count=1`
- Red step: `TestFingerprintMovesOnTfvars` fails with no hash function.
- Depends on: none.
- Commit: `update-overhaul NU1: a fingerprint per Terraform root (D3464)`
- Reviewer tier: standard.

### NU2: stages skip on a matching fingerprint
- Acceptance:
  - each Terraform stage renders its tfvars before `init`, computes the fingerprint, and when it matches a stored
    one under 24 hours old, skips as "unchanged" with no `init` and no `plan`, reading its outputs from the cache;
  - the fingerprint and outputs are written only after a clean apply or an empty plan, never on a plan-only run,
    an apply refused or stopped, or a run that deferred a change, and in an agent session only under the
    managed gate;
  - no stored fingerprint plans as today;
  - the installation root obeys the constraint above.
- Files: `internal/cli/init_stages.go`, `internal/cli/init.go`, `internal/cli/update_fingerprint_test.go` (new).
- Interfaces: consumes NU1 (`FingerprintStore`, `ComputeFingerprint`).
- Tests: `TestSecondRunSkipsEveryRoot`, `TestSkippedRootServesCachedOutputs`, `TestStaleFingerprintPlans`,
  `TestPlanOnlyWritesNoFingerprint`, `TestDeferredChangeWritesNoFingerprint`, `TestAgentSessionWritesNoFingerprint`,
  `TestInstallationRootPlannedOnce`, `TestInstallationRootReplanNamesInput`, `TestNoFingerprintPlansAsBefore`,
  `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestSecondRunSkipsEveryRoot|TestSkippedRootServesCachedOutputs|TestStaleFingerprintPlans|TestPlanOnlyWritesNoFingerprint|TestDeferredChangeWritesNoFingerprint|TestAgentSessionWritesNoFingerprint|TestInstallationRootPlannedOnce|TestInstallationRootReplanNamesInput|TestNoFingerprintPlansAsBefore|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestSecondRunSkipsEveryRoot` counts plan calls on the fake Terraform and finds them.
- Depends on: NU1 (the store).
- Commit: `update-overhaul NU2: a root whose inputs did not change is not planned (D3464, D3477)`
- Reviewer tier: standard.

### NU3: a repeat update touches nothing
- Acceptance: two updates in a row against the fakes: the second makes no plan, no apply, no mutating Cloud Run
  admin call (reads are allowed) and no bucket or RTDB write other than its own update lease.
- Files: `internal/cli/update_noop_e2e_test.go` (new).
- Tests: `TestUpdateTwiceSecondTouchesNothing`.
- Command: `go test ./internal/cli/ -run TestUpdateTwiceSecondTouchesNothing -count=1`
- Red step: the test fails while any step of the second run writes.
- Depends on: NU2 (the skip), NU5 (the admin list stops writing). Both behaviour.
- Commit: `update-overhaul NU3: a repeat update touches nothing (D3464)`
- Reviewer tier: standard.

### NU4: the credentials service's shared table stops following one machine
- Acceptance: the shared-job table `infra.RefreshCredentialsServiceJobAccounts` renders is unioned with the
  rows already deployed, as the job and review tables are, and sorted, so a machine whose config lists fewer
  repositories never removes one; a list it cannot read keeps the deployed block whole; a repository leaves the
  table only through the command that removes it from the project; an installation from the release before
  converges with at most one service revision.
- Files: `internal/infra/tfvars.go`, `internal/infra/credentials_tables_test.go` (new),
  `internal/cli/init_stages.go` (the call site).
- Tests: `TestSharedTableUnionsDeployedRows`, `TestUnreadListKeepsDeployedBlock`, `TestCredentialsTablesSorted`.
- Command: `go test ./internal/infra/ ./internal/cli/ -run 'TestSharedTableUnionsDeployedRows|TestUnreadListKeepsDeployedBlock|TestCredentialsTablesSorted' -count=1`
- Red step: `TestSharedTableUnionsDeployedRows` finds a row dropped when this machine's config omits it.
- Depends on: UP3 (one file: `init_stages.go`). **Waits outside this plan:** Check 960 showing that the
  service's shared table is what changes on a repeat run (U1). If it shows another input, this task is
  rewritten before launch. The 2026-12-08 reading showed the service did not redeploy on a repeat run (see U1), so this task stays held until a second machine shows the shared-table churn, or the owner rules it out.
- Commit: `update-overhaul NU4: the credentials service's shared table only grows between machines (D3472)`
- Reviewer tier: opus (the credentials service).

### NU5: the tail steps write only what changed
- Acceptance: on a repeat run, every tail step of `initEngine.outcome` writes nothing: `writeAdminList` reads
  the object and writes only when the bytes differ (a failed read writes, as today), and any other tail step
  the red test catches writing does the same; if those steps take the task past five files, it splits into
  NU5 for the admin list and a second task for the rest. `reconcileRepoJobs` is out of scope: it already moves
  only jobs that differ, and its file is PU1's.
- Files: `internal/cli/update.go`, `internal/cli/update_adminlist_test.go`, `internal/cli/update_tail_noop_test.go`
  (new), and the file of any other tail step the red test catches.
- Tests: `TestAdminListUnchangedNotWritten`, `TestAdminListChangedWritten`, `TestAdminListReadFailureWrites`,
  `TestRepeatTailStepsWriteNothing`.
- Command: `go test ./internal/cli/ -run 'TestAdminList|TestRepeatTailStepsWriteNothing' -count=1`
- Red step: `TestRepeatTailStepsWriteNothing` counts writes on a second run.
- Depends on: none.
- Commit: `update-overhaul NU5: the tail steps write only what changed (D3464)`
- Reviewer tier: standard.

### NU6: an unchanged step looks unchanged
- Acceptance: `loop.endStep` draws `changed`, `done` with no changes, and `skipped (unchanged)` three ways; the
  tail steps of `initEngine.outcome` print step lines; the closing line counts changed and unchanged steps.
- Files: `internal/initflow/loop.go`, `internal/initflow/loop_test.go`, `internal/report/style.go`,
  `internal/cli/init_stages.go`.
- Tests: `TestUnchangedHasItsOwnMark`, `TestTailStepsPrintLines`, `TestSummaryCountsUnchanged`,
  `TestMessagesAreLaconic`.
- Command: `go test ./internal/initflow/ ./internal/report/ ./internal/cli/ -run 'TestUnchangedHasItsOwnMark|TestTailStepsPrintLines|TestSummaryCountsUnchanged|TestMessagesAreLaconic' -count=1`
- Red step: `TestUnchangedHasItsOwnMark` finds one tick for both.
- Depends on: NU2 (one file: `init_stages.go`).
- Commit: `update-overhaul NU6: the screen says which steps changed nothing (D3474)`
- Reviewer tier: standard.

### UP1a: locks per root, and a lock that waits
- Acceptance: `infra.LockRoots(ctx, getenv, project, roots, holder)` locks the named roots' workdirs in sorted
  order and, when another process holds one, waits, calling back once a minute for a liveness line, until it is
  free, the context ends, or 30 minutes pass, when it refuses in one line naming the holder's pid; two roots lock
  apart; the new code also takes the old project-wide lock file in shared mode, so a binary a release behind is
  still fenced; `PrepareWorkdir` for one root never deletes another's files.
- Files: `internal/infra/workdirlock.go`, `internal/infra/workdirlock_flock.go`,
  `internal/infra/workdirlock_windows.go`, `internal/infra/workdir.go`, `internal/infra/workdirlock_test.go`.
- Tests: `TestTwoRootsLockApart`, `TestHeldRootWaits`, `TestWaitCappedNamesHolder`, `TestLocksTakenSorted`,
  `TestOldBinaryStillFenced`, `TestPrepareWorkdirTouchesOnlyItsRoot`.
- Command: `go test ./internal/infra/ -run 'TestTwoRootsLockApart|TestHeldRootWaits|TestWaitCappedNamesHolder|TestLocksTakenSorted|TestOldBinaryStillFenced|TestPrepareWorkdirTouchesOnlyItsRoot' -count=1`
- Red step: `TestTwoRootsLockApart` is refused by the project-wide lock.
- Depends on: none.
- Commit: `update-overhaul UP1a: Terraform roots lock apart, and a held lock is waited on (D3465)`
- Reviewer tier: standard.

### UP1b: a second update waits, on any machine, instead of refusing
- Acceptance:
  - `update` takes, at the door and nowhere else, its roots' locks (UP1a) and a project-wide update lease:
    `fugaro/leases/update` in the state bucket, created with `ifGenerationMatch=0`, renewed every minute, and
    expired five minutes after its last renewal, whatever it says;
  - a held lease or lock is waited on with "still waiting for another update" lines (D3436), capped at 30
    minutes, then refused in one line naming the holder's host and pid;
  - the lease is renewed by a metadata patch with `ifGenerationMatch` set to the holder's own generation, and
    released the same way; in an agent session it is taken only under the managed gate, like the run's other
    cloud writes;
  - a holder checks its generation before each stage and before each fingerprint write; when the lease is lost
    (a failed renewal, a 412, a sleep past expiry), it finishes the Terraform command in hand, starts nothing
    new, writes no fingerprint, and ends in one line naming the new holder;
  - a waiter declares the lease expired only after it has seen the generation unchanged for five minutes on its
    own monotonic clock, never by comparing timestamps, so clock skew cannot take a live lease;
  - while `update` holds the lease, Terraform's state-lock timeout is 15 minutes, with a liveness line while
    Terraform waits; every other command keeps 60 seconds;
  - every other caller of `LockWorkdirs` keeps its refusal;
  - a second update that waited finds nothing to do.
- Files: `internal/infra/updatelease.go` (new), `internal/cli/init.go`, `internal/infra/tf/tf.go`,
  `internal/infra/tf/tf_test.go`, `internal/cli/update_lock_test.go`.
- Tests: `TestSecondUpdateWaitsThenSkips`, `TestOtherMachineWaitsOnLease`, `TestLeaseExpiresWithoutRenewal`,
  `TestLostLeaseStopsAtStageBoundary`, `TestSkewedClockKeepsLiveLease`, `TestWaitCappedRefuses`,
  `TestOtherCommandsStillRefuse`, `TestStateLockTimeoutOnlyUnderLease`, and NU3's
  `TestUpdateTwiceSecondTouchesNothing`.
- Command: `go test ./internal/cli/ ./internal/infra/ ./internal/infra/tf/ -run 'TestSecondUpdateWaitsThenSkips|TestOtherMachineWaitsOnLease|TestLeaseExpiresWithoutRenewal|TestLostLeaseStopsAtStageBoundary|TestSkewedClockKeepsLiveLease|TestWaitCappedRefuses|TestOtherCommandsStillRefuse|TestStateLockTimeoutOnlyUnderLease|TestUpdateTwiceSecondTouchesNothing' -count=1`
- Red step: `TestSecondUpdateWaitsThenSkips` is refused.
- Depends on: UP1a (the lock), NU2 (one file: `init.go`; and the skip the waiter relies on).
- Commit: `update-overhaul UP1b: a second update waits, then finds nothing to do (D3465, D3478)`
- Reviewer tier: standard.

### UP2: one build per catalog entry, across machines
- Acceptance:
  - before submitting a build, `update` creates `fugaro/leases/catalog/<entry>` in the state bucket, where no job,
    build or catalog-check account can write, with `ifGenerationMatch=0`;
  - the lease holds the build's ID; it lasts until the holder's record moves, the build ends in a failed state,
    or the build timeout passes as seen by the waiter's own monotonic clock from when it first read that
    generation; it is never released when `update` exits with the build still running;
  - an expired lease is taken over with `ifGenerationMatch` set to the generation read, and released with the
    holder's own generation, so a taken-over lease is never deleted;
  - a held lease on an ordinary entry skips the build with one line; on an entry `update` must wait for (an
    epoch or floor rebuild), it waits with liveness lines for the holder's record to move, and takes the lease
    over and builds when the holder's build failed or the lease expired;
  - in an agent session, a lease is taken only under the managed gate.
- Files: `internal/imagecheck/lease.go` (new), `internal/imagecheck/lease_test.go` (new),
  `internal/cli/init_images_catalog.go`, `internal/cli/update_catalog_lease_test.go` (new).
- Tests: `TestTwoUpdatersBuildOnce`, `TestExpiryFromCreation`, `TestTakeoverByGeneration`,
  `TestReleaseKeepsATakenLease`, `TestEagerEntryWaitsOnHolder`, `TestFailedHolderBuildTakenOver`.
- Command: `go test ./internal/imagecheck/ ./internal/cli/ -run 'TestTwoUpdatersBuildOnce|TestExpiryFromCreation|TestTakeoverByGeneration|TestReleaseKeepsATakenLease|TestEagerEntryWaitsOnHolder|TestFailedHolderBuildTakenOver' -count=1`
- Red step: `TestTwoUpdatersBuildOnce` counts two submissions.
- Depends on: VI6 (one file: `init_images_catalog.go`).
- Commit: `update-overhaul UP2: no catalog entry is built twice at once (D3465)`
- Reviewer tier: standard.

### UP3: stages run as a graph, with progress per step
- Acceptance: a stage declares the stages it needs; the loop runs every ready stage at once, each Terraform
  stage under the root lock the door already holds (no stage takes a lock); the images stage submits its builds before the installation root plans when that root's fingerprint matches (its outputs come from the cache), and after it otherwise; a
  step's line prints when it ends; a TTY shows the running steps with elapsed time; `--json` and `--events`
  keep one result per stage; stages that need each other keep their order.
- Deferred (UP3b): the loop's concurrency is real and pinned by `internal/initflow/graph_test.go`, but the
  CLI's only applying door (`Options.SharedState`, `init_stages.go`) still settles a wave one stage at a time,
  because `initEngine` is one machine's state — its clients, workdir, run and run's own options — and is not
  re-entrant, so two stages of it in the cloud at once would fight over it. `fugaro update` therefore gets the
  graph's canonical order and its step-per-stage account today, and its stages become concurrent when the
  engine is a value per stage rather than one per run. The images edge is honoured under the serial loop by
  `sortWave`, which runs the waiving stage first — so the builds still precede the root's plan — and no other
  acceptance clause depends on the concurrency.
- Files: `internal/initflow/stage.go`, `internal/initflow/loop.go`, `internal/initflow/graph_test.go` (new),
  `internal/cli/init_stages.go`, `internal/cli/update_parallel_test.go` (new).
- Tests: `TestIndependentStagesOverlap`, `TestNeededStageWaits`, `TestImagesSubmitFirst`,
  `TestLinesPrintOnEnd`, `TestUpdateLeavesARunInFlightRunning`, `TestSharedStateRunsOneStageAtATime`,
  `TestSharedStateKeepsTheCanonicalOrderPastAStop`.
- Command: `go test -race ./internal/initflow/ ./internal/cli/ -run 'TestIndependentStagesOverlap|TestNeededStageWaits|TestImagesSubmitFirst|TestLinesPrintOnEnd|TestUpdateLeavesARunInFlightRunning|TestSharedStateRunsOneStageAtATime|TestSharedStateKeepsTheCanonicalOrderPastAStop' -count=1`
- Red step: `TestIndependentStagesOverlap` finds the fake stages ran one after another.
- Depends on: NU6 (two files: `loop.go`, `init_stages.go`); UP1b (behaviour: roots must lock apart before
  they run at once).
- Commit: `update-overhaul UP3: independent update steps run at once (D3475)`
- Reviewer tier: standard.

### VI1: no catalog trigger fires on a version
- Acceptance:
  - `gcp.TemplateSalt` no longer hashes the release, and its value carries a `v2:` prefix;
  - a catalog record whose salt has no prefix (the release before's) matches only when it equals the old salt
    recomputed from the current template and the record's own release (read from `BaseRef`), so a release
    alone fires nothing and a template change still does;
  - `CatalogInputs` gains the base epoch, and `DecideCatalog` fires on an epoch change, never on a new base
    release or digest of the same epoch.
- Files: `internal/backend/gcp/build.go`, `internal/imagecheck/check.go`, `internal/cli/image_check_catalog.go`,
  `internal/imagecheck/version_only_test.go` (new).
- Tests: `TestVersionOnlyFiresNoTrigger`, `TestCatalogVersionOnlyNotStale`, `TestEpochStillFires`,
  `TestOldSaltRecordFiresNothing`.
- Command: `go test ./internal/imagecheck/ ./internal/backend/gcp/ ./internal/cli/ -run 'TestVersionOnlyFiresNoTrigger|TestCatalogVersionOnlyNotStale|TestEpochStillFires|TestOldSaltRecordFiresNothing' -count=1`
- Red step: `TestCatalogVersionOnlyNotStale` sees the salt fire.
- Depends on: none here. **Waits outside this plan:** ground-rules VS4 (one file: `image_check_catalog.go`) and
  VS3b (which removes `catalogBaseStale`'s release rule from `update`).
- Commit: `update-overhaul VI1: a Fugaro release fires no catalog rebuild (D3468)`
- Reviewer tier: standard.

### VI3: the inputs hash as a label
- Acceptance: a catalog build labels its image `dev.fugaro.inputs=<hash>`, where the hash is sha256 over the
  record's `DefinitionSHA256`, `ContextSHA256` and `Epoch`; the label is added in `CatalogBuildRequest`, not in
  `images/derived/cloudbuild.yaml`, so the template salt and the epoch do not move and nothing rebuilds for it;
  the record still decides (D3469).
- Files: `internal/backend/gcp/catalog.go`, `internal/backend/gcp/catalog_label_test.go` (new).
- Tests: `TestCatalogLabelsInputs`, `TestLabelLeavesSaltAlone`.
- Command: `go test ./internal/backend/gcp/ -run 'TestCatalogLabelsInputs|TestLabelLeavesSaltAlone' -count=1`
- Red step: the rendered build has no such label.
- Depends on: none.
- Commit: `update-overhaul VI3: each catalog image carries its inputs hash (D3469)`
- Reviewer tier: standard.

### VI4a: the Claude Code upgrader
- Acceptance: the release's Claude Code version and sha256 per arch are Go constants, and a test fails when they
  differ from `images/base/Dockerfile`; the upgrader fetches that build from the URL the base image uses, a
  constant no task field or environment value can change, checks
  the sha256, caps the size, installs into a fresh read-only directory, never downgrades, and fails in one line
  naming the version; the epoch test ignores the `CLAUDE_CODE_` lines.
- Files: `internal/selfupgrade/claude.go` (new), `internal/selfupgrade/claudepins.go` (new),
  `internal/selfupgrade/claude_test.go` (new), `internal/imagecheck/epoch_test.go`.
- Tests: `TestClaudePinsMatchBase`, `TestClaudeUpgradeChecksSHA256`, `TestClaudeNeverDowngrades`,
  `TestClaudeInstallReadOnly`, `TestClaudeFailureOneLine`, `TestBaseEpochTracksBaseImage`.
- Command: `go test ./internal/selfupgrade/ ./internal/imagecheck/ -run 'TestClaude|TestBaseEpochTracksBaseImage' -count=1`
- Red step: `TestClaudePinsMatchBase` finds no constants.
- Depends on: none.
- Commit: `update-overhaul VI4a: the runner can fetch its release's Claude Code (D3466)`
- Reviewer tier: opus (code fetched and run inside the job).

### VI4b: a run upgrades Claude Code before it runs
- Acceptance: after the `fugaro` upgrade, `exec` checks `claude --version` and, when it is older than the pin,
  calls VI4a and puts the directory first on the agent's `PATH`; `selfupgrade.Check` covers that directory and
  its one file as it covers `fugaro`'s, before each later stage (`internal/runner/runner.go`); a failed fetch
  ends the run in one line naming the version, as a failed `fugaro` upgrade does (D3443); a local
  `--task-file` run never upgrades.
- Files: `internal/cli/exec.go`, `internal/selfupgrade/selfupgrade.go`, `internal/runner/runner.go`,
  `internal/cli/exec_claude_test.go` (new).
- Tests: `TestExecUpgradesClaude`, `TestClaudeDirTampered`, `TestLocalExecKeepsClaude`.
- Command: `go test ./internal/cli/ ./internal/selfupgrade/ ./internal/runner/ -run 'TestExecUpgradesClaude|TestClaudeDirTampered|TestLocalExecKeepsClaude' -count=1`
- Red step: `TestExecUpgradesClaude` finds the image's `claude` on the `PATH`.
- Depends on: VI4a (the upgrader).
- Commit: `update-overhaul VI4b: a run upgrades Claude Code to its release's pin (D3466)`
- Reviewer tier: opus (code fetched and run inside the job).

### VI5: the runner floor
- Acceptance: `selfupgrade.MinRunner` is 0.30.0; the runner's release is read from the record's `BaseRef`, as
  `catalogBaseStale` reads it; `update` treats an entry below the floor as an eager rebuild and waits; a launch
  onto such an image is refused in one line naming `fugaro update`, by a check in `createTask`, which every
  launch path calls (`run`, follow-up, review, the orchestrator, troubleshoot); an entry on a base whose release cannot be
  read is neither rebuilt nor refused, and says so in the log.
- Files: `internal/selfupgrade/floor.go` (new), `internal/cli/init_images_catalog.go`, `internal/cli/run.go`,
  `internal/cli/run_image_floor.go` (new), `internal/cli/run_image_floor_test.go` (new).
- Tests: `TestBelowFloorRebuildsEagerly`, `TestLaunchRefusesBelowFloor`, `TestEveryLauncherRefusesBelowFloor`,
  `TestAtFloorLaunches`, `TestUnreadableBaseNotRefused`.
- Command: `go test ./internal/cli/ -run 'TestBelowFloorRebuildsEagerly|TestLaunchRefusesBelowFloor|TestEveryLauncherRefusesBelowFloor|TestAtFloorLaunches|TestUnreadableBaseNotRefused' -count=1`
- Red step: `TestLaunchRefusesBelowFloor` launches.
- Depends on: UP2 (one file: `init_images_catalog.go`).
- Commit: `update-overhaul VI5: no task reaches a runner too old to upgrade (D3467)`
- Reviewer tier: standard.

### VI6: age leaves update's stale set
- Acceptance: `update`'s catalog stale set is the epoch (and the floor, once VI5 lands), never age; an entry
  stale only by age is left to the nightly job, and `update` neither submits nor waits on it (D3468).
  **Amended 2026-12-04:** the set also holds an entry whose base image names an earlier release than the base the
  run would build FROM, so a release reaches a catalog project's pinned entries through `update` and not the
  nightly job alone; a custom base the run never moves is left as it is (`TestCustomBaseIsNotRebuiltByUpdate`).
- Files: `internal/cli/init_images_catalog.go`, `internal/cli/update_catalog_age_test.go` (new).
- Tests: `TestAgeAloneNotBuiltByUpdate`, `TestEpochStillBuiltByUpdate`.
- Command: `go test ./internal/cli/ -run 'TestAgeAloneNotBuiltByUpdate|TestEpochStillBuiltByUpdate' -count=1`
- Red step: `TestAgeAloneNotBuiltByUpdate` counts a submission.
- Depends on: none here. **Waits outside this plan:** ground-rules VS3b (one file: `init_images_catalog.go`).
- Commit: `update-overhaul VI6: update leaves age rebuilds to the nightly job (D3468)`
- Reviewer tier: standard.

### PU1: job moves cover every enrolled repository, through the credentials service
- Acceptance: `reconcileRepoJobs` iterates the enrolled list, not `lc.Repos`, and opens each repository with
  the service mint (`enrolledProvider`), never `OpenProvider`; its existing agent-session guard
  (`agentMarker != "" && !gateUnderway()`) is unchanged; in an agent session under the managed gate, where
  D3352 refuses the mint and `readEnrolledRepos` reads nothing, job moves iterate `lc.Repos` with today's
  provider, so gated job moves do not stop.
- Files: `internal/cli/update_jobimages.go`, `internal/cli/update_jobimages_test.go`.
- Tests: `TestJobMovesCoverEnrolledRepos`, `TestJobMovesReadThroughService`, `TestJobMovesAgentGuardUnchanged`,
  `TestGatedJobMovesStillRun`.
- Command: `go test ./internal/cli/ -run 'TestJobMoves' -count=1`
- Red step: `TestJobMovesCoverEnrolledRepos` misses a repository absent from `lc.Repos`.
- Depends on: none here. **Waits outside this plan:** update-from-anywhere I1 (the enrolled list).
- Commit: `update-overhaul PU1: job moves cover every enrolled repository, through the service (F8, F11)`
- Reviewer tier: opus (credentials).

### PU2: one update for a multi-repository project, end to end
- Acceptance: three enrolled repositories, run from a directory that is not a checkout: one `update` moves
  every repository's jobs, submits each stale catalog entry once and names no `--repo`; a second update
  touches nothing but its own update lease.
- Files: `internal/cli/update_project_e2e_test.go` (new).
- Tests: `TestOneUpdateCoversEveryRepository`.
- Command: `go test ./internal/cli/ -run TestOneUpdateCoversEveryRepository -count=1`
- Red step: the test fails while any repository is left.
- Depends on: NU3, PU1, UP2 (behaviour). **Waits outside this plan:** ground-rules UO2 and VS3b,
  update-from-anywhere I1.
- Commit: `update-overhaul PU2: one update covers the project (D3476)`
- Reviewer tier: standard.

### OR1: the orthogonality rule
- Acceptance: CLAUDE.md's "Things that bite" holds one line: jobs, credentials, models, repositories and images
  stay independent; no credential in a job's name or definition; no infrastructure per secret, user or
  credential; a reviewer flags a change that couples them.
- Files: `CLAUDE.md`.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (a documentation line); the Docs tests must stay green.
- Depends on: none.
- Commit: `update-overhaul OR1: the concepts stay orthogonal (D3473)`
- Reviewer tier: opus (CLAUDE.md).

### DOCU: the update skill, the in-flight design and the release notes
- Acceptance: the `update` skill says a repeat update changes nothing, a second update waits for the first, and
  a version change rebuilds no image; `docs/design/update-in-flight.md` gains rows for the fingerprint skip, the
  wait, the build lease and the parallel stages, each safe with runs in flight; the next release's notes say
  under `### For operators` "Run `fugaro update`", plus one line for any eager rebuild that release makes.
- Files: `plugin/skills/update/SKILL.md`, `docs/design/update-in-flight.md`, `docs/releases/` (the next
  release's notes).
- Tests: the plugin tests and the Docs filter.
- Command: `go test ./plugin/... -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: none; the pinned tests must stay green.
- Depends on: NU3, VI1, VI4b, UP2, UP3, VI5 (behaviour: the text describes shipped behaviour).
- Commit: `update-overhaul DOCU: the skill and the design say what update now skips`
- Reviewer tier: opus (a plugin skill).

## Parallel execution

### Edges

| Task | Needs | Reason |
| --- | --- | --- |
| NU2 | NU1 | kept: the store's interface (see below) |
| NU3 | NU2, NU5 | kept: behaviour: the end-to-end test needs the skip, and the admin list to stop writing |
| NU6 | NU2 | kept: one file: `init_stages.go` |
| UP1b | UP1a | kept: behaviour: the waiting lock |
| UP1b | NU2 | kept: one file: `init.go`; and the skip the waiter relies on |
| UP3 | NU6 | kept: two files: `loop.go`, `init_stages.go` |
| UP3 | UP1b | kept: behaviour: roots run at once only when they lock apart |
| NU4 | UP3 | kept: one file: `init_stages.go` |
| VI4b | VI4a | kept: behaviour: the upgrader |
| UP2 | VI6 | kept: one file: `init_images_catalog.go` |
| VI5 | UP2 | kept: one file: `init_images_catalog.go` |
| PU2 | NU3, PU1, UP2 | kept: behaviour: the end-to-end test proves them together |
| DOCU | NU3, VI1, VI4b, UP2, UP3, VI5 | kept: behaviour: the text describes shipped behaviour |

**Waits outside this plan** (not graph edges; a task is not launched before these land): VI6, VI1 and PU2 on
ground-rules VS3b; VI1 on ground-rules VS4; PU1 and PU2 on update-from-anywhere I1; PU2 on ground-rules UO2;
NU4 on Check 960.

### The dependencies broken and kept

The pass is on (`planning.decoupling: true`, rigor `startup`) and broke no edge.

- **Weighed and kept:** NU2 → NU1. NU2 needs only the store's interface, so a contract could break it, but NU1
  is small: the break would save about one unit of weight on the critical path for two more tasks, and the
  integration task would then sit in front of NU3, UP1b and PU2, which need the real wiring.
- **Weighed and kept:** UP1b → UP1a. A contract for `LockRoot` would be nearly UP1a itself.
- **Kept, by file:** NU6 → NU2, UP1b → NU2, UP3 → NU6, NU4 → UP3, UP2 → VI6, VI5 → UP2. A contract does not remove a shared
  file.
- **Kept, by behaviour:** UP3 → UP1b, VI4b → VI4a, NU3, PU2 and DOCU. Each needs what the other computes or
  writes.

### Levels

| Level | Tasks |
| --- | --- |
| 0 | NU1, NU5, UP1a, VI1, VI3, VI4a, VI6, PU1, OR1 |
| 1 | NU2, UP2, VI4b |
| 2 | NU3, NU6, UP1b, VI5 |
| 3 | UP3, PU2 |
| 4 | NU4, DOCU |

VI1, VI6, PU1, PU2 and NU4 also wait on the outside tasks above. The critical path, as the read reports
it, is NU1 → NU2 → NU6 → UP3 → DOCU: five levels.

### Shared files

| File | Writers (level) |
| --- | --- |
| `internal/cli/init_stages.go` | NU2 (1), NU6 (2), UP3 (3), NU4 (4) |
| `internal/cli/init.go` | NU2 (1), UP1b (2); outside: ground-rules UO2, UO4a |
| `internal/infra/workdirlock.go` | UP1a (0) |
| `internal/initflow/loop.go` | NU6 (2), UP3 (3) |
| `internal/cli/init_images_catalog.go` | VI6 (0), UP2 (1), VI5 (2); outside: ground-rules VS3b first |
| `internal/cli/image_check_catalog.go` | VI1 (0); outside: ground-rules VS4 first |
| `internal/imagecheck/epoch_test.go` | VI4a (0) |
| `internal/infra/tfvars.go` | NU4 (4); outside: ground-rules VS4 |
| `internal/cli/exec.go`, `internal/runner/runner.go` | VI4b (1) |
| `internal/cli/run.go` | VI5 (2) |

No level holds two writers of one file.

### Contract changes anticipated

None: the plan has no contract.

## The estimate

`fugaro plan graph --plan docs/update-overhaul/implementation-plan.md` reads the graph with no refusal: five
levels, critical path NU1 → NU2 → NU6 → UP3 → DOCU, bottleneck NU1. In this agent session the CLI (0.30.3)
writes only its JSON document (D3437), which carries no estimate line; the owner reads the estimate by running the
same command in a terminal. Whatever it prints is informational and reserves no budget.

## Checks

From the block 960–969; 960–962 used, 963–969 reserved.

| Check | What it measures | Who runs it, and when |
| --- | --- | --- |
| 960 | Two `fugaro update` runs in a row on project `fugaro`: the second's duration, and the plan it logs for the installation root (settles U1 and U2) | The owner, once before NU4 and again after NU3 ships |
| 961 | A Fugaro-version-only upgrade: `update` submits no build; a run on an older image logs the `fugaro` and `claude` upgrades and their seconds (settles U3) | The owner, after the release carrying VI1 and VI4b |
| 962 | Two machines run `fugaro update` at once: the second waits on the update lease, then finds nothing to do; no entry is built twice | The owner, after the release carrying UP1b, UP2 and UP3 |

## Open items

- **The repeat plan is still undiagnosed.** A run that changed nothing plans 11 resources on the installation root
  and redeploys the credentials service (U1), and no cause is provable from the tree: the installation module
  carries no `timestamp()`, `random_*`, `uuid()`, `replace_triggered_by` or `terraform_data`, and every list the Go
  side renders into its tfvars is sorted before it is written. Check 960 settles it, and update's plan line now
  names the resources it updates, so the check reads the diff off the log. NU4 is rewritten from that answer; no
  golden plan can show the repeat plan empty before the cause is known.

## After-deploy steps

None beyond "Run `fugaro update`" (DOCU).
