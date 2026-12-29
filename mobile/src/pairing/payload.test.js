// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The scanned pairing QR, judged before anything reads it (task M2; F4, O16).
//
// **The red step is the first test below**: a QR that still carries a
// credential field (`token`, `api_key`, `database_url` -- P6.8's own payload)
// is refused, and refused before any other field is read. That is the whole
// point of the new format (F4): the old code was a bearer credential, and a
// phone that quietly ignored the field it no longer understood would still be
// holding a code worth stealing.

import assert from 'node:assert/strict';
import test from 'node:test';

import { MAX_ENDPOINT_LENGTH } from '../../../shared/mobile-session/port.js';
import { encodeBase64url } from './base64url.js';
import {
  FINGERPRINT_BYTES,
  NONCE_BYTES,
  PAYLOAD_CODES,
  PAYLOAD_FIELDS,
  PAYLOAD_MAX_LENGTH,
  PAYLOAD_VERSION,
  readPairingPayload,
} from './payload.js';

const NONCE = encodeBase64url(new Uint8Array(NONCE_BYTES).fill(7));
const FINGERPRINT = encodeBase64url(new Uint8Array(FINGERPRINT_BYTES).fill(9));
const ENDPOINT = 'https://mobile.fugaro.example';
const EMAIL = 'person@fugaro.example';

/** The QR's text, with any field overridden. */
function qr(over = {}) {
  return JSON.stringify({
    v: PAYLOAD_VERSION,
    endpoint: ENDPOINT,
    email: EMAIL,
    nonce: NONCE,
    consumer_key_fingerprint: FINGERPRINT,
    ...over,
  });
}

test('RED STEP: a QR that carries a credential field is refused, and refused first', () => {
  // The old payload's bearer fields, one at a time, beside otherwise-valid
  // fields: the whole payload is refused, and it is the unknown field that is
  // named -- never read past.
  for (const field of ['token', 'api_key', 'database_url', 'mac', 'key']) {
    const refused = readPairingPayload(qr({ [field]: 'a-bearer-credential' }));
    assert.equal(refused.ok, false, field);
    assert.equal(refused.code, PAYLOAD_CODES.UNKNOWN_FIELD, field);
    assert.equal(refused.field, field, field);
  }
  // ... and a payload carrying an old credential is refused even when another
  // field is *also* wrong, so the credential check is not merely the last
  // refusal standing.
  const both = readPairingPayload(qr({ token: 'x', endpoint: 'http://insecure' }));
  assert.equal(both.code, PAYLOAD_CODES.UNKNOWN_FIELD);
  assert.equal(both.field, 'token');
});

test('a valid QR parses to the record the flow reads, with this module’s field names', () => {
  const read = readPairingPayload(qr());
  assert.equal(read.ok, true);
  assert.deepEqual(read.payload, {
    version: 2,
    endpoint: ENDPOINT,
    email: EMAIL,
    nonce: NONCE,
    consumerKeyFingerprint: FINGERPRINT,
  });
  assert.equal(Object.isFrozen(read.payload), true);
});

test('the shape is bounded before anything is parsed', () => {
  for (const text of [null, undefined, 42, {}, []]) {
    assert.equal(readPairingPayload(text).code, PAYLOAD_CODES.NOT_A_STRING, String(text));
  }
  assert.equal(readPairingPayload('   ').code, PAYLOAD_CODES.EMPTY);
  assert.equal(readPairingPayload('x'.repeat(PAYLOAD_MAX_LENGTH + 1)).code, PAYLOAD_CODES.TOO_LONG);
  // A control character or a space anywhere is refused rather than trimmed: a
  // trimmed value would be validated as a different string than was scanned.
  assert.equal(readPairingPayload(`\u0000${qr()}`).code, PAYLOAD_CODES.CONTROL_CHARACTER);
  assert.equal(readPairingPayload(` ${qr()}`).code, PAYLOAD_CODES.CONTROL_CHARACTER);
  assert.equal(readPairingPayload(`${qr()} `).code, PAYLOAD_CODES.CONTROL_CHARACTER);
});

test('a backslash is refused, because a JSON escape can spell a field that is not there', () => {
  // `{"endpoint": …}` decodes to a key the field-set check would accept,
  // and the CLI’s writer emits no escape at all, so any backslash is a payload
  // this command did not write.
  assert.equal(readPairingPayload('{"v":2,"\\u0065ndpoint":"' + ENDPOINT + '"}').code, PAYLOAD_CODES.BACKSLASH);
  assert.equal(readPairingPayload(qr().replace('{', '{\\n')).code, PAYLOAD_CODES.BACKSLASH);
});

test('what is not a JSON object of exactly the contract’s fields is refused', () => {
  assert.equal(readPairingPayload('notjson').code, PAYLOAD_CODES.NOT_JSON);
  assert.equal(readPairingPayload('"a-string"').code, PAYLOAD_CODES.NOT_AN_OBJECT);
  assert.equal(readPairingPayload('[1,2]').code, PAYLOAD_CODES.NOT_AN_OBJECT);
  assert.equal(readPairingPayload('null').code, PAYLOAD_CODES.NOT_AN_OBJECT);

  const missing = readPairingPayload('{"v":2,"endpoint":"' + ENDPOINT + '"}');
  assert.equal(missing.code, PAYLOAD_CODES.MISSING_FIELD);
  assert.equal(missing.field, 'email');

  const unknown = readPairingPayload(qr({ extra: 1 }));
  assert.equal(unknown.code, PAYLOAD_CODES.UNKNOWN_FIELD);
  assert.equal(unknown.field, 'extra');
});

test('a field named twice is refused, not resolved to the last value', () => {
  const text = `{"v":2,"endpoint":"${ENDPOINT}","endpoint":"https://evil.example","email":"${EMAIL}","nonce":"${NONCE}","consumer_key_fingerprint":"${FINGERPRINT}"}`;
  const refused = readPairingPayload(text);
  assert.equal(refused.code, PAYLOAD_CODES.DUPLICATE_FIELD);
  assert.equal(refused.field, 'endpoint');
});

test('the version is read, and a format this build does not write is refused', () => {
  assert.equal(PAYLOAD_VERSION, 2);
  assert.equal(PAYLOAD_FIELDS.length, 5);
  assert.equal(readPairingPayload(qr({ v: 1 })).code, PAYLOAD_CODES.BAD_VERSION);
  assert.equal(readPairingPayload(qr({ v: 3 })).code, PAYLOAD_CODES.BAD_VERSION);
  assert.equal(readPairingPayload(qr({ v: '2' })).code, PAYLOAD_CODES.BAD_TYPE);
  assert.equal(readPairingPayload(qr({ v: null })).code, PAYLOAD_CODES.BAD_TYPE);
});

test('the endpoint must be https with a host, and nothing a reader would interpret', () => {
  for (const endpoint of [
    'http://mobile.fugaro.example',
    'mobile.fugaro.example',
    'https://',
    'https:///path',
    'https://user:pass@mobile.fugaro.example',
    'https://mobile.fugaro.example?x=1',
    'https://mobile.fugaro.example#frag',
    `https://${'a'.repeat(MAX_ENDPOINT_LENGTH)}.example`,
  ]) {
    const refused = readPairingPayload(qr({ endpoint }));
    assert.equal(refused.code, PAYLOAD_CODES.BAD_ENDPOINT, endpoint);
    assert.equal(refused.field, 'endpoint', endpoint);
  }
  assert.equal(readPairingPayload(qr({ endpoint: 42 })).code, PAYLOAD_CODES.BAD_TYPE);
});

test('the address is bounded to something an identity could match', () => {
  for (const email of ['', 'no-at-sign', 'a@b', 'a@.example', '@example.com', `${'a'.repeat(250)}@example.com`]) {
    const refused = readPairingPayload(qr({ email }));
    assert.equal(refused.code, PAYLOAD_CODES.BAD_EMAIL, email);
    assert.equal(refused.field, 'email', email);
  }
  assert.equal(readPairingPayload(qr({ email: 42 })).code, PAYLOAD_CODES.BAD_TYPE);
});

test('the nonce and the fingerprint are 32 bytes of unpadded base64url', () => {
  for (const nonce of ['', 'short', encodeBase64url(new Uint8Array(31)), `${'A'.repeat(42)}B`, 'ab!']) {
    const refused = readPairingPayload(qr({ nonce }));
    assert.equal(refused.code, PAYLOAD_CODES.BAD_NONCE, JSON.stringify(nonce));
  }
  for (const fingerprint of ['', 'short', encodeBase64url(new Uint8Array(31)), `${'A'.repeat(42)}B`]) {
    const refused = readPairingPayload(qr({ consumer_key_fingerprint: fingerprint }));
    assert.equal(refused.code, PAYLOAD_CODES.BAD_FINGERPRINT, JSON.stringify(fingerprint));
    assert.equal(refused.field, 'consumer_key_fingerprint');
  }
  assert.equal(readPairingPayload(qr({ nonce: 42 })).code, PAYLOAD_CODES.BAD_TYPE);
  assert.equal(readPairingPayload(qr({ consumer_key_fingerprint: 42 })).code, PAYLOAD_CODES.BAD_TYPE);
});

test('the parser is pure: the same text always answers the same, and it writes nothing', () => {
  const text = qr();
  assert.deepEqual(readPairingPayload(text), readPairingPayload(text));
});
