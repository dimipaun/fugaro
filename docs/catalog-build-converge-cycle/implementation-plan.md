# Implementation plan: catalog image build and converge wait on each other

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented. All six tasks approved by the owner on 2026-12-21; none launched.** The fix is in the 0.45.0 gate (the owner held the cut for #6116). Answers that shaped the plan:
- D4700: only the converge side is fixed; a build still needs the repository enrolled (S1).
- D4701 (amended after review, O2 confirmed): a live job (one that is Ready) stays planned whatever its build record says (I1, S1).
- D4702 (amended after review, O3): a failed read plans the jobs as today, with one warning; a disabled Cloud Run API or a missing runs bucket is not a failed read (I1, P1, S1).
- D4703 (amended after review, O1 confirmed): a launch onto a profile job that is not deployed names the build when its image entry is unbuilt: before the launch, on the routed refusal and on the direct path (L1).
- D4704: `project repos add` of the repository an unbuilt entry is built from goes ahead (E1).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `internal/cli` and `internal/infra` new test files fall under existing label-map globs; check `docs/test-labels/map.json` and add `//fugaro:labels` where the package asks.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, a new dependency. **Never:** a `.github/workflows` edit, a live cloud action by an agent, or a confirmation prompt.
- Reuse `unbuiltCatalogEntry` (as P1 leaves it), `infra.ProfileJobs` and `infra.LiveProfileJobs` (as I1 leaves it); write no second probe of a catalog image. The entry a job's image is comes from `Env[infra.ImageNameEnv]` (F4).
- The decoupling pass is on (`planning.decoupling: true`). Three edges are kept; each would need a contract nearly the size of the task it waits on (below).

## Global constraints and review focus

- A converge on a project whose catalog image was never built applies, and plans no job that names it (S1's `TestRefinedJobsSkipsAnUnbuiltEntry`).
- An installation left by the failed 0.43/0.44 converge (a profile-job row in state, no build record) converges with `fugaro update` alone, at the owner's terminal and in a managed agent session (S1's `TestUpdateConvergesAfterTheFailedProfileJobCreate`, `TestRefinedJobsSkipInAnAgentSession`).
- A converge never drops a Ready profile job from its plan (S1's `TestRefinedJobsKeepsALiveJobWithNoRecord`), so runs in flight are untouched (`TestUpdateLeavesARunInFlightRunning`).
- A failed read never blocks a converge, and a disabled Cloud Run API or a missing runs bucket never brings the failure back (S1's `TestRefinedJobsPlansAsTodayWhenTheReadFails`, `TestRefinedJobsRunAPIOffCountsNoLiveJob`, `TestRefinedJobsNoRunsBucketCountsUnbuilt`).
- The jobs arrive with `fugaro update` alone once the image is built: the tfvars change, so the fingerprint does (S1's `TestRefinedJobsPlansTheJobOnceBuilt`).
- Every line on the way names the next command, once (R1, R2, F17).

## Slices and tasks

### Slice R: `reads`

#### P1: the unbuilt read judges prebuilt over the effective catalog
- Acceptance: a new `unbuiltCatalogEntries(ctx, lc, published, entries)` returns every unbuilt entry. `published` is the published node's catalog (`*config.Catalog`); it judges "prebuilt" over `lc.ImageCatalogEffective(published)`, the catalog `ProfileJobs` uses (F7), and an undefined `config.DefaultCatalogEntry` is prebuilt only when that effective catalog does not define it. It returns `errNoRecords` when the config names no runs bucket (R3), so a caller can treat that as unbuilt; a missing bucket already reads as unbuilt. It reads with `blobx.ReadStrict`, so a 403 is an error, not "unbuilt". `unbuiltCatalogEntry`'s signature and its callers' behaviour stay as they are, apart from F7.
- Files: `internal/cli/update_job_model.go`, `internal/cli/update_job_model_unbuilt_test.go` (new).
- Tests (new): `TestUnbuiltEntriesPublishedPrebuiltIsNotRead`, `TestUnbuiltEntriesPublishedDefinesDefault`, `TestUnbuiltEntriesNoRunsBucket`, `TestUnbuiltEntriesForbiddenIsAnError`. Existing: `TestUpdateSwitchesJobs`, `TestUpdateKeepsTheMappingWhateverPieceIsMissing`, `TestUpdateSwitchesAPlainWorkflowOntoThePrebuiltDefault`.
- Command: `go test ./internal/cli/ -run 'TestUnbuiltEntries|TestUpdateSwitches|TestUpdateKeepsTheMapping' -count=1`
- Red step: `TestUnbuiltEntriesPublishedPrebuiltIsNotRead` does not compile today (no such function); then it fails if the published catalog is ignored.
- Depends on: none.
- Commit: `update: the unbuilt-image read uses the published catalog too (#6116)`
- Reviewer tier: standard.

#### I1: the live-jobs read says Ready and says a disabled API
- Acceptance: `LiveProjectJob` gains `Ready bool` (the job's `terminalCondition` is `Ready` with state `CONDITION_SUCCEEDED`). A new `ProfileJobsListing(ctx, c, project, region) (jobs []LiveProjectJob, disabled bool, err error)` returns `disabled` when the listing fails because the Cloud Run API is off (`absent(…, serviceRun, …)`). `LiveProfileJobs` keeps its signature (two `internal/cli` func types hold it) and is built on the new function. Every existing caller keeps its behaviour.
- Files: `internal/infra/retirejobs.go`, `internal/infra/livejobs_ready_test.go` (new).
- Tests (new): `TestLiveProfileJobsReportsReady`, `TestProfileJobsListingRunAPIDisabled`. Existing: `TestLiveProjectJobsReadsTheProjectModulesOwnLabels`.
- Command: `go test ./internal/infra/ -run 'TestLiveProfileJobs|TestProfileJobsListing|TestLiveProjectJobs' -count=1`
- Red step: `TestLiveProfileJobsReportsReady` does not compile today (no `Ready` field).
- Depends on: none.
- Commit: `infra: the live profile jobs say whether they are ready (#6116)`
- Reviewer tier: standard.

### Slice S: `converge-skip`

#### S1: the converge skips the profile jobs of an unbuilt entry
- Acceptance: `refinedJobs` gains a step, beside `historyJob`, that removes from `spec.ProfileJobs` every job whose `Env[infra.ImageNameEnv]` names an entry `unbuiltCatalogEntries` returns (P1, with the effective catalog `ProfileJobs` used) and that `ProfileJobsListing` does not list as Ready (I1, R4). The listing is asked only when some entry is unbuilt. Entry `""` is never read. `errNoRecords` and a disabled API count as unbuilt and as no live job; any other failed read keeps the jobs and prints R3's warning. The reads are done once per run and reused across `refinedJobs`' calls (F15). One run-level set of named entries makes R1's line, `jobModelSwitch`'s and `startJobModelBuilds`' print once per entry, whichever comes first (F17). `leaveProjectJobsInSession` leaves a profile job in an agent session only when S1 dropped it (unbuilt and not live); a Ready job the config dropped is refused as today (F16).
- Files: `internal/cli/init.go`, `internal/cli/init_profile_jobs.go` (new), `internal/cli/init_profile_jobs_test.go` (new), `internal/cli/update_job_model_migrate.go`, `internal/cli/update_retire_jobs.go`. Plus the named-entries set in `jobModelSwitch` (`internal/cli/update_job_model.go`, P1's file, so S1 runs after P1). Six files, over the guideline by one: the dedupe and the axis are each a line or two.
- Interfaces: consumes P1's `unbuiltCatalogEntries`, I1's `Ready` and `disabled`, `infra.ImageNameEnv`; produces the refined `spec.ProfileJobs`.
- Tests (new): `TestRefinedJobsSkipsAnUnbuiltEntry`, `TestRefinedJobsKeepsALiveJobWithNoRecord`, `TestRefinedJobsDoesNotKeepAJobThatIsNotReady`, `TestRefinedJobsPlansAsTodayWhenTheReadFails`, `TestRefinedJobsRunAPIOffCountsNoLiveJob`, `TestRefinedJobsNoRunsBucketCountsUnbuilt`, `TestRefinedJobsPlansTheJobOnceBuilt`, `TestRefinedJobsReadsOncePerRun`, `TestUnbuiltEntryNamedOnce`, `TestRefinedJobsSkipInAnAgentSession`, `TestAgentSessionStillRefusesAReadyProfileJobTheConfigDropped`, `TestUpdateConvergesAfterTheFailedProfileJobCreate` (state holds the row, no record, owner terminal), `TestAccountsAddOnAFailedCreateRowNamesUpdate`. Existing: `TestUpdateLeavesARunInFlightRunning`, `TestUpdateSwitchesJobs`, `TestUpdateKeepsTheMappingWhateverPieceIsMissing`.
- Command: `go test ./internal/cli/ -run 'TestRefinedJobs|TestUnbuiltEntryNamedOnce|TestAgentSessionStillRefuses|TestUpdateConvergesAfterTheFailedProfileJobCreate|TestAccountsAddOnAFailedCreateRow|TestUpdateLeavesARunInFlightRunning|TestUpdateSwitches|TestUpdateKeepsTheMapping|Docs' -count=1`, then once, because the tfvars of many update and init tests may move (golden files included): `go test ./internal/cli/ -run 'TestUpdate|TestInit|TestSetup|TestReposAdd|TestAccounts|TestSecrets' -count=1`
- Red step: `TestRefinedJobsSkipsAnUnbuiltEntry` fails today: the job naming `catalog-<entry>:latest` is in the tfvars.
- Depends on: P1 (one file, `update_job_model.go`, and the read it calls); I1 (the `Ready` and `disabled` results).
- Commit: `update: the converge skips profile jobs whose image is not built (#6116)`
- Reviewer tier: opus with an independent review (the installation root's job set, and retirement reads it).

### Slice L: `launch-line`

#### L1: a launch refused for an undeployed job names the build
- Acceptance: when a launch onto a profile job meets a job that does not exist (`projectJobMissingRefusal` before the launch, keyed today on the job's own entry; the routed refusal `identitywire.LaunchNotDeployed`, handled in `run.go` before the `ErrRejected` branch; or the direct path's `backend.ErrNotFound`), and the entry that job's image is (`Env[infra.ImageNameEnv]` of the job in `infra.ProfileJobs`) is one `unbuiltCatalogEntries` returns (P1), the error is one line of its own, `catalog entry <e> has no image yet: run fugaro image build <e>, then fugaro update; nothing started` (under 140 characters for a 20-character entry), not passed through `LaunchRefusalMessage`, whose fixed reasons `TestLaunchRefusalReasonsAreFixed` pins. On the direct path the `fugaro run --retry` wrapper stays. Any other refusal, and a not-deployed refusal of a built or prebuilt entry, keep their line. A launch that succeeds does no extra read.
- Files: `internal/cli/launch_route.go`, `internal/cli/run.go`, `internal/cli/launch_unbuilt_test.go` (new).
- Interfaces: consumes P1's `unbuiltCatalogEntries`, `infra.ProfileJobs`, `infra.ImageNameEnv`.
- Tests (new): `TestLaunchMissingJobOnAnUnbuiltEntryNamesTheBuild` (before the launch), `TestLaunchNotDeployedOnAnUnbuiltEntryNamesTheBuild` (routed), `TestLaunchNotFoundOnAnUnbuiltEntryNamesTheBuild` (direct), `TestLaunchNotDeployedOnABuiltEntryKeepsItsLine`, `TestLaunchNamesTheImageEntryNotTheJobEntry`. Existing: `TestLaunchRefusal*` (including `TestLaunchRefusalReasonsAreFixed`), `TestLaunchThroughTheRoute*`, `TestLaunchEndToEndRefused`.
- Command: `go test ./internal/cli/ -run 'TestLaunchMissingJob|TestLaunchNotDeployed|TestLaunchNotFound|TestLaunchNamesTheImageEntry|TestLaunchRefusal|TestLaunchThroughTheRoute|TestLaunchEndToEndRefused' -count=1`
- Red step: `TestLaunchNotDeployedOnAnUnbuiltEntryNamesTheBuild` fails today: the line says `run fugaro update` alone.
- Depends on: P1 (the read it calls).
- Commit: `run: a launch refused for an unbuilt image names the build (#6116)`
- Reviewer tier: standard.

### Slice E: `enrol`

#### E1: `repos add` enrols the repository an unbuilt entry is built from
- Acceptance: the unbuilt-image check of `fugaro project repos add` (single and bulk) leaves out every entry whose Dockerfile source is the repository being enrolled (`task.CanonicalRepo` on both sides). Such an enrolment goes ahead and prints no line of its own; its converge's S1 line names the build (F17). An unbuilt entry built from another repository is refused (single) or skipped (bulk) as today.
- Files: `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_bulk.go`, `internal/cli/project_enroll_unbuilt_test.go` (new).
- Tests (new): `TestReposAddEnrolsTheSourceOfAnUnbuiltEntry`, `TestReposAddBulkEnrolsTheSourceOfAnUnbuiltEntry`, `TestReposAddStillRefusesAnotherRepositorysUnbuiltEntry`. Existing: `TestReposAddWithoutCheckoutSaysTheAdmissionStaysOnAnUnbuiltImage`, `TestReposAddRefusesAnImageNoBuildHasProduced`, and the bulk table test that checks `bulkUnbuiltDetail`.
- Command: `go test ./internal/cli/ -run 'TestReposAddEnrols|TestReposAddBulk|TestReposAddStillRefuses|TestReposAddWithoutCheckout|TestReposAddRefusesAnImage' -count=1`
- Red step: `TestReposAddEnrolsTheSourceOfAnUnbuiltEntry` fails today with `is not built yet … nothing was enrolled`.
- Depends on: none in code. Check 1490 needs S1 and E1 together: without S1, E1's own converge hits the original failure.
- Commit: `project: repos add enrols the repository an unbuilt entry is built from (#6116)`
- Reviewer tier: standard.

### Slice D: `docs`

#### D1: the release note and Check 1490
- Acceptance: `docs/releases/v0.45.0.md` gains one highlight line: a new project whose catalog image is built from one of its own repositories comes up with `fugaro image build` and `fugaro update`. `docs/gcp-live-checklist.md` gains Check 1490 (below), NOT RUN.
- Files: `docs/releases/v0.45.0.md`, `docs/gcp-live-checklist.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents).
- Depends on: none.
- Commit: `docs(release): 0.45.0 notes the bring-up of a catalog image; Check 1490 (#6116)`
- Reviewer tier: standard.

## Parallel execution

- Level 0: P1, I1, E1, D1.
- Level 1: S1, L1.
- Critical path: two tasks, I1 → S1 (P1 → S1 ties it), as `fugaro plan graph` reads it.

Edges broken: none. Edges kept:
- S1 → P1: one file (`update_job_model.go`), and S1 needs P1's behaviour on the published catalog.
- S1 → I1: a contract would be the `Ready` field and the `disabled` result, which is I1 itself.
- L1 → P1: L1 calls P1's read, and a stub of it would be most of P1.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/update_job_model.go` | P1 (level 0), then S1 (level 1, one line) |
| `internal/cli/update_job_model_unbuilt_test.go` | P1 |
| `internal/infra/retirejobs.go`, `internal/infra/livejobs_ready_test.go` | I1 |
| `internal/cli/init.go`, `internal/cli/init_profile_jobs*.go`, `internal/cli/update_job_model_migrate.go`, `internal/cli/update_retire_jobs.go` | S1 |
| `internal/cli/launch_route.go`, `internal/cli/run.go`, `internal/cli/launch_unbuilt_test.go` | L1 |
| `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_bulk.go`, `internal/cli/project_enroll_unbuilt_test.go` | E1 |
| `docs/releases/v0.45.0.md`, `docs/gcp-live-checklist.md` | D1 |

## Checks

- **Check 1490** (owner-run, on the real 0.45.0, never `belong`). Two parts.
  - **(a) Fresh project.** A sandbox project with the issue's local config: `profiles`, and a default entry built from `<ws>/<tools-repo>`.
    1. `fugaro update` applies and prints R1's line.
    2. `fugaro project repos add bitbucket/<ws>/<tools-repo>`, run outside a checkout, enrols it (D4704).
    3. `fugaro image build <entry>` builds (U2).
    4. `fugaro update` deploys the profile jobs; `gcloud run jobs list` shows them.
  - **(b) Upgrade.** On a project where 0.44.x failed with `Image … not found`, `brew upgrade` and `fugaro update` apply and print R1's line, then steps (a) 2–4 follow. (`accounts add` there before the update refuses with `run fugaro update`, as expected.)
  - It fails if any step errors with `Image … not found`, if a step is refused, or if the jobs need a command beyond these.

## Owner-run

Check 1490, after the release. No agent runs any step of it.

## After deploy

None: `fugaro update` is the whole step, and it asks nothing new.

## Considered and declined

- The spec's second option, a build that needs only `allow_repos` (F10, D4700).
- A new Artifact Registry tag probe: the build record is the read J4, enrolment and doctor already trust, and D4701's live-job rule covers a pruned record.
- Building a never-built entry inside `update`, or a converge after `image build` (F11): each is a new behaviour beyond the issue's ask; the lines name the next command instead.
- A build record over a pruned or deleted tag, with no live job: the job is planned and fails as today. The owner's D4701 case (the job still exists) is covered; an Artifact Registry probe for this rarer one is not added.
- A doctor row for skipped jobs: the update line and L1's launch line both name the fix.
