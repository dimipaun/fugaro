// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The account's reach, and which screens read it (docs/no-repo-credential-tie,
// T10; R6, D3800/D3801).
//
// **What U2 settled.** The plan named `manage/kinds/repos.ts`, `read.ts` and
// `screens/accountkeys.ts` and left it to this task to find how much of them
// reads the account's *list* rather than the account's name. The grep's answer:
// none of the three reads an account's own reach -- `repos.ts` drew a
// **repository-to-account** pairing from the `repos.ls` document's
// per-repository `claude_accounts` (the local key docs/no-repo-credential-tie
// retires), `accountkeys.ts` reads the account-choice keys alone, and `read.ts`
// is the reader family. The one screen that reads the account's published list
// is `policynotes.ts`, off the `policy.show` node the plan did not name. So the
// change is: the repository pairing goes, the node reader takes the account's
// own `allow_data_to` with the `allow_repos` mirror as its fallback, and this
// file pins both -- and pins that the account keys screen reads no list at all.
//
// **The rule is one rule, and it is `Account.Reach`'s** (internal/projectpolicy):
// the account's own `allow_data_to` where the node states a non-empty list, else
// the `allow_repos` mirror a release-behind writer published. A node written
// either side of the rename therefore draws the same reach, which is what "a
// field never changes meaning" asks of a reader of a document a separately
// deployed binary wrote.

import { describe, expect, it } from 'vitest'

import { reachAt } from '../../src/renderer/manage/kinds/read'
import { REPOS_COLUMNS, reposKind } from '../../src/renderer/manage/kinds/repos'
import { DEFAULT_ACCOUNT_KEY, STAGE_ACCOUNT_KEY, buildAccountKeys } from '../../src/renderer/screens/accountkeys'
import { buildPolicyNotes } from '../../src/renderer/screens/policynotes'

/** policyNode is a `policy.show` document carrying the accounts block one
 * project wrote: the `{project, policy}` object the read answers with. */
function policyNode(accounts: Readonly<Record<string, unknown>>): unknown {
  return { project: 'example', policy: { version: 13, accounts } }
}

describe('reachAt reads an account entry’s reach', () => {
  it('takes the account’s own allow_data_to where the node states one', () => {
    // The node the release after the rename writes: the account's own word
    // alone. A reader that knew only the mirror draws this account as reaching
    // nothing -- the red this task starts from.
    expect(reachAt({ allow_data_to: ['github/acme/app'] })).toEqual(['github/acme/app'])
  })

  it('falls back to the allow_repos mirror a release-behind node carries', () => {
    // The node this release publishes: the mirror alone (Account.MarshalJSON).
    // The console must keep reading it, or every project's reach empties at the
    // rename.
    expect(reachAt({ allow_repos: ['github/acme/app', 'github/acme/tool'] })).toEqual([
      'github/acme/app',
      'github/acme/tool',
    ])
  })

  it('prefers the account’s own word when a node carries both', () => {
    // A node published across the rename carries both spellings; the account's
    // own is the one that decides, exactly as Reach does.
    expect(reachAt({ allow_data_to: ['github/acme/app'], allow_repos: ['github/other/tool'] })).toEqual([
      'github/acme/app',
    ])
  })

  it('treats an empty allow_data_to as absent and reads the mirror', () => {
    // An emptied account's own word falls back to the mirror, which is Reach's
    // rule and not a reader's choice.
    expect(reachAt({ allow_data_to: [], allow_repos: ['github/acme/app'] })).toEqual(['github/acme/app'])
  })

  it('reads an account the node states no list for as reaching nothing', () => {
    expect(reachAt({})).toEqual([])
    // A member of the wrong type is absent, never coerced into a repository.
    expect(reachAt({ allow_data_to: 'github/acme/app' })).toEqual([])
  })
})

describe('the node’s accounts block is read through reachAt', () => {
  it('draws a node whose account carries the new field alone', () => {
    const notes = buildPolicyNotes({
      document: policyNode({ 'team-c': { allow_data_to: ['github/acme/app'] } }),
      doctor: null,
    })
    expect(notes.node.accounts).toEqual([{ name: 'team-c', repos: ['github/acme/app'] }])
  })

  it('keeps drawing a node whose account carries the mirror alone', () => {
    const notes = buildPolicyNotes({
      document: policyNode({ 'team-c': { allow_repos: ['github/acme/app'] } }),
      doctor: null,
    })
    expect(notes.node.accounts).toEqual([{ name: 'team-c', repos: ['github/acme/app'] }])
  })
})

describe('no console screen draws a repository beside its accounts', () => {
  it('gives the repositories kind no accounts column', () => {
    expect(REPOS_COLUMNS.map((column) => column.key)).not.toContain('accounts')
  })

  it('reads no account name out of a repository’s own claude_accounts member', () => {
    // `repos.ls` still carries the member (contract section 6.27), and the kind
    // reads none of it: a repository is never drawn beside the accounts that may
    // serve it (docs/no-repo-credential-tie). The account's own screen is where
    // its reach is shown.
    const [row] = reposKind.decode({
      version: 1,
      repos: [
        {
          canonical: 'github/acme/app',
          claude_accounts: ['ana@example.invalid'],
          published: { admitted: true, pattern: 'github/acme/*' },
          local: { present: true, key: 'acme/app' },
        },
      ],
      allow: { entries: ['github/acme/*'], state: '' },
    })
    expect(row).toBeDefined()
    const drawn = Object.values(row?.cells ?? {}).join(' ')
    expect(drawn).not.toContain('ana@example.invalid')
  })

  it('reads no account’s reach in the review account keys screen', () => {
    // U2's answer for `accountkeys.ts`: it draws the account-choice keys
    // (`default_claude_account`, `stages.*.claude_account`) and nothing of an
    // account's list. A registry row for an account's own `allow_data_to` is
    // ignored -- drawn as no row and never as a repository beside a name.
    const model = buildAccountKeys({
      raw: {
        version: 1,
        settings: [
          { key: DEFAULT_ACCOUNT_KEY, value: 'team-c' },
          { key: 'claude_accounts.team-c.allow_data_to', value: 'github/acme/app' },
          { key: STAGE_ACCOUNT_KEY, value: 'team-c' },
        ],
      },
      because: null,
    })
    expect(model.state).toBe('read')
    expect(model.rows.map((row) => row.key)).toEqual([DEFAULT_ACCOUNT_KEY, STAGE_ACCOUNT_KEY])
    const drawn = model.rows
      .map((row) => (row.value.kind === 'account' ? row.value.name : row.value.kind))
      .join(' ')
    expect(drawn).not.toContain('github/acme/app')
  })
})
