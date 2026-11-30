// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The graph screen's model and its layout cache (console GV2.3a; the owner's
// dependency graph spec §3 and its addendum §3,
// docs/console-dependency-graph/).
//
// Two things are pinned here, and they are the two the screen task (GV2.3b)
// will consume:
//
//   - **the model** -- `buildGraphModel({document, tab})` -- columns, release
//     boxes, chips, nodes and edges, and the bounds it drops past, asserted
//     against the committed fixture and against documents this file builds;
//   - **the cache** -- `GraphLayout.positions(model)` lays a structure out
//     once, and the first test below is the one that says what "structure"
//     means: a redraw that changed a state does not lay anything out, and a
//     redraw that added an edge does.
//
// Everything runs with a fake `WorkerLike`, the same protocol-without-a-browser
// the layout client's own test uses: no DOM, no engine, and a reply this test
// decides rather than one ELK computes.

import { readFileSync } from 'node:fs'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

import { GRAPH_DOCUMENT_VERSION, PLAN_STATES, decodeGraphDocument, decodePlanStatus } from '../../src/shared/schema'
import type { GraphView, PlanStatusView } from '../../src/shared/schema'
import type { Sanitized } from '../../src/shared/sanitize'
import { MIN_ENDING } from '../../src/shared/shortid'
import { GraphLayout, crossStreamRoute, graphOf, structureHash } from '../../src/renderer/graph/layout'
import { LayoutClient } from '../../src/renderer/graph/layout-client'
import type { LayoutGraph, PlacedNode, Point, Positions, WorkerLike } from '../../src/renderer/graph/layout-client'
import {
  GRAPH_MAX_NEEDS,
  GRAPH_MAX_NODES,
  GRAPH_MAX_NODES_PER_PLAN,
  GRAPH_MAX_PLANS,
  GRAPH_MAX_TITLE_CODE_POINTS,
  GRAPH_NODE_HEIGHT,
  GRAPH_NODE_WIDTH,
  GRAPH_SCOPE_DANGLING,
  GRAPH_SCOPE_NEEDS,
  GRAPH_SCOPE_SEPARATOR,
  GRAPH_SCOPE_UNASSIGNED,
  STATE_WORDS,
  buildGraphModel,
  buildScopeModel,
  stateWords,
} from '../../src/renderer/graph/model'
import type { GraphColumn, GraphInputs, GraphModel, GraphNode } from '../../src/renderer/graph/model'
import type { ScopeLane, ScopeModel, ScopeNode } from '../../src/renderer/graph/model'

/** FakeWorker is the protocol without a browser: it records what was posted and
 * answers when the test says so. */
class FakeWorker implements WorkerLike {
  readonly sent: Record<string, unknown>[] = []
  terminated = false
  private readonly listeners = new Map<string, ((event: { data?: unknown; message?: string }) => void)[]>()

  postMessage(message: unknown): void {
    this.sent.push(message as Record<string, unknown>)
  }

  addEventListener(type: string, listener: (event: { data?: unknown; message?: string }) => void): void {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener])
  }

  terminate(): void {
    this.terminated = true
  }

  /** answer replies to the layout the client asked for last, so a reply is
   * matched to the request that was actually sent rather than to a guessed id. */
  answer(data: unknown): void {
    this.answerTo(this.lastId, data)
  }

  /** answerTo replies to the layout with `id`: a picture is one ask per stream,
   * so a case that answered only the last ask would leave the other stream's
   * layout outstanding and hang. */
  answerTo(id: number, data: unknown): void {
    for (const listener of this.listeners.get('message') ?? []) listener({ data: { id, data } })
  }

  /** asked is every layout this worker was asked to run: the graph it was asked
   * about and the id to reply with. */
  get asked(): readonly { readonly id: number; readonly graph: LayoutGraph }[] {
    const found: { id: number; graph: LayoutGraph }[] = []
    for (const message of this.sent) {
      if (message['cmd'] !== 'layout') continue
      const id = message['id']
      if (typeof id !== 'number') throw new Error('a layout with no id')
      found.push({ id, graph: message['graph'] as LayoutGraph })
    }
    return found
  }

  /** placements counts the layouts this worker was actually asked to run. */
  get placements(): number {
    return this.asked.length
  }

  private get lastId(): number {
    const layouts = this.sent.filter((message) => message['cmd'] === 'layout')
    const id = layouts[layouts.length - 1]?.['id']
    if (typeof id !== 'number') throw new Error('this worker was asked for no layout')
    return id
  }
}

/** RAW is `test/fixtures/plan-status.json` as the wire has it, and DOCUMENT is
 * the same document through the real decoder: the model is a function of the
 * decoded view, so a test that hand-built one would not be testing what the
 * screen hands it. The patches below edit the *raw* document, because a patched
 * document is a document and has to survive the decoder like any other. */
const RAW: unknown = JSON.parse(readFileSync(join('test', 'fixtures', 'plan-status.json'), 'utf8'))
const DOCUMENT: PlanStatusView = decoded(RAW)

/** STREAM is the fixture's own stream name, read off the document rather than
 * spelled here. */
const STREAM = DOCUMENT.streams[0]?.name ?? ''

function decoded(raw: unknown): PlanStatusView {
  const result = decodePlanStatus(raw)
  if (!result.ok) throw new Error(result.skew.because)
  return result.value
}

function model(tab: GraphInputs['tab']): GraphModel {
  return buildGraphModel({ document: DOCUMENT, tab })
}

/** text is a drawn string, or the empty string for a refusal and for a member
 * the document named none of (the scope's optional members are `null`). */
function text(value: Sanitized | null | undefined): string {
  return value !== null && value !== undefined && value.ok ? value.text : ''
}

/**
 * patched is the fixture document with one path replaced. It is how the bound
 * tests build a document bigger than a bound without a fixture a person has to
 * maintain.
 */
function patched(path: readonly (string | number)[], value: unknown): unknown {
  const copy = JSON.parse(JSON.stringify(RAW)) as Record<string, unknown>
  let at: unknown = copy
  for (const step of path.slice(0, -1)) {
    if (at === null || typeof at !== 'object') throw new Error(`no ${String(step)} in the path`)
    at = (at as Record<string, unknown>)[step]
  }
  const last = path[path.length - 1]
  if (last === undefined || at === null || typeof at !== 'object') throw new Error('path is empty')
  ;(at as Record<string, unknown>)[last] = value
  return copy
}

/** built is the model over a patched document. */
function built(path: readonly (string | number)[], value: unknown, tab: GraphInputs['tab'] = null): GraphModel {
  return buildGraphModel({ document: decoded(patched(path, value)), tab })
}

/** rawPlan is one plan of the fixture **as the wire has it**, a copy: the tests
 * that build a bigger document grow a real plan rather than inventing a shape
 * the decoder would refuse. */
function rawPlan(index: number): Record<string, unknown> {
  const plans = (RAW as { readonly plans: readonly Record<string, unknown>[] }).plans
  const plan = plans[index]
  if (plan === undefined) throw new Error(`the fixture has no plan ${String(index)}`)
  return JSON.parse(JSON.stringify(plan)) as Record<string, unknown>
}

/** rawNodes is a raw plan's own node list, a copy. */
function rawNodes(plan: Record<string, unknown>): readonly Record<string, unknown>[] {
  return JSON.parse(JSON.stringify(plan['nodes'])) as readonly Record<string, unknown>[]
}

/** nodeOf is one node of the first plan of the first column, named by its task
 * id so a test does not depend on the order nodes are drawn in. */
function nodeOf(value: GraphModel, id: string): GraphNode | undefined {
  return value.columns[0]?.plans[0]?.nodes.find((candidate) => candidate.id === id)
}

/** layoutWith is a `GraphLayout` over a fake worker, and the worker, so a test
 * can count the layouts that were asked for. */
function layoutWith(): { worker: FakeWorker; layout: GraphLayout } {
  const worker = new FakeWorker()
  return { worker, layout: new GraphLayout(new LayoutClient(() => worker)) }
}

/** streamOf is one of a model's streams by index. The layout key is a stream's,
 * so a case that compares two models compares one stream of each, and a case
 * about a stream's own geometry lays that stream's graph out. */
function streamOf(value: GraphModel, index: number): GraphColumn {
  const column = value.columns[index]
  if (column === undefined) throw new Error(`the model has no stream ${String(index)}`)
  return column
}

/** bothPlans is the stream holding the two plans a boundary case is about: those
 * cases patch the fixture down to exactly two plans, and the ids a case reads
 * apart are one engine run's ids -- one stream's, not the picture's. */
function bothPlans(value: GraphModel): GraphColumn {
  const column = value.columns.find((each) => each.plans.length === 2)
  if (column === undefined) throw new Error('the model has no stream of two plans')
  return column
}

/**
 * manyStreams is a document of `count` streams of one plan each, through the
 * real decoder: it is how the cache cases read a picture of any width without a
 * fixture a person has to maintain. The plans are chains of two tasks, which is
 * the smallest shape that has an edge -- a stream with no cards would take no row
 * and no cache entry.
 *
 * `edited` is the streams whose tasks are named differently: the same stream,
 * its own plan, with the ids the layout's own key is read from moved -- so the
 * picture one stream narrower with one of them changed is `manyStreams(count - 1,
 * { edited: [0] })`. `tab` is the document read as one of its tabs, which is how
 * a case reads a **subset** of the picture it has already placed; `streams` is
 * which of the picture's streams the document holds, **in this order**, for a
 * case that needs a picture of streams it chose (`[GRAPH_MAX_PLANS, 0]`: the
 * stream after the ones an earlier read placed, and the oldest of those).
 */
function manyStreams(
  count: number,
  options: {
    readonly edited?: readonly number[]
    readonly tab?: string | null
    readonly streams?: readonly number[]
  } = {},
): GraphModel {
  const edited = new Set(options.edited ?? [])
  const plans: unknown[] = []
  const indices =
    options.streams ?? Array.from({ length: count }, (_unused, index) => index)
  let tasks = 0
  for (const index of indices) {
    const stream = `stream-${String(index)}`
    const edit = edited.has(index) ? '-again' : ''
    const nodes = [0, 1].map((node) => ({
      id: `${stream}-task-${String(node)}${edit}`,
      title: `A task of ${stream}`,
      state: 'ready',
      closed: false,
      level: node,
      critical: false,
      needs: node === 0 ? [] : [`${stream}-task-0${edit}`],
    }))
    tasks += nodes.length
    plans.push({
      id: `plans/2026-10-31-${stream}`,
      artifact: `docs/plans/2026-10-31-${stream}.graph.json`,
      plan: `The ${stream} plan`,
      stream,
      nodes,
      releases: [],
      tasks: nodes.length,
      closed: 0,
      open: nodes.length,
    })
  }
  return buildGraphModel({
    document: decoded({
      repo: 'example-owner/example-repo',
      plans,
      totals: { plans: plans.length, tasks, closed: 0, open: tasks },
      streams: [],
      warnings: [],
    }),
    tab: options.tab ?? null,
  })
}

/**
 * wideStream is a document of **one stream whose middle level is wider than a
 * row**: one task, `count` tasks that wait on it, and one task that waits on the
 * first of those. Level 1 therefore holds `count` cards, which is a level the
 * engine must be made to stack rather than to draw in one line.
 */
function wideStream(count: number): GraphModel {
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
          id: 'plans/2026-11-19-wide',
          artifact: 'docs/plans/2026-11-19-wide.graph.json',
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

/** lastAsk is the graph of the layout this worker was asked for last, and so
 * what a reply to that ask has to cover. */
function lastAsk(worker: FakeWorker): LayoutGraph {
  const asked = worker.asked[worker.asked.length - 1]
  if (asked === undefined) throw new Error('this worker was asked for no layout')
  return asked.graph
}

/** placed is a reply the client accepts for one stream's own graph: every node
 * of it at a fixed coordinate, and every edge routed with no sections. It is
 * built from the ask rather than from the model, because a picture is one ask
 * per stream and each ask is about a different graph. */
function placed(graph: LayoutGraph): unknown {
  return {
    children: graph.children.map((child, index) => ({ ...child, x: 0, y: index * 10 })),
    edges: graph.edges.map((edge) => ({ id: edge.id, sections: [] })),
  }
}

/** settle asks for `value`'s picture and answers every stream the worker was
 * actually asked about, with the graph that ask carried: a stream whose
 * structure is cached posts nothing, and which streams those are is the cache's
 * business and not something a reply can be built from the model for.
 *
 * A reply to a layout nobody asked for would drop the worker, so the asks are
 * answered as they were posted and no other reply is sent. */
async function settle(worker: FakeWorker, layout: GraphLayout, value: GraphModel): Promise<Positions> {
  const before = worker.asked.length
  const pending = layout.positions(value)
  for (const ask of worker.asked.slice(before)) worker.answerTo(ask.id, placed(ask.graph))
  return pending
}

/** orthogonal asserts a run of points is a set of horizontal and vertical
 * segments: one coordinate at a time, never both and never neither. */
function orthogonal(points: readonly Point[]): void {
  for (let at = 0; at + 1 < points.length; at += 1) {
    const one = points[at]
    const two = points[at + 1]
    if (one === undefined || two === undefined) throw new Error('a point went missing')
    expect(
      (one.x === two.x) !== (one.y === two.y),
      `the segment from ${JSON.stringify(one)} to ${JSON.stringify(two)} is neither horizontal nor vertical`,
    ).toBe(true)
  }
}

describe('the graph model', () => {
  it('reads the fixture into columns, boxes, nodes and edges', () => {
    const all = model(null)
    // The tab order is the plan entry's: the catalogue's streams, then the plans
    // that name no stream, then All.
    expect(all.tabs.map((option) => option.tab)).toEqual([STREAM, '', null])
    expect(all.columns.map((column) => column.stream)).toEqual([STREAM, ''])
    expect(all.tab).toBeNull()
    expect(all.notShown).toBe(0)
    expect(all.columns[0]?.label).toEqual({ ok: true, text: STREAM, flags: [] })

    const plan = all.columns[0]?.plans[0]
    expect(text(plan?.title)).toBe('Example graph')
    // A finished release is a chip along the top and an open one is a box, and
    // this fixture has no finished release.
    expect(plan?.releases.map((release) => release.version)).toEqual(['1.4.0', '1.5.0'])
    expect(all.chips).toEqual([])

    const box = plan?.releases[0]
    expect(text(box?.heading.stream)).toBe(STREAM)
    expect(text(box?.heading.name)).toBe('Examplefruit')
    expect(text(box?.heading.version)).toBe('1.4.0')
    // The bar's two figures are the decoder's readings, so a release the
    // document carries no counter for draws `n/a` and never `0 of 0`.
    expect(box?.done.state).toBe('measured')
    expect(box?.done.value).toBe(1)
    expect(box?.total.value).toBe(3)

    // Nodes are ordered by level and then by id, so the graph is drawn in one
    // order whatever order the document listed them in.
    expect(plan?.nodes.map((node) => node.id)).toEqual([
      'task-one',
      'task-four',
      'task-three',
      'task-two',
      'task-five',
      'task-six',
    ])
    // Both ends of every edge are in this read, so all four are drawn; `from` is
    // the task that is needed and `to` the task that needs it.
    expect(plan?.edges).toEqual([
      { from: 'task-five', to: 'task-six', crossRelease: false, critical: false },
      { from: 'task-one', to: 'task-two', crossRelease: false, critical: true },
      { from: 'task-three', to: 'task-five', crossRelease: true, critical: false },
      { from: 'task-two', to: 'task-five', crossRelease: true, critical: false },
    ])
  })

  it('draws a finished release as a chip grouped by stream, and leaves the boxes open ones', () => {
    // A finished release is a hundred finished tasks nobody wants drawn, so it
    // leaves the plan's boxes and joins its stream's chips -- and the two lists
    // are complements of one another, never both and never neither.
    const finished = built(['plans', 0, 'releases', 0, 'finished'], true)
    expect(finished.columns[0]?.plans[0]?.releases.map((release) => release.version)).toEqual(['1.5.0'])
    expect(finished.chips.map((group) => group.stream)).toEqual([STREAM])
    expect(finished.chips[0]?.label).toEqual({ ok: true, text: STREAM, flags: [] })
    expect(finished.chips[0]?.chips.map((chip) => chip.version)).toEqual(['1.4.0'])
    // A chip carries the same heading a box would, so a screen draws one with
    // the other's code.
    expect(text(finished.chips[0]?.chips[0]?.heading.name)).toBe('Examplefruit')
    // The second plan's release list is empty and the first plan's `finished`
    // flag stays false, so the unmarked case is still all boxes.
    expect(model(null).chips).toEqual([])
  })

  it('draws an edge only between two nodes this read carries, and counts the rest', () => {
    // A needed task the plan does not have is a dependency the picture cannot
    // draw, and it is counted rather than dropped in silence.
    const missing = built(['plans', 0, 'nodes', 1, 'needs'], ['task-one', 'task-absent'])
    expect(missing.columns[0]?.plans[0]?.edges).toEqual([
      { from: 'task-five', to: 'task-six', crossRelease: false, critical: false },
      { from: 'task-one', to: 'task-two', crossRelease: false, critical: true },
      { from: 'task-three', to: 'task-five', crossRelease: true, critical: false },
      { from: 'task-two', to: 'task-five', crossRelease: true, critical: false },
    ])
    expect(missing.columns[0]?.plans[0]?.notShown).toBe(1)
    // The node keeps the dependency it was told about even when nothing is drawn
    // for it: a screen names it, and the model never invents a node for it.
    expect(nodeOf(missing, 'task-two')?.needs).toEqual(['task-one', 'task-absent'])
  })

  it('reads a state word from the state, the stage and the critical path', () => {
    const table: readonly (readonly [Parameters<typeof stateWords>[0], readonly string[]])[] = [
      [{ state: 'running', stage: 'implement', mark: '', critical: false }, ['implementing']],
      [{ state: 'running', stage: 'review_first', mark: '', critical: false }, ['in review']],
      [{ state: 'running', stage: 'review', mark: '', critical: false }, ['in review']],
      [{ state: 'running', stage: 'fix', mark: '', critical: false }, ['fixing']],
      // A live run in no stage a person watches -- `plan`, `bootstrap`,
      // `check`, `finalize` -- and one that has not reached a stage at all.
      [{ state: 'running', stage: '', mark: '', critical: false }, ['queued']],
      [{ state: 'running', stage: 'finalize', mark: '', critical: false }, ['queued']],
      [{ state: 'done', stage: '', mark: '', critical: false }, ['done']],
      [{ state: 'cancelled', stage: '', mark: '', critical: false }, ['halted']],
      [{ state: 'blocked', stage: '', mark: '', critical: false }, ['blocked']],
      [{ state: 'ready', stage: '', mark: '', critical: false }, ['ready']],
      [{ state: 'not-started', stage: '', mark: '', critical: false }, ['waiting']],
      // The critical path is a second word beside the first, never a
      // replacement for it.
      [{ state: 'ready', stage: '', mark: '', critical: true }, ['ready', 'critical']],
      [{ state: 'running', stage: 'fix', mark: '', critical: true }, ['fixing', 'critical']],
    ]
    for (const [state, words] of table) {
      expect(stateWords(state), `${state.state}/${state.stage}`).toEqual(words)
    }
    // A mark is drawn beside the word and never renames one: a `done` task whose
    // merge is unknown stays `done`.
    expect(stateWords({ state: 'done', stage: '', mark: 'merge unknown', critical: false })).toEqual(['done'])
  })

  it('answers for every state the document can carry, and never with a word outside the list', () => {
    // Every member of `PLAN_STATES`, so a seventh state added there without a
    // word here fails a test rather than drawing a node in silence.
    for (const state of PLAN_STATES) {
      const words = stateWords({ state, stage: 'implement', mark: '', critical: false })
      expect(words, state).toHaveLength(1)
      for (const word of words) expect(STATE_WORDS, state).toContain(word)
    }
    // Every state, every stage a runner writes, both criticalities: the words
    // produced are the whole list except `stuck`, which no plan node reaches.
    const stages = ['', 'plan', 'bootstrap', 'implement', 'review_first', 'review', 'fix', 'check', 'finalize']
    const produced = new Set<string>()
    for (const state of PLAN_STATES) {
      for (const stage of stages) {
        for (const critical of [false, true]) {
          for (const word of stateWords({ state, stage, mark: 'merge unknown', critical })) produced.add(word)
        }
      }
    }
    expect([...produced].sort()).toEqual([...STATE_WORDS].filter((word) => word !== 'stuck').sort())
  })

  it('drops and counts every node past a plan bound', () => {
    const base = rawNodes(rawPlan(0))[0]
    if (base === undefined) throw new Error('the fixture has no node to build from')
    const many = Array.from({ length: GRAPH_MAX_NODES_PER_PLAN + 3 }, (_unused, index) => ({
      ...base,
      id: `task-${String(index)}`,
      needs: [],
    }))
    const bounded = built(['plans', 0, 'nodes'], many)
    expect(bounded.columns[0]?.plans[0]?.nodes).toHaveLength(GRAPH_MAX_NODES_PER_PLAN)
    expect(bounded.columns[0]?.plans[0]?.notShown).toBe(3)
  })

  it('drops and counts every node past the bound on the model, not just on one plan', () => {
    const base = rawPlan(1)
    const node = rawNodes(base)[0]
    if (node === undefined) throw new Error('the fixture has no second plan')
    const perPlan = GRAPH_MAX_NODES / GRAPH_MAX_NODES_PER_PLAN
    const plans = Array.from({ length: perPlan + 1 }, (_unused, plan) => ({
      ...base,
      id: `plan-${String(plan)}`,
      nodes: Array.from({ length: GRAPH_MAX_NODES_PER_PLAN }, (_each, index) => ({
        ...node,
        id: `task-${String(index)}`,
        needs: [],
      })),
    }))
    const bounded = built(['plans'], plans)
    const column = bounded.columns[0]
    expect(column?.plans).toHaveLength(perPlan + 1)
    for (const filled of column?.plans.slice(0, perPlan) ?? []) {
      expect(filled.nodes).toHaveLength(GRAPH_MAX_NODES_PER_PLAN)
    }
    // The model's whole budget is spent by the first plans, so the last one
    // keeps nothing and says so.
    expect(column?.plans[perPlan]?.nodes).toHaveLength(0)
    expect(column?.plans[perPlan]?.notShown).toBe(GRAPH_MAX_NODES_PER_PLAN)
    expect(bounded.notShown).toBe(GRAPH_MAX_NODES_PER_PLAN)
  })

  it('drops and counts every plan past its bound, and every dependency past the fan-in bound', () => {
    const base = rawPlan(1)
    const plans = Array.from({ length: GRAPH_MAX_PLANS + 2 }, (_unused, index) => ({
      ...base,
      id: `plan-${String(index)}`,
    }))
    const bounded = built(['plans'], plans)
    expect(bounded.columns[0]?.plans).toHaveLength(GRAPH_MAX_PLANS)
    expect(bounded.notShown).toBe(2)

    const needs = Array.from({ length: GRAPH_MAX_NEEDS + 4 }, (_unused, index) => `task-${String(index)}`)
    const wide = built(['plans', 0, 'nodes', 0, 'needs'], needs)
    expect(nodeOf(wide, 'task-one')?.needs).toHaveLength(GRAPH_MAX_NEEDS)
    // None of those ids is a node of the plan, so each of the 32 kept ones is a
    // dependency the picture does not draw and each of the 4 dropped ones is one
    // the model did not carry: 36 in all.
    expect(wide.columns[0]?.plans[0]?.notShown).toBe(GRAPH_MAX_NEEDS + 4)
  })

  it('cuts a long title at the code-point bound and never splits a surrogate pair', () => {
    // An astral character: **two UTF-16 units and one code point**, which is the
    // pair a `slice` on the string would split -- a `slice(0, 200)` would take
    // 100 of these and leave the last one's high half behind. A BMP character
    // would satisfy every assertion below without the code-point iteration
    // `cutTitle` does, which is why this test is built from one of these.
    const astral = '\u{1F600}'
    expect(astral).toHaveLength(2)
    const title = astral.repeat(GRAPH_MAX_TITLE_CODE_POINTS + 10)
    const cut = nodeOf(built(['plans', 0, 'nodes', 0, 'title'], title), 'task-one')?.title
    expect(cut?.ok).toBe(true)
    const drawn = text(cut)
    expect([...drawn]).toHaveLength(GRAPH_MAX_TITLE_CODE_POINTS + 1)
    expect(drawn.endsWith('…')).toBe(true)
    expect(drawn.slice(0, -1)).toBe(astral.repeat(GRAPH_MAX_TITLE_CODE_POINTS))
    // Every code point is one of the two the title is made of: a cut through the
    // middle of a pair would leave a lone half, which is a string no screen
    // draws and no JSON round-trip keeps.
    const lone = /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/
    expect(lone.test(drawn)).toBe(false)
    expect(drawn.includes('�')).toBe(false)
    // A title inside the bound is drawn whole and unmarked.
    const short = nodeOf(built(['plans', 0, 'nodes', 0, 'title'], 'a short title'), 'task-one')?.title
    expect(text(short)).toBe('a short title')
  })

  it('draws a hostile title as text, through the sanitizer', () => {
    // Built at run time rather than written as a literal, so this file is not a
    // catalogue of the shapes it refuses.
    const hostile = `<${'script'}>${'alert'}(1)</${'script'}>`
    const drawn = nodeOf(built(['plans', 0, 'nodes', 0, 'title'], hostile), 'task-one')?.title
    expect(drawn?.ok).toBe(true)
    expect(text(drawn)).toBe(hostile)
  })

  it('refuses a run that is not a four-character suffix, and reads one that is', () => {
    const good = nodeOf(model(null), 'task-one')?.run
    expect(good?.ok).toBe(true)
    expect(text(good)).toBe('aa01')
    // The four is the one short-ID rule's own number and not a second copy of it
    // (SR10): the width is `MIN_ENDING`, so a suffix the CLI draws is read here
    // and a longer ending -- which no `plan status` document holds -- is not.
    expect(text(nodeOf(built(['plans', 0, 'nodes', 0, 'run'], 'a'.repeat(MIN_ENDING)), 'task-one')?.run)).toBe(
      'a'.repeat(MIN_ENDING),
    )
    for (const bad of ['20261025-121805-d204', 'aa0', 'aa0!', 'AA01', 'aa 1']) {
      const drawn = nodeOf(built(['plans', 0, 'nodes', 0, 'run'], bad), 'task-one')?.run
      expect(drawn?.ok, bad).toBe(false)
      // A refusal never contains the value it refused.
      expect(drawn?.ok === false ? drawn.reason : '', bad).not.toContain(bad)
    }
    // A task no run joined has no run at all, which is the decoder's empty
    // string and draws as an empty label rather than a refusal.
    const none = nodeOf(built(['plans', 0, 'nodes', 0, 'run'], ''), 'task-one')?.run
    expect(none?.ok).toBe(true)
    expect(text(none)).toBe('')
  })

  it('draws no window card for a task of a full document', () => {
    // The window's two fields are the window's (GW3): a plan document's read is
    // about tasks, and every node it draws is one -- `page` and `expand` null, so
    // nothing here is a control that reads a page, and no id begins with `#` (the
    // window cards' own first character, `WINDOW_DONE_ID`/`WINDOW_MORE_PREFIX`,
    // which no task id's grammar admits).
    const whole = model(null)
    let seen = 0
    for (const column of whole.columns) {
      for (const plan of column.plans) {
        for (const node of plan.nodes) {
          seen += 1
          expect(node.page, node.id).toBeNull()
          expect(node.expand, node.id).toBeNull()
          expect(node.id.startsWith('#'), node.id).toBe(false)
        }
      }
    }
    expect(seen).toBeGreaterThan(0)
  })

  it('narrows to one stream, and falls back to All for a tab the document does not carry', () => {
    const only = model(STREAM)
    expect(only.columns.map((column) => column.stream)).toEqual([STREAM])
    expect(only.tab).toBe(STREAM)
    // The second plan names no stream, so it is not in this picture at all.
    expect(only.columns[0]?.plans.map((plan) => plan.id)).toEqual([DOCUMENT.plans[0]?.id])
    // A tab the catalogue dropped between two reads is All rather than an empty
    // frame: a graph that says "nothing here" about a full document is a lie.
    const stale = model('a-stream-the-catalogue-dropped')
    expect(stale.tab).toBeNull()
    expect(stale.columns.map((column) => column.stream)).toEqual([STREAM, ''])
    // And the no-stream tab narrows to the plans that name none.
    const none = model('')
    expect(none.columns.map((column) => column.stream)).toEqual([''])
    expect(none.columns[0]?.plans.map((plan) => plan.id)).toEqual([DOCUMENT.plans[1]?.id])
  })
})

/**
 * RECORD_RAW is one `graph --json` document of a project whose coordinator has
 * written a roadmap record (GV4.1), as the wire has it: two release boxes, one
 * per stream, six nodes and three edges.
 *
 * **The record's own nodes are the ones that name a plan**, and the document
 * says so the way the CLI does: `plan` is the plan document the task belongs to,
 * `stream` is the lane it is drawn in, `version` is the plan's own target --
 * carried for a task the record draws in no box and `''` for one inside a box,
 * because a box is drawn by its name and the number beside a task in it would
 * read as the box's own (D2114) -- and `release` is the **key** of one of the
 * boxes above, which is what makes the join from a task to its box a join on a
 * key and not on a name. The pull request is the stored view's and names no
 * plan, so it is grouped by the release string its repository wrote, exactly as
 * it was before the record existed.
 *
 * The three edges are the record's own cross-plan ones: `place` waits on a task
 * of the **style** stream in a **finished** box (cross-stream *and*
 * cross-release), `ship` waits on a task of its own stream and its own box (not
 * cross at all), and the third names a task this document does not carry, which
 * is the edge that must draw nothing rather than a marker with no end.
 */
const RECORD_NODES: readonly Record<string, unknown>[] = [
  recordNode('plans/style/paint', 'style', 'release-style-mango', '', 'done', 'paint the banner'),
  recordNode('plans/cli/place', 'cli', 'release-cli-camel', '', 'waiting', 'place the loader'),
  recordNode('plans/cli/ship', 'cli', 'release-cli-camel', '', 'waiting', 'ship the loader'),
  recordNode('plans/cli/free', 'cli', '', '1.6.0', 'waiting', 'free the loader'),
  { ...recordNode('plans/gone/left', 'cli', 'release-cli-camel', '', '', 'the id the record left behind'), dangling: true },
  {
    key: 'coordinator:acme/widgets#42',
    source: 'coordinator',
    kind: 'pull_request',
    id: 'acme/widgets#42',
    title: 'Tidy the widget loader',
    repo: 'acme/widgets',
    state: 'open',
    release: 'v1.4.0',
    updated: null,
  },
]

const RECORD_RAW: Readonly<Record<string, unknown>> = {
  version: GRAPH_DOCUMENT_VERSION,
  stream_id: '',
  seq: 0,
  generated_at: '2026-11-11T09:00:00Z',
  sources: [{ source: 'coordinator', state: 'up', as_of: '2026-11-11T08:00:00Z', reason: '' }],
  releases: [
    { key: 'release-cli-camel', stream: 'cli', id: 'v1.5.0', name: 'Camel', state: 'open', order: 2 },
    { key: 'release-style-mango', stream: 'style', id: 'v1.4.0', name: 'Mango', state: 'finished', order: 1 },
  ],
  nodes: RECORD_NODES,
  edges: [
    {
      from: 'coordinator:plans/cli/place',
      to: 'coordinator:plans/style/paint',
      kind: 'depends_on',
    },
    { from: 'coordinator:plans/cli/ship', to: 'coordinator:plans/cli/place', kind: 'depends_on' },
    { from: 'coordinator:plans/cli/place', to: 'coordinator:plans/cli/a-task-no-plan-carries', kind: 'depends_on' },
  ],
  warnings: [],
}

/** recordNode is one task of the record's own shape: a qualified id, the plan it
 * belongs to, the stream it is in, the box it is in (the key above, or `''` for
 * a task nobody has placed), the plan's version -- `''` wherever the record
 * draws the task in a box, which is where the CLI writes no number -- and the
 * state the plan wrote. */
function recordNode(
  id: string,
  stream: string,
  release: string,
  version: string,
  state: string,
  title: string,
): Record<string, unknown> {
  const plan = id.slice(0, id.lastIndexOf('/'))
  return {
    key: `coordinator:${id}`,
    source: 'coordinator',
    kind: 'task',
    id,
    title,
    repo: '',
    state,
    release,
    updated: null,
    plan,
    stream,
    version,
  }
}

/** recordDocument is RECORD_RAW through the real decoder: the scope model is a
 * function of the decoded view, exactly as the plan's is. */
function recordDocument(raw: Readonly<Record<string, unknown>> = RECORD_RAW): GraphView {
  const result = decodeGraphDocument(raw, 'graph.read')
  if (!result.ok) throw new Error(result.skew.because)
  return result.value
}

/** laneIn is one lane of a scope model, by its stream. */
function laneIn(value: ScopeModel, stream: string): ScopeLane {
  const lane = value.lanes.find((each) => each.stream === stream)
  if (lane === undefined) throw new Error(`the scope drew no lane for ${stream}`)
  return lane
}

/** scopeNodeIn is one drawn node of a scope model, by its key, wherever it was
 * drawn -- a record task is in a lane and a stored-view record in a release
 * group, and a test that looked in one of the two would find the other. */
function scopeNodeIn(value: ScopeModel, key: string): ScopeNode {
  const drawn = [
    ...value.lanes.flatMap((lane) => [...lane.boxes.flatMap((box) => box.nodes), ...lane.unassigned]),
    ...value.releases.flatMap((release) => release.nodes),
  ]
  const found = drawn.find((node) => node.key === key)
  if (found === undefined) throw new Error(`the scope drew no node for ${key}`)
  return found
}

describe('the coordinator scope over the roadmap record (GV4.1)', () => {
  it('draws a release box per stream, and the tasks the record placed in them', () => {
    const scope = buildScopeModel(recordDocument())

    // Two lanes, in the order the document listed their tasks: the stream is a
    // key the model joins on, and the name a reader sees is the `Sanitized`
    // heading beside it.
    expect(scope.lanes.map((lane) => lane.stream)).toEqual(['style', 'cli'])
    expect(scope.lanes.map((lane) => text(lane.heading))).toEqual(['style', 'cli'])

    // A box is the record's own document: its name is its heading, its state is
    // the record's word drawn as a word, and its tasks are inside it.
    const cli = laneIn(scope, 'cli')
    expect(cli.boxes.map((box) => box.key)).toEqual(['release-cli-camel'])
    expect(cli.boxes.map((box) => text(box.heading))).toEqual(['Camel'])
    expect(cli.boxes.map((box) => text(box.state))).toEqual(['open'])
    expect(cli.boxes[0]?.nodes.map((node) => node.key)).toEqual([
      'coordinator:plans/cli/place',
      'coordinator:plans/cli/ship',
      'coordinator:plans/gone/left',
    ])
    // The plan is what marks a node as the record's, and the two other members
    // the record wrote about it are carried raw for the drawing to join on.
    const place = scopeNodeIn(scope, 'coordinator:plans/cli/place')
    expect([place.plan, place.stream, place.release]).toEqual(['plans/cli', 'cli', 'release-cli-camel'])
    // A second stream is a lane of its own, with its own box.
    const style = laneIn(scope, 'style')
    expect(style.boxes.map((box) => text(box.heading))).toEqual(['Mango'])
    expect(style.boxes.map((box) => text(box.state))).toEqual(['finished'])

    // The stored view's own record names no plan, so it is grouped as it always
    // was: by the release string its repository wrote, and not by a box.
    expect(scope.releases.map((release) => release.release)).toEqual(['v1.4.0'])
    expect(scopeNodeIn(scope, 'coordinator:acme/widgets#42').plan).toBe('')
  })

  it('draws a task nobody placed in its stream’s unassigned group, with the plan’s version marked', () => {
    const scope = buildScopeModel(recordDocument())
    const cli = laneIn(scope, 'cli')

    // D2114: the record writes no document for an unplaced task, so a drawing
    // that only had boxes would drop every task a person has not moved yet.
    expect(cli.unassigned.map((node) => node.key)).toEqual(['coordinator:plans/cli/free'])
    expect(text(cli.unassignedHeading)).toBe(GRAPH_SCOPE_UNASSIGNED)
    // The version beside it is the **plan's own target** and not a release the
    // record holds it in -- a box carries a name and no version, so the two are
    // never matched -- and the mark is what says whose number it is.
    const free = cli.unassigned[0]
    expect(text(free?.version)).toBe('1.6.0')
    // A task the record **is** drawn in a box carries no version at all: the box
    // answers for it with a name and a state, and the plan's target beside it
    // would read as the box's own -- the match D2114 refuses, and why the CLI
    // writes the number only for a task in no box.
    expect(scopeNodeIn(scope, 'coordinator:plans/cli/place').version).toBeNull()
    // And a task the plan gave no version says nothing rather than `undefined`.
    expect(scopeNodeIn(scope, 'coordinator:plans/gone/left').version).toBeNull()
  })

  it('marks a dangling endpoint, and draws it in its real box', () => {
    const scope = buildScopeModel(recordDocument())

    // D2115: the record holds an edge for an id no plan document carries, and
    // the id is drawn -- in the box its own `release` names, which the document
    // does carry -- with the record's own word for the state it is in.
    const left = scopeNodeIn(scope, 'coordinator:plans/gone/left')
    expect(text(left.dangling)).toBe(GRAPH_SCOPE_DANGLING)
    expect(left.dangling?.ok).toBe(true)
    expect(left.stream).toBe('cli')
    expect(laneIn(scope, 'cli').boxes[0]?.nodes.map((node) => node.key)).toContain('coordinator:plans/gone/left')
    // A task the record is happy with carries no mark at all.
    expect(scopeNodeIn(scope, 'coordinator:plans/cli/place').dangling).toBeNull()
  })

  it('draws a cross-plan edge as the marker its task carries, and counts the ones it cannot', () => {
    const scope = buildScopeModel(recordDocument())

    // **The red step.** Before this change a document with a cross-plan edge
    // drew the tasks and no edge at all: the record's edges are between its own
    // tasks, and a drawing that showed one stream at a time could not show them
    // as lines. Each is the marker its *needing* task carries, spelling the
    // stream and the box the needed task is in.
    const place = scopeNodeIn(scope, 'coordinator:plans/cli/place')
    expect(place.needs.map((need) => need.key)).toEqual(['coordinator:plans/style/paint'])
    expect(text(place.needs[0]?.label)).toBe(`${GRAPH_SCOPE_NEEDS} style${GRAPH_SCOPE_SEPARATOR}Mango`)
    // The two ends are in different streams **and** different boxes, which is
    // the case a lane drawing cannot show on its own.
    expect(place.needs.map((need) => need.cross)).toEqual([true])
    // A dependency inside one stream and one box is a marker too, and it is not
    // cross: what tells the drawing to draw it faintly is false here.
    const ship = scopeNodeIn(scope, 'coordinator:plans/cli/ship')
    expect(text(ship.needs[0]?.label)).toBe(`${GRAPH_SCOPE_NEEDS} cli${GRAPH_SCOPE_SEPARATOR}Camel`)
    expect(ship.needs.map((need) => need.cross)).toEqual([false])
    // The other end of a marker is drawn even when the marker's own task is not
    // the one the tab shows: that is what makes the marker survive the stream
    // filter instead of being a line that leaves the frame.
    expect(scopeNodeIn(scope, 'coordinator:plans/style/paint').needs).toEqual([])
    // An edge whose other end this document does not carry draws nothing: there
    // is no marker a reader could act on, and the task it names is not a node.
    expect(place.needs).toHaveLength(1)
  })

  it('names the marker’s box by the box’s own name and never by its key', () => {
    // A task's `release` is the box's **key** -- `coordinator.ReleaseID` hashes
    // two strings into one, so the key is a hash and nothing a reader could
    // read (D2113), and a marker built from the task's own field would draw 64
    // hex characters in the middle of a sentence. The name comes from the box.
    expect(text(scopeNodeIn(buildScopeModel(recordDocument()), 'coordinator:plans/cli/place').needs[0]?.label)).toBe(
      `${GRAPH_SCOPE_NEEDS} style${GRAPH_SCOPE_SEPARATOR}Mango`,
    )
    // And where the document carries no box for the key the task names -- a read
    // that could not decode it, or a box the record dropped -- the marker is the
    // console's own word for a task nobody has placed rather than the hash.
    const noBoxes = buildScopeModel(recordDocument({ ...RECORD_RAW, releases: [] }))
    expect(text(scopeNodeIn(noBoxes, 'coordinator:plans/cli/place').needs[0]?.label)).toBe(
      `${GRAPH_SCOPE_NEEDS} style${GRAPH_SCOPE_SEPARATOR}${GRAPH_SCOPE_UNASSIGNED}`,
    )
  })

  it('draws the record’s streams as tabs, and narrows to one of them', () => {
    const scope = buildScopeModel(recordDocument())

    // The filter is the record's own streams, and `All` is always one of them
    // (`buildGraphModel`'s rule): a document with no stream draws no filter at
    // all, which is what keeps a scope read before the record existed drawing
    // exactly the picture it always drew.
    expect(scope.tabs.map((option) => [option.tab, text(option.label)])).toEqual([
      ['style', 'style'],
      ['cli', 'cli'],
      [null, 'All'],
    ])
    expect(scope.tab).toBeNull()

    const narrowed = buildScopeModel(recordDocument(), null, 'style')
    expect(narrowed.lanes.map((lane) => lane.stream)).toEqual(['style'])
    expect(narrowed.tab).toBe('style')
    // The stored view's group is not a stream and is drawn under every tab: it
    // is the project's own records and not the record's plan.
    expect(narrowed.releases.map((release) => release.release)).toEqual(['v1.4.0'])
    // A stream the document does not carry is All rather than an empty frame.
    expect(buildScopeModel(recordDocument(), null, 'a-stream-the-record-dropped').tab).toBeNull()
    expect(buildScopeModel(recordDocument(), null, 'a-stream-the-record-dropped').lanes).toHaveLength(2)

    // A document from a CLI before these members existed carries no box, no
    // `plan` and no `stream`, and it draws exactly the picture it drew before the
    // record did: every node of it is the stored view's, in a release group and
    // with no lane, no tab and no marker.
    const older = buildScopeModel(
      recordDocument({
        ...RECORD_RAW,
        releases: [],
        edges: [],
        nodes: RECORD_NODES.filter((node) => !('plan' in node)),
      }),
    )
    expect(older.lanes).toEqual([])
    expect(older.tabs).toEqual([])
    expect(older.releases.map((release) => release.release)).toEqual(['v1.4.0'])
    expect(scopeNodeIn(older, 'coordinator:acme/widgets#42').needs).toEqual([])
  })

  it('draws a box the record holds with no task in it, in the record’s own order', () => {
    // A lane and its boxes come from the record's own releases and not from the
    // tasks that landed in them (D2113): a drawing seeded from the nodes alone
    // would lose a release nobody has been placed in, and a stream whose every
    // box is empty would vanish -- lane, tab and all -- leaving the screen to say
    // the scope has nothing to draw about a project whose record is full.
    const scope = buildScopeModel(
      recordDocument({
        ...RECORD_RAW,
        releases: [
          { key: 'release-cli-camel', stream: 'cli', id: 'v1.5.0', name: 'Camel', state: 'open', order: 2 },
          { key: 'release-cli-badger', stream: 'cli', id: 'v1.4.0', name: 'Badger', state: 'finished', order: 1 },
          { key: 'release-mobile-robin', stream: 'mobile', id: 'v0.3.0', name: 'Robin', state: 'open', order: 3 },
        ],
        nodes: [recordNode('plans/cli/place', 'cli', 'release-cli-camel', '1.6.0', 'waiting', 'place the loader')],
      }),
    )

    // The record's `order` is the order its boxes are drawn in, and never the
    // order the document happened to list them in: Badger is listed second and is
    // drawn first, whatever array the two arrived in.
    const cli = laneIn(scope, 'cli')
    expect(cli.boxes.map((box) => [text(box.heading), text(box.state)])).toEqual([
      ['Badger', 'finished'],
      ['Camel', 'open'],
    ])
    // An empty box is drawn and holds nothing, which is the fact a reader acts
    // on: the release is open and no task is in it.
    expect(cli.boxes[0]?.nodes).toEqual([])
    expect(cli.boxes[1]?.nodes.map((node) => node.key)).toEqual(['coordinator:plans/cli/place'])
    // A stream whose only box holds no task is a lane and a tab of its own.
    expect(scope.lanes.map((lane) => lane.stream)).toEqual(['cli', 'mobile'])
    expect(laneIn(scope, 'mobile').boxes.map((box) => box.nodes)).toEqual([[]])
    expect(scope.tabs.map((option) => option.tab)).toEqual(['cli', 'mobile', null])
    // An empty box is not an unassigned task: the console's own word is for a
    // task the record has placed nowhere, and no task is here to draw in it.
    expect(laneIn(scope, 'cli').unassigned).toEqual([])
    expect(laneIn(scope, 'mobile').unassigned).toEqual([])
  })
})

describe('the graph layout cache', () => {
  it('lays a stream out once, and again only when that stream’s structure changes', async () => {
    // **The red step.** This is the claim the whole cache is for: a watch frame
    // that changed a node's state or stage is not a reason to send a stream to
    // the engine again -- the boxes have not moved. The key is a stream's, so the
    // runs a picture costs are its streams, one each.
    const { worker, layout } = layoutWith()
    const before = model(null)
    expect(before.columns).toHaveLength(2)
    await settle(worker, layout, before)
    expect(worker.placements).toBe(2)

    // The same structure with drawn words changed: `task-two` goes from
    // `running`/`implement` to `done`, and `task-three` from `ready` to
    // `blocked`. Nothing an engine can see has moved.
    const changed = built(['plans', 0, 'nodes', 1, 'state'], 'done')
    const recoded = built(['plans', 0, 'nodes', 2, 'state'], 'blocked')
    expect(structureHash(streamOf(changed, 0))).toBe(structureHash(streamOf(before, 0)))
    expect(structureHash(streamOf(recoded, 0))).toBe(structureHash(streamOf(before, 0)))
    expect(nodeOf(changed, 'task-two')?.words).toEqual(['done', 'critical'])
    expect(nodeOf(recoded, 'task-three')?.words).toEqual(['blocked'])
    await settle(worker, layout, changed)
    await settle(worker, layout, recoded)
    expect(worker.placements).toBe(2)

    // ...and a structure that did change is laid out: `task-six` gains a
    // dependency on `task-three`, which is an edge the engine has to route. The
    // change is one stream's, so one run is added and the stream beside it keeps
    // the positions it was already given -- the key follows the run.
    const edgeAdded = built(['plans', 0, 'nodes', 5, 'needs'], ['task-three', 'task-five'])
    expect(structureHash(streamOf(edgeAdded, 0))).not.toBe(structureHash(streamOf(before, 0)))
    expect(structureHash(streamOf(edgeAdded, 1))).toBe(structureHash(streamOf(before, 1)))
    await settle(worker, layout, edgeAdded)
    expect(worker.placements).toBe(3)
  })

  it('does not keep a layout the worker refused', async () => {
    const { worker, layout } = layoutWith()
    // One stream, so the refusal is one stream's and the ask after it is that
    // stream's again.
    const value = model('')
    expect(value.columns).toHaveLength(1)
    const refused = layout.positions(value)
    worker.answer({ children: [{ id: 'nowhere', x: 0, y: 0, width: 1, height: 1 }], edges: [] })
    await expect(refused).rejects.toThrow(/did not ask about/)
    // A layout that was refused has not been laid out, so the next ask goes back
    // to the worker rather than getting the rejection again.
    const again = layout.positions(value)
    expect(worker.placements).toBe(2)
    worker.answer(placed(lastAsk(worker)))
    await expect(again).resolves.toBeTruthy()
  })

  it('lays a picture out once, and a second read of it lays nothing out', async () => {
    // **One run per stream is the whole cost of a picture, and only the first
    // time.** The bound is flat and as wide as a model can be
    // (`GRAPH_MAX_PLANS`), so every stream of the read stays in the cache however
    // narrow the read before it was: a picture is laid out when it is first read
    // and never again while a person stays on it. The widest picture a model can
    // hold is the last case: it is one entry per stream, exactly the bound.
    for (const count of [9, 25, GRAPH_MAX_PLANS]) {
      const { worker, layout } = layoutWith()
      const value = manyStreams(count)
      expect(value.columns, `the document of ${String(count)} streams read as fewer`).toHaveLength(count)
      await settle(worker, layout, value)
      expect(worker.placements).toBe(count)

      // The same model again: one run per stream is what a picture of `count`
      // streams costs the first time, and nothing at all the second.
      const before = worker.placements
      await settle(worker, layout, value)
      expect(
        worker.placements,
        `a second read of a ${String(count)}-stream picture asked the worker again`,
      ).toBe(before)
    }
  })

  it('evicts once the read is over, so only a stream that changed costs a run', async () => {
    // **The eviction is the read's, not the stream's.** It used to run inside
    // the read, between two streams of one picture: the first stream a miss adds
    // trimmed the cache to the bound, and on a picture one stream narrower than
    // the last the oldest entries were the ones this read had not reached yet --
    // so the stream about to be asked for was evicted before it was asked for,
    // every stream after that was evicted by the stream before it, and a read
    // that should cost one run laid the whole picture out again. Evicting once,
    // after the pass, leaves every entry the pass made or found the most recent:
    // the oldest-first eviction then takes the stream that is gone and the
    // streams that changed, and nothing the picture still wants. The bound being
    // flat and as wide as a model can be, none of the pictures below is wide
    // enough to make that eviction bite.
    for (const count of [10, 25, 60]) {
      const { worker, layout } = layoutWith()
      await settle(worker, layout, manyStreams(count))
      expect(worker.placements).toBe(count)

      // The last stream gone, and the first stream of what is left is a plan the
      // engine has not placed: exactly that one stream is laid out again.
      const before = worker.placements
      await settle(worker, layout, manyStreams(count - 1, { edited: [0] }))
      expect(
        worker.placements - before,
        `a ${String(count)}-stream picture, one stream narrower and one changed, was laid out again`,
      ).toBe(1)

      // Two streams of the same picture changed at once: two runs, one per
      // changed stream, and the streams that did not change are neither of them.
      const two = worker.placements
      await settle(worker, layout, manyStreams(count, { edited: [1, 2] }))
      expect(worker.placements - two, 'two changed streams were not two runs').toBe(2)

      // A picture a stream wider, and then the one before it: the read that goes
      // back is a read of entries it still holds, so the added stream is the
      // only one that can cost a run -- and going back costs none at all.
      await settle(worker, layout, manyStreams(count + 1))
      const widened = worker.placements
      await settle(worker, layout, manyStreams(count))
      expect(
        worker.placements - widened,
        `going back to the ${String(count)}-stream picture was laid out again`,
      ).toBe(0)
    }
  })

  it('never evicts a stream the picture has not reached yet', async () => {
    // **Evicting once, after the pass, is what the pass's own hits protect.** A
    // read walks its streams in the model's order, so an entry it holds but has
    // not reached yet is still where the read before left it -- at the head, if
    // it is the oldest entry there is. An eviction between two streams of one
    // picture lets the first miss of the read take that entry, and the read that
    // should cost one run lays its second stream out again. A wide bound does not
    // prevent that on its own: the bound has to be reached *after* the pass and
    // not during it.
    const { worker, layout } = layoutWith()
    await settle(worker, layout, manyStreams(GRAPH_MAX_PLANS))
    expect(worker.placements).toBe(GRAPH_MAX_PLANS)

    // The cache is full, so the one new stream of the next read is one entry over
    // the bound, and stream 0 -- which follows it in the picture's order -- is
    // the oldest entry, and so the one an eviction during the pass would take.
    const picture = manyStreams(GRAPH_MAX_PLANS + 1, { streams: [GRAPH_MAX_PLANS, 0] })
    expect(picture.columns.map((column) => column.stream)).toEqual([
      `stream-${String(GRAPH_MAX_PLANS)}`,
      'stream-0',
    ])
    const before = worker.placements
    await settle(worker, layout, picture)
    expect(
      worker.placements - before,
      'the stream the read had not reached yet was laid out again',
    ).toBe(1)
  })

  it('reads one stream’s tab and goes back to All without laying anything out again', async () => {
    // **A read narrower than the cache is not a reason to forget the wider
    // picture.** The eviction is the read's and runs to the read's own bound, so
    // it used to trim the cache to the width of whatever was asked for last: a
    // one-stream tab left one entry of a twenty-five-stream picture, and going
    // back to All laid the other twenty-four out again -- moving between tabs
    // being the one thing a cache over streams is most obviously for. A flat
    // bound, as wide as a model can be, makes a narrower read evict nothing.
    const { worker, layout } = layoutWith()
    const all = manyStreams(25)
    expect(all.columns).toHaveLength(25)
    await settle(worker, layout, all)
    expect(worker.placements).toBe(25)

    const one = manyStreams(25, { tab: 'stream-0' })
    expect(one.columns, 'the tab did not read as one stream').toHaveLength(1)
    const tabbed = worker.placements
    await settle(worker, layout, one)
    expect(worker.placements, 'a one-stream tab was laid out').toBe(tabbed)

    const back = worker.placements
    await settle(worker, layout, all)
    expect(worker.placements, 'going back to All laid streams out again').toBe(back)
  })

  it('reads a narrower picture between two reads of a wider one without laying anything out again', async () => {
    // The same rule with no tab in it: any read that asks for less than the cache
    // already holds leaves the rest where it is, so the picture it came from is
    // free to come back to.
    const { worker, layout } = layoutWith()
    const wide = manyStreams(20)
    const narrow = manyStreams(18)
    expect(narrow.columns).toHaveLength(18)
    await settle(worker, layout, wide)
    expect(worker.placements).toBe(20)

    const inBetween = worker.placements
    await settle(worker, layout, narrow)
    expect(worker.placements, 'a narrower picture was laid out').toBe(inBetween)

    await settle(worker, layout, wide)
    expect(worker.placements - inBetween, 'the wider picture was laid out again').toBe(0)
  })

  it('keeps a flat GRAPH_MAX_PLANS entries, and evicts the stalest first', async () => {
    // **The bound is flat, and it is the model's own plan bound.** A stream has
    // at least one plan and a model holds at most `GRAPH_MAX_PLANS` plans, so a
    // model never holds more streams than that: at `GRAPH_MAX_PLANS` entries the
    // cache holds every picture the console can draw, and what it does evict is
    // only ever a structure no read has asked about since -- the stream a tab
    // left behind, the plan a task was renamed out of. Oldest-first is what makes
    // that the stalest one and never the stream a person has just been looking
    // at.
    const { worker, layout } = layoutWith()
    const many: GraphModel[] = []
    for (let index = 0; index < 200; index += 1) {
      // One stream each, so one entry each, and two hundred structures no two of
      // which are alike.
      many.push(built(['plans', 0, 'nodes', 0, 'id'], `task-${String(index)}`, STREAM))
    }
    for (const each of many) await settle(worker, layout, each)
    expect(worker.placements).toBe(200)

    // The last `GRAPH_MAX_PLANS` of them are what is held: the newest, and the
    // oldest with room left for it (`200 - GRAPH_MAX_PLANS`).
    const newest = many[199]
    const oldestHeld = many[200 - GRAPH_MAX_PLANS]
    const stale = many[199 - GRAPH_MAX_PLANS]
    if (newest === undefined || oldestHeld === undefined || stale === undefined) throw new Error('no model')
    const held = worker.placements
    await settle(worker, layout, newest)
    await settle(worker, layout, oldestHeld)
    expect(worker.placements, 'an entry the bound holds was laid out again').toBe(held)

    // ...and the one just past them is gone, so the cache is exactly
    // `GRAPH_MAX_PLANS` entries wide and the stalest went first.
    await settle(worker, layout, stale)
    expect(worker.placements, 'the entry just past the bound was not the one evicted').toBe(held + 1)
  })

  it('lays the graph out top to bottom, orthogonally, over the cards’ own box', async () => {
    // **The geometry the redesign's Graph canvas is drawn with, turned on its
    // side** (D2900, 2026-11-18, which reversed step 6a's left-to-right ruling).
    // The picture is read top to bottom -- a task above the tasks that need it --
    // so the layers the engine computes are the rows a reader reads **down**, and
    // it is read the way a page is: the console's own window is wide enough for a
    // row of cards, and the graph is the one screen whose width grows with its
    // data, so the axis it may grow along is the one that scrolls. Its edges are
    // still routed orthogonally rather than as the engine's default splines:
    // a dependency's arrow is read as a line that leaves one card's edge and
    // arrives at another's, and a spline between two boxes is a curve a reader
    // has to follow rather than a run they can see.
    const { worker, layout } = layoutWith()
    await settle(worker, layout, model(null))
    const asks = worker.sent.filter((message) => message['cmd'] === 'layout')
    // One ask per stream, and every one of them carries the whole request: a
    // stream is laid out on its own, so no ask there is left to the engine's
    // defaults.
    expect(asks).toHaveLength(2)
    for (const ask of asks) {
      const options = (ask['layoutOptions'] ?? {}) as Readonly<Record<string, string>>
      expect(options['elk.algorithm']).toBe('layered')
      expect(options['elk.direction']).toBe('DOWN')
      expect(options['elk.edgeRouting']).toBe('ORTHOGONAL')
    }

    // And the box the engine is given is the card the screen draws: 260 x 88,
    // which is the room a wrapped title is measured against.
    const first = asks[0]
    if (first === undefined) throw new Error('the worker was asked for no layout')
    const graph = first['graph'] as LayoutGraph
    expect(graph.children.length).toBeGreaterThan(0)
    for (const child of graph.children) {
      expect([child.width, child.height]).toEqual([GRAPH_NODE_WIDTH, GRAPH_NODE_HEIGHT])
    }
    expect([GRAPH_NODE_WIDTH, GRAPH_NODE_HEIGHT]).toEqual([260, 88])

    // The box size is in the cache key **of every stream** -- each size
    // length-prefixed, the way every part of the hash is written -- so a card
    // that grows is a different structure and no answer laid out for the smaller
    // card is reused.
    const width = String(GRAPH_NODE_WIDTH)
    const height = String(GRAPH_NODE_HEIGHT)
    for (const index of [0, 1]) {
      expect(structureHash(streamOf(model(null), index))).toContain(`${String(width.length)}:${width}`)
      expect(structureHash(streamOf(model(null), index))).toContain(`${String(height.length)}:${height}`)
    }
  })

  it('asks for a wide level stacked as rows, and draws none of the scaffolding', async () => {
    // **A level wider than a row is stacked, and the engine has to be told.**
    // The engine's own width controls do not do this for a top-to-bottom
    // picture: `elk.layered.wrapping` is ignored in that direction, and the
    // bounds the layerer offers (`minWidth`, `coffmanGraham.layerBound`) are
    // loose, so a level of seven cards came back as one row of seven. What the
    // engine does honour is its layering: so this module works out the levels
    // itself, cuts each into rows of `GRAPH_ROW_CARDS`, and chains each row to
    // the one above it, which is what makes the engine's layers those rows. The
    // chain is **scaffolding**: it is in the graph the worker is asked about and
    // in no picture (the assertions below, and `graph.test.ts` over the real
    // engine, are the two halves of that).
    const count = 7
    const value = wideStream(count)
    const stream = streamOf(value, 0)
    const { worker, layout } = layoutWith()
    const positions = await settle(worker, layout, value)
    const ask = worker.asked[0]
    if (ask === undefined) throw new Error('the worker was asked for no layout')

    // The cards are the model's own cards, in the model's own order, and every
    // edge of the stream is still there: the fold adds to the graph and takes
    // nothing out of it.
    const asked = ask.graph
    const plain = graphOf(stream)
    expect(asked.children).toEqual(plain.children)
    for (const edge of plain.edges) expect(asked.edges).toContainEqual(edge)

    // What it adds is the chain: one edge into each card of a row from a card of
    // the row above, and none of them is an edge of any plan -- an edge key
    // begins with the plan's own length, so no plan can mint an id this shape.
    const chain = asked.edges.filter((edge) => !plain.edges.some((plainEdge) => plainEdge.id === edge.id))
    expect(chain.length).toBeGreaterThan(0)
    for (const edge of chain) expect(edge.id.startsWith('row:')).toBe(true)
    // Seven cards of level 1 are two rows (four and three) under a row holding
    // the root, so the level's cards reach the engine across two layers: the
    // card that starts the second row is chained from the row above it.
    const rowed = chain.filter((edge) => edge.targets[0]?.endsWith('wide-4'))
    expect(rowed.length, 'the fifth card of the level was left in the first row').toBe(1)

    // **And none of it is drawn**: the picture's edges are the model's own, the
    // chain dropped rather than routed -- a line between two cards that no plan
    // depends on would be an arrow a reader would read as a dependency.
    const drawn = new Set(positions.edges.map((edge) => edge.id))
    expect([...drawn].sort()).toEqual(plain.edges.map((edge) => edge.id).sort())
  })

  it('sends the worker ids and sizes and nothing a person wrote', () => {
    // No text reaches the engine: a title is a `Sanitized` value on the node and
    // is not in the graph, so a hostile title cannot be anything but text once
    // the screen writes it into the box's own element.
    const hostile = `<${'img'} ${'src'}=${'x'} ${'onerror'}=${'1'}>`
    const value = built(['plans', 0, 'nodes', 0, 'title'], hostile)
    const graph = graphOf(streamOf(value, 0))
    expect(graph.children.map((child) => child.width)).toEqual(graph.children.map(() => GRAPH_NODE_WIDTH))
    expect(graph.children.map((child) => child.height)).toEqual(graph.children.map(() => GRAPH_NODE_HEIGHT))
    expect(graph.edges).toHaveLength(4)
    const wire = JSON.stringify(graph)
    expect(wire).not.toContain(hostile)
    expect(wire).not.toContain('Example')
    // What does reach it is the id of every node, plan-qualified: ids are a
    // plan's own, and two plans may name the same one.
    for (const child of graph.children) expect(wire).toContain(child.id)
  })

  it('tells two structures apart when a part boundary could be moved', () => {
    // The parts of one stream's hash are a flat run of values, and a run of
    // lengths alone does not say where one level ends: a plan `p` holding a node
    // whose id and release are both `1.4`, followed by an empty plan `1.4`, is
    // the same sequence of parts as plan `p` empty followed by plan `1.4`
    // holding that node. The two are different pictures -- the engine's own ids
    // differ -- so a hash that could not tell them apart would hand one of them
    // the other's positions.
    const base = rawPlan(1)
    const node = rawNodes(base)[0]
    if (node === undefined) throw new Error('the fixture has no second plan')
    const plans = (first: boolean) => [
      { ...base, id: 'p', stream: 's', nodes: first ? [{ ...node, id: '1.4', release: '1.4' }] : [] },
      { ...base, id: '1.4', stream: 's', nodes: first ? [] : [{ ...node, id: '1.4', release: '1.4' }] },
    ]
    const here = built(['plans'], plans(true))
    const there = built(['plans'], plans(false))
    expect(graphOf(bothPlans(here)).children.map((child) => child.id)).toEqual(['1:p:1.4'])
    expect(graphOf(bothPlans(there)).children.map((child) => child.id)).toEqual(['3:1.4:1.4'])
    expect(structureHash(bothPlans(here))).not.toBe(structureHash(bothPlans(there)))
  })

  it('keeps two plans apart when an id and its prefix could be split two ways', () => {
    // `ab` + `c` and `a` + `bc` are the same characters joined with no length in
    // front of the first part, and the engine's ids have to tell them apart
    // within one run: both plans are the same stream's.
    const base = rawPlan(1)
    const node = rawNodes(base)[0]
    if (node === undefined) throw new Error('the fixture has no second plan')
    const plans = [
      { ...base, id: 'ab', nodes: [{ ...node, id: 'c' }] },
      { ...base, id: 'a', nodes: [{ ...node, id: 'bc' }] },
    ]
    const graph = graphOf(bothPlans(built(['plans'], plans)))
    expect(new Set(graph.children.map((child) => child.id)).size).toBe(2)
  })

  it('routes an edge whose ends were placed in two rows through the gutter between them', () => {
    // **The line no engine drew.** Each stream is laid out on its own run, so an
    // edge whose two ends were placed in different rows is an edge no run ever
    // saw, and one handed to the engine would simply have been lost. The route
    // is this module's own: three segments, out of the upper card's bottom and
    // into the lower card's top, meeting on the ground between the two rows.
    //
    // No document this console can build carries such an edge today -- a plan's
    // `needs` name tasks of that plan, and a plan belongs to one stream -- so
    // this is pinned on the function rather than through a model, and it is
    // pinned because the change that made two runs possible is the change that
    // made a route of our own necessary.
    const above: PlacedNode = { id: 'above', x: 0, y: 0, width: GRAPH_NODE_WIDTH, height: GRAPH_NODE_HEIGHT }
    const below: PlacedNode = { id: 'below', x: 400, y: 212, width: GRAPH_NODE_WIDTH, height: GRAPH_NODE_HEIGHT }
    const down = crossStreamRoute(above, below)[0]
    if (down === undefined) throw new Error('no route between the two rows')
    const middle = (GRAPH_NODE_HEIGHT + 212) / 2
    expect(down.startPoint).toEqual({ x: GRAPH_NODE_WIDTH / 2, y: GRAPH_NODE_HEIGHT })
    expect(down.endPoint).toEqual({ x: 400 + GRAPH_NODE_WIDTH / 2, y: 212 })
    expect(down.bendPoints).toEqual([
      { x: GRAPH_NODE_WIDTH / 2, y: middle },
      { x: 400 + GRAPH_NODE_WIDTH / 2, y: middle },
    ])
    // The bends are in the gutter and not in either row: the ground between a
    // card's bottom and the next row's top is the only place a horizontal run
    // crosses neither a card nor a band.
    expect(down.startPoint.y).toBeLessThan(middle)
    expect(middle).toBeLessThan(down.endPoint.y)
    orthogonal([down.startPoint, ...(down.bendPoints ?? []), down.endPoint])

    // And the same route read upward: the two ends face each other whatever the
    // model's own order put first, so the line leaves the card's top and arrives
    // at the other's bottom.
    const up = crossStreamRoute(below, above)[0]
    if (up === undefined) throw new Error('no route upward')
    expect(up.startPoint).toEqual({ x: 400 + GRAPH_NODE_WIDTH / 2, y: 212 })
    expect(up.endPoint).toEqual({ x: GRAPH_NODE_WIDTH / 2, y: GRAPH_NODE_HEIGHT })
    expect(up.bendPoints).toEqual([
      { x: 400 + GRAPH_NODE_WIDTH / 2, y: middle },
      { x: GRAPH_NODE_WIDTH / 2, y: middle },
    ])
    // The same gutter, read the other way. The midpoint is the gutter in both
    // directions and not only when the second card is the lower one: two rows
    // never overlap -- `GRAPH_ROW_GAP` is ground between them -- so both ends of
    // the pair always leave that ground to route through, and a bend above the
    // upper card's bottom could only be reached by a pair the stacking cannot
    // produce.
    expect(middle).toBeLessThan(up.startPoint.y)
    expect(middle).toBeGreaterThan(up.endPoint.y)
    orthogonal([up.startPoint, ...(up.bendPoints ?? []), up.endPoint])
  })
})
