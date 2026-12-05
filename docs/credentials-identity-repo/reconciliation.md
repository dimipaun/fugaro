# Reconciliation: the run identity carries the repository

Checked against `origin/main` at `cf262c1a3` on 2026-12-05. **Where this disagrees with [spec.md](spec.md), this wins.**

## Assumptions

- **A1.** "The repository" is the canonical name `provider/owner/name`, lower-case, as `projectpolicy.Canonical` and `task.CanonicalRepo` spell it. The slug stays the data-isolation key (RTDB, storage prefixes, rules, outcomes, audit).
- **A2.** The goal behind the spec: no table, no apply per repository, a repository covered only by a glob works, and the service and its key bundle deploy for every installation.

## Findings

- **F1 The table does four jobs.** (A) Slug to name on every run-identity route: the global gate (`server.go`, `canonical, paired := sc.Repos()[id.Slug]`), `pairReview`, `pairProfileJob`, `pairShared` (`review.go`), vertex (`vertex.go`), the provider route (`forward.go`), `admitMintRepository`, `profileJobScope` (`github.go`), `claimedRepository` (`scope.go`), the bitbucket proxy run branch (`bitbucketproxy.go`) and `serverRunScope.forge` (`server.go`). (B) A membership gate on routes with no run identity: `githubRepository(s.cfg.Repos, req.Repository)` in `githubread.go`, `mergemint.go` and `issueroute.go`, `workspaceOf` in `bitbucket.go`, `labelHostOf` in `labelroute.go`, and the build class (`buildtoken.go` `servesRepo`, `pairingCovers` in `bitbucketproxy.go`). (C) The ticket route and the launch scope, where the issuer first learns the name (`identity_ticket.go`, `identity_scope.go`). (D) The workspace fence: `workspaceScope.Repos()` (`scope_workspace.go`) holds only the calling account's repositories. An identity-carried name replaces A and C; B and D need another check (D3741).
- **F2 The wire.** The launcher's ticket request carries only the slug. The issuer is the credentials service: it writes an issuance `Record` (`creds/issuance/<slug>/<run>`, holding `token.Claims`) and, on the run's claim call, signs a Firebase custom token with `token.MintAt` as the runs' signer. The ticket route already holds `canonical` from the table (`identity_ticket.go`), so the service alone can start signing the name with no CLI or wire change.
- **F3 A claim needs no version bump.** There is no version field in claims, `Record` or `TicketRequest`. Claims `fb`, `fpr`, `fcr`, `fw`, `fpu` and `fpj` were each added with none (`token.go`); an absent claim reads as empty, and unknown claims are ignored by `verifyRun` and by the runner's `claimsOfPayload`. A claim that is present but malformed is refused. The repository's rules (`CLAUDE.md`: an independent component ignores unknowns, a writer never judges a reader's release, a field never changes meaning) are met.
- **F4 Two strict decodes are the skew traps.** `identitywire.DecodeStrict` refuses an unknown field in `TicketRequest` (a new CLI against an old service gets "CLI newer than the service, run update", `launch_identity.go`), and the issuance `Record` is decoded strictly (`identity_record.go`). `token.Claims` has no json tags, so a new field is written even when empty and an old service instance, or a rollback, would refuse every record a new one wrote. *Consequence:* the new field is `omitempty`, and a record that carries a name is still refused by an old instance, which T2's release note says.
- **F5 In-flight identities.** An identity minted before the change carries no name and lives until `fx`: `identityMaxRuntime` is 168 h (`credentials_serve.go`, `limits.go`), plus a queue allowance and slack. Deleting the table fails those runs mid-flight, which `CLAUDE.md`'s HARD RULE (an upgrade is safe with runs in flight) forbids. *Consequence:* R1.
- **F6 Claim size.** Firebase caps custom claims at 1000 bytes (`MaxClaimsBytes`); the ticket route enforces it (`signableClaims`) and `MintAt` backstops it. A name adds about 25 to 60 bytes (an estimate, never measured), and five long context repositories plus a long name can reach the cap.
- **F7 The ceiling.** Today the launcher picks a slug and the issuer maps it through a Terraform-held table, so the choice is limited to its rows. After, the ceiling is `allow_repos` in the database, which can be `*`. `MatchRepo` treats a `*` in the subject as a character, so `github/acme/*` matches the pattern `github/acme/*`; nothing bypasses it only because a canonical name cannot hold `*` (`match_test.go`). *Consequence:* D3740.
- **F8 Slug collisions.** `task.Slug` is a 64-bit hash and says it stops accidental collisions only, relying on an ownership check before reuse. No check exists in `RepositoryTableFor`, which overwrites silently (`review.go`), and storage, the database rules and the policy children all key on the slug. A chosen collision under a wildcard pattern would share a victim's prefixes. That is true today and a name claim does not fix it; the hash cross-check guards mismatch only. UNVERIFIED that no live installation collides.
- **F9 What "admitted" means today.** The service checks `AdmitRepo` on the model cascade, the provider route, vertex, shared pairing, context tokens, the launch scope and `chain.go`. It does not on the git mint, the storage token, workflow secrets or the proxy pairing: there the table (with `Forge.Covers`, a tautology for installations) is the only gate. If admission were judged once, at ticket time, a repository removed from `allow_repos` would stay served for up to a run's lifetime. *Consequence:* R3.
- **F10 History.** D1066 (`docs/c39-review-identity/reconciliation.md`) chose a configured table; its rejected alternative (a) was publishing the name in the repository's policy node, which adds a field to a published format. Carrying the name in the signed identity was never listed or rejected there. `docs/job-model/spec.md` ("the repository comes from the run identity") and its `contract-run-scope.md` ("never the canonical name") disagree; the second is amended by this plan.
- **F11 Audit and logs.** The audit line's `Repository` field is the slug, validated with `token.ValidSegment`, which rejects `/` (`audit.go`). A name cannot go in it without changing that rule. *Consequence:* the audit lines and service lines keep the slug; none is changed.
- **F12 Other consumers.** The runner reads claims only through `token.ClaimsOf`; `ee/identitysvc` and `ee/keyservice` verify person and workspace tokens, not run identities; `ee/coordinator` derives slugs with `task.Slug`. None needs the name.
- **F13 The first-key problem is the table's.** With the table gone and an installation's job-model switch on, the environment table is empty, so the guards that refuse an empty one go too: `NewAuthenticator` (`auth.go`), three in `NewServer` (`server.go`), `credentialsServiceJobAccounts` (`credentials_serve.go`), the installation module's `length(job_accounts) > 0` (`variables.tf`) and `CredentialsJobAccounts` (`tfvars.go`). An installation with the switch off (J5c, #4792, is merged, but the switch needs the workflow-image mapping, `ProjectJobModelSwitchOn`) still renders per-repository job rows, and those stay IAM. *Consequence:* the env table is accepted empty, not removed, and the interim guidance of `docs/provider-routes-onboarding` stands until T8 lands.
- **F14 Messages and docs.** Four messages say the service needs "at least one repository job" (`doctor_brokering.go` twice, `review.go`, `validate.go`, `ee/coordinator/cli/coordinator.go`, and the doctor fixture in `scripts/live-checks/check191_test.sh`). `SECURITY.md` describes the table and the signer; `docs/job-model/contract-run-scope.md`, `docs/c39-review-identity`, `docs/gcp-live-checklist.md` (the env name) and `.claude/rules/credentials-service.md` need the new text.
- **F15 Pins.** `identitywire/wire_test.go` (`TestIdentityWireDecodesStrictly`, round-trips and unknown-field refusals), `token_test.go` (`TestMintClaims` and neighbours), `identity_ticket_test.go`, `identity_claim_test.go`, `identity_e2e_test.go`, `identity_record_test.go`, `identity_scope_test.go`, `newserver_jobaccounts_test.go`, `internal/runner/identity_claim_test.go`. There is no byte-golden file for the claims.

## Resolutions

- **R1 Phased rollout, table kept as the fallback.** The service first signs the name and verifiers prefer it, falling back to the table where it is absent (the profile-job class refuses without it, as it already does for its other claims). The table is deleted only after one release carrying the claim and one identity lifetime (about seven days, F5). Not asked: the HARD RULE leaves no other order.
- **R2 Older CLIs.** After the table is gone the ticket needs the name from the launcher, so a CLI older than that release is refused with the upgrade sentence (the posture of `docs/launcher-does-not-mint` D3124 and `SECURITY.md`).
- **R3 Revocation is not waited out.** Routes that act on a repository re-check `AdmitRepo` on the claim's name per call, so a repository removed from `allow_repos` stops being served within the policy read's freshness and not at the identity's expiry (F9).
- **R4 Supersedes.** This replaces `docs/credentials-dynamic-repo-table` and the repository-less plan; neither was merged, and their findings are carried here.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| **D3740** | What does the ticket route check before it signs a name? | Canonical form, hash to the slug, admitted (F7, F8) | **Hash, canonical form, admitted, as recommended.** 2026-12-05. Verifiers re-check on read; `SECURITY.md` states the new ceiling; the owner's word before it lands |
| **D3741** | How do the routes with no run identity check the repository (F1 B, D)? | `AdmitRepo` per call | **`AdmitRepo` per call, as recommended.** 2026-12-05. The workspace fence checks the name against the account's own list |

## Open tensions and items

- **O1.** Landing needs the owner's explicit word on every task (a security path), T8 above all.
- **O2.** Audit on an ordinary project's `project repos add|rm` is absent (only managed mode writes one) and out of scope here.

## UNVERIFIED

- **U1.** The real size of a production claim set (F6).
- **U2.** That no live installation holds two colliding slugs (F8).
- **U3.** That an old service instance cannot see a new record in practice (the docs say one revision serves 100% of traffic; the rollback path was not checked).
- **U4.** How the `fugaro update` of the CLI and the service interleave for an installation mid-upgrade.
- **U5.** Whether any open pull request touches the identity.
