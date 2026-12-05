# Console fixes (late Nov 2026): reconciliation

Checked against `origin/main` at `c5f777f72` on 2026-11-28. Where this document disagrees with [spec.md](spec.md), this document wins.

**Scope.** One spec, five independent parts. They share no data and no interface, so they are planned as five modules rather than one capability: `halt-menu`, `graph-window`, `edit-dialogs`, `coordinator-floor`, `active-listing`. No module depends on another.

## Spec concept, what the repository already has

| Spec concept | What the repository has |
| --- | --- |
| "Big red halt fleet button" | `drawHalt` in `console/src/renderer/entry.ts`, drawn **disabled** by `disabledWrite` (`console/src/renderer/writes.ts`); it calls nothing |
| Halting the fleet | `fugaro budget kill --all` (`internal/cli/budget.go`, `runBudgetKill`); no `fugaro halt` exists |
| Count of jobs to stop | `budget show --json`, field `running` (`showRun` rows), per repository |
| Burger menu | None. The only header disclosure is the installation switcher, `drawSwitcher` in `entry.ts` |
| Graph data layer | `fugaro plan status --json --all` (`internal/cli/plan_status.go`), reading the run index built by `docs/console-fixes/` |
| "Done" / "in progress" / "to do" | `internal/plan/state.go`: `StateDone`, `StateRunning`, `StateBlocked`, `StateReady`, `StateNotStarted`, `StateCancelled`, plus `Closed` |
| Collapsing done work | Finished releases only collapse into chips (`chipGroups`, `GraphChipGroup` in `console/src/renderer/graph/model.ts`) |
| Edit button plus dialog | The settings pencil (`settingsPencil`, `console/src/renderer/screens/projects.ts`) and its modal window (`console/src/main/confirm.ts`, `console/src/renderer/confirm.ts`), from `docs/console-settings-edit/` |
| Semantic version compare | `meetsCliFloor`, `parseCliVersion`, `compareMinors` in `console/src/shared/version.ts`; all numeric |
| `fugaro run ls` | `fugaro runs ls` (`internal/cli/runs.go`) |
| The 429 fix | #3721 (`704a7f979`, no per-run execution read) and #3726 (`f65cf0ded`, `retryRead` backoff in `internal/backend/gcp/read_retry.go`) |

## Assumptions

- A1. "Fleet" means every run of the installation's project: `budget kill --all`, not one repository.
- A2. "Jobs" in the halt dialogue means runs in flight, as `budget show --json` reports them.
- A3. "In-progress, blocked, ready and to-do" map to `running`, `blocked`, `ready` and `not-started`. `cancelled` counts as done.
- A4. "Next three steps" means up to three dependency hops downstream of an open task, along the plan's edges.
- A5. "Thousands of historical tasks" means plan tasks across every `docs/**/*.graph.json` (35 plans, about 892 nodes today) together with the runs joined to them.
- A6. "Inline edit box" means a text control that edits a setting or stored value in place. The launch form, the Add-project wizard, the search box and the graph's selects are inputs, not settings, and stay as they are.
- A7. "The latest CLI, 0.30.5" refers to a build after the newest tag. The tag on `origin` is `v0.30.4`.

## Findings

### halt-menu

- **F1 (Wrong).** The halt button does nothing. `drawHalt` returns `disabledWrite(...)`. `writes.ts` draws writes "as designed and refused", with no listener and no IPC. `budget kill` and `budget resume` are on `NEVER_REACHABLE` in `console/src/main/ipc.ts`, pinned by `console/test/unit/ipc.test.ts`. Moving the button changes nothing unless the write becomes real (D3530).
- **F2 (Gap).** `budget kill` prints no count and has no `--json` or dry run. The count has to come from `budget show --all --json`. Without `--all` it covers only the project config's repositories, while `kill --all` halts every repository the database knows. Its top-level `running` array is already the whole list (`internal/cli/budget.go`), and it is read just before the dialog opens (D3532).
- **F31 (Gap).** The console has a second halt control: the Live screen's disabled "Halt project" (`live-halt` in `console/src/renderer/screens/live.ts`). The spec's acceptance is "reachable only via the burger menu" (D3548).
- **F32 (Gap).** Making a kill reachable touches three more console mechanisms. `NEVER_REACHABLE`'s `budget kill` row matches every flag, so it needs an `except` for the new operation plus flag rows that keep `--repo` and `--workspace` out of reach. `REDUCED_VIEW_OPERATIONS.kill` is empty and pinned by name in `ipc.test.ts`. `ConsoleHandlers` (`ipc.ts`) is a mapped type that `console/src/main/index.ts` must satisfy for each operation.
- **F33 (Gap).** `licence.save` carries the key in an IPC payload from the renderer. A dialog that leaves that route open guards nothing (D3549).
- **F3 (Rule).** CLAUDE.md: "Do not add a confirmation step 'for safety'… raise first". `docs/no-prompt-policy/spec.md` covers the CLI. The console already has a confirm window (`console/src/main/confirm.ts`, D2902). Raised as D3531.
- **F4 (Exists).** The switcher's disclosure (`aria-haspopup`, `aria-expanded`, Escape and outside-click to close) is the pattern for a header menu. `docs/console-styling/spec.md` §2 and §4.1 describe the header and are pinned by `internal/cli/docs_console_styling_test.go`, so a new menu changes that table.
- **F5 (Rule).** Older docs describe kill as a "typed confirmation" write (`docs/desktop-console/implementation-plan.md` Task 5.2, `docs/console-coordinator-v2/reconciliation.md` F16). The no-prompt policy supersedes typing anything back. The dialog asks for one click, never typed text.

### graph-window

- **F6 (Wrong).** The graph does not fetch "every node ever created" from a history store. It reads every plan in the checkout. `canvasRead` (`entry.ts`) always sends `{ all: true }`, so closed tasks are never dropped (`runPlanStatus` drops `Closed` only without `--all`).
- **F7 (Gap).** The cost is a fan-out. `planIndexRuns` makes one run-index query per node of every plan, then one per PR found, at `planIndexWorkers = 8`. Each `runindex` `firestoreReader.List` also re-reads the summary and the RTDB overlay. That is about 900 queries, plus up to `planMaxLookups = 32` gh lookups, every `GRAPH_REFRESH_MS` (60 s). Fixed by D3535.
- **F8 (Gap).** `--no-merges` (console-fixes IR4) has landed but is never sent: `PLAN_STATUS_NO_MERGES_CLI_FLOOR = null`. Fixed by D3539.
- **F9 (Gap).** ELK lays out every node, including the ones a chip hides (`visibleNodes` in `screens/graph.ts`: "the layout still placed them"). The window has to shrink what is laid out, not only what is drawn.
- **F10 (Gap).** `planMaxArtifacts = 64` turns a read into an error, and the repository has 35 plan graphs, adding roughly one a day. The graph will fail outright within weeks (D3542).
- **F11 (Exists).** The console-fixes plan's 37 build tasks have all landed (only the never-raised R-index-fields and R-map-shape have no commit). The `docs/status.md` row reading 34/37 is stale and is left to whoever merges, per CLAUDE.md. R-index-fields described exactly the per-plan join D3535 now takes.
- **F12 (Gap).** No CI test pins graph load time. Checks 870 and 871 (`scripts/check-870-run-index-timings.sh`) are owner-run and not yet run.

### edit-dialogs

- **F13 (Exists).** Every `settings --json` key with `writable: true` already uses the pencil plus dialog. `console/test/unit/projects.test.ts` pins "no box to type a value into".
- **F14 (Gap).** The licence key is an inline `<input>` with "Keep this key" (`licenceForm` in `console/src/renderer/screens/licence.ts`), saved through `licence.save` (`console/src/main/licence-store.ts`). It is not a settings key, and the settings window never draws sensitive rows, so the dialog needs a licence phase of its own that never shows the key back.
- **F15 (Gap).** The model and image "add" controls swap in inline forms (`writeControl` in `console/src/renderer/manage/shell.ts`, `MODELS_ADD_FIELDS`, `IMAGE_ADD_FIELDS`) before the confirm window. In scope per D3536.
- **F16 (Gap).** The entry phase (`drawEntryPhase` in `console/src/renderer/confirm.ts`) is a plain `dl` with the error in a `<strong>` beside the control. There is no label column, no width rule and no help-text slot per field. D3537 sets the rules.
- **F17 (Exists).** The Claude Design brief for the console is `docs/console-styling/spec.md` §10. No DesignSync use exists.

### coordinator-floor

- **F18 (Wrong).** No string comparison exists. All the checks are numeric (`meetsCliFloor`). The tab refuses because `ORCHESTRATOR_MAP_CLI_FLOOR = null` and `orchestratorMapSupported` returns false for a null floor. `orchestrator map` is in every tag from `v0.28.0` (#3584, `ee/orchestrator/cli/map.go`), and its wiring from `v0.29.0` (#3923).
- **F19 (Wrong).** The message is broken. `renderCoordinatorFloor` (`console/src/renderer/screens/coordinator.ts`) draws `ORCHESTRATOR_MAP_CLI_FLOOR ?? ''`, so it reads "needs fugaro  and this CLI is 0.30.5", with no required version and no fix. `NO_ORCHESTRATOR_MAP` (`console/src/source/source.ts`) names neither version.
- **F20 (Rule).** The spec's "minimum version from project settings" contradicts D3265 (`docs/required-version-stamp/`), which keeps the project's required-version stamp out of console reads. Settled by D3538.
- **F21 (Gap).** Thirteen `*_CLI_FLOOR` constants in `version.ts` are `null`. Four of them gate on a contract rather than on a command existing: `LICENCE_KEY_CLI_FLOOR` is a security floor held with `PRODUCTION_KEYRING` by `spawn.test.ts`, and `MODELS_ADD_CLI_FLOOR`, `IMAGE_ADD_CLI_FLOOR` and `SETUP_CLI_FLOOR` gate writes on a dry-run document. The recorded process ("the release that ships the command sets this constant… a release step") was missed at least twice. D3539 adds an audit and a guard.
- **F22 (Exists).** `console/test/unit/version.test.ts` pins the null floor (`toBeNull()` and the literal `= null` line), and `entry-wiring.test.ts` and `bound-source.test.ts` mock it as null. They are flipped along with the floor.

### active-listing

- **F23 (Wrong).** The command is `fugaro runs ls`, not `fugaro run ls`.
- **F24 (Exists).** The flood is fixed. #3721 stopped the per-run `executions.get` for runs the window listing already covers, and #3726 retries a 429 on reads with `readBackoff` 2/4/8/16 s plus jitter, honouring `Retry-After` up to 30 s. Pinned by `TestLsAsksForNoExecutionTheListingLacks`, `TestRunPlanTaskLaunchReadsNoExecutionPerRun`, `TestLiveSetOneExecutionList` and `TestAReadRefusedForQuotaIsRepeated`.
- **F25 (Wrong).** No server-side "running" filter exists. The pinned client's `ProjectsLocationsJobsExecutionsListCall` offers `PageSize`, `PageToken` and `ShowDeleted`, with no `Filter`. `ActiveOnly` is filtered client-side in `Backend.list` (`internal/backend/gcp/run.go`). D3540 bounds the listing instead.
- **F26 (Gap).** Two listings still scale with retained history. `runs ls --state running|launching` with no `--since` (`liveRuns`, `internal/cli/runs_live.go`) pages through every retained execution. `Sweeper.Sweep` (`internal/budget/sweep.go`, run by `fugaro history`) lists with an empty `ListFilter{}` and keeps only non-terminal executions (`liveExecutions`).
- **F27 (Gap).** In the indexed window path, one stale index entry still marked active pulls `executionsSince` back to its start, so one bad entry widens every listing.
- **F28 (Gap).** `watch --interval` takes any positive duration (`internal/cli/watch.go`). Its help names two defaults (10 s frames, 5 s polling). The degraded path (`runWatchDegraded`) lists on every tick.
- **F29 (Exists).** The console runs no enumeration of its own. Every read is a CLI child from `console/src/main/spawn.ts`: `runs ls --json`, `watch --json` (one long-lived child), `plan status --json`, `graph --json`. Pinned by the spawn and IPC allow-list tests.
- **F30 (Gap).** The fake logs every request (`gcpfake.Server.Requests()`), but no test bounds the number of list *pages* against history size.

## Decisions

All answered by the owner on 2026-11-28. Resolutions D3532 and D3542–D3549 have one defensible answer and are stated as such.

| # | Question | Answer |
| --- | --- | --- |
| D3530 | Does the menu's halt action really halt? | **Yes.** It runs `budget kill --all` through a new IPC operation driven from the main-process confirm window, so the renderer cannot reach a kill without the dialog. This reverses the 2026-10-28 refusal for kill only. `budget resume` stays on `NEVER_REACHABLE`. The allow-list change gets an independent review (F1). 2026-11-28 |
| D3531 | Is a console confirmation dialog allowed? | **Yes.** The dialog belongs to the click, like the settings window (D2902). `budget kill` itself still asks nothing, and the dialog never asks for typed text (F3, F5). 2026-11-28 |
| D3532 | (resolution) What the dialog counts and says | It counts runs in flight from `budget show --all --json` (the top-level `running` array), read when the dialog opens and stated as of then: "Halt N running runs in <project>?" with **Halt** and **Cancel**, Cancel focused. A failed count read still offers the halt and says the count is unknown (F2). In the reduced mode the halt is hidden and refused, like every kill control (`.claude/rules/console.md`). *Amended after review (2026-11-28): `--all` and the top-level array replace "summed over repositories", which undercounted (F2). The reduced-mode clause was replaced in round 2, since the reduced mode withholds every kill control.* |
| D3533 | Done tasks in the graph | **One "N done" node per plan**, which pages its tasks in lazily when expanded. 2026-11-28 |
| D3534 | Where the window is computed | **In `plan status`.** Under a new `--window` flag the CLI returns open tasks, each open chain cut at three hops downstream with a "+N more" count, and a per-plan done count. A paged `--expand` read returns one plan's done or far nodes. The console sends `--window` in place of `--all`. New flags change the spawn allow-list (security review, §5.1 table, pinning tests). 2026-11-28. *Amended at planning (2026-11-28): "by default" became "under `--window`", because a default `nodes` that silently held fewer nodes would change a field's meaning (CLAUDE.md, "A field never changes meaning"). The plain `plan status --json` is unchanged.* |
| D3535 | The per-task index fan-out | **One query per plan.** A range on the `plan_task` prefix, or a plan field on index entries, whichever Firestore indexes support (U1). A new index or field ships inside `fugaro update`, and `runs reindex` backfills it. 2026-11-28 |
| D3536 | Edit-pattern scope | **The licence key and the model and image add forms.** Launch form, wizard, search and selects stay (A6). 2026-11-28 |
| D3537 | Dialog layout | **Built to written rules now:** a label column, aligned controls, a width per control type, a help line per field, and the error under its own field. A later Claude Design pass may refine it. Goldens are re-recorded by the owner. 2026-11-28 |
| D3538 | Coordinator minimum | **Feature floor only.** `ORCHESTRATOR_MAP_CLI_FLOOR = '0.29.0'`. The message names the installed version, the needed version and `CONSOLE_CLI_UPGRADE_COMMAND`. The project stamp stays out (D3265). The spec's "from project settings" is declined (F20). 2026-11-28 |
| D3539 | Null floors | **Audit all, plus a guard.** Every null floor whose command a tag already carries is set to that tag. `scripts/release.sh` lists, without refusing, any floor still null whose command the new tag registers, so the release cut sets it. 2026-11-28. *Amended after review (2026-11-28): this plan sets `PLAN_STATUS_NO_MERGES_CLI_FLOOR` (the graph needs it) and builds the audit and the release line. Each other shipped floor becomes its own follow-up task, because setting one turns on a feature path with its own tests. The four contract floors (F21) are excluded. Intent kept.* |
| D3540 | Bounding active listings | **By the longest a run can live.** Every `ActiveOnly` listing with no tighter `Since` gets `Since = now − max(LongestTaskTimeout, MaxRunTime) − the backend's mint skew − 1h`. That covers `liveRuns` and `Sweeper.Sweep`. An index entry marked active but older than that bound no longer widens the window (F27). 2026-11-28. *Amended after review (2026-11-28), not the original text: the answer was "bound by MaxRunTime (24 h)", but `backend.Backend.LongestTaskTimeout`'s contract (`internal/backend/backend.go`) says a caller bounding how long a run may be active must use `max(LongestTaskTimeout, MaxRunTime)`, and a Batch job may queue before it runs (`batchMintSkew`). The intent (a bound set by run lifetime, never by history) is kept. Confirm under O3.* |
| D3541 | Polling floor | **`--interval` below 5 s is refused** with one line naming the floor. Defaults unchanged. 2026-11-28 |
| D3542 | (resolution) The 64-plan cap | `planMaxArtifacts` rises to 512. With D3535 a plan costs one query, so the cap guards against a runaway directory, not against a normal docs tree (F10). |
| D3543 | (resolution) The call budget test | A `gcpfake` test with 40 active executions and 10,000 older terminal ones: `runs ls --state running`, `runs ls` and `Sweeper.Sweep` each make at most `ceil(executions inside the bound / 100) + 1` list calls and no `executions.get`. The bound is asserted against history sizes of 100 and 10,000, and the count must not change (F30). |
| D3544 | (resolution) The menu | A header button "More" (burger glyph, `aria-haspopup="menu"`) at the right end, after the gauge, built on the switcher's disclosure. Halt fleet is its only item today, drawn with the danger colour inside the menu. The header table in `docs/console-styling/spec.md` changes with it. |
| D3545 | (resolution) The window's words | States map per A3. "Current task" means every open task. A chain is cut at three hops from the nearest open task. "+N more" is one node per cut point, and expanding it reads the next page. |
| D3546 | (resolution) The console's listing path | Already the CLI's (F29). One test pins that the console has no spawn row reading Cloud Run outside `runs ls`, `watch` and `graph`. |
| D3547 | (resolution) Proving "under a second" | A hermetic test bounds `plan status --window`'s index queries to one per plan plus one per distinct PR of an open task. Done tasks' PRs are not queried in the window path. Owner Check 970 times the default read and the console's first paint on project `fugaro`. *Amended after review (2026-11-28): "one per open PR" is now stated for the window path only. The plain read still queries every PR it finds.* |
| D3548 | (resolution) The second halt control | The Live screen's disabled "Halt project" (`live-halt`) is removed, so the menu is the only halt (F31). Added after review. |
| D3549 | (resolution) The licence key's route | `licence.save` leaves `CONSOLE_OPERATIONS`. The key travels only from the confirm window to the main process, which calls `licence-store` (F33). Added after review. |

No answer departed from the recommendation, and none was "your call". D3540 was amended after review (O3).

## Open tensions

None.

## Open items

- O1. Spec §3 allows "a visual redesign from Claude Design based on a screenshot". D3537 builds to rules. A later canvas pass is the owner's to start, and it is not a task here.
- O2. The `docs/status.md` console-fixes row (34/37) is stale (F11). Whoever merges this plan updates it, per CLAUDE.md.
- O3. D3540 was amended after review (run lifetime is `max(LongestTaskTimeout, MaxRunTime)` plus mint skew, not a flat 24 h). The owner confirms the amended text.
- O4. The edit-dialogs main side (ED2a, ED2b, ED3) is re-sliced before launch: round-3 review found missing files (the source layer's `CliBackedHandlers`, `licence-state.test.ts`, a licence kind in the renderer's confirm view, the licence bridge in `entry.ts`, the add flows in `main/modelsadd.ts` and `main/imageadd.ts`).
- O5. Whether `fleet.halt` answers while the licence is lapsed (`docs/lapse-read-only/spec.md`): halting spends nothing, but the lapse refuses writes. An owner decision, and the operation row's shape in RH follows it (`assertReachableSurface`). *Settled by the code (2026-12-04): the `fleet.halt` row carries no `refusedAfterLapse`, so the halt answers during a lapse (`docs/console-fixes-dec/` F9).*

## UNVERIFIED

- U1. Whether the existing `slug_plan_task_updated_at` composite index serves a prefix range on `plan_task`, or a new plan field and index are needed. Settled by the D3535 task (2026-11-30) against the Firestore index rules: the existing row serves it — the range is ordered first, as the service requires, and the repository equality is that row's first field — so no new index and no new field ship. Check 970 still confirms it end to end.
- U2. That the Cloud Run REST API (not only the pinned Go client) has no list filter for executions. Settled by the API reference. D3540 does not depend on it.
- U3. That 0.30.5 exists. The newest tag on `origin` is `v0.30.4` (A7). Nothing in the plan depends on it.
- U4. That `Sweeper.Sweep` needs no terminal execution older than 24 h. `liveExecutions` skips terminal ones, but the task re-reads every use of `execs` before it bounds the listing.
