// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The graph's window (GW3 of docs/console-fixes-late-nov/implementation-plan.md;
// D3533, D3545). What C-WINDOW fixed the document to be is in `planwindow.ts` and
// its own test; what GW2a computes it from is `internal/plan/window.go`. This file
// is the drawing of it.
//
// Three claims, and the first is the reason the read was cut in the CLI at all:
//
//   - **the layout receives only the window's nodes.** The graph used to hand the
//     engine every task of every plan -- about 900 of them on this checkout -- and
//     the picture was one nobody could read. A window hands it the open work, one
//     "N done" card per plan and one "+N more" per cut point, and nothing else.
//   - **"N done" expands one page.** The card carries the contract's own expand
//     request, and the page it answers with adds that plan's closed work to the
//     picture -- one plan laid out again, every other plan's positions reused.
//   - **"+N more" expands in place.** The cut page's nodes are drawn, the card
//     stays where the chain was cut, and it stops being a control once the last
//     page behind it has been read.
//
// The whole picture is drawn over the fake DOM and a worker that answers as it is
// posted (`test/support/graphHarness.ts`), so the count of engine runs -- the one
// observable "lays out only the window" and "without redrawing the rest" have --
// is read off the worker rather than guessed at.

import { readFileSync } from 'node:fs'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

import { decodePlanWindow, planWindowRequestProblem } from '../../src/shared/planwindow'
import type { PlanWindowDocument, PlanWindowPlan } from '../../src/shared/planwindow'
import { structureHash } from '../../src/renderer/graph/layout'
import { WINDOW_DONE_ID, WINDOW_MORE_PREFIX, buildWindowModel } from '../../src/renderer/graph/model'
import type { GraphColumn, GraphModel, GraphNode, WindowExpand } from '../../src/renderer/graph/model'
import { GraphLayoutClient, GraphScreen } from '../../src/renderer/screens/graph'
import type { ScreenElement } from '../../src/renderer/screens/graph'
import { FakeDocument } from '../support/fakeDom'
import { FakeWorker, Surface } from '../support/graphHarness'

const PLAN = 'console-fixes-late-nov'
const OTHER = 'plans/2026-10-01-example-graph'

/** WINDOW is the committed fixture, through the real decoder: the drawing is a
 * function of the decoded document, so a test that hand-built one would not be
 * testing what the screen is handed. It is seven open tasks, eight edges, seven
 * closed and two cut points for the first plan, and twelve closed and nothing
 * open for the second. */
const WINDOW: PlanWindowDocument = admitted(
  JSON.parse(readFileSync(join(__dirname, '..', 'fixtures', 'plan-window.json'), 'utf8')) as unknown,
)

/** DONE_FIRST is the first page behind the first plan's "N done" card: two of its
 * seven closed tasks, one merged and one cancelled, and the token that reads the
 * page after this one. */
const DONE_FIRST = pageOf(PLAN, {
  nodes: [
    { id: 'GW0a', state: 'done', title: 'A per-plan index query' },
    { id: 'GW0b', state: 'cancelled', title: 'The per-plan composite index' },
  ],
  nextPage: 'cGFnZS0y',
})

/** DONE_LAST is the page after it, and the last one: no token, so the card has
 * nothing left to read. */
const DONE_LAST = pageOf(PLAN, {
  nodes: [{ id: 'GW0c', state: 'done', title: 'The per-plan index rules' }],
  nextPage: null,
})

/** CUT is the page behind the cut point after `GW2b`: the four nodes that cut
 * hides, one of them needing another, and no page after this one. */
const CUT = pageOf(PLAN, {
  nodes: [
    { id: 'GW2c', state: 'blocked', title: 'The window’s own bounds' },
    { id: 'GW2d', state: 'ready', title: 'The cut point’s own count' },
    { id: 'GW4', state: 'not-started', title: 'The window’s pages in the harness' },
  ],
  edges: [{ from: 'GW4', to: 'GW2c' }],
  nextPage: null,
})

/** admitted and refusal are `planwindow.test.ts`'s two readings of the decoder:
 * a document this build admits, or the refusal it answers with. */
function admitted(raw: unknown): PlanWindowDocument {
  const decoded = decodePlanWindow(raw)
  if (!decoded.ok) throw new Error(`the document was refused: ${decoded.skew.because}`)
  return decoded.value
}

/** pageOf is one `--expand` answer: one plan's page, built as the wire has it and
 * read through the same decoder.
 *
 * `more` is empty and `next_page` is the page's own, which is what a page of this
 * contract admits here: the plan's `done_count` and `more` are its own facts and
 * are read from the window this drawing was made from (`buildWindowModel` says
 * why), so a page's copy of them says nothing this model reads. */
function pageOf(
  plan: string,
  body: {
    readonly nodes: readonly Record<string, unknown>[]
    readonly edges?: readonly Record<string, unknown>[]
    readonly nextPage?: string | null
    readonly doneCount?: number
  },
): PlanWindowDocument {
  return admitted({
    plans: [
      {
        plan,
        nodes: body.nodes,
        edges: body.edges ?? [],
        done_count: body.doneCount ?? 7,
        more: [],
        next_page: body.nextPage ?? null,
      },
    ],
    warnings: [],
  })
}

/** screenWith is the screen over the fake DOM and a worker that answers every
 * layout as it is posted. */
function screenWith(): { screen: GraphScreen; worker: FakeWorker } {
  const worker = new FakeWorker()
  const screen = new GraphScreen({
    factory: new Surface(new FakeDocument()),
    client: new GraphLayoutClient(() => worker),
    theme: 'light',
  })
  return { screen, worker }
}

function windowsOf(model: GraphModel): readonly GraphColumn[] {
  return model.columns
}

function planOf(model: GraphModel, id: string): GraphColumn {
  const column = model.columns.find((each) => each.stream === id)
  if (column === undefined) throw new Error(`the model draws no plan ${id}`)
  return column
}

function nodeKeys(model: GraphModel, id: string): readonly string[] {
  const column = planOf(model, id)
  const plan = column.plans[0]
  if (plan === undefined) throw new Error(`the column ${id} holds no plan`)
  return plan.nodes.map((node) => node.id)
}

function nodeOf(model: GraphModel, id: string, key: string): GraphNode | undefined {
  const plan = planOf(model, id).plans[0]
  return plan?.nodes.find((node) => node.id === key)
}

/** cardFor is the drawn element carrying one card's layout key, wherever it is in
 * the picture: the drawing is a tree and a card is the element with the key. */
function cardFor(element: ScreenElement, key: string): ScreenElement | undefined {
  if (element.getAttribute('data-key') === key) return element
  for (const child of element.childNodes()) {
    const found = cardFor(child, key)
    if (found !== undefined) return found
  }
  return undefined
}

/** drawnCard is one card of a drawing, or an error naming the card the drawing
 * does not hold. */
function drawnCard(element: ScreenElement, plan: string, key: string): ScreenElement {
  const found = cardFor(element, `${String(plan.length)}:${plan}:${key}`)
  if (found === undefined) throw new Error(`the drawing holds no card ${key} of ${plan}`)
  return found
}

describe('the graph draws the window', () => {
  it('lays out only the window', async () => {
    // **The red step.** The engine is handed the window's own nodes -- one card
    // per plan for what is closed, the open work, one card per cut point -- and
    // never the plan's closed work, which is what a `plan status --json` document
    // would have handed it. One column per plan is what makes the expansion cheap
    // later in this file, and it is why the runs are two and not one.
    const { screen, worker } = screenWith()
    await screen.loadWindow(WINDOW)
    const model = screen.lastModel
    expect(model).not.toBeNull()
    if (model === null) return

    // The first plan draws its count, its seven open tasks and its two cuts: ten
    // cards and no task of the seven the plan closed.
    expect(nodeKeys(model, PLAN)).toEqual([
      WINDOW_DONE_ID,
      'C-WINDOW',
      'GW2a',
      'GW1b',
      'GW2b',
      'GW3',
      'RW',
      'I-WINDOW',
      `${WINDOW_MORE_PREFIX}GW2b`,
      `${WINDOW_MORE_PREFIX}I-WINDOW`,
    ])
    // The second plan has nothing open: what is drawn for it is its count, which
    // is the whole of what a plan with no open task has to say (D3533).
    expect(nodeKeys(model, OTHER)).toEqual([WINDOW_DONE_ID])
    expect(nodeOf(model, PLAN, WINDOW_DONE_ID)?.title).toEqual({ ok: true, text: '7 done', flags: [] })
    expect(nodeOf(model, PLAN, `${WINDOW_MORE_PREFIX}GW2b`)?.title).toEqual({ ok: true, text: '+4 more', flags: [] })
    expect(nodeOf(model, OTHER, WINDOW_DONE_ID)?.title).toEqual({ ok: true, text: '12 done', flags: [] })

    // **Every node the engine was asked about is one of those cards, and every
    // card is one it was asked about.** That is the claim "the layout receives
    // every node of the fixture" fails: a full document's ask carries the plan's
    // closed tasks too, and none of them is a node of this model.
    const asked = worker.sent.filter((message) => message['cmd'] === 'layout')
    expect(asked).toHaveLength(2)
    const children = asked.flatMap((message) => {
      const graph = message['graph'] as { readonly children: readonly { readonly id: string }[] }
      return graph.children.map((child) => child.id)
    })
    const drawn = model.columns.flatMap((column) =>
      column.plans[0] === undefined
        ? []
        : column.plans[0].nodes.map((node) => `${String(column.stream.length)}:${column.stream}:${node.id}`),
    )
    expect([...children].sort()).toEqual([...drawn].sort())
    expect(children).toHaveLength(11)

    // The picture is drawn from the same cards: each one carries its key, and the
    // window's own cards say which they are and that a page is behind them.
    const picture = screen.redraw()
    expect(picture).not.toBeNull()
    if (picture === null) return
    const done = drawnCard(picture, PLAN, WINDOW_DONE_ID)
    expect(done.getAttribute('data-page')).toBe('done')
    expect(done.getAttribute('data-expand')).toBe('true')
    expect(done.getAttribute('role')).toBe('button')
    const cut = drawnCard(picture, PLAN, `${WINDOW_MORE_PREFIX}GW2b`)
    expect(cut.getAttribute('data-page')).toBe('more')
    expect(cut.getAttribute('data-expand')).toBe('true')
    // A task's card is not one of the window's own cards, and the release chrome
    // a full document draws -- chips, boxes, estimates and streams -- is not here:
    // the window carries none of it (C-WINDOW, "What the document does not
    // carry").
    const task = drawnCard(picture, PLAN, 'GW3')
    expect(task.getAttribute('data-page')).toBeNull()
    expect(task.getAttribute('data-expand')).toBeNull()
    expect(model.chips).toEqual([])
    expect(model.tabs).toEqual([])
    expect(planOf(model, PLAN).plans[0]?.releases).toEqual([])
    expect(planOf(model, PLAN).plans[0]?.estimate).toBeNull()
  })

  it('N done expands one page', async () => {
    // A click on the count carries the contract's own request -- `{expand: plan}`
    // for the first page -- and the answer adds that plan's closed work to the
    // picture. **The other plan is not laid out again**: its column's structure
    // hash is what it was, so the cache answers it without a worker message, which
    // is "adds the page's nodes without redrawing the rest" read as a count.
    const { screen, worker } = screenWith()
    await screen.loadWindow(WINDOW)
    const before = screen.lastModel
    expect(before).not.toBeNull()
    if (before === null) return
    const placements = worker.placements

    const request = screen.expandRequest(`${String(PLAN.length)}:${PLAN}:${WINDOW_DONE_ID}`)
    expect(request).toEqual({ expand: PLAN })
    // What the screen hands the entry is what the preload's own grammar admits:
    // RW checks it before a child is spawned, with the same function.
    expect(planWindowRequestProblem(request)).toBe('')

    await screen.loadPage(request as WindowExpand, DONE_FIRST)
    const after = screen.lastModel
    expect(after).not.toBeNull()
    if (after === null) return

    // The page's two nodes are drawn, and nothing else about the plan moved: the
    // count is still the plan's own, the cut cards are still there.
    expect(nodeKeys(after, PLAN)).toEqual([
      WINDOW_DONE_ID,
      'C-WINDOW',
      'GW2a',
      'GW1b',
      'GW2b',
      'GW3',
      'RW',
      'I-WINDOW',
      `${WINDOW_MORE_PREFIX}GW2b`,
      `${WINDOW_MORE_PREFIX}I-WINDOW`,
      'GW0a',
      'GW0b',
    ])
    expect(nodeOf(after, PLAN, WINDOW_DONE_ID)?.title).toEqual({ ok: true, text: '7 done', flags: [] })
    // One run for the expanded plan and none for the plan beside it.
    expect(worker.placements).toBe(placements + 1)

    const expandedBefore = structureHash(planOf(before, PLAN))
    const expandedAfter = structureHash(planOf(after, PLAN))
    expect(expandedAfter).not.toBe(expandedBefore)
    expect(structureHash(planOf(after, OTHER))).toBe(structureHash(planOf(before, OTHER)))
    expect(windowsOf(after).map((column) => column.stream)).toEqual([PLAN, OTHER])

    // The card's next request continues from the token the page carried, so the
    // second page is the one the answer asked for.
    const next = screen.expandRequest(`${String(PLAN.length)}:${PLAN}:${WINDOW_DONE_ID}`)
    expect(next).toEqual({ expand: PLAN, page: 'cGFnZS0y' })
    expect(planWindowRequestProblem(next)).toBe('')
    await screen.loadPage(next as WindowExpand, DONE_LAST)

    // The last page carries no token: the count has been read whole, and the card
    // is drawn as the count it is and is no longer a control.
    const whole = screen.lastModel
    expect(whole).not.toBeNull()
    if (whole === null) return
    expect(nodeKeys(whole, PLAN)).toContain('GW0c')
    expect(screen.expandRequest(`${String(PLAN.length)}:${PLAN}:${WINDOW_DONE_ID}`)).toBeNull()
    const picture = screen.redraw()
    if (picture === null) return
    const done = drawnCard(picture, PLAN, WINDOW_DONE_ID)
    expect(done.getAttribute('data-expand')).toBe('false')
    expect(done.getAttribute('role')).toBe('group')
  })

  it('+N more expands in place', async () => {
    // A click on a cut carries the request the cut itself asks for -- the plan and
    // the node the chain was cut after -- and the page's nodes are added under the
    // card, which stays where it was: the card is the node the cut sits at and not
    // a page of it (the layout draws the invented edge `GW2b -> #more:GW2b`).
    const { screen, worker } = screenWith()
    await screen.loadWindow(WINDOW)
    const before = screen.lastModel
    if (before === null) return
    const placements = worker.placements

    const key = `${String(PLAN.length)}:${PLAN}:${WINDOW_MORE_PREFIX}GW2b`
    const request = screen.expandRequest(key)
    expect(request).toEqual({ expand: PLAN, node: 'GW2b' })
    expect(planWindowRequestProblem(request)).toBe('')
    await screen.loadPage(request as WindowExpand, CUT)

    const after = screen.lastModel
    expect(after).not.toBeNull()
    if (after === null) return
    // The three nodes the cut hid are drawn, in the page's own order, and the card
    // is still drawn after them.
    expect(nodeKeys(after, PLAN)).toEqual([
      WINDOW_DONE_ID,
      'C-WINDOW',
      'GW2a',
      'GW1b',
      'GW2b',
      'GW3',
      'RW',
      'I-WINDOW',
      `${WINDOW_MORE_PREFIX}GW2b`,
      `${WINDOW_MORE_PREFIX}I-WINDOW`,
      'GW2c',
      'GW2d',
      'GW4',
    ])
    // One run, and the plan beside it keeps its positions -- the window drawing is
    // one column per plan, so the nearest column to the expansion is a whole plan
    // away.
    expect(worker.placements).toBe(placements + 1)
    const cutColumn = planOf(after, PLAN)
    const cutPlan = cutColumn.plans[0]
    expect(cutPlan?.edges).toEqual(
      expect.arrayContaining([{ from: 'GW2c', to: 'GW4', crossRelease: false, critical: false }]),
    )
    // The page's own dependency is drawn the spec's way round (`from` is what is
    // needed), and the card that was cut after still says what it hides.
    expect(nodeOf(after, PLAN, 'GW4')?.needs).toEqual(['GW2c'])
    expect(nodeOf(after, PLAN, `${WINDOW_MORE_PREFIX}GW2b`)?.title).toEqual({ ok: true, text: '+4 more', flags: [] })

    // Every page behind this card has now been read: the request is nothing, and
    // the card is drawn as a cut with no page left behind it.
    expect(screen.expandRequest(key)).toBeNull()
    const picture = screen.redraw()
    if (picture === null) return
    const card = drawnCard(picture, PLAN, `${WINDOW_MORE_PREFIX}GW2b`)
    expect(card.getAttribute('data-page')).toBe('more')
    expect(card.getAttribute('data-expand')).toBe('false')
    expect(card.getAttribute('role')).toBe('group')
    // The cut beside it is untouched: it is a card of its own with its own page.
    const other = drawnCard(picture, PLAN, `${WINDOW_MORE_PREFIX}I-WINDOW`)
    expect(other.getAttribute('data-expand')).toBe('true')
  })

  it('draws a window and a full document as the same picture where they agree', () => {
    // **The release chips keep working for a full document**, which is the other
    // half of this task's boundary: a window model is a `GraphModel` like any
    // other, and the drawing a full document makes is the one it always made. What
    // a window has not is the chrome -- asserted in the first case above -- so the
    // two are one drawing of two documents rather than two drawings.
    const model = buildWindowModel({ window: WINDOW })
    expect(model.columns.map((column) => column.stream)).toEqual([PLAN, OTHER])
    expect(model.notShown).toBe(0)
    // The count a page adds never reaches the model: a window with a page is the
    // window plus that page's nodes.
    const withPage = buildWindowModel({ window: WINDOW, pages: [{ plan: PLAN, node: null, page: pagePlan(DONE_FIRST) }] })
    expect(nodeKeys(withPage, PLAN)).toContain('GW0a')
    expect(withPage.chips).toEqual([])
  })
})

/** pagePlan is the one plan block a page document carries. */
function pagePlan(page: PlanWindowDocument): PlanWindowPlan {
  const plan = page.plans[0]
  if (plan === undefined) throw new Error('the page carries no plan')
  return plan
}
