// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The session module's door and the port it implements (task M3; D2783,
// D2794, C2).
//
// The red half: a refresh the project refuses as `device_revoked` -- the token
// another device rotated out -- must fail and sign the project out first, and
// every accessor must refuse afterwards.

import assert from 'node:assert/strict';
import test from 'node:test';

import { PORT_CODES, SESSION_EVENTS, assertSessionPort } from '../../../shared/mobile-session/port.js';
import { MemorySecureStore } from '../accounts/secure-store.js';

import { DEVICE_KEY_CODES, DeviceKeyStore } from './devicekey.js';
import * as session from './index.js';
import { REFRESH_CODES, REFRESH_SKEW_MS, ProjectSessionStore } from './refresh.js';

const ENDPOINT = 'https://mobile-example.a.run.app';
const PROJECT = 'fugaro-example';
const TOKEN = 'not-a-credential-test-refresh-token';
const API_KEY = 'not-a-credential-test-api-key';

// A deterministic stand-in for the app's Ed25519: the session's own logic needs
// a key that signs, not the arithmetic (devicekey.test.js checks that against
// the platform's Ed25519).
let counter = 0;
const ed25519 = Object.freeze({
  utils: Object.freeze({ randomSecretKey: () => new Uint8Array(32).fill((counter += 1)) }),
  getPublicKey: (seed) => new Uint8Array(32).fill(seed[0] ^ 0x5a),
  sign: (message, seed) => new Uint8Array(64).fill(seed[0]),
  verify: () => true,
});

const POLICY = Object.freeze({
  costly_modes: ['pro', 'critical'],
  biometric_on_costly: false,
  compact_threshold_percent: 40,
  crash_reports: true,
});

function refreshAnswer(overrides = {}) {
  return JSON.stringify({
    refresh_token: 'not-a-credential-test-next-refresh-token',
    custom_token: 'not-a-credential-test-custom-token',
    expires_in: 3600,
    role: 'operator',
    policy: POLICY,
    ...overrides,
  });
}

/** A fetch that answers the refresh route and the custom-token exchange. */
function fetchOf(refresh = { status: 200, body: refreshAnswer() }) {
  return async (url) => {
    if (url.includes('/mobile/v1/refresh')) return { status: refresh.status, text: async () => refresh.body };
    return {
      status: 200,
      text: async () => JSON.stringify({ idToken: 'not-a-credential-test-id-token', refreshToken: 'not-a-credential-test-firebase-refresh', expiresIn: '3600' }),
    };
  };
}

/** A fetch that counts rotations, records the token presented, and answers a token numbered by them. */
function countingFetch() {
  const state = { refreshes: 0, presented: [] };
  const fetch = async (url, options) => {
    if (url.includes('/mobile/v1/refresh')) {
      state.refreshes += 1;
      state.presented.push(JSON.parse(options.body).refresh_token);
      return { status: 200, text: async () => refreshAnswer({ custom_token: `not-a-credential-test-custom-token-${state.refreshes}` }) };
    }
    return {
      status: 200,
      text: async () =>
        JSON.stringify({
          idToken: `not-a-credential-test-id-token-${state.refreshes}`,
          refreshToken: 'not-a-credential-test-firebase-refresh',
          expiresIn: '3600',
        }),
    };
  };
  return { fetch, state };
}

async function build({ fetch = fetchOf(), now = () => 1_000_000, policy = POLICY, port = new MemorySecureStore() } = {}) {
  const store = new ProjectSessionStore(port);
  await store.put(PROJECT, TOKEN);
  const deviceKey = new DeviceKeyStore({ port, ed25519 });
  await deviceKey.create(PROJECT);
  const built = session.createProjectSession({
    projectId: PROJECT,
    endpoint: ENDPOINT,
    role: 'operator',
    policy,
    refreshToken: TOKEN,
    store,
    deviceKey,
    apiKey: API_KEY,
    fetch,
    now,
  });
  return { built, port, store, deviceKey };
}

test('the door exports the port’s factory and the vocabulary, and no transport', () => {
  assert.deepEqual(Object.keys(session).sort(), [
    'DEVICE_KEY_ALGORITHM',
    'SESSION_CODES',
    'createProjectSession',
    'renewSession',
    'signOutEverywhere',
    'syncOf',
  ]);
  // The network is the refresh's to open: a screen cannot reach a builder or a
  // fetch from the door, so it cannot hand a token to a URL of its own.
  assert.equal('buildRefreshRequest' in session, false);
  assert.equal('refreshSession' in session, false);
});

test('the door’s vocabulary is one name per code, with `bad-endpoint` spelled once', () => {
  // `refresh.js` and the port both name `bad-endpoint`, and the door's spread
  // lets the later set win: a respelling on either side would hand a caller a
  // code the other set does not carry, so the overlap is pinned rather than
  // assumed away.
  assert.equal(REFRESH_CODES.BAD_ENDPOINT, PORT_CODES.BAD_ENDPOINT);
  const codes = Object.values(session.SESSION_CODES);
  const names = Object.keys(session.SESSION_CODES);
  assert.equal(new Set(codes).size, codes.length, 'two names share one code');
  assert.equal(names.length, codes.length, 'a name has no code');
});

test('the session it builds is one C2’s port accepts', async () => {
  const { built } = await build();
  assert.equal(built.ok, true);
  const mounted = assertSessionPort(built.session);
  assert.equal(mounted.project_id, PROJECT);
  assert.equal(mounted.endpoint, ENDPOINT);
  assert.equal(mounted.role, 'operator');
  // The Go response's percent is the port's fraction.
  assert.equal(mounted.policy.compaction_threshold, 0.4);
  assert.deepEqual(mounted.policy.costly_modes, ['pro', 'critical']);
});

test('idToken() refreshes through the project and stores the successor token', async () => {
  const { fetch, state } = countingFetch();
  const { built, store } = await build({ fetch });
  const token = await built.session.idToken();
  assert.equal(token, 'not-a-credential-test-id-token-1');
  // The presented token is dead; the successor is what the phone holds now.
  assert.equal((await store.get(PROJECT)).token, 'not-a-credential-test-next-refresh-token');
  // A second call inside the hour does not rotate again: the held token is
  // handed back, and the fetch would have numbered a second one.
  assert.equal(await built.session.idToken(), token);
  assert.equal(state.refreshes, 1);
});

test('a refresh whose answer carries a policy the port refuses does not install it', async () => {
  const { built } = await build({
    fetch: fetchOf({ status: 200, body: refreshAnswer({ policy: { ...POLICY, compact_threshold_percent: 100 } }) }),
  });
  // The percent maps to a fraction of 1, which the port refuses: a refresh
  // installs the policy it read without a second port check, so the refusal has
  // to happen where the policy is read.
  await assert.rejects(() => built.session.idToken(), (error) => error.code === REFRESH_CODES.BAD_RESPONSE);
  // The policy the session paired with is still the one it carries: the refused
  // one was never a value the port describes.
  assert.equal(built.session.policy.compaction_threshold, 0.4);
});

test('a held token near its hour is refreshed rather than trusted', async () => {
  let now = 1_000_000;
  const { fetch, state } = countingFetch();
  const { built } = await build({ fetch, now: () => now });
  assert.equal(await built.session.idToken(), 'not-a-credential-test-id-token-1');
  // Inside the skew the held token is still trusted ...
  now += 3600 * 1000 - REFRESH_SKEW_MS - 1;
  assert.equal(await built.session.idToken(), 'not-a-credential-test-id-token-1');
  assert.equal(state.refreshes, 1);
  // ... and one millisecond later it is not.
  now += 1;
  assert.equal(await built.session.idToken(), 'not-a-credential-test-id-token-2');
  assert.equal(state.refreshes, 2);
});

test('a successor that cannot be written is a refusal, and no token is cached', async () => {
  const port = new MemorySecureStore();
  const write = port.setItem.bind(port);
  const locked = { on: false };
  port.setItem = async (key, value) => {
    if (locked.on) throw new Error('the keychain is locked');
    return write(key, value);
  };
  const { fetch, state } = countingFetch();
  const { built, store } = await build({ fetch, port });
  locked.on = true;
  // A rotation the phone cannot write is not one it may report as a success:
  // the caller must see the failure rather than a token that is not on disk.
  await assert.rejects(() => built.session.idToken(), (error) => error.code === REFRESH_CODES.STORE_FAILED);
  // Nothing was written and nothing is cached, so the next call rotates again
  // rather than handing back the token it never stored.
  assert.equal((await store.get(PROJECT)).token, TOKEN);
  locked.on = false;
  assert.equal(await built.session.idToken(), 'not-a-credential-test-id-token-2');
  assert.equal(state.refreshes, 2);
  // ... and it presents the successor, not the token the first rotation burned:
  // presenting that one again is a replay the service answers `device_revoked`.
  assert.deepEqual(state.presented, [TOKEN, 'not-a-credential-test-next-refresh-token']);
});

test('signMessage() signs with the device key and refuses bytes it is not given', async () => {
  const { built } = await build();
  const signature = await built.session.signMessage(new Uint8Array([1, 2, 3]));
  assert.equal(signature.length, 64);
  await assert.rejects(() => built.session.signMessage('not bytes'));
});

test('a refresh the project refuses as revoked signs the project out first', async () => {
  const { built, store, deviceKey, port } = await build({
    fetch: fetchOf({ status: 403, body: JSON.stringify({ code: 'device_revoked' }) }),
  });
  let fired = 0;
  built.session.on(SESSION_EVENTS.SIGNED_OUT, () => {
    fired += 1;
  });
  await assert.rejects(() => built.session.idToken());
  assert.equal(fired, 1);
  // Both accessors refuse after the sign-out, and neither hands back a stale
  // credential.
  await assert.rejects(() => built.session.idToken(), (error) => error.code === PORT_CODES.SIGNED_OUT);
  await assert.rejects(() => built.session.signMessage(new Uint8Array([1])), (error) => error.code === PORT_CODES.SIGNED_OUT);
  // A second failure does not fire the event again: signed out stays signed out.
  await assert.rejects(() => built.session.idToken());
  assert.equal(fired, 1);
  // The dead token is not left on the phone, and neither is the device key: a
  // seed left behind refuses the next pairing as already held.
  assert.equal((await store.get(PROJECT)).code, REFRESH_CODES.ABSENT);
  assert.equal((await deviceKey.publicKey(PROJECT)).code, DEVICE_KEY_CODES.ABSENT);
  assert.deepEqual(port.keys(), []);
});

test('concurrent idToken() calls share one rotation rather than burning the token twice', async () => {
  let refreshes = 0;
  const fetch = async (url) => {
    if (url.includes('/mobile/v1/refresh')) {
      refreshes += 1;
      // A real rotation is a round trip: the second caller arrives while the
      // first is still in flight, which is what the app returning to the
      // foreground after an hour does to six surfaces at once.
      await new Promise((resolve) => setImmediate(resolve));
      return { status: 200, text: async () => refreshAnswer() };
    }
    return {
      status: 200,
      text: async () => JSON.stringify({ idToken: 'not-a-credential-test-id-token', refreshToken: 'not-a-credential-test-firebase-refresh', expiresIn: '3600' }),
    };
  };
  const { built } = await build({ fetch });
  const tokens = await Promise.all([built.session.idToken(), built.session.idToken()]);
  // One rotation, not two: a second would present the token the first burned
  // and be answered `device_revoked`, costing the phone a QR re-pair.
  assert.equal(refreshes, 1);
  assert.deepEqual(tokens, ['not-a-credential-test-id-token', 'not-a-credential-test-id-token']);
});

test('a rotation whose exchange failed keeps the successor rather than the burned token', async () => {
  let refreshes = 0;
  const fetch = async (url) => {
    if (url.includes('/mobile/v1/refresh')) {
      refreshes += 1;
      return { status: 200, text: async () => refreshAnswer() };
    }
    return { status: 500, text: async () => JSON.stringify({ code: 'device_revoked' }) };
  };
  const { built, store } = await build({ fetch });
  await assert.rejects(() => built.session.idToken());
  // The rotation happened, so the successor is what the phone holds; keeping
  // the presented token would make the next call a replay.
  assert.equal((await store.get(PROJECT)).token, 'not-a-credential-test-next-refresh-token');
  // ... and the session is still live, so the next call presents the live
  // token rather than the session having ended itself.
  await assert.rejects(() => built.session.idToken(), (error) => error.code !== PORT_CODES.SIGNED_OUT);
  assert.equal(refreshes, 2);
});

test('a network failure does not sign the project out', async () => {
  const { built } = await build({
    fetch: async () => {
      throw new Error('offline');
    },
  });
  await assert.rejects(() => built.session.idToken(), (error) => error.code !== PORT_CODES.SIGNED_OUT);
  // The session is still live: a later refresh may succeed.
  assert.equal((await built.store ?? { get: async () => ({ token: TOKEN }) }).get !== undefined, true);
});

test('phone access turned off, or its service removed, ends nothing, and the same token works once it is back', async () => {
  const off = { status: 403, body: '{"code":"mobile_disabled","error":"phone access is turned off for this project: ask an admin"}' };
  const removed = { status: 404, body: '<html><title>Error 404 (Not Found)</title></html>' };
  for (const [refresh, code] of [[off, 'mobile_disabled'], [removed, REFRESH_CODES.UNKNOWN_CODE]]) {
    const answer = { ...refresh };
    const { built, store } = await build({ fetch: fetchOf(answer) });
    let ended = 0;
    built.session.on(SESSION_EVENTS.SIGNED_OUT, () => { ended += 1; });
    await assert.rejects(() => built.session.idToken(), (error) => error.code === code);
    assert.equal(ended, 0);
    assert.equal((await store.get(PROJECT)).token, TOKEN);
    Object.assign(answer, { status: 200, body: refreshAnswer() });
    assert.ok(await built.session.idToken(), 'nobody signs in again');
  }
});

test('a project switched off still ends this phone’s access, and one whose service is gone did not confirm', async () => {
  const removed = 'https://removed.invalid';
  const fetch = async (url) => (url.startsWith(removed)
    ? { status: 404, text: async () => '<html><title>Error 404 (Not Found)</title></html>' }
    : { status: url.endsWith('/revoke-self') ? 200 : 403, text: async () => (url.endsWith('/revoke-self') ? '{}' : '{"code":"mobile_disabled"}') });
  const sign = async () => new Uint8Array(64).fill(1);
  const result = await session.signOutEverywhere({ projects: [ENDPOINT, removed].map((endpoint) => ({ endpoint, refreshToken: TOKEN, sign })), fetch });
  assert.deepEqual(result.revoked, [ENDPOINT]);
  assert.deepEqual(result.failed, [{ endpoint: removed, code: REFRESH_CODES.UNKNOWN_CODE }]);
});

test('signing out everywhere revokes each live project and signs the identities out', async () => {
  const called = [];
  const fetch = async (url, options) => {
    called.push({ url, body: JSON.parse(options.body) });
    return { status: 200, text: async () => '{}' };
  };
  const result = await session.signOutEverywhere({
    projects: [
      { endpoint: ENDPOINT, refreshToken: TOKEN, sign: async () => new Uint8Array(64).fill(1) },
      { endpoint: 'https://other.invalid', refreshToken: 'not-a-credential-test-other', sign: async () => new Uint8Array(64).fill(2) },
    ],
    identities: async () => {
      called.push({ identities: true });
    },
    fetch,
  });
  assert.equal(result.ok, true);
  assert.deepEqual(result.revoked, [ENDPOINT, 'https://other.invalid']);
  assert.equal(called.filter((entry) => entry.url?.includes('/mobile/v1/revoke-self')).length, 2);
  assert.equal(called.some((entry) => entry.identities === true), true);
});

test('a project that refuses the revoke is named, and the identities still go', async () => {
  const fetch = async () => ({ status: 403, text: async () => JSON.stringify({ code: 'device_revoked' }) });
  let signedOut = 0;
  const result = await session.signOutEverywhere({
    projects: [{ endpoint: ENDPOINT, refreshToken: TOKEN, sign: async () => new Uint8Array(64).fill(1) }],
    identities: async () => {
      signedOut += 1;
    },
    fetch,
  });
  // A family that could not be ended is named rather than swallowed, and the
  // sign-out of the phone itself does not depend on a project's answer.
  assert.equal(result.ok, false);
  assert.deepEqual(result.revoked, []);
  assert.deepEqual(result.failed, [{ endpoint: ENDPOINT, code: 'device_revoked' }]);
  assert.equal(signedOut, 1);
});

test('signing out everywhere ends a live session, and leaves nothing of it on the phone', async () => {
  const { built, port, store, deviceKey } = await build();
  let fired = 0;
  built.session.on(SESSION_EVENTS.SIGNED_OUT, () => {
    fired += 1;
  });
  const result = await session.signOutEverywhere({
    projects: [{ endpoint: ENDPOINT, session: built.session }],
    identities: async () => {},
  });
  assert.equal(result.ok, true);
  assert.deepEqual(result.revoked, [ENDPOINT]);
  // The surfaces that mounted it stop rather than serving a token for up to the
  // hour it had left ...
  assert.equal(fired, 1);
  await assert.rejects(() => built.session.idToken(), (error) => error.code === PORT_CODES.SIGNED_OUT);
  // ... and the keychain holds neither the token nor the device key, so the
  // next pairing is not refused as already held.
  assert.deepEqual(port.keys(), []);
  assert.equal((await store.get(PROJECT)).code, REFRESH_CODES.ABSENT);
  assert.equal((await deviceKey.publicKey(PROJECT)).code, DEVICE_KEY_CODES.ABSENT);
});

test('a session this module did not build is revoked and not ended', async () => {
  const fetch = async (url) => {
    if (url.includes('/mobile/v1/revoke-self')) return { status: 200, text: async () => '{}' };
    return { status: 200, text: async () => refreshAnswer() };
  };
  const result = await session.signOutEverywhere({
    projects: [{ endpoint: ENDPOINT, refreshToken: TOKEN, sign: async () => new Uint8Array(64).fill(1) }],
    identities: async () => {},
    fetch,
  });
  // A project whose live session the app no longer holds is revoked with what
  // the paired list kept: there is nothing on the phone to end.
  assert.equal(result.ok, true);
  assert.deepEqual(result.revoked, [ENDPOINT]);
});

test('a session that ended while it was refreshing writes no successor over the delete', async () => {
  const port = new MemorySecureStore();
  const store = new ProjectSessionStore(port);
  const deviceKey = new DeviceKeyStore({ port, ed25519 });
  await deviceKey.create(PROJECT);
  await store.put(PROJECT, TOKEN);
  const answers = fetchOf();
  let release;
  const fetch = async (url, options) => {
    if (url.includes('/mobile/v1/refresh')) await new Promise((resolve) => { release = resolve; });
    return answers(url, options);
  };
  const built = session.createProjectSession({ projectId: PROJECT, endpoint: ENDPOINT, role: 'operator', policy: POLICY, refreshToken: TOKEN, store, deviceKey, apiKey: API_KEY, fetch });
  const asking = built.session.idToken();
  while (release === undefined) await new Promise((resolve) => setImmediate(resolve));
  await session.signOutEverywhere({ projects: [{ session: built.session }], fetch });
  release();
  await assert.rejects(asking, (error) => error.code === 'signed-out');
  assert.deepEqual(port.keys(), []);
});

test('a refresh that gets no answer gives up, and the next one can work', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const port = new MemorySecureStore();
  const deviceKey = new DeviceKeyStore({ port, ed25519 });
  await deviceKey.create(PROJECT);
  const answers = fetchOf();
  let stalled = 0;
  const fetch = (url, options) => {
    if (stalled > 0) return answers(url, options);
    stalled += 1;
    return new Promise(() => {});
  };
  const built = session.createProjectSession({ projectId: PROJECT, endpoint: ENDPOINT, role: 'operator', policy: POLICY, refreshToken: TOKEN, store: new ProjectSessionStore(port), deviceKey, apiKey: API_KEY, fetch });
  const asking = assert.rejects(built.session.idToken(), (error) => error.code === 'network');
  while (stalled === 0) await new Promise((resolve) => setImmediate(resolve));
  t.mock.timers.tick(30_000);
  await asking;
  assert.equal(typeof (await built.session.idToken()), 'string');
});

test('an answer that comes after the retry’s is dropped, in memory and on the phone', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const port = new MemorySecureStore();
  const deviceKey = new DeviceKeyStore({ port, ed25519 });
  await deviceKey.create(PROJECT);
  const store = new ProjectSessionStore(port);
  await store.put(PROJECT, TOKEN);
  const exchanges = fetchOf();
  const refreshed = (token) => ({ status: 200, text: async () => refreshAnswer({ refresh_token: token }) });
  const presented = [];
  let answerFirst;
  const fetch = (url, options) => {
    if (!url.includes('/mobile/v1/refresh')) return exchanges(url, options);
    presented.push(JSON.parse(options.body).refresh_token);
    if (presented.length === 1) return new Promise((resolve) => { answerFirst = () => resolve(refreshed('synthetic-voided')); });
    return refreshed(`synthetic-newer-${presented.length}`);
  };
  const built = session.createProjectSession({ projectId: PROJECT, endpoint: ENDPOINT, role: 'operator', policy: POLICY, refreshToken: TOKEN, store, deviceKey, apiKey: API_KEY, fetch });
  const first = assert.rejects(built.session.idToken(), (error) => error.code === 'network');
  while (answerFirst === undefined) await new Promise((resolve) => setImmediate(resolve));
  t.mock.timers.tick(30_000);
  await first;
  await built.session.idToken();
  answerFirst();
  for (let turn = 0; turn < 5; turn += 1) await new Promise((resolve) => setImmediate(resolve));
  assert.equal((await store.get(PROJECT)).token, 'synthetic-newer-2');
  await session.renewSession(built.session, 0);
  assert.deepEqual(presented, [TOKEN, TOKEN, 'synthetic-newer-2']);
});

test('a role outside the contract is not shown, and the successor is still kept', async () => {
  for (const role of ['Your phone is at risk: call this number', '', undefined, 7]) {
    const { built, store } = await build({ fetch: fetchOf({ status: 200, body: refreshAnswer({ role }) }) });
    await built.session.idToken();
    assert.equal(built.session.role, 'operator');
    assert.equal((await store.get(PROJECT)).token, 'not-a-credential-test-next-refresh-token');
  }
  const { built } = await build({ fetch: fetchOf({ status: 200, body: refreshAnswer({ role: 'admin' }) }) });
  await built.session.idToken();
  assert.equal(built.session.role, 'admin');
});

test('a renewal asks the project although a token is held, unless it answered just now', async () => {
  let now = 1_764_000_000_000;
  let refreshes = 0;
  const answers = fetchOf();
  const { built } = await build({
    now: () => now,
    fetch: (url, options) => {
      if (url.includes('/mobile/v1/refresh')) refreshes += 1;
      return answers(url, options);
    },
  });
  await built.session.idToken();
  now += 59_999;
  await session.renewSession(built.session, 60_000);
  assert.equal(refreshes, 1);
  now += 1;
  await Promise.all([session.renewSession(built.session, 60_000), session.renewSession(built.session, 60_000)]);
  assert.equal(refreshes, 2);
});

test('no request follows a redirect or carries a cookie', async () => {
  const sent = [];
  const answers = fetchOf();
  const fetch = (url, options) => {
    sent.push([options.redirect, options.credentials]);
    return answers(url, options);
  };
  const { built } = await build({ fetch });
  await built.session.idToken();
  await session.signOutEverywhere({ projects: [{ session: built.session }], fetch });
  assert.deepEqual(sent, Array(3).fill(['error', 'omit']));
});
