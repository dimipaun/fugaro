# Console fixes (December 2026): implementation plan

**Status: plan only. Nothing is implemented, and no task is approved.** Each task needs the owner's explicit go before a run starts. The plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where the two differ. It rests on the owner's answers D3700–D3715 and the resolutions D3716–D3719 (2026-12-04). D3704, D3705, D3710 and D3714 were amended after review and confirmed by the owner (O3). The graph is [implementation-plan.graph.json](implementation-plan.graph.json), beside this file.

The answers that shape the plan most:

- D3701/D3703: a native Fleet menu (Halt Fleet…) and File menu (New Installation…, Add Project…) replace the header's More button and the switcher's two doors. The halt click calls the gated `fleet.halt` handler in main.
- D3704/D3705: Live and `watch` list runs flat, with no per-repo meters or repo kill key. A row names its repo and its context repos.
- D3708–D3710: the graph window counts a task done by its run's outcome, folds quiet plans, and reads one per-plan summary document instead of every run.
- D3712/D3713: the Coordinator lists every orchestrator with open work, from a session cache first.

## Conventions every part follows

- `CLAUDE.md` and the rules files the paths load: `.claude/rules/console.md` for `console/**`, `.claude/rules/ee.md` for `ee/**`. Not restated here.
- **Hermetic tests.** Use `internal/gcpfake`, `internal/testutil`, the RTDB emulator harness in `internal/budget/rules/` and `t.TempDir()`. No agent makes a live cloud call. Live timings and the menu halt are owner Checks 1010–1012.
- **No secret-shaped literal** in any test or fixture.
- **A field never changes meaning** (F15). `repo`, `slug` and `watch --json`'s `repos[]` keep theirs. The multi-repo list is the new row field `all_repos` (not `repos`, which the top-level budget array already names, and the console classes keys by bare name in `WIRE_TEXT_CLASSES`). `plan status --json` without `--window` is unchanged. `MapDoc` gains fields and keeps `MapDocVersion = 1`.
- **Cross-language pins move in one commit.** `console/test/unit/schema.test.ts` holds the console's key lists equal to the Go struct tags (`MapNode`, `JSONRun`, `JSONFinished`, `runview.Row`), both ways. So the task that adds a Go field to one of them edits `console/src/shared/schema.ts` and its test in the same commit: CL0, FL3b, FL2b. For the same reason the map's new fields are an ordinary task (CL0), not a contract: a contract's files may be written by no other task, and `schema.ts` has three writers. The Docs tests require every Go key in `console/docs/json-contract.md` and `docs/desktop-console/spec.md`, one way only, so DK names the new keys first and the tasks that add them depend on it.
- **Providers launch after their contract merges.** `fugaro plan graph` refuses an edge from a provider to its own contract. GF2 (C-PLANSUM), GF7 (C-PERF) and FL2a (C-REPOS) therefore carry no edge to it, but each declares nothing its contract declares and **is launched only once that contract has merged**. The levels table below says so.
- **Independent components ignore what they do not know.** The console reads `all_repos`, `quiet` and the new map fields when present and draws today's view when absent. An older RTDB rules deployment refuses `contextRepos`, and the registry then drops it, as it does `recipe` today (`AgentEntry` in `internal/budget/model.go`).
- **`fugaro update` is the whole upgrade.** FL1's rules leaf ships through the rules deploy `update` already runs, with no rules-version bump (an optional child, like `recipe`; a `projectpolicy.RulesVersion` bump would drop every published policy, `internal/budget/rules/marker.go`). GF2's fold backfills a plan with no summary on its next pass, under its own lease. Until then, the window reads that plan the old way and writes nothing. Each pull request's `### For operators` line is "run `fugaro update`".
- **The console's allow-lists** (`console/src/main/spawn.ts`, `CONSOLE_OPERATIONS` and `NEVER_REACHABLE` in `console/src/main/ipc.ts`) change in GF7 only (`perf.log`). That change needs an independent review, its pinning tests and the §5.1 table in `docs/desktop-console/spec.md`.
- **CLI text is untrusted.** Every new cell drawn from CLI output (`all_repos`, the map's driver) goes through a `TEXT_CLASSES` class (`console/src/shared/sanitize.ts`).
- **Docs are tested.** After a change to `docs/desktop-console/spec.md`, `console/docs/json-contract.md`, `docs/console-styling/spec.md`, `docs/generic-tool/spec.md` or `docs/gcp-live-checklist.md`, run `go test ./internal/cli/ -run Docs`.
- **Messages are laconic.** Every new line a person reads is one line under about 140 characters.
- **Screenshots.** Live, Run, Graph and Coordinator goldens change. The owner re-records them. CI skips them.
- **Boundaries.**

  | Tier | What |
  | --- | --- |
  | Always | Tests before the commit; targeted test commands; `gofmt -l .` prints nothing; `npm run typecheck` in `console/` |
  | Ask first | A new dependency (none is planned); a new IAM grant (none is planned); an RTDB rules change beyond FL1's one leaf |
  | Never | Put `budget resume`, `budget kill --repo` or `--workspace` in reach of the console (D3530); bypass the reduced-mode gate from the menu (D3701); ask for typed text in the halt dialog; send CLI text to the perf log (D3715); write the run index from `plan status`; edit `.github/workflows/`; re-record screenshot goldens |

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| The menu's Halt Fleet… goes through the same `lapseHandlers(reducedModeHandlers(…))` object as IPC, and is disabled where the mode hides kill, in refused mode and with no installation | AM1 (`picker-menu.test.ts`), AM4 (`gating.spec.ts`) |
| A halt from the menu still needs a click on Halt, and the accelerator only opens the dialog | AM1, AM2 (`halt.test.ts`) |
| No header control halts | AM3 (`entry-wiring.test.ts`) |
| `watch`, plain, TUI and `--json` list runs in one order with no repo header row | FL3a, FL3b, FL4a (`build_test.go`, frame goldens, `TestConsoleParity`) |
| A row for `o/api` with context repos `o/web`, `o/db` and `o/ui` reads `api, web +2`, and the full list is on hover | C-REPOS (`repos_test.go`, `repos.test.ts`), I-REPOS |
| An RTDB rules deployment without `contextRepos` still registers the run | FL2a (`TestRegistryDropsContextReposOnOldRules`) |
| No stylesheet has `overflow*: auto/scroll` outside the page scroller, the popup menus and the graph pan surface | OS1, closed by OS4 (`no-inner-scroll.test.ts`) |
| `plan status --window` reads at most one summary document per active plan plus one recent-entries query, with no per-plan run query once summaries exist, at 100 and 10,000 runs | I-PLANSUM (`TestPlanWindowReadsSummariesOnly`) |
| `plan status` never writes the run index | GF3 (`TestPlanStatusWindowWritesNothing`) |
| A task whose latest run left a ready PR is done in the window, with its merge unknown | GF3 (`TestWindowDoneByOutcome`) |
| The graph tab paints a skeleton or cached graph before any await | GF4 (`graph-window.test.ts`) |
| A wheel, pinch or drag tick changes the `viewBox` and rebuilds no node | GF6 (`graph-move.test.ts`) |
| The perf log takes only the contract's closed names and bounded integers, at most 20 records a second | C-PERF (`perf.test.ts`), GF7 (`perflog.test.ts`) |
| The map's `orchestrators` lists one with open items and no daemon and hides one with none, while `nodes` keeps its meaning | CL1 (`TestMapListsOpenWorkWithoutLease`) |
| A prerelease or `dev` CLI passes a read-only floor (with one warning for `dev`); every write, spend and licence floor behaves as today | CL3 (`version.test.ts`) |

## Slices

1. **graph-fast** (the worst pain first). GF1 turns the window on. DK, C-PLANSUM, GF2, GF3 and I-PLANSUM make the source fast and small. GF5, GF4 and GF6 make the screen instant and navigable. C-PERF, GF7 and I-PERF add the timings.
2. **coordinator-live**. CL0, CL1, CL2, CL3, I-MAP.
3. **app-menu**. AM1 and AM2 add the menus, AM3 removes the More button, AM5 the switcher's doors, and AM4 moves the end-to-end tests.
4. **flat-live**. C-REPOS, FL1, FL2a, FL3a, FL3b, FL4a, FL4b, FL5, FL2b, FL6, FL7, FL8, I-REPOS.
5. **one-scroll**. OS1 adds the helper and the guard. OS2 and OS3 clear their screens, FL6 and GF6 clear Live and Graph, and OS4 closes the guard.

Plus two documents tasks: DK (the new keys in the contract docs) and CK (the owner checks in the checklist). Each slice ships something useful alone.

## Tasks

### Shared documents

#### DK: the contract docs name the new keys
- Acceptance: `console/docs/json-contract.md` and `docs/desktop-console/spec.md` describe the new keys: `all_repos` on a `watch --json` and `runs ls --json` row, `recipe` on a finished row, the map's `orchestrators` and `orchestrator_edges` with `blocked_tasks`, `review_tasks`, `daemon` and `unreadable` on each, and `quiet` on the window document. They also stop saying the window floor names no release (`docs/desktop-console/spec.md`, `json-contract.md`), since GF1 sets it.
- Files: `console/docs/json-contract.md`, `docs/desktop-console/spec.md`.
- Tests: `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs ahead of code; the pins read Go to docs).
- Depends on: none.
- Commit: `docs: the console contract names this plan's new keys`
- Reviewer tier: standard.

#### CK: the owner checks enter the checklist
- Acceptance: Checks 1010, 1011 and 1012 are in `docs/gcp-live-checklist.md`, each with its row, its guard block (refused in an agent's session) and "NOT RUN", so they are not lost as Check 970 was (F33).
- Files: `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: none.
- Commit: `checklist: Checks 1010-1012 (console fixes, December)`
- Reviewer tier: standard.

### graph-fast

#### GF1: the window turns on
- Acceptance: `PLAN_STATUS_WINDOW_CLI_FLOOR` is `'0.32.0'`, `planStatusWindowSupported('0.32.0')` is true and the graph's first read sends `--window`. `floors-table.json` has a row for the floor and no exclusion.
- Files: `console/src/shared/version.ts`, `console/scripts/floors-table.json`, `console/test/unit/version.test.ts`.
- Interfaces: consumes `plan status --window` (v0.32.0).
- Tests: `version.test.ts` (the floor's `toBeNull` and source-line pins flipped; `describe('floors-release')`), `TestDocsDesktopConsoleSpawnWordsAreFlagsTheCLIRegisters`.
- Command: `cd console && npx vitest run test/unit/version.test.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: the flipped pin `expect(PLAN_STATUS_WINDOW_CLI_FLOOR).toBe('0.32.0')` fails on `null`.
- Depends on: none (DK edits the two docs that say the floor names no release).
- Commit: `console: the graph window turns on at 0.32.0 (D3716)`
- Reviewer tier: standard.

#### C-PLANSUM: the per-plan summary and the quiet fold (contract)
- Acceptance: `runindex.PlanSummary`, the `PlanSummaryReader` interface and its document path are declared. The window document's `quiet` field is in `schemas/plan-window.schema.json`, `console/src/shared/planwindow.ts` and the fixture. A stub reader answers "no summary" for every plan. `contract-plansum.md` says what each side may rely on, including that only the fold writes a summary.
- Files: `docs/console-fixes-dec/contract-plansum.md` (new), `internal/runindex/plansum.go` (new), `internal/runindex/plansum_stub.go` (new, stub), `schemas/plan-window.schema.json`, `console/src/shared/planwindow.ts`, `console/test/fixtures/plan-window.json`.
- Interfaces: produces `PlanSummary{Plan, UpdatedAt, Tasks map[string]TaskLatest{RunID, State, Outcome, PR, At}}`, `PlanSummaryReader.Summaries(ctx, plans) (map[string]PlanSummary, error)`, and the window's `quiet: {count, plans[]}`.
- Tests: `TestPlanSummaryShape` (`internal/runindex/plansum_test.go`, new), `planwindow.test.ts`.
- Command: `go test ./internal/runindex/ -run TestPlanSummaryShape -count=1 && cd console && npx vitest run test/unit/planwindow.test.ts`
- Red step: `planwindow.test.ts` decoding the fixture's `quiet` fails before the type exists.
- Depends on: none.
- Commit: `runindex: the per-plan summary contract (D3709, D3710)`
- Reviewer tier: standard (a wire format: reviewed at the rigor of GF3 and GF4).

#### GF2: the fold keeps the per-plan summary
- Acceptance: writing an index entry with a `plan_task` updates that plan's summary in the same leased fold write. A fold pass writes a summary for every plan that has entries and no summary, and `runs reindex` rebuilds them all. A summary read from the fake equals one built from scratch.
- Files: `internal/runindex/fold.go`, `internal/runindex/firestore.go`, `internal/runindex/reindex.go`, `internal/runindex/fold_test.go`, `internal/runindex/reindex_test.go`.
- Interfaces: provides C-PLANSUM's real reader (`firestoreReader.Summaries`).
- Tests: `TestFoldUpdatesPlanSummary`, `TestFoldBackfillsMissingSummary`, `TestReindexRebuildsPlanSummary`.
- Command: `go test ./internal/runindex/ -run 'TestFoldUpdatesPlanSummary|TestFoldBackfillsMissingSummary|TestReindexRebuildsPlanSummary' -count=1`
- Red step: `TestFoldUpdatesPlanSummary` finds no summary document after a write.
- Depends on: none in the graph. Launched after C-PLANSUM merges (provider).
- Commit: `runindex: the fold keeps one summary per plan (D3710)`
- Reviewer tier: standard.

#### GF3: the window by outcome, with quiet plans folded
- Acceptance: under `--window`, a task whose latest run's outcome is ready or done counts closed whatever its merge mark (D3708). A plan with no running or ready task and no run in 14 days becomes one `quiet` entry (D3709). The window reads `PlanSummaryReader`, then one range query for index entries with a `plan_task` updated after the oldest summary's `UpdatedAt`, and lays those over the summaries. So a run launched since the last fold shows, and a plan with one is never quiet. (The RTDB overlay carries no plan task, so it cannot do this.) A plan with no summary is read with the per-plan query, and nothing is written. Without `--window`, output is byte-identical.
- Files: `internal/cli/plan_status.go`, `internal/plan/window.go`, `internal/plan/window_test.go`, `internal/cli/plan_status_test.go`.
- Interfaces: consumes C-PLANSUM (stub reader in tests). Produces the window document with `quiet`.
- Tests: `TestWindowDoneByOutcome` (inverts `TestWindowKeepsAMergeUnknownTask`), `TestWindowFoldsQuietPlans`, `TestWindowRecentEntryBeatsSummary`, `TestPlanStatusWindowWritesNothing`, `TestPlanStatusWithoutWindowUnchanged`, plus `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/plan/ ./internal/cli/ -run 'TestWindow|TestPlanStatusWindowWritesNothing|TestPlanStatusWithoutWindowUnchanged|Docs' -count=1`
- Red step: `TestWindowDoneByOutcome` finds a `MergeUnknown` task in `nodes`.
- Depends on: C-PLANSUM (the type and the quiet field); DK (the Docs pin on `quiet`).
- Commit: `plan status: the window counts a run's outcome and folds quiet plans (D3708, D3709)`
- Reviewer tier: standard.

#### I-PLANSUM: the summary wired in
- Acceptance: `plan status --window` uses `firestoreReader.Summaries`, and `plansum_stub.go` is gone. Against a fake index of 42 plans, it makes at most one summary read per active plan plus one recent-entries query, and no per-plan run query once summaries exist, at 100 and at 10,000 runs. A run launched after the last fold shows through the one recent-entries query. The console's fixture `quiet` node draws.
- Files: `internal/runindex/plansum_stub.go` (deleted), `internal/cli/plan_status.go`, `internal/cli/plan_window_e2e_test.go` (new).
- Interfaces: joins GF2, GF3 and GF4 over C-PLANSUM.
- Tests: `TestPlanWindowReadsSummariesOnly`.
- Command: `go test ./internal/cli/ -run TestPlanWindowReadsSummariesOnly -count=1`
- Red step: the test counts per-plan list queries while the stub answers "no summary".
- Depends on: C-PLANSUM, GF2, GF3, GF4.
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
- Acceptance: `console/src/shared/perf.ts` declares the closed screen names (`graph`, `coordinator`) and stage names (`fetch`, `transform`, `layout`, `render`), the record shape (a screen, a stage map of non-negative integer milliseconds under 600000, a node count under 100000), a validator that refuses anything else including unknown keys, and the preload member name. `console/src/renderer/perf.ts` gives `stageTimer(screen)`, which writes to DevTools and calls the member when the bridge has it. `contract-perf.md` says what each side may rely on.
- Files: `docs/console-fixes-dec/contract-perf.md` (new), `console/src/shared/perf.ts` (new), `console/src/renderer/perf.ts` (new), `console/test/unit/perf.test.ts` (new).
- Interfaces: produces `PerfRecord`, `isPerfRecord`, `PERF_LOG_METHOD`, `stageTimer`.
- Tests: `perf.test.ts` (refuses a free string, an unknown key, a negative or huge number).
- Command: `cd console && npx vitest run test/unit/perf.test.ts`
- Red step: `perf.test.ts` sends a record with an unknown screen name and expects `isPerfRecord` false.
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
- Depends on: GF4 (two files: `entry.ts`, `screens/graph.ts`); OS2 (one file: `flight-deck.css`).
- Commit: `console: the graph pans and zooms without a redraw (D3711)`
- Reviewer tier: standard.

#### GF7: the perf log
- Acceptance: a new operation `perf.log`, with its own `ArgumentKind` validated in `validateArguments`, takes one record, refuses any record `isPerfRecord` refuses, drops records beyond 20 a second, and appends one line (numbers and the closed names only) to a rotated file in the console's log folder (1 MB, 3 files). It answers in reduced mode and during a lapse. `index.ts` registers the handler, as the mapped `ConsoleHandlers` type requires. The §5.1 table lists it.
- Files: `console/src/main/perflog.ts` (new), `console/src/main/ipc.ts`, `console/src/main/index.ts`, `console/src/preload/index.ts`, `console/src/source/source.ts` (`perf.log` joins the `Omit` behind `satisfies CliBackedHandlers`), `console/test/unit/perflog.test.ts` (new), `console/test/unit/ipc.test.ts` (its per-operation tables), `docs/desktop-console/spec.md`. Eight files, because an allow-list change moves its pins together.
- Interfaces: provides C-PERF's main side, the factory `createPerfLog`.
- Tests: `perflog.test.ts` (refusal, rate limit, rotation, line content), `ipc.test.ts` (the operation row), `go test ./internal/cli/ -run Docs`.
- Command: `cd console && npx vitest run test/unit/perflog.test.ts test/unit/ipc.test.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: `perflog.test.ts` sends a record with an argv string and expects a refusal.
- Depends on: DK (one file: `docs/desktop-console/spec.md`); AM1 (one file: `index.ts`). Launched after C-PERF merges (provider).
- Commit: `console: stage timings reach a local log (D3715)`
- Reviewer tier: opus (the IPC allow-list).

#### I-PERF: the perf log wired in
- Acceptance: opening Graph and then Coordinator in the built app writes one line each, with four stages.
- Files: `console/test/e2e/perf-log.spec.ts` (new).
- Interfaces: joins GF7, GF4 and CL2 over C-PERF.
- Tests: `perf-log.spec.ts`.
- Command: `cd console && npx playwright test test/e2e/perf-log.spec.ts`
- Red step: the spec finds no log file after opening Graph.
- Depends on: C-PERF, GF7, GF4, CL2.
- Commit: `console: graph and coordinator loads are timed end to end (D3715)`
- Reviewer tier: standard.

### coordinator-live

#### CL0: the map's new fields
- Acceptance: `MapNode` declares `blocked_tasks`, `review_tasks`, `daemon` (bool) and `unreadable` (bool). `MapDoc` declares `orchestrators` (the orchestrators with open work) and `orchestrator_edges` (the edges among them). `nodes` and `edges` keep their meaning (lease-active only), so an older console stays right, and `MapDocVersion` is unchanged. `schema.ts` lists the new keys in the same commit, so `schema.test.ts` stays green. A fixture carries a node with no daemon, and the field comments in `mapdoc.go` say what each means.
- Files: `internal/orchestrator/mapdoc.go`, `internal/orchestrator/naming_test.go` (extends `TestMapDocRoundTrip`), `console/src/shared/schema.ts`, `console/test/unit/schema.test.ts`, `console/test/fixtures/orchestrator-map.json` (new).
- Interfaces: produces the fields and their console keys.
- Tests: `TestMapDocRoundTrip`, `schema.test.ts` (map keys), `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/orchestrator/ -run TestMapDocRoundTrip -count=1 && go test ./internal/cli/ -run Docs -count=1 && cd console && npx vitest run test/unit/schema.test.ts`
- Red step: `TestMapDocRoundTrip` misses the new keys.
- Depends on: DK (the Docs pin on the new keys).
- Commit: `orchestrator: the map's blocked, review and daemon fields (D3718)`
- Reviewer tier: standard.

#### CL1: the map lists open work
- Acceptance: `orchestrators` lists every orchestrator of the project with open items, and `nodes` stays the lease-active ones. Each entry sets `daemon` from the lease, and fills `blocked_tasks` and `review_tasks`. One with no open items is hidden. Dependency and shared-PR overlap edges appear with the sweep off. Collision edges still need it. Reads run in parallel, and a failed read marks that node `unreadable` instead of failing the map.
- Files: `ee/orchestrator/mapbuild.go`, `ee/orchestrator/mapbuild_test.go`, `ee/orchestrator/map_e2e_test.go`.
- Interfaces: fills CL0's fields.
- Tests: `TestMapListsOpenWorkWithoutLease`, `TestMapHidesIdle`, `TestMapOverlapWithoutSweep`, `TestMapOneUnreadableNode`, plus the existing `TestMapReadsActiveOnly` rewritten.
- Command: `go test -tags ee ./ee/orchestrator/ -run 'TestMap' -count=1 && go test ./internal/eeboundary/ -count=1`
- Red step: `TestMapListsOpenWorkWithoutLease` finds no `orchestrators`.
- Depends on: CL0 (the fields it fills, in the same struct).
- Commit: `orchestrator map: every orchestrator with open work (D3712, D3718)`
- Reviewer tier: standard.

#### CL2: the Coordinator from a session cache
- Acceptance: the tab draws `orchestrators` and `orchestrator_edges` when present, else today's `nodes` and `edges`. A visit paints the session's last map at once with its "as of" time and refreshes in the background, and the first visit shows the skeleton. Each node shows its driver (sanitized), active, blocked and review counts, "no daemon" where `daemon` is false and "unreadable" where it is set. A layout that takes longer than 5 s falls back to the list. Each load reports its stages through `stageTimer`.
- Files: `console/src/renderer/screens/coordinator.ts`, `console/src/renderer/graph/layout-client.ts`, `console/test/unit/coordinator.test.ts`, `console/test/unit/layout-client.test.ts`.
- Interfaces: consumes CL0's fields and keys, C-PERF.
- Tests: `coordinator.test.ts` ("paints the cached map first", "names the driver and the counts", "marks no daemon"), `layout-client.test.ts` ("times out to the list").
- Command: `cd console && npx vitest run test/unit/coordinator.test.ts test/unit/layout-client.test.ts`
- Red step: "paints the cached map first" sees the skeleton on a second visit.
- Depends on: CL0 (the fields and keys); C-PERF (interface).
- Commit: `console: the Coordinator paints its last map at once (D3713)`
- Reviewer tier: standard.

#### CL3: dev builds and floors
- Acceptance (D3714 as amended): a new `meetsReadFloor(version, floor)` admits a prerelease or git-describe version whose core meets the floor, and admits `dev` or an unreadable version with one `console.warn` line, once per session. The read-only gates in `version.ts` (`orchestratorMapSupported`, `planStatusWindowSupported` and the other read floors) call it. `meetsCliFloor` and its write and licence callers (`LAUNCH`, `NO_APPLY`, `MODELS_ADD`, `IMAGE_ADD`, `SETUP`, `SETUP_BUDGET`, `LICENCE_KEY`) are unchanged. The stale comments in `spawn.ts`, `cli.ts` and `ipc.ts` (F40) are fixed.
- Files: `console/src/shared/version.ts`, `console/test/unit/version.test.ts`, `console/src/source/cli.ts`, `console/src/main/spawn.ts`, `console/src/main/ipc.ts`.
- Interfaces: adds `meetsReadFloor`. No caller of `meetsCliFloor` changes.
- Tests: `version.test.ts` (`0.34.0-rc.1`, `v0.33.1-12-gabc` and `dev` through `meetsReadFloor` and through `meetsCliFloor`, the second unchanged; the one warning), `spawn.test.ts`, `ipc.test.ts`.
- Command: `cd console && npx vitest run test/unit/version.test.ts test/unit/spawn.test.ts test/unit/ipc.test.ts`
- Red step: `orchestratorMapSupported('0.34.0-rc.1')` is false.
- Depends on: GF1 (one file: `version.ts`); GF7 (one file: `ipc.ts`).
- Commit: `console: dev and prerelease CLIs pass the read-only floors (D3714)`
- Reviewer tier: opus (the write and licence floors).

#### I-MAP: the map end to end
- Acceptance: a map document written by CL1's builder from a fake RTDB is regenerated as `orchestrator-map-built.json`, and `coordinator.test.ts` draws it.
- Files: `ee/orchestrator/cli/map_test.go`, `console/test/fixtures/orchestrator-map-built.json` (new), `console/test/unit/coordinator.test.ts`.
- Interfaces: joins CL1 and CL2.
- Tests: `TestMapFixtureMatchesConsole`, `coordinator.test.ts` ("draws the builder's document").
- Command: `go test -tags ee ./ee/orchestrator/cli/ -run TestMapFixtureMatchesConsole -count=1 && go test ./internal/eeboundary/ -count=1 && cd console && npx vitest run test/unit/coordinator.test.ts`
- Red step: the console test finds no built fixture.
- Depends on: CL1, CL2.
- Commit: `orchestrator map: the console's fixture is the builder's own output`
- Reviewer tier: standard.

### app-menu

#### AM1: the Fleet and File menus
- Acceptance: the application menu has Fleet → "Halt Fleet…" (`CmdOrCtrl+Alt+Shift+H`) and File → "New Installation…" and "Add Project…". `index.ts` builds the gated handler object (`lapseHandlers(reducedModeHandlers(…))`) once, outside `registerHandlers`, and both IPC and the menu call `fleet.halt` on it. Halt Fleet… is disabled where `hidesView(compatibility, 'kill')`, in refused mode and with no installation, and the menu is rebuilt when those change. A refusal thrown by the handler is caught, never an uncaught error; it rejects before `fleet.halt` opens any window (a withheld view, or `storedCompatibility` before the handshake landed), so the confirm window's own line for it is AM2's. "Add Project…" calls main's existing door (`onAddProject` in `index.ts`, behind `addProjectRefusal`), and "New Installation…" opens the installation picker (the `Installations…` path), so neither needs a renderer route. The template is built by a function in `picker.ts` that takes the handler and the state, so a unit test can drive it.
- Files: `console/src/main/picker.ts`, `console/src/main/index.ts`, `console/test/unit/picker-menu.test.ts` (new).
- Interfaces: consumes `fleet.halt`'s gated handler and the picker window's add steps.
- Tests: `picker-menu.test.ts` over the template function ("calls the handler it is given", "disabled in reduced mode, refused mode and with no installation", "a thrown refusal is shown", "three-modifier accelerator", "Add Project calls onAddProject and shows its refusal"). That the handler is the shared gated object is proven end to end by AM4.
- Command: `cd console && npx vitest run test/unit/picker-menu.test.ts test/unit/picker-home.test.ts`
- Red step: the template has no item with id `fleet-halt`.
- Depends on: none.
- Commit: `console: Halt Fleet and the add doors move to the native menu (D3701-D3703)`
- Reviewer tier: opus (the halt's gate).

#### AM2: the halt's outcome in the confirm window
- Acceptance: after Halt, the confirm window shows the outcome line with one Close button: today's text (`Halted. Resume with fugaro budget resume --all`), or the CLI's own refusal. So a menu halt reports without the renderer. **A refusal a gate threw before the window opened -- AM1's own catch (`showMenuRefusal` in `index.ts`) -- is shown on that same line, opened by that path directly rather than by the halt factory**, so a stale or forced menu click is never silent. The outcome lines move from `entry.ts` to `console/src/shared/halt.ts`.
- Files: `console/src/shared/halt.ts`, `console/src/main/halt.ts`, `console/src/main/confirm.ts`, `console/src/renderer/confirm.ts`, `console/src/main/index.ts` (wires `showOutcome` into the `HaltDeps` it builds and into `showMenuRefusal`), `console/test/unit/halt.test.ts`, `console/test/unit/confirm-view.test.ts`.
- Interfaces: `HaltDeps` (in `shared/halt.ts`) gains `showOutcome`. The `HaltOutcome` shape is unchanged.
- Tests: `halt.test.ts` ("shows the outcome after a halt"), `confirm-view.test.ts` ("outcome phase", "the gate refusal's line"), `halt-contract.test.ts`.
- Command: `cd console && npx vitest run test/unit/halt.test.ts test/unit/confirm-view.test.ts test/unit/halt-contract.test.ts`
- Red step: `halt.test.ts` sees no `showOutcome` call after `halted`.
- Depends on: AM1 (one file: `index.ts`).
- Commit: `console: the confirm window states the halt's outcome (D3701)`
- Reviewer tier: opus (the halt path).

#### AM3: the More button and the switcher doors go
- Acceptance: the header has no More button. `entry.ts` no longer holds the halt lines. `docs/console-styling/spec.md` §2.1 and §4 have no More row.
- Files: `console/src/renderer/entry.ts`, `console/src/renderer/theme/base.css`, `console/test/unit/entry-wiring.test.ts`, `docs/console-styling/spec.md`.
- Interfaces: removes `drawMore`, `HaltBridge` and the `MORE_*` and `HALT*_LINE` constants.
- Tests: `entry-wiring.test.ts` ("the header has no halt and no More"), `go test ./internal/cli/ -run Docs`.
- Command: `cd console && npx vitest run test/unit/entry-wiring.test.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: "the header has no halt and no More" finds `.console-more-button`.
- Depends on: AM1 (behaviour: the menu must hold the halt and the doors before they leave the header); AM2 (the lines it moves); GF6 (one file: `entry.ts`); OS3 (one file: `base.css`).
- Commit: `console: the header's More button goes (D3719)`
- Reviewer tier: standard.

#### AM5: the switcher's add doors go
- Acceptance: the switcher's foot has no "+ Add installation" or "Add project" row; the File menu holds both (AM1).
- Files: `console/src/renderer/entry.ts`, `console/test/unit/theme-selectors.test.ts`, `console/test/e2e/entry.spec.ts`, `console/test/e2e/installations.spec.ts`, `console/test/e2e/rail.spec.ts`.
- Interfaces: removes the `RAIL_ADD*` constants.
- Tests: `theme-selectors.test.ts`, the three specs.
- Command: `cd console && npx vitest run test/unit/theme-selectors.test.ts && npx playwright test test/e2e/entry.spec.ts test/e2e/installations.spec.ts test/e2e/rail.spec.ts`
- Red step: `rail.spec.ts` finds `button.console-rail-add`, then is rewritten to assert its absence.
- Depends on: AM1 (behaviour: the File menu holds the doors first); AM3 (one file: `entry.ts`); FL6 (one file: `entry.spec.ts`).
- Commit: `console: the switcher's add doors move to the File menu (D3703)`
- Reviewer tier: standard.

#### AM4: the halt's end-to-end tests drive the menu
- Acceptance: `halt.spec.ts` and `gating.spec.ts` click the `fleet-halt` menu item through `electronApp.evaluate`. They prove the count dialog, Cancel, Halt and its outcome line, the item disabled in the reduced mode, and that a click forced in the reduced mode is refused by the same gate as IPC.
- Files: `console/test/e2e/halt.spec.ts`, `console/test/e2e/gating.spec.ts`.
- Tests: the two specs.
- Command: `cd console && npx playwright test test/e2e/halt.spec.ts test/e2e/gating.spec.ts`
- Red step: `HEADER_MORE_SELECTOR` no longer resolves after AM3.
- Depends on: AM1, AM2 (behaviour); AM3 (the selectors it removes).
- Commit: `console: the halt's end-to-end tests use the menu`
- Reviewer tier: standard.

### flat-live

#### C-REPOS: a run's repositories (contract)
- Acceptance: `AgentEntry` declares `ContextRepos []string` (`contextRepos`). `watch.ShortRepos(repo, context, 2)` shows names without their owner: `o/api` with `o/web`, `o/db`, `o/ui` reads `api, web +2`, and an owner prefix stays only where two names would collide. Its TypeScript twin `shortRepos` in `console/src/shared/repos.ts` gives the same strings on a shared table. `contract-repos.md` says the first name is the written repo, the rest are read-only, and the row field is `all_repos`.
- Files: `docs/console-fixes-dec/contract-repos.md` (new), `internal/watch/repos.go` (new), `internal/watch/repos_test.go` (new), `internal/budget/model.go`, `console/src/shared/repos.ts` (new), `console/test/unit/repos.test.ts` (new).
- Interfaces: produces the field, the row field's name and the shortening rule.
- Tests: `TestShortRepos`, `repos.test.ts` (the same table).
- Command: `go test ./internal/watch/ -run TestShortRepos -count=1 && cd console && npx vitest run test/unit/repos.test.ts`
- Red step: `TestShortRepos` fails to build before `ShortRepos` exists.
- Depends on: none.
- Commit: `watch: the repos contract (D3705)`
- Reviewer tier: standard.

#### FL1: the rules admit contextRepos
- Acceptance: the RTDB rules validate `agents/<slug>/<run>/contextRepos` as an object whose keys match `/^[0-4]$/` (`token.MaxContextRepos` is 5) and whose values are short strings, readable like `recipe`. The rules golden moves, with no rules-version bump.
- Files: `internal/budget/rules/rules.json.tmpl`, `internal/budget/rules/testdata/rules.golden.json`, `internal/budget/rules/rules_test.go`, `internal/budget/rules/emulator_runs_test.go`.
- Tests: `TestRulesGolden`, the emulator case for `contextRepos` (accept, and refuse over the limit).
- Command: `go test ./internal/budget/rules/ -run TestRulesGolden -count=1 && go test -tags firebase ./internal/budget/rules/ -run TestEmulatorRuns -count=1` (the emulator file is `//go:build firebase`)
- Red step: the emulator refuses a `contextRepos` write.
- Depends on: none.
- Commit: `rules: a run's context repos (D3705)`
- Reviewer tier: opus (Firebase rules).

#### FL2a: the registry writes contextRepos
- Acceptance: the runner's registry entry carries the task's `ContextRepos`. On a rules deployment that refuses the field, Start and the heartbeat drop it first (`dropRefusedChildren` orders `contextRepos` ahead of older children) and register the run.
- Files: `internal/runner/budget_session.go`, `internal/runner/budget_entry_internal_test.go`, `internal/budget/registry.go`, `internal/budget/registry_test.go`.
- Interfaces: provides C-REPOS's writer side.
- Tests: `TestRegistryEntryContextRepos`, `TestRegistryDropsContextReposOnOldRules` (Start and heartbeat).
- Command: `go test ./internal/runner/ ./internal/budget/ -run 'TestRegistryEntryContextRepos|TestRegistryDropsContextReposOnOldRules' -count=1`
- Red step: `TestRegistryEntryContextRepos` sees an empty field.
- Depends on: none in the graph. Launched after C-REPOS merges (provider).
- Commit: `runner: the registry entry names the run's context repos (D3705)`
- Reviewer tier: standard.

#### FL3a: watch's model and plain output flat
- Acceptance: `View` gains `Runs`, one ordered list of every run with no repo grouping. `View.Repos` stays, for the budget figures `--json` still prints. `RenderPlain` prints one table with a `REPOS` column and no per-repo meter or kill banner, and keeps the project total line. A run of a killed repo has `killed` in its flags.
- Files: `internal/watch/build.go`, `internal/watch/plain.go`, `internal/watch/build_test.go`, `internal/watch/plain_test.go`, `internal/cli/watch_test.go` (`TestWatchPlainNoEscapes` pins a per-repo meter), `console/test/fixtures/watch-parity.json` (regenerated).
- Interfaces: consumes C-REPOS. Produces `View.Runs`.
- Tests: `TestBuildFlatOrder` (replaces `TestBuildGroupsByRepo`), `TestRenderPlain*`, `TestConsoleParity` (fixture regenerated).
- Command: `go test ./internal/watch/ -run 'TestBuild|TestRenderPlain|TestPlain|TestConsoleParity' -count=1 && go test ./internal/cli/ -run TestWatchPlainNoEscapes -count=1 && cd console && npx vitest run test/unit/live-parity.test.ts`
- Red step: `TestBuildFlatOrder` interleaves two repos' runs and finds no `View.Runs`.
- Depends on: C-REPOS (the field and `ShortRepos`).
- Commit: `watch: one flat run list in the model and the plain output (D3704, D3705)`
- Reviewer tier: standard.

#### FL3b: watch --json flat
- Acceptance: `BuildJSON` emits `runs[]` in `View.Runs` order, each row with `all_repos`, classed in `WIRE_TEXT_CLASSES` as repository names. A finished row carries `recipe` (F14). The budget `repos[]` is unchanged, and the `JSONRun.Job` comment no longer says the grouping stays by repository. `RUN_KEYS` and the finished keys in `schema.ts` list `all_repos` and `recipe` in the same commit. `console/test/fixtures/watch-parity.json` is regenerated (`TestConsoleParity`).
- Files: `internal/watch/json.go`, `internal/watch/json_test.go`, `console/src/shared/schema.ts`, `console/test/unit/schema.test.ts`, `console/test/fixtures/watch-parity.json` (regenerated).
- Interfaces: consumes FL3a's `View.Runs`. Produces the rows I-REPOS joins.
- Tests: `TestBuildJSON*`, `TestWatchJSON*` (new: `TestWatchJSONFlatOrder`), `TestConsoleParity`, `schema.test.ts`, `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/watch/ -run 'TestBuildJSON|TestWatchJSON|TestConsoleParity' -count=1 && go test ./internal/cli/ -run Docs -count=1 && cd console && npx vitest run test/unit/schema.test.ts`
- Red step: `TestWatchJSONFlatOrder` finds `runs[]` in block order.
- Depends on: FL3a (behaviour: `View.Runs`); CL0 (one file: `schema.ts`); DK (the Docs pin).
- Commit: `watch: --json lists runs flat, each with its repos (D3705)`
- Reviewer tier: standard.

#### FL4a: watch's frame flat
- Acceptance: the TUI frame draws `View.Runs` as one list with no repo header, meter or kill banner, and keeps the project total line. The frame goldens follow.
- Files: `internal/watch/render.go`, `internal/watch/render_test.go`, `internal/watch/tui_test.go`, `internal/watch/testdata/*.golden`.
- Interfaces: consumes FL3a's `View.Runs`.
- Tests: `TestFrame*` (`TestFrameKilledRepo` becomes a killed flag on a row), `TestSelectionAndFold` (no repo header on screen).
- Command: `go test ./internal/watch/ -run 'TestFrame|TestSelectionAndFold' -count=1`
- Red step: `TestFrameWide` finds a repo header line.
- Depends on: FL3a (behaviour: the list it draws, one package).
- Commit: `watch: the screen draws one run list (D3704)`
- Reviewer tier: standard.

#### FL4b: watch's cursor and keys without the repo keys
- Acceptance: the cursor walks runs only, and no row folds. `k` and `r` (repo kill and resume) are gone from `keys.go` and `tui.go`, and `K` stays. The help line follows.
- Files: `internal/watch/cursor.go`, `internal/watch/keys.go`, `internal/watch/tui.go`, `internal/watch/cursor_test.go`, `internal/watch/keys_test.go`, `internal/watch/tui_test.go`.
- Interfaces: consumes FL3a's `View.Runs`.
- Tests: `TestCursor*`, `TestKill*` ("no repo kill"), `TestSelectionAndFold` (no fold).
- Command: `go test ./internal/watch/ -run 'TestCursor|TestKill|TestSelection' -count=1`
- Red step: `keys_test.go` finds `KillRepo` bound to `k`.
- Depends on: FL4a (behaviour: the frame the cursor walks).
- Commit: `watch: the cursor walks runs and the repo keys go (D3704)`
- Reviewer tier: standard.

#### FL5: watch filters
- Acceptance: `watch --state S`, `--launched-by P` and `--recipe R` narrow running and finished rows in every output mode, repeatable, ANDed with `--repo`. The `Long` help no longer says "one block per repository".
- Files: `internal/cli/watch.go`, `internal/watch/filter.go`, `internal/watch/filter_test.go`, `website/content/cli-reference.md` (regenerated by `ee/clidoc`).
- Tests: `TestFilterState`, `TestFilterLaunchedBy`, `TestFilterRecipe` (finished rows included), `TestCliReferenceIsCurrent`, `TestCliReferenceNamesEveryCommandAndFlag`.
- Command: `go test ./internal/watch/ -run 'TestFilter' -count=1 && go test ./ee/clidoc/ -count=1 && go test ./internal/cli/ -run TestCliReference -count=1`
- Red step: `TestFilterRecipe` keeps a run of another recipe.
- Depends on: FL3a (behaviour: the flat list it filters).
- Commit: `watch: filter by state, launcher and recipe (D3706)`
- Reviewer tier: standard.

#### FL2b: runs ls rows name their repos
- Acceptance: `runs ls --json` rows carry `all_repos` (the run's repo, then its context repos from the task). `RECORD_KEYS` in `schema.ts` lists it in the same commit.
- Files: `internal/runview/runview.go`, `internal/runview/repos_test.go` (new), `console/src/shared/schema.ts`, `console/test/unit/schema.test.ts`.
- Tests: `TestRowRepos`, `schema.test.ts`, `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/runview/ -run TestRowRepos -count=1 && go test ./internal/cli/ -run Docs -count=1 && cd console && npx vitest run test/unit/schema.test.ts`
- Red step: `TestRowRepos` finds no `AllRepos` field.
- Depends on: FL3b (one file: `schema.ts`); DK (the Docs pin).
- Commit: `runs ls: each row names its repos (D3705)`
- Reviewer tier: standard.

#### FL6: Live lists runs flat
- Acceptance: the Live screen draws one run table with no repo panels, no sparklines and no kill banners, keeps the project's total line, and flags a run whose repository is killed (from the document's `repos[]` kill state). A repos column goes through `shortRepos` and a `TEXT_CLASSES` class, with the full list on hover. The table has no inner scroller and no `min-width`, and long cells are cut by `clip`.
- Files: `console/src/renderer/screens/live.ts`, `console/src/renderer/theme/flight-deck.css`, `console/test/unit/live.test.ts`, `console/test/unit/entry-wiring.test.ts`, `console/test/e2e/live.spec.ts`, `console/test/e2e/entry.spec.ts`.
- Interfaces: consumes C-REPOS (`all_repos`, `shortRepos`) and OS1 (`clip`).
- Tests: `live.test.ts` ("one table, no repo panel", "repos column, sanitized"), `live.spec.ts`.
- Command: `cd console && npx vitest run test/unit/live.test.ts && npx playwright test test/e2e/live.spec.ts`
- Red step: "one table, no repo panel" finds `section.live-repo`.
- Depends on: C-REPOS (interface); OS1 (the helper, smaller than a contract for it); GF6 (one file: `flight-deck.css`); AM3 (one file: `entry-wiring.test.ts`).
- Commit: `console: Live lists runs flat (D3704, D3705, D3707)`
- Reviewer tier: standard.

#### FL7: Live filters and sorting
- Acceptance: filter chips for status, launcher, recipe and repository narrow the table. A column header click sorts it, and a second click reverses. Watch's order is the default, and the choice holds for the session.
- Files: `console/src/renderer/screens/live.ts`, `console/src/renderer/screens/live-filter.ts` (new), `console/test/unit/live-filter.test.ts` (new).
- Tests: `live-filter.test.ts`.
- Command: `cd console && npx vitest run test/unit/live-filter.test.ts test/unit/live.test.ts`
- Red step: a status chip leaves a row of another status.
- Depends on: FL6 (one file: `live.ts`).
- Commit: `console: Live filters and sorts its runs (D3706)`
- Reviewer tier: standard.

#### I-REPOS: repos end to end
- Acceptance: an `AgentEntry` for `o/api` with context repos `o/web`, `o/db` and `o/ui` becomes a `watch --json` row whose console cell reads `api, web +2`. `watch-parity.json` is regenerated from watch's renderers with that row.
- Files: `internal/watch/console_parity_test.go`, `console/test/unit/live-parity.test.ts`, `console/test/fixtures/watch-parity.json`.
- Interfaces: joins FL2a, FL3a, FL3b and FL6 over C-REPOS.
- Tests: `TestConsoleParity`, `live-parity.test.ts`.
- Command: `go test ./internal/watch/ -run TestConsoleParity -count=1 && cd console && npx vitest run test/unit/live-parity.test.ts`
- Red step: the parity fixture has no `all_repos`.
- Depends on: C-REPOS, FL2a, FL3a, FL3b, FL6.
- Commit: `watch, console: the repos column agrees end to end`
- Reviewer tier: standard.

#### FL8: the docs say flat
- Acceptance: `docs/desktop-console/spec.md`, `docs/generic-tool/spec.md`, `docs/design/v1.md` and `docs/console-styling/spec.md` describe one run list and the filters, with no repository block, fold key or `k`/`r` repo keys.
- Files: `docs/desktop-console/spec.md`, `docs/generic-tool/spec.md`, `docs/design/v1.md`, `docs/console-styling/spec.md`.
- Tests: `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: FL4b, FL6 (the behaviour they describe); GF7 (one file: `docs/desktop-console/spec.md`).
- Commit: `docs: watch and Live list runs flat`
- Reviewer tier: standard.

### one-scroll

#### OS1: the clip helper and the scroll guard
- Acceptance: `clip(element, text)` sets the text, the `clip` class (one line, ellipsis) and `title` to the full text. `no-inner-scroll.test.ts` scans every stylesheet and fails on `overflow`, `overflow-x` or `overflow-y` set to `auto` or `scroll`, outside an allow-list. The list holds the page scroller (`main.console-page`), the popup menus (`div.console-switcher-menu`) and the graph pan surface (D3707), plus a pending list naming each current offender with the task that removes it.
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
- Tests: `run.test.ts` ("the log flows and expands"), the guard (its two pending rows removed).
- Command: `cd console && npx vitest run test/unit/run.test.ts test/unit/no-inner-scroll.test.ts`
- Red step: "the log flows" finds `max-height` on `ol.run-log-list`.
- Depends on: OS1 (one file: the guard).
- Commit: `console: the Run screen's logs flow in the page (D3707)`
- Reviewer tier: standard.

#### OS3: the confirm task and the installation issue flow
- Acceptance: `.console-confirm-task` and `pre.installation-issue-lines` have no height bound and no scroll, and they wrap. The confirm window's own page scrolls if it must, as the page scroller of that window.
- Files: `console/src/renderer/theme/screens.css`, `console/src/renderer/theme/base.css`, `console/test/unit/confirm-view.test.ts`.
- Tests: `confirm-view.test.ts` ("the task box flows").
- Command: `cd console && npx vitest run test/unit/confirm-view.test.ts`
- Red step: the old "gives the task box a rule that scrolls it" case is inverted and fails.
- Depends on: AM2 (one file: `confirm-view.test.ts`); OS1 (one file: `base.css`).
- Commit: `console: the confirm task and the installation issue flow (D3707)`
- Reviewer tier: standard.

#### OS4: the guard closes
- Acceptance: the guard's pending list is empty. Only the page scroller, the popup menus and the graph pan surface remain on its allow-list.
- Files: `console/test/unit/no-inner-scroll.test.ts`.
- Tests: `no-inner-scroll.test.ts`.
- Command: `cd console && npx vitest run test/unit/no-inner-scroll.test.ts`
- Red step: an empty pending list fails while any offender is left.
- Depends on: OS2, OS3, FL6, GF6 (behaviour: each removes its offenders; OS2 also one file).
- Commit: `console: no inner scroller is left (D3707)`
- Reviewer tier: standard.

### Contract change held in reserve

- **R-plansum**, raised by GF2 only if a summary per plan is too large at about 1000 tasks and needs pages. It amends `plansum.go` and `contract-plansum.md`, and reaches GF3 and I-PLANSUM.
It waits on its contract and on GF2. It is not proposed for launch.

## Parallel execution

### Edges broken by a contract

| Contract | Was | Integration | Why an interface was enough |
| --- | --- | --- | --- |
| C-PLANSUM | GF3 needed GF2; GF4 needed GF3 | I-PLANSUM | The window needs the summary's shape, not real summaries; the console needs the `quiet` field's shape |
| C-PERF | GF4 and CL2 needed GF7 | I-PERF | The screens need the timer's signature, not the log file |
| C-REPOS | FL3a needed FL2a; FL6 needed FL3b | I-REPOS | Each needs the field names and the shortening rule, not the other's data |

### Edges kept

- GF4 → GF5: behaviour. The cached-positions path keys on the new layout's output.
- GF6 → GF4: two files. GF6 → OS2: one file (`flight-deck.css`).
- GF3, CL0, FL3b, FL2b → DK: the Docs pin needs the new key names (`quiet`, the map keys, `all_repos`) documented first. GF7 → DK: one file.
- FL3b, FL4a, FL5 → FL3a: behaviour. One package reads the `View.Runs` FL3a adds. FL4b → FL4a: behaviour (the frame the cursor walks). FL3b → FL3a is also one file (`watch-parity.json`).
- FL3b → CL0, FL2b → FL3b: one file (`schema.ts`).
- CL1, CL2 → CL0: CL1 fills the fields in the same struct, and CL2 needs their console keys, which must land with them (one file, `schema.ts`, held to the Go tags). A contract would own `schema.ts`, which FL3b and FL2b also write.
- FL7 → FL6: one file. FL6 → OS1: the helper is smaller than a contract for it. FL6 → GF6: one file (`flight-deck.css`). FL6 → AM3: one file (`entry-wiring.test.ts`).
- AM3 → AM1, AM2: behaviour. AM3 → GF6, OS3: one file each. AM2 → AM1: one file (`index.ts`). AM5 → AM1: behaviour; AM5 → AM3, FL6: one file each. AM4 → AM1, AM2, AM3: behaviour and the selectors AM3 removes.
- CL3 → GF1, GF7: one file each.
- OS2 → OS1; OS3 → OS1, AM2: one file each. OS4 → OS2, OS3, FL6, GF6: behaviour.
- GF7 → AM1: one file (`index.ts`).
- FL8 → FL4b, FL6: behaviour; FL8 → GF7: one file.
- Integrations depend on their contract and on both sides of every edge it broke.
- R-plansum → C-PLANSUM, GF2.

### Levels

The graph read computes these levels. GF2 and FL2a appear at level 0 because the graph forbids their edge to their contract. They are launched once that contract has merged (see Conventions).

| Level | Tasks |
| --- | --- |
| 0 | DK, CK, GF1, C-PLANSUM, GF5, C-PERF, AM1, C-REPOS, FL1, OS1 (and GF2, FL2a, launched after their contracts) |
| 1 | GF3, GF4, CL0, AM2, FL3a, OS2 |
| 2 | I-PLANSUM, GF6, GF7, CL1, CL2, FL3b, FL4a, FL5, OS3 |
| 3 | I-PERF, CL3, I-MAP, AM3, FL4b, FL2b |
| 4 | AM4, FL6 |
| 5 | AM5, FL7, I-REPOS, FL8, OS4 |

R-plansum, if raised, sits at level 1. The critical path (AM1 → AM2 → OS3 → AM3 → FL6 → AM5) is a chain of shared files: `index.ts`, `confirm-view.test.ts`, `base.css`, `entry-wiring.test.ts` and `entry.spec.ts`. The graph module's own work is done by level 2, its timings and the Coordinator by level 3.

### Shared files

| File | Writers, in order |
| --- | --- |
| `console/src/renderer/entry.ts` | GF4, GF6, AM3, AM5 |
| `console/test/e2e/entry.spec.ts` | FL6, AM5 |
| `console/src/renderer/screens/graph.ts` | GF4, GF6 |
| `console/src/renderer/theme/flight-deck.css` | OS2, GF6, FL6 |
| `console/src/renderer/theme/base.css` | OS1, OS3, AM3 |
| `console/src/shared/version.ts`, `version.test.ts` | GF1, CL3 |
| `console/src/shared/schema.ts`, `schema.test.ts` | CL0, FL3b, FL2b |
| `console/src/main/ipc.ts` | GF7, CL3 |
| `console/src/main/index.ts` | AM1, AM2, GF7 |
| `console/test/unit/confirm-view.test.ts` | AM2, OS3 |
| `console/test/unit/entry-wiring.test.ts` | GF4, AM3, FL6 |
| `console/test/unit/no-inner-scroll.test.ts` | OS1, OS2, OS4 |
| `console/test/unit/coordinator.test.ts` | CL2, I-MAP |
| `console/src/renderer/screens/live.ts` | FL6, FL7 |
| `docs/desktop-console/spec.md` | DK, GF7, FL8 |
| `docs/console-styling/spec.md` | FL8 |
| `console/test/fixtures/watch-parity.json` | FL3a, FL3b, I-REPOS |
| `internal/cli/plan_status.go` | GF3, I-PLANSUM |
| `internal/watch/testdata/*.golden` | FL4a |

Every pair of writers of one file is joined by a chain of edges, so no level holds two writers of one file. A contract's files are written by no other task, except that I-PLANSUM deletes its contract's stub and the reserved R-plansum amends its own.

## The graph read

`fugaro plan graph --plan docs/console-fixes-dec/implementation-plan.md` reads the graph with no refusal. It was read with a CLI built from `main` at `14e17d797`, because the installed 0.33.1 prints no estimate line. What it printed:

```
critical path (6 tasks): AM1 -> AM2 -> OS3 -> AM3 -> FL6 -> AM5
bottleneck: AM1
ready in 257–1156 min, no history yet for 14 tasks (41 tasks; tiers for 27, seeds for 14; from the cached history of 2026-11-22 07:25 UTC)
gain: 6 broken, 47 kept, 7 added; before 8 tasks, weight 11.5; after 6 tasks, weight 8.5; improves
```

The estimate is what the tiers and this machine's cached history predict, not a figure the plan holds to. It is informational and reserves no budget.

## Checks

| Check | What it measures | Who runs it |
| --- | --- | --- |
| 1010 | On project `fugaro`, `time fugaro plan status --window --json` five times: under 1 s warm, under 100 nodes. Then a cold click on Graph paints within about 1 s, and the perf log line shows the four stages | The owner, after the releases carrying I-PLANSUM, GF4 and I-PERF |
| 1011 | On a sandbox installation: Fleet → Halt Fleet… opens the dialog with the count; Cancel spawns nothing; the accelerator opens the same dialog; Halt halts and states its outcome; `fugaro budget resume --all` clears it | The owner, after the console release carrying AM1–AM4 |
| 1012 | On project `fugaro`, the Coordinator lists the orchestrator with its driver and counts, marked "no daemon", within about 1 s | The owner, after the releases carrying CL1 and CL2 |

No agent runs any step of them. CK adds all three to `docs/gcp-live-checklist.md` with their guard blocks.

## After-deploy steps

None beyond "run `fugaro update`". FL1's rules leaf ships through it, and GF2's fold backfills the summaries itself. Each pull request's `### For operators` says so.

## Considered and declined

- A main→renderer push channel for the menu (D3701, the alternative): it widens an invoke-only surface. The File items open the picker window instead.
- Recording merges in the index (D3708, the alternative): it is exact but slow to fill, and nothing records merges made outside Fugaro.
- `plan status` writing missing summaries (round-1 review): it would add an unleased writer of the index, running as the reader. The leased fold backfills instead.
- A session heartbeat for orchestrators (D3712, the alternative): it would add a lease to the skill and the CLI. Open work answers the spec without it.
- Keeping the row wrap under pan (D3711, the alternative).
- Flattening `View.Repos` in place: it reaches 12 files of `internal/watch`. `View.Runs` is added beside it instead.
- Moving `.notice-title`, `cutTitle` and the ad hoc `title` attributes onto `clip` (F20): they already cut long text without a scroller, and D3707 asks for no scroll, not one helper. New cells use `clip`.
- Reusing `nodes` for the open-work set (round-2 review): `nodes` is documented as the lease-active orchestrators, so a reused name would make an older console's empty-state words false. New names instead.
