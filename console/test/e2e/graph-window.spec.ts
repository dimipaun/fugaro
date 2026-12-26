// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The Graph window in a real window (I-WINDOW of
// docs/console-fixes-late-nov/implementation-plan.md; D3533, D3534, D3545).
//
// `graph-window.test.ts` holds the screen's window and `entry-wiring.test.ts`
// the entry's argv, both against `test/support/fakeDom.ts`. This file is where
// the window meets a **browser**: the real CSP, the real layout worker
// (`app://console/elk-worker.min.js`), the real entry and the stub CLI. Three
// claims live here and nowhere else:
//
//   1. **The shipped console draws the whole document.** The stub CLI answers
//      `plan status --json [--all]` and refuses every other word of that read,
//      and the installation it seeds is the version this console was built
//      against (`0.13.0`) -- below `PLAN_STATUS_WINDOW_CLI_FLOOR`, which is
//      `null` while no release carries the window. So the canvas the Graph
//      opens is the committed fixture's own picture, and a console that asked
//      for the window today would be refused before a child ran
//      (`NO_PLAN_WINDOW`, `src/source/cli.ts`) or by the stub after one did:
//      drawing the fixture's cards, and drawing no "N done" card, is the
//      witness that `--all` is still what the Graph asks for.
//   2. **A window of a thousand tasks draws the window and not the history.**
//      The document is hand-written in this file: 990 closed tasks, ten open in
//      one chain, and the window the CLI would answer with -- the chain's first
//      four nodes, a cut of the six behind them and the count of everything
//      closed. The engine is handed six cards and not a thousand, which is the
//      spec §2 acceptance ("the graph renders in under a second on a project
//      with thousands of historical tasks") at the scale it was written for.
//   3. **A card expands one page, in place.** The "N done" card's page is read
//      as the contract's `expand` shape and its nodes are added to the picture
//      already on screen: the window's own cards stay where they were, and no
//      closed task was drawn before the page arrived.
//
// The goldens are not this spec's business: `graph.spec.ts` records the picture,
// and this one reads the tree a browser computed it into. The window document is
// deliberately hand-written rather than committed as a fixture (I-WINDOW): GW2b's
// Go test and C-WINDOW's console test hold the real output and
// `test/fixtures/plan-window.json` to one schema, and a second committed document
// would be a third thing to keep in step.

import { readFileSync } from 'node:fs'
import { join } from 'node:path'

import { expect, test } from '@playwright/test'
import type { ElectronApplication, Page } from '@playwright/test'

import { inRangeCliStub } from '../support/cliStub'
import type { CliStub } from '../support/cliStub'
import { launchConsole } from '../support/launch'

// `test/e2e/x.spec.ts` is two levels below the console's own directory.
const consoleDir = join(__dirname, '..', '..')

/** PLAN_FIXTURE is the committed `plan status --json` document: the stub's own
 * answer, and the document claim 1 is about. */
const PLAN_FIXTURE = join(consoleDir, 'test', 'fixtures', 'plan-status.json')

/** NAV_GRAPH is the navigation's own door to this view. */
const NAV_GRAPH = 'nav.console-views button.console-view[data-view="graph"]'

/** CANVAS is the picture: the `svg` the layout worker's answer is drawn into. */
const CANVAS = 'svg.graph-canvas'

/** CARDS is every card of a drawing, in a real window: the canvas's `g`s and the
 * list's rows -- the picture falls back to the list when the pane is under the
 * scale's floor, and both are the same door (`data-key`). */
const CARDS = 'g.graph-node, li.graph-row'

/** MOUNT is where this spec's own drawings are put: the real console's own
 * mount is claim 1's, and the hand-written window is drawn beside it. */
const MOUNT = '#graph-window-mount'

/** THOUSAND_PLAN is the plan of the hand-written window: a plan id the contract
 * admits (`PLAN_WINDOW_PLAN_RE`'s segments). */
const THOUSAND_PLAN = 'a-thousand-tasks'

/**
 * THOUSAND_WINDOW is the window of a plan with a thousand tasks: 990 of them
 * closed and counted, ten open in one chain, and the chain cut at the window's
 * own depth. It is what `fugaro plan status --window --json` would answer with
 * for such a plan (GW2a/WG2b), hand-written here on the header's terms.
 */
const THOUSAND_WINDOW: unknown = {
  plans: [
    {
      plan: THOUSAND_PLAN,
      nodes: [
        { id: 'T-0001', state: 'running', title: 'The head of the chain' },
        { id: 'T-0002', state: 'ready', title: 'The task behind it' },
        { id: 'T-0003', state: 'not-started', title: 'The third' },
        { id: 'T-0004', state: 'not-started', title: 'The fourth' },
      ],
      edges: [
        { from: 'T-0002', to: 'T-0001' },
        { from: 'T-0003', to: 'T-0002' },
        { from: 'T-0004', to: 'T-0003' },
      ],
      done_count: 990,
      more: [{ after: 'T-0004', count: 6 }],
    },
  ],
  warnings: [],
}

/**
 * DONE_PAGE is one `--expand` answer for that plan: the first page behind its
 * "N done" card, with two of the closed tasks -- one merged and one cancelled,
 * which A3 counts as done alike -- and the plan's own count and cut repeated, as
 * every page repeats them.
 */
const DONE_PAGE: unknown = {
  plans: [
    {
      plan: THOUSAND_PLAN,
      nodes: [
        { id: 'D-0001', state: 'done', title: 'A merged task' },
        { id: 'D-0002', state: 'cancelled', title: 'A cancelled task' },
      ],
      edges: [],
      done_count: 990,
      more: [{ after: 'T-0004', count: 6 }],
      next_page: null,
    },
  ],
  warnings: [],
}

/** WINDOW_CARDS is the window's own drawing: four open tasks, the "N done" card
 * and the cut card. */
const WINDOW_CARDS = 6

/** The compiled modules the drawing is made of, in dependency order: the same
 * list `graph.spec.ts` draws the screen through, plus
 * `shared/planwindow.js` -- the decoder this spec's documents go through in the
 * window, so the drawing is a function of a document the console's own door
 * admitted and not of one this spec believed. Nothing else may be reachable: the
 * registry refuses a specifier that is not a relative path. */
const MODULES: readonly string[] = Object.freeze([
  'shared/availability.js',
  'shared/sanitize.js',
  'shared/shortid.js',
  'shared/schema.js',
  'shared/perf.js',
  'shared/planwindow.js',
  'renderer/graph/model.js',
  'renderer/graph/layout-client.js',
  'renderer/graph/layout.js',
  'renderer/skeleton.js',
  'renderer/screens/reading.js',
  'renderer/section.js',
  'renderer/writes.js',
  'renderer/perf.js',
  'renderer/screens/graph.js',
])

/** moduleSource is one compiled module as a registry entry. */
function moduleSource(relative: string): string {
  const code = readFileSync(join(consoleDir, 'dist', relative), 'utf8')
  return `registry[${JSON.stringify(`/${relative}`)}] = function (exports, require, module) {\n${code}\n};`
}

/** LOADER is the module registry the injected bundle runs on: a CommonJS
 * `require` that can resolve `./` and `../` specifiers and nothing else. */
const LOADER = `
var registry = {};
var cache = {};
function normalize(spec, from) {
  if (spec.charAt(0) !== '.') throw new Error('the renderer may not require ' + spec);
  var base = from.split('/').slice(0, -1);
  var parts = spec.split('/');
  for (var i = 0; i < parts.length; i++) {
    var part = parts[i];
    if (part === '' || part === '.') continue;
    if (part === '..') { base.pop(); continue; }
    base.push(part);
  }
  var resolved = base.join('/');
  return /\\.js$/.test(resolved) ? resolved : resolved + '.js';
}
function load(path) {
  if (cache[path]) return cache[path].exports;
  var definition = registry[path];
  if (!definition) throw new Error('no module ' + path);
  var module = { exports: {} };
  cache[path] = module;
  definition(module.exports, function (spec) { return load(normalize(spec, path)); }, module);
  return module.exports;
}
`

/** FACTORY is a DOM-backed `GraphFactory`, as `graph.spec.ts`'s is: one wrapper
 * per element, in the namespace the tag needs. */
const FACTORY = `
function domFactory() {
  var wrappers = new Map();
  function wrap(node) {
    var existing = wrappers.get(node);
    if (existing) return existing;
    var wrapper = {
      tag: node.tagName.toLowerCase(),
      node: node,
      get textContent() { return node.textContent; },
      set textContent(value) { node.textContent = value; },
      setAttribute: function (name, value) { node.setAttribute(name, value); },
      getAttribute: function (name) { return node.getAttribute(name); },
      removeAttribute: function (name) { node.removeAttribute(name); },
      append: function (child) { node.appendChild(child.node); },
      childNodes: function () {
        var out = [];
        for (var i = 0; i < node.children.length; i++) out.push(wrap(node.children[i]));
        return out;
      },
    };
    wrappers.set(node, wrapper);
    return wrapper;
  }
  return {
    create: function (tag) { return wrap(document.createElement(tag)); },
    createNS: function (tag) { return wrap(document.createElementNS('http://www.w3.org/2000/svg', tag)); },
    wrap: wrap,
  };
}
`

/**
 * windowDraw is the expression the window evaluates: decode the hand-written
 * window and its done page through the console's own door, draw the window with
 * the real worker, read the picture, expand the "N done" card's first page and
 * read the picture again. It answers a promise, because the layout is the
 * worker's: `executeJavaScript` waits for it.
 *
 * The two readings are one evaluation because the screen is the state under
 * test: `loadPage` adds a page to the window **in hand** and answers with the
 * drawing in hand plus that page, which a second evaluation of a fresh screen
 * could not say.
 */
function windowDraw(): string {
  return `(function () {
${LOADER}${MODULES.map(moduleSource).join('\n')}${FACTORY}
var planwindow = load('/shared/planwindow.js');
var graph = load('/renderer/screens/graph.js');
var windowDoc = planwindow.decodePlanWindow(${JSON.stringify(THOUSAND_WINDOW)}, 'the window of a thousand tasks');
if (!windowDoc.ok) return Promise.resolve({ error: 'the decoder refused the window: ' + windowDoc.skew.because });
var pageDoc = planwindow.decodePlanWindow(${JSON.stringify(DONE_PAGE)}, 'the done page');
if (!pageDoc.ok) return Promise.resolve({ error: 'the decoder refused the page: ' + pageDoc.skew.because });
var factory = domFactory();
var screen = graph.graphScreen(factory, 'light');
function mount(drawing) {
  var previous = document.getElementById('graph-window-mount');
  if (previous) previous.remove();
  var host = document.createElement('div');
  host.id = 'graph-window-mount';
  host.appendChild(drawing.node);
  document.body.appendChild(host);
  return host;
}
function read(host) {
  var drawn = host.querySelectorAll('g.graph-node, li.graph-row');
  var keys = [];
  for (var i = 0; i < drawn.length; i++) keys.push(drawn[i].getAttribute('data-key'));
  return { cards: drawn.length, keys: keys, canvas: host.querySelectorAll('svg.graph-canvas').length };
}
return screen.loadWindow(windowDoc.value).then(function (drawing) {
  if (drawing === null) return { error: 'the screen answered no drawing for the window' };
  var before = read(mount(drawing));
  return screen.loadPage(${JSON.stringify({ expand: THOUSAND_PLAN })}, pageDoc.value).then(function (expanded) {
    if (expanded === null) return { error: 'the screen answered no drawing for the page' };
    return { before: before, after: read(mount(expanded)) };
  });
});
})()`
}

/** WINDOW_READING is what `windowDraw` answers, or the error it refused with. */
interface WindowReading {
  readonly error?: string
  readonly before?: { readonly cards: number; readonly keys: readonly string[]; readonly canvas: number }
  readonly after?: { readonly cards: number; readonly keys: readonly string[]; readonly canvas: number }
}

/** fixtureCards is how many cards the committed plan document draws: every node
 * of every plan whose release is not finished -- a finished release's tasks are
 * off the canvas until its chip is opened. It is read here rather than written
 * down, so a fixture that grew a node fails this spec instead of passing on a
 * number that no longer means the whole document. */
function fixtureCards(): number {
  const document = JSON.parse(readFileSync(PLAN_FIXTURE, 'utf8')) as {
    plans: { nodes: { release?: string }[]; releases: { version: string; finished: boolean }[] }[]
  }
  let cards = 0
  for (const plan of document.plans.slice(0, 1)) {
    const shut = new Set(plan.releases.filter((release) => release.finished).map((release) => release.version))
    for (const node of plan.nodes) {
      if (node.release !== undefined && shut.has(node.release)) continue
      cards += 1
    }
  }
  return cards
}

test.describe('the graph window in a window', () => {
  let app: ElectronApplication
  let page: Page
  let cli: CliStub

  test.beforeAll(async () => {
    // A scratch profile with the stub as the active installation and a checkout
    // beside it, as `graph.spec.ts` does: without the first the window opens on
    // the picker, and without the second `plan.status` is refused before any
    // child runs (`NO_PLAN_CHECKOUT`) and there is no canvas to draw.
    cli = inRangeCliStub()
    cli.seedActiveInstallation()
    cli.seedActiveCheckout()
    app = await launchConsole({ args: cli.launchArgs(consoleDir), env: cli.env })
    page = await app.firstWindow()
    await page.waitForLoadState('domcontentloaded')
    await page.locator(NAV_GRAPH).click()
    await page.locator('button.graph-plan').first().click()
    await page.locator(CANVAS).waitFor()
  })

  test.afterAll(async () => {
    await app?.close()
    cli.remove()
  })

  test('draws the whole document the stub answers, and no window card at all', async () => {
    // **Claim 1.** The stub refuses every word of this read but `--all`,
    // `--project` and `--config`, and the installation's version is below the
    // window's floor -- so the picture is the committed document's, whole: every
    // card it holds is drawn, and the window's own "N done" card, which only a
    // window read draws, is nowhere on it.
    const canvas = page.locator(`section.graph ${CANVAS}`)
    await expect(canvas).toHaveCount(1)
    await expect(page.locator(`section.graph ${CARDS}`)).toHaveCount(fixtureCards())
    await expect(page.locator(`section.graph [data-key$=":#done"]`)).toHaveCount(0)
    // And nothing was refused: a read the stub refused draws its sentence in
    // place of the canvas, and the canvas is here.
    await expect(page.locator('section.graph .graph-notice')).toHaveCount(0)
  })

  test('draws only the window of a thousand tasks, and expands one done page in place', async () => {
    // **Claims 2 and 3.** The window is drawn by the real worker from the
    // hand-written document: six cards for a plan with a thousand tasks, and no
    // closed task among them. The page behind the "N done" card is then added to
    // the picture in hand -- two more cards, the window's own cards still there,
    // and the picture is still a canvas.
    const reading = (await page.evaluate(windowDraw())) as WindowReading
    expect(reading.error).toBeUndefined()
    const before = reading.before
    const after = reading.after
    expect(before, 'the window drew nothing').toBeDefined()
    expect(after, 'the page drew nothing').toBeDefined()
    if (before === undefined || after === undefined) return

    expect(before.canvas).toBe(1)
    expect(before.cards).toBe(WINDOW_CARDS)
    expect(before.keys.some((key) => key.endsWith(':T-0001'))).toBe(true)
    expect(before.keys.some((key) => key.endsWith(':#done'))).toBe(true)
    expect(before.keys.some((key) => key.endsWith(':D-0001')), 'a closed task was drawn before its page').toBe(false)

    expect(after.canvas).toBe(1)
    expect(after.cards).toBe(WINDOW_CARDS + 2)
    for (const id of ['D-0001', 'D-0002']) {
      expect(after.keys.some((key) => key.endsWith(`:${id}`)), `the page's ${id} is not drawn`).toBe(true)
    }
    for (const key of before.keys) {
      expect(after.keys, 'the page replaced the picture instead of adding to it').toContain(key)
    }
  })
})
