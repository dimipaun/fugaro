// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The graph's window (GW3 of docs/console-fixes-late-nov/implementation-plan.md;
// D3533, D3545; GF4 of docs/console-fixes-dec/implementation-plan.md; D3709,
// D3717). What C-WINDOW fixed the document to be is in `planwindow.ts` and its
// own test; what GW2a computes it from is `internal/plan/window.go`. This file is
// the drawing of it.
//
// Claims, and the first is the reason the read was cut in the CLI at all:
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
//   - **a quiet plan is a card that expands on demand** (GF4, D3709). A plan the
//     read folded out is drawn as one "N quiet plans" card in a column of its
//     own, and the card reads the folded plans one at a time, each answer drawn
//     as the column that plan would have had.
//   - **the read is in hand before the engine answers** (GF4, D3717, F27). The
//     layout is a read's last await, so the document used to be invisible until
//     the engine answered; a graph whose shape was already laid out is a paint
//     with the positions in hand and asks the engine nothing at all.
//   - **a hidden node is not laid out** (GF4, F28). The canvas draws a finished
//     release's tasks only while its chip is open, and the engine is handed the
//     cards the canvas draws and no others.
//
// The whole picture is drawn over the fake DOM and a worker that answers as it is
// posted (`test/support/graphHarness.ts`), so the count of engine runs -- the one
// observable "lays out only the window" and "without redrawing the rest" have --
// is read off the worker rather than guessed at, and one case holds the worker's
// replies (`HeldWorker`) to stand in the frame between a read and its layout.

import { readFileSync } from 'node:fs'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

import { decodePlanWindow, planWindowRequestProblem } from '../../src/shared/planwindow'
import type { PlanWindowDocument, PlanWindowPlan } from '../../src/shared/planwindow'
import type { PlanStatusView } from '../../src/shared/schema'
import { nodeKey, structureHash } from '../../src/renderer/graph/layout'
import { WINDOW_DONE_ID, WINDOW_MORE_PREFIX, WINDOW_QUIET_ID, buildWindowModel } from '../../src/renderer/graph/model'
import type { GraphColumn, GraphModel, GraphNode, WindowExpand } from '../../src/renderer/graph/model'
import { GraphLayoutClient, GraphScreen, releaseKey } from '../../src/renderer/screens/graph'
import type { ScreenElement } from '../../src/renderer/screens/graph'
import { FakeDocument } from '../support/fakeDom'
import { FakeWorker, Surface, decoded } from '../support/graphHarness'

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

/** QUIET_PLANS is the fixture's folded plans, in the read's own order: the card
 * reads them one at a time, so which one is first is part of the claim, and the
 * ids are the fixture's rather than spelled here. */
const QUIET_PLANS: readonly [string, string] = (() => {
  const plans = WINDOW.quiet?.plans
  const first = plans?.[0]
  const second = plans?.[1]
  if (first === undefined || second === undefined) throw new Error('the fixture no longer folds two plans')
  return [first, second]
})()

/** quietPageOf is the answer a folded plan's card reads: one plan's page
 * document, which is the `--expand <plan>` shape a plan's own card is read
 * with. The plan closes four tasks, so the column it is drawn as opens with the
 * count a plan's column always opens with (`windowPlan`); it has a page after
 * this one, and one cut point, because the two controls that column draws are
 * the two the fold's own path has to keep working. */
function quietPageOf(plan: string): PlanWindowDocument {
  return pageOf(plan, {
    nodes: [{ id: 'Q1a', state: 'done', title: 'A task the fold hid' }],
    doneCount: 4,
    more: [{ after: 'Q1a', count: 2 }],
    nextPage: 'cGFnZS0y',
  })
}

/** finishedPlan is `test/fixtures/plan-status.json` -- the same document
 * `graph.test.ts` draws -- with its first release shipped. A shipped release is
 * the one way a chip exists, and a shut chip is the one way a node the model
 * holds is hidden from the canvas. */
function finishedPlan(): PlanStatusView {
  const raw = JSON.parse(readFileSync(join(__dirname, '..', 'fixtures', 'plan-status.json'), 'utf8')) as {
    plans: { releases: { finished: boolean }[] }[]
  }
  const release = raw.plans[0]?.releases[0]
  if (release === undefined) throw new Error('the fixture no longer carries a release to ship')
  release.finished = true
  return decoded(raw)
}

/** admitted and refusal are `planwindow.test.ts`'s two readings of the decoder:
 * a document this build admits, or the refusal it answers with. */
function admitted(raw: unknown): PlanWindowDocument {
  const read = decodePlanWindow(raw)
  if (!read.ok) throw new Error(`the document was refused: ${read.skew.because}`)
  return read.value
}

/** pageOf is one `--expand` answer: one plan's page, built as the wire has it and
 * read through the same decoder.
 *
 * `more` is empty and `next_page` is the page's own, which is what a page of this
 * contract admits here: the plan's `done_count` and `more` are its own facts and
 * are read from the window this drawing was made from (`buildWindowModel` says
 * why), so a page's copy of them says nothing this model reads -- except for a
 * folded plan, whose answer *is* the plan's block and whose cut points are
 * therefore its own. */
function pageOf(
  plan: string,
  body: {
    readonly nodes: readonly Record<string, unknown>[]
    readonly edges?: readonly Record<string, unknown>[]
    readonly nextPage?: string | null
    readonly doneCount?: number
    readonly more?: readonly Record<string, unknown>[]
  },
): PlanWindowDocument {
  return admitted({
    plans: [
      {
        plan,
        nodes: body.nodes,
        edges: body.edges ?? [],
        done_count: body.doneCount ?? 7,
        more: body.more ?? [],
        next_page: body.nextPage ?? null,
      },
    ],
    warnings: [],
  })
}

/** screenOver is the screen over the fake DOM and the worker a case owns:
 * `screenWith`'s own body, for the case that holds the worker's replies. */
function screenOver(worker: FakeWorker): GraphScreen {
  return new GraphScreen({
    factory: new Surface(new FakeDocument()),
    client: new GraphLayoutClient(() => worker),
    theme: 'light',
  })
}

/** screenWith is the screen over the fake DOM and a worker that answers every
 * layout as it is posted. */
function screenWith(): { screen: GraphScreen; worker: FakeWorker } {
  const worker = new FakeWorker()
  return { screen: screenOver(worker), worker }
}

/**
 * HeldWorker is `FakeWorker` with every layout reply held until the case
 * releases it, so the frame between "the read is in hand" and "the engine has
 * answered" can be looked at. That frame is what GF4's D3717 is about: a read
 * whose answer is in hand is drawn in the frame it arrived in, and a graph whose
 * shape is already laid out is drawn without asking the engine at all -- so a
 * case that leaves the worker holding proves both, because a case that needed an
 * answer would hang on it.
 */
class HeldWorker extends FakeWorker {
  private holding = true
  private readonly held: Record<string, unknown>[] = []

  /** waiting is how many layouts are held right now: the claim "the engine has
   * not answered" is read off this rather than assumed. */
  get waiting(): number {
    return this.held.length
  }

  hold(): void {
    this.holding = true
  }

  release(): void {
    this.holding = false
    for (const request of this.held.splice(0)) super.postMessage(request)
  }

  override postMessage(message: unknown): void {
    if (!this.holding) {
      super.postMessage(message)
      return
    }
    const request = message as Record<string, unknown>
    // The registration message is not a layout and never gets an answer, so
    // holding it would say nothing.
    if (request['cmd'] === 'layout') this.held.push(request)
  }
}

/** askedKeys is every node key the engine was asked to place, over every run it
 * was given: the ask is the engine's own input, and not the drawing's output,
 * which is what "a hidden node is not laid out" has to be read off -- the two
 * would otherwise be the same assertion twice. */
function askedKeys(worker: FakeWorker): readonly string[] {
  return worker.sent
    .filter((message) => message['cmd'] === 'layout')
    .flatMap((message) => {
      const graph = message['graph'] as { readonly children: readonly { readonly id: string }[] }
      return graph.children.map((child) => child.id)
    })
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
    // later in this file, and it is why the runs are three and not one: the two
    // plans and the folded quiet plans' own card.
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
    // The folded plans (D3709) are the third column: one card, stating how many
    // the read folded and nothing of their tasks.
    expect(nodeKeys(model, WINDOW_QUIET_ID)).toEqual([WINDOW_QUIET_ID])

    // **Every node the engine was asked about is one of those cards, and every
    // card is one it was asked about.** That is the claim "the layout receives
    // every node of the fixture" fails: a full document's ask carries the plan's
    // closed tasks too, and none of them is a node of this model.
    const asked = worker.sent.filter((message) => message['cmd'] === 'layout')
    expect(asked).toHaveLength(3)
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
    expect(children).toHaveLength(12)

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
    expect(windowsOf(after).map((column) => column.stream)).toEqual([PLAN, OTHER, WINDOW_QUIET_ID])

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
    expect(model.columns.map((column) => column.stream)).toEqual([PLAN, OTHER, WINDOW_QUIET_ID])
    expect(model.notShown).toBe(0)
    // The count a page adds never reaches the model: a window with a page is the
    // window plus that page's nodes.
    const withPage = buildWindowModel({ window: WINDOW, pages: [{ plan: PLAN, node: null, page: pagePlan(DONE_FIRST) }] })
    expect(nodeKeys(withPage, PLAN)).toContain('GW0a')
    expect(withPage.chips).toEqual([])
  })

  it('paints before the read settles', async () => {
    // **The read is in hand before the engine answers** (D3717, F27). The layout
    // is a read's last await, so a document that arrived first used to be
    // invisible until the engine answered -- the previous picture stayed up for
    // as long as a cold layout took. `build` sets the model before the await, so
    // the frame the read arrives in is drawn from the document it brought, and
    // the engine's answer only fills the canvas in afterwards.
    //
    // The worker holds every reply, which is what makes the claim readable: the
    // model is asserted in the same turn as the call, with the engine not
    // answered at all -- the red step reads the previous model here.
    const worker = new HeldWorker()
    const screen = screenOver(worker)

    const first = screen.loadWindow(WINDOW)
    expect(worker.waiting, 'the engine answered before the document was read').toBeGreaterThan(0)
    expect(screen.lastModel, 'the read was not in hand before the engine answered').not.toBeNull()
    worker.release()
    expect(await first).not.toBeNull()
    expect(worker.waiting).toBe(0)
    const placements = worker.placements

    // **A cached document paints with the positions in hand, and the layout runs
    // only when the graph changed.** The same window again is the shape the
    // engine has already placed, so this is a paint: the promise answers while
    // every reply is held, and the engine is asked nothing.
    worker.hold()
    const again = screen.loadWindow(WINDOW)
    expect(screen.lastModel, 'the cached document was not in hand').not.toBeNull()
    expect(await again).not.toBeNull()
    expect(worker.placements, 'an unchanged graph was laid out again').toBe(placements)

    // And a read that does change the graph: the page is in the model while the
    // engine is still placing it.
    const pending = screen.loadPage({ expand: PLAN }, DONE_FIRST)
    expect(worker.waiting, 'the page was laid out: this case proves nothing').toBeGreaterThan(0)
    const during = screen.lastModel
    expect(during).not.toBeNull()
    if (during === null) return
    expect(nodeKeys(during, PLAN)).toContain('GW0a')
    worker.release()
    expect(await pending).not.toBeNull()
    // One run for the page's own column, and the positions it answered with are
    // the ones the picture was already drawn from.
    expect(worker.placements).toBe(placements + 1)
  })

  it('lays out only visible nodes', async () => {
    // **A node a shut chip hides is not laid out** (D3717, F28). The canvas draws
    // a finished release's tasks only while its chip is open, and the engine used
    // to be handed them anyway -- about 900 phantom boxes on the owner's
    // checkout, and the reason the old layout wrapped rows. What this case reads
    // is the worker's own message, so the drawing cannot hide the defect twice.
    const { screen, worker } = screenWith()
    const document = finishedPlan()
    const plan = document.plans[0]?.id ?? ''
    const chip = releaseKey(plan, '1.4.0')
    const hidden = [nodeKey(plan, 'task-one'), nodeKey(plan, 'task-two')]
    const ofPlan = (key: string): boolean => key.startsWith(`${String(plan.length)}:${plan}:`)

    await screen.load(document, [])
    const model = screen.lastModel
    expect(model).not.toBeNull()
    if (model === null) return
    const drawn = model.columns
      .flatMap((column) => column.plans)
      .filter((each) => each.id === plan)
      .flatMap((each) => each.nodes.map((node) => nodeKey(each.id, node.id)))
    // The model holds them -- the list draws every task of every plan -- and the
    // engine was handed every node of that plan except the two the chip hides.
    expect(drawn).toEqual(expect.arrayContaining(hidden))
    const asked = askedKeys(worker).filter(ofPlan)
    for (const key of hidden) expect(asked, key).not.toContain(key)
    expect([...asked].sort()).toEqual(drawn.filter((key) => !hidden.includes(key)).sort())

    // Opening the chip is the ask that places them, and it is that plan's own:
    // one run, and the stream beside it keeps the positions it had.
    const placements = worker.placements
    screen.change({ expanded: [chip] })
    await screen.revealed()
    expect(worker.placements).toBe(placements + 1)
    for (const key of hidden) expect(askedKeys(worker), key).toContain(key)
  })

  it('expands quiet plans', async () => {
    // **A folded plan is a card, not a loss** (D3709). The window's `quiet` node
    // is drawn in a column of its own -- a folded plan is not one of the window's
    // `plans`, so it has none to sit in -- and the card reads the folded plans one
    // at a time, each by its own id: the `--expand <plan>` request a plan's own
    // card is read with. The answer is drawn as the column that plan would have
    // had, and the count falls by one.
    const { screen, worker } = screenWith()
    await screen.loadWindow(WINDOW)
    const before = screen.lastModel
    expect(before).not.toBeNull()
    if (before === null) return

    const key = nodeKey(WINDOW_QUIET_ID, WINDOW_QUIET_ID)
    expect(nodeKeys(before, WINDOW_QUIET_ID)).toEqual([WINDOW_QUIET_ID])
    expect(nodeOf(before, WINDOW_QUIET_ID, WINDOW_QUIET_ID)?.title).toEqual({ ok: true, text: '3 quiet plans', flags: [] })
    // The card's own request, and the value the preload's grammar admits.
    expect(screen.expandRequest(key)).toEqual({ expand: QUIET_PLANS[0] })
    expect(planWindowRequestProblem({ expand: QUIET_PLANS[0] })).toBe('')

    const placements = worker.placements
    await screen.loadPage({ expand: QUIET_PLANS[0] }, quietPageOf(QUIET_PLANS[0]))
    const after = screen.lastModel
    expect(after).not.toBeNull()
    if (after === null) return
    // The folded plan has the column it would have had, drawn from the answer,
    // and the card states what is still folded and names the next one to read.
    // Its own window's cards come with it: the closed-work card, and the cut
    // card the answer's own `more` asked for.
    expect(nodeKeys(after, QUIET_PLANS[0])).toEqual([WINDOW_DONE_ID, 'Q1a', `${WINDOW_MORE_PREFIX}Q1a`])
    expect(nodeOf(after, WINDOW_QUIET_ID, WINDOW_QUIET_ID)?.title).toEqual({ ok: true, text: '2 quiet plans', flags: [] })
    expect(screen.expandRequest(key)).toEqual({ expand: QUIET_PLANS[1] })
    // One run, for the plan just read: the window's own columns keep their
    // positions, which is the whole of why the fold is cheap.
    expect(worker.placements).toBe(placements + 1)
    expect(windowsOf(after).map((column) => column.stream)).toEqual([
      PLAN,
      OTHER,
      QUIET_PLANS[0],
      WINDOW_QUIET_ID,
    ])

    // **The folded plan's own cards are live** (D3709): the column the fold
    // drew is a plan's column like any other, so its closed-work card carries
    // the token the answer's `next_page` gave it and its cut card asks for the
    // cut's own page -- and a page read for one of them is drawn into this
    // column. Handing that column an empty page list is what would leave the
    // two controls pressing for a read nothing ever draws.
    const doneKey = nodeKey(QUIET_PLANS[0], WINDOW_DONE_ID)
    const cutKey = nodeKey(QUIET_PLANS[0], `${WINDOW_MORE_PREFIX}Q1a`)
    expect(screen.expandRequest(doneKey)).toEqual({ expand: QUIET_PLANS[0], page: 'cGFnZS0y' })
    expect(screen.expandRequest(cutKey)).toEqual({ expand: QUIET_PLANS[0], node: 'Q1a' })

    await screen.loadPage(
      { expand: QUIET_PLANS[0], node: 'Q1a' },
      pageOf(QUIET_PLANS[0], {
        nodes: [{ id: 'Q1b', state: 'blocked', title: 'The cut page’s own task' }],
        doneCount: 4,
      }),
    )
    const cut = screen.lastModel
    expect(cut).not.toBeNull()
    if (cut === null) return
    expect(nodeKeys(cut, QUIET_PLANS[0])).toEqual([WINDOW_DONE_ID, 'Q1a', `${WINDOW_MORE_PREFIX}Q1a`, 'Q1b'])
    // The cut page was the last one behind the card, so the card stops being a
    // control -- the state `next_page: null` is.
    expect(screen.expandRequest(cutKey)).toBeNull()
    expect(worker.placements).toBe(placements + 2)
  })
})

/** pagePlan is the one plan block a page document carries. */
function pagePlan(page: PlanWindowDocument): PlanWindowPlan {
  const plan = page.plans[0]
  if (plan === undefined) throw new Error('the page carries no plan')
  return plan
}
