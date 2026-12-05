// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt's main-process factory (console-fixes-late-nov plan, HM2; the
// contract is `docs/console-fixes-late-nov/contract-halt.md` and the decisions
// are D3530, D3531 and D3532).
//
// **What this module is.** The real `createHaltFleet`: it reads the count with
// `budget show --all --json`, opens the confirmation window's halt phase on that
// count, and -- only if the operator chose Halt -- spawns the one kill argv the
// allow-list grants. A halt that ran then hands its outcome to the window's
// **outcome phase** (`showOutcome`), so a halt asked for from the native menu --
// which draws no line of its own (D3701) -- still states what became of it. It is
// what `halt-entry.ts` re-exports, so the handler `index.ts` builds is this
// factory whatever stands behind the seam.
//
// **The count is read before the question, and it may fail.** The number the
// dialog states is the length of the read's **top-level `running` array** (F2:
// `--all` is load-bearing, because `budget kill --all` halts every repository
// the database knows while a read without it covers only the project config's
// ones). A read that fails is **not** a refusal (D3532): the question goes to the
// window with `count: null`, the window says the count is unknown, and Halt is
// still offered -- an operator whose CLI cannot answer the read must still be
// able to stop the fleet.
//
// **The kill is one argv, and only a yes reaches it.** Nothing here builds a
// command line: both argv are the contract's constants
// (`HALT_COUNT_ARGV`, `HALT_KILL_ARGV`), the seam takes them as words, and the
// reason travels as one argument rather than as shell text. A kill that fails is
// a `refused` outcome carrying one line -- the CLI's own where it printed one,
// this module's where it did not -- and never a thrown error the renderer would
// read as a broken bridge.
//
// **Two calls are one dialog.** A second `haltFleet` that arrives while the
// window is open answers `busy` and opens nothing: the window is modal, but the
// menu item can be clicked twice, and a second window over the first would be two
// questions with one kill behind them.
//
// **The reduced mode is not this module's gate.** HM1 withholds the menu item
// where `hidesView('kill')` holds and the surface refuses `fleet.halt` before any
// dialog opens (RH), so this factory is never asked there -- and it adds no gate
// of its own, because a second gate is one more place the halt can be dropped
// without a sentence.
//
// **The answer is the window's own.** This module never looks at a sender: the
// confirmation window's gate decides whose answer counts (`entryFor` in
// `confirm.ts`, by `webContents` identity and `mainFrame`), so an answer from the
// dashboard, another window or a subframe reaches no `decide` here.

import { HALT_COUNT_ARGV, HALT_KILL_ARGV } from '../shared/halt'
import type {
  HaltConfirmer,
  HaltDeps,
  HaltFleet,
  HaltOutcome,
  HaltOutcomeView,
  HaltRun,
  HaltSpawner,
} from '../shared/halt'
import type { LaunchConfirmer } from './launch'
import { cliSentence } from './spawn'

/** HALT_CONFIRM_PREFIX is the halt window's own identity, and `haltConfirmID` is
 * the whole of it. It lives here rather than in `confirm.ts` for the reason
 * `settingsConfirmID` lives beside its flow: this module is what opens the
 * window, and the window's module is what must be able to name one. A `halt:`
 * project can collide with neither a launch's identity (a run id) nor a settings
 * edit's (`settings:`), so the one map of open windows holds every question and a
 * close reaches the right one. */
export const HALT_CONFIRM_PREFIX = 'halt:'

/** haltConfirmID is the identity of the window one project's halt opens. */
export function haltConfirmID(project: string): string {
  return HALT_CONFIRM_PREFIX + project
}

/** HALT_NO_STATUS is what a kill is refused with when it exited without a word:
 * the CLI printed nothing on either stream, or ended on a signal, so there is no
 * sentence of its own to draw and this is the console's. */
export const HALT_NO_STATUS = 'the halt did not run: the CLI exited without a reason'

/** HALT_UNREACHABLE is what a kill that could not be spawned at all is refused
 * with -- the binary gone, the child refused by the OS. It is the console's own
 * line, and it says the one thing the operator needs: nothing was halted. */
export const HALT_UNREACHABLE = 'the halt did not run: the CLI could not be started'

/** HALT_LINE_MAX is the bound one refusal sentence is drawn under: a CLI that
 * printed a stack trace is a CLI whose first line is a sentence, and the window
 * draws one line rather than a scroll of them. */
export const HALT_LINE_MAX = 200

/** readCount answers how many runs `budget show --all --json` reports in flight,
 * or `null` when the read failed: a non-zero exit, output that is not the
 * document, a document with no top-level `running` array, or a child that could
 * not be spawned. Every one of those is the same fact to the dialog -- the count
 * is unknown -- and none of them is a reason to withhold the halt (D3532). */
async function readCount(spawn: HaltSpawner): Promise<number | null> {
  let run: HaltRun
  try {
    run = await spawn(HALT_COUNT_ARGV)
  } catch {
    return null
  }
  if (run.code !== 0) return null
  let document: unknown
  try {
    document = JSON.parse(run.stdout) as unknown
  } catch {
    return null
  }
  if (document === null || typeof document !== 'object' || Array.isArray(document)) return null
  const running = (document as { readonly running?: unknown }).running
  return Array.isArray(running) ? running.length : null
}

/** refusalLine is the sentence a refused halt is drawn with: the CLI's own
 * (`cliSentence`, which the CLI's `fugaro: ` prefix is stripped from -- the same
 * reader every other refused read uses), cut to its **first line** and bounded,
 * because the menu draws one line and a CLI that panicked left a stack behind it.
 * `fallback` is the console's own line for a child that said nothing at all. */
function refusalLine(stderr: string, fallback: string): string {
  const sentence = cliSentence(stderr)
  if (sentence === null) return fallback
  const line = (sentence.split('\n')[0] ?? '').trim()
  if (line === '') return fallback
  return line.length > HALT_LINE_MAX ? line.slice(0, HALT_LINE_MAX) : line
}

/** haltConfirmer is the confirmation window's halt phase as the factory's own
 * seam: it opens the window on the question's two facts and answers whether Halt
 * was chosen. `false` is Cancel, the window closed and every other way of not
 * choosing -- the seam's own contract -- and the frozen view it opens with is
 * built here, so the window and the count can disagree about nothing. It is what
 * `index.ts` passes for `HaltDeps.openConfirm` (I-HALT). */
export function haltConfirmer(confirmer: LaunchConfirmer): HaltConfirmer {
  return (question) =>
    new Promise<boolean>((resolve) => {
      confirmer.open(
        Object.freeze({ kind: 'halt', project: question.project, count: question.count }),
        (yes) => {
          resolve(yes)
        },
      )
    })
}

/** haltOutcomeView is the outcome phase's frozen subject: the installation the
 * halt landed in and the outcome itself. It is built here, beside the halt's own
 * question, for `haltConfirmer`'s reason -- the two facts are the halt's, and the
 * window draws what it is handed rather than computing a line of its own. */
export function haltOutcomeView(project: string, outcome: HaltOutcome): HaltOutcomeView {
  return Object.freeze({
    kind: 'halt-outcome',
    project,
    outcome: Object.freeze({ ...outcome }),
  })
}

/**
 * createHaltFleet builds the halt.
 *
 * The order is the whole of it: count, ask, and only then kill. The count is read
 * even when it will fail, because the window's sentence carries it; the window is
 * opened whatever the count said; and the kill argv is spawned on a yes alone.
 * `asking` is what makes a second call while the window is open a `busy` answer
 * rather than a second window, and it is cleared on every way out -- a yes, a
 * Cancel, a refusal and a child that threw.
 */
export function createHaltFleet(deps: HaltDeps): HaltFleet {
  let asking = false
  /** reported hands a terminal outcome to the operator's window and answers it:
   * the outcome phase is opened for the two a person must be told about -- a halt
   * that happened and a kill the CLI refused -- and a cancel or a `busy` answer
   * never reaches here, because the operator made the first and the second opened
   * no window at all. */
  const reported = (outcome: HaltOutcome): HaltOutcome => {
    deps.showOutcome(outcome)
    return outcome
  }
  return async (): Promise<HaltOutcome> => {
    if (asking) return { kind: 'busy', count: null, error: null }
    asking = true
    try {
      const count = await readCount(deps.spawn)
      if (!(await deps.openConfirm({ project: deps.project, count }))) {
        return { kind: 'cancelled', count, error: null }
      }
      let run: HaltRun
      try {
        run = await deps.spawn(HALT_KILL_ARGV)
      } catch {
        return reported({ kind: 'refused', count, error: HALT_UNREACHABLE })
      }
      if (run.code === 0) return reported({ kind: 'halted', count, error: null })
      return reported({ kind: 'refused', count, error: refusalLine(run.stderr, HALT_NO_STATUS) })
    } finally {
      asking = false
    }
  }
}
