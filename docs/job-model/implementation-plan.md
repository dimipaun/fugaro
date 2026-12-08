# Implementation plan: a job is a profile and an image

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is
implemented and no task is approved**: each needs the owner's explicit go. Shaped by D3600–D3614
(D3604 and D3606 amended after review).

## Conventions every part follows

- `CLAUDE.md` throughout; `.claude/rules/terraform.md` for `deploy/terraform/**` and `internal/infra/**`;
  `.claude/rules/credentials-service.md` for `internal/credsvc/**`, `SECURITY.md` and
  `website/content/security.md`.
- **Always:** targeted tests named per task; hermetic (`internal/gcpfake`, `t.TempDir()`); docs tests
  (`go test ./internal/cli/ -run Docs`) after any doc change; `terraform fmt -check -recursive
  deploy/terraform` after any HCL change.
- **Ask first:** a new dependency beyond `golang.org/x/oauth2` (already in `go.mod`); any prompt.
- **Never:** a confirmation step; a secret-shaped literal; a live cloud action by an agent;
  `--total-timeout`; editing `.github/workflows/`; a policy version bump to fence a release.
- `fugaro update` is the whole upgrade and safe with runs in flight: every task that changes an
  installed shape ships its convergence test from the previous release, and nothing a run in flight
  holds (its job, its account's grants, its records) changes under it.
- Rigor is `startup` for this repository; every task under `internal/credsvc/**`, IAM, Terraform or
  the agent's environment is reviewed at opus with an independent review.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A run reaches no other repository's bucket prefix, git token, workflow secret or brief — from N+1; in release N old shared accounts keep D4's write on `runs/` and `locks/` (D3611) | RS2a, RS2b, RS3, RS4, RS6, I-RS, Check 981 |
| A launcher names the job the policy maps the run's repository and workflow to, and the service refuses a ticket whose named job is not that mapping; which job actually runs it is the launcher's word (D3612), so a repository's runs trust the writers of its mapped entry's Dockerfiles and the people who may launch for it | RS1, RS7 |
| On an entry that bakes several repositories, a run can read the others' baked source; SECURITY.md says so | J6a |
| No repository-controlled process (agent, verify commands, `mise`, setup) obtains the job's token or the run's ticket | RS5, Check 981 |
| The one shared account holds no secret grant and no bucket grant | J2a, `TestSharedAccountHasNoGrants` |
| Old jobs and their accounts are untouched in release N, so runs in flight keep their grants | J2b (a new module), J4 |
| Runs on new jobs never read a cache an old job can write | RS3 (a new cache root, F20) |
| A teammate's release N−1 CLI still launches during release N | J4 (D3602) |
| A release N−1 or N reader validates every profile the policy holds | P1 (F8, F22) |
| Every job name carries a catalog entry, including the default | C-JOBNAME (F13) |
| An installation that skips the switch keeps its per-repository images and today's launches | IM7 writes a key only profile-job launches read; IM1, IM3–IM6 gated to N+1 after J5a |

## Slices

1. **run-scope**, inert until jobs switch: the service answers by run identity; old job accounts keep working.
2. **profile**, shippable alone.
3. **jobs** release N: new jobs beside the old, launches move (J4).
4. **N+1**: retirement (J5), the retired keys (P2), the per-repository image path (IM1, IM3–IM6), no reader needing `provider` (P3).
5. **N+2**: `provider` leaves the profile (P4).

## Tasks

### run-scope

#### RS0: the platform spike (U1, U2, U3)
- Acceptance: `docs/job-model/spike-rs0.md` records, from a run on the sandbox installation: (a) a way every process other than the runner cannot reach the metadata server while the runner can; (b) whether those processes can read the runner's environment; (c) whether the isolation can be enforced by the runner at run time rather than by the image; (d) a downscoped GCS token over one repository's `runs/`, `locks/`, `tokens/` and new cache prefixes that lists and writes there and nothing else.
- Files: `scripts/spike-run-scope.sh` (new), `docs/job-model/spike-rs0.md` (new).
- Interfaces: produces the mechanism RS3 and RS5 implement.
- Tests: `bash -n` and `shellcheck` on the script.
- Command: `bash -n scripts/spike-run-scope.sh && shellcheck scripts/spike-run-scope.sh`
- Red step: none (a spike); the script exits non-zero on each failed probe.
- Depends on: none.
- Commit: `job-model RS0: the run-scope platform spike`
- Reviewer tier: opus, independent review.
- Owner-run: `scripts/spike-run-scope.sh --project <sandbox project>`; paste its output into the PR.

#### C-RS: the run-scope contract
- Acceptance: the claim set (`repo`, `forge`, `workflow`, `context_repos`, `claude_account`, `purpose` = `code` | `review`, `job` = the profile job's name), the profile-job account's derived address, and the two answers (storage: `{token, expires_at, prefixes}`; git: by claims, no repository field in the request) are typed and documented; a stub serves the shapes.
- Files: `internal/identitywire/runscope.go` (new), `internal/identitywire/runscope_test.go` (new), `internal/credsvc/runscope_stub.go` (new), `docs/job-model/contract-run-scope.md` (new).
- Interfaces: consumed by RS2a, RS2b, RS4, RS6, RS7; RS1 and RS3 produce what it describes.
- Tests: `TestRunScopeWireShape`.
- Command: `go test ./internal/identitywire/ -run TestRunScopeWireShape -count=1`
- Red step: the test fails before the types exist.
- Depends on: none.
- Commit: `job-model C-RS: the run-scope contract`
- Reviewer tier: opus, independent review (`fugaro review --pr N`) before its consumers launch.

#### RS1: the ticket admits by claims (F4)
- Acceptance: `ticketAccountAdmitted` admits **only the profile-job account** (C-RS's derived address) for a repository the issuer's access check allows, and only when the ticket's `job` (the launcher's word, D3612) is the (profile, entry) the policy maps that repository and workflow to; today's shared and per-repository accounts admit exactly as before, so nothing widens in release N.
- Files: `internal/credsvc/identity_ticket.go`, `internal/credsvc/identity_scope.go`, `internal/credsvc/identity_ticket_test.go`.
- Interfaces: produces the claims and the profile-job account's derived address C-RS describes; J2a creates the account at that address.
- Tests: `TestTicketAdmitsProfileJobAccountByClaims`, `TestTicketRefusesJobNotMapped`, `TestOldAccountsUnchanged`.
- Command: `go test ./internal/credsvc/ -run 'TestTicketAdmitsProfileJobAccountByClaims|TestTicketRefusesJobNotMapped|TestOldAccountsUnchanged' -count=1`
- Red step: `TestTicketAdmitsProfileJobAccountByClaims` fails: the profile-job account is unknown.
- Depends on: none.
- Commit: `job-model RS1: the ticket admits by claims`
- Reviewer tier: opus, independent review.

#### RS2a: GitHub and review tokens by claims (F5, F6, F17)
- Acceptance: the claims' `repo` decides the repository a GitHub token is minted for; `purpose: review` gets the review set; `context_repos` get read tokens; no identity, no token.
- Files: `internal/credsvc/github.go`, `internal/credsvc/review.go`, `internal/credsvc/githubread.go`, `internal/credsvc/github_test.go`, `internal/credsvc/review_test.go`.
- Interfaces: consumes C-RS.
- Tests: `TestGitTokenFromClaims`, `TestReviewClaimGetsReadOnly`, `TestContextReposFromClaims`.
- Command: `go test ./internal/credsvc/ -run 'TestGitTokenFromClaims|TestReviewClaimGetsReadOnly|TestContextReposFromClaims' -count=1`
- Red step: `TestReviewClaimGetsReadOnly` fails: the review set is chosen by job account.
- Depends on: C-RS (interface).
- Commit: `job-model RS2a: GitHub tokens by the run's claims`
- Reviewer tier: opus, independent review.

#### RS2b: Bitbucket by claims
- Acceptance: the Bitbucket proxy scopes a call by the claims' `repo`, not the job-account pairing.
- Files: `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/scope.go`, `internal/credsvc/bitbucketproxy_test.go`.
- Interfaces: consumes C-RS.
- Tests: `TestBitbucketScopeFromClaims`.
- Command: `go test ./internal/credsvc/ -run TestBitbucketScopeFromClaims -count=1`
- Red step: fails: the pairing is by job account.
- Depends on: C-RS (interface).
- Commit: `job-model RS2b: Bitbucket by the run's claims`
- Reviewer tier: opus, independent review.

#### RS3: the storage token route (D3601, F18, F20)
- Acceptance: the service answers a run identity with a downscoped token over its repository's `runs/`, `locks/`, `tokens/` and a new cache root old jobs hold no grant on, by RS0's mechanism. A fake-backed test pins the requested boundary; Check 981 proves GCS enforces it.
- Files: `internal/credsvc/storagetoken.go` (new), `internal/credsvc/storagetoken_test.go` (new), `internal/credsvc/wire.go`, `deploy/terraform/gcp/modules/installation/credentials.tf` (object access on the runs bucket, D3613), `.claude/rules/credentials-service.md` (names that grant; owner-reviewed).
- Interfaces: produces the storage answer C-RS describes.
- Tests: `TestStorageTokenBoundary`.
- Command: `go test ./internal/credsvc/ -run TestStorageTokenBoundary -count=1`
- Red step: fails before the route exists.
- Depends on: RS0 (behaviour: the boundary's form is the spike's result).
- Commit: `job-model RS3: the storage token route`
- Reviewer tier: opus, independent review.

#### RS4: the runner claims first, then opens the bucket on the run token (F18)
- Acceptance: on a profile job the runner claims its identity before any bucket read, then reads `task.json` and everything else with the run's storage token, refreshed before expiry; the job's own credentials open nothing.
- Files: `internal/blobx/blobx.go`, `internal/cli/exec.go`, `internal/runner/runner.go`, `internal/blobx/blobx_token_test.go` (new).
- Interfaces: consumes C-RS's storage answer.
- Tests: `TestBucketOnRunToken`, `TestRunTokenRefresh`, `TestNoReadBeforeClaim`.
- Command: `go test ./internal/blobx/ ./internal/cli/ -run 'TestBucketOnRunToken|TestRunTokenRefresh|TestNoReadBeforeClaim' -count=1`
- Red step: `TestBucketOnRunToken` fails: the bucket opens on default credentials.
- Depends on: C-RS (interface).
- Commit: `job-model RS4: the runner's bucket on the run's token`
- Reviewer tier: opus, independent review.

#### RS5: repository-controlled code loses the job's token (F3, F15, F19)
- Acceptance: enforced by the runner at run time where RS0 allows; it holds against repository code run in a job, not against the entry's own Dockerfile writers, whom the entry's runs trust (F25): the agent, the verify commands, `mise` and any setup step run where they cannot reach the metadata server or read the runner's environment, by RS0's mechanism; the runner still can. A hermetic test pins the configuration; Check 981 proves the isolation.
- **Exception (2026-12-07, owner-accepted):** the one `mise install` of a bootstrapped job runs with the network namespace kept (`miseFence`, `KeepNetwork`), because a fence's own network namespace has no resolver and bootstrap could not download tools. The exception permits that; the PID and mount namespaces and the scrubbed environment stay. So repository-chosen code in `mise install` (backend scripts, `mise.toml` hooks; on a follow-up, the agent-written branch's config) can reach the metadata server (the job's token), the loopback git forward and the gateway: RS5's "mise must not reach the metadata server" does not hold for that call. Remedy of record, as a follow-up: a fenced egress proxy that refuses link-local and loopback, so mise keeps DNS and downloads and loses those three endpoints. Check 981 measures the fence of the agent, verify and setup processes, and states the exception rather than failing on it.
- Files: `internal/agent/env.go`, `internal/runner/gateway.go`, `internal/agent/env_always_test.go`, `images/base/Dockerfile` (only if RS0 finds the runner cannot enforce it alone).
- Interfaces: none.
- Tests: `TestChildProcessesIsolatedFromMetadata`, `TestChildEnvHasNoTicket`.
- Command: `go test ./internal/agent/ ./internal/runner/ -run 'TestChildProcessesIsolatedFromMetadata|TestChildEnvHasNoTicket' -count=1`
- Red step: `TestChildProcessesIsolatedFromMetadata` fails today.
- Depends on: RS0 (behaviour).
- Commit: `job-model RS5: repository code cannot reach the job's token`
- Reviewer tier: opus, independent review.

#### RS6: workflow secrets by claims (F16)
- Acceptance: `workflowsecrets.go` takes the workflow from the claims' `workflow`, not the job account.
- Files: `internal/credsvc/workflowsecrets.go`, `internal/credsvc/workflowsecrets_test.go`.
- Interfaces: consumes C-RS.
- Tests: `TestWorkflowSecretsFromClaims`.
- Command: `go test ./internal/credsvc/ -run TestWorkflowSecretsFromClaims -count=1`
- Red step: fails: the workflow is the job account's.
- Depends on: C-RS (interface).
- Commit: `job-model RS6: workflow secrets by the run's claims`
- Reviewer tier: opus, independent review.

#### RS7: the launcher and runner carry the claims (F26)
- Acceptance: `TicketRequest` carries `workflow`, `purpose` and `job`; `fugaro run` sends `code`, `fugaro review` sends `review`; the issuer refuses `purpose: code` to a launcher with read access only; the runner's claim reads them back.
- Files: `internal/identitywire/wire.go`, `internal/cli/launch_identity.go`, `internal/budget/token/token.go`, `internal/runner/identity_claim.go`, `internal/runner/identity_claim_test.go`.
- Interfaces: consumes C-RS.
- Tests: `TestTicketCarriesPurposeAndJob`, `TestReadOnlyLauncherRefusedCode`.
- Command: `go test ./internal/cli/ ./internal/runner/ -run 'TestTicketCarriesPurposeAndJob|TestReadOnlyLauncherRefusedCode' -count=1`
- Red step: `TestTicketCarriesPurposeAndJob` fails: the request has no purpose.
- Depends on: C-RS (interface).
- Commit: `job-model RS7: the claims travel from launcher to runner`
- Reviewer tier: opus, independent review.

#### I-RS: run-scope wired
- Acceptance: the stub is deleted; a fake-backed run on a profile job gets its git token, workflow secrets and bucket only for its repository and workflow, and is refused another's.
- Files: `internal/credsvc/runscope_stub.go` (deleted), `internal/credsvc/server.go`, `internal/cli/runscope_e2e_test.go` (new).
- Tests: `TestRunScopeEndToEnd`.
- Command: `go test ./internal/cli/ -run TestRunScopeEndToEnd -count=1`
- Red step: fails while the stub answers.
- Depends on: RS1, RS2a, RS2b, RS3, RS4, RS6, RS7.
- Commit: `job-model I-RS: run-scope wired`
- Reviewer tier: opus, independent review.

### profile

#### P1: a profile is cpu and memory (F8, F22)
- Acceptance: `JobProfile` is read for `cpu` and `memory` only; every profile the policy holds, including one created after P1, is written with `timeout_class`, `provider` and the other retired keys at their current or default values, so a release N−1 reader validates it.
- Files: `internal/config/config.go`, `internal/projectpolicy/profiles.go`, `internal/projectpolicy/profiles_test.go`, `schemas/project-layer.schema.json`.
- Tests: `TestProfileIsCPUAndMemory`, `TestOldReaderValidatesNewProfile`.
- Command: `go test ./internal/projectpolicy/ -run 'TestProfileIsCPUAndMemory|TestOldReaderValidatesNewProfile' -count=1`
- Red step: `TestProfileIsCPUAndMemory` fails: `timeout_class` is required.
- Depends on: none.
- Commit: `job-model P1: a profile is cpu and memory`
- Reviewer tier: standard.

#### P2: the retired keys leave the policy (release N+1, F8)
- Acceptance: `fugaro update` removes the five keys in place with no version bump (release N readers ignore them); a release N runner in flight still reads the policy.
- Files: `internal/projectpolicy/policy.go`, `internal/cli/update_profile_keys.go` (new), `internal/cli/update_profile_keys_test.go` (new).
- Tests: `TestUpdateRemovesRetiredProfileKeys`, `TestReleaseNReaderAfterRemoval`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRemovesRetiredProfileKeys|TestReleaseNReaderAfterRemoval' -count=1`
- Red step: `TestUpdateRemovesRetiredProfileKeys` fails: the keys are written.
- Depends on: J5a (behaviour: removal is release N+1's, once no release N−1 reader remains).
- Gate: not launched before release N is cut.
- Commit: `job-model P2: the retired profile keys leave the policy`
- Reviewer tier: standard.

#### P3: no reader needs a profile's provider (release N+1, F31)
- Acceptance: no reader requires or reads a profile's `provider`: `validProfiles` stops requiring it, and a workflow that names no profile runs on `standard` whatever its repository's forge (`ProjectJobDefaultProfile` takes no provider); `policy publish` stops requiring a `standard-<provider>` per forge; `fugaro update` writes only `standard` and leaves an existing `standard-<provider>` as an ordinary profile a workflow may still name. Every profile is still written with `provider`, so a release N reader in flight validates the policy.
- Files: `internal/projectpolicy/profiles.go`, `internal/projectpolicy/profiles_test.go`, `internal/runner/projectjob.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/project_profile.go`, `docs/project-layer.md`, `docs/design/update-in-flight.md`; re-verified at launch, since J5d deletes most of the provider's other readers.
- Tests: `TestProfileWithNoProviderIsValid`, `TestDefaultProfileIgnoresForge`, `TestReleaseNReaderValidatesProfileAfterP3`.
- Command: `go test ./internal/projectpolicy/ ./internal/runner/ -run 'TestProfileWithNoProviderIsValid|TestDefaultProfileIgnoresForge|TestReleaseNReaderValidatesProfileAfterP3' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestProfileWithNoProviderIsValid` fails: `providerRequired`.
- Depends on: J5d-b, JX9 (behaviour: no job name carries the provider).
- Gate: not launched before release N is cut.
- Commit: `job-model P3: no reader needs a profile's provider`
- Reviewer tier: standard.

#### P4: `provider` leaves the profile (release N+2, F31)
- Acceptance: `RetiredProfileKeys` gains `provider`, so `fugaro update` removes it from the published policy in place with no version bump; `JobProfile` loses the field, and a local config that still carries it loads with the key ignored (`jobProfileKeys` keeps accepting it) and has it removed by `update`; the schema drops it; N+2's notes say "run `fugaro update`".
- Files: `internal/projectpolicy/policy.go`, `internal/cli/update_profile_keys.go`, `internal/cli/update_profile_keys_test.go`, `internal/config/config.go`, `schemas/project-layer.schema.json`, `docs/releases/` (release N+2's notes).
- Tests: `TestUpdateRemovesProfileProvider`, `TestLocalConfigWithProviderLoads`, `TestReleaseN1ReaderAfterProviderRemoval`.
- Command: `go test ./internal/cli/ ./internal/config/ -run 'TestUpdateRemovesProfileProvider|TestLocalConfigWithProviderLoads|TestReleaseN1ReaderAfterProviderRemoval' -count=1`
- Red step: `TestUpdateRemovesProfileProvider` fails: the key is kept.
- Depends on: P3 (behaviour: no reader in flight requires it); P2 (one file: `update_profile_keys.go`).
- Gate: not launched before release N+1 is cut.
- Commit: `job-model P4: provider leaves the profile`
- Reviewer tier: standard.

### images (resumes docs/repo-image-removal, D3605)

Each IM task carries the matching repo-image-removal decisions (D1190–D1208) and re-verifies its file
list at launch. Multi-repository baking already exists (`bake_repos`, `repo_images`,
`imagebake.Root`), so D3607 needs a pin, not a build (F10).

#### IM2: a baked run on a profile job finds its checkout (D3607)
- Acceptance: a baked run on a profile job whose entry bakes several repositories finds its own under `imagebake.Root`.
- Files: `internal/runner/image.go`, `internal/runner/baked_checkout_test.go`.
- Tests: `TestBakedRunOnProfileJobFindsItsRepo`.
- Command: `go test ./internal/runner/ -run TestBakedRunOnProfileJobFindsItsRepo -count=1`
- Red step: the test is written first; if it passes, the task is the pin alone.
- Depends on: none. Commit: `job-model IM2: a baked run on a profile job finds its checkout`. Reviewer tier: standard.

#### IM7: update maps workflows to catalog entries (D3606 amended, D3608, D3609)
- Acceptance: for each workflow with `image:`, `dockerfile:` or `checkout: shared`, `fugaro update` adds or reuses a catalog entry folded by content and named after the Dockerfile path or workflow, never the repository, and records the workflow's entry under a new per-workflow key of the published project layer that only profile-job launches read (so release N's launches keep their images; `repo_images` is per repository and today's selector reads it, F29); a migrated entry **keeps tracking the repository's Dockerfile and context** (D3610); a folded entry tracks the first repository in canonical order on its default branch, and the others mapped to it trust that repository's writers (D3614); the build of each new entry is started so J4 finds it built; it also offers the `fugaro.yaml` cleanup diff (`image_name`, `baked` for `shared`, `resources:` and `rebuild:` dropped with the values named). Nothing has to be applied for runs to work; it asks nothing.
- Files: `internal/cli/update_job_model_migrate.go` (new), `internal/cli/update_job_model_migrate_test.go` (new), `internal/cli/image_catalog.go`, `internal/projectpolicy/policy.go` (the new per-workflow key), `schemas/project-layer.schema.json`.
- Tests: `TestUpdateMapsWorkflowImages`, `TestIdenticalSourcesFold`, `TestEntryNeverNamedAfterRepo`.
- Command: `go test ./internal/cli/ -run 'TestUpdateMapsWorkflowImages|TestIdenticalSourcesFold|TestEntryNeverNamedAfterRepo' -count=1`
- Red step: `TestUpdateMapsWorkflowImages` fails before the file exists.
- Depends on: P1 (one file: the project-layer schema).
- Commit: `job-model IM7: update maps workflows onto catalog entries`
- Reviewer tier: standard.

#### IM1: the retired workflow keys are ignored (N+1, F9 amended)
- Acceptance: `image:`, `dockerfile:`, `checkout: shared`, `resources:` and `rebuild:` decode and are ignored with one warning naming the catalog entry and profile the workflow runs on; `checkout` keeps `baked` and `clone` (D1191). An unmigrated branch still runs.
- Files: `internal/config/config.go`, `internal/config/validate.go`, `internal/config/config_test.go`, `schemas/fugaro.schema.json`.
- Tests: `TestRetiredWorkflowKeysWarn`. Command: `go test ./internal/config/ -run TestRetiredWorkflowKeysWarn -count=1`
- Red step: fails: the keys still drive the job.
- Depends on: J5a (behaviour: the keys stop mattering once per-repository jobs are gone). Gate: N+1.
- Commit: `job-model IM1: the retired workflow keys are ignored`. Reviewer tier: opus, independent review.

#### IM3: the deploy path loses the derived image (R4)
- Acceptance: no per-repository image, registry, build account, check job or Scheduler is planned.
- Files: `internal/infra/spec.go`, `deploy/terraform/gcp/modules/repo/build.tf`, `deploy/terraform/gcp/modules/repo/check.tf`, `deploy/terraform/gcp/modules/repo/registry.tf`, `internal/infra/spec_test.go`.
- Tests: `TestNoDerivedImagePlanned`. Command: `go test ./internal/infra/ -run TestNoDerivedImagePlanned -count=1`
- Red step: fails: a registry is planned.
- Depends on: J5a (behaviour: an installation still on per-repository jobs keeps their images); JX7 (one file: `spec.go`). Gate: N+1.
- Commit: `job-model IM3: no derived image is planned`. Reviewer tier: opus, independent review.

#### IM4: readiness asks the catalog (R5)
- Acceptance: readiness reads the shared registry only.
- Files: `internal/infra/readiness.go`, `internal/infra/readiness_catalog_test.go`.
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
- Acceptance: `plugin/skills/setup` and the docs name only catalog images; the managed gate drops the removed commands.
- Files: `plugin/skills/setup/SKILL.md`, `docs/checkout.md`, `docs/base-image.md`, `internal/cli/managed_gate.go`, `plugin/setup_skill_test.go`.
- Tests: the setup skill test and the Docs tests. Command: `go test ./plugin/ -run Setup -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the skill test fails on the removed command.
- Depends on: IM5 (behaviour). Commit: `job-model IM6: skills and docs name catalog images only`. Reviewer tier: opus (plugin skills).

### jobs

#### C-JOBNAME: the job name contract (F1, F13)
- Acceptance: `ProfileJobName(profile, entry string) string` (a new name: `ProjectJobName`'s triple stays for the per-account jobs until J5 and for the Batch backend) is documented — readable part, hash input, the default entry always present — and a stub with that signature lets J1 and J3 build before J2b.
- Files: `internal/backend/gcp/jobname_stub.go` (new), `internal/backend/gcp/jobname_test.go` (new), `docs/job-model/contract-job-name.md` (new).
- Tests: `TestProfileJobNameCarriesEntry`. Command: `go test ./internal/backend/gcp/ -run TestProfileJobNameCarriesEntry -count=1`
- Red step: fails before the file exists.
- Depends on: none. Commit: `job-model C-JOBNAME: the job name contract`. Reviewer tier: standard.

#### J1: the runner places a run by (profile, entry)
- Acceptance: on a profile job the runner matches `CLOUD_RUN_JOB` against `ProfileJobName` and takes repository, forge, workflow and purpose from its run identity only (no `job.Provider` or `job.Account` on a profile job); old jobs are placed as today.
- Files: `internal/runner/projectjob.go`, `internal/runner/project.go`, `internal/runner/runner.go`, `internal/runner/projectjob_test.go`.
- Tests: `TestRunnerPlacesByProfileEntry`. Command: `go test ./internal/runner/ -run TestRunnerPlacesByProfileEntry -count=1`
- Red step: fails: it matches the triple only.
- Depends on: C-JOBNAME (interface); I-RS (behaviour: the identity must carry the claims). Commit: `job-model J1: the runner places a run by profile and entry`. Reviewer tier: opus.

#### J2a: the one shared account (spec item 5)
- Acceptance: the installation root creates one profile-job service account with no secret grant and no bucket grant, only `run.invoker` on the credentials service; the per-account accounts are untouched.
- Files: `deploy/terraform/gcp/roots/installation/main.tf`, `deploy/terraform/gcp/roots/installation/variables.tf`, `deploy/terraform/gcp/roots/installation/tests/installation.tftest.hcl`, `internal/infra/spec.go`, `deploy/terraform/secret_readers_test.go`.
- Tests: `TestSharedAccountHasNoGrants` and the secret-readers guard. Command: `go test ./deploy/terraform/ -run 'TestSharedAccountHasNoGrants|TestSecretReaders' -count=1`
- Red step: `TestSharedAccountHasNoGrants` fails before the account exists.
- Depends on: I-RS (behaviour: an account with no grants works only once the service serves per run).
- Commit: `job-model J2a: one service account for profile jobs`. Reviewer tier: opus, independent review.

#### J2b: one job per (profile, entry) in a new module
- Acceptance: a new module `modules/profilejob`, wired into the installation root through `tfvars.go`, deploys a job per (profile defined in the policy) × (entry named in the project layer's mapping, plus the default entry) on J2a's account, with no `secret_env`, no forge env and Cloud Run's maximum timeout; `ProfileJobName` is real in `names.go`; `modules/project` and the jobs it deploys are unchanged in release N; a (profile, catalog entry) the configuration stops declaring is retired by `fugaro update` the way issue #3686 retires a dropped triple — the instance's addresses out of Terraform's state, the job through the Cloud Run API under the labels its own state row carries — instead of a plan whose apply fails on the deletion protection, and `RefuseProjectJobDeletes` refuses such a plan of either family.
- Files: `deploy/terraform/gcp/modules/profilejob/job.tf` (new), `deploy/terraform/gcp/modules/profilejob/variables.tf` (new), `deploy/terraform/gcp/modules/profilejob/versions.tf` (new), `internal/infra/profilejobs.go` (new), `internal/infra/profilejobs_test.go` (new), `internal/backend/gcp/names.go`, `internal/backend/gcp/jobname_stub.go`, `internal/infra/tfvars.go`, `internal/infra/retirejobs.go`, `internal/infra/retirejobs_test.go`, `internal/infra/projectjobs.go`, `internal/infra/installation.go`, `internal/infra/projectjobs_test.go`, `internal/infra/projectjobcarry_test.go`, `internal/cli/update_retire_jobs.go`, `internal/cli/update_retire_jobs_test.go`, `deploy/terraform/gcp/roots/installation/main.tf`, `deploy/terraform/gcp/roots/installation/variables.tf`, `deploy/terraform/terraform_test.go`, `docs/design/update-in-flight.md`.
- Tests: `TestOneJobPerProfileEntry`, `TestOldProjectJobsUnchanged`, `TestProfileJobRetirementsNameThePairTheDocumentDropped`, `TestUpdateRetiresAProfileJobTheConfigStoppedDeclaring`, `TestUpdateKeepsAProfileJobARunIsInFlightOn`, `TestProjectJobDeletesThisRunDidNotRetireAreRefused`, `TestTheProfileJobHoldsNothingAndProtectsItself` (the module's own text: one resource, nothing mounted, the maximum timeout, deletion protection and the three labels the retirement's delete checks). Command: `go test ./internal/infra/ -run 'TestOneJobPerProfileEntry|TestOldProjectJobsUnchanged' -count=1 && go test ./deploy/terraform/ -run TestTheProfileJobHoldsNothingAndProtectsItself -count=1`
- Red step: `TestOneJobPerProfileEntry` fails before the module exists.
- Depends on: J2a (behaviour: the account); P1 (behaviour: the profile shape).
- Commit: `job-model J2b: one job per profile and catalog entry`. Reviewer tier: opus, independent review.

#### J2c: goldens and guard tests
- Acceptance: the golden plans and the module guard tests describe both job families.
- Files: `scripts/gen-golden-plans.sh`, `internal/infra/tf/testdata/` (regenerated goldens), `internal/infra/tf/project_golden_test.go`, `deploy/terraform/terraform_test.go`.
- Tests: `TestGoldenInstallationHasOneProfileJobPerProfileEntry`, `TestSharedJobServedClassesMatchTheModule`. Command: `go test ./deploy/terraform/ ./internal/infra/tf/ -count=1`
- Red step: the profile axis's golden assertion — the pair of `TestGoldenInstallationHasOneProjectJobPerTriple`, which this task adds — fails until this task regenerates the goldens: J2b changed the installation root's plan and left the regeneration here, and `internal/infra/testdata/installation-budget-job.tfvars.json` declares its `profile_jobs` from J2b on. J2b's own tests pass with the goldens stale, because nothing compares a fresh plan against one.
- Depends on: J2b (behaviour: the goldens are its output). Commit: `job-model J2c: goldens for profile jobs`. Reviewer tier: standard.

#### J3: the launcher (F7)
- Acceptance: a launch on a switched installation targets `ProfileJobName(profile, entry)`; the per-execution timeout is `timeouts.total` plus `TaskTimeoutSlack`; a workflow with no profile uses the default; a (profile, entry) pair no job was deployed for is refused with the fix (`fugaro update`).
- Files: `internal/cli/project_job.go`, `internal/cli/run.go`, `internal/backend/gcp/run.go`, `internal/cli/project_job_test.go`.
- Tests: `TestLaunchTargetsProfileEntry`, `TestTimeoutFromWorkflow`. Command: `go test ./internal/cli/ -run 'TestLaunchTargetsProfileEntry|TestTimeoutFromWorkflow' -count=1`
- Red step: `TestTimeoutFromWorkflow` fails: it reads `timeout_class`.
- Depends on: C-JOBNAME (interface); IM7 (behaviour: the launcher reads the mapping IM7 records). Commit: `job-model J3: the launcher targets profile and entry`. Reviewer tier: standard.

#### I-JOBNAME: names wired
- Acceptance: the stub is gone; runner and launcher call J2b's `ProfileJobName`; launcher, runner and infra agree in one test.
- Files: `internal/backend/gcp/jobname_stub.go` (deleted), `internal/runner/projectjob.go`, `internal/cli/project_job.go`, `internal/cli/jobname_agree_test.go` (new).
- Tests: `TestLauncherRunnerInfraAgree`. Command: `go test ./internal/cli/ -run TestLauncherRunnerInfraAgree -count=1`
- Red step: fails while the stub answers.
- Depends on: J1, J2b, J3. Commit: `job-model I-JOBNAME: one job name everywhere`. Reviewer tier: standard.

#### J4: the switch in update (D3602, D3604 amended)
- Acceptance: `fugaro update` deploys the profile jobs and moves launches once launcher-does-not-mint, secrets-brokering's switch, the App key served by the service (#907) with KS16, and model-credentials-routing release 2 (without X6, X7, X9) are present; otherwise it skips the switch with the missing piece named. Each piece is read from the installation's own records; a read that fails skips the switch naming the failed read (an enforcement gate: an early switch would strip grants a run needs). Every mapped entry's image must be built. Old jobs and their accounts stay; one line says runs in flight are untouched.
- Files: `internal/cli/update_job_model.go` (new), `internal/cli/update_job_model_test.go` (new), `internal/cli/update_in_flight.go`, `internal/cli/update_in_flight_test.go`.
- Tests: `TestUpdateSwitchesJobs`, `TestUpdateSkipsWithMissingPiece`, the existing `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateSwitchesJobs|TestUpdateSkipsWithMissingPiece|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestUpdateSwitchesJobs` fails before the file exists.
- Depends on: I-JOBNAME, J2c, IM7, RS5, IM2 (behaviour each: what the switch turns on must exist). Commit: `job-model J4: update switches to profile jobs`. Reviewer tier: opus, independent review.

#### J5a: retirement of jobs (release N+1, D3602, F14, F21)
- Acceptance: `fugaro update` retires per-repository jobs and accounts, per-account jobs and review twins (`module "project"` and `"project_review"` in the root); a job with an execution running is skipped by `JobInFlight` with the count named; an installation at release N converges.
- Files: `internal/infra/retirejobs.go`, `internal/infra/retirejobs_test.go`, `internal/cli/update_retire_jobs.go`, `deploy/terraform/gcp/roots/installation/main.tf`.
- Tests: `TestUpdateRetiresOldJobs`, `TestRetireSkipsJobInFlight`, `TestConvergesFromReleaseN`. Command: `go test ./internal/infra/ ./internal/cli/ -run 'TestUpdateRetiresOldJobs|TestRetireSkipsJobInFlight|TestConvergesFromReleaseN' -count=1`
- Red step: `TestUpdateRetiresOldJobs` fails: they are kept.
- Depends on: J4 (behaviour). Gate: not launched before release N is cut.
- Commit: `job-model J5a: the old jobs retire`. Reviewer tier: opus, independent review.

#### J5b: the service forgets retired accounts
- Acceptance: the service stops admitting a per-repository, shared or review account **only once its job is gone** (a skipped busy job keeps its admission); `ReviewAccounts` and the `ReviewVariantSuffix` names go when none is left. Two halves are not this release's and are named where they land: the per-repository table keeps every row because no per-repository job is retired until J5c (J5c's acceptance drops the row with the job), and `ReviewAccounts`/`ReviewVariantSuffix` stay because a switch-off installation still deploys review twins and their service must still admit them (JX9 removes them with the review axis).
- Files: `internal/credsvc/review.go`, `internal/credsvc/identity_ticket.go`, `internal/cli/credentials_serve.go`, `internal/credsvc/review_test.go`.
- Tests: `TestAdmissionDropsOnlyForGoneJobs`. Command: `go test ./internal/credsvc/ ./internal/cli/ -run TestAdmissionDropsOnlyForGoneJobs -count=1`
- Red step: fails: a retired account is still admitted.
- Depends on: J5a (behaviour). Commit: `job-model J5b: the service forgets retired accounts`. Reviewer tier: opus, independent review.

#### J5c: no per-repository job is planned (F14, F30)
- Acceptance: `RepoSpec` plans no workflow job, job account or secret mount per repository; `modules/repo` keeps nothing a profile job needs; an installation at release N converges; the credentials service's per-repository table (`job_accounts`) loses the row of every per-repository job this step retires, the drop J5b left here.
- Files: `internal/infra/repo.go`, `deploy/terraform/gcp/modules/repo/workflows.tf`, `deploy/terraform/gcp/modules/repo/secrets.tf`, `internal/infra/repo_test.go`.
- Tests: `TestNoPerRepoJobPlanned`. Command: `go test ./internal/infra/ -run TestNoPerRepoJobPlanned -count=1`
- Red step: fails: a workflow job is planned.
- Depends on: JX7 (one file: `repo.go`). Commit: `job-model J5c: no per-repository job is planned`. Reviewer tier: opus, independent review.

#### J5d-a: the switch-off path goes (F1, F11, F30)
Split from J5d by the owner on 2026-12-07 (reconciliation.md): the old names have 61 call sites in 29 shipping files, all of them the path J5a keeps for an installation whose mapping is not whole. The ratchet slice of J5d merged (#5003: `TestOldJobNamesOnlyShrink`, which names the four names and the files that still carry them, and deletes nothing).
- Acceptance: nothing launches, places, admits or plans a per-repository or per-account job any more: the launcher's fallback for a workflow the mapping does not name, `ProjectJobModelSwitchOn`, `RepoRootOptions.NoPerRepoJobs`, and the legacy branches of the runner (`matchJobName`, `projectjob.go`), the Batch backend (`deployedJobName`, `perRepositoryJobAccount`), the credentials service's shared and review admission tables and the reporting commands go; the update retires what it kept for a run in flight (`RefuseProjectJobDeletes` defers, as the repository root's `tf.Deferred` does) with a test that an installation at the previous release converges.
- Files: `internal/cli/project_job.go`, `internal/cli/launch_budget.go`, `internal/cli/doctor.go`, `internal/cli/doctor_brokering.go`, `internal/cli/history.go`, `internal/infra/spec.go`, `internal/infra/repo.go`, `internal/infra/tfvars.go`, `internal/backend/batch/`, `internal/backend/gcp/run.go`, `internal/runner/projectjob.go`, `internal/credsvc/review.go`, `internal/credsvc/server.go`; `TestOldJobNamesOnlyShrink`'s list shrinks with them.
- Tests: the launcher, runner and credentials-service tests that pin the removed branches change with them; `TestOldJobNamesOnlyShrink`. Command: `go build ./... && go test ./internal/backend/gcp/ -run TestOldJobNamesOnlyShrink -count=1`
- Red step: fails: the callers exist.
- Depends on: JX9, J5c (behaviour: nothing plans with them). Launched by plan edges after the 0.36.0 release. Commit: `job-model J5d-a: the switch-off path goes`. Reviewer tier: opus, independent review.

#### J5d-b: the four old names and the project module go (F1, F11, F30)
- Acceptance: `JobName`, `ServiceAccountID`, `ProjectJobName` and `ProjectServiceAccountID` are deleted; `modules/project` and `internal/infra/projectjobs.go` are deleted, its survivors (`SharedJobProvider`, `ProjectJobImage`, `CredentialsServiceServesProfile`, `RefuseProjectJobDeletes`, the implicit review profile) relocated first.
- Files: `internal/backend/gcp/names.go`, `internal/cli/accounts_add.go`, `internal/cli/accounts_add_converge.go`, `internal/cli/accounts_rm.go`, `internal/cli/updatewarn.go`, `internal/infra/projectjobs.go` (deleted), `deploy/terraform/gcp/modules/project/` (deleted), `internal/backend/gcp/names_old_test.go` (replaced by `TestNoOldJobNames`).
- Tests: `TestNoOldJobNames`. Command: `go build ./... && go test ./internal/backend/gcp/ -run TestNoOldJobNames -count=1`
- Red step: fails: the functions exist.
- Depends on: J5d-a (behaviour: nothing calls the names or deploys the module), JX9 (one file: `names.go`). Commit: `job-model J5d-b: the old job names go`. Reviewer tier: opus, independent review.

#### JX6: no caller derives a job per account (model-credentials-routing X6, handed over)
- Acceptance: as X6: no command or doctor report derives a job, an account or a secret per named account; `doctor` reports a still-deployed per-account job as one `update` retires.
- Files: `internal/cli/run.go`, `internal/cli/cloud.go`, `internal/cli/doctor.go`, `internal/cli/doctor_brokering.go`, `internal/cli/launch_budget.go`, `internal/cli/project_job.go`, `internal/cli/image_refresh_steps.go`, `internal/cli/init.go`.
- Tests: `TestNoCallerDerivesAJobPerAccount`. Command: `go test ./internal/cli/ -run TestNoCallerDerivesAJobPerAccount -count=1`
- Red step: fails: `run.go` still derives one.
- Depends on: J5a (behaviour). Commit: `job-model JX6: no caller derives a job per account`. Reviewer tier: opus, independent review.

#### JX7: the infra plans no job per account (X7, handed over)
- Acceptance: as X7: nothing plans a job, account or secret per named account.
- Files: `internal/infra/repo.go`, `internal/infra/tfvars.go`, `internal/infra/retire.go`, `internal/infra/readiness.go`, `internal/infra/spec.go`, `internal/infra/retire_variants_test.go` (new).
- Tests: `TestNoJobPerAccount`. Command: `go test ./internal/infra/ -run TestNoJobPerAccount -count=1`
- Red step: fails: a variant is planned.
- Depends on: JX6 (behaviour: the plan may drop it once nothing calls it). Commit: `job-model JX7: the infra plans no job per account`. Reviewer tier: opus, independent review.

#### JX9: `WorkflowVariant` goes (X9, handed over, both backends)
- Acceptance: as X9: `WorkflowVariant` and its names leave both backends, the account config, the sweeper and the runner; `credsvc.ReviewAccounts` and `credsvc.ReviewVariantSuffix` go here too, with the review axis — the half J5b's acceptance left for the release that no longer deploys a review twin.
- Files: `internal/backend/gcp/names.go`, `internal/backend/batch/names.go`, `internal/config/claude_accounts.go`, `internal/budget/sweep.go`, `internal/runner/projectjob.go`, `internal/credsvc/review.go`, `internal/credsvc/server.go`, `internal/credsvc/identity_ticket.go`, `internal/cli/credentials_serve.go`, `internal/backend/gcp/names_variant_test.go` (new).
- Tests: `TestNoWorkflowVariant`. Command: `go test ./internal/backend/gcp/ -run TestNoWorkflowVariant -count=1`
- Red step: fails: the function exists.
- Depends on: JX7, J5b (behaviour: nothing plans or admits with it). Commit: `job-model JX9: WorkflowVariant goes`. Reviewer tier: opus, independent review.

#### J6a: release N's security text and notes
- Acceptance: SECURITY.md states the run identity as the boundary, that the launcher chooses the job (D3612), that a run trusts its entry's Dockerfile writers (F25), that baked repositories on one entry can read each other's source, D3611's release-N exposure, and that a run's timeout is its own `timeouts.total` with no per-profile ceiling (F24); the website page is regenerated with `go run ./internal/clidoc`; release N's notes say "run `fugaro update`" and what it prints.
- Files: `SECURITY.md`, `website/content/security.md` (regenerated), `docs/bucket-iam/spec.md`, `docs/releases/` (release N's notes), `website/data/release-summaries.yaml`.
- Tests: Docs and website security tests. Command: `go run ./internal/clidoc && go test ./internal/cli/ -run 'Docs' -count=1`
- Red step: `docs_website_security_test.go` fails until regenerated.
- Depends on: J4. Commit: `job-model J6a: security text and release N notes`. Reviewer tier: opus.

#### J6b: release N+1's notes
- Acceptance: SECURITY.md drops D4's widening; N+1's notes say "run `fugaro update`", the retirements it names and the warnings for retired `fugaro.yaml` keys.
- Files: `SECURITY.md`, `website/content/security.md` (regenerated), `docs/releases/` (release N+1's notes), `website/data/release-summaries.yaml`.
- Tests: as J6a. Command: `go run ./internal/clidoc && go test ./internal/cli/ -run 'Docs' -count=1`
- Red step: the D4 sentence test fails until updated.
- Depends on: JX9, J5d-b, P2, P3, IM6 (behaviour: the notes describe them); J6a (one file: `SECURITY.md`). Commit: `job-model J6b: release N+1 notes`. Reviewer tier: opus.

#### CK: the owner's check scripts
- Acceptance: `scripts/check-980.sh` and `scripts/check-981.sh` run each check with one command and print PASS or FAIL per step; `docs/gcp-live-checklist.md` has rows 980 and 981.
- Files: `scripts/check-980.sh` (new), `scripts/check-981.sh` (new), `docs/gcp-live-checklist.md`.
- Tests: `bash -n` and `shellcheck` on both; Docs tests. Command: `bash -n scripts/check-980.sh && bash -n scripts/check-981.sh && shellcheck scripts/check-980.sh scripts/check-981.sh && go test ./internal/cli/ -run Docs -count=1`
- Red step: none (scripts); the Docs census fails until the checklist rows exist.
- Depends on: I-RS (behaviour: the probes name its routes). Commit: `job-model CK: Checks 980 and 981 as scripts`. Reviewer tier: standard.

## Parallel execution

### Levels

| Level | Tasks |
| --- | --- |
| 0 | RS0, C-RS, RS1, P1, IM2, C-JOBNAME |
| 1 | RS2a, RS2b, RS3 and RS5 (after RS0's owner run), RS4, RS6, RS7, IM7 |
| 2 | I-RS, J3 |
| 3 | J1, J2a, CK |
| 4 | J2b |
| 5 | J2c, I-JOBNAME |
| 6 | J4 |
| 7 | J6a |
| N+1 | J5a; then J5b, JX6, P2, IM1; then JX7; then JX9, J5c, IM3; then J5d-a; then J5d-b, IM4, IM5; then IM6, P3; then J6b |
| N+2 | P4 |

### Edges broken and kept

- Broken by **C-RS**: RS2a ← RS1, RS2b ← RS1, RS6 ← RS1 and RS7 ← RS1 (each needs the claim shape, not the admission), RS4 ← RS3 (the runner needs the storage answer's shape, not the route); **I-RS** joins them.
- Broken by **C-JOBNAME**: J1 ← J2b and J3 ← J2b (runner and launcher need the name function, not the deployed jobs); **I-JOBNAME** joins them.
- Kept: RS3, RS5 ← RS0 (the mechanism is the spike's result); IM7 ← P1 (one file: the schema); J3 ← IM7 (the launcher reads the mapping IM7 records); J1, J2a ← I-RS (no grants are safe only once the service serves per run); J2b ← J2a, P1; J2c ← J2b (goldens are its output); CK ← I-RS; J4 ← I-JOBNAME, J2c, IM7, RS5, IM2; J5a, J6a ← J4; J5b, JX6, P2, IM1, IM3 ← J5a; JX7 ← JX6; JX9 ← JX7, J5b; J5c ← JX7 (one file: `repo.go`); J5d ← JX9 (one file: `names.go`), J5c; IM4, IM5 ← IM3; IM6 ← IM5; J6b ← JX9, J5d, P2, P3, IM6, J6a; P3 ← J5d, JX9; P4 ← P3, P2 (one file: `update_profile_keys.go`). Release N+1's order also keeps one writer per file at each step (`spec.go`: JX7 then IM3; `repo.go`: JX7 then J5c; `names.go`: JX9 then J5d).

### Gain

Seven edges broken by two contracts; the critical path's weight goes from 20 to 19.5 at fourteen tasks (`fugaro plan graph`); most of the path is release N+1's ordered steps.

### Shared files

| File | Writers (level) |
| --- | --- |
| `internal/credsvc/identity_ticket.go` | RS1 (0), J5b (N+1 step 2), JX9 (N+1 step 4) |
| `internal/credsvc/review.go` | RS2a (1), J5b (N+1 step 2), JX9 (N+1 step 4), J5d-a (N+1 step 5) |
| `internal/credsvc/server.go` | JX9 (N+1 step 4), J5d-a (N+1 step 5) |
| `internal/cli/credentials_serve.go` | J5b (N+1 step 2), JX9 (N+1 step 4) |
| `internal/infra/spec.go` | J2a (3), JX7 (N+1 step 3), IM3 (N+1 step 4) |
| `internal/infra/tfvars.go` | J2b (4), JX7 (N+1 step 3), J5d-a (N+1 step 5) |
| `deploy/terraform/gcp/roots/installation/main.tf` | J2a (3), J2b (4), J5a (N+1 step 1) |
| `internal/runner/projectjob.go` | J1 (3), I-JOBNAME (5), JX9 (N+1 step 4), J5d-a (N+1 step 5), P3 (N+1 step 7) |
| `internal/runner/runner.go` | RS4 (1), J1 (3) |
| `internal/cli/project_job.go` | J3 (2), I-JOBNAME (5), JX6 (N+1 step 2), J5d-a (N+1 step 5) |
| `internal/backend/gcp/names.go` | J2b (4), JX9 (N+1 step 4), J5d-b (N+1 step 6) |
| `internal/infra/repo.go` | JX7 (N+1 step 3), J5c (N+1 step 4), J5d-a (N+1 step 5) |
| `internal/config/config.go` | P1 (0), IM1 (N+1 step 2), P4 (N+2) |
| `internal/projectpolicy/policy.go` | IM7 (1), P2 (N+1 step 2), P4 (N+2) |
| `schemas/project-layer.schema.json` | P1 (0), IM7 (1), P4 (N+2) |
| `internal/infra/readiness.go` | JX7 (N+1 step 3), IM4 (N+1 step 6) |
| `internal/infra/retirejobs.go` | J2b (4), J5a (N+1 step 1) |
| `deploy/terraform/terraform_test.go` | J2b (4), J2c (5) |
| `SECURITY.md` | J6a (7), J6b (N+1 last) |

### Contract changes anticipated

- **R-RS-claims**: if RS0 shows the storage answer needs another field; reaches RS3, RS4.
- **R-JOBNAME-default**: if the default entry's name is not stable across `update`; reaches J1, J2b, J3.

## The graph read

`fugaro plan graph --plan docs/job-model/implementation-plan.md` reads it with no refusal: 7 edges broken, 38 kept, 6 tasks added (two contracts, two integrations, two anticipated changes), 14 levels counting release N+1's steps. Critical path: C-RS → RS2a → I-RS → J2a → J2b → I-JOBNAME → J4 → J5a → JX6 → JX7 → IM3 → IM5 → IM6 → J6b; bottleneck C-RS. RS0 is owner-run beside the path: RS3 and RS5 wait on its result.

## Checks the plan takes

- **Check 980** (owner-run, `scripts/check-980.sh`, after release N and again after N+1, installation `fugaro`): `fugaro update` from the previous release converges; a run launched before the update finishes; new runs land on `fugaro-p-<profile>-<entry>`.
- **Check 981** (owner-run, `scripts/check-981.sh`, sandbox installation): a run cannot read another repository's prefixes, mint a token or read a secret for another repository, and no repository-controlled process reaches the job's token or the ticket; a ticket whose named job is not the policy's mapping is refused at issue.

## After-deploy steps

None beyond `fugaro update`; J6a, J6b and P4 write `### For operators` for their releases.

## Hand-over

This pull request marks model-credentials-routing X6, X7 and X9 as handed over whole (JX6, JX7,
JX9 here, including X9's Batch names), and adds or moves the `docs/status.md` rows of job-model and
repo-image-removal.

## Considered and declined

- Mapping a workflow's `resources:` to a profile by size (D3609 declined).
- Dropping `checkout: baked` (D3603 declined).
- Retiring old jobs in the switch release (D3602).
- Mixing job models per repository (D3604).
- Building multi-repository baking: it exists (F10).
- Deleting a job with an execution running (F21: `JobInFlight` stays).
- Refusing the retired `fugaro.yaml` keys (F9 amended: they are ignored with a warning).
- Snapshotting a repository's Dockerfile into an owner-owned entry (D3610 declined).
- One service account per catalog entry, so the service could check the running job (D3612 declined).
- Folding identical sources only within one repository (D3614 declined).
- A per-profile timeout ceiling (F24: the timeout is the run's, owner's ruling).
- Closing release N's old-account exposure with a new runs root (D3611 declined).
