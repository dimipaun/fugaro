# Reconciliation: follow-ups after 0.43.0

Checked against `main` at `a4db05cb4b` on 2026-12-18. Where this disagrees with `spec.md`, this wins.

## Capability map

Six issues. #5807 is already fixed (F1), and each of the other five is an independent fix. They share no interface, so none needs a capability map beyond this table.

| Module | Issue | Responsibility | Depends on |
| --- | --- | --- | --- |
| `schema-defaults` | #5807 | `TestSettingsSchema` | none (done) |
| `broken-mark` | #5889 | `creds set` clears its name's broken mark; `creds rm` disables the copy itself | none |
| `managed-apply-nits` | #5882 | Leftovers from no-prompt T9 and the T3 half | none |
| `allow-list-nits` | #5881 | Leftovers from dropping the allow-list fence (#5874) | none |
| `check980-followups` | #5859 | Leftovers from #5854 and the sandbox Check 980 runs | none |
| `fresh-workdir-block` | #5853 | `update` on a fresh workdir while runs are in flight | none (shares `init_stages.go` with `check980-followups`) |

## Assumptions

- A1. "Clears the mark" (#5889) means the broken state of `creds/tokens/<name>` only. The counters and `VerifiedAt` behave as today.
- A2. "The live service image" (#5853) is what `servingCredentialsRelease` (`internal/cli/creds.go`) reads: the image of the oldest serving revision.
- A3 (amended after review). "A plan it would apply at a terminal" (#5859, bullet 12) means what a terminal applies with nothing typed, on any project: the gate's step on a managed project (`gateStep`), and `askOrdinary`'s banner-then-apply otherwise. It does not include `--ask`, a plan the gate refuses, or a coding agent's session.

## Findings

### schema-defaults (#5807)

- **F1 (Done).** `schemas/settings.schema.json` `$defs.keyDefaults` carries `exclude_repos` and `exclude_project_uuids` since #5822 (`31f7680232`). `go test ./schemas -run 'TestSettingsSchema$'` passes on `main`. The issue was closed on 2026-12-18 as fixed by #5822, on the owner's word. No task.

### broken-mark (#5889)

- **F2 (Gap).** `creds set` (`credsSet`, `internal/cli/creds.go`) runs `checkBitbucketToken` before anything is written. Then `bundleAddVerified`, `writeRecord` and `bitbucketStateWriters.writeStatus` (`internal/cli/creds_bitbucket.go`) run. `writeStatus` applies `creds.TokenVerified` (`internal/creds/marks.go`), which sets `VerifiedAt` and `Identity` and leaves `Mark` untouched. Its comment justifies that by a throttle ("clearing a rate limit is the upstream's business"), not by a 401.
- **F3 (No ruling).** No decision makes "set does not clear broken" deliberate. `docs/bitbucket-token-types/reconciliation.md` R4 says an operator clears it, and the credentials-service plan maps D141 to C1.21, "cleared by the operator". No token-clearing command ever shipped. D867 (`docs/accounts-add/reconciliation.md`) is the precedent: `accounts add` clears the mark of the credential it replaces.
- **F4 (Who writes).** `internal/budget/rules/rules.json.tmpl` closes `creds` to every Firebase-auth client. The CLI already writes and deletes `creds/tokens/<name>` with the operator's own credentials (`writeStatus`; `creds rm` patches it to nil). The service writes the mark: `probe.go` on a 401, and `tokenStatuses.Write` in `tokens_wire.go`. `TokenSucceeded` cannot clear a broken mark (C1.21), and stays that way.
- **F5 (Copy line).** `credsRmCopyBack` (`internal/cli/creds_rm.go`) refuses with a manual `gcloud secrets versions disable` line. The client it needs already exists: `Secrets.DisableEnabledVersions` (`internal/backend/gcp/secrets.go`). Its comment says only that no command takes the copy away. It is not an IAM limit.
- **F6 (Pins).** `docs/credentials-service/runbook.md` §11 ("still refuses"; delete the node by hand) is pinned by `TestDocsBitbucketRunbookTokenTypes`. `docs/git-providers.md` ("nothing in this release clears it") and `TestDocsStateTheBitbucketTokenTypesAndReach` (`docs_project_wide_git_test.go`) pin it too. `SECURITY.md` ("clears a Bitbucket token's mark only by removing the token") is pinned by `TestSecurityMdStatesTheBitbucketGitProxy` and `TestDocsSecurityNamesCredsRm`. `creds rm`'s gcloud line is pinned by `TestCredsRmRefusesWhileACopySourceExists` only. `TestDocsProjectClaudeAccountsOperatorGuide` pins a different line, the Claude OAuth token's revocation in `docs/project-claude-accounts.md` (corrected after review). No test asserts that `set` keeps a broken mark.
- **F36 (Cache window, found in review).** The service caches the bundle for `BundleCacheTTL` (30 s, `internal/credsvc/bundle.go`). A request inside that window after `creds set` serves the old, expired value, and `confirmBitbucket401` (`bitbucketproxy.go`) confirms the 401 with it and marks the name broken again: the #5889 symptom returns. Clearing the mark is not enough on its own (B4). The skip must be decided inside the transaction that writes the mark (`tokenStatuses.Write`'s `UpdateTokenStatus` closure), not on the snapshot `reactToBitbucket` read before the forward, or a `creds set` landing mid-request is missed. `VerifiedAt` is the operator's clock, and no service path writes it, so a caller cannot stretch the window (round 2).
- **F37 (Scope of the copy, found in review).** `credsRmCopyBack` names two copies: the untyped token's project-wide copy, and a typed token's per-repository copy (`gcp.SecretID(slug, BitbucketSecret)`). Disabling leaves the `project_secrets` entry pointing at a container with no enabled version. `update`'s copy step (`update_workflowsecrets.go`) already copies nothing from such a container (`copyNothing`), so the entry is harmless.
- **F7 (Security path).** `internal/creds/**` and `SECURITY.md` fall under `.claude/rules/credentials-service.md`: independent review, and no merge on an in-loop ship alone.

### managed-apply-nits (#5882)

- **F8 (Present, comment).** `internal/managed/apply.go`, in the comment above `r.Recorder.Record` in `Apply`: "a confirmation the person declined".
- **F9 (Present).** `Request.confirm(v Verdict, hash string)` never reads `hash`. Its callers are `Apply` and two in `apply_test.go`.
- **F10 (Present, comment).** `internal/cli/managed_apply.go`: the `managedConditions` doc comment has a 100-column line.
- **F11 (Present, test).** `TestManagedApplyAsksNothingAtTheTerminal` (`internal/cli/report_writers_test.go`) never asserts `err == nil`.
- **F12 (Present, output).** `Apply` prints "applying the saved plan of %s (sha256 %s) as %s: …" with the full hash, about 230 characters in practice. `report_writers_test.go` pins only the prefix. `managed_inventory_test.go` pins the separate `NeedsTerminal` sentence.
- **F13 (Present, output).** `confirmStageWrite` (`internal/cli/init.go`) prints "⚠ CONFIRM (project %s): …" and, under yes, "confirmed by this run's own answer". It reads nothing. `update_quiet_step_test.go` expects the banner for "--ask put the question back" and "a project that is not managed". `askCovered`'s own "⚠ CONFIRM" for money steps is a different printer and stays.
- **F14 (Done; test gap).** The loosening note no longer prints with no terminal: since #5878 (`4d46a8102e`), `looseningWhy` is called only inside `stdinIsTerminal`. `TestUpdatePolicyLooseningWithNoTerminalStillMigrates` does not assert that the note is absent.
- **F15 (Done).** #5883 (`78c1ca8035`) already reworded `docs/policy-migration.md` and `docs/multi-model.md`. Neither promises a typed name now. Separately, `docs/status.md` still reads "0/12 merged" for fixes-after-0-42-2-followups. That row belongs to whoever merges, not to this plan (CLAUDE.md).

### allow-list-nits (#5881)

- **F16 (Present, comments).** `internal/gateway/service.go` names a project with no allow-list as the likely cause in two places: the `case ErrorRequestRefused:` comment, and the `refusalDetail` comment. `internal/credsvc/wire.go`'s `ErrorRequestRefused` comment never says "a model the published list does not name". `internal/credsvc/forward.go` has a 135-column comment line, and `internal/runner/routing.go` (`applyRouting`'s doc) has lines at 95 and 92 columns. The repository wraps comments at about 80. `internal/cli/init_provider_served_test.go` (`providerServedPolicy`) keeps the "no longer a condition" aside.
- **F17 (Present, test gap).** These no-list subtests read no audit line: `forward_provider_test.go` "a project that publishes no allow-list", `TestTheProjectEntryServesWithoutAnAllowList` (`forward_project_provider_test.go`, which discards its log buffer) and `TestServiceForwardsAProjectWithNoAllowList` (`request_test.go`, built on `newSvcWith`, which has no audit buffer). The pattern to follow is in `forward_provider_test.go`: `routedSvcWithAudit`, `forwardLines`, `checkAuditShape`, `auditField`, and no credential value in the log.
- **F18 (Rule: D143).** The halt detail is the gateway's, not the runner's: `refusalDetail` returns a fixed sentence, and `haltServiceMarked` puts it in both the 403 body the agent reads and the halt. The service's own sentence arrives in `credsvc.WireError.Message`, and D143 drops it on purpose. #5854 changed a different path: the CLI's launch ticket (`launch_identity.go`), shown to a person. `TestServiceRequestRefusedDetailNamesTheWayOut` pins that the sentence is not in the body. Per D4422, the reason goes to the job log and the run record only, beside the `WorkspaceRefusal` field that `gateway.Halt` → `internal/runner/gateway.go` → `runstore.Halt` already carries (`schemas/result.schema.json`).

### check980-followups (#5859)

- **F19 (Present).** `launchTicketRefusal` (`internal/cli/launch_identity.go`) adds "Launch a new run" when `strings.Contains(reason, "new run id")`. The sentences come from `identity_ticket.go`, `batchclaim_register.go` and `identity_claim.go` (credsvc). `internal/identitywire/wire.go` already has `Refusal*` codes, and all three record conflicts fold into `identity_refused`. A CLI that does not know a code takes the `default:` arm. Other readers key on `identity_refused` too (found in review): the runner's `claimRefusalCode`, `claimLostToPreExec` and `claimRefusalDetail` (`internal/runner/identity_claim.go`), `launch_batch.go`, `pair_identity.go`, `docs/launcher-does-not-mint/contract.md` ("one code because…"), `docs/batch-run-identity/contract-batch-claim.md` (an id "written twice" under `identity_refused`), and the owner's `scripts/live-checks/check-831.sh`, which fails unless a claim refusal is `identity_refused`. A runner of the release behind, in a job in flight, reads the new code as unknown and loses the pre-exec diagnosis for that run.
- **F20 (Present, text).** Sentences a person reads carry decision tags. In `internal/credsvc`: `identity_ticket.go` (R4, R6; R5; R6; R19), `personalpool_route.go` (R9), `personal_workspace.go` (R9) and `workspace.go` (R8). In `internal/creds`: `errors.go` `ErrFallbackForbidden` (R4). This breaks CLAUDE.md's laconic rule: no decision numbers in a message a person reads.
- **F21 (Exists).** An empty entry name is already refused: `decodeImageCatalog` (`internal/projectpolicy/policy.go`) runs `config.ValidateCatalog`, which applies `ValidCatalogName` to every entry. `Policy.DefaultEntry` therefore needs no guard. No test pins it.
- **F22 (Present, test).** `TestProfileJobsForAreDeployedJobs` (`internal/credsvc/identity_ticket_test.go`) builds the deployed set from `ProfileJobEntries()`. The real deployer is `infra.ProfileJobs` (`internal/infra/profilejobs.go`), which reads the local `ImageCatalogEffective`, so a local unpublished catalog drifts unseen (and fails closed).
- **F23 (Present).** `refuseTicket` (`identity_ticket.go`) writes `AuditEvent{Caller, Purpose, Status}`. `AuditEvent` (`internal/credsvc/audit.go`) has no reason field. Adding one is allowed: audit readers skip a key they do not know (CLAUDE.md). The tests hold the line to an exact shape: `checkAuditShape` (`audit_test.go`) requires every `auditFields` member on every line and refuses any other, and some 27 test files call it (found in review).
- **F24 (Present, loops).** `reposEnrolmentEntry` → `projectGitHubAppID` (`internal/cli/project_enroll_converge.go`) skips the repository's own entry (`!sameRepoName`). Its refusal tells the person to set `repos.X.github_app_id` and run again, and the rerun ignores that value too.
- **F25 (Present, HARD RULE).** `firebaseSkip` (`internal/cli/init_stages.go`) skips the Firebase root whenever the budget database is recorded. Only `firebaseRootWait` (`init_firebase.go`) can un-skip it, and that checks the run-index composite indexes and the workspace read, not `issuer_minter` (`deploy/terraform/gcp/modules/firebase/iam.tf`). So `update` leaves an installation unconverged. Check 980's third run hit this.
- **F26 (Overtaken, partly).** Since #5854 the service and the deployer fall back to `config.DefaultCatalogEntry` (`base`). `writeDefaultCatalogEntryAt` (`init_policy_migrate.go`) prints "…; nothing to do". Whether launches still fail when there is no `base` is unverified (U1).
- **F27 (Likely cause).** `infra.CountPlan` (`internal/infra/installation.go`) counts a replace only as `Replaces`. The Firebase line (`init_firebase.go`, `counts.String()+" applied "+what`) then reads "0 creates" for what Terraform shows as "1 to add, 1 to destroy". There is a second counter, `tf.tally` (`internal/infra/tf/brief.go`). The sandbox's exact line is not recorded (U2).
- **F28 (Not located).** Nothing on `main` was seen to print `image@sha256:x@sha256:x`. Candidates append `@digest` to a ref that may already carry one: `digestRef` (`image_refresh_shared.go`), `image_build_catalog.go` ("smoked/built %s@%s") and `image_record.go`. A base entry already pinned by `basepin` would double it (U2).
- **F29 (Present, text).** `tf.thing`/`splitAddress` (`internal/infra/tf/brief.go`) turns `issuer_minter[0]` into "the issuer minter grant to 0" in the plan review a person reads before an IAM change.
- **F30 (Present, no task anywhere; amended after review).** There are two paths. On a managed project at a terminal, `gateStep` (`internal/cli/update_managed.go`, with siblings in the same file and `init_retire.go`) applies a plan the gate admits, because `initflow.GateStandsIn` needs `PersonAtTheTerminal`. With no terminal, `GateStandsIn` is false. A step the run's cover reaches still applies, through `runCovers` (`gateStandsIn() && initflow.NobodyIsAtTheSession`, Check 292). Only a step the cover does not reach falls back to `r.guard` and then `confirmPlanned` → `askOrdinary` (corrected in round 2). `NobodyIsAtTheSession`'s doc says such a step "asks, and a session nobody is at refuses it". `confirmNow` and `askBanner` also serve `setup`/`init` and `image refresh`. On any project, `askOrdinary` → `r.ask` → `askBanner` → `confirmNow` (`internal/cli/init.go`) applies an uncovered step at a terminal after a banner, with nothing typed. With no terminal it answers no, so `notConfirmed` exits 1. `GateStandsIn` also decides `managed.Request.confirm`, `settings_write.go` and `accounts_managed.go`, and its doc comment (`internal/initflow/stage.go`) forbids widening it. `scripts/check-980.sh` never names a managed project, so the sandbox's exit 1 is likely the unmanaged path. fixes-after-0-42-2-followups T3 (merged) covered only the policy loosening. T9 (`f66d948784`) covered only `managed apply`.

### fresh-workdir-block (#5853)

- **F31 (Present).** `credentialsClaimHeld` (`init_stages.go`) works from `repoClaimDeployRecord`, which reads only the config's `credentials_service.repo_claim_deployed_at`. With no record, every run in flight counts. With a tfvars block, `moveCredentialsImage` prints "not moved" and goes on. With no block on a fresh workdir, `ensureCredentialsService` → `deployCredentialsService` → `notDeployed` stops the whole update. `TestUpdateOnAFreshWorkdirWithNoClaimRecordStopsOverRunsInFlight` (`init_credentials_claim_test.go`) pins the stop.
- **F32 (Exists, with limits found in round 2).** `servingCredentialsRelease` (`internal/cli/creds.go`) already reads the live service's serving images through `runapi`. It returns the **oldest** serving revision's image, so during a traffic split carrying it would roll the newer revision back. It reads only `CredentialsServiceName`, so the intake needs a read that takes the service's name. `gcpfake.Run`'s services GET answers only `{name, uri}`. `creds_skew_test.go` serves services and revisions with its own handler.
- **F33 (Present).** `ensureCredentialsService` returns nil for an agent session (`credentialsSessionHeld`) and for a development build (`credentialsDevBuildHeld`). `ensureIntakeBlock` returns nil when `e.images == nil`. On a fresh workdir neither writes a block, the plan destroys `credentials_bundle[0]`, and `prevent_destroy` stops it with Terraform's text. The same skips sit in `newCredentialsStage.skip` and in `credentialsMoveHeld`, which the policy stage reads. The block `deployCredentialsService` writes is more than the image: the job tables and identity names come from the local config, so a block at the live image can still plan a new revision. The intake is a separate service with its own image.
- **F34 (Test gap).** In `runsBeforeTheClaimDeploy`, the `!at.IsZero() && !l.at.IsZero()` guards count a dated launch record when there is no claim record. No test pins it: `TestCredentialsPhaseTwoGateCountsARunStillLaunching` covers only a non-zero `at`.
- **F35 (Security path).** This is the credentials service's deploy and the installation's tfvars, a Terraform path (`.claude/rules/terraform.md`): independent review.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4420 | `creds set` on a name marked broken (F2, F3) | Clear the broken mark when its own Bitbucket check passes, as D867 does for accounts; the probe still cannot clear a 401 | **Clear on a passing check.** 2026-12-18: the new value is proven good, and rotation is the common case |
| D4421 | `creds rm`'s manual gcloud line (F5) | `creds rm` disables the untyped token's enabled Secret Manager versions itself (`DisableEnabledVersions`) and says so in one line; disable, never destroy | **`creds rm` disables it.** 2026-12-18: no operator repair step. **Amended after review** (F37), approved by the owner 2026-12-18: it covers each copy the refusal names today, the typed per-repository copy too, and a test pins that `update`'s copy step then copies nothing |
| D4422 | Where `request_refused`'s service reason goes (F18) | The job log and the run record's halt only; the agent's 403 body and `Detail` stay as D143 has them | **Job log and run record only.** 2026-12-18: the person reading the halt sees the cause; D143 stands |
| D4423 | A fresh workdir with no block (F31, F33) | Write the `credentials_service` block at the image the live service runs, instead of stopping. This also holds in an agent session and a development build, since carrying the running image deploys nothing new. A failed live read keeps today's stop and names the read. A live image already at this release skips the gate | **Carry the live image everywhere.** 2026-12-18. **Amended after review** (F33), approved by the owner 2026-12-18: the block holds more than the image, so in an agent session or a development build the write goes ahead only when the installation plan then changes nothing on the credentials service or the intake. Otherwise it stops, naming the change and `fugaro update` at the owner's terminal. The intake reads its own live image |
| D4424 | `update` with no terminal on a plan the terminal applies (F30) | Apply it as at the terminal on a managed project, where the gate stands in (D1545). A plan the gate refuses still stops; `--ask` is unchanged | **Apply as at the terminal.** 2026-12-18. **Amended after review and asked again, 2026-12-18:** on any project, managed or not, as the terminal does with nothing typed. `GateStandsIn` is not widened. A coding agent's session, `--ask` and a gate refusal are unchanged |
| D4425 | How the CLI recognises a taken record (F19) | A new `identitywire` refusal code; a CLI one release behind prints its generic line | **New wire refusal code.** 2026-12-18 |
| D4426 | The ticket refusal's audit reason (F23) | Add a `reason` field to `AuditEvent`, filled by `refuseTicket` | **Add the field.** 2026-12-18 |
| D4427 | The withheld default catalog entry (F26) | A test pins the case with no `base`; update and doctor name it in one line only if launches really are blocked | **Test first, line only if it blocks.** 2026-12-18 |

## Resolutions (one defensible answer)

- `creds ls` flagging a broken token whose value changed (#5889's fallback) is moot under D4420. No task.
- F36: the service does not mark a name broken within one `BundleCacheTTL` of `creds set`'s verify (B4), so the old cached value cannot undo D4420.
- #5859 bullet 3 needs only a pinning test (F21). Bullet 4 is a test change (F22).
- #5859 bullet 7 (F25): `firebaseSkip` treats a missing `issuer_minter` like a missing index, when the issuer is known. The HARD RULE leaves no other answer.
- #5859 bullets 9–11 (F27–F29): one counter, which reads a replace the way Terraform does. Appending `@digest` becomes idempotent at every site. A grant is labelled by its member, never by its count index.
- #5882 (F13): the banner goes, and the non-`--ask` paths keep one info line. `--ask` keeps the question.
- The decision tags (F20) are cut from every sentence a person reads. The sentences in `identity_ticket.go` go with D4425's task, which rewrites them anyway.

## Open tensions and items

- O1 (settled 2026-12-18): the owner approved D4421 and D4423 as amended after review.

No open tension. D4423 lets an agent session write the credentials block. That is not a deploy: the image is the one already running, and no release is resolved and no cosign check runs. It sits beside the rule that the deploy is the owner's own act, and does not pull against it. W1's security review checks that the block it writes can carry no image other than the live one, and that the plan after it changes nothing on either service.

## UNVERIFIED

- U1. Whether a project with no `base` entry still blocks every launch after #5854 (F26). D4427's task settles it with a test.
- U2. The sandbox's exact "0 creates" line and the doubled digest (F27, F28). Neither is recorded in `docs/gcp-live-checklist.md`. The owner's terminal scrollback from Check 980 would settle it. The tasks fix the likely causes and pin each with a test.
