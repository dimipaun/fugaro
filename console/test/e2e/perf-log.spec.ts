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
// **Both tabs are opened for real.** The Graph is clicked and its canvas waited
// for; the Coordinator is clicked and its map read, which the stub answers from
// the committed `test/fixtures/orchestrator-map.json` at a version at or above
// `ORCHESTRATOR_MAP_CLI_FLOOR`, so the tab draws its picture rather than its
// floor sentence. Each load's line carries the whole closed set of four stages:
// the entry measures the child read as `fetch` (the Graph's `plan status` and
// the Coordinator's `orchestrator map`) and hands its timer to the screen, which
// adds `transform`, `layout` and `render` -- the acceptance's "one line each,
// with four stages".
//
// **The log path is the app's own, and it is a scratch one.** GF7 appends to
// `app.getPath('logs')`, which on macOS is `~/Library/Logs/<AppName>` and
// ignores `--user-data-dir` and the stub's `HOME`: left alone, this spec would
// read and grow the owner's real `perf.jsonl`. So the log folder is moved into a
// scratch directory with `app.setAppLogsPath` before the first read -- the writer
// is built lazily on the first record, so the move lands -- and the file is read
// back from there. No spec touches the machine's log folder.
//
// **No golden lives here**: this spec reads a file and never a pixel, so there
// is nothing to record.

import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { expect, test } from '@playwright/test'
import type { ElectronApplication, Page } from '@playwright/test'

import { PERF_LOG_FILE } from '../../src/main/perflog'
import { PERF_STAGES } from '../../src/shared/perf'
import type { PerfRecord, PerfScreen } from '../../src/shared/perf'
import { ORCHESTRATOR_MAP_CLI_FLOOR } from '../../src/shared/version'
import { installCliStub } from '../support/cliStub'
import type { CliStub } from '../support/cliStub'
import { launchConsole } from '../support/launch'

// `test/e2e/x.spec.ts` is two levels below the console's own directory.
const consoleDir = join(__dirname, '..', '..')

/** NAV_GRAPH and NAV_COORDINATOR are the navigation's own doors to the two views
 * whose loads are timed. */
const NAV_GRAPH = 'nav.console-views button.console-view[data-view="graph"]'
const NAV_COORDINATOR = 'nav.console-views button.console-view[data-view="coordinator"]'

/** CANVAS is the picture the Graph's layout worker paints: the screen falls back
 * to the list when the worker answers nothing, so waiting for it is waiting for
 * the load whose timings are asserted. */
const CANVAS = 'svg.graph-canvas'

/** STUB_VERSION is what the stub prints: at or above `ORCHESTRATOR_MAP_CLI_FLOOR`,
 * so the Coordinator tab reads its map rather than naming the CLI it needs. It is
 * a plain release above the console's supported minors, which `classifyCliVersion`
 * answers `ok` for, so the dashboard -- and not the refusal document -- is drawn. */
const STUB_VERSION = ORCHESTRATOR_MAP_CLI_FLOOR ?? '0.29.0'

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

/** stagesOf is the stages a screen's whole read times. The Graph's first paint
 * is its overview, which lays nothing out. */
function stagesOf(screen: PerfScreen): readonly string[] {
  return screen === 'graph' ? PERF_STAGES.filter((stage) => stage !== 'layout') : PERF_STAGES
}

/** waitForScreen is the whole read's line a screen wrote, once it has: a later
 * cached paint writes its own line without `fetch`. The main process appends it
 * after the screen's own `finish`, so the spec waits for the file rather than
 * for a sleep. */
async function waitForScreen(path: string, screen: PerfScreen): Promise<PerfRecord> {
  const whole = (record: PerfRecord): boolean => stagesOf(screen).every((stage) => stage in record.stages)
  await expect
    .poll(() => screenRecords(path, screen).some(whole), {
      message: `no whole ${screen} line in ${path}`,
      timeout: 15_000,
    })
    .toBe(true)
  const line = screenRecords(path, screen).find(whole)
  if (line === undefined) throw new Error(`the ${screen} line went missing between reads`)
  return line
}

test.describe('the perf log in a window', () => {
  test.describe.configure({ mode: 'serial' })

  let app: ElectronApplication
  let page: Page
  let cli: CliStub
  let logDir = ''
  let logPath = ''

  test.beforeAll(async () => {
    cli = installCliStub(STUB_VERSION)
    cli.seedActiveInstallation()
    // The Graph's read is `plan status`, which resolves `docs/` from the CLI's
    // working directory: an installation that records no checkout is refused
    // before any child runs, and the tab would draw that refusal instead of the
    // load this spec times. The Coordinator's map read needs none.
    cli.seedActiveCheckout()
    app = await launchConsole({ args: cli.launchArgs(consoleDir), env: cli.env })
    // Move the log folder into scratch before the first read: the writer is built
    // lazily on the first record, so this is the path it will use.
    logDir = mkdtempSync(join(tmpdir(), 'fugaro-perf-logs-'))
    await app.evaluate(({ app: electronApp }, dir) => electronApp.setAppLogsPath(dir), logDir)
    logPath = join(logDir, PERF_LOG_FILE)
    page = await app.firstWindow()
    await page.waitForLoadState('domcontentloaded')
  })

  test.afterAll(async () => {
    await app?.close()
    cli.remove()
    if (logDir !== '') rmSync(logDir, { recursive: true, force: true })
  })

  test('opening the Graph writes one line with the stages of its overview', async () => {
    await page.locator(NAV_GRAPH).click()
    // The canvas is the worker's answer drawn: the screen falls back to the list
    // when there is none, and the load whose line this case asserts is the one
    // that painted it.
    await page.locator('button.graph-plan').first().waitFor()
    const line = await waitForScreen(logPath, 'graph')
    expect(line.screen).toBe('graph')
    expect(Object.keys(line.stages).sort()).toEqual([...stagesOf('graph')].sort())
    // The fixture draws a graph: a line of zero nodes would be a load that never
    // reached the picture, and the timing of nothing.
    expect(line.nodes).toBeGreaterThan(0)
  })

  test('opening the Coordinator writes one line with the four stages', async () => {
    await page.locator(NAV_COORDINATOR).click()
    // The map read and its drawing: the entry measures the child read as `fetch`
    // and the screen adds the other three, so the line this case reads back is
    // the whole closed set.
    const line = await waitForScreen(logPath, 'coordinator')
    expect(line.screen).toBe('coordinator')
    expect(Object.keys(line.stages).sort()).toEqual([...PERF_STAGES].sort())
    // The committed map carries orchestrators: a line of zero nodes would be a
    // load that never reached the drawing.
    expect(line.nodes).toBeGreaterThan(0)
  })
})
