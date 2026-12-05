// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// graph.ts declares its constants before another initializer reads them (GF6,
// PR #4831).
//
// PR #4831 shipped `GRAPH_NO_PAN` *read* in `GRAPH_INITIAL_STATE` and declared
// below it. A module's top-level `const` initializers are evaluated in file
// order, so that read is a temporal-dead-zone error: the module throws while it
// loads and every test file that imports it fails to load too -- four did, and
// `npm run typecheck` failed -- and no test the run wrote looked at the order.
//
// This scan reads `graph.ts` and reports every top-level constant read in
// another top-level initializer on a line before the one that declares it,
// naming the constant, the line it is read on and the line it is declared on.
// The MUTATION case runs it over a fixture of the ordering the defect shipped,
// so the scan is shown red on the defect before it is asked to be green on the
// file.
//
// The rule is about **evaluation**, and a top-level initializer is the whole of
// what evaluates at load, so only initializer text is scanned: a read inside a
// function declaration's default parameter or a method is evaluated when it is
// called, by which time the module is whole. A name inside a comment or a
// string is not a read either, which is what `blankLiterals` is for. The scan
// reads an initializer whole, so a callback an initializer wraps is scanned
// too; the file's only one (in `GRAPH_LEGEND_WORDS`) reads its own parameter,
// so a report here is always a real temporal-dead-zone read.

import { readFileSync } from 'node:fs'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

const FILE = 'graph.ts'
const GRAPH = join(__dirname, '..', '..', 'src', 'renderer', 'screens', FILE)

/** DECLARATION is a top-level `const`, exported or not, and captures its name.
 * The `^` anchor is the top level: a `const` inside a function or a class body
 * is indented and initialised when that body runs, not at load. */
const DECLARATION = /^(?:export )?const\s+([A-Za-z_$][\w$]*)/gm

/** blankLiterals replaces every comment and the text of every string and
 * template with spaces, keeping newlines and keeping the code inside a
 * template's `${...}`. Offsets are preserved, so a line read off the result is
 * the line in the source and a name inside a comment or a string is not a read.
 */
function blankLiterals(source: string): string {
  const out = source.split('')
  const blank = (from: number, to: number): void => {
    for (let at = from; at < to; at += 1) if (out[at] !== '\n') out[at] = ' '
  }
  /** scan blanks the string or template that opens at `from` and returns the
   * offset just past it, or the end of the source when it is unterminated. */
  const scan = (from: number): number => {
    const quote = source[from]
    if (quote !== '`') {
      let at = from + 1
      while (at < source.length && source[at] !== quote && source[at] !== '\n') {
        at += source[at] === '\\' ? 2 : 1
      }
      const end = Math.min(at + 1, source.length)
      blank(from, end)
      return end
    }
    let at = from + 1
    let textFrom = from
    while (at < source.length) {
      const char = source[at]
      if (char === '\\') {
        at += 2
        continue
      }
      if (char === '`') {
        at += 1
        break
      }
      if (char === '$' && source[at + 1] === '{') {
        blank(textFrom, at + 2)
        at = interpolationEnd(at + 2)
        textFrom = at
        continue
      }
      at += 1
    }
    blank(textFrom, at)
    return at
  }
  /** interpolationEnd returns the offset just past the `}` that closes an
   * interpolation whose code starts at `from`, blanking the strings and
   * templates inside it. */
  const interpolationEnd = (from: number): number => {
    let at = from
    let depth = 1
    while (at < source.length) {
      const char = source[at]
      if (char === "'" || char === '"' || char === '`') {
        at = scan(at)
        continue
      }
      if (char === '{') depth += 1
      if (char === '}') {
        depth -= 1
        if (depth === 0) return at + 1
      }
      at += 1
    }
    return at
  }
  let index = 0
  while (index < source.length) {
    const char = source[index]
    if (char === '/' && source[index + 1] === '/') {
      let end = index
      while (end < source.length && source[end] !== '\n') end += 1
      blank(index, end)
      index = end
      continue
    }
    if (char === '/' && source[index + 1] === '*') {
      const close = source.indexOf('*/', index + 2)
      const end = close === -1 ? source.length : close + 2
      blank(index, end)
      index = end
      continue
    }
    if (char === "'" || char === '"' || char === '`') {
      index = scan(index)
      continue
    }
    index += 1
  }
  return out.join('')
}

/** lineOf is the 1-based line of an offset. */
function lineOf(code: string, at: number): number {
  return code.slice(0, at).split('\n').length
}

/** initializerEnd is the offset where the initializer that starts at `from`
 * ends: at the start of the next top-level line. A top-level line begins at
 * column zero, and the only continuation that also sits there is a closing
 * bracket (`})`, `]`, `)`), so a line that begins at column zero with anything
 * else is the next declaration and ends this one. Continuations that are not a
 * closing bracket -- a line broken after `=`, a binary operator or a method
 * chain -- are indented, so they stay inside the statement. */
function initializerEnd(code: string, from: number): number {
  let at = code.indexOf('\n', from)
  while (at !== -1) {
    const next = at + 1
    const char = code[next]
    const closes = char === '}' || char === ')' || char === ']'
    if (char !== undefined && char !== ' ' && char !== '\t' && char !== '\n' && !closes) return next
    at = code.indexOf('\n', next)
  }
  return code.length
}

/** Declaration is one top-level `const`: its name, the line it is declared on,
 * and the [from, to) offsets of its initializer. */
interface Declaration {
  readonly name: string
  readonly line: number
  readonly from: number
  readonly to: number
}

/** declarationsOf is every top-level `const` of blanked code, in file order. */
function declarationsOf(code: string): Declaration[] {
  const found: Declaration[] = []
  for (const match of code.matchAll(DECLARATION)) {
    const at = match.index
    const name = match[1] as string
    const equals = code.indexOf('=', at + match[0].length)
    if (equals === -1) continue
    const from = equals + 1
    found.push({ name, line: lineOf(code, at), from, to: initializerEnd(code, from) })
  }
  return found
}

/** tdzOffences is every top-level constant a top-level initializer reads before
 * the line that declares it, one line each. */
function tdzOffences(file: string, source: string): string[] {
  const code = blankLiterals(source)
  const declared = declarationsOf(code)
  const out: string[] = []
  declared.forEach((decl, index) => {
    const text = code.slice(decl.from, decl.to)
    for (const later of declared.slice(index + 1)) {
      const pattern = new RegExp(`(?<![\\w$.])${later.name}(?![\\w$])`, 'g')
      const hit = pattern.exec(text)
      if (hit === null) continue
      const line = lineOf(code, decl.from + hit.index)
      out.push(`${file}:${String(line)} ${later.name} is read before it is declared at line ${String(later.line)}`)
    }
  })
  return out
}

describe('graph.ts declares every top-level constant before another initializer reads it', () => {
  it('reads every top-level constant, so an empty scan cannot pass', () => {
    const names = declarationsOf(blankLiterals(readFileSync(GRAPH, 'utf8'))).map((decl) => decl.name)
    expect(names).toContain('GRAPH_NO_PAN')
    expect(names).toContain('GRAPH_INITIAL_STATE')
    // The file declares 84 top-level constants; the floor is a non-vacuity
    // guard, not a count that has to move when one is added.
    expect(names.length).toBeGreaterThan(60)
  })

  it('reads no constant before the line that declares it', () => {
    expect(tdzOffences(FILE, readFileSync(GRAPH, 'utf8'))).toEqual([])
  })

  it('fails on the ordering the defect shipped (MUTATION)', () => {
    // PR #4831's ordering: `GRAPH_INITIAL_STATE` reads `GRAPH_NO_PAN` on line 2
    // and `GRAPH_NO_PAN` is declared on line 5.
    const preFix = [
      'export const GRAPH_INITIAL_STATE: GraphState = Object.freeze({',
      '  pan: GRAPH_NO_PAN,',
      '})',
      '',
      'export const GRAPH_NO_PAN: GraphPan = Object.freeze({ x: 0, y: 0 })',
      '',
    ].join('\n')
    expect(tdzOffences(FILE, preFix)).toEqual([
      'graph.ts:2 GRAPH_NO_PAN is read before it is declared at line 5',
    ])
  })

  it('is not fooled by a name in a comment or a string (MUTATION)', () => {
    const quiet = [
      '// GRAPH_LATER is declared below',
      "export const GRAPH_EARLY = 'GRAPH_LATER'",
      'export const GRAPH_LATER = 1',
      '',
    ].join('\n')
    expect(tdzOffences(FILE, quiet)).toEqual([])
  })

  it('reads an initializer that opens on the line after the = (MUTATION)', () => {
    const broken = [
      'export const GRAPH_EARLY =',
      '  GRAPH_LATER + 1',
      'export const GRAPH_LATER = 1',
      '',
    ].join('\n')
    expect(tdzOffences(FILE, broken)).toEqual([
      'graph.ts:2 GRAPH_LATER is read before it is declared at line 3',
    ])
  })
})
