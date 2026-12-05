// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The IPC allow-list, held to its own rules (desktop-console plan Task 1.2;
// design section 5.1 rule 5, section 9.2's mutation-proof form, D14).
//
// Every property in this file is one a mutation can break, and each is its own
// `it` -- `it.each`-style tables built from the real tables in `src/` -- so a
// mutation names the test that caught it instead of failing a crowd:
//
//   - `budget kill` (or any other row of `NEVER_REACHABLE`, or any writer this
//     tree has) added to `CONSOLE_OPERATIONS` fails the test named for that
//     command, *and* makes `assertReachableSurface` throw, *and* fails the
//     snapshot test that says what each command's classification is. This is
//     the plan's red step;
//   - a command in `CONSOLE_OPERATIONS` that the snapshot does not classify as
//     one the design's allow-list admits fails the test named for it;
//   - a mutating command missing from `NEVER_REACHABLE` fails the completeness
//     test named for it, so the never table cannot fall behind the CLI tree;
//   - `--follow`, `--check-github-app`, `--check-bitbucket-token`, `--strict`,
//     `--csv`, `--watch`, `--plain`, `--poll`, `--ascii` or `--no-color` fixed
//     by an operation fails the flag tests; `--url` together with `--json`
//     fails the pairing
//     test; and each of those flags has a test *named for it* that fails when
//     its never-table row is renamed away, so a row cannot be deleted quietly;
//   - an event from any frame but the console's own top frame -- a subframe, a
//     document on another origin, `app://console.evil.test`, a port, `file://`,
//     a frame that has gone away -- is refused, the handler never runs, and the
//     refusal repeats nothing the sender wrote: removing the sender check, or
//     any one of the three things it checks, fails the tests named for them;
//   - a handler's own message that is a megabyte long, or that carries a
//     control character, is bounded and flattened; removing either fails the
//     test named for it, and the test that an ordinary CLI sentence comes
//     through verbatim is what keeps the two from eating the case design
//     section 6.3 asks for. An absolute path is not one of them: the operator's
//     own directories are the remedy a refusal names, so a path stays as written
//     (D3213, ID6), and the renderer's `sanitizeRefusal` is what masks a secret
//     wherever one stands;
//   - removing `assertReachableSurface(CONSOLE_OPERATIONS)` from
//     `registerConsoleHandlers`, or moving it after the channels are registered,
//     fails "checks the surface before it registers anything"; dropping the
//     allowed-flags half of that guard fails the test with a flag the never
//     table does not list (`--mine`); dropping the lapse's half of it -- the rule
//     that the column marking an operation refused after a lapse stays off the
//     rows that spawn no command -- fails the test with a console-owned row in
//     the refused class; dropping the lapse's other half -- the rule that the
//     column naming a refused row's target installation points at a required
//     `installationName` argument of that same row -- fails the tests that point
//     it at an argument the row does not carry, at a free-text one, and at an
//     optional one; and a payload wider than `MAX_PAYLOAD_WIDTH` fails the
//     width test;
//   - a preload method that is not on `CONSOLE_OPERATIONS`, or an operation
//     with no method, fails the two-way surface test; a method that lands on a
//     channel other than `channelForOperation(name)` fails the routing test;
//   - a schema that accepts an extra key, a prototype-pollution key, a
//     non-plain object, a path, a command, a flag name, a control character, an
//     invisible format character, an unpaired surrogate, an oversize string, a
//     wrong type or a URL that is not the validated external link fails the
//     table entry that names it; a kind shared between two commands whose flags
//     are not one grammar fails the per-command window table, row by row, and
//     the test that each command carries its own window kind -- the two
//     `--since` flags are two grammars (`reportRange`, `parseSince`), and one
//     shared kind was wrong in both directions at once; a schema that refuses
//     *everything* fails the
//     well-formed table, which is what keeps the refusal tables meaningful;
//   - an unfrozen bridge, a bridge without the table's version, a `length > 1`
//     method, or an `invoke`/`send`/`on` property fails the surface-shape tests;
//   - a `src/` file that gains a second `invoke`, a computed `require`, an
//     `eval`, a `child_process`, or a value import in the preload fails the
//     source scans at the bottom.
//
// Nothing here loads Electron, for the reason `window.test.ts` gives: this
// module's runtime is injected (`ipcMain` to the registrar, `ipcRenderer` to the
// bridge), and in the preload Electron is reached only from a guarded block that
// a Node environment never enters. The fakes are the whole of the substitution.
//
// The CLI side of the tables below was read off the cobra definitions on
// 2026-10-16 (`grep -rn 'Use:' internal/cli/*.go`), not from a design paragraph:
// the snapshot is this test's record of what main's tree actually has, and the
// never table's `where` column records where each entry was read.

import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

import { SETUP_BUDGET_MAX, SETUP_BUDGET_MIN } from '../../src/shared/new-ops'

import {
  ALLOWED_OPERATION_FLAGS,
  COMPATIBILITY_UNREADABLE,
  CONSOLE_OPERATIONS,
  CONSOLE_OPERATION_NAMES,
  IPC_CHANNEL_PREFIX,
  IPC_VERSION,
  MAX_ARGUMENT_KEYS,
  MAX_INSTALLATION_CHECKOUT_LENGTH,
  MAX_INSTALLATION_NAME_LENGTH,
  MAX_PAYLOAD_WIDTH,
  MAX_REPLY_REASON_LENGTH,
  MAX_REPOSITORY_LENGTH,
  MAX_SETUP_ANSWER_LENGTH,
  MAX_URL_LENGTH,
  NEVER_REACHABLE,
  NO_ACTIVE_INSTALLATION,
  REDUCED_REFUSAL,
  REDUCED_VIEW_OPERATIONS,
  RUNS_LIST_MAX_LIMIT,
  RUNS_STREAM_SINCE_WINDOWS,
  SENDER_REFUSAL,
  assertReachableSurface,
  channelForOperation,
  isConsoleSender,
  isConsoleSenderUrl,
  isSenderOnDocument,
  isNeverReachable,
  operationFor,
  readStoredCompatibility,
  reducedModeHandlers,
  registerConsoleHandlers,
  startupCompatibility,
  validateArguments,
} from '../../src/main/ipc'
import type {
  ConsoleEventLike,
  ConsoleHandler,
  ConsoleHandlers,
  ConsoleOperation,
  ConsoleReply,
  OperationName,
} from '../../src/main/ipc'
import {
  INSTALLATION_OPERATIONS,
  MAX_INSTALLATION_PATH_LENGTH,
  MAX_INSTALLATION_PROJECT_LENGTH,
  validateInstallationArguments,
} from '../../src/main/installations'
import { APP_ENTRY_URL } from '../../src/main/protocol'
import { MAX_ARGUMENT_LENGTH, SPAWN_KIND_FOR, SPAWN_COMMANDS, argvFor, isSafeArgumentValue } from '../../src/main/spawn'
import {
  BRIDGE_VERSION,
  CONSOLE_BRIDGE_KEY,
  EXPOSED_OPERATIONS,
  createConsoleBridge,
  exposeConsoleBridge,
  hasRendererContext,
} from '../../src/preload/index'
import type {
  ConsoleBridge,
  ExposedMethod,
  ExposedName,
  RendererLike,
} from '../../src/preload/index'
import { RENDERER_UNREADABLE, compatibilityFrom } from '../../src/renderer/app'
import {
  REDUCED_VIEWS,
  classifyCliVersion,
  hidesView,
  unreadableCompatibility,
} from '../../src/shared/version'
import type { CliCompatibility } from '../../src/shared/version'

const SOURCE_ROOT = fileURLToPath(new URL('../../src', import.meta.url))

/**
 * codeOnly is the source of a file with its comments removed. Every scan below
 * is about what the code *does*, and a scan that matched prose would fail on a
 * comment that explains the very rule it is checking -- this file's modules
 * discuss `invoke`, `require` and Electron at length on purpose. Block comments
 * come out first, then `//` lines; the sources scanned are small, and none of
 * them holds a string literal with `//` in it.
 */
function codeOnly(relative: string): string {
  return readFileSync(join(SOURCE_ROOT, relative), 'utf8')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/^\s*\/\/.*$/gm, '')
}

/**
 * sourceFiles is every `.ts` file under `console/src/`, as `path` (relative to
 * `src/`, POSIX-separated) and comment-stripped `source`. The scans at the
 * bottom of this file used to take a hand-written list of five names while
 * claiming to cover "anywhere in src/": a sixth file, or a new directory, was
 * silently outside the scan. This is the whole tree, so the claim and the check
 * are the same thing. `test/unit/configread.test.ts` walks the same tree for
 * rule 7's third prohibition.
 */
function sourceFiles(): readonly { readonly path: string; readonly source: string }[] {
  const walk = (directory: string, prefix: string): { path: string; source: string }[] => {
    const found: { path: string; source: string }[] = []
    for (const entry of readdirSync(directory, { withFileTypes: true })) {
      const relative = prefix === '' ? entry.name : `${prefix}/${entry.name}`
      if (entry.isDirectory()) found.push(...walk(join(directory, entry.name), relative))
      else if (entry.name.endsWith('.ts')) found.push({ path: relative, source: codeOnly(relative) })
    }
    return found
  }
  return walk(SOURCE_ROOT, '')
}

/**
 * dynamicCodeOffences returns, for every file, the reasons the scan refuses it:
 * a `require` with a computed specifier, an `eval`, a `new Function`, or a child
 * process outside `main/spawn.ts`. It is a function over a list rather than a
 * loop in the test so that the test below can hand it the mutation directly, the
 * way `test/unit/configread.test.ts` holds its own planted file.
 */
export function dynamicCodeOffences(
  files: readonly { readonly path: string; readonly source: string }[],
): readonly string[] {
  const found: string[] = []
  for (const file of files) {
    if (/require\(\s*[^'"]/.test(file.source)) found.push(`${file.path}: a computed require`)
    if (/\beval\(/.test(file.source)) found.push(`${file.path}: eval`)
    if (/new Function\(/.test(file.source)) found.push(`${file.path}: new Function`)
    if (file.path !== 'main/spawn.ts' && file.source.includes('child_process')) {
      found.push(`${file.path}: a child process`)
    }
  }
  return found
}

/** recordingIpcMain is Electron's `ipcMain`, as far as this task uses it: a
 * registry of the channels that were handled, so a test can read back which
 * channels exist and deliver a message to one. The listener's event is typed,
 * because the surface's own type says it is: a fake that took `unknown` would
 * let a registration ignore the event and still typecheck. */
function recordingIpcMain() {
  const listeners = new Map<string, (event: ConsoleEventLike, ...args: unknown[]) => unknown>()
  const channels: string[] = []
  return {
    channels,
    listeners,
    handle(channel: string, listener: (event: ConsoleEventLike, ...args: unknown[]) => unknown): void {
      channels.push(channel)
      listeners.set(channel, listener)
    },
  }
}

/**
 * consoleEvent is an IPC message as the console's own window produces one: the
 * sending frame *is* the webContents' main frame, and its URL is the bundled
 * document's own `APP_ENTRY_URL` -- imported from `src/main/protocol.ts` rather
 * than spelled here, so a test cannot pass while the origin the gate checks and
 * the origin the console serves have drifted apart.
 *
 * Every forged event below starts from this one and changes exactly the field it
 * is about, which is what makes each of those tests a test of one check.
 */
function consoleEvent(): ConsoleEventLike {
  const frame = { url: APP_ENTRY_URL }
  return { senderFrame: frame, sender: { mainFrame: frame } }
}

/** fakeRenderer is Electron's `ipcRenderer`, as far as the preload uses it: one
 * `invoke`, which records the channel and the argument object it was given. */
function fakeRenderer(
  respond: (channel: string, args: unknown) => unknown = () => ({ ok: true, data: null }),
): RendererLike & { readonly calls: readonly { readonly channel: string; readonly args: unknown }[] } {
  const calls: { channel: string; args: unknown }[] = []
  return {
    calls,
    async invoke(channel: string, ...args: unknown[]): Promise<unknown> {
      calls.push({ channel, args: args[0] })
      return respond(channel, args[0])
    },
  }
}

/** stubHandlers is the whole surface's handlers, each answering an empty
 * document, so a test of the *plumbing* does not have to write fifteen. */
function stubHandlers(overrides: Record<string, ConsoleHandler> = {}): ConsoleHandlers {
  const handlers: Record<string, ConsoleHandler> = {}
  for (const operation of CONSOLE_OPERATIONS) handlers[operation.name] = () => ({})
  return { ...handlers, ...overrides } as ConsoleHandlers
}

/** flagsOf widens an operation's flags to a plain list of strings: the table's
 * literal types admit only the flags that entry actually fixes, and a test that
 * asks "does this operation fix --follow" is asking about a flag it does not
 * have. */
function flagsOf(operation: ConsoleOperation): readonly string[] {
  return operation.flags
}

/**
 * wiredConsole is the console end to end as far as Task 1.2 builds it: the
 * registrar puts the listeners on a fake `ipcMain`, the bridge is built over a
 * fake `ipcRenderer` that delivers each `invoke` to the listener for that
 * channel, and what a test holds is what a renderer would actually get. It is
 * what makes the "no channel from the renderer" claim testable rather than
 * argued: the only way to a channel in here is through a method of the bridge.
 */
function wiredConsole(overrides: Record<string, ConsoleHandler> = {}) {
  const ipcMain = recordingIpcMain()
  const handlers = stubHandlers(overrides)
  registerConsoleHandlers(ipcMain, handlers)
  const calls: { channel: string; args: unknown }[] = []
  const renderer: RendererLike = {
    async invoke(channel: string, ...args: unknown[]): Promise<unknown> {
      calls.push({ channel, args: args[0] })
      const listener = ipcMain.listeners.get(channel)
      if (listener === undefined) throw new Error(`nothing handles ${channel}`)
      return listener(consoleEvent(), args[0])
    },
  }
  return { bridge: createConsoleBridge(renderer), calls, handlers, ipcMain }
}

/** asCallable widens a bridge method to a function of anything, so a test can
 * hand the preload something a renderer would have to try hard to hand it. */
function asCallable(method: unknown): (args?: unknown) => Promise<ConsoleReply> {
  return method as (args?: unknown) => Promise<ConsoleReply>
}

// ---------------------------------------------------------------------------
// The surface the preload exposes
// ---------------------------------------------------------------------------

/**
 * assertClosedSurface is never called, and it is not a test: it is the
 * compile-time half of rule 5's closed surface, and the thing that checks it is
 * `npm run typecheck` (or the `tsc --noEmit` the review round runs), not vitest.
 *
 * The runtime tests below pin the fifteen names and the fifteen methods against
 * `CONSOLE_OPERATIONS`, and that is exactly why the defect this function guards
 * was silent: the object is built from the table, so no *extra* method can
 * exist at runtime, and a *misspelled* one is not a runtime question at all --
 * it is a line of a screen's code that the compiler is supposed to refuse.
 *
 * Every `@ts-expect-error` below is an error only while `EXPOSED_OPERATIONS`'s
 * literals survive into `ExposedName`, `ExposedMethod` and `ConsoleBridge`. Give
 * the table a type annotation and they all widen to `string`, each directive
 * becomes unused, and `tsc` fails with "Unused '@ts-expect-error' directive" --
 * a red `npm run typecheck` rather than a green test, which is the correct
 * place for a claim about types.
 */
function assertClosedSurface(bridge: ConsoleBridge, method: ExposedMethod): void {
  // The positive half, first: a real method, called the way a screen calls it,
  // answering the one shape every method answers.
  const reply: Promise<ConsoleReply> = bridge.listRuns({ repo: 'acme/app' })
  void reply

  // A misspelling is a compile error and not an `undefined` call inside a
  // screen's render, which is what an index signature would have made it.
  // @ts-expect-error `showBudgte` is not one of the fifteen method names
  void bridge.showBudgte
  // @ts-expect-error there is no generic `invoke`: no method takes a channel
  void bridge.invoke
  // @ts-expect-error and no `send`, `on`, `emit` or `channel` either
  void bridge.send

  // The two unions are unions, in both halves of the table.
  // @ts-expect-error `runs.listt` is not one of the fifteen operation names
  const notAName: ExposedName = 'runs.listt'
  // @ts-expect-error `showBudgte` is not one of the fifteen method names
  const notAMethod: ExposedMethod = 'showBudgte'
  void notAName
  void notAMethod

  // `operations` carries those names, so asking about anything else is refused
  // -- and a screen can switch on one exhaustively, which is what the list is
  // for.
  // @ts-expect-error `run.list` is not a name the list could hold
  void bridge.operations.includes('run.list')

  // And the method names are literals, so a screen can switch on one.
  switch (method) {
    case 'subscribeLive':
      break
    // @ts-expect-error `subscribeLiv` is not one of the fifteen method names
    case 'subscribeLiv':
      break
  }
}

describe('the frozen surface the preload exposes', () => {
  it('declares the table with literal types, so the unions under it are not `string`', () => {
    const source = codeOnly('preload/index.ts')
    const start = source.indexOf('export const EXPOSED_OPERATIONS')
    const end = source.indexOf('export type ExposedName')
    expect(start).toBeGreaterThan(-1)
    expect(end).toBeGreaterThan(start)
    const declaration = source.slice(start, end)
    // The rows must be `as const`, and the declaration must carry no type
    // annotation: an annotation replaces the literals with itself, which is the
    // one edit that makes `ExposedName`, `ExposedMethod` and the bridge's mapped
    // type all `string` at once. The compiler is what checks the consequence
    // (`assertClosedSurface` above); this is the scan that says so out loud in
    // the suite a reader actually runs.
    expect(declaration).toContain('as const')
    expect(declaration.split('\n')[0]).not.toContain(':')
    // `satisfies` is the second half and is not decoration either: measured on
    // 2026-10-16, a row with a third element (`['live.watch', 'subscribeLive',
    // 'extra']`) typechecks clean with the clause removed, because `[number][0]`
    // and `[number][1]` are still the literals a screen wants -- the extra
    // element is simply never looked at.
    expect(declaration).toContain('satisfies')
  })

  it('exposes one method per operation of the table, and no other method', () => {
    const bridge = createConsoleBridge(fakeRenderer())
    const methods = Object.entries(bridge)
      .filter(([, value]) => typeof value === 'function')
      .map(([key]) => key)
      .sort()
    expect(methods).toEqual(CONSOLE_OPERATIONS.map((operation) => operation.method).sort())
    expect(methods).toHaveLength(CONSOLE_OPERATIONS.length)
  })

  it('exposes the operation names, so a screen can see what it is talking to', () => {
    const bridge = createConsoleBridge(fakeRenderer())
    expect([...bridge.operations].sort()).toEqual([...CONSOLE_OPERATION_NAMES].sort())
    expect(bridge.operations).toHaveLength(CONSOLE_OPERATIONS.length)
  })

  it('names no operation twice, in either file', () => {
    const names = CONSOLE_OPERATIONS.map((operation) => operation.name)
    const methods = CONSOLE_OPERATIONS.map((operation) => operation.method)
    expect(new Set(names).size).toBe(names.length)
    expect(new Set(methods).size).toBe(methods.length)
    expect(new Set(EXPOSED_OPERATIONS.map(([name]) => name)).size).toBe(EXPOSED_OPERATIONS.length)
    expect(new Set(EXPOSED_OPERATIONS.map(([, method]) => method)).size).toBe(
      EXPOSED_OPERATIONS.length,
    )
  })

  it('is frozen, and so is the list of names inside it', () => {
    const bridge = createConsoleBridge(fakeRenderer())
    expect(Object.isFrozen(bridge)).toBe(true)
    expect(Object.isFrozen(bridge.operations)).toBe(true)
    expect(() => {
      Object.assign(bridge, { subscribeLive: null })
    }).toThrow(TypeError)
  })

  it('carries the table version, and the two files agree on it', () => {
    expect(BRIDGE_VERSION).toBe(IPC_VERSION)
    expect(createConsoleBridge(fakeRenderer()).version).toBe(IPC_VERSION)
  })

  it('has no generic invoke, no send, no on, and no channel-taking method', () => {
    const bridge = createConsoleBridge(fakeRenderer())
    for (const forbidden of [
      'invoke',
      'send',
      'sendSync',
      'on',
      'once',
      'off',
      'emit',
      'postMessage',
      'require',
      'channel',
    ]) {
      expect(forbidden in bridge, `${forbidden} must not be exposed`).toBe(false)
    }
    for (const [method, value] of Object.entries(bridge)) {
      if (typeof value !== 'function') continue
      expect(value.length, `${method} must take at most one argument (the operation's)`).toBeLessThanOrEqual(1)
    }
  })

  it('puts exactly one key on the renderer world, and it is the frozen bridge', () => {
    const exposed: { key: string; api: unknown }[] = []
    const contextBridge = {
      exposeInMainWorld(key: string, api: unknown): void {
        exposed.push({ key, api })
      },
    }
    const renderer = fakeRenderer()
    exposeConsoleBridge(contextBridge, renderer)
    expect(exposed.map((entry) => entry.key)).toEqual([CONSOLE_BRIDGE_KEY])
    const api = exposed[0]?.api
    expect(Object.isFrozen(api)).toBe(true)
    expect(Object.keys(api as object).sort()).toEqual(
      ['operations', 'version', ...CONSOLE_OPERATIONS.map((operation) => operation.method)].sort(),
    )
    // Nothing was invoked by exposing it: the surface is inert until a screen
    // calls a method.
    expect(renderer.calls).toHaveLength(0)
  })

  it('routes every method to its own operation channel, and to nothing else', async () => {
    const renderer = fakeRenderer()
    const bridge = createConsoleBridge(renderer)
    for (const [method, value] of Object.entries(bridge)) {
      if (typeof value !== 'function') continue
      await asCallable(value)({})
      const call = renderer.calls.at(-1)
      const operation = CONSOLE_OPERATIONS.find((candidate) => candidate.method === method)
      expect(operation, `${method} is not an operation's method`).toBeDefined()
      if (operation === undefined) continue
      expect(call?.channel).toBe(channelForOperation(operation.name))
      expect(call?.channel.startsWith(IPC_CHANNEL_PREFIX)).toBe(true)
    }
    expect(renderer.calls).toHaveLength(CONSOLE_OPERATIONS.length)
  })

  it('forwards the arguments object untouched, and answers the reply it was given', async () => {
    const document = { runs: [{ run_id: '20261016-121029-4a1b' }] }
    const renderer = fakeRenderer(() => ({ ok: true, data: document }))
    const bridge = createConsoleBridge(renderer)
    const args = { repo: 'acme/app' }
    const reply = await asCallable(bridge.subscribeLive)(args)
    expect(renderer.calls.at(-1)?.args).toBe(args)
    expect(reply).toEqual({ ok: true, data: document })
    expect(reply.ok && reply.data).toBe(document)
  })

  it('answers a refusal, never a rejection, when the channel is gone', async () => {
    const bridge = createConsoleBridge({
      async invoke(): Promise<unknown> {
        throw new Error('the window is closing')
      },
    })
    const reply = await asCallable(bridge.subscribeLive)({})
    expect(reply.ok).toBe(false)
    expect(reply.ok === false && reply.reason.length > 0).toBe(true)
  })

  it('refuses a reply that is not a console reply', async () => {
    for (const nonsense of [undefined, null, 42, 'ok', [], { data: 1 }, { ok: 'yes' }]) {
      const bridge = createConsoleBridge(fakeRenderer(() => nonsense))
      const reply = await asCallable(bridge.subscribeLive)({})
      expect(reply.ok, `${JSON.stringify(nonsense) ?? 'undefined'} is not a reply`).toBe(false)
    }
  })

  it('cannot be handed a channel: a string where the arguments object goes is refused by main', async () => {
    const { bridge, calls } = wiredConsole()
    const reply = await asCallable(bridge.subscribeLive)(channelForOperation('live.watch'))
    expect(reply.ok).toBe(false)
    expect(calls.map((call) => call.channel)).toEqual([channelForOperation('live.watch')])
  })

  it('is inert outside a renderer: nothing is exposed and Electron is never touched', () => {
    expect(hasRendererContext(globalThis)).toBe(false)
    expect(hasRendererContext({ window: {}, document: {} })).toBe(true)
    expect(hasRendererContext({ window: {} })).toBe(false)
    expect((globalThis as { fugaro?: unknown }).fugaro).toBeUndefined()
  })
})

// ---------------------------------------------------------------------------
// The allow-list's read-only invariant, against the CLI tree this console drives
// ---------------------------------------------------------------------------

/**
 * CliCommandClass is this test's reading of one command of `internal/cli`:
 *
 *   - `allowed` -- design section 5.1 rule 6's exact-argv allow-list admits it,
 *     which is why an operation may drive it;
 *   - `mutating` -- it writes something: cloud state, the checkout, the
 *     operator's machine. `NEVER_REACHABLE` must name it;
 *   - `secret` -- it handles a credential or a secret value. It need not mutate
 *     anything and the console still must never reach it;
 *   - `retired` -- the tree still defines it, and it does nothing: the old
 *     first-run `init` is a hidden tombstone that applies nothing and exits 1,
 *     naming `fugaro setup` and `fugaro update`. It must be on
 *     `NEVER_REACHABLE` like a writer
 *     -- a verb that refuses every argv is not a read the console could make --
 *     but calling it a write would be a lie about the tree, which is the same
 *     drift the never table exists to catch;
 *   - `unused` -- read-only, and no screen of the console consumes it. It is
 *     simply not on the allow-list, and nothing may drive it.
 */
type CliCommandClass = 'allowed' | 'mutating' | 'secret' | 'retired' | 'unused'

interface CliCommand {
  readonly command: string
  readonly kind: CliCommandClass
  readonly where: string
}

/**
 * CLI_COMMANDS is every leaf command `internal/cli` had on 2026-10-16
 * (`grep -rn 'Use:' internal/cli/*.go`, parents excluded), classified. Its three
 * converge rows were re-read on 2026-10-21, after task W1.2 of
 * `docs/setup-wizard/implementation-plan.md` split the old first-run `init` into
 * `fugaro setup` and `fugaro update` and left it a hidden tombstone. One row has
 * left it since: U4 of `docs/plugin-user-scope/implementation-plan.md` removed
 * `upgrade` with no tombstone (D950), so there is no verb of that name left to
 * classify -- and a table that kept classifying one would be the drift this list
 * and the never table exist to catch. It is the other half of the allow-list's
 * invariant: nothing off this list may be driven
 * (there is no command the console could drive that is not here), and nothing on
 * it that is not `allowed` may be driven either. Keeping the list complete is
 * what makes "the console is read-only" a fact about the surface rather than a
 * claim about the argvs we happened to think of.
 */
const CLI_COMMANDS: readonly CliCommand[] = [
  // The thirteen dashboard commands the design's allow-list admits (fourteen
  // argv: `logs` twice, and console L5b's `runs stats`), and the one document
  // each draws. The picker's own read
  // (`config list --json`) is deliberately not here: it is not a dashboard
  // operation, and it arrived on 2026-10-18, after this snapshot's date.
  { command: 'watch', kind: 'allowed', where: 'internal/cli/watch.go:134' },
  { command: 'budget show', kind: 'allowed', where: 'internal/cli/budget.go:214' },
  { command: 'report', kind: 'allowed', where: 'ee/report/cli/report.go:70' },
  { command: 'runs ls', kind: 'allowed', where: 'internal/cli/runs.go:87' },
  { command: 'runs stats', kind: 'allowed', where: 'internal/cli/runs_stats.go:110' },
  // Console 0.119.0's jobs-free totals read (B4's console half): the window's
  // runs counted by repository and by state, and what they spent, from the
  // budget database and the spend history alone. `allowed` because the surface
  // drives it, in one argv -- `runs summary --json`, with at most one
  // `--since=<window>` word -- and it is the one command here whose child reads
  // neither a run object nor a listing, which is why it is on this list at all
  // rather than being a `runs ls` the console re-counts.
  { command: 'runs summary', kind: 'allowed', where: 'internal/cli/runs_summary.go:137' },
  // Plan GV2.1: the graph screen's read, and the one command of this list whose
  // subject is the *checkout* rather than the project -- it walks the graph
  // artifacts under the checkout's own `docs/`, so its cwd is part of the
  // question (`internal/cli/plan_status.go:58`).
  { command: 'plan status', kind: 'allowed', where: 'internal/cli/plan_status.go:58' },
  { command: 'diagnose', kind: 'allowed', where: 'internal/cli/diagnose.go:87' },
  { command: 'logs', kind: 'allowed', where: 'internal/cli/logs.go:45' },
  { command: 'secrets ls', kind: 'allowed', where: 'internal/cli/secrets.go:536' },
  { command: 'accounts ls', kind: 'allowed', where: 'internal/cli/accounts.go:70' },
  { command: 'version', kind: 'allowed', where: 'internal/cli/root.go:84' },
  { command: 'doctor', kind: 'allowed', where: 'internal/cli/doctor.go:159' },
  // The managed screens' plan's CM3 and CM4: the Project tab's two managed
  // reads, both `allowed` because the surface drives them and both with no
  // argument at all -- `managed status --json` (the marks and the newest audit
  // record's bounded subset) and `project policy show --json` (the published
  // policy node, and the command that omits the installation's caps where
  // `project show` carries them, F18). Neither is a writer: the first reads the
  // caller's own database node, and the second reads the project's own node and
  // writes neither it nor the state file.
  { command: 'managed status', kind: 'allowed', where: 'internal/cli/managed_status.go:174' },
  { command: 'project policy show', kind: 'allowed', where: 'internal/cli/project_cmd.go:2489' },
  // The project's enrolled repositories (the repos-management plan's RE5,
  // D2413): `fugaro project repos ls --json` (what the project admits and what
  // each repository runs) and `fugaro project repos status --json` (one row per
  // fact that decides whether a run of a repository can start, each failure
  // naming its fix). Both are `allowed` because the surface drives them, and
  // both are the group's whole reach: `add` and `rm` are on `NEVER_REACHABLE`
  // below, so the two rows here are what keeps a write off the console's
  // surface for this group.
  { command: 'project repos ls', kind: 'allowed', where: 'internal/cli/project_enroll.go:111' },
  { command: 'project repos status', kind: 'allowed', where: 'internal/cli/project_status.go:164' },
  // Console 0.119.0's read-only models panel (the owner's ruling of
  // 2026-11-02): the selected project's routes, the models a run can name and
  // each repository's pins, from the project's own configuration and the price
  // catalog -- `fugaro models ls --json`, which the CLI's own comment says
  // reaches no bucket, no database and no host. `allowed` because the surface
  // drives it; its one row of argv is the command and `--json`, with no
  // argument of any kind (cobra's `NoArgs`).
  { command: 'models ls', kind: 'allowed', where: 'internal/cli/models_ls.go:47' },
  // The image catalog (the console improvements plan's MO-C, AL; the write
  // below is MW2, D2903): what this project's image catalog names, each entry's
  // tags, default, build source and last recorded digest -- `fugaro image ls
  // --json`. `allowed` because the surface drives it, and it is the `image`
  // group's only *read*: the group's other catalog writers (`image rm` and
  // `image promote` below) and `image build`, `image gate`, `image record`,
  // `image refresh` and the credential helper are all on `NEVER_REACHABLE`,
  // each as a command and, for the writers, as a word of `image` too. **`image
  // add` is the one of them the surface reaches**, and only the way `models
  // add` is: its command row stays and excepts `image.add.plan` and `image.add`
  // by name, so the console's two argvs are driven and every other argv of it
  // is refused -- which is why the row below keeps its `mutating` class. It
  // takes no argument (cobra's `NoArgs`) and its `--shared` is not a word this
  // surface fixes.
  { command: 'image ls', kind: 'allowed', where: 'internal/cli/image_catalog.go:65' },
  // The recipes (the console improvements plan's RB4/RS2, AL): the recipes this
  // project may run, with what each is for and what it needs -- `fugaro recipes
  // ls --json`. **It was `unused` until AL and is `allowed` now**, and the
  // change is the whole of the row: the console grew the screen that reads it.
  // The group's other two words stay on `NEVER_REACHABLE` below, as commands
  // and as words of `recipes`: `recipes publish` is a write and `recipes
  // validate` takes a free `FILE` positional, so this is the group's whole
  // reach. It takes no argument.
  { command: 'recipes ls', kind: 'allowed', where: 'internal/cli/recipes.go:257' },
  // **The rest of the models group, classified by what each word does.** The
  // three writers edit a configuration a reviewer signed off on -- the project
  // config's routes and allowed models, or one repository's `agent.models`
  // -- and the fourth is a read the surface does not carry: `search` takes a
  // **positional** `<text>`, the caller-filled word this surface has nowhere
  // to put. Each of the four is on `NEVER_REACHABLE` below, both as a command
  // and as a word of `models`, so no argv but `models ls --json` is reachable.
  { command: 'models add', kind: 'mutating', where: 'internal/cli/models_add.go:27' },
  { command: 'models rm', kind: 'mutating', where: 'internal/cli/models_rm.go:20' },
  { command: 'models use', kind: 'mutating', where: 'internal/cli/models_use.go:24' },
  { command: 'models search', kind: 'unused', where: 'internal/cli/models_search.go:21' },
  // The settings group's read (the settings-edit plan's C1, D1102): the
  // project's registry rows, what decides each one and which of them the
  // generic path may write -- `fugaro settings --json`, whose two project flags
  // (`--project`, `--config`) are main-process state rather than arguments
  // (`src/main/spawn.ts`'s `takesProject`). It is `allowed` and it takes no
  // argument: the command's own shape is `settings [KEY|GLOB ...]`, so its
  // positional word is exactly what this surface must not be able to fill, and
  // `src/main/spawn.ts` declares no argument for the row.
  //
  // **The group's writers are not here, and that is deliberate** (D1114): `set`
  // and `unset` are the settings write's own two subcommands (`settings.edit`,
  // `src/main/ipc.ts`), and `get` is a read this screen does not need, so the
  // group's other words stay off the surface. **Unlike `models`, no settings
  // word is on the never table below**, and none moved when the write landed
  // (D1114) -- which is why this row is `allowed` and not `mutating`: a
  // `mutating` row would name a command this surface's never list does not
  // refuse.
  { command: 'settings', kind: 'allowed', where: 'internal/cli/settings.go:64' },
  // **The roles group, classified by what each of its six words does** (RS5
  // and RS7, the roles-and-scopes plan). `user ls` is the one the surface
  // drives: the installation's grants as `fugaro user ls --json` prints them,
  // which is the Members view. The other five each change who may do what --
  // `grant` and `revoke` write the installation's grants node, `add` and `rm`
  // rewrite this machine's own copy of the two IAM lists (F42), and `offboard`
  // drops every roster grant naming the member and has the intake delete the
  // secrets they stored (DS2.4, D1935) -- so all five are `mutating` and all
  // five are on `NEVER_REACHABLE` below, both as a command and as a word of
  // `user`. The group is deliberate and not incidental: a command path that
  // reads its own subcommand from the renderer is the shape section 3.4 rule 2
  // refuses.
  { command: 'user ls', kind: 'allowed', where: 'internal/cli/user_ls.go:135' },
  { command: 'user grant', kind: 'mutating', where: 'internal/cli/user_grant.go:101' },
  { command: 'user revoke', kind: 'mutating', where: 'internal/cli/user_grant.go:101' },
  { command: 'user add', kind: 'mutating', where: 'internal/cli/user.go:129' },
  { command: 'user rm', kind: 'mutating', where: 'internal/cli/user.go:134' },
  { command: 'user offboard', kind: 'mutating', where: 'internal/cli/offboard.go:106' },
  // **The console's one write** (design §5.1 rule 11, D22). `run` was the
  // first writer in this list and the one no argv could drive; since V2.5.1a it
  // is a command the allow-list admits, in exactly one argv, so it is `allowed`
  // and the test below reads that argv back rather than asserting it is
  // unreachable.
  { command: 'run', kind: 'allowed', where: 'internal/cli/run.go:134' },
  { command: 'cancel', kind: 'mutating', where: 'internal/cli/cancel.go:72' },
  // **The converge is two doors since W1.2 and now the first-run wizard's too**
  // (`fugaro setup` is the first run and creates; `fugaro update` re-converges
  // and creates nothing) and both apply Terraform, so both stay writers; the
  // word they replaced is a tombstone. **`setup` is the one mutating command the
  // allow-list reaches at all** (the console improvements plan, AL and D2904):
  // its command row on `NEVER_REACHABLE` stays and excepts `setup.plan` and
  // `setup.apply` by name, so the two wizard argvs are driven and every other
  // argv of it is refused -- which is why this row keeps its `mutating` class
  // rather than becoming `allowed` like `run` did (there, no command row was
  // left behind at all). The per-command test below reads the exception back.
  { command: 'setup', kind: 'mutating', where: 'internal/cli/setup.go:235' },
  { command: 'update', kind: 'mutating', where: 'internal/cli/update.go:58' },
  { command: 'init', kind: 'retired', where: 'internal/cli/retired.go:39 (hidden)' },
  // `upgrade` is not here and is on no other row: U4 of
  // `docs/plugin-user-scope/implementation-plan.md` removed the command with no
  // tombstone (D950), so there is no verb of that name to classify -- not even
  // the `retired` class the `init` tombstone above takes.
  { command: 'exec', kind: 'mutating', where: 'internal/cli/exec.go:52 (hidden)' },
  { command: 'verify', kind: 'mutating', where: 'internal/cli/verify.go:16' },
  { command: 'update-skills', kind: 'mutating', where: 'internal/cli/updateskills.go:46' },
  { command: 'config init', kind: 'mutating', where: 'internal/cli/config_init.go:80' },
  { command: 'config publish', kind: 'mutating', where: 'internal/cli/config_publish.go:31' },
  { command: 'recipes publish', kind: 'mutating', where: 'internal/cli/recipes.go:327' },
  { command: 'image add', kind: 'mutating', where: 'internal/cli/image_catalog.go:337' },
  { command: 'image rm', kind: 'mutating', where: 'internal/cli/image_catalog.go:705' },
  { command: 'image promote', kind: 'mutating', where: 'internal/cli/image_promote.go:22' },
  { command: 'image build', kind: 'mutating', where: 'internal/cli/image.go:77' },
  { command: 'image gate', kind: 'mutating', where: 'internal/cli/image_record.go:63 (hidden)' },
  { command: 'image record', kind: 'mutating', where: 'internal/cli/image_record.go:148 (hidden)' },
  { command: 'image refresh', kind: 'mutating', where: 'internal/cli/image_refresh.go:330' },
  { command: 'budget set', kind: 'mutating', where: 'internal/cli/budget.go:703' },
  { command: 'budget kill', kind: 'mutating', where: 'internal/cli/budget.go:1121' },
  { command: 'budget resume', kind: 'mutating', where: 'internal/cli/budget.go:1117' },
  { command: 'budget history', kind: 'mutating', where: 'internal/cli/history.go:74 (hidden)' },
  { command: 'secrets set', kind: 'mutating', where: 'internal/cli/secrets.go:97' },
  // Credentials.
  { command: 'image git-credential', kind: 'secret', where: 'internal/cli/gitcred.go:42 (hidden)' },
  // Read-only, and no screen of this console consumes them.
  { command: 'validate', kind: 'unused', where: 'internal/cli/validate.go:353' },
  { command: 'config example', kind: 'unused', where: 'internal/cli/configcmd.go:12' },
  { command: 'config show', kind: 'unused', where: 'internal/cli/config_show.go:56' },
  { command: 'config layer', kind: 'unused', where: 'internal/cli/config_show.go:201' },
  { command: 'image render', kind: 'unused', where: 'internal/cli/image.go:465' },
  { command: 'image selftest', kind: 'unused', where: 'internal/cli/image.go:45 (hidden)' },
  { command: 'image check', kind: 'unused', where: 'internal/cli/imagecheck.go:64' },
  { command: 'image status', kind: 'unused', where: 'internal/cli/imagecheck.go:929' },
  { command: 'recipes show', kind: 'unused', where: 'internal/cli/recipes.go:292' },
  { command: 'recipes validate', kind: 'unused', where: 'internal/cli/recipes.go:443' },
  { command: 'budget preview', kind: 'unused', where: 'internal/cli/budget_preview.go:70' },
  { command: 'budget prices', kind: 'unused', where: 'internal/cli/budget.go:1221' },
]

/**
 * NOT_ON_THIS_TREE is the rows of `NEVER_REACHABLE` that name commands main's
 * CLI does not have yet. They are in the never table on purpose -- the design's
 * never list and the project-centric plan name them, and a future command of
 * that name must find the allow-list already closed to it -- and they are listed
 * here so that (a) a typo in either table fails, and (b) the day one of them
 * appears in `internal/cli`, this test says so instead of the name quietly
 * becoming real.
 */
const NOT_ON_THIS_TREE: readonly string[] = [
  'secrets get',
  'secrets rm',
  'secrets copy',
  'secrets check',
  'project policy publish',
  'project repos add',
  'project repos rm',
  'project sync',
  'sync',
]

/**
 * DESIGN_ARGV is design section 5.1 rule 6's allow-list, written as the argv each
 * operation fixes: `RUN` and `--repo R` are arguments the schema carries, and
 * `--dir D` on doctor is main-process state rather than a renderer argument, so
 * both are absent from these strings. `runs ls`'s two new arguments (D818,
 * coordinator v2 C2) are absent for the same reason: `--limit=<n>` and
 * `--after=<run id>` are keys of that operation's schema, so the row's own argv
 * is still `runs ls --json` and rule 6's row carries the two words in its
 * parenthetical.
 *
 * **It is thirty-six argvs, and this surface is the same thirty-six.** (The
 * enumeration below numbers twenty-two of them: CG9a's `graph --json` landed
 * after it was written and sits between `plan status --json` and the rows below
 * it, and this plan's
 * `managed status --json` and `project policy show --json` are the two rows
 * after `orchestrator map --json`.) CG9b's `graph --watch --json` is
 * the twenty-sixth and sits directly under the read it is a word longer than,
 * and the subscriptions plan's S4.2 is the twenty-seventh: the
 * Project tab's seat estimate, `seats --json`, whose one fixed flag is the
 * `--json` of every other read here and whose row declares no argument at all --
 * the 90 days it is measured over are the command's own. The roles-and-scopes
 * plan's RS7 is the twenty-ninth and the last: the Members view's read,
 * `user ls --json`, whose one argument is optional and is taken out here by the
 * convention above (`--repo R` is the word the schema's `repo` key becomes).
 * The thirteenth is
 * `config list --json`, the rail's own read (owner's design ruling of
 * 2026-10-25): until that ruling there were twelve here and it was pinned where
 * the picker's table was, and the ruling made the read the dashboard's own
 * operation. The fourteenth is GV2.1's `plan status --json` (the graph
 * screen's per-task state; `console/docs/json-contract.md` §6.12), and the
 * sixteenth is V2.5.1a's
 * launch -- rule 11's exact argv with the words an argument fills
 * (`--run-id <run id>`, `--repo <owner/name>`, `--title=<T>`,
 * `--plan-task=<P>`) and the console's own state (`--project`, `--config`)
 * taken out, which is this file's convention for every row here. The next row
 * is console 0.119.0's totals read (`runs summary --json`, B4's console half),
 * the nineteenth. The twentieth is the same
 * release's models read (`models ls --json`, the Project tab's read-only
 * panel): the command and its one fixed flag and nothing else, because the
 * command takes no argument at all. The twenty-first is the same tab's third
 * read (`settings --json`, the settings-edit plan's C1): this file's convention
 * again takes out what main-process state fills -- the row's `--project <name>`
 * and `[--config <path>]`, which are the same two words every cloud command of
 * that tab carries (`src/main/spawn.ts`'s `takesProject`) -- so what is left is
 * the command and its one fixed flag. The twenty-second is that read's own
 * write (`settings`, the settings-edit plan's C3, D1103), and it is the one row
 * here that fixes **no** flag: the dry run's `--dry-run --json` and the
 * confirmed write's nothing at all are the phase the main process decides
 * (`SETTINGS_EDIT_PHASE_WORDS`), not words this table gives a renderer, so what
 * is left is the command alone. S4.2's `seats --json` is the
 * twenty-seventh, and it follows this convention too: the
 * installation's own `--project` and `[--config]` are main-process state, so the
 * row here is the command and its one fixed flag. **GV3.2's
 * `coordinator roadmap move --json` is the twenty-eighth**: the
 * console's third write, and the first whose two arguments are keys of a
 * document the console read rather than words a caller spells. (`licence.read`
 * never appears
 * in this list at all, and needs no numbering: it is the one row in
 * `CONSOLE_OPERATIONS` that carries no command, so there is no argv of a child
 * for a renderer to fill.) **The composite-commands plan's AP8 is the thirtieth**
 * -- the pending-steps read, `apply --status --json`, whose
 * `--status` is a word of the command path rather than a flag this table fixes
 * -- the bare `apply` is the chain, and the word is the whole difference
 * between the read and the write.
 *
 * **The console improvements plan's AL added the last eight**, and they are
 * appended below for the reason every row above was: what the task added must
 * be visible as a diff. Four are the live form of a read already here
 * (`runs ls --stream --json`, `report --stream --json`,
 * `budget show --stream --json` and, on the roster's command,
 * `user ls --me --json`), and four are new reads and a write with no
 * whole-document sibling in this list (`image ls --json`,
 * `recipes ls --json` and the wizard's two `setup` argvs). The mode word of
 * each is a word of its row's **`command`** and not a flag this table fixes,
 * which is what `graph --watch --json` above established: a word that decides
 * what the child does -- a stream rather than a read, the caller rather than
 * the roster, a plan rather than a converge -- belongs where no payload can
 * reach it. So `argvOf` above still reads each of these as the command and its
 * one fixed `--json`, and the whole argv is what the `spawn.test.ts` pins hold.
 * **`settings.editor.open` is the one operation of the nine that adds no row
 * here at all**: its `command` is `null` (`licence.read`'s shape), because the
 * editor is a window rather than a child -- and the child behind it is
 * `settings.edit`'s, which is the row it drives (`drivesOperation`).
 */
const DESIGN_ARGV: readonly string[] = [
  'watch --json',
  'budget show --json',
  'report --json',
  'runs ls --json',
  'runs stats --json',
  'diagnose --json',
  'logs --json',
  'logs --url',
  'secrets ls --json',
  'accounts ls --json',
  'version',
  'doctor --json',
  'config list --json',
  'plan status --json',
  // The dependency graph read (the graph plan's CG9a). This row's one argument
  // is the scope, and this file's convention takes what an argument fills out --
  // `--source <v>` is the word the schema's `source` key becomes
  // (`src/main/spawn.ts`'s `graphSource` kind) -- so the row is the command and
  // its one fixed flag. The design's own row states the whole argv,
  // `graph --json [--source <v>]` and all.
  'graph --json',
  // The same graph, live (the graph plan's CG9b). `--watch` is a **word of the
  // command path** and not a flag this table fixes, because it is what makes the
  // child a stream rather than a read: the operation's `command` is
  // `graph --watch` and the one flag is `--json`, so the argv here is the whole
  // of what the row can be. Its two arguments are the same scope as the read's
  // (`--source <v>`, taken out by the convention above) and a visibility flag
  // that names no word at all (`src/main/spawn.ts`'s `flag: null`). The design's
  // own row states the whole argv, `graph --watch --json [--source <v>]` and all.
  'graph --watch --json',
  // The orchestrator map (the console-fixes plan's CG7a, D3221; C-ORCH's
  // document, `internal/orchestrator/mapdoc.go`). The declarations read's shape
  // exactly: the whole argv is the row's own words -- `--json` included -- and
  // the row declares no argument at all (`src/main/spawn.ts`'s empty `args`),
  // so this file's convention has nothing to take out and no caller word can
  // reach the child. The two project flags are main-process state like every
  // other read's here. It is the one row on this list whose command a released
  // CLI has not got: `fugaro orchestrator map` is registered from `ee/`
  // (`ee/orchestrator/cli/map.go`, CG6), so the console's own read sits behind
  // `ORCHESTRATOR_MAP_CLI_FLOOR` (`src/shared/version.ts`) and below that floor
  // the tab names the CLI version it needs rather than spawning the row.
  'orchestrator map --json',
  // The record's move (the dependency-graph plan's GV3.2). This row is the
  // command and its one fixed flag: the task is the operation's positional
  // argument and `--to` is its release argument, so this file's convention
  // takes both out, and `--expect` is no renderer's word at all -- it is the
  // release the graph document recorded for the node (`src/main/spawn.ts`'s
  // `roadmapMove`), the compare-and-set GV3.1 pins. `--json` stays because
  // nothing fills it: it is a word of the command path, the same one every read
  // here carries, and it is what makes the write answer §6.24's document
  // (`status`, `reason`, `current`) rather than sentences. The design's own row
  // states the whole argv, `<plan>/<task> --to <release> --expect <release>
  // --json` and all.
  'coordinator roadmap move --json',
  // The managed state and its audit trail (the managed screens' plan's CM4,
  // D1472 to D1477). The row is the whole argv: the command takes no positional
  // word (`cobra.NoArgs`), and the two project flags are main-process state
  // rather than arguments, which is this file's convention for taking them out
  // -- so what is left is the command and `--json`. The design's own row states
  // the whole argv, `--project <name> [--config <path>]` and all, and the row
  // declares no argument of its own (`src/main/spawn.ts`'s empty `args`), which
  // is what makes the empty argument list true rather than merely stated: a
  // caller cannot name the project, the generation or the day.
  'managed status --json',
  // The published policy node (the same plan's CM4, D1480 and D1481). Same shape
  // as its sibling above -- no positional word, no argument, the two project
  // flags out -- and the command is `project policy show` and not
  // `project show`: only the former omits the **installation's** caps, which
  // belong to the Spend screen (F18).
  'project policy show --json',
  // The project's enrolled repositories (the repos-management plan's RE5,
  // D2413). Two rows, both the command and `--json`: the group's `add` and `rm`
  // are the surface's never table's business, `ls` and `status` are reads, and
  // neither row declares an argument (`src/main/spawn.ts`), which is what makes
  // the empty argument list true rather than merely stated -- a caller cannot
  // aim `status` at a repository this installation does not have, and the
  // command's own no-argument form answers for every repository it knows.
  'project repos ls --json',
  'project repos status --json',
  // Rule 11's argv, `--task-file -` and all: the literal `-` is the word that
  // sends the task down the child's stdin rather than onto a command line.
  'run --task-file - --json',
  // The jobs-free totals read (console 0.119.0, B4's console half). This row's
  // one argument is the window, and this file's convention takes what an
  // argument fills out -- `--since=<window>` is the word the schema's `since`
  // key becomes (`src/main/spawn.ts`'s `summarySince` kind) -- so the row is
  // the command and its one fixed flag, exactly as `runs stats` above is.
  'runs summary --json',
  // The models read (console 0.119.0, the owner's ruling of 2026-11-02). This
  // row is the whole argv: the command takes no argument (`cobra.NoArgs`), so
  // this file's convention has nothing to take out, and the row's `args` is
  // empty (`src/main/spawn.ts`), which is what makes that true rather than
  // merely stated.
  'models ls --json',
  // The models write, in its two phases (MW1, D2903). The plan is the same
  // command with `--dry-run --json` on it, and the write is the plan's argv
  // without them: `--no-apply` is on both, so the write saves the change and
  // leaves the follow-up steps (`--no-apply` makes each step's state `saved`
  // rather than `run`), which is what the window shows.
  'models add --no-apply --dry-run --json',
  'models add --no-apply',
  // The image write, in its two phases (MW2, D2903), for the models write's
  // reason one group over. The plan is the same command with `--dry-run --json`
  // on it and the write is the plan's argv without them; `--no-apply` is on both,
  // so the write saves the entry and leaves the steps that publish it -- the
  // catalog's build among them -- for `fugaro apply`.
  'image add --no-apply --dry-run --json',
  'image add --no-apply',
  // The seat estimate (subscriptions plan S4.2). The row is the whole argv: the
  // command is `cobra.NoArgs` and the operation declares no argument, so this
  // file's convention has nothing to take out -- the 90 days the estimate is
  // measured over are the command's own and no flag moves them -- and the two
  // project flags are main-process state, exactly as they are for every other
  // read of this tab.
  'seats --json',
  // The Members view's read (the roles-and-scopes plan's RS7). The row's one
  // argument is the repository a role is asked about, and this file's convention
  // takes what an argument fills out -- `--repo R` is the word the schema's
  // `repo` key becomes -- so the row is the command's own two words and its one
  // fixed flag. The argument is optional, which is the one thing this row has
  // that no other repository-bearing row here has: the command answers about the
  // stored pairs and this machine's own pattern matches when no repository is
  // named. The design's own row states the whole argv,
  // `user ls --json --repo R --project <name> [--config <path>]` and all.
  'user ls --json',
  // The settings read (the settings-edit plan's C1). The row fixes the command
  // and `--json`; the two project flags are main-process state rather than
  // arguments, which is this file's convention for taking them out, and the row
  // declares no argument of its own (`src/main/spawn.ts`'s empty `args`), which
  // is what keeps the command's `[KEY|GLOB ...]` positional unreachable.
  'settings --json',
  // The settings write (the settings-edit plan's C3). The row fixes no flag at
  // all: the phase words are the main process's, so this file's convention has
  // nothing to take out and nothing to add, and the argv is the command alone
  // -- the subcommand, the key and the operator's value are the operation's
  // three arguments (`src/main/spawn.ts`'s `settingsEdit`).
  'settings',
  // The pending-steps read (the composite-commands plan's AP8, D1569). This row
  // fixes the command's own leading words and `--json`, and **`--status` is one
  // of those words rather than a flag this table fixes**: the bare `apply` is
  // the chain that runs what is owed, so the operation's `command` is
  // `apply --status` and the whole argv is the three words written here. The
  // operation declares no argument at all (`src/main/spawn.ts`'s empty `args`),
  // and the installation's two project flags are main-process state, which is
  // this file's convention for taking them out. The design's own row states the
  // whole argv, `apply --status --json --project <name> [--config <path>]` and
  // all.
  'apply --status --json',
  // **The console improvements' eight argvs (AL)**, appended here for the
  // reason every row above was: what the task added must be visible as a diff.
  // Four are the live form of a read already in this list -- `--stream` is a
  // word of each row's **command path** and not a flag this table fixes, for
  // `graph --watch`'s reason: it is what makes the child a stream rather than a
  // read, and a declared flag would be a word a renderer could turn off -- and
  // each carries exactly the arguments its whole-document sibling declares, so
  // the two forms of one figure cannot be narrowed two ways. Four are reads and
  // a read-and-write with no whole-document sibling here:
  // `user ls --me --json` (the caller's own role), `image ls --json` (the
  // installation's image catalog), `recipes ls --json` (the project's recipes)
  // and the two `setup` argvs below.
  //
  // **The `--since` of `runs.stream` is absent**, like every other argument
  // filled by a schema key: it is the operation's one required argument and
  // `--since <w>` is the word it becomes. **The `--answers-file -` of the two
  // `setup` rows is present**, and it is the one place in this list where a
  // word of the command path is also the thing a reader must look at twice: the
  // `-` is main's own credential-free hand-off -- the answers reach the child
  // on its standard input, from bytes this process made, so no path is in the
  // argv and no file exists for another process to swap.
  'runs ls --stream --json',
  'report --stream --json',
  'budget show --stream --json',
  // `user ls --me --json`: the caller's own role (WH1, D2907). `--me` is in the
  // command path for `--stream`'s reason read as a privacy rule: there is no
  // form of this read that is about anybody else, so a flag a payload could
  // drop would be a payload that asked the roster question.
  'user ls --me --json',
  'image ls --json',
  'recipes ls --json',
  // The first-run wizard's plan (SW3a, D2904). It is the one row here whose
  // argument is an **object** rather than a word: the answers are validated key
  // by key in main and serialised by main, so what reaches the child is main's
  // own bytes on its stdin, and `--answers-file -` is the fixed word that reads
  // them.
  'setup --plan-only --answers-file - --events --json',
  // The wizard's apply: the row above less `--plan-only`, and the console's
  // third write. It declares no argument at all, because the file it reads is
  // the one main held at plan time.
  'setup --answers-file - --events --json',
  // The fleet halt (the console-fixes plan's RH, D3530), and the one argv here
  // whose `--all` is a scope word: it is the command's whole subject rather than
  // a filter a screen can turn off, which is why it sits in the command path and
  // not in the flags the row fixes. The reason and the installation's project
  // are not in this string for the reason no other row's arguments are: this
  // list is each operation's command and the flags it fixes, and the design's
  // own row carries the rest (`budget kill --all --reason <the halt's own
  // sentence> --project <name> [--config <path>]`).
  'budget kill --all',
]

/** argvOf is an operation's command and the flags it fixes, as one string. */
function argvOf(operation: ConsoleOperation): string | null {
  if (operation.command === null) return null
  return operation.flags.length === 0
    ? operation.command
    : `${operation.command} ${operation.flags.join(' ')}`
}

/** commandsDriven returns the operations whose command is this one. A command
 * path that *continues* the one asked for is that command's, which is what
 * makes the launch findable under `run`: its `command` is `run --task-file -`,
 * because those two words are the row's own and not flags a screen controls. */
function operationsDriving(command: string): readonly ConsoleOperation[] {
  return CONSOLE_OPERATIONS.filter(
    (operation) =>
      operation.command === command ||
      (operation.command !== null && operation.command.startsWith(`${command} `)),
  )
}

describe("the allow-list's read-only invariant", () => {
  it('is exactly the design section 3.4 rule 2 allow-list, argv for argv', () => {
    const driven = CONSOLE_OPERATIONS.map(argvOf).filter((argv): argv is string => argv !== null)
    expect([...driven].sort()).toEqual([...DESIGN_ARGV].sort())
    expect(driven).toHaveLength(DESIGN_ARGV.length)
  })

  it('has exactly fourteen operations spawn nothing at all, and names each of them', () => {
    // Task 3.3 added the handshake's answer, Task 3.4b `installation.current`
    // (plan step 6: "added to SHIPPED_SURFACE deliberately"), the owner's
    // design ruling of 2026-10-25 the rail's five store-and-window operations,
    // and S2.7 `licence.read` and `licence.save`.
    // **The console improvements plan's AL added the last one**,
    // `settings.editor.open`: the settings editor's window, which spawns no
    // child of its own (the dry run and the write behind it are `settings.edit`'s
    // row). **ED3 added the two below it** -- the models and image writes'
    // windows, each of which spawns nothing itself: the dry run and the write
    // behind them are their own `.plan` and bare rows (D3536). The number is the
    // claim: these rows are the console's own state, and a fifteenth operation
    // with no command would be a surface that answers something no CLI read
    // produced.
    //
    // **The two licence rows are a different kind of no-command operation from
    // the nine above them**, and the diff is why they are worth naming: the nine
    // answer the console's own state or open a window, and the two keep a
    // **credential** in the console's own store. Nothing about them is an argv
    // -- that is exactly the point of S2.1's hand-off -- so a reader looking for
    // where a key could reach a command line finds these rows and no command.
    // The editor's row is the window the key is pasted into (ED2a): the text
    // reaches the store from that window's top frame, and it is not an argument
    // of any row on this table -- the point of D3549, and the reason
    // `licence.save` is not on the list below.
    const withoutCommand = CONSOLE_OPERATIONS.filter((operation) => operation.command === null)
    expect(withoutCommand.map((operation) => operation.name)).toEqual([
      'startup.compatibility',
      'installation.current',
      'installation.choose',
      'installation.checkout',
      'installation.remove',
      'installation.reveal',
      'installation.open',
      'link.openExternal',
      'licence.read',
      'licence.editor.open',
      'models.add.open',
      'image.add.open',
      'settings.editor.open',
      // The perf log (the console-fixes plan's GF7, D3715): the write is main's
      // own, so it spawns nothing -- and it is the one of these that is a
      // **renderer-driven** no-command row rather than the console's own state.
      'perf.log',
    ])
    // Each of them, by name, so the test fails naming the row rather than on a
    // list that a reader has to diff.
    expect(withoutCommand.map((operation) => operation.method)).toEqual([
      'getCompatibility',
      'getInstallation',
      'chooseInstallation',
      'setInstallationCheckout',
      'removeInstallation',
      'revealInstallation',
      'openInstallations',
      'openExternal',
      'readLicence',
      'openLicenceEditor',
      'openModelsAdd',
      'openImageAdd',
      'openSettingsEditor',
      'logPerf',
    ])
  })

  it('drives every CLI command with at most one operation, except the nine the console drives twice', () => {
    // Two operations share `logs` and differ by their flags, which is the point
    // of writing the allow-list by exact argv: `logs RUN --json` and
    // `logs RUN --url` cannot be combined (`internal/cli/logs.go:63`), so the
    // surface must not be able to express that argv.
    const shared = CLI_COMMANDS.map((entry) => entry.command).filter(
      (command) => operationsDriving(command).length > 1,
    )
    expect(shared).toEqual([
      // The console improvements' four live pairs (AL), in `CLI_COMMANDS`'
      // order: each whole-document read gained its `--stream` form, and the
      // two are one read asked two ways rather than two reads.
      'budget show',
      'report',
      'runs ls',
      // `logs` has been the pair here since Task 1.2 and is untouched by AL.
      'logs',
      // The models write's two phases (MW1, D2903): `models add --no-apply
      // --dry-run --json` is the plan and `models add --no-apply` is the write,
      // and the two differ by the two mode words in the plan's command path.
      // The group's one *read* is `models ls --json`, which drives `models ls`
      // and so is not this command's at all.
      'models add',
      // `settings` is a read and a write of one group (the settings-edit plan's
      // C1 and C3, D1102 and D1103). They differ by their whole argv rather
      // than by a flag -- the read is `settings --json` and the write is
      // `settings` with its subcommand, key and value as arguments -- so
      // neither can be expressed through the other.
      'settings',
      // The roster and the caller's own role (RS7's row and WH1's, AL): the
      // same command asked about everybody and about the caller alone, and the
      // two differ by the `--me` word in the second's command path.
      'user ls',
      // The first-run wizard's plan and apply (AL, D2904): `setup --plan-only
      // …` is a read and `setup …` is the console's fourth write, and the two
      // differ by the one mode word in their command path.
      'setup',
      // **The image write's two phases** (MW2, D2903): the same two rows one
      // group over -- `image add --no-apply --dry-run --json` is the plan and
      // `image add --no-apply` is the write. The group's one *read* is
      // `image ls --json`, which drives `image ls` and is not this command's.
      // It is last in this list because it is last in `CLI_COMMANDS`, whose
      // order the whole list is in.
      'image add',
    ])
    expect(operationsDriving('models add').map((operation) => operation.name).sort()).toEqual([
      'models.add',
      'models.add.plan',
    ])
    expect(operationsDriving('image add').map((operation) => operation.name).sort()).toEqual([
      'image.add',
      'image.add.plan',
    ])
    expect(operationsDriving('logs').map((operation) => operation.flags.join(' ')).sort()).toEqual([
      '--json',
      '--url',
    ])
    expect(operationsDriving('settings').map((operation) => operation.name).sort()).toEqual([
      'settings.edit',
      'settings.read',
    ])
    expect(operationsDriving('settings').map((operation) => operation.flags.join(' ')).sort()).toEqual(['', '--json'])
    // The four live pairs, read the same way: each is the whole-document read
    // and its stream, and the two are told apart by the mode word in the
    // stream's command path rather than by any flag.
    expect(operationsDriving('budget show').map((operation) => operation.name).sort()).toEqual([
      'budget.show',
      'budget.stream',
    ])
    expect(operationsDriving('report').map((operation) => operation.name).sort()).toEqual([
      'spend.report',
      'spend.stream',
    ])
    expect(operationsDriving('runs ls').map((operation) => operation.name).sort()).toEqual([
      'runs.list',
      'runs.stream',
    ])
    expect(operationsDriving('user ls').map((operation) => operation.name).sort()).toEqual([
      'members.list',
      'whoami',
    ])
  })

  for (const entry of CLI_COMMANDS) {
    it(`drives ${entry.command} only because the design's allow-list admits it`, () => {
      const drivers = operationsDriving(entry.command)
      if (entry.kind === 'allowed') return
      // **A mutating command may still be driven when the never table's own row
      // for it excepts the operations by name** (the console improvements plan,
      // AL): `setup` is a write in every form but the first-run wizard's two, so
      // its command row stays and `except` names `setup.plan` and
      // `setup.apply`. The claim below is narrower than "nothing drives it" and
      // stronger than "something may": every driver of a command this console
      // may not run is one of the names its own never row grants -- and for
      // every mutating command but `setup` that row grants nothing, so the
      // mutation control this loop is stays as sharp as it was.
      const row = NEVER_REACHABLE.find(
        (candidate) => candidate.shape === 'command' && candidate.value === entry.command,
      )
      const granted = new Set(row?.except ?? [])
      expect(
        drivers.filter((operation) => !granted.has(operation.name)).map((operation) => operation.name),
        `${entry.command} (${entry.where}) is ${entry.kind}: nothing in the allow-list may drive it but the names its never row grants`,
      ).toEqual([])
    })

    it(`knows that ${entry.command} is on the never table, or is simply unused`, () => {
      if (entry.kind === 'unused' || entry.kind === 'allowed') {
        // Neither is forbidden -- the console just has no screen for the
        // unused ones. What keeps them unreachable is that the surface is the
        // table: an operation is the only way to a command.
        //
        // **An `argv` row is read under the command it belongs to**, the way
        // the row-identity check below keys one: it refuses *one word of one
        // command*, so a word row under `recipes` says nothing about the
        // top-level `validate` command of the same name (`recipes validate`
        // is the `unused` read AL's fence refuses as a word, and `fugaro
        // validate` is another command entirely). Comparing the value alone
        // would read the two as one row.
        expect(
          NEVER_REACHABLE.some(
            (row) =>
              row.value === entry.command && (row.shape !== 'argv' || row.command === entry.command),
          ),
        ).toBe(false)
        return
      }
      expect(
        NEVER_REACHABLE.some((row) => row.value === entry.command),
        `${entry.command} (${entry.where}) is ${entry.kind} and must be on NEVER_REACHABLE`,
      ).toBe(true)
      expect(isNeverReachable({ command: entry.command, flags: [] })?.value).toBe(entry.command)
    })
  }

  it('drives `run` from the launch alone, and only by rule 11’s argv', () => {
    // **The turned-around half of the loop above.** Until V2.5.1a every test
    // here asserted that nothing drove `run`; the write is now drivable through
    // exactly one operation, and this names it. `operationsDriving` reads the
    // command path, which for the launch carries its two fixed words, so a
    // second operation under `run` -- or a launch whose words changed -- fails
    // here as well as at the argv pin below.
    const drivers = operationsDriving('run')
    expect(drivers.map((operation) => operation.name)).toEqual(['run.launch'])
    const driver = drivers[0]
    expect(driver === undefined ? null : argvOf(driver)).toBe('run --task-file - --json')
  })

  it('drives `setup` from the never row’s own two names alone, and only by the wizard’s argv', () => {
    // **The console's second command that is a write in every form but a named
    // few** (the console improvements plan, AL and D2904), and the turned-around
    // half of the per-command loop above for it: `setup` keeps its command row
    // on the never table, so this is where the two names that row grants are
    // read back. The word that decides what the child does -- `--plan-only` --
    // is in each row's `command`, which is what keeps it out of a payload; the
    // answers travel on stdin, so no argv here can name a file.
    const drivers = operationsDriving('setup')
    expect(drivers.map((operation) => operation.name)).toEqual(['setup.plan', 'setup.apply'])
    expect(drivers.map((operation) => argvOf(operation))).toEqual([
      'setup --plan-only --answers-file - --events --json',
      'setup --answers-file - --events --json',
    ])
    // Both are unreachable for a caller that names no operation: the exception
    // is a fact about these two rows and not a permission for the command.
    expect(isNeverReachable({ command: 'setup', flags: ['--json'] })?.value).toBe('setup')
    // And a third argv of `setup` is refused, in both the shapes a later edit
    // could take: a name this table does not grant, and a command path of the
    // bare word under a name that is not one of the two.
    expect(isNeverReachable({ name: 'setup.other', command: 'setup', flags: ['--json'] })?.value).toBe('setup')
    expect(isNeverReachable({ name: 'some.new.row', command: 'setup --answers-file -', flags: ['--json'] })?.value).toBe(
      'setup',
    )
    // A word like `--yes` is not refused here -- it is not on the never table --
    // but `src/main/spawn.ts`'s `assertArgvFlags` refuses it for every row,
    // because it is on no `SPAWN_FLAGS` entry (`spawn.test.ts` pins that for
    // `setup.apply` by name).
    expect(isNeverReachable({ name: 'setup.apply', command: 'setup', flags: ['--json'] })).toBeNull()
  })

  it('grants through a command row’s `except` only the operations it names, and only under that command', () => {
    // A name-keyed exception is the one thing on this table that can turn a
    // total ban into a ban that refuses nothing, so both halves of it are
    // mutations here (AL): a name that is **not an operation of the surface**
    // -- a typo, or a row deleted without its exception -- and a name that is
    // an operation of the surface but drives **another command**, which would
    // grant the ban away from the command the row is about.
    expect(() =>
      assertReachableSurface(CONSOLE_OPERATIONS.filter((operation) => operation.name !== 'setup.plan')),
    ).toThrow(/excepts setup\.plan, which is not an operation of the surface/)

    const wandering = CONSOLE_OPERATIONS.map((operation) =>
      operation.name === 'setup.plan' ? { ...operation, command: 'doctor --json' } : operation,
    )
    expect(() => assertReachableSurface(wandering)).toThrow(
      /excepts setup\.plan, which drives doctor --json/,
    )

    // ...and the real surface passes, so neither case is one that refuses every
    // table: `setup.plan` really is an operation of the surface and really does
    // drive an argv under `setup`.
    expect(() => assertReachableSurface(CONSOLE_OPERATIONS)).not.toThrow()
    const plan = CONSOLE_OPERATIONS.find((operation) => operation.name === 'setup.plan')
    expect(plan?.command?.startsWith('setup ')).toBe(true)
  })

  for (const command of NOT_ON_THIS_TREE) {
    it(`names ${command}, which this tree does not have yet, and does not pretend it does`, () => {
      expect(CLI_COMMANDS.some((entry) => entry.command === command)).toBe(false)
      expect(NEVER_REACHABLE.some((row) => row.value === command)).toBe(true)
    })
  }

  it('names only commands this tree has, or commands explicitly not on it', () => {
    for (const row of NEVER_REACHABLE) {
      // A flag row names a flag; an argv row names one word *of* a command, so
      // the command it belongs to is what has to exist. The positional-TEXT row
      // names no word at all, and its command is the one it is refused on.
      if (row.shape === 'flag') continue
      // An argv row's command is `models`, a group and not a leaf, so a row
      // whose command is a *parent* of leaves this tree has is known too: the
      // words below it are what the table refuses, and a group with no leaf
      // under it would fail here on the leaves' own rows.
      const known =
        row.shape === 'argv'
          ? CLI_COMMANDS.some(
              (entry) =>
                entry.command === row.command || entry.command.startsWith(`${row.command} `),
            )
          : CLI_COMMANDS.some((entry) => entry.command === row.value)
      expect(known || NOT_ON_THIS_TREE.includes(row.value), `${row.value} (${row.where})`).toBe(true)
    }
  })

  it('gives every row provenance and a reason, and freezes the table', () => {
    expect(Object.isFrozen(NEVER_REACHABLE)).toBe(true)
    expect(NEVER_REACHABLE.length).toBeGreaterThan(30)
    for (const row of NEVER_REACHABLE) {
      expect(row.why.length, row.value).toBeGreaterThan(20)
      expect(row.where.length, row.value).toBeGreaterThan(5)
    }
    // A row's identity is its shape, the command it is about and its value: an
    // `argv` row refuses **one word of one command**, so `models`'s `add` and
    // `user`'s `add` are two rows and not one written twice (the roles-and-scopes
    // plan's RS7 is what made the distinction load-bearing -- until then no two
    // argv rows shared a word). Leaving the command out of the key would have
    // reported those two as a duplicate; including it still catches the
    // duplicate this check exists for, which is the same word refused twice under
    // the same command.
    const values = NEVER_REACHABLE.map((row) => `${row.shape}:${row.command ?? ''}:${row.value}`)
    expect(new Set(values).size).toBe(values.length)
  })

  it("accepts what the console drives, and still catches the mutations that matter", () => {
    // The mutation controls for the never table: a matcher that refused
    // everything would pass every test above and be worthless, and one that
    // matched nothing would pass the control below and be worthless too. Both
    // halves are asserted here.
    for (const operation of CONSOLE_OPERATIONS) {
      expect(isNeverReachable(operation), operation.name).toBeNull()
    }
    expect(isNeverReachable({ command: 'doctor', flags: ['--json'] })).toBeNull()
    expect(isNeverReachable({ command: 'runs ls', flags: ['--json'] })).toBeNull()
    expect(isNeverReachable({ command: 'logs', flags: ['--url'] })).toBeNull()
    expect(isNeverReachable({ command: 'version', flags: [] })).toBeNull()

    expect(isNeverReachable({ command: 'budget kill', flags: ['--json'] })?.value).toBe('budget kill')
    // **`run` is argv-shaped now.** `run --json` is not a vector anybody wrote
    // -- the launch's own argv carries `--task-file -` and `--run-id` as well --
    // so it is not refused, and each excluded word is, on its own row.
    expect(isNeverReachable({ command: 'run', flags: ['--json'] })).toBeNull()
    expect(isNeverReachable({ command: 'run', flags: ['--json', '--pr'] })?.value).toBe('--pr')
    expect(isNeverReachable({ command: 'run', flags: ['--json', '--retry'] })?.value).toBe('--retry')
    expect(isNeverReachable({ command: 'run', flags: ['--json', '--no-budget-check'] })?.value).toBe(
      '--no-budget-check',
    )
    // ...and the launch's own command path is not a `run` the table refuses,
    // even though it begins with one: it names none of the excluded words.
    expect(
      isNeverReachable({ command: 'run --task-file -', flags: ['--json'] }),
    ).toBeNull()
    // The words are matched wherever they are spelled, which is what keeps a
    // later edit from moving one out of `flags` and into the command path.
    expect(isNeverReachable({ command: 'run --task-file - --pr', flags: ['--json'] })?.value).toBe('--pr')
    expect(isNeverReachable({ command: 'doctor', flags: ['--json', '--check-github-app'] })?.value).toBe(
      '--check-github-app',
    )
    expect(
      isNeverReachable({ command: 'doctor', flags: ['--json', '--check-bitbucket-token'] })?.value,
    ).toBe('--check-bitbucket-token')
    expect(isNeverReachable({ command: 'logs', flags: ['--json', '--follow'] })?.value).toBe('--follow')
    expect(isNeverReachable({ command: 'runs ls', flags: ['--json', '--watch'] })?.value).toBe('--watch')
    // `runs ls` is not `run`: the command rows match exactly, and the allow-list
    // is by exact argv.
    expect(isNeverReachable({ command: 'runs ls', flags: ['--json'] })).toBeNull()
  })

  it('reaches no `models` word but `ls`, and refuses each write and the search in both shapes', () => {
    // **The models group's fence** (console 0.119.0, the owner's ruling of
    // 2026-11-02; widened by MW1, D2903). `fugaro models ls --json` is the one
    // *read* of this group the console may drive, and the table draws that in
    // two shapes: three `command` rows for the writers, and four `argv` rows for
    // the words themselves. Both are read back here in the form an argv could
    // actually take, because the command rows alone would not cover an operation
    // whose command path continues the command (`models add <id>`, the shape the
    // launch has).
    //
    // **The two write rows are not lifted, and the two operations are.** MW1's
    // `models.add.plan` and `models.add` drive `models add`, so the `command` row
    // and the `argv` row that name that word each carry `except` naming exactly
    // those two operations and no others: a third operation driving the same word
    // is refused by the control at the bottom of this test, and the probes below
    // -- which pass no operation name at all -- are refused exactly as they were.
    const refusedBy = (command: string, flags: readonly string[]): string | null =>
      isNeverReachable({ command, flags })?.value ?? null

    // The read is the surface's own row, and it is clear of every row of the
    // table -- the sentence this test exists for.
    expect(CONSOLE_OPERATIONS.filter((operation) => operation.name === 'models.list').map(argvOf)).toEqual([
      'models ls --json',
    ])
    expect(refusedBy('models ls', ['--json'])).toBeNull()
    expect(refusedBy('models ls', ['--json', '--project', 'chosen'])).toBeNull()

    for (const word of ['add', 'rm', 'use']) {
      // The command path the design's never list names.
      expect(refusedBy(`models ${word}`, ['--json']), word).toBe(`models ${word}`)
      // The same word spelled into a longer command path...
      expect(refusedBy(`models ls ${word}`, ['--json']), word).toBe(word)
      // ...and into the flags, which is the half a command row cannot see.
      expect(refusedBy('models ls', ['--json', word]), word).toBe(word)
    }
    // `search` is a read and has no command row of its own -- it is simply a
    // word this surface may not spell -- so the row it matches is the argv one,
    // in each shape the word can take.
    for (const [command, flags] of [
      ['models search', ['--json']],
      ['models ls search', ['--json']],
      ['models ls', ['--json', 'search']],
    ] as const) {
      expect(refusedBy(command, flags), command).toBe('search')
    }

    // The whole-table control: an operation driving a models write cannot be
    // added to the surface at all, and the refusal names it. The operation is
    // named something other than the two the console really drives (MW1's
    // `models.add.plan` and `models.add`), because those two are the rows'
    // named exceptions -- the row below is what a *third* models write meets.
    expect(() =>
      assertReachableSurface([
        ...CONSOLE_OPERATIONS,
        {
          name: 'models.write',
          method: 'writeModel',
          command: 'models add',
          flags: ['--json'],
          summary: 'a write this console must not have',
          args: [],
        },
      ]),
    ).toThrow(/models\.write drives models add/)
    // ...and the same operation with the word moved into the flags is refused
    // too, so the fence does not depend on where a later edit spells it.
    expect(() =>
      assertReachableSurface([
        ...CONSOLE_OPERATIONS,
        {
          name: 'models.write',
          method: 'writeModel',
          command: 'models ls',
          flags: ['--json', 'add'],
          summary: 'the same write, spelled as a flag',
          args: [],
        },
      ]),
    ).toThrow(/models\.write drives add/)
  })

  it('reaches no `user` word but `ls`, and refuses each of the five writes in both shapes', () => {
    // **The user group's fence** (the roles-and-scopes plan's RS7). `fugaro
    // user ls --json` is the one word of this group the console may drive --
    // the Members view's read -- and the group's other five words each change
    // who may do what, so the table draws them in the two shapes the models
    // group's fence is drawn in: a `command` row per write and an `argv` row
    // per word. Both are read back here in an argv that could actually be
    // spawned, because the checks above read a row's `command` and never its
    // `value`: a typo there (`grant` for `grnat`), or a dropped row, would
    // leave the half of the fence a command row cannot see unguarded while
    // every test above stayed green.
    const refusedBy = (command: string, flags: readonly string[]): string | null =>
      isNeverReachable({ command, flags })?.value ?? null

    expect(CONSOLE_OPERATIONS.filter((operation) => operation.name === 'members.list').map(argvOf)).toEqual([
      'user ls --json',
    ])
    expect(refusedBy('user ls', ['--json'])).toBeNull()
    expect(refusedBy('user ls', ['--json', '--project', 'chosen'])).toBeNull()
    // The read's one argument is a repository *value*, and the table refuses
    // words: the CLI is what validates the repository, and a pattern in the
    // flag is its own refusal.
    expect(refusedBy('user ls', ['--json', '--repo', 'example-owner/example-repo'])).toBeNull()

    for (const word of ['grant', 'revoke', 'add', 'rm', 'offboard'] as const) {
      expect(
        NEVER_REACHABLE.filter((row) => row.shape === 'command' && row.value === `user ${word}`),
        word,
      ).toHaveLength(1)
      expect(
        NEVER_REACHABLE.filter(
          (row) => row.shape === 'argv' && row.command === 'user' && row.value === word,
        ),
        word,
      ).toHaveLength(1)
      // The command path the design's never list names...
      expect(refusedBy(`user ${word}`, ['--json']), word).toBe(`user ${word}`)
      // ...the same word spelled into a longer command path...
      expect(refusedBy(`user ls ${word}`, ['--json']), word).toBe(word)
      // ...and into the flags, which is the half a command row cannot see.
      expect(refusedBy('user ls', ['--json', word]), word).toBe(word)
    }

    // The whole-table control: an operation driving a `user` write cannot be
    // added to the surface at all, and the refusal names it.
    expect(() =>
      assertReachableSurface([
        ...CONSOLE_OPERATIONS,
        {
          name: 'user.grant',
          method: 'grantRole',
          command: 'user grant',
          flags: ['--json'],
          summary: 'a write this console must not have',
          args: [],
        },
      ]),
    ).toThrow(/user\.grant drives user grant/)
  })

  it('reaches no `image` word but `ls` and no `recipes` word but `ls`, and refuses each writer in both shapes', () => {
    // **The image and recipes groups' fences** (the console improvements plan's
    // AL: its contract text and design rows claim the groups' writers are the
    // never table's, and the first review round found the claim true of some of
    // them and the fence drawn in neither of the two shapes). `fugaro image ls
    // --json` and `fugaro recipes ls --json` are the one word of each group this
    // console may drive, and each group's other words are refused in the two
    // shapes the models and `user` fences are drawn in: a `command` row per
    // writer, and an `argv` row per word. Both are read back here in an argv
    // that could actually be spawned, because the loops above read a row's
    // `command` and never its `value`: a dropped row, or a word spelled into a
    // longer command path or into a row's flags, would otherwise leave the half
    // of the fence a command row cannot see unguarded while every test above
    // stayed green.
    //
    // **The `image add` rows are not lifted either, and MW2's two operations
    // are** (D2903): `image.add.plan` and `image.add` drive `image add`, so the
    // `command` row and the `argv` row that name that word each carry `except`
    // naming exactly those two operations and no others -- the models write's
    // own shape one group over. A third operation driving the same word is
    // refused by the control at the bottom of this test, and the probes below --
    // which pass no operation name at all -- are refused exactly as they were.
    const refusedBy = (command: string, flags: readonly string[]): string | null =>
      isNeverReachable({ command, flags })?.value ?? null

    expect(
      CONSOLE_OPERATIONS.filter((operation) => operation.name === 'image.catalog.ls').map(argvOf),
    ).toEqual(['image ls --json'])
    expect(CONSOLE_OPERATIONS.filter((operation) => operation.name === 'recipes.ls').map(argvOf)).toEqual([
      'recipes ls --json',
    ])
    expect(refusedBy('image ls', ['--json'])).toBeNull()
    expect(refusedBy('image ls', ['--json', '--shared'])).toBeNull()
    expect(refusedBy('recipes ls', ['--json'])).toBeNull()

    for (const word of ['add', 'rm', 'promote', 'build', 'gate', 'record', 'refresh'] as const) {
      expect(
        NEVER_REACHABLE.filter((row) => row.shape === 'command' && row.value === `image ${word}`),
        word,
      ).toHaveLength(1)
      expect(
        NEVER_REACHABLE.filter(
          (row) => row.shape === 'argv' && row.command === 'image' && row.value === word,
        ),
        word,
      ).toHaveLength(1)
      // The command path the design's never list names...
      expect(refusedBy(`image ${word}`, ['--json']), word).toBe(`image ${word}`)
      // ...the same word spelled into a longer command path...
      expect(refusedBy(`image ls ${word}`, ['--json']), word).toBe(word)
      // ...and into the flags, which is the half a command row cannot see.
      expect(refusedBy('image ls', ['--json', word]), word).toBe(word)
    }
    // `git-credential` is the one refused word of this group with no `argv` row,
    // as the `secrets` group's words have none: it is a secret value's helper
    // rather than a word an argv could carry into a read, and the command row is
    // what refuses it.
    expect(refusedBy('image git-credential', ['--json'])).toBe('image git-credential')
    expect(refusedBy('image ls', ['--json', 'git-credential'])).toBeNull()

    // `recipes`' two other words: `publish` is a write with both rows, and
    // `validate` is a read with **no command row at all** (it is `unused`
    // above), so the word row is the only one it can ever match.
    expect(
      NEVER_REACHABLE.filter((row) => row.shape === 'command' && row.value === 'recipes publish'),
    ).toHaveLength(1)
    expect(refusedBy('recipes publish', ['--json'])).toBe('recipes publish')
    expect(refusedBy('recipes ls publish', ['--json'])).toBe('publish')
    expect(refusedBy('recipes ls', ['--json', 'publish'])).toBe('publish')
    for (const [command, flags] of [
      ['recipes validate', ['--json']],
      ['recipes ls validate', ['--json']],
      ['recipes ls', ['--json', 'validate']],
    ] as const) {
      expect(refusedBy(command, flags), command).toBe('validate')
    }

    // The whole-table controls: an operation driving either group's writer, or
    // the free-`FILE` read, cannot be added to the surface at all, and the
    // refusal names it. The image operation is named something other than the
    // two the console really drives (MW2's `image.add.plan` and `image.add`),
    // because those two are the rows' named exceptions -- the row below is what
    // a *third* image write meets.
    expect(() =>
      assertReachableSurface([
        ...CONSOLE_OPERATIONS,
        {
          name: 'image.write',
          method: 'writeImage',
          command: 'image add',
          flags: ['--json'],
          summary: 'a write this console must not have',
          args: [],
        },
      ]),
    ).toThrow(/image\.write drives image add/)
    expect(() =>
      assertReachableSurface([
        ...CONSOLE_OPERATIONS,
        {
          name: 'recipes.validate',
          method: 'validateRecipe',
          command: 'recipes ls',
          flags: ['--json', 'validate'],
          summary: 'a read this console must not have',
          args: [],
        },
      ]),
    ).toThrow(/recipes\.validate drives validate/)
  })

  it('drives no command whose argv carries a never-table flag', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      for (const flag of operation.flags) {
        expect(
          NEVER_REACHABLE.some((row) => row.shape === 'flag' && row.value === flag),
          `${operation.name} fixes ${flag}`,
        ).toBe(false)
      }
    }
  })

  it('fixes only the three flags the surface may fix, and never --url with --json', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      for (const flag of operation.flags) {
        expect(ALLOWED_OPERATION_FLAGS, `${operation.name} fixes ${flag}`).toContain(flag)
      }
      const flags = flagsOf(operation)
      expect(flags.includes('--url') && flags.includes('--json'), operation.name).toBe(false)
    }
    // `--url` is `logs --url`'s second read of the same run, and `--all` is the
    // project-wide wrapper the graph read and `run --task-file -` fix.
    // Widening this list is what a new operation fixing a new flag costs, and
    // the exact-argv pin above is what keeps that from being a free widening.
    expect([...ALLOWED_OPERATION_FLAGS]).toEqual(['--json', '--url', '--all'])
  })
})

// ---------------------------------------------------------------------------
// The never-reachable table, one named test per row (the plan's red step)
// ---------------------------------------------------------------------------

describe('the never-reachable table', () => {
  for (const row of NEVER_REACHABLE) {
    it(`nothing in the allow-list drives ${row.value}`, () => {
      // This is the plan's red step: adding `budget kill` -- or any row here --
      // to CONSOLE_OPERATIONS makes this test, named for it, fail.
      //
      // **`except` is the row's own narrowing, and it is read here.** A row that
      // names operations grants exactly those and no others (AL for the `setup`
      // command row, MW1 for the `models add` command and argv rows), so an
      // operation the row excepts is not a driver -- and an operation it does
      // not name, driving the same word, still is. The two sides are what make
      // this a total ban with named exceptions rather than a denylist, and the
      // `models` group's own fence in the tests above is where the second side
      // is exercised.
      const excepted = (operation: ConsoleOperation): boolean =>
        row.except !== undefined && row.except.includes(operation.name)
      const drives = (operation: ConsoleOperation): boolean => {
        if (excepted(operation)) return false
        if (row.shape === 'command') return operation.command === row.value
        if (row.shape === 'argv') {
          // A word of a command's argv: it matches wherever the operation
          // spells it, in the command path or in the flags it fixes.
          const under =
            operation.command === row.command ||
            (operation.command !== null && operation.command.startsWith(`${row.command ?? ''} `))
          return under && [...(operation.command?.split(' ') ?? []), ...flagsOf(operation)].includes(row.value)
        }
        return flagsOf(operation).includes(row.value)
      }
      const drivers = CONSOLE_OPERATIONS.filter(drives)
      expect(drivers.map((operation) => operation.name), row.where).toEqual([])
      if (row.shape === 'argv' && row.value === '') {
        // The positional-TEXT row is the one row with no word to match: `run`
        // refuses a positional word *together with* `--task-file`, so the fact
        // is that this row can never fire -- a command-level match would refuse
        // the very argv rule 11 writes. Its subject is checked from the other
        // side, in the launch's own argv test.
        expect(isNeverReachable({ command: 'run', flags: [] }), row.where).toBeNull()
        return
      }
      expect(
        isNeverReachable({
          command: row.shape === 'command' ? row.value : row.shape === 'argv' ? (row.command ?? null) : null,
          flags: row.shape === 'flag' || row.shape === 'argv' ? [row.value] : [],
        }),
      ).toBe(row)
    })
  }

  it('reaches exactly one kill, and it is the fleet halt', () => {
    // **The turned-around half of the loop above, for `budget kill`** (the
    // console-fixes plan's RH, D3530). The command row is a total ban with one
    // name-keyed exception, and this is the other side of it: the surface drives
    // the command through one operation and one argv, and both are named here
    // rather than read back from the exception. A table that grew a second kill
    // row, or a row that grew a scope word, fails the literals below.
    const drivers = operationsDriving('budget kill')
    expect(drivers.map((operation) => operation.name)).toEqual(['fleet.halt'])
    expect(drivers.map(argvOf)).toEqual(['budget kill --all'])
    // No argument at all: what reaches the child is the row's own words, the
    // contract's reason and the installation's project, so nothing a renderer
    // sends can name a scope or a reason.
    expect(drivers[0]?.args).toEqual([])

    // The exception is one name of this table's own, which is what keeps it a
    // grant for a row rather than a permission for a word.
    const row = NEVER_REACHABLE.find((entry) => entry.shape === 'command' && entry.value === 'budget kill')
    expect(row?.except).toEqual(['fleet.halt'])
    // ...and it is read for that name alone: a caller that names none, or a
    // second operation on the same command, still meets the ban.
    expect(isNeverReachable({ command: 'budget kill', flags: [] })?.value).toBe('budget kill')
    expect(isNeverReachable({ name: 'runs.cancel', command: 'budget kill', flags: [] })?.value).toBe('budget kill')
    expect(isNeverReachable({ name: 'fleet.halt', command: 'budget kill --all', flags: [] })).toBeNull()
  })

  it('refuses `budget kill --repo` and `--workspace`, and the halt’s exception does not widen', () => {
    // **RH's second case.** The exception above grants a row of this table and
    // not a word of the command: the two other scopes stay refused for every
    // caller, and the halt is a caller of them like any other -- a kill that
    // named a repository would be a kill the operator asked for somewhere else
    // than the button says.
    for (const scope of ['--repo', '--workspace']) {
      expect(isNeverReachable({ command: 'budget kill', flags: [scope] })?.value, scope).toBe(scope)
      // The halt's own name does not get the word through, in either shape a
      // later edit could take: the word added to the argv the row drives...
      expect(
        isNeverReachable({ name: 'fleet.halt', command: 'budget kill --all', flags: [scope] })?.value,
        scope,
      ).toBe(scope)
      // ...or the command path narrowed to a scope, which is the argv a button
      // labelled with one repository would build.
      expect(isNeverReachable({ name: 'fleet.halt', command: `budget kill ${scope}`, flags: [] })?.value, scope).toBe(
        scope,
      )
    }
    // The same fact read from the surface's side: the halt's argv names neither
    // word, and the row declares no argument that could spell one.
    for (const operation of operationsDriving('budget kill')) {
      expect(argvOf(operation) ?? '', operation.name).not.toContain('--repo')
      expect(argvOf(operation) ?? '', operation.name).not.toContain('--workspace')
      expect(operation.args.map((argument) => argument.key), operation.name).toEqual([])
    }
  })

  it('refuses `budget resume`, which no exception and no operation reaches', () => {
    // **RH's third case, and the one the plan asked to leave untouched.**
    // Clearing the kill switch is not the console's to do, so the row is a plain
    // command row with no exception at all -- and the surface drives no argv of
    // it: `--all` beside it changes nothing, and neither the halt's name nor the
    // halt's own command path unrefuses it.
    const row = NEVER_REACHABLE.find((entry) => entry.shape === 'command' && entry.value === 'budget resume')
    expect(row).toBeDefined()
    expect(row?.except).toBeUndefined()
    expect(isNeverReachable({ command: 'budget resume', flags: [] })?.value).toBe('budget resume')
    expect(isNeverReachable({ command: 'budget resume', flags: ['--all'] })?.value).toBe('budget resume')
    expect(isNeverReachable({ name: 'fleet.halt', command: 'budget resume --all', flags: [] })?.value).toBe(
      'budget resume',
    )
    expect(operationsDriving('budget resume')).toEqual([])
  })

  it('refuses a table with budget kill in it, before a window exists', () => {
    const mutated: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'budget.kill',
        method: 'killBudget',
        command: 'budget kill',
        flags: ['--json'],
        summary: 'the mutation this whole file exists to catch',
        args: [],
      },
    ]
    expect(() => assertReachableSurface(mutated)).toThrow(/budget kill/)
    expect(() => assertReachableSurface(mutated)).toThrow(/never reach/)
  })

  it('refuses a second `run` argv, which is the mutation this fence moved', () => {
    // This used to plant an operation named `run.launch` driving `run`, because
    // *every* `run` argv was forbidden and a planted writer was the whole
    // question. The launch is real now, so the same mutation is the one that
    // still matters: a second operation under `run`, carrying a word the design
    // excludes. It fails before any window exists, which is the point of the
    // check being at registration.
    expect(() =>
      assertReachableSurface([
        ...CONSOLE_OPERATIONS,
        {
          name: 'run.retry',
          method: 'retryRun',
          command: 'run',
          flags: ['--json', '--retry'],
          summary: 'a writer nobody ruled on',
          args: [],
        },
      ]),
    ).toThrow(/--retry/)
  })

  it('refuses a table with a flag the never table does not even list', () => {
    // The other half of the flag check, and the one the row above does *not*
    // reach: `--check-github-app` is refused because it is on the never table,
    // so a `--mine` -- a flag no row names, and not one the surface may fix --
    // is what pins the allow-list half of the check (`ALLOWED_OPERATION_FLAGS`).
    const withMine: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'runs.list.mine',
        method: 'listMine',
        command: 'runs ls',
        flags: ['--json', '--mine'],
        summary: 'a read that fixes a flag the surface does not fix',
        args: [],
      },
    ]
    expect(() => assertReachableSurface(withMine)).toThrow(/--mine/)
    expect(() => assertReachableSurface(withMine)).toThrow(/not a flag the surface may fix/)
  })

  // One test per flag row, named for the flag: the loop at the top of this
  // describe iterates the table, so a row *deleted* from it takes its test with
  // it and the suite stays green. These fail instead.
  for (const flag of ['--follow', '--check-github-app', '--check-bitbucket-token', '--strict', '--csv', '--watch', '--plain', '--poll', '--ascii', '--no-color']) {
    it(`carries a never-table row for ${flag}`, () => {
      const row = NEVER_REACHABLE.find((candidate) => candidate.shape === 'flag' && candidate.value === flag)
      expect(row, flag).toBeDefined()
      expect(row?.why.length, flag).toBeGreaterThan(20)
      expect(row?.where.length, flag).toBeGreaterThan(3)
    })
  }

  for (const command of ['budget kill', 'budget history', 'secrets set', 'setup', 'update', 'init', 'exec']) {
    it(`carries a never-table row for ${command}`, () => {
      const row = NEVER_REACHABLE.find(
        (candidate) => candidate.shape === 'command' && candidate.value === command,
      )
      expect(row, command).toBeDefined()
      expect(row?.why.length, command).toBeGreaterThan(20)
    })
  }

  it('refuses a table with a flag that turns a read into something else', () => {
    expect(() =>
      assertReachableSurface([
        ...CONSOLE_OPERATIONS,
        {
          name: 'run.diagnose.public',
          method: 'diagnosePublic',
          command: 'doctor',
          flags: ['--json', '--check-github-app'],
          summary: 'a read that would fetch a private key',
          args: [],
        },
      ]),
    ).toThrow(/--check-github-app/)
  })

  it('refuses the lapse\'s column on a row that spawns nothing', () => {
    // The lapse's refused class is a column of the row (`refusedAfterLapse`,
    // subscriptions plan S6.2, design §3.2): the three operations a lapsed
    // installation loses are the launch, the settings write and GV3.2's record
    // move, and all three spawn a command. A row that spawns **nothing** answers
    // out of this process, and those answers are the design's kept set -- the
    // reads, the console's own surface, and the key screen, which §5.6 keeps
    // ungated as the way out of the lapse -- so a table that refused one of them
    // fails closed here, at
    // registration, rather than at the operator.
    const withheldScreen: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'licence.forget',
        method: 'forgetLicence',
        command: null,
        flags: [],
        summary: 'a console-owned write nobody ruled on, in the lapse\'s class',
        args: [],
        refusedAfterLapse: true,
      },
    ]
    expect(() => assertReachableSurface(withheldScreen)).toThrow(/licence\.forget/)
    expect(() => assertReachableSurface(withheldScreen)).toThrow(/spawns no command/)
  })

  it('admits the column on a row that does spawn a command', () => {
    // The other half, and the one that keeps the check above from being a ban on
    // the column: an operation that spawns a command and belongs to the refused
    // class is admitted by the same guard. The command here is one the surface
    // already drives, so what the case measures is the column and not the
    // never-table.
    const spawner: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'settings.retire',
        method: 'retireSetting',
        command: 'settings',
        flags: [],
        summary: 'a command-spawning operation a later ruling could refuse',
        args: [],
        refusedAfterLapse: true,
      },
    ]
    expect(() => assertReachableSurface(spawner)).not.toThrow()
  })

  it('refuses the lapse\'s column on a window that drives a row the lapse keeps', () => {
    // The third shape of the same check (SU2b): a row that spawns no command of
    // its own belongs to the refused class **only** through one the lapse refuses
    // (`drivesOperation`), because the window spawns whatever the row it drives
    // spawns and nothing else. A window pointed at a read would be refused after
    // a lapse while every child behind it is one the design keeps -- a capability
    // taken away on a row that grants none -- and a window whose column named no
    // row of the table at all would be admitted with no child to refuse:
    const windowOnARead: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'settings.window',
        method: 'openSettingsWindow',
        command: null,
        flags: [],
        summary: 'a window whose column points at a read a lapse keeps',
        args: [],
        drivesOperation: 'settings.read',
        refusedAfterLapse: true,
      },
    ]
    expect(() => assertReachableSurface(windowOnARead)).toThrow(/settings\.window/)
    expect(() => assertReachableSurface(windowOnARead)).toThrow(/does not take away/)
    // And a window that drives a row which is not on the surface at all: the
    // column names nothing to refuse, so the window would be in the class with
    // every child behind it admitted. The write is taken out of the table, and
    // the real window with it, so the mutation is the only row that carries the
    // column and there is nowhere else for the guard to fail first.
    const windowWithNoWrite: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS.filter(
        (operation) => operation.name !== 'settings.edit' && operation.name !== 'settings.editor.open',
      ),
      {
        name: 'settings.window',
        method: 'openSettingsWindow',
        command: null,
        flags: [],
        summary: 'a window whose column names no row at all',
        args: [],
        drivesOperation: 'settings.edit',
        refusedAfterLapse: true,
      },
    ]
    expect(() => assertReachableSurface(windowWithNoWrite)).toThrow(/settings\.window/)
    expect(() => assertReachableSurface(windowWithNoWrite)).toThrow(/not an operation of this surface/)
  })

  it('refuses a target installation the row\'s own payload does not carry', () => {
    // The lapse gate asks about the installation a refused row acts on, and it
    // reads that installation out of the row's own payload
    // (`installationArgument`, subscriptions plan S6.2). The column therefore has
    // to name a **required `installationName` argument of the same row**, and
    // this guard is why it fails closed at registration: a column pointing at a
    // free-text field would ask the licence store about a string no installation
    // answers for -- the no-key state, which refuses nothing -- so the operation
    // would be *admitted* while the installation it acts on had lapsed, and a
    // column naming no argument of the row at all would hand the gate `undefined`
    // and silently fall back to the active binding, which is the bug the column
    // exists to close.
    const absent: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'settings.retire',
        method: 'retireSetting',
        command: 'settings',
        flags: [],
        summary: 'a refused row naming a target installation it does not take',
        args: [],
        refusedAfterLapse: true,
        installationArgument: 'installation',
      },
    ]
    expect(() => assertReachableSurface(absent)).toThrow(/settings\.retire/)
    expect(() => assertReachableSurface(absent)).toThrow(/installationName/)
    // And the column pointed at an argument that *is* there but is not one: the
    // launch's own task text is the case that matters, because it is free text a
    // renderer chooses and no installation answers for it.
    const mistyped: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'settings.retire',
        method: 'retireSetting',
        command: 'settings',
        flags: [],
        summary: 'a refused row whose target installation is a free-text argument',
        args: [{ key: 'installation', kind: 'launchTask', required: true, why: 'a string, and not a name' }],
        refusedAfterLapse: true,
        installationArgument: 'installation',
      },
    ]
    expect(() => assertReachableSurface(mistyped)).toThrow(/installationName/)
    // An optional argument is the third failure: a payload may leave it out, so
    // the gate would be handed no installation to ask about.
    const optional: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'settings.retire',
        method: 'retireSetting',
        command: 'settings',
        flags: [],
        summary: 'a refused row whose target installation may be left out',
        args: [
          { key: 'installation', kind: 'installationName', required: false, why: 'the installation, when sent' },
        ],
        refusedAfterLapse: true,
        installationArgument: 'installation',
      },
    ]
    expect(() => assertReachableSurface(optional)).toThrow(/installationName/)
  })

  it('admits the target installation on a row that does carry one', () => {
    // The other direction, so the guard above is not a ban on the column: a
    // refused row whose target installation is a required `installationName`
    // argument of its own is admitted by the same check. The console's real row
    // is the launch, and `licence-state.test.ts` pins that it is the only refused
    // row with the column.
    const named: readonly ConsoleOperation[] = [
      ...CONSOLE_OPERATIONS,
      {
        name: 'settings.retire',
        method: 'retireSetting',
        command: 'settings',
        flags: [],
        summary: 'a refused row that names its target installation properly',
        args: [
          { key: 'installation', kind: 'installationName', required: true, why: 'the installation this row acts on' },
        ],
        refusedAfterLapse: true,
        installationArgument: 'installation',
      },
    ]
    expect(() => assertReachableSurface(named)).not.toThrow()
  })

  it('refuses a table with two operations of one name', () => {
    const first = CONSOLE_OPERATIONS[0]
    expect(first).toBeDefined()
    if (first === undefined) return
    expect(() => assertReachableSurface([...CONSOLE_OPERATIONS, first])).toThrow(/appears twice/)
  })

  it('accepts the table the console actually has', () => {
    expect(() => assertReachableSurface(CONSOLE_OPERATIONS)).not.toThrow()
  })
})

// ---------------------------------------------------------------------------
// The argument schemas
// ---------------------------------------------------------------------------

/** RELEASE_KEY is one release box key as the record builds it: a 64-character
 * lowercase hex digest (`coordinator.ReleaseID`, contract §6.22). It is invented
 * here, and the operation's grammar is all that reads it -- whether the record
 * actually holds this box is `src/source/cli.ts`'s membership check, against the
 * graph document that source read. */
const RELEASE_KEY = '03a3b740aae4f8a889a7db9ed9665f6170fc5124121da0634cc2746207ed01df'

/** WELL_FORMED is one accepted payload per operation. The mapped type is why a
 * new operation with no entry here is a compile error, and the table is what
 * keeps the refusal tables honest: a validator that refused everything would
 * pass every test below it. */
const WELL_FORMED: Record<OperationName, Record<string, unknown>> = {
  'live.watch': {},
  'budget.show': { repo: 'acme/app' },
  'spend.report': { by: 'model', since: '7d', until: '2026-10-16', repo: 'acme/app' },
  'runs.list': { repo: 'acme/app', since: '7d', mine: true, pr: 42, all: false },
  // No `--all-users`: the operation has no such key, because the command
  // resolves the view itself (see `CONSOLE_OPERATIONS`' own comment).
  'runs.stats': { since: '7d' },
  // The console's own closed set and not the command's grammar: `7d` is the
  // window the command itself defaults to, and `1d` the one a screen that
  // opens on today asks for. A window outside the set has no key here and is
  // refused by the validator (see the refusal table below).
  'runs.summary': { since: '7d' },
  // No `path`, no `checkout`, no `dir`: the read's directory is the
  // installation's own, and this payload is the whole of what a renderer may
  // say to it (plan GV2.1, constraint C1). `noMerges` is the second of the two
  // booleans the Graph tab sends (IR4 of the console-fixes plan, D3217 as
  // amended), and the well-formed payload carries it as the entry does: `false`
  // below the flag's version floor.
  'plan.status': { all: false, noMerges: false },
  // No `source`: the scope is optional and its absence is the read a screen
  // opens on (`all`), which is the whole of what a renderer may say to this
  // read -- there is no directory, no repository and no id it can name
  // (the graph plan's CG9a).
  'graph.read': {},
  // The scope, and the visibility the tab is in (the graph plan's CG9b). Both
  // are optional: no `source` is the read a screen opens on (`all`), and no
  // `visible` is the poll -- `visible: false` is the one value that stops the
  // child, and it is the only argument on this surface that reaches no word of
  // any argv (`src/main/spawn.ts`).
  'graph.watch': {},
  // The move's two keys and its confirmation (the dependency-graph plan's
  // GV3.2). `node` is a graph document key -- `source:id`, contract §6.22, and
  // the record's own task id is the qualified `<plan>/<task>` (D2111) -- and
  // `toRelease` is one of the record's box keys, a 64-character lowercase hex
  // digest (`coordinator.ReleaseID`), or the empty string for the unassign.
  // There is **no task id, no release name and no `--expect`** here: those three
  // words are the main process's, spelled out of the graph document it read
  // (`src/main/spawn.ts`'s `roadmapMove`), so a renderer has no field for any of
  // them -- which the pin below reads back key by key.
  'roadmap.move': { node: 'coordinator:GV/GV3.2', toRelease: RELEASE_KEY, confirmed: false },
  // The empty payload twice more: the two managed reads take no argument at all
  // either (the managed screens' plan's CM4), so what a renderer may say to them
  // is nothing -- not the project, not a generation and not a day. The project
  // flags are main-process state, not fields here, and the pin over them below
  // refuses every key.
  'managed.status': {},
  'policy.show': {},
  // The empty payload twice more: the project's two enrolment reads take no
  // argument at all either (the repos-management plan's RE5, D2413), so what a
  // renderer may say to them is nothing -- not the project, not a repository
  // name. `status` answers for every repository this project knows when no word
  // is given, which is the read a screen would draw, and the schemas' own loop
  // below refuses every key these rows do not declare, so the command's optional
  // positional stays unreachable from here.
  'repos.ls': {},
  'repos.status': {},
  // The five fields, with the two optional ones left out -- which is the argv
  // rule 11 writes for a launch the operator gave no title and no plan task.
  'run.launch': { installation: 'sandbox', repository: 'acme/app', task: 'do the thing' },
  'run.diagnose': { run: '20261016-121029-4a1b' },
  'run.logs': { run: '20261016-121029-4a1b' },
  'run.logLink': { run: '20261016-121029-4a1b' },
  'secrets.inventory': { scope: 'repo', repo: 'acme/app' },
  'accounts.inventory': { repo: 'acme/app' },
  // The empty payload again: the models read takes no argument at all (console
  // 0.119.0), so there is no key a renderer could fill -- which the pin below
  // reads back as well.
  'models.list': {},
  // The empty payload once more: the settings read takes no argument either
  // (the settings-edit plan's C1), so the command's keys, globs and seven
  // remaining flags are all words no renderer can reach.
  'settings.read': {},
  // The three keys the settings write's schema closes (the settings-edit plan's
  // C3): the subcommand, the key and the operator's own value. **No layer**:
  // it is the read's own `target_layer`, held in the main process and emitted
  // from `argvFor`'s own `settingsEdit` (D1105, D1114), so a renderer has no
  // word for one -- which the pin below reads back, key by key.
  'settings.edit': { op: 'set', key: 'budget.cap_usd', value: '25' },
  'cli.version': {},
  'startup.compatibility': {},
  'installation.current': {},
  'environment.report': {},
  'link.openExternal': { url: 'https://github.com/acme/app/pull/1' },
  // The installation rail (owner's design ruling of 2026-10-25). The project
  // names and the directory are invented, and the directory is absolute -- the
  // grammar decides the shape and nothing else, and whether the CLI ever listed
  // it is the main process's check against its own document.
  'installation.list': {},
  'installation.choose': { project: 'aurora' },
  'installation.checkout': { project: 'aurora', checkout: '/home/operator/src/aurora' },
  'installation.remove': { project: 'aurora' },
  'installation.reveal': { project: 'aurora' },
  'installation.open': {},
  // The licence section's two operations (subscriptions plan S2.7, ED2a). Both
  // take nothing: `licence.read` answers for the installation the main process is
  // driving, so there is no project name a renderer could put in its place, and
  // `licence.editor.open` opens a window rather than carrying anything -- the key
  // is pasted into that window's own field and reaches the store from its top
  // frame, which is the whole of D3549. There is no payload here that could hold
  // a key, and that is the pin.
  'licence.read': {},
  'licence.editor.open': {},
  // The empty payload again: the seat estimate takes no argument at all
  // (subscriptions plan S4.2), so the 90 days the command measures back from
  // and the two tables it prints are its own words -- there is no window, no
  // project and no day here, which the pin below reads back key by key.
  'seats.read': {},
  // The one optional key: the repository a role is asked about (the
  // roles-and-scopes plan's RS7). Absent is the state the view starts in -- the
  // stored pairs and a pattern's matches on this machine -- so the empty payload
  // is well formed, and the value is a canonical `owner/name` rather than the
  // pattern a grant's scope may hold.
  'members.list': { repo: 'acme/app' },
  // The empty payload again (the composite-commands plan's AP8, D1569): the
  // pending-steps read takes no argument at all -- the command is cobra's
  // `NoArgs` and the operation declares no key -- so there is no step name, no
  // key and no project here for a caller to spell.
  'apply.pending': {},
  // The console improvements' nine (AL). The three live reads carry the
  // arguments of their whole-document siblings -- `runs.stream`'s window is
  // required, where `runs.list`'s is optional, because a feed whose window
  // nobody chose is the read a screen must not make on the operator's behalf,
  // and it is the console's own day rather than the command's whole grammar
  // (`RUNS_STREAM_SINCE_WINDOWS`, the pins below) -- and the three reads that
  // take no argument at all take none here either.
  'runs.stream': { since: '24h' },
  'spend.stream': { by: 'model', since: '7d', until: '2026-10-16', repo: 'acme/app' },
  'budget.stream': { repo: 'acme/app', all: false, compute: true },
  'whoami': {},
  'image.catalog.ls': {},
  'recipes.ls': {},
  // The wizard's answers, as the renderer sends them: **an object of the five
  // questions and never a path**. The value here is the payload a screen builds,
  // not the document the child reads -- main adds `version` and serialises it
  // (`setupAnswersValue`, `src/main/ipc.ts`) -- so there is no `version` key
  // here, and a sixth key or a path-shaped answer is refused before a child
  // exists (the pins below).
  'setup.plan': {
    answers: { gcp_project: 'aurora-prod', region: 'europe-west1', name: 'aurora', rigor: 'startup', bake_repos: false },
  },
  // The empty payload: the apply carries nothing at all, because the answers
  // file it hands the child is the one main held when it showed the plan
  // window (AL, D2904). A second answers object here would be a second thing to
  // validate and a second thing to disagree with the window.
  'setup.apply': {},
  // The one key of the settings editor (SU1, D2902): the setting the window is
  // for, a key of the document the settings read answered. The layer and the
  // phase are the main process's, so there is no `layer`, no `phase` and no
  // `value` here -- which the pin below reads back key by key.
  'settings.editor.open': { key: 'budget.cap_usd' },
  // The two halves of the models write (MW1, D2903). The plan carries the four
  // values a renderer may send and nothing else; the apply carries **the same
  // four**, because it is the same write -- what it does not carry is anything
  // the renderer chose at apply time: the argv is the one main built at plan
  // time, and the dry run's own document is what the window showed.
  // The models write's window (ED3, D3536): the four values are typed into the
  // window rather than sent by a renderer, so its payload is empty.
  'models.add.open': {},
  'models.add.plan': {
    id: 'deepseek/deepseek-v4.1-flash',
    route: 'openrouter',
    priceIn: '0.14',
    priceOut: '0.28',
  },
  'models.add': {
    id: 'deepseek/deepseek-v4.1-flash',
    route: 'openrouter',
    priceIn: '0.14',
    priceOut: '0.28',
  },
  // The two halves of the image write (MW2, D2903), read the same way: the plan
  // carries the four values a renderer may send, the two optional ones filled
  // here so that the table has one payload with every key, and the apply carries
  // **the same four** -- the argv is the one main built at plan time, and the
  // dry run's own document is what the window showed. `dockerfile` is the
  // `owner/name:path` the CLI's own `--dockerfile` takes, and the name is the
  // positional behind `--`, so neither is a word a renderer's string could put
  // anywhere else.
  // The image write's window (ED3, D3536), empty for `models.add.open`'s reason.
  'image.add.open': {},
  'image.add.plan': {
    name: 'app',
    dockerfile: 'acme/app:.fugaro/app.Dockerfile',
    tags: 'node,redis',
    description: 'the app image',
  },
  'image.add': {
    name: 'app',
    dockerfile: 'acme/app:.fugaro/app.Dockerfile',
    tags: 'node,redis',
    description: 'the app image',
  },
  // The empty payload again: the orchestrator map takes no argument at all (the
  // console-fixes plan's CG7a, D3221). The map is already one project's whole
  // active set, so there is no scope, no repository and no window here for a
  // caller to spell -- the two project flags are main-process state like every
  // other read's -- which the pins below read back key by key.
  'orchestrator.map': {},
  // The fleet halt (the console-fixes plan's RH, D3530): the empty
  // payload, and it is the operation's whole argument schema rather than a
  // convenience. The project the halt lands in is main's own read of the active
  // installation, the reason is the contract's own word, and the count comes
  // from the `budget.show` row -- so there is no key here to validate, and a
  // payload that named a scope, a repository or a reason would be refused as an
  // undeclared key (the pins below read that back).
  'fleet.halt': {},
  // The whole stage-timing record (the console-fixes plan's GF7, D3715): the
  // second payload of this surface that is an object rather than a scalar (the
  // wizard's answers are the first), and the one
  // whose member sends it positionally -- so the payload **is** the record, and
  // `validateArguments` wraps it under the row's one key rather than reading it
  // off a field. It is validated by `isPerfRecord` and nothing else. `screen`
  // and the stage names are the contract's closed sets, and every number is a
  // whole millisecond or a node count inside the contract's bounds.
  'perf.log': { screen: 'graph', stages: { fetch: 1, transform: 2, layout: 3, render: 4 }, nodes: 10 },
}

const RUN_ID = '20261016-121029-4a1b'

describe('the argument schemas', () => {
  it('accepts the well-formed payload of every operation', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      const decision = validateArguments(operation.name, WELL_FORMED[operation.name])
      expect(decision.ok, `${operation.name}: ${decision.ok ? '' : decision.reason}`).toBe(true)
    }
  })

  it('accepts an absent payload as the empty one, where nothing is required', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      const required = operation.args.filter((spec) => spec.required)
      const decision = validateArguments(operation.name, undefined)
      if (required.length === 0) {
        expect(decision.ok, operation.name).toBe(true)
      } else {
        expect(decision.ok, operation.name).toBe(false)
      }
    }
  })

  it('hands back a frozen object with a null prototype and only declared keys', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      const decision = validateArguments(operation.name, WELL_FORMED[operation.name])
      if (!decision.ok) continue
      expect(Object.isFrozen(decision.args), operation.name).toBe(true)
      expect(Object.getPrototypeOf(decision.args), operation.name).toBeNull()
      const declared = operation.args.map((spec) => spec.key).sort()
      expect(Object.keys(decision.args).sort(), operation.name).toEqual(
        declared.filter((key) => Object.hasOwn(decision.args, key)),
      )
      expect((decision.args as { constructor?: unknown }).constructor, operation.name).toBeUndefined()
    }
  })

  it('declares no key that names a path, a command, a channel or a spawn', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      for (const spec of operation.args) {
        for (const forbidden of ['path', 'dir', 'file', 'command', 'cmd', 'argv', 'channel', 'exec']) {
          expect(spec.key, `${operation.name}.${spec.key}`).not.toBe(forbidden)
        }
      }
    }
  })

  it('keeps every operation within the argument-count bound', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      expect(operation.args.length, operation.name).toBeLessThanOrEqual(MAX_ARGUMENT_KEYS)
    }
  })

  it('gives every argument a kind, a requiredness and a reason', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      expect(operation.summary.length, operation.name).toBeGreaterThan(10)
      for (const spec of operation.args) {
        expect(spec.why.length, `${operation.name}.${spec.key}`).toBeGreaterThan(20)
        expect(typeof spec.required, `${operation.name}.${spec.key}`).toBe('boolean')
      }
    }
  })

  const UNIVERSALLY_REFUSED: readonly (readonly [string, unknown])[] = [
    ['a bare string', 'fugaro:console/live.watch'],
    ['a number', 42],
    ['null', null],
    ['an array', []],
    ['a function', () => 1],
    ['a Date', new Date(0)],
    ['a Map', new Map([['repo', 'acme/app']])],
    ['an own __proto__ key', JSON.parse('{"__proto__":{"repo":"acme/app"}}')],
    ['a replaced prototype', Object.create({ repo: 'acme/app' })],
    ['an own constructor key', { constructor: 'acme/app' }],
    ['an own prototype key', { prototype: 'acme/app' }],
    ['more keys than the bound', Object.fromEntries(Array.from({ length: MAX_ARGUMENT_KEYS + 1 }, (_, i) => [`k${i}`, 1]))],
  ]

  for (const [label, payload] of UNIVERSALLY_REFUSED) {
    it(`refuses ${label}, for every operation`, () => {
      for (const operation of CONSOLE_OPERATIONS) {
        const decision = validateArguments(operation.name, payload)
        expect(decision.ok, `${operation.name} accepted ${label}`).toBe(false)
      }
    })
  }

  it('names the protection key it refused, rather than saying "unknown argument"', () => {
    // The refusal for `__proto__` is the one a reader is most likely to see in a
    // log and least likely to be able to guess: a payload with a prototype key
    // is not a payload with an undeclared key, and the reason says which one it
    // was. Removing the `PROTOTYPE_KEYS` branch would leave `constructor` and
    // `prototype` refused by the "takes no ..." branch and this test failing.
    for (const key of ['__proto__', 'constructor', 'prototype']) {
      const payload = key === '__proto__' ? JSON.parse('{"__proto__":{"repo":"acme/app"}}') : { [key]: 'acme/app' }
      const decision = validateArguments('runs.list', payload)
      expect(decision.ok, key).toBe(false)
      if (decision.ok) continue
      expect(decision.reason, key).toBe(`${key} is never an argument`)
    }
  })

  it('refuses a payload wider than the width bound, by name of the bound', () => {
    const wide = { url: `https://github.com/${'a'.repeat(MAX_PAYLOAD_WIDTH)}` }
    const decision = validateArguments('link.openExternal', wide)
    expect(decision.ok).toBe(false)
    expect(decision.ok === false && decision.reason).toMatch(
      new RegExp(`at most ${MAX_PAYLOAD_WIDTH} characters`),
    )
  })

  it('bounds the width above what the schema’s own per-kind bounds can add up to', () => {
    // The relation, not the number: the width bound must not be able to refuse a
    // payload that every per-kind bound would have accepted. The widest a legal
    // payload can be is one `link` (the largest kind) plus the rest at the
    // largest non-link bound, plus the keys' own names.
    const widestLegal = MAX_URL_LENGTH + (MAX_ARGUMENT_KEYS - 1) * MAX_REPOSITORY_LENGTH
    expect(MAX_PAYLOAD_WIDTH).toBeGreaterThan(widestLegal)
  })

  it('refuses the count-bound payload for the reason that names the bound', () => {
    const payload = Object.fromEntries(
      Array.from({ length: MAX_ARGUMENT_KEYS + 1 }, (_, i) => [`k${i}`, 1]),
    )
    const decision = validateArguments('cli.version', payload)
    expect(decision.ok).toBe(false)
    expect(decision.ok === false && decision.reason).toMatch(/at most 8 arguments/)
  })

  it('never echoes the value it refused, so a refusal cannot be made to repeat a payload', () => {
    const hostile = [
      '/etc/passwd',
      'acme/app‮',
      'budget kill',
      '<script>alert(1)</script>',
      'https://evil.test/​',
    ]
    for (const value of hostile) {
      for (const operation of CONSOLE_OPERATIONS) {
        const decision = validateArguments(operation.name, { repo: value, run: value, url: value })
        expect(decision.ok, `${operation.name} accepted ${value}`).toBe(false)
        if (decision.ok) continue
        expect(decision.reason, value).not.toContain(value)
      }
    }
  })

  it('takes no path, wherever a value goes, for every operation but the rail’s two kinds', () => {
    const paths = ['/etc/passwd', '../../etc/passwd', '/work/repo/fugaro.yaml', 'file:///etc/passwd']
    for (const operation of CONSOLE_OPERATIONS) {
      for (const spec of operation.args) {
        // The rail's two kinds are the two whose subject is a *name the store
        // holds* rather than a value with a grammar of its own:
        //
        //   - `installationCheckout` is a directory by design -- the rail's
        //     "Choose a checkout" -- and the value is one the CLI itself
        //     listed; this grammar checks its shape and membership of that list
        //     is the main process's check against the document it last read
        //     (`picker.ts`; `installations-ipc.test.ts` holds it);
        //   - `installationName` is a bare word, and what keeps a path-shaped
        //     string harmless is the lookup: a name this console holds no
        //     record for is refused before anything else happens.
        // The licence key was the third of these, and it is gone from the table
        // with `licence.save` (ED2a): a paste is not an argument any more, so
        // there is no kind here for a path-shaped value to reach.
        //
        // Each of the two has its own case below rather than a hole here.
        if (spec.kind === 'installationCheckout' || spec.kind === 'installationName') {
          continue
        }
        for (const path of paths) {
          const decision = validateArguments(operation.name, { [spec.key]: path })
          expect(decision.ok, `${operation.name}.${spec.key} accepted ${path}`).toBe(false)
        }
      }
    }
  })

  it('takes a directory for the rail’s checkout kind only when it is absolute, and nothing else', () => {
    // The shape and no more, which is the store's own rule for the field
    // (`isAbsolutePath`): an absolute path is admitted, and whether the CLI ever
    // offered it is decided in the main process against the list it last read.
    for (const path of ['/home/operator/src/aurora', '/tmp/scratch', '/Users/Ann Lee/src/aurora']) {
      expect(validateArguments('installation.checkout', { project: 'aurora', checkout: path }).ok, path).toBe(true)
    }
    for (const path of ['../../etc/passwd', 'file:///etc/passwd', 'src/aurora', '-x', '', '/etc/passwd\u0000']) {
      expect(validateArguments('installation.checkout', { project: 'aurora', checkout: path }).ok, JSON.stringify(path)).toBe(
        false,
      )
    }
  })

  it('takes no command and no flag name, wherever a value goes, for every operation but the three kinds that are a shape', () => {
    const words = ['budget kill', 'run', '--repo', '-x', 'ls -la', 'fugaro run']
    for (const operation of CONSOLE_OPERATIONS) {
      for (const spec of operation.args) {
        // `installationName` is the one kind that is a **bare word**: an
        // installation may be called `run`, and the surface's protection there
        // is not the alphabet but the store -- the name is looked up, and a name
        // this console does not hold is refused (`picker.ts`). Five of the six
        // spellings below are refused by this kind too (a space, a leading `-`),
        // and the case beneath is the one that says which.
        //
        // `licenceKey` is skipped for the reason the case above it gives: its
        // value reaches no argv at all, and the case below pins what its shape
        // check does admit.
        //
        // `settingKey` is skipped for `installationName`'s reason read off the
        // CLI's own registry (D1102): the kind is a key's **shape** and nothing
        // more, so `run` is a key shape this table admits -- and whether the
        // generic path owns a key of that name is the CLI's own allow-list, not
        // this surface's. The case beneath names what the shape does and does
        // not admit, and it reaches the kind through `settings.editor.open`,
        // whose `key` is its only argument: `settings.edit`'s own `key` is
        // masked in this loop by the missing `op`, which is why nothing here
        // noticed the kind before.
        //
        // The plan window's three are skipped for `installationName`'s reason
        // read from the other side (RW, D3534): a plan and a node are **names out
        // of a repository's artifacts** -- `run` is a plan id and a task id, and
        // a plan that vanished whole because one of its ids spelled a command
        // word would hide a graph to protect a control -- so the fence is the
        // pattern (`src/shared/planwindow.ts`) and, for the plan, the set of
        // plans the read discovered. The case beneath the loop pins what the
        // three do admit and what they never do.
        if (
          spec.kind === 'installationName' ||
          spec.kind === 'settingKey' ||
          spec.kind === 'planWindowPlan' ||
          spec.kind === 'planWindowNode' ||
          spec.kind === 'planWindowPage'
        ) {
          continue
        }
        for (const word of words) {
          const decision = validateArguments(operation.name, { [spec.key]: word })
          expect(decision.ok, `${operation.name}.${spec.key} accepted ${word}`).toBe(false)
        }
      }
    }
    // The four words the loop above skips, and this is the whole of what they
    // admit: a bare lower-case word is a plan id, a task id and a token alike --
    // `run` among them -- and every spelling that could be read as a flag, a
    // path or two words is refused by the pattern. The plan word is the one that
    // matters: `../../etc` and `/etc` are not plan ids, so a renderer cannot
    // hand a child a directory to resolve, and the read never joins the word into
    // a path (GW2b).
    for (const key of ['expand', 'node', 'page'] as const) {
      expect(validateArguments('plan.status', { expand: 'run', [key]: 'run' }).ok, key).toBe(true)
    }
    for (const [key, bad] of [
      ['expand', '-x'],
      ['expand', 'ls -la'],
      ['node', 'budget kill'],
      ['node', '--repo'],
      ['page', 'ls -la'],
      ['page', '-x'],
    ] as const) {
      expect(validateArguments('plan.status', { expand: 'a', [key]: bad }).ok, `${key}=${bad}`).toBe(false)
    }
  })

  it('takes a setting key as a shape, and leaves the registry’s own key list to the CLI', () => {
    // The grammar is `SETTINGS_KEY_RE`: lower-case ASCII words joined by dots,
    // with `*` allowed for a glob and no leading `-` -- so the two command-
    // shaped spellings (`-x`, `--repo`) are refused here and a bare word like
    // `run` is admitted, exactly as the `installationName` case above says of
    // its own kind.
    for (const key of ['budget.cap_usd', 'agent.max_budget_usd', 'models.routes', 'run', 'budget.*']) {
      expect(validateArguments('settings.editor.open', { key }).ok, key).toBe(true)
    }
    for (const key of ['--repo', '-x', 'ls -la', 'fugaro run', 'budget kill', '', 'Budget.cap', 'budget..cap']) {
      expect(validateArguments('settings.editor.open', { key }).ok, JSON.stringify(key)).toBe(false)
    }
  })

  it('refuses a path in the wizard’s answers, and a seventh key, before any child exists', () => {
    // The wizard's payload is an **object of the six questions** and never a
    // path (AL, D2904): the only `--answers-file` word this surface ever emits
    // is the literal `-` main writes into the row's argv, so nothing a renderer
    // sends can name a file -- and an answer that *holds* a path is refused
    // here, member by member, before any child exists. The object is rebuilt
    // from the checked members (`setupAnswersValue`), so the string the child
    // reads is main's own serialisation: a member that rode along unchecked
    // would have nowhere to ride.
    const answers = {
      gcp_project: 'aurora-prod',
      region: 'europe-west1',
      name: 'aurora',
      rigor: 'startup',
      bake_repos: false,
    }
    const refused = (payload: unknown): string => {
      const decision = validateArguments('setup.plan', { answers: payload })
      expect(decision.ok).toBe(false)
      return decision.ok ? '' : decision.reason
    }
    // A path-shaped answer, in either separator, and in either of the three
    // questions that are words.
    for (const key of ['gcp_project', 'region', 'name'] as const) {
      expect(refused({ ...answers, [key]: '/etc/passwd' }), key).toContain(key)
      expect(refused({ ...answers, [key]: '..\\..\\etc' }), key).toContain(key)
    }
    // The payload itself is never a path or a string: the member is an object.
    expect(refused('/etc/passwd')).toContain('answers')
    expect(refused('aurora-prod')).toContain('answers')
    // A seventh key -- including the answers file's own `version`, which is
    // main's to add and not a question a renderer answers.
    expect(refused({ ...answers, version: 1 })).toContain('version')
    expect(refused({ ...answers, answers_file: '/tmp/wizard.json' })).toContain('answers_file')
    // A question that is missing is not defaulted: five of the six questions the
    // wizard draws are required here, which is what keeps a half-answered wizard
    // off the child -- `budget` is the sixth and the only one that may be
    // **absent**: an empty field is an answer, and main writes no member for it
    // (D2210).
    expect(refused({ gcp_project: 'aurora-prod' })).toContain('region')
    // The budget is a whole amount inside the alert's own bounds, and nothing
    // else: a string, a fraction and a zero are all refused by name.
    for (const budget of ['100', 2.5, 0, -1, SETUP_BUDGET_MAX + 1, true, null]) {
      expect(refused({ ...answers, budget }), String(budget)).toContain('budget')
    }
    // The two bounds are answers and not refusals: the alert's own range is
    // 1 to 10,000,000 whole units (`schemas/setup-answers.schema.json`).
    for (const budget of [SETUP_BUDGET_MIN, SETUP_BUDGET_MAX, 100]) {
      expect(validateArguments('setup.plan', { answers: { ...answers, budget } }).ok, String(budget)).toBe(true)
    }
    // The two members with a grammar of their own.
    expect(refused({ ...answers, rigor: 'hotfix' })).toContain('poc, startup, pro, critical')
    expect(refused({ ...answers, bake_repos: 'yes' })).toContain('bake_repos')
    expect(refused({ ...answers, name: '' })).toContain('name')
    expect(refused({ ...answers, name: 'a'.repeat(MAX_SETUP_ANSWER_LENGTH + 1) })).toContain('name')
    expect(refused({ ...answers, name: 'au‮bora' })).toContain('name')

    // ...and the well-formed payload is accepted, with main's own document
    // handed back as the string the child reads on its stdin: the six questions
    // and the `version` main added, and nothing the renderer sent.
    const decision = validateArguments('setup.plan', { answers })
    expect(decision.ok).toBe(true)
    const file = decision.ok ? decision.args['answers'] : null
    expect(typeof file).toBe('string')
    expect(JSON.parse(String(file))).toEqual({ version: 1, ...answers })
    // An answered budget is written as a **number** and one the operator left
    // empty is written as no member at all: the CLI's reader takes the absent
    // member as its own default amount (D2212), so the console never writes a
    // zero in its place.
    const withBudget = validateArguments('setup.plan', { answers: { ...answers, budget: 250 } })
    expect(withBudget.ok).toBe(true)
    expect(JSON.parse(String(withBudget.ok ? withBudget.args['answers'] : ''))).toEqual({
      version: 1,
      ...answers,
      budget: 250,
    })

    // **The apply carries no answers at all.** Its own handler hands the child
    // the file main held when it showed the plan window, so a payload here is a
    // payload the operation does not declare -- which is what stops a renderer
    // slipping a second set of answers in between the plan and the apply.
    expect(validateArguments('setup.apply', {}).ok).toBe(true)
    expect(validateArguments('setup.apply', { answers }).ok).toBe(false)
  })

  it('takes a project name for the rail’s name kind only as one word, and never a flag', () => {
    for (const name of ['aurora', 'aurora-2', 'orbit']) {
      expect(validateArguments('installation.choose', { project: name }).ok, name).toBe(true)
    }
    // A leading `-` is a value that changes a command, and every spelling with a
    // space is a second word: both are refused here, which is what leaves `run`
    // -- a legitimate installation name -- the only word of the six above this
    // kind admits.
    for (const name of ['budget kill', 'ls -la', 'fugaro run', '--repo', '-x', '']) {
      expect(validateArguments('installation.choose', { project: name }).ok, JSON.stringify(name)).toBe(false)
    }
  })

  it('licence.save is not an operation', () => {
    // **The pin the whole task is for** (ED2a, D3549): the key never crosses the
    // renderer's IPC, so the operation that carried it as an **argument** is gone
    // -- from this table, from the preload's phone book, and from the handler map
    // the surface registers. The key's own kind went with it: there is no
    // `licenceKey` in `ArgumentKind`, so a later task cannot reintroduce a
    // credential-shaped argument by naming one.
    //
    // Three spellings of the same fact, because a table, a name and a method are
    // three different ways for it to come back:
    const names = CONSOLE_OPERATIONS.map((operation) => operation.name)
    expect(names).not.toContain('licence.save')
    expect(CONSOLE_OPERATIONS.map((operation) => operation.method)).not.toContain('saveLicence')
    // And nothing on this table takes a credential-shaped value at all: the
    // kinds are the closed union, and the one that admitted a key is not in it.
    for (const operation of CONSOLE_OPERATIONS) {
      for (const spec of operation.args) {
        expect(spec.kind as string, `${operation.name}.${spec.key}`).not.toBe('licenceKey')
      }
    }
    // What replaced it takes **no argument**: the key is pasted into the window
    // the operation opens, so there is no payload here for one to be in.
    const editor: ConsoleOperation | undefined = CONSOLE_OPERATIONS.find(
      (operation) => operation.name === 'licence.editor.open',
    )
    expect(editor, 'licence.editor.open is not an operation').toBeDefined()
    expect(editor?.args).toEqual([])
    expect(editor?.command).toBeNull()
    expect(editor?.flags).toEqual([])
    // The read that answers about the key is untouched: this task retires a
    // write's argument, not the section.
    expect(names).toContain('licence.read')
  })

  it('licence.editor.open answers after a lapse', () => {
    // The editor is the lapse's way out, exactly as the key screen it will sit
    // behind is (`docs/lapse-read-only/spec.md`: the key screen is never gated),
    // so it carries no `refusedAfterLapse` and is on no reduced view. Both halves
    // are asserted the way the surface asserts them, from the table itself
    // rather than from a reading of the design: `assertReachableSurface` is what
    // refuses a row in the lapse's class that spawns nothing, and
    // `REDUCED_VIEW_OPERATIONS` is what withholds a view.
    const editor: ConsoleOperation | undefined = CONSOLE_OPERATIONS.find(
      (operation) => operation.name === 'licence.editor.open',
    )
    expect(editor, 'licence.editor.open is not an operation').toBeDefined()
    expect(editor?.refusedAfterLapse).toBeUndefined()
    // A window that drives another row belongs to the refused class only through
    // that row (`drivesOperation`), and this one drives none: what its window
    // writes is the licence store, which is this process's own.
    expect(editor?.drivesOperation).toBeUndefined()
    for (const view of REDUCED_VIEWS) {
      expect(REDUCED_VIEW_OPERATIONS[view], `${view} withholds licence.editor.open`).not.toContain(
        'licence.editor.open',
      )
    }
    // And the table registers, which is the guard above read from the other
    // side: a row that had taken the column while spawning nothing would throw
    // here rather than answer.
    expect(() => assertReachableSurface(CONSOLE_OPERATIONS)).not.toThrow()
  })

  it('answers for the rail’s two kinds exactly as the store’s own validator does', () => {
    // The rail's rows are the picker's own two kinds moved onto this table, and
    // the two validators are two spellings of one rule: `ipc.ts` cannot import
    // `installations.ts` (that module imports this one), so the bounds and the
    // two predicates are written twice, and this is the test that keeps the two
    // spellings one answer. A drift in either direction is a hole: a dashboard
    // more permissive than the store is a value the store then refuses late, and
    // one stricter refuses a name the CLI itself printed.
    expect(MAX_INSTALLATION_NAME_LENGTH).toBe(MAX_INSTALLATION_PROJECT_LENGTH)
    expect(MAX_INSTALLATION_CHECKOUT_LENGTH).toBe(MAX_INSTALLATION_PATH_LENGTH)

    const storeRow = (name: string): Parameters<typeof validateInstallationArguments>[0] => {
      const row = INSTALLATION_OPERATIONS.find((operation) => operation.name === name)
      if (row === undefined) throw new Error(`the store has no ${name} row`)
      return row
    }

    const names = [
      'aurora',
      'orbit',
      'aurora-2',
      'acme/app',
      'run',
      'Aurora',
      '',
      ' ',
      'aurora ',
      'aurora\t2',
      '-x',
      '--project',
      'budget kill',
      'ls -la',
      'aurora\n',
      'aurora\u0000',
      'aurora\u007f',
      'a'.repeat(MAX_INSTALLATION_PROJECT_LENGTH),
      'a'.repeat(MAX_INSTALLATION_PROJECT_LENGTH + 1),
      'a'.repeat(4097),
    ]
    for (const name of names) {
      const here = validateArguments('installation.choose', { project: name }).ok
      const there = validateInstallationArguments(storeRow('choose'), { project: name }).ok
      expect(here, `the two validators disagree about the project ${JSON.stringify(name)}`).toBe(there)
    }

    const checkouts = [
      '/home/operator/src/aurora',
      '/Users/Ann Lee/src/aurora',
      '/tmp/scratch',
      '/',
      'src/aurora',
      '../../etc/passwd',
      'file:///etc/passwd',
      'C:\\Users\\operator\\src\\aurora',
      '-x',
      '',
      '/etc/passwd\u0000',
      `/home/operator/${'a'.repeat(MAX_INSTALLATION_PATH_LENGTH)}`,
      `/home/operator/${'a'.repeat(MAX_INSTALLATION_PATH_LENGTH + 1)}`,
    ]
    for (const checkout of checkouts) {
      const here = validateArguments('installation.checkout', { project: 'aurora', checkout }).ok
      const there = validateInstallationArguments(storeRow('checkout'), { project: 'aurora', checkout }).ok
      expect(here, `the two validators disagree about the checkout ${JSON.stringify(checkout)}`).toBe(there)
    }
  })

  it('refuses a hidden character in a rail name, where the store’s own rule does not', () => {
    // The one asymmetry between the two validators, and it points one way. Every
    // string on this surface refuses a hidden character -- a control character,
    // a C1 control, an invisible format character, a line separator or an
    // unpaired surrogate (`hiddenCharacterReason`, `ipc.ts`) -- because a value
    // that renders as another value must not cross this boundary at all. The
    // store's rule for a project name is about argv safety and does not carry
    // that clause, so a name it holds can be one this surface refuses.
    //
    // That is reachable only from a hand-edited `installations.json`: a project
    // name is 1 to 40 of `a-z`, `0-9` and `-`, starting and ending with a letter
    // or a digit (`config.ProjectNameRE`), so the CLI cannot print one of these
    // and the store cannot hold a name the CLI did not print. Refusing it is the
    // fail-closed direction -- the rail draws the row and the click reports the
    // refusal -- and the test above is what keeps the *other* direction, a
    // dashboard looser than the store, impossible.
    for (const name of ['aurora\u202e', 'aurora\u200b', '\ufeffaurora', 'aurora\u00ad', 'aurora\u2028']) {
      expect(validateArguments('installation.choose', { project: name }).ok, JSON.stringify(name)).toBe(false)
      expect(
        validateArguments('installation.checkout', { project: 'aurora', checkout: `/home/operator/${name}` }).ok,
        JSON.stringify(name),
      ).toBe(false)
    }
  })

  it('refuses a directory in `plan.status`’s payload, and the refusal is this schema’s own key list', () => {
    // **The security claim of plan GV2.1 (constraint C1), as a test.** The plan
    // read is *about* the installation's checkout: the CLI resolves `docs/` from
    // the child's working directory, so a payload that could name a directory
    // would be a renderer choosing what the console reads -- and a document
    // would then describe a tree the operator never chose. The directory is not
    // a key of this schema, and the operation's argv cannot carry one
    // (`src/main/spawn.ts`'s row has no `--dir` and no positional word).
    //
    // The refusal is the key list's and not a rule about paths anywhere: a
    // payload may carry a path on the operation that *means* to take one
    // (`installation.checkout`, the rail's own door), and that control is below.
    // A mutation that added a `path`, `dir`, `checkout` or `cwd` key to
    // `CONSOLE_OPERATIONS['plan.status'].args` makes this case fail on that
    // word, which is what "the console cannot be asked to read a directory it
    // was handed" means as a test rather than as a review.
    for (const key of ['path', 'dir', 'checkout', 'cwd', 'directory', 'docs']) {
      const decision = validateArguments('plan.status', { ...WELL_FORMED['plan.status'], [key]: '/etc' })
      expect(decision.ok, `plan.status accepted a ${key}`).toBe(false)
      // The *reason* is half the claim: a refusal that came from the value's
      // grammar would still pass the line above while the key was there to be
      // filled in with a directory that happened to parse.
      expect(decision.ok ? '' : decision.reason, key).toBe(`plan.status takes no ${key}`)
    }
    // And the whole of what this operation declares, so a key that *is* admitted
    // and that could carry a directory fails here by name rather than needing a
    // reader to notice it above. **The six are `all` and `noMerges` and the plan
    // window's own four** (the second added by IR4 of the console-fixes plan,
    // D3217 as amended; the four by RW, D3534): the screen's own controls and the
    // words of C-WINDOW's grammar, whose three values are held to their patterns
    // below rather than to anything about paths.
    expect(operationFor('plan.status').args.map((spec) => spec.key)).toEqual([
      'all',
      'noMerges',
      'window',
      'expand',
      'node',
      'page',
    ])
    // The near-miss that matters more than the six above: the declared keys, with
    // a path in them. Each is a boolean the argv builder turns into its own flag,
    // and a string here must not become a word.
    expect(validateArguments('plan.status', { all: '/etc' }).ok).toBe(false)
    expect(validateArguments('plan.status', { all: '--all' }).ok).toBe(false)
    expect(validateArguments('plan.status', { noMerges: '/etc' }).ok).toBe(false)
    expect(validateArguments('plan.status', { noMerges: '--no-merges' }).ok).toBe(false)
    // **And the argument is not a door to a word no other row may emit**: the
    // flag it becomes is on the spawn table's own list of flag spellings
    // (`SPAWN_FLAGS`, held in `spawn.test.ts`), so a payload that put a flag name
    // in either key is refused here rather than stringified into an argv.
    expect(validateArguments('plan.status', { all: '--dir', noMerges: '--dir' }).ok).toBe(false)
    // **The window's four, and the same claim about paths.** `window` is a
    // boolean, and `expand`, `node` and `page` are words of C-WINDOW's grammar
    // (`src/shared/planwindow.ts`), so `../../etc` in any of them is refused by
    // the pattern -- there is no path in this payload to be joined into one, and
    // the plan word is resolved among the plans the read discovered (GW2b), never
    // as a path. A page token is the one word here whose alphabet carries `=`.
    expect(validateArguments('plan.status', { window: true }).ok).toBe(true)
    expect(validateArguments('plan.status', { window: '/etc' }).ok).toBe(false)
    expect(validateArguments('plan.status', { expand: 'secrets-brokering/image-secrets' }).ok).toBe(true)
    expect(validateArguments('plan.status', { expand: 'a', node: 'GW2a', page: 'page3=Ab_9' }).ok).toBe(true)
    for (const key of ['expand', 'node', 'page'] as const) {
      for (const bad of ['../etc', 'a/../b', '/etc', '-a', 'a b']) {
        expect(
          validateArguments('plan.status', { expand: 'a', [key]: bad }).ok,
          `${key}=${bad}`,
        ).toBe(false)
      }
    }
    // And the pairing is this schema's: a `node` or a `page` travels only beside
    // its expand, and a payload naming both a window and an expand is refused --
    // they are alternatives, which is what makes the two §5.1 rows two argvs.
    expect(validateArguments('plan.status', { node: 'GW2a' }).ok).toBe(false)
    expect(validateArguments('plan.status', { page: 'page3' }).ok).toBe(false)
    expect(validateArguments('plan.status', { window: true, node: 'GW2a' }).ok).toBe(false)
    expect(validateArguments('plan.status', { window: true, expand: 'a' }).ok).toBe(false)
    // **And `window: false` is the toggle off, not a word of its own**: the row
    // declares the key as a boolean like `all` and `noMerges` (`spawn.ts`), so a
    // payload that sets it false is the plain read -- and one that sets it false
    // beside an expand is the expand, which is the reading `argvFor` gives the
    // same payload.
    expect(validateArguments('plan.status', { window: false }).ok).toBe(true)
    expect(validateArguments('plan.status', { window: false, expand: 'a' }).ok).toBe(true)
    expect(validateArguments('plan.status', { window: false, node: 'GW2a' }).ok).toBe(false)
    // ...and the control, so the refusals above read as this operation's schema
    // rather than as a surface that refuses every path: `installation.checkout`
    // takes one, and its payload is the one place a renderer may spell it.
    expect(
      validateArguments('installation.checkout', {
        project: 'aurora',
        checkout: '/home/operator/src/aurora',
      }).ok,
    ).toBe(true)
  })

  it('pins the two managed reads’ empty schemas, which are the whole of what they may send', () => {
    // **CM4's pair has no argument at all either** (the managed screens' plan,
    // D1472 to D1477 and D1480 and D1481), and here the emptiness carries more
    // than it does for the declarations read: `managed status` and
    // `project policy show` are the Project tab's two ways into a **project**,
    // and a payload that could name one -- or a generation, or a day -- would be
    // naming where this console reads somebody else's node. So the project flags
    // are absent as keys for the reason above twice over, and the pin below
    // refuses every key that could stand in for one.
    for (const name of ['managed.status', 'policy.show'] as const) {
      const operation = operationFor(name)
      expect(operation.args).toEqual([])
      expect(operation.flags).toEqual(['--json'])
      expect(validateArguments(name, WELL_FORMED[name]).ok).toBe(true)
      for (const key of ['project', 'config', 'generation', 'day', 'argv', 'json', 'path', 'command']) {
        const decision = validateArguments(name, { [key]: 'x' })
        expect(decision.ok, `${name} accepted ${key}`).toBe(false)
        expect(decision.ok ? '' : decision.reason).toBe(`${name} takes no ${key}`)
      }
    }
    expect(operationFor('managed.status').command).toBe('managed status')
    // The policy read is the one that omits the installation's caps: `project
    // show` would carry them, and this row must not (`project policy show` is
    // the command whose document is the policy node alone, F18).
    expect(operationFor('policy.show').command).toBe('project policy show')
    expect(CONSOLE_OPERATIONS.map((row) => row.command)).not.toContain('project show')
  })

  it('pins `seats.read`’s empty schema, which is the whole of what it may send', () => {
    // **S4.2's estimate has no argument at all** (the subscriptions plan,
    // D439), and its emptiness is a privacy claim rather than a tidiness one:
    // the count is measured over the installation's own records -- the launcher
    // list, the operator lists, and the run requesters of the last ninety days
    // -- and every one of those is the command's own reading, so a payload that
    // could name a day, a window, a project, a run or a person would be
    // pointing the child at somebody else's records. The ninety days are the
    // command's; no flag moves them. `seats.read` is also a read of the active
    // installation's own config and bucket, which is why its row takes the
    // project flag -- from the screened context and never from a payload
    // (`src/main/spawn.ts`), and the pin below refuses `project` as a key too.
    expect(operationFor('seats.read').command).toBe('seats')
    expect(operationFor('seats.read').flags).toEqual(['--json'])
    expect(operationFor('seats.read').args).toEqual([])
    // The empty payload is accepted, and it is the only accepted payload.
    expect(validateArguments('seats.read', WELL_FORMED['seats.read']).ok).toBe(true)
    for (const key of ['days', 'window', 'since', 'project', 'config', 'run', 'person']) {
      const decision = validateArguments('seats.read', { [key]: 'x' })
      expect(decision.ok, `seats.read accepted ${key}`).toBe(false)
      expect(decision.ok ? '' : decision.reason).toBe(`seats.read takes no ${key}`)
    }
  })

  it('pins `members.list`’s one key, and that it is optional and a repository', () => {
    // **RS7's read is the group's one reachable argv** (the roles-and-scopes
    // plan, roles.md D691(b)): `fugaro user ls --json`, and nothing else under
    // `fugaro user` -- its other five words (`grant`, `revoke`, `add`, `rm`,
    // `offboard`) each change who may do what and each is on the never table.
    // So the claim below is narrower than a schema's and it is the important
    // one: what a renderer may say to this read is **one repository, or
    // nothing**.
    //
    // The two halves of that, both security claims rather than tidiness ones:
    // the **repository** is the canonical `owner/name` this surface's other
    // repository arguments are, so a *pattern* -- which is what a grant's scope
    // holds, and the one shape that would let a caller widen what the read is
    // about -- is refused by `REPOSITORY_RE` before a child exists; and it is
    // **optional**, because the command has a state of its own without it (the
    // stored pairs, and the repositories of this machine a pattern matches), so
    // an absent key is a real state and not an unfilled one. The project flags
    // come from the screened context and never from a payload, which the loop
    // below reads back.
    const operation = operationFor('members.list')
    expect(operation.command).toBe('user ls')
    expect(operation.flags).toEqual(['--json'])
    expect(operation.args.map((spec) => `${spec.key}:${spec.kind}:${String(spec.required)}`)).toEqual([
      'repo:repository:false',
    ])
    // Named and absent are both accepted -- the two states the view has.
    expect(validateArguments('members.list', {}).ok).toBe(true)
    expect(validateArguments('members.list', WELL_FORMED['members.list']).ok).toBe(true)
    for (const key of ['project', 'config', 'member', 'role', 'scope', 'pattern', 'json']) {
      const decision = validateArguments('members.list', { [key]: 'x' })
      expect(decision.ok, `members.list accepted ${key}`).toBe(false)
      expect(decision.ok ? '' : decision.reason).toBe(`members.list takes no ${key}`)
    }
    // A pattern is not a repository: the scope grammar a grant uses
    // (`github/acme/*`) is refused by this kind's own rule.
    for (const value of ['acme/*', 'github/acme/*', 'acme', '*']) {
      const decision = validateArguments('members.list', { repo: value })
      expect(decision.ok, `members.list accepted the pattern ${value}`).toBe(false)
      expect(decision.ok ? '' : decision.reason).toBe('repo must be a repository as owner/name')
    }
  })

  it('pins `settings.edit`’s three keys, which are the whole of what a write may send', () => {
    // **C3's write is the second operation here whose subject is a document**
    // (the settings-edit plan's C3, D1103), so its payload is the whole of what
    // a renderer can influence about the argv: the subcommand, the key and the
    // operator's own value. Nothing else is a key, and each of the three
    // absences is a security claim rather than a tidiness one:
    //
    //   - **no layer** (D1105, D1114). `--layer` is the read's own
    //     `target_layer`, held in this process's copy of the document and
    //     emitted from `argvFor`'s own `settingsEdit`, so no payload can name a
    //     layer -- which is what keeps an edit from being pointed at a layer
    //     the window did not draw;
    //   - **no phase word**: a screen chooses neither `--dry-run`, nor
    //     `--json`, nor a write's (there is none). Those are
    //     `SETTINGS_EDIT_PHASE_WORDS`'
    //     (`src/main/spawn.ts`), decided by the main process from the dry run's
    //     own classification, and the row declares no flag at all -- which is
    //     the one place it differs from every read beside it;
    //   - **no `--repo` in the payload, and no `--add`/`--remove`**. The
    //     argv does carry `--repo <directory>` for a `repo`-layer row (RC80,
    //     L12), but the value is the plan's own directory -- the
    //     installation's recorded checkout, else `privateWorkingDirectory` --
    //     and not a renderer's: this surface names no repository, so a payload
    //     that tried to point the write at a checkout fails on its own word
    //     rather than moving an argv word. A list edit is a form no control on
    //     this surface can choose.
    expect(operationFor('settings.edit').command).toBe('settings')
    expect(operationFor('settings.edit').flags).toEqual([])
    expect(operationFor('settings.edit').args.map((spec) => [spec.key, spec.kind, spec.required])).toEqual([
      ['op', 'settingOp', true],
      ['key', 'settingKey', true],
      ['value', 'settingValue', false],
    ])
    // The refusal is this schema's own key list, by name, so a surface that
    // grew one of these keys fails on that word rather than on a child's error.
    for (const key of [
      'layer',
      'yes',
      'dryRun',
      'json',
      'project',
      'config',
      'dir',
      'repo',
      'add',
      'remove',
      'command',
    ]) {
      const decision = validateArguments('settings.edit', {
        ...WELL_FORMED['settings.edit'],
        [key]: key === 'yes' ? true : 'x',
      })
      expect(decision.ok, `settings.edit accepted a ${key}`).toBe(false)
      expect(decision.ok ? '' : decision.reason, key).toBe(`settings.edit takes no ${key}`)
    }
    // The subcommand is a closed set of two (`src/main/ipc.ts` and `spawn.ts`
    // hold the same two words), because the word decides which subcommand a
    // child runs; the third member of the group, `get`, is a read no screen here
    // needs.
    for (const op of ['get', 'SET', 'set ', '', 0, true, null]) {
      const decision = validateArguments('settings.edit', { op, key: 'budget.cap_usd', value: '25' })
      expect(decision.ok, `settings.edit accepted the subcommand ${JSON.stringify(op)}`).toBe(false)
    }
    // The pairing, which is the surface's own rule and not the child's: an argv
    // that can only fail is one this table must not be able to build, because
    // the failure arrives after a child exists. A `set` carries a value and an
    // `unset` does not -- the empty box on the screen sends the `unset`.
    expect(validateArguments('settings.edit', { op: 'unset', key: 'budget.cap_usd' }).ok).toBe(true)
    expect(validateArguments('settings.edit', WELL_FORMED['settings.edit']).ok).toBe(true)
    const unpaired = validateArguments('settings.edit', { op: 'set', key: 'budget.cap_usd' })
    expect(unpaired.ok).toBe(false)
    expect(unpaired.ok ? '' : unpaired.reason).toBe('value is required to set a setting')
    const paired = validateArguments('settings.edit', { op: 'unset', key: 'budget.cap_usd', value: '25' })
    expect(paired.ok).toBe(false)
    expect(paired.ok ? '' : paired.reason).toBe('value goes with set: unset removes the key')
    // An empty value is refused rather than written: clearing a key is the other
    // subcommand, and an empty string here would be a write of the empty value
    // -- a different thing a run would read.
    const empty = validateArguments('settings.edit', { op: 'set', key: 'budget.cap_usd', value: '' })
    expect(empty.ok).toBe(false)
    expect(empty.ok ? '' : empty.reason).toBe('value must be a value: clearing a key is unset')
    // The key's shape is checked here; its **membership** is the CLI's own
    // allow-list and is deliberately not (D1102), so a key outside it is refused
    // by the child's sentence, which the window shows. A word that is not a
    // dotted key at all is refused before any child exists.
    for (const key of ['budget cap', '--layer', '.', '', 'a..b', 'Budget.Cap', 'budget..cap', 'budget.cap_usd ']) {
      expect(validateArguments('settings.edit', { op: 'set', key, value: '25' }).ok, JSON.stringify(key)).toBe(false)
    }
    // A key the registry does not own, on the other hand, is *accepted here* and
    // refused by the child (D1102): membership is the CLI's own allow-list, and
    // a console that kept a copy of it would be a second authority on which keys
    // are writable. `fugaro.yaml` is the example that keeps the two apart -- it
    // is a dotted lower-case word, so this shape admits it, and no registry owns
    // it, so the child is the one that says no.
    expect(validateArguments('settings.edit', { op: 'set', key: 'fugaro.yaml', value: '25' }).ok).toBe(true)
    // ...and the one value this surface deliberately admits a flag spelling for:
    // `--layer` as a *value* is one argv element behind the `--` terminator
    // (D1104), and it is the case the terminator exists for. A value is not a
    // word of the command, so the alphabet rule that refuses a flag name
    // everywhere else does not apply to it -- `spawn.ts` pins where the
    // terminator goes.
    expect(validateArguments('settings.edit', { op: 'set', key: 'budget.cap_usd', value: '--layer' }).ok).toBe(true)
  })

  it('takes no key it does not declare, for every operation', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      for (const extra of ['path', 'command', 'channel', 'exec', 'spawn', 'shell', 'cwd', 'env']) {
        const decision = validateArguments(operation.name, { ...WELL_FORMED[operation.name], [extra]: 'x' })
        expect(decision.ok, `${operation.name} accepted ${extra}`).toBe(false)
      }
    }
  })

  it('refuses a string carrying a control character, wherever it goes', () => {
    for (const value of ['acme/app\n', 'acme/app\u0000', 'acme/app\r\n', '\u007facme/app']) {
      for (const operation of CONSOLE_OPERATIONS) {
        const decision = validateArguments(operation.name, {
          repo: value,
          run: value,
          by: value,
          scope: value,
          url: value,
        })
        expect(decision.ok, `${operation.name} accepted ${JSON.stringify(value)}`).toBe(false)
      }
    }
  })

  it('refuses a string carrying an invisible format character', () => {
    // Each of these renders as an ordinary string: a bidi override reorders what
    // a repository looks like, a zero-width space makes two different values
    // print identically, a BOM hides at the front of a URL. `new URL` parses the
    // last one happily, which is why this check runs before the parser.
    const invisible = [
      'acme/app‮',
      'acme/app​',
      '﻿acme/app',
      'acme/⁦app',
      'acme­/app',
      'acme⁩/app',
    ]
    for (const value of invisible) {
      for (const operation of CONSOLE_OPERATIONS) {
        const decision = validateArguments(operation.name, { repo: value, run: value, url: value })
        expect(decision.ok, `${operation.name} accepted U+${(value.codePointAt(value.length - 1) ?? 0).toString(16)}`).toBe(false)
      }
    }
  })

  it('refuses an unpaired surrogate', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      const decision = validateArguments(operation.name, { repo: 'acme/\ud800app', url: 'https://github.com/\ud800' })
      expect(decision.ok, operation.name).toBe(false)
    }
  })
})

describe('the roadmap move’s schema (GV3.2)', () => {
  it('is two ids and a boolean, and the ids are held to key grammars', () => {
    // `roadmap.move` is the console's third write (`fugaro coordinator roadmap
    // move <plan>/<task> --to <release|none> --expect <release|none> --json`,
    // contract §6.25). **A renderer names no word of that command line**: `node`
    // is the document key the drawing carries on the row it dragged,
    // `toRelease` is the record's key for the box it was dropped on (or the
    // empty string for the unassign), and `--expect` is no argument here at all
    // -- it is the release the graph document the console last read recorded for
    // the task (`src/main/spawn.ts`'s `expectFlag`).
    expect(operationFor('roadmap.move').command).toBe('coordinator roadmap move')
    expect(operationFor('roadmap.move').flags).toEqual(['--json'])
    expect(operationFor('roadmap.move').method).toBe('moveRoadmapTask')
    // The one column that makes the move a write a lapse takes away, exactly as
    // it takes the launch's and the settings edit's.
    expect(operationFor('roadmap.move').refusedAfterLapse).toBe(true)
    expect(operationFor('roadmap.move').args.map((spec) => [spec.key, spec.kind, spec.required])).toEqual([
      ['node', 'roadmapNode', true],
      ['toRelease', 'roadmapRelease', true],
      ['confirmed', 'flag', false],
    ])
    // **`toRelease` is required and the empty string is a value**: an absent
    // argument would be "the caller said nothing", and the empty string is "the
    // record holds no assignment for this task" (D2114) -- a reading a caller
    // who read the document may state. The word behind it is the main process's
    // (`none`), so the record's own word never comes from a renderer.
    expect(validateArguments('roadmap.move', { node: 'coordinator:plans/x/T1' }).ok).toBe(false)
    expect(validateArguments('roadmap.move', { node: 'coordinator:plans/x/T1', toRelease: '' }).ok).toBe(true)
    // **`confirmed` is `false` by default and the state a caller reaches by
    // forgetting is the one that writes nothing** -- it is the launch's
    // `visible` read the other way round.
    expect(
      validateArguments('roadmap.move', { node: 'coordinator:plans/x/T1', toRelease: '' }).ok &&
        validateArguments('roadmap.move', {
          node: 'coordinator:plans/x/T1',
          toRelease: RELEASE_KEY,
          confirmed: true,
        }).ok,
    ).toBe(true)
    expect(validateArguments('roadmap.move', WELL_FORMED['roadmap.move']).ok).toBe(true)

    // The node key is an **id and not a word**: the grammar is the shape a
    // document key can be, and a payload carrying a space, a newline, a quote or
    // a key of another shape is refused here before any child exists -- the
    // identity of the task is the source's question, asked against the last
    // document it read. (A leading dash is admitted, and it is harmless for the
    // reason the whole value is: it never becomes a word of an argv.)
    for (const node of ['', 'a b', 'a#b', 'a\nb', 'a\u0000b', 'a"b', 'a'.repeat(MAX_ARGUMENT_LENGTH + 1), 7, true, null, ['a']]) {
      const decision = validateArguments('roadmap.move', { node, toRelease: '' })
      expect(decision.ok, `roadmap.move accepted the node ${JSON.stringify(node)}`).toBe(false)
      if (node === '' || node === 'a b' || node === 'a#b' || node === 'a"b') {
        expect(decision.ok ? '' : decision.reason).toBe('node must be a node key of the graph the console last read')
      }
    }
    // ...and the release is the record's opaque key, 64 lowercase hex, or the
    // empty string. `none` -- the CLI's own word for the unassign -- is refused
    // here like any other string: the spelling is the main process's, and a
    // renderer that could name it would be naming a word of an argv.
    for (const toRelease of ['none', RELEASE_KEY.toUpperCase(), RELEASE_KEY.slice(1), `${RELEASE_KEY}0`, 'x', 7, null, {}]) {
      const decision = validateArguments('roadmap.move', { node: 'coordinator:plans/x/T1', toRelease })
      expect(decision.ok, `roadmap.move accepted the release ${JSON.stringify(toRelease)}`).toBe(false)
      if (typeof toRelease === 'string' && toRelease.length <= 64) {
        expect(decision.ok ? '' : decision.reason).toBe('toRelease must be a release key of the record, or empty for no release')
      }
    }
    // The boolean is a boolean: a screen that sent the string would be sending a
    // word, and the flag kind refuses it.
    for (const confirmed of ['true', 1, 'yes', {}, []]) {
      const decision = validateArguments('roadmap.move', {
        node: 'coordinator:plans/x/T1',
        toRelease: RELEASE_KEY,
        confirmed,
      })
      expect(decision.ok, `roadmap.move accepted confirmed=${JSON.stringify(confirmed)}`).toBe(false)
    }
    // The refusal is this schema's own key list, by name: the two words a
    // renderer must not be able to state are the ones the operation does not
    // declare.
    for (const key of ['expect', 'task', 'plan', 'title', 'from', 'to', 'json', 'project', 'config', 'dir', 'repo']) {
      const decision = validateArguments('roadmap.move', { ...WELL_FORMED['roadmap.move'], [key]: 'x' })
      expect(decision.ok, `roadmap.move accepted a ${key}`).toBe(false)
      expect(decision.ok ? '' : decision.reason, key).toBe(`roadmap.move takes no ${key}`)
    }
  })

  it('admits no node key longer than the argv element the move would spell', () => {
    // **The two bounds are one number.** The word a node key selects is the
    // document's own `id`, emitted as the positional, and every argv element is
    // held to `MAX_ARGUMENT_LENGTH` (`src/main/spawn.ts`) -- while the key itself
    // is held to `MAX_ROADMAP_NODE_LENGTH` here. A schema that admitted a longer
    // key would let a person select a task this console then refuses to spell,
    // with a sentence about the value's *alphabet* rather than its length -- so
    // the boundary either side of the guard is pinned here, both ways round: what
    // the schema admits, the guard passes, and one character past it neither
    // does.
    const longest = 'a'.repeat(MAX_ARGUMENT_LENGTH)
    const past = `${longest}a`
    expect(isSafeArgumentValue(longest), 'the guard and this case disagree about the bound').toBe(true)
    expect(validateArguments('roadmap.move', { node: longest, toRelease: '' }).ok).toBe(true)
    expect(isSafeArgumentValue(past)).toBe(false)
    const decision = validateArguments('roadmap.move', { node: past, toRelease: '' })
    expect(decision.ok).toBe(false)
    // And the refusal names the length, because that is the whole of what is
    // wrong with the key: a sentence about the alphabet would be about a value
    // that spells every character of it correctly.
    expect(decision.ok ? '' : decision.reason).toBe(
      `node is longer than ${String(MAX_ARGUMENT_LENGTH)} characters`,
    )
  })
})

describe('the repository argument', () => {
  const cases: readonly (readonly [string, boolean, string])[] = [
    ['acme/app', true, 'the canonical form the CLI produces'],
    ['acme/app/nested', true, 'the CLI allows nested groups'],
    ['acme/app-web', true, 'dots, dashes and underscores are in the grammar'],
    ['acme/app.git', false, 'the CLI strips .git; accepting it would be a second spelling'],
    ['ACME/APP', false, 'the CLI lower-cases; a second spelling is a second identity'],
    ['acme/.git', false, 'a repository that reduces to nothing is not one'],
    ['acme/', false, 'an empty last segment'],
    ['/app', false, 'an empty first segment'],
    ['acme', false, 'no owner'],
    ['a/../b', false, 'a traversal segment'],
    ['a/./b', false, 'a self segment'],
    ['-acme/app', false, 'a leading dash would read as a flag'],
    ['.acme/app', false, 'a leading dot is not a repository name'],
    ['acme/аpp', false, 'a Cyrillic letter is not ASCII'],
    ['acme/app ', false, 'trailing whitespace'],
    ['acme/app\x7f', false, 'a control character'],
  ]

  for (const [value, accepted, why] of cases) {
    it(`${accepted ? 'accepts' : 'refuses'} ${JSON.stringify(value)} (${why})`, () => {
      const decision = validateArguments('runs.list', { repo: value })
      expect(decision.ok).toBe(accepted)
    })
  }

  it('accepts a repository at the length bound and refuses one past it', () => {
    const atBound = `${'a'.repeat(198)}/b`
    const pastBound = `${'a'.repeat(200)}/b`
    expect(atBound).toHaveLength(200)
    expect(validateArguments('runs.list', { repo: atBound }).ok).toBe(true)
    expect(validateArguments('runs.list', { repo: pastBound }).ok).toBe(false)
  })

  it('is required where the command cannot resolve a checkout, and optional elsewhere', () => {
    expect(validateArguments('accounts.inventory', {}).ok).toBe(false)
    expect(validateArguments('accounts.inventory', { repo: 'acme/app' }).ok).toBe(true)
    expect(validateArguments('runs.list', {}).ok).toBe(true)
  })
})

describe('the run id argument', () => {
  const cases: readonly (readonly [string, boolean, string])[] = [
    [RUN_ID, true, 'what task.NewRunID builds'],
    ['20261016-121029-4a1bcdef', true, 'a wider hex tail, if the CLI ever widens it'],
    ['20261016-121029-4a1', false, 'three hex digits'],
    ['20261016-121029', false, 'no hex tail'],
    ['20261016-121029-4A1B', false, 'uppercase hex is not what the CLI writes'],
    ['x20261016-121029-4a1b', false, 'a prefix'],
    [`${RUN_ID}\n`, false, 'a trailing newline'],
    ['20261016_121029_4a1b', false, 'underscores'],
    ['../../etc/passwd', false, 'a path'],
    [`${'a'.repeat(80)}-4a1b`, false, 'past the length bound'],
  ]

  for (const [value, accepted, why] of cases) {
    it(`${accepted ? 'accepts' : 'refuses'} ${JSON.stringify(value.slice(0, 40))} (${why})`, () => {
      const decision = validateArguments('run.diagnose', { run: value })
      expect(decision.ok).toBe(accepted)
    })
  }

  it('is required by the three operations that name a run', () => {
    for (const name of ['run.diagnose', 'run.logs', 'run.logLink'] as const) {
      expect(validateArguments(name, {}).ok, name).toBe(false)
      expect(validateArguments(name, { run: RUN_ID }).ok, name).toBe(true)
      expect(validateArguments(name, { run: 'not-a-run-id' }).ok, name).toBe(false)
    }
  })
})

describe('the day and window arguments', () => {
  const days: readonly (readonly [string, boolean])[] = [
    ['2026-10-16', true],
    ['2028-02-29', true],
    ['2026-02-29', false],
    ['2026-02-30', false],
    ['2026-13-01', false],
    ['2026-00-10', false],
    ['2026-10-00', false],
    ['2026-1-16', false],
    ['20261016', false],
    ['2026-10-16T00:00:00Z', false],
    ['today', false],
    ['', false],
  ]

  for (const [value, accepted] of days) {
    it(`${accepted ? 'accepts' : 'refuses'} the day ${JSON.stringify(value)}`, () => {
      expect(validateArguments('spend.report', { until: value }).ok).toBe(accepted)
    })
  }

  // The two `--since` flags are two different grammars (`reportRange` vs
  // `parseSince`), so there is a table per command and neither is written
  // against the other's: a kind shared between them was wrong in both
  // directions at once -- it refused `12w`, which `report`'s own help
  // advertises, and it admitted `2026-10-16`, which `parseSince` has no branch
  // for. Each row below is a value its own command's parser accepts or refuses.
  const reportWindows: readonly (readonly [string, boolean, string])[] = [
    ['2026-10-16', true, 'a UTC day, reportRange’s date branch'],
    ['30d', true, 'report’s own default'],
    ['12w', true, 'twelve weeks -- advertised in report’s own help'],
    ['3660d', true, 'exactly reportMaxDays'],
    ['522w', true, '3654 days, the last week inside reportMaxDays'],
    ['3661d', false, 'one day past reportMaxDays'],
    ['523w', false, '3661 days, past reportMaxDays'],
    ['0d', false, 'reportRange refuses a count below 1'],
    ['0', false, 'report --since has no “no bound”: 0 falls through to its date parser'],
    ['24h', false, 'report takes days and weeks, not hours'],
    ['90m', false, 'nor minutes'],
    ['7', false, 'a bare number is not a day count'],
    ['-7d', false, 'negative'],
    ['7d ', false, 'a trailing space'],
    ['all', false, 'a word'],
  ]

  for (const [value, accepted, why] of reportWindows) {
    it(`${accepted ? 'accepts' : 'refuses'} the report window ${JSON.stringify(value)} (${why})`, () => {
      expect(validateArguments('spend.report', { since: value }).ok).toBe(accepted)
    })
  }

  // `runs ls --since` is `parseSince` (`internal/cli/runs.go:502`) and this
  // table is read off it rather than invented: the CLI's own `TestParseSince`
  // cases (`7d`, `36h`, `90m`, `0` accepted; `""`, `d`, `-1d`, `7w` refused) are
  // all here, with the two forms the console used to accept and the CLI never
  // did -- **a UTC calendar day** and **a zero window** -- on the refusing side,
  // and the duration branch's own boundary (`1h30m`, `1.5h`, `300ms`, `+5h`)
  // on the accepting one. A form the CLI takes and the console refuses is a
  // read the operator cannot make, so the mirror may not be narrower either.
  const runWindows: readonly (readonly [string, boolean, string])[] = [
    ['0', true, 'parseSince’s own “no bound”'],
    ['7d', true, 'its default, and the first form its help lists'],
    ['36h', true, 'a Go duration in hours'],
    ['90m', true, 'a Go duration in minutes'],
    ['1d', true, 'one day'],
    ['2026-10-16', false, 'parseSince has no date branch: a UTC day is not a runs window'],
    ['12w', false, 'Go durations have no week unit'],
    ['0d', false, 'parseSince refuses a day count below 1'],
    ['0h', false, 'nor a duration of zero'],
    ['0m', false, 'nor zero minutes'],
    ['7', false, 'a bare number is neither a form'],
    ['-7d', false, 'negative'],
    ['7d ', false, 'a trailing space'],
    ['all', false, 'a word'],
    // the rest of its `d` branch
    ['+7d', true, 'strconv.Atoi takes a leading plus'],
    ['007d', true, 'and leading zeros'],
    ['7D', false, 'the suffix is lower-case in parseSince'],
    ['7dd', false, 'one unit'],
    ['7d5h', false, 'the `d` suffix is tried first, so this is not a duration'],
    ['1.5d', false, 'the day count is an integer'],
    // ...and the rest of its duration branch, which is Go’s ParseDuration
    ['1h30m', true, 'a compound duration'],
    ['1.5h', true, 'a fractional one'],
    ['300ms', true, 'milliseconds'],
    ['5s', true, 'seconds'],
    ['1us', true, 'microseconds, as `us`'],
    ['1µs', false, 'U+00B5 is a spelling the spawn alphabet refuses, so the schema refuses it first'],
    ['1μs', false, 'and so is U+03BC'],
    ['+5h', true, 'a leading plus'],
    ['0s', false, 'parseSince refuses a duration of zero however it is spelled'],
    ['0h0m', false, 'including a compound zero'],
    ['0.0s', false, 'and a fractional zero'],
    ['-5h', false, 'negative'],
    ['h', false, 'a unit with no number'],
    ['1h 30m', false, 'a space is not part of the grammar'],
    // ...and its magnitude: ParseDuration refuses a sum past 1<<63-1 ns
    // (`time: invalid duration`), and these were accepted at da86190. Every
    // value below was run through Go's time.ParseDuration to read off the edge.
    ['2562047h', true, 'the last whole hour ParseDuration accepts'],
    ['2562048h', false, 'one hour past int64 nanoseconds'],
    ['+2562048h', false, 'with a plus, too'],
    ['2562047h1h', false, 'the sum overflows, not either term'],
    ['153722867m', true, 'the last whole minute'],
    ['153722868m', false, 'one minute past it'],
    ['2562047.7h', true, 'a fraction under the edge'],
    ['2562047.8h', false, 'and one over it'],
    ['3000000h', false, 'far past it'],
    ['999999999h', false, 'a length bound does not bound the magnitude'],
    ['999999999m', false, 'in minutes either'],
    // ...and its length: the bound is the grammar's longest canonical value,
    // not ten characters (review round 2 of PR 514). Every accepted value below
    // is one Go's parseSince accepts (each was run through it).
    ['1000h30m15s', true, 'eleven characters, well inside the magnitude'],
    ['2562047h47m16.854775807s', true, 'the largest duration ParseDuration accepts, spelled out'],
    ['+2562047h47m16.854775807s', true, 'with a plus: the longest canonical form'],
    ['2562047h47m16.854775808s', false, 'one nanosecond past it: the overflow rule still holds'],
    // ...and its day count: `time.Duration(days) * 24 * time.Hour` wraps past
    // 106751 days (int64 nanoseconds), so parseSince refuses more than that
    // rather than reading a negative window, and the schema refuses it first.
    ['106751d', true, 'the last whole day int64 nanoseconds hold'],
    ['+106751d', true, 'with a plus, too'],
    ['106752d', false, 'one day past it: the duration would wrap negative'],
    ['12345678901d', false, 'an eleven-digit day count Atoi reads but the duration cannot hold'],
    ['9223372036854775807d', false, 'the largest day count Atoi reads'],
    ['9223372036854775808d', false, 'one past it: Atoi refuses, and so does the schema'],
    ['+2562047h47m16.8547758070s', false, 'a surplus fraction digit Go would drop: past the longest canonical form, so the length bound refuses it'],
  ]

  for (const [value, accepted, why] of runWindows) {
    it(`${accepted ? 'accepts' : 'refuses'} the runs window ${JSON.stringify(value)} (${why})`, () => {
      expect(validateArguments('runs.list', { since: value }).ok).toBe(accepted)
    })
  }

  it('refuses a calendar day for runs.list while accepting one for report', () => {
    // The two grammars side by side, because they are one word apart in the
    // schema and a validator that read the wrong one passed both tables above
    // before this pair existed.
    expect(validateArguments('runs.list', { since: '2026-10-16' }).ok).toBe(false)
    expect(validateArguments('spend.report', { since: '2026-10-16' }).ok).toBe(true)
    expect(validateArguments('runs.list', { since: '36h' }).ok).toBe(true)
    expect(validateArguments('spend.report', { since: '36h' }).ok).toBe(false)
  })

  it('gives each command its own window kind, so neither can drift into the other', () => {
    const kindsOf = (name: 'spend.report' | 'runs.list'): readonly string[] =>
      CONSOLE_OPERATIONS.filter((operation) => operation.name === name)
        .flatMap((operation) => operation.args.map((spec) => spec.kind))
        .filter((kind) => kind === 'reportSince' || kind === 'runSince')
    expect(kindsOf('spend.report')).toEqual(['reportSince'])
    expect(kindsOf('runs.list')).toEqual(['runSince'])
  })

  // `runs summary --since` is **the console's own closed set**
  // (`SUMMARY_SINCE_WINDOWS`), and not the command's grammar: the CLI reads
  // `parseSince` here exactly as `runs stats` does, so every form in
  // `runWindows` above is a form the command takes and this surface still
  // refuses. That is the point of the set rather than a gap in it -- the read
  // exists to make a whole-history scan unnecessary, and a window is the one
  // thing about it a renderer chooses -- so the table is two accepted windows
  // and the forms around them, each refused for the reason it is not one of the
  // two.
  const summaryWindows: readonly (readonly [string, boolean, string])[] = [
    ['7d', true, 'the command’s own default, and the window its live counters cover'],
    ['1d', true, 'today, for a screen that opens on the day'],
    ['0', false, 'parseSince’s “no bound” is the whole history by another name'],
    ['30d', false, 'a window the screens do not ask for'],
    ['2d', false, 'nor this one: the set is closed, not a bound'],
    ['36h', false, 'a Go duration is a form of the command and not of this set'],
    ['2026-10-16', false, 'and a UTC day is neither'],
    ['12w', false, 'nor weeks'],
    ['7D', false, 'the set is exact: the spelling is part of the word'],
    [' 7d', false, 'a leading space'],
    ['7d ', false, 'a trailing one'],
    ['', false, 'empty'],
    ['all', false, 'a word'],
    ['--json', false, 'and a flag is not a window'],
  ]

  for (const [value, accepted, why] of summaryWindows) {
    it(`${accepted ? 'accepts' : 'refuses'} the summary window ${JSON.stringify(value)} (${why})`, () => {
      expect(validateArguments('runs.summary', { since: value }).ok).toBe(accepted)
    })
  }

  it('refuses a summary window the command itself takes, which is the set’s whole point', () => {
    // The pair that makes the claim above a fact rather than a coincidence:
    // `36h` is `parseSince`'s, so `runs stats` and `runs ls` both take it, and
    // this operation refuses it before a child exists.
    expect(validateArguments('runs.stats', { since: '36h' }).ok).toBe(true)
    expect(validateArguments('runs.summary', { since: '36h' }).ok).toBe(false)
    expect(validateArguments('runs.summary', { since: '7d' }).ok).toBe(true)
  })

  it('accepts a summary payload with no window at all, because the command has a default', () => {
    // The argument is optional (`required: false`): a caller that sends none
    // gets the command's own `7d`, which is the first window in the set.
    expect(validateArguments('runs.summary', {}).ok).toBe(true)
    expect(validateArguments('runs.summary', { since: '7d' }).ok).toBe(true)
  })

  it('gives the summary its own window kind, so the three `--since`s cannot drift', () => {
    const kinds = CONSOLE_OPERATIONS.filter((operation) => operation.name === 'runs.summary')
      .flatMap((operation) => operation.args.map((spec) => spec.kind))
    expect(kinds).toEqual(['summarySince'])
  })

  // `runs ls --stream --since` is **the console's own closed set**
  // (`RUNS_STREAM_SINCE_WINDOWS`) and not the command's grammar either: `runs
  // ls` reads `parseSince`, so every form in `runWindows` above is a form the
  // command takes and this surface refuses. The live read is where that matters
  // most -- `0` is no lower bound, and on a feed it is every run the
  // installation ever made, one line at a time -- so the set is one window, the
  // day `RUNS_SINCE` reads a run list for, and the same day the whole-document
  // fallback covers.
  const streamWindows: readonly (readonly [string, boolean, string])[] = [
    ['24h', true, 'the console’s own window: the day `RUNS_SINCE` reads a run list for'],
    ['0', false, 'parseSince’s “no bound” is the whole history arriving one line at a time'],
    ['7d', false, 'a window no `runs ls` here is read for, and the set is closed rather than a bound'],
    ['1d', false, 'a day is 24h in this grammar: the set is exact, not a duration comparison'],
    ['36h', false, 'a Go duration is a form of the command and not of this set'],
    ['1h30m', false, 'nor a compound one'],
    ['2026-10-16', false, 'and a UTC day is neither'],
    ['12w', false, 'nor weeks'],
    ['24H', false, 'the set is exact: the spelling is part of the word'],
    [' 24h', false, 'a leading space'],
    ['24h ', false, 'a trailing one'],
    ['', false, 'empty'],
    ['all', false, 'a word'],
    ['--json', false, 'and a flag is not a window'],
  ]

  for (const [value, accepted, why] of streamWindows) {
    it(`${accepted ? 'accepts' : 'refuses'} the stream window ${JSON.stringify(value)} (${why})`, () => {
      expect(validateArguments('runs.stream', { since: value }).ok).toBe(accepted)
    })
  }

  it('refuses a stream window the command itself takes, which is the set’s whole point', () => {
    // The pair that makes the claim above a fact rather than a coincidence:
    // `7d` is `parseSince`'s, so `runs.list` and `runs.summary` both take it,
    // and this operation refuses it before a child exists.
    expect(validateArguments('runs.list', { since: '7d' }).ok).toBe(true)
    expect(validateArguments('runs.stream', { since: '7d' }).ok).toBe(false)
    expect(validateArguments('runs.stream', { since: '24h' }).ok).toBe(true)
    // The set itself, so a second window cannot join it without this line
    // moving: one member, the console's own day, and the table above refuses
    // every other form the command takes.
    expect(RUNS_STREAM_SINCE_WINDOWS).toStrictEqual(['24h'])
  })

  it('requires the stream’s window, where the listing it falls back to defaults it', () => {
    // The one argument of the read that has no default: a feed opened on the
    // command's own window would be a live read whose window nobody chose, and
    // the screen that falls back to `runs.list` passes the same word.
    expect(validateArguments('runs.list', {}).ok).toBe(true)
    expect(validateArguments('runs.stream', {}).ok).toBe(false)
  })

  it('gives the stream its own window kind, so the four `--since`s cannot drift', () => {
    const kinds = CONSOLE_OPERATIONS.filter((operation) => operation.name === 'runs.stream')
      .flatMap((operation) => operation.args.map((spec) => spec.kind))
    expect(kinds).toEqual(['runsStreamSince'])
  })
})

describe('the closed sets', () => {
  const dimensions = ['day', 'week', 'month', 'year', 'repo', 'model', 'person', 'mode']
  for (const value of dimensions) {
    it(`accepts the report dimension ${value}`, () => {
      expect(validateArguments('spend.report', { by: value }).ok).toBe(true)
    })
  }
  for (const value of ['hour', 'Day', 'person ', '', 'repo;model']) {
    it(`refuses the report dimension ${JSON.stringify(value)}`, () => {
      expect(validateArguments('spend.report', { by: value }).ok).toBe(false)
    })
  }

  it('accepts a pull request number and refuses everything that is not one', () => {
    expect(validateArguments('runs.list', { pr: 42 }).ok).toBe(true)
    expect(validateArguments('runs.list', { pr: 1 }).ok).toBe(true)
    for (const value of [0, -1, 1.5, '42', Number.NaN, Number.POSITIVE_INFINITY, 1e9, null]) {
      expect(validateArguments('runs.list', { pr: value }).ok, String(value)).toBe(false)
    }
  })

  it('accepts a runs page size from 1 to the cap, and refuses every other shape', () => {
    // `runs ls --limit N` is an `IntVar` (`internal/cli/runs.go:167`): the digits
    // are what it reads. **`0` is refused here even though the CLI takes it**:
    // zero means "every row of the window", which is what omitting the argument
    // already means, so a payload that asks for it is asking for nothing --
    // and the CLI's own negative branch (`--limit -1`) is the other refusal.
    // The cap is the console's (`RUNS_LIST_MAX_LIMIT`): this surface draws a
    // page, the page exists because the window is expensive, and a renderer
    // that could ask for more rows than the cap is a renderer that could ask
    // for the window.
    expect(validateArguments('runs.list', { limit: 1 }).ok).toBe(true)
    expect(validateArguments('runs.list', { limit: RUNS_LIST_MAX_LIMIT }).ok).toBe(true)
    for (const value of [
      0,
      -1,
      1.5,
      RUNS_LIST_MAX_LIMIT + 1,
      1e21,
      Number.NaN,
      Number.POSITIVE_INFINITY,
      '50',
      true,
      null,
    ]) {
      expect(validateArguments('runs.list', { limit: value }).ok, String(value)).toBe(false)
    }
  })

  it('accepts a run id as the runs cursor, and refuses a flag-shaped or malformed one', () => {
    // `--after RUN-ID` is a cursor over the ids `runs ls --json` itself printed
    // (`runview.Row.run_id`), so the grammar is the run id's and nothing else --
    // a word that would read as a flag (`--watch`), a bare number, a truncated
    // id, an upper-case tail, a path and a whitespace-run word are each refused
    // before a child exists rather than by a spawned CLI's parser.
    expect(validateArguments('runs.list', { after: '20261030-184402-31de' }).ok).toBe(true)
    for (const value of [
      '--watch',
      '--after=20261030-184402-31de',
      '-1',
      '',
      '20261030-184402',
      '20261030-184402-31DE',
      '20261030-184402-31deg',
      'a b',
      'runs ls',
      '/etc/passwd',
      null,
      42,
    ]) {
      expect(validateArguments('runs.list', { after: value }).ok, String(value)).toBe(false)
    }
  })

  it('accepts a boolean for a flag and nothing else', () => {
    expect(validateArguments('runs.list', { mine: true }).ok).toBe(true)
    expect(validateArguments('runs.list', { mine: false }).ok).toBe(true)
    for (const value of ['true', 1, 0, null, {}]) {
      expect(validateArguments('runs.list', { mine: value }).ok, String(value)).toBe(false)
    }
  })

  it('requires the secret inventory to name its scope, and pairs the two halves', () => {
    expect(validateArguments('secrets.inventory', { scope: 'repo', repo: 'acme/app' }).ok).toBe(true)
    expect(validateArguments('secrets.inventory', { scope: 'project-wide' }).ok).toBe(true)
    expect(validateArguments('secrets.inventory', {}).ok).toBe(false)
    expect(validateArguments('secrets.inventory', { repo: 'acme/app' }).ok).toBe(false)
    expect(validateArguments('secrets.inventory', { scope: 'repo' }).ok).toBe(false)
    expect(
      validateArguments('secrets.inventory', { scope: 'project-wide', repo: 'acme/app' }).ok,
    ).toBe(false)
    expect(validateArguments('secrets.inventory', { scope: 'global' }).ok).toBe(false)
  })

  it('refuses the pairs the CLI refuses whatever else is set', () => {
    // `budget show --repo R --all` fails in the CLI (`internal/cli/budget.go:387`)
    // and `runs ls` refuses both `--repo`/`--all` and `--pr`/`--all`
    // (`internal/cli/runs.go:118,121`) before it reads anything else, so the
    // surface must not be able to build those argvs at all: a refusal that
    // arrives after a child has been spawned is the one outcome the schema
    // exists to prevent.
    expect(validateArguments('budget.show', { repo: 'acme/app', all: true })).toEqual({
      ok: false,
      reason: "--repo and --all don't go together",
    })
    expect(validateArguments('runs.list', { repo: 'acme/app', all: true })).toEqual({
      ok: false,
      reason: "--repo and --all don't go together",
    })
    expect(validateArguments('runs.list', { pr: 42, all: true })).toEqual({
      ok: false,
      reason: 'runs ls --pr needs --repo: a pull request number means something only in one repository',
    })
    // The other side of the boundary: either half alone is an argv the CLI
    // accepts, and so is a flag the payload set to `false` -- that is a flag the
    // argv does not carry (`argvFor` emits a boolean only when it is true).
    expect(validateArguments('budget.show', { repo: 'acme/app' }).ok).toBe(true)
    expect(validateArguments('budget.show', { all: true }).ok).toBe(true)
    expect(validateArguments('runs.list', { repo: 'acme/app' }).ok).toBe(true)
    expect(validateArguments('runs.list', { pr: 42 }).ok).toBe(true)
    expect(validateArguments('runs.list', { repo: 'acme/app', all: false }).ok).toBe(true)
    expect(validateArguments('runs.list', { pr: 42, all: false }).ok).toBe(true)
  })

  it('accepts `compute` on `budget show` alone, and a boolean and nothing else', () => {
    // The console half of `budget show --compute` (console 0.115, the Spend
    // caps read): one optional boolean on one row. The CLI admits the flag
    // beside both `--repo` and `--all` (`internal/cli/budget.go`), so the
    // surface admits both pairings -- and refuses neither pair, which is the
    // difference between this key and the two above.
    expect(validateArguments('budget.show', { compute: true }).ok).toBe(true)
    expect(validateArguments('budget.show', { compute: false }).ok).toBe(true)
    expect(validateArguments('budget.show', { repo: 'acme/app', compute: true }).ok).toBe(true)
    expect(validateArguments('budget.show', { all: true, compute: true }).ok).toBe(true)
    for (const value of ['yes', 'true', 1, 0, null, {}, []]) {
      expect(validateArguments('budget.show', { compute: value }).ok, String(value)).toBe(false)
    }
    // No other row gains it, including the two reads whose figures nobody
    // draws: `spend.report` (the rail's and the screen's own curve) and
    // `runs.list`. A key an operation does not declare is refused by name,
    // before a handler sees it and before an argv exists.
    for (const name of ['spend.report', 'runs.list', 'runs.stats', 'live.watch'] as const) {
      expect(validateArguments(name, { compute: true }).ok, name).toBe(false)
    }
    // The prototype keys are refused whatever the row declares, which is the
    // one class of key no schema can admit.
    expect(validateArguments('budget.show', JSON.parse('{"__proto__":{"compute":true}}')).ok).toBe(false)
    expect(validateArguments('budget.show', { constructor: 'yes' }).ok).toBe(false)
  })
})

describe('the spend read’s arguments', () => {
  // Desktop-console plan Task 2.4. The Spend screen's range picker and
  // breakdown switch are wired to `report --json` through the **existing**
  // `runReport` operation, so this task adds no operation, no channel and no
  // flag: it adds three *values* for three fields the table already declares.
  // What follows is the other half of that claim -- that the three fields are
  // closed, that a fourth key is refused, and that no value in them can spell
  // anything on the never-reachable table.

  /** SPEND_KEYS is exactly what `spend.report` declares: the breakdown the
   * switch draws, the range the picker draws, and `--repo`, which the design's
   * allow-list admits on this command and which this screen does not send. */
  const SPEND_KEYS = ['by', 'repo', 'since', 'until']

  it('declares the four keys the screen may send, and drives `report --json` and nothing else', () => {
    const operation = CONSOLE_OPERATIONS.find((one) => one.name === 'spend.report')
    expect(operation).toBeDefined()
    expect(operation?.args.map((spec) => spec.key).sort()).toEqual(SPEND_KEYS)
    expect(operation?.flags).toEqual(['--json'])
    expect(operation?.command).toBe('report')
    expect(operation?.method).toBe('runReport')
    // The argv main builds for the three fields, in the table's own order: the
    // renderer supplies values, never argv.
    expect(
      argvFor(
        'spend.report',
        { by: 'person', since: '12w', until: '2026-10-16' },
        { target: { project: 'fugaro' }, directory: '/tmp' },
      ),
    ).toEqual([
      'report',
      '--json',
      '--by',
      'person',
      '--since',
      '12w',
      '--until',
      '2026-10-16',
      '--project',
      'fugaro',
    ])
  })

  it('accepts the three fields together and refuses a fourth', () => {
    expect(validateArguments('spend.report', { by: 'person', since: '12w', until: '2026-10-16' })).toEqual({
      ok: true,
      args: { by: 'person', since: '12w', until: '2026-10-16' },
    })
    const refused: readonly (readonly [string, Record<string, unknown>])[] = [
      ['--csv, which the design forbids on this command', { by: 'day', csv: true }],
      ['a path', { by: 'day', path: '/etc/passwd' }],
      ['a second repository spelling', { by: 'day', repo: ['acme/app'] }],
      ['a command', { by: 'day', command: 'budget kill' }],
      ['a channel', { by: 'day', channel: 'fugaro:console/spend.report' }],
      ['a spawn', { by: 'day', spawn: 'report' }],
      ['a URL', { by: 'day', url: 'https://example.invalid/' }],
      ['an unknown breakdown', { by: 'hour' }],
      ['a window `report` does not parse', { since: '36h' }],
      ['a day that does not exist', { until: '2026-02-31' }],
      ['a window where a day belongs', { until: '7d' }],
    ]
    for (const [why, payload] of refused) {
      expect(validateArguments('spend.report', payload).ok, why).toBe(false)
    }
  })

  it('cannot reach a row of the never-reachable table through the three fields', () => {
    // The never-reachable table is re-run unchanged (Task 1.2): the fields are
    // values, so the thing to re-check is that no value a control can carry
    // spells a flag the surface must never fix.
    const flags = NEVER_REACHABLE.filter((row) => row.shape === 'flag')
    // `--csv` is the one the design names on this command's own line: `report
    // --json` and never `--csv`, because a second document format is a second
    // parser.
    expect(flags.map((row) => row.value)).toContain('--csv')
    for (const row of flags) {
      // The row is what it always was...
      expect(isNeverReachable({ command: 'report', flags: [row.value] })?.value, row.value).toBe(row.value)
      // ...and no value of the three fields is that flag.
      for (const payload of [{ by: row.value }, { since: row.value }, { until: row.value }]) {
        expect(validateArguments('spend.report', payload).ok, `${row.value} as ${Object.keys(payload)[0]}`).toBe(false)
      }
    }
    expect(() => assertReachableSurface(CONSOLE_OPERATIONS)).not.toThrow()
  })
})

/**
 * SHIPPED_SURFACE is the preload surface written out -- name and method, in the
 * table's order -- and it is the frozen list the plan asks for: it is spelled
 * here rather than read back from `EXPOSED_OPERATIONS`, because a test that
 * compared the table with itself would hold for a table that had just gained a
 * channel. The claim is "these fifty-seven, and no others".
 *
 * Task 2.4 asserted the twelve and said the spend controls widened nothing;
 * Task 3.3 added the thirteenth (`startup.compatibility` / `getCompatibility`,
 * the handshake's answer the renderer gates on); Task 3.4b added the fourteenth
 * (`installation.current` / `getInstallation`, the installation the operator
 * chose, which the header names) and left the other thirteen exactly where they
 * were. **Console L5b added the fifteenth** (`runs.stats` / `statsRuns`, the
 * Spend screen's by-person view -- `runReport` could not carry it, because the
 * document is `runs stats --json` and not `report`) and left the other fourteen
 * exactly where they were. **The owner's design ruling of 2026-10-25 added the
 * last six** -- the installation rail's own operations, `installation.list` and
 * the five that follow it -- and left the other fifteen exactly where they were:
 * the rail's read is the picker's `config list --json` moved onto this surface,
 * and the five writers are the picker's own operations reached from the
 * dashboard's document instead of the picker window's. Read that as a diff
 * against the previous version of this list: six rows, in one place, and no
 * method renamed. **Plan GV2.1 added the twenty-second** (`plan.status` /
 * `planStatus`, the plan graph joined to the runs working on it -- the read
 * L5b's reasoning covers, one command further) and left the other twenty-one
 * exactly where they were. **Bitbucket credentials T1.2 added the twenty-third**
 * (`coordinator.status` / `coordinatorStatus`, the project view's read of the
 * coordinator's stored view -- the first operation here whose document the CLI
 * serves from a store rather than from a live walk) and left the other
 * twenty-two exactly where they were. **The console v2 plan's V2.5.1a added the
 * twenty-fourth** (`run.launch` / `launchRun`, the console's first write and,
 * until the settings-edit plan's C3, the only operation here that was not a
 * read, rule 11) and left the other twenty-
 * three exactly where they were; its part 2b-3b-1 then built the confirmation
 * window into the entry point, so that row's spawn happens on a yes from the
 * window's own top frame and on nothing else. **The coordinator-v2 plan's K2a
 * added the twenty-fifth** (`link.openPullRequest` / `openPullRequest`: the pull
 * request link, built in the main process from three fields and never read out
 * of a document's `url`, D814/D815) and left the other twenty-four exactly where
 * they were. **The coordinator-v2 plan's C3 added the twenty-sixth**
 * (`coordinator.show` / `coordinatorShow`: one pull request as the host has it,
 * the description included, which the stored view drops by design -- D816) and
 * left the other twenty-five exactly where they were. It is the second
 * operation here whose child mints a credential of the host's (`run.launch`
 * below is the first), and the only one whose credential is read-only by
 * construction; it is next to `coordinator.status`
 * in this list because the two are the same subject asked two ways. **The
 * coordinator-v2 plan's C4 added the twenty-seventh** (`coordinator.intents` /
 * `coordinatorIntents`: what the fleet's writers have declared, newest first,
 * D827) and left the other twenty-six exactly where they were. It is the first
 * operation here with no argument at all -- its argv is the row's own words,
 * `--all --json`, and nothing a caller fills -- and it mints nothing of the
 * host's: the read is the caller's own database node. It sits next to `coordinator.status`,
 * which is the same store asked a different question. **Console 0.119.0 added
 * the twenty-eighth** (`runs.summary` / `summaryRuns`, the jobs-free totals
 * read -- the window's runs counted by repository and by state and what they
 * spent, from the budget database and the spend history alone, B4's console
 * half) and left the other twenty-seven exactly where they were. It is next to
 * `runs.stats` because the two are the runs family's reads of what the budget
 * recorded, and it is the second operation here whose whole argv is the row's
 * own words plus one optional window. **Console 0.119.0 also added the
 * twenty-ninth** (`models.list` / `listModels`, the Project tab's read-only
 * models panel -- `fugaro models ls --json`, the owner's ruling of 2026-11-02)
 * and left the other twenty-eight exactly where they were. It is next to
 * `accounts.inventory`, the other read of what a project's own configuration
 * says, and it is the third operation here with no argument at all -- and the
 * first whose command belongs to a group the console may otherwise not touch,
 * which is why its four sibling words are pinned on the never table above.
 * **The settings-edit plan's C1 added the thirtieth** (`settings.read` /
 * `readSettings`, the Project tab's third section -- `fugaro settings --json`,
 * one row per setting with what decides it and which of them the generic path
 * may write) and left the other twenty-nine exactly where they were. It is next
 * to `models.list`, the tab's other read, and it is the fourth operation here
 * with no argument at all: the command's own shape is `settings [KEY|GLOB ...]`,
 * so the positional word it accepts is exactly what this surface must not be
 * able to fill. It is the second operation the reduced mode withholds under
 * `caps` (`REDUCED_VIEW_OPERATIONS` above, and the withheld list below), because
 * the table it draws carries the project's configured caps.
 * **The settings-edit plan's C3 added the thirty-first** (`settings.edit` /
 * `editSetting`: one key set or unset at the layer the read named, after the
 * operator has read the change in the confirmation window -- the console's
 * second write, rule 12) and left the other thirty exactly where they were. It
 * is next to `settings.read`, whose own row names the layer this one writes to,
 * and it is the first operation here whose argv depends on a **phase** the main
 * process decides (the dry run's `--dry-run --json`, a write's nothing at all)
 * rather than on a flag the row fixes -- which is why
 * its `flags` is empty and why its three arguments are the whole of what a
 * renderer may say. **The graph plan's CG9a added the thirty-second**
 * (`graph.read` / `graphRead`: the dependency graph as one versioned document,
 * `fugaro graph --json`, with no checkout needed and one optional scope) and
 * left the other thirty-one exactly where they were. It is next to
 * `plan.status`, the tab's other read of the same picture -- the plan scope is
 * one source of the graph and the checkout's `docs/` is what it reads -- and it
 * is the first operation here whose one argument is held to a **closed grammar
 * and to what a previous answer of the same read listed**: `all`, `coordinator`
 * and an id of the CLI's own shape are the whole of what `src/main/ipc.ts`
 * admits, and `src/source/cli.ts` refuses an id the last document did not name
 * (finding F21). Its `--source` is the first `SPAWN_FLAGS` word that belongs to
 * one command alone. **The managed screens' plan's CM4 added the thirty-third
 * and thirty-fourth** (`managed.status` / `managedStatus` and `policy.show` /
 * `policyShow`: the Project tab's managed state with its audit trail, and the
 * published policy node the project's runs read -- D1472 to D1477 and D1480 and
 * D1481) and left the other thirty-two exactly where they were. They sit next
 * to `coordinator.intents`, the declarations read, because the three are that
 * tab's reads of what the project has stored, and both are operations with **no
 * argument at all**: neither command has a positional word, and the two project
 * flags are main-process state rather than arguments (`takesProject`, rule 3),
 * so the fifth and sixth such operations here are also the first two whose
 * empty schema is the whole of a tab's reach into a project. The first draws a
 * **bounded** subset of the newest audit record -- never `argv` (D1476), and
 * the bound is the command's rather than a screen's, which is its whole value
 * -- and the second is `project policy show` and not `project show`, because
 * only the former omits the installation's caps (F18).
 *
 * **The subscriptions plan's S2.7 added the thirty-fifth and thirty-sixth**
 * (`licence.read` / `readLicence` and `licence.save` / `saveLicence`: the
 * licence section's key entry -- the key the active installation has, as the
 * verifier sees it, and the key the operator pasted) and left the other
 * thirty-four exactly where they were. They are appended here for the reason
 * every row above was. What is new about them is not where they sit but what
 * they are: **the first two operations on this surface that spawn nothing and
 * keep a credential.** The console's own store holds the key
 * (`src/main/licence-store.ts`), the CLI is handed it in its **environment** and
 * never in an argv (S2.1's hand-off, rule 8), and no argument of either
 * operation becomes a word of any command line -- so a reader asking where the
 * key could reach a process's argv finds these two rows and no command.
 *
 * **The graph plan's CG9b added the thirty-seventh** (`graph.watch` /
 * `graphWatch`: the same screen's live feed, `fugaro graph --watch --json`, one
 * whole document per change) and left the other thirty-six exactly where they
 * were. It is next to `graph.read`, of which its argv is one word longer and
 * whose scope argument and admission rule it shares, and it is the second
 * operation on this surface whose child does not end on its own -- `live.watch`
 * is the first -- with the two held to one ceiling by `src/source/cli.ts`
 * (`MAX_LIVE_FEEDS`, four, the graph's counted with the live feed's, H6). Its
 * `--watch` is a word of its `command` rather than a flag of its row, which is
 * what keeps a renderer from being able to turn the stream on or off; and its
 * second argument is the first here that **names no word of any argv at all**
 * (`src/main/spawn.ts`'s `flag: null`): `visible: false` is how the Graph tab
 * says it has gone away, and all the main process can do with it is stop the
 * child.
 *
 * **The dependency-graph plan's GV3.2 added the thirty-ninth** (`roadmap.move` /
 * `moveRoadmapTask`: the Graph screen's drag -- one task of the project's
 * roadmap record into a release box, or out of one, `fugaro coordinator roadmap
 * move <plan>/<task> --to <release> --expect <release> --json`) and left the
 * other thirty-eight exactly where they were. It is next to `coordinator.intents`
 * because the record it writes is the one the Graph draws, and it is the
 * surface's **third write** after V2.5.1a's launch and C3's settings edit. Three
 * things make it unlike the two writes before it. **Its words are the main
 * process's end to end**: a renderer names two *keys* (`node`, `toRelease`) and
 * nothing else, `src/main/ipc.ts` holds each to a grammar, and `src/source/cli.ts`
 * admits only keys the graph document this installation last read listed
 * (finding F21) -- so a key no read listed is refused before a child exists, and
 * the caller cannot spell a task, a release or the compare-and-set into an argv.
 * **It answers a preview and a write both**: `confirmed` is its third argument
 * and the **fourth on this surface that reaches no word of any argv** --
 * `graph.watch`'s `visible` is the third -- so a call without it is the exact
 * command line and no child, and the write is spawned only when its plan builds
 * the line that preview answered. **And its answer is a document rather than a
 * sentence** (`--json`, contract §6.24/§6.25): the request's id and what the
 * record did with it, `applied`, `refused`, `failed` or `pending`.
 *
 * **The roles-and-scopes plan's RS7 added the fortieth** (`members.list` /
 * `listMembers`: the Members view's read of the installation's grants, `fugaro
 * user ls --json`) and left the other thirty-nine exactly where they were. It
 * is appended here for the reason every row above was: what the task added must
 * be visible as a diff. It is next to `licence.read` and `seats.read`, the
 * surface's two other reads of a section rather than of a run, and three things
 * about it are its own:
 *
 *   - **It is the second row here that reaches a command *group* whose other
 *     words are refused** -- `models.list` reached the `models` group first, in
 *     console 0.119.0. `fugaro user` has six subcommands and the console drives
 *     one: `grant`, `revoke`, `add`, `rm` and `offboard` each change who may do
 *     what, and each is on this file's never table as a command and as a word
 *     of `user` -- so `user ls --json` is the group's whole reach, and a second
 *     row under `user` would have to be argued against those five.
 *   - **Its one argument is optional, and the read has a state of its own
 *     without it.** `--repo R` does not filter one answer here, it narrows the
 *     question: without it the document is the installation's stored pairs,
 *     with the repositories of this machine each pattern matches, and with it
 *     the role each person holds in one repository. Optional arguments are not
 *     new -- `plan.status`'s `all` and `graph.read`'s `source` are two, and
 *     `live.watch`, `budget.show`, `runs.list` and `accounts.inventory` each
 *     carry an optional `--repo` too -- but every one of those narrows a list
 *     or a feed this surface already draws, and none of them changes what the
 *     read is about.
 *   - **The word a renderer fills is a repository and never a pattern.** A
 *     grant's *scope* is a pattern, and a pattern is exactly the value that
 *     would widen what the read is about; the `repository` kind refuses one
 *     before a child exists, and the patterns that are stored arrive in the
 *     document.
 *
 * **The composite-commands plan's AP8 added the forty-first** (`apply.pending` /
 * `readPendingSteps`: the pending steps a management command saved for a later
 * `fugaro apply`, `fugaro apply --status --json`) and left the other forty
 * exactly where they were. It is appended here for the reason every row above
 * was: what the task added must be visible as a diff. It sits last, under the
 * Members read, and three things about it are its own:
 *
 *   - **It is the read half of a command whose bare word is a write.** `fugaro
 *     apply` runs the steps a management command saved; `--status` runs none of
 *     them, writes no pending file, keeps no cache and remembers no checkout.
 *     The word is therefore a word of the operation's `command` rather than a
 *     flag this surface fixes (`src/main/spawn.ts`), so nothing a renderer sends
 *     can drop it and reach the chain.
 *   - **It takes no argument at all**, like `seats.read` and `models.list`
 *     above: the command is cobra's `NoArgs`, so there is no field a caller
 *     could fill and no word of the document a renderer interprets as a flag.
 *   - **No screen asks for it yet.** The console's pending-steps panel is the
 *     composite-commands plan's own console task, so this row is the surface's
 *     fence rather than a read the shipped app makes today -- the same direction
 *     the two managed rows stood in between that plan's CM3 and CM4.
 *
 * **The repos-management plan's RE5 added the forty-second and forty-third**
 * (`repos.ls` / `listRepos` and `repos.status` / `reposStatus`: the Project
 * tab's view of what the project has enrolled, and the per-repository doctor
 * that says whether one of them can start a run -- D2413) and left the other
 * forty-one exactly where they were. They are appended here for the reason every
 * row above was, and they are two more rows that reach a command group whose
 * other words are refused: `fugaro project repos add`
 * writes the published allow-list, this machine's `repos:` entry and image
 * mapping, the policy and the repository's job set with its `roles/run.invoker`
 * grant, and `fugaro project repos rm` takes the same stores back and deletes
 * the Cloud Run jobs -- so both are on this file's never table, and `ls --json`
 * and `status --json` are the group's whole reach, which is the claim a reader
 * should check first. Neither takes an
 * argument, and that is the second thing to check: `status` with no word
 * answers for every repository this project knows, which is the read a screen
 * would draw, and a caller that could fill the word could aim the read at a
 * repository this installation does not have. The pair is also the surface's
 * first read whose document **names what is wrong and the one command that puts
 * it right**: the failing rows of `status` carry a `fix`, and several of those
 * are commands this console may not run at all -- the credential one is the
 * owner's. So the rows are drawn, and the fix is handed to the operator as
 * text, exactly as the never table requires.
 *
 * **The console improvements plan's AL added the last nine** -- the forty-fourth
 * to the fifty-second -- and left the other forty-three exactly where they were.
 * They are appended here for the reason every row above was: what the task added
 * must be visible as a diff, and the next task that adds a channel cannot do it
 * quietly. Four things about them are theirs rather than the rows' above.
 *
 *   - **Four are the live form of a read already on this list** (`runs.stream`,
 *     `spend.stream`, `budget.stream` and `whoami`, whose whole-document
 *     siblings are `runs.list`, `spend.report`, `budget.show` and
 *     `members.list`). Each is reached through the mode word in its **command
 *     path** -- `--stream` or `--me` -- rather than through a flag, which is the
 *     shape `graph.watch` established, and each carries exactly the arguments
 *     its sibling declares.
 *   - **`setup.apply` is the surface's fourth write** and the only one of the
 *     nine with `refusedAfterLapse`, which is what makes a lapsed console refuse
 *     it while `setup.plan` -- the same command as a read -- keeps answering.
 *   - **`settings.editor.open` is the one operation of the nine that adds no row
 *     of its own** (`command: null`, `licence.read`'s shape), so the surface's
 *     no-command count goes from eleven to twelve. What it drives is
 *     `settings.edit`'s row and not one of its own, which its row says
 *     (`drivesOperation`) -- that is also why it is in the lapse's class with the
 *     write: the dry run and the write behind the window are that row's children.
 *   - **Every one of them is inert until the CLI release that carries its
 *     flags**: each floor in `src/shared/version.ts` is `null` today, and the
 *     handler behind each refuses in its own flow's words, naming that floor
 *     (`src/main/handlers.ts`, I-OPS) -- **except `settings.editor.open`, whose
 *     handler the console improvements plan's SU2b registered**
 *     (`settingsEditorRunner` in `src/main/index.ts`), because the pencil that
 *     presses it is on screen and a stub behind it would make the Project tab's
 *     only write dead. The
 *     rows are here rather than in a later task because the allow-list is the
 *     thing the whole console spawns through.
 */
const SHIPPED_SURFACE: readonly (readonly [string, string])[] = [
  ['live.watch', 'subscribeLive'],
  ['budget.show', 'showBudget'],
  ['spend.report', 'runReport'],
  ['runs.list', 'listRuns'],
  ['runs.stats', 'statsRuns'],
  ['runs.summary', 'summaryRuns'],
  ['plan.status', 'planStatus'],
  ['graph.read', 'graphRead'],
  // The graph's live feed (the graph plan's CG9b), directly under the read whose
  // argv it is one word longer than -- which is where `EXPOSED_OPERATIONS` puts
  // it, and where the two are read as one screen's pair. It is the surface's
  // second long-lived operation, and the one whose second argument names no word
  // of any argv.
  ['graph.watch', 'graphWatch'],
  ['run.diagnose', 'diagnoseRun'],
  ['run.logs', 'readRunLogs'],
  ['run.logLink', 'runLogLink'],
  ['secrets.inventory', 'listSecrets'],
  ['accounts.inventory', 'listAccounts'],
  ['models.list', 'listModels'],
  ['settings.read', 'readSettings'],
  ['settings.edit', 'editSetting'],
  ['cli.version', 'cliVersion'],
  ['startup.compatibility', 'getCompatibility'],
  ['installation.current', 'getInstallation'],
  ['environment.report', 'environmentReport'],
  ['link.openExternal', 'openExternal'],
  ['installation.list', 'listInstallations'],
  ['installation.choose', 'chooseInstallation'],
  ['installation.checkout', 'setInstallationCheckout'],
  ['installation.remove', 'removeInstallation'],
  ['installation.reveal', 'revealInstallation'],
  ['installation.open', 'openInstallations'],
  // The Coordinator tab's map read (the console-fixes plan's CG7a, D3221), in
  // the preload table's own order: `fugaro orchestrator map --json` sits where
  // that screen's v2 reads used to. It is a read
  // with no argument at all -- the whole argv is the row's own words and the
  // installation's two -- and it is behind `ORCHESTRATOR_MAP_CLI_FLOOR`
  // (`src/shared/version.ts`), because the command it spawns is registered from
  // `ee/` and no release carries it yet.
  ['orchestrator.map', 'orchestratorMap'],
  // The record's move (the dependency-graph plan's GV3.2), appended for the
  // reason every row above was: what the task added must be visible as a diff.
  // It is the surface's **third write**, the first whose two caller-named
  // arguments are ids of a document the console read rather than words a caller
  // spells, and the fourth argument here that reaches no word of any argv.
  ['roadmap.move', 'moveRoadmapTask'],
  ['managed.status', 'managedStatus'],
  ['policy.show', 'policyShow'],
  // The project's enrolled repositories (the repos-management plan's RE5,
  // D2413), appended for the reason every row above was: what the task added
  // must be visible as a diff. They are two more rows here that reach a command
  // group whose other words are refused, as `models.list` and `user ls` do --
  // `project repos add` writes the published allow-list, this machine's config
  // and a repository's own cloud resources, `project repos rm` takes the same
  // stores back and deletes its Cloud Run jobs, and both are on `src/main/
  // ipc.ts`'s never table, so `ls --json` and `status --json` are the group's
  // whole reach. Neither takes an argument: `status` answers for every
  // repository when it names none, which is the read a screen would draw, and a
  // caller that could fill the word could aim the read at a repository this
  // installation does not have.
  ['repos.ls', 'listRepos'],
  ['repos.status', 'reposStatus'],
  ['run.launch', 'launchRun'],
  // The licence section's two (subscriptions plan S2.7; ED2a renamed the
  // second), appended for the reason every row above was: what the task added
  // must be visible as a diff, and the next task that adds a channel cannot do
  // it quietly. They are the first two rows here whose operation spawns nothing
  // and keeps a credential -- the editor's row is the window the key is pasted
  // into, and the key crosses no channel of this table (D3549).
  ['licence.read', 'readLicence'],
  ['licence.editor.open', 'openLicenceEditor'],
  // The seat estimate (subscriptions plan S4.2), appended for the reason every
  // row above was: what the task added must be visible as a diff. It is the
  // surface's one read whose subject is a contract pricing rule rather than a
  // running thing -- a count of people -- and it is not withheld in a reduced
  // mode, because its document carries no dollar of any kind.
  ['seats.read', 'readSeats'],
  // The Members view's read (the roles-and-scopes plan's RS7), appended for the
  // reason every row above was. It is one of the two rows here whose command is
  // a word of a group this console otherwise may not touch at all -- the other
  // is `models.list` -- and its one argument, the repository a role is asked
  // about, is optional.
  ['members.list', 'listMembers'],
  // The pending-steps read (the composite-commands plan's AP8), appended for the
  // reason every row above was. It is the read half of a command whose bare word
  // is the chain (`fugaro apply`): `--status` is a word of the row's command
  // path, and the operation takes no argument. No screen asks for it yet -- the
  // pending-steps panel is that plan's own console task -- so the row is the
  // surface's fence rather than a read the shipped app makes.
  ['apply.pending', 'readPendingSteps'],
  // **The console improvements' nine** (the console improvements plan, AL),
  // appended for the reason every row above was: what the task added must be
  // visible as a diff, and the next task that adds a channel cannot do it
  // quietly. They are five reads of what the installation and the project
  // already have (the run list's live form, the caller's own role, the image
  // catalog, the recipes and the wizard's plan), the spend and caps reads' live
  // forms, the console's **fourth write** (`setup.apply`, the only one of the
  // nine with `refusedAfterLapse`) and the settings editor's window -- the one
  // operation of the nine whose `command` is `null`. Every one of them is inert
  // until the CLI release that carries its flags, which is why the floors in
  // `src/shared/version.ts` are `null` and the real handler behind each (I-OPS's
  // `src/main/handlers.ts`) refuses in its own flow's words.
  ['runs.stream', 'streamRuns'],
  ['spend.stream', 'streamSpend'],
  ['budget.stream', 'streamBudget'],
  ['whoami', 'whoAmI'],
  ['image.catalog.ls', 'listImageCatalog'],
  ['recipes.ls', 'listRecipes'],
  ['setup.plan', 'planSetup'],
  ['setup.apply', 'applySetup'],
  ['settings.editor.open', 'openSettingsEditor'],
  // The models write's two halves (MW1, D2903), appended for the reason every
  // row above was: what the task added must be visible as a diff. They are the
  // surface's **fifth and sixth writes**, and the only two of them whose command
  // word the never table refuses outright: `models.add.plan` and `models.add`
  // are the `models add` command row's and the `add` argv row's named
  // exceptions, and a third operation driving that word is refused.
  // **The models write's window** (ED3, D3536), appended for the reason every
  // row above was: what the task added must be visible as a diff. It is
  // `settings.editor.open`'s shape one group over -- `command: null` and
  // `drivesOperation: 'models.add'`, so the surface's no-command count goes from
  // eleven to thirteen -- and it spawns nothing itself: the entry form, the dry
  // run and the write behind it are `models.add.plan`'s and `models.add`'s own
  // children, which is why it is in the lapse's class with the write.
  ['models.add.open', 'openModelsAdd'],
  ['models.add.plan', 'planModelsAdd'],
  ['models.add', 'addModel'],
  // The image write's two halves (MW2, D2903), appended for the reason every
  // row above was: what the task added must be visible as a diff. They are the
  // same two rows one group over, and they are the surface's **seventh and
  // eighth writes** -- `models.add.plan`'s own comment above is where the
  // `except` on their never rows is read, and it is the same exception: a third
  // operation driving `image add` is refused.
  // **The image write's window** (ED3, D3536), `models.add.open`'s shape one
  // group over, and the surface's fifty-fourth row: `command: null`,
  // `drivesOperation: 'image.add'`, and nothing spawned by the operation itself.
  ['image.add.open', 'openImageAdd'],
  ['image.add.plan', 'planImageAdd'],
  ['image.add', 'addImage'],
  // The Coordinator tab's map read (the console-fixes plan's CG7a, D3221),
  // appended for the reason every row above was: what the task added must be
  // visible as a diff. It is a read with no argument at all -- the whole argv is
  // the row's own words and the installation's two -- and it is behind
  // `ORCHESTRATOR_MAP_CLI_FLOOR` (`src/shared/version.ts`), because the command
  // it spawns is registered from `ee/` and no release carries it yet.
  // The fleet halt (the console-fixes plan's RH, D3530), appended for the reason
  // every row above was: what the task added must be visible as a diff. It takes
  // no argument -- the handler closes over no payload -- and it is the
  // surface's one kill, which the never table's `budget kill` row excepts by
  // this row's own name.
  ['fleet.halt', 'haltFleet'],
  // The perf log (the console-fixes plan's GF7, D3715), appended for the reason
  // every row above was: what the task added must be visible as a diff. It is
  // the surface's fifteenth no-command operation -- the write is main's own, so
  // it spawns no child and is no row of the exact-argv allow-list -- and its one
  // argument is the whole stage-timing record the screens time, the second payload
  // of this surface that is an object rather than a scalar (after the wizard's
  // answers).
  ['perf.log', 'logPerf'],
]

/**
 * surfaceOffences returns, for a proposed surface, the reasons it is not the
 * one this console ships. It is a function over a list rather than a loop in
 * the test for the same reason `dynamicCodeOffences` above is: the test below
 * hands it the mutations directly, so "adding a channel fails a test" is a fact
 * this file demonstrates instead of a property a reader has to take on trust.
 */
export function surfaceOffences(proposed: readonly (readonly [string, string])[]): readonly string[] {
  const found: string[] = []
  const names = proposed.map(([name]) => name)
  if (new Set(names).size !== names.length) found.push('a name appears twice')
  if (proposed.length !== SHIPPED_SURFACE.length) {
    found.push(`${proposed.length} rows, and this console ships ${SHIPPED_SURFACE.length}`)
  }
  for (const [name, method] of SHIPPED_SURFACE) {
    const row = proposed.find(([candidate]) => candidate === name)
    if (row === undefined) found.push(`${name}: not on the surface at all`)
    else if (row[1] !== method) found.push(`${name}: on ${row[1]}, not on ${method}`)
  }
  for (const [name] of proposed) {
    if (!SHIPPED_SURFACE.some(([candidate]) => candidate === name)) {
      found.push(`${name}: a channel this console does not ship`)
    }
  }
  return found
}

describe('the frozen list of operations the preload exposes', () => {
  it('is exactly these fifty-seven, with `spend.report` on `runReport`, the handshake on `getCompatibility` and the rail on `listInstallations`', () => {
    expect(EXPOSED_OPERATIONS).toEqual(SHIPPED_SURFACE)
    expect(surfaceOffences(EXPOSED_OPERATIONS)).toEqual([])
    expect(Object.isFrozen(EXPOSED_OPERATIONS)).toBe(true)
    // The table and the preload are the same length, which is the runtime half
    // of the two-way test at the top of this file: an operation added to
    // `CONSOLE_OPERATIONS` with no row here fails *that* test, and a row here
    // with no operation fails this one.
    expect(CONSOLE_OPERATION_NAMES).toHaveLength(EXPOSED_OPERATIONS.length)
  })

  it('fails, naming the row, when a channel is added, removed or changed', () => {
    // The mutation controls for the list above. A checker that refused
    // everything would pass every one of these and be worthless, so the
    // unmutated surface is asserted clean first.
    expect(surfaceOffences(SHIPPED_SURFACE)).toEqual([])

    // A fifty-eighth channel: what each task added must stay one row, and the
    // next task that adds a read cannot do it quietly.
    const nextChannel = surfaceOffences([...SHIPPED_SURFACE, ['fleet.report', 'fleetReport']])
    expect(nextChannel).toContain('fleet.report: a channel this console does not ship')
    expect(nextChannel).toContain('58 rows, and this console ships 57')

    // A write verb, which the allow-list forbids outright: it is refused here
    // for the same reason, one step earlier than `assertReachableSurface`.
    expect(surfaceOffences([...SHIPPED_SURFACE, ['runs.cancel', 'cancelRun']])).toContain(
      'runs.cancel: a channel this console does not ship',
    )

    // This task's own row, deleted and then renamed: the test the task asks
    // for, named for the row rather than for the list.
    const withoutTheNewRow = surfaceOffences(
      SHIPPED_SURFACE.filter(([name]) => name !== 'startup.compatibility'),
    )
    expect(withoutTheNewRow).toContain('startup.compatibility: not on the surface at all')
    expect(withoutTheNewRow).toContain('56 rows, and this console ships 57')
    expect(
      surfaceOffences([
        ...SHIPPED_SURFACE.filter(([name]) => name !== 'startup.compatibility'),
        ['startup.compatibility', 'getCompatibilty'],
      ]),
    ).toContain('startup.compatibility: on getCompatibilty, not on getCompatibility')

    // And a name listed twice, which the real table refuses as well
    // (`an operation appears twice`).
    expect(surfaceOffences([...SHIPPED_SURFACE, ['cli.version', 'cliVersion']])).toContain(
      'a name appears twice',
    )
  })

  it('is frozen, and hands the window a bridge with the fifty-seven methods and nothing else', () => {
    // The bridge the window is handed: the fifty-seven methods and the names,
    // with no `invoke`, no channel and no method of its own.
    const bridge = createConsoleBridge(fakeRenderer())
    expect(Object.keys(bridge).sort()).toEqual(
      ['operations', 'version', ...SHIPPED_SURFACE.map(([, method]) => method)].sort(),
    )
    expect(Object.isFrozen(bridge)).toBe(true)
  })
})

describe('the one URL-shaped argument', () => {
  const cases: readonly (readonly [string, boolean, string])[] = [
    ['https://github.com/acme/app/pull/1', true, 'a GitHub pull request'],
    ['https://bitbucket.org/acme/app/pull-requests/2', true, 'a Bitbucket pull request'],
    ['https://console.cloud.google.com/logs/query', true, 'the Cloud console'],
    ['http://github.com/acme/app', false, 'plain http'],
    ['javascript:alert(1)', false, 'a javascript URL'],
    ['file:///etc/passwd', false, 'a file URL'],
    ['data:text/html,<script>alert(1)</script>', false, 'a data URL'],
    ['//github.com/acme/app', false, 'a protocol-relative URL'],
    ['github.com/acme/app', false, 'no scheme at all'],
    ['https://user:pass@github.com/acme/app', false, 'credentials in the URL'],
    ['https://github.com:8443/acme/app', false, 'a port'],
    ['https://github.com.evil.test/acme/app', false, 'a host that merely ends in the allowed one'],
    ['https://evil.test/acme/app', false, 'a host off the allow-list'],
    ['https://GITHUB.COM/acme/app', true, 'the parser lower-cases the host, so this is github.com'],
    ['https://github.com/‮repo', false, 'a bidi override in the path'],
    ['', false, 'nothing'],
  ]

  for (const [value, accepted, why] of cases) {
    it(`${accepted ? 'accepts' : 'refuses'} ${JSON.stringify(value)} (${why})`, () => {
      const decision = validateArguments('link.openExternal', { url: value })
      expect(decision.ok).toBe(accepted)
    })
  }

  it('refuses a URL past the length bound before it parses anything', () => {
    const long = `https://github.com/${'a'.repeat(3000)}`
    const decision = validateArguments('link.openExternal', { url: long })
    expect(decision.ok).toBe(false)
    expect(decision.ok === false && decision.reason).toMatch(/longer than/)
  })

  it('hands the handler the parsed URL that was validated, not the string that was sent', () => {
    // The input has to be one whose *parsed* form differs from what was sent, or
    // this test cannot tell the two apart. The first spelling used here,
    // `https://github.com/acme/app?#f`, is returned byte-identical by the WHATWG
    // parser, so asserting it proved nothing about which one reaches the
    // handler. An upper-case host and a `..` segment do not survive the parser
    // unchanged, and `validateExternalUrl` returns `url.href`
    // (`src/main/window.ts`), which is what the handler opens.
    const sent = 'https://GitHub.COM/acme/app/../other'
    const decision = validateArguments('link.openExternal', { url: sent })
    expect(decision.ok).toBe(true)
    if (!decision.ok) return
    expect(decision.args['url']).toBe('https://github.com/acme/other')
    expect(decision.args['url']).not.toBe(sent)
    expect(typeof decision.args['url']).toBe('string')
  })

  it('is the only operation that takes a URL', () => {
    for (const operation of CONSOLE_OPERATIONS) {
      for (const spec of operation.args) {
        if (spec.kind === 'link') expect(operation.name).toBe('link.openExternal')
      }
    }
  })
})

describe('the schema as a whole', () => {
  it('never hands a handler a key its operation does not declare', () => {
    const sources = Object.entries(WELL_FORMED)
    for (const operation of CONSOLE_OPERATIONS) {
      for (const [source, payload] of sources) {
        const decision = validateArguments(operation.name, payload)
        if (!decision.ok) continue
        for (const key of Object.keys(decision.args)) {
          expect(
            operation.args.some((spec) => spec.key === key),
            `${operation.name} accepted ${key} from ${source}`,
          ).toBe(true)
        }
      }
    }
  })

  it('throws on an operation name that is not in the table', () => {
    // A name no screen would ever add, so this test cannot be satisfied by the
    // very mutation the rest of the file exists to catch: with `budget.kill` as
    // the unknown name -- which is what this said first -- adding `budget.kill`
    // to the table would have made *this* test pass and hidden the mutation
    // behind it.
    expect(() => validateArguments('nope.not.an.operation' as OperationName, {})).toThrow(
      /not a console operation/,
    )
  })
})

// ---------------------------------------------------------------------------
// The handshake's answer on the wire (desktop-console plan Task 3.3)
// ---------------------------------------------------------------------------
//
// `startup.compatibility` carries a value this console built itself, so the
// interesting questions are not about a hostile document: they are (a) that the
// check accepts exactly what the handshake produces, (b) that a *mutated* store
// -- a mode typo, a view id that is not a withheld view, a `hidden` list that no
// longer agrees with the mode -- answers the console's own refusal sentence
// instead of a value the renderer would gate on, and (c) that the check and the
// renderer's own copy of it (`src/renderer/app.ts`'s `compatibilityFrom`) reach
// the same verdict on the same value, because two implementations that drifted
// would be two policies: main answering a compatibility the renderer refuses.

/** theHandshakeRan is one value per band of `classifyCliVersion`, plus the
 * refusal it builds for a line it cannot read: what the console actually puts
 * in the store at startup. */
const theHandshakeRan: readonly CliCompatibility[] = [
  classifyCliVersion('0.8.1'),
  classifyCliVersion('0.7.4'),
  classifyCliVersion('0.9.0'),
  classifyCliVersion('0.5.9'),
  classifyCliVersion('dev-abc1234'),
  classifyCliVersion('fugaro version 0.8.1'),
  classifyCliVersion(''),
]

/** REDUCED_HANDSHAKE and SUPPORTED_HANDSHAKE are the two shapes the fields
 * below are mutated from: a `reduced` answer that withholds all three views,
 * and an `ok` one that withholds none. Between them they are every pair the
 * mode/hidden check has to tell apart. */
const REDUCED_HANDSHAKE = classifyCliVersion('0.9.0')
const SUPPORTED_HANDSHAKE = classifyCliVersion('0.8.1')

describe("the handshake's answer on the wire", () => {
  it('accepts every value the handshake itself produces, and answers an equal fresh copy', () => {
    for (const compatibility of theHandshakeRan) {
      // Equal, and **not** the same object: the answer is rebuilt from the
      // checked fields (round 2 of the review -- returning the input let an
      // unchecked key ride along), and it is equal field for field, so the
      // rebuild normalises nothing the renderer gates on.
      const inMain = readStoredCompatibility(compatibility)
      const inRenderer = compatibilityFrom({ ok: true, data: compatibility })
      expect(inMain, compatibility.skew).toEqual(compatibility)
      expect(inMain, compatibility.skew).not.toBe(compatibility)
      expect(Object.isFrozen(inMain), compatibility.skew).toBe(true)
      expect(inRenderer, compatibility.skew).toEqual(compatibility)
      expect(inRenderer, compatibility.skew).not.toBe(compatibility)
      expect(Object.isFrozen(inRenderer), compatibility.skew).toBe(true)
    }
    // The refusal the handshake builds for a read that failed carries its
    // `because`, and both checks keep it.
    const unreadable = unreadableCompatibility('the console could not find a fugaro to read')
    expect(readStoredCompatibility(unreadable)).toEqual(unreadable)
    expect(compatibilityFrom({ ok: true, data: unreadable })).toEqual(unreadable)
    // The table is not vacuous: it holds all three modes, so the checks above
    // are not "everything is `ok`".
    expect(new Set(theHandshakeRan.map((compatibility) => compatibility.mode))).toEqual(
      new Set(['ok', 'reduced', 'refused']),
    )
    expect(REDUCED_HANDSHAKE.mode).toBe('reduced')
    expect(REDUCED_HANDSHAKE.hidden).toEqual([...REDUCED_VIEWS])
    expect(SUPPORTED_HANDSHAKE.mode).toBe('ok')
    expect(SUPPORTED_HANDSHAKE.hidden).toEqual([])
  })

  it('refuses a stored value that is not a compatibility, without repeating it', () => {
    const refusals: readonly (readonly [string, unknown])[] = [
      ['null', null],
      ['undefined', undefined],
      ['a string', 'ok'],
      ['a number', 7],
      ['an array', [REDUCED_HANDSHAKE]],
      ['an empty object', {}],
      ['a mode this console does not have', { ...REDUCED_HANDSHAKE, mode: 'observer' }],
      ['a mode that is not a string', { ...REDUCED_HANDSHAKE, mode: 1 }],
      ['an empty skew', { ...REDUCED_HANDSHAKE, skew: '' }],
      ['a skew that is not a string', { ...REDUCED_HANDSHAKE, skew: 3 }],
      ['a console version that is not a string', { ...REDUCED_HANDSHAKE, consoleVersion: 8.5 }],
      ['a floor that is not a string', { ...REDUCED_HANDSHAKE, floor: null }],
      ['a cli version that is neither a string nor null', { ...REDUCED_HANDSHAKE, cliVersion: 0.7 }],
      ['a supported list that is not an array', { ...REDUCED_HANDSHAKE, supported: '0.7' }],
      ['a supported list with a number in it', { ...REDUCED_HANDSHAKE, supported: ['0.7', 8] }],
      ['a hidden list that is not an array', { ...REDUCED_HANDSHAKE, hidden: 'spend' }],
      [
        'a view id that is not a withheld view',
        { ...REDUCED_HANDSHAKE, hidden: ['spend', 'treasury'] },
      ],
      ['the same view twice', { ...REDUCED_HANDSHAKE, hidden: ['spend', 'spend', 'caps', 'kill'] }],
      ['an `ok` mode beside a list that withholds a view', { ...REDUCED_HANDSHAKE, mode: 'ok' }],
      [
        'a supported mode beside a list that withholds one',
        { ...SUPPORTED_HANDSHAKE, hidden: [...REDUCED_VIEWS] },
      ],
      [
        'a refused mode beside an empty list',
        { ...classifyCliVersion('0.5.9'), hidden: [] },
      ],
      ['a plain object with an inherited mode', Object.create(REDUCED_HANDSHAKE)],
      ['a date', new Date(0)],
      ['a because that is a number', { ...unreadableCompatibility('x'), because: 7 }],
      ['a because that is an object', { ...unreadableCompatibility('x'), because: { treasury: 1 } }],
      ['a because that is undefined', { ...unreadableCompatibility('x'), because: undefined }],
      ['an empty because', { ...unreadableCompatibility('x'), because: '' }],
      ['an overlong because', unreadableCompatibility(`treasury ${'x'.repeat(300)}`)],
      ['a because on a value that is not unreadable', { ...REDUCED_HANDSHAKE, because: 'treasury' }],
      ['an overlong cli version', { ...REDUCED_HANDSHAKE, cliVersion: `0.9.0${'0'.repeat(300)}` }],
      ['an overlong skew', { ...REDUCED_HANDSHAKE, skew: 'x'.repeat(300) }],
    ]
    for (const [why, value] of refusals) {
      // The renderer's copy refuses the same values, with its own sentence.
      expect(compatibilityFrom({ ok: true, data: value }).because, why).toBe(RENDERER_UNREADABLE)
      const refused = readStoredCompatibility(value)
      expect(refused.mode, why).toBe('refused')
      expect(refused.skew, why).toBe('unreadable')
      expect(refused.because, why).toBe(COMPATIBILITY_UNREADABLE)
      // The value's own words never reach the refusal: the sentence is the
      // console's constant, and it is what a screen draws.
      expect(JSON.stringify(refused), why).not.toContain('treasury')
      expect(refused.hidden, why).toEqual([...REDUCED_VIEWS])
    }
  })

  it('drops every key it did not check, so nothing unchecked rides along', () => {
    // The reviewer's case: a store that carried the raw line beside the
    // checked fields. The answer is rebuilt, so the key -- and its escape
    // sequence -- is not on the wire and not in the gate.
    const carrying = {
      ...REDUCED_HANDSHAKE,
      rawStdout: '\u001b[31m0.9.0\u001b[0m <h1>treasury</h1>',
      get loud(): string {
        return 'treasury'
      },
    }
    for (const answered of [
      readStoredCompatibility(carrying),
      compatibilityFrom({ ok: true, data: carrying }),
    ]) {
      expect(answered.mode).toBe('reduced')
      expect(Object.keys(answered).sort()).toEqual(
        ['cliVersion', 'consoleVersion', 'floor', 'hidden', 'mode', 'skew', 'supported'],
      )
      expect(JSON.stringify(answered)).not.toContain('\u001b')
      expect(JSON.stringify(answered)).not.toContain('treasury')
      // The arrays are copies too: mutating the input's afterwards changes
      // nothing the gate reads.
      expect(answered.hidden).not.toBe(REDUCED_HANDSHAKE.hidden)
      expect(answered.supported).not.toBe(REDUCED_HANDSHAKE.supported)
    }
  })

  it('holds the renderer’s own check to the same verdict, value for value', () => {
    const values: readonly unknown[] = [
      ...theHandshakeRan,
      null,
      'ok',
      [],
      {},
      { ...REDUCED_HANDSHAKE, mode: 'observer' },
      { ...REDUCED_HANDSHAKE, hidden: ['spend', 'treasury'] },
      { ...REDUCED_HANDSHAKE, mode: 'ok' },
    ]
    let refusals = 0
    for (const value of values) {
      const inMain = readStoredCompatibility(value)
      const inRenderer = compatibilityFrom({ ok: true, data: value })
      const why = JSON.stringify(value) ?? 'undefined'
      expect(inRenderer.mode, why).toBe(inMain.mode)
      expect(inRenderer.skew, why).toBe(inMain.skew)
      if (inMain.because === undefined) {
        // A value both sides read -- including the handshake's own `refused`
        // mode, which is a verdict about the CLI and not an unreadable value:
        // both answer the same fields.
        expect(inRenderer, why).toEqual(inMain)
        continue
      }
      // A value neither side could read: each refuses with its own sentence,
      // and neither carries the value. The renderer's copy is not the main
      // process's message, which is what keeps one mutation from being both
      // failures.
      refusals += 1
      expect(inRenderer.because, why).toBe(RENDERER_UNREADABLE)
      expect(inMain.because, why).toBe(COMPATIBILITY_UNREADABLE)
    }
    // Neither half is vacuous: the table reaches both verdicts, so a checker
    // that refused everything (or accepted everything) fails here.
    expect(refusals).toBeGreaterThan(0)
    expect(refusals).toBeLessThan(values.length)
  })

  it('answers through the handler, and refuses for a store that has not answered', async () => {
    const handler = startupCompatibility(() => SUPPORTED_HANDSHAKE)
    // The handler takes the operation's validated arguments, which for this
    // operation are none: what it is handed changes nothing.
    expect(await handler({})).toEqual(SUPPORTED_HANDSHAKE)
    expect(await handler({ mode: 'ok' })).toEqual(SUPPORTED_HANDSHAKE)

    // A store mutated under the handler answers the console's refusal, not the
    // mutation -- this is the case the check exists for.
    const mutated = startupCompatibility(() => ({ ...REDUCED_HANDSHAKE, hidden: ['spend', 'kill'] }))
    const refused = (await mutated({})) as CliCompatibility
    expect(refused.mode).toBe('refused')
    expect(refused.because).toBe(COMPATIBILITY_UNREADABLE)

    // A store that has not answered yet -- startup has not finished -- throws
    // synchronously, and `registerConsoleHandlers`' `dispatch` catches that
    // exactly as it catches a rejected promise.
    const before = startupCompatibility(() => {
      throw new Error('the handshake has not answered yet')
    })
    expect(() => before({})).toThrow(/has not answered yet/)

    // And the whole way out, which is the shape a renderer sees: the reply is a
    // refusal rather than a rejection, and the answer itself arrives unchanged.
    const { bridge } = wiredConsole({ 'startup.compatibility': handler })
    expect(await bridge.getCompatibility()).toEqual({ ok: true, data: SUPPORTED_HANDSHAKE })
    const failing = wiredConsole({ 'startup.compatibility': before })
    const reply = await failing.bridge.getCompatibility()
    expect(reply.ok).toBe(false)
    expect(reply.ok ? '' : reply.reason).toContain('has not answered yet')
  })

  it('declares no argument, so a renderer has nothing to name', () => {
    const row = CONSOLE_OPERATIONS.find((operation) => operation.name === 'startup.compatibility')
    expect(row).toBeDefined()
    expect(row?.args).toEqual([])
    expect(row?.flags).toEqual([])
    expect(validateArguments('startup.compatibility', { mode: 'ok' }).ok).toBe(false)
    expect(validateArguments('startup.compatibility', undefined).ok).toBe(true)
  })
})

// ---------------------------------------------------------------------------
// The registrar: the surface is complete, and it validates before it calls
// ---------------------------------------------------------------------------

describe('the registrar', () => {
  it('registers one listener per operation, on the operation channel and no other', () => {
    const ipcMain = recordingIpcMain()
    registerConsoleHandlers(ipcMain, stubHandlers())
    expect([...ipcMain.channels].sort()).toEqual(
      CONSOLE_OPERATIONS.map((operation) => channelForOperation(operation.name)).sort(),
    )
  })

  it('validates before the handler: a malformed payload never reaches it', async () => {
    const seen: unknown[] = []
    const { ipcMain } = wiredConsole({
      'runs.list': (args) => {
        seen.push(args)
        return {}
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('runs.list'))
    expect(listener).toBeDefined()
    const reply = (await listener?.(consoleEvent(), { repo: '../../etc/passwd' })) as ConsoleReply
    expect(reply.ok).toBe(false)
    expect(reply.ok === false && reply.reason).toMatch(/repo/)
    expect(seen).toEqual([])
  })

  it('hands the handler nothing but the validated arguments', async () => {
    let received: unknown
    const { ipcMain } = wiredConsole({
      'runs.list': (args) => {
        received = args
        return { runs: [] }
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('runs.list'))
    const reply = await listener?.(consoleEvent(), { repo: 'acme/app', mine: true })
    expect(reply).toEqual({ ok: true, data: { runs: [] } })
    expect(received).not.toBeUndefined()
    expect(Object.getPrototypeOf(received)).toBeNull()
    expect(Object.isFrozen(received)).toBe(true)
    expect(Object.keys(received as object).sort()).toEqual(['mine', 'repo'])
  })

  it('answers a refusal, not a rejection, when a handler throws', async () => {
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error('the CLI is not installed')
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = await listener?.(consoleEvent(), {})
    expect(reply).toEqual({ ok: false, reason: 'the CLI is not installed' })
  })

  it('answers a refusal, not an empty answer, when a handler throws something odd', async () => {
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw { toString: () => 'not an Error' }
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
    expect(reply.ok).toBe(false)
    expect(reply.ok === false && typeof reply.reason).toBe('string')
  })

  it('bounds a handler’s own message, whatever length it is', async () => {
    // Design section 6.3 wants the CLI's own sentence; a CLI sentence is short,
    // and a handler that threw with a megabyte in it must not be able to put a
    // megabyte in the renderer through a reply the renderer is entitled to
    // trust. This is the `answerReason` half of the bound, on the widest input
    // a handler can produce.
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error('x'.repeat(4 * 1024 * 1024))
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
    expect(reply.ok).toBe(false)
    if (reply.ok) return
    expect(reply.reason.length).toBeLessThanOrEqual(MAX_REPLY_REASON_LENGTH)
    expect(reply.reason.length).toBeGreaterThan(0)
    expect(reply.reason.endsWith('…')).toBe(true)
  })

  it('keeps an absolute path in a handler’s message and leaves the rest as written', async () => {
    // The operator's own directories are the remedy a refusal names (D3213, ID6):
    // the CLI's sentence is shown verbatim, and a path in it is a path a screen
    // would print. The renderer's `sanitizeRefusal` is where a secret is masked.
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error('open /home/user/.fugaro/secrets.yaml: permission denied')
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
    expect(reply.ok).toBe(false)
    if (reply.ok) return
    expect(reply.reason).toContain('/home/user/.fugaro/secrets.yaml')
    expect(reply.reason).toEqual('open /home/user/.fugaro/secrets.yaml: permission denied')
  })

  it('keeps a refusal naming /Users/ana/repo as it is', async () => {
    // ID6's own case: the path the operator recognises stays, so the refusal
    // still names the repository it is about.
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error('refused: /Users/ana/repo is not a checkout of this project')
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
    expect(reply.ok).toBe(false)
    if (reply.ok) return
    expect(reply.reason).toContain('/Users/ana/repo')
    expect(reply.reason).not.toContain('<path>')
  })

  // A path is not only ever preceded by a space or a quote. Go's own errors put
  // one straight after a colon (`open:/...` in a wrapped error), Markdown puts
  // one in backticks, a list puts one in brackets, and a URL can carry one as
  // `file://`. Each of these spellings is drawn as written now (D3213, ID6).
  it.each([
    ['after a colon', 'open:/Users/dimi/.config/fugaro/projects/belong.yaml: permission denied'],
    ['in brackets', 'refused [/Users/dimi/.config/fugaro/a]'],
    ['as a file URL', 'cannot load file:///Users/dimi/x'],
    ['after a semicolon', 'x;/etc/passwd'],
    ['as a Windows drive after a colon', 'dir:C:\\Users\\dimi'],
    ['in backticks', 'see `/Users/dimi/x` for details'],
    ['in angle brackets', 'wrote </Users/dimi/x>'],
  ])('keeps a path %s in a handler’s message', async (_label, message) => {
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error(message)
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
    expect(reply.ok).toBe(false)
    if (reply.ok) return
    expect(reply.reason, message).toBe(message)
  })

  it('leaves a web URL in a message whole, rather than redacting from its //', async () => {
    const sentence = 'see https://github.com/acme/app/pull/12 for the run'
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error(sentence)
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    expect(await listener?.(consoleEvent(), {})).toEqual({ ok: false, reason: sentence })
  })

  it('cuts a long message on a character boundary, never inside a surrogate pair', async () => {
    // `slice` cuts UTF-16 code units: a cut that lands between the two halves
    // of an emoji puts an unpaired surrogate on the wire, which is not text.
    for (const pad of [MAX_REPLY_REASON_LENGTH - 3, MAX_REPLY_REASON_LENGTH - 2, MAX_REPLY_REASON_LENGTH - 1]) {
      const { ipcMain } = wiredConsole({
        'cli.version': () => {
          throw new Error(`${'a'.repeat(pad)}\u{1F600}\u{1F600}tail`)
        },
      })
      const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
      const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
      expect(reply.ok).toBe(false)
      if (reply.ok) return
      expect(reply.reason.length).toBeLessThanOrEqual(MAX_REPLY_REASON_LENGTH)
      expect(reply.reason, String(pad)).not.toMatch(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/)
      expect(reply.reason.endsWith('…')).toBe(true)
    }
  })

  it('drops bidi overrides and zero-width characters from a refusal', async () => {
    // The validator refuses these in an *argument*; a handler's message is the
    // other half of the wire, and a right-to-left override in it makes a screen
    // show a sentence other than the one that was sent.
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error('refused \u202Egnp.exe\u202C and \u200Bhidden\u2066x\u2069\uFEFF\u00AD done')
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
    expect(reply.ok).toBe(false)
    if (reply.ok) return
    expect(reply.reason).not.toMatch(/[\u00AD\u061C\u180E\u200B-\u200F\u202A-\u202E\u2060-\u2064\u2066-\u2069\uFEFF]/)
    expect(reply.reason).toBe('refused gnp.exe and hiddenx done')
  })

  it('answers an unpaired surrogate in a message with text, not with half a character', async () => {
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error('bad \uD800 and \uDC00 end')
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
    expect(reply.ok).toBe(false)
    if (reply.ok) return
    expect(reply.reason).not.toMatch(/[\uD800-\uDFFF]/)
  })

  it('keeps a refusal to one line and drops control characters', async () => {
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error('the CLI said\n\u001b[31mno\u001b[0m\r\nand again')
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    const reply = (await listener?.(consoleEvent(), {})) as ConsoleReply
    expect(reply.ok).toBe(false)
    if (reply.ok) return
    expect(reply.reason).not.toMatch(/[\u0000-\u001f\u007f-\u009f]/)
    expect(reply.reason).toBe('the CLI said [31mno [0m and again')
  })

  it('leaves an ordinary refusal sentence exactly as the handler wrote it', async () => {
    // The control for the three tests above: the bound must not touch a message
    // of the shape the CLI actually produces, or design section 6.3's "the CLI's
    // sentence, verbatim" would be quietly lost.
    const sentence = '--since "x": use a date (YYYY-MM-DD), a number of days (30d) or weeks (12w), at most 3660 days'
    const { ipcMain } = wiredConsole({
      'cli.version': () => {
        throw new Error(sentence)
      },
    })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    expect(await listener?.(consoleEvent(), {})).toEqual({ ok: false, reason: sentence })
  })

  it('checks the surface before it registers anything', () => {
    // The registration body, as written: `assertReachableSurface` on the *real*
    // table, before the first `ipcMain.handle` call. `assertReachableSurface` is
    // tested above with a mutated table, and this is what says registration
    // consults it -- removing the call, or moving it after the handlers are on
    // the channels, fails here.
    const source = codeOnly('main/ipc.ts')
    const start = source.indexOf('export function registerConsoleHandlers')
    expect(start).toBeGreaterThan(-1)
    const body = source.slice(start, source.indexOf('\n}', start))
    const guard = body.indexOf('assertReachableSurface(CONSOLE_OPERATIONS)')
    const firstHandle = body.indexOf('ipcMain.handle(')
    expect(guard).toBeGreaterThan(-1)
    expect(firstHandle).toBeGreaterThan(guard)
  })

  it('refuses to build a surface with a handler missing', () => {
    const handlers: Record<string, ConsoleHandler> = { ...stubHandlers() }
    delete handlers['budget.show']
    expect(() => registerConsoleHandlers(recordingIpcMain(), handlers as ConsoleHandlers)).toThrow(
      /budget.show has no handler/,
    )
  })

  it('registers every channel in the table and ignores a handler that is not an operation', () => {
    // The control for the missing-handler test above: a table that is fine
    // registers, and a stray key in the handler object changes nothing -- the
    // surface is the table, not the object.
    const ipcMain = recordingIpcMain()
    registerConsoleHandlers(ipcMain, stubHandlers({ 'budget.kill': () => ({}) }))
    expect(ipcMain.channels).toHaveLength(CONSOLE_OPERATIONS.length)
  })

  it('carries a document through, unchanged, from handler to renderer', async () => {
    const document = { budget: { caps: { daily_usd: 20 }, kill: { project: false } } }
    const { bridge } = wiredConsole({ 'budget.show': () => document })
    const reply = await asCallable(bridge.showBudget)({})
    expect(reply).toEqual({ ok: true, data: document })
    expect(reply.ok && reply.data).toBe(document)
  })
})

// ---------------------------------------------------------------------------
// The sender gate: a message from anywhere but the console's own top frame
// ---------------------------------------------------------------------------

/**
 * FORGED_EVENTS is one event per way a message can arrive from somewhere other
 * than the console's own top frame, each of them an event Electron really
 * delivers: a subframe, a document on another origin (another window's
 * webContents is that case -- what makes it not the console is its frame, not
 * its id), a host that merely looks like the console's, and a frame or a
 * webContents whose top frame has gone away. Each row changes exactly one field
 * of `consoleEvent()`, which is what makes each of these tests a test of one
 * check. Why the webContents *id* is not among the fields checked is in
 * `isConsoleSender`'s own comment.
 *
 * The last three are about the event's *shape* rather than its contents, which
 * is the half a type cannot enforce at runtime: what arrives on a channel is
 * whatever the sender's process sent, so `isConsoleSender` checks the fields it
 * reads instead of trusting the annotation.
 */
const FORGED_EVENTS: readonly (readonly [string, unknown])[] = [
  [
    'a subframe of the console’s own document',
    { senderFrame: { url: APP_ENTRY_URL }, sender: { mainFrame: { url: APP_ENTRY_URL } } },
  ],
  [
    'a document on another origin',
    (() => {
      const frame = { url: 'https://evil.test/index.html' }
      return { senderFrame: frame, sender: { mainFrame: frame } }
    })(),
  ],
  [
    'a host that merely starts with the console’s own',
    (() => {
      const frame = { url: 'app://console.evil.test/index.html' }
      return { senderFrame: frame, sender: { mainFrame: frame } }
    })(),
  ],
  [
    'a port on the console’s own host',
    (() => {
      const frame = { url: 'app://console:1234/index.html' }
      return { senderFrame: frame, sender: { mainFrame: frame } }
    })(),
  ],
  [
    'credentials in front of the console’s own host',
    (() => {
      const frame = { url: 'app://user@console/index.html' }
      return { senderFrame: frame, sender: { mainFrame: frame } }
    })(),
  ],
  [
    'a file:// document',
    (() => {
      const frame = { url: 'file:///work/repo/console/src/renderer/index.html' }
      return { senderFrame: frame, sender: { mainFrame: frame } }
    })(),
  ],
  [
    'a webContents whose main frame is gone',
    { senderFrame: { url: APP_ENTRY_URL }, sender: { mainFrame: null } },
  ],
  ['a frame that has gone away', { senderFrame: null, sender: { mainFrame: null } }],
  ['no sending frame at all', { sender: { mainFrame: { url: APP_ENTRY_URL } } }],
  ['no sender at all', { senderFrame: { url: APP_ENTRY_URL } }],
  // A destroyed frame does not answer `null`: Electron's getters throw ("Render
  // frame was disposed before WebFrameMain could be accessed"). A gate that let
  // that throw would reject the invoke instead of refusing it.
  [
    'a frame whose senderFrame getter throws',
    {
      get senderFrame(): never {
        throw new Error('Render frame was disposed before WebFrameMain could be accessed')
      },
      sender: { mainFrame: { url: APP_ENTRY_URL } },
    },
  ],
  [
    'a webContents whose sender getter throws',
    {
      senderFrame: { url: APP_ENTRY_URL },
      get sender(): never {
        throw new Error('Object has been destroyed')
      },
    },
  ],
  [
    'a webContents whose mainFrame getter throws',
    (() => {
      const frame = { url: APP_ENTRY_URL }
      return {
        senderFrame: frame,
        sender: {
          get mainFrame(): never {
            throw new Error('Render frame was disposed before WebFrameMain could be accessed')
          },
        },
      }
    })(),
  ],
  [
    'a frame whose url getter throws',
    (() => {
      const frame = {
        get url(): never {
          throw new Error('Render frame was disposed before WebFrameMain could be accessed')
        },
      }
      return { senderFrame: frame, sender: { mainFrame: frame } }
    })(),
  ],
  ['a null event', null],
  ['an event that is not an object', 'fugaro:console/cli.version'],
]

describe('the sender gate', () => {
  it('accepts the console’s own top frame and answers it', async () => {
    const { ipcMain } = wiredConsole({ 'cli.version': () => ({ version: '1.2.3' }) })
    const listener = ipcMain.listeners.get(channelForOperation('cli.version'))
    expect(await listener?.(consoleEvent(), {})).toEqual({ ok: true, data: { version: '1.2.3' } })
  })

  it('accepts the console’s own document behind a path, a query or a fragment', async () => {
    // The frame URL is the document's URL and not the origin alone, so the check
    // must be about the origin: a fragment is how a screen addresses its own
    // views, and refusing it would be refusing the console's own window.
    for (const url of ['app://console/index.html#spend', 'app://console/index.html?x=1']) {
      const frame = { url }
      expect(isConsoleSender({ senderFrame: frame, sender: { mainFrame: frame } }), url).toBe(true)
    }
  })

  for (const [label, event] of FORGED_EVENTS) {
    it(`refuses a message from ${label}`, async () => {
      let reached = 0
      const { ipcMain } = wiredConsole({
        'runs.list': () => {
          reached += 1
          return {}
        },
      })
      const listener = ipcMain.listeners.get(channelForOperation('runs.list'))
      expect(listener).toBeDefined()
      const reply = (await listener?.(event as ConsoleEventLike, { repo: 'acme/app' })) as ConsoleReply
      expect(reply).toEqual({ ok: false, reason: SENDER_REFUSAL })
      // The point of the gate: nothing downstream ran. A refused message is not
      // validated, not dispatched and not answered with anything it wrote.
      expect(reached, label).toBe(0)
    })
  }

  it('never repeats what the sender wrote into the refusal', () => {
    const forged = { senderFrame: { url: 'https://evil.test/secret' }, sender: { mainFrame: null } }
    expect(isConsoleSender(forged)).toBe(false)
    expect(SENDER_REFUSAL).not.toContain('evil.test')
    expect(SENDER_REFUSAL).not.toContain('secret')
    expect(SENDER_REFUSAL).not.toMatch(/https?:/)
  })

  it('reads the origin, and not a prefix of the string', () => {
    // The rows of FORGED_EVENTS above are the behavioural half of this; this is
    // the pure function's own table, including the spellings a string prefix
    // test would let through.
    const cases: readonly (readonly [unknown, boolean, string])[] = [
      [APP_ENTRY_URL, true, 'the document the window loads'],
      ['app://console/', true, 'the bare origin'],
      ['app://console/index.html#spend', true, 'a fragment'],
      ['APP://CONSOLE/index.html', true, 'Chromium lower-cases a standard scheme’s host'],
      ['app://console.evil.test/index.html', false, 'a host that merely starts with the console’s'],
      ['app://evil.test/console/index.html', false, 'the console’s name in the path of another host'],
      ['app://console:1234/index.html', false, 'a port'],
      ['app://user@console/index.html', false, 'credentials'],
      ['https://console/', false, 'the right host on the wrong scheme'],
      ['app://', false, 'no host at all'],
      ['file:///work/repo/console/src/renderer/index.html', false, 'a file URL'],
      ['', false, 'nothing'],
      [null, false, 'not a string'],
      [42, false, 'a number'],
      [{ url: APP_ENTRY_URL }, false, 'an object that looks like a frame'],
    ]
    for (const [value, accepted, why] of cases) {
      expect(isConsoleSenderUrl(value), `${JSON.stringify(value)} (${why})`).toBe(accepted)
    }
  })

  it('refuses a frame on another document of the same origin', async () => {
    // Task 3.4b serves a second document from `app://console` -- the
    // installation picker -- and the origin check alone cannot tell it from the
    // dashboard. The gate is therefore the *path*, and this is the test that
    // makes the picker's document a sender this surface refuses.
    for (const url of ['app://console/installations.html', 'app://console/installations.html#top', 'app://console/other.html']) {
      const frame = { url }
      expect(isConsoleSender({ senderFrame: frame, sender: { mainFrame: frame } }), url).toBe(true)
      expect(isSenderOnDocument({ senderFrame: frame, sender: { mainFrame: frame } }, APP_ENTRY_URL), url).toBe(false)
    }
    // ...and the dashboard's own document, fragment included, is the one it
    // answers -- asserted here so the test above cannot pass on a gate that
    // refused everything.
    for (const url of [APP_ENTRY_URL, `${APP_ENTRY_URL}#spend`, `${APP_ENTRY_URL}?x=1`]) {
      const frame = { url }
      expect(isSenderOnDocument({ senderFrame: frame, sender: { mainFrame: frame } }, APP_ENTRY_URL), url).toBe(true)
    }
    // A frame whose getter throws refuses, exactly as it does at the origin.
    const throwing = {
      get url(): never {
        throw new Error('Render frame was disposed')
      },
    }
    expect(isSenderOnDocument({ senderFrame: throwing, sender: { mainFrame: throwing } }, APP_ENTRY_URL)).toBe(false)
    expect(isSenderOnDocument(null, APP_ENTRY_URL)).toBe(false)
  })
})

// ---------------------------------------------------------------------------
// The source of the two files: the prohibitions that are about what is written
// ---------------------------------------------------------------------------

describe('the source of the allow-list and the preload', () => {
  it('has exactly one invoke call site, in the preload', () => {
    const preload = codeOnly('preload/index.ts')
    expect(preload.match(/\.invoke\(/g) ?? []).toHaveLength(1)
    expect(preload).toContain('ipcRenderer.invoke(BRIDGE_PREFIX + name, args)')
    expect(preload).not.toContain('.send(')
    expect(preload).not.toContain('.sendSync(')
    expect(preload).not.toContain('.postMessage(')
  })

  it('never invokes from the main process: the main process handles', () => {
    const main = codeOnly('main/ipc.ts')
    expect(main).not.toContain('.invoke(')
    expect(main).not.toContain('ipcRenderer')
    expect(main).toContain('ipcMain.handle(')
  })

  it('confines Electron to the guarded block at the bottom of the preload', () => {
    const preload = codeOnly('preload/index.ts')
    expect(preload).not.toContain('ipcMain')
    expect(preload.match(/require\(/g) ?? []).toHaveLength(1)
    expect(preload).toContain("require('electron')")
    const main = codeOnly('main/ipc.ts')
    expect(main).not.toContain("from 'electron'")
    expect(main).not.toContain('contextBridge')
  })

  it('imports nothing but types in the preload, because a sandboxed preload can load nothing else', () => {
    const preload = codeOnly('preload/index.ts')
    const imports = preload.match(/^import .*$/gm) ?? []
    expect(imports.length).toBeGreaterThan(0)
    for (const statement of imports) {
      expect(statement, 'every import in the preload must be a type import').toMatch(/^import type /)
    }
    expect(preload).not.toMatch(/require\(\s*[^'"]/)
    expect(preload).toContain("../main/ipc'")
  })

  it('has no dynamic require, no eval and no child process anywhere in src/', () => {
    // Every `.ts` file under `console/src/`, walked rather than listed: the name
    // says "anywhere in src/" and this is what makes that true. The one file
    // that may reach `node:child_process` is `main/spawn.ts` (Task 1.3, the one
    // child process the console is allowed), and `spawn.test.ts` asserts that it
    // is the *only* one.
    const files = sourceFiles()
    // The walk found the tree, so the empty-list pass below is not a vacuous
    // one: two files that must be in it, in two different directories.
    const paths = files.map((file) => file.path)
    expect(paths).toContain('main/spawn.ts')
    expect(paths).toContain('preload/index.ts')
    expect(dynamicCodeOffences(files)).toEqual([])
  })

  it('catches the mutation: a planted file with an eval, a require or a child process', () => {
    // A checker that accepted this would pass the test above too. The planted
    // path is one no hand-written list had -- `source/screens/` does not exist
    // yet -- which is exactly the file the old five-name list could not see.
    const planted = {
      path: 'source/screens/live.ts',
      source: [
        "import { spawn } from 'node:child_process'",
        'const run = (s: string): unknown => eval(s)',
        'const load = (m: string): unknown => require(m)',
      ].join('\n'),
    }
    const found = dynamicCodeOffences([...sourceFiles(), planted])
    expect(found).toHaveLength(3)
    expect(found.join('\n')).toContain('source/screens/live.ts')
  })

  it('declares its channel once, in one place', () => {
    const main = codeOnly('main/ipc.ts')
    const preload = codeOnly('preload/index.ts')
    expect(main.match(/fugaro:console\//g) ?? []).toHaveLength(1)
    expect(preload.match(/fugaro:console\//g) ?? []).toHaveLength(1)
    expect(IPC_CHANNEL_PREFIX).toBe('fugaro:console/')
  })
})


// ---------------------------------------------------------------------------
// Reduced mode, at the handler (desktop-console plan Task 3.4a, step 3)
// ---------------------------------------------------------------------------

/**
 * THE_WITHHELD_OPERATIONS is the whole of what a reduced console refuses to
 * fetch, written out as a literal so that the mapping cannot be checked against
 * itself. Every entry is one operation of the surface, and the list is the
 * *answer* to "which channels does step 3 close": `spend.report` and
 * `runs.stats` are the Spend screen's two reads (the report, and the by-person
 * panel's per-person dollars, console L5b -- the same spend figures a reduced
 * console cannot vouch for, D7), `runs.summary` is the totals read that carries
 * those same two figures again over the window and over each repository
 * (console 0.119.0, B4's console half), `budget.show` is the Caps screen's,
 * `settings.read` is the same kind of figure again -- the Projects tab's
 * settings table carries the project's configured `budget.*` rows, so the
 * section is refused with the caps panel the tab's own `VIEWS` entry declares
 * (the settings-edit plan's C1) -- and `policy.show` is the third of that kind
 * (added 2026-11-07 by the managed screens' plan's CM4, on review): D1481 kept
 * the *installation's* caps off this surface by choosing `project policy show`
 * over `project show`, but the published node carries the **project's own
 * `budget` block** (`mode`, `per_run_usd`, `allowed_models`, `max_run_tokens`),
 * a configured ceiling of the same class as the settings table's `budget.*`
 * rows, so a reduced console withholds this read with them rather than
 * answering a cap it refuses two doors away. The kill switch has no operation of
 * its own (design C10 -- its fields travel inside `live.watch`, which a reduced
 * console still draws).
 */
const THE_WITHHELD_OPERATIONS: readonly OperationName[] = [
  'budget.show',
  // The stream form of the caps read (the console improvements plan, AL): the
  // same figures, one line at a time, so withholding the read and answering the
  // stream would put a withheld figure on screen by another name.
  'budget.stream',
  'settings.read',
  'policy.show',
  'runs.stats',
  'runs.summary',
  'spend.report',
  // ...and the stream form of the report, for the same reason (AL).
  'spend.stream',
  // The fleet halt (the console-fixes plan's RH, D3530), and the reason the
  // `kill` view is no longer empty: a kill switch is the one control a reduced
  // console must not offer, and the surface's one kill is this operation. It is
  // withheld at the handler, so no confirmation window is ever shown for a halt
  // this console may not make.
  'fleet.halt',
]

/** theRest is every operation that is *not* withheld: the non-vacuity guard for
 * the tests below, which otherwise would pass on a wrapper that refused the
 * whole surface. */
const THE_OPEN_OPERATIONS: readonly OperationName[] = CONSOLE_OPERATIONS.map(
  (operation) => operation.name,
).filter((name) => name !== 'startup.compatibility' && !THE_WITHHELD_OPERATIONS.includes(name))

/** methodFor is the bridge method an operation is reached by, read from the
 * preload's own table rather than spelled here: a screen calls `runReport`, and
 * the operation it drives is `spend.report`. */
function methodFor(name: OperationName): string {
  const row = EXPOSED_OPERATIONS.find(([candidate]) => candidate === name)
  if (row === undefined) throw new Error(`${name} is not on the surface`)
  return row[1]
}

/** reasonOf is a reply's refusal sentence, for a test that is asserting the
 * sentence rather than the shape: `ConsoleReply` is a union, so reading
 * `reason` is only legal once `ok` is known to be false. */
function reasonOf(reply: ConsoleReply): string {
  if (reply.ok) throw new Error(`expected a refusal, got data: ${JSON.stringify(reply.data)}`)
  return reply.reason
}

/** argsFor is a well-formed payload as the handler's own argument type: the
 * registrar validates before it calls a handler, so a test that calls one
 * directly is handing it what the validator would have. */
function argsFor(name: OperationName): Parameters<ConsoleHandler>[0] {
  return WELL_FORMED[name] as Parameters<ConsoleHandler>[0]
}

/** answeredBy is a source spy: every operation the surface can reach, recording
 * that it was called and answering an empty document. A wrapper that refuses
 * *after* calling the source has not refused anything -- the read already
 * happened -- so "was the source reached" is the assertion, not the reply. */
function answeredBy() {
  const reached: string[] = []
  const handlers = stubHandlers(
    Object.fromEntries(
      CONSOLE_OPERATIONS.map((operation) => [
        operation.name,
        (() => {
          reached.push(operation.name)
          return {}
        }) as ConsoleHandler,
      ]),
    ),
  )
  return { reached, handlers }
}

/** reducedConsole is the surface as `src/main/index.ts` registers it: the whole
 * allow-list, wrapped by the reduced-mode gate, behind the real registrar and the
 * real bridge. What a screen would get is what these tests read. */
function reducedConsole(compatibility: CliCompatibility) {
  const source = answeredBy()
  const ipcMain = recordingIpcMain()
  const handlers = reducedModeHandlers(source.handlers, () => compatibility)
  registerConsoleHandlers(ipcMain, handlers)
  const renderer: RendererLike = {
    async invoke(channel: string, ...args: unknown[]): Promise<unknown> {
      const listener = ipcMain.listeners.get(channel)
      if (listener === undefined) throw new Error(`nothing handles ${channel}`)
      return listener(consoleEvent(), args[0])
    },
  }
  return { bridge: createConsoleBridge(renderer), reached: source.reached }
}

describe('the views a reduced console withholds, at the handler (rule 4)', () => {
  it('withholds exactly the spend and caps reads, and names them', () => {
    // The mapping is closed over the three view ids of the design, and the
    // operations in it are the two reads a screen makes for a withheld view.
    expect(Object.keys(REDUCED_VIEW_OPERATIONS).sort()).toEqual(['caps', 'kill', 'spend'])
    const named = REDUCED_VIEWS.flatMap((view) => REDUCED_VIEW_OPERATIONS[view])
    expect([...named].sort()).toEqual([...THE_WITHHELD_OPERATIONS].sort())
    // `kill` names the fleet halt and nothing else: the kill-switch *controls*
    // are fields of the live feed (C10) and no operation of theirs exists, but
    // the surface's one kill is `fleet.halt` (the console-fixes plan's RH,
    // D3530), and a reduced console withholds it with the view it acts on.
    expect(REDUCED_VIEW_OPERATIONS.kill).toEqual(['fleet.halt'])
    // And the live feed is in none of the three lists: a reduced console still
    // draws its live view, kill-switch fields and all.
    expect(named).not.toContain('live.watch')
    for (const view of REDUCED_VIEWS) {
      expect(REDUCED_VIEW_OPERATIONS[view], `${view} names an operation twice`).toHaveLength(
        new Set(REDUCED_VIEW_OPERATIONS[view]).size,
      )
    }
  })

  it('is the one kill the reduced view keeps, and a reduced console refuses it without spawning', async () => {
    // **RH's fourth case.** `kill` was an empty view id until this task: the
    // kill-switch *controls* ride in `live.watch` (C10) and the surface had no
    // operation that sets the switch at all. The halt is that operation, so the
    // view is the halt's and nothing else's -- and the two sides are the same
    // operation, read here from the mapping and from the allow-list.
    expect(REDUCED_VIEW_OPERATIONS.kill).toEqual(['fleet.halt'])
    expect(operationsDriving('budget kill').map((operation) => operation.name)).toEqual([
      ...REDUCED_VIEW_OPERATIONS.kill,
    ])
    // A reduced console refuses it at the gate rather than at the dialog: the
    // refusal is the console's own sentence, and the source was never reached --
    // so no count is read, no confirmation window is opened and no kill is
    // spawned.
    const { bridge, reached } = reducedConsole(REDUCED_HANDSHAKE)
    const reply = await asCallable(
      (bridge as unknown as Record<string, unknown>)[methodFor('fleet.halt')],
    )(WELL_FORMED['fleet.halt'])
    expect(reply).toEqual({ ok: false, reason: REDUCED_REFUSAL })
    expect(reached).toEqual([])
  })

  it('refuses a withheld read without reaching the source, and answers its own sentence', async () => {
    // The compatibility is the one `classifyCliVersion('0.9.0')` builds: mode
    // `reduced`, every view hidden. It is built rather than hand-written so the
    // test cannot pass on a shape the handshake never produces.
    const { bridge, reached } = reducedConsole(REDUCED_HANDSHAKE)
    for (const name of THE_WITHHELD_OPERATIONS) {
      const reply = await asCallable(
        (bridge as unknown as Record<string, unknown>)[methodFor(name)],
      )(WELL_FORMED[name])
      expect(reply, name).toEqual({ ok: false, reason: REDUCED_REFUSAL })
      // The sentence is the console's own and carries nothing of the CLI's: a
      // refusal that looked like a failed read would send the operator to fix a
      // project that is not broken.
      expect(reasonOf(reply)).not.toContain(NO_ACTIVE_INSTALLATION)
    }
    // **The point of the wrapper**: neither read reached the source. A gate
    // applied after `inner` would answer the same sentence and have read the
    // figures anyway, which is the failure this asserts against.
    expect(reached).toEqual([])
  })

  it('lets every other operation through, so a reduced console is still a console', async () => {
    const { bridge, reached } = reducedConsole(REDUCED_HANDSHAKE)
    // The non-vacuity half: forty-seven of the surface's fifty-seven operations,
    // all of them reachable in a reduced mode (the handshake is the one the loop
    // skips and its own test covers; `installation.current`, Task 3.4b, is among
    // the nineteen, because a reduced console's header still names its
    // installation, and the rail's own six are too -- a reduced console still
    // has a rail, and the store it reads is not a figure the mode withholds).
    // `plan.status` is one of them: a plan graph is not a spend, a cap or a kill
    // control, so there is no figure for the mode to withhold. `coordinator.status`
    // (T1.2) is another, and for the same reason: the project view is repository
    // state, not money, so the mode has nothing to withhold from it.
    // A wrapper that refused the whole surface would fail here. **The launch is
    // among the twenty-one**: a reduced console withholds figures, and a launch
    // is not a figure -- whether it may be offered at all is rule 11's own
    // floor, which is a comparison against the handshake's version and not this
    // list. **`link.openPullRequest` is too, and for the same reason**: a pull
    // request number is repository state rather than money, so the mode has
    // nothing to withhold from it. **`models.list` (console 0.119.0) is the
    // twenty-fourth**: the model prices its panel draws are the catalog's own
    // per-million-token figures and not what this project spent, so the reduced
    // mode has nothing to withhold from it either -- there is no
    // `spent_micros`, no `notional_micros` and no cap anywhere in its document.
    // **`settings.edit` (the settings-edit plan's C3) is the twenty-fifth**, and
    // it is here for a reason worth stating rather than counting: the operation
    // is not in `REDUCED_VIEW_OPERATIONS`, so a reduced console answers it and
    // spawns its dry run. No control reaches it there -- the pencil lives in the
    // `caps` tab (`src/renderer/entry.ts`'s `VIEWS`), which a reduced mode does
    // not draw -- and the operation's own answer carries no figure. **`graph.read`
    // (CG9a) is the twenty-sixth**, and it is here for that same reason: a graph
    // is repository state -- nodes, edges and each scope's own state word -- so
    // there is no figure for the mode to withhold, and its document carries no
    // money field of any kind. **`managed.status` (the managed screens' plan's
    // CM4) is the twenty-seventh**: the two marks are not money but state, and
    // the trail is the audit record's bounded subset, which carries the
    // command's own name, verdict and identity rather than a figure -- so the
    // reduced mode has nothing to withhold from it. **Its sibling `policy.show`
    // is not here, and that is the review's finding**: the read is withheld with
    // the caps reads (`THE_WITHHELD_OPERATIONS`'s comment says why), which is
    // the one row of this task that a reduced console refuses. Nothing reaches
    // `managed.status` there either: the section that will draw it is the
    // Project tab's, and CM5 to CM11 are the tasks that build them.
    // **`licence.read` and `licence.save` (S2.7) are the twenty-eighth and the
    // twenty-ninth**, and they are here for a reason unlike the twenty-seven
    // above them: they reach no child at all (`command: null`), so there is no
    // document of theirs for the mode to withhold a figure from -- and the key
    // screen has to stay reachable in every state, which is the design's own
    // rule for it (`docs/lapse-read-only/spec.md`: "the key screen in
    // particular is never gated", because a lapse is exactly when the operator
    // has to reach the box that takes a renewal). **`graph.watch` (CG9b) is the
    // thirtieth**, for `graph.read`'s reason exactly: the document it streams is
    // the same repository state the read answers -- there is no figure in it for
    // the mode to withhold -- and the feed is the read's own child, so a mode
    // that withheld the stream would be withholding a picture rather than a
    // figure. It is reached here with no `visible` at all, which is the poll a
    // screen makes while the tab is on screen. **`seats.read` (S4.2) is the
    // thirty-first**, and it is here for `models.list`'s reason: the estimate is
    // a count of **people**, so there is no spent dollar, no notional dollar and
    // no cap anywhere in its document for the reduced mode to withhold -- the
    // seats are a contract pricing rule and not a figure of this installation's
    // spend -- and withholding it would take a panel away from a reduced console
    // for no figure's sake. **`roadmap.move` (GV3.2) is the thirty-second**, and
    // it is here for `settings.edit`'s reason and one of its own: the operation
    // is not in `REDUCED_VIEW_OPERATIONS`, so a reduced console answers it -- and
    // what it answers with, on a call that leaves `confirmed` out, is the move's
    // **preview**, which spawns nothing at all. Its document carries no dollar
    // and no cap either: a release box is repository state, exactly as
    // `managed.status`'s two marks are.
    //
    // **`members.list` (the roles-and-scopes plan's RS7) is the thirty-third**,
    // and it is not even a near miss: the document is a roster -- people, roles
    // and scopes -- and no field of it is money, so there is nothing for the mode
    // to withhold, and a reduced console is precisely the one whose operator may
    // need to see who still holds a role on the installation they are trying to
    // bring back. **`apply.pending` (the composite-commands plan's AP8) is the
    // thirty-fourth**, and it is here twice over: its document carries no spend
    // and no cap -- a pending step is a state -- and the steps a management
    // command saved are exactly what a reduced or lapsed installation still owes,
    // so withholding the list would take away the one read that says what is
    // left to do.
    //
    // **`repos.ls` and `repos.status` (the repos-management plan's RE5) are the
    // thirty-fifth and thirty-sixth**, and they are here for `members.list`'s
    // reason: an enrolment is repository state -- which repositories the
    // allow-list admits, what each one's job runs, and which of the facts that
    // decide a launch is failing -- so there is no spent dollar, no notional
    // dollar and no cap anywhere in either document for the reduced mode to
    // withhold. Withholding them would take away the one read that says why a
    // repository cannot run, which is exactly what an operator bringing an
    // installation back needs.
    //
    // **The console improvements' seven are the thirty-seventh to forty-third**
    // (AL), and each is here for a reason already given rather than a new one.
    // `runs.stream` is `runs.list`'s reason: a run row is repository state, and
    // the window it streams carries no dollar. `whoami` is `members.list`'s:
    // the caller's own role and scope are not money. `image.catalog.ls` is
    // `models.list`'s: a catalog entry's tags and digests are the installation's
    // own configuration. `recipes.ls` is the same shape again -- what this
    // project may run, and what each recipe needs. `setup.plan` is `apply
    // --status`'s, and more strongly: a wizard's plan writes nothing and
    // creates nothing, so a reduced console is exactly the one whose operator
    // needs to see what a converge would do. `setup.apply` is `settings.edit`'s:
    // the operation is not in `REDUCED_VIEW_OPERATIONS`, and the mode withholds
    // figures rather than writes -- whether a converge may be offered at all is
    // the lapse's own gate (`refusedAfterLapse`, tested below), not this one.
    // `settings.editor.open` is on this list for `licence.read`'s reason -- it
    // fixes no command of its own, and the children behind its window are the
    // settings write's (`drivesOperation`) -- and its answer is the outcome
    // object the settings write answers with.
    //
    // The two writes' four halves are the forty-fourth to forty-seventh (MW1
    // and MW2, D2903), each pair open for `settings.edit`'s reason. **The two
    // windows ED3 added are the forty-eighth and forty-ninth** (D3536), open
    // for `settings.editor.open`'s reason: a window fixes no command of its own,
    // and the children behind it are its write's own.
    //
    // **`orchestrator.map` (the console-fixes plan's CG7a, D3221) is the
    // forty-fourth**, and it is here for `graph.read`'s reason: the map is
    // repository state -- the orchestrators being driven right now, the edges
    // between them and the coordinator's heartbeat -- so there is no spent
    // dollar, no notional dollar and no cap anywhere in its document for the
    // reduced mode to withhold. Withholding it would take away the one read
    // that says what is running, which is what an operator bringing an
    // installation back needs.
    expect(THE_OPEN_OPERATIONS.length).toBe(47)
    expect(THE_OPEN_OPERATIONS).toContain('installation.current')
    for (const name of THE_OPEN_OPERATIONS) {
      const reply = await asCallable(
        (bridge as unknown as Record<string, unknown>)[methodFor(name)],
      )(WELL_FORMED[name])
      expect(reply, name).toEqual({ ok: true, data: {} })
    }
    // Every open operation reached the source, and no withheld one did.
    expect([...reached].sort()).toEqual([...THE_OPEN_OPERATIONS].sort())
    expect(reached).toContain('live.watch')
    expect(reached).not.toContain('spend.report')
    expect(reached).not.toContain('runs.stats')
    expect(reached).not.toContain('budget.show')
    // The caps read this task added: a reduced console refuses it before the
    // child exists, so the project's own ceiling is not answered here either.
    expect(reached).not.toContain('policy.show')
  })

  it('withholds the by-person read with the spend view, because it reads the same spend figures (D7)', async () => {
    // `runs.stats` publishes per-person `counted_usd`/`notional_usd`: the spend
    // a reduced console cannot vouch for, under another name. Withholding
    // `spend.report` and answering this would put the withheld figures on the
    // screen through the by-person panel, so it is in the `spend` list by name.
    expect(REDUCED_VIEW_OPERATIONS.spend).toContain('runs.stats')
    expect(REDUCED_VIEW_OPERATIONS.spend).toContain('spend.report')
    const { bridge, reached } = reducedConsole(REDUCED_HANDSHAKE)
    const reply = await asCallable(
      (bridge as unknown as Record<string, unknown>)[methodFor('runs.stats')],
    )(WELL_FORMED['runs.stats'])
    expect(reply).toEqual({ ok: false, reason: REDUCED_REFUSAL })
    // Refused before the source: the per-person figures were never read.
    expect(reached).toEqual([])
    // And in a supported console it is an ordinary read.
    const source = answeredBy()
    const open = reducedModeHandlers(source.handlers, () => SUPPORTED_HANDSHAKE)
    expect(await open['runs.stats'](argsFor('runs.stats'))).toEqual({})
    expect(source.reached).toEqual(['runs.stats'])
  })

  it('answers the handshake in a reduced mode, because the gate is what the answer is for', async () => {
    // `startup.compatibility` is the one operation the wrapper does not wrap
    // (see `reducedModeHandlers`): the renderer asks it first and draws nothing
    // until it has the answer, so a gate over it would leave a reduced console
    // unable to learn *which* views it may not draw. It is asserted here rather
    // than left to the comment, because the exception is load-bearing.
    const source = answeredBy()
    const wrapped = reducedModeHandlers(source.handlers, () => REDUCED_HANDSHAKE)
    expect(wrapped['startup.compatibility']).toBe(source.handlers['startup.compatibility'])
    expect(wrapped['spend.report']).not.toBe(source.handlers['spend.report'])
    expect(Object.isFrozen(wrapped)).toBe(true)
  })

  it('refuses every read in a refused mode, and still answers the handshake', async () => {
    // Belt-and-braces, and kept deliberately: today a refused console registers
    // no handler at all (`src/main/index.ts`), so nothing here is reachable. It
    // is asserted because that is a property of the *wiring*, and a later task
    // that registered the surface earlier would otherwise open every channel in
    // a console that may draw nothing.
    const refused = classifyCliVersion('0.5.9')
    expect(refused.mode).toBe('refused')
    const source = answeredBy()
    const wrapped = reducedModeHandlers(source.handlers, () => refused)
    for (const operation of CONSOLE_OPERATIONS) {
      if (operation.name === 'startup.compatibility') continue
      await expect(wrapped[operation.name]({}), operation.name).rejects.toThrow(REDUCED_REFUSAL)
    }
    expect(source.reached).toEqual([])
  })

  it('reads the mode per call, so a handler cannot answer for a mode the console is not in', async () => {
    // The reason `current` is a function and not a value: a wrapper built over a
    // copy of the answer keeps answering whatever the copy said. The store is
    // mutable here on purpose -- that is the only way to see the difference --
    // and it is the same staleness `startupCompatibility`'s `read` avoids.
    let store: CliCompatibility = SUPPORTED_HANDSHAKE
    const source = answeredBy()
    const wrapped = reducedModeHandlers(source.handlers, () => store)
    expect(await wrapped['spend.report'](argsFor('spend.report'))).toEqual({})
    store = REDUCED_HANDSHAKE
    await expect(wrapped['spend.report'](argsFor('spend.report'))).rejects.toThrow(REDUCED_REFUSAL)
    // The source was reached once, by the first call, and not by the second.
    expect(source.reached).toEqual(['spend.report'])
  })

  it('refuses only the view that is hidden, not all three', async () => {
    // A hand-written compatibility with one view hidden: the gate reads
    // `hidesView`, so a mode that withholds one view withholds one view's read.
    const oneHidden: CliCompatibility = Object.freeze({
      ...REDUCED_HANDSHAKE,
      hidden: Object.freeze(['spend']) as unknown as CliCompatibility['hidden'],
    })
    expect(hidesView(oneHidden, 'spend')).toBe(true)
    expect(hidesView(oneHidden, 'caps')).toBe(false)
    const source = answeredBy()
    const wrapped = reducedModeHandlers(source.handlers, () => oneHidden)
    await expect(wrapped['spend.report'](argsFor('spend.report'))).rejects.toThrow(REDUCED_REFUSAL)
    expect(await wrapped['budget.show'](argsFor('budget.show'))).toEqual({})
    expect(source.reached).toEqual(['budget.show'])
  })

  it('answers every well-formed payload the same withheld sentence', async () => {
    // The withheld answer is one fixed sentence about the console's *mode* and
    // nothing about what was sent: no argument of the read appears in it, and
    // the same payload that reaches the source in an `ok` mode is refused here
    // with the same words. `spend.report`'s four keys are all optional, so `{}`
    // is a well-formed payload and gets the same answer as the full one.
    const { bridge, reached } = reducedConsole(REDUCED_HANDSHAKE)
    const spend = asCallable((bridge as unknown as Record<string, unknown>)[methodFor('spend.report')])
    expect(await spend(WELL_FORMED['spend.report'])).toEqual({ ok: false, reason: REDUCED_REFUSAL })
    expect(await spend({})).toEqual({ ok: false, reason: REDUCED_REFUSAL })
    expect(await spend(undefined)).toEqual({ ok: false, reason: REDUCED_REFUSAL })
    expect(reached).toEqual([])
  })

  it('refuses a malformed payload for being malformed, before the mode is read', async () => {
    // The order `dispatch` fixes: validate, then hand the handler checked
    // arguments. So a payload with a key the operation does not take is refused
    // with the schema's sentence and not the mode's -- which is the honest
    // answer (nothing was withheld; the payload was wrong), and it is what makes
    // the gate a gate over *reads* rather than a blanket refusal that would hide
    // a caller's mistake behind the console's mode.
    const { bridge, reached } = reducedConsole(REDUCED_HANDSHAKE)
    const spend = asCallable((bridge as unknown as Record<string, unknown>)[methodFor('spend.report')])
    const reply = await spend({ ...WELL_FORMED['spend.report'], treasury: 'acme' })
    expect(reasonOf(reply)).toBe('spend.report takes no treasury')
    expect(reasonOf(reply)).not.toBe(REDUCED_REFUSAL)
    expect(reached).toEqual([])
  })
})
