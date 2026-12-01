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
//   4. **the entry seam** -- `main/halt-entry.ts`, the one import I-HALT changed,
//      re-exports the real factory (`main/halt.ts`) and not the stub that stood
//      there while the halt was being granted: `createHaltFleet` has the
//      contract's signature whichever module answers it, and the two modules are
//      one factory rather than two.

import { describe, expect, it } from 'vitest'

import { createHaltFleet } from '../../src/main/halt-entry'
import { createHaltFleet as REAL_FACTORY } from '../../src/main/halt'
import {
  FLEET_HALT_METHOD,
  FLEET_HALT_OPERATION,
  HALT_COUNT_ARGV,
  HALT_KILL_ARGV,
  HALT_OUTCOME_KINDS,
  HALT_REASON,
} from '../../src/shared/halt'
import type { HaltDeps, HaltFleet } from '../../src/shared/halt'

/** FACTORY pins the entry seam's signature at the type level: what
 * `main/index.ts` imports must be a `HaltDeps`-taking factory answering a
 * `HaltFleet`, which is what the handler map and the real factory are held to.
 * A seam that took no argument, or answered a bare `HaltOutcome` instead of a
 * promise of one, fails here. */
const FACTORY: (deps: HaltDeps) => HaltFleet = createHaltFleet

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

  it('the entry seam re-exports the real factory', () => {
    // Identity and not shape: the wiring in `main/index.ts` needs the *real*
    // factory behind the seam, and a stub that happened to answer the same
    // signature would pass a shape check while spawning nothing (I-HALT).
    expect(FACTORY).toBe(REAL_FACTORY)
    expect(createHaltFleet).toBe(REAL_FACTORY)
  })
})
