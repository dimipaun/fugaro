// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The window contract against itself: the document, the decoder, the argv
// grammar and the schema (`docs/console-fixes-late-nov/contract-window.md`, task
// C-WINDOW; D3533, D3534, D3545).
//
// `test/fixtures/plan-window.json` is the hand-written stub the contract names,
// and five things are held over it:
//
//   - **the round trip.** `decodePlanWindow` over the fixture is a deep equal to
//     the document written out in this file by hand, so the decoder is not
//     merely accepting the file: it is reading every member of it, at the value
//     the file carries.
//   - **the fixture fits the schema.** `schemas/plan-window.schema.json` is what
//     GW2b's Go test validates the real `--window` output against
//     (`santhosh-tekuri/jsonschema`), so the console's stub and the CLI's output
//     are held to one document rather than to two recollections of one. This
//     package has no JSON-Schema library and a dependency is not added without
//     asking, so `fitsSchema` below walks the schema's own keywords -- and
//     **throws on a keyword it does not implement**, so the schema cannot grow a
//     constraint this test would silently skip. The planted violations prove the
//     walk can refuse.
//   - **a window read is never paged.** The fixture carries no `next_page` at
//     all, which is what the contract says a `--window` answer looks like.
//   - **every id in it is one `--node` can name.** The decoder deliberately does
//     not hold a plan's own ids to the argv grammar (a window that vanished whole
//     over one odd id would hide a graph to protect a control), so the pin lives
//     here, over the tree's own plans: every node id of the fixture matches
//     `PLAN_WINDOW_NODE_RE`, and every plan id `PLAN_WINDOW_PLAN_RE`.
//   - **the grammar refuses what it must.** RW is the last gate before a child is
//     spawned, so what it admits is asserted here: a nested plan id is admitted,
//     `..` and a leading `-` are not, and a page token is a page token and
//     nothing else.

import { readFileSync } from 'node:fs'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

import { PLAN_STATES } from '../../src/shared/schema'
import {
  PLAN_WINDOW_NODE_RE,
  PLAN_WINDOW_PAGE_RE,
  PLAN_WINDOW_PLAN_RE,
  decodePlanWindow,
  planWindowRequestProblem,
} from '../../src/shared/planwindow'
import type { PlanWindowDocument, PlanWindowPlan } from '../../src/shared/planwindow'

const RAW: unknown = JSON.parse(readFileSync(join('test', 'fixtures', 'plan-window.json'), 'utf8'))

/** SCHEMA is the repository's own file, read as bytes rather than restated: a
 * schema that moved a bound and a test that kept the old one is exactly the
 * drift these assertions exist to catch (`new-ops.test.ts` reads
 * `setup-answers.schema.json` the same way). */
const SCHEMA = JSON.parse(
  readFileSync(new URL('../../../schemas/plan-window.schema.json', import.meta.url), 'utf8'),
) as SchemaNode

/** EXPECTED is the fixture, written out as the types say it is. It is typed
 * `PlanWindowDocument`, so a member the types gain without the fixture gaining
 * it -- or a member row the decoder stops reading -- is a compile error here
 * before it is a mismatch below. */
const EXPECTED: PlanWindowDocument = {
  plans: [
    {
      plan: 'console-fixes-late-nov',
      nodes: [
        { id: 'C-WINDOW', state: 'running', title: 'The window contract' },
        { id: 'GW2a', state: 'ready', title: 'The window computed' },
        { id: 'GW1b', state: 'running', title: 'plan status reads per plan' },
        { id: 'GW2b', state: 'blocked', title: 'plan status --window and --expand' },
        { id: 'GW3', state: 'blocked', title: 'The graph draws the window' },
        { id: 'RW', state: 'blocked', title: "The window's allow-list rows" },
        { id: 'I-WINDOW', state: 'not-started', title: 'The window wired in' },
      ],
      edges: [
        { from: 'GW2b', to: 'GW2a' },
        { from: 'GW2b', to: 'GW1b' },
        { from: 'GW3', to: 'C-WINDOW' },
        { from: 'RW', to: 'C-WINDOW' },
        { from: 'I-WINDOW', to: 'C-WINDOW' },
        { from: 'I-WINDOW', to: 'GW2b' },
        { from: 'I-WINDOW', to: 'GW3' },
        { from: 'I-WINDOW', to: 'RW' },
      ],
      doneCount: 7,
      more: [
        { after: 'GW2b', count: 4 },
        { after: 'I-WINDOW', count: 2 },
      ],
      nextPage: null,
    },
    {
      plan: 'plans/2026-10-01-example-graph',
      nodes: [],
      edges: [],
      doneCount: 12,
      more: [],
      nextPage: null,
    },
  ],
  warnings: ['docs/secrets-brokering/implementation-plan.md could not be read: its tasks are not listed'],
  quiet: {
    count: 3,
    plans: ['plans/2026-08-01-abandoned', 'legacy-console', 'secrets-brokering/image-secrets'],
  },
}

/** PAGE is the same plan as the fixture's first one, answered one page at a time:
 * the done node's own tasks (a merged one and a cancelled one, which A3 counts in
 * `done_count` and still spells with its own word) and the token that reads the
 * page after this one. */
const PAGE: unknown = {
  plans: [
    {
      plan: 'console-fixes-late-nov',
      nodes: [
        { id: 'GW1a', state: 'done', title: 'A per-plan index query' },
        { id: 'GW1c', state: 'cancelled', title: 'The per-plan composite index' },
      ],
      edges: [],
      done_count: 7,
      more: [{ after: 'GW2b', count: 4 }],
      next_page: 'cGFnZS0y',
    },
  ],
  warnings: [],
}

function clone(): Record<string, unknown> {
  return structuredClone(RAW) as Record<string, unknown>
}

/** plansOf is the raw document's `plans`, as a mutable copy's own. */
function plansOf(document: Record<string, unknown>): Record<string, unknown>[] {
  return document['plans'] as Record<string, unknown>[]
}

function planOf(document: Record<string, unknown>, index = 0): Record<string, unknown> {
  const plan = plansOf(document)[index]
  if (plan === undefined) throw new Error(`the fixture carries no plan ${String(index)}`)
  return plan
}

function nodesOf(plan: Record<string, unknown>): Record<string, unknown>[] {
  return plan['nodes'] as Record<string, unknown>[]
}

function refusal(document: unknown): string {
  const decoded = decodePlanWindow(document)
  if (decoded.ok) throw new Error('the document was admitted')
  const { field, name } = decoded.skew.refusal
  return `${field}: ${name}`
}

function admitted(document: unknown): PlanWindowDocument {
  const decoded = decodePlanWindow(document)
  if (!decoded.ok) throw new Error(`the document was refused: ${decoded.skew.because}`)
  return decoded.value
}

function documentPlan(document: PlanWindowDocument, index = 0): PlanWindowPlan {
  const plan = document.plans[index]
  if (plan === undefined) throw new Error(`the document carries no plan ${String(index)}`)
  return plan
}

describe('the window document', () => {
  it('decodes the fixture to the document written out by hand', () => {
    expect(admitted(RAW)).toEqual(EXPECTED)
  })

  it('carries no next page: a window read is never paged', () => {
    for (const plan of plansOf(clone())) {
      expect(Object.keys(plan)).toEqual(['plan', 'nodes', 'edges', 'done_count', 'more'])
    }
    expect(admitted(RAW).plans.map((plan) => plan.nextPage)).toEqual([null, null])
  })

  it('draws open work, and the plan with nothing open is its done count alone', () => {
    const document = admitted(RAW)
    const open = documentPlan(document)
    const closed = documentPlan(document, 1)
    for (const node of open.nodes) expect(['done', 'cancelled']).not.toContain(node.state)
    // A plan whose every task is closed has no drawn node at all: what a screen
    // draws for it is the one "N done" node (D3533), which is a count and not a
    // list, so a node here would be a task the plan does not have.
    expect(closed.nodes).toEqual([])
    expect(closed.edges).toEqual([])
    expect(closed.doneCount).toBeGreaterThan(0)
  })

  it('reads every edge and every cut point against the nodes the plan draws', () => {
    for (const plan of admitted(RAW).plans) {
      const drawn = plan.nodes.map((node) => node.id)
      for (const edge of plan.edges) {
        expect(drawn, `an edge end of ${plan.plan} is not drawn`).toContain(edge.from)
        expect(drawn, `an edge end of ${plan.plan} is not drawn`).toContain(edge.to)
      }
      for (const cut of plan.more) {
        expect(drawn, `a cut point of ${plan.plan} is not drawn`).toContain(cut.after)
        expect(cut.count, `a cut of ${plan.plan} hides nothing`).toBeGreaterThan(0)
      }
    }
  })

  it('reads an expansion page, and its token is carried back whole', () => {
    const page = documentPlan(admitted(PAGE))
    expect(page.nextPage).toBe('cGFnZS0y')
    expect(page.nodes.map((node) => node.state)).toEqual(['done', 'cancelled'])
    // The plan's own facts do not move with the page: the same plan's window says
    // 7 closed and one cut point after GW2b, and so does this page.
    expect(page.doneCount).toBe(documentPlan(EXPECTED).doneCount)
    expect(page.more).toEqual([{ after: 'GW2b', count: 4 }])
  })

  it('reads the one quiet node, and admits a document that folds nothing', () => {
    expect(admitted(RAW).quiet).toEqual({
      count: 3,
      plans: ['plans/2026-08-01-abandoned', 'legacy-console', 'secrets-brokering/image-secrets'],
    })
    // A read that found no quiet plan omits the member (D3709), and a read whose
    // CLI predates it carries none either: both draw the window without the node.
    const older = clone()
    delete older['quiet']
    expect(admitted(older).quiet).toBeUndefined()
    const nulled = clone()
    nulled['quiet'] = null
    expect(admitted(nulled).quiet).toBeUndefined()
  })

  it('reads the last page, whether the token is null or absent', () => {
    const nulled = structuredClone(PAGE) as Record<string, unknown>
    planOf(nulled)['next_page'] = null
    expect(documentPlan(admitted(nulled)).nextPage).toBeNull()
    const dropped = structuredClone(PAGE) as Record<string, unknown>
    delete planOf(dropped)['next_page']
    expect(documentPlan(admitted(dropped)).nextPage).toBeNull()
  })

  it('skips a member it does not know, at every level', () => {
    // A newer CLI's member is a member this build has not read, not a document
    // it refuses: the window has to draw in an older console
    // ("Independent components ignore what they do not know").
    const document = clone()
    document['total'] = 3
    planOf(document)['future'] = { anything: true }
    nodesOf(planOf(document))[0]!['estimate'] = { hours: 2 }
    expect(admitted(document)).toEqual(EXPECTED)
  })

  it('refuses a document that is not the shape, by field and by name', () => {
    const cases: readonly (readonly [string, (document: Record<string, unknown>) => void])[] = [
      ['plans: missing', (document) => delete document['plans']],
      ['plans: not-an-array', (document) => (document['plans'] = {})],
      ['warnings: not-an-array', (document) => (document['warnings'] = 'none')],
      ['warnings[0]: not-a-string', (document) => (document['warnings'] = [7])],
      ['plans[0]: not-an-object', (document) => (document['plans'] = ['x'])],
      ['plans[0].plan: missing', (document) => delete planOf(document)['plan']],
      ['plans[0].done_count: missing', (document) => delete planOf(document)['done_count']],
      ['plans[0].done_count: not-a-number', (document) => (planOf(document)['done_count'] = 1.5)],
      ['plans[0].done_count: not-a-number', (document) => (planOf(document)['done_count'] = -1)],
      ['plans[0].nodes[1].state: unknown-value', (document) => (nodesOf(planOf(document))[1]!['state'] = 'green')],
      ['plans[0].nodes[1].title: missing', (document) => delete nodesOf(planOf(document))[1]!['title']],
      ['plans[0].nodes[1].title: not-a-string', (document) => (nodesOf(planOf(document))[1]!['title'] = 7)],
      ['plans[0].nodes[1].id: not-a-string', (document) => (nodesOf(planOf(document))[1]!['id'] = '')],
      ['plans[0].nodes[1].id: wrong-shape', (document) => (nodesOf(planOf(document))[1]!['id'] = 'C-WINDOW')],
      ['plans[0].more[0].count: not-a-number', (document) => (moreOf(planOf(document))[0]!['count'] = 0)],
      ['plans[0].more[0].after: not-a-string', (document) => (moreOf(planOf(document))[0]!['after'] = '')],
      ['plans[0].edges[0].to: unknown-value', (document) => (edgesOf(planOf(document))[0]!['to'] = 'GW9')],
      ['quiet: not-an-object', (document) => (document['quiet'] = 'none')],
      ['quiet.count: missing', (document) => delete quietOf(document)['count']],
      ['quiet.count: not-a-number', (document) => (quietOf(document)['count'] = 0)],
      ['quiet.plans: not-an-array', (document) => (quietOf(document)['plans'] = {})],
      ['quiet.plans[0]: not-a-string', (document) => ((quietOf(document)['plans'] as unknown[])[0] = 7)],
      ['quiet.plans[0]: not-a-string', (document) => ((quietOf(document)['plans'] as unknown[])[0] = '')],
    ]
    for (const [expected, mutate] of cases) {
      const document = clone()
      mutate(document)
      expect(refusal(document), expected).toBe(expected)
    }
  })

  it('refuses a page token outside the grammar, and admits one inside it', () => {
    const bad = structuredClone(PAGE) as Record<string, unknown>
    planOf(bad)['next_page'] = 'page two'
    expect(refusal(bad)).toBe('plans[0].next_page: unknown-value')
    const numbers = structuredClone(PAGE) as Record<string, unknown>
    planOf(numbers)['next_page'] = 2
    expect(refusal(numbers)).toBe('plans[0].next_page: not-a-string')
  })

  it('reads the token the CLI writes at the top of an expand answer', () => {
    const document = structuredClone(PAGE) as Record<string, unknown>
    delete planOf(document)['next_page']
    document['next_page'] = '50'
    expect(documentPlan(admitted(document)).nextPage).toBe('50')
  })
})

describe('the argv grammar', () => {
  it('admits the two reads, and the words each of them carries', () => {
    expect(planWindowRequestProblem({ window: true })).toBe('')
    expect(planWindowRequestProblem({ expand: 'console-fixes-late-nov' })).toBe('')
    // A plan id nests (`plan.IDFromPath`), and the node is a second word rather
    // than a half of one -- so this is the request RW's own test names.
    expect(
      planWindowRequestProblem({
        expand: 'plans/2026-10-01-example-graph',
        node: 'GW2b',
        page: 'cGFnZS0y',
      }),
    ).toBe('')
    expect(planWindowRequestProblem({ expand: 'a', node: 'I-WINDOW' })).toBe('')
    expect(planWindowRequestProblem({ expand: 'a', page: 'x'.repeat(256) })).toBe('')
  })

  it('refuses a plan word that could be read as a path or an option', () => {
    for (const word of ['', '.', '..', '../main', 'a/..', '/abs', 'a//b', '-x', 'a/-b', 'Console', 'a b', 'a/']) {
      expect(planWindowRequestProblem({ expand: word }), word).toBe('the plan to expand is not a plan id')
    }
  })

  it('refuses a node word and a page word outside their own grammars', () => {
    expect(planWindowRequestProblem({ expand: 'a', node: 'a/b' })).toBe('the node to page is not a task id')
    expect(planWindowRequestProblem({ expand: 'a', node: '-x' })).toBe('the node to page is not a task id')
    expect(planWindowRequestProblem({ expand: 'a', page: '-x' })).toBe('the page token is not well formed')
    expect(planWindowRequestProblem({ expand: 'a', page: 'x y' })).toBe('the page token is not well formed')
    expect(planWindowRequestProblem({ expand: 'a', page: 'x'.repeat(257) })).toBe(
      'the page token is not well formed',
    )
    expect(planWindowRequestProblem({ expand: 'a', node: 7 })).toBe('the node to page is not a task id')
  })

  it('admits the plain read: a request naming none of the four words', () => {
    // `plan status --json` with the surface's own members and no window word is
    // what the console has always asked for, and I-WINDOW still asks for it when
    // the CLI behind the window floor is the one answering.
    expect(planWindowRequestProblem({})).toBe('')
    expect(planWindowRequestProblem({ all: true, noMerges: true })).toBe('')
  })

  it('refuses a request that asks for both reads, or carries a word of the other one', () => {
    expect(planWindowRequestProblem({ window: true, expand: 'a' })).toBe(
      'the request names both a window and an expand',
    )
    expect(planWindowRequestProblem({ window: 'yes' })).toBe('window is not true')
    expect(planWindowRequestProblem({ window: true, node: 'a' })).toBe('a node is carried only by an expand')
    expect(planWindowRequestProblem({ window: true, page: 'a' })).toBe('a page is carried only by an expand')
    expect(planWindowRequestProblem(null)).toBe('the request is not an object')
    expect(planWindowRequestProblem(['x'])).toBe('the request is not an object')
  })

  it('holds every id the fixture carries to the word `--node` takes', () => {
    for (const plan of admitted(RAW).plans) {
      expect(PLAN_WINDOW_PLAN_RE.test(plan.plan), plan.plan).toBe(true)
      for (const node of plan.nodes) expect(PLAN_WINDOW_NODE_RE.test(node.id), node.id).toBe(true)
      for (const cut of plan.more) expect(PLAN_WINDOW_NODE_RE.test(cut.after), cut.after).toBe(true)
    }
    // A quiet plan is asked for by its own id when the node is expanded, so it is
    // a plan word too.
    for (const plan of admitted(RAW).quiet?.plans ?? []) {
      expect(PLAN_WINDOW_PLAN_RE.test(plan), plan).toBe(true)
    }
  })
})

describe('the schema', () => {
  it('is the document this decoder reads, member for member', () => {
    expect(requiredOf(SCHEMA)).toEqual(['plans', 'warnings'])
    expect(requiredOf(def('plan'))).toEqual(['plan', 'nodes', 'edges', 'done_count', 'more'])
    expect(requiredOf(def('node'))).toEqual(['id', 'state', 'title'])
    expect(requiredOf(def('edge'))).toEqual(['from', 'to'])
    expect(requiredOf(def('cut'))).toEqual(['after', 'count'])
    // The state vocabulary is `PLAN_STATES` itself, so the two reads of a plan
    // cannot spell a colour differently.
    expect(propertiesOf(def('node'))['state']?.['enum']).toEqual([...PLAN_STATES])
    // The token's grammar is the module's own pattern, not a second copy of it.
    expect(propertiesOf(def('plan'))['next_page']?.['pattern']).toBe(PLAN_WINDOW_PAGE_RE.source)
    expect(propertiesOf(def('plan'))['done_count']?.['minimum']).toBe(0)
    expect(propertiesOf(def('cut'))['count']?.['minimum']).toBe(1)
    // The quiet node is a top-level member and not a plan's: it folds plans, so
    // one document carries one node, and it is optional -- a read that folds
    // nothing omits it (D3709).
    expect(requiredOf(propertiesOf(SCHEMA)['quiet']!)).toEqual(['count', 'plans'])
    expect(propertiesOf(propertiesOf(SCHEMA)['quiet']!)['count']?.['minimum']).toBe(1)
  })

  it('is open, so a newer CLI’s document is drawn rather than refused', () => {
    expect(SCHEMA['additionalProperties']).toBeUndefined()
    for (const name of ['plan', 'node', 'edge', 'cut']) {
      expect(def(name)['additionalProperties'], name).toBeUndefined()
    }
  })

  it('fits the fixture', () => {
    expect(fitsSchema(SCHEMA, RAW)).toBeNull()
  })

  it('fits an expansion page, token and all', () => {
    expect(fitsSchema(SCHEMA, PAGE)).toBeNull()
    const last = structuredClone(PAGE) as Record<string, unknown>
    planOf(last)['next_page'] = null
    expect(fitsSchema(SCHEMA, last)).toBeNull()
  })

  it('refuses a planted violation, so the walk can fail', () => {
    const cases: readonly (readonly [string, (document: Record<string, unknown>) => void])[] = [
      ['the document.plans', (document) => delete document['plans']],
      ['the document.plans[0].nodes[1].state', (document) => (nodesOf(planOf(document))[1]!['state'] = 'green')],
      ['the document.plans[0].more[0].count', (document) => (moreOf(planOf(document))[0]!['count'] = 0)],
      ['the document.plans[0].done_count', (document) => (planOf(document)['done_count'] = -1)],
      ['the document.plans[0].plan', (document) => (planOf(document)['plan'] = '')],
    ]
    for (const [expected, mutate] of cases) {
      const document = clone()
      mutate(document)
      expect(fitsSchema(SCHEMA, document), expected).toBe(expected)
    }
  })
})

// ---------------------------------------------------------------------------
// The JSON Schema walk.
//
// Fourteen keywords are the whole of what `schemas/plan-window.schema.json`
// uses: nine that constrain a value (`$ref`, `type`, `enum`, `pattern`,
// `minLength`, `minimum`, `required`, `properties`, `items`) and five that say
// nothing about one (`$schema`, `$id`, `title`, `description`, and `$defs`,
// which only `$ref` walks into). A keyword this walk does not implement is
// **thrown**, not skipped: a constraint the schema gains without a rule here
// would otherwise pass as if the fixture satisfied it, which is the one failure
// mode a hand-written validator has. `fitsSchema` answers the place the value
// first breaks the schema, so a failure names a field a person can go and look
// at rather than a boolean.
// ---------------------------------------------------------------------------

interface SchemaNode {
  readonly [keyword: string]: unknown
}

const SCHEMA_KEYWORDS: ReadonlySet<string> = new Set([
  '$schema',
  '$id',
  'title',
  'description',
  '$defs',
  '$ref',
  'type',
  'enum',
  'pattern',
  'minLength',
  'minimum',
  'required',
  'properties',
  'items',
])

function isObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function ofType(name: string, value: unknown): boolean {
  switch (name) {
    case 'object':
      return isObject(value)
    case 'array':
      return Array.isArray(value)
    case 'string':
      return typeof value === 'string'
    case 'integer':
      return typeof value === 'number' && Number.isInteger(value)
    case 'number':
      return typeof value === 'number'
    case 'boolean':
      return typeof value === 'boolean'
    case 'null':
      return value === null
    default:
      throw new Error(`this test does not implement the JSON type ${name}`)
  }
}

function resolve(ref: string): SchemaNode {
  if (!ref.startsWith('#/')) throw new Error(`this test cannot resolve the schema reference ${ref}`)
  let node: unknown = SCHEMA
  for (const step of ref.slice(2).split('/')) {
    if (!isObject(node) || !(step in node)) throw new Error(`the schema reference ${ref} names nothing`)
    node = node[step]
  }
  if (!isObject(node)) throw new Error(`the schema reference ${ref} is not a schema`)
  return node as SchemaNode
}

/** fitsSchema is the first place `value` does not fit `schema`, as the field path
 * a person reads, or `null` when it fits. */
function fitsSchema(schema: SchemaNode, value: unknown, path = 'the document'): string | null {
  for (const keyword of Object.keys(schema)) {
    if (!SCHEMA_KEYWORDS.has(keyword)) {
      throw new Error(`this test does not implement the schema keyword ${keyword}`)
    }
  }
  const ref = schema['$ref']
  if (typeof ref === 'string') return fitsSchema(resolve(ref), value, path)
  const type = schema['type']
  const names = typeof type === 'string' ? [type] : Array.isArray(type) ? type : []
  if (names.length > 0 && !names.some((name) => ofType(String(name), value))) return path
  if (typeof value === 'string') {
    const minLength = schema['minLength']
    if (typeof minLength === 'number' && value.length < minLength) return path
    const pattern = schema['pattern']
    if (typeof pattern === 'string' && !new RegExp(pattern).test(value)) return path
  }
  if (typeof value === 'number') {
    const minimum = schema['minimum']
    if (typeof minimum === 'number' && value < minimum) return path
  }
  const allowed = schema['enum']
  if (Array.isArray(allowed) && !allowed.some((member) => member === value)) return path
  const required = schema['required']
  if (Array.isArray(required) && isObject(value)) {
    for (const member of required) {
      if (typeof member === 'string' && !(member in value)) return `${path}.${member}`
    }
  }
  const properties = schema['properties']
  if (isObject(properties) && isObject(value)) {
    for (const [key, member] of Object.entries(properties)) {
      if (!(key in value)) continue
      if (!isObject(member)) throw new Error(`the schema's properties.${key} is not a schema`)
      const found = fitsSchema(member as SchemaNode, value[key], `${path}.${key}`)
      if (found !== null) return found
    }
  }
  const items = schema['items']
  if (isObject(items) && Array.isArray(value)) {
    for (const [index, member] of value.entries()) {
      const found = fitsSchema(items as SchemaNode, member, `${path}[${String(index)}]`)
      if (found !== null) return found
    }
  }
  return null
}

function def(name: string): SchemaNode {
  const defs = SCHEMA['$defs']
  if (!isObject(defs) || !isObject(defs[name])) throw new Error(`the schema declares no $defs/${name}`)
  return defs[name] as SchemaNode
}

function requiredOf(schema: SchemaNode): readonly unknown[] {
  const required = schema['required']
  if (!Array.isArray(required)) throw new Error('the schema declares no required members')
  return required
}

function propertiesOf(schema: SchemaNode): Record<string, SchemaNode> {
  const properties = schema['properties']
  if (!isObject(properties)) throw new Error('the schema declares no properties')
  return properties as Record<string, SchemaNode>
}

/** edgesOf and moreOf are the two lists of a plan a case mutates, in the one
 * spelling this file uses for each. */
function edgesOf(plan: Record<string, unknown>): Record<string, unknown>[] {
  return plan['edges'] as Record<string, unknown>[]
}

/** quietOf is the document's own quiet node, as a mutable copy's. */
function quietOf(document: Record<string, unknown>): Record<string, unknown> {
  return document['quiet'] as Record<string, unknown>
}

function moreOf(plan: Record<string, unknown>): Record<string, unknown>[] {
  return plan['more'] as Record<string, unknown>[]
}
