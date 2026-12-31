# Hold New Runs Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `fugaro project hold` stops new runs for a project or one repository while the runs in progress finish.

**Architecture:** A hold is a node beside the kill switch in the budget database (`config/hold/...`). The credentials service refuses held launches with the type `launch_held`; the CLI reads the same node first, so a person sees who, when and why. The orchestrator treats a hold as `LaunchHeld`, and every 24-hour or deadline clock is measured from the later of its own start and one instant, `Holds.ClearSince`.

**Tech Stack:** Go (cobra, `internal/rtdb`), TypeScript (console), JavaScript (mobile). No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-30-hold-new-runs-design.md`

## Global Constraints

- A run in progress never reads a hold. No file under `internal/runner` or `internal/gateway`, and no part of `budget.Session`, changes.
- Nothing prompts or waits for input.
- A message a person reads is at most 140 characters, with no internal names. A person's text goes through `safetext` first.
- The service never puts the hold's `by` or `reason` in an answer, an audit line or a log line.
- Every refusal of a verified caller writes exactly one audit line.
- JSON: add `hold`, with `omitempty`; change no existing field.
- `fugaro update` never sets or lifts a hold. The database rules do not change.
- A read that fails refuses the launch as an outage. A node that does not decode counts as a hold.
- Comments say why, never what. A new `internal/cli` test file carries `//fugaro:labels`; check with `go test ./internal/testlabels/ -run OptedIn -count=1`.
- Run only the tests a task names, plus `go build ./...`, `gofmt -l .` and `go vet` on the changed packages.
- Commits use `git add <paths>`, never `-A`. Nothing is pushed.

## Review Focus

1. A hold with `--for` runs out while the daemon is idle: waiting work starts on the next cycle, with no command from anyone (Task 6).
2. A hold lasting days, then a follow-up that is really busy: it gets a fresh 24 hours, and is not abandoned on its first try (Task 5).
3. A stray value at `config/hold/global`: launches are refused, and `--lift` still clears it (Tasks 1 and 3).
4. A hold set between the probe and the start: nothing starts, the claim is released, and the same run starts after the lift (Tasks 2 and 4).
5. A `by` or `reason` with terminal escapes, or 200 characters long: the line stays clean and under 140 characters (Task 1).

---

### Task 1: The hold in the budget database

**Files:**
- Create: `internal/budget/hold.go`, `internal/budget/hold_test.go`
- Modify: `internal/budget/model.go` (paths, beside `PathKillGlobal` and `PathKillRepo`)

**Interfaces:**
- Consumes: `KillGetter`, `KillDB`, `KillError`, `SetAttempts`, `ErrKillContention` from `internal/budget/kill.go`.
- Produces:

```go
const PathHold = "config/hold"
const PathHoldGlobal = "config/hold/global"
func PathHoldRepo(slug string) string

type Hold struct {
	On     bool   `json:"on"`
	By     string `json:"by,omitempty"`
	At     int64  `json:"at,omitempty"`    // ms
	Reason string `json:"reason,omitempty"`
	Until  int64  `json:"until,omitempty"` // ms; 0 = no end
}
func (h Hold) InForce(now time.Time) bool
func (h Hold) Text(now time.Time) string // `"Upgrading to 0.53.0" (dana, 14:05, until 16:05)`

type Holds struct{ Global, Repo *Hold }
// InForce: the hold to name and "project" or "repo"; the project's wins.
func (h Holds) InForce(now time.Time) (*Hold, string)
// ClearSince: the instant since which no hold has stood. now while one is in
// force, else the latest end of either, else zero.
func (h Holds) ClearSince(now time.Time) time.Time

type AllHolds struct { Global *Hold; Repos map[string]Hold }
func (a AllHolds) For(slug string) Holds

func ReadHolds(ctx context.Context, db KillGetter, slug string) (Holds, error)
func ReadGlobalHold(ctx context.Context, db KillGetter) (Holds, error)
func ReadAllHolds(ctx context.Context, db KillGetter) (AllHolds, error)

func SetHold(ctx context.Context, db KillDB, path string, h Hold) (prev Hold, err error)
func LiftHold(ctx context.Context, db KillDB, path, by string, now time.Time) (prev Hold, lifted bool, err error)
```

Decisions:
- Decode every node through a `holdNode` like `killNode`: a node that does not decode is `Hold{On: true, Reason: "unreadable hold"}`. `ReadAllHolds` applies this to each repository, so one bad node does not hide the others; a `config/hold` that is itself a scalar is a project hold.
- An end is `At` when `On` is false, and `Until` when `On` is true and `Until` has passed.
- `SetHold` always writes. `LiftHold` writes `{on:false, by, at}` only when the hold is in force; an ended or absent hold is `lifted == false` and is not written, so its end time stays true. Both retry a lost ETag race as `SetKill` does.
- `Text`: `By` is cut at `@`; times are local `15:04`, with `Jan 2 ` in front when not today; the reason is cut to 50 runes; an empty reason drops the quotes.

- [ ] **Step 1: Write the failing tests** in `hold_test.go`, against `gcpfake.NewRTDB` as `kill_test.go` does:

```go
now := time.Date(2026, 12, 30, 14, 5, 0, 0, time.Local)
// TestHoldInForce
{On: true}                                  -> true
{On: true, Until: now.UnixMilli() + 1}      -> true
{On: true, Until: now.UnixMilli()}          -> false
{On: false, At: now.UnixMilli()}            -> false
// TestHoldsClearSince
none                                        -> zero
Global in force                             -> now
Repo lifted at t1, Global ended (Until) t2>t1 -> t2
Repo in force, Global lifted                -> now
// TestReadHoldsUnreadableNodeHolds: db.Set(PathHoldGlobal, "stop")
//   ReadHolds, ReadGlobalHold, ReadAllHolds().For(slug): InForce scope "project"
// TestReadAllHoldsOneBadRepoNode: a bad node for one slug, none for another
//   For(bad) is in force with scope "repo"; For(other) is not
// TestSetHoldReplaces: a second SetHold leaves its own reason and until
// TestLiftHold: in force -> on:false, by and at written, lifted true;
//   ended by until -> lifted false, node unchanged; "stop" -> lifted true
// TestHoldText: By "dana@example.com", Reason "a\x1b[31mb" + 200 runes
//   -> no \x1b, contains "(dana, 14:05, until 16:05)", at most 110 runes
```

- [ ] **Step 2: Run** `go test ./internal/budget/ -run Hold -count=1`. Expected: FAIL, undefined names.
- [ ] **Step 3: Implement** the interface above.
- [ ] **Step 4: Run** the same command. Expected: PASS.
- [ ] **Step 5: Commit** `budget: a hold on new runs, beside the kill switch (#7539)`

---

### Task 2: The credentials service refuses held launches

**Files:**
- Create: `internal/credsvc/hold.go`, `internal/credsvc/hold_test.go`
- Modify: `internal/identitywire/launch.go`, `internal/credsvc/server.go` (`Config`), `launch.go` (`launchAsk` probe), `launch_start.go` (`startLaunch`), `slip.go` (the installation's grant, after `Kills.Stop`), `pause_resume.go` (after `Kills.Stop`), `identity_ticket.go`, `internal/cli/credentials_serve.go:846`, and every test `credsvc.Config` that sets `Kills: credsvc.RTDBKills{...}` (`git grep -n 'credsvc.RTDBKills{'`)

**Interfaces:**
- Consumes: Task 1's `ReadHolds`, `ReadGlobalHold`, `Holds.InForce`.
- Produces:

```go
// identitywire
const LaunchHeld = "launch_held" // reason: "new runs are on hold"
const LaunchHeldMessage = "new runs are on hold; nothing started"

// credsvc
type HoldReader interface {
	Held(ctx context.Context, slug string, now time.Time) (bool, error) // "" = the project's hold only
}
type RTDBHolds struct{ DB budget.KillGetter }
// Config gains: Holds HoldReader

// launchHeld answers for slug. run and resumes name a resume: one whose pause
// this service already marked for run is not held.
func (s *Server) launchHeld(ctx context.Context, slug, run, resumes string) (bool, error)
```

Decisions:
- A nil `Holds` makes `launchHeld` an error, so a miswired service refuses as an outage. Only the installation's service sets it; the workspace service serves none of these routes. The person-token grant of a workspace (`slip.go:1574`) is not touched.
- Status is `StatusUnavailable` everywhere, type `launch_held`. Audit status is `ErrorStateUnavailable`, reason `launch_held`.
- The check comes right after the kill check where there is one. In `launchAsk` it is in the `req.Probe` branch, after `launchStartServed`; a non-empty slug that fails `token.ValidSegment` is `LaunchBadAsk`, because the path builder panics on a bad one. In `identityTicket` it comes after the scope and repository checks and before anything is written.
- The exception reads `store.Pause(ctx, slug, resumes)` and passes when `ResumedBy == run`. It applies at `startLaunch` (use `ask.Spec.Resumes`, since a person's ask does not carry it) and at the ticket route. It does not apply at the probe, the slip grant or the resume route: there a second ask for a marked pause waits, and the pause keeps its mark.
- Claims, registration and every call of a running run are left alone.

- [ ] **Step 1: Write the failing tests** in `hold_test.go`. Add `fakeHolds{global bool; repos map[string]bool; err error}` to `server_test.go`, set by default in the shared fixture. Use `newLaunchRig` and the slip, pause and ticket fixtures of `slip_test.go`, `pause_resume_test.go` and `identity_ticket_test.go`.

```go
// TestHoldRefusesTheProbe: global -> 503 launch_held; repo with slug -> 503;
//   repo with no slug (doctor's) -> admitted
// TestHoldRefusesTheStart: global and repo -> 503 launch_held, no launch, no
//   mark, one audit line; err -> state_unavailable; cleared -> launched
// TestHoldRefusesTheSlipGrant: first launch and resume; no slip written and the
//   pause's ResumedBy still ""
// TestHoldRefusesThePersonsResume: ResumedBy still ""
// TestHoldRefusesTheTicket: a cloud ask and a local one; no record written
// TestHoldLetsAGrantedResumeStart: ResumedBy == run -> start and ticket succeed;
//   ResumedBy == another run -> refused
// TestHoldLeavesARunInProgress: with a hold on, a slip claim, a ticket claim and
//   a model call of a run already launched all succeed
// TestHoldAnswerCarriesNoPersonText: RTDBHolds over a node with by "dana" and
//   reason "secret plan": neither is in the body, the audit or the log
```

- [ ] **Step 2: Run** `go test ./internal/credsvc/ -run Hold -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.** Set `Holds: credsvc.RTDBHolds{DB: db}` at `credentials_serve.go:846` and in the listed test servers.
- [ ] **Step 4: Run** `go test ./internal/credsvc/ -run 'Hold|TestLaunch|Grant|Ticket|PauseResume|Kill' -count=1` and `go test ./internal/identitywire/ -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `credsvc: refuse a launch while new runs are on hold (#7539)`

---

### Task 3: `fugaro project hold`

**Files:**
- Create: `internal/cli/project_hold.go`, `internal/cli/project_hold_test.go`
- Modify: `internal/cli/project_cmd.go` (`newProjectCmd`), `root.go` (`managedFencedCommands`), `report_exempt.go` (both maps, as `budget kill` is in them)

**Interfaces:**
- Consumes: `SetHold`, `LiftHold`, `ReadGlobalHold`, `Hold.Text`; `openBudget`, `requireOwnBudgetDB`, `namedRepo`, `repoSlugOf`, `accessGateProject`, `accessGateRepo`, `budgetKillWriteErr`, `reporterFor`, `budgetNow`, `maxKillReason`.
- Produces: `func newProjectHoldCmd() *cobra.Command`; `func holdLiftCommand(repo string) string`, which returns `fugaro project hold --lift` with ` --repo owner/name` when `repo` is set.

Decisions:
- Flags: `--repo` (a bare one is this checkout, as in `budget kill`), `--reason`, `--for` (duration), `--lift`, and the cloud flags. `--lift` with `--reason` or `--for` is refused; `--for` must be above zero; `--reason` is at most `maxKillReason`.
- Order: `config.ReadOldNames()`, `openBudget`, `requireOwnBudgetDB`, `lc.Me`, the access gate at the scope, then the write. No `raiseOwnerOnly`, so an agent session may lift.
- Lines, through `rep.Step("project <name>")` or `rep.Step("repository <owner/name>")`:
  - set: `new runs are on hold (by dana, until 16:05); runs in progress finish. Lift: fugaro project hold --lift`; with no `--for`, `until lifted`
  - lifted: `new runs can start (hold lifted by dana)`
  - nothing to lift: skipped, `is not on hold; nothing changed`
  - a repository's hold lifted under a project hold: `the project is still on hold: fugaro project hold --lift`

- [ ] **Step 1: Write the failing tests**, on `newBudgetFixture`:

```go
// TestProjectHoldWritesTheNode: "project","hold","--reason","Upgrading","--for","2h"
//   -> config/hold/global on true, reason "Upgrading", until == at + 2h
// TestProjectHoldRepo: --repo owner/name, and a bare --repo in its checkout
//   -> budget.PathHoldRepo(slug); config/hold/global absent
// TestProjectHoldLift: on false, by and at set; a second lift says "not on hold"
//   and exits 0
// TestProjectHoldLiftsAnUnreadableNode: node "stop" -> on false
// TestProjectHoldLiftRepoSaysTheProjectStillHolds
// TestProjectHoldRefusesBadFlags: --for 0, --for -1h, --lift --for 1h,
//   --lift --reason x, a 201-rune reason -> ExitUserError, nothing written
// TestProjectHoldReadsOldNames: as TestBudgetKillReadsOldNames
// TestProjectHoldAsksTheResolver: as TestAccessBudgetKillAndResumeAskTheResolver;
//   a launcher is refused at both scopes
// TestProjectHoldFromAnAgentSession: CLAUDECODE=1, managed project -> set and lift work
```

- [ ] **Step 2: Run** `go test ./internal/cli/ -run TestProjectHold -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/cli/ -run 'TestProjectHold|Managed|NoPrompt|Report|Laconic|Label' -count=1` and the test-label check. Expected: PASS.
- [ ] **Step 5: Commit** `cli: fugaro project hold sets and lifts a hold (#7539)`

---

### Task 4: The CLI refuses a held launch first

**Files:**
- Create: `internal/cli/launch_hold.go`, `internal/cli/launch_hold_test.go`
- Modify: `run.go` (`finishLaunch`, `createTask`, `launchRun`, the change-set gate at 3335, the attempts batch's gate), `run_fanout.go:130`, `followups.go` (before the loop at 283), `resume_task.go` (`prepareResume`), `launch_route.go` (`routeRefusalErr`), `launch_identity.go:749`, the slip-grant error reading in `run.go:6644`, `launch_batch.go:334`

**Interfaces:**
- Consumes: `budget.ReadHolds`, `Hold.Text`, `identitywire.LaunchHeld`, `orchestrator.LaunchHeld`.
- Produces:

```go
// launchHoldBy is LaunchHeld.By of a hold. The daemon reports it, so it is one string.
const launchHoldBy = "a hold on new runs"

// holdGate refuses a launch of slug while a hold is in force. It reads no
// --no-budget-check.
func (e *cloudEnv) holdGate(ctx context.Context, slug string) error

// heldByService is the same refusal when only the service saw the hold.
func heldByService() error
```

Decisions:
- `holdGate` answers `userErr("%w", &orchestrator.LaunchHeld{By: launchHoldBy, CycleGoesOn: true, Err: ...})` with `new runs are on hold: ` + `Hold.Text`. A repository's hold reads `new runs of owner/name are on hold: ...`. A failed read is `remote(...)` tagged `DepDatabase`. A config with no database returns nil; `budgetBackendOn` refuses that later.
- Calls: the top of `finishLaunch` (before attachments), the top of `createTask` (so every path that stores a task has it: `troubleshoot_launch.go:259`, `run.go:2116`, `orchestrator_launcher.go:1112`), `launchRun` after its first `existingLaunch` (so a run already launched still answers `already-launched`), and `prepareResume` before `pauseResumer`. Batches, change sets and `followups` ask for every member before the first starts.
- `finishLaunch` skips its own call when `reused` is true or `--retry` names a run that has launched, so repeating a launched run's ID still reports it.
- `launch_held` from the probe, start, slip grant, resume and ticket routes maps to `heldByService()`: a `LaunchHeld`, never a `DepCredentialsService` failure, and never retried by the ticket's wait loop. It releases the claim, as any refusal does.
- A slip grant refused for a hold is fatal to the launch. Check `launchSlipEnv` and `runSlipEnv`: a refused grant that only warns there would start the run without its slip.

- [ ] **Step 1: Write the failing tests**, on `newLaunchBudget` and `newResumeRig`:

```go
// TestHoldRefusesALaunch: global, then repo node ->
//   ExitUserError, contains `new runs`, `on hold: "Upgrading" (dana, `;
//   no task.json, no upload, nothing asked of the service, nothing launched
// TestHoldIgnoresNoBudgetCheck: --no-budget-check -> still refused
// TestHoldEnded: until in the past -> launches
// TestHoldRefusesEveryKind: a follow-up (--pr), --retry, a review, --attempts 2,
//   --change-set, --fan-out, followups --launch, troubleshoot -> refused, no task stored
// TestHoldRefusesAResume: no resume index entry, no task, pause unchanged; after the
//   lift the resume starts
// TestHoldUnreadableIsAnOutage: ReadHolds fails -> ExitCode is the remote one
// TestLaunchedRunIDUnderAHoldStillReports: repeating --run-id -> already-launched
// TestServiceHoldOnTheSlipGrantStartsNothing: only the grant answers launch_held ->
//   nothing launched on Cloud Run, Batch or locally
// TestServiceHoldIsHeld: each route answers 503 launch_held -> errors.As LaunchHeld,
//   orchestrator.ErrKind(err).Dependency == "", claim released
```

- [ ] **Step 2: Run** `go test ./internal/cli/ -run 'Hold' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/cli/ -run 'Hold|TestPrecheck|TestLaunchRoute|TestLaunchEndToEnd|TestResume' -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `cli: a launch says at once that new runs are on hold (#7539)`

---

### Task 5: The orchestrator's clocks leave out a hold

**Files:**
- Modify: `internal/orchestrator/tick.go` (`Tick`), `launch.go` (`Starter`, `launch`), `escalate_launch.go:360-388,741`
- Test: `internal/orchestrator/hold_test.go`

**Interfaces:**
- Consumes: nothing from other tasks; this package does not import the hold.
- Produces:

```go
// On Tick and Starter. ClearSince is the instant since which launches of repo
// have not been on hold: now while they are, zero when they never were. Nil is
// never.
ClearSince func(repo string) time.Time
```

Decisions:
- One helper, `waitedSince(start time.Time, repo string) time.Time`, returns the later of `start` and `ClearSince(repo)`. The four `followUpBusyLimit` comparisons use it (`launch.go:851`, `escalate_launch.go:367,386,747`). While a hold stands the wait is zero, so nothing is abandoned or asked.
- `ladderFailed` gets no case for `*LaunchHeld`: a missing pool is one too, and a person must still be asked about that after 24 hours.
- `carry` already goes on past `LaunchHeld{CycleGoesOn: true}`; the tests pin it for a hold on every launch.

- [ ] **Step 1: Write the failing tests**, on the rigs of `held_pool_test.go`, `retry_pr_test.go` and `escalate_launch_test.go`:

```go
// TestHoldKeepsTheItem: CheckLaunch answers LaunchHeld for 3 cycles, 48h apart ->
//   no intent, attempts 0, no question; then nil -> started
// TestHoldOfOneRepoStartsAnother
// TestHoldKeepsTheCycleGoing: every launch held -> merge, triage, label and
//   Close of a landed pause still happen; Step's error is nil; not CycleFailed
// TestHoldReissueIsNotCounted: a committed intent refused as LaunchHeld for longer
//   than ReadyDeadline -> no refusal counted, the attempt stays open
// TestBusyFollowUpGetsADayAfterAHold: intent At = now-72h, ClearSince = now-1h,
//   ErrFollowUpBusy -> not abandoned; ClearSince = now-24h -> abandoned
// TestLadderHeldIsNotAsked: LaunchHeld inside ErrFollowUpBusy for 72h with ClearSince
//   = now -> no question; after the hold ends, busy asks only after 24h; a missing
//   pool (ClearSince nil) still asks after 24h
```

- [ ] **Step 2: Run** `go test ./internal/orchestrator/ -run 'Hold' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/orchestrator/ -run 'Hold|Held|Busy|Sweep|Ladder|Resume' -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `orchestrator: time on hold counts towards no limit (#7539)`

---

### Task 6: The daemon and paused runs

**Files:**
- Modify: `internal/cli/orchestrator_run.go` (`caps` reads the holds once a cycle; the tick and starter get `ClearSince`; `:2107`), `orchestrator_launcher.go` (`CheckLaunch`), `orchestrator_pause.go` (`resume`), `orchestrator_sweep.go` (`runDeadline`), `orchestrator_ladder_launch.go`, `orchestrator_runlister.go:194`, `runs_prstate.go` (`pauseFigures`), `runs.go` (`pauseOverdueUnresumed`)
- Test: `internal/cli/orchestrator_hold_test.go`, `orchestrator_sweep_test.go`, `runs_prstate_test.go`

**Interfaces:**
- Consumes: `budget.ReadAllHolds`, `AllHolds.For`, `Holds.ClearSince`, `holdGate`, `Tick.ClearSince`.
- Produces: `func runDeadline(l *runstore.Launch, rec *runstore.Record, pause *runstore.PauseNode, clearSince time.Time) time.Time`; `func pauseOverdueUnresumed(r runview.Row, clearSince time.Time) bool`; `func launchHolds(ctx context.Context, lc *localcfg.Config) (budget.AllHolds, error)`.

Decisions:
- `CheckLaunch` calls `holdGate` first, before any host is read, and returns its error. Every other error it swallows today stays swallowed.
- The daemon keeps one `AllHolds` a cycle for the clocks. When that read fails, `ClearSince` is now: no clock runs out on an unknown.
- `runDeadline` with a pause starts from the later of `ResumeAt` and `clearSince`. With no pause, `clearSince` is not used: a run in progress keeps its limit.
- A held `resume` returns `fmt.Errorf("%w: %w", orchestrator.ErrPauseLeft, err)`, whether the gate or the service saw the hold. `resumeTries.note` then sets no back-off, so the pause resumes on the first tick after the hold.
- `pauseFigures` reads the holds once. A pause is overdue 15 minutes after the later of its resume time and `ClearSince`.

- [ ] **Step 1: Write the failing tests**:

```go
// TestDaemonHoldsANewAttempt: node set -> no task, no intent, the log says
//   `launches wait: new runs are on hold: ` once for the cycle
// TestDaemonStartsWhenTheHoldRunsOut: until passes, nothing is written -> the next
//   cycle starts the item
// TestDaemonHeldResumeKeepsThePause: held 3 ticks -> no index entry, ResumedBy "",
//   no line; lifted -> resumed on the next tick
// TestDaemonHeldFollowUpAndLadder: neither launches nor is refused
// TestRunDeadline gains: pause ResumeAt T, limit 3h, clearSince T+10h -> T+13h;
//   clearSince before T -> T+3h; no pause, clearSince T+10h -> launch+3h
// TestPauseFiguresUnderAHold: a pause due 2h ago: held -> not overdue; lifted 5m ago
//   -> not overdue; lifted 20m ago -> overdue
// TestRunsLsPauseUnderAHoldIsNotOverdue
```

- [ ] **Step 2: Run** `go test ./internal/cli/ -run 'TestDaemon.*(Hold|Held)|TestRunDeadline|TestPauseFigures|TestRunsLsPause' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same command with `|TestPauseOverdue|Orchestrator.*Resume|Ladder` added. Expected: PASS.
- [ ] **Step 5: Commit** `orchestrator: the daemon waits out a hold and resumes after it (#7539)`

---

### Task 7: Where the CLI shows it

**Files:**
- Modify: `internal/watch/build.go`, `render.go:253,347`, `plain.go:149`, `json.go`; `internal/cli/runs.go` (`lsDoc`, `runLs`), `budget.go` (`dbConfig`, show), `doctor.go`, `doctor_launcher.go:401`, `repo_notices.go` (`noticeRepoValues`)
- Test: beside each, in the existing test files

**Interfaces:**
- Consumes: `Hold.Text`, `ReadAllHolds`, `holdLiftCommand`, `launchHolds`.
- Produces, one JSON shape everywhere, `null` never written:

```json
"hold": {"by": "...", "at": "RFC3339 UTC", "reason": "...", "until": "RFC3339 UTC"}
```

on `watch --json` `total` and `repos[]`, on `budget show --json` `global` and each repository, and on `runs ls --json` as top-level `holds: [{"scope": "project"|"repo", "slug", ...the same fields}]`. All `omitempty`. The degraded watch document, which embeds `lsDoc`, does not set `holds`.

Decisions:
- `watch` decodes the hold from the `/config` it already streams, and works out `InForce(now)` at each build, so an ended hold leaves the screen by itself. The line is `NEW RUNS ON HOLD ` + `Text`, in the kill banner's place and below it; for repository holds `1 repository on hold: owner/name`, or `N repositories on hold`.
- `runs ls` prints one line above the table for each hold in force that covers a listed repository. A failed read prints nothing in the table and one entry in `warnings`.
- `budget show` prints the whole reason.
- `doctor`: a check `hold` (info), one line for each hold, with the lift command as its fix. The launch probe's `launch_held` is an info line `new runs are on hold`, with `blocksRuns` set, never a warning about the service.
- `update`: after the repository notices, with `n` the number of repositories that have a line:
  - `n > 0`, no project hold: `to keep new runs from starting meanwhile: fugaro project hold --reason "upgrading"`
  - `n == 0`, a project hold: `new runs are still on hold; when you are done: fugaro project hold --lift`
  - otherwise, or when the holds cannot be read: nothing. It goes to the summary through `e.r.owe`, or to `e.r.w` when no summary is drawn.

- [ ] **Step 1: Write the failing tests**:

```go
// watch: TestWatchShowsAHold (plain, TUI frame and JSON; project and repo),
//   TestWatchDropsAnEndedHold (same state, now past until), TestWatchHoldAbsentKey
//   (no hold -> the bytes of the JSON document hold no `"hold"`)
// cli: TestRunsLsShowsAHold, TestRunsLsDegradedHasNoHolds, TestBudgetShowHold,
//   TestDoctorHold, TestDoctorProbeHeldIsNotAWarning,
//   TestUpdateSuggestsAHold (one line, node not written), TestUpdateRemindsToLift,
//   TestUpdateSaysNothingAboutHolds (n == 0 and none; n > 0 and held)
```

- [ ] **Step 2: Run** `go test ./internal/watch/ -run Hold -count=1` and `go test ./internal/cli/ -run '(RunsLs|BudgetShow|Doctor|Update).*(Hold|Lift|Held)' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.** Update a schema under `schemas/` only where it describes one of these documents and closes its key set.
- [ ] **Step 4: Run** both again, then `go test ./internal/watch/ ./schemas/ -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `cli: watch, runs ls, budget show, doctor and update show a hold (#7539)`

---

### Task 8: The console and the phone read it

**Files:**
- Modify: `console/src/shared/schema.ts` (`HoldView`, `TOTAL_KEYS`, `REPO_KEYS`, `holdAt` beside `killAt`), `console/src/renderer/screens/live.ts`, `spend.ts`, `console/src/renderer/theme/screens.css`, `mobile/src/feed/document.js` (`TOTAL_FIELDS`, `REPO_FIELDS`, `HOLD_FIELDS`)
- Test: `console/test/unit/schema.test.ts`, `live.test.ts`, `spend.test.ts`; the mobile feed's document test

**Interfaces:**
- Consumes: Task 7's JSON.
- Produces: `interface HoldView { by: string | null; at: string | null; reason: string | null; until: string | null }`, `hold: HoldView | null` on the total and repository views; a missing key is `null`.

Decisions:
- A banner `NEW RUNS ON HOLD by <who> <at> until <until> <reason>`, built as `killBanner` is and drawn below it, in the warning colour the palette already has and not the kill's red. `by` is text class `person`, the times `label`, the reason `sentence`. It goes through `hidesView` as the kill banner does.
- The console draws only: no new spawn row, IPC operation or button. The phone accepts the key and draws nothing.
- Screenshot goldens are not re-recorded; that is the owner's step.

- [ ] **Step 1: Write the failing tests:** a document with `hold` decodes and draws the banner on Live and Spend; one without draws none; a reason with markup comes out as text; the mobile decoder accepts `hold` on `total` and on `repos[]`.
- [ ] **Step 2: Run** in `console/`: `npm run test:unit -- --maxWorkers=2 --testTimeout=60000 schema live spend`; in `mobile/`: `node --test src/feed/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** both again, and `npm run typecheck` in `console/`. Expected: PASS.
- [ ] **Step 5: Commit** `console, mobile: read and show a hold on new runs (#7539)`

---

### Task 9: Documentation and the whole path

**Files:**
- Modify: `SECURITY.md` (after "The operator's stop flag"), `website/content/security.md` (regenerate with `go run ./internal/clidoc`), `plugin/skills/working/SKILL.md`, `plugin/skills/update/SKILL.md`, the CLI reference and `console/docs/json-contract.md`, the notes of the release this ships in
- Test: `internal/cli/hold_end_to_end_test.go`

Decisions:
- Release notes: one highlight. Under `### Known limits`: `Until fugaro update has brought the project to this release, only a CLI of this release respects a hold.` `### For operators` gains no step.
- Use the notes file of the next release not yet tagged. At this writing `docs/releases/v0.54.0.md` exists and `v0.53.0` is the last tag; check with `git tag --sort=-v:refname | head -1`.
- `SECURITY.md`: a hold stops no credential of a running run, and the refusal repeats no name or reason.
- The skills: on a refusal that says `on hold`, tell the person who and until when, and do not retry or lift it unasked.

- [ ] **Step 1: Write the end-to-end test**, on the world of `pause_end_to_end_test.go`:

```go
// TestHoldEndToEnd: a run launched, then a project hold: its model call, lease and
//   finalize succeed; a second launch is refused with nothing stored; an older
//   CLI (holdGate bypassed) is refused by the service; the paused run's pause is
//   unmarked; after the lift both start
```

- [ ] **Step 2: Run** `go test ./internal/cli/ -run TestHoldEndToEnd -count=1`. Expected: PASS. A failure is a defect in an earlier task: fix it there.
- [ ] **Step 3: Write the documentation.**
- [ ] **Step 4: Run**, at the same time: `go test ./internal/cli/ -run Docs -count=1`, `go test ./plugin/... -count=1`, `npm run check` in `website/`. Expected: PASS.
- [ ] **Step 5: Commit** `docs: how to hold new runs, and what a hold does not stop (#7539)`

---

## Review and landing

- Tasks 2 and 4 to 6 decide what may start: `security-reviewer` reads Task 2, and the whole branch at the end.
- Tasks 1 to 7 and 9 ship together, because the service, the CLI and the daemon must agree on `launch_held`. Task 8 may be its own pull request: the console releases separately.
- CI is dispatched only when the owner says so.
