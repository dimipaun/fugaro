// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pairing module's door (task M2; F4, O16).
//
// The exported surface is asserted as an **exact set**, because it is a
// decision: every name here is something a screen, the entry or a test may
// reach. What the door deliberately does **not** export is the transport --
// `buildPairRequest`, `parsePairResponse`, `pickIdentity` -- because a screen
// that could build a pair request could hand an identity's assertion to a URL
// of its own, exactly as M3's session door keeps its refresh builders home.

import assert from 'node:assert/strict';
import test from 'node:test';

import * as pairing from './index.js';

/** The surface, sorted: the module's contract with the rest of the app. */
const SURFACE = Object.freeze([
  'DELETE_ACCOUNT_PAGE',
  'PAIRING_SCREENS',
  'PAIR_CODES',
  'PAYLOAD_CODES',
  'PAYLOAD_VERSION',
  'isInviteUrl',
  'lookupInvite',
  'pairProject',
  'readInvite',
  'readPairingPayload',
  'screenFor',
]);

test('the door exports exactly the surface this file names', () => {
  assert.deepEqual(Object.keys(pairing).sort(), [...SURFACE].sort());
});

test('the door does not export the transport', () => {
  for (const name of ['buildPairRequest', 'parsePairResponse', 'pickIdentity']) {
    assert.equal(name in pairing, false, `${name} stays behind the door`);
  }
});

test('the door’s own values are the ones the modules behind it define', () => {
  assert.equal(pairing.PAYLOAD_VERSION, 2);
  assert.equal(pairing.PAIR_CODES.CONSUMER_KEY_MISMATCH, 'consumer_key_mismatch');
  assert.equal(pairing.PAIR_CODES.NOT_A_MEMBER, 'not_a_member');
});

test('a scanned value that is not a pairing code is refused at the door', () => {
  const read = pairing.readPairingPayload('notacode');
  assert.equal(read.ok, false);
  assert.equal(read.code, pairing.PAYLOAD_CODES.NOT_JSON);
  assert.equal(pairing.screenFor(read.code).title, 'Not a pairing code');
});
