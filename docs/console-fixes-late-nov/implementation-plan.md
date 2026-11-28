# Console fixes (late Nov 2026): implementation plan

**Status: plan only. Nothing is implemented, and no task is approved.** Each task needs the owner's explicit go before a run starts. The plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where the two differ. It rests on the owner's answers D3500–D3511 and the resolutions D3512–D3517 (2026-11-28). The graph is [implementation-plan.graph.json](implementation-plan.graph.json), beside this file.

The answers that shape the plan most:

- D3500: the halt becomes a real write, reached only through the main-process confirm window.
- D3504/D3505: the graph's window is computed by `plan status --window`, over one index query per plan.
- D3508/D3509: the Coordinator's floor is set to 0.29.0, every stale null floor is set, and `release.sh` lists those still null.
- D3510: every active-only Cloud Run listing is bounded by `backend.MaxRunTime`.

## Conventions every part follows

- `CLAUDE.md` and the rules files the paths load: `.claude/rules/console.md` for `console/**`, `.claude/rules/terraform.md` for `deploy/terraform/**`. Not restated here.
- **Hermetic tests.** Use `internal/gcpfake` (its `Server.Requests()` log is the call counter), `internal/testutil` and `t.TempDir()`. No agent makes a live cloud call. Live timings are the owner's Check 970.
- **No secret-shaped literal** in any test or fixture. The licence tests (ED2) build a key shape at runtime, as `console/test/unit/licence-screen.test.ts` does today.
- **A field never changes meaning.** `plan status --json` without `--window` is unchanged (D3504 amendment). `--window` adds a document whose fields are new names.
- **The console's allow-lists** (`console/src/main/spawn.ts`, `CONSOLE_OPERATIONS` in `console/src/main/ipc.ts`) change in ROWS, ED2 and ED3. Each needs an independent review, its pinning tests in `console/test/unit/` and the §5.1 table in `docs/desktop-console/spec.md`.
- **Version floors.** A console feature that needs a new CLI flag gates on a `*_CLI_FLOOR` in `console/src/shared/version.ts`. A floor for an unreleased flag stays `null`, and CF2's `release.sh` line names it at the cut.
- **`fugaro update` is the whole upgrade.** If GW1a needs a new Firestore index (U1), it ships as Terraform that `update` applies. Its pull request carries the `### For operators` line ("run `fugaro update`") and a convergence test with a run in flight (`TestUpdateLeavesARunInFlightRunning`).
- **Docs are tested.** After a change to `docs/desktop-console/spec.md`, `docs/console-styling/spec.md`, `console/docs/json-contract.md` or the CLI reference, run `go test ./internal/cli/ -run Docs`.
- **Messages are laconic.** Every new line a person reads (the halt dialog, the floor message, the `--interval` refusal) is one line under about 140 characters.
- **Boundaries.**

  | Tier | What |
  | --- | --- |
  | Always | Tests before the commit; targeted test commands; `gofmt -l .` prints nothing; `npm run typecheck` in `console/` |
  | Ask first | A new dependency (none is planned); a new IAM grant (none is planned); an RTDB rules change (none is planned) |
  | Never | Put `budget resume` in reach of the console (D3500); ask for typed text in the halt dialog (D3501); edit `.github/workflows/`; re-record screenshot goldens (owner step); show the licence key back in any view (F14) |

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| The renderer cannot reach `budget kill` without the main-process dialog's Halt | ROWS (`ipc.test.ts`), I-HALT (e2e) |
| `budget resume` stays on `NEVER_REACHABLE` | ROWS (existing named test unchanged) |
| `plan status --json` without `--window` prints what it prints today | GW2b (`TestPlanStatusWithoutWindowUnchanged`) |
| `plan status --window` makes one index query per plan plus one per open PR, at any history size | GW1b, GW2b (`TestPlanStatusQueriesPerPlan`) |
| The graph lays out only the window's nodes | GW3 (`graph-window.test.ts`) |
| A floor is never null for a command a tag already carries | CF2 (`version.test.ts`, the tag table) |
| Active listings make the same number of list calls at 100 and 10,000 retained executions | AL4 (`TestActiveListingCallBudget`) |
| The console has no Cloud Run path outside `runs ls`, `watch` and `graph` | AL4 (`spawn-cloud.test.ts`) |

## Slices

1. **coordinator-floor**: useful alone, and the cheapest. CF1 fixes the tab. CF2 sets the other stale floors (which turns on `--no-merges` for the graph) and adds the guard.
2. **active-listing**: useful alone. AL1–AL4.
3. **halt-menu**: C-HALT and HM1 ship an inert menu, ROWS (shared with graph-window) the allow-list rows, HM2 the dialog, I-HALT the working halt.
4. **graph-window**: GW1a and GW1b cut the read's cost on their own. C-WINDOW, GW2a, GW2b, GW3 and I-WINDOW bring the window.
5. **edit-dialogs**: ED1 alone improves the settings dialog. ED2 and ED3 retire the last inline boxes.

## Tasks

### coordinator-floor

#### CF1: the Coordinator floor and its message
- Acceptance: `ORCHESTRATOR_MAP_CLI_FLOOR = '0.29.0'`. On 0.30.5, 0.29.0 and 1.0.0 the tab loads. On 0.28.9, 0.9.0 and 0.4.0 it refuses with one line naming the installed version, `0.29.0` and `CONSOLE_CLI_UPGRADE_COMMAND`. `NO_ORCHESTRATOR_MAP` names the same three. The stale comment above the constant is corrected (D3508, F18, F19).
- Files: `console/src/shared/version.ts`, `console/src/renderer/screens/coordinator.ts`, `console/src/source/source.ts`, `console/test/unit/version.test.ts`, `console/test/unit/coordinator.test.ts`, `console/test/unit/entry-wiring.test.ts`, `console/test/unit/bound-source.test.ts`.
- Interfaces: consumes `meetsCliFloor`. Produces the set floor.
- Tests: `version.test.ts` ("orchestratorMapSupported", now 0.30.5 against 0.4.0 and 0.9.0 per the spec, plus 0.28.9 and 0.29.0), `coordinator.test.ts` ("names the installed and needed versions and the upgrade command"). The null-floor mocks in `entry-wiring.test.ts` and `bound-source.test.ts` are flipped.
- Command: `cd console && npm run typecheck && npx vitest run test/unit/version.test.ts test/unit/coordinator.test.ts test/unit/entry-wiring.test.ts test/unit/bound-source.test.ts`
- Red step: the new `orchestratorMapSupported('0.30.5')` expectation fails while the floor is `null`.
- Depends on: none.
- Commit: `console: the Coordinator tab loads on 0.29.0 and later, and a refusal names both versions (D3508)`
- Reviewer tier: standard.

#### CF2: every shipped null floor set, and the release guard
- Acceptance: each `*_CLI_FLOOR` that is `null` while its command or flag is registered in a `v*` tag is set to the first such tag. Expected among them: `PLAN_STATUS_NO_MERGES_CLI_FLOOR`, which turns on `--no-merges` for the graph (F8). A floor whose command no tag carries stays `null`, with its comment naming the plan task that adds it. `scripts/release.sh` prints one line per floor still `null` whose command the tag being cut registers, and refuses nothing (D3509, F21).
- Files: `console/src/shared/version.ts`, `console/test/unit/version.test.ts`, `scripts/release.sh`, `scripts/release_test.go`.
- Interfaces: consumes the tag history (`git tag --contains` on the commit that registered each command, recorded in the test as a table). Produces the set floors and the release line.
- Tests: `version.test.ts` ("no floor is null for a shipped command", over the table), `TestReleaseListsNullFloors` in `scripts/release_test.go`.
- Command: `cd console && npx vitest run test/unit/version.test.ts && cd .. && go test ./scripts/ -run TestReleaseListsNullFloors -count=1`
- Red step: the table row for `PLAN_STATUS_NO_MERGES_CLI_FLOOR` fails while it is `null`.
- Depends on: CF1 (one file, `version.ts`).
- Commit: `console: floors set for every shipped command; release.sh names any still null (D3509)`
- Reviewer tier: standard.

### active-listing

#### AL1: active listings bounded by MaxRunTime
- Acceptance: `backend.ActiveSince(now)` returns `now − MaxRunTime − 1h`. `liveRuns` (`internal/cli/runs_live.go`) and `Sweeper.Sweep` (`internal/budget/sweep.go`) pass it as `Since` whenever they list `ActiveOnly` (or, for the sweep, keep only live executions) with no tighter bound. The task re-reads every use of the sweep's `execs` before bounding it (U4) (D3510, F26).
- Files: `internal/backend/backend.go`, `internal/cli/runs_live.go`, `internal/budget/sweep.go`, `internal/cli/runs_live_test.go`, `internal/budget/sweep_test.go`.
- Interfaces: produces `backend.ActiveSince`.
- Tests: `TestLiveSetListsWithinMaxRunTime`, `TestSweepListsWithinMaxRunTime`.
- Command: `go test ./internal/cli/ -run 'TestLiveSet' -count=1 && go test ./internal/budget/ -run TestSweep -count=1`
- Red step: with an execution older than 25 h in the fake, the listing still pages to it.
- Depends on: none.
- Commit: `runs ls, sweep: an active listing reads no further back than the longest run (D3510)`
- Reviewer tier: standard.

#### AL2: a stale active index entry no longer widens the window
- Acceptance: in the indexed window path, `executionsSince` ignores an entry marked active whose start is older than `backend.MaxRunTime + 1h`, and the row is still printed with its indexed status (F27).
- Files: `internal/cli/runs.go`, `internal/cli/runs_test.go`.
- Interfaces: consumes `backend.MaxRunTime` (already on `main`).
- Tests: `TestStaleActiveEntryKeepsTheListingFloor`.
- Command: `go test ./internal/cli/ -run TestStaleActiveEntryKeepsTheListingFloor -count=1`
- Red step: a 30-day-old active entry makes the listing page back 30 days.
- Depends on: none.
- Commit: `runs ls: one stale active entry no longer pulls the listing back (D3510)`
- Reviewer tier: standard.

#### AL3: the polling floor
- Acceptance: `watch --interval` below 5 s fails at once with one line naming the 5 s floor. The defaults are unchanged. The help names both defaults in one sentence (D3511, F28).
- Files: `internal/cli/watch.go`, `internal/cli/watch_test.go`.
- Tests: `TestWatchIntervalFloor`.
- Command: `go test ./internal/cli/ -run TestWatchIntervalFloor -count=1`
- Red step: `--interval 1s` is accepted.
- Depends on: none.
- Commit: `watch: --interval below 5s is refused (D3511)`
- Reviewer tier: standard.

#### AL4: the call budget
- Acceptance: with 40 active executions and N terminal ones older than a day in `gcpfake`, `runs ls --state running`, `runs ls` and `Sweeper.Sweep` each make at most `ceil(executions inside the bound / 100) + 1` list calls and no `executions.get`, and the count is identical for N = 100 and N = 10,000 (D3513). A console test pins that no spawn row reads Cloud Run outside `runs ls`, `watch` and `graph` (D3516).
- Files: `internal/cli/runs_call_budget_test.go` (new), `internal/budget/sweep_budget_test.go` (new), `console/test/unit/spawn-cloud.test.ts` (new).
- Tests: `TestActiveListingCallBudget`, `TestSweepCallBudget`, `spawn-cloud.test.ts`.
- Command: `go test ./internal/cli/ -run TestActiveListingCallBudget -count=1 && go test ./internal/budget/ -run TestSweepCallBudget -count=1 && cd console && npx vitest run test/unit/spawn-cloud.test.ts`
- Red step: run against `main` before AL1, the N = 10,000 case makes about 100 more list calls than N = 100.
- Depends on: AL1, AL2 (it measures their behaviour).
- Commit: `test: active listings cost the same at any history size (D3513, D3516)`
- Reviewer tier: standard.

### halt-menu

#### C-HALT: the halt contract
- Acceptance: `docs/console-fixes-late-nov/contract-halt.md` fixes the preload member `haltFleet(): Promise<HaltOutcome>`, the IPC operation `fleet.halt`, the outcome shape (`halted | cancelled | refused`, with the count shown and the error line), and the exact argv: `budget show --json --project <p>` for the count, `budget kill --all --reason "halted from the console" --project <p>` for the halt. `budget kill --all` is the only kill the console may reach, while `budget resume` and `budget kill --repo/--workspace` stay on `NEVER_REACHABLE`. `console/src/shared/halt.ts` holds the types and the argv as constants. The stub `console/src/main/halt-stub.ts` exports `haltFleet`, answers `cancelled` and spawns nothing (D3500).
- Files: `docs/console-fixes-late-nov/contract-halt.md` (new), `console/src/shared/halt.ts` (new), `console/src/main/halt-stub.ts` (new), `console/test/unit/halt-contract.test.ts` (new).
- Interfaces: produces the member's type, the outcome, the argv constants and the stub.
- Tests: `halt-contract.test.ts` ("the argv constants are the contract's", "the stub spawns nothing").
- Command: `cd console && npm run typecheck && npx vitest run test/unit/halt-contract.test.ts`
- Red step: the test does not compile before `shared/halt.ts` exists.
- Depends on: none.
- Commit: `console: the halt contract: one operation, two argv, a stub (D3500)`
- Reviewer tier: opus, with an independent review (`fugaro review --pr N`) before ROWS, HM1 or HM2 starts: it fixes a kill path.
#### HM1: the More menu
- Acceptance: the header's right end has a "More" button (burger glyph, `aria-haspopup="menu"`, `aria-expanded`), built on the switcher's disclosure (Escape and an outside click close it). "Halt fleet" is its only item, drawn in the danger colour and gated by `roles.can('manage-project')` as today. The old `button.console-halt` is gone. Choosing the item calls `bridge.haltFleet()` (D3514).
- Files: `console/src/renderer/entry.ts`, `console/src/renderer/theme/base.css`, `console/test/unit/entry-wiring.test.ts`, `docs/console-styling/spec.md`, `internal/cli/docs_console_styling_test.go`.
- Interfaces: consumes C-HALT's `haltFleet`.
- Tests: `entry-wiring.test.ts` ("Halt fleet is reachable only through the More menu", "the menu closes on Escape"), `go test ./internal/cli/ -run Docs`.
- Command: `cd console && npx vitest run test/unit/entry-wiring.test.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: the header still holds `button.console-halt`.
- Depends on: C-HALT (the member).
- Commit: `console: Halt fleet moves into the header's More menu (D3514)`
- Reviewer tier: standard.

#### HM2: the halt dialog
- Acceptance: `console/src/main/halt.ts` reads `budget show --json`, sums `running` across repositories and opens the confirm window in a halt phase: "Halt N running runs in <project>?", with **Halt** and **Cancel** and Cancel focused. Halt spawns the kill argv and returns `halted`. Cancel or closing the window returns `cancelled` and spawns nothing. A failed count read says the count is unknown and still offers Halt. The dialog asks for no typed text (D3501, D3502).
- Files: `console/src/main/halt.ts` (new), `console/src/main/confirm.ts`, `console/src/renderer/confirm.ts`, `console/src/preload/confirm.ts`, `console/test/unit/halt.test.ts` (new).
- Interfaces: builds to `contract-halt.md` (the argv, the outcome) as the contract's provider. Produces `haltFleet` for real.
- Tests: `halt.test.ts` ("Cancel spawns nothing", "Halt spawns exactly the kill argv", "an unknown count still offers Halt").
- Command: `cd console && npm run typecheck && npx vitest run test/unit/halt.test.ts test/unit/confirm-view.test.ts`
- Red step: `halt.test.ts` fails because `halt.ts` does not exist.
- Depends on: ED1 (one file, `renderer/confirm.ts`). It does not wait on C-HALT: a provider builds to the contract document, and I-HALT proves the two sides agree.
- Commit: `console: the halt dialog states the count and halts on one click (D3501, D3502)`
- Reviewer tier: opus (a kill path).

#### I-HALT: the halt wired in
- Acceptance: `console/src/main/halt-entry.ts` re-exports `halt.ts` in place of the stub, `halt.ts` imports its argv from `console/src/shared/halt.ts` instead of any copy of its own, `halt-stub.ts` is deleted, and an end-to-end test drives More, then Halt fleet, then Halt, and sees exactly one kill spawn, and none after Cancel.
- Files: `console/src/main/halt-entry.ts`, `console/src/main/halt.ts`, `console/src/main/halt-stub.ts` (deleted), `console/test/e2e/halt.spec.ts` (new).
- Tests: `halt.spec.ts`.
- Command: `cd console && npm run typecheck && npx playwright test test/e2e/halt.spec.ts`
- Red step: with the stub in place, the e2e sees no kill spawn.
- Depends on: C-HALT, ROWS, HM1, HM2.
- Commit: `console: the halt is wired end to end; the stub is gone`
- Reviewer tier: opus.
### graph-window

#### GW1a: a per-plan index query
- Acceptance: `runindex.Filter` gains `PlanPrefix`. `firestoreReader.List` serves it as one range query on `plan_task` (`>= "<plan>/"`, `< "<plan>/"`) with the slug, using the existing `slug_plan_task_updated_at` index or a new composite index (U1). If a new index is needed, it is Terraform that `fugaro update` applies, with a convergence test. `gcpfake`'s Firestore honours the range (D3505).
- Files: `internal/runindex/contract.go`, `internal/runindex/firestore.go`, `internal/runindex/firestore_test.go`, `internal/gcpfake/firestore.go`; conditionally the Firebase module's index file under `deploy/terraform/gcp/`.
- Interfaces: produces `Filter.PlanPrefix`.
- Tests: `TestListByPlanPrefix`, `TestPlanPrefixExcludesSiblingPlan` (`plan-a/` never matches `plan-ab/`).
- Command: `go test ./internal/runindex/ ./internal/gcpfake/ -run 'PlanPrefix' -count=1` (plus `go test -tags terraform ./internal/infra/...` if an index is added)
- Red step: `TestListByPlanPrefix` does not compile without the field.
- Depends on: none.
- Commit: `runindex: one query lists a plan's runs (D3505)`
- Reviewer tier: standard. With a Terraform change, the `### For operators` line.

#### GW1b: plan status reads per plan
- Acceptance: `planIndexRuns` makes one `PlanPrefix` query per plan in place of one per node. `planMaxArtifacts` is 512 (D3512). A hermetic test counts the index queries: one per plan plus one per distinct PR, at 10 and at 1,000 tasks per plan (D3517).
- Files: `internal/cli/plan_status.go`, `internal/cli/plan_status_index_test.go`, `internal/cli/plan_status_test.go`.
- Tests: `TestPlanStatusQueriesPerPlan`, `TestPlanStatusReadsIndexNoScan` (unchanged), the `planMaxArtifacts` pin.
- Command: `go test ./internal/cli/ -run 'TestPlanStatus' -count=1`
- Red step: `TestPlanStatusQueriesPerPlan` sees about 1,000 queries at 1,000 tasks.
- Depends on: GW1a (it calls the real query).
- Commit: `plan status: one index query per plan, and room for 512 plans (D3505, D3512)`
- Reviewer tier: standard.

#### C-WINDOW: the window contract
- Acceptance: `docs/console-fixes-late-nov/contract-window.md` fixes the `plan status --window --json` document and the `--expand <plan>[/<node>] --page <token>` read. A plan gives its open nodes, the edges between them, `done_count`, one `more` node per cut point (`{after, count, expand}`), and a `next_page` token for an expand. The states map per A3 and the cut per D3515. It also fixes the argv the console sends and the preload argument shape (`planStatus({window: true} | {expand, page})`). The consumer's TypeScript types and decoder are in `console/src/shared/planwindow.ts`. The stub is `console/test/fixtures/plan-window.json`, a hand-written document of that shape for the renderer's tests. The provider's Go types are GW2a's, written to this document: a provider does not wait on its contract, and I-WINDOW's regenerated fixture proves the two sides agree.
- Files: `docs/console-fixes-late-nov/contract-window.md` (new), `console/src/shared/planwindow.ts` (new), `console/test/unit/planwindow.test.ts` (new), `console/test/fixtures/plan-window.json` (new).
- Tests: a decode round-trip in `planwindow.test.ts` over the fixture.
- Command: `cd console && npm run typecheck && npx vitest run test/unit/planwindow.test.ts`
- Red step: the decode test does not compile before the types exist.
- Depends on: none.
- Commit: `plan: the window contract: shape, argv and a fixture (D3503, D3504, D3515)`
- Reviewer tier: standard, launched at the rigor of its strictest consumer (ROWS's allow-list change): opus.
#### GW2a: the window computed
- Acceptance: `internal/plan/window.go` declares the document's Go types exactly as `contract-window.md` names them, and `plan.Window(state, depth=3)` returns, per plan, every open node, its downstream nodes up to three hops, one `more` per cut point with the hidden count, and `done_count`. `plan.Expand(state, plan, node, page, size)` pages one plan's done or cut nodes in stable order. Pure functions, no I/O.
- Files: `internal/plan/window.go` (new), `internal/plan/window_test.go` (new).
- Tests: `TestWindowCutsAtThreeHops`, `TestWindowCountsDone`, `TestExpandPagesStable`, `TestWindowWithNoOpenNodeIsOneDoneNode`.
- Command: `go test ./internal/plan/ -run 'TestWindow|TestExpand' -count=1`
- Red step: the tests do not compile before `window.go` exists.
- Depends on: none (it is the contract's provider and builds to `contract-window.md`, not to the contract task's files).
- Commit: `plan: the window: open tasks, three steps ahead, done counted (D3503, D3515)`
- Reviewer tier: standard.

#### GW2b: plan status --window and --expand
- Acceptance: `plan status --window --json` prints the window document. `--expand` pages one plan. `--window` skips the gh merge lookups for nodes outside the window. Without `--window`, the output is byte-identical to today's for the same fixture.
- Files: `internal/cli/plan_status.go`, `internal/cli/plan_status_window_test.go` (new), `website/content/cli-reference.md`.
- Tests: `TestPlanStatusWindow`, `TestPlanStatusExpandPages`, `TestPlanStatusWithoutWindowUnchanged`, `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run 'TestPlanStatus|Docs' -count=1` (and `cd website && npm run check` for the reference)
- Red step: `--window` is an unknown flag.
- Depends on: GW1b (one file, and the per-plan read it windows); GW2a (it calls `Window` and `Expand`).
- Commit: `plan status: --window and --expand (D3504)`
- Reviewer tier: standard.

#### GW3: the graph draws the window
- Acceptance: from a window document, the renderer draws open nodes, one "N done" node per plan and one "+N more" node per cut point. Expanding either asks for the next page through the contract's preload shape and adds the page's nodes without redrawing the rest. ELK lays out only the drawn nodes, and the structure hash covers the expansion state. The existing release chips keep working for full documents.
- Files: `console/src/renderer/graph/model.ts`, `console/src/renderer/screens/graph.ts`, `console/src/renderer/graph/layout.ts`, `console/test/unit/graph-model.test.ts`, `console/test/unit/graph-window.test.ts` (new).
- Interfaces: consumes C-WINDOW's types and fixture.
- Tests: `graph-window.test.ts` ("lays out only the window", "N done expands one page", "+N more expands in place").
- Command: `cd console && npm run typecheck && npx vitest run test/unit/graph-model.test.ts test/unit/graph-window.test.ts`
- Red step: the layout receives every node of the fixture.
- Depends on: C-WINDOW (the shape; the edge to GW2b is broken).
- Commit: `console: the graph draws open work, N done and +N more (D3503, D3515)`
- Reviewer tier: standard.

#### ROWS: the allow-list rows for the halt and the window
- Acceptance: `fleet.halt` joins `CONSOLE_OPERATIONS`, handled by `console/src/main/halt-entry.ts` (new), which re-exports the stub. The spawn table gains C-HALT's two argv, and `budget kill --all` leaves `NEVER_REACHABLE` while `budget resume` and the other kill scopes stay on it. `plan.status` and the spawn table accept exactly C-WINDOW's `--window` and `--expand <plan>[/<node>] --page <token>` argv, with the plan and node checked against the plan-task shape and the token against a fixed pattern. The preload carries both members' shapes, and the §5.1 table gets its rows (D3500, D3504).
- Files: `console/src/main/ipc.ts`, `console/src/main/spawn.ts`, `console/src/preload/index.ts`, `console/src/main/halt-entry.ts` (new), `console/test/unit/ipc.test.ts`, `console/test/unit/spawn.test.ts`, `docs/desktop-console/spec.md`.
- Interfaces: consumes C-HALT's argv constants and C-WINDOW's argv. Produces the reachable operations.
- Tests: `ipc.test.ts` ("fleet.halt is the only kill in reach", "budget resume is never reachable", unchanged), `spawn.test.ts` ("--expand refuses a plan word outside the plan-task shape"), `go test ./internal/cli/ -run Docs`.
- Command: `cd console && npm run typecheck && npx vitest run test/unit/ipc.test.ts test/unit/spawn.test.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: the new `ipc.test.ts` case fails because `fleet.halt` is not in `CONSOLE_OPERATIONS`.
- Depends on: C-HALT (the argv); C-WINDOW (the argv).
- Commit: `console: the halt and the plan window join the allow-lists (D3500, D3504)`
- Reviewer tier: opus, with an independent review (an allow-list change and a kill path).
#### I-WINDOW: the window wired in
- Acceptance: `canvasRead` (`console/src/renderer/entry.ts`) sends `{window: true}` when `PLAN_STATUS_WINDOW_CLI_FLOOR` is met, and `{all: true}` otherwise. The floor is `null` until the release that ships `--window`, which CF2's `release.sh` line names. The hand-written fixture is replaced by one generated from `plan status --window` over a test plan, so the renderer's tests follow the real shape. `console/docs/json-contract.md` describes the document, and an end-to-end test runs `plan status --window` against a fixture of 1,000 tasks with 10 open and checks the console draws only the window.
- Files: `console/src/renderer/entry.ts`, `console/src/shared/version.ts`, `console/test/fixtures/plan-window.json`, `console/docs/json-contract.md`, `console/test/e2e/graph-window.spec.ts` (new).
- Tests: `graph-window.spec.ts`, `version.test.ts` (the new floor's null pin), `go test ./internal/cli/ -run Docs`.
- Command: `cd console && npm run typecheck && npx playwright test test/e2e/graph-window.spec.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: the console still sends `--all`.
- Depends on: C-WINDOW, GW2b, GW3, ROWS; CF2 (one file, `version.ts`).
- Commit: `console: the graph reads the window; the fixture is the real shape`
- Reviewer tier: standard.

### edit-dialogs

#### ED1: the dialog layout
- Acceptance: the confirm window's entry phase lays its fields out as a two-column grid: labels right-aligned in a fixed column, controls aligned, widths per control type (number 10ch, select up to 32ch, text up to 48ch), a help line under each field, and the validation error under its own field with `aria-describedby`. It is a field engine that ED2 and ED3 reuse: text, secret (never echoed back), number, select, checkbox (D3507, F16).
- Files: `console/src/renderer/confirm.ts`, `console/src/renderer/theme/screens.css`, `console/test/unit/confirm-view.test.ts`.
- Tests: `confirm-view.test.ts` ("the error sits under its own field", "a secret field never draws its value").
- Command: `cd console && npm run typecheck && npx vitest run test/unit/confirm-view.test.ts`
- Red step: the error is still a `<strong>` beside the control.
- Depends on: none.
- Commit: `console: the edit dialog gets a label column, widths, help lines and errors by their field (D3507)`
- Reviewer tier: standard.
- Owner-run: re-record the confirm-window goldens on the owner's Mac: `cd console && npx playwright test test/e2e/projects.spec.ts --update-snapshots`.

#### ED2: the licence key behind Edit
- Acceptance: the Project tab's licence section shows the licence's state (holder and expiry as `licence-store` reports them, never the key) and an **Edit** button. Edit opens the confirm window with one secret field. OK verifies and keeps the key through the existing `licence.save` path, and the verdict line appears under the field. No `<input>` remains in `licence.ts` (D3506, F14).
- Files: `console/src/renderer/screens/licence.ts`, `console/src/main/confirm.ts`, `console/src/main/ipc.ts`, `console/src/preload/index.ts`, `console/test/unit/licence-screen.test.ts`, `docs/desktop-console/spec.md`.
- Tests: `licence-screen.test.ts` ("draws no box to type a key into", "a refused key leaves the dialog open with the reason under the field").
- Command: `cd console && npm run typecheck && npx vitest run test/unit/licence-screen.test.ts test/unit/ipc.test.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: `licence-screen.test.ts` finds the inline box.
- Depends on: ED1 (the field engine); HM2 (one file, `main/confirm.ts`); ROWS (one file each: `ipc.ts`, the preload, the spec).
- Commit: `console: the licence key is edited in the dialog, never inline (D3506)`
- Reviewer tier: opus (a credential: the licence key).

#### ED3: model and image add behind a dialog
- Acceptance: the Manage tab's model and image add controls open the confirm window with their fields (`MODELS_ADD_FIELDS`, `IMAGE_ADD_FIELDS`) in ED1's layout. OK runs the existing dry run, and the diff follows in the same window. `writeControl` no longer swaps an inline form in (D3506, F15).
- Files: `console/src/renderer/manage/shell.ts`, `console/src/main/confirm.ts`, `console/src/main/ipc.ts`, `console/test/unit/manage-shell.test.ts`, `docs/desktop-console/spec.md`.
- Tests: `manage-shell.test.ts` ("add opens the dialog and draws no inline form").
- Command: `cd console && npm run typecheck && npx vitest run test/unit/manage-shell.test.ts && cd .. && go test ./internal/cli/ -run Docs -count=1`
- Red step: pressing add still swaps in an inline form.
- Depends on: ED2 (one file each: `main/confirm.ts`, `ipc.ts`, the spec).
- Commit: `console: model and image add open the dialog (D3506)`
- Reviewer tier: opus (an allow-list change).

## Parallel execution

### Levels

| Level | Tasks |
| --- | --- |
| 0 | C-HALT, C-WINDOW, GW1a, GW2a, ED1, CF1, AL1, AL2, AL3 |
| 1 | ROWS, HM1, HM2, GW1b, GW3, CF2, AL4 |
| 2 | I-HALT, GW2b, ED2 |
| 3 | I-WINDOW, ED3 |

**Critical path** (as `fugaro plan graph` reports it): C-HALT → ROWS → ED2 → ED3, four levels, with C-HALT the bottleneck. GW1a → GW1b → GW2b → I-WINDOW is as long. Most of the edit-dialog chain is one-file edges (`ipc.ts`, `main/confirm.ts`).

### Edges broken and kept

Broken by a contract:

- HM1 needs HM2: broken by **C-HALT**. The menu needs the preload member, not the dialog. Re-joined in I-HALT.
- ROWS needs HM2: broken by **C-HALT**. The allow-list needs the argv, not the dialog. Re-joined in I-HALT.
- GW3 needs GW2b: broken by **C-WINDOW**. The renderer needs the document's shape, not the CLI. Re-joined in I-WINDOW.
- ROWS needs GW2b: broken by **C-WINDOW**. The allow-list needs the argv, not the flags' code. Re-joined in I-WINDOW.

Kept:

- GW1b needs GW1a: behaviour (it calls the real query).
- GW2b needs GW1b, GW2a: one file plus behaviour (it windows the per-plan read with the real `Window`).
- Providers (HM2, GW2a) do not wait on their contracts: they build to the contract document, and the integration task proves both sides agree.
- AL4 needs AL1, AL2: behaviour (it measures them).
- ED2 needs ED1: behaviour (the field engine).
- CF2 needs CF1; HM2 needs ED1; ED2 needs HM2 and ROWS; ED3 needs ED2; I-WINDOW needs CF2: one file each (see the table). A one-file edge could be broken only by splitting the file, which these tasks do not warrant.

**Gain** (as the read reports it): 4 edges broken, 11 kept, 6 tasks added (two contracts, two integrations, two anticipated change requests). The longest path goes from 6 tasks (weight 11) to 4 tasks (weight 8).

### Shared files

| File | Writers, by level |
| --- | --- |
| `console/src/shared/version.ts` | CF1 (0), CF2 (1), I-WINDOW (3) |
| `console/test/unit/version.test.ts` | CF1 (0), CF2 (1) |
| `console/test/unit/entry-wiring.test.ts` | CF1 (0), HM1 (1) |
| `console/src/renderer/entry.ts` | HM1 (1), I-WINDOW (3) |
| `console/src/main/spawn.ts` | ROWS (1) |
| `console/src/main/ipc.ts` | ROWS (1), ED2 (2), ED3 (3) |
| `console/src/preload/index.ts` | ROWS (1), ED2 (2) |
| `docs/desktop-console/spec.md` | ROWS (1), ED2 (2), ED3 (3) |
| `console/test/unit/ipc.test.ts` | ROWS (1) (run, not written, by ED2) |
| `console/test/unit/spawn.test.ts` | ROWS (1) |
| `console/src/renderer/confirm.ts` | ED1 (0), HM2 (1) |
| `console/src/main/confirm.ts` | HM2 (1), ED2 (2), ED3 (3) |
| `console/src/main/halt-entry.ts` | ROWS (1), I-HALT (2) |
| `console/src/main/halt-stub.ts` | C-HALT (0), I-HALT (2, deletes) |
| `internal/cli/plan_status.go` | GW1b (1), GW2b (2) |
| `console/test/fixtures/plan-window.json` | C-WINDOW (0), I-WINDOW (3, regenerates) |

No level holds two writers of one file. A contract's files are written only by the contract and its integration task.

### Contract changes anticipated

- **R-window-fields** (C-WINDOW, raised by GW3 if the renderer needs a per-node field to place a `more` node). It would reach GW2a, GW2b, GW3 and ROWS.
- **R-halt-count** (C-HALT, raised by HM2 if `budget show --json` cannot be read without a repository). It would reach HM2 and ROWS.

## The estimate

`fugaro plan graph --plan docs/console-fixes-late-nov/implementation-plan.md`, run with the installed CLI 0.30.4, printed the graph as JSON with its gain, levels and critical path, and **no estimate line**. That CLI does not print one, so there is no figure to quote. Any estimate would be informational and reserve no budget.

## Checks the plan takes

- **Check 970** (owner-run, after the CLI and console releases that carry I-WINDOW): on project `fugaro`, `time fugaro plan status --window --json >/dev/null` five times. The median is under 1 s. Then open the console's Graph tab cold, where the canvas paints in under 1 s. Settles U1 too.
- **Check 971** (owner-run, after the console release that carries I-HALT): with no run in flight, open More, then Halt fleet. The dialog states 0 runs. Cancel, and `fugaro budget show` reports nothing killed. The kill itself is pinned hermetically by I-HALT.

Checks 972–979 are reserved.

## After-deploy steps

- GW1a, only if it adds a Firestore index: its `### For operators` line is "run `fugaro update`", which applies the index.
- CF2, I-WINDOW: at the CLI release that ships `--window`, set `PLAN_STATUS_WINDOW_CLI_FLOOR` in the console in the same sweep, as `release.sh` will list it.

## Considered and declined

- Gating the Coordinator tab on the project's required-version stamp (D3508, D3265).
- A Cloud Run server-side filter: none exists in the client (F25). D3510 bounds the listing instead.
- A typed confirmation for the halt (F5, D3501).
- Windowing the plain `plan status --json` (the D3504 amendment).
- A Claude Design pass as a task (O1).
