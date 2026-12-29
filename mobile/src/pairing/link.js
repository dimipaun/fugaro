// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// An invitation link, judged before anything reads it (mobile sign-in plan, S6).
//
// The link is `https://join.fugaro.dev/#` and the base64url of Go's
// `mobilesession.InviteLink`. It is as hostile as a QR -- anybody can send one --
// so its fields are judged by the QR's own rules (`payload.js`). A refusal never
// carries the link's text: the fragment holds the invitation's nonce.

import { decodeBase64url } from './base64url.js';
import { PAYLOAD_CODES, PAYLOAD_MAX_LENGTH, readInvitation, readPairingPayload } from './payload.js';

const ORIGIN = 'https://join.fugaro.dev';

/** Where a person deletes their account without the app: `join/site/delete-account/`. */
export const DELETE_ACCOUNT_PAGE = `${ORIGIN}/delete-account/`;

/** Go's `InviteLinkBase` and the fragment's mark. */
const PREFIX = `${ORIGIN}/#`;

const LINK_VERSION = 1;

export const LINK_FIELDS = Object.freeze(['v', 'project_id', 'endpoint', 'email', 'nonce', 'consumer_key_fingerprint']);

/** The one code of every link that is not an invitation; `reason` says why. */
export const BAD_LINK = 'bad_link';

/** Whether `url` is the invitation page's, so nothing else may read it. */
export function isInviteUrl(url) {
  return typeof url === 'string' && (url === ORIGIN || url.startsWith(`${ORIGIN}/`) || url.startsWith(`${ORIGIN}#`));
}

function refuse(reason) {
  return Object.freeze({ ok: false, code: BAD_LINK, reason });
}

/** Parse a link: `{ ok: true, payload }` as `readPairingPayload` answers it, or a refusal. */
export function readInviteLink(url) {
  if (typeof url !== 'string') return refuse(PAYLOAD_CODES.NOT_A_STRING);
  if (url.length > PAYLOAD_MAX_LENGTH) return refuse(PAYLOAD_CODES.TOO_LONG);
  if (!url.startsWith(PREFIX)) return refuse('not-an-invite-url');
  const encoded = url.slice(PREFIX.length);
  const decoded = decodeBase64url(encoded, Math.floor((encoded.length * 3) / 4));
  if (!decoded.ok) return refuse(decoded.code);
  // Every field is ASCII, and a byte above it becomes a character no rule accepts.
  const text = Array.from(decoded.bytes, (byte) => String.fromCharCode(byte)).join('');
  const read = readInvitation(text, { version: LINK_VERSION, fields: LINK_FIELDS });
  return read.ok ? read : refuse(read.code);
}

/** Read what a person opened or scanned: a link, or the QR's own text. */
export function readInvite(text) {
  return isInviteUrl(text) ? readInviteLink(text) : readPairingPayload(text);
}
