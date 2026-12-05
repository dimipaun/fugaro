// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// FugaroSource -- the whole data plane (desktop-console plan Task 1.3).
//
// Every screen in this console talks to one interface and to nothing else. It
// **yields `JSONDoc`-shaped snapshots and emits change events, and it knows
// nothing about how they were produced**: v1 produces them by spawning the
// installed `fugaro` (`src/source/cli.ts`, design D1's Option A), the tests
// produce them by replaying a recording (Task 1.4's `fixture.ts`), and the
// designed next step produces them by speaking HTTP to a loopback port (Option
// C). None of those three implementations is visible from here, and that is the
// point: **this one interface is why the auth decision (design section 3) is
// cheap to revisit**, and why a screen never learns whether a document came from
// a child process, a file or a socket.
//
// Two shapes leave a source, and there are no others:
//
//   - **`Snapshot`** -- a document, plus the console's own stamp: when it
//     arrived, which one it is in the series, which day it belongs to and
//     whether that day just changed. The document is `JSONDoc`: *the CLI's
//     document as it arrived*, undecoded. Decoding it into the console's typed
//     shapes is Task 2.0's `shared/schema.ts`, and this file deliberately does
//     not know a single field of it -- a field read here would be a field that
//     had to be kept in step with `console/docs/json-contract.md` by hand.
//   - **`TextSnapshot`** -- the two reads that are a sentence rather than a
//     document: `fugaro version` (one human line, section 6.7) and
//     `logs --url` (the one link, and the reason it is its own operation is that
//     the CLI refuses `--url` together with `--json`).
//
// Three things this interface deliberately does not have:
//
//   - **no path, no URL, no command in a snapshot.** A snapshot holds the CLI's
//     document and nothing the renderer could build a request from. The one link
//     is a *text* snapshot, and the surface that opens it validates it against
//     `ALLOWED_EXTERNAL_HOSTS` in the main process (`src/main/window.ts`) rather
//     than trusting it because it came from a `--url` read.
//   - **no mutation.** There is no `write`, no `run`, no `cancel`: the console is
//     read-only in v1 by decision (design section 2), and the way to make that
//     true is to give the screens no method that could do otherwise.
//   - **no credential, and no parameter that could hold one.** A source is
//     constructed with an installation the operator chose (D13) and never with a
//     token: the child authenticates as the operator does in a terminal, using
//     the operator's own home directory, which the console passes through the
//     environment and never reads (design section 3.1).
//
// The last section of the file is `handlersFor`, which is the join between this
// interface and Task 1.2's IPC allow-list: it answers the whole surface with one
// handler per operation, each one receiving *validated* arguments and returning
// something already rendered. A refusal is an exception whose message is the
// CLI's own sentence, because `registerConsoleHandlers` passes a thrown message
// through verbatim (design section 6.3: a refused read shows the CLI's sentence,
// not a generic apology).

import type { ConsoleHandlers, ValidatedArguments } from '../main/ipc'
import { NO_ACTIVE_INSTALLATION } from '../main/installations'
import type { InstallationArguments, InstallationOperationName } from '../main/installations'
import type { Notice, SettingsEditPhase } from '../main/spawn'
import { CONSOLE_CLI_UPGRADE_COMMAND, UNREADABLE_VERSION } from '../shared/version'

/**
 * JSONDoc is the CLI's document as it arrived: a JSON object, undecoded. It is
 * the type the whole console passes around, and the reason it is not a union of
 * the thirteen shapes is that a source is not allowed to decide which shape a
 * document is -- that is Task 2.0's job, in one place, against the contract.
 */
export type JSONDoc = Readonly<Record<string, unknown>>

/**
 * InstallationRef is the resolved installation the header draws: the absolute
 * path of the binary, the version it reported, the project name and where the
 * resolution found it. The header shows the first two (design section 3.4 rule
 * 4), and `source` is here so the environment view can say *how* the binary was
 * chosen -- a version and a path with no provenance is what makes "why is this
 * the wrong fugaro?" unanswerable.
 */
export interface InstallationRef {
  readonly binaryPath: string
  readonly version: string
  readonly project: string
  readonly source: 'configured' | 'well-known'
  /** `checkout` is the installation's directory when it has one, which is also
   * the child's working directory (rule 5). */
  readonly checkout?: string | undefined
}

/**
 * Snapshot is one document, with the console's own stamp. `notices` are the
 * stdout lines that were not JSON objects (Task 0.2's reader rule): the degraded
 * mode writes a plain sentence on the same stream as the documents, so a snapshot
 * carries them next to the document rather than pretending the stream was clean.
 */
export interface Snapshot {
  readonly document: JSONDoc
  /** the console's clock, RFC 3339 UTC -- never the child's. */
  readonly receivedAt: string
  /** counts the documents this feed has delivered, from 1. */
  readonly sequence: number
  /** the document's `day`, when it carries a string one. */
  readonly day: string | null
  /** true when the day differs from the previous document's: a UTC-midnight
   * rollover, which is a **gap** in the series rather than a zero. */
  readonly rolled: boolean
  readonly notices: readonly Notice[]
}

/** TextSnapshot is a read that answers with a sentence rather than a document. */
export interface TextSnapshot {
  readonly text: string
  readonly receivedAt: string
}

/**
 * SettingsEditSpawn is one phase of a settings edit as the source ran it: the
 * dry run's document (`--dry-run --json` prints `settingsWriteDoc`) or the
 * write's own sentence (`wrote <path> (backup at <path>)`, which is what the
 * CLI prints on success and the only thing it prints).
 *
 * `refusal` is the CLI's own sentence for a non-zero exit, verbatim and already
 * stripped of its `fugaro: ` prefix (`refusalFrom`), and it is a **returned
 * value rather than a thrown one** because a refused dry run is not a failed
 * read: the settings window shows that sentence and offers the operator a
 * re-read (D1112), and a refusal that arrived as an exception would have to be
 * caught and re-typed by the one caller to say so.
 */
export interface SettingsEditSpawn {
  readonly refusal: string | null
  /** the parsed document, or null when stdout held none (every successful
   * write: its answer is a sentence). */
  readonly document: JSONDoc | null
  /** the child's stdout, trimmed. It is the success sentence the screen draws
   * (`wrote %s (backup at %s)`) and nothing else. */
  readonly text: string
}

/**
 * RoadmapMoveOutcome is §6.24's answer to a write that reached the queue, as
 * this console reads it: what the record did with the request.
 *
 * **The four statuses are the contract's and the console reads no other.** The
 * document's version is checked first, because a document whose number this
 * build does not know is one whose fields mean something else -- the CLI refuses
 * such an answer itself (`fugaro update` is its advice), and a console that read
 * the fields anyway would be drawing a status out of a shape it does not hold.
 * A document that is not this shape at all is no document, and the call is
 * reported by the sentence it came with instead.
 *
 * `reason` is the record's own words for a `refused` or a `failed` request and
 * is absent for the two statuses that carry none, and `current` is the value the
 * record holds now beside a refusal that was a stale `expect` -- the one field
 * that says what to ask for next (GV3.1's compare-and-set). Both are **untrusted
 * text**: they were written by a server and read by a person, and a screen puts
 * them through `sanitizeText` like every other word off the wire.
 */
export interface RoadmapMoveOutcome {
  readonly status: 'applied' | 'refused' | 'failed' | 'pending'
  /** the request's id, which is the handle `coordinator roadmap request` reads
   * it back by: the value a screen names when it says the move is still queued. */
  readonly request: string
  readonly reason: string | null
  readonly current: string | null
}

/**
 * RoadmapMoveAnswer is one `roadmap.move` as the surface answered it: the
 * move's own preview, and -- when the caller confirmed it -- what the record
 * did with it.
 *
 * **`argv` is the whole of the answer's point.** It is the exact command line
 * the confirmed call will spawn, built by the same `argvFor` and the same
 * main-process facts the write itself uses, so a confirmation drawn from this
 * answer shows what is spawned rather than a summary of it. `task`, `from` and
 * `to` are the document's own words for the three things a reader has to
 * recognise -- and they are **not** the fields a screen puts on the wire: those
 * are keys, and these are what the record calls them.
 *
 * `from` and `to` are `null` for a move out of or into no release at all (the
 * record's `none`): a task the record places in no box has no release to name,
 * and a preview that spelled one anyway would be the forging this answer's shape
 * exists to prevent.
 *
 * The three names are the **document's** text, unsanitized: they are what the
 * display layer reads a title and a release name in (`sanitizeText`, the
 * `title` and `name` classes), exactly as it reads the same fields out of the
 * document, so the confirmation and the drawing cannot render one title two
 * ways.
 *
 * **The write's half is two fields and they are never both set.** `outcome` is
 * §6.24's document, which every write that reached the queue answers -- the
 * request was queued and the record's answer is a `status`, whatever the exit
 * code was -- and `sentence` is the CLI's own words for the one case where there
 * is no document at all: a call the door refused **before** it queued anything,
 * which is a refusal about a call rather than an answer about a request (a stale
 * `expect` read at the door, an argument its schema does not hold). A preview
 * answers neither, and a screen reads "nothing is set" as the preview it asked
 * for.
 */
export interface RoadmapMoveAnswer {
  readonly refusal: string | null
  /** the words the confirmed call spawns, as the move's preview answers them */
  readonly argv: readonly string[]
  /** the task the move is about: the node's document key, the `id` the record
   * holds for it (`<plan>/<task>`), and the record's own title for it. */
  readonly task: { readonly key: string; readonly id: string; readonly title: string }
  /** the release the task is in now, or null for a task in no box. */
  readonly from: { readonly key: string; readonly name: string } | null
  /** the release the move puts it in, or null for the unassign. */
  readonly to: { readonly key: string; readonly name: string } | null
  /** what the record did with the request, or null when no document came back
   * (a preview, and every call refused before it queued). */
  readonly outcome: RoadmapMoveOutcome | null
  /** the CLI's own sentence when there is no document to read, or null when
   * there is one. */
  readonly sentence: string | null
}

/** FeedEndReason says why a live feed stopped. */
export type FeedEndReason =
  /** the console stopped it */
  | 'stopped'
  /** the CLI refused: exit 1 and the operator's sentence (section 10.5) */
  | 'refused'
  /** the child could not be started at all */
  | 'unstartable'

/** FeedEnd is the last event a feed emits, and the one a screen draws as the
 * reason the number stopped moving. */
export interface FeedEnd {
  readonly reason: FeedEndReason
  /** the CLI's own sentence, verbatim, when it printed one. */
  readonly sentence: string | null
  readonly snapshots: number
}

/** Listener is what `on...` returns: the way to stop listening. */
export type Unsubscribe = () => void

/**
 * LiveFeed is the streaming read. Its four members are the four things a screen
 * needs and nothing more: the snapshot it already has, the two ways to be told
 * about a new one, and the way to stop.
 *
 * `current()` is what makes a feed usable as a request/response operation: the
 * IPC surface has no server-pushed channel (Task 1.2 is `invoke` only), so
 * `live.watch` answers with the frame the console has, and a later task that
 * adds a pushed channel reuses these listeners rather than a second reader.
 */
export interface LiveFeed {
  readonly latest: Snapshot | null
  onChange(listener: (snapshot: Snapshot) => void): Unsubscribe
  onNotice(listener: (notice: Notice) => void): Unsubscribe
  onEnded(listener: (end: FeedEnd) => void): Unsubscribe
  current(): Promise<Snapshot>
  stop(): Promise<void>
}

/**
 * FugaroSource is the interface every screen talks to. The fourteen reads are the
 * CLI documents of design section 2.1 that the dashboard draws
 * (`docs/json-contract.md` section 2), one method each, named after the thing on
 * screen rather than after the CLI verb -- so a screen that says `listRuns` does
 * not change when the verb behind it does. (Section 2.1's picker row,
 * `fugaro config list --json`, is the picker window's read and reaches no screen
 * through this interface.)
 *
 * The arguments are the *validated* arguments of Task 1.2's schema, not a
 * renderer payload: a source is downstream of the validation, and an
 * implementation is entitled to assume that a value it is handed is one the
 * schema allows.
 */
export interface FugaroSource {
  /** `installation` is the resolved header: path, version, project, provenance. */
  readonly installation: InstallationRef
  version(): Promise<TextSnapshot>
  /**
   * subscribeLive starts the streaming read, and **a call with the same
   * arguments while a feed for them is live returns that same feed** rather
   * than a second one. The contract is here, on the interface, because it is
   * not an optimisation: Task 1.2's surface is `invoke`-only, so a screen
   * reaches `live.watch` once per poll, and an implementation that started a
   * stream per call would leave one child process per poll -- each of them
   * running `fugaro watch` against the operator's project. A feed that has
   * ended is not live: the next call is entitled to start a fresh one, which is
   * how a screen retries after a refusal.
   *
   * `close()` stops every feed this source started, live or not.
   */
  subscribeLive(args: ValidatedArguments): LiveFeed
  /**
   * subscribeGraph is the graph's own streaming read (`graph --watch --json`,
   * the graph plan's CG9b; contract §6.22 and §10), and it is
   * `subscribeLive`'s contract word for word: a call with the same arguments
   * while a feed for them is live returns that same feed rather than a second
   * one, and a feed that has ended is not live, so the next call starts a fresh
   * child.
   *
   * Two things are its own, and both are about the document rather than about
   * the transport. **The stream is a document at a time, and this side keeps the
   * latest one per `stream_id`**: a frame whose `seq` is lower than the last one
   * seen for the same `stream_id` is not an answer, and a new `stream_id` is a
   * new snapshot whatever numbers the two carry (H4 -- the identity is drawn
   * once per child, so a restarted child's `seq` starts again at one). And **its
   * child is long-lived**: a subscription here is counted with the live feeds
   * against `MAX_LIVE_FEEDS`, and a screen that has stopped looking at the graph
   * stops it with `stopGraphWatch` rather than leaving it to the ceiling (H6).
   *
   * The scope is the same closed value the read above takes, and the same
   * admission rule applies: a scope no previous answer of this installation
   * listed is refused before any child runs (`NO_GRAPH_SCOPE`, F21).
   */
  subscribeGraph(args: ValidatedArguments): LiveFeed
  /**
   * stopGraphWatch stops the graph feed these arguments name and forgets it, so
   * the next `subscribeGraph` for the same arguments starts a fresh child rather
   * than handing back a stopped one. It is what a screen reaches when the graph
   * leaves the screen (H6): the child is sent `SIGTERM` and then `SIGKILL`, the
   * shutdown every other long-lived child of this console gets.
   *
   * It is idempotent and never a refusal: stopping a feed that is not there --
   * the same arguments twice, or a feed the ceiling already evicted -- is the
   * state the caller wanted.
   */
  stopGraphWatch(args: ValidatedArguments): Promise<void>
  showBudget(args: ValidatedArguments): Promise<Snapshot>
  runReport(args: ValidatedArguments): Promise<Snapshot>
  listRuns(args: ValidatedArguments): Promise<Snapshot>
  /**
   * statsRuns is the by-person aggregate (`runs stats --json`, console L5b):
   * the Spend screen's by-person view. Its rows are the ones the *CLI* decided
   * the caller may see -- an operator's every user, a plain launcher's own row
   * alone -- because the operation's schema has no `--all-users` to send
   * (`src/main/ipc.ts`), and the screen draws nothing but the totals when the
   * document does not say who the caller is.
   */
  statsRuns(args: ValidatedArguments): Promise<Snapshot>
  /**
   * summaryRuns is the jobs-free totals read (`runs summary --json`, console
   * 0.119.0, B4's console half): the window's runs counted by repository and by
   * state, and what they spent. It is the one read here whose document is
   * answered **from the budget database's day counters and the spend history's
   * daily documents alone** -- no run object is read and no bucket is listed --
   * which is why a screen can paint its totals first and why the operation's
   * schema admits only the console's own closed set of windows
   * (`src/main/ipc.ts`). Its two money figures are separate facts and are never
   * summed (`src/shared/schema.ts`'s `RunsSummaryFigures`).
   */
  summaryRuns(args: ValidatedArguments): Promise<Snapshot>
  /**
   * planStatus is the plan graph joined to the runs working on it
   * (`plan status --json`, GV2.1). It is the one read whose *directory* is part
   * of the question: the CLI resolves `docs/` from the process's working
   * directory, so the document answers about the installation's own checkout and
   * about nothing else. That directory is never an argument here -- a renderer
   * has no way to name one (`src/main/ipc.ts`), and an implementation must not
   * invent one -- which is why an installation with no checkout is refused
   * rather than read from wherever the console happens to be running.
   */
  planStatus(args: ValidatedArguments): Promise<Snapshot>
  /**
   * graphRead is the dependency graph as one versioned document (`graph
   * --json`, the graph plan's CG9a, contract §6.22): the scopes that answered,
   * the nodes and edges they hold, and the read's own warnings.
   *
   * It is the one read here whose argument is a **scope**, and the one whose
   * answer is what decides whether that argument may be used again: the CLI's
   * `--source` is closed (`all`, `coordinator`, `orchestrator:<id>`,
   * `local:<id>`) and this source holds a value to the *further* rule that a
   * previous read of the same installation listed it -- an id a renderer made up
   * is refused before any child runs, whatever it looks like (`NO_GRAPH_SCOPE`
   * below, finding F21).
   *
   * **It needs no checkout**, which is the other half of why it exists: every
   * scope the CLI has a reader for today is the project's own stored view, read
   * through the caller's credential, so an installation with no checkout is
   * answered rather than refused (unlike `planStatus` above). A scope that is
   * down is a `sources[]` row with its own state and reason (contract §6.22,
   * H3); a *refused* scope is an error with no document at all -- and that
   * distinction is what a screen draws its empty state from.
   */
  graphRead(args: ValidatedArguments): Promise<Snapshot>
  /**
   * roadmapMove puts one task of the roadmap record into a release box or takes
   * it out of one (`coordinator roadmap move`, the dependency-graph plan's
   * GV3.2).
   *
   * **It is the console's third write, and the one whose whole command line the
   * main process spells.** The caller names two **keys and nothing else**: the
   * document key of the task (`nodes[].key`, what the drawing carries on the
   * row) and the record's key for the release box it was dropped on -- or the
   * empty string for the unassign. Both are checked against the last document
   * this console read, which the implementation holds (`CliSource.#roadmap`),
   * and the three words the CLI reads come from that same document: the task
   * word is the node's own `id`, `--to` is the box's key or the CLI's `none`,
   * and `--expect` is the release the document recorded for the node -- the
   * compare-and-set that makes a move safe against somebody else's (GV3.1). A
   * key no answer listed is refused with this source's own sentence, before any
   * child of the move exists, exactly as `graphRead`'s scope is.
   *
   * **`confirmed` decides whether anything is written.** Without it the answer
   * is the move's preview: the exact command line the write would spawn, the
   * task, and the release it is leaving and the one it is going to -- and no
   * child. With it the child runs, and only if the argv this call builds is the
   * argv the preview this console drew answered (`ROADMAP_MOVE_MOVED`
   * otherwise, and no child): what the operator read is what is spawned, which
   * is the property rule 11 gives the launch's window and this operation keeps
   * without one.
   *
   * It throws only what a read throws -- no installation, or a pair of keys the
   * last document does not carry (`SourceRefusal`). A child that exits non-zero
   * is answered, not thrown: the write asks for `--json` (contract §6.25), so a
   * request that reached the queue answers §6.24's document whatever its exit
   * code -- a `refused` record is exit 1 and a `failed` installation exit 2, and
   * both carry the reason a screen shows beside the task that did not move --
   * and the CLI's own sentence is the answer for the one case with no document
   * at all, a call the door refused before it queued anything.
   */
  roadmapMove(args: ValidatedArguments): Promise<RoadmapMoveAnswer>
  /** orchestratorMap is the project's active orchestrators, the connections
   * between them and the coordinator's own heartbeat (`orchestrator map --json`,
   * the console-fixes plan's CG7a; C-ORCH's document,
   * `internal/orchestrator/mapdoc.go`; `console/docs/json-contract.md` §6.26).
   * It has **no argument at all**: the whole argv is the spawn row's own words,
   * so an implementation must add no word of its own and a caller influences
   * nothing -- the document is one project's, so there is no scope to narrow.
   * It is the caller's own database read (the orchestrator nodes, their leases,
   * the claims and the heartbeat, `roles/firebasedatabase.viewer`), so it needs
   * no host credential and no published credentials service.
   *
   * **It is behind `ORCHESTRATOR_MAP_CLI_FLOOR`** (`src/shared/version.ts`): a
   * CLI below it has no such command, and the Coordinator tab names the version
   * it needs rather than calling this method at all. An implementation must not
   * spawn the row for a version below the floor -- the child would fail as an
   * unknown command and the tab would draw a refusal about a version it could
   * have named. */
  orchestratorMap(args: ValidatedArguments): Promise<Snapshot>
  /** managedStatus is one managed project's two marks, whether they agree, and
   * the newest audit record's bounded subset (`managed status --json`, the
   * managed screens' plan's CM4, D1472 to D1477; `console/docs/json-contract.md`
   * §6.21). It has **no argument at all**: the whole argv is the spawn row's own
   * words, so a caller influences nothing about it -- not the project, not the
   * generation, not the record. The document is closed, and the audit subset is
   * the command's own bound: **`argv` is never in it** (D1476), which is why no
   * screen can widen the disclosure by asking differently. The read is the
   * caller's own database node and the installation's two marks, like
   * `orchestratorMap` above and for the same reason: no host credential is
   * involved, so it needs no published credentials service. */
  managedStatus(args: ValidatedArguments): Promise<Snapshot>
  /** policyShow is the published policy node a project's runs read, and nothing
   * else (`project policy show --json`, the same plan's CM4, D1480 and D1481).
   * It has **no argument at all** -- no positional word and no
   * `--gcp-project`/`--region`, since the two project flags are main-process
   * state (rule 3). It is this command rather than `project show --json` because
   * the latter also carries the **installation's** caps, which belong to the
   * Spend screen (F18, D1481); what this document carries is the project's own
   * `budget` block, which is the project's policy and not a spend figure -- and
   * a ceiling all the same, which is why the reduced mode withholds the read
   * (`REDUCED_VIEW_OPERATIONS`'s `caps`, `src/main/ipc.ts`). The
   * read is the project's own database node and writes neither it nor the state
   * file. Its document has no section of the contract -- the neighbouring reads'
   * are `managed status`'s (§6.21, this plan's CM2) and the graph's (§6.22, the
   * graph plan's CG9a) -- so a screen that draws this node takes its fields from
   * the command's own `{project, policy}` shape and from nothing else. */
  policyShow(args: ValidatedArguments): Promise<Snapshot>
  /** listRepos reads `project repos ls --json`: the project's repositories as
   * data -- the published allow-list with each entry's source, this machine's
   * own copies, and the repositories this project has run, read from the two
   * durable places (the repos-management plan's RE5, D2413). It takes **no
   * argument at all** -- no positional word and no `--gcp-project`/`--region`,
   * since the two project flags are main-process state (rule 3). It is the
   * group's read half and the whole of what this console may ask of `project
   * repos`: `add` and `rm` are on `src/main/ipc.ts`'s never table, so no code
   * in this tree can build a word of either. The read writes nothing -- the
   * CLI's own comment says so of every path, `--json` included -- and it lists
   * the allow-list node, this machine's own config and the history with the
   * caller's credential, so it asks no credentials service for one. */
  listRepos(args: ValidatedArguments): Promise<Snapshot>
  /** reposStatus reads `project repos status --json`: the doctor for a
   * repository's enrolment, one row per fact that decides whether a run of it
   * can start, each failing row naming the one command that puts it right (the
   * same plan, D2413). It takes no argument either: the command's optional
   * positional repository is deliberately not one, so the answer covers every
   * repository the project knows and no caller can aim the read at one. It
   * writes nothing on any path and reads a credential's **presence**, never its
   * value -- the credential row carries a container's name, whether it holds an
   * enabled version and that version's age -- so nothing in its document is a
   * secret. */
  reposStatus(args: ValidatedArguments): Promise<Snapshot>
  diagnoseRun(args: ValidatedArguments): Promise<Snapshot>
  readRunLogs(args: ValidatedArguments): Promise<Snapshot>
  runLogLink(args: ValidatedArguments): Promise<TextSnapshot>
  listSecrets(args: ValidatedArguments): Promise<Snapshot>
  listAccounts(args: ValidatedArguments): Promise<Snapshot>
  /**
   * listModels is the Project tab's read-only models panel (`models ls --json`,
   * console 0.119.0, the owner's ruling of 2026-11-02;
   * `console/docs/json-contract.md` §6.18): the selected project's routes, the
   * models a run can name today and each recorded repository's pins.
   *
   * It takes **no argument at all** -- the command is cobra's `NoArgs` and the
   * operation declares no key -- so an implementation adds no word of its own to
   * the argv, which is the spawn row's own words plus the installation's
   * `--project`. Its child is **offline**: the CLI's own comment says the read
   * reaches no bucket, no database and no host, so no credential of the host's is
   * minted and nothing is spent. The prices its document carries are the price
   * catalog's own per-million-token figures and not what this project spent,
   * which is why the operation is not withheld in the reduced mode
   * (`src/main/ipc.ts`).
   */
  listModels(args: ValidatedArguments): Promise<Snapshot>
  /**
   * readSeats is the Project tab's advisory seat estimate (`seats --json`,
   * subscriptions plan S4.2, D439 and D433): one row per identity the estimate
   * counts, one per identity it lists and cannot count, the window the
   * requesters were read over and how many runs of it could not be read.
   *
   * It takes **no argument at all** -- the command is cobra's `NoArgs` and the
   * operation declares no key -- so an implementation adds no word of its own to
   * the argv, which is the spawn row's own two words plus the installation's
   * `--project`. The window is the ruling's own 90 days and no flag moves it, so
   * two consoles on one installation read the same estimate.
   *
   * **It is core data and nothing else**: the child reads this machine's own
   * launcher and operator lists and the requesters of the last 90 days of runs,
   * so it stores nothing, sends nothing and consults no key, licence or server.
   * The document is a count of people, and it is **advisory**: nothing in the
   * console is refused or gated by it.
   */
  readSeats(args: ValidatedArguments): Promise<Snapshot>
  /**
   * listMembers is the Members view's read (`user ls --json`, the
   * roles-and-scopes plan's RS7, roles.md D691(b)): the installation's grants as
   * the CLI prints them -- each stored person with the role and the canonical
   * scope they hold at, the repositories a pattern matches among those this
   * machine knows, the group:, domain: and serviceAccount: members this
   * machine's own config still carries as legacy, and, when a repository is
   * named, the role each person holds in it.
   *
   * Its **one argument is the repository, and it is optional**: the command has
   * a state of its own without it (the stored pairs and a pattern's matches
   * here), so an implementation that is given none adds no word to the argv,
   * which is the spawn row's own three words plus the installation's
   * `--project`. The value is a repository and never a pattern; a pattern is
   * what a grant's scope holds, and it arrives in the document.
   *
   * **It is read-only in the strongest sense this interface can state**, and the
   * group it belongs to is why that is worth a sentence: `fugaro user`'s other
   * five words -- `grant`, `revoke`, `add`, `rm` and `offboard` -- each change
   * who may do what, and none of them is reachable from this surface. What comes back is
   * somebody else's text carried as data: no word of it is a credential and no
   * screen interprets it, because the role model itself is the CLI's.
   */
  listMembers(args: ValidatedArguments): Promise<Snapshot>
  /**
   * readPendingSteps is the pending-steps read (`fugaro apply --status --json`,
   * the composite-commands plan's AP8, D1569): the follow-up steps a management
   * command saved for a later `fugaro apply`, the change that asked for each of
   * them, and whether a record is on disk and still stamped against this
   * machine's config.
   *
   * It takes **no argument at all** -- the command is cobra's `NoArgs` and the
   * operation declares no key -- so an implementation adds no word of its own to
   * the argv, which is the spawn row's own three words plus the installation's
   * `--project`. **`--status` is a word of that row's command path and not a
   * flag a caller controls**: the bare `fugaro apply` is the chain that runs the
   * steps, and this is the arm that runs none of them.
   *
   * **Nothing it reads is a cloud object**: the child reads this machine's
   * project config and the pending record beside it, so the read writes nothing
   * and reaches no bucket, database or host. What comes back is the project's
   * own text carried as data -- a step's name, the kind of change and the key or
   * repository it was about -- and no screen reads a word of it as a flag.
   */
  readPendingSteps(args: ValidatedArguments): Promise<Snapshot>
  /**
   * readSettings is the Project tab's settings section (`settings --json`, the
   * settings-edit plan's C1; `console/docs/json-contract.md` §6.19): the
   * project's settings, each with the value a run gets, the layer that decided
   * it, its built-in default, its state and the three writability facts
   * (`writable`, `owner`, `target_layer`) the row set draws its pencils from.
   *
   * It takes **no argument at all** -- the operation declares no key -- so an
   * implementation adds no word of its own to the argv, which is the spawn row's
   * own two words plus the installation's `--project`. `--offline` is not among
   * them: the read records the layers it could not reach as `state: unread: …`,
   * which is the answer the screen draws.
   *
   * The method is **named for what it reads rather than for the operation it
   * drives** -- `settings` is also the group's write (`settings set`), and a
   * name that did not say which half would be the one a reader mistook. Nothing
   * it answers is a credential: a `sensitive: true` row carries no value member
   * at all and the screen drops the row whole (D1111).
   */
  readSettings(args: ValidatedArguments): Promise<Snapshot>
  /**
   * settingsEditArgv is the **exact command line** one phase of a settings edit
   * spawns -- the dry run's or the write's -- and it exists so that what the
   * confirmation window shows is what is spawned (rule 11's property, rule 12's
   * copy of it). It is the source's own plan for `settings.edit` and not a
   * second spelling: `settingsEdit` below builds its child from the same
   * `planFor` call, with the same phase and the same layer.
   *
   * The argv is a pure function of the three arguments and carries **no**
   * renderer-supplied flag: the phase (`--dry-run --json` for the
   * classification, and the write's one word `--no-apply` when the child's own
   * CLI registers it -- `NO_APPLY_CLI_FLOOR`, unset today, so the write carries
   * no phase word at all until a release does) and the layer (`--layer <L>`)
   * are main-process facts (`argvFor`'s own `settingsEdit`), and the value is
   * the operator's one element behind the `--` terminator.
   *
   * It is **asynchronous** for the reason every other method here is: the
   * binding's source is resolved (and its binary probed) on the first call, so
   * a console with no installation refuses here rather than building a plan
   * over nothing.
   */
  settingsEditArgv(args: ValidatedArguments, phase: SettingsEditPhase, layer: string): Promise<readonly string[]>
  /**
   * settingsEdit runs one phase: the dry run (which writes nothing, D1106) or
   * the write (whose one word is `--no-apply`, D1107 and D1572, passed only
   * above `NO_APPLY_CLI_FLOOR`). It answers the
   * dry run's document or the write's sentence, or the CLI's own refusal
   * sentence -- see `SettingsEditSpawn`.
   *
   * `shown` is the argv the confirmation window drew for that phase, and a plan
   * whose argv differs from it is **refused rather than spawned**: an operator
   * who read one command line must not be the cause of another, and the
   * installation a plan was built over can move while a window is open (an
   * installation re-chosen or removed closes the window, D1115, and this is the
   * same rule seen from the write's side, where there is no window left to
   * close). The refusal is `SETTINGS_EDIT_MOVED` below.
   *
   * It is **not** reached by a renderer directly: the surface's `settings.edit`
   * is answered by `createSettingsEdit`, which calls this from a pencil press --
   * after its own read of the project's settings named the layer, and after the
   * operator confirmed the change in the window.
   */
  settingsEdit(
    args: ValidatedArguments,
    phase: SettingsEditPhase,
    layer: string,
    shown: readonly string[],
  ): Promise<SettingsEditSpawn>
  environmentReport(args: ValidatedArguments): Promise<Snapshot>
  /** close stops every feed and every child this source started. */
  close(): Promise<void>
}

/**
 * SourceRefusal is how a source says no, and its whole design is its message:
 * **the CLI's own sentence, verbatim**. The CLI is the only thing in the system
 * that knows why a read failed -- a wrong project, an expired token, no checkout
 * -- and design section 6.3 says the screen shows that sentence rather than a
 * generic apology this console would have invented. Task 1.2's
 * `registerConsoleHandlers` passes a thrown message through untouched, so the
 * sentence a source throws here is the sentence on screen.
 */
export class SourceRefusal extends Error {
  /** `sentence` is the raw text, before any trimming the message does. */
  readonly sentence: string

  constructor(sentence: string) {
    super(sentence)
    this.name = 'SourceRefusal'
    this.sentence = sentence
  }
}

/**
 * refusalFrom turns a child's stderr into a `SourceRefusal`. The CLI prints
 * `fugaro: <sentence>` (`cmd/fugaro/main.go`), and the prefix is dropped so the
 * screen shows the sentence itself; a child that said nothing produces a message
 * that names the read, because "the operation failed" is what a console says when
 * it has nothing to say and the operator is owed better than that.
 */
export function refusalFrom(operation: string, sentence: string | null): SourceRefusal {
  const text = sentence === null || sentence.trim() === '' ? `${operation} failed` : sentence.trim()
  return new SourceRefusal(text)
}

/**
 * InstallationSurface is the rail's half of the surface, and it is one method:
 * `picker.ts`'s own dispatcher (`answerFor`), reached from the dashboard's
 * document instead of from the picker window's (owner's design ruling of
 * 2026-10-25).
 *
 * It answers in the picker's own reply shape -- `{ ok: true, data }` or
 * `{ ok: false, reason }` -- rather than the dashboard's, because it is the
 * same dispatcher the picker's channels call: a second shape here would be a
 * second implementation of every one of these six operations. `handlersFor`
 * below is where the two shapes meet, in one place.
 */
export interface InstallationSurface {
  answer(name: InstallationOperationName, args: InstallationArguments): Promise<unknown>
  /** open is the rail's `+` door: the window that adds an installation by
   * checkout path. It is the picker module's own `open`, which focuses the
   * window when it is already there rather than opening a second one. */
  open(): Promise<void>
}

/**
 * NO_INSTALLATION_SURFACE is what the rail's operations answer in a console
 * built without one (a unit test's, a `refused` console's). It is a state and
 * not a guess, the same way `NO_ACTIVE_INSTALLATION` is: nothing is wrong with
 * the machine, this process simply has no store behind the operation.
 */
export const NO_INSTALLATION_SURFACE = 'this console has no installation store'

/**
 * NO_PLAN_CHECKOUT is what `plan.status` answers for an installation that
 * records no checkout. The read is *about* a directory -- the CLI resolves
 * `docs/` from its working directory -- so with no checkout there is no
 * question to ask, and the console says which fact is missing instead of
 * running the child somewhere arbitrary. It is the console's own sentence
 * because the CLI is never asked: this is a state of the installation store,
 * not a refusal from a command.
 */
export const NO_PLAN_CHECKOUT = 'this installation records no checkout, and the plan read is about its docs/ directory'

/**
 * SETTINGS_EDIT_MOVED is what a settings write answers when the argv its plan
 * builds is not the argv the confirmation window drew. The operator confirmed
 * one command line, and the only thing that can make the two differ is the
 * installation between them -- another project chosen, the checkout or the
 * config path changed, the record removed -- so the write is refused and the
 * settings are re-read rather than written somewhere the window did not name.
 *
 * It is the console's own sentence, like `NO_PLAN_CHECKOUT`'s: no child ran, so
 * there is no CLI refusal to show.
 */
export const SETTINGS_EDIT_MOVED =
  'the installation changed since this edit was read: nothing was written; open the settings again'

/**
 * ROADMAP_MOVE_MOVED is what a confirmed move answers when the argv its plan
 * builds is not the argv the preview drew. It is `SETTINGS_EDIT_MOVED`'s rule on
 * the record's own terms, and it differs in what can move: the graph document
 * this installation last read is what the three words of a move come from, so a
 * task somebody else moved between the preview and the confirmation -- or a
 * re-read that dropped the node, or a project or a checkout changed under the
 * console -- is refused here rather than written under a command line the
 * operator never read.
 *
 * It is the console's own sentence, like the two above: no child ran, so there
 * is no CLI refusal to show.
 */
export const ROADMAP_MOVE_MOVED =
  'the move is not the one the console showed: nothing was written; read the graph again and drop the task once more'

/**
 * NO_ROADMAP_READ is what a move answers for an installation whose graph has not
 * been read: the move's arguments are **keys of a document**, so with no
 * document there is nothing to check them against and nothing to spell the three
 * words from. It is a state and not a guess -- the console says which fact is
 * missing rather than spawning a write built out of whatever it happens to hold,
 * which is `NO_PLAN_CHECKOUT`'s rule one read over.
 */
export const NO_ROADMAP_READ =
  'the graph has not been read for this installation yet: read it before moving a task'

/**
 * NO_ROADMAP_NODE is what a move answers for a task no answer of this
 * installation listed. The node key a renderer sends is a value from a document
 * -- not a grammar this process can check an identity with (`local:o1:t-042`
 * carries two colons, contract §6.22) -- so the membership rule is the whole of
 * the check, and it is `NO_GRAPH_SCOPE`'s rule on the record's own terms: the
 * move is refused before a binary is probed and before a child exists.
 */
export const NO_ROADMAP_NODE =
  'this task is not one the last graph read listed: read the graph again and drop a task it shows'

/**
 * NO_ROADMAP_RELEASE is what a move answers for a release box no answer of this
 * installation listed, on `NO_ROADMAP_NODE`'s terms. It is the *destination*'s
 * check rather than the record's: the record refuses a release its own state
 * calls finished, and that refusal is the CLI's sentence to show -- what this
 * one refuses is a key the document the operator is looking at never carried.
 */
export const NO_ROADMAP_RELEASE =
  'this release is not one the last graph read listed: read the graph again and drop the task in a box it shows'

/**
 * GRAPH_SCOPE_ALL is the graph read's default scope and its only **selector**:
 * the CLI's `--source` defaults to it, and it is the read a Graph screen opens
 * on. It is deliberately not a member of a document's `sources[]` -- there is no
 * source called `all`, only the set of them (contract §6.22) -- which is why the
 * membership rule below admits it beside the ids a read listed rather than
 * requiring it to appear.
 */
export const GRAPH_SCOPE_ALL = 'all'

/**
 * NO_GRAPH_SCOPE is what `graph.read` answers for a scope no read of this
 * installation has listed. The CLI's `--source` is closed, and `src/main/ipc.ts`
 * already refuses anything outside that closed set; this is the *further* rule
 * the source holds, and the reason it is here rather than there: the values the
 * CLI accepts include `orchestrator:<id>` and `local:<id>` for **any** id of the
 * right shape, so a renderer could name one that exists nowhere -- and a path, a
 * provider call or a graph built from a made-up scope is a question this console
 * must not ask on a screen's word (F21). So the ids a `graph.read` may be asked
 * for are the ones its own previous answer's `sources[]` carried: the read
 * teaches the surface the scopes that exist, and nothing else is ever spawned.
 *
 * `all` is the one value that is not a source of that array: it is the selector
 * rather than a source, and the command's own default, so it is admitted beside
 * them. (A screen opens on the plan scope, not on `all`: the Graph reaches this
 * read when that scope refuses for want of a checkout.)
 * The refusal is the console's own sentence, like `NO_PLAN_CHECKOUT`'s: no child
 * ran, so there is no CLI sentence to show.
 */
export const NO_GRAPH_SCOPE =
  'this scope is not one the last graph read listed: re-read the graph and pick a scope it shows'

/**
 * NO_NAMED_SCOPE is what `graph.read` and `graph.watch` answer for a **named
 * orchestrator** scope (`orchestrator:<project>~<name>`, C-ORCH's id rule, F40)
 * on an installation whose CLI predates the release that reads one
 * (`ORCHESTRATOR_MAP_CLI_FLOOR`, `src/shared/version.ts`). The grammar in
 * `src/main/ipc.ts` admits the spelling -- one rule, the CLI's own -- and this is
 * the **floor** on it: the named scope and `orchestrator map --json` are one
 * release's, so a console that spawned a named scope at an older CLI would be a
 * child spawned to fail on a scope the command cannot parse. The refusal is
 * thrown before `resolve`, so no binary is probed and no child exists.
 *
 * It is a sentence of its own rather than `NO_GRAPH_SCOPE`: the two are
 * different states, and the fix is different too -- that one says to re-read the
 * graph, this one that the installation's CLI is too old to have a named scope
 * at all.
 */
export const NO_NAMED_SCOPE =
  'this installation’s CLI cannot read a named orchestrator: the orchestrator map needs a newer fugaro'

/**
 * ORCHESTRATOR_MAP_FLOOR_WORD, ORCHESTRATOR_MAP_FLOOR_UNSET,
 * ORCHESTRATOR_MAP_FLOOR_AND_WORD and ORCHESTRATOR_MAP_FLOOR_FIX_WORD are the
 * sentence `orchestratorMapFloorRefusal` composes. They are the console's own
 * words, and the sentence names the three facts a person needs to act: the
 * version in hand, the version the read needs, and the one command that gets
 * it (D3538).
 *
 * `ORCHESTRATOR_MAP_FLOOR_UNSET` is what the needed-version cell says while
 * `ORCHESTRATOR_MAP_CLI_FLOOR` is `null`: an unreleased command has no version
 * to name, so the sentence says what the read needs instead of printing an empty
 * cell the way `ORCHESTRATOR_MAP_CLI_FLOOR ?? ''` did (F19).
 */
export const ORCHESTRATOR_MAP_FLOOR_WORD = 'the orchestrator map needs '
export const ORCHESTRATOR_MAP_FLOOR_UNSET = 'a fugaro release with `orchestrator map`'
export const ORCHESTRATOR_MAP_FLOOR_AND_WORD = ' and this CLI is '
export const ORCHESTRATOR_MAP_FLOOR_FIX_WORD = '; upgrade it with '

/**
 * orchestratorMapFloorRefusal is what `orchestrator.map` answers for an
 * installation whose CLI predates the release that carries `orchestrator map
 * --json` (`ORCHESTRATOR_MAP_CLI_FLOOR`, `src/shared/version.ts`). The read is
 * refused before `resolve` -- no binary is probed and no child is spawned -- so
 * an older CLI never meets the row as `unknown command "map"`, which is a
 * failure the operator can do nothing about.
 *
 * The Coordinator tab asks the same floor before it calls this method
 * (`orchestratorMapSupported`, CG7b) and draws the same three facts in its own
 * words (`renderCoordinatorFloor`, `src/renderer/screens/coordinator.ts` -- the
 * two sentences cannot share one constant, because the renderer's bundle holds
 * no `src/source` module). A renderer that asked anyway is refused here, and
 * the needed version comes from the same floor constant the tab asked.
 */
export function orchestratorMapFloorRefusal(floor: string | null, cliVersion: string): string {
  const needed = floor === null ? ORCHESTRATOR_MAP_FLOOR_UNSET : `fugaro ${floor}`
  const installed = cliVersion === '' ? UNREADABLE_VERSION : cliVersion
  return (
    `${ORCHESTRATOR_MAP_FLOOR_WORD}${needed}${ORCHESTRATOR_MAP_FLOOR_AND_WORD}${installed}` +
    `${ORCHESTRATOR_MAP_FLOOR_FIX_WORD}${CONSOLE_CLI_UPGRADE_COMMAND}`
  )
}

/**
 * NO_ORCHESTRATOR_MAP_BUILD is what `orchestrator.map` answers for an
 * installation **at or above the floor** whose CLI refuses the read's own argv:
 * `orchestrator map` is registered from `ee/`, so a core build of a released
 * version has the family and not the command, and answers `unknown flag:
 * --json` (or `unknown command "map"`, for a CLI older than the family). The
 * version is fine and there is nothing to upgrade, so this is a sentence of its
 * own and never the floor's (D3538, F19).
 */
export const NO_ORCHESTRATOR_MAP_BUILD =
  'this fugaro build has no `orchestrator map`: the command is not built into it'

/**
 * NO_PLAN_NO_MERGES is what `plan.status` answers for a `noMerges` argument on
 * an installation whose CLI predates the release that carries `plan status
 * --no-merges` (`PLAN_STATUS_NO_MERGES_CLI_FLOOR`, `src/shared/version.ts`).
 * The read is refused before `resolve` -- no binary is probed and no child is
 * spawned -- so an older CLI never meets the flag as `unknown flag:
 * --no-merges`, which is a failure the operator can do nothing about.
 *
 * **A refusal of the argument is not a refusal of the screen.** The Graph tab
 * asks the same floor before it builds the argument (`planStatusNoMergesSupported`,
 * IR4), so the two are one fact read from two sides: a console whose CLI is below
 * the floor makes the single read it has always made and draws the canvas from
 * it, and a renderer that asked for the flag anyway is refused here rather than
 * silently served the merges-included document under a `merges_read: false`
 * contract.
 */
export const NO_PLAN_NO_MERGES =
  'reading the plan without merge state needs a newer fugaro CLI: this installation’s version has no `plan status --no-merges` flag'

/**
 * NO_PLAN_WINDOW is what `plan.status` answers for a payload naming any of the
 * plan window's four words (`window`, `expand`, `node`, `page`) on an
 * installation whose CLI predates the release that carries the read
 * (`PLAN_STATUS_WINDOW_CLI_FLOOR`, `src/shared/version.ts`). Refused before
 * `resolve` -- no binary is probed and no child is spawned -- on
 * `NO_PLAN_NO_MERGES`'s terms, so an older CLI never meets `--window` as
 * `unknown flag`, which fails the whole read for a reason the operator can do
 * nothing about.
 *
 * **One sentence for the four words**, because they are one feature: a payload
 * carries an expand's `--node` only with its `--expand`, and the release that
 * carries one carries all four. The renderer's side asks the same floor before
 * it draws the gated canvas, so a console whose CLI is below the floor makes the
 * plain read and names the CLI it needs rather than asking for a child that
 * cannot answer.
 */
export const NO_PLAN_WINDOW =
  'the plan window needs a newer fugaro CLI: this installation’s version has no `plan status --window` flag'

/**
 * handlersFor answers the whole IPC surface from one source. It is a function
 * rather than a class because the surface is a table: one handler per operation,
 * each a one-line call.
 *
 * `openExternal` is the twelfth operation and the only one that is not a read of
 * the CLI: it takes the URL the *console* would open anyway and hands it to
 * `openExternalValidated` (`src/main/window.ts`) -- the same function the
 * allow-list's own test uses, imported rather than re-implemented, so the host
 * list cannot drift between the surface and the window.
 *
 * `live.watch` answers with the frame the feed already has: Task 1.2's surface is
 * `invoke`-only, so a live update reaches a screen through the feed's listeners
 * that a later task wires to a push channel. The handler calls `subscribeLive`
 * on every invocation -- one per poll -- so **the idempotency that keeps that
 * from being a child process per poll is the source's**, stated on
 * `FugaroSource.subscribeLive` and implemented in `src/source/cli.ts`, not
 * something this mapping can add by caching: a mapping-level cache would have to
 * key on the arguments it was handed, which is a second copy of the source's own
 * idea of what "the same subscription" is.
 *
 * The rail's six operations (`installation.*`, owner's design ruling of
 * 2026-10-25) are not reads of the CLI either, with one exception:
 * `installation.list` spawns `fugaro config list --json` and is the only one of
 * them that does. All six go through `deps.installations`, which is the picker
 * module's dispatcher, so the dashboard and the picker window answer from the
 * same code; the dep is **optional** for the reason `installation` is -- a
 * console with no store refuses them with a sentence rather than failing to
 * register.
 */
export function handlersFor(
  source: FugaroSource,
  deps: {
    readonly openExternal: (raw: unknown) => Promise<void>
    /** `installation` is the active installation as the store has it (Task
     * 3.4b). It is a *read* of the console's own state, so it is handed in the
     * same way `startup.compatibility` is -- and it is optional, because a
     * console built without a store (a unit test's, a `refused` console's)
     * answers D13's no-installation state rather than failing to register. */
    readonly installation?: () => unknown
    /** `installations` is the rail's surface (owner's design ruling of
     * 2026-10-25). Optional for the same reason `installation` is -- and a
     * *function* for the same reason too: the entry point builds this surface
     * before the store exists and reads it at message time. */
    readonly installations?: () => InstallationSurface
  },
): CliBackedHandlers {
  /**
   * rail turns one picker answer into the dashboard's reply convention: the
   * data on success, and an exception whose message is the picker's own
   * refusal sentence on failure -- which `registerConsoleHandlers` passes
   * through verbatim (design section 6.3), and which `dispatch` bounds and
   * flattens before a renderer sees it.
   */
  const rail = async (name: InstallationOperationName, args: InstallationArguments): Promise<unknown> => {
    const surface = deps.installations?.()
    if (surface === undefined) throw new Error(NO_INSTALLATION_SURFACE)
    const answer = (await surface.answer(name, args)) as
      | { readonly ok?: unknown; readonly reason?: unknown; readonly data?: unknown }
      | null
      | undefined
    if (answer === null || typeof answer !== 'object' || answer.ok !== true) {
      const reason = answer === null || typeof answer !== 'object' ? undefined : answer.reason
      throw new Error(typeof reason === 'string' && reason !== '' ? reason : `${name} failed`)
    }
    return answer.data
  }

  /** project is the one argument every rail row but `list` and `open` takes,
   * read as the string the schema validated it as. */
  const project = (args: ValidatedArguments): string =>
    typeof args['project'] === 'string' ? args['project'] : ''

  // `satisfies` rather than a cast: the mapped type makes a missing handler a
  // compile error, which is the whole reason `ConsoleHandlers` is mapped. A cast
  // here would turn "one operation answers nothing" back into a runtime state.
  return {
    'cli.version': async () => (await source.version()).text,
    'live.watch': async (args) => {
      const feed = source.subscribeLive(args)
      const snapshot = await feed.current()
      return snapshot
    },
    'budget.show': (args) => source.showBudget(args),
    'spend.report': (args) => source.runReport(args),
    'runs.list': (args) => source.listRuns(args),
    'runs.stats': (args) => source.statsRuns(args),
    'runs.summary': (args) => source.summaryRuns(args),
    'plan.status': (args) => source.planStatus(args),
    'graph.read': (args) => source.graphRead(args),
    // The graph's live feed (CG9b). A `visible: false` argument is a stop and
    // not a poll: the renderer sends it when the Graph tab is left or the window
    // is hidden, and what it asks for is that the child be taken down (H6), so
    // no read of the feed is made and the answer is that nothing was drawn. A
    // caller that says nothing of the kind is asking for the frame the feed has,
    // which is `live.watch`'s own answer path -- including its first-frame
    // budget, so a child that says nothing is a refusal rather than a screen
    // that waits.
    'graph.watch': async (args) => {
      if (args['visible'] === false) {
        await source.stopGraphWatch(args)
        return null
      }
      const feed = source.subscribeGraph(args)
      return await feed.current()
    },
    // The orchestrator map (CG7a). A read like the ones above it and no
    // argument either, so the handler is the call itself: the source's own
    // version floor is what decides whether a child is spawned at all.
    'orchestrator.map': (args) => source.orchestratorMap(args),
    // The record's one write (GV3.2). Its answer is sentences and keys rather
    // than a document, so it is `settings.edit`'s shape and not `graph.read`'s:
    // what the handler returns is what the source's own answer carried, refusal
    // included, because the refusal is the sentence the operator reads.
    'roadmap.move': (args) => source.roadmapMove(args),
    'managed.status': (args) => source.managedStatus(args),
    'policy.show': (args) => source.policyShow(args),
    // The `project repos` group's two reads (the repos-management plan's RE5,
    // D2413). They are the group's whole reach: `repos add` and `repos rm` are
    // on `src/main/ipc.ts`'s never table, so neither is a handler here and no
    // handler could build a word of either.
    'repos.ls': (args) => source.listRepos(args),
    'repos.status': (args) => source.reposStatus(args),
    'run.diagnose': (args) => source.diagnoseRun(args),
    'run.logs': (args) => source.readRunLogs(args),
    'run.logLink': async (args) => (await source.runLogLink(args)).text,
    'secrets.inventory': (args) => source.listSecrets(args),
    'accounts.inventory': (args) => source.listAccounts(args),
    'models.list': (args) => source.listModels(args),
    'seats.read': (args) => source.readSeats(args),
    'members.list': (args) => source.listMembers(args),
    'apply.pending': (args) => source.readPendingSteps(args),
    'settings.read': (args) => source.readSettings(args),
    'environment.report': (args) => source.environmentReport(args),
    'link.openExternal': async (args) => {
      await deps.openExternal(args['url'])
      return null
    },
    // The fifteenth operation is not a read of the CLI either: it is the
    // installation the operator chose, as the store holds it. With no store --
    // and with no installation chosen -- it answers D13's no-installation
    // state, which is a state and not a guess.
    'installation.current': () => deps.installation?.() ?? { chosen: false, sentence: NO_ACTIVE_INSTALLATION },
    // The rail's own surface: the list every row is drawn from, and the five
    // things a row or its issue view can do. `checkout`'s directory is omitted
    // from the payload rather than sent as `undefined`, which is the schema's
    // own way of saying "no checkout" (design section 3.4 rule 5).
    'installation.list': () => rail('list', {}),
    'installation.choose': (args) => rail('choose', { project: project(args) }),
    'installation.checkout': (args) => {
      const checkout = args['checkout']
      return rail(
        'checkout',
        typeof checkout === 'string' ? { project: project(args), checkout } : { project: project(args) },
      )
    },
    'installation.remove': (args) => rail('remove', { project: project(args) }),
    'installation.reveal': (args) => rail('reveal', { project: project(args) }),
    // The one rail operation that is not a row's action but the rail's foot:
    // the window the `+` opens. It goes to `open` rather than through `answer`
    // because the picker's own table has no `open` row -- opening the window is
    // not something the window's document may ask for.
    'installation.open': async () => {
      const surface = deps.installations?.()
      if (surface === undefined) throw new Error(NO_INSTALLATION_SURFACE)
      await surface.open()
      return null
    },
  } satisfies CliBackedHandlers
}

/**
 * CliBackedHandlers is the whole surface **minus the six operations that are
 * not reads of the CLI**: `startup.compatibility` (desktop-console plan Task
 * 3.3), whose answer is the handshake `src/main/index.ts` ran before it built
 * any window, `run.launch` (V2.5.1a, design section 5.1 rule 11), which is the
 * console's **one write**: it is not a read of the active installation's source
 * at all -- it takes the installation's name as an argument, resolves its own
 * records, and goes through the confirmation seam (`src/main/launch.ts`) rather
 * than a `CliSource` -- `settings.edit` (the settings-edit plan's C3, rule 12),
 * which is the console's **second write** and the same shape: the window is
 * `src/main/confirm.ts`'s, the flow is `src/main/settingsedit.ts`'s, and what
 * this module answers is the two phases that flow spawns --
 * `link.openPullRequest` (K2a, D815), which reads no CLI either: it builds a URL
 * from three of its own arguments and hands it to the console's one call to
 * `shell.openExternal` -- and the licence section's two (the subscriptions
 * plan's S2.7 and ED2a), which read the console's own store rather than any
 * binary: `licence.read` answers the active installation's state and claims, and
 * `licence.editor.open` opens the confirmation window whose field a key is
 * pasted into -- the store keeps it, and the key is never an argument here.
 * All six are joined in at the entry point, as
 * `{ ...handlersFor(source, deps), 'startup.compatibility': … , 'run.launch': … ,
 * 'settings.edit': … , 'link.openPullRequest': … , 'licence.read': … ,
 * 'licence.editor.open': … }` with `startupCompatibility` and
 * `openPullRequestHandler` from `src/main/ipc.ts`, the launcher from
 * `src/main/launch.ts`, the editor from `src/main/settingsedit.ts` and the two
 * licence handlers from `src/main/index.ts`. **Nothing registers the handlers until that task lands**:
 * today `main()` serves the bundle and starts the lifecycle, and no window has
 * a preload to reach a channel with.
 *
 * The `Omit` is still a *closed* type: a key typed here that is not an operation
 * is an excess property, and an operation deleted from `CONSOLE_OPERATIONS`
 * takes its required key with it -- so the exhaustiveness `satisfies` gives the
 * other rows is unchanged. `registerConsoleHandlers` still demands the
 * whole surface, so a console that forgets the join fails to register rather
 * than answering one operation with nothing.
 */
export type CliBackedHandlers = Omit<
  ConsoleHandlers,
  | 'startup.compatibility'
  | 'run.launch'
  | 'settings.edit'
  | 'licence.read'
  | 'licence.editor.open'
  // The nine console-improvements operations (AL) are omitted here for the
  // reason the six above are, read one row at a time: each needs something a
  // `CliSource` of the active installation is not -- `setup.plan` and
  // `setup.apply` a file of bytes main holds and a deadline of their own,
  // `settings.editor.open` the confirmation window, and the three streams and
  // the three one-shot reads the version-floored handlers `src/source/
  // new-reads.ts` builds (SRC). The entry point joins every one of them over
  // this surface, and `registerConsoleHandlers` still demands the whole
  // surface, so a console that forgets the join fails to register rather than
  // answering an operation with nothing.
  | 'runs.stream'
  | 'spend.stream'
  | 'budget.stream'
  | 'whoami'
  | 'image.catalog.ls'
  | 'recipes.ls'
  | 'setup.plan'
  | 'setup.apply'
  | 'settings.editor.open'
  // The two Manage windows (ED3, D3536) are omitted for `settings.editor.open`'s
  // own reason: each needs the confirmation window the two writes below are
  // driven through, and `src/main/handlers.ts` joins them over this surface.
  | 'models.add.open'
  | 'models.add.plan'
  | 'models.add'
  | 'image.add.open'
  | 'image.add.plan'
  | 'image.add'
  // The fleet halt (the console-fixes plan's RH, D3530) is omitted for the
  // settings write's reason: what it needs is the confirmation window and a
  // spawner of main's own, not a read of the active installation's source, and
  // `index.ts` joins it over this surface.
  | 'fleet.halt'
  // The perf log (the console-fixes plan's GF7, D3715) is omitted for the fleet
  // halt's reason one step further: what it needs is not a read of the active
  // installation's source at all -- the record is written to a file of the
  // console's own, so `index.ts` joins it over this surface.
  | 'perf.log'
>
