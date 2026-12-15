# Reconciliation: more fixes after 0.41.0

Amends `spec.md` (issues #5512, #5516, #5519, as filed). Where this disagrees with the spec, this wins. Checked against `origin/main` at 4d346f92e8 on 2026-12-15.

## Capability map

Three independent modules, no edge between them; each ships alone.

| Module | Issue | Responsibility | Depends on |
| --- | --- | --- | --- |
| `image-stamp` | #5512 | a profile job carries its catalog entry's stamp, and doctor says when one does not | none |
| `lease-release` | #5516 | a finished run frees its credential slot; a lease hold is named for what it is and waited out in the job | none |
| `resident-resume` | #5519 | the resident orchestrator resumes a due pause, and a pause with no pull request can be resumed | none |

## Assumptions

- A1. "Profile job" is the shared job `fugaro-p-<profile>-<entry>-…` that `infra.ProfileJobs` builds, one per profile and catalog entry. Per-account project jobs run the base image and are out of scope.
- A2. "The credential slot" is the `concurrency_per_token` cap (default 1, per the issue) that leases enforce. Usage-limit marks are a different mechanism and stay as they are.
- A3. The resident orchestrator is the `fugaro-orchestrator` Cloud Run service (`internal/cli/orchestrator_serve.go`), not the local daemon.
- A4. Nothing here changes a wire or JSON shape a reader outside the binary consumes, except the task rule in D4243, which only widens what is valid.

## Findings

### image-stamp

- **F1 (Wrong).** The issue guesses the stamp was lost in the `FUGARO_IMAGE_NAME` rename. It was never there: `infra.ProfileJobs` hands every job one map from `projectJobEnv`, which writes no stamp, and the stamp is written only for workflow jobs (`ws.Env[ImageNameEnv]`, `ws.Env[LegacyImageEntryEnv]` in `internal/infra/spec.go`). fence-egress R7 already records that "a project job's environment carries no `FUGARO_IMAGE_ENTRY`".
- **F2 (Gap).** The map is shared by every job on purpose (`ProfileJobs` says no job changes it), but the stamp is per entry. A job needs its own copy of the map with the entry written in.
- **F3 (Exists).** Every `ProfileJob` has `Entry` set, the catalog's default included, so every profile job is catalog-backed and the stamp is exactly `ProfileJob.Entry`. Nothing is new to decide about which jobs get one.
- **F4 (Gap).** The runner reads `LegacyImageEntryEnv` first and by presence (`imageNameStamp`), so both names must be written, as spec.go does, until the legacy one is removed (D4067).
- **F5 (Wrong).** `doctorImageEnvCheck` reports an unstamped job as "a repository-built image … or a project job, which runs the installation's base image". On a profile job that is false: it runs a catalog image and drops its variables. `doctorTaskJob` already includes profile jobs (`LabelProfile`).
- **F6 (Rule).** The stamp turns the image-env passthrough on, so SECURITY.md's forgery residual applies to profile jobs as it does to workflow jobs: both names are reserved at launch (`backend.ReservedEnvNames`), so a launcher cannot write them. T-A1's review checks that the profile job's `Env` is built by the deploy alone.
- **F7 (Gap, convergence).** The stamp is a job-template change, so `fugaro update` applies it. A run in flight keeps its execution's environment. No operator step beyond "run `fugaro update`".

### lease-release

- **F8 (Wrong).** The issue says nothing releases a lease at a run's end. Something does: `Server.forgetRun` deletes the run's `creds/current` and lease nodes. But it is reached only from `refuseIdentity` when the *ended run itself* makes a call (`RunEnded`), and an ended run makes none. The comment in `internal/creds/leases.go` ("owed to C1.10") describes the same gap.
- **F9 (Gap).** `creds.earliest` folds the lease cap into one instant (`SlotFrees`), so `ExhaustedUntil` cannot tell a lease hold from a usage-limit mark. The cause is `heldWhy(mark)`: a credential with no mark gets no class, so the head falls back to "no credential usable until T", and `withHeld` tags every held credential `ReasonExhausted`. Both wrong words in the issue come from here.
- **F10 (Rule).** `ReasonExhausted/Broken/NotAdmitted/Stopped` is a closed set read strictly: `validateTried` refuses the whole answer on another reason. A new `held` reason would halt runs on a gateway a release behind. "Independent components ignore what they do not know" and "a writer never judges a reader's release" rule out the shortcut.
- **F11 (Gap).** `pauseAction` waits in the job only when `away <= wait_in_job` (5m default). A lease is at most `DefaultLeaseTTL` (10m) away, so any lease-only wait between 5 and 10 minutes becomes a pause of `min_pause` (30m).
- **F12 (Exists).** The service can read whether a run has ended: `Verify` scans `Outcomes.OutcomeExists` over the run's day window (`checkLive`). A lazy release can reuse that reader, so no new route and no runner change is needed.
- **F13 (Gap).** `pauseRoute` is the pausing run's own report and knows the run. Its lease is held up to 10 more minutes while the run sleeps for 30 or more; nothing drops it.
- **F14 (Gap).** A lease node is keyed `<slug>/<run>`, so the cause can name `run <short id>` without a credential value.

### resident-resume

- **F15 (Exists).** `orchestrator.ResidentResumes` is defined and called nowhere. `residentOrchestrator.tick` runs `carry` and `consume` only. Confirmed.
- **F16 (Gap).** `carry` returns early when the database clock or the budget switch cannot be read, or when the switch is on. A resume spends money, so it must sit under the same guards and cannot be a separate half that skips them.
- **F17 (Exists).** The resident service already builds a `*cloudEnv` per launch (`orchestratorWiring.open`, `residentLauncher`), which `orchestratorPauseLauncher` and `orchestratorRunBucket` take. `orchestratorPauseReader` needs the database (the service has `s.db`) and a bucket. Its PR-state reader may be nil, which resume.go documents as the safe direction.
- **F18 (Gap).** The daemon's resume presents the orchestrator's own identity (`orchestratorIdentityToken`, D3189). The resident launcher sets `env.identity = residentIdentity`. Whether the credentials service admits that identity for a `resumes` ask is not read here (U1).
- **F19 (Exists).** Two services may tick at once. The service's once-only resume grant settles a duplicate (`resumeDue`), so no lock is added.
- **F20 (Gap).** A pause before the pull request exists is refused in two places: `fugaro resume` (`internal/cli/resume.go`) and `orchestratorPauseLauncher.Resume`. Behind them `task.Validate` requires `branch`, `pr` and `previous_run` together for `resumes`, and the runner runs a resume as a follow-up (`r.follow`), which assumes a pull request. The pause record always holds the checkpoint commit (`validatePause`), so the branch exists.
- **F21 (Exists).** The issue asks doctor to name a pause past `resume_at`. It does: `pause-overdue` (`doctorPauseChecks`, `pauseFigures`), with the fix `fugaro resume <run>`. `fugaro watch` names nothing; `internal/watch/paused.go` carries `ResumeAt` and I did not read what it prints (U2).
- **F22 (Gap).** doctor's fix line is wrong for a no-PR pause until D4243 lands: `fugaro resume` refuses it.
- **F23 (Gap, convergence).** A resume of a no-PR pause runs on the same job image that paused it. An image the nightly rebuild has not reached fails the widened task rule at bootstrap, loudly. Those pauses are stuck today, so none is worse off. Whether a failed bootstrap leaves the once-only grant spent is U3.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D4240 | How does a finished run's lease get released? (F8, F12, F13) | **Lazy, in the service** (2026-12-15, recommended). On a lease-only refusal the service reads each holder's outcome, drops the leases of ended runs (`forgetRun`'s lease half) and selects once more; `/pause` drops the pausing run's own lease. No runner, route or image change; a crashed run is covered. Declined: a runner release route (image lag, crashed runs hold ten minutes) and a shorter TTL (a long streaming call outlasts it) |
| D4241 | How does a refusal name a lease hold? (F9, F10) | **Cause text only, no new reason** (2026-12-15, recommended). A lease-only hold is left out of the tried list, and the cause reads `claude: held by run <short id> until <time>`. No wire change. Declined: a `held` reason, until every reader tolerates an unknown one |
| D4242 | What changes for a wait caused only by a lease? (F11) | **Wait in the job** (2026-12-15, recommended). A reset caused only by leases, no farther than the lease TTL, is waited out in the job whatever `wait_in_job` says. Defaults and published policies stay. Declined: raising the `wait_in_job` default (lengthens real usage-limit waits, misses installations that published a value) |
| D4243 | What does a resume of a no-PR pause do? (F20, F22, F23) | **Resume from the branch and the stored task** (2026-12-15, recommended). `task.Validate` accepts `resumes` with `branch` and `previous_run` and no `pr`; the resumed run opens the pull request itself, as a first run does. Declined: relaunching as a new run (drops the checkpoint's work) and never pausing a run with no pull request (a transient wait then loses it) |
| D4244 | Which profile jobs get the stamp, and under what names? (F1–F4) | **Every profile job, its `Entry`, under both names** (resolution: one defensible answer). The per-account project jobs run the base image and get none |
| D4245 | Under what guards does the resident tick resume? (F16, F17) | **The same as `carry`** (resolution): the database clock, the budget switch and the caps, and a nil PR-state reader. A refusal is one warning line and the pass goes on |
| D4246 | What does `watch` do for an overdue pause? (F21) | **Names it with the resume line** (resolution): one line saying the pause is past its resume time, and the command that fits it. `watch` stays read-only (D4182) |

## Open tensions and items

None. Items for the owner to confirm are U1 and U3.

## Checks taken

Owner-run, none run (block 1240–1249):

| Check | What it measures |
| --- | --- |
| 1240 | after `fugaro update`, a run on a profile job sees its catalog image's `ENV` (the integration-test switch) without an `export` in the profile's commands |
| 1241 | two runs launched minutes apart on one token with `concurrency_per_token` 1: the second starts, with no refusal and no pause |
| 1242 | a pause (one with a pull request, one without) is resumed by the resident service at its `resume_at`, with no `fugaro resume` |

## UNVERIFIED

- U1. Whether the credentials service admits the resident launcher's identity for a `resumes` ask (D3189 names "the orchestrator's class"). Settled by reading `identity_ticket.go`'s admission against `residentIdentity`, or by Check 1242. The task T-C4 reads it first and raises a contract change if it does not.
- U2. What `internal/watch/paused.go` prints for a paused row today. T-C5 reads it before it adds a line.
- U3. Whether a resume that fails at bootstrap leaves the pause's once-only grant spent. Settled by reading `pause_resume.go`; if it does, T-C2 releases or reports it.
- U4. Whether the workspace credentials scope has leases to release the same way (`forgetRun` writes through `s.cfg.DB`). T-B2 reads `scope_workspace.go` first.
- U5. That `concurrency_per_token` defaults to 1 and `pause.wait_in_job` to 5m on an installation that has published neither: taken from the issue and `projectpolicy.DefaultWaitInJob`; not read from a live policy.
