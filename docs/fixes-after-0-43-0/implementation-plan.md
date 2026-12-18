# Implementation plan: follow-ups after 0.43.0

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. #5807 needs no task (F1, closed 2026-12-18). Answers that shaped the plan:
- D4420: `creds set` clears its name's broken mark when its own check passes (B1).
- D4421 (amended after review): `creds rm` disables each copy its refusal used to name (B2).
- D4422: `request_refused`'s service reason goes to the job log and the run record, never the agent's body (G3).
- D4423 (amended after review): a fresh workdir writes the credentials block at the live service's image, in every session; in an agent session or a development build only when the plan then changes nothing on the credentials service or the intake (W1).
- D4424 (amended after review, asked again): with no terminal, `update` applies what the terminal applies with nothing typed, on any project; `GateStandsIn` is not widened (C10).
- D4428 (round 3): with no terminal, an unannounced grant to a person still stops (C10).
- D4425: a taken record is a new `identitywire` refusal code (C1).
- D4426: the ticket refusal's audit line gets a reason (C4).
- D4427: the no-`base` case is tested first, and a line is added only if launches are blocked (C7).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `.claude/rules/credentials-service.md` covers B1, B3, G1, G2, C1, C2, C3 and C4. `.claude/rules/terraform.md` covers C6 and W1. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name. Comments wrap at about 80 columns.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning. Adding a field, as G3 and C4 do, is allowed. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a credential value in a log, message or test, or a confirmation prompt.
- The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- A 401 confirmed with a value cached from before `creds set` cannot re-mark the name (B4's `TestBitbucket401WithinTheCacheWindowOfAVerifyDoesNotMark`).
- The service's probe still cannot clear a 401. Only `creds set`'s own passing check clears a broken mark (B1's `TestTokenStatusProbeStillCannotClearBroken`, `TestCredsSetClearsTheBrokenMarkOnAPassingCheck`). A failing check writes nothing and leaves the mark (`TestCredsSetFailingCheckKeepsTheBrokenMark`).
- `creds rm` disables Secret Manager versions and never destroys or deletes one (B2's `TestCredsRmDisablesTheCopyAndRemoves`).
- The agent's 403 body never carries the service's sentence (G3 keeps `TestServiceRequestRefusedDetailNamesTheWayOut` as it is).
- The block W1 writes carries the live image and no other. A failed live read stops as today, naming the read (`TestUpdateOnAFreshWorkdirCarriesTheLiveImageWhileRunsAreInFlight`, `TestUpdateOnAFreshWorkdirStopsWhenTheLiveImageIsUnreadable`).
- With no terminal, `update` applies only what the terminal applies with nothing typed. A plan the gate or the guard refuses still stops. `fugaro managed apply` with no terminal still refuses, and `GateStandsIn` is unchanged (C10's tests).
- A CLI one release behind still refuses a taken record, with its generic line (C1's `TestLaunchTicketUnknownRefusalCodeStillRefuses`).

## Slices and tasks

### Slice B: `broken-mark` (#5889)

#### B1: `creds set` clears the broken mark its passing check disproves
- Acceptance: `creds.TokenReplaced(prev, at, identity)` (new, `internal/creds/marks.go`) is `TokenVerified` plus a reset of a `StateBroken` mark. A throttle or backoff hold is left alone, as `TokenVerified`'s comment says. `bitbucketStateWriters.writeStatus` applies it on `creds set`'s path only. No service code calls it. `creds set` on a broken name prints one line saying the name is back in service.
- Files: `internal/creds/marks.go`, `internal/creds/marks_test.go`, `internal/cli/creds_bitbucket.go`, `internal/cli/creds_test.go`.
- Tests: `TestTokenReplacedClearsBrokenOnly`, `TestTokenStatusProbeStillCannotClearBroken`, `TestCredsSetClearsTheBrokenMarkOnAPassingCheck`, `TestCredsSetFailingCheckKeepsTheBrokenMark` (all new).
- Command: `go test ./internal/creds/ -run 'TestToken' -count=1 && go test ./internal/cli/ -run 'TestCredsSet' -count=1`
- Red step: `TestCredsSetClearsTheBrokenMarkOnAPassingCheck` fails today, because the node still reads `broken`.
- Depends on: none.
- Commit: `creds set: a token proven good clears its name's broken mark (#5889)`
- Reviewer tier: opus with an independent review (`internal/creds`).

#### B4: a 401 on a value cached before `creds set` does not re-mark
- Acceptance: a confirmed 401 does not mark a name broken when its token status was verified within one `BundleCacheTTL`, because the value it holds may predate `creds set` (F36). The skip is decided inside `tokenStatuses.Write`'s `UpdateTokenStatus` closure, on the `prev` it reads, never on the request's earlier snapshot. The window is the service's clock minus `VerifiedAt` (the operator's clock), and a `VerifiedAt` in the future counts as just now. It logs that it skipped, and a later 401 marks as today.
- Files: `internal/credsvc/tokens_wire.go`, `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/tokens_wire_test.go` (new). The tests go through the real `tokenStatuses` over a `creds` store, not the proxy tests' `bbtokens.StatusStore` stub, so they reach the closure (round 3). The only live writer of the 401 mark is that closure; `probe.go`'s `TokenBroken` path has no non-test caller.
- Tests: `TestBitbucket401WithinTheCacheWindowOfAVerifyDoesNotMark`, `TestBitbucket401AfterTheCacheWindowMarks`, `TestBitbucket401RacingACredsSetDoesNotMark` (new: the verify lands between the snapshot and the write).
- Command: `go test ./internal/credsvc/ -run 'TestBitbucket401' -count=1`
- Red step: the first test fails today: the name is marked.
- Depends on: none (it reads `VerifiedAt`, which `creds set` already writes).
- Commit: `credsvc: a 401 on a value cached before creds set does not re-mark the name (#5889)`
- Reviewer tier: opus with an independent review (`internal/credsvc`).

#### B2: `creds rm` disables the copy it used to name
- Acceptance: where `credsRmCopyBack` refused with a `gcloud secrets versions disable` line, for the untyped token's project copy or a typed token's per-repository copy (F37), `creds rm` now calls `Secrets.DisableEnabledVersions` on that copy, says in one line how many versions it disabled, and goes on to remove the token. A failed disable removes nothing and names the failure. Nothing is destroyed. The command stays owner-only (`credsOwnerOnly`).
- Files: `internal/cli/creds_rm.go`, `internal/cli/creds_rm_test.go`.
- Tests: `TestCredsRmDisablesTheCopyAndRemoves` (new, both copies), `TestCredsRmStopsWhenTheDisableFails` (new), `TestUpdateCopiesNothingFromADisabledCopy` (new, in `creds_rm_test.go`: `update`'s copy step reads the left entry as nothing to copy). `TestCredsRmRefusesWhileACopySourceExists` is retired with the refusal it pins.
- Command: `go test ./internal/cli/ -run 'TestCredsRm' -count=1`
- Red step: `TestCredsRmDisablesTheCopyAndRemoves` fails today, because the command refuses.
- Depends on: none.
- Commit: `creds rm: disable the token's Secret Manager copy instead of naming a gcloud line (#5889)`
- Reviewer tier: opus with an independent review (secrets).

#### B3: the documents follow
- Acceptance: runbook §11, `docs/git-providers.md` and `SECURITY.md` say that `creds set` with a passing check puts a broken name back in service, and that `creds rm` disables the copy. The manual database delete and the rename workaround are gone. Each pinning test is changed with its sentence. `website/content/security.md` is regenerated, not hand-edited.
- Files: `docs/credentials-service/runbook.md`, `docs/git-providers.md`, `SECURITY.md`, `website/content/security.md` (generated), `internal/cli/docs_bitbucket_runbook_test.go`, `internal/cli/docs_project_wide_git_test.go`, `internal/cli/docs_security_test.go`. That is seven files, kept whole because each document moves with its pin.
- Tests: `TestDocsBitbucketRunbookTokenTypes`, `TestDocsStateTheBitbucketTokenTypesAndReach`, `TestSecurityMdStatesTheBitbucketGitProxy`, `TestDocsSecurityNamesCredsRm`.
- Command: `go run ./internal/clidoc && go test ./internal/cli/ -run 'Docs' -count=1 && (cd website && npm run check)`
- Red step: none (text).
- Depends on: B1, B2, B4 (a document states shipped behaviour).
- Commit: `docs: creds set clears a broken mark; creds rm disables the copy (#5889)`
- Reviewer tier: opus with an independent review (`SECURITY.md`).

### Slice M: `managed-apply-nits` (#5882)

#### M1: managed apply's leftovers
- Acceptance: the stale "a confirmation the person declined" clause is gone. `Request.confirm` loses `hash`. The `managedConditions` comment is rewrapped. `TestManagedApplyAsksNothingAtTheTerminal` asserts `err == nil`. The info line prints the first 12 hex characters of the hash and stays under 140 characters for a 30-character project name.
- Files: `internal/managed/apply.go`, `internal/managed/apply_test.go`, `internal/cli/managed_apply.go`, `internal/cli/report_writers_test.go`.
- Tests: `TestManagedApplyAsksNothingAtTheTerminal`, `TestManagedApplyInfoLineIsShort` (new), `go test ./internal/managed/`.
- Command: `go test ./internal/managed/ -count=1 && go test ./internal/cli/ -run 'TestManagedApply' -count=1`
- Red step: `TestManagedApplyInfoLineIsShort` fails today, because the line is over 140 characters.
- Depends on: none.
- Commit: `managed apply: short hash, no dead parameter, stale comment gone (#5882)`
- Reviewer tier: standard.

#### M2: `confirmStageWrite` drops the banner
- Acceptance: outside `--ask`, `confirmStageWrite` prints one info line naming the step. It prints no "⚠ CONFIRM" and no "confirmed by this run's own answer". `--ask` is unchanged. `askCovered`'s money-step banner is untouched. `TestUpdatePolicyLooseningWithNoTerminalStillMigrates` also asserts that "this publish loosens" is absent (F14).
- Files: `internal/cli/init.go`, `internal/cli/update_quiet_step_test.go`, `internal/cli/init_policy_publish_test.go`, and the tests that pin `confirmStageWrite`'s banner outside `--ask`: `init_policy_migrate_test.go`, `init_report_test.go`, `config_ownership_e2e_test.go` (found in review). `askBanner`'s copy of the line in `init.go` is C10's, not M2's; the run checks whether `init_review_test.go` and `update_test.go` pin that one or this one. Eight files, all one printer's pins.
- Tests: `TestUpdateQuietStep*` (table rows flipped), `TestUpdatePolicyLooseningWithNoTerminalStillMigrates`, and the absent-banner tests in `init_confirm_test.go`, `policy_loosening_grants_test.go` and `update_licence_test.go`, unchanged.
- Command: `go test ./internal/cli/ -run 'TestUpdateQuietStep|TestUpdatePolicyLoosening|TestInitConfirm|TestPolicyLoosening|TestUpdateLicence|TestInitPolicyMigrate|TestInitReport|TestConfigOwnership' -count=1`
- Red step: the flipped table rows fail today, because the banner prints.
- Depends on: none.
- Commit: `update: a stage write prints one info line, not a CONFIRM banner (#5882)`
- Reviewer tier: standard.

### Slice G: `allow-list-nits` (#5881)

#### G1: the comments follow the dropped fence
- Acceptance: the `ErrorRequestRefused` case comment and the `refusalDetail` comment in `internal/gateway/service.go` name the causes left: a list changed under a running run, or a tool, shape or `max_tokens` rule. `wire.go` says "a model the published list does not name". The long lines in `forward.go` and `routing.go` are rewrapped. The aside in `init_provider_served_test.go` is gone. Comments only.
- Files: `internal/gateway/service.go`, `internal/credsvc/wire.go`, `internal/credsvc/forward.go`, `internal/runner/routing.go`, `internal/cli/init_provider_served_test.go`.
- Tests: none new. The packages build and vet.
- Command: `go build ./... && go vet ./internal/gateway/ ./internal/credsvc/ ./internal/runner/ ./internal/cli/`
- Red step: none (comments).
- Depends on: none.
- Commit: `cleanup: request_refused comments after the allow-list fence went (#5881)`
- Reviewer tier: opus with an independent review (`internal/credsvc`, comment-only).

#### G2: the no-list subtests read the audit line
- Acceptance: each of the three no-list subtests asserts one forward audit line with `checkAuditShape`, the credential's family name, tier C, and no credential value in the log. `request_test.go`'s subtest moves to an audit-capable rig.
- Files: `internal/credsvc/forward_provider_test.go`, `internal/credsvc/forward_project_provider_test.go`, `internal/credsvc/request_test.go`.
- Tests: the three subtests (F17).
- Command: `go test ./internal/credsvc/ -run 'TestTheProjectEntryServesWithoutAnAllowList|TestServiceForwardsAProjectWithNoAllowList|TestForwardProvider' -count=1`
- Red step: a mutation that drops the audit write in the no-list path fails the new assertions.
- Depends on: none.
- Commit: `credsvc: the no-list forwarding tests read their audit line (#5881)`
- Reviewer tier: opus with an independent review (`internal/credsvc`).

#### G3: the service's reason reaches the job log and the run record
- Acceptance: on `request_refused`, `gateway.Halt` gains `ServiceReason` (new), the service's `WireError.Message`, bounded and made safe with `safetext`. The runner copies it to `runstore.Halt` (`service_reason`, new and optional in `schemas/result.schema.json`) and prints it on the job log's halt line. `Detail`, the halt message and the agent's 403 body are unchanged (D143).
- Files: `internal/gateway/gateway.go`, `internal/gateway/service.go`, `internal/gateway/service_test.go`, `internal/runner/gateway.go`, `internal/runner/gateway_test.go`, `internal/runstore/runstore.go`, `schemas/result.schema.json`. No reader decodes the run record strictly (the strict decoders in `internal/runstore` are `prindex.go`, `pause.go` and `resumeindex.go`).
- Tests: `TestRequestRefusedRecordsTheServiceReason` (new, in `internal/gateway/service_test.go`), `TestRunRecordCarriesTheServiceReason` (new, in `internal/runner/gateway_test.go`), `TestServiceRequestRefusedDetailNamesTheWayOut` (unchanged, still passes), `go test ./schemas/`.
- Command: `go test ./internal/gateway/ -run 'TestRequestRefused|TestServiceRequestRefused' -count=1 && go test ./internal/runner/ -run TestRunRecordCarriesTheServiceReason -count=1 && go test ./schemas/ -count=1`
- Red step: `TestRequestRefusedRecordsTheServiceReason` fails today: the halt has no reason.
- Depends on: G1 (one file, `internal/gateway/service.go`).
- Commit: `gateway: record request_refused's own reason on the run, never in the agent's answer (#5881)`
- Reviewer tier: opus with an independent review (the gateway, a run-record field).

### Slice C: `check980-followups` (#5859)

#### C1: a taken record is its own refusal code
- Acceptance: `identitywire` gains a `record_taken` refusal. The service answers it for the three record conflicts (`identity_ticket.go`, `batchclaim_register.go`, `identity_claim.go`), and their sentences lose the R-tags. The rest of `identity_ticket.go`'s tagged sentences lose theirs too. Every reader that keyed on `identity_refused` for these conflicts reads the new code: `launchTicketRefusal` (no text match any more), `launch_batch.go`, `pair_identity.go`, and the runner's `claimRefusalCode`, `claimLostToPreExec` and `claimRefusalDetail`, whose claim halt text and pre-exec diagnosis are kept. `docs/launcher-does-not-mint/contract.md` and `docs/batch-run-identity/contract-batch-claim.md` name the code. Check 831's script accepts `record_taken` where its claim meets a taken record, and keeps `identity_refused` for every other claim refusal. A CLI or a runner of the release behind still refuses or halts through its unknown-code arm. That skew loses only the pre-exec diagnosis of a job in flight across the update, and the contract says so.
- Files: `internal/identitywire/wire.go`, `internal/identitywire/wire_test.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/batchclaim_register.go`, `internal/credsvc/identity_claim.go`, `internal/credsvc/identity_record_taken_test.go` (new), `internal/cli/launch_identity.go`, `internal/cli/launch_batch.go`, `internal/cli/pair_identity.go`, `internal/runner/identity_claim.go`, `internal/runner/identity_claim_test.go`, `docs/launcher-does-not-mint/contract.md`, `docs/batch-run-identity/contract-batch-claim.md`, `scripts/live-checks/check-831.sh`, `scripts/live-checks/check-831_test.sh`, and the tests that pin `identity_refused` for a record conflict (round 3): `internal/credsvc/identity_ticket_test.go`, `batchclaim_register_test.go`, `identity_claim_test.go`, `internal/cli/launch_identity_test.go` (which also takes C1's new CLI tests), `internal/runner/batch_claim_test.go`. That is twenty files, kept whole: a code that one side writes and another does not read yet halts runs. A contract task would be one constant, nearly the task itself.
- Tests: `TestRecordTakenRefusalCode` (new), `TestLaunchTicketRecordTakenSaysLaunchANewRun` (new), `TestLaunchTicketUnknownRefusalCodeStillRefuses` (new), `TestClaimRecordTakenKeepsThePreExecDiagnosis` (new, runner).
- Command: `go test ./internal/identitywire/ -count=1 && go test ./internal/credsvc/ -run 'TestRecordTaken|TestIdentity' -count=1 && go test ./internal/cli/ -run 'TestLaunchTicket|TestLaunchBatch|TestPair' -count=1 && go test ./internal/runner/ -run 'TestClaim' -count=1 && go test ./internal/cli/ -run Docs -count=1 && go test ./scripts/ -count=1`
- Red step: `TestRecordTakenRefusalCode` fails today: the conflict answers `identity_refused`.
- Depends on: none.
- Commit: `identity: a taken run record is its own refusal code, not a text match (#5859)`
- Reviewer tier: opus with an independent review (a credentials-service wire).

#### C2: the rest of the decision tags leave the sentences people read
- Acceptance: the sentences in `personalpool_route.go`, `personal_workspace.go`, `workspace.go` and `creds/errors.go` (`ErrFallbackForbidden`) carry no `(R#)` tag. The scan reads those four files and leaves `identity_ticket.go` out: C1 strips its tags and asserts so in its own test. Each test that quotes one follows it.
- Files: `internal/credsvc/personalpool_route.go`, `internal/credsvc/personal_workspace.go`, `internal/credsvc/workspace.go`, `internal/creds/errors.go`, and the tests that quote them.
- Tests: `TestNoDecisionTagInServiceSentences` (new, in `internal/credsvc`), a scan of the refusal sentences for `\(R[0-9]+`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -count=1`
- Red step: the new scan fails today.
- Depends on: none (C1 owns `identity_ticket.go`, and the scan does not read it).
- Commit: `credsvc: no decision tags in the refusals people read (#5859)`
- Reviewer tier: opus with an independent review (`internal/credsvc`).

#### C3: two pins the review found missing
- Acceptance: the policy decode refuses a catalog entry with an empty name (F21). `TestProfileJobsForAreDeployedJobs` builds the deployed set from `infra.ProfileJobs`, not from `ProfileJobEntries()` (F22).
- Files: `internal/projectpolicy/policy_test.go`, `internal/credsvc/identity_ticket_test.go`.
- Tests: `TestPolicyDecodeRefusesAnEmptyCatalogEntryName` (new), `TestProfileJobsForAreDeployedJobs`.
- Command: `go test ./internal/projectpolicy/ -run TestPolicyDecodeRefusesAnEmptyCatalogEntryName -count=1 && go test ./internal/credsvc/ -run TestProfileJobsForAreDeployedJobs -count=1`
- Red step: a mutation that skips `ValidateCatalog` fails the first test.
- Depends on: C1 (one file, `internal/credsvc/identity_ticket_test.go`).
- Commit: `tests: pin the empty catalog name and the deployer's own job list (#5859)`
- Reviewer tier: opus with an independent review (`internal/credsvc` test).

#### C4: the ticket refusal's audit line names its reason
- Acceptance: `AuditEvent` gains `Reason` (`reason`), written on every line, empty when there is none, so the line keeps one shape. `auditFields` gains `reason`, and every `checkAuditShape` caller (G2's included) passes unchanged. `refuseTicket` fills it with the refusal code and a safe, bounded sentence. No credential value. The runbook's audit section names the field.
- Files: `internal/credsvc/audit.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/audit_test.go`, `docs/credentials-service/runbook.md` (the audit line's fields).
- Tests: `TestTicketRefusalAuditCarriesAReason` (new), `TestAudit*`.
- Command: `go test ./internal/credsvc/ -run 'TestTicketRefusalAudit|TestAudit' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the new test fails today: the line has no reason.
- Depends on: C1 (one file, `identity_ticket.go`), B3 (one file, `runbook.md`).
- Commit: `credsvc: a refused ticket's audit line says why (#5859)`
- Reviewer tier: opus with an independent review (the audit format).

#### C5: `repos add` reads the repository's own `github_app_id`
- Acceptance: `reposEnrolmentEntry` reads `lc.Repos[<repo>].GitHubAppID` before the project's. The refusal's fix line, followed, now converges.
- Files: `internal/cli/project_enroll_converge.go`, `internal/cli/update_repos_read.go` (the same `projectGitHubAppID` call), `internal/cli/project_enroll_converge_test.go`.
- Tests: `TestReposAddReadsTheRepositorysOwnGitHubAppID` (new).
- Command: `go test ./internal/cli/ -run 'TestReposAdd|TestProjectEnroll' -count=1`
- Red step: the new test fails today: the refusal repeats.
- Depends on: none.
- Commit: `repos add: the repository's own github_app_id counts (#5859)`
- Reviewer tier: standard.

#### C6: `update` applies the Firebase root when the signer grant is missing
- Acceptance: `firebaseSkip` does not skip when the issuer is known and the state lacks `issuer_minter`. It says so in one line, naming the grant. Otherwise it skips as today.
- Files: `internal/cli/init_stages.go`, `internal/cli/init_firebase.go`, `internal/cli/init_firebase_test.go`.
- Tests: `TestUpdateAppliesTheFirebaseRootWhenTheSignerGrantIsMissing` (new), `TestFirebaseSkip*`.
- Command: `go test ./internal/cli/ -run 'TestFirebase|TestUpdateAppliesTheFirebaseRoot' -count=1`
- Red step: the new test fails today: the stage skips.
- Depends on: none.
- Commit: `update: the Firebase root is applied when the signer grant is missing (#5859)`
- Reviewer tier: opus with an independent review (Firebase IAM).

#### C7: a project with no `base` entry, tested first
- Acceptance: a test pins whether a project whose catalog withholds its default and has no `base` can launch (U1). If it cannot, `update`'s default-entry line and a `doctor` check each name it in one line, with the fix. If it can, the test is the whole change, the task says so in its pull request, and the doctor test does not exist, so its `-run` pattern matches nothing. The new test file carries its `//fugaro:labels`.
- Files: `internal/cli/default_entry_no_base_test.go` (new), and if needed `internal/cli/init_policy_migrate.go` and `internal/cli/doctor.go`.
- Tests: `TestLaunchWithNoBaseEntry` (new). If a line is owed, `TestDoctorNamesAWithheldDefaultWithNoBase` (new).
- Command: `go test ./internal/cli/ -run 'TestLaunchWithNoBaseEntry|TestDoctorNamesAWithheldDefault' -count=1`
- Red step: if a line is owed, the doctor test fails first.
- Depends on: none.
- Commit: `catalog: pin a project with no base entry (#5859)`
- Reviewer tier: standard.

#### C8: plan counts and grant labels read as Terraform's
- Acceptance: `CountPlan`/`PlanCounts.String` read a replace the way Terraform shows it, and `tf.tally` is the one counter behind both. A grant is labelled by its member, never by its count index ("to 0" is gone).
- Files: `internal/infra/installation.go`, `internal/infra/installation_test.go`, `internal/infra/tf/brief.go`, `internal/infra/tf/brief_test.go`.
- Tests: `TestCountPlanReadsAReplaceAsTerraformDoes` (new), `TestBriefLabelsAGrantByItsMember` (new).
- Command: `go test ./internal/infra/ -run 'TestCountPlan|TestPlanCounts' -count=1 && go test ./internal/infra/tf/ -count=1`
- Red step: both new tests fail today.
- Depends on: none.
- Commit: `infra: one plan counter, and a grant named by its member (#5859)`
- Reviewer tier: standard.

#### C9: a digest is appended once
- Acceptance: every site that appends `@<digest>` to an image ref (`digestRef`, `image_build_catalog.go`'s smoked and built lines, `image_record.go`) leaves a ref that already carries a digest as it is. The new test file carries its `//fugaro:labels`.
- Files: `internal/cli/image_refresh_shared.go`, `internal/cli/image_build_catalog.go`, `internal/cli/image_record.go`, `internal/cli/image_digest_once_test.go` (new).
- Tests: `TestImageRefCarriesOneDigest` (new).
- Command: `go test ./internal/cli/ -run TestImageRefCarriesOneDigest -count=1`
- Red step: the test fails today for a base entry already pinned.
- Depends on: none.
- Commit: `image: never print a digest twice (#5859)`
- Reviewer tier: standard.

#### C10: with no terminal, `update` applies what the terminal applies
- Acceptance: with no terminal, `update` applies a step exactly where a terminal applies it with nothing typed, on any project (D4424 as amended). A step the run's cover reaches already applies with no terminal (`runCovers`, F30), and this task covers the rest. On a managed project, `gateStep` and its siblings (`update_managed.go`, `init_retire.go`) apply a plan the gate admits that the cover does not reach, as at the terminal. This happens at the call sites, beside `NobodyIsAtTheSession`, whose doc sentence ("a session nobody is at refuses it") changes with it. Elsewhere, `askOrdinary`'s banner-then-apply (`confirmNow`, `askBanner` in `init.go`) goes ahead with no terminal and prints the same lines. `initflow.GateStandsIn` is not changed. A step the gate, `tf.Guard` or `RefuseProjectJobDeletes` refuses still stops, naming its cause, and a test pins each on the no-terminal path. The agent-marker refusal stays the first line of every function it touches. `--ask`, `--json`, `--non-interactive` and `fugaro managed apply`'s no-terminal refusal are unchanged. Only `update` changes, through `initOptions.door == "update"`, read in `askBanner`'s arm and in `gateStep`'s fallback, and never in `confirmNow` or `canType`. `door`'s comment says so. `setup`/`init` and `image refresh`, which share `confirmNow` and `askBanner`, keep today's no-terminal refusal, and so does a test that builds an `initRun` with no `door`. Unchanged with no terminal: `askPlanned`'s unannounced grant to a person, which stops in one line naming the member and `fugaro update` at the terminal (D4428); the review's own run confirmation; marking a project managed; and the billing prompt. `TestUpdateLeavesARunInFlightRunning` still passes. The new test file carries its `//fugaro:labels`.
- Files: `internal/cli/init_review.go`, `internal/cli/init.go`, `internal/cli/update_managed.go`, `internal/cli/init_retire.go`, `internal/initflow/stage.go` (doc sentence only), `internal/cli/update_no_terminal_plan_test.go` (new), and the tests and goldens that pin today's no-terminal refusal and its note (round 2): `init_review_test.go`, `managed_owner_terminal_test.go`, `testdata/init_review.golden`, `testdata/laconic_allowlist.txt`, `update_refusal_test.go`, `update_managed_test.go`, `noprompt_harness_test.go`, `init_converge_test.go`, `init_firebase_test.go`, `init_policy_migrate_test.go`, `init_policy_publish_test.go`. That is seventeen files, kept whole: the pins flip with the behaviour, or the level is red.
- Tests: `TestUpdateWithNoTerminalAppliesAnUncoveredPlan` (new, unmanaged), `TestManagedUpdateWithNoTerminalAppliesWhatTheGateAdmits` (new), `TestUpdateWithNoTerminalStillStopsWhereTheGateRefuses` (new), `TestUpdateWithNoTerminalStillStopsWhereTheGuardRefuses` (new), `TestManagedApplyWithNoTerminalStillRefuses` (new), `TestSetupWithNoTerminalStillRefusesAnUncoveredPlan` (new), `TestUpdateWithNoTerminalStopsOnAnUnannouncedUserGrant` (new), `TestUpdateLeavesARunInFlightRunning`, and the flipped pins.
- Command: `go test ./internal/cli/ -run 'TestUpdateWithNoTerminal|TestManagedUpdateWithNoTerminal|TestManagedApplyWithNoTerminal|TestSetupWithNoTerminal|TestUpdateLeavesARunInFlightRunning|TestInitReview|TestManagedOwnerTerminal|TestUpdateRefusal|TestUpdateManaged|TestNoPrompt|TestInitConverge|TestFirebase|TestInitPolicyMigrate|TestInitPolicyPublish|TestLaconic' -count=1 && go test ./internal/initflow/ -count=1`
- Red step: `TestUpdateWithNoTerminalAppliesAnUncoveredPlan` fails today with exit 1.
- Depends on: M2 (`internal/cli/init.go`, `init_policy_migrate_test.go`, `init_policy_publish_test.go`), C6 (one file, `init_firebase_test.go`).
- Commit: `update: no terminal applies what the terminal applies with nothing typed (#5859)`
- Reviewer tier: opus with an independent review (the managed gate).

### Slice W: `fresh-workdir-block` (#5853)

#### W1: a fresh workdir carries the live service's image
- Acceptance: with no tfvars block and a recorded service, `update` reads the live image (`servingCredentialsRelease`). If it is this release's, there is no gate. Otherwise it writes the block at that image, prints "not moved", and goes on with runs in flight. In an agent session and a development build, the skips in `ensureCredentialsService`, `newCredentialsStage.skip` and `credentialsMoveHeld` write the same block. `ensureIntakeBlock` with no images stage does too, at the intake's own live image. None of them resolves a release or runs cosign. During a traffic split (serving revisions with different images), it stops as today, naming the split, rather than carry the oldest image (F32). In an agent session or a development build, the write goes ahead only when the installation plan then changes nothing on the credentials service or the intake. That is judged right after the installation plan is made and before the `gated` branch in `internal/cli/init.go`, because on a managed project `gateStep` admits the plan and `r.guard` never runs (D1016; round 3). The split test compares the one image per serving revision that `servingCredentialsRelease` already collects, and the image written is the template's (`taggedAsTemplate`). Otherwise it stops in one line naming the change and `fugaro update` at the owner's terminal (D4423 as amended). A failed live read stops as today, naming the read. A test pins the zero-instant count for a dated launch record (F34). `gcpfake.Run` answers a service's image.
- Files: `internal/cli/init_stages.go`, `internal/cli/init.go`, `internal/cli/creds.go` (a serving-image read that takes the service's name, for the intake), `internal/cli/init_credentials_claim_test.go`, `internal/gcpfake/run.go`.
- Tests: `TestUpdateOnAFreshWorkdirCarriesTheLiveImageWhileRunsAreInFlight`, which replaces `TestUpdateOnAFreshWorkdirWithNoClaimRecordStopsOverRunsInFlight`. Also `TestUpdateOnAFreshWorkdirStopsWhenTheLiveImageIsUnreadable`, `TestAgentSessionOnAFreshWorkdirCarriesTheLiveImage`, `TestAgentSessionOnAFreshWorkdirStopsWhenTheBlockWouldChangeTheService` (on a managed rig whose gate admits the plan), `TestFreshWorkdirIntakeCarriesItsOwnLiveImage`, `TestFreshWorkdirStopsOnATrafficSplit`, `TestRunsBeforeTheClaimDeployCountsADatedLaunchWithNoRecord` (all new), and `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateOnAFreshWorkdir|TestAgentSessionOnAFreshWorkdir|TestFreshWorkdir|TestRunsBeforeTheClaimDeploy|TestCredentials|TestUpdateLeavesARunInFlightRunning' -count=1 && go test ./internal/gcpfake/ -count=1`
- Red step: the replacing test fails today: the update stops.
- Depends on: C6 (one file, `internal/cli/init_stages.go`), C10 (one file, `internal/cli/init.go`, the installation stage's apply).
- Commit: `update: a fresh workdir carries the live credentials image, runs in flight or not (#5853)`
- Reviewer tier: opus with an independent review (the credentials service's deploy, tfvars).

## Parallel execution

Edges kept (each has its reason in the graph):
- B3 needs B1 and B2: the documents state shipped behaviour.
- G3 needs G1: one file, `internal/gateway/service.go`.
- B3 also needs B4: the document states shipped behaviour.
- C10 needs M2 (`init.go` and two test files) and C6 (one file, `init_firebase_test.go`).
- W1 needs C10: one file, `internal/cli/init.go` (the plan check sits before the `gated` branch).
- C3 needs C1: one file, `internal/credsvc/identity_ticket_test.go`.
- C4 needs C1 (one file, `internal/credsvc/identity_ticket.go`) and B3 (one file, `docs/credentials-service/runbook.md`).
- W1 needs C6: one file, `internal/cli/init_stages.go`.

Levels: **1** B1, B2, B4, M1, M2, G1, G2, C1, C2, C5, C6, C7, C8, C9. **2** B3, G3, C3, C10. **3** C4, W1. That is 20 tasks in three levels. `fugaro plan graph` reads them with no refusal. Its critical path is B1, B3, C4 (three tasks, with B1 the bottleneck). M2 or C6, then C10, then W1, is as long in tasks and the longest in units (7 of the graph's sizes): it is the real path, and C10 is its widest task.

Edges broken: none. Every kept edge is a shared file or a document of shipped behaviour, not an interface, so a contract would not let the two sides run side by side. C1's wire code was considered for a contract. It is one constant, and a contract would be nearly the task it unblocks. Contract changes anticipated: none.

If all 20 are launched, that is 20 runs. Level 1 alone is 14, within the cap of 20 cloud runs. Fourteen are opus-reviewed security paths.

### Shared files

| File | Writer |
| --- | --- |
| `internal/creds/marks.go`, `marks_test.go`, `internal/cli/creds_bitbucket.go`, `creds_test.go` | B1 |
| `internal/cli/creds_rm.go`, `creds_rm_test.go` | B2 |
| `internal/credsvc/bitbucketproxy.go`, `tokens_wire_test.go` | B4 |
| `docs/credentials-service/runbook.md` | B3, then C4 |
| `docs/git-providers.md`, `SECURITY.md`, `website/content/security.md`, `docs_bitbucket_runbook_test.go`, `docs_project_wide_git_test.go`, `docs_security_test.go` | B3 |
| `internal/managed/apply.go`, `apply_test.go`, `internal/cli/managed_apply.go`, `report_writers_test.go` | M1 |
| `internal/cli/init.go` | M2, then C10, then W1 |
| `internal/cli/init_policy_migrate_test.go`, `init_policy_publish_test.go` | M2, then C10 |
| `internal/cli/init_firebase_test.go` | C6, then C10 |
| `internal/credsvc/tokens_wire.go` | B4 |
| `internal/gateway/service_test.go`, `internal/runner/gateway_test.go` | G3 |
| `docs/batch-run-identity/contract-batch-claim.md`, `scripts/live-checks/check-831.sh`, `check-831_test.sh` | C1 |
| `internal/initflow/stage.go`, `init_review_test.go`, `managed_owner_terminal_test.go`, `testdata/init_review.golden`, `testdata/laconic_allowlist.txt`, `update_refusal_test.go`, `update_managed_test.go`, `noprompt_harness_test.go`, `init_converge_test.go` | C10 |
| `internal/cli/update_quiet_step_test.go`, `init_report_test.go`, `config_ownership_e2e_test.go` | M2 |
| `internal/gateway/service.go` | G1, then G3 |
| `internal/credsvc/wire.go`, `forward.go`, `internal/runner/routing.go`, `internal/cli/init_provider_served_test.go` | G1 |
| `internal/credsvc/forward_provider_test.go`, `forward_project_provider_test.go`, `request_test.go` | G2 |
| `internal/gateway/gateway.go`, `internal/runner/gateway.go`, `internal/runstore/runstore.go`, `schemas/result.schema.json` | G3 |
| `internal/credsvc/identity_ticket.go` | C1, then C4 |
| `internal/identitywire/wire.go`, `wire_test.go`, `internal/credsvc/batchclaim_register.go`, `identity_claim.go`, `identity_record_taken_test.go`, `internal/cli/launch_identity.go`, `launch_batch.go`, `pair_identity.go`, `internal/runner/identity_claim.go`, `identity_claim_test.go`, `docs/launcher-does-not-mint/contract.md` | C1 |
| `internal/credsvc/personalpool_route.go`, `personal_workspace.go`, `workspace.go`, `internal/creds/errors.go` | C2 |
| `internal/credsvc/identity_ticket_test.go` | C1, then C3 |
| `internal/projectpolicy/policy_test.go` | C3 |
| `internal/credsvc/batchclaim_register_test.go`, `identity_claim_test.go`, `internal/cli/launch_identity_test.go`, `internal/runner/batch_claim_test.go` | C1 |
| `internal/credsvc/audit.go`, `audit_test.go` | C4 |
| `internal/cli/project_enroll_converge.go`, `update_repos_read.go`, `project_enroll_converge_test.go` | C5 |
| `internal/cli/init_stages.go` | C6, then W1 |
| `internal/cli/init_firebase.go` | C6 |
| `internal/cli/default_entry_no_base_test.go`, `init_policy_migrate.go`, `doctor.go` | C7 |
| `internal/infra/installation.go`, `installation_test.go`, `internal/infra/tf/brief.go`, `brief_test.go` | C8 |
| `internal/cli/image_refresh_shared.go`, `image_build_catalog.go`, `image_record.go`, `image_digest_once_test.go` | C9 |
| `internal/cli/init_review.go`, `update_managed.go`, `init_retire.go`, `update_no_terminal_plan_test.go` | C10 |
| `internal/cli/init_credentials_claim_test.go`, `internal/gcpfake/run.go`, `internal/cli/creds.go` | W1 |

C2's tests that quote a sentence are found by the run. If one lives in a file another level-1 task writes, C2 waits for that task.

## Checks the plan takes

None new. Checks 1370–1379 are reserved and unused. Check 980's rerun, the owner's, exercises C6 and C10 on `sandbox`.

## After-deploy steps

`fugaro update` only. C6, C10 and W1 change what `update` itself does. B1 and B2 change `creds set` and `creds rm`. No task adds a `### For operators` line beyond "run `fugaro update`".

## Considered and declined

- `creds ls` flagging a broken token whose value changed (#5889's fallback): moot under D4420.
- Keeping the mark and naming the rename (D4420). Keeping the gcloud line (D4421).
- Disabling the other gcloud lines that `doctor` and the accounts guide print. They are not in the issue, and each copy has its own reader. They are left for a follow-up issue if the owner wants one.
- Putting the service's sentence in the agent's body (D4422).
- Refusing the agent session and the development build on a fresh workdir (D4423).
- Applying an unannounced grant to a person with no terminal (D4428).
- Keeping exit 1 with a better line when there is no terminal, and the first answer, managed projects only (D4424, amended). Widening `initflow.GateStandsIn`, which also decides `managed apply` and settings writes.
- Letting an agent session's block change the live service (D4423, amended).
- A shared Go constant matched as text (D4425). A contract task for the new code: it is one constant.
- Leaving the audit line as it is (D4426). Dropping the no-`base` item untested (D4427).
- Editing `docs/policy-migration.md` and `docs/multi-model.md`: #5883 already did (F15).
