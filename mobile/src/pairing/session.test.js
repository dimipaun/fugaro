// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pairing flow: scan to paired session (task M2; F4, O6, O16).
//
// The two claims this file exists to hold are the ones a screenshot cannot
// show: **only the invited identity is used** (the assertion is asked for the
// matched identity's id alone, and no other identity's id is ever presented),
// and **the project's consumer key is checked against the QR's fingerprint**
// before anything is stored (O16). The rest is the flow's own shape -- the
// request's body, the refusal codes per screen, and the clean-up of a pairing
// that stopped half-way.

import assert from 'node:assert/strict';
import { createPrivateKey, createPublicKey, randomBytes, createHash, sign as nodeSign } from 'node:crypto';
import test from 'node:test';

import { MemorySecureStore } from '../accounts/secure-store.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { ProjectSessionStore } from '../session/refresh.js';

import { encodeBase64url } from './base64url.js';
import {
  PAIR_CODES,
  buildPairRequest,
  parsePairResponse,
  pairProject,
  pickIdentity,
} from './session.js';

// Node's own Ed25519, so the flow runs against a real primitive rather than a
// fake: the app's is `@noble/curves`, and this suite loads no `node_modules`.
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

const ENDPOINT = 'https://mobile.fugaro.example';
const EMAIL = 'person@fugaro.example';
const NONCE = encodeBase64url(new Uint8Array(32).fill(7));

// The project's consumer public key, and the fingerprint O16 pins it by --
// derived here with Node's own SHA-256, an independent reader of the
// derivation the app compares against.
const CONSUMER_PUBLIC_KEY = new Uint8Array(32).fill(3);
const CONSUMER_FINGERPRINT = encodeBase64url(createHash('sha256').update(Buffer.from(CONSUMER_PUBLIC_KEY)).digest());

function qr(over = {}) {
  return JSON.stringify({
    v: 2,
    endpoint: ENDPOINT,
    email: EMAIL,
    nonce: NONCE,
    consumer_key_fingerprint: CONSUMER_FINGERPRINT,
    ...over,
  });
}

const POLICY = Object.freeze({
  costly_modes: [],
  biometric_on_costly: false,
  compact_threshold_percent: 0,
  crash_reports: false,
});

function sessionBody(over = {}) {
  return JSON.stringify({
    project_id: 'fugaro-example',
    endpoint: ENDPOINT,
    database_url: 'https://fp-1234-default-rtdb.firebaseio.com',
    api_key: 'restricted-key',
    role: 'operator',
    policy: POLICY,
    consumer_public_key: encodeBase64url(CONSUMER_PUBLIC_KEY),
    refresh_token: 'refresh-token-one',
    custom_token: 'custom-token',
    expires_in: 3600,
    ...over,
  });
}

/** A `fetch` that records the one request it was handed and answers `answer`. */
function fetchOnce(answer) {
  const calls = [];
  const port = async (url, init) => {
    calls.push({ url, init });
    return { status: answer.status, text: async () => answer.body };
  };
  port.calls = calls;
  return port;
}

const GOOGLE = Object.freeze({
  id: 'google.sub-one',
  provider: 'google',
  sub: 'sub-one',
  email: EMAIL,
  authTime: 100,
  relay: false,
  usableForPairing: true,
});

const MICROSOFT = Object.freeze({
  id: 'microsoft.sub-two',
  provider: 'microsoft',
  sub: 'sub-two',
  email: 'someone.else@fugaro.example',
  authTime: 200,
  relay: false,
  usableForPairing: true,
});

/** Everything `pairProject` needs, with the ports a test replaces. */
function harness(over = {}) {
  const devicePort = new MemorySecureStore();
  const sessionPort = new MemorySecureStore();
  const seen = [];
  const options = {
    text: qr(),
    identities: { list: async () => ({ ok: true, identities: [MICROSOFT, GOOGLE] }) },
    assertionFor: async (request) => {
      seen.push(request);
      return 'assertion.jwt';
    },
    deviceKey: new DeviceKeyStore({ port: devicePort, ed25519 }),
    projectStore: new ProjectSessionStore(sessionPort),
    ed25519,
    fetch: fetchOnce({ status: 200, body: sessionBody() }),
    now: () => 1_000_000,
    ...over,
  };
  return { options, devicePort, sessionPort, seen };
}

test('the flow pairs, and asks the assertion for the invited identity alone', async () => {
  const { options, devicePort, sessionPort, seen } = harness();
  const paired = await pairProject(options);
  assert.equal(paired.ok, true);
  assert.equal(paired.identityId, GOOGLE.id);
  assert.equal(paired.entry.project_id, 'fugaro-example');
  assert.equal(paired.entry.identity, GOOGLE.id);
  assert.equal(paired.entry.consumer_key_fingerprint, CONSUMER_FINGERPRINT);
  assert.equal(paired.session.project_id, 'fugaro-example');
  assert.equal(paired.session.role, 'operator');

  // The assertion is bound to the invite's nonce and to the endpoint's
  // audience, and handed only the matched identity's id -- the other held
  // identity's id appears nowhere in what left the phone.
  assert.equal(seen.length, 1);
  assert.deepEqual(seen[0], { audience: ENDPOINT, challenge: NONCE, identityId: GOOGLE.id });
  const sent = JSON.parse(options.fetch.calls[0].init.body);
  assert.equal(sent.assertion, 'assertion.jwt');
  assert.equal(sent.nonce, NONCE);
  assert.equal(sent.device_public_key.length > 0, true);
  assert.equal(JSON.stringify(sent).includes(MICROSOFT.id), false);
  assert.equal(options.fetch.calls[0].url, `${ENDPOINT}/mobile/v1/pair`);

  // The device key and the refresh token are stored; the public key sent is
  // the one the adopted seed derives, or the key signing every refresh is not
  // the one the project recorded.
  const store = new DeviceKeyStore({ port: devicePort, ed25519 });
  const held = await store.publicKey('fugaro-example');
  assert.equal(encodeBase64url(held.publicKey), sent.device_public_key);
  assert.deepEqual(sessionPort.keys(), ['fugaro.project-session.fugaro-example']);
});

test('a returned consumer key that does not hash to the QR’s fingerprint is refused, and nothing is stored (O16)', async () => {
  const other = new Uint8Array(32).fill(4);
  const { options, devicePort, sessionPort } = harness({
    fetch: fetchOnce({ status: 200, body: sessionBody({ consumer_public_key: encodeBase64url(other) }) }),
  });
  const paired = await pairProject(options);
  assert.equal(paired.ok, false);
  assert.equal(paired.code, PAIR_CODES.CONSUMER_KEY_MISMATCH);
  assert.equal(paired.field, 'consumer_public_key');
  // The mismatch is caught before anything is written: no device key, no token.
  assert.deepEqual(devicePort.keys(), []);
  assert.deepEqual(sessionPort.keys(), []);
});

test('a service refusal keeps C1’s code, and an unknown one is named as unknown', async () => {
  const refused = await pairProject(
    harness({ fetch: fetchOnce({ status: 403, body: '{"code":"not_a_member"}' }) }).options,
  );
  assert.equal(refused.ok, false);
  assert.equal(refused.code, 'not_a_member');

  const unknown = await pairProject(
    harness({ fetch: fetchOnce({ status: 403, body: '{"code":"invented_later"}' }) }).options,
  );
  assert.equal(unknown.code, PAIR_CODES.UNKNOWN_CODE);

  // The accepted-provider list C1 sends on `provider_not_accepted` travels
  // with the refusal, so the screen can name it.
  const providers = await pairProject(
    harness({
      fetch: fetchOnce({
        status: 403,
        body: '{"code":"provider_not_accepted","accepted_providers":["github","gitlab"]}',
      }),
    }).options,
  );
  assert.equal(providers.code, 'provider_not_accepted');
  assert.deepEqual(providers.acceptedProviders, ['github', 'gitlab']);
});

test('a network that throws is a refusal, not an unhandled rejection', async () => {
  const { options, devicePort } = harness({
    fetch: async () => {
      throw new Error('offline');
    },
  });
  const paired = await pairProject(options);
  assert.equal(paired.code, PAIR_CODES.NETWORK);
  assert.deepEqual(devicePort.keys(), []);
});

test('a pairing that stops after the device key is adopted leaves nothing behind', async () => {
  // The store refuses the write: the device key the flow just adopted must not
  // outlive the pairing that failed, or the next scan is `already-held`.
  const refusing = {
    put: async () => Object.freeze({ ok: false, code: 'store-failed', field: 'token' }),
    delete: async () => Object.freeze({ ok: true }),
  };
  const { options, devicePort } = harness({ projectStore: refusing });
  const paired = await pairProject(options);
  assert.equal(paired.ok, false);
  assert.deepEqual(devicePort.keys(), []);
});

test('re-pairing sends the old device’s ID token and replaces the key it held', async () => {
  const { options, devicePort } = harness({ priorDeviceIdToken: 'prior.id.token' });
  // The phone already holds the project, so its old device key is in the store.
  // The service retires the device that key signs for as it writes the new one,
  // so the store must end up holding the new key and only it -- an `already-held`
  // refusal here is the phone left with a dead device and a discarded key.
  const store = new DeviceKeyStore({ port: devicePort, ed25519 });
  const old = await store.create('fugaro-example');
  assert.equal(old.ok, true);

  const paired = await pairProject(options);
  assert.equal(paired.ok, true);
  const sent = JSON.parse(options.fetch.calls[0].init.body);
  assert.equal(sent.prior_device_id_token, 'prior.id.token');
  const held = await store.publicKey('fugaro-example');
  assert.equal(encodeBase64url(held.publicKey), sent.device_public_key);
  assert.notEqual(encodeBase64url(held.publicKey), encodeBase64url(old.publicKey));

  // ... and the token is absent from a first pairing, rather than empty.
  const first = harness();
  await pairProject(first.options);
  assert.equal('prior_device_id_token' in JSON.parse(first.options.fetch.calls[0].init.body), false);
});

test('a missing port is a wiring defect, refused before anything is read', async () => {
  for (const name of ['identities', 'assertionFor', 'deviceKey', 'projectStore', 'ed25519', 'fetch']) {
    const { options } = harness({ [name]: null });
    const paired = await pairProject(options);
    assert.equal(paired.code, PAIR_CODES.BAD_CONFIG, name);
    assert.equal(paired.field, name, name);
  }
});

test('the identity one invite names is picked out, and only it', () => {
  const picked = pickIdentity({ identities: [MICROSOFT, GOOGLE], email: EMAIL.toUpperCase() });
  assert.equal(picked.ok, true);
  assert.equal(picked.identity.id, GOOGLE.id);

  // Several usable identities with one address: the most recent sign-in wins.
  const older = { ...GOOGLE, id: 'google.old', authTime: 100 };
  const newer = { ...GOOGLE, id: 'google.new', authTime: 500 };
  assert.equal(pickIdentity({ identities: [older, newer], email: EMAIL }).identity.id, newer.id);

  // A relay address has its own prompt (D2785); anything else is "add it".
  const relay = { ...GOOGLE, id: 'apple.sub', relay: true, usableForPairing: false };
  assert.equal(pickIdentity({ identities: [relay], email: EMAIL }).code, PAIR_CODES.RELAY_IDENTITY);
  assert.equal(pickIdentity({ identities: [MICROSOFT], email: EMAIL }).code, PAIR_CODES.NO_IDENTITY);
});

test('the request is C1’s PairRequest, and a bad argument is refused before the network', () => {
  const built = buildPairRequest({
    endpoint: ENDPOINT,
    assertion: 'assertion.jwt',
    nonce: NONCE,
    devicePublicKey: encodeBase64url(new Uint8Array(32).fill(1)),
  });
  assert.equal(built.ok, true);
  assert.equal(built.request.url, `${ENDPOINT}/mobile/v1/pair`);
  assert.equal(built.request.method, 'POST');
  assert.deepEqual(JSON.parse(built.request.body), {
    assertion: 'assertion.jwt',
    endpoint: ENDPOINT,
    nonce: NONCE,
    device_public_key: encodeBase64url(new Uint8Array(32).fill(1)),
  });

  assert.equal(buildPairRequest({ endpoint: 'http://insecure', assertion: 'a', nonce: NONCE, devicePublicKey: 'k' }).code, PAIR_CODES.BAD_ENDPOINT);
  assert.equal(buildPairRequest({ endpoint: ENDPOINT, assertion: '', nonce: NONCE, devicePublicKey: 'k' }).code, PAIR_CODES.ASSERTION_ABSENT);
  assert.equal(buildPairRequest({ endpoint: ENDPOINT, assertion: 'a', nonce: '', devicePublicKey: 'k' }).code, PAIR_CODES.BAD_NONCE);
  assert.equal(buildPairRequest({ endpoint: ENDPOINT, assertion: 'a', nonce: NONCE, devicePublicKey: '' }).code, PAIR_CODES.BAD_CONFIG);
});

test('the answer is read as the session’s bootstrap values, or refused', () => {
  const parsed = parsePairResponse({ status: 200, body: sessionBody(), consumerKeyFingerprint: CONSUMER_FINGERPRINT });
  assert.equal(parsed.ok, true);
  assert.equal(parsed.projectId, 'fugaro-example');
  assert.equal(parsed.refreshToken, 'refresh-token-one');
  assert.equal(parsed.databaseUrl, 'https://fp-1234-default-rtdb.firebaseio.com');
  assert.equal(parsed.expiresIn, 3600);

  assert.equal(parsePairResponse({ status: 200, body: 'not json', consumerKeyFingerprint: CONSUMER_FINGERPRINT }).code, PAIR_CODES.BAD_RESPONSE);
  assert.equal(parsePairResponse({ status: 200, body: sessionBody({ refresh_token: '' }), consumerKeyFingerprint: CONSUMER_FINGERPRINT }).code, PAIR_CODES.BAD_RESPONSE);
  assert.equal(parsePairResponse({ status: 200, body: sessionBody({ expires_in: 0 }), consumerKeyFingerprint: CONSUMER_FINGERPRINT }).code, PAIR_CODES.BAD_RESPONSE);
  assert.equal(parsePairResponse({ status: 200, body: sessionBody({ consumer_public_key: 'short' }), consumerKeyFingerprint: CONSUMER_FINGERPRINT }).code, PAIR_CODES.BAD_RESPONSE);
});
