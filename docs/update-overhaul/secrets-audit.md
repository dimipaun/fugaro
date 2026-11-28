# Secrets audit: the credentials service as sole manager

Requirement 5 of [spec.md](spec.md), decision D3463. Read on `origin/main` at `4e0a5041f`, 2026-11-28, from code
and Terraform only; nothing was run against a live project. **For the owner's review before any migration
work starts; no migration task exists yet.**

The rule applied: move an item under the credentials service unless a reason not to is stated. The two valid
reasons used below are **bootstrap** (needed before the service can be reached) and **public** (public by
design). Two more appear and are named as such: **vendor** (lives in Fugaro's own vendor services, not in an
installation, so an installation's service cannot hold it) and **KMS** (a non-exportable key: the service
could only ask KMS to sign, which KMS already does for its caller).

## Findings

| # | Item | Where it lives today | Read by | Through the service? | Recommendation |
| --- | --- | --- | --- | --- | --- |
| S1 | GitHub App private key | `google_secret_manager_secret.project["github-app-key"]` (`modules/installation/secrets.tf`); mounted on per-repository jobs (`modules/workflow`), shared jobs (`modules/project/job.tf`) and the coordinator (`modules/installation/coordinator.tf`, `FUGARO_GITHUB_APP_PRIVATE_KEY`); also in the service's bundle | jobs (unused where the service serves them), coordinator, `doctor --check-github-app` | The service mints tokens, but every mount remains: `config.ServiceHeldSecretNames` is empty | **Move.** Flip `ServiceHeldSecretNames` (secrets-brokering C2.3) and have the coordinator mint through the service. The largest open item. |
| S2 | Bitbucket token | the service's bundle; per-repository container (`modules/repo/secrets.tf`) for repositories not admitted with `proxy: true` | those jobs, their builds | Proxied repositories only (`config.ProxiedGitSecretNames`) | **Move**: make the proxy the default. |
| S3 | Claude OAuth tokens, Anthropic and provider API keys | the bundle and `fugaro_u_*`/`fugaro_p_*` containers; still mounted on roots not re-applied with the switch on, on `vertex` repositories, on a mixed stage account's variant job, and (provider keys) on shared jobs | jobs | Mostly | **Move** the rest: keys-through-service KS16, the vertex and stage-account cases. |
| S4 | Workflow and build secrets | `fugaro_p_<name>`; build `availableSecrets` gated | the service | **Yes** (IS6/IS7, UO7) | Done. |
| S5 | Review-signing HMAC keys | the bundle (`config.ReviewSigningKeySecret`), `internal/credsvc/verdict.go` | the service | **Yes** | Done. |
| S6 | Licence renewal secret | `google_secret_manager_secret.licence_renewal` with the custom role `fugaroLicenceRenewal` (`modules/installation/licence.tf`) | the renewal job, `fugaro licence set` | No | **Move.** The service holds it and the renewal job asks for it. The case for keeping it: a self-contained job with a minimal role. Owner's call. |
| S7 | Licence key (the signed claim set) | CLI config and `FUGARO_LICENCE_KEY` (`ee/licence/store.go`); the console passes it by env (`console/src/main/spawn.ts`); `fugaro/licence.json` in the runs bucket; the mobile app's store | CLI, console, mobile, renewal job | No | **Keep: bootstrap.** It is needed before any installation exists. Cloud-side copies could move once confirmed that the key alone grants entitlement (unverified). |
| S8 | Licence signing key | Cloud KMS (`ee/keyservice/terraform/keyring`) | the key service | — | **Keep: vendor, KMS.** |
| S9 | Key-service secrets: Paddle webhook secret, admin secret, Paddle and Resend keys, Sentry DSN | `google_secret_manager_secret.this` in `ee/keyservice/terraform/services/main.tf`, read by `ee/keyservice/config.go` | the key service | — | **Keep: vendor.** The only inbound webhook in the code base is here. |
| S10 | Identity-service root and signing keys | Cloud KMS (`ee/identitysvc/rootkey/terraform`, `ee/identitysvc/terraform/keyring.tf`) | identitysvc | — | **Keep: vendor, KMS;** public halves published. |
| S11 | Mobile pairing MAC key (legacy symmetric pairing) | `google_secret_manager_secret.pairing_key` (`modules/installation/orchestrator.tf`), one version per pairing; the OS keychain; the phone | orchestrator, `fugaro pair` | No | **Move, or retire** with the legacy pairing once device keys (mobile-identity-pairing) replace it. |
| S12 | Mailbox consumer and push sender keys | Cloud KMS (`mailbox_key.tf`, `push_key.tf`); public half in RTDB `config/admin/mailbox_key` | `update`, the push relay | — | **Keep: KMS, public** half. |
| S13 | Mobile device key and refresh tokens | the phone's secure store (`mobile/src/session/devicekey.js`) | the app | — | **Keep:** the device is the secret's home. |
| S14 | Mobile restore challenge key | `credsvc.MobileRestore.ChallengeKey` (`internal/credsvc/mobile_restore.go`) | the service | Inside the service | **Check when wired:** `NewMobileRestore` has no caller on main, so its source is unknown. It must come from the bundle. |
| S15 | Voice provider keys | `google_secret_manager_secret.voice_provider_keys` (`modules/installation/secrets.tf`), read by `internal/voicesvc` | the voice hop | No | **Move.** The case for keeping it: the hop is internet-facing and should not reach the service. Owner's call. |
| S16 | Workspace assertion key (RSA) | `ee/coordinator/oauth/workspace_signer.go` `AssertionKeyPEM`, a PEM in config | the workspace coordinator | No | **Move** to KMS or the service. No caller sets it on main (unverified source). |
| S17 | Workspace bundle and personal tokens | `roots/workspace` (`workspace_bundle`, `workspace_person_token`) | the workspace's service | **Yes** | Done. |
| S18 | Budget and run identity token | minted by IAM `signJwt` (`internal/budget/token/mint.go`), passed as `FUGARO_BUDGET_TOKEN` | the runner | Moving (launcher-does-not-mint) | **Move**, in flight: the launcher's `signJwt` grants go with LM14. |
| S19 | MCP server OAuth tokens | hashes only, bucket `fugaro-mcpauth-<project>` (`ee/coordinator/mcpauth/store_bucket.go`) | the coordinator | — | **Keep:** hashes, not secrets. |
| S20 | Firebase Web API key | job env `FUGARO_FIREBASE_API_KEY` (`internal/infra/spec.go`); the portal | runner, portal | — | **Keep: public.** |
| S21 | Operator ADC; managed apply's `credentials.json` | `internal/cli/adcpath.go`, `internal/cli/managed_apply.go` | the CLI | — | **Keep: bootstrap.** Check that the file is written 0600 and removed (unverified). |
| S22 | `headroomproc` sidecar token | `HEADROOMPROC_TOKEN`, loopback, per process | the sidecar | — | **Keep:** a per-process nonce. |
| S23 | Managed projects' `fmgd-` secrets; operator containers | `modules/installation/deployer.tf`, `secrets.tf` | managed plan readers, operators | No | **Review:** what `fmgd-` holds is unverified. |
| S24 | Console | no `safeStorage` or keychain use; holds only the licence key (S7) | — | — | Nothing to move. |
| S25 | Logs and images | `internal/redact`, `console/src/source/redact.ts`; image secrets through the service (IS*, BuildKit `--secret`) | — | Images: **yes** | Images done. Log redaction coverage was not audited. |

## Against the orthogonality principle

The spec's design principle is broken in two places today (reconciliation F26, F27):

| # | Coupling | Where | Recommendation |
| --- | --- | --- | --- |
| P1 | A job per Claude account: the credential is in the job's identity | `infra/projectjobs.go` (`config.ProjectJobAccounts`) | Retired by model-credentials-routing X6 and X7 (its release 2); nothing new to plan. |
| P2 | Infrastructure per secret: a Secret Manager container and operator grants per project-wide secret, and a job grant per `job_secret_names` entry | `modules/installation/secrets.tf` (`for_each = var.project_secrets`), `modules/project/sa.tf`, `modules/workflow/sa.tf` | **Move:** the secret becomes a bundle entry the service serves, so adding one is a write, not an apply. |
| P3 | One mounted container per repository for a non-proxied Bitbucket token | `modules/repo/secrets.tf` | Goes with S2 and with ground-rules UO6. |

## Not verified

- RTDB and Firestore nodes beyond public keys (`ee/identitysvc/rtdb.rules.json`, `ee/portal/firestore.rules`).
- The sources of S14 and S16, and what `fmgd-` secrets hold (S23).
- Whether the key service's Terraform state carries secret values.
- Log redaction coverage.

## Stale documents found on the way

These status lines say "plan only" for work that has merged, and should be refreshed before the migration
cites them: `docs/keys-through-service/README.md`, `docs/model-credentials-routing/README.md`,
`docs/launcher-does-not-mint/README.md`, `docs/credentials-service/README.md` and
`docs/secrets-brokering/status-2026-11-07.md`.
