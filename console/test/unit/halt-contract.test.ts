// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt's contract (console-fixes-late-nov plan, C-HALT;
// `docs/console-fixes-late-nov/contract-halt.md`).
//
// This is the test the contract is judged by, and it is written **before** the
// types it reads exist: the plan's red step is that this file "does not compile
// before `shared/halt.ts` exists", so every assertion below fails while
// `src/shared/halt.ts` holds nothing.
//
// What it pins, and why each half is here:
//
//   1. **the operation and the member** -- `fleet.halt` and `haltFleet` are one
//      spelling each, and the allow-list task (RH) and the menu (HM1) name them
//      from here rather than from each other;
//   2. **the two argv** -- the count read is `budget.show`'s own argv with
//      `--all`, and the halt is `budget kill --all --reason <reason>`: the one
//      new argv, and the reason is one argument and not shell text;
//   3. **the outcome kinds** -- the closed four, so a later task cannot widen the
//      set by spelling a fifth;
//   4. **the stub** -- `createHaltFleet` has the contract's signature, and the
//      stub answers `cancelled` without spawning a child or opening a window.

import { describe, expect, it } from 'vitest'

import { createHaltFleet } from '../../src/main/halt-stub'
import {
  FLEET_HALT_METHOD,
  FLEET_HALT_OPERATION,
  HALT_COUNT_ARGV,
  HALT_KILL_ARGV,
  HALT_OUTCOME_KINDS,
  HALT_REASON,
} from '../../src/shared/halt'
import type { HaltDeps, HaltFleet, HaltQuestion, HaltRun } from '../../src/shared/halt'

/** FACTORY pins the stub's signature at the type level: it must be a
 * `HaltDeps`-taking factory answering a `HaltFleet`, which is what the handler
 * map and the real factory (HM2) are held to. A stub that took no argument, or
 * answered a bare `HaltOutcome` instead of a promise of one, fails here. */
const FACTORY: (deps: HaltDeps) => HaltFleet = createHaltFleet

/** Observed is what one stub run left behind: the argv it spawned and the
 * questions it opened a window for. Both stay empty for the stub. */
interface Observed {
  readonly spawned: string[][]
  readonly asked: HaltQuestion[]
  readonly deps: HaltDeps
}

/** observed builds the three seams over spies that record what they were
 * handed, so a stub that spawns or asks is visible here. */
function observed(): Observed {
  const spawned: string[][] = []
  const asked: HaltQuestion[] = []
  const deps: HaltDeps = {
    project: 'fugaro',
    spawn: async (argv: readonly string[]): Promise<HaltRun> => {
      spawned.push([...argv])
      return { code: 0, stdout: '', stderr: '' }
    },
    openConfirm: async (question: HaltQuestion): Promise<boolean> => {
      asked.push(question)
      return true
    },
  }
  return { spawned, asked, deps }
}

describe('the halt contract', () => {
  it('names one operation and one member', () => {
    expect(FLEET_HALT_OPERATION).toBe('fleet.halt')
    expect(FLEET_HALT_METHOD).toBe('haltFleet')
    expect(HALT_OUTCOME_KINDS).toEqual(['halted', 'cancelled', 'refused', 'busy'])
  })

  it('the argv constants are the contract’s', () => {
    expect(HALT_COUNT_ARGV).toEqual(['budget', 'show', '--all', '--json'])
    expect(HALT_REASON).toBe('halted from the console')
    expect(HALT_KILL_ARGV).toEqual(['budget', 'kill', '--all', '--reason', HALT_REASON])
    // The reason is one argv word, never a quoted shell string: nothing the
    // console runs goes through a shell, and a word carrying its own quotes would
    // reach `--reason` with them in it.
    expect(HALT_KILL_ARGV[HALT_KILL_ARGV.length - 1]).toBe('halted from the console')
  })

  it('the stub spawns nothing', () => {
    const seen = observed()
    const halt = FACTORY(seen.deps)

    return halt().then((outcome) => {
      expect(outcome).toEqual({ kind: 'cancelled', count: null, error: null })
      expect(seen.spawned).toEqual([])
      expect(seen.asked).toEqual([])
    })
  })
})
