// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The launch confirmation window's main-process module, its own preload and the
// sender gate (design section 5.1 rule 11; console V2.5.1a part 2b-1).
//
// The design's sentence is that the confirmation is a window the main process
// owns, and the property this file exists to hold is the one that makes it a
// confirmation at all: **only the confirmation window's own top frame can answer
// it**. A frame of the dashboard, a subframe of the confirmation document and
// anything else that reaches `confirm:answer` decide nothing and are answered
// with the fixed refusal -- the headline test below drives that through the real
// launcher, so "refused" is observable as "a child that was not started" rather
// than as a reply a test could have got wrong.
//
// The second property is the same one from the other side: **the window never
// receives the frozen launch.** `ConfirmView` is a deep-frozen, strings-and-
// numbers copy -- no `plan`, no `env`, no `cwd` and no `taskBytes`, which is a
// `Uint8Array` `Object.freeze` cannot reach into.
//
// Since C3 the window asks a **second** question (D1115, rule 12), and the last
// describe below drives it through this same window: the read, the dry run, the
// window and the write of `settings.edit`, whose yes is the same message from
// the same frame and whose argv is the real `argvFor`'s.

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it, vi } from 'vitest'

import type { Session } from 'electron'

import {
  CONFIRM_RATE_APP,
  CONFIRM_RATE_PER_INSTALLATION,
  CONFIRM_RATE_WINDOW_MS,
  DECLINED_CANCELLED,
  LAUNCH_COOL_DOWN_MS,
  MAX_IN_FLIGHT,
  confirmView,
  createLaunchRunner,
} from '../../src/main/launch'
import type {
  ConfirmSubject,
  ConfirmView,
  FrozenLaunch,
  LaunchConfirmer,
  LaunchOutcome,
  LaunchRunner,
  LaunchTarget,
  LicenceEntryView,
  SettingsConfirmView,
} from '../../src/main/launch'
import { MAX_LICENCE_KEY_LENGTH } from '../../src/main/licence'
import type { LicenceSaveResult } from '../../src/main/licence-store'
import {
  LICENCE_EDITOR_BUSY,
  LICENCE_EDITOR_CANCELLED,
  createLicenceEditor,
  licenceConfirmID,
} from '../../src/main/licenceedit'
import {
  CONFIRM_ALREADY_ANSWERED,
  CONFIRM_ANSWER_REFUSAL,
  CONFIRM_CHANNEL_PREFIX,
  CONFIRM_ENTRY_PATH,
  CONFIRM_ENTRY_URL,
  CONFIRM_NOT_SETTLED,
  CONFIRM_NOT_YET,
  CONFIRM_PHASE_REFUSAL,
  CONFIRM_READY_DELAY_MS,
  CONFIRM_TICK_NEEDED,
  CONFIRM_WINDOW_TITLE,
  confirmChannel,
  confirmPreloadPath,
  confirmSubjectID,
  createConfirmWindow,
} from '../../src/main/confirm'
import type { ConfirmWindowSeams } from '../../src/main/confirm'
import { MODELS_ADD_TICK_LABEL, modelsAddConfirmID, modelsAddView } from '../../src/main/modelsview'
import type { ModelsAddView } from '../../src/main/modelsview'
import { IMAGE_ADD_COMMAND, imageAddConfirmID, imageAddView } from '../../src/main/imagesview'
import type { ImageAddView } from '../../src/main/imagesview'
import {
  IMAGE_ADD_ENTRY_TITLE,
  IMAGE_ADD_FIELDS,
  MODELS_ADD_ENTRY_TITLE,
  MODELS_ADD_FIELDS,
} from '../../src/shared/manageadd'
import type { ManageAddEntryView } from '../../src/shared/manageadd'
import { SENDER_REFUSAL } from '../../src/main/ipc'
import type { ConsoleEventLike, IpcMainLike, ValidatedArguments } from '../../src/main/ipc'
import { SETTINGS_EDIT_OPERATION, argvFor } from '../../src/main/spawn'
import type { ChildSpawner, SettingsEditPhase, SpawnOptionsLike, SpawnedChildLike } from '../../src/main/spawn'
import {
  DECLINING_SETTINGS_EDITOR,
  SETTINGS_CONFIRM_PREFIX,
  SETTINGS_EDIT_BUSY,
  SETTINGS_EDIT_CANCELLED,
  SETTINGS_EDIT_DISAGREES,
  SETTINGS_EDIT_NO_ROW,
  SETTINGS_EDIT_REFUSED,
  SETTINGS_EDIT_NOT_WRITABLE,
  SETTINGS_EDIT_SHAPE,
  SETTINGS_EDIT_UNBUILT,
  createSettingsEdit,
  createSettingsEditor,
  settingsConfirmID,
} from '../../src/main/settingsedit'
import type { SettingsEditDeps, SettingsEditorAnswer } from '../../src/main/settingsedit'
import type { SettingsEntryView } from '../../src/main/settingsview'
import { setupConfirmID, setupView } from '../../src/main/setupview'
import type { SetupView } from '../../src/main/setupview'
import { SETTINGS_EDIT_MOVED } from '../../src/source/source'
import type { SettingsEditSpawn } from '../../src/source/source'
import { displayTaskText } from '../../src/main/launchrules'
import { consoleWebPreferences } from '../../src/main/window'

const PROJECT = 'sandbox'
const OTHER_PROJECT = 'staging'
const RECORDED_REPOSITORY = 'github/owner/repo-a'
const REPOSITORY = 'owner/repo-a'
const BRANCH = 'main'
const BINARY = '/usr/local/bin/fugaro'
const CLI_VERSION = '0.11.2'
const TASK = 'summarise the alerting backlog'
const APP_PATH = '/opt/fugaro-console'
const NOW = Date.UTC(2026, 9, 28, 15, 26, 18)
const RUN_ID = '20261028-152618-a2fc'

// ---------------------------------------------------------------------------
// The fakes: the slices of Electron this module reads, under plain Node.
// ---------------------------------------------------------------------------

type Handler = (...args: unknown[]) => void

/** fakeContents is the slice of Electron's `WebContents` this module uses: its
 * `mainFrame`, the listeners `installWebContentsSecurity` and this module attach,
 * and a way for a test to fire one. */
function fakeContents(url: string) {
  const handlers = new Map<string, Handler[]>()
  const contents = {
    mainFrame: { url },
    on(name: string, handler: Handler): void {
      handlers.set(name, [...(handlers.get(name) ?? []), handler])
    },
    setWindowOpenHandler: (): void => undefined,
  }
  return {
    ...contents,
    fire(name: string, ...args: unknown[]): void {
      for (const handler of handlers.get(name) ?? []) handler(...args)
    },
  }
}

/** fakeConfirmWindow is one `BrowserWindow` this module builds. `close()` marks
 * the close as asked for and does **not** fire `closed`, because Electron does
 * not either: a test fires that itself, which is what keeps "a second answer
 * before the window is gone" and "a close decides no" two separate states.
 *
 * `destroy()` is Electron's own destruction, and it is what makes `webContents`
 * throw: the real getter does exactly that once the window is destroyed, and
 * `closed` fires only afterwards. A test that fires `closed` after `destroy()`
 * is the state in which a `closed` listener that read the getter again would
 * throw instead of deciding. */
function fakeConfirmWindow(options: Record<string, unknown> = {}) {
  const windowHandlers = new Map<string, Handler[]>()
  const contents = fakeContents(CONFIRM_ENTRY_URL)
  let closeRequested = false
  let destroyed = false
  let shown = 0
  const window = {
    options,
    get webContents() {
      if (destroyed) throw new Error('Object has been destroyed')
      return contents
    },
    loaded: [] as string[],
    destroy(): void {
      destroyed = true
    },
    isDestroyed: (): boolean => destroyed || closeRequested,
    closeRequested: (): boolean => closeRequested,
    shown: (): number => shown,
    loadURL: async (url: string): Promise<void> => {
      window.loaded.push(url)
    },
    on(name: string, handler: Handler): void {
      windowHandlers.set(name, [...(windowHandlers.get(name) ?? []), handler])
    },
    once(name: string, handler: Handler): void {
      windowHandlers.set(name, [...(windowHandlers.get(name) ?? []), handler])
    },
    show: (): void => {
      shown += 1
    },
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

type FakeWindow = ReturnType<typeof fakeConfirmWindow>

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

type FakeSession = {
  readonly value: Session
  readonly requestHandler: () => RequestHandler | null
  readonly checkHandler: () => (() => boolean) | null
  readonly installed: { request: number; check: number }
}

type RequestHandler = (
  contents: unknown,
  permission: string,
  callback: (granted: boolean) => void,
) => void

/** fakeSession records both of the handlers `denyEveryPermission` installs, and
 * how many times each was installed: the confirmation window denies every
 * permission on its **own** session rather than relying on the handlers the
 * other windows put on `session.defaultSession`, so a test has to be able to say
 * which session was denied and that it was denied once. */
function fakeSession(): FakeSession {
  let request: RequestHandler | null = null
  let check: (() => boolean) | null = null
  const installed = { request: 0, check: 0 }
  const session = {
    setPermissionRequestHandler(handler: RequestHandler): void {
      request = handler
      installed.request += 1
    },
    setPermissionCheckHandler(handler: () => boolean): void {
      check = handler
      installed.check += 1
    },
  }
  return {
    value: session as unknown as Session,
    requestHandler: () => request,
    checkHandler: () => check,
    installed,
  }
}

/** confirmOver builds the confirmer over fakes, and keeps the windows and the
 * session it built them with.
 *
 * `now` is the clock the window's own delay is measured on, and it is a test's
 * rather than the process's for the same reason the rate limits' is
 * (`runnerOver`): the delay is time a case moves rather than waits. Passing
 * `null` is the one case that asks for the **shipped default** instead, which is
 * what `reads the delay off a clock that only moves forward` drives: a helper
 * that always supplied a clock would keep every case green through a default
 * reverted to `Date.now`. */
function confirmOver(
  options: { readonly parent?: () => FakeWindow | null; readonly now?: (() => number) | null } = {},
): {
  readonly confirmer: ConfirmWindowSeams
  readonly ipcMain: ReturnType<typeof fakeIpcMain>
  readonly windows: FakeWindow[]
  readonly session: FakeSession
} {
  const ipcMain = fakeIpcMain()
  const windows: FakeWindow[] = []
  const session = fakeSession()
  const BrowserWindow = function BrowserWindow(this: unknown, opts: Record<string, unknown>) {
    const window = fakeConfirmWindow(opts)
    windows.push(window)
    return window
  } as unknown as new (options: unknown) => never
  const confirmer = createConfirmWindow({
    BrowserWindow: BrowserWindow as never,
    ipcMain,
    parent: (options.parent ?? (() => null)) as never,
    appPath: APP_PATH,
    entryUrl: CONFIRM_ENTRY_URL,
    session: session.value,
    ...(options.now === null ? {} : { now: options.now ?? ((): number => NOW) }),
  })
  return { confirmer, ipcMain, windows, session }
}

/** aClock is a clock a case moves by hand: `CONFIRM_READY_DELAY_MS` is measured
 * from the window's own `show` and `focus`, so a case advances time rather than
 * waiting it out. */
function aClock(start: number = NOW): { readonly now: () => number; readonly advance: (ms: number) => void } {
  let at = start
  return {
    now: () => at,
    advance: (ms: number): void => {
      at += ms
    },
  }
}

/** appears runs what Electron runs when the window comes up: the `ready-to-show`
 * handler calls `window.show()`, which emits `show`, and the window then emits
 * `focus`. The delay is measured from those two events, so a case that answers a
 * yes without this is answering a window that never appeared. */
function appears(window: FakeWindow): void {
  window.fire('ready-to-show')
  window.fire('show')
  window.fire('focus')
}

/** ready leaves the window as the delay leaves it: on screen, and past the delay.
 * A case whose subject is not the delay drives this before its yes, so that the
 * yes is an answer; the delay's own cases (`describe('the delay before a yes is
 * an answer')`) drive `appears` and the clock themselves. */
function ready(window: FakeWindow, clock: { readonly advance: (ms: number) => void }): void {
  appears(window)
  clock.advance(CONFIRM_READY_DELAY_MS)
}

/** ask delivers one message over one channel with a forged event: the whole of
 * what reaches the gate from a renderer. */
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

/** fromWindow is the event a message from a window's own top frame carries. */
function fromWindow(window: FakeWindow): ConsoleEventLike {
  return { sender: window.webContents, senderFrame: window.webContents.mainFrame }
}

/** recordingDecider is the `decide` a test hands `open`, with every call kept. */
function recordingDecider(): {
  readonly calls: readonly (readonly [boolean, string | undefined])[]
  readonly decide: (yes: boolean, reason?: string) => void
} {
  const calls: (readonly [boolean, string | undefined])[] = []
  return {
    calls,
    decide: (yes: boolean, reason?: string) => {
      calls.push([yes, reason])
    },
  }
}

/** keyEvent is the `(event, input)` pair `before-input-event` carries. */
function keyEvent(): { prevented: boolean; preventDefault(): void } {
  return {
    prevented: false,
    preventDefault(): void {
      this.prevented = true
    },
  }
}

// ---------------------------------------------------------------------------
// The launcher, for the one property that can only be observed as a non-spawn.
// ---------------------------------------------------------------------------

/** runnerOver builds the real launcher over this test's own records and one
 * spawner, so a refused answer's consequence is a child that was not started.
 *
 * The records answer any name with a target of that name -- the console's own
 * shape, and what the limit cases need to reach a second installation -- and the
 * limits' clock is `NOW` unless a case says otherwise, since the rate windows
 * and the cool-down are only reachable by moving it. */
function runnerOver(
  confirmer: LaunchConfirmer,
  spawner: ChildSpawner,
  options: { readonly now?: () => number } = {},
): LaunchRunner {
  const target: LaunchTarget = {
    project: PROJECT,
    binaryPath: BINARY,
    cliVersion: CLI_VERSION,
    records: { baseBranch: BRANCH, repositories: [{ repository: RECORDED_REPOSITORY, baseBranch: '' }] },
    fingerprint: '["record-1","sandbox","/usr/local/bin/fugaro","","",""]',
  }
  return createLaunchRunner({
    confirmer,
    lookUp: (project: string) =>
      Promise.resolve(
        project === ''
          ? { ok: false as const, reason: 'no installation named' }
          : { ok: true as const, target: project === PROJECT ? target : { ...target, project } },
      ),
    stillRecorded: () => true,
    appEnv: { HOME: '/home/person-1' },
    spawner,
    timers: {
      setTimeout: () => 0 as unknown as ReturnType<typeof setTimeout>,
      clearTimeout: () => undefined,
    },
    now: options.now ?? (() => NOW),
    wallClock: () => NOW,
    random: countingRandom(),
  })
}

/** countingRandom is the id's four hex digits, one draw per attempt: the first
 * is `0xa2fc`, so a case's first launch is `RUN_ID`, and every later launch of
 * that runner gets an id of its own. A source that answered one value for ever
 * would make the launcher refuse every launch after the first as an id it
 * already holds, which is a different property (`launch.test.ts` holds it). */
function countingRandom(): () => number {
  let tail = 0xa2fc
  return () => {
    const value = tail
    tail += 1
    return value / 0x10000
  }
}

/** countingSpawner counts the children started and answers none of them: the
 * claim here is about how many were started, not about how one ended. */
function countingSpawner(): ChildSpawner & { readonly calls: readonly (readonly [string, readonly string[]])[] } {
  const calls: (readonly [string, readonly string[]])[] = []
  const quietChild: SpawnedChildLike = {
    stdout: { on: () => undefined },
    stderr: { on: () => undefined },
    stdin: { write: () => undefined, end: () => undefined, on: () => undefined },
    on: () => undefined,
    kill: () => true,
  }
  const spawner = ((command: string, args: readonly string[], _options: SpawnOptionsLike) => {
    calls.push([command, args])
    return quietChild
  }) as unknown as ChildSpawner
  Object.defineProperty(spawner, 'calls', { get: () => calls })
  return spawner as ChildSpawner & { readonly calls: readonly (readonly [string, readonly string[]])[] }
}

/** launchReply is `fugaro run --json`'s document for one call's own argv: the
 * run id and the repository are read back off the words the console emitted, so
 * a reply is about this launch by construction. */
function launchReply(argv: readonly string[]): string {
  const flag = (name: string): string => {
    const at = argv.indexOf(name)
    return at === -1 ? '' : (argv[at + 1] ?? '')
  }
  return JSON.stringify({
    project: PROJECT,
    run: 'run-1',
    repo: flag('--repo'),
    run_id: flag('--run-id'),
    branch: BRANCH,
    ref: 'refs/heads/main',
    execution: 'execution-1',
    log_url: 'https://example.invalid/run-1',
    status: 'launched',
  })
}

/** replyingSpawner starts a child that answers at once and closes, so a launch
 * settles: the cool-down an **accepted** launch leaves on its installation is
 * only reachable once the launch before it is done. */
function replyingSpawner(): ChildSpawner & { readonly calls: readonly (readonly [string, readonly string[]])[] } {
  const calls: (readonly [string, readonly string[]])[] = []
  const spawner = ((command: string, args: readonly string[], _options: SpawnOptionsLike) => {
    calls.push([command, args])
    const stdout: ((chunk: string) => void)[] = []
    const closes: ((code: number | null, signal: string | null) => void)[] = []
    const child = {
      stdout: {
        on: (_event: string, listener: (chunk: string) => void): void => {
          stdout.push(listener)
        },
      },
      stderr: { on: () => undefined },
      stdin: { write: () => undefined, end: () => undefined, on: () => undefined },
      on: (event: string, listener: (code: number | null, signal: string | null) => void): undefined => {
        if (event === 'close') closes.push(listener)
        return undefined
      },
      kill: () => true,
    }
    const reply = launchReply(args)
    queueMicrotask(() => {
      for (const listener of stdout) listener(reply)
      for (const listener of closes) listener(0, null)
    })
    return child
  }) as unknown as ChildSpawner
  Object.defineProperty(spawner, 'calls', { get: () => calls })
  return spawner as ChildSpawner & { readonly calls: readonly (readonly [string, readonly string[]])[] }
}

/** untilSettled waits out one launch's microtasks: the records read, the window
 * and the answer. A fixed number of turns rather than a poll, as
 * `launch.test.ts` does, so the assertions are about order. */
async function untilSettled(): Promise<void> {
  for (let turn = 0; turn < 12; turn += 1) await Promise.resolve()
}

/** aLaunch runs one launch of this test's own request through `runner`. */
function aLaunch(runner: LaunchRunner): Promise<LaunchOutcome> {
  return runner.launch({ installation: PROJECT, repository: RECORDED_REPOSITORY, task: TASK })
}

/** aLaunchIn runs one launch of `project` through `runner`. */
function aLaunchIn(runner: LaunchRunner, project: string): Promise<LaunchOutcome> {
  return runner.launch({ installation: project, repository: RECORDED_REPOSITORY, task: TASK })
}

describe('the confirmation window’s sender gate', () => {
  it('refuses an answer from the dashboard, and one from a subframe, and spawns nothing', async () => {
    // The headline. `answer(true)` arrives from two senders that are *not* this
    // window's own top frame -- the dashboard's `webContents`, and a subframe of
    // the confirmation window whose `senderFrame` is not what `mainFrame`
    // answers -- and each is refused, decides nothing, and leaves the launcher
    // with no child started. Drop the `mainFrame` identity check and the second
    // one is accepted: the test fails on `spawner.calls` (one child where zero
    // is required).
    const { confirmer, ipcMain, windows } = confirmOver()
    const spawner = countingSpawner()
    const runner = runnerOver(confirmer, spawner)
    const launched = aLaunch(runner)
    await untilSettled()

    const window = windows[0] as FakeWindow
    expect(window).toBeDefined()

    // (1) The dashboard's own `webContents`. Its `mainFrame` *is* the frame that
    // sent the message, so a gate that compared frames alone would admit it --
    // what refuses it is that this `webContents` is not one this module opened.
    const dashboard = fakeContents(CONFIRM_ENTRY_URL)
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: dashboard, senderFrame: dashboard.mainFrame }, { answer: 'yes' }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })

    // (2) A subframe of the confirmation window: the right `sender`, a frame that
    // is not its `mainFrame`.
    const subframe = { url: CONFIRM_ENTRY_URL }
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: window.webContents, senderFrame: subframe }, { answer: 'yes' }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })

    expect(spawner.calls).toStrictEqual([])

    // The window is still waiting for a real answer, and the operator closing it
    // is the cancel: no child, and the console's own sentence for it.
    window.fire('closed')
    const outcome = await launched
    expect((outcome as { readonly ok: boolean }).ok).toBe(false)
    expect((outcome as { readonly reason: string }).reason).toBe(DECLINED_CANCELLED)
    expect(spawner.calls).toStrictEqual([])
  })

  it('decides yes once for the right sender, and a second answer decides nothing more', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const spawner = countingSpawner()
    const runner = runnerOver(confirmer, spawner)
    void aLaunch(runner)
    await untilSettled()

    const window = windows[0] as FakeWindow
    ready(window, clock)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    expect(window.closeRequested()).toBe(true)
    await untilSettled()
    expect(spawner.calls).toHaveLength(1)

    // A second answer from the same window, before its `closed` arrives: refused
    // by name, and no second child.
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_ALREADY_ANSWERED,
    })
    await untilSettled()
    expect(spawner.calls).toHaveLength(1)

    // And the `closed` that follows a decision is not an answer either: the
    // launch's own child is the one this window started, and it is still the only
    // one. (`spawner.calls` is the claim; the child itself never answers here.)
    window.fire('closed')
    await untilSettled()
    expect(spawner.calls).toHaveLength(1)
    window.fire('closed')
    await untilSettled()
    expect(spawner.calls).toHaveLength(1)
  })

  it('refuses an answer that is not one of the channel’s own three, and decides nothing', async () => {
    const { confirmer, ipcMain, windows } = confirmOver()
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)

    const window = windows[0] as FakeWindow
    // Every one of these is a message the document could send and none of them is
    // an answer: the shape is read strictly, member by member, so a `no` that
    // carries a `value` and a `submit` that forgot one are refused rather than
    // guessed at -- a null that spells "Reset to default" and a message that
    // merely lost its member are different facts.
    for (const raw of [
      'yes',
      1,
      true,
      null,
      undefined,
      {},
      [],
      { answer: true },
      { answer: 'maybe' },
      { answer: 'yes', ticked: 'yes' },
      { answer: 'no', ticked: false },
      { answer: 'submit' },
      { answer: 'submit', value: 30 },
      { answer: 'submit', value: '30', reset: true },
    ]) {
      expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), raw)).toStrictEqual({
        ok: false,
        reason: CONFIRM_ANSWER_REFUSAL,
      })
    }
    expect(decider.calls).toStrictEqual([])
    expect(window.closeRequested()).toBe(false)
  })

  it('answers fields() only to the window that asked, and only with its own view', async () => {
    const { confirmer, ipcMain, windows } = confirmOver()
    const first = viewFixture({ runId: '20261028-152618-0001' })
    const second = viewFixture({ runId: '20261028-152618-0002' })
    confirmer.open(first, recordingDecider().decide)
    confirmer.open(second, recordingDecider().decide)

    const windowA = windows[0] as FakeWindow
    const windowB = windows[1] as FakeWindow

    // Two windows open at once, each reading only its own view.
    expect(await ask(ipcMain, confirmChannel('fields'), fromWindow(windowA))).toStrictEqual({ ok: true, data: first })
    expect(await ask(ipcMain, confirmChannel('fields'), fromWindow(windowB))).toStrictEqual({ ok: true, data: second })

    // A `webContents` this module never opened reads nothing at all.
    const stranger = fakeContents(CONFIRM_ENTRY_URL)
    expect(
      await ask(ipcMain, confirmChannel('fields'), { sender: stranger, senderFrame: stranger.mainFrame }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
  })

  it('refuses a message with no sender, no frame, or a frame whose getter throws', async () => {
    const { ipcMain } = confirmOver()
    expect(await ask(ipcMain, confirmChannel('fields'), {})).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
    expect(
      await ask(ipcMain, confirmChannel('fields'), {
        sender: fakeContents(CONFIRM_ENTRY_URL),
        senderFrame: null,
      }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })

    // Electron's destroyed-frame getters *throw*; a gate that let that escape
    // would answer a rejected invoke rather than a refusal.
    const exploding = {
      get senderFrame(): never {
        throw new Error('Render frame was disposed')
      },
    }
    expect(await ask(ipcMain, confirmChannel('fields'), exploding as ConsoleEventLike)).toStrictEqual({
      ok: false,
      reason: SENDER_REFUSAL,
    })
  })
})

describe('the confirmation window, and how it is cancelled', () => {
  it('is a modal window over the hardened preferences and the confirm preload, and nothing else', async () => {
    const parent = fakeConfirmWindow()
    const { confirmer, windows, session } = confirmOver({ parent: () => parent })
    confirmer.open(viewFixture(), recordingDecider().decide)
    await untilSettled()

    const window = windows[0] as FakeWindow
    expect(window.options['modal']).toBe(true)
    expect(window.options['parent']).toBe(parent)
    expect(window.options['show']).toBe(false)
    expect(window.options['title']).toBe(CONFIRM_WINDOW_TITLE)
    // The window is built on the very session the denial was installed on: the
    // two names have to be the same object, or a caller that passed a non-default
    // session would deny a session this window never uses.
    expect((window.options['webPreferences'] as { session?: unknown }).session).toBe(session.value)
    expect(window.options['webPreferences']).toStrictEqual({
      ...consoleWebPreferences(),
      preload: confirmPreloadPath(APP_PATH),
      session: session.value,
    })
    // One load, of the confirm document, and shown only when it says it is ready.
    expect(window.loaded).toStrictEqual([CONFIRM_ENTRY_URL])
    expect(window.shown()).toBe(0)
    window.fire('ready-to-show')
    expect(window.shown()).toBe(1)
  })

  it('leaves the parent off when there is no dashboard window, and is still modal', async () => {
    const { confirmer, windows } = confirmOver()
    confirmer.open(viewFixture(), recordingDecider().decide)
    await untilSettled()

    const window = windows[0] as FakeWindow
    expect(Object.prototype.hasOwnProperty.call(window.options, 'parent')).toBe(false)
    expect(window.options['modal']).toBe(true)
  })

  it('denies every permission on its own session, installed once at creation', async () => {
    // Defence in depth: the window must not rely on the request and check
    // handlers the dashboard installs on `session.defaultSession`. The denial and
    // the window are the **same** session (`confirmOptions` sets it), so a caller
    // that passes a non-default session denies the session its window uses. The
    // handlers are put in place when the confirmer is built -- not per `open` --
    // so a second window reuses the ones the first was covered by.
    const { confirmer, windows, session } = confirmOver()
    expect(session.installed).toStrictEqual({ request: 1, check: 1 })

    const request = session.requestHandler()
    expect(request, 'the session has no permission request handler').not.toBeNull()
    let granted: boolean | null = null
    request?.(null, 'media', (answer) => {
      granted = answer
    })
    expect(granted).toBe(false)
    expect(session.checkHandler()?.()).toBe(false)

    confirmer.open(viewFixture(), recordingDecider().decide)
    confirmer.open(viewFixture(), recordingDecider().decide)
    await untilSettled()
    expect(windows).toHaveLength(2)
    // Every window is built on the session whose permissions were denied.
    for (const window of windows) {
      expect((window.options['webPreferences'] as { session?: unknown }).session).toBe(session.value)
    }
    // Still the two handlers from creation: `open` installs nothing of its own.
    expect(session.installed).toStrictEqual({ request: 1, check: 1 })
    expect(session.requestHandler()).toBe(request)
  })

  it('is never built through dialog, which cannot show a 16 KiB task scrollably', () => {
    // The design names the window rather than a message box, and the mutation
    // this catches is a later edit reaching for the easy one. What is read is the
    // module's *code*: its own comments say why the box is not used.
    const source = readFileSync(fileURLToPath(new URL('../../src/main/confirm.ts', import.meta.url)), 'utf8')
    const electronImports = source.match(/import[^']*'electron'/g) ?? []
    expect(electronImports).toHaveLength(1)
    expect(electronImports.join('\n')).not.toContain('dialog')
    // And nothing in the code -- as opposed to the comments that say why the box
    // is not used -- names it at all.
    const code = source
      .split('\n')
      .filter((line) => !line.trimStart().startsWith('//'))
      .join('\n')
    expect(code).not.toContain('dialog')
  })

  it('decides no, and prevents the key, on an Enter or Escape key-down', () => {
    const { confirmer, windows } = confirmOver()
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow

    for (const key of ['Enter', 'Escape']) {
      const event = keyEvent()
      window.webContents.fire('before-input-event', event, { type: 'keyDown', key, modifiers: ['shift'] })
      expect(event.prevented, `${key} was not prevented`).toBe(true)
    }
    // Both keys are the window's own way out and both are prevented -- and the
    // first one decides: a window that has already been cancelled does not decide
    // a second time, whatever is pressed on it afterwards. Cancel takes no
    // sentence of its own; the launcher's cancel sentence is what is shown.
    expect(decider.calls).toStrictEqual([[false, undefined]])
    expect(window.closeRequested()).toBe(true)
  })

  it('ignores a key that is not a cancel, and any key-up', () => {
    const { confirmer, windows } = confirmOver()
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow

    const event = keyEvent()
    window.webContents.fire('before-input-event', event, { type: 'keyDown', key: 'a' })
    window.webContents.fire('before-input-event', event, { type: 'keyUp', key: 'Enter' })
    window.webContents.fire('before-input-event', event, { type: 'keyUp', key: 'Escape' })
    expect(event.prevented).toBe(false)
    expect(decider.calls).toStrictEqual([])
    expect(window.closeRequested()).toBe(false)
  })

  it('decides no exactly once when the window is closed', () => {
    const { confirmer, windows } = confirmOver()
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow

    window.fire('closed')
    // A second `closed` decides nothing: the run id's answer is spent.
    window.fire('closed')
    expect(decider.calls).toStrictEqual([[false, undefined]])
  })

  it('does not decide again when a decided window is closed', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow
    ready(window, clock)

    await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })
    window.fire('closed')
    expect(decider.calls).toStrictEqual([[true, undefined]])
  })

  it('decides no when the window is closed and destroyed, without reading a getter that throws', async () => {
    const { confirmer, ipcMain, windows } = confirmOver()
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow
    // The `webContents` the module keyed its entry by, read while the window is
    // alive -- which is the only way to name it once the window is destroyed.
    const contents = window.webContents

    // Electron's own order, and the reason the entry keeps its `webContents`:
    // the window is destroyed first, `closed` fires afterwards, and by then
    // `window.webContents` throws. A `closed` listener that read the getter again
    // would throw here -- before it deleted the entry or decided -- and the
    // launch would never settle: no child, and the run id the console's own
    // in-flight maps hold for the life of the process.
    window.destroy()
    expect(() => window.webContents).toThrow('Object has been destroyed')
    expect(() => {
      window.fire('closed')
    }).not.toThrow()
    expect(decider.calls).toStrictEqual([[false, undefined]])

    // And the entry is gone from the map rather than merely answered: the
    // destroyed window's own `webContents` reaches neither channel.
    expect(
      await ask(ipcMain, confirmChannel('fields'), { sender: contents, senderFrame: contents.mainFrame }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
  })

  it('closes an open window as a cancel when the run is named, and decides no once', () => {
    const { confirmer, windows } = confirmOver()
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow

    confirmer.close(RUN_ID)
    expect(decider.calls).toStrictEqual([[false, undefined]])
    expect(window.closeRequested()).toBe(true)

    // The close the decision was, and the second close of the same run: neither
    // decides again.
    confirmer.close(RUN_ID)
    window.fire('closed')
    expect(decider.calls).toStrictEqual([[false, undefined]])
  })

  it('decides nothing when the named run has no window open', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // A run id nothing is open for -- the answer already arrived, or the window
    // never opened. Rule 11's close is not a way to decide a spent run id.
    confirmer.close('20261028-152618-b7d1')
    expect(decider.calls).toStrictEqual([])
    expect(window.closeRequested()).toBe(false)

    // Nor is it a second decision once the operator has answered.
    await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })
    confirmer.close(RUN_ID)
    expect(decider.calls).toStrictEqual([[true, undefined]])
  })

  it('decides no when the served root answers the document with a 404', async () => {
    const { confirmer, windows } = confirmOver()
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow

    // What `serveAppRequest` returns for a path the bundle does not hold: a 404
    // `textResponse` with a body, which `loadURL` **resolves** -- so the window
    // would show `no such file in the bundle` and stay open for ever if the
    // navigation's status were not read.
    window.webContents.fire('did-navigate', {}, CONFIRM_ENTRY_URL, 404, 'Not Found')
    expect(decider.calls).toStrictEqual([[false, undefined]])
    expect(window.closeRequested()).toBe(true)

    // And a response code Electron could not read is not a refusal: `-1` is what
    // it reports when there is no code to report, and a document that loaded must
    // not be cancelled by a check that could not tell.
    const other = confirmOver()
    const kept = recordingDecider()
    other.confirmer.open(viewFixture(), kept.decide)
    const live = other.windows[0] as FakeWindow
    live.webContents.fire('did-navigate', {}, CONFIRM_ENTRY_URL, -1, '')
    live.webContents.fire('did-navigate', {}, CONFIRM_ENTRY_URL, 200, 'OK')
    expect(kept.calls).toStrictEqual([])
    expect(live.closeRequested()).toBe(false)

    // A 404 after a decision is not a second one.
    window.fire('closed')
    expect(decider.calls).toStrictEqual([[false, undefined]])
  })

  it('decides nothing on a response code it could not read, and the close declines with no child started', async () => {
    // The same fail-closed pin as the 404 above, but observed at the only place
    // that matters: the child that was **not** started. A `-1` -- a response code
    // Electron could not read -- decides nothing by itself, so the window is
    // still open; it is the close (or Escape) that declines, and a declined
    // launch starts no child.
    const closed = confirmOver()
    const closedSpawner = countingSpawner()
    void aLaunch(runnerOver(closed.confirmer, closedSpawner))
    await untilSettled()
    const closedWindow = closed.windows[0] as FakeWindow

    closedWindow.webContents.fire('did-navigate', {}, CONFIRM_ENTRY_URL, -1, '')
    expect(closedWindow.closeRequested()).toBe(false)
    closedWindow.fire('closed')
    await untilSettled()
    expect(closedSpawner.calls).toStrictEqual([])

    const escaped = confirmOver()
    const escapedSpawner = countingSpawner()
    void aLaunch(runnerOver(escaped.confirmer, escapedSpawner))
    await untilSettled()
    const escapedWindow = escaped.windows[0] as FakeWindow

    escapedWindow.webContents.fire('did-navigate', {}, CONFIRM_ENTRY_URL, -1, '')
    const event = keyEvent()
    escapedWindow.webContents.fire('before-input-event', event, { type: 'keyDown', key: 'Escape' })
    expect(event.prevented).toBe(true)
    await untilSettled()
    expect(escapedSpawner.calls).toStrictEqual([])
  })

  it('does not show a window that was already decided', () => {
    const { confirmer, windows } = confirmOver()
    const decider = recordingDecider()
    confirmer.open(viewFixture(), decider.decide)
    const window = windows[0] as FakeWindow

    // The 404 can arrive before the first paint: `show` is on `ready-to-show`,
    // which is later, and a closed window must not be shown by it.
    window.webContents.fire('did-navigate', {}, CONFIRM_ENTRY_URL, 404, 'Not Found')
    window.fire('ready-to-show')
    expect(window.shown()).toBe(0)
  })

  it('drops the window’s view once it is gone', async () => {
    const { confirmer, ipcMain, windows } = confirmOver()
    confirmer.open(viewFixture(), recordingDecider().decide)
    const window = windows[0] as FakeWindow
    window.fire('closed')
    expect(await ask(ipcMain, confirmChannel('fields'), fromWindow(window))).toStrictEqual({
      ok: false,
      reason: SENDER_REFUSAL,
    })
  })
})

describe('the delay before a yes is an answer', () => {
  it('refuses a yes the moment the window appears, and spawns nothing', async () => {
    // The bug this holds shut: the window is built after the records are read,
    // so it can appear under the pointer a few hundred milliseconds after the
    // click that asked for it -- and a double-click in the dashboard lands its
    // second click on the confirming button of a window nobody has seen yet.
    // The measure is the main process's own, taken from the window's `show` and
    // `focus`, because a timer in the page is a timer started by the document
    // whose late arrival is the whole problem.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const spawner = countingSpawner()
    void aLaunch(runnerOver(confirmer, spawner))
    await untilSettled()
    const window = windows[0] as FakeWindow

    // Not yet: a window that has not appeared has no answer to give.
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_NOT_YET,
    })

    appears(window)
    // And the click already on its way lands the instant the window does.
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_NOT_YET,
    })
    await untilSettled()
    expect(spawner.calls).toStrictEqual([])
    // A refusal, and not a decision: the window is still open on its frozen
    // launch, and the click that comes after it is the one that counts.
    expect(window.closeRequested()).toBe(false)
    expect(window.shown()).toBe(1)

    clock.advance(CONFIRM_READY_DELAY_MS)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    await untilSettled()
    expect(spawner.calls).toHaveLength(1)
  })

  it('restarts the delay when the window is focused again', async () => {
    // A window the operator comes back to is a window the operator is looking
    // at again: the delay runs from the last time it was shown or focused, not
    // from the first.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const spawner = countingSpawner()
    void aLaunch(runnerOver(confirmer, spawner))
    await untilSettled()
    const window = windows[0] as FakeWindow
    appears(window)

    clock.advance(CONFIRM_READY_DELAY_MS - 1)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_NOT_YET,
    })

    window.fire('focus')
    clock.advance(CONFIRM_READY_DELAY_MS - 1)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_NOT_YET,
    })
    expect(spawner.calls).toStrictEqual([])

    clock.advance(1)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    await untilSettled()
    expect(spawner.calls).toHaveLength(1)
  })

  it('makes a window that is never focused answerable anyway, since focus only extends the delay', async () => {
    // The delay runs from `show` **or** `focus`, whichever came last: the window
    // is answerable once it has been on screen for the delay, and a focus is not
    // required to answer it. Requiring one would make a window Electron never
    // focuses -- a platform behaviour this suite asserts rather than observes --
    // one that no answer can ever reach, where every launch it was opened for is
    // refused. What a focus does is push the delay further out.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const spawner = countingSpawner()
    void aLaunch(runnerOver(confirmer, spawner))
    await untilSettled()
    const window = windows[0] as FakeWindow
    window.fire('ready-to-show')
    window.fire('show')

    clock.advance(CONFIRM_READY_DELAY_MS - 1)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_NOT_YET,
    })

    clock.advance(1)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    await untilSettled()
    expect(spawner.calls).toHaveLength(1)
  })

  it('cancels on the instant, whatever the delay still has to run', async () => {
    // Cancel is the default button and the way out: it takes no delay, because
    // the thing the delay protects is a spend and not an exit. A window that
    // made the operator wait to decline would be one that traps them in the
    // moment the window appears under their pointer.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const spawner = countingSpawner()
    const launched = aLaunch(runnerOver(confirmer, spawner))
    await untilSettled()
    const window = windows[0] as FakeWindow
    appears(window)

    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'no' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    expect((await launched).reason).toBe(DECLINED_CANCELLED)
    expect(spawner.calls).toStrictEqual([])
  })

  it('reads the delay off a clock that only moves forward, never from the wall clock', async () => {
    // The delay is an elapsed-time bound, like the launcher's limits
    // (`launch.test.ts` reads the same clock for the same reason): the wall clock
    // is a value the operator, NTP or a machine waking from sleep can move, and a
    // `readyAt` read from `Date.now` is an hour in the past the moment the clock
    // is set forward -- which makes an appeared window answerable on the instant,
    // the spend the delay exists to refuse. The shipped default is therefore a
    // monotonic reading (`performance.now`).
    //
    // The confirmer is built here with **no** clock of the test's (`now: null`),
    // so what this case exercises is the production default itself and not the
    // helper's stand-in for it: a default reverted to `Date.now` would pass every
    // case whose clock the helper supplies.
    let at = NOW
    const realNow = performance.now
    ;(performance as { now: () => number }).now = (): number => at
    const realDate = Date.now
    const moved = vi.spyOn(Date, 'now').mockImplementation(() => realDate() + 3_600_000)
    try {
      const { confirmer, ipcMain, windows } = confirmOver({ now: null })
      const spawner = countingSpawner()
      void aLaunch(runnerOver(confirmer, spawner))
      await untilSettled()
      const window = windows[0] as FakeWindow
      appears(window)

      // An hour of wall clock, and the yes is still not an answer to this
      // window.
      expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
        ok: false,
        reason: CONFIRM_NOT_YET,
      })
      await untilSettled()
      expect(spawner.calls).toStrictEqual([])

      // And the clock the default does read still ends the delay: the refusal
      // above is the wall clock being ignored, not a window that can never be
      // answered.
      at += CONFIRM_READY_DELAY_MS
      expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
        ok: true,
        data: { answered: true },
      })
      await untilSettled()
      expect(spawner.calls).toHaveLength(1)
    } finally {
      moved.mockRestore()
      ;(performance as { now: () => number }).now = realNow
    }
  })
})

describe('the launch, through the real confirmation window', () => {
  it('spawns nothing for a yes from any sender but the window’s own top frame, and one child for the real one', async () => {
    // The shipped chain, end to end: the surface the entry registers, the real
    // `createConfirmWindow`, and the real launcher over it. "The operator said
    // yes" is the only thing that reaches `spawn`, and it is a message that
    // arrives from the window's own top frame.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const spawner = countingSpawner()
    const runner = runnerOver(confirmer, spawner)
    void aLaunch(runner)
    await untilSettled()
    const window = windows[0] as FakeWindow
    expect(window).toBeDefined()

    // The dashboard's own `webContents`, a subframe of this window, and another
    // window's `webContents`: each is refused, and none of them decides.
    const dashboard = fakeContents(CONFIRM_ENTRY_URL)
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: dashboard, senderFrame: dashboard.mainFrame }, { answer: 'yes' }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: window.webContents, senderFrame: { url: CONFIRM_ENTRY_URL } }, { answer: 'yes' }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
    const another = fakeContents(CONFIRM_ENTRY_URL)
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: another, senderFrame: another.mainFrame }, { answer: 'yes' }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
    await untilSettled()
    expect(spawner.calls).toStrictEqual([])
    expect(window.closeRequested()).toBe(false)

    // The window's own top frame, and the one yes: exactly one child. The window
    // has appeared and settled by now (`appears`), because a yes before that is
    // refused by the delay rather than accepted -- the case below is that one.
    appears(window)
    clock.advance(CONFIRM_READY_DELAY_MS)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    await untilSettled()
    expect(spawner.calls).toHaveLength(1)
  })

  it('spawns nothing, and answers the cancel sentence, for a no on the window’s own channel', async () => {
    const { confirmer, ipcMain, windows } = confirmOver()
    const spawner = countingSpawner()
    const launched = aLaunch(runnerOver(confirmer, spawner))
    await untilSettled()

    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(windows[0] as FakeWindow), { answer: 'no' }),
    ).toStrictEqual({ ok: true, data: { answered: true } })
    expect((await launched).reason).toBe(DECLINED_CANCELLED)
    expect(spawner.calls).toStrictEqual([])
  })

  it('spawns nothing for Escape and for Enter, the window’s own two ways out', async () => {
    for (const key of ['Escape', 'Enter']) {
      const { confirmer, windows } = confirmOver()
      const spawner = countingSpawner()
      const launched = aLaunch(runnerOver(confirmer, spawner))
      await untilSettled()
      const window = windows[0] as FakeWindow

      const event = keyEvent()
      window.webContents.fire('before-input-event', event, { type: 'keyDown', key })
      expect(event.prevented, key).toBe(true)
      expect((await launched).reason).toBe(DECLINED_CANCELLED)
      expect(spawner.calls, key).toStrictEqual([])
    }
  })

  it('spawns nothing when the window is closed', async () => {
    const { confirmer, windows } = confirmOver()
    const spawner = countingSpawner()
    const launched = aLaunch(runnerOver(confirmer, spawner))
    await untilSettled()

    ;(windows[0] as FakeWindow).fire('closed')
    expect((await launched).reason).toBe(DECLINED_CANCELLED)
    expect(spawner.calls).toStrictEqual([])
  })

  it('spawns nothing when the project’s launch is cancelled while its window is open', async () => {
    const { confirmer, windows } = confirmOver()
    const spawner = countingSpawner()
    const runner = runnerOver(confirmer, spawner)
    const launched = aLaunch(runner)
    await untilSettled()
    const window = windows[0] as FakeWindow

    runner.cancelFor(PROJECT)
    expect(window.closeRequested()).toBe(true)
    expect((await launched).reason).toBe(DECLINED_CANCELLED)
    expect(spawner.calls).toStrictEqual([])
  })

  it('spawns nothing, and opens no window, when the project’s launch is cancelled while it is still being built', async () => {
    const { confirmer, windows } = confirmOver()
    const spawner = countingSpawner()
    const runner = runnerOver(confirmer, spawner)
    // Before the launch's first `await`: the project's entry is the reservation
    // token, and the window that would open a moment later is exactly the one
    // rule 11 says must not be there.
    const launched = aLaunch(runner)
    runner.cancelFor(PROJECT)

    expect((await launched).reason).toBe(DECLINED_CANCELLED)
    expect(windows).toStrictEqual([])
    expect(spawner.calls).toStrictEqual([])
  })

  it('opens no second window for the same installation, and refuses a third app-wide', async () => {
    const { confirmer, windows } = confirmOver()
    const spawner = countingSpawner()
    const runner = runnerOver(confirmer, spawner)

    const first = aLaunch(runner)
    await untilSettled()
    expect(windows).toHaveLength(1)

    const same = await aLaunch(runner)
    expect(same.ok).toBe(false)
    expect(same.reason).toContain('already in flight')
    expect(windows).toHaveLength(1)

    const second = aLaunchIn(runner, OTHER_PROJECT)
    await untilSettled()
    expect(windows).toHaveLength(2)

    const third = await aLaunchIn(runner, 'third')
    expect(third.ok).toBe(false)
    expect(third.reason).toContain(`at most ${String(MAX_IN_FLIGHT)} at a time`)
    expect(windows).toHaveLength(2)
    expect(spawner.calls).toStrictEqual([])

    for (const open of windows) open.fire('closed')
    void first
    void second
  })

  it('asks one installation to confirm at most three launches a minute', async () => {
    let at = NOW
    const { confirmer, windows } = confirmOver()
    const spawner = countingSpawner()
    const runner = runnerOver(confirmer, spawner, { now: () => at })

    for (let attempt = 0; attempt < CONFIRM_RATE_PER_INSTALLATION; attempt += 1) {
      const launched = aLaunch(runner)
      await untilSettled()
      ;(windows[windows.length - 1] as FakeWindow).fire('closed')
      expect((await launched).reason).toBe(DECLINED_CANCELLED)
    }
    expect(windows).toHaveLength(CONFIRM_RATE_PER_INSTALLATION)

    const refused = await aLaunch(runner)
    expect(refused.ok).toBe(false)
    expect(refused.reason).toContain(`${String(CONFIRM_RATE_PER_INSTALLATION)} launches`)
    expect(windows).toHaveLength(CONFIRM_RATE_PER_INSTALLATION)

    // The window is on the request and not on the answer, and it is a window:
    // once the minute it was taken in has passed, the installation is asked
    // again.
    at += CONFIRM_RATE_WINDOW_MS
    const later = aLaunch(runner)
    await untilSettled()
    expect(windows).toHaveLength(CONFIRM_RATE_PER_INSTALLATION + 1)
    ;(windows[windows.length - 1] as FakeWindow).fire('closed')
    expect((await later).reason).toBe(DECLINED_CANCELLED)
    expect(spawner.calls).toStrictEqual([])
  })

  it('asks the whole app to confirm at most six launches a minute', async () => {
    const { confirmer, windows } = confirmOver()
    const spawner = countingSpawner()
    const runner = runnerOver(confirmer, spawner)

    for (let attempt = 0; attempt < CONFIRM_RATE_APP; attempt += 1) {
      const launched = aLaunchIn(runner, `installation-${String(attempt)}`)
      await untilSettled()
      ;(windows[windows.length - 1] as FakeWindow).fire('closed')
      expect((await launched).reason).toBe(DECLINED_CANCELLED)
    }
    expect(windows).toHaveLength(CONFIRM_RATE_APP)

    const refused = await aLaunchIn(runner, 'one-too-many')
    expect(refused.ok).toBe(false)
    expect(refused.reason).toContain(`${String(CONFIRM_RATE_APP)} launches`)
    expect(windows).toHaveLength(CONFIRM_RATE_APP)
    expect(spawner.calls).toStrictEqual([])
  })

  it('pauses an installation for ten seconds after an accepted launch', async () => {
    let at = NOW
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const spawner = replyingSpawner()
    const runner = runnerOver(confirmer, spawner, { now: () => at })

    const launched = aLaunch(runner)
    await untilSettled()
    ready(windows[0] as FakeWindow, clock)
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(windows[0] as FakeWindow), { answer: 'yes' }),
    ).toStrictEqual({ ok: true, data: { answered: true } })
    expect((await launched).ok).toBe(true)
    expect(spawner.calls).toHaveLength(1)

    const paused = await aLaunch(runner)
    expect(paused.ok).toBe(false)
    expect(paused.reason).toContain('10 seconds')

    at += LAUNCH_COOL_DOWN_MS
    const later = aLaunch(runner)
    await untilSettled()
    ready(windows[1] as FakeWindow, clock)
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(windows[1] as FakeWindow), { answer: 'yes' }),
    ).toStrictEqual({ ok: true, data: { answered: true } })
    expect((await later).ok).toBe(true)
    expect(spawner.calls).toHaveLength(2)
  })

  it('drops the window’s own entry once it is gone, however it was answered', async () => {
    // Cancel is a default and an answer is spent, and the window is gone from
    // the module's map as well as from the screen: a later message from that
    // `webContents` is refused like any stranger's, and a close of its run id
    // decides nothing a second time.
    for (const way of ['yes', 'no', 'closed'] as const) {
      const clock = aClock()
      const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
      const decider = recordingDecider()
      confirmer.open(viewFixture(), decider.decide)
      const window = windows[0] as FakeWindow
      const sender = window.webContents
      // `closed` decides whatever the delay is; a yes has to be an answer.
      if (way === 'yes') ready(window, clock)

      if (way === 'closed') {
        window.fire('closed')
      } else {
        await ask(
          ipcMain,
          confirmChannel('answer'),
          fromWindow(window),
          way === 'yes' ? { answer: 'yes' } : { answer: 'no' },
        )
        // Electron's own order: the decision closes the window, and the `closed`
        // that follows is what takes it out of the map.
        window.fire('closed')
      }
      expect(decider.calls, way).toStrictEqual([[way === 'yes', undefined]])

      expect(
        await ask(ipcMain, confirmChannel('fields'), { sender, senderFrame: sender.mainFrame }),
        way,
      ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
      expect(
        await ask(ipcMain, confirmChannel('answer'), { sender, senderFrame: sender.mainFrame }, { answer: 'yes' }),
        way,
      ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })

      confirmer.close(RUN_ID)
      expect(decider.calls, way).toStrictEqual([[way === 'yes', undefined]])
    }
  })
})

describe('the view the window is shown', () => {
  it('is deep-frozen, and carries nothing but strings and numbers', () => {
    const view = confirmView(frozenLaunch())

    expect(Object.isFrozen(view)).toBe(true)
    expect(Object.isFrozen(view.argv)).toBe(true)
    expect(Object.keys(view).sort()).toStrictEqual([
      'argv',
      'installation',
      'kind',
      'planTask',
      'recordedRepository',
      'ref',
      'repository',
      'runId',
      'taskByteLength',
      'taskText',
      'title',
    ])
    // `kind` is the union's tag (D1115): the launch's own view is the one the
    // window draws a `run` argv for, and a subject drawn from the settings half
    // would draw no task and no run id at all.
    expect(view.kind).toBe('launch')

    // The frozen launch's own fields the window must never be shown: the plan,
    // the child's environment and working directory, and the task's bytes -- a
    // `Uint8Array`, which `Object.freeze` does not freeze at all.
    for (const forbidden of ['plan', 'env', 'cwd', 'taskBytes']) {
      expect(Object.keys(view), `the view names ${forbidden}`).not.toContain(forbidden)
    }
    for (const value of Object.values(view)) {
      expect(value).not.toBeInstanceOf(Uint8Array)
      // Everything else is a string, a number, null or an array of strings.
      const plain =
        typeof value === 'string' ||
        typeof value === 'number' ||
        value === null ||
        (Array.isArray(value) && value.every((word) => typeof word === 'string'))
      expect(plain, `the view carries ${String(value)}`).toBe(true)
    }
  })

  it('carries the operator’s own fields, and the exact words the child is spawned with', () => {
    const launch = frozenLaunch({ title: 'the backlog', planTask: 'backlog/triage' })
    const view = confirmView(launch)

    expect(view.runId).toBe(launch.runId)
    expect(view.installation).toBe(PROJECT)
    expect(view.recordedRepository).toBe(RECORDED_REPOSITORY)
    expect(view.repository).toBe(REPOSITORY)
    expect(view.ref).toBe(BRANCH)
    expect(view.title).toBe('the backlog')
    expect(view.planTask).toBe('backlog/triage')
    // The argv is the whole command line, the program word included, field by
    // field: what the window shows is what is spawned.
    expect(view.argv).toStrictEqual([BINARY, ...launch.argv.slice(1)])
  })

  it('shows the whole task with the format characters stripped, and its real byte size', () => {
    const task = 'fix the ​zero-width break and the ‮override'
    const view = confirmView(frozenLaunch({ task }))

    expect(view.taskText).toBe(displayTaskText(task))
    expect(view.taskText).toContain('zero-width break')
    expect(view.taskText).not.toContain('​')
    expect(view.taskText).not.toContain('‮')
    // The size is the **trimmed task's** UTF-8 length: the child is given those
    // bytes, and the number is a fact about them rather than about the display.
    expect(view.taskByteLength).toBe(new TextEncoder().encode(task).byteLength)
  })

  it('is built from the launcher’s own frozen launch, not from a record read again', async () => {
    const { confirmer, ipcMain, windows } = confirmOver()
    const runner = runnerOver(confirmer, countingSpawner())
    void aLaunch(runner)
    await untilSettled()

    const window = windows[0] as FakeWindow
    const reply = (await ask(ipcMain, confirmChannel('fields'), fromWindow(window))) as {
      readonly ok: true
      readonly data: ConfirmView
    }
    expect(reply.data.installation).toBe(PROJECT)
    expect(reply.data.repository).toBe(REPOSITORY)
    expect(reply.data.ref).toBe(BRANCH)
    expect(reply.data.taskText).toBe(TASK)
    expect(reply.data.argv).toStrictEqual([
      BINARY,
      'run',
      '--task-file',
      '-',
      '--json',
      '--run-id',
      reply.data.runId,
      '--repo',
      REPOSITORY,
      '--project',
      PROJECT,
    ])
    expect(reply.data.runId).toBe(RUN_ID)
  })
})

describe('the confirm channels', () => {
  it('has one prefix, and the two names the preload mirrors', () => {
    expect(CONFIRM_CHANNEL_PREFIX).toBe('confirm:')
    expect(confirmChannel('fields')).toBe('confirm:fields')
    expect(confirmChannel('answer')).toBe('confirm:answer')
    expect(CONFIRM_ENTRY_PATH).toBe('/confirm.html')
    expect(CONFIRM_ENTRY_URL).toBe('app://console/confirm.html')
    expect(confirmPreloadPath(APP_PATH)).toBe(join(APP_PATH, 'dist', 'preload', 'confirm.js'))
  })
})

// ---------------------------------------------------------------------------
// The window's other question: the settings edit (the settings-edit plan's C3,
// D1103-D1107, D1112, D1115; design section 5.1 rule 12).
// ---------------------------------------------------------------------------
//
// One implementation, two questions, and this is the second one driven through
// the **real** window: the read, the dry run, the window and the write. Each
// case names the mutation it catches:
//
//   - a flow that **spawned the write before the yes** fails "writes only once
//     the window's own top frame said yes": the child list is read while the
//     window is open and is one dry run long;
//   - a flow that **let a frame other than the window's own top frame answer**
//     fails the sender case -- the gate `confirm.ts` holds for the launch,
//     driven for the second view;
//   - a flow that **gave a write the dry run’s words** fails the widening
//     case, and the argv it asserts is the one the **real** `argvFor` builds;
//   - a flow that **wrote after the installation moved** fails both cancel
//     cases, one with a window open and one while the dry run is in flight;
//   - a flow that **retried a refusal** fails "answers a refused write with the
//     CLI's sentence, and starts no second child" (D1112);
//   - a flow that **spawned a `repo`-layer write naming no checkout, or drew a
//     target line that was not the argv's own `--repo` word** fails "names the
//     file a `repo`-layer edit writes" (RC80, L12).

describe('the settings edit behind the same window', () => {
  it('reads, dry-runs, asks, and writes only once the window’s own top frame said yes', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource()
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const set = { op: 'set', key: SETTINGS_KEY, value: '30' } as const

    const edited = runner.edit(set)
    await untilSettled()

    // Rule 12's order: the read named the layer, the dry run classified the
    // edit, and **the write is not a child yet** -- the window is.
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
    expect(source.spawns[0]?.layer).toBe('project')
    expect(source.spawns[0]?.shown).toStrictEqual(settingsArgv('dry-run', set))
    expect(windows).toHaveLength(1)
    const window = windows[0] as FakeWindow

    // The window is the settings question -- it says so with its own tag -- and
    // it draws the write's argv, which is what the child is held to.
    const shown = await settingsShownOf(ipcMain, window)
    expect(shown.project).toBe(PROJECT)
    expect(shown.key).toBe(SETTINGS_KEY)
    expect(shown.widening).toBe(false)
    expect(shown.argv).toStrictEqual(settingsArgv('narrowing', set))

    ready(window, clock)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    expect(await edited).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'narrowing'])
    // What the window showed is what is spawned: the source is handed the drawn
    // argv, which is the one it refuses a plan for differing from.
    expect(source.spawns[1]?.shown).toStrictEqual(shown.argv)
  })

  it('names the file a `repo`-layer edit writes, in the window and in both spawns (RC80, L12)', async () => {
    // The row's own `target_layer` is the layer written (D1105), and a
    // repository-layer edit is the one whose target the layer's name does not
    // give: `--layer repo` says *a checkout's `fugaro.yaml`* and not *which*.
    // The window draws the file, read out of the argv the two spawns carry, so
    // the line and the child are one plan.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const directory = '/Users/owner/src/checkout'
    const source = settingsEditSource({
      read: () => Promise.resolve({ document: settingsReadDocument([settingsRow({ target_layer: 'repo' })]) }),
      dryRun: { refusal: null, document: settingsDryRun({ layer: 'repo' }), text: '' },
    })
    const runner = createSettingsEdit({
      ...source.deps,
      argvForEdit: (args, phase, layer) => Promise.resolve(settingsArgv(phase, args, layer, directory)),
      confirmer,
    })
    const set = { op: 'set', key: SETTINGS_KEY, value: '30' } as const
    const edited = runner.edit(set)
    await untilSettled()
    const window = windows[0] as FakeWindow

    const shown = await settingsShownOf(ipcMain, window)
    expect(shown.layer).toBe('repo')
    expect(shown.target).toBe(`writes fugaro.yaml in ${directory}`)
    expect(shown.argv).toStrictEqual(settingsArgv('narrowing', set, 'repo', directory))
    // The pair is in front of the terminator, so the child reads it as a flag
    // and not as part of the value.
    expect(shown.argv[shown.argv.indexOf('--repo') + 1]).toBe(directory)
    expect(shown.argv.indexOf('--repo')).toBeLessThan(shown.argv.indexOf('--'))
    expect(source.spawns[0]?.shown).toStrictEqual(settingsArgv('dry-run', set, 'repo', directory))

    ready(window, clock)
    await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })
    expect(await edited).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'narrowing'])
    expect(source.spawns[1]?.shown).toStrictEqual(shown.argv)
  })

  it('writes nothing for a no and for a close, and answers the console’s cancel sentence', async () => {
    for (const way of ['no', 'closed'] as const) {
      const clock = aClock()
      const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
      const source = settingsEditSource()
      const runner = createSettingsEdit({ ...source.deps, confirmer })
      const edited = runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })
      await untilSettled()
      const window = windows[0] as FakeWindow

      if (way === 'no') {
        ready(window, clock)
        await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'no' })
      } else {
        window.fire('closed')
      }
      expect(await edited, way).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
      expect(source.spawns.map((call) => call.phase), way).toStrictEqual(['dry-run'])
    }
  })

  it('writes nothing for an answer from any frame but the window’s own top frame', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource()
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const edited = runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    const dashboard = fakeContents(CONFIRM_ENTRY_URL)
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: dashboard, senderFrame: dashboard.mainFrame }, { answer: 'yes' }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
    const subframe = { url: CONFIRM_ENTRY_URL }
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: window.webContents, senderFrame: subframe }, { answer: 'yes' }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })

    // Two yeses that were not answers decided nothing, and the window is still
    // the one waiting: the operator's own click is what writes.
    await untilSettled()
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
    expect(window.closeRequested()).toBe(false)

    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    expect(await edited).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'narrowing'])
  })

  it('spawns the same write argv for a widening and for a narrowing, and writes only after the tick for a widening', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource({
      dryRun: { refusal: null, document: settingsDryRun({ widening: true, why: 'this raises the cap' }), text: '' },
    })
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const set = { op: 'set', key: SETTINGS_KEY, value: '30' } as const
    const edited = runner.edit(set)
    await untilSettled()
    const window = windows[0] as FakeWindow

    const shown = await settingsShownOf(ipcMain, window)
    expect(shown.widening).toBe(true)
    expect(shown.confirmNeedsTick).toBe(true)
    expect(shown.argv).toStrictEqual(settingsArgv('widening', set))
    expect(shown.argv).not.toContain('--dry-run')
    // **And no write phase word either, on this tree.** The write's one word is
    // `--no-apply` (D1565, D1572), and it is held off the wire
    // below `NO_APPLY_CLI_FLOOR` (0.26.0), and this installation's stub CLI is
    // older, so no child is handed it (`spawn.test.ts` drives the other branch, a
    // child whose CLI has it). Spawning it regardless is what would make every
    // confirmed edit fail with `unknown flag: --no-apply` instead of saving the
    // change.
    expect(shown.argv).not.toContain('--no-apply')

    ready(window, clock)
    // A yes without the tick is refused by the **main process** as well as
    // disabled in the document: the tick is D1109's own answer to a stray click,
    // and a document that failed to disable anything still cannot write a
    // widening unticked.
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes', ticked: false })).toStrictEqual({
      ok: false,
      reason: CONFIRM_TICK_NEEDED,
    })
    await untilSettled()
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])

    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes', ticked: true })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    expect(await edited).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'widening'])
    expect(source.spawns[1]?.shown).toStrictEqual(shown.argv)

    // The same write argv again for a narrowing: the two write phases are one
    // command line, whatever the dry run's `widening` field said. The field
    // decides the console's own question -- the tick, which gates Confirm above
    // -- and not a word of what the child is spawned with.
    const narrow = settingsEditSource()
    const narrowing = createSettingsEdit({ ...narrow.deps, confirmer })
    const lowered = narrowing.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })
    await untilSettled()
    const lower = windows[1] as FakeWindow
    ready(lower, clock)
    expect((await settingsShownOf(ipcMain, lower)).confirmNeedsTick).toBe(false)

    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(lower), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    expect(await lowered).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
    expect(narrow.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'narrowing'])
    expect(narrow.spawns[1]?.shown).not.toContain('--dry-run')
    expect(narrow.spawns[1]?.shown).not.toContain('--no-apply')
  })

  it('enforces the models write’s tick, and files its window under the installation', async () => {
    // The models write is the **second** subject that carries a widening's tick
    // (MW1, D2903), and it is the same gate rather than a second one:
    // `widenAnswerable` asks the subject, so a yes without the tick decides
    // nothing here exactly as it decides nothing for a settings edit. What is
    // pinned is both halves -- the refusal in the main process, and the identity
    // `close` reaches the window by, which is the installation the write lands
    // in and not the model it is about.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const decider = recordingDecider()
    const subject = modelsAddFixture()
    expect(confirmSubjectID(subject)).toBe(modelsAddConfirmID(subject.project))
    confirmer.open(subject, decider.decide)
    const window = windows[0] as FakeWindow
    ready(window, clock)

    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes', ticked: false }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_TICK_NEEDED })
    expect(decider.calls).toStrictEqual([])

    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes', ticked: true }),
    ).toStrictEqual({ ok: true, data: { answered: true } })
    expect(decider.calls).toStrictEqual([[true, undefined]])
  })

  it('decides the image write on a plain yes, and files its window under the installation', async () => {
    // The image write is the one subject of this window that **carries no
    // tick** (MW2, D2903): it raises no limit and MD2's document has no
    // `widening` member, so it is a narrowing's window -- one deliberate click,
    // as the wizard's apply is. `widenAnswerable` reads the subject, so the
    // gate is the same one and what it answers here is the opposite of the
    // models write's: a yes **without** the tick decides the write. The identity
    // is the installation the entry lands in, exactly as the models write's is.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const decider = recordingDecider()
    const subject = imageAddFixture()
    expect(confirmSubjectID(subject)).toBe(imageAddConfirmID(subject.project))
    expect(subject.confirmNeedsTick).toBe(false)
    confirmer.open(subject, decider.decide)
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // A yes with the tick false -- which is what the window's Confirm button
    // sends when the view carries no tick -- is the whole of the answer here.
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes', ticked: false }),
    ).toStrictEqual({ ok: true, data: { answered: true } })
    expect(decider.calls).toStrictEqual([[true, undefined]])
  })

  it('cancels the edit, and closes no other project’s window, when the installation moves', async () => {
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource()
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const edited = runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })
    await untilSettled()
    const window = windows[0] as FakeWindow

    // Another installation's change is not this window's: `cancelFor` names a
    // project, and the identity it becomes is the one the read named.
    runner.cancelFor(OTHER_PROJECT)
    expect(window.closeRequested()).toBe(false)

    runner.cancelFor(PROJECT)
    expect(window.closeRequested()).toBe(true)
    expect(await edited).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])

    // Electron's own order: the decision closed the window, and the `closed`
    // that follows decides nothing more.
    window.fire('closed')
  })

  it('opens no window, and writes nothing, when the installation moves while the dry run is in flight', async () => {
    const { confirmer, windows } = confirmOver()
    const held = deferred<SettingsEditSpawn>()
    const source = settingsEditSource({ dryRun: () => held.promise })
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const edited = runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })
    await untilSettled()

    // The read and the dry run are in flight and no window exists yet: the mark
    // `cancelFor` leaves is the whole of what can cancel this edit, because
    // there is no window for a close to reach.
    expect(windows).toStrictEqual([])
    runner.cancelFor(PROJECT)
    held.resolve({ refusal: null, document: settingsDryRun(), text: '' })

    expect(await edited).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
    expect(windows).toStrictEqual([])
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
  })

  it('answers a refused dry run with the CLI’s own sentence, and opens no window', async () => {
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource({ dryRun: { refusal: DRY_RUN_REFUSAL, document: null, text: '' } })
    const runner = createSettingsEdit({ ...source.deps, confirmer })

    expect(await runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })).toStrictEqual({
      ok: false,
      sentence: DRY_RUN_REFUSAL,
    })
    expect(windows).toStrictEqual([])
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
  })

  it('answers a sentence, rather than rejecting, when a source throws', async () => {
    // `edit` answers an outcome: the operation draws a sentence and has nothing
    // to do with a rejected promise. Three of the four steps await a process --
    // a plan built over an installation that can have moved, a child that can
    // fail to start, time out or be killed with the console (`runToCompletion`
    // rejects for all three) -- so a throw is the refusal a returned one is.
    const cases: readonly (readonly [string, Partial<Omit<SettingsEditDeps, 'confirmer'>>])[] = [
      [
        'the argv could not be built',
        { argvForEdit: (): Promise<readonly string[]> => Promise.reject(new Error(SETTINGS_PLAN_FAILED)) },
      ],
      [
        'the child could not be started',
        { spawnEdit: (): Promise<SettingsEditSpawn> => Promise.reject(new Error(SETTINGS_SPAWN_FAILED)) },
      ],
    ]
    for (const [name, over] of cases) {
      const { confirmer, windows } = confirmOver()
      const source = settingsEditSource()
      const runner = createSettingsEdit({ ...source.deps, ...over, confirmer })

      expect(await runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' }), name).toStrictEqual({
        ok: false,
        sentence: name === 'the argv could not be built' ? SETTINGS_PLAN_FAILED : SETTINGS_SPAWN_FAILED,
      })
      expect(windows, name).toStrictEqual([])
    }
  })

  it('reaches no window when an installation with no edit in flight moves', () => {
    // The runner's own contract, and `launch.ts`'s shape for the same case: a
    // cancel that arrives between two edits decides nothing and closes nothing,
    // because there is no window of this flow's open. The no-op is the flow's
    // own rather than the confirmer's -- an id the confirmer does not hold is a
    // detail of one implementation of it.
    const closes: string[] = []
    const runner = createSettingsEdit({
      ...settingsEditSource().deps,
      confirmer: {
        open: (): void => undefined,
        close: (id: string): void => {
          closes.push(id)
        },
      },
    })

    runner.cancelFor(PROJECT)

    expect(closes).toStrictEqual([])
  })

  it('refuses a dry run that answered for another key, and writes nothing', async () => {
    // The window's key is the **dry run's** and the layer written is the
    // **row's**, so a document about another key would be drawn as this edit's
    // and then written against this key's row. A dry run that answers for an
    // edit the operator did not ask for is refused before the window exists.
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource({
      dryRun: { refusal: null, document: settingsDryRun({ key: 'budget.other' }), text: '' },
    })
    const runner = createSettingsEdit({ ...source.deps, confirmer })

    expect(await runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })).toStrictEqual({
      ok: false,
      sentence: SETTINGS_EDIT_DISAGREES,
    })
    expect(windows).toStrictEqual([])
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
  })

  it('refuses a dry run that answered for another layer, and writes nothing', async () => {
    // The write's `--layer` is the read's row and the document's `layer` is the
    // dry run's own answer about where it would land: a document naming another
    // layer is a classification of a different write, and the console must not
    // read its `widening` as if it were this one's.
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource({
      dryRun: { refusal: null, document: settingsDryRun({ layer: 'local' }), text: '' },
    })
    const runner = createSettingsEdit({ ...source.deps, confirmer })

    expect(await runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })).toStrictEqual({
      ok: false,
      sentence: SETTINGS_EDIT_DISAGREES,
    })
    expect(windows).toStrictEqual([])
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
  })

  it('refuses a dry run whose document carries a refusal, and writes nothing', async () => {
    // The CLI prints `refusal` empty in every document it prints
    // (`settingsWriteDoc`, internal/cli/settings_set.go): a refusal is its own
    // sentence with a non-zero exit and no document. A zero-exit document that
    // carries one is a state this CLI never produces, so it is refused rather
    // than read as a classification and written over.
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource({
      dryRun: { refusal: null, document: settingsDryRun({ refusal: DRY_RUN_MEMBER_REFUSAL }), text: '' },
    })
    const runner = createSettingsEdit({ ...source.deps, confirmer })

    expect(await runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })).toStrictEqual({
      ok: false,
      sentence: SETTINGS_EDIT_REFUSED,
    })
    expect(windows).toStrictEqual([])
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
  })

  it('answers a refused write with the CLI’s sentence, and starts no second child', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource({ write: { refusal: STALE_WRITE_REFUSAL, document: null, text: '' } })
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const edited = runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })
    await untilSettled()
    const window = windows[0] as FakeWindow

    ready(window, clock)
    await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })
    expect(await edited).toStrictEqual({ ok: false, sentence: STALE_WRITE_REFUSAL })
    // D1112: the compare-and-swap refusal exists because another writer won, so
    // it is shown and never retried -- a third child here would be this console
    // deciding an edit it was told not to make. The operator's way back is a
    // **read** (`Read again`), which is the renderer's control and a new flow.
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'narrowing'])
    expect(windows).toHaveLength(1)
  })

  it('answers the source’s own moved sentence when the argv it would spawn is not the one shown', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource({ write: { refusal: SETTINGS_EDIT_MOVED, document: null, text: '' } })
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const edited = runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })
    await untilSettled()
    const window = windows[0] as FakeWindow

    ready(window, clock)
    await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })
    expect(await edited).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_MOVED })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'narrowing'])
  })

  it('refuses a key the read does not carry, and one the CLI says this console may not write', async () => {
    // D1111 and D1102: a row the CLI prints no value for is one the screen never
    // shows and never edits, so it is a key this edit has no row for at all --
    // and a row the CLI says may not be written (or names no layer for) is a
    // re-read's refusal rather than a key that is not there.
    const cases: readonly (readonly [string, unknown, string])[] = [
      ['no row at all', settingsReadDocument([settingsRow({ key: 'budget.other' })]), SETTINGS_EDIT_NO_ROW],
      ['a row the CLI prints no value for', settingsReadDocument([settingsRow({ sensitive: true })]), SETTINGS_EDIT_NO_ROW],
      ['a row the console may not write', settingsReadDocument([settingsRow({ writable: false })]), SETTINGS_EDIT_NOT_WRITABLE],
      ['a row with no layer named', settingsReadDocument([settingsRow({ target_layer: '' })]), SETTINGS_EDIT_NOT_WRITABLE],
    ]
    for (const [name, document, sentence] of cases) {
      const { confirmer, windows } = confirmOver()
      const source = settingsEditSource({ read: () => Promise.resolve({ document }) })
      const runner = createSettingsEdit({ ...source.deps, confirmer })

      expect(await runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' }), name).toStrictEqual({
        ok: false,
        sentence,
      })
      expect(windows, name).toStrictEqual([])
      expect(source.spawns, name).toStrictEqual([])
    }
  })

  it('refuses a read document this build cannot read, rather than opening a window on it', async () => {
    const cases: readonly (readonly [string, unknown])[] = [
      ['another version', { ...settingsReadDocument([settingsRow()]), version: 2 }],
      ['no document at all', null],
      ['a row of the wrong type', settingsReadDocument([settingsRow({ writable: 'true' })])],
      ['a read that is not an object', ['settings']],
    ]
    for (const [name, document] of cases) {
      const { confirmer, windows } = confirmOver()
      const source = settingsEditSource({ read: () => Promise.resolve({ document }) })
      const runner = createSettingsEdit({ ...source.deps, confirmer })
      const outcome = await runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })

      expect(outcome.ok, name).toBe(false)
      expect(outcome.sentence, name).toMatch(/version 2|does not read/)
      expect(windows, name).toStrictEqual([])
      expect(source.spawns, name).toStrictEqual([])
    }
  })

  it('shows the CLI’s own sentence for a read that refused, and this console’s for one it could not make', async () => {
    const cli = { sentence: 'no installation named sandbox' }
    const failing = settingsEditSource({ read: () => Promise.reject(cli) })
    const refused = await createSettingsEdit({ ...failing.deps, confirmer: confirmOver().confirmer }).edit({
      op: 'set',
      key: SETTINGS_KEY,
      value: '30',
    })
    expect(refused).toStrictEqual({ ok: false, sentence: cli.sentence })

    const broken = settingsEditSource({ read: () => Promise.reject(new Error('the child never started')) })
    const failed = await createSettingsEdit({ ...broken.deps, confirmer: confirmOver().confirmer }).edit({
      op: 'set',
      key: SETTINGS_KEY,
      value: '30',
    })
    expect(failed).toStrictEqual({ ok: false, sentence: 'the child never started' })
  })

  it('refuses a second edit of the same project while the first is open, and no other project’s', async () => {
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource()
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const first = runner.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })
    await untilSettled()

    expect(await runner.edit({ op: 'unset', key: SETTINGS_KEY })).toStrictEqual({
      ok: false,
      sentence: SETTINGS_EDIT_BUSY,
    })
    expect(windows).toHaveLength(1)
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])

    // Once the first is answered the project is free again: the reservation is
    // the edit's, not the installation's for ever.
    ;(windows[0] as FakeWindow).fire('closed')
    expect(await first).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
    const second = runner.edit({ op: 'unset', key: SETTINGS_KEY })
    await untilSettled()
    expect(windows).toHaveLength(2)
    ;(windows[1] as FakeWindow).fire('closed')
    expect(await second).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
  })

  it('refuses a request that is not a subcommand, a key and a value', async () => {
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource()
    const runner = createSettingsEdit({ ...source.deps, confirmer })

    const shapes: readonly ValidatedArguments[] = [
      { op: 'add', key: SETTINGS_KEY, value: '30' },
      { op: 'set', key: SETTINGS_KEY },
      { op: 'set', key: '', value: '30' },
      { op: 'unset', key: SETTINGS_KEY, value: '30' },
    ]
    for (const args of shapes) {
      expect(await runner.edit(args), JSON.stringify(args)).toStrictEqual({
        ok: false,
        sentence: SETTINGS_EDIT_SHAPE,
      })
    }
    expect(windows).toStrictEqual([])
    expect(source.spawns).toStrictEqual([])
  })

  it('spawns an unset with no value and no terminator', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    // An unset's dry run carries no new value, which is the CLI's own answer for
    // "the key is gone": the window draws an empty `New value` rather than one
    // this console invented.
    const source = settingsEditSource({ dryRun: { refusal: null, document: settingsDryRun({ new: '' }), text: '' } })
    const runner = createSettingsEdit({ ...source.deps, confirmer })
    const edited = runner.edit({ op: 'unset', key: SETTINGS_KEY })
    await untilSettled()
    const window = windows[0] as FakeWindow

    const shown = await settingsShownOf(ipcMain, window)
    expect(shown.newValue).toBe('')
    expect(shown.argv).toStrictEqual(settingsArgv('narrowing', { op: 'unset', key: SETTINGS_KEY }))
    expect(shown.argv).not.toContain('--')

    ready(window, clock)
    await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })
    expect(await edited).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
    expect(source.spawns[1]?.shown).toStrictEqual(shown.argv)
  })

  it('declines every edit before main has built the window, and cancels nothing', async () => {
    expect(await DECLINING_SETTINGS_EDITOR.edit({ op: 'set', key: SETTINGS_KEY, value: '30' })).toStrictEqual({
      ok: false,
      sentence: SETTINGS_EDIT_UNBUILT,
    })
    expect(() => DECLINING_SETTINGS_EDITOR.cancelFor(PROJECT)).not.toThrow()
  })

  it('names a settings window by its project, a launch’s by its run id, and closes only the one named', async () => {
    // The two questions are told apart by identity (D1115), which is what lets
    // one map of open windows hold both: a run id is `\d{8}-\d{6}-[0-9a-f]{4}`
    // and a project name cannot be one, so a close reaches the right window
    // whichever question it is.
    expect(settingsConfirmID(PROJECT)).toBe(`${SETTINGS_CONFIRM_PREFIX}${PROJECT}`)
    expect(settingsConfirmID(PROJECT)).not.toBe(RUN_ID)

    const { confirmer, ipcMain, windows } = confirmOver()
    const launch = viewFixture()
    confirmer.open(launch, recordingDecider().decide)
    confirmer.open(settingsSubject(), recordingDecider().decide)
    expect(windows).toHaveLength(2)

    // Both windows are open at once, and each is shown its own subject: the
    // settings half is not a second window implementation, so this is the same
    // `fields` gate answering the same two questions it does for a launch.
    expect(await subjectOf(ipcMain, windows[0] as FakeWindow)).toStrictEqual(launch)
    expect((await subjectOf(ipcMain, windows[1] as FakeWindow)).kind).toBe('settings')

    confirmer.close(settingsConfirmID(PROJECT))
    expect((windows[0] as FakeWindow).closeRequested()).toBe(false)
    expect((windows[1] as FakeWindow).closeRequested()).toBe(true)
  })
})

// ---------------------------------------------------------------------------
// The same window's fourth subject: a first setup (SW3a, D2904).
//
// The window is one implementation for every question it is asked (D1115,
// D2902), and the setup wizard is the subject SW3a added to `ConfirmSubject`.
// What this describe holds is the window's **shared** half, the two things that
// are written per subject rather than per flow: the phase rule (`phaseTakes`),
// which says which answer the question on screen is answered with, and the
// identity (`confirmSubjectID`), which is how a caller that knows only the
// project closes its own window.
//
// What the case pins. A setup window takes a yes and refuses a submit -- the
// form's answer arriving at a question that has no form and no dry run behind
// it -- and the decider's empty call list is the claim that a refused answer
// decided nothing. Asserted, not inferred from the entry form's case: the phase
// rule is a truth table over the union, and SW3a's fourth subject is the one
// nobody had written a row for. The identity half is the one that moves: with
// `confirmSubjectID` left as the launch-or-settings pair it was, the close below
// finds no window.
// ---------------------------------------------------------------------------

describe('the setup wizard behind the same window', () => {
  it('refuses a submit on a setup window, and knows one by its project', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const decider = recordingDecider()
    confirmer.open(setupSubject(), decider.decide)
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // A setup window asks one question -- the operator's go to run the CLI -- and
    // a `submit` is the entry form's answer arriving at it. It is refused by name
    // rather than guessed at, nothing is decided, and the window stays open on
    // the question it was actually asking.
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: 'x' }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_PHASE_REFUSAL })
    expect(decider.calls).toStrictEqual([])
    expect(window.closeRequested()).toBe(false)

    // The window's identity is the project its answers name, which is what the
    // flow holds: a close by that id reaches this window and declines it, and a
    // setup window is not closed by the run id a launch's is named by.
    expect(setupConfirmID(PROJECT)).toBe(`setup:${PROJECT}`)
    expect(setupConfirmID(PROJECT)).not.toBe(RUN_ID)
    confirmer.close(RUN_ID)
    expect(window.closeRequested()).toBe(false)
    confirmer.close(setupConfirmID(PROJECT))
    expect(window.closeRequested()).toBe(true)
    expect(decider.calls).toStrictEqual([[false, undefined]])
  })
})

// ---------------------------------------------------------------------------
// D2902's one modal: the entry form, the dry run's diff and the confirmation,
// in the same window (SU1).
//
// `createSettingsEditor` is driven through the **real** window here, because
// what this describe has to hold is a property of the window as much as of the
// flow: the channel's answer is one typed object rather than a boolean
// (`src/preload/confirm.ts`), the form's own `submit` is held by the main
// process until the dry run has put the diff in that same window, and the
// second `yes` writes. A mutation that let any frame but the window's own top
// frame submit is caught below on `source.spawns` -- a dry run is a child, and
// a child is observable where a reply a test could have got wrong is not.
// ---------------------------------------------------------------------------

describe('the entry form behind the same window', () => {
  it('takes the value, runs the dry run, shows the diff in the same window and writes on the second yes', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource()
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    const edited = editor.open({ key: SETTINGS_KEY })
    await untilSettled()

    // One window, opened on the entry form: the dry run has not run, so there
    // is no diff to draw and no child has been started.
    expect(windows).toHaveLength(1)
    const window = windows[0] as FakeWindow
    const form = await entryShownOf(ipcMain, window)
    expect(form.project).toBe(PROJECT)
    expect(form.key).toBe(SETTINGS_KEY)
    expect(form.current).toBe('25')
    expect(source.spawns).toStrictEqual([])

    // The form's OK is an answer that moves the edit on, so rule 11's delay
    // covers it exactly as it covers a yes: the value is refused until the
    // window has been on screen for `CONFIRM_READY_DELAY_MS`.
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '30' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_NOT_YET,
    })
    expect(source.spawns).toStrictEqual([])

    ready(window, clock)
    const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '30' })
    await untilSettled()

    // The value the window's own top frame delivered is what the dry run is
    // composed from -- `set` and that value, over the layer the read named.
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
    expect(source.spawns[0]?.layer).toBe('project')
    expect(source.spawns[0]?.shown).toStrictEqual(
      settingsArgv('dry-run', { op: 'set', key: SETTINGS_KEY, value: '30' }),
    )

    // The dry run's diff goes into **that** window: the submit's own reply is
    // what tells the document its form has become the question, and no second
    // window was opened to ask it.
    expect(await submitted).toStrictEqual({ ok: true, data: { settled: true } })
    expect(windows).toHaveLength(1)
    const shown = await settingsShownOf(ipcMain, window)
    expect(shown.project).toBe(PROJECT)
    expect(shown.key).toBe(SETTINGS_KEY)
    expect(shown.oldValue).toBe('25')
    expect(shown.newValue).toBe('30')
    expect(shown.widening).toBe(false)
    expect(shown.argv).toStrictEqual(settingsArgv('narrowing', { op: 'set', key: SETTINGS_KEY, value: '30' }))

    // The delay is the second question's own: the confirming button appeared
    // under the pointer that clicked OK, so a yes at that instant is not an
    // answer and nothing is written.
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_NOT_YET,
    })
    await untilSettled()
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])

    ready(window, clock)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    expect(await edited).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'narrowing'])
    // What the window showed is what is spawned: the source is handed the drawn
    // argv, which is the one it refuses a plan for differing from.
    expect(source.spawns[1]?.shown).toStrictEqual(shown.argv)
  })

  it('composes an unset with no value and no terminator when the form answers a reset', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource()
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    const edited = editor.open({ key: SETTINGS_KEY })
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // `null` is R6's Reset to default and not an empty string: the two are
    // different edits -- an `unset` writes no value at all -- and the flow tells
    // them apart from the answer's own `value` member.
    const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: null })
    await untilSettled()
    expect(source.spawns[0]?.shown).toStrictEqual(settingsArgv('dry-run', { op: 'unset', key: SETTINGS_KEY }))
    expect(await submitted).toStrictEqual({ ok: true, data: { settled: true } })

    ready(window, clock)
    await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })
    expect(await edited).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run', 'narrowing'])
    expect(source.spawns[1]?.shown).toStrictEqual(settingsArgv('narrowing', { op: 'unset', key: SETTINGS_KEY }))
  })

  it('decides nothing for a submit from any frame but the window’s own top frame', async () => {
    // The mutation check. The form's own value is a child spawn; drop the
    // `mainFrame` identity check (or the "is this a window this module opened"
    // one) and the subframe below is accepted, which fails this case on
    // `source.spawns` -- one dry run where zero is required.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource()
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    void editor.open({ key: SETTINGS_KEY })
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    const dashboard = fakeContents(CONFIRM_ENTRY_URL)
    expect(
      await ask(
        ipcMain,
        confirmChannel('answer'),
        { sender: dashboard, senderFrame: dashboard.mainFrame },
        { answer: 'submit', value: '30' },
      ),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
    const subframe = { url: CONFIRM_ENTRY_URL }
    expect(
      await ask(
        ipcMain,
        confirmChannel('answer'),
        { sender: window.webContents, senderFrame: subframe },
        { answer: 'submit', value: '30' },
      ),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })

    await untilSettled()
    expect(source.spawns).toStrictEqual([])
    expect(window.closeRequested()).toBe(false)
    expect((await entryShownOf(ipcMain, window)).key).toBe(SETTINGS_KEY)

    // And the operator's own click, on the value they typed, still goes
    // through: what the gate refuses is the sender and not the form.
    const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '7' })
    await untilSettled()
    expect(source.spawns[0]?.shown).toStrictEqual(
      settingsArgv('dry-run', { op: 'set', key: SETTINGS_KEY, value: '7' }),
    )
    expect(await submitted).toStrictEqual({ ok: true, data: { settled: true } })
  })

  it('takes a submit on the form and a yes on the diff, and neither on the other question', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource()
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    const edited = editor.open({ key: SETTINGS_KEY })
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // A yes on the form is the diff's own answer arriving a phase early: the two
    // questions have different consequences -- a yes spawns the write, a submit
    // only starts a dry run -- so it is refused by name rather than guessed at.
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_PHASE_REFUSAL,
    })
    expect(source.spawns).toStrictEqual([])

    const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '30' })
    await untilSettled()
    expect(await submitted).toStrictEqual({ ok: true, data: { settled: true } })

    // And once the diff is up, a submit is the form's answer a phase late.
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '40' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_PHASE_REFUSAL,
    })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])

    ready(window, clock)
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    expect(await edited).toStrictEqual({ ok: true, sentence: SETTINGS_WRITE_TEXT })
  })

  it('holds the form’s OK while the dry run is in flight, answers nothing else, and lets it be taken back', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const dry = deferred<SettingsEditSpawn>()
    const source = settingsEditSource({ dryRun: () => dry.promise })
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    const edited = editor.open({ key: SETTINGS_KEY })
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // The OK is with the flow and the dry run is running: the window is neither
    // form nor diff, so neither question can be answered again -- only the
    // operator's Cancel is read, which is rule 11's "cancel is the default"
    // applied to the one state that would otherwise hold them for the length of
    // a child.
    const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '30' })
    await untilSettled()
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '40' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_ALREADY_ANSWERED,
    })
    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' })).toStrictEqual({
      ok: false,
      reason: CONFIRM_ALREADY_ANSWERED,
    })

    expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'no' })).toStrictEqual({
      ok: true,
      data: { answered: true },
    })
    // The held OK is answered **refused** rather than left pending, and the
    // window goes away: the document can draw the sentence it was given.
    expect(await submitted).toStrictEqual({ ok: false, reason: CONFIRM_NOT_SETTLED })
    expect(window.closeRequested()).toBe(true)

    // The dry run landing afterwards changes nothing: its diff has no window to
    // settle and the edit was cancelled with nothing written.
    dry.resolve({ refusal: null, document: settingsDryRun(), text: '' })
    await untilSettled()
    expect(await edited).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
  })

  it('cancels the edit, and writes nothing, for a no on the form and for a close of it', async () => {
    for (const way of ['no', 'closed'] as const) {
      const clock = aClock()
      const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
      const source = settingsEditSource()
      const editor = createSettingsEditor({ ...source.deps, confirmer })
      const edited = editor.open({ key: SETTINGS_KEY })
      await untilSettled()
      const window = windows[0] as FakeWindow

      if (way === 'no') {
        // Cancel is the default, and a no is the window's own way out: it is
        // answered at the instant it is clicked, with no delay to wait out.
        expect(await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'no' })).toStrictEqual({
          ok: true,
          data: { answered: true },
        })
      } else {
        window.fire('closed')
      }
      expect(await edited, way).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
      expect(source.spawns, way).toStrictEqual([])
    }
  })

  it('answers a refused dry run with the CLI’s own sentence, closes the form, and writes nothing', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource({ dryRun: { refusal: DRY_RUN_REFUSAL, document: null, text: '' } })
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    const edited = editor.open({ key: SETTINGS_KEY })
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '30' })
    await untilSettled()
    // The form's own OK is answered **refused** rather than left pending: the
    // window never became the diff, so the document has nothing to draw and
    // must not wait for a reply that will not come.
    expect(await submitted).toStrictEqual({ ok: false, reason: CONFIRM_NOT_SETTLED })
    expect(await edited).toStrictEqual({ ok: false, sentence: DRY_RUN_REFUSAL })
    expect(window.closeRequested()).toBe(true)
    expect(source.spawns.map((call) => call.phase)).toStrictEqual(['dry-run'])
  })

  it('refuses a submit for a key this console does not write, and writes nothing', async () => {
    for (const row of [settingsRow({ writable: false }), settingsRow({ target_layer: '' })]) {
      const clock = aClock()
      const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
      const source = settingsEditSource({
        read: (): Promise<{ readonly document: unknown }> =>
          Promise.resolve({ document: settingsReadDocument([row]) }),
      })
      const editor = createSettingsEditor({ ...source.deps, confirmer })
      const edited = editor.open({ key: SETTINGS_KEY })
      await untilSettled()
      const window = windows[0] as FakeWindow

      // The form draws no control for such a key (R5): its read-only shape is
      // the command that does write it, and its only answer is Cancel. A submit
      // that arrives anyway is a document that did not follow the view it was
      // shown, and it is refused before any argv is built.
      expect((await entryShownOf(ipcMain, window)).control).toBeNull()
      ready(window, clock)
      const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '30' })
      await untilSettled()
      expect(await submitted).toStrictEqual({ ok: false, reason: CONFIRM_NOT_SETTLED })
      expect(await edited).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_NOT_WRITABLE })
      expect(source.spawns).toStrictEqual([])
    }
  })

  it('refuses a value the operation’s own gate refuses, and spawns nothing at all', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const source = settingsEditSource()
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    const edited = editor.open({ key: SETTINGS_KEY })
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // U+202E, the right-to-left override: a value that reads as one string and
    // is another. The entry form's own rule is a pre-check for its button -- text
    // is text to it -- and `spawn.ts` holds a value only to being non-empty,
    // NUL-free and bounded, so this is the value the operation's own gate is here
    // for. Without it the dry run would be spawned, its diff shown, and the
    // string written on the second click.
    const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), {
      answer: 'submit',
      value: `30${'\u202e'}gnirts`,
    })
    await untilSettled()
    expect(await submitted).toStrictEqual({ ok: false, reason: CONFIRM_NOT_SETTLED })
    expect(await edited).toStrictEqual({
      ok: false,
      sentence: 'value carries an invisible format character (U+202E)',
    })
    expect(window.closeRequested()).toBe(true)
    expect(source.spawns).toStrictEqual([])
  })

  it('closes the form, and writes nothing, when the installation moves while it is open', async () => {
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource()
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    const edited = editor.open({ key: SETTINGS_KEY })
    await untilSettled()
    const window = windows[0] as FakeWindow

    editor.cancelFor(PROJECT)
    expect(window.closeRequested()).toBe(true)
    expect(await edited).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
    expect(source.spawns).toStrictEqual([])
  })

  it('refuses a second edit of the same project while the first form is open', async () => {
    const { confirmer, windows } = confirmOver()
    const source = settingsEditSource()
    const editor = createSettingsEditor({ ...source.deps, confirmer })
    const first = editor.open({ key: SETTINGS_KEY })
    await untilSettled()

    expect(await editor.open({ key: SETTINGS_KEY })).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_BUSY })
    expect(windows).toHaveLength(1)

    ;(windows[0] as FakeWindow).fire('closed')
    expect(await first).toStrictEqual({ ok: false, sentence: SETTINGS_EDIT_CANCELLED })
  })
})

// ---------------------------------------------------------------------------
// The Manage writes behind the same window (ED3, D3536).
//
// The two writes ride the two-phase seam the settings editor added, and the part
// that is theirs is the **subject pair**: a form of one write is settled only by
// the diff of the same write, in the same installation, under the same window
// id -- and only once its own answer has arrived. The whole of it is driven
// through the real window here, because the seam's own body is what the flows'
// tests treat as a fixture (`askAdd`/`settleAdd` are test doubles everywhere
// else), and the guard is the only thing between a models diff and an image
// form's window.
// ---------------------------------------------------------------------------

/** modelsEntrySubject and imageEntrySubject are the two writes' entry forms as
 * `main/modelsadd.ts` and `main/imageadd.ts` build them: the write's heading, the
 * installation, and the fields the window draws. */
function modelsEntrySubject(): ManageAddEntryView {
  return {
    kind: 'models-add-entry',
    project: PROJECT,
    title: MODELS_ADD_ENTRY_TITLE,
    fields: MODELS_ADD_FIELDS,
  }
}

function imageEntrySubject(): ManageAddEntryView {
  return {
    kind: 'image-add-entry',
    project: PROJECT,
    title: IMAGE_ADD_ENTRY_TITLE,
    fields: IMAGE_ADD_FIELDS,
  }
}

/** modelsAddDiff and imageAddDiff are the two writes' settled subjects, with a
 * test's own values: `settleAdd` reads the kind and the project and nothing else,
 * so a case about the guard needs no document behind them. */
function modelsAddDiff(overrides: Partial<ModelsAddView> = {}): ModelsAddView {
  return {
    kind: 'models-add',
    model: 'deepseek/deepseek-v3',
    route: 'openrouter',
    path: 'fugaro.yaml',
    layer: 'project',
    changed: true,
    claimEntry: 'deepseek/deepseek-v3',
    claimedBy: '',
    allowEntry: '',
    allowPresent: false,
    priceKey: '',
    priceIn: 0.27,
    priceOut: 1.1,
    priceSource: 'catalog',
    steps: [],
    project: PROJECT,
    digest: 'a'.repeat(64),
    argv: [BINARY, 'models', 'add', '--json'],
    widening: true,
    defaultButton: 'cancel',
    tick: MODELS_ADD_TICK_LABEL,
    confirmNeedsTick: true,
    ...overrides,
  }
}

function imageAddDiff(overrides: Partial<ImageAddView> = {}): ImageAddView {
  return {
    kind: 'image-add',
    command: IMAGE_ADD_COMMAND,
    project: PROJECT,
    name: 'runner',
    tags: [],
    description: '',
    entryDefault: false,
    source: 'owner/repo:images/runner/Dockerfile',
    steps: [],
    digest: 'a'.repeat(64),
    argv: [BINARY, 'image', 'add', '--json'],
    defaultButton: 'confirm',
    confirmNeedsTick: false,
    ...overrides,
  }
}

/** manageEntryShownOf and manageDiffShownOf are `subjectOf` for the Manage
 * writes' two phases, asserting the tag on the way: a case that read the form
 * after the submit would be a case about the wrong question. */
async function manageEntryShownOf(
  ipcMain: ReturnType<typeof fakeIpcMain>,
  window: FakeWindow,
): Promise<ManageAddEntryView> {
  const subject = await subjectOf(ipcMain, window)
  expect(['models-add-entry', 'image-add-entry']).toContain(subject.kind)
  return subject as ManageAddEntryView
}

async function manageDiffShownOf(
  ipcMain: ReturnType<typeof fakeIpcMain>,
  window: FakeWindow,
): Promise<ModelsAddView | ImageAddView> {
  const subject = await subjectOf(ipcMain, window)
  expect(['models-add', 'image-add']).toContain(subject.kind)
  return subject as ModelsAddView | ImageAddView
}

describe('the Manage writes behind the same window', () => {
  it('opens on the write’s form, holds its fields for the flow and shows the write’s diff in the same window', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const answers: SettingsEditorAnswer[] = []
    confirmer.askAdd(modelsEntrySubject(), (answer) => answers.push(answer))
    await untilSettled()

    expect(windows).toHaveLength(1)
    const window = windows[0] as FakeWindow
    const form = await manageEntryShownOf(ipcMain, window)
    expect(form).toStrictEqual(modelsEntrySubject())

    // The form takes one answer and no other: a yes would arm the write's argv
    // and a one-value submit is the settings editor's shape, so both are refused
    // on this subject (`phaseTakes`'s entry-kind line).
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes', ticked: true }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_PHASE_REFUSAL })
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: '30' }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_PHASE_REFUSAL })
    expect(answers).toStrictEqual([])

    // The form's OK runs the dry run, so rule 11's delay covers it exactly as it
    // covers a yes: the values are refused until the window has been on screen.
    const values = { id: 'deepseek/deepseek-v3', route: 'openrouter', priceIn: '', priceOut: '' }
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit-fields', values }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_NOT_YET })
    expect(answers).toStrictEqual([])

    ready(window, clock)
    const submitted = ask(ipcMain, confirmChannel('answer'), fromWindow(window), {
      answer: 'submit-fields',
      values,
    })
    await untilSettled()
    // What the flow is handed is the decoded values and which write they are
    // for, and the document is left waiting on the reply its own flow will make.
    expect(answers).toStrictEqual([{ kind: 'submitted-fields', values }])

    // The dry run's diff goes into **that** window, and the reply the document
    // was waiting on is what tells it to read it.
    expect(confirmer.settleAdd(modelsAddConfirmID(PROJECT), modelsAddDiff())).toBe(true)
    expect(await submitted).toStrictEqual({ ok: true, data: { settled: true } })
    expect(windows).toHaveLength(1)
    const shown = await manageDiffShownOf(ipcMain, window)
    expect(shown.kind).toBe('models-add')

    // The second question's own delay, and then the yes the write is armed by:
    // the tick is the models write's own and a yes without it is refused.
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes', ticked: true }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_NOT_YET })
    ready(window, clock)
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes', ticked: true }),
    ).toStrictEqual({ ok: true, data: { answered: true } })
    expect(answers).toStrictEqual([{ kind: 'submitted-fields', values }, { kind: 'confirmed' }])
  })

  it('refuses a diff that is not this form’s write, this window’s id or this installation’s', async () => {
    // The mutation check. `settleAdd`'s guard is three conditions, and a diff
    // that meets all three is the only one the window takes: neuter the
    // state/kind guard or the project's and the mismatched cases below are
    // accepted, which the form-still-standing assertions fail on.
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    confirmer.askAdd(imageEntrySubject(), () => undefined)
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // A form whose OK has not arrived is still the form: nothing to settle, and
    // the window keeps drawing it.
    expect(confirmer.settleAdd(imageAddConfirmID(PROJECT), imageAddDiff())).toBe(false)
    expect((await manageEntryShownOf(ipcMain, window)).kind).toBe('image-add-entry')

    const values = { name: 'runner', dockerfile: 'owner/repo:images/runner/Dockerfile', tags: '', description: '' }
    void ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit-fields', values })
    await untilSettled()

    // A models diff can never settle an image form -- the two are one window
    // with two subjects, and the pair is what tells them apart.
    expect(confirmer.settleAdd(imageAddConfirmID(PROJECT), modelsAddDiff())).toBe(false)
    // Nor can the diff of another installation, or one under another window's id.
    expect(confirmer.settleAdd(imageAddConfirmID(PROJECT), imageAddDiff({ project: OTHER_PROJECT }))).toBe(false)
    expect(confirmer.settleAdd(modelsAddConfirmID(PROJECT), imageAddDiff())).toBe(false)
    expect((await manageEntryShownOf(ipcMain, window)).kind).toBe('image-add-entry')

    // The matching one is taken, and this same window is the diff's now.
    expect(confirmer.settleAdd(imageAddConfirmID(PROJECT), imageAddDiff())).toBe(true)
    expect((await manageDiffShownOf(ipcMain, window)).kind).toBe('image-add')
  })
})

// ---------------------------------------------------------------------------
// The licence editor behind the same window (ED2a, D3549).
//
// The key is the console's one secret, and this describe drives the flow through
// the **real** window because that is where the claim lives: the text arrives
// from the confirmation document's own top frame, the store's `save` is the only
// thing that judges or keeps it -- no IPC argument carries it, and there is no
// reply a renderer could have forged -- and what the store answered is what the
// window is answered with, under the field it was pasted into.
// ---------------------------------------------------------------------------

describe('the licence editor behind the same window', () => {
  it('keeps the key the window’s own top frame pasted, and answers the state it is in', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const store = licenceSaveOver()
    const editor = createLicenceEditor({ project: () => PROJECT, save: store.save, confirmer })
    const opened = editor.open()
    await untilSettled()

    // One window, opened on the key's own question: the view carries the
    // installation and nothing else -- there is no field in it a key could be
    // pre-filled from, because the store is the only holder of one.
    expect(windows).toHaveLength(1)
    const window = windows[0] as FakeWindow
    const view = await licenceShownOf(ipcMain, window)
    expect(view.project).toBe(PROJECT)

    // The paste is a **submit**, so it is one of the answers that moves the edit
    // on and rule 11's delay covers it: nothing reaches the store at the instant
    // the window appeared.
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: LICENCE_KEY }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_NOT_YET })
    expect(store.calls).toStrictEqual([])

    ready(window, clock)
    // What the operator pasted arrives with the whitespace a copy adds around a
    // key: it is trimmed **before** it is measured and saved, and the trimmed
    // text is the one spelling the store, the file and a child ever see.
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), {
        answer: 'submit',
        value: `  ${LICENCE_KEY}\n`,
      }),
    ).toStrictEqual({ ok: true, data: { kept: true, sentence: LICENCE_KEPT_VALID } })
    expect(store.calls).toStrictEqual([[PROJECT, LICENCE_KEY]])
    expect(await opened).toStrictEqual({ ok: true, sentence: LICENCE_KEPT_VALID })

    // The window **stays** on the verdict it drew, which is the licence case's
    // own shape: the decision is given once, and what takes the window away is
    // the Close the document turns its button into -- a no.
    expect(window.closeRequested()).toBe(false)
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: LICENCE_KEY }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_ALREADY_ANSWERED })
    expect(store.calls).toHaveLength(1)
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'no' }),
    ).toStrictEqual({ ok: true, data: { answered: true } })
    expect(window.closeRequested()).toBe(true)
  })

  it('refuses a paste longer than the bound and a paste of nothing, and reaches no store', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const store = licenceSaveOver()
    const editor = createLicenceEditor({ project: () => PROJECT, save: store.save, confirmer })
    const opened = editor.open()
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // **The bound the decode used to hold** (`ipc.ts`, `licence.save`): it moved
    // to this answer path with the key itself, and it is measured on the trimmed
    // text. A key one character past it is refused here and never reaches the
    // verifier -- this console does not put an unbounded paste into a store.
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), {
        answer: 'submit',
        value: 'k'.repeat(MAX_LICENCE_KEY_LENGTH + 1),
      }),
    ).toStrictEqual({
      ok: false,
      reason: `the key is longer than ${String(MAX_LICENCE_KEY_LENGTH)} characters`,
    })
    // A field of spaces is a paste of nothing rather than a key the verifier
    // would refuse: the trim comes first, so the sentence names what happened.
    for (const value of ['   ', null]) {
      expect(
        await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value }),
      ).toStrictEqual({ ok: false, reason: 'paste the key before keeping it' })
    }
    expect(store.calls).toStrictEqual([])
    expect(window.closeRequested()).toBe(false)

    // All three were refusals on the same open field, so the flow is still
    // waiting: the operator closing the window is the cancel and nothing else.
    window.fire('closed')
    expect(await opened).toStrictEqual({ ok: false, sentence: LICENCE_EDITOR_CANCELLED })
  })

  it('answers the verifier’s own sentence for a key the store refuses, and keeps the window on the field', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    // The store's refusal is the verifier's sentence, and the console repeats it
    // rather than writing one of its own: a second grammar here would be a second
    // copy of the format to drift from the first.
    const store = licenceSaveOver(
      { ok: false, reason: LICENCE_UNVERIFIED },
      { ok: true, reply: { state: 'grace', claims: LICENCE_CLAIMS } },
    )
    const editor = createLicenceEditor({ project: () => PROJECT, save: store.save, confirmer })
    const opened = editor.open()
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: LICENCE_KEY }),
    ).toStrictEqual({ ok: false, reason: LICENCE_UNVERIFIED })
    expect(store.calls).toStrictEqual([[PROJECT, LICENCE_KEY]])
    expect(windows).toHaveLength(1)
    expect(window.closeRequested()).toBe(false)

    // The second try is the one that counts, in the same window: a key the store
    // keeps settles the flow on the state the licence is now in.
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'submit', value: LICENCE_KEY }),
    ).toStrictEqual({ ok: true, data: { kept: true, sentence: LICENCE_KEPT_GRACE } })
    expect(await opened).toStrictEqual({ ok: true, sentence: LICENCE_KEPT_GRACE })
    expect(store.calls).toHaveLength(2)
  })

  it('is answered by a submit from the window’s own top frame, and by nothing else', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const store = licenceSaveOver()
    const editor = createLicenceEditor({ project: () => PROJECT, save: store.save, confirmer })
    const opened = editor.open()
    await untilSettled()
    const window = windows[0] as FakeWindow
    ready(window, clock)

    // A `webContents` this module never opened, and a subframe of the one it
    // did: neither reaches the store, whatever it sends.
    const dashboard = fakeContents(CONFIRM_ENTRY_URL)
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: dashboard, senderFrame: dashboard.mainFrame }, {
        answer: 'submit',
        value: LICENCE_KEY,
      }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })
    const subframe = { url: CONFIRM_ENTRY_URL }
    expect(
      await ask(ipcMain, confirmChannel('answer'), { sender: window.webContents, senderFrame: subframe }, {
        answer: 'submit',
        value: LICENCE_KEY,
      }),
    ).toStrictEqual({ ok: false, reason: SENDER_REFUSAL })

    // And a yes is the launch's answer: this window asks one question, and it is
    // not that one. Both are refused by name rather than guessed at.
    expect(
      await ask(ipcMain, confirmChannel('answer'), fromWindow(window), { answer: 'yes' }),
    ).toStrictEqual({ ok: false, reason: CONFIRM_PHASE_REFUSAL })
    expect(store.calls).toStrictEqual([])
    expect(window.closeRequested()).toBe(false)

    window.fire('closed')
    expect(await opened).toStrictEqual({ ok: false, sentence: LICENCE_EDITOR_CANCELLED })
  })

  it('opens one window per installation, and closes it as a cancel when the installation moves', async () => {
    const clock = aClock()
    const { confirmer, ipcMain, windows } = confirmOver({ now: clock.now })
    const store = licenceSaveOver()
    const editor = createLicenceEditor({ project: () => PROJECT, save: store.save, confirmer })
    const first = editor.open()
    await untilSettled()
    const window = windows[0] as FakeWindow

    // Two windows would be two writes of one store, the second built on a key
    // the first has not kept: the second open of the same installation is
    // refused, and no other installation is.
    expect(await editor.open()).toStrictEqual({ ok: false, sentence: LICENCE_EDITOR_BUSY })
    expect(windows).toHaveLength(1)
    expect(() => {
      editor.cancelFor(OTHER_PROJECT)
    }).not.toThrow()
    expect(window.closeRequested()).toBe(false)

    // The window's identity is the project its answers name, which is what the
    // flow closes by: a key must not be kept for an installation the operator
    // has just left.
    expect(licenceConfirmID(PROJECT)).toBe(`licence:${PROJECT}`)
    expect(licenceConfirmID(PROJECT)).not.toBe(RUN_ID)
    confirmer.close(RUN_ID)
    expect(window.closeRequested()).toBe(false)
    editor.cancelFor(PROJECT)
    expect(window.closeRequested()).toBe(true)
    expect(await first).toStrictEqual({ ok: false, sentence: LICENCE_EDITOR_CANCELLED })

    // And the map is the open window's own: the installation is free again, and
    // the second window is a window of its own.
    const second = editor.open()
    await untilSettled()
    expect(windows).toHaveLength(2)
    expect(ipcMain.listeners.has(confirmChannel('answer'))).toBe(true)
    ;(windows[1] as FakeWindow).fire('closed')
    expect(await second).toStrictEqual({ ok: false, sentence: LICENCE_EDITOR_CANCELLED })
  })
})

/** LICENCE_KEY is a key shaped like the ones the verifier takes -- three parts,
 * dot-separated -- built here rather than written out, because a secret-shaped
 * literal in a fixture is what this repository forbids. Nothing in these cases
 * verifies it: whether a key decodes, names an id this build holds and carries a
 * signature over its payload is `licence.ts`'s, and what the door below is about
 * is which text reaches that verifier and what its sentence does in the window. */
const LICENCE_KEY = ['k'.repeat(8), 'm'.repeat(8), 's'.repeat(8)].join('.')

/** LICENCE_CLAIMS is one verified claim set, as the store answers a kept key. */
const LICENCE_CLAIMS = Object.freeze({
  tier: 'team' as const,
  features: Object.freeze([] as string[]),
  seats: 5,
  organisation: 'acme.com',
  issued: NOW - 30 * 24 * 60 * 60 * 1000,
  expires: NOW + 335 * 24 * 60 * 60 * 1000,
})

/** LICENCE_UNVERIFIED is the verifier's own sentence for a key this build does
 * not hold the id of, which is the sentence the window has to repeat. */
const LICENCE_UNVERIFIED = 'this build does not hold the key id the licence names'

/** LICENCE_KEPT_VALID and LICENCE_KEPT_GRACE are the two verdicts this file's
 * cases keep a key into: the console's own words for the state a kept key leaves
 * the installation in (`licenceedit.ts`, `LICENCE_KEPT_WORDS`). */
const LICENCE_KEPT_VALID = 'the key was kept and the licence is valid'
const LICENCE_KEPT_GRACE = 'the key was kept; the licence is in its grace period'

/** licenceSaveOver is the store the editor is driven over: every call kept, and
 * the answers handed back in order -- the last one repeats, which is what lets a
 * case refuse first and keep second. */
function licenceSaveOver(...answers: readonly LicenceSaveResult[]): {
  readonly calls: readonly (readonly [string, string])[]
  readonly save: (project: string, key: string) => LicenceSaveResult
} {
  const calls: (readonly [string, string])[] = []
  const kept: LicenceSaveResult = { ok: true, reply: { state: 'valid', claims: LICENCE_CLAIMS } }
  return {
    calls,
    save(project: string, key: string): LicenceSaveResult {
      calls.push([project, key])
      return answers[Math.min(calls.length - 1, answers.length - 1)] ?? kept
    },
  }
}

/** licenceShownOf is `subjectOf` for the licence editor, asserting the tag on
 * the way: the union is a discriminant, so a case that read another question's
 * half here would be a case about the wrong window. */
async function licenceShownOf(
  ipcMain: ReturnType<typeof fakeIpcMain>,
  window: FakeWindow,
): Promise<LicenceEntryView> {
  const subject = await subjectOf(ipcMain, window)
  expect(subject.kind).toBe('licence-entry')
  if (subject.kind !== 'licence-entry') throw new Error('the window was not asked the licence editor’s question')
  return subject
}

// ---------------------------------------------------------------------------
// The fixtures.
// ---------------------------------------------------------------------------

/** frozenLaunch is a `FrozenLaunch` shaped like the launcher's own, for the
 * `confirmView` cases: no launcher runs there, because the claim is about what
 * the conversion carries rather than about how the object was reached. */
function frozenLaunch(
  overrides: {
    readonly runId?: string
    readonly title?: string | null
    readonly planTask?: string | null
    readonly task?: string
  } = {},
): FrozenLaunch {
  const task = overrides.task ?? TASK
  const argv = Object.freeze([
    BINARY,
    'run',
    '--task-file',
    '-',
    '--json',
    '--run-id',
    overrides.runId ?? RUN_ID,
    '--repo',
    REPOSITORY,
    '--project',
    PROJECT,
  ])
  return Object.freeze({
    runId: overrides.runId ?? RUN_ID,
    project: PROJECT,
    recordedRepository: RECORDED_REPOSITORY,
    repository: REPOSITORY,
    branch: BRANCH,
    title: overrides.title ?? null,
    planTask: overrides.planTask ?? null,
    taskText: task,
    taskBytes: new TextEncoder().encode(task),
    fingerprint: '["record-1","sandbox","/usr/local/bin/fugaro","","",""]',
    argv,
    cwd: '/tmp/fugaro-console-501/cwd',
    env: Object.freeze({ HOME: '/home/person-1' }),
    plan: Object.freeze({
      operation: 'run.launch',
      command: BINARY,
      prefix: Object.freeze([]),
      argv,
      wrapper: null,
      cwd: '/tmp/fugaro-console-501/cwd',
      env: Object.freeze({ HOME: '/home/person-1' }),
      project: PROJECT,
      backoff: Object.freeze({ minMs: 250, maxMs: 5_000 }),
    }),
  }) as FrozenLaunch
}

/** viewFixture is a `ConfirmView` for the cases that are about the window rather
 * than about the conversion. */
/** modelsAddFixture is one models write's window content: the CLI's own plan
 * document as the flow parsed it, beside the two facts main holds (the
 * document's digest and the exact argv). */
function modelsAddFixture(): ModelsAddView {
  const read = modelsAddView({
    dryRun: {
      version: 1,
      layer: 'local',
      path: '/home/ana/.config/fugaro/sandbox.yaml',
      model: 'deepseek/deepseek-v4.1-flash',
      route: 'openrouter',
      changed: true,
      claim: {
        key: 'providers.openrouter.models',
        entry: 'deepseek/deepseek-v4.1-flash',
        claimed_by: '',
      },
      allowed_models: {
        key: 'budget.allowed_models',
        entry: 'deepseek/deepseek-v4.1-flash',
        present: true,
      },
      prices: {
        key: 'model_prices.deepseek/deepseek-v4.1-flash',
        input_per_m: 0.14,
        output_per_m: 0.28,
        source: 'typed',
      },
      steps: [{ name: 'publish', state: 'saved' }],
      refusal: '',
    },
    project: PROJECT,
    digest: 'a'.repeat(64),
    argv: ['fugaro', 'models', 'add', '--no-apply', '--dry-run', '--json'],
  })
  if (!read.ok) throw new Error(read.because)
  return read.view
}

/** imageAddFixture is one image write's window content (MW2, D2903): MD2's plan
 * document as the flow parsed it, beside the two facts main holds -- the
 * document's digest and the exact argv the confirmed write spawns. It carries
 * **no tick**, which is the whole of what this fixture is for here: the write
 * raises no limit, so `confirmNeedsTick` is false and `defaultButton` is
 * `confirm`. */
function imageAddFixture(): ImageAddView {
  const read = imageAddView({
    dryRun: {
      version: 1,
      command: 'image add',
      project: PROJECT,
      entry: {
        name: 'app',
        tags: ['node', 'redis'],
        description: 'the app image',
        default: false,
        source: 'dockerfile acme/app:.fugaro/app.Dockerfile@release-1.0',
      },
      steps: [{ name: 'catalog-build', saved: true }],
    },
    project: PROJECT,
    digest: 'a'.repeat(64),
    argv: ['fugaro', 'image', 'add', '--no-apply', '--project', PROJECT, '--', 'app'],
  })
  if (!read.ok) throw new Error(read.because)
  return read.view
}

function viewFixture(overrides: { readonly runId?: string } = {}): ConfirmView {
  return confirmView(frozenLaunch(overrides))
}

// ---------------------------------------------------------------------------
// The fixtures the settings edit is driven over (rule 12).
// ---------------------------------------------------------------------------

/** SETTINGS_KEY is the one key this file's read document carries a writable row
 * for, and SETTINGS_WRITE_TEXT is what a successful write prints: the CLI's own
 * `wrote <path> (backup at <path>)`, which is the whole of what it prints. */
const SETTINGS_KEY = 'budget.cap_usd'
const SETTINGS_WRITE_TEXT = 'wrote layer.yaml (backup at layer.yaml.bak)'

/** DRY_RUN_REFUSAL and STALE_WRITE_REFUSAL are the CLI's own sentences for the
 * two refusals rule 12 turns on: a dry run the CLI would not classify, and the
 * compare-and-swap of a file that moved between the read and the write (the
 * shape `internal/cli/settings_write.go` prints, over this file's own path). */
const DRY_RUN_REFUSAL = 'budget.cap_usd is not a key this project may write'
const STALE_WRITE_REFUSAL =
  'layer.yaml changed since it was read: nothing was written; read it again and repeat the edit'

/** SETTINGS_PLAN_FAILED and SETTINGS_SPAWN_FAILED are the two errors a source
 * throws rather than answers with: a plan it could not build, and a child it
 * could not start (`runToCompletion` rejects for a spawn that never began, a
 * timeout and a shutdown alike). `sentenceOf` shows an error's own message when
 * it has one, so these are the sentences the screen would draw. */
const SETTINGS_PLAN_FAILED = 'the installation moved while the plan was being built'
const SETTINGS_SPAWN_FAILED = 'the settings write could not be started'

/** DRY_RUN_MEMBER_REFUSAL is the impossible state rule 12 fails closed on: a
 * **zero-exit** dry run document whose `refusal` member is not empty. The CLI
 * prints that member empty in every document it prints, so any text will do --
 * what is asserted is that the text is not read as a classification. */
const DRY_RUN_MEMBER_REFUSAL = 'the layer is managed by the installation'

/** settingsReadDocument is `settings --json`'s document (`settingsDocVersion`,
 * `internal/cli/settings_render.go`): the settings read's own contract, which
 * `decodeRead` reads strictly. */
function settingsReadDocument(rows: readonly unknown[]): Record<string, unknown> {
  return { version: 1, project: PROJECT, settings: rows }
}

/** settingsRow is one row of that document. `writable` is the CLI's own answer
 * to "may this console write this key" (D1102) and `target_layer` is the layer
 * the edit is written to (D1105); both are read by the flow and only the second
 * reaches the window. */
function settingsRow(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    key: SETTINGS_KEY,
    value: '25',
    wins: 'project',
    target_layer: 'project',
    writable: true,
    ...overrides,
  }
}

/** settingsDryRun is `settings set|unset --dry-run --json`'s document: what the
 * window is drawn from, and the classification (`widening`) that decides the
 * window's own shape -- the tick -- rather than a word of the write's argv
 * (D1106, D1109). */
function settingsDryRun(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    version: 1,
    key: SETTINGS_KEY,
    layer: 'project',
    path: 'layer.yaml',
    changed: true,
    widening: false,
    why: '',
    old: '25',
    new: '30',
    refusal: '',
    ...overrides,
  }
}

/** settingsArgv is the exact argv the **shipped** console builds for one phase
 * of one edit: the real table (`argvFor`, `settings.edit`), with the layer and
 * the phase the main process decided. A test that spelled the words out itself
 * could pass while the table emitted a different order. */
function settingsArgv(
  phase: SettingsEditPhase,
  args: ValidatedArguments = { op: 'set', key: SETTINGS_KEY, value: '30' },
  layer = 'project',
  directory: string | undefined = undefined,
): readonly string[] {
  return argvFor(SETTINGS_EDIT_OPERATION, args, {
    target: { project: PROJECT },
    directory,
    settingsEdit: { phase, layer },
  })
}

/** SettingsSpawnCall is one phase the flow asked its source to run. */
interface SettingsSpawnCall {
  readonly phase: SettingsEditPhase
  readonly layer: string
  readonly shown: readonly string[]
}

/** settingsEditSource is the three deps `createSettingsEdit` takes, over
 * documents a case chooses, plus the record of every phase it spawned. Every
 * edit's argv comes from the real `argvFor`, so what these cases assert is what
 * the shipped console builds. */
function settingsEditSource(
  options: {
    readonly read?: () => Promise<{ readonly document: unknown }>
    readonly dryRun?: SettingsEditSpawn | (() => Promise<SettingsEditSpawn>)
    readonly write?: SettingsEditSpawn | (() => Promise<SettingsEditSpawn>)
  } = {},
): { readonly deps: Omit<SettingsEditDeps, 'confirmer'>; readonly spawns: readonly SettingsSpawnCall[] } {
  const spawns: SettingsSpawnCall[] = []
  const answer = (
    chosen: SettingsEditSpawn | (() => Promise<SettingsEditSpawn>) | undefined,
    otherwise: () => SettingsEditSpawn,
  ): Promise<SettingsEditSpawn> =>
    typeof chosen === 'function' ? chosen() : Promise.resolve(chosen ?? otherwise())
  return {
    spawns,
    deps: {
      readSettings:
        options.read ?? ((): Promise<{ readonly document: unknown }> => Promise.resolve({ document: settingsReadDocument([settingsRow()]) })),
      argvForEdit: (args, phase, layer) => Promise.resolve(settingsArgv(phase, args, layer)),
      spawnEdit: (args, phase, layer, shown) => {
        spawns.push({ phase, layer, shown })
        return phase === 'dry-run'
          ? answer(options.dryRun, () => ({ refusal: null, document: settingsDryRun(), text: '' }))
          : answer(options.write, () => ({ refusal: null, document: null, text: SETTINGS_WRITE_TEXT }))
      },
    },
  }
}

/** settingsSubject is the view a settings window is opened with, for the cases
 * that are about the window rather than about the flow: C2's fields, the argv
 * the confirmed edit spawns, and the union's own two members. */
function settingsSubject(overrides: Partial<SettingsConfirmView> = {}): SettingsConfirmView {
  return {
    kind: 'settings',
    project: PROJECT,
    key: SETTINGS_KEY,
    oldValue: '25',
    newValue: '30',
    layer: 'project',
    target: '',
    wins: 'project',
    sentence: '',
    widening: false,
    why: '',
    argv: settingsArgv('narrowing'),
    defaultButton: 'confirm',
    tick: '',
    confirmNeedsTick: false,
    ...overrides,
  }
}

/** subjectOf reads one window's own `fields()`: the subject it was opened with,
 * which is the whole of what it is shown. */
async function subjectOf(ipcMain: ReturnType<typeof fakeIpcMain>, window: FakeWindow): Promise<ConfirmSubject> {
  const reply = (await ask(ipcMain, confirmChannel('fields'), fromWindow(window))) as {
    readonly ok: boolean
    readonly data?: ConfirmSubject
  }
  expect(reply.ok).toBe(true)
  if (reply.data === undefined) throw new Error('the window answered with no subject')
  return reply.data
}

/** settingsShownOf is `subjectOf` for the settings window, asserting the tag on
 * the way: the union is a discriminant, so a case that read the launch's half
 * here would be a case about the wrong question. */
async function settingsShownOf(
  ipcMain: ReturnType<typeof fakeIpcMain>,
  window: FakeWindow,
): Promise<SettingsConfirmView> {
  const subject = await subjectOf(ipcMain, window)
  expect(subject.kind).toBe('settings')
  if (subject.kind !== 'settings') throw new Error('the window was asked the launch’s question')
  return subject
}

/** entryShownOf is `subjectOf` for the entry form: D2902's one modal opens on
 * the form and is settled on the diff, so a case that read the diff here is a
 * case that has already gone through the submit. */
async function entryShownOf(
  ipcMain: ReturnType<typeof fakeIpcMain>,
  window: FakeWindow,
): Promise<SettingsEntryView> {
  const subject = await subjectOf(ipcMain, window)
  expect(subject.kind).toBe('settings-entry')
  if (subject.kind !== 'settings-entry') throw new Error('the window was not asked the entry form’s question')
  return subject
}

// ---------------------------------------------------------------------------
// The fixture the setup window is opened over (SW3a).
// ---------------------------------------------------------------------------

/** SETUP_PLAN_ARGV and SETUP_APPLY_ARGV are the two command lines the window is
 * shown for a first setup, program word included: the same two rows the setup
 * flow spawns (`wizardrun.ts`, which rebuilds AL's allow-list entries and adds
 * no word to them). They are written out here rather than imported from it
 * because a window whose rows were read from the flow that spawns them could not
 * catch the flow showing one command line and running another. */
const SETUP_PLAN_ARGV: readonly string[] = [
  BINARY,
  'setup',
  '--plan-only',
  '--answers-file',
  '-',
  '--events',
  '--json',
]
const SETUP_APPLY_ARGV: readonly string[] = [BINARY, 'setup', '--answers-file', '-', '--events', '--json']

/** setupSubject is one setup window's subject as `setupView` builds it: the five
 * answers main parsed, the digest of the bytes it holds and the two command
 * lines. `bakeRepos` is answered, so the window draws the operator's own word
 * for it rather than the CLI's default. */
function setupSubject(): SetupView {
  return setupView({
    project: PROJECT,
    region: 'europe-west1',
    name: PROJECT,
    rigor: 'pro',
    bakeRepos: true,
    digest: 'a'.repeat(64),
    planArgv: SETUP_PLAN_ARGV,
    applyArgv: SETUP_APPLY_ARGV,
  })
}

/** deferred is a promise a case settles by hand, for the states that exist only
 * while a child is in flight. */
function deferred<T>(): { readonly promise: Promise<T>; readonly resolve: (value: T) => void } {
  let settle: (value: T) => void = () => undefined
  const promise = new Promise<T>((resolve) => {
    settle = resolve
  })
  return { promise, resolve: (value: T): void => settle(value) }
}
