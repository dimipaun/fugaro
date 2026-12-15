// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The Live screen's filters and sorting (console-fixes-dec FL7; spec section 2,
// D3706).
//
// **What is here and what is not.** This module holds the *choice* -- which
// statuses, launchers, recipes, engines and repositories a person has narrowed
// the run list to, and which column it is sorted by -- and the pure functions
// that turn a row list into the narrowed, ordered one. It draws the chip bar,
// the one control the choice has, and it holds the choice for the session so a
// poll that redraws the screen cannot drop it. It does **not** draw the table:
// the rows, the endings and every cell stay in `live.ts`, which asks this module
// for the order and the filter.
//
// **Watch's order is the default and it is not recoverable.** The document's
// `runs[]` is already in `watch`'s order (`internal/watch/build.go`'s
// `sortRuns`, D1704), and no row carries its start stamp, so a console that
// re-sorted by default could only move a row away from the place the CLI gave
// it. The default is therefore `null` and `sortLiveRuns` returns the list it was
// handed, untouched, which is the whole reason the sort is a *choice* and never
// a step in building the model.
//
// **A filter is a union inside a field and an intersection across fields.**
// Two selected statuses show the runs of either; a status and a launcher
// together show the runs that are both. That is what "narrow the table" means:
// every chip a person turns on can only remove rows, never add one back.
//
// **A repository is the row's `slug` today.** `all_repos` (FL3b/FL6) is the
// field the flat table's repos column draws, and until it lands the row's own
// `slug` is the repository a run is filtered by.

import { putText } from '../app'
import { cell, literal, make, runStateOf, stageSegment, stateWord, stateWordInto, PIPELINE_SEGMENTS } from './live'
import type { LiveRunRow, RunState, ScreenElement, ScreenFactory } from './live'

// ---------------------------------------------------------------------------
// The filter.
// ---------------------------------------------------------------------------

/** LiveFilterField is the five things a chip can narrow by (spec section 2,
 * D3706): the run's state, who launched it, the recipe it ran, the engine it
 * ran under and the repository it is in. The order is the order the chip bar
 * draws them. */
export type LiveFilterField = 'status' | 'launcher' | 'recipe' | 'engine' | 'repo'

/** LiveFilter is one field's selected values, each a list so a field can hold
 * more than one. **An empty list is no constraint at all**, which is why the
 * default is the frozen empty filter and not a list of everything: a value the
 * document later adds joins the list by itself, where an all-values filter
 * would have to learn it. */
export interface LiveFilter {
  readonly status: readonly RunState[]
  readonly launcher: readonly string[]
  readonly recipe: readonly string[]
  readonly engine: readonly string[]
  readonly repo: readonly string[]
}

/** LIVE_FILTER_NONE is the filter before anyone has narrowed anything. */
export const LIVE_FILTER_NONE: LiveFilter = Object.freeze({
  status: Object.freeze([] as RunState[]),
  launcher: Object.freeze([] as string[]),
  recipe: Object.freeze([] as string[]),
  engine: Object.freeze([] as string[]),
  repo: Object.freeze([] as string[]),
})

/** LIVE_FILTER_FIELDS is the five fields in drawing order. */
export const LIVE_FILTER_FIELDS: readonly LiveFilterField[] = Object.freeze([
  'status',
  'launcher',
  'recipe',
  'engine',
  'repo',
])

/** The chip bar's own words: its label and one heading per field. They are the
 * console's vocabulary, declared once each so a heading and the field it heads
 * cannot drift. */
export const LIVE_FILTER_LABEL = 'Filter runs'

const LIVE_FILTER_STATUS_WORD = 'Status'
const LIVE_FILTER_LAUNCHER_WORD = 'Launcher'
const LIVE_FILTER_RECIPE_WORD = 'Recipe'
const LIVE_FILTER_ENGINE_WORD = 'Engine'
const LIVE_FILTER_REPO_WORD = 'Repository'

/** The field hooks, spelled once per field so a stylesheet and a test read a
 * constant and not a document's string. */
const FIELD_STATUS = 'status'
const FIELD_LAUNCHER = 'launcher'
const FIELD_RECIPE = 'recipe'
const FIELD_ENGINE = 'engine'
const FIELD_REPO = 'repo'

/** liveFilterValuesOf is one row's values for a field: **a list, even though a
 * row carries one today**, because `all_repos` makes a run's repository a list
 * and a filter that matched one string would silently miss a run whose
 * repository is not its first. An empty list is a row that carries none -- a run
 * with no launcher is never matched by a launcher chip. */
function liveFilterValuesOf(row: LiveRunRow, field: LiveFilterField): readonly string[] {
  if (field === 'status') return [runStateOf(row)]
  if (field === 'launcher') return row.launchedBy === null ? [] : [row.launchedBy]
  if (field === 'recipe') return row.recipe === null ? [] : [row.recipe]
  if (field === 'engine') return row.engine === null ? [] : [row.engine]
  return [row.slug]
}

/** isLiveFilterField is whether a string the DOM hands back names one of the
 * five fields -- the check `entry.ts`'s wiring makes before it hands an
 * attribute's value to a toggle, so a chip from another screen (or a hand-made
 * one) cannot name a field this module does not know. */
export function isLiveFilterField(raw: string): raw is LiveFilterField {
  return (LIVE_FILTER_FIELDS as readonly string[]).includes(raw)
}

/** liveFilterHas is whether one value is selected in a field. */
export function liveFilterHas(filter: LiveFilter, field: LiveFilterField, value: string): boolean {
  return (filter[field] as readonly string[]).includes(value)
}

/** isLiveFilterEmpty is whether nothing is narrowed: what `LiveFilter`'s
 * default answers, and the state in which the bar draws every chip unpressed. */
export function isLiveFilterEmpty(filter: LiveFilter): boolean {
  return LIVE_FILTER_FIELDS.every((field) => filter[field].length === 0)
}

/**
 * toggleLiveFilter turns one value on or off, leaving the other fields alone.
 *
 * It is a **pure function of the filter it is handed**: a chip's press is the
 * caller's to make, and a store that mutated in place would make two presses of
 * the same chip race. The session store below is the one place a toggle is kept.
 */
export function toggleLiveFilter(filter: LiveFilter, field: LiveFilterField, value: string): LiveFilter {
  const held = filter[field] as readonly string[]
  const next = Object.freeze(held.includes(value) ? held.filter((one) => one !== value) : [...held, value])
  // One branch per field rather than a computed key: each keeps the field's own
  // element type, so a status can never be handed a launcher's string.
  if (field === 'status') return { ...filter, status: next as readonly RunState[] }
  if (field === 'launcher') return { ...filter, launcher: next }
  if (field === 'recipe') return { ...filter, recipe: next }
  if (field === 'engine') return { ...filter, engine: next }
  return { ...filter, repo: next }
}

/** clearLiveFilter drops one field's selection, or -- with no field -- the whole
 * filter. It is what a "clear" control would call and what the tests use to put
 * the session back to its default. */
export function clearLiveFilter(filter: LiveFilter, field?: LiveFilterField): LiveFilter {
  if (field === undefined) return LIVE_FILTER_NONE
  if (field === 'status') return { ...filter, status: LIVE_FILTER_NONE.status }
  if (field === 'launcher') return { ...filter, launcher: LIVE_FILTER_NONE.launcher }
  if (field === 'recipe') return { ...filter, recipe: LIVE_FILTER_NONE.recipe }
  if (field === 'engine') return { ...filter, engine: LIVE_FILTER_NONE.engine }
  return { ...filter, repo: LIVE_FILTER_NONE.repo }
}

/**
 * filterLiveRuns narrows a row list: a row stays when **every field with a
 * selection** holds at least one of the row's values for that field.
 */
export function filterLiveRuns(rows: readonly LiveRunRow[], filter: LiveFilter): readonly LiveRunRow[] {
  if (isLiveFilterEmpty(filter)) return rows
  return rows.filter((row) =>
    LIVE_FILTER_FIELDS.every((field) => {
      const selected = filter[field] as readonly string[]
      if (selected.length === 0) return true
      return liveFilterValuesOf(row, field).some((value) => selected.includes(value))
    }),
  )
}

/**
 * LiveFilterChoice is one chip: the field and value it selects, the label it
 * draws, how many rows in the list carry it, and whether it is on.
 *
 * The count is taken over the rows the bar was built from -- the **whole**
 * model, never the narrowed list -- so a chip cannot fall to zero the moment it
 * is pressed and vanish from under the finger that pressed it. That is what
 * lets a person turn a filter back off.
 */
export interface LiveFilterChoice {
  readonly field: LiveFilterField
  readonly value: string
  readonly label: string
  readonly count: number
  readonly selected: boolean
}

/**
 * liveFilterChoices builds every chip the bar draws from the rows it is given:
 * each field's distinct values, with a count and the selection.
 *
 * The order is fixed per field -- the five statuses in the console's own
 * lifecycle order, the other four alphabetically -- because a chip list that
 * reordered itself per frame would move the control under the finger about to
 * press it.
 */
export function liveFilterChoices(
  rows: readonly LiveRunRow[],
  filter: LiveFilter,
): readonly LiveFilterChoice[] {
  const out: LiveFilterChoice[] = []
  for (const field of LIVE_FILTER_FIELDS) {
    const counts = new Map<string, number>()
    for (const row of rows) {
      for (const value of liveFilterValuesOf(row, field)) {
        counts.set(value, (counts.get(value) ?? 0) + 1)
      }
    }
    const values = [...counts.keys()]
    if (field !== 'status') values.sort((a, b) => a.localeCompare(b))
    else values.sort((a, b) => statusRank(a) - statusRank(b))
    for (const value of values) {
      out.push({
        field,
        value,
        // A status chip draws the console's own word for the state, which is
        // what `stateWord` is; the other three draw the value itself.
        label: field === 'status' ? stateWord(value as RunState) : value,
        count: counts.get(value) ?? 0,
        selected: liveFilterHas(filter, field, value),
      })
    }
  }
  return out
}

// ---------------------------------------------------------------------------
// The sort.
// ---------------------------------------------------------------------------

/** LiveSortColumn is the table's own columns (live.ts's `runTableHead`), the
 * set a click can order by. */
export type LiveSortColumn =
  | 'run'
  | 'task'
  | 'pipeline'
  | 'coder'
  | 'engine'
  | 'cost'
  | 'elapsed'
  | 'by'
  | 'status'
  | 'repos'

/** LIVE_SORT_COLUMNS is every column a header can order by, in the order the
 * table draws them -- the set the wiring checks a `data-sort` value against. */
export const LIVE_SORT_COLUMNS: readonly LiveSortColumn[] = Object.freeze([
  'run',
  'task',
  'pipeline',
  'coder',
  'engine',
  'cost',
  'elapsed',
  'by',
  'status',
  'repos',
])

/** isLiveSortColumn is whether a string the DOM hands back names one of the
 * table's columns -- the check `entry.ts` makes before it hands a header's
 * `data-sort` to the session, so a header from another screen cannot order this
 * table by a column nobody drew. */
export function isLiveSortColumn(raw: string): raw is LiveSortColumn {
  return (LIVE_SORT_COLUMNS as readonly string[]).includes(raw)
}

/** LiveSortDirection is the one bit a second click flips. */
export type LiveSortDirection = 'asc' | 'desc'

/** LiveSort is the column and the direction the table is drawn in. `null`
 * anywhere a sort is taken means watch's own order, the default. */
export interface LiveSort {
  readonly column: LiveSortColumn
  readonly direction: LiveSortDirection
}

/** LiveView is the whole session choice: the filter and the sort. */
export interface LiveView {
  readonly filter: LiveFilter
  readonly sort: LiveSort | null
}

/**
 * nextLiveSort is the choice a click on a column header makes: a new column
 * sorts ascending, and a second click on the same column reverses it. `null`
 * (watch's order) is treated as a column nobody has chosen, so the first click
 * on any header is always ascending.
 */
export function nextLiveSort(sort: LiveSort | null, column: LiveSortColumn): LiveSort {
  if (sort !== null && sort.column === column) {
    return { column, direction: sort.direction === 'asc' ? 'desc' : 'asc' }
  }
  return { column, direction: 'asc' }
}

/**
 * STATUS_RANK is the lifecycle order a STATUS sort draws: queued, then running
 * and done, then the two a person has to look at. A state this build does not
 * know of cannot reach it -- `runStateOf` is a closed union -- and an unknown
 * key sorts last rather than throwing.
 */
const STATUS_RANK: ReadonlyMap<string, number> = new Map([
  ['queued', 0],
  ['running', 1],
  ['done', 2],
  ['lost', 3],
  ['failed', 4],
])

/** statusRank is one status's place in that order. */
function statusRank(state: string): number {
  return STATUS_RANK.get(state) ?? STATUS_RANK.size
}

/** pipelineRankOf places a stage on the five-segment bar; a stage this build
 * does not know sorts after every position it does, which is the truth the
 * pipeline bar tells by lighting nothing. */
function pipelineRankOf(row: LiveRunRow): number {
  const segment = stageSegment(row.stage)
  return segment === null ? PIPELINE_SEGMENTS.length : PIPELINE_SEGMENTS.indexOf(segment)
}

/** sortValueOf is the comparable a column sorts on: a number for the two
 * readings, a rank for the two closed orders, and the row's own string
 * otherwise. `null` -- a reading the document did not carry -- sorts **last**
 * whichever direction, because "not measured" is not a small number. */
function sortValueOf(row: LiveRunRow, column: LiveSortColumn): number | string | null {
  if (column === 'run') return row.run
  if (column === 'task') return row.title
  if (column === 'pipeline') return pipelineRankOf(row)
  if (column === 'coder') return row.models
  if (column === 'engine') return row.engine
  if (column === 'cost') return row.spend.value
  if (column === 'elapsed') return row.age.value
  if (column === 'by') return row.launchedBy
  if (column === 'status') return statusRank(runStateOf(row))
  return row.slug
}

/** compareSortValues is one column's order: strings by the console's own
 * collation, numbers by subtraction, and a missing value after every measured
 * one in both directions. */
function compareSortValues(
  a: number | string | null,
  b: number | string | null,
  direction: LiveSortDirection,
): number {
  if (a === null && b === null) return 0
  if (a === null) return 1
  if (b === null) return -1
  const order = typeof a === 'number' && typeof b === 'number' ? a - b : String(a).localeCompare(String(b))
  return direction === 'asc' ? order : -order
}

/**
 * sortLiveRuns orders a list by the chosen column, or returns it untouched for
 * `null` -- watch's order, which is the default and not recoverable here.
 *
 * The sort is **stable** (`Array.prototype.sort`), so two rows the column
 * cannot tell apart keep watch's order between them: the newest row first is a
 * fact of the CLI's list, and a re-sort must not shuffle a tie.
 */
export function sortLiveRuns(rows: readonly LiveRunRow[], sort: LiveSort | null): readonly LiveRunRow[] {
  if (sort === null) return rows
  return [...rows].sort((a, b) =>
    compareSortValues(sortValueOf(a, sort.column), sortValueOf(b, sort.column), sort.direction),
  )
}

/** applyLiveView is the one pipeline the table asks for: filter first, then
 * order what is left. */
export function applyLiveView(rows: readonly LiveRunRow[], view: LiveView): readonly LiveRunRow[] {
  return sortLiveRuns(filterLiveRuns(rows, view.filter), view.sort)
}

// ---------------------------------------------------------------------------
// The session's choice.
// ---------------------------------------------------------------------------

/**
 * The choice **holds for the session**: the console redraws the Live screen on
 * every poll, and the filter and the sort are a person's, not the document's,
 * so they live here rather than in the model `watch --json` produced. A module
 * binding is the session's scope in the renderer process, and the reset below is
 * what puts it back -- a test's `beforeEach`, and nothing a screen calls.
 *
 * It is deliberately not persisted: a restart is a new session, and the order
 * the CLI gave is the default a fresh screen should open on.
 */
let session: LiveView = { filter: LIVE_FILTER_NONE, sort: null }

/** liveViewSession is the choice the table and the chip bar read. */
export function liveViewSession(): LiveView {
  return session
}

/** setLiveFilter replaces the session's filter, keeping its sort. */
export function setLiveFilter(filter: LiveFilter): void {
  session = { filter, sort: session.sort }
}

/** setLiveSort replaces the session's sort -- or clears it back to watch's
 * order with `null` -- keeping its filter. */
export function setLiveSort(sort: LiveSort | null): void {
  session = { filter: session.filter, sort }
}

/** toggleLiveFilterInSession is the press of one chip: the session's filter with
 * that value flipped. */
export function toggleLiveFilterInSession(field: LiveFilterField, value: string): void {
  setLiveFilter(toggleLiveFilter(session.filter, field, value))
}

/** sortLiveTableInSession is the press of one column header: the session's sort
 * advanced by `nextLiveSort`. */
export function sortLiveTableInSession(column: LiveSortColumn): void {
  setLiveSort(nextLiveSort(session.sort, column))
}

/** resetLiveView puts the session back to watch's order and no filter. */
export function resetLiveView(): void {
  session = { filter: LIVE_FILTER_NONE, sort: null }
}

// ---------------------------------------------------------------------------
// The chip bar.
// ---------------------------------------------------------------------------

/**
 * renderLiveFilterBar draws the chips, or `null` when the run list is empty --
 * a bar of nothing is a control a person cannot use, and an empty project draws
 * no runs to narrow. It reads the **session**, so the bar and the table it
 * narrows are one choice: the caller passes the rows to build choices from and
 * this function is the only reader of the selection.
 *
 * Every value a chip draws is untrusted text -- a launcher, a recipe, a
 * repository -- so the word reaches the element through `putText`; every word
 * the console chose (the heading, a status) is drawn through `literal`. The
 * chip's identity travels in `data-filter-field`/`data-filter-value`, the hooks
 * `entry.ts`'s wiring reads back: the value there is the model's own, an opaque
 * key compared against the model and never drawn, while the word a person reads
 * is the sanitized one.
 */
export function renderLiveFilterBar(
  factory: ScreenFactory,
  rows: readonly LiveRunRow[],
): ScreenElement | null {
  const choices = liveFilterChoices(rows, session.filter)
  if (choices.length === 0) return null
  const element = make(factory, 'div', 'live-filter')
  element.setAttribute('aria-label', LIVE_FILTER_LABEL)
  for (const field of LIVE_FILTER_FIELDS) {
    const group = cell(element, factory, 'span', 'live-filter-group')
    if (field === 'status') group.setAttribute('data-filter-group', FIELD_STATUS)
    else if (field === 'launcher') group.setAttribute('data-filter-group', FIELD_LAUNCHER)
    else if (field === 'recipe') group.setAttribute('data-filter-group', FIELD_RECIPE)
    else if (field === 'engine') group.setAttribute('data-filter-group', FIELD_ENGINE)
    else group.setAttribute('data-filter-group', FIELD_REPO)
    filterFieldHeading(group, factory, field)
    for (const choice of choices) {
      if (choice.field !== field) continue
      group.append(filterChip(factory, choice))
    }
  }
  return element
}

/** filterFieldHeading writes one group's heading: the console's own word for the
 * field, one branch each so every argument a `literal` sees is a constant. */
function filterFieldHeading(parent: ScreenElement, factory: ScreenFactory, field: LiveFilterField): void {
  const heading = cell(parent, factory, 'span', 'live-filter-field')
  if (field === 'status') literal(heading, LIVE_FILTER_STATUS_WORD)
  else if (field === 'launcher') literal(heading, LIVE_FILTER_LAUNCHER_WORD)
  else if (field === 'recipe') literal(heading, LIVE_FILTER_RECIPE_WORD)
  else if (field === 'engine') literal(heading, LIVE_FILTER_ENGINE_WORD)
  else literal(heading, LIVE_FILTER_REPO_WORD)
}

/** filterChip draws one chip: its word, its on/off state (`aria-pressed`, which
 * is also a hook the stylesheet can read) and its field and value hooks. */
function filterChip(factory: ScreenFactory, choice: LiveFilterChoice): ScreenElement {
  const chip = make(factory, 'button', 'live-filter-chip')
  chip.setAttribute('type', 'button')
  if (choice.field === 'status') chip.setAttribute('data-filter-field', FIELD_STATUS)
  else if (choice.field === 'launcher') chip.setAttribute('data-filter-field', FIELD_LAUNCHER)
  else if (choice.field === 'recipe') chip.setAttribute('data-filter-field', FIELD_RECIPE)
  else if (choice.field === 'engine') chip.setAttribute('data-filter-field', FIELD_ENGINE)
  else chip.setAttribute('data-filter-field', FIELD_REPO)
  // The value the press hands back, and **not a drawing**: it is the model's
  // own value, compared against the model and never written to a text slot or
  // handed to a command. The word beside it is the sanitized one (`putText`, or
  // `stateWordInto` for a status), so a value the sanitizer refuses still draws
  // as the console's mark -- the chip filters by what the model holds, which is
  // what its count counted.
  chip.setAttribute('data-filter-value', choice.value)
  if (choice.selected) chip.setAttribute('aria-pressed', 'true')
  else chip.setAttribute('aria-pressed', 'false')
  drawChipLabel(chip, choice)
  return chip
}

/** drawChipLabel writes a chip's word: the console's own state word for a
 * status, and the value itself -- through `putText` -- for the other four. */
function drawChipLabel(chip: ScreenElement, choice: LiveFilterChoice): void {
  if (choice.field === 'status') stateWordInto(chip, choice.value as RunState)
  else if (choice.field === 'launcher') putText(chip, choice.value, 'label', 'runs[].launched_by')
  else if (choice.field === 'recipe') putText(chip, choice.value, 'label', 'runs[].recipe')
  else if (choice.field === 'engine') putText(chip, choice.value, 'label', 'runs[].engine')
  else putText(chip, choice.value, choice.value.includes('/') ? 'repository' : 'slug', 'repos[].repo')
}
