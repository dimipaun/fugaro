# Implementation plan: catalog image build and converge wait on each other

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. The fix is in the 0.45.0 gate (the owner held the cut for #6116). Answers that shaped the plan:
- D4700: only the converge side is fixed; a build still needs the repository enrolled (S1).
- D4701: a live (Ready) job is kept planned whatever its build record says (S1).
- D4702: a failed read plans the jobs as today, with one warning; a disabled Cloud Run API is not a failed read (S1).
- D4703 (amended after review, O1): a launch refused because the profile job is not deployed names the build when its image entry is unbuilt, on the routed and the direct path (L1).
- D4704: `project repos add` of the repository an unbuilt entry is built from goes ahead (E1).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels`.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, a new dependency. **Never:** a `.github/workflows` edit, a live cloud action by an agent, or a confirmation prompt.
- Reuse `unbuiltCatalogEntry`, `jobModelPrebuiltEntries`, `infra.ProfileJobs` and `infra.LiveProfileJobs`; write no second probe of a catalog image. The entry a job's image is comes from `Env[infra.ImageNameEnv]` (F4).
- The decoupling pass is on (`planning.decoupling: true`). No edge was found to break: the four tasks share no file, and each calls only what `main` already has.

## Global constraints and review focus

- A converge on a project whose catalog image was never built applies, and plans no job that names it (S1's `TestRefinedJobsSkipsAnUnbuiltEntry`).
- A converge never drops a live profile job from its plan (S1's `TestRefinedJobsKeepsALiveJobWithNoRecord`), so retirement never deletes one and runs in flight are untouched (`TestUpdateLeavesARunInFlightRunning`).
- A failed read never blocks a converge, and a disabled Cloud Run API never brings the failure back (S1's `TestRefinedJobsPlansAsTodayWhenTheReadFails`, `TestRefinedJobsRunAPIOffCountsNoLiveJob`).
- The jobs arrive with `fugaro update` alone once the image is built: the tfvars change, so the fingerprint does (S1's `TestRefinedJobsPlansTheJobOnceBuilt`).
- Every line on the way names the next command (R1, R2; S1, L1, E1).

## Slices and tasks

### Slice S: `converge-skip`

#### S1: the converge skips the profile jobs of an unbuilt entry
- Acceptance: `refinedJobs` gains a step, beside `historyJob`, that removes from `spec.ProfileJobs` every job whose `Env[infra.ImageNameEnv]` names a catalog entry with no build record (`unbuiltCatalogEntry`) and no live job of that name. A job is live when `infra.LiveProfileJobs` lists it with a Ready terminal condition (R4); `liveJobs` gains that field if it lacks it (U2). An entry of `""`, or one that is prebuilt in the catalog `ProfileJobs` uses (local, else published: F7), is never read. Each skipped entry prints R1's line once per run, and `jobModelSwitch` prints no second line for it (F5). The reads are done once per run and reused across `refinedJobs`' calls (F15). A failed read keeps the jobs and prints R3's warning; a listing refused because the Cloud Run API is disabled counts as no live job (R3). A test pins F16: in an agent session on a managed project, a dropped profile job that the state holds is not a refusal (and if it is, `leaveProjectJobsInSession` learns `ProfileJobAxis`).
- Files: `internal/cli/init.go`, `internal/cli/init_profile_jobs.go` (new), `internal/cli/init_profile_jobs_test.go` (new), `internal/cli/update_job_model.go`, `internal/infra/retirejobs.go` (only for U2), `internal/cli/update_retire_jobs.go` (only if F16's test fails).
- Interfaces: consumes `unbuiltCatalogEntry`, `jobModelPrebuiltEntries`, `infra.LiveProfileJobs`, `infra.ImageNameEnv`; produces the refined `spec.ProfileJobs`.
- Tests (new): `TestRefinedJobsSkipsAnUnbuiltEntry`, `TestRefinedJobsKeepsALiveJobWithNoRecord`, `TestRefinedJobsDoesNotKeepAJobThatIsNotReady`, `TestRefinedJobsPlansAsTodayWhenTheReadFails`, `TestRefinedJobsRunAPIOffCountsNoLiveJob`, `TestRefinedJobsPlansTheJobOnceBuilt`, `TestRefinedJobsNeverReadsAPrebuiltEntry` (published-only catalog included), `TestRefinedJobsReadsOncePerRun`, `TestUnbuiltEntryNamedOnce`, `TestRefinedJobsSkipInAnAgentSession`. Existing: `TestUpdateLeavesARunInFlightRunning`, `TestUpdateSwitchesJobs`, `TestUpdateKeepsTheMappingWhateverPieceIsMissing`, `TestUpdateSwitchesAPlainWorkflowOntoThePrebuiltDefault`.
- Command: `go test ./internal/cli/ -run 'TestRefinedJobs|TestUnbuiltEntryNamedOnce|TestUpdateLeavesARunInFlightRunning|TestUpdateSwitches|TestUpdateKeepsTheMapping|Docs' -count=1 && go test ./internal/infra/ -run 'TestLive' -count=1`
- Red step: `TestRefinedJobsSkipsAnUnbuiltEntry` fails today: the job naming `catalog-<entry>:latest` is in the tfvars.
- Depends on: none.
- Commit: `update: the converge skips profile jobs whose image is not built (#6116)`
- Reviewer tier: opus with an independent review (the installation root's job set, and retirement reads it).

### Slice L: `launch-line`

#### L1: a launch refused for an undeployed job names the build
- Acceptance: when a launch onto a profile job is refused because the job does not exist (the routed refusal `identitywire.LaunchNotDeployed` in `routeRefusalErr`'s caller, or the direct path's `backend.ErrNotFound`), and the entry that job's image is (`Env[infra.ImageNameEnv]` of the job in `infra.ProfileJobs`) has no build record, the reason becomes `catalog entry <e> has no image yet: run fugaro image build <e>, then fugaro update`. The wrapper and its `fugaro run --retry` hint stay. Any other refusal, and a not-deployed refusal of a built entry, keep their line. A launch that succeeds does no extra read.
- Files: `internal/cli/launch_route.go`, `internal/cli/run.go`, `internal/cli/launch_unbuilt_test.go` (new).
- Interfaces: consumes `unbuiltCatalogEntry`, `infra.ProfileJobs`, `infra.ImageNameEnv`.
- Tests (new): `TestLaunchNotDeployedOnAnUnbuiltEntryNamesTheBuild` (routed), `TestLaunchNotFoundOnAnUnbuiltEntryNamesTheBuild` (direct), `TestLaunchNotDeployedOnABuiltEntryKeepsItsLine`, `TestLaunchNamesTheImageEntryNotTheJobEntry`. Existing: `launch_route_test.go`, `launch_route_e2e_test.go`.
- Command: `go test ./internal/cli/ -run 'TestLaunchNotDeployed|TestLaunchNotFound|TestLaunchNamesTheImageEntry|TestLaunchRoute' -count=1`
- Red step: `TestLaunchNotDeployedOnAnUnbuiltEntryNamesTheBuild` fails today: the line says `run fugaro update` alone.
- Depends on: none.
- Commit: `run: a launch refused for an unbuilt image names the build (#6116)`
- Reviewer tier: standard.

### Slice E: `enrol`

#### E1: `repos add` enrols the repository an unbuilt entry is built from
- Acceptance: the unbuilt-image refusal of `fugaro project repos add` (single and bulk) leaves out every entry whose Dockerfile source is the repository being enrolled (`task.CanonicalRepo` on both sides). When such an entry is unbuilt, the enrolment goes ahead and prints `the image of <e> is not built yet: run fugaro image build <e>, then fugaro update`. An unbuilt entry built from another repository is refused as today.
- Files: `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_bulk.go`, `internal/cli/project_enroll_unbuilt_test.go` (new).
- Tests (new): `TestReposAddEnrolsTheSourceOfAnUnbuiltEntry`, `TestReposAddBulkEnrolsTheSourceOfAnUnbuiltEntry`, `TestReposAddStillRefusesAnotherRepositorysUnbuiltEntry`. Existing: `TestReposAddWithoutCheckoutSaysTheAdmissionStaysOnAnUnbuiltImage`.
- Command: `go test ./internal/cli/ -run 'TestReposAdd' -count=1`
- Red step: `TestReposAddEnrolsTheSourceOfAnUnbuiltEntry` fails today with `is not built yet … nothing was enrolled`.
- Depends on: none.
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

One level: S1, L1, E1 and D1 run at once. `fugaro plan graph` reads one level and a critical path of length 1. By size, S1 (3) is the longest task.

Edges broken: none. Edges kept: none. L1 reads the image entry through `infra.ProfileJobs`, which `main` already exports, rather than through anything S1 adds. That keeps it off S1.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/init.go`, `internal/cli/init_profile_jobs*.go`, `internal/cli/update_job_model.go`, `internal/infra/retirejobs.go`, `internal/cli/update_retire_jobs.go` | S1 |
| `internal/cli/launch_route.go`, `internal/cli/run.go`, `internal/cli/launch_unbuilt_test.go` | L1 |
| `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_bulk.go`, `internal/cli/project_enroll_unbuilt_test.go` | E1 |
| `docs/releases/v0.45.0.md`, `docs/gcp-live-checklist.md` | D1 |

## Checks

- **Check 1490** (owner-run, on the real 0.45.0, a fresh sandbox project, never `belong`): with the issue's local config (`profiles`, a default entry built from `<ws>/<tools-repo>`):
  1. `fugaro update` applies and prints R1's line.
  2. `fugaro project repos add bitbucket/<ws>/<tools-repo>` enrols it (D4704).
  3. `fugaro image build <entry>` builds.
  4. `fugaro update` deploys the profile jobs, which `gcloud run jobs list` shows.

  It fails if any step errors with `Image … not found`, if a step is refused, or if the jobs need a command beyond these four.

## Owner-run

Check 1490, after the release. No agent runs any step of it.

## After deploy

None: `fugaro update` is the whole step, and it asks nothing new.

## Considered and declined

- The spec's second option, a build that needs only `allow_repos` (F10, D4700).
- A new Artifact Registry tag probe: the build record is the read J4, enrolment and doctor already trust, and D4701's live-job rule covers a pruned record.
- Building a never-built entry inside `update`, or a converge after `image build` (F11): each is a new behaviour beyond the issue's ask; the lines name the next command instead.
- A doctor row for skipped jobs: the update line and L1's launch line both name the fix.
