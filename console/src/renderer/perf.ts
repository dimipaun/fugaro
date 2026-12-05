// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The renderer's stage timer (console-fixes-dec plan, task C-PERF; the contract
// `src/shared/perf.ts` and `docs/console-fixes-dec/contract-perf.md`, and the
// decision behind it is D3715).
//
// **One load, one timer.** A screen that draws itself calls `stageTimer(screen)`
// once, records each stage as it finishes (`stage(name, milliseconds)`), and
// calls `finish(nodes)` when the load is done. The timer writes the record to
// DevTools and, when the preload bridge carries `PERF_LOG_METHOD`, hands the
// same record to the main process, which is what writes the rotated log file
// (GF7). A build whose preload has no such member -- an older one -- still gets
// the DevTools line and sends nothing: the missing member is not an error, it is
// a build that predates the log.
//
// **The bridge is read structurally and at the moment of the send.** The
// renderer is sandboxed and the screens do not receive the bridge, so the timer
// reaches `globalThis.fugaro` the way `confirm.ts` and `installations.ts` reach
// their own surfaces: an object that may be absent, and a member that may be a
// function or not. Nothing here throws for either -- a load never fails because
// a timing could not be reported.

import { PERF_LOG_METHOD, isPerfRecord } from '../shared/perf'
import type { PerfRecord, PerfScreen, PerfStage } from '../shared/perf'

/** PERF_DEVTOOLS_LABEL opens the DevTools line, so the console's own timings are
 * easy to find among everything else the renderer prints. */
const PERF_DEVTOOLS_LABEL = '[fugaro perf]'

/** StageTimer is what one load reports through: its stages as they finish, and
 * the node count when it is done. */
export interface StageTimer {
  /** stage records one stage's duration, rounded to whole milliseconds, which is
   * the unit the contract's record carries. */
  stage(name: PerfStage, milliseconds: number): void
  /** finish builds this load's record, writes it to DevTools, and sends it
   * through the bridge when the bridge has the member. */
  finish(nodes: number): void
}

/** perfMember binds `PERF_LOG_METHOD` off the structural bridge, or answers
 * `null` for a bridge that has no such member (or is not an object at all). The
 * member is bound to the bridge because the preload's methods are plain
 * functions of their argument, so an unbound `this` would make a future one that
 * reads its own object answer `undefined` instead of failing loudly. */
function perfMember(): ((record: PerfRecord) => unknown) | null {
  const fugaro = (globalThis as { readonly fugaro?: unknown }).fugaro
  if (fugaro === null || typeof fugaro !== 'object') return null
  const member = (fugaro as Record<string, unknown>)[PERF_LOG_METHOD]
  if (typeof member !== 'function') return null
  return (member as (record: PerfRecord) => unknown).bind(fugaro)
}

/**
 * stageTimer is the one timer one load uses. It accumulates the stages it is
 * given and, on `finish`, emits a single record: `screen` is the screen it was
 * built for, so a caller cannot report another screen's load, and the stages are
 * copied so a later `stage` call cannot change a record already sent.
 *
 * The record is checked with the contract's own validator before it is sent, so
 * what reaches the IPC channel is always a record `isPerfRecord` admits -- a
 * value a caller got wrong (a negative duration, a count past the bound) is
 * reported to DevTools and never sent. The validator is the same one GF7's
 * argument check runs, so there is one reading of what a record is.
 */
export function stageTimer(screen: PerfScreen): StageTimer {
  const stages: Partial<Record<PerfStage, number>> = {}
  return {
    stage(name, milliseconds) {
      stages[name] = Math.round(milliseconds)
    },
    finish(nodes) {
      const record: PerfRecord = { screen, stages: { ...stages }, nodes: Math.round(nodes) }
      console.debug(PERF_DEVTOOLS_LABEL, record)
      if (!isPerfRecord(record)) return
      const member = perfMember()
      if (member === null) return
      try {
        void member(record)
      } catch {
        // A preload's member answers a refusal rather than throwing, so a throw
        // here is a bridge from an older build: this load's timings are not
        // worth failing a paint over.
      }
    },
  }
}
