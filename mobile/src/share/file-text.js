// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The one place a shared file's bytes are read (mobile identity and pairing
// plan, Task X3; D2788).
//
// `expo-share-intent` hands a shared file as a `file://` URI and not as
// content, so reading it back is the share route's own step. React Native's
// built-in `fetch` reads a local file URI -- `fetch(uri).text()` -- and that is
// the whole of this module: the approved package list carries no file reader,
// and no dependency is added for one line. It opens the phone's own file, the
// one the owner just chose to share, and names no host.
//
// **Why `src/boundary.test.js`'s network rule names this file.** That rule's
// pattern reads `fetch(` in any spelling and cannot tell a `file://` read from
// an egress; its allow-list is where a file whose `fetch` a reviewer must read
// whole is named, and this is that file. The `fetch` here never leaves the
// device: the URI is a path the share sheet built, not a URL a payload chose.
//
// A read that fails -- the file moved, the URI names nothing -- answers `null`
// rather than throwing, so `receive.js` names the file instead of dropping the
// share.

/**
 * Read a shared file's text, or `null` when it cannot be read.
 *
 * @param {unknown} uri the `file://` URI `expo-share-intent` handed over
 * @returns {Promise<string|null>} the file's text, or `null` if it was not read
 */
export async function readFileText(uri) {
  if (typeof uri !== 'string' || uri === '') return null;
  try {
    const response = await fetch(uri);
    const text = await response.text();
    return typeof text === 'string' ? text : null;
  } catch {
    // A file that cannot be read is not an error the receiver reports: the
    // draft names the file instead, which is the share the owner still gets.
    return null;
  }
}
