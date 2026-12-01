// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt's contract (console-fixes-late-nov plan, task C-HALT; the
// document that goes with this module is
// `docs/console-fixes-late-nov/contract-halt.md`, and the decisions behind it
// are D3530 and D3532).
//
// **Why a contract and not a consumer.** Four tasks build the halt and each one
// could otherwise invent its own spelling of a name or a field: RH adds the
// operation to the allow-list, HM1 draws the More menu that calls it, HM2 writes
// the dialog, and I-HALT wires the two together. What they must agree on is the
// wire -- the member the renderer calls, the argv main runs, and the shape of
// the answer -- so it is frozen here first, exactly as `src/shared/new-ops.ts`
// is for the operations and `src/shared/settingsentry.ts` is for the entry form.
// Nothing here reads a window, a file or a clock.
//
// **The halt is one operation and one new argv.** Today's console writes are
// refused by design, so the halt button does nothing (reconciliation F1); making
// it real is `budget kill --all` reached from the main process behind the console
// its own confirmation window (D3530, D3531). The count the dialog states comes
// from a read the surface already grants -- `budget.show`'s own argv with `--all`
// -- so the halt adds exactly one argv to the allow-list, and that argv is here
// rather than in `src/main/spawn.ts` because the tasks that build the halt and
// the tasks that grant it are different tasks.
//
// **The module is in `src/shared/` and not beside the view.** The renderer is
// sandboxed and imports nothing from `src/main/`, so the member the preload
// exposes and the outcome the renderer reads are types both halves must name;
// the factory and its seams are here for the same reason, so the stub that
// stood behind `src/main/halt-entry.ts` while the halt was being granted and the
// real factory (`src/main/halt.ts`) are two implementations of one declared
// shape.

/** FLEET_HALT_OPERATION is the operation's name in `CONSOLE_OPERATIONS`
 * (`console/src/main/ipc.ts`) and the operation's name in the contract. */
export const FLEET_HALT_OPERATION = 'fleet.halt'

/** FLEET_HALT_METHOD is the bridge member the renderer calls: `ipc.ts`'s
 * `method` field and the preload's bridge property, one spelling for one
 * operation. It takes **no argument** -- the project is main's own read of the
 * active installation, never a renderer's to choose (design section 3.4 rule 3),
 * so there is no payload for a renderer to get wrong. */
export const FLEET_HALT_METHOD = 'haltFleet'

/** HALT_REASON is why the kill switch is set, recorded and shown by
 * `budget show` and `watch`. It is a word of the argv below, passed as one
 * argument and never as shell text (nothing the console runs goes through a
 * shell). */
export const HALT_REASON = 'halted from the console'

/** HALT_COUNT_ARGV is how the dialog's count is read: the whole project's runs
 * in flight, from the top-level `running` array of `budget show --all --json`.
 * `--all` is load-bearing -- without it the read covers only the project
 * config's repositories, while `budget kill --all` halts every repository the
 * database knows (reconciliation F2) -- and the read is the existing
 * `budget.show` row's argv, so it needs no row of its own. */
export const HALT_COUNT_ARGV: readonly string[] = Object.freeze(['budget', 'show', '--all', '--json'])

/** HALT_KILL_ARGV is the halt itself, and the **one new argv** the allow-list
 * gains. `--all` is the whole project (A1: "fleet" is every run of the
 * installation's project, not one repository), and `--reason` is the sentence an
 * operator reading `budget show` afterwards sees. */
export const HALT_KILL_ARGV: readonly string[] = Object.freeze([
  'budget',
  'kill',
  '--all',
  '--reason',
  HALT_REASON,
])

/** HaltOutcomeKind is what became of one halt. `halted` is the kill switch set;
 * `cancelled` is the window closed or Cancel, which spawns nothing; `refused` is
 * a halt that did not happen (the reduced mode, or a kill the CLI refused);
 * `busy` is a second call while a dialog is already open, which opens no second
 * window. */
export type HaltOutcomeKind = 'halted' | 'cancelled' | 'refused' | 'busy'

/** HALT_OUTCOME_KINDS is the whole list, in the order the tests walk it. It is
 * the closed set a later task may not widen by spelling a kind of its own. */
export const HALT_OUTCOME_KINDS: readonly HaltOutcomeKind[] = Object.freeze([
  'halted',
  'cancelled',
  'refused',
  'busy',
])

/**
 * HaltOutcome is what the renderer is answered with, in one shape rather than a
 * union, because every kind shares the two facts the menu's one line needs.
 *
 * `count` is the number the dialog showed, or `null` when no count was read (a
 * failed `budget show`, or a `busy` call that opened no window). `error` is the
 * one line a `refused` halt is refused with, and it is `null` on the other three:
 * a halt that happened, one the operator cancelled, and one that was not asked
 * twice carry nothing to explain. Both are the console's own words or the CLI's
 * own sentence, never a figure the renderer computed.
 */
export interface HaltOutcome {
  readonly kind: HaltOutcomeKind
  readonly count: number | null
  readonly error: string | null
}

/** HaltRun is one argv's own result: its exit status and both streams.
 * `budget show --all --json` prints its document on stdout; the kill prints one
 * sentence and exits 0. */
export interface HaltRun {
  readonly code: number | null
  readonly stdout: string
  readonly stderr: string
}

/** HaltSpawner runs one argv of this contract's and waits for it. It takes the
 * argv as words, exactly as `HALT_COUNT_ARGV` and `HALT_KILL_ARGV` spell them,
 * so the seam carries no plan and no flag a caller could add. */
export type HaltSpawner = (argv: readonly string[]) => Promise<HaltRun>

/** HaltQuestion is what the confirm window's halt phase is shown before the
 * operator answers: the project the halt lands in and the count as of when the
 * dialog opened, or `null` when the count could not be read -- in which case the
 * dialog says the count is unknown and still offers Halt (D3532). */
export interface HaltQuestion {
  readonly project: string
  readonly count: number | null
}

/** HaltConfirmer opens that phase and answers whether the operator chose Halt.
 * `false` is Cancel, the window closed, and every other way of not choosing --
 * the same answer, and never an error. It is the main-process confirm window's
 * own gate that decides whose answer counts (HM2), so this seam only has to
 * carry the question and the boolean. */
export type HaltConfirmer = (question: HaltQuestion) => Promise<boolean>

/** HaltDeps is what the factory is built from, and it is the whole of what
 * wiring the real side changes: the handler stays `createHaltFleet(deps)` whether
 * `spawn` and `openConfirm` are the stub's or the real ones (I-HALT). `project`
 * is the active installation main resolved itself, never a renderer's payload. */
export interface HaltDeps {
  readonly spawn: HaltSpawner
  readonly openConfirm: HaltConfirmer
  readonly project: string
}

/** HaltFleet is the operation's handler: no argument, and the outcome. One
 * spelling for the stub, the real factory and the handler map. */
export type HaltFleet = () => Promise<HaltOutcome>
