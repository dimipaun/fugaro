// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// One paired project's session, built by M3's own code over fakes (mobile
// identity-pairing plan, task I2).
//
// **Why this file exists.** C2's port shipped with a fixed fake of its own
// (`shared/mobile-session/stub.js`), because the surfaces were written before
// the app could pair a project; I2 deletes it, and this is what the surfaces'
// tests mount instead. The difference is the whole of that task: the stub
// answered the port's shape and nothing else -- no key, no store, no clock, no
// refresh -- while this is `createProjectSession` itself, the class the app
// runs, over a token store that is a variable, a deterministic signature and a
// `fetch` that answers the two mobile routes. A surface tested against it is
// tested against M3: the `signedOut` it hears is M3's own (a refresh answered
// `device_revoked`, or `signOutEverywhere`), the role and the policy it reads
// are rewritten by a real rotation, and `idToken()` really refreshes.
//
// **Off the module's door, deliberately** (`src/voice-session/fake.js`'s rule,
// one directory over): a door that carried this could be mounted by a screen,
// and a screen holding a fake session is a screen drawing a project nobody
// paired with. The app's entry imports it by path where a stand-in is what the
// app has, and a test imports this path directly.
//
// **What it is not.** No device, no Keychain and no network: the store is a
// variable, the device key is a function of the message, and the clock is
// fixed. Every token here is a `not-a-credential-test-` placeholder, because
// the one literal shape this tree refuses in a fixture is a credential's.

import { createProjectSession, signOutEverywhere } from './index.js';

/** The fake project's opaque id: not a name, not a real id. */
export const FAKE_PROJECT_ID = 'fake-project';

/** The fake project's endpoint: `.invalid` is reserved and never resolves. */
export const FAKE_ENDPOINT = 'https://mobile-fake.invalid';

/** The project's restricted Firebase API key, as the pairing answer carries it. */
export const FAKE_API_KEY = 'not-a-credential-test-api-key';

/** The stored device-bound refresh token, before any rotation. */
export const FAKE_REFRESH_TOKEN = 'not-a-credential-test-refresh-token';

/** The ID token the custom-token exchange answers with. A placeholder, not a JWT. */
export const FAKE_ID_TOKEN = 'not-a-credential-test-id-token';

/** The project's Realtime Database URL, as the pairing answer carries it. */
export const FAKE_DATABASE_URL = 'https://fake-default-rtdb.firebaseio.com';

/** The clock every fake session reads unless a caller passes its own. */
export const FAKE_NOW_MS = Date.parse('2026-11-24T12:00:00Z');

/**
 * The policy in C1's shape -- what the pairing answer and a refresh carry --
 * with P6's defaults: the two costly modes, the biometric off and a threshold
 * at 40 percent of the window. The port's own shape (a fraction, and `null` for
 * no threshold) is what `createProjectSession` maps it into, which is the unit
 * change `refresh.js`'s `sessionPolicyOf` owns.
 */
export const FAKE_POLICY = Object.freeze({
  costly_modes: Object.freeze(['pro', 'critical']),
  biometric_on_costly: false,
  compact_threshold_percent: 40,
  crash_reports: true,
});

/** The rotated refresh token a refresh answers with. */
export const FAKE_NEXT_REFRESH_TOKEN = 'not-a-credential-test-next-refresh-token';

/** The custom token a refresh answers with, before the exchange. */
export const FAKE_CUSTOM_TOKEN = 'not-a-credential-test-custom-token';

// Ed25519's signature length, which is what the device key's signature is. The
// value is signature-SHAPED and nothing more: the session checks its length and
// never its arithmetic, and a test that needed a real signature has its own
// key (`devicekey.test.js` is where the platform's Ed25519 is checked).
const SIGNATURE_LENGTH = 64;

/** A token store that is a variable: M3's `store` port, with no Keychain. */
function memoryStore(token) {
  let held = token;
  return Object.freeze({
    get: () => (held === null ? Object.freeze({ ok: false, code: 'absent', field: 'token' }) : Object.freeze({ ok: true, token: held })),
    put: (_projectId, next) => {
      held = next;
      return Object.freeze({ ok: true });
    },
    delete: () => {
      held = null;
      return Object.freeze({ ok: true });
    },
  });
}

/**
 * The device key M3's session signs with: one byte of the message, repeated.
 *
 * Deterministic and dependency-free on purpose -- the port says what
 * `signMessage` returns is the implementation's business, and a fake that
 * walked a curve would be testing the curve. The key is **not** held anywhere
 * and `delete` really forgets it, so a session that signed out refuses
 * afterwards the way a device's does.
 */
function memoryDeviceKey() {
  let live = true;
  return Object.freeze({
    sign: (_projectId, message) =>
      live
        ? Object.freeze({ ok: true, signature: new Uint8Array(SIGNATURE_LENGTH).fill(message[0] ?? 0) })
        : Object.freeze({ ok: false, code: 'absent' }),
    delete: () => {
      live = false;
      return Object.freeze({ ok: true });
    },
  });
}

/** One refresh answer, in C1's shape: the successor tokens, the role and the policy. */
export function refreshAnswer(overrides = {}) {
  return JSON.stringify({
    refresh_token: FAKE_NEXT_REFRESH_TOKEN,
    custom_token: FAKE_CUSTOM_TOKEN,
    expires_in: 3600,
    role: 'operator',
    policy: FAKE_POLICY,
    ...overrides,
  });
}

/** The exchange answer: the ID token and its hour. Firebase's own refresh token
 * is in it and is dropped by the reader (D2783), which is why it is here. */
function exchangeAnswer(idToken) {
  return JSON.stringify({ idToken, refreshToken: 'not-a-credential-test-firebase-refresh', expiresIn: '3600' });
}

/**
 * A `fetch` that answers the three routes the session uses: the refresh, the
 * revoke and Firebase's custom-token exchange.
 *
 * Each answer is overridable, so a test can have the project refuse a rotation
 * (`refresh: { status: 401, body: JSON.stringify({ code: 'device_revoked' }) }`)
 * -- which is how M3's own sign-out is driven here -- or answer a policy the
 * paired one did not carry.
 */
export function fakeFetch({ refresh = { status: 200, body: refreshAnswer() }, revoke = { status: 200, body: '' }, idToken = FAKE_ID_TOKEN } = {}) {
  return async (url) => {
    if (url.includes('/mobile/v1/refresh')) return { status: refresh.status, text: async () => refresh.body };
    if (url.includes('/mobile/v1/revoke-self')) return { status: revoke.status, text: async () => revoke.body };
    return { status: 200, text: async () => exchangeAnswer(idToken) };
  };
}

/**
 * One paired project's session, as M3 builds it.
 *
 * `policy` is C1's shape -- the pairing answer's, not the port's -- and it
 * replaces the fields it names and keeps the rest, so a test that asks for a
 * project with no costly mode still gets the fake's switch and threshold. Every
 * call builds its own store, its own device key and its own listeners, so
 * ending one session leaves the others alone.
 *
 * A value M3 refuses is thrown rather than returned: a fake the real factory
 * would not build is a broken test, and it should say so at the call rather
 * than hand a surface something the app cannot have.
 */
export function pairedSession({
  projectId = FAKE_PROJECT_ID,
  endpoint = FAKE_ENDPOINT,
  role = 'operator',
  policy = {},
  refreshToken = FAKE_REFRESH_TOKEN,
  apiKey = FAKE_API_KEY,
  idToken,
  expiresIn,
  now = () => FAKE_NOW_MS,
  fetch = fakeFetch(),
} = {}) {
  const built = createProjectSession({
    projectId,
    endpoint,
    role,
    policy: { ...FAKE_POLICY, ...policy },
    refreshToken,
    store: memoryStore(refreshToken),
    deviceKey: memoryDeviceKey(),
    apiKey,
    fetch,
    now,
    idToken,
    expiresIn,
  });
  if (!built.ok) throw new TypeError(`pairedSession: ${built.code} at ${built.field}`);
  return built.session;
}

/**
 * End a session this file built, the way the app ends one: M3's own
 * `signOutEverywhere`, which revokes the family at the project, forgets the
 * stored token and the device key, and fires `signedOut` once.
 *
 * It is not a port member and no surface can call it -- a surface learns that a
 * session ended, never ends one -- which is why it is a function here and not
 * something a test reaches on the session value.
 */
export function endSession(session, { fetch = fakeFetch() } = {}) {
  return signOutEverywhere({ projects: [{ endpoint: session.endpoint, session }], fetch });
}
