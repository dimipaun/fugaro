# Reconciliation: who may start a profile job

Checked against the worktree base `89494fecb2` (main after #6057 and #6060) on 2026-12-20. Where this disagrees
with [spec.md](spec.md), this wins.

## Modules

One capability: the right to start a profile job, held by the credentials service alone, and the launch route that
uses it. Its parts are the route (`internal/credsvc`), the launcher's call (`internal/cli`), the grant (Terraform),
and doctor. No capability map is needed.

## Assumptions

- A1. "Launcher" is a member of the installation's roster as `fugaro update` renders it: the `launchers` variable
  (`internal/infra/tfvars.go:2701`, `Launchers: members(o.Launchers, lc.Terraform.Operators)`), the roster's service
  accounts, and the resident orchestrator `fugaro-orch`. The local orchestrator runs as the person who started it.
- A2. "Profile job" is a Cloud Run job of `modules/profilejob`, named `gcp.ProfileJobName(profile, entry)`
  (`internal/backend/gcp/names.go:187`). The coordinator, history, reaper, catalog-check, licence, reports and
  managed-deployer jobs are out of scope (L1) and keep their own grants.
- A3. "Task ID" is the pair `(slug, run)` that names `runs/<slug>/<run>/task.json`.
- A4. Cloud Batch launches are not profile-job launches; see F13.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| A service that admits a launcher | The credentials service's launcher class: `launcherCaller` (`internal/credsvc/slip.go:847`) admits a roster person, a roster service account and the resident orchestrator, by Google ID token |
| Launchers may call the service | `credentials_invoker` (`modules/installation/iam.tf:173`) grants `roles/run.invoker` to the roster's people; the roster's service accounts get the row below it |
| A launch-scope check on the server | The ticket route's R16 check (`internal/credsvc/identity_scope.go`, `internal/access`), which gives the CLI gate's answer arm by arm |
| A check of what the orchestrator may start | `identity_orchestrated.go`: only a recorded, unstarted attempt of the orchestrator's state (D3136) |
| The code that starts a job | `gcp.Backend.Launch` (`internal/backend/gcp/run.go:234`); the service already links `internal/backend/gcp` and `google.golang.org/api/run/v2` |
| The role | `fugaroJobRunner` (`modules/installation/iam.tf:26`): `run.jobs.run`, `run.jobs.runWithOverrides` |

## Findings

- **F1. Exists: the service already admits launchers.** The brief said the service admits only job service accounts.
  The `internal/credsvc/auth.go` header still says so, but that header is stale: the slip, ticket, pause-resume and
  pause-cancel routes admit the launcher class (`launcherCaller`, `VerifyLauncher`, `VerifyServiceAccountLauncher`,
  `VerifyOrchestrator`). The audience is the service URL, plus `GcloudAudience` and `ADCAudience`
  (`checkCallerAudience`). The admitted list is `FUGARO_LAUNCHER_ACCOUNTS`, which `fugaro update` renders from the
  roster (`internal/cli/credentials_serve.go`, `envLauncherAccounts`). The roster is not read from the published
  policy. The launch route reuses this class unchanged.
- **F2. Exists: the launch scope and the orchestrator's limit are already checked server-side.** The ticket route
  asks R16 (`identity_scope.go`) before it mints, and judges the orchestrator class against its state record
  (`identity_orchestrated.go`). The route asks the same checks. It writes no second copy of them.
- **F3. Gap: the ticket cannot travel through the launcher any more.** The run's identity ticket is answered once and
  kept only as its digest (`identity_ticket.go`, `Record.TicketHash`). Today the CLI puts it on the execution
  (`internal/cli/run.go`, `identitywire.TicketEnv`). Under D4601 the service starts the execution, so it must mint
  the ticket itself in the same call. The ticket is no longer answered to the launcher, but it is not hidden from
  it. Cloud Run's execution keeps the override env: `toExecution` (`internal/backend/gcp/run.go`) reads `FUGARO_RUN`
  back from `e.Template.Containers[0].Env`. So anyone with `run.executions.get`, and every launcher has it, can read
  the ticket off the execution until the run claims it, as today.
- **F4. Gap: some launch inputs only the launcher can produce.** The CLI builds the execution's environment in
  `launchRun` (`internal/cli/run.go`). Some of its inputs need a local read the service cannot make:
  - the profile, the entry and the run's timeout come from the checkout's `fugaro.yaml` (`resolveProfileJob`);
  - the services come from the deployed catalog entry (`servicesLaunchEnv`);
  - the slip's credential names come from local routing and `--pool` (`runSlipEnv`);
  - the person slip is granted by the workspace's service on the person's own token (`runPersonalEnv`).

  None of these is a command, and every one is a name or a public handle. A slip id is public (G3, `slip.go`). D4602
  sends a task ID only, so these had to reach the service some other way. O1 settled it: they travel in the request,
  and D4602 is amended.
- **F5. Rule: nothing new may go into `task.json`.** `task.Parse` is strict (`internal/task/task.go:1862`). A job
  image of the release before would refuse a task with a new member. So the launch inputs of F4 go into an object of
  their own, which no runner reads. The service is a separately deployed reader of a task the CLI writes, so it
  decodes the fields it reads and ignores the rest ("Independent components ignore what they do not know").
- **F6. Exists: the service can already call Cloud Run.** It links `internal/backend/gcp` (`bundle.go`,
  `identity_scope.go`) and `run/v2`. The `maxSlipRuntime` comment (`slip.go:95`) says the service avoids the client
  stack; that comment is stale. The route calls `gcp.Backend.Launch`. It never sets `args`, so no caller chooses a
  command.
- **F7. Verified: spec G1.** `fugaroLauncher` (`iam.tf:4`) holds no run permission. It is pinned at
  `roots/installation/tests/installation.tftest.hcl:446`. `fugaroJobRunner` is bound only on the coordinator
  (`coordinator.tf:221`) and history (`history.tf:154`) jobs, to their scheduler account. Its comment (`iam.tf:25`,
  "by the repository module") is stale. `modules/profilejob` declares one resource, and
  `TestTheProfileJobHoldsNothingAndProtectsItself` (`deploy/terraform/terraform_test.go:5015`) pins that.
- **F8. Rule: D4603 contradicts the last clause of L3.** A binding per profile job scales with jobs, and L3 says "the
  grant does not scale with jobs". CLAUDE.md's orthogonality rule names secrets, users and credentials, not jobs. The
  binding lives in the job's own module and is applied in the same apply, so no step is added. The owner's answer
  wins over the spec, and L3 is amended (D4612, O4, answered).
- **F9. Gap: the binding depends on the service.** Every resource of `credentials.tf` is under `count =
  credentials_service_on`. CLAUDE.md says `fugaro update` deploys the service on every installation. With the
  service off, the binding is not planned. Since O2 there is no direct path, so such an installation cannot launch
  until `fugaro update` deploys the service (D4611).
- **F10. Gap: the cover table does not name the new grantee.** `internal/infra/tf/cover.go:603` admits
  `fugaroJobRunner` for `toPeople | toAccounts | toOrchestrator`, not `toCredentials`. The table is a tripwire
  (D1545), so the new binding would apply with a warning. The row must name the new grantee on purpose.
- **F11. Gap: the hand grants doctor asked for.** `doctorOrchestratorIdentity`
  (`internal/cli/doctor_orchestrator_identity.go:350`) prints a `gcloud run jobs add-iam-policy-binding` for
  `fugaro-orch` (#6058). Any grant an owner made from it outlives this change. If 0.44.0 shipped that line, `fugaro
  update` must remove that one row, or the owner is left with a manual repair. v0.44.0 ships that line
  (`git show v0.44.0:internal/cli/doctor_orchestrator_identity.go`), so the removal is needed (UP1).
- **F12. Exists: every launch path meets in one function.** `fugaro run`, the local orchestrator, the resident one
  (`residentLauncher.Launch`, `internal/cli/orchestrator_launcher.go:203`), `resume` and the pause path all call
  `launchRun`, which calls `env.be.Launch` (`internal/cli/run.go:5992`). The console spawns `fugaro run --task-file -`
  (`console/src/main/spawn.ts:1838`). `ee/ab` launches nothing yet (`ee/ab/arm.go:41`). `StartJob` starts the history
  job for `runs reindex` and is not a profile-job launch. One change in `launchRun` reaches every path.
- **F13. Gap: Cloud Batch.** A Batch launch (`internal/backend/batch`) creates a Batch job and never calls
  `jobs.run`. Under D4601's "every launch", the service would need `batch.jobs.create` and `actAs` on the profile
  account, which is a wider grant than this spec asks for. O3 declined it.
- **F14. Stale texts (L5).** These texts still describe the old grant:
  - `docs/design/v1.md` §3.4 "Launch IAM", the operators line in §6.1, the workflow module list and the
    implementation-plan line;
  - `docs/mobile/design/always-on-orchestrator.md`, the launcher row and the `run.jobs.run` row;
  - the comments of `launcherRoleStartsJobs` (`internal/cli/doctor_launcher.go`), `launcher-jobs`' Fix sentence, and
    the doctor comment at `doctor_launcher.go:94`;
  - `cover.go:599`, `orchestrator.tf:264` and `iam.tf:25`;
  - the `auth.go` header (F1) and `maxSlipRuntime`'s comment (F6).
- **F15. Gap: a fresh binding may not be live yet.** A profile job created by an update carries a fresh binding, and
  IAM propagation can lag behind it. Cloud Run would answer 403 to the first launch.
- **F16. Verified: the console and the CLI are the same path.** Nothing in the console calls Cloud Run.

## Decisions

| # | Question | Recommendation | Answer (2026-12-20) |
| --- | --- | --- | --- |
| D4601 | How do launchers and the orchestrator get the right to start a profile job? | Every launch goes through the credentials service, which alone holds the right: people, the local and resident orchestrator ("behaves like a regular launcher") and the console. Alternatives: a separate launch service; direct conditioned IAM | As recommended. Owner: "How about we give the credsrv the ability to launch and everyone funnels launches through it" |
| D4602 | What does a caller send? | A task ID only. The CLI writes the task to the runs bucket as today; the service reads it, validates it and builds the overrides, so no caller chooses a command | As recommended. **Amended by O1 (2026-12-20):** the task ID plus checked launch fields, never a command |
| D4603 | How does the service get the right? | Per profile job: `modules/profilejob` binds `fugaroJobRunner` to the service's one account. This reverses "a job holds no grant", and that test changes to allow exactly this binding. Alternative: a conditioned project grant, unmeasured (Check 68 NOT RUN) | As recommended |
| D4604 | Cancelling a run | As today: the launcher's own `run.executions.cancel` | As recommended |

## Resolutions

- **D4605. The route.** `POST /v1/launch` on the credentials service. Its caller is the launcher class
  (`launcherCaller`), verified as F1 says. The route is answered before the shared run parse, like the slip route. It
  is in `identitywire`'s route table, which admits the launcher classes and refuses a job, build, review or verifier
  caller. Every call from a verified caller writes exactly one audit line: launched or refused, with the caller, the
  repository, the short run and the job. It never writes a ticket, a slip or the caller's own text.
- **D4606. Admission.** The roster comes from the service's deployed lists (F1). A roster change reaches the service
  at the next `fugaro update`, as it does for slips. The launch scope is the ticket route's R16 check. For the
  orchestrator class, the run must be a recorded, unstarted attempt (D3136). The request names that attempt (`attempt`).
  The service asks `checkOrchestrated` and `orchestrator.ReissuableAttempt(state, attempt, run)` exactly as the ticket
  route does, so no attempt is looked up by run id. `resumes` stays orchestrator-only, as the ticket route enforces
  (`identity_ticket.go`). **Amended after review (round 2):** the launch route refuses a roster service account that
  is also the verifier's or the coordinator's address. `auth.go` admits that overlap on the ticket route (G4), where
  IAM on the job is a second fence. Here admission alone launches (O6).
- **D4607. What the service reads.** ~~A second object, `runs/<slug>/<run>/launch-ask.json`~~ (withdrawn by O1).
  - `runs/<slug>/<run>/task.json`, decoded for the fields it reads (F5), through the service's existing `runs/`
    grant (`credentials_runs`, `credentials.tf`). No grant is widened.
  - The request: the task ID and the launch fields `profile`, `entry`, `timeout_seconds`, `services`, `slip`,
    `person_slip`, `resumes` and `attempt`. These are names, bounds and public handles, never a command, an env or
    `args`. `named_pool` is not a field: the pool travels on the slip grant the CLI asks for before the launch
    (`SlipGrantRequest.NamedPool`), and the launch only names the slip.

  The service reads the task once, with its object generation, and every check and every ticket claim comes from
  that one read (M7). Each field is checked against policy (D4608). A forged field buys no reach. The job must be
  one `profileJobMapped` gives the repository. The slip must be one this service granted to this caller for this run.
  The person slip is only a handle, and the workspace's service binds it to the run and the account at the claim.
- **D4608. What the service validates.** In this order, and nothing starts until every check passes:
  1. the request's shape:
     - slug and run (`task.ValidRunID`);
     - `profile` and `entry` are non-empty, because `gcp.ProfileJobName` panics on an empty entry;
     - `slip` and `person_slip` have the shape of a slip id (`slipIDUsable`);
     - `services` is a subset of the closed set `postgres`, `redis` and `firebase` (`images/common/fugaro-services`);
     - `attempt` is `Valid()` when present;
     - the task's own slug and run match the request;
  2. the title: `TitleLine()` is not empty (the HARD RULE);
  3. the launch scope (D4606), before anything about the run is read, so an out-of-scope caller learns nothing;
  4. the run is not launched yet. The service's own launch mark decides this, not the caller's `launch.json`
     (D4609). A mark whose run has claimed its ticket, or one whose `Launch` succeeded, answers `launched`, with no
     re-issue and no new execution;
  5. the job: `gcp.ProfileJobName(profile, entry)` must satisfy `profileJobMapped(policy, canonical, job)`
     (`identity_scope.go`), the check the ticket route and every run-scoped call share. There is no second copy, and
     no job name comes from the caller. A mapped job that does not exist is Cloud Run's 404, refused as
     `not_deployed`;
  6. the timeout is positive and at most the installation's `MaxRuntime`. A timeout above it is refused, not
     clamped, as the ticket route refuses it;
  7. the slip, when named, is one this service granted for this slug, run and profile-job account, to this caller.

  Budget is not judged at launch, beyond what R16 judges: the gateway's lease enforces it per call, as today.
- **D4609. The overrides the service builds.** It builds the env `launchRun` builds today, under the same names, so
  every job image reads them unchanged:
  - `FUGARO_RUN` (`<slug>/<run>`);
  - the service's own URL, plus the provider-keys-served marker where the profile is served (U3);
  - the slip and the person slip;
  - the services stamp;
  - `EnvReviewJob=1` for a review (`Mode == review` or `ReviewClass`);
  - the identity ticket, minted in process with the ticket route's own issuance (F3).

  The timeout is `timeout_seconds`. `gcp.Backend.Launch` adds `backend.TaskTimeoutSlack` itself, so the service adds
  nothing. No `args` and no other env.

  **The launch mark** (as amended after review round 3 and by the O7 design review).
  - **Where it lives.** The mark is its own node, `creds/launch/<slug>/<run>`. It sits outside
    `creds/issuance/<slug>/<run>`: a child under the record would be read by `decodeRecord`'s `DecodeStrict` and
    break every release's reader. SVM declares the path (`launchMarkPath`) and `ErrLaunched` in
    `internal/credsvc/launch_mark.go`, beside `ErrJobAlreadyRegistered`. `identitywire` is unchanged.
  - **What it holds.** `{caller, state, at, nonce}`, where `state` is `starting`, `started` or `ambiguous`, and
    `nonce` is a fresh random value each POST writes. It decodes leniently: an unknown member is skipped, and a state
    the reader does not recognise reads as `started` (launched), never as relaunchable. A mark it cannot decode, or a
    failed read of it, fails closed as a store error, in `Put`, in `PutLaunch` and on the route.
  - **Its states.** Each state has one exit:

    | State | Exit |
    | --- | --- |
    | no mark | create |
    | `starting`, within the lease | `launched` |
    | `starting` past the lease, or `ambiguous` | taken over by the same caller |
    | `started` or unrecognised | final; a new run id |
    | mark but no record | takeover after the lease |
    | claimed record | `ErrClaimed` → `started` |

  - **Two writers of the record.**
    - The ticket route's `Put` refuses whenever a mark exists, with or without a record, with `ErrLaunched`.
      `identity_ticket.go` answers that with the existing `identitywire.RefusalRecordTaken` code and one fixed
      message, `this run was launched through the credentials service; a new attempt takes a new run id`, and one
      audit line. It is not a 503 or a store error, and `identitywire` gains nothing.
    - The launch's own replace is `PutLaunch(rec, mark)`. It reads the stored mark inside the record's
      compare-and-set, never trusting its argument, and admits it only when its nonce is this POST's, its caller is
      `rec.Caller` and its state is not `started`. A mark this POST no longer owns is `ErrLaunched`. It keeps `Put`'s
      `ErrClaimed`, `ErrAnotherCaller` and `JobID` checks inside the same compare-and-set.
    - **Read order (M1).** Inside each attempt of `update` (`identity_record.go`), `Put` and `PutLaunch` read the
      record's ETag (`GetETag`) first, then the mark, then write with that ETag. A mark written after the ETag read is
      followed by `PutLaunch`'s write, which moves the ETag, so `Put`'s write fails its precondition and the retry
      sees the mark.
    - `PutLaunch` sits on a side interface in `launch_mark.go`, as `JobRegistration` does
      (`batchclaim_register.go`). `IssuanceStore` (`identity_config.go`) and its stub are untouched, and a store
      without the interface answers the contract's "not served".
  - **The record's account.** `PutLaunch`'s record names `ExpectedAccount` from the service's own config,
    `identitywire.ProfileJobAccount(cfg.GCPProject)`, never from the request.
  - **One POST.** Everything from the mark write to the terminal write runs under one deadline of 3 minutes, on
    `context.WithoutCancel(r.Context())`, so a client that disconnects cannot skip the terminal write. `Launch` is
    bounded to 2 minutes inside it. With `launchMarkLease` of 5 minutes:
    1. Read the mark.
    2. If there is none, create it `starting` with this POST's nonce, create-only. A POST that loses the create
       re-reads.
    3. If it is `started`, or a state the reader does not recognise, answer `launched`.
    4. If it is `ambiguous`, or `starting` older than the lease, and `mark.caller` is this caller, take it over with
       an ETag update to `starting` and this POST's nonce. Another caller, or a POST that loses the takeover, answers
       `launched`.
    5. If it is `starting` within the lease, answer `launched`.
    6. Call `PutLaunch`, then `Launch`.
    7. Every terminal write first reads the mark, checks that the nonce is still this POST's, and then calls
       `PutIfMatch` with the ETag it just read. `PutIfMatch` discards the response's ETag (`internal/rtdb/client.go`),
       and an ETag is a hash of the content, so the ETag of the POST's own earlier write is not used. A mark whose
       nonce has changed was taken over, and the write yields to it. The writes are:
       - `started` on a success;
       - on a definitive refusal, delete for a mark this POST created; a mark it took over is set `ambiguous`,
         because the earlier attempt may have started;
       - `ambiguous` on an ambiguous answer.
  - **When `PutLaunch` fails.** On `ErrClaimed`, set `started` and answer `launched`. On `ErrLaunched` (the mark was
    taken over), answer `launched` and write nothing. On `ErrAnotherCaller` or a registered job, delete the mark only
    if this POST created it, and refuse. On a store error, leave the mark `starting`, relaunchable after the lease.
  - **Why the lease is 5 minutes.** Without a deadline the arithmetic fails: `PutLaunch` alone can take
    `creds.DefaultAttempts` (5) × 2–3 calls × the 30 s `callTimeout` (`internal/rtdb/client.go`), which is 5–7.5
    minutes, and the service's request timeout is 3600 s (`credentials.tf`). So the POST carries one deadline of 3
    minutes, which holds `Launch`'s 2 minutes (the CLI's own `launchTimeout`, `internal/cli/run.go`), and the lease of
    5 minutes is strictly greater than it. A `starting` mark older than the lease belongs to a POST that has returned
    or died. Two takeovers **cannot both claim**: if a lease is overrun anyway (a clock skew between revisions),
    `PutLaunch` refuses the superseded nonce, and the takeover's re-issue kills the old ticket, so at worst one
    execution is wasted. CL1's POST timeout is longer than the deadline.
  - **Two interleaved POSTs** start at most one execution: one wins the create or the takeover, and the other
    answers `launched`. A test pins it.
  - **The ticket route against a launch (M1).** The mark is written before `PutLaunch`, and `Put` reads the record's
    ETag before the mark. So a ticket ask either sees the mark, or its write lands before the launch's replace, which
    kills its ticket. The record holds one ticket hash, and `Claim` succeeds once.
  - **An ambiguous launch (M2).** A mark in `ambiguous`, or `starting` past the lease, with an unclaimed record lets
    the same caller take it over, re-issue and relaunch. The old ticket dies on the re-issue. `--retry`, for a run
    that never started, reaches the same POST.
  - **The name `ambiguous`.** Round 3 called this state `unknown`. It is renamed because D4610's answer type
    `unknown` is a different thing (the CLI's "outcome unknown"), which keeps its name.
  - **Residual, accepted (round 3).** A relaunch that lands between the claim route's `Get` and its `Claim`
    (`identity_claim.go`) can burn the run id, as R5's residual does today. A new attempt then takes a new run id.
  - **Release behind, accepted (round 3).** A service one release behind ignores the mark. On a rollback or during
    a revision overlap, its `Put` can re-issue a launched, unclaimed record, and that run then needs a new run id. The
    risk is bounded: an overlap lasts minutes, and a rollback is an owner action. No cheap fix was found.
- **D4610. The answer.** Success is `{execution, job, log_url}`. The CLI writes `launch.json` from it as today. A
  refusal is `{type, message}` with a closed set of types: `not_admitted`, `no_scope`, `bad_ask`, `no_title`,
  `launched`, `not_deployed`, `rejected`, `unknown`. Cloud Run's errors map as `launchError` maps them:
  - a definitive 4xx is `rejected`, and the CLI drops its claim;
  - anything ambiguous is `unknown`, and the CLI keeps its claim and points at `--retry`, as today.

  A 403 from Cloud Run on a profile job is `rejected`, which is final: one refusal, a fixed reason (D4618) and no retry
  loop. A 403 can be transient while a fresh binding propagates (F15, U2), so the reason says so.
- **D4611. Mixed versions** (as amended by O2). The CLI has no direct path. `launchRun` starts a Cloud Run run only
  through the route. If the installation has no service URL, the route answers 404 (an older service), or the route
  answers "not served" (no issuer yet), the launch is refused at once with `this installation can't take launches
  yet: run fugaro update`. That message says the real cause and is under 140 characters. The claim is dropped and
  nothing starts. An old CLI against a new installation still calls `jobs.run` itself, which works for an owner and
  fails for anyone else, as today. The CLI gates no release. The job images and the runner's env names do not change.
  Cloud Batch keeps `env.be.Launch` (O3).
- **D4612. Terraform.**
  - `modules/profilejob` gains `launch_member` (a string, `""` when the service is off) and one
    `google_cloud_run_v2_job_iam_member` (`count`). The member is `fugaroJobRunner` by its literal role path, given to
    the service's account. The root writes that account as a literal string, as `profile_job_invoker` does, so
    `cover.go` can name its kind.
  - `TestTheProfileJobHoldsNothingAndProtectsItself` admits exactly that one binding and that one member. The
    installation `tftest` asserts it.
  - `cover.go`'s row becomes `toCredentials | toAccounts`. Terraform plans no people and no orchestrator row any more.
  - The stale comments of F14 in `iam.tf`, `orchestrator.tf` and `cover.go` are corrected.
  - The golden plans are regenerated.
  - L3 is amended: the grant scales with jobs and with nothing else (F8, O4).
- **D4613. `fugaro update`.** The change only adds member resources, so an installation at the previous release
  converges with the ordinary apply. Nothing a run holds changes, and `fugaro update` stays safe with runs in flight.
  If F11's hand grant exists, `update` removes the `fugaroJobRunner` row for `fugaro-orch` from each profile job, and
  only that row, as it removes the token-minter row the design moved. It prints `removed the orchestrator's
  hand-made job grant on N jobs; launches go through the credentials service`.
- **D4614. Doctor.**
  - `launcher-jobs` becomes `launch-route`. It asks the route's probe (`{"probe": true}`), which launches nothing and
    answers whether the caller is admitted. For an operator, it also reads each profile job's policy for the
    service's member. A miss is a warning, and the fix is `fugaro update`.
  - `orchestrator-identity` drops the `run.jobs.run` row and its `gcloud` line. A `fugaroJobRunner` row for
    `fugaro-orch` is reported as an extra row, with the fix `fugaro update`.
- **D4615. A person's IAM.** `fugaroLauncher` is unchanged: `get` and `list` for `watch`, executions for `logs`, and
  `cancel` (D4604). Nobody gains a run permission, and nothing is removed, because nothing grants one today. The
  launcher's `runs/` write stays: it writes the task, the claim and the launch ask.
- **D4616. The service's blast radius.** The service gains `run` and `runWithOverrides` on the profile jobs and
  nothing else. It already holds every model credential, signs every run's identity (D3121), and has `objectAdmin`
  on `runs/`. What it adds is the power to start executions as `fugaro-profile-job`, an account that holds only the
  invoker on the service, with any env or args a compromised process chooses: spend, and code on a profile-job
  image. `SECURITY.md` says so. This is a security path: it lands only on the owner's explicit word.

  **Accepted exposure (M3).** A launcher in scope can launch a `task.json` another launcher stored, before that
  launcher does. It is the same today: any launcher with bucket write can do it. Nothing binds a task to its writer
  (O5).

  **Accepted exposure (round 2).** The runner does not pin the `task.json` generation the service checked. A
  launcher with bucket write can rewrite the task between the check and the run's read, as it can today between its
  own launch and the run. The single read of D4607 binds the checks and the ticket claims, not the runner's copy.
  LD3 of `docs/orchestrator-reliability/` closed it: the run's identity carries the checked task's digest.
- **D4617. The other surfaces.**
  - The console reaches the route through `fugaro run` (F12).
  - `ee/ab` launches nothing yet.
  - The mobile service holds no launcher (U5).
  - Batch launches stay as today (O3, declined).
- **D4618. Messages.** Each is one line under 140 characters:
  - `launched <short> through the credentials service`: the info line, in the log only. The screen keeps today's
    lines.
  - `this installation can't take launches yet: run fugaro update`: the refusal of D4611 (O2).
  - `the credentials service refused the launch: <reason>; nothing started`. The reason is fixed per type, so the
    line stays under 140 characters, and a test pins each one:

    | Type | Reason |
    | --- | --- |
    | `not_admitted` | `you are not on this installation's roster` |
    | `no_scope` | `you may not launch this repository` |
    | `bad_ask` | `the launch request is malformed` |
    | `no_title` | `the task has no title` |
    | `launched` | `this run was already launched` |
    | `not_deployed` | `its profile job is not deployed; run fugaro update` |
    | `rejected` | `Google Cloud refused it` |
    | `rejected` (403) | `denied; a new job's grant can take minutes` (103 characters with the prefix) |

    `unknown` is not a refusal. It keeps today's "outcome unknown" line, which points at `--retry`.
  - Doctor's warning: `the credentials service cannot start N profile jobs; run fugaro update`.
- **D4619. Tests.** Every test is hermetic:
  - the route against a fake bucket, `backendtest`'s fake backend and a fake ID-token key set, with cross-class
    refusals (a job, build, review or verifier caller);
  - the CLI against an `httptest` server and `gcpfake`;
  - Terraform by the static suite and `tftest`.

  No live call. A test asserts that a launch through the route stores a task with a title.
- **D4620. Documents and checks.** The texts of F14 and `SECURITY.md` change in the same release. `website` regenerates
  through `go run ./internal/clidoc`. Two owner checks are reserved:
  - **Check 1451:** a launcher who is not an owner starts a run through the route.
  - **Check 1452:** the resident orchestrator starts one with no hand grant, and doctor is clean.

  The release's `### For operators` says "run `fugaro update`".

## The owner's answers to the open items

| # | Question | Recommendation | Answer (2026-12-20) |
| --- | --- | --- | --- |
| O1 | Where do the launch fields go (F4, F5)? | In the request, each checked against policy | As recommended. The caller writes these values either way, so a second object adds no safety. D4602 and D4607 are amended |
| O2 | When does the CLI's direct `jobs.run` path go? | Later, once no supported installation lacks the route | **Not the recommendation:** it goes at once. A CLI ahead of `fugaro update` is refused with the fix `fugaro update` (D4611). See F17 |
| O3 | Should Cloud Batch launches go through the service (F13)? | No, out of scope | As recommended. Considered and declined, because it would need `batch.jobs.create` and `actAs` on the profile account. Follow-up: decide whether Batch launches go through the service, in their own spec. **Reversed 2027-01-01:** they do, as a separate account ([design](../design/cloud-batch-launch.md)) |
| O4 | Amend L3 for D4603 (F8)? | Amend it | As recommended. The grant grows with jobs, and never with people, credentials or secrets |
| O5 | Should a task be bound to the launcher who wrote it (D4616's accepted exposure)? | Accept as today | Owner 2026-12-20: accepted as today's exposure; no binding (a follow-up spec if it matters) |
| O6 | Confirm the fence (SV1 waits on it): `/v1/launch` refuses a roster service account that is also the verifier's or the coordinator's address (D4606, amended after review) | Refuse | Owner 2026-12-20: refuse; here admission alone launches |
| O7 | Round 3's fixes (the `PutLaunch`/ETag mark state machine, D4609) had no fresh review | A security review of SVM's and SV2's design before their runs start | 2026-12-20: design review: fix the plan first, applied. Six fixes to D4609, SVM and SV2: the read order (M1), one deadline under the lease, takeover by the same caller only, a nonce for the POST's own mark, the name `ambiguous`, and `PutLaunch` on a side interface. Follow-ups below |

- **O7's follow-ups**, not plan tasks:
  - `Claim` should re-check `TicketHash` inside its compare-and-set, which would close round 3's accepted residual.
  - Launch marks and issuance records are never pruned.

- **F17. What O2's "at once" reaches.**
  - **Unaffected:** every launch path goes through `launchRun`. That covers `fugaro run`, `--retry`, `--pr`
    follow-ups, reviews, the local and resident orchestrators, `resume`, pause and `troubleshoot_launch.go`. Every
    review now runs on a profile job, because `reviewJobFor` returns the coding job and `jobFor` refuses a launch that
    names no job. `ee/ab` launches nothing, and `fugaro run` has no `--local` flag. `docs/local-runs` is approved but
    not launched, so its relay must use the route when it is built (UNVERIFIED for that plan).
  - **Changed:**
    - A person who upgrades the CLI before `fugaro update` cannot launch until the update runs.
    - The launch tests share one seam: `serveTickets` in `cloud_test.go` stubs `launchAskTicket`, and
      `main_test.go` stubs it as well. The fake route goes there (CL2a). By grep, these test files break beyond the
      seam:
      - the ticket-ask pins `launch_identity_test.go`, `launch_identity_e2e_test.go`, `launch_budget_test.go`,
        `orchestrator_serve_resume_test.go` and `pause_end_to_end_test.go` (CL2b);
      - none other by grep. `credentialsServiceLaunchEnv` stays, because it has callers beyond the launch:
        `launch_batch.go`, `launch_identity.go` and two in `run.go`. `docs_check96_test.go` and other test files pin
        it. CL3 removes only its use on the Cloud Run launch path.

      The env-reading tests keep passing: until I-launch, the fake route builds the env with the CLI's own builders,
      and from I-launch on, with the service's `LaunchEnvFor`.
      `launch_batch_test.go` is Batch's and does not change.
    - `fugaroLauncher` keeps every permission, because the CLI still uses them:
      - `run.jobs.get`: `JobImage` in `projectJobMissingRefusal`, and `deployedCatalogEntry`;
      - `run.jobs.list`: listing for `watch` and `runs ls`, and doctor;
      - executions `get` and `list`: `watch` and `logs`;
      - `run.executions.cancel`: D4604.

## UNVERIFIED

- **U1.** Cloud Run's `jobs.run` with env overrides needs no `iam.serviceAccounts.actAs` on the job's account for the
  caller. Settled by Check 1451 (owner). If the check finds that it does, the fallback is a TF1 binding of
  `roles/iam.serviceAccountUser` for the service's account on the `fugaro-profile-job` account, and nothing wider.
- **U2.** How long a new job-level binding takes to propagate. Settled by Check 1451's first launch after an update
  that adds a job.
- **U3.** The service can tell from what it holds whether it serves a profile's provider keys. Today the CLI reads
  this from local config: `infra.CredentialsServiceServesProfile`. Settled by SV2's reading. If it cannot, the marker
  joins the request (R-launch-fields).
- **U4.** Closed: the request carries `attempt` (M2), so no attempt is looked up by run id.
- **U5.** The mobile app has no launch path. Settled by a read of `internal/credsvc/mobile_server.go` and `mobile/`.
- **U6.** Settled: v0.44.0 ships #6058's `gcloud` line, so UP1 stays.
