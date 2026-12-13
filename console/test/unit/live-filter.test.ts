// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The Live screen's filters and sorting (console-fixes-dec FL7, D3706). The
// module under test holds the *choice* -- which statuses, launchers, recipes,
// engines and repositories a person has narrowed the run list to, and which
// column it is sorted by -- and this file pins the two things it promises: a
// filter can only remove rows (a union inside a field, an intersection across
// fields), and `watch`'s own order is the default and is not recoverable here,
// because no row carries the start stamp a re-sort would need.

import { beforeEach, describe, expect, it } from 'vitest'

import { measured, unavailable } from '../../src/shared/availability'
import {
  LIVE_FILTER_FIELDS,
  LIVE_FILTER_NONE,
  applyLiveView,
  clearLiveFilter,
  filterLiveRuns,
  isLiveFilterEmpty,
  isLiveFilterField,
  isLiveSortColumn,
  liveFilterChoices,
  liveFilterHas,
  liveViewSession,
  nextLiveSort,
  resetLiveView,
  renderLiveFilterBar,
  setLiveFilter,
  setLiveSort,
  sortLiveRuns,
  sortLiveTableInSession,
  toggleLiveFilter,
  toggleLiveFilterInSession,
} from '../../src/renderer/screens/live-filter'
import type { LiveSortColumn } from '../../src/renderer/screens/live-filter'
import type { LiveRunRow, ScreenElement, ScreenFactory } from '../../src/renderer/screens/live'

// ---------------------------------------------------------------------------
// Rows and a screen to draw into.
// ---------------------------------------------------------------------------

/** row is a run row with everything but the fields a case names at their
 * defaults: `stage` `implement` (so `runStateOf` says `running`), no launcher, no
 * recipe, slug `o/api`. */
function row(over: Partial<LiveRunRow> & { readonly run: string }): LiveRunRow {
  const base: LiveRunRow = {
    run: over.run,
    slug: 'o/api',
    allRepos: ['o/api'],
    title: 'a task',
    stage: 'implement',
    round: '',
    verify: '',
    models: 'opus',
    recipe: null,
    engine: null,
    auth: '',
    workflow: null,
    requestedBy: null,
    launchedBy: null,
    spend: measured(1),
    age: measured(60),
    flags: [],
    tone: 'plain',
    queued: false,
    stuck: false,
    failed: false,
    contradiction: null,
    rigor: null,
  }
  return { ...base, ...over } as LiveRunRow
}

const RUNNING = row({ run: '20261205-000000-aaaa', stage: 'implement' })
// `done` is the console's own word for a finished run, never a stage a document
// carries: a row is done when its stage is one of the runner's finishing ones
// (`stageSegment` in `live.ts`), so a done row is built with `finalize`.
const DONE = row({ run: '20261205-000000-bbbb', stage: 'finalize' })
const QUEUED = row({ run: '20261205-000000-cccc', queued: true })

/** FakeScreen is the smallest thing the bar may draw into: no `document`, and a
 * child's `textContent` is its own (a parent draws no aggregate text, so a case
 * reads the chip it means rather than a concatenation). */
class FakeScreen implements ScreenElement {
  readonly attributes = new Map<string, string>()
  readonly nodes: FakeScreen[] = []
  textContent: string | null = null

  constructor(readonly tag: string) {}

  setAttribute(name: string, value: string): void {
    this.attributes.set(name, value)
  }

  getAttribute(name: string): string | null {
    return this.attributes.get(name) ?? null
  }

  removeAttribute(name: string): void {
    this.attributes.delete(name)
  }

  append(child: ScreenElement): void {
    this.nodes.push(child as FakeScreen)
  }

  childNodes(): readonly ScreenElement[] {
    return this.nodes
  }
}

const factory: ScreenFactory = { create: (tag) => new FakeScreen(tag) }

/** all is every node of a tree that carries one class, in drawing order. */
function all(node: ScreenElement, className: string): readonly FakeScreen[] {
  const found: FakeScreen[] = []
  const visit = (visitNode: ScreenElement): void => {
    const fake = visitNode as FakeScreen
    if ((fake.getAttribute('class') ?? '').split(/\s+/).includes(className)) found.push(fake)
    for (const child of fake.childNodes()) visit(child)
  }
  visit(node)
  return found
}

beforeEach(() => {
  resetLiveView()
})

// ---------------------------------------------------------------------------
// The filter.
// ---------------------------------------------------------------------------

describe('a Live filter narrows the run list', () => {
  it('a status chip leaves a row of another status', () => {
    // The task's red step: with only `running` selected, the `done` row is gone
    // and the `running` one stays. A filter can only remove rows, never add one.
    const filter = toggleLiveFilter(LIVE_FILTER_NONE, 'status', 'running')
    expect(filterLiveRuns([RUNNING, DONE], filter).map((one) => one.run)).toEqual([RUNNING.run])
  })

  it('a field is a union: two statuses show the rows of either', () => {
    const filter = toggleLiveFilter(toggleLiveFilter(LIVE_FILTER_NONE, 'status', 'running'), 'status', 'done')
    expect(filterLiveRuns([RUNNING, DONE, QUEUED], filter).map((one) => one.run)).toEqual([
      RUNNING.run,
      DONE.run,
    ])
  })

  it('fields are an intersection: a status and a launcher must both hold', () => {
    const ana = row({ run: '20261205-000000-dddd', launchedBy: 'ana@example.invalid' })
    const bo = row({ run: '20261205-000000-eeee', launchedBy: 'bo@example.invalid', stage: 'finalize' })
    let filter = toggleLiveFilter(LIVE_FILTER_NONE, 'status', 'running')
    filter = toggleLiveFilter(filter, 'launcher', 'ana@example.invalid')
    expect(filterLiveRuns([RUNNING, ana, bo], filter).map((one) => one.run)).toEqual([ana.run])
  })

  it('an empty list is no constraint, so a value the document later adds joins by itself', () => {
    expect(isLiveFilterEmpty(LIVE_FILTER_NONE)).toBe(true)
    expect(filterLiveRuns([RUNNING, DONE], LIVE_FILTER_NONE)).toEqual([RUNNING, DONE])
  })

  it('a run with no launcher is never matched by a launcher chip', () => {
    const filter = toggleLiveFilter(LIVE_FILTER_NONE, 'launcher', 'ana@example.invalid')
    expect(filterLiveRuns([RUNNING], filter)).toEqual([])
  })

  it('an engine chip keeps the rows of that engine and drops one with none', () => {
    // The task's red step (engines T10): `engine` is a filter field, so a chip
    // narrows by the engine the run ran under (`JSONRun.Engine`, the name the
    // run's `launch.json` recorded).
    const pro = row({ run: '20261205-000000-dddd', engine: 'fugaro-pro' })
    const critical = row({ run: '20261205-000000-eeee', engine: 'fugaro-critical' })
    const filter = toggleLiveFilter(LIVE_FILTER_NONE, 'engine', 'fugaro-pro')
    expect(filterLiveRuns([RUNNING, pro, critical], filter).map((one) => one.run)).toEqual([pro.run])
  })

  it('a run with no engine is never matched by an engine chip', () => {
    const filter = toggleLiveFilter(LIVE_FILTER_NONE, 'engine', 'fugaro-pro')
    expect(filterLiveRuns([RUNNING], filter)).toEqual([])
  })

  it('a second toggle of the same value turns it off, and clear empties a field or all of them', () => {
    const on = toggleLiveFilter(LIVE_FILTER_NONE, 'status', 'running')
    expect(liveFilterHas(on, 'status', 'running')).toBe(true)
    expect(toggleLiveFilter(on, 'status', 'running')).toEqual(LIVE_FILTER_NONE)
    const two = toggleLiveFilter(on, 'repo', 'o/api')
    expect(clearLiveFilter(two, 'status')).toEqual(toggleLiveFilter(LIVE_FILTER_NONE, 'repo', 'o/api'))
    expect(clearLiveFilter(two)).toEqual(LIVE_FILTER_NONE)
  })

  it('a repository with a slash is filtered by the slug the row carries', () => {
    const other = row({ run: '20261205-000000-ffff', slug: 'o/web' })
    const filter = toggleLiveFilter(LIVE_FILTER_NONE, 'repo', 'o/api')
    expect(filterLiveRuns([RUNNING, other], filter).map((one) => one.run)).toEqual([RUNNING.run])
  })
})

describe('the chips are built from the whole list, never the narrowed one', () => {
  it('counts every row, so a chip cannot fall to zero the moment it is pressed', () => {
    const filter = toggleLiveFilter(LIVE_FILTER_NONE, 'status', 'running')
    const choices = liveFilterChoices([RUNNING, DONE, QUEUED], filter)
    const statuses = choices.filter((choice) => choice.field === 'status')
    expect(statuses.map((choice) => [choice.value, choice.count, choice.selected])).toEqual([
      ['queued', 1, false],
      ['running', 1, true],
      ['done', 1, false],
    ])
  })

  it('draws the console\'s own word for a status and the value itself for the rest', () => {
    const ana = row({ run: '20261205-000000-aaaa', launchedBy: 'ana@example.invalid', engine: 'fugaro-pro' })
    const choices = liveFilterChoices([RUNNING, ana], LIVE_FILTER_NONE)
    const status = choices.find((choice) => choice.field === 'status' && choice.value === 'running')
    expect(status?.label).toBe('running')
    const launcher = choices.find((choice) => choice.field === 'launcher')
    expect(launcher?.label).toBe('ana@example.invalid')
    const engine = choices.find((choice) => choice.field === 'engine')
    expect(engine?.label).toBe('fugaro-pro')
  })

  it('names the five fields in drawing order', () => {
    expect(LIVE_FILTER_FIELDS).toEqual(['status', 'launcher', 'recipe', 'engine', 'repo'])
  })
})

// ---------------------------------------------------------------------------
// The sort.
// ---------------------------------------------------------------------------

describe('the sort orders the table and watch’s order is the default', () => {
  it('null hands the list back untouched, so a fresh screen keeps watch’s order', () => {
    const rows: LiveRunRow[] = [DONE, RUNNING, QUEUED]
    expect(sortLiveRuns(rows, null)).toEqual(rows)
    expect(sortLiveRuns(rows, null)).toBe(rows)
  })

  it('a new column sorts ascending and a second press reverses', () => {
    expect(nextLiveSort(null, 'run')).toEqual({ column: 'run', direction: 'asc' })
    expect(nextLiveSort({ column: 'run', direction: 'asc' }, 'run')).toEqual({ column: 'run', direction: 'desc' })
    expect(nextLiveSort({ column: 'run', direction: 'desc' }, 'run')).toEqual({ column: 'run', direction: 'asc' })
    expect(nextLiveSort({ column: 'run', direction: 'desc' }, 'cost')).toEqual({ column: 'cost', direction: 'asc' })
  })

  it('orders by a string column in either direction', () => {
    const a = row({ run: '20261205-000000-aaaa', title: 'beta' })
    const b = row({ run: '20261205-000000-bbbb', title: 'alpha' })
    expect(sortLiveRuns([a, b], { column: 'task', direction: 'asc' }).map((one) => one.title)).toEqual([
      'alpha',
      'beta',
    ])
    expect(sortLiveRuns([a, b], { column: 'task', direction: 'desc' }).map((one) => one.title)).toEqual([
      'beta',
      'alpha',
    ])
  })

  it('sorts by a number column and puts a reading with no number last either way', () => {
    const small = row({ run: '20261205-000000-aaaa', spend: measured(1) })
    const big = row({ run: '20261205-000000-bbbb', spend: measured(9) })
    const none = row({ run: '20261205-000000-cccc', spend: unavailable('the document has no spend') })
    expect(sortLiveRuns([small, none, big], { column: 'cost', direction: 'asc' }).map((one) => one.run)).toEqual([
      small.run,
      big.run,
      none.run,
    ])
    expect(sortLiveRuns([small, none, big], { column: 'cost', direction: 'desc' }).map((one) => one.run)).toEqual([
      big.run,
      small.run,
      none.run,
    ])
  })

  it('orders statuses by the console’s lifecycle, not alphabetically', () => {
    expect(
      sortLiveRuns([DONE, QUEUED, RUNNING], { column: 'status', direction: 'asc' }).map((one) => one.run),
    ).toEqual([QUEUED.run, RUNNING.run, DONE.run])
  })

  it('applyLiveView filters first, then orders what is left', () => {
    const b = row({ run: '20261205-000000-bbbb', title: 'beta' })
    const a = row({ run: '20261205-000000-aaaa', title: 'alpha', stage: 'finalize' })
    const view = {
      filter: toggleLiveFilter(LIVE_FILTER_NONE, 'status', 'running'),
      sort: { column: 'task', direction: 'asc' } as const,
    }
    expect(applyLiveView([b, a], view).map((one) => one.run)).toEqual([b.run])
  })
})

// ---------------------------------------------------------------------------
// The session.
// ---------------------------------------------------------------------------

describe('the choice holds for the session', () => {
  it('a chip press and a header press change only the session', () => {
    expect(liveViewSession()).toEqual({ filter: LIVE_FILTER_NONE, sort: null })
    toggleLiveFilterInSession('status', 'running')
    sortLiveTableInSession('run')
    expect(liveViewSession().filter.status).toEqual(['running'])
    expect(liveViewSession().sort).toEqual({ column: 'run', direction: 'asc' })
    sortLiveTableInSession('run')
    expect(liveViewSession().sort).toEqual({ column: 'run', direction: 'desc' })
    // A filter change keeps the sort; a sort change keeps the filter.
    setLiveFilter(LIVE_FILTER_NONE)
    expect(liveViewSession().sort).toEqual({ column: 'run', direction: 'desc' })
    setLiveSort(null)
    expect(liveViewSession()).toEqual({ filter: LIVE_FILTER_NONE, sort: null })
  })

  it('reset puts the session back to watch’s order and no filter', () => {
    toggleLiveFilterInSession('repo', 'o/api')
    sortLiveTableInSession('cost')
    resetLiveView()
    expect(liveViewSession()).toEqual({ filter: LIVE_FILTER_NONE, sort: null })
  })

  it('reads a field and a column back off the DOM only when they are the module’s own', () => {
    expect(isLiveFilterField('status')).toBe(true)
    expect(isLiveFilterField('repo')).toBe(true)
    expect(isLiveFilterField('nope')).toBe(false)
    expect(isLiveSortColumn('run')).toBe(true)
    expect(isLiveSortColumn('repos')).toBe(true)
    expect(isLiveSortColumn('nope')).toBe(false)
  })
})

// ---------------------------------------------------------------------------
// The chip bar.
// ---------------------------------------------------------------------------

describe('the chip bar draws the session’s choice', () => {
  it('draws nothing for a list with no run', () => {
    expect(renderLiveFilterBar(factory, [])).toBeNull()
  })

  it('draws one chip per value, carrying its field, its value and whether it is on', () => {
    setLiveFilter(toggleLiveFilter(LIVE_FILTER_NONE, 'status', 'running'))
    const bar = renderLiveFilterBar(factory, [RUNNING, DONE])
    expect(bar).not.toBeNull()
    const chips = all(bar as ScreenElement, 'live-filter-chip')
    const running = chips.find((chip) => chip.getAttribute('data-filter-value') === 'running')
    const done = chips.find((chip) => chip.getAttribute('data-filter-value') === 'done')
    expect(running?.getAttribute('data-filter-field')).toBe('status')
    expect(running?.getAttribute('aria-pressed')).toBe('true')
    expect(running?.textContent).toBe('running')
    expect(done?.getAttribute('aria-pressed')).toBe('false')
  })

  it('draws a value that is not a status through the sanitizer', () => {
    const ana = row({ run: '20261205-000000-aaaa', launchedBy: 'ana\n@example.invalid' })
    const bar = renderLiveFilterBar(factory, [ana])
    const chip = all(bar as ScreenElement, 'live-filter-chip').find(
      (one) => one.getAttribute('data-filter-field') === 'launcher',
    )
    expect(chip?.textContent).not.toContain('\n')
    expect(chip?.getAttribute('data-filter-value')).toBe('ana\n@example.invalid')
  })
})

// A guard so the table's column list and this file cannot drift: every column
// the plan names for FL7 is one the module recognises.
const COLUMNS: readonly LiveSortColumn[] = ['run', 'task', 'pipeline', 'coder', 'engine', 'cost', 'elapsed', 'by', 'status', 'repos']
describe('every sort column is one the module knows', () => {
  it('recognises each', () => {
    for (const column of COLUMNS) expect(isLiveSortColumn(column)).toBe(true)
  })
})
