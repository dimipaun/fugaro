# Reconciliation: every git credential goes through the credentials service

Checked against `main` at `ec21005ee3`, 2026-12-09. Where this document and `spec.md` disagree, this document wins. Decisions D3900–D3929 and Checks 1100–1109 are this spec's block.

## Assumptions

- A1. "Git credentials" are the Bitbucket access tokens (`bitbucket-token`, the `bitbucket-token--<name>` family) and the GitHub App's private key (`github-app-key`), plus the Bitbucket read consumer (`bitbucket-read-consumer`), which is the Bitbucket person-read route's source today. Model credentials are out of scope.
- A2. "Through the service" means the credentials service (`internal/credsvc`) holds the value in its bundle and either does the act itself (proxy, label, merge) or hands out a short-lived token scoped to one repository. A raw upstream value never leaves the service.
- A3. The workspace service (`bundle_workspace.go`) is a credentials service too: a workspace-routed run that gets its git credential from it already complies.
- A4. The credentials service is on for every installation (`fugaro update` deploys it everywhere, CLAUDE.md "Cloud side"), so "the service is off" is not a state this spec keeps.
- A5. `fugaro creds set` writing the bundle is the one way a person stores a git credential; reading one back stays the service's alone.

## What the repository already has

| Spec concept | Already there |
| --- | --- |
| Service holds the git credential | The bundle (`config.CredentialsBundleSecret`) holds `github-app-key`, `bitbucket-token`, `bitbucket-token--<name>` (D2350) and `bitbucket-read-consumer`; the service reads git values from the bundle only (`internal/credsvc/bundle.go`, `bitbucketproxy.go` `bundleTokensOf`) |
| Run gets a short-lived token | GitHub: `MintPath` `/v1/github/installation-token` (`github.go`). Bitbucket: `BitbucketProxyPrefix`, the job never sees the token (`bitbucketproxy.go`, `internal/gitproxy`) |
| Person read | GitHub: `GitHubReadPath` (`githubread.go`, `VerifyPersonCaller`, read permissions). Bitbucket: `BitbucketReadPath` (`bitbucket.go`), minted from the read consumer (`bitbucket.MintAccessToken`), reaches the whole workspace |
| Build | `BuildTokenPath` `/v1/build/token` (`buildtoken.go`) for the project build identity: a GitHub read token, or a Bitbucket proxy grant (D2302) |
| Daemon writes | `MergeMintPath`, `LabelPath`, `IssuePath`: the service mints a bound token or does the act |
| Retiring copies | `update_retire_copies.go` `retireProjectCopies` (IS13/D3325, KS16): mark, drop the state row, delete once no deployed job names the container |
| Copying values | `update_workflowsecrets.go` `copyWorkflowSecretsToGrammar`: the operator copies the newest enabled version |
| In-flight safety | `update_in_flight.go` `inFlightSteps`, `docs/design/update-in-flight.md` |

## Findings

**Bitbucket**

- F1 (Gap). Run jobs of a non-proxied repository read a mounted `bitbucket-token` (`internal/runner` via `providers.FromEnv`, `FUGARO_BITBUCKET_TOKEN`). Proxying is a switch: `project_secrets.bitbucket-token.proxy` (`config.ProjectSecret.Proxying`), the node's `bitbucket_token` block (`projectpolicy.DeriveBitbucketToken`), the runner's `proxiedBitbucket` gate (`internal/runner/project.go`), Terraform's drop (`infra.RepoSpec.DropsBitbucketToken`, `config.ProxiedGitSecretNames`). `update_proxy_switch.go` flips it on unless `proxy: false` was written. Consequence: with the switch gone, every one of these readers changes in one slice.
- F2 (Gap). `fugaro image build <entry>`, `fugaro followups` (the person arm), `fugaro update`'s catalog guard and lift read the token from Secret Manager with the person's credentials (`catalog_provider.go` `bitbucketProviderEnv`); `openRepoProvider` has a service arm for GitHub and skips Bitbucket.
- F3 (Gap). `fugaro project enroll`'s starter pull request reads the repository's own or the project-wide token and pushes with it (`project_enroll_starter.go` `enrolStarterToken`). No service route lets a person write.
- F4 (Bug, outside this spec). `enrolStarterHosts(token)` passes the token as the provider kind; on Bitbucket the refusal prints the token. Owner 2026-12-09: a hotfix now, separate from this plan (#5164).
- F5 (Exists, dead path). A state save into a Bitbucket repository (`workspace_state.go` `stateHostsFor`, `stateBitbucketHost`) is refused today: both callers pass `""`. Its refusal tells the person to `secrets set bitbucket-token`. Consequence: the save gets the same service route as F3, and the message changes.
- F6 (Gap). `doctor --check-bitbucket-token` reads the service's bundle container directly with the person's credentials and calls Bitbucket with each token (`doctor_brokering.go` `doctorBundleChecks`, `walkBitbucketTokens`).
- F7 (Gap). Shell-only readers (`orchestrator_triage.go`, `image_survey.go`, `update_jobimages.go` `checkoutJobRepos`) open providers from `os.Environ()` and work only with an exported `FUGARO_BITBUCKET_TOKEN` or App key.
- F8 (Exists). The person read route mints from a second credential, the read consumer, whose token reaches the whole workspace (U3 in its own code). D3903 retires it: person reads go through the proxy.

**GitHub**

- F9 (Gap). `config.ServiceHeldSecretNames` is `[]` (C2.2 shipped, C2.3 did not): every shared project job still mounts `github-app-key` and holds its accessor (`modules/project`); `providers.FromEnv` simply does not read it when `FUGARO_CREDENTIALS_SERVICE_URL` is set. A launch that withholds that URL (`credentialsServiceLaunchEnv` returns nil: a profile `CredentialsServiceServesProfile` does not serve, or no URL in the local config) mints in-job from the mount.
- F10 (Gap). The coordinator (`ee/coordinator/cli/coordinator.go` `coordinatorAppCredential`) mints from a mounted App key (`coordinator.tf` `coordinator_app_key`, D365). `GitHubReadPath` deliberately does not admit the coordinator.
- F11 (Gap). App-level diagnostics sign as the App: `doctor --check-github-app` (`githubapp.go` `checkGitHubApp`), setup/update's App check (`init.go` `appPreCheck`), `project sync --github-app-key` (`project_enroll.go` `syncAppKey`). No service route answers an App JWT question.
- F12 (Exists). `githubProviderEnv` reads the key only when the repository is not served (`appliedBuildMountsServed` false: no `credentials_service` block or the repository not in `lc.Repos`). With A4 that fallback goes.

**Both**

- F13 (Gap, blocked). Per-repository builds (`image.go`, `image_refresh_steps.go`, `init.go`'s first build, `imagecheck.go` `submitRebuild`) mount the git secret into Cloud Build; the per-repository check job reads its mount (`imagecheck.go` `jobGitEnv`). The build class is withdrawn (2026-12-05, #4903): a repository build account cannot mint the ID token the service verifies. The project build identity can (`build_identity.tf`, `roles/iam.serviceAccountOpenIdTokenCreator` on itself), and catalog builds already use `/v1/build/token`. catalog-builds-are-the-projects D3815/D3817 removes the per-repository build account, the derived build and the per-repository check job.
- F14 (Gap). Nothing copies a git value from a Secret Manager copy into the bundle; an installation can hold two different values (bundle and copy). `secrets set bitbucket-token|github-app-key` writes the copies (`secrets.go` `storeSecret`, `gcp.SecretID`, `gcp.ProjectSecretID`); `creds set` writes the bundle.
- F15 (Rule). This spec reverses recorded decisions: D145's Bitbucket half and D147's per-installation opt-in (credentials-service), D365 (coordinator key), D363 and plan G9 (bitbucket-credentials), D473 (a Bitbucket profile's shared job mounts `bitbucket-token`, bitbucket-workspace-token), D502 opt-in, D493/D1275 `--proxy`, plan G9 (secrets-brokering), D2306 (update turns the switch on) and the 2026-11-18 ruling that update never lifts `proxy: false`. D2314 (a second workspace keeps the mounted credential) goes with the mounts; the proxy already picks the narrowest covering token across workspaces (D2354/D2355).
- F16 (Rule). Docs pin today's behaviour: the `secrets set` help, `docs/git-providers.md`, `SECURITY.md`'s credential tables, `plugin/skills` lines that name `secrets set bitbucket-token`. Each change runs `go test ./internal/cli/ -run Docs` and the plugin tests.
- F17 (Open). Dead Terraform: `modules/workflow` (`sa.tf` `service_held_secret_names`, `proxied_git_secret_names`) appears to have no instantiating root (U2); Go still mirrors it. Removing it belongs to the release-2 retirement.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3900 | How does a person's push (enroll starter, state save) get its credential? | The service does the act: a person route that pushes one named file on a `fugaro/` branch and opens the pull request, bound to the installation's inventory and audited, like `LabelPath` | 2026-12-09: as recommended. No write token leaves the service. |
| D3901 | Per-repository builds and check job | Depend on catalog-builds-are-the-projects E3 (D3817): they go, every build runs as the project build identity | 2026-12-09: as recommended. This plan's build half waits on that task; no self-grant. |
| D3902 | App-level diagnostics and the Bitbucket token probe | The service answers them: a person route reporting the App's installations and permissions per repository, and probing each Bitbucket token | 2026-12-09: as recommended. |
| D3903 | Person Bitbucket reads | Keep the read consumer | 2026-12-09: **not the recommendation**. "Since we can enforce whatever we want at the proxy level, no read-only token on top of the read-write one": person reads go through the proxy with the bundle's token, the proxy enforcing read-only; the read consumer and `BitbucketReadPath`'s mint go. |
| D3904 | A value only in a Secret Manager copy | Update copies the newest into the bundle (a repository's own Bitbucket token becomes `bitbucket-token--<slug>`), then retires the copies once no deployed job names them; the bundle wins when both exist, one line | 2026-12-09: as recommended. |
| D3905 | A written `proxy: false` | Update removes the key with one line | 2026-12-09: as recommended. Reverses the 2026-11-18 hold. |
| D3906 | Releases | Two: readers first, retirement second | 2026-12-09: as recommended. |

**Resolutions** (one defensible answer, stated rather than asked):

- R1 (F9). `ServiceHeldSecretNames` gets `github-app-key`; no job mounts it or holds its accessor (release 2). Every launch carries the service URL (A4); the keyed arm of `providers.FromEnv` goes.
- R2 (F10). The coordinator is admitted to the person-read class's GitHub read the way it already is for Bitbucket (`VerifyReadCaller`), then to the proxy per D3903; `coordinator_app_key` goes. Reverses D365.
- R3 (F7). Shell-only readers open the repository's provider through the service like the rest (`openRepoProvider`); an exported key is no longer read anywhere.
- R4 (F14). `secrets set` refuses `bitbucket-token` and `github-app-key` naming `creds set` (release 2); in release 1 it writes the bundle instead, so the two cannot drift again.
- R5 (F2, D3903). A person read on Bitbucket is a proxy request authenticated as a person (`VerifyPersonCaller`), repository-bound to the inventory, read-only by `gitproxy.Decide` (the review-run read rule), audited per request.
- R6. Every git operation now depends on the service: a run halts as today (D143); a local command fails at once with one line naming the service and `fugaro doctor`.

## Open tensions and items

- None between answers.
- O1. D3900's route is a new person write path. Its admission (any person on the people list, or only an owner) and per-repository rate limit are set in the contract task; the plan recommends: any person on the people list, a fixed path set (`fugaro.yaml`, the state-save tree), `fugaro/` branches only, ten per hour per repository like `MergeMintPath`.
- O2. D3903 removes the read consumer, which `bitbucket-credentials` D361/D362 introduced for the coordinator. Release 2 deletes `bitbucket-read-consumer` from the bundle with update's retirement line.

## UNVERIFIED

- U1. Whether Cloud Run lets a started execution keep a deleted secret's environment value. The retire step's "no deployed job names it" guard and two releases make it moot; settled by Check 1102.
- U2. Whether any root still instantiates `modules/workflow`. A `terraform` grep on `deploy/terraform/gcp` settles it in the release-2 task.
- U3. Whether any live installation still has per-repository build accounts or a per-repository check job (catalog-builds F5). Settled by that plan's E3.
- U4. Whether a GitHub App installation's permissions are readable with an installation token (D3902's route may need an App JWT inside the service, which it can sign). Settled in the D3902 contract task.
