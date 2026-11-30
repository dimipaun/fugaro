// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt's stub factory (console-fixes-late-nov plan, task C-HALT).
//
// **What this file is.** `createHaltFleet` with the shape the contract fixes
// (`src/shared/halt.ts`, `docs/console-fixes-late-nov/contract-halt.md`) and no
// behaviour at all: it answers `cancelled` and touches nothing else -- it spawns
// no child, opens no window and reads neither of its deps. It exists so that the
// allow-list task (RH) and the menu (HM1) can be built and reviewed against a
// handler that is registered and cannot spend, before the kill path is real:
// `console/src/main/halt-entry.ts` re-exports this factory, and I-HALT swaps that
// re-export for `src/main/halt.ts`'s and deletes this file.
//
// **Why `cancelled` and not a refusal.** `cancelled` is the one outcome a renderer
// draws without anything having happened -- "nothing was halted" -- so a console
// carrying the stub says exactly what is true of it, and no test built on the
// stub can mistake a kill that never ran for one that did. A stub that answered
// `halted` would lie to the one line the menu shows, and a stub that answered
// `refused` would name a cause that is not this build's.

import type { HaltDeps, HaltFleet, HaltOutcome } from '../shared/halt'

/** HALT_STUB_OUTCOME is the one answer the stub gives, and the shape the real
 * factory gives for a Cancel: no count shown, and nothing to explain. */
const HALT_STUB_OUTCOME: HaltOutcome = Object.freeze({
  kind: 'cancelled',
  count: null,
  error: null,
})

/** createHaltFleet is `HaltDeps`' factory before the dialog exists. It reads no
 * dependency: the real factory (HM2) reads all three, and the handler that holds
 * this one is unchanged when I-HALT swaps it. */
export function createHaltFleet(_deps: HaltDeps): HaltFleet {
  return () => Promise.resolve(HALT_STUB_OUTCOME)
}
