// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The share target's one door (mobile identity and pairing plan, Task X3;
// D2788; M0's U7).
//
// A screen imports `src/share/index.js` and nothing under it, and
// `mobile/index.js` imports only this door when it wires `expo-share-intent`'s
// hook to the receiver. The vocabulary is
// `receive.js`'s: the prefix, the kinds, the refusal codes, the one pure draft
// builder and the receiver factory. There is deliberately no send and no
// mailbox here: the shared bytes wait in X2's composer until the owner presses
// send, and `src/mailbox/`'s `write-path.test.js` holds the app's one write
// path.

export {
  SHARE_CODES,
  SHARE_KINDS,
  SHARE_PREFIX,
  createShareReceiver,
  isShareLink,
  readShare,
  shareDraft,
} from './receive.js';
