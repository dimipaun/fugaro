// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt, end to end (console-fixes-late-nov plan, I-HALT; the contract
// is `docs/console-fixes-late-nov/contract-halt.md`, the decisions D3530, D3531
// and D3532).
//
// **What is real here.** The console, its dashboard, the header's own More menu
// (HM1), the main process's confirmation window (HM2), the IPC handler RH
// registered, and the CLI spawn behind it: a real Electron app, a real
// `budget kill` child, and the console's own spawn log as the only witness of
// what was spawned. The one thing stood in for is the CLI's **database** -- the
// fixture binary answers `budget kill --all` with the sentence a real kill ends
// with and has no fleet to stop -- and the **count** the fixture's `budget show`
// reports is the seeded document.
//
// **What it is about, and why it is the task's red step.** I-HALT is the task
// that put the real factory behind `main/halt-entry.ts` in place of the stub
// that answered `cancelled` and spawned nothing. With the stub in place this
// spec's first case fails on the spawn log -- no child named `kill` is there --
// and its second passes for the wrong reason, which is why the first is the one
// the plan names.
//
// **Three facts, in one drive:** More, then Halt fleet, then Halt, spawns
// **exactly one** `budget kill`, whose argv is the contract's own words plus the
// installation's project; and More, Halt fleet, then Cancel, spawns **none** --
// the spawn count is still one at the end of the second case, which is the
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
import { SPAWN_LOG_ENV } from '../../src/main/spawnlog'
import type { SpawnLogEntry } from '../../src/main/spawnlog'
import { APP_ENTRY_URL } from '../../src/main/protocol'
import {
  CANCEL_LABEL,
  HALT_LABEL as CONFIRM_HALT_LABEL,
  TITLE_HALT,
  haltQuestion,
} from '../../src/renderer/confirm'
import {
  HALTED_LINE,
  HALT_LABEL,
  HALT_NOTHING_LINE,
  MORE_BUTTON_CLASS,
  MORE_ITEM_CLASS,
  MORE_MENU_ID,
  MORE_OUTCOME_CLASS,
} from '../../src/renderer/entry'
import { HALT_KILL_ARGV, HALT_REASON } from '../../src/shared/halt'
import { inRangeCliStub } from '../support/cliStub'
import type { CliStub } from '../support/cliStub'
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

/** HEADER_MORE_SELECTOR is the header's own More control as the entry draws it:
 * a direct child of the shell's `header`, so the selector cannot reach anything
 * a screen mounted into the body. */
const HEADER_MORE_SELECTOR = `body > header .${MORE_BUTTON_CLASS}`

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
 * header's More control is drawn on it. */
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
  return found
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

/** openHalt drives the header's More menu the way an operator does -- the
 * control, then the menu's one item -- and answers as soon as the item has been
 * clicked. It answers nothing about the window: the case that called it waits
 * for the window itself (`confirmWindow`), so a halt that opened none is that
 * wait's failure rather than this helper's. */
async function openHalt(page: Page): Promise<void> {
  await page.locator(HEADER_MORE_SELECTOR).click()
  const item = page.locator(`#${MORE_MENU_ID} .${MORE_ITEM_CLASS}`)
  // The menu's one item is the halt's (HM1): a console whose More menu offered
  // something else would be a red case here rather than a window this spec then
  // asserted about.
  await expect(item).toHaveText(HALT_LABEL)
  await item.click()
}

/** theOutcome is the menu's one line, read afresh: the renderer writes it when
 * the answer to `haltFleet` lands, so it is what a case waits on rather than a
 * sleep. */
function theOutcome(page: Page): Promise<string> {
  return page.locator(`.${MORE_OUTCOME_CLASS}`).innerText()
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
    await running.page.waitForSelector(HEADER_MORE_SELECTOR, { state: 'attached', timeout: 20_000 })
  })

  test.afterAll(async () => {
    await running?.close()
  })

  test('Halt spawns the one kill argv, and no second child', async () => {
    // The premise: nothing has halted anything yet, so the count below is this
    // case's own child and not a leftover.
    expect(kills(running.spawns())).toHaveLength(0)

    await openHalt(running.page)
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
    await expect.poll(() => theOutcome(running.page), { timeout: 15_000 }).toBe(HALTED_LINE)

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

    await openHalt(running.page)
    const confirm = await confirmWindow(running.app)

    // The count is read again for this question, so the window states it: the
    // dialog is not a cached one from the case above.
    await expect(confirm.locator('#confirm-status')).toHaveText(
      haltQuestion({ kind: 'halt', project: PROJECT, count: RUNNING }),
    )

    await pressUntilClosed(confirm, CANCEL_LABEL)
    await expect.poll(() => theOutcome(running.page), { timeout: 15_000 }).toBe(HALT_NOTHING_LINE)

    // The check on the check: Cancel reached the same door a Halt does -- a
    // window really opened, stated the count and really answered -- and no child
    // came of it.
    expect(kills(running.spawns())).toHaveLength(1)
  })
})
