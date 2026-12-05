// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
//
// The one scroll surface is the page (D3707): `main.console-page` scrolls, and
// nothing inside it does. A cell that would not fit cuts itself with `clip`
// instead of growing a box. This suite scans every theme stylesheet and refuses
// `overflow`/`overflow-x`/`overflow-y` set to `auto` or `scroll` outside the
// three the owner excepted -- the page scroller, the popup menus and the
// graph's pan surface.
//
// The `PENDING` map names each scroller still in the tree with the task that
// removes it, so the debt is visible instead of round a corner. A row leaves
// the map in the commit that removes its scroller; OS4 empties it.

import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

const THEME_DIR = fileURLToPath(new URL('../../src/renderer/theme', import.meta.url))

/** ALLOWED holds the three selectors the owner excepted (D3707): the page
 * scroller, the popup menus and the graph's pan surface. */
const ALLOWED = new Set([
  'main.console-page',
  'div.console-switcher-menu',
  'div.graph-canvas-pane',
])

/** PENDING names each remaining inner scroller with the task that removes it. */
const PENDING = new Map<string, string>([
  ['pre.installation-issue-lines', 'OS3'],
  ['div.live-orphans', 'FL6'],
  ['div.live-runs', 'FL6'],
  ['ol.run-log-tail', 'OS2'],
  ['ol.run-log-list', 'OS2'],
  ['.console-confirm-task', 'OS3'],
])

interface Offender {
  readonly selector: string
  readonly property: string
  readonly value: string
}

/** matchBrace answers the index of the `}` matching the `{` at `open`, so a
 * conditional at-rule's nested blocks are read as blocks and not as its body. */
function matchBrace(css: string, open: number): number {
  let depth = 0
  for (let i = open; i < css.length; i++) {
    if (css[i] === '{') depth++
    else if (css[i] === '}') {
      depth--
      if (depth === 0) return i
    }
  }
  return -1
}

/** parseRules flattens a stylesheet to its selector/body pairs, descending into
 * the conditional group rules (`@media`, `@supports`, `@layer`, `@container`)
 * and skipping the rest (`@keyframes`, `@font-face`), whose bodies carry no
 * scroller. */
function parseRules(css: string): Array<{ selector: string; body: string }> {
  const out: Array<{ selector: string; body: string }> = []
  let i = 0
  while (i < css.length) {
    const open = css.indexOf('{', i)
    if (open === -1) break
    const close = matchBrace(css, open)
    if (close === -1) break
    const prelude = css.slice(i, open).trim()
    const body = css.slice(open + 1, close)
    i = close + 1
    if (prelude.startsWith('@')) {
      if (/^@(media|supports|layer|container|scope)\b/i.test(prelude)) out.push(...parseRules(body))
      continue
    }
    if (prelude !== '') out.push({ selector: prelude, body })
  }
  return out
}

/** innerScrollDeclarations lists every declaration that makes a selector scroll
 * itself -- `overflow`, `overflow-x` or `overflow-y` set to `auto` or `scroll`,
 * including one axis of a two-value shorthand. */
function innerScrollDeclarations(css: string): Offender[] {
  const out: Offender[] = []
  for (const rule of parseRules(css.replace(/\/\*[\s\S]*?\*\//g, ''))) {
    for (const selector of rule.selector.split(',').map((part) => part.trim())) {
      if (selector === '') continue
      for (const declaration of rule.body.split(';')) {
        const colon = declaration.indexOf(':')
        if (colon === -1) continue
        const property = declaration.slice(0, colon).trim().toLowerCase()
        if (property !== 'overflow' && property !== 'overflow-x' && property !== 'overflow-y') continue
        const value = declaration.slice(colon + 1).trim().toLowerCase()
        if (value.split(/\s+/).some((token) => token === 'auto' || token === 'scroll')) {
          out.push({ selector, property, value })
        }
      }
    }
  }
  return out
}

/** uncoveredOffenders lists the scrollers in `css` that no exception excuses. */
function uncoveredOffenders(css: string): Offender[] {
  return innerScrollDeclarations(css).filter(
    (offender) => !ALLOWED.has(offender.selector) && !PENDING.has(offender.selector),
  )
}

const themeFiles = readdirSync(THEME_DIR)
  .filter((name) => name.endsWith('.css'))
  .sort()

describe('no inner scroll', () => {
  it('refuses an overflow that is outside the list', () => {
    const offenders = uncoveredOffenders('div.some-panel { overflow: auto; }')

    expect(offenders).toEqual([{ selector: 'div.some-panel', property: 'overflow', value: 'auto' }])
  })

  it('finds no uncovered inner scroller in any stylesheet', () => {
    const uncovered: string[] = []
    for (const file of themeFiles) {
      const css = readFileSync(join(THEME_DIR, file), 'utf8')
      for (const offender of uncoveredOffenders(css)) {
        uncovered.push(`${file}: ${offender.selector} { ${offender.property}: ${offender.value} }`)
      }
    }

    expect(uncovered).toEqual([])
  })

  it('keeps every pending row until its task removes the scroller', () => {
    const found = new Set<string>()
    for (const file of themeFiles) {
      for (const offender of innerScrollDeclarations(readFileSync(join(THEME_DIR, file), 'utf8'))) {
        found.add(offender.selector)
      }
    }

    expect([...PENDING.keys()].filter((selector) => !found.has(selector))).toEqual([])
  })
})
