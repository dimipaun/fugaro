// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The repos rule (`console/src/shared/repos.ts`; C-REPOS of
// docs/console-fixes-dec/implementation-plan.md, D3705).
//
// This file runs the same table as the Go half
// (`internal/watch/repos_test.go`, `TestShortRepos`), so the CLI and the
// console spell a run's repositories the same way -- the one rule
// docs/console-fixes-dec/contract-repos.md states.

import { describe, expect, it } from 'vitest'

import { shortRepos } from '../../src/shared/repos'

interface Case {
  readonly name: string
  readonly repo: string
  readonly context: readonly string[]
  readonly max: number
  readonly want: string
}

const CASES: readonly Case[] = [
  { name: 'the written repo only', repo: 'o/api', context: [], max: 2, want: 'api' },
  {
    name: 'the written repo then context, cut at max',
    repo: 'o/api',
    context: ['o/web', 'o/db', 'o/ui'],
    max: 2,
    want: 'api, web +2',
  },
  { name: 'every name fits inside max', repo: 'o/api', context: ['o/web'], max: 2, want: 'api, web' },
  { name: 'max one', repo: 'o/api', context: ['o/web', 'o/db'], max: 1, want: 'api +2' },
  { name: 'max writes every name', repo: 'o/api', context: ['o/web'], max: 5, want: 'api, web' },
  {
    name: 'a collision keeps both owners',
    repo: 'o/api',
    context: ['o2/api', 'o/web'],
    max: 2,
    want: 'o/api, o2/api +1',
  },
  {
    name: 'a collision after the cut still keeps the owner',
    repo: 'o/api',
    context: ['o/web', 'o2/api'],
    max: 2,
    want: 'o/api, web +1',
  },
  {
    name: 'a collision among context names keeps their owners',
    repo: 'o/api',
    context: ['x/web', 'y/web'],
    max: 2,
    want: 'api, x/web +1',
  },
  {
    name: 'the same name twice is written once',
    repo: 'o/api',
    context: ['o/api', 'o/web'],
    max: 2,
    want: 'api, web',
  },
  { name: 'names without owners', repo: 'api', context: ['web', 'db'], max: 2, want: 'api, web +1' },
  { name: 'no repositories', repo: '', context: [], max: 2, want: '' },
]

describe('shortRepos', () => {
  for (const c of CASES) {
    it(c.name, () => {
      expect(shortRepos(c.repo, c.context, c.max)).toBe(c.want)
    })
  }
})
