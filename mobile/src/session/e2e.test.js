// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The end-to-end join: identity, pairing, session and continuity as one flow
// (plan task I1; D2783, D2784, D2790, D2794, O6, O16).
//
// **What this file is.** The four module families the app pairs, refreshes,
// revokes and restores with are exercised here against each other and against
// nothing else: the identity store signs in, `pairProject` turns a scanned QR
// into a session, the session rotates its token and signs a revoke-self, and
// `restoreIdentity` rebuilds a session on a new device. No module is doubled:
// the only fakes are the true edges the modules already declare a seam for --
// the identity project's sign-in exchange and its assertion signer, the
// project's own mobile routes over `fetch`, platform secure storage, and the
// Ed25519 primitive -- so a change to how one module talks to the next breaks
// this file rather than passing on a stub that agrees with nothing.
//
// **Why the signatures are verified rather than trusted.** Each request that
// carries a device signature is checked here against the device's public key
// with Node's own Ed25519, over `signatureMessage(purpose, value)` recomputed
// from the token in the body: that is what pins O6's purpose binding (a refresh
// is not a revoke) and the Go service's proof of possession, end to end, rather
// than only that some bytes were posted.

import assert from 'node:assert/strict';
import { createPrivateKey, createPublicKey, randomBytes, sign as nodeSign, verify as nodeVerify } from 'node:crypto';
import test from 'node:test';

import { ROUTES, SIGNATURE_PURPOSES, audienceOf, signatureMessage } from '../../../shared/mobile-session/index.js';
import { PORT_CODES, SESSION_EVENTS } from '../../../shared/mobile-session/port.js';
import { MemorySecureStore, MemorySettingsStore, IdentitySessionStore } from '../accounts/index.js';
import { PROVIDER_CODES } from '../identity/providers.js';
import { IdentityStore } from '../identity/store.js';
import { consumerKeyFingerprint, restoreIdentity } from '../continuity/index.js';
import { PairedListStore, recordPairing } from '../continuity/sync.js';
import { encodeBase64url } from '../pairing/base64url.js';
import { PAIR_CODES, pairProject } from '../pairing/session.js';

import { DEVICE_KEY_CODES, DeviceKeyStore } from './devicekey.js';
import { createProjectSession, signOutEverywhere } from './index.js';
import { CUSTOM_TOKEN_ENDPOINT, ProjectSessionStore, REFRESH_CODES } from './refresh.js';

const ENDPOINT = 'https://mobile.fugaro.example';
const EMAIL = 'person@fugaro.example';
const IDENTITY_ID = 'google.com.sub-one';
const PROJECT = 'fugaro-example';
const API_KEY = 'not-a-credential-test-api-key';
const IDENTITY_API_KEY = 'not-a-credential-test-identity-api-key';
const DATE = Date.parse('2026-11-24T12:00:00Z');

// The one provider token the fake identity project accepts, and the QR's nonce:
// a fresh 32-byte value, generated in-test like every value here.
const SIGN_IN_TOKEN = 'not-a-credential-test-idp-token';
const NONCE = encodeBase64url(new Uint8Array(32).fill(7));

const TOKEN = 'not-a-credential-test-refresh-token';
const NEXT_TOKEN = 'not-a-credential-test-next-refresh-token';
const RESTORED_TOKEN = 'not-a-credential-test-restored-refresh-token';
const CUSTOM_TOKEN = 'not-a-credential-test-custom-token';
const ID_TOKEN = 'not-a-credential-test-id-token';
const CHALLENGE = 'not-a-credential-test-challenge';
const ASSERTION = 'not-a-credential-test-assertion';
const DATABASE_URL = 'https://example-default-rtdb.firebaseio.com';

const POLICY = Object.freeze({
  costly_modes: Object.freeze(['pro']),
  biometric_on_costly: false,
  compact_threshold_percent: 40,
  crash_reports: true,
});

// The project's consumer public key, and the fingerprint O16 pins it by -- the
// app's own derivation, which both the QR and the restore answer are checked
// against (`internal/cli/pair_invite.go`, `internal/credsvc/mobile_pair.go`).
const CONSUMER_KEY = new Uint8Array(32).fill(7);
const FINGERPRINT = consumerKeyFingerprint(encodeBase64url(CONSUMER_KEY)).fingerprint;

const PAIR_ENTRY = Object.freeze({
  project_id: PROJECT,
  endpoint: ENDPOINT,
  identity: IDENTITY_ID,
  consumer_key_fingerprint: FINGERPRINT,
});

// Node's own Ed25519, the seam `session/devicekey.js` declares: the flow runs
// against a real primitive and the signatures it posts are verified with the
// same one, so nothing here trusts a fake that agrees with the signer.
const PKCS8 = Buffer.from('302e020100300506032b657004220420', 'hex');
const SPKI = Buffer.from('302a300506032b6570032100', 'hex');

function privateKeyOf(seed) {
  return createPrivateKey({ key: Buffer.concat([PKCS8, Buffer.from(seed)]), format: 'der', type: 'pkcs8' });
}

const ed25519 = Object.freeze({
  utils: Object.freeze({ randomSecretKey: () => new Uint8Array(randomBytes(32)) }),
  getPublicKey(seed) {
    const spki = createPublicKey(privateKeyOf(seed)).export({ format: 'der', type: 'spki' });
    return new Uint8Array(spki.subarray(SPKI.length));
  },
  sign(message, seed) {
    return new Uint8Array(nodeSign(null, Buffer.from(message), privateKeyOf(seed)));
  },
});

/** Does `signature` verify as `publicKey`'s over `message`? Node's own reader. */
function signedBy(message, signature, publicKey) {
  const key = createPublicKey({ key: Buffer.concat([SPKI, Buffer.from(publicKey)]), format: 'der', type: 'spki' });
  return nodeVerify(null, Buffer.from(message), key, Buffer.from(signature, 'base64url'));
}

function answer({ status, body }) {
  return { status, text: async () => body };
}

function qr(over = {}) {
  return JSON.stringify({
    v: 2,
    endpoint: ENDPOINT,
    email: EMAIL,
    nonce: NONCE,
    consumer_key_fingerprint: FINGERPRINT,
    ...over,
  });
}

/** One project-session answer, which pair and restore both carry. */
function sessionAnswer(over = {}) {
  return JSON.stringify({
    project_id: PROJECT,
    endpoint: ENDPOINT,
    database_url: DATABASE_URL,
    api_key: API_KEY,
    role: 'operator',
    policy: POLICY,
    consumer_public_key: encodeBase64url(CONSUMER_KEY),
    refresh_token: TOKEN,
    custom_token: CUSTOM_TOKEN,
    expires_in: 3600,
    ...over,
  });
}

function refreshAnswer() {
  return JSON.stringify({
    refresh_token: NEXT_TOKEN,
    custom_token: `${CUSTOM_TOKEN}-2`,
    expires_in: 3600,
    role: 'operator',
    policy: POLICY,
  });
}

function exchangeAnswer() {
  return JSON.stringify({ idToken: ID_TOKEN, refreshToken: 'not-a-credential-test-firebase-refresh', expiresIn: '3600' });
}

/**
 * The project's mobile routes over a `fetch`, recording every request.
 *
 * A rotation **spends the token it presents** (D2783): a second presentation of
 * the same token is the replay the service answers `device_revoked`, which is
 * what the replay test drives below. Every answer is overridable, so a test can
 * have a project refuse a restore as strict.
 */
function project(over = {}) {
  const calls = [];
  const spent = new Set();
  const port = async (url, options = {}) => {
    const body = options.body === undefined ? undefined : JSON.parse(options.body);
    calls.push({ url, method: options.method, body });
    if (url.endsWith(ROUTES.PAIR)) return answer(over.pair ?? { status: 200, body: sessionAnswer() });
    if (url.endsWith(ROUTES.REFRESH)) {
      if (spent.has(body.refresh_token)) return answer({ status: 403, body: JSON.stringify({ code: 'device_revoked' }) });
      spent.add(body.refresh_token);
      return answer(over.refresh ?? { status: 200, body: refreshAnswer() });
    }
    if (url.endsWith(ROUTES.REVOKE_SELF)) return answer(over.revoke ?? { status: 200, body: '' });
    if (url.endsWith(ROUTES.RESTORE_CHALLENGE)) {
      return answer(over.challenge ?? { status: 200, body: JSON.stringify({ challenge: CHALLENGE, expires_in: 600 }) });
    }
    if (url.endsWith(ROUTES.RESTORE)) {
      return answer(over.restore ?? { status: 200, body: sessionAnswer({ refresh_token: RESTORED_TOKEN }) });
    }
    if (url.startsWith(CUSTOM_TOKEN_ENDPOINT)) return answer({ status: 200, body: exchangeAnswer() });
    throw new Error(`the fake project has no answer for ${url}`);
  };
  port.calls = calls;
  return port;
}

/**
 * Everything the flow needs, over one in-memory Keychain: the identity store,
 * the two session stores, the paired list and the device key. The sign-in
 * exchange is the identity project's edge and the assertion signer is its own;
 * both are fakes, and the modules above them are the real ones.
 */
function harness({ fetch = project(), assertionFor = async () => ASSERTION } = {}) {
  const keychain = new MemorySecureStore();
  const identity = new IdentityStore({
    settings: new MemorySettingsStore(),
    sessions: new IdentitySessionStore(keychain),
    apiKey: IDENTITY_API_KEY,
    signIn: async ({ provider, idToken }) => {
      if (provider !== 'google.com' || idToken !== SIGN_IN_TOKEN) {
        return Object.freeze({ ok: false, code: PROVIDER_CODES.SIGN_IN_REFUSED, field: 'idToken' });
      }
      return Object.freeze({
        ok: true,
        session: {
          provider: 'google.com',
          sub: 'sub-one',
          email: EMAIL,
          authTime: 1_764_000_000,
          idToken: 'not-a-credential-test-identity-id-token',
          refreshToken: 'not-a-credential-test-identity-refresh-token',
          expiresIn: 3600,
        },
      });
    },
    refresh: async () => Object.freeze({ ok: false, code: PROVIDER_CODES.SIGN_IN_REFUSED, field: 'refreshToken' }),
  });
  return {
    keychain,
    identity,
    list: new PairedListStore({ port: keychain }),
    deviceKey: new DeviceKeyStore({ port: keychain, ed25519 }),
    projectStore: new ProjectSessionStore(keychain),
    fetch,
    assertionFor,
  };
}

/** Sign the fake identity in, which is the identity project's sign-in edge. */
function signIn(h) {
  return h.identity.add({ provider: 'google.com', idToken: SIGN_IN_TOKEN });
}

function pairWith(h) {
  return pairProject({
    text: qr(),
    identities: h.identity,
    assertionFor: h.assertionFor,
    deviceKey: h.deviceKey,
    projectStore: h.projectStore,
    ed25519,
    fetch: h.fetch,
    now: () => DATE,
  });
}

test('sign in, pair, refresh and revoke run through the real identity, pairing, session and continuity modules', async () => {
  const asked = [];
  const h = harness({ assertionFor: async (request) => (asked.push(request), ASSERTION) });
  const signedIn = await signIn(h);
  assert.equal(signedIn.ok, true);
  assert.equal(signedIn.identity.id, IDENTITY_ID);
  // The identity token is obtainable from the real store, which is what a
  // sync-on restore would present at the identity project.
  const identityToken = await h.identity.idToken(IDENTITY_ID);
  assert.equal(identityToken.ok, true);
  assert.equal(identityToken.idToken, 'not-a-credential-test-identity-id-token');

  const paired = await pairWith(h);
  assert.equal(paired.ok, true);
  assert.equal(paired.identityId, IDENTITY_ID);
  assert.equal(paired.session.project_id, PROJECT);
  assert.equal(paired.session.role, 'operator');
  assert.equal(paired.session.policy.compaction_threshold, 0.4);
  // The assertion is bound to the endpoint's audience and the QR's nonce, and
  // asked for the matched identity alone (F39).
  assert.deepEqual(asked, [{ audience: ENDPOINT, challenge: NONCE, identityId: IDENTITY_ID }]);
  assert.equal(asked[0].audience, audienceOf(ENDPOINT));

  // Pairing recorded into continuity's phone list; with sync off nothing is
  // sent to the identity project, which is this flow's own red step.
  const recorded = await recordPairing({ identityId: IDENTITY_ID, entry: paired.entry, sync: false, store: h.list });
  assert.equal(recorded.ok, true);
  assert.equal(recorded.sent, false);
  assert.deepEqual((await h.list.read(IDENTITY_ID)).entries, [{ ...PAIR_ENTRY, name: '' }]);

  const devicePublicKey = (await h.deviceKey.publicKey(PROJECT)).publicKey;

  // A refresh signs the held token with PurposeRefresh and posts it; the
  // successor it answers with is what the phone holds from then on.
  assert.equal(await paired.session.idToken(), ID_TOKEN);
  const refreshed = h.fetch.calls.find((call) => call.url.endsWith(ROUTES.REFRESH));
  assert.equal(refreshed.body.refresh_token, TOKEN);
  assert.equal(signedBy(signatureMessage(SIGNATURE_PURPOSES.REFRESH, TOKEN), refreshed.body.signature, devicePublicKey), true);
  assert.equal((await h.projectStore.get(PROJECT)).token, NEXT_TOKEN);

  // Sign out everywhere revokes the live session: PurposeRevokeSelf over the
  // successor, and the session is gone from the keychain afterwards.
  let fired = 0;
  paired.session.on(SESSION_EVENTS.SIGNED_OUT, () => {
    fired += 1;
  });
  const ended = await signOutEverywhere({
    projects: [{ endpoint: paired.session.endpoint, session: paired.session }],
    identities: async () => {},
    fetch: h.fetch,
  });
  assert.equal(ended.ok, true);
  const revoked = h.fetch.calls.find((call) => call.url.endsWith(ROUTES.REVOKE_SELF));
  assert.equal(revoked.body.refresh_token, NEXT_TOKEN);
  assert.equal(signedBy(signatureMessage(SIGNATURE_PURPOSES.REVOKE_SELF, NEXT_TOKEN), revoked.body.signature, devicePublicKey), true);
  assert.equal(fired, 1);
  await assert.rejects(() => paired.session.idToken(), (error) => error.code === PORT_CODES.SIGNED_OUT);
  assert.equal((await h.projectStore.get(PROJECT)).code, REFRESH_CODES.ABSENT);
  assert.equal((await h.deviceKey.publicKey(PROJECT)).code, DEVICE_KEY_CODES.ABSENT);
});

test('replaying a spent refresh token is refused and ends the session', async () => {
  const h = harness();
  await signIn(h);
  const paired = await pairWith(h);

  // One rotation spends TOKEN (D2783); the successor is what the phone holds.
  assert.equal(await paired.session.idToken(), ID_TOKEN);
  assert.equal((await h.projectStore.get(PROJECT)).token, NEXT_TOKEN);

  // A phone that kept the burned token presents it again -- the replay the
  // service answers `device_revoked`. It is the same device (the same key),
  // because keeping the burned token is a mistake of the phone that rotated it.
  const staleStore = new ProjectSessionStore(new MemorySecureStore());
  await staleStore.put(PROJECT, TOKEN);
  const replay = createProjectSession({
    projectId: PROJECT,
    endpoint: ENDPOINT,
    role: 'operator',
    policy: POLICY,
    refreshToken: TOKEN,
    store: staleStore,
    deviceKey: h.deviceKey,
    apiKey: API_KEY,
    fetch: h.fetch,
    now: () => DATE,
  });
  assert.equal(replay.ok, true);
  let fired = 0;
  replay.session.on(SESSION_EVENTS.SIGNED_OUT, () => {
    fired += 1;
  });
  await assert.rejects(() => replay.session.idToken(), (error) => error.code === REFRESH_CODES.DEVICE_REVOKED);
  assert.equal(fired, 1);
  // The app treats the refusal as the session being gone: the old token is not
  // kept, and every later call refuses.
  assert.equal((await staleStore.get(PROJECT)).code, REFRESH_CODES.ABSENT);
  await assert.rejects(() => replay.session.idToken(), (error) => error.code === PORT_CODES.SIGNED_OUT);
});

test('a new device restores the paired project: challenge, assertion, new key and session', async () => {
  const asked = [];
  const h = harness({ assertionFor: async (request) => (asked.push(request), ASSERTION) });
  // The list a new device of the same person finds: continuity's own store,
  // written at the level a synced keychain backup carries.
  await h.list.put(IDENTITY_ID, [{ ...PAIR_ENTRY, name: 'Example' }]);

  const restored = await restoreIdentity({
    identityId: IDENTITY_ID,
    sync: false,
    store: h.list,
    assertionFor: h.assertionFor,
    deviceKey: h.deviceKey,
    projectStore: h.projectStore,
    fetch: h.fetch,
    now: () => DATE,
  });
  assert.equal(restored.ok, true);
  assert.equal(restored.sessions.length, 1);
  assert.equal(restored.sessions[0].project_id, PROJECT);
  // The challenge was asked for first, and the assertion is bound to it and to
  // the endpoint's audience (F39).
  assert.deepEqual(asked, [{ audience: ENDPOINT, challenge: CHALLENGE, identityId: IDENTITY_ID }]);
  const challenge = h.fetch.calls.find((call) => call.url.endsWith(ROUTES.RESTORE_CHALLENGE));
  assert.equal(challenge.method, 'POST');
  assert.deepEqual(challenge.body, {});
  // The new device's own public key is what the answer's token is bound to, in
  // the one spelling this tree uses.
  const newPublicKey = (await h.deviceKey.publicKey(PROJECT)).publicKey;
  const request = h.fetch.calls.find((call) => call.url.endsWith(ROUTES.RESTORE));
  assert.deepEqual(request.body, {
    assertion: ASSERTION,
    challenge: CHALLENGE,
    device_public_key: encodeBase64url(newPublicKey),
  });
  assert.equal((await h.projectStore.get(PROJECT)).token, RESTORED_TOKEN);

  // ... and the restored session refreshes like any other.
  assert.equal(await restored.sessions[0].idToken(), ID_TOKEN);
});

test('a strict project refuses a silent restore and takes the new device key back', async () => {
  const h = harness({
    fetch: project({ restore: { status: 403, body: JSON.stringify({ code: 'strict_new_device_needs_qr' }) } }),
  });
  await h.list.put(IDENTITY_ID, [{ ...PAIR_ENTRY, name: '' }]);

  const restored = await restoreIdentity({
    identityId: IDENTITY_ID,
    sync: false,
    store: h.list,
    assertionFor: h.assertionFor,
    deviceKey: h.deviceKey,
    projectStore: h.projectStore,
    fetch: h.fetch,
    now: () => DATE,
  });
  // The strict answer is a project's decision, named per project (D2796), and
  // the key the restore drew is taken back -- a key left behind would refuse
  // the QR pairing this person must fall back to as `already-held`.
  assert.equal(restored.ok, false);
  assert.deepEqual(restored.sessions, []);
  assert.deepEqual(restored.failed, [{ project_id: PROJECT, code: 'strict_new_device_needs_qr' }]);
  assert.equal((await h.deviceKey.publicKey(PROJECT)).code, DEVICE_KEY_CODES.ABSENT);
  assert.equal((await h.projectStore.get(PROJECT)).code, REFRESH_CODES.ABSENT);
});

test('an identity-project outage fails new pairings and restores while a paired session keeps refreshing', async () => {
  let outage = false;
  const h = harness({
    assertionFor: async () => {
      if (outage) throw new Error('the identity project is unreachable');
      return ASSERTION;
    },
  });
  await signIn(h);
  const paired = await pairWith(h);
  assert.equal(paired.ok, true);

  outage = true;
  // The refresh signs the held token with the device key and never asks the
  // identity project, so an existing session keeps working.
  assert.equal(await paired.session.idToken(), ID_TOKEN);
  // A new pairing needs an assertion, so it fails at the signer and leaves
  // nothing behind.
  const refusedPair = await pairWith(h);
  assert.equal(refusedPair.code, PAIR_CODES.ASSERTION_ABSENT);
  assert.equal((await h.projectStore.get(PROJECT)).token, NEXT_TOKEN, 'the paired session is untouched');

  // A restore on a new device fails at the signer too, and gives the key back.
  const newDevice = harness({ assertionFor: async () => { throw new Error('down'); } });
  await newDevice.list.put(IDENTITY_ID, [{ ...PAIR_ENTRY, name: '' }]);
  const restored = await restoreIdentity({
    identityId: IDENTITY_ID,
    sync: false,
    store: newDevice.list,
    assertionFor: newDevice.assertionFor,
    deviceKey: newDevice.deviceKey,
    projectStore: newDevice.projectStore,
    fetch: newDevice.fetch,
    now: () => DATE,
  });
  assert.equal(restored.failed[0].code, 'assertion-absent');
  assert.equal((await newDevice.deviceKey.publicKey(PROJECT)).code, DEVICE_KEY_CODES.ABSENT);
});
