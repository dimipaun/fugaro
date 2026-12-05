// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The stage-timing contract (console-fixes-dec plan, task C-PERF; the document
// that goes with this module is `docs/console-fixes-dec/contract-perf.md`, and
// the decision behind it is D3715).
//
// **Why a contract and not a consumer.** Three tasks build the timings and each
// one could otherwise invent its own spelling of a name or a field: GF4 reports
// the Graph screen's stages, CL2 the Coordinator's, and GF7 receives the record
// in the main process and writes it to the log file. What they must agree on is
// the wire -- the operation and the member the renderer calls, and the closed
// shape of the record -- so it is frozen here first, exactly as
// `src/shared/halt.ts` is for the halt and `src/shared/new-ops.ts` is for the
// operations.
//
// **The record is a closed shape, and this is the one place that says so.** The
// screen names, the stage names and the two bounds are declared here once; the
// validator refuses a record that carries a word outside a closed set, a key
// this build does not know, or a number outside its bound. GF7's `ArgumentKind`
// validates the IPC payload with this same validator, so a record the log
// accepts is a record this module admits and nothing else (D3715: the log takes
// the closed names and bounded integers, never a free string and never CLI
// text).
//
// Nothing here reads a window, a file or a clock: `src/shared/` is loaded by the
// renderer and the main process, and `sanitize.test.ts` scans the directory to
// keep it free of runtime imports.

/** PERF_LOG_OPERATION is the operation's name in `CONSOLE_OPERATIONS`
 * (`console/src/main/ipc.ts`) and the operation's name in the contract. */
export const PERF_LOG_OPERATION = 'perf.log'

/** PERF_LOG_METHOD is the bridge member the renderer calls: `ipc.ts`'s `method`
 * field and the preload's bridge property, one spelling for one operation. */
export const PERF_LOG_METHOD = 'logPerf'

/** PERF_SCREENS is the closed set of screens that report timings. A screen name
 * outside this list is a record the log refuses: the log is read by a person
 * looking for one screen's numbers, and a free string there is a line nobody can
 * place. */
export const PERF_SCREENS = ['graph', 'coordinator'] as const

/** PerfScreen is one of `PERF_SCREENS`. */
export type PerfScreen = (typeof PERF_SCREENS)[number]

/** PERF_STAGES is the closed set of stages every load is timed in: the source
 * read (`fetch`), the model it becomes (`transform`), the worker's layout
 * (`layout`) and the paint (`render`). A stage a cached load never runs is
 * simply absent -- a cached graph lays nothing out -- so the map is partial and
 * is not required to hold all four. */
export const PERF_STAGES = ['fetch', 'transform', 'layout', 'render'] as const

/** PerfStage is one of `PERF_STAGES`. */
export type PerfStage = (typeof PERF_STAGES)[number]

/** PERF_STAGE_MAX_MS is the exclusive ceiling of one stage's duration: a stage
 * that claims ten minutes did not measure anything, and the log refuses it
 * rather than write a figure nobody can trust. */
export const PERF_STAGE_MAX_MS = 600000

/** PERF_NODE_MAX is the exclusive ceiling of a load's node count: a graph of a
 * hundred thousand nodes is not the graph this console draws. */
export const PERF_NODE_MAX = 100000

/** PERF_RECORD_KEYS is the whole set of a record's keys. The validator admits
 * exactly these and refuses any other: unlike a wire document between two
 * separately deployed binaries, this payload crosses one channel of one app, and
 * a key the log does not know is a key a writer meant to mean something. */
export const PERF_RECORD_KEYS = ['screen', 'stages', 'nodes'] as const

/**
 * PerfRecord is one load's timings: the screen it was, the stages that were
 * measured in whole milliseconds, and how many nodes the load drew.
 *
 * `stages` is partial because the stages a load runs depend on what it did: a
 * cached paint runs no layout, and a load that failed before render measures
 * only `fetch`. Every value it does carry is a non-negative integer under
 * `PERF_STAGE_MAX_MS`, and `nodes` is a non-negative integer under
 * `PERF_NODE_MAX`.
 */
export interface PerfRecord {
  readonly screen: PerfScreen
  readonly stages: Readonly<Partial<Record<PerfStage, number>>>
  readonly nodes: number
}

function isPerfScreen(value: unknown): value is PerfScreen {
  return typeof value === 'string' && PERF_SCREENS.some((screen) => screen === value)
}

function isPerfMilliseconds(value: unknown): boolean {
  return (
    typeof value === 'number' &&
    Number.isInteger(value) &&
    value >= 0 &&
    value < PERF_STAGE_MAX_MS
  )
}

function isPerfStages(value: unknown): value is Readonly<Partial<Record<PerfStage, number>>> {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return false
  for (const [name, milliseconds] of Object.entries(value as Record<string, unknown>)) {
    if (!PERF_STAGES.some((stage) => stage === name)) return false
    if (!isPerfMilliseconds(milliseconds)) return false
  }
  return true
}

function isPerfNodes(value: unknown): boolean {
  return (
    typeof value === 'number' && Number.isInteger(value) && value >= 0 && value < PERF_NODE_MAX
  )
}

/**
 * isPerfRecord admits a record and nothing else: an object carrying exactly
 * `screen`, `stages` and `nodes`, a screen and every stage from their closed
 * sets, and numbers within their bounds. It refuses a free string, an unknown
 * key at either level, and a negative or over-large number.
 *
 * It answers a boolean rather than a sentence because it is a validator and not
 * a reader: GF7 runs it in the IPC argument check, where a refusal is the
 * operation's own line, and C-PERF's renderer is never the one speaking on the
 * main process's behalf.
 */
export function isPerfRecord(value: unknown): value is PerfRecord {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return false
  const record = value as Record<string, unknown>
  const keys = Object.keys(record)
  if (keys.length !== PERF_RECORD_KEYS.length) return false
  if (!PERF_RECORD_KEYS.every((key) => keys.includes(key))) return false
  if (!isPerfScreen(record['screen'])) return false
  if (!isPerfStages(record['stages'])) return false
  return isPerfNodes(record['nodes'])
}
