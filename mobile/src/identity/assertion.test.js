// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The identity service's client (mobile plan, S1). Every value is synthetic.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { ASSERTION_CODES, ASSERTION_REFUSALS, createAssertionFor, requestAssertion } from './assertion.js';
import { IDENTITY_SERVICE } from './config.js';

const ID_TOKEN = 'synthetic-header.synthetic-id-token.synthetic-signature';
const ASSERTION = 'synthetic-header.synthetic-assertion.synthetic-signature';
const SERVICE = 'https://identity.example.test';
const ASK = { audience: 'https://project.example.test', challenge: 'synthetic-challenge' };

const answering = (status, body) => {
  const calls = [];
  const fetch = async (url, init) => {
    calls.push({ url, init });
    return { status, text: async () => (typeof body === 'string' ? body : JSON.stringify(body)) };
  };
  return { fetch, calls };
};

const request = (over = {}) =>
  requestAssertion({ serviceUrl: SERVICE, idToken: ID_TOKEN, ...ASK, fetch: answering(200, { assertion: ASSERTION }).fetch, ...over });

/** A refusal names a code and a field, and nothing the request or the answer carried. */
function refused(result, code) {
  assert.deepEqual(Object.keys(result).sort(), ['code', 'field', 'ok']);
  assert.equal(result.ok, false);
  assert.equal(result.code, code);
  const text = JSON.stringify(result);
  for (const secret of [ID_TOKEN, ASSERTION, ASK.challenge]) assert.equal(text.includes(secret), false);
}

test('the request is the one the service reads, and the answer is the assertion', async () => {
  const { fetch, calls } = answering(200, { assertion: ASSERTION, later_field: 1 });
  assert.deepEqual(await request({ fetch }), { ok: true, assertion: ASSERTION });
  assert.equal(calls.length, 1);
  const [{ url, init }] = calls;
  assert.equal(url, `${SERVICE}/assertion`);
  assert.equal(init.method, 'POST');
  assert.equal(init.redirect, 'error');
  assert.equal(init.credentials, 'omit');
  assert.deepEqual({ ...init.headers }, { Authorization: `Bearer ${ID_TOKEN}`, 'Content-Type': 'application/json' });
  assert.deepEqual(JSON.parse(init.body), ASK);
});

test('the route, the request fields and the codes are the ones the service has', () => {
  const handler = readFileSync(new URL('../../../ee/identitysvc/handler.go', import.meta.url), 'utf8');
  assert.match(handler, /RouteAssertion = "\/assertion"/);
  const shape = handler.match(/type AssertionRequest struct \{([\s\S]*?)\n\}/)[1];
  assert.deepEqual([...shape.matchAll(/`json:"(\w+)"`/g)].map((m) => m[1]).sort(), Object.keys(ASK).sort());
  const codes = [...handler.matchAll(/^\tcode\w+\s+= "(\w+)"$/gm)].map((m) => m[1]);
  assert.equal(codes.length, 4);
  for (const code of codes) assert.ok(Object.values(ASSERTION_CODES).includes(code), code);
});

test('each of the service’s refusals is its own code, without the message', async () => {
  for (const [status, code] of [
    [400, 'invalid_request'],
    [401, 'unverified_id_token'],
    [405, 'method_not_allowed'],
    [503, 'assertion_unavailable'],
  ]) {
    const { fetch } = answering(status, { error: { code, message: `${ID_TOKEN} ${ASSERTION}` } });
    refused(await request({ fetch }), code);
  }
});

test('an answer that is not the service’s is a refusal', async () => {
  for (const body of ['', 'null', '<html>', {}, { error: ID_TOKEN }, { error: { code: ID_TOKEN } }, { error: { code: 'network' } }]) {
    refused(await request({ fetch: answering(502, body).fetch }), ASSERTION_CODES.UNKNOWN_CODE);
  }
  for (const body of ['', 'null', '[]', '<html>', {}, { assertion: '' }, { assertion: 7 }, { assertion: 'not-a-jws' }, { assertion: `${ASSERTION}\n` }]) {
    refused(await request({ fetch: answering(200, body).fetch }), ASSERTION_CODES.BAD_RESPONSE);
  }
});

test('an answer over the bound is refused', async () => {
  refused(await request({ fetch: answering(200, `${' '.repeat(1 << 20)}{}`).fetch }), ASSERTION_CODES.BAD_RESPONSE);
});

test('a network failure never carries what the platform threw', async () => {
  const thrown = async () => {
    throw new Error(`${ID_TOKEN} ${ASSERTION}`);
  };
  refused(await request({ fetch: thrown }), ASSERTION_CODES.NETWORK);
  refused(await request({ fetch: async () => ({ status: 200, text: thrown }) }), ASSERTION_CODES.NETWORK);
});

test('a service that does not answer is a timeout, and the request is aborted', { timeout: 5_000 }, async () => {
  const signals = [];
  const silent = (url, { signal }) => {
    signals.push(signal);
    return new Promise(() => {});
  };
  refused(await request({ fetch: silent, timeoutMs: 5 }), ASSERTION_CODES.TIMEOUT);
  // A body that never ends is the same timeout.
  const stalled = async (url, { signal }) => {
    signals.push(signal);
    return { status: 200, text: () => new Promise(() => {}) };
  };
  refused(await request({ fetch: stalled, timeoutMs: 5 }), ASSERTION_CODES.TIMEOUT);
  // One that honours the abort by rejecting is still a timeout.
  const aborting = (url, { signal }) =>
    new Promise((resolve, reject) => {
      signals.push(signal);
      signal.addEventListener('abort', () => reject(new Error(ID_TOKEN)));
    });
  refused(await request({ fetch: aborting, timeoutMs: 5 }), ASSERTION_CODES.TIMEOUT);
  assert.deepEqual(signals.map((signal) => signal.aborted), [true, true, true]);
});

test('nothing is sent over plain http, without a token, or for no audience or challenge', async () => {
  const { fetch, calls } = answering(200, { assertion: ASSERTION });
  refused(await request({ fetch, serviceUrl: 'http://identity.example.test' }), ASSERTION_CODES.BAD_ENDPOINT);
  refused(await request({ fetch, serviceUrl: undefined }), ASSERTION_CODES.BAD_ENDPOINT);
  refused(await request({ fetch, idToken: '' }), ASSERTION_CODES.BAD_TOKEN);
  refused(await request({ fetch, audience: null }), ASSERTION_CODES.INVALID_REQUEST);
  refused(await request({ fetch, challenge: '' }), ASSERTION_CODES.INVALID_REQUEST);
  assert.equal(calls.length, 0);
});

test('the port signs with the named identity’s token, at the pinned service', async () => {
  const { fetch, calls } = answering(200, { assertion: ASSERTION });
  const asked = [];
  const identities = {
    idToken: async (id) => {
      asked.push(id);
      return { ok: true, idToken: ID_TOKEN };
    },
  };
  const assertionFor = createAssertionFor({ identities, fetch });
  assert.equal(await assertionFor({ ...ASK, identityId: 'google.com.synthetic' }), ASSERTION);
  assert.deepEqual(asked, ['google.com.synthetic']);
  assert.equal(calls[0].url, `${IDENTITY_SERVICE.url}/assertion`);
});

test('the port says offline apart from sign in again, and never throws', async () => {
  const held = { idToken: async () => ({ ok: true, idToken: ID_TOKEN }) };
  const good = answering(200, { assertion: ASSERTION });
  const throwing = async () => {
    throw new Error(ID_TOKEN);
  };
  const { NETWORK, SIGN_IN_AGAIN, ABSENT } = ASSERTION_REFUSALS;
  const refusing = (refusal) => ({ idToken: async () => ({ ok: false, field: 'x', ...refusal }) });
  for (const [identities, fetch, code] of [
    [refusing({ code: 'session-absent' }), good.fetch, SIGN_IN_AGAIN],
    [refusing({ code: 'sign-in-refused', reason: 'TOKEN_EXPIRED' }), good.fetch, SIGN_IN_AGAIN],
    [refusing({ code: 'sign-in-refused', reason: 'QUOTA_EXCEEDED' }), good.fetch, ABSENT],
    [refusing({ code: 'network' }), good.fetch, NETWORK],
    [refusing({ code: 'timeout' }), good.fetch, NETWORK],
    [{ idToken: throwing }, good.fetch, ABSENT],
    [held, throwing, NETWORK],
    [held, answering(401, { error: { code: 'unverified_id_token', message: 'x' } }).fetch, SIGN_IN_AGAIN],
    [held, answering(503, { error: { code: 'assertion_unavailable', message: 'x' } }).fetch, ABSENT],
    [held, answering(200, '<html>').fetch, ABSENT],
  ]) {
    refused(await createAssertionFor({ identities, fetch })({ ...ASK, identityId: 'i' }), code);
  }
  assert.equal(good.calls.length, 0, 'no token, no request');
});

test('a port wired without its identities or its network is refused at construction', () => {
  assert.throws(() => createAssertionFor({ identities: {}, fetch: async () => {} }), TypeError);
  assert.throws(() => createAssertionFor({ identities: { idToken: async () => {} } }), TypeError);
});
