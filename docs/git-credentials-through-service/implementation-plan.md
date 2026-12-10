# Implementation plan: every git credential goes through the credentials service

**Status: plan only; nothing is implemented; no task approved.** Each task needs the owner's explicit go before any run starts. Every task is a security path (`internal/credsvc`, `internal/creds`, git providers, Terraform IAM and mounts, write guards, `SECURITY.md`, `.claude/rules`): each gets an independent security review (`fugaro review --pr N`), and landing needs the owner's word.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where they differ. D3900–D3907 were answered by the owner on 2026-12-09; D3903 is not the recommendation (person Bitbucket reads go through the proxy, the read consumer goes); D3900 was amended after review (Bitbucket only) and confirmed.

Two releases (D3906): **release 1** (G1–G16b) moves every reader and writer onto the service and copies stored values into its bundle, leaving the App key's mounts and the Secret Manager copies in place, unread; **release 2** (G20–G24) removes them, the read consumer and the git names of `secrets set`.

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
| The act route admits owners only, the service's own audience only, writes only `fugaro/starter-fugaro-yaml` or `fugaro/state-<stamp>`, create-only, never a run branch, ten per hour per repository | G2 |
| An agent session is refused by the CLI before it calls the act route | G7 |
| The coordinator keeps its narrow permission set | G1, G10 |
| A run in flight on release N-1 still admits and finishes: the node keeps `proxy: true` | G12, Check 1102 |
| `fugaro update` alone migrates: values copied, `proxy` key removed, copies retired, one line each, skips naming their cause | G13a, G14, G21 |
| Both a bundle value and a copy: the bundle wins, one line | G14 |
| The service unreachable: a run halts (D143); a local command fails at once naming `fugaro doctor` (R6) | G4, G7, G8 |

## Slice 1 (release 1): the service routes

### G1: person reads through the Bitbucket proxy; the coordinator's class (tier medium)
- Acceptance: a person (`VerifyPersonCaller`) and the coordinator reach the proxy prefix for one repository in the inventory, dispatched in `aheadOfTheSharedParse` like a build; `gitproxy.Decide` admits reads only; each request is audited with caller and repository; the coordinator is admitted to `GitHubReadPath` minting `CoordinatorTokenPermissions` (R2, R5).
- Files: `internal/credsvc/bitbucketproxy_person.go` (new), `internal/credsvc/bitbucketproxy_person_test.go` (new), `internal/credsvc/scope_installation.go`, `internal/credsvc/auth.go`, `internal/credsvc/githubread.go`.
- Tests: `TestPersonProxyReadsOneRepository`, `TestPersonProxyRefusesWrite`, `TestPersonProxyRefusesRepoOutsideInventory`, `TestPersonProxyCrossClass`, `TestCoordinatorGitHubReadIsNarrow`.
- Command: `go test ./internal/credsvc/ -run 'TestPersonProxy|TestCoordinatorGitHubRead' -count=1`.
- Red step: `TestPersonProxyReadsOneRepository` fails while the proxy prefix needs a run or build identity.
- Depends on: none.
- Commit: `credsvc: a person reads a Bitbucket repository through the proxy (D3903)`.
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
- Acceptance: the route of R8: owners only, the service's own audience only, the bundle's narrowest covering token used inside the service, one file pushed on `fugaro/starter-fugaro-yaml` or `fugaro/state-<stamp>`, create-only, base the default branch, the pull request opened or returned; the state-save repository and path from the published designation; ten writes per hour per repository; fail-closed audit naming person, repository and act. Its client lives in `internal/creds` like `labelclient.go` (D3900, D3907).
- Files: `internal/credsvc/personact.go` (new), `internal/credsvc/personact_test.go` (new), `internal/creds/personact.go` (new), `internal/creds/personact_test.go` (new), `internal/credsvc/server.go`.
- Tests: `TestPersonActOpensPullRequest`, `TestPersonActRefusesNonOwner`, `TestPersonActRefusesPersonAudience`, `TestPersonActRefusesRunBranch`, `TestPersonActRefusesExistingBranch`, `TestPersonActStatePathFromDesignation`, `TestPersonActRateLimited`, `TestPersonActAuditFailsClosed`, `TestPersonActCrossClass`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run TestPersonAct -count=1`.
- Red step: `TestPersonActOpensPullRequest` fails with no route.
- Depends on: none.
- Commit: `credsvc: a person's Bitbucket push is the service's act (D3900)`.
- Reviewer tier: opus, independent review.

### G3: the App and token check route (tier medium)
- Acceptance: a person route answers the App's installations, and per repository its permissions (signed inside the service; U4), and per bundle Bitbucket token whether Bitbucket accepts it and what it covers; no value is returned; audited; the token probe is limited to six per hour per installation (D3902).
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

### G4: Bitbucket reads in `openRepoProvider` (tier small)
- Acceptance: `bitbucketProviderEnv` reads no secret; `openRepoProvider` opens Bitbucket through `bitbucket.PersonProxy` (F2); a service that cannot be reached fails in one line naming `fugaro doctor` (R6).
- Files: `internal/cli/catalog_provider.go`, `internal/cli/catalog_provider_service_test.go` (new).
- Tests: `TestCatalogReadBitbucketThroughService`, `TestCatalogReadReadsNoSecret`, `TestCatalogReadServiceDownOneLine`.
- Command: `go test ./internal/cli/ -run 'TestCatalogRead' -count=1`.
- Red step: `TestCatalogReadReadsNoSecret` fails while `readSecretValue` is called.
- Depends on: G1c.
- Commit: `cli: a Bitbucket repository is read through the service`.
- Reviewer tier: opus, independent review.

### G5: read-token callers move to the proxy client (tier medium)
- Acceptance: `serviceReadAtTheForge`, review verify's `serviceReadProvider`, `update_repos_read.go` and followups' agent arm use `bitbucket.PersonProxy`, not `ServiceReadTokens`.
- Files: `internal/cli/project_job.go`, `internal/cli/reviewverify.go`, `internal/cli/update_repos_read.go`, `internal/cli/followups.go`, `internal/cli/service_read_proxy_test.go` (new).
- Tests: `TestServiceReadsUseThePersonProxy`.
- Command: `go test ./internal/cli/ -run TestServiceReadsUseThePersonProxy -count=1`.
- Red step: fails while a caller names `ServiceReadTokens`.
- Depends on: G1c.
- Commit: `cli: person Bitbucket reads go through the proxy (D3903)`.
- Reviewer tier: opus, independent review.

### G6: environment-only readers (tier small)
- Acceptance: `image_survey.go` and `checkoutJobRepos` open providers through `openRepoProvider`; the orchestrator's triage reads through the orchestrator class's routes (`orchestrator_mergeread.go`); none reads an exported key (R3).
- Files: `internal/cli/orchestrator_triage.go`, `internal/cli/image_survey.go`, `internal/cli/update_jobimages.go`, `internal/cli/env_readers_test.go` (new).
- Tests: `TestEnvReadersIgnoreExportedKeys`, `TestTriageReadsAsTheOrchestrator`.
- Command: `go test ./internal/cli/ -run 'TestEnvReadersIgnore|TestTriageReadsAs' -count=1`.
- Red step: `TestEnvReadersIgnoreExportedKeys` fails while `OpenProvider(os.Environ())` is called.
- Depends on: G4 (uses the Bitbucket arm of `openRepoProvider`).
- Commit: `cli: no command reads a git key from the environment`.
- Reviewer tier: opus, independent review.

### G7: Bitbucket enroll starter and state save through the act route (tier medium)
- Acceptance: the Bitbucket starter and a Bitbucket state save call the act client and read no secret; GitHub keeps the person's login; `agentMarker` refusals stay before the call; the refusal names the service, not `secrets set` (D3900, F3, F5, R8); service down fails in one line (R6).
- Files: `internal/cli/project_enroll_starter.go`, `internal/cli/workspace_state.go`, `internal/cli/workspace_wiring.go`, `internal/cli/project_enroll_starter_test.go`.
- Tests: `TestEnrolStarterBitbucketThroughService`, `TestEnrolStarterAgentRefusedBeforeService`, `TestStateSaveBitbucketThroughService`, `TestStateSaveAgentRefused`.
- Command: `go test ./internal/cli/ -run 'TestEnrolStarter|TestStateSave' -count=1`.
- Red step: `TestEnrolStarterBitbucketThroughService` fails while `enrolStarterToken` is read.
- Depends on: G2. Lands after #5164 (same file).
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

### G10: the coordinator (tier small)
- Acceptance: the coordinator reads GitHub through `GitHubReadPath` (its narrow set) and Bitbucket through the person proxy; `coordinatorAppCredential` goes (R2).
- Files: `ee/coordinator/cli/coordinator.go`, `ee/coordinator/cli/coordinator_service_test.go` (new).
- Tests: `TestCoordinatorReadsThroughService`.
- Command: `go test ./ee/coordinator/cli/ -run TestCoordinatorReadsThroughService -count=1`.
- Red step: fails while the coordinator signs with a mounted key.
- Depends on: G1c.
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
- Acceptance: `DeriveBitbucketToken` publishes `proxy: true` and `allow_repos` = every Bitbucket repository of the inventory, whatever the local `proxy` key says; the `infra/spec.go` disagreement refusal goes; the runner's halt no longer names `secrets allow --proxy=true` (R7, F1).
- Files: `internal/projectpolicy/bitbucket.go`, `internal/projectpolicy/bitbucket_all_test.go` (new), `internal/config/project_secrets.go`, `internal/infra/spec.go`, `internal/runner/runner.go`.
- Tests: `TestEveryBitbucketRepoAdmitted`, `TestProxyFalseStillPublishesTrue`, `TestNoProxyDisagreementRefusal`.
- Command: `go test ./internal/projectpolicy/ ./internal/infra/ -run 'TestEveryBitbucketRepoAdmitted|TestProxyFalseStillPublishesTrue|TestNoProxyDisagreementRefusal' -count=1`.
- Red step: `TestProxyFalseStillPublishesTrue` fails while the local key decides.
- Depends on: none.
- Commit: `projectpolicy: every Bitbucket repository goes through the proxy`.
- Reviewer tier: opus, independent review.

### G13a: update: the switch stage goes (tier medium)
- Acceptance: update removes `project_secrets.bitbucket-token.proxy` with one line (D3905); `update_proxy_switch.go` goes and its callers (`init_policy_migrate.go`, `init_policy_publish.go`, `update_in_flight.go`) stop asking it; a run in flight is unaffected (the node already says `true`).
- Files: `internal/cli/update_proxy_switch.go` (deleted), `internal/cli/init_policy_migrate.go`, `internal/cli/init_policy_publish.go`, `internal/cli/update_in_flight.go`, `internal/cli/update_proxy_key_test.go` (new).
- Tests: `TestUpdateRemovesProxyKey`, `TestUpdateRemovesProxyFalse`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRemovesProxy|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: `TestUpdateRemovesProxyFalse` fails while the 2026-11-18 hold stands.
- Depends on: G12 (the key may go only once nothing reads it).
- Commit: `update: the Bitbucket proxy is not a switch (D3905)`.
- Reviewer tier: opus, independent review.

### G13b: the `--proxy` flag and the dead refusal go (tier small)
- Acceptance: `secrets allow --proxy` and `secrets set --proxy` go; `update_proxied.go` (no caller) is deleted.
- Files: `internal/cli/secrets.go`, `internal/cli/update_proxied.go` (deleted), `internal/cli/secrets_proxy_flag_test.go` (new).
- Tests: `TestSecretsHasNoProxyFlag`.
- Command: `go test ./internal/cli/ -run TestSecretsHasNoProxyFlag -count=1`.
- Red step: fails while the flag parses.
- Depends on: G12.
- Commit: `secrets: no proxy flag`.
- Reviewer tier: opus, independent review.

### G14: update copies git values into the bundle (tier medium)
- Acceptance: following `update_keys.go`, update copies each `bitbucket-token` and `github-app-key` copy the bundle lacks into it through `creds set`'s writer, as an owner; a repository's own token becomes `bitbucket-token--<name>` with its `bitbucket_tokens` record (R9); the bundle wins when both exist, one line; in an agent session or for a non-owner the step skips with one line naming its cause; an `inFlightSteps` line only if the step can reach a run (D3904).
- Files: `internal/cli/update_git_copies.go` (new), `internal/cli/update_git_copies_test.go` (new), `internal/cli/update_keys.go`, `internal/cli/init_stages.go`, `internal/cli/update_in_flight.go`.
- Tests: `TestUpdateCopiesGitValuesIntoBundle`, `TestUpdateBundleWins`, `TestUpdateCopyWritesTokenRecord`, `TestUpdateCopyFoldsSlugName`, `TestUpdateCopySkipsAgentSession`, `TestUpdateCopySkipsNonOwner`.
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
- Acceptance: `SECURITY.md` (and `website/content/security.md`, regenerated with `go run ./internal/clidoc`), `docs/git-providers.md`, `docs/project-layer.md`, `docs/dogfooding.md` and `docs/project-claude-accounts.md` describe one holder.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/git-providers.md`, `docs/project-layer.md`, `docs/dogfooding.md`, `docs/project-claude-accounts.md`.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: a pinned sentence changed in one place only fails.
- Depends on: G4–G10, G13a, G13b, G14, G15.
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

## Slice 3 (release 2): the old copies go

### G20: no job mounts the App key (tier large)
- Acceptance: `ServiceHeldSecretNames` holds `github-app-key`; `modules/project` mounts and grants it nowhere; `coordinator_app_key` goes; the rule file says so (F18, R1).
- Files: `internal/config/providers.go`, `internal/config/providers_test.go`, `deploy/terraform/gcp/modules/project/sa.tf`, `deploy/terraform/gcp/modules/installation/coordinator.tf`, `.claude/rules/credentials-service.md`.
- Tests: `TestServiceHeldSecretNamesHoldTheAppKey` (replacing `TestServiceHeldSecretNamesAreEmptyUntilTheJobGivesTheAppKeyUp`), the installation root's `terraform test`, the `terraform`-tag module tests.
- Command: `go test ./internal/config/ -run TestServiceHeldSecretNames -count=1 && go test -tags terraform ./internal/infra/... -count=1 && (cd deploy/terraform/gcp/roots/installation && terraform test) && scripts/gen-golden-plans.sh && terraform fmt -check -recursive deploy/terraform`.
- Red step: `TestServiceHeldSecretNamesHoldTheAppKey` fails while the list is empty.
- Depends on: G10, G11, G16b (release 1 shipped).
- Commit: `infra: no job mounts the App key`.
- Reviewer tier: opus, independent review.

### G20b: the dead `modules/workflow` goes (tier small)
- Acceptance: `deploy/terraform/gcp/modules/workflow` is deleted; `TestProxiedGitSecretNamesMatchTheModule` and every guard reading it are removed or repointed (F17).
- Files: `deploy/terraform/gcp/modules/workflow/**` (deleted), `deploy/terraform/terraform_test.go`.
- Tests: the `deploy/terraform` package tests.
- Command: `go test ./deploy/terraform/ -count=1 && terraform fmt -check -recursive deploy/terraform`.
- Red step: the guard test fails once the module is gone, until repointed.
- Depends on: G16b.
- Commit: `terraform: the unused workflow module goes`.
- Reviewer tier: opus, independent review.

### G21: update retires the copies (tier medium)
- Acceptance: `retireProjectCopies` gains the git class: the repository and project-wide `bitbucket-token` and `github-app-key` containers are retired once the bundle holds the value and no deployed job names them; the bundle's `bitbucket-read-consumer` entry is removed; one line each, an `inFlightSteps` row; skips name their cause.
- Files: `internal/cli/update_retire_copies.go`, `internal/cli/update_retire_git_test.go` (new), `internal/cli/update_in_flight.go`.
- Tests: `TestUpdateRetiresGitCopies`, `TestUpdateKeepsCopyAJobNames`, `TestUpdateRemovesReadConsumer`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiresGitCopies|TestUpdateKeepsCopyAJobNames|TestUpdateRemovesReadConsumer|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: `TestUpdateRetiresGitCopies` fails with no class.
- Depends on: G14, G20, G22a (the consumer entry goes only once nothing reads it).
- Commit: `update: the git credential copies are retired`.
- Reviewer tier: opus, independent review.

### G22a: the read consumer goes from the service (tier medium)
- Acceptance: `BitbucketReadPath` and its mint go, with their dispatch, scope, bundle kind, audit purpose and wire names (D3903).
- Files: `internal/credsvc/bitbucket.go`, `internal/credsvc/server.go`, `internal/credsvc/scope_installation.go`, `internal/credsvc/bundle.go`, `internal/credsvc/audit.go`.
- Tests: `TestNoReadConsumerRoute`, `TestBundleHasNoReadConsumerKind`.
- Command: `go test ./internal/credsvc/ -run 'TestNoReadConsumerRoute|TestBundleHasNoReadConsumerKind' -count=1`.
- Red step: `TestNoReadConsumerRoute` fails while the route answers.
- Depends on: G5, G10, G25 (no caller left), G16b.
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

### G23: `secrets set` refuses git names (tier small)
- Acceptance: `secrets set bitbucket-token|github-app-key` is refused in one line naming `fugaro creds set`; the docs say so; Check 1102 is in `docs/gcp-live-checklist.md` (R4).
- Files: `internal/cli/secrets_git.go`, `internal/cli/secrets_git_test.go`, `docs/git-providers.md`, `SECURITY.md`, `website/content/security.md`, `docs/gcp-live-checklist.md`.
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
- Depends on: G16b; **and catalog-builds-are-the-projects E3 (D3817, draft #5106), outside this plan**.
- Commit: `image: no build reads a git secret (D3901)`.
- Reviewer tier: opus, independent review.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | G1, G2, G11, G12, G14, G15, G25 |
| 1 | G1c, G3, G7, G13a, G13b |
| 2 | G4, G5, G8, G9, G10 |
| 3 | G6 |
| 4 | G16a |
| 5 | G16b (release 1 cut after it) |
| 6 | G20, G20b, G22a, G24 |
| 7 | G21, G22b |
| 8 | G23 |

Critical path (from `fugaro plan graph`): G1 → G1c → G4 → G6 → G16a → G16b → G20 → G21 → G23, nine levels; release 1 is six of them. `internal/credsvc/server.go` is written by G2 and G3 (G3 waits on G2) and later G22a; `scope_installation.go` by G1 and G22a.

**Edges broken:** none. **Edges kept:** each with its reason in the graph. **Considered and declined:** a contract over the person routes (client stubs, dispatch in an integration task): with G1 dispatching in `scope_installation.go` and G2 independent, only G3 waits on a route task, and the release boundary dominates the wall clock; `fugaro plan graph` reported no gain for the break in round 0, so none is taken. The decoupling switch (`planning.decoupling`) is on.

**Shared files:** no level holds two writers of one file. Files written at two levels: `internal/credsvc/server.go` (G2, G3, G22a), `internal/credsvc/scope_installation.go` (G1, G22a), `internal/cli/creds.go` (G15, G22b), `internal/cli/update_in_flight.go` (G13a, G14, G21: levels 1, 0 and 7), `internal/cli/secrets_git.go` (G15, G23), `SECURITY.md`, `website/content/security.md` and `docs/git-providers.md` (G16a, G23), `docs/gcp-live-checklist.md` and `.claude/rules/credentials-service.md` (G16b, G23 or G20).

**Estimate:** fugaro 0.37.0's `plan graph` printed no estimate line for this plan (its output carries levels and the critical path only), so none is quoted; any figure would be informational and reserve no budget. 27 runs, each with an independent security review.

## Checks the plan takes

- **Check 1100** (owner, after release 1 and `fugaro update`): a run on a Bitbucket repository that had `proxy: false` is admitted and pushes through the proxy; `fugaro image build <entry>` on a Bitbucket repository and `fugaro doctor --check-github-app` succeed with the owner's Secret Manager access to the git containers revoked; the service's audit shows each request.
- **Check 1101** (owner, after release 1): `fugaro project enroll` on a Bitbucket repository with no `fugaro.yaml` opens the starter pull request through the act route; no token appears in any output.
- **Check 1102** (owner, after release 2): `fugaro update` with a run in flight: the run finishes; no job mounts `github-app-key`; the git copies are gone from Secret Manager (U1).

Checks 1103–1109 stay reserved.

## After-deploy steps

None beyond `fugaro update`: G14 copies the values, G13a removes the key, G21 retires the copies. Each release's notes say so under `### For operators` (G16b and the release-2 notes).
