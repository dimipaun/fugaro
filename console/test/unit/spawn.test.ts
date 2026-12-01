// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The spawn contract, held to the design's section 3.4 rules and section 5.1's
// allow-list (desktop-console plan Task 1.3, SECURITY-SENSITIVE).
//
// Every property here is one a mutation can break, and each names the test that
// catches it:
//
//   - an argv built as a shell string, or a spawn with `shell: true`, fails
//     "builds argv as an array and hands the spawner `shell: false`";
//   - `--project` dropped from `watch` fails the table test named for `watch`;
//     `--project` added to the `version` handshake fails the test named for
//     `version`, which asserts the handshake's argv is exactly `["version"]`
//     (both directions of the plan's red step, because one fails on launch and
//     the other shows another installation's numbers);
//   - a value from a document interpolated into argv fails the hostile-value
//     table: `; rm -rf /`, `$(id)`, a backtick, a quote, a space and a leading
//     dash are refused, for every declared argument of every row;
//   - a child environment that inherits `process.env` wholesale, or that adds
//     `GOOGLE_APPLICATION_CREDENTIALS`, fails "gives the child exactly
//     `CHILD_ENV_KEYS`" and "does not pass the app's own credentials";
//   - the child's `PATH` reduced to one directory fails "is the declared list
//     and not one directory";
//   - a spawn that leaves `cwd` unset, or that uses `/`, fails "spawns from the
//     installation's checkout" and "spawns from the private directory";
//   - `doctor --strict` fails "passes `--dir` and never `--strict`";
//   - a candidate whose version cannot be read being skipped rather than
//     refused fails "refuses a binary whose version cannot be read";
//   - a non-JSON stdout line parsed rather than skipped fails the reader tests;
//   - a dead child not restarted, or restarted after a refusal, fails the
//     supervisor tests;
//   - a second file in `src/` naming `node:child_process` fails "is the only
//     file in src/ that spawns";
//   - a `subscribeLive` that builds a stream per call fails "answers a second
//     live.watch from the feed it already has, and spawns no second child";
//     one that keeps a feed which has ended fails "drops a feed that ended" and
//     "drops a feed the console stopped" (the two halves of the idempotency:
//     same arguments, same live feed -- and no feed at all once it is over).
//
// The fake CLI of `stub.ts` is the only thing spawned: never the real `fugaro`,
// never the network. The report file it appends to is the child's *own* account
// of its argv, cwd and environment, which is what makes these tests about what a
// real machine would see rather than about the console's self-consistency.

import { EventEmitter } from 'node:events'
import { chmodSync, existsSync, lstatSync, mkdirSync, mkdtempSync, realpathSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs'
import { readFileSync, readdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  CHILD_ENV_KEYS,
  COMMANDS_WITHOUT_PROJECT,
  DARWIN_LOCATIONS,
  FUGARO_BINARY_NAME,
  INSTALLATION_LIST_COMMAND,
  LICENCE_KEY_VAR,
  LINUX_LOCATIONS,
  PLATFORM_LOCATIONS,
  SPAWN_COMMANDS,
  SPAWN_FLAGS,
  WIN32_LOCATIONS,
  WSLENV_KEY,
  WSL_PREFIX_FLAGS,
  argvFor,
  assertArgvFlags,
  assertSpawnSurface,
  assertWslPrefix,
  binDirectories,
  childEnvironment,
  childPath,
  isDistroName,
  isSafeDistroName,
  cliSentence,
  isExecutableFile,
  decodeFeedLine,
  isSafeArgumentValue,
  keyedArguments,
  locationsFor,
  MAX_ARGUMENT_LENGTH,
  nodeSpawner,
  parseVersionLine,
  planFor,
  PRIVATE_DIR_LEAF,
  PRIVATE_DIR_NAME,
  privateWorkingDirectory,
  RUNS_LIST_EQUALS_FLAGS,
  RUNS_SUMMARY_EQUALS_FLAGS,
  shellQuoteWord,
  probeVersion,
  resolveBinary,
  resolveHandshakeBinary,
  resolveInstalledBinary,
  wslUncPath,
  runToCompletion,
  restartDecision,
  spawnCommandFor,
  spawnedArgv,
  startSidecar,
  DEFAULT_BACKOFF,
  WSL_SHELL_FLAG,
  WSL_SHELL_PROGRAM,
  WSL_WRAPPER_MARKER_PREFIX,
  WSL_WRAPPER_NONCE_BYTES,
  VERSION_TIMEOUT_MS,
  withoutWrapperMarker,
  wrapperPidIn,
  wslStopArgs,
  wslWrapperMarker,
  SpawnTimeout,
  SPAWN_WORD_GATES,
  SETTINGS_EDIT_PHASE_WORDS,
} from '../../src/main/spawn'
import { WSL_UTF8_VAR, WSL_UTF8_VALUE } from '../../src/main/wsl'
import type {
  ChildSpawner,
  SpawnCommand,
  SpawnPlan,
  SpawnedChildLike,
  SpawnOptionsLike,
  Timers,
  SidecarEnd,
  WslRoute,
} from '../../src/main/spawn'
import { createSpawnLog, disabledSpawnLog } from '../../src/main/spawnlog'
import type { SpawnLogWriter } from '../../src/main/spawnlog'
import { PRODUCTION_KEYRING } from '../../src/main/licence'
import { LICENCE_KEY_CLI_FLOOR, licenceKeySupported } from '../../src/shared/version'
import { HALT_REASON } from '../../src/shared/halt'
import { IMAGE_TAGS_MAX, IMAGE_TAG_RE, RUNS_LIST_MAX_LIMIT, validateArguments } from '../../src/main/ipc'
import type { OperationName, ValidatedArguments } from '../../src/main/ipc'
import { CliSource, LOG_WINDOW_MAX_ENTRIES, MAX_LIVE_FEEDS, createInstallationStore, parseLogEntries } from '../../src/source/cli'
import type { InstallationCandidate } from '../../src/source/cli'
import { RUN_LOG_CAP, buildRunModel } from '../../src/renderer/screens/run'
import { SourceRefusal, handlersFor } from '../../src/source/source'
import { installStub } from './stub'
import type { Stub } from './stub'
import { DISTRO_PATH, installWslStub } from './wslstub'
import type { WslFixture, WslReport, WslStub } from './wslstub'
import { reportedMode } from '../support/fsMode'
import { itHostRoute } from '../support/hostRoute'

const SOURCE_ROOT = fileURLToPath(new URL('../../src', import.meta.url))
const PROJECT = 'fugaro'

/** WINDOWS_PATH is a `PATH` spelled the way a Windows host spells one: two
 * entries separated by `;`, drive-rooted, with backslashes. It is the string the
 * child's `PATH` must never be, and the two separators of one WSL spawn are
 * visible side by side because of it (F5, T-A2). */
const WINDOWS_PATH = 'C:\\Windows\\System32;C:\\Windows'

/**
 * COMMANDS_TAKING_PROJECT is the plan's own list, hard-coded: the seventeen
 * operations `addCloudFlags` gives `--project` to (`internal/cli/cloud.go:51`,
 * called from each of those constructors), including the two log operations
 * that share the `logs` command -- console L5b's `runs.stats` is the eleventh,
 * plan GV2.1's `plan.status` the twelfth, the console's one write, V2.5.1a's
 * `run.launch`, the fourteenth, and
 * console 0.119.0's jobs-free totals read, `runs.summary`, the seventeenth, and
 * console 0.119.0's read-only models panel, `models.list`, the eighteenth, and
 * the settings read, `settings.read`, the nineteenth, and the settings write,
 * `settings.edit`, the twentieth -- the same command's second row, since an edit
 * reads the project's configuration the read does -- and the graph plan's read,
 * CG9a's `graph.read`, the twenty-first, and the managed screens' plan's CM4's
 * two reads, `managed.status` and `policy.show`, the twenty-second and
 * twenty-third (the Project tab's managed state and its published policy node,
 * the two commands the plan's CM3 put on `consoleReadPaths`), and the graph
 * plan's feed, CG9b's `graph.watch`, the twenty-fourth -- the same `graph`
 * command as CG9a's read above, exactly as `logs`'s and `settings`'s two rows
 * are one command each, and the subscriptions plan's S4.2's seat estimate,
 * `seats.read`, the twenty-fifth -- a read of the active installation's own
 * config and its bucket, so it takes the project flag like every other read of
 * a project -- and the dependency-graph plan's GV3.2, `roadmap.move`, the
 * twenty-sixth: the record's move writes one project's roadmap, so it resolves
 * the same installation every other write here does -- and the roles-and-scopes
 * plan's RS7's members read, `members.list`, the twenty-seventh: `fugaro user
 * ls` resolves the checkout on its way to the installation whose grants it
 * lists, so it takes the flag the way every cloud read here does -- and the
 * composite-commands plan's AP8's pending-steps read, `apply.pending`, the
 * twenty-eighth: `fugaro apply --status --json` resolves the installation from
 * the project flags the row fixes, so it takes the flag every other read of a
 * project takes -- and the repos-management plan's RE5's two enrolment reads,
 * `repos.ls` and `repos.status`, the twenty-ninth and thirtieth: both resolve the
 * installation and then the project whose allow-list they read, so they take
 * the flag like every other project read here. The console-improvements plan's
 * AL added the last six, thirty-first to thirty-sixth: `runs.stream`,
 * `spend.stream` and `budget.stream` (RS1's, RS3's and RS4's feeds, the same
 * three commands as the reads above with `--stream` on their argv), `whoami`
 * (WH1's `user ls --me`), and `image.catalog.ls` and `recipes.ls` (the image
 * catalog and the recipes, `image ls` and `recipes ls`). Every one of those
 * commands resolves the installation from the project flags, so they are rows of
 * this list like every other read or write of a project. The console
 * improvements plan's MW1 and MW2 add the last four, thirty-seventh to fortieth:
 * the models write's two halves and the image write's two halves (`models add`
 * and `image add`), each a dry run and the write that dry run is of. The
 * console-fixes plan's CG7a adds the forty-first, `orchestrator.map`: `fugaro
 * orchestrator map --json` resolves the installation whose active orchestrators
 * it reads, through the same cloud flags every project read here takes, so it is a
 * row of this list like every other project read -- and the one whose command no
 * release carries yet, which is why the read itself sits behind
 * `ORCHESTRATOR_MAP_CLI_FLOOR` (`src/shared/version.ts`). The console-fixes
 * plan's RH adds the last, the thirty-ninth, `fleet.halt`: `fugaro budget kill
 * --all` halts every run of one project, so the installation it is aimed at is
 * resolved from the same flags (`internal/cli/cloud.go:51`) -- and it is the one
 * row of this list whose command destroys work rather than reading or writing
 * configuration.
 *
 * **The wizard's two are not**, and that is the one place this list disagrees
 * with the CLI: `setup.plan` and `setup.apply` (ST2's wizard, `setup
 * --plan-only --answers-file - --events` and `setup --answers-file - --events`)
 * drive a command that *has* `--project` -- `addCloudFlags` is on `setup` too
 * (`internal/cli/init.go:563`) -- but the console must pass neither that flag
 * nor `--config`.
 * Those two argvs create the installation their answers name, and the CLI reads
 * `--project` and `$FUGARO_PROJECT` as a selection, so **a wizard spawned with
 * the active installation's project refuses the very answers it exists to write**
 * (`loadInitConfig`, `internal/cli/init.go`: "--project selects project X;
 * --name says Y"), and a first run, which has no installation at all, cannot
 * build the argv. They are the third name on the module's list below, and the
 * row's `takesProject: false` is also what keeps `FUGARO_PROJECT` out of the
 * child's environment.
 *
 * The complement -- the commands the console selects no project for -- is the
 * *module's* `COMMANDS_WITHOUT_PROJECT`, keyed by the command words the CLI
 * itself uses (`version`, the rail's `config list`, and the wizard's `setup`),
 * which is the same list `assertSpawnSurface` holds the table to; this file
 * imports it rather than spelling it twice.
 */
const COMMANDS_TAKING_PROJECT: readonly OperationName[] = [
  'live.watch',
  'budget.show',
  'spend.report',
  'runs.list',
  'runs.stats',
  'runs.summary',
  'plan.status',
  'graph.read',
  'graph.watch',
  'run.diagnose',
  'run.logs',
  'run.logLink',
  'secrets.inventory',
  'accounts.inventory',
  'models.list',
  'settings.read',
  'settings.edit',
  'environment.report',
  // The orchestrator map (the console-fixes plan's CG7a, D3221): `fugaro
  // orchestrator map --json` resolves the installation whose active
  // orchestrators, connections and coordinator heartbeat it reads, through the
  // same `addCloudFlags` pair every cloud read here takes
  // (`ee/orchestrator/cli/map.go`), so it takes the flag like every other
  // project read -- the command is registered from `ee/` and no release has it
  // yet, but that is the console's own version floor rather than a different
  // argv.
  'orchestrator.map',
  'roadmap.move',
  'managed.status',
  'policy.show',
  'repos.ls',
  'repos.status',
  'run.launch',
  'seats.read',
  'members.list',
  'apply.pending',
  'runs.stream',
  'spend.stream',
  'budget.stream',
  'whoami',
  'image.catalog.ls',
  'recipes.ls',
  // The models write's two halves (MW1, D2903), the thirty-seventh and
  // thirty-eighth: `models add` aims at an installation through the same
  // `settingsAimFlags` pair `settings set` takes (`internal/cli/models_add.go`,
  // `settingsAimFlags(cmd, &o.project, &o.config)`), and the write is a
  // project's own configuration -- the route's model list, the price entry and,
  // where the key is set, the `budget.allowed_models` entry it appends to -- so
  // the installation is resolved from the flags the row fixes, exactly as
  // `models ls` and the settings rows do.
  'models.add.plan',
  'models.add',
  // The image write's two halves (MW2, D2903), the thirty-ninth and fortieth:
  // `image add` aims at an installation through the cloud group's own flags
  // (`addCloudFlags`, `internal/cli/image_catalog.go`), and the write is a
  // project's own configuration -- the catalog entry, its definition and the
  // published node its runs are admitted by -- so the installation is resolved
  // from the flags the row fixes, exactly as `image ls` and the models write do.
  'image.add.plan',
  'image.add',
  // The fleet halt (the console-fixes plan's RH, D3530), the thirty-ninth:
  // `fugaro budget kill --all` halts every run of the installation's project, so
  // it resolves that installation through the same cloud flags every project
  // read and write here takes -- and it is the one row of this list that is a
  // kill rather than a read or a configuration write.
  'fleet.halt',
]
/** freshDirectory is a temporary directory this test owns, one per call. */
function freshDirectory(prefix = 'fugaro-console-test-'): string {
  // The canonical spelling: on macOS the temporary directory is reached through
  // the `/var -> /private/var` link, and a child reports its cwd as the
  // realpath, so a test comparing the two needs the realpath on both sides.
  return realpathSync(mkdtempSync(join(tmpdir(), prefix)))
}

/** only is the one entry a list is expected to hold, so "nothing was recorded"
 * fails here rather than making every later assertion vacuous. */
function only<T>(entries: readonly T[]): T {
  expect(entries).toHaveLength(1)
  const [entry] = entries
  if (entry === undefined) throw new Error('nothing was recorded')
  return entry
}

const ownedTemporaryDirectories: string[] = []

/** ownTemporaryDirectory points TMPDIR at a fresh directory this file owns, so a
 * test that reaches the private working directory's default base (a child of the
 * system temporary directory) neither needs nor creates anything on the machine
 * it runs on; the afterEach below removes it and restores TMPDIR. */
function ownTemporaryDirectory(): string {
  const owned = freshDirectory('fugaro-console-tmp-')
  ownedTemporaryDirectories.push(owned)
  vi.stubEnv('TMPDIR', owned)
  return owned
}

afterEach(() => {
  vi.unstubAllEnvs()
  for (const directory of ownedTemporaryDirectories.splice(0)) rmSync(directory, { recursive: true, force: true })
})

/** wrapperMarkerOf is the marker **this plan's** script printed: the readers
 * match that one and no other (a plan carries it because the nonce is drawn per
 * spawn -- `WslWrapper.marker`), so a case that puts a wrapper's line on a
 * scripted child's stderr has to ask the plan for it. */
function wrapperMarkerOf(plan: SpawnPlan): string {
  const wrapper = plan.wrapper
  if (wrapper === null) throw new Error('this plan carries no wrapper: it is the host route')
  return wrapper.marker
}

/** safeContext is the main-process state a plan is built from in a test.
 * `wsl` is the WSL route (T-C5) and is absent for the host route, which is the
 * ordinary case. */
function safeContext(overrides: {
  project?: string
  configPath?: string
  binaryPath?: string
  directory?: string
  appEnv?: Readonly<Record<string, string | undefined>>
  wsl?: WslRoute
} = {}): Parameters<typeof planFor>[2] {
  return {
    target: { project: overrides.project ?? PROJECT, ...(overrides.configPath === undefined ? {} : { configPath: overrides.configPath }) },
    binaryPath: overrides.binaryPath ?? '/opt/homebrew/bin/fugaro',
    directory: overrides.directory ?? '/Users/owner/src/fugaro',
    appEnv: overrides.appEnv ?? {},
    ...(overrides.wsl === undefined ? {} : { wsl: overrides.wsl }),
  }
}

/** LAUNCH_RUN_ID is a run id in `task.NewRunID`'s shape, for the one row whose
 * argv carries one. It is the launch's own id -- the main process generates it
 * (`src/main/launch.ts`) -- so every other row's context leaves it out, and
 * `argvFor` refuses an id on a row that has no `runIdFlag`. */
const LAUNCH_RUN_ID = '20261028-152618-a2fc'

/** SETTINGS_EDIT_CONTEXT is the two facts the settings write cannot be built
 * without (the settings-edit plan's C3): the phase and the layer, and both of
 * them are the main process's -- no schema key declares either. The loops over
 * the whole table supply them here, so the row that needs them is built like
 * every other one, and a row that starts requiring a third fact fails in the
 * loop that builds it. */
const SETTINGS_EDIT_CONTEXT = Object.freeze({ phase: 'narrowing', layer: 'project' } as const)

/** ROADMAP_MOVE_CONTEXT is the three words the move cannot be built without
 * (the dependency-graph plan's GV3.2). Every one of them is the **main
 * process's** -- the task's qualified id, the box the drop named or the CLI's
 * `none`, and the release the record holds for the task -- and the source spells
 * all three out of the graph document it read, so no schema key declares any of
 * them. The loops over the whole table supply them here, so the row that needs
 * them is built like every other one, and a row that starts requiring a fourth
 * fact fails in the loop that builds it. */
const ROADMAP_MOVE_CONTEXT = Object.freeze({ task: 'GV/GV3.2', to: 'a'.repeat(64), expect: '' } as const)

/** contextFor is the plan context one row is built with: `safeContext` for
 * every read, and the same plus the run id for the launch, which cannot be
 * built without one, the phase and the layer for the settings write, or the
 * move's three words for the roadmap write. A loop
 * over the whole table goes through here rather than asking each row what it
 * needs, so a row that starts requiring a new piece of main-process state fails
 * in the loop that builds it. */
function contextFor(
  operation: OperationName,
  overrides: Parameters<typeof safeContext>[0] = {},
): Parameters<typeof planFor>[2] {
  const context = safeContext(overrides)
  if (operation === 'run.launch') return { ...context, runId: LAUNCH_RUN_ID }
  if (operation === 'settings.edit') return { ...context, settingsEdit: SETTINGS_EDIT_CONTEXT }
  if (operation === 'roadmap.move') return { ...context, roadmapMove: ROADMAP_MOVE_CONTEXT }
  return context
}

/**
 * recordingSpawner is a `spawn` that never starts anything: it answers with a
 * child whose streams say nothing and whose exit is never emitted. It is for the
 * assertions about *what was handed to the spawner* -- the argv, `shell`, the
 * environment -- where a real process would only add noise.
 */
function recordingSpawner(): ChildSpawner & { readonly calls: readonly SpawnCall[] } {
  const calls: SpawnCall[] = []
  const spawner = ((command: string, args: readonly string[], options: SpawnOptionsLike) => {
    calls.push({ command, args, options })
    return fakeChild()
  }) as ChildSpawner & { calls: SpawnCall[] }
  Object.defineProperty(spawner, 'calls', { get: () => calls })
  return spawner
}

interface SpawnCall {
  readonly command: string
  readonly args: readonly string[]
  readonly options: SpawnOptionsLike
}

function fakeChild(): SpawnedChildLike {
  return {
    stdout: { on: () => undefined },
    stderr: { on: () => undefined },
    // Node emits `spawn` on the tick after the process exists, before any I/O.
    // This fake fires it at registration instead: the ordering the assertions
    // here depend on is the same (a spawn-log line exists before the child's
    // first byte), without a tick for every test to wait out. `scriptedChild`
    // below does the same, and `childThatNeverSpawns` is the other half.
    on: ((
      event: 'spawn' | 'error' | 'exit' | 'close',
      listener: (...args: unknown[]) => void,
    ) => {
      if (event === 'spawn') listener()
      return undefined
    }) as SpawnedChildLike['on'],
    kill: () => true,
  }
}

/** manualTimers is the supervisor's clock, as a test drives it: nothing fires
 * until the test says so, so a backoff is asserted rather than waited out. */
function manualTimers(): Timers & { fired(): readonly number[]; fire(): void; pending(): number } {
  const handles = new Map<number, { fn: () => void; ms: number }>()
  const firedDelays: number[] = []
  let next = 0
  return {
    setTimeout(fn: () => void, ms: number) {
      next += 1
      handles.set(next, { fn, ms })
      return next as unknown as ReturnType<typeof setTimeout>
    },
    clearTimeout(handle: ReturnType<typeof setTimeout>) {
      handles.delete(handle as unknown as number)
    },
    fired: () => firedDelays,
    pending: () => handles.size,
    fire() {
      const entries = [...handles.entries()]
      for (const [key, entry] of entries) {
        handles.delete(key)
        firedDelays.push(entry.ms)
        entry.fn()
      }
    },
  }
}

/**
 * scriptedChild is a child process whose streams, exit and close the test
 * drives, for the supervisor tests that must not depend on a real signal's
 * timing.
 *
 * The three events are separate on purpose, because Node separates them and the
 * order is the whole point of settling on `close`:
 *
 *   - `exit(code, signal)` is what Node does for an ordinary child -- `exit`
 *     and then `close`, with nothing in between -- and it is what most tests
 *     want;
 *   - `exitWithoutClose` fires `exit` alone, which is the real hazard: it is the
 *     window in which a last chunk can still arrive, and a reader that settled
 *     on `exit` has already handed back a torn value;
 *   - `close` fires `close` alone, to end that window.
 */
function scriptedChild(): SpawnedChildLike & {
  emitStdout(text: string | Buffer): void
  emitStderr(text: string | Buffer): void
  exit(code: number | null, signal: string | null): void
  exitWithoutClose(code: number | null, signal: string | null): void
  close(code: number | null, signal: string | null): void
  readonly killed: readonly (NodeJS.Signals | undefined)[]
  readonly destroyed: readonly string[]
} {
  const stdoutListeners: ((chunk: Buffer | string) => void)[] = []
  const stderrListeners: ((chunk: Buffer | string) => void)[] = []
  const exitListeners: ((code: number | null, signal: string | null) => void)[] = []
  const closeListeners: ((code: number | null, signal: string | null) => void)[] = []
  const errorListeners: ((error: Error) => void)[] = []
  const killed: (NodeJS.Signals | undefined)[] = []
  const destroyed: string[] = []
  const child = {
    stdout: {
      on: (_event: string, listener: (chunk: Buffer | string) => void) => stdoutListeners.push(listener),
      destroy: () => destroyed.push('stdout'),
    },
    stderr: {
      on: (_event: string, listener: (chunk: Buffer | string) => void) => stderrListeners.push(listener),
      destroy: () => destroyed.push('stderr'),
    },
    on(
      event: 'spawn' | 'error' | 'exit' | 'close',
      listener:
        | (() => void)
        | ((error: Error) => void)
        | ((code: number | null, signal: string | null) => void),
    ) {
      if (event === 'spawn') (listener as () => void)()
      else if (event === 'error') errorListeners.push(listener as (error: Error) => void)
      else if (event === 'exit') exitListeners.push(listener as (code: number | null, signal: string | null) => void)
      else closeListeners.push(listener as (code: number | null, signal: string | null) => void)
      return undefined
    },
    kill(signal?: NodeJS.Signals) {
      killed.push(signal)
      return true
    },
    emitStdout: (text: string | Buffer) => {
      for (const listener of stdoutListeners) listener(text)
    },
    emitStderr: (text: string | Buffer) => {
      for (const listener of stderrListeners) listener(text)
    },
    exitWithoutClose: (code: number | null, signal: string | null) => {
      for (const listener of exitListeners) listener(code, signal)
    },
    close: (code: number | null, signal: string | null) => {
      for (const listener of closeListeners) listener(code, signal)
    },
    exit: (code: number | null, signal: string | null) => {
      for (const listener of exitListeners) listener(code, signal)
      for (const listener of closeListeners) listener(code, signal)
    },
    killed,
    destroyed,
  }
  return child
}

// 15s rather than a few: the WSL cases wait on a second real Node process (the
// fake `wsl.exe` the stop starts), and a shared CI or developer machine under
// load can take seconds to start one. The bound only lengthens a failure.
async function waitFor(predicate: () => boolean, ms = 15_000): Promise<void> {
  const deadline = Date.now() + ms
  while (!predicate()) {
    if (Date.now() > deadline) throw new Error('waitFor timed out')
    await new Promise((resolve) => setTimeout(resolve, 10))
  }
}

/** CHILD_KEYS_WITHOUT_A_KEY is the environment a child receives when the
 * console's store holds no licence key to hand over. `CHILD_ENV_KEYS` is the
 * whole contract (`src/main/spawn.ts`), and `FUGARO_LICENCE_KEY` is written into
 * a child's environment only when there is a key for it (S2.7), so an
 * installation with none gives the child one key fewer -- and the WSL route
 * carries no key on any installation, which is why its cases assert this list
 * too. The hand-off itself, the key present, is asserted in
 * `test/unit/licence-store.test.ts`. */
const CHILD_KEYS_WITHOUT_A_KEY: readonly string[] = Object.freeze(
  CHILD_ENV_KEYS.filter((key) => key !== LICENCE_KEY_VAR),
)

/** CHILD_KEYS_WITHOUT_A_KEY_OR_PROJECT is what a child of a row that takes no
 * `--project` receives: the list above less `FUGARO_PROJECT`, which only a row
 * that takes the flag states (`childEnvironment`'s `takesProject`). The
 * handshake is such a row -- `version` is one of the three commands
 * `COMMANDS_WITHOUT_PROJECT` names -- and the key is **left out** rather than
 * written empty, because the variable is the CLI's own fallback for `--project`
 * (`localcfg.SelectInput.EnvProject`) and the console states which project a
 * child is aimed at only where it aims one. The wizard's two rows are the case
 * this earns its keep: a `setup` child handed the active installation's project
 * refuses the answers that name another one (`loadInitConfig`,
 * `internal/cli/init.go`). */
const CHILD_KEYS_WITHOUT_A_KEY_OR_PROJECT: readonly string[] = Object.freeze(
  CHILD_KEYS_WITHOUT_A_KEY.filter((key) => key !== 'FUGARO_PROJECT'),
)

describe('the spawn table and the argv it builds', () => {
  it('has one row per command-bearing operation, and none for the link', () => {
    expect(() => {
      assertSpawnSurface(SPAWN_COMMANDS)
    }).not.toThrow()
    const names = SPAWN_COMMANDS.map((row) => row.operation)
    expect(new Set(names).size).toBe(names.length)
    expect(names).not.toContain('link.openExternal')
  })

  it('carries the installation rail’s read as an ordinary row of the one table', () => {
    // The rail's read is the local `fugaro config list --json`
    // (`console/docs/json-contract.md` §6.8), which is how the console
    // discovers the installations on this machine without asking the operator
    // anything. Until the owner's design ruling of 2026-10-25 it was the picker
    // window's own row in a second table; the rail made it the dashboard's
    // operation, so it is a row of `SPAWN_COMMANDS` like any other and
    // `assertSpawnSurface` holds it to the same one-for-one rule.
    const row = SPAWN_COMMANDS.find((candidate) => candidate.operation === 'installation.list')
    expect(row?.words.join(' ')).toBe('config list --json')
    expect(row?.words.slice(0, 2).join(' ')).toBe(INSTALLATION_LIST_COMMAND)
    // No `--project`, no `--dir`, no arguments: it is a local read that needs
    // no project selected and opens no bucket (`internal/cli/config_list.go`).
    expect(COMMANDS_WITHOUT_PROJECT).toContain(INSTALLATION_LIST_COMMAND)
    expect(row?.takesProject).toBe(false)
    expect(row?.dirFlag).toBe(false)
    expect(row?.args).toEqual([])
    expect([...argvFor('installation.list', {}, { target: { project: 'acme' }, directory: '/tmp' })]).toEqual([
      'config',
      'list',
      '--json',
    ])
    // ...and the read that names another command is refused, so the table
    // cannot grow a second one without this failing.
    expect(() => {
      assertSpawnSurface([
        ...SPAWN_COMMANDS.filter((candidate) => candidate.operation !== 'installation.list'),
        { operation: 'installation.list', words: ['config', 'show', '--json'], takesProject: false, args: [], dirFlag: false },
      ])
    }).toThrow(/does not start with config list/)
  })

  it('fixes the design allow-list exactly: forty-three argvs, thirty commands, thirty-nine of them with --project', () => {
    // The design's §5.1 rule 6 table is the whole allow-list, argv for argv:
    // the rail's read (`config list --json`, the case above) used to be the
    // picker's own row in a second table until the owner's ruling of 2026-10-25,
    // plan GV2.1's `plan status --json` is the fourteenth -- and the graph
    // plan's `graph --json` (CG9a) sits beside it, the graph screen's other
    // read, whose one declared argument is the scope and nothing else, and
    // whose every word is otherwise the row's own -- and V2.5.1a's launch the
    // sixteenth -- the one row here that is a
    // write, and the one whose words carry `--task-file -` (the literal word
    // `-` puts the task on the child's stdin) -- and
    // console 0.119.0's models read the nineteenth, whose whole argv is
    // its own three words -- the group's one reachable word -- and the settings
    // read the twentieth, whose whole argv is its own two words and the
    // installation's, no argument a renderer can fill -- and the settings write
    // the twenty-first, whose words are the group alone: its subcommand, its key
    // and its value are arguments, so the row's own word is `settings` and the
    // rest of the argv is built from the main process's phase and layer. The
    // managed screens' plan's CM4 added the two managed reads -- `managed status
    // --json` and `project policy show --json`, the Project tab's managed state
    // and its published policy node -- and both are rows whose whole argv is
    // their own words: neither command has a positional word and both declare no
    // argument at all, which is what keeps a caller from naming a project, a
    // generation or a day (`src/main/ipc.ts`). The subscriptions plan's S4.2
    // added the seat estimate, `seats --json` -- the Project tab's advisory
    // count of who launches jobs, whose whole argv is its own two words and the
    // installation's: the 90 days it is measured over are the command's own and
    // no flag moves them, so a caller can name nothing. The dependency-graph
    // plan's GV3.2 added the twenty-eighth: the record's move,
    // `coordinator roadmap move --json`, the console's third write. Its
    // positional word and its `--to` are the two arguments a renderer names as
    // ids and the main process spells, and its `--expect` is no argument at all
    // -- it is the release the document recorded for the node, which the row's
    // own `expectFlag` emits -- and the roles-and-scopes plan's RS7 added the
    // members read, `user ls --json`, the Members view's own argv: the `user`
    // group's one reachable word, whose one argument is the repository a role is
    // asked about and which the caller may leave out. The repos-management
    // plan's RE5 added the thirty-first and thirty-second argvs: `project repos
    // ls --json` and `project repos status --json`, the Project tab's view of
    // what the project has enrolled and the per-repository doctor that says
    // whether one of them can start a run. Both are the managed reads' shape --
    // the row's own words and the installation's two, no argument at all, which
    // is what keeps `status`'s optional positional repository out of a caller's
    // reach -- and both take `--project`, so they are two more rows over two
    // more commands in the count below. The console-fixes plan's CG7a added the
    // row above the two managed reads: the orchestrator map, `orchestrator map
    // --json`, the Coordinator tab's map of the project's active orchestrators
    // and the coordinator's own heartbeat, whose whole argv is the row's own
    // words and the installation's two -- no argument a caller can fill, like
    // the declarations read above it. It is the one row here whose command a
    // released CLI has not got (it is registered from `ee/`), which is why the
    // read itself sits behind `ORCHESTRATOR_MAP_CLI_FLOOR`. The Go
    // side pins
    // the document's list (`internal/cli/docs_desktop_console_test.go`,
    // TestDocsDesktopConsoleDesignAllowListIsExactArgv) and this case pins the
    // console's; the two are held in step by hand on purpose. The
    // composite-commands plan's AP8 added the last row here: the pending-steps
    // read, `apply --status --json`, whose `--status` is a word of the command
    // path and not a flag a caller controls -- the bare `apply` is the chain
    // that runs what is owed, and the word is the whole difference between the
    // write and this read. The console-fixes plan's RH added the last, the
    // forty-third: the fleet halt, `budget kill --all`, the one row here that is
    // a kill. Its argv continues with `--reason <the halt's own sentence>`,
    // which is a column of the row rather than a word of its command path
    // (`reasonFlag`), so the three words below are the words a caller can see --
    // and the sentence itself is the contract's own
    // (`src/shared/halt.ts`'s `HALT_REASON`), held by the metacharacter case
    // further down.
    expect([...SPAWN_COMMANDS].map((row) => row.words.join(' '))).toEqual([
      'watch --json',
      'budget show --json',
      'report --json',
      'runs ls --json',
      'runs stats --json',
      'runs summary --json',
      'plan status --json',
      'graph --json',
      // The same command as a live feed (the graph plan's CG9b): the feed a
      // screen subscribes to while the Graph tab is on screen, whose `--watch`
      // is a word of the command path rather than a flag a caller controls.
      'graph --watch --json',
      // The record's move (the dependency-graph plan's GV3.2): the Graph
      // screen's drag, and this surface's third write. It sits beside the two
      // graph rows because the record it writes is the one the Graph draws, and
      // its words are the command, its own `--json` and the installation's two
      // -- the task, the box and the release the record holds for the task are
      // the row's arguments, built by the main process out of the document it
      // read.
      'coordinator roadmap move --json',
      'diagnose --json',
      'logs --json',
      'logs --url',
      'secrets ls --json',
      'accounts ls --json',
      'models ls --json',
      // The models write's two phases (MW1, D2903): the plan's argv is the
      // write's with `--dry-run --json` on it, and both carry `--no-apply` --
      // the console's own word, so the change is saved and the publish is owed
      // rather than run, which is what the window shows. The three `=`-form
      // values and the model ID behind `--` are the arguments the two rows
      // declare; the two project flags are this row's own words.
      'models add --no-apply --dry-run --json',
      'models add --no-apply',
      // The image write's two phases (MW2, D2903): the same shape as the models
      // write above and one word different at the head -- `image add` -- and the
      // plan is the write's with `--dry-run --json` on it, both carrying
      // `--no-apply` so nothing is built. The three `=`-form values and the
      // entry's name behind `--` are the two rows' arguments; the two project
      // flags are this row's own words.
      'image add --no-apply --dry-run --json',
      'image add --no-apply',
      'settings --json',
      'settings',
      'version',
      'doctor --json',
      'config list --json',
      // The orchestrator map (the console-fixes plan's CG7a, D3221; C-ORCH's
      // document, `internal/orchestrator/mapdoc.go`): the Coordinator tab's map
      // of the project's active orchestrators, which is the declarations read's
      // shape -- the whole argv is the row's own words and there is no argument
      // a caller can fill. The command is registered from `ee/` and no release
      // carries it yet, so the read sits behind `ORCHESTRATOR_MAP_CLI_FLOOR`
      // (`src/shared/version.ts`) and below that floor the tab names the CLI
      // version it needs instead of spawning this row; the row is on the table
      // because it is the allow-list's entry, and the one independent review it
      // needs is the same task's.
      'orchestrator map --json',
      // The two managed reads (the managed screens' plan's CM4): the Project
      // tab's managed state with its audit trail, and the published policy node
      // its runs read. Both rows are the command and `--json` and nothing else
      // -- no argument of any kind -- and the two project flags are this row's
      // own words, filled from the chosen installation like every other row's.
      'managed status --json',
      'project policy show --json',
      // The project's enrolled repositories (the repos-management plan's RE5,
      // D2413): the Project tab's view of what the project has enrolled, and the
      // per-repository doctor that says whether one of them can start a run.
      // Both rows are the command and `--json` and nothing else -- no argument
      // of any kind, so `project repos status`'s optional positional repository
      // is unreachable -- and the two project flags are this row's own words,
      // filled from the chosen installation like every other row's.
      'project repos ls --json',
      'project repos status --json',
      // The seat estimate (subscriptions plan S4.2): the Project tab's advisory
      // read, whose argv is the command, its one fixed flag and the
      // installation's two words -- there is no argument for a caller to fill.
      'seats --json',
      // The Members view's read (the roles-and-scopes plan's RS7): the `user`
      // group's one reachable word, so the row's whole argv is the group, the
      // subcommand and the one fixed flag. Its `--repo R` is the operation's one
      // argument (optional, and taken out of this list like every other
      // argument), and its two project flags are the installation's.
      'user ls --json',
      'run --task-file - --json',
      // The pending-steps read (the composite-commands plan's AP8): the three
      // words the row's `command` and its one fixed flag make, with the
      // installation's two project flags taken out like every other row's. No
      // argument of a caller's is in it -- the command takes none.
      'apply --status --json',
      // The console-improvements plan's AL added the last eight. The three
      // feeds are the reads above with `--stream` on their command path, so
      // each one is a second row of a command already here (`report`'s and
      // `budget show`'s are the two `--stream` spellings RS3 and RS4
      // register), and `--stream` is a word of the command path rather than a
      // flag a caller controls, exactly as `graph --watch` and `apply
      // --status` are.
      'runs ls --stream --json',
      'report --stream --json',
      'budget show --stream --json',
      // The caller's own role (WH1): the `user` group's second row, whose
      // `--me` is on the command path for the same reason -- the roster reads
      // every member and this one reads the caller, and the word is the whole
      // difference.
      'user ls --me --json',
      // The image catalog and the recipes (the console's Code tab): the
      // commands' own words and `--json`, with no argument of a caller's --
      // `image ls`'s `--shared` is a different inventory and is not reachable
      // here, because the row does not name it.
      'image ls --json',
      'recipes ls --json',
      // The wizard (ST2): its answers arrive on the child's stdin as the
      // literal `-` (the same word `run --task-file -` uses), so no file
      // exists for another process to change between a check and the CLI's
      // read, and `--plan-only` and `--events` are on the command path -- the
      // bare `setup` is the run that applies, and the word is the whole
      // difference between the plan and it.
      'setup --plan-only --answers-file - --events --json',
      'setup --answers-file - --events --json',
      // The fleet halt (the console-fixes plan's RH, D3530): the whole project
      // and nothing narrower -- `--all` is the installation's own scope word,
      // and the two scopes that would name a repository or a workspace are
      // never-table rows -- with the contract's reason in the column above and
      // the installation's two project flags, which is what makes the halt the
      // forty-third argv and the thirtieth command here.
      'budget kill --all',
    ])
    // The rows that take the flag (addCloudFlags, internal/cli/cloud.go:51) are
    // thirty-nine rows over thirty commands -- the fleet halt (RH) is the last
    // of both, since `budget kill` is a command no other row here drives -- the
    // wizard's two rows are
    // not among them, and that is the one place the console leaves a flag of a
    // command it drives alone: `setup` *has* `--project`, and passing it would
    // aim the run at the installation it exists to create
    // (`COMMANDS_WITHOUT_PROJECT`). Of the rest, `logs` has two
    // rows, `--json` and `--url`, and neither of them may be the one that
    // forgets --project; `settings` (a read and a write), `graph` (a read and
    // its feed), `models add` (a dry run and the write it is of), `image add`
    // (the same pair), and AL's `budget show`, `report`, `runs ls` and `user ls`
    // (a read and its own stream or its `--me`) have two each as well.
    // A word is a flag or a separator if it begins with `-`, which is what
    // keeps the launch's literal `-` -- the argv word that means "read the task
    // from stdin" -- out of the command path it is compared as.
    const commandsWithProject = SPAWN_COMMANDS.filter((row) => row.takesProject).map((row) =>
      row.words.filter((word) => !word.startsWith('-')).join(' '),
    )
    expect(new Set(commandsWithProject)).toEqual(
      new Set([
        'watch',
        'budget show',
        'report',
        'runs ls',
        'runs stats',
        'runs summary',
        'plan status',
        'graph',
        'diagnose',
        'logs',
        'secrets ls',
        'accounts ls',
        'models ls',
        // The models write's two rows (MW1, D2903) are two more rows over one
        // more command: the plan's command path continues the write's, so the
        // two words below `models add` are the mode words and the command is
        // this one.
        'models add',
        // The image write's two rows (MW2, D2903) are two more rows over one
        // more command, for the models write's reason exactly.
        'image add',
        'settings',
        'doctor',
        // The orchestrator map (CG7a): the second row of the Coordinator tab's
        // own family, and a command no release carries yet.
        'orchestrator map',
        'managed status',
        'project policy show',
        'project repos ls',
        'project repos status',
        'seats',
        'user ls',
        'coordinator roadmap move',
        'run',
        'apply',
        // AL's two commands that were not already here: the three feeds and
        // the caller's own role share their commands with rows above, and
        // `image ls` and `recipes ls` are new. **`setup` is deliberately not
        // here**: AL added the wizard's two rows, and they are the rows that
        // take no flag (the case below).
        'image ls',
        'recipes ls',
        // The fleet halt (RH, D3530): the only kill in reach, and the only row
        // here whose command is under the budget group.
        'budget kill',
      ]),
    )
    expect(SPAWN_COMMANDS.filter((row) => row.takesProject)).toHaveLength(39)
    // ...and the table's own flags agree with the list the tests above use.
    for (const row of SPAWN_COMMANDS) {
      expect(row.takesProject, row.operation).toBe(COMMANDS_TAKING_PROJECT.includes(row.operation))
    }
  })

  it.each(SPAWN_COMMANDS.map((row) => [row.operation, row] as const))(
    '%s puts --project on its argv, from the chosen installation, and tells the child the same project',
    (_name, row: SpawnCommand) => {
      const context = contextFor(row.operation, { project: 'chosen' })
      const argv = argvFor(row.operation, {}, context)
      // The expectation is written out here rather than read from the row: a
      // test that asks the table what it contains cannot catch the table
      // changing, and "does `watch` carry --project" is the whole question.
      if (COMMANDS_TAKING_PROJECT.includes(row.operation)) {
        expect(argv).toContain('--project')
        expect(argv[argv.indexOf('--project') + 1]).toBe('chosen')
        expect(planFor(row.operation, {}, context).env['FUGARO_PROJECT']).toBe('chosen')
      } else {
        // `COMMANDS_WITHOUT_PROJECT` is keyed by the *command*, not by the
        // operation (`assertSpawnSurface` reads it that way), so the row's own
        // words are what it is asked about.
        expect(COMMANDS_WITHOUT_PROJECT).toContain(row.words.filter((word) => !word.startsWith('-')).join(' '))
        expect(argv).not.toContain('--project')
        expect(argv).not.toContain('--config')
        // ...and **the child is told no project either**, which is the half that
        // makes the wizard able to create one: `$FUGARO_PROJECT` is the CLI's
        // own fallback for `--project` (`localcfg.SelectInput.EnvProject`), so
        // the flag's absence is not enough on its own -- a child handed the
        // active installation would still select it and refuse the answers
        // (`loadInitConfig`, `internal/cli/init.go`).
        expect(planFor(row.operation, {}, context).env['FUGARO_PROJECT']).toBeUndefined()
      }
    },
  )

  it('graph.read argv is exactly the declared row', () => {
    // `fugaro graph --json [--source <v>]` (CG9a; the graph plan's H1 and
    // `console/docs/json-contract.md` §6.22). The row is the whole of what this
    // console may say to the command, so it is written out here rather than read
    // back off the table: the words, the one declared argument and its flag, and
    // the installation's two flags behind them.
    const row = SPAWN_COMMANDS.find((candidate) => candidate.operation === 'graph.read')
    expect(row?.words.join(' ')).toBe('graph --json')
    expect(row?.takesProject).toBe(true)
    expect(row?.dirFlag).toBe(false)
    expect(row?.args).toEqual([{ key: 'source', flag: '--source', kind: 'value' }])
    // `--source` is on the module's own flag list, which is what `assertArgvFlags`
    // holds every emitted word to.
    expect(SPAWN_FLAGS).toContain('--source')

    // With no argument the argv is the command's own default: the CLI reads
    // `all`, so the console does not have to say it.
    expect([...argvFor('graph.read', {}, safeContext())]).toEqual(['graph', '--json', '--project', PROJECT])
    // With one, the value is the word after `--source`, and the installation's
    // flags follow it.
    expect([...argvFor('graph.read', { source: 'coordinator' }, safeContext())]).toEqual([
      'graph',
      '--json',
      '--source',
      'coordinator',
      '--project',
      PROJECT,
    ])
    // ...and it is a value and never a word of the command: a source spelled as
    // a flag, or as a flag and a value, is refused by the argv builder's own
    // whitelist before any child exists. The pattern half is `ipc.ts`'s below.
    for (const value of ['--watch', '-x', 'all --source local:o1', 'local:o1\n--json']) {
      expect(() => argvFor('graph.read', { source: value }, safeContext()), value).toThrow()
    }
    // An undeclared key cannot smuggle a word in either: the row's arguments are
    // the whole of what reaches this argv.
    expect(() => argvFor('graph.read', { watch: true } as never, safeContext())).toThrow(/does not declare/)
  })

  it('roadmap.move argv is exactly the declared row, and its three words are the main process’s', () => {
    // `fugaro coordinator roadmap move <plan>/<task> --to <release|none>
    // --expect <release|none> --json` (the dependency-graph plan's GV3.2;
    // `console/docs/json-contract.md` §6.25). Written out here rather than read
    // back off the table, for `graph.read`'s reason: the row is the whole of
    // what this console may say to the command, and "which word does the drag
    // put where" is the question.
    const row = SPAWN_COMMANDS.find((candidate) => candidate.operation === 'roadmap.move')
    expect(row?.words.join(' ')).toBe('coordinator roadmap move --json')
    expect(row?.takesProject).toBe(true)
    expect(row?.dirFlag).toBe(false)
    expect(row?.expectFlag).toBe('--expect')
    expect(row?.args).toEqual([
      { key: 'node', flag: null, kind: 'roadmapTask' },
      { key: 'toRelease', flag: '--to', kind: 'roadmapRelease' },
      { key: 'confirmed', flag: null, kind: 'boolean' },
    ])
    // Both flags are on the module's own list, which is what `assertArgvFlags`
    // holds every emitted word to, and the two roadmap kinds are words of this
    // row alone (`assertSpawnSurface`).
    expect(SPAWN_FLAGS).toContain('--to')
    expect(SPAWN_FLAGS).toContain('--expect')

    // `node` and `toRelease` are the payload's -- the node's **document key**
    // and the box's key -- and neither is emitted: the positional word is the
    // document's own `id` for that node (`<plan>/<task>`, D2111), the `--to`
    // word is the box's key or the CLI's `none`, and `--expect` is the release
    // the document recorded for the task, which is GV3.1's compare-and-set. The
    // context below is deliberately **not** what the payload says, so a row that
    // read the payload for either word would fail here.
    const node = 'coordinator:plans/gv/plan.md#GV3.2'
    const box = 'b'.repeat(64)
    const rest = 'c'.repeat(64)
    const move = { ...safeContext(), roadmapMove: { task: 'gv/plan.md/GV3.2', to: box, expect: rest } }
    expect([...argvFor('roadmap.move', { node, toRelease: 'd'.repeat(64) }, move)]).toEqual([
      'coordinator',
      'roadmap',
      'move',
      '--json',
      'gv/plan.md/GV3.2',
      '--to',
      box,
      '--expect',
      rest,
      '--project',
      PROJECT,
    ])
    // A node the payload names is never a word: the key it sent chose which
    // node's `id` the main process spells, and it is that id -- not the key --
    // that reaches the argv.
    expect([...argvFor('roadmap.move', { node, toRelease: box }, contextFor('roadmap.move'))]).not.toContain(node)
    // The unassign is the CLI's own word for the empty key, spelled here rather
    // than by whoever dropped the task -- and it is spelled for both of the
    // words a move takes, so an unassigned task moved out of a box reads `none`
    // twice.
    const unassign = { ...safeContext(), roadmapMove: { task: 'gv/plan.md/GV3.2', to: '', expect: '' } }
    expect([...argvFor('roadmap.move', { node, toRelease: '' }, unassign)].filter((word) => word === 'none')).toHaveLength(2)
    // An undeclared key cannot smuggle a word in either.
    expect(() => argvFor('roadmap.move', { node, toRelease: box, expect: 'x' } as never, contextFor('roadmap.move'))).toThrow(
      /does not declare/,
    )
    // **The words a renderer names never reach the argv**: the two the row
    // declares are ids, and the third -- `--expect`, which is no argument of the
    // row at all -- is the release the main process read. A move built with no
    // main-process context is not a shorter argv: it is refused.
    expect(() => argvFor('roadmap.move', { node, toRelease: box }, safeContext())).toThrow(/has no move to spell/)
  })

  it('refuses a move word that is merely long by its length, and not by its alphabet', () => {
    // **A task id longer than any argv element may be is not a bad spelling.**
    // The word is the document's own `<plan>/<task>` and every character of it is
    // one `isSafeArgumentValue` admits, so the only true sentence about it names
    // the bound it passed (`MAX_ARGUMENT_LENGTH`) -- and that bound is also the
    // node key's own in `ipc.ts`, which is what keeps a key from being admitted
    // by the schema and refused here, one step later, for the wrong reason.
    const long = 'gv/plan.md/'.concat('x'.repeat(MAX_ARGUMENT_LENGTH))
    const move = { ...safeContext(), roadmapMove: { task: long, to: 'a'.repeat(64), expect: '' } }
    expect(() => argvFor('roadmap.move', { node: 'coordinator:gv/T1', toRelease: 'a'.repeat(64) }, move)).toThrow(
      `roadmap.move's node is longer than ${String(MAX_ARGUMENT_LENGTH)} characters`,
    )
    // One character inside the bound is a command line like any other: the guard
    // is the whole of the check, so nothing about the task's own text is read.
    const fits = 'x'.repeat(MAX_ARGUMENT_LENGTH)
    const ok = { ...safeContext(), roadmapMove: { task: fits, to: 'a'.repeat(64), expect: '' } }
    expect([...argvFor('roadmap.move', { node: 'coordinator:gv/T1', toRelease: 'a'.repeat(64) }, ok)]).toContain(fits)
    // And a word the bound does not explain is still refused by the alphabet's
    // own sentence: the length is asked first, and only it.
    const newline = { ...safeContext(), roadmapMove: { task: 'gv/plan.md\nT1', to: 'a'.repeat(64), expect: '' } }
    expect(() => argvFor('roadmap.move', { node: 'coordinator:gv/T1', toRelease: 'a'.repeat(64) }, newline)).toThrow(
      "roadmap.move's node is not a value this console will pass to the CLI",
    )
  })

  it('setup’s two argvs are exactly the wizard’s, and no payload can widen them', () => {
    // `fugaro setup --plan-only --answers-file - --events --json` and `fugaro
    // setup --answers-file - --events --json` (the console improvements plan's
    // AL and ST2; design §5.1, D2904). Written out here rather than read back
    // off the table, for `graph.read`'s reason: the row is the whole of what
    // this console may say to the command, and the two questions are which word
    // decides that the run is a plan, and where the answers come from.
    const plan = SPAWN_COMMANDS.find((row) => row.operation === 'setup.plan')
    const apply = SPAWN_COMMANDS.find((row) => row.operation === 'setup.apply')
    expect(plan?.words.join(' ')).toBe('setup --plan-only --answers-file - --events --json')
    expect(apply?.words.join(' ')).toBe('setup --answers-file - --events --json')
    // The mode word is the whole difference between the two rows and it is in
    // the **command path**, not in a payload: a renderer that could turn
    // `--plan-only` off could make the plan window's own button converge the
    // installation.
    //
    // **`takesProject` is false on both, and not because the command lacks the
    // flag**: `addCloudFlags` is on `setup` (`internal/cli/init.go`), and the
    // console must still not pass it. The run creates the installation its
    // answers name, and `loadInitConfig` refuses answers whose `name` differs
    // from the project `--project`/`$FUGARO_PROJECT` selects -- so a wizard
    // aimed at the active installation could never create another, and a first
    // run, with no installation at all, could not build this argv.
    expect(plan?.takesProject).toBe(false)
    expect(apply?.takesProject).toBe(false)
    expect(plan?.dirFlag).toBe(false)
    expect(apply?.dirFlag).toBe(false)
    for (const row of [plan, apply]) {
      expect(row?.words).not.toContain('--project')
      expect(row?.words).not.toContain('--config')
    }
    for (const flag of ['--plan-only', '--answers-file', '--events']) {
      expect(SPAWN_FLAGS, flag).toContain(flag)
    }

    // The plan's answers are its one argument, and the kind is `stdin`: it
    // reaches **no argv word at all** (the `-` in the row's own words is the
    // literal that means "read it on standard input", exactly as `run
    // --task-file -`'s is). The apply declares **no argument**: the answers
    // file it hands the child is the one main held when it showed the plan
    // window, so there is no member a renderer could slip a second set of
    // answers in through.
    expect(plan?.args).toEqual([{ key: 'answers', flag: null, kind: 'stdin' }])
    expect(apply?.args).toEqual([])

    const answers = {
      gcp_project: 'aurora-prod',
      region: 'europe-west1',
      name: 'aurora',
      rigor: 'startup',
      bake_repos: false,
    }
    // The string main's validator hands over is the document itself (it is the
    // bytes of `stdinBytes`), and it is not a word of any argv.
    const file = JSON.stringify({ version: 1, ...answers })
    const planArgv = [...argvFor('setup.plan', { answers: file }, safeContext())]
    const applyArgv = [...argvFor('setup.apply', {}, safeContext())]
    expect(planArgv).toEqual(['setup', '--plan-only', '--answers-file', '-', '--events', '--json'])
    expect(applyArgv).toEqual(['setup', '--answers-file', '-', '--events', '--json'])
    // **And the argv the run is actually started with is built from one
    // installation and the first run's none.** A first run has no installation
    // at all -- `NO_INSTALLATION_TARGET`, whose project is the empty string --
    // and `--project ''` is a value `isSafeInstallationValue` refuses, so a row
    // that took the flag could not be spawned there at all. This is the case
    // that says the console can build both argvs with nothing chosen, which is
    // the whole of what the first-run wizard needs.
    const freshRun = { ...safeContext(), target: { project: '' } }
    expect([...argvFor('setup.plan', { answers: file }, freshRun)]).toEqual(planArgv)
    expect([...argvFor('setup.apply', {}, freshRun)]).toEqual(applyArgv)
    for (const operation of ['setup.plan', 'setup.apply'] as const) {
      const built = planFor(operation, operation === 'setup.plan' ? { answers: file } : {}, safeContext())
      // Neither the argv nor the environment names a project: the child is
      // handed the answers and nothing that would select the installation the
      // run exists to create (`childEnvironment`).
      expect(built.env['FUGARO_PROJECT']).toBeUndefined()
      expect(built.argv).not.toContain('--project')
      expect(built.argv).not.toContain('--config')
    }
    for (const argv of [planArgv, applyArgv]) {
      expect(argv).not.toContain(file)
      // `-` is the only file word there is, and it is the row's own.
      expect(argv.filter((word) => word === '-')).toHaveLength(1)
      expect(argv).not.toContain('--yes')
    }

    // **`--yes` is a word this console may never spawn.** It is on no
    // `SPAWN_FLAGS` entry, so a row, an argument or a later edit that emitted it
    // is refused at spawn time -- and the refusal names the operation and the
    // word rather than passing it to a child.
    expect(SPAWN_FLAGS).not.toContain('--yes')
    expect(() => assertArgvFlags('setup.apply', [...applyArgv, '--yes'])).toThrow(
      'setup.apply would emit --yes, which is not a flag this console may spawn',
    )
    expect(() =>
      assertSpawnSurface(
        SPAWN_COMMANDS.map((row) =>
          row.operation === 'setup.apply' ? { ...row, words: [...row.words, '--yes'] } : row,
        ),
      ),
    ).toThrow(/setup\.apply would emit --yes/)

    // **A renderer-chosen answers path has nowhere to go either.** The apply
    // declares no argument at all, so a payload naming an `--answers-file` is
    // refused before any argv is built -- and the plan's own `answers` is the
    // document's text, never a path, because `ipc.ts`'s validator refuses a
    // path-shaped answer member (`ipc.test.ts` pins that half).
    expect(() => argvFor('setup.apply', { answersFile: '/tmp/wizard.json' } as never, safeContext())).toThrow(
      /does not declare/,
    )
    expect(() => argvFor('setup.plan', { answers: answers, path: '/tmp/wizard.json' } as never, safeContext())).toThrow(
      /does not declare/,
    )
    // ...and the whole table still passes every check, so none of the above is
    // a case that refuses the real rows.
    expect(() => assertSpawnSurface(SPAWN_COMMANDS)).not.toThrow()
  })

  it('keys a subscription on the arguments that reach a word, and no others', () => {
    // The bound source and the fixture both name a live child by what it was
    // spawned with, so the two calls a screen makes for one child must build one
    // key. `graph.watch`'s calls differ by `visible`: the poll names the scope,
    // the stop adds `visible: false` for the tab that went away, and the row
    // declares that argument with no flag -- `argvFor` emits no word for it, so
    // it is no part of the child's identity and `keyedArguments` drops it here.
    expect(keyedArguments('graph.watch', { source: 'all' })).toEqual({ source: 'all' })
    expect(keyedArguments('graph.watch', { source: 'all', visible: false })).toEqual({ source: 'all' })
    // `visible: true` is dropped too: it is not a word either, and a screen that
    // sent it would otherwise name a second child that never existed.
    expect(keyedArguments('graph.watch', { source: 'all', visible: true })).toEqual({ source: 'all' })
    // Every argument of the live feed does reach a word, so its key is the whole
    // object and a per-repository subscription stays its own child.
    expect(keyedArguments('live.watch', { repo: 'r-1a2b3c4d/r-5e6f7a8b' })).toEqual({ repo: 'r-1a2b3c4d/r-5e6f7a8b' })
    // An undeclared key is kept rather than dropped: `argvFor` is where it is
    // refused, by name, and a key merged away here would let a payload the row
    // never saw answer an existing child of the same scope.
    expect(keyedArguments('graph.watch', { source: 'all', watch: true } as never)).toEqual({
      source: 'all',
      watch: true,
    })
  })

  it('a source value outside the pattern is refused before any spawn', () => {
    // H1's closed set, checked where the renderer's payload is checked
    // (`src/main/ipc.ts`): `all`, `coordinator`, and an id-carrying scope whose
    // id is a project name -- one lower-case letter or digit then up to 39 more
    // of those or a hyphen -- optionally `~` and a name of the same alphabet,
    // which is the named-orchestrator form C-ORCH's own id rule gives the CLI
    // (the console-fixes plan's CG7a, F40; the read that spends it is behind
    // `ORCHESTRATOR_MAP_CLI_FLOOR`, and below it the tab says so rather than
    // reaching here). Everything else is refused **before a child exists** -- so
    // a string the renderer chose never reaches a path, another flag or a read.
    const refused = [
      '../../etc/passwd',
      'orchestrator:../..',
      'orchestrator:',
      'local:',
      'ALL',
      'ORCHESTRATOR:o1',
      'co-ordinator',
      'orchestrator:O1',
      'orchestrator:o.1',
      'orchestrator:-o1',
      // The named form's own edges: a `~` with no name after it, one with no
      // project before it, and a name that is not the CLI's alphabet.
      'orchestrator:o1~',
      'orchestrator:~o1',
      'local:~blue',
      'orchestrator:o1~O1',
      'orchestrator:o1~a.1',
      'orchestrator:o1~a b',
      // 41 characters, which the pattern's own ceiling refuses: at `local:`'s
      // length the value is still shorter than the bound below, so what refuses
      // it is the grammar and not the length.
      `local:${'a'.repeat(41)}`,
      `orchestrator:o1~${'b'.repeat(41)}`,
      'orchestrator:o1 --watch',
      'all --source coordinator',
      '',
    ]
    for (const source of refused) {
      const decision = validateArguments('graph.read', { source })
      expect(decision.ok, JSON.stringify(source)).toBe(false)
      // The refusal is this module's own sentence: it names the key and the
      // grammar, and it is the *same* sentence whatever arrived -- so nothing a
      // renderer sent is echoed back into a string a screen draws, and no
      // hostile value can be made to leave a trace of itself in a refusal
      // (which is why the sentence carries the pattern's own `orchestrator:`).
      expect(decision.ok ? '' : decision.reason, JSON.stringify(source)).toBe(
        'source must be all, coordinator, or orchestrator:<id> / local:<id> with an id of a project name, optionally ~ and a name of 1 to 40 characters of a-z, 0-9 and -',
      )
    }
    // A value longer than the pattern could ever accept is refused by the
    // bound (`MAX_GRAPH_SCOPE_LENGTH`, the longest value the pattern admits)
    // rather than by the grammar, so a hostile payload cannot make the regular
    // expression work; and the bound is not tighter than the pattern, which the
    // boundary ids below are here to say.
    const overlong = validateArguments('graph.read', { source: `orchestrator:${'a'.repeat(95)}` })
    expect(overlong.ok).toBe(false)
    expect(overlong.ok ? '' : overlong.reason).toContain('longer than')
    // A `~` does not raise the bound: the named form's whole id is 81
    // characters and the value is refused at the same 94 as the unnamed one.
    const overlongNamed = validateArguments('graph.read', { source: `orchestrator:${'a'.repeat(42)}~${'b'.repeat(42)}` })
    expect(overlongNamed.ok).toBe(false)
    expect(overlongNamed.ok ? '' : overlongNamed.reason).toContain('longer than')
    // The four the pattern admits, the boundary id no `~` (40 characters is the
    // longest project name the CLI's own pattern takes), and the named form's
    // boundary: 40 and 40 either side of the `~`, the longest orchestrator id
    // C-ORCH's rule can build.
    for (const source of [
      'all',
      'coordinator',
      'orchestrator:o1',
      'local:o-1',
      `local:${'a'.repeat(40)}`,
      'orchestrator:o1~blue',
      'local:o-1~blue-2',
      `orchestrator:${'a'.repeat(40)}~${'b'.repeat(40)}`,
    ]) {
      expect(validateArguments('graph.read', { source }).ok, source).toBe(true)
    }
    // A payload that is not a string at all is refused too.
    for (const source of [7, null, ['all'], { source: 'all' }, true]) {
      expect(validateArguments('graph.read', { source }).ok, JSON.stringify(source)).toBe(false)
    }
  })

  it('the child env is exactly CHILD_ENV_KEYS', () => {
    // The graph read opens the project's database through the child's own
    // credential, and the child is what carries it: this process hands it the
    // keys `CHILD_ENV_KEYS` names and nothing else -- one fewer than the list,
    // because this installation holds no licence key for the store to hand over
    // (S2.7), which is why the licence variable's planted value is asserted
    // absent below. The app's own environment -- an Anthropic key, an ADC path,
    // an ambient project selection -- is not merged in, which is the rule
    // `CHILD_ENV_KEYS` exists for. The app environment below is
    // **saturated**: every key of the boundary is present in it (so a key the
    // module dropped would be a key missing from the answer rather than a key
    // nothing supplied) beside the four the console must never pass on.
    const appEnv: Record<string, string> = {
      ANTHROPIC_API_KEY: 'not-a-real-key',
      GOOGLE_APPLICATION_CREDENTIALS: '/tmp/not-a-real-adc.json',
      AWS_SECRET_ACCESS_KEY: 'not-a-real-secret',
      GITHUB_TOKEN: 'not-a-real-token',
      FUGARO_PROJECT: 'another-project',
    }
    for (const key of CHILD_ENV_KEYS) appEnv[key] = appEnv[key] ?? `/tmp/not-a-real/${key}`
    const env = childEnvironment({
      target: { project: PROJECT },
      binaryPath: '/opt/homebrew/bin/fugaro',
      appEnv,
    })
    expect(Object.keys(env).sort()).toEqual([...CHILD_KEYS_WITHOUT_A_KEY].sort())
    // The one project fact the child gets is the chosen installation's, never
    // the app environment's.
    expect(env['FUGARO_PROJECT']).toBe(PROJECT)
    for (const forbidden of [
      'ANTHROPIC_API_KEY',
      'GOOGLE_APPLICATION_CREDENTIALS',
      'AWS_SECRET_ACCESS_KEY',
      'GITHUB_TOKEN',
    ]) {
      expect(env[forbidden], forbidden).toBeUndefined()
    }
    // The app environment is saturated, so it holds a licence key of its own --
    // and the store is the only source a child's key can come from: this call
    // hands the child none, and the variable the app was started with is skipped
    // exactly as `PATH` is (S2.7).
    expect(appEnv[LICENCE_KEY_VAR]).toBeDefined()
    expect(env[LICENCE_KEY_VAR]).toBeUndefined()
  })


  it('runs the version handshake bare: `fugaro version` and nothing else', () => {
    // Both halves of the plan's red step are this test and the one above: a
    // console that appended --project here fails on launch with
    // `unknown flag: --project` (newVersionCmd is cobra.NoArgs with no Flags),
    // and a console that left it off watch shows another installation's numbers.
    expect([...argvFor('cli.version', {}, safeContext())]).toEqual(['version'])
    expect(spawnCommandFor('cli.version').takesProject).toBe(false)
  })

  it('carries --config when the installation is not the ambient one', () => {
    const argv = argvFor('budget.show', {}, safeContext({ configPath: '/Users/owner/.config/fugaro/config.toml' }))
    expect(argv).toContain('--config')
    expect(argv[argv.indexOf('--config') + 1]).toBe('/Users/owner/.config/fugaro/config.toml')
    // ...and the ambient one, when the installation does not declare a path.
    expect(argvFor('budget.show', {}, safeContext())).not.toContain('--config')
  })

  it('adds --compute to `budget show` alone, and only when the caller asks', () => {
    // `budget show --compute` is the one flag-conditioned read on this surface
    // (`console/docs/json-contract.md` §3): it costs a listing of the runs
    // bucket, so it is an argument a caller opts into rather than a word of the
    // row, and the argv without it is byte for byte the one this console has
    // always spawned. The row's arguments are emitted in the order the table
    // declares them -- `--all`'s own place -- and the installation's `--project`
    // and `--config` follow every row's flags, this one included.
    expect([...argvFor('budget.show', { compute: true }, safeContext())]).toEqual([
      'budget',
      'show',
      '--json',
      '--compute',
      '--project',
      PROJECT,
    ])
    expect([...argvFor('budget.show', {}, safeContext())]).toEqual([
      'budget',
      'show',
      '--json',
      '--project',
      PROJECT,
    ])
    // `false` is a flag argv does not carry, exactly as `--all` reads.
    expect([...argvFor('budget.show', { compute: false }, safeContext())]).not.toContain('--compute')
    // The flag combines with the two words the CLI admits beside it
    // (`internal/cli/budget.go`), so the surface admits both pairings too.
    expect([...argvFor('budget.show', { repo: 'acme/widgets', compute: true }, safeContext())]).toEqual([
      'budget',
      'show',
      '--json',
      '--repo',
      'acme/widgets',
      '--compute',
      '--project',
      PROJECT,
    ])
    expect([...argvFor('budget.show', { all: true, compute: true }, safeContext())]).toContain('--compute')
    // And no other row declares the key: a caller that reaches for it on a read
    // whose figures nobody draws is refused by the row table, before an argv
    // exists.
    for (const operation of ['spend.report', 'runs.list', 'runs.stats', 'live.watch'] as const) {
      expect(() => argvFor(operation, { compute: true }, contextFor(operation, {})), operation).toThrow(
        `${operation} received compute, which it does not declare`,
      )
    }
    // `--compute` is on `SPAWN_FLAGS` for the row that declares it, and it is
    // not on the never-reachable table: the CLI genuinely admits the flag on
    // this command, so what keeps it off every other row is the row table above
    // -- which is where `--all` and `--mine` are kept too, not here.
    expect(() =>
      assertArgvFlags('budget.show', [FUGARO_BINARY_NAME, 'budget', 'show', '--json', '--compute']),
    ).not.toThrow()
    expect(SPAWN_FLAGS).toContain('--compute')
  })

  it('spawns `plan status` with exactly these words, and no directory anywhere in them', () => {
    // The plan read's argv, word for word (plan GV2.1; the design allow-list's
    // `plan status --json` and its `--all`). It is written out rather than read
    // from the row because the claim is *this* argv: `--json` first, then the
    // cloud flags in the order `runs ls` carries them, then the one argument the
    // screen may add.
    expect(argvFor('plan.status', {}, safeContext({ project: 'chosen' }))).toEqual([
      'plan',
      'status',
      '--json',
      '--project',
      'chosen',
    ])
    expect(argvFor('plan.status', { all: true }, safeContext({ project: 'chosen' }))).toEqual([
      'plan',
      'status',
      '--json',
      '--all',
      '--project',
      'chosen',
    ])
    // `all: false` is the screen's toggle off, and it must be the absence of the
    // word rather than the word with a value beside it: `--all false` is an argv
    // cobra reads as the flag being on.
    expect(argvFor('plan.status', { all: false }, safeContext({ project: 'chosen' }))).not.toContain('--all')
    // **The Graph tab's first paint** (IR4 of the console-fixes plan, D3217 as
    // amended): `--all --no-merges`, in the row's declared order -- the two
    // booleans in front of the installation's project flags, because that is the
    // order `argvFor` walks the row's arguments in. This is the one argv the
    // canvas is drawn from.
    expect(argvFor('plan.status', { all: true, noMerges: true }, safeContext({ project: 'chosen' }))).toEqual([
      'plan',
      'status',
      '--json',
      '--all',
      '--no-merges',
      '--project',
      'chosen',
    ])
    // `noMerges: false` is the toggle off on `all`'s terms, and `noMerges`
    // alone is an argv this table still builds: the floor that keeps the word
    // from an older CLI is the entry's (`planStatusNoMergesSupported`) and the
    // source's (`NO_PLAN_NO_MERGES`), not this row's, because what a row admits
    // is the CLI's own flag rather than this release's use of it.
    expect(argvFor('plan.status', { noMerges: false }, safeContext({ project: 'chosen' }))).not.toContain('--no-merges')
    expect(argvFor('plan.status', { noMerges: true }, safeContext({ project: 'chosen' }))).toEqual([
      'plan',
      'status',
      '--json',
      '--no-merges',
      '--project',
      'chosen',
    ])
    // A flag payload cannot spell a word of its own, and it cannot get as far as
    // the argv at all: the row declares a boolean and the builder refuses
    // anything else rather than stringifying it into a word. Both declared
    // arguments are held to that, the new one included.
    expect(() =>
      argvFor(
        'plan.status',
        { all: '--dir' } as unknown as Parameters<typeof argvFor>[1],
        safeContext({ project: 'chosen' }),
      ),
    ).toThrow(/all is not a boolean/)
    expect(() =>
      argvFor(
        'plan.status',
        { noMerges: '--dir' } as unknown as Parameters<typeof argvFor>[1],
        safeContext({ project: 'chosen' }),
      ),
    ).toThrow(/noMerges is not a boolean/)
    // `--config` is the installation's, as on every cloud row: the read runs in
    // the checkout's directory, and the config that names the project is a
    // separate fact about the installation.
    expect(
      argvFor(
        'plan.status',
        {},
        safeContext({ project: 'chosen', configPath: '/Users/owner/.config/fugaro/config.toml' }),
      ),
    ).toEqual([
      'plan',
      'status',
      '--json',
      '--project',
      'chosen',
      '--config',
      '/Users/owner/.config/fugaro/config.toml',
    ])
    // **And no path, in any position.** The directory is the spawn's own: it is
    // `safeContext.directory`, which reaches the child as its cwd and never as a
    // word of the argv. This is the assertion a mutated row (`--dir`, a
    // positional word) fails on, and it is checked against the directory the
    // context actually carries rather than against a path the row would have to
    // spell.
    const directory = '/Users/owner/src/fugaro'
    const argumentCases: ValidatedArguments[] = [
      {},
      { all: true },
      { noMerges: true },
      { all: true, noMerges: true },
    ]
    for (const args of argumentCases) {
      const argv = argvFor('plan.status', args, safeContext({ project: 'chosen', directory }))
      expect(argv, JSON.stringify(args)).not.toContain(directory)
      expect(argv, JSON.stringify(args)).not.toContain('--dir')
      expect(argv).not.toContain('--gcp-project')
      expect(argv).not.toContain('--region')
      // Every word is either one of the command's own, the project's name, or
      // one of the two flags the schema declares -- there is nothing else it
      // could be.
      expect(argv.filter((word) => word.startsWith('--'))).toEqual([
        '--json',
        ...(args.all === true ? ['--all'] : []),
        ...(args.noMerges === true ? ['--no-merges'] : []),
        '--project',
      ])
    }
  })

  it('--window asks for the first paint, and the four window words are the row’s own', () => {
    // **The graph's first paint** (RW, D3534; C-WINDOW's contract): the row
    // admits `--window` beside the two booleans it has always carried, and the
    // word is emitted before the installation's flags like every other argument.
    // The four window words are held behind `PLAN_STATUS_WINDOW_CLI_FLOOR` at the
    // source, not here: what a row admits is the CLI's own flag rather than this
    // release's use of it, which is the shape `--no-merges` already has.
    expect(argvFor('plan.status', { window: true }, safeContext({ project: 'chosen' }))).toEqual([
      'plan',
      'status',
      '--json',
      '--window',
      '--project',
      'chosen',
    ])
    expect(argvFor('plan.status', { window: false }, safeContext({ project: 'chosen' }))).not.toContain('--window')
    expect(() =>
      argvFor(
        'plan.status',
        { window: '--dir' } as unknown as Parameters<typeof argvFor>[1],
        safeContext({ project: 'chosen' }),
      ),
    ).toThrow(/window is not a boolean/)
    // The four are words of `SPAWN_FLAGS` -- every `--`-word of a built argv is
    // checked against that list -- and none is on the never-reachable table,
    // which is what keeps them out of any other row.
    expect(SPAWN_FLAGS).toEqual(expect.arrayContaining(['--window', '--expand', '--node', '--page']))
    for (const word of ['--window', '--expand', '--node', '--page']) {
      expect(
        () => assertArgvFlags('plan.status', [FUGARO_BINARY_NAME, 'plan', 'status', '--json', word]),
        word,
      ).not.toThrow()
    }
  })

  it('--expand accepts a nested plan id and refuses `..`', () => {
    // **The paged read of one plan** (RW, D3534; C-WINDOW's contract): a plan id
    // nests (`secrets-brokering/image-secrets`, GW1a's own example), which is why
    // the plan and the node are two words rather than one `<plan>/<node>` --
    // and a node word has no `/` of its own.
    expect(
      argvFor('plan.status', { expand: 'secrets-brokering/image-secrets' }, safeContext({ project: 'chosen' })),
    ).toEqual(['plan', 'status', '--json', '--expand', 'secrets-brokering/image-secrets', '--project', 'chosen'])
    expect(
      argvFor(
        'plan.status',
        { expand: 'console-fixes-late-nov', node: 'GW2a', page: 'page3' },
        safeContext({ project: 'chosen' }),
      ),
    ).toEqual([
      'plan',
      'status',
      '--json',
      '--expand',
      'console-fixes-late-nov',
      '--node',
      'GW2a',
      '--page',
      'page3',
      '--project',
      'chosen',
    ])
    // **A plan word is never a path.** `..` is in `ARGUMENT_RE` -- the alphabet
    // every plain value here is held to -- and is no plan id: no segment of the
    // pattern is empty, so there is no `..`, no leading `/` and no `//`, and no
    // segment starts with `-`. The row's own gate is what refuses it, and the
    // node's and the page's are asked the same way.
    for (const bad of ['..', '../etc', 'a/../b', '/etc', 'a//b', 'a/', '-plan', 'Plan', 'pl an', 'a\u0000b', '']) {
      expect(
        () => argvFor('plan.status', { expand: bad }, safeContext({ project: 'chosen' })),
        JSON.stringify(bad),
      ).toThrow(/expand is not a word of the plan window’s grammar/)
    }
  })

  it('--page refuses a leading dash', () => {
    // A page token is opaque and is handed back with the same `--expand` that
    // answered with it -- and it is `^[A-Za-z0-9_=]{1,256}$`, the one word of
    // this grammar whose alphabet is not `ARGUMENT_RE`'s because `=` is legal in
    // it. What a token may never be is a flag: a leading `-` is refused here, so
    // no payload can turn the page into a word of the child's own.
    expect(argvFor('plan.status', { expand: 'a', page: 'page3=Ab_9' }, safeContext({ project: 'chosen' }))).toContain(
      'page3=Ab_9',
    )
    for (const bad of ['-page', '--dir', 'p age', 'p/age', 'p\u0000', '']) {
      expect(
        () => argvFor('plan.status', { expand: 'a', page: bad }, safeContext({ project: 'chosen' })),
        JSON.stringify(bad),
      ).toThrow(/page is not a word of the plan window’s grammar/)
    }
  })

  it('spawns the two managed reads as their command, `--json` and nothing else', () => {
    // **CM4's pair, word for word** (the managed screens' plan, D1472 to D1477
    // and D1480 and D1481; the design allow-list's `managed status --json` and
    // `project policy show --json`). Both are the declarations read's shape
    // again -- the argv is the row's own words and the caller fills none of them
    // -- and both reads are the caller's own records: no credential of the
    // host's, no provider and no host, which is what their empty argument
    // schemas buy (`src/main/ipc.ts`). Spelled out here rather than read off the
    // rows, so a change to either row is a failing test.
    expect(argvFor('managed.status', {}, safeContext({ project: 'chosen' }))).toEqual([
      'managed',
      'status',
      '--json',
      '--project',
      'chosen',
    ])
    expect(argvFor('policy.show', {}, safeContext({ project: 'chosen' }))).toEqual([
      'project',
      'policy',
      'show',
      '--json',
      '--project',
      'chosen',
    ])
    for (const operation of ['managed.status', 'policy.show'] as const) {
      const row = SPAWN_COMMANDS.find((candidate) => candidate.operation === operation)
      expect(row?.args, operation).toEqual([])
      expect(row?.dirFlag, operation).toBe(false)
      // A key neither row declares never reaches an element, which is the rule
      // that keeps a payload from smuggling a flag in -- and the words these
      // commands own but no row declares (`--config`, and the group's other
      // subcommands) are refused like any other.
      for (const key of ['project', 'config', 'generation', 'all', 'json', 'token']) {
        expect(
          () => argvFor(operation, { [key]: 'x' }, safeContext()),
          `${operation} accepted ${key}`,
        ).toThrow(/does not declare/)
      }
      // The argv's whole flag list is the row's one word plus the console's own
      // `--project`: no credential, no host, no path and no other command's flag.
      const argv = argvFor(operation, {}, safeContext({ project: 'chosen' }))
      expect(argv.filter((word) => word.startsWith('--'))).toEqual(['--json', '--project'])
    }
    // `project policy show` and not `project show`: only the former's document
    // omits the installation's caps (F18), so the row this surface carries has
    // to be that command's.
    expect(SPAWN_COMMANDS.map((row) => row.words.slice(0, 3).join(' '))).toContain('project policy show')
  })

  it('spawns the two enrolment reads as their command, `--json` and nothing else', () => {
    // **RE5's pair, word for word** (the repos-management plan, D2413; the
    // design allow-list's `project repos ls --json` and `project repos status
    // --json`). Both are the managed reads' shape again -- the argv is the row's
    // own words and the caller fills none of them -- and the emptiness is what
    // keeps the reads about *this* project: `project repos status` answers for
    // every repository the project knows when it names none, so a payload that
    // could name a repository would be aiming the read at one this installation
    // may not have. Spelled out here rather than read off the rows, so a change
    // to either row is a failing test.
    expect(argvFor('repos.ls', {}, safeContext({ project: 'chosen' }))).toEqual([
      'project',
      'repos',
      'ls',
      '--json',
      '--project',
      'chosen',
    ])
    expect(argvFor('repos.status', {}, safeContext({ project: 'chosen' }))).toEqual([
      'project',
      'repos',
      'status',
      '--json',
      '--project',
      'chosen',
    ])
    for (const operation of ['repos.ls', 'repos.status'] as const) {
      const row = SPAWN_COMMANDS.find((candidate) => candidate.operation === operation)
      expect(row?.args, operation).toEqual([])
      expect(row?.dirFlag, operation).toBe(false)
      // A key neither row declares never reaches an element -- and the words
      // these commands own but no row declares (`--config`, the group's
      // positional repository, and the group's two writes) are refused like any
      // other.
      for (const key of ['project', 'config', 'repo', 'json', 'all', 'token']) {
        expect(
          () => argvFor(operation, { [key]: 'x' }, safeContext()),
          `${operation} accepted ${key}`,
        ).toThrow(/does not declare/)
      }
      // The argv's whole flag list is the row's one word plus the console's own
      // `--project`: no credential, no host, no path and no other command's flag.
      const argv = argvFor(operation, {}, safeContext({ project: 'chosen' }))
      expect(argv.filter((word) => word.startsWith('--'))).toEqual(['--json', '--project'])
    }
    // The group's two writes are not on this surface at all: the only words
    // under `project repos` here are the two reads, which is the claim
    // `assertSpawnSurface` and the design's never table hold from the other side.
    expect(
      SPAWN_COMMANDS.filter((row) => row.words.slice(0, 2).join(' ') === 'project repos').map(
        (row) => row.words.slice(2).join(' '),
      ),
    ).toEqual(['ls --json', 'status --json'])
  })

  it('spawns the seats estimate as its command, `--json` and nothing else', () => {
    // **S4.2's row, word for word** (the subscriptions plan; the design
    // allow-list's `seats --json`). It is the managed reads' shape again -- the
    // argv is the row's own words and the caller fills none of them -- and the
    // emptiness is what keeps the estimate an estimate *of this installation*:
    // the ninety days, the launcher list and the requesters are the command's
    // own reading, so a payload that could name a day, a window or a person
    // would be pointing the child at records that are not the window's. Spelled
    // out here rather than read off the row, so a change to the row is a
    // failing test.
    expect(argvFor('seats.read', {}, safeContext({ project: 'chosen' }))).toEqual([
      'seats',
      '--json',
      '--project',
      'chosen',
    ])
    const row = SPAWN_COMMANDS.find((candidate) => candidate.operation === 'seats.read')
    expect(row?.args).toEqual([])
    expect(row?.dirFlag).toBe(false)
    // A key the row does not declare never reaches an element, which is the rule
    // that keeps a payload from smuggling a flag in -- and the words the CLI
    // owns but this console fills from the chosen installation rather than from
    // a payload (`--project`, `--config`) are keys on no row either, so a
    // payload that names one is refused like any other.
    for (const key of ['days', 'window', 'since', 'project', 'config', 'run', 'person', 'json']) {
      expect(
        () => argvFor('seats.read', { [key]: 'x' }, safeContext()),
        `seats.read accepted ${key}`,
      ).toThrow(/does not declare/)
    }
    // The argv's whole flag list is the row's one word plus the console's own
    // `--project`: no credential, no host, no path and no other command's flag.
    expect(
      argvFor('seats.read', {}, safeContext({ project: 'chosen' })).filter((word) =>
        word.startsWith('--'),
      ),
    ).toEqual(['--json', '--project'])
  })

  it('emits one array element per value, in the operation’s own order', () => {
    const argv = argvFor(
      'runs.list',
      { repo: 'acme/widgets', since: '3d', mine: true, pr: 412 },
      safeContext({ project: 'chosen' }),
    )
    expect(argv).toEqual([
      'runs',
      'ls',
      '--json',
      '--repo',
      'acme/widgets',
      '--since',
      '3d',
      '--mine',
      '--pr',
      '412',
      '--project',
      'chosen',
    ])
  })

  it('emits the secret scope as --project-wide and the repository as a value', () => {
    expect(argvFor('secrets.inventory', { scope: 'project-wide' }, safeContext())).toContain('--project-wide')
    const scoped = argvFor('secrets.inventory', { scope: 'repo', repo: 'acme/widgets' }, safeContext())
    expect(scoped).toContain('--repo')
    expect(scoped).not.toContain('--project-wide')
  })

  it('refuses an argument the operation does not declare, by name', () => {
    expect(() => argvFor('live.watch', { nope: 'x' }, safeContext())).toThrow(/does not declare/)
    expect(() => argvFor('runs.list', { until: '2026-10-16' }, safeContext())).toThrow(/does not declare/)
  })

  // `runs.list`'s `pr` is the one argument whose *type* changes on the way to
  // argv: the schema hands over a number and the CLI's `--pr` is an `IntVar`
  // that reads digits. This pair is that boundary from both sides, and the
  // first version of this test asserted `toHaveLength(0)` on an arrow function
  // -- `Function#length` is arity, so it passed whether `argvFor` threw or not,
  // and it fed `'412'` as a string, which the validator never emits.
  it('spells the validated pull request number as the digits --pr reads', () => {
    const argv = argvFor('runs.list', { repo: 'acme/widgets', pr: 412 }, safeContext())
    expect(argv).toContain('--pr')
    expect(argv).toContain('412')
    expect(argv[argv.indexOf('--pr') + 1]).toBe('412')
  })

  it('pages the runs list with two `=`-form words, in the row’s own order', () => {
    // The page and its cursor (D818, coordinator v2 C2). Both are **one word
    // each** -- `--limit=<n>` and `--after=<run id>` -- and the form is the
    // point: a value inside the flag's own word cannot be read as a flag, so
    // neither argument can spell a word of the command line of its own. They
    // come after the row's other arguments, which is where the table declares
    // them, and before the installation's own `--project`.
    const cursor = '20261030-184402-31de'
    expect([...argvFor('runs.list', { since: '24h', limit: 50 }, safeContext({ project: 'chosen' }))]).toEqual([
      'runs',
      'ls',
      '--json',
      '--since',
      '24h',
      '--limit=50',
      '--project',
      'chosen',
    ])
    const argv = argvFor('runs.list', { since: '24h', limit: 50, after: cursor }, safeContext({ project: 'chosen' }))
    expect([...argv]).toEqual([
      'runs',
      'ls',
      '--json',
      '--since',
      '24h',
      '--limit=50',
      `--after=${cursor}`,
      '--project',
      'chosen',
    ])
    // The value lives inside the flag's word and nowhere else: neither flag is
    // a word of its own, and neither value is either.
    for (const word of ['--limit', '--after', '50', cursor]) {
      expect(argv, word).not.toContain(word)
    }
  })

  it('refuses a page size the CLI’s IntVar would not read', () => {
    // The validator's cap is `ipc.ts`'s `RUNS_LIST_MAX_LIMIT`, and this is the
    // second of the two checks: `String` would happily spell `1e+21` or
    // `1.5`, which cobra's `IntVar` refuses a stage later -- after a child
    // exists, which is the one outcome the schema and this guard both exist to
    // prevent.
    for (const limit of [0, -1, 1.5, RUNS_LIST_MAX_LIMIT + 1, 1e21, Number.NaN, Number.POSITIVE_INFINITY, '50']) {
      expect(() => argvFor('runs.list', { limit }, safeContext()), String(limit)).toThrow(/page size/)
    }
    expect(() => argvFor('runs.list', { limit: RUNS_LIST_MAX_LIMIT }, safeContext())).not.toThrow()
  })

  it('refuses a cursor that is not a run id this console will pass', () => {
    for (const after of ['--watch', '-x', '', 'a b', '$(id)', '20261030-184402-31de; rm -rf /', 'a\nb']) {
      expect(() => argvFor('runs.list', { after }, safeContext()), JSON.stringify(after)).toThrow()
    }
  })

  it('takes the `=` form on the runs list row, and never a bare or empty flag', () => {
    const cursor = '20261030-184402-31de'
    expect(() => assertArgvFlags('runs.list', ['runs', 'ls', '--json', '--limit=25'])).not.toThrow()
    expect(() => assertArgvFlags('runs.list', ['runs', 'ls', '--json', `--after=${cursor}`])).not.toThrow()
    // A bare word and an `=` with nothing after it are both refused: the
    // exception is a *prefix with a value*, not a flag name.
    expect(() => assertArgvFlags('runs.list', ['runs', 'ls', '--json', '--limit'])).toThrow()
    expect(() => assertArgvFlags('runs.list', ['runs', 'ls', '--json', '--limit='])).toThrow()
    expect(() => assertArgvFlags('runs.list', ['runs', 'ls', '--json', '--after'])).toThrow()
    expect(() => assertArgvFlags('runs.list', ['runs', 'ls', '--json', '--after='])).toThrow()
    // The two prefixes are this row's own: no other row may borrow them, and
    // the launch's two are still the launch's alone.
    for (const row of ['live.watch', 'run.diagnose', 'plan.status', 'spend.report']) {
      expect(() => assertArgvFlags(row, [row, '--limit=25']), row).toThrow()
      expect(() => assertArgvFlags(row, [row, `--after=${cursor}`]), row).toThrow()
    }
    expect(() => assertArgvFlags('runs.list', ['runs', 'ls', '--json', '--title=x'])).toThrow()
    expect(() => assertArgvFlags('run.launch', ['run', '--limit=25'])).toThrow()
    // ...and the row declares exactly these two `=`-form flags, so the table
    // and the argv check cannot drift apart.
    expect(RUNS_LIST_EQUALS_FLAGS).toStrictEqual(['--limit=', '--after='])
  })

  it('spawns `runs summary` with exactly these words, and at most one `=`-form window', () => {
    // The jobs-free totals read (console 0.119.0, B4's console half). Two
    // argvs, written out: the command and its one fixed flag, and the same with
    // the window inside the flag's own word. The window is the console's closed
    // set (`SUMMARY_SINCE_WINDOWS`) and not `parseSince`'s grammar, so what is
    // refused below is refused *before* a child exists.
    expect([...argvFor('runs.summary', {}, safeContext({ project: 'chosen' }))]).toEqual([
      'runs',
      'summary',
      '--json',
      '--project',
      'chosen',
    ])
    const argv = argvFor('runs.summary', { since: '1d' }, safeContext({ project: 'chosen' }))
    expect([...argv]).toEqual(['runs', 'summary', '--json', '--since=1d', '--project', 'chosen'])
    // One word, and the value inside it: neither the flag nor the window is a
    // word of its own, so neither can be read as anything else.
    for (const word of ['--since', '1d']) {
      expect(argv, word).not.toContain(word)
    }
    expect(RUNS_SUMMARY_EQUALS_FLAGS).toStrictEqual(['--since='])
  })

  it('refuses a summary window outside the console’s own set', () => {
    // Every value here is a form the CLI itself takes for `runs summary
    // --since` (`parseSince`) and this surface still refuses: the set is the
    // screens' two windows, and the whole history is the read the command
    // exists to make unnecessary. **Both guards refuse it**: the validator
    // (`ipc.ts`'s `summarySince`) is the renderer's gate, and the argv builder
    // re-checks the membership for the `limit` case's reason -- a bound asked
    // in one place is a bound the next caller can miss, and the window this one
    // admits by accident is the whole history.
    for (const since of ['0', '30d', '2d', '36h', '12w', '2026-10-16', '7D', ' 7d', '7d ', '']) {
      expect(validateArguments('runs.summary', { since }).ok, JSON.stringify(since)).toBe(false)
      expect(
        () => argvFor('runs.summary', { since }, safeContext()),
        JSON.stringify(since),
      ).toThrow(/not a window this console will pass/)
    }
    for (const since of ['7d', '1d']) {
      expect(validateArguments('runs.summary', { since }).ok, since).toBe(true)
      expect(argvFor('runs.summary', { since }, safeContext()), since).toContain(`--since=${since}`)
    }
    // What the spawn alphabet refuses on top of that is a word an argv could
    // not carry at all -- the builder's other half.
    for (const since of ['a b', '$(id)', 'a;b', 'a\u0000b']) {
      expect(() => argvFor('runs.summary', { since }, safeContext()), JSON.stringify(since)).toThrow()
    }
    // And a word that is not a window at all cannot reach the argv builder by
    // another key: the row declares `since` and nothing else.
    for (const key of ['repo', 'all', 'until', 'dir', 'project']) {
      expect(() => argvFor('runs.summary', { [key]: 'x' }, safeContext()), key).toThrow(/does not declare/)
    }
  })

  it('spawns the runs stream with the console’s own window and nothing else', () => {
    // `runs ls --stream --json --since <w>` (AL). The window is a declared
    // argument in the **space form**, the way `runs.list`'s is, and it is the
    // console's own closed set (`RUNS_STREAM_SINCE_WINDOWS`) rather than the
    // `parseSince` grammar the command reads. **Both guards refuse a window
    // outside it**: the validator (`ipc.ts`'s `runsStreamSince`) is the
    // renderer's gate, and the argv builder re-asks the membership for the
    // `summarySince` case's reason -- the window this one admits by accident is
    // every run the installation ever made, arriving on a live feed.
    expect([...argvFor('runs.stream', { since: '24h' }, safeContext({ project: 'chosen' }))]).toEqual([
      'runs',
      'ls',
      '--stream',
      '--json',
      '--since',
      '24h',
      '--project',
      'chosen',
    ])
    for (const since of ['0', '7d', '1d', '36h', '1h30m', '12w', '2026-10-16', '24H', ' 24h', '24h ', '']) {
      expect(validateArguments('runs.stream', { since }).ok, JSON.stringify(since)).toBe(false)
      expect(
        () => argvFor('runs.stream', { since }, safeContext()),
        JSON.stringify(since),
      ).toThrow(/not a window this console will pass/)
    }
    // What the spawn alphabet refuses on top of that is a word an argv could not
    // carry at all -- the builder's other half.
    for (const since of ['a b', '$(id)', 'a;b', 'a\u0000b']) {
      expect(() => argvFor('runs.stream', { since }, safeContext()), JSON.stringify(since)).toThrow()
    }
    // And no other key of the listing's argv reaches this row: the stream is the
    // window's own list and never a filtered one.
    for (const key of ['repo', 'mine', 'pr', 'all', 'limit', 'after']) {
      expect(() => argvFor('runs.stream', { [key]: 'x' }, safeContext()), key).toThrow(/does not declare/)
    }
  })

  it('spawns `models ls` with exactly these words and no argument a renderer can fill', () => {
    // The read-only models panel's read (console 0.119.0, the owner's ruling of
    // 2026-11-02). One argv, written out: the command, its one fixed flag and
    // the installation's own `--project`. The command is cobra's `NoArgs`, so
    // there is no second form of this argv -- and the `does not declare` loop
    // below is the half that says so.
    expect([...argvFor('models.list', {}, safeContext({ project: 'chosen' }))]).toEqual([
      'models',
      'ls',
      '--json',
      '--project',
      'chosen',
    ])
    // **The group's other four words are not on this table at all**, which is
    // the spawn half of the never table's fence: `search` takes a positional
    // `<text>`, and `rm` and `use` write the project's or a repository's own
    // configuration. **`add` is the exception, and it is a named one** (MW1,
    // D2903): the two rows below drive it, and the never table's `models add`
    // command row and `add` argv row grant exactly `models.add.plan` and
    // `models.add` by name through `except` -- so the fence is still a total ban
    // with two named exceptions, and this list is where the table half of that
    // is read back. The two rows are the write and its dry run, and their
    // arguments are the three `=`-form values and the model ID behind `--`.
    expect(SPAWN_COMMANDS.filter((row) => row.words[0] === 'models').map((row) => row.operation)).toEqual([
      'models.list',
      'models.add.plan',
      'models.add',
    ])
    for (const key of ['repo', 'model', 'route', 'text', 'all', 'since', 'dir', 'project']) {
      expect(() => argvFor('models.list', { [key]: 'x' }, safeContext()), key).toThrow(/does not declare/)
    }
  })

  it('spawns the models write and its plan with exactly these words, and the plan is the write plus its two', () => {
    // The models write (the console-improvements plan's MW1, D2903), both
    // phases, written out: the plan is `models add --no-apply --dry-run --json`
    // and the write is that argv **without the two words the dry run is**, which
    // is what makes the task's own sentence -- the applied argv equals the
    // planned argv minus `--dry-run` -- a fact of this table rather than of the
    // flow above it. Both carry `--no-apply`: the console's own word, so the
    // change is saved and the publish is owed, and the window shows the
    // follow-up step as `saved` rather than `run`.
    //
    // **Every value is one word, and none of them can parse as a flag.** The
    // three the caller names go out as `--flag=value` (the row's own declared
    // `=`-form, `EQUALS_FORM_FLAGS`), and the model ID is the positional behind
    // `--`, the terminator the settings write's row carries for the same reason.
    const values = {
      id: 'deepseek/deepseek-v4.1-flash',
      route: 'openrouter',
      priceIn: '0.14',
      priceOut: '0.28',
    }
    const plan = [...argvFor('models.add.plan', values, safeContext({ project: 'chosen' }))]
    const write = [...argvFor('models.add', values, safeContext({ project: 'chosen' }))]
    expect(plan).toEqual([
      'models',
      'add',
      '--no-apply',
      '--dry-run',
      '--json',
      '--route=openrouter',
      '--price-in=0.14',
      '--price-out=0.28',
      '--project',
      'chosen',
      '--',
      'deepseek/deepseek-v4.1-flash',
    ])
    expect(write).toEqual([
      'models',
      'add',
      '--no-apply',
      '--route=openrouter',
      '--price-in=0.14',
      '--price-out=0.28',
      '--project',
      'chosen',
      '--',
      'deepseek/deepseek-v4.1-flash',
    ])
    expect(plan.filter((word) => word !== '--dry-run' && word !== '--json')).toEqual(write)
    // The write names the active installation, and tells the child the same
    // project: `$FUGARO_PROJECT` is the CLI's own fallback for `--project`, so
    // the flag alone would leave the two able to disagree.
    expect(planFor('models.add', values, safeContext({ project: 'chosen' })).env['FUGARO_PROJECT']).toBe('chosen')

    // **A value that begins with `-` stays a value.** A model ID spelled like a
    // flag reaches the child behind the terminator, and a route spelled like one
    // reaches it inside the `=`-form word -- neither is ever a word of its own.
    expect([
      ...argvFor('models.add', { ...values, id: '--no-apply' }, safeContext({ project: 'chosen' })),
    ].slice(-2)).toEqual(['--', '--no-apply'])
    expect([
      ...argvFor('models.add', { ...values, route: '--json' }, safeContext({ project: 'chosen' })),
    ]).toContain('--route=--json')
  })

  it('refuses a models write whose argv widens by one word', () => {
    // The mutation the two rows exist to make fail, and it is the widened-argv
    // one: an argv that carries one word more than the row declares is refused
    // **before any child exists**. `--inline` is the example the design names --
    // it defines executable content, so the console may never spawn it -- and
    // `--` is the other half: only a row that declares a value behind the
    // terminator may emit one, which is what keeps every other row's positional
    // from being a place a caller can put a flag.
    expect(() =>
      assertArgvFlags('models.add', ['models', 'add', '--no-apply', '--inline', '--', 'acme/model']),
    ).toThrow(/models\.add would emit --inline/)
    // ...and the terminator is the other half, read the other way round: every
    // word after `--` is a value and never a flag, so the same word there is not
    // refused -- it is the model ID, which is exactly what the row declares it
    // to be.
    expect(() =>
      assertArgvFlags('models.add', ['models', 'add', '--no-apply', '--', '--inline']),
    ).not.toThrow()
  })

  it('spawns the image write and its plan with exactly these words, and the plan is the write plus its two', () => {
    // The image write (the console-improvements plan's MW2, D2903), both
    // phases, written out. It is the models write's shape one command over: the
    // plan is `image add --no-apply --dry-run --json` and the write is that argv
    // **without the two words the dry run is**, which is what makes the task's
    // own sentence -- the applied argv equals the planned argv minus
    // `--dry-run` -- a fact of this table rather than of the flow above it. Both
    // carry `--no-apply`: the entry is saved and its build, redeploy and publish
    // are owed, which is what the window shows as `saved` rather than `run`.
    //
    // **Every value is one word, and none of them can parse as a flag.** The
    // three the caller names go out as `--flag=value` (`IMAGE_ADD_EQUALS_FLAGS`),
    // and the entry's name is the positional behind `--`, the terminator the
    // models write's row carries for the same reason. **`--inline`, `--image`,
    // `--default` and `--branch` are words of neither row**: they define
    // executable content, and the child this console spawns carries no
    // agent-session marker, so the CLI's own refusal of them would not fire --
    // this table is what keeps them out, and the test below pins each one.
    const values = {
      name: 'app',
      dockerfile: 'acme/app:.fugaro/app.Dockerfile',
      tags: 'node,redis',
      description: 'the app image',
    }
    const plan = [...argvFor('image.add.plan', values, safeContext({ project: 'chosen' }))]
    const write = [...argvFor('image.add', values, safeContext({ project: 'chosen' }))]
    expect(plan).toEqual([
      'image',
      'add',
      '--no-apply',
      '--dry-run',
      '--json',
      '--dockerfile=acme/app:.fugaro/app.Dockerfile',
      '--tags=node,redis',
      '--description=the app image',
      '--project',
      'chosen',
      '--',
      'app',
    ])
    expect(write).toEqual([
      'image',
      'add',
      '--no-apply',
      '--dockerfile=acme/app:.fugaro/app.Dockerfile',
      '--tags=node,redis',
      '--description=the app image',
      '--project',
      'chosen',
      '--',
      'app',
    ])
    expect(plan.filter((word) => word !== '--dry-run' && word !== '--json')).toEqual(write)
    // The write names the active installation, and tells the child the same
    // project: `$FUGARO_PROJECT` is the CLI's own fallback for `--project`, so
    // the flag alone would leave the two able to disagree.
    expect(planFor('image.add', values, safeContext({ project: 'chosen' })).env['FUGARO_PROJECT']).toBe('chosen')

    // **A description holds spaces and a comma stays inside a tags word.** Both
    // are why those two values are `=`-form words of their own: the renderer's
    // alphabet (`ARGUMENT_RE`) refuses a space and a comma, and neither value
    // could ride it.
    expect([...argvFor('image.add', values, safeContext())]).toContain('--description=the app image')
    // ...and a name spelled like a flag stays a value behind the terminator.
    expect([
      ...argvFor('image.add', { ...values, name: '--inline' }, safeContext({ project: 'chosen' })),
    ].slice(-2)).toEqual(['--', '--inline'])

    // The group's three rows are the whole of what this table carries for
    // `image`: the write's two phases and the group's one read, in the table's
    // own order -- the write's rows sit with the other management groups' and
    // the read is AL's row near the end. `image rm` and `image promote` stay
    // Copy-commands, and `image build`, `image gate`, `image record` and
    // `image refresh` are the never table's (`src/main/ipc.ts`).
    expect(SPAWN_COMMANDS.filter((row) => row.words[0] === 'image').map((row) => row.operation)).toEqual([
      'image.add.plan',
      'image.add',
      'image.catalog.ls',
    ])
  })

  it('refuses an image write whose argv widens by one word, the four content flags included', () => {
    // The four flags the plan names -- `--inline`, `--image`, `--default` and
    // `--branch` -- are refused because they are on no row's argv and on no
    // `SPAWN_FLAGS` entry at all, and **that refusal is the whole of this row's
    // safety on those words**: the CLI refuses them only in a coding agent's
    // session, and the console's child carries no agent marker, so a `--default`
    // or a `--branch` that reached it would be obeyed.
    for (const word of ['--inline', '--image', '--default', '--branch']) {
      expect(() =>
        assertArgvFlags('image.add', ['image', 'add', '--no-apply', word, '--', 'app']),
      ).toThrow(new RegExp(`image\\.add would emit ${word}`))
    }
    // ...and the terminator is the other half, read the other way round: every
    // word after `--` is a value and never a flag, so a name spelled like one of
    // those words is the entry's name, which is what the row declares it to be.
    for (const word of ['--inline', '--image', '--default', '--branch']) {
      expect(() =>
        assertArgvFlags('image.add', ['image', 'add', '--no-apply', '--', word]),
      ).not.toThrow()
    }
  })

  it('refuses an image write whose tags or description the argv builder will not carry', () => {
    // **The argv builder's own gate, asked with the validator out of the way**
    // (MW2, D2903). The image write's own suite goes through
    // `validateArguments` first, so what a case there sees refused is the
    // renderer's gate (`ipc.ts`'s `imageTags` and `imageDescription`) and never
    // this one; these cases call `argvFor` **directly**, which is the only way
    // to see the `equalsList` and `equalsText` kinds at all.
    //
    // **Both gates refuse the same values**, the way the two `since` cases above
    // require: the members and the text are asked again in `spawn.ts` rather
    // than trusted, because a bound asked in one place is a bound the next
    // caller can miss -- and here the list is the one argument whose shape is
    // the CLI's own free-form tag rule rather than a membership, so the second
    // gate is what stands between a widened list and a child.
    const values = {
      name: 'app',
      dockerfile: 'acme/app:.fugaro/app.Dockerfile',
      tags: 'node,redis',
      description: 'the app image',
    }
    // A member outside the CLI's tag grammar (`IMAGE_TAG_RE`: lower-case, and no
    // member may be empty) and the empty list, which the row reads as no tags at
    // all rather than as a word of its own.
    for (const tags of ['node,Redis', 'Redis', 'node,', ',node', 'node,,redis', 'node,redis ', ' ']) {
      expect(validateArguments('image.add.plan', { ...values, tags }).ok, JSON.stringify(tags)).toBe(false)
      for (const operation of ['image.add.plan', 'image.add'] as const) {
        expect(
          () => argvFor(operation, { ...values, tags }, safeContext()),
          `${operation} ${JSON.stringify(tags)}`,
        ).toThrow(/not a list of tags this console will pass/)
      }
    }
    // ...and the count, in one word: `IMAGE_TAGS_MAX` members is the most the
    // CLI reads, and one over is refused by both gates. The members are
    // generated from the constant rather than written out, so this case moves
    // with it -- and `IMAGE_TAG_RE` is what says they are members at all.
    const atMost = Array.from({ length: IMAGE_TAGS_MAX }, (_, index) => `tag${String(index)}`)
    expect(atMost.every((tag) => IMAGE_TAG_RE.test(tag))).toBe(true)
    const list = atMost.join(',')
    expect(validateArguments('image.add.plan', { ...values, tags: list }).ok).toBe(true)
    expect([...argvFor('image.add.plan', { ...values, tags: list }, safeContext())]).toContain(`--tags=${list}`)
    expect(validateArguments('image.add.plan', { ...values, tags: `${list},node` }).ok).toBe(false)
    for (const operation of ['image.add.plan', 'image.add'] as const) {
      expect(() => argvFor(operation, { ...values, tags: `${list},node` }, safeContext())).toThrow(
        /not a list of tags this console will pass/,
      )
    }
    // The description: empty (the way a renderer says "no description" is by
    // leaving the argument out, so an empty `--description=` is a different argv
    // for the same entry), a control character -- a newline would break a listing
    // that prints one line per entry -- and the console's own bound.
    for (const description of ['', 'the app\nimage', 'the app\u0000image', 'x'.repeat(MAX_ARGUMENT_LENGTH + 1)]) {
      expect(
        validateArguments('image.add.plan', { ...values, description }).ok,
        JSON.stringify(description),
      ).toBe(false)
      for (const operation of ['image.add.plan', 'image.add'] as const) {
        expect(
          () => argvFor(operation, { ...values, description }, safeContext()),
          `${operation} ${JSON.stringify(description)}`,
        ).toThrow(/not a value this console will pass/)
      }
    }
    // ...and the values both gates do carry are the ones the case above writes
    // out: a list inside the grammar and a description with a space in it.
    expect(validateArguments('image.add', values).ok).toBe(true)
    expect([...argvFor('image.add', values, safeContext())]).toContain('--description=the app image')
  })

  it('spawns `settings` with exactly these words and no argument a renderer can fill', () => {
    // The settings read (the settings-edit plan's C1, D1102). One argv, written
    // out: the command, its one fixed flag and the installation's own
    // `--project`. The command takes positional keys or globs (`settings
    // [KEY|GLOB ...]`) and seven more flags of its own, and **none of them is a
    // word of this row**: a renderer chooses nothing about this read, which is
    // why `args` is empty and the `does not declare` loop below is the half
    // that says so. The keys the screen draws are the document's own rows.
    expect([...argvFor('settings.read', {}, safeContext({ project: 'chosen' }))]).toEqual([
      'settings',
      '--json',
      '--project',
      'chosen',
    ])
    // **`--offline` is deliberately not a word of this row** (the plan's own
    // sentence): the read answers the layers that could not be read with a
    // `state` saying so, and the screen draws that row as unread. An offline
    // read would answer less and say less about it.
    expect(SPAWN_COMMANDS.filter((row) => row.words[0] === 'settings').map((row) => row.operation)).toEqual([
      'settings.read',
      'settings.edit',
    ])
    for (const key of ['key', 'glob', 'layer', 'grep', 'repo', 'allRepos', 'dir', 'project', 'config']) {
      expect(() => argvFor('settings.read', { [key]: 'x' }, safeContext()), key).toThrow(/does not declare/)
    }
  })

  it('spawns `settings set` for a narrowing with exactly these words, and `--no-apply`', () => {
    // The settings write (the settings-edit plan's C3, D1103, D1104, D1107).
    // One argv, written out word by word: the group, the subcommand, the key,
    // the layer the read's own row named (**D1105** -- it is the main process's
    // fact and no schema key declares it), the phase's words, the installation's
    // two flags, and last of all the terminator with the operator's value behind
    // it.
    //
    // **The value is behind `--` and the `--` is last but one** (D1104, and the
    // reason this row is the one that terminates): the value is a positional, so
    // a value spelled `-draft` or `--layer` would otherwise be read as a flag,
    // and the CLI's own parser stops reading flags at the terminator -- a
    // `--project` written after it would be a positional rather than a flag. The
    // terminator is emitted by `argvFor` after every flag this row knows, which
    // is why the order below is the order a child gets.
    //
    // **A narrowing's one phase word is `--no-apply`** (D1572): the CLI asks
    // nothing -- no confirmation, no typed name, no flag at all
    // (`docs/no-prompt-policy/`) -- and the word the console passes says *save
    // this and run none of its follow-up steps*. The console runs the chain
    // itself, after the operator has seen what is owed. The dry run's
    // classification decides the console's own question -- the tick, which gates
    // Confirm for a widening -- and not a word of this argv.
    //
    // **The write carries it only for a child that registers it**, and
    // `noApply: true` below is that child: the fact is the main process's answer
    // to `NO_APPLY_CLI_FLOOR` (`noApplySupported`, asked once in `CliSource`'s
    // `#plan`), and no released CLI has the flag yet -- so this vector is the
    // day a release registers it, which is what the plan's own test asks for
    // (`--no-apply` on both write phases), and the case after this one is the
    // same plan with the answer absent, which is today's write.
    //
    // **The phase table is the only place a phase becomes words.**
    // `SETTINGS_EDIT_PHASE_WORDS` is keyed by the main process's own phase
    // (`settingsedit.ts`'s `phaseOf`, from the dry run's `widening` field), and
    // the vector below is where the narrowing's `--no-apply` is written down.
    const args = { op: 'set', key: 'budget.cap_usd', value: '25' }
    const narrowing = [...argvFor('settings.edit', args, {
      ...safeContext({ project: 'chosen' }),
      settingsEdit: { phase: 'narrowing', layer: 'project', noApply: true },
    })]
    expect(narrowing).toEqual([
      'settings',
      'set',
      'budget.cap_usd',
      '--layer',
      'project',
      '--no-apply',
      '--project',
      'chosen',
      '--',
      '25',
    ])
  })

  it('spells one write argv for a widening and for a narrowing alike', () => {
    // The classification is not a word: a widening and a narrowing are one
    // command line, and the same one the vector above writes out. What a
    // widening adds is the console's own gate -- `confirmNeedsTick` and the
    // main process's refusal of an unticked yes -- rather than a flag.
    const args = { op: 'set', key: 'budget.cap_usd', value: '25' }
    const context = (phase: 'widening' | 'narrowing'): Parameters<typeof argvFor>[2] => ({
      ...safeContext({ project: 'chosen' }),
      settingsEdit: { phase, layer: 'project', noApply: true },
    })
    const widening = [...argvFor('settings.edit', args, context('widening'))]
    const narrowing = [...argvFor('settings.edit', args, context('narrowing'))]
    expect(widening).toEqual([
      'settings',
      'set',
      'budget.cap_usd',
      '--layer',
      'project',
      '--no-apply',
      '--project',
      'chosen',
      '--',
      '25',
    ])
    expect(narrowing).toEqual(widening)
  })

  it('holds `--no-apply` off the wire for a child whose CLI does not register it', () => {
    // **The other side of the gate, and the write this console spawns today.**
    // `--no-apply` is the plan's row word (D1565, D1572) and no release of the
    // CLI registers it, so `noApplySupported` answers `false` for every version
    // an operator can have installed (`NO_APPLY_CLI_FLOOR` is unset) and the
    // plan's third fact is absent -- which is what makes the word leave the
    // argv while the phase table keeps it. Without this, every confirmed
    // settings edit would be spawned into `unknown flag: --no-apply`, which is
    // the whole write failing rather than the change being saved.
    //
    // Both write phases carry it, and the dry run is untouched by the gate: it
    // never had a word of that kind (`--dry-run --json` are the command's own).
    const args = { op: 'set', key: 'budget.cap_usd', value: '25' }
    for (const phase of ['widening', 'narrowing'] as const) {
      expect([
        ...argvFor('settings.edit', args, {
          ...safeContext({ project: 'chosen' }),
          settingsEdit: { phase, layer: 'project' },
        }),
      ]).toEqual(['settings', 'set', 'budget.cap_usd', '--layer', 'project', '--project', 'chosen', '--', '25'])
      // An explicit `false` is the same answer as an absent fact: the gate is
      // `!== true`, so neither spelling can put the word on the wire.
      expect([
        ...argvFor('settings.edit', args, {
          ...safeContext({ project: 'chosen' }),
          settingsEdit: { phase, layer: 'project', noApply: false },
        }),
      ]).not.toContain('--no-apply')
    }
    expect([
      ...argvFor('settings.edit', args, {
        ...safeContext({ project: 'chosen' }),
        settingsEdit: { phase: 'dry-run', layer: 'project', noApply: true },
      }),
    ]).toEqual([
      'settings',
      'set',
      'budget.cap_usd',
      '--layer',
      'project',
      '--dry-run',
      '--json',
      '--project',
      'chosen',
      '--',
      '25',
    ])
    // And the gate is per word and keyed by name: the table that holds the word
    // names the release fact it is held behind, so a word cannot be gated on the
    // phase or the layer. Its two groups are the write's one word and the plan
    // window's four (RW, D3534), and the whole table is pinned here because a
    // word added to it is a word the console is holding off the wire: the Go pin
    // beside this one (`docs_desktop_console_test.go`) reads the same table.
    expect(SPAWN_WORD_GATES).toEqual({
      '--no-apply': 'noApply',
      '--window': 'planWindow',
      '--expand': 'planWindow',
      '--node': 'planWindow',
      '--page': 'planWindow',
    })
  })

  it('puts only the dry run’s own words on a dry run, and never a value anywhere but after `--`', () => {
    // The dry run is the first of the two spawns and it writes nothing (D1106):
    // `--dry-run` and `--json` are its two words, and a write's phase words are
    // none of them -- the phase is decided **after** this document comes back,
    // so a dry run cannot carry a write's words.
    const args = { op: 'set', key: 'budget.cap_usd', value: '25' }
    const dry = [...argvFor('settings.edit', args, {
      ...safeContext({ project: 'chosen' }),
      settingsEdit: { phase: 'dry-run', layer: 'project' },
    })]
    expect(dry).toEqual([
      'settings',
      'set',
      'budget.cap_usd',
      '--layer',
      'project',
      '--dry-run',
      '--json',
      '--project',
      'chosen',
      '--',
      '25',
    ])
    expect(dry).toContain('--dry-run')
    // A value that is spelled like this row's own flags is still a value: it is
    // one element of an array argv spawned with `shell: false`, and the
    // terminator is what keeps the child's parser from reading it as a flag. The
    // layer word the child is given is the read's, not the value's.
    const tricky = [...argvFor(
      'settings.edit',
      { op: 'set', key: 'budget.cap_usd', value: '--layer' },
      { ...safeContext({ project: 'chosen' }), settingsEdit: { phase: 'narrowing', layer: 'local', noApply: true } },
    )]
    expect(tricky).toEqual([
      'settings',
      'set',
      'budget.cap_usd',
      '--layer',
      'local',
      '--no-apply',
      '--project',
      'chosen',
      '--',
      '--layer',
    ])
    expect(tricky.indexOf('--')).toBe(tricky.length - 2)
    expect(tricky[tricky.length - 1]).toBe('--layer')
  })

  it('spawns `settings unset` with no value and no terminator, and the same phase word at either phase', () => {
    // **The unset form has nothing behind a terminator at all** (D1103): there
    // is no value to protect, and a row that emitted a bare `--` would be a
    // command line with an empty positional the CLI does not take. The key is
    // the only positional this argv has, and the layer is still the read's.
    expect([
      ...argvFor(
        'settings.edit',
        { op: 'unset', key: 'budget.cap_usd' },
        { ...safeContext({ project: 'chosen' }), settingsEdit: { phase: 'narrowing', layer: 'local', noApply: true } },
      ),
    ]).toEqual([
      'settings',
      'unset',
      'budget.cap_usd',
      '--layer',
      'local',
      '--no-apply',
      '--project',
      'chosen',
    ])
    // An `unset` that **widens** -- the CLI classifies it, and the console asks
    // the same question of either subcommand -- carries the same one phase word
    // and still no terminator. The two spellings differ by the subcommand word
    // and the layer, and by nothing else.
    //
    // **And the `repo` layer is the one that names its checkout** (RC80, L12):
    // `--repo <directory>` follows the layer word, so the file written is the
    // installation's own directory rather than whichever checkout the child's
    // cwd happens to be in (`settingsRepoFile`).
    expect([
      ...argvFor(
        'settings.edit',
        { op: 'unset', key: 'rigor.areas' },
        { ...safeContext({ project: 'chosen' }), settingsEdit: { phase: 'widening', layer: 'repo', noApply: true } },
      ),
    ]).toEqual([
      'settings',
      'unset',
      'rigor.areas',
      '--layer',
      'repo',
      '--repo',
      '/Users/owner/src/fugaro',
      '--no-apply',
      '--project',
      'chosen',
    ])
  })

  it('names the installation’s directory on a `repo`-layer edit at either phase, and on no other layer', () => {
    // **The one layer whose document is a repository's names which repository**
    // (RC80, L12). The layer word alone says *a checkout's `fugaro.yaml`* and
    // not *which*, and a write that names no checkout is written into whatever
    // directory the child runs in -- a file the confirmation window could not
    // name. The value is `context.directory`, the installation's own recorded
    // directory: never a renderer's, and the same word the two project flags
    // beside it come from.
    const args = { op: 'set', key: 'budget.cap_usd', value: '25' }
    const dry = [
      ...argvFor('settings.edit', args, {
        ...safeContext({ project: 'chosen', directory: '/Users/owner/src/checkout' }),
        settingsEdit: { phase: 'dry-run', layer: 'repo', noApply: true },
      }),
    ]
    expect(dry).toEqual([
      'settings',
      'set',
      'budget.cap_usd',
      '--layer',
      'repo',
      '--repo',
      '/Users/owner/src/checkout',
      '--dry-run',
      '--json',
      '--project',
      'chosen',
      '--',
      '25',
    ])
    // The pair is in front of the terminator, so the child reads it as a flag
    // and a value spelled `--repo` behind `--` is still a value.
    expect(dry.indexOf('--repo')).toBeLessThan(dry.indexOf('--'))
    expect(dry.indexOf('--repo')).toBe(dry.indexOf('--layer') + 2)
    // Both phases carry the same pair (D1107): the write is the dry run's own
    // line with the phase words swapped, so what the window showed is what is
    // spawned word for word.
    const write = [
      ...argvFor('settings.edit', args, {
        ...safeContext({ project: 'chosen', directory: '/Users/owner/src/checkout' }),
        settingsEdit: { phase: 'narrowing', layer: 'repo' },
      }),
    ]
    expect(write).toEqual([
      'settings',
      'set',
      'budget.cap_usd',
      '--layer',
      'repo',
      '--repo',
      '/Users/owner/src/checkout',
      '--project',
      'chosen',
      '--',
      '25',
    ])
    // The two layers that are files of the machine or of the project carry no
    // such word: their document is not a checkout's, and a `--repo` there would
    // be a flag the CLI refuses (`--repo` names a repository's `fugaro.yaml`).
    for (const layer of ['local', 'project']) {
      expect([
        ...argvFor('settings.edit', args, {
          ...safeContext({ project: 'chosen' }),
          settingsEdit: { phase: 'narrowing', layer },
        }),
      ], layer).not.toContain('--repo')
    }
    // **A `repo`-layer plan with no directory is refused rather than spawned**:
    // the WSL route answers no directory at all until Part D translates one
    // (`WslRoute.directory`), and an edit whose target cannot be named is one
    // nobody can confirm.
    expect(() =>
      argvFor('settings.edit', args, {
        ...safeContext({ project: 'chosen' }),
        directory: undefined,
        settingsEdit: { phase: 'narrowing', layer: 'repo' },
      }),
    ).toThrow(/needs the installation/)
    // And the value is held to the installation-value rule like the project name
    // and the config path beside it, so a directory a document or a hostile
    // source wrote cannot become a command word.
    expect(() =>
      argvFor('settings.edit', args, {
        ...safeContext({ project: 'chosen', directory: '/tmp/x\n--project' }),
        settingsEdit: { phase: 'narrowing', layer: 'repo' },
      }),
    ).toThrow(/not a value this console will pass/)
    // **A renderer cannot supply it**: `repo` is not a key of the operation's
    // schema, so a payload naming one is refused before a word is built, and the
    // argv built from the rest of that payload carries the installation's own
    // directory and nothing the renderer wrote.
    expect(() =>
      argvFor('settings.edit', { op: 'set', key: 'k', value: 'v', repo: '/tmp/elsewhere' }, {
        ...safeContext({ project: 'chosen' }),
        settingsEdit: { phase: 'narrowing', layer: 'repo' },
      }),
    ).toThrow(/does not declare/)
    const fromPayload = [
      ...argvFor('settings.edit', { op: 'set', key: 'k', value: 'v' }, {
        ...safeContext({ project: 'chosen' }),
        settingsEdit: { phase: 'narrowing', layer: 'repo' },
      }),
    ]
    expect(fromPayload).not.toContain('/tmp/elsewhere')
    expect(fromPayload).toContain('/Users/owner/src/fugaro')
  })

  it('carries the installation’s config path and `--no-apply` on a settings write, and refuses every word a renderer could not be trusted with', () => {
    // The two flags every cloud command of this tab takes (rule 3): the write is
    // not special, and an installation that declares a config file gets it.
    expect([
      ...argvFor(
        'settings.edit',
        { op: 'set', key: 'budget.cap_usd', value: '25' },
        {
          ...safeContext({ project: 'chosen', configPath: '/tmp/owner/config.yaml' }),
          settingsEdit: { phase: 'narrowing', layer: 'project', noApply: true },
        },
      ),
    ]).toEqual([
      'settings',
      'set',
      'budget.cap_usd',
      '--layer',
      'project',
      '--no-apply',
      '--project',
      'chosen',
      '--config',
      '/tmp/owner/config.yaml',
      '--',
      '25',
    ])
    // **Three words of this argv are not the renderer's to name.** `layer` and
    // `phase` are not keys of the operation's schema, so a payload carrying one
    // is refused before a word is built; the layer reaches the argv only through
    // `context.settingsEdit`, which only the main process holds.
    const context = {
      ...safeContext({ project: 'chosen' }),
      settingsEdit: { phase: 'narrowing' as const, layer: 'project', noApply: true },
    }
    for (const key of ['layer', 'phase', 'repo', 'yes', 'dir', 'project', 'config', 'add', 'remove']) {
      expect(() => argvFor('settings.edit', { op: 'set', key: 'k', value: 'v', [key]: 'x' }, context), key).toThrow(
        /does not declare/,
      )
    }
    // A row that carries a layer flag with no layer to write is refused rather
    // than defaulted, and a layer outside the three documents an edit lands in
    // is refused by name.
    expect(() => argvFor('settings.edit', { op: 'set', key: 'k', value: 'v' }, {
      ...safeContext(),
    } as Parameters<typeof argvFor>[2])).toThrow(/needs the layer/)
    expect(() => argvFor('settings.edit', { op: 'set', key: 'k', value: 'v' }, {
      ...safeContext(),
      settingsEdit: { phase: 'narrowing', layer: 'global' },
    })).toThrow(/which is not one of the three documents/)
    // And **no other row may carry a phase**: the table column that emits
    // `--layer` is this row's alone.
    expect(() => argvFor('settings.read', {}, {
      ...safeContext(),
      settingsEdit: { phase: 'narrowing', layer: 'project' },
    })).toThrow(/takes no settings phase/)
  })

  it('has exactly one settings row for each question, and no `settings` verb on the never table', () => {
    // The group's other words are not on this table at all: `settings get` is a
    // read the console does not make, and the group's flags, positional keys and
    // globs are not words of either row -- so the only two `settings` rows are
    // the read and the edit above, and a third one is a test failure rather than
    // a review finding.
    expect(SPAWN_COMMANDS.filter((row) => row.words[0] === 'settings').map((row) => row.operation)).toEqual([
      'settings.read',
      'settings.edit',
    ])
    // The phase table is the only thing that produces a phase's words: the dry
    // run's two, and then **`--no-apply`** for either write phase (D1565,
    // D1572) -- the word that says *save this and run none of its follow-up
    // steps*, which is what the console's own chain (`apply.pending` and the
    // `fugaro apply` that follows it) is for. **The table is the spelling and
    // not the argv**: the write's word goes out only for a plan whose
    // `noApply` answers for it (`SPAWN_WORD_GATES`, read
    // against `NO_APPLY_CLI_FLOOR`), which the two cases above drive from both sides. A
    // fourth phase, a write phase that lost the word, or a word on the dry run
    // fails here.
    expect(Object.keys(SETTINGS_EDIT_PHASE_WORDS).sort()).toEqual(['dry-run', 'narrowing', 'widening'])
    expect(SETTINGS_EDIT_PHASE_WORDS['dry-run']).toEqual(['--dry-run', '--json'])
    expect(SETTINGS_EDIT_PHASE_WORDS['widening']).toEqual(['--no-apply'])
    expect(SETTINGS_EDIT_PHASE_WORDS['narrowing']).toEqual(['--no-apply'])
  })

  it('takes the `=` form on the summary row, and never an empty one', () => {
    expect(() => assertArgvFlags('runs.summary', ['runs', 'summary', '--json', '--since=7d'])).not.toThrow()
    expect(() => assertArgvFlags('runs.summary', ['runs', 'summary', '--json', '--since='])).toThrow()
    // A bare `--since` is a word of the *runs list's* own argv (`--since` is on
    // `SPAWN_FLAGS`, where the list and the stats read emit it as its own word
    // with the value beside it), so this check admits it for every row. It is
    // not a word the summary row can produce: the row's declared flag is the
    // `=` form, so the builder emits `--since=<window>` or nothing at all.
    expect(() => assertArgvFlags('runs.summary', ['runs', 'summary', '--json', '--since'])).not.toThrow()
    expect(argvFor('runs.summary', { since: '7d' }, safeContext())).toContain('--since=7d')
    expect(argvFor('runs.summary', {}, safeContext())).not.toContain('--since')
    // The prefix is this row's own: no other row may borrow it, and the
    // summary may not borrow the launch's two or the runs list's two.
    for (const row of ['live.watch', 'runs.list', 'run.diagnose', 'spend.report']) {
      expect(() => assertArgvFlags(row, [row, '--since=7d']), row).toThrow()
    }
    expect(() => assertArgvFlags('runs.summary', ['runs', 'summary', '--json', '--limit=25'])).toThrow()
    expect(() => assertArgvFlags('runs.summary', ['runs', 'summary', '--json', '--title=x'])).toThrow()
  })

  it('keeps `--watch` and every other runs ls flag off the runs list row', () => {
    // `--watch` is `watch` under another name and is on the never-reachable
    // table as a *flag*, so it stays refused however a payload spells it. The
    // page and the cursor are the only two words this task adds: every other
    // `runs ls` flag (`--state`, `--batch`, `--interval`, `--watch`) is not a
    // key of the operation's schema and has no row table entry either.
    for (const value of ['--watch', '--interval=10s', '--state=failed']) {
      expect(validateArguments('runs.list', { after: value }).ok, value).toBe(false)
      expect(validateArguments('runs.list', { limit: value }).ok, value).toBe(false)
    }
    for (const key of ['watch', 'state', 'batch', 'interval']) {
      expect(() => argvFor('runs.list', { [key]: true }, safeContext()), key).toThrow(/does not declare/)
    }
    expect(() => assertArgvFlags('runs.list', ['runs', 'ls', '--json', '--watch'])).toThrow(/--watch/)
  })

  it('refuses a pull request that is not a number the validator would hand over', () => {
    for (const value of ['412', ' 412', '-1', '412; rm -rf /'] as const) {
      expect(() => argvFor('runs.list', { pr: value }, safeContext()), value).toThrow(/not a pull request number/)
    }
    for (const value of [-1, 0, 1.5, Number.NaN, Number.POSITIVE_INFINITY]) {
      expect(() => argvFor('runs.list', { pr: value }, safeContext()), String(value)).toThrow(
        /not a pull request number/,
      )
    }
  })

  it('accepts the report window `report` reads, and only that one', () => {
    // `spend.report`'s `--since` is not `runs ls`'s: `reportRange` reads a date
    // or `Nd`/`Nw`, so `12w` and `2026-10-01` must survive argvFor while `3h`
    // is the runs grammar's shape and never reaches this row from the schema.
    for (const value of ['2026-10-01', '30d', '12w'] as const) {
      const argv = argvFor('spend.report', { since: value }, safeContext())
      expect(argv[argv.indexOf('--since') + 1], value).toBe(value)
    }
  })

  // The two guards are two alphabets -- the validator's grammar per kind and the
  // spawn side's ARGUMENT_RE -- and a value the first admits and the second
  // refuses is a refusal the operator sees only after the click. Task 1.2's
  // `runSince` admitted `1µs` (U+00B5) and `1μs` (U+03BC), which the spawn
  // alphabet refuses, so every `--since` and every other string a validator can
  // hand over is driven through both here.
  it('turns every value the validator accepts into argv, so the two guards agree', () => {
    const samples: readonly (readonly [OperationName, Record<string, unknown>])[] = [
      ['runs.list', { since: '0' }],
      ['runs.list', { since: '7d' }],
      ['runs.list', { since: '+7d' }],
      ['runs.list', { since: '36h' }],
      ['runs.list', { since: '1h30m' }],
      ['runs.list', { since: '1.5h' }],
      ['runs.list', { since: '+5h' }],
      ['runs.list', { since: '1us' }],
      ['runs.list', { since: '1µs' }],
      ['runs.list', { since: '1μs' }],
      ['runs.list', { since: '300ms' }],
      ['spend.report', { since: '12w', until: '2026-10-16', by: 'person' }],
      ['run.diagnose', { run: '20260101-120000-abcd' }],
    ]
    for (const [operation, payload] of samples) {
      const decision = validateArguments(operation, payload)
      if (!decision.ok) continue
      expect(() => argvFor(operation, decision.args, safeContext()), `${operation} ${JSON.stringify(payload)}`).not.toThrow()
    }
    // ...and the agreement is not vacuous: the ASCII forms do get through.
    expect(validateArguments('runs.list', { since: '1us' }).ok).toBe(true)
    expect(validateArguments('runs.list', { since: '1h30m' }).ok).toBe(true)
  })

  it('refuses a value that is not a boolean or a string where the schema says so', () => {
    expect(() => argvFor('runs.list', { mine: 'yes' }, safeContext())).toThrow(/not a boolean/)
    expect(() => argvFor('runs.list', { repo: 7 }, safeContext())).toThrow(/not a string/)
    expect(() => argvFor('secrets.inventory', { scope: 'everything' }, safeContext())).toThrow(/two scopes/)
  })

  it.each([
    'a; rm -rf /',
    '$(id)',
    '`id`',
    'a b',
    'a"b',
    "a'b",
    'a|b',
    'a&b',
    'a>b',
    'a$(b)',
    'a\ttab',
    'a\nnewline',
    '-e',
    '--json',
    '',
  ])('refuses %j as any declared value of any operation', (value) => {
    for (const row of SPAWN_COMMANDS) {
      for (const spec of row.args) {
        if (spec.kind !== 'value') continue
        expect(
          () => argvFor(row.operation, { [spec.key]: value }, safeContext()),
          `${row.operation} ${spec.key}`,
        ).toThrow()
      }
    }
    expect(isSafeArgumentValue(value)).toBe(false)
  })

  it('accepts the values the surface admits, so the refusal above is not vacuous', () => {
    for (const value of ['acme/widgets', '20260101-120000-abcd', '2026-01-01', '3d', 'day', '412', 'project-wide']) {
      expect(isSafeArgumentValue(value), value).toBe(true)
    }
  })

  it('leaves no shell metacharacter in any argv it builds', () => {
    // The mutation this catches is the plan's own: a command built as a template
    // string (`fugaro watch --json --project ${project}` handed to a shell)
    // would carry a space and a whole command in one element.
    //
    // **The fleet halt's reason is the one element this test excuses**, and the
    // exemption is written as the assertions below rather than as a `continue`
    // (the console-fixes plan's RH, D3530): the halt's argv carries
    // `src/shared/halt.ts`'s `HALT_REASON` -- `halted from the console`, the
    // sentence `docs/console-fixes-late-nov/contract-halt.md` froze as the
    // kill's own `--reason` -- and it is the one word of any argv this table
    // builds that is a sentence rather than a token. Nothing a caller sends can
    // reach it: it is a constant of the contract, emitted by `argvFor` from the
    // row's `reasonFlag`, not an argument of any kind. The halt's *other* words
    // are held to the rule like every other row's, and no other row may carry a
    // reason at all.
    //
    // The WSL route refuses that word whatever this test says
    // (`assertDistroWordsAreSafe`: a word that does not begin with `-` and
    // carries a space is a shell metacharacter there, D3), so the halt fails
    // closed inside a distribution until the contract's sentence is spelled as
    // one word. The host route spawns with `shell: false` and an array argv,
    // where the word is a word.
    for (const row of SPAWN_COMMANDS) {
      const argv = argvFor(row.operation, {}, contextFor(row.operation))
      const isHalt = row.operation === 'fleet.halt'
      const reasonAt = isHalt ? argv.indexOf('--reason') + 1 : -2
      if (isHalt) {
        expect(reasonAt, 'the halt’s argv carries --reason and its sentence').toBeGreaterThan(0)
      } else {
        expect(argv, `${row.operation} carries a reason`).not.toContain('--reason')
      }
      for (const [index, element] of argv.entries()) {
        if (index === reasonAt) {
          expect(element, 'the halt’s reason is the contract’s own sentence').toBe(HALT_REASON)
          continue
        }
        expect(element, `${row.operation}: ${element}`).not.toMatch(/[\s;&|`$(){}<>"'\\]/)
      }
      expect(['sh', '/bin/sh', 'bash', 'zsh']).not.toContain(argv[0])
    }
  })

  it('builds the fleet halt as `budget kill --all`, with no argument a payload can widen', () => {
    // **The console-fixes plan's RH, from the spawn side** (D3530). This is the
    // one row here whose words stop work, so its argv is pinned word for word
    // rather than read back off the table: the command path's three words, the
    // reason the contract spells, and the installation's flag. `--all` is the
    // whole project and the only scope the row may name -- a repository or a
    // workspace would be a kill the button does not describe, and `src/main/ipc.ts`
    // refuses both scopes for every caller -- and the reason is
    // `src/shared/halt.ts`'s sentence rather than anything a renderer sends.
    const row = SPAWN_COMMANDS.find((candidate) => candidate.operation === 'fleet.halt')
    expect(row?.words.join(' ')).toBe('budget kill --all')
    expect(row?.reasonFlag).toBe('--reason')
    // **No declared argument at all**, which is this table's way of saying that
    // nothing a renderer sends reaches the child: the project is main's own read
    // of the active installation, the reason is the column above, and the count
    // comes from the existing `budget.show` row.
    expect(row?.args).toEqual([])
    expect([...argvFor('fleet.halt', {}, safeContext())]).toEqual([
      'budget',
      'kill',
      '--all',
      '--reason',
      HALT_REASON,
      '--project',
      PROJECT,
    ])
    // A payload that names a scope is refused by name before any process exists,
    // and the keys below are the ones a kill could be widened with -- including
    // `all`, which is a word of the command path rather than an argument.
    for (const key of ['repo', 'workspace', 'scope', 'all', 'reason']) {
      expect(() => argvFor('fleet.halt', { [key]: 'example-owner/example-repo' }, safeContext()), key).toThrow(
        /does not declare/,
      )
    }
    // ...and `--workspace` is a flag this module may not emit at all, on any
    // row, which is one ban the flag list itself carries. `--repo` is a declared
    // argument of other rows (`runs ls`, `user ls`), so the halt is kept off that
    // one by the argv pin above and by the never table (`ipc.test.ts`), not here.
    expect(SPAWN_FLAGS).not.toContain('--workspace')
    for (const other of SPAWN_COMMANDS) {
      expect(argvFor(other.operation, {}, contextFor(other.operation)), other.operation).not.toContain('--workspace')
    }
  })

  it('refuses a flag the console must never emit, through the never table', () => {
    expect(() => argvFor('budget.show', {}, safeContext())).not.toThrow()
    // `--strict` and `--follow` are rows of the never table, and the guard is
    // inside argvFor so no row, argument or later edit can emit one.
    const strict = planFor('environment.report', {}, safeContext())
    expect(strict.argv).not.toContain('--strict')
    expect(strict.argv).not.toContain('--follow')
  })

  it('refuses a subcommand outside the table before any process exists', () => {
    const spawner = recordingSpawner()
    expect(() => planFor('budget kill' as OperationName, {}, safeContext())).toThrow(/not a console operation/)
    expect(() => spawnCommandFor('exec')).toThrow(/not a console operation/)
    expect(spawner.calls).toHaveLength(0)
  })

  it('fails a table whose argv does not start with the operation’s command', () => {
    const mutated = SPAWN_COMMANDS.map((row) =>
      row.operation === 'run.diagnose' ? { ...row, words: ['budget', 'kill', '--json'] } : row,
    )
    expect(() => assertSpawnSurface(mutated)).toThrow(/does not start with diagnose/)
  })

  it('fails a table that drops a flag the surface fixes, or adds an argument it does not accept', () => {
    expect(() =>
      assertSpawnSurface(
        SPAWN_COMMANDS.map((row) => (row.operation === 'budget.show' ? { ...row, words: ['budget', 'show'] } : row)),
      ),
    ).toThrow(/fixes --json/)
    expect(() =>
      assertSpawnSurface(
        SPAWN_COMMANDS.map((row) =>
          row.operation === 'live.watch'
            ? { ...row, args: [...row.args, { key: 'json', flag: '--json', kind: 'value' as const }] }
            : row,
        ),
      ),
    ).toThrow(/the operation does not accept/)
  })

  it('fails a table that drops or adds --project, or moves --dir (rules 3 and 5)', () => {
    // Review round 2 of PR 478: the doc-comment named "a row that drops
    // `takesProject` from `watch`" as a mutation this check fails, and the body
    // never read the column -- a table with both columns false on every row
    // was accepted, and `argvFor` would then spawn watch and doctor with no
    // --project and no --dir.
    const flip = (operation: string, change: Partial<SpawnCommand>): SpawnCommand[] =>
      SPAWN_COMMANDS.map((row) => (row.operation === operation ? { ...row, ...change } : row))
    expect(() => assertSpawnSurface(flip('live.watch', { takesProject: false }))).toThrow(
      /live\.watch .*--project/,
    )
    expect(() => assertSpawnSurface(flip('cli.version', { takesProject: true }))).toThrow(/cli\.version .*--project/)
    expect(() => assertSpawnSurface(flip('environment.report', { dirFlag: false }))).toThrow(
      /environment\.report .*--dir/,
    )
    expect(() => assertSpawnSurface(flip('runs.list', { dirFlag: true }))).toThrow(/runs\.list .*--dir/)
    expect(() =>
      assertSpawnSurface(SPAWN_COMMANDS.map((row) => ({ ...row, takesProject: false, dirFlag: false }))),
    ).toThrow(/--project/)
  })

  it('fails a table whose `=`-form flags are not the ones the surface names (C2)', () => {
    // The runs list is the first row that is a read and carries `=`-form words,
    // and the check that holds them to `EQUALS_FORM_FLAGS` is two-sided. Both
    // directions are mutations of the real table, so a later edit that drops
    // either half fails here: a row writing an `=`-form flag the table does not
    // name, and a row writing a named one as a separate word.
    const withFlag = (key: string, flag: string): SpawnCommand[] =>
      SPAWN_COMMANDS.map((row) =>
        row.operation === 'runs.list'
          ? { ...row, args: row.args.map((spec) => (spec.key === key ? { ...spec, flag } : spec)) }
          : row,
      )
    // `--since` is a plain word here; in `=` form it is a permission the table
    // does not carry, and `assertArgvFlags` would refuse it only at spawn time.
    expect(() => assertSpawnSurface(withFlag('since', '--since='))).toThrow(/EQUALS_FORM_FLAGS/)
    // `--limit=` is a member; written without its `=` the row no longer declares
    // the prefix the table admits, and `argvFor` would build the word
    // `--limit50` from the flag and the number it renders.
    expect(() => assertSpawnSurface(withFlag('limit', '--limit'))).toThrow(/EQUALS_FORM_FLAGS/)
    // ...and the real row passes it, so neither case is one that refuses every
    // table: the two mutations above are what the check is for.
    expect(() => assertSpawnSurface(SPAWN_COMMANDS)).not.toThrow()
  })

  it('fails a table with a command-bearing operation missing from it', () => {
    expect(() => assertSpawnSurface(SPAWN_COMMANDS.filter((row) => row.operation !== 'runs.list'))).toThrow(
      /runs.list has no row/,
    )
  })

  // **The move (GV3.2) is the one row whose argv carries words no `row.words`
  // holds**: its positional and its `--to` are the document's own -- the source
  // checks the two keys the payload sent and spells the words itself -- and its
  // `--expect` is emitted from the main process's copy of the record, so
  // `assertArgvFlags`, which reads `row.words`, can see none of the three. The
  // four cases below are the whole of what keeps those words one row's and keeps
  // the flag on `SPAWN_FLAGS`, and each is a mutation of the real table (or of a
  // real call) that only its own guard refuses -- so a guard dropped in a later
  // edit fails here instead of at a spawn. The flag one is the `--cd` hazard the
  // wrapper's case pins, one column over: an emitted `--expect` word that is not
  // on `SPAWN_FLAGS` would reach a child with nothing left to refuse it.
  const rowFor = (operation: string): SpawnCommand => {
    const row = SPAWN_COMMANDS.find((candidate) => candidate.operation === operation)
    if (row === undefined) throw new Error(`${operation} has no row in the spawn table`)
    return row
  }
  const replacingRow = (operation: string, change: Partial<SpawnCommand>): SpawnCommand[] =>
    SPAWN_COMMANDS.map((row) => (row.operation === operation ? { ...row, ...change } : row))

  it('fails a table that lends the move’s two kinds to another row, or takes them from the record’s (GV3.2)', () => {
    // The record's own row may not lose them: it would still carry its
    // compare-and-set, so nothing after this guard notices the kinds went.
    expect(() =>
      assertSpawnSurface(
        replacingRow('roadmap.move', {
          args: rowFor('roadmap.move').args.filter(
            (spec) => spec.kind !== 'roadmapTask' && spec.kind !== 'roadmapRelease',
          ),
        }),
      ),
    ).toThrow(/declares no move argument/)
    // ...and a row that is not the record's may not spell one. The payload check
    // behind this one refuses the same table with a sentence of its own
    // (`graph.read declares toRelease, which the operation does not accept`), so
    // which of the two a reader meets is what this case pins.
    expect(() =>
      assertSpawnSurface(
        replacingRow('graph.read', {
          args: [...rowFor('graph.read').args, { key: 'toRelease', flag: '--to', kind: 'roadmapRelease' }],
        }),
      ),
    ).toThrow(/spells a word of a move/)
    expect(() => assertSpawnSurface(SPAWN_COMMANDS)).not.toThrow()
  })

  it('fails a table that lends the move’s compare-and-set to another row, or drops it from the record’s (GV3.2)', () => {
    expect(() => assertSpawnSurface(replacingRow('graph.read', { expectFlag: '--expect' }))).toThrow(
      /carries a compare-and-set/,
    )
    // The column is the only thing that makes `argvFor` emit the word at all, so
    // dropping it is a move with no compare-and-set rather than a shorter argv --
    // and no other guard reads the column.
    expect(() => assertSpawnSurface(replacingRow('roadmap.move', { expectFlag: undefined }))).toThrow(
      /has no compare-and-set/,
    )
    expect(() => assertSpawnSurface(SPAWN_COMMANDS)).not.toThrow()
  })

  it('fails a table that lends the repository flag to another row, or spells it on a row with no layer (RC80, L12)', () => {
    // The column is the only thing that makes `argvFor` emit `--repo <directory>`
    // for a `repo`-layer edit, and the pair with `layerFlag` is what makes the
    // target a value the window can name -- so both halves are mutations here.
    expect(() => assertSpawnSurface(replacingRow('graph.read', { repoFlag: '--repo' }))).toThrow(
      /carries a repository flag/,
    )
    // A repository flag with no layer to qualify is a document named and not a
    // layer: `--repo` decides *which* checkout of the layer written, and a row
    // that emits it with no `--layer` names a file the CLI resolves its own way.
    expect(() =>
      assertSpawnSurface(replacingRow('settings.edit', { repoFlag: '--repo', layerFlag: undefined })),
    ).toThrow(/names a layer's document and not a layer/)
    expect(() => assertSpawnSurface(replacingRow('settings.edit', { repoFlag: '--cd' }))).toThrow(
      /--cd, which is not a flag this console may spawn/,
    )
    expect(() => assertSpawnSurface(SPAWN_COMMANDS)).not.toThrow()
  })

  it('fails a table whose move emits a flag this module may not spawn (GV3.2)', () => {
    // `--cd` is `wsl.exe`'s own flag and is on no `SPAWN_FLAGS` row: a move that
    // emitted it would put a flag of the wrapper's into the CLI's command line,
    // and -- because the word never appears in `row.words` -- `assertArgvFlags`
    // would have nothing to refuse.
    expect(() => assertSpawnSurface(replacingRow('roadmap.move', { expectFlag: '--cd' }))).toThrow(
      /--cd, which is not a flag this console may spawn/,
    )
    expect(SPAWN_FLAGS).not.toContain('--cd')
    expect(() => assertSpawnSurface(SPAWN_COMMANDS)).not.toThrow()
  })

  it('refuses the move’s context on a row that is not the record’s (GV3.2)', () => {
    // The runtime half of the same rule, and the one a table mutation cannot
    // reach: the three words travel in the plan context rather than in the
    // payload, so a row that carries no compare-and-set has to refuse a context
    // that has one -- otherwise a read's argv would be built with the record's
    // own release on it. (`argvFor` refuses the reverse case -- the record's row
    // with a context that has no move -- one argument earlier, at "has no move to
    // spell", which its own case pins.)
    expect(() => argvFor('graph.read', {}, contextFor('roadmap.move'))).toThrow(/takes no move/)
    expect(() => argvFor('graph.read', {}, safeContext())).not.toThrow()
    expect(() =>
      argvFor('roadmap.move', { node: 'coordinator:gv/T1', toRelease: '' }, contextFor('roadmap.move')),
    ).not.toThrow()
  })

  it('builds argv as an array and hands the spawner `shell: false`', async () => {
    const spawner = recordingSpawner()
    const plan = planFor('budget.show', { repo: 'acme/widgets' }, safeContext({ binaryPath: '/opt/homebrew/bin/fugaro' }))
    void runToCompletion(plan, { spawner }).catch(() => undefined) // a fake child never closes: no late rejection
    expect(spawner.calls).toHaveLength(1)
    const call = spawner.calls[0]
    expect(call?.command).toBe('/opt/homebrew/bin/fugaro')
    expect(Array.isArray(call?.args)).toBe(true)
    expect(call?.args).toEqual(['budget', 'show', '--json', '--repo', 'acme/widgets', '--project', PROJECT])
    expect(call?.options.shell).toBe(false)
    expect(call?.options.cwd).toBe('/Users/owner/src/fugaro')
  })
})

describe('the wrapper on the spawn plan', () => {
  // T-C1 of docs/console-windows/implementation-plan.md, decision D1(a): the
  // plan names the program it starts (`command`) and the wrapper's own words
  // (`prefix`) apart from the CLI's argv, because on Windows the console starts
  // `wsl.exe` and `wsl.exe` starts the CLI inside a distribution.
  const WSL = 'C:\\Windows\\System32\\wsl.exe'
  // The two spellings of one directory, as the plan itself has them: `cwd` is
  // the host directory the console starts `wsl.exe` in, and `--cd` is the
  // directory *inside* the distribution the CLI starts in (T-D4's translation).
  const HOST_DIR = 'C:\\Users\\dimi\\src\\fugaro'
  const LINUX_DIR = '/home/dimi/src/fugaro'

  /** wslPlanFor is a plan `planFor` really builds for the WSL route -- the same
   * call `resolveBinary` and `startSidecar`'s caller make -- rather than a plan
   * assembled here. A hand-built one drifts: the wrapper's `sh -c` script, the
   * `--cd` that belongs to `wsl.exe` and the `fugaro` the distribution resolves
   * are all decided by `planFor`, so a fixture that spells them itself asserts
   * against a spawn line the console cannot produce. */
  const wslPlanFor = (operation: OperationName, args: ValidatedArguments = {}): SpawnPlan =>
    planFor(operation, args, safeContext({
      binaryPath: '',
      directory: HOST_DIR,
      wsl: { distro: 'Ubuntu', directory: LINUX_DIR, executable: WSL },
    }))

  /** The wrapper's words, which are `wsl.exe`'s own flags and then the `sh -c`
   * script: what follows the program on every spawned WSL line. */
  const WSL_WORDS = ['-d', 'Ubuntu', '--cd', LINUX_DIR, '-e', 'sh', '-c']

  it('keeps the program, the wrapper’s words and the CLI’s argv apart', () => {
    // The host route: the command *is* the CLI's program word, so `argv[0]` and
    // `command` are the same string and the spawned line is unchanged.
    const host = planFor('budget.show', {}, safeContext({ binaryPath: '/opt/homebrew/bin/fugaro' }))
    expect(host.command).toBe('/opt/homebrew/bin/fugaro')
    expect([...host.prefix]).toEqual([])
    expect(host.argv[0]).toBe('/opt/homebrew/bin/fugaro')
    expect([...spawnedArgv(host)]).toEqual(['/opt/homebrew/bin/fugaro', 'budget', 'show', '--json', '--project', PROJECT])
    expect([...spawnedArgv(host)]).toEqual([...host.argv].slice(0, 1).concat(host.argv.slice(1)))

    // The WSL route: the command is `wsl.exe`, the wrapper's words are its own
    // flags and the script, and `argv[0]` is `fugaro` -- the bare name the
    // *distribution* resolves, which is the whole point of running the CLI
    // inside it.
    const wsl = wslPlanFor('cli.version')
    expect(wsl.command).toBe(WSL)
    expect(wsl.argv[0]).toBe(FUGARO_BINARY_NAME)
    expect([...wsl.prefix]).toEqual(WSL_WORDS.slice(0, 5))
    const spawned = [...spawnedArgv(wsl)]
    expect(spawned.slice(0, 8)).toEqual([WSL, ...WSL_WORDS])
    // The CLI's argv is *inside* the script, quoted, and not a word of its own:
    // that is where it is when the CLI runs (T-F4).
    expect(spawned).toHaveLength(9)
    expect(spawned[8]).toContain(`exec 'fugaro' 'version'`)
    expect(spawned).not.toContain('version')
    // ...and the two directories are the two spellings, not one directory named
    // twice: the console starts `wsl.exe` in the host one and the CLI runs in
    // the distribution's.
    expect(wsl.cwd).toBe(HOST_DIR)
    expect(spawned[4]).toBe(LINUX_DIR)
  })

  it('holds the wrapper’s flags to `wsl.exe` and the CLI’s argv to `SPAWN_FLAGS`', () => {
    // The two halves are asserted against two different rules, and that is why
    // they are two fields. `-d` and `--cd` are `wsl.exe`'s; `--cd` is not a flag
    // this console may emit to the CLI, and neither is `--distribution`, so a
    // wrapper flag that leaked into the CLI's argv is refused by name.
    const wsl = wslPlanFor('cli.version')
    expect(() => assertArgvFlags('cli.version', wsl.argv)).not.toThrow()
    expect(() => assertArgvFlags('cli.version', [FUGARO_BINARY_NAME, 'version', '--cd', '/home/dimi'])).toThrow(
      /--cd, which is not a flag this console may spawn/,
    )
    expect(() =>
      assertArgvFlags('cli.version', [FUGARO_BINARY_NAME, 'version', '--distribution', 'Ubuntu']),
    ).toThrow(/--distribution/)
    // ...and the prefix is *not* an argv the CLI's assertion is ever asked
    // about, which is the whole reason it is a separate field: handed to this
    // same assertion it would be refused, because `--cd` is not a flag this
    // console may emit to the CLI. A design that put the wrapper in `argv` would
    // therefore have to widen `SPAWN_FLAGS` with `wsl.exe`'s own flags.
    expect(() => assertArgvFlags('cli.version', [...wsl.prefix])).toThrow(/--cd/)
  })

  it('starts `command` with the wrapper’s words, and reports `command` and not `argv[0]`', async () => {
    const spawner = recordingSpawner()
    const plan = wslPlanFor('cli.version')
    void runToCompletion(plan, { spawner }).catch(() => undefined) // a fake child never closes: no late rejection
    expect(spawner.calls).toHaveLength(1)
    const call = spawner.calls[0]
    // The reported program is the plan's `command`. Reading `argv[0]` again --
    // the mutation this case exists for -- would report `fugaro`, a file that
    // does not exist on the machine the console is running on.
    expect(call?.command).toBe(WSL)
    expect(call?.command).not.toBe(plan.argv[0])
    // The words handed over are the wrapper's: `wsl.exe`'s own flags, then the
    // script -- with the CLI's argv inside it, quoted, and not one word of it in
    // a slot of its own, which would start the CLI a second time as `sh`'s own
    // positional words.
    expect(call?.args.slice(0, 7)).toEqual([...WSL_WORDS])
    expect(call?.args).toHaveLength(8)
    expect(call?.args[7]).toContain(`exec 'fugaro' 'version'`)
    expect(call?.options.shell).toBe(false)
    expect(call?.options.cwd).toBe(HOST_DIR)
  })

  it('records the whole command line in the spawn log, wrapper and all', async () => {
    const spawner = recordingSpawner()
    const seen: { argv: readonly string[] }[] = []
    const log: SpawnLogWriter = {
      enabled: true,
      path: '/tmp/unused.jsonl',
      records: 0,
      error: null,
      record: (spawn) => {
        seen.push({ argv: spawn.argv })
      },
      close: () => undefined,
    }
    const plan = wslPlanFor('cli.version')
    void runToCompletion(plan, { spawner, log }).catch(() => undefined) // a fake child never closes: no late rejection
    expect(seen).toHaveLength(1)
    // The line the operator reads back is the whole command line: the program
    // that ran, the wrapper's words, and the script carrying the CLI's argv.
    // Recording `plan.argv` instead -- the mutation this case exists for --
    // would log `fugaro`, a name that resolves inside a distribution and
    // nowhere on the machine the log was written on.
    expect(seen[0]?.argv[0]).toBe(WSL)
    expect(seen[0]?.argv).not.toEqual([...plan.argv])
    expect(seen[0]?.argv.slice(0, 8)).toEqual([WSL, ...WSL_WORDS])
    expect(seen[0]?.argv[8]).toContain(`exec 'fugaro' 'version'`)
  })

  it('supervises a stream through the same wrapper', () => {
    const spawner = recordingSpawner()
    const sidecar = startSidecar(wslPlanFor('live.watch'), {
      onFrame: () => undefined,
      onNotice: () => undefined,
      onRestart: () => undefined,
      onEnded: () => undefined,
    }, { spawner })
    expect(spawner.calls).toHaveLength(1)
    expect(spawner.calls[0]?.command).toBe(WSL)
    expect(spawner.calls[0]?.args.slice(0, 7)).toEqual([...WSL_WORDS])
    expect(spawner.calls[0]?.args[7]).toContain(`exec 'fugaro' 'watch' '--json'`)
    void sidecar.stop()
  })
})

describe('the real spawner', () => {
  const spawned = (
    stdio: readonly ['ignore' | 'pipe', 'ignore' | 'pipe', 'ignore' | 'pipe'],
  ) =>
    nodeSpawner('/bin/sh', ['-c', 'exit 0'], {
      cwd: process.cwd(),
      env: {},
      shell: false,
      stdio,
    })

  const closed = (child: SpawnedChildLike): Promise<void> =>
    new Promise((resolve) => {
      child.on('close', () => resolve())
    })

  itHostRoute('gives the child the descriptors its caller asked for', async () => {
    // T-F4: the one child whose output is nobody's is the stop sent **inside**
    // a distribution, and it asks for `'ignore'` on all three, because a pipe
    // nobody drains is a child that blocks on write. `nodeSpawner` used to
    // hardcode `['ignore', 'pipe', 'pipe']`, so that request was a comment: the
    // stop's own stdout and stderr were pipes the console never read.
    const quiet = spawned(['ignore', 'ignore', 'ignore'])
    expect(quiet.stdout).toBeNull()
    expect(quiet.stderr).toBeNull()
    await closed(quiet)

    // ...and the other direction, so that "honour `stdio`" is not satisfied by
    // ignoring it: every read in this module hands `'pipe'` and reads it.
    const read = spawned(['ignore', 'pipe', 'pipe'])
    expect(read.stdout).not.toBeNull()
    expect(read.stderr).not.toBeNull()
    await closed(read)

    // ...and the one request that asks for stdin, which is the launch's: V2.5.1a
    // widened that single slot so the task text can be written to the child
    // rather than spelled onto the command line (rule 11), and the spawner has
    // to hand back a writable stream when it is asked for one -- a `'pipe'`
    // that came back `null` would be a launch with nowhere to put its task.
    const fed = spawned(['pipe', 'pipe', 'pipe'])
    expect(fed.stdin).not.toBeNull()
    await closed(fed)
  })
})

describe('the wrapper’s own words', () => {
  // T-E3 of docs/console-windows/implementation-plan.md, finding F22: the guard
  // the CLI's argv is held to is extended to the prefix. Part C put words on a
  // command line that do not come from the CLI's own table -- a distribution's
  // name arrives from `wsl.exe --list --quiet` or from the store -- so the
  // prefix has a guard of its own rather than the CLI's, and the two flag sets
  // are disjoint by design (T-C1: that is why `prefix` and `argv` are two
  // fields).
  //
  // **What the two values are held to is the *same* rule** -- no control
  // character, not empty, not absurd, no leading `-` -- and not a narrower
  // alphabet *at this layer*: with an array argv and `shell: false` a space in
  // one element is a character and not a second word. This is the argv's last
  // line only. The rule a distribution must meet to be driven is Part D's
  // narrower `isDistroName` (`DISTRO_NAME_PATTERN`), which `planFor` and the
  // resolver apply first, because the WSL route runs the CLI through the
  // distribution's own shell: a distribution called `My Linux` is refused on
  // the route (fail closed), and the cases below and in the resolution block
  // hold both layers.
  const words = (list: readonly string[]): readonly string[] => Object.freeze([...list])
  const inside = (directory: string): readonly string[] => words(['-d', 'Ubuntu', '--cd', directory, '-e'])

  it('admits exactly the two shapes `wslWrapper` builds, and nothing else', () => {
    expect(() => assertWslPrefix(words(['-d', 'Ubuntu', '-e']))).not.toThrow()
    expect(() => assertWslPrefix(words(['-d', 'Ubuntu-22.04', '--cd', '/home/dimi/src', '-e']))).not.toThrow()
    // Whitespace in either value, admitted *by this guard*: neither becomes two
    // words with an array argv. (The route refuses such a distribution name
    // before the prefix is built -- Part D's rule, asserted below.)
    expect(() => assertWslPrefix(inside('/home/Ann Lee/src/fugaro'))).not.toThrow()
    expect(() => assertWslPrefix(words(['-d', 'My Linux', '--cd', '/home/Ann Lee/src', '-e']))).not.toThrow()
    for (const list of [
      [], // no `-d` at all
      ['-d', 'Ubuntu'], // no `-e`
      ['-d', 'Ubuntu', '--cd', '/home/dimi'], // `--cd` with no `-e`
      ['-d', 'Ubuntu', '--'], // `--`: the distribution's login shell would re-read the words (T-F4)
      ['-d', 'Ubuntu', '--cd', '/home/dimi', '--'],
      ['--cd', '/home/dimi', '-d', 'Ubuntu', '-e'], // the words reordered
      ['-d', 'Ubuntu', '--cd', '/home/dimi', '-e', 'extra'], // one word too many
      ['-d', 'Ubuntu', '--distribution', 'Debian', '-e'], // a flag `wsl.exe` has and this console never emits
    ]) {
      expect(() => assertWslPrefix(words(list))).toThrow()
    }
  })

  it('refuses a distribution name that could be read as a flag, and admits one that merely has a space', () => {
    // What `isSafeDistroName` is for, in both directions. `-` has to be admitted
    // -- a real distribution is called `Ubuntu-22.04` -- so `-d --help`, `-d -d`
    // and `-d --` are words whose *content* is legal and whose *position* makes
    // them a flag; the leading-hyphen rule is what refuses them, and that is the
    // whole of the argument confusion with `shell: false` (no shell re-parses a
    // word, and an array element is never split).
    for (const name of ['-d', '--', '--help', '-sneaky', '', 'Ubuntu\t22.04', 'ubuntu\n', `a${'\u0007'}b`]) {
      expect(isSafeDistroName(name), name).toBe(false)
      expect(() => assertWslPrefix(words(['-d', name, '-e']))).toThrow(/distribution name/)
    }
    // Whitespace, quotes and `;` are not argument confusion with an array argv,
    // so the argv guard admits them. The *route* does not: Part D's
    // `isDistroName` is the rule a distribution must meet to be driven, because
    // the WSL route runs the CLI through the distribution's shell, and it
    // refuses every one of the last four (fail closed, a known limit).
    for (const name of ['Ubuntu', 'Ubuntu-22.04', 'kali-linux', 'My Linux', 'Ubuntu 22.04', "dimi's distro", 'Ubuntu;x']) {
      expect(isSafeDistroName(name), name).toBe(true)
      expect(() => assertWslPrefix(words(['-d', name, '-e'])), name).not.toThrow()
    }
    for (const name of ['Ubuntu', 'Ubuntu-22.04', 'kali-linux', 'kali.rolling', 'Ubuntu_2']) {
      expect(isDistroName(name), name).toBe(true)
    }
    for (const name of ['My Linux', 'Ubuntu 22.04', "dimi's distro", 'Ubuntu;x', '-sneaky', '', 'a'.repeat(201)]) {
      expect(isDistroName(name), name).toBe(false)
    }
    // The length bound is the one the store's own values carry.
    expect(isSafeDistroName('a'.repeat(257))).toBe(false)
    expect(isSafeDistroName(`a${'b'.repeat(255)}`)).toBe(true)
  })

  it('keeps the wrapper’s flags and the CLI’s flags apart', () => {
    // Disjointness is what makes the two fields mean anything: a word in both
    // would be a wrapper word that also looks like a CLI flag, and the two
    // halves of the command line would be indistinguishable.
    expect(WSL_PREFIX_FLAGS.filter((flag) => SPAWN_FLAGS.includes(flag))).toEqual([])
    expect([...WSL_PREFIX_FLAGS]).toEqual(['-d', '--cd', '-e'])
    // ...and a wrapper word that *is* one of the CLI's own flags is refused
    // rather than passed through. This is the mutation the case exists for:
    // widening the guard with `wsl.exe`'s flags -- the alternative a design that
    // kept the wrapper in `argv` would have had to choose.
    expect(() => assertWslPrefix(words(['-d', 'Ubuntu', '--cd', '/home/dimi', '-e', '--json']))).toThrow(
      /flag this console emits to the CLI/,
    )
  })

  it('refuses a directory only for the reasons a path is refused', () => {
    // The exemption is from the *name* alphabet, not from every rule: what is
    // still refused is a control character, an empty string, an absurd length
    // and a leading `-` -- `isSafeInstallationValue`, the rule the project name,
    // the config path and the checkout already satisfy.
    expect(() => assertWslPrefix(inside('/home/dimi/src\n-rf'))).toThrow(/start the CLI in/)
    expect(() => assertWslPrefix(inside('-rf /home/dimi'))).toThrow(/start the CLI in/)
    expect(() => assertWslPrefix(inside(''))).toThrow(/start the CLI in/)
    expect(() => assertWslPrefix(inside(`/home/${'a'.repeat(4100)}/src`))).toThrow(/start the CLI in/)
    expect(() => assertWslPrefix(inside(`/home/${'a'.repeat(1000)}/src`))).not.toThrow()
  })

  it('spells its own flags and the two separators exactly, and never an approximation', () => {
    // What is checked here is that the words *this module* chooses are exactly
    // its own table -- so a prefix that grew a flag, or spelled `--cd` as
    // `--cd=`, fails here. The directory is a `wsl.exe` argument, not a shell
    // word, so `/home/Ann Lee/src` is admitted and stays one word (asserted
    // through the fake in `hands wsl.exe a directory with spaces as one word`).
    // The distribution's name is held to Part D's rule (`isDistroName`) because
    // the route runs a shell in whatever it names: `My Linux` is refused with
    // the rule's sentence before any prefix exists (fail closed).
    const wsl = (distro: string) =>
      safeContext({
        binaryPath: '',
        wsl: { distro, directory: '/home/Ann Lee/src', executable: 'C:\\Windows\\System32\\wsl.exe' },
      })
    const plan = planFor('budget.show', {}, wsl('Ubuntu-22.04'))
    const prefix = [...plan.prefix]
    for (const word of prefix.filter((word) => word.startsWith('-'))) {
      expect([...WSL_PREFIX_FLAGS], word).toContain(word)
    }
    expect(prefix).toEqual(['-d', 'Ubuntu-22.04', '--cd', '/home/Ann Lee/src', '-e'])
    for (const distro of ['My Linux', "dimi's distro", 'Ubuntu;x']) {
      expect(() => planFor('budget.show', {}, wsl(distro)), distro).toThrow(
        `${JSON.stringify(distro)} is not a WSL distribution name: a distribution is 200 characters or fewer of letters, digits, dot, dash and underscore`,
      )
    }
  })

  it('checks the prefix on the way to `wsl.exe`, and not only when asked', () => {
    // The enforcement is inside `wslWrapper`, the only producer of a prefix, for
    // the same reason `assertArgvFlags` is inside `argvFor`: a check in the
    // callers is a check a later caller can forget. The distribution's name is a
    // string that came out of `wsl.exe` or out of the store, so this says the
    // line it has to cross is the one the wrapper builds.
    const wsl = { distro: '-sneaky', directory: '/home/dimi/src', executable: 'C:\\Windows\\System32\\wsl.exe' }
    expect(() => planFor('budget.show', {}, safeContext({ binaryPath: '', wsl }))).toThrow(/distribution name/)
    expect(() => planFor('budget.show', {}, safeContext({ binaryPath: '', wsl: { ...wsl, distro: 'Ubuntu' } }))).not.toThrow()
  })
})

describe('the child environment', () => {
  const fullAppEnv = {
    PATH: '/usr/local/bin:/usr/bin:/bin',
    HOME: '/Users/owner',
    TMPDIR: '/var/folders/xx',
    LANG: 'en_US.UTF-8',
    LC_ALL: 'en_US.UTF-8',
    XDG_CONFIG_HOME: '/Users/owner/.config',
    XDG_CACHE_HOME: '/Users/owner/.cache',
    XDG_DATA_HOME: '/Users/owner/.local/share',
    XDG_STATE_HOME: '/Users/owner/.local/state',
    XDG_RUNTIME_DIR: '/run/user/501',
    FUGARO_PROJECT: 'ambient-project',
    FUGARO_CONFIG: '/Users/owner/.config/fugaro/config.toml',
    GOOGLE_APPLICATION_CREDENTIALS: '/Users/owner/.config/gcloud/application_default_credentials.json',
    ANTHROPIC_API_KEY: 'sk-ant-not-a-real-key',
    AWS_SECRET_ACCESS_KEY: 'not-a-real-key',
    AWS_PROFILE: 'prod',
    GITHUB_TOKEN: 'not-a-real-token',
    SSH_AUTH_SOCK: '/tmp/agent.sock',
  }

  it('gives the child exactly CHILD_ENV_KEYS and nothing else', () => {
    const env = childEnvironment({
      target: { project: PROJECT },
      binaryPath: '/opt/homebrew/bin/fugaro',
      appEnv: fullAppEnv,
    })
    expect(Object.keys(env).sort()).toEqual([...CHILD_KEYS_WITHOUT_A_KEY].sort())
  })

  it('does not pass the app’s own credentials, profile or agent socket', () => {
    const env = childEnvironment({
      target: { project: PROJECT },
      binaryPath: '/opt/homebrew/bin/fugaro',
      appEnv: fullAppEnv,
    })
    for (const forbidden of [
      'GOOGLE_APPLICATION_CREDENTIALS',
      'ANTHROPIC_API_KEY',
      'AWS_SECRET_ACCESS_KEY',
      'AWS_PROFILE',
      'GITHUB_TOKEN',
      'SSH_AUTH_SOCK',
      'FUGARO_CONFIG',
    ]) {
      expect(env[forbidden], forbidden).toBeUndefined()
    }
    // ...and FUGARO_PROJECT is the chosen installation's, not the ambient one:
    // the ambient value is the string the app's own environment carried.
    expect(env['FUGARO_PROJECT']).toBe(PROJECT)
    expect(env['FUGARO_PROJECT']).not.toBe('ambient-project')
  })

  it('is frozen and prototypeless, so nothing can add a variable later', () => {
    const env = childEnvironment({ target: { project: PROJECT }, binaryPath: '/usr/bin/fugaro', appEnv: {} })
    expect(Object.isFrozen(env)).toBe(true)
    expect(Object.getPrototypeOf(env)).toBeNull()
  })

  it('builds the child’s PATH from the binary’s directory and every well-known prefix', () => {
    const env = childEnvironment({
      target: { project: PROJECT },
      binaryPath: '/opt/fugaro/bin/fugaro',
      appEnv: fullAppEnv,
      platform: 'darwin',
    })
    const entries = (env['PATH'] ?? '').split(':')
    expect(entries).toEqual(['/opt/fugaro/bin', ...locationsFor('darwin').childPathPrefixes])
    expect(entries.length).toBeGreaterThan(1)
    expect(entries[0]).toBe('/opt/fugaro/bin')
    for (const prefix of ['/usr/local/bin', '/usr/bin', '/bin', '/usr/sbin', '/sbin']) {
      expect(entries, prefix).toContain(prefix)
    }
  })

  it('builds the child’s PATH from the platform’s own prefixes, and only those', () => {
    // The other half of rule 5's fixed environment: the child's `PATH` is the
    // resolved binary's own directory followed by this platform's tool
    // directories. On Linux the macOS Homebrew prefix is not in it -- a
    // directory that does not exist on the machine the app is running on is not
    // a place to send a child looking for `terraform`.
    const env = childEnvironment({
      target: { project: PROJECT },
      binaryPath: '/usr/bin/fugaro',
      appEnv: { PATH: '/opt/hostile/bin:/tmp/whatever' },
      platform: 'linux',
    })
    const entries = (env['PATH'] ?? '').split(':')
    expect(entries).toEqual([
      '/usr/bin',
      '/usr/local/bin',
      '/bin',
      '/usr/sbin',
      '/sbin',
      '/home/linuxbrew/.linuxbrew/bin',
    ])
    expect(entries).not.toContain('/opt/homebrew/bin')
    expect(env['PATH']).not.toContain('/opt/hostile')
    expect(env['PATH']).not.toContain('/tmp/whatever')
    // and on macOS the same call gives the design's list, so the two are one
    // choice made in one place rather than two lists that must agree
    const mac = childEnvironment({
      target: { project: PROJECT },
      binaryPath: '/usr/bin/fugaro',
      appEnv: {},
      platform: 'darwin',
    })
    expect((mac['PATH'] ?? '').split(':')).toContain('/opt/homebrew/bin')
  })

  it('never lets the app’s own PATH reach the child', () => {
    const env = childEnvironment({
      target: { project: PROJECT },
      binaryPath: '/usr/bin/fugaro',
      appEnv: { PATH: '/opt/hostile/bin:/tmp/whatever' },
    })
    expect(env['PATH']).not.toContain('/opt/hostile')
    expect(env['PATH']).not.toContain('/tmp/whatever')
    // `/usr/bin` is both the binary's directory and a well-known prefix, and it
    // appears once: a duplicated entry is a `PATH` that says nothing extra.
    expect(childPath('/usr/bin/fugaro', 'darwin')).toBe(
      ['/usr/bin', '/opt/homebrew/bin', '/usr/local/bin', '/bin', '/usr/sbin', '/sbin'].join(':'),
    )
    // The same deduplication on Linux, where the macOS tool prefix is not in the
    // list at all.
    expect(childPath('/usr/bin/fugaro', 'linux')).toBe(
      ['/usr/bin', '/usr/local/bin', '/bin', '/usr/sbin', '/sbin', '/home/linuxbrew/.linuxbrew/bin'].join(':'),
    )
  })

  it('puts no `.` on the child’s PATH when the binary is named bare', () => {
    // The WSL route's case (T-C5): there the CLI is the bare name `fugaro`,
    // resolved by the distribution's own `PATH`, so the console has no directory
    // of its own to put in front of the tool list. `dirname('fugaro')` is `.`,
    // and a `.` entry in a `PATH` means *the child's own working directory* --
    // which for a child started in the operator's checkout is the operator's
    // checkout. Dropping it is the whole of the fix, and the tool list is
    // otherwise intact.
    expect(childPath(FUGARO_BINARY_NAME, 'linux')).toBe(
      ['/usr/local/bin', '/usr/bin', '/bin', '/usr/sbin', '/sbin', '/home/linuxbrew/.linuxbrew/bin'].join(':'),
    )
    expect(childPath(FUGARO_BINARY_NAME, 'win32')).toBe(childPath(FUGARO_BINARY_NAME, 'linux'))
    expect(childPath(FUGARO_BINARY_NAME, 'linux').split(':')).not.toContain('.')
    expect(childPath(FUGARO_BINARY_NAME, 'linux').split(':')).not.toContain('')
  })

  it('keeps HOME, TMPDIR, LANG and LC_ALL: the operator’s own tools, as their shell has them', () => {
    const env = childEnvironment({ target: { project: PROJECT }, binaryPath: '/usr/bin/fugaro', appEnv: fullAppEnv })
    expect(env['HOME']).toBe('/Users/owner')
    expect(env['TMPDIR']).toBe('/var/folders/xx')
    expect(env['LANG']).toBe('en_US.UTF-8')
    expect(env['LC_ALL']).toBe('en_US.UTF-8')
  })

  it('omits a variable the app’s environment does not have, rather than inventing one', () => {
    const env = childEnvironment({ target: { project: PROJECT }, binaryPath: '/usr/bin/fugaro', appEnv: { HOME: '/Users/owner' } })
    expect(Object.keys(env).sort()).toEqual(['FUGARO_PROJECT', 'HOME', 'PATH'])
  })

  it('states `WSLENV` empty on the WSL leg, and never carries the key on the host', () => {
    // T-E2 of docs/console-windows/implementation-plan.md, F20 and decision
    // D5(a). `wsl.exe` shares a Windows variable with the distribution only when
    // its name is listed in `WSLENV`, so the console states the list **empty**
    // rather than leaving the variable out and trusting a default (U4): "no
    // Windows variable is shared with the distribution" is then a sentence this
    // console wrote.
    //
    // The mutations this case catches: drop the key, and both assertions here
    // fail; write `'PATH'` (or anything else) into it, and the value assertion
    // fails -- which is the mutation that matters, because a shared `PATH` is a
    // Windows path in a Linux child.
    const wsl = childEnvironment({
      target: { project: PROJECT },
      binaryPath: FUGARO_BINARY_NAME,
      appEnv: fullAppEnv,
      platform: 'win32',
      wsl: true,
    })
    expect(wsl[WSLENV_KEY]).toBe('')
    expect(Object.keys(wsl).sort()).toEqual([...CHILD_KEYS_WITHOUT_A_KEY, WSLENV_KEY].sort())

    // The host route does not carry the key at all: there is no `wsl.exe` between
    // the console and the CLI, so there is no share list to state.
    const host = childEnvironment({
      target: { project: PROJECT },
      binaryPath: '/opt/homebrew/bin/fugaro',
      appEnv: fullAppEnv,
    })
    expect(Object.keys(host)).not.toContain(WSLENV_KEY)
    expect(host[WSLENV_KEY]).toBeUndefined()

    // **The host's own `WSLENV` is not read.** A value the operator set for their
    // own `wsl` sessions -- `PATH` shared, or a variable of their own -- is not
    // this console's share list, and forwarding it would hand the distribution
    // whatever the operator had arranged elsewhere. The key is written, never
    // copied.
    const hostile = childEnvironment({
      target: { project: PROJECT },
      binaryPath: FUGARO_BINARY_NAME,
      appEnv: { ...fullAppEnv, WSLENV: 'PATH/l:FOO/u' },
      platform: 'win32',
      wsl: true,
    })
    expect(hostile[WSLENV_KEY]).toBe('')

    // And it is the *route* that states it, not the platform: the win32 row is
    // what a `wsl.exe` **query** uses too (`src/main/wsl.ts`), and a query starts
    // no distribution process to state a share list to.
    const query = childEnvironment({
      target: { project: PROJECT },
      binaryPath: FUGARO_BINARY_NAME,
      appEnv: fullAppEnv,
      platform: 'win32',
    })
    expect(Object.keys(query)).not.toContain(WSLENV_KEY)
  })

  it('is the one route a licence key does not travel on', () => {
    // S2.7's hand-off is the store's key in the child's environment, and the WSL
    // route is the one place it stops: the share list above is empty, so a key
    // written into `wsl.exe`'s environment would reach no process at all -- a
    // credential handed over for no reader. The CLI inside the distribution
    // reads its own key file instead (S2.3, `fugaro licence install`). This is
    // asserted through `planFor` rather than through `childEnvironment`, because
    // it is the route's plan that leaves the key out (`src/main/spawn.ts`).
    const WSL_ROUTE = { distro: 'Ubuntu', directory: '/home/dimi/src' }
    const KEY = 'the key the store holds'
    const context = { ...safeContext({ project: PROJECT, wsl: WSL_ROUTE }), licenceKey: KEY }
    const plan = planFor('budget.show', {}, context)
    expect(plan.env[LICENCE_KEY_VAR]).toBeUndefined()
    // The same context on the host route does hand it over, so this case is
    // about the route and not about a key the planning dropped everywhere.
    const hostContext = { ...safeContext({ project: PROJECT }), licenceKey: KEY }
    const host = planFor('budget.show', {}, hostContext)
    expect(host.env[LICENCE_KEY_VAR]).toBe(KEY)
  })

  itHostRoute('hands a key to no source child while no release takes it back out', async () => {
    // The gate at the call site that spawns every operation but the launch:
    // `CliSource`'s `#plan` asks `licenceKeySupported` of the resolved binary's
    // own version line **before** it reads the store, and the floor is unset
    // until a release removes the variable from its own environment. The key
    // below is one the store would hand over, and the child is the stub, whose
    // report is its own account of the environment it was given.
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const source = await CliSource.create({
      target: { project: PROJECT },
      configuredBinaryPath: stub.binary,
      appEnv: {},
      licenceKey: () => 'the key the store would hand over',
    })
    await source.environmentReport({})
    const report = stub.reports().at(-1)
    expect(report?.envKeys).not.toContain(LICENCE_KEY_VAR)
    expect(report?.env[LICENCE_KEY_VAR]).toBeUndefined()
  })

  it('keeps the keyring and the CLI floor that takes the key back moving together', () => {
    // The coupling the gate exists for, held as a test rather than as an
    // assertion in the code: a console that can **keep** a key
    // (`PRODUCTION_KEYRING` with a key in it -- the owner's published one is in
    // `ee/licence/keys/production.pub` since S2.9, and the entry waits for this
    // floor) while no CLI can take it back (`LICENCE_KEY_CLI_FLOOR` unset) is a
    // console that hands a credential to a CLI which passes it on to every
    // program it starts. Nothing is in that state today, and this case is what
    // makes filling the keyring without naming the floor a red test rather than
    // a shipped leak.
    const canKeepAKey = Object.keys(PRODUCTION_KEYRING).length > 0
    expect(
      canKeepAKey && LICENCE_KEY_CLI_FLOOR === null,
      'the keyring can keep a key and no CLI floor takes it back out',
    ).toBe(false)
    // And while the floor is unset, no version at all may be handed one.
    if (LICENCE_KEY_CLI_FLOOR === null) {
      expect(licenceKeySupported('99.99.99')).toBe(false)
    }
  })

  itHostRoute('reaches the child as its real environment, not just as a plan', async () => {
    // The end-to-end half: the stub reports the keys of its own process.env, so
    // a merge with process.env anywhere in the console would show up here.
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const source = await CliSource.create({
      target: { project: PROJECT },
      configuredBinaryPath: stub.binary,
      appEnv: { ...fullAppEnv, PATH: '/opt/hostile/bin' },
    })
    await source.environmentReport({})
    const report = stub.reports().at(-1)
    // The stub is exec'd directly (no shell in between, see `stub.ts`), so the
    // child sees exactly the fixed set -- plus, on macOS alone, the one key the
    // operating system itself adds to every process it starts. It is named
    // rather than waved through: any other addition still fails this test.
    const platformKeys = process.platform === 'darwin' ? ['__CF_USER_TEXT_ENCODING'] : []
    expect(report?.envKeys.filter((key) => !platformKeys.includes(key))).toEqual([...CHILD_KEYS_WITHOUT_A_KEY].sort())
    expect(report?.env['FUGARO_CONFIG']).toBeUndefined()
    expect(report?.env['GOOGLE_APPLICATION_CREDENTIALS']).toBeUndefined()
    expect(report?.env['ANTHROPIC_API_KEY']).toBeUndefined()
    expect(report?.project).toBe(PROJECT)
    expect(report?.path).toBe(childPath(stub.binary, process.platform))
    expect(report?.path.startsWith(dirname(stub.binary))).toBe(true)
  })
})

describe('the child’s working directory', () => {
  itHostRoute('spawns from the installation’s checkout when it has one', async () => {
    const directory = freshDirectory()
    const checkout = freshDirectory('fugaro-checkout-')
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const source = await CliSource.create({
      target: { project: PROJECT },
      configuredBinaryPath: stub.binary,
      checkout,
      appEnv: {},
    })
    await source.environmentReport({})
    expect(stub.reports().at(-1)?.cwd).toBe(checkout)
  })

  itHostRoute('spawns from a private directory the app owns when there is no checkout, and never /', async () => {
    ownTemporaryDirectory()
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const source = await CliSource.create({
      target: { project: PROJECT },
      configuredBinaryPath: stub.binary,
      appEnv: {},
    })
    await source.environmentReport({})
    const cwd = stub.reports().at(-1)?.cwd ?? ''
    expect(cwd).not.toBe('/')
    expect(cwd.startsWith(realpathSync(tmpdir()))).toBe(true)
    expect(statSync(cwd).isDirectory()).toBe(true)
    expect(statSync(cwd).mode & 0o777).toBe(reportedMode(0o700))
  })

  itHostRoute('passes `doctor --dir <that directory>` and never `--strict`', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    await source.environmentReport({})
    const argv = stub.reports().at(-1)?.argv ?? []
    expect(argv.slice(0, 2)).toEqual(['doctor', '--json'])
    expect(argv).toContain('--dir')
    expect(argv[argv.indexOf('--dir') + 1]).toBe(stub.reports().at(-1)?.cwd)
    expect(argv).not.toContain('--strict')
  })

  it('gives every plan a cwd, so no spawn can inherit the app’s own', () => {
    for (const row of SPAWN_COMMANDS) {
      const plan = planFor(row.operation, {}, contextFor(row.operation))
      expect(plan.cwd, row.operation).not.toBe('')
      expect(plan.cwd, row.operation).not.toBe('/')
    }
  })

  it('creates the private directory with owner-only mode and reuses it', () => {
    ownTemporaryDirectory()
    expect(privateWorkingDirectory()).toBe(privateWorkingDirectory())
    expect(statSync(privateWorkingDirectory()).mode & 0o777).toBe(reportedMode(0o700))
  })
})

describe('the private working directory', () => {
  const uid = typeof process.getuid === 'function' ? process.getuid() : null
  const name = PRIVATE_DIR_LEAF
  itHostRoute('puts the uid in the base directory, so a second user never shares it', () => {
    // The defect this test exists for: the base was `join(tmpdir(),
    // 'fugaro-console')` for every user on the machine, created 0700 by whoever
    // ran first. Every other user then found a directory owned by someone else
    // at that name and `assertSafeParent` refused -- correctly, and unfixably
    // from their side -- so the console could not spawn at all for them, and the
    // uid-named leaf below it was never reached. A shared `/tmp` is the case.
    //
    // The temporary directory is one this test owns (TMPDIR points at a mkdtemp
    // directory, removed afterwards), so nothing depends on /tmp/fugaro-console
    // existing on the machine -- it does not on a fresh CI runner -- and the
    // test never creates it there either.
    const owned = ownTemporaryDirectory()
    const path = privateWorkingDirectory()
    const expected = join(owned, uid === null ? PRIVATE_DIR_NAME : `${PRIVATE_DIR_NAME}-${uid}`)
    expect(dirname(path)).toBe(expected)
    expect(basename(path)).toBe(PRIVATE_DIR_LEAF)
    // And the shared name is not what this user runs from: the first line of the
    // defect was that everybody's base was the same path. A string comparison,
    // so it needs no path to exist.
    if (uid !== null) expect(dirname(path)).not.toBe(join(owned, PRIVATE_DIR_NAME))
  })

  it('refuses a symbolic link where the directory should be, even to a directory it would accept', () => {
    // mkdirSync({ recursive: true }) succeeds silently on an existing path and
    // statSync follows the link, so a link planted at this name used to be
    // where every child ran.
    const base = freshDirectory()
    const elsewhere = freshDirectory()
    chmodSync(elsewhere, 0o700)
    symlinkSync(elsewhere, join(base, name))
    expect(() => privateWorkingDirectory({ base })).toThrow(/symbolic link/)
  })

  it('refuses a file where the directory should be', () => {
    const base = freshDirectory()
    writeFileSync(join(base, name), '')
    expect(() => privateWorkingDirectory({ base })).toThrow(/not a directory/)
  })

  it.skipIf(uid === null)('refuses a directory another user owns', () => {
    // The directory is created by this process, so asking for it as another uid
    // is the one way a test can present a directory whose owner is not the
    // expected one without root.
    const base = freshDirectory()
    expect(() => privateWorkingDirectory({ base, uid: (uid ?? 0) + 1 })).toThrow(/owned by uid/)
  })

  it('takes an existing directory of its own back to 0700, and refuses a base that is a link', () => {
    const base = freshDirectory()
    mkdirSync(join(base, name), { mode: 0o755 })
    chmodSync(join(base, name), 0o755)
    const path = privateWorkingDirectory({ base })
    expect(lstatSync(path).mode & 0o777).toBe(reportedMode(0o700))
    const linked = join(freshDirectory(), 'linked-base')
    symlinkSync(base, linked)
    expect(() => privateWorkingDirectory({ base: linked })).toThrow(/symbolic link/)
  })

  it('returns the canonical path, so --dir and the child’s own cwd agree', () => {
    const base = freshDirectory()
    const path = privateWorkingDirectory({ base })
    expect(realpathSync(path)).toBe(path)
  })

  itHostRoute('creates a directory on Windows that makes no mode claim at all (F12, T-D4)', () => {
    // F12: the POSIX guarantees are POSIX-only, and the defect is stating them
    // anyway. NTFS reports two modes and neither is a POSIX one; `chmodSync` is
    // a no-op there and `process.getuid` does not exist, so a `0700` description
    // -- or an ACL -- would be a promise the filesystem does not keep. What the
    // Windows branch promises is what it can: a directory, empty, at the same
    // name every time, refusing a link or a file someone else planted there.
    //
    // The name is the red step: the Windows branch asks the process for **no
    // uid**, so the base is the shared `fugaro-console` and not
    // `fugaro-console-<uid>`. A branch that kept the POSIX name would fail here
    // on this machine, where `process.getuid` exists and would answer.
    const owned = ownTemporaryDirectory()
    const path = privateWorkingDirectory({ platform: 'win32' })
    expect(dirname(path)).toBe(join(owned, PRIVATE_DIR_NAME))
    expect(basename(path)).toBe(PRIVATE_DIR_LEAF)
    expect(statSync(path).isDirectory()).toBe(true)
    expect(readdirSync(path)).toEqual([])
    expect(privateWorkingDirectory({ platform: 'win32' })).toBe(path)
    // ...and a caller that passes a uid anyway does not get one: there is no
    // such thing to carry here, so `platform` decides and the uid is ignored.
    expect(privateWorkingDirectory({ platform: 'win32', uid: 4242 })).toBe(path)
  })

  it('still refuses a file or a link planted at the Windows name (F12, T-D4)', () => {
    const base = freshDirectory()
    writeFileSync(join(base, PRIVATE_DIR_LEAF), '')
    // A file at the name is not a directory this console will spawn from, on
    // Windows exactly as on POSIX: this is the check the Windows branch keeps.
    expect(() => privateWorkingDirectory({ base, platform: 'win32' })).toThrow(/not a directory/)
  })
})

describe('binary resolution', () => {
  it('is the design’s order on macOS, and the order is the rule', () => {
    // Design section 3.4 rule 4, verbatim, home directory last because it is the
    // one entry that is not a constant. The design is a macOS document (it
    // records the cask and the Developer ID as D4 and Check 59a); the Linux list
    // below is the owner's ruling of 2026-10-20.
    expect([...locationsFor('darwin').binaryPrefixes]).toEqual([
      '/opt/homebrew/bin',
      '/usr/local/bin',
      '~/.local/bin',
      '/usr/bin',
    ])
  })

  it('is the owner’s list on Linux, front to back, with no entry from the app’s PATH', () => {
    // The brief's order for Linux, verbatim: `/usr/local/bin`, `/usr/bin`,
    // `~/.local/bin`, `/home/linuxbrew/.linuxbrew/bin`, `~/.linuxbrew/bin`.
    // `/opt/homebrew/bin` is the macOS Homebrew prefix and is not on Linux --
    // it is not that Linuxbrew lives somewhere else, it is that a directory
    // that does not exist must not be a place this app looks for a binary.
    expect([...locationsFor('linux').binaryPrefixes]).toEqual([
      '/usr/local/bin',
      '/usr/bin',
      '~/.local/bin',
      '/home/linuxbrew/.linuxbrew/bin',
      '~/.linuxbrew/bin',
    ])
    // "Never the inherited PATH": every entry of the well-known list is an
    // absolute path or the one `~` form, and none of them is read out of the
    // app's environment, and there is no `PATH` step after this list -- see the
    // tests below, which are the same rule from the other side.
    for (const platform of ['darwin', 'linux']) {
      for (const prefix of locationsFor(platform).binaryPrefixes) {
        expect(prefix, `${platform}: ${prefix}`).toMatch(/^(?:~\/|\/)/)
      }
    }
    // and the two lists differ, so "chosen per platform" is a fact rather than a
    // shared constant with two names
    expect(locationsFor('linux').binaryPrefixes).not.toEqual(locationsFor('darwin').binaryPrefixes)
  })

  it('is chosen in one place, by process.platform, and only there', () => {
    // The brief's rule: the per-platform choice lives in ONE place. This is that
    // place -- the table below is the whole of the per-platform data, and every
    // reader goes through `locationsFor`.
    expect(Object.keys(PLATFORM_LOCATIONS).toSorted()).toEqual(['darwin', 'linux', 'win32'])
    expect(locationsFor('darwin')).toBe(DARWIN_LOCATIONS)
    expect(locationsFor('linux')).toBe(LINUX_LOCATIONS)
    expect(locationsFor('win32')).toBe(WIN32_LOCATIONS)
    expect(locationsFor()).toBe(PLATFORM_LOCATIONS[process.platform])
    // Every row is frozen and total: every platform has both a resolution
    // order and a child `PATH`, and neither can be extended afterwards. The
    // win32 row's `binaryPrefixes` is empty on purpose -- see the next test --
    // so the "more than nothing" half is asked of the two host rows.
    for (const platform of ['darwin', 'linux']) {
      const locations = locationsFor(platform)
      expect(Object.isFrozen(locations)).toBe(true)
      expect(Object.isFrozen(locations.binaryPrefixes)).toBe(true)
      expect(Object.isFrozen(locations.childPathPrefixes)).toBe(true)
      expect(locations.binaryPrefixes.length).toBeGreaterThan(0)
      expect(locations.childPathPrefixes.length).toBeGreaterThan(0)
      expect(locations.childPathPrefixes).toContain('/usr/bin')
      // A `PATH` entry is not a place a `~` can appear: the child receives a
      // literal string, and nothing expands a tilde in it.
      for (const prefix of locations.childPathPrefixes) {
        expect(prefix, `${platform} child PATH: ${prefix}`).toMatch(/^\//)
      }
    }
  })

  it('refuses a platform nobody decided, rather than answering with Linux’s directories', () => {
    // F5's other half, and the half that used to be a fallback. A platform with
    // no row answered with the POSIX list. That was survivable while the app
    // shipped only for darwin and Linux: the branch was reached by a developer
    // running the sources somewhere the app has never been packaged, and the
    // POSIX layout was the nearest thing to a right answer.
    //
    // It is not survivable now that `win32` is a route the app actually takes.
    // A Windows child handed a Linux `PATH` cannot resolve anything on it, and
    // `/usr/local/bin` on Windows is a *relative* path under the current drive
    // -- so the same silent answer would have the console looking for a binary
    // in a directory that means something different on the machine it is
    // running on. A platform with no row is a platform nobody has decided, and
    // the honest answer is to say so rather than to guess at where to execute a
    // program.
    expect(() => locationsFor('freebsd')).toThrow(/freebsd/)
    expect(() => locationsFor('sunos')).toThrow(/sunos/)
    expect(() => locationsFor('aix')).toThrow(/aix/)
    expect(() => locationsFor('')).toThrow(/platform/)
    // And with no argument at all. `locationsFor()` means "this machine's
    // platform", so a machine running a platform nobody decided is refused by
    // the same lookup rather than answered with Linux's directories -- which is
    // the case the old fallback was written for, and the case it got wrong.
    // `process.platform` is the only place that value comes from and it is
    // configurable, so the test states it and puts it back.
    const machine = process.platform
    Object.defineProperty(process, 'platform', { value: 'freebsd', configurable: true })
    try {
      expect(() => locationsFor()).toThrow(/freebsd/)
      expect(() => locationsFor(undefined)).toThrow(/freebsd/)
    } finally {
      Object.defineProperty(process, 'platform', { value: machine, configurable: true })
    }
    // and the three rows that were decided still answer, `win32` included: the
    // refusal is about the platforms *nobody* decided, not about the new one.
    expect(locationsFor('darwin')).toBe(DARWIN_LOCATIONS)
    expect(locationsFor('linux')).toBe(LINUX_LOCATIONS)
    expect(locationsFor('win32')).toBe(WIN32_LOCATIONS)
  })

  it('is the WSL route on win32, and it is not a directory list', () => {
    // T-C2. The Windows console does not walk the host's directories looking
    // for a `fugaro`: there is no `fugaro.exe`, the CLI is a Linux program
    // inside a distribution, and the way to reach it is `wsl.exe`. So the win32
    // row carries no resolution order at all -- `binaryPrefixes` is empty, and
    // `binDirectories` on this platform finds nothing, which is the truth about
    // the host -- and it says so with `route` rather than leaving a reader to
    // infer it from an empty list.
    expect(WIN32_LOCATIONS.route).toBe('wsl')
    expect([...WIN32_LOCATIONS.binaryPrefixes]).toEqual([])
    // The child's `PATH` is **Linux's**, and that is the whole of F5: the
    // process on the other end of `wsl.exe` is a Linux process, so the
    // directories it may find `terraform` in are Linux's. macOS's list here
    // would put `/opt/homebrew/bin` on a Linux child's `PATH`; a list of
    // Windows directories would put nothing on it that a Linux lookup can use.
    expect([...WIN32_LOCATIONS.childPathPrefixes]).toEqual([...LINUX_LOCATIONS.childPathPrefixes])
    expect(WIN32_LOCATIONS.childPathPrefixes).toContain('/usr/bin')
    expect([...WIN32_LOCATIONS.childPathPrefixes]).not.toContain('/opt/homebrew/bin')
    for (const prefix of WIN32_LOCATIONS.childPathPrefixes) {
      expect(prefix, `win32 child PATH: ${prefix}`).toMatch(/^\//)
    }
    expect(Object.isFrozen(WIN32_LOCATIONS)).toBe(true)
    expect(Object.isFrozen(WIN32_LOCATIONS.binaryPrefixes)).toBe(true)
    expect(Object.isFrozen(WIN32_LOCATIONS.childPathPrefixes)).toBe(true)
    // The host route is what the other two rows are, and it is spelled rather
    // than defaulted: a row that forgot to say would otherwise read as `host`.
    expect(DARWIN_LOCATIONS.route).toBe('host')
    expect(LINUX_LOCATIONS.route).toBe('host')
  })

  itHostRoute('resolves against the platform’s list, and the list is an argument rather than a global', () => {
    // `binDirectories` walks the same table `locationsFor` returns, so the two
    // cannot drift; `platform` is how a test drives it, because the runner this
    // suite executes on is not the machine the app ships to.
    const linux = binDirectories({ home: '/home/owner', platform: 'linux' })
    expect([...linux]).toEqual([
      '/usr/local/bin/fugaro',
      '/usr/bin/fugaro',
      '/home/owner/.local/bin/fugaro',
      '/home/linuxbrew/.linuxbrew/bin/fugaro',
      '/home/owner/.linuxbrew/bin/fugaro',
    ])
    const darwin = binDirectories({ home: '/Users/owner', platform: 'darwin' })
    expect([...darwin]).toEqual([
      '/opt/homebrew/bin/fugaro',
      '/usr/local/bin/fugaro',
      '/Users/owner/.local/bin/fugaro',
      '/usr/bin/fugaro',
    ])
    // and `~` is the *given* home directory, never the process's own: the
    // resolution is a pure function of its arguments.
    expect([...binDirectories({ home: '/nowhere', platform: 'linux' })]).toContain(
      '/nowhere/.local/bin/fugaro',
    )
    // and the win32 row is not a directory list at all: nothing is walked on
    // the host, because the CLI is not on the host (T-C2). The empty list is
    // the row's `binaryPrefixes`, not a special case in `binDirectories` --
    // which is why the walk is the same code on all three platforms.
    expect([...binDirectories({ home: 'C:\\Users\\owner', platform: 'win32' })]).toEqual([])
  })

  itHostRoute('asks the mode question of the platform whose filesystem it is asking (F4, T-C7)', () => {
    // The runner this suite executes on is POSIX, so the Windows answer is
    // driven rather than observed -- and the POSIX answer is asserted next to
    // it, because a platform argument that changed both branches would be a
    // different rule, not this one.
    const directory = freshDirectory()
    const plain = join(directory, 'plain')
    writeFileSync(plain, '#!/bin/sh\n', { mode: 0o644 })
    const runnable = join(directory, 'runnable')
    writeFileSync(runnable, '#!/bin/sh\n', { mode: 0o755 })
    const folder = join(directory, 'folder')
    mkdirSync(folder)

    // POSIX, unchanged: a regular file with an execute bit, and one without is
    // not a candidate.
    expect(isExecutableFile(runnable, 'linux')).toBe(true)
    expect(isExecutableFile(plain, 'linux')).toBe(false)

    // Windows reports two file modes and neither of them is an execute bit, so
    // the POSIX question cannot be asked of a Windows path: there, a regular
    // file is runnable -- the same answer `CreateProcess` gives.
    expect(isExecutableFile(plain, 'win32')).toBe(true)
    expect(isExecutableFile(runnable, 'win32')).toBe(true)
    // A directory is still not a file, and neither is a path that is not there.
    expect(isExecutableFile(folder, 'win32')).toBe(false)
    expect(isExecutableFile(join(directory, 'gone'), 'win32')).toBe(false)
  })

  it('reads a Windows installation’s binary that has no execute bit, and refuses it on POSIX', async () => {
    // The same file, two hosts. A CLI installed on Windows by copying a file is
    // runnable -- the mode the copy happens to carry says nothing about it --
    // while on POSIX that file is not a candidate at all. The platform reaches
    // the *call site*, not only the function: this is `resolveInstalledBinary`,
    // the route a stored installation takes.
    //
    // The child is scripted rather than real, because the runner this suite
    // executes on is POSIX and would refuse to execute a 0644 file itself
    // (EACCES) -- which is the host's rule, not the console's, and exactly the
    // rule this test is about.
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' } } })
    chmodSync(stub.binary, 0o644)
    const target = { project: PROJECT }
    const ran: string[] = []
    const spawner: ChildSpawner = (command) => {
      ran.push(command)
      const child = scriptedChild()
      setImmediate(() => {
        child.emitStdout('1.4.2\n')
        child.exit(0, null)
      })
      return child
    }

    const windows = await resolveInstalledBinary({
      binaryPath: stub.binary,
      appEnv: {},
      directory,
      target,
      platform: 'win32',
      spawner,
    })
    expect(windows).toMatchObject({ ok: true, path: stub.binary, version: '1.4.2' })
    expect(ran).toEqual([stub.binary])

    const posix = await resolveInstalledBinary({
      binaryPath: stub.binary,
      appEnv: {},
      directory,
      target,
      platform: 'linux',
      spawner,
    })
    expect(posix.ok).toBe(false)
    if (!posix.ok) {
      expect(posix.kind).toBe('no-binary')
      expect(posix.reason).toContain('not an executable file')
    }
    // The POSIX call added nothing to the list: the mode question answered
    // before the runner was reached at all.
    expect(ran).toEqual([stub.binary])
  })

  it('never takes the app’s own PATH as a place to find the binary', async () => {
    // The owner's ruling of 2026-10-20 (design section 3.4 rule 4): the console
    // resolves the `fugaro` that is *installed*, and the environment the app
    // happened to be launched with is not a place anything is installed. The
    // candidate list is the configured path and the well-known prefixes, and a
    // `fugaro` that exists only on the app's `PATH` is not found at all.
    const base = freshDirectory()
    const onPath = join(base, 'path-bin')
    const stub = installStub(onPath, { commands: { version: { stdout: '9.9.9\n' } } })
    const resolution = await resolveBinary({
      appEnv: { PATH: onPath },
      directory: base,
      target: { project: PROJECT },
      prefixes: [join(base, 'prefix-a', 'bin')],
    })
    expect(resolution.ok).toBe(false)
    // The refusal names the one place it looked, and the app's PATH is not in
    // it: this is what the absent-binary screen shows as "searched".
    expect(resolution.ok === false && resolution.reason).toContain(join(base, 'prefix-a', 'bin', 'fugaro'))
    expect(resolution.ok === false && resolution.reason).not.toContain(onPath)
    // The stub never ran: it was never a candidate.
    expect(stub.calls()).toBe(0)
  })

  it('has no appEnv parameter, so the app’s PATH cannot re-enter the order', () => {
    // The type is part of the guard: this file's resolution order had a third
    // step (every absolute entry of the app's own `PATH`) and removing it from
    // the signature is what keeps it out. A test that only asserted the
    // candidate list could be satisfied by a `PATH` walk added under another
    // name; this one fails the day the parameter comes back.
    const source = readFileSync(new URL('../../src/main/spawn.ts', import.meta.url), 'utf8')
    const signature = source.slice(source.indexOf('export function binDirectories('))
    const body = signature.slice(0, signature.indexOf('\n}'))
    expect(body).not.toContain('appEnv')
    expect(body).not.toContain('PATH')
  })

  it('never lists a relative configured path as a place to find the binary', () => {
    // The same rule as the `PATH` entries above, one step earlier in the order:
    // this list is what `isExecutableFile` is asked about, and that question is
    // put to the app's working directory, while the child runs in the
    // installation's. A relative configured path is therefore not a place to
    // look -- and `resolveBinary` refuses it rather than falling through.
    expect([
      ...binDirectories({ configuredPath: 'bin/fugaro', home: '/Users/owner', prefixes: [] }),
    ]).toEqual([])
    expect([
      ...binDirectories({ configuredPath: './tools/fugaro', home: '/Users/owner', prefixes: [] }),
    ]).toEqual([])
    expect([
      ...binDirectories({ configuredPath: '~/tools/fugaro', home: '/Users/owner', prefixes: [] }),
    ]).toEqual([])
  })

  it('puts an absolute configured path first, with the well-known prefixes after it', () => {
    expect([
      ...binDirectories({ configuredPath: '/opt/fugaro/bin/fugaro', home: '/Users/owner', prefixes: [] }),
    ]).toEqual(['/opt/fugaro/bin/fugaro'])
  })

  it('refuses a configured path that is not absolute, rather than substituting another installation', async () => {
    // The review of Task 4.1's finding: `bin/fugaro` was validated against the
    // app's cwd (`isExecutableFile`) and then handed to the child, whose cwd is
    // the installation's -- so the file that answered the version check need not
    // be the file that runs. Here the relative path does not exist at all, and a
    // perfectly good stub sits in a well-known prefix: before this guard the walk
    // fell through and reported *that* installation's numbers under the
    // operator's chosen path, which is the silent substitution rule 3 refuses.
    const base = freshDirectory()
    const prefix = join(base, 'prefix', 'bin')
    const stub = installStub(prefix, { commands: { version: { stdout: '9.9.9\n' } } })
    const resolution = await resolveBinary({
      configuredPath: 'bin/fugaro',
      appEnv: {},
      directory: base,
      target: { project: PROJECT },
      prefixes: [prefix],
    })
    expect(resolution.ok).toBe(false)
    expect(resolution.ok === false && resolution.path).toBe('bin/fugaro')
    expect(resolution.ok === false && resolution.reason).toMatch(/not absolute/)
    expect(resolution.ok === false && resolution.reason).toContain('bin/fugaro')
    // The sentence names the store's file and the field it read (review of this
    // branch): the operator who sees this line has to be able to find the value
    // that caused it, and after the ruling of 2026-10-20 no screen ever asks for
    // a binary path -- so the message must not ask for one either.
    // Spelled out, so a rename of the constant cannot move the message away from
    // the file the operator actually has on disk.
    expect(resolution.ok === false && resolution.reason).toContain('installations.json')
    expect(resolution.ok === false && resolution.reason).toContain('binaryPath')
    expect(resolution.ok === false && resolution.reason).not.toMatch(/give an absolute path/)
    // Nothing was spawned: the refusal is before the walk, so the stub in the
    // prefix never ran.
    expect(stub.calls()).toBe(0)
  })

  itHostRoute('resolves a configured path first, and reports where it came from', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' } } })
    const resolution = await resolveBinary({
      configuredPath: stub.binary,
      appEnv: { PATH: '/usr/bin' },
      directory: freshDirectory(),
      target: { project: PROJECT },
    })
    expect(resolution.ok && resolution.path).toBe(stub.binary)
    expect(resolution.ok && resolution.version).toBe('1.4.2')
    expect(resolution.ok && resolution.source).toBe('configured')
  })

  itHostRoute('walks the well-known prefixes in order, and stops there', async () => {
    const base = freshDirectory()
    const first = join(base, 'prefix-a', 'bin')
    const second = join(base, 'prefix-b', 'bin')
    const onPath = join(base, 'path-bin')
    const options = {
      appEnv: { PATH: onPath },
      directory: base,
      target: { project: PROJECT },
      prefixes: [first, second],
    }
    installStub(join(onPath, '..'), {}) // an empty directory: no binary on PATH
    installStub(second, { commands: { version: { stdout: '2.0.0\n' } } })
    const secondOnly = await resolveBinary(options)
    expect(secondOnly.ok && secondOnly.path).toBe(join(second, 'fugaro'))

    installStub(first, { commands: { version: { stdout: '3.0.0\n' } } })
    const both = await resolveBinary(options)
    expect(both.ok && both.path).toBe(join(first, 'fugaro'))
    expect(both.ok && both.version).toBe('3.0.0')
  })

  it('refuses when the only `fugaro` is the one the app’s PATH points at', async () => {
    // The other half of the test above, at the end of the walk rather than in
    // the middle: every well-known prefix is empty, the app's `PATH` holds a
    // working stub, and the resolution still refuses. This is the mutation that
    // matters -- reintroducing the `PATH` step makes this test find the stub.
    const base = freshDirectory()
    const onPath = join(base, 'path-bin')
    const stub = installStub(onPath, { commands: { version: { stdout: '9.9.9\n' } } })
    const prefix = join(base, 'prefix-a', 'bin')
    const resolution = await resolveBinary({
      appEnv: { PATH: `${join(base, 'nowhere')}:${onPath}`, HOME: base },
      home: base,
      directory: base,
      target: { project: PROJECT },
      prefixes: [prefix],
    })
    expect(resolution.ok).toBe(false)
    expect(resolution.ok === false && resolution.path).toBeNull()
    expect(resolution.ok === false && resolution.reason).toContain(join(prefix, 'fugaro'))
    expect(stub.calls()).toBe(0)
  })

  itHostRoute('resolves ~/.local/bin for the home directory it was given', async () => {
    const home = freshDirectory('fugaro-home-')
    const stub = installStub(join(home, '.local', 'bin'), { commands: { version: { stdout: '1.0.0\n' } } })
    const resolution = await resolveBinary({
      appEnv: {},
      home,
      directory: home,
      target: { project: PROJECT },
      // The well-known list is injected because this machine may have a `fugaro`
      // in one of the earlier prefixes (`/usr/local/bin` here does); the prefix
      // under test is the one with the tilde in it.
      prefixes: ['~/.local/bin'],
    })
    expect(resolution.ok && resolution.path).toBe(stub.binary)
  })

  itHostRoute('takes the home directory from the process environment when the caller passes none', async () => {
    // **The e2e suite's hermetic override, in the fast suite.** `test/support/
    // cliStub.ts` chooses the CLI a launch reads the only way rule 4 allows: it
    // writes the stub into a scratch home's `~/.local/bin` and points the
    // launch's `HOME` at that home. That only works because the app's handshake
    // (`resolveHandshakeBinary`) passes **no** `home` -- so `binDirectories`
    // falls back to `homedir()`, which is the process's `HOME`, which for the
    // app is the environment `electron.launch` was handed. A resolver that read
    // the *runner's* home instead would search the operator's real `~/.local/bin`
    // and the specs would be asserting a fact about the machine.
    const home = freshDirectory('fugaro-hermetic-home-')
    const stub = installStub(join(home, '.local', 'bin'), { commands: { version: { stdout: '1.0.0\n' } } })
    // A decoy where the app's `PATH` points: rule 4 does not search it, so the
    // helper's `PATH` is a decoy on purpose and a resolver that read it would
    // find this one instead.
    const onPath = join(freshDirectory('fugaro-hermetic-path-'), 'bin')
    const decoy = installStub(onPath, { commands: { version: { stdout: '9.9.9\n' } } })
    vi.stubEnv('HOME', home)
    const resolution = await resolveBinary({
      appEnv: { HOME: home, PATH: onPath },
      directory: home,
      target: { project: PROJECT },
      // The well-known list is injected for the reason the test above gives --
      // this machine may have a `fugaro` in an earlier prefix -- because what is
      // under test is which home the tilde is joined to, not the list's order.
      prefixes: ['~/.local/bin'],
    })
    expect(resolution.ok && resolution.path).toBe(stub.binary)
    expect(decoy.calls(), 'the resolution searched the app’s PATH').toBe(0)
  })

  itHostRoute('refuses a candidate whose version cannot be read, rather than skipping it', async () => {
    const base = freshDirectory()
    const first = join(base, 'prefix-a', 'bin')
    const second = join(base, 'prefix-b', 'bin')
    installStub(first, { commands: { version: { stdout: 'not a version at all\n' } } })
    installStub(second, { commands: { version: { stdout: '2.0.0\n' } } })
    const resolution = await resolveBinary({
      appEnv: {},
      directory: base,
      target: { project: PROJECT },
      prefixes: [first, second],
    })
    // The second candidate is a perfectly good binary, and falling through to it
    // is exactly the failure this refuses: the console would silently read a
    // different installation than the one at the configured path.
    expect(resolution.ok).toBe(false)
    expect(resolution.ok === false && resolution.path).toBe(join(first, 'fugaro'))
    expect(resolution.ok === false && resolution.reason).toMatch(/not a version/)
  })

  itHostRoute('refuses a binary that exits non-zero for `version`, with the CLI’s sentence', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: { version: { stderr: 'fugaro: this build cannot report a version\n', code: 1 } },
    })
    const resolution = await resolveBinary({
      configuredPath: stub.binary,
      appEnv: {},
      directory,
      target: { project: PROJECT },
    })
    expect(resolution.ok).toBe(false)
    expect(resolution.ok === false && resolution.reason).toMatch(/this build cannot report a version/)
  })

  it('refuses when nothing is installed at all, and says where it looked', async () => {
    const base = freshDirectory()
    const resolution = await resolveBinary({
      appEnv: { PATH: join(base, 'empty') },
      directory: base,
      target: { project: PROJECT },
      prefixes: [join(base, 'prefix-a', 'bin')],
    })
    expect(resolution.ok).toBe(false)
    expect(resolution.ok === false && resolution.path).toBeNull()
    expect(resolution.ok === false && resolution.reason).toContain(join(base, 'prefix-a', 'bin', 'fugaro'))
  })

  it('never runs a directory named fugaro, or a file without an execute bit', async () => {
    const base = freshDirectory()
    const prefix = join(base, 'prefix', 'bin')
    installStub(join(prefix, 'fugaro'), { commands: { version: { stdout: '1.0.0\n' } } })
    const asDirectory = await resolveBinary({
      appEnv: {},
      directory: base,
      target: { project: PROJECT },
      prefixes: [prefix],
    })
    expect(asDirectory.ok).toBe(false)
  })

  it('parses the two version lines the CLI can print, and nothing else', () => {
    expect(parseVersionLine('1.4.2\n')).toEqual({ ok: true, version: '1.4.2' })
    expect(parseVersionLine('v0.8.0-rc.1\n')).toEqual({ ok: true, version: 'v0.8.0-rc.1' })
    expect(parseVersionLine('dev\n')).toEqual({ ok: true, version: 'dev' })
    expect(parseVersionLine('').ok).toBe(false)
    expect(parseVersionLine('Usage:\n  fugaro [command]\n').ok).toBe(false)
    expect(parseVersionLine('1.0.0\nextra\n').ok).toBe(false)
  })

  it('drops the CLI’s `fugaro: ` prefix and keeps its sentence verbatim', () => {
    expect(cliSentence('fugaro: no such run\n')).toBe('no such run')
    expect(cliSentence('')).toBeNull()
    expect(cliSentence('\n')).toBeNull()
    expect(cliSentence('panic: nil map\n')).toBe('panic: nil map')
  })

  itHostRoute('refuses to build a source around a binary whose version cannot be read', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: 'nope\n' } } })
    await expect(
      CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} }),
    ).rejects.toBeInstanceOf(SourceRefusal)
  })
})

describe('the WSL resolution path', () => {
  // T-C5 of docs/console-windows/implementation-plan.md, decisions D1(a) and
  // D2(a): on Windows the CLI is a Linux program inside a distribution, so the
  // resolver's answer is a plan whose command is `wsl.exe`, whose wrapper names
  // the distribution and the directory, and whose program word is `fugaro` --
  // the name the *distribution* resolves, which is the point of running it
  // inside. The four refusals are told apart because each one is a different
  // instruction to the operator.
  //
  // Every case here is driven through the fake `wsl.exe` (T-A1), so the claim is
  // the fake's own report -- what the distribution received -- and never the
  // console's account of itself.
  const TWO_DISTROS: WslFixture = {
    list: 'Ubuntu\r\nDebian\r\n',
    status: 'Default Distribution: Debian\r\nDefault Version: 2\r\n\r\nWSL version: 2.6.1.0\r\n',
  }

  /** NO_WSL is a `wsl.exe` that cannot answer at all: WSL is not installed, or
   * the feature is off. */
  const NO_WSL: WslFixture = {
    list: '',
    status: '',
    queryFailure: {
      status: 1,
      stderr: 'Windows Subsystem for Linux has no installed distributions.\r\n',
    },
  }

  /** wslRoot is the arrangement the cases start from: a fake `wsl.exe`, a host
   * directory to run it in, and a directory inside the distribution to start the
   * CLI in. The two are deliberately different directories, because they are the
   * two sides of the boundary: `cwd` is where `wsl.exe` itself is started and
   * `distroDirectory` is what `--cd` names. */
  function wslRoot(fixture: WslFixture = TWO_DISTROS, options: { readonly version?: string } = {}): {
    wsl: WslStub
    host: string
    distroDirectory: string
  } {
    const root = freshDirectory()
    const host = join(root, 'windows')
    mkdirSync(host, { recursive: true })
    const distroDirectory = join(root, 'home', 'dimi', 'src')
    mkdirSync(distroDirectory, { recursive: true })
    const wsl = installWslStub(host, {
      distros: fixture,
      scenario: { commands: { version: { stdout: `${options.version ?? '1.4.2'}\n` } } },
    })
    return { wsl, host, distroDirectory }
  }

  /** resolveInside is `resolveInstalledBinary` on the WSL route, with the two
   * directories this test owns and the fake's `wsl.exe` as the program. */
  function resolveInside(
    arrangement: { wsl: WslStub; host: string; distroDirectory: string },
    overrides: {
      readonly binaryPath?: string
      readonly distro?: string
      readonly wslDirectory?: string | undefined
    } = {},
  ): Promise<Awaited<ReturnType<typeof resolveInstalledBinary>>> {
    return resolveInstalledBinary({
      binaryPath: overrides.binaryPath ?? '',
      distro: overrides.distro ?? 'Ubuntu',
      ...('wslDirectory' in overrides
        ? overrides.wslDirectory === undefined
          ? {}
          : { wslDirectory: overrides.wslDirectory }
        : { wslDirectory: arrangement.distroDirectory }),
      wslPath: arrangement.wsl.binary,
      appEnv: {},
      directory: arrangement.host,
      target: { project: PROJECT },
    })
  }

  it('builds the wrapper on the plan: `wsl.exe`, the distribution, the directory, the CLI’s own argv', () => {
    const wsl = installWslStub(freshDirectory(), { distros: TWO_DISTROS })
    const context = safeContext({
      binaryPath: '',
      directory: '/Users/owner/AppData/Local/Temp/fugaro-console/cwd',
      wsl: { distro: 'Ubuntu', directory: '/home/dimi/src/fugaro', executable: wsl.binary },
    })
    const plan = planFor('budget.show', {}, context)
    // The program the console starts is `wsl.exe` -- here, the fake -- and not
    // the CLI: on this route there is no host path to the CLI at all.
    expect(plan.command).toBe(wsl.binary)
    expect([...plan.prefix]).toEqual(['-d', 'Ubuntu', '--cd', '/home/dimi/src/fugaro', '-e'])
    // `argv[0]` is the bare name, not a path: the distribution's own `PATH`
    // resolves it, which is the point of running the CLI inside (F5).
    expect(plan.argv[0]).toBe(FUGARO_BINARY_NAME)
    expect([...plan.argv]).toEqual([
      FUGARO_BINARY_NAME,
      'budget',
      'show',
      '--json',
      '--project',
      PROJECT,
    ])
    // Two directories, and they are on two sides of the boundary: `cwd` is the
    // **host** directory `wsl.exe` itself is started in, and the CLI's own
    // directory is the wrapper's `--cd`.
    expect(plan.cwd).toBe('/Users/owner/AppData/Local/Temp/fugaro-console/cwd')
    // The whole line, as it will be spawned and as the log records it (O4).
    // The CLI's argv is **inside** the wrapper's script rather than beside it
    // (T-F4, D6(a)): the shell is what records the pid inside the distribution,
    // and `exec` makes that pid the CLI's own.
    const line = [...spawnedArgv(plan)]
    expect(line.slice(0, 6)).toEqual([wsl.binary, '-d', 'Ubuntu', '--cd', '/home/dimi/src/fugaro', '-e'])
    expect(line.slice(6, 8)).toEqual([WSL_SHELL_PROGRAM, WSL_SHELL_FLAG])
    expect(line).toHaveLength(9)
    const script = line[8] ?? ''
    // The marker T-F1 classifies by, the pid T-F4's stop names -- on the same
    // line, because that is the one channel the console reads -- and the CLI's
    // argv, each word quoted, so a project named `$(id)` is a word.
    //
    // The marker carries **this plan's nonce** (review of `#981`): the fixed
    // prefix a CLI could echo, then `WSL_WRAPPER_NONCE_BYTES` bytes of hex drawn
    // per spawn. The mutation this catches: print the fixed sentence alone, and
    // the assertion on the marker's shape fails here -- and the forged-line cases
    // in `the wrapper's own line` below fail with it.
    const marker = wrapperMarkerOf(plan)
    expect(marker).toMatch(
      new RegExp(`^${WSL_WRAPPER_MARKER_PREFIX} [0-9a-f]{${WSL_WRAPPER_NONCE_BYTES * 2}}$`),
    )
    expect(script).toContain(`printf '%s %s\\n' '${marker}' "$$" >&2`)
    expect(script).toContain(`exec 'fugaro' 'budget' 'show' '--json' '--project' '${PROJECT}'`)
    // Nothing is written anywhere: the pid is a number on stderr, so there is no
    // file for the shell to name in a directory the console would then have to
    // spell the same way (the shell's `--cd` is the checkout; `plan.cwd` is a
    // host path, and the two are not the same directory). The script's one
    // redirection is `>&2`.
    expect(script).not.toMatch(/>\s*'/)
    expect(plan.wrapper?.distro).toBe('Ubuntu')
  })

  it('draws a fresh nonce for every plan, so the marker is one spawn’s own', () => {
    // SECURITY-SENSITIVE, and the property the whole fix rests on (review of
    // `#981`): the marker is unforgeable because nothing the CLI prints can carry
    // bytes it never saw. A nonce fixed in this module would be as printable by
    // the CLI as the fixed prefix was, and **nothing else in this file would
    // notice**: `[0-9a-f]{64}` is a shape a constant satisfies, every reader case
    // feeds the plan's own marker back in, and the forged-line cases forge the
    // fixed prefix alone. Hence this case, which is the one that fails when the
    // draw is hoisted out of `wslWrapperFor`.
    const wsl = installWslStub(freshDirectory(), { distros: TWO_DISTROS })
    const context = safeContext({
      binaryPath: '',
      directory: '/Users/owner/AppData/Local/Temp/fugaro-console/cwd',
      wsl: { distro: 'Ubuntu', directory: '/home/dimi/src/fugaro', executable: wsl.binary },
    })
    const first = planFor('budget.show', {}, context)
    const second = planFor('budget.show', {}, context)
    // One context, two plans, two markers -- and the same script text apart from
    // the nonce on it, which is what "the same spawn's" means: the marker the
    // readers accept is the one the script the plan spawns printed.
    expect(wrapperMarkerOf(second)).not.toBe(wrapperMarkerOf(first))
    expect(second.wrapper?.words[2]).not.toBe(first.wrapper?.words[2])
    // A second plan's marker is not one the first plan's readers accept: the two
    // do not overlap, so a line the first spawn's script printed is not a line
    // the second spawn reads as its own.
    expect(wrapperPidIn(`${wrapperMarkerOf(first)} 4321\n`, wrapperMarkerOf(second))).toBeNull()
  })

  it('gives the CLI inside the distribution Linux’s PATH, CHILD_ENV_KEYS and an empty WSLENV', () => {
    // The credential boundary's near side, on the WSL route: the environment the
    // CLI receives is built by `childEnvironment` and nothing else, and its PATH
    // is a Linux one even though the host is Windows (F5, T-C2). `WSLENV` is
    // one of the two words this route writes itself, and it is the *statement*
    // that the Windows environment is not shared with the distribution (T-E2,
    // D5(a)).
    const wsl = installWslStub(freshDirectory(), { distros: TWO_DISTROS })
    const plan = planFor('budget.show', {}, safeContext({
      binaryPath: FUGARO_BINARY_NAME,
      appEnv: {
        PATH: 'C:\\Windows\\System32;C:\\Windows',
        HOME: '/home/dimi',
        AWS_SECRET_ACCESS_KEY: 'planted',
        GITHUB_TOKEN: 'planted',
      },
      wsl: { distro: 'Ubuntu', directory: '/home/dimi/src', executable: wsl.binary },
    }))
    // Every key is a `CHILD_ENV_KEY` or one of the two words this route writes
    // itself -- the allow-list is the enforcement, and the app's own environment
    // is read for nothing else.
    for (const key of Object.keys(plan.env)) expect([...CHILD_ENV_KEYS, WSLENV_KEY, WSL_UTF8_VAR]).toContain(key)
    // The keys are exactly the ones this `appEnv` supplied plus the two this
    // module always writes (`PATH`, `FUGARO_PROJECT`), the share list and
    // `WSL_UTF8` -- a key that is not on the allow-list would be a key that came
    // from the app's environment, which is the leak this case exists to refuse.
    expect(Object.keys(plan.env).sort()).toEqual(['FUGARO_PROJECT', 'HOME', 'PATH', WSLENV_KEY, WSL_UTF8_VAR].sort())
    expect(plan.env[WSLENV_KEY]).toBe('')
    // **`WSL_UTF8=1` on the CLI's plan too** (review of `#981`): it was on the
    // queries only, and a CLI plan's `wsl.exe` is the one whose stderr carries
    // both its own warnings and the wrapper's line -- so this is the call the
    // switch matters most for. It is the console's own constant, and `WSLENV`
    // empty keeps it on the near side of the distribution.
    expect(plan.env[WSL_UTF8_VAR]).toBe(WSL_UTF8_VALUE)
    expect(plan.env['PATH']).toBe(childPath(FUGARO_BINARY_NAME, 'linux'))
    expect(plan.env['PATH']).not.toContain('C:\\Windows')
    expect(Object.keys(plan.env)).not.toContain('AWS_SECRET_ACCESS_KEY')
    expect(Object.keys(plan.env)).not.toContain('GITHUB_TOKEN')
  })

  it('names the distribution’s directory for `doctor --dir`, and no directory at all when it has none', () => {
    const wsl = installWslStub(freshDirectory(), { distros: TWO_DISTROS })
    const inside = planFor('environment.report', {}, safeContext({
      binaryPath: FUGARO_BINARY_NAME,
      directory: '/Users/owner/AppData/Local/Temp/fugaro-console/cwd',
      wsl: { distro: 'Ubuntu', directory: '/home/dimi/src/fugaro', executable: wsl.binary },
    }))
    // `--dir` is the CLI's own working directory, so it is the **distribution's**
    // spelling and not the host's: a `C:\...` path here is the wrong-spelling
    // bug T-A2's fake refuses by name (T-D3).
    expect([...inside.argv]).toContain('--dir')
    expect(inside.argv[inside.argv.indexOf('--dir') + 1]).toBe('/home/dimi/src/fugaro')
    expect([...inside.argv]).not.toContain('/Users/owner/AppData/Local/Temp/fugaro-console/cwd')

    // With no distribution-side directory -- the state before Part D translates
    // the host's -- the console names none, in either place: no `--cd` and no
    // `--dir`, so the distribution starts the CLI where it starts it. Passing
    // the host's directory instead would be a path the CLI inside cannot resolve.
    const outside = planFor('environment.report', {}, safeContext({
      binaryPath: FUGARO_BINARY_NAME,
      directory: '/Users/owner/AppData/Local/Temp/fugaro-console/cwd',
      wsl: { distro: 'Ubuntu', executable: wsl.binary },
    }))
    expect([...outside.prefix]).toEqual(['-d', 'Ubuntu', '-e'])
    expect([...outside.argv]).not.toContain('--dir')
    expect([...outside.argv]).not.toContain('/Users/owner/AppData/Local/Temp/fugaro-console/cwd')
  })

  it('keeps the launch’s task out of the wrapper’s script, and shell-quotes its title as one word', () => {
    // The launch is the one row whose task reaches no argv word at all (§5.1
    // rule 11), and on the WSL route the row's words become a `sh -c` script,
    // where every word is a shell word. So the task is nowhere in the script --
    // it is written to the distribution's stdin, which is the whole reason the
    // form was chosen -- and the `=`-form title is one word, quoted by the one
    // quoting function there is. A title is the row's one hostile-shaped value:
    // `isSafeInstallationValue` does not hold it, because the IPC validator
    // does, and the shell layer is `shellQuoteWord`.
    const task = 'summarise the backlog; rm -rf /'
    const title = "the owner's backlog"
    const plan = planFor(
      'run.launch',
      { task, repository: 'acme/app', title },
      contextFor('run.launch', {
        binaryPath: FUGARO_BINARY_NAME,
        wsl: { distro: 'Ubuntu', directory: '/home/dimi/src', executable: 'C:\\Windows\\System32\\wsl.exe' },
      }),
    )
    expect(plan.command).toBe('C:\\Windows\\System32\\wsl.exe')
    expect([...plan.prefix]).toEqual(['-d', 'Ubuntu', '--cd', '/home/dimi/src', '-e'])
    expect([...plan.argv]).toStrictEqual([
      'fugaro',
      'run',
      '--task-file',
      '-',
      '--json',
      '--run-id',
      LAUNCH_RUN_ID,
      '--repo',
      'acme/app',
      `--title=${title}`,
      '--project',
      PROJECT,
    ])
    const script = plan.wrapper?.words[2] ?? ''
    expect(script).toContain(`'--title=the owner'\\''s backlog'`)
    expect(script).not.toContain(task)
    expect(script).not.toContain('rm -rf')
  })

  itHostRoute('hands the CLI a hostile title as exactly one word, for all five shell shapes', async () => {
    // The single quote above is one of five shapes a shell reads as syntax. The
    // title is the launch's one hostile-shaped value -- it is the row's one
    // `=`-form word, and `assertDistroWordsAreSafe` screens only the words a
    // caller supplies as bare values, so `--title=…` reaches the wrapper
    // unscreened -- and on the WSL route every word of the row becomes a word of
    // a `sh -c` script. A double quote ends the quoting, a backslash escapes the
    // closing quote, and a `$( )` or a backtick is a command the operator never
    // asked this console to run.
    //
    // So all five are driven all the way through the wrapper to the CLI, and the
    // claim is the **CLI's own report of its argv**: the title arrived once, as
    // one word, spelled exactly as it was typed, with no word beside it that the
    // shell invented. An assertion on the script's text would only say the
    // console quoted what it wrote.
    const titles = [
      "the owner's backlog",
      'a "quoted" title',
      'a\\backslash',
      'a $(touch pwned) title',
      'a `touch pwned` title',
    ]
    const host = freshDirectory()
    const wsl = installWslStub(host, { distros: TWO_DISTROS })
    // The fake `wsl.exe` resolves the bare name `fugaro` through a relative
    // `distro` entry, so the distribution's directory here is the one the stub
    // was installed into -- and the paths name the test's own operator, never a
    // real one.
    for (const [index, title] of titles.entries()) {
      const plan = planFor(
        'run.launch',
        { task: 'summarise the backlog', repository: 'acme/app', title },
        contextFor('run.launch', {
          binaryPath: FUGARO_BINARY_NAME,
          directory: host,
          wsl: { distro: 'Ubuntu', directory: host, executable: wsl.binary },
        }),
      )
      const result = await runToCompletion(plan, { timeoutMs: 10_000 })
      expect(result.code, title).toBe(0)
      const child = wsl.children()[index]
      expect(child, `${JSON.stringify(title)} started no CLI`).toBeDefined()
      // The stub's own argv, which starts at `run`: the program word is the
      // script's `exec` target and not an argument of the child it becomes.
      expect(child?.argv, title).toStrictEqual([
        'run',
        '--task-file',
        '-',
        '--json',
        '--run-id',
        LAUNCH_RUN_ID,
        '--repo',
        'acme/app',
        `--title=${title}`,
        '--project',
        PROJECT,
      ])
    }
  })

  itHostRoute('resolves a stored installation inside its distribution, and starts the CLI there', async () => {
    const arrangement = wslRoot()
    const resolution = await resolveInside(arrangement)
    expect(resolution).toEqual({
      ok: true,
      path: FUGARO_BINARY_NAME,
      version: '1.4.2',
      // There is no walk of well-known locations on this route, so the word is
      // the installation's own: it named the distribution (and, when it names
      // one, the path inside it).
      source: 'configured',
    })
    // The fake's own account: one `--list --quiet`, one `--status`, and one
    // `wsl.exe` that started the CLI. The probe is the only thing asked whether
    // the CLI is there -- there is no second call (T-C5).
    const spawn = arrangement.wsl.reports().filter((report) => report.kind === 'spawn')
    expect(spawn).toHaveLength(1)
    expect(spawn[0]?.distro).toBe('Ubuntu')
    expect(spawn[0]?.cd).toBe(arrangement.distroDirectory)
    // `wsl.exe`'s own words, then the shell that carries the CLI (T-F4): the
    // CLI's argv is inside the script, which is what lets the console record the
    // pid it must kill. What the CLI received is the next assertion, from the
    // child's own account rather than from the console's intent.
    expect(spawn[0]?.argv.slice(0, 5)).toEqual(['-d', 'Ubuntu', '--cd', arrangement.distroDirectory, '-e'])
    expect(spawn[0]?.argv.slice(5, 7)).toEqual([WSL_SHELL_PROGRAM, WSL_SHELL_FLAG])
    expect(spawn[0]?.argv).toHaveLength(8)
    expect(spawn[0]?.wrapper).toContain(`exec '${FUGARO_BINARY_NAME}' 'version'`)
    // The host side: `wsl.exe` was started in the directory the console named.
    expect(spawn[0]?.cwd).toBe(arrangement.host)
    // ...and the distribution's side: the CLI's own cwd is the `--cd`.
    const child = only(arrangement.wsl.children())
    expect(child.argv).toEqual(['version'])
    expect(child.cwd).toBe(arrangement.distroDirectory)
  })

  itHostRoute('states the path the installation stored, and runs the name the distribution resolves', async () => {
    // `binaryPath` under a `distro` is a Linux spelling **inside** the
    // distribution (F15): it is what the console states -- the resolution's
    // `path`, which is the header's line (D3(a)) -- and it is *not* the program
    // word. The distribution resolves the name; the record's directory leads the
    // child's `PATH`, so the name resolves to the file the record names.
    const arrangement = wslRoot()
    const stored = '/home/dimi/.local/bin/fugaro'
    const resolution = await resolveInside(arrangement, { binaryPath: stored })
    expect(resolution.ok && resolution.path).toBe(stored)
    const spawn = only(arrangement.wsl.reports().filter((report) => report.kind === 'spawn'))
    // The program word is the bare name and it is **inside the script** (T-F4):
    // the distribution resolves it, and the record's path is what the console
    // states rather than what it runs.
    expect(spawn.wrapper).toContain(`exec '${FUGARO_BINARY_NAME}' 'version'`)
    expect(spawn.wrapper).not.toContain(stored)
    expect(only(arrangement.wsl.children()).argv).toEqual(['version'])

    // And the plan says the same thing: the name runs, the record's directory is
    // the head of the child's `PATH`, and the distribution's tool list follows.
    const plan = planFor('cli.version', {}, safeContext({
      binaryPath: stored,
      wsl: { distro: 'Ubuntu', directory: '/home/dimi/src', executable: arrangement.wsl.binary },
    }))
    expect(plan.argv[0]).toBe(FUGARO_BINARY_NAME)
    expect(plan.env['PATH']).toBe(childPath(stored, 'linux'))
    expect(plan.env['PATH']?.startsWith('/home/dimi/.local/bin:')).toBe(true)
  })

  itHostRoute('refuses with `no-wsl` when wsl.exe cannot answer at all', async () => {
    const arrangement = wslRoot(NO_WSL)
    const resolution = await resolveInside(arrangement)
    expect(resolution.ok).toBe(false)
    if (resolution.ok) throw new Error('unreachable')
    expect(resolution.kind).toBe('no-wsl')
    expect(resolution.path).toBeNull()
    // The sentence `wsl.exe` printed is carried: "install WSL" and "install a
    // distribution" are different instructions (T-C4).
    expect(resolution.reason).toContain('Windows Subsystem for Linux has no installed distributions')
    // And no CLI was started anywhere: there is no distribution to start it in.
    expect(arrangement.wsl.childCalls()).toBe(0)
  })

  itHostRoute('refuses with `no-distro` when the stored distribution has gone, and never falls back to the default', async () => {
    // The mutation this case exists for: a fallback that picks the **default**
    // distribution (here `Debian`) when the stored one is missing. The stored
    // name is a distribution this machine does not have -- a rename or a removal
    // -- and the operator must be told which one, not handed another
    // installation's numbers under the name they chose (F7).
    const arrangement = wslRoot()
    const resolution = await resolveInside(arrangement, { distro: 'Ubuntu-22.04' })
    expect(resolution.ok).toBe(false)
    if (resolution.ok) throw new Error('unreachable')
    expect(resolution.kind).toBe('no-distro')
    expect(resolution.path).toBeNull()
    expect(resolution.reason).toContain('"Ubuntu-22.04"')
    // The list `wsl.exe` gave is in the sentence: the operator is the only one
    // who can say which name is the right one.
    expect(resolution.reason).toContain('"Ubuntu"')
    expect(resolution.reason).toContain('"Debian"')
    // Nothing was started in any distribution.
    expect(arrangement.wsl.childCalls()).toBe(0)
    expect(arrangement.wsl.reports().filter((report) => report.kind === 'spawn')).toHaveLength(0)
  })

  itHostRoute('hands `wsl.exe` a directory with spaces as one word', async () => {
    // **The case a review asked for**: whitespace in the directory is admitted
    // (`isSafeInstallationValue`; it is a `wsl.exe` argument, not a shell word),
    // so the claim that it is *safe* has to be made where it can be observed --
    // at the fake's own argv. A Linux directory can be called `Ann Lee`, and with
    // an array argv it is one element: nothing splits on the space. The mutation
    // this catches is building the command line as a string, or a guard that
    // splits a value to check it. (A *distribution* name with a space is refused
    // -- Part D's rule; see the next case.)
    const arrangement = wslRoot({
      list: 'Ubuntu\r\nMy Linux\r\n',
      status: 'Default Distribution: Ubuntu\r\nDefault Version: 2\r\n\r\nWSL version: 2.6.1.0\r\n',
    })
    const spaced = join(arrangement.distroDirectory, 'Ann Lee')
    mkdirSync(spaced, { recursive: true })
    const resolution = await resolveInside(arrangement, { distro: 'Ubuntu', wslDirectory: spaced })
    expect(resolution.ok).toBe(true)

    const hop = only(arrangement.wsl.reports().filter((report) => report.kind === 'spawn'))
    expect(hop.argv.filter((word) => word === spaced)).toHaveLength(1)
    expect(hop.distro).toBe('Ubuntu')
    expect(hop.cd).toBe(spaced)
    // ...and the Linux side really was started in it, so this is not only what
    // the console asked for.
    const child = only(arrangement.wsl.children())
    expect(child.argv).toEqual(['version'])
    expect(realpathSync(child.cwd)).toBe(realpathSync(spaced))
  })

  itHostRoute('refuses, with a sentence, a listed distribution whose name has a space, a quote or a `;`', async () => {
    // Part D's rule (T-D3, `isDistroName`): the WSL route runs the CLI through
    // the distribution's own shell, so a name outside `DISTRO_NAME_PATTERN` is
    // refused (fail closed) even though `wsl.exe --list --quiet` prints it and
    // `wsl --import "My Linux"` registers it. The resolver answers with a
    // `no-distro` sentence rather than letting `planFor`'s guard throw out of
    // an async read -- the mutation this case exists for.
    for (const distro of ['My Linux', "dimi's distro", 'Ubuntu;x']) {
      const arrangement = wslRoot({
        list: `Ubuntu\r\n${distro}\r\n`,
        status: 'Default Distribution: Ubuntu\r\nDefault Version: 2\r\n\r\nWSL version: 2.6.1.0\r\n',
      })
      const resolution = await resolveInside(arrangement, { distro })
      expect(resolution.ok, distro).toBe(false)
      if (resolution.ok) throw new Error('unreachable')
      expect(resolution.kind).toBe('no-distro')
      expect(resolution.path).toBeNull()
      expect(resolution.reason).toContain(JSON.stringify(distro))
      expect(resolution.reason).toContain('is listed by wsl.exe and is not a name this console will run a shell in')
      expect(resolution.reason).toContain('200 characters or fewer of letters, digits, dot, dash and underscore')
      expect(arrangement.wsl.childCalls()).toBe(0)
      expect(arrangement.wsl.reports().filter((report) => report.kind === 'spawn')).toHaveLength(0)
    }
  })

  itHostRoute('refuses, with a sentence, a listed distribution whose name it will not hand to `wsl.exe`', async () => {
    // T-E3's edge, and the reason the guard is a name check and not a crash: a
    // registered name can begin with `-` -- which is the one shape that is
    // argument confusion, because `wsl.exe` may read it as its own flag -- and
    // `wsl.exe --list --quiet` lists it regardless. The console states that it
    // will not drive it rather than letting the wrapper's own guard throw an
    // exception out of an async read (which is the mutation this case exists
    // for: answer it here, and the case fails with an unhandled error instead of
    // a refusal).
    const arrangement = wslRoot({
      list: 'Ubuntu\r\n-sneaky\r\n',
      status: 'Default Distribution: Ubuntu\r\nDefault Version: 2\r\n\r\nWSL version: 2.6.1.0\r\n',
    })
    const resolution = await resolveInside(arrangement, { distro: '-sneaky' })
    expect(resolution.ok).toBe(false)
    if (resolution.ok) throw new Error('unreachable')
    // `no-distro` and not a fifth kind: this is its second shape, documented on
    // `BinaryRefusalKind` -- there is no distribution this console can drive by
    // that name, and the remedy is the same one the first shape drives.
    expect(resolution.kind).toBe('no-distro')
    expect(resolution.path).toBeNull()
    // The sentence names the name and the rule, so the operator can see what the
    // console will not do rather than only that something failed.
    expect(resolution.reason).toContain('"-sneaky"')
    expect(resolution.reason).toContain('listed by wsl.exe')
    expect(resolution.reason).toContain('begin with "-"')
    expect(arrangement.wsl.childCalls()).toBe(0)
    expect(arrangement.wsl.reports().filter((report) => report.kind === 'spawn')).toHaveLength(0)
  })

  itHostRoute('refuses with `no-fugaro-in-distro` when the distribution has no CLI in it', async () => {
    // What a shell says when the command is not there: status 127 and a
    // sentence. The classification is by the probe (T-C5), so this is the
    // vector the resolver has to read -- and the instruction it produces is
    // "install the CLI inside the distribution", which is not what the
    // no-binary page says.
    const arrangement = wslRoot(TWO_DISTROS)
    arrangement.wsl.stub.write({
      commands: { version: { code: 127, stderr: 'fugaro: command not found\n' } },
    })
    const resolution = await resolveInside(arrangement)
    expect(resolution.ok).toBe(false)
    if (resolution.ok) throw new Error('unreachable')
    expect(resolution.kind).toBe('no-fugaro-in-distro')
    expect(resolution.reason).toContain('command not found')
    expect(resolution.reason).toContain('"Ubuntu"')
  })

  itHostRoute('reports a CLI that is there and broken as the probe’s refusal, not as a missing one', async () => {
    // The distinction the four kinds exist for: a `fugaro` that is installed and
    // fails is **not** a `fugaro` that is missing, and a screen that said
    // "install it" would send the operator to install what they already have.
    const broken = wslRoot(TWO_DISTROS)
    broken.wsl.stub.write({ commands: { version: { code: 2, stderr: 'fugaro: the config is unreadable\n' } } })
    const failed = await resolveInside(broken)
    expect(failed.ok).toBe(false)
    if (failed.ok) throw new Error('unreachable')
    expect(failed.kind).toBe('no-binary')
    expect(failed.reason).toContain('the config is unreadable')

    // And the status alone is not the rule: 127 with the CLI's own sentence is
    // still the probe's refusal, because "not found" is a thing a CLI says about
    // a file it was asked to read.
    const ambiguous = wslRoot(TWO_DISTROS)
    ambiguous.wsl.stub.write({ commands: { version: { code: 127, stderr: 'fugaro: no config found\n' } } })
    const other = await resolveInside(ambiguous)
    expect(other.ok).toBe(false)
    if (other.ok) throw new Error('unreachable')
    expect(other.kind).toBe('no-binary')
  })

  itHostRoute('reads the handshake inside the distribution an installation names', async () => {
    // The startup read is the same route: on Windows there is no host `fugaro`
    // to find, so an installation that names a distribution is read inside it.
    const arrangement = wslRoot()
    const resolution = await resolveHandshakeBinary({
      installation: {
        distro: 'Ubuntu',
        binaryPath: '',
        checkout: arrangement.distroDirectory,
        target: { project: PROJECT },
      },
      wslPath: arrangement.wsl.binary,
      appEnv: {},
      directory: arrangement.host,
    })
    expect(resolution).toEqual({
      ok: true,
      path: FUGARO_BINARY_NAME,
      version: '1.4.2',
      source: 'configured',
    })
    const spawn = only(arrangement.wsl.reports().filter((report) => report.kind === 'spawn'))
    expect(spawn.argv.slice(0, 5)).toEqual(['-d', 'Ubuntu', '--cd', arrangement.distroDirectory, '-e'])
    expect(spawn.argv.slice(5, 7)).toEqual([WSL_SHELL_PROGRAM, WSL_SHELL_FLAG])
    // The handshake's argv is exactly `version` on this route too: no
    // `--project`, because `fugaro version` takes no flags at all -- and it is
    // inside the wrapper's script, which is what the child's own account below
    // confirms (T-F4).
    expect(spawn.wrapper).toContain(`exec '${FUGARO_BINARY_NAME}' 'version'`)
    expect(only(arrangement.wsl.children()).argv).toEqual(['version'])
  })

  itHostRoute('does not walk the host for an installation whose distribution has gone', async () => {
    // The handshake's ordinary rule is "an installation's binary is an override,
    // not a pin" -- it falls through to rule 4's walk when a stored path has
    // gone. On the WSL route there is nothing to fall through *to*: the walk is
    // a walk of the host, the host has no `fugaro` (T-C2), and answering from
    // another distribution would be another installation's numbers.
    const arrangement = wslRoot()
    const hostStub = installStub(join(arrangement.host, 'bin'), {
      commands: { version: { stdout: '9.9.9\n' } },
    })
    const resolution = await resolveHandshakeBinary({
      installation: {
        distro: 'Ubuntu-22.04',
        binaryPath: '',
        target: { project: PROJECT },
      },
      wslPath: arrangement.wsl.binary,
      appEnv: {},
      directory: arrangement.host,
      prefixes: [dirname(hostStub.binary)],
    })
    expect(resolution.ok).toBe(false)
    if (resolution.ok) throw new Error('unreachable')
    expect(resolution.kind).toBe('no-distro')
    // The host's `fugaro` was never asked: `resolveBinary` was not reached.
    expect(hostStub.calls()).toBe(0)
  })

  // SECURITY-SENSITIVE: the credential boundary, proved through `wsl.exe` rather
  // than around it (T-E1; F18, F19, F21, F22; decision D5(a)).
  //
  // **The claim, in one sentence:** nothing the console's own environment holds
  // reaches the process inside the distribution except the eleven
  // `CHILD_ENV_KEYS` this route carries -- `CHILD_ENV_KEYS` is twelve, and
  // `FUGARO_LICENCE_KEY` is the one this route never writes, whatever the
  // installation holds, because the empty share list below would drop it anyway
  // (S2.7; the CLI inside the distribution reads its own key file instead) --
  // and the only keys beside them on the way to `wsl.exe` are the two words this
  // console writes itself -- the empty `WSLENV` the route states (T-E2) and
  // `WSL_UTF8=1` (T-F2). Neither is read from anywhere: they are constants, and
  // `WSLENV` empty is what keeps them on the near side.
  //
  // **Why it is asserted here and not read off the plan.** A test that inspected
  // `plan.env` would be asserting that the console is self-consistent. The fake
  // reports what each hop *received*: the `wsl.exe` hop's own environment (what
  // the console handed it) and the `fugaro` hop's (what the Linux side got), and
  // those are the two accounts an operator's machine could be wrong about.
  //
  // **The mutations this case catches**, each one a plausible edit:
  //   1. `...process.env` merged into `childEnvironment` -- the sentinels are in
  //      this *test process's* environment, so they appear in the `wsl.exe`
  //      hop's own report and the case fails by naming them;
  //   2. the same merge done from `appEnv` -- the sentinels are in the `appEnv`
  //      handed over too, so that half is covered by the same assertions;
  //   3. the allow-list widened (a key added to `CHILD_ENV_KEYS`) -- the `wsl.exe`
  //      hop's key set is pinned exactly;
  //   4. `WSLENV` forwarded from the host rather than written empty -- the
  //      near-side assertion on its value fails -- or a word of the operator's
  //      added beside it, which the pinned key set catches;
  //   5. the double forwarding its own environment to the child -- the child
  //      hop's key set is pinned exactly, and `test/unit/wslstub.test.ts` holds
  //      that half of the double's contract on its own.
  itHostRoute('hands the distribution exactly CHILD_ENV_KEYS, with this process’s credentials planted', async () => {
    // The planted credentials are *names*, and the values are inert strings that
    // match no credential shape (the rule `test/unit/secret-hygiene.test.ts`
    // enforces over this tree). They stand in for everything the console's
    // environment holds and the distribution must not see.
    const PLANTED: Readonly<Record<string, string>> = {
      AWS_SECRET_ACCESS_KEY: 'planted-not-a-real-key',
      GITHUB_TOKEN: 'planted-not-a-real-token',
      GOOGLE_APPLICATION_CREDENTIALS: 'C:\\Users\\dimi\\.config\\gcloud\\planted.json',
      // The console's own environment may hold a key (`FUGARO_LICENCE_KEY`), and
      // the store -- not this variable -- is the only source a child's key can
      // come from: the environment the app was started with is skipped exactly
      // as `PATH` is (`src/main/spawn.ts`). On this route it is skipped twice
      // over, because no key is written at all (S2.7).
      [LICENCE_KEY_VAR]: 'planted-not-a-real-licence-key',
    }
    for (const [name, value] of Object.entries(PLANTED)) vi.stubEnv(name, value)
    vi.stubEnv('PATH', WINDOWS_PATH)

    // The environment the app hands the console: this process's own (the
    // sentinels included) plus the keys spelled as a Windows host would spell
    // them. All of them are present, so "exactly these keys" is a literal claim
    // here and not a claim about whichever keys this machine happens to have.
    const appEnv: Readonly<Record<string, string | undefined>> = {
      ...process.env,
      ...PLANTED,
      PATH: WINDOWS_PATH,
      HOME: 'C:\\Users\\dimi',
      TMPDIR: 'C:\\Users\\dimi\\AppData\\Local\\Temp',
      LANG: 'en_US.UTF-8',
      LC_ALL: 'en_US.UTF-8',
      XDG_CONFIG_HOME: 'C:\\Users\\dimi\\.config',
      XDG_CACHE_HOME: 'C:\\Users\\dimi\\.cache',
      XDG_DATA_HOME: 'C:\\Users\\dimi\\.local\\share',
      XDG_STATE_HOME: 'C:\\Users\\dimi\\.local\\state',
      XDG_RUNTIME_DIR: 'C:\\Users\\dimi\\run',
    }

    const arrangement = wslRoot()
    const resolution = await resolveInstalledBinary({
      binaryPath: '',
      distro: 'Ubuntu',
      wslDirectory: arrangement.distroDirectory,
      wslPath: arrangement.wsl.binary,
      appEnv,
      directory: arrangement.host,
      target: { project: PROJECT },
    })
    expect(resolution.ok).toBe(true)

    // macOS adds __CF_USER_TEXT_ENCODING to every process it starts (as
    // elsewhere in this file): the platform's own key, named rather than waved
    // through so any other addition still fails.
    const platformKeys = process.platform === 'darwin' ? ['__CF_USER_TEXT_ENCODING'] : []

    // The near side: what `wsl.exe` was handed. The `CHILD_ENV_KEYS` this route
    // carries -- the twelve less the licence key, and less `FUGARO_PROJECT`,
    // because this child is the handshake's `version`, a row that takes no
    // `--project` and is therefore told no project (`childEnvironment`) -- plus
    // the two keys this route writes itself: `WSLENV` empty (T-E2) and
    // `WSL_UTF8=1` (T-F2, and on the CLI's own call since the review of
    // `#981`). And nothing else, sentinels included.
    const hop = only(arrangement.wsl.reports().filter((report) => report.kind === 'spawn'))
    expect(hop.envKeys.filter((key) => !platformKeys.includes(key)).sort()).toEqual(
      [...CHILD_KEYS_WITHOUT_A_KEY_OR_PROJECT, WSLENV_KEY, WSL_UTF8_VAR].sort(),
    )
    expect(hop.env[WSLENV_KEY]).toBe('')
    expect(hop.env[WSL_UTF8_VAR]).toBe(WSL_UTF8_VALUE)
    // The `PATH` the console hands `wsl.exe` is the **child's** -- Linux's --
    // even though the process that receives it is a Windows one, because it is
    // the environment the distribution's process is built from (F5, T-A2). The
    // Windows-shaped `PATH` this test put in the app's own environment is
    // nowhere in it.
    expect(hop.path).toBe(childPath(FUGARO_BINARY_NAME, 'win32'))
    expect(hop.path).not.toContain('C:\\')
    for (const [name, value] of Object.entries(PLANTED)) {
      expect(hop.envKeys, name).not.toContain(name)
      expect(hop.env[name], name).toBeUndefined()
      // ...and the value is nowhere in the environment either, which is what a
      // key-by-key check would miss if the name were respelled.
      expect(Object.values(hop.env), name).not.toContain(value)
    }
    // The share list is `wsl.exe`'s: it is not one of the variables the child
    // inside the distribution receives, so the double does not hand it over.
    expect(Object.keys(hop.childEnv)).not.toContain(WSLENV_KEY)

    // The far side: what the Linux process got. Exactly the ten this route
    // carries -- the distribution's own `PATH`, the allow-list's values less
    // `FUGARO_PROJECT` (the row is the handshake's, as above), and nothing
    // else.
    //
    // Part F carries the CLI in `sh -c` (T-F4), and a POSIX shell sets `PWD`
    // and `SHLVL` in the environment of what it `exec`s. Those two are the
    // shell's own bookkeeping, not anything the console or the host handed
    // over, so they are named here -- exactly two, and with their values held to
    // what a shell writes -- rather than waved through.
    const child = only(arrangement.wsl.children())
    const shellKeys = ['PWD', 'SHLVL']
    const childKeys = child.envKeys.filter((key) => !platformKeys.includes(key) && !shellKeys.includes(key))
    expect(childKeys.sort()).toEqual([...CHILD_KEYS_WITHOUT_A_KEY_OR_PROJECT].sort())
    expect(child.env['PWD'] ?? '/').toMatch(/^\//)
    expect(child.env['SHLVL'] ?? '1').toMatch(/^[0-9]+$/)
    // The distribution's own `PATH`, with the double's stand-in for the
    // directory the CLI is installed in at its head (the wrapper's `exec fugaro`
    // resolves through it, `WRAPPER_PATH` in the double) -- and nothing of the
    // host's.
    expect(child.env['PATH']).toBe(`${arrangement.wsl.stub.directory}:${DISTRO_PATH}`)
    expect(child.env['PATH']).not.toContain('C:\\')
    expect(child.env[WSLENV_KEY]).toBeUndefined()
    // The filter is a filter and not an empty environment: the allow-listed
    // values did arrive, spelled as the Windows host spells them.
    expect(child.env['HOME']).toBe('C:\\Users\\dimi')
    // ...and the one allow-listed key this child does not get is the project's.
    // The handshake's row takes no `--project`, so neither its argv nor its
    // environment names an installation (`childEnvironment`), while the target
    // it was resolved with still names one: that is the spawn log's field and
    // the installation's own identity, not something the child is told.
    expect(child.env['FUGARO_PROJECT']).toBeUndefined()
    for (const [name, value] of Object.entries(PLANTED)) {
      expect(child.envKeys, name).not.toContain(name)
      expect(child.env[name], name).toBeUndefined()
      expect(Object.values(child.env), name).not.toContain(value)
    }
  })
})

describe('the spelling each side gets (Part D, T-D3, D3(a))', () => {
  // D3(a): **one thing, one spelling, said out loud.** A path the console
  // *states* or *passes into the distribution* is the distribution's Linux
  // spelling; the UNC spelling (`wslUncPath`) exists only where Windows opens a
  // path itself. T-A2's fake refuses a Windows spelling in `--cd` by name, and
  // the refusals below happen before any process exists -- so the failure names
  // the rule rather than arriving as an `ENOENT` from inside a distribution.
  const UBUNTU: WslRoute = { distro: 'Ubuntu', directory: '/home/dimi/src' }

  it('refuses a project name the distribution’s shell would read as syntax', () => {
    // The carry-over from Part C's review, and the reason it binds this part:
    // the CLI runs through the distribution's own shell, so every word after
    // `--` that is not a fixed constant is shell syntax until it is proved
    // otherwise. A project named `$(touch x)` must never reach a shell.
    const hostile = ['$(touch x)', '`touch x`', 'a;rm -rf /', 'a|b', 'a&b', 'a>b', "a'b"]
    for (const project of hostile) {
      expect(() => planFor('budget.show', {}, safeContext({ project, wsl: UBUNTU })), project).toThrow(
        /shell/,
      )
    }
    // A newline never gets as far as the shell check: it is refused as a name
    // before the argv is built. The rule is "refused", and this is the other
    // reader of it -- what matters is that it is not passed on.
    expect(() => planFor('budget.show', {}, safeContext({ project: 'a\nb', wsl: UBUNTU }))).toThrow(
      /not a value this console will pass/,
    )
    // ...and the same word is refused in every other value too, by whichever
    // reader sees it first: an argument's own value check, or this one. What
    // matters is that it is refused, and that both sentences exist.
    expect(() =>
      planFor('budget.show', { repo: 'acme/$(touch x)' }, safeContext({ wsl: UBUNTU })),
    ).toThrow(/not a value this console will pass|shell/)
  })

  it('builds the plan for a safe word, so the refusal is a filter and not a wall', () => {
    // The other direction of the red step: a project name inside the alphabet
    // still plans, and its Linux directory is what the wrapper names.
    const plan = planFor('budget.show', {}, safeContext({ project: 'acme-widgets', wsl: UBUNTU }))
    expect([...plan.argv]).toEqual([FUGARO_BINARY_NAME, 'budget', 'show', '--json', '--project', 'acme-widgets'])
    expect([...plan.prefix]).toEqual(['-d', 'Ubuntu', '--cd', '/home/dimi/src', '-e'])
  })

  it('refuses a Windows spelling rather than the directory the distribution has', () => {
    // D3(a) from the other side: a `C:\...` spelling in the wrapper's `--cd` is
    // a directory that does not exist inside the distribution. The console
    // refuses it rather than translating it here -- the translation is
    // `wslpath`'s (T-D2), and a path this function composed would be right for
    // `C:` and wrong for every custom mount (D4(b)).
    expect(() =>
      planFor('budget.show', {}, safeContext({ wsl: { distro: 'Ubuntu', directory: 'C:\\Users\\dimi\\src' } })),
    ).toThrow(/Windows spelling/)
    // ...and the config path is the same rule: it is passed *into* the
    // distribution, so it is the distribution's spelling.
    expect(() =>
      planFor(
        'budget.show',
        {},
        safeContext({
          configPath: 'C:\\Users\\dimi\\.config\\fugaro\\config.yaml',
          wsl: UBUNTU,
        }),
      ),
    ).toThrow(/Windows spelling/)
    // With the distribution's spelling both are passed through verbatim.
    const plan = planFor(
      'budget.show',
      {},
      safeContext({ configPath: '/home/dimi/.config/fugaro/config.yaml', wsl: UBUNTU }),
    )
    expect([...plan.argv]).toContain('/home/dimi/.config/fugaro/config.yaml')
  })

  it('refuses a distribution name that is not a name, before anything runs', () => {
    // The name decides **where the shell runs**, and it arrives from a document
    // (D2(a)); `planFor` is the last place it is still a string, and this is
    // what "planFor checks the distro itself" means for a function that starts
    // no process.
    for (const distro of ['Ubuntu; touch /tmp/x', 'Ubuntu\n', 'a b', '-Ubuntu', '', 'Ubuntu$(id)']) {
      expect(() => planFor('budget.show', {}, safeContext({ wsl: { distro, directory: '/home/dimi/src' } })), distro).toThrow(
        /WSL distribution name|shell/,
      )
    }
    // A name inside the alphabet plans: `Ubuntu-22.04` and `Ubuntu_2` are real
    // distribution names, and a check that refused them would refuse the machine.
    for (const distro of ['Ubuntu', 'Ubuntu-22.04', 'Ubuntu_2', 'kali.rolling']) {
      expect(() =>
        planFor('budget.show', {}, safeContext({ wsl: { distro, directory: '/home/dimi/src' } })),
      ).not.toThrow()
    }
  })

  it('is the only spelling Windows needs, and it is only for Windows opening a path', () => {
    // `wslUncPath` is the one place a Windows spelling is *produced*, and it
    // exists for the paths Windows itself opens -- never for a word the console
    // states or passes into the distribution.
    expect(wslUncPath('Ubuntu', '/home/dimi/src')).toBe('\\\\wsl.localhost\\Ubuntu\\home\\dimi\\src')
    expect(wslUncPath('Ubuntu-22.04', '/home/dimi/.local/share/fugaro')).toBe(
      '\\\\wsl.localhost\\Ubuntu-22.04\\home\\dimi\\.local\\share\\fugaro',
    )
    expect(wslUncPath('Ubuntu', '/')).toBe('\\\\wsl.localhost\\Ubuntu\\')
  })

  it('quotes a word for a POSIX shell, and refuses the one it cannot quote', () => {
    // `shellQuoteWord` is Part F's, exported now so that the `sh -c` wrapper
    // quotes rather than concatenates. Until then the WSL route **refuses** a
    // dangerous word (above), which is the safe half of the same rule.
    expect(shellQuoteWord('fugaro')).toBe("'fugaro'")
    expect(shellQuoteWord('a b')).toBe("'a b'")
    expect(shellQuoteWord("a'b")).toBe("'a'\\''b'")
    expect(shellQuoteWord('$(touch x)')).toBe("'$(touch x)'")
    // A NUL cannot be passed to a process at all, so there is nothing to quote:
    // a quote that dropped it would hand the child a different word.
    expect(() => shellQuoteWord('a\u0000b')).toThrow()
  })
})

describe('the reader', () => {
  it.each([
    ['{"kind":"live","day":"2026-01-01"}', 'document'],
    ['  {"kind":"live"}  ', 'document'],
    ['{"kind":"live"}\r', 'document'],
    ['no budget backend: showing run records only', 'notice'],
    ['[]', 'notice'],
    ['"a string"', 'notice'],
    ['42', 'notice'],
    ['null', 'notice'],
    ['{"kind":"live"', 'notice'],
    ['', 'empty'],
    ['   ', 'empty'],
  ])('decodes %j as %s', (line, kind) => {
    expect(decodeFeedLine(line).kind).toBe(kind)
  })

  it('skips a degraded-mode sentence rather than failing the read', async () => {
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const frames: string[] = []
    const notices: string[] = []
    startSidecar(plan, {
      onFrame: (frame) => frames.push(JSON.stringify(frame.document)),
      onNotice: (notice) => notices.push(notice.text),
      onRestart: () => undefined,
      onEnded: () => undefined,
    }, { spawner: () => child, timers: manualTimers() })

    child.emitStdout('no budget backend: showing run records only\n')
    child.emitStdout('{"schema":1,"day":"2026-01-01"}\n')
    expect(notices).toEqual(['no budget backend: showing run records only'])
    expect(frames).toEqual(['{"schema":1,"day":"2026-01-01"}'])
  })

  it('joins a document split across two reads into one', () => {
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const frames: unknown[] = []
    startSidecar(plan, {
      onFrame: (frame) => frames.push(frame.document),
      onNotice: () => undefined,
      onRestart: () => undefined,
      onEnded: () => undefined,
    }, { spawner: () => child, timers: manualTimers() })
    child.emitStdout('{"schema":1,')
    expect(frames).toHaveLength(0)
    child.emitStdout('"day":"2026-01-01"}\n')
    expect(frames).toHaveLength(1)
  })

  it('stamps each document with the console’s clock and counts them', () => {
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const frames: { sequence: number; receivedAt: string; day: string | null; rolled: boolean }[] = []
    startSidecar(plan, {
      onFrame: (frame) => frames.push(frame),
      onNotice: () => undefined,
      onRestart: () => undefined,
      onEnded: () => undefined,
    }, {
      spawner: () => child,
      timers: manualTimers(),
      clock: () => new Date('2026-01-02T00:00:01Z'),
    })
    child.emitStdout('{"day":"2026-01-02"}\n{"day":"2026-01-02"}\n')
    expect(frames.map((frame) => frame.sequence)).toEqual([1, 2])
    expect(frames[0]?.receivedAt).toBe('2026-01-02T00:00:01Z')
  })

  it('marks the UTC-midnight rollover as a gap, not as a zero', () => {
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const frames: { day: string | null; rolled: boolean }[] = []
    startSidecar(plan, {
      onFrame: (frame) => frames.push(frame),
      onNotice: () => undefined,
      onRestart: () => undefined,
      onEnded: () => undefined,
    }, { spawner: () => child, timers: manualTimers() })
    child.emitStdout('{"day":"2026-01-01"}\n')
    child.emitStdout('{"day":"2026-01-02"}\n')
    expect(frames.map((frame) => ({ day: frame.day, rolled: frame.rolled }))).toEqual([
      { day: '2026-01-01', rolled: false },
      { day: '2026-01-02', rolled: true },
    ])
  })
})

describe('the supervisor', () => {
  it('restarts a child that dies, with the CLI’s own backoff, and tells the UI', () => {
    const plan = planFor('live.watch', {}, safeContext())
    const timers = manualTimers()
    const children = [scriptedChild(), scriptedChild()]
    let index = 0
    const frames: unknown[] = []
    const restarts: { attempt: number; delayMs: number }[] = []
    startSidecar(plan, {
      onFrame: (frame) => frames.push(frame.document),
      onNotice: () => undefined,
      onRestart: (restart) => restarts.push({ attempt: restart.attempt, delayMs: restart.delayMs }),
      onEnded: () => undefined,
    }, {
      spawner: () => {
        const child = children[index]
        index += 1
        if (child === undefined) throw new Error('the supervisor spawned more children than the test scripted')
        return child
      },
      timers,
    })

    children[0]?.emitStdout('{"day":"2026-01-01"}\n')
    children[0]?.exit(0, null)
    expect(restarts).toEqual([{ attempt: 1, delayMs: DEFAULT_BACKOFF.minMs }])
    expect(timers.pending()).toBe(1)

    timers.fire()
    children[1]?.emitStdout('{"day":"2026-01-01"}\n')
    expect(frames).toHaveLength(2)
  })

  it('doubles the backoff per attempt and stops at the maximum', () => {
    const backoff = { minMs: 1000, maxMs: 30_000 }
    const delay = (attempt: number): number => {
      const decision = restartDecision({ code: 0, signal: null, stopped: false, attempt, backoff })
      return decision.restart ? decision.delayMs : -1
    }
    expect([0, 1, 2, 3, 4, 5, 6, 7, 8].map(delay)).toEqual([
      1000, 2000, 4000, 8000, 16_000, 30_000, 30_000, 30_000, 30_000,
    ])
  })

  it('reads a child to its close, so a last frame is not dropped and a last sentence is not missed', () => {
    // The streaming half of the same defect: `watch`'s final frame can arrive
    // after the child is reaped, and a supervisor that decided on `exit` would
    // both drop that frame and read an empty stderr into the sentence it gives
    // the screen. With the supervisor settling on `exit`, `ends` is non-empty
    // before the `close` below and `frames` has one entry rather than two.
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const frames: string[] = []
    const ends: { reason: string; sentence: string | null }[] = []
    startSidecar(plan, {
      onFrame: (frame) => frames.push(JSON.stringify(frame.document)),
      onNotice: () => undefined,
      onRestart: () => undefined,
      onEnded: (end) => ends.push({ reason: end.reason, sentence: end.sentence }),
    }, { spawner: () => child, timers: manualTimers() })

    child.emitStdout('{"day":"2026-01-01"}\n')
    child.exitWithoutClose(1, null)
    expect(ends).toHaveLength(0)
    child.emitStdout('{"day":"2026-01-02"}\n')
    child.emitStderr('fugaro: this checkout belongs to project acme; --project says fugaro\n')
    child.close(1, null)

    expect(frames).toEqual(['{"day":"2026-01-01"}', '{"day":"2026-01-02"}'])
    expect(ends).toEqual([
      { reason: 'refused', sentence: 'this checkout belongs to project acme; --project says fugaro' },
    ])
  })

  it('does not restart after a refusal, and keeps the CLI’s sentence', () => {
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const restarts: unknown[] = []
    const ends: { reason: string; sentence: string | null; spawns: number }[] = []
    startSidecar(plan, {
      onFrame: () => undefined,
      onNotice: () => undefined,
      onRestart: (restart) => restarts.push(restart),
      onEnded: (end) => ends.push({ reason: end.reason, sentence: end.sentence, spawns: end.spawns }),
    }, { spawner: () => child, timers: manualTimers() })

    child.emitStderr('fugaro: this checkout belongs to project acme; --project says fugaro\n')
    child.exit(1, null)
    expect(restarts).toHaveLength(0)
    expect(ends).toEqual([
      { reason: 'refused', sentence: 'this checkout belongs to project acme; --project says fugaro', spawns: 1 },
    ])
  })

  it('treats a signal as the ordinary end of a feed: it restarts', () => {
    // Task 0.2 section 10.4: a closed stdout is a SIGPIPE on the next write, and
    // os.ProcessState reports a signal and not an exit code. Reading that as a
    // CLI error is the defect this test exists for.
    const decision = restartDecision({ code: null, signal: 'SIGPIPE', stopped: false, attempt: 0, backoff: DEFAULT_BACKOFF })
    expect(decision).toEqual({ restart: true, attempt: 1, delayMs: 1000 })
    expect(restartDecision({ code: null, signal: 'SIGTERM', stopped: false, attempt: 2, backoff: DEFAULT_BACKOFF })).toEqual({
      restart: true,
      attempt: 3,
      delayMs: 4000,
    })
  })

  it('stops restarting once the console has stopped it', () => {
    expect(restartDecision({ code: 0, signal: null, stopped: true, attempt: 0, backoff: DEFAULT_BACKOFF })).toEqual({
      restart: false,
      reason: 'stopped',
    })
  })

  it('answers a second stop with the same promise, and settles both', async () => {
    // `LiveFeed.stop()` and `CliSource.close()` both reach this, and a caller
    // that stops a feed and then closes the source without awaiting the first
    // call must not be left holding a promise nothing will ever settle. The
    // child is still alive when the second call arrives -- the *pending* case,
    // which is the one a cached resolver loses.
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const timers = manualTimers()
    const sidecar = startSidecar(
      plan,
      { onFrame: () => undefined, onNotice: () => undefined, onRestart: () => undefined, onEnded: () => undefined },
      { spawner: () => child, timers },
    )

    const first = sidecar.stop()
    const second = sidecar.stop()
    expect(second).toBe(first)
    // One SIGTERM and one grace timer, not two: the second call joins the stop
    // that is already happening rather than starting a second one.
    expect(child.killed).toEqual(['SIGTERM'])
    expect(timers.pending()).toBe(1)

    child.exit(null, 'SIGTERM')
    const end = await first
    expect(end).toEqual({ reason: 'stopped', code: null, signal: 'SIGTERM', sentence: null, spawns: 1 })
    await expect(second).resolves.toBe(end)
  })

  it('settles `stop()` when the child exits but its stdout is never closed', async () => {
    // A grandchild (or a shim) that inherited the pipe keeps stdout open after
    // the child is reaped, so `close` never comes. Without a backstop after
    // `exit`, `stop()` -- and with it `CliSource.close()` and app quit -- hung.
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const timers = manualTimers()
    const ended: string[] = []
    const sidecar = startSidecar(
      plan,
      { onFrame: () => undefined, onNotice: () => undefined, onRestart: () => undefined, onEnded: (end) => ended.push(end.reason) },
      { spawner: () => child, timers },
    )
    const stopping = sidecar.stop()
    child.exitWithoutClose(null, 'SIGTERM')
    timers.fire()
    const end = await Promise.race([stopping, new Promise<'hung'>((resolve) => setTimeout(() => resolve('hung'), 200))])
    expect(end).toEqual({ reason: 'stopped', code: null, signal: 'SIGTERM', sentence: null, spawns: 1 })
    expect(ended).toEqual(['stopped'])
    expect(child.destroyed).toEqual(['stdout', 'stderr'])
    // A late `close` once the grandchild lets go changes nothing.
    child.close(null, 'SIGTERM')
    expect(ended).toEqual(['stopped'])
  })

  it('decides on `exit` after the grace when `close` never comes, without stopping', () => {
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const timers = manualTimers()
    const ended: string[] = []
    startSidecar(
      plan,
      { onFrame: () => undefined, onNotice: () => undefined, onRestart: () => undefined, onEnded: (end) => ended.push(end.reason) },
      { spawner: () => child, timers },
    )
    child.emitStderr('Error: refused\n')
    child.exitWithoutClose(1, null)
    expect(ended).toEqual([])
    timers.fire()
    expect(ended).toEqual(['refused'])
  })

  itHostRoute('stops a binary that never answers `version` instead of abandoning it', async () => {
    // The one stop path in this module that used to walk away: `withTimeout`
    // resolved its race and left the child running, reparented to init when the
    // app quits, with its stdout still draining into a promise nobody awaits.
    const stub = installStub(freshDirectory(), { commands: { version: { hold: true } } })
    // A directory that exists: `safeContext`'s default cwd is a checkout path
    // that is only real on the machine the console ships to.
    const plan = planFor('cli.version', {}, safeContext({ binaryPath: stub.binary, directory: freshDirectory() }))
    // The deadline is a manual timer fired once the stub has reported -- after
    // its SIGTERM handler is installed -- so the test does not depend on how
    // long Node takes to start on this machine (a 50 ms deadline is shorter
    // than that on a laptop, and the child was killed before it could report).
    const timers = manualTimers()
    const pending = probeVersion(plan, { timers, shutdownGraceMs: 50 })
    await waitFor(() => stub.calls() === 1)
    timers.fire()
    const probe = await pending
    // The probe's whole answer: the status and the child's own words are `null`
    // here, because a deadline is the console's own reason and there was no
    // exit to read (T-C5's `said` is what a shell's miss is classified by).
    expect(probe).toEqual({
      ok: false,
      code: null,
      said: null,
      // The sentence is the read's own, spelled where every other timeout in
      // this module is spelled (`runToCompletion`'s deadline), so a probe and a
      // read say the same thing about the same deadline.
      reason: `fugaro version did not finish within ${String(VERSION_TIMEOUT_MS / 1000)}s`,
      // The host route: there is no wrapper, so there is no
      // "did a child inside the distribution start" question to answer (T-F1).
      wrapperStarted: null,
    })
    await waitFor(() => stub.kills().length === 1)
    expect(stub.kills()[0]?.signal).toBe('SIGTERM')
    expect(stub.kills()[0]?.argv).toContain('version')
  })

  it('carries the WSL residual and the wrapper fact through a probe timeout', async () => {
    // The installations list is exactly where a cold-starting distribution is
    // probed: `VERSION_TIMEOUT_MS` is five seconds and a first `wsl.exe` call
    // can take longer than that (U15). When it does, the probe must not read as
    // an ordinary host timeout -- a `fugaro` may have been left running inside
    // the distribution, and the sentence that says so is the one the read
    // computed when it refused. A probe that rebuilt its own sentence here
    // ("the binary did not answer `version` in time", with `wrapperStarted:
    // null`) threw both facts away, and this is the one caller-facing path
    // where they exist.
    const directory = freshDirectory()
    const plan = planFor('cli.version', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const child = scriptedChild()
    const timers = manualTimers()
    const pending = probeVersion(plan, { spawner: () => child, timers, shutdownGraceMs: 50 })
    timers.fire()
    // Nothing was ever printed: the distribution was still starting, so the
    // pid never came. The refusal waits for the grace and then states the
    // window.
    timers.fire()
    const probe = await pending
    expect(probe.ok).toBe(false)
    if (probe.ok) return
    expect(probe.reason).toContain('did not finish within')
    expect(probe.reason).toContain('may still be running')
    // ...and the WSL-route timeout is not a host one: no marker was seen, so no
    // child inside the distribution ever started (T-F1, F26).
    expect(probe.wrapperStarted).toBe(false)
    expect(probe.code).toBeNull()
    expect(probe.said).toBeNull()

    // With the wrapper's line on stderr the same probe is the same refusal
    // without the window: the console named the process, and the stop went out.
    const reported = scriptedChild()
    const calls: string[][] = []
    const secondTimers = manualTimers()
    const second = probeVersion(plan, {
      spawner: ((command: string, args: readonly string[]) => {
        calls.push([command, ...args])
        return reported
      }) as ChildSpawner,
      timers: secondTimers,
      shutdownGraceMs: 50,
    })
    reported.emitStderr(`${wrapperMarkerOf(plan)} 4321\n`)
    secondTimers.fire()
    secondTimers.fire()
    const secondProbe = await second
    expect(secondProbe.ok).toBe(false)
    if (secondProbe.ok) return
    expect(secondProbe.reason).not.toContain('may still be running')
    expect(secondProbe.wrapperStarted).toBe(true)
    expect(calls[1]).toEqual(['/usr/bin/wsl.exe', '-d', 'Ubuntu', '-e', 'sh', '-c', 'kill -TERM 4321'])
  })

  itHostRoute('stops a long-lived child with SIGTERM and reports the stop', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: { version: { stdout: '1.4.2\n' }, watch: { lines: ['{"day":"2026-01-01"}'], hold: true } },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const feed = source.subscribeLive({})
    const first = await feed.current()
    expect(first.day).toBe('2026-01-01')
    let ended: { reason: string } | null = null
    feed.onEnded((end) => {
      ended = { reason: end.reason }
    })
    await feed.stop()
    await waitFor(() => ended !== null)
    expect(ended).toEqual({ reason: 'stopped' })
    await source.close()
  })

  itHostRoute('tells a screen why the feed ended when the CLI refuses', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        watch: { stderr: 'fugaro: no project selected\n', code: 1 },
      },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const feed = source.subscribeLive({})
    await expect(feed.current()).rejects.toThrow(/no project selected/)
    await source.close()
  })

  itHostRoute('answers current() with the frame it already has, without spawning again', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: { version: { stdout: '1.4.2\n' }, watch: { lines: ['{"day":"2026-01-01"}'], hold: true } },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const feed = source.subscribeLive({})
    await feed.current()
    const spawnsBefore = stub.reports().filter((report) => report.argv[0] === 'watch').length
    await feed.current()
    expect(stub.reports().filter((report) => report.argv[0] === 'watch')).toHaveLength(spawnsBefore)
    await source.close()
  })

  itHostRoute('surfaces a degraded-mode sentence next to the document it accompanies', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        watch: {
          lines: ['no budget backend: showing run records only', '{"day":"2026-01-01"}'],
          hold: true,
        },
      },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const feed = source.subscribeLive({})
    const snapshot = await feed.current()
    expect(snapshot.notices.map((notice) => notice.text)).toEqual(['no budget backend: showing run records only'])
    await source.close()
  })
})

/**
 * The live subscription's idempotency. It is load-bearing rather than an
 * optimisation: Task 1.2's surface is `invoke`-only, so a screen reaches
 * `live.watch` once per poll, and an implementation that built a stream per
 * call would leave one `fugaro watch` child -- against the operator's own
 * project -- per poll, none of them stopped until `close()`.
 *
 * Every count of children here is read from the stub's *own* report file, and
 * every one is read through `waitFor`: the child writes its line from its own
 * process, so a count read synchronously after a `subscribeLive` is a count of
 * the spawns that had landed, not of the spawns that happened.
 */
describe('the one-shot read', () => {
  const plan = (): SpawnPlan => planFor('budget.show', {}, safeContext())
  const scriptedSpawner = (child: ReturnType<typeof scriptedChild>): ChildSpawner => () => child

  it('stops a read that never finishes, and says so, instead of waiting forever', async () => {
    // Only the version handshake had a deadline; a `budget show` whose child
    // hung would leave a screen waiting and a process running until quit.
    const child = scriptedChild()
    const timers = manualTimers()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers, timeoutMs: 30_000, shutdownGraceMs: 2000 })
    expect(timers.pending()).toBe(1)
    timers.fire()
    await expect(read).rejects.toThrow(/did not finish within 30s/)
    expect(child.killed).toEqual(['SIGTERM'])
    // ...and a child that ignores SIGTERM gets SIGKILL after the grace period.
    timers.fire()
    expect(child.killed).toEqual(['SIGTERM', 'SIGKILL'])
  })

  it('gives every one-shot read a deadline by default', async () => {
    const child = scriptedChild()
    const timers = manualTimers()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers })
    expect(timers.pending()).toBe(1)
    child.exit(0, null)
    await expect(read).resolves.toMatchObject({ code: 0 })
    // The deadline is cleared once the child has exited: nothing fires later.
    expect(timers.pending()).toBe(0)
  })

  it('stops a read whose stdout outgrows the cap, rather than buffering it all', async () => {
    const child = scriptedChild()
    const timers = manualTimers()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers, maxStdoutLength: 16 })
    child.emitStdout('{"a":"0123456789')
    child.emitStdout('0123456789"}\n')
    await expect(read).rejects.toThrow(/more than 16 characters/)
    expect(child.killed).toEqual(['SIGTERM'])
  })

  it('bounds stderr as well', async () => {
    const child = scriptedChild()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers: manualTimers(), maxStderrBytes: 8 })
    child.emitStderr('x'.repeat(100))
    child.exit(1, null)
    expect((await read).stderr.length).toBeLessThanOrEqual(8)
  })

  it('settles on close, so a chunk that arrives after exit is in the value', async () => {
    // Node fires `exit` when the child is reaped, and its stdio may still have
    // bytes on the way at that moment: a reader that settled on `exit` would
    // hand back `{"a":` -- a torn document that the screen then refuses, or a
    // version line with its last character missing, which the handshake would
    // read as a skew it is not. This is the mutation the review found untested:
    // with `runToCompletion` settling on `exit`, the value below is `{"a":`.
    const child = scriptedChild()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers: manualTimers() })
    child.emitStdout('{"a":')
    child.exitWithoutClose(0, null)
    child.emitStdout('1}')
    child.close(0, null)
    await expect(read).resolves.toMatchObject({ code: 0, stdout: '{"a":1}' })
  })

  it('refuses a read whose streams never close, rather than returning a torn value', async () => {
    // The other side of settling on `close`: a pipe something else still holds
    // open past the child's exit is not a value to hand a screen. The deadline
    // is what answers it, and it answers by refusing -- never by resolving with
    // the bytes that had arrived.
    const child = scriptedChild()
    const timers = manualTimers()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers, timeoutMs: 30_000 })
    child.emitStdout('{"a":')
    child.exitWithoutClose(0, null)
    timers.fire()
    await expect(read).rejects.toThrow(/did not finish within 30s/)
  })

  it('keeps a whole character when the stderr bound cuts beside a surrogate pair', async () => {
    // `boundAppend` keeps the tail, so its cut can land between the two halves
    // of a pair: half of `🚀` is a lone surrogate, and `cliSentence` copies
    // that text into a screen's refusal.
    const child = scriptedChild()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers: manualTimers(), maxStderrBytes: 3 })
    child.emitStderr('x🚀y')
    child.exit(1, null)
    // The cut falls on the pair's first half, which is kept whole: '🚀y'.
    expect((await read).stderr).toBe('🚀y')
  })

  it('never leaves a lone surrogate in bounded stderr', async () => {
    const child = scriptedChild()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers: manualTimers(), maxStderrBytes: 2 })
    child.emitStderr('x🚀y')
    child.exit(1, null)
    const { stderr } = await read
    // The cut would land on the pair's *second* half, which is dropped: 'y'.
    expect(stderr).toBe('y')
    expect(stderr).not.toMatch(/^[\uDC00-\uDFFF]/)
  })

  it('decodes a UTF-8 character split across two chunks as one character', async () => {
    // `chunk.toString()` on each half of a split `€` (E2 82 AC) is two U+FFFD.
    const child = scriptedChild()
    const read = runToCompletion(plan(), { spawner: scriptedSpawner(child), timers: manualTimers() })
    const euro = Buffer.from('{"v":"€"}\n', 'utf8')
    child.emitStdout(euro.subarray(0, 7))
    child.emitStdout(euro.subarray(7))
    child.emitStderr(Buffer.from('é', 'utf8').subarray(0, 1))
    child.emitStderr(Buffer.from('é', 'utf8').subarray(1))
    child.exit(0, null)
    const result = await read
    expect(result.stdout).toBe('{"v":"€"}\n')
    expect(result.stderr).toBe('é')
    expect(result.stdout).not.toContain('\uFFFD')
  })

  it('does not let a launch’s stdin failure escape as an uncaught exception', async () => {
    // The task text is the console's one write to a child, and a child that
    // exits before draining the pipe -- a CLI that refuses a flag, a `wsl.exe`
    // that dies at once -- closes the read end: the write's `EPIPE` then
    // arrives as an `error` event on that socket. An `EventEmitter` with no
    // `error` listener **throws** on that emit, and an uncaught exception in
    // the main process is a crashed console on the one row the design lets
    // write. This stdin is a real `EventEmitter`, so the emit below throws
    // exactly as Node's socket would if the module's listener were missing.
    const stdin = new EventEmitter() as EventEmitter & {
      write(chunk: Uint8Array): boolean
      end(): boolean
    }
    const written: Uint8Array[] = []
    let ended = false
    stdin.write = (chunk: Uint8Array) => {
      written.push(chunk)
      return true
    }
    stdin.end = () => {
      ended = true
      return true
    }
    const child = { ...scriptedChild(), stdin }
    const task = new TextEncoder().encode('a task\n')
    const read = runToCompletion(plan(), { spawner: () => child, timers: manualTimers(), stdinBytes: task })
    // The task is written and the stream ended without waiting, both at
    // `spawn`, which is where the child process exists.
    expect(written).toEqual([task])
    expect(ended).toBe(true)
    // ...and the failure of that write is not the launch's outcome: the
    // console hears it, and still settles on the child's own exit code.
    expect(() => stdin.emit('error', new Error('EPIPE'))).not.toThrow()
    child.exit(7, null)
    const result = await read
    expect(result.code).toBe(7)
  })
})

describe('the live reader’s bounds', () => {
  const plan = (): SpawnPlan => planFor('live.watch', {}, safeContext())

  function collect(): SidecarCollector {
    const frames: unknown[] = []
    const notices: string[] = []
    return {
      frames,
      notices,
      events: {
        onFrame: (frame) => frames.push(frame.document),
        onNotice: (notice) => notices.push(notice.text),
        onRestart: () => undefined,
        onEnded: () => undefined,
      },
    }
  }

  it('drops a line that outgrows the cap instead of buffering it forever', () => {
    const child = scriptedChild()
    const seen = collect()
    startSidecar(plan(), seen.events, { spawner: () => child, timers: manualTimers(), maxLineLength: 32 })
    // A stream with no newline at all used to grow the buffer without bound.
    for (let index = 0; index < 100; index++) child.emitStdout('x'.repeat(10))
    expect(seen.notices).toHaveLength(1)
    expect(seen.notices[0]).toMatch(/longer than 32 characters/)
    // The rest of that line is dropped too, and the next line is read normally.
    child.emitStdout('tail of the long line\n{"day":"2026-01-01"}\n')
    expect(seen.frames).toEqual([{ day: '2026-01-01' }])
    expect(seen.notices).toHaveLength(1)
  })

  it('decodes a UTF-8 character split across two chunks in the feed', () => {
    const child = scriptedChild()
    const seen = collect()
    startSidecar(plan(), seen.events, { spawner: () => child, timers: manualTimers() })
    const line = Buffer.from('{"who":"José"}\n', 'utf8')
    const split = line.indexOf(0xc3) + 1
    child.emitStdout(line.subarray(0, split))
    child.emitStdout(line.subarray(split))
    expect(seen.frames).toEqual([{ who: 'José' }])
  })
})

interface SidecarCollector {
  readonly frames: unknown[]
  readonly notices: string[]
  readonly events: Parameters<typeof startSidecar>[1]
}

describe('the live subscription', () => {
  const WATCH_ONE = { lines: ['{"day":"2026-01-01"}'], hold: true }
  const WATCH_TWO = { lines: ['{"day":"2026-01-02"}'], hold: true }

  /** watchSpawns counts the `watch` children the stub has seen. */
  const watchSpawns = (stub: Stub): number =>
    stub.reports().filter((report) => report.argv[0] === 'watch').length

  const liveSource = (stub: Stub): Promise<CliSource> =>
    CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })

  itHostRoute('answers a second live.watch from the feed it already has, and spawns no second child', async () => {
    const stub = installStub(freshDirectory(), {
      commands: { version: { stdout: '1.4.2\n' }, watch: WATCH_ONE },
    })
    const source = await liveSource(stub)
    const handlers = handlersFor(source, { openExternal: async () => {} })
    const first = await handlers['live.watch']({})
    await waitFor(() => watchSpawns(stub) === 1)
    const second = await handlers['live.watch']({})
    expect(second).toEqual(first)
    expect(watchSpawns(stub)).toBe(1)
    // The contract is on the source, so it holds for a caller that reaches it
    // directly: the handler is not what makes it idempotent.
    expect(source.subscribeLive({})).toBe(source.subscribeLive({}))
    await source.close()
  })

  itHostRoute('keeps two subscriptions apart, and stops both when the source closes', async () => {
    const stub = installStub(freshDirectory(), {
      commands: { version: { stdout: '1.4.2\n' }, watch: WATCH_ONE },
    })
    const source = await liveSource(stub)
    const handlers = handlersFor(source, { openExternal: async () => {} })
    await handlers['live.watch']({})
    await handlers['live.watch']({ repo: 'acme/other' })
    await waitFor(() => watchSpawns(stub) === 2)
    expect(watchSpawns(stub)).toBe(2)
    const argvs = stub
      .reports()
      .filter((report) => report.argv[0] === 'watch')
      .map((report) => report.argv)
    expect(argvs.some((argv) => argv.includes('acme/other'))).toBe(true)
    expect(argvs.some((argv) => !argv.includes('acme/other'))).toBe(true)
    await source.close()
    await waitFor(() => stub.kills().length === 2)
    expect(stub.kills().map((kill) => kill.signal)).toEqual(['SIGTERM', 'SIGTERM'])
  })

  itHostRoute('keeps at most MAX_LIVE_FEEDS children, stopping the least recently used', async () => {
    // Every distinct valid repository is a distinct argv, so a renderer that
    // walked through repositories used to start one `fugaro watch` per name and
    // keep every one of them until quit.
    expect(MAX_LIVE_FEEDS).toBe(4)
    const stub = installStub(freshDirectory(), {
      commands: { version: { stdout: '1.4.2\n' }, watch: WATCH_ONE },
    })
    const source = await liveSource(stub)
    const repos = ['acme/a', 'acme/b', 'acme/c', 'acme/d']
    const feeds = repos.map((repo) => source.subscribeLive({ repo }))
    await Promise.all(feeds.map((feed) => feed.current()))
    // `acme/a` is used again, so `acme/b` is now the least recently used.
    expect(source.subscribeLive({ repo: 'acme/a' })).toBe(feeds[0])
    let evicted: string | null = null
    feeds[1]?.onEnded((end) => {
      evicted = end.reason
    })
    const fifth = source.subscribeLive({ repo: 'acme/e' })
    await fifth.current()
    await waitFor(() => evicted !== null)
    expect(evicted).toBe('stopped')
    await waitFor(() => stub.kills().length === 1)
    expect(stub.kills()[0]?.argv).toContain('acme/b')
    expect(watchSpawns(stub)).toBe(5)
    // The evicted subscription is a fresh child when it is asked for again.
    expect(source.subscribeLive({ repo: 'acme/b' })).not.toBe(feeds[1])
    await waitFor(() => watchSpawns(stub) === 6)
    await source.close()
    await waitFor(() => stub.kills().length === 6)
  })

  itHostRoute('answers every overlapping current() with the same first frame', async () => {
    // `handlersFor`'s `live.watch` calls `current()` on every invocation and a
    // screen reaches that once per poll, so two polls can overlap. One waiter
    // slot would drop the first call, whose own budget timer would then refuse
    // it -- 'no document arrived within Ns' -- on a feed that is delivering
    // documents the whole time, which is a refusal the operator sees on screen.
    const stub = installStub(freshDirectory(), {
      commands: { version: { stdout: '1.4.2\n' }, watch: WATCH_ONE },
    })
    const source = await CliSource.create({
      target: { project: PROJECT },
      configuredBinaryPath: stub.binary,
      appEnv: {},
      firstFrameBudgetMs: 5000,
    })
    const feed = source.subscribeLive({})
    const [first, second] = await Promise.all([feed.current(), feed.current()])
    expect(second).toEqual(first)
    expect(first.day).toBe('2026-01-01')
    await source.close()
  })

  itHostRoute('drops a feed that ended, so the retry after a refusal starts a fresh child', async () => {
    const stub = installStub(freshDirectory(), {
      commands: { version: { stdout: '1.4.2\n' }, watch: { stderr: 'fugaro: no project selected\n', code: 1 } },
    })
    const source = await liveSource(stub)
    const refused = source.subscribeLive({})
    await expect(refused.current()).rejects.toThrow(/no project selected/)
    await waitFor(() => watchSpawns(stub) === 1)
    // The operator fixed what the sentence asked for; the next poll must ask the
    // CLI again rather than hand back the feed that already ended.
    stub.write({ commands: { version: { stdout: '1.4.2\n' }, watch: WATCH_TWO } })
    const retried = source.subscribeLive({})
    expect(retried).not.toBe(refused)
    const snapshot = await retried.current()
    expect(snapshot.day).toBe('2026-01-02')
    await waitFor(() => watchSpawns(stub) === 2)
    expect(watchSpawns(stub)).toBe(2)
    await source.close()
    await waitFor(() => stub.kills().length === 1)
    expect(stub.kills()).toHaveLength(1)
  })

  itHostRoute('drops a feed the console stopped, so the next watch starts a child again', async () => {
    const stub = installStub(freshDirectory(), {
      commands: { version: { stdout: '1.4.2\n' }, watch: WATCH_ONE },
    })
    const source = await liveSource(stub)
    const feed = source.subscribeLive({})
    await feed.current()
    await feed.stop()
    await waitFor(() => stub.kills().length === 1)
    expect(stub.kills()[0]?.argv).toContain('watch')
    const next = source.subscribeLive({})
    expect(next).not.toBe(feed)
    await waitFor(() => watchSpawns(stub) === 2)
    expect(watchSpawns(stub)).toBe(2)
    await source.close()
    await waitFor(() => stub.kills().length === 2)
    expect(stub.kills()).toHaveLength(2)
  })
})

describe('the installation store', () => {
  itHostRoute('stores an installation whose checkout matches, after one doctor read', async () => {
    const directory = freshDirectory()
    const checkout = freshDirectory('fugaro-checkout-')
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{"checks":[]}\n' } } })
    const store = createInstallationStore({ appEnv: {} })
    await store.add({ project: PROJECT, binaryPath: stub.binary, checkout })
    expect(store.list()).toEqual([{ project: PROJECT, binaryPath: stub.binary, checkout }])
    const doctor = stub.reports().find((report) => report.argv[0] === 'doctor')
    expect(doctor?.cwd).toBe(checkout)
    expect(doctor?.argv).toEqual(['doctor', '--json', '--project', PROJECT, '--dir', checkout])
  })

  itHostRoute('refuses to store a checkout that belongs to another project, showing the CLI’s sentence', async () => {
    const directory = freshDirectory()
    const checkout = freshDirectory('fugaro-checkout-')
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        doctor: {
          stderr: 'fugaro: this checkout belongs to project acme; --project says fugaro\n',
          code: 1,
        },
      },
    })
    const store = createInstallationStore({ appEnv: {} })
    await expect(store.add({ project: PROJECT, binaryPath: stub.binary, checkout })).rejects.toThrow(
      'this checkout belongs to project acme; --project says fugaro',
    )
    expect(store.list()).toEqual([])
  })

  it('refuses an installation with no project name before spawning anything', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' } } })
    const store = createInstallationStore({ appEnv: {} })
    await expect(store.add({ project: '', binaryPath: stub.binary })).rejects.toBeInstanceOf(SourceRefusal)
    expect(stub.calls()).toBe(0)
  })

  itHostRoute('never reads the checkout itself: the CLI is the reader', async () => {
    // Rule 7, as an observable: **a `fugaro.yaml` that is a directory**. The
    // console hands the checkout to the child as its `cwd` and reads nothing in
    // it, so `add` succeeds on the CLI's own answer; a console that opened
    // `join(checkout, 'fugaro.yaml')` would throw `EISDIR` here, which is the
    // one way to make the read observable without instrumenting `fs` (a
    // mode-`0000` file proves nothing when the suite runs as root).
    const directory = freshDirectory()
    const checkout = freshDirectory('fugaro-checkout-')
    mkdirSync(join(checkout, 'fugaro.yaml'), { recursive: true })
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const store = createInstallationStore({ appEnv: {} })
    await store.add({ project: PROJECT, binaryPath: stub.binary, checkout })
    expect(store.list()).toHaveLength(1)
    // ...and the console's whole use of the checkout is the child's `cwd`: the
    // child is the thing that read it, and it reported where it stood. The
    // source-level half of rule 7 -- that no file under `src/` opens a
    // *config-shaped* path anywhere -- is `test/unit/configread.test.ts`'s scan,
    // which walks the same tree and holds the mutation as a fixture.
    expect(stub.reports().at(-1)?.cwd).toBe(checkout)
  })

  // The `persistence` seam (plan Task 3.4b, step 3: "`createInstallationStore`
  // gains a persistence seam (`load`/`save` dependencies) so its verification
  // logic stays the one in `cli.ts`"). It is what `src/main/installations.ts`
  // hands in, so the store's **ordering** -- load first, check, push, then save
  // -- is the part worth pinning: each of the three tests below fails for a
  // store that got one of those four moves in the wrong place.
  itHostRoute('starts from what it loaded, and saves the whole list after a verified add', async () => {
    const directory = freshDirectory()
    const checkout = freshDirectory('fugaro-checkout-')
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const held: InstallationCandidate = { project: 'held', binaryPath: stub.binary }
    const saved: (readonly InstallationCandidate[])[] = []
    const store = createInstallationStore({
      appEnv: {},
      persistence: { load: () => [held], save: (list) => void saved.push([...list]) },
    })
    // The load is what the store starts from, and it is a copy: a `save` that
    // mutated the list it was handed could not reach back into the store.
    expect(store.list()).toEqual([held])
    await store.add({ project: PROJECT, binaryPath: stub.binary, checkout })
    expect(store.list()).toEqual([held, { project: PROJECT, binaryPath: stub.binary, checkout }])
    expect(saved).toEqual([[held, { project: PROJECT, binaryPath: stub.binary, checkout }]])
  })

  itHostRoute('writes nothing when the check refuses, and nothing before the check', async () => {
    const directory = freshDirectory()
    const checkout = freshDirectory('fugaro-checkout-')
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        doctor: { stderr: 'fugaro: this checkout belongs to project acme; --project says fugaro\n', code: 1 },
      },
    })
    let saves = 0
    const store = createInstallationStore({
      appEnv: {},
      persistence: { load: () => [], save: () => void (saves += 1) },
    })
    await expect(store.add({ project: PROJECT, binaryPath: stub.binary, checkout })).rejects.toThrow(
      'this checkout belongs to project acme',
    )
    // A store that saved before it checked -- or saved on the refusing path --
    // would have written an installation the CLI just refused.
    expect(saves).toBe(0)
    expect(store.list()).toEqual([])
  })

  itHostRoute('has the installation in memory when the save itself fails', async () => {
    // The order in the store is: check, push, save. A `save` that throws
    // therefore leaves the two halves disagreeing in the one direction that is
    // safe -- the list has the installation, the file does not, and the next
    // add re-verifies it. A store that pushed *after* saving would lose it, and
    // the assertion below is what says so.
    const directory = freshDirectory()
    const checkout = freshDirectory('fugaro-checkout-')
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const store = createInstallationStore({
      appEnv: {},
      persistence: {
        load: () => [],
        save: () => {
          throw new Error('ENOSPC: no space left on device')
        },
      },
    })
    await expect(store.add({ project: PROJECT, binaryPath: stub.binary, checkout })).rejects.toThrow('ENOSPC')
    expect(store.list()).toEqual([{ project: PROJECT, binaryPath: stub.binary, checkout }])
  })
})

describe('the source as a whole', () => {
  itHostRoute('answers a refused read with the CLI’s own sentence', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        'runs ls': { stderr: 'fugaro: no runs matched --since 3d\n', code: 1 },
      },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    await expect(source.listRuns({ since: '3d' })).rejects.toThrow('no runs matched --since 3d')
  })

  itHostRoute('refuses a read that printed no document rather than drawing an empty screen', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: { version: { stdout: '1.4.2\n' }, 'runs ls': { stdout: 'no runs\n' } },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    await expect(source.listRuns({})).rejects.toBeInstanceOf(SourceRefusal)
  })

  itHostRoute('drops the `fugaro: ` prefix from the sentence a screen shows', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        'runs ls': { stderr: 'fugaro: no runs matched --since 3d\n', code: 1 },
      },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const error = await source.listRuns({ since: '3d' }).catch((thrown: unknown) => thrown)
    expect(error).toBeInstanceOf(SourceRefusal)
    expect((error as SourceRefusal).sentence).toBe('no runs matched --since 3d')
  })

  itHostRoute('answers `project repos status` with its document even though a failing row makes it exit 1', async () => {
    // The one read whose exit status is not its answer: the command writes the
    // document and *then* exits `ExitUserError` when a row that blocks a launch
    // failed (`reposStatusPrint`, `internal/cli/project_status.go`), so a source
    // that read the code first would refuse exactly the case the read exists for
    // -- the failing rows and the fix each one names (`docs/desktop-console/
    // spec.md` section 5.1: "this operation's answer is the document rather
    // than the status").
    const directory = freshDirectory()
    const statusDocument = {
      version: 1,
      project: PROJECT,
      repos: [
        {
          canonical: 'acme/app',
          enrolled: true,
          state: '',
          rows: [
            {
              id: 'credential-version',
              ok: false,
              problem: 'the github-app-key container holds no enabled version',
              fix: 'fugaro secrets set github-app-key --repo acme/app',
              severity: 'blocking',
            },
          ],
        },
      ],
    }
    const stub = installStub(directory, {
      commands: { version: { stdout: '1.4.2\n' }, 'project repos status': { stdout: `${JSON.stringify(statusDocument)}\n`, code: 1 } },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const snapshot = await source.reposStatus({})
    expect(snapshot.document).toEqual(statusDocument)
    const rows = (snapshot.document['repos'] as readonly Record<string, unknown>[])[0]?.['rows'] as readonly Record<string, unknown>[]
    expect(rows[0]?.['ok']).toBe(false)
    expect(rows[0]?.['fix']).toBe('fugaro secrets set github-app-key --repo acme/app')
  })

  itHostRoute('refuses `project repos status` that exited 1 with no document to hand back', async () => {
    // The tolerance is for the code *with* a document and never for the code
    // alone: a failure that printed nothing is the CLI's own sentence, as it is
    // for every other read.
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        'project repos status': { stderr: 'fugaro: the runs bucket could not be read\n', code: 1 },
      },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const error = await source.reposStatus({}).catch((thrown: unknown) => thrown)
    expect(error).toBeInstanceOf(SourceRefusal)
    expect((error as SourceRefusal).sentence).toBe('the runs bucket could not be read')
  })

  itHostRoute('refuses every other exit code, even beside a whole document', async () => {
    // One code is tolerated and it is `ExitUserError`'s, so this is a decision
    // about `repos.status` and not a general "ignore the exit status": a code
    // the CLI uses for something else with a document on stdout is still a
    // refusal, and the read stays the only one that can fail and answer.
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        'project repos status': { stdout: '{"version":1,"project":"fugaro","repos":[]}\n', code: 2 },
      },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    await expect(source.reposStatus({})).rejects.toBeInstanceOf(SourceRefusal)
  })

  itHostRoute('returns the version line and the one link as text, with no document in them', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: {
        version: { stdout: '1.4.2\n' },
        'logs --url': { stdout: 'https://console.cloud.google.com/logs/query;query=run\n' },
      },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    expect((await source.version()).text).toBe('1.4.2')
    const link = await source.runLogLink({ run: '20260101-120000-abcd' })
    expect(link.text).toBe('https://console.cloud.google.com/logs/query;query=run')
  })

  itHostRoute('never passes --url together with --json, which the CLI refuses', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: { version: { stdout: '1.4.2\n' }, 'logs --url': { stdout: 'https://example.invalid\n' }, logs: { stdout: '{}\n' } },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    await source.runLogLink({ run: '20260101-120000-abcd' })
    await source.readRunLogs({ run: '20260101-120000-abcd' })
    for (const report of stub.reports().filter((entry) => entry.argv[0] === 'logs')) {
      expect(report.argv.includes('--json') && report.argv.includes('--url')).toBe(false)
    }
  })

  itHostRoute('reads every line `logs RUN --json` prints into the window the Run screen draws', async () => {
    // `logs RUN --json` prints one compact object per entry (contract section
    // 6.2), not one document: a reader that kept the last object would hand
    // the screen a single line, and `parseLogWindow` none at all. 250 entries,
    // one torn line in the middle, and the window is the newest cap of them.
    const entry = (index: number): string =>
      JSON.stringify({ time: '2026-10-15T11:00:00Z', severity: 'INFO', stage: 'verify', message: `line ${String(index)}` })
    const lines = Array.from({ length: 250 }, (_, index) => entry(index))
    lines.splice(100, 0, '{"time":"2026-10-15T11:00:00Z","severity":"IN')
    const directory = freshDirectory()
    const stub = installStub(directory, {
      commands: { version: { stdout: '1.4.2\n' }, logs: { stdout: `${lines.join('\n')}\n` } },
    })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const snapshot = await source.readRunLogs({ run: '20260101-120000-abcd' })
    expect(snapshot.document['total']).toBe(250)
    expect(snapshot.document['refused']).toBe(1)
    const entries = snapshot.document['entries'] as readonly Record<string, unknown>[]
    expect(entries).toHaveLength(LOG_WINDOW_MAX_ENTRIES)
    expect(entries.at(-1)?.['message']).toBe('line 249')

    // And the join: the snapshot's document is what the Run screen reads.
    const model = buildRunModel({ diagnosis: {}, logs: snapshot.document, logLink: null })
    expect(model.logs.lines).toHaveLength(RUN_LOG_CAP)
    expect(model.logs.lines.at(-1)?.message).toBe('line 249')
    expect(model.logs.total.value).toBe(250)
    expect(model.logs.dropped.value).toBe(250 - RUN_LOG_CAP)
    expect(model.logs.refused.value).toBe(1)
  })

  itHostRoute('answers a run with no log entries with an empty window, not a refusal', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, logs: { stdout: '' } } })
    const source = await CliSource.create({ target: { project: PROJECT }, configuredBinaryPath: stub.binary, appEnv: {} })
    const snapshot = await source.readRunLogs({ run: '20260101-120000-abcd' })
    expect(snapshot.document).toEqual({ entries: [], total: 0, refused: 0 })
    // An empty window is a measured nothing: no lines, and zero refused.
    const model = buildRunModel({ diagnosis: {}, logs: snapshot.document, logLink: null })
    expect(model.logs.lines).toEqual([])
    expect(model.logs.total.value).toBe(0)
    expect(model.logs.refused.value).toBe(0)
  })

  itHostRoute('records every spawn it makes, including the version handshake', async () => {
    const directory = freshDirectory()
    const logPath = join(directory, 'spawn.jsonl')
    const stub = installStub(directory, {
      commands: { version: { stdout: '1.4.2\n' }, 'budget show': { stdout: '{"budget":{}}\n' } },
    })
    const source = await CliSource.create({
      target: { project: 'chosen' },
      configuredBinaryPath: stub.binary,
      appEnv: { FUGARO_CONSOLE_SPAWN_LOG: logPath },
    })
    await source.showBudget({})
    const lines = readFileSync(logPath, 'utf8').split('\n').filter((line) => line !== '')
    expect(lines).toHaveLength(2)
    const first = JSON.parse(lines[0] ?? '{}') as { argv: string[]; project: string }
    const second = JSON.parse(lines[1] ?? '{}') as { argv: string[] }
    expect(first.argv).toEqual([stub.binary, 'version'])
    expect(first.project).toBe('chosen')
    expect(second.argv).toEqual([stub.binary, 'budget', 'show', '--json', '--project', 'chosen'])
  })

  itHostRoute('hands the same spawn log to every spawn, and no log at all when the operator did not opt in', async () => {
    const directory = freshDirectory()
    const stub = installStub(directory, { commands: { version: { stdout: '1.4.2\n' }, doctor: { stdout: '{}\n' } } })
    const source = await CliSource.create({
      target: { project: PROJECT },
      configuredBinaryPath: stub.binary,
      appEnv: {},
      spawnLog: disabledSpawnLog(),
    })
    await source.environmentReport({})
    expect(disabledSpawnLog().enabled).toBe(false)
    expect(createSpawnLog({}).enabled).toBe(false)
  })
})

describe('the source scan', () => {
  const codeOnly = (relative: string): string =>
    readFileSync(join(SOURCE_ROOT, relative), 'utf8')
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/^\s*\/\/.*$/gm, '')

  /** srcFiles is every `.ts` file under `console/src/` -- the walk these scans
   * need before a name that says *src/* is true of them.
   * `test/unit/ipc.test.ts` and `test/unit/configread.test.ts` walk the same
   * tree for their own rules. */
  const srcFiles = (): readonly { readonly path: string; readonly source: string }[] => {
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

  it('is the only file in src/ that spawns', () => {
    // Every `.ts` file under `console/src/`, walked rather than listed. The name
    // claims whole-tree reach and the old eight-name list did not have it: a new
    // module under `source/` or a new directory would have been outside the
    // scan, which is the one thing this test exists to catch.
    const spawners = srcFiles()
      .filter((file) => file.source.includes('child_process'))
      .map((file) => file.path)
    expect(spawners).toEqual(['main/spawn.ts'])
    expect(codeOnly('main/spawn.ts')).toContain("from 'node:child_process'")
    // ...and there is exactly one `spawn(` call site, with `shell: false` as a
    // literal rather than a value a caller could set.
    expect(codeOnly('main/spawn.ts').match(/spawn\(/g) ?? []).toHaveLength(1)
    expect(codeOnly('main/spawn.ts')).toContain('shell: false')
    // Every `shell:` in the file is `shell: false`: counted rather than
    // regexed, because a negative lookahead here backtracks into passing.
    const source = codeOnly('main/spawn.ts')
    expect((source.match(/shell:/g) ?? []).length).toBe((source.match(/shell: false/g) ?? []).length)
  })

  it('takes stdin bytes from the launch and the setup wizard, and from nowhere else in src/', () => {
    // `stdinBytes` is the one way a caller hands a child bytes on its standard
    // input, and there are exactly two callers, both of them for the same
    // reason: a document the operator or the CLI supplied must reach the child
    // without ever being an argv word or a spawn-log line (rule 11), and a third
    // caller would be a third child this console writes to. The launch's is the
    // task text (`fugaro run --task-file -`); the setup wizard's (`wizardrun.ts`,
    // SW3a) is the answers file main serialises and holds in memory, so that
    // `fugaro setup --answers-file -` reads them with no file on the disk for
    // another process of the same user to swap (D2904, ST1). The scan is over
    // every `.ts` file under `src/`, so the next module that reaches for it
    // fails here rather than in review.
    const callers = srcFiles()
      .filter((file) => file.source.includes('stdinBytes'))
      .map((file) => file.path)
    expect([...callers].sort()).toEqual([
      'main/launch.ts',
      'main/spawn.ts',
      'main/wizardrun.ts',
    ])
    expect(codeOnly('main/launch.ts')).toContain('stdinBytes: launch.taskBytes')
    expect(codeOnly('main/wizardrun.ts')).toContain('stdinBytes: bytes')
  })

  it('hands the real spawner `shell: false`, as a literal, and never `true`', () => {
    // The mutation this catches is `shell: true` on `nodeSpawner` itself: the
    // recording-spawner tests above assert what the *caller* passes, and this
    // asserts what the real spawner does with it. Counted rather than regexed --
    // a negative lookahead after `\s*` backtracks into passing.
    const source = codeOnly('main/spawn.ts')
    expect((source.match(/shell:/g) ?? []).length).toBeGreaterThan(1)
    expect((source.match(/shell: false/g) ?? []).length).toBe((source.match(/shell:/g) ?? []).length)
    expect(source).toContain('export const nodeSpawner: ChildSpawner')
  })

  it('has no shell string anywhere: no exec, no execSync, no shell', () => {
    const source = codeOnly('main/spawn.ts')
    expect(source).not.toMatch(/\bexecSync?\(/)
    expect(source).not.toMatch(/shell:\s*true/)
    expect(source).not.toMatch(/\/bin\/sh/)
  })

  it('closes stdin at every spawn site, and pipes the other two', () => {
    // T-E3, finding F19: `stdio: ['ignore', 'pipe', 'pipe']` is written at each
    // site that starts a child -- the real spawner, the supervised run and the
    // live subscription -- so a CLI that decides to read a prompt reads EOF
    // rather than the console's terminal, and nothing a window does with the
    // keyboard reaches a child. The mutation this catches is `'inherit'` (or a
    // dropped `stdio`, which hands the child the parent's streams by default) at
    // any one of the three: the count is asserted as well as the literal, so
    // deleting the option fails here rather than passing quietly.
    //
    // Part F adds a fourth site and changes the real spawner's: the stop sent
    // **inside** a distribution (T-F4) reads nothing, so it asks for `'ignore'`
    // on all three, and the real spawner now copies its caller's request
    // (`[...options.stdio]`) instead of hardcoding the reads' answer.
    //
    // **V2.5.1a's launch is the one site whose stdin is not a literal
    // `'ignore'`**: `runToCompletion` asks for `'pipe'` on that one slot when
    // its caller passed `stdinBytes`, and only the launch's own call ever does
    // -- the task text goes down the child's stdin, never onto the command
    // line. Every other site, and every other row, still says `'ignore'`, and
    // the two literals below are what keep that a fact rather than a habit.
    const source = codeOnly('main/spawn.ts')
    const optionLines = source.match(/stdio: \[[^\]]*\]/g) ?? []
    expect([...optionLines].sort()).toEqual(
      [
        'stdio: [...options.stdio]',
        "stdio: ['ignore', 'ignore', 'ignore']",
        "stdio: ['ignore', 'pipe', 'pipe']",
        "stdio: [deps.stdinBytes === undefined ? 'ignore' : 'pipe', 'pipe', 'pipe']",
      ].sort(),
    )
    // The type the spawner is handed says the same thing: one slot admits
    // `'pipe'`, and it is the caller's to ask for -- so a read cannot widen it
    // by accident, and a row that asks for a pipe without saying what to write
    // is a child that hangs on a stream nobody ends.
    expect(source).toContain(
      "stdio: readonly ['ignore' | 'pipe', 'ignore' | 'pipe', 'ignore' | 'pipe']",
    )
    expect(source).not.toMatch(/stdio:\s*'inherit'/)
    expect(source).not.toMatch(/stdio:\s*\[[^\]]*'inherit'/)
  })

  it('graph.read never reaches RTDB or a token', () => {
    // H8, as a property of the whole console rather than a promise about one
    // row: the database a graph scope reads is reached by the **child's** own
    // credential, so this process holds no database client and no token of its
    // own. Both halves are read off the tree: no module under `src/` imports a
    // database package, so the read cannot be the one that grows a client --
    // and the graph row's argv carries no credential word for the same reason
    // every other row's does not (its one argument is a scope name, and
    // `argvFor` refuses anything outside the renderer's alphabet).
    const specifiers = srcFiles().flatMap((file) => [
      ...file.source.matchAll(/from '([^']+)'/g),
    ])
    expect(
      specifiers.map((match) => match[1] ?? '').filter((name) => /firebase|firestore|rtdb|realtime|google-cloud/i.test(name)),
    ).toEqual([])
    const argv = argvFor('graph.read', { source: 'coordinator' }, safeContext())
    for (const word of argv) {
      expect(word, word).not.toMatch(/token|secret|password|https?:|@/)
    }
  })
})

describe('parseLogEntries', () => {
  const line = (fields: Record<string, unknown>): string => JSON.stringify(fields)
  const base = { time: '2026-10-15T11:00:00Z', severity: 'INFO', message: 'ok' }

  it('keeps every well-shaped entry, and only the fields logLine has', () => {
    const read = parseLogEntries(
      [line(base), line({ ...base, stage: 'verify', stream: 'stdout', event: 'e', extra: 'x' }), ''].join('\n'),
    )
    expect(read.total).toBe(2)
    expect(read.refused).toBe(0)
    expect(read.entries[1]).toEqual({ ...base, stage: 'verify', stream: 'stdout', event: 'e' })
  })

  it('refuses a torn line, a non-object, a wrong-typed field and a missing required one', () => {
    const read = parseLogEntries(
      [
        line(base),
        '{"time":"2026',
        '[1,2]',
        'a sentence',
        line({ ...base, severity: 3 }),
        line({ ...base, stage: {} }),
        line({ time: base.time, severity: base.severity }),
        line(base),
      ].join('\r\n'),
    )
    expect(read.total).toBe(2)
    expect(read.refused).toBe(6)
  })

  it('refuses a line past the line cap without parsing it, and a field past the text cap', () => {
    const long = line({ ...base, message: 'm'.repeat(200) })
    const read = parseLogEntries([long, line(base)].join('\n'), { maxLineLength: 100 })
    expect(read.total).toBe(1)
    expect(read.refused).toBe(1)
    const field = parseLogEntries(line({ ...base, message: 'm'.repeat(70 * 1024) }))
    expect(field.total).toBe(0)
    expect(field.refused).toBe(1)
  })

  it('reads a CRLF line\'s carriage return as its terminator, not as a character past the line cap', () => {
    const exact = line(base)
    const read = parseLogEntries([exact, exact].join('\r\n') + '\r\n', { maxLineLength: exact.length })
    expect(read.refused).toBe(0)
    expect(read.total).toBe(2)
  })

  it('keeps the newest entries up to the cap, oldest first', () => {
    const lines = Array.from({ length: 12 }, (_, index) => line({ ...base, message: String(index) }))
    const read = parseLogEntries(lines.join('\n'), { maxEntries: 5 })
    expect(read.total).toBe(12)
    expect(read.entries.map((entry) => entry['message'])).toEqual(['7', '8', '9', '10', '11'])
  })

  it('caps the window at the Run screen\'s own cap', () => {
    expect(LOG_WINDOW_MAX_ENTRIES).toBe(RUN_LOG_CAP)
  })
})

/** countingLog is a spawn-log writer that keeps its lines in memory, so a test
 * can count what a spawn path wrote without a file. */
function countingLog(): SpawnLogWriter & { readonly lines: readonly string[] } {
  const lines: string[] = []
  return {
    enabled: true,
    path: null,
    error: null,
    get records() {
      return lines.length
    },
    record: (spawn) => {
      lines.push(spawn.argv.join(' '))
    },
    close: () => undefined,
    lines,
  }
}

/** throwingSpawner is a spawn that never produced a child: the binary was
 * removed between resolution and spawn. */
const throwingSpawner: ChildSpawner = () => {
  const error = new Error('spawn /opt/homebrew/bin/fugaro ENOENT') as Error & { code?: string }
  error.code = 'ENOENT'
  throw error
}

/**
 * childThatNeverSpawns is the other way a spawn produces no process, and the one
 * that does not throw: `child_process.spawn` returns a `ChildProcess` object
 * whatever happens, then emits `error` (ENOENT for a binary that is not there,
 * EACCES for one that is not executable) and never emits `spawn`. The streams
 * are never readable, and nothing is ever written to them.
 */
function childThatNeverSpawns(): SpawnedChildLike {
  return {
    stdout: { on: () => undefined },
    stderr: { on: () => undefined },
    on: ((
      event: 'spawn' | 'error' | 'exit' | 'close',
      listener: (...args: unknown[]) => void,
    ) => {
      if (event !== 'error') return undefined
      queueMicrotask(() => {
        const error = new Error('spawn /opt/homebrew/bin/fugaro ENOENT') as Error & { code?: string }
        error.code = 'ENOENT'
        listener(error)
      })
      return undefined
    }) as SpawnedChildLike['on'],
    kill: () => true,
  }
}

describe('the spawn log records children, not attempts', () => {
  it('writes no line when a one-shot read never produced a child', async () => {
    const log = countingLog()
    const plan = planFor('budget.show', {}, safeContext())
    await expect(runToCompletion(plan, { spawner: throwingSpawner, log })).rejects.toThrow(/ENOENT/)
    expect(log.records).toBe(0)
  })

  it('writes no line when the spawner handed back a child that never spawned', async () => {
    // The case a throwing spawner hides: `spawn` returns a `ChildProcess` for a
    // binary that is not there and fails afterwards, so a line recorded on the
    // spawner's return is a line for a process that never existed (review).
    const log = countingLog()
    const plan = planFor('budget.show', {}, safeContext())
    await expect(runToCompletion(plan, { spawner: () => childThatNeverSpawns(), log })).rejects.toThrow(
      /ENOENT/,
    )
    expect(log.records).toBe(0)
  })

  it('writes one line for a one-shot read that did spawn', () => {
    const log = countingLog()
    const plan = planFor('budget.show', {}, safeContext())
    void runToCompletion(plan, { spawner: recordingSpawner(), log }).catch(() => undefined) // a fake child never closes: no late rejection
    expect(log.records).toBe(1)
  })

  it('writes no line for a feed whose child never spawned, and ends as unstartable', () => {
    const log = countingLog()
    const plan = planFor('live.watch', {}, safeContext())
    const ended: string[] = []
    startSidecar(plan, {
      onFrame: () => undefined,
      onNotice: () => undefined,
      onRestart: () => undefined,
      onEnded: (end) => ended.push(end.reason),
    }, { spawner: () => childThatNeverSpawns(), timers: manualTimers(), log })
    return waitFor(() => ended.length > 0).then(() => {
      expect(ended).toEqual(['unstartable'])
      expect(log.records).toBe(0)
    })
  })

  it('writes no line when a feed never produced a child, and one per child it did', () => {
    const log = countingLog()
    const plan = planFor('live.watch', {}, safeContext())
    const ended: string[] = []
    startSidecar(plan, {
      onFrame: () => undefined,
      onNotice: () => undefined,
      onRestart: () => undefined,
      onEnded: (end) => ended.push(end.reason),
    }, { spawner: throwingSpawner, timers: manualTimers(), log })
    expect(ended).toEqual(['unstartable'])
    expect(log.records).toBe(0)

    const second = countingLog()
    startSidecar(plan, {
      onFrame: () => undefined,
      onNotice: () => undefined,
      onRestart: () => undefined,
      onEnded: () => undefined,
    }, { spawner: () => scriptedChild(), timers: manualTimers(), log: second })
    expect(second.records).toBe(1)
  })
})

describe('a feed whose last line has no newline', () => {
  it('delivers the last document when the child closes without a final newline', () => {
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const frames: unknown[] = []
    const notices: string[] = []
    startSidecar(plan, {
      onFrame: (frame) => frames.push(frame.document),
      onNotice: (notice) => notices.push(notice.text),
      onRestart: () => undefined,
      onEnded: () => undefined,
    }, { spawner: () => child, timers: manualTimers() })
    child.emitStdout('{"day":"2026-01-01"}\n{"day":"2026-01-02"}')
    expect(frames).toHaveLength(1)
    child.close(0, null)
    expect(frames).toEqual([{ day: '2026-01-01' }, { day: '2026-01-02' }])
    expect(notices).toEqual([])
  })

  it('says a torn last line was dropped, without echoing it', () => {
    const plan = planFor('live.watch', {}, safeContext())
    const child = scriptedChild()
    const frames: unknown[] = []
    const notices: string[] = []
    startSidecar(plan, {
      onFrame: (frame) => frames.push(frame.document),
      onNotice: (notice) => notices.push(notice.text),
      onRestart: () => undefined,
      onEnded: () => undefined,
    }, { spawner: () => child, timers: manualTimers() })
    child.emitStdout('{"day":"2026-01-01"}\n{"day":"2026-')
    child.close(0, null)
    expect(frames).toHaveLength(1)
    expect(notices).toHaveLength(1)
    expect(notices[0]).toMatch(/last line .*without a newline/)
    expect(notices[0]).not.toContain('2026-')
  })
})

/**
 * Part F of docs/console-windows/implementation-plan.md: spawning, streaming,
 * cancellation and exit codes on the WSL route (T-F1, T-F3, T-F4, T-F5).
 *
 * Every case here runs the **fake** `wsl.exe` (T-A1): Windows cannot be reached
 * from this machine, so the doubles are the whole of the evidence, and the
 * checks that need a real Windows host are marked not-run in the PR rather than
 * guessed at here.
 *
 * The one arrangement the cancellation cases need: the directory the
 * distribution starts in (`--cd`) must be the **distribution's** spelling of
 * the directory the console starts `wsl.exe` in, because a Windows spelling is
 * what T-D3/T-D4 exist to translate and the double refuses one (T-C5). The pid
 * the stop names is not a path at all: it rides the wrapper's own stderr line
 * (T-F4, D6(a)), so nothing here has to agree about a file.
 */
// 30 s, because most cases in this suite drive real processes rather than a
// scripted child: `installWslStub` installs a real `wsl.exe` that execs the real
// stub `fugaro`, and what they read back -- the pid a stop named, a status, an
// orphan's report -- comes out of the report file those processes write. The
// observed time is all process startup, and `waitFor` already allows itself 15 s
// for exactly that ("a shared CI or developer machine under load can take
// seconds to start one"); the implicit 5 s default overrode the file's own
// budget, and 'cancels inside the distribution' timed out on a macOS runner
// while passing on rerun. The deadline and the grace the cases assert about are
// still the supervisor's injected clock, fired by the test itself rather than
// waited out; nothing asserted here became weaker, only the suite's own budget.
describe('the wrapper into a distribution', () => {
  const TWO: WslFixture = {
    list: 'Ubuntu\r\nDebian\r\n',
    status: 'Default Distribution: Ubuntu\r\nDefault Version: 2\r\n',
  }

  /** SOME_NONCE and SOME_MARKER are a marker of the shape a plan builds, for the
   * cases that read a head rather than a plan: `wslWrapperMarker` is the one
   * function that composes one, so a case here cannot drift from what
   * `wslWrapperFor` writes into the script. The nonce is a constant because
   * these cases are about the *shape*, and the per-plan randomness is what the
   * end-to-end cases below read off `plan.wrapper.marker`. */
  const SOME_NONCE = 'a'.repeat(WSL_WRAPPER_NONCE_BYTES * 2)
  const SOME_OTHER_NONCE = 'b'.repeat(WSL_WRAPPER_NONCE_BYTES * 2)
  const SOME_MARKER = wslWrapperMarker(SOME_NONCE)


  /** wslPlanIn is a plan whose `--cd` and whose `cwd` are one directory: what
   * the fake does with a child's directory is not this suite's subject, and one
   * directory keeps the plans here readable. */
  function wslPlanIn(wsl: WslStub, operation: string, args: ValidatedArguments = {}): SpawnPlan {
    return planFor(operation as OperationName, args, {
      target: { project: PROJECT },
      binaryPath: '',
      directory: wsl.stub.directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', directory: wsl.stub.directory, executable: wsl.binary },
    })
  }

  /** spawnReports is the `wsl.exe` invocations that started something, in
   * order: the first is the CLI's own, and a second is a stop. */
  const spawnReports = (wsl: WslStub): readonly WslReport[] =>
    wsl.reports().filter((report) => report.kind === 'spawn')

  itHostRoute('carries the CLI’s exit status through the wrapper, and never shows the wrapper', async () => {
    // T-F1, F26. The wrapper is transparent to a status: what the operator
    // reads is `fugaro`'s, and the marker the shell prints before it `exec`s
    // never reaches a screen (`cliSentence` is what a screen shows).
    //
    // The `wsl.exe` here prints a relay warning of its own **before** the
    // distribution's command runs, which is what the real one does: the
    // wrapper's line is then not the first thing on the pipe, and both facts
    // read off it -- that a child started, and its pid -- have to survive that.
    const preamble = 'wsl: a relay warning about localhost\n'
    const seven = freshDirectory()
    const failing = installWslStub(join(seven, 'windows'), {
      distros: TWO,
      scenario: { commands: { version: { stdout: '1.4.2\n', code: 7 } } },
      preamble,
    })
    const result = await runToCompletion(wslPlanIn(failing, 'cli.version'), { timeoutMs: 10_000 })
    expect(result.code).toBe(7)
    // A child inside the distribution did start, so the status is the CLI's.
    expect(result.wrapperStarted).toBe(true)
    expect(result.stdout).toBe('1.4.2\n')
    // `wsl.exe`'s own warning is `wsl.exe`'s and stays; the console's own line
    // -- marker and pid together -- does not.
    expect(result.stderr).toBe(preamble)
    expect(result.stderr).not.toContain(WSL_WRAPPER_MARKER_PREFIX)

    const zero = freshDirectory()
    const answering = installWslStub(join(zero, 'windows'), {
      distros: TWO,
      scenario: { commands: { version: { stdout: '1.4.2\n' } } },
    })
    const ok = await runToCompletion(wslPlanIn(answering, 'cli.version'), { timeoutMs: 10_000 })
    expect(ok.code).toBe(0)
    expect(ok.wrapperStarted).toBe(true)
    // The child exited on its own, so there is nothing to stop and no second
    // `wsl.exe` was sent (T-F4).
    expect(spawnReports(answering)).toHaveLength(1)
    expect(answering.stub.kills()).toEqual([])
  })

  itHostRoute('never reads a wsl.exe failure as a CLI exit code', async () => {
    // T-F1's other half (F26, U7/U8). A `--cd` that does not exist inside the
    // distribution is a `wsl.exe` that fails **before** it starts anything
    // there: the status and the sentence are `wsl.exe`'s, and a console that
    // read them as `fugaro`'s would send an operator to debug a CLI that never
    // ran. (A Windows spelling would be the other way to get here, and Part D's
    // `planFor` now refuses that one before any process exists.)
    const directory = freshDirectory()
    const wsl = installWslStub(join(directory, 'windows'), { distros: TWO })
    const plan = planFor('cli.version', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', directory: join(directory, 'not-there'), executable: wsl.binary },
    })
    const result = await runToCompletion(plan, { timeoutMs: 10_000 })
    expect(result.code).not.toBe(0)
    expect(result.wrapperStarted).toBe(false)
    expect(result.stderr).toContain('wsl.exe (the fake)')
    // Nothing was started inside the distribution, which is what "before" means.
    expect(wsl.children()).toEqual([])

    // ...and the probe says whose status it was, and keeps the number out of
    // the field a classifier reads.
    const probe = await probeVersion(plan, { timeoutMs: 10_000 })
    expect(probe.ok).toBe(false)
    if (probe.ok) return
    expect(probe.code).toBeNull()
    expect(probe.wrapperStarted).toBe(false)
    expect(probe.reason).toContain('wsl.exe exited')
    expect(probe.reason).not.toContain('the binary exited')
  })

  itHostRoute('cancels inside the distribution, naming the pid the wrapper recorded', async () => {
    // T-F4, F24 and decision D6(a). Killing the Windows-side `wsl.exe` is not
    // documented to kill the Linux process it started, so the console sends one
    // more `wsl.exe` that kills the pid the wrapper reported -- and the fake
    // here **ignores SIGTERM**, which is what makes this the case a console that
    // only killed `wsl.exe` fails.
    //
    // The fake's `wsl.exe` prints a warning of its own first, as the real one
    // does, so the wrapper's line -- and the pid on it -- is not the first thing
    // on the pipe.
    const directory = freshDirectory()
    const wsl = installWslStub(join(directory, 'windows'), {
      distros: TWO,
      scenario: { commands: { version: { stdout: '1.4.2\n', hold: true } } },
      holdsOnTerm: true,
      preamble: 'wsl: a relay warning about localhost\n',
    })
    const timers = manualTimers()
    const pending = runToCompletion(wslPlanIn(wsl, 'cli.version'), { timers, timeoutMs: 100, shutdownGraceMs: 50 })
    await waitFor(() => wsl.children().length === 1)
    const refusal: Promise<SpawnTimeout> = pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )

    timers.fire()
    const timeout = await refusal
    expect(timeout).toBeInstanceOf(SpawnTimeout)
    // The pid was read before the grace, so the sentence carries no residual:
    // the console could name the process it stopped.
    expect(timeout.message).not.toContain('may still be running')

    timers.fire()
    await waitFor(() => spawnReports(wsl).length === 2)
    const stop = spawnReports(wsl)[1]
    // The stop is one `wsl.exe`, into the same distribution, with the shell the
    // wrapper used: `wsl.exe -d Ubuntu -e sh -c 'kill -TERM <pid>'`.
    expect(stop?.distro).toBe('Ubuntu')
    expect(stop?.argv.slice(0, 5)).toEqual(['-d', 'Ubuntu', '-e', WSL_SHELL_PROGRAM, WSL_SHELL_FLAG])
    expect(stop?.argv).toHaveLength(6)
    const killed = Number(/^kill -TERM ([0-9]+)$/.exec(stop?.argv[5] ?? '')?.[1])
    expect(Number.isInteger(killed)).toBe(true)

    // The proof that the pid is the **child's** and not the wrapper's: the stub
    // `fugaro` reports its own pid when it is stopped, and it is the pid the
    // stop named. A pid that were the shell's would leave this empty -- the
    // shell is gone, `exec` replaced it with the CLI.
    await waitFor(() => wsl.stub.kills().length === 1)
    const killedChild = only(wsl.stub.kills())
    expect(killedChild.signal).toBe('SIGTERM')
    expect(killedChild.pid).toBe(killed)
    expect(killedChild.argv).toEqual(['version'])
  })

  it('sends the stop when `wsl.exe` is gone before the grace runs out', async () => {
    // F24's stated consequence, and the ordering that produces it: the child
    // exits **after** the console's `SIGTERM` and **before** the grace, which
    // is what a Windows `TerminateProcess` does every time -- the Windows-side
    // process is gone within a tick, while the process it started, the CLI,
    // keeps running inside the distribution with nothing on screen to say so.
    //
    // The moment of the death is the test's rather than a race, so this is the
    // case that fails first: at the grace, `exited` is true, and a stop that
    // asked `if (!exited)` sends nothing at all.
    const directory = freshDirectory()
    const plan = planFor('cli.version', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const calls: string[][] = []
    const child = scriptedChild()
    const spawner = ((command: string, args: readonly string[]) => {
      calls.push([command, ...args])
      return child
    }) as ChildSpawner
    const timers = manualTimers()
    const pending = runToCompletion(plan, { spawner, timers, timeoutMs: 100, shutdownGraceMs: 50 })
    child.emitStderr(`${wrapperMarkerOf(plan)} 4321\n`)
    const refusal = pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )
    timers.fire()
    // The pid was read before the grace, so there is no residual to state.
    expect((await refusal).message).not.toContain('may still be running')
    expect(child.killed).toEqual(['SIGTERM'])

    child.exit(143, 'SIGTERM')
    timers.fire()
    // Two independent facts, and the two signals must not be conflated: the
    // stronger signal goes only to a Windows-side child that is still there,
    // and the stop inside the distribution goes whatever `wsl.exe` did.
    expect(child.killed).toEqual(['SIGTERM'])
    expect(calls[1]).toEqual(['/usr/bin/wsl.exe', '-d', 'Ubuntu', '-e', 'sh', '-c', 'kill -TERM 4321'])
  })

  itHostRoute('stops the Linux process when the fake `wsl.exe` dies at once on `SIGTERM`', async () => {
    // The same case end to end, with the real double: this `wsl.exe` does not
    // hold on `SIGTERM` (the case above does), so it dies the moment the
    // console kills it and the CLI it started is left as an orphan inside the
    // distribution -- the state F24 describes. The console must still send the
    // stop, and the evidence that it arrived is the stub `fugaro`'s own report
    // of the signal.
    //
    // Real timers, because the ordering that matters is between a real
    // process's death and the grace, and the fake is a real process. The
    // deadline is generous because the pid line has to have been read before
    // it fires -- the double is a Node process and this machine may be busy --
    // while what the case itself depends on is narrower: the grace is long
    // enough that the fake's death has certainly been seen, which on Windows is
    // the normal case rather than a race.
    const directory = freshDirectory()
    const wsl = installWslStub(join(directory, 'windows'), {
      distros: TWO,
      scenario: { commands: { version: { stdout: '1.4.2\n', hold: true } } },
    })
    const pending = runToCompletion(wslPlanIn(wsl, 'cli.version'), { timeoutMs: 2_000, shutdownGraceMs: 250 })
    const refusal: Promise<SpawnTimeout> = pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )
    const timeout = await refusal
    expect(timeout.message).not.toContain('may still be running')

    await waitFor(() => spawnReports(wsl).length === 2)
    const stop = spawnReports(wsl)[1]
    expect(stop?.distro).toBe('Ubuntu')
    expect(stop?.argv.slice(0, 5)).toEqual(['-d', 'Ubuntu', '-e', WSL_SHELL_PROGRAM, WSL_SHELL_FLAG])

    await waitFor(() => wsl.stub.kills().length === 1)
    const killedChild = only(wsl.stub.kills())
    expect(killedChild.signal).toBe('SIGTERM')
    expect(killedChild.argv).toEqual(['version'])
  })

  it('states the residual when the wrapper has not reported a pid', async () => {
    // D6(a)'s residual window, said on the screen rather than left implicit.
    // The one case it covers is "the console cannot name the process": the
    // wrapper prints its line before it `exec`s, so a child that has started has
    // reported -- but a deadline that fires while the distribution is still
    // starting (a cold distribution takes seconds, U15) arrives before the line
    // does. The console then says so rather than inventing a pid, and sends no
    // stop.
    //
    // The sentence is refused **at the grace**, not at the deadline: a pid can
    // still arrive during those two seconds, and the console must not tell the
    // operator the process may be running after it has just stopped it. The
    // case where it does arrive in time is its own test below.
    const directory = freshDirectory()
    const plan = planFor('cli.version', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const calls: string[][] = []
    const child = scriptedChild()
    const spawner = ((command: string, args: readonly string[]) => {
      calls.push([command, ...args])
      return child
    }) as ChildSpawner

    const timers = manualTimers()
    const pending = runToCompletion(plan, { spawner, timers, timeoutMs: 100, shutdownGraceMs: 50 })
    const refusal: Promise<SpawnTimeout> = pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )
    timers.fire()
    // The Windows-side child is still stopped first: the residual is about the
    // process *inside* the distribution, not about the one the console owns.
    expect(child.killed).toEqual(['SIGTERM'])
    timers.fire()
    expect(child.killed).toEqual(['SIGTERM', 'SIGKILL'])
    // No second call: a pid the console does not have is not a pid it guesses.
    expect(calls).toHaveLength(1)
    // ...and the sentence the read is refused with carries the window, because
    // the grace is over and the pid never came.
    expect((await refusal).message).toContain('may still be running')
  })

  it('names a pid that arrives during the grace, and states no residual', async () => {
    // The same deadline with the wrapper's line landing a moment late -- what a
    // cold distribution does: `wsl.exe` is still booting when the read's
    // deadline fires, and the shell prints its pid while the grace is running.
    // Reading the pid once, at stop time, would leave the stop naming nothing
    // while the process it could have named kept running inside the
    // distribution, and would refuse the read with a residual that is untrue by
    // the time the operator reads it.
    const directory = freshDirectory()
    const plan = planFor('cli.version', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const calls: string[][] = []
    const child = scriptedChild()
    const spawner = ((command: string, args: readonly string[]) => {
      calls.push([command, ...args])
      return child
    }) as ChildSpawner
    const timers = manualTimers()
    const pending = runToCompletion(plan, { spawner, timers, timeoutMs: 100, shutdownGraceMs: 50 })
    const refusal = pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )
    // The deadline fires with nothing on stderr: no pid, so no stop yet.
    timers.fire()
    expect(child.killed).toEqual(['SIGTERM'])
    // The wrapper's line arrives inside the grace window.
    child.emitStderr(`${wrapperMarkerOf(plan)} 4321\n`)
    timers.fire()
    // The stop names the pid that arrived, and exactly once: the stale read is
    // not used as well.
    expect(calls[1]).toEqual(['/usr/bin/wsl.exe', '-d', 'Ubuntu', '-e', 'sh', '-c', 'kill -TERM 4321'])
    expect(calls).toHaveLength(2)
    // The process was named, so there is no window to write down.
    expect((await refusal).message).not.toContain('may still be running')
  })

  itHostRoute('feeds a watch stream through the wrapper exactly as on the host route', async () => {
    // T-F3 (F28, F29): the wrapper is not allowed to change the feed. The same
    // scenario runs on both routes and the two must produce the same frames, the
    // same notices and the same end.
    //
    // The scenario is the two things the plan names. A line ends `\r\n` -- which
    // `decodeFeedLine` strips -- and the child's stdout is written as **bytes**
    // with the cut **inside a multi-byte character**, so the two chunks on the
    // pipe are not text on their own and only a `StringDecoder` that remembers
    // the partial character reassembles the document. `split` cannot do that
    // (it cuts the string, and a string has no half a character); `splitBytes`
    // can, and the cut is computed here from the bytes rather than guessed.
    const document = '{"kind":"live","day":"2026-01-01","note":"héllo ✓"}'
    const stdout = `${document}\r\nno budget backend: showing run records only\n`
    const check = Buffer.from('✓', 'utf8')
    const splitBytes = Buffer.from(stdout, 'utf8').indexOf(check) + 1
    // The cut is inside the character, which is what makes this the case.
    expect(Buffer.from(stdout, 'utf8').subarray(splitBytes - 1, splitBytes + 1)).toEqual(check.subarray(0, 2))

    // The child writes its lines and then **refuses** (status 1): the feed then
    // settles on the child's own end on both routes, which is a fact about the
    // child rather than a moment a test picked -- and the sentence it ends with
    // is compared too, so the wrapper's own marker line is asserted absent
    // (T-F1) as well as asserted equal.
    const scenario = { commands: { watch: { stdout, splitBytes, delayMs: 5, code: 1 } } }

    const hostDirectory = freshDirectory()
    const host = installStub(hostDirectory, scenario)
    const hostPlan = planFor('live.watch', {}, {
      target: { project: PROJECT },
      binaryPath: host.binary,
      directory: hostDirectory,
      appEnv: {},
    })
    const directory = freshDirectory()
    const wsl = installWslStub(join(directory, 'windows'), { distros: TWO, scenario })
    const wslPlan = wslPlanIn(wsl, 'live.watch')

    const seen = async (plan: SpawnPlan): Promise<{ frames: unknown[]; notices: string[]; end: SidecarEnd | null }> => {
      const frames: unknown[] = []
      const notices: string[] = []
      let end: SidecarEnd | null = null
      startSidecar(plan, {
        onFrame: (frame) => frames.push(frame),
        onNotice: (notice) => notices.push(notice.text),
        onRestart: () => undefined,
        onEnded: (ended) => {
          end = ended
        },
        // A fixed clock: every frame carries a `receivedAt` stamp, and the two
        // routes run one after the other, so a wall clock would make the frames
        // differ whenever the two runs straddle a second.
      }, { clock: () => new Date('2026-01-01T00:00:00Z') })
      await waitFor(() => end !== null)
      return { frames, notices, end }
    }

    const fromHost = await seen(hostPlan)
    const fromWsl = await seen(wslPlan)
    expect(fromWsl.frames).toEqual(fromHost.frames)
    expect(fromWsl.notices).toEqual(fromHost.notices)
    expect(fromWsl.end).toEqual(fromHost.end)
    // The document arrived **whole** on both routes: the character cut in half
    // by the pipe was put back together, and the line was not dropped as a
    // fragment (which is what a lost `StringDecoder` would do with it).
    expect(fromHost.notices).toHaveLength(1)
    expect(fromWsl.frames).toHaveLength(1)
    const frame = fromWsl.frames[0] as { document?: Record<string, unknown> } | undefined
    expect(frame?.document?.['note']).toBe('héllo ✓')
  })

  itHostRoute('stops a read whose pipe outlives the child at the deadline, through the wrapper', async () => {
    // T-F5 (F25): the read deadline is the backstop, and on this route it is
    // load-bearing -- the wrapper adds a relay and the distribution a session,
    // and either can hold the pipe open after the process that wrote to it has
    // gone. So the fake here **outlives its child with stdout still open**: the
    // CLI exits normally, and the reader sees no `close`.
    //
    // The assertions are both halves of the rule: nothing settles the read
    // before the deadline (a reader that settled on `exit` would hand back a
    // torn document here, which is the failure `close`-not-`exit` prevents),
    // and it settles **at** the deadline rather than never.
    const directory = freshDirectory()
    const wsl = installWslStub(join(directory, 'windows'), {
      distros: TWO,
      scenario: { commands: { version: { stdout: '1.4.2\n' } } },
      lingersAfterChild: true,
    })
    const timers = manualTimers()
    const pending = runToCompletion(wslPlanIn(wsl, 'cli.version'), { timers, timeoutMs: 90_000, shutdownGraceMs: 50 })
    await waitFor(() => wsl.children().length === 1)
    let settled = false
    void pending.then(
      () => {
        settled = true
      },
      () => {
        settled = true
      },
    )
    // The CLI has run and exited; the pipe is still open, and nothing has
    // settled the read.
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(settled).toBe(false)
    expect(timers.fired()).toEqual([])

    timers.fire()
    const error: SpawnTimeout = await pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (thrown: SpawnTimeout) => thrown,
    )
    expect(error).toBeInstanceOf(SpawnTimeout)
    expect(error.message).toContain('did not finish within 90s')
    expect(timers.fired()).toEqual([90_000])
    // The child was stopped rather than left behind, exactly as on a timeout
    // anywhere else in this module: the shutdown grace is armed, and its
    // `SIGKILL` is the escalation for a process that ignores the `SIGTERM`.
    expect(timers.pending()).toBe(1)
  })

  itHostRoute('refuses a hostile word before the shell, and quotes every word that reaches it', async () => {
    // The binding carry-over from Part C's review, in the two layers Parts D and
    // F give it. The CLI's argv is built from a project name, a checkout and a
    // config path, and `isSafeInstallationValue` deliberately admits `$`, a
    // backtick, `;`, `|`, `&`, `(`, `)`, quotes and a space in them. With
    // `shell: false` and an array argv those are harmless; inside a `sh -c`
    // script they are a subshell, a word break and a command separator.
    //
    // Layer 1 (Part D): such a word never reaches the script at all -- `planFor`
    // refuses it before any process exists, and that refusal wins.
    const hostile = '/tmp/a b/$(id)/`id`;rm -rf/x|y&z(q)w\'e"r'
    const directory = freshDirectory()
    const wsl = installWslStub(join(directory, 'windows'), {
      distros: TWO,
      scenario: { commands: { 'budget show': { stdout: '{"ok":true}\n' } } },
    })
    const planWith = (configPath: string): SpawnPlan =>
      planFor('budget.show', {}, {
        target: { project: PROJECT, configPath },
        binaryPath: '',
        directory: wsl.stub.directory,
        appEnv: {},
        wsl: { distro: 'Ubuntu', directory: wsl.stub.directory, executable: wsl.binary },
      })
    for (const word of [hostile, '/tmp/a\\b', '/tmp/a\nb', 'a\u0000b']) {
      expect(() => planWith(word), JSON.stringify(word)).toThrow()
    }
    expect(wsl.calls()).toBe(0)

    // Layer 2 (Part F): the words that do pass are still each single-quoted in
    // the script, with the one quoting function there is -- so a later widening
    // of layer 1 does not by itself open a shell injection.
    expect(shellQuoteWord(hostile)).toBe(`'${hostile.replaceAll("'", `'\\''`)}'`)
    expect(() => shellQuoteWord('a\u0000b')).toThrow(/NUL/)
    const plan = planWith('/home/dimi/.config/fugaro/config.toml')
    expect(plan.wrapper?.words[2]).toContain(`'--config' '/home/dimi/.config/fugaro/config.toml'`)
    const result = await runToCompletion(plan, { timeoutMs: 10_000 })
    expect(result.code).toBe(0)
    // The child received the word as one argument: the report is the child's
    // own account of the argv it was handed.
    const child = only(wsl.children())
    expect(child.argv[0]).toBe('budget')
    expect(child.argv.filter((word) => word === '/home/dimi/.config/fugaro/config.toml')).toHaveLength(1)
  })

  itHostRoute('sends the stop as an argv array with shell false, and refuses a pid line it cannot trust', async () => {
    // The stop is spawned like every other child (rule 1): the distribution is
    // its own argv word, `-e` separates it from the distribution's, and
    // `shell: false` is what keeps a word from being re-parsed. The pid comes
    // off the wrapper's stderr line, and a line that does not hold digits yields
    // **no** stop -- `sh -c` is handed a command line, so an unvalidated value
    // there is the injection surface `shellQuoteWord` closes for the CLI's argv.
    const directory = freshDirectory()
    const plan = planFor('cli.version', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', directory, executable: '/usr/bin/wsl.exe' },
    })

    const calls: { command: string; args: readonly string[]; options: SpawnOptionsLike }[] = []
    const child = scriptedChild()
    const spawner = ((command: string, args: readonly string[], options: SpawnOptionsLike) => {
      calls.push({ command, args, options })
      return child
    }) as ChildSpawner

    const timers = manualTimers()
    const pending = runToCompletion(plan, { spawner, timers, timeoutMs: 100, shutdownGraceMs: 50 })
    // The wrapper's own line, as the shell prints it: the marker and the pid it
    // is about to become, on stderr.
    child.emitStderr(`${wrapperMarkerOf(plan)} 4321\n`)
    const refusal = pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )
    timers.fire()
    // The pid was read, so there is no residual to state: the stop below names
    // it.
    expect((await refusal).message).not.toContain('may still be running')
    timers.fire()

    expect(calls).toHaveLength(2)
    const stop = calls[1]
    expect(stop?.command).toBe('/usr/bin/wsl.exe')
    expect(stop?.args).toEqual(['-d', 'Ubuntu', '-e', 'sh', '-c', 'kill -TERM 4321'])
    expect(stop?.options.shell).toBe(false)
    expect(stop?.options.cwd).toBe(directory)
    // Nothing was read from a file and nothing is left behind: the pid is a
    // number the console parsed, and there is no path in the stop at all.
    expect(stop?.args.join(' ')).not.toContain('/')

    // A line that says something else is not a pid: no stop at all, and the
    // residual is stated instead of a word becoming shell syntax.
    const hostile = scriptedChild()
    const hostileCalls: string[][] = []
    const hostileSpawner = ((command: string, args: readonly string[]) => {
      hostileCalls.push([command, ...args])
      return hostile
    }) as ChildSpawner
    const secondTimers = manualTimers()
    const secondPending = runToCompletion(plan, {
      spawner: hostileSpawner,
      timers: secondTimers,
      timeoutMs: 100,
      shutdownGraceMs: 50,
    })
    hostile.emitStderr(`${wrapperMarkerOf(plan)} 4321; rm -rf /\n`)
    const secondRefusal = secondPending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )
    secondTimers.fire()
    secondTimers.fire()
    expect(hostileCalls).toHaveLength(1)
    // The line is not a pid, so the window is the whole of the cancellation and
    // the sentence says so -- refused at the grace, after the second read also
    // found no number to name.
    expect((await secondRefusal).message).toContain('may still be running')
  })

  it('reads the wrapper’s line through a UTF-16LE warning, and stops the pid it names', async () => {
    // SECURITY-SENSITIVE, and the first defect the review of `#981` found. A
    // `wsl.exe` that prints its own relay warning in UTF-16LE -- U9's build,
    // where the `WSL_UTF8` switch is ignored -- puts `\r\0\n\0` at the end of
    // the warning, so a reader that split on `\n` looked at a line *beginning
    // with a NUL* and missed the wrapper's line entirely. What that cost, in the
    // console's own facts: a CLI that started was reported `wrapperStarted` false
    // (so `probeVersion` reads `wsl.exe`'s state as the installation's), the
    // exit status was nulled, and a cancellation named no pid -- which is the
    // orphan inside the distribution F24 is about.
    const directory = freshDirectory()
    const plan = planFor('cli.version', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const calls: string[][] = []
    const child = scriptedChild()
    const spawner = ((command: string, args: readonly string[]) => {
      calls.push([command, ...args])
      return child
    }) as ChildSpawner
    const timers = manualTimers()
    const pending = runToCompletion(plan, { spawner, timers, timeoutMs: 100, shutdownGraceMs: 50 })
    // The bytes the warning puts on the pipe, as this console's UTF-8 read sees
    // them, and then the wrapper's own line -- which the distribution's `printf`
    // writes as UTF-8.
    const utf16 = Buffer.from('wsl: a relay warning\r\n', 'utf16le').toString('utf8')
    child.emitStderr(`${utf16}${wrapperMarkerOf(plan)} 4321\n`)
    const refusal = pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )
    timers.fire()
    timers.fire()
    const refused = await refusal
    // A child inside the distribution started, so the timeout is the CLI's state
    // and not "WSL is not installed" (T-F1, F26).
    expect(refused.wrapperStarted).toBe(true)
    // ...and the pid was read off the line the NULs were in front of, so the stop
    // reaches inside the distribution instead of being a residual.
    expect(calls[1]).toEqual(['/usr/bin/wsl.exe', '-d', 'Ubuntu', '-e', 'sh', '-c', 'kill -TERM 4321'])
    expect(refused.message).not.toContain('may still be running')
  })

  it('sends no stop for a pid a line the CLI wrote names', async () => {
    // SECURITY-SENSITIVE, and the second defect the review of `#981` found: the
    // reviewer's probe. The line read off stderr becomes a `kill -TERM <pid>` run
    // inside the distribution **as the operator's user** (`wslStopArgs`), so a
    // marker a CLI can print is a kill a CLI can aim: the probe was
    // `<utf16 warning><marker> 4242\n<marker> 1\n` against the fixed sentence,
    // and it named pid 1 inside the distribution.
    //
    // The fix is the nonce, and this is the case that proves it: the CLI echoes
    // the exact text the console used to accept, twice, with two pids -- and
    // neither is named. The mutation this catches: match the prefix rather than
    // the plan's own marker (drop the nonce), and `calls` grows a second entry.
    const directory = freshDirectory()
    const plan = planFor('cli.version', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const calls: string[][] = []
    const child = scriptedChild()
    const spawner = ((command: string, args: readonly string[]) => {
      calls.push([command, ...args])
      return child
    }) as ChildSpawner
    const timers = manualTimers()
    const pending = runToCompletion(plan, { spawner, timers, timeoutMs: 100, shutdownGraceMs: 50 })
    const utf16 = Buffer.from('Windows Subsystem for Linux has no installed distributions.\r\n', 'utf16le').toString(
      'utf8',
    )
    child.emitStderr(`${utf16}${WSL_WRAPPER_MARKER_PREFIX} 4242\n${WSL_WRAPPER_MARKER_PREFIX} 1\n`)
    const refusal = pending.then(
      () => {
        throw new Error('the read was expected to be refused')
      },
      (error: SpawnTimeout) => error,
    )
    timers.fire()
    timers.fire()
    const refused = await refusal
    // One child, and it is the CLI's: no stop went into the distribution at all.
    expect(calls).toHaveLength(1)
    // A forged line is not the wrapper's, so nothing started as far as this
    // console can tell, and the refusal says what it could not do rather than
    // naming a process the CLI chose.
    expect(refused.wrapperStarted).toBe(false)
    expect(refused.message).toContain('may still be running')
  })

  it('stops a feed inside the distribution too, on the pid the wrapper reported', async () => {
    // T-F4 for the supervisor's own stop, which is the path `LiveFeed.stop()`
    // and app quit take: the same second half as the one-shot read's, and the
    // pid comes off the same line -- this child's line, because a restarted
    // feed has a new child and the head is cleared with the stderr it came on.
    const directory = freshDirectory()
    const plan = planFor('live.watch', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const calls: string[][] = []
    const child = scriptedChild()
    const timers = manualTimers()
    const notices: string[] = []
    const sidecar = startSidecar(
      plan,
      {
        onFrame: () => undefined,
        onNotice: (notice) => notices.push(notice.text),
        onRestart: () => undefined,
        onEnded: () => undefined,
      },
      {
        spawner: ((command: string, args: readonly string[]) => {
          calls.push([command, ...args])
          return child
        }) as ChildSpawner,
        timers,
      },
    )
    child.emitStderr(`${wrapperMarkerOf(plan)} 4321\n`)
    const stopping = sidecar.stop()
    expect(child.killed).toEqual(['SIGTERM'])
    timers.fire()
    expect(child.killed).toEqual(['SIGTERM', 'SIGKILL'])
    expect(calls[1]).toEqual(['/usr/bin/wsl.exe', '-d', 'Ubuntu', '-e', 'sh', '-c', 'kill -TERM 4321'])
    // The pid was read, so there is no residual to state.
    expect(notices).toEqual([])
    child.close(null, 'SIGTERM')
    expect((await stopping).reason).toBe('stopped')

    // A feed whose wrapper reported no pid: the stop still happens on the
    // Windows side, and the operator is told what could not be reached.
    const other = scriptedChild()
    const otherCalls: string[][] = []
    const otherNotices: string[] = []
    const secondTimers = manualTimers()
    const second = startSidecar(
      plan,
      {
        onFrame: () => undefined,
        onNotice: (notice) => otherNotices.push(notice.text),
        onRestart: () => undefined,
        onEnded: () => undefined,
      },
      {
        spawner: ((command: string, args: readonly string[]) => {
          otherCalls.push([command, ...args])
          return other
        }) as ChildSpawner,
        timers: secondTimers,
      },
    )
    const secondStopping = second.stop()
    secondTimers.fire()
    expect(other.killed).toEqual(['SIGTERM', 'SIGKILL'])
    expect(otherCalls).toHaveLength(1)
    expect(otherNotices.join(' ')).toContain('may still be running')
    other.close(null, 'SIGTERM')
    await secondStopping
  })

  it('stops the feed’s process inside the distribution when `wsl.exe` is already gone', async () => {
    // The supervisor's stop and the one-shot read's share one condition, and
    // this is the case that holds them to it. `wsl.exe` dies from the
    // `SIGTERM` -- on Windows, `TerminateProcess`, within a tick -- so the
    // child is null by the time the grace fires, and a stop that returned there
    // would leave the CLI running inside the distribution while the screen said
    // the feed had stopped.
    const directory = freshDirectory()
    const plan = planFor('live.watch', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const calls: string[][] = []
    const child = scriptedChild()
    const timers = manualTimers()
    const sidecar = startSidecar(
      plan,
      {
        onFrame: () => undefined,
        onNotice: () => undefined,
        onRestart: () => undefined,
        onEnded: () => undefined,
      },
      {
        spawner: ((command: string, args: readonly string[]) => {
          calls.push([command, ...args])
          return child
        }) as ChildSpawner,
        timers,
      },
    )
    child.emitStderr(`${wrapperMarkerOf(plan)} 4321\n`)
    const stopping = sidecar.stop()
    expect(child.killed).toEqual(['SIGTERM'])
    child.close(143, 'SIGTERM')
    timers.fire()
    // The Windows-side child is gone, so there is nothing to escalate to --
    // and the stop inside the distribution is sent all the same.
    expect(child.killed).toEqual(['SIGTERM'])
    expect(calls[1]).toEqual(['/usr/bin/wsl.exe', '-d', 'Ubuntu', '-e', 'sh', '-c', 'kill -TERM 4321'])
    expect((await stopping).reason).toBe('stopped')
  })

  it('names a pid that arrives during the feed’s grace, and notices no window', async () => {
    // The supervisor's half of the cold-distribution case: the feed is stopped
    // while the distribution is still starting, and the wrapper's line lands
    // inside `SHUTDOWN_GRACE_MS`. The pid is read at the grace, not at the
    // stop: reading it once would skip the one `wsl.exe` that stops the
    // process, and would tell the operator the process "may still be running"
    // after the console had in fact killed it.
    const directory = freshDirectory()
    const plan = planFor('live.watch', {}, {
      target: { project: PROJECT },
      binaryPath: '',
      directory,
      appEnv: {},
      wsl: { distro: 'Ubuntu', executable: '/usr/bin/wsl.exe' },
    })
    const calls: string[][] = []
    const child = scriptedChild()
    const timers = manualTimers()
    const notices: string[] = []
    const sidecar = startSidecar(
      plan,
      {
        onFrame: () => undefined,
        onNotice: (notice) => notices.push(notice.text),
        onRestart: () => undefined,
        onEnded: () => undefined,
      },
      {
        spawner: ((command: string, args: readonly string[]) => {
          calls.push([command, ...args])
          return child
        }) as ChildSpawner,
        timers,
      },
    )
    const stopping = sidecar.stop()
    expect(child.killed).toEqual(['SIGTERM'])
    child.emitStderr(`${wrapperMarkerOf(plan)} 4321\n`)
    timers.fire()
    expect(calls[1]).toEqual(['/usr/bin/wsl.exe', '-d', 'Ubuntu', '-e', 'sh', '-c', 'kill -TERM 4321'])
    expect(calls).toHaveLength(2)
    expect(notices).toEqual([])
    child.close(null, 'SIGTERM')
    expect((await stopping).reason).toBe('stopped')
  })

  it('never terminates a distribution: `--terminate` is refused', () => {
    // D6(b) of docs/console-windows/implementation-plan.md. `wsl.exe
    // --terminate <distro>` would end every process in the distribution,
    // including the operator's own shells and anything else they have running
    // there: a console that can do that can destroy work it does not own, for a
    // cancellation it was not even asked to make. The one `wsl.exe` this route
    // sends beyond the spawn is the stop, and it names a single pid.
    // Comments are stripped first, and only then is the scan a scan of code:
    // this test's own subject is *named* in the comments beside the stop, which
    // is the opposite of a refusal being violated -- the rule is that no
    // `wsl.exe` is ever handed the word.
    const codeOnly = (source: string): string =>
      source.replace(/\/\*[\s\S]*?\*\//g, '').split('\n').map((line) => line.replace(/\/\/.*$/, '')).join('\n')
    for (const file of ['spawn.ts', 'wsl.ts']) {
      const code = codeOnly(readFileSync(join(SOURCE_ROOT, 'main', file), 'utf8'))
      expect(code, `${file} terminates a distribution`).not.toContain('--terminate')
      expect(code, `${file} shuts WSL down`).not.toContain('--shutdown')
    }
  })

  it('names the stop’s own words for wsl.exe, never for the CLI', () => {
    // `wslStopArgs` is the second invocation's whole argv, and the pid is a
    // **number**: the value comes off the wrapper's own stderr line, and a line
    // that said anything else would be shell syntax in a `sh -c` command line.
    expect(wslStopArgs({ distro: 'Ubuntu-22.04', pid: 4321 })).toEqual([
      '-d',
      'Ubuntu-22.04',
      '-e',
      'sh',
      '-c',
      'kill -TERM 4321',
    ])
    // ...and the CLI's own surface assertion refuses these words by name: they
    // are `wsl.exe`'s, and a design that put them in the CLI's argv would have
    // to widen `SPAWN_FLAGS` to admit them.
    for (const word of wslStopArgs({ distro: 'Ubuntu', pid: 1 }).filter((word) => word.startsWith('-'))) {
      expect([...WSL_PREFIX_FLAGS, WSL_SHELL_FLAG], word).toContain(word)
      expect(SPAWN_FLAGS, word).not.toContain(word)
    }
    // The distribution is held to the plan's own rules (Part D's alphabet, then
    // `assertWslPrefix`), and the pid to a positive integer: a stop that would
    // name anything else is refused rather than sent.
    for (const distro of ['-sneaky', 'My Linux', 'Ubuntu;x', '$(id)', '']) {
      expect(() => wslStopArgs({ distro, pid: 1 }), distro).toThrow(/not a WSL distribution name/)
    }
    for (const pid of [0, -1, 1.5, Number.NaN, Number.POSITIVE_INFINITY]) {
      expect(() => wslStopArgs({ distro: 'Ubuntu', pid }), String(pid)).toThrow(/not a process id/)
    }
  })

  it('reads the wrapper’s line wherever wsl.exe puts it on the pipe', () => {
    // T-F1/T-F4 and the reason this is not a `startsWith`: `wsl.exe` prints its
    // own relay warnings on stderr before the distribution's command runs, so
    // the wrapper's line is regularly not the first thing on the pipe. A reader
    // that insisted on offset zero would call a shell that did start a shell
    // that did not, and would leave the console's own sentence -- pid and all --
    // on the operator's screen.
    const marker = SOME_MARKER
    const line = `${marker} 4321`
    expect(wrapperPidIn(`${line}\n`, marker)).toBe(4321)
    expect(wrapperPidIn(`wsl: a relay warning\nthe CLI said something\n${line}\n`, marker)).toBe(4321)
    // A CRLF from a relay that translated line endings is the same line.
    expect(wrapperPidIn(`${line}\r\n`, marker)).toBe(4321)
    // A line the CLI printed that merely *contains* the text is the CLI's own:
    // only a line that starts with the marker is the wrapper's.
    expect(wrapperPidIn(`the CLI said: ${line}\n`, marker)).toBeNull()
    // No line at all is no pid -- and that is a residual, not a guess.
    expect(wrapperPidIn('the CLI said something\n', marker)).toBeNull()
    // A pid that is not a plain positive integer is not a pid: `sh -c` is handed
    // a command line, so this is the injection surface.
    expect(wrapperPidIn(`${marker} 4321; rm -rf /\n`, marker)).toBeNull()
    expect(wrapperPidIn(`${marker} 0\n`, marker)).toBeNull()
    expect(wrapperPidIn(`${marker} -4321\n`, marker)).toBeNull()
    expect(wrapperPidIn(`${marker} 99999999999\n`, marker)).toBeNull()
    expect(wrapperPidIn(`${marker}\n`, marker)).toBeNull()
    // **A line for another marker is another spawn's line, and this is the
    // guard the whole fix turns on** (review of `#981`): a line the CLI wrote --
    // the fixed prefix, this console's own words, or a nonce that is not this
    // spawn's -- is not the shell's line, so it names no pid. The mutation this
    // catches: match the prefix instead of the marker (or drop the nonce from
    // the marker), and the forged pid below becomes a pid the console kills.
    expect(wrapperPidIn(`${WSL_WRAPPER_MARKER_PREFIX} 4242\n`, marker)).toBeNull()
    expect(wrapperPidIn(`${WSL_WRAPPER_MARKER_PREFIX} ${SOME_OTHER_NONCE} 4242\n`, marker)).toBeNull()
    // The first matching line is the one read, and the second is not consulted:
    // the wrapper prints one line, before `exec`, so a second is the CLI's own.
    expect(wrapperPidIn(`${line}\n${marker} 9999\n`, marker)).toBe(4321)
  })

  it('reads the wrapper’s line through the UTF-16LE warnings a wsl.exe leaves on the pipe', () => {
    // SECURITY-SENSITIVE, and the defect the review of `#981` found (review
    // finding 1). `WSL_UTF8=1` is set on every `wsl.exe` call, but U9 records
    // that the switch is not honoured on every build: on one that is not, this
    // console reads a warning that is UTF-16LE as UTF-8, which puts a NUL
    // between every pair of characters and turns its `\r\n` into `\r\0\n\0`.
    // Before the fix the wrapper's line was then missed entirely -- a started
    // CLI was reported `wrapperStarted=false`, its status was nulled, and a
    // cancellation named no pid -- which is what this case holds shut.
    const marker = SOME_MARKER
    const line = `${marker} 4321`
    // The bytes a UTF-16LE warning puts on the pipe, as this console reads them.
    const warning = (text: string): string => Buffer.from(text, 'utf16le').toString('utf8')
    // A warning with its own line ending: the NUL after the `\n` is what used to
    // land in front of the wrapper's line.
    const withEnding = `${warning('wsl: a relay warning\r\n')}${line}\n`
    expect(withEnding).toContain('\u0000')
    expect(wrapperPidIn(withEnding, marker)).toBe(4321)
    // A warning with **no** trailing newline: its last character's NUL is the
    // only boundary in front of the marker, and the two are one line.
    const glued = `${warning('wsl: a relay warning')}${line}\n`
    expect(wrapperPidIn(glued, marker)).toBe(4321)
    // A leading BOM is a boundary too: a `wsl.exe` answer that starts with one
    // must not hide the line behind it.
    expect(wrapperPidIn(`${'\uFEFF'}${line}\n`, marker)).toBe(4321)
    // And what the operator reads is the warning `wsl.exe` meant to print, with
    // the console's own line gone and the NULs with it.
    expect(withoutWrapperMarker(withEnding, marker)).toBe('wsl: a relay warning\r\n')
    expect(withoutWrapperMarker(glued, marker)).toBe('wsl: a relay warning')
  })

  it('removes the wrapper’s line from the sentence an operator reads', () => {
    const marker = SOME_MARKER
    const line = `${marker} 4321`
    // The wrapper's line goes, wherever it is, and wsl.exe's own warning -- which
    // is wsl.exe's and not the console's -- stays.
    expect(withoutWrapperMarker(`${line}\nthe CLI said no\n`, marker)).toBe('the CLI said no\n')
    expect(withoutWrapperMarker(`wsl: a relay warning\n${line}\nthe CLI said no\n`, marker)).toBe(
      'wsl: a relay warning\nthe CLI said no\n',
    )
    expect(withoutWrapperMarker(`wsl: a relay warning\r\n${line}\r\nthe CLI said no\r\n`, marker)).toBe(
      'wsl: a relay warning\r\nthe CLI said no\r\n',
    )
    // A CLI line that merely contains the text keeps its own text.
    expect(withoutWrapperMarker(`the CLI said: ${line}\n`, marker)).toBe(`the CLI said: ${line}\n`)
    // A line for another marker is not the console's and stays on the screen --
    // which is the visible half of "a second line is ignored", and the reason a
    // CLI cannot use the console's own words to hide its output.
    const forged = `${WSL_WRAPPER_MARKER_PREFIX} 4242\n`
    expect(withoutWrapperMarker(forged, marker)).toBe(forged)
    expect(withoutWrapperMarker(`${line}\n${line}\n`, marker)).toBe(`${line}\n`)
    // Nothing to remove: what arrived is what comes back, byte for byte.
    expect(withoutWrapperMarker('the CLI said no\n', marker)).toBe('the CLI said no\n')
    expect(withoutWrapperMarker('', marker)).toBe('')
    // ...and a plan with no wrapper at all (the host route) has no marker to look
    // for, so its stderr is handed back untouched rather than rewritten: this
    // console wrote nothing into that stream.
    expect(withoutWrapperMarker('the CLI said \u0000 no\n', null)).toBe('the CLI said \u0000 no\n')
  })

  it('cleans the UTF-16LE of a wsl.exe that never started a shell', () => {
    // The case where there is **no line to remove and still text to read** (review
    // of `#981`): `wsl.exe` failed before the shell ran -- the no-distro failure,
    // `wrapperStarted === false` -- so its whole stderr is its own warnings, and
    // on a build that ignores `WSL_UTF8` every byte of them is UTF-16LE. This
    // text is the whole answer an operator gets: `probeVersion` turns it into its
    // reason and the picker shows the same sentence, both through `cliSentence`,
    // which strips no control characters of its own, so the NULs are what the
    // operator would read. The mutation this catches: hand `stderr` back untouched
    // when no line matched.
    const failed = Buffer.from('Windows Subsystem for Linux has no installed distributions.\r\n', 'utf16le').toString(
      'utf8',
    )
    expect(failed).toContain('\u0000')
    expect(withoutWrapperMarker(failed, SOME_MARKER)).toBe(
      'Windows Subsystem for Linux has no installed distributions.\r\n',
    )
    // A leading BOM goes the same way, with nothing to remove behind it.
    expect(withoutWrapperMarker(`${'\uFEFF'}wsl: a warning\n`, SOME_MARKER)).toBe('wsl: a warning\n')
  })
}, 30_000)
