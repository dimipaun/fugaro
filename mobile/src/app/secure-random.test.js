// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.

import assert from 'node:assert/strict';
import { webcrypto } from 'node:crypto';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { ensureSecureRandom } from './secure-random.js';

const real = (bytes) => webcrypto.getRandomValues(bytes);
const unread = () => assert.fail('the package is not reached for');

test('the package’s source is put where the curves look for it, and nothing else is lost', () => {
  const scope = {};
  assert.equal(ensureSecureRandom(scope, () => real), true);
  assert.equal(scope.crypto.getRandomValues, real);

  const subtle = {};
  const partial = { crypto: { subtle } };
  assert.equal(ensureSecureRandom(partial, () => real), true);
  assert.equal(partial.crypto.getRandomValues, real);
  assert.equal(partial.crypto.subtle, subtle);
});

test('a working native source is used and not replaced', () => {
  const scope = { crypto: webcrypto };
  assert.equal(ensureSecureRandom(scope, unread), true);
  assert.equal(scope.crypto, webcrypto);
});

test('a missing or broken source is a false, and is not installed', () => {
  const broken = {
    throws: () => { throw new Error('no native module'); },
    'does nothing': () => {},
    repeats: (bytes) => bytes.fill(7),
    'fills only the start': (bytes) => real(bytes.subarray(0, 31)),
    'fills only the end': (bytes) => real(bytes.subarray(1)),
  };
  for (const [what, fill] of Object.entries(broken)) {
    const scope = {};
    assert.equal(ensureSecureRandom(scope, () => fill), false, what);
    assert.equal('crypto' in scope, false, what);
    // One the engine brought is judged the same, and no fallback hides it.
    assert.equal(ensureSecureRandom({ crypto: { getRandomValues: fill } }, unread), false, `native ${what}`);
  }
  assert.equal(ensureSecureRandom({}, broken.throws), false, 'the import throws');
  assert.equal(ensureSecureRandom({}, () => undefined), false);
  assert.equal(ensureSecureRandom(Object.freeze({}), () => real), false, 'it cannot be installed');
});

test('the entry mounts pairing only behind it, and draws from the package’s cryptographic call', () => {
  const entry = readFileSync(new URL('../../index.js', import.meta.url), 'utf8');
  // `getRandomBytes` falls back to `Math.random` while debugging.
  assert.match(entry, /ensureSecureRandom\(globalThis, \(\) => require\('expo-crypto'\)\.getRandomValues\)/);
  assert.match(entry, /const pairingPages = canPair\s+\? createPairingPages\(\{[\s\S]*?\}\)\s+: \{ home: null \};/);
});
