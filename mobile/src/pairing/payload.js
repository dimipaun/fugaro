// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The scanned pairing QR, judged before anything reads it (task M2; F4, O16).
//
// **What the QR is.** `internal/cli/pair_invite.go`'s `pairInviteQR` (P2): `v`,
// the project's mobile endpoint, the invited address, the one-time nonce and
// the fingerprint of the project's consumer key. It carries **no credential**
// (F4): the database URL and the restricted Firebase API key arrive from the
// service on a successful pair, so a photographed code is worth only its one
// invitation and nothing the phone keeps afterwards.
//
// **Why this is a pure function.** "A scanned payload is judged before anything
// reads it" is only a fact about the app if there is no moment in which a
// half-read payload exists. `readPairingPayload` takes the QR's text and returns
// a frozen record or a refusal: it holds no state, takes no port and cannot
// write. The flow (`session.js`) reads exactly what it returned, so the ordering
// is structural rather than a sequence somebody has to keep.
//
// **Why the QR is hostile input.** It is a photographable string on a screen,
// and nothing about it is authenticated: anybody who can show a phone a code can
// show it this one. So every field is bounded and typed, an unknown field is
// refused rather than dropped -- which is what refuses a QR that still carries
// an old bearer credential (`token`, `api_key`, `database_url`) -- a field named
// twice is refused rather than resolved, and the endpoint, which names the host
// the phone will then present an assertion to, must be `https` with a host
// behind it and nothing a reader would have to interpret.

import { audienceOf } from '../../../shared/mobile-session/index.js';
import { isPairedProjectId } from '../continuity/index.js';

import { decodeBase64url } from './base64url.js';

/** A host as the person is shown it, and nothing that could read as a sentence. */
const HOST_RE = /^[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$/;

/** The payload version this build reads. A later format is refused rather than
 * misread, which is the same rule every wire format in this tree keeps. */
export const PAYLOAD_VERSION = 2;

/** The longest QR this app will look at, in code units. The real payload is a
 * few hundred characters; this is a bound rather than a preference, so a
 * hostile string never reaches a native bridge unbounded. */
export const PAYLOAD_MAX_LENGTH = 4096;

/** The longest a pairing endpoint may be, in characters: `shared/url`'s own
 * bound for a link. */
export const ENDPOINT_MAX_LENGTH = 2048;

/** The longest a provider-vouched address may be, in characters (RFC 5321's
 * own bound). */
export const EMAIL_MAX_LENGTH = 254;

/** The nonce's length, which is P2's `pairInviteNonce`: 32 random bytes. */
export const NONCE_BYTES = 32;

/** The fingerprint's length, which is O16's derivation: SHA-256 of the consumer
 * public key, so 32 bytes. */
export const FINGERPRINT_BYTES = 32;

/** How this module refuses. `field` names the QR's own field -- the wire's
 * spelling, `consumer_key_fingerprint` and not `consumerKeyFingerprint`. */
export const PAYLOAD_CODES = Object.freeze({
  /** The scanned value is not a string at all. */
  NOT_A_STRING: 'not-a-string',
  /** The scanned value is empty or only whitespace. */
  EMPTY: 'empty',
  /** The scanned value is longer than `PAYLOAD_MAX_LENGTH`. */
  TOO_LONG: 'too-long',
  /** The scanned value carries a control character or a space. */
  CONTROL_CHARACTER: 'control-character',
  /** The scanned value carries a backslash, which the CLI's writer never emits. */
  BACKSLASH: 'backslash',
  /** The scanned value is not JSON. */
  NOT_JSON: 'not-json',
  /** A field appears in the text more than once. */
  DUPLICATE_FIELD: 'duplicate-field',
  /** The parsed JSON is not an object. */
  NOT_AN_OBJECT: 'not-an-object',
  /** The object carries a field the contract does not name. */
  UNKNOWN_FIELD: 'unknown-field',
  /** The object is missing a field the contract names. */
  MISSING_FIELD: 'missing-field',
  /** A field is present as the wrong kind of value. */
  BAD_TYPE: 'bad-type',
  /** The version is not `PAYLOAD_VERSION`. */
  BAD_VERSION: 'bad-version',
  /** The endpoint is not `https` with a host behind it, or is malformed. */
  BAD_ENDPOINT: 'bad-endpoint',
  /** The address is not one this app could match an identity against. */
  BAD_EMAIL: 'bad-email',
  /** The project id is not one a paired project could be held under. */
  BAD_PROJECT_ID: 'bad-project-id',
  /** The nonce is not 32 bytes of unpadded base64url. */
  BAD_NONCE: 'bad-nonce',
  /** The fingerprint is not 32 bytes of unpadded base64url. */
  BAD_FINGERPRINT: 'bad-fingerprint',
});

/** The fields the payload carries, exactly. An object with any other key is
 * refused: this app reads the ones it knows, and a payload with a field it does
 * not know is a payload written by something else -- including the old QR, whose
 * `token`, `api_key` and `database_url` were credentials. */
export const PAYLOAD_FIELDS = Object.freeze([
  'v',
  'endpoint',
  'email',
  'nonce',
  'consumer_key_fingerprint',
]);

// A control character (0x00-0x1F), a space, or DEL: the QR carries no
// whitespace, and trimming would validate a different string from the one that
// was scanned.
const CONTROL_OR_SPACE = /[\u0000- \u007f]/;

// A name this module is willing to put in a refusal: the payload's own text is
// not always a name to hand back, so only printable ASCII of a bounded length
// reaches the refusal's `field`.
const ECHOABLE_FIELD = /^[!-~]{1,64}$/;

// The fields this module judges on its own are printable ASCII: an endpoint, an
// address and two base64url values. Anything else is a look-alike -- a
// zero-width space in a nonce -- so the rule is ASCII-only rather than
// `Printable` plus a list of exceptions.
const PRINTABLE_ASCII = /^[!-~]+$/;

// An address the app may look for a signed-in identity against. This is a bound
// and not the authority: the service normalises and admits the address
// (`internal/mobileauth.NormalizeEmail` and the project's policy) and answers
// `not_a_member` for one it does not accept. All this has to do is refuse a
// string no invite could name, before it is turned into a screen.
const EMAIL = /^[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$/;

function refuse(code, field) {
  return Object.freeze({ ok: false, code, ...(field === undefined ? {} : { field }) });
}

/**
 * Parse `text` and answer `{ ok: true, payload }` with a frozen record, or a
 * refusal. The record's field names are this module's (`consumerKeyFingerprint`),
 * and `field` on a refusal is the wire's (`consumer_key_fingerprint`): the first
 * is what the rest of the app reads, the second is what a person looking at the
 * QR's own text can find.
 */
export function readPairingPayload(text) {
  return readInvitation(text, { version: PAYLOAD_VERSION, fields: PAYLOAD_FIELDS });
}

/**
 * The same judgement for either spelling of an invitation: the QR's, or the
 * link's (`link.js`), whose field set and version differ.
 */
export function readInvitation(text, { version, fields }) {
  if (typeof text !== 'string') return refuse(PAYLOAD_CODES.NOT_A_STRING);
  if (text.trim().length === 0) return refuse(PAYLOAD_CODES.EMPTY);
  if (text.length > PAYLOAD_MAX_LENGTH) return refuse(PAYLOAD_CODES.TOO_LONG);
  if (CONTROL_OR_SPACE.test(text)) return refuse(PAYLOAD_CODES.CONTROL_CHARACTER);
  // No escape, anywhere. A JSON escape is a way to spell a key or a value that
  // is not the string the payload appears to carry (`pro` is `pro` to the
  // parser), and the CLI's writer emits none -- every field's text is ASCII with
  // no character `json.Marshal` escapes. So a backslash is a payload this
  // command did not write, refused before anything reads it -- and, with it
  // gone, a `"` inside a value is impossible too, which is what makes the
  // "named once" check below exact rather than a heuristic.
  if (text.includes('\\')) return refuse(PAYLOAD_CODES.BACKSLASH);

  // One field, one value. `JSON.parse` lets the last of two equal keys win,
  // silently, so the check is on the text where it is exact (see above) and the
  // needle is the **key**, `"field":`. A value is never followed by a colon, and
  // a field's name inside a longer key does not carry the quote.
  for (const field of fields) {
    if (occurrences(text, `"${field}":`) > 1) return refuse(PAYLOAD_CODES.DUPLICATE_FIELD, field);
  }

  const parsed = parseOnce(text);
  if (!parsed.ok) return parsed;
  const raw = parsed.value;
  if (raw === null || Array.isArray(raw) || typeof raw !== 'object') return refuse(PAYLOAD_CODES.NOT_AN_OBJECT);

  // The field set first, then the fields: a payload carrying something this
  // build does not know -- the old QR's `token`, `api_key` or `database_url` --
  // is refused whole, and never partially read.
  for (const key of Object.keys(raw)) {
    if (fields.includes(key)) continue;
    return refuse(PAYLOAD_CODES.UNKNOWN_FIELD, ECHOABLE_FIELD.test(key) ? key : undefined);
  }
  for (const field of fields) {
    if (!Object.prototype.hasOwnProperty.call(raw, field)) return refuse(PAYLOAD_CODES.MISSING_FIELD, field);
  }

  // Every field is read exactly once, into locals, before any of them is judged:
  // a getter cannot answer one value to a check and another to the record the
  // caller keeps.
  const v = raw.v;
  const endpoint = raw.endpoint;
  const email = raw.email;
  const nonce = raw.nonce;
  const fingerprint = raw.consumer_key_fingerprint;
  const projectId = raw.project_id;

  if (typeof v !== 'number') return refuse(PAYLOAD_CODES.BAD_TYPE, 'v');
  if (v !== version) return refuse(PAYLOAD_CODES.BAD_VERSION, 'v');

  if (typeof endpoint !== 'string') return refuse(PAYLOAD_CODES.BAD_TYPE, 'endpoint');
  if (endpoint.length === 0 || endpoint.length > ENDPOINT_MAX_LENGTH) return refuse(PAYLOAD_CODES.BAD_ENDPOINT, 'endpoint');
  if (!endpoint.startsWith('https://') || !PRINTABLE_ASCII.test(endpoint)) return refuse(PAYLOAD_CODES.BAD_ENDPOINT, 'endpoint');
  // A scheme with a host behind it: `audienceOf` below folds the URL and refuses
  // a userinfo, a query and a fragment, but `https:///path` derives an audience
  // of itself with an empty host, so the host is checked here the way
  // `isHttpsEndpoint` checks it.
  const host = endpoint.slice('https://'.length);
  if (!HOST_RE.test(host.split('/')[0])) return refuse(PAYLOAD_CODES.BAD_ENDPOINT, 'endpoint');
  // `audienceOf` is the contract's own derivation of the audience an assertion
  // must name (F39) and it refuses a userinfo, a query or a fragment; an
  // endpoint it cannot derive one from is one no pairing for it could be signed.
  if (audienceOf(endpoint) === null) return refuse(PAYLOAD_CODES.BAD_ENDPOINT, 'endpoint');

  if (typeof email !== 'string') return refuse(PAYLOAD_CODES.BAD_TYPE, 'email');
  if (email.length === 0 || email.length > EMAIL_MAX_LENGTH || !EMAIL.test(email)) {
    return refuse(PAYLOAD_CODES.BAD_EMAIL, 'email');
  }

  if (fields.includes('project_id')) {
    if (typeof projectId !== 'string') return refuse(PAYLOAD_CODES.BAD_TYPE, 'project_id');
    if (!isPairedProjectId(projectId)) return refuse(PAYLOAD_CODES.BAD_PROJECT_ID, 'project_id');
  }

  if (typeof nonce !== 'string') return refuse(PAYLOAD_CODES.BAD_TYPE, 'nonce');
  if (!decodeBase64url(nonce, NONCE_BYTES).ok) return refuse(PAYLOAD_CODES.BAD_NONCE, 'nonce');

  if (typeof fingerprint !== 'string') return refuse(PAYLOAD_CODES.BAD_TYPE, 'consumer_key_fingerprint');
  if (!decodeBase64url(fingerprint, FINGERPRINT_BYTES).ok) {
    return refuse(PAYLOAD_CODES.BAD_FINGERPRINT, 'consumer_key_fingerprint');
  }

  return Object.freeze({
    ok: true,
    payload: Object.freeze({
      version: v,
      endpoint,
      email,
      nonce,
      consumerKeyFingerprint: fingerprint,
      ...(projectId === undefined ? {} : { projectId }),
    }),
  });
}

/** How many times `needle` occurs in `text`, counted without a regular
 * expression: the needles contain no regex metacharacter that a caller could get
 * wrong, and `indexOf` cannot be made to backtrack. */
function occurrences(text, needle) {
  let count = 0;
  let at = text.indexOf(needle);
  while (at !== -1) {
    count += 1;
    at = text.indexOf(needle, at + needle.length);
  }
  return count;
}

/**
 * `JSON.parse`, and nothing else: every hazard a hostile string could use is
 * refused before this is reached (the text's own shape, the escapes, the
 * duplicate keys), so what is left is a plain parse. `__proto__` is accepted
 * here as the own property it is and refused a line later by the field-set
 * check, which is the same rule as any other name this build does not know.
 */
function parseOnce(text) {
  let value;
  try {
    value = JSON.parse(text);
  } catch {
    return refuse(PAYLOAD_CODES.NOT_JSON);
  }
  return Object.freeze({ ok: true, value });
}
