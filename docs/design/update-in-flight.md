# `fugaro update` while runs are in flight

Status: the owner's requirement of 2026-11-09 (an addendum to CLAUDE.md's HARD
RULE). `fugaro update` must be safe while runs are in flight, always, and a test
must pin it. Until this document nothing stated it: the claim was believed, the
one place the code acted on it (`refuseRunsInFlight`, `internal/cli`) refused the
write instead, and a person who updated with a run in flight was told to wait.

The question this document answers, step by step: a run that **bootstrapped
under the previous release** and is still running when the update applies — what
can it observe, and what can it lose? Every row names the surface, the exposure
and the evidence. Anything not established from the repository is marked
**UNVERIFIED** and is never stated as fact.

## What a run holds, and what it re-reads

Two facts decide every row below, and both are read off the runner, not assumed.

**The bootstrap reads are memoized.** The project policy node and the deployed
rules generation are read once per run and never again: `policyRead` with its
`done` flag and `readPolicy` (`internal/runner/projectpolicy.go`) memoize
`projectpolicy.Read` (`internal/projectpolicy/read.go`), whose `RulesGeneration`
reads `config/limits/policyRules` (`projectpolicy.PathRulesMarker`). A marker or
a node that moves mid-run does not reach the run through this path.

**The budget inputs are re-read live.** `Session.readConfig`
(`internal/budget/session.go`) re-reads `config/limits`, `config/mode`,
`config/caps/*` and `config/kill/*` on every grant and every report
(`Session.tryGrant`, `Session.plan`, `internal/budget/lease.go`). The rules
themselves are never fetched by the run: the database evaluates whatever document
is deployed against each request, so a rules deploy reaches a running run's *next*
write.

A run's own writes are exactly the run-token locations of the generated rules:
the registry entry `agents/<slug>/<run>` and its heartbeat, the lifetime ledger
under `runs/<slug>/<run>/`, the day counters under `spend/<day>/…`, the
`byTier` split, and the outcome `outcomes/<day>/<slug>/<run>` at the end
(`Session.Start`, `Session.heartbeat`, `Session.Finish`,
`internal/budget/registry.go`; `Session.tryGrant`, `Session.plan`,
`Session.release`, `internal/budget/lease.go`). `TestRunTokenWritesSurviveThePolicyEdit`
(`internal/budget/rules/rules_test.go`) enumerates them against the generated
document, and it is exhaustive in the other direction too.

## One row per step

The steps are `initStages` (`internal/cli/init_stages.go`), in the order the
update door runs them, plus the steps `converge` takes before the first stage
plans — they change what that run's own applies carry, which is why they run
before the loop — and, before everything, the door's own lease and locks (the
first row below), then TN1's stop and D2215's rewrite, which run before anything
of this run reads or writes the installation. "Exposure" is what a run
bootstrapped under the previous release could observe or lose.

| Step | What it changes | Exposure for a run in flight | Verdict | Evidence |
| --- | --- | --- | --- | --- |
| the update lease and the workdir locks — a second update is refused, `--wait` waits (UP1a, UP1b, UL1; D3465, D3478, D4095) | The door's first act, in `lockTheDoor` before the managed stop, before any stage and before anything of this run prepares a workdir: it takes `fugaro/leases/update` in the state bucket (a create-if-absent write, renewed every minute and expired five minutes after its last renewal on the *waiter's* own clock, never by the holder's timestamps) and, on this machine, one `flock` per Terraform root in sorted order. Another update holding the lease is refused at once in one line naming the holder and `--wait`, unless its `updated` is more than five minutes behind the response's `Date` (the server's clock, R4), which takes it over by generation; with `--wait` the run waits as before — a liveness line a minute, naming the holder's host and pid — capped at thirty minutes and then refused in one line. Another update holding a workdir lock is refused. The lease is a cloud write, and the only one a run that finds nothing to do makes (NU3). A coding agent's session takes it only under the managed gate, `--print-vars` takes none, and a project with no state bucket has none to take. Every other converging door (`apply` with a step off the lease-free list, a write's publish that owes one, the repository door) takes it too and is refused at once, never waiting; a publish-only run takes none and says an update is running (UL2, R14, R22) | None. The lease is a metadata object in the state bucket, which no job, build or run account may write, and the locks are files on this machine's own disk: neither is anything a run in flight holds, reads or is served by. A run that finds the lease lost under it finishes the command in hand, starts nothing new and writes no fingerprint, so it never speaks for a project another update now owns — and the waiter this row is about changes nothing at all until it holds the lease | Safe | `holdUpdateLease`, `lockRoots`, `leaseHeld`, `releaseUpdateLease`, `internal/cli/init.go`; `AcquireUpdateLease`, `DefaultUpdateLeaseWait`, `UpdateLeaseObject`, `internal/infra/updatelease.go`; `infra.LockRoots`, `internal/infra/workdirlock.go`; `TestSecondUpdateFailsFast`, `TestWaitFlagWaits`, `TestDeadLeaseExpiresWithoutWaiting`, `TestSecondUpdateWaitsThenSkips`, `TestOtherMachineWaitsOnLease`, `TestWaitCappedRefuses`, `TestLostLeaseStopsAtStageBoundary`, `TestSkewedClockKeepsLiveLease`, `TestOtherCommandsStillRefuse`, `TestUpdateLeaseUnderTheManagedGate`, `internal/cli/update_lock_test.go`; `TestTwoRootsLockApart`, `TestOldBinaryStillFenced`, `internal/infra/workdirlock_test.go` |
| the stage graph (UP3; D3475) | Every stage declares what it needs (`initflow`'s `order`), and the loop runs every ready stage together: a stage's line prints when the stage ends, a TTY draws the running ones with their elapsed time, and `--json`/`--events` keep one result per stage, settled in the canonical order whatever the schedule underneath did. This door runs the wave one stage at a time (`Options.SharedState`, because the engine, its workdir and its writer are one per run and not re-entrant), so the graph buys it the order and the account today; what it does add is concurrency inside a stage (the four catalog builds at once) and the one edge `imagesStage.RunsBefore` wires — on a run whose installation root its fingerprint already covers, the images stage submits its builds before that root is looked at | None. Neither the order nor the overlap is a write to anything a run holds; the stages that can reach one are the rows below, and each is judged there. The one edge reorders this run's own two steps and nothing else | Safe | `order`, `Gating`, `Needs`, `internal/initflow/stage.go`; `loop.converge`, `ready`, `sortWave`, `internal/initflow/loop.go`; `Options.SharedState`, `internal/cli/init_stages.go`; `imagesStage.RunsBefore`, `internal/cli/init_images.go`; `TestIndependentStagesOverlap`, `TestNeededStageWaits`, `TestLinesPrintOnEnd`, `internal/initflow/graph_test.go`; `TestImagesSubmitFirst`, `internal/cli/update_parallel_test.go` |
| the managed stop (TN1, T3) | The head of `converge`, before the catalog guard and before any stage: the managed read is made once for the whole run (`readUpdateGate`, memoized on `initRun.gateRead`) and a project it answers is **not managed** ends the run through `managedRequired`, in the one command that flags it (`fugaro managed flag` at their own terminal). It is reached by `update` always and by `setup` only where this machine already has an installation (`convergesAnInstallation`): a first `setup` registers the project and marks it itself. The read's **failure** is not an answer (D2218): it warns in one line and the run goes on down the path an unmanaged project took before this stop existed, and the managed gate is never opened by it | None. It is a refusal and nothing else: it is made before the first cloud write and before the local config is rewritten, so an unmanaged installation is left byte for byte as it was. **With runs in flight it asks none of them to finish and touches nothing they hold** — it reaches no resource a run owns, and it is the one step that ends the run rather than changing anything | Safe | `requireManagedInstallation`, `convergesAnInstallation`, `internal/cli/update_selfflag.go`; `readUpdateGate`, `internal/cli/update_managed.go`; `TestUpdateRefusesUnmanaged`, `TestSetupExistingUnmanagedRefuses`, `TestUpdateManagedReadFailsWarns`, `TestUpdateConvergesAfterFlag`, `internal/cli/update_selfflag_test.go`; `TestUpdateLeavesARunInFlightRunning`, `internal/cli/update_in_flight_test.go` |
| an explicit `--budget` (D2215, R6, R7; T3) | The same head, right after the stop: on a managed installation whose recorded amount is not the one the flags state, the creation fact is rewritten through `managed.RewriteBudget` before the first stage plans, so this run's own apply carries the new figure to the alert; the currency defaults to the one the record holds (R6), the old and the new amounts are printed in one line, and no `--budget` writes nothing at all (D2215). A rewrite the agent-session or run-process fence refuses ends the run and never applies the explicit amount anyway | The figure is a command's own read — `managedBudgetGate` reads the creation fact per command, the same re-read the creation-fact row below names — so a command of a run in flight reads the new amount at its next gate. Nothing of the run is rewritten: the recorded amount is the project's alert figure, while a run's caps and its mode come from the policy node and the database, which this step does not touch. No run is asked to finish first | Safe | `settleExplicitBudget`, `internal/cli/update_selfflag.go`; `managed.RewriteBudget`, `internal/infra/managed/marker.go`; `TestUpdateExplicitBudgetRewrites`, `TestUpdateRewriteKeepsRecordedCurrency`, `TestUpdateKeepsARecordedAmountWithoutBudget`, `TestUpdateRewriteRefusalEndsTheRun`, `internal/cli/update_selfflag_test.go` |
| image catalog guard | Reads the owner's local config's `image_catalog` before anything else the run does, and judges every entry through the catalog's own reader — `catalogUnfetchable` and `catalog.Resolve`, the two `fugaro image build` resolves an entry through: the entry's repository at its pinned ref, and the definition's own refusals. The one entry whose fix is unambiguous — a `source.branch` the repository no longer has, whose file the default branch has — is fixed in the file with one `yamledit` splice, the file backed up first and the value that went named in the line; every other finding is one line naming the key to edit | None. The file is this machine's and no run reads it: the catalog reaches a run through the published node and the image its own execution already holds. Its only cloud reads are the entry's repository, through the same read-only credential seam the catalog build reads a Dockerfile with, and the published policy node that seam resolves the secret against — no write, no plan, no apply, no bucket, no job — and a read it cannot make is one warning line and never the run's failure | Safe | `guardCatalogEntries`, `internal/cli/update_catalog_guard.go`; `TestUpdateCatalogGuardRemovesAStalePin`, `TestUpdateCatalogGuardIsSilentOnACleanCatalog`, `TestUpdateConvergesWithACatalog`, `internal/cli/update_catalog_guard_test.go` |
| default profiles | Writes `standard`, the default job profile that serves every forge, into a local config that enrols a repository and has none, before the first stage plans, so that the installation stage deploys its job in this same update (S5, R1; job-model P4), and takes out of the local config a `standard-<provider>` profile no workflow of the project names, read from each enrolled repository's default branch (one an unread repository may name is kept, with one line naming it; `removeUnnamedForgeDefaults`); a config that can no longer compose the job of one of those profiles — the last GitHub repository moved to Bitbucket, or a repository on a second App added — is planned from the installation's own record of that job instead, which the plan then leaves alone (`installSpec`, `infra.CarriedProjectJobs`); the same step writes the workflow-to-catalog-entry mapping the profile-job launcher reads (IM7) and, only where every piece D3604 sequences before the switch is recorded — launcher-does-not-mint, secrets-brokering's switch, the App key served by the service (#907) with KS16, and model-credentials-routing release 2 — and every mapped entry's image is built, keeps it, else withdraws the whole map so launches stay on the per-account jobs (J4, `jobModelSwitch`) | None for a running run, which keeps the execution and the job it started on. The mapping reaches a run only at a launch, so the paused run the orchestrator resumes reads the published node and targets the profile jobs the switch kept — the reach the note names (J4) — while a map the gate withdrew leaves launches on the per-account jobs. The profile itself reaches a run through the policy stage's node and the shared job the installation stage deploys, both this run's own writes (the rows below). The carry changes no job either: it puts back the job the installation already holds, whole, so the plan proposes no change to it | Safe, named in the line | `createDefaultProfiles`, `jobModelSwitch`, `installSpec`, `internal/cli/init_policy_migrate.go`, `internal/cli/update_job_model.go`, `CarriedProjectJobs`, `internal/infra/tfvars.go` |
| preflight | Reads the environment and the local config; no cloud write | None | Safe | `preflightStage` |
| the config pin (M5; R6, R19, R21, R27) | At its plan, after the lease and before any stage, the update reads the project layer and the project config once, refuses a key changed here and in the bucket (naming `fugaro config pull`), records both generations on the lease object's metadata by a patch that never moves the object's generation (`Pin`), and names them in its summary; with no lease it names them only. Its own mid-run publishes of the project config are conditional on the pinned generation and move the pin forward; one that meets a moved bucket writes nothing and leaves `policy` owed. The layer stage, the retired-keys rewrite and the policy step apply the pinned bytes and never read the bucket again; the policy step publishes the project config only at the pinned generation | None. Both documents live in the runs bucket's `fugaro/` prefix and the lease in the state bucket, which no job, build or run account may write; no run in flight reads either, and a run's own records, ledger and counters are not touched | Safe | `pinConfig`, `configPin`, `internal/cli/update_pin.go`; `UpdateLease.Pin`, `internal/infra/updatelease.go`; `TestUpdatePinsBothGenerations`, `TestMidRunPublishOnAMovedBucketWritesNothing`, `internal/cli/update_pin_test.go`; `TestPublishDuringUpdateChangesNothingItApplies`, `internal/cli/update_pin_stages_test.go` |
| the fingerprinted skip (NU1–NU3; D3464, D3477) | The installation root, before `init` and before the plan: the run renders its tfvars, hashes them together with the root's embedded module tree, this release and the Terraform binary's version, and when that equals the record at `fugaro/installation/fingerprint.json` in the state bucket — under 24 hours old by the object's own server time, and naming the state generation it was written with, so an apply by anything else voids it — it initialises nothing, plans nothing and serves that plan's outputs out of the record. A record is written only after a clean apply or an empty plan, never on `--plan-only`, an apply refused or stopped, or a run that left a change for a later update, and only by a run that still holds the update lease. The repository root is not covered yet and is still planned each run (NU3's own finding, F8) | None. A skipped root writes nothing at all — no plan, no apply, and not even the record when it already matches — so a run in flight observes exactly the installation it left | Safe | `rootUnchanged`, `rootFingerprint`, `settleRootFingerprint`, `internal/cli/init.go`; `ComputeFingerprint`, `FingerprintStore`, `internal/infra/fingerprint.go`, `fingerprint_store.go`; `TestSecondRunSkipsEveryRoot`, `TestSkippedRootServesCachedOutputs`, `TestStaleFingerprintPlans`, `TestPlanOnlyWritesNoFingerprint`, `TestDeferredChangeWritesNoFingerprint`, `TestAgentSessionWritesNoFingerprint`, `TestInstallationRootPlannedOnce`, `TestInstallationRootReplanNamesInput`, `internal/cli/update_fingerprint_test.go`; `TestUpdateTwiceSecondTouchesNothing`, `internal/cli/update_noop_e2e_test.go` |
| installation | Terraform root `installation`: the GCS bucket, the Artifact Registry, the credential containers, the history/coordinator/catalog-check jobs, the shared project jobs, the credentials service's own block (its image is moved by the credentials-service row below), and — for an installation whose tfvars carry an `orchestrator` block, which the credentials-service stage writes the first time an update finds the installation able to carry one (a credentials service and a recorded Firebase backend; `ensureOrchestratorBlock`, `internal/cli/update_orchestrator.go`) and every later update carries forward rather than planning it away (`internal/infra/tfvars.go`'s `CarriedOrchestrator`) — the resident orchestrator's own service account and section 4.3's bindings (`modules/installation/orchestrator.tf`; mobile plan task P5.1b) | A create or an update, never a replace: `google_storage_bucket.runs`, the registries and the secret containers carry `prevent_destroy` (`deploy/terraform/gcp/modules/installation/bucket.tf`, `registry.tf`, `secrets.tf`, `credentials.tf`). A job whose *name* would change is ForceNew and is destroyed — see the job row below. The orchestrator's block is creates in a step that already runs, and one revision: the account, its bindings, the pairing container, the service and the tick are new, and the one existing resource that changes is the credentials service, whose new revision names the daemon's account in the orchestrator class (`FUGARO_ORCHESTRATOR_ACCOUNTS`) and drains the one a run started on exactly as an image move does — a call between the two revisions is served by either, and both read the same bundle and node. The same apply creates one binding per operator on the new account (`fugaro_orchestrator_token_creator`), which touches nothing a run holds. An installation that cannot carry the block (no credentials service, no recorded Firebase backend, a development build) plans none and the update says so in one line. Nothing the account holds is anything a run in flight uses, the update names the revision in its in-flight lines (`resident orchestrator: …`), and it waits for no run | Safe, with the job-name caveat | `newInstallationStage`, `deploy/terraform/gcp/roots/installation/main.tf`, `deploy/terraform/gcp/modules/installation/orchestrator.tf` |
| installation, licence renewal (part of the row above) | The renewal job, its service account, the Cloud Scheduler trigger and the empty container the renewal secret is written into, created by the same root under the coordinator's own condition (`local.deploy_coordinator`, `modules/installation/licence.tf`) | A create, once: none of the four names changes after the first apply, the container is created EMPTY and carries `prevent_destroy` (D524 — the core never reads a key), and no run names, reads or writes the job, the account, the schedule or the container. A run's records, ledger and counters are untouched by all four | Safe | `licenceJob`, `internal/cli/update_licence.go`, `deploy/terraform/gcp/modules/installation/licence.tf` |
| installation, the implicit review job (piece 1 of `docs/review-job/spec.md`) | One review-only job per (provider, account) for a project that declares no profile (`ImplicitReviewJobName`), with its own service account and the row the credentials service admits a review caller by. It is composed by the run that finds the `credentials_service` block in the installation's tfvars (`specReviewJobsOfTheService`), so an installation at the previous version — the block deployed by the release behind, no review job beside it — gets the job from ONE `fugaro update`; a config that can no longer compose it keeps the job the record holds (`CarriedProjectReviewJobs`) | None: a create beside the jobs the run's own execution runs on, never a replace of one — a job's template reaches the next execution, and a run in flight holds its own execution's. The next update hands terraform the same entry with two members moved and no others: the base image, because the installation stage composes this root before the images stage pins this release's, and `FUGARO_CREDENTIALS_SERVICE_URL`, because the address the run that deployed the service records reaches a shared job on the apply after that one (`internal/infra/projectjobs.go`); the update after that hands it back byte for byte. The job's name, its service account and its class never move, which is what a destroy would need | Safe | `implicitReviewVariant`, `internal/infra/projectjobs.go`; `specReviewJobsOfTheService`, `internal/cli/init_stages.go`; `CarriedProjectReviewJobs`, `internal/infra/tfvars.go`; `TestUpdateAddsTheImplicitReviewJobAndLeavesARunInFlightRunning`, `internal/cli/update_review_job_test.go` |
| Firebase | The Realtime Database instance, the web API key, the token-signing service account | The run reaches the database with an ID token exchanged from a custom token minted by its own launcher: `token.Exchange`, `internal/budget/token/exchange.go`; the database identity is not an IAM identity (`deploy/terraform/gcp/modules/firebase/iam.tf`). A re-apply of the instance's own fields does not invalidate it | Safe | `newFirebaseStage`, `deploy/terraform/gcp/modules/firebase/firebase.tf` |
| the catalog build lease (UP2; D3465) | Before an entry this run rebuilds is submitted, the run takes `fugaro/leases/catalog/<entry>` in the state bucket with a create-if-absent write, names the Cloud Build in it once the submission is out, and releases it only after that build has ended — never while it runs, so a run that dies leaves the lease for the next machine to wait out or take over. A lease another update holds is waited on: one line naming that entry and its build, said again while it waits, and the wait ends on the entry's own build record landing, so this run submits nothing once that machine's build lands and leaves the entry to it; it takes the lease over only when that build failed or the lease outlived it. The lease lives where no job, build or catalog-check account can write one | None. The lease is a write by this run and to nothing a run in flight holds: a run's own execution holds its image already, and the entry's record reaches the *next* execution. The machine this run waits on is another update's, and no execution is touched by either | Safe | `rebuildCatalogEntry`, `waitForCatalogHolder`, `catalogLeases`, `internal/cli/init_images_catalog.go`; `TakeLease`, `TakeOverLease`, `NameBuild`, `ReleaseLease`, `LeaseKey`, `LeaseWait`, `internal/imagecheck/lease.go`; `TestTwoUpdatersBuildOnce`, `TestEagerEntryWaitsOnHolder`, `TestFailedHolderBuildTakenOver`, `TestAnotherUpdatesBuildIsReported`, `internal/cli/update_catalog_lease_test.go`; `TestTakeoverByGeneration`, `TestReleaseKeepsATakenLease`, `TestExpiryFromCreation`, `internal/imagecheck/lease_test.go` |
| images | Reads every enrolled repository's default branch for the base kinds its workflows name, pins `base_images.<kind>` by digest as their union, mirrors the history image whenever the installation records its database, so the coordinator runs this release's from the next tick after the copy (moved before the installation's first apply, which takes the App key off that job, so no tick runs a release behind without it); never patches a job | A run's own execution already holds its image, and nothing this step writes is anything a run holds: the pin reaches the *next* execution | Safe | `imagesStage`, `internal/cli/init_images.go` |
| catalog-images | Rebuilds the catalog entries whose recorded build was built FROM an older release base (naming each entry's own building repository, with no "here" split). It runs last, after the credentials service is on this release: the build's credential step calls that service, and one a release behind cannot read the node this release published | The rebuild reaches the *next* execution, never one a run holds | Safe | `catalogImagesStage`, `internal/cli/init_images_catalog.go` |
| installation, second apply | The history job and the catalog check job, which only the images stage makes deployable; on a version change the first apply usually carries the scheduled and profile jobs already, verified pin and all (D4443) | Same as the first apply | Safe | `newInstallation2Stage` |
| secrets | Secret containers and their IAM; no version is written | A job's mounts read `version = "latest"`, so a new version reaches the *next* execution (`docs/bitbucket-workspace-token/reconciliation.md`, F3) | Safe | `newSecretsStage`, `deploy/terraform/gcp/modules/repo/secrets.tf` |
| plugin | The Claude Code install on this machine; the plugin pin an older release left is no longer written here (it is a notice the run prints, `repo_notices.go`) | None: no run reads either | Safe | `newPluginStage`, `internal/cli/init_plugin_stage.go` |
| repository | Terraform root `repo` for the checkout's repository: the workflow jobs, the job service accounts, the mounts, the check job. Since KS13 the model mounts of a repository the credentials service serves come off the job this apply rewrites — Go takes them off the spec the root is planned from, where `credentials_service_serves` is (`infra.dropModelMounts`, R10), so the provider keys and the stage account's token go with the model key, and since KS14 the workflow module declares no model variable and no accessor on one — while a repository the service does not serve keeps every mount it has (R13) | A job whose name changes (a workflow added, removed or renamed in `fugaro.yaml`) is ForceNew: Terraform destroys the old job and creates a new one. Whether that reaches a *running* execution of the old job is a property of the platform, not of this repository — **UNVERIFIED**. The mounts the same apply takes off (KS13) reach no working run: an execution keeps the environment it started with, so the run that meets the rewritten job is the PAUSED one, which the orchestrator resumes by starting a new execution on it, its model keys coming from the service from then on (`model mounts: …`) | Needs care, guarded; the drop is named in the line (KS13, R10) | `newRepositoryStage`, `deploy/terraform/gcp/modules/repo/workflows.tf`, `deletion_protection` in `modules/workflow/job.tf`; `dropModelMounts`, `internal/infra/readiness.go`; `mountsDropReachesPausedRuns`, `internal/cli/update_in_flight.go` |
| repository, the git retirement (G21, D3904) | Before the repository root is planned, with the project-wide model copies' step, the update deletes a `bitbucket-token` or `github-app-key` container (project-wide, or a repository's own) whose newest value is byte-equal to an entry the credentials service's bundle holds, and drops the bundle's `bitbucket-read-consumer` entry (D3903) as one new version. A project-wide container leaves through the same mark, state removal and delete as the other copies; a container no job names is deleted, one a deployed job names is kept and asked about again, and a read of the jobs that fails deletes nothing. A coding agent's session reads no bundle value and deletes nothing: it is told the one command | A working execution keeps the environment it started with and a job that names a container keeps it, so no run reads what is deleted; the run is served the credential by the service. The loader skips the read-consumer entry, so the new version serves every call as the one before. A container whose value differs from the bundle's, or the bundle lacks, is kept with a line naming the cause, so the delete never takes the last copy. Nothing a run holds is written | Safe, named in the line | `retireGitCopies`, `internal/cli/update_retire_copies.go`; `gitRetireOwed`, `internal/cli/update_in_flight.go`; `TestUpdateRetiresGitCopies`, `TestUpdateKeepsCopyAJobNames`, `TestUpdateRemovesReadConsumer`, `internal/cli/update_retire_git_test.go` |
| rules | Generates this release's rules document and deploys it, then writes `config/limits/policyRules`, `…/credsRules`, `…/orchestratorRules` | The generator may only **add**: `TestRulesPreexistingPathsUnchanged` diffs the frozen generation-3 document and fails on any pre-existing rule that changed, and `TestRunTokenWritesSurviveThePolicyEdit` fails when any run-writable location loses its grant. A rule that only adds a deny for a path the old runner never writes is therefore compatible by construction | Safe | `newRulesStage`, `internal/cli/init_rules_stage.go`; `infra.DB.Plan`/`Apply`, `internal/infra/firebasedb.go`; `rules.Generate`, `internal/budget/rules/rules.go` |
| model-prices | Rewrites this machine's local config file in place — through `internal/yamledit`, keeping every value, though a comment written on a renamed key goes with it — where it still writes the old cache-price key names (`cache_read`, `cache_write_5m`, `cache_write_1h`) rather than the `_mult` names this release documents, and before the policy stage as SA4.2 places it: the rename is applied to the config the run holds, so the node that stage publishes is published from the renamed copy (the node is the same either way — the row below has why) | None. The file is this machine's and no run reads it: the prices reach a run through the policy node (the row below), and that node carries the folded multiplier whichever of the names the file wrote (SA4.1), so the rename moves no figure a run pays. A file shape the splice refuses is a warning that leaves the keys as they are — the old names keep their meaning — and never a stopped update | Safe | `newModelPricesStage`, `internal/cli/update_model_prices.go`; `localcfg.LegacyCacheKeys` |
| engines-move (engines-one-home T3, D5092) | Moves `defaults.engines` and `defaults.engine` out of this machine's repos file into the local config's `engines` and `engine`, before the policy stage, which then publishes them; the layer stage publishes the repos file without them. A coding agent's session moves nothing | None. A run resolved its engine at bootstrap from the node and its layer travels with its task, so the move and the publish change nothing it holds. A pick that starts to apply is named in one line and reaches the next run of each repository | Safe | `newEnginesMoveStage`, `internal/cli/update_engines_move.go`; `TestUpdateMovesReposFileEngines`, `internal/cli/update_engines_move_test.go`; `TestUpdateLeavesARunInFlightRunning`, `internal/cli/update_in_flight_test.go` |
| policy | Migrates and/or publishes `config/policy/shared` in place, from the local config, under the ETag it read | The node is memoized once by the runner, so a non-cascade run keeps the ceiling it bootstrapped with. A **cascade** call does re-read it: the credentials service reads the policy per call (`internal/credsvc/cascade.go`, `bitbucketproxy.go`), so a run of a cascade project is held to the node from its next call. A migration preserves the values it carries, so a plain upgrade changes no run's ceiling; a config the operator changed is the operator's own publish | Safe by intent, named in the line | `newPolicyMigrateStage`, `internal/cli/init_policy_migrate.go`; `policyRead`, `internal/runner/projectpolicy.go` |
| policy, the member's switch for the personal half of the workspace's credentials (R11, R9, D2972) | The same stage publishes `personal_workspace_tokens` at the node's top level from the member's own config — the row `init_policy_publish.go` writes, compared through `localcfg.PersonalWorkspaceTokensEffective`'s keep rule, so a machine whose file states nothing publishes no such member and cannot turn the switch off for a teammate | The member's PUBLISHED policy is what the workspace's service reads, per call (`docs/workspace-credentials/contract-person.md`), so a member whose switch this publish turns off has every person's run of that project refused at the service's next call, which serves no shared entry in its place (R11, `contract-scope-person.md` §6). Nothing of the run is rewritten and no run is stopped | Safe, named in the line (R11) | `init_policy_publish.go`'s `personal_workspace_tokens` row; `personalSwitchTurnsOff`, `internal/cli/update_in_flight.go` |
| policy, the git copy (G14, D3904) | Before the publish, the policy stage copies the project's `bitbucket-token` and `github-app-key` and a Bitbucket repository's own token from their Secret Manager containers into the credentials service's bundle, as the owner's own update, and writes the token's `bitbucket_tokens` record into the local config. It is one new version of the bundle (`bundleAddVerified`) that adds the absent entries and never replaces one the bundle holds; the old version is then disabled. A session that is not the owner's own skips with one line | The bundle write touches no entry a run was served: the service reads `latest` through a 30-second cache, the new version carries every held entry byte for byte (the bundle wins), and a second update writes nothing. What it can change: a copied `github-app-key` or legacy `bitbucket-token` is read by kind with no node naming it, so a call refused for want of the key is served after the copy. And a Bitbucket repository's own token creates a `bitbucket_tokens` record that the same stage publishes (named in its own line): a typed record outranks the legacy token, so that repository's proxied calls take the repository's own token after the publish, mid-run. Nothing a run holds is written | Safe, named in the line | `gitCopyRead`, `gitCopyPlan.apply`, `internal/cli/update_git_copies.go`; `gitCopyOwed`, `internal/cli/update_in_flight.go`; `TestUpdateLeavesARunInFlightRunningThroughTheGitCopy`, `internal/cli/update_in_flight_test.go` |
| policy, the `bitbucket_tokens` half | The same stage publishes the typed Bitbucket tokens the local config records, each with the coverage it reaches and the identity the creds state store proved (R5, R12). A project naming no record derives no key at all, so an installation holding the legacy `bitbucket-token` alone converges with no step and no read of the store (R3) | A **proxied** call re-reads the node on every request it serves (`bitbucketproxy.go`: the selection is made from the node's coverage), so the first call after the publish may be served by a different token than the call before it — a record the operator added takes over a repository it covers, and one they narrowed stops serving it, which is their own records taking effect. A run of the release behind meets the key too and does not refuse it: its runner tolerates an unknown top-level key and falls back to its single `GET /user` identity (R5). Nothing of the run is rewritten, and no run is asked to finish first | Safe, named in the line | `buildProjectPolicy`, `policyConfigDrift`, `internal/cli/init_policy_publish.go`; `bitbucketTokenIdentities`, `internal/cli/project_cmd.go`; `tokensPublishReachesRuns`, `internal/cli/update_in_flight.go` |
| policy, the profile's provider and the per-forge defaults (job-model P4, F31) | A tail step after the converge takes `provider` out of every profile of `config/policy/shared` in place, with no version bump, and the `standard-<provider>` profiles the default-profiles row took out of the local config (`removeRetiredProfileKeys`, `projectpolicy.RemoveRetiredProfileKeys`, `projectpolicy.RemoveProfiles`) | A run already past bootstrap is untouched: the runner checks admission once, at bootstrap, and the credentials service, which re-reads the node's profiles on every call, still finds the profile of the job a run is on, because a `standard-<provider>` whose job has an execution running, or whose jobs cannot be read, is kept in both documents with one line and removed by a later update (`forgeDefaultBusy`); a run a 0.42.x launcher starts on such a job between that read and the node's write is refused at its next call, inside the window below. A run that **bootstraps** on a job image an earlier release built, or that a 0.42.x launcher starts, is refused at admission: that release's `Admits` matches a profile's provider to the repository's forge, and a profile with none matches no forge. The window ends for a job when this update's catalog rebuild (the catalog-images row) puts this release's runner in its image, and for a teammate when they upgrade. Nothing a run holds is rewritten | Needs care, accepted by the owner (2026-12-16) | `removeRetiredProfileKeys`, `removeUnnamedForgeDefaults`, `forgeDefaultBusy`, `internal/cli/update_profile_keys.go`; `TestReleaseN1ReaderAfterProviderRemoval`, `TestUpdateKeepsForgeDefaultWithARunOnItsJob`, `TestUpdateRemovesUnnamedForgeDefault`, `TestUpdateKeepsNamedForgeDefault`, `internal/cli/update_profile_keys_test.go` |
| credentials-service | Moves the installation's recorded credentials image onto this release's, then applies the installation root with it | The service reads the published node once per cascade and Bitbucket-proxied call and refuses a node its own binary does not understand, so this apply may not run before the policy stage's migration; it follows it in the stage immediately after, with nothing between the two, and it is an apply of tfvars alone — every image it needs was published by the images stage. What the order cannot reach is the release behind's own service, which refuses the migrated node until this apply lands: the window is that one apply, and the binary that reads it was released. A run that replaces no service raises no node either: the policy stage holds its write at the version it found — a coding agent's session and a development build both replace nothing, and the image the move would pin is resolved **before** that write, so a resolve this run cannot make fails with the node exactly where it was | Safe by intent, named in the line: the policy clause names the cascade read, and this row's window is named when the same run raises the node's version and moves the service | `newCredentialsStage`, `moveCredentialsImage`, `credentialsMoveHeld`, `credentialsResolveBeforeRaise`, `internal/cli/init_stages.go`; `credentialsWindowOpens`, `internal/cli/update_in_flight.go` |
| image-map-retire | Removes the legacy `image_map` member from `config/policy/shared` — one conditional write under the ETag it read — once the node carries `repo_images` and the credentials service that read the old member is this release's (U1c of [docs/image-map-by-provider](../image-map-by-provider/implementation-plan.md), D3376 as amended) | None. `repo_images` wins while both members are on the node (R2), so the document says the same thing before and after the write, and the member is one no reader of this release reads at all: the credentials service reads the map through `EffectiveRepoImages`, and a run reads the node once at bootstrap | Safe | `newImageMapRetireStage`, `repo_images_retire.go`; `TestRetireImageMapAfterCredentialsService`, `internal/cli/repo_images_retire_test.go` |
| effort-publish | Puts the local config's craft efforts and output limits, and an engine it states with efforts alone that the node lacks, on `config/policy/shared` — a patch of `crafts` and `engines` under the ETag it read, never a second run of the policy stage — after the catalog rebuild and the credentials service, and only when neither a catalog image nor the service predates this release (D4644); otherwise they stay in the local config with one line; a raised effort or limit with no terminal is cut the same way | None. A run reads the node once at bootstrap, and each is a field an older reader refuses, which is why the write waits for every reader to be current | Safe | `newEffortPublishStage`, `update_effort_publish_stage.go`; `TestEffortPublishedAfterCredentialsStage`, `TestUpdateHoldsEffortWhileAnImageIsOld`, `update_effort_migrate_test.go` |
| layer, the level efforts (craft-effort T7, D4643) | Moves `defaults.agent.levels.lN.effort` out of the local layer file and the published layer into the local config's `crafts.<craft>.effort`, one line each, as one publish of the layer | None. A run's layer travels with its task, and a level effort is ignored by this release's runner | Safe | `migrateLevelEffort`, `update_effort_migrate.go`; `TestUpdateMovesLevelEffortToCrafts`, `TestUpdateConvergesFromLevelEffort` |
| reread | Reads the repository list again after the credentials service or the git copy moved, then runs the registered re-checks once, in order. It reads and writes only in-process memos, and writes nothing a run holds, refuses nothing and waits on no run. |
| version-stamp | Raises `config/policy/required_cli` to this release — one conditional write under the ETag it read, and the node is never lowered (D3260, D3262) — for a project whose database is this installation's and whose node names a release below this binary's, and only when that release is one the releases API answers for (D3267, D3269), or its latest page confirms (D4890). A lookup that fails is a warning and a Next item, exit 0 (D4891) | None. The node is what a binary read at START refuses itself on, so what a raise reaches is the next launch of every member of the project — which is the whole point of it — and a run already bootstrapped under the previous release reads it nowhere: no stage of a run in flight reads this node, nothing of its records, its ledger or its counters is touched, and its every write still lands. The one reader that is not a launch is the resident daemon, which reads it per tick and stops claiming rather than driving on (R7 of the spec, `orchestrator_run.go`): that is the fence working on the machine whose binary this same update moves, and it asks no run to finish first. The raise is also held where this run replaces no credentials service (a coding agent's session, a development build) and where the recorded service image is not this release's, so a node raised here never lands over a service that would refuse it | Safe | `newVersionStampStage`, `versionStampPlan.payload`, `versionStampPlan.write`, `internal/cli/update_version_stamp.go`; `TestUpdateLeavesARunInFlightRunning`, `internal/cli/update_in_flight_test.go`; `TestUpdateRaisesTheStampToItsRelease`, `internal/cli/update_version_stamp_test.go` |
| workspace-project | Terraform root `workspace`: the workspace's own project's two accounts and its one database grant, and — W3's stage, planned before the record it serves — the workspace's own credentials service, a **second** Cloud Run service on the images stage's image, told what it is by `FUGARO_WORKSPACE_MODE`, with one invoke grant per member job account the owner's config names (`deploy/terraform/gcp/roots/workspace`, `internal/creds.WorkspaceServiceName`). The image is this release's, resolved through the installation's remote repository exactly as the installation's own service pins it, and the address is read back from the root's `workspace_service_url` output in a second apply. A workspace whose Firebase is another project's deploys no service at all, and the skip's own sentence says why (R12) | A member's run calls the service at the address it started with, and this apply puts a new revision behind that same address: the old revision keeps serving until its calls drain while the new one takes them as they land, so a call may be served by either binary — both read the same bundle and the same workspace record. Both applies are of tfvars alone; every image they name was published by the images stage. A member the owner's config no longer names loses their invoke grant in this same apply, which is WS4's step of this note and not this row's. Nothing of the run is rewritten, and no run is asked to finish first | Safe by intent, named in the line (R11): the drain is a rolling replacement and not a stop, and a run bootstrapped under the previous release keeps the environment and the route it started with | `newWorkspaceProjectStage`, `serviceBlock`, `fillServiceURL`, `internal/cli/workspace_create.go`; `workspaceServiceRevisionStale`, `internal/cli/update_in_flight.go`; `deploy/terraform/gcp/roots/workspace` |
| workspace-project, the people the workspace's roster names (R11, R3, D2971) | The same stage renders the root's `var.people` from the workspace's roster node (`workspaceProjectStage.people`), one invoke grant on the workspace's own service per person, and the intake's own class list is rendered from the same node by the credentials-service stage (`renderIntakePeople`) — so both lists move together, one release behind the roster's own write | A person the roster no longer holds loses the invoke grant their run's calls are admitted by, so a run of theirs in flight is refused at that service's next call — R3's minute, which D3146 answers a removal with. Nothing of the run is rewritten and no run is stopped | Safe, named in the line (R11) | `workspaceProjectStage.people`, `internal/cli/workspace_create.go`; `renderIntakePeople`, `internal/cli/init_stages.go`; `rosterDropsAPerson`, `internal/cli/update_in_flight.go` |
| workspace | Migrates and/or publishes the workspace record `workspaces/<name>` and the credentials node `workspace_credentials/<name>` in the workspace's own database | No run reads the workspace record: it is the workspace owner's document (`docs/workspaces/spec.md`). A member's run makes no request for it at all. The **credentials node** is another matter: the workspace's own service re-reads it as it serves a call (R13, at most 60 seconds old), so a member the table this run publishes no longer declares, or a pool entry it no longer holds, stops being served at the service's next read of the node, with the refusal that names the workspace owner's `fugaro update` (R11, R19). A run in flight is not stopped and nothing of it is rewritten — its records, its ledger and its counters are untouched, and its every write still lands — and the reach is named in the line | Safe, named in the line | `newWorkspaceStage`, `workspaceDropsReach`, `internal/cli/update_workspace.go`; `internal/cli/update_in_flight.go` |
| lift (L8) | The migration of what a repository's own file declares into the project (D3305, D3306; [docs/repo-override-rulings](../repo-override-rulings/README.md)). It runs every registered planner over the repositories it could list and prints every line of every change — one line per repository whose runs change, each admit pattern it could not expand and each repository it could not read, whose lifted values are dropped and never moved (D3306) — and writes nothing until every line is on screen; then it writes three families, in this order: the edits into this machine's own layer file, which the Layer stage that runs next publishes; the recipes a repository's folder held, as objects in the project's recipe store; and each repository cap node above the project's ceiling, lowered in place (RC4, B18). A repository whose record `fugaro/lift/l8/<slug>.json` is in the runs bucket is not migrated again, and the record is written after the loop, only once the Layer stage's publish of that repository's edits has landed: a publish refused, skipped or blocked writes no record, and the next update migrates the repository again (D3305). `update --plan-only` runs the planners, prints the same lines and writes nothing, no record included | None for the layer and the store, and the run's own task is why: a run's layer and the copy of its recipe travel in that task, resolved once at bootstrap (the layer row below, and the recipe paragraph below), so what this stage writes reaches the launches after it. **The cap is the reach** (B18): `config/caps/repos/<slug>` is re-read live (`Session.readConfig`), so a run of a repository this step lowers is compared against the lower figure at its next lease, and a lease that refuses halts it. The record reaches no run: the launcher reads `lift.RecordPath` for the next launch and not for one in flight (D3308) | Safe, the cap named in the line | `liftLowersCaps`, `internal/cli/update_in_flight.go`; `TestLiftStageSaysFirst`, `TestLiftStageRecordsOnlyAfterThePublish`, `TestLiftStageMigratesOnce`, `TestLiftStageNamesUnlistedPatterns`, `TestLiftStagePlanOnlyWritesNothing`, `TestLiftStageLowersTheCapBehindTheGate`, `internal/cli/update_lift_test.go` |
| layer | Publishes the project layer object and seeds/re-seeds the local file | A run's layer travels with its task and is parsed at bootstrap (`resolveConfig`, `internal/runner/runner.go`); there is no mid-run re-read | Safe | `newLayerStage`, `internal/cli/init_layer_stage.go` |
| checkout | Every enrolled repository's default branch, for the derived-image refresh of each repository whose image is stale (a repository it cannot build from this machine gets its own line) and for the `jobConfigCopyNote` of each; the Claude Code plugin install on this machine. Nothing here has a working tree any more: the pin an older release left is a notice the run prints (`repo_notices.go`) | The job image is the execution's own, and nothing this step writes is anything a run holds. `fugaro image refresh` patches a job's container image in place and never starts an execution — the patch body drops the execution tokens (`TestApplyCheckJobDropsExecutionTokens`, `internal/infra/checkjob_test.go`) | Safe | `newCheckoutStage`, `internal/cli/init_checkout_upgrade.go`; `infra.PlanCheckJob`/`ApplyCheckJob`, `internal/infra/checkjob.go` |
| budget mode | Raises `config/mode` to `enforce` on a managed project, and records `config/modeSet = update` | The mode is re-read live (`Session.readConfig`), so a run that bootstrapped under `observe` is bounded by the caps from its next lease, and a lease the caps refuse halts it. The step already refuses to raise without the caps that would halt every run, and it says what it did | **The one step that can bound or halt a run in flight.** Recorded, not fixed: it is the operator's own caps taking effect | `raiseBudgetMode`, `internal/cli/update_budget_mode.go` |
| budget mode, the word this machine's own config still says | Rewrites this machine's local config in place where it still says `off` — a `yamledit` splice of that one value to `observe`, the file backed up first and both the value it now says and the file it replaced named in the line (AB8b, D3009) — before the first stage plans, beside the catalog guard and for the same reason: every stage of this run reads the config this run writes. The loader reads the word as the file writes it and lets the config load (`acceptedBudgetMode`, F22), so this step is where the word leaves — on the file, and on the config the run holds, because the converge writes the whole file again at its end — and a splice the editor refuses is one warning line naming the edit, never a stopped update | None. The file is this machine's and no run reads it: a run reads the published node (the row above) and its own task. A run that started with the budget off is the one thing the word reaches, and it is not this write that reaches it — that run has no session for the mode to bound, and the note about the runs in flight says so in one line (R5, below) | Safe | `rewriteLocalBudgetMode`, `internal/cli/update_budget_off.go`; `RemovedBudgetMode`, `acceptedBudgetMode`, `internal/localcfg`; `TestTheLocalConfigIsRewrittenInPlace`, `TestAnOffLocalConfigStillLoadsForTheMigration`, `internal/cli/update_budget_off_test.go` |
| the dead values a release behind left (a plugin pin, `budget.mode: off`) | Reads every enrolled repository's default branch — `.claude/settings.json` for the plugin pin and `fugaro.yaml` for the word that is not a budget mode any more — and prints one notice line per affected repository, naming the file and the exact edit (D3340). It writes no working tree: the diff offer and the line's removal a release behind made are gone, and the value is the repository's own change to make | None: the files are the repositories' own, no run reads either, and neither notice changes anything a run holds. A repository whose runs are refused until its `budget.mode` line is merged (D3022's cost) is refused at the launch, which is a run that has not started | Safe | `repoNotices`, `noticeRepoValues`, `internal/cli/repo_notices.go`; `TestPinNoticeFromDefaultBranch`, `TestBudgetOffNoticeFromDefaultBranch`, `internal/cli/repo_notices_test.go` |
| creation fact | Rewrites `fugaro/managed.json` in the runs bucket from version 3 to the version this release writes, which records the budget amount and no image build count (D1543) | A run in flight re-reads the fact per command, and the run is the release behind, whose reader refuses a version it does not know: its own apply keeps the typed confirmation instead of applying under the gate. Nothing of the run is rewritten, and no record, ledger or counter of it is touched | Safe, named in the line | `convergeMarkerVersion`, `internal/cli/update_marker_version.go`; `markerConverges`, `internal/cli/update_in_flight.go` |
| retire (`--retire`, `--allow-delete`, or a managed project's own retirement) | Removes addresses from Terraform's state and deletes orphaned resources, an orphaned job included | A job delete takes its executions with it. `--retire` is behind `--allow-delete`, the job's labels and `deletion_protection`; a **managed** project reaches the same flow with no flag at all (`retireManaged`, issue #1794), behind the managed gate's admission rather than a typed confirmation, and its API delete at the run's last step is the same one | Needs care, named in the line | `readRetirements`, `deleteOrphanedJob`, `retireManaged`, `internal/cli/init_retire.go` |
| retire, a repository's released model container (KS15, D3005, R7) | The repository stage's own retirement releases a model container whose newest value the credentials service's bundle already holds and that no job of the repository mounts any more (`CopiedModelSecrets`, `infra.RetireCopiedModelSecrets`), and the run's last step deletes it: `infra.RetireSplit` takes the container and its operator grants out of Terraform's state first — the container is a `for_each` over a variable, so no `.tf` file changes (F35) — and `retireDelete` then deletes the container through Secret Manager's API under the labels its state row carried, `deleteReleasedContainer` writing one line per deletion that names the container and never its value, because a deletion after a state removal passes no plan check. Discovery does not undo it: `extraSecrets` refuses to adopt a name in `CopiedModelSecrets`, and a deleted container is not listed at all | The class is exactly the containers no job mounts (`SecretDeleteLabels` asks it), so a working execution and a paused one are alike unread: neither has a mount to lose, and the key reaches a run from the service. A container delete is not a job delete and takes no execution with it. Nothing else is ever deleted, and an operator's update deletes nothing and says so: every other container stays under the ruling of 2026-11-06 | Needs care, named in the line (KS15, R7) | `RetireCopiedModelSecrets`, `RetireSplit`, `SecretDeleteLabels`, `internal/infra/retire.go`; `extraSecrets`, `internal/infra/discover.go`; `retireDelete`, `deleteReleasedContainer`, `retireManaged`, `internal/cli/init_retire.go`; `oldModelSecretsGo`, `internal/cli/update_in_flight.go`; `TestOnlyACopiedUnmountedModelContainerIsDeleted`, `TestAnOperatorsUpdateDeletesNothing`, `TestUpdateDeletesTheOldSecretsWithARunInFlight`, `internal/cli/update_delete_keys_test.go`; `TestDiscoveryDoesNotBringADeletedContainerBack`, `internal/infra/discover_test.go` |
| retire, a migrated repository's whole root (M2, D2303) | Reads the state object under a repository's own prefix and, where one is there, removes the addresses a shared job owns from Terraform's state, lifts the module's `prevent_destroy` on the registry in the workdir's copy for that one plan (a destroy plan: an ordinary one would create the jobs the repository no longer wants) and apply, and finishes the jobs no apply can delete through the Cloud Run API. It runs in every update the one command makes — a terminal, `--json`, `--non-interactive` and a coding agent's session alike (D3682, R8): the banner prints, nothing waits, and a plan beyond the retirement's own deletes is refused with one line | A job delete takes its executions with it, so the retirement waits while one runs on a job about to be deleted (`infra.InFlightJobs`), and the rest of its structural precondition is asked the same way: the profile admitted the repository (M6), the project's image for its shared jobs resolves (S10), the proxy is on for a Bitbucket repository (S6). Each missing fact is one line saying why and what retires it, and the update goes on — the repository keeps the jobs it has until a later update | Needs care, named in the line | `retireSharedRoot`, `rootRetireHolds`, `infra.RootRetirements`, `infra.LiftRegistryPreventDestroy`, `infra.InFlightJobs`, `internal/cli/init_retire.go`; `sharedRootRetires`, `internal/cli/update_in_flight.go`; `TestAgentUpdateRetiresTheRoot`, `TestJSONUpdateRetiresTheRoot`, `internal/cli/init_retire_agent_test.go` |
| retire, a job the configuration stops declaring (issue #3686; the job model's own jobs, J2b) | Takes the addresses of each instance it retires out of Terraform's state before the plan that would otherwise be refused — `modules/project` and `modules/profilejob` both hard-code the job's `deletion_protection`, so no apply can delete it — deletes the job itself through the Cloud Run API under the labels its own state row carries, and lets the apply that follows remove what the instance owned beside it: a project job's service account and its grants, whose addresses are the same plan's and are the only deletes it is allowed (`infra.RetireAllowDelete`). A profile job owns neither, so its own row is the whole of its state removal. The two families differ in three things only — the document key their names are declared under, the listing that finds them in the cloud, and the words a message calls one (`jobFamilies`) | A job delete takes its executions with it, so the job of a triple no profile, provider and account names any more, and the job of a (profile, catalog entry) no configuration declares any more, are deleted only where no execution is running on it (`infra.JobInFlight`), and the question is asked before the state removal. A project instance this run keeps — an execution still running, a delete that could not be read or made, a listing that could not be read at all — keeps running unmanaged: every row of it (job, service account, grants, and the root's orchestrator grant over it) leaves the state, which destroys nothing, and nothing is carried back into the document, so no plan can destroy what the run in flight reaches through; a removal that fails stops the update before anything is applied. The credentials service keeps its table rows, and no fingerprint is written, so the NEXT update finds the job in the cloud by its labels (the sweep runs on every update) and deletes it once no run is on it, then the job's own service account (only one with a project job's name, display name and no other job running as it); a listing that cannot be read drops no row. A managed agent session removes the rows from the state the same way, deletes nothing, and names what it left. A profile job a run is on is still written back into the document (`carryKeptProfileJobs`, `infra.CarriedProjectJobNames`), because its module stays declared. A plan that still carries a delete of one — an init, a `--plan-only` — is refused by `infra.RefuseProjectJobDeletes`, whose hint names both families | Needs care, named in the line | `retireProjectJobs`, `deleteRetiredJobs`, `internal/cli/update_retire_jobs.go`; `infra.ProjectJobRetirements`, `infra.DeclaredProjectJobs`, `infra.ProfileJobAxis`, `infra.LiveProjectJobs`, `infra.LiveProfileJobs`, `infra.ProfileJobAddress`, `infra.JobInFlight`, `infra.RetireAllowDelete`, `internal/infra/retirejobs.go`; `infra.CarriedProjectJobNames`, `infra.ProfileJobsKey`, `internal/infra/tfvars.go`; `infra.RefuseProjectJobDeletes`, `internal/infra/projectjobs.go`; `projectJobRetires`, `internal/cli/update_in_flight.go`; `TestUpdateRetiresOldJobs`, `TestRetireSkipsJobInFlight`, `TestUpdateRetiresAProfileJobTheConfigStoppedDeclaring`, `TestUpdateKeepsAProfileJobARunIsInFlightOn`, `TestUpdateRetiresAnOrphanedProfileJob`, `TestUpdateKeepsAProfileJobWhoseEntryThePolicyStoppedNaming`, `internal/cli/update_retire_jobs_test.go`; `TestProfileJobRetirementsNameThePairTheDocumentDropped`, `internal/infra/profilejobs_test.go` |
| workflow secrets into the grammar (D3325, IS5 of [docs/secrets-brokering/image-secrets/implementation-plan.md](../secrets-brokering/image-secrets/implementation-plan.md)) | Reads each workflow secret's project copy — `gcp.ProjectSecretID`, the only copy a run reads under D2313 — and writes its newest **enabled** version into the `fugaro_p_<name>` container as the operator (`copyWorkflowSecretsToGrammar`). The container is created with exactly the labels of a project-shared container the intake writes, the `fugaro_workflow_secret` marker and the `fugaro_created_by` annotation naming its maker, so the intake's own write path accepts it afterwards (`intake.AcceptsWorkflowWrite`). A name whose `fugaro_p_` container already holds an enabled version gets no version — a `fugaro secrets set` since is newer — one whose container is another writer's, or of a shape the intake does not write, is skipped with the fix (`fugaro secrets shared rm`), and an operator with no read on the project copy is stopped in one line naming the project's Owner, with the converge going on. The names it copied are recorded in `creds/projectsecrets`, each seeded from the operator's own `workflow_secrets` `allow_data_to` and only when the record holds no entry for the name (never widened, F22, F23, G8), so IS6 drops only those. The per-repository record `creds/workflowsecrets/<slug>` is left exactly as it is, for version 1, and no value is ever read back | None. A run of the release behind mounts the project copy and fetches through the version-1 record, and the step rewrites neither: what it makes is a second container, read by a fetch from a run launched after this one. The record is a node under `creds/`, which the rules deny every run identity (O1, D136), and the copy keeps a name it could not move out of the record, so IS6 leaves that name's mount, grants and project copy alone until the next update. A run's records, its ledger and its counters are untouched, every write it makes still lands, and no run is asked to finish first | Safe | `copyWorkflowSecretsToGrammar`, `copyOneWorkflowSecret`, `recordCopiedWorkflowSecrets`, `internal/cli/update_workflowsecrets.go`; `TestUpdateLeavesARunInFlightRunning`, `internal/cli/update_in_flight_test.go` |
| the run summaries (D2966) | Creates, for each of a repository's runs of the last 90 days whose own `result.json` is there, that run's summary — `runs/<slug>/<run>/summary.json`, the projection of the run's task and record a `runs ls` row is built from — through `runstore.CreateSummary`, which writes only when the run has none — so the walk creates absent objects and rewrites nothing, on the runs of an installation that predates the summary, and a second update writes nothing. A run whose record is not there yet (one that never started, and one in flight before its first write) gets none | None, and it takes no line of the note's own: the summary is a hint a reader falls back from and never waits for (`runs ls` reads it in place of the run's task and record, and reads those three objects where it is absent, corrupt, or names another run), the walk finds the runs that already hold a summary in one listing of the repository and reads only the runs missing one — a converged installation opens no run at all — and writes none of the objects it reads, and a run in flight is skipped rather than waited for — its record still says `running`, so the walk leaves it where it is and the run writes its own summary at its next stage end. Every summary it creates is byte for byte the projection that run's own job would have written, so a row moves for no run | Safe | `backfillRunSummary`, `backfillRunSummariesIn`, `internal/cli/update_summary.go`; `CreateSummary`, `internal/runstore/summary.go`; `TestUpdateBackfillsRunSummaries`, `TestUpdateSummaryIdempotent`, `TestUpdateSummaryQuietWhenNothing`, `TestUpdateSummaryLeavesRunInFlight`, `TestUpdateSummaryConvergedHistoryReadsNoRun`, `internal/cli/update_summary_test.go` |
| compute, the grants an opt-out takes off (BR21, R16, D3111) | The compute root applied with `skip_batch_grants` on — BR5's input, `infra.ComputeSpec.SkipBatchGrants`, and the module's own `local.batch_grant_accounts` (`modules/compute/iam.tf`): the credentials service's two link bindings and the shared project job accounts' Batch role and the launchers' `actAs` on them come off, while the custom roles and everything else the provisioning made stay (a deleted role keeps its id for seven days, so withdrawing one would refuse the next opt-in inside that week). The door registers the stage for the fact's third state, `withdrawn`, as it does for `in` (`updatesComputeRoot`, C1) | A run in flight is what the step waits for: a Batch run the registry names, or one the runstore holds a launch record for and no record yet — a queued job, whose VM does not exist (U9) — makes it remove nothing and say the count in one line, and the next update takes the grants off (`computeStage.batchRunsInFlight`, `updateApply`). A run on Cloud Run holds nothing this root touches | Safe | R16, D3111; `TestUpdateRemovesTheGrantsAfterAnOptOut`, `TestTheRetiringUpdateWaitsForABatchRunInFlight`, `TestTheRetiringUpdateCountsAQueuedBatchRun`, `internal/cli/update_batch_optout_test.go`; `TestALinkGrantRemovalIsAllowed`, `internal/infra/tf/cover_link_test.go` |

## The surfaces, one at a time

**The Firebase rules document and its generation marker.** The three markers sit
under `config/limits`, which is `.read: TOKEN` and writable by no client
(`rules.json.tmpl`; `TestRunTokenCannotWriteTheCredsRulesMarkers`,
`internal/budget/rules/creds_emulator_test.go`). A run reads
`config/limits/policyRules` once, at bootstrap, and gates its policy read on
`projectpolicy.PolicyRulesVersion` — deliberately not on `RulesVersion`, so a
generation bump does not answer "not found" to a run of any generation
(`projectpolicy.Read`, `version.go`). Forward, the document only adds; the
registry entry keeps its shape because `budget.AgentEntry`'s fields are template
children of the entry node (`TestAgentEntryFieldsAreTemplateChildren`). The
reverse direction — an *older* binary redeploying an older document over a newer
one — is the KNOWN GAP recorded in `internal/budget/rules/marker.go` and is not
something a current release's own update can do: `infra.DB.Plan` refuses to
deploy over a marker above this binary's generation.

**The published policy and the project layer.** Read once by the runner
(memoized), re-read per call by the credentials service for cascade calls, and
carried with the task for the layer. The update's own write is ETag-conditional
and preserves the values a migration moves.

**The recipe and the layer a run holds, and the release-A bootstrap refusal.** A
run's recipe is the copy its own task embeds (R7), and the catalog's only where
the task embeds none; it is resolved once, at bootstrap, and never again
(`internal/runner/recipe.go`). So a run in flight keeps its task, its layer and
its recipe: the layer this update edits and publishes is the next run's, and so
are the copies it publishes into the store, which the launcher embeds into the
tasks after it. And the release-A runner no longer reads `.fugaro/recipes/`: a task
naming a repository recipe (`Source: repo`), and one that embeds none on a ref
whose folder still holds the file for the name it resolves, are refused at
bootstrap with the fix (D3304, R8; `TestRepoSourcedTaskIsRefused`,
`TestUnembeddedTaskWithTheFileStillThereIsRefused`,
`internal/runner/recipe_lift_test.go`). That refusal meets no run already
bootstrapped — such a run read its recipe before it and is not asked for it
again. The one way it could meet one is a **retried execution** of a run launched
before the update, booting on the image this update rebuilt: U1 of the
reconciliation, which is the platform's behaviour and not this repository's, and
Check 913 settles it (the plan's CK3, owner-run and read-only: each running
execution's image against its job's).

**A version bump is a shape question, and the ordering plus the carry is what
makes it safe.** The
update migrates the node in its policy stage and replaces the credentials
service in the stage immediately after it, with nothing between the two (the
owner's ruling of 2026-11-10): the re-pin cannot stay in the installation stage,
which runs before the image builds, because a version-4 → 5 bump in between
would have made every cascade and Bitbucket-proxied call refuse the node for the
length of those builds. The service this release installs is therefore never
handed a node it has not migrated — and it does not need to be, because the
credentials service's own read carries a node behind it forward in memory
rather than refusing it (`DecodeCarriedForwardShapeFree`, whose floor is
`ShapeFreeFloor` = 4, `server.go`): the steps between the node and this release
are applied to its bytes for the length of one call and written nowhere, so the
service serves a node the release behind published whether the step between
them moves the version member alone or rewrites blocks — which this release's
own step from 8 does (the split, MC21, D1668). What the order cannot close is
the mirror of the same window: until this
stage's apply lands, the process in the project is the one the release behind
deployed, and that binary refuses a node above its own version. The window is
one apply — the two stages are adjacent, and this stage builds no image — and
the binary that reads it was released, so it cannot be taught anything, and it is
named in the update's own note about the runs in flight (`credentialsWindowOpens`)
rather than left to be discovered by a refused call. What such a bump must not
be is a step that needs something OUTSIDE the node: 3 → 4's republish is the
one, no reader can derive the block it adds from the bytes it holds, and
`ShapeFreeFloor` is where the carry stops for exactly that reason.

Two writes are the pair's precondition rather than a second attempt at ordering
them. The image the move pins is resolved and verified **before** the policy
stage's write (`credentialsResolveBeforeRaise`, one memoized resolve the move then
reuses), so a registry read or a signature this run cannot make fails with the
node exactly where it was — the state the review of 2026-11-10 reproduced, where
the write landed first and left this release's node under the previous release's
service. And a run that will replace no service does not raise the node at all:
in a coding agent's session, and in a development build, the policy stage holds
the node at the version it found and says why (`credentialsMoveHeld`), which is
the same question the service's own stage answers with its skip.

**A job image older than the node is refused at the launch, not by the update.**
The update rebuilds the derived images of the checkout it runs in, and — for a
catalog project, whose catalog image *is* the image its jobs run (D1900) — the
catalog entries of that checkout whose own build record states another
base-image epoch, or none at all (`imagecheck.BaseEpoch`, D3446): the base
image's own files have changed under those, and release A's own case is every
entry the release before it built, which is D3445's one eager rebuild. Those it
rebuilds and waits for, four at a time. A catalog entry is otherwise built by
the daily check job and by `fugaro image build`, so an installation whose
schedule is paused, or whose entry nobody pushed, kept an image the launcher
refuses while the stage that had just pinned the new base reported nothing to
do: that is the failure of 2026-11-14, and the record read is what closes it
(`internal/cli/init_images_catalog.go`). An entry merely past
`config.DefaultMaxAge` is current and is in no set of this stage's at all: age
is the nightly rebuild's trigger alone, so this run neither rebuilds such an
entry nor waits on one (D3444, D3468). The daily check job rebuilds the entries
whose record's base names an earlier release than its own base (D3446's
2026-12-05 amendment), so an entry this run cannot submit — one another
checkout's build account owns — is rebuilt there with no hand step rather than
waiting on one. What it does not rebuild is anything else: a repository of the
project on another checkout's image keeps the image it had, and so does a
catalog entry whose Dockerfile is another repository's — a catalog build holds
the submitting checkout's credential and secrets, so this run cannot submit it. That one, while its epoch is behind, is never passed over in silence:
the images stage prints one line per such entry naming the entry, its checkout
and the exact command (`fugaro image build <entry>`), ends with a line saying
what it did not cover, and leaves the command as a step for the user (exit 1)
rather than reporting a stage that skipped half of itself as done. An entry
whose own definition its rebuild refused — a pinned branch that mounts a
secret — is the one exception, and it is the reader's: the command reads those
same bytes and refuses them the same way, so the line prints the refusal, which
names the line and the change, and no command at all.

A run of that repository, started on an image it kept, would halt at bootstrap
on a node its runner cannot read. The launcher refuses that launch before the
execution exists, from the same `*Since` gates every image lockstep uses
(`internal/cli`'s `policyImageGate`), naming the operator's own move
(`fugaro image refresh …`, or `fugaro update --base base`). What the update never
does is ask a run to stop or to wait for an image: the runs already in flight
keep the memoized read above, and the refusal is about the next launch.

**Job definitions and images.** A Cloud Run job execution runs the template it
started with; a template update — Terraform's, or `fugaro image refresh`'s direct
`jobs.patch` — reaches the next execution. The repository states this as a
consequence (`docs/bitbucket-workspace-token/reconciliation.md`, F3: "Executions
already running keep the old value until they end") and the direct patch as an
unverified-until-live claim (`docs/image-refresh/spec.md`, "The check job and
Terraform"; `docs/gcp-live-checklist.md`, Check 30, USER-RUN). Nothing in the
update cancels, drains or deletes an execution: `fugaro cancel` is the only path
that does (`internal/cli/cancel.go`, `backend.Cancel`, `internal/backend/gcp/run.go`).

**The credentials service and its bundle.** The update deploys a new revision of
the *same* Cloud Run service: the URL and therefore the audience are carried
forward (`CarriedCredentialsService`, `internal/infra/tfvars.go`), and the ID
token is minted per call (`metadataIDToken`, `internal/runner/gateway.go`), so
nothing a run already holds is invalidated. The verifier's job-account table is
refreshed by union (`RefreshCredentialsServiceJobAccounts`), so an accepted
caller is never dropped from it. The bundle is a new **version** of one secret
container (`bundleStore.add`), read through a 30-second cache
(`BundleLoader`, `internal/credsvc/bundle.go`), so a call in flight keeps the
credential it was given. Two operational hazards are worth naming and are not
about runs in flight: a revision rolled out still carrying the placeholder
audience admits nobody (`fillCredentialsAudience`, `internal/cli/init_stages.go`),
and whether Cloud Run keeps serving an in-flight streaming request across a
revision rollout is **UNVERIFIED** — platform behaviour, not a repository fact.

**The budget and lease records.** No step of the update writes a run's ledger,
its registry entry or its day counters; the run's own paths are unchanged by the
generator (the rules row above). The build lease family
(`rules.PathBuildLeases`) is IAM-only and written by the CLI, never by a run.
`config/mode` is the one budget input the update can move under a run, and the
budget-mode row above records it.

**The run store.** The record is `runstore.Record` in `result.json` under
`runs/<slug>/<run>/` in the runs bucket — GCS, not Firestore
(`internal/runstore/runstore.go`; `google_storage_bucket.runs`,
`deploy/terraform/gcp/modules/installation/bucket.tf`). No step of the update
changes its schema or its bucket, and `fugaro update` never writes a record. Its
version is a literal `1` (`runner.go`'s `Record{Version: 1}`, `internal/cli/exec.go`)
and nothing on the read path checks it (`Store.ReadRecord`, `ReadRecordVersion`),
which is why CLAUDE.md's rule — a field never changes meaning, a removal or a
retype bumps the version — is what keeps an old runner's record readable by a new
binary. A shape change is therefore a release's decision and not an update's
hazard; adding a field is safe for both directions.

**A paused run.** A run that suspends itself has ended its execution and released its lease
(R12), so the registry the note's count otherwise reads holds no entry of it. The pause is
written in two places instead (C3, [contract-pause.md](../model-credentials-routing/contract-pause.md)):
the record `pause.json` in the run's own bucket prefix, which the run that resumes it reads, and
the credentials service's node `paused/<slug>/<run>` in the Realtime Database, which says who
launched the run, on what pool and until when (R6, R8, R26 — the node is display data to a
launcher and an input only to the service and the orchestrator). A paused chain is in flight the
way a running one is (PR12, D3195), so the update counts it too, and says under the count how many
of the runs in flight are paused (`pausedRuns`, `internal/cli/update_in_flight.go`). A node is not
on its own a paused run: it is the service's record that a pause was asked for, and what makes the
run count is the run's own record still ending `paused` — the reading every guard makes of a pause
(`pauseInFlight`, `pauseStands`, `internal/cli/runs_prstate.go`) and the one a resume reads it by
(PR4: a node whose run did not end paused is resumed no more than a cancelled one). A node a
launcher has cancelled is not counted either — the chain is over and no guard reads it as in flight
(D3197) — and one this release cannot place is no pause the orchestrator would resume
(`ErrInvalidPauseNode`), nor is a node whose record the bucket no longer has: a run's objects live
in the bucket for a window and age out together, which is what bounds this figure over an
installation's history.

A pause whose resume time has passed is not counted as one that still stands, though it is still in
flight. The orchestrator owes it a resume the moment its time comes (D3185), so it is due and not
standing: a node past its `resume_at` that nothing has resumed is the defect the paused line was
written against — the pause that never came back — and that line must not keep claiming it holds a
chain. The pause is not out of the count itself, and must not be: its chain is live and the
orchestrator brings it back on a job this update may have rewritten, which is exactly what the
model mounts' step is about (`mountsDropReachesPausedRuns`) — so the count and the steps read every
suspended chain, and only the paused line under the count reads the ones whose time has not come.
The comparison is the service's own instant, in epoch milliseconds UTC (the unit
`runstore.PauseNode` keeps), against the door's clock.

What that figure is, exactly, is the count of the pauses the door can see standing, and not a
promise that the orchestrator still has each resume to do. The contract puts no resumed mark on the
node (C3), and the run a pause was resumed with is found in the chain instead — the run whose task
names `resumes` with the paused run's id (PR5) — which this count does not walk. A pause that has
already been resumed is therefore counted while its record ends `paused` and its time has not come,
and the line under the count says what was read (`held by a pause that still stands`) rather than
that one is still due. A pause whose pull request has merged or closed is closed rather than resumed
(the acceptance's own rule), and the orchestrator does that at the pause's own time: until then the
door still reads the pause as one that stands, because the chain it holds is not settled yet.

The update rewrites nothing a paused run holds:
its record, its node, its saved session and its chain's ledger are exactly as the suspend left
them (F36), and the run the orchestrator resumes it with reads `pause.json`, checks out the
checkpoint and enters the stage the paused run was in (PR5) — so the pause spans the update the
way a running run does, on either release.

## What the update must do about it

Nothing in the table asks a person to stop a run, and one row did the opposite:
the policy stage refused the write without `--yes` when a run was in flight and
told the operator to wait (`refuseRunsInFlight`). The owner's requirement of
2026-11-09 makes that unacceptable — a team of ten or twenty always has runs in
flight — so the update door no longer refuses, and it announces the runs once
instead (`announceRunsInFlight`, `internal/cli/update_in_flight.go`, called from
the converge before the first stage). The count is a step of the run like any
other, so the wait it can cost is named while it happens — `Checking for runs in
flight`, the CLI's own spinner and its one line per step — because the owner met
it with fourteen runs going and no output at all (the feedback of 2026-11-15).
What it prints after that is the count's own line: how many runs are in flight,
that the update waits for none of them and changes nothing they hold. Then one
short line per step that can still reach one, indented under it, or a single line
saying no step does (`inFlightSteps`). Nothing is inserted into the count's own
sentence: it is the one the live checks read as a whole, count and all
([gcp-live-checklist.md](../gcp-live-checklist.md), Check 632). The note is
exactly as long as that count
and no longer — plus the lines that are not steps and carry the facts the
count's own sentence cannot: how many of the runs in flight are held by a pause
that still stands (PR6, because a suspended run's execution has ended and left
the registry the count otherwise reads — R12), and R5's. R5's is printed where
this machine's config still says the word (`budgetOffRunFinishes`): a run that
started with the budget off has no
session for the mode to bound and holds its key already, so what the note owes
the person is that such a run finishes. The lines a release behind printed for
MG3's old access record are gone with the write: this release stops writing
`creds/repoauth/<slug>`, and the image-age gate (X1) keeps a job image old enough
to need the record from launching, so no run in flight resolves from a record the
note no longer maintains.
Beyond those lines the note is as short as the count: the same feedback
could not find what it was after in the paragraph this used to be, and what each
line stands for — the question its step is gated on — is written where that
step's own code and gate are. It never
asks anybody to wait, and it never claims the flat "the runs are unaffected",
which the budget-mode raise below makes false. It is absent when nothing runs, under `--json` and `--print-vars`
(whose stdout is a document), and under `--plan-only` (which applies nothing).

The door asks nothing of its own: the note is information, printed before the
update's own confirmation and before any stage writes, and it is where a person
deciding whether it is safe to update now reads it. Nothing is added to the
no-prompt policy's surface — a pipe, `--json`, a coding agent's session and a
managed project all proceed exactly as they did, printing the note only
(`docs/no-prompt-policy/spec.md`) — and a run in flight is never a reason for the
update to stop.

The refusal stays where it is not the update door's: `fugaro project policy publish --delete` /
`fugaro project repos rm`, which are not the whole upgrade and are their own
commands. The other two doors that reach this stage through `initStages` —
`fugaro setup`, and `fugaro accounts add` / `accounts rm` — are not the update
door either, so they keep the answer they had before this ruling, which is the
ruling of 2026-11-06: a managed project's own session is told the count as a note
and writes, and every other session is refused
(`inflightManaged`, `policyMigrateStage.inflightAnswer`, which reads the answer
off the door rather than taking it as a parameter). The note is the update
door's and is not printed by those doors.

The rows that are not simply safe are the ones the note has to own, and they are
fifteen (`inFlightSteps`, `internal/cli/update_in_flight.go`): the budget-mode
raise, which can bound a run that bootstrapped under `observe` from its next
lease and is the operator's own caps becoming effective rather than the update
stopping a run — recorded here rather than deferred, the alternative being the
update asking a person to stop work for it; the lift stage's cap lowering, which
a session re-reads at every lease, so a run of a repository whose node stands
above the project's ceiling meets the lower figure at its next lease (B18, RC4);
the published policy, which a
cascade project's every model call re-reads; the window between that write and
the credentials service's own replacement, which is the release behind's service
meeting a node its own binary does not understand; the resident orchestrator's
block, whose apply creates its account and bindings and the credentials
service's one revision (P5.1b); the Bitbucket tokens that same
write carries, which a proxied call re-reads per request, so the call after the
publish may be served by a different token than the call before it; the
workspace's own credentials service, whose new revision this run puts behind the
same address a member's run is already calling — the revision that run started
on keeps serving until its calls drain, and both binaries read the same bundle
and the same workspace record, so the run keeps the environment and the route it
bootstrapped with (R11); the git copy that same stage
makes into the credentials service's bundle, which only adds entries; the creation
fact, which a run of the release behind re-reads per command and refuses once it
is rewritten, so that run keeps the typed confirmation it would have applied
without; the workspace credentials node the workspace stage publishes, which the
workspace's own service re-reads as it serves, so a member this run takes out of
the table, or an entry it unshares, stops being served at that service's next
read (R13); the personal half's switch a member turns off, which the credentials
service refuses at its next call; the roster that same stage publishes, which
that service re-reads as it serves, so a person it dropped is refused there; a
retirement, which deletes an orphaned job and takes the
executions running on it; the migration of a repository a deployed profile
admits, which takes that repository's whole root apart — its jobs, with whatever
is executing on them — and is named because the job of a run in flight of a
repository about to be migrated is one the update would delete: the retirement
waits for that run rather than taking it; and the shared project jobs a
configuration stops declaring (issue #3686), which are deleted only where no
execution is running on them — a job a run is on is left exactly as it is and
the next update retires it, so this step never takes a run's execution with it,
and it is named because the job it does delete is gone with nothing left to
report it.
Each clause is the question its own step is gated on rather than the whole of its
decision (`budgetModeBindsRuns`, `policyReadsLive`, `liftLowersCaps`,
`credentialsWindowOpens`, `orchestratorToWrite`, `tokensPublishReachesRuns`,
`workspaceServiceRevisionStale`, `workspaceDropsReach`, `personalSwitchTurnsOff`, `rosterDropsAPerson`,
`markerConverges`, `retireTakesExecutions`,
`sharedRootRetires`, `projectJobRetires`), so the
note errs towards naming a step that may not end up doing anything over claiming
the update cannot reach a run when it can; the budget raise's shape for the owner
is in the pull request.

The tests are `TestUpdateLeavesARunInFlightRunning` and its siblings
(`internal/cli/update_in_flight_test.go`): an installation one release behind
converges under `fugaro update` while a run of its own repository is in flight,
and that run's later writes — its lease, the ledger and the counters the report
settles, the outcome it ends with, its record and its review session — still
land under the new rules and the migrated policy. The same fixture carries a
paused run beside the running one (PR6): the update rewrites nothing it holds —
its record, its node, its saved session and its chain's ledger — the note counts
it and says how many of the runs in flight are paused
(`TestUpdateCountsPausedRuns`), and the run that resumes it picks the chain up
afterwards.
`TestUpdateAddsTheImplicitReviewJobAndLeavesARunInFlightRunning`
(`internal/cli/update_review_job_test.go`) is the same fixture read against the
one job this release adds (the row above): an installation at the previous
version — the credentials service the release behind deployed, no implicit
review job beside it — gets that job from one `fugaro update`, the run in flight
is left running with every write of its own still landing, and the updates after
it hand terraform the same job.
`TestUpdateInFlightLineNamesEveryStepThatCanReachARun` turns each step on alone
and asserts its one short line is there and the others are not, so a step
that can reach a run and is not named fails the suite;
`TestUpdateLeavesARunInFlightRunningOverAMigratedRoot`
(`internal/cli/init_retire_shared_test.go`) reads the migration's own line over a
migrated root that is still deployed, and reads it gone once the update has
retired that root — the line is about a retirement still owed, and the state
object it is read from is what the retirement takes with it;
`TestUpdateInFlightLineNamesTheBitbucketTokensPublish` does the same for the
typed tokens a proxied call re-reads.
`TestTheRefusingInflightAnswerStopsTheWrite` and
`TestSetupPolicyStepKeepsTheRunsInFlightAnswer`
(`internal/cli/init_policy_migrate_test.go`) pin the refusal where it is kept —
the answer no door passes any more, and `fugaro setup`, once refused and once
written-with-the-note on a managed project — so the update door's quiet
answer reaching a door that is not it fails the suite.
