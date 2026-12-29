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

const ROUTE = '/assertion';
const TIMEOUT_MS = 15_000;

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
  /** A 200 whose body carries no assertion. */
  BAD_RESPONSE: 'bad-response',
  /** The request could not be made at all. */
  NETWORK: 'network',
  /** The service did not answer in time. */
  TIMEOUT: 'timeout',
});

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

/** One answer's status and body, or the refusal of a request that failed or ran out of time. */
async function send(url, init, fetch, timeoutMs) {
  const controller = new AbortController();
  let timer;
  const expired = new Promise((resolve) => {
    timer = setTimeout(() => {
      // Resolved before the abort, so the rejection it causes cannot win the race.
      resolve(refuse(ASSERTION_CODES.TIMEOUT, 'network'));
      controller.abort();
    }, timeoutMs);
  });
  const answered = (async () => {
    try {
      const response = await fetch(url, { ...init, signal: controller.signal });
      return { ok: true, status: response.status, body: await response.text() };
    } catch {
      // What the platform threw is not carried: it may quote the request.
      return refuse(ASSERTION_CODES.NETWORK, 'network');
    }
  })();
  try {
    return await Promise.race([answered, expired]);
  } finally {
    clearTimeout(timer);
  }
}

/** Ask the identity service for one assertion: `{ ok, assertion }`, or a refusal. */
export async function requestAssertion({ serviceUrl, idToken, audience, challenge, fetch, timeoutMs = TIMEOUT_MS }) {
  if (!isHttpsEndpoint(serviceUrl)) return refuse(ASSERTION_CODES.BAD_ENDPOINT, 'serviceUrl');
  if (typeof idToken !== 'string' || idToken === '') return refuse(ASSERTION_CODES.BAD_TOKEN, 'idToken');
  if (typeof audience !== 'string' || audience === '') return refuse(ASSERTION_CODES.INVALID_REQUEST, 'audience');
  if (typeof challenge !== 'string' || challenge === '') return refuse(ASSERTION_CODES.INVALID_REQUEST, 'challenge');
  const answer = await send(
    `${serviceUrl}${ROUTE}`,
    {
      method: 'POST',
      headers: { Authorization: `Bearer ${idToken}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ audience, challenge }),
      // Another host's answer is not the identity service's, and no cookie goes with a token.
      redirect: 'error',
      credentials: 'omit',
    },
    fetch,
    timeoutMs,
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

/**
 * The `assertionFor` port over the identities the phone holds (`IdentityStore`):
 * `async ({ audience, challenge, identityId }) => assertion | null`. Null is the
 * port's one refusal, which both callers report as an absent assertion.
 */
export function createAssertionFor({ identities, fetch }) {
  if (typeof identities?.idToken !== 'function') throw new TypeError('an identity store is required');
  if (typeof fetch !== 'function') throw new TypeError('a fetch is required');
  return async ({ audience, challenge, identityId }) => {
    let held;
    try {
      held = await identities.idToken(identityId);
    } catch {
      // Not carried: what the store threw may quote a token.
      return null;
    }
    if (!held.ok) return null;
    const signed = await requestAssertion({
      serviceUrl: IDENTITY_SERVICE.url,
      idToken: held.idToken,
      audience,
      challenge,
      fetch,
    });
    return signed.ok ? signed.assertion : null;
  };
}
