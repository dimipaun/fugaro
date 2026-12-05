// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The stage timings end to end (the console-fixes-dec plan's I-PERF, D3715; the
// contract `docs/console-fixes-dec/contract-perf.md`).
//
// Three modules meet here and nowhere else: **GF4** times the Graph's load,
// **CL2** the Coordinator's, and **GF7** receives the record in the main process
// and appends it to the rotated `perf.jsonl` in the console's log folder.
// C-PERF is the wire the three agree on, and this file is the one place a real
// window proves the whole path: the screen's timer, the preload member, the IPC
// operation and the file on disk. `perf.test.ts` holds the contract to itself,
// `perflog.test.ts` the writer, and neither has a screen or a window.
//
// **The Graph is opened by its tab**, so the line it writes is the entry's own:
// `fetch` is the child read the entry measures, and `transform`, `layout` and
// `render` are the screen's -- the closed set of four the contract names, which
// is the line the owner's walkthrough (plan acceptance 1010) reads back. A later
// cached paint writes its own line without `fetch` (the contract's partial map),
// so the case below is about the line that carries all four.
//
// **The Coordinator is drawn the way `coordinator.spec.ts` draws it.** Its tab
// sits behind `ORCHESTRATOR_MAP_CLI_FLOOR`, and the stub this suite installs
// reports `CLI_VERSION_BUILT_AGAINST` -- below the floor -- so the tab is its own
// sentence and spawns no read at all. What is under test here is the timing
// path and not the tab's floor, so the spec mounts the compiled screen into the
// window's own document and loads the committed map through the console's own
// decoder, exactly as the Coordinator goldens do: the screen's timer, the real
// preload bridge, the real main-process handler and the real file are all
// exercised. Its line carries the three stages a load runs -- `fetch` is the
// entry's read, and a mounted load makes none, which the contract's partial map
// admits.
//
// **The log path is the app's own.** GF7 appends to `app.getPath('logs')`, and
// it is read back through `app.evaluate` rather than guessed: the profile is a
// scratch one, so no spec reads or writes the machine's own log folder.
//
// **No golden lives here**: this spec reads a file and never a pixel, so there
// is nothing to record.

import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

import { expect, test } from '@playwright/test'
import type { ElectronApplication, Page } from '@playwright/test'

import { PERF_LOG_FILE } from '../../src/main/perflog'
import { PERF_STAGES } from '../../src/shared/perf'
import type { PerfRecord, PerfScreen } from '../../src/shared/perf'
import { inRangeCliStub } from '../support/cliStub'
import type { CliStub } from '../support/cliStub'
import { launchConsole } from '../support/launch'

// `test/e2e/x.spec.ts` is two levels below the console's own directory.
const consoleDir = join(__dirname, '..', '..')

/** NAV_GRAPH is the navigation's own door to the Graph view. */
const NAV_GRAPH = 'nav.console-views button.console-view[data-view="graph"]'

/** CANVAS is the picture the layout worker's answer is drawn into: the screen
 * falls back to the list when the worker answers nothing, so waiting for it is
 * waiting for the load whose timings are asserted. */
const CANVAS = 'svg.graph-canvas'

/** MAP_FIXTURE is the committed `orchestrator map --json` document: the shape
 * `ee/orchestrator` writes and `coordinator.test.ts` draws its screen from. */
const MAP_FIXTURE = join(consoleDir, 'test', 'fixtures', 'orchestrator-map.json')

/** MAP is the fixture's document, read once, as the window's decoder takes it. */
const MAP: unknown = JSON.parse(readFileSync(MAP_FIXTURE, 'utf8'))

/** The compiled modules the mounted Coordinator screen is made of, in the set
 * `coordinator.spec.ts` registers for its goldens plus the two the timer added
 * (C-PERF's `renderer/perf.js` and the contract it reads, `shared/perf.js`).
 * Nothing else may be reachable: the registry below refuses a specifier that is
 * not a relative path, so a bundle that grew an import of `node:` or of a
 * package fails here rather than in a window with no Node in it. */
const MODULES: readonly string[] = Object.freeze([
  'shared/availability.js',
  'shared/sanitize.js',
  'shared/shortid.js',
  'shared/notice.js',
  'shared/version.js',
  'shared/schema.js',
  'shared/perf.js',
  'renderer/app.js',
  'renderer/skeleton.js',
  'renderer/screens/reading.js',
  'renderer/section.js',
  'renderer/graph/layout-client.js',
  'renderer/perf.js',
  'renderer/screens/coordinator.js',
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

/** FACTORY is a DOM-backed `CoordinatorFactory`: one wrapper per element, so the
 * screen's own narrow interface is served by a real node, in the namespace the
 * tag needs -- the picture is SVG geometry, and `createNS` is the second method
 * this screen's factory has. `node` is the harness's handle on the element and
 * is never visible to the screen. */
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

/** draw is the expression the window evaluates: decode the map through the
 * console's own door, lay it out with the real worker, and mount what the screen
 * draws. It answers a promise, because the layout is the worker's:
 * `executeJavaScript` waits for it, and the screen's timer has finished by the
 * time it resolves. */
function draw(theme: string): string {
  return `(function () {
${LOADER}${MODULES.map(moduleSource).join('\n')}${FACTORY}
var schema = load('/shared/schema.js');
var coordinator = load('/renderer/screens/coordinator.js');
var decoded = schema.decodeOrchestratorMap(${JSON.stringify(MAP)});
if (!decoded.ok) return Promise.resolve({ error: 'the decoder refused the document: ' + decoded.skew.because });
var factory = domFactory();
var screen = coordinator.coordinatorScreen(factory, ${JSON.stringify(theme)});
return screen.load(decoded.value).then(function (drawn) {
  if (drawn === null) return { error: 'the screen answered no drawing for the document' };
  var previous = document.getElementById('coordinator-mount');
  if (previous) previous.remove();
  var host = document.createElement('div');
  host.id = 'coordinator-mount';
  host.appendChild(drawn.node);
  document.body.appendChild(host);
  return { nodes: host.querySelectorAll('g.coordinator-node').length };
});
})()`
}

/** perfLines is the log file's records, read afresh: GF7 appends one JSON line
 * per load, and a file that is not there yet is an empty log rather than an
 * error -- the first record is what creates it. */
function perfLines(path: string): readonly PerfRecord[] {
  if (!existsSync(path)) return []
  return readFileSync(path, 'utf8')
    .split('\n')
    .filter((line) => line !== '')
    .map((line) => JSON.parse(line) as PerfRecord)
}

/** screenRecords is the lines one screen wrote. */
function screenRecords(path: string, screen: PerfScreen): readonly PerfRecord[] {
  return perfLines(path).filter((record) => record.screen === screen)
}

/** waitForScreen is the line a screen wrote, once it has: the main process
 * appends it after the screen's own `finish`, so the spec waits for the file
 * rather than for a sleep. */
async function waitForScreen(path: string, screen: PerfScreen): Promise<PerfRecord> {
  await expect
    .poll(() => screenRecords(path, screen).length, { message: `no ${screen} line in ${path}`, timeout: 15_000 })
    .toBeGreaterThan(0)
  const [first] = screenRecords(path, screen)
  if (first === undefined) throw new Error(`the ${screen} line went missing between reads`)
  return first
}

test.describe('the perf log in a window', () => {
  test.describe.configure({ mode: 'serial' })

  let app: ElectronApplication
  let page: Page
  let cli: CliStub
  let logPath: string

  test.beforeAll(async () => {
    cli = inRangeCliStub()
    cli.seedActiveInstallation()
    // The Graph's read is `plan status`, which resolves `docs/` from the CLI's
    // working directory: an installation that records no checkout is refused
    // before any child runs, and the tab would draw that refusal instead of the
    // load this spec times.
    cli.seedActiveCheckout()
    app = await launchConsole({ args: cli.launchArgs(consoleDir), env: cli.env })
    page = await app.firstWindow()
    await page.waitForLoadState('domcontentloaded')
    const logs = await app.evaluate(({ app: electronApp }) => electronApp.getPath('logs'))
    logPath = join(logs, PERF_LOG_FILE)
  })

  test.afterAll(async () => {
    await app?.close()
    cli.remove()
  })

  test('opening the Graph writes one line with the four stages', async () => {
    await page.locator(NAV_GRAPH).click()
    // The canvas is the worker's answer drawn: the screen falls back to the list
    // when there is none, and the load whose line this case asserts is the one
    // that painted it.
    await page.locator(CANVAS).waitFor()
    // The entry measures the child read as `fetch` and the screen the other
    // three, so the canvas read's line is the whole closed set. A later cached
    // paint writes its own line without `fetch`, so the case waits for the line
    // that carries all four rather than for the first one.
    const fourStages = (record: PerfRecord): boolean => PERF_STAGES.every((stage) => stage in record.stages)
    await expect
      .poll(() => screenRecords(logPath, 'graph').some(fourStages), {
        message: `no four-stage graph line in ${logPath}`,
        timeout: 15_000,
      })
      .toBe(true)
    const line = screenRecords(logPath, 'graph').find(fourStages)
    expect(line).toBeDefined()
    expect(Object.keys(line?.stages ?? {}).sort()).toEqual([...PERF_STAGES].sort())
    // The fixture draws a graph: a line of zero nodes would be a load that never
    // reached the picture, and the timing of nothing.
    expect(line?.nodes).toBeGreaterThan(0)
  })

  test('the Coordinator’s load writes one line with its stages', async () => {
    const result = (await app.evaluate(async ({ BrowserWindow }, source) => {
      const window = BrowserWindow.getAllWindows()[0]
      if (window === undefined) return { error: 'the console has no window' }
      return (await window.webContents.executeJavaScript(source, true)) as { readonly error?: string }
    }, draw('light'))) as { readonly error?: string; readonly nodes?: number }
    expect(result.error).toBeUndefined()
    // The drawing is the fixture's own orchestrators: a mount that drew nothing
    // would be a load that never reached the screen.
    expect(result.nodes).toBeGreaterThan(0)

    const line = await waitForScreen(logPath, 'coordinator')
    expect(line.screen).toBe('coordinator')
    expect(line.nodes).toBeGreaterThan(0)
    // The load's stages are the screen's own three -- `fetch` is the entry's
    // read, and a mounted load makes none -- and every one is from the closed
    // set the contract names.
    expect(Object.keys(line.stages).sort()).toEqual(['layout', 'render', 'transform'])
  })
})
