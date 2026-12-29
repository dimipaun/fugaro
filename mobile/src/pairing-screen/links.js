// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Where invitation links enter the app: the one the app was opened with, and
// each that arrives while it runs. `linking` is Expo's native linking module.

import { isInviteUrl } from '../pairing/index.js';

/** Hand every invitation link to `onLink`, and nothing else. Answers the teardown. */
export function watchInviteLinks({ linking, onLink }) {
  const take = (url) => {
    if (!isInviteUrl(url)) return;
    // The native side keeps the link the app was opened with, nonce and all.
    linking.clearInitialURL();
    onLink(url);
  };
  const subscription = linking.addListener('onURLReceived', ({ url }) => take(url));
  take(linking.getLinkingURL());
  return () => subscription.remove();
}
