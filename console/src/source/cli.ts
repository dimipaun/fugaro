// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The v1 FugaroSource: the installed `fugaro` as a sidecar (design D1, Option A).
//
// This file is the join between the data plane (`src/source/source.ts`) and the
// one child process (`src/main/spawn.ts`). It holds no credential, reads no
// database, reads no config file and knows no field of any document: it resolves
// a binary, builds a plan for each read, runs it, and turns what comes back into
// a `Snapshot`, a `TextSnapshot` or a `SourceRefusal` whose message is the CLI's
// own sentence.
//
// Four things are decided here that are not decided in `spawn.ts`:
//
//   1. **which installation** -- the `SpawnTarget` (project, and the config path
//      when the installation has one) comes from the operator's chosen
//      installation and from nowhere else. There is no fallback to the ambient
//      environment: a Finder-launched app has no project configured, so a source
//      that "defaulted" would read whatever installation the login shell
//      happened to select, which is the defect design section 3.4 rule 3 names.
//   2. **which directory** -- the installation's checkout when it has one, else
//      the private directory `privateWorkingDirectory` owns. Never `/`.
//   3. **`doctor --dir <directory>`, never `--strict`** -- outside a checkout
//      doctor's `plugin-pin` check is a warning, and `--strict` turns that
//      warning into a failure about the checkout rather than about the
//      environment the screen draws.
//   4. **when a refused read becomes which sentence.** The CLI exits 1 and
//      prints `fugaro: <sentence>` for every read it refuses, and that sentence
//      is what a screen shows (design section 6.3). This module does not add a
//      word to it, and does not translate it.
//
// And the last section is the **installation store**, which is where the
// add-an-installation check lives. It is a spawn and not a file read, for rule
// 7's reason: **the app never reads the operator's config; the CLI is the
// reader.** So an installation with a checkout is verified by running one
// allow-listed `doctor --json` with the checkout as the child's working
// directory, and a checkout that belongs to another project is refused with the
// CLI's own `this checkout belongs to project %s; --project says %s`
// (`internal/localcfg/select.go`) -- and **not stored**, because storing it
// would leave every screen refused later, one refusal per command, with nothing
// on screen explaining why.

import {
  GraphStreamGate,
  MAX_FEED_LINE_LENGTH,
  SPAWN_COMMANDS,
  assertSpawnSurface,
  binDirectories,
  cliSentence,
  decodeFeedLine,
  keyedArguments,
  planFor,
  privateWorkingDirectory,
  resolveBinary,
  resolveInstalledBinary,
  runToCompletion,
  sameArgv,
  startSidecar,
} from '../main/spawn'
import type {
  BinaryRefusalKind,
  BinaryResolution,
  ChildSpawner,
  JSONObject,
  Notice,
  RoadmapMoveWords,
  SettingsEditPhase,
  Sidecar,
  SpawnOperationName,
  SpawnPlan,
  SpawnTarget,
} from '../main/spawn'
import { createSpawnLog } from '../main/spawnlog'
import type { SpawnLogWriter } from '../main/spawnlog'
import type { OperationName, ValidatedArguments } from '../main/ipc'
import { graphScopeIsNamed } from '../main/ipc'
import { MAX_TEXT_INPUT_LENGTH } from '../shared/sanitize'
import {
  ORCHESTRATOR_MAP_CLI_FLOOR,
  licenceKeySupported,
  noApplySupported,
  orchestratorMapSupported,
  planStatusNoMergesSupported,
  planStatusWindowSupported,
} from '../shared/version'
import {
  SourceRefusal,
  refusalFrom,
  GRAPH_SCOPE_ALL,
  NO_GRAPH_SCOPE,
  NO_NAMED_SCOPE,
  NO_ORCHESTRATOR_MAP_BUILD,
  NO_PLAN_CHECKOUT,
  NO_PLAN_NO_MERGES,
  NO_PLAN_WINDOW,
  NO_ROADMAP_NODE,
  NO_ROADMAP_READ,
  NO_ROADMAP_RELEASE,
  ROADMAP_MOVE_MOVED,
  SETTINGS_EDIT_MOVED,
  orchestratorMapFloorRefusal,
} from './source'
import type {
  FeedEnd,
  FugaroSource,
  InstallationRef,
  JSONDoc,
  LiveFeed,
  RoadmapMoveAnswer,
  RoadmapMoveOutcome,
  SettingsEditSpawn,
  Snapshot,
  TextSnapshot,
  Unsubscribe,
} from './source'

/**
 * FIRST_FRAME_BUDGET_MS is how long `current()` waits for a feed's first
 * document before it gives up and says so. Task 0.2 section 10.1 measures the
 * CLI's own first document at `watchFirstFrame` plus one tick (about six
 * seconds), so this is generously more than twice that: it exists so a screen
 * that asked for a snapshot is *told* something rather than left waiting, and it
 * is not a claim about how fast the CLI is.
 */
export const FIRST_FRAME_BUDGET_MS = 15_000

/**
 * MAX_LIVE_FEEDS is how many `fugaro watch` children one source keeps at once.
 * A subscription is keyed by its argv, so every distinct valid repository is a
 * distinct child; without a ceiling a renderer that walked through repositories
 * would leave one process per name running until quit. Past this many, the
 * least recently used feed is stopped (its child gets `SIGTERM`) and dropped.
 */
export const MAX_LIVE_FEEDS = 4

/**
 * FEED_STALE_AFTER_SECONDS is `watch.StaleAfter` (`internal/watch/state.go`):
 * the per-stream silence, keep-alives counting as events, after which the CLI's
 * own `connection.state` becomes `stale`. It is the console's number too --
 * design section 6.3's stale banner is the same 45 s, because a console that
 * bannered at its own threshold would be telling the operator about a silence
 * the CLI it is reading does not call one. It is stated here, beside the code
 * that measures the silence off the source's own clock (§10.11 item 2: the
 * child does not exit on a dead stream, so the console needs its own staleness
 * clock), and `live.ts`'s `LIVE_STALE_AFTER_SECONDS` is the screen's copy of
 * the same fact: `degraded.spec.ts` asserts the two cannot drift.
 */
export const FEED_STALE_AFTER_SECONDS = 45

/**
 * PLAN_STATUS_MIN_INTERVAL_MS is how long `plan.status` serves the document it
 * already read before it runs the child again: the dependency-graph plan's
 * GV2.1 fixes the refresh at "on demand, at most once a minute, never per watch
 * frame". The read is the most expensive one this surface has -- it walks a
 * repository's `docs/` and joins the runs -- and a screen that redraws it on
 * every live frame would run it several times a minute for a graph that changes
 * when a plan file changes.
 *
 * The cached answer is the snapshot the read actually produced, stamped with the
 * console clock of that read, and not a re-stamp: a screen that showed a fresh
 * time over a minute-old document would be inventing a reading. A call inside
 * the interval answers that document; a call outside it runs the child.
 */
export const PLAN_STATUS_MIN_INTERVAL_MS = 60_000

/**
 * GRAPH_READ_MIN_INTERVAL_MS is the same floor for `graph.read` (the graph
 * plan's CG9a): the read is one child per scope, it walks the project's stored
 * view and joins the nodes it holds, and the document changes when the
 * coordinator's sweep writes rather than per frame. The plan gives the graph
 * read the plan read's cadence -- "on demand, at most once a minute" -- and a
 * screen whose scope dropdown is clicked through would otherwise spawn once per
 * press for a document that cannot have moved.
 *
 * What is cached is the snapshot the read produced, stamped with the console
 * clock of that read and never re-stamped, exactly as `PLAN_STATUS_MIN_INTERVAL_MS`
 * above; the scope is part of the key, because one scope's document is not
 * another's.
 *
 * The feed this command's `--watch` form is (`subscribeGraph`) holds the same
 * floor **for a feed that has ended**: a child that exits at once leaves a
 * refusal and no stream, and the poll that finds it gone is answered with that
 * refusal rather than with another child a second (`lazyFeed`).
 */
export const GRAPH_READ_MIN_INTERVAL_MS = 60_000

/**
 * FeedSilence is what the console knows about how long the feed has been quiet:
 * the stamp of the newest frame it holds, the console's own clock when it
 * looked, the seconds between them, and whether that silence is a stale one.
 *
 * It is deliberately about **arrival**, not about the document's own `now`: a
 * frame that arrived two seconds ago and says the day rolled is not silence,
 * and a frame that has not arrived at all is silence no matter what the last one
 * claimed. `seconds` is `null` -- not `0` -- when no frame has arrived, which is
 * the availability rule every number on this console follows: a console that has
 * heard nothing has not measured a silence of zero seconds.
 */
export interface FeedSilence {
  /** the arrival stamp of the newest frame, or `null` when there is none */
  readonly since: string | null
  /** the console's own clock at the moment of the reading */
  readonly at: string
  /** whole seconds between `since` and `at`, or `null` with no frame */
  readonly seconds: number | null
  /** whether `seconds` is past `FEED_STALE_AFTER_SECONDS` */
  readonly stale: boolean
}

/**
 * feedSilence measures a feed's quiet. `latest` is the newest thing the console
 * received -- a `Snapshot`, a `TextSnapshot` or a `Notice`, all of which carry
 * `receivedAt` -- and `now` is the console's clock, passed in rather than read
 * here so that a test can hold a feed to an exact silence instead of to a
 * machine's speed.
 *
 * `at` is the clock reading in the same shape `receivedAt` uses (whole seconds,
 * `Z`), so the two stamps can be compared and drawn together without a second
 * formatter.
 */
export function feedSilence(
  latest: { readonly receivedAt: string } | null,
  now: Date,
): FeedSilence {
  const at = now.toISOString().replace(/\.\d{3}Z$/, 'Z')
  if (latest === null) {
    return { since: null, at, seconds: null, stale: false }
  }
  const arrived = Date.parse(latest.receivedAt)
  const measured = Date.parse(at)
  // A stamp the console itself wrote is always parseable; a frame's own stamp is
  // not used here at all. An unreadable one is the same fact as no frame: the
  // console cannot say how long it has been quiet, so it says `null`.
  const seconds = Number.isNaN(arrived) || Number.isNaN(measured) ? null : Math.max(0, Math.round((measured - arrived) / 1000))
  return {
    since: latest.receivedAt,
    at,
    seconds,
    stale: seconds !== null && seconds > FEED_STALE_AFTER_SECONDS,
  }
}

/**
 * FUGARO_INSTALL_COMMAND is the line the absent-binary screen offers, and it is
 * the README's own command rather than one this file invented:
 * `console/README.md` and `docs/release.md` both hand the cask as the install
 * step (`brew install dimipaun/tap/fugaro`). The console prints it and runs
 * nothing -- installing a binary is the operator's act, not the app's.
 *
 * **It is the host route's line, and not the console's only one** (F32). It is
 * a macOS (and Linux) install, so it is the answer for `no-binary` alone: on the
 * WSL route the CLI is a Linux binary inside a distribution, which Homebrew
 * neither installs nor reaches, and that route's install line is the procedure
 * in `docs/windows-cli/wsl.md`. Nothing here carries that line -- the three WSL
 * kinds carry the empty string, deliberately -- and it is the pages' own remedy
 * sentences in `renderer/screens/degraded.ts` that name the document rather than
 * retyping its commands.
 */
export const FUGARO_INSTALL_COMMAND = 'brew install dimipaun/tap/fugaro'

/**
 * USER_ERROR_EXIT is `ExitUserError` (`internal/cli/root.go`): the code the CLI
 * exits with when it refused something the operator can act on. One read of this
 * surface prints its answer and *then* exits with it (`repos.status`), so the
 * number is named here rather than written as a bare `1` at that one call site.
 */
const USER_ERROR_EXIT = 1

/**
 * ORCHESTRATOR_MAP_NOT_IN_BUILD is what a **core build's** stderr says for the
 * read's own argv. The `orchestrator` family is in the released tree and its
 * `map` subcommand is not: `ee/register` is what adds it, and the core parent
 * command neither carries the subcommand nor the `--json` flag the read passes,
 * so cobra fails on the first flag it does not know: `fugaro: unknown flag:
 * --json` for `orchestrator map --json --project <p>` (the argv `spawn.ts`
 * builds), the same word with `--project` or `--config` if one of those is
 * reached first. A CLI older than the family itself answers `unknown command
 * "map"` instead, so both shapes are matched. They are the one signature that
 * tells a build without the command apart from a version below the floor -- a
 * distinction the version line cannot make, since a core build's version is at
 * or above it (D3538).
 */
const ORCHESTRATOR_MAP_NOT_IN_BUILD = /unknown command "map"|unknown flag: --(json|project|config)/

/**
 * NoInstallationState is the console's state when there is no `fugaro` to read:
 * everything design section 6.3's first screen needs, with no document in it.
 * `renderer/screens/degraded.ts` draws it, and `degraded.spec.ts` holds one
 * built here to the renderer's own type, so the two cannot drift.
 *
 * **`kind` is the resolution's own** (`BinaryRefusalKind`, `src/main/spawn.ts`),
 * and it is the whole of what tells the four failures apart: one page is drawn
 * per kind, each with its own headline and its own remedy (Part G, T-G1). A
 * state that answered `no-binary` for a machine with no WSL would send the
 * operator to install a CLI they do not need.
 *
 * **What can build a state with a WSL kind is narrower than the four kinds**, and
 * it is worth knowing here rather than three modules away: `resolveBinary`
 * answers `no-binary` for every refusal of its own, and the three WSL kinds are
 * `resolveInstalledBinary`'s (`resolveInDistribution`), which no console call
 * site resolves through today -- so the carry-through in `CliSource.create` and
 * the four pages in `degraded.ts` are reached by the tests and the screenshots.
 * The screen a first run actually meets is `src/main/onboarding.ts`'s
 * `installCliState`, drawn by the picker and by the rail: it is not built from
 * this state at all, it takes the reason and the searched list, and it offers
 * `FUGARO_INSTALL_COMMAND` for every failure.
 */
export interface NoInstallationState {
  readonly kind: BinaryRefusalKind
  /** the resolution's own sentence, kept as the CLI-less reason it is */
  readonly reason: string
  /**
   * the install line the screen offers under `install it with`, or the empty
   * string when installing a CLI on this machine is not this kind's remedy.
   * `FUGARO_INSTALL_COMMAND` is `no-binary`'s answer; a machine with no WSL, or
   * no distribution this console can drive, is fixed by installing something no
   * command here installs, and the page's own sentence says so instead.
   *
   * The three WSL kinds carry the empty string and not `FUGARO_INSTALL_COMMAND`:
   * `brew install dimipaun/tap/fugaro` is not a Windows install and Homebrew is
   * not inside the distribution (F32), and the one command that would install
   * WSL installs nothing this console can then run. Their route's install line is
   * the procedure in `docs/windows-cli/wsl.md`, **pointed at** rather than
   * retyped (F32) -- and it is not drawn from here: these pages carry their
   * remedy as their own sentence, and that sentence is what names the procedure
   * (`degraded.ts`'s `NO_WSL_REMEDY` and the two beside it). The line is
   * therefore per route -- the command below for the host one, the document for
   * the WSL one -- and this field carries only the host route's.
   */
  readonly installCommand: string
  /**
   * every candidate the resolution looked at, in the order it looked. It is
   * empty for the three WSL kinds, and not because nothing was looked at: that
   * route asks `wsl.exe` and the distribution, and walks no directory on this
   * host -- so there is no count of host places to draw (F30's rule: the count,
   * and never the paths).
   */
  readonly searched: readonly string[]
}

/**
 * NoInstallation is thrown instead of a bare `SourceRefusal` when **binary
 * resolution** failed -- the operator has no `fugaro`, or the one they have
 * cannot say which version it is. It is still a `SourceRefusal` (so nothing that
 * catches one changes behaviour) carrying the resolution's own sentence, and it
 * adds the state a screen needs: this is not a refused read, it is a missing
 * program, and the screen that follows says what to install rather than which
 * read failed.
 */
export class NoInstallation extends SourceRefusal {
  override readonly name = 'NoInstallation'
  readonly state: NoInstallationState

  constructor(state: NoInstallationState) {
    super(state.reason)
    this.state = state
  }
}

/**
 * noInstallationState is the state, built from the resolution that failed --
 * which kind it failed as, and its own sentence.
 *
 * The candidate list is re-derived from the same `binDirectories` the resolution
 * walked, with the same options -- so the screen names the directories this
 * machine would actually be searched in, not a list written down twice. The
 * configured path is an *input* and not a field: it is one of those candidates,
 * and the screen draws the count of them and never a path.
 *
 * **Only `no-binary` walked them.** The three WSL kinds are answered by
 * `wsl.exe` and the distribution (`resolveInDistribution`), so they carry an
 * empty `searched` and no install command: their remedy is not a command on this
 * machine at all.
 */
export function noInstallationState(options: {
  readonly kind?: BinaryRefusalKind
  readonly reason: string
  readonly configuredPath?: string | undefined
  readonly home?: string
}): NoInstallationState {
  const kind = options.kind ?? 'no-binary'
  const walked = kind === 'no-binary'
  return {
    kind,
    reason: options.reason,
    installCommand: walked ? FUGARO_INSTALL_COMMAND : '',
    searched: walked
      ? binDirectories({
          ...(options.configuredPath === undefined ? {} : { configuredPath: options.configuredPath }),
          ...(options.home === undefined ? {} : { home: options.home }),
        })
      : [],
  }
}

/** CliSourceOptions is everything a v1 source is built from. `appEnv` is the
 * app's own environment, used for `HOME`, `TMPDIR`, `LANG`/`LC_ALL`, the five
 * `XDG_*` variables and binary resolution -- and for nothing else, because
 * `childEnvironment` reads no other key.
 *
 * `licenceKey` is the one value that does **not** come from `appEnv`: it is the
 * installation's key, read from the console's own store at the moment of the
 * spawn (`src/main/licence-store.ts`), and handed to the child in its
 * environment and never in an argv (S2.1, S2.7). It is a reader rather than a
 * string because a paste made while the console is running applies to the next
 * spawn, and because nothing here holds the key text between two of them. */
export interface CliSourceOptions {
  readonly target: SpawnTarget
  readonly configuredBinaryPath?: string | undefined
  readonly checkout?: string | undefined
  readonly appEnv?: Readonly<Record<string, string | undefined>>
  readonly licenceKey?: ((project: string) => string | undefined) | undefined
  readonly spawner?: ChildSpawner
  readonly spawnLog?: SpawnLogWriter
  /**
   * `resolver` replaces `resolveBinary` itself, and it is a seam for the same
   * reason `spawner` is: it is how a test reaches a resolution this machine
   * cannot produce. The shipped app leaves it out.
   *
   * It exists for exactly one fact: `resolveBinary` answers `no-binary` for
   * **every** refusal it makes, because the WSL route is `resolveInstalledBinary`
   * and nothing in `resolveBinary` reaches it. So a state that failed as one of
   * the three WSL kinds cannot be produced through `create` by any filesystem a
   * test can build, and the line that carries `resolution.kind` into the refusal
   * would otherwise be pinned by nothing.
   */
  readonly resolver?: ((request: Parameters<typeof resolveBinary>[0]) => Promise<BinaryResolution>) | undefined
  readonly home?: string
  readonly clock?: () => Date
  readonly firstFrameBudgetMs?: number
}

/**
 * CliSource is a `FugaroSource` and a little more: `installation` is the resolved
 * header, and `close` stops the feeds. The thirteen reads are one-liners over
 * `readDocument` and `readText`.
 */
export class CliSource implements FugaroSource {
  readonly installation: InstallationRef

  readonly #options: CliSourceOptions
  readonly #env: Readonly<Record<string, string | undefined>>
  readonly #directory: string
  readonly #log: SpawnLogWriter
  /** `#ownsLog` is whether `create` opened the log. A log the caller injected
   * is the caller's to close, as it is in `verifyCandidate`. */
  readonly #ownsLog: boolean
  readonly #clock: () => Date
  readonly #binaryPath: string
  /** The live feeds, keyed by the argv that produced them: one child per
   * subscription, not one per call. See `subscribeLive`. */
  readonly #feeds = new Map<string, LiveStream>()
  /**
   * `#roadmap` is the project's roadmap record as **this** source knows it: what
   * its own `graph --json` answers listed, and the one move it last showed. It
   * is `null` until a document has been read, which is what tells a move that
   * arrived first -- before any graph was drawn -- from one whose task the last
   * document simply did not carry; and it is per source rather than per process,
   * because `createBoundSource` builds one source per binding and closes it when
   * the installation, the checkout or the config changes, so nothing here
   * outlives the graph it was read out of.
   */
  #roadmap: RoadmapRecord | null = null

  private constructor(options: CliSourceOptions, bucket: ResolvedSource) {
    this.#options = options
    this.#env = options.appEnv ?? {}
    this.#directory = bucket.directory
    this.#log = bucket.log
    this.#ownsLog = bucket.ownsLog
    this.#clock = options.clock ?? ((): Date => new Date())
    this.#binaryPath = bucket.binaryPath
    this.installation = bucket.installation
  }

  /** create resolves the binary once, at startup, and refuses to build a source
   * around a binary whose version cannot be read. */
  static async create(options: CliSourceOptions): Promise<CliSource> {
    // Fail closed before anything is spawned: a spawn table that has drifted from
    // the IPC surface (or that drives something on the never table) is a console
    // that must not start.
    assertSpawnSurface(SPAWN_COMMANDS)

    const env = options.appEnv ?? {}
    const directory = options.checkout ?? privateWorkingDirectory()
    const log = options.spawnLog ?? createSpawnLog(env)
    const ownsLog = log !== options.spawnLog
    let resolution: BinaryResolution
    try {
      resolution = await (options.resolver ?? resolveBinary)({
        ...(options.configuredBinaryPath === undefined ? {} : { configuredPath: options.configuredBinaryPath }),
        appEnv: env,
        directory,
        target: options.target,
        ...(options.spawner === undefined ? {} : { spawner: options.spawner }),
        ...(options.home === undefined ? {} : { home: options.home }),
        log,
      })
    } catch (error) {
      if (ownsLog) log.close()
      throw error
    }
    if (!resolution.ok) {
      if (ownsLog) log.close()
      throw new NoInstallation(
        noInstallationState({
          // The resolution's own kind, carried rather than flattened to
          // `no-binary`: this is what the screen draws one page per (F26).
          kind: resolution.kind,
          reason: resolution.reason,
          configuredPath: options.configuredBinaryPath,
          ...(options.home === undefined ? {} : { home: options.home }),
        }),
      )
    }

    const installation: InstallationRef = {
      binaryPath: resolution.path,
      version: resolution.version,
      project: options.target.project,
      // Passed through, not re-derived: `resolution.source` is already the
      // installation's own `source` vocabulary, so there is no second spelling
      // of it here for a later edit to disagree with.
      source: resolution.source,
      ...(options.checkout === undefined ? {} : { checkout: options.checkout }),
    }
    return new CliSource(options, {
      directory,
      log,
      ownsLog,
      binaryPath: resolution.path,
      installation,
    })
  }

  #plan(
    operation: OperationName,
    args: ValidatedArguments,
    // The words a plan may take from main-process state rather than from the
    // payload: the settings write's phase and layer, and the move's three
    // (GV3.2). They are one optional object because the two rows that carry one
    // are the two rows `argvFor` refuses to spell any other way (D1105, D1107),
    // and neither is a value a caller may invent: `settingsEdit` reads them off
    // the document it classified and the move off the document it read.
    facts?: {
      readonly settingsEdit?: { readonly phase: SettingsEditPhase; readonly layer: string }
      readonly roadmapMove?: RoadmapMoveWords
    },
  ): SpawnPlan {
    // Read here rather than carried on the instance: the store answers for the
    // project this source drives, and a key pasted a moment ago is the key the
    // next child is handed.
    //
    // **And only to a child that takes it back out of its own environment**
    // (`licenceKeySupported`): the floor is asked of the resolved binary's own
    // version line, before the store is read, so a CLI that would hand the key
    // on to every program it starts is handed nothing. The constant is unset
    // until a release carries the removal, so no child is handed a key today.
    const licenceKey = licenceKeySupported(this.installation.version)
      ? this.#options.licenceKey?.(this.#options.target.project)
      : undefined
    // The settings write's own floor, asked the same way and in the same place:
    // `--no-apply` is the plan's row word (D1565, D1572) and no release of the
    // CLI registers it yet, so **no child is handed it today** -- the write is
    // spawned without it, which is the argv every installed CLI answers. The
    // question is asked here rather than at the spawn sites because this is the
    // one builder of a settings edit's plan, so the argv the confirmation window
    // drew (`settingsEditArgv`) and the argv the child is started with
    // (`settingsEdit`) read one answer (`sameArgv`).
    const settingsEdit =
      facts?.settingsEdit === undefined
        ? undefined
        : { ...facts.settingsEdit, noApply: noApplySupported(this.installation.version) }
    return planFor(operation, args, {
      target: this.#options.target,
      binaryPath: this.#binaryPath,
      directory: this.#directory,
      appEnv: this.#env,
      ...(licenceKey === undefined ? {} : { licenceKey }),
      ...(settingsEdit === undefined ? {} : { settingsEdit }),
      ...(facts?.roadmapMove === undefined ? {} : { roadmapMove: facts.roadmapMove }),
    })
  }

  /** readDocument runs one one-shot read and returns the document it printed.
   *
   * `documentBeatsExit` is the one exit code a read may fail with **and still
   * have answered** (`repos.status` alone, and `USER_ERROR_EXIT` is the code):
   * that command writes its document and then exits 1 when a row that blocks a
   * launch failed (`reposStatusPrint`, `internal/cli/project_status.go`), so the
   * failing rows and the fix each one names are exactly what the read is for,
   * and a console that refused them would refuse the one case it exists to draw
   * (`docs/desktop-console/spec.md` §5.1: "this operation's answer is the
   * document rather than the status").
   *
   * stdout is read first and the code is only a refusal when there is no
   * document to hand back: a tolerated code with nothing parseable beside it is a
   * refusal, and any other code is a refusal whatever the bytes are. Every read
   * that leaves it out keeps the contract it had, where a nonzero exit is the
   * CLI's own sentence: the default is 0, and a code of 0 was never one. */
  async #readDocument(
    operation: OperationName,
    args: ValidatedArguments,
    documentBeatsExit = 0,
  ): Promise<Snapshot> {
    const plan = this.#plan(operation, args)
    const result = await runToCompletion(plan, {
      log: this.#log,
      ...(this.#options.spawner === undefined ? {} : { spawner: this.#options.spawner }),
    })
    const read = parseStdout(result.stdout, this.#stamp())
    if (result.code !== 0 && result.code !== documentBeatsExit) {
      throw refusalFrom(operation, cliSentence(result.stderr))
    }
    if (read.document === null) {
      throw refusalFrom(operation, cliSentence(result.stderr) ?? `${operation} printed no JSON document`)
    }
    return {
      document: read.document,
      receivedAt: this.#stamp(),
      sequence: 1,
      day: typeof read.document['day'] === 'string' ? read.document['day'] : null,
      rolled: false,
      notices: read.notices,
    }
  }

  /** readText runs one one-shot read whose answer is a sentence, which is
   * `run.logLink` alone: `logs RUN --url` prints the link and nothing else. */
  async #readText(operation: OperationName, args: ValidatedArguments): Promise<TextSnapshot> {
    const plan = this.#plan(operation, args)
    const result = await runToCompletion(plan, {
      log: this.#log,
      ...(this.#options.spawner === undefined ? {} : { spawner: this.#options.spawner }),
    })
    if (result.code !== 0) throw refusalFrom(operation, cliSentence(result.stderr))
    return { text: result.stdout.trim(), receivedAt: this.#stamp() }
  }

  #stamp(): string {
    return this.#clock().toISOString().replace(/\.\d{3}Z$/, 'Z')
  }

  version(): Promise<TextSnapshot> {
    return this.#readText('cli.version', {})
  }

  /**
   * #live is where a long-lived child is made and counted -- the one place, so
   * that every streaming read of this console is held to the same ceiling and
   * stopped by the same `close()`.
   *
   * The key is the argv, because the argv is what decides which child this is:
   * two calls that plan the same argv are the same subscription, and two that do
   * not are two -- a second repository is legitimately a second `watch`. A feed
   * that has *ended* is removed, so the call after a refusal starts a fresh
   * child rather than handing back a dead stream.
   *
   * At most `MAX_LIVE_FEEDS` feeds are kept: the map is in recency order (a hit
   * moves its entry to the end), and a new subscription past the ceiling stops
   * the oldest one first.
   */
  #live(
    key: string,
    plan: SpawnPlan,
    feed: { readonly operation: OperationName; readonly gate?: GraphStreamGate | undefined },
  ): LiveStream {
    const live = this.#feeds.get(key)
    if (live !== undefined) {
      this.#feeds.delete(key)
      this.#feeds.set(key, live)
      return live
    }
    while (this.#feeds.size >= MAX_LIVE_FEEDS) {
      const oldest = this.#feeds.entries().next().value
      if (oldest === undefined) break
      const [oldestKey, oldestStream] = oldest
      this.#feeds.delete(oldestKey)
      void oldestStream.stop()
    }

    const stream = new LiveStream(plan, {
      ...(this.#options.spawner === undefined ? {} : { spawner: this.#options.spawner }),
      log: this.#log,
      clock: this.#clock,
      firstFrameBudgetMs: this.#options.firstFrameBudgetMs ?? FIRST_FRAME_BUDGET_MS,
      operation: feed.operation,
      ...(feed.gate === undefined ? {} : { gate: feed.gate }),
    })
    this.#feeds.set(key, stream)
    // The listener is what makes the map mean "live": it is also called
    // immediately for a feed that has already ended, which is why the entry is
    // only removed when it is still this stream's.
    stream.onEnded(() => {
      if (this.#feeds.get(key) === stream) this.#feeds.delete(key)
    })
    return stream
  }

  /**
   * subscribeLive is **idempotent for the same arguments while a feed is live**
   * (the contract `FugaroSource.subscribeLive` states). The surface is
   * `invoke`-only, so the Live screen reaches `live.watch` once per poll; a
   * stream per call would be a `fugaro watch` child per poll, and nothing would
   * ever stop them until `close()`.
   */
  subscribeLive(args: ValidatedArguments): LiveFeed {
    const plan = this.#plan('live.watch', args)
    return this.#live(plan.argv.join('\u0000'), plan, { operation: 'live.watch' })
  }

  /**
   * subscribeGraph is the graph's live feed (`graph --watch --json`, CG9b), and
   * it goes through `#live` with everything else that streams: **the argv is the
   * key**, so a poll with the same scope is answered by the child that is
   * already running, and the feed counts toward `MAX_LIVE_FEEDS` beside the
   * `watch` feeds -- the ceiling is a ceiling on children, and a graph stream is
   * a child like any other.
   *
   * What it adds is the ordering rule of `FugaroSource.subscribeGraph`, which is
   * the gate below: the console draws the newest document it has been given, and
   * a document that has already been superseded is not drawn at all.
   */
  subscribeGraph(args: ValidatedArguments): LiveFeed {
    const plan = this.#plan('graph.watch', args)
    return this.#live(plan.argv.join('\u0000'), plan, { operation: 'graph.watch', gate: new GraphStreamGate() })
  }

  /**
   * stopGraphWatch stops the graph feed these arguments name -- the same key
   * `subscribeGraph` built, so it stops the child that is running and not a
   * second one -- and forgets it, so a later subscription starts a fresh child
   * rather than handing back a stopped stream.
   *
   * It is idempotent and never a refusal: a feed that is not there is the state
   * the caller asked for. It is deliberately narrower than `subscribeGraph`
   * rather than a general "stop everything": a screen leaving the Graph tab must
   * not stop the Live screen's `watch` child, so what is stopped is named by the
   * arguments and nothing else.
   */
  async stopGraphWatch(args: ValidatedArguments): Promise<void> {
    const key = this.#plan('graph.watch', args).argv.join('\u0000')
    const feed = this.#feeds.get(key)
    if (feed === undefined) return
    this.#feeds.delete(key)
    await feed.stop()
  }

  showBudget(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('budget.show', args)
  }

  runReport(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('spend.report', args)
  }

  listRuns(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('runs.list', args)
  }

  /** statsRuns reads `runs stats --json`: one indented document, like every
   * other one-shot read (`console/docs/json-contract.md` section 9.2 -- the two
   * line-delimited ones are `watch --json` and `logs RUN --json`). */
  statsRuns(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('runs.stats', args)
  }

  /** summaryRuns reads `runs summary --json`: the one read whose child touches
   * neither a run object nor the runs bucket, since the command counts the
   * budget database's day nodes and the spend history's daily documents. Its
   * window is the console's own closed set, so the only argv this method can
   * build is `runs summary --json` with at most one `--since=<window>` word
   * (`src/main/spawn.ts`). */
  summaryRuns(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('runs.summary', args)
  }

  /** planStatus reads `plan status --json`, which is the one read whose answer
   * depends on **where** the child runs: the CLI walks `docs/` from its working
   * directory (`internal/cli/plan_status.go`), and that directory is this
   * source's checkout (`options.checkout`, rule 5). No argv this method builds
   * names a path -- the row in `src/main/spawn.ts` has no `--dir` and no
   * positional word -- so the document is about the installation's own
   * repository or it is a refusal. */
  planStatus(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('plan.status', args)
  }

  /** graphRead reads `graph --json`, which is the one read here whose answer
   * decides what the *next* call of the same read may ask for: the scopes its
   * document listed are the values a later `--source` may carry, and that check
   * is the binding's (`createBoundSource`), not this class's -- `CliSource`
   * builds the argv it is handed and would spawn a scope that exists nowhere.
   * Nothing here names a path, a directory or an id: the scope is the row's one
   * declared argument (`src/main/spawn.ts`), and a document the CLI refuses is a
   * refusal this class raises like any other.
   *
   * **It is also the read that teaches this source the roadmap record**
   * (`readRoadmapInto`): what a document listed is what a later `roadmap.move`
   * may name, and the read is the only way any of it arrives, since the live
   * feed does not teach (`graph.watch`'s own F21 rule). What it learned is
   * recorded whatever the caller does with the answer, and a refused read
   * records nothing: it has no document to read.
   */
  async graphRead(args: ValidatedArguments): Promise<Snapshot> {
    const snapshot = await this.#readDocument('graph.read', args)
    const record = this.#roadmap ?? { tasks: new Map(), releases: new Map(), preview: null }
    readRoadmapInto(snapshot.document, record)
    this.#roadmap = record
    return snapshot
  }

  /**
   * roadmapMove puts one task of the roadmap record into a release box or takes
   * it out of one (`coordinator roadmap move`, GV3.2). The caller names two keys
   * and no word of the command line; `FugaroSource.roadmapMove` states the rule
   * and this is where it is kept.
   *
   * **`confirmed` decides which half of it runs.** Without it this call is the
   * preview: the argv is built (and its three words are the document's own -- the
   * node's `id`, the box's key or the CLI's `none`, and the release the document
   * recorded for the node), it is remembered, and **no child is spawned**. With
   * it the same plan is built again and spawned only when its line is the one the
   * preview answered (`sameArgv`); otherwise the answer is `ROADMAP_MOVE_MOVED`
   * and nothing runs.
   *
   * **A non-zero exit is a returned answer and not a thrown one**, on
   * `settingsEdit`'s rule: the write asks for §6.24's document, and a request
   * that reached the queue answers one whatever the exit code -- a `refused`
   * record is exit 1 and a `failed` installation exit 2, and both are the
   * record's answer to a request that exists. What is thrown stays thrown: a
   * spawn that could not start at all rejects out of `runToCompletion`, because
   * there is no CLI sentence to show.
   *
   * **The one case with no document is the CLI's sentence.** A call the door
   * refuses *before* it queues anything is a refusal about a call rather than an
   * answer about a request, and §6.24 says nothing reaches standard output for
   * it with or without `--json`: that sentence is on standard error, and it is
   * what this answer carries.
   */
  async roadmapMove(args: ValidatedArguments): Promise<RoadmapMoveAnswer> {
    const record = this.#roadmap
    if (record === null) throw new SourceRefusal(NO_ROADMAP_READ)
    const node = typeof args['node'] === 'string' ? args['node'] : ''
    const task = record.tasks.get(node)
    if (task === undefined) throw new SourceRefusal(NO_ROADMAP_NODE)
    const toRelease = typeof args['toRelease'] === 'string' ? args['toRelease'] : ''
    if (toRelease !== '' && !record.releases.has(toRelease)) throw new SourceRefusal(NO_ROADMAP_RELEASE)
    const plan = this.#plan('roadmap.move', args, {
      roadmapMove: { task: task.id, to: toRelease, expect: task.release },
    })
    const answer: Omit<RoadmapMoveAnswer, 'refusal' | 'outcome' | 'sentence'> = {
      argv: plan.argv,
      task: { key: node, id: task.id, title: task.title },
      from: releaseOf(record, task.release),
      to: releaseOf(record, toRelease),
    }
    if (args['confirmed'] !== true) {
      record.preview = plan.argv
      return { ...answer, refusal: null, outcome: null, sentence: null }
    }
    const shown = record.preview
    record.preview = null
    if (shown === null || !sameArgv(shown, plan.argv)) {
      return { ...answer, refusal: ROADMAP_MOVE_MOVED, outcome: null, sentence: null }
    }
    const result = await runToCompletion(plan, {
      log: this.#log,
      ...(this.#options.spawner === undefined ? {} : { spawner: this.#options.spawner }),
    })
    const outcome = roadmapOutcomeOf(parseStdout(result.stdout, this.#stamp()).document)
    if (outcome !== null) return { ...answer, refusal: null, outcome, sentence: null }
    return {
      ...answer,
      refusal: null,
      outcome: null,
      sentence: cliSentence(result.stderr) ?? `${plan.operation} failed`,
    }
  }

  /** orchestratorMap reads `orchestrator map --json`: the project's active
   * orchestrators, the connections between them and the coordinator's own
   * heartbeat (the console-fixes plan's CG7a; C-ORCH's document,
   * `internal/orchestrator/mapdoc.go`; D3221). It takes no argument at all --
   * the whole argv is the spawn row's, `--json` plus the two project flags
   * main-process state settles -- and like the marks read below its child
   * asks nothing of the host: the map is built from the caller's own database
   * (the orchestrator nodes, their leases, the claims and the heartbeat), read
   * through the same store and the same ADC, so this read needs no published
   * credentials service.
   *
   * **The version floor is not asked here.** It is asked in the bound source's
   * own `orchestratorMap` handler, before `resolve`, so an older CLI is never
   * probed and no child exists to meet a command it does not have (F40's floor,
   * `ORCHESTRATOR_MAP_CLI_FLOOR`). */
  orchestratorMap(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('orchestrator.map', args)
  }

  /** managedStatus reads `managed status --json`: one project's two marks, the
   * read's own reason when they disagree, and the newest audit record's bounded
   * subset (the managed screens' plan's CM4, D1472 to D1477). It takes no
   * argument at all -- the whole argv is the spawn row's, `--json` plus the two
   * project flags main-process state settles -- and like the map read above its
   * child asks nothing of the host: the marks and the audit trail are
   * the caller's own database node, read through the same store and the same
   * ADC, so this read needs no credentials service of any kind. **The
   * subset is the command's** -- `argv` is not in it (D1476) -- so nothing this
   * process does can widen or narrow what a screen is shown. */
  managedStatus(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('managed.status', args)
  }

  /** policyShow reads `project policy show --json`: the published policy node a
   * project's runs read, and nothing else (the same plan's CM4, D1480 and
   * D1481). It takes no argument at all, for managedStatus's reason, and it is
   * the project's own database node against `project show --json`, which would
   * also carry the installation's caps (F18). The read writes neither the node
   * nor the state file, and it involves no host credential. */
  policyShow(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('policy.show', args)
  }

  /** listRepos reads `project repos ls --json`: the project's repositories as
   * data -- the published allow-list with each entry's source, this machine's
   * copies and the repositories that have run here (the repos-management plan's
   * RE5, D2413). The argv is the spawn row's own four words and the
   * installation's `--project`, because the operation takes no argument at all.
   * It writes nothing: the allow-list node and the history are listed and this
   * machine's config is read, with the caller's own credential. */
  listRepos(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('repos.ls', args)
  }

  /** reposStatus reads `project repos status --json`: each repository's
   * enrolment as a doctor, one row per fact that decides whether a run of it can
   * start, with the one command each failing row wants (the same plan, D2413).
   * The argv is the spawn row's own five words and the installation's
   * `--project`: the optional positional repository is deliberately not an
   * argument of the operation, so no caller aims the child at one. It writes
   * nothing on any path and never fetches a secret's value -- the credential row
   * carries a container's name, whether it holds an enabled version and that
   * version's age -- so this child stores nothing and sends nothing.
   *
   * **The document is the answer even when the child exits 1**, which is the one
   * place on this surface where a nonzero exit is not a refusal: the command
   * exits `USER_ERROR_EXIT` when a row that blocks a launch failed, and those
   * rows and the fix each names are the whole reason the read exists. */
  reposStatus(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('repos.status', args, USER_ERROR_EXIT)
  }

  diagnoseRun(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('run.diagnose', args)
  }

  /** readRunLogs reads `logs RUN --json`, which is line-delimited -- one
   * `logLine` per entry, not one document -- into the capped window
   * `parseLogEntries` builds. A run with no entries is an empty window, not a
   * refusal: the CLI exits 0 and prints nothing on stdout for it. */
  async readRunLogs(args: ValidatedArguments): Promise<Snapshot> {
    const operation: OperationName = 'run.logs'
    const plan = this.#plan(operation, args)
    const result = await runToCompletion(plan, {
      log: this.#log,
      ...(this.#options.spawner === undefined ? {} : { spawner: this.#options.spawner }),
    })
    if (result.code !== 0) throw refusalFrom(operation, cliSentence(result.stderr))
    const window = parseLogEntries(result.stdout)
    const receivedAt = this.#stamp()
    const hint = cliSentence(result.stderr)
    return {
      document: { entries: [...window.entries], total: window.total, refused: window.refused },
      receivedAt,
      sequence: 1,
      day: null,
      rolled: false,
      notices: hint === null ? [] : [{ text: hint, receivedAt }],
    }
  }

  runLogLink(args: ValidatedArguments): Promise<TextSnapshot> {
    return this.#readText('run.logLink', args)
  }

  listSecrets(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('secrets.inventory', args)
  }

  listAccounts(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('accounts.inventory', args)
  }

  /** listModels reads `models ls --json`: the project's routes, the models a run
   * can name and each repository's pins (console 0.119.0, the owner's ruling of
   * 2026-11-02; contract §6.18). The argv is the spawn row's own words -- the
   * command, `--json` and the installation's `--project` -- because the
   * operation takes no argument at all, and the read is offline: the CLI's own
   * comment says it reaches no bucket, no database and no host, so this child
   * mints nothing of the host's. */
  listModels(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('models.list', args)
  }

  /** readSeats reads `seats --json`: the advisory estimate of who launches
   * jobs on this installation, one row per identity it counts and one per
   * identity it lists and cannot count (subscriptions plan S4.2, D439 and
   * D433). The argv is the spawn row's own two words and the installation's
   * `--project`, because the operation takes no argument at all -- the window
   * is the ruling's own 90 days and no flag moves it. It reads this machine's
   * own config and the runs of the installation's bucket, so it stores nothing,
   * sends nothing and mints nothing of the host's. */
  readSeats(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('seats.read', args)
  }

  /** listMembers reads `user ls --json`: the installation's grants as the CLI
   * prints them -- the stored role and scope pairs, the repositories a pattern
   * matches among those this machine knows, the legacy members this machine's
   * own config carries, and, with a repository named, the role each person
   * holds in it (the roles-and-scopes plan's RS7; the read is RS5's). Its one
   * argument is the repository and it is optional: without it the argv is the
   * spawn row's own three words and the installation's `--project`, which is
   * the state the view starts in. Nothing about a role is decided here -- the
   * document's own words are what a screen draws. It reads this machine's own
   * config and the installation's grants node with the caller's credential, so
   * it writes nothing and mints nothing of the host's. */
  listMembers(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('members.list', args)
  }

  /** readPendingSteps reads `apply --status --json`: the follow-up steps a
   * management command saved for a later `fugaro apply`, the change that asked
   * for each of them and whether a record is on disk and still stamped
   * against this machine's config (the
   * composite-commands plan's AP8, D1569; contract §6.28). The argv is the
   * spawn row's own three words and the installation's `--project`, because the
   * operation takes no argument at all -- **and `--status` is a word of that
   * row's command path rather than a flag this method could leave out**: the
   * bare `fugaro apply` is the chain that runs the steps, so the word is the
   * whole difference between the read and the write. It reads this machine's
   * own project config and the pending record beside it -- no bucket, no
   * database, no host -- so it writes nothing, mints nothing of the host's and
   * is safe to ask on an installation whose cloud is unreachable. */
  readPendingSteps(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('apply.pending', args)
  }

  /** readSettings reads `settings --json`: the project's settings, each with
   * the value a run gets, the layer that decided it, its default, its state and
   * the three writability facts the row set draws its pencils from (the
   * settings-edit plan's C1, D1102; contract §6.19). The argv is the spawn
   * row's own two words and the installation's `--project`, because the
   * operation takes no argument at all -- and `--offline` is deliberately not
   * among them: the layers the read could not reach come back as
   * `state: unread: …`, which is the answer the section draws. It writes
   * nothing and mints nothing of the host's. */
  readSettings(args: ValidatedArguments): Promise<Snapshot> {
    return this.#readDocument('settings.read', args)
  }

  /** settingsEditArgv is `settings.edit`'s plan for one phase, and it is the
   * plan `settingsEdit` below spawns: both go through `#plan`, so the argv the
   * confirmation window shows and the argv the child is started with cannot be
   * two spellings of one edit (`argvFor` is the only producer of either, and
   * `#plan` is the only caller that adds this binary, this directory and this
   * environment to it). */
  settingsEditArgv(args: ValidatedArguments, phase: SettingsEditPhase, layer: string): Promise<readonly string[]> {
    return Promise.resolve(this.#plan('settings.edit', args, { settingsEdit: { phase, layer } }).argv)
  }

  /**
   * settingsEdit runs one phase of the settings write (the settings-edit plan's
   * C3): the dry run, which classifies the edit and writes nothing (D1106), or
   * the write itself, whose one word is `--no-apply` (D1107, D1572) -- passed
   * only to a CLI at or above `NO_APPLY_CLI_FLOOR`, which no release is yet, so
   * the write going out today asks for no follow-up word at all: the change is
   * saved and what it owes is run later by `fugaro apply`.
   *
   * **A non-zero exit is a returned refusal and not a thrown one**, unlike every
   * read beside it: a dry run the CLI refuses is a sentence the settings window
   * shows with a re-read control rather than a failed read of a screen
   * (D1112), and a write the CLI refuses -- the compare-and-swap, a coding
   * agent's session, a managed layer -- is the same sentence in the same place.
   * What is thrown stays thrown: a spawn that could not start at all
   * (`runToCompletion` rejects) reaches the caller as the console's own
   * failure, because there is no CLI sentence to show.
   *
   * **The document is parsed the way a read's is** (`parseStdout`), so a dry
   * run's JSON is read whole and a write's sentence is its `text`. Nothing is
   * decoded here: `settingsview.ts` reads the dry run's members strictly and
   * the caller reads the write's sentence.
   *
   * **`shown` is checked before anything is spawned.** The plan is built first
   * and its argv compared with the one the confirmation window drew; a
   * difference is `SETTINGS_EDIT_MOVED` and no child at all. Comparing the
   * plans rather than the phase and the layer is deliberate: the binding's own
   * words (`--project`, `--config`, the working directory) are part of what the
   * operator read, so a project re-chosen between the window and the write is a
   * refusal here even though the phase and the layer are unchanged.
   */
  async settingsEdit(
    args: ValidatedArguments,
    phase: SettingsEditPhase,
    layer: string,
    shown: readonly string[],
  ): Promise<SettingsEditSpawn> {
    const plan = this.#plan('settings.edit', args, { settingsEdit: { phase, layer } })
    if (!sameArgv(plan.argv, shown)) {
      return { refusal: SETTINGS_EDIT_MOVED, document: null, text: '' }
    }
    const result = await runToCompletion(plan, {
      log: this.#log,
      ...(this.#options.spawner === undefined ? {} : { spawner: this.#options.spawner }),
    })
    if (result.code !== 0) {
      return { refusal: cliSentence(result.stderr) ?? `${plan.operation} failed`, document: null, text: '' }
    }
    const read = parseStdout(result.stdout, this.#stamp())
    return { refusal: null, document: read.document, text: result.stdout.trim() }
  }

  environmentReport(args: ValidatedArguments): Promise<Snapshot> {
    // The one one-shot read that carries a `--dir` (the installation's directory
    // or the private one), because doctor's checks are about the checkout it is
    // pointed at.
    return this.#readDocument('environment.report', args)
  }

  async close(): Promise<void> {
    const feeds = [...this.#feeds.values()]
    this.#feeds.clear()
    await Promise.all(feeds.map((feed) => feed.stop()))
    if (this.#ownsLog) this.#log.close()
  }
}

/** ResolvedSource is what `CliSource.create` learned before it had an object. */
interface ResolvedSource {
  readonly directory: string
  readonly log: SpawnLogWriter
  readonly ownsLog: boolean
  readonly binaryPath: string
  readonly installation: InstallationRef
}

// ---------------------------------------------------------------------------
// The bound source (desktop-console plan Task 3.4c)
// ---------------------------------------------------------------------------

/**
 * BoundInstallation is one installation as the console's own state holds it:
 * D13's tuple, plus the id that says *which* installation it is and the version
 * the handshake read for it. It is structurally the store's `ActiveInstallation`
 * with `chosen: true`, declared here rather than imported because this module is
 * the source layer: it knows an installation's four fields and nothing about the
 * file they are kept in.
 *
 * `binaryPath` is the installation's **optional** binary override, and it is
 * passed to the resolver as the configured path (rule 4's first place) only when
 * a record carries one. **Absent is the ordinary case** (owner's ruling of
 * 2026-10-20): the console never asks the operator for a binary and never stores
 * the path it resolved, so a bound source resolves the installed `fugaro` itself
 * -- `/opt/homebrew/bin`, `/usr/local/bin`, `~/.local/bin`, `/usr/bin`, and
 * never the app's inherited `PATH` -- exactly as the startup handshake does
 * (`resolveHandshakeBinary`). An override that is there is tried first and
 * falls through to those same locations when it has gone, so an old store entry
 * keeps working.
 */
export interface BoundInstallation {
  readonly id: string
  readonly project: string
  readonly binaryPath?: string | undefined
  /** the config path, when this installation is not the ambient one (rule 3). */
  readonly configPath?: string | undefined
  /** the checkout, which is also the child's working directory (rule 5). */
  readonly checkout?: string | undefined
  /** the version the handshake read for it, when one has read it. */
  readonly version?: string | undefined
}

/** SourceForOptions is `CliSourceOptions` minus the three fields the
 * installation itself supplies: the target, the binary and the directory. */
export type SourceForOptions = Omit<CliSourceOptions, 'target' | 'configuredBinaryPath' | 'checkout'>

/**
 * sourceFor binds a real `CliSource` to one installation, and it is **the only
 * source the shipped app can construct** (plan step 1).
 *
 * The alternative -- a source built from the ambient environment -- is what
 * design section 3.4 rule 3 forbids: a Finder-launched app has cwd `/` and
 * launchd's environment, so an unbound source would read whatever installation
 * the login shell happened to select. There is no environment variable, argv or
 * setting that chooses a source or a binary: `src/source/fixture.ts` is reachable
 * only through the unit tests' injected `create`, and a grep-style test asserts
 * that `src/main/index.ts` imports nothing from it (plan step 1).
 */
export function sourceFor(
  installation: BoundInstallation,
  options: SourceForOptions = {},
): Promise<CliSource> {
  return CliSource.create({
    ...options,
    target: Object.freeze({
      project: installation.project,
      ...(installation.configPath === undefined ? {} : { configPath: installation.configPath }),
    }),
    // The store's override, when the record carries one. Absent means rule 4
    // resolves the installed `fugaro`, which is what the console does by
    // default -- and passing `undefined` as a configured path would be a second
    // spelling of "no override", so it is left out.
    ...(installation.binaryPath === undefined || installation.binaryPath === ''
      ? {}
      : { configuredBinaryPath: installation.binaryPath }),
    ...(installation.checkout === undefined ? {} : { checkout: installation.checkout }),
  })
}

/** BoundSourceDeps is the bound source's two seams: where the active
 * installation is read from, and how a source is built for one. */
export interface BoundSourceDeps extends SourceForOptions {
  /**
   * installation is the console's own state, read **at call time** -- so a
   * removal or a switch is answered by the next read rather than by a value
   * captured when the surface was registered.
   */
  readonly installation: () => BoundInstallation | null
  /**
   * create builds the source for one installation. It is a seam and not a
   * parameter of the shipped app: the e2e specs and the unit tests hand in a
   * source they control, and `src/main/index.ts` leaves it out so that the only
   * thing it can construct is `sourceFor`.
   */
  readonly create?: ((installation: BoundInstallation) => Promise<CliSource>) | undefined
}

/** BoundSource is the source the IPC surface is built over, plus the one
 * operation the surface has no name for: dropping what is bound to an
 * installation that is gone. */
export interface BoundSource extends FugaroSource {
  /**
   * forget closes the source bound to the installation the console no longer
   * has and clears the binding, so the next read answers D13's no-installation
   * refusal rather than a document from an installation nobody chose. It is
   * `onRemoved`'s whole body (plan 3.4b's deferred N1) and it is idempotent.
   */
  forget(): Promise<void>
}

/**
 * bindingKey is what "the same source" means: the fields of one installation
 * that decide **what the child is and where it runs**. It is not the id alone,
 * and that is the whole of a defect this function exists to prevent: the id is
 * *which* installation this is -- `setCheckout` deliberately preserves it
 * (`console/src/main/installations.ts`), and so does a record that gains or
 * loses its override -- while the checkout is the child's working directory
 * (`options.checkout ?? privateWorkingDirectory()`) and the override is rule 4's
 * first candidate. A source cached by the id alone kept running in the directory
 * the installation used to be in: the picker ran rule 7's `doctor` from the new
 * one, the row and the header reported it, and every read still spawned with the
 * old cwd, so the dashboard read the wrong repository (or was refused by the
 * CLI's own pairing sentence) under a screen saying the new checkout was in use.
 *
 * It is serialised rather than joined with a separator: these are paths and
 * project names, and a delimiter one of them may contain is a collision waiting
 * to be a wrong directory.
 */
function bindingKey(installation: BoundInstallation): string {
  return JSON.stringify([
    installation.id,
    installation.project,
    installation.binaryPath ?? '',
    installation.configPath ?? '',
    installation.checkout ?? '',
  ])
}

/**
 * graphSourcesOf is the scopes one graph document **listed**: the `source` of
 * every well-shaped member of its `sources[]`, read out of the raw answer rather
 * than out of a decoded view, because this is what the read below admits a later
 * argument against and the decode happens in the renderer, on the other side of
 * the seam.
 *
 * A member that is not an object, or whose `source` is not a string, is skipped:
 * the document is decoded somewhere else and refused there if it is malformed,
 * and a value this function cannot read is one that must not become an admitted
 * scope. Nothing is invented for a document that carries no `sources[]` at all,
 * which is what makes a malformed answer teach the surface nothing rather than
 * everything.
 */
function graphSourcesOf(document: JSONDoc): readonly string[] {
  const sources = document['sources']
  if (!Array.isArray(sources)) return []
  const found: string[] = []
  for (const member of sources) {
    const entry = memberOf(member)
    const source = entry === null ? undefined : entry['source']
    if (typeof source === 'string') found.push(source)
  }
  return found
}

/** ORCHESTRATOR_SCOPE_PREFIX is the part of a graph scope before the id of the
 * orchestrator it names -- `orchestrator:<id>`, `ee/graph/key.go`'s
 * `Scope.String()`, and the spelling `src/main/ipc.ts`'s `GRAPH_SCOPE_RE` admits
 * up to `MAX_GRAPH_SCOPE_LENGTH`. It is here rather than imported by both ends
 * because the two ends cannot share it: the Coordinator's drill-down builds the
 * same string in the renderer bundle (`src/renderer/entry.ts`), which is not
 * allowed to require this module's process. The value is the CLI's, so neither
 * spelling is this console's to choose. */
const ORCHESTRATOR_SCOPE_PREFIX = 'orchestrator:'

/** orchestratorMapScopesOf is the scopes one **map** document says exist: one
 * graph scope per `nodes[].id` of the answer, which is the map's half of
 * `graphSourcesOf` above and exists for the same reason. The drill-down reads one
 * box's own live tasks through `graph.read --source orchestrator:<id>`, and a
 * scope no answer of this installation listed is refused (`NO_GRAPH_SCOPE`) --
 * so the map read that drew the box is what admits the press on it.
 *
 * A member that is not an object, or whose `id` is not a string, is skipped, and
 * a document with no `nodes[]` teaches nothing, exactly as `graphSourcesOf`
 * treats a document with no `sources[]`: the decode happens in the renderer, and
 * a value this function cannot read is one that must not become an admitted
 * scope. Nothing is validated here -- `nodes[].id` is checked against C-ORCH's
 * rule where the document is decoded, and an id the map carried is a scope the
 * CLI that produced it can read. */
function orchestratorMapScopesOf(document: JSONDoc): readonly string[] {
  const nodes = document['nodes']
  if (!Array.isArray(nodes)) return []
  const found: string[] = []
  for (const member of nodes) {
    const node = memberOf(member)
    const id = node === null ? undefined : node['id']
    if (typeof id === 'string') found.push(`${ORCHESTRATOR_SCOPE_PREFIX}${id}`)
  }
  return found
}

/** memberOf is one array member of a raw document, when it is an object at all.
 * Every `[]` read out of a CLI answer is walked through this, so the four
 * shapes a JSON array can hold that are not an object are refused in one place
 * instead of once per field. */
function memberOf(value: unknown): Record<string, unknown> | null {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return null
  return value as Record<string, unknown>
}

/** releaseOf is one release box as a move's answer names it: the key and the
 * name a person reads, or `null` for the empty key -- a task the record places
 * in no box (D2114), which is the CLI's `none` spelled the other way.
 *
 * A key the last documents did not list falls back to the key itself. That is a
 * document whose `nodes[]` and `releases[]` disagree, which the drawing already
 * has a rule for (D2115); the answer still names the box the record holds, and
 * an opaque key says which one without pretending to know its name. */
function releaseOf(record: RoadmapRecord, key: string): { readonly key: string; readonly name: string } | null {
  if (key === '') return null
  return { key, name: record.releases.get(key) ?? key }
}

/** ROADMAP_OUTCOME_VERSION is the one version of §6.24's document this console
 * reads. The CLI refuses a document whose version is not the one its build
 * knows, by number and with `fugaro update` as its advice, so a number beside
 * this one is an answer this console is not entitled to read field by field --
 * and it reads none of it rather than a status out of a shape that means
 * something else. */
const ROADMAP_OUTCOME_VERSION = 1

/**
 * roadmapOutcomeOf reads §6.24's answer to a roadmap write -- what the record
 * did with a request that reached the queue -- or `null` when there is no such
 * document, which is the case for every call the door refused before it queued
 * anything and for an answer this build does not know how to read.
 *
 * Every field is checked before any is used: the version, `kind`'s `move` (the
 * request's own discriminator, the only trace of which write it was), the one
 * `status` of the four, and the id a screen names when the request is still
 * queued. `reason` and `current` are read when they are strings and are `null`
 * otherwise -- they are absent for the statuses that carry none, and a document
 * that spelled one as something else has said nothing this console may show.
 *
 * **A document that fails any check is no document**, and the caller falls back
 * to the sentence the child printed: a console that answered `applied` out of a
 * shape it half-read would tell an operator their task moved when nothing had.
 */
function roadmapOutcomeOf(document: JSONDoc | null): RoadmapMoveOutcome | null {
  if (document === null) return null
  if (document['version'] !== ROADMAP_OUTCOME_VERSION) return null
  if (document['kind'] !== 'move') return null
  const status = document['status']
  if (status !== 'applied' && status !== 'refused' && status !== 'failed' && status !== 'pending') return null
  const request = document['request']
  if (typeof request !== 'string' || request === '') return null
  const reason = document['reason']
  const current = document['current']
  return {
    status,
    request,
    reason: typeof reason === 'string' ? reason : null,
    current: typeof current === 'string' ? current : null,
  }
}

/** RoadmapTaskFact is one task of the roadmap record as a graph document
 * spelled it: the `id` the command reads (`<plan>/<task>`, D2111), the title a
 * person reads, and the release the record places it in -- a box `key`, or `''`
 * for a task in no box (D2114), which is also what the compare-and-set is built
 * from. */
interface RoadmapTaskFact {
  readonly id: string
  readonly title: string
  readonly release: string
}

/**
 * RoadmapRecord is what one source knows about the project's roadmap record: the
 * tasks and the release boxes every graph document it has read **listed**, and
 * the one move it last answered as a preview.
 *
 * `preview` is the argv that preview answered, and it is the whole of what makes
 * a confirmation binding: `roadmapMove` refuses a write whose plan builds a
 * different line (`ROADMAP_MOVE_MOVED`) and clears it, so one preview authorises
 * exactly one write. It is held here rather than handed in by the caller -- the
 * `settingsEdit` seam takes the argv the window drew because the window is
 * another process -- because this source both previews and writes: the renderer
 * cannot name the line it was shown, so it cannot name one to be believed about.
 */
interface RoadmapRecord {
  readonly tasks: Map<string, RoadmapTaskFact>
  readonly releases: Map<string, string>
  preview: readonly string[] | null
}

/**
 * readRoadmapInto records what one graph document listed about the roadmap
 * record into `record`. It is a **union** and not a replacement, for the reason
 * `graphScopes` is one: a scoped read's document lists the scopes it covers and
 * not the whole graph, and a task a person can still see in the drawing must not
 * become unmovable because a later read was narrower. A key both documents carry
 * takes the newer reading -- the document is the record's own answer, and the
 * later one is the truer.
 *
 * Only well-shaped members are read, and nothing is invented for a document that
 * carries no `nodes[]` or no `releases[]`: the document is decoded somewhere
 * else (in the renderer) and refused there if it is malformed, and a value this
 * function cannot read is one that must not become an admitted key.
 *
 * **A node is the record's own task only when its `plan` is non-empty**
 * (contract §6.22, GV4.1): that field is what marks a task as the roadmap
 * record's, since the record and the sweep's stored view draw nodes of the same
 * source, and `coordinator roadmap move` reads a qualified `<plan>/<task>` id
 * that a node of any other kind does not carry.
 */
function readRoadmapInto(document: JSONDoc, record: RoadmapRecord): void {
  const releases = document['releases']
  if (Array.isArray(releases)) {
    for (const member of releases) {
      const box = memberOf(member)
      if (box === null) continue
      const key = box['key']
      const name = box['name']
      if (typeof key === 'string' && key !== '' && typeof name === 'string') record.releases.set(key, name)
    }
  }
  const nodes = document['nodes']
  if (!Array.isArray(nodes)) return
  for (const member of nodes) {
    const node = memberOf(member)
    if (node === null) continue
    if (node['kind'] !== 'task') continue
    const plan = node['plan']
    if (typeof plan !== 'string' || plan === '') continue
    const key = node['key']
    const id = node['id']
    if (typeof key !== 'string' || key === '' || typeof id !== 'string' || id === '') continue
    const title = node['title']
    const release = node['release']
    record.tasks.set(key, {
      id,
      title: typeof title === 'string' ? title : '',
      release: typeof release === 'string' ? release : '',
    })
  }
}

/**
 * createBoundSource is the join between the console's own state and the data
 * plane: every read resolves the installation that is active **now**, builds the
 * one source for it if there is not one already, and delegates.
 *
 * Four decisions are worth reading off the code rather than out of a comment:
 *
 *   - **no installation, no spawn.** `resolve` throws `NoInstallation` before
 *     anything is constructed, so a console with nothing chosen drives nothing.
 *   - **one source per binding.** The source is cached by `bindingKey` -- the
 *     installation's id and the three fields the child is built from -- and the
 *     previous one is closed when that key changes, so neither a switch nor a
 *     checkout change can leave a `fugaro watch` child running for a directory
 *     the console has stopped showing.
 *   - **`subscribeLive` stays synchronous and idempotent.** Building a
 *     `CliSource` is asynchronous (it resolves and probes the binary) and
 *     `FugaroSource.subscribeLive` is not, so the feed this returns is a
 *     **lazy** one: it attaches on the first `current()`, and the same argument
 *     object answers the same feed object while it is live -- the contract the
 *     interface states, kept here rather than only under it.
 *   - **`planStatus` and `graphRead` are the two reads that decide something
 *     here** instead of delegating a one-liner. `planStatus` refuses an
 *     installation with no checkout **before** `resolve` is reached, so nothing
 *     is spawned for a question with no directory to be asked about, and it
 *     answers the document it read within `PLAN_STATUS_MIN_INTERVAL_MS` rather
 *     than running the child again. `graphRead` holds the other two rules the
 *     two reads before it cannot hold themselves: a scope is admitted only if a
 *     previous answer of this installation **listed** it (`NO_GRAPH_SCOPE`, F21
 *     -- the CLI's pattern admits any well-shaped id, and a renderer must not be
 *     able to name one that exists nowhere), and the scope is read at
 *     `GRAPH_READ_MIN_INTERVAL_MS`. Both belong on this side of the seam because
 *     both are about the *binding*: the checkout is the binding's, and so is the
 *     set of scopes its project has.
 */
export function createBoundSource(deps: BoundSourceDeps): BoundSource {
  // The two seams are this function's own and are not `CliSource` options, so
  // they are not handed on to it.
  const { installation: _installation, create: injected, ...options } = deps
  const create =
    injected ?? ((installation: BoundInstallation): Promise<CliSource> => sourceFor(installation, options))
  let bound: { readonly key: string; readonly source: CliSource } | null = null
  let pending: { readonly key: string; readonly source: Promise<CliSource> } | null = null
  /**
   * feeds is the live subscriptions this surface handed out, keyed by `feedKey`.
   * Each entry names the **binding** it was made for, because an entry can belong
   * to the binding that is being *built* rather than the one being dropped: a
   * subscription is registered before any source exists (`lazyFeed`), so the
   * first `resolve()` of a binding runs with that binding's own entries already
   * here (see `resolve`).
   */
  const feeds = new Map<string, { readonly binding: string; readonly feed: LiveFeed }>()

  /**
   * planReads holds the last `plan status` read per (binding, argv) -- the
   * promise itself, so a read still in flight is shared -- with the console
   * clock of the moment it finished, `null` while it runs. It is cleared wherever
   * the caches of a dropped binding are: both are answers about the binding that
   * is being dropped, and a cached plan graph for a directory the console has
   * stopped showing is the same defect as a live feed for one.
   */
  const planReads = new Map<string, { readonly reading: Promise<Snapshot>; at: number | null }>()

  /**
   * graphReads is the same cache for `graph.read`, keyed by the binding *and*
   * the scope: one scope's document is not another's, and the read is one child
   * per scope, so two scopes must not share a floor.
   *
   * **One event empties it, and it is not a binding change**: a write the record
   * applied. The floor is a claim about the document, and §6.24's `applied` is
   * the record changed under it -- so `roadmapMove` below drops every entry,
   * which is what makes the screen's own re-read after a move a real read.
   */
  const graphReads = new Map<string, { readonly reading: Promise<Snapshot>; at: number | null }>()

  /**
   * graphScopes is what each binding's graph read has **taught** this source: the
   * union of the `sources[].source` values every answered document of that
   * binding has listed. It is the whole of the argument's allow-list -- nothing
   * else admits an id, and `'all'` is admitted beside it as the selector rather
   * than as a member (`GRAPH_SCOPE_ALL`).
   *
   * **The union, not the last answer's set.** A scoped read's document lists that
   * one scope, so replacing would drop the ids an earlier `all` read had listed
   * while a screen still draws them in its dropdown -- and a scope a person can
   * still see must not be refused. A scope that has since gone is admitted too;
   * the CLI answers it as a state or a refusal with a sentence, which is the
   * honest answer, and it is a value the CLI itself named either way. The map is
   * cleared wherever `feeds` is, for the same reason the caches above are: what
   * one installation's project lists says nothing about another's.
   */
  const graphScopes = new Map<string, Set<string>>()

  /** teachGraphScopes records what one answer of a binding listed, as the union
   * the doc above describes: every caller adds to the set rather than replacing
   * it, and a read that answered nothing adds nothing. Both reads that teach --
   * `graphRead` out of a document's `sources[]`, `orchestratorMap` out of its
   * `nodes[].id` -- come through here, so the two cannot record on different
   * terms. */
  const teachGraphScopes = (binding: string, scopes: readonly string[]): void => {
    if (scopes.length === 0) return
    const listed = graphScopes.get(binding) ?? new Set<string>()
    for (const scope of scopes) listed.add(scope)
    graphScopes.set(binding, listed)
  }

  /** nowMs is the console's own clock in milliseconds, the one the sources are
   * built with (`options.clock`), so a test that moves the clock moves this
   * interval with it rather than reaching for the wall clock here. */
  const nowMs = (): number => (deps.clock ?? ((): Date => new Date()))().getTime()

  /**
   * epoch is what "the build in flight is no longer the one that matters" is
   * written as. Building a source is asynchronous -- it resolves the binary and
   * probes its version -- and `drop` can run in the middle of one: the operator
   * removes the installation while the console is reading from it. A build that
   * finishes after that must not bind, because `bound` is what every later read
   * is handed, and a source bound for an installation the store no longer names
   * is a `fugaro watch` child nobody holds and nobody will ever close -- which
   * is the one thing `forget` exists to prevent.
   */
  let epoch = 0

  const noInstallation = (): NoInstallation =>
    new NoInstallation(
      noInstallationState({
        reason: 'no installation is chosen, so there is no binary for the console to read',
        ...(deps.home === undefined ? {} : { home: deps.home }),
      }),
    )

  /**
   * superseded is the refusal for a read whose build landed after the console
   * stopped showing the installation it was for: the operator moved to another
   * installation, or removed this one.
   *
   * It is **not** always D13's no-installation state. When the console has moved
   * to another installation, one is chosen, its binary is there and its source
   * is being built -- and a screen saying "no installation is chosen, so there
   * is no binary for the console to read" would be describing a console that is
   * not this one, with a `searched` list and an install command to match. The
   * store is read here, at the moment of the refusal, so the sentence is about
   * what actually happened: a removal is D13's state, and a switch is a read for
   * an installation the console has stopped showing. A build superseded by a
   * **checkout change** lands here too, and the sentence is right for it as well:
   * the read was for the binding that named the previous directory, which is a
   * binding the console is no longer showing.
   */
  const superseded = (): SourceRefusal =>
    deps.installation() === null
      ? noInstallation()
      : new SourceRefusal('the console is no longer showing the installation this read was for')

  const resolve = async (): Promise<CliSource> => {
    const installation = deps.installation()
    if (installation === null) throw noInstallation()
    const key = bindingKey(installation)
    if (bound !== null && bound.key === key) return bound.source
    if (pending !== null && pending.key === key) return pending.source
    // A different binding, or none: the previous source's children are stopped
    // before a new one is built. `bound` is cleared first so a read that arrives
    // while the close is in flight cannot be handed the source that is on its way
    // out -- and the build is registered as `pending` **before** that close is
    // awaited, so the read that arrives in the same window joins this build
    // instead of starting a second one for the same binding (which would leave the
    // first refused as a superseded build, and cost a second probe of a binary
    // that was already being probed).
    const previous = bound
    bound = null
    // The feeds of the binding that is going, and **only** those. An entry for
    // the binding being built is a subscription that arrived before its source
    // existed (`lazyFeed`), and clearing it would leave that feed's own stop
    // looking for an entry that is not there: the child would run on with
    // nothing holding it (H6 -- a `graph --watch` child outliving the Graph tab).
    // The keys themselves cannot be reused across bindings -- `feedKey` carries
    // the installation -- so this is about the *same* installation's entries
    // surviving the first build of the binding they were registered for.
    for (const [entryKey, entry] of feeds) {
      if (entry.binding !== key) feeds.delete(entryKey)
    }
    planReads.clear()
    graphReads.clear()
    graphScopes.clear()
    epoch += 1
    const mine = epoch
    const source = (async (): Promise<CliSource> => {
      if (previous !== null) await previous.source.close()
      const created = await create(installation)
      if (mine !== epoch) {
        // Dropped, or superseded by a build for another binding, while this
        // one was in flight. `forget` could not close what did not exist yet, so
        // this source is closed here -- nothing else holds it -- and the read
        // that asked for it is refused for what actually happened.
        void created.close().catch(() => undefined)
        throw superseded()
      }
      bound = { key, source: created }
      pending = null
      return created
    })()
    pending = { key, source }
    // A build that failed is not kept as this installation's pending build: the
    // probe can fail for a reason that passes (a `version` that did not answer
    // in time on a loaded machine, a binary mid-upgrade), and a rejection kept
    // here would answer every later read with it until the operator switched
    // installations. The next read builds again.
    source.catch(() => {
      if (pending !== null && pending.source === source) pending = null
    })
    return source
  }

  const installationRef = (installation: BoundInstallation): InstallationRef => ({
    binaryPath: installation.binaryPath ?? '',
    version: installation.version ?? '',
    project: installation.project,
    // Which rule 4 place this installation's binary comes from, **as the
    // binding knows it**: the store's own override when the record carries one
    // (rule 4's first candidate), and the well-known install locations
    // otherwise -- which is the ordinary case, because the console never stores
    // the path it resolved (owner's ruling of 2026-10-20). The binding carries
    // the override and nothing else, so an empty `binaryPath` here means rule 4
    // will be walked, and this field is what says so while there is no source to
    // ask. The *built* source answers the finer question from its own
    // resolution (`resolution.source`, this file), where an override that has
    // gone falls through and the word is the location that answered.
    source: installation.binaryPath === undefined || installation.binaryPath === '' ? 'well-known' : 'configured',
    ...(installation.checkout === undefined ? {} : { checkout: installation.checkout }),
  })

  /**
   * lazyFeed wraps one subscription, and the caller names which subscription it
   * is (`subscribeLive` or `subscribeGraph`) rather than this function choosing:
   * the two are different children with different contracts, and the only thing
   * they share is that both are reached asynchronously and polled.
   *
   * It is deliberately small: the three listeners attach once the source exists
   * (nothing in this console calls them yet -- the surface is `invoke`-only and
   * both feeds are polls), and `current`/`stop` are the two the handler uses.
   *
   * Every `current()` asks the bound source for the feed again rather than
   * keeping the first stream it was handed. Both subscription methods answer the
   * same stream while it is live and drop one that has *ended*, so the poll after
   * a child exited (or was evicted past `MAX_LIVE_FEEDS`) starts a fresh child; a
   * stream held here would be polled dead forever.
   *
   * **`endedFloorMs` holds that re-subscription to a cadence, for a feed that has
   * ended.** A child that exits at once -- a scope its own CLI refuses, no
   * database, no bucket -- leaves a refusal and no stream at all, and the poll
   * that finds it gone would otherwise start another child on every tick and open
   * the project's cloud again to be refused again. The answer the feed gave is
   * kept with the console clock of the moment it ended, and a call inside the
   * floor is answered with it. `null` is the live feed's rule: the `watch` child
   * is wanted on every poll, and a feed that has gone is a feed the screen is
   * owed back.
   */
  const lazyFeed = (subscribe: (source: CliSource) => LiveFeed, endedFloorMs: number | null): LiveFeed => {
    let real: LiveFeed | null = null
    let attaching: Promise<LiveFeed> | null = null
    /** the answer the feed in hand gave, and when it ended -- `null` while it
     * lives, which is what makes the floor below about a feed that is *gone*. */
    let answering: Promise<Snapshot> | null = null
    let endedAt: number | null = null
    /** endedAnswer is the answer a feed that has ended left, for as long as the
     * floor holds it: `null` means this call is due a child. */
    const endedAnswer = (): Promise<Snapshot> | null => {
      if (endedFloorMs === null || endedAt === null || answering === null) return null
      return nowMs() - endedAt < endedFloorMs ? answering : null
    }
    const attach = (): Promise<LiveFeed> => {
      attaching = resolve().then((source) => {
        const feed = subscribe(source)
        // A source answers the **same stream** for the same key while it is live
        // (`CliSource.subscribeGraph`), and this runs on every poll: what is
        // watched once per stream is the stream's own end. Registered per call,
        // the listener below would grow that stream's set by one a second for as
        // long as the tab is open, and every one of them would run when the child
        // finally ended.
        if (feed === real) return feed
        real = feed
        answering = null
        endedAt = null
        feed.onEnded(() => {
          endedAt = nowMs()
        })
        return feed
      })
      return attaching
    }
    const defer = (wire: (feed: LiveFeed) => Unsubscribe): Unsubscribe => {
      let off: Unsubscribe | null = null
      let stopped = false
      void attach()
        .then((feed) => {
          if (!stopped) off = wire(feed)
        })
        .catch(() => undefined)
      return () => {
        stopped = true
        if (off !== null) off()
      }
    }
    return {
      get latest(): Snapshot | null {
        return real === null ? null : real.latest
      },
      onChange: (listener) => defer((feed) => feed.onChange(listener)),
      onNotice: (listener) => defer((feed) => feed.onNotice(listener)),
      onEnded: (listener) => defer((feed) => feed.onEnded(listener)),
      current: async (): Promise<Snapshot> => {
        const held = endedAnswer()
        if (held !== null) return held
        const feed = await attach()
        answering = feed.current()
        return answering
      },
      stop: async (): Promise<void> => {
        if (real !== null) {
          await real.stop()
          return
        }
        if (attaching !== null) {
          const feed = await attaching.catch(() => null)
          if (feed !== null) await feed.stop()
        }
      },
    }
  }

  /** drop clears the binding and stops everything the bound source started.
   * `forget` and `close` are the same act under two names: the interface's
   * `close` stops every child this source started, and `forget` is what
   * `onRemoved` calls -- an installation that is gone must leave nothing running
   * for it. */
  const drop = async (): Promise<void> => {
    const previous = bound
    bound = null
    pending = null
    feeds.clear()
    planReads.clear()
    graphReads.clear()
    graphScopes.clear()
    // A build in flight is invalidated here rather than awaited: it is for an
    // installation that is gone, and it closes its own source when it lands.
    epoch += 1
    if (previous !== null) await previous.source.close()
  }

  const read = async <T>(operation: string, go: (source: CliSource) => Promise<T>): Promise<T> => {
    let source: CliSource
    try {
      source = await resolve()
    } catch (error) {
      // A source that could not be built is the read's refusal, named: the CLI's
      // own sentence when it printed one (a binary whose version cannot be read),
      // and the console's own no-installation sentence otherwise.
      if (error instanceof SourceRefusal) throw error
      throw new SourceRefusal(`${operation} failed: ${error instanceof Error ? error.message : String(error)}`)
    }
    return go(source)
  }

  return {
    get installation(): InstallationRef {
      const installation = deps.installation()
      if (installation === null) throw noInstallation()
      return installationRef(installation)
    },
    version: () => read('cli.version', (source) => source.version()),
    subscribeLive(args: ValidatedArguments): LiveFeed {
      // One feed object per (installation, arguments) while it is live, which is
      // the idempotency `FugaroSource.subscribeLive` states. The key is the
      // active installation's id and the arguments that reach a word of the
      // child's argv (`keyedArguments`): the same arguments under a different
      // installation are legitimately a different feed, and an argument the child
      // is never asked is not part of the child at all.
      const installation = deps.installation()
      if (installation === null) throw noInstallation()
      const key = feedKey('live.watch', installation.id, args)
      const existing = feeds.get(key)
      if (existing !== undefined) return existing.feed
      const feed = lazyFeed((source) => source.subscribeLive(args), null)
      feeds.set(key, { binding: bindingKey(installation), feed })
      return feed
    },
    /**
     * subscribeGraph is `subscribeLive`'s shape over the graph's own child, and
     * it differs in three ways, all of them the read above's rather than the
     * `watch` feed's:
     *
     *   - **the scope is admitted here**, on `graphScopes` alone and before
     *     `resolve`: an id no previous answer of this installation listed is
     *     refused with `NO_GRAPH_SCOPE` with no binary probed and no child
     *     spawned (F21). The feed does **not** teach new scopes and does not need
     *     to: a live feed is opened for a scope a document already listed, and
     *     `all` -- the selector, not a member -- is admitted without being
     *     listed. What the CLI itself rejects inside an admitted scope is its own
     *     refusal, with its own sentence, on the frame or on the child's exit.
     *     **A named scope has the same floor `graphRead` below gives it**
     *     (`ORCHESTRATOR_MAP_CLI_FLOOR`, F40): below it a scope whose id carries
     *     C-ORCH's separator is refused with `NO_NAMED_SCOPE`, before the
     *     membership rule and before any child, so a feed cannot be opened on a
     *     spelling the installation's CLI does not read.
     *   - **no cadence while the child lives, and `graph.read`'s floor once it has
     *     died.** A floor exists to keep a *read* from spawning once per poll, and
     *     a live feed is one child for as long as it is wanted -- the thing that
     *     bounds it is `MAX_LIVE_FEEDS` on the source below. But a child that
     *     exits at once (a scope its own CLI refuses, no database, no bucket) is
     *     not a stream that can be polled: the poll starts the next child, so
     *     without a floor the Graph tab would open the project's cloud once a
     *     second to be refused again, where `graph.read` beside it asks once a
     *     minute. So a feed that has **ended** holds the answer it left for
     *     `GRAPH_READ_MIN_INTERVAL_MS`, per scope (`lazyFeed`'s `endedFloorMs`),
     *     and the tab is answered with the refusal it already has.
     *   - **no checkout is required**, exactly as `graphRead` requires none: the
     *     stream reads the project's stored view through the caller's own
     *     credential, from wherever the child runs.
     *
     * The key is the installation and the arguments **that reach a word of the
     * child's argv** (`keyedArguments`), as above, so a poll with the same scope
     * is answered by the feed that is already live. `visible` is deliberately
     * not part of it: it reaches no argv, so it decides whether the child runs
     * rather than which child it is -- and the two calls this surface is asked
     * for differ by exactly that argument, the poll (`{source}`) and the stop
     * (`{source, visible: false}`). Keyed on it, the stop would look for a feed
     * that does not exist, answer nothing, and leave the running child alive
     * (H6).
     */
    subscribeGraph(args: ValidatedArguments): LiveFeed {
      const installation = deps.installation()
      if (installation === null) throw noInstallation()
      const scope = typeof args['source'] === 'string' ? args['source'] : GRAPH_SCOPE_ALL
      if (graphScopeIsNamed(scope) && !orchestratorMapSupported(installation.version ?? '')) {
        throw new SourceRefusal(NO_NAMED_SCOPE)
      }
      if (scope !== GRAPH_SCOPE_ALL && !(graphScopes.get(bindingKey(installation))?.has(scope) ?? false)) {
        throw new SourceRefusal(NO_GRAPH_SCOPE)
      }
      const key = feedKey('graph.watch', installation.id, args)
      const existing = feeds.get(key)
      if (existing !== undefined) return existing.feed
      const feed = lazyFeed((source) => source.subscribeGraph(args), GRAPH_READ_MIN_INTERVAL_MS)
      feeds.set(key, { binding: bindingKey(installation), feed })
      return feed
    },
    /**
     * stopGraphWatch stops the feed these arguments name, and the act is
     * **forgetting it as well as stopping it**: the entry leaves the map here, so
     * the next `subscribeGraph` for the same scope builds a new child rather than
     * handing back the stopped one. The stop itself is the source's own (H6): the
     * child's `SIGTERM`, then `SIGKILL` after the grace period, the shutdown
     * every other long-lived child of this console gets.
     *
     * It never refuses and never throws. An arguments object that names no feed
     * -- a second stop, a scope whose feed the ceiling already evicted, a console
     * whose installation has just gone -- is the state the caller asked for: a tab
     * that is not on screen must not be able to fail, and there is nothing here
     * for it to fail at.
     */
    stopGraphWatch: async (args) => {
      const installation = deps.installation()
      if (installation === null) return
      const key = feedKey('graph.watch', installation.id, args)
      const entry = feeds.get(key)
      if (entry === undefined) return
      feeds.delete(key)
      await entry.feed.stop()
    },
    showBudget: (args) => read('budget.show', (source) => source.showBudget(args)),
    runReport: (args) => read('spend.report', (source) => source.runReport(args)),
    listRuns: (args) => read('runs.list', (source) => source.listRuns(args)),
    statsRuns: (args) => read('runs.stats', (source) => source.statsRuns(args)),
    summaryRuns: (args) => read('runs.summary', (source) => source.summaryRuns(args)),
    /**
     * planStatus is the surface's one read with a precondition and a cadence.
     *
     * The precondition is the checkout. The CLI resolves the plan's `docs/`
     * directory from the child's working directory, and an installation that
     * records none has no directory for the read to be about: this refuses with
     * `NO_PLAN_CHECKOUT` **before** `resolve` -- so no binary is probed, no
     * child is spawned, and the console does not quietly read whatever
     * repository it happens to be sitting in. That the renderer cannot supply a
     * directory is `src/main/ipc.ts`'s guarantee, stated there; this is the
     * other half, where the console refuses to guess one.
     *
     * **The second precondition is the version floor on `--no-merges`** (IR4):
     * the flag is newer than the oldest CLI this console supports, so an
     * installation below `PLAN_STATUS_NO_MERGES_CLI_FLOOR` is refused with
     * `NO_PLAN_NO_MERGES` before `resolve`, on `orchestratorMap`'s terms -- an
     * older CLI handed the word answers `unknown flag: --no-merges` and fails
     * the whole read, which is a failure the operator can do nothing about.
     * `merges_read: false` is the contract's own answer for the read, so serving
     * the merges-included document under this argument would be a screen told
     * the merges were not read when they were.
     *
     * **The third precondition is the version floor on the plan window** (RW,
     * D3534): `--window`, `--expand`, `--node` and `--page` are one read, newer
     * than every CLI that has shipped, so a payload naming any of them below
     * `PLAN_STATUS_WINDOW_CLI_FLOOR` is refused with `NO_PLAN_WINDOW` before
     * `resolve`, for `--no-merges`'s reason -- an older CLI answers `unknown
     * flag: --window` and fails the whole read. The four are asked as one fact
     * because the release that carries one carries all of them, and a payload
     * carries an expand's `--node` only beside its `--expand`.
     *
     * The cadence is `PLAN_STATUS_MIN_INTERVAL_MS`, keyed by the binding *and*
     * the argv the arguments become (`--all` is a different document, not a
     * wider one; `all: false` is the same argv as no `all`, and `--no-merges` is
     * a third document -- the same canvas with no merge state read -- so it must
     * not be served the merges-included read for up to a minute). **The window's
     * four are four more keys**: a page the paged read answers with is a
     * different document from the window's own, so an expand must never be
     * served the window's entry, and the two plans a paged read can name are two
     * documents besides. The entry is
     * the read itself, **in flight** as well as answered, so calls that arrive
     * while the child runs share it rather than each spawning one, and a refused
     * read holds the floor like an answered one. The `at` recorded is the clock
     * reading **after** the child finished, so the interval is a floor on the
     * time between two spawns rather than on the time between a spawn and the
     * next request.
     */
    planStatus: async (args) => {
      const installation = deps.installation()
      if (installation === null) throw noInstallation()
      if (installation.checkout === undefined) throw new SourceRefusal(NO_PLAN_CHECKOUT)
      if (args['noMerges'] === true && !planStatusNoMergesSupported(installation.version ?? '')) {
        throw new SourceRefusal(NO_PLAN_NO_MERGES)
      }
      const asksForWindow =
        args['window'] === true ||
        typeof args['expand'] === 'string' ||
        typeof args['node'] === 'string' ||
        typeof args['page'] === 'string'
      if (asksForWindow && !planStatusWindowSupported(installation.version ?? '')) {
        throw new SourceRefusal(NO_PLAN_WINDOW)
      }
      const words =
        `${args['all'] === true ? '--all' : ''}\u0000` +
        `${args['noMerges'] === true ? '--no-merges' : ''}\u0000` +
        `${args['window'] === true ? '--window' : ''}\u0000` +
        `${typeof args['expand'] === 'string' ? `--expand=${args['expand']}` : ''}\u0000` +
        `${typeof args['node'] === 'string' ? `--node=${args['node']}` : ''}\u0000` +
        `${typeof args['page'] === 'string' ? `--page=${args['page']}` : ''}`
      const key = `${bindingKey(installation)}\u0000${words}`
      const cached = planReads.get(key)
      if (cached !== undefined && (cached.at === null || nowMs() - cached.at < PLAN_STATUS_MIN_INTERVAL_MS)) {
        return cached.reading
      }
      const reading = read('plan.status', (source) => source.planStatus(args))
      const entry: { readonly reading: Promise<Snapshot>; at: number | null } = { reading, at: null }
      planReads.set(key, entry)
      const settled = (): void => {
        entry.at = nowMs()
      }
      reading.then(settled, settled)
      return reading
    },
    /**
     * graphRead is the surface's other read with rules of its own: **which
     * scopes may be named**, and the cadence.
     *
     * The scope is the half of this that is a security boundary rather than a
     * cost. `fugaro graph --source` is closed to `all`, `coordinator` and an id
     * of the right shape (`H1`) and `src/main/ipc.ts` refuses everything else
     * before argv is built -- but the id grammar admits an id that exists
     * nowhere, so a renderer could name one and have this process spawn a read
     * for a scope no project has (F21). So an id is admitted here only when a
     * **previous answer of this installation listed it**
     * (`graphScopes` above): the read teaches the surface which scopes exist,
     * and nothing else is ever spawned. `all` is the one value admitted without
     * being listed, because it is the selector rather than a source -- it is what
     * a caller that names no scope is answered with, and what the Graph asks for
     * when the plan scope refuses for want of a checkout, never what a screen
     * opens on. The refusal is `NO_GRAPH_SCOPE`, thrown **before**
     * `resolve` -- no binary is probed and no child runs. `graph.read` is
     * answered whatever the installation's checkout is: the read needs none.
     *
     * **A named scope has a floor of its own, and it is asked first** (F40):
     * `orchestrator:<project>~<name>` is a spelling only the release that ships
     * `orchestrator map --json` reads (`ORCHESTRATOR_MAP_CLI_FLOOR`), so below it
     * the read is refused with `NO_NAMED_SCOPE` -- before the membership rule,
     * because the older CLI's document cannot list a named scope either, and the
     * honest answer to a renderer that asked for one is that this installation's
     * CLI is too old, not that the scope is missing.
     *
     * The cadence is `GRAPH_READ_MIN_INTERVAL_MS`, keyed by the binding *and*
     * the scope, on the same terms as `planStatus`'s above: the entry is the read
     * itself, in flight as well as answered, and the clock is read after the
     * child finished.
     *
     * **What the answer listed is recorded whatever the caller does with it**, so
     * a scope a screen has stopped looking at is still admitted later in the same
     * binding; a refused read records nothing, since it has no document to read
     * scopes out of.
     */
    graphRead: async (args) => {
      const installation = deps.installation()
      if (installation === null) throw noInstallation()
      const binding = bindingKey(installation)
      const scope = typeof args['source'] === 'string' ? args['source'] : GRAPH_SCOPE_ALL
      if (graphScopeIsNamed(scope) && !orchestratorMapSupported(installation.version ?? '')) {
        throw new SourceRefusal(NO_NAMED_SCOPE)
      }
      if (scope !== GRAPH_SCOPE_ALL && !(graphScopes.get(binding)?.has(scope) ?? false)) {
        throw new SourceRefusal(NO_GRAPH_SCOPE)
      }
      const key = `${binding}\u0000${scope}`
      const cached = graphReads.get(key)
      if (cached !== undefined && (cached.at === null || nowMs() - cached.at < GRAPH_READ_MIN_INTERVAL_MS)) {
        return cached.reading
      }
      const reading = read('graph.read', (source) => source.graphRead(args))
      const entry: { readonly reading: Promise<Snapshot>; at: number | null } = { reading, at: null }
      graphReads.set(key, entry)
      const settled = (): void => {
        entry.at = nowMs()
      }
      reading.then(settled, settled)
      void reading.then(
        (snapshot) => teachGraphScopes(binding, graphSourcesOf(snapshot.document)),
        () => undefined,
      )
      return reading
    },
    /**
     * orchestratorMap is the map read (CG7a), and it is the one read here whose
     * **floor is asked before `resolve`**: `orchestrator map --json` is
     * registered from `ee/` and no release carries it yet, so
     * `ORCHESTRATOR_MAP_CLI_FLOOR` is unset and every installation is answered
     * `orchestratorMapFloorRefusal` -- no binary probed, no child spawned, and
     * no `unknown command "map"` for the Coordinator tab to draw as a failure
     * the operator cannot act on. The sentence names the version in hand, the
     * version the read needs and `CONSOLE_CLI_UPGRADE_COMMAND`, the one command
     * that gets it (D3538, F19). Once a release carries the command the constant
     * names it and every CLI at or above it reads the map. The handler is
     * `async` for `graphRead`'s reason: the method is declared as one returning
     * a promise, so its refusal has to arrive as a rejected promise, never as a
     * synchronous throw out of a call the surface drew as pending.
     *
     * **At or above the floor, a child that does not know the read's own argv is
     * its own sentence.** `orchestrator map` is registered from `ee/`, so a core
     * build of a released version has the family and not the command: the
     * operator's version is fine and there is nothing to upgrade, so the child's
     * own words -- `unknown flag: --json` and its two siblings, or `unknown
     * command "map"` from a CLI older than the family, both matched by the
     * constant above -- are replaced with `NO_ORCHESTRATOR_MAP_BUILD` rather
     * than printed as a failure they cannot act on (D3538, F19). Those words are
     * the one thing this build's absence looks like.
     *
     * It has no other precondition and no cadence: the read is the caller's own
     * database node, so there is no directory on this machine to refuse for,
     * and the map is rebuilt from the leases on every call -- a minimum interval
     * between two calls would only delay the picture a screen opened to see.
     *
     * **What the answer drew is recorded, exactly as `graphRead` records what its
     * answer listed** (CG7b): every `nodes[].id` of the document becomes an
     * admitted `orchestrator:<id>` scope. The press that opens one box is
     * `graph.read --source orchestrator:<id>`, and the membership rule admits a
     * scope only once an answer of this installation has named it -- the map
     * carries no `sources[]`, so without this the drill-down the map's own
     * drawing invites would be refused `NO_GRAPH_SCOPE`. A refused read records
     * nothing, on `graphRead`'s terms: there is no document to read ids out of.
     */
    orchestratorMap: async (args) => {
      const installation = deps.installation()
      if (installation === null) throw noInstallation()
      const version = installation.version ?? ''
      if (!orchestratorMapSupported(version)) {
        throw new SourceRefusal(orchestratorMapFloorRefusal(ORCHESTRATOR_MAP_CLI_FLOOR, version))
      }
      const reading = read('orchestrator.map', (source) => source.orchestratorMap(args)).catch(
        (error: unknown) => {
          if (error instanceof SourceRefusal && ORCHESTRATOR_MAP_NOT_IN_BUILD.test(error.sentence)) {
            throw new SourceRefusal(NO_ORCHESTRATOR_MAP_BUILD)
          }
          throw error
        },
      )
      void reading.then(
        (snapshot) => teachGraphScopes(bindingKey(installation), orchestratorMapScopesOf(snapshot.document)),
        () => undefined,
      )
      return reading
    },
    /**
     * roadmapMove is the record's one write (GV3.2). It goes through `read`'s
     * resolution for the reason every other call does -- a console with no
     * installation must refuse rather than plan over nothing -- and it takes no
     * cadence of its own: a preview and the confirmation that follows it are two
     * calls the operator made, and the source's own `#roadmap` is what the second
     * is checked against. The three checks that decide whether a move may be
     * attempted at all (the record was read, the task's key was listed, the box's
     * key was listed) are that class's too, on the document it holds -- and the
     * state the record has moved past since (`--expect`) is the CLI's, whose
     * refusal is the sentence the screen shows.
     *
     * **It is the one call that empties the graph read's floor, and it does so
     * on the two answers that say the record moved under the document.** An
     * `applied` outcome is the record changed (§6.24), so every `graph.read`
     * answer held here was read before the move: served from that floor, the
     * screen's own re-read of the document the move changed would be the pre-move
     * document, the source would not be re-taught what the record holds now, and
     * the undo the sheet offers next -- `--expect` is the release the record
     * holds **now** (design section 5.1 rule 14) -- would be built with the
     * release from before the move and refused as stale by the CLI's
     * compare-and-set, as would any further move of that task, for up to a
     * minute.
     *
     * **A `refused` outcome carrying `current` is the same defect and not a
     * hypothetical one** (GV3.1's compare-and-set): the writer checks `expect`
     * again when the apply job runs, and the refusal it answers with carries the
     * release the record holds now -- so the record is precisely *not* where this
     * source's document left it, and the drawing, the preview's `in` field and
     * every `--expect` built from it are all about a record that is gone. Left
     * cached, the screen's own re-read is the pre-move document for the rest of
     * the floor and each retry is refused the same way, which is what makes a
     * string of confirmations after someone else's move look like a console that
     * refuses everything. `failed` and `pending` change nothing and leave the
     * floor where it is: neither says what the record now holds.
     */
    roadmapMove: async (args) => {
      const answer = await read('roadmap.move', (source) => source.roadmapMove(args))
      const outcome = answer.outcome
      if (outcome?.status === 'applied' || (outcome?.status === 'refused' && outcome.current !== null)) {
        graphReads.clear()
      }
      return answer
    },
    /** managedStatus has no precondition and no cadence, for
     * coordinatorIntents's reason: the marks and the audit record are the
     * caller's own database node, so there is no directory on this machine to
     * refuse for, and the newest record is the newest record -- holding a floor
     * between two calls would hide it for no gain. Its document is closed and
     * its bound is the command's, so there is nothing here to widen. */
    managedStatus: (args) => read('managed.status', (source) => source.managedStatus(args)),
    /** policyShow has no precondition and no cadence either: the read is the
     * project's own database node, aimed with `--project`/`--config` the
     * resolver settles, so there is no directory to refuse for -- and the
     * published node is replaced in place when a policy is published, so a floor
     * between two calls would draw a stale one. */
    policyShow: (args) => read('policy.show', (source) => source.policyShow(args)),
    /** listRepos has no precondition and no cadence, for policyShow's reason:
     * the read is the allow-list node, this machine's own config and the
     * installation's history with the caller's own credential, and no checkout
     * stands behind it -- so a console with an installation and no checkout
     * still answers. A floor between two calls would hold an enrolment an
     * operator has just made behind a minute-old listing. */
    listRepos: (args) => read('repos.ls', (source) => source.listRepos(args)),
    /** reposStatus has no precondition and no cadence either, and the second
     * half is the deliberate one: its answer is the state of an enrolment an
     * operator may be changing right now -- a job being deployed, a secret
     * version being stored -- so a minute-old "everything is in place" in front
     * of a row that has just started failing is exactly the misreading the
     * command exists to prevent. It needs no directory: the read is the jobs,
     * the containers' metadata and this machine's config, never a checkout. */
    reposStatus: (args) => read('repos.status', (source) => source.reposStatus(args)),
    diagnoseRun: (args) => read('run.diagnose', (source) => source.diagnoseRun(args)),
    readRunLogs: (args) => read('run.logs', (source) => source.readRunLogs(args)),
    runLogLink: (args) => read('run.logLink', (source) => source.runLogLink(args)),
    listSecrets: (args) => read('secrets.inventory', (source) => source.listSecrets(args)),
    listAccounts: (args) => read('accounts.inventory', (source) => source.listAccounts(args)),
    /** listModels has no precondition and no cadence, for coordinatorIntents's
     * reason: the read is the installation's own project config and the price
     * catalog it already has, with no bucket, no database and no host behind it,
     * so there is no directory on this machine to refuse for and nothing to be
     * gained by holding a floor between two calls. */
    listModels: (args) => read('models.list', (source) => source.listModels(args)),
    /** readSeats has no precondition and no cadence, and the second half is the
     * deliberate one: this is the Project tab's **one expensive read** -- the
     * installation's bucket listed and one `task.json` opened per run of the
     * last 90 days (`seatsRequesters`, `internal/cli/seats.go`) -- and a floor
     * between two calls would answer a figure the operator can see is stale
     * without saying so. The tab reads it once when it opens and once per
     * refresh, and the estimate moves as runs are minted; nothing here holds a
     * minute-old count in front of a newer one. It needs no directory either
     * (the read is the bucket and this machine's own config, never a checkout),
     * so a console with an installation and no checkout still answers. */
    readSeats: (args) => read('seats.read', (source) => source.readSeats(args)),
    /** listMembers has no precondition and no cadence, and both halves are
     * deliberate. It passes no `--dir` and needs none: the installation is the
     * `--project` the spawn fixes, so a console with an installation and no
     * checkout still answers. The checkout the child stands in is read the way
     * every cloud read reads it -- to name the installation it lists -- and
     * remembered by none, which is what puts the read on `consoleReadPaths`. It
     * holds no floor between two calls either, because a roster is somebody
     * else's edit: an admin's `fugaro user grant` lands in the node the moment
     * they run it, and a minute-old answer in front of a newer one would show a
     * role that has already moved. */
    listMembers: (args) => read('members.list', (source) => source.listMembers(args)),
    /** readPendingSteps has no precondition and no cadence, and both halves are
     * deliberate. It needs no directory: the installation is the `--project`
     * the spawn fixes, and the record it reads is that installation's own --
     * so a console with an installation and no checkout still answers. It
     * passes no `--dir` and remembers no checkout, which is what puts the read
     * on `consoleReadPaths` (`internal/cli/project.go`). It holds no floor
     * between two calls either, and that is the point of the read: a pending
     * step is written by a management command the operator just ran, and an
     * answer held back for a minute would show a list the screen has already
     * changed.
     *
     * **It is answered on an installation whose cloud is unreachable**, which
     * is why no cloud precondition is written here: the child reads a file on
     * this machine, and the steps it lists are exactly what a lapsed or
     * offline installation still owes. */
    readPendingSteps: (args) => read('apply.pending', (source) => source.readPendingSteps(args)),
    /** readSettings has no precondition and no cadence either: the read is the
     * registry, the project layer's cache, the local config and the checkouts
     * this machine remembers, with no bucket, no database and no host behind
     * it. It is the read an edit is decided against (`writable`, `owner`,
     * `target_layer`), and a screen that had to wait a minute between the write
     * and the re-read would draw a table it knows is out of date. */
    readSettings: (args) => read('settings.read', (source) => source.readSettings(args)),
    /**
     * settingsEditArgv and settingsEdit are the settings write's two halves (the
     * settings-edit plan's C3), and neither is a read: the first answers the
     * exact argv one phase spawns, which the confirmation window shows, and the
     * second spawns that phase.
     *
     * They go through `read`'s resolution for the reason every other method
     * does -- a console with no installation must refuse rather than plan over
     * nothing -- and **not** through any cadence or precondition: each call is
     * one edit the operator asked for, and a dry run cached from a minute ago
     * would be a classification the file may have moved under.
     */
    settingsEditArgv: (args, phase, layer) =>
      read('settings.edit', async (source) => source.settingsEditArgv(args, phase, layer)),
    settingsEdit: (args, phase, layer, shown) =>
      read('settings.edit', (source) => source.settingsEdit(args, phase, layer, shown)),
    environmentReport: (args) => read('environment.report', (source) => source.environmentReport(args)),
    forget: drop,
    close: drop,
  }
}

/** sortedArguments is one argument object with its keys in a fixed order, so two
 * calls with the same arguments answer the same key however the object was
 * built. Values are already validated (strings and booleans only). */
function sortedArguments(args: ValidatedArguments): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const key of Object.keys(args).sort()) out[key] = args[key]
  return out
}

/**
 * feedKey is the key one bound live feed is held under: the installation, and
 * the arguments that reach a word of the child's argv (`keyedArguments`).
 *
 * **An argument that reaches no word is left out of it, and that is what makes a
 * stop find the feed a poll started.** `graph.watch`'s `visible` says whether
 * the child runs rather than what it is asked, so the renderer's poll
 * (`{source}`) and its stop (`{source, visible: false}`) name one child; keyed on
 * the raw arguments they would be two, the stop would find nothing, and the
 * `graph --watch` child would outlive the Graph tab (H6).
 *
 * The installation is part of the key because the same arguments under another
 * installation are legitimately another child.
 */
function feedKey(operation: SpawnOperationName, installationId: string, args: ValidatedArguments): string {
  return `${installationId}\u0000${JSON.stringify(sortedArguments(keyedArguments(operation, args)))}`
}

/**
 * parseStdout reads a one-shot read's stdout. Every one-shot command in the
 * console's set prints ONE document indented over several lines
 * (`console/docs/json-contract.md` section 9.2: a line parser is right only for
 * `watch` and `logs`), so the document is read whole: it opens with a `{` at
 * the start of a line and closes with a `}` alone at the start of a line --
 * the shape `json.MarshalIndent` and `SetIndent` write, where every nested line
 * is indented -- or it is one compact line. A nested `{}` is indented and is
 * never taken for the document. A line outside the document that is not blank
 * is kept as a notice (the CLI's degraded-mode sentences share the stream).
 *
 * A read whose stdout holds no document, a torn one, or more than one answers
 * `document: null`, which the caller turns into a refusal rather than an empty
 * screen or a guess at which document was meant.
 */
export function parseStdout(
  stdout: string,
  receivedAt = '',
): { readonly document: JSONObject | null; readonly notices: readonly Notice[] } {
  const notices: Notice[] = []
  const documents: JSONObject[] = []
  let torn = false
  const lines = stdout.split('\n').map((line) => line.replace(/\r$/, ''))
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i] as string
    if (line.trim() === '') continue
    if (!line.startsWith('{')) {
      notices.push({ text: line, receivedAt })
      continue
    }
    const compact = decodeFeedLine(line)
    if (compact.kind === 'document') {
      documents.push(compact.document)
      continue
    }
    // An indented document: read to the `}` that closes it at column 0.
    let end = i + 1
    while (end < lines.length && lines[end] !== '}') end += 1
    if (end >= lines.length) {
      torn = true
      break
    }
    const decoded = decodeDocument(lines.slice(i, end + 1).join('\n'))
    if (decoded === null) torn = true
    else documents.push(decoded)
    i = end
  }
  const document = !torn && documents.length === 1 ? (documents[0] as JSONObject) : null
  return { document, notices }
}

/** decodeDocument is one JSON object, or null for anything else. */
function decodeDocument(text: string): JSONObject | null {
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch {
    return null
  }
  if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) return null
  return parsed as JSONObject
}

/**
 * LOG_WINDOW_MAX_ENTRIES is how many `logLine` entries the log read keeps: the
 * newest ones, which is the Run screen's own cap (`RUN_LOG_CAP`,
 * `src/renderer/screens/run.ts`; `spawn.test.ts` holds the two equal). The main
 * process keeps no more than the screen can draw, and says how many it read.
 */
export const LOG_WINDOW_MAX_ENTRIES = 200

/** LOG_REQUIRED_FIELDS and LOG_OPTIONAL_FIELDS are `logLine`'s keys
 * (`internal/cli/logs.go:33`): `time`, `severity` and `message` carry no
 * `omitempty`, the other three do. No other key is kept. */
const LOG_REQUIRED_FIELDS = ['time', 'severity', 'message'] as const
const LOG_OPTIONAL_FIELDS = ['stage', 'stream', 'event'] as const

/** LogEntries is the capped window: the newest entries, oldest first, how many
 * well-shaped entries the read held in all, and how many lines it refused. */
export interface LogEntries {
  readonly entries: readonly JSONObject[]
  readonly total: number
  readonly refused: number
}

/**
 * parseLogEntries reads `logs RUN --json`'s stdout: one compact `logLine`
 * object per line (contract section 6.2), so **every** line is an entry -- not
 * one document read whole, which is the rule for the indented documents
 * (`parseStdout`).
 *
 * Each line is held to the entry's shape before it is kept: a line past the
 * feed's line cap is refused without being parsed, a torn or non-object line is
 * refused, a required field that is missing or not a string is refused, and a
 * string past the sanitizer's own input bound (`MAX_TEXT_INPUT_LENGTH`) is
 * refused. A refused line is counted, never dropped silently, and never echoed.
 * What is kept is still text from a job: the Run screen draws every field of it
 * through `putText`. Only the newest `maxEntries` are kept.
 */
export function parseLogEntries(
  stdout: string,
  limits: { readonly maxLineLength?: number; readonly maxEntries?: number } = {},
): LogEntries {
  const maxLine = limits.maxLineLength ?? MAX_FEED_LINE_LENGTH
  const maxEntries = limits.maxEntries ?? LOG_WINDOW_MAX_ENTRIES
  const entries: JSONObject[] = []
  let total = 0
  let refused = 0
  for (const raw of stdout.split('\n')) {
    const line = raw.replace(/\r$/, '')
    if (line.trim() === '') continue
    if (line.length > maxLine) {
      refused += 1
      continue
    }
    const decoded = decodeFeedLine(line)
    const entry = decoded.kind === 'document' ? logEntryOf(decoded.document) : null
    if (entry === null) {
      refused += 1
      continue
    }
    total += 1
    entries.push(entry)
    if (entries.length > maxEntries) entries.shift()
  }
  return { entries, total, refused }
}

/** logEntryOf is one `logLine` held to its shape, with only its own keys, or
 * null when it is not one. */
function logEntryOf(document: JSONObject): JSONObject | null {
  const entry: Record<string, string> = {}
  for (const key of LOG_REQUIRED_FIELDS) {
    const value = document[key]
    if (typeof value !== 'string' || value.length > MAX_TEXT_INPUT_LENGTH) return null
    entry[key] = value
  }
  for (const key of LOG_OPTIONAL_FIELDS) {
    const value = document[key]
    if (value === undefined) continue
    if (typeof value !== 'string' || value.length > MAX_TEXT_INPUT_LENGTH) return null
    entry[key] = value
  }
  return entry as JSONObject
}

/**
 * LiveStreamDeps is what a feed is built from: the supervisor's own four
 * arguments, the first-frame budget `current()` uses, and the two facts the
 * graph's feed adds.
 *
 * `operation` is the operation the stream belongs to, and it is here for the
 * refusals: a feed that ends before its first document, or that says nothing
 * within the budget, is refused **in the name of the read the screen asked
 * for** -- `live.watch` for the Live screen's child and `graph.watch` for the
 * graph's -- so the sentence on screen names the command that is actually
 * running (`SourceRefusal` is shown verbatim).
 *
 * `gate` is the feed's own rule on its frames, absent for a feed that draws
 * every one it is given; see `GraphStreamGate` for the one that does not.
 */
interface LiveStreamDeps {
  readonly spawner?: ChildSpawner | undefined
  readonly log?: SpawnLogWriter | undefined
  readonly clock?: (() => Date) | undefined
  readonly firstFrameBudgetMs?: number | undefined
  readonly operation: OperationName
  readonly gate?: GraphStreamGate | undefined
}

/**
 * LiveStream is `LiveFeed` over a supervised child: the sidecar's frames become
 * snapshots, its notices accumulate onto the next snapshot (so a degraded mode's
 * sentence travels with the document a screen draws), and an end that is not a
 * stop is a refusal the screen can show. `deps.gate`, where a feed has one, is
 * the rule a frame must pass to become a snapshot at all (`GraphStreamGate`).
 */
class LiveStream implements LiveFeed {
  #latest: Snapshot | null = null
  #notices: Notice[] = []
  #snapshots = 0
  #ended: FeedEnd | null = null
  readonly #sidecar: Sidecar
  readonly #budget: number
  readonly #operation: OperationName
  /** #gate is the feed's rule on its frames, `null` for a feed that draws every
   * one it is given. */
  readonly #gate: GraphStreamGate | null
  readonly #change = new Set<(snapshot: Snapshot) => void>()
  readonly #noticeListeners = new Set<(notice: Notice) => void>()
  readonly #endedListeners = new Set<(end: FeedEnd) => void>()
  /** #waiting is *every* `current()` call that is waiting for a first frame,
   * not one slot. `handlersFor`'s `live.watch` calls `current()` on every
   * invocation and a screen reaches that once per poll, so two polls can
   * overlap; a single slot would silently replace the first waiter, whose own
   * budget timer would then reject it -- 'no document arrived within Ns' -- on a
   * feed that is delivering documents the whole time. */
  readonly #waiting = new Set<{
    readonly resolve: (snapshot: Snapshot) => void
    readonly reject: (error: Error) => void
  }>()

  constructor(plan: SpawnPlan, deps: LiveStreamDeps) {
    this.#budget = deps.firstFrameBudgetMs ?? FIRST_FRAME_BUDGET_MS
    this.#operation = deps.operation
    this.#gate = deps.gate ?? null
    this.#sidecar = startSidecar(plan, {
      onFrame: (frame) => {
        // The gate is asked first, so a refused frame is not a snapshot at all:
        // it is not counted, it reaches no listener and it answers no
        // `current()`. A screen therefore cannot draw a document this feed has
        // already superseded, whichever door it used.
        if (this.#gate !== null && !this.#gate.keep(frame.document)) return
        this.#snapshots += 1
        const snapshot: Snapshot = {
          document: frame.document as JSONDoc,
          receivedAt: frame.receivedAt,
          sequence: this.#snapshots,
          day: frame.day,
          rolled: frame.rolled,
          notices: this.#notices,
        }
        this.#notices = []
        this.#latest = snapshot
        for (const listener of [...this.#change]) listener(snapshot)
        // Every waiter gets this frame: they all asked the same question of the
        // same feed, so they all get the same answer.
        const waiting = [...this.#waiting]
        this.#waiting.clear()
        for (const waiter of waiting) waiter.resolve(snapshot)
      },
      onNotice: (notice) => {
        this.#notices = [...this.#notices, notice]
        for (const listener of [...this.#noticeListeners]) listener(notice)
      },
      onRestart: () => undefined,
      onEnded: (end) => {
        const finished: FeedEnd = {
          reason: end.reason,
          sentence: end.sentence,
          snapshots: this.#snapshots,
        }
        this.#ended = finished
        const waiting = [...this.#waiting]
        this.#waiting.clear()
        for (const waiter of waiting) {
          waiter.reject(refusalFrom(this.#operation, end.sentence ?? 'the live feed ended before its first document'))
        }
        for (const listener of [...this.#endedListeners]) listener(finished)
      },
    }, {
      ...(deps.spawner === undefined ? {} : { spawner: deps.spawner }),
      ...(deps.log === undefined ? {} : { log: deps.log }),
      ...(deps.clock === undefined ? {} : { clock: deps.clock }),
    })
  }

  get latest(): Snapshot | null {
    return this.#latest
  }

  onChange(listener: (snapshot: Snapshot) => void): Unsubscribe {
    this.#change.add(listener)
    return () => {
      this.#change.delete(listener)
    }
  }

  onNotice(listener: (notice: Notice) => void): Unsubscribe {
    this.#noticeListeners.add(listener)
    return () => {
      this.#noticeListeners.delete(listener)
    }
  }

  onEnded(listener: (end: FeedEnd) => void): Unsubscribe {
    this.#endedListeners.add(listener)
    if (this.#ended !== null) listener(this.#ended)
    return () => {
      this.#endedListeners.delete(listener)
    }
  }

  /** current answers with the frame the feed has -- immediately when there is
   * one, and otherwise as soon as the first arrives. A feed that ends first, or
   * that says nothing within the budget, is a refusal rather than a promise that
   * never settles: a screen waiting forever is the one outcome nothing on screen
   * can describe. Overlapping calls are all answered by the same frame, and each
   * one's own budget timer is cleared by whichever answer it gets, so a call
   * that is answered late is not also refused by its own timer. */
  current(): Promise<Snapshot> {
    if (this.#latest !== null) return Promise.resolve(this.#latest)
    if (this.#ended !== null) {
      return Promise.reject(
        refusalFrom(this.#operation, this.#ended.sentence ?? 'the live feed ended before its first document'),
      )
    }
    return new Promise<Snapshot>((resolve, reject) => {
      let timer: ReturnType<typeof setTimeout> | null = null
      const waiter = {
        resolve: (snapshot: Snapshot) => {
          if (timer !== null) clearTimeout(timer)
          resolve(snapshot)
        },
        reject: (error: Error) => {
          if (timer !== null) clearTimeout(timer)
          reject(error)
        },
      }
      timer = setTimeout(() => {
        this.#waiting.delete(waiter)
        reject(refusalFrom(this.#operation, `no document arrived within ${Math.round(this.#budget / 1000)}s`))
      }, this.#budget)
      this.#waiting.add(waiter)
    })
  }

  stop(): Promise<void> {
    return this.#sidecar.stop().then(() => undefined)
  }
}

// ---------------------------------------------------------------------------
// The installation store.
// ---------------------------------------------------------------------------

/**
 * InstallationCandidate is one installation as the operator entered it: the
 * project name, the config path when it is not the ambient one, the binary when
 * they chose one, and the checkout when they picked a directory. It is the D13
 * tuple minus the binary path and version the source resolves itself.
 *
 * **`distro` is the WSL one, and it is what puts the candidate on that route**
 * (D2(a)): with it, `binaryPath` and `checkout` are Linux spellings *inside* the
 * distribution and the CLI is reached through `wsl.exe`; without it -- the
 * ordinary case, and every record this console wrote before Windows -- the
 * installation is a host installation and the fields are host paths.
 */
export interface InstallationCandidate {
  readonly project: string
  readonly configPath?: string | undefined
  readonly binaryPath?: string | undefined
  readonly checkout?: string | undefined
  readonly distro?: string | undefined
}

/** InstallationStore is the in-memory list the app holds for one run. */
export interface InstallationStore {
  list(): readonly InstallationCandidate[]
  /** add verifies the candidate with one allow-listed read and stores it, or
   * throws the CLI's own refusal and stores nothing. */
  add(candidate: InstallationCandidate): Promise<InstallationCandidate>
}

/**
 * InstallationPersistence is the store's durability seam (desktop-console plan
 * Task 3.4b; owner ruling C8, 2026-10-18).
 *
 * The store itself stays what it was -- a list, and the one check that matters,
 * that an installation is verified *before* it is stored -- and the file is
 * somebody else's shape: `src/main/installations.ts` owns `installations.json`,
 * its closed schema, its ids and its `active` field, and it is the module that
 * decides **when** a write happens (an add, a choose, a remove, and nothing
 * else). What this seam exists for is the plan's requirement that the
 * *verification* logic stay here, in one place: a caller that persists gets it
 * by handing in `load`/`save` over the same candidate tuple rather than by
 * writing a second store with its own copy of the check.
 *
 * Both halves are optional and both are total: a store with no `load` starts
 * empty (which is what every unit test wants), and a store with no `save` is the
 * in-memory list this function used to be. Neither is a path: this module never
 * learns where the file is, and rule 7's "the app never reads the operator's
 * config" is untouched by either.
 */
export interface InstallationPersistence {
  load(): readonly InstallationCandidate[]
  save(list: readonly InstallationCandidate[]): void
}

/**
 * createInstallationStore returns the store. It is in memory unless a caller
 * hands it a `persistence`, and the check it runs is the one that matters: an
 * installation is verified with one allow-listed read *before* it is stored, so
 * a refused candidate is never written.
 *
 * **This comment used to say the console writes nothing but the spawn log.**
 * That was true when it was written and it is not true now: rule 10 and section
 * 7.4 name `installations.json` as the second file the app writes, and the store
 * that writes it is `src/main/installations.ts` -- this function is the seam it
 * uses for the check, not a second implementation of it.
 */
export function createInstallationStore(deps: {
  readonly appEnv?: Readonly<Record<string, string | undefined>>
  readonly spawner?: ChildSpawner
  readonly spawnLog?: SpawnLogWriter
  readonly persistence?: InstallationPersistence
}): InstallationStore {
  const stored: InstallationCandidate[] = deps.persistence === undefined ? [] : [...deps.persistence.load()]
  const env = deps.appEnv ?? {}

  return {
    list: () => [...stored],
    async add(candidate: InstallationCandidate): Promise<InstallationCandidate> {
      if (candidate.project === '') throw new SourceRefusal('an installation needs a project name')
      assertSpawnSurface(SPAWN_COMMANDS)
      await verifyCandidate(candidate, deps)
      stored.push(candidate)
      // The write happens *after* the check and after the push, so a save that
      // throws leaves the in-memory list and the file disagreeing in the one
      // direction that is safe: the list has the installation, the file does
      // not, and the next add re-verifies.
      deps.persistence?.save([...stored])
      return candidate
    },
  }
}

/**
 * verifyCandidate runs the one allow-listed read that proves an installation is
 * usable: `doctor --json`, with the installation's `--project`, its `--config`
 * when it has one, and **the checkout as the child's working directory** (which
 * is also the `--dir` it is given). Nothing here opens `fugaro.yaml`: the CLI
 * reads it, and the CLI's refusal -- `this checkout belongs to project %s;
 * --project says %s` -- is the sentence the screen shows.
 */
export async function verifyCandidate(
  candidate: InstallationCandidate,
  deps: {
    readonly appEnv?: Readonly<Record<string, string | undefined>>
    readonly spawner?: ChildSpawner
    readonly spawnLog?: SpawnLogWriter
    readonly home?: string
    /** `wslPath` replaces the `wsl.exe` a WSL candidate's check runs, so a test
     * can point the route at the fake (T-A1, T-D1). */
    readonly wslPath?: string | undefined
  },
): Promise<void> {
  const env = deps.appEnv ?? {}
  // **A WSL installation is never verified from the host's checkout path.** When
  // the candidate names a distribution its `checkout` is a Linux directory
  // inside it (F15), which is not this process's to start a child in: the host
  // directory is the private one, and the CLI's own directory travels as the
  // wrapper's `--cd` (D2(a), D3(a)).
  const distro = candidate.distro ?? ''
  const directory =
    distro === '' ? candidate.checkout ?? privateWorkingDirectory() : privateWorkingDirectory()
  // A log this function opened is this function's to close; one it was handed
  // is the caller's. Without the `finally`, each installation added held one
  // descriptor until the process exited (review round 2 of PR 478).
  const log = deps.spawnLog ?? createSpawnLog(env)
  try {
    await verifyWith(candidate, deps, env, directory, log)
  } finally {
    if (log !== deps.spawnLog) log.close()
  }
}

/** verifyWith is `verifyCandidate`'s body, with the log already chosen.
 *
 * **It runs on the installation's own route** (T-D1, D2(a)): a candidate with a
 * `distro` is checked *inside* that distribution -- the resolution and the
 * `doctor --json` read both go through `wsl.exe`, exactly as the app's own reads
 * do (T-C5) -- and a candidate without one is checked on the host, unchanged.
 * The property the pairing check exists for is the CLI's own statement about the
 * checkout it was started in, so the read has to happen where the checkout is. */
async function verifyWith(
  candidate: InstallationCandidate,
  deps: { readonly spawner?: ChildSpawner; readonly home?: string; readonly wslPath?: string | undefined },
  env: Readonly<Record<string, string | undefined>>,
  directory: string,
  log: SpawnLogWriter,
): Promise<void> {
  const target: SpawnTarget = {
    project: candidate.project,
    ...(candidate.configPath === undefined ? {} : { configPath: candidate.configPath }),
  }
  const distro = candidate.distro ?? ''
  if (distro !== '') {
    const resolution = await resolveInstalledBinary({
      binaryPath: candidate.binaryPath ?? '',
      distro,
      appEnv: env,
      directory,
      target,
      ...(candidate.checkout === undefined ? {} : { wslDirectory: candidate.checkout }),
      ...(deps.wslPath === undefined ? {} : { wslPath: deps.wslPath }),
      ...(deps.spawner === undefined ? {} : { spawner: deps.spawner }),
      log,
    })
    if (!resolution.ok) throw new SourceRefusal(resolution.reason)
    const plan = planFor('environment.report', {}, {
      target,
      binaryPath: resolution.path,
      directory,
      appEnv: env,
      wsl: {
        distro,
        ...(candidate.checkout === undefined ? {} : { directory: candidate.checkout }),
        ...(deps.wslPath === undefined ? {} : { executable: deps.wslPath }),
      },
    })
    const result = await runToCompletion(plan, {
      log,
      ...(deps.spawner === undefined ? {} : { spawner: deps.spawner }),
    })
    if (result.code !== 0) {
      throw refusalFrom('doctor', cliSentence(result.stderr))
    }
    if (parseStdout(result.stdout).document === null) {
      throw refusalFrom('doctor', cliSentence(result.stderr) ?? 'doctor printed no JSON document')
    }
    return
  }
  const resolution = await resolveBinary({
    ...(candidate.binaryPath === undefined ? {} : { configuredPath: candidate.binaryPath }),
    appEnv: env,
    directory,
    target,
    ...(deps.spawner === undefined ? {} : { spawner: deps.spawner }),
    ...(deps.home === undefined ? {} : { home: deps.home }),
    log,
  })
  if (!resolution.ok) throw new SourceRefusal(resolution.reason)

  const plan = planFor('environment.report', {}, {
    target,
    binaryPath: resolution.path,
    directory,
    appEnv: env,
  })
  const result = await runToCompletion(plan, {
    log,
    ...(deps.spawner === undefined ? {} : { spawner: deps.spawner }),
  })
  if (result.code !== 0) {
    throw refusalFrom('doctor', cliSentence(result.stderr))
  }
  if (parseStdout(result.stdout).document === null) {
    throw refusalFrom('doctor', cliSentence(result.stderr) ?? 'doctor printed no JSON document')
  }
}
