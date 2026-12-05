// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The guard for D3707: **one scroll bar, for the whole window** (console fixes,
// December 2026). Every stylesheet is scanned for an axis a person can scroll
// -- `overflow`, `overflow-x` or `overflow-y` set to `auto` or `scroll` -- and
// an offender must be a named exception or a pending row that names the task
// which removes it. The three exceptions are the page's own scroller, the popup
// menus (which float over the page) and the graph's pan surface, whose drag is
// navigation and not a scroll box. The pending list is empty (OS4): every
// offender a task named is gone, so the guard fails on any new one.

import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

const THEME_DIR = join(__dirname, '..', '..', 'src', 'renderer', 'theme')

/** ALLOWED is the selectors a scroll axis may stay on (D3707). */
const ALLOWED = new Set([
  // The one page scroller under the fixed header.
  'main.console-page',
  // Popup menus float over the page and scroll their own list.
  'div.console-switcher-menu',
  // The graph's pan surface: the pane moves under a drag, which is navigation.
  'div.graph-canvas-pane',
])

/** PENDING names each offender still to be removed, with the task that removes
 * it. It is empty (OS4): OS2, OS3, FL6 and GF6 removed the offenders they named
 * and no task may leave one behind, so the guard fails on any new offender. A
 * row can return only with the task that removes it, and the stale check below
 * keeps it real. */
const PENDING = new Map<string, string>()

interface Offender {
  readonly selector: string
  readonly axis: string
  readonly value: string
}

/** innerScrollers finds every selector whose rule sets a scrollable axis. CSS
 * comments are dropped first so a selector named in prose is not read, and the
 * declaration match is scoped to its own block so a selector is never paired
 * with the rule after it. */
function innerScrollers(css: string): readonly Offender[] {
  const stripped = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const offenders: Offender[] = []
  for (const block of stripped.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const selectors = (block[1] ?? '')
      .split(',')
      .map((one) => one.trim())
      .filter((one) => one !== '')
    for (const declaration of (block[2] ?? '').matchAll(/(?:^|;)\s*(overflow(?:-[xy])?)\s*:\s*([^;]+)/g)) {
      const value = (declaration[2] ?? '').trim().toLowerCase()
      if (value !== 'auto' && value !== 'scroll') continue
      for (const selector of selectors) offenders.push({ selector, axis: declaration[1] ?? '', value })
    }
  }
  return offenders
}

/** unlisted is what the guard would fail on: an offender that is neither a
 * named exception nor a pending row. */
function unlisted(offenders: readonly Offender[]): readonly string[] {
  return offenders
    .filter((one) => !ALLOWED.has(one.selector) && !PENDING.has(one.selector))
    .map((one) => one.selector)
}

describe('no-inner-scroll: the scroll guard', () => {
  it('reports a scroll axis outside the list, and passes an allow-listed one', () => {
    expect(unlisted(innerScrollers('div.some-panel { overflow: auto; }'))).toEqual(['div.some-panel'])
    expect(unlisted(innerScrollers('main.console-page { overflow-y: auto; }'))).toEqual([])
    // A rule that only hides an axis is not a scroll box.
    expect(unlisted(innerScrollers('div.some-panel { overflow-x: hidden; }'))).toEqual([])
  })

  it('leaves every stylesheet either allow-listed or pending', () => {
    const seen = new Set<string>()
    for (const file of readdirSync(THEME_DIR).filter((one) => one.endsWith('.css')).sort()) {
      const css = readFileSync(join(THEME_DIR, file), 'utf8')
      for (const offender of innerScrollers(css)) {
        expect(
          unlisted([offender]),
          `${file}: ${offender.selector} sets ${offender.axis}: ${offender.value}`,
        ).toEqual([])
        seen.add(offender.selector)
      }
    }
    // A pending row that matches no rule would hide a fixed offender and keep
    // the list alive after its task landed, so each must still be real.
    for (const selector of PENDING.keys()) {
      expect(seen.has(selector), `pending row ${selector} matches no scroll rule`).toBe(true)
    }
  })
})
