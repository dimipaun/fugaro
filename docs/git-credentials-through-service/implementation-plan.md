# Implementation plan: every git credential goes through the credentials service

**Status: plan only; nothing is implemented; no task approved.** Each task needs the owner's explicit go before any run starts. Every task is a security path (`internal/credsvc`, `internal/creds`, git providers, Terraform IAM and mounts, write guards, `SECURITY.md`): each gets an independent security review (`fugaro review --pr N`), and landing needs the owner's word.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where they differ. D3900–D3906 were answered by the owner on 2026-12-09; D3903 is not the recommendation (person Bitbucket reads go through the proxy, the read consumer goes).

Two releases (D3906): **release 1** (G1–G16) moves every reader and writer onto the service and copies stored values into its bundle, leaving the old mounts and copies in place, unread; **release 2** (G20–G24) removes the mounts, the copies, the read consumer and the git names of `secrets set`.

## Conventions every task follows

- Rules: `CLAUDE.md` (the `fugaro update` and runs-in-flight HARD RULEs, "The concepts stay orthogonal", "Independent components ignore what they do not know", "A skip or refusal says its real cause", laconic messages), `.claude/rules/credentials-service.md`, `.claude/rules/terraform.md`, `.claude/rules/tests.md`. Pointers, not copies.
- **Always:** a failing test first; one commit per task; the pull request names its `G#` and `D#`; the task's targeted tests plus `go build ./... && gofmt -l . && go vet ./...`; docs tests (`go test ./internal/cli/ -run Docs`) and plugin tests when a pinned sentence or a skill line changes (F16).
- **Ask first:** widening any person route beyond the reconciliation (O1); a new IAM grant; a wire-format version bump.
- **Never:** a secret-shaped literal in a test; a raw git credential in any message, log or error (F4's lesson: a test drives the real opener); a live cloud action by an agent; `.github/workflows`; `--total-timeout`; an edit outside the task's Files.

## Global constraints and review focus

| Failure mode | Pinned by |
| --- | --- |
| No raw git credential leaves the service, to a person or a job | G1, G2, G3, G11, G20 |
| A person route acts only on a repository in the installation's inventory and is audited per request | G1, G2, G3 |
| A person proxy request on Bitbucket can only read (the review-run rule) | G1 |
| The act route writes only its fixed paths on a `fugaro/` branch, and is rate-limited per repository | G2 |
| A run in flight on release N-1 keeps its mount and finishes (release 1 removes nothing) | G12, G20, G21, Check 1102 |
| `fugaro update` alone migrates an installation: values copied, `proxy` key removed, copies retired, each one line | G13, G14, G21 |
| Both a bundle value and a copy: the bundle wins, one line, no refusal | G14 |
| The service unreachable: a run halts (D143); a local command fails at once naming `fugaro doctor` (R6) | G4, G7, G8 |

## Slice 1 (release 1): the service routes

### G1: person reads through the Bitbucket proxy (tier medium)
- Acceptance: a person caller (`VerifyPersonCaller`) and the coordinator (`VerifyReadCaller`) reach the proxy prefix for one repository in the inventory; `gitproxy.Decide` admits reads only (the review-run rule); each request is audited with the person and repository; the coordinator is admitted to `GitHubReadPath` too (R2).
- Files: `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_person.go` (new), `internal/credsvc/bitbucketproxy_person_test.go` (new), `internal/credsvc/auth.go`, `internal/credsvc/server.go`.
- Tests: `TestPersonProxyReadsOneRepository`, `TestPersonProxyRefusesWrite`, `TestPersonProxyRefusesRepoOutsideInventory`, `TestCoordinatorAdmittedToGitHubRead`.
- Command: `go test ./internal/credsvc/ -run 'TestPersonProxy|TestCoordinatorAdmitted' -count=1`.
- Red step: `TestPersonProxyReadsOneRepository` fails while the proxy prefix requires a run identity.
- Depends on: none.
- Commit: `credsvc: a person reads a Bitbucket repository through the proxy (D3903)`.
- Reviewer tier: opus, independent review.

### G1c: the person proxy client (tier small)
- Acceptance: `bitbucket.PersonProxy` opens a Bitbucket provider whose requests go to the service's proxy prefix with the person's ID token and never carry an upstream token.
- Files: `internal/gitprov/bitbucket/personproxy.go` (new), `internal/gitprov/bitbucket/personproxy_test.go` (new).
- Tests: `TestPersonProxyClientSendsIDTokenOnly`, `TestPersonProxyClientReadsContents`.
- Command: `go test ./internal/gitprov/bitbucket/ -run TestPersonProxyClient -count=1`.
- Red step: the contents test fails with no client.
- Depends on: G1 (the test drives the real handler).
- Commit: `bitbucket: the person proxy client`.
- Reviewer tier: opus, independent review.

### G2: the person act route (tier large)
- Acceptance: `POST` on a new person route pushes one file from a fixed set (`fugaro.yaml`, the state-save tree) on a `fugaro/` branch and opens or returns the pull request, for GitHub (an installation token minted inside the service) and Bitbucket (the bundle token); any other path or branch is refused; ten writes per hour per repository; a fail-closed audit line names person, repository and act (D3900, O1). Its client lives in `internal/creds` like `labelclient.go`.
- Files: `internal/credsvc/personact.go` (new), `internal/credsvc/personact_test.go` (new), `internal/creds/personact.go` (new), `internal/creds/personact_test.go` (new), `internal/credsvc/server.go`.
- Tests: `TestPersonActOpensPullRequest`, `TestPersonActRefusesOtherPath`, `TestPersonActRefusesDefaultBranch`, `TestPersonActRateLimited`, `TestPersonActAuditFailsClosed`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run TestPersonAct -count=1`.
- Red step: `TestPersonActOpensPullRequest` fails with no route.
- Depends on: G1 (one file: `server.go`).
- Commit: `credsvc: a person's push is the service's act (D3900)`.
- Reviewer tier: opus, independent review.

### G3: the App and token check route (tier medium)
- Acceptance: a person route answers, per repository, the App's installation and permissions (signed inside the service; U4) and, per bundle Bitbucket token, whether Bitbucket accepts it and what it covers; no value is returned (D3902).
- Files: `internal/credsvc/personcheck.go` (new), `internal/credsvc/personcheck_test.go` (new), `internal/creds/personcheck.go` (new), `internal/creds/personcheck_test.go` (new), `internal/credsvc/server.go`.
- Tests: `TestPersonCheckReportsAppPermissions`, `TestPersonCheckProbesBitbucketTokens`, `TestPersonCheckReturnsNoValue`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run TestPersonCheck -count=1`.
- Red step: the App test fails with no route.
- Depends on: G2 (one file: `server.go`).
- Commit: `credsvc: the App and token checks are the service's (D3902)`.
- Reviewer tier: opus, independent review.

## Slice 2 (release 1): every caller on the service

### G4: Bitbucket reads in `openRepoProvider` (tier small)
- Acceptance: `bitbucketProviderEnv` reads no secret; `openRepoProvider` opens Bitbucket through `bitbucket.PersonProxy` (F2), so `image build <entry>`, `followups`, update's catalog guard and lift read through the service.
- Files: `internal/cli/catalog_provider.go`, `internal/cli/catalog_provider_service_test.go` (new).
- Tests: `TestCatalogReadBitbucketThroughService`, `TestCatalogReadReadsNoSecret`.
- Command: `go test ./internal/cli/ -run 'TestCatalogRead' -count=1`.
- Red step: `TestCatalogReadReadsNoSecret` fails while `readSecretValue` is called.
- Depends on: G1c.
- Commit: `cli: a Bitbucket repository is read through the service`.
- Reviewer tier: opus, independent review.

### G5: read-token callers move to the proxy client (tier medium)
- Acceptance: `serviceReadAtTheForge`, review verify's `serviceReadProvider`, `update_repos_read.go` and followups' agent arm use `bitbucket.PersonProxy`, not `bitbucket.ServiceReadTokens`.
- Files: `internal/cli/project_job.go`, `internal/cli/reviewverify.go`, `internal/cli/update_repos_read.go`, `internal/cli/followups.go`, `internal/cli/service_read_proxy_test.go` (new).
- Tests: `TestServiceReadsUseThePersonProxy`.
- Command: `go test ./internal/cli/ -run TestServiceReadsUseThePersonProxy -count=1`.
- Red step: fails while a caller names `ServiceReadTokens`.
- Depends on: G1c.
- Commit: `cli: person Bitbucket reads go through the proxy (D3903)`.
- Reviewer tier: opus, independent review.

### G6: shell-only readers (tier small)
- Acceptance: `orchestrator_triage.go`, `image_survey.go` and `update_jobimages.go` open providers through `openRepoProvider`; none reads an exported key (R3, F7).
- Files: `internal/cli/orchestrator_triage.go`, `internal/cli/image_survey.go`, `internal/cli/update_jobimages.go`, `internal/cli/shell_readers_test.go` (new).
- Tests: `TestShellReadersIgnoreExportedKeys`.
- Command: `go test ./internal/cli/ -run TestShellReadersIgnoreExportedKeys -count=1`.
- Red step: fails while `OpenProvider(os.Environ())` is called.
- Depends on: none (`openRepoProvider` exists; G4 adds its Bitbucket arm, Check 1100 proves both).
- Commit: `cli: no command reads a git key from the environment`.
- Reviewer tier: opus, independent review.

### G7: enroll starter and state save through the act route (tier medium)
- Acceptance: the starter pull request and a Bitbucket state save call the act client; neither reads a secret; the refusal names the service, not `secrets set` (D3900, F3, F5). Lands after the F4 hotfix, #5164 (same file).
- Files: `internal/cli/project_enroll_starter.go`, `internal/cli/workspace_state.go`, `internal/cli/workspace_wiring.go`, `internal/cli/project_enroll_starter_test.go`.
- Tests: `TestEnrolStarterPushesThroughService`, `TestStateSaveBitbucketThroughService`.
- Command: `go test ./internal/cli/ -run 'TestEnrolStarterPushes|TestStateSaveBitbucket' -count=1`.
- Red step: the starter test fails while `enrolStarterToken` is read.
- Depends on: G2.
- Commit: `cli: a person's push goes through the service (D3900)`.
- Reviewer tier: opus, independent review.

### G8: App diagnostics through the check route (tier medium)
- Acceptance: `doctor --check-github-app`, setup/update's `appPreCheck` and `project sync --github-app-key` ask the check route; none reads `github-app-key` (D3902, F11).
- Files: `internal/cli/githubapp.go`, `internal/cli/init.go`, `internal/cli/project_enroll.go`, `internal/cli/githubapp_service_test.go` (new).
- Tests: `TestAppCheckAsksTheService`, `TestAppCheckReadsNoKey`.
- Command: `go test ./internal/cli/ -run 'TestAppCheck' -count=1`.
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

### G10: the coordinator (tier small)
- Acceptance: the coordinator reads GitHub through `GitHubReadPath` and Bitbucket through the person proxy; `coordinatorAppCredential` goes (R2, F10).
- Files: `ee/coordinator/cli/coordinator.go`, `ee/coordinator/cli/coordinator_service_test.go` (new).
- Tests: `TestCoordinatorReadsThroughService`.
- Command: `go test ./ee/coordinator/cli/ -run TestCoordinatorReadsThroughService -count=1`.
- Red step: fails while the coordinator signs with a mounted key.
- Depends on: G1c (and G1's read class).
- Commit: `coordinator: reads through the service, no App key`.
- Reviewer tier: opus, independent review.

### G11: every launch carries the service URL (tier medium)
- Acceptance: `credentialsServiceLaunchEnv` never returns nil for an installation (A4); `CredentialsServiceServesProfile` is true for every profile; `providers.FromEnv`'s keyed GitHub arm goes (R1, F9, F12).
- Files: `internal/cli/run.go`, `internal/infra/projectjobs.go`, `internal/gitprov/providers/providers.go`, `internal/gitprov/providers/providers_test.go`.
- Tests: `TestEveryLaunchCarriesServiceURL`, `TestFromEnvNeverReadsAppKey`.
- Command: `go test ./internal/gitprov/providers/ ./internal/cli/ -run 'TestFromEnvNeverReadsAppKey|TestEveryLaunchCarriesServiceURL' -count=1`.
- Red step: `TestFromEnvNeverReadsAppKey` fails while the keyed arm exists.
- Depends on: none.
- Commit: `providers: the App key is the service's on every launch`.
- Reviewer tier: opus, independent review.

### G12: every Bitbucket repository is proxied (tier medium)
- Acceptance: `proxiedBitbucket` needs no switch; `DeriveBitbucketToken` brokers every Bitbucket repository; `ProjectSecret.Proxy` is read by nothing and ignored when present (F1). Jobs still mount the token in release 1; it is not read.
- Files: `internal/runner/project.go`, `internal/projectpolicy/bitbucket.go`, `internal/config/project_secrets.go`, `internal/runner/project_proxy_test.go` (new).
- Tests: `TestEveryBitbucketRunIsProxied`, `TestProxyKeyIgnored`.
- Command: `go test ./internal/runner/ ./internal/projectpolicy/ -run 'TestEveryBitbucketRunIsProxied|TestProxyKeyIgnored' -count=1`.
- Red step: `TestEveryBitbucketRunIsProxied` fails for a repository with `proxy: false`.
- Depends on: G11 (the runner proxies only with the service URL in the job).
- Commit: `runner: every Bitbucket repository goes through the proxy`.
- Reviewer tier: opus, independent review.

### G13: update: the proxy switch goes (tier medium)
- Acceptance: update removes `project_secrets.bitbucket-token.proxy` with one line (D3905); `update_proxy_switch.go` goes; `refuseTheProxiedDrop` covers every Bitbucket repository; `secrets allow --proxy` goes.
- Files: `internal/cli/update_proxy_switch.go` (deleted), `internal/cli/update_proxied.go`, `internal/cli/secrets.go`, `internal/cli/update_proxy_key_test.go` (new).
- Tests: `TestUpdateRemovesProxyKey`, `TestUpdateRemovesProxyFalse`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRemovesProxy' -count=1`.
- Red step: `TestUpdateRemovesProxyFalse` fails while the 2026-11-18 hold stands.
- Depends on: G12.
- Commit: `update: the Bitbucket proxy is not a switch (D3905)`.
- Reviewer tier: opus, independent review.

### G14: update copies git values into the bundle (tier medium)
- Acceptance: for each `bitbucket-token` and `github-app-key` copy holding a value the bundle lacks, update copies the newest version in, as the operator, a repository's own Bitbucket token as `bitbucket-token--<slug>`; the bundle wins when both exist, one line; a run in flight gets an `inFlightSteps` line only if the step can reach it (D3904, F14).
- Files: `internal/cli/update_git_copies.go` (new), `internal/cli/update_git_copies_test.go` (new), `internal/cli/init_stages.go`, `internal/cli/update_in_flight.go`.
- Tests: `TestUpdateCopiesGitValuesIntoBundle`, `TestUpdateBundleWins`, `TestUpdateCopyNamesRepoToken`, `TestUpdateLeavesARunInFlightRunning` (extended).
- Command: `go test ./internal/cli/ -run 'TestUpdateCopiesGit|TestUpdateBundleWins|TestUpdateCopyNames|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: `TestUpdateCopiesGitValuesIntoBundle` fails with no step.
- Depends on: none.
- Commit: `update: git values move into the credentials service (D3904)`.
- Reviewer tier: opus, independent review.

### G15: `secrets set` writes git names to the bundle (tier small)
- Acceptance: `secrets set bitbucket-token|github-app-key` writes the bundle entry (as `creds set` does) and prints one line saying so (R4, release 1).
- Files: `internal/cli/secrets_git.go` (new), `internal/cli/secrets_git_test.go` (new), `internal/cli/creds.go`.
- Tests: `TestSecretsSetGitNameWritesBundle`.
- Command: `go test ./internal/cli/ -run TestSecretsSetGitNameWritesBundle -count=1`.
- Red step: fails while `storeSecret` writes a container.
- Depends on: none.
- Commit: `secrets: a git credential is stored in the service`.
- Reviewer tier: opus, independent review.

### G16: docs and release notes, release 1 (tier small)
- Acceptance: `SECURITY.md` and `docs/git-providers.md` describe one holder; the plugin skills name no `secrets set bitbucket-token`; the release notes' `### For operators` is "run `fugaro update`" plus its copy and proxy-key lines.
- Files: `SECURITY.md`, `docs/git-providers.md`, `docs/releases/vX.Y.Z.md`, `plugin/skills/**` (the lines naming the git secrets).
- Tests: the Docs filter and the plugin tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`.
- Red step: a pinned sentence naming the per-repository default fails once changed in one place only.
- Depends on: G4–G10, G13, G14, G15.
- Commit: `docs: git credentials have one holder`.
- Reviewer tier: opus, independent review.

## Slice 3 (release 2): the old copies go

### G20: no job mounts a git credential (tier large)
- Acceptance: `ServiceHeldSecretNames` holds `github-app-key` and `ProxiedGitSecretNames` every Bitbucket repository; `modules/project` mounts and grants neither; `coordinator_app_key` goes; `modules/workflow` is deleted if no root instantiates it (U2), else its git lists are emptied.
- Files: `internal/config/providers.go`, `deploy/terraform/gcp/modules/project/sa.tf`, `deploy/terraform/gcp/modules/project/job.tf`, `deploy/terraform/gcp/modules/installation/coordinator.tf`, `deploy/terraform/gcp/modules/workflow/**`.
- Tests: `TestRunJobsMountNoGitSecret` (new), the `terraform`-tag module tests.
- Command: `go test ./internal/config/ -run TestRunJobsMountNoGitSecret -count=1 && go test -tags terraform ./internal/infra/... -run 'Project|Coordinator' -count=1 && terraform fmt -check -recursive deploy/terraform`.
- Red step: `TestRunJobsMountNoGitSecret` fails while a module mounts one.
- Depends on: G10, G11, G12, G16 (release 1 shipped).
- Commit: `infra: no job mounts a git credential`.
- Reviewer tier: opus, independent review.

### G21: update retires the copies (tier medium)
- Acceptance: `retireProjectCopies` gains the git class: the repository and project-wide `bitbucket-token` and `github-app-key` containers are retired once the bundle holds the value and no deployed job names them, and the bundle's `bitbucket-read-consumer` entry is removed (O2); one line each, an `inFlightSteps` row.
- Files: `internal/cli/update_retire_copies.go`, `internal/cli/update_retire_git_test.go` (new), `internal/cli/update_in_flight.go`.
- Tests: `TestUpdateRetiresGitCopies`, `TestUpdateKeepsCopyAJobNames`, `TestUpdateLeavesARunInFlightRunning` (extended).
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiresGitCopies|TestUpdateKeepsCopyAJobNames|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: `TestUpdateRetiresGitCopies` fails with no class.
- Depends on: G14, G20.
- Commit: `update: the git credential copies are retired`.
- Reviewer tier: opus, independent review.

### G22: the read consumer goes (tier small)
- Acceptance: `BitbucketReadPath`'s mint, `bitbucket.MintAccessToken` and `ServiceReadTokens` go; `creds set bitbucket-read-consumer` is refused naming nothing to do (D3903).
- Files: `internal/credsvc/bitbucket.go`, `internal/gitprov/bitbucket/oauth.go`, `internal/gitprov/bitbucket/service.go`, `internal/cli/creds.go`.
- Tests: `TestNoReadConsumerRoute`, `TestCredsSetRefusesReadConsumer`.
- Command: `go test ./internal/credsvc/ ./internal/cli/ -run 'TestNoReadConsumerRoute|TestCredsSetRefusesReadConsumer' -count=1`.
- Red step: `TestNoReadConsumerRoute` fails while the route answers.
- Depends on: G5, G10, G16.
- Commit: `credsvc: no second Bitbucket credential (D3903)`.
- Reviewer tier: opus, independent review.

### G23: `secrets set` refuses git names (tier small)
- Acceptance: `secrets set bitbucket-token|github-app-key` is refused in one line naming `fugaro creds set`; the docs say so (R4).
- Files: `internal/cli/secrets_git.go`, `internal/cli/secrets_git_test.go`, `docs/git-providers.md`, `SECURITY.md`.
- Tests: `TestSecretsSetRefusesGitName`, the Docs filter.
- Command: `go test ./internal/cli/ -run 'TestSecretsSetRefusesGitName|Docs' -count=1`.
- Red step: fails while G15's write path stands.
- Depends on: G15, G21.
- Commit: `secrets: git credentials are stored with creds set`.
- Reviewer tier: opus, independent review.

### G24: the per-repository git secret path goes (tier medium)
- Acceptance: `gitSecretID`, `runGitCredential`'s repository mode, `jobGitEnv`'s mount and `CatalogBuildSpec`'s unread `GitSecretID` go (D3901, F13).
- Files: `internal/cli/gitsecret.go`, `internal/cli/gitcred.go`, `internal/cli/imagecheck.go`, `internal/backend/gcp/catalog.go`.
- Tests: `TestNoBuildReadsAGitSecret` (new).
- Command: `go test ./internal/cli/ ./internal/backend/gcp/ -run TestNoBuildReadsAGitSecret -count=1`.
- Red step: fails while `gitSecretID` exists.
- Depends on: G16; **and catalog-builds-are-the-projects E3 (D3817, draft #5106), outside this plan**.
- Commit: `image: no build reads a git secret (D3901)`.
- Reviewer tier: opus, independent review.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | G1, G6, G11, G14, G15 |
| 1 | G1c, G2, G12 |
| 2 | G3, G4, G5, G7, G10, G13 |
| 3 | G8, G9 |
| 4 | G16 (release 1 cut after it) |
| 5 | G20, G22, G24 |
| 6 | G21 |
| 7 | G23 |

Critical path (from `fugaro plan graph`): G1 → G2 → G3 → G8 → G16 → G20 → G21 → G23, eight levels. G1 → G2 → G3 is sequential because each registers a route in `internal/credsvc/server.go`.

**Edges kept:** every edge in the graph is kept, each with its reason; none carries only an interface worth a contract. **Edges broken:** none. **Considered and declined:** a contract over the three person routes (client stubs, the dispatch moved to an integration task) lets the CLI callers start at level 1 and removes the `server.go` chain, one level shorter, for three more tasks; the release boundary between G16 and G20 dominates the wall clock, and `fugaro plan graph` reported no gain for the break, so it was undone. The decoupling switch (`planning.decoupling`) is on.

**Shared files:** no level holds two writers of one file. Files written at two levels: `internal/credsvc/server.go` (G1, G2, G3; levels 0–2), `internal/cli/creds.go` (G15, G22), `internal/cli/update_in_flight.go` (G14, G21), `internal/cli/secrets_git.go` (G15, G23), `docs/git-providers.md` and `SECURITY.md` (G16, G23).

**Estimate:** fugaro 0.37.0's `plan graph` printed no estimate line for this plan (its output carries levels and the critical path only), so none is quoted; any figure would be informational and reserve no budget. 22 runs, every one with an independent security review.

## Checks the plan takes

- **Check 1100** (owner, after release 1 and `fugaro update`): a run on a Bitbucket repository that had `proxy: false` pushes through the proxy; `fugaro image build <entry>` on a Bitbucket repository and `fugaro doctor --check-github-app` succeed with the owner's Secret Manager access revoked for the git containers; the service's audit shows each request.
- **Check 1101** (owner, after release 1): `fugaro project enroll` on a Bitbucket and a GitHub repository with no `fugaro.yaml` opens the starter pull request through the act route; no token appears anywhere in the output.
- **Check 1102** (owner, after release 2): `fugaro update` with a run in flight: the run finishes; no job mounts `bitbucket-token` or `github-app-key`; the copies are gone from Secret Manager (U1).

Checks 1103–1109 stay reserved.

## After-deploy steps

None beyond `fugaro update`: G14 copies the values, G13 removes the key, G21 retires the copies. Each release's notes say so under `### For operators` (G16 and the release-2 notes).
