// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt's main-process factory (console-fixes-late-nov plan, HM2; the
// contract is `docs/console-fixes-late-nov/contract-halt.md`, the decisions are
// D3530, D3531 and D3532).
//
// **What this file holds.** Five properties, each one a way a kill path can be
// wrong:
//
//   1. **Cancel halts nothing.** The count read is the only child a declined
//      dialog ever spawns: the kill argv is reachable from a yes alone, and the
//      test reads that off the spawner rather than off a flag;
//   2. **Halt spawns exactly the contract's kill argv** -- `budget kill --all
//      --reason <reason>`, the one new argv, with the reason as a single word;
//   3. **an unknown count still offers Halt** (D3532). A read that fails, exits
//      non-zero or prints something that is not the document is not a refusal:
//      the question goes to the window with `count: null` and the kill still
//      happens on a yes;
//   4. **a second call while the dialog is open is `busy`**, with no second
//      window and no second count read;
//   5. **a finished halt is stated** (D3701). The two outcomes a person must be
//      told about -- a halt that happened and a kill the CLI refused -- reach
//      the window's outcome phase, and the two that have nothing to say (a
//      Cancel the operator just made, a `busy` that opened no window) do not.
//
// The last describe drives the **real** confirmation window
// (`createConfirmWindow`) rather than a fake confirmer, because the property it
// holds can only be observed there: the answer that kills is the answer from the
// window's own top frame, and an answer from the dashboard's decides nothing.

import { describe, expect, it } from 'vitest'

import type { Session } from 'electron'

import {
  CONFIRM_ENTRY_URL,
  CONFIRM_READY_DELAY_MS,
  confirmChannel,
  confirmSubjectID,
  createConfirmWindow,
} from '../../src/main/confirm'
import type { ConfirmWindowSeams } from '../../src/main/confirm'
import {
  HALT_CONFIRM_PREFIX,
  HALT_LINE_MAX,
  HALT_NO_STATUS,
  HALT_UNREACHABLE,
  createHaltFleet,
  haltConfirmID,
  haltConfirmer,
} from '../../src/main/halt'
import { SENDER_REFUSAL } from '../../src/main/ipc'
import type { ConsoleEventLike, IpcMainLike } from '../../src/main/ipc'
import type { HaltView } from '../../src/main/launch'
import { HALT_COUNT_ARGV, HALT_KILL_ARGV, HALT_REASON } from '../../src/shared/halt'
import type { HaltOutcome, HaltQuestion, HaltRun, HaltSpawner } from '../../src/shared/halt'

const PROJECT = 'sandbox'
const APP_PATH = '/opt/fugaro-console'

/** RUNNING is `budget show --all --json`'s document with three runs in flight.
 * The halt counts the **top-level `running` array** and nothing else (F2), so the
 * document carries two other members a reader that guessed at the shape would
 * have picked up instead. */
const RUNNING = JSON.stringify({
  halted: false,
  repositories: ['owner/repo-a', 'owner/repo-b'],
  running: [{ task: 'a' }, { task: 'b' }, { task: 'c' }],
})

/** HALTED is what both argv answer with when they succeed. */
const OK: HaltRun = { code: 0, stdout: '', stderr: '' }

/** over builds the factory over a spawner that records every argv and a
 * confirmer that answers what the case says.
 *
 * `hold` keeps the question open, which is the only way a case can have two
 * calls in flight at once -- the busy answer is about a dialog that is on screen
 * and unanswered, and a confirmer that answered at once could not produce that
 * state. */
function over(
  options: {
    readonly count?: HaltRun | 'throws'
    readonly kill?: HaltRun | 'throws'
    readonly yes?: boolean
    readonly hold?: boolean
  } = {},
): {
  readonly spawned: readonly string[][]
  readonly questions: readonly HaltQuestion[]
  readonly outcomes: readonly HaltOutcome[]
  readonly halt: () => Promise<unknown>
  readonly answer: (yes: boolean) => void
} {
  const spawned: string[][] = []
  const questions: HaltQuestion[] = []
  const outcomes: HaltOutcome[] = []
  let resolveQuestion: ((yes: boolean) => void) | null = null
  const spawn: HaltSpawner = async (argv: readonly string[]): Promise<HaltRun> => {
    spawned.push([...argv])
    if (argv[1] === 'show') {
      if (options.count === 'throws') throw new Error('the child could not be started')
      return options.count ?? { code: 0, stdout: RUNNING, stderr: '' }
    }
    if (options.kill === 'throws') throw new Error('the child could not be started')
    return options.kill ?? OK
  }
  const openConfirm = (question: HaltQuestion): Promise<boolean> =>
    new Promise<boolean>((resolve) => {
      questions.push(question)
      if (options.hold === true) resolveQuestion = resolve
      else resolve(options.yes ?? false)
    })
  return {
    spawned,
    questions,
    outcomes,
    halt: createHaltFleet({
      spawn,
      openConfirm,
      showOutcome: (outcome) => {
        outcomes.push(outcome)
      },
      project: PROJECT,
    }),
    answer: (yes: boolean): void => {
      resolveQuestion?.(yes)
    },
  }
}

/** flushed lets the factory's own promise chain run to the point where the
 * question has been asked: the count read is one await, and the window is built
 * inside the confirmer's promise. */
async function flushed(): Promise<void> {
  for (let turn = 0; turn < 8; turn += 1) await Promise.resolve()
}

// ---------------------------------------------------------------------------
// The confirmation window's own fakes, for the sender gate.
// ---------------------------------------------------------------------------

type Handler = (...args: unknown[]) => void

/** fakeContents is the slice of Electron's `WebContents` the window module
 * reads: `mainFrame`, the listeners it attaches, and the open-handler it sets. */
function fakeContents(url: string): {
  readonly mainFrame: { readonly url: string }
  readonly url: string
  on(name: string, handler: Handler): void
  setWindowOpenHandler(handler: () => unknown): void
  fire(name: string, ...args: unknown[]): void
} {
  const handlers = new Map<string, Handler[]>()
  const contents = {
    mainFrame: { url },
    url,
    on(name: string, handler: Handler): void {
      handlers.set(name, [...(handlers.get(name) ?? []), handler])
    },
    setWindowOpenHandler: (): void => undefined,
    fire(name: string, ...args: unknown[]): void {
      for (const handler of handlers.get(name) ?? []) handler(...args)
    },
  }
  return contents
}

/** fakeWindow is one `BrowserWindow` the window module builds. `close()` marks
 * the close as asked for and does not fire `closed`, which Electron does not
 * either; `destroy()` is Electron's own destruction, after which the real
 * `webContents` getter throws. */
function fakeWindow(): {
  readonly contents: ReturnType<typeof fakeContents>
  readonly webContents: ReturnType<typeof fakeContents>
  readonly loaded: string[]
  isDestroyed(): boolean
  loadURL(url: string): Promise<void>
  on(name: string, handler: Handler): void
  once(name: string, handler: Handler): void
  show(): void
  focus(): void
  close(): void
  fire(name: string, ...args: unknown[]): void
} {
  const windowHandlers = new Map<string, Handler[]>()
  const contents = fakeContents(CONFIRM_ENTRY_URL)
  let closeRequested = false
  let destroyed = false
  const window = {
    contents,
    get webContents(): ReturnType<typeof fakeContents> {
      if (destroyed) throw new Error('Object has been destroyed')
      return contents
    },
    loaded: [] as string[],
    destroy(): void {
      destroyed = true
    },
    isDestroyed: (): boolean => destroyed || closeRequested,
    loadURL: async (url: string): Promise<void> => {
      window.loaded.push(url)
    },
    on(name: string, handler: Handler): void {
      windowHandlers.set(name, [...(windowHandlers.get(name) ?? []), handler])
    },
    once(name: string, handler: Handler): void {
      windowHandlers.set(name, [...(windowHandlers.get(name) ?? []), handler])
    },
    show: (): void => undefined,
    focus: (): void => undefined,
    close: (): void => {
      closeRequested = true
    },
    fire(name: string, ...args: unknown[]): void {
      for (const handler of windowHandlers.get(name) ?? []) handler(...args)
    },
  }
  return window
}

type FakeWindow = ReturnType<typeof fakeWindow>

/** fakeIpcMain records the channels `createConfirmWindow` registers, so a test
 * can call one with an event it forged. */
function fakeIpcMain(): IpcMainLike & {
  readonly listeners: Map<string, (event: ConsoleEventLike, ...args: unknown[]) => Promise<unknown>>
} {
  const listeners = new Map<string, (event: ConsoleEventLike, ...args: unknown[]) => Promise<unknown>>()
  return {
    listeners,
    handle(channel, listener) {
      listeners.set(channel, listener as (event: ConsoleEventLike, ...args: unknown[]) => Promise<unknown>)
    },
  }
}

/** confirmOver builds the real confirmation window over fakes. */
function confirmOver(): {
  readonly confirmer: ConfirmWindowSeams
  readonly ipcMain: ReturnType<typeof fakeIpcMain>
  readonly windows: FakeWindow[]
  readonly clock: { readonly now: () => number; readonly advance: (ms: number) => void }
} {
  const ipcMain = fakeIpcMain()
  const windows: FakeWindow[] = []
  let at = 0
  const clock = {
    now: (): number => at,
    advance: (ms: number): void => {
      at += ms
    },
  }
  const session = {
    setPermissionRequestHandler: (): void => undefined,
    setPermissionCheckHandler: (): void => undefined,
  } as unknown as Session
  const BrowserWindow = function BrowserWindow(this: unknown): FakeWindow {
    const window = fakeWindow()
    windows.push(window)
    return window
  } as unknown as new (options: unknown) => never
  const confirmer = createConfirmWindow({
    BrowserWindow: BrowserWindow as never,
    ipcMain,
    parent: () => null,
    appPath: APP_PATH,
    entryUrl: CONFIRM_ENTRY_URL,
    session,
    now: clock.now,
  })
  return { confirmer, ipcMain, windows, clock }
}

/** fromWindow is the event a message from a window's own top frame carries. */
function fromWindow(window: FakeWindow): ConsoleEventLike {
  return { sender: window.webContents, senderFrame: window.webContents.mainFrame }
}

/** appears runs what Electron runs when the window comes up, and moves the clock
 * past the readiness delay: a yes inside the delay is refused by the window
 * (`CONFIRM_NOT_YET`), which is the window's own rule and not this factory's. */
function ready(window: FakeWindow, clock: { readonly advance: (ms: number) => void }): void {
  window.fire('ready-to-show')
  window.fire('show')
  window.fire('focus')
  clock.advance(CONFIRM_READY_DELAY_MS)
}

/** ask delivers one message over one channel with a forged event. */
async function ask(
  ipcMain: ReturnType<typeof fakeIpcMain>,
  channel: string,
  event: ConsoleEventLike,
  ...args: unknown[]
): Promise<unknown> {
  const listener = ipcMain.listeners.get(channel)
  if (listener === undefined) throw new Error(`${channel} was not registered`)
  return await listener(event, ...args)
}

// ---------------------------------------------------------------------------

describe('the fleet halt', () => {
  it('Cancel spawns nothing', async () => {
    const seen = over({ yes: false })
    await expect(seen.halt()).resolves.toEqual({ kind: 'cancelled', count: 3, error: null })
    // The dialog stated the count and the operator said no: the count read is the
    // only child, and the kill argv is not among them.
    expect(seen.questions).toEqual([{ project: PROJECT, count: 3 }])
    expect(seen.spawned).toEqual([[...HALT_COUNT_ARGV]])
    expect(seen.spawned).not.toContainEqual([...HALT_KILL_ARGV])
  })

  it('Halt spawns exactly the kill argv', async () => {
    const seen = over({ yes: true })
    await expect(seen.halt()).resolves.toEqual({ kind: 'halted', count: 3, error: null })
    expect(seen.spawned).toEqual([[...HALT_COUNT_ARGV], [...HALT_KILL_ARGV]])
    // The reason is one argv word: nothing the console runs goes through a shell,
    // so a word carrying its own quotes would reach `--reason` with them in it.
    const kill = seen.spawned[1] as string[]
    expect(kill).toEqual(['budget', 'kill', '--all', '--reason', HALT_REASON])
    expect(kill[kill.length - 1]).toBe('halted from the console')
  })

  it('an unknown count still offers Halt', async () => {
    // Three ways the read can fail, and no one of them is a reason to withhold
    // the halt: the CLI refused, it printed something that is not the document,
    // and the child could not be started at all.
    const failed = over({ count: { code: 1, stdout: '', stderr: 'budget show: no such project' }, yes: true })
    await expect(failed.halt()).resolves.toEqual({ kind: 'halted', count: null, error: null })
    expect(failed.questions).toEqual([{ project: PROJECT, count: null }])
    expect(failed.spawned).toEqual([[...HALT_COUNT_ARGV], [...HALT_KILL_ARGV]])

    const garbage = over({ count: { code: 0, stdout: 'not a document', stderr: '' }, yes: true })
    await expect(garbage.halt()).resolves.toEqual({ kind: 'halted', count: null, error: null })

    const unstartable = over({ count: 'throws', yes: true })
    await expect(unstartable.halt()).resolves.toEqual({ kind: 'halted', count: null, error: null })

    // A document with no `running` array is the same fact: the count is unknown,
    // and the halt is still offered.
    const shapeless = over({ count: { code: 0, stdout: JSON.stringify({ halted: true }), stderr: '' }, yes: true })
    await expect(shapeless.halt()).resolves.toEqual({ kind: 'halted', count: null, error: null })
  })

  it('a refused kill is refused with one line, and halts nothing', async () => {
    const refused = over({
      yes: true,
      kill: {
        code: 1,
        stdout: '',
        stderr: '\nfugaro: budget kill: the database refused the write\ngoroutine 1 [running]:\nmain.main()\n',
      },
    })
    // The CLI prints `fugaro: <sentence>`, and design section 6.3's reader is the
    // one every other refused read uses: the prefix goes and the sentence stays.
    // A panic's stack is not the sentence, so the first line is the one drawn.
    await expect(refused.halt()).resolves.toEqual({
      kind: 'refused',
      count: 3,
      error: 'budget kill: the database refused the write',
    })

    // A stack trace with no `fugaro:` line is the same rule: one line, bounded.
    const long = over({
      yes: true,
      kill: { code: 1, stdout: '', stderr: `fugaro: ${'x'.repeat(HALT_LINE_MAX + 50)}\nmore\n` },
    })
    const bounded = (await long.halt()) as { readonly error: string | null }
    expect(bounded.error).toHaveLength(HALT_LINE_MAX)

    // A kill that printed nothing and a kill that could not be started are two
    // different sentences, and neither is an empty line the menu would draw.
    const silent = over({ yes: true, kill: { code: 2, stdout: '', stderr: '' } })
    await expect(silent.halt()).resolves.toEqual({ kind: 'refused', count: 3, error: HALT_NO_STATUS })

    const unstartable = over({ yes: true, kill: 'throws' })
    await expect(unstartable.halt()).resolves.toEqual({ kind: 'refused', count: 3, error: HALT_UNREACHABLE })
  })

  it('shows the outcome after a halt', async () => {
    // A halt that happened is reported to the window's outcome phase (D3701),
    // which is what states it when the halt came from the native menu and no
    // line of the menu's own was drawn.
    const done = over({ yes: true })
    await done.halt()
    expect(done.outcomes).toEqual([{ kind: 'halted', count: 3, error: null }])

    // A kill the CLI refused is reported too, carrying the CLI's own sentence.
    const refused = over({ yes: true, kill: { code: 1, stdout: '', stderr: 'fugaro: nope\n' } })
    await refused.halt()
    expect(refused.outcomes).toEqual([{ kind: 'refused', count: 3, error: 'nope' }])

    // A Cancel is not reported: the operator made that choice in the window that
    // is already closing, so there is nothing left to tell them.
    const cancelled = over({ yes: false })
    await cancelled.halt()
    expect(cancelled.outcomes).toEqual([])

    // Neither is the second of two calls: it opened no window at all. The first
    // one, answered after, is reported.
    const held = over({ hold: true })
    const first = held.halt()
    await flushed()
    await expect(held.halt()).resolves.toEqual({ kind: 'busy', count: null, error: null })
    expect(held.outcomes).toEqual([])
    held.answer(true)
    await first
    expect(held.outcomes).toEqual([{ kind: 'halted', count: 3, error: null }])
  })

  it('a second call while open is busy', async () => {
    const seen = over({ hold: true })
    const first = seen.halt()
    await flushed()
    expect(seen.questions).toHaveLength(1)

    await expect(seen.halt()).resolves.toEqual({ kind: 'busy', count: null, error: null })
    // No second question and no second read: the busy answer opens nothing.
    expect(seen.questions).toHaveLength(1)
    expect(seen.spawned).toEqual([[...HALT_COUNT_ARGV]])

    seen.answer(true)
    await expect(first).resolves.toEqual({ kind: 'halted', count: 3, error: null })
    expect(seen.spawned).toEqual([[...HALT_COUNT_ARGV], [...HALT_KILL_ARGV]])
  })

  it('a call after the dialog closed asks again', async () => {
    const seen = over({ yes: false })
    await seen.halt()
    await expect(seen.halt()).resolves.toEqual({ kind: 'cancelled', count: 3, error: null })
    expect(seen.questions).toHaveLength(2)
  })

  it('names its own window, which is no other question’s', () => {
    const view: HaltView = { kind: 'halt', project: PROJECT, count: 2 }
    expect(confirmSubjectID(view)).toBe(haltConfirmID(PROJECT))
    expect(haltConfirmID(PROJECT).startsWith(HALT_CONFIRM_PREFIX)).toBe(true)
  })
})

describe('the halt’s answer is the confirmation window’s own', () => {
  it('an answer from another sender is ignored', async () => {
    const { confirmer, ipcMain, windows, clock } = confirmOver()
    const spawned: string[][] = []
    const halt = createHaltFleet({
      project: PROJECT,
      spawn: async (argv: readonly string[]): Promise<HaltRun> => {
        spawned.push([...argv])
        return argv[1] === 'show' ? { code: 0, stdout: RUNNING, stderr: '' } : OK
      },
      openConfirm: haltConfirmer(confirmer),
      showOutcome: () => undefined,
    })

    const asking = halt()
    await flushed()
    expect(windows).toHaveLength(1)
    const window = windows[0] as FakeWindow
    expect(window.loaded).toEqual([CONFIRM_ENTRY_URL])
    ready(window, clock)

    // The dashboard's document is served from the same origin and reaches the
    // same channel: what refuses it is that its `webContents` is not a window
    // this process has open. The click decides nothing and nothing is killed.
    const dashboard = fakeContents('app://console/index.html')
    await expect(
      ask(ipcMain, confirmChannel('answer'), { sender: dashboard, senderFrame: dashboard.mainFrame }, { answer: 'yes' }),
    ).resolves.toEqual({ ok: false, reason: SENDER_REFUSAL })
    await flushed()
    expect(spawned).toEqual([[...HALT_COUNT_ARGV]])

    // ...and the same window's own top frame is the answer that kills.
    await expect(
      ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' }),
    ).resolves.toEqual({ ok: true, data: { answered: true } })
    await expect(asking).resolves.toEqual({ kind: 'halted', count: 3, error: null })
    expect(spawned).toEqual([[...HALT_COUNT_ARGV], [...HALT_KILL_ARGV]])
  })

  it('the question the window is shown is main’s own count and project', async () => {
    const { confirmer, ipcMain, windows, clock } = confirmOver()
    const halt = createHaltFleet({
      project: PROJECT,
      spawn: async (argv: readonly string[]): Promise<HaltRun> =>
        argv[1] === 'show' ? { code: 0, stdout: RUNNING, stderr: '' } : OK,
      openConfirm: haltConfirmer(confirmer),
      showOutcome: () => undefined,
    })

    const asking = halt()
    await flushed()
    const window = windows[0] as FakeWindow
    ready(window, clock)
    const fields = (await ask(ipcMain, confirmChannel('fields'), fromWindow(window))) as {
      readonly ok: boolean
      readonly data: HaltView
    }
    expect(fields.data).toEqual({ kind: 'halt', project: PROJECT, count: 3 })

    // Closing the window is the other way of not choosing, and it kills nothing.
    window.close()
    window.fire('closed')
    await expect(asking).resolves.toEqual({ kind: 'cancelled', count: 3, error: null })
  })
})
