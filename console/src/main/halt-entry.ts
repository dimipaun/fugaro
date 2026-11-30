// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fleet halt's entry point (the console-fixes plan's RH, D3530; the contract
// is `docs/console-fixes-late-nov/contract-halt.md`).
//
// **This module is the import I-HALT changes, and the only one.** `index.ts`
// imports `createHaltFleet` from here, so its handler is `createHaltFleet(deps)`
// whichever factory is behind the re-export: today the stub, whose every call
// answers `cancelled` without spawning anything, and after I-HALT HM2's real
// factory, wired to the confirm window's halt phase and the source's own
// spawner. The seam is a module rather than a line in `index.ts` so that swap is
// one import rather than an edit to the wiring.
//
// **The stub is what makes this reviewable.** The allow-list is granted, the
// preload member exposed and the renderer's menu drawn while no console can yet
// spawn a kill: the granted argv reaches no child until HM2's factory lands.

export { createHaltFleet } from './halt-stub'
