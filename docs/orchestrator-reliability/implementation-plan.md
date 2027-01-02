# Orchestrator reliability: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's explicit go.

Answers that shaped it: D4970 (module order), D4971 (old breaker removed), D4972 (the judge picks the move), D4973 (ready pull requests skip the judge), D4974 (the job's own tests where there is no CI), D4976 (state stays where it is), D4977 (5 runs per task), D4978 (engines by `strength`), D4979 (split inherits approval), D4980 (landing policy), D4981 (Bitbucket merges after a re-check).

## Conventions

- Rules files: `.claude/rules/tests.md`, `.claude/rules/credentials-service.md`, and "Things that bite" in `CLAUDE.md`.
- **Always:** the named tests only; hermetic fakes; no secret-shaped literal; a changed command changes its skill and pinned documents in the same pull request.
- **Ask first:** a new setting beyond those named here; anything that changes what an existing approval covers.
- **Never:** a confirmation prompt; an edit under `.github/workflows/`; a live cloud action by an agent; a merge right for any job.
- An installation at 0.47.0 converges through `fugaro update` alone, with runs in flight. BR4, ST0, MV3, MV7 and MV8 each carry the test for their part.
- **New data** goes in a top-level policy key, in the health node, or in state version 8 (ST0). Never in the policy's `orchestrator` block (F23).
- A changed command regenerates `website/content/cli-reference.md` with `go run ./internal/clidoc`.
- **"Every node"** in an acceptance line means the state node, each imported plan and the backlog, with a plan-node test.
- Existing tests that pin a behaviour a task changes move in that task, beside its listed files.
- A task that lists more than five files does so for registration points: a schema, a golden file, a generated page, a rule file. MV7 and MV8 are deletions.
- Slice 4 and later start only after OW1 (spec §14).

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| Work outcomes never trip a breaker | BR2, BR3 |
| One project's outage never touches another | BR3 |
| Nothing merges at a head other than the one judged, except the gap of D4981 | LD5, LD7, LD9 |
| Exactly one merge across a restart | LD9 |
| No job gains a merge right from this plan (F26) | LD5 |
| A pull request moved to another base does not land, except the gap of T3 | LD5, LD6, LD12 |
| Checks that cannot be read never land | LD4, LD6 |
| A review or judge brief rewritten by another run never counts | LD2, LD3, MV4, LD12 |
| A record cannot point the daemon at another pull request | LD5, LD6 |
| Nothing lands by default before the safeguards pass | LD1, LD10 |
| A publish never drops a landing setting | LD1, MV9, SG1 |
| Only the owner gives the person's word | AI2 |
| A policy or state change never breaks a run in flight | SG1, LD1, MV9, ST0 |
| An outage never blocks an approved item | RC2 |
| A forged record never lands a security path under the default policy | LD6, LD12 |
| The landing policy cannot be loosened by a pull request or an agent | LD1 |
| An unreadable or late judge answer never lands | MV1, MV4 |
| The judge can pick only an offered move | MV0, MV2 |
| Rigor is never changed by a move | MV2 |
| A label failure never holds dependents | LD7 |
| An upstream-pinned pull request is not landed early | LD6 |

## Slice 1: root causes

Ships alone: labels land, one bad task cannot stop a project, the log can be read.

### RC1: a long title never refuses a launch
- Acceptance: An item whose title is over `task.MaxTitleRunes` launches with the title cut to that length; the item keeps its full title, and a re-issue compares the stored task with the cut title (F3).
- Files: `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_title_test.go` (new).
- Interfaces: none.
- Tests: `TestLauncherCutsLongTitle*`, `TestReissueAcceptsTheCutTitle*`.
- Command: `go test ./internal/cli/ -run 'LauncherCutsLongTitle|ReissueAcceptsTheCutTitle' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the launch of a 168-character title is refused with "title is longer than 100 characters".
- Depends on: none.
- Commit: `fix(orchestrator): cut a long title at launch`.
- Reviewer tier: opus, independent review.

### RC2: one bad task cannot fail the cycle
- Acceptance: A launch refused for what the item says (its title or its stored task is not valid) blocks that item with a one-line reason, and the others still launch. Every other error, a full project and an unknown one included, ends the cycle as today, so an outage never blocks an approved item (F3).
- Files: `internal/orchestrator/tick.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/carry_item_error_test.go` (new), `internal/cli/orchestrator_launcher.go`.
- Interfaces: produces the item-refusal type.
- Tests: `TestCarryItemErrorBlocksOnlyTheItem*`, `TestCarryUnknownErrorEndsTheCycle*`, `TestFullProjectBlocksNoItem*`.
- Command: `go test ./internal/orchestrator/ -run 'CarryItemErrorBlocksOnlyTheItem|CarryUnknownErrorEndsTheCycle|FullProjectBlocksNoItem' -count=1`.
- Red step: two approved items, the first with a refused launch: the second never launches. This is the spec §4.3 reproduction.
- Depends on: RC1 (one file: orchestrator_launcher.go, which marks the refusal).
- Commit: `fix(orchestrator): a refused launch blocks its item, not the project`.
- Reviewer tier: standard.

### RC3: labels resolve their host by the App ID
- Acceptance: For a repository admitted on both hosts, a call with an App ID resolves to GitHub and one with an empty App ID to Bitbucket, which is what an empty one already means to the client (F6, F7).
- Files: `internal/credsvc/labelroute.go`, `internal/credsvc/labelroute_bitbucket.go`, `internal/credsvc/labelroute_host_test.go` (new).
- Interfaces: no new wire field.
- Tests: `TestLabelHostByAppID*`, `TestLabelHostEmptyAppIDIsBitbucket*`.
- Command: `go test ./internal/credsvc/ -run 'LabelHostByAppID|LabelHostEmptyAppIDIsBitbucket' -count=1`.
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
- Acceptance: A stage timeout ends with the existing class `stage_timeout`, which nothing writes today; a spent time budget and a missing Claude token get new classes (F18). An older reader shows a class it does not know as `unclassified`.
- Files: `internal/failure/failure.go`, `internal/runner/runner.go`, `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `docs/failure-classes/design.md`, `internal/runner/failure_cause_test.go` (new).
- Interfaces: produces the classes MV2 reads.
- Tests: `TestStageTimeoutClass*`, `TestTimeBudgetClass*`, `TestMissingTokenClass*`, `TestFailureClass*`.
- Command: `go test ./internal/runner/ ./internal/failure/ ./schemas/ -run 'StageTimeoutClass|TimeBudgetClass|MissingTokenClass|FailureClass' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: a timed-out implement stage ends `unclassified`.
- Depends on: none.
- Commit: `feat(runner): name the cause of timeouts and spent budgets`.
- Reviewer tier: opus, independent review.

### RC8: label the items of every node
- Acceptance: Items of an imported plan and of the backlog get their labels like those of the state node (F22). The cause for `dimipaun/fugaro` (U2) is traced and written in the pull request.
- Files: `internal/orchestrator/tick.go`, `internal/orchestrator/label_every_node_test.go` (new).
- Interfaces: none.
- Tests: `TestLabelsReachPlanNodes*`.
- Command: `go test ./internal/orchestrator/ -run 'LabelsReachPlanNodes' -count=1`.
- Red step: a plan node's item is never labelled.
- Depends on: RC2 (one file: tick.go).
- Commit: `fix(orchestrator): label plan and backlog items`.
- Reviewer tier: standard.

### CK1: write the owner's checks
- Acceptance: Checks 1620 to 1625 have a section each, with exact commands and what passes. Check 542, the merge permission, comes first in Check 1621.
- Files: `docs/gcp-live-checklist.md`.
- Interfaces: read by OW1 and OW2.
- Tests: the documents tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`.
- Red step: n/a: documents.
- Depends on: none.
- Commit: `docs(checklist): Checks 1620 to 1625`.
- Reviewer tier: standard.

## Slice 2: breaker and health line

Ships alone: outages recover by themselves and `fugaro watch` shows them.

### HL0: the health node's shape
- Acceptance: Types for `orchestrator/<id>/health` (last cycle, breakers by dependency, counts, items that need a person with reason and suggested action, last error, refused re-issues per item), its path, the reset request beside it, a reader and a writer interface. An unknown field is ignored on read (R1).
- Files: `internal/orchestrator/health.go` (new), `internal/orchestrator/health_test.go` (new), `docs/orchestrator-reliability/health-node.md` (new).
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
- Acceptance: An error is sorted into dependency and kind: infrastructure, rate limit with its retry time, permission, or work. Work never counts (a failed job, a conflict, red CI, a judge's answer). The launcher, the merge read, the label calls and the run lister tag each error with the dependency that raised it; one launch touches four. An untagged error counts against none and is logged (R4).
- Files: `internal/orchestrator/errkind.go` (new), `internal/cli/orchestrator_launcher.go`, `internal/orchestrator/errkind_test.go` (new), `internal/cli/orchestrator_mergeread.go`, `internal/cli/orchestrator_labels.go`, `internal/cli/orchestrator_runlister.go`.
- Interfaces: produces `DepError` and `ErrKind(err)`.
- Tests: `TestErrKind*`, `TestLauncherTagsDependency*`, `TestReadersTagTheirDependency*`.
- Command: `go test ./internal/orchestrator/ ./internal/cli/ -run 'ErrKind|LauncherTagsDependency|ReadersTagTheirDependency' -count=1`.
- Red step: the function does not exist.
- Depends on: RC2 (one file: orchestrator_launcher.go).
- Commit: `feat(orchestrator): sort errors by dependency and kind`.
- Reviewer tier: standard.

### BR3: the daemon uses the breaker
- Acceptance: Each outside call goes through its dependency's breaker, one set per project. Open: the call is held and the work stays queued. The set is saved and restored through a store seam, so it survives a restart; HL1 puts the real node behind the seam. A project's open breaker changes nothing in another. A GitHub outage seen only by reads opens the breaker too.
- Files: `internal/orchestrator/tick.go`, `internal/orchestrator/depbreaker_wire.go` (new), `internal/cli/orchestrator_run.go`, `internal/orchestrator/depbreaker_wire_test.go` (new).
- Interfaces: consumes BR1, BR2; produces the breaker store seam.
- Tests: `TestBreakerHoldsOnlyItsDependency*`, `TestBreakerSurvivesRestart*`, `TestBreakerIsPerProject*`, `TestWorkFailureNeverTrips*`.
- Command: `go test ./internal/orchestrator/ -run 'BreakerHoldsOnlyItsDependency|BreakerSurvivesRestart|BreakerIsPerProject|WorkFailureNeverTrips' -count=1`.
- Red step: a GitHub 502 fails the cycle and stops launches.
- Depends on: BR1 (it runs the machine); BR2 (it runs the sorter); RC8 (one file: tick.go); RC2 (the item-refusal type); RC6 (one file: orchestrator_run.go).
- Commit: `feat(orchestrator): one breaker per project and dependency`.
- Reviewer tier: standard.

### BR4: the daemon drops the old breaker
- Acceptance: Nothing counts empty or failed cycles and no cycle asks the breaker question. The daemon closes an open `breaker-tripped-*` question at its first cycle on the new release, with a note; that one question is the only one waiting on a person it may close. The workspace question keeps its one-hour rule (D4971).
- Files: `internal/orchestrator/breaker.go`, `internal/orchestrator/tick.go`, `internal/orchestrator/patch.go`, `internal/cli/orchestrator_run.go`, `internal/orchestrator/breaker_retired_test.go` (new).
- Interfaces: none.
- Tests: `TestOldBreakerQuestionClosesItself*`, `TestEmptyCyclesNeverStopWork*`, `TestWorkspaceQuestionUnchanged*`, `TestDaemonClosesNoOtherQuestion*`.
- Command: `go test ./internal/orchestrator/ ./internal/cli/ -run 'OldBreakerQuestionClosesItself|EmptyCyclesNeverStopWork|WorkspaceQuestionUnchanged|DaemonClosesNoOtherQuestion' -count=1`.
- Red step: a state at 0.47.0 with an open breaker question never launches again.
- Depends on: BR3 (the new breaker must hold before the old one goes; and tick.go).
- Commit: `feat(orchestrator): remove the three-cycle breaker`.
- Reviewer tier: opus, independent review.

### BR5: reset a breaker by hand
- Acceptance: `fugaro orchestrator breaker reset <dependency>` writes a reset request beside the health node, which a running daemon reads at its next cycle, so the next call is a probe. It asks nothing, answers in `--json`, and nothing depends on it.
- Files: `internal/cli/orchestrator_breaker.go` (new), `internal/cli/orchestrator_cmd.go`, `schemas/orchestrator-output.schema.json`, `website/content/cli-reference.md`, `internal/cli/orchestrator_breaker_test.go` (new).
- Interfaces: consumes HL0.
- Tests: `TestOrchestratorBreakerReset*`.
- Command: `go test ./internal/cli/ -run 'OrchestratorBreakerReset' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the command does not exist.
- Depends on: HL0 (the node it writes).
- Commit: `feat(cli): orchestrator breaker reset`.
- Reviewer tier: standard.

### BR6: the health line in watch
- Acceptance: `fugaro watch` opens with one line for its project: healthy, degraded (which breaker, how long, retry in, last error) or down (lease beat older than 3 min, or no lease while the health node or open items exist). Absent means neither exists. Items that need a person or are blocked follow, with reason and action. `--json` carries the same. Healthy needs a finished cycle in the last 3 minutes, not only a beat.
- Files: `internal/watch/health.go` (new), `internal/watch/source.go`, `internal/watch/render.go`, `internal/watch/build.go`, `internal/watch/json.go`, `internal/cli/watch.go`, `internal/watch/health_test.go` (new).
- Interfaces: consumes HL0.
- Tests: `TestWatchHealthLine*`, `TestWatchDeadDaemonIsDown*`, `TestWatchNeedsYou*`.
- Command: `go test ./internal/watch/ ./internal/cli/ -run 'WatchHealthLine|WatchDeadDaemonIsDown|WatchNeedsYou' -count=1`.
- Red step: a stale beat shows nothing in watch.
- Depends on: HL0 (the node it reads).
- Commit: `feat(watch): the orchestrator health line`.
- Reviewer tier: standard.

### BR7: desktop notifications on a Mac
- Acceptance: One notification per incident: a breaker still open after its first probe, or an item that needs a person. None for "down" (R2). Off macOS it does nothing.
- Files: `internal/orchestrator/notify_desktop.go` (new), `internal/orchestrator/notify_desktop_test.go` (new), `internal/cli/orchestrator_run.go`.
- Interfaces: consumes the notifier seam.
- Tests: `TestDesktopNotifyOncePerIncident*`, `TestDesktopNotifyFixedArguments*`.
- Command: `go test ./internal/orchestrator/ -run 'DesktopNotifyOncePerIncident|DesktopNotifyFixedArguments' -count=1`.
- Red step: no desktop sink exists.
- Depends on: BR4 (one file: orchestrator_run.go; it fires on BR3's events).
- Commit: `feat(orchestrator): desktop notifications on macOS`.
- Reviewer tier: standard.

### BR8: what people read about the breaker
- Acceptance: `doctor`, the brief line, `orchestrator answer` and the skill describe the new breaker and no longer tell anyone to answer a question to restart work.
- Files: `internal/orchestrator/summary.go`, `internal/cli/breaker_notice.go`, `internal/cli/orchestrator_patch.go`, `plugin/skills/orchestrator/SKILL.md`, `plugin/orchestrator_skill_test.go`, `website/content/cli-reference.md`.
- Interfaces: none.
- Tests: `TestBreakerNotice*`, `TestOrchestratorSkill*`.
- Command: `go test ./internal/cli/ ./plugin/ ./internal/orchestrator/ -run 'BreakerNotice|OrchestratorSkill' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the skill still names the breaker question.
- Depends on: BR4 (it describes the change); BR5 (it names the reset command; and cli-reference.md).
- Commit: `docs(orchestrator): describe the new breaker`.
- Reviewer tier: opus, independent review.

### HL1: health end to end
- Acceptance: The daemon writes the node each cycle, breaker set included, and reads it at start; `TestHealthEndToEnd` drives a fake 502, then recovery, then a dead daemon, and reads all three from watch. A reset request written while the daemon runs takes effect at its next cycle.
- Files: `internal/orchestrator/tick.go`, `internal/cli/orchestrator_run.go`, `internal/cli/orchestrator_health_e2e_test.go` (new).
- Interfaces: joins BR3, BR5, BR6 and AI1.
- Tests: `TestHealthEndToEnd*`.
- Command: `go test ./internal/cli/ -run 'HealthEndToEnd' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: nothing writes the node, so watch shows no line.
- Depends on: BR3 (it wires the real side); BR4 (one file: tick.go); BR7 (one file: orchestrator_run.go); BR5 (it wires the real side); BR6 (it wires the real side); AI1 (it wires the real side).
- Commit: `feat(orchestrator): write health every cycle`.
- Reviewer tier: standard.

## Slice 3: deadlines, sweep, restart

Ships alone: nothing waits for ever.

### SG1: deadlines are a project setting
- Acceptance: A new top-level policy key, `orchestrator_deadlines`, holds one duration per state: ready 15 min, running the run's own limit plus 15 min, review 30 min, landing 15 min. It is not inside the `orchestrator` block, which an older reader refuses whole (F23). A run in flight at 0.47.0 still reads the policy. `fugaro settings` sets it, and a publish from a machine that does not state it keeps it.
- Files: `internal/projectpolicy/policy.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/projectpolicy/orchestrator_deadlines_test.go` (new), `internal/cli/project_cmd.go`, `internal/cli/testdata/writer_gaps.golden`, `internal/cli/settings_set.go`.
- Interfaces: produces `Policy.OrchestratorDeadlines`.
- Tests: `TestOrchestratorDeadlines*`, `TestOlderReaderKeepsThePolicy*`, `TestPublishKeepsDeadlines*`.
- Command: `go test ./internal/projectpolicy/ ./internal/settings/ ./internal/cli/ -run 'OrchestratorDeadlines|OlderReaderKeepsThePolicy|PublishKeepsDeadlines' -count=1`.
- Red step: the key is unknown.
- Depends on: none.
- Commit: `feat(policy): deadlines per orchestrator state`.
- Reviewer tier: standard.

### SG2: the sweep that never just waits
- Acceptance: Each cycle, in every node, an item past its deadline is checked against the runs bucket, Cloud Run and the host. Recovery under the same run ID goes first; after 3 refused re-issues the item is `failed`. An execution that cannot be read past the deadline goes to a person (F4). Until landing ships, an overdue `review` item is only re-read and shown, never moved; a bump keeps its own timetable (R7). Work held by a breaker, a cap, a full project, a pause or another orchestrator's claim is not overdue; health names what holds it. A ready item past its deadline with none of these goes to a person. The re-issue count is kept in the health node.
- Files: `internal/orchestrator/sweep.go` (new), `internal/orchestrator/tick.go`, `internal/cli/orchestrator_sweep.go` (new), `internal/cli/orchestrator_run.go`, `internal/orchestrator/sweep_test.go` (new).
- Interfaces: consumes SG1, BR3.
- Tests: `TestSweepAbandonsAfterThreeReissues*`, `TestSweepUnreadableExecution*`, `TestSweepReviewOnlyReports*`, `TestSweepReachesPlanNodes*`, `TestSweepHeldWorkIsNotOverdue*`, `TestSweepCountSurvivesRestart*`.
- Command: `go test ./internal/orchestrator/ -run 'SweepAbandonsAfterThreeReissues|SweepUnreadableExecution|SweepReviewOnlyReports|SweepReachesPlanNodes|SweepHeldWorkIsNotOverdue|SweepCountSurvivesRestart' -count=1`.
- Red step: an item whose re-issue is refused for ever stays `running`.
- Depends on: SG1 (the durations); HL1 (one file: tick.go).
- Commit: `feat(orchestrator): deadlines and a sweep`.
- Reviewer tier: standard.

### SG3: blocked work names what blocks it
- Acceptance: `fugaro orchestrator state` and its `--json` show a queued item whose dependency needs a person as blocked by that dependency.
- Files: `internal/cli/orchestrator_state.go`, `schemas/orchestrator-output.schema.json`, `internal/cli/orchestrator_blocked_by_test.go` (new).
- Interfaces: adds `blocked_by`.
- Tests: `TestStateNamesTheBlockingItem*`.
- Command: `go test ./internal/cli/ -run 'StateNamesTheBlockingItem' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the item reads `queued` with no cause.
- Depends on: AI1 (one file: orchestrator-output.schema.json).
- Commit: `feat(cli): name the item a task waits on`.
- Reviewer tier: standard.

### SG4: every transition says who and why
- Acceptance: Each phase change writes one audit entry with time, reason and `actor` (daemon, person, judge); its ID holds the attempt, so a repeated change keeps both lines. A person's approve, cancel or patch writes one too. Older entries still read.
- Files: `internal/orchestrator/audit.go`, `internal/orchestrator/tick.go`, `schemas/orchestrator-output.schema.json`, `internal/orchestrator/audit_actor_test.go` (new), `internal/cli/orchestrator_patch.go`.
- Interfaces: adds `Entry.Actor`.
- Tests: `TestAuditNamesTheActor*`, `TestAuditReadsOldEntries*`.
- Command: `go test ./internal/orchestrator/ -run 'AuditNamesTheActor|AuditReadsOldEntries' -count=1`.
- Red step: an entry has no actor.
- Depends on: SG2 (one file: tick.go); SG3 (one file: orchestrator-output.schema.json).
- Commit: `feat(orchestrator): the audit names the actor`.
- Reviewer tier: standard.

### SG5: restart at every step of a start
- Acceptance: A test kills the daemon before and after each write of a start and restarts it: exactly one run, correct phase. A second orchestrator on the same item starts nothing (F20).
- Files: `internal/orchestrator/restart_start_test.go` (new).
- Interfaces: tests only.
- Tests: `TestRestartDuringStart*`, `TestTwoOrchestratorsOneStart*`.
- Command: `go test ./internal/orchestrator/ -run 'RestartDuringStart|TwoOrchestratorsOneStart' -count=1`.
- Red step: none fails today for one orchestrator: it pins what exists. Moving the intent write after the launch makes it fail.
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
- Depends on: CK1 (the steps it follows); RC3 (it must be deployed); BR8 (it must be deployed); SG5 (the slice is finished); SG4 (the slice is finished); RC1 (it must be deployed); RC4 (it must be deployed); RC5 (it must be deployed); RC7 (it must be deployed); BR7 (it must be deployed).
- Commit: `docs(checklist): Check 1620 recorded`.
- Reviewer tier: standard.
- Owner-run: After the release that carries slices 1 to 3: `brew upgrade fugaro && fugaro update`, then 72 hours of normal use, then `fugaro watch`.

## Slice 4: landing

Starts only after OW1. Ready pull requests land.

### ST0: the state for landing and moves
- Acceptance: State version 8: an intent has a `kind` (run, follow-up, rebase, review, judge, land) and an engine; an intent also keeps the base branch and the digest of the task the daemon wrote; an item has its landing step, last move, runs left, `split_from`, the person's `land` word with the head it was given for, and the footprint of its plan task. The new fields move no approval digest. New edges: failed or blocked to review, review to queued, blocked to done. `fugaro update` raises the version after it has deployed the credentials service; until then the daemon reads and writes version 7 and the older service keeps working. No approval other than 2, no new intent kind and no move is written while the version is 7. Every approval survives (F23).
- Files: `internal/orchestrator/state.go`, `internal/orchestrator/validate.go`, `schemas/orchestrator-state.schema.json`, `internal/orchestrator/state_v8_test.go` (new), `docs/orchestrator-reliability/state-v8.md` (new), `internal/orchestrator/planimport.go`, `internal/cli/update.go`.
- Interfaces: produces the fields every later task stores.
- Tests: `TestMigrateV7KeepsApprovals*`, `TestDaemonKeepsV7UntilUpdate*`, `TestStateV8*`, `TestOrchestratorState*`.
- Command: `go test ./internal/orchestrator/ ./schemas/ -run 'MigrateV7KeepsApprovals|DaemonKeepsV7UntilUpdate|StateV8|OrchestratorState' -count=1`.
- Red step: the fields are refused by `decodeStrict`.
- Depends on: OW1 (spec §14: nothing of landing starts before).
- Commit: `feat(orchestrator): state version 8`.
- Reviewer tier: opus, independent review.

### ST1: the daemon commits every kind of run
- Acceptance: The patch layer commits each intent kind under its own rule, a bump unchanged. The task is prepared before the intent is committed, so base and digest are in it from the start, and a crash between the two starts nothing. The resident launcher starts a run only as its intent says: kind, pull request, recipe, engine, base and digest. A finished review or judge run never changes the item's phase (F28).
- Files: `internal/orchestrator/patch.go`, `internal/orchestrator/intent.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/runview.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_intent_kinds_test.go` (new).
- Interfaces: consumes ST0; used by LD7, LD8, MV4, MV5.
- Tests: `TestIntentKind*`, `TestResidentAdmitsOnlyTheIntent*`, `TestJudgeRunNeverFinishesTheItem*`, `TestCrashBeforeTheIntent*`.
- Command: `go test ./internal/orchestrator/ ./internal/cli/ -run 'IntentKind|ResidentAdmitsOnlyTheIntent|JudgeRunNeverFinishesTheItem|CrashBeforeTheIntent' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a review run is refused by `residentRunIsTheItems`.
- Depends on: ST0 (the fields).
- Commit: `feat(orchestrator): intents for every kind of run`.
- Reviewer tier: opus, independent review.

### ST2: the service holds a run to its intent
- Acceptance: The credentials service looks an intent up in every node. A run ID that an open intent names starts only as that intent says, whoever asks. The orchestrator always needs an intent; a person's own run needs none.
- Files: `internal/credsvc/identity_orchestrated.go`, `internal/credsvc/launch.go`, `internal/identitywire/wire.go`, `internal/cli/credentials_serve.go`, `internal/credsvc/identity_intent_test.go` (new).
- Interfaces: consumes ST0.
- Tests: `TestTicketMatchesTheIntent*`, `TestLauncherCannotTakeTheDaemonsRunID*`, `TestServiceSeesPlanNodeIntents*`, `TestPersonsOwnReviewNeedsNoIntent*`.
- Command: `go test ./internal/credsvc/ ./internal/cli/ -run 'TicketMatchesTheIntent|LauncherCannotTakeTheDaemonsRunID|ServiceSeesPlanNodeIntents|PersonsOwnReviewNeedsNoIntent' -count=1`.
- Red step: a plan item's intent is not found.
- Depends on: ST0 (the fields); LD3 (one file: credsvc/launch.go; and the digest it compares).
- Commit: `feat(credsvc): hold a run to its intent`.
- Reviewer tier: opus, independent review.

### LD1: the landing policy setting
- Acceptance: A new top-level policy key, `landing_policy`: `in-job`, `signed-sensitive`, `signed-all`, `manual`. Until LD10 the default is `manual`, so nothing lands by itself before its safeguards exist. An unknown or unreadable value reads as `manual`. Loosening is refused in an agent session and when publishing, and so is dropping the key; an unset key is compared as its default. A `fugaro.yaml` that carries it is refused with the fix (D4980). `fugaro settings` sets it, and a publish from a machine that does not state it keeps it.
- Files: `internal/projectpolicy/policy.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/init_policy_publish.go`, `internal/config/config.go`, `internal/projectpolicy/landing_policy_test.go` (new), `internal/cli/project_cmd.go`, `internal/cli/testdata/writer_gaps.golden`, `internal/cli/settings_set.go`.
- Interfaces: produces `Policy.LandingPolicy`.
- Tests: `TestLandingPolicy*`, `TestSettingsLandingPolicyLoosens*`, `TestPublishKeepsLandingPolicy*`, `TestUnsetIsTheDefaultWhenLoosening*`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ ./internal/config/ -run 'LandingPolicy|SettingsLandingPolicyLoosens|PublishKeepsLandingPolicy|UnsetIsTheDefaultWhenLoosening' -count=1`.
- Red step: the key is unknown.
- Depends on: OW1 (spec §14).
- Commit: `feat(policy): the landing policy`.
- Reviewer tier: opus, independent review.

### LD2: the daemon can verify a signed review
- Acceptance: The daemon calls the existing `/v1/review/verify`, which now also admits the orchestrator identity. It is admitted as the orchestrator, not added to the verifier list. A signature counts only when the run is the one the intent names and repository, pull request, head and base all match. **Approving this task is the owner's go for the wider route**.
- Files: `internal/credsvc/verdict.go`, `internal/cli/orchestrator_verify.go` (new), `internal/credsvc/verdict_orchestrator_test.go` (new), `internal/cli/orchestrator_verify_test.go` (new), `internal/runner/reviewartifact.go`, `.claude/rules/credentials-service.md`.
- Interfaces: reuses `runner.VerifyReviewArtifact`.
- Tests: `TestVerifyAdmitsTheOrchestrator*`, `TestDaemonRefusesAnotherRunsReview*`, `TestDaemonRefusesAnotherBase*`.
- Command: `go test ./internal/credsvc/ ./internal/cli/ -run 'VerifyAdmitsTheOrchestrator|DaemonRefusesAnotherRunsReview|DaemonRefusesAnotherBase' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the service refuses the daemon's call.
- Depends on: OW1 (spec §14).
- Commit: `feat(credsvc): the orchestrator verifies signed reviews`.
- Reviewer tier: opus, independent review.

### LD3: a task cannot change after its launch
- Acceptance: The service puts the digest of the `task.json` it checked into the run identity; the runner refuses a task with another digest at bootstrap, and the signed artifact carries the digest, which `orchestrator_verify.go` compares with the bytes the daemon wrote: a rewrite before the service's read is caught there. A run launched by the release behind carries none and still runs (F25).
- Files: `internal/credsvc/launch.go`, `internal/credsvc/verdict.go`, `internal/identitywire/wire.go`, `internal/runner/runner.go`, `internal/runner/task_digest_test.go` (new), `internal/cli/orchestrator_verify.go`, `internal/credsvc/launch_start.go`, `internal/runner/reviewartifact.go`, `internal/budget/token/token.go`.
- Interfaces: none.
- Tests: `TestTaskDigest*`, `TestArtifactCarriesTaskDigest*`.
- Command: `go test ./internal/runner/ ./internal/credsvc/ -run 'TaskDigest|ArtifactCarriesTaskDigest' -count=1`.
- Red step: a rewritten task runs.
- Depends on: LD2 (one file: verdict.go).
- Commit: `feat(credsvc): bind a run to the task it was launched with`.
- Reviewer tier: opus, independent review.

### LD4: read files, conflicts and reviews from the host
- Acceptance: The provider answers a pull request's base, head branch, author and fork state, changed paths read by commit from base to head (a rename's old path too), conflict state, missing reviews, and checks at a head. Checks have four answers: pass, fail, pending, none; a read that fails is an error and never "none" (F15, F24). A list cut short says so and counts as touching a security path. "None" also says whether the base branch's recent commits have checks.
- Files: `internal/gitprov/gitprov.go`, `internal/gitprov/github/landread.go` (new), `internal/gitprov/bitbucket/landread.go` (new), `internal/gitprov/fake/fake.go`, `internal/gitprov/github/landread_test.go` (new).
- Interfaces: produces `LandRead(ctx, number, sha)`.
- Tests: `TestLandRead*`.
- Command: `go test ./internal/gitprov/... -run 'LandRead' -count=1`.
- Red step: the method does not exist.
- Depends on: OW1 (spec §14).
- Commit: `feat(gitprov): read what landing needs from the host`.
- Reviewer tier: opus, independent review.

### LD11: the service allows the reads landing needs
- Acceptance: The orchestrator may read a pull request's files, base, conflict state and checks on both hosts, and `fugaro.yaml` at the base branch. On GitHub this is a permission set of the orchestrator's own: read access to pull requests, checks, commit statuses and **the whole repository's contents**, which the last two reads need. The coordinator's set does not change. **Approving this task is the owner's go for the wider reads**. A GitHub App without checks, commit statuses or administration read is named by `doctor` and `fugaro update` in one line, and `docs/git-providers.md` lists all three (F24, F30).
- Files: `internal/credsvc/githubread.go`, `internal/credsvc/bitbucketproxy_person.go`, `internal/cli/doctor_render.go`, `internal/credsvc/landread_route_test.go` (new), `internal/gitproxy/rules.go`, `SECURITY.md`, `website/content/security.md`, `.claude/rules/credentials-service.md`, `internal/gitprov/github/installcheck.go`, `docs/git-providers.md`.
- Interfaces: used at run time by LD4's read.
- Tests: `TestLandReadRoute*`, `TestDoctorNamesMissingPermissions*`, `TestCoordinatorReadSetUnchanged*`.
- Command: `go test ./internal/credsvc/ ./internal/cli/ -run 'LandReadRoute|DoctorNamesMissingPermissions|CoordinatorReadSetUnchanged' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the file list is refused on Bitbucket.
- Depends on: OW1 (spec §14); LD2 (one file: the credentials rule).
- Commit: `feat(credsvc): reads for landing`.
- Reviewer tier: opus, independent review.

### MV9: the runs-per-task setting
- Acceptance: A new top-level policy key, `orchestrator_runs_per_task`, default 5. Raising it is refused in an agent session and when publishing; an unset key is compared as 5 (D4977). `fugaro settings` sets it, and a publish from a machine that does not state it keeps it.
- Files: `internal/projectpolicy/policy.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/init_policy_publish.go`, `internal/projectpolicy/runs_per_task_test.go` (new), `internal/cli/project_cmd.go`, `internal/cli/testdata/writer_gaps.golden`, `internal/cli/settings_set.go`.
- Interfaces: produces `Policy.RunsPerTask`.
- Tests: `TestRunsPerTask*`, `TestPublishKeepsRunsPerTask*`, `TestUnsetIsTheDefaultWhenRaising*`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ -run 'RunsPerTask|PublishKeepsRunsPerTask|UnsetIsTheDefaultWhenRaising' -count=1`.
- Red step: the key is unknown.
- Depends on: LD1 (one file: policy.go).
- Commit: `feat(policy): runs per task`.
- Reviewer tier: opus, independent review.

### MV3: an approval covers a task, up to a limit
- Acceptance: A new approval stores the project's limit; an earlier one, and any written while the state is version 7, keeps two. Every kind of run counts, and a parent and its split pieces share one count. A piece inherits the parent's approval through its own op, which only the daemon's split may use. The blind retry after a failure stays at one, whatever the limit. At the limit the item goes to a person (D4977).
- Files: `internal/orchestrator/validate.go`, `internal/orchestrator/patch.go`, `internal/orchestrator/patch_plan.go`, `internal/orchestrator/intent.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/approval_limit_test.go` (new), `internal/cli/orchestrator_patch.go`.
- Interfaces: produces the limit MV5 and MV6 spend.
- Tests: `TestApprovalLimit*`, `TestOldApprovalKeepsTwo*`, `TestBlindRetryStaysAtOne*`, `TestPiecesShareOneCount*`, `TestOnlyASplitInherits*`.
- Command: `go test ./internal/orchestrator/ -run 'ApprovalLimit|OldApprovalKeepsTwo|BlindRetryStaysAtOne|PiecesShareOneCount|OnlyASplitInherits' -count=1`.
- Red step: an approval of 5 is refused by the validator.
- Depends on: MV9 (the setting); ST1 (one file: patch.go; and the kinds it counts).
- Commit: `feat(orchestrator): an approval covers a task`.
- Reviewer tier: opus, independent review.

### LD5: merge on Bitbucket
- Acceptance: One service call re-reads head and base and then merges; a moved head or base, a fork, a branch that is not the run's or an author that is not Fugaro merges nothing. It is rate-limited per repository and audited, as the GitHub mint is. Only the orchestrator identity may make it: job, review, build, person, coordinator and verifier callers are refused. The gap is stated in `SECURITY.md` (D4981). **Approving this task is the owner's go for the new route**.
- Files: `internal/gitprov/bitbucket/escalation.go`, `internal/gitprov/bitbucket/escalation_test.go`, `internal/credsvc/bitbucketmerge.go` (new), `internal/credsvc/bitbucketmerge_test.go` (new), `SECURITY.md`, `website/content/security.md`, `.claude/rules/credentials-service.md`.
- Interfaces: implements `Provider.Merge` for Bitbucket.
- Tests: `TestBitbucketMergeRechecksHeadAndBase*`, `TestBitbucketMergeRefusesEveryOtherCaller*`.
- Command: `go test ./internal/gitprov/bitbucket/ ./internal/credsvc/ -run 'BitbucketMergeRechecksHeadAndBase|BitbucketMergeRefusesEveryOtherCaller' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: `Merge` answers `ErrMergeNoHeadPrecondition`.
- Depends on: LD4 (the read its adapter shares); LD11 (one file: SECURITY.md).
- Commit: `feat(bitbucket): the daemon merges after a head re-check`.
- Reviewer tier: opus, independent review.

### LD6: the landing gates
- Acceptance: A pure function of the host's read, the record's outcome (`ready`, not the phase), the policy, the signed review and the dependencies answers land, wait, needs-review, conflict or needs-person, with one reason. `ready` counts only at the head the run pushed (`PushedHead`), and the `land` word only at the head it was given for. The base must be the one the intent stored; an intent from before version 8 has none, so its pull request goes to a person once, naming why. The pull request's branch, author and fork state must be the run's. Checks "none" count as the run's recorded pass only where the base branch has none either; otherwise wait, then a person. Checks unreadable: never lands. Security paths are `sensitivity.Floor` plus the project's and the repository's `security:` rows read at the base; rows that cannot be read count as a security path. `Floor` gains `bitbucket-pipelines.yml` and the landing code itself: `internal/gitprov/**`, `internal/projectpolicy/**`, `internal/identitywire/**`, the orchestrator's command files, the review artifact and the judge stage. The person's `land` word is an input, which AI2 writes. An unreleased upstream never lands (R7).
- Files: `internal/orchestrator/landgate.go` (new), `internal/orchestrator/landgate_test.go` (new), `internal/orchestrator/sensitivity/floor.go`.
- Interfaces: consumes LD4's read, LD1's value.
- Tests: `TestLandGate*`, `TestLandGateUnreadableChecks*`, `TestLandGateRetargetedBase*`, `TestLandGateStrangersPR*`, `TestLandGateHeadPushedAfterTheRun*`, `TestLandGateWordAtAnotherHead*`, `TestLandGateMigratedIntent*`, `TestLandGateNoneWhereBaseHasChecks*`, `TestLandGateUnreadableSecurityRows*`, `TestLandGateDraftInReview*`.
- Command: `go test ./internal/orchestrator/ -run 'LandGate|LandGateUnreadableChecks|LandGateRetargetedBase|LandGateStrangersPR|LandGateHeadPushedAfterTheRun|LandGateWordAtAnotherHead|LandGateMigratedIntent|LandGateNoneWhereBaseHasChecks|LandGateUnreadableSecurityRows|LandGateDraftInReview' -count=1`.
- Red step: the function does not exist.
- Depends on: ST0 (the stored base and word); LD1 (the policy type); LD4 (the read's type); LD2 (the verified review's type).
- Commit: `feat(orchestrator): the landing gates`.
- Reviewer tier: opus, independent review.

### LD7: the daemon lands
- Acceptance: A ready item of any node is landed in steps: intent, gates, head and base re-read, merge at that head, `done`. One landing at a time per repository and base. After a restart the host is asked first, so a merged pull request is never merged twice. A label failure is retried and never undoes `done`. A host refusal goes to a person with the host's reason (R3), and so does a conflict until MV11. The landing and review deadlines now act; a pending check is not overdue. A merge token refused by its own rate limit waits; one refused for a missing permission goes to a person naming it. The old triage and the decision agent skip an item this step handles. Each step writes its audit entry.
- Files: `internal/orchestrator/land.go` (new), `internal/orchestrator/tick.go`, `internal/cli/orchestrator_land.go` (new), `internal/cli/orchestrator_run.go`, `internal/orchestrator/land_test.go` (new), `internal/orchestrator/sweep.go`.
- Interfaces: consumes LD6, the merge mint; produces the landing step.
- Tests: `TestLandMergesOnceAtTheHead*`, `TestLandReachesPlanNodes*`, `TestLandHeadMoved*`, `TestLandOneAtATime*`, `TestLandLabelFailureKeepsDone*`, `TestLandHostRefusal*`, `TestLandMintRateLimitWaits*`, `TestTriageSkipsLandingItems*`, `TestLandHeadAwayAndBack*`, `TestSweepLandingDeadline*`.
- Command: `go test ./internal/orchestrator/ -run 'LandMergesOnceAtTheHead|LandReachesPlanNodes|LandHeadMoved|LandOneAtATime|LandLabelFailureKeepsDone|LandHostRefusal|LandMintRateLimitWaits|TriageSkipsLandingItems|LandHeadAwayAndBack|SweepLandingDeadline' -count=1`.
- Red step: a ready item stays in `review`.
- Depends on: LD6 (it acts on the gates' answer); LD11 (the service must serve the reads); ST1 (the landing intent).
- Commit: `feat(orchestrator): land ready pull requests`.
- Reviewer tier: opus, independent review.

### LD8: the daemon gets a signed review
- Acceptance: When the gates answer needs-review, the daemon launches one review run at that head under its own intent, waits, verifies the signature and returns to the gates. A review that does not ship hands the item to a person until `next-move` exists.
- Files: `internal/orchestrator/landreview.go` (new), `internal/orchestrator/land.go`, `internal/cli/orchestrator_land_review.go` (new), `internal/cli/orchestrator_run.go`, `internal/orchestrator/landreview_test.go` (new).
- Interfaces: consumes LD2, LD7.
- Tests: `TestLandReviewLaunchedOnce*`, `TestLandReviewCountsAgainstTheLimit*`.
- Command: `go test ./internal/orchestrator/ -run 'LandReviewLaunchedOnce|LandReviewCountsAgainstTheLimit' -count=1`.
- Red step: a security-path pull request waits for ever.
- Depends on: LD7 (it extends the landing step; and land.go); MV3 (a review run spends the limit); LD3 (a signature with no task binding must never count); ST2 (the service must admit the review run).
- Commit: `feat(orchestrator): ask for a signed review`.
- Reviewer tier: opus, independent review.

### LD12: a signed review lands a pull request, end to end
- Acceptance: `TestSignedReviewLands` runs service, review run and daemon against fakes. None of these lands: a signature written by a coding run, another run's genuine review, a pull request moved to another base, a review task rewritten before the service reads it, a run ID started first by a launcher, another person's pull request, an unreadable check.
- Files: `internal/cli/orchestrator_signed_review_e2e_test.go` (new).
- Interfaces: tests only.
- Tests: `TestSignedReviewLands*`, `TestForgedReviewNeverLands*`.
- Command: `go test ./internal/cli/ -run 'SignedReviewLands|ForgedReviewNeverLands' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: each forgery lands with its own check removed.
- Depends on: LD8 (the finished step); LD3 (the task digest).
- Commit: `test(orchestrator): signed reviews end to end`.
- Reviewer tier: opus, independent review.

### LD9: restart and rivals at every step of a landing
- Acceptance: A test kills the daemon at each step of a landing, on both hosts, and restarts it: one merge, correct final phase. Two orchestrators on one item: one merge (spec test 11).
- Files: `internal/orchestrator/restart_land_test.go` (new).
- Interfaces: tests only.
- Tests: `TestRestartDuringLanding*`, `TestTwoOrchestratorsOneLanding*`.
- Command: `go test ./internal/orchestrator/ -run 'RestartDuringLanding|TwoOrchestratorsOneLanding' -count=1`.
- Red step: it fails with the ask-the-host-first rule off.
- Depends on: LD8 (it tests the finished landing step); LD5 (it covers Bitbucket's merge).
- Commit: `test(orchestrator): restart at each step of a landing`.
- Reviewer tier: standard.

### LD10: turn landing on, and the rules people read
- Acceptance: The default policy becomes `signed-sensitive`; a stored value is untouched. `CLAUDE.md`, the `landing` skill and `SECURITY.md` say what the daemon lands by itself under each policy value, what a signature proves, that a job's own token can merge wherever the daemon's can (F26), and that GitHub too has a short gap in which a pull request can be moved to another base; the skill's "never on a security path without the person's word" is limited to landings by hand.
- Files: `CLAUDE.md`, `plugin/skills/landing/SKILL.md`, `SECURITY.md`, `website/content/security.md`, `internal/projectpolicy/policy.go`, `internal/projectpolicy/landing_default_test.go` (new).
- Interfaces: none.
- Tests: `TestLandingPolicyDefault*`, `TestDocs*`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ ./plugin/ -run 'LandingPolicyDefault|Docs' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the default is `manual`.
- Depends on: LD12 (the safeguards must pass first); LD9 (the safeguards must pass first); MV9 (one file: policy.go); LD5 (one file: SECURITY.md).
- Commit: `feat(landing): signed-sensitive is the default`.
- Reviewer tier: opus, independent review.

## Slice 5: the next move

Not-ready pull requests move forward.

### MV0: the judge's brief and answer
- Acceptance: A new document, `next-move`, beside `merge-judge`, which stays as it is: the brief (facts, offered moves, findings, last failure, diff), the answer (move, engine step, reason, blocking issues, follow-ups, split pieces). The decoder refuses a move that was not offered.
- Files: `schemas/next-move.schema.json` (new), `internal/runstore/nextmove.go` (new), `internal/runstore/nextmove_test.go` (new), `docs/orchestrator-reliability/next-move.md` (new).
- Interfaces: produces `MoveBrief`, `MoveAnswer`, `DecodeMove`.
- Tests: `TestNextMove*`.
- Command: `go test ./internal/runstore/ ./schemas/ -run 'NextMove' -count=1`.
- Red step: the types do not exist.
- Depends on: OW1 (spec §14).
- Commit: `feat(runstore): the next-move brief and answer`.
- Reviewer tier: opus, independent review.

### MV1: the judge answers with a move
- Acceptance: The `merge-judge` stage given a `next-move` brief judges at the task's rigor, within the stage's time and token limits, with no tools, and has its answer, with the digest of its brief, signed by the existing sign route; a run with no pull request is still refused a signature. Pull request text is marked untrusted. The record holds the answer; an unreadable one is recorded as such and is never a landing. Its cost is an ordinary run's.
- Files: `internal/runner/mergejudge.go`, `internal/runner/prompts.go`, `internal/credsvc/verdict.go`, `internal/recipe/catalog/merge-judge.yaml`, `internal/runstore/runstore.go`, `schemas/result.schema.json`, `internal/runner/nextmove_stage_test.go` (new).
- Interfaces: consumes MV0.
- Tests: `TestNextMoveStage*`, `TestJudgeHasNoTools*`, `TestJudgeUnreadableNeverLands*`, `TestJudgeAnswerIsSigned*`.
- Command: `go test ./internal/runner/ ./internal/credsvc/ -run 'NextMoveStage|JudgeHasNoTools|JudgeUnreadableNeverLands|JudgeAnswerIsSigned' -count=1`.
- Red step: a `next-move` brief is refused.
- Depends on: MV0 (the shapes it reads and writes); LD3 (one file: verdict.go).
- Commit: `feat(runner): the merge judge picks the next move`.
- Reviewer tier: opus, independent review.

### MV2: which moves are allowed
- Acceptance: A pure function answers either a move that needs no judge, or the list offered to it (reconciliation, "The next move"). A higher engine is the next `strength` in the project's catalog; a run with no engine, or one with no strength, counts as below the lowest (D4573); with no engine defined, that option is absent (D4978). A failed run that left no pull request has nothing to judge: code restarts it on the next engine, or the same one where there is none, while the limit allows, then asks a person. A stage timeout is a failure of the work, so it goes to the judge. A reached cap offers only a person. Rigor never changes.
- Files: `internal/orchestrator/moves.go` (new), `internal/orchestrator/moves_test.go` (new).
- Interfaces: consumes MV0.
- Tests: `TestMoves*`, `TestMovesWithNoPullRequest*`, `TestMovesNoEngineIsBelowTheLowest*`.
- Command: `go test ./internal/orchestrator/ -run 'Moves|MovesWithNoPullRequest|MovesNoEngineIsBelowTheLowest' -count=1`.
- Red step: the function does not exist.
- Depends on: MV0 (the move names); RC7 (the failure classes it reads).
- Commit: `feat(orchestrator): compute the allowed moves`.
- Reviewer tier: opus, independent review.

### MV4: the daemon asks the judge
- Acceptance: For an item of any node with no code-only move, the daemon writes the brief from host-read facts, launches one judge run per head, and accepts only an answer signed for that run, over the brief it wrote, naming a move on its own stored list. None, or one it cannot verify: one retry, then a person. A job image too old for the brief is not a failure: the item waits for the next rebuild and health says so. Answer and facts are stored.
- Files: `internal/orchestrator/judge.go` (new), `internal/cli/orchestrator_judge.go` (new), `internal/orchestrator/judge_test.go` (new).
- Interfaces: consumes MV0, MV2.
- Tests: `TestJudgeAskedOncePerHead*`, `TestJudgeRetriesOnceThenPerson*`, `TestJudgeForgedAnswerRefused*`, `TestJudgeRewrittenBriefRefused*`, `TestJudgeOldImageWaits*`, `TestJudgeReachesPlanNodes*`.
- Command: `go test ./internal/orchestrator/ -run 'JudgeAskedOncePerHead|JudgeRetriesOnceThenPerson|JudgeForgedAnswerRefused|JudgeRewrittenBriefRefused|JudgeOldImageWaits|JudgeReachesPlanNodes' -count=1`.
- Red step: a stalled item waits with nobody asked.
- Depends on: MV2 (it needs the computed list); LD8 (it takes only what the landing step left; and the review launch it copies).
- Commit: `feat(orchestrator): ask the judge for the next move`.
- Reviewer tier: opus, independent review.

### MV5: rework, restart, rebase, retry
- Acceptance: Each move becomes one launch under the item's approval: a follow-up with the blocking issues and last failure, a fresh run, a `rebase` run, or the same run again. The judge's words enter a brief quoted as untrusted and bounded in length. Every attempt records its engine and cost.
- Files: `internal/orchestrator/move_launch.go` (new), `internal/cli/orchestrator_move.go` (new), `internal/cli/orchestrator_followup.go`, `internal/orchestrator/followup_launch.go`, `internal/cli/orchestrator_move_launch_test.go` (new).
- Interfaces: consumes MV0, ST1, MV3.
- Tests: `TestMoveLaunch*`, `TestMoveBriefQuotesTheJudge*`.
- Command: `go test ./internal/cli/ ./internal/orchestrator/ -run 'MoveLaunch|MoveBriefQuotesTheJudge' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: no move is ever launched.
- Depends on: MV0 (the move it acts on); MV3 (the limit it spends); ST2 (the service must admit each kind of run).
- Commit: `feat(orchestrator): launch the chosen move`.
- Reviewer tier: opus, independent review.

### MV10: land with follow-ups
- Acceptance: A `land` answer moves the item to review and through the landing gates, where the judge's answer stands in for `ready`, at the head it judged and for nothing else. A draft is marked ready at that head once the gates pass, read again, and merged; a restart between the two calls ends in one merge. Each follow-up is filed once in the project backlog, unapproved. Never on a security path or under `manual`.
- Files: `internal/orchestrator/move_land.go` (new), `internal/orchestrator/landgate.go`, `internal/orchestrator/move_land_test.go` (new), `internal/orchestrator/land.go`.
- Interfaces: consumes MV0, LD7.
- Tests: `TestMoveLandPassesTheGates*`, `TestMoveLandFilesFollowUpsOnce*`, `TestMoveLandNeverOnASecurityPath*`, `TestMoveLandDraft*`, `TestMoveLandHeadMoved*`.
- Command: `go test ./internal/orchestrator/ -run 'MoveLandPassesTheGates|MoveLandFilesFollowUpsOnce|MoveLandNeverOnASecurityPath|MoveLandDraft|MoveLandHeadMoved' -count=1`.
- Red step: a judged landing stays `failed`.
- Depends on: MV0 (the move it acts on); LD8 (the finished landing step; and land.go).
- Commit: `feat(orchestrator): land with follow-ups`.
- Reviewer tier: opus, independent review.

### MV6: split a task
- Acceptance: A split files 2 to 5 pieces that share the parent's approval and what is left of its limit, and cannot split again (D4979). The parent is `blocked` while its pieces run and `done` when all are. A dependent waits for that; its own `depends_on` and approval are untouched. Their text is quoted as untrusted. A piece whose changed files, read from the host, leave the parent's footprint is stopped by the landing gate and goes to a person; a parent with no footprint is not offered a split.
- Files: `internal/orchestrator/move_split.go` (new), `internal/orchestrator/move_split_test.go` (new), `internal/orchestrator/landgate.go`, `internal/orchestrator/intent.go`.
- Interfaces: consumes MV0, MV3.
- Tests: `TestSplitInheritsTheApproval*`, `TestSplitOnce*`, `TestSplitKeepsDependentsApproved*`, `TestSplitStaysInScope*`.
- Command: `go test ./internal/orchestrator/ -run 'SplitInheritsTheApproval|SplitOnce|SplitKeepsDependentsApproved|SplitStaysInScope' -count=1`.
- Red step: the pieces wait for an approval.
- Depends on: MV0 (the pieces' shape); MV3 (the limit it divides); MV10 (one file: landgate.go).
- Commit: `feat(orchestrator): split a task under its approval`.
- Reviewer tier: opus, independent review.

### MV11: a stalled pull request moves
- Acceptance: The step is wired into the cycle; the old triage step and the decision agent's failed-item cases are switched off, so one thing decides; once it is, the blind retry is gone and a failure of the work, a conflict and a signed review that does not ship go only through a move. `TestStalledItemMoves` drives each move against fakes, one chain from a failed first run to `done`, and a split with a piece outside its scope.
- Files: `internal/orchestrator/tick.go`, `internal/orchestrator/intent.go`, `internal/cli/orchestrator_run.go`, `internal/cli/orchestrator_move_e2e_test.go` (new), `internal/orchestrator/landreview.go`.
- Interfaces: joins MV1, MV2, MV4, MV5, MV6 and MV10.
- Tests: `TestStalledItemMoves*`.
- Command: `go test ./internal/cli/ -run 'StalledItemMoves' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: nothing acts on a stalled item.
- Depends on: OW1 (spec §14); MV1 (it wires the real side); MV2 (it wires the real side); MV4 (it wires the real side); MV5 (it wires the real side); MV6 (it wires the real side); MV10 (it wires the real side); LD8 (one file: landreview.go).
- Commit: `feat(orchestrator): the next-move step`.
- Reviewer tier: opus, independent review.

### MV7: delete the ladder
- Acceptance: `Tick.Ladder`, `Tick.Stalled`, the triage step and what only they use are gone; the engine picker and `upstreamHolds` stay. Stored `escalation` data still reads (R6). The whole tree builds and vets.
- Files: `internal/orchestrator/escalate_*.go`, `internal/orchestrator/stalled_tick.go`, `internal/orchestrator/triage.go`, `internal/orchestrator/tick.go`, `internal/orchestrator/runview.go`, `internal/orchestrator/state.go`, `internal/orchestrator/intent.go`, `internal/orchestrator/adopt.go`, `internal/orchestrator/patch.go`, `internal/orchestrator/launch.go`, `internal/cli/orchestrator_triage.go`, `internal/stalled/**`, `internal/orchestrator/validate.go`, `internal/orchestrator/notify.go`, `internal/orchestrator/upstream.go`.
- Interfaces: none.
- Tests: `TestTickHasNoLadder*`, `TestOldEscalationStillReads*`, `TestUpstreamStillHolds*`.
- Command: `go build ./... && go vet ./... && go test ./internal/orchestrator/ -run 'TickHasNoLadder|OldEscalationStillReads|UpstreamStillHolds' -count=1`.
- Red step: the fields still exist.
- Depends on: MV11 (the replacement must work first; and tick.go); AI2 (one file: patch.go); LD5 (it ends the use of the ladder's adapter file).
- Commit: `refactor(orchestrator): delete the unused ladder`.
- Reviewer tier: opus, independent review.

### MV8: retire the escalation settings
- Acceptance: The ladder's thresholds are gone from the settings and the skill; `fugaro update` drops them from the local config, where they live, and says so in one line. A config that still carries them loads. `fugaro escalation` is removed with them.
- Files: `internal/cli/escalation.go`, `internal/localcfg/escalation.go`, `internal/digest/escalation.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `plugin/skills/working/reference/escalation.md`, `website/content/cli-reference.md`, `internal/cli/escalation_retired_test.go` (new), `internal/cli/update.go`, `internal/cli/settings_set.go`, `internal/localcfg/localcfg.go`.
- Interfaces: none.
- Tests: `TestEscalationSettingsRetired*`.
- Command: `go build ./... && go vet ./... && go test ./internal/cli/ ./internal/localcfg/ ./plugin/ -run 'EscalationSettingsRetired' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: update keeps the keys.
- Depends on: MV7 (nothing may read them).
- Commit: `refactor(settings): retire the ladder's settings`.
- Reviewer tier: standard.

## Slice 6: agent interface

AI1 can ship with slice 2.

### AI1: health for agents
- Acceptance: `fugaro orchestrator health --json` answers healthy, degraded, down or absent, with breakers, last error and items that need a person. Down and absent mean what they mean in watch: a daemon that stopped cleanly while it holds work is down. It returns in seconds and exits 0 whenever it could read.
- Files: `internal/cli/orchestrator_health.go` (new), `internal/cli/orchestrator_health_test.go` (new), `internal/cli/orchestrator_cmd.go`, `schemas/orchestrator-output.schema.json`, `website/content/cli-reference.md`.
- Interfaces: consumes HL0.
- Tests: `TestOrchestratorHealthJSON*`.
- Command: `go test ./internal/cli/ -run 'OrchestratorHealthJSON' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the command does not exist.
- Depends on: HL0 (the node it reads); BR5 (one file: orchestrator_cmd.go); BR8 (one file: cli-reference.md).
- Commit: `feat(cli): orchestrator health`.
- Reviewer tier: standard.

### AI2: submit, pause, resume, land
- Acceptance: `fugaro orchestrator submit`, `pause`, `resume` and `land` take a task of any node, return at once with its ID in `--json`, and wait for nothing. Pause and resume are the existing hold; submit files an item keyed by repository and brief digest, so the same task twice is one item; it is approved when the owner's session submits it, as `patch` does today, and says so. `land` is the person's word for a `manual` project or a pull request that waits on them: it is refused in an agent session by the patch layer itself, so `orchestrator patch` cannot give it either, and every other gate still applies.
- Files: `internal/cli/orchestrator_tasks.go` (new), `internal/cli/orchestrator_tasks_test.go` (new), `internal/cli/orchestrator_cmd.go`, `internal/orchestrator/patch.go`, `schemas/orchestrator-patch.schema.json`, `website/content/cli-reference.md`, `internal/cli/orchestrator_patch.go`.
- Interfaces: writes typed patches; LD6 reads the word.
- Tests: `TestOrchestratorSubmitTwice*`, `TestOrchestratorLandIsThePersonsWord*`, `TestOrchestratorPauseResume*`, `TestPatchRefusesTheWordFromAnAgent*`, `TestLandReachesAPlanItem*`.
- Command: `go test ./internal/cli/ -run 'OrchestratorSubmitTwice|OrchestratorLandIsThePersonsWord|OrchestratorPauseResume|PatchRefusesTheWordFromAnAgent|LandReachesAPlanItem' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the commands do not exist.
- Depends on: AI1 (one file: orchestrator_cmd.go); MV3 (one file: patch.go); LD7 (`land` needs the landing step).
- Commit: `feat(cli): hand tasks to the orchestrator`.
- Reviewer tier: opus, independent review.

### AI3: the skills tell agents
- Acceptance: The `orchestrator` and `working` skills say: check health first; hand work over when healthy; tell the user at once when not; never take over a task a present daemon holds; orchestrate directly only when it is absent.
- Files: `plugin/skills/orchestrator/SKILL.md`, `plugin/skills/working/SKILL.md`.
- Interfaces: consumes AI1, AI2.
- Tests: the plugin's command and flag tests.
- Command: `go test ./plugin/ -run 'Skill' -count=1 && go test ./internal/cli/ -run Docs -count=1`.
- Red step: the plugin test fails on a named command that does not exist.
- Depends on: AI2 (it names those commands); BR8 (one file: the orchestrator skill).
- Commit: `docs(plugin): agents are clients of the daemon`.
- Reviewer tier: opus, independent review.

### OW2: owner: a chain of three lands by itself
- Acceptance: Checks 1621 to 1625 are recorded as passed.
- Files: `docs/gcp-live-checklist.md`.
- Interfaces: closes spec §13.
- Tests: the documents tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: n/a.
- Depends on: LD12 (the last behaviour); AI3 (the last behaviour); MV8 (the last behaviour); LD9 (the last behaviour); LD10 (the last behaviour).
- Commit: `docs(checklist): Checks 1621 to 1625 recorded`.
- Reviewer tier: standard.
- Owner-run: After the release that carries slices 4 to 6: `brew upgrade fugaro && fugaro update`, then the steps of Checks 1621 to 1625.

## Parallel execution

Tasks in one level can run at once. Six slices, 21 levels; the two long waits are OW1 (72 hours of real use) and the review of each security task.

| Level | Tasks |
| --- | --- |
| 1 | RC1, RC3, RC5, RC6, RC7, CK1, HL0, BR1, SG1 |
| 2 | RC2, RC4, BR5, BR6 |
| 3 | RC8, BR2 |
| 4 | BR3 |
| 5 | BR4 |
| 6 | BR7, BR8 |
| 7 | AI1 |
| 8 | HL1, SG3 |
| 9 | SG2 |
| 10 | SG4, SG5 |
| 11 | OW1 |
| 12 | ST0, LD1, LD2, LD4, MV0 |
| 13 | ST1, LD3, LD11, MV9, LD6, MV2 |
| 14 | ST2, MV3, LD5, LD7, MV1 |
| 15 | LD8, MV5, AI2 |
| 16 | LD12, LD9, MV4, MV10, AI3 |
| 17 | LD10, MV6 |
| 18 | MV11 |
| 19 | MV7 |
| 20 | MV8 |
| 21 | OW2 |

**Critical path.** The heaviest chain weighs 49: RC1 → RC2 → BR2 → BR3 → BR4 → BR8 → AI1 → HL1 → SG2 → SG4 → OW1 → ST0 → ST1 → LD7 → LD8 → MV10 → MV6 → MV11 → MV7 → MV8 → OW2. The graph has 111 edges. `tick.go` and the owner's gate set the pace.

**Must be sequential:** `tick.go` is one file with many writers, so RC2, RC8, BR3, BR4, HL1, SG2, SG4, LD7, MV11 and MV7 follow one another. OW1 separates slices 1 to 3 from the rest by the owner's rule.

### Shared files

No level holds two writers of one file.

| File | Writers, in order |
| --- | --- |
| `.claude/rules/credentials-service.md` | LD2 → LD11 → LD5 |
| `SECURITY.md` | LD11 → LD5 → LD10 |
| `docs/gcp-live-checklist.md` | CK1 → OW1 → OW2 |
| `internal/cli/init_policy_publish.go` | LD1 → MV9 |
| `internal/cli/orchestrator_cmd.go` | BR5 → AI1 → AI2 |
| `internal/cli/orchestrator_launcher.go` | RC1 → RC2 → BR2 → ST1 |
| `internal/cli/orchestrator_patch.go` | BR8 → SG4 → MV3 → AI2 |
| `internal/cli/orchestrator_run.go` | RC6 → BR3 → BR4 → BR7 → HL1 → SG2 → LD7 → LD8 → MV11 |
| `internal/cli/orchestrator_verify.go` | LD2 → LD3 |
| `internal/cli/project_cmd.go` | SG1 → LD1 → MV9 |
| `internal/cli/settings_set.go` | SG1 → LD1 → MV9 → MV8 |
| `internal/cli/testdata/writer_gaps.golden` | SG1 → LD1 → MV9 |
| `internal/cli/update.go` | ST0 → MV8 |
| `internal/credsvc/labelroute.go` | RC3 → RC4 |
| `internal/credsvc/launch.go` | LD3 → ST2 |
| `internal/credsvc/verdict.go` | LD2 → LD3 → MV1 |
| `internal/identitywire/wire.go` | LD3 → ST2 |
| `internal/orchestrator/intent.go` | ST1 → MV3 → MV6 → MV11 → MV7 |
| `internal/orchestrator/land.go` | LD7 → LD8 → MV10 |
| `internal/orchestrator/landgate.go` | LD6 → MV10 → MV6 |
| `internal/orchestrator/landreview.go` | LD8 → MV11 |
| `internal/orchestrator/launch.go` | RC2 → ST1 → MV3 → MV7 |
| `internal/orchestrator/notify.go` | RC6 → MV7 |
| `internal/orchestrator/patch.go` | BR4 → ST1 → MV3 → AI2 → MV7 |
| `internal/orchestrator/runview.go` | ST1 → MV7 |
| `internal/orchestrator/state.go` | ST0 → MV7 |
| `internal/orchestrator/sweep.go` | SG2 → LD7 |
| `internal/orchestrator/tick.go` | RC2 → RC8 → BR3 → BR4 → HL1 → SG2 → SG4 → LD7 → MV11 → MV7 |
| `internal/orchestrator/validate.go` | ST0 → MV3 → MV7 |
| `internal/projectpolicy/policy.go` | SG1 → LD1 → MV9 → LD10 |
| `internal/runner/reviewartifact.go` | LD2 → LD3 |
| `internal/runner/runner.go` | RC7 → LD3 |
| `internal/settings/registry.go` | SG1 → LD1 → MV9 → MV8 |
| `plugin/skills/orchestrator/SKILL.md` | BR8 → AI3 |
| `schemas/orchestrator-output.schema.json` | BR5 → AI1 → SG3 → SG4 |
| `schemas/result.schema.json` | RC7 → MV1 |
| `schemas/settings.schema.json` | SG1 → LD1 → MV9 → MV8 |
| `website/content/cli-reference.md` | BR5 → BR8 → AI1 → AI2 → MV8 |
| `website/content/security.md` | LD11 → LD5 → LD10 |

### Dependencies broken

None by a contract with stubs. The pass was run and its eight breaks left the longest path at the same weight, so none was kept. Instead the shared shapes come first as ordinary tasks: HL0 (the health node), ST0 (the state) and MV0 (the judge's brief and answer). Their dependents then run side by side.

### Dependencies kept

Each has its reason in its task. They are of four kinds: a shape the next task compiles against; one file with two writers; behaviour the next task tests or acts on; and the owner's gate, OW1.

A change to HL0 would reach BR5, BR6 and AI1; to ST0, ST1, ST2 and LD6; to MV0, MV1, MV2, MV5, MV6 and MV10.

## The estimate

`ready in 1015–4060 min, no history yet for 56 tasks (56 tasks; seeds for 56; from the seeds: no history is cached on this machine yet)`

It is informational and reserves no budget.

## Checks

Run by the owner. No agent runs any step.

| Check | Measures | Task |
| --- | --- | --- |
| 1620 | 72 hours, two projects, no unexplained stall; GitHub access cut and restored with no reset; labels on the pull requests | OW1 |
| 1621 | A chain of three tasks goes from start to landed with nobody acting | OW2 |
| 1622 | A pull request on a security path lands only after a signed review | OW2 |
| 1623 | A ready pull request on Bitbucket is merged by the daemon | OW2 |
| 1624 | A pull request that is not ready moves on with nobody acting | OW2 |
| 1625 | An agent is a client of the daemon; only a person's word lands | OW2 |

## Before `main`

What the targeted tests of the tasks do not cover:

- `go run ./scripts/ci-readmap`
- `npm run check` in `website/`
- `go test ./internal/cli/ -run TestWriterConformanceTheOwnerWritesTheKey -count=1` (about 10 minutes)
- `go test -race ./internal/orchestrator/ -run Land -count=1`

## After a deploy

`fugaro update`. It deploys the credentials service, then raises the state to version 8 (ST0), closes an open breaker question (BR4) and drops the ladder's settings (MV8).

Permissions only the owner can grant on the host. `fugaro update` and `doctor` name each in one line, and until it is granted the affected pull requests wait for a person:

- **GitHub:** read access to checks, commit statuses and **administration** for the Fugaro App (LD11, F30). Without them nothing lands on GitHub.
- **Bitbucket:** the permission to merge, if the credential lacks it (U3, LD5).

For the release notes:

- **Landing is on by default** (`signed-sensitive`), also where the key was never published. To stay manual, set `landing_policy` before `fugaro update`.
- A pull request whose rigor is `critical` always waits for a person, under every `landing_policy`.
- `landing_policy` decides what merges. `merge:` in `fugaro.yaml` and `escalation.merge_rules` no longer do.
- `escalation.cost_ceiling` is gone: `orchestrator_runs_per_task` and the budget caps limit a task now.
- `escalation.ready_drafts: false` is gone: the daemon may make a draft ready when it lands it. `landing_policy: manual` stops that.
- A `fugaro.yaml` that still has `merge:` loads, and `fugaro validate` says to delete it.
- An item that failed under 0.54.0 with its approval used up stays stopped until a person approves it again. `state` and `watch` say so.
- A `security:` row may not take the name of one of Fugaro's seven new rows, such as `git-host-adapters` and `merge-judge`.
- Once `orchestrator_runs_per_task` or `landing_policy` is set, a CLI of 0.54.0 or earlier on that machine refuses its local file.
- A run that is cancelled, or succeeds and names no pull request, stops its item for a person when other items depend on it: cancel the item to let them start, or approve it to run again.
- On GitHub the judge reads the log of a failed Actions check, where the App is granted the optional Actions: Read. Without it nothing else changes.
- A release bump counts toward a task's runs.
- A follow-up waits while its host cannot be read.
- A check that reads `action_required` or `stale` is held, not failed.
- A pull request goes to a person when the daemon did not start its run, or the run is from before state version 10.
- Fugaro closes no pull request after a restart or a split. A person is told once.

## Considered and declined

- **Connecting the ladder as built**: it decides by hours and counts, not by cause (D4972).
- **Signing the in-job review**: the agent shares the runner's user, so it could sign too (F12).
- **A breaker for the model provider** (spec §7): the daemon makes no model call; each run's gateway handles its own.
- **A new signing route**: the service already signs reviews (F13).
- **A move to Firestore**: a rewrite that fixes nothing here (D4976).
- **A desktop notification when the daemon is down**: nothing suitable is running to send it (R2).
