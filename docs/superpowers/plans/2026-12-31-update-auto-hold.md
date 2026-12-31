# Automatic Hold During `fugaro update` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `fugaro update` puts new runs on hold while its stages apply, and lifts that hold when they end.

**Architecture:** Two conditional writes join `internal/budget/hold.go`: set unless a hold stands, and lift only the hold given. `internal/cli/update_hold.go` calls them on each side of `runStages` in `converge`. Enforcement and display already exist and do not change.

**Tech Stack:** Go. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-30-hold-new-runs-design.md`, "The hold `fugaro update` sets"

## Global Constraints

- Reason is exactly `fugaro update`; the end is one hour after the set.
- The hold never fails, delays or prompts in an update; every failure is one warning of at most 140 characters.
- A run in progress never reads a hold: nothing under `internal/runner` or `internal/gateway` changes.
- Only the `update` door sets it; `setup`, `--plan-only` and `--print-vars` do not.
- Run named tests only, never the whole `internal/cli` package.

## Review Focus

1. Ctrl-C during a stage: the command's context is cancelled, and the hold must still be lifted (Task 2).
2. A person replaces the hold while the update runs: theirs stays (Tasks 1 and 2).
3. A rerun after a killed update: it takes the old hold over and lifts it (Tasks 1 and 2).
4. A caller who may not write the node: the update warns and converges (Task 2).
5. `--json`: the count of paused runs is read lazily there, so it must be read before the hold is set, or the update blames its own hold (Task 2).

---

### Task 1: Conditional set and lift

**Files:**
- Modify: `internal/budget/hold.go`
- Test: `internal/budget/hold_test.go`

**Interfaces:**
- Consumes: `writeHold`, `Hold.InForce`
- Produces:
  - `func SetHoldUnlessHeld(ctx context.Context, db KillDB, path string, h Hold, now time.Time) (set bool, err error)`
  - `func LiftOwnHold(ctx context.Context, db KillDB, path string, own Hold, now time.Time) (lifted bool, err error)`

- [ ] **Step 1: Write the failing tests**, on the fake database `hold_test.go` already uses:
  - `TestSetHoldUnlessHeld`: an absent node, a lifted one and an ended one are written (`set == true`); one in force with reason `"db move"` and an undecodable one are left as they were (`set == false`); one in force with the same `Reason` as `h` is replaced (`set == true`).
  - `TestLiftOwnHold`: the node equal to `own` becomes `on: false` with `own.By` and `at == now`; a node with another `At`, `By` or `Reason` is unchanged and `lifted == false`.
- [ ] **Step 2:** `go test ./internal/budget/ -run 'TestSetHoldUnlessHeld|TestLiftOwnHold' -count=1`. Expected: build failure, both undefined.
- [ ] **Step 3: Implement both** through `writeHold`, so the check and the write share one ETag. `LiftOwnHold` compares the whole struct (`cur == own`).
- [ ] **Step 4:** Run step 2's command. Expected: PASS.
- [ ] **Step 5: Commit** `budget: set a hold unless one stands, and lift only your own`

### Task 2: The update sets and lifts it

**Files:**
- Create: `internal/cli/update_hold.go`
- Modify: `internal/cli/init_stages.go` (`converge`, around `e.r.runStages(ctx, stages, opts)`), `internal/cli/repo_notices.go` (`adviseHold`'s comment)
- Test: `internal/cli/update_hold_test.go`, `internal/cli/update_in_flight_test.go`, `internal/cli/update_noop_e2e_test.go`

**Interfaces:**
- Consumes: Task 1's two functions; `newBudgetClient`, `requireOwnBudgetDB`, `budget.ReadGlobalHold`, `budgetNow`, `e.readRunsInFlight`, `e.r.warn`
- Produces: `func (e *initEngine) holdNewRuns(ctx context.Context) (lift func())`. `lift` is never nil and does nothing when no hold was set.

- [ ] **Step 1: Write the failing tests** in `update_hold_test.go`, on the rig `TestUpdateServiceHeldNamesTheHold` uses:
  - `TestUpdateHoldsNewRunsWhileItApplies`: a stage observes `config/hold/global` with `on == true`, `reason == "fugaro update"`, `until == at + 3600000`; after the command `on == false`. Repeat with a stage that fails, and with the command's context cancelled inside a stage.
  - `TestUpdateLeavesAPersonsHold`: a hold with reason `"db move"` is identical before and after; one written by a stage midway is also still there after.
  - `TestUpdateTakesOverADeadUpdatesHold`: a hold in force with reason `"fugaro update"` ends `on == false`.
  - `TestUpdateGoesOnWithoutAHold`: the hold's PUT is refused; the update succeeds and prints one warning of at most 140 characters starting `new runs are not on hold during this update: `.
  - `TestUpdatePlanOnlySetsNoHold`: `--plan-only` leaves `config/hold` absent.
  - `TestUpdateJSONDoesNotBlameItsOwnHold`: `--json` with one due paused run says nothing of `paused runs cannot resume while new runs are on hold`.
- [ ] **Step 2:** `go test ./internal/cli/ -run 'TestUpdateHoldsNewRuns|TestUpdateLeavesAPersonsHold|TestUpdateTakesOver|TestUpdateGoesOnWithoutAHold|TestUpdatePlanOnlySetsNoHold|TestUpdateJSONDoesNotBlame' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement `holdNewRuns`.** In order: return a no-op for another door, `planOnly`, `printVars` or no budget database; call `e.readRunsInFlight`; `requireOwnBudgetDB`; `ReadGlobalHold`, which leaves an unreadable value above the node alone; `SetHoldUnlessHeld`. On success print `new runs are on hold while this update applies; runs in progress finish`. `lift` uses `context.WithoutCancel(ctx)` with a 15-second timeout; its failure warns `the hold on new runs was not lifted: fugaro project hold --lift`.
- [ ] **Step 4: Call it** immediately before `runStages`, and `lift()` immediately after `settleEarlyBuilds`, ahead of the tail steps, so `adviseHold` never sees this update's hold. Correct `adviseHold`'s comment, which says an update never sets one.
- [ ] **Step 5:** Run step 2's command. Expected: PASS.
- [ ] **Step 6: Extend the two pinned tests.** `TestUpdateLeavesARunInFlightRunning`: the run's writes land while the hold stands. `TestUpdateTwiceSecondTouchesNothing`: allow writes to `config/hold/global` and nothing else new. Run both. Expected: PASS.
- [ ] **Step 7: Commit** `update: hold new runs while it applies`

### Task 3: Documentation

**Files:**
- Modify: `docs/design/update-in-flight.md` (a row after the update lease's; that row's "the only one a run that finds nothing to do makes" now has the hold beside it), `docs/how-to/budgets.md` ("Before an upgrade")

- [ ] **Step 1: Add the row:** the hold's set, lift and one-hour end; exposure none, because no running run reads it; a due resume waits for the lift; "Safe"; the functions and tests of Tasks 1 and 2.
- [ ] **Step 2: Change the how-to** to say `fugaro update` holds new runs itself, and that a hold of your own is for maintenance that goes on after it, such as `fugaro.yaml` edits.
- [ ] **Step 3:** `go test ./internal/cli/ -run Docs -count=1`, `go vet ./internal/budget/ ./internal/cli/`, `gofmt -l internal`. Expected: PASS, and gofmt prints nothing.
- [ ] **Step 4: Commit** `docs: fugaro update holds new runs while it applies`
