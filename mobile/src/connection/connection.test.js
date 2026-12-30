// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The clock, the timers, the network and the app's state are fakes; every value is synthetic.

import assert from 'node:assert/strict';
import test from 'node:test';

import { SESSION_CODES } from '../session/index.js';
import { CONNECTION, createProjectConnections } from './index.js';

const ONE = 'fugaro-one';
const TOKEN = 'not-a-credential-test-id-token';
const DATABASE = 'https://fake-default-rtdb.firebaseio.com';
const MIDNIGHT = Date.parse('2026-12-25T00:00:00Z');
const RUNS = { 'acme-app-0123456789abcdef': { '20261224-101500-ab12': { repo: 'acme/app', requestedBy: 'dana@example.test' } } };
const answer = (value, status = 200) => ({ status, text: async () => (typeof value === 'string' ? value : JSON.stringify(value)) });
const denied = () => answer({ error: 'Permission denied' }, 401);
const settle = async () => {
  for (let i = 0; i < 10; i += 1) await new Promise((resolve) => setImmediate(resolve));
};

function build({ currentState = 'active' } = {}) {
  const world = {
    at: MIDNIGHT - 3_000,
    timers: [],
    app: [],
    sent: [],
    asked: [],
    /** What each node answers, by the first part of its path or its whole. */
    nodes: { agents: () => answer(RUNS), 'config/caps/global': () => answer({ dailyMicros: 50_000_000 }), spend: () => answer({ counted: 1_000_000 }), 'config/kill/global': () => answer(null) },
    access: async () => ({ ok: true, databaseUrl: DATABASE, idToken: TOKEN }),
  };
  world.connections = createProjectConnections({
    access: async (id, options) => {
      world.asked.push(options.fresh);
      return world.access(id, options);
    },
    fetch: async (url, init) => {
      const path = new URL(url).pathname.slice(1).replace(/\.json$/, '');
      world.sent.push({ url, path, init });
      return (world.nodes[path] ?? world.nodes[path.split('/')[0]])(init);
    },
    AppState: { currentState, addEventListener: (_event, listener) => {
      world.app.push(listener);
      return { remove: () => world.app.splice(world.app.indexOf(listener), 1) };
    } },
    now: () => world.at,
    setTimer: (run, delay) => {
      const timer = { run, delay };
      world.timers.push(timer);
      return timer;
    },
    clearTimer: (timer) => {
      if (world.timers.includes(timer)) world.timers.splice(world.timers.indexOf(timer), 1);
    },
  });
  world.state = (id = ONE) => world.connections.state(id);
  world.begin = async (id = ONE) => {
    world.connections.start(id);
    await settle();
  };
  /** Let the one timer that waits run out, and answer how long it was. */
  world.tick = async () => {
    assert.equal(world.timers.length, 1);
    const [{ run, delay }] = world.timers.splice(0);
    world.at += delay;
    run();
    await settle();
    return delay;
  };
  world.app.say = async (state) => {
    for (const listener of [...world.app]) listener(state);
    await settle();
  };
  return world;
}

test('a round reads the four nodes with the token, and a screen gets one frozen snapshot', async () => {
  const world = build();
  assert.deepEqual(world.state(), { status: CONNECTION.LOADING, data: null, readAt: null });
  const seen = [];
  const leave = world.connections.subscribe(() => seen.push(world.state().status));
  await world.begin();
  assert.deepEqual(seen, [CONNECTION.LOADING, CONNECTION.LIVE]);
  const day = MIDNIGHT / 86_400_000;
  assert.deepEqual(world.sent.map(({ url }) => url), ['agents', 'config/caps/global', `spend/${day - 1}/global`, 'config/kill/global'].map((path) => `${DATABASE}/${path}.json?auth=${TOKEN}`));
  for (const { init } of world.sent) assert.deepEqual([init.redirect, init.credentials, init.headers], ['error', 'omit', undefined]);
  const { data, readAt } = world.state();
  assert.deepEqual([data.runs[0].repo, data.dailyCapUsd, data.countedUsd, readAt], ['acme/app', 50, 1, world.at]);
  assert.ok(Object.isFrozen(world.state()));
  assert.equal(JSON.stringify(world.state()).includes(TOKEN), false);
  leave();
  // The next round is past midnight UTC, and reads the new day.
  assert.equal(await world.tick(), 5_000);
  assert.equal(world.sent[6].path, `spend/${day}/global`);
  assert.equal(world.state().data.day, '2026-12-25');
  assert.equal(seen.length, 2, 'who left hears nothing');
});

test('the next round is timed from the end of the last one', async () => {
  const world = build();
  let release;
  world.nodes.agents = () => new Promise((resolve) => { release = () => resolve(answer(RUNS)); });
  await world.begin();
  assert.deepEqual([world.sent.length, world.timers.length], [4, 0]);
  release();
  await settle();
  assert.equal(world.timers.length, 1);
});

test('offline keeps the last data and its time, waits longer each time up to a minute, and recovers', async () => {
  const world = build();
  await world.begin();
  const { data, readAt } = world.state();
  const spend = world.nodes.spend;
  world.nodes.spend = () => { throw new Error(`failed: ${world.sent.at(-1).url}`); };
  await world.tick();
  assert.deepEqual(world.state(), { status: CONNECTION.OFFLINE, data, readAt });
  const waits = [];
  for (let i = 0; i < 5; i += 1) waits.push(await world.tick());
  assert.deepEqual(waits, [10_000, 20_000, 40_000, 60_000, 60_000]);
  world.nodes.spend = spend;
  await world.tick();
  assert.equal(world.state().status, CONNECTION.LIVE);
  assert.equal(await world.tick(), 5_000);
});

test('a request that never ends is offline', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const world = build();
  world.nodes.agents = () => new Promise(() => {});
  await world.begin();
  t.mock.timers.tick(15_000);
  await settle();
  assert.deepEqual(world.state(), { status: CONNECTION.OFFLINE, data: null, readAt: null });
});

test('an answer that is not one is told apart from no answer', async () => {
  for (const wrong of [answer('<html>'), answer({ error: 'x' }, 500), answer('"a registry"'), answer('x'.repeat((2 << 20) + 1))]) {
    const world = build();
    world.nodes.agents = () => wrong;
    await world.begin();
    assert.equal(world.state().status, CONNECTION.UNREACHABLE);
    assert.equal(world.timers.length, 1);
  }
});

test('a registry larger than a token answer is read', async () => {
  const world = build();
  const [[slug, [[run, entry]]]] = Object.entries(RUNS).map(([one, held]) => [one, Object.entries(held)]);
  const many = Object.fromEntries(Array.from({ length: 200 }, (_, i) => [`${run}${i}`, { ...entry, action: 'x'.repeat(200), coder: 'x'.repeat(200) }]));
  world.nodes.agents = () => answer({ [slug]: many });
  await world.begin();
  assert.equal(world.state().data.runs.length, 200);
});

test('runs alone refused is a project to update, and not a revoked phone', async () => {
  const world = build();
  world.nodes.agents = denied;
  await world.begin();
  const { status, data } = world.state();
  assert.deepEqual([status, data.runs, data.dailyCapUsd], [CONNECTION.NEEDS_UPDATE, null, 50]);
  assert.deepEqual(world.asked, [false], 'the token was good');
  world.nodes.agents = () => answer(RUNS);
  await world.tick();
  assert.equal(world.state().status, CONNECTION.LIVE);
});

test('a refused token is replaced once, and then the answer stands', async () => {
  const world = build();
  const old = Object.keys(world.nodes);
  const good = { ...world.nodes };
  for (const name of old) world.nodes[name] = (init) => (world.asked.at(-1) ? good[name](init) : denied());
  await world.begin();
  assert.equal(world.state().status, CONNECTION.LIVE);
  assert.deepEqual(world.asked, [false, true]);

  const refused = build();
  for (const name of old) refused.nodes[name] = denied;
  await refused.begin();
  assert.equal(refused.state().status, CONNECTION.UNREACHABLE);
  assert.deepEqual(refused.asked, [false, true]);
});

test('each refusal of the session has its status, and an end drops the data and the polling', async () => {
  const cases = [
    [SESSION_CODES.DEVICE_REVOKED, CONNECTION.REVOKED, true],
    [SESSION_CODES.MOBILE_DISABLED, CONNECTION.MOBILE_OFF, true],
    [SESSION_CODES.SIGNED_OUT, CONNECTION.RENEW, true],
    [SESSION_CODES.ABSENT, CONNECTION.RENEW, true],
    [SESSION_CODES.UNREADABLE, CONNECTION.RENEW, true],
    [SESSION_CODES.STORE_FAILED, CONNECTION.LOCKED, false],
    [SESSION_CODES.SIGN_FAILED, CONNECTION.LOCKED, false],
    [SESSION_CODES.NETWORK, CONNECTION.OFFLINE, false],
    [SESSION_CODES.EXCHANGE_REFUSED, CONNECTION.UNREACHABLE, false],
  ];
  for (const [code, status, over] of cases) {
    const world = build();
    await world.begin();
    const good = world.access;
    world.access = async () => ({ ok: false, code });
    await world.tick();
    assert.equal(world.state().status, status, code);
    assert.equal(world.state().data === null, over, code);
    assert.equal(world.timers.length, over ? 0 : 1, code);
    if (!over) continue;
    const asked = world.asked.length;
    await world.app.say('active');
    assert.equal(world.asked.length, asked, 'coming to the front does not revive it');
    world.access = good;
    await world.begin();
    assert.equal(world.state().status, CONNECTION.LIVE, 'a new start does');
  }
});

test('a token goes to a database’s own host, and nowhere else', async () => {
  for (const databaseUrl of ['http://fake.firebaseio.com', 'https://evil.example', 'https://fake.firebaseio.com.evil.example', 'https://fake.firebaseio.com@evil.example', 'https://fake.firebaseio.com/x', 'https://fake.firebaseio.com:8443', undefined]) {
    const world = build();
    world.access = async () => ({ ok: true, databaseUrl, idToken: TOKEN });
    await world.begin();
    assert.deepEqual([world.sent.length, world.state().status], [0, CONNECTION.UNREACHABLE], String(databaseUrl));
  }
  const world = build();
  world.access = async () => ({ ok: true, databaseUrl: 'https://fake.europe-west1.firebasedatabase.app/', idToken: 'a&b' });
  await world.begin();
  assert.equal(world.sent[0].url, 'https://fake.europe-west1.firebasedatabase.app/agents.json?auth=a%26b');
});

test('the background stops the polling, and the front reads at once', async () => {
  const world = build();
  await world.begin();
  await world.app.say('background');
  assert.equal(world.timers.length, 0);
  assert.equal(world.state().status, CONNECTION.LIVE);
  await world.app.say('active');
  assert.deepEqual([world.sent.length, world.timers.length], [8, 1]);

  const behind = build({ currentState: 'background' });
  await behind.begin();
  assert.equal(behind.sent.length, 0);
  await behind.app.say('active');
  assert.equal(behind.state().status, CONNECTION.LIVE);
});

test('a stop aborts what is in flight, and a late answer changes nothing', async () => {
  for (const end of [(world) => world.connections.stop(ONE), (world) => world.connections.stopAll(), (world) => world.app.say('background')]) {
    const world = build();
    let release;
    world.nodes.agents = () => new Promise((resolve) => { release = () => resolve(answer(RUNS)); });
    await world.begin();
    await end(world);
    assert.ok(world.sent.every(({ init }, i) => i > 0 || init.signal.aborted));
    let heard = 0;
    world.connections.subscribe(() => { heard += 1; });
    release();
    await settle();
    assert.deepEqual([world.state().status, heard, world.timers.length], [CONNECTION.LOADING, 0, 0]);
  }
  // A token that comes after the stop is sent nowhere.
  const world = build();
  let give;
  world.access = () => new Promise((resolve) => { give = () => resolve({ ok: true, databaseUrl: DATABASE, idToken: TOKEN }); });
  await world.begin();
  world.connections.stop(ONE);
  give();
  await settle();
  assert.equal(world.sent.length, 0);
});

test('one connection per project: a second start shares it, and another project has its own', async () => {
  const world = build();
  world.connections.start(ONE);
  await world.begin();
  assert.deepEqual([world.sent.length, world.timers.length, world.app.length], [4, 1, 1]);
  await world.begin('fugaro-two');
  assert.deepEqual([world.timers.length, world.app.length], [2, 1]);
  world.connections.stop(ONE);
  assert.deepEqual([world.state().status, world.state('fugaro-two').status, world.timers.length], [CONNECTION.LOADING, CONNECTION.LIVE, 1]);
  world.connections.stopAll();
  assert.deepEqual([world.timers.length, world.app.length], [0, 0]);
});
