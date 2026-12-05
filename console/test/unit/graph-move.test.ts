// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The graph's pan and zoom (GF6 of docs/console-fixes-dec; D3711).
//
// A gesture is not a redraw. Drag, two-finger scroll, pinch and Ctrl-scroll all
// write the canvas's `viewBox` **onto the element it is drawn on**, so every
// node, edge and band keeps its identity across a gesture -- and that is the one
// claim held here. The screen next door draws the picture; this file moves it.
//
// The other case is the pane rule: a fixed-height pan surface (`overflow:
// hidden`) is what gives the move somewhere to go, and `graph.test.ts` runs the
// same check beside the width rule it belongs with.

import { readFileSync } from 'node:fs'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

import { decoded, FakeWorker, NodeSurface, Surface } from '../support/graphHarness'
import { FakeDocument, everyNode } from '../support/fakeDom'
import type { FakeNode } from '../support/fakeDom'
import {
  GRAPH_FRAME_ATTRIBUTE,
  GRAPH_ZOOM_MAX,
  GRAPH_ZOOM_MIN,
  GRAPH_ZOOM_STEP,
  GraphLayoutClient,
  GraphScreen,
  moveView,
  viewBoxNumbers,
  wheelViewGesture,
} from '../../src/renderer/screens/graph'
import type { ScreenElement } from '../../src/renderer/screens/graph'

/** DOCUMENT is the fixture plan through the real decoder: the picture the screen
 * next door is pinned against, so a case here moves the same drawing. */
const RAW: unknown = JSON.parse(readFileSync(join('test', 'fixtures', 'plan-status.json'), 'utf8'))
const DOCUMENT = decoded(RAW)

/** RUNS is the console's run list, the suffixes the fixture's tasks join to. */
const RUNS: readonly string[] = Object.freeze([
  '20261025-121805-aa01',
  '20261025-121805-aa02',
  '20261025-121805-aa03',
  '20261025-121805-aa04',
  '20261025-121805-aa05',
])

/** screenWith is a graph screen over a layout worker that answers at once. */
function screenWith(): GraphScreen {
  return new GraphScreen({
    factory: new Surface(new FakeDocument()),
    client: new GraphLayoutClient(() => new FakeWorker()),
    theme: 'light',
  })
}

/** mounted is a drawn element in a document of its own, as the tree a case reads
 * attributes off. */
function mounted(element: ScreenElement): FakeNode {
  const document = new FakeDocument()
  const node = (element as NodeSurface).node
  document.body.appendChild(node)
  return node
}

/** drawingOf is a screen's current drawing, mounted so its elements can be
 * walked. */
function drawingOf(screen: GraphScreen): FakeNode {
  const element = screen.redraw()
  if (element === null) throw new Error('the screen drew nothing')
  return mounted(element)
}

/** classedIn finds the drawn elements carrying one class. */
function classedIn(root: FakeNode, name: string): readonly FakeNode[] {
  return everyNode(root).filter((each) => (each.getAttribute('class') ?? '').split(/\s+/).includes(name))
}

/** canvasOf is the drawn canvas of a fresh graph, with the picture's own nodes. */
async function canvasOf(): Promise<{ readonly canvas: FakeNode; readonly nodes: readonly FakeNode[] }> {
  const screen = screenWith()
  await screen.load(DOCUMENT, RUNS)
  const root = drawingOf(screen)
  const canvas = classedIn(root, 'graph-canvas')[0]
  if (canvas === undefined) throw new Error('the drawing put no canvas up')
  return { canvas, nodes: classedIn(root, 'graph-node') }
}

/** frameOf is the canvas's own frame, as the screen wrote it: the picture at
 * zoom 1, which every gesture scales from. */
function frameOf(canvas: FakeNode): NonNullable<ReturnType<typeof viewBoxNumbers>> {
  const frame = viewBoxNumbers(canvas.getAttribute(GRAPH_FRAME_ATTRIBUTE) ?? '')
  if (frame === null) throw new Error('the canvas carried no frame')
  return frame
}

describe('the graph moves on the viewBox and rebuilds nothing', () => {
  it('a wheel tick changes the viewBox and keeps every node element', async () => {
    const { canvas, nodes } = await canvasOf()
    expect(nodes.length, 'the fixture drew no node to move').toBeGreaterThan(0)
    const before = canvas.getAttribute('viewBox')
    expect(before).not.toBeNull()

    const gesture = wheelViewGesture({ deltaX: 0, deltaY: 24, ctrlKey: false })
    if (gesture === null) throw new Error('a two-finger scroll is a gesture')
    moveView(canvas, gesture)

    // The view moved...
    expect(canvas.getAttribute('viewBox')).not.toBe(before)
    // ...and not one node is a new element: identity is the whole claim, so the
    // reference is compared and not a re-read of the same attributes.
    const after = classedIn(canvas, 'graph-node')
    expect(after).toHaveLength(nodes.length)
    for (const [at, node] of nodes.entries()) expect(after[at]).toBe(node)
  })

  it('a pinch and a Ctrl-scroll zoom in around the view’s own centre', async () => {
    const { canvas } = await canvasOf()
    const start = viewBoxNumbers(canvas.getAttribute('viewBox') ?? '')
    if (start === null) throw new Error('the canvas carried no viewBox')

    const pinch = wheelViewGesture({ deltaX: 0, deltaY: -1, ctrlKey: true })
    if (pinch === null) throw new Error('a pinch is a gesture')
    moveView(canvas, pinch)

    const after = viewBoxNumbers(canvas.getAttribute('viewBox') ?? '')
    if (after === null) throw new Error('the pinch wrote no viewBox')
    // A zoom in is a narrower view, with the same middle.
    expect(after.width).toBeLessThan(start.width)
    expect(after.x + after.width / 2).toBeCloseTo(start.x + start.width / 2)
    expect(after.y + after.height / 2).toBeCloseTo(start.y + start.height / 2)
  })

  it('bounds the zoom by the picture’s frame, so a gesture cannot get lost past an edge', async () => {
    const { canvas } = await canvasOf()
    const frame = frameOf(canvas)

    for (let step = 0; step < 40; step += 1) moveView(canvas, { kind: 'zoom', step: GRAPH_ZOOM_STEP })
    const deep = viewBoxNumbers(canvas.getAttribute('viewBox') ?? '')
    if (deep === null) throw new Error('the zoom wrote no viewBox')
    expect(deep.width).toBeCloseTo(frame.width / GRAPH_ZOOM_MAX)

    for (let step = 0; step < 80; step += 1) moveView(canvas, { kind: 'zoom', step: 1 / GRAPH_ZOOM_STEP })
    const far = viewBoxNumbers(canvas.getAttribute('viewBox') ?? '')
    if (far === null) throw new Error('the zoom wrote no viewBox')
    expect(far.width).toBeCloseTo(frame.width / GRAPH_ZOOM_MIN)
  })

  it('pans by the gesture’s own delta and leaves a frame-less canvas alone', async () => {
    const { canvas } = await canvasOf()
    const start = viewBoxNumbers(canvas.getAttribute('viewBox') ?? '')
    if (start === null) throw new Error('the canvas carried no viewBox')

    moveView(canvas, { kind: 'pan', dx: 12, dy: -8 })
    const after = viewBoxNumbers(canvas.getAttribute('viewBox') ?? '')
    if (after === null) throw new Error('the pan wrote no viewBox')
    expect(after.x).toBeCloseTo(start.x + 12)
    expect(after.y).toBeCloseTo(start.y - 8)
    expect(after.width).toBe(start.width)

    // A canvas drawn before this attribute -- or one a redraw replaced -- has no
    // frame to scale from, and a gesture on it writes nothing.
    const bare = new FakeDocument().createElementNS('http://www.w3.org/2000/svg', 'svg')
    const before = bare.getAttribute('viewBox')
    moveView(new NodeSurface(bare), { kind: 'pan', dx: 1, dy: 1 })
    expect(bare.getAttribute('viewBox')).toBe(before)
  })

  it('keeps the view a gesture left when something else redraws', async () => {
    const screen = screenWith()
    await screen.load(DOCUMENT, RUNS)
    const canvas = classedIn(drawingOf(screen), 'graph-canvas')[0]
    if (canvas === undefined) throw new Error('the drawing put no canvas up')

    const stored = moveView(canvas, { kind: 'pan', dx: 12, dy: -8 })
    if (stored === null) throw new Error('the pan was not a gesture on a framed canvas')
    // What the entry does after `moveView`: keep the view, draw nothing.
    screen.view(stored.pan, stored.zoom)
    const moved = canvas.getAttribute('viewBox')

    // A redraw something else caused -- a selection, a poll, a tab -- paints the
    // view the gesture left, not the picture's own centre.
    const again = classedIn(drawingOf(screen), 'graph-canvas')[0]
    if (again === undefined) throw new Error('the redraw put no canvas up')
    expect(again.getAttribute('viewBox')).toBe(moved)
  })

  it('reads the wheel the way the pane does: Ctrl-scroll and pinch zoom, a two-finger scroll pans', () => {
    // A wheel that moved nothing is no gesture.
    expect(wheelViewGesture({ deltaX: 0, deltaY: 0, ctrlKey: false })).toBeNull()
    // Ctrl-scroll and a pinch both carry `ctrlKey`, and zoom; the sign of the
    // scroll says in or out.
    expect(wheelViewGesture({ deltaX: 0, deltaY: -1, ctrlKey: true })).toEqual({ kind: 'zoom', step: GRAPH_ZOOM_STEP })
    expect(wheelViewGesture({ deltaX: 0, deltaY: 1, ctrlKey: true })).toEqual({ kind: 'zoom', step: 1 / GRAPH_ZOOM_STEP })
    // A two-finger scroll pans, the picture following the fingers.
    expect(wheelViewGesture({ deltaX: 3, deltaY: 5, ctrlKey: false })).toEqual({ kind: 'pan', dx: -3, dy: -5 })
  })
})
