# Switch on the escalation ladder: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only. Nothing is implemented and no task is approved**; each needs the owner's explicit go.

Shaped by D5440 (stalled pull requests only), D5441 (main list only), D5442 (widen the read token), D5443 (fall back when GitHub refuses), D5455 (a major finding blocks the merge), D5458 (the ladder's own rung 2 may go on to the merge) and D5459 (a comment route). D5441, D5442 and D5459 are not the recommendations.

## Conventions

- Rules: `CLAUDE.md`, `.claude/rules/credentials-service.md` (L3, L4, L15), `.claude/rules/tests.md` (every test file).
- **Always:** targeted tests, `go build ./... && gofmt -l . && go vet ./...`; `//fugaro:labels orchestrator` on a new test file in `internal/cli`; the same wording in `SECURITY.md` and `website/content/security.md`, with `go test ./internal/cli/ -run Docs`.
- **Ask first:** a new dependency, a route or grant beyond L15's, any wire field beyond D5448's.
- **Never:** run Checks 231, 540, 541, 542 or 1450; edit `.github/workflows/`; put a secret-shaped literal in a test; add a confirmation prompt.
- New code looks like `internal/cli/orchestrator_triage.go`: one struct over the daemon, small seam methods, hermetic tests over `internal/gcpfake` and `internal/gitprov/fake`.
- `docs/status.md` is moved by whoever merges a task, not by the task's pull request.

## Global constraints and review focus

- Ladder off: no new launch, comment, merge, question or host read (A2), and triage decides what it decides today. Pinned by L3 and L9.
- Every merge input is read at one head SHA; anything unreadable refuses and asks a person. Pinned by L12.
- The judge can only block (D2031). Pinned by the existing `TestR3VetoRaisesDecision` and by L12.
- Only the orchestrator's token widens (D5445). Pinned by L3.
- A file renamed out of a sensitive path is not Routine (F6). Pinned by L2 and L10.
- Message lines stay under about 140 characters.

## Slice 1: the opt-in and the reads (inert)

### L1: `escalation.enabled`
- Acceptance: unset reads false; `fugaro settings set escalation.enabled true` works at the owner's terminal and is refused with its reason in a marked agent session; `false` is accepted in both.
- Files: `internal/localcfg/escalation.go`, `internal/settings/registry.go`, `internal/settings/meta_agent.go`, `internal/cli/settings_set.go`, `schemas/settings.schema.json`, and their tests `internal/localcfg/escalation_test.go`, `internal/settings/registry_test.go`, `internal/settings/defaults_test.go`, `internal/cli/escalation_keys_test.go`. Over five because the registry's tests pin every row.
- Reuses: `ReadyDrafts` and `EscalationReadyDrafts` in `internal/localcfg/escalation.go`; the `escalation.ready_drafts` row and its `TypedWhy`.
- Interfaces, produces: `(*localcfg.Config).EscalationEnabled() bool`.
- Tests: `TestEscalationEnabledDefaultsOff`, `TestEscalationEnabledIsTypedOnlyToTurnOn`.
- Command: `go test ./internal/localcfg/ ./internal/settings/ ./internal/cli/ -run 'Escalation|Registry|Defaults' -count=1 && go test ./schemas/ -run TestSettingsSchema -count=1`
- Red step: `EscalationEnabled` is undefined.
- Depends on: none.
- Commit: `feat(settings): escalation.enabled, off by default`
- Reviewer tier: opus (it is the switch on new authority).

### L2: read a pull request's changed files
- Acceptance: GitHub and the fake answer every changed file at the named head, with a rename's previous path and each patch; a head that moved before or after the paging answers `ErrHeadMoved`; a listing at GitHub's file limit is `Truncated`; a file with no patch sets `PatchTruncated`.
- Files: `internal/gitprov/prchanges.go` (new), `internal/gitprov/github/prchanges.go` (new), `internal/gitprov/github/prchanges_test.go` (new), `internal/gitprov/fake/fake.go`, `internal/gitprov/fake/merge_test.go`.
- Reuses: `gitprov.CheckExpectedHead`; the paging in `internal/gitprov/github/checks.go`. Patches come from the same files listing, so no second call.
- Interfaces, produces: `gitprov.PRChange{Path, PreviousPath, Patch string}`; `gitprov.PRChanges{Files []PRChange; Truncated, PatchTruncated bool}`; `gitprov.PRChangesReader{PRChanges(ctx context.Context, number int, expectedHeadSHA string) (PRChanges, error)}`, an optional interface like `gitprov.ContentsReader`. Bitbucket does not implement it (A4).
- Tests: `TestPRChangesReportsBothSidesOfARename`, `TestPRChangesRefusesAMovedHead`, `TestPRChangesAtTheLimitIsTruncated`.
- Command: `go test ./internal/gitprov/... -run PRChanges -count=1`
- Red step: the rename test fails with the previous path missing.
- Depends on: none.
- Commit: `feat(gitprov): read a pull request's changed files at one head`
- Reviewer tier: opus.

### L3: the daemon's read token, widened with a fallback
- Acceptance: an orchestrator caller's mint asks for pull requests, metadata, checks and statuses, all read; when GitHub refuses that with a 4xx other than 401, 429 or a rate-limited 403 it asks once more for `CoordinatorTokenPermissions()` and answers that token, or refuses as today when that fails too; any other failure is refused as today; one audit line per answer. The coordinator's, the person's and the Actions mints send exactly what they send today. The daemon's long-run triage still reads CI as unknown, whatever the token can read (D5453): `orchestratorTriage.TriageInput` clears `CI`, and `GatherTriageInput`, which `runs watch` shares, is unchanged.
- Files: `internal/gitprov/github/apptoken.go`, `internal/gitprov/github/apptoken_test.go`, `internal/credsvc/githubread.go`, `internal/credsvc/orchestratorread_test.go`, `internal/cli/orchestrator_triage.go`, `internal/cli/orchestrator_triage_test.go`, `SECURITY.md`, `website/content/security.md`. Over five because triage's guard and the two security pages cannot land after the wider token.
- Reuses: `github.MintInstallationToken`, `httpjson.StatusError`.
- Interfaces, produces: `github.OrchestratorReadTokenPermissions() map[string]string`. No route, request or answer field changes.
- Tests: `TestOrchestratorReadAsksForChecks`, `TestOrchestratorReadFallsBackOnARefusal`, `TestOrchestratorReadDoesNotFallBackOnAnOutage`, `TestCoordinatorReadIsUnchanged`, `TestDaemonTriageKeepsCIUnread`.
- Command: `go test ./internal/gitprov/github/ ./internal/credsvc/ -run 'Orchestrator|CoordinatorRead|TokenPermissions' -count=1 && go test ./internal/cli/ -run 'Docs|Triage' -count=1`
- Red step: the first test sees today's two permissions. `TestOrchestratorGitHubReadIsNarrowAndAudited` pins them and changes here, as do `TestTriageReadsCIThroughTheProvider` and `TestTriageAsksTheHostAboutTheRunsOwnRepository`, which expect green CI from the daemon's triage.
- Depends on: L15 (both edit the two security pages).
- Commit: `feat(credsvc): the daemon's read token also reads CI, where granted`
- Reviewer tier: opus, independent review (credentials).

### L4: `doctor` and the docs name the ladder's permissions
- Acceptance: with `escalation.enabled` on, a missing Checks, Commit statuses or Administration read is one info line naming the ladder; with it off those three are not mentioned; a missing Actions read keeps today's test-selection line; an App holding any of them is no longer told to remove it. `docs/git-providers.md` lists the three as optional, for the ladder, beside the merge itself needing no new write.
- Files: `internal/gitprov/github/installcheck.go`, `internal/gitprov/github/installcheck_test.go`, `internal/gitprov/github/actions_token_test.go`, `internal/cli/githubapp.go`, `internal/cli/githubapp_test.go`, `docs/git-providers.md`. Six, because `TestActionsTokenPermissionIsOptional` counts the optional gaps.
- Reuses: `optionalPermissions`, `PermissionGap.Display`, `appCheck.Optional`.
- Interfaces: consumes `EscalationEnabled()` (L1). The service still sends display names.
- Tests: `TestInstallationNamesTheLaddersOptionalPermissions`, `TestDoctorNamesLadderPermissionsOnlyWhenOn`.
- Command: `go test ./internal/gitprov/github/ ./internal/cli/ -run 'Installation|ActionsToken|LadderPermissions|GitHubApp' -count=1`
- Red step: Checks is reported as `Extra`.
- Depends on: L1 (the getter).
- Commit: `feat(doctor): name the permissions the escalation ladder needs`
- Reviewer tier: opus.

### L15: the ladder's comment, posted by the credentials service
- Acceptance: `POST /v1/github/ladder-comments` admits the orchestrator class only, on this service's own URL. The request names the repository, App ID, pull request, `run_id` (corroborated against the pull request exactly as a label write is), `rung` and `ladder_run`; it carries no text. The service writes the sentence and `gitprov.TransitionMarker` itself, posts it with its own token, and never hands the token out. An unknown rung, a malformed run ID, an uncorroborated or closed pull request, a Bitbucket repository, a kill switch and a call past the per-repository write rate are refused by name. Each call writes one audit line, with no comment text. No new App permission: pull requests write is already required.
- Files: `internal/credsvc/laddercomment.go` (new), `internal/credsvc/laddercomment_test.go` (new), `internal/credsvc/server.go`, `internal/credsvc/audit.go`, `internal/credsvc/scope_installation.go`, `internal/credsvc/scope_installation_test.go`, `internal/credsvc/callerclass_test.go`, `internal/creds/laddercomment.go` (new), `internal/creds/laddercomment_test.go` (new), `docs/workspace-service/contract-scope.md`, `SECURITY.md`, `website/content/security.md`. Over five because a route, its client, its audit purpose and its two security pages cannot land apart.
- Reuses: `internal/credsvc/labelroute.go` whole: caller check, corroboration, rate, audit, `labelTokenPermissions`; `internal/creds/labelclient.go`.
- Interfaces, produces: `creds.ServiceLadderComment`, with `Comment(ctx context.Context, repo string, pr int, runID, rung, ladderRun string) error`.
- Tests: `TestLadderCommentRouteWritesItsOwnWords`, `TestLadderCommentRouteAdmitsTheDaemonOnly`, `TestLadderCommentRouteRefusesAnUncorroboratedPullRequest`, `TestLadderCommentRouteIsAuditedOnce`, `TestLadderCommentRoutePathMatchesClient`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run 'LadderComment|CallerClass|Scope|Audit' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the path answers "unknown route".
- Depends on: none.
- Commit: `feat(credsvc): post the ladder's comment`
- Reviewer tier: opus, independent review (a new write on the App key).

### L16: two names the merge reading needs from the runner
- Acceptance: `runner.FindingKey(file, summary string) string` answers what the triage stage writes for the same finding; a verify call that could not be made or answered is `runner.ErrReviewVerifyUnavailable` and still an `ErrReviewSignature`, while a signature the service rejects is only the latter.
- Files: `internal/runner/finding_key.go` (new), `internal/runner/finding_key_test.go` (new), `internal/runner/reviewartifact.go`, `internal/runner/reviewartifact_test.go`.
- Reuses: `findingKey` in `internal/runner/triage_stage.go`; `ServiceVerifier.Verify`.
- Tests: `TestFindingKeyMatchesTriage`, `TestReviewArtifactVerifyOutageIsNamed`.
- Command: `go test ./internal/runner/ -run 'TestFindingKey|TestReviewArtifact' -count=1`
- Red step: neither name exists.
- Depends on: none.
- Commit: `feat(runner): name a finding's key and a verify outage`
- Reviewer tier: opus.

## Slice 2: rungs 0 to 2 under the opt-in

### L5: the ladder walks stalled pull requests only, and one item cannot stop the cycle
- Acceptance: an item is read only when its phase is `failed` and it has a run; an open pull request whose reading is not `Stalled` moves nothing and asks nothing (D5440, D5454, D5458); a pull request that is not open moves nothing and asks nothing below rung 3; at rung 3 the hook still runs for a pull request that is no longer open, whatever `Stalled` says, so a merged one finishes its landing or is closed off as today; a failed read, launch or hook is joined to `Report.LadderErr` and the next item is still walked, with the node re-read after a failed hook; a launch refused with `ErrFollowUpRefused` asks the item's question once, naming the reason, and is not tried again while that question stands, while `ErrFollowUpBusy` waits; both hold for rung 3's launches too; below rung 3 an item whose question stands is skipped before anything is read; rung 0's and rung 2's audit lines carry `run_id`, and `fugaro orchestrator events --json` prints it (`ee/coordinator` copies whole entries and needs no edit); `ErrLeaseLost`, `ErrStateMoved` and `ErrNoServerTime` still end the cycle.
- Files: `internal/orchestrator/escalate_launch.go`, `internal/orchestrator/tick.go`, `internal/orchestrator/escalate_launch_test.go`, `internal/orchestrator/escalate_merge_test.go`, `internal/orchestrator/audit.go`, `internal/orchestrator/audit_test.go`, `schemas/orchestrator-output.schema.json`. Over five because the new field's schema and test go with it.
- Reuses: `stalledItem`'s error handling in `internal/orchestrator/stalled_tick.go`.
- Interfaces, produces: `LadderReading.PROpen bool`, `LadderReading.Stalled bool` (L7 says when it is true); `orchestrator.Entry.RunID string` (`json:"run_id,omitempty"`).
- Tests: `TestLadderLeavesAQueuedItemAlone`, `TestLadderLeavesAReadyPullRequestAlone` (the item `failed`, its newest run `ready`), `TestLadderLeavesAClosedPullRequestAlone`, `TestLadderLeavesAHaltedRunAlone`, `TestLadderRefusedLaunchAsksOnce`, `TestLadderLinesCarryTheRun`, `TestLadderReadErrorIsTheItemsOnly`. Existing cases below rung 3 are moved to a `failed` item with an open pull request. `TestR3MergedPullRequestLeavesTheItemStopped` keeps its merged pull request, with `PROpen` and `Stalled` false.
- Command: `go test ./internal/orchestrator/ -run 'Ladder|TestTick|TestR[0-4]|TestAudit' -count=1 && go test ./internal/cli/ -run OrchestratorEvents -count=1 && go test ./schemas/ -run Orchestrator -count=1 && go test -tags ee ./ee/coordinator/... -run 'Log|Audit' -count=1`
- Red step: the queued item raises a decision.
- Depends on: none.
- Commit: `fix(orchestrator): the ladder acts on stalled pull requests only`
- Reviewer tier: opus.

### L6: the gate reads a missing CI permission as unknown
- Acceptance: `Checks` answering `gitprov.ErrChecksPermission` or `gitprov.ErrChecksUnsupported` (Bitbucket) makes the gate answer `ReasonCIUnknown`, asks a person once, launches no judge and passes the error to `Warn` in the cycle that asks, not in later ones. The review comes earlier in the gate and may already have run. Any other `Checks` error still ends the item's turn.
- Files: `internal/orchestrator/escalate_merge.go`, `internal/orchestrator/escalate_merge_gate_test.go` (new).
- Reuses: `waitReason`, `MergeInput.CI`'s zero value, `BeyondSeams.warn`.
- Interfaces: none change.
- Tests: `TestR3MissingChecksPermissionAsksOnce`, `TestR3UnsupportedChecksAsksOnce`.
- Command: `go test ./internal/orchestrator/ -run TestR3 -count=1`
- Red step: the first test gets an error and no decision.
- Depends on: none.
- Commit: `fix(orchestrator): a missing CI permission is a question, not a failed cycle`
- Reviewer tier: opus.

### L7: the production reading, comment, engines and log
- Acceptance: for a stalled item the reading carries its mode, age, cost, churn, head, whether the last review blocks, `PROpen` from the host, and `Running` for any run on the pull request that is going or paused, a person's included. `Stalled` is read from the newest run, leaving aside review runs, judge runs and rebase runs that were not halted: false when it was halted, false when it ended `ready` unless it is the ladder's own rung 2 run, true otherwise. The ladder's own is the run ID on its rung 2 audit line (`Entry.RunID`), never the recipe's name; a missing line means it is not the ladder's (F33). The runs come from `loadRows` over the pull request, not from the ledger or the bucket's index (F26), so a launch whose ledger write was lost is still seen. A record that is missing gives `Read: false`; a host or bucket error is an error. The comment goes through L15's route: the commenter reads the rung and run from the marker in the body it is given. Strengths and the item's current engine come from the published policy.
- Files: `internal/cli/orchestrator_ladder_read.go` (new), `internal/cli/orchestrator_ladder_read_test.go` (new), `internal/cli/escalation.go`.
- Reuses: `escalationView.spend` (moved to a function both call), `orchestratorTriage.provider`, `escalation.Churn` over the item's own run records, `loadRows` with `lsFilter{pr, noCache: true}` as `checkReviewHeadIsStill` calls it, `orchestratorDecideLog.Judged`'s keyed read for `Logged` and `LoggedAt`, `config`'s engine `Strength`.
- Interfaces: consumes L5's `PROpen`, `Stalled` and `Entry.RunID`, and L15's client. Produces `orchestratorLadderReader`, which implements `orchestrator.LadderReader`, `LadderCommenter`, `LadderEngines`, `BeyondLog`.
- Tests: `TestLadderFactsOfAStalledPullRequest`, `TestLadderFactsMissingRecordIsUnread`, `TestLadderFactsNewerReadyRunIsNotStalled`, `TestLadderFactsRungTwoReadyIsStalled`, `TestLadderFactsPersonsEscalateReadyIsNotStalled`, `TestLadderFactsHaltedReviewDoesNotCount`, `TestLadderFactsPersonsRunIsRunning` (all with no pull-request index in the bucket), `TestLadderEnginesReadThePolicy`, `TestLadderCommentGoesToTheItemsRepository`.
- Command: `go test ./internal/cli/ -run 'TestLadderFacts|TestLadderEngines|TestLadderComment|Escalation' -count=1`
- Red step: `LadderFacts` is undefined.
- Depends on: L5 (its new fields, in files L5 rewrites); L15 (the client it calls).
- Commit: `feat(orchestrator): the ladder's production reading`
- Reviewer tier: opus.

### L8: the production launcher
- Acceptance: `rebase` and `escalate` start one follow-up on the item's pull request under the request's run ID, `escalate` on the request's engine; `review-only` starts one review of that pull request in the review job (`runner.EnvReviewJob` set), so its artifact is signed; an item that declares context or publications is launched with them pinned, or refused; a launch that can never succeed answers `ErrFollowUpRefused` and one that must wait `ErrFollowUpBusy`; the same request twice starts one run; every launch passes the gates `fugaro run` passes and stores a title; a recipe outside the four is refused; `merge-judge` is refused until L11.
- Files: `internal/cli/orchestrator_ladder_launch.go` (new), `internal/cli/orchestrator_ladder_launch_test.go` (new), `internal/cli/orchestrator_followup.go`, `internal/cli/orchestrator_launcher.go`.
- Reuses: `orchestratorFollowUpLauncher.LaunchFollowUp`, `orchestratorLauncher.prepare`, `followUpStarted`; for the review, `runReviewLaunch`'s steps in `internal/cli/review.go`: `reviewSpec`, then `Mode = recipe.ModeReview`, then `checkReviewLaunch`, then `finishLaunch`.
- Interfaces, produces: `orchestratorLadderLauncher`, which implements `orchestrator.LadderLauncher`.
- Tests: `TestLaunchLadderRebaseFollowsUp`, `TestLaunchLadderEscalateNamesTheEngine`, `TestLaunchLadderReviewRunsInTheReviewJob`, `TestLaunchLadderPinsContext`, `TestLaunchLadderTwiceStartsOne`.
- Command: `go test ./internal/cli/ -run 'TestLaunchLadder|FollowUpLauncher' -count=1`
- Red step: `LaunchLadder` is undefined.
- Depends on: none.
- Commit: `feat(orchestrator): launch the ladder's runs`
- Reviewer tier: opus.

### L9: wire rungs 0 to 2 under the opt-in
- Acceptance: with `escalation.enabled` off, `newTick` carries no `Ladder` and a cycle over a stalled pull request makes no new launch, comment, question or host read. With it on, a stalled pull request on the main list climbs rung 0, then 1, then 2 across two repositories; an item in an imported plan does not move. The switch is read when the daemon starts. With it on but no complete orchestrator identity (`orchestratorIdentityOf`), the daemon wires no ladder and says so in one line. `Report.LadderErr` is printed as one line. `Beyond` is nil. The security pages say the ladder is off by default and that rung 3 is not wired.
- Files: `internal/cli/orchestrator_run.go`, `internal/cli/orchestrator_ladder_wire.go` (new), `internal/cli/orchestrator_ladder_wire_test.go` (new), `SECURITY.md`, `website/content/security.md`.
- Reuses: `EscalationThresholds()`, `orchestratorTriageSeams`' construction.
- Interfaces: consumes `EscalationEnabled()` (L1), L7's and L8's implementations.
- Tests: `TestLadderOffIsTodaysTick` (it includes a run due for triage and a token that can read CI), `TestLadderOnClimbsToRungTwo`, `TestLadderLeavesImportedPlansAlone`, `TestLadderOnWithoutAnIdentityIsNotWired`.
- Command: `go test ./internal/cli/ -run 'TestLadderO|TestLadderLeaves|Docs' -count=1`
- Red step: `TestLadderOnClimbsToRungTwo` launches nothing.
- Depends on: L1 (the switch), L5 (what is walked), L7 and L8 (the seams it installs).
- Commit: `feat(orchestrator): rungs 0 to 2 behind escalation.enabled`
- Reviewer tier: opus, independent review.

## Slice 3: rung 3

### L10: the reading at one head
- Acceptance: `MergeAt` answers the record whose pushed head is the head named, found with `loadRows` over the pull request, the host's changed paths at that head (both sides of a rename), the run's findings, the review's findings and whether it is scored, and the judge's run and verdict. `Paths.Truncated` follows `PRChanges.Truncated`. Review severities map blocker and major to critical, minor to low; a signed `reject` refuses as a critical finding does (D5455). The run's own findings map blocker to critical and nit to low, in this reader only. Any other word is unreadable. For a head a rebase run pushed, the run's findings read as none and its changed files are the host's, so the signed review decides (D5457). A review whose signature does not verify at that head is unscored; a verify call that could not be made (`runner.ErrReviewVerifyUnavailable`) is an error, retried next cycle. A judge run that ended without a verdict is `JudgeScored` with the zero verdict; one still going is not scored. `ReviewRun` stays empty until the review has ended. Rung 3's two launch lines carry `run_id`, which is how both runs are found. A provider without `PRChangesReader` leaves `Paths` nil.
- Files: `internal/cli/orchestrator_ladder_merge.go` (new), `internal/cli/orchestrator_ladder_merge_test.go` (new), `internal/cli/review.go`, `internal/orchestrator/escalate_merge.go`, `internal/orchestrator/escalate_merge_gate_test.go`.
- Reuses: `reviewFindings`' verification in `internal/cli/review.go` (split so both callers share it), `triageFindingsRead`, `runstore.NewChangedFiles`, `loadRows`.
- Interfaces: consumes L2's `PRChangesReader`, L5's `Entry.RunID`, L16's `runner.FindingKey` and `runner.ErrReviewVerifyUnavailable`. Produces `orchestratorLadderMerge`, which implements `orchestrator.BeyondReader`, and its method `reviewAt(ctx context.Context, item orchestrator.WorkItem, pr int, head string) (ladderReview, error)` with `ladderReview{Run string; Scored bool; Findings orchestrator.Findings; Brief []runner.MergeJudgeFinding}`.
- Tests: `TestMergeAtReadsOneHead`, `TestMergeAtUnverifiedReviewIsUnscored`, `TestMergeAtEndedJudgeWithoutVerdict`, `TestMergeAtReportsARenamesOldPath`, `TestMergeAtMapsReviewSeverities`, `TestMergeAtRejectRefuses`, `TestMergeAtRebasedHead`, `TestMergeAtVerifyOutageIsAnError`, `TestMergeAtRunningReviewIsNotNamed` (all with no pull-request index in the bucket); `TestR3LaunchLinesCarryTheRun`.
- Command: `go test ./internal/cli/ -run 'TestMergeAt|ReviewRun' -count=1 && go test ./internal/orchestrator/ -run TestR3 -count=1`
- Red step: `MergeAt` is undefined.
- Depends on: L2 (the read it calls), L5 (`Entry.RunID`), L6 (both edit `escalate_merge.go`), L16 (the two names it calls).
- Commit: `feat(orchestrator): read what the merge gate judges, at one head`
- Reviewer tier: opus, independent review.

### L11: launch the judge with its brief
- Acceptance: a `merge-judge` request writes `runstore.MergeJudgeInputName` under the run's own prefix before the run starts: version 1, the pull request, the head, the diff built from the patches and marked truncated when any was cut, and the review's findings. The judge is a fresh `mode: evaluate` launch with no pull request in its task, never a follow-up: `orchestratorLauncher.prepare`, then the brief, then `launchRun`. The item's context, publications and plan task are left out, because the judge reads its brief alone. A moved head starts nothing and answers `ErrFollowUpBusy`; an unscored review answers `ErrFollowUpRefused`. The brief decodes with the runner's own reader.
- Files: `internal/cli/orchestrator_ladder_launch.go`, `internal/cli/orchestrator_ladder_judge_test.go` (new).
- Reuses: `runner.MergeJudgeInput`; L8's launch path.
- Interfaces: consumes L2's `PRChangesReader` and L10's `reviewAt`.
- Tests: `TestLaunchLadderJudgeWritesTheBriefFirst`, `TestLaunchLadderJudgeRefusesAMovedHead`, `TestLaunchLadderJudgeIsNoFollowUp`.
- Command: `go test ./internal/cli/ -run TestLaunchLadder -count=1`
- Red step: `merge-judge` is refused.
- Depends on: L2 (the patches), L8 (the launch path and file it extends), L10 (the verified review).
- Commit: `feat(orchestrator): launch the merge judge with its brief`
- Reviewer tier: opus.

### L12: wire rung 3
- Acceptance: with the opt-in on, against fakes, a stalled docs-only pull request with green CI, rebased by rung 0 or left ready by rung 2, gets its review, then its judge, then merges at the judged head through the merge mint. Each missing input alone refuses and asks a person once: no CI permission, red CI, no changed files, a non-Routine path, a blocker or major finding, a `reject`, an unverified review, a run going on the pull request, a judge veto. A head that moves before the merge refuses. A Bitbucket item asks a person. Rung 4 also becomes live: a second round of the same finding after rung 2 stops the item and asks (F27). With the opt-in off nothing is wired. The security pages say what is now reachable, and under which switch.
- Files: `internal/cli/orchestrator_ladder_wire.go`, `internal/cli/orchestrator_ladder_e2e_test.go` (new), `SECURITY.md`, `website/content/security.md`.
- Reuses: `BeyondSeams`, `EscalationReadyDrafts()`, `d.node` behind a small `State`/`Apply` adapter as the `MergeNode` (D5441 keeps it one node).
- Interfaces: consumes everything above; `MergeHost` is resolved from `orchestratorTriage.provider` for the item's repository.
- Tests: `TestLadderMergesOnlyWhenEveryInputPasses` (one row per refusal), `TestLadderRefusesAMovedHead`, `TestLadderRungFourStopsAndAsks`, `TestLadderOffIsTodaysTick`.
- Command: `go test ./internal/cli/ -run 'TestLadder|Docs' -count=1`
- Red step: the passing row launches no review.
- Depends on: L3 (the token CI is read with), L6 (the gate's refusal), L9 (the wiring it extends), L10 (the reading), L11 (the judge's launch).
- Commit: `feat(orchestrator): rung 3, the judge and the gated merge`
- Reviewer tier: opus, independent review.

## Slice 4: documents and checks

### L13: docs and operator notes
- Acceptance: the outer-loop reconciliation records D5444 beside D2032 and D2046; the skill page says the ladder is off unless `escalation.enabled` is on (read when the daemon starts), walks the main list only, can stop an item at rung 4 and ask, and leaves a merged item `cancelled`. The next release's `### For operators` says "run `fugaro update`", then how to turn the ladder on, that the ladder needs the installation's `orchestrator` block, which permissions to grant and accept, and what GitHub shows each installation when the App changes.
- Files: `docs/outer-loop-escalation/reconciliation.md`, `docs/merge-judge-slot/README.md`, `plugin/skills/working/reference/escalation.md`, the next release's notes file (`docs/releases/README.md` says which).
- Reuses: none; a documents task.
- Tests: the Docs tests and the plugin's command tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`
- Red step: none; a documents task.
- Depends on: L4 (the `doctor` line it quotes), L12 (it describes what L12 made true).
- Commit: `docs(escalation): the ladder is opt-in`
- Reviewer tier: opus (it edits a plugin skill).

### L14: the owner's checks can run
- Acceptance: Checks 540 and 541 turn `escalation.enabled` on and restore it, stop reading the retired `escalation.merge_judge`, and ask for a docs-only pull request in a repository with CI on pull requests; Check 1450 is no longer blocked by #6993; Check 542 no longer says the route ships inert; Check 231 first asks for a token with an ungranted permission and records GitHub's status (U1), then reads CI (U2), and calls the permissions optional.
- Files: `docs/gcp-live-checklist.md`, `scripts/live-checks/check540.sh`, `scripts/live-checks/check540_test.sh`, `scripts/live-checks/check541.sh`, `scripts/live-checks/check541_test.sh`, `scripts/live-checks/check542.sh`, `scripts/live-checks/check542_test.sh`, `internal/gitprov/github/checks_live_test.go` (new, `live` tag, `TestLiveGitHubChecks`, which Check 231 names and nobody wrote). Over five because each script goes with its test.
- Reuses: `write_setting` and its restore in `check540.sh`.
- Tests: the scripts' own tests, over fake commands. No agent runs a check itself.
- Command: `go test ./scripts -count=1 && go vet -tags live ./internal/gitprov/github/ && go test ./internal/cli/ -run Docs -count=1`
- Red step: `check540_test.sh` expects the switch to be written and restored.
- Depends on: L12 (what the checks measure).
- Commit: `docs(checks): the ladder's checks can run`
- Reviewer tier: opus.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | L1, L2, L5, L6, L8, L15, L16 |
| 2 | L3, L4, L7, L10 |
| 3 | L9, L11 |
| 4 | L12 |
| 5 | L13, L14 |

**Shared files.** No level holds two writers of one file.

| File | Writers (level) |
| --- | --- |
| `SECURITY.md`, `website/content/security.md` | L15 (1), L3 (2), L9 (3), L12 (4) |
| `internal/orchestrator/escalate_merge.go`, `escalate_merge_gate_test.go` | L6 (1), L10 (2) |
| `internal/cli/orchestrator_ladder_launch.go` | L8 (1), L11 (3) |
| `internal/cli/orchestrator_ladder_wire.go` | L9 (3), L12 (4) |

**Contract-first pass** (`planning.decoupling` is on). No edge is broken. The interfaces between the core and the CLI already exist (`LadderReader`, `LadderLauncher`, `BeyondReader`), so the reading, the launcher and the gate already run side by side. The remaining interface-only edges (L10 and L11 on L2, L11 on L10, L7 on L15, L10 on L16) each buy too little: a contract would add two tasks and shorten nothing.

**Edges kept:**

- L4 and L9 on L1: one getter from a small task.
- L7 on L5, L10 on L5: fields in files L5 edits.
- L7 on L15, L10 on L16: a small signature; a contract would add a task and shorten nothing.
- L3 on L15, L10 on L6: the same files.
- L10 on L2, L11 on L2 and L10: interface only, no gain from a break.
- L9 on L5, L7 and L8; L12 on L3, L6, L9, L10 and L11: behaviour, run together.
- L11 on L8, L12 on L9: the same file.
- L13 on L4 and L12, L14 on L12: they describe what those made true.

**Contract changes anticipated:** none; there is no contract.

**The graph read:** 16 tasks, 5 levels, critical path of 5 (L15, L7, L9, L12, L13; others are as long), no edge broken. Its estimate, informational and no budget reserved:

`ready in 195–780 min, no history yet for 16 tasks (16 tasks; seeds for 16; from the seeds: no history is cached on this machine yet)`

## Checks the plan takes

No new number. The owner runs, after the release: Check 231 (the CI permissions), Check 542 (the merge permission and mint), then 540, 541 and 1450. No agent runs any step of them.

## After the release

`fugaro update` is the whole upgrade; the ladder stays off. To use it, the owner turns on `escalation.enabled` and, per repository, grants and accepts Checks, Commit statuses and Administration read (D2048). L13 writes this under `### For operators`.

## Considered and declined

- **F1, a Terraform task:** the grant and variable already ship.
- **F9, walking every list:** the owner chose the main list (D5441).
- **F17, wider merge paths:** D2047 stands; L14 only adjusts the checks.
- **F19, tolerant local config:** unchanged behaviour of every local key.
- **D5452, wiring the stalled step too:** not in the spec, and it would be a second outer loop.
