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

function build({ held = [project('one')], answers = {}, people = [{ id: ID, provider: 'password', email: EMAIL }], token = { ok: true }, lists = {}, ...rest } = {}) {
  const world = { held, answers, people, token, ending: REMOVALS.ENDED, asked: [], lists, back: {}, restores: [], forgotten: [] };
  const projects = {
    all: async () => {
      if (world.held === null) throw new Error('store-failed');
      return world.held;
    },
    check: async (id) => {
      world.asked.push(id);
      return (await world.answers[id]) ?? { ok: true, role: 'operator' };
    },
    offered: async (id) => world.lists[id] ?? { ok: true, entries: [] },
    restore: async (id, entry) => {
      world.restores.push([id, entry]);
      const answer = (await world.back[id]) ?? { ok: true, saved: true };
      if (answer.ok) world.held = [...world.held.filter((one) => one.project_id !== id), project(id)];
      return answer;
    },
    forget: async (identity, entry) => {
      world.forgotten.push([identity, entry]);
      return (await world.forgetting?.(identity)) ?? null;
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

test('a removed project is off the screen before the lists are read again', async () => {
  const { world, paired } = build({ held: [project('one'), project('two')] });
  await paired.refresh();
  paired.open('one');
  paired.askRemove();
  const seen = [];
  paired.subscribe(() => seen.push(paired.state().rows.find((row) => row.id === 'one')?.busy ?? 'gone'));
  world.ending = REMOVALS.ENDED;
  await paired.confirm();
  assert.deepEqual([...new Set(seen.slice(seen.indexOf(true)))], [true, 'gone']);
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

const listed = (...ids) => ({ [ID]: { ok: true, entries: ids.map((id) => ({ project_id: id, endpoint: `https://${id}.example.test/mobile` })) } });
const offers = (paired) => paired.state().offers.map(({ id, busy, refusal }) => [id, busy, refusal?.sentence ?? null]);

test('an account’s projects are offered, and none comes back without a tap', async () => {
  const { world, paired } = build({ held: [], lists: listed('one', 'two') });
  await paired.refresh();
  await paired.refresh();
  assert.deepEqual(offers(paired), [['one', false, null], ['two', false, null]]);
  assert.equal(paired.state().offers[0].account, EMAIL);
  assert.equal(paired.state().offers[0].host, 'one.example.test');
  assert.deepEqual(world.restores, []);

  await paired.restore(paired.state().offers[0].key);
  assert.deepEqual(world.restores, [['one', { project_id: 'one', endpoint: 'https://one.example.test/mobile' }]]);
  assert.deepEqual(offers(paired), [['two', false, null]], 'a project on this phone is not offered');
  assert.equal(paired.state().notice, NOTICES.restored('one'));
  assert.deepEqual(paired.state().rows.map(({ id }) => id), ['one']);
});

test('each project comes back or says why on its own, and can be tried again', async () => {
  const { world, paired } = build({ held: [], lists: listed('good', 'slow', 'off', 'unsaved') });
  let answerSlow;
  world.back = { slow: new Promise((resolve) => { answerSlow = resolve; }), off: { ok: false, code: 'mobile_disabled' }, unsaved: { ok: true, saved: false } };
  await paired.refresh();
  const all = paired.restoreAll();
  const again = paired.restoreAll();
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(world.restores.length, 4, 'a second tap starts nothing twice');
  assert.deepEqual(offers(paired).map(([id, busy]) => [id, busy]), [['slow', true], ['off', false]]);
  answerSlow({ ok: false, code: 'network' });
  await Promise.all([all, again]);
  assert.match(paired.state().notice, /good is back.*unsaved is back, but/);
  assert.match(offers(paired)[0][2], /connection/);
  assert.match(offers(paired)[1][2], /Phone access is turned off for this project\. Ask an admin\./);

  world.back = {};
  await paired.refresh();
  assert.match(offers(paired)[1][2], /Phone access is turned off for this project\. Ask an admin\./, 'a refresh does not hide it');
  await paired.restore(paired.state().offers[0].key);
  assert.deepEqual(offers(paired).map(([id]) => id), ['off']);
});

test('each refusal has its own true sentence, short enough to read', async () => {
  const says = {
    not_a_member: /no longer has access/,
    strict_new_device_needs_qr: /admin to approve each phone/,
    mobile_disabled: /Phone access is turned off for this project\. Ask an admin\./,
    provider_not_accepted: /way this account signs in/,
    network: /connection/,
    'unknown-code': /isn’t working right now/,
    'assertion-absent': /isn’t working right now/,
    'sign-in-again': /Sign in again/,
    auth_too_old: /Sign in again/,
    'store-failed': /Unlock the phone/,
    'consumer-key-mismatch': /refused it/,
    restore_needs_code: /new code.*admin disconnects a phone.*`fugaro pair`/,
    device_revoked: /project refused to bring this phone back/,
    refused: /project refused to bring this phone back/,
    invite_void: /project refused to bring this phone back/,
    list_full: /list for this account is full/,
  };
  for (const [code, sentence] of Object.entries(says)) {
    const { world, paired } = build({ held: [], lists: listed('one') });
    world.back = { one: { ok: false, code } };
    await paired.refresh();
    await paired.restoreAll();
    const [[, , said]] = offers(paired);
    assert.match(said, sentence, code);
    assert.ok(said.length <= 140, `${code}: ${said.length}`);
  }
  const { world, paired } = build({ held: [], lists: listed('one') });
  world.back = { one: Promise.reject(new Error('store-failed')) };
  await paired.refresh();
  await paired.restoreAll();
  assert.match(offers(paired)[0][2], /Unlock the phone/);
});

test('a sign-in that is over is signed in to again, and then the project is tapped once more', async () => {
  const signed = [];
  const { world, paired } = build({ held: [], lists: listed('one'), onSignInAgain: async (id) => { signed.push(id); return { id }; } });
  world.back = { one: { ok: false, code: 'auth_too_old' } };
  await paired.refresh();
  await paired.restoreAll();
  await paired.restoreAll();
  assert.equal(world.restores.length, 1, 'only a sign-in helps it');
  world.back = {};
  await paired.restore(paired.state().offers[0].key);
  assert.deepEqual(signed, [ID]);
  assert.deepEqual(offers(paired), [['one', false, null]]);
  assert.equal(world.restores.length, 1);
  await paired.restore(paired.state().offers[0].key);
  assert.deepEqual(offers(paired), []);
});

test('a list that cannot be read is said so for an account with nothing here, and offline is not a sign-in', async () => {
  for (const code of ['network', 'sign-in-again']) {
    const { world, paired } = build({ held: [], lists: { [ID]: { ok: false, code } } });
    await paired.refresh();
    assert.equal(paired.state().unchecked, code);
    world.lists = listed('one');
    await paired.refresh();
    assert.equal(paired.state().unchecked, null);
    world.lists = { [ID]: { ok: false, code } };
    await paired.refresh();
    assert.equal(paired.state().unchecked, null, 'what was read stays');
    assert.equal(paired.state().offers.length, 1);
    world.people = [];
    await paired.refresh();
    assert.equal(paired.state().offers.length, 0, 'an account that left offers nothing');
  }
  const { paired } = build({ lists: { [ID]: { ok: false, code: 'network' } } });
  await paired.refresh();
  assert.equal(paired.state().unchecked, null);
});

test('a project whose access ended comes back from its page, or says why it did not', async () => {
  const gone = project('one', { session: undefined, code: 'absent' });
  const { world, paired, states } = build({ held: [gone] });
  await paired.refresh();
  assert.deepEqual(states(), { one: P.ENDED });
  assert.deepEqual(world.restores, []);
  world.back = { one: { ok: false, code: 'not_a_member' } };
  await paired.act();
  assert.match(paired.state().notice, /no longer has access/);
  assert.deepEqual([paired.state().rows[0].busy, paired.state().rows[0].signedOut], [false, false]);
  world.back = { one: { ok: false, code: 'auth_too_old' } };
  await paired.act();
  assert.equal(paired.state().rows[0].signedOut, true);
  await paired.act();
  assert.equal(world.restores.length, 2, 'then the tap opens the sign-in');
  world.back = {};
  await paired.act();
  assert.deepEqual(states(), { one: P.OK });
  assert.equal(paired.state().notice, NOTICES.restored('one'));
});

test('a project its connection found ended comes back, while its row still says connected', async () => {
  const { world, paired, states } = build();
  await paired.refresh();
  assert.deepEqual(states(), { one: P.OK });
  await paired.act();
  assert.deepEqual(world.restores, []);
  await paired.act(true);
  assert.equal(world.restores.length, 1);
  assert.equal(paired.state().notice, NOTICES.restored('one'));
});

test('a row says whether its account keeps it, once the list was told', async () => {
  const { paired } = build({ answers: { one: { ok: true, role: 'operator', remembered: Promise.resolve('full') } } });
  await paired.refresh();
  assert.equal(paired.state().rows[0].remembered, 'full');
});

test('a project removed here is offered again, and not called missing', async () => {
  const { paired } = build({ lists: listed('one') });
  await paired.refresh();
  assert.deepEqual(offers(paired), []);
  paired.askRemove();
  await paired.confirm();
  assert.deepEqual(offers(paired), [['one', false, null]]);
  assert.equal(paired.state().unchecked, null);
});

test('a list an older read asked for is not drawn over a newer one', async () => {
  let answerOld;
  const { world, paired } = build({ held: [], lists: { [ID]: new Promise((resolve) => { answerOld = resolve; }) } });
  const old = paired.refresh();
  await new Promise((resolve) => setImmediate(resolve));
  world.lists = listed('new');
  await paired.refresh();
  answerOld(listed('old')[ID]);
  await old;
  assert.deepEqual(offers(paired).map(([id]) => id), ['new']);
});

const SECOND = 'password.uid-1';
const people = [{ id: ID, provider: 'password', email: EMAIL }, { id: SECOND, provider: 'password', email: 'lee@example.test' }];

test('an offer is forgotten once asked about, in every account that has the same one', async () => {
  const [one] = listed('one')[ID].entries;
  const elsewhere = { ...one, endpoint: 'https://elsewhere.example.test' };
  const { world, paired } = build({ held: [], people: [...people, { id: 'password.uid-2', provider: 'password', email: 'kim@example.test' }], lists: { [ID]: { ok: true, entries: [one] }, [SECOND]: { ok: true, entries: [one] }, 'password.uid-2': { ok: true, entries: [elsewhere] } } });
  await paired.refresh();
  const [{ key }] = paired.state().offers;
  await paired.forget();
  assert.deepEqual(world.forgotten, [], 'nothing is forgotten that was not asked about');
  paired.askForget(key);
  assert.equal(paired.state().forgetting, key);
  paired.cancel();
  await paired.forget();
  assert.deepEqual(world.forgotten, []);
  paired.askForget(key);
  world.lists = { 'password.uid-2': { ok: true, entries: [elsewhere] } };
  await paired.forget();
  assert.deepEqual(world.forgotten, [[ID, one], [SECOND, one]]);
  assert.deepEqual(paired.state().offers.map(({ host }) => host), ['elsewhere.example.test']);
  assert.equal(paired.state().notice, 'one at one.example.test was forgotten.');
});

test('a forget that failed says so and leaves the offer, in that account alone', async () => {
  const { world, paired } = build({ held: [], people, lists: { ...listed('one'), [SECOND]: listed('one')[ID] } });
  world.forgetting = (identity) => (identity === SECOND ? 'network' : null);
  await paired.refresh();
  paired.askForget(paired.state().offers[0].key);
  world.lists = { [ID]: { ok: true, entries: [] }, [SECOND]: listed('one')[ID] };
  await paired.forget();
  assert.deepEqual(paired.state().offers.map(({ identity, busy }) => [identity, busy]), [[SECOND, false]]);
  assert.match(paired.state().offers[0].refusal.sentence, /still saved/);
  assert.equal(paired.state().notice, null);
  world.forgetting = () => 'sign-in-again';
  paired.askForget(paired.state().offers[0].key);
  await paired.forget();
  assert.equal(paired.state().offers[0].refusal.signIn, true);
  world.forgetting = () => { throw new Error('store-failed'); };
  paired.askForget(paired.state().offers[0].key);
  await paired.forget();
  assert.equal(paired.state().offers.length, 1);
  assert.match(paired.state().offers[0].refusal.sentence, /still saved/);
});

test('another saved project with a paired one’s id can be forgotten, and never brought back', async () => {
  const [right] = listed('one')[ID].entries;
  const wrong = { ...right, endpoint: 'https://wrong.example.test' };
  const { world, paired } = build({ held: [project('one', right)], lists: { [ID]: { ok: true, entries: [wrong] } } });
  await paired.refresh();
  const [offer] = paired.state().offers;
  assert.deepEqual([offer.host, offer.conflict], ['wrong.example.test', true]);
  assert.equal(paired.state().rows[0].host, 'one.example.test');
  await paired.restore(offer.key);
  await paired.restoreAll();
  assert.deepEqual(world.restores, []);
  const asked = world.asked.length;
  world.lists = { [ID]: { ok: true, entries: [right] } };
  paired.askForget(offer.key);
  await paired.forget();
  assert.deepEqual(world.forgotten, [[ID, wrong]]);
  assert.equal(world.asked.length, asked + 1, 'the paired one is asked again, and so saved');
  assert.deepEqual(paired.state().offers, [], 'its own entry is no offer');
});

test('the question closes when the entry it is about changes, and only then', async () => {
  const [asked] = listed('one')[ID].entries;
  const changes = [
    [[{ ...asked, endpoint: 'https://other.example.test/mobile' }], true],
    [[{ ...asked, consumer_key_fingerprint: 'b' }], true],
    [[], true],
    [[{ ...asked }], false],
  ];
  for (const [entries, closes] of changes) {
    const { world, paired } = build({ held: [], lists: listed('one') });
    await paired.refresh();
    const [{ key }] = paired.state().offers;
    paired.askForget(key);
    world.lists = { [ID]: { ok: true, entries } };
    await paired.refresh();
    assert.equal(paired.state().forgetting, closes ? null : key);
    await paired.forget();
    assert.deepEqual(world.forgotten, closes ? [] : [[ID, asked]]);
  }
});

test('another key under a paired project’s id and address is another project', async () => {
  const [right] = listed('one')[ID].entries;
  const { paired } = build({ held: [project('one', { ...right, consumer_key_fingerprint: 'a' })], lists: { [ID]: { ok: true, entries: [{ ...right, consumer_key_fingerprint: 'b' }] } } });
  await paired.refresh();
  assert.equal(paired.state().offers[0].conflict, true);
});
