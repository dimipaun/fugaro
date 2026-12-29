// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The screen a pairing refusal shows (task M2; F4).
//
// **The property is "never nothing".** C1's refusal codes are a closed set and
// the app renders one screen per code; a code that reached `screenFor` with no
// screen would be the one moment a person needs to read, shown as a crash. So
// every code this flow can produce -- the payload's, C1's and its own -- has a
// screen, and an unknown code lands on the generic one rather than nowhere.

import assert from 'node:assert/strict';
import test from 'node:test';

import { REFUSAL_CODES } from '../../../shared/mobile-session/index.js';

import { PAIRING_SCREENS, screenFor } from './errors.js';
import { PAYLOAD_CODES } from './payload.js';
import { PAIR_CODES } from './session.js';

/** Every screen this flow can be asked for, from its three vocabularies. */
const ALL_CODES = Object.freeze([
  ...Object.values(PAYLOAD_CODES),
  ...REFUSAL_CODES,
  'no_identity',
  'relay_identity',
  'identity_unavailable',
  'assertion_absent',
  'consumer_key_mismatch',
  'bad_response',
  'network',
  'unknown_code',
  'bad_config',
  'store_failed',
  'sign_in_again',
  'held_elsewhere',
  'held_unreadable',
  'invite_used_here',
  'bad_link',
]);

test('every code a pairing can produce has a screen, and screenFor never answers nothing', () => {
  for (const code of ALL_CODES) {
    const shown = screenFor(code);
    assert.equal(typeof shown, 'object', code);
    assert.equal(typeof shown.title, 'string', code);
    assert.equal(shown.title.length > 0, true, code);
    assert.equal(typeof shown.body, 'string', code);
    assert.equal(shown.body.length > 0, true, code);
    assert.equal(Object.isFrozen(shown), true, code);
  }
  // A code this build has never heard of still gets the generic screen.
  assert.equal(screenFor('invented_later').code, 'unknown_code');
  assert.equal(screenFor(undefined).code, 'unknown_code');
});

test('the payload’s own refusals all read the same, and it is not a screen a person acts on', () => {
  const notACode = screenFor(PAYLOAD_CODES.NOT_JSON);
  for (const code of Object.values(PAYLOAD_CODES)) {
    assert.deepEqual(screenFor(code), notACode, code);
  }
  assert.equal(notACode.title, 'Not a pairing code');
});

test('C1’s refusals are spelled out, not left to the generic fallback', () => {
  for (const code of REFUSAL_CODES) {
    const shown = screenFor(code);
    assert.notEqual(shown.code, 'unknown_code', code);
    assert.equal(shown.code, code, code);
    assert.equal(PAIRING_SCREENS[code], null, `${code} is composed by screenFor`);
  }
  // The three the plan names by their prompt.
  assert.equal(screenFor('auth_too_old').body.includes('Sign in again'), true);
  assert.equal(screenFor('not_a_member').title, 'Not a member');
  // An account made again is refused over the old one's record, which a new invitation alone leaves.
  assert.match(screenFor('not_a_member').body, /remove it from the project.*then invite it again/);
  assert.equal(screenFor('nonce_expired').title, 'Code expired');
  assert.equal(screenFor('mobile_disabled').title, 'Mobile access is off');
  assert.equal(screenFor('restore_needs_code').title, 'Get a new code');
});

test('provider_not_accepted names the providers the project accepts', () => {
  const shown = screenFor('provider_not_accepted', { acceptedProviders: ['microsoft.com', 'google.com'] });
  assert.equal(shown.title, 'Provider not accepted');
  assert.equal(shown.body.includes('Sign in with Google or Microsoft and'), true);

  const one = screenFor('provider_not_accepted', { acceptedProviders: ['google.com'] });
  assert.equal(one.body.includes('Google'), true);

  // No list, or a hostile one, still reads: a provider name that is not a
  // string is skipped, and duplicates are not listed twice.
  const none = screenFor('provider_not_accepted');
  assert.equal(none.body.includes('a provider this project accepts'), true);
  const clean = screenFor('provider_not_accepted', { acceptedProviders: ['google.com', 'google.com', 42, null, 'your admin at evil.example', '\u202emoc.elgoog', '__proto__'] });
  assert.equal(clean.body, one.body, 'the service’s own text is never drawn');
});

test('offline and a lapsed sign-in read apart, and no screen asks for a code to be scanned again', () => {
  assert.notEqual(screenFor(PAIR_CODES.NETWORK).title, screenFor(PAIR_CODES.SIGN_IN_AGAIN).title);
  assert.match(screenFor(PAIR_CODES.NETWORK).body, /connection/);
  for (const code of ALL_CODES) assert.doesNotMatch(screenFor(code).body, /scan the/, code);
});

test('the relay prompt is the plan’s own sentence', () => {
  const shown = screenFor(PAIR_CODES.RELAY_IDENTITY);
  assert.equal(shown.title, 'Add a full email identity');
  assert.equal(shown.body.includes('Add a Google, Microsoft or verified email identity'), true);
});
