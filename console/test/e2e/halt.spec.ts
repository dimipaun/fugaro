// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt, end to end (console-fixes-late-nov plan, I-HALT; the contract
// is `docs/console-fixes-late-nov/contract-halt.md`, the decisions D3530, D3531
// and D3532; the console-fixes December plan's AM4 moves this spec onto the
// native menu, D3701).
//
// **What is real here.** The console, its dashboard, the **native Fleet menu**
// the entry point installs (AM1), the main process's confirmation window (HM2)
// and its outcome phase (AM2), the IPC handler RH registered, and the CLI spawn
// behind it: a real Electron app, a real `budget kill` child, and the console's
// own spawn log as the only witness of what was spawned. The one thing stood in
// for is the CLI's **database** -- the fixture binary answers `budget kill --all`
// with the sentence a real kill ends with and has no fleet to stop -- and the
// **count** the fixture's `budget show` reports is the seeded document.
//
// **What it is about, and why it is the task's red step.** The header's More
// control is gone (AM3), so a spec that still drove it cannot compile or run:
// `HEADER_MORE_SELECTOR` no longer resolves, which is AM4's red step. The halt is
// asked for the way an operator now asks for it -- the `fleet-halt` item of the
// application menu, clicked through `electronApp.evaluate` -- and the outcome is
// read where the shipped console now states it, the confirmation window's own
// outcome phase (AM2, D3701), not the header line the More menu drew.
//
// **Three facts, in one drive:** the menu's Halt Fleet, then Halt, spawns
// **exactly one** `budget kill`, whose argv is the contract's own words plus the
// installation's project; and the menu's Halt Fleet, then Cancel, spawns **none**
// -- the spawn count is still one at the end of the second case, which is the
// assertion that a Cancel really did not reach a child. Nothing else in this
// spec counts children: the console's other reads (`watch`, the rail's list, the
// version probe) are every one of them `budget show`'s or a read's, and only the
// kill row is filtered for.
//
// **Hermetic.** The only CLI is `test/fixtures/bin/fugaro` in a scratch
// directory, the only profile a scratch `--user-data-dir`, the spawn log the
// console's own opt-in at a scratch path, and no network is reached.

import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { expect, test } from '@playwright/test'
import type { ElectronApplication, Page } from '@playwright/test'

import { CONFIRM_ENTRY_URL } from '../../src/main/confirm'
import { HALT_FLEET_ITEM_ID } from '../../src/main/picker'
import { SPAWN_LOG_ENV } from '../../src/main/spawnlog'
import type { SpawnLogEntry } from '../../src/main/spawnlog'
import { APP_ENTRY_URL } from '../../src/main/protocol'
import {
  CANCEL_LABEL,
  HALT_CLOSE_LABEL,
  HALT_LABEL as CONFIRM_HALT_LABEL,
  TITLE_HALT,
  TITLE_HALT_OUTCOME,
  haltQuestion,
} from '../../src/renderer/confirm'
import { HALTED_LINE, HALT_KILL_ARGV, HALT_REASON } from '../../src/shared/halt'
import { inRangeCliStub } from '../support/cliStub'
import type { CliStub } from '../support/cliStub'
import { focusConfirm } from '../support/confirmFocus'
import { launchConsole } from '../support/launch'

const consoleDir = join(__dirname, '..', '..')

/** PROJECT is the installation every case halts on. It is a name, never a person
 * or a real repository: the kill lands in this project's fleet and nowhere. */
const PROJECT = 'e2e'

/** RUNNING is how many runs the seeded `budget show --all --json` reports, and
 * so the number the window states. Three, so a window that drew a count from
 * anywhere but this document -- a constant, the number of repositories -- is a
 * different number and a red case. */
const RUNNING = 3

/** BUDGET is that document, in the shape `budget show --json` marshals: the
 * top-level `running` array is the whole count (F2), whatever else the document
 * carries. */
const BUDGET = Object.freeze({
  version: 1,
  running: Object.freeze([
    Object.freeze({ id: 'run-a', repository: 'owner/repo-a', status: 'running' }),
    Object.freeze({ id: 'run-b', repository: 'owner/repo-b', status: 'running' }),
    Object.freeze({ id: 'run-c', repository: 'owner/repo-b', status: 'running' }),
  ]),
})

/** Running is one launched console: the app, its dashboard, the stub behind it
 * and the spawn log. */
interface Running {
  readonly app: ElectronApplication
  readonly page: Page
  readonly stub: CliStub
  /** spawns is the spawn log as it stands now: the console appends to it as it
   * works, so it is read afresh every time. */
  spawns(): readonly SpawnLogEntry[]
  close(): Promise<void>
}

/** readSpawnLog parses the log at `path`, and answers nothing when there is no
 * file -- unset, unreadable, never written -- which is the honest answer and why
 * the case that asserts no kill asserts a length. */
function readSpawnLog(path: string): readonly SpawnLogEntry[] {
  let text: string
  try {
    text = readFileSync(path, 'utf8')
  } catch {
    return []
  }
  return text
    .split('\n')
    .filter((line) => line.trim() !== '')
    .map((line) => JSON.parse(line) as SpawnLogEntry)
}

/** kills is the spawn log's kill rows, and **the whole of what this spec
 * counts**: `budget kill` is the one argv in the fleet halt's reach, so a record
 * whose second and third words are `budget kill` is one child that halted
 * something, and no read of the console's can be mistaken for it. */
function kills(spawns: readonly SpawnLogEntry[]): readonly SpawnLogEntry[] {
  return spawns.filter((entry) => entry.argv[1] === 'budget' && entry.argv[2] === 'kill')
}

/** start launches the console against a fresh stub, a fresh profile and the
 * spawn log switched on at a scratch path. The installation is the stub itself,
 * seeded as the active one, so the handshake reaches the dashboard and the
 * application menu installs the Fleet item the cases drive. */
async function start(): Promise<Running> {
  const stub = inRangeCliStub()
  const scratch = mkdtempSync(join(tmpdir(), 'fugaro-console-halt-'))
  const spawnLog = join(scratch, 'spawn.jsonl')
  stub.seedActiveInstallation(PROJECT)
  stub.seedSpend({ budget: { document: BUDGET } })
  const app = await launchConsole({
    args: stub.launchArgs(consoleDir),
    env: { ...stub.env, [SPAWN_LOG_ENV]: spawnLog },
  })
  const page = await app.firstWindow({ timeout: 15_000 })
  await page.waitForLoadState('domcontentloaded')
  expect(page.url()).toBe(APP_ENTRY_URL)
  return {
    app,
    page,
    stub,
    spawns: () => readSpawnLog(spawnLog),
    async close(): Promise<void> {
      await app.close()
      rmSync(scratch, { recursive: true, force: true })
      stub.remove()
    },
  }
}

/** haltItemEnabled reads the Fleet menu's halt item as the running app installed
 * it: whether the item is there at all, and whether it is live. The handshake
 * lands after the window does (`onDecided` redraws the menu from it), so this is
 * what the first case waits on rather than the document. */
function haltItemEnabled(app: ElectronApplication): Promise<boolean> {
  return app.evaluate(({ Menu }, id) => {
    for (const top of Menu.getApplicationMenu()?.items ?? []) {
      for (const item of top.submenu?.items ?? []) {
        if (item.id === id) return item.enabled === true
      }
    }
    return false
  }, HALT_FLEET_ITEM_ID)
}

/** openHalt drives the native menu the way an operator does: the application
 * menu's `fleet-halt` item, clicked through the main process -- the same door
 * the accelerator opens. It answers nothing about the window: the case that
 * called it waits for the window itself (`confirmWindow`), so a halt that opened
 * none is that wait's failure rather than this helper's. */
async function openHalt(app: ElectronApplication): Promise<void> {
  const clicked = await app.evaluate(({ Menu }, id) => {
    for (const top of Menu.getApplicationMenu()?.items ?? []) {
      for (const item of top.submenu?.items ?? []) {
        if (item.id === id) {
          item.click()
          return true
        }
      }
    }
    return false
  }, HALT_FLEET_ITEM_ID)
  expect(clicked, `the application menu has no ${HALT_FLEET_ITEM_ID} item`).toBe(true)
}

/** confirmWindow is the confirmation window among the app's windows, found by
 * the document it loads rather than by its title (`launch.spec.ts` reads it the
 * same way, for the same reason: the title is the `BrowserWindow`'s own). */
async function confirmWindow(app: ElectronApplication): Promise<Page> {
  let found: Page | null = null
  await expect
    .poll(
      () => {
        found = app.windows().find((page) => page.url() === CONFIRM_ENTRY_URL) ?? null
        return found === null ? 'none' : 'there'
      },
      { timeout: 15_000, message: 'the confirmation window never opened' },
    )
    .toBe('there')
  if (found === null) throw new Error('the confirmation window went away between the poll and this line')
  await focusConfirm(app)
  return found
}

/** outcomeWindow is the same confirmation document **after the halt ran**: main
 * opens it on the outcome phase (AM2, D3701), so it is found by the window the
 * question came from and then waited for the phase -- the one Close button that
 * no question has -- rather than for the window, which a case could otherwise
 * read back as the question it has just answered. */
async function outcomeWindow(app: ElectronApplication): Promise<Page> {
  const confirm = await confirmWindow(app)
  await expect(confirm.getByRole('button', { name: HALT_CLOSE_LABEL })).toHaveCount(1, {
    timeout: 15_000,
  })
  return confirm
}

/** pressUntilClosed presses one of the window's own buttons until the main
 * process has taken the answer, and answers when the window is gone.
 *
 * Halt is the button that carries main's readiness delay: a click inside it is
 * refused with `CONFIRM_NOT_YET` and **decides nothing**, the window stays open
 * on the same frozen question and the next click is the one that counts -- which
 * is exactly what this loop is, the operator's click and then the same click
 * again. Cancel is taken at any time (a `no` decides whatever the clock says),
 * so its first press closes the window and the loop ends there. */
async function pressUntilClosed(confirm: Page, label: string): Promise<void> {
  await expect
    .poll(
      async () => {
        if (confirm.isClosed()) return 'answered'
        try {
          await confirm.getByRole('button', { name: label }).click({ timeout: 3_000 })
        } catch (error) {
          // A click that lands while the window is going away is the answer that
          // was just taken, and the window's own state decides. A button that is
          // not there yet is a Playwright timeout, which is the poll's to retry;
          // every other failure is this spec's and is rethrown.
          if (confirm.isClosed()) return 'answered'
          if (error instanceof Error && error.name === 'TimeoutError') return 'waiting'
          throw error
        }
        return confirm.isClosed() ? 'answered' : 'waiting'
      },
      { timeout: 20_000, intervals: [100], message: `the ${label} click was never taken` },
    )
    .toBe('answered')
}

test.describe('the fleet halt', () => {
  // One window, one page, and the two cases in order: the second is about the
  // child the first one spawned not being spawned again. The timeout is the
  // file's own rather than the 30s default because the first case waits for the
  // entry's boot and a real child on a loaded machine.
  test.describe.configure({ mode: 'serial', timeout: 90_000 })

  let running: Running

  test.beforeAll(async () => {
    running = await start()
    await running.page.waitForSelector('body > header.console-header', {
      state: 'attached',
      timeout: 20_000,
    })
    // The menu is installed before the handshake lands and redrawn after it
    // (`onDecided`), so the item is live only once the answer is in. Waiting for
    // it here means the click below reaches a live item, which is the door this
    // spec is about.
    await expect.poll(() => haltItemEnabled(running.app), { timeout: 20_000 }).toBe(true)
  })

  test.afterAll(async () => {
    await running?.close()
  })

  test('Halt spawns the one kill argv, and no second child', async () => {
    // The premise: nothing has halted anything yet, so the count below is this
    // case's own child and not a leftover.
    expect(kills(running.spawns())).toHaveLength(0)

    await openHalt(running.app)
    const confirm = await confirmWindow(running.app)

    // The window is the halt's, and its question is the count main read from the
    // seeded document and the project the kill lands in -- both of them, so a
    // window that asked about the wrong project or stated a number of its own is
    // red here rather than at the spawn.
    await expect(confirm.locator('#confirm-status')).toHaveText(
      haltQuestion({ kind: 'halt', project: PROJECT, count: RUNNING }),
    )
    await expect(confirm.getByRole('heading', { name: TITLE_HALT })).toHaveCount(1)

    await pressUntilClosed(confirm, CONFIRM_HALT_LABEL)

    // The outcome phase (AM2, D3701): the same document reports what became of
    // the halt -- the console's own line, stated where a menu-driven halt has a
    // window to state it in -- and the one Close takes it away.
    const outcome = await outcomeWindow(running.app)
    await expect(outcome.locator('#confirm-status')).toHaveText(HALTED_LINE)
    await expect(outcome.getByRole('heading', { name: TITLE_HALT_OUTCOME })).toHaveCount(1)
    await pressUntilClosed(outcome, HALT_CLOSE_LABEL)

    // **The whole of the security claim**: exactly one child, and its argv is the
    // contract's own words -- `--all` is every repository of the installation's
    // project, the reason is one argument, and the project is main's own read of
    // the active installation. Nothing here is a word a renderer sent.
    const spawned = kills(running.spawns())
    expect(spawned).toHaveLength(1)
    const record = spawned[0]
    // The words after the binary: the contract's own argv -- `--all`, and the
    // reason as one argument, `HALT_REASON` inside it -- and then the
    // installation's project, which is main's read and not a renderer's word.
    expect(record?.argv.slice(1)).toEqual([...HALT_KILL_ARGV, '--project', PROJECT])
    expect(record?.project).toBe(PROJECT)
  })

  test('Cancel spawns none: the fleet is still the one child', async () => {
    // The first case left exactly one kill in the log; the assertion is made
    // again here so this case cannot pass on a console that spawned nothing at
    // all -- the difference between "no second kill" and "no kill" is the whole
    // of what this case is for.
    expect(kills(running.spawns())).toHaveLength(1)

    await openHalt(running.app)
    const confirm = await confirmWindow(running.app)

    // The count is read again for this question, so the window states it: the
    // dialog is not a cached one from the case above.
    await expect(confirm.locator('#confirm-status')).toHaveText(
      haltQuestion({ kind: 'halt', project: PROJECT, count: RUNNING }),
    )

    await pressUntilClosed(confirm, CANCEL_LABEL)

    // The check on the check: Cancel reached the same door a Halt does -- a
    // window really opened, stated the count and really answered -- and no child
    // came of it. A cancel opens no outcome window (AM2), so the kill count is
    // the whole of what this case asserts about it.
    expect(kills(running.spawns())).toHaveLength(1)
  })
})
