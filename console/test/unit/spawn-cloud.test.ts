// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// Which spawn rows reach the fleet, and which do not (console-fixes-late-nov
// plan AL4; D3546, F29).
//
// F29 is the fact D3546 resolves to: **the console runs no enumeration of its
// own**. Every read is a CLI child from `src/main/spawn.ts`, and the only
// children that reach the fleet -- Cloud Run's `jobs/-` executions listing, the
// call AL4 bounded -- are `runs ls`, `watch` and `graph`. The allow-list tests
// (`spawn.test.ts`, `ipc.test.ts`) pin that the console spawns nothing outside
// those tables; this file pins the narrower fact they cannot: which of the rows
// that *are* on the surface read the fleet.
//
// The surface is the authority in all four directions below, the way
// `live-watch-fields.test.ts` reads a struct rather than a fixture:
//
//   1. **every command the surface can spawn is classified**, by `READS`. A row
//      for a command nobody classified fails, naming it -- so a screen cannot
//      grow a second listing quietly, which is the failure D3546 is about (F30
//      is the same gap on the Go side, and AL4's other two files close it).
//   2. **the listing class is exactly the three names.** `listing` is the class
//      of a command that reaches the executions listing; the check holds the
//      set to `FLEET_COMMANDS` and the operations on it to `FLEET_OPERATIONS`,
//      so neither a fourth command nor a second row for one of the three lands
//      without this file changing.
//   3. **the classification is read off the CLI, not asserted about it.** The
//      commands that make the wildcard listing are found by scanning
//      `internal/cli`'s own sources for the call, and each one's own file is
//      named by the constructor it defines -- so `runs ls` is the file with the
//      listing, and `watch` is the file that calls that file's own `loadRows`,
//      which is F29's "one long-lived child, `watch --json`".
//   4. **the two tables are read together.** `SPAWN_COMMANDS` fixes a command
//      path as words and `CONSOLE_OPERATIONS` fixes it as a command, and the
//      two are written by different tasks, so each row's own path is held to
//      the other table's.
//
// **`run` is classified, and not as `none`.** The launch's own max_parallel
// admission reads the backend once (`checkMaxParallel`, `internal/cli/run.go`)
// -- bounded, but a read of Cloud Run all the same. Calling it a listing would
// be false and leaving it out would make the table blind to the one other row
// that touches the backend, so it has the third class and an assertion of its
// own: it is the only admission row, and it lists nothing.
//
// **`graph` is the third name, and in this tree the Subscription Edition's.**
// It is `ee/register/graph.go`'s own command (CG3) -- the paid name this build
// stubs out, so nothing on the OSS listing path reads the fleet through it --
// and D3546 names it all the same. The check keeps it on the pinned list
// rather than special-casing it: the set is the plan's three, and the job here
// is that no fourth row joins them.

import { readdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

import { CONSOLE_OPERATIONS } from '../../src/main/ipc'
import { SPAWN_COMMANDS } from '../../src/main/spawn'

/** CLI_DIR is `internal/cli`, read from this file's own location (the console
 * tree sits one level inside the repository): one file per command family, and
 * the place the wildcard executions listing is made from. */
const CLI_DIR = fileURLToPath(new URL('../../../internal/cli', import.meta.url))

/** EE_REGISTER is `ee/register/graph.go`, the one place a tagged build's graph
 * command is registered (`ee/graph/cli`), read for the third name's own row. */
const EE_REGISTER = readFileSync(
  fileURLToPath(new URL('../../../ee/register/graph.go', import.meta.url)),
  'utf8',
)

/** FLEET_COMMANDS is D3546's own list: the commands the console's fleet reads
 * may be, and the only rows `listing` may name. `runs ls` is the listing
 * itself, `watch` the one long-lived child that makes the same read, and
 * `graph` the Subscription Edition's own command beside them (F29). */
const FLEET_COMMANDS: readonly string[] = Object.freeze(['graph', 'runs ls', 'watch'])

/** FLEET_OPERATIONS is every operation on the surface whose command is one of
 * the three: the two of `runs ls` (its whole-document row and its stream), the
 * live feed, and the graph's read and stream. A second row for a fleet command
 * -- a third `runs ls` mode, say -- lands here or fails. */
const FLEET_OPERATIONS: readonly string[] = Object.freeze([
  'graph.read',
  'graph.watch',
  'live.watch',
  'runs.list',
  'runs.stream',
])

/** The three classes a command's row can be in. `listing` makes the wildcard
 * executions listing AL4 measured; `admission` reads the backend once for a
 * question that is not a listing of runs; `none` reaches no compute backend at
 * all. */
type Reach = 'listing' | 'admission' | 'none'

/**
 * READS is the table: one row per command the surface can spawn, and what that
 * command reads. It is the whole of the classification -- a command the surface
 * grows and this table does not is a failure that names it -- and the `Reach`
 * column is the half D3546 is about.
 *
 * The reasons are the row's own reading path, short enough to keep beside it:
 * the fleet's three are the ones the CLI's own listing call sites belong to
 * (`internal/cli/runs.go`, `runs_live.go`, `watch.go` and the launch's
 * `run.go`), and every other row reads a document that is not the fleet's
 * executions -- the bucket's run records, the budget database, the published
 * policy, the coordinator's own state, or nothing but this machine.
 */
const READS: Readonly<Record<string, Reach>> = Object.freeze({
  'accounts ls': 'none',
  'budget kill': 'none',
  apply: 'none',
  'budget show': 'none',
  'config list': 'none',
  'coordinator roadmap move': 'none',
  diagnose: 'none',
  doctor: 'none',
  graph: 'listing',
  'image add': 'none',
  'image ls': 'none',
  logs: 'none',
  'managed status': 'none',
  'models add': 'none',
  'models ls': 'none',
  'orchestrator map': 'none',
  'plan status': 'none',
  'project policy show': 'none',
  'project repos ls': 'none',
  'project repos status': 'none',
  'recipes ls': 'none',
  report: 'none',
  run: 'admission',
  'runs ls': 'listing',
  'runs stats': 'none',
  'runs summary': 'none',
  seats: 'none',
  'secrets ls': 'none',
  settings: 'none',
  setup: 'none',
  'user ls': 'none',
  version: 'none',
  watch: 'listing',
})

/** reducedCommand is a row's own command path: its words up to the first flag.
 * Every row carries at least `--json`, so the flag is always there; a word that
 * begins with `-` is a flag of the surface and never a command word. */
function reducedCommand(words: readonly string[]): string {
  const flag = words.findIndex((word) => word.startsWith('-'))
  return words.slice(0, flag === -1 ? words.length : flag).join(' ')
}

/** spawnCommands is the command paths `SPAWN_COMMANDS` fixes, deduplicated and
 * sorted: one per command, however many rows drive it. */
function spawnCommands(): string[] {
  return [...new Set(SPAWN_COMMANDS.map((row) => reducedCommand(row.words)))].sort()
}

/** commandPathOf is the command path inside a `CONSOLE_OPERATIONS` row's own
 * `command`: the CLI command it drives *with* the flags it fixes, which the
 * table spells inline (`graph --watch`, `run --task-file -`). Reduced at the
 * first flag, it is the same path a spawn row's words fix. */
function commandPathOf(command: string): string {
  return reducedCommand(command.split(' '))
}

/** operationCommands is the command paths `CONSOLE_OPERATIONS` fixes, the
 * operations that spawn nothing left out (`command` is null for those). */
function operationCommands(): string[] {
  return [
    ...new Set(
      CONSOLE_OPERATIONS.flatMap((operation) =>
        operation.command === null ? [] : [commandPathOf(operation.command)],
      ),
    ),
  ].sort()
}

/** unclassifiedNames is every command of `commands` the table does not classify
 * -- the failure direction 1 is about, and the one the planted row below
 * drives. */
function unclassifiedNames(commands: readonly string[]): string[] {
  return commands.filter((command) => READS[command] === undefined)
}

/** commandsReaching is every command of `commands` whose row is in `reach`,
 * sorted. */
function commandsReaching(commands: readonly string[], reach: Reach): string[] {
  return commands.filter((command) => READS[command] === reach).sort()
}

/** cliSources is `internal/cli`'s own non-test sources, by file name. */
function cliSources(): ReadonlyMap<string, string> {
  const files = readdirSync(CLI_DIR).filter((name) => name.endsWith('.go') && !name.endsWith('_test.go'))
  return new Map(files.sort().map((name): [string, string] => [name, readFileSync(`${CLI_DIR}/${name}`, 'utf8')]))
}

/** listingFiles is every file of `internal/cli` that passes a
 * `backend.ListFilter` to a backend: the wildcard executions listing's own call
 * sites, which is where a new listing path would appear. */
function listingFiles(): string[] {
  return [...cliSources()]
    .filter(([, source]) => /backend\.ListFilter\{/.test(source))
    .map(([name]) => name)
    .sort()
}

describe('the spawn surface and the fleet', () => {
  it('is the same set of commands in the spawn table and the IPC table', () => {
    // The two tables are written by different tasks and import nothing from
    // each other, so this is the only place their command paths are read
    // together: a row in one and not the other is a child the door refuses.
    expect(spawnCommands()).toEqual(operationCommands())
  })

  it('fixes each row\'s command path the same way in both tables', () => {
    const operations = new Map(
      CONSOLE_OPERATIONS.map((operation): [string, string | null] => [operation.name, operation.command]),
    )
    for (const row of SPAWN_COMMANDS) {
      const command = operations.get(row.operation)
      if (command === undefined || command === null) {
        throw new Error(`${row.operation} is a spawn row and no operation of the IPC table that spawns`)
      }
      expect(
        reducedCommand(row.words),
        `${row.operation}'s words and its operation's command disagree`,
      ).toBe(commandPathOf(command))
    }
  })

  it('classifies every command the console can spawn', () => {
    const missing = unclassifiedNames(spawnCommands())
    expect(missing, `these commands read nothing this table has decided about: ${missing.join(', ')}`).toEqual([])
  })

  it('reads the fleet from runs ls, watch and graph and from nothing else', () => {
    const listing = commandsReaching(spawnCommands(), 'listing')
    expect(listing, 'the console\'s fleet reads are D3546\'s three and no others').toEqual([...FLEET_COMMANDS])
  })

  it('drives those three from exactly the fleet operations', () => {
    const onFleet = CONSOLE_OPERATIONS.filter(
      (operation) => operation.command !== null && FLEET_COMMANDS.includes(commandPathOf(operation.command)),
    ).map((operation) => operation.name)
    expect(onFleet.sort()).toEqual([...FLEET_OPERATIONS])
  })

  it('reads the compute backend once more, for the launch\'s own admission and no listing', () => {
    // `run.launch`'s child is the one other row that touches Cloud Run:
    // `checkMaxParallel` asks whether the fleet has room for the run about to
    // start. It is named rather than folded into `none`, because a table that
    // called it nothing would be a table that cannot tell the two apart.
    expect(commandsReaching(spawnCommands(), 'admission')).toEqual(['run'])
  })

  it('finds the listing in internal/cli only where the classification says it is', () => {
    // The five files that pass a `backend.ListFilter` to a backend: the window
    // listing (`runs.go`, reached by `runs ls` and by `watch`), the live set
    // (`runs_live.go`, the `--state running` arm), the launch's admission
    // (`run.go`), the identity queue's own read (`init_identity.go`, no spawn
    // row's) and the check for a cut launch (`orchestrator_sweep.go`): the
    // orchestrator's, and `run`'s when it meets a stale claim, which a console
    // launch's new run ID does not. A sixth file is a new listing path, and the
    // table above has to say which command it belongs to.
    expect(listingFiles()).toEqual(['init_identity.go', 'orchestrator_sweep.go', 'run.go', 'runs.go', 'runs_live.go'])
  })

  it('has runs ls, watch and run implemented by the files the table names', () => {
    const sources = cliSources()
    // Each command's own constructor, so the file-to-command half is the CLI's
    // claim rather than this test's.
    expect(sources.get('runs.go')).toContain('func newRunsCmd()')
    expect(sources.get('watch.go')).toContain('func newWatchCmd()')
    expect(sources.get('run.go')).toContain('func newRunCmd()')
    // And the shared listing F29 names: `watch` makes `runs ls`'s own read, and
    // lists nothing of its own.
    expect(sources.get('runs.go')).toContain('func loadRows(')
    expect(sources.get('watch.go')).toContain('loadRows(')
    expect(sources.get('watch.go')).not.toMatch(/backend\.ListFilter\{/)
    // The third name is the Subscription Edition's own command, registered in
    // one place: this build's `graph` is the stub, so nothing here reads the
    // fleet through it.
    expect(EE_REGISTER).toContain('"graph"')
  })

  it('names an unclassified command, so a new row cannot pass by being unknown', () => {
    // The check of the check: the mutation the plan's own red step asks for.
    // A surface that grew a `history --json` row is a command the table does
    // not know, and it is reported by name rather than passed over.
    expect(unclassifiedNames(['runs ls', 'history'])).toEqual(['history'])
    expect(commandsReaching(['runs ls', 'history'], 'listing')).toEqual(['runs ls'])
  })
})
