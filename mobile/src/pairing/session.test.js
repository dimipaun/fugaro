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
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { MemorySecureStore } from '../accounts/secure-store.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { ProjectSessionStore } from '../session/refresh.js';

import { encodeBase64url } from './base64url.js';
import {
  PAIR_CODES,
  buildPairRequest,
  lookupInvite,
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
    get: async () => Object.freeze({ ok: false, code: 'absent', field: 'token' }),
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

const WIRE = JSON.parse(readFileSync(new URL('../../../shared/mobile-session/vectors.json', import.meta.url), 'utf8')).wire;

function link(over = {}) {
  const fields = {
    v: 1, project_id: 'fugaro-example', endpoint: ENDPOINT, email: EMAIL, nonce: NONCE, consumer_key_fingerprint: CONSUMER_FINGERPRINT, ...over,
  };
  return `https://join.fugaro.dev/#${encodeBase64url(Buffer.from(JSON.stringify(fields)))}`;
}

const found = (over = {}) => fetchOnce({ status: 200, body: JSON.stringify({ ...WIRE.invite_lookup_response, ...over }) });

test('a lookup sends the contract’s request for the invited identity, and reads its answer', async () => {
  const { options, devicePort, sessionPort, seen } = harness({ text: link(), fetch: found() });
  assert.deepEqual(await lookupInvite(options), {
    ok: true, projectId: 'fugaro-example', role: 'operator', expiresAt: Date.parse('2026-12-05T09:00:00Z'),
  });
  assert.deepEqual(seen, [{ audience: ENDPOINT, challenge: NONCE, identityId: GOOGLE.id }]);
  const [{ url, init }] = options.fetch.calls;
  assert.equal(url, `${ENDPOINT}/mobile/v1/invite`);
  assert.equal(init.redirect, 'error');
  assert.equal(init.credentials, 'omit');
  const sent = JSON.parse(init.body);
  assert.deepEqual(Object.keys(sent).sort(), Object.keys(WIRE.invite_lookup_request).sort());
  assert.deepEqual(sent, { assertion: 'assertion.jwt', endpoint: ENDPOINT, nonce: NONCE });
  assert.deepEqual([...devicePort.keys(), ...sessionPort.keys()], []);
});

test('a role this build does not know is not handed on as a word to show', async () => {
  for (const role of ['viewer', 'operator', 'admin']) {
    assert.equal((await lookupInvite(harness({ text: link(), fetch: found({ role }) }).options)).role, role);
  }
  const answer = await lookupInvite(harness({ text: link(), fetch: found({ role: 'verified' }) }).options);
  assert.equal(answer.ok, true);
  assert.equal(answer.role, null);
});

test('a lookup refuses another project’s answer, and one it cannot read', async () => {
  for (const [change, field] of [
    [{ project_id: 'another' }, 'project_id'],
    [{ project_id: '' }, 'project_id'],
    [{ role: '' }, 'role'],
    [{ role: 'x\ny' }, 'role'],
    [{ expires_at: 'soon' }, 'expires_at'],
    [{ expires_at: undefined }, 'expires_at'],
  ]) {
    const refused = await lookupInvite(harness({ text: link(), fetch: found(change) }).options);
    assert.deepEqual(refused, { ok: false, code: PAIR_CODES.BAD_RESPONSE, field });
  }
});

test('a lookup keeps the service’s code, and tells offline apart from sign in again', async () => {
  const ask = (over) => lookupInvite(harness({ text: link(), ...over }).options);
  const expired = await ask({ fetch: fetchOnce({ status: 403, body: '{"code":"invite_expired","message":"m"}' }) });
  assert.equal(expired.code, 'invite_expired');
  assert.equal('message' in expired, false);
  const old = await ask({ fetch: fetchOnce({ status: 403, body: '{"code":"auth_too_old"}' }) });
  assert.equal(old.identityId, GOOGLE.id);
  assert.equal((await ask({ fetch: fetchOnce({ status: 503, body: '<html>' }) })).code, PAIR_CODES.UNKNOWN_CODE);
  assert.equal((await ask({ fetch: async () => { throw new Error(NONCE); } })).code, PAIR_CODES.NETWORK);

  const unasked = found();
  for (const [code, expected] of [
    ['network', PAIR_CODES.NETWORK],
    ['sign-in-again', PAIR_CODES.SIGN_IN_AGAIN],
    ['assertion-absent', PAIR_CODES.ASSERTION_ABSENT],
  ]) {
    const refused = await ask({ fetch: unasked, assertionFor: async () => ({ ok: false, code }) });
    assert.deepEqual(refused, { ok: false, code: expected, field: 'assertion', identityId: GOOGLE.id });
  }
  const other = await ask({ fetch: unasked, identities: { list: async () => ({ ok: true, identities: [MICROSOFT] }) } });
  assert.equal(other.code, PAIR_CODES.NO_IDENTITY);
  assert.equal(unasked.calls.length, 0, 'the project is not asked without an assertion');
});

test('a link pairs as a code does, and never another project than the one it names', async () => {
  const paired = await pairProject(harness({ text: link() }).options);
  assert.equal(paired.entry.project_id, 'fugaro-example');

  const { options, devicePort, sessionPort } = harness({ text: link({ project_id: 'another' }) });
  const refused = await pairProject(options);
  assert.equal(refused.code, PAIR_CODES.BAD_RESPONSE);
  assert.equal(refused.field, 'project_id');
  assert.deepEqual([...devicePort.keys(), ...sessionPort.keys()], []);
});

test('a key held from an earlier pairing is replaced, but never by another address', async () => {
  const again = harness({ text: link(), heldEndpoint: async () => ENDPOINT });
  const store = new DeviceKeyStore({ port: again.devicePort, ed25519 });
  await store.create('fugaro-example');
  assert.equal((await pairProject(again.options)).ok, true);
  const sent = JSON.parse(again.options.fetch.calls[0].init.body);
  assert.equal(encodeBase64url((await store.publicKey('fugaro-example')).publicKey), sent.device_public_key);

  for (const [text, calls] of [[link(), 0], [qr(), 1]]) {
    const other = harness({ text, heldEndpoint: async (projectId) => (projectId === undefined ? null : 'https://other.fugaro.example') });
    const held = new DeviceKeyStore({ port: other.devicePort, ed25519 });
    const before = await held.create('fugaro-example');
    assert.equal((await pairProject(other.options)).code, PAIR_CODES.HELD_ELSEWHERE);
    assert.equal(other.options.fetch.calls.length, calls);
    assert.deepEqual((await held.publicKey('fugaro-example')).publicKey, before.publicKey);
  }
});

test('an engine with no secure random source stops the pairing before anything is sent', async () => {
  const { options } = harness({ ed25519: { ...ed25519, utils: { randomSecretKey: () => { throw new Error('no crypto'); } } } });
  assert.equal((await pairProject(options)).code, PAIR_CODES.BAD_CONFIG);
  assert.equal(options.fetch.calls.length, 0);
});

test('nothing is sent once the caller has left, however late the assertion comes', async () => {
  for (const flow of [lookupInvite, pairProject]) {
    const left = new AbortController();
    const seen = [];
    const { options } = harness({
      text: link(),
      signal: left.signal,
      assertionFor: async ({ signal }) => {
        seen.push(signal);
        left.abort();
        return 'assertion.jwt';
      },
    });
    assert.equal((await flow(options)).code, PAIR_CODES.CANCELLED);
    assert.deepEqual(seen, [left.signal]);
    assert.equal(options.fetch.calls.length, 0);
    // Already gone: no assertion is asked for either.
    assert.equal((await flow(options)).code, PAIR_CODES.CANCELLED);
    assert.equal(seen.length, 1);
  }
});

test('a phone that cannot tell what it holds sends nothing, and says it can be tried again', async () => {
  for (const text of [link(), qr()]) {
    const { options } = harness({ text, heldEndpoint: async () => { throw new Error('store-failed'); } });
    assert.equal((await pairProject(options)).code, PAIR_CODES.HELD_UNREADABLE);
    assert.equal(options.fetch.calls.length, 0);
  }
});

test('the old key is kept until the new pairing is saved', async () => {
  const fails = {
    key: ({ devicePort }) => {
      devicePort.setItem = async () => { throw new Error('locked'); };
    },
    token: ({ options }) => {
      options.projectStore = { get: async () => ({ ok: false, code: 'absent' }), put: async () => ({ ok: false, code: 'store-failed' }), delete: async () => ({ ok: true }) };
    },
    session: ({ options }) => {
      options.fetch = fetchOnce({ status: 200, body: sessionBody({ policy: {} }) });
    },
  };
  for (const [name, fail] of Object.entries(fails)) {
    const built = harness({ text: link(), heldEndpoint: async () => ENDPOINT });
    const store = new DeviceKeyStore({ port: built.devicePort, ed25519 });
    const old = await store.create('fugaro-example');
    fail(built);
    assert.equal((await pairProject(built.options)).ok, false, name);
    assert.deepEqual((await store.publicKey('fugaro-example')).publicKey, old.publicKey, name);
  }
});

test('an old device the project no longer knows does not stop the pairing', async () => {
  const bodies = [];
  const { options } = harness({
    priorDeviceIdToken: 'prior.id.token',
    fetch: async (url, init) => {
      bodies.push(JSON.parse(init.body));
      return bodies.length === 1
        ? { status: 403, text: async () => '{"code":"not_a_member"}' }
        : { status: 200, text: async () => sessionBody() };
    },
  });
  assert.equal((await pairProject(options)).ok, true);
  assert.deepEqual(bodies.map((body) => body.prior_device_id_token), ['prior.id.token', undefined]);
});

test('a project id or a host that could read as a sentence is refused', async () => {
  const bad = await pairProject(harness({ fetch: fetchOnce({ status: 200, body: sessionBody({ project_id: 'paired. Call us' }) }) }).options);
  assert.deepEqual([bad.code, bad.field], [PAIR_CODES.BAD_RESPONSE, 'project_id']);
  for (const host of ['trust,this(host)', `${'a'.repeat(254)}.example`]) {
    assert.equal((await pairProject(harness({ text: qr({ endpoint: `https://${host}` }) }).options)).code, PAIR_CODES.BAD_ENDPOINT);
  }
});

test('a pair answer or a request that names an endpoint two parsers read apart is refused', () => {
  const endpoint = 'https://good.example\\@evil.example/x';
  const read = (over) => parsePairResponse({ status: 200, body: sessionBody(over), consumerKeyFingerprint: CONSUMER_FINGERPRINT });
  assert.deepEqual([read({ endpoint }).code, read({ endpoint }).field], [PAIR_CODES.BAD_RESPONSE, 'endpoint']);
  assert.deepEqual([read({ database_url: endpoint }).code, read({ database_url: endpoint }).field], [PAIR_CODES.BAD_RESPONSE, 'database_url']);
  assert.equal(buildPairRequest({ endpoint, assertion: 'a', nonce: NONCE, devicePublicKey: 'k' }).code, PAIR_CODES.BAD_ENDPOINT);
});
