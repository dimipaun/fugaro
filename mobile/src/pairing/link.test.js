// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The invitation link's parser, held to the wire contract's own vector.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { encodeBase64url } from './base64url.js';
import { BAD_LINK, LINK_FIELDS, isInviteUrl, readInvite, readInviteLink } from './link.js';
import { PAYLOAD_CODES, PAYLOAD_MAX_LENGTH } from './payload.js';

const VECTOR = JSON.parse(readFileSync(new URL('../../../shared/mobile-session/vectors.json', import.meta.url), 'utf8')).wire.invite_link;
const NONCE = encodeBase64url(new Uint8Array(32).fill(7));
const FINGERPRINT = encodeBase64url(new Uint8Array(32).fill(9));
// The vector's nonce and fingerprint are placeholders that no 32 bytes spell.
const INVITE = { ...VECTOR, nonce: NONCE, consumer_key_fingerprint: FINGERPRINT };

const linkOf = (value) => `https://join.fugaro.dev/#${encodeBase64url(Buffer.from(typeof value === 'string' ? value : JSON.stringify(value)))}`;

function refused(url, reason) {
  const read = readInviteLink(url);
  assert.deepEqual(read, { ok: false, code: BAD_LINK, reason });
}

test('the link is the contract’s: its fields, its version and its base', () => {
  assert.deepEqual(Object.keys(VECTOR), [...LINK_FIELDS]);
  const go = readFileSync(new URL('../../../internal/mobilesession/contract.go', import.meta.url), 'utf8');
  assert.match(go, /InviteLinkBase = "https:\/\/join\.fugaro\.dev\/"/);
  assert.deepEqual(readInviteLink(linkOf(INVITE)), {
    ok: true,
    payload: {
      version: 1,
      projectId: 'fugaro-example',
      endpoint: 'https://mobile-example.a.run.app',
      email: 'dimi@example.com',
      nonce: NONCE,
      consumerKeyFingerprint: FINGERPRINT,
    },
  });
});

test('a link of another shape or size is refused', () => {
  const good = linkOf(INVITE);
  const encoded = good.split('#')[1];
  refused(undefined, PAYLOAD_CODES.NOT_A_STRING);
  refused(`${good}${'A'.repeat(PAYLOAD_MAX_LENGTH)}`, PAYLOAD_CODES.TOO_LONG);
  for (const url of [
    'https://join.fugaro.dev/',
    `http://join.fugaro.dev/#${encoded}`,
    `https://join.fugaro.dev.example.com/#${encoded}`,
    `https://join.fugaro.dev/x#${encoded}`,
    `https://join.fugaro.dev/?a=1#${encoded}`,
  ]) refused(url, 'not-an-invite-url');
  refused('https://join.fugaro.dev/#', 'empty');
  assert.equal(readInviteLink(`${good}=`).ok, false, 'a padded spelling');
  assert.equal(readInviteLink(`${good}\n`).ok, false);
  assert.equal(readInviteLink(good.slice(0, -4)).ok, false, 'a link cut short');
  refused(linkOf('not json'), PAYLOAD_CODES.CONTROL_CHARACTER);
  refused(linkOf('{'), PAYLOAD_CODES.NOT_JSON);
});

test('every field is judged, and no field may be added, dropped or named twice', () => {
  refused(linkOf({ ...INVITE, token: 'x' }), PAYLOAD_CODES.UNKNOWN_FIELD);
  for (const field of LINK_FIELDS) {
    const { [field]: dropped, ...rest } = INVITE;
    refused(linkOf(rest), PAYLOAD_CODES.MISSING_FIELD);
  }
  refused(linkOf(JSON.stringify(INVITE).replace('{', '{"nonce":"x",')), PAYLOAD_CODES.DUPLICATE_FIELD);
  for (const [change, reason] of [
    [{ v: 2 }, PAYLOAD_CODES.BAD_VERSION],
    [{ v: '1' }, PAYLOAD_CODES.BAD_TYPE],
    [{ project_id: 7 }, PAYLOAD_CODES.BAD_TYPE],
    [{ project_id: '../x' }, PAYLOAD_CODES.BAD_PROJECT_ID],
    [{ endpoint: 'http://mobile-example.a.run.app' }, PAYLOAD_CODES.BAD_ENDPOINT],
    [{ endpoint: 'https://user@mobile-example.a.run.app' }, PAYLOAD_CODES.BAD_ENDPOINT],
    [{ email: 'dimi' }, PAYLOAD_CODES.BAD_EMAIL],
    [{ nonce: VECTOR.nonce }, PAYLOAD_CODES.BAD_NONCE],
    [{ consumer_key_fingerprint: '' }, PAYLOAD_CODES.BAD_FINGERPRINT],
  ]) refused(linkOf({ ...INVITE, ...change }), reason);
});

test('a scanned value is read as a link or as the QR’s own text', () => {
  assert.equal(readInvite(linkOf(INVITE)).payload.projectId, 'fugaro-example');
  const { project_id: dropped, ...qr } = INVITE;
  assert.equal(readInvite(JSON.stringify({ ...qr, v: 2 })).payload.version, 2);
  assert.equal(readInvite('https://join.fugaro.dev/#x').code, BAD_LINK);
  assert.equal(isInviteUrl('fugaro://'), false);
  assert.equal(isInviteUrl('https://join.fugaro.dev.example.com/'), false);
});
