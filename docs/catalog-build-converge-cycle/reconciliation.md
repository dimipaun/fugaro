# Reconciliation: catalog image build and converge wait on each other

Checked against `main` at `7e067e50dc` on 2026-12-21. Where this disagrees with [spec.md](spec.md), this wins.

One capability (the converge's profile-job set), so no capability map.

## Assumptions

- A1. "Converge" is every command that plans the installation root: `fugaro update`, `accounts add` and `secrets set` all go through `initRun.refinedJobs` (`internal/cli/init.go`).
- A2. "Exists" means a Fugaro build produced it: the build record `unbuiltCatalogEntry` reads, the read the job switch (J4) and doctor already use.
- A3. The fix ships in 0.45.0, which is held for it (owner, 2026-12-21).

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| skip a job whose image is missing, say so in one line | `historyJob` (`internal/cli/init_firebase.go`): `DeployJob = false` and one warning when `infra.HistoryImageExists` is false |
| "does the entry's image exist" | `unbuiltCatalogEntry` and `jobModelPrebuiltEntries` (`internal/cli/update_job_model.go`) |
| "the run after the first build" creates the jobs | `newInstallation2Stage`: the same `fugaro update` applies the installation root again after its images stage |
| the live jobs | `infra.LiveProfileJobs` (`internal/infra/retirejobs.go`) |

- **F1 (Exists).** The cycle is as the issue says. `infra.ProfileJobs` (`internal/infra/profilejobs.go`) plans one job per (profile, entry). A source-built entry runs `projectJobSelection`'s image, which is the default entry's `catalog-<default>:latest`. On a project that has never built it, Cloud Run refuses the job. `catalogNoRepo` (`internal/cli/image_build_catalog.go`) refuses the build until the repository is enrolled, and enrolment converges.
- **F2 (Exists).** `ProfileJobs` is pure (it reads nothing from the cloud). Refinement from the cloud happens in `refinedJobs`, which `installRoot` and `readOutputs` both call. That is where the skip belongs, beside `historyJob`.
- **F3 (Exists).** The installation fingerprint hashes the rendered tfvars (`internal/infra/fingerprint.go`). Once the image is built, the refined document changes, and the next converge plans the root instead of skipping it. No fingerprint change is needed, but a test pins it.
- **F4 (Gap).** Several entries' jobs can run one image (the default entry's, until J4). The skip is keyed on the entry whose image a job runs (`Env[infra.ImageNameEnv]`), not on the job's own `Entry`. A job running the base image (entry `""`) or a prebuilt entry (`jobModelPrebuiltEntries`) is never probed.
- **F5 (Gap).** `jobModelSwitch` already warns `the image of <e> is not built yet: run fugaro image build <e>` for a mapped entry. The new line must not print a second one for the same entry in the same run.
- **F6 (Gap).** If a job is live but its build record is gone (pruned, or the image came from another project), dropping it from the plan would retire a working job. Settled by D4701.
- **F7 (Gap).** `unbuiltCatalogEntry` reads the local config's catalog alone. On a machine whose config states no catalog, the default entry counts as prebuilt and is planned as today. That is safe (today's behaviour), and no task changes it.
- **F8 (Gap).** A launch onto a skipped job fails with `launching: the shared job <job> does not exist; fugaro update deploys the jobs…` (`internal/backend/gcp/run.go`, `launchError`). Here that is wrong: update will not deploy the job until the build. Settled by D4703.
- **F9 (Exists).** The catalog smoke runs inside Cloud Build (`image.SpecForCloud`, `image_build_catalog.go`), not on a profile job, so skipping profile jobs opens no second cycle.
- **F10 (Open, declined).** The spec's second option (a build that needs only `allow_repos`) needs a provider kind, a workflow for the smoke spec and a clone credential for a repository with no `lc.Repos` entry (`catalogCheckRepos`). Declined by D4700.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4700 | Which of the spec's two fixes ships | A only: the converge skips unbuilt profile jobs | 2026-12-21: A only. The small change, with the history job's pattern already in place |
| D4701 | A job whose entry has no build record but which is live in Cloud Run | Plan it (built **or** live) | 2026-12-21: keep it planned. A converge never deletes a working job |
| D4702 | The build-record read or the live-jobs read fails | Plan the jobs as today, with one warning line | 2026-12-21: plan as today and warn ("unknown is not older") |
| D4703 | The launch line for a job the converge skipped | Name the build | 2026-12-21: name the build. Amended in the writing: the line comes on a refused launch rather than from a check before every launch, so a launch that succeeds costs no extra read |

## Resolutions

- R1. The update line, once per entry per run: `the jobs of catalog entry <e> are not deployed: its image is not built; run fugaro image build <e>`. When `jobModelSwitch` named the same entry, only one of the two lines prints (F5).
- R2. In the issue's own case, `fugaro update` in the tools repository's checkout enrols it, the images stage builds the entry, and the second installation apply of the same update deploys the jobs (F1, `newInstallation2Stage`).

## Open tensions and items

- O1. The owner confirms D4703's amended timing (on the refusal, not before the launch).

## UNVERIFIED

- U1. Whether a launch through the credentials service still surfaces a missing job as `backend.ErrNotFound`. L1 reads the build record on any refused launch (`backend.ErrRejected`) onto a profile job, so it does not depend on this. L1 settles it.
- U2. That the images stage writes the build record before `newInstallation2Stage` refines the jobs. S1's end-to-end test settles it; if it does not hold, the jobs arrive on the next converge, which the spec accepts.
