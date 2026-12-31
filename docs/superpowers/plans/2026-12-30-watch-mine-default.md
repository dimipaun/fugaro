# `fugaro watch` shows your own work: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `fugaro watch` shows the person's own work by default, its scan skips other people's runs, and the ready list is gone.

**Architecture:** The bucket scan (`internal/cli/watch_queued.go`) stops at another person's `task.json`. Live rows and orchestrator lines, which do not come from the scan, are filtered when drawn (`internal/watch`). `--json` never gets a filter it was not given by a flag.

**Tech Stack:** Go, Cobra, Bubble Tea. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-30-watch-mine-default-design.md`

## Global Constraints

- `watch --json` documents do not change by one field: rows, `ready[]`, `requested_by`, `held_by`.
- A row whose launcher is unknown is always shown.
- Names compare with `strings.EqualFold`, against the whole recorded value.
- Messages to a person: one line, at most about 140 characters. No prompt is added.
- New test files in `internal/cli` start with `//fugaro:labels watch`.
- Targeted tests only: `go test <pkg> -run '<names>' -count=1`, never a whole package.
- `git add <paths>`, never `-A`. Do not touch `.github/workflows/`.

## Review Focus

- The person's config `user` differs from their Google login: runs under either name show. (Task 2)
- `e` pressed while a "mine" scan is in flight: `loading` stays until a scan that read everyone lands. (Task 4)
- The Google login lookup hangs: `watch` opens within 3 s on the local names. (Task 2)
- Another person's `task.json` is corrupt or missing: the run shows as today, with no new error. (Task 3)
- `--repo` with `K`: the prompt counts the whole project's runs, not the narrowed repository's. (Task 4)

---

### Task 1: Remove the ready list

**Files:**
- Modify: `internal/watch/plain.go`, `render.go`, `tui.go`, `prstate.go`; `internal/cli/watch.go`
- Test: `internal/watch/{plain,render,tui,paused,console_parity,prstate}_test.go`, `internal/cli/{watch_finished,watch_drift,service_address,docs_pr_state}_test.go`
- Delete: `internal/cli/watch_prstate_test.go`, `internal/watch/testdata/ready_for_review_100.golden`
- Docs: `docs/generic-tool/spec.md:272`, `docs/gcp-live-checklist.md` (Check 1211), `plugin/skills/working/reference/status.md:78`

**Interfaces:**
- Produces: `RenderPlain(w io.Writer, project string, v View, o PlainOptions) error` (no `ready`).
- Keeps: `ReadyRow`, `ReadyRowsOf`, `ReadyForReview` (used by `json.go`); `NewPRState`, `PRStateOptions{Timeout, Bitbucket}`, `MergeNow`, `PRRepo`, `LookupRefused` and `bitbucketPRState` (used by `plan_status.go`).
- Removes: `PlainOptions.PRNote`, `RenderOptions.Ready`/`PRNote`, `TUIOptions.PRState`, `WatchDeps.PRState`, `PRState.Filter`/`Note`/`Version`/`Settle` and what only they use, `PRStateOptions.Disabled`, `prStateTimeout`, `prStateOnceWait`, `--no-pr-state`.

- [ ] **Step 1: Write the failing test.** Rename `TestWatchJSONAndPlainShowFinishedAndReady` to `TestWatchReadyIsJSONOnly`. Keep its JSON assertions. For the text frame assert:

```go
if strings.Contains(plain, "Ready for") || !strings.Contains(plain, "https://github.com/acme/app/pull/42") {
	t.Fatalf("the ready list is drawn, or the finished row lost its link:\n%s", plain)
}
```

- [ ] **Step 2: Run it.** `go test ./internal/cli/ -run TestWatchReadyIsJSONOnly -count=1`. Expected: FAIL, "the ready list is drawn".
- [ ] **Step 3: Remove the code** listed under Interfaces. Delete the tests that only prove the removed half (`TestWatchPlainReadySurvivesKeepFilter`, `TestReadyForReviewSurvivesTheFilter`, `TestRenderPlainReadySurvivesAFilteredView`, `TestTUIPRStateDropsMergedReadyRow`, the `Filter`/`Note` tests of `prstate_test.go`). Tests of the URL patterns, `ghEnv`, `classify`, the timeout and the process group stay; the ones that drive `Filter` are rewritten on `MergeNow`.
- [ ] **Step 4: Retarget the two pins.** `TestDocsDesignDocPinsTheHostOfThePRStateLookup` reads gh's argv from `plan status` instead of `watch`; move the helpers it needs from the deleted file into it. `TestWatchSendsAForeignServiceNothing` now asserts that `watch` sends the service no token for its own address either.
- [ ] **Step 5: Docs.** The amendment at `docs/generic-tool/spec.md:272` keeps the `gh pr view` sentence and says `plan status` is what asks it, and that `watch` lists no ready pull requests since #7547. Check 1211 is marked withdrawn, naming #7547. Drop the ready list sentences from `status.md` and the command's `Long`.
- [ ] **Step 6: Run.** `go build ./... && go vet ./internal/watch ./internal/cli && go test ./internal/watch/ -count=1 && go test ./internal/cli/ -run 'TestWatch|TestPlanStatus|Docs' -count=1`. Expected: PASS.
- [ ] **Step 7: Commit** `watch: drop the ready list and its pull request lookups (#7547)`.

### Task 2: Who "me" is, and the row filter

**Files:**
- Modify: `internal/cli/orchestrator_run.go` (`approvers`), `internal/watch/build.go`, `queued.go`, `filter.go`, the finished-run merge
- Create: `internal/cli/watch_mine.go`, `internal/cli/watch_mine_test.go`
- Test: `internal/watch/filter_test.go`, `internal/watch/json_test.go`

**Interfaces:**
- Produces:
  - `func localNames(ctx context.Context, lc *localcfg.Config) []string`: `lc.Me`, then `queuePerson`, no duplicates. `approvers` uses it too.
  - `func watchNames(ctx context.Context, lc *localcfg.Config) []string`: `localNames` plus `authenticatedUser` under `watchLoginWait`.
  - `var watchLoginWait = 3 * time.Second`
  - `RunRow.Requester string`: `AgentEntry.RequestedBy` for a live row, `RequestedBy` for a queued or finished one, cleaned. Not written to JSON.
  - `FinishedRun.RequestedBy string`
  - `RunFilter.Mine []string`: empty keeps every row. `Empty()` counts it.
  - `func IsMine(names []string, by string) bool`: true when `names` or `by` is empty, or on an `EqualFold` match.
  - `func RunningCount(v View, names []string) (running, others int)`: live rows only, not queued or finished.

- [ ] **Step 1: Write the failing tests.**
  - `TestFilterMine`: with `Mine: []string{"sam@example.com", "sam@corp.example"}`, rows by `Sam@Example.com`, by `sam@corp.example` and by nobody are kept, and one by `alex@example.com` is dropped. The launcher is `LaunchedBy`, else `Requester`.
  - `TestRunningCount`: two live rows of mine, three of Alex's, one queued and one finished of Alex's give `5, 3`.
  - `TestLiveRequesterStaysOutOfJSON`: `BuildJSON` of a live entry with `requestedBy` has no `requested_by`.
  - `TestWatchNamesBoundsTheLogin`: `authenticatedUser` blocks until its context ends and `watchLoginWait` is 10 ms; the answer is the local names.
- [ ] **Step 2: Run them.** Expected: FAIL to compile, the names are undefined.
- [ ] **Step 3: Implement.** `authenticatedUser` may ignore its context, so `watchNames` waits for it on a channel.
- [ ] **Step 4: Run** `go test ./internal/watch/ -run 'TestFilter|TestRunningCount|TestLiveRequester|JSON' -count=1` and `go test ./internal/cli/ -run 'TestWatchNames|Approver' -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `watch: know whose each run is (#7547)`.

### Task 3: The scan skips other people's runs

**Files:**
- Modify: `internal/cli/runs.go` (`readRunVia`, `runObjects`), `internal/cli/watch_queued.go`
- Test: `internal/cli/watch_queued_scan_test.go`

**Interfaces:**
- Consumes: `watch.IsMine`.
- Produces:
  - `readRunVia(..., sum bool, skip func(*task.Spec) bool)`. When `skip` is not nil and answers true for a parsed task, it returns after `task.json` with `runObjects.skipped = true`. The two callers in `runs.go` pass nil.
  - `scanWindow.Mine []string`, `scanResult.Theirs bool`
  - `queuedScanner.theirs map[string]bool`, keyed `slug/runID`, under `cacheMu`. Consulted only when `Mine` is set. After each full listing of a repository, IDs no longer listed are dropped.
  - `func (qs *queuedSource) SetEveryone(on bool)`: wakes the poll loop at once when `on`.
  - `func (qs *queuedSource) Loading() bool`: everyone is asked for, and the last good scan was not one that read everyone.
  - `startQueuedSource` and `fetchQueuedOnce` take `mine []string` after `repo`; nil reads everyone.

- [ ] **Step 1: Write the failing tests.** All use `openedScanner`.
  - `TestScanStopsAtAnotherPersonsTask`: Alex's run has a valid `task.json` with `requested_by` and a corrupt `launch.json`. Under `Mine` the scan returns no row and an empty note, because the corrupt object was never read. A second scan makes no `readRun` call for it.
  - `TestScanReadsATaskThatNamesNobody`: a task with no `requested_by`, and a corrupt `task.json`, give the same rows and note with and without `Mine`.
  - `TestScanEveryoneReadsWhatWasSkipped`: after a mine scan, a scan with `Mine` nil returns Alex's finished run.
  - `TestSetEveryoneLoadsUntilAFullScan`: call `SetEveryone(true)` while a mine scan is blocked, then release it. `Loading()` stays true until the next scan ends, and that scan starts without waiting for `queuedNextPoll`.
- [ ] **Step 2: Run them.** Expected: FAIL to compile.
- [ ] **Step 3: Implement.** `refresh` reads the mode once, at its start, and stores that value with the result; `Loading` compares against it.
- [ ] **Step 4: Run** `go test -race ./internal/cli/ -run 'TestScan|TestQueued|TestFinished|TestSetEveryone|TestWatch' -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `watch: the scan stops at another person's task (#7547)`.

### Task 4: The default, `--everyone`, `e`, the header and `K`

**Files:**
- Modify: `internal/cli/watch.go`, `internal/watch/tui.go`, `render.go`, `plain.go`, `keys.go`, `filter.go` (`MatchesRow`)
- Test: `internal/cli/watch_mine_test.go`, `internal/watch/tui_test.go`, `keys_test.go`

**Interfaces:**
- Consumes: Tasks 2 and 3.
- Produces:
  - `TUIOptions.Names []string`, `Everyone bool`, `SetEveryone func(bool)`, `Loading func() bool`
  - `func ScopeText(s Scope, sep string) string` with `type Scope struct { Hidden, Everyone, Unknown, Loading, Keys bool; Others int }`, passed as `Scope` in `RenderOptions` and `PlainOptions`
  - `func (f *Flow) SetCounts(running, others int)`

`ScopeText` answers, with `sep` as the separator:

| State | Text |
|---|---|
| mine, screen | `mine · e: everyone · 3 running by others` (no count at 0) |
| mine, text output | `mine · 3 running by others` |
| everyone, screen | `everyone · e: mine` |
| everyone, not loaded | `everyone · loading` |
| everyone, text output | `everyone` |
| nobody known | `everyone: cannot tell who you are, set user in the local config` |
| `--launched-by` given | empty, no line (`Hidden`) |

- [ ] **Step 1: Write the failing tests.**
  - `TestScopeText`: the table above.
  - `TestWatchShowsMineByDefault`: `seedWatch` plus a live run and a finished run by `alex@example.com`. `--once --plain` has neither, and has `mine · 1 running by others`. With `--everyone` it has both.
  - `TestWatchJSONIgnoresMine`: `--once --json` has Alex's runs, and its `runs`, `finished` and `ready` equal those of `--once --json --everyone`.
  - `TestWatchEveryoneRefusesLaunchedBy`: the error is `--everyone and --launched-by don't go together`.
  - `TestWatchLaunchedByReplacesMine`: `--launched-by alex@example.com` shows Alex's run and no scope line.
  - `TestWatchUnknownPersonShowsEveryone`: with no name known, Alex's run and the "cannot tell who you are" line show.
  - `TestWatchDegradedShowsMine`: text output hides Alex's row, and `--json` keeps it.
  - `TestKeyEToggles`: `e` shows Alex's live row at once, calls `SetEveryone(true)` and draws `loading`; when `Loading` turns false the next tick redraws without it; `e` again hides the row. With `--launched-by`, `e` does nothing.
  - `TestKillPromptCountsHiddenRuns`: with `RepoKey` set to another repository, the `K` prompt contains `4 running, 3 by others`. With no others it contains `4 running` and no `by others`.
- [ ] **Step 2: Run them.** Expected: FAIL to compile.
- [ ] **Step 3: Implement.** The names are read once, before the screen opens. `emit` and `rebuild` set `RunFilter.Mine` unless everyone is on, `--launched-by` is given or no name is known; `emit` never sets it under `--json`, and the scan gets nil there. Counts for `K` are taken before `FilterRepo`, the header's after it. The scope line is drawn above the orchestrator's, outside the scrolling body. Add `e` to the help and key lines. Flag help: `show everyone's runs, not just your own`.
- [ ] **Step 4: Run** `go test ./internal/watch/ -count=1` and `go test ./internal/cli/ -run 'TestWatch|Laconic' -count=1`. Expected: PASS. Re-record golden files only for the new line.
- [ ] **Step 5: Commit** `watch: show your own work by default (#7547)`.

### Task 5: The orchestrator's lines

**Files:**
- Modify: `internal/orchestrator/caps.go`, `sweep.go`; `internal/watch/health.go`; `internal/cli/watch.go`, `internal/watch/tui.go`
- Test: `internal/watch/health_test.go`

**Interfaces:**
- Consumes: `watch.IsMine`, the names and the mode of Task 4.
- Produces:
  - `func (w WorkItem) ApprovedBy() string` in `internal/orchestrator`: `Approved.By`, else `SpentApprovalBy`. `notMine` uses it.
  - `const HeldByApprover = "its approver: only a daemon of "`, used by `sweep.go`. The stored text does not change.
  - `OrchestratorSnapshot.ApprovedBy map[string]string`: every item read, finished and failed ones too, by ID.
  - `OrchestratorItem.By`, `OrchestratorWaiting.By string`: not written to JSON.
  - `func (l *OrchestratorLine) Mine(names []string) *OrchestratorLine`: a copy without the items and waiting entries another person approved; nil for nil.

- [ ] **Step 1: Write the failing tests.**
  - `TestOrchestratorLineMine`: for Sam, Alex's overdue, held, blocked and needs-you items are gone; Sam's, and one nobody approved, stay; the detail line and `Unapproved` are unchanged; the original line is not modified.
  - `TestHeldByApproverWording`: two items held by `HeldByApprover + "alex@example.com starts it"` give `  held       2 for alex's orchestrator to start`, and the JSON document still has the stored text.
- [ ] **Step 2: Run them.** Expected: FAIL to compile.
- [ ] **Step 3: Implement.** The short name is `runview.LauncherShort`. `emit` and `rebuild` call `Mine` under the same condition as `RunFilter.Mine`.
- [ ] **Step 4: Run** `go test ./internal/watch/ -count=1` and `go test ./internal/orchestrator/ -run 'Sweep|Caps|Held' -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `watch: hide what another person's orchestrator holds (#7547)`.

### Task 6: Docs and generated files

**Files:** `internal/cli/watch.go` (`Long`), `plugin/skills/working/reference/status.md`, `website/content/cli-reference.md`, `scripts/live-checks/lib/fugaro-surface.tsv`, `docs/releases/v0.54.0.md` (the next version's file if 0.54.0 is already tagged)

- [ ] **Step 1: Write.** `Long` and `status.md` say: `watch` shows your own work; `e` or `--everyone` shows all; `--launched-by` replaces that; `--json` always has every row. Release line: `fugaro watch` shows your own runs by default (`e` or `--everyone` for all) and no longer lists ready pull requests; `--no-pr-state` is gone.
- [ ] **Step 2: Regenerate** the CLI reference with `go run ./ee/clidoc`, and the surface file with `go test ./scripts -run TestLiveCheckCLISurface -update-live-check-surface`.
- [ ] **Step 3: Run** `go test ./internal/cli/ -run 'Docs|Laconic' -count=1`, `go test ./plugin/ ./scripts/ -run 'Skill|Surface' -count=1`, `go test ./ee/clidoc/ -count=1`, and `git grep -n 'no-pr-state' -- internal plugin website scripts` (nothing). Expected: PASS.
- [ ] **Step 4: Commit** `docs: watch shows your own work (#7547)`.

**Left for the owner, for the pull request body:** `website/public/images/fugaro-watch.txt` and its picture still show the old list; they are a real recording and need a new one.
