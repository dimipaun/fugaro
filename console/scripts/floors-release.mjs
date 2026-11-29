#!/usr/bin/env node
// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
//
// The console's version-floor audit (CF2, D3539): a floor in
// console/src/shared/version.ts is a claim about a CLI release that exists, and
// a feature whose command or flag a tag already carries must not be left null,
// or the console keeps the older path on an installation that could run it.
//
// It reads the module as text -- the declarations are the thing audited, and a
// value read by importing would need the whole console build -- and a table
// beside it, floors-table.json, that names the Go source string registering
// each floor's command or flag and the first tag carrying it (recorded by hand
// from `git tag --contains`; nothing here reads git at run time).
//
// It prints one line per table floor still null whose registration is in the
// tree, plus a line for any null floor the table does not cover, and refuses
// nothing: with --check it exits non-zero only when a floor the table marks
// `required` is null, which is the one floor a release cut must not pass.
//
// Plain Node, no dependencies: the release clone runs it with no `npm ci`.
//
//   node scripts/floors-release.mjs [--check] [--root DIR]
//
// --root audits another tree (the tests pass a fixture); it defaults to this
// checkout.

import { readFileSync, existsSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const scriptDir = dirname(fileURLToPath(import.meta.url))

function parseArgs(argv) {
  let check = false
  let root = resolve(scriptDir, '..', '..')
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === '--check') check = true
    else if (arg === '--root') {
      const value = argv[++i]
      if (value === undefined) throw new Error('--root needs a directory')
      root = resolve(value)
    } else throw new Error(`unknown argument ${arg}`)
  }
  return { check, root }
}

// The declarations read as text: `export const NAME: string | null = <value>`.
// A quoted value is a tag (the `v` prefix is the tag's, not the floor's); the
// word `null` is an unset floor.
const DECLARATION = /^export const ([A-Z0-9_]+): string \| null = (?:"([^"]*)"|(null))\s*$/gm

function readFloors(source) {
  const floors = new Map()
  for (const match of source.matchAll(DECLARATION)) {
    floors.set(match[1], match[2] === undefined ? null : match[2])
  }
  return floors
}

function main() {
  const { check, root } = parseArgs(process.argv.slice(2))
  const table = JSON.parse(readFileSync(join(scriptDir, 'floors-table.json'), 'utf8'))
  const excluded = new Set(table.excluded ?? [])
  const floors = readFloors(readFileSync(join(root, 'console', 'src', 'shared', 'version.ts'), 'utf8'))

  const inTable = new Set()
  const lines = []
  let requiredNull = false
  for (const row of table.floors) {
    inTable.add(row.constant)
    const value = floors.get(row.constant)
    // A floor the module does not declare, or one a release has set, is not the
    // audit's to report.
    if (value === undefined || value !== null) continue
    const path = join(root, row.file)
    if (!existsSync(path)) continue
    if (!readFileSync(path, 'utf8').includes(row.registration)) continue
    const floor = row.tag.replace(/^v/, '')
    lines.push(
      `console floor ${row.constant} is null: ${row.file} registers ${row.registration}, shipped in ${row.tag} -- set the floor to ${floor}`,
    )
    if (row.required) requiredNull = true
  }

  // A null floor the table does not name and the exclusions do not cover is a
  // hole in the audit: the release cut cannot list what the table never knew.
  for (const [name, value] of floors) {
    if (value !== null || inTable.has(name) || excluded.has(name)) continue
    lines.push(
      `console floor ${name} is null and is in no floors-table.json row and in no named exclusion: add its Go registration and its first tag, or the release cut cannot name it`,
    )
  }

  for (const line of lines) console.log(line)
  if (check && requiredNull) process.exit(1)
}

main()
