// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Cancelling a run: the signatures are real, and the database, the clock and the
// computer that answers are fakes. Every key is made from a fixed byte.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { ed25519 } from '@noble/curves/ed25519.js';

import { utf8Bytes } from '../mailbox/sha256.js';
import { encodeBase64url } from '../pairing/base64url.js';
import { FAKE_DATABASE_URL } from '../session/fake.js';
import { ACTION_ANSWERS } from '../../../shared/mailbox-answers/index.js';
import { canonicalBytes, validateMessage } from '../../../shared/mailbox-schema/index.js';
import { CANCEL, COMPUTER, CONFIRMED_FOR_MS, confirmIds, createRunCancels } from './cancel.js';

const ONE = 'fugaro-one';
const RUN = '20261229-120000-1f2a';
const UID = 'm~phone-one';
const NOW = 1_764_000_000_000;
const PHONE = new Uint8Array(32).fill(7);
const COMPUTER_KEY = new Uint8Array(32).fill(3);
const IDS = Object.freeze({ action: 'action-1', confirmation: 'confirmation-1' });
const token = (uid) => `e30.${encodeBase64url(utf8Bytes(JSON.stringify({ sub: uid })))}.synthetic`;
const signed = (record, direction, seed = COMPUTER_KEY) => ({ ...record, sig: encodeBase64url(ed25519.sign(utf8Bytes(canonicalBytes(record, direction)), seed)) });
const settle = async () => {
  for (let i = 0; i < 60; i += 1) await new Promise((resolve) => setImmediate(resolve));
};
const sessionOf = (seed = PHONE, role = 'operator') => ({ role, signMessage: async (bytes) => ed25519.sign(bytes, seed) });

async function build({ heartbeat = true, role } = {}) {
  let ids = 0;
  const world = { at: NOW, timers: [], app: [], writes: [], inbox: {}, outbox: {}, heartbeat: null, uid: UID, access: () => ({ ok: true }) };
  world.signer = { session: sessionOf(PHONE, role), consumerKey: encodeBase64url(ed25519.getPublicKey(COMPUTER_KEY)) };
  /** How the database answers a write, before its own rules. */
  world.put = () => null;
  world.beat = (over = {}, seed) => { world.heartbeat = signed({ at: world.at, boot: 'boot-1', ...over }, 'heartbeat', seed); };
  if (heartbeat) world.beat();
  world.answer = (text, over = {}, seed) => {
    const to = Object.keys(world.inbox).at(-1);
    const { reply_to = to, ...rest } = over;
    const record = { id: `r-${to}`, sender: UID, text, at: world.at, kind: 'answer', ...(reply_to !== null && { reply_to }), ...rest };
    world.outbox[record.id] = signed(record, 'outbox', seed);
  };
  world.cancels = createRunCancels({
    ed25519,
    projects: {
      access: async (id, options) => ({ databaseUrl: FAKE_DATABASE_URL, idToken: token(world.uid), ...await world.access(options) }),
      signer: () => world.signer,
    },
    fetch: async (url, init) => {
      const [, uid, node, id] = new URL(url).pathname.slice(1).replace(/\.json$/, '').split('/');
      const say = (value, status = 200) => ({ status, text: async () => JSON.stringify(value) });
      if (init.method === 'GET') return say((uid === UID ? world[node] : null) ?? null);
      world.writes.push(init.body);
      const early = await world.put(id, init);
      if (early !== null) return early;
      if (world.inbox[id] !== undefined) return say({ error: 'Permission denied' }, 401);
      world.inbox[id] = JSON.parse(init.body);
      return say(world.inbox[id]);
    },
    AppState: { currentState: 'active', addEventListener: (_event, listener) => {
      world.app.push(listener);
      return { remove: () => world.app.splice(world.app.indexOf(listener), 1) };
    } },
    newId: () => `message-${++ids}`,
    now: () => world.at,
    setTimer: (run, delay) => {
      const timer = { run, delay };
      world.timers.push(timer);
      return timer;
    },
    clearTimer: (timer) => { if (world.timers.includes(timer)) world.timers.splice(world.timers.indexOf(timer), 1); },
  });
  world.state = (run = RUN) => world.cancels.state(ONE, run);
  world.phase = () => world.state().sent?.phase ?? null;
  world.tick = async (after) => {
    const [{ run, delay }] = world.timers.splice(0);
    world.at += after ?? delay;
    run();
    await settle();
    return delay;
  };
  world.press = async (ids = IDS, run = RUN) => {
    await world.cancels.confirm(ONE, run, ids);
    await settle();
  };
  world.leave = world.cancels.watch(ONE);
  await settle();
  return world;
}

test('the record a phone writes is the one the Go consumer accepts', async () => {
  const world = await build();
  assert.equal(world.state().computer, COMPUTER.LISTENING);
  await world.press();
  assert.equal(world.phase(), CANCEL.WAITING);
  const vector = JSON.parse(readFileSync(new URL('../../../shared/mailbox-schema/phone-cancel.json', import.meta.url), 'utf8'));
  assert.equal(vector.public_key, encodeBase64url(ed25519.getPublicKey(PHONE)));
  assert.deepEqual(world.inbox, { 'message-1': vector.record });
  assert.equal(validateMessage(world.inbox['message-1']).ok, true);
  assert.equal(world.inbox['message-1'].action.target.run, RUN);
});

test('an answer counts only when it is signed by the project, in this phone’s outbox and to this message', async () => {
  const world = await build();
  await world.press();
  const text = ACTION_ANSWERS.cancelled;
  const wrong = {
    'another key': () => world.answer(text, {}, PHONE),
    'another message': () => world.answer(text, { reply_to: 'message-9' }),
    'another phone': () => world.answer(text, { sender: 'm~phone-two' }),
    'a message and not an answer': () => world.answer(text, { kind: 'message', reply_to: null }),
    'made for another node': () => {
      const { sig, ...record } = signed({ id: 'r-message-1', sender: UID, text, at: NOW, kind: 'answer', reply_to: 'message-1' }, 'inbox');
      world.outbox['r-message-1'] = { ...record, sig };
    },
    'the shared key’s tag': () => {
      const { sig, ...record } = world.outbox['r-message-1'];
      world.outbox['r-message-1'] = { ...record, mac: '0'.repeat(64) };
    },
    'changed after it was signed': () => {
      world.answer(ACTION_ANSWERS.failed);
      world.outbox['r-message-1'].text = text;
    },
  };
  for (const [name, plant] of Object.entries(wrong)) {
    plant();
    assert.equal(await world.tick(), 5_000, name);
    assert.equal(world.phase(), CANCEL.WAITING, name);
  }
  world.answer(text);
  await world.tick();
  assert.deepEqual([world.phase(), world.state().sent.code], [CANCEL.ANSWERED, 'cancelled']);
  assert.equal(world.timers[0].delay, 15_000, 'nothing is awaited any more');
  assert.equal(world.writes.length, 1, 'nothing read is marked as read');
});

test('a sentence this build does not know is no clear answer', async () => {
  const world = await build();
  await world.press();
  world.answer('The run was cancelled.');
  await world.tick();
  assert.deepEqual([world.phase(), world.state().sent.code], [CANCEL.ANSWERED, null]);
});

test('a computer listens only by its own signed and recent heartbeat', async () => {
  const world = await build({ heartbeat: false });
  assert.equal(world.state().computer, COMPUTER.NONE);
  world.beat({}, PHONE);
  await world.tick();
  assert.equal(world.state().computer, COMPUTER.NONE);
  world.heartbeat = { at: world.at, boot: 'boot-1', mac: '0'.repeat(64) };
  await world.tick();
  assert.equal(world.state().computer, COMPUTER.NONE);
  world.beat();
  await world.tick();
  assert.equal(world.state().computer, COMPUTER.LISTENING);
  // The computer renews it each minute, and three missed ones are silence.
  await world.tick(150_000);
  assert.equal(world.state().computer, COMPUTER.LISTENING);
  await world.tick(60_000);
  assert.equal(world.state().computer, COMPUTER.NONE);
  world.beat({ at: world.at + 3_600_000 });
  await world.tick();
  assert.equal(world.state().computer, COMPUTER.CLOCK);
  world.access = () => ({ ok: false, code: 'network' });
  await world.tick();
  assert.equal(world.state().computer, COMPUTER.CHECKING);
});

test('a double tap sends one record, and so does a retry after a lost answer', async () => {
  const world = await build();
  world.put = async (id, init) => {
    // It arrives, and the phone never hears so.
    world.inbox[id] = JSON.parse(init.body);
    throw new Error('the connection was lost');
  };
  world.cancels.confirm(ONE, RUN, IDS);
  await world.press();
  assert.deepEqual([world.phase(), world.writes.length], [CANCEL.UNKNOWN, 1]);
  await world.press({ action: 'action-2', confirmation: 'confirmation-2' });
  assert.equal(world.writes.length, 1, 'nor another question, while the first may be under way');
  world.put = () => null;
  await world.cancels.retry(ONE, RUN);
  await settle();
  // Denied because it is there, which the phone can't know.
  assert.equal(world.phase(), CANCEL.UNKNOWN);
  assert.equal(new Set(world.writes).size, 1);
  world.answer(ACTION_ANSWERS['already-finished']);
  await world.tick();
  assert.equal(world.state().sent.code, 'already-finished');
  await world.press();
  assert.equal(Object.keys(world.inbox).length, 1, 'a question that was answered is not asked again');
});

test('a cancel that never left says so, and may be sent again', async () => {
  const world = await build();
  world.access = () => ({ ok: false, code: 'network' });
  await world.press();
  assert.deepEqual([world.phase(), world.writes.length], [CANCEL.FAILED, 0]);
  world.access = () => ({ ok: true });
  await world.cancels.retry(ONE, RUN);
  assert.deepEqual([world.phase(), world.writes.length], [CANCEL.WAITING, 1]);
  assert.deepEqual(world.inbox['message-1'].action.confirmation, { id: 'confirmation-1', at: NOW });
});

test('a cancel the project denied twice may be one that had arrived, and is not said to have failed', async () => {
  const refused = await build();
  const asked = [];
  refused.access = (options) => {
    asked.push(options?.fresh);
    return { ok: true };
  };
  refused.put = () => ({ status: 401, text: async () => '{"error":"Permission denied"}' });
  await refused.press();
  assert.deepEqual([refused.phase(), refused.writes.length], [CANCEL.UNKNOWN, 2]);
  assert.ok(asked.includes(true), 'the second time with a new token');
  // Nor when the phone gets no new token after the first denial.
  const ended = await build();
  ended.access = (options) => (options?.fresh ? { ok: false, code: 'device_revoked' } : { ok: true });
  ended.put = refused.put;
  await ended.press();
  assert.deepEqual([ended.phase(), ended.writes.length], [CANCEL.UNKNOWN, 1]);
});

test('a cancel that never left is asked about afresh once its confirmation is too old', async () => {
  const failed = async () => {
    const world = await build();
    world.access = () => ({ ok: false, code: 'network' });
    await world.press();
    assert.equal(world.phase(), CANCEL.FAILED);
    world.access = () => ({ ok: true });
    return world;
  };
  const read = await failed();
  await read.tick(CONFIRMED_FOR_MS);
  assert.equal(read.phase(), CANCEL.FAILED);
  await read.tick();
  assert.equal(read.phase(), CANCEL.UNCONFIRMED);
  // Pressed before the next read has noticed.
  const pressed = await failed();
  pressed.at += CONFIRMED_FOR_MS + 1;
  pressed.beat();
  await pressed.cancels.retry(ONE, RUN);
  assert.deepEqual([pressed.phase(), pressed.writes.length], [CANCEL.UNCONFIRMED, 0]);
  await settle();
  await pressed.tick();
  await pressed.press({ action: 'action-2', confirmation: 'confirmation-2' });
  assert.equal(pressed.inbox['message-1'].action.confirmation.at, pressed.at);
});

test('nothing is sent to a computer that went silent since the last read', async () => {
  const world = await build();
  world.at += 200_000;
  await world.press();
  assert.deepEqual([world.phase(), world.writes.length], [CANCEL.FAILED, 0]);
});

test('no answer while the confirmation is good is not a cancel, and a late one still counts', async () => {
  const world = await build();
  await world.press();
  await world.tick(CONFIRMED_FOR_MS);
  assert.equal(world.phase(), CANCEL.WAITING);
  await world.tick();
  assert.equal(world.phase(), CANCEL.UNCONFIRMED);
  world.answer(ACTION_ANSWERS.expired);
  await world.tick();
  assert.equal(world.state().sent.code, 'expired');
});

test('leaving and the background stop the reading, and the answer is found on return', async () => {
  const world = await build();
  await world.press();
  world.app[0]('background');
  assert.equal(world.timers.length, 0);
  world.app[0]('active');
  await settle();
  assert.equal(world.timers.length, 1);
  world.leave();
  assert.deepEqual([world.timers.length, world.app.length], [0, 0]);
  world.answer(ACTION_ANSWERS['cancel-unconfirmed']);
  world.cancels.watch(ONE);
  assert.equal(world.state().computer, COMPUTER.CHECKING, 'what was known of it is old');
  await settle();
  assert.equal(world.state().sent.code, 'cancel-unconfirmed');
});

test('a project that leaves the phone sends nothing more and remembers nothing', async () => {
  const world = await build();
  let give;
  let asked = 0;
  world.access = () => {
    asked += 1;
    // The second is the write's own.
    return asked < 2 ? { ok: true } : new Promise((resolve) => { give = () => resolve({ ok: true }); });
  };
  const sending = world.cancels.confirm(ONE, RUN, IDS);
  await settle();
  world.cancels.dropAll();
  give();
  await sending;
  assert.deepEqual([world.writes.length, world.state().sent], [0, null]);
});

test('a phone that was paired again starts over, and says what it can’t learn any more', async () => {
  const world = await build();
  await world.press();
  const first = world.signer;
  world.signer = { ...first, session: sessionOf(new Uint8Array(32).fill(8)) };
  assert.equal(world.state().computer, COMPUTER.CHECKING);
  await world.tick();
  assert.equal(world.phase(), CANCEL.UNCONFIRMED);
  assert.equal(world.state().computer, COMPUTER.LISTENING);
});

test('a role that may not cancel, or no key to check an answer with, sends nothing', async () => {
  const viewer = await build({ role: 'viewer' });
  assert.equal(viewer.state().may, false);
  await viewer.press();
  assert.deepEqual([viewer.phase(), viewer.writes.length], [CANCEL.FAILED, 0]);
  const keyless = await build();
  keyless.cancels.dropAll();
  keyless.signer = { ...keyless.signer, consumerKey: null };
  assert.equal(keyless.state().canSign, false);
  await keyless.press();
  assert.deepEqual([keyless.phase(), keyless.writes.length], [CANCEL.FAILED, 0]);
});

test('each question has ids of its own', () => {
  const ids = [confirmIds(), confirmIds()].flatMap(({ action, confirmation }) => [action, confirmation]);
  assert.equal(new Set(ids).size, 4);
  for (const id of ids) assert.match(id, /^[\w-]{22}$/);
});
