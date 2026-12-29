// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The bound on one request (issue #7307). Every value is synthetic.

import assert from 'node:assert/strict';
import test from 'node:test';

import { HTTP_CODES, MAX_ANSWER_BYTES, bounded } from './http.js';

/** A test of something that never ends fails by this limit, and does not hang. */
const LIMIT = { timeout: 5_000 };
const never = () => new Promise(() => {});

/** An answer whose body arrives in chunks; `pulled` counts them. */
function streaming(chunks, headers = {}) {
  const seen = { pulled: 0 };
  const body = {
    getReader: () => ({
      read: async () => {
        if (seen.pulled === chunks.length) return { done: true, value: undefined };
        seen.pulled += 1;
        return { done: false, value: chunks[seen.pulled - 1] };
      },
    }),
  };
  return { seen, response: { status: 200, headers: new Headers(headers), body } };
}

test('an answer is read whole, with a readable body or without one', async () => {
  const bytes = new TextEncoder().encode('sóméone');
  // Split inside a two-byte character.
  const { response } = streaming([bytes.slice(0, 2), bytes.slice(2)]);
  assert.deepEqual(await bounded(async () => response), { ok: true, status: 200, body: 'sóméone' });
  assert.deepEqual(await bounded(async () => ({ status: 400, text: async () => 'x' })), { ok: true, status: 400, body: 'x' });
});

test('an answer over the bound is refused, and the rest of it is not read', async () => {
  const half = new Uint8Array(MAX_ANSWER_BYTES / 2 + 1);
  const chunked = streaming([half, half, half, half]);
  let signal;
  const refused = await bounded(async (given) => {
    signal = given;
    return chunked.response;
  });
  assert.equal(refused.code, HTTP_CODES.BAD_RESPONSE);
  assert.equal(chunked.seen.pulled, 2);
  assert.equal(signal.aborted, true);

  const claimed = streaming([half], { 'content-length': String(MAX_ANSWER_BYTES + 1) });
  assert.equal((await bounded(async () => claimed.response)).code, HTTP_CODES.BAD_RESPONSE);
  assert.equal(claimed.seen.pulled, 0);

  const whole = { status: 200, text: async () => 'x'.repeat(MAX_ANSWER_BYTES + 1) };
  assert.equal((await bounded(async () => whole)).code, HTTP_CODES.BAD_RESPONSE);
});

test('a request or a body that never ends is a timeout', LIMIT, async () => {
  for (const open of [never, async () => ({ status: 200, text: never }), async () => ({ status: 200, body: { getReader: () => ({ read: never }) } })]) {
    let signal;
    const refused = await bounded((given) => {
      signal = given;
      return open();
    }, { timeoutMs: 5 });
    assert.equal(refused.code, HTTP_CODES.TIMEOUT);
    assert.equal(signal.aborted, true);
  }
});

test('the caller’s cancel ends the request at once, and one already cancelled opens nothing', LIMIT, async () => {
  const life = new AbortController();
  let signal;
  let opened = 0;
  const open = (given) => {
    opened += 1;
    signal = given;
    return never();
  };
  const asked = bounded(open, { signal: life.signal });
  life.abort();
  assert.equal((await asked).code, HTTP_CODES.CANCELLED);
  assert.equal(signal.aborted, true);
  assert.equal((await bounded(open, { signal: life.signal })).code, HTTP_CODES.CANCELLED);
  assert.equal(opened, 1);
});
