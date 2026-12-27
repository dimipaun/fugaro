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

/** The box of a card with no run, pull request or mark to draw (every card of a
 * window): two lines of title and the state's word. */
export const GRAPH_COMPACT_WIDTH = 208
export const GRAPH_COMPACT_HEIGHT = 58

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
