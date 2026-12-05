// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The plan window: the document `fugaro plan status --window --json` prints and
// a paged `--expand` read returns, the decoder this console reads it through,
// and the argv grammar every word of it is held to
// (`docs/console-fixes-late-nov/contract-window.md`, task C-WINDOW; D3533,
// D3534, D3545, A3).
//
// **Why the window is a read of its own.** The graph screen never finished
// loading because the read behind it shipped every task of every plan, closed
// ones included, and the renderer was left to cut the picture down (spec §2). The
// cut is computed in the CLI instead: `--window` answers every plan's open work,
// one "N done" node per plan (D3533) and a lazy page behind each cut point
// (D3545), which is why this module carries a paged request and not only a
// document.
//
// **The three things a consumer of this module may rely on.**
//
//   - **a window's own nodes are open work.** `state` is one of
//     `PLAN_STATES`'s six words, and the nodes a `--window` read draws carry the
//     four open ones: `running`, `blocked`, `ready` and `not-started`, the
//     mapping A3 fixes. A closed task is not drawn at all — a cancelled one
//     counts in `doneCount` (A3) and is drawn only on a page of the done node.
//   - **`doneCount` and `more` are the plan's own facts.** Both are repeated
//     unchanged on every page of an expand, so paging never moves the "N done"
//     count and never drops a "+N more" node.
//   - **a page is continued by `nextPage` alone.** The token is opaque: nobody
//     parses it, and it is passed back with the same `expand` and `node` words
//     that answered with it. `null` (or absent, which is the same fact) is the
//     last page.
//
// Nothing here reads a byte of the wire: no `node:`, no `electron`, no I/O of
// its own. `src/shared/` is loaded by the renderer, and `sanitize.test.ts` scans
// the directory to keep it that way.

import { PLAN_STATES } from './schema'
import type { Decoded, PlanState, SchemaRefusal, SchemaRefusalName, Skew } from './schema'

// ---------------------------------------------------------------------------
// The argv words.
//
// These three are the whole of what may reach a spawned child — the words come
// from a renderer and are checked **before any `fugaro` is spawned** (RW), so a
// plan or a node word is never a path and never an argument a shell would read
// as one: the plan word is the ids the read discovered and nothing else, and a
// word outside its pattern is refused rather than joined anywhere.
// ---------------------------------------------------------------------------

/** PLAN_WINDOW_PLAN_RE is the plan word: one or more `[a-z0-9][a-z0-9-]*`
 * segments joined by `/`, which is what `plan.IDFromPath` gives a plan
 * (`internal/plan/read.go`). No segment is empty, so there is no `..`, no
 * leading `/` and no `//`, and no segment starts with `-`: a word this matches
 * cannot be read as an option or walk out of the plans the read found. */
export const PLAN_WINDOW_PLAN_RE = /^[a-z0-9][a-z0-9-]*(?:\/[a-z0-9][a-z0-9-]*)*$/

/** PLAN_WINDOW_NODE_RE is the node word: one element of a plan task id, the rule
 * the launcher already applies to `--plan-task` (`task.PlanTaskElemRE`,
 * `internal/task/task.go`). Every id a launch could have been named is one this
 * read can be asked to page; a node word carries no `/` of its own, which is why
 * the plan and the node are two words rather than one `<plan>/<node>`. */
export const PLAN_WINDOW_NODE_RE = /^[A-Za-z0-9][A-Za-z0-9._-]*$/

/** PLAN_WINDOW_PAGE_RE is the page token: opaque, at most 256 characters of the
 * URL-safe base64 alphabet and `=`. Nothing here reads what a token says — it is
 * minted by `plan status` and handed back — so the pattern is the whole of what
 * a reader may assume about it. */
export const PLAN_WINDOW_PAGE_RE = /^[A-Za-z0-9_=]{1,256}$/

/**
 * PlanWindowRequest is the argument the preload's own `planStatus` carries, and
 * it is a union rather than four optional members because the two reads are
 * alternatives: a request asks for the window of every plan, or for one page of
 * one plan.
 *
 * `node` and `page` belong to an expand. `node` names the cut point to page —
 * the `after` of one of the plan's `more` entries, or nothing for the done page
 * itself — and `page` is the `nextPage` a previous answer carried. Naming a
 * `node` and a `page` together is refused by the read rather than merged here: a
 * token belongs to the cut point it was minted for.
 */
export type PlanWindowRequest =
  | { readonly window: true }
  | { readonly expand: string; readonly node?: string; readonly page?: string }

/**
 * planWindowRequestProblem is the grammar of a request, in one place: `''` when
 * the request is one this module's patterns admit, and one line naming the word
 * it refuses otherwise. RW calls it before it spawns anything, so a word that
 * reaches a child is a word this function passed.
 *
 * The request is read as **data and not as a type**: it arrives over IPC, where a
 * renderer's own typing is not evidence, so every member is checked here rather
 * than trusted from `PlanWindowRequest`. A member this function does not know is
 * ignored, like every unknown key in this module — and that is what admits the
 * plain read: `plan status --json` with `all` and `noMerges` and none of this
 * module's four words is the request the surface has always carried, and there is
 * nothing in this grammar to refuse about it.
 */
export function planWindowRequestProblem(request: unknown): string {
  if (request === null || typeof request !== 'object' || Array.isArray(request)) {
    return 'the request is not an object'
  }
  const fields = request as Record<string, unknown>
  const window = fields['window']
  const expand = fields['expand']
  const asks = window !== undefined && window !== null
  const expands = expand !== undefined && expand !== null
  if (asks && expands) return 'the request names both a window and an expand'
  const node = fields['node']
  const page = fields['page']
  const pages = node !== undefined && node !== null
  const continues = page !== undefined && page !== null
  if (!asks && !expands) {
    if (pages) return 'a node is carried only by an expand'
    if (continues) return 'a page is carried only by an expand'
    return ''
  }
  if (asks) {
    if (window !== true) return 'window is not true'
    if (pages) return 'a node is carried only by an expand'
    if (continues) return 'a page is carried only by an expand'
    return ''
  }
  if (typeof expand !== 'string' || !PLAN_WINDOW_PLAN_RE.test(expand)) {
    return 'the plan to expand is not a plan id'
  }
  if (pages && (typeof node !== 'string' || !PLAN_WINDOW_NODE_RE.test(node))) {
    return 'the node to page is not a task id'
  }
  if (continues && (typeof page !== 'string' || !PLAN_WINDOW_PAGE_RE.test(page))) {
    return 'the page token is not well formed'
  }
  return ''
}

// ---------------------------------------------------------------------------
// The document.
// ---------------------------------------------------------------------------

/** PlanWindowNode is one task the graph draws: the plan's own id and title, and
 * the state word its colour comes from. The renderer applies no rule of its own
 * to `state` — a word this build does not know is a node it could not colour,
 * which is why the decoder refuses one. */
export interface PlanWindowNode {
  readonly id: string
  readonly state: PlanState
  readonly title: string
}

/** PlanWindowEdge is one dependency between two drawn nodes: `from` is the task
 * and `to` is what it needs, the direction the CLI's wire edges already carry
 * (contract §6.22). Both ends are ids of the plan's `nodes` — an edge with an
 * end outside the window is not drawable, and it is refused rather than dropped,
 * because a graph missing an edge is a graph that says a task has no
 * dependencies. */
export interface PlanWindowEdge {
  readonly from: string
  readonly to: string
}

/** PlanWindowCut is one "+N more" node: the drawn node an open chain was cut
 * after, and how many nodes that cut hides. `count` is never 0 — a cut that
 * hides nothing is not a cut point. */
export interface PlanWindowCut {
  readonly after: string
  readonly count: number
}

/** PlanWindowPlan is one plan's window, or one page of it. */
export interface PlanWindowPlan {
  readonly plan: string
  readonly nodes: readonly PlanWindowNode[]
  readonly edges: readonly PlanWindowEdge[]
  readonly doneCount: number
  readonly more: readonly PlanWindowCut[]
  /** the token that reads the page after this one, `null` when this answer is
   * the last page — and `null` on a `--window` read, which is never paged. */
  readonly nextPage: string | null
}

/** PlanWindowQuiet is the one "N quiet plans" node (D3709): the dormant plans —
 * a plan with no running or ready task and no run in 14 days — folded out of
 * `plans` and into a count a screen expands on demand. `plans` is what the
 * expander reads one at a time, and its length is `count`. */
export interface PlanWindowQuiet {
  readonly count: number
  readonly plans: readonly string[]
}

/** PlanWindowDocument is the whole read: every plan a `--window` asked for, or
 * the one plan an `--expand` asked for, the read's own warning lines, and — on
 * a `--window` read that folded dormant plans — the one quiet node. `quiet` is
 * **absent** when the read folded none, so a document from a CLI without it (or
 * one that found no quiet plan) draws exactly as it always has. */
export interface PlanWindowDocument {
  readonly plans: readonly PlanWindowPlan[]
  readonly warnings: readonly string[]
  readonly quiet?: PlanWindowQuiet
}

// ---------------------------------------------------------------------------
// The decoder.
//
// The refusal vocabulary and the field paths are `schema.ts`'s own
// (`console/docs/json-contract.md` §6.22's siblings), so a skew banner and a
// test read this document exactly as they read every other one. Two readings are
// worth naming:
//
//   - **an edge end that names no drawn node is `unknown-value`.** The set of a
//     plan's node ids is a closed set a document's edges are held to (a cut's
//     `after` is the window's node, which an expand page does not redraw),
//     exactly as `plans[].nodes[].state` is held to `PLAN_STATES`; the same
//     argument `schema.ts`'s `planNeedsAt` makes for refusing an empty id, which
//     is that an edge silently never drawn reads as a task with no dependencies.
//   - **a node id carried twice is `wrong-shape`.** A plan's `nodes` is a set of
//     ids; two nodes under one id are two nodes a renderer cannot tell apart, so
//     the document is not the shape this door admits.
//
// The spelling of a plan id and of a node id is **not** checked here. They are a
// plan's own names — text out of a repository's artifact, the way a task's title
// is — and a window that vanished whole because one task id carried a character
// the argv grammar does not take would hide a graph to protect a control. What
// that grammar governs is the argv, where a word is checked before a spawn
// (`planWindowRequestProblem`); the fixture's own ids are held to the node
// word's pattern in `planwindow.test.ts`, which is where "every id this document
// carries is one `--node` can name" is pinned.
// ---------------------------------------------------------------------------

/** Refusal is thrown inside this module and caught at its one door. Nothing else
 * in the console ever sees it — the door returns `Decoded`. */
class Refusal extends Error {
  constructor(readonly refusal: SchemaRefusal) {
    super(`${refusal.where}: ${refusal.field} is ${refusal.name}`)
  }
}

function refuse(name: SchemaRefusalName, field: string, where: string): never {
  throw new Refusal({ name, field, where })
}

function skewFor(refusal: SchemaRefusal): Skew {
  return {
    name: 'skew',
    because: `${refusal.where} is not one the console reads: ${refusal.field} is ${refusal.name}`,
    refusal,
  }
}

function at<T>(where: string, decode: () => T): Decoded<T> {
  try {
    return { ok: true, value: decode() }
  } catch (error) {
    if (error instanceof Refusal) return { ok: false, skew: skewFor(error.refusal) }
    throw error
  }
}

/** objectAt is a value that must be a JSON object. */
function objectAt(raw: unknown, field: string, where: string): Record<string, unknown> {
  if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) {
    return refuse('not-an-object', field, where)
  }
  return raw as Record<string, unknown>
}

/** memberAt is a key the shape requires: absent, and the document is refused by
 * the field's own name. */
function memberAt(raw: Record<string, unknown>, key: string, field: string, where: string): unknown {
  if (!(key in raw)) return refuse('missing', field === '' ? key : `${field}.${key}`, where)
  return raw[key]
}

function stringAt(raw: unknown, field: string, where: string): string {
  if (typeof raw !== 'string') return refuse('not-a-string', field, where)
  return raw
}

function arrayAt(raw: unknown, field: string, where: string): readonly unknown[] {
  if (!Array.isArray(raw)) return refuse('not-an-array', field, where)
  return raw
}

function intAt(raw: unknown, field: string, where: string): number {
  if (typeof raw !== 'number' || !Number.isInteger(raw)) return refuse('not-a-number', field, where)
  return raw
}

/** planWindowStateAt is the closed word, refused by name when it is not one of
 * the six: a screen colours a node from this value and applies no rule of its
 * own, so a word this build does not know is a node it cannot draw. */
function planWindowStateAt(raw: unknown, field: string, where: string): PlanState {
  const state = stringAt(raw, field, where)
  const known = PLAN_STATES.find((candidate) => candidate === state)
  if (known === undefined) return refuse('unknown-value', field, where)
  return known
}

/** nodeIdAt is an id of the plan's own `nodes`: a non-empty string, carried by
 * the list this document holds. An empty id is refused as `planNeedsAt` refuses
 * one — nothing could name it — and an id the window does not carry is
 * `unknown-value`, because the ids of one plan's nodes are the closed set every
 * edge end belongs to. */
function nodeIdAt(raw: unknown, field: string, where: string, ids: ReadonlySet<string>): string {
  const id = stringAt(raw, field, where)
  if (id === '') return refuse('not-a-string', field, where)
  if (!ids.has(id)) return refuse('unknown-value', field, where)
  return id
}

function windowNodeAt(raw: unknown, index: number, plan: string, where: string): PlanWindowNode {
  const field = `${plan}.nodes[${String(index)}]`
  const node = objectAt(raw, field, where)
  const id = stringAt(memberAt(node, 'id', field, where), `${field}.id`, where)
  return {
    id: id === '' ? refuse('not-a-string', `${field}.id`, where) : id,
    state: planWindowStateAt(memberAt(node, 'state', field, where), `${field}.state`, where),
    title: stringAt(memberAt(node, 'title', field, where), `${field}.title`, where),
  }
}

function windowEdgeAt(raw: unknown, index: number, plan: string, where: string, ids: ReadonlySet<string>): PlanWindowEdge {
  const field = `${plan}.edges[${String(index)}]`
  const edge = objectAt(raw, field, where)
  return {
    from: nodeIdAt(memberAt(edge, 'from', field, where), `${field}.from`, where, ids),
    to: nodeIdAt(memberAt(edge, 'to', field, where), `${field}.to`, where, ids),
  }
}

/** cutAfterAt is the node a cut sits after. It is a node of the window, which an
 * expand page repeats without drawing (the page's own nodes are the hidden or
 * the closed ones), so it is read as a word and not looked up in `nodes`. */
function cutAfterAt(raw: unknown, field: string, where: string): string {
  const id = stringAt(raw, field, where)
  return id === '' ? refuse('not-a-string', field, where) : id
}

function windowCutAt(raw: unknown, index: number, plan: string, where: string): PlanWindowCut {
  const field = `${plan}.more[${String(index)}]`
  const cut = objectAt(raw, field, where)
  const count = intAt(memberAt(cut, 'count', field, where), `${field}.count`, where)
  return {
    after: cutAfterAt(memberAt(cut, 'after', field, where), `${field}.after`, where),
    count: count < 1 ? refuse('not-a-number', `${field}.count`, where) : count,
  }
}

/** windowPageAt is a plan's `next_page`, or the document's own when the plan
 * carries none (`plan.WindowDoc` writes it at the top of an expand answer, whose
 * one plan it belongs to): absent and `null` both mean this answer
 * is the last page — a `--window` read never carries the key at all — and a
 * string outside the token's grammar is a page nobody could read back. */
function windowPageAt(plan: Record<string, unknown>, field: string, where: string, document: Record<string, unknown>): string | null {
  const value = plan['next_page'] ?? document['next_page']
  if (value === undefined || value === null) return null
  const token = stringAt(value, `${field}.next_page`, where)
  if (!PLAN_WINDOW_PAGE_RE.test(token)) return refuse('unknown-value', `${field}.next_page`, where)
  return token
}

function windowPlanAt(raw: unknown, index: number, where: string, document: Record<string, unknown>): PlanWindowPlan {
  const field = `plans[${String(index)}]`
  const plan = objectAt(raw, field, where)
  const nodes = arrayAt(memberAt(plan, 'nodes', field, where), `${field}.nodes`, where).map((item, at_) =>
    windowNodeAt(item, at_, field, where),
  )
  const ids = new Set<string>()
  nodes.forEach((node, at_) => {
    if (ids.has(node.id)) refuse('wrong-shape', `${field}.nodes[${String(at_)}].id`, where)
    ids.add(node.id)
  })
  const doneCount = intAt(memberAt(plan, 'done_count', field, where), `${field}.done_count`, where)
  return {
    plan: stringAt(memberAt(plan, 'plan', field, where), `${field}.plan`, where),
    nodes,
    edges: arrayAt(memberAt(plan, 'edges', field, where), `${field}.edges`, where).map((item, at_) =>
      windowEdgeAt(item, at_, field, where, ids),
    ),
    doneCount: doneCount < 0 ? refuse('not-a-number', `${field}.done_count`, where) : doneCount,
    more: arrayAt(memberAt(plan, 'more', field, where), `${field}.more`, where).map((item, at_) =>
      windowCutAt(item, at_, field, where),
    ),
    nextPage: windowPageAt(plan, field, where, document),
  }
}

/** windowQuietAt is the document's one quiet node, or `undefined` when the read
 * carried none. Absent and `null` are the same fact — no plan was folded — so a
 * CLI that found no quiet plan and one that omits the member read alike, and the
 * screen draws its window without the node. A `quiet` that is present and is not
 * the shape is refused by name, the way every known member is. */
function windowQuietAt(document: Record<string, unknown>, where: string): PlanWindowQuiet | undefined {
  const raw = document['quiet']
  if (raw === undefined || raw === null) return undefined
  const quiet = objectAt(raw, 'quiet', where)
  const count = intAt(memberAt(quiet, 'count', 'quiet', where), 'quiet.count', where)
  if (count < 1) return refuse('not-a-number', 'quiet.count', where)
  return {
    count,
    plans: arrayAt(memberAt(quiet, 'plans', 'quiet', where), 'quiet.plans', where).map((item, index) => {
      const plan = stringAt(item, `quiet.plans[${String(index)}]`, where)
      return plan === '' ? refuse('not-a-string', `quiet.plans[${String(index)}]`, where) : plan
    }),
  }
}

function windowAt(document: Record<string, unknown>, where: string): PlanWindowDocument {
  const quiet = windowQuietAt(document, where)
  return {
    plans: arrayAt(memberAt(document, 'plans', '', where), 'plans', where).map((item, index) =>
      windowPlanAt(item, index, where, document),
    ),
    warnings: arrayAt(memberAt(document, 'warnings', '', where), 'warnings', where).map((item, index) =>
      stringAt(item, `warnings[${String(index)}]`, where),
    ),
    ...(quiet === undefined ? {} : { quiet }),
  }
}

/**
 * decodePlanWindow admits the window document and nothing else: `plans` and
 * `warnings` are required, every plan's `nodes`, `edges`, `done_count` and `more`
 * are required, and `next_page` is optional. A member this build does not know is
 * **skipped**, never refused — a document from a newer CLI has to draw in an
 * older console ("Independent components ignore what they do not know",
 * `CLAUDE.md`) — while a member it knows and cannot read is refused by name.
 *
 * It is a door of its own rather than a second shape of `decodePlanStatus` for
 * the reason every door in `schema.ts` is: the two documents share no marker, so
 * a plan status document handed here is refused for the keys it is missing and
 * this document handed to that door is refused as an unknown shape. Neither is
 * read as the other.
 */
export function decodePlanWindow(raw: unknown, where = 'the plan window document'): Decoded<PlanWindowDocument> {
  return at(where, () => windowAt(objectAt(raw, 'the document', where), where))
}
