# Reconciliation: catalog image build and converge wait on each other

Checked against `main` at `7e067e50dc` on 2026-12-21. Where this disagrees with [spec.md](spec.md), this wins.

One capability (bringing up a project whose catalog image is built from one of its own repositories), so no capability map.

## Assumptions

- A1. "Converge" is every command that plans the installation root: `fugaro update`, `accounts add` and `secrets set` all go through `initRun.refinedJobs` (`internal/cli/init.go`).
- A2. "Exists" means a Fugaro build produced it: the build record `unbuiltCatalogEntry` reads, the read the job switch (J4) and enrolment already use (doctor reads the same records itself).
- A3. The fix ships in 0.45.0, which is held for it (owner, 2026-12-21).

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| skip a job whose image is missing, say so in one line | `historyJob` (`internal/cli/init_firebase.go`): `DeployJob = false` and one warning when `infra.HistoryImageExists` is false |
| "does the entry's image exist" | `unbuiltCatalogEntry` and `jobModelPrebuiltEntries` (`internal/cli/update_job_model.go`) |
| the live jobs | `infra.LiveProfileJobs` (`internal/infra/retirejobs.go`) |

- **F1 (Exists).** The cycle is as the issue says. `infra.ProfileJobs` (`internal/infra/profilejobs.go`) plans one job per (profile, entry). A source-built entry runs `projectJobSelection`'s image, which is the default entry's `catalog-<default>:latest` (`profileJobImages`). On a project that has never built it, Cloud Run refuses the job. `catalogNoRepo` (`internal/cli/image_build_catalog.go`) refuses the build until the repository is enrolled, and enrolment converges.
- **F2 (Exists).** `ProfileJobs` is pure (it reads nothing from the cloud). Refinement from the cloud happens in `refinedJobs`, which the D3475 probe (`installationPlanInputs`), `installRoot` and `readOutputs` all call. That is where the skip belongs, beside `historyJob`.
- **F3 (Exists).** The installation fingerprint hashes the rendered tfvars (`ComputeFingerprint`, `internal/infra/fingerprint.go`). Once the image is built, the refined document changes, and the next converge plans the root instead of skipping it. A test pins it.
- **F4 (Gap).** Several entries' jobs run one image (the default entry's, until J4). Every skip or launch line is keyed on the entry whose image a job runs (`Env[infra.ImageNameEnv]`), not on the job's own `Entry`. A job running the base image (entry `""`) or a prebuilt entry is never probed.
- **F5 (Gap).** `jobModelSwitch` already warns `the image of <e> is not built yet: run fugaro image build <e>` for a mapped entry. The new line must not print a second one for the same entry in the same run.
- **F6 (Gap).** If a job is live but its build record is gone (pruned, or the image came from another project), dropping it from the plan would retire a working job: retirement deletes a live job that has no execution (`update_retire_jobs.go`). Settled by D4701.
- **F7 (Gap).** `jobModelPrebuiltEntries` reads the local catalog alone (`ImageCatalogEffective(nil)`), while `ProfileJobs` falls back to the published one. On a machine whose config states no catalog, a published prebuilt entry is read as unbuilt, and an undefined `config.DefaultCatalogEntry` (`base`) is counted as prebuilt. S1 would then skip a job whose image exists, and L1 would name a build that is not needed. P1 fixes the shared read once: "prebuilt" is judged over the effective catalog (local, else published), and both S1 and L1 call that.
- **F8 (Wrong in the first draft).** The misleading line comes from three places. First, before the claim and the route, `projectJobMissingRefusal` (`internal/cli/run.go`) reads the job through `be.JobImage` and refuses `<repo> needs the <entry> job: run \`fugaro update\` in its checkout`, keyed on the job's own entry; on Cloud Run this is the line a person sees. Then, on the routed path, which is the default because every installation has a credentials service, `credsvc` refuses with `identitywire.LaunchNotDeployed` (`internal/credsvc/launch_start.go`), and the CLI prints `its profile job is not deployed; run fugaro update` (`internal/identitywire/launch.go`) through `routeRefusalErr` (`internal/cli/launch_route.go`). That branch never reaches `run.go`'s `backend.ErrRejected` branch. On the direct path it is `launchError`'s `ErrNotFound` (`internal/backend/gcp/run.go`). L1 hooks all three, keyed on the image entry (F4).
- **F9 (Exists).** The catalog smoke runs inside Cloud Build (`image.SpecForCloud`, `image_build_catalog.go`), not on a profile job, so skipping profile jobs opens no second cycle there.
- **F10 (Open, declined).** The spec's second option (a build that needs only `allow_repos`) needs a provider kind, a workflow for the smoke spec and a clone credential for a repository with no `lc.Repos` entry (`catalogCheckRepos`). Declined by D4700.
- **F11 (Gap).** Nothing builds an entry that was never built, and nothing converges after a build. The images stage rebuilds only stale entries: a missing record is passed over (`staleCatalog`, `internal/cli/init_images_catalog.go`). `startJobModelBuilds` builds only newly mapped entries. The repository stage runs after the images stage and `newInstallation2Stage` (`initStages`, `internal/cli/init_stages.go`), and `newInstallation2Stage` skips under `infra.CatalogBuilds` unless the history, catalog-check or reports job is waiting on it. So bringing up the issue's project takes three steps: `fugaro update` in the tools repository's checkout (enrols it), `fugaro image build <e>`, then `fugaro update` (deploys the jobs). Each line names the next step (R1, R2).
- **F12 (Gap, a second cycle).** `fugaro project repos add` refuses a repository whose workflows map to an unbuilt entry with `run image build X, then add the repository again; nothing was enrolled` (`project_enroll_converge.go`). The bulk form skips that repository with `image not built: fugaro image build X` (`bulkUnbuiltDetail`, `project_enroll_bulk.go`). For the repository that entry is built from, `image build` refuses until it is enrolled. Settled by D4704.
- **F13 (Gap).** On a fresh `setup` the Cloud Run API may not be enabled yet, and the config may name no runs bucket yet (`unbuiltCatalogEntry` errors when `recordReadURL` is empty; a bucket that does not exist already reads as `blobx.ErrNotExist`, unbuilt). No job and no build can exist then, so either case counts as "no live job" or "unbuilt", not as a failed read (R3). `blobx.Read` also folds a 403 into `ErrNotExist`; P1 reads with `ReadStrict`, so a refused read is a failed read (D4702), never "unbuilt". Otherwise D4702 would bring the bug back. `LiveProfileJobs` folds its error into a warning string, and `absent` is unexported, so the infra side has to say "disabled" itself (I1, without changing `LiveProfileJobs`' signature, which `update_profile_keys.go` and `update_retire_jobs.go` hold in shared func types).
- **F14 (Gap).** `LiveProfileJobs` keeps any job carrying the profile and entry labels, and `LiveProjectJob` has no condition field. A create that failed on a missing image may leave a job object behind (U1), which would count as live and keep the issue's project stuck. Only a job whose `terminalCondition` is Ready counts as live (R4, I1).
- **F15 (Gap).** `refinedJobs` runs up to four times in one update (F2 and `newInstallation2Stage`). The record read and the job listing are done once per run and reused, and the line prints once.
- **F16 (Gap, the issue's own project).** The converge that failed with `Error waiting to create Job` most likely left a `module.profile_job[...]` row in state. After S1 the first update drops that job from the plan, and the retirement removes the row (and deletes the job object if one is there and has no execution). That is the HARD RULE's case: an installation at the previous version must converge with `fugaro update` alone. In an agent session on a managed project, `leaveProjectJobsInSession` (`update_retire_jobs.go`) handles the project and review axes but not `ProfileJobAxis`, S1 lets that function leave a profile job in the session only when S1 itself dropped it (unbuilt and not live, so nothing runs on it); a Ready job the config dropped is refused as today. `accounts add` and `secrets set` do not retire, so on that state they refuse with `run fugaro update`, which still meets the HARD RULE; a test pins it. A test starts from that state.
- **F17 (Gap).** Up to four lines can name one build in one command: S1's, `jobModelSwitch`'s, `startJobModelBuilds`'s `the entry X is not built` (`update_job_model_migrate.go`) and E1's. The switch and the builds run inside `createDefaultProfiles`, before the installation stage, so they print before S1 knows anything. One line prints per entry per run, whichever comes first, through one run-level set of named entries; E1 prints none of its own.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4700 | Which of the spec's two fixes ships | A only: the converge skips unbuilt profile jobs | 2026-12-21: A only. The small change, with the history job's pattern already in place |
| D4701 | A job whose entry has no build record but which is live in Cloud Run | Plan it (built **or** live) | 2026-12-21: keep it planned. A converge never deletes a working job. **Amended after review (O2):** "live" means Ready (R4). A job that exists but is not Ready, with no build record, is dropped, and the retirement deletes it if no execution is on it |
| D4702 | The build-record read or the live-jobs read fails | Plan the jobs as today, with one warning line | 2026-12-21: plan as today and warn ("unknown is not older"). **Amended after review (O3):** a disabled Cloud Run API or a missing runs bucket is a known state, not a failed read (R3) |
| D4703 | The launch line for a job the converge skipped | Name the build | 2026-12-21: name the build. **Amended after review:** the line comes on the refusal, not from a check before every launch. The routed refusal is `not_deployed`, not `ErrRejected` (F8), so L1 hooks it and the direct path's `ErrNotFound`, keys on the job's image entry (F4) and judges prebuilt as P1 does |
| D4704 | `project repos add` of the repository an unbuilt entry is built from (F12) | Exempt that entry for that repository | 2026-12-21: exempt the source repository. The enrolment goes ahead and its line names `fugaro image build <e>` |

## Resolutions

- R1. The update line: `image <e> not built: run fugaro image build <e>, then update`. One line names an entry per run, whichever of S1, `jobModelSwitch` and `startJobModelBuilds` reaches it first, and E1 adds none (F5, F17).
- R2. The issue's project comes up in three commands, with no other step: `fugaro update` in the tools checkout (or `project repos add`, D4704), `fugaro image build <e>`, `fugaro update` (F11).
- R3. A `LiveProfileJobs` failure whose cause is the disabled Cloud Run API counts as no live jobs, and a config with no runs bucket, or a bucket that does not exist, counts as unbuilt. Any other failure keeps the jobs and prints `image of <e> not read (<cause>); its jobs are planned` (with `and N more` after the first entry), the cause cut to 40 characters.
- R4. A listed job counts as live only when its terminal condition is Ready.
- R5. Before the plan, `update` (not the other doors) deletes a declared profile job that Cloud Run reports failed, with no state row and no execution at all, finished or not (the object a failed create left), in an agent session too (owner, 2026-12-21): the plan would otherwise meet a 409 once the image is built. It deletes nothing when the state holds no row.

## Open tensions and items

Text marked "amended after review" in an answer cell is the reconciliation's, not the owner's words.

- O1. Confirmed by the owner 2026-12-21 (D4703's amended text). Round 3 found the first refusal is checked before the launch, as the owner's original wording had it; L1 covers it as well.
- O2. Confirmed by the owner 2026-12-21: a job that exists but is not Ready, with no build record, may be deleted.
- O3. The owner confirms D4702's amendment: no runs bucket named, or the Cloud Run API off, counts as unbuilt and as no live job; a refused (403) read is a failed read.

## UNVERIFIED

- U1. Whether Cloud Run keeps a job object after a create that failed on a missing image. R4 makes the answer harmless; I1's and S1's tests pin R4.
- U2. Whether a catalog build's clone credential works for a repository `repos add` recorded without its root applied (Check 1490 step 2 run outside a checkout). `catalogCheckRepo` needs only the `lc.Repos` entry with a provider and workflows, which `repos add` writes, so `catalogNoRepo` does not refuse. Check 1490 settles the rest.
