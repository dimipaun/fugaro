// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pairing module's door: a scanned QR to a paired session (task M2; F4,
// O16).
//
// **What a screen gets from here, and what it does not.** `pairProject` runs the
// whole flow and hands back C2's session or a refusal code; `screenFor` turns any
// code -- this flow's, the payload's or C1's -- into the one screen a person
// reads; `readInvite` is exported for the preview, which shows what a link or
// a code names before the person confirms. What is **not** exported is the
// transport: no request builder, no response parser, no `fetch`. A screen
// orchestrates a pairing; it cannot hand a token to a URL of its own, because
// the only request this module makes is built and sent behind this door
// (`session.js`), exactly as M3's session door keeps its refresh.
//
// **Every refusal has a name.** `PAIR_CODES` is the closed set a caller switches
// on, and `PAIRING_SCREENS` covers every one of them plus C1's, so a code the
// service invents later still lands on the generic screen rather than a crash
// (`errors.js`).

export { PAYLOAD_VERSION, PAYLOAD_CODES, readPairingPayload } from './payload.js';
export { DELETE_ACCOUNT_PAGE, isInviteUrl, readInvite } from './link.js';
export { PAIR_CODES, lookupInvite, pairProject } from './session.js';
export { PAIRING_SCREENS, screenFor } from './errors.js';
