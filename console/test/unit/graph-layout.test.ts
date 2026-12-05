// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The graph's layered layout (GF5 of docs/console-fixes-dec/implementation-plan.md;
// D3711). What the model is and how the cache keys it are GV2.3a's and are pinned
// next door in `graph-model.test.ts`; this file is the **layout** the engine is
// asked for:
//
//   - **ELK layered, top-down by dependency.** The engine's own layering is the
//     picture a reader reads down, so a card's layer is the longest run of needs
//     that ends at it and the layer count is the longest chain.
//   - **No row wrap and no phantom edge.** The layout used to cut a wide level
//     into rows of `GRAPH_ROW_CARDS` and chain each row to the one above it with
//     phantom edges. Both are gone: the engine is handed the plan's own
//     dependency graph, `graphOf`, and nothing is added to it.
//
// The geometry cases run over the **real** engine (`elkjs`'s node entry, the file
// the console bundles), because a layer count is a fact about the engine's own
// layering and a fake that agreed with the screen would prove nothing. The
// phantom-edge case reads the graph the worker was asked about.

import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

import { decodePlanStatus } from '../../src/shared/schema'
import type { PlanStatusView } from '../../src/shared/schema'
import { GraphLayout, graphOf } from '../../src/renderer/graph/layout'
import { LayoutClient } from '../../src/renderer/graph/layout-client'
import type { LayoutGraph, WorkerLike } from '../../src/renderer/graph/layout-client'
import { buildGraphModel } from '../../src/renderer/graph/model'
import type { GraphColumn, GraphModel } from '../../src/renderer/graph/model'

/** RAW is `test/fixtures/plan-status.json` as the wire has it, through the real
 * decoder: the layout is a function of the decoded model, so a test that
 * hand-built one would not be testing what the screen hands it. */
const RAW: unknown = JSON.parse(readFileSync(join('test', 'fixtures', 'plan-status.json'), 'utf8'))
const DOCUMENT: PlanStatusView = decoded(RAW)

function decoded(raw: unknown): PlanStatusView {
  const result = decodePlanStatus(raw)
  if (!result.ok) throw new Error(result.skew.because)
  return result.value
}

function model(): GraphModel {
  return buildGraphModel({ document: DOCUMENT, tab: null })
}

/** wideModel is a document of **one plan whose middle level is wider than a
 * row**: one task, `count` tasks that wait on it, and one task that waits on the
 * first of those. It is the shape the row wrap used to fold, so it is the shape
 * that tells a folded level from a level drawn as one layer. */
function wideModel(count: number): GraphModel {
  const nodes: unknown[] = [
    { id: 'root', title: 'The task the rest wait on', state: 'ready', closed: false, level: 0, critical: false, needs: [] },
  ]
  for (let at = 0; at < count; at += 1) {
    nodes.push({
      id: `wide-${String(at)}`,
      title: 'A task that waits on the root',
      state: 'ready',
      closed: false,
      level: 1,
      critical: false,
      needs: ['root'],
    })
  }
  nodes.push({
    id: 'tail',
    title: 'The task that waits on the first of them',
    state: 'ready',
    closed: false,
    level: 2,
    critical: false,
    needs: ['wide-0'],
  })
  return buildGraphModel({
    document: decoded({
      repo: 'example-owner/example-repo',
      plans: [
        {
          id: 'plans/2026-12-05-wide',
          artifact: 'docs/plans/2026-12-05-wide.graph.json',
          plan: 'The wide plan',
          stream: 'wide',
          nodes,
          releases: [],
          tasks: nodes.length,
          closed: 0,
          open: nodes.length,
        },
      ],
      totals: { plans: 1, tasks: nodes.length, closed: 0, open: nodes.length },
      streams: [],
      warnings: [],
    }),
    tab: null,
  })
}

/** longestChain is the number of cards on the longest run of needs in a graph,
 * counted in cards: the deepest layer the engine's `LONGEST_PATH_SOURCE`
 * layering can put a card in, and so the layer count the picture is read as. */
function longestChain(graph: LayoutGraph): number {
  const into = new Map<string, string[]>()
  for (const child of graph.children) into.set(child.id, [])
  for (const edge of graph.edges) {
    const from = edge.sources[0]
    if (from === undefined) continue
    for (const to of edge.targets) into.get(to)?.push(from)
  }
  const depth = new Map<string, number>()
  const walk = (id: string): number => {
    const found = depth.get(id)
    if (found !== undefined) return found
    let deepest = 1
    for (const from of into.get(id) ?? []) deepest = Math.max(deepest, walk(from) + 1)
    depth.set(id, deepest)
    return deepest
  }
  let longest = 0
  for (const child of graph.children) longest = Math.max(longest, walk(child.id))
  return longest
}

/** drawn is the nodes of one column as the picture placed them: the whole
 * picture is every column, and a column's cards are the ones its graph names. */
function drawn(positions: readonly { readonly id: string; readonly y: number }[], column: GraphColumn): readonly { readonly id: string; readonly y: number }[] {
  const keys = new Set(graphOf(column).children.map((child) => child.id))
  return positions.filter((node) => keys.has(node.id))
}

interface ElkEngine {
  layout(
    graph: Record<string, unknown>,
    args: { layoutOptions: Readonly<Record<string, string>> },
  ): Promise<Record<string, unknown>>
  terminateWorker(): void
}

/** ElkWorker answers the layout protocol with the **real** engine: `elkjs`'s
 * node entry, which builds its non-worker path out of `elk-worker.min.js` -- the
 * file the console copies into its served root -- so a layer count is read off
 * the engine that ships. It is required rather than imported for the reason
 * `graph.test.ts` requires it: `elkjs`'s declaration does not compile under this
 * repository's `strict` settings, and these two methods are the whole of its
 * surface this file uses. */
const Elk = createRequire(import.meta.url)('elkjs') as { new (): ElkEngine }

class ElkWorker implements WorkerLike {
  readonly sent: Record<string, unknown>[] = []
  private readonly listeners = new Map<string, ((event: { data?: unknown }) => void)[]>()
  private readonly elk = new Elk()

  postMessage(message: unknown): void {
    const request = message as Record<string, unknown>
    this.sent.push(structuredClone(request))
    if (request['cmd'] !== 'layout') return
    const layoutOptions = (request['layoutOptions'] ?? {}) as Readonly<Record<string, string>>
    void this.elk.layout(request['graph'] as Record<string, unknown>, { layoutOptions }).then(
      (data) => this.answer({ id: request['id'], data }),
      (error: unknown) => this.answer({ id: request['id'], error: String(error) }),
    )
  }

  addEventListener(type: string, listener: (event: { data?: unknown }) => void): void {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener])
  }

  terminate(): void {
    this.elk.terminateWorker()
  }

  private answer(reply: unknown): void {
    for (const listener of this.listeners.get('message') ?? []) listener({ data: reply })
  }
}

describe('the graph layout', () => {
  it('asks for a layered, top-down graph and folds no level into rows', async () => {
    const worker = new ElkWorker()
    const layout = new GraphLayout(new LayoutClient(() => worker))
    await layout.positions(model())

    const asks = worker.sent.filter((each) => each['cmd'] === 'layout')
    expect(asks.length, 'the picture was drawn with no layout to read the options off').toBeGreaterThan(0)
    for (const ask of asks) {
      const options = (ask['layoutOptions'] ?? {}) as Readonly<Record<string, string>>
      expect(options['elk.algorithm']).toBe('layered')
      expect(options['elk.direction']).toBe('DOWN')
      expect(
        Object.keys(options).filter((each) => each.includes('wrapping')),
        'the engine was asked to fold the picture',
      ).toEqual([])
    }
  })

  it('draws the fixture in as many layers as its longest dependency chain', async () => {
    // The fixture's first plan is task-one, task-two and task-three under it,
    // task-five waiting on task-two and task-three, and task-six waiting on
    // task-five: a longest chain of four, so four layers.
    const worker = new ElkWorker()
    const layout = new GraphLayout(new LayoutClient(() => worker))
    const value = model()
    const column = value.columns[0]
    if (column === undefined) throw new Error('the fixture read as no column')
    const positions = await layout.positions(value)

    const cards = drawn(positions.nodes, column)
    expect(cards).toHaveLength(graphOf(column).children.length)
    const layers = new Set(cards.map((card) => card.y))
    expect(longestChain(graphOf(column))).toBe(4)
    expect(layers.size, 'the layers are not the dependency depth').toBe(4)
  })

  it('draws a level wider than a row in one layer, with no row wrap', async () => {
    // **The row wrap is gone** (D3711). Seven cards that wait on one root used to
    // be cut into two rows and chained, which made them two layers; they are one
    // layer now, however wide, and the picture is panned (`screens/graph.ts`).
    const worker = new ElkWorker()
    const layout = new GraphLayout(new LayoutClient(() => worker))
    const value = wideModel(7)
    const column = value.columns[0]
    if (column === undefined) throw new Error('the wide document read as no column')
    const positions = await layout.positions(value)

    const cards = drawn(positions.nodes, column)
    expect(cards).toHaveLength(9)
    // root, the seven that wait on it, and the tail.
    expect(longestChain(graphOf(column))).toBe(3)
    expect(new Set(cards.map((card) => card.y)).size, 'the wide level was folded into rows').toBe(3)
  })

  it('hands the engine the nodes it is given and no phantom edge', async () => {
    // **The red step.** The row chain was a set of phantom edges the engine was
    // told about and the picture then dropped; the engine is handed the plan's
    // own graph now, so what it is asked about is exactly `graphOf` -- every card
    // the model drew and every edge a plan declared, and nothing between them.
    const worker = new ElkWorker()
    const layout = new GraphLayout(new LayoutClient(() => worker))
    const value = model()
    const column = value.columns[0]
    if (column === undefined) throw new Error('the fixture read as no column')
    await layout.positions(value)

    const asks = worker.sent.filter((each) => each['cmd'] === 'layout')
    const ask = asks[0]
    if (ask === undefined) throw new Error('the worker was asked for no layout')
    const graph = ask['graph'] as LayoutGraph
    const plain = graphOf(column)
    expect(graph.children).toEqual(plain.children)
    expect(graph.edges).toEqual(plain.edges)
    for (const edge of graph.edges) expect(edge.id.startsWith('row:'), 'a phantom edge reached the engine').toBe(false)
  })
})
