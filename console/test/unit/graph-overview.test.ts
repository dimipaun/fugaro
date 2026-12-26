// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The overview's two pure parts: which boxes, in what order, and the frame a
// plan's canvas is read through.

import { describe, expect, it } from 'vitest'

import { GRAPH_MAX_SCALE, GRAPH_MIN_SCALE, framedBounds, planSummaries } from '../../src/renderer/screens/graph'
import { decodePlanWindow } from '../../src/shared/planwindow'

const plan = (id: string, states: readonly string[], done = 0): Record<string, unknown> => ({
  plan: id,
  nodes: states.map((state, at) => ({ id: `T${String(at)}`, state, title: 't' })),
  edges: [],
  done_count: done,
  more: [],
  next_page: null,
})

describe('the graph overview', () => {
  it('names every plan, live first, then open work, quiet, finished', () => {
    const plans = [plan('done', [], 3), plan('small', ['ready']), plan('big', ['blocked', 'ready']), plan('live', ['running'])]
    const many = Array.from({ length: 80 }, (_, at) => plan(`z${String(at)}`, [], 1))
    const window = decodePlanWindow(
      { plans: [...plans, ...many], warnings: [], quiet: { count: 1, plans: ['asleep'] } },
      'plan.status',
    )
    if (!window.ok) throw new Error(window.skew.because)
    const boxes = planSummaries(null, window.value)
    expect(boxes.map((box) => box.id).slice(0, 5)).toEqual(['live', 'big', 'small', 'asleep', 'done'])
    expect(boxes).toHaveLength(85)
    expect(boxes[1]).toMatchObject({ open: 2, ready: 1, blocked: 1, done: 0 })
  })

  it('claims only a lower bound where two cuts can hide the same task', () => {
    const cut = { ...plan('joined', ['ready', 'blocked']), more: [{ after: 'T0', count: 6 }, { after: 'T1', count: 4 }] }
    const window = decodePlanWindow({ plans: [cut], warnings: [] }, 'plan.status')
    if (!window.ok) throw new Error(window.skew.because)
    expect(planSummaries(null, window.value)[0]).toMatchObject({ open: 8, atLeast: true })
  })

  it('states no open count for a quiet plan, whose read is its done page', () => {
    const window = decodePlanWindow({ plans: [], warnings: [], quiet: { count: 1, plans: ['asleep'] } }, 'plan.status')
    const page = decodePlanWindow({ plans: [plan('asleep', ['done'], 1)], warnings: [] }, 'plan.status')
    if (!window.ok || !page.ok) throw new Error('the documents did not decode')
    const read = page.value.plans[0]
    if (read === undefined) throw new Error('no page')
    const boxes = planSummaries(null, window.value, [{ plan: 'asleep', node: null, page: read }])
    expect(boxes[0]).toMatchObject({ quiet: true, done: 1, open: 0 })
  })

  it('frames a small plan no larger than the top scale, and a big one no smaller than the floor', () => {
    const pane = { width: 1000, height: 500 }
    const small = framedBounds({ x: 0, y: 0, width: 100, height: 100 }, pane)
    expect(pane.width / small.width).toBe(GRAPH_MAX_SCALE)
    expect(small.x + small.width / 2).toBe(50)
    const big = framedBounds({ x: 7, y: 9, width: 9000, height: 9000 }, pane)
    expect(pane.width / big.width).toBe(GRAPH_MIN_SCALE)
    expect([big.x, big.y]).toEqual([7, 9])
  })
})
