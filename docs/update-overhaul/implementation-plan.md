# Update overhaul: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no
task is approved: each needs the owner's explicit go.** Decisions D3460–D3476 were all answered on 2026-11-28.

This plan builds on two others and does not repeat them:
- ground-rules **UO2** (every repository on shared jobs), **UO4a** (now hides `--repo`, D3461), **VS3b**
  (#4264, background builds, four at a time) and **VS4** (#4263, the nightly rebuild);
- update-from-anywhere **I1** (every enrolled repository read through the forge) and **U12** (deletes
  `--repo` two releases after UO4a ships, D3461).

A task that waits on one of them says so under "Waits outside this plan" and is not launched before it merges.

## Conventions

- `CLAUDE.md`, and `.claude/rules/terraform.md` for `internal/infra/**`, `.claude/rules/credentials-service.md`
  for PU1 and NU4.
- **The update HARD RULE.** Every task that changes `update` keeps it safe with runs in flight
  (`TestUpdateLeavesARunInFlightRunning` stays green) and converges an installation the release before left:
  no fingerprint yet means plan as today; a record written with the old salt or key does not fire a rebuild;
  the old lock file is ignored, never required.
- **Fugaro asks for nothing.** No task adds a prompt. A refusal (VI5) is one line with its fix.
- **Laconic output.** Every new line on screen is under 140 characters (`go test ./internal/cli/ -run Census`).
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, a fake Terraform; no secret-shaped literal.
- Targeted tests, never a whole package: each task's command below.
- Boundaries. **Always**: the red test first; the decision numbers in the commit. **Ask first**: a new
  dependency, a schema change, a Terraform variable. **Never**: a live cloud action by an agent; an edit under
  `.github/workflows/`; a deletion of a failing test.
- Rigor is `startup` for this repository, and the decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A repeat update plans no root, applies nothing, calls no Cloud Run admin method and writes no bucket or RTDB object | NU3 |
| A fingerprint older than 24 hours plans anyway (drift) | NU2 |
| The installation root is planned at most once per run; where a stage between two of its stages moves an input (the base image, the service image), the later stage plans once more and its log line names that input | NU2 |
| Two machines never build one catalog entry twice | UP2 |
| Two Terraform roots lock apart; one root's workdir preparation never touches another's | UP1 |
| A Fugaro-version-only or Claude-Code-only change fires no rebuild trigger anywhere: update, the nightly job, `image check` | VI1, VI2, VI4 |
| An upgraded `claude` binary is checked by sha256 and lands in a read-only directory, as VS5 does for `fugaro` | VI4 |
| A runner below the floor never receives a task | VI5 |
| No job move reads a repository with the environment's credential | PU1 |

## Slices

1. **A repeat update is a no-op** (`noop-update`): NU1, NU2, NU3, NU4, NU5, NU6.
2. **A version change rebuilds nothing** (`version-only-images`): VI1, VI2, VI3, VI4, VI5.
3. **Parallel update** (`update-parallel`): UP1, UP2, UP3.
4. **One update for the project** (`project-update`): PU1, PU2.
5. **Rules and docs** (`secrets-audit`, all): OR1, DOCU.

The secrets audit itself is [secrets-audit.md](secrets-audit.md), in this pull request (D3463); its migration
waits on the owner's review and has no task here.

## Tasks

### NU1: fingerprints are computed and stored
- Acceptance: `internal/infra/fingerprint.go` defines `Fingerprint{Root, Hash string; At time.Time}`,
  `FingerprintStore` (`Read(ctx, root) (Fingerprint, bool, error)`, `Write(ctx, Fingerprint) error`) and
  `ComputeFingerprint(tfvars []byte, modules fs.FS, release string) string`; the hash covers the rendered
  tfvars, the embedded module tree of that root and the CLI release; equal inputs give equal hashes on two
  machines; any one input moving changes it; the GCS store reads and writes `fugaro/<root>/fingerprint.json` in
  the state bucket with a generation precondition.
- Files: `internal/infra/fingerprint.go` (new), `internal/infra/fingerprint_store.go` (new),
  `internal/infra/fingerprint_test.go` (new).
- Interfaces: produces the types and the store NU2 calls.
- Tests: `TestFingerprintStable`, `TestFingerprintMovesOnTfvars`, `TestFingerprintMovesOnModules`,
  `TestFingerprintMovesOnRelease`, `TestFingerprintStoreRoundTrip`.
- Command: `go test ./internal/infra/ -run TestFingerprint -count=1`
- Red step: `TestFingerprintMovesOnTfvars` fails with no hash function.
- Depends on: none.
- Commit: `update-overhaul NU1: a fingerprint per Terraform root (D3464)`
- Reviewer tier: standard.

### NU2: stages skip on a matching fingerprint
- Acceptance: `engineStage.Check` reads the root's fingerprint; equal and under 24 hours old, the stage is
  skipped as "unchanged" with no `init` and no `plan`; after a clean plan or apply, `engineStage.Apply`
  writes the fingerprint; no stored fingerprint plans as today; the installation root obeys the constraint
  above.
- Files: `internal/cli/init_stages.go`, `internal/cli/update_fingerprint_test.go` (new).
- Interfaces: consumes NU1 (`FingerprintStore`, `ComputeFingerprint`).
- Tests: `TestSecondRunSkipsEveryRoot`, `TestStaleFingerprintPlans`, `TestInstallationRootPlannedOnce`,
  `TestNoFingerprintPlansAsBefore`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestSecondRunSkipsEveryRoot|TestStaleFingerprintPlans|TestInstallationRootPlannedOnce|TestNoFingerprintPlansAsBefore|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestSecondRunSkipsEveryRoot` counts plan calls on the fake Terraform and finds them.
- Depends on: NU1 (the store).
- Commit: `update-overhaul NU2: a root whose inputs did not change is not planned (D3464)`
- Reviewer tier: standard.

### NU3: a repeat update touches nothing
- Acceptance: two updates in a row against the fakes: the second makes no plan, no apply, no Cloud Run admin
  call and no bucket or RTDB write.
- Files: `internal/cli/update_noop_e2e_test.go` (new).
- Tests: `TestUpdateTwiceSecondTouchesNothing`.
- Command: `go test ./internal/cli/ -run TestUpdateTwiceSecondTouchesNothing -count=1`
- Red step: the test fails while any step of the second run writes.
- Depends on: NU2 (the skip), NU5 (the admin list stops writing) — behaviour.
- Commit: `update-overhaul NU3: a repeat update touches nothing (D3464)`
- Reviewer tier: standard.

### NU4: the credentials service's inputs do not depend on the machine
- Acceptance: the job tables `infra.RefreshCredentialsServiceJobAccounts` renders, and every other list in the
  service's environment, come out byte-identical for the same project data under two different local configs,
  in sorted order; an installation from the release before converges with at most one service revision.
- Files: `internal/infra/tfvars.go`, `internal/infra/credentials_tables_test.go` (new).
- Tests: `TestCredentialsTablesIgnoreLocalConfig`, `TestCredentialsTablesSorted`.
- Command: `go test ./internal/infra/ -run 'TestCredentialsTables' -count=1`
- Red step: `TestCredentialsTablesIgnoreLocalConfig` finds the two renders differ.
- Depends on: none. Shares `internal/infra/tfvars.go` with ground-rules VS4: whichever merges second rebases.
- Commit: `update-overhaul NU4: the credentials service's tables come from project data (D3472)`
- Reviewer tier: opus (the credentials service).

### NU5: the admin list is written only when it changed
- Acceptance: `initEngine.writeAdminList` reads the object and writes only when the bytes differ.
- Files: `internal/cli/update.go`, `internal/cli/update_adminlist_test.go`.
- Tests: `TestAdminListUnchangedNotWritten`, `TestAdminListChangedWritten`.
- Command: `go test ./internal/cli/ -run 'TestAdminList' -count=1`
- Red step: the fake bucket counts a write on a second run.
- Depends on: none.
- Commit: `update-overhaul NU5: the admin list is written only when it changes (D3464)`
- Reviewer tier: standard.

### NU6: an unchanged step looks unchanged
- Acceptance: `loop.endStep` draws `changed`, `done` with no changes, and `skipped (unchanged)` three ways; the
  tail steps of `initEngine.outcome` print step lines; the closing line counts changed and unchanged steps.
- Files: `internal/initflow/loop.go`, `internal/initflow/loop_test.go`, `internal/report/style.go`,
  `internal/cli/init_stages.go`.
- Tests: `TestUnchangedHasItsOwnMark`, `TestTailStepsPrintLines`, `TestSummaryCountsUnchanged`, `Census`.
- Command: `go test ./internal/initflow/ ./internal/report/ ./internal/cli/ -run 'TestUnchangedHasItsOwnMark|TestTailStepsPrintLines|TestSummaryCountsUnchanged|Census' -count=1`
- Red step: `TestUnchangedHasItsOwnMark` finds one tick for both.
- Depends on: NU2 (one file: `init_stages.go`).
- Commit: `update-overhaul NU6: the screen says which steps changed nothing (D3474)`
- Reviewer tier: standard.

### UP1: one lock per Terraform root
- Acceptance: `infra.LockRoot(getenv, project, root, holder)` locks one root's workdir; two roots lock apart and
  one root twice is refused, as today; `PrepareWorkdir` for one root never deletes another's files; `update`
  takes each root's lock when its stage plans; every other caller of `LockWorkdirs` keeps the lock on all roots;
  the old lock file is ignored.
- Files: `internal/infra/workdirlock.go`, `internal/infra/workdir.go`, `internal/infra/workdirlock_test.go`,
  `internal/cli/init.go`, `internal/cli/update_lock_test.go`.
- Tests: `TestTwoRootsLockApart`, `TestSameRootRefused`, `TestPrepareWorkdirTouchesOnlyItsRoot`, the existing
  test in `update_lock_test.go`.
- Command: `go test ./internal/infra/ ./internal/cli/ -run 'TestTwoRootsLockApart|TestSameRootRefused|TestPrepareWorkdirTouchesOnlyItsRoot|TestUpdate.*Lock' -count=1`
- Red step: `TestTwoRootsLockApart` is refused by the project-wide lock.
- Depends on: none. Shares `internal/cli/init.go` with ground-rules UO2 and UO4a: whichever merges second rebases.
- Commit: `update-overhaul UP1: Terraform roots lock apart (D3465)`
- Reviewer tier: standard.

### UP2: one build per catalog entry, across machines
- Acceptance: before submitting a build, `update` takes a lease object per entry with an
  `ifGenerationMatch=0` write and an expiry; a held lease skips the build with one line ("building
  elsewhere"); an expired lease is taken over; the lease is released when the build ends.
- Files: `internal/imagecheck/lease.go` (new), `internal/imagecheck/lease_test.go` (new),
  `internal/cli/init_images_catalog.go`, `internal/cli/update_catalog_lease_test.go` (new).
- Tests: `TestTwoUpdatersBuildOnce`, `TestExpiredLeaseTaken`, `TestLeaseReleasedOnEnd`.
- Command: `go test ./internal/imagecheck/ ./internal/cli/ -run 'Lease|TestTwoUpdatersBuildOnce' -count=1`
- Red step: `TestTwoUpdatersBuildOnce` counts two submissions.
- Depends on: none here. **Waits outside this plan:** ground-rules VS3b (one file: `init_images_catalog.go`).
- Commit: `update-overhaul UP2: no catalog entry is built twice at once (D3465)`
- Reviewer tier: standard.

### UP3: stages run as a graph, with progress per step
- Acceptance: a stage declares the stages it needs; the loop runs every ready stage at once, each Terraform
  stage under its root's lock; the images stage submits its builds before the installation root plans; a
  step's line prints when it ends; a TTY shows the running steps with elapsed time; `--json` and `--events`
  keep their order of results; the canonical order still holds for stages that need each other.
- Files: `internal/initflow/stage.go`, `internal/initflow/loop.go`, `internal/initflow/graph_test.go` (new),
  `internal/cli/init_stages.go`, `internal/cli/update_parallel_test.go` (new).
- Tests: `TestIndependentStagesOverlap`, `TestNeededStageWaits`, `TestImagesSubmitFirst`,
  `TestLinesPrintOnEnd`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/initflow/ ./internal/cli/ -run 'TestIndependentStagesOverlap|TestNeededStageWaits|TestImagesSubmitFirst|TestLinesPrintOnEnd|TestUpdateLeavesARunInFlightRunning' -count=1 -race`
- Red step: `TestIndependentStagesOverlap` finds the fake stages ran one after another.
- Depends on: NU6 (two files: `loop.go`, `init_stages.go`); UP1 (behaviour: roots must lock apart before they
  run at once).
- Commit: `update-overhaul UP3: independent update steps run at once (D3475)`
- Reviewer tier: standard.

### VI1: no trigger fires on a version
- Acceptance: `gcp.TemplateSalt` no longer hashes the release; `triggers`, `DecideCatalog` and
  `refreshVerdict` fire on the epoch, not on a new base release or digest of the same epoch; a record written
  with the release before's salt fires nothing.
- Files: `internal/backend/gcp/build.go`, `internal/imagecheck/triggers.go`, `internal/imagecheck/check.go`,
  `internal/cli/image_refresh_rules.go`, `internal/imagecheck/version_only_test.go` (new).
- Tests: `TestVersionOnlyFiresNoTrigger`, `TestCatalogVersionOnlyNotStale`, `TestRefreshIgnoresRelease`,
  `TestEpochStillFires`, `TestOldSaltRecordFiresNothing`.
- Command: `go test ./internal/imagecheck/ ./internal/backend/gcp/ ./internal/cli/ -run 'TestVersionOnlyFiresNoTrigger|TestCatalogVersionOnlyNotStale|TestRefreshIgnoresRelease|TestEpochStillFires|TestOldSaltRecordFiresNothing' -count=1`
- Red step: `TestVersionOnlyFiresNoTrigger` sees `ReasonImageConfig`.
- Depends on: none.
- Commit: `update-overhaul VI1: a Fugaro release fires no rebuild (D3468)`
- Reviewer tier: standard.

### VI2: the dependency key leaves the base release out
- Acceptance: `imagecheck.Key` hashes the base epoch, not `BaseRef@BaseDigest`; a record carrying the old key
  still matches its entry, so shared images are not rebuilt by the change.
- Files: `internal/imagecheck/key.go`, `internal/imagecheck/key_test.go`.
- Tests: `TestKeyIgnoresBaseRelease`, `TestLegacyKeyStillMatches`.
- Command: `go test ./internal/imagecheck/ -run 'TestKeyIgnoresBaseRelease|TestLegacyKeyStillMatches' -count=1`
- Red step: `TestKeyIgnoresBaseRelease` sees the key move with the base.
- Depends on: none.
- Commit: `update-overhaul VI2: the dependency key is the toolchain's, not the release's (D3468)`
- Reviewer tier: standard.

### VI3: the inputs hash as a label
- Acceptance: each derived and catalog build labels its image `dev.fugaro.inputs=<hash>`, the same hash the
  record holds; the record still decides (D3469).
- Files: `images/derived/cloudbuild.yaml`, `internal/backend/gcp/build.go`, `internal/backend/gcp/catalog.go`,
  `internal/backend/gcp/label_test.go` (new).
- Tests: `TestBuildLabelsInputs`, `TestCatalogLabelsInputs`.
- Command: `go test ./internal/backend/gcp/ -run 'Labels' -count=1`
- Red step: the rendered build has no such label.
- Depends on: VI1 (one file: `build.go`).
- Note: a template change is an image-config change, so this rebuilds each entry once. Ship it in the same
  release as an epoch bump so the rebuild is the one that release already makes.
- Commit: `update-overhaul VI3: each image carries its inputs hash (D3469)`
- Reviewer tier: standard.

### VI4: Claude Code upgrades at job start
- Acceptance: the release's Claude Code version and sha256 per arch are Go constants, and a test fails when they
  differ from `images/base/Dockerfile`; after the `fugaro` upgrade, `exec` checks `claude --version` and, when it
  is older, fetches that build from the URL the base image uses, checks the sha256, installs it read-only and
  puts it first on the agent's `PATH`; the install-directory check of VS5 covers it; the epoch test ignores the
  `CLAUDE_CODE_` lines; a failed fetch ends the run in one line naming the version.
- Files: `internal/selfupgrade/claude.go` (new), `internal/selfupgrade/claude_test.go` (new),
  `internal/selfupgrade/claudepins.go` (new), `internal/imagecheck/epoch_test.go`, `internal/cli/exec.go`.
- Tests: `TestClaudePinsMatchBase`, `TestClaudeUpgradeChecksSHA256`, `TestClaudeNeverDowngrades`,
  `TestClaudeInstallReadOnly`, `TestClaudeFailureOneLine`, `TestBaseEpochTracksBaseImage`.
- Command: `go test ./internal/selfupgrade/ ./internal/imagecheck/ ./internal/cli/ -run 'TestClaude|TestBaseEpochTracksBaseImage|TestExec' -count=1`
- Red step: `TestClaudePinsMatchBase` finds no constants.
- Depends on: none.
- Commit: `update-overhaul VI4: a run upgrades Claude Code to its release's pin (D3466)`
- Reviewer tier: opus (code fetched and run inside the job).

### VI5: the runner floor
- Acceptance: `selfupgrade.MinRunner` is 0.30.0; `update` treats an entry whose record's `FugaroVersion` is below
  it as an eager rebuild and waits; a launch onto such an image is refused in one line naming `fugaro update`.
- Files: `internal/selfupgrade/floor.go` (new), `internal/cli/init_images_catalog.go`, `internal/cli/run.go`,
  `internal/cli/run_image_floor.go` (new), `internal/cli/run_image_floor_test.go` (new).
- Tests: `TestBelowFloorRebuildsEagerly`, `TestLaunchRefusesBelowFloor`, `TestAtFloorLaunches`.
- Command: `go test ./internal/cli/ -run 'Floor' -count=1`
- Red step: `TestLaunchRefusesBelowFloor` launches.
- Depends on: UP2 (one file: `init_images_catalog.go`). **Waits outside this plan:** ground-rules VS3b.
- Commit: `update-overhaul VI5: no task reaches a runner too old to upgrade (D3467)`
- Reviewer tier: standard.

### PU1: job moves read through the credentials service
- Acceptance: `reconcileRepoJobs` opens repositories with the service mint (`enrolledProvider`), never
  `OpenProvider`; in an agent session it is refused as the other key reads are.
- Files: `internal/cli/update_jobimages.go`, `internal/cli/update_jobimages_test.go`.
- Tests: `TestJobMovesReadThroughService`, `TestJobMovesNoEnvCredential`.
- Command: `go test ./internal/cli/ -run 'TestJobMoves' -count=1`
- Red step: `TestJobMovesNoEnvCredential` finds the environment's provider opened.
- Depends on: none.
- Commit: `update-overhaul PU1: job moves read repositories through the credentials service (F11)`
- Reviewer tier: opus (credentials).

### PU2: one update for a multi-repository project, end to end
- Acceptance: three enrolled repositories, run from a directory that is not a checkout: one `update` moves
  every repository's jobs, submits each stale catalog entry once and names no `--repo`; a second update
  touches nothing.
- Files: `internal/cli/update_project_e2e_test.go` (new).
- Tests: `TestOneUpdateCoversEveryRepository`.
- Command: `go test ./internal/cli/ -run TestOneUpdateCoversEveryRepository -count=1`
- Red step: the test fails while any repository is left.
- Depends on: NU3, PU1, UP2 (behaviour). **Waits outside this plan:** ground-rules UO2,
  update-from-anywhere I1, ground-rules VS3b.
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
- Acceptance: the `update` skill says a repeat update changes nothing and a version change rebuilds no image;
  `docs/design/update-in-flight.md` gains rows for the fingerprint skip, the build lease and the parallel stages,
  each safe with runs in flight; the next release's notes say under `### For operators` only "Run `fugaro update`".
- Files: `plugin/skills/update/SKILL.md`, `docs/design/update-in-flight.md`, `docs/releases/` (the next
  release's notes).
- Tests: the plugin tests and the Docs filter.
- Command: `go test ./plugin/... -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: none; the pinned tests must stay green.
- Depends on: NU3, VI1, VI4, UP3 (behaviour: the text describes shipped behaviour).
- Commit: `update-overhaul DOCU: the skill and the design say what update now skips`
- Reviewer tier: opus (a plugin skill).

## Parallel execution

### Edges

| Task | Needs | Reason |
| --- | --- | --- |
| NU2 | NU1 | kept: the store's interface (see below) |
| NU3 | NU2, NU5 | kept: behaviour: the end-to-end test needs the skip, and the admin list to stop writing |
| NU6 | NU2 | kept: one file: `init_stages.go` |
| UP3 | NU6 | kept: two files: `loop.go`, `init_stages.go` |
| UP3 | UP1 | kept: behaviour: roots run at once only when they lock apart |
| VI3 | VI1 | kept: one file: `build.go` |
| VI5 | UP2 | kept: one file: `init_images_catalog.go` |
| PU2 | NU3, PU1, UP2 | kept: behaviour: the end-to-end test proves them together |
| DOCU | NU3, VI1, VI4, UP3 | kept: behaviour: the text describes shipped behaviour |

**Waits outside this plan** (not graph edges; a task is not launched before these merge): UP2, VI5 and PU2 on
ground-rules VS3b; PU2 on ground-rules UO2 and update-from-anywhere I1.

### The dependencies broken and kept

The pass is on (`planning.decoupling: true`, rigor `startup`) and broke no edge.

- **Weighed and kept:** NU2 → NU1. NU2 needs only the store's interface, so a contract could break it, but NU1
  is small: the break would save about one unit of weight on the critical path for two more tasks, and the
  integration task would then sit in front of PU2 and DOCU, which need the real wiring.
- **Kept, by file:** NU6 → NU2, UP3 → NU6, VI3 → VI1, VI5 → UP2. A contract does not remove a shared file.
- **Kept, by behaviour:** UP3 → UP1 (roots run at once only when they lock apart; a `LockRoot` contract would be
  nearly UP1 itself), NU3, PU2 and DOCU. Each needs what the other computes or writes.

### Levels

| Level | Tasks |
| --- | --- |
| 0 | NU1, NU4, NU5, UP1, UP2, VI1, VI2, VI4, PU1, OR1 |
| 1 | NU2, VI3, VI5 |
| 2 | NU3, NU6 |
| 3 | UP3, PU2 |
| 4 | DOCU |

UP2, VI5 and PU2 also wait on the outside tasks above. The critical path, as the read reports it, is NU1 → NU2 → NU6 → UP3 → DOCU: five levels.

### Shared files

| File | Writers (level) |
| --- | --- |
| `internal/cli/init_stages.go` | NU2 (1), NU6 (2), UP3 (3) |
| `internal/initflow/loop.go` | NU6 (2), UP3 (3) |
| `internal/backend/gcp/build.go` | VI1 (0), VI3 (1) |
| `internal/cli/init_images_catalog.go` | UP2 (0), VI5 (1); outside: ground-rules VS3b first |
| `internal/cli/init.go` | UP1 (0); outside: ground-rules UO2, UO4a |
| `internal/infra/tfvars.go` | NU4 (0); outside: ground-rules VS4 |
| `internal/cli/exec.go` | VI4 (0) |
| `internal/cli/run.go` | VI5 (1) |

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
| 961 | A Fugaro-version-only upgrade: `update` submits no build; a run on an older image logs the `fugaro` and `claude` upgrades and their seconds (settles U3) | The owner, after the release carrying VI1, VI2 and VI4 |
| 962 | Two machines run `fugaro update` at once: no entry is built twice, neither fails on a lock | The owner, after the release carrying UP1, UP2 and UP3 |

## After-deploy steps

None beyond "Run `fugaro update`" (DOCU). VI3's one rebuild per entry ships with an epoch bump so that it is the
rebuild the release already makes.
