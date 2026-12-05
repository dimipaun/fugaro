// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The stage-timing contract (console-fixes-dec plan, task C-PERF;
// `docs/console-fixes-dec/contract-perf.md`).
//
// This is the test the contract is judged by. It pins the closed names and the
// two bounds, the validator's refusals -- a free string, an unknown key, a
// negative or over-large number -- and the timer's two halves: one record,
// written to DevTools, sent to the bridge member when the bridge has it and not
// sent when it does not.
//
// The red step is the first refusal below: a record whose `screen` is not one of
// the closed names must fail `isPerfRecord`, which it cannot while the module
// does not exist.

import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  PERF_LOG_METHOD,
  PERF_LOG_OPERATION,
  PERF_NODE_MAX,
  PERF_RECORD_KEYS,
  PERF_SCREENS,
  PERF_STAGE_MAX_MS,
  PERF_STAGES,
  isPerfRecord,
} from '../../src/shared/perf'
import { stageTimer } from '../../src/renderer/perf'
import type { PerfRecord } from '../../src/shared/perf'

/** WITH_BRIDGE runs `body` with `globalThis.fugaro` set to a bridge that has
 * the contract's member, and removes it again however `body` ends. The timer
 * reads the bridge when it sends, so this is the whole of what a screen's load
 * sees in the built app. */
function withBridge(logPerf: (record: unknown) => unknown, body: () => void): void {
  const scope = globalThis as { fugaro?: unknown }
  scope.fugaro = { [PERF_LOG_METHOD]: logPerf }
  try {
    body()
  } finally {
    delete scope.fugaro
  }
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('the stage-timing contract', () => {
  it('names the closed screens and stages', () => {
    expect([...PERF_SCREENS]).toEqual(['graph', 'coordinator'])
    expect([...PERF_STAGES]).toEqual(['fetch', 'transform', 'layout', 'render'])
    expect(PERF_LOG_OPERATION).toBe('perf.log')
    expect(PERF_LOG_METHOD).toBe('logPerf')
    expect([...PERF_RECORD_KEYS]).toEqual(['screen', 'stages', 'nodes'])
    expect(PERF_STAGE_MAX_MS).toBe(600000)
    expect(PERF_NODE_MAX).toBe(100000)
  })

  it('admits a record of the contract’s shape', () => {
    expect(
      isPerfRecord({ screen: 'graph', stages: { fetch: 12, render: 40 }, nodes: 87 }),
    ).toBe(true)
    // A cached load runs no layout, so a missing stage is a record and not a
    // hole: the map is partial by the contract.
    expect(isPerfRecord({ screen: 'coordinator', stages: {}, nodes: 0 })).toBe(true)
  })

  it('refuses a screen or a stage outside the closed sets', () => {
    // The red step: `live` is a screen the contract does not name.
    expect(isPerfRecord({ screen: 'live', stages: { fetch: 1 }, nodes: 1 })).toBe(false)
    expect(isPerfRecord({ screen: 'graph', stages: { paint: 1 }, nodes: 1 })).toBe(false)
  })

  it('refuses a free string where an object belongs', () => {
    expect(isPerfRecord('graph')).toBe(false)
    expect(isPerfRecord({ screen: 'graph', stages: { fetch: 1 }, nodes: '1' })).toBe(false)
  })

  it('refuses an unknown key at either level', () => {
    expect(
      isPerfRecord({ screen: 'graph', stages: { fetch: 1 }, nodes: 1, argv: '-x' }),
    ).toBe(false)
    expect(isPerfRecord({ screen: 'graph', stages: { fetch: 1, extra: 2 }, nodes: 1 })).toBe(false)
  })

  it('refuses a negative or an over-large number', () => {
    expect(isPerfRecord({ screen: 'graph', stages: { fetch: -1 }, nodes: 1 })).toBe(false)
    expect(isPerfRecord({ screen: 'graph', stages: { fetch: 1 }, nodes: -1 })).toBe(false)
    expect(isPerfRecord({ screen: 'graph', stages: { fetch: PERF_STAGE_MAX_MS }, nodes: 1 })).toBe(false)
    expect(isPerfRecord({ screen: 'graph', stages: { fetch: 1 }, nodes: PERF_NODE_MAX })).toBe(false)
    expect(isPerfRecord({ screen: 'graph', stages: { fetch: 1.5 }, nodes: 1 })).toBe(false)
  })
})

describe('the renderer’s stage timer', () => {
  it('sends one rounded record through the bridge member', () => {
    const sent: unknown[] = []
    withBridge((record) => sent.push(record), () => {
      const timer = stageTimer('graph')
      timer.stage('fetch', 12.6)
      timer.stage('render', 40)
      timer.finish(87.4)
    })
    expect(sent).toHaveLength(1)
    expect(sent[0]).toEqual({ screen: 'graph', stages: { fetch: 13, render: 40 }, nodes: 87 })
    expect(isPerfRecord(sent[0])).toBe(true)
  })

  it('writes to DevTools and sends nothing without a bridge', () => {
    const debug = vi.spyOn(console, 'debug').mockImplementation(() => undefined)
    const timer = stageTimer('coordinator')
    timer.stage('fetch', 5)
    timer.finish(0)
    expect(debug).toHaveBeenCalledTimes(1)
  })

  it('does not send a record the validator refuses', () => {
    const sent: unknown[] = []
    withBridge((record) => sent.push(record), () => {
      const timer = stageTimer('graph')
      timer.stage('fetch', -1)
      timer.finish(1)
    })
    expect(sent).toEqual([])
  })

  it('reports the screen it was built for, not the caller’s', () => {
    const sent: PerfRecord[] = []
    withBridge((record) => sent.push(record as PerfRecord), () => {
      stageTimer('coordinator').finish(3)
    })
    expect(sent[0]?.screen).toBe('coordinator')
  })
})
