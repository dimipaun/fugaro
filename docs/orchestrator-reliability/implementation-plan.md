# Orchestrator reliability: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's explicit go.

Answers that shaped it: D4970 (module order), D4971 (old breaker removed), D4972 (the judge picks the move), D4973 (ready pull requests skip the judge), D4974 (the job's own tests where there is no CI), D4976 (state stays where it is), D4977 (5 runs per task), D4978 (engines by `strength`), D4979 (split inherits approval), D4980 (landing policy), D4981 (Bitbucket merges after a re-check).

## Conventions

- Rules files: `.claude/rules/tests.md`, `.claude/rules/credentials-service.md`, and "Things that bite" in `CLAUDE.md`.
- **Always:** the named tests only; hermetic fakes; no secret-shaped literal; a changed command changes its skill and pinned documents in the same pull request.
- **Ask first:** a new setting beyond those named here; anything that changes what an existing approval covers.
- **Never:** a confirmation prompt; an edit under `.github/workflows/`; a live cloud action by an agent; a merge right for any job.
- An installation at 0.47.0 converges through `fugaro update` alone, with runs in flight. BR4, MV3, MV7 and MV8 each carry the test for their part.
- A new node or field is ignored by an older reader. No version gate.
- Slice 4 and later start only after OW1 (spec §14).

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| Work outcomes never trip a breaker | BR2, BR3 |
| One project's outage never touches another | BR3 |
| Nothing merges at a head other than the one judged | LD5, LD7, LD9 |
| Exactly one merge across a restart | LD9 |
| No job can merge | LD5 |
| A forged record never lands a security path under the default policy | LD6, I-receipt |
| The landing policy cannot be loosened by a pull request or an agent | LD1 |
| An unreadable or late judge answer never lands | MV1, MV4 |
| The judge can pick only an offered move | C-move, MV2 |
| Rigor is never changed by a move | MV2 |
| A label failure never holds dependents | LD7 |
| An upstream-pinned pull request is not landed early | LD6 |

## Slice 1: root causes

Ships alone: labels land, one bad task cannot stop a project, the log can be read.

### RC1: a long title never refuses a launch
- Acceptance: An item whose title is over `task.MaxTitleRunes` launches with the title cut to that length; the item keeps its full title (F3).
- Files: `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_title_test.go` (new).
- Interfaces: none.
- Tests: `TestLauncherCutsLongTitle*`.
- Command: `go test ./internal/cli/ -run 'LauncherCutsLongTitle' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the launch of a 168-character title is refused with "title is longer than 100 characters".
- Depends on: none.
- Commit: `fix(orchestrator): cut a long title at launch`.
- Reviewer tier: opus, independent review.

### RC2: one bad task cannot fail the cycle
- Acceptance: A launch error that belongs to one item blocks that item with a one-line reason, and the other items of the cycle still launch. A database or lease error still ends the cycle (F3).
- Files: `internal/orchestrator/tick.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/carry_item_error_test.go` (new).
- Interfaces: produces the error split `itemError` / cycle error; used by BR2, SG2.
- Tests: `TestCarryItemErrorBlocksOnlyTheItem*`, `TestCarryStoreErrorEndsTheCycle*`.
- Command: `go test ./internal/orchestrator/ -run 'CarryItemErrorBlocksOnlyTheItem|CarryStoreErrorEndsTheCycle' -count=1`.
- Red step: two approved items, the first with a refused launch: the second never launches. This is the spec §4.3 reproduction.
- Depends on: none.
- Commit: `fix(orchestrator): a refused launch blocks its item, not the project`.
- Reviewer tier: standard.

### RC3: labels resolve their host by the App ID
- Acceptance: For a repository admitted on both hosts, a call carrying a GitHub App ID resolves to GitHub and one marked for Bitbucket to Bitbucket; a call that names neither is still refused. The traced cause for `dimipaun/fugaro` (U2) is written in the pull request (F6, F7).
- Files: `internal/credsvc/labelroute.go`, `internal/credsvc/labelroute_bitbucket.go`, `internal/credsvc/labelroute_host_test.go` (new).
- Interfaces: no new wire field.
- Tests: `TestLabelHostByAppID*`, `TestLabelHostAmbiguousStaysRefused*`.
- Command: `go test ./internal/credsvc/ -run 'LabelHostByAppID|LabelHostAmbiguousStaysRefused' -count=1`.
- Red step: a listing for a repository admitted on both hosts answers 400.
- Depends on: none.
- Commit: `fix(credsvc): the label route uses the App ID to pick the host`.
- Reviewer tier: opus, independent review.

### RC4: a refused label call says why
- Acceptance: The service answers a closed reason code and writes it, with the repository, in its audit line; the client error and the daemon log carry the code (F8).
- Files: `internal/credsvc/labelroute.go`, `internal/creds/labelclient.go`, `internal/credsvc/labelroute_reason_test.go` (new), `internal/creds/labelclient_reason_test.go` (new).
- Interfaces: none.
- Tests: `TestLabelRefusalCarriesItsReason*`, `TestLabelClientKeepsReason*`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run 'LabelRefusalCarriesItsReason|LabelClientKeepsReason' -count=1`.
- Red step: the audit line of a refused call has an empty `reason`.
- Depends on: RC3 (one file: labelroute.go).
- Commit: `fix(credsvc): a refused label call names its reason`.
- Reviewer tier: opus, independent review.

### RC5: doctor reads a running daemon as running
- Acceptance: `parseLaunchdStatus` reads only the top-level `state`; nested `state = active` lines change nothing (F19).
- Files: `internal/orchestrator/service/launchd.go`, `internal/orchestrator/service/launchd_nested_state_test.go` (new).
- Interfaces: none.
- Tests: `TestLaunchdNestedStateIgnored*`.
- Command: `go test ./internal/orchestrator/service/ -run 'LaunchdNestedStateIgnored' -count=1`.
- Red step: a real `launchctl print` text with nested states parses as not running.
- Depends on: none.
- Commit: `fix(doctor): read the launch agent's own state`.
- Reviewer tier: standard.

### RC6: a log a person can read
- Acceptance: Every daemon line starts with a UTC timestamp and the project; a line identical to the last one from the same step is counted, not repeated, and the count is printed when it changes or after an hour (F5).
- Files: `internal/cli/orchestrator_log.go` (new), `internal/cli/orchestrator_run.go`, `internal/orchestrator/notify.go`, `internal/cli/orchestrator_log_test.go` (new).
- Interfaces: produces the daemon log writer.
- Tests: `TestDaemonLogStampsAndNames*`, `TestDaemonLogCollapsesRepeats*`.
- Command: `go test ./internal/cli/ ./internal/orchestrator/ -run 'DaemonLogStampsAndNames|DaemonLogCollapsesRepeats' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a notification line has no project and no time.
- Depends on: none.
- Commit: `fix(orchestrator): timestamps, the project and no repeats in the log`.
- Reviewer tier: standard.

### RC7: timeouts and spent budgets get a cause
- Acceptance: A stage timeout, a spent time budget, a missing Claude token and an unanswered owner decision each end with their own failure class instead of `unclassified` (F18). Existing classes keep their meaning.
- Files: `internal/failure/failure.go`, `internal/runner/runner.go`, `internal/runner/outcome.go`, `docs/failure-classes/design.md`, `internal/runner/failure_cause_test.go` (new).
- Interfaces: produces the classes MV2 reads.
- Tests: `TestStageTimeoutClass*`, `TestTimeBudgetClass*`, `TestMissingTokenClass*`, `TestOwnerDecisionClass*`.
- Command: `go test ./internal/runner/ ./internal/failure/ -run 'StageTimeoutClass|TimeBudgetClass|MissingTokenClass|OwnerDecisionClass' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: a timed-out implement stage ends `unclassified`.
- Depends on: none.
- Commit: `feat(runner): name the cause of timeouts and spent budgets`.
- Reviewer tier: opus, independent review.

## Slice 2: breaker and health line

Ships alone: outages recover by themselves and `fugaro watch` shows them.

### C-health: contract: the health node
- Acceptance: Types for `orchestrator/<id>/health` (last cycle, breakers by dependency, counts, items that need a person with reason and suggested action, last error), its path, a reader and a stub writer. An unknown field is ignored on read (R1).
- Files: `internal/orchestrator/health.go` (new), `internal/orchestrator/health_stub.go` (new), `internal/orchestrator/health_test.go` (new), `docs/orchestrator-reliability/contract-health.md` (new).
- Interfaces: produces `Health`, `HealthPath`, `ReadHealth`, `HealthWriter`.
- Tests: `TestHealthRoundTrip*`, `TestHealthIgnoresUnknown*`.
- Command: `go test ./internal/orchestrator/ -run 'HealthRoundTrip|HealthIgnoresUnknown' -count=1`.
- Red step: the types do not exist.
- Depends on: none.
- Commit: `feat(orchestrator): the health node's shape`.
- Reviewer tier: standard.

### BR1: the breaker itself
- Acceptance: A pure machine per dependency (`github`, `bitbucket`, `cloud-run`, `database`, `credentials-service`): closed, open, half-open with one probe. Cool-off starts at 30 s, doubles to 15 min, with jitter; a server retry time wins; a permission error probes at the maximum. It is restored from its stored form.
- Files: `internal/orchestrator/depbreaker.go` (new), `internal/orchestrator/depbreaker_test.go` (new).
- Interfaces: produces the breaker and its stored form.
- Tests: `TestDepBreaker*`.
- Command: `go test ./internal/orchestrator/ -run 'DepBreaker' -count=1`.
- Red step: the machine does not exist.
- Depends on: none.
- Commit: `feat(orchestrator): a breaker that recovers by itself`.
- Reviewer tier: standard.

### BR2: which errors count
- Acceptance: An error is sorted into dependency and kind: infrastructure, rate limit with its retry time, permission, or work. Work never counts (a failed job, a conflict, red CI, a judge's answer). An unknown error is infrastructure of the dependency that was called (R4).
- Files: `internal/orchestrator/errkind.go` (new), `internal/orchestrator/errkind_test.go` (new).
- Interfaces: produces `ErrKind(dep, err)`.
- Tests: `TestErrKind*`.
- Command: `go test ./internal/orchestrator/ -run 'ErrKind' -count=1`.
- Red step: the function does not exist.
- Depends on: none.
- Commit: `feat(orchestrator): sort errors by dependency and kind`.
- Reviewer tier: standard.

### BR3: the daemon uses the breaker
- Acceptance: Each outside call goes through its dependency's breaker, one set per project. Open: the call is held and the work stays queued. The set is saved and restored through a store seam, so it survives a restart; I-health puts the real node behind the seam. A project's open breaker changes nothing in another.
- Files: `internal/orchestrator/tick.go`, `internal/orchestrator/depbreaker_wire.go` (new), `internal/cli/orchestrator_run.go`, `internal/orchestrator/depbreaker_wire_test.go` (new).
- Interfaces: consumes BR1, BR2; produces the breaker store seam.
- Tests: `TestBreakerHoldsOnlyItsDependency*`, `TestBreakerSurvivesRestart*`, `TestBreakerIsPerProject*`, `TestWorkFailureNeverTrips*`.
- Command: `go test ./internal/orchestrator/ -run 'BreakerHoldsOnlyItsDependency|BreakerSurvivesRestart|BreakerIsPerProject|WorkFailureNeverTrips' -count=1`.
- Red step: a GitHub 502 fails the cycle and stops launches.
- Depends on: BR1 (it runs the machine); BR2 (it runs the sorter); RC2 (one file: tick.go, and the error split); RC6 (one file: orchestrator_run.go).
- Commit: `feat(orchestrator): one breaker per project and dependency`.
- Reviewer tier: standard.

### BR4: remove the old breaker
- Acceptance: Nothing counts empty or failed cycles any more and no cycle asks the breaker question. An open `breaker-tripped-*` question is closed by the daemon's first cycle after `fugaro update`, with a note. The workspace question keeps its own one-hour rule (D4971).
- Files: `internal/orchestrator/breaker.go`, `internal/orchestrator/tick.go`, `internal/orchestrator/breaker_retired_test.go` (new), `internal/cli/breaker_notice.go`, `plugin/skills/orchestrator/SKILL.md`.
- Interfaces: none.
- Tests: `TestOldBreakerQuestionClosesItself*`, `TestEmptyCyclesNeverStopWork*`, `TestWorkspaceQuestionUnchanged*`.
- Command: `go test ./internal/orchestrator/ ./internal/cli/ -run 'OldBreakerQuestionClosesItself|EmptyCyclesNeverStopWork|WorkspaceQuestionUnchanged' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: a state at 0.47.0 with an open breaker question never launches again.
- Depends on: BR3 (the new breaker must hold before the old one goes; and tick.go).
- Commit: `feat(orchestrator): remove the three-cycle breaker`.
- Reviewer tier: opus, independent review.

### BR5: reset a breaker by hand
- Acceptance: `fugaro orchestrator breaker reset <dependency>` makes the next call a probe. It asks nothing, answers in `--json`, and nothing depends on it.
- Files: `internal/cli/orchestrator_breaker.go` (new), `internal/cli/orchestrator_cmd.go`, `internal/cli/orchestrator_breaker_test.go` (new).
- Interfaces: consumes C-health.
- Tests: `TestOrchestratorBreakerReset*`.
- Command: `go test ./internal/cli/ -run 'OrchestratorBreakerReset' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the command does not exist.
- Depends on: C-health (the node it writes).
- Commit: `feat(cli): orchestrator breaker reset`.
- Reviewer tier: standard.

### BR6: the health line in watch
- Acceptance: `fugaro watch` opens with one line per project: healthy, degraded (which breaker, how long, retry in, last error) or down (lease beat older than 3 min). Items that need a person follow, with reason and action. Healthy needs a finished cycle in the last 3 minutes, not only a beat.
- Files: `internal/watch/health.go` (new), `internal/watch/source.go`, `internal/watch/render.go`, `internal/watch/build.go`, `internal/watch/health_test.go` (new).
- Interfaces: consumes C-health.
- Tests: `TestWatchHealthLine*`, `TestWatchDeadDaemonIsDown*`, `TestWatchNeedsYou*`.
- Command: `go test ./internal/watch/ -run 'WatchHealthLine|WatchDeadDaemonIsDown|WatchNeedsYou' -count=1`.
- Red step: a stale beat shows nothing in watch.
- Depends on: C-health (the node it reads).
- Commit: `feat(watch): the orchestrator health line`.
- Reviewer tier: standard.

### BR7: desktop notifications on a Mac
- Acceptance: One notification per incident: a breaker still open after its first probe, or an item that needs a person. None for "down" (R2). Off macOS it does nothing.
- Files: `internal/orchestrator/notify_desktop.go` (new), `internal/orchestrator/notify_desktop_test.go` (new), `internal/cli/orchestrator_run.go`.
- Interfaces: consumes the notifier seam.
- Tests: `TestDesktopNotifyOncePerIncident*`, `TestDesktopNotifyFixedArguments*`.
- Command: `go test ./internal/orchestrator/ -run 'DesktopNotifyOncePerIncident|DesktopNotifyFixedArguments' -count=1`.
- Red step: no desktop sink exists.
- Depends on: BR3 (it fires on that breaker's events; and orchestrator_run.go).
- Commit: `feat(orchestrator): desktop notifications on macOS`.
- Reviewer tier: standard.

### I-health: integration: health end to end
- Acceptance: The stub is deleted; the daemon writes the node each cycle, breaker set included, and reads it at start; `TestHealthEndToEnd` drives a fake 502, then recovery, then a dead daemon, and reads all three from watch.
- Files: `internal/orchestrator/health_stub.go`, `internal/orchestrator/tick.go`, `internal/cli/orchestrator_health_e2e_test.go` (new).
- Interfaces: joins BR3, BR5, BR6 and AI1.
- Tests: `TestHealthEndToEnd*`.
- Command: `go test ./internal/cli/ -run 'HealthEndToEnd' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the stub writes nothing, so watch shows no line.
- Depends on: BR3 (it wires the real side); BR4 (one file: tick.go); BR5 (it wires the real side); BR6 (it wires the real side); AI1 (it wires the real side).
- Commit: `feat(orchestrator): write health every cycle`.
- Reviewer tier: standard.

## Slice 3: deadlines, sweep, restart

Ships alone: nothing waits for ever.

### SG1: deadlines are a project setting
- Acceptance: `orchestrator.deadlines` holds one duration per state, with defaults: queued and ready 15 min, running the run's own limit plus 15 min, review 30 min, landing 15 min. `fugaro settings` lists and sets them. An older reader ignores the key.
- Files: `internal/policy/merge.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/policy/orchestrator_deadlines_test.go` (new).
- Interfaces: produces `Orchestrator.Deadlines`.
- Tests: `TestOrchestratorDeadlines*`.
- Command: `go test ./internal/policy/ ./internal/settings/ -run 'OrchestratorDeadlines' -count=1`.
- Red step: the key is unknown.
- Depends on: none.
- Commit: `feat(policy): deadlines per orchestrator state`.
- Reviewer tier: standard.

### SG2: the sweep that never just waits
- Acceptance: Each cycle, an item past its deadline is re-checked against the runs bucket, Cloud Run and the host, then corrected, retried or handed to a person with a reason. A run that ended without a record, or that the bucket has never held, is `failed` (F4).
- Files: `internal/orchestrator/sweep.go` (new), `internal/orchestrator/tick.go`, `internal/cli/orchestrator_sweep.go` (new), `internal/orchestrator/sweep_test.go` (new).
- Interfaces: consumes SG1, BR3.
- Tests: `TestSweepDeadRunFails*`, `TestSweepMissingRunFails*`, `TestSweepPassedDeadlineActs*`, `TestSweepHeldByBreakerWaits*`.
- Command: `go test ./internal/orchestrator/ -run 'SweepDeadRunFails|SweepMissingRunFails|SweepPassedDeadlineActs|SweepHeldByBreakerWaits' -count=1`.
- Red step: an item running on a run that does not exist stays `running`.
- Depends on: SG1 (the durations); I-health (one file: tick.go).
- Commit: `feat(orchestrator): deadlines and a sweep`.
- Reviewer tier: standard.

### SG3: blocked work names what blocks it
- Acceptance: `fugaro orchestrator state` and its `--json` show a queued item whose dependency needs a person as blocked by that dependency.
- Files: `internal/cli/orchestrator_state.go`, `internal/cli/orchestrator_blocked_by_test.go` (new).
- Interfaces: adds `blocked_by`.
- Tests: `TestStateNamesTheBlockingItem*`.
- Command: `go test ./internal/cli/ -run 'StateNamesTheBlockingItem' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the item reads `queued` with no cause.
- Depends on: none.
- Commit: `feat(cli): name the item a task waits on`.
- Reviewer tier: standard.

### SG4: every transition says who and why
- Acceptance: Each phase change writes one audit entry with time, reason and `actor` (daemon, person, judge). Older entries without `actor` still read.
- Files: `internal/orchestrator/audit.go`, `internal/orchestrator/patch.go`, `internal/orchestrator/audit_actor_test.go` (new).
- Interfaces: adds `Entry.Actor`.
- Tests: `TestAuditNamesTheActor*`, `TestAuditReadsOldEntries*`.
- Command: `go test ./internal/orchestrator/ -run 'AuditNamesTheActor|AuditReadsOldEntries' -count=1`.
- Red step: an entry has no actor.
- Depends on: none.
- Commit: `feat(orchestrator): the audit names the actor`.
- Reviewer tier: standard.

### SG5: restart at every step of a start
- Acceptance: A test kills the daemon before and after each write of a start and restarts it: exactly one run, correct phase. A second orchestrator on the same item starts nothing (F20).
- Files: `internal/orchestrator/restart_start_test.go` (new).
- Interfaces: tests only.
- Tests: `TestRestartDuringStart*`, `TestTwoOrchestratorsOneStart*`.
- Command: `go test ./internal/orchestrator/ -run 'RestartDuringStart|TwoOrchestratorsOneStart' -count=1`.
- Red step: it must pass on the sweep; it fails with the sweep's missing-run rule off.
- Depends on: SG2 (it tests the sweep's behaviour).
- Commit: `test(orchestrator): restart at each step of a start`.
- Reviewer tier: standard.

### OW1: owner: slices 1 to 3 hold for 72 hours
- Acceptance: Check 1620 is recorded as passed: 72 hours, two projects, no unexplained stall, GitHub access cut and restored with no reset, labels present.
- Files: `docs/gcp-live-checklist.md`.
- Interfaces: the gate for slice 4 (spec §14).
- Tests: the documents tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: n/a.
- Depends on: SG5 (the slice is finished); SG3 (the slice is finished); SG4 (the slice is finished); RC1 (it must be deployed); RC4 (it must be deployed); RC5 (it must be deployed); RC7 (it must be deployed); BR7 (it must be deployed).
- Commit: `docs(checklist): Check 1620 recorded`.
- Reviewer tier: standard.
- Owner-run: After the release that carries slices 1 to 3: `brew upgrade fugaro && fugaro update`, then 72 hours of normal use, then `fugaro watch`.

## Slice 4: landing

Starts only after OW1. Ready pull requests land.

### C-receipt: contract: the signed review receipt
- Acceptance: Request and receipt types (run, repository, pull request, head, verdict, time, signature), the route's path and refusal codes, a verifier over the service's public key, and a stub client.
- Files: `internal/creds/reviewreceipt.go` (new), `internal/creds/reviewreceipt_stub.go` (new), `internal/creds/reviewreceipt_test.go` (new), `docs/orchestrator-reliability/contract-receipt.md` (new).
- Interfaces: produces `ReviewReceipt`, `VerifyReceipt`, `ReceiptClient`.
- Tests: `TestReviewReceipt*`.
- Command: `go test ./internal/creds/ -run 'ReviewReceipt' -count=1`.
- Red step: the types do not exist.
- Depends on: OW1 (spec §14: nothing of landing starts before).
- Commit: `feat(creds): the review receipt's shape`.
- Reviewer tier: opus, independent review.

### LD1: the landing policy setting
- Acceptance: `landing.policy` in the published project policy takes `in-job`, `signed-sensitive` (default), `signed-all`, `manual`. Loosening is refused in an agent session. A `fugaro.yaml` that carries it is refused with the fix (D4980).
- Files: `internal/projectpolicy/policy.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/settings_set.go`, `internal/projectpolicy/landing_policy_test.go` (new).
- Interfaces: produces `Policy.Landing`.
- Tests: `TestLandingPolicy*`, `TestSettingsLandingPolicyLoosens*`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ -run 'LandingPolicy|SettingsLandingPolicyLoosens' -count=1`.
- Red step: the key is unknown.
- Depends on: OW1 (spec §14).
- Commit: `feat(policy): the landing policy`.
- Reviewer tier: opus, independent review.

### LD2: the service signs a review
- Acceptance: `POST /v1/review-receipt` signs only for a run identity whose ticket has purpose `review` and lists that pull request, at the head the service itself reads from the host. A coding run, another pull request, a moved head and a second ask with another verdict are refused. One audit line per ask.
- Files: `internal/credsvc/reviewreceipt.go` (new), `internal/credsvc/server.go`, `internal/credsvc/reviewreceipt_test.go` (new), `SECURITY.md`.
- Interfaces: implements C-receipt.
- Tests: `TestReceiptRefusesACodingRun*`, `TestReceiptRefusesAnotherPR*`, `TestReceiptReadsTheHead*`, `TestReceiptIsOnePerRun*`.
- Command: `go test ./internal/credsvc/ -run 'ReceiptRefusesACodingRun|ReceiptRefusesAnotherPR|ReceiptReadsTheHead|ReceiptIsOnePerRun' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the route answers 404.
- Depends on: C-receipt (the shape it serves).
- Commit: `feat(credsvc): sign a review run's verdict`.
- Reviewer tier: opus, independent review.

### LD3: the review run asks for its receipt
- Acceptance: A review run with a verdict asks for a receipt and stores it beside its record. A refusal is recorded and does not fail the review.
- Files: `internal/runner/reviewmode.go`, `internal/runner/reviewreceipt.go` (new), `internal/runner/reviewreceipt_test.go` (new), `internal/runstore/runstore.go`.
- Interfaces: consumes C-receipt.
- Tests: `TestReviewRunStoresItsReceipt*`, `TestReviewRunSurvivesARefusedReceipt*`.
- Command: `go test ./internal/runner/ -run 'ReviewRunStoresItsReceipt|ReviewRunSurvivesARefusedReceipt' -count=1`.
- Red step: a review run leaves no receipt.
- Depends on: C-receipt (the client it calls).
- Commit: `feat(runner): a review run keeps a signed receipt`.
- Reviewer tier: opus, independent review.

### LD4: read files, conflicts and reviews from the host
- Acceptance: The provider answers a pull request's changed paths at a head, whether it conflicts, and whether the host says a review is missing. A list cut short says so and is treated as touching a security path (F15).
- Files: `internal/gitprov/gitprov.go`, `internal/gitprov/github/landread.go` (new), `internal/gitprov/bitbucket/landread.go` (new), `internal/gitprov/fake/fake.go`, `internal/gitprov/github/landread_test.go` (new).
- Interfaces: produces `LandRead(ctx, number, sha)`.
- Tests: `TestLandRead*`.
- Command: `go test ./internal/gitprov/... -run 'LandRead' -count=1`.
- Red step: the method does not exist.
- Depends on: OW1 (spec §14).
- Commit: `feat(gitprov): read what landing needs from the host`.
- Reviewer tier: opus, independent review.

### LD5: merge on Bitbucket
- Acceptance: The daemon re-reads the head and merges in the next call; a moved head merges nothing. The service allows the merge call only to the orchestrator's identity: a job's run identity is refused. The gap is stated in `SECURITY.md` (D4981).
- Files: `internal/gitprov/bitbucket/escalation.go`, `internal/gitproxy/rules.go`, `internal/credsvc/bitbucketproxy.go`, `SECURITY.md`, `internal/credsvc/bitbucketproxy_merge_test.go` (new).
- Interfaces: implements `Provider.Merge` for Bitbucket.
- Tests: `TestBitbucketMergeRechecksHead*`, `TestBitbucketMergeRefusesAJob*`.
- Command: `go test ./internal/gitprov/bitbucket/ ./internal/credsvc/ ./internal/gitproxy/ -run 'BitbucketMergeRechecksHead|BitbucketMergeRefusesAJob' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: `Merge` answers `ErrMergeNoHeadPrecondition`.
- Depends on: LD2 (one file: SECURITY.md).
- Commit: `feat(bitbucket): the daemon merges after a head re-check`.
- Reviewer tier: opus, independent review.

### LD6: the landing gates
- Acceptance: A pure function of the host's read, the run's record, the policy, the receipt and the dependencies answers land, wait, needs-review, conflict or needs-person, with one reason. No checks on the host: the run's recorded pass on that head counts. A security path under `signed-sensitive` with no valid receipt never lands. An unreleased upstream never lands (R7).
- Files: `internal/orchestrator/landgate.go` (new), `internal/orchestrator/landgate_test.go` (new).
- Interfaces: consumes LD4's read, LD1's value, C-receipt.
- Tests: `TestLandGate*`.
- Command: `go test ./internal/orchestrator/ -run 'LandGate' -count=1`.
- Red step: the function does not exist.
- Depends on: LD1 (the policy type); LD4 (the read's type); C-receipt (the receipt type).
- Commit: `feat(orchestrator): the landing gates`.
- Reviewer tier: opus, independent review.

### LD7: the daemon lands
- Acceptance: A ready item is landed in steps: intent, gates, head re-read, merge at that head, `done`. One landing at a time per repository and base. After a restart the host is asked first, so a merged pull request is never merged twice. A label failure is retried and never undoes `done`.
- Files: `internal/orchestrator/land.go` (new), `internal/orchestrator/tick.go`, `internal/cli/orchestrator_land.go` (new), `internal/cli/orchestrator_run.go`, `internal/orchestrator/land_test.go` (new).
- Interfaces: consumes LD6, the merge mint; produces the landing step.
- Tests: `TestLandMergesOnceAtTheHead*`, `TestLandHeadMoved*`, `TestLandOneAtATime*`, `TestLandLabelFailureKeepsDone*`.
- Command: `go test ./internal/orchestrator/ -run 'LandMergesOnceAtTheHead|LandHeadMoved|LandOneAtATime|LandLabelFailureKeepsDone' -count=1`.
- Red step: a ready item stays in `review`.
- Depends on: LD6 (it acts on the gates' answer).
- Commit: `feat(orchestrator): land ready pull requests`.
- Reviewer tier: opus, independent review.

### LD8: the daemon gets a signed review
- Acceptance: When the gates answer needs-review, the daemon launches one review run at that head, waits for its receipt, verifies it and returns to the gates. A review that does not ship hands the item to a person until `next-move` exists.
- Files: `internal/orchestrator/landreview.go` (new), `internal/orchestrator/land.go`, `internal/cli/orchestrator_land_review.go` (new), `internal/orchestrator/landreview_test.go` (new).
- Interfaces: consumes C-receipt, LD7.
- Tests: `TestLandReviewLaunchedOnce*`, `TestLandReviewForgedReceiptRefused*`.
- Command: `go test ./internal/orchestrator/ -run 'LandReviewLaunchedOnce|LandReviewForgedReceiptRefused' -count=1`.
- Red step: a security-path pull request waits for ever.
- Depends on: LD7 (it extends the landing step; and land.go).
- Commit: `feat(orchestrator): ask for a signed review`.
- Reviewer tier: opus, independent review.

### I-receipt: integration: a signed review lands a pull request
- Acceptance: The stub client is deleted. `TestSignedReviewLands` runs service, review run and daemon against fakes: a real receipt lands; a receipt written into the bucket by a coding run does not.
- Files: `internal/creds/reviewreceipt_stub.go`, `internal/cli/orchestrator_signed_review_e2e_test.go` (new).
- Interfaces: joins LD2, LD3, LD6 and LD8.
- Tests: `TestSignedReviewLands*`, `TestForgedReceiptNeverLands*`.
- Command: `go test ./internal/cli/ -run 'SignedReviewLands|ForgedReceiptNeverLands' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the stub's receipt fails verification.
- Depends on: OW1 (spec §14); LD2 (it wires the real side); LD3 (it wires the real side); LD6 (it wires the real side); LD8 (it wires the real side).
- Commit: `feat(orchestrator): signed reviews end to end`.
- Reviewer tier: opus, independent review.

### LD9: restart at every step of a landing
- Acceptance: A test kills the daemon at each step of a landing, on both hosts, and restarts it: exactly one merge, correct final phase.
- Files: `internal/orchestrator/restart_land_test.go` (new).
- Interfaces: tests only.
- Tests: `TestRestartDuringLanding*`.
- Command: `go test ./internal/orchestrator/ -run 'RestartDuringLanding' -count=1`.
- Red step: it fails with the ask-the-host-first rule off.
- Depends on: LD8 (it tests the finished landing step); LD5 (it covers Bitbucket's merge).
- Commit: `test(orchestrator): restart at each step of a landing`.
- Reviewer tier: standard.

### LD10: the rules people read
- Acceptance: `CLAUDE.md`, the `landing` skill and `SECURITY.md` say what the daemon lands by itself under each policy value and what a receipt proves; the skill's "never on a security path without the person's word" is limited to landings by hand.
- Files: `CLAUDE.md`, `plugin/skills/landing/SKILL.md`, `SECURITY.md`, `website/content/security.md`.
- Interfaces: none.
- Tests: the documents tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`.
- Red step: n/a: documents.
- Depends on: I-receipt (it describes shipped behaviour); LD5 (one file: SECURITY.md).
- Commit: `docs(landing): what the daemon lands by itself`.
- Reviewer tier: opus, independent review.

## Slice 5: the next move

Not-ready pull requests move forward.

### C-move: contract: the judge's brief and answer
- Acceptance: Version 2 of the brief (facts, offered moves, findings, last failure, diff) and of the answer (move, engine step, reason, blocking issues, follow-ups, split pieces), their schema, and a decoder that refuses a move not offered. Version 1 records still read.
- Files: `schemas/merge-judge.schema.json`, `internal/runstore/mergejudge_v2.go` (new), `internal/runstore/mergejudge_v2_stub.go` (new), `internal/runstore/mergejudge_v2_test.go` (new), `docs/orchestrator-reliability/contract-move.md` (new).
- Interfaces: produces `MoveBrief`, `MoveAnswer`, `DecodeMove`.
- Tests: `TestMoveAnswer*`, `TestMoveBrief*`.
- Command: `go test ./internal/runstore/ ./schemas/ -run 'MoveAnswer|MoveBrief' -count=1`.
- Red step: the types do not exist.
- Depends on: OW1 (spec §14).
- Commit: `feat(runstore): the next-move brief and answer`.
- Reviewer tier: opus, independent review.

### MV1: the judge answers with a move
- Acceptance: The `merge-judge` stage reads a version 2 brief, marks pull request text as untrusted, runs with no tools, and records the move. An unreadable answer is recorded as such and is never a landing.
- Files: `internal/runner/mergejudge.go`, `internal/recipe/catalog/merge-judge.yaml`, `internal/runner/mergejudge_move_test.go` (new).
- Interfaces: consumes C-move.
- Tests: `TestJudgeMove*`, `TestJudgeHasNoTools*`, `TestJudgeUnreadableNeverLands*`.
- Command: `go test ./internal/runner/ -run 'JudgeMove|JudgeHasNoTools|JudgeUnreadableNeverLands' -count=1`.
- Red step: a version 2 brief is refused.
- Depends on: C-move (the shapes it reads and writes).
- Commit: `feat(runner): the merge judge picks the next move`.
- Reviewer tier: opus, independent review.

### MV2: which moves are allowed
- Acceptance: A pure function answers either a move that needs no judge, or the list offered to it (reconciliation, "The next move"). A higher engine is the next `strength` in the project's catalog; with none, that option is absent (D4978). Rigor never changes.
- Files: `internal/orchestrator/moves.go` (new), `internal/orchestrator/moves_test.go` (new).
- Interfaces: consumes C-move.
- Tests: `TestMoves*`.
- Command: `go test ./internal/orchestrator/ -run 'Moves' -count=1`.
- Red step: the function does not exist.
- Depends on: C-move (the move names); RC7 (the failure classes it reads).
- Commit: `feat(orchestrator): compute the allowed moves`.
- Reviewer tier: opus, independent review.

### MV3: an approval covers a task, up to a limit
- Acceptance: `orchestrator.runs_per_task` (default 5) replaces the fixed two for new approvals; an approval given earlier keeps the two it was given for. Judge, review and rebase runs count. At the limit the item goes to a person (D4977).
- Files: `internal/orchestrator/state.go`, `internal/orchestrator/launch.go`, `internal/policy/merge.go`, `internal/settings/registry.go`, `internal/orchestrator/approval_limit_test.go` (new).
- Interfaces: produces the limit MV5 and MV6 check.
- Tests: `TestApprovalLimit*`, `TestOldApprovalKeepsTwo*`.
- Command: `go test ./internal/orchestrator/ ./internal/policy/ -run 'ApprovalLimit|OldApprovalKeepsTwo' -count=1`.
- Red step: a third run is refused.
- Depends on: OW1 (spec §14); LD1 (one file: registry.go).
- Commit: `feat(orchestrator): runs per task`.
- Reviewer tier: opus, independent review.

### MV4: the daemon asks the judge
- Acceptance: For an item with no code-only move, the daemon writes the brief from host-read facts, launches one judge run per head, and reads its answer. No answer: one retry, then a person. The answer and its facts are stored.
- Files: `internal/orchestrator/judge.go` (new), `internal/cli/orchestrator_judge.go` (new), `internal/orchestrator/judge_test.go` (new).
- Interfaces: consumes C-move, MV2.
- Tests: `TestJudgeAskedOncePerHead*`, `TestJudgeRetriesOnceThenPerson*`.
- Command: `go test ./internal/orchestrator/ -run 'JudgeAskedOncePerHead|JudgeRetriesOnceThenPerson' -count=1`.
- Red step: a stalled item waits with nobody asked.
- Depends on: MV2 (it needs the computed list); LD7 (it is offered only what the landing step did not take).
- Commit: `feat(orchestrator): ask the judge for the next move`.
- Reviewer tier: opus, independent review.

### MV5: rework, restart, rebase, retry
- Acceptance: Each move becomes one launch under the item's approval: a follow-up with the blocking issues and last failure in its brief, a fresh run, a `rebase` run, or the same run again. The resident launcher admits an engine only when it is the one the stored move names. Every attempt records its engine and cost.
- Files: `internal/orchestrator/move_launch.go` (new), `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_followup.go`, `internal/orchestrator/followup_launch.go`, `internal/cli/orchestrator_move_launch_test.go` (new).
- Interfaces: consumes C-move, MV3.
- Tests: `TestMoveLaunch*`, `TestResidentAdmitsOnlyTheMovesEngine*`.
- Command: `go test ./internal/cli/ ./internal/orchestrator/ -run 'MoveLaunch|ResidentAdmitsOnlyTheMovesEngine' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a follow-up that names an engine is refused.
- Depends on: C-move (the move it acts on); MV3 (the limit it spends); RC1 (one file: orchestrator_launcher.go).
- Commit: `feat(orchestrator): launch the chosen move`.
- Reviewer tier: opus, independent review.

### MV6: split a task
- Acceptance: A split files 2 to 5 pieces that share the parent's approval and what is left of its limit, stay within its footprint, cannot split again, and replace the parent for its dependents (D4979).
- Files: `internal/orchestrator/move_split.go` (new), `internal/orchestrator/move_split_test.go` (new).
- Interfaces: consumes C-move, MV3.
- Tests: `TestSplitInheritsTheApproval*`, `TestSplitOnce*`, `TestSplitStaysInScope*`.
- Command: `go test ./internal/orchestrator/ -run 'SplitInheritsTheApproval|SplitOnce|SplitStaysInScope' -count=1`.
- Red step: the pieces wait for an approval.
- Depends on: C-move (the pieces' shape); MV3 (the limit it divides).
- Commit: `feat(orchestrator): split a task under its approval`.
- Reviewer tier: opus, independent review.

### I-move: integration: a stalled pull request moves
- Acceptance: The stub is deleted and the step is wired into the cycle. `TestStalledItemMoves` drives each move against fakes, and one chain from a failed first run to `done`.
- Files: `internal/runstore/mergejudge_v2_stub.go`, `internal/orchestrator/tick.go`, `internal/cli/orchestrator_run.go`, `internal/cli/orchestrator_move_e2e_test.go` (new).
- Interfaces: joins MV1, MV2, MV4, MV5 and MV6.
- Tests: `TestStalledItemMoves*`.
- Command: `go test ./internal/cli/ -run 'StalledItemMoves' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the stub always answers "ask a person".
- Depends on: OW1 (spec §14); MV1 (it wires the real side); MV2 (it wires the real side); MV4 (it wires the real side); MV5 (it wires the real side); MV6 (it wires the real side).
- Commit: `feat(orchestrator): the next-move step`.
- Reviewer tier: opus, independent review.

### MV7: delete the ladder
- Acceptance: `Tick.Ladder`, `Tick.Stalled`, their files in `internal/orchestrator` and the triage's merge path are gone; the engine picker stays. Stored `escalation` data still reads (R6).
- Files: `internal/orchestrator/escalate_*.go`, `internal/orchestrator/stalled_tick.go`, `internal/orchestrator/triage.go`, `internal/orchestrator/tick.go`, `internal/stalled/**`.
- Interfaces: none.
- Tests: `TestTickHasNoLadder*`, `TestOldEscalationStillReads*`.
- Command: `go test ./internal/orchestrator/ -run 'TickHasNoLadder|OldEscalationStillReads' -count=1`.
- Red step: the fields still exist.
- Depends on: I-move (the replacement must work first; and tick.go).
- Commit: `refactor(orchestrator): delete the unused ladder`.
- Reviewer tier: opus, independent review.

### MV8: retire the escalation settings
- Acceptance: The ladder's settings and `fugaro escalation` views that read them are retired; `fugaro update` drops the keys from the published policy and says so in one line.
- Files: `internal/cli/escalation.go`, `internal/localcfg/escalation.go`, `internal/digest/escalation.go`, `internal/cli/settings_set.go`, `internal/cli/escalation_retired_test.go` (new).
- Interfaces: none.
- Tests: `TestEscalationSettingsRetired*`.
- Command: `go test ./internal/cli/ ./internal/localcfg/ -run 'EscalationSettingsRetired' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: update keeps the keys.
- Depends on: MV7 (nothing may read them).
- Commit: `refactor(settings): retire the ladder's settings`.
- Reviewer tier: standard.

## Slice 6: agent interface

AI1 can ship with slice 2.

### AI1: health for agents
- Acceptance: `fugaro orchestrator health --json` answers healthy, degraded, down or absent, with breakers, last error and items that need a person. It returns in seconds and exits 0 whenever it could read.
- Files: `internal/cli/orchestrator_health.go` (new), `internal/cli/orchestrator_health_test.go` (new), `internal/cli/orchestrator_cmd.go`.
- Interfaces: consumes C-health.
- Tests: `TestOrchestratorHealthJSON*`.
- Command: `go test ./internal/cli/ -run 'OrchestratorHealthJSON' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the command does not exist.
- Depends on: C-health (the node it reads); BR5 (one file: orchestrator_cmd.go).
- Commit: `feat(cli): orchestrator health`.
- Reviewer tier: standard.

### AI2: submit, pause, resume, land
- Acceptance: `fugaro orchestrator submit`, `pause`, `resume` and `land` take a task, return at once with its ID in `--json`, and wait for nothing. Submitting the same task again returns the first one. `land` asks for the landing step; it skips no gate.
- Files: `internal/cli/orchestrator_tasks.go` (new), `internal/cli/orchestrator_tasks_test.go` (new), `internal/cli/orchestrator_cmd.go`, `internal/orchestrator/patch.go`.
- Interfaces: writes typed patches.
- Tests: `TestOrchestratorSubmitTwice*`, `TestOrchestratorLandSkipsNoGate*`, `TestOrchestratorPauseResume*`.
- Command: `go test ./internal/cli/ -run 'OrchestratorSubmitTwice|OrchestratorLandSkipsNoGate|OrchestratorPauseResume' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the commands do not exist.
- Depends on: AI1 (one file: orchestrator_cmd.go); SG4 (one file: patch.go); LD7 (`land` needs the landing step).
- Commit: `feat(cli): hand tasks to the orchestrator`.
- Reviewer tier: opus, independent review.

### AI3: the skills tell agents
- Acceptance: The `orchestrator` and `working` skills say: check health first; hand work over when healthy; tell the user at once when not; never take over a task a present daemon holds; orchestrate directly only when it is absent.
- Files: `plugin/skills/orchestrator/SKILL.md`, `plugin/skills/working/SKILL.md`.
- Interfaces: consumes AI1, AI2.
- Tests: the plugin's command and flag tests.
- Command: `go test ./plugin/ -run 'Skill' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the plugin test fails on a named command that does not exist.
- Depends on: AI2 (it names those commands); BR4 (one file: the orchestrator skill).
- Commit: `docs(plugin): agents are clients of the daemon`.
- Reviewer tier: opus, independent review.

### OW2: owner: a chain of three lands by itself
- Acceptance: Checks 1621 to 1623 are recorded as passed.
- Files: `docs/gcp-live-checklist.md`.
- Interfaces: closes spec §13.
- Tests: the documents tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: n/a.
- Depends on: AI3 (the last behaviour); MV8 (the last behaviour); LD9 (the last behaviour); LD10 (the last behaviour).
- Commit: `docs(checklist): Checks 1621 to 1623 recorded`.
- Reviewer tier: standard.
- Owner-run: After the release that carries slices 4 to 6: `brew upgrade fugaro && fugaro update`, then the steps of Checks 1621 to 1623.

## Parallel execution

Tasks in one level can run at once. Six slices, fifteen levels; the two long waits are OW1 (72 hours of real use) and the review of each security task.

| Level | Tasks |
| --- | --- |
| 1 | RC1, RC2, RC3, RC5, RC6, RC7, C-health, BR1, BR2, SG1, SG3, SG4 |
| 2 | RC4, BR3, BR5, BR6 |
| 3 | BR4, BR7, AI1 |
| 4 | I-health |
| 5 | SG2 |
| 6 | SG5 |
| 7 | OW1 |
| 8 | C-receipt, LD1, LD4, C-move |
| 9 | LD2, LD3, LD6, MV1, MV2, MV3 |
| 10 | LD5, LD7, MV5, MV6 |
| 11 | LD8, MV4, AI2 |
| 12 | I-receipt, LD9, I-move, AI3 |
| 13 | LD10, MV7 |
| 14 | MV8 |
| 15 | OW2 |

**Critical path** (15 tasks, weight 33): BR1 → BR3 → BR4 → I-health → SG2 → SG5 → OW1 → C-receipt → LD6 → LD7 → MV4 → I-move → MV7 → MV8 → OW2. Twelve edges are broken and 46 kept; six tasks are added. The path's weight falls only from 34 to 33: `tick.go` and the owner's gate set the pace, and the contracts mostly widen the levels.

**Must be sequential:** `tick.go` is one file with many writers, so RC2, BR3, BR4, I-health, SG2, LD7, I-move and MV7 follow one another. OW1 separates slices 1 to 3 from the rest by the owner's rule.

### Shared files

No level holds two writers of one file.

| File | Writers, in order |
| --- | --- |
| `SECURITY.md` | LD2 → LD5 → LD10 |
| `docs/gcp-live-checklist.md` | OW1 → OW2 |
| `internal/cli/orchestrator_cmd.go` | BR5 → AI1 → AI2 |
| `internal/cli/orchestrator_launcher.go` | RC1 → MV5 |
| `internal/cli/orchestrator_run.go` | RC6 → BR3 → BR7 → LD7 → I-move |
| `internal/cli/settings_set.go` | LD1 → MV8 |
| `internal/creds/reviewreceipt_stub.go` | C-receipt → I-receipt |
| `internal/credsvc/labelroute.go` | RC3 → RC4 |
| `internal/orchestrator/health_stub.go` | C-health → I-health |
| `internal/orchestrator/land.go` | LD7 → LD8 |
| `internal/orchestrator/launch.go` | RC2 → MV3 |
| `internal/orchestrator/patch.go` | SG4 → AI2 |
| `internal/orchestrator/tick.go` | RC2 → BR3 → BR4 → I-health → SG2 → LD7 → I-move → MV7 |
| `internal/policy/merge.go` | SG1 → MV3 |
| `internal/runstore/mergejudge_v2_stub.go` | C-move → I-move |
| `internal/settings/registry.go` | SG1 → LD1 → MV3 |
| `plugin/skills/orchestrator/SKILL.md` | BR4 → AI3 |
| `schemas/settings.schema.json` | SG1 → LD1 |

### Dependencies broken

| Contract | Instead of | Re-joined by |
| --- | --- | --- |
| C-health | BR5, BR6 and AI1 waiting for BR3 | I-health |
| C-receipt | LD3, LD6 and LD8 waiting for LD2 | I-receipt |
| C-move | MV2 and MV4 waiting for MV1; MV5 and MV6 waiting for MV4 | I-move |

### Dependencies kept

Every kept edge has its reason in its task. They are of three kinds: one file with two writers; behaviour the next task tests or acts on (the breaker before the old one goes, the sweep before its restart test, the gates before the landing step); and the owner's gate, OW1.

No contract change is anticipated. A change to C-receipt would reach LD2, LD3, LD6 and LD8; to C-move, MV1, MV2, MV4, MV5 and MV6; to C-health, BR5, BR6 and AI1.

## The estimate

``

It is informational and reserves no budget.

## Checks

Run by the owner. No agent runs any step.

| Check | Measures | Task |
| --- | --- | --- |
| 1620 | 72 hours, two projects, no unexplained stall; GitHub access cut and restored with no reset; labels on the pull requests | OW1 |
| 1621 | A chain of three tasks goes from start to landed with nobody acting | OW2 |
| 1622 | A pull request on a security path lands only after a signed review | OW2 |
| 1623 | A ready pull request on Bitbucket is merged by the daemon | OW2 |

## After a deploy

`fugaro update`, and nothing else. It closes an open breaker question (BR4) and drops the ladder's settings (MV8). The Bitbucket merge may need a wider permission on the installation's Bitbucket credential (U3). If it does, LD5 must make `fugaro update` say so in one line and leave Bitbucket pull requests waiting for a person until then.

## Considered and declined

- **Connecting the ladder as built**: it decides by hours and counts, not by cause (D4972).
- **Signing the in-job review**: the agent shares the runner's user, so it could sign too (F12).
- **A move to Firestore**: a rewrite that fixes nothing here (D4976).
- **A desktop notification when the daemon is down**: nothing suitable is running to send it (R2).
