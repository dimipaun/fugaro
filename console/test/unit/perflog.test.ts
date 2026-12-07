// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The perf log (the console-fixes plan's GF7, D3715; contract
// `docs/console-fixes-dec/contract-perf.md`).
//
// The file is written against the contract rather than the implementation: the
// operation's one argument is a record and nothing `isPerfRecord` refuses, a
// record beyond the twentieth in a second is dropped, a file past 1 MB rotates
// and only three generations are kept, and a line is exactly the record.

import { join, sep, win32 } from 'node:path'

import { afterEach, describe, expect, it } from 'vitest'

import {
  PERF_LOG_FILE,
  PERF_LOG_FILES,
  PERF_LOG_MAX_BYTES,
  PERF_LOG_RATE,
  createPerfLog,
} from '../../src/main/perflog'
import type { PerfLogFs } from '../../src/main/perflog'
import { validateArguments } from '../../src/main/ipc'
import { createConsoleBridge } from '../../src/preload/index'
import type { RendererLike } from '../../src/preload/index'
import { stageTimer } from '../../src/renderer/perf'
import type { PerfRecord } from '../../src/shared/perf'

const LOG_DIRECTORY = '/logs'
// LIVE is the writer's own path for its folder, not a POSIX literal: the writer
// builds it with `node:path`, so on Windows it is `\logs\perf.jsonl` and a test
// that spelled the separator itself would only ever pass on Linux.
const LIVE = join(LOG_DIRECTORY, PERF_LOG_FILE)
const ROTATED = (generation: number): string => `${LIVE}.${String(generation)}`

/** FakeFs is the slice of `node:fs` the writer uses, in memory, so a test can
 * read the lines and the rotations back without a real directory. It is the
 * same seam `spawnlog.test.ts`'s fake gives the spawn writer. */
class FakeFs implements PerfLogFs {
  readonly files = new Map<string, string>()
  readonly directories: string[] = []
  readonly renames: (readonly [string, string])[] = []
  readonly unlinks: string[] = []

  mkdir(path: string): void {
    this.directories.push(path)
  }

  size(path: string): number {
    return (this.files.get(path) ?? '').length
  }

  append(path: string, data: string): void {
    this.files.set(path, (this.files.get(path) ?? '') + data)
  }

  rename(from: string, to: string): void {
    const content = this.files.get(from)
    if (content === undefined) throw new Error('enoent')
    this.files.delete(from)
    this.files.set(to, content)
    this.renames.push([from, to])
  }

  unlink(path: string): void {
    if (!this.files.has(path)) throw new Error('enoent')
    this.files.delete(path)
    this.unlinks.push(path)
  }
}

function record(overrides: Partial<PerfRecord> = {}): PerfRecord {
  return {
    screen: overrides.screen ?? 'graph',
    stages: overrides.stages ?? { fetch: 1, transform: 2, layout: 3, render: 4 },
    nodes: overrides.nodes ?? 10,
  }
}

describe('the operation takes one record and nothing else', () => {
  it('accepts the well-formed record and serialises it to the line main writes', () => {
    // The record is the payload, not a field of it: the member sends it
    // positionally (`logPerf(record)`), which is why `validateArguments` wraps it
    // under the row's one key and the handler reads a serialised string back.
    const decision = validateArguments('perf.log', record())
    expect(decision.ok).toBe(true)
    if (!decision.ok) return
    expect(decision.args['record']).toBe(JSON.stringify(record()))
  })

  it('refuses a record whose stage value is an argv string', () => {
    // The red step: the string a screen must never be able to put in the log.
    const decision = validateArguments('perf.log', {
      screen: 'graph',
      stages: { fetch: 'fugaro run' },
      nodes: 10,
    })
    expect(decision.ok).toBe(false)
  })

  it('refuses a record with a free string, an unknown name, a huge number or an extra key', () => {
    const bad = [
      'fugaro run',
      { screen: 'rail', stages: {}, nodes: 1 },
      { screen: 'graph', stages: { paint: 1 }, nodes: 1 },
      { screen: 'graph', stages: { fetch: -1 }, nodes: 1 },
      { screen: 'graph', stages: { fetch: 600_000 }, nodes: 1 },
      { screen: 'graph', stages: { fetch: 1.5 }, nodes: 1 },
      { screen: 'graph', stages: {}, nodes: 100_000 },
      { screen: 'graph', stages: {}, nodes: 1, project: 'acme/app' },
    ]
    for (const value of bad) {
      expect(validateArguments('perf.log', value).ok, JSON.stringify(value)).toBe(false)
    }
  })
})

describe('the writer appends one line per record', () => {
  it('creates the log folder before writing, so a first run does not lose every record', () => {
    const fs = new FakeFs()
    createPerfLog(LOG_DIRECTORY, fs, () => 0)
    expect(fs.directories).toEqual([LOG_DIRECTORY])
  })

  it('joins the folder and the file name with the host’s own separator', () => {
    // The red step for the Windows run, and it runs on Linux. The writer's path
    // is `join(directory, PERF_LOG_FILE)`: the two parts are joined rather than
    // concatenated (a folder that already ends in the separator is not doubled)
    // and the separator is the host's. A test that spelled `/logs/perf.jsonl`
    // itself passed on Linux and could never pass on Windows, where the same
    // two parts join to `\logs\perf.jsonl`.
    const fs = new FakeFs()
    const log = createPerfLog(`${LOG_DIRECTORY}${sep}`, fs, () => 0)
    log.record(record())
    expect(log.path).toBe(LIVE)
    expect([...fs.files.keys()]).toEqual([LIVE])
    expect(win32.join(LOG_DIRECTORY, PERF_LOG_FILE)).not.toBe(`${LOG_DIRECTORY}/${PERF_LOG_FILE}`)
  })

  it('writes exactly the record, as one JSON line', () => {
    const fs = new FakeFs()
    const log = createPerfLog(LOG_DIRECTORY, fs, () => 0)
    log.record(record())
    expect(fs.files.get(LIVE)).toBe(`${JSON.stringify(record())}\n`)
    expect(log.records).toBe(1)
  })

  it('drops a record past the twentieth in a second, and answers the next second again', () => {
    const fs = new FakeFs()
    let now = 0
    const log = createPerfLog(LOG_DIRECTORY, fs, () => now)
    for (let i = 0; i < PERF_LOG_RATE + 5; i += 1) log.record(record())
    expect(log.records).toBe(PERF_LOG_RATE)
    expect(log.dropped).toBe(5)
    now = 1000
    log.record(record())
    expect(log.records).toBe(PERF_LOG_RATE + 1)
    expect(log.dropped).toBe(5)
  })

  it('appends nothing after close', () => {
    const fs = new FakeFs()
    const log = createPerfLog(LOG_DIRECTORY, fs, () => 0)
    log.record(record())
    log.close()
    log.record(record())
    expect(log.records).toBe(1)
  })
})

describe('the file rotates at 1 MB and keeps three generations', () => {
  it('shifts the live file to .1 when a line would cross the bound', () => {
    const fs = new FakeFs()
    fs.files.set(LIVE, 'x'.repeat(PERF_LOG_MAX_BYTES))
    const log = createPerfLog(LOG_DIRECTORY, fs, () => 0)
    log.record(record())
    expect(fs.files.get(ROTATED(1))).toBe('x'.repeat(PERF_LOG_MAX_BYTES))
    expect(fs.files.get(LIVE)).toBe(`${JSON.stringify(record())}\n`)
  })

  it('keeps only the newest three generations', () => {
    const fs = new FakeFs()
    fs.files.set(ROTATED(1), 'one')
    fs.files.set(ROTATED(2), 'two')
    fs.files.set(LIVE, 'x'.repeat(PERF_LOG_MAX_BYTES))
    const log = createPerfLog(LOG_DIRECTORY, fs, () => 0)
    log.record(record())
    // The oldest is unlinked, .1 moves to .2, the live file becomes .1.
    expect(fs.unlinks).toEqual([ROTATED(PERF_LOG_FILES - 1)])
    expect(fs.files.get(ROTATED(2))).toBe('one')
    expect(fs.files.get(ROTATED(1))).toBe('x'.repeat(PERF_LOG_MAX_BYTES))
    expect(fs.files.get(LIVE)).toBe(`${JSON.stringify(record())}\n`)
  })
})

describe('the renderer to main path', () => {
  afterEach(() => {
    delete (globalThis as { fugaro?: unknown }).fugaro
  })

  it('sends stageTimer’s record through the bridge in the shape validateArguments admits', () => {
    // The end-to-end half: the timer hands the record to the preload member, the
    // bridge forwards it on the channel, and the main process's gate must admit
    // exactly what arrived. The record travels **bare** -- `logPerf(record)`, not
    // `logPerf({record})` -- and a shape the gate refuses is silent in the app,
    // because the renderer voids the reply, so the three are pinned as one path.
    const sent: unknown[] = []
    const renderer: RendererLike = {
      invoke: (channel, ...args) => {
        sent.push({ channel, args })
        return Promise.resolve({ ok: true, data: null })
      },
    }
    ;(globalThis as { fugaro?: unknown }).fugaro = createConsoleBridge(renderer)
    const timer = stageTimer('graph')
    timer.stage('fetch', 12)
    timer.finish(3)

    expect(sent).toHaveLength(1)
    const call = sent[0] as { channel: string; args: readonly unknown[] }
    expect(call.channel).toContain('perf.log')
    const decision = validateArguments('perf.log', call.args[0])
    expect(decision.ok, decision.ok ? '' : decision.reason).toBe(true)
  })
})
