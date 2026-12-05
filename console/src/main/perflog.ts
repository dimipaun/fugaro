// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The perf log (the console-fixes plan's GF7, D3715; contract
// `docs/console-fixes-dec/contract-perf.md`).
//
// The Graph and Coordinator screens time their own load and hand the finished
// record to `perf.log`; this module is the main-process end of that -- it
// appends **one JSON line per record** to a file in the console's log folder
// (`app.getPath('logs')`), beside the app's own Electron logs. It is always on:
// unlike the opt-in spawn log (`src/main/spawnlog.ts`), a stage timing is
// diagnostic state of the console's own and carries nothing an operator would
// not want kept, so there is no variable to set.
//
// The line is exactly the record the contract fixed -- `screen`, `stages`,
// `nodes`, the two closed name sets and whole numbers, and nothing else -- so
// the file is a reader's, not a parser's: `jq` or `grep` over one line per load.
// The record is admitted by `isPerfRecord` before it reaches here (GF7's
// `ArgumentKind` in `src/main/ipc.ts`), so this module never re-validates and
// never invents a field.
//
// **Rotated at 1 MB, three files.** `perf.jsonl` is the live file; when a line
// would take it past `PERF_LOG_MAX_BYTES`, the file is renamed to `perf.jsonl.1`,
// `.1` to `.2`, and a fresh `.jsonl` is started -- so the newest
// `PERF_LOG_FILES` (three) generations are kept and an old one is unlinked. No
// read-back, no truncation in place: the operator's earlier lines are never
// rewritten.
//
// **Bounded at 20 records a second.** More than that is a screen redrawing in a
// loop, not an operator looking at a load: the records beyond the twentieth in
// one wall-clock second are dropped, and `dropped` counts them for whoever can
// surface it.
//
// `record` never throws. A log the console cannot write must not stop a screen
// from drawing -- a timing is worth less than the read on screen -- so a failure
// is remembered in `error` and the writer keeps trying the next record.

import { appendFileSync, mkdirSync, renameSync, statSync, unlinkSync } from 'node:fs'
import { join } from 'node:path'

import type { PerfRecord } from '../shared/perf'

/** PERF_LOG_FILE is the live file's name in the console's log folder. */
export const PERF_LOG_FILE = 'perf.jsonl'

/** PERF_LOG_MAX_BYTES is the size that rotates the live file. */
export const PERF_LOG_MAX_BYTES = 1_048_576

/** PERF_LOG_FILES is how many generations are kept: the live file and the two
 * rotated ones beneath it. */
export const PERF_LOG_FILES = 3

/** PERF_LOG_RATE is the most records one wall-clock second admits. */
export const PERF_LOG_RATE = 20

/** PerfLog is the whole surface. */
export interface PerfLog {
  /** `path` is the live file, absolute. */
  readonly path: string
  /** `records` is how many lines this writer has appended. */
  readonly records: number
  /** `dropped` is how many records the rate bound refused. */
  readonly dropped: number
  /** `error` is the first failure, or null. */
  readonly error: string | null
  /** record appends one line, or drops it -- see the module comment. */
  record(record: PerfRecord): void
  /** close ends the writer; a later `record` is a no-op. */
  close(): void
}

/**
 * PerfLogFs is the slice of `node:fs` this module uses, as an argument rather
 * than an import so the test can pass a recording fake and read the lines and
 * the rotations back. `size` answers 0 for a file that is not there.
 */
export interface PerfLogFs {
  mkdir(path: string): void
  size(path: string): number
  append(path: string, data: string): void
  rename(from: string, to: string): void
  unlink(path: string): void
}

const NODE_FS: PerfLogFs = {
  mkdir: (path) => {
    mkdirSync(path, { recursive: true })
  },
  size: (path) => {
    try {
      return statSync(path).size
    } catch {
      return 0
    }
  },
  append: (path, data) => {
    appendFileSync(path, data)
  },
  rename: (from, to) => {
    renameSync(from, to)
  },
  unlink: (path) => {
    unlinkSync(path)
  },
}

/** describe renders an unknown thrown value as a bounded one-line string. */
function describe(error: unknown): string {
  if (error instanceof Error) return error.message
  return String(error)
}

/**
 * createPerfLog returns the writer for a log folder. `now` is the clock the
 * rate bound reads, as a function so the test can move a second without waiting
 * for one -- the same seam `createSpawnLog` gives its timestamps.
 */
export function createPerfLog(
  directory: string,
  fs: PerfLogFs = NODE_FS,
  now: () => number = () => Date.now(),
): PerfLog {
  const path = join(directory, PERF_LOG_FILE)
  let records = 0
  let dropped = 0
  let failure: string | null = null
  let stopped = false
  let second = -1
  let inSecond = 0

  // The folder may not be there on a first run or a fresh profile, and
  // `appendFileSync` does not create it -- without this every record would be
  // dropped with ENOENT and nothing recorded, so the writer makes the folder
  // before it writes the first line.
  try {
    fs.mkdir(directory)
  } catch (error) {
    failure = `the perf log folder at ${directory} could not be created: ${describe(error)}`
  }

  const rotatedPath = (generation: number): string => `${path}.${String(generation)}`

  const rotate = (): void => {
    // Oldest first: unlink the last generation, then shift every one down a
    // slot, so an interrupted rotation never leaves a hole the next start would
    // fill with a stale generation.
    const oldest = PERF_LOG_FILES - 1
    try {
      fs.unlink(rotatedPath(oldest))
    } catch {
      // No file there is the common case and not a failure.
    }
    for (let generation = oldest - 1; generation >= 1; generation -= 1) {
      try {
        fs.rename(rotatedPath(generation), rotatedPath(generation + 1))
      } catch {
        // A generation that was never written is simply skipped.
      }
    }
    try {
      fs.rename(path, rotatedPath(1))
    } catch (error) {
      failure = `the perf log at ${path} could not be rotated: ${describe(error)}`
    }
  }

  return {
    path,
    get records(): number {
      return records
    },
    get dropped(): number {
      return dropped
    },
    get error(): string | null {
      return failure
    },
    record(record: PerfRecord): void {
      if (stopped) return
      const stamp = Math.floor(now() / 1000)
      if (stamp !== second) {
        second = stamp
        inSecond = 0
      }
      if (inSecond >= PERF_LOG_RATE) {
        dropped += 1
        return
      }
      inSecond += 1
      const line = `${JSON.stringify(record)}\n`
      try {
        if (fs.size(path) + line.length > PERF_LOG_MAX_BYTES) rotate()
        fs.append(path, line)
        records += 1
      } catch (error) {
        failure = `the perf log at ${path} could not be written: ${describe(error)}`
      }
    },
    close(): void {
      stopped = true
    },
  }
}
