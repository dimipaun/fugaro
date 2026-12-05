# Console fixes (December 2026): reconciliation

Checked against `origin/main` at `14e17d797` on 2026-12-04, with live reads on project `fugaro` (CLI 0.33.1, console 0.129.0). Where this document disagrees with [spec.md](spec.md), this document wins.

**Scope.** Five independent modules, approved by the owner (D3700): `app-menu`, `flat-live`, `one-scroll`, `graph-fast`, `coordinator-live`. They share no data and no interface. They meet only in shared console files (`entry.ts`, `base.css`, `version.ts`), which the plan sequences by level.

## Spec concept, what the repository already has

| Spec concept | What the repository has |
| --- | --- |
| "Pseudo burger menu" | `drawMore` in `console/src/renderer/entry.ts` (burger svg, "More", one item "Halt fleet"), from D3544 (`docs/console-fixes-late-nov/`) |
| Native application menu | `installationsMenuTemplate` / `installMenu` in `console/src/main/picker.ts`: Installations…, update items, crash reports, Quit, `editMenu`, `windowMenu` |
| Halt Fleet with confirmation | `fleet.halt` → `haltFleetFor` in `console/src/main/index.ts` → `createHaltFleet` (`console/src/main/halt.ts`): counts with `budget show --all --json`, opens the confirm window, runs `budget kill --all` on a yes (`docs/console-fixes-late-nov/contract-halt.md`) |
| Live tab grouped by repo | `buildLiveModel` / `repoBlock` in `console/src/renderer/screens/live.ts` (`section.live-repo` per repository, `live-orphans`) |
| `fugaro watch` grouped by repo | `RepoBlock`, `View.Repos`, `Build` (`internal/watch/build.go`); `Render` (`render.go`); `RenderPlain` (`plain.go`); `Cursor{Slug, Run}` (`cursor.go`); `KillRepo` (`keys.go`) |
| A job spanning several repos | A run writes **one** repo (`task.Spec.Repo`). It may read others (`ContextRepos`, `internal/task/task.go`). Cross-repo work is a change set of several runs (`ChangeSet.Members`) |
| Launcher, recipe | `launched_by` and `recipe` on `watch --json` rows (`JSONRun`, `internal/watch/json.go`) and on `runs ls --json` (`internal/runview/runview.go`) |
| Inner scroll boxes | `div.live-runs` (320 px, both axes, table `min-width: 1080px`), `div.live-orphans`, `ol.run-log-tail` (220 px), `ol.run-log-list` (320 px), `div.graph-canvas-pane` (`overflow-y: auto`), `div.console-switcher-menu` (70vh), `pre.installation-issue-lines`, `.console-confirm-task` (40vh) |
| Graph source filter | `plan status --window` / `--expand` (`internal/cli/plan_status.go`, `internal/plan/window.go`), landed in v0.32.0 (#4549) |
| Graph layout in a worker | Already: `GraphLayoutClient` over `elk-worker.min.js` (`console/src/renderer/graph/layout-client.ts`) |
| Coordinator data | `orchestrator map --json` (`ee/orchestrator/cli/map.go`, `MapDoc` in `internal/orchestrator/mapdoc.go`, built by `ee/orchestrator/mapbuild.go`) |
| Overlap warning | `dependencyEdges` and `overlapEdges` (`mapbuild.go`), `COORDINATOR_OVERLAP_WARNING_WORD` |

## Assumptions

- A1. "Halt Fleet" is the existing halt (`budget kill --all` on the active installation, with the count dialog), moved, not redefined.
- A2. "Job" means a run, as `watch` and `runs ls` list them.
- A3. "Today's data" means this repository's 42 plan graphs (1003 nodes) and its run index as of 2026-12-04.
- A4. "Typical project" means project `fugaro`. "About one second" is measured from the click to the first painted graph, on a warm CLI.
- A5. "Orchestrator" means an orchestrator node of the project (`orchestrator/<project>~<name>`), not a Claude session as such.
- A6. "Every tab" includes the Run detail screen and the confirm window, but not popup menus (D3707).

## Findings

### app-menu

- **F1 (Exists).** A native menu is already installed in every mode (`installMenu` in `picker.ts`, called from `index.ts`). A Fleet menu extends that template, so no second menu mechanism is needed.
- **F2 (Gap).** A menu click runs in main. The reduced-mode gate is applied in the IPC wrapper (`reducedModeHandlers`, `REDUCED_VIEW_OPERATIONS.kill = ['fleet.halt']` in `console/src/main/ipc.ts`), and `halt.ts` says it is "not this module's gate". Calling `haltFleetFor()` directly would skip the gate (D3701).
- **F3 (Gap).** Main has no push channel to the renderer: the surface is invoke-only, with no `webContents.send` and no `ipcRenderer.on`. The halt's outcome line (`haltLineOf` in `entry.ts`) is drawn in the renderer today, so a menu-driven halt needs its outcome shown somewhere main controls (D3701).
- **F4 (Gap).** The `manage-project` role is checked only in the renderer (`roles.can` in `drawMore`). Main does not know it (D3701).
- **F5 (Exists).** No accelerator or `globalShortcut` exists. The confirm window refuses Enter and Escape (`before-input-event` in `console/src/main/confirm.ts`), so Cancel stays the default (D3702).
- **F6 (Gap).** The console also ships for Windows and Linux (`SUPPORTED_PLATFORMS` in `console/fuses.ts`). The same template shows there as a per-window menu bar, so the Fleet menu and the accelerator's `CmdOrCtrl` form apply there too.
- **F7 (Rule).** D3544 (late-Nov) put Halt fleet in a header "More" menu. That is superseded here. `docs/console-styling/spec.md` §2.1 ("More menu" and "Halt fleet" rows) and §4 (`… · gauge · More menu`) describe it and change with it. Tests that pin it: `entry-wiring.test.ts`, `console/test/e2e/halt.spec.ts`, `gating.spec.ts`.
- **F8 (Exists).** "+ Add installation" (`RAIL_ADD_LABEL`) and "Add project" (`RAIL_ADD_PROJECT_LABEL`) live in the switcher popover's foot in `entry.ts`. The picker window has its own `ADD_PROJECT_LABEL` (D3703).
- **F9 (Wrong).** `contract-halt.md` and the late-Nov reconciliation call the lapse behaviour open (O5). The code has settled it: the `fleet.halt` row carries no `refusedAfterLapse`, so the halt answers during a lapse. The menu keeps that behaviour.

### flat-live

- **F10 (Wrong).** The spec says "a job can span several repos". A run writes exactly one repository. What spans repos is a run's read-only `context_repos`, or a change set of several runs (D3705).
- **F11 (Gap).** The grouping is structural in `watch`: the data model (`View.Repos`), the TUI cursor (`Cursor{Slug, Run}`, a header row per repo, collapse with space), the plain printer and the per-repo kill keys (`KillRepo`, `ResumeRepo`) all hang off it. `watch --json`'s `runs[]` is already flat, but `BuildJSON` appends it block by block, and the `JSONRun.Job` comment says "The grouping stays by repository".
- **F12 (Gap).** The per-repo budget figures (cap, burn, sparkline, kill banner) are drawn inside the repo blocks of both views. A flat list has to move them or drop them. The owner dropped them (D3704).
- **F13 (Gap).** No run row carries `context_repos`. `watch` builds from the RTDB `Agents` tree (`State` in `internal/watch/state.go`), and neither `RunRow`, `JSONRun` nor `runview` has the field. A `repos` column needs it written where both readers can see it (D3705, U2).
- **F14 (Exists).** `launched_by` and `recipe` are on both JSON shapes. `JSONFinished` lacks `recipe`, which FL3b adds so the recipe filter covers finished rows. `watch` filters only by `--repo` and `--all`, and `runs ls` has `--state`, `--mine` and `--repo` (D3706).
- **F15 (Rule).** "A field never changes meaning" (CLAUDE.md): `repo` and `slug` keep their meaning, `repos[]` (the per-repo budget array) stays in `watch --json` for other readers, and the new multi-repo list is a new field name. `watch --json` has no version field. Row order is not a field.
- **F16 (Exists).** The flat order exists per block (`sortRuns`, D1704: rows keep watch's order, and the console does not re-sort). Applied once across all runs, it becomes the flat default.
- **F17 (Gap).** Pinned by `console/test/unit/live.test.ts` (`model.repos[0].runs`), `console/test/e2e/live.spec.ts` (`.live-repo-name`), the parity pair `live-parity.test.ts` / `internal/watch/console_parity_test.go`, the TUI and plain goldens in `internal/watch/testdata/`, and the Live screenshots (owner re-records). Docs that describe the blocks: `docs/desktop-console/spec.md` (the "repository block") and `docs/generic-tool/spec.md` (space folds a block). The origin is `docs/m9-budget-and-dashboard/spec.md` ("grouped by repository").

### one-scroll

- **F18 (Exists).** The page already has one scroller under a fixed header: `main.console-page { overflow-y: auto }` in `console/src/renderer/theme/base.css`. "One scroll bar for the whole window" means this pane. The window itself never scrolls.
- **F19 (Gap).** Inner scrollers are listed in the table above. Pinned by `live.test.ts` ("the runs table's own scrolling box"), `graph.test.ts` ("graph: never scrolls across") and `confirm-view.test.ts` ("gives the task box a rule that scrolls it").
- **F20 (Gap).** No shared ellipsis-plus-full-value helper exists. `.notice-title` and the reduced chip clip with CSS, graph titles are cut in code (`cutTitle`), and there are about 24 ad hoc `title` attributes. The live table forces `min-width: 1080px`.
- **F21 (Gap).** Nothing stops a later change from adding a scroller. A unit test that scans the stylesheets for `overflow*: auto|scroll` outside an allow-list would pin it (D3707).

### graph-fast

- **F22 (Wrong).** The spec's "likely causes" are mostly wrong. No CLI spawn is synchronous (`spawn` in `console/src/main/spawn.ts`), and layout already runs in a Web Worker. The real causes follow.
- **F23 (Gap).** The window has shipped since v0.32.0 but is never used. `PLAN_STATUS_WINDOW_CLI_FLOOR = null` (`console/src/shared/version.ts`), so `canvasRead` in `entry.ts` sends `{ all: true }`. It stays null because `console/scripts/floors-table.json` excludes it with a stale note ("GW2b … has not landed"), and the release audit (`floors-release.mjs`, run with `|| true` in `scripts/release.sh`) never sees it.
- **F24 (Wrong).** The window would not help as it stands. Measured on 2026-12-04, `plan status --json --window` took **33.3 s and returned 951 of 1003 nodes**. With `--no-merges`, which the first paint sends, it took 33.6 s and returned 981 nodes, 316 of them `done`. The cause is in `answerOf` (`internal/plan/state.go`): a recorded task whose merge is not known is `StateDone` with mark `MergeUnknown`, and `Closed` needs an empty mark. `planMaxLookups = 32` leaves the rest unknown: "760 more pull requests than the 32 this read looks up". `openGraphOf` (`internal/plan/window.go`) keeps every task that is not `Closed`, so the window filters almost nothing (D3708).
- **F25 (Gap).** About 200 `not-started` tasks belong to plans that are stopped, superseded or never launched. Open by state, they are not active work (D3709).
- **F26 (Gap).** The 33 s is the source read, not merges: `--all --no-merges` takes the same time. `planIndexByPlan` makes 42 queries one after another (`planIndexList`: "makes the queries one at a time"). Each returns every run of the plan (no limit), and each index entry carries the full `Launch` and `Record` documents (`internal/runindex/contract.go`). The cost grows with history (D3710). How the 33 s splits between queries and decoding is U1.
- **F27 (Gap).** On a click, the cached branch of `showGraph` awaits `load`/`loadWindow` (a cold ELK layout) **before** painting, with no placeholder. The prewarm stores the document but never lays it out, so the previous tab stays on screen. That is the freeze the owner sees.
- **F28 (Gap).** Every node is laid out, including the ones a chip hides (`visibleNodes` in `screens/graph.ts`: "the layout still placed them"). Rows of `GRAPH_ROW_CARDS = 4` are chained with phantom edges (`console/src/renderer/graph/layout.ts`), which turns about 1000 nodes into hundreds of layers (D3711).
- **F29 (Gap).** Zoom (`wheelOn` in `entry.ts`) cancels the wheel and calls `redraw`, which rebuilds the whole SVG and rewires every node on each tick. There is no pan, and since the wheel is cancelled the pane cannot scroll either. A fit button (`GRAPH_FIT_LABEL`) exists.
- **F30 (Gap).** After paint, `decorateMerges` reads `--all` a second time with the gh lookups and redraws everything.
- **F31 (Gap).** No stage timing exists. `performance.now` appears only in `main/confirm.ts` and `main/launch.ts`. `spawnlog.ts` is opt-in and records no durations (D3715).
- **F32 (Rule).** The row wrap came from D2900 ("the pane never scrolls across", `docs/console-styling/spec.md`). A pan surface is not a horizontal scroll, so D2900's rule holds under D3711. The row wrap does not.
- **F33 (Gap).** Check 970 (late-Nov) was never added to `docs/gcp-live-checklist.md` and has no result. Check 1010 replaces it.

### coordinator-live

- **F34 (Wrong).** The tab is not blank on console 0.129.0. `ORCHESTRATOR_MAP_CLI_FLOOR = '0.29.0'` (#4373) ships only in console-v0.129.0. Builds 0.126–0.128 had it null, which explains the "0.30.5" refusal. On 2026-12-04, `orchestrator map --json` answered in 1.2 s with `"nodes": []`, and the tab drew only `COORDINATOR_EMPTY_WORD`.
- **F41 (Rule).** `MapDoc.nodes` is documented as the active orchestrators (`internal/orchestrator/mapdoc.go`, `console/docs/json-contract.md`), and the console's empty state says none is driven. D3712's open-work set therefore takes new names (D3718).
- **F35 (Gap).** "Active" means a daemon lease fresher than `LeaseTTL = 90s` (`readActive` in `mapbuild.go`, `internal/orchestrator/lease.go`). Only `fugaro orchestrator run` takes that lease. `orchestrator ls` shows the project's orchestrator with driver `dimi@lattica.com` and no daemon, so the map hides it (D3712).
- **F36 (Gap).** `MapNode` has `active_tasks` and `running_jobs` but no blocked or review count, although `PhaseBlocked` and `PhaseReview` exist (`internal/orchestrator/state.go`). Adding the two fields is additive.
- **F37 (Gap).** Overlap edges are computed only when the coordinator sweep is on (`if doc.Health.Sweep` in `mapbuild.go`), and it is off on `fugaro`. Dependency edges (`depends_on`) and shared pull requests need no sweep. Only the sweep's stored collisions do.
- **F38 (Gap).** `meetsCliFloor` refuses `dev`, every prerelease and the git-describe form (`if (core.includes('-')) return false`), and the refusal tells the user to upgrade. That contradicts CLAUDE.md's "Unknown is not older" (D3714).
- **F39 (Gap).** No cache by design (`screen.forget()` on every visit, D3210). `LayoutClient.layout` has no timeout, so a stuck worker leaves the skeleton up for good. Lease reads run one after another, and one failed read fails the whole map (D3713).
- **F40 (Gap).** Stale comments: the `orchestrator.map` row in `spawn.ts` ("no released CLI carries it"), `orchestratorMap` in `console/src/source/cli.ts` ("`ORCHESTRATOR_MAP_CLI_FLOOR` is unset") and the `orchestrator.map` operation in `console/src/main/ipc.ts` ("`ORCHESTRATOR_MAP_CLI_FLOOR` is `null` today").

## Decisions

All answered by the owner on 2026-12-04. D3716–D3719 are resolutions with one defensible answer.

| # | Question | Answer |
| --- | --- | --- |
| D3700 | Plan shape | **Five independent modules.** `app-menu`, `flat-live`, `one-scroll`, `graph-fast`, `coordinator-live`. 2026-12-04 |
| D3701 | How the menu's Halt Fleet… reaches the halt | **Main calls the gated handler.** The click calls `fleet.halt` through the same reduced-mode-gated handler object the IPC uses, so the gate is one gate. The item is disabled where the mode hides kill, and the menu is rebuilt when the compatibility changes. The outcome is a final phase of the confirm window. Role refusals come from the CLI's own refusal line. No new IPC channel (F2–F4). 2026-12-04 |
| D3702 | Keyboard shortcut | **`CmdOrCtrl+Alt+Shift+H`** on Halt Fleet…. A press only opens the confirm window, which still needs a click on Halt (F5). 2026-12-04 |
| D3703 | Other rarely used actions | **Halt Fleet, plus add installation and add project.** *Not the recommendation.* A File menu holds "New Installation…" and "Add Project…", which call the same flows as the switcher's two doors today. The doors leave the switcher popover, and the picker window keeps its own button (F8). 2026-12-04 |
| D3704 | Per-repo budget meters and the repo kill key | **Dropped from Live and `watch`.** *Not the recommendation.* Both views show runs only, with the project's total line kept. Per-repo caps and burn stay in the Spend tab and `budget show`. The TUI loses `k` (`KillRepo`, `ResumeRepo`), and `K` (project-wide) stays. A run of a killed repository carries a "killed" flag on its row. `budget kill --repo` is unchanged. `watch --json`'s `repos[]` stays for other readers, and the console stops drawing it (F12, F15). 2026-12-04. *Amended after review (2026-12-04): the repo resume key `r` goes with `k`. With no repo rows there is nothing to aim it at, and `fugaro budget resume --repo` is unchanged. Confirmed by the owner 2026-12-04.* |
| D3705 | What "a job spanning several repos" shows | **The run's repo, then its context repos**, shortened (`api, web +2`), with the full list on hover. A new `repos` field on `watch --json` and `runs ls --json` rows, beside `repo` (F10, F13). 2026-12-04. *Amended after review (2026-12-04), name only: the field is `all_repos`. `watch --json` already has a top-level `repos[]` (budget objects), and the console classes keys by bare name (`WIRE_TEXT_CLASSES` in `console/src/shared/schema.ts`), so one name would carry two meanings. Confirmed by the owner 2026-12-04.* |
| D3706 | Sorting and filtering | **Console filters and sorting; `watch` flags.** The console gets filter chips for status, launcher, recipe and repository, and click-to-sort columns, with watch's order as the default. `watch` gets `--state`, `--launched-by` and `--recipe` beside `--repo` (F14). 2026-12-04 |
| D3707 | Exceptions to "no inner scroll" | **Popup menus and the graph's pan surface only.** Logs flow in the page, wrapped, with a "show N more" expander. The confirm window's task box flows in its own window. A unit test scans the stylesheets and allows only those two (F19, F21). 2026-12-04 |
| D3708 | When the graph calls a task done | **The run outcome decides.** In the window, a task whose latest run ended with a ready or done outcome counts as done, whether or not its merge is known, and merge state becomes a later decoration. Plain `plan status` is unchanged (F24). 2026-12-04 |
| D3709 | Dormant plans | **Folded.** A plan with no running or ready task and no run activity in 14 days folds into one "N quiet plans" node that expands on demand (F25). 2026-12-04 |
| D3710 | Making the source fast at 100–1000× | **A per-plan summary document.** The index fold keeps one small document per plan holding each task's latest state, outcome, PR and time. The window reads one document per active plan, so its cost scales with open tasks, not history. `fugaro update` ships it, and `runs reindex` backfills it (F26). 2026-12-04. *Amended after review (2026-12-04): the leased fold also backfills a plan with no summary on its next pass, so `update` needs no new step, and `runs reindex` still rebuilds all. `plan status` never writes the index: a reader writing it would be a second, unleased writer. The window adds one range query for index entries newer than the oldest summary, so a run newer than the last fold shows (the RTDB overlay carries no plan task, so it cannot). Confirmed by the owner 2026-12-04.* |
| D3711 | Layout and navigation | **Layered, with pan and zoom.** ELK layered, top-down by dependency, low crossings, no row wrap. Drag and trackpad pan, pinch and Ctrl-scroll zoom on a `viewBox` transform with no SVG rebuild. Fit button and click-for-detail. D2900's "never scrolls across" holds (F28, F29, F32). 2026-12-04 |
| D3712 | What counts as an active orchestrator | **Open work.** Any orchestrator of the project with queued, running, review or blocked items is listed, marked "daemon running" or "no daemon". One with no open items is history and is hidden (F35). 2026-12-04 |
| D3713 | Coordinator cache | **A session cache.** The last map of this session paints at once with its "as of" time and refreshes in the background. It is live data, so not history. This amends D3210's "no cache" reading (F39). 2026-12-04 |
| D3714 | Dev and prerelease CLIs at a floor | **Admitted with one warning.** A prerelease or git-describe build whose core meets the floor passes. `dev` or an unreadable version passes with one warning line. The security floor (`LICENCE_KEY_CLI_FLOOR`) keeps refusing (F38). 2026-12-04. *Amended after review (2026-12-04), not the original text: `meetsCliFloor` also gates writes and spends (`LAUNCH_CLI_FLOOR`, `NO_APPLY_CLI_FLOOR`, `MODELS_ADD_CLI_FLOOR`, `IMAGE_ADD_CLI_FLOOR`, `SETUP_CLI_FLOOR`), and an old CLI reporting `dev` would do the wrong thing there silently, the one case CLAUDE.md allows a version gate. So the admission applies to read-only floors only, through a new `meetsReadFloor`: there, a prerelease whose core meets the floor passes, and `dev` or unreadable passes with one warning. `meetsCliFloor` and its write and licence callers (`SETUP_BUDGET_CLI_FLOOR` included) are left exactly as they are. Their present handling differs per floor (`NO_APPLY_CLI_FLOOR` drops a flag rather than refusing; `LAUNCH_CLI_FLOOR`'s old CLI fails loudly), and changing it is beyond the spec. Intent kept for the reads the spec is about. Confirmed by the owner 2026-12-04.* |
| D3715 | Where stage timings go | **An always-on local log.** One line per graph or coordinator load (fetch, transform, layout, render in ms, plus node counts) goes to a rotated file in the console's log folder and to DevTools. No CLI text, and nothing leaves the machine (F31). 2026-12-04 |
| D3716 | (resolution) Turning the window on | `PLAN_STATUS_WINDOW_CLI_FLOOR = '0.32.0'`, the stale `floors-table.json` exclusion is dropped, and the graph sends `--window`. `decorateMerges` reads `--window`, not `--all`. This lands first: it is correct on every released CLI and gains from D3708–D3710 as they ship (F23, F30). |
| D3717 | (resolution) Instant switch | The tab switches before any await and draws the skeleton. A cached document paints with cached positions at once, and the layout runs only for a changed graph. Pan and zoom never rebuild the SVG. The layout client gets a timeout that falls back to the list (F27, F29, F39). |
| D3718 | (resolution) The coordinator's figures | `MapNode` gains `blocked_tasks`, `review_tasks`, `daemon` and `unreadable` (additive, `MapDocVersion` unchanged). The open-work set of D3712 is the new `orchestrators` with `orchestrator_edges`; `nodes` stays the lease-active set its comment and `json-contract.md` describe, so an older console stays right (amended after review: reusing `nodes` would change a field's meaning). Dependency and shared-PR overlap edges are computed whether or not the sweep is on, and only collisions need it. Lease, driver and summary reads run in parallel, and a failed read marks that node unreadable instead of failing the map (F36, F37, F39). |
| D3719 | (resolution) What the removals carry | D3544 is superseded. `drawMore`, its CSS and its tests go, and `docs/console-styling/spec.md` §2.1 and §4 change with them. `BuildJSON` appends `runs[]` in the flat order, and the `JSONRun.Job` comment changes. The stale comments in F40 are fixed by the task that touches each file. Live and Run screenshots are re-recorded by the owner (`.claude/rules/console.md`) (F7, F11, F17). |

D3703 and D3704 depart from the recommendation and are followed through. No answer was "your call". D3704, D3705 (name), D3710 and D3714 were amended after review and confirmed by the owner on 2026-12-04 (O3).

**How D3710 is built (round-1 review).** The summary has one writer, the index fold under its lease, which also backfills a plan with no summary on its next pass. `plan status` never writes the index: a plan with no summary yet is read the old way. `fugaro update` needs no new step.

## Open tensions

None. D3704 (drop per-repo meters) and D3706 (a repository filter) sit together: the filter narrows runs, and the meters live in Spend.

## Open items

- O1. Check 1010 (graph timing) and Check 1012 (Coordinator on `fugaro`) are owner-run after the releases that carry I-PLANSUM, GF4 and CL2. Task CK adds them to the checklist.
- O2. The late-Nov O5 (halt during a lapse) is settled by the code (F9). This pull request notes it in `docs/console-fixes-late-nov/reconciliation.md` and `contract-halt.md`.
- O3. Closed 2026-12-04: the owner confirmed the four amendments made after review: D3704 (the repo resume key `r` goes too), D3705 (the field is named `all_repos`), D3710 (the fold backfills; `plan status` never writes), D3714 (dev and prerelease admitted at read-only floors only; write floors untouched).
- O4. Three tasks list more than five files because their pins move together: GF7 (eight: the allow-list and its tables), AM2 (seven) and FL6 (six). Each could be split only by leaving a commit red.
- O5. Whether the recent-entries query in GF3 (entries with a `plan_task` updated after a time, across plans) is served by an existing Firestore index (U4).

## UNVERIFIED

- U1. How the 33 s splits between the 42 serial queries, document size and decoding. GF4's and I-PERF's timings measure it. D3710 is right either way.
- U2. Which writer can put `context_repos` on the RTDB `Agents` node that `watch` reads (launcher or runner bootstrap). C-REPOS names the field and FL2a writes it from the runner's registry entry (`registryEntry` in `internal/runner/budget_session.go`), which FL1 admits in the rules.
- U4. Whether an existing composite index serves GF3's recent-entries query. GF3 settles it against the index rules; a new index would ship inside `fugaro update`.
- U3. That ELK layered over about 50–100 windowed nodes lays out in well under a second in the worker. GF5's test and Check 1010 confirm it.
