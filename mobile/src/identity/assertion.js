// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The identity service's client (mobile plan, S1): one identity's ID token in,
// the assertion for one audience and one challenge out. It is the
// `assertionFor` port `src/pairing/` and `src/continuity/` take.
//
// The wire is `ee/identitysvc/handler.go`'s, whose request field is `audience`
// and which refuses a field it does not know. No refusal carries the token, the
// assertion or the service's message: a refusal may reach a screen.

import { isHttpsEndpoint } from '../continuity/index.js';
import { IDENTITY_SERVICE } from './config.js';
import { HTTP_CODES, bounded } from './http.js';
import { isLapsed } from './lapsed.js';

const ROUTE = '/assertion';

/** A compact JWS, which is all the app checks: the project verifies it. */
const JWS_RE = /^[\w-]+\.[\w-]+\.[\w-]+$/;

const SERVICE_CODES = Object.freeze({
  INVALID_REQUEST: 'invalid_request',
  UNVERIFIED_ID_TOKEN: 'unverified_id_token',
  ASSERTION_UNAVAILABLE: 'assertion_unavailable',
  METHOD_NOT_ALLOWED: 'method_not_allowed',
});

/** The refusals this module returns: the service's and its own. */
export const ASSERTION_CODES = Object.freeze({
  ...SERVICE_CODES,
  /** A refusal that carries none of the service's codes. */
  UNKNOWN_CODE: 'unknown-code',
  /** A service URL that is not `https://` with a host behind it. */
  BAD_ENDPOINT: 'bad-endpoint',
  /** A request that names no ID token. */
  BAD_TOKEN: 'bad-token',
  /** `BAD_RESPONSE` is also a 200 whose body carries no assertion. */
  ...HTTP_CODES,
});

/** Why the port gave no assertion, as far as a person can act on it. */
export const ASSERTION_REFUSALS = Object.freeze({
  /** The phone is offline, or the service did not answer in time. */
  NETWORK: 'network',
  /** The account's session is over: only a new sign-in helps. */
  SIGN_IN_AGAIN: 'sign-in-again',
  ABSENT: 'assertion-absent',
});

const UNREACHED = Object.freeze([HTTP_CODES.NETWORK, HTTP_CODES.TIMEOUT]);

function refuse(code, field) {
  return Object.freeze({ ok: false, code, field });
}

function safeJson(body) {
  try {
    return JSON.parse(body);
  } catch {
    return null;
  }
}

/** Ask the identity service for one assertion: `{ ok, assertion }`, or a refusal. */
export async function requestAssertion({ serviceUrl, idToken, audience, challenge, fetch, timeoutMs, signal: caller }) {
  if (!isHttpsEndpoint(serviceUrl)) return refuse(ASSERTION_CODES.BAD_ENDPOINT, 'serviceUrl');
  if (typeof idToken !== 'string' || idToken === '') return refuse(ASSERTION_CODES.BAD_TOKEN, 'idToken');
  if (typeof audience !== 'string' || audience === '') return refuse(ASSERTION_CODES.INVALID_REQUEST, 'audience');
  if (typeof challenge !== 'string' || challenge === '') return refuse(ASSERTION_CODES.INVALID_REQUEST, 'challenge');
  const answer = await bounded(
    (signal) => fetch(`${serviceUrl}${ROUTE}`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${idToken}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ audience, challenge }),
      // Another host's answer is not the identity service's, and no cookie goes with a token.
      redirect: 'error',
      credentials: 'omit',
      signal,
    }),
    { timeoutMs, signal: caller },
  );
  if (!answer.ok) return answer;
  const parsed = safeJson(answer.body);
  if (answer.status !== 200) {
    const code = parsed?.error?.code;
    return refuse(Object.values(SERVICE_CODES).includes(code) ? code : ASSERTION_CODES.UNKNOWN_CODE, 'response');
  }
  const assertion = parsed?.assertion;
  if (typeof assertion !== 'string' || !JWS_RE.test(assertion)) return refuse(ASSERTION_CODES.BAD_RESPONSE, 'assertion');
  return Object.freeze({ ok: true, assertion });
}

function noAssertion(code, signInAgain) {
  if (signInAgain) return refuse(ASSERTION_REFUSALS.SIGN_IN_AGAIN, 'assertion');
  return refuse(UNREACHED.includes(code) ? ASSERTION_REFUSALS.NETWORK : ASSERTION_REFUSALS.ABSENT, 'assertion');
}

/**
 * The `assertionFor` port over the identities the phone holds (`IdentityStore`):
 * `async ({ audience, challenge, identityId, signal }) => assertion | { ok: false, code }`,
 * the code being one of `ASSERTION_REFUSALS`. Nothing is asked once `signal` is aborted.
 */
export function createAssertionFor({ identities, fetch }) {
  if (typeof identities?.idToken !== 'function') throw new TypeError('an identity store is required');
  if (typeof fetch !== 'function') throw new TypeError('a fetch is required');
  return async ({ audience, challenge, identityId, signal }) => {
    let held;
    try {
      held = await identities.idToken(identityId);
    } catch {
      // Not carried: what the store threw may quote a token.
      return refuse(ASSERTION_REFUSALS.ABSENT, 'assertion');
    }
    if (!held.ok) return noAssertion(held.code, isLapsed(held));
    const signed = await requestAssertion({
      serviceUrl: IDENTITY_SERVICE.url,
      idToken: held.idToken,
      audience,
      challenge,
      fetch,
      signal,
    });
    return signed.ok ? signed.assertion : noAssertion(signed.code, signed.code === ASSERTION_CODES.UNVERIFIED_ID_TOKEN);
  };
}
