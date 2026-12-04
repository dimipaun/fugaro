# Console fixes (December 2026): implementation plan

**Status: plan only. Nothing is implemented, and no task is approved.** Each task needs the owner's explicit go before a run starts. The plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where the two differ. It rests on the owner's answers D3700–D3715 and the resolutions D3716–D3719 (2026-12-04). The graph is [implementation-plan.graph.json](implementation-plan.graph.json), beside this file.

The answers that shape the plan most:

- D3701/D3703: a native Fleet menu (Halt Fleet…) and File menu (New Installation…, Add Project…) replace the header's More button and the switcher's two doors. The click calls the gated `fleet.halt` handler in main.
- D3704/D3705: Live and `watch` list runs flat, with no per-repo meters or repo kill key. A run's row names its repo and its context repos.
- D3708–D3710: the graph window counts a task done by its run's outcome, folds quiet plans, and reads one per-plan summary document instead of every run.
- D3712/D3713: the Coordinator lists every orchestrator with open work, from a session cache first.

## Conventions every part follows

- `CLAUDE.md` and the rules files the paths load: `.claude/rules/console.md` for `console/**`, `.claude/rules/ee.md` for `ee/**`. Not restated here.
- **Hermetic tests.** Use `internal/gcpfake`, `internal/testutil`, the RTDB emulator harness in `internal/budget/rules/` and `t.TempDir()`. No agent makes a live cloud call. Live timings and the menu halt are owner Checks 1010–1012.
- **No secret-shaped literal** in any test or fixture.
- **A field never changes meaning** (F15). `repo`, `slug` and `watch --json`'s `repos[]` keep theirs. The multi-repo list is the new row field `repos`. `plan status --json` without `--window` is unchanged. `MapDoc` gains fields and keeps `MapDocVersion = 1`.
- **Independent components ignore what they do not know.** The console reads `repos`, `quiet` and the new map fields when present and draws today's view when absent. An older RTDB rules deployment refuses `contextRepos`, and the registry then drops it, as it does `recipe` today (`AgentEntry` in `internal/budget/model.go`).
- **`fugaro update` is the whole upgrade.** FL1's rules change ships through the rules deploy `update` already runs. GF3's reader backfills a plan that has no summary document from the old per-plan query and writes the summary, so no reindex step reaches an operator. Each pull request's `### For operators` line is "run `fugaro update`".
- **The console's allow-lists** (`console/src/main/spawn.ts`, `CONSOLE_OPERATIONS` and `NEVER_REACHABLE` in `console/src/main/ipc.ts`) change in GF7 (`perf.log`) and FL6 (no new argv: `watch --json` already carries the rows). A change needs an independent review, its pinning tests and the §5.1 table in `docs/desktop-console/spec.md`.
- **Providers build to the contract's shape.** `fugaro plan graph` refuses an edge from a provider to its own contract, so GF2, GF7, CL1 and FL2a sit at level 0 and build to the shape their contract states. One that lands after its contract rebases onto it, and the integration task proves the two agree.
- **Version floors.** A console path that needs a new CLI field reads it when present. No new floor is added. GF1 sets `PLAN_STATUS_WINDOW_CLI_FLOOR`. CL3 changes how all feature floors treat dev builds (D3714).
- **Docs are tested.** After a change to `docs/desktop-console/spec.md`, `docs/console-styling/spec.md` or `docs/generic-tool/spec.md`, run `go test ./internal/cli/ -run Docs`.
- **Messages are laconic.** Every new line a person reads is one line under about 140 characters.
- **Screenshots.** Live, Run, Graph and Coordinator goldens change. The owner re-records them. CI skips them.
- **Boundaries.**

  | Tier | What |
  | --- | --- |
  | Always | Tests before the commit; targeted test commands; `gofmt -l .` prints nothing; `npm run typecheck` in `console/` |
  | Ask first | A new dependency (none is planned); a new IAM grant (none is planned); an RTDB rules change beyond FL1's one leaf |
  | Never | Put `budget resume`, `budget kill --repo` or `--workspace` in reach of the console (D3530); bypass the reduced-mode gate from the menu (D3701); ask for typed text in the halt dialog; send CLI text to the perf log (D3715); edit `.github/workflows/`; re-record screenshot goldens |

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| The menu's Halt Fleet… goes through the same reduced-mode gate as IPC, and is disabled where the mode hides kill | AM1 (`picker-menu.test.ts`) |
| A halt from the menu still needs a click on Halt in the confirm window, and the accelerator only opens it | AM1, AM2 (`halt.test.ts`) |
| No header control halts | AM3 (`entry-wiring.test.ts`) |
| `watch`, plain, TUI and `--json` list runs in one order with no repo header row | FL3, FL4 (goldens, `build_test.go`) |
| A row with context repos reads `api, web +2`, and the full list is on hover | C-REPOS (`repos_test.go`, `repos.test.ts`), I-REPOS |
| An RTDB rules deployment without `contextRepos` still registers the run | FL2a (`TestRegistryDropsContextReposOnOldRules`) |
| No stylesheet has `overflow*: auto/scroll` outside the popup menus and the graph pan surface | OS1, closed by OS4 (`no-inner-scroll.test.ts`) |
| `plan status --window` reads at most one summary document per active plan, with no per-run query once summaries exist, at 100 and 10,000 runs | I-PLANSUM (`TestPlanWindowReadsSummariesOnly`) |
| A task whose latest run left a ready PR is done in the window, with its merge unknown | GF3 (`TestWindowDoneByOutcome`) |
| The graph tab paints a skeleton or cached graph before any await | GF4 (`graph-window.test.ts`) |
| A wheel, pinch or drag tick changes the `viewBox` and rebuilds no node | GF6 (`graph-move.test.ts`) |
| The perf log holds numbers and stage names only | GF7 (`perflog.test.ts`) |
| The map lists an orchestrator with open items and no daemon, and hides one with none | CL1 (`TestMapListsOpenWorkWithoutLease`) |
| A dev or prerelease CLI passes a feature floor, and the licence floor still refuses it | CL3 (`version.test.ts`) |

## Slices

1. **graph-fast** (the worst pain first). GF1 turns the window on. C-PLANSUM, GF2, GF3 and I-PLANSUM make the source fast and small. GF5, GF4 and GF6 make the screen instant and navigable. C-PERF, GF7 and I-PERF add the timings.
2. **coordinator-live**. C-MAP, CL1, CL2, CL3, I-MAP.
3. **app-menu**. AM1 and AM2 add the menus, AM3 removes the More button and the doors, and AM4 moves the end-to-end tests.
4. **flat-live**. C-REPOS, FL1, FL2a, FL3, FL4, FL5, FL6, FL7, FL8, I-REPOS.
5. **one-scroll**. OS1 adds the helper and the guard. OS2 and OS3 clear their screens, FL6 and GF6 clear Live and Graph, and OS4 closes the guard.

Each slice ships something useful alone. Inside a slice, a contract's two sides can land in either order.

## Tasks

### graph-fast

#### GF1: the window turns on
- Acceptance: `planStatusWindowSupported('0.32.0')` is true and the graph's first read sends `--window`. `floors-table.json` has a row for the floor and no exclusion.
- Files: `console/src/shared/version.ts`, `console/scripts/floors-table.json`, `console/test/unit/version.test.ts`, `console/test/unit/floors-release.test.ts`.
- Interfaces: consumes `plan status --window` (v0.32.0). Produces nothing new.
- Tests: `version.test.ts` (`planStatusWindowSupported`), `floors-release.test.ts`.
- Command: `cd console && npx vitest run test/unit/version.test.ts test/unit/floors-release.test.ts`
- Red step: the test asserting `PLAN_STATUS_WINDOW_CLI_FLOOR === '0.32.0'` fails on `null`.
- Depends on: none.
- Commit: `console: the graph window turns on at 0.32.0 (D3716)`
- Reviewer tier: standard.

#### C-PLANSUM: the per-plan summary and the quiet fold (contract)
- Acceptance: `runindex.PlanSummary`, the `PlanSummaryReader` interface and its document path are declared. The window document's `quiet` field is in `schemas/plan-window.schema.json`, `console/src/shared/planwindow.ts` and the fixture. A stub reader answers "no summary" for every plan. `contract-plansum.md` says what each side may rely on.
- Files: `docs/console-fixes-dec/contract-plansum.md` (new), `internal/runindex/plansum.go` (new), `internal/runindex/plansum_stub.go` (new, stub), `schemas/plan-window.schema.json`, `console/src/shared/planwindow.ts`, `console/test/fixtures/plan-window.json`.
- Interfaces: produces `PlanSummary{Plan, UpdatedAt, Tasks map[string]TaskLatest{RunID, State, Outcome, PR, At}}`, `PlanSummaryReader.Summaries(ctx, plans) (map[string]PlanSummary, error)`, and the window's `quiet: {count, plans[]}`.
- Tests: `TestPlanSummaryShape` (`internal/runindex/plansum_test.go`, new), `planwindow.test.ts`.
- Command: `go test ./internal/runindex/ -run TestPlanSummaryShape -count=1 && cd console && npx vitest run test/unit/planwindow.test.ts`
- Red step: `planwindow.test.ts` decoding the fixture's `quiet` fails before the type exists.
- Depends on: none.
- Commit: `runindex: the per-plan summary contract (D3709, D3710)`
- Reviewer tier: standard (a wire format: reviewed at the rigor of GF3 and GF4).

#### GF2: the fold keeps the per-plan summary
- Acceptance: writing an index entry with a `plan_task` updates that plan's summary document in the same write, and `runs reindex` rebuilds it. A summary read from the fake equals one built from scratch.
- Files: `internal/runindex/fold.go`, `internal/runindex/firestore.go`, `internal/runindex/reindex.go`, `internal/runindex/fold_test.go`, `internal/runindex/reindex_test.go`.
- Interfaces: consumes C-PLANSUM. Produces the real `PlanSummaryReader` (`firestoreReader.Summaries`).
- Tests: `TestFoldUpdatesPlanSummary`, `TestReindexRebuildsPlanSummary`.
- Command: `go test ./internal/runindex/ -run 'TestFoldUpdatesPlanSummary|TestReindexRebuildsPlanSummary' -count=1`
- Red step: `TestFoldUpdatesPlanSummary` finds no summary document after a write.
- Depends on: none (provider of C-PLANSUM; builds to its shape).
- Commit: `runindex: the fold keeps one summary per plan (D3710)`
- Reviewer tier: standard.

#### GF3: the window by outcome, with quiet plans folded
- Acceptance: under `--window`, a task whose latest run's outcome is ready or done counts closed whatever its merge mark (D3708). A plan with no running or ready task and no run in 14 days becomes one `quiet` entry (D3709). The window reads `PlanSummaryReader`, and a plan with no summary falls back to the per-plan query and writes its summary. Without `--window`, output is byte-identical.
- Files: `internal/cli/plan_status.go`, `internal/plan/window.go`, `internal/plan/window_test.go`, `internal/cli/plan_status_test.go`.
- Interfaces: consumes C-PLANSUM (stub reader in tests). Produces the window document with `quiet`.
- Tests: `TestWindowDoneByOutcome`, `TestWindowFoldsQuietPlans`, `TestPlanStatusWindowBackfillsSummary`, `TestPlanStatusWithoutWindowUnchanged`.
- Command: `go test ./internal/plan/ ./internal/cli/ -run 'TestWindowDoneByOutcome|TestWindowFoldsQuietPlans|TestPlanStatusWindowBackfillsSummary|TestPlanStatusWithoutWindowUnchanged' -count=1`
- Red step: `TestWindowDoneByOutcome` finds a `MergeUnknown` task in `nodes`.
- Depends on: C-PLANSUM (the type and the quiet field).
- Commit: `plan status: the window counts a run's outcome and folds quiet plans (D3708, D3709)`
- Reviewer tier: standard.

#### I-PLANSUM: the summary wired in
- Acceptance: `plan status --window` uses `firestoreReader.Summaries`, and `plansum_stub.go` is gone. Against a fake index of 42 plans, it makes at most one summary read per active plan and no run query once summaries exist, at 100 and at 10,000 runs.
- Files: `internal/runindex/plansum_stub.go` (deleted), `internal/cli/plan_status.go`, `internal/cli/plan_window_e2e_test.go` (new).
- Interfaces: joins GF2 and GF3 over C-PLANSUM.
- Tests: `TestPlanWindowReadsSummariesOnly`.
- Command: `go test ./internal/cli/ -run TestPlanWindowReadsSummariesOnly -count=1`
- Red step: the test counts per-plan list queries while the stub answers "no summary".
- Depends on: C-PLANSUM, GF2, GF3.
- Commit: `plan status: the window reads one summary per plan (D3710)`
- Reviewer tier: standard.

#### GF5: a layered layout
- Acceptance: the layout is ELK layered, top-down, per plan, with no row wrap and no phantom edge. It places only the nodes it is given. On the fixture, layer count equals the longest dependency chain.
- Files: `console/src/renderer/graph/layout.ts`, `console/test/unit/graph-layout.test.ts` (new).
- Interfaces: keeps `layout.ts`'s exported signatures. Removes `GRAPH_ROW_CARDS`.
- Tests: `graph-layout.test.ts`.
- Command: `cd console && npx vitest run test/unit/graph-layout.test.ts`
- Red step: the "no phantom edge" case fails on the row chain.
- Depends on: none.
- Commit: `console: the graph lays out by dependency, with no row wrap (D3711)`
- Reviewer tier: standard.

#### C-PERF: stage timings (contract)
- Acceptance: `console/src/shared/perf.ts` declares the stage names (`fetch`, `transform`, `layout`, `render`), the record shape (screen, stage ms, node count) and the preload member name. `console/src/renderer/perf.ts` gives `stageTimer(screen)`, which writes to DevTools and calls the member when the bridge has it. `contract-perf.md` says what each side may rely on.
- Files: `docs/console-fixes-dec/contract-perf.md` (new), `console/src/shared/perf.ts` (new), `console/src/renderer/perf.ts` (new), `console/test/unit/perf.test.ts` (new).
- Interfaces: produces `PerfRecord`, `PERF_LOG_METHOD`, `stageTimer`.
- Tests: `perf.test.ts`.
- Command: `cd console && npx vitest run test/unit/perf.test.ts`
- Red step: `perf.test.ts` rejects a record holding a string field.
- Depends on: none.
- Commit: `console: the stage-timing contract (D3715)`
- Reviewer tier: opus (it fixes an IPC payload shape that GF7 adds to the allow-list).

#### GF4: the graph tab switches at once
- Acceptance: a click on Graph draws the tab and its skeleton before any await. A cached document paints with cached positions, and the layout runs only when the graph changed. Hidden nodes are not laid out. The `quiet` node expands on demand. `decorateMerges` reads `--window`. Each load reports its stages through `stageTimer`.
- Files: `console/src/renderer/entry.ts`, `console/src/renderer/screens/graph.ts`, `console/test/unit/graph-window.test.ts`, `console/test/unit/entry-wiring.test.ts`.
- Interfaces: consumes C-PLANSUM (`quiet`), C-PERF (`stageTimer`), GF5's layout.
- Tests: `graph-window.test.ts` ("paints before the read settles", "lays out only visible nodes", "expands quiet plans"), `entry-wiring.test.ts` ("decorateMerges reads the window").
- Command: `cd console && npx vitest run test/unit/graph-window.test.ts test/unit/entry-wiring.test.ts`
- Red step: "paints before the read settles" sees the previous screen while the read is pending.
- Depends on: C-PLANSUM, C-PERF (interfaces); GF5 (behaviour: the cached-positions path keys on the new layout's output).
- Commit: `console: the Graph tab paints at once and lays out only what it shows (D3717)`
- Reviewer tier: standard.

#### GF6: pan and zoom
- Acceptance: drag and two-finger scroll pan, and pinch and Ctrl-scroll zoom, all on the `viewBox` without rebuilding a node. Fit and click-for-detail keep working. The canvas pane is a fixed-height pan surface (`overflow: hidden`) and never scrolls across.
- Files: `console/src/renderer/entry.ts`, `console/src/renderer/screens/graph.ts`, `console/src/renderer/theme/flight-deck.css`, `console/test/unit/graph-move.test.ts`, `console/test/unit/graph.test.ts`.
- Interfaces: none new.
- Tests: `graph-move.test.ts` ("a wheel tick changes the viewBox and keeps every node element"), `graph.test.ts` ("never scrolls across" kept, pane rule updated).
- Command: `cd console && npx vitest run test/unit/graph-move.test.ts test/unit/graph.test.ts`
- Red step: the node-identity assertion fails because `redraw` replaces the SVG.
- Depends on: GF4 (two files: `entry.ts`, `screens/graph.ts`).
- Commit: `console: the graph pans and zooms without a redraw (D3711)`
- Reviewer tier: standard.

#### GF7: the perf log
- Acceptance: a new operation `perf.log` takes a `PerfRecord`, refuses any record that is not the contract's shape, and appends one line to a rotated file in the console's log folder (1 MB, 3 files). It answers in reduced mode and during a lapse. The §5.1 table lists it.
- Files: `console/src/main/perflog.ts` (new), `console/src/main/ipc.ts`, `console/src/preload/index.ts`, `console/test/unit/perflog.test.ts` (new), `docs/desktop-console/spec.md`.
- Interfaces: consumes C-PERF. Produces the handler factory `createPerfLog`.
- Tests: `perflog.test.ts`, `ipc.test.ts` (the operation row), `go test ./internal/cli/ -run Docs`.
- Command: `cd console && npx vitest run test/unit/perflog.test.ts test/unit/ipc.test.ts`
- Red step: `perflog.test.ts` sends a record with an argv string and expects a refusal.
- Depends on: none (provider of C-PERF; builds to its shape).
- Commit: `console: stage timings reach a local log (D3715)`
- Reviewer tier: opus (the IPC allow-list).

#### I-PERF: the perf log wired in
- Acceptance: `index.ts` registers `createPerfLog`. Opening Graph and then Coordinator writes one line each, with four stages.
- Files: `console/src/main/index.ts`, `console/test/e2e/perf-log.spec.ts` (new).
- Interfaces: joins GF7, GF4 and CL2 over C-PERF.
- Tests: `perf-log.spec.ts`.
- Command: `cd console && npx playwright test test/e2e/perf-log.spec.ts`
- Red step: the spec finds no log file after opening Graph.
- Depends on: C-PERF, GF7, GF4, CL2.
- Commit: `console: graph and coordinator loads are timed end to end (D3715)`
- Reviewer tier: standard.

### coordinator-live

#### C-MAP: the map's new figures (contract)
- Acceptance: `MapNode` declares `blocked_tasks`, `review_tasks`, `daemon` (bool) and `unreadable` (bool), with `MapDocVersion` unchanged. A fixture carries a node with no daemon. `contract-map.md` says what each side may rely on, including the key names the console decodes.
- Files: `docs/console-fixes-dec/contract-map.md` (new), `internal/orchestrator/mapdoc.go`, `internal/orchestrator/mapdoc_test.go`, `console/test/fixtures/orchestrator-map.json` (new).
- Interfaces: produces the fields.
- Tests: `TestMapDocFields`.
- Command: `go test ./internal/orchestrator/ -run TestMapDocFields -count=1`
- Red step: `TestMapDocFields` fails to build before the fields exist.
- Depends on: none.
- Commit: `orchestrator: the map's blocked, review and daemon fields (D3718)`
- Reviewer tier: standard.

#### CL1: the map lists open work
- Acceptance: the map lists every orchestrator of the project with open items, sets `daemon` from the lease, and fills `blocked_tasks` and `review_tasks`. One with no open items is hidden. Dependency and shared-PR overlap edges appear with the sweep off. Collision edges still need it. Reads run in parallel, and a failed read marks that node `unreadable`.
- Files: `ee/orchestrator/mapbuild.go`, `ee/orchestrator/mapbuild_test.go`, `ee/orchestrator/map_e2e_test.go`.
- Interfaces: consumes C-MAP.
- Tests: `TestMapListsOpenWorkWithoutLease`, `TestMapHidesIdle`, `TestMapOverlapWithoutSweep`, `TestMapOneUnreadableNode`, plus the existing `TestMapReadsActiveOnly` rewritten.
- Command: `go test -tags ee ./ee/orchestrator/ -run 'TestMap' -count=1`
- Red step: `TestMapListsOpenWorkWithoutLease` gets `nodes: []`.
- Depends on: none (provider of C-MAP; builds to its shape).
- Commit: `orchestrator map: every orchestrator with open work (D3712, D3718)`
- Reviewer tier: standard.

#### CL2: the Coordinator from a session cache
- Acceptance: a visit paints the session's last map at once with its "as of" time and refreshes in the background, and the first visit shows the skeleton. Each node shows its driver, active, blocked and review counts, and "no daemon" where `daemon` is false. A layout that takes longer than 5 s falls back to the list. Each load reports its stages through `stageTimer`.
- Files: `console/src/renderer/screens/coordinator.ts`, `console/src/renderer/graph/layout-client.ts`, `console/src/shared/schema.ts`, `console/test/unit/coordinator.test.ts`, `console/test/unit/layout-client.test.ts`, `console/test/unit/schema.test.ts`.
- Interfaces: consumes C-MAP (adds its keys to `ORCHESTRATOR_MAP_*_KEYS`), C-PERF.
- Tests: `schema.test.ts` (map keys), `coordinator.test.ts` ("paints the cached map first", "names the driver and the counts", "marks no daemon"), `layout-client.test.ts` ("times out to the list").
- Command: `cd console && npx vitest run test/unit/coordinator.test.ts test/unit/layout-client.test.ts test/unit/schema.test.ts`
- Red step: "paints the cached map first" sees the skeleton on a second visit.
- Depends on: C-MAP, C-PERF (interfaces).
- Commit: `console: the Coordinator paints its last map at once (D3713)`
- Reviewer tier: standard.

#### CL3: dev builds pass feature floors
- Acceptance: `meetsCliFloor` admits a prerelease or git-describe version whose core meets the floor, and admits `dev` or an unreadable version with one warning. `LICENCE_KEY_CLI_FLOOR` still refuses all three. The stale comments in `spawn.ts` and `cli.ts` (F40) are fixed.
- Files: `console/src/shared/version.ts`, `console/test/unit/version.test.ts`, `console/src/source/cli.ts`, `console/src/main/spawn.ts`.
- Interfaces: none new.
- Tests: `version.test.ts` (`meetsCliFloor` with `0.34.0-rc.1`, `v0.33.1-12-gabc`, `dev`; the licence floor).
- Command: `cd console && npx vitest run test/unit/version.test.ts test/unit/spawn.test.ts`
- Red step: `meetsCliFloor('0.34.0-rc.1', '0.29.0')` is false.
- Depends on: GF1 (two files: `version.ts`, `version.test.ts`).
- Commit: `console: a dev or prerelease CLI passes a feature floor (D3714)`
- Reviewer tier: opus (it touches `spawn.ts` and the licence floor).

#### I-MAP: the map wired end to end
- Acceptance: a map document written by CL1's builder from a fake RTDB is regenerated as `orchestrator-map-built.json`, and `coordinator.test.ts` draws it.
- Files: `ee/orchestrator/cli/map_test.go`, `console/test/fixtures/orchestrator-map-built.json` (new), `console/test/unit/coordinator.test.ts`.
- Interfaces: joins CL1 and CL2 over C-MAP.
- Tests: `TestMapFixtureMatchesConsole`, `coordinator.test.ts` ("draws the builder's document").
- Command: `go test -tags ee ./ee/orchestrator/cli/ -run TestMapFixtureMatchesConsole -count=1 && cd console && npx vitest run test/unit/coordinator.test.ts`
- Red step: the console test finds no built fixture.
- Depends on: C-MAP, CL1, CL2.
- Commit: `orchestrator map: the console's fixture is the builder's own output`
- Reviewer tier: standard.

### app-menu

#### AM1: the Fleet and File menus
- Acceptance: the application menu has Fleet → "Halt Fleet…" (`CmdOrCtrl+Alt+Shift+H`) and File → "New Installation…" and "Add Project…". Halt Fleet… calls `fleet.halt` through the gated handler object, and is disabled and rebuilt where `hidesView(compatibility, 'kill')`. The File items open the same flows as the switcher's doors.
- Files: `console/src/main/picker.ts`, `console/src/main/index.ts`, `console/test/unit/picker-menu.test.ts` (new).
- Interfaces: consumes `fleet.halt`'s gated handler and the picker's add flows.
- Tests: `picker-menu.test.ts` ("Halt Fleet calls the gated handler", "disabled in the reduced mode", "accelerator has three modifiers", "File items open the add flows").
- Command: `cd console && npx vitest run test/unit/picker-menu.test.ts`
- Red step: the template has no item with id `fleet-halt`.
- Depends on: none.
- Commit: `console: Halt Fleet and the add doors move to the native menu (D3701-D3703)`
- Reviewer tier: opus (the halt's gate).

#### AM2: the halt's outcome in the confirm window
- Acceptance: after Halt, the confirm window shows the outcome line ("Halted N runs. Resume with fugaro budget resume --all", or the CLI's refusal) with one Close button, so a menu halt reports without the renderer.
- Files: `console/src/main/halt.ts`, `console/src/main/confirm.ts`, `console/src/renderer/confirm.ts`, `console/test/unit/halt.test.ts`, `console/test/unit/confirm-view.test.ts`.
- Interfaces: `HaltDeps` gains `showOutcome`. The `HaltOutcome` shape is unchanged.
- Tests: `halt.test.ts` ("shows the outcome after a halt"), `confirm-view.test.ts` ("outcome phase").
- Command: `cd console && npx vitest run test/unit/halt.test.ts test/unit/confirm-view.test.ts`
- Red step: `halt.test.ts` sees no `showOutcome` call after `halted`.
- Depends on: none.
- Commit: `console: the confirm window states the halt's outcome (D3701)`
- Reviewer tier: opus (the halt path).

#### AM3: the More button and the switcher doors go
- Acceptance: the header has no More button. The switcher's foot has no add doors. `docs/console-styling/spec.md` §2.1 and §4 have no More row.
- Files: `console/src/renderer/entry.ts`, `console/src/renderer/theme/base.css`, `console/test/unit/entry-wiring.test.ts`, `docs/console-styling/spec.md`.
- Interfaces: removes `drawMore`, `HaltBridge` and the `MORE_*` and `RAIL_ADD*` constants.
- Tests: `entry-wiring.test.ts` ("the header has no halt and no More"), `go test ./internal/cli/ -run Docs`.
- Command: `cd console && npx vitest run test/unit/entry-wiring.test.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: "the header has no halt and no More" finds `.console-more-button`.
- Depends on: AM1 (behaviour: the menu must hold the halt and the doors before they leave the header); GF6 (one file: `entry.ts`).
- Commit: `console: the header's More button and the switcher's add doors go (D3719)`
- Reviewer tier: standard.

#### AM4: the halt's end-to-end tests drive the menu
- Acceptance: `halt.spec.ts` and `gating.spec.ts` click the `fleet-halt` menu item through `electronApp.evaluate`. They prove the count dialog, Cancel, Halt, and the item disabled in the reduced mode.
- Files: `console/test/e2e/halt.spec.ts`, `console/test/e2e/gating.spec.ts`.
- Interfaces: none.
- Tests: the two specs.
- Command: `cd console && npx playwright test test/e2e/halt.spec.ts test/e2e/gating.spec.ts`
- Red step: `HEADER_MORE_SELECTOR` no longer resolves after AM3.
- Depends on: AM1, AM2 (behaviour); AM3 (the selectors it removes).
- Commit: `console: the halt's end-to-end tests use the menu`
- Reviewer tier: standard.

### flat-live

#### C-REPOS: a run's repositories (contract)
- Acceptance: `AgentEntry` declares `ContextRepos []string` (`contextRepos`), the `runview` row declares `Repos []string` (`repos`), and `watch.RunRepos` with `ShortRepos(list, 2)` gives `api, web +2`. Its TypeScript twin `shortRepos` in `console/src/shared/repos.ts` gives the same strings on a shared table. `contract-repos.md` says the first entry is the written repo and the rest are read-only.
- Files: `docs/console-fixes-dec/contract-repos.md` (new), `internal/watch/repos.go` (new), `internal/watch/repos_test.go` (new), `internal/budget/model.go`, `internal/runview/runview.go`, `console/src/shared/repos.ts` (new), `console/test/unit/repos.test.ts` (new).
- Interfaces: produces the fields and the shortening rule.
- Tests: `TestShortRepos`, `repos.test.ts` (the same table).
- Command: `go test ./internal/watch/ -run TestShortRepos -count=1 && cd console && npx vitest run test/unit/repos.test.ts`
- Red step: `TestShortRepos` fails to build before `ShortRepos` exists.
- Depends on: none.
- Commit: `watch: the repos contract (D3705)`
- Reviewer tier: standard.

#### FL1: the rules admit contextRepos
- Acceptance: the RTDB rules validate `agents/<slug>/<run>/contextRepos` as at most `MaxContextRepos` short strings, readable like `recipe`. The rules golden and generation move.
- Files: `internal/budget/rules/rules.json.tmpl`, `internal/budget/rules/testdata/rules.golden.json`, `internal/budget/rules/rules_test.go`, `internal/budget/rules/emulator_runs_test.go`.
- Interfaces: none (a leaf).
- Tests: `TestRulesGolden`, the emulator case for `contextRepos` (accept and over-limit refuse).
- Command: `go test ./internal/budget/rules/ -run 'TestRulesGolden|TestEmulatorRuns' -count=1`
- Red step: the emulator refuses a `contextRepos` write.
- Depends on: none.
- Commit: `rules: a run's context repos (D3705)`
- Reviewer tier: opus (Firebase rules).

#### FL2a: the registry writes contextRepos
- Acceptance: the runner's registry entry carries the task's `ContextRepos`. On a rules deployment that refuses the field, Start drops it and registers the run.
- Files: `internal/runner/budget_session.go`, `internal/runner/budget_entry_internal_test.go`, `internal/budget/registry.go`, `internal/budget/registry_test.go`.
- Interfaces: consumes C-REPOS (`AgentEntry.ContextRepos`).
- Tests: `TestRegistryEntryContextRepos`, `TestRegistryDropsContextReposOnOldRules`.
- Command: `go test ./internal/runner/ ./internal/budget/ -run 'TestRegistryEntryContextRepos|TestRegistryDropsContextReposOnOldRules' -count=1`
- Red step: `TestRegistryEntryContextRepos` sees an empty field.
- Depends on: none (provider of C-REPOS; builds to its shape).
- Commit: `runner: the registry entry names the run's context repos (D3705)`
- Reviewer tier: standard.

#### FL3: watch lists runs flat (model, plain, JSON)
- Acceptance: `Build` produces one ordered run list with no repo block, no per-repo meters and no kill banner. The project total line stays. `RenderPlain` prints one table with a `REPOS` column. `BuildJSON` emits `runs[]` in that order, each row with `repos`, and `repos[]` (budget) unchanged. A run of a killed repo has `killed` in its flags. The `Long` help no longer says "one block per repository".
- Files: `internal/watch/build.go`, `internal/watch/plain.go`, `internal/watch/json.go`, `internal/watch/build_test.go`, `internal/watch/testdata/` (plain and JSON goldens), `internal/cli/watch.go`.
- Interfaces: consumes C-REPOS. Produces the flat `View`.
- Tests: `build_test.go` (`TestBuildFlatOrder`), `plain_test.go` and `json_test.go` goldens.
- Command: `go test ./internal/watch/ -run 'TestBuild|TestPlain|TestJSON' -count=1`
- Red step: `TestBuildFlatOrder` interleaves two repos' runs and fails on block order.
- Depends on: C-REPOS (the field and `ShortRepos`).
- Commit: `watch: one flat list of runs (D3704, D3705)`
- Reviewer tier: standard.

#### FL4: watch's screen flat, without the repo kill keys
- Acceptance: the TUI draws one list, and the cursor walks runs only. `k` and the repo resume key are gone, and `K` stays. The help line and goldens follow.
- Files: `internal/watch/render.go`, `internal/watch/cursor.go`, `internal/watch/keys.go`, `internal/watch/cursor_test.go`, `internal/watch/keys_test.go`.
- Interfaces: consumes FL3's `View`.
- Tests: `cursor_test.go`, `keys_test.go` ("no repo kill"), the TUI goldens.
- Command: `go test ./internal/watch/ -run 'TestCursor|TestKeys|TestRender' -count=1`
- Red step: `keys_test.go` finds `KillRepo` bound to `k`.
- Depends on: FL3 (behaviour: the `View` it walks, one package).
- Commit: `watch: the screen lists runs flat and drops the repo kill key (D3704)`
- Reviewer tier: standard.

#### FL5: watch filters
- Acceptance: `watch --state S`, `--launched-by P` and `--recipe R` narrow every output mode, repeatable, combined with `--repo` as AND.
- Files: `internal/cli/watch.go`, `internal/watch/filter.go`, `internal/watch/filter_test.go`.
- Interfaces: none new.
- Tests: `filter_test.go` (`TestFilterState`, `TestFilterLaunchedBy`, `TestFilterRecipe`).
- Command: `go test ./internal/watch/ ./internal/cli/ -run 'TestFilter|TestWatchFlags' -count=1`
- Red step: `TestFilterRecipe` keeps a run of another recipe.
- Depends on: FL3 (two files: `watch.go`, and the flat `View` it filters).
- Commit: `watch: filter by state, launcher and recipe (D3706)`
- Reviewer tier: standard.

#### FL6: Live lists runs flat
- Acceptance: the Live screen draws one run table with no repo panels, no sparklines and no kill banners, with a repos column through `shortRepos` and the full list on hover. The table has no inner scroller and no `min-width`, and long cells are cut by `clip`.
- Files: `console/src/renderer/screens/live.ts`, `console/src/renderer/theme/flight-deck.css`, `console/src/shared/schema.ts`, `console/test/unit/live.test.ts`, `console/test/e2e/live.spec.ts`.
- Interfaces: consumes C-REPOS (`repos`, `shortRepos`) and OS1 (`clip`).
- Tests: `live.test.ts` ("one table, no repo panel", "repos column"), `live.spec.ts`.
- Command: `cd console && npx vitest run test/unit/live.test.ts && npx playwright test test/e2e/live.spec.ts`
- Red step: "one table, no repo panel" finds `section.live-repo`.
- Depends on: C-REPOS (interface); OS1 (the helper, smaller than a contract for it); OS2 and GF6 (one file: `flight-deck.css`); CL2 (one file: `schema.ts`).
- Commit: `console: Live lists runs flat (D3704, D3705, D3707)`
- Reviewer tier: standard.

#### FL7: Live filters and sorting
- Acceptance: filter chips for status, launcher, recipe and repository narrow the table. A column header click sorts it, and a second click reverses. Watch's order is the default, and the choice holds for the session.
- Files: `console/src/renderer/screens/live.ts`, `console/src/renderer/screens/live-filter.ts` (new), `console/test/unit/live-filter.test.ts` (new).
- Interfaces: none new.
- Tests: `live-filter.test.ts`.
- Command: `cd console && npx vitest run test/unit/live-filter.test.ts test/unit/live.test.ts`
- Red step: a status chip leaves a row of another status.
- Depends on: FL6 (one file: `live.ts`).
- Commit: `console: Live filters and sorts its runs (D3706)`
- Reviewer tier: standard.

#### I-REPOS: repos end to end
- Acceptance: an `AgentEntry` with two context repos becomes a `watch --json` row whose console cell reads `owner/api, web +1`. The parity fixture is regenerated from watch's renderers.
- Files: `internal/watch/console_parity_test.go`, `console/test/unit/live-parity.test.ts`, `console/test/fixtures/screenshots/live.json`.
- Interfaces: joins FL2a, FL3 and FL6 over C-REPOS.
- Tests: `TestConsoleParity`, `live-parity.test.ts`.
- Command: `go test ./internal/watch/ -run TestConsoleParity -count=1 && cd console && npx vitest run test/unit/live-parity.test.ts`
- Red step: the parity fixture has no `repos`.
- Depends on: C-REPOS, FL2a, FL3, FL6.
- Commit: `watch, console: the repos column agrees end to end`
- Reviewer tier: standard.

#### FL8: the docs say flat
- Acceptance: `docs/desktop-console/spec.md` and `docs/generic-tool/spec.md` describe one run list, the `repos` field and the filters, with no repository block or fold key.
- Files: `docs/desktop-console/spec.md`, `docs/generic-tool/spec.md`.
- Tests: `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs). The Docs tests must pass after the edit.
- Depends on: FL4, FL6 (behaviour they describe); GF7 (one file: `docs/desktop-console/spec.md`).
- Commit: `docs: watch and Live list runs flat`
- Reviewer tier: standard.

### one-scroll

#### OS1: the clip helper and the scroll guard
- Acceptance: `clip(element, text)` sets the text, the `clip` class (one line, ellipsis) and `title` to the full text. `no-inner-scroll.test.ts` scans every stylesheet and fails on `overflow`, `overflow-x` or `overflow-y` set to `auto` or `scroll`, except the allow-list: the popup menus and the graph pan surface (D3707), plus a pending list naming each current offender with the task that removes it.
- Files: `console/src/renderer/clip.ts` (new), `console/src/renderer/theme/base.css`, `console/test/unit/clip.test.ts` (new), `console/test/unit/no-inner-scroll.test.ts` (new).
- Interfaces: produces `clip`.
- Tests: `clip.test.ts`, `no-inner-scroll.test.ts`.
- Command: `cd console && npx vitest run test/unit/clip.test.ts test/unit/no-inner-scroll.test.ts`
- Red step: a test stylesheet with `overflow: auto` outside the list fails the guard.
- Depends on: none.
- Commit: `console: one clip helper and a guard against inner scrollers (D3707)`
- Reviewer tier: standard.

#### OS2: the Run screen's logs flow in the page
- Acceptance: the log tail and the log list have no height bound, wrap (`pre-wrap`), and show the last 50 lines with a "show N more" button that adds the rest. Neither scrolls.
- Files: `console/src/renderer/screens/run.ts`, `console/src/renderer/theme/flight-deck.css`, `console/test/unit/run.test.ts`, `console/test/unit/no-inner-scroll.test.ts`.
- Interfaces: none.
- Tests: `run.test.ts` ("the log flows and expands"), the guard (its two pending rows removed).
- Command: `cd console && npx vitest run test/unit/run.test.ts test/unit/no-inner-scroll.test.ts`
- Red step: "the log flows" finds `max-height` on `ol.run-log-list`.
- Depends on: OS1 (the guard file).
- Commit: `console: the Run screen's logs flow in the page (D3707)`
- Reviewer tier: standard.

#### OS3: the confirm task and the installation issue flow
- Acceptance: `.console-confirm-task` and `pre.installation-issue-lines` have no height bound and no scroll, and wrap. The confirm window itself scrolls if it must.
- Files: `console/src/renderer/theme/screens.css`, `console/src/renderer/theme/base.css`, `console/test/unit/confirm-view.test.ts`.
- Interfaces: none.
- Tests: `confirm-view.test.ts` ("the task box flows").
- Command: `cd console && npx vitest run test/unit/confirm-view.test.ts`
- Red step: the old "gives the task box a rule that scrolls it" case is inverted and fails.
- Depends on: AM2 (one file: `confirm-view.test.ts`); OS1 (one file: `base.css`).
- Commit: `console: the confirm task and the installation issue flow (D3707)`
- Reviewer tier: standard.

#### OS4: the guard closes
- Acceptance: the guard's pending list is empty. Only the popup menus and the graph pan surface remain on its allow-list.
- Files: `console/test/unit/no-inner-scroll.test.ts`.
- Tests: `no-inner-scroll.test.ts`.
- Command: `cd console && npx vitest run test/unit/no-inner-scroll.test.ts`
- Red step: an empty pending list fails while any offender is left.
- Depends on: OS2, OS3, FL6, GF6 (behaviour: each removes its offender); OS2 (one file).
- Commit: `console: no inner scroller is left (D3707)`
- Reviewer tier: standard.

## Parallel execution

### Edges broken by a contract

| Contract | Was | Integration | Why an interface was enough |
| --- | --- | --- | --- |
| C-PLANSUM | GF3 needed GF2; GF4 needed GF3 | I-PLANSUM | The window needs the summary's shape, not real summaries; the console needs the `quiet` field's shape |
| C-PERF | GF4 and CL2 needed GF7 | I-PERF | The screens need the timer's signature, not the log file |
| C-MAP | CL2 needed CL1 | I-MAP | The console needs the four fields, not the builder |
| C-REPOS | FL2a, FL3 and FL6 were a chain | I-REPOS | Each needs the field names and the shortening rule, not the other's data |

### Edges kept

- GF4 → GF5: behaviour. The cached-positions path keys on the new layout's output.
- GF6 → GF4: two files (`entry.ts`, `screens/graph.ts`).
- FL4 → FL3, FL5 → FL3: behaviour. One package walks or filters the `View` that FL3 reshapes.
- FL7 → FL6: one file (`live.ts`).
- FL6 → OS1: the helper is smaller than a contract for it would be.
- FL6 → OS2, GF6: one file (`flight-deck.css`). FL6 → CL2: one file (`schema.ts`).
- AM3 → AM1: behaviour. The menu must hold the halt before the header loses it. AM3 → GF6: one file (`entry.ts`).
- AM4 → AM1, AM2, AM3: behaviour and the selectors AM3 removes.
- CL3 → GF1: one file (`version.ts`).
- OS2 → OS1, OS3 → OS1, AM2: one file each. OS4 → OS2, OS3, FL6, GF6: behaviour.
- FL8 → FL4, FL6: behaviour; FL8 → GF7: one file.
- Integrations depend on their contract and both sides. I-PLANSUM also depends on GF4, the console side of the GF4 → GF3 edge it re-joins.
- No provider has an edge to its own contract (see Conventions).

### Levels

| Level | Tasks |
| --- | --- |
| 0 | GF1, C-PLANSUM, GF2, GF5, C-PERF, GF7, C-MAP, CL1, AM1, AM2, C-REPOS, FL1, FL2a, OS1, CK (and R-plansum, R-map, only if raised) |
| 1 | GF3, GF4, CL2, CL3, FL3, OS2, OS3 |
| 2 | I-PLANSUM, GF6, I-PERF, I-MAP, FL4, FL5 |
| 3 | AM3, FL6 |
| 4 | AM4, FL7, I-REPOS, FL8, OS4 |

The critical path the read reports is C-PERF → GF4 → GF6 → AM3 → AM4 (five tasks). It is set by `entry.ts`, which GF4, GF6 and AM3 write in turn. A parallel five-level chain runs through `flight-deck.css` (OS2, GF6, FL6, then FL7). The graph and coordinator slices are done by level 2.

### Shared files

| File | Writers, by level |
| --- | --- |
| `console/src/renderer/entry.ts` | GF4 (1), GF6 (2), AM3 (3) |
| `console/src/renderer/screens/graph.ts` | GF4 (1), GF6 (2) |
| `console/src/renderer/theme/flight-deck.css` | OS2 (1), GF6 (2), FL6 (3) |
| `console/src/renderer/theme/base.css` | OS1 (0), OS3 (1), AM3 (3) |
| `console/src/shared/version.ts`, `version.test.ts` | GF1 (0), CL3 (1) |
| `console/src/shared/schema.ts`, `schema.test.ts` | CL2 (1), FL6 (3) |
| `console/test/unit/confirm-view.test.ts` | AM2 (0), OS3 (1) |
| `console/test/unit/entry-wiring.test.ts` | GF4 (1), AM3 (3) |
| `console/test/unit/no-inner-scroll.test.ts` | OS1 (0), OS2 (1), OS4 (4) |
| `console/test/unit/coordinator.test.ts` | CL2 (1), I-MAP (2) |
| `console/src/renderer/screens/live.ts` | FL6 (3), FL7 (4) |
| `console/src/main/index.ts` | AM1 (0), I-PERF (2) |
| `docs/desktop-console/spec.md` | GF7 (0), FL8 (4) |
| `internal/cli/plan_status.go` | GF3 (1), I-PLANSUM (2) |
| `internal/cli/watch.go` | FL3 (1), FL5 (2) |

No level holds two writers of one file. A contract's files are written by no other task, except that I-PLANSUM deletes its contract's stub.

### Contract changes anticipated

- **R-plansum**, if GF2 finds a summary document per plan too large at about 1000 tasks and needs a page per plan. It reaches GF3 and I-PLANSUM.
- **R-map**, if CL1 needs a "stale" count beside `daemon`. It reaches CL2 and I-MAP.

## The graph read

`fugaro plan graph --plan docs/console-fixes-dec/implementation-plan.md` reads the graph. What it printed is quoted below (informational; it reserves no budget):

`ready in 216–957 min, no history yet for 14 tasks (37 tasks; tiers for 23, seeds for 14; from the cached history of 2026-11-22 07:25 UTC)`

It was read with a CLI built from `main` at `14e17d797`, because the installed 0.33.1 prints no estimate line. It is what the tiers and this machine's cached history predict, not a figure the plan holds to. It reserves no budget.

The read reports: `gain: 7 broken, 26 kept, 10 added; before 6 tasks, weight 10.5; after 5 tasks, weight 7.5; improves`. Critical path `C-PERF -> GF4 -> GF6 -> AM3 -> AM4`, bottleneck C-PERF, five levels, no refusal.

## Checks

| Check | What it measures | Who runs it |
| --- | --- | --- |
| 1010 | On project `fugaro`, `time fugaro plan status --window --json` five times: under 1 s warm, under 100 nodes. Then a cold click on Graph paints within about 1 s, and the perf log line shows the four stages | The owner, after the release carrying I-PLANSUM, GF4 and I-PERF |
| 1011 | On a sandbox installation: Fleet → Halt Fleet… opens the dialog with the count; Cancel spawns nothing; the accelerator opens the same dialog; Halt halts; `fugaro budget resume --all` clears it | The owner, after the console release carrying AM1–AM4 |
| 1012 | On project `fugaro`, the Coordinator lists the orchestrator with its driver and counts, marked "no daemon", within about 1 s | The owner, after the releases carrying CL1 and CL2 |

No agent runs any step of them. Task CK adds all three to `docs/gcp-live-checklist.md` with their guard blocks, so they are not lost as Check 970 was (F33).

#### CK: the owner checks enter the checklist
- Acceptance: Checks 1010, 1011 and 1012 are in `docs/gcp-live-checklist.md`, each with its row, its guard block (refused in an agent's session) and "NOT RUN".
- Files: `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: none.
- Commit: `checklist: Checks 1010-1012 (console fixes, December)`
- Reviewer tier: standard.

## After-deploy steps

None beyond "run `fugaro update`" (FL1's rules ship through it; GF3 backfills summaries itself). Each pull request's `### For operators` says so.

## Considered and declined

- A main→renderer push channel for the menu (D3701, the alternative): it widens an invoke-only surface.
- Recording merges in the index (D3708, the alternative): it is exact but slow to fill, and nothing records merges made outside Fugaro.
- A session heartbeat for orchestrators (D3712, the alternative): it would add a lease to the skill and the CLI. Open work answers the spec without it.
- Keeping the row wrap under pan (D3711, the alternative).
