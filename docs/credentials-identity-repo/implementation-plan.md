# Implementation plan: the run identity carries the repository

**Status: plan only; nothing is implemented; no task approved.** Each task needs the owner's explicit go before any run starts. Every task touches a security path (identity, credentials code, Terraform, `SECURITY.md`): a security reviewer reviews it, and landing needs the owner's word.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where they differ. It is phased (R1): **phase 1** (T1 to T7, T12 and T13) signs and reads the name with the table as the fallback; **phase 2** (T8 to T11) removes the table, after one release carrying phase 1 and once no run that started before that deploy is still in flight (R1, D3820).

## Conventions every task follows

- Rules files: `CLAUDE.md` (the runs-in-flight HARD RULE, independent components ignore unknowns), `.claude/rules/credentials-service.md`; pointers, not copies.
- **Always:** a failing test first; one commit per task; the pull request names its `T#` and `D#`; run the task's targeted tests.
- **Ask first:** any change to which identities the service admits, to the ceiling `allow_repos` sets, to `BuildServedSecretClasses`, or to `SECURITY.md`'s signer text.
- **Never:** a secret-shaped literal in a test; a live cloud action by an agent; editing outside the task's Files; a route that guesses a repository; the repository name taken from a request when an identity carries one; a `*` in a signed name.
- A claim field is `omitempty`, never changes meaning, and an absent claim reads as empty (F3, F4).

## Global constraints and review focus

| Failure mode | Pinned by |
| --- | --- |
| the ticket route refuses a name that is not canonical, does not hash to the slug, or is not admitted | T2 |
| a verifier re-checks the name on read and refuses a malformed one, and reads an absent one as the table's answer | T1, T3 |
| a repository removed from `allow_repos` stops being served within the policy read's freshness | T4, T5, T6, T12 |
| a run in flight at the upgrade, and an identity without the claim, keep working in phase 1 | T3, T12 |
| the claim set stays under 1000 bytes, and a name that would exceed it is refused with a clear message | T2 |
| the audit and service lines keep the slug | T2, T3 |

## Decoupling

`planning.decoupling` is on. The one candidate edge was the verifier (T3) off the issuer (T2), which needs only what the claim is. The graph read says breaking it gains nothing (the path weight, as the graph counts it, goes from 12 to 13, `improves` false), so no contract and no integration task were built, and T1 is an ordinary task that both sides wait on.

## Phase 1: sign and read the name, the table as the fallback

### T1 repo-claim (tier small)
- **Acceptance:** one place answers what the repository claim is from now on: the claim key and its `token.Claims` field (`omitempty`), `ValidateRepoClaim(slug, name)` (canonical form per `task.CanonicalRepo`, no `*`, `task.Slug` of it equals the slug), and `ResolveRepo(claimed, slug, table, fence)` (the claim first, the table where it is absent, a refusal where neither answers, and the claim must agree with the table where the scope's table is a fence, R7); `claimSet` writes the claim only when present, and `ClaimsSize` counts it. `ValidateRepoClaim` checks the form with `projectpolicy.Canonical` (provider included), not `task.CanonicalRepo` alone. A short document lists every reader that must move to it. `SECURITY.md` gains the paragraph stating that the ceiling on a signed repository is `allow_repos`, and who can write it, which D3740 requires before any route moves to it.
- **Files:** `SECURITY.md`, `internal/budget/token/token.go`, `internal/budget/token/token_test.go`, `internal/credsvc/identityrepo.go` (new), `internal/credsvc/identityrepo_test.go` (new), `docs/credentials-identity-repo/repo-claim.md` (new).
- **Interfaces:** produces the claim, `ValidateRepoClaim` and `ResolveRepo`; consumed by T2, T3 and T4.
- **Verification:** `go test ./internal/budget/token ./internal/credsvc -run 'RepoClaim|ResolveRepo|TestMintClaims|ClaimsSize'`.
- **Depends on:** none.

### T2 ticket-signs-the-name (tier small)
- **Acceptance:** the ticket route signs the name it already holds into the record's claims, after `ValidateRepoClaim` and `AdmitRepo` read through the scope's policy hook (`sc.Policy()`), and refuses with the existing refusal vocabulary when either fails; a policy that cannot be read is answered as unavailable and an unpublished one signs only the table's name (R5); the orchestrator class signs the same validated name (R8); the size check covers it, and a claim set over the cap omits the name while the table can still answer in phase 1 (phase 2 refuses it); `Record.Claims` writes it `omitempty` (D3740, F4, F6).
- **Files:** `internal/identitywire/wire.go`, `wire_test.go`, `internal/credsvc/identity_ticket.go`, `identity_ticket_test.go`, `identity_record.go`, `identity_record_test.go`.
- **Verification:** `go test ./internal/identitywire ./internal/credsvc -run 'Ticket|Record|IdentityWire'`.
- **Depends on:** T1 (the claim and `ValidateRepoClaim` it uses).

### T3 verifier-reads-the-name (tier small)
- **Acceptance:** `verifyRun` reads the claim into the identity, re-validated, and the global gate, the scope seam and review and shared pairing resolve the repository through `ResolveRepo`, with the table as the fallback for every class including the profile-job class; `Forge.Covers` moves to the claim and `AdmitRepo`; `serverRunScope.forge` and `serverRunScope` carry the name (`identitywire.RunScope.Repo` stays the slug, by contract); the gate keeps the workspace fence (R7); an identity without the claim behaves exactly as today.
- **Files:** `internal/credsvc/auth.go`, `server.go`, `scope.go`, `review.go`, `scope_installation.go`, and their tests (`auth_test.go`, `server_test.go`, `review_test.go`, `scope_installation_test.go`).
- **Verification:** `go test ./internal/credsvc -run 'Verify|Scope|Review|Shared|Gate'`.
- **Depends on:** T1.

### T4 run-routes-read-the-name (tier small)
- **Acceptance:** vertex, the provider route, the git mint, the profile-job scope and the bitbucket proxy (run branch and `pairingCovers`) take the repository from the identity and re-check `AdmitRepo` on it per call (R3), including the storage token and the workflow-secret routes, which today check nothing but the table; a project with no published policy keeps the table's answer in phase 1, and an unreadable policy is answered as unavailable (R3), pinned by a test.
- **Files:** `internal/credsvc/vertex.go`, `forward.go`, `github.go` (including `callScope`), `bitbucketproxy.go`, `storagetoken.go`, and their tests.
- **Verification:** `go test ./internal/credsvc`.
- **Depends on:** T3 (the identity's field is its file).

### T5 body-routes-use-allow-repos (tier small)
- **Acceptance:** the routes that take a repository from a request body (github read, merge, issue, bitbucket, label) check it with `AdmitRepo` per call instead of the table (D3741); the label route has a rule for a GitHub-versus-Bitbucket ambiguity (both spellings admitted refuses), pinned by a test; as in T4, a project with no published policy keeps the table's answer in phase 1 and an unreadable policy is answered as unavailable (R3).
- **Files:** `internal/credsvc/githubread.go`, `mergemint.go`, `issueroute.go`, `bitbucket.go`, `labelroute.go`, `labelroute_bitbucket.go`, and their own tests (not the shared workspace fakes, which T6 owns).
- **Verification:** `go test ./internal/credsvc`.
- **Depends on:** none: it uses `AdmitRepo`, not the claim.

### T6 build-and-workspace-fence (tier small)
- **Acceptance:** the build class checks the repository with `AdmitRepo`, and the workspace fence checks the name against the account's own list (D3741); as in T4, a project with no published policy keeps the table's answer in phase 1 and an unreadable policy is answered as unavailable (R3).
- **Files:** `internal/credsvc/buildtoken.go`, `scope_workspace.go`, `workspace.go`, and their tests, including the shared fakes `github_workspace_test.go` and `bitbucket_workspace_test.go`.
- **Verification:** `go test ./internal/credsvc -run 'Build|Workspace'`.
- **Depends on:** none: it uses `AdmitRepo`, not the claim.

### T7 launcher-sends-the-name (tier small)
- **Acceptance:** the ticket request carries an optional `repo`; the ticket route checks it passes `ValidateRepoClaim` (canonical form, no `*`, `task.Slug` of it equals the slug) and `AdmitRepo`, and uses it where the table has no answer; with no published policy a name the table lacks is refused (R5); a CLI newer than the service gets the existing upgrade sentence, and an older CLI that omits it is served from the table in phase 1.
- **Files:** `internal/identitywire/wire.go`, `wire_test.go`, `internal/cli/launch_identity.go`, `launch_identity_test.go`, `internal/credsvc/identity_ticket.go` (including `ticketAccountAdmitted`, which checks a shared row with `AdmitRepo` and not `slices.Contains`), `identity_scope.go` (the launch scope judges the validated name instead of refusing an unknown slug).
- **Verification:** `go test ./internal/identitywire ./internal/cli ./internal/credsvc -run 'Ticket|IdentityWire|Scope'`. Release note: a new CLI against an old service fails until `fugaro update`, the existing posture.
- **Depends on:** T2.

### T13 record-the-phase-1-deploy (tier small)
- **Acceptance:** `fugaro update` records the time of the first deploy of a service that carries T2 in the installation's credentials-service block, and never moves it afterwards, on this release or a later one (R1, U6). It is recorded where the image is deployed (`deployCredentialsService`), because `recordCredentialsServiceReady` runs per repository and never on an installation with none.
- **Files:** `internal/cli/init_stages.go`, `init_credentials.go`, `init_credentials_test.go`, `internal/localcfg/localcfg.go`.
- **Verification:** `go test ./internal/cli ./internal/localcfg -run 'Credentials|TestUpdate'`.
- **Depends on:** T2 (the recorded time must come from a service that signs the name).

### T12 identity-repo-end-to-end (tier medium)
- **Acceptance:** one hermetic test: a workspace claim outside the owner's list is refused, and a repository covered only by a glob is served, through the ticket route with the launcher's name (T7) and an empty table; an identity without the claim is served from the table; a removed repository is refused on a run route, the storage token and workflow-secret routes, a body route and the build class; a malformed or non-hashing name is refused at the ticket and on read.
- **Files:** `internal/credsvc/identity_repo_e2e_test.go` (new).
- **Verification:** `go test ./internal/credsvc -run IdentityRepoEndToEnd`.
- **Depends on:** T2, T3, T4, T5, T6, T7.

## Phase 2: after one release and one identity lifetime

### T8 service-drops-the-table (tier medium)
- **Acceptance:** `Config.Repos`, `RepositoryTableFor`, `installationRepos` and the table fallback in `ResolveRepo` are gone; the service starts with an empty job table: the three `NewServer` guards, the `credentialsServiceJobAccounts` guard and the `NewAuthenticator` no-job-class check go (F13, R6); the ticket route needs the name from the launcher (R2).
- **Files:** `internal/credsvc/server.go`, `auth.go`, `review.go`, `identity_ticket.go`, `identity_scope.go`, `scope_installation.go` (`installationRepos`, `Covers`), `github.go` (its `installationRepos` call), `identityrepo.go` (the fallback), `internal/cli/credentials_serve.go`, and their tests; `buildtoken.go` is T6's.
- **Verification:** `go test ./internal/credsvc ./internal/cli -run 'NewServer|NewAuthenticator|EmptyJobTable|Ticket|Scope|CredentialsServe'`.
- **Depends on:** T12, T7, and the release and in-flight check of R1; its release carries T9, which enforces them.

### T9 terraform-and-deployer-drop-the-table (tier medium; may split at the run)
- **Acceptance:** `fugaro update` refuses to deploy the phase-2 service while a run that started before the time T13 recorded is still running, launching or pending, and says how many (count only, no wait of days; D3820). Three cases: an installation with no service yet passes (no runs in flight); one that never ran phase 1, or whose local config lacks the time (a second machine, U6), counts every run in flight and moves when there is none, the time then being recorded (amended 2026-12-17, Check 980); the module no longer validates `job_accounts` as non-empty; the key bundle container and the service deploy with no repository; `CredentialsJobAccounts` returns an empty table with no error and renders `[]`, never `null`; `fugaro update` deploys the service for every installation with a Firebase backend.
- **Files:** `deploy/terraform/gcp/modules/installation/credentials.tf`, `variables.tf`, `deploy/terraform/gcp/roots/installation/tests/installation.tftest.hcl`, `internal/infra/tfvars.go`, `installation_test.go`, `internal/cli/init_stages.go`.
- **Verification:** `terraform -chdir=deploy/terraform/gcp/roots/installation test -filter=tests/installation.tftest.hcl` and `go test ./internal/infra ./internal/cli -run 'Credentials|TestUpdate'`.
- **Depends on:** T8 and T13; it ships in the same release as T8.

### T10 doctor-and-messages (tier small)
- **Acceptance:** no message says the service needs a repository job (F14); `credentials-service-deployed` says what an empty table means.
- **Files:** `internal/cli/doctor_brokering.go`, `doctor_brokering_test.go`, `review.go`, `validate.go`, `ee/coordinator/cli/coordinator.go`, `scripts/live-checks/check191_test.sh`.
- **Verification:** `go test ./internal/cli ./ee/coordinator/... -run 'TestDoctorBrokeringCredentialsServiceDeployed|TestLaconic|Review|Validate'`.
- **Depends on:** T8.

### T11 docs (tier small)
- **Acceptance:** `SECURITY.md` states the new ceiling and the claim; the contract, the rule, the runbook, the live checklist and the sibling plan's first-key ordering say what is now true.
- **Files:** `SECURITY.md`, `docs/job-model/contract-run-scope.md`, `.claude/rules/credentials-service.md`, `docs/credentials-service/runbook.md`, `docs/provider-routes-onboarding/implementation-plan.md`.
- **Verification:** `go test ./internal/cli -run 'TestDocs|Runbook|Posture'`.
- **Depends on:** T8.

## Levels and critical path

| Level | Tasks |
| --- | --- |
| 1 | T1, T5, T6 |
| 2 | T2, T3 |
| 3 | T4, T7, T13 |
| 4 | T12 |
| 5 | T8 (after the release) |
| 6 | T9, T10, T11 |

Critical path (the graph's read): T1, T2, T7, T12, T8, T10 (six tasks). Rolling back after phase 2 is not supported on an installation that only ever had an empty table: the phase-1 service refuses to start with one (known; R6). Owner-run **Check 1013**, after the release that carries T9: update a project with no repository, `fugaro secrets set <entry>-api-key`, enrol a repository covered only by a glob, launch a run, then remove it from `allow_repos` and see the next call refused. Reserved on `main` only; open pull requests were not searched.
