// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The app's statement about its crash reports, and the privacy link
// (mobile plan, Task P7.2; D124, D731).
//
// The About page (`src/app/pages.js`) shows `CRASH_NOTICE`, in the owner's words
// of 2026-12-29, and links the privacy page, which holds the full statement:
// what a report carries, to which Firebase project it goes and what is never in
// it. `notice.test.js` holds the short text to that page, and the page to the
// reporters `package.json` carries, so neither can move alone.
//
// Crash reports are on by default and a project can turn them off (D731): the
// switch is the project's published policy, which `crash.js` applies. This file
// is a statement and carries no switch.
//
// A URL leaves this app only through `shared/url`'s validator (D124), never as a
// literal handed to the platform.

import { validateExternalUrl } from '../../../shared/url/index.js';

/** What the app says of its crash reports. */
export const CRASH_NOTICE = 'The app can send crash reports to Fugaro so we can fix them. They never contain '
  + 'your messages, project data or keys. Your project’s admin can turn them off.';

/** The privacy page, as the one URL this app may hand to a browser. */
export const PRIVACY_URL = 'https://fugaro.dev/privacy/';

/** The one host of that page. An installation's own links have their own list (D124). */
const PRIVACY_HOSTS = Object.freeze(['fugaro.dev']);

/**
 * Whether the app may open the privacy page, and why not when it may not.
 *
 * @param {readonly string[]} [hostAllowList] the hosts that may be opened, exactly
 * @returns {{ openable: boolean, url: string, refusal: string|null }} `refusal`
 *   is one of the validator's `URL_REFUSAL` codes
 */
export function privacyLink(hostAllowList = PRIVACY_HOSTS) {
  const verdict = validateExternalUrl(PRIVACY_URL, hostAllowList);
  return {
    openable: verdict.ok === true,
    url: PRIVACY_URL,
    refusal: verdict.ok === true ? null : verdict.code,
  };
}
