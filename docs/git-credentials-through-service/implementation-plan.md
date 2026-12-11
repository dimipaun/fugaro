# Implementation plan: every git credential goes through the credentials service

**Status: plan only; nothing is implemented; no task approved.** Each task needs the owner's explicit go before any run starts. Every task is a security path (`internal/credsvc`, `internal/creds`, git providers, Terraform IAM and mounts, write guards, `SECURITY.md`, `.claude/rules`): each gets an independent security review (`fugaro review --pr N`), and landing needs the owner's word.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where they differ. D3900–D3908 were answered by the owner on 2026-12-09 and D3909–D3910 on 2026-12-10; D3903 and D3908 are not the recommendation (person Bitbucket reads go through the proxy and the read consumer goes; the act route carries state saves too); D3900 (Bitbucket only) and D3907 (the operators) were amended after review and confirmed.

Two releases (D3906): **release 1** (G1–G16b, G20, G20d, G25) moves every reader and writer onto the service, copies stored values into its bundle and takes the App key's mount and accessor off every job (the owner's ruling of 2026-12-12: older installations rebuild their job images eagerly, which `fugaro update` does on the release's base image); the Secret Manager copies stay in place, unread; **release 2** (G20b, G20c, G20e, G21–G24) removes them, the read consumer and the git names of `secrets set`.

## Conventions every task follows

- Rules: `CLAUDE.md` (the `fugaro update` and runs-in-flight HARD RULEs, "A field never changes meaning", "The concepts stay orthogonal", "Independent components ignore what they do not know", "A skip or refusal says its real cause", laconic messages), `.claude/rules/credentials-service.md`, `.claude/rules/terraform.md`, `.claude/rules/tests.md`. Pointers, not copies.
- **Always:** a failing test first; one commit per task; the pull request names its `G#` and `D#`; the task's targeted tests plus `go build ./... && gofmt -l . && go vet ./...`; the Docs filter and plugin tests when a pinned sentence or a skill line changes (F16); a new person route gets cross-class tests (a run, build, review, verifier and orchestrator caller refused on it, and a person refused on the run and build routes).
- **Ask first:** widening a person route beyond R5, R8 or the check route's answer; a new IAM grant; a wire-format version bump.
- **Never:** a secret-shaped literal in a test; a raw git credential in any message, log or error (a test drives the real opener, F4); a live cloud action by an agent; `.github/workflows`; `--total-timeout`; an edit outside the task's Files.

## Global constraints and review focus

| Failure mode | Pinned by |
| --- | --- |
| No raw git credential leaves the service, to a person or a job | G1, G2, G3, G11, G20 |
| A person route acts only on a repository in the inventory and audits each request, failing closed | G1, G2, G3 |
| A person proxy request can only read | G1 |
| The act route admits the operators only (person audiences, D3909), writes only `fugaro/starter-fugaro-yaml` or `fugaro/state-<stamp>`, create-only, never a run branch, ten per hour per repository | G2 |
| An agent session is refused by the CLI before it calls the act route | G7 |
| The coordinator keeps its narrow permission set, and settles through the service | G1b, G10, G10b |
| A workspace service refuses a person request | G1 |
| A second update copies nothing | G14 |
| A run in flight on release N-1 still admits and finishes: the node keeps `proxy: true` | G12, Check 1102 |
| A machine that has not run update still loads its config: the `proxy` field stays declared | G12b |
| A state save writes only under the node's `reports_commit` | G2, G7 |
| Two repositories never fold to one token name | G14 |
| `fugaro update` alone migrates: values copied, `proxy` key removed, copies retired, one line each, skips naming their cause | G13a, G14, G21 |
| Both a bundle value and a copy: the bundle wins, one line | G14 |
| The service unreachable: a run halts (D143); a local command fails at once naming `fugaro doctor` (R6) | G4, G7, G8 |

## Slice 1 (release 1): the service routes

### G1: person reads through the Bitbucket proxy (tier medium)
- Acceptance: a person (`VerifyPersonCaller`) or the coordinator (`VerifyReadCaller`) reaches the proxy prefix for one repository in the inventory, marked by its own header, dispatched in `aheadOfTheSharedParse` and in `ServeHTTP` in agreement (`TestInstallationScopeIsTodaysBehaviour` updated), refusing run-identity headers by name, and refused by a workspace service (R10); `gitproxy` gains read calls (file contents, branch list, refs) for that class only, a run's admission unchanged; each request is audited with caller and repository (R5).
- Files: `internal/credsvc/bitbucketproxy_person.go` (new), `internal/credsvc/bitbucketproxy_person_test.go` (new), `internal/credsvc/scope_installation.go`, `internal/credsvc/scope_workspace.go`, `internal/credsvc/server.go`, `internal/gitproxy/rules.go`.
- Tests: `TestPersonProxyReadsContents`, `TestPersonProxyRefusesWrite`, `TestPersonProxyRefusesRepoOutsideInventory`, `TestPersonProxyRefusesRunHeaders`, `TestPersonProxyCrossClass`, `TestWorkspaceServiceRefusesPerson`, `TestRunProxyAdmitsNoNewCall`, `TestInstallationScopeIsTodaysBehaviour`.
- Command: `go test ./internal/credsvc/ ./internal/gitproxy/ -run 'TestPersonProxy|TestWorkspaceServiceRefusesPerson|TestRunProxyAdmitsNoNewCall|TestInstallationScopeIsTodaysBehaviour' -count=1`.
- Red step: `TestPersonProxyReadsContents` fails while the prefix needs a run or build identity and `/src/` is not a named call.
- Depends on: none.
- Commit: `credsvc: a person reads a Bitbucket repository through the proxy (D3903)`.
- Reviewer tier: opus, independent review.

### G1b: the coordinator's GitHub read (tier small)
- Acceptance: the coordinator is admitted to `GitHubReadPath` as its own class (`VerifyReadCaller`), minting `CoordinatorTokenPermissions`, never the person set (R2).
- Files: `internal/credsvc/githubread.go`, `internal/credsvc/auth.go`, `internal/credsvc/githubread_coordinator_test.go` (new).
- Tests: `TestCoordinatorGitHubReadIsNarrow`, `TestCoordinatorNotAPerson`.
- Command: `go test ./internal/credsvc/ -run 'TestCoordinatorGitHubRead|TestCoordinatorNotAPerson' -count=1`.
- Red step: `TestCoordinatorGitHubReadIsNarrow` fails while the coordinator is refused.
- Depends on: none.
- Commit: `credsvc: the coordinator reads GitHub with its own set`.
- Reviewer tier: opus, independent review.

### G1c: the person proxy client (tier small)
- Acceptance: `bitbucket.PersonProxy` opens a Bitbucket provider whose requests go to the proxy prefix with the caller's ID token and never an upstream token.
- Files: `internal/gitprov/bitbucket/personproxy.go` (new), `internal/gitprov/bitbucket/personproxy_test.go` (new).
- Tests: `TestPersonProxyClientSendsIDTokenOnly`, `TestPersonProxyClientReadsContents`.
- Command: `go test ./internal/gitprov/bitbucket/ -run TestPersonProxyClient -count=1`.
- Red step: the contents test fails with no client.
- Depends on: G1 (its test drives the real handler).
- Commit: `bitbucket: the person proxy client`.
- Reviewer tier: opus, independent review.

### G2: the Bitbucket act route (tier large)
- Acceptance: the route of R8: the operators only, by the person audiences as `VerifyPersonCaller` (D3909), the bundle's narrowest covering token used inside the service; a starter pushes `fugaro.yaml` on `fugaro/starter-fugaro-yaml` in a repository of the inventory; a state save pushes under the node's `reports_commit.dir` on `fugaro/state-<stamp>` in its `reports_commit.repo`, read by the service from the published node; create-only, base the default branch, the pull request opened or returned; ten writes per hour per repository per instance, in memory, as `MergeMintPath`; fail-closed audit naming person, repository and act. Its client lives in `internal/creds` like `labelclient.go` (D3900, D3907, D3908).
- Files: `internal/credsvc/personact.go` (new), `internal/credsvc/personact_test.go` (new), `internal/creds/personact.go` (new), `internal/creds/personact_test.go` (new), `internal/credsvc/server.go`.
- Tests: `TestPersonActOpensStarterPullRequest`, `TestPersonActStateSaveUnderReportsCommit`, `TestPersonActRefusesOtherStateRepo`, `TestPersonActRefusesNonOperator`, `TestPersonActAdmitsGcloudAudience`, `TestPersonActRefusesRunIdentity`, `TestPersonActRefusesRunBranch`, `TestPersonActRefusesExistingBranch`, `TestPersonActRateLimited`, `TestPersonActAuditFailsClosed`, `TestPersonActCrossClass`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run TestPersonAct -count=1`.
- Red step: `TestPersonActOpensStarterPullRequest` fails with no route.
- Depends on: G1 (one file: `server.go`).
- Commit: `credsvc: a person's Bitbucket push is the service's act (D3900)`.
- Reviewer tier: opus, independent review.

### G3: the App and token check route (tier medium)
- Acceptance: a person route answers the App's installations, and per repository its permissions (signed inside the service; U4), and per bundle Bitbucket token whether Bitbucket accepts it and what it covers; no value is returned; audited; the token probe is limited to six per hour per installation per instance, in memory (D3902).
- Files: `internal/credsvc/personcheck.go` (new), `internal/credsvc/personcheck_test.go` (new), `internal/creds/personcheck.go` (new), `internal/creds/personcheck_test.go` (new), `internal/credsvc/server.go`.
- Tests: `TestPersonCheckListsInstallations`, `TestPersonCheckReportsAppPermissions`, `TestPersonCheckProbesBitbucketTokens`, `TestPersonCheckReturnsNoValue`, `TestPersonCheckAudited`, `TestPersonCheckProbeRateLimited`, `TestPersonCheckCrossClass`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run TestPersonCheck -count=1`.
- Red step: the installations test fails with no route.
- Depends on: G2 (one file: `server.go`).
- Commit: `credsvc: the App and token checks are the service's (D3902)`.
- Reviewer tier: opus, independent review.

### G25: the label route uses the bundle's token (tier small)
- Acceptance: `labelroute_bitbucket.go` acts with the bundle's narrowest covering token (the proxy's selection) instead of a read-consumer mint (D3903, F8).
- Files: `internal/credsvc/labelroute_bitbucket.go`, `internal/credsvc/labelroute_bitbucket_test.go`.
- Tests: `TestBitbucketLabelUsesBundleToken`.
- Command: `go test ./internal/credsvc/ -run TestBitbucketLabel -count=1`.
- Red step: fails while `MintAccessToken` is called.
- Depends on: none.
- Commit: `credsvc: Bitbucket labels use the bundle's token`.
- Reviewer tier: opus, independent review.

## Slice 2 (release 1): every caller on the service

### G4: reads in `openRepoProvider` (tier small)
- Acceptance: `bitbucketProviderEnv` and the unserved arm of `githubProviderEnv` read no secret (F2, F12); `openRepoProvider` opens Bitbucket through `bitbucket.PersonProxy` and GitHub through the service; a service that cannot be reached fails in one line naming `fugaro doctor` (R6).
- Files: `internal/cli/catalog_provider.go`, `internal/cli/catalog_provider_service_test.go` (new).
- Tests: `TestCatalogReadBitbucketThroughService`, `TestCatalogReadReadsNoSecret`, `TestCatalogReadGitHubUnservedReadsNoKey`, `TestCatalogReadServiceDownOneLine`.
- Command: `go test ./internal/cli/ -run 'TestCatalogRead' -count=1`.
- Red step: `TestCatalogReadReadsNoSecret` fails while `readSecretValue` is called.
- Depends on: G1c.
- Commit: `cli: repositories are read through the service`.
- Reviewer tier: opus, independent review.

### G5: read-token callers move to the proxy client (tier medium)
- Acceptance: `serviceReadAtTheForge`, review verify's `serviceReadProvider`, `update_repos_read.go` and followups' agent arm use `bitbucket.PersonProxy`, not `ServiceReadTokens`; a service that cannot be reached fails in one line naming `fugaro doctor` (R6).
- Files: `internal/cli/project_job.go`, `internal/cli/reviewverify.go`, `internal/cli/update_repos_read.go`, `internal/cli/followups.go`, `internal/cli/service_read_proxy_test.go` (new).
- Tests: `TestServiceReadsUseThePersonProxy`, `TestServiceReadsServiceDownOneLine`.
- Command: `go test ./internal/cli/ -run 'TestServiceReadsUseThePersonProxy|TestServiceReadsServiceDownOneLine' -count=1`.
- Red step: fails while a caller names `ServiceReadTokens`.
- Depends on: G1c.
- Commit: `cli: person Bitbucket reads go through the proxy (D3903)`.
- Reviewer tier: opus, independent review.

### G6a: the orchestrator reads git through the service (tier medium)
- Acceptance: the orchestrator class (`VerifyOrchestrator`, the service's own audience) is admitted on the GitHub read mint, minted `CoordinatorTokenPermissions` (pull requests and metadata, read), and on the Bitbucket proxy's person half for `pr_read` alone; every other call is refused `call_not_allowed`. Repository scope, run-identity refusal, audit line before the token or the upstream call, the second line on a failure and the service's 503 refusals are the existing routes' (R3, owner ruling 2026-12-11).
- Files: `internal/credsvc/githubread.go`, `internal/credsvc/bitbucketproxy_person.go`, `internal/credsvc/orchestratorread_test.go` (new). No client changes: triage uses `github.ServiceReadTokens` and `bitbucket.PersonProxy` with the daemon's identity token.
- Tests: `TestOrchestratorGitHubReadIsNarrowAndAudited`, `TestOrchestratorGitHubReadRefusals`, `TestOrchestratorProxyReadsOnePullRequest`, `TestOrchestratorProxyRefusesEverythingElse`.
- Command: `go test ./internal/credsvc/ -count=1`.
- Red step: `TestOrchestratorGitHubReadIsNarrowAndAudited` fails with the orchestrator refused as `unverified_job_identity`.
- Depends on: G1 (one file: `bitbucketproxy_person.go`), G1b (one file: `githubread.go`).
- Commit: `credsvc: the orchestrator reads git through the service (G6a)`.
- Reviewer tier: opus, independent review.

### G6: environment-only readers (tier small)
- Acceptance: `image_survey.go` and `checkoutJobRepos` open providers through `openRepoProvider`; the orchestrator's triage reads through the orchestrator class's reads (G6a); none reads an exported key (R3).
- Files: `internal/cli/orchestrator_triage.go`, `internal/cli/image_survey.go`, `internal/cli/update_jobimages.go`, `internal/cli/env_readers_test.go` (new).
- Tests: `TestEnvReadersIgnoreExportedKeys`, `TestTriageReadsAsTheOrchestrator`.
- Command: `go test ./internal/cli/ -run 'TestEnvReadersIgnore|TestTriageReadsAs' -count=1`.
- Red step: `TestEnvReadersIgnoreExportedKeys` fails while `OpenProvider(os.Environ())` is called.
- Depends on: G4 (uses the Bitbucket arm of `openRepoProvider`), G6a (the orchestrator is admitted on the reads).
- Commit: `cli: no command reads a git key from the environment`.
- Reviewer tier: opus, independent review.

### G7: Bitbucket enroll starter and state save through the act route (tier medium)
- Acceptance: the Bitbucket starter and a Bitbucket state save call the act client and read no secret; a state save whose effective designation differs from the node's `reports_commit` is refused in one line naming `fugaro project policy publish`; GitHub keeps the person's login; `agentMarker` refusals stay before the call; the refusal names the service, not `secrets set` (D3900, D3908, R8); service down fails in one line (R6).
- Files: `internal/cli/project_enroll_starter.go`, `internal/cli/workspace_state.go`, `internal/cli/workspace_wiring.go`, `internal/cli/project_enroll_starter_test.go`, `internal/cli/workspace_state_service_test.go` (new).
- Tests: `TestEnrolStarterBitbucketThroughService`, `TestEnrolStarterAgentRefusedBeforeService`, `TestStateSaveBitbucketThroughService`, `TestStateSaveLocalDesignationRefused`, `TestStateSaveAgentRefused`.
- Command: `go test ./internal/cli/ -run 'TestEnrolStarter|TestStateSave' -count=1`.
- Red step: `TestEnrolStarterBitbucketThroughService` fails while `enrolStarterToken` is read.
- Depends on: G2.
- Commit: `cli: a Bitbucket push goes through the service (D3900)`.
- Reviewer tier: opus, independent review.

### G8: App diagnostics through the check route (tier medium)
- Acceptance: `doctor --check-github-app`, setup/update's `appPreCheck` and `project sync --github-app-key` ask the check route; none reads `github-app-key`; service down fails in one line (D3902, R6).
- Files: `internal/cli/githubapp.go`, `internal/cli/doctor.go`, `internal/cli/init.go`, `internal/cli/project_enroll.go`, `internal/cli/githubapp_service_test.go` (new).
- Tests: `TestAppCheckAsksTheService`, `TestAppCheckReadsNoKey`, `TestProjectSyncListsThroughService`.
- Command: `go test ./internal/cli/ -run 'TestAppCheck|TestProjectSyncLists' -count=1`.
- Red step: `TestAppCheckReadsNoKey` fails while `checkGitHubApp` reads the container.
- Depends on: G3.
- Commit: `cli: App checks ask the service (D3902)`.
- Reviewer tier: opus, independent review.

### G9: doctor's Bitbucket token probe (tier small)
- Acceptance: `doctor --check-bitbucket-token` asks the check route and no longer opens the bundle (F6).
- Files: `internal/cli/doctor_brokering.go`, `internal/cli/doctor_brokering_probe_test.go` (new).
- Tests: `TestBitbucketProbeAsksTheService`.
- Command: `go test ./internal/cli/ -run TestBitbucketProbeAsksTheService -count=1`.
- Red step: fails while `openBundleStore` is called.
- Depends on: G3.
- Commit: `doctor: the Bitbucket token probe is the service's`.
- Reviewer tier: opus, independent review.

### G10b: the coordinator's settle route (tier medium)
- Acceptance: a coordinator-class route (`VerifyReadCaller`'s coordinator, the service's own audience) mints the settle token `coordinator settle` needs, bound to the change set's repositories and head, rate-limited and audited like `MergeMintPath` (D3910).
- Files: `internal/credsvc/settlemint.go` (new), `internal/credsvc/settlemint_test.go` (new), `internal/creds/settleclient.go` (new), `internal/creds/settleclient_test.go` (new), `internal/credsvc/server.go`.
- Tests: `TestSettleMintForCoordinatorOnly`, `TestSettleMintBoundToChangeSet`, `TestSettleMintAudited`, `TestSettleMintCrossClass`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run 'TestSettleMint' -count=1`.
- Red step: `TestSettleMintForCoordinatorOnly` fails with no route.
- Depends on: G3 (one file: `server.go`).
- Commit: `credsvc: the coordinator settles through the service (D3910)`.
- Reviewer tier: opus, independent review.

### G10: the coordinator (tier small)
- Acceptance: the coordinator reads GitHub through `GitHubReadPath` (its narrow set) and Bitbucket through the proxy's read class, and `coordinator settle` mints through the settle route; `coordinatorAppCredential` goes (R2, D3910).
- Files: `ee/coordinator/cli/coordinator.go`, `ee/coordinator/cli/coordinator_settle.go`, `ee/coordinator/cli/coordinator_service_test.go` (new).
- Tests: `TestCoordinatorReadsThroughService`, `TestCoordinatorSettlesThroughService`.
- Command: `go test ./ee/coordinator/cli/ -run 'TestCoordinatorReadsThroughService|TestCoordinatorSettlesThroughService' -count=1`.
- Red step: fails while the coordinator signs with a mounted key.
- Depends on: G1c, G1b, G10b.
- Commit: `coordinator: reads through the service, no App key`.
- Reviewer tier: opus, independent review.

### G11: the keyed GitHub arm goes (tier medium)
- Acceptance: every job a run executes in reaches the service address, from its launch or (a review) its deployment; `providers.FromEnv`'s keyed GitHub arm goes and an absent address fails the run naming it (R1). `CredentialsServiceServesProfile` is untouched.
- Files: `internal/cli/run.go`, `internal/cli/run_service_url_test.go` (new), `internal/gitprov/providers/providers.go`, `internal/gitprov/providers/providers_test.go`.
- Tests: `TestEveryRunReachesTheService`, `TestFromEnvNeverReadsAppKey`.
- Command: `go test ./internal/gitprov/providers/ ./internal/cli/ -run 'TestFromEnvNeverReadsAppKey|TestEveryRunReachesTheService' -count=1`.
- Red step: `TestFromEnvNeverReadsAppKey` fails while the keyed arm exists.
- Depends on: none.
- Commit: `providers: the App key is the service's on every run`.
- Reviewer tier: opus, independent review.

### G12: every Bitbucket repository is admitted (tier medium)
- Acceptance: a new `DeriveBitbucketTokenFor` takes the inventory and publishes `proxy: true` and `allow_repos` = every Bitbucket repository of it, whatever the local `proxy` key says, narrowed only by a written `allow_data_to` other than `["*"]`; an absent list is no longer refused, and neither is a bare `*` nor `*/*` (D3911); `project_cmd.go` and `project_profile.go` call it; `DeriveBitbucketToken` stays as a wrapper for its other callers until G13a, so the tree builds at every level (R7).
- Files: `internal/projectpolicy/bitbucket.go`, `internal/projectpolicy/bitbucket_all_test.go` (new), `internal/cli/project_cmd.go`, `internal/cli/project_profile.go`, `internal/config/project_secrets.go` (`ProjectScopeByDefault` takes `bitbucket-token`), `internal/cli/secrets.go` (`projectWideAccepted`).
- Tests: `TestEveryBitbucketRepoAdmitted`, `TestProxyFalseStillPublishesTrue`, `TestBitbucketAllowListNarrows`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ -run 'TestEveryBitbucketRepoAdmitted|TestProxyFalseStillPublishesTrue|TestBitbucketAllowListNarrows' -count=1`.
- Red step: `TestProxyFalseStillPublishesTrue` fails while the local key decides.
- Depends on: none.
- Commit: `projectpolicy: every Bitbucket repository goes through the proxy`.
- Reviewer tier: opus, independent review.

### G12b: the switch's readers ignore it (tier medium)
- Acceptance: `ProjectSecret.Proxy` stays declared so a strict load still accepts it, and nothing reads it: `infra/spec.go`'s disagreement refusal goes; `config/workflow_secrets.go` stops reading it; the runner's halt no longer names `secrets allow --proxy=true` (R7, F21).
- Files: `internal/config/project_secrets.go`, `internal/config/workflow_secrets.go`, `internal/infra/spec.go`, `internal/runner/runner.go`, `internal/runner/runner_proxy_halt_test.go` (new).
- Tests: `TestProxyFieldLoadsAndIsIgnored`, `TestNoProxyDisagreementRefusal`, `TestProxyHaltNamesNoFlag`.
- Command: `go test ./internal/config/ ./internal/infra/ ./internal/runner/ -run 'TestProxyFieldLoadsAndIsIgnored|TestNoProxyDisagreementRefusal|TestProxyHaltNamesNoFlag' -count=1`.
- Red step: `TestNoProxyDisagreementRefusal` fails while the refusal stands.
- Depends on: G12 (the node must already admit every repository).
- Commit: `config: the Bitbucket proxy key is read by nothing`.
- Reviewer tier: opus, independent review.

### G12c: the CLI's other switch readers (tier small)
- Acceptance: `doctor_brokering.go` and `secrets_rm.go` read no `proxy` key and report admission from the node (R7).
- Files: `internal/cli/doctor_brokering.go`, `internal/cli/secrets_rm.go`, `internal/cli/proxy_readers_test.go` (new).
- Tests: `TestDoctorReadsNoProxyKey`, `TestSecretsRmReadsNoProxyKey`.
- Command: `go test ./internal/cli/ -run 'TestDoctorReadsNoProxyKey|TestSecretsRmReadsNoProxyKey' -count=1`.
- Red step: fails while either reads the key.
- Depends on: G12.
- Commit: `cli: no command reads the proxy key`.
- Reviewer tier: opus, independent review.

### G13a: update: the switch stage goes (tier medium)
- Acceptance: update removes `project_secrets.bitbucket-token.proxy` with one line (D3905); `update_proxy_switch.go` goes, `init_policy_migrate.go` and `init_policy_publish.go` stop asking it and call `DeriveBitbucketTokenFor`, and the old `DeriveBitbucketToken` wrapper goes; a run in flight is unaffected (the node already says `true`).
- Files: `internal/cli/update_proxy_switch.go` (deleted), `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/projectpolicy/bitbucket.go`, `internal/cli/update_proxy_key_test.go` (new).
- Tests: `TestUpdateRemovesProxyKey`, `TestUpdateRemovesProxyFalse`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRemovesProxy' -count=1`.
- Red step: `TestUpdateRemovesProxyFalse` fails while the 2026-11-18 hold stands.
- Depends on: G12b, G12c (the key may go only once nothing reads it).
- Commit: `update: the Bitbucket proxy is not a switch (D3905)`.
- Reviewer tier: opus, independent review.

### G13c: the in-flight steps and their page (tier small)
- Acceptance: `update_in_flight.go` drops the proxy-switch step and gains the copy step's line; `TestUpdateLeavesARunInFlightRunningThroughTheProxySwitch` is replaced by a test for the copy; `docs/design/update-in-flight.md` loses the switch's rows and gains the copy's (CLAUDE.md: one row per step).
- Files: `internal/cli/update_in_flight.go`, `internal/cli/update_in_flight_test.go`, `docs/design/update-in-flight.md`.
- Tests: `TestUpdateLeavesARunInFlightRunning`, `TestUpdateLeavesARunInFlightRunningThroughTheGitCopy`, the Docs filter.
- Command: `go test ./internal/cli/ -run 'TestUpdateLeavesARunInFlightRunning|Docs' -count=1`.
- Red step: the switch test fails once `bitbucketProxyFlip` is gone, until replaced.
- Depends on: G13a, G14 (one file each: the step it removes, the step it describes).
- Commit: `update: the in-flight steps follow the proxy and copy changes`.
- Reviewer tier: opus, independent review.

### G13b: the `--proxy` flag and the dead refusal go (tier small)
- Acceptance: `secrets allow --proxy` and `secrets set --proxy` go; `update_proxied.go` (no caller) is deleted.
- Files: `internal/cli/secrets.go`, `internal/cli/update_proxied.go` (deleted), `internal/cli/secrets_proxy_flag_test.go` (new).
- Tests: `TestSecretsHasNoProxyFlag`.
- Command: `go test ./internal/cli/ -run TestSecretsHasNoProxyFlag -count=1`.
- Red step: fails while the flag parses.
- Depends on: G12b.
- Commit: `secrets: no proxy flag`.
- Reviewer tier: opus, independent review.

### G14: update copies git values into the bundle (tier medium)
- Acceptance: following `update_keys.go`, update copies each `bitbucket-token` and `github-app-key` copy the bundle lacks into it through `creds set`'s writer, as an owner; a repository's own token becomes `bitbucket-token--<name>` with its `bitbucket_tokens` record and R9's collision-free name; the bundle wins when both exist, one line; a copy already made is matched by its record's coverage, so a second update copies nothing; the stage runs before the policy publish, so one update serves the token; in an agent session or for a non-owner the step skips with one line naming its cause; its in-flight line is G13c's (D3904).
- Files: `internal/cli/update_git_copies.go` (new), `internal/cli/update_git_copies_test.go` (new), `internal/cli/update_keys.go`, `internal/cli/init_stages.go`.
- Tests: `TestUpdateCopiesGitValuesIntoBundle`, `TestUpdateBundleWins`, `TestUpdateCopyWritesTokenRecord`, `TestUpdateCopyFoldsSlugName`, `TestUpdateCopyNamesNeverCollide`, `TestUpdateCopyLongSlugFits` (a cut ending on a dash included), `TestUpdateCopyIsIdempotent`, `TestUpdateCopyBeforePublish`, `TestUpdateCopySkipsAgentSession`, `TestUpdateCopySkipsNonOwner`.
- Command: `go test ./internal/cli/ -run 'TestUpdateCopies|TestUpdateBundleWins|TestUpdateCopy' -count=1`.
- Red step: `TestUpdateCopiesGitValuesIntoBundle` fails with no step.
- Depends on: none.
- Commit: `update: git values move into the credentials service (D3904)`.
- Reviewer tier: opus, independent review.

### G15: `secrets set` writes git names to the bundle (tier small)
- Acceptance: `secrets set bitbucket-token|github-app-key` writes the bundle through `creds set`'s writer, keeping its agent and run refusal, and says so in one line (R4).
- Files: `internal/cli/secrets_git.go` (new), `internal/cli/secrets_git_test.go` (new), `internal/cli/creds.go`.
- Tests: `TestSecretsSetGitNameWritesBundle`, `TestSecretsSetGitNameRefusesAgent`.
- Command: `go test ./internal/cli/ -run TestSecretsSetGitName -count=1`.
- Red step: fails while `storeSecret` writes a container.
- Depends on: none.
- Commit: `secrets: a git credential is stored in the service`.
- Reviewer tier: opus, independent review.

### G16a: docs, release 1 (tier small)
- Acceptance: `SECURITY.md` (and `website/content/security.md`, regenerated with `go run ./internal/clidoc`), `docs/git-providers.md`, `docs/project-layer.md`, `docs/dogfooding.md` and `docs/project-claude-accounts.md` say every git operation goes through the service, and that the App key's job mounts and the Secret Manager copies remain, unread, until release 2 (O3).
- Files: `SECURITY.md`, `website/content/security.md`, `docs/git-providers.md`, `docs/project-layer.md`, `docs/dogfooding.md`, `docs/project-claude-accounts.md`.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: a pinned sentence changed in one place only fails.
- Depends on: G4–G10, G6a, G10b, G11, G12b, G12c, G13a, G13b, G13c, G14, G15, G25 (every release-1 task lands before the cut).
- Commit: `docs: git credentials have one holder`.
- Reviewer tier: opus, independent review.

### G16b: notes, skills, rules and checks, release 1 (tier small)
- Acceptance: the release notes' `### For operators` is "run `fugaro update`" plus its copy and proxy-key lines; plugin skills name no `secrets set bitbucket-token`; `.claude/rules/credentials-service.md` records the owner's go (F18) and the new person routes; Checks 1100 and 1101 are in `docs/gcp-live-checklist.md`.
- Files: `docs/releases/vX.Y.Z.md`, `plugin/skills/**` (the lines naming the git secrets), `.claude/rules/credentials-service.md`, `docs/gcp-live-checklist.md`.
- Tests: the Docs filter and the plugin tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`.
- Red step: a skill naming a refused command fails the plugin tests.
- Depends on: G16a.
- Commit: `docs: release 1 notes, skills, rules and checks`.
- Reviewer tier: opus, independent review.

## Slice 3 (release 2, except G20 and G20d): the old copies go

### G20: no job mounts the App key, release 1 (tier large)
- Acceptance: `ServiceHeldSecretNames` holds `github-app-key`; `modules/project` mounts and grants it nowhere; the project-job root test and its guard agree (F18, R1).
- Files: `internal/config/providers.go`, `internal/config/providers_test.go`, `deploy/terraform/gcp/modules/project/sa.tf`, `deploy/terraform/gcp/roots/installation/tests/project_job.tftest.hcl`, `deploy/terraform/terraform_test.go`.
- Tests: `TestServiceHeldSecretNamesHoldTheAppKey` (replacing `TestServiceHeldSecretNamesAreEmptyUntilTheJobGivesTheAppKeyUp`), `TestProjectJobTftestAppKeyNameIsTheOneInternalInfraWrites` (rewritten), the installation root's `terraform test`.
- Command: `go test ./internal/config/ ./deploy/terraform/ -run 'TestServiceHeldSecretNames|TestProjectJobTftest' -count=1 && (cd deploy/terraform/gcp/roots/installation && terraform test) && terraform fmt -check -recursive deploy/terraform`.
- Red step: `TestServiceHeldSecretNamesHoldTheAppKey` fails while the list is empty.
- Depends on: G10, G11, G16b (merged; the ruling of 2026-12-12 pulls G20 into release 1).
- Commit: `infra: no job mounts the App key (release 1)`.
- Reviewer tier: opus, independent review.

### G20d: the App key's docs and rules, release 1 (tier small)
- Acceptance: `projectjobs_test.go`'s mount cases, `.claude/rules/credentials-service.md` and `docs/git-providers.md`'s pinned sentences (`heldSecretsListNamesTheAppKey`) say no job holds the key.
- Files: `internal/infra/projectjobs_test.go`, `.claude/rules/credentials-service.md`, `docs/git-providers.md`.
- Tests: `projectjobs_test.go`'s mount cases, the Docs filter.
- Command: `go test ./internal/infra/ -run TestProjectJob -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the Docs filter fails once G20 flips the list, until the sentences follow.
- Depends on: G20.
- Commit: `docs: no job holds the App key`.
- Reviewer tier: opus, independent review.

### G20c: the coordinator's key goes from Terraform (tier small)
- Acceptance: `coordinator_app_key`, its installation-root test references, its Go mirror and the coordinator golden plan go.
- Files: `deploy/terraform/gcp/modules/installation/coordinator.tf`, `deploy/terraform/gcp/roots/installation/tests/installation.tftest.hcl`, `internal/infra/installation.go`, `internal/infra/tf/cover_golden_test.go`, `internal/infra/tf/testdata/golden/installation-coordinator.plan.json`.
- Tests: the installation root's `terraform test`, the golden plans.
- Command: `(cd deploy/terraform/gcp/roots/installation && terraform test) && scripts/gen-golden-plans.sh && go test ./internal/infra/... -run Golden -count=1 && terraform fmt -check -recursive deploy/terraform`.
- Red step: the root test naming `coordinator_app_key` fails once the resource goes, until updated.
- Depends on: G10, G16b.
- Commit: `infra: the coordinator holds no App key`.
- Reviewer tier: opus, independent review.

### G20e: Check 96 and the secret readers follow (tier small)
- Acceptance: Check 96's script, its test and allow-list stop expecting the coordinator's grant; `secret_readers_test.go` drops the coordinator's reader.
- Files: `scripts/live-checks/check96.sh`, `scripts/live-checks/check96_test.sh`, `scripts/live-checks/lib/allow/check96.gcloud`, `internal/cli/docs_check96_test.go`, `deploy/terraform/secret_readers_test.go`.
- Tests: `check96_test.sh`, `docs_check96_test.go`, `secret_readers_test.go`.
- Command: `bash scripts/live-checks/check96_test.sh && go test ./internal/cli/ -run Check96 -count=1 && go test ./deploy/terraform/ -run SecretReaders -count=1`.
- Red step: `check96_test.sh` fails once the grant is gone, until updated.
- Depends on: G20c.
- Commit: `checks: Check 96 expects no coordinator key`.
- Reviewer tier: opus, independent review.

### G20b: the dead `modules/workflow` goes (tier small)
- Acceptance: `deploy/terraform/gcp/modules/workflow` is deleted; `TestProxiedGitSecretNamesMatchTheModule` and every guard reading it are removed or repointed (F17).
- Files: `deploy/terraform/gcp/modules/workflow/**` (deleted), `deploy/terraform/terraform_test.go`, `deploy/terraform/proxied_git_test.go`, `deploy/terraform/secret_readers_test.go`.
- Tests: the `deploy/terraform` package tests.
- Command: `go test ./deploy/terraform/ -count=1 && terraform fmt -check -recursive deploy/terraform`.
- Red step: the guard test fails once the module is gone, until repointed.
- Depends on: G20, G20e (one file each: `terraform_test.go`, `secret_readers_test.go`).
- Commit: `terraform: the unused workflow module goes`.
- Reviewer tier: opus, independent review.

### G21: update retires the copies (tier medium)
- Acceptance: `retireProjectCopies` gains the git class: the repository and project-wide `bitbucket-token` and `github-app-key` containers are retired once the bundle holds the value and no deployed job names them; the bundle's `bitbucket-read-consumer` entry is removed; one line each, an `inFlightSteps` row and its row in `docs/design/update-in-flight.md`; skips name their cause.
- Files: `internal/cli/update_retire_copies.go`, `internal/cli/update_retire_git_test.go` (new), `internal/cli/update_in_flight.go`, `docs/design/update-in-flight.md`.
- Tests: `TestUpdateRetiresGitCopies`, `TestUpdateKeepsCopyAJobNames`, `TestUpdateRemovesReadConsumer`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiresGitCopies|TestUpdateKeepsCopyAJobNames|TestUpdateRemovesReadConsumer|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: `TestUpdateRetiresGitCopies` fails with no class.
- Depends on: G14, G20, G20c, G22a, G13c (the consumer entry goes only once nothing reads it; one file each: `update_in_flight.go`, the in-flight page).
- Commit: `update: the git credential copies are retired`.
- Reviewer tier: opus, independent review.

### G22a: the read consumer goes from the service (tier medium)
- Acceptance: `BitbucketReadPath` and its mint go, with their dispatch, scope, bundle kind, audit purpose and wire names (`wire.go`'s no-read-consumer code) (D3903).
- Files: `internal/credsvc/bitbucket.go`, `internal/credsvc/server.go`, `internal/credsvc/scope_installation.go`, `internal/credsvc/bundle.go`, `internal/credsvc/audit.go`, `internal/credsvc/wire.go`.
- Tests: `TestNoReadConsumerRoute`, `TestBundleHasNoReadConsumerKind`.
- Command: `go test ./internal/credsvc/ -run 'TestNoReadConsumerRoute|TestBundleHasNoReadConsumerKind' -count=1`.
- Red step: `TestNoReadConsumerRoute` fails while the route answers.
- Depends on: G5, G10, G25, G22c (no caller and no reader of its wire code left), G16b.
- Commit: `credsvc: no second Bitbucket credential (D3903)`.
- Reviewer tier: opus, independent review.

### G22b: the read consumer goes from the clients (tier small)
- Acceptance: `bitbucket.MintAccessToken` and `ServiceReadTokens` go; `creds set bitbucket-read-consumer` is refused in one line.
- Files: `internal/gitprov/bitbucket/oauth.go`, `internal/gitprov/bitbucket/service.go`, `internal/cli/creds.go`, `internal/cli/creds_read_consumer_test.go` (new).
- Tests: `TestCredsSetRefusesReadConsumer`.
- Command: `go test ./internal/gitprov/bitbucket/ ./internal/cli/ -run 'TestCredsSetRefusesReadConsumer' -count=1`.
- Red step: fails while the name is accepted.
- Depends on: G22a.
- Commit: `bitbucket: no read consumer`.
- Reviewer tier: opus, independent review.

### G22c: clients stop reading the read consumer's wire code (tier small)
- Acceptance: `creds/labelclient.go`, `orchestrator_mergeread.go` and `update_repos_read.go` (`enrolledNoReadConsumer`) no longer read the no-read-consumer answer.
- Files: `internal/creds/labelclient.go`, `internal/cli/orchestrator_mergeread.go`, `internal/cli/update_repos_read.go`, `internal/cli/read_consumer_readers_test.go` (new).
- Tests: `TestNoClientReadsTheReadConsumerAnswer`.
- Command: `go test ./internal/creds/ ./internal/cli/ -run TestNoClientReadsTheReadConsumerAnswer -count=1`.
- Red step: fails while a client names the answer.
- Depends on: G16b.
- Commit: `cli: no client reads the read consumer's answer`.
- Reviewer tier: opus, independent review.

### G23: `secrets set` refuses git names (tier small)
- Acceptance: `secrets set bitbucket-token|github-app-key` is refused in one line naming `fugaro creds set`; the docs say so; Check 1102 is in `docs/gcp-live-checklist.md` (R4).
- Files: `internal/cli/secrets_git.go`, `internal/cli/secrets_git_test.go`, `docs/git-providers.md`, `SECURITY.md`, `website/content/security.md`, `docs/gcp-live-checklist.md`.
- Tests: `TestSecretsSetRefusesGitName`, the Docs filter.
- Command: `go test ./internal/cli/ -run 'TestSecretsSetRefusesGitName|Docs' -count=1`.
- Red step: fails while G15's write path stands.
- Depends on: G15, G21.
- Commit: `secrets: git credentials are stored with creds set`.
- Reviewer tier: opus, independent review.

### G24: catalog builds name no git secret (tier small)
- Acceptance: `CatalogBuildSpec.GitSecretID` goes with its setters in `image_build_catalog.go`, `catalog_provider.go` (`catalogTokenSecretID`) and `catalog_resubmit.go` (D3901, F13).
- Files: `internal/cli/image_build_catalog.go`, `internal/cli/catalog_provider.go`, `internal/cli/catalog_resubmit.go`, `internal/backend/gcp/catalog.go`.
- Tests: `TestCatalogBuildNamesNoGitSecret` (new).
- Command: `go test ./internal/cli/ ./internal/backend/gcp/ -run TestCatalogBuildNamesNoGitSecret -count=1`.
- Red step: fails while `CatalogBuildSpec` carries the field.
- Depends on: G16b.
- Commit: `image: catalog builds name no git secret (D3901)`.
- Reviewer tier: opus, independent review.

### G24b: the last per-repository build goes (tier medium)
- Acceptance: `gitSecretID`, `runGitCredential`'s repository mode and `BuildSpec.GitSecretID` go; the setup/update first build (`submitAndWait`) is deleted if unreachable, else routed through the catalog build (F13, U3).
- Files: `internal/cli/gitsecret.go`, `internal/cli/gitcred.go`, `internal/cli/image.go`, `internal/cli/init.go`, `internal/backend/gcp/build.go`.
- Tests: `TestNoBuildReadsAGitSecret`.
- Command: `go test ./internal/cli/ ./internal/backend/gcp/ -run TestNoBuildReadsAGitSecret -count=1`.
- Red step: fails while `BuildSpec.GitSecretID` exists.
- Depends on: G24 (the catalog callers of `gitSecretID` go first), G8 (one file: `init.go`).
- Commit: `image: no build reads a git secret (D3901)`.
- Reviewer tier: opus, independent review.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | G1, G1b, G11, G12, G14, G15, G25 |
| 1 | G1c, G2, G6a, G12b, G12c |
| 2 | G3, G4, G5, G7, G13a, G13b |
| 3 | G6, G8, G9, G10b, G13c |
| 4 | G10 |
| 5 | G16a |
| 6 | G16b, G20 |
| 7 | G20c, G20d (release 1 cut after it), G22c, G24 |
| 8 | G20e, G22a, G24b |
| 9 | G20b, G21, G22b |
| 10 | G23 |

Critical path (from `fugaro plan graph`): G1 → G2 → G3 → G10b → G10 → G16a → G16b → G22c → G22a → G21 → G23, eleven levels; release 1 is seven of them. `internal/credsvc/server.go` is written by G1, G2, G3 and G10b in that order and later G22a, which is what makes the service routes sequential.

**Edges broken:** none. **Edges kept:** each with its reason in the graph. **Considered and declined:** a contract over the person routes (client stubs, dispatch in an integration task) would let G2 and G3 start beside G1; the release boundary between G16b and G20 dominates the wall clock, and `fugaro plan graph` reported no gain for that break in round 0, so none is taken. The decoupling switch (`planning.decoupling`) is on.

**Shared files:** no level holds two writers of one file. Files written at more than one level: `internal/credsvc/server.go` (G1, G2, G3, G10b, G22a), `internal/credsvc/scope_installation.go` (G1, G22a), `internal/credsvc/bitbucketproxy_person.go` (G1, G6a), `internal/credsvc/githubread.go` (G1b, G6a), `internal/projectpolicy/bitbucket.go` (G12, G13a), `internal/cli/catalog_provider.go` (G4, G24), `internal/cli/doctor_brokering.go` (G12c, G9), `internal/cli/init.go` (G8, G24b), `internal/cli/update_repos_read.go` (G5, G22c), `internal/cli/orchestrator_mergeread.go` (G22c), `internal/cli/creds.go` (G15, G22b), `internal/cli/update_in_flight.go` (G13c, G21), `docs/design/update-in-flight.md` (G13c, G21), `internal/cli/secrets_git.go` (G15, G23), `deploy/terraform/terraform_test.go` (G20, G20b), `deploy/terraform/secret_readers_test.go` (G20e, G20b), `docs/git-providers.md` (G16a, G20d, G23), `SECURITY.md` and `website/content/security.md` (G16a, G23), `docs/gcp-live-checklist.md` (G16b, G23), `.claude/rules/credentials-service.md` (G16b, G20d).

**Estimate:** fugaro 0.37.0's `plan graph` printed no estimate line for this plan (its output carries levels and the critical path only), so none is quoted; any figure would be informational and reserve no budget. 37 runs, each with an independent security review.

## Checks the plan takes

- **Check 1100** (owner, after release 1 and `fugaro update`): a run on a Bitbucket repository that had `proxy: false` is admitted and pushes through the proxy; `fugaro image build <entry>` on a Bitbucket repository and `fugaro doctor --check-github-app` succeed with the owner's Secret Manager access to the git containers revoked; the service's audit shows each request.
- **Check 1101** (owner, after release 1): `fugaro project repos add bitbucket/<repo>` from a checkout with no `fugaro.yaml` opens the starter pull request through the act route; no token appears in any output.
- **Check 1102** (owner, after release 2): `fugaro update` with a run in flight: the run finishes and no job mounts `github-app-key`; a second `fugaro update` retires the git copies (the first keeps any a job still named before its apply); they are gone from Secret Manager (U1).

Checks 1103–1109 stay reserved.

## After-deploy steps

None beyond `fugaro update`: G14 copies the values, G13a removes the key, G21 retires the copies. Each release's notes say so under `### For operators` (G16b and the release-2 notes).
