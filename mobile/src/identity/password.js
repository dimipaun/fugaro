// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Email and password at the identity project (mobile sign-in plan, S2).
//
// **Firebase's own reasons (`EMAIL_NOT_FOUND`) are not passed on**, and whether it
// sends them depends on a setting of the project this app cannot read. A sign-in
// has one refusal for every wrong pair, and a reset for an unknown address answers
// as one that was sent. Two answers still tell: `NOT_CREATED` comes only for an
// address that has an account, and a reset is `RATE_LIMITED` only for one.

import { HTTP_CODES } from './http.js';
import {
  PASSWORD_PROVIDER,
  PROVIDER_CODES,
  claimsOf,
  countOf,
  exchange,
  reasonOf,
  safeJson,
} from './providers.js';

const ACCOUNTS = 'https://identitytoolkit.googleapis.com/v1/accounts';

export const PASSWORD_CODES = Object.freeze({
  ...HTTP_CODES,
  /** The address is not shaped like one. */
  BAD_EMAIL: 'bad-email',
  /** The address and the password do not sign in, whichever of them is why. */
  WRONG_CREDENTIALS: 'wrong-credentials',
  /** No account was created, and an existing one may be why. */
  NOT_CREATED: 'not-created',
  TOO_SHORT: 'password-too-short',
  TOO_WEAK: 'password-too-weak',
  RATE_LIMITED: 'rate-limited',
  /** The session is over, as a password reset ends it. */
  SIGN_IN_AGAIN: 'sign-in-again',
  /** Any other refusal. */
  FAILED: 'failed',
});

const C = PASSWORD_CODES;

/** What each call makes of Firebase's reasons. A reason in no table is `FAILED`. */
const COMMON = {
  INVALID_EMAIL: C.BAD_EMAIL,
  MISSING_EMAIL: C.BAD_EMAIL,
  TOO_MANY_ATTEMPTS_TRY_LATER: C.RATE_LIMITED,
  QUOTA_EXCEEDED: C.RATE_LIMITED,
  RESET_PASSWORD_EXCEED_LIMIT: C.RATE_LIMITED,
};
const SIGN_IN = {
  ...COMMON,
  EMAIL_NOT_FOUND: C.WRONG_CREDENTIALS,
  INVALID_PASSWORD: C.WRONG_CREDENTIALS,
  INVALID_LOGIN_CREDENTIALS: C.WRONG_CREDENTIALS,
  MISSING_PASSWORD: C.WRONG_CREDENTIALS,
  USER_DISABLED: C.WRONG_CREDENTIALS,
  // Only a right password can be told this, so it is not told apart. A reset is
  // the way out of both.
  PASSWORD_DOES_NOT_MEET_REQUIREMENTS: C.WRONG_CREDENTIALS,
};
const CREATE = {
  ...COMMON,
  EMAIL_EXISTS: C.NOT_CREATED,
  MISSING_PASSWORD: C.TOO_SHORT,
  // Firebase's name for a password under its own minimum of six characters.
  WEAK_PASSWORD: C.TOO_SHORT,
  PASSWORD_DOES_NOT_MEET_REQUIREMENTS: C.TOO_WEAK,
};
const SESSION = {
  ...COMMON,
  TOKEN_EXPIRED: C.SIGN_IN_AGAIN,
  INVALID_ID_TOKEN: C.SIGN_IN_AGAIN,
  INVALID_REFRESH_TOKEN: C.SIGN_IN_AGAIN,
  CREDENTIAL_TOO_OLD_LOGIN_AGAIN: C.SIGN_IN_AGAIN,
  USER_NOT_FOUND: C.SIGN_IN_AGAIN,
  USER_DISABLED: C.SIGN_IN_AGAIN,
};

const OK = Object.freeze({ ok: true });

function refuse(code) {
  return Object.freeze({ ok: false, code, field: 'password' });
}

function refusedAs(table, status, reason) {
  if (status === 429) return refuse(C.RATE_LIMITED);
  return refuse(Object.hasOwn(table, reason) ? table[reason] : C.FAILED);
}

/** POST one JSON body to `accounts:<method>`, and read its answer with `parse(status, body)`. */
function post(method, { apiKey, signal }, fields, parse) {
  if (typeof apiKey !== 'string' || apiKey === '') return refuse(PROVIDER_CODES.BAD_CONFIG);
  const request = {
    url: `${ACCOUNTS}:${method}?key=${encodeURIComponent(apiKey)}`,
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(fields),
  };
  return exchange(request, ({ status, body }) => parse(status, safeJson(body)), { signal });
}

/**
 * The session a pair of tokens is, read out of the ID token alone: the address
 * and `email_verified` are then the same token's, which is the one the identity
 * service judges. A password identity's `sub` is its Firebase uid, as the
 * service signs it (`ee/identitysvc/sign.go`).
 */
function sessionOf({ idToken, refreshToken, expiresIn }) {
  const claims = claimsOf(idToken);
  const seconds = countOf(expiresIn);
  const { sub, email, auth_time: authTime } = claims ?? {};
  if (typeof sub !== 'string' || sub === '' || typeof email !== 'string' || email === '') return refuse(C.BAD_RESPONSE);
  if (!Number.isInteger(authTime) || authTime <= 0 || seconds === null) return refuse(C.BAD_RESPONSE);
  if (typeof refreshToken !== 'string' || refreshToken === '') return refuse(C.BAD_RESPONSE);
  return Object.freeze({
    ok: true,
    session: Object.freeze({
      provider: PASSWORD_PROVIDER,
      sub,
      email,
      emailVerified: claims.email_verified === true,
      idToken,
      refreshToken,
      expiresIn: seconds,
      authTime,
    }),
  });
}

/** Sign in, or with `create` make the account: `{ ok, session }`, or a refusal. */
export async function openPassword({ email, password, create, ...options }) {
  return post(create ? 'signUp' : 'signInWithPassword', options, { email, password, returnSecureToken: true }, (status, body) => (
    status === 200 ? sessionOf(body ?? {}) : refusedAs(create ? CREATE : SIGN_IN, status, reasonOf(body))
  ));
}

/** The session a renewal of `session` answered, which is how a confirmed address is learned. */
export function renewedPassword(session, renewed) {
  if (!renewed.ok) return renewed.code === PROVIDER_CODES.SIGN_IN_REFUSED ? refusedAs(SESSION, renewed.status, renewed.reason) : renewed;
  const next = sessionOf(renewed.tokens);
  return next.ok && next.session.sub !== session.sub ? refuse(C.BAD_RESPONSE) : next;
}

/** Have Firebase mail the link that confirms the session's address. */
export async function sendVerification({ idToken, ...options }) {
  return post('sendOobCode', options, { requestType: 'VERIFY_EMAIL', idToken }, (status, body) => (
    status === 200 ? OK : refusedAs(SESSION, status, reasonOf(body))
  ));
}

/** Have Firebase mail a reset link, if the address has an account. */
export async function sendPasswordReset({ email, ...options }) {
  return post('sendOobCode', options, { requestType: 'PASSWORD_RESET', email }, (status, body) => {
    const reason = reasonOf(body);
    if (status === 200 || reason === 'EMAIL_NOT_FOUND' || reason === 'USER_DISABLED') return OK;
    return refusedAs(COMMON, status, reason);
  });
}

/**
 * Delete the account an ID token is for. Firebase asks for a sign-in a few minutes
 * old at most, which is `SIGN_IN_AGAIN`. One that no longer exists is deleted: the
 * answer of an earlier try may have been lost.
 */
export async function deleteAccount({ idToken, ...options }) {
  return post('delete', options, { idToken }, (status, body) => {
    const reason = reasonOf(body);
    return status === 200 || reason === 'USER_NOT_FOUND' ? OK : refusedAs(SESSION, status, reason);
  });
}
