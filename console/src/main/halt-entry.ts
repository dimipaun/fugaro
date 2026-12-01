// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt's entry point (the console-fixes plan's RH, D3530; the contract
// is `docs/console-fixes-late-nov/contract-halt.md`).
//
// **This module is the import I-HALT changed, and the only one.** `index.ts`
// imports `createHaltFleet` from here, so its handler is `createHaltFleet(deps)`
// whichever factory is behind the re-export: while the halt was being built the
// stub (`halt-stub.ts`, since deleted) answered `cancelled` and spawned nothing,
// and what stands behind it now is the real factory, wired by `index.ts` to the
// confirmation window's halt phase and the CLI's own spawner. The seam is a
// module rather than a line in `index.ts` so that swap was one import rather
// than an edit to the wiring.

export { createHaltFleet } from './halt'
