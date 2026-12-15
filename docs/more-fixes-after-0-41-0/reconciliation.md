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
- **F3 (Wrong, amended after review).** Not every profile job is catalog-backed. `profileJobImages` gives an entry the installation's default job image when the catalog has no such entry or its source is not a prebuilt image (`!ok || e.Source.Kind != config.SourceImage`): a source-built entry before its build, and the `base` job of a project with no catalog (the golden `installation-accounts.tfvars.json` has `base` on `fugaro-base:dev-…`). spec.go's rule is the stamp goes on a job whose image the catalog chose "and on no other", written empty otherwise. The fallback is `projectJobImage` (`catalog.JobImage`), which answers the catalog's **default entry** when the project marks one and the base image only otherwise. So the stamp is the entry whose image the job really runs (the selection's `Entry`, as spec.go writes `sel.Entry`), and both names are written empty only when that image is the base or a repository image.
- **F4 (Gap).** The runner reads `LegacyImageEntryEnv` first and by presence (`imageNameStamp`), so both names must be written, as spec.go does, until the legacy one is removed (D4067).
- **F5 (Wrong).** After A1 every profile job carries both keys, empty on a base-image job, so doctor must tell an absent key (a job deployed before A1) from an empty one (a job that runs the base image). `doctorImageEnvCheck` reports an unstamped job as "a repository-built image … or a project job, which runs the installation's base image". On a profile job that is false: it runs a catalog image and drops its variables. `doctorTaskJob` already includes profile jobs (`LabelProfile`).
- **F6 (Rule).** The stamp turns the image-env passthrough on, so SECURITY.md's forgery residual applies to profile jobs as it does to workflow jobs: both names are reserved at launch (the gcp and batch callers add them to `backend.ReservedEnvNames`' list), so a launcher cannot write them. T-A1's review checks that the profile job's `Env` is built by the deploy alone.
- **F7 (Gap, convergence).** The stamp is a job-template change, so `fugaro update` applies it. A run in flight keeps its execution's environment. No operator step beyond "run `fugaro update`".

### lease-release

- **F8 (Wrong).** The issue says nothing releases a lease at a run's end. Something does: `Server.forgetRun` deletes the run's `creds/current` and lease nodes. But it is reached only from `refuseIdentity` when the *ended run itself* makes a call (`RunEnded`), and an ended run makes none. The comment in `internal/creds/leases.go` ("owed to C1.10") describes the same gap.
- **F9 (Gap).** `creds.earliest` folds the lease cap into one instant (`SlotFrees`), so `ExhaustedUntil` cannot tell a lease hold from a usage-limit mark. The cause is `heldWhy(mark)`: a credential with no mark gets no class, so the head falls back to "no credential usable until T", and `withHeld` tags every held credential `ReasonExhausted`. Both wrong words in the issue come from here. They reach the run in the cause text and the service's log (`considered`); the wire's `Tried` list is the narrowing's drops only (`refuseSelection` sends `tried`, not `considered`).
- **F10 (Rule).** `ReasonExhausted/Broken/NotAdmitted/Stopped` is a closed set read strictly: `validateTried` refuses the whole answer on another reason. A new `held` reason on that wire list would halt runs on a gateway a release behind. "Independent components ignore what they do not know" and "a writer never judges a reader's release" rule out the shortcut.
- **F11 (Gap).** `pauseAction` waits in the job only when `away <= wait_in_job` (5m default). A lease is at most `DefaultLeaseTTL` (10m) away, so any lease-only wait between 5 and 10 minutes becomes a pause of `min_pause` (30m).
- **F12 (Exists).** The service can read whether a run has ended: `Server.ticketRunEnded(ctx, sc, slug, run)` scans the outcome day window through the scope's `Outcomes()`, and the workspace scope's refusing reader errors there, so a lease is kept (fail closed). A lazy release reuses it, with no second copy of the scan, no new route and no runner change.
- **F13 (Gap).** `pauseRoute` is the pausing run's own report and knows the run. Its lease is held up to 10 more minutes while the run sleeps for 30 or more; nothing drops it.
- **F14 (Gap).** A lease node is keyed `<slug>/<run>`, so the cause can name `run <short id>` without a credential value.

### resident-resume

- **F15 (Exists).** `orchestrator.ResidentResumes` is defined and called nowhere. `residentOrchestrator.tick` runs `carry` and `consume` only. Confirmed.
- **F16 (Gap).** `carry` returns early when the database clock or the budget switch cannot be read, or when the switch is on. A resume spends money, so it must sit under the same guards and cannot be a separate half that skips them.
- **F17 (Exists).** The resident service already builds a `*cloudEnv` per launch (`orchestratorWiring.open`, `residentLauncher`), which `orchestratorPauseLauncher` and `orchestratorRunBucket` take. `orchestratorPauseReader` needs the database (the service has `s.db`) and a bucket. Its PR-state reader may be nil, which resume.go documents as the safe direction.
- **F18 (Exists).** The daemon's resume presents the orchestrator's own identity (D3189). The resident launcher's `residentIdentity` is verified as the orchestrator class (`VerifyOrchestrator`), which its re-issues already need (`identity_ticket.go` refuses an `Attempt` from any other class), and `checkResume` then asks only for the service's own pause node. No new admission is needed; Check 1242 still pins it.
- **F19 (Exists).** Two services may tick at once. The service's once-only resume grant settles a duplicate (`resumeDue`), so no lock is added.
- **F20 (Gap).** A pause before the pull request exists is refused in two places: `fugaro resume` (`internal/cli/resume.go`) and `orchestratorPauseLauncher.Resume`. Behind them `task.Validate` requires `branch`, `pr` and `previous_run` together for `resumes`, and the runner runs a resume as a follow-up (`r.follow`), which assumes a pull request. The pause record always holds the checkpoint commit (`validatePause`), so the branch exists. Two more rules refuse the task: `task.Validate`'s "branch, pr and previous_run must be set together" (`anyFollowUp && !allFollowUp`) as well as the `resumes` one. And because `IsFollowUp()` is `Branch != ""`, a no-PR resume runs with `r.follow` set, which turns checkpoints and the early draft off (`checkpoint.go`) and makes the pull-request flow assume an existing one (`prflow.go`, `promote.go`). The runner side is therefore larger than the issue suggests.
- **F21 (Exists).** The issue asks doctor to name a pause past `resume_at`. It does: `pause-overdue` (`doctorPauseChecks`, `pauseFigures`), with the fix `fugaro resume <run>`. `fugaro watch` names nothing; `internal/watch/paused.go` carries `ResumeAt` and I did not read what it prints (U2).
- **F22 (Gap).** doctor's fix line is wrong for a no-PR pause until D4243 lands: `fugaro resume` refuses it.
- **F23 (Gap, convergence).** A resume of a no-PR pause runs on the same job image that paused it. An image the nightly rebuild has not reached fails the widened task rule at bootstrap, loudly, and the once-only grant is already spent: the service takes the mark of use before the slip is written (`pause_resume.go`). Only a no-PR pause written by an un-rebuilt image is exposed, and those are stuck today, so none is worse off; a pause written after the rebuild resumes on a rebuilt image.
- **F24 (Gap).** Once D4240 and D4244 land, two comments are false: `internal/creds/leases.go` ("owed to C1.10") and `egressEntry` in `internal/runner/isolation.go` ("on a project job the environment carries no stamp"). The tasks that make them false fix them.
- **F25 (Gap, reviewer's).** After D4240 frees ended runs' leases, every lease still held belongs to a live run, which renews it on every call. D4242 alone would let run B wait ten minutes, be refused again and repeat for as long as A works, spending B's job timeout where today it pauses. It needs a bound (D4247).

- **F26 (Exists, settles U3).** The git proxy admits a pull-request create when its source branch equals the identity's `fb` claim (`checkPRCreate`), and `branchClaims` admits an earlier run's branch as `fb` ("the run inherited it"). A resumed run's task carries the paused run's branch, so its identity's `fb` is that branch and the create passes; `fpr` is not needed. No credentials-side change; C2 pins it with a test.
- **F27 (Gap, settles U4).** A workspace scope keeps its leases in its own `StateStore` (`Workspace.State()`), while `forgetRun` writes the installation's database (`s.cfg.DB`), and `creds.CascadeState` has no delete on purpose. B2's release therefore covers the installation scope only, through an optional release capability the installation's store implements; a workspace scope's leases lapse on their TTL as today.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D4240 | How does a finished run's lease get released? (F8, F12, F13) | **Lazy, in the service** (2026-12-15, recommended). On a lease-only refusal the service reads each holder's outcome, drops the leases of ended runs (`forgetRun`'s lease half) and selects once more; `/pause` drops the pausing run's own lease. No runner, route or image change; a crashed run is covered. Declined: a runner release route (image lag, crashed runs hold ten minutes) and a shorter TTL (a long streaming call outlasts it) |
| D4241 | How does a refusal name a lease hold? (F9, F10) | **Cause text only, no new reason** (2026-12-15, recommended). A lease-only hold is left out of the tried list, and the cause reads `claude: held by run <short id> until <time>`. No wire change. Declined: a `held` reason, until every reader tolerates an unknown one |
| D4242 | What changes for a wait caused only by a lease? (F11) | **Wait in the job** (2026-12-15, recommended). A reset caused only by leases, no farther than the lease TTL, is waited out in the job whatever `wait_in_job` says. Defaults and published policies stay. Declined: raising the `wait_in_job` default (lengthens real usage-limit waits, misses installations that published a value) |
| D4243 | What does a resume of a no-PR pause do? (F20, F22, F23) | **Resume from the branch and the stored task** (2026-12-15, recommended). `task.Validate` accepts `resumes` with `branch` and `previous_run` and no `pr`; the resumed run opens the pull request itself, as a first run does. Declined: relaunching as a new run (drops the checkpoint's work) and never pausing a run with no pull request (a transient wait then loses it) |
| D4244 | Which profile jobs get the stamp, and under what names? (F1–F4) | **The name of the catalog entry whose image the job runs, under both names; both written empty only where the job runs the base image** (resolution, amended after review: F3; the amended text confirmed by the owner 2026-12-15). The per-account project jobs run the base image and get none |
| D4245 | Under what guards does the resident tick resume? (F16, F17) | **The same as `carry`** (resolution): the database clock, the budget switch and the caps, and a nil PR-state reader. A refusal is one warning line and the pass goes on |
| D4246 | What does `watch` do for an overdue pause? (F21) | **Names it with the resume line** (resolution): one line saying the pause is past its resume time, and the command that fits it. `watch` stays read-only (D4182) |
| D4248 | Does the lease release cover workspace scopes? (F27) | **No** (resolution): installation scope only; a workspace's leases lapse on the TTL as today, and a workspace that shows the symptom is its own follow-up |
| D4247 | What bounds the in-job wait for a lease hold? (F25) | **Once per stage, then pause** (2026-12-15, recommended). The service remembers, in memory as `pauseBook` does, that it already answered a lease-only wait for this run and stage; the second pauses as today. A restart can allow one more wait, which is bounded. Declined: never waiting for a live holder, and waiting while the run's budget allows |

## Open tensions and items

None.

## Checks taken

Owner-run, none run (block 1240–1249):

| Check | What it measures |
| --- | --- |
| 1240 | after `fugaro update`, a run on a profile job sees its catalog image's `ENV` (the integration-test switch) without an `export` in the profile's commands |
| 1241 | two runs launched minutes apart on one token with `concurrency_per_token` 1: the second starts, with no refusal and no pause |
| 1242 | a pause (one with a pull request, one without) is resumed by the resident service at its `resume_at`, with no `fugaro resume` |

## UNVERIFIED

- U2. What `internal/watch/paused.go` prints for a paused row today. T-C5 reads it before it adds a line.
- U5. That `concurrency_per_token` defaults to 1 and `pause.wait_in_job` to 5m on an installation that has published neither: taken from the issue and `projectpolicy.DefaultWaitInJob`; not read from a live policy.
