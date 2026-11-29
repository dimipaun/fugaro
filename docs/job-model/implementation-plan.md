# Implementation plan: a job is a profile and an image

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is
implemented and no task is approved**: each needs the owner's explicit go. Shaped by D3600–D3609.

## Conventions every part follows

- `CLAUDE.md` throughout; `.claude/rules/terraform.md` for `deploy/terraform/**` and `internal/infra/**`;
  `.claude/rules/credentials-service.md` for `internal/credsvc/**` and `SECURITY.md`.
- **Always:** targeted tests named per task; hermetic (`internal/gcpfake`, `t.TempDir()`); docs tests
  (`go test ./internal/cli/ -run Docs`) after any doc change; a task that removes a wire field bumps
  that format's version (CLAUDE.md "A field never changes meaning").
- **Ask first:** a new dependency beyond `golang.org/x/oauth2` (already in `go.mod`); any prompt.
- **Never:** a confirmation step; a secret-shaped literal; a live cloud action by an agent;
  `--total-timeout`; editing `.github/workflows/`.
- `fugaro update` is the whole upgrade and safe with runs in flight: every task that changes an
  installed shape ships its convergence test from the previous release.
- Rigor is `startup` for this repository; every task under `internal/credsvc/**`, IAM, Terraform or
  the agent's environment is reviewed at opus with an independent review.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A run reaches no other repository's bucket prefix, token or secret | RS3, RS4, I-RS, Check 981 |
| The agent never obtains the job's own token or the run's ticket | RS5, Check 981 |
| A teammate's previous-release CLI still launches during the switch release | J4 (D3602) |
| A run in flight on an old job finishes | J5, Check 980 |
| The policy an older CLI reads still validates in the switch release | P1 (F8) |
| Every job name carries a catalog entry, including the default | C-JOBNAME (F13) |

## Slices

1. **run-scope**, inert until jobs switch: the service answers by run identity; old job accounts keep working.
2. **profile** and **images**, each shippable alone.
3. **jobs**: the switch (release N) and the retirement (release N+1).

## Tasks

### run-scope

#### RS0: the platform spike (U1, U2, U3)
- Acceptance: `docs/job-model/spike-rs0.md` records, from a run on the sandbox installation, (a) a way the agent process cannot reach the metadata server while the runner can, (b) whether the agent can read the runner's environment, (c) a downscoped GCS token over `runs/<slug>/`, `cache/<slug>/`, `locks/<slug>/` that lists and writes there and nothing else.
- Files: `scripts/spike-run-scope.sh` (new), `docs/job-model/spike-rs0.md` (new).
- Interfaces: produces the mechanism RS3 and RS5 implement.
- Tests: `bash -n scripts/spike-run-scope.sh`.
- Command: `bash -n scripts/spike-run-scope.sh`
- Red step: none (a spike); the script exits non-zero on each failed probe.
- Depends on: none.
- Commit: `job-model RS0: the run-scope platform spike`
- Reviewer tier: opus, independent review.
- Owner-run: `scripts/spike-run-scope.sh --project <sandbox>`; paste its output into the PR.

#### C-RS: the run-scope contract
- Acceptance: the claim set (`repo`, `forge`, `claude_account`, `purpose` = `code` | `review`) and the two routes (storage token: request with the run identity, answer `{token, expires_at, prefixes}`; git token: answer by claims, no repository field) are typed and documented; a stub route answers the shape.
- Files: `internal/identitywire/runscope.go` (new), `internal/credsvc/runscope_stub.go` (new), `internal/identitywire/runscope_test.go` (new), `docs/job-model/contract-run-scope.md` (new).
- Interfaces: consumed by RS1–RS4.
- Tests: `TestRunScopeWireShape`.
- Command: `go test ./internal/identitywire/ -run TestRunScopeWireShape -count=1`
- Red step: the test fails before the types exist.
- Depends on: none.
- Commit: `job-model C-RS: the run-scope contract`
- Reviewer tier: opus, independent review (`fugaro review --pr N`) before RS1–RS4 launch.

#### RS1: the ticket admits by claims (F4)
- Acceptance: `ticketAccountAdmitted` admits the installation's shared job account for any repository the launcher's access check allows, with `purpose` recorded; per-repository and review accounts keep admitting until J5.
- Files: `internal/credsvc/identity_ticket.go`, `internal/credsvc/identity_scope.go`, `internal/credsvc/identity_ticket_test.go`.
- Interfaces: consumes C-RS.
- Tests: `TestTicketAdmitsSharedAccountByClaims`, `TestTicketKeepsPerRepoAccounts`.
- Command: `go test ./internal/credsvc/ -run 'TestTicketAdmitsSharedAccountByClaims|TestTicketKeepsPerRepoAccounts' -count=1`
- Red step: the first fails: the shared account is refused for a repository no `SharedAccounts` row names.
- Depends on: none (it produces the claims C-RS describes).
- Commit: `job-model RS1: the ticket admits by claims`
- Reviewer tier: opus, independent review.

#### RS2: git tokens by claims (F5, F6)
- Acceptance: a run identity's `repo` and `forge` decide the repository a GitHub or Bitbucket token is minted for; `purpose: review` gets the review permission set; a run asking with no identity is refused.
- Files: `internal/credsvc/github.go`, `internal/credsvc/review.go`, `internal/credsvc/scope.go`, `internal/credsvc/github_test.go`, `internal/credsvc/review_test.go`.
- Interfaces: consumes C-RS.
- Tests: `TestGitTokenFromClaims`, `TestReviewClaimGetsReadOnly`.
- Command: `go test ./internal/credsvc/ -run 'TestGitTokenFromClaims|TestReviewClaimGetsReadOnly' -count=1`
- Red step: `TestReviewClaimGetsReadOnly` fails: the review set is chosen by job account.
- Depends on: C-RS (interface).
- Commit: `job-model RS2: git tokens by the run's claims`
- Reviewer tier: opus, independent review.

#### RS3: the storage token route (D3601)
- Acceptance: the service answers a run identity with a downscoped token over its repository's three prefixes, by RS0's mechanism; another prefix is refused by GCS in a fake-backed test.
- Files: `internal/credsvc/storagetoken.go` (new), `internal/credsvc/storagetoken_test.go` (new), `internal/credsvc/wire.go`.
- Interfaces: consumes C-RS; produces the route RS4 calls.
- Tests: `TestStorageTokenPrefixes`.
- Command: `go test ./internal/credsvc/ -run TestStorageTokenPrefixes -count=1`
- Red step: the test fails before the route exists.
- Depends on: RS0 (behaviour: the boundary's form is the spike's result).
- Commit: `job-model RS3: the storage token route`
- Reviewer tier: opus, independent review.

#### RS4: the runner's bucket on the run token
- Acceptance: on a shared job the runner opens its bucket with the run's storage token and refreshes it before expiry; the job's own token opens only `task.json`.
- Files: `internal/blobx/blobx.go`, `internal/cli/exec.go`, `internal/runner/runner.go`, `internal/blobx/blobx_token_test.go` (new).
- Interfaces: consumes C-RS's storage answer.
- Tests: `TestBucketOnRunToken`, `TestRunTokenRefresh`.
- Command: `go test ./internal/blobx/ ./internal/cli/ -run 'TestBucketOnRunToken|TestRunTokenRefresh' -count=1`
- Red step: `TestBucketOnRunToken` fails: the bucket opens on default credentials.
- Depends on: C-RS (interface).
- Commit: `job-model RS4: the runner's bucket on the run's token`
- Reviewer tier: opus, independent review.

#### RS5: the agent loses the job's token (F3, F15)
- Acceptance: the agent's processes cannot reach the metadata server or read the ticket, by RS0's mechanism; the runner still can.
- Files: `internal/agent/env.go`, `internal/runner/gateway.go`, `internal/agent/env_always_test.go`, and one image file RS0 names.
- Interfaces: none.
- Tests: `TestAgentCannotReachMetadata`, `TestAgentEnvHasNoTicket`.
- Command: `go test ./internal/agent/ ./internal/runner/ -run 'TestAgentCannotReachMetadata|TestAgentEnvHasNoTicket' -count=1`
- Red step: `TestAgentCannotReachMetadata` fails today.
- Depends on: RS0 (behaviour).
- Commit: `job-model RS5: the agent cannot reach the job's token`
- Reviewer tier: opus, independent review.

#### I-RS: run-scope wired
- Acceptance: the stub is deleted; a fake-backed run on a shared job gets its git token, secrets and bucket only for its repository, and is refused another's.
- Files: `internal/credsvc/runscope_stub.go` (deleted), `internal/credsvc/server.go`, `internal/cli/runscope_e2e_test.go` (new).
- Tests: `TestRunScopeEndToEnd`.
- Command: `go test ./internal/cli/ -run TestRunScopeEndToEnd -count=1`
- Red step: fails while the stub answers.
- Depends on: RS1, RS2, RS3, RS4.
- Commit: `job-model I-RS: run-scope wired`
- Reviewer tier: opus, independent review.

### profile

#### P1: a profile is cpu and memory (F8)
- Acceptance: `JobProfile` is read for `cpu` and `memory` only; `secrets`, `allow_repos`, `provider`, `claude_accounts` and `timeout_class` are ignored on read and still written with their current values, so a previous-release CLI validates the policy.
- Files: `internal/config/config.go`, `internal/projectpolicy/profiles.go`, `internal/projectpolicy/profiles_test.go`, `schemas/project-layer.schema.json`.
- Tests: `TestProfileIsCPUAndMemory`, `TestOldReaderStillValidates`.
- Command: `go test ./internal/projectpolicy/ -run 'TestProfileIsCPUAndMemory|TestOldReaderStillValidates' -count=1`
- Red step: `TestProfileIsCPUAndMemory` fails: `timeout_class` is required.
- Depends on: none.
- Commit: `job-model P1: a profile is cpu and memory`
- Reviewer tier: standard.

#### P2: the retired keys leave the policy (release N+1)
- Acceptance: `fugaro update` removes the five keys from the published policy in place and bumps its version; an installation at release N converges.
- Files: `internal/projectpolicy/policy.go`, `internal/cli/update_profile_keys.go` (new), `internal/cli/update_profile_keys_test.go` (new).
- Tests: `TestUpdateRemovesRetiredProfileKeys`.
- Command: `go test ./internal/cli/ -run TestUpdateRemovesRetiredProfileKeys -count=1`
- Red step: fails: the keys are written.
- Depends on: J4 (behaviour: removal is release N+1's).
- Gate: not launched before release N is cut.
- Commit: `job-model P2: the retired profile keys leave the policy`
- Reviewer tier: standard.

### images (resumes docs/repo-image-removal, D3605)

Each IM task carries the matching repo-image-removal decisions (D1190–D1208) and re-verifies its
file list at launch, since that plan was written against 2026-11-04.

#### IM1: the config refusals (R2, F9, D3609)
- Acceptance: `image:`, `dockerfile:`, `checkout: shared`, `resources:` and `rebuild:` are refused with the migration line; `checkout` keeps `baked` and `clone` (D1191).
- Files: `internal/config/config.go`, `internal/config/validate.go`, `internal/config/config_test.go`, `schemas/fugaro.schema.json`.
- Tests: `TestRetiredWorkflowKeysRefused`.
- Command: `go test ./internal/config/ -run TestRetiredWorkflowKeysRefused -count=1`
- Red step: fails: the keys decode.
- Depends on: IM7 (behaviour: a key is refused only once update migrates it).
- Commit: `job-model IM1: the retired workflow keys are refused`
- Reviewer tier: opus, independent review.

#### IM2: a dockerfile entry names several repositories (D3607, F10)
- Acceptance: `Source` takes `repos:` (each with an optional context); the build fetches each checkout to `/work/repos/<slug>`; a baked run finds its repository there.
- Files: `internal/config/catalog.go`, `internal/backend/gcp/catalog.go`, `internal/backend/gcp/catalog_clone.go`, `internal/runner/image.go`, `internal/config/catalog_test.go`.
- Tests: `TestCatalogSourceSeveralRepos`, `TestBakedRunFindsItsRepo`.
- Command: `go test ./internal/config/ ./internal/runner/ -run 'TestCatalogSourceSeveralRepos|TestBakedRunFindsItsRepo' -count=1`
- Red step: `TestCatalogSourceSeveralRepos` fails: a second repository is refused.
- Depends on: none.
- Commit: `job-model IM2: one catalog image for several repositories`
- Reviewer tier: standard.

#### IM3: the deploy path loses the derived image (R4)
- Acceptance: no per-repository image, registry, build account, check job or Scheduler is planned.
- Files: `internal/infra/spec.go`, `deploy/terraform/gcp/modules/repo/build.tf`, `deploy/terraform/gcp/modules/repo/check.tf`, `internal/backend/gcp/names.go`, `internal/infra/spec_test.go`.
- Tests: `TestNoDerivedImagePlanned`.
- Command: `go test ./internal/infra/ -run TestNoDerivedImagePlanned -count=1`
- Red step: fails: a registry is planned.
- Depends on: I-JOBNAME (one file: `names.go`, which J2 writes; behaviour: the jobs must not need the derived image first).
- Commit: `job-model IM3: no derived image is planned`
- Reviewer tier: opus, independent review.

#### IM4: readiness asks the catalog (R5)
- Files: `internal/infra/readiness.go`, `internal/infra/readiness_catalog_test.go`.
- Acceptance: readiness reads the shared registry only.
- Tests: `TestReadinessAsksCatalogOnly`. Command: `go test ./internal/infra/ -run TestReadinessAsksCatalogOnly -count=1`
- Red step: fails: it reads a per-repository registry.
- Depends on: IM3 (behaviour). Commit: `job-model IM4: readiness asks the catalog`. Reviewer tier: opus.

#### IM5: the image commands (R6, R7)
- Acceptance: the per-repository build, refresh, check and `promote` commands are gone and their refusals name `image_name`.
- Files: `internal/cli/image.go`, `internal/cli/imagecheck.go`, `internal/cli/image_record.go`, `internal/cli/image_promote.go` (deleted), `internal/cli/image_test.go`.
- Tests: `TestRepoImageCommandsRefused`. Command: `go test ./internal/cli/ -run TestRepoImageCommandsRefused -count=1`
- Red step: fails: `image build --workflow` still runs.
- Depends on: IM3 (behaviour). Commit: `job-model IM5: the per-repository image commands go`. Reviewer tier: standard.

#### IM6: the skills and published surfaces (R8, R9)
- Acceptance: `plugin/skills/setup` and the docs name only catalog images; the managed gate's rows drop the removed commands.
- Files: `plugin/skills/setup/SKILL.md`, `docs/checkout.md`, `docs/base-image.md`, `internal/cli/managed_gate.go`, `plugin/setup_skill_test.go`.
- Tests: `go test ./plugin/... -count=1` and `-run Docs`. Command: `go test ./plugin/... -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the skill test fails on the removed command.
- Depends on: IM5 (behaviour). Commit: `job-model IM6: skills and docs name catalog images only`. Reviewer tier: opus (plugin skills).

#### IM7: update migrates workflows to the catalog (D3606, D3608, D3609)
- Acceptance: for each workflow with `image:`, `dockerfile:` or `checkout: shared`, `fugaro update` adds or reuses a catalog entry folded by content and named after the Dockerfile path or workflow, never the repository, and offers the `fugaro.yaml` diff (`image_name`, `baked` for `shared`, `resources:` dropped with the values named); asks nothing.
- Files: `internal/cli/update_job_model_migrate.go` (new), `internal/cli/update_job_model_migrate_test.go` (new), `internal/cli/image_catalog.go`.
- Tests: `TestUpdateMigratesWorkflowImages`, `TestIdenticalSourcesFold`, `TestEntryNeverNamedAfterRepo`.
- Command: `go test ./internal/cli/ -run 'TestUpdateMigratesWorkflowImages|TestIdenticalSourcesFold|TestEntryNeverNamedAfterRepo' -count=1`
- Red step: `TestUpdateMigratesWorkflowImages` fails before the file exists.
- Depends on: IM2 (behaviour: a migrated `shared` may need a multi-repository source).
- Commit: `job-model IM7: update moves workflows onto catalog entries`
- Reviewer tier: standard.

### jobs

#### C-JOBNAME: the job name contract
- Acceptance: the shape of `ProjectJobName(profile, entry string) string` (readable part, hash input, the default entry always present) is documented, and a stub with that signature lets J1 and J3 build before J2 lands.
- Files: `internal/backend/gcp/jobname_stub.go` (new), `internal/backend/gcp/jobname_test.go` (new), `docs/job-model/contract-job-name.md` (new).
- Tests: `TestJobNameCarriesEntry`. Command: `go test ./internal/backend/gcp/ -run TestJobNameCarriesEntry -count=1`
- Red step: fails before the file exists.
- Depends on: none. Commit: `job-model C-JOBNAME: the job name contract`. Reviewer tier: standard.

#### J1: the runner places a run by (profile, entry)
- Files: `internal/runner/projectjob.go`, `internal/runner/projectjob_test.go`.
- Acceptance: the runner matches `CLOUD_RUN_JOB` against (profile, entry) names and takes repository, forge and purpose from its run identity only.
- Tests: `TestRunnerPlacesByProfileEntry`. Command: `go test ./internal/runner/ -run TestRunnerPlacesByProfileEntry -count=1`
- Red step: fails: it matches the triple.
- Depends on: C-JOBNAME (interface); I-RS (behaviour: the identity must carry the claims). Commit: `job-model J1: the runner places a run by profile and entry`. Reviewer tier: opus.

#### J2: the infra plans one job per (profile, entry) (D3609, spec items 2, 5)
- Acceptance: `ProjectJobs` plans a job per (profile, entry in use), all on one service account with no secret grant, no `secret_env`, no forge env, Cloud Run's maximum timeout; per-repository jobs and per-account jobs keep being planned in release N.
- Files: `internal/backend/gcp/names.go` (the real `ProjectJobName(profile, entry)`, replacing the triple), `internal/infra/projectjobs.go`, `deploy/terraform/gcp/modules/project/job.tf`, `deploy/terraform/gcp/modules/project/sa.tf`, `deploy/terraform/gcp/modules/project/variables.tf`, `internal/infra/projectjobs_test.go`.
- Tests: `TestOneJobPerProfileEntry`, `TestSharedAccountHasNoSecretGrant`; `terraform fmt -check -recursive deploy/terraform`.
- Command: `go test ./internal/infra/ -run 'TestOneJobPerProfileEntry|TestSharedAccountHasNoSecretGrant' -count=1`
- Red step: `TestOneJobPerProfileEntry` fails: jobs are per (profile, provider, account).
- Depends on: P1 (behaviour: the profile shape); I-RS (behaviour: the account may lose its grants only once the service serves them).
- Commit: `job-model J2: one job per profile and catalog entry`. Reviewer tier: opus, independent review.

#### J3: the launcher (F7)
- Acceptance: every launch targets `fugaro-p-<profile>-<entry>`; the per-execution timeout is `timeouts.total` plus `TaskTimeoutSlack`; a run with no profile uses the default.
- Files: `internal/cli/project_job.go`, `internal/cli/run.go`, `internal/backend/gcp/run.go`, `internal/cli/project_job_test.go`.
- Tests: `TestLaunchTargetsProfileEntry`, `TestTimeoutFromWorkflow`. Command: `go test ./internal/cli/ -run 'TestLaunchTargetsProfileEntry|TestTimeoutFromWorkflow' -count=1`
- Red step: `TestTimeoutFromWorkflow` fails: it reads `timeout_class`.
- Depends on: C-JOBNAME (interface). Commit: `job-model J3: the launcher targets profile and entry`. Reviewer tier: standard.

#### I-JOBNAME: names wired
- Acceptance: the stub is gone; the runner and launcher call J2's `ProjectJobName`; launcher, runner and infra agree in one test.
- Files: `internal/backend/gcp/jobname_stub.go` (deleted), `internal/runner/projectjob.go`, `internal/cli/project_job.go`, `internal/cli/jobname_agree_test.go` (new).
- Tests: `TestLauncherRunnerInfraAgree`. Command: `go test ./internal/cli/ -run TestLauncherRunnerInfraAgree -count=1`
- Red step: fails while the stub answers.
- Depends on: J1, J2, J3. Commit: `job-model I-JOBNAME: one job name everywhere`. Reviewer tier: standard.

#### J4: the switch in update (D3602, D3604)
- Acceptance: `fugaro update` deploys the new jobs and moves launches once launcher-does-not-mint, secrets-brokering's switch and model-credentials-routing release 2 are present; otherwise it skips with the missing piece named; old jobs stay; one line says runs in flight are untouched.
- Files: `internal/cli/update_job_model.go` (new), `internal/cli/update_job_model_test.go` (new), `internal/cli/update_in_flight.go`.
- Tests: `TestUpdateSwitchesJobs`, `TestUpdateSkipsWithMissingPiece`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateSwitchesJobs|TestUpdateSkipsWithMissingPiece|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestUpdateSwitchesJobs` fails before the file exists.
- Depends on: I-JOBNAME, IM7 (behaviour). Commit: `job-model J4: update switches to profile jobs`. Reviewer tier: opus, independent review.

#### J5: retirement (release N+1, D3602, F11, F14)
- Acceptance: `fugaro update` retires per-repository jobs and service accounts, per-account jobs and review twins, naming each in its in-flight line; the service drops `ReviewAccounts`, per-repository accounts and the `ReviewVariantSuffix` names; an installation at release N converges.
- Files: `internal/infra/retirejobs.go`, `internal/infra/retirejobs_test.go`, `internal/credsvc/review.go`, `internal/credsvc/identity_ticket.go`, `internal/config/claude_accounts.go`.
- Tests: `TestUpdateRetiresOldJobs`, `TestConvergesFromReleaseN`. Command: `go test ./internal/infra/ ./internal/cli/ -run 'TestUpdateRetiresOldJobs|TestConvergesFromReleaseN' -count=1`
- Red step: `TestUpdateRetiresOldJobs` fails: they are kept.
- Depends on: J4 (behaviour). Gate: not launched before release N is cut.
- Commit: `job-model J5: the old jobs retire`. Reviewer tier: opus, independent review.

#### J6: SECURITY.md, docs and notes
- Acceptance: SECURITY.md states the run identity as the boundary and drops D4's widening; release notes for N and N+1 say "run `fugaro update`" and what it prints.
- Files: `SECURITY.md`, `docs/bucket-iam/spec.md`, `docs/releases/` (both releases' notes), `website/data/release-summaries.yaml`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`. Red step: the pinned SECURITY.md sentence test fails until updated.
- Depends on: J4. Commit: `job-model J6: security and release notes`. Reviewer tier: opus.

## Parallel execution

### Levels

| Level | Tasks |
| --- | --- |
| 0 | RS0, C-RS, RS1, P1, IM2, C-JOBNAME |
| 1 | RS2, RS3 and RS5 (after RS0's owner run), RS4, IM7, J3 |
| 2 | I-RS, IM1 |
| 3 | J1, J2 |
| 4 | I-JOBNAME |
| 5 | J4, IM3 |
| 6 | J6, IM4, IM5 |
| 7 | IM6 |
| N+1 | P2, J5 |

### Edges broken and kept

- Broken by **C-RS**: RS2 ← RS1 (git minting needs the claim shape, not the admission) and RS4 ← RS3 (the runner needs the storage answer's shape, not the route); **I-RS** joins them.
- Broken by **C-JOBNAME**: J1 ← J2 and J3 ← J2 (runner and launcher need the name function, not the deployed jobs); **I-JOBNAME** joins them.
- Kept: RS3, RS5 ← RS0 (the mechanism is the spike's result); J1, J2 ← I-RS (one account is safe only once the service enforces per run); J2 ← P1 (profile shape); IM1 ← IM7 (refuse a key only after update migrates it); IM7 ← IM2 (migrated `shared` may need several repositories); IM3 ← I-JOBNAME (one file, and jobs must not need the derived image); IM4, IM5 ← IM3; IM6 ← IM5; J4 ← I-JOBNAME, IM7; J5, P2 ← J4 (next release).

### Gain

Four edges broken by two contracts; the critical path's weight goes from 13 to 12 at eight tasks (`fugaro plan graph`). The bottleneck is C-RS. RS0 is owner-run and sits beside the path: RS3 and RS5 wait on its result.

### Shared files

| File | Writers (level) |
| --- | --- |
| `internal/backend/gcp/names.go` | J2 (3), IM3 (5) |
| `internal/runner/projectjob.go` | J1 (3), I-JOBNAME (4) |
| `internal/cli/project_job.go` | J3 (1), I-JOBNAME (4) |
| `internal/credsvc/identity_ticket.go` | RS1 (0), J5 (N+1) |
| `internal/credsvc/review.go` | RS2 (1), J5 (N+1) |
| `internal/config/config.go` | P1 (0), IM1 (2) |
| `internal/backend/gcp/catalog.go` | IM2 (0) |
| `internal/cli/update_in_flight.go` | J4 (5) |
| `internal/runner/gateway.go` | RS5 (1) |

### Contract changes anticipated

- **R-RS-claims**: if RS0 shows the storage token needs a field (e.g. a bucket generation), C-RS changes; reaches RS3, RS4.
- **R-JOBNAME-default**: if the default entry's name is not stable across `update`, C-JOBNAME changes; reaches J1, J2, J3.

## The graph read

`fugaro plan graph --plan docs/job-model/implementation-plan.md` reads it with no refusal: 4 broken, 12 kept, 6 tasks added (two contracts, two integrations, two anticipated changes), 8 levels; critical path C-RS → RS2 → I-RS → J1 → I-JOBNAME → IM3 → IM5 → IM6.

## Checks the plan takes

- **Check 980** (owner-run, after release N and again after N+1, installation `fugaro`): `fugaro update` from the previous release converges; a run launched before the update finishes; `fugaro watch` lists new runs on `fugaro-p-<profile>-<entry>`.
- **Check 981** (owner-run, sandbox installation): a run cannot read another repository's prefix, mint a token for another repository, or reach the job's own token from the agent.

## After-deploy steps

None beyond `fugaro update`; J6 writes `### For operators` for both releases.

## Considered and declined

- Mapping a workflow's `resources:` to a profile by size (D3609 declined).
- Dropping `checkout: baked` (D3603 declined).
- Retiring old jobs in the switch release (D3602).
- Mixing job models per repository (D3604).
