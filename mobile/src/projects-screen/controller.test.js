// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects list's controller. The store under it is driven for real in
// `src/pairing-screen/controller.test.js`; here it is a list of answers.

import assert from 'node:assert/strict';
import test from 'node:test';

import { REMOVALS } from '../pairing-screen/index.js';
import { NOTICES, PROJECT_STATES as P, createProjects, stateOf } from './index.js';

const ID = 'password.uid-0';
const EMAIL = 'dana@example.test';
const project = (id, over = {}) => ({ project_id: id, identity: ID, session: { role: 'operator' }, ...over });

function build({ held = [project('one')], answers = {}, people = [{ id: ID, provider: 'password', email: EMAIL }], token = { ok: true }, ...rest } = {}) {
  const world = { held, answers, people, token, ending: REMOVALS.ENDED, asked: [] };
  const projects = {
    all: async () => {
      if (world.held === null) throw new Error('store-failed');
      return world.held;
    },
    check: async (id) => {
      world.asked.push(id);
      return (await world.answers[id]) ?? { ok: true, role: 'operator' };
    },
    remove: async (id) => {
      if (world.ending === null) throw new Error('store-failed');
      if (world.ending !== REMOVALS.PAIRING) world.held = world.held.filter((one) => one.project_id !== id);
      return world.ending;
    },
  };
  const identities = { list: async () => ({ ok: true, identities: world.people }), idToken: async () => world.token };
  const paired = createProjects({ identities, projects, onAdd: async () => null, onSignInAgain: async () => null, ...rest });
  const states = () => Object.fromEntries(paired.state().rows.map((row) => [row.id, stateOf(row)]));
  return { world, paired, states };
}
const LAPSED = { ok: false, code: 'sign-in-refused', field: 'response', reason: 'TOKEN_EXPIRED' };

test('one project opens directly at a start, and several show the list', async () => {
  const { world, paired } = build();
  await paired.refresh();
  assert.equal(paired.state().open, 'one');
  assert.equal(paired.state().rows[0].account, EMAIL);
  paired.close();
  await paired.refresh();
  assert.equal(paired.state().open, null, 'only at the start: closing it leads to the list');

  world.held = [project('one'), project('two')];
  const several = build({ held: world.held }).paired;
  await several.refresh();
  assert.equal(several.state().open, null);
  several.open('two');
  assert.equal(several.state().open, 'two');
  several.open('three');
  assert.equal(several.state().open, 'two');
});

test('a pairing opens the project it paired', async () => {
  const { world, paired } = build({ held: [] });
  await paired.refresh();
  world.held = [project('one'), project('two')];
  await paired.paired('two');
  assert.equal(paired.state().open, 'two');
  await paired.paired(null);
  assert.equal(paired.state().open, 'two');
});

test('each project has its own state, and one that is gone or slow changes no other', async () => {
  const refused = { gone: 'device_revoked', off: 'mobile_disabled', silent: 'network', broken: 'unknown-code', locked: 'store-failed' };
  let answerSlow;
  const { paired, states, world } = build({
    held: [...Object.keys(refused), 'fine', 'slow'].map((id) => project(id)).concat([
      project('empty', { session: undefined, code: 'absent' }),
      project('damaged', { session: undefined, code: 'unreadable' }),
    ]),
    answers: { ...Object.fromEntries(Object.entries(refused).map(([id, code]) => [id, { ok: false, code }])), slow: new Promise((resolve) => { answerSlow = resolve; }) },
  });
  const reading = paired.refresh();
  await new Promise((resolve) => setImmediate(resolve));
  const now = { gone: P.ENDED, off: P.MOBILE_OFF, silent: P.NO_ANSWER, broken: P.UNAVAILABLE, locked: P.LOCKED, fine: P.OK, empty: P.ENDED, damaged: P.DAMAGED };
  assert.deepEqual(states(), { ...now, slow: P.CHECKING });
  answerSlow({ ok: true, role: 'admin' });
  await reading;
  assert.deepEqual(states(), { ...now, slow: P.OK });
  assert.equal(paired.state().rows.find(({ id }) => id === 'slow').role, 'admin');
  assert.equal(world.asked.includes('empty'), false);
  assert.equal(paired.state().offline, false);
});

test('offline is said only when nothing answered, and the rows stay', async () => {
  const silent = { ok: false, code: 'network' };
  const { world, paired } = build({ held: [project('one'), project('two')], answers: { one: silent, two: silent } });
  await paired.refresh();
  assert.equal(paired.state().offline, true);
  assert.deepEqual(paired.state().rows.map(({ id, role, account }) => [id, role, account]), [['one', 'operator', EMAIL], ['two', 'operator', EMAIL]]);
  world.answers = { one: silent };
  await paired.refresh();
  assert.equal(paired.state().offline, false);
});

test('an account that lapsed or was removed is signed in to again, by the right way in', async () => {
  const calls = [];
  const { world, paired, states } = build({
    token: LAPSED,
    onSignInAgain: async (id) => { calls.push(id); world.token = { ok: true }; return { id }; },
    onAdd: async () => { calls.push('add'); return { id: 'password.uid-9' }; },
  });
  await paired.refresh();
  assert.deepEqual(states(), { one: P.SIGNED_OUT });
  world.token = { ok: false, code: 'network', field: 'fetch' };
  await paired.refresh();
  assert.deepEqual(states(), { one: P.SIGNED_OUT }, 'an offline phone does not hide it');
  await paired.act();
  assert.deepEqual(states(), { one: P.OK });

  world.people = [];
  await paired.refresh();
  assert.deepEqual(states(), { one: P.SIGNED_OUT });
  await paired.act();
  assert.deepEqual(calls, [ID, 'add']);
  assert.equal(paired.state().notice, NOTICES.OTHER_ACCOUNT);
});

test('a project is removed only once it was asked about, and what is said is what happened', async () => {
  const cases = [
    [REMOVALS.ENDED, /access to it has ended/, 1],
    [REMOVALS.NO_ACCESS, /had no access/, 1],
    [REMOVALS.UNCONFIRMED, /Ask an admin to revoke/, 1],
    [REMOVALS.PAIRING, /pairing is still under way/, 2],
    [null, /couldn’t be removed/, 2],
  ];
  for (const [ending, notice, left] of cases) {
    const { world, paired } = build({ held: [project('one'), project('two')] });
    world.ending = ending;
    await paired.refresh();
    paired.open('one');
    await paired.confirm();
    assert.equal(paired.state().rows.length, 2);
    paired.askRemove();
    paired.cancel();
    await paired.confirm();
    assert.equal(paired.state().rows.length, 2);
    paired.askRemove();
    await paired.confirm();
    assert.match(paired.state().notice, notice);
    assert.equal(paired.state().rows.length, left);
    assert.equal(paired.state().open, left === 2 ? 'one' : null);
  }
});

test('a list that cannot be read is said so, and one that lost a name says that', async () => {
  const { world, paired } = build();
  world.held = null;
  await paired.refresh();
  assert.equal(paired.state().status, 'unreadable');
  world.held = [{ project_id: null, identity: null }];
  await paired.refresh();
  assert.equal(paired.state().lost, true);
  assert.deepEqual(paired.state().rows, []);
});

test('an older read publishes nothing over a newer one', async () => {
  let answerOld;
  const { world, paired, states } = build({ answers: { one: new Promise((resolve) => { answerOld = resolve; }) } });
  const old = paired.refresh();
  await new Promise((resolve) => setImmediate(resolve));
  world.answers = {};
  await paired.refresh();
  answerOld({ ok: false, code: 'device_revoked' });
  await old;
  assert.deepEqual(states(), { one: P.OK });
});

test('coming back to the front reads again, once a minute at most', async () => {
  let now = 0;
  const { world, paired } = build({ now: () => now });
  await paired.refresh();
  now = 59_999;
  await paired.resume();
  assert.equal(world.asked.length, 1);
  now = 60_000;
  await paired.resume();
  await paired.resume();
  assert.equal(world.asked.length, 2);
});
