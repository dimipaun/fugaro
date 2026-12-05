// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The graph screen's model: `plan status --json` and the tab a person chose,
// turned into plain data -- stream columns, release boxes, chips, nodes and
// edges -- with no DOM in it at all (console GV2.3a; the owner's dependency
// graph spec §3 and its addendum §3, docs/console-dependency-graph/).
//
// **The split is the reason this module exists.** GV2.3 draws the screen and
// GV2.4 animates it, and both need the same answer to "what is on this
// picture"; a screen that built its own model would have to be read twice to
// know what an edge is. So the model is a function from two inputs -- the
// decoded document and the tab -- to data, and a test drives it with a document
// and asserts the data, with no browser.
//
// **Text stops here.** Every string this module carries out is either a raw
// *key* (a plan id, a task id, a release version, a stream name) that joins two
// records and is never spelled, or a `Sanitized` value from `shared/sanitize`
// with the class its wire key declares (`schema.ts`'s `WIRE_TEXT_CLASSES`). The
// model never hands a screen a document string to draw, which is what makes "a
// hostile title renders as text" a property of the type rather than a rule the
// screen has to remember.
//
// **A node's `run` is a suffix, and it is the one field that needs a shape the
// contract does not carry.** `plan status` writes the four characters a person
// types (`d204`), not the full run id (`20261025-121805-d204`) the `runId`
// class validates, so that class refuses the suffix. This module holds it to
// `^[0-9a-z]{4}$` and then runs it through the `label` class -- the smaller of
// the two answers the task allowed, and the one that leaves `TextClass` and
// `sanitize.ts` untouched. A `run` that is not four lower-case alphanumerics is
// a refusal, never a shortened value.

import { sanitizeText } from '../../shared/sanitize'
import type { Sanitized, TextClass } from '../../shared/sanitize'
import { STAMP_LEAD, stampOf } from '../section'
import type { Reading } from '../../shared/availability'
import { wireTextClass } from '../../shared/schema'
import { MIN_ENDING } from '../../shared/shortid'
import type {
  PlanWindowCut,
  PlanWindowDocument,
  PlanWindowNode,
  PlanWindowPlan,
  PlanWindowRequest,
} from '../../shared/planwindow'
import type {
  GraphReleaseBox,
  GraphView,
  PlanEstimateView,
  PlanNodeView,
  PlanReleaseView,
  PlanState,
  PlanStatusView,
  PlanView,
} from '../../shared/schema'

/**
 * GRAPH_MAX_PLANS, GRAPH_MAX_NODES_PER_PLAN and GRAPH_MAX_NODES bound one
 * model. A plan artifact is a checkout's own file and a repository's `docs/`
 * can hold any number of them, so what is bounded is the picture and not the
 * document: everything past a bound is dropped in document order -- never at
 * random, so two reads of one document draw the same graph -- and counted in
 * `notShown`, which the screen prints. A bound that truncated silently would
 * draw a graph that claims to be the whole plan.
 */
export const GRAPH_MAX_PLANS = 64
export const GRAPH_MAX_NODES_PER_PLAN = 500
export const GRAPH_MAX_NODES = 2000

/**
 * GRAPH_MAX_NEEDS bounds one node's dependencies. A task needing more than this
 * is a plan nobody wrote by hand, and a fan-in that wide is a picture with no
 * readable edges; the rest are dropped and counted, as above.
 */
export const GRAPH_MAX_NEEDS = 32

/**
 * GRAPH_MAX_TITLE_CODE_POINTS is how much of a node's title its box carries.
 * `sanitize.ts` already cut the sentence at 512 characters; a box is a card of
 * the width `GRAPH_NODE_WIDTH` gives it, so the model cuts again, and the cut
 * is marked (`CUT_MARK`) rather than silent -- a title shortened without saying
 * so reads as the whole title.
 */
export const GRAPH_MAX_TITLE_CODE_POINTS = 200

/**
 * GRAPH_NODE_WIDTH and GRAPH_NODE_HEIGHT are the box a node occupies, and they
 * are what the layout worker is told about each node (GV2.2's client takes ids
 * and sizes and never text). **They do not depend on the title**: the layout
 * cache is keyed by the graph's structure, a title that resized a box would
 * have to be in that key, and a watch frame that rewrote one word of one title
 * would then re-lay-out every node. A box is a fixed card, and a long title is
 * wrapped and -- only past what its lines hold -- cut, rather than resizing it.
 *
 * 260 x 88 is the redesign's card (console redesign, step 6a): three lines of a
 * title, the state's own word under them, and the pull request, the run and the
 * reading's mark along the foot.
 */
export const GRAPH_NODE_WIDTH = 260
export const GRAPH_NODE_HEIGHT = 88

/**
 * STATE_WORDS is every word a node can carry, in the order the design's §3.9
 * amendment lists them (`docs/console-styling/spec.md`): each animated state
 * is drawn **as text** on the node, with its colour second, so a reader who
 * cannot tell two colours apart reads the same graph and a greyscale screenshot
 * is still a graph.
 *
 * The list is closed and `stateWords` below is its only producer. `stuck` is in
 * it and is unreachable from a plan node -- see `stateWords` for why.
 */
export const STATE_WORDS = Object.freeze([
  'implementing',
  'in review',
  'fixing',
  'queued',
  'waiting',
  'halted',
  'stuck',
  'blocked',
  'ready',
  'done',
  'critical',
] as const) satisfies readonly string[]

export type StateWord = (typeof STATE_WORDS)[number]

/** CUT_MARK ends a title this module cut. It is U+2026 and not the sanitizer's
 * three periods, so the two cuts stay distinguishable on screen and in a test:
 * this one is the console making a card fit, that one is the sanitizer refusing
 * to draw more than a sentence. */
const CUT_MARK = '…'

/** RUN_SUFFIX_RE is the shape `plan status` writes a joined run in: the run
 * id's **short id**, lower-case alphanumerics by construction (the CLI mints
 * the id, and the launch prints the suffix).
 *
 * The length is `shared/shortid.ts`'s `MIN_ENDING` rather than the four spelled
 * out, so the node's run and the run a list view names are held to the same
 * number: a console that accepted a five-character suffix here while drawing
 * four beside it would be two answers to which run a card is about (F2). */
const RUN_SUFFIX_RE = new RegExp(`^[0-9a-z]{${String(MIN_ENDING)}}$`)

/** SUFFIX_CLASS is the class a run suffix is read in: `label`, spelled here
 * rather than looked up, because the wire key's own class (`runId`, from
 * `classOf('run')`) is the class of a **full** run id -- `20261025-121805-d204`
 * -- and refuses the four characters the contract actually writes. */
const SUFFIX_CLASS: TextClass = 'label'

/**
 * classOf is the class `schema.ts` gives a wire key. The keys used below are
 * literals of this file, and a `plan` field's class is the map's answer
 * (`label`) rather than its own name -- which is the whole reason the lookup is
 * here and not a class spelled at the call site.
 *
 * A key the map does not carry throws rather than falling back to a class: the
 * display layer never guesses what a string is, and a key this module invented
 * is this module's own bug -- a test drives every field below, so it fails
 * there rather than at a screen.
 */
function classOf(key: string): TextClass {
  const found = wireTextClass(key)
  if (found === undefined) throw new Error(`the graph model has no text class for the key ${key}`)
  return found
}

/** suffixRefusal is the console's sentence about a `run` that is not a suffix.
 * It names the field and never the value. */
function suffixRefusal(field: string): Sanitized {
  return { ok: false, reason: `${field} is not a four-character run suffix, so the console will not draw it` }
}

/** own is one of the console's own words, as a `Sanitized` value: a tab name
 * this module writes rather than one a document sent. */
function own(text: string): Sanitized {
  return { ok: true, text, flags: [] }
}

/**
 * GraphTab is which stream the graph is narrowed to: the name of one of the
 * document's streams, `''` for the plans that name no stream, or `null` for
 * every stream at once -- the All tab.
 *
 * `null` rather than a word for All, because a stream's name is the
 * catalogue's, and a sentinel string would be a name a document could take.
 */
export type GraphTab = string | null

/** GraphTabOption is one tab: what choosing it narrows to, and what to call it.
 * The name is the document's own (a stream's `name`) through the `stream`
 * class; the two the console writes itself -- the no-stream tab and All -- are
 * the console's own words. */
export interface GraphTabOption {
  readonly tab: GraphTab
  readonly label: Sanitized
}

/** GraphNodeState is the slice of a node the words are read from. It is a type
 * of its own because the words depend on exactly these fields and on nothing
 * else, which is the claim `stateWords` makes. */
export interface GraphNodeState {
  readonly state: PlanState
  readonly stage: string
  /** a mark is drawn beside the word (`plan.MergeUnknown`); it never renames
   * one, and it is here because the words answer for it too */
  readonly mark: string
  readonly critical: boolean
}

/** GraphReleaseHeading is a release box's heading in its three parts, each in
 * the class its wire key declares. The screen joins them; the model does not,
 * so a screen can lay them out and a test can assert them apart. */
export interface GraphReleaseHeading {
  readonly stream: Sanitized
  readonly name: Sanitized
  readonly version: Sanitized
}

/**
 * GraphRelease is one release: a target version of one plan, its heading, and
 * the two figures its bar carries. The bar reads "n of m done" from them, and
 * they are `Reading`s rather than numbers because a release whose counters the
 * document does not carry is drawn as `n/a` and not as `0 of 0` -- the
 * availability rule, and why `total` and `done` arrive here as the decoder's
 * readings rather than as integers.
 *
 * A finished release and an open one are the same value: a finished release is
 * a chip along the top and an open one is a box (the spec's addendum), and the
 * two are drawn differently by the screen rather than read differently here.
 */
export interface GraphRelease {
  readonly plan: string
  readonly stream: string
  readonly version: string
  readonly heading: GraphReleaseHeading
  readonly done: Reading
  readonly total: Reading
}

/** GraphChipGroup is the finished releases of one stream, collapsed into chips.
 * Grouped by stream because the addendum says the chips along the top are, and
 * grouped at all because a finished release is a hundred finished tasks nobody
 * wants drawn -- the box expands on click, and that click is the screen's. */
export interface GraphChipGroup {
  readonly stream: string
  readonly label: Sanitized
  readonly chips: readonly GraphRelease[]
}

/**
 * GraphNode is one task on the picture. `id` is the task's own id **as an
 * identity**: it is what this node's `needs` names and what the layout is keyed
 * by, and it is never drawn -- `title` is what a node says. `release` is a key
 * for the same reason (it groups the node into a box whose heading carries the
 * sanitized version), and `needs` is kept so that a screen can name a node's
 * dependencies without going back to the document.
 */
export interface GraphNode {
  readonly id: string
  readonly title: Sanitized
  readonly words: readonly StateWord[]
  readonly mark: Sanitized
  readonly stage: Sanitized
  readonly run: Sanitized
  readonly prNumber: number | null
  readonly critical: boolean
  readonly release: string
  readonly needs: readonly string[]
  /** The window's own two cards: `page` says which of them this node is, and
   * `expand` is the request that reads the page behind it -- both `null` on
   * every task. A window draws nodes that are not tasks: the plan's "N done"
   * count and one "+N more" per cut point (D3533, D3545). `expand` is `null`
   * once every page behind the card has been read, and the card is then drawn
   * as the count it is and is no longer a control. */
  readonly page: WindowCardKind | null
  readonly expand: WindowExpand | null
}

/**
 * GraphEdge is one dependency between two tasks of one plan: `from` is the task
 * that is needed and `to` the task that needs it -- the direction `needs` names
 * and the direction the spec's arrows point.
 *
 * `crossRelease` is the two ends sitting in different releases (a node the plan
 * gives no version is its own group, so an edge between a versioned and an
 * unversioned task is cross-release too), which the spec draws faint and thin.
 * `critical` is both ends being on the plan's critical path and one level
 * apart, which the spec draws thicker and distinct. Both are computed here
 * because both are claims about the document, and a screen that derived them
 * would be a second place they could drift.
 */
export interface GraphEdge {
  readonly from: string
  readonly to: string
  readonly crossRelease: boolean
  readonly critical: boolean
}

/** GraphPlan is one plan's picture: its open release boxes, its nodes and its
 * edges, and the estimate of what it has left to take and what it costs. Its
 * finished releases are the model's chips.
 *
 * `estimate` is the document's own block, carried through unchanged: the two
 * ranges are already `Reading`s and the block holds no text, so there is nothing
 * here to sanitise, bound or derive -- what a reader is shown of it is the
 * screen's (`screens/graph.ts`'s `estimateText`). `null` is a plan whose
 * document carries no estimate at all, which is a CLI older than the release
 * that added one (the estimates plan's S3); a screen draws nothing for it. */
export interface GraphPlan {
  readonly id: string
  readonly title: Sanitized
  readonly stream: string
  readonly releases: readonly GraphRelease[]
  readonly nodes: readonly GraphNode[]
  readonly edges: readonly GraphEdge[]
  readonly notShown: number
  readonly estimate: PlanEstimateView | null
}

/** GraphColumn is one stream's column: the plans that name it, or -- for the
 * `''` column -- the plans that name no stream. The All tab draws every column
 * side by side; a stream tab draws one. */
export interface GraphColumn {
  readonly stream: string
  readonly label: Sanitized
  readonly plans: readonly GraphPlan[]
}

/** GraphModel is one tab's whole picture. `notShown` is the sum of the plans',
 * plus one for every plan dropped past the `GRAPH_MAX_PLANS` cap. */
export interface GraphModel {
  readonly tab: GraphTab
  readonly tabs: readonly GraphTabOption[]
  readonly columns: readonly GraphColumn[]
  readonly chips: readonly GraphChipGroup[]
  readonly notShown: number
}

export interface GraphInputs {
  readonly document: PlanStatusView
  readonly tab: GraphTab
}

/**
 * stateWords is the words a node carries. It is **one exhaustive function over
 * `PlanState`**: a seventh state the CLI might write is a compile error here
 * rather than a node drawn with no word at all.
 *
 * The mapping, and the reason for each reading:
 *
 *   running + implement                     implementing
 *   running + review_first, review          in review
 *   running + fix                           fixing
 *   running + anything else (including "")  queued
 *   done                                    done
 *   cancelled                               halted
 *   blocked                                 blocked
 *   ready                                   ready
 *   not-started                             waiting
 *   any node, when `critical`               + critical
 *
 * The three coloured stages are the design's three (blue, purple, amber). Every
 * other stage a runner writes -- `plan`, `bootstrap`, `check`, `finalize`,
 * `render`, `writeback` -- and the empty stage of a run that has not reached
 * work yet read `queued`: "live, and not in a stage a person watches" is the
 * one thing `queued` can honestly mean for a node whose own report is only
 * "running" (`internal/plan/state.go` joins a run's *status*, not its stage
 * transition). `waiting` is `not-started`, the state a task whose run finished
 * with a draft, failed or was halted is in. `critical` is a second word beside
 * the first rather than a replacement, which is what "with its colour second"
 * means.
 *
 * **`stuck` is never produced.** The Live screen's `stuck` flag is a fact about
 * a *watch feed* -- a queued run that has not started after a while
 * (`watch.RunRow.Stuck`) -- and a plan node carries no such flag: `plan status`
 * reports a task's state, its level and whether it is on the critical path, and
 * "not started after N minutes" is derivable from none of them. So the word
 * stays in `STATE_WORDS` (the design's list is the design's) and is listed as
 * unreachable rather than guessed at from a field that is not there.
 *
 * `mark` is an input because the words answer for it -- a node with a mark
 * carries it beside its word -- and not because it can select one: a mark is
 * the reason a state is not what its word alone says, so renaming the word
 * would say the opposite of what the mark says.
 */
export function stateWords(node: GraphNodeState): readonly StateWord[] {
  const word = primaryWord(node)
  return node.critical ? [word, 'critical'] : [word]
}

function primaryWord(node: GraphNodeState): StateWord {
  switch (node.state) {
    case 'running':
      switch (node.stage) {
        case 'implement':
          return 'implementing'
        case 'review_first':
        case 'review':
          return 'in review'
        case 'fix':
          return 'fixing'
        default:
          return 'queued'
      }
    case 'done':
      return 'done'
    case 'cancelled':
      return 'halted'
    case 'blocked':
      return 'blocked'
    case 'ready':
      return 'ready'
    case 'not-started':
      return 'waiting'
  }
}

/**
 * buildGraphModel is the whole of this module: the document and the tab in,
 * plain data out.
 *
 * A tab the caller asked for that the document does not carry reads as All: a
 * tab is a stream name, and a stream the catalogue dropped between two reads
 * would otherwise draw an empty frame -- a graph that says "there is nothing
 * here" about a document full of plans. All is always one of the tabs, so the
 * fallback is always drawable.
 */
export function buildGraphModel(inputs: GraphInputs): GraphModel {
  const { document } = inputs
  const streams = streamOrder(document)
  const tabs = graphTabs(document, streams)
  const tab = tabs.some((option) => option.tab === inputs.tab) ? inputs.tab : null

  const plans: GraphPlan[] = []
  const chips: GraphRelease[] = []
  let notShown = 0
  let room = GRAPH_MAX_NODES
  let count = 0
  for (const [index, plan] of document.plans.entries()) {
    if (tab !== null && plan.stream !== tab) continue
    if (count >= GRAPH_MAX_PLANS) {
      notShown += 1
      continue
    }
    count += 1
    const built = graphPlan(plan, index, room)
    room -= built.plan.nodes.length
    plans.push(built.plan)
    chips.push(...built.chips)
    notShown += built.plan.notShown
  }

  const columns: GraphColumn[] = []
  for (const stream of streams) {
    const ofStream = plans.filter((plan) => plan.stream === stream)
    if (ofStream.length === 0) continue
    columns.push({ stream, label: streamLabel(document, stream), plans: ofStream })
  }

  return { tab, tabs, columns, chips: chipGroups(document, streams, chips), notShown }
}

/**
 * graphTabs is the tab list: one tab per column (`streamOrder`), then All. The
 * names are the document's and never hard-coded: a fourth stream is a row in the
 * catalogue and a tab here, with no console change.
 */
function graphTabs(document: PlanStatusView, streams: readonly string[]): readonly GraphTabOption[] {
  const tabs: GraphTabOption[] = streams.map((stream) => ({
    tab: stream,
    label: streamLabel(document, stream),
  }))
  tabs.push({ tab: null, label: own('All') })
  return tabs
}

/**
 * streamOrder is every column the graph can draw, catalogue first: the
 * catalogue's own order, then -- for a stream only a plan names -- the order
 * the plans appear in. The plans that name no stream follow as the `''` column,
 * and only when there are some: `''` is a column like any other here, so a plan
 * that names no stream is drawn rather than dropped -- which is what the tabs
 * list (the same function's answer) promises a person who chooses it.
 */
function streamOrder(document: PlanStatusView): readonly string[] {
  const names: string[] = []
  for (const stream of document.streams) if (!names.includes(stream.name)) names.push(stream.name)
  for (const plan of document.plans) {
    if (plan.stream !== '' && !names.includes(plan.stream)) names.push(plan.stream)
  }
  if (document.plans.some((plan) => plan.stream === '')) names.push('')
  return names
}

/** streamLabel is what a column and a tab are called. A stream's `name` is a
 * string a checkout wrote, so it goes through the `stream` class; the
 * no-stream column is the console's own two words. */
function streamLabel(document: PlanStatusView, stream: string): Sanitized {
  if (stream === '') return own('no stream')
  const at = document.streams.findIndex((candidate) => candidate.name === stream)
  if (at >= 0) return sanitizeText(stream, classOf('stream'), `streams[${String(at)}].name`)
  // A stream only a plan names: the plan's own `stream` field is the only place
  // the value was read from, so it is the field a refusal has to name.
  const plan = document.plans.findIndex((candidate) => candidate.stream === stream)
  const where = plan >= 0 ? `plans[${String(plan)}].stream` : 'streams'
  return sanitizeText(stream, classOf('stream'), where)
}

/**
 * graphPlan is one plan's picture. Nodes are dropped first -- a plan past
 * `GRAPH_MAX_NODES_PER_PLAN` or past what is left of `GRAPH_MAX_NODES` -- and
 * an edge is kept only when **both** of its ends survived, so the picture never
 * shows an arrow leaving into nothing.
 *
 * An edge whose needed task this read did not carry (a closed task, without
 * `--all`) is counted in `notShown` like a dropped one: that node is not on
 * this picture either, and the count answers "how much of the graph am I not
 * looking at".
 */
function graphPlan(plan: PlanView, index: number, room: number): { plan: GraphPlan; chips: GraphRelease[] } {
  const where = `plans[${String(index)}]`
  let notShown = 0
  // The document's own index is carried beside the node, so a refusal names the
  // field the value was read from rather than the place it ended up drawn in.
  const kept: { readonly node: PlanNodeView; readonly at: number }[] = []
  for (const [at, node] of plan.nodes.entries()) {
    if (kept.length >= GRAPH_MAX_NODES_PER_PLAN || kept.length >= room) {
      notShown += 1
      continue
    }
    kept.push({ node, at })
  }
  // The level first and the id second: the id breaks every tie, so two reads of
  // one document put their nodes in one order (C8).
  kept.sort((left, right) => left.node.level - right.node.level || compare(left.node.id, right.node.id))

  const nodes = kept.map(({ node, at }) => graphNode(node, where, at))
  const byId = new Map(kept.map(({ node }) => [node.id, node]))
  const edges: GraphEdge[] = []
  for (const { node } of kept) {
    for (const [at, id] of node.needs.entries()) {
      if (at >= GRAPH_MAX_NEEDS) {
        notShown += 1
        continue
      }
      const from = byId.get(id)
      if (from === undefined) {
        notShown += 1
        continue
      }
      edges.push({
        from: id,
        to: node.id,
        crossRelease: from.release !== node.release,
        critical: from.critical && node.critical && node.level === from.level + 1,
      })
    }
  }
  edges.sort((left, right) => compare(left.from, right.from) || compare(left.to, right.to))

  const releases: GraphRelease[] = []
  const chips: GraphRelease[] = []
  for (const [at, release] of plan.releases.entries()) {
    const summary = graphRelease(release, plan, where, at)
    if (release.finished) chips.push(summary)
    else releases.push(summary)
  }

  return {
    plan: {
      id: plan.id,
      title: sanitizeText(plan.plan, classOf('plan'), `${where}.plan`),
      stream: plan.stream,
      releases,
      nodes,
      edges,
      notShown,
      estimate: plan.estimate,
    },
    chips,
  }
}

function graphNode(node: PlanNodeView, where: string, at: number): GraphNode {
  const field = `${where}.nodes[${String(at)}]`
  return {
    id: node.id,
    title: cutTitle(sanitizeText(node.title, classOf('title'), `${field}.title`)),
    words: stateWords(node),
    mark: sanitizeText(node.mark, classOf('mark'), `${field}.mark`),
    stage: sanitizeText(node.stage, classOf('stage'), `${field}.stage`),
    run: runSuffix(node.run, `${field}.run`),
    prNumber: node.prNumber,
    critical: node.critical,
    release: node.release,
    needs: node.needs.slice(0, GRAPH_MAX_NEEDS),
    page: null,
    expand: null,
  }
}

/** runSuffix is the node's four-character run suffix, held to its shape and
 * then read as a `label` (the file header says why not the `runId` class). An
 * absent `run` is the decoder's empty string, which says the task has no run --
 * the `label` class draws an empty label as itself, exactly as the `sentence`
 * class draws an empty sentence. */
function runSuffix(run: string, field: string): Sanitized {
  if (run !== '' && !RUN_SUFFIX_RE.test(run)) return suffixRefusal(field)
  return sanitizeText(run, SUFFIX_CLASS, field)
}

/** cutTitle is the second cut: `sanitize.ts` cut the sentence at 512
 * characters, and this one takes it to the card's 200 **code points** --
 * `[...text]` iterates code points, so a surrogate pair is never split into the
 * two lone halves a font draws as a box. The cut is marked. */
function cutTitle(title: Sanitized): Sanitized {
  if (!title.ok) return title
  const points = [...title.text]
  if (points.length <= GRAPH_MAX_TITLE_CODE_POINTS) return title
  return { ok: true, text: `${points.slice(0, GRAPH_MAX_TITLE_CODE_POINTS).join('')}${CUT_MARK}`, flags: title.flags }
}

function graphRelease(release: PlanReleaseView, plan: PlanView, where: string, at: number): GraphRelease {
  const field = `${where}.releases[${String(at)}]`
  return {
    plan: plan.id,
    stream: plan.stream,
    version: release.version,
    heading: {
      stream: sanitizeText(release.stream, classOf('stream'), `${field}.stream`),
      name: sanitizeText(release.name, classOf('name'), `${field}.name`),
      version: sanitizeText(release.version, classOf('version'), `${field}.version`),
    },
    done: release.done,
    total: release.total,
  }
}

/** chipGroups is the finished releases, grouped by stream in the tab order and
 * ordered inside a group by version and then by plan -- two plans of one
 * checkout can name the same version, and the plan breaks that tie (C8). */
function chipGroups(
  document: PlanStatusView,
  streams: readonly string[],
  chips: readonly GraphRelease[],
): readonly GraphChipGroup[] {
  const groups: GraphChipGroup[] = []
  for (const stream of streams) {
    const ofStream = chips.filter((chip) => chip.stream === stream)
    if (ofStream.length === 0) continue
    const ordered = [...ofStream].sort(
      (left, right) => compare(left.version, right.version) || compare(left.plan, right.plan),
    )
    groups.push({ stream, label: streamLabel(document, stream), chips: ordered })
  }
  return groups
}

/** compare is a total order on two strings. `localeCompare` is not one: it
 * depends on the process's locale, and two machines must break a tie the same
 * way for two reads to draw one graph. */
function compare(left: string, right: string): number {
  return left < right ? -1 : left > right ? 1 : 0
}

// ---------------------------------------------------------------------------
// The window (C-WINDOW; D3533, D3545)
// ---------------------------------------------------------------------------

/**
 * A window is the graph's first paint: `plan status --window` hands the console
 * a plan's open work -- its tasks, the edges between them, the count of what is
 * closed and one cut point per chain that leaves the picture -- and a card is
 * expanded to read a page of what it hides
 * (`docs/console-fixes-late-nov/contract-window.md`).
 *
 * **A window is one column per plan, and that is what makes an expansion
 * cheap.** `layout.ts` runs the engine once per column and caches by
 * `structureHash(column)`, so a page that lands in one plan re-lays out that
 * plan and leaves every other plan's positions alone -- which is the acceptance
 * this model is written for: an expansion "adds the page's nodes without
 * redrawing the rest". The hash covers the drawn node ids and edges, so the
 * expansion state is in it by construction.
 *
 * **The window carries no streams, releases or estimates.** Those stay the full
 * read's (`plan status --json`), which the console's chrome is drawn from
 * (C-WINDOW, "What the document does not carry"), so a window model has no chips
 * and one column per plan: a column's `stream` is then the plan's own id -- the
 * key the model joins a plan by and nothing a reader is shown.
 */

/** WINDOW_DONE_ID is the "N done" card's id and WINDOW_MORE_PREFIX the prefix of
 * a "+N more" card's (`#more:<after>`, after the cut point it belongs to, so one
 * plan with two cuts draws two cards the layout keys tell apart).
 *
 * Every card's id begins with `#`, which no task id can: every id a plan document
 * carries is one element of a plan task id (`task.PlanTaskElemRE`), the same grammar
 * `--node` names a task with (`PLAN_WINDOW_NODE_RE`), and `#` is in neither. A
 * card's id is therefore never a task's. */
export const WINDOW_DONE_ID = '#done'
export const WINDOW_MORE_PREFIX = '#more:'

/** WINDOW_QUIET_ID is the "N quiet plans" card's id (D3709): one node for every
 * plan the read folded out of the picture because it had no running or ready
 * task and no run in fourteen days. It is a card of the window's own, drawn in a
 * column of its own -- a quiet plan is not one of the window's `plans` entries,
 * so it has no column to sit in -- and like the other cards its id begins with
 * `#`, which no task id can. */
export const WINDOW_QUIET_ID = '#quiet'

/** WINDOW_DONE_WORD, WINDOW_MORE_WORD and WINDOW_QUIET_WORD are the words the
 * window's cards are drawn with: the title is the whole of what such a card
 * says, and these are the words it is made of. */
export const WINDOW_DONE_WORD = 'done'
export const WINDOW_MORE_WORD = 'more'
export const WINDOW_QUIET_WORD = 'quiet plans'

/** WindowCardKind is which of the window's cards a node is: the plan's closed
 * work as a count (D3533), one cut point's hidden run (D3545), or the folded
 * quiet plans (D3709). Each is drawn as a node of the graph -- that is what the
 * three decisions ask for -- and the kind is what a drawing tells them apart by. */
export type WindowCardKind = 'done' | 'more' | 'quiet'

/** WindowExpand is the expand arm of the contract's `PlanWindowRequest`: what a
 * card's own `expand` holds, and the request the entry hands the preload to read
 * the page behind that card. It is the arm and not the union because a card
 * never asks for a window. */
export type WindowExpand = Extract<PlanWindowRequest, { readonly expand: string }>

/** WindowPage is one page the console has read, with what it answered: the plan
 * it was read for and the cut point it belongs to (`null` for a plan's done
 * page), so its nodes are folded into the right card. */
export interface WindowPage {
  readonly plan: string
  readonly node: string | null
  readonly page: PlanWindowPlan
}

export interface WindowInputs {
  readonly window: PlanWindowDocument
  readonly pages?: readonly WindowPage[]
}

/**
 * buildWindowModel is the window's `buildGraphModel`: the window read, the pages
 * already expanded and nothing else in, the drawing's data out.
 *
 * **`doneCount` and `more` are read from the window and never from a page.** The
 * contract has a page repeat them unchanged, so a page's copy says nothing new,
 * and reading them from the first paint is what makes "a page never moves the
 * count and never drops a +N more" a property of this function rather than a
 * promise about the read.
 *
 * A page the window does not carry a plan for is dropped, and so is a node of a
 * page whose id the plan already draws: the window is the whole set of nodes, so
 * a page adds to the picture and never moves or renames what is on it.
 *
 * **A folded plan is not one of the window's `plans`** (D3709): the read folded
 * it out, so the picture draws one card saying how many are folded and names the
 * next one to read. The card asks for that plan by its own id -- the request a
 * plan's own page is read with -- and the answer is drawn as the column the plan
 * would have had, which is what makes a folded plan cost a press rather than a
 * picture nobody can read.
 */
export function buildWindowModel(inputs: WindowInputs): GraphModel {
  const pages = inputs.pages ?? []
  const columns: GraphColumn[] = []
  let notShown = 0
  let room = GRAPH_MAX_NODES
  for (const [index, plan] of inputs.window.plans.entries()) {
    if (index >= GRAPH_MAX_PLANS) {
      notShown += 1
      continue
    }
    const built = windowPlan(plan, index, pages, room)
    room -= built.nodes.length
    notShown += built.notShown
    columns.push({ stream: plan.plan, label: built.title, plans: [built] })
  }
  // **The quiet fold** (D3709): a folded plan is read one at a time -- `--expand
  // <plan>`, the answer a window of that plan -- and each answer is drawn as a
  // column of its own, exactly as the plan would have been had the read not
  // folded it. What is left folds into one card stating how many are still
  // folded and naming the next one to read.
  const quiet = inputs.window.quiet
  if (quiet !== undefined && quiet.plans.length > 0) {
    const folded = new Set(quiet.plans)
    const read = new Map<string, PlanWindowPlan>()
    for (const page of pages) {
      if (page.node === null && folded.has(page.plan)) read.set(page.plan, page.page)
    }
    for (const plan of quiet.plans) {
      const page = read.get(plan)
      if (page === undefined) continue
      if (columns.length >= GRAPH_MAX_PLANS) {
        notShown += 1
        continue
      }
      // The plan's own pages go with it, and never an empty list: the folded
      // plan's window draws its own closed-work card and its own cut cards, and
      // both are controls -- a cut page read for this plan adds its nodes to
      // this column and advances the card's token, which an empty list would
      // throw away, leaving a press that reads a page nothing ever draws.
      const built = windowPlan(page, columns.length, pages.filter((each) => each.plan === plan), room)
      room -= built.nodes.length
      notShown += built.notShown
      columns.push({ stream: plan, label: built.title, plans: [built] })
    }
    const left = quiet.plans.filter((plan) => !read.has(plan))
    if (left.length > 0) {
      if (columns.length >= GRAPH_MAX_PLANS) notShown += left.length
      else columns.push(quietColumn(quiet.plans, read, left, room))
    }
  }
  return { tab: null, tabs: [], columns, chips: [], notShown }
}

/** quietColumn is the folded quiet plans as one column: one card stating how
 * many are still folded, and the request that reads the next one. It is a column
 * for the layout's own reason -- a stream is the unit the engine is handed, one
 * run per stream -- and the card is the only node in it. */
function quietColumn(
  folded: readonly string[],
  read: ReadonlyMap<string, PlanWindowPlan>,
  left: readonly string[],
  room: number,
): GraphColumn {
  const card = windowCard(
    WINDOW_QUIET_ID,
    WINDOW_QUIET_ID,
    'quiet',
    windowQuietTitle(left.length),
    quietExpand(folded, read),
  )
  const plan: GraphPlan = {
    id: WINDOW_QUIET_ID,
    title: own(WINDOW_QUIET_WORD),
    stream: WINDOW_QUIET_ID,
    releases: [],
    nodes: room > 0 ? [card] : [],
    edges: [],
    notShown: room > 0 ? 0 : 1,
    estimate: null,
  }
  return { stream: WINDOW_QUIET_ID, label: plan.title, plans: [plan] }
}

/**
 * windowPlan is one plan's picture: the nodes it draws -- its closed work as one
 * card, its open tasks, one card per cut point -- the edges between them, and the
 * nodes every page read for this plan added.
 *
 * The bound is the plan's own and the drawing's, as it is for a plan document: a
 * node past it is dropped in document order and counted, never silently.
 *
 * **The one edge the model invents is a cut card's.** The engine places a card
 * by what it needs, so the "+N more" card is given an edge from the node it was cut
 * after and is drawn under it -- without it every cut of one plan would be laid
 * out beside the plan's chain heads, which says the cut is at no node in
 * particular. The "N done" card needs no edge: it is the plan's own count and
 * belongs to no chain. A page's own edges are the document's, that way round.
 */
function windowPlan(plan: PlanWindowPlan, index: number, pages: readonly WindowPage[], room: number): GraphPlan {
  const where = `plans[${String(index)}]`
  const ofPlan = pages.filter((page) => page.plan === plan.plan)
  const nodes: GraphNode[] = []
  const drawn = new Set<string>()
  let notShown = 0
  const fits = (): boolean => nodes.length < GRAPH_MAX_NODES_PER_PLAN && nodes.length < room
  const keep = (node: GraphNode): void => {
    if (!fits()) {
      notShown += 1
      return
    }
    nodes.push(node)
    drawn.add(node.id)
  }

  // The plan's closed work first: it is one card, it belongs to no chain, and a
  // reader meets the plan's count above the work that is still open.
  if (plan.doneCount > 0) {
    keep(windowCard(plan.plan, WINDOW_DONE_ID, 'done', windowDoneTitle(plan.doneCount), doneExpand(plan.plan, ofPlan)))
  }
  for (const [at, node] of plan.nodes.entries()) {
    if (drawn.has(node.id)) continue
    keep(windowNode(node, where, at))
  }
  for (const cut of plan.more) {
    const id = `${WINDOW_MORE_PREFIX}${cut.after}`
    keep(windowCard(plan.plan, id, 'more', windowMoreTitle(cut.count), moreExpand(plan.plan, cut, ofPlan)))
  }
  // A page's nodes last, in the order the pages were read and each page in its
  // own order: a page is read after the picture it extends, so what it adds is
  // appended rather than woven in. A page answer is one plan's `plan status`
  // document, so the field a refusal names is that document's `plans[0]`.
  for (const page of ofPlan) {
    for (const [at, node] of page.page.nodes.entries()) {
      if (drawn.has(node.id)) continue
      keep(windowNode(node, 'plans[0]', at))
    }
  }

  const direct = documentEdges(plan, ofPlan, drawn)
  const edges = windowEdges(direct, plan, drawn)
  // A node's `needs` is what the picture draws into it, and it is read from the
  // document's own edges: the cut cards' invented edges are the layout's and are
  // not dependencies a panel may claim a task waits on.
  const needs = new Map<string, string[]>()
  for (const edge of direct) {
    needs.set(edge.to, [...(needs.get(edge.to) ?? []), edge.from])
  }
  return {
    id: plan.plan,
    title: sanitizeText(plan.plan, classOf('plan'), `${where}.plan`),
    stream: plan.plan,
    releases: [],
    nodes: nodes.map((node) => ({ ...node, needs: (needs.get(node.id) ?? []).slice(0, GRAPH_MAX_NEEDS) })),
    edges,
    notShown,
    estimate: null,
  }
}

/** windowEdges is the plan's edges as the picture draws them: the window's own,
 * then each page's, then the invented edge of every cut card that was drawn.
 *
 * The document's direction is the CLI's (`from` is the task, `to` what it
 * needs); the drawing's is the spec's (`from` is what is needed). A page can name
 * a node the picture does not draw -- the plan already had it, or the bound
 * dropped it -- and such an edge is left out rather than drawn to nowhere. */
function windowEdges(direct: readonly GraphEdge[], plan: PlanWindowPlan, drawn: ReadonlySet<string>): GraphEdge[] {
  const edges = [...direct]
  const seen = new Set(edges.map((edge) => `${edge.from}\u0000${edge.to}`))
  for (const cut of plan.more) {
    const card = `${WINDOW_MORE_PREFIX}${cut.after}`
    const key = `${cut.after}\u0000${card}`
    if (!drawn.has(cut.after) || !drawn.has(card) || seen.has(key)) continue
    seen.add(key)
    edges.push({ from: cut.after, to: card, crossRelease: false, critical: false })
  }
  return edges
}

/** documentEdges is the edges the window and its pages carry, that way round,
 * kept where both ends are drawn and never twice. */
function documentEdges(plan: PlanWindowPlan, pages: readonly WindowPage[], drawn: ReadonlySet<string>): GraphEdge[] {
  const edges: GraphEdge[] = []
  const seen = new Set<string>()
  for (const source of [plan, ...pages.map((page) => page.page)]) {
    for (const edge of source.edges) {
      const key = `${edge.to}\u0000${edge.from}`
      if (!drawn.has(edge.from) || !drawn.has(edge.to) || seen.has(key)) continue
      seen.add(key)
      edges.push({ from: edge.to, to: edge.from, crossRelease: false, critical: false })
    }
  }
  return edges
}

/**
 * windowNode is one open task of a window.
 *
 * **It carries none of the full read's per-task facts.** The window document has
 * no mark, stage, run, release, critical path or dependency list for a task
 * (C-WINDOW: the window is the tasks, the edges, the count and the cut points,
 * and nothing a renderer could have derived from the full read), so each of those
 * is empty or `null` here and the card is drawn with its state's word alone. What
 * the window does carry is the task's **state** -- and its own words answer for a
 * stage the document has none of: `stateWords` reads a running task with no stage
 * as `queued`, the one word that is honest for "live, and not in a stage a person
 * watches". A screen that needs a run or a release reads the plan's full document.
 */
function windowNode(node: PlanWindowNode, where: string, at: number): GraphNode {
  const field = `${where}.nodes[${String(at)}]`
  return {
    id: node.id,
    title: cutTitle(sanitizeText(node.title, classOf('title'), `${field}.title`)),
    words: stateWords({ state: node.state, stage: '', mark: '', critical: false }),
    mark: own(''),
    stage: own(''),
    run: own(''),
    prNumber: null,
    critical: false,
    release: '',
    needs: [],
    page: null,
    expand: null,
  }
}

/**
 * windowCard is one of the window's own cards: its title is the count it
 * states -- a plan's closed work (D3533), the work a cut hides (D3545), or the
 * quiet plans the read folded (D3709) -- and nothing else: no state word,
 * because a card that is not a task has no state, and "no state is a colour
 * alone" is a rule about the words there are rather than a word for every box.
 *
 * `expand` is the page behind it, or `null` once there is none: a card whose pages
 * have all been read keeps being drawn -- the count and the cut are the plan's own
 * facts -- and stops being a control.
 */
function windowCard(plan: string, id: string, kind: WindowCardKind, title: string, expand: WindowExpand | null): GraphNode {
  return {
    id,
    title: own(title),
    words: [],
    mark: own(''),
    stage: own(''),
    run: own(''),
    prNumber: null,
    critical: false,
    release: '',
    needs: [],
    page: kind,
    expand,
  }
}

/** windowDoneTitle is the "N done" card's title (D3533): the plan's closed work
 * as one count, never a list. */
function windowDoneTitle(count: number): string {
  return `${String(count)} ${WINDOW_DONE_WORD}`
}

/** windowMoreTitle is a cut card's title (D3545): how much work is hidden beyond
 * the node the chain was cut at. */
function windowMoreTitle(count: number): string {
  return `+${String(count)} ${WINDOW_MORE_WORD}`
}

/** windowQuietTitle is the quiet card's title (D3709): how many dormant plans
 * the read folded and this picture still hides. */
function windowQuietTitle(count: number): string {
  return `${String(count)} ${WINDOW_QUIET_WORD}`
}

/** quietExpand is the request that reads the next folded plan: the folded plans
 * are read one at a time in the read's own order, and this names the first one
 * whose window is not in hand -- or `null` once every one has been read, which
 * takes the card's control away. */
function quietExpand(folded: readonly string[], read: ReadonlyMap<string, PlanWindowPlan>): WindowExpand | null {
  const next = folded.find((plan) => !read.has(plan))
  return next === undefined ? null : { expand: next }
}

/** doneExpand is the request that reads the page behind a plan's "N done" card:
 * the plan's closed work, first page, or the page after the one the last answer
 * carried. `null` when the last page has been read. */
function doneExpand(plan: string, pages: readonly WindowPage[]): WindowExpand | null {
  return nextExpand({ expand: plan }, readPage(pages, null))
}

/** moreExpand is the request that reads the page behind one cut card: the nodes
 * that cut hides, named by the cut point's own `after`, first page or the page
 * after the one the last answer carried. `null` when the last page has been
 * read. */
function moreExpand(plan: string, cut: PlanWindowCut, pages: readonly WindowPage[]): WindowExpand | null {
  return nextExpand({ expand: plan, node: cut.after }, readPage(pages, cut.after))
}

/** readPage is the last page read for one card, or `undefined` while none has
 * been: pages of one card are read one after the other, so the last one's token
 * is the one the next page continues from. */
function readPage(pages: readonly WindowPage[], node: string | null): PlanWindowPlan | undefined {
  let found: PlanWindowPlan | undefined
  for (const page of pages) if (page.node === node) found = page.page
  return found
}

/** nextExpand is a card's next request: its own first page while none has been
 * read, and the token the last answer carried otherwise -- or `null`, which is
 * the contract's "this answer is the last page" and takes the card's control
 * away. */
function nextExpand(request: WindowExpand, read: PlanWindowPlan | undefined): WindowExpand | null {
  if (read === undefined) return request
  if (read.nextPage === null) return null
  return { ...request, page: read.nextPage }
}

// ---------------------------------------------------------------------------
// The coordinator scope (the graph plan's CG10; the contract's §6.22 document)
// ---------------------------------------------------------------------------

/**
 * GRAPH_MAX_SCOPE_NODES bounds the coordinator drawing, for the reason the plan's
 * three bounds exist: the coordinator's view is an installation's whole history,
 * not one checkout's plan, so it is the picture that is bounded and never the
 * document -- everything past the bound is dropped in drawing order and counted
 * in `notShown`, which the screen prints.
 *
 * **The bound is the drawing's, so the figures a silent source keeps count
 * against it too.** The document's own nodes are drawn first, in document order
 * (two reads of one document draw the same picture), and the kept ones after
 * them, in the order the read they came from drew them: a bound that stopped at
 * the document would let the picture grow past it by one row per key a source
 * stopped answering about, which is exactly the case the bound exists for.
 */
export const GRAPH_MAX_SCOPE_NODES = 2000

/** GRAPH_SCOPE_NO_RELEASE names the group a node that names no release is drawn
 * in. It is the console's own word and not a version: a heading drawn as the
 * empty string would be a release nobody can read, and the coordinator's own
 * pull requests and runs carry no release at all. */
export const GRAPH_SCOPE_NO_RELEASE = 'no release'

/** GRAPH_SCOPE_KEPT is the console's own word for a figure that is **kept**: a
 * node the last read drew for a source this document reports as not answering.
 * It is the console's word and not a document's, which is why it is written here
 * rather than read off a source's `state`, and it is drawn beside the figure so
 * that "these are the last figures" is a thing a reader reads instead of a tone
 * they have to notice (H10). */
export const GRAPH_SCOPE_KEPT = 'last read'

/** GRAPH_SCOPE_UNASSIGNED is the console's own word for the group a record task
 * the record draws in no box is put in (D2114) -- a task nobody has placed, and
 * one whose assignment names a release the record no longer holds (D2115). It is
 * what makes such a task visible as unassigned rather than as a task in the
 * wrong box, and it is the console's word because the record has no word for it:
 * nothing is written for a task with no assignment. */
export const GRAPH_SCOPE_UNASSIGNED = 'unassigned'

/** GRAPH_SCOPE_NO_STREAM is the console's own word for the lane of a record node
 * that names no stream -- a dangling id whose plan no document carries, so
 * neither its plan's stream nor a release's is known (D2115). It is the same
 * shape of word `GRAPH_SCOPE_NO_RELEASE` is. */
export const GRAPH_SCOPE_NO_STREAM = 'no stream'

/** GRAPH_SCOPE_FROM_PLAN is the mark drawn beside a task's version (D2114): the
 * version is the **plan's own target** and not a release the record holds it in,
 * and a reader who saw the number alone would take it for one. The document
 * carries the number only for a task the record draws in no box, which is the
 * only place this mark can appear: beside a task inside a box the number would
 * read as the box's own. It is the console's word, in the same two-channel shape
 * every state here has (H10). */
export const GRAPH_SCOPE_FROM_PLAN = 'from the plan'

/** GRAPH_SCOPE_DANGLING is the mark on a node the record holds an assignment or
 * an edge for and no plan document carries (D2115), and on one whose assignment
 * names a release the record does not hold. It is the record's own housekeeping
 * rather than a state of the work, which is why it is drawn as a word beside the
 * task and not as its state. */
export const GRAPH_SCOPE_DANGLING = 'dangling'

/** GRAPH_SCOPE_NEEDS is the word a dependency marker begins with: the tasks this
 * one needs, each spelled as the stream and the box it is in (GV4.1). It is the
 * console's word -- the document's `kind` is `depends_on` and is a relation's
 * name, not a sentence. */
export const GRAPH_SCOPE_NEEDS = 'needs'

/** GRAPH_SCOPE_SEPARATOR joins the two halves of a dependency marker: the stream
 * and the release box the needed task is in. It is one constant so the label and
 * a test spell it the same way. */
export const GRAPH_SCOPE_SEPARATOR = ' · '

/** SOURCE_UP is the one source state that means "the figures beside it are this
 * document's own". Every other word -- `down`, `stale`, `unreadable`, and any
 * word this build has no vocabulary for -- is a source that is not answering
 * now, and the contract deliberately leaves the set open (`schema.ts`): a source
 * is silent, not unknown, and the figures a silent source drew last are what the
 * panel keeps instead of blanking. */
const SOURCE_UP = 'up'

/** ScopeSource is one source of a coordinator read, as the drawing needs it: the
 * source's own name, the state it reported, the reason it gave for it, and the
 * time its figures are worth.
 *
 * H3 is the whole reason these are drawn -- a scope that is down is a state of
 * its own and not an empty scope, and a reader who is not told which of the two
 * they are looking at will read a down source as "nothing is happening". `asOf`
 * is the other half of that state: `stale` says the figures are old, and the
 * stamp says *how* old, which is the one thing a word cannot say. */
export interface ScopeSource {
  readonly source: Sanitized
  readonly state: Sanitized
  readonly reason: Sanitized
  readonly asOf: Sanitized | null
}

/** ScopeNode is one thing a coordinator read drew. `key` is the document's own
 * source-qualified key and is a *key*: this drawing joins on it and never spells
 * it, and nothing here takes it apart -- a local source's name carries a colon of
 * its own (`local:o1`), so splitting on one would invent two sources out of one.
 * Everything else is a `Sanitized` value with the class its wire key declares.
 *
 * `pullRequest` is the node's id **only** for a pull request, drawn as the text
 * it is and with no destination: this document has no number field of its own, so
 * the document's `id` *is* the pull request's number "as that source writes it"
 * (§6.22), which the coordinator spells `acme/widgets#42`.
 *
 * **What a reader sees there is the class's answer and not this module's.** The
 * field goes through `scopeText` like every other one, with the class the wire key
 * `id` declares — `label`, a free-text class (`schema.ts`) — and since D3213
 * (2026-11-21) that class draws the `<owner>/<name>` a coordinator id begins with
 * as the words they are: the repository rule that used to read it as a repository
 * named in prose and mark it is gone, so the row for `acme/widgets#42` draws
 * `acme/widgets#42` whole, digits and all.
 *
 * What this module does decide is that the id is **never cut down to its digits
 * or reformatted**: an id is identity and not prose (D1356), and another source's
 * spelling is not this console's to take apart. No document this console reads
 * names the provider a URL would have to be built from, so there is none to build
 * (design §5.1 rule 2, gap 7). */
export interface ScopeNode {
  readonly key: string
  readonly source: Sanitized
  readonly kind: Sanitized
  readonly title: Sanitized
  readonly repo: Sanitized
  readonly state: Sanitized
  readonly release: string
  readonly pullRequest: Sanitized | null
  /** `origin` is the document's own `source` string, kept **raw** because this
   * module joins on it: the figures a silent source keeps are the previous
   * model's nodes of that same source, and a `Sanitized` value is what a reader
   * is shown rather than what two models are matched by. */
  readonly origin: string
  /** `kept` is the console's own word (`GRAPH_SCOPE_KEPT`) for a figure that is
   * **the last read's** rather than this document's -- the node of a source that
   * answered with nothing this time -- and `null` for a figure this document
   * drew.
   *
   * The mark and its label are one value because they are one fact: a boolean
   * beside the word would be a second thing to keep true, and the drawing would
   * have to decide on its own that a kept row is a row a reader must be told
   * about (H10's rule that no state is a tone alone). */
  readonly kept: Sanitized | null
  /** `plan`, `stream` and `release` are the record's own words about a task
   * (GV4.1) and are **raw**, because this module joins on them: a lane is keyed
   * by the stream, the box a task is drawn in is found by its `release` and the
   * plan is what marks a node as the record's. `plan` is `''` for a node of any
   * other source, which is what keeps a document from a CLI before this member
   * existed drawing exactly the picture it always drew. */
  readonly plan: string
  readonly stream: string
  /** `version` is the plan's own target, drawn beside the task marked
   * `GRAPH_SCOPE_FROM_PLAN` (D2114), and `null` where the artifact named none --
   * or where the record draws the task in a box, since the document carries the
   * number only for a task in no box. */
  readonly version: Sanitized | null
  /** `dangling` is `GRAPH_SCOPE_DANGLING` where the record's own reader calls
   * this task's housekeeping dangling: an assignment or an edge names it and no
   * plan document carries it, or its assignment names a release the record no
   * longer holds (D2115). It is `null` for a task the record is happy with. */
  readonly dangling: Sanitized | null
  /** `needs` is what this task depends on, each one a marker naming the stream
   * and the box the needed task is in (GV4.1). It is empty for a node that is
   * not the record's and for a task nothing depends on, and the marker is what
   * carries a cross-stream or cross-release dependency into a drawing that shows
   * one stream at a time. */
  readonly needs: readonly ScopeNeed[]
}

/** ScopeNeed is one dependency of a record task: the key of the task it needs,
 * which is what the drawing highlights a marker by when either end is selected,
 * whether the two are in different streams, and the sentence the marker spells.
 *
 * The sentence carries the other task's stream and the **name** of its box
 * whatever the two have in common, because the tab a reader is looking at may be
 * the one stream the other task is not in -- a marker that said nothing would be
 * a dependency drawn as nothing at all -- and `cross` is what a rule keys on to
 * set a marker apart, since it is the case a lane drawing cannot show by itself. */
export interface ScopeNeed {
  readonly key: string
  readonly cross: boolean
  readonly label: Sanitized
}

/** ScopeBox is one release box of the project's roadmap record (D2113): the
 * record's own key for it -- the value a task's `release` is -- the name its
 * heading is drawn with, the state the record calls it as a word, and the tasks
 * that have been placed in it, in document order. */
export interface ScopeBox {
  readonly key: string
  readonly heading: Sanitized
  readonly state: Sanitized
  readonly nodes: readonly ScopeNode[]
}

/** ScopeLane is one stream of the record: the boxes in it, in the record's own
 * order (`order`, then the id), and the tasks nobody has placed beside them
 * (D2114). A stream is not a document of its own -- the record's streams are the
 * `stream` members its releases carry -- so a lane exists exactly when a box or
 * a record task names it. */
export interface ScopeLane {
  readonly stream: string
  readonly heading: Sanitized
  readonly boxes: readonly ScopeBox[]
  readonly unassignedHeading: Sanitized
  readonly unassigned: readonly ScopeNode[]
}

/** ScopeRelease is one release's group of nodes: the version as the document
 * wrote it (the key the groups are ordered and identified by) and the heading the
 * drawing spells -- `GRAPH_SCOPE_NO_RELEASE` where the document named none. */
export interface ScopeRelease {
  readonly release: string
  readonly heading: Sanitized
  readonly nodes: readonly ScopeNode[]
}

/** ScopeModel is a coordinator read as plain data: the sources and their states,
 * the nodes grouped by release, and the read's own warnings.
 *
 * `lanes` is the project's roadmap record (GV4.1) and `releases` is everything
 * else the scope drew. The two are kept apart because they are grouped by two
 * different things: a lane is a stream with release boxes in it -- the record's
 * own documents -- while `releases` groups the stored view's pull requests and
 * runs by the release string their repository wrote, which is a version and not
 * a box key. A document that carries neither is a project whose coordinator has
 * written no record and whose repositories name no release, and it draws the
 * sources with nothing under them.
 *
 * `tabs` and `tab` are the stream filter (GV4.1), built from the record's own
 * streams: `tab` is `null` for every lane at once, and both are empty when the
 * document names no stream -- a filter with nothing to filter is a control that
 * cannot change the drawing, which is why this scope drew none before the record
 * existed. */
export interface ScopeModel {
  readonly sources: readonly ScopeSource[]
  readonly releases: readonly ScopeRelease[]
  readonly lanes: readonly ScopeLane[]
  readonly tabs: readonly GraphTabOption[]
  readonly tab: GraphTab
  readonly warnings: readonly Sanitized[]
  readonly notShown: number
}

/** scopeText is one field of a coordinator document through the sanitizer, with
 * the class its own wire key declares. Nothing else in this module may spell a
 * document string. */
function scopeText(value: string, key: string, field: string): Sanitized {
  return sanitizeText(value, classOf(key), field)
}

/**
 * buildScopeModel turns one `fugaro graph --json` view into the drawing's data.
 *
 * **The nodes are grouped twice, by what each one is.** The stored view's own
 * records -- the coordinator's pull requests and runs -- are grouped by the
 * release string their repository wrote, in the order the document listed them,
 * and the group a node that names no release falls into is the last one: the
 * document lists nodes in the order its sources answered, a map keyed by the
 * version keeps exactly that order, and a sort by version would be the console's
 * guess at a version scheme it does not have, with the coordinator's nodes
 * carrying versions from several repositories anyway. The **record's** tasks are
 * drawn in `lanes` instead: a stream, the release boxes in it, and the tasks
 * nobody has placed (GV4.1). The two groupings share nothing -- a lane is keyed
 * by a stream and a box by the record's own key for it, while a group is keyed by
 * a version -- and a node's own `plan` is what decides which of the two draws it.
 *
 * **A lane and its boxes come from the record's own releases, not from the tasks
 * that landed in them** (D2113): a box holding no task is a box a reader sees
 * empty, and a stream whose every box is empty is a lane and a tab of its own
 * rather than a stream the drawing lost. The record's own `order` is what orders
 * a stream's boxes, and not the order the tasks happen to be listed in.
 *
 * **The record's edges are read as markers rather than as lines.** The
 * coordinator's stored view holds none (F17) and needs an engine to place what it
 * had; the record's own edges are between its tasks and are drawn as the word
 * each needing task carries, which is what a picture showing one stream at a time
 * can still say. So this scope asks the layout worker nothing, edges or no edges.
 *
 * **A source that is not up keeps the last figures.** The feed is a stream of
 * whole snapshots, and the commonest thing a later one says about a source is
 * that it is not answering now -- a child that died, a stream that was
 * withdrawn, a scope that has gone unreadable. Blanking those rows would make the
 * panel agree with a source that says nothing, which is precisely the reading H3
 * exists to refuse: a reader must see *the scope is down* beside *what it last
 * said*. So the previous model is handed in, and the nodes of every source this
 * document does not call up are drawn again, marked `kept`.
 *
 * **Only `up` means the document is the source's whole answer.** A source that
 * is up has answered completely, so a node it no longer lists is a node it no
 * longer has, and its row goes -- which is what makes a retired task disappear
 * rather than live on in the panel for ever. Any other state is a source whose
 * answer is partial or absent: a `down` or `unreadable` source reports nothing at
 * all, and a `stale` one reports the sweep it still holds, which is older than
 * the read the console made of it a second ago. So for those the last figures
 * stay, and a key this document **does** carry is not drawn twice -- what a
 * document says about a key is that key's own statement (`listed` below).
 *
 * A source this document does not mention at all is not a source any more, and
 * its figures go with it.
 *
 * **The bound counts the kept figures too**, because it bounds the drawing and
 * not the document: they are drawn after the document's own rows and dropped and
 * counted like them when the bound is already full (`GRAPH_MAX_SCOPE_NODES`).
 */
export function buildScopeModel(view: GraphView, previous: ScopeModel | null = null, tab: GraphTab = null): ScopeModel {
  const sources = view.sources.map((source, at) => ({
    source: scopeText(source.source, 'source', `sources[${String(at)}].source`),
    state: scopeText(source.state, 'state', `sources[${String(at)}].state`),
    reason: scopeText(source.reason, 'reason', `sources[${String(at)}].reason`),
    asOf: asOfText(source.asOf),
  }))

  const drawn: ScopeNode[] = []
  let notShown = 0
  for (const [at, node] of view.nodes.entries()) {
    if (at >= GRAPH_MAX_SCOPE_NODES) {
      notShown += 1
      continue
    }
    drawn.push(scopeNodeOf(node, `nodes[${String(at)}]`))
  }

  const listed = new Set(drawn.map((node) => node.key))
  // The kept figures are drawn inside the same bound as the document's own: the
  // room left is what the document did not use, and a figure with no room is
  // dropped and counted exactly as a node past the bound is. Without this the
  // drawing would grow past GRAPH_MAX_SCOPE_NODES by one row per key a silent
  // source holds while `notShown` still read 0.
  const room = GRAPH_MAX_SCOPE_NODES - drawn.length
  for (const [at, node] of keptFigures(view, previous, listed).entries()) {
    if (at >= room) {
      notShown += 1
      continue
    }
    drawn.push(node)
  }

  // The boxes are in hand before the markers are, because a marker names the
  // **box** the needed task is in and the document's own key for a box is a
  // hash rather than a name a reader could read (D2113).
  const boxes = new Map(view.releases.map((box) => [box.key, box]))

  // The dependencies are attached once every node is in hand, because a marker
  // names the task at the other end of the edge and that task may be drawn after
  // the one that needs it.
  const held = new Map(drawn.map((node) => [node.key, node]))
  const needs = needsOf(view.edges, held, boxes)
  const nodes = drawn.map((node) => {
    const found = needs.get(node.key)
    return found === undefined ? node : { ...node, needs: found }
  })

  const groups = new Map<string, ScopeNode[]>()
  // The record's boxes are the lanes' skeleton (D2113): a lane exists because the
  // record has a release in that stream, so a box nobody has been placed in is
  // drawn empty rather than dropped, and a stream whose every box is empty still
  // draws its lane and its tab.
  const laneBoxes = new Map<string, { box: GraphReleaseBox; nodes: ScopeNode[] }[]>()
  for (const box of recordBoxes(view.releases)) {
    const lane = laneBoxes.get(box.stream)
    const inBox = { box, nodes: [] as ScopeNode[] }
    if (lane === undefined) laneBoxes.set(box.stream, [inBox])
    else lane.push(inBox)
  }
  const loose = new Map<string, ScopeNode[]>()
  for (const node of nodes) {
    // A node that names a plan is the record's (GV4.1): it is drawn in its
    // stream's lane, in its release's box or in the lane's unassigned group. Every
    // other node is the stored view's and is read exactly as it was before the
    // record existed, grouped by the release its repository wrote.
    if (node.plan === '') {
      const group = groups.get(node.release)
      if (group === undefined) groups.set(node.release, [node])
      else group.push(node)
      continue
    }
    const box = node.release === '' ? undefined : boxes.get(node.release)
    // The box's own stream and not the node's: the two agree for a task the
    // record has placed, and the box is what the row is drawn inside.
    const inBox = box === undefined ? undefined : laneBoxes.get(box.stream)?.find((each) => each.box.key === box.key)
    if (inBox !== undefined) {
      inBox.nodes.push(node)
      continue
    }
    // A task whose `release` names no box this document carries is unassigned in
    // its own stream's lane rather than dropped: a box the record dropped between
    // two reads is no reason to lose the task that was in it, and the record
    // marks that task dangling (D2115).
    const lane = loose.get(node.stream)
    if (lane === undefined) loose.set(node.stream, [node])
    else lane.push(node)
  }
  for (const stream of loose.keys()) {
    if (!laneBoxes.has(stream)) laneBoxes.set(stream, [])
  }

  const drawnLanes: ScopeLane[] = [...laneBoxes].map(([stream, inLane]) => ({
    stream,
    heading: streamText(stream),
    boxes: inLane.map((each) => ({
      key: each.box.key,
      heading: scopeText(each.box.name, 'name', 'releases[].name'),
      state: scopeText(each.box.state, 'state', 'releases[].state'),
      nodes: each.nodes,
    })),
    unassignedHeading: own(GRAPH_SCOPE_UNASSIGNED),
    unassigned: loose.get(stream) ?? [],
  }))

  const tabs: GraphTabOption[] =
    drawnLanes.length === 0
      ? []
      : [...drawnLanes.map((lane) => ({ tab: lane.stream, label: lane.heading })), { tab: null, label: own('All') }]
  // A tab the document does carry narrows the drawing to its lane; a tab it does
  // not carry -- a stream the record dropped between two reads -- reads as All,
  // for `buildGraphModel`'s reason: an empty picture would say "nothing here"
  // about a project whose record is full.
  const chosen = tabs.some((option) => option.tab === tab) ? tab : null

  const releases = [...groups].map(([release, held]) => ({
    release,
    heading: release === '' ? own(GRAPH_SCOPE_NO_RELEASE) : scopeText(release, 'release', 'nodes[].release'),
    nodes: held,
  }))

  return {
    sources,
    releases,
    lanes: chosen === null ? drawnLanes : drawnLanes.filter((lane) => lane.stream === chosen),
    tabs,
    tab: chosen,
    warnings: view.warnings.map((warning, at) => scopeText(warning, 'warnings', `warnings[${String(at)}]`)),
    notShown,
  }
}

/** scopeNodeOf is one document node as the drawing's own: every string through
 * the class its wire key declares, the identity read as a key, and the record's
 * members (GV4.1) carried as the words the drawing joins on. */
function scopeNodeOf(node: GraphView['nodes'][number], where: string): ScopeNode {
  return {
    key: node.key,
    source: scopeText(node.source, 'source', `${where}.source`),
    kind: scopeText(node.kind, 'kind', `${where}.kind`),
    title: scopeText(node.title, 'title', `${where}.title`),
    repo: scopeText(node.repo, 'repo', `${where}.repo`),
    state: scopeText(node.state, 'state', `${where}.state`),
    release: node.release,
    // Only a pull request has one: a run's id is a run id and a task's is a
    // task id, and neither is a number a reader opens.
    pullRequest: node.kind === 'pull_request' ? scopeText(node.id, 'id', `${where}.id`) : null,
    origin: node.source,
    kept: null,
    plan: node.plan,
    stream: node.stream,
    version: node.version === '' ? null : scopeText(node.version, 'version', `${where}.version`),
    dangling: node.dangling ? own(GRAPH_SCOPE_DANGLING) : null,
    needs: [],
  }
}

/** streamText is one lane's own name as the drawing spells it: the record's own
 * stream through the `stream` class, or the console's word for a node that names
 * none. */
function streamText(stream: string): Sanitized {
  if (stream === '') return own(GRAPH_SCOPE_NO_STREAM)
  return scopeText(stream, 'stream', 'nodes[].stream')
}

/** recordBoxes is the document's release boxes in the order the record draws them:
 * by the box's own `order` -- its position in its stream, which is the record's
 * number and not a version -- and then by the record's id for it, so two boxes the
 * record gave one order to still draw in one order in two consoles, and never in
 * the order a map happened to iterate in.
 *
 * The stream is the last key rather than the first: `order` is a box's position
 * **in its stream**, so a project whose streams both have a first release orders
 * its lanes by the first box each of them appears as, which is the record's own
 * order and not the console's guess at which stream matters. */
function recordBoxes(releases: readonly GraphReleaseBox[]): GraphReleaseBox[] {
  return [...releases].sort((a, b) => a.order - b.order || compare(a.id, b.id) || compare(a.stream, b.stream))
}

/** needsOf is every record edge as the marker its task's row carries: the edge's
 * two endpoints are the document's own keys, the task is `from` and what it
 * needs is `to` -- the direction the CLI's own edges already carry (§6.22).
 *
 * `boxes` is the document's own release boxes, which is what a marker's second
 * half is read off: a task's `release` is the box's key and the key is a hash, so
 * the name a reader sees comes from the box and never from the task.
 *
 * An edge whose either end is not a record node of this document draws nothing,
 * which is the same rule the graph's own edges follow: the record's dependencies
 * are between its own tasks, and a key a source this document no longer lists is
 * not a marker a reader could act on. */
function needsOf(
  edges: readonly GraphView['edges'][number][],
  nodes: Map<string, ScopeNode>,
  boxes: ReadonlyMap<string, GraphReleaseBox>,
): Map<string, ScopeNeed[]> {
  const out = new Map<string, ScopeNeed[]>()
  for (const edge of edges) {
    const from = nodes.get(edge.from)
    const to = nodes.get(edge.to)
    if (from === undefined || to === undefined) continue
    if (from.plan === '' || to.plan === '') continue
    const need: ScopeNeed = {
      key: to.key,
      cross: from.stream !== to.stream || from.release !== to.release,
      label: needLabel(to, boxes),
    }
    const list = out.get(from.key)
    if (list === undefined) out.set(from.key, [need])
    else list.push(need)
  }
  return out
}

/** needLabel is one dependency as the sentence a marker spells -- "needs CLI ·
 * Camel" (spec §3 addendum) -- with the stream the needed task is in and the
 * **name** of the box it is in, or the console's own word for a task nobody has
 * placed (D2114).
 *
 * The two halves are sanitized one by one and only then joined, so no document
 * string is ever concatenated into a sentence unsanitized; a half that sanitising
 * refused refuses the whole marker, which the drawing shows as the refusal it is
 * rather than as a sentence with a gap in it. */
function needLabel(to: ScopeNode, boxes: ReadonlyMap<string, GraphReleaseBox>): Sanitized {
  const stream = streamText(to.stream)
  const box = to.release === '' ? undefined : boxes.get(to.release)
  const named = box === undefined ? own(GRAPH_SCOPE_UNASSIGNED) : scopeText(box.name, 'name', 'releases[].name')
  if (!stream.ok || !named.ok) {
    return { ok: false, reason: 'a dependency marker names a release this console will not draw' }
  }
  return own(`${GRAPH_SCOPE_NEEDS} ${stream.text}${GRAPH_SCOPE_SEPARATOR}${named.text}`)
}

/**
 * keptFigures is the previous read's nodes for every source this document does
 * not call up, in the order the previous read drew them, marked `kept`.
 *
 * `listed` is every key this document answered with, and it is what keeps a node
 * a document still carries from being drawn twice: a source that is not up may
 * still answer with figures of its own -- a `stale` one does -- and the
 * document's row for that key is the statement to draw, kept ones being the ones
 * the document says nothing about. Without it the same key would be drawn twice,
 * once as the document's and once as the last read's.
 *
 * A figure the read before this one already kept is kept again -- the source is
 * still not up, so the last figures are still the last figures -- and the walk
 * carries it forward rather than letting a second quiet snapshot drop it.
 */
function keptFigures(view: GraphView, previous: ScopeModel | null, listed: ReadonlySet<string>): readonly ScopeNode[] {
  if (previous === null) return []
  const quiet = new Set<string>()
  for (const source of view.sources) {
    if (source.state !== SOURCE_UP) quiet.add(source.source)
  }
  if (quiet.size === 0) return []
  const nodes: ScopeNode[] = []
  // Both groupings, because a figure this scope drew may be a record task in a
  // lane or a stored-view record in a release group (GV4.1), and the rule is
  // about the source that stopped answering rather than about which of the two
  // drew the row.
  const drawn = [
    ...previous.releases.flatMap((release) => release.nodes),
    ...previous.lanes.flatMap((lane) => [
      ...lane.boxes.flatMap((box) => box.nodes),
      ...lane.unassigned,
    ]),
  ]
  for (const node of drawn) {
    if (quiet.has(node.origin) && !listed.has(node.key)) nodes.push({ ...node, kept: own(GRAPH_SCOPE_KEPT) })
  }
  return nodes
}

/**
 * asOfText is a source's own stamp as the drawing spells it: the console's
 * "as of HH:MM", or `null` where the source named no time of its own.
 *
 * **A source that names none is drawn with no cell at all, and never with a
 * time.** `as_of` being null is "the source does not say" (`schema.ts`), which is
 * not "now", and the one-shot read's coordinator scope is exactly the case that
 * sends null: a clock drawn there would be a time the console made up, and the
 * whole point of the stamp is that a reader can trust it. The wording and the
 * clock are `section.ts`'s, so this line and a cached section's stamp read the
 * same -- the coordinator's sources are cached figures on the other side of a
 * child process, and a second spelling of "as of" would be a second reading of
 * one fact.
 */
function asOfText(asOf: string | null): Sanitized | null {
  if (asOf === null) return null
  return own(`${STAMP_LEAD} ${stampOf(Date.parse(asOf))}`)
}
