# Implementation plan: catalog image build and converge wait on each other

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. The fix is in the 0.45.0 gate (the owner held the cut for #6116). Answers that shaped the plan:
- D4700: only the converge side is fixed; a build still needs the repository enrolled (S1).
- D4701: a live job is kept planned whatever its build record says (S1).
- D4702: a failed read plans the jobs as today, with one warning (S1).
- D4703 (amended in the writing, O1): a refused launch onto a profile job names the build when its entry is unbuilt (L1).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels`.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, a new dependency. **Never:** a `.github/workflows` edit, a live cloud action by an agent, or a confirmation prompt.
- Reuse `unbuiltCatalogEntry`, `jobModelPrebuiltEntries` and `infra.LiveProfileJobs`; write no second probe of a catalog image.
- The decoupling pass is on (`planning.decoupling: true`). No edge was found to break: the three tasks share no file and no interface.

## Global constraints and review focus

- A converge on a project whose catalog image was never built applies, and plans no job that names it (S1's `TestRefinedJobsSkipsAnUnbuiltEntry`).
- A converge never drops a live profile job from its plan (S1's `TestRefinedJobsKeepsALiveJobWithNoRecord`), so retirement never deletes one and runs in flight are untouched.
- A failed read never blocks a converge (S1's `TestRefinedJobsPlansAsTodayWhenTheReadFails`).
- The jobs arrive without another command: the tfvars change once the record exists (S1's `TestRefinedJobsPlansTheJobOnceBuilt`).

## Slices and tasks

### Slice S: `converge-skip`

#### S1: the converge skips the profile jobs of an unbuilt entry
- Acceptance: `refinedJobs` gains a step, beside `historyJob`, that removes from `spec.ProfileJobs` every job whose `Env[infra.ImageNameEnv]` names a catalog entry with no build record (`unbuiltCatalogEntry`) and no live job of that name (`infra.LiveProfileJobs`, D4701). An entry of `""` or one `jobModelPrebuiltEntries` names is never read. Each skipped entry prints one line per run: `the jobs of catalog entry <e> are not deployed: its image is not built; run fugaro image build <e>`. `jobModelSwitch` prints no second line for an entry S1 already named (F5). A failed record read or live-jobs read keeps the jobs and prints one warning (D4702). Once the record exists, the next refinement (the second installation apply of the same update, or the next converge) plans the jobs again.
- Files: `internal/cli/init.go`, `internal/cli/init_profile_jobs.go` (new), `internal/cli/init_profile_jobs_test.go` (new), `internal/cli/update_job_model.go`.
- Interfaces: consumes `unbuiltCatalogEntry`, `jobModelPrebuiltEntries`, `infra.LiveProfileJobs`, `infra.ImageNameEnv`; produces the refined `spec.ProfileJobs`.
- Tests (all new): `TestRefinedJobsSkipsAnUnbuiltEntry`, `TestRefinedJobsKeepsALiveJobWithNoRecord`, `TestRefinedJobsPlansAsTodayWhenTheReadFails`, `TestRefinedJobsPlansTheJobOnceBuilt` (the tfvars differ, so the fingerprint does), `TestRefinedJobsNeverReadsAPrebuiltEntry`, `TestUnbuiltEntryNamedOnce`; existing: `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestRefinedJobs|TestUnbuiltEntryNamedOnce|TestUpdateLeavesARunInFlightRunning|TestJobModel' -count=1`
- Red step: `TestRefinedJobsSkipsAnUnbuiltEntry` fails today: the job naming `catalog-<entry>:latest` is in the tfvars.
- Depends on: none.
- Commit: `update: the converge skips profile jobs whose image is not built (#6116)`
- Reviewer tier: opus with an independent review (the installation root's job set, and retirement reads it).

### Slice L: `launch-line`

#### L1: a refused launch onto an unbuilt entry names the build
- Acceptance: when a launch onto a profile job is refused (`backend.ErrRejected`) and the job's catalog entry has no build record (`unbuiltCatalogEntry`), the refusal is one line: `catalog entry <e> has no image yet: run fugaro image build <e>, then fugaro update`. Any other refusal is unchanged. A launch that succeeds does no extra read. U1 is settled in the pull request.
- Files: `internal/cli/run.go`, `internal/cli/launch_unbuilt_test.go` (new).
- Interfaces: consumes `unbuiltCatalogEntry` and the entry `resolveProfileJob` placed the launch on.
- Tests (new): `TestLaunchRefusedOnAnUnbuiltEntryNamesTheBuild`, `TestLaunchRefusedOnABuiltEntryKeepsItsLine`.
- Command: `go test ./internal/cli/ -run 'TestLaunchRefused' -count=1`
- Red step: `TestLaunchRefusedOnAnUnbuiltEntryNamesTheBuild` fails today: the line names `fugaro update` alone.
- Depends on: none.
- Commit: `run: a launch refused for an unbuilt image names the build (#6116)`
- Reviewer tier: standard.

### Slice D: `docs`

#### D1: the release note and Check 1490
- Acceptance: `docs/releases/v0.45.0.md` gains one highlight line: a new project whose catalog image is not built yet converges, and its jobs are deployed after the first build. `docs/gcp-live-checklist.md` gains Check 1490 (below), NOT RUN.
- Files: `docs/releases/v0.45.0.md`, `docs/gcp-live-checklist.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents).
- Depends on: none.
- Commit: `docs(release): 0.45.0 notes the converge of an unbuilt catalog image; Check 1490 (#6116)`
- Reviewer tier: standard.

## Parallel execution

One level: S1, L1 and D1 run at once. `fugaro plan graph` reads one level and a critical path of length 1; by size, S1 (2) is the longest task.

Edges broken: none. Edges kept: none. S1 and L1 both call `unbuiltCatalogEntry` as it is on `main`, and neither changes it, so there is no interface to fix first.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/init.go`, `internal/cli/init_profile_jobs*.go`, `internal/cli/update_job_model.go` | S1 |
| `internal/cli/run.go`, `internal/cli/launch_unbuilt_test.go` | L1 |
| `docs/releases/v0.45.0.md`, `docs/gcp-live-checklist.md` | D1 |

## Checks

- **Check 1490** (owner-run, on the real 0.45.0, a fresh sandbox project, never `belong`): the issue's steps 1–3 with `fugaro update` print S1's line and apply. Then `fugaro update` in the tools repository's checkout enrols it, builds the entry and deploys the profile jobs; `gcloud run jobs list` shows them. Fails if any step errors with `Image … not found`, or if the jobs need a command beyond that update.

## Owner-run

Check 1490, after the release. No agent runs any step of it.

## After deploy

None: `fugaro update` is the whole step, and it asks nothing new.

## Considered and declined

- The spec's second option, a build that needs only `allow_repos` (F10, D4700).
- A new Artifact Registry tag probe: the build record is the read J4 and doctor already trust, and D4701's live-job rule covers a pruned record.
- A doctor row for skipped jobs: the update line and L1's launch line both name the fix.
