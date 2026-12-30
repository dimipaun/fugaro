// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Bringing projects back, over the real identity store, assertion client,
// restore and phone stores: only the network and the Keychain are fakes.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import test from 'node:test';

import { ed25519 } from '@noble/curves/ed25519.js';

import { MemorySecureStore } from '../accounts/index.js';
import { PairedListStore } from '../continuity/index.js';
import { pairedListItem } from '../continuity/sync.js';
import { passwordProject } from '../identity/fake.js';
import { createAssertionFor } from '../identity/index.js';
import { encodeBase64url } from '../pairing/base64url.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { FAKE_POLICY, refreshAnswer } from '../session/fake.js';
import { ProjectSessionStore } from '../session/refresh.js';
import { createPairedProjects } from './index.js';

const PAIRED_LISTS_ITEM = 'fugaro.paired-lists';
const EMAIL = 'dana@example.test';
const ID = 'password.uid-0';
const PROJECT = 'fugaro-example';
const ENDPOINT = 'https://mobile.example.test';
const CONSUMER_KEY = new Uint8Array(32).fill(3);
const ENTRY = {
  project_id: PROJECT,
  endpoint: ENDPOINT,
  identity: ID,
  consumer_key_fingerprint: createHash('sha256').update(CONSUMER_KEY).digest('base64url'),
};
const SESSION = {
  project_id: PROJECT,
  endpoint: ENDPOINT,
  database_url: 'https://db.example.test',
  api_key: 'synthetic-api-key',
  role: 'operator',
  policy: { costly_modes: [], biometric_on_costly: false, compact_threshold_percent: 0, crash_reports: false },
  consumer_public_key: encodeBase64url(CONSUMER_KEY),
  refresh_token: 'synthetic-restored-refresh',
  custom_token: 'synthetic-custom',
  expires_in: 3600,
};
const answer = (status, body) => ({ status, text: async () => JSON.stringify(body) });
const offline = () => {
  throw new Error('offline');
};

async function build(t, { port = new MemorySecureStore(), person } = {}) {
  const account = person ?? passwordProject(t, { [EMAIL]: { password: 'synthetic-word', confirmed: true } });
  const { identities } = account;
  if (person === undefined) await identities.signInWithPassword({ email: EMAIL, password: 'synthetic-word' });
  const asked = [];
  const routes = {
    'paired-list': () => answer(200, { entries: [ENTRY] }),
    challenge: () => answer(200, { challenge: 'synthetic-challenge', expires_in: 600 }),
    assertion: () => answer(200, { assertion: 'synthetic.assertion.jws' }),
    restore: () => answer(200, SESSION),
    refresh: () => ({ status: 200, text: async () => refreshAnswer() }),
    'revoke-self': () => answer(200, {}),
    'accounts:signInWithCustomToken?key=synthetic-api-key': () => answer(200, { idToken: 'synthetic-device-token', expiresIn: '3600' }),
  };
  const fetch = async (url, init) => {
    const route = url.split('/').at(-1);
    asked.push({ route, url, method: init.method, body: init.body, redirect: init.redirect });
    return routes[route](init);
  };
  const deviceKey = new DeviceKeyStore({ port, ed25519 });
  const projectStore = new ProjectSessionStore(port);
  const list = new PairedListStore({ port });
  const projects = createPairedProjects({ identities, list, projectStore, deviceKey, assertionFor: createAssertionFor({ identities, fetch }), fetch });
  const keyOf = async () => {
    const held = await deviceKey.publicKey(PROJECT);
    return held.ok ? encodeBase64url(held.publicKey) : held.code;
  };
  return { account, port, projects, projectStore, deviceKey, list, routes, asked, keyOf, names: () => asked.map(({ route }) => route) };
}

/** Bring back what a new phone's account has. */
async function bringBack({ projects }) {
  const { entries } = await projects.offered(ID);
  return projects.restore(PROJECT, entries.find((one) => one.project_id === PROJECT));
}

test('a new phone is told what the account has, and brings it back with a key of its own', async (t) => {
  const phone = await build(t);
  const offered = await phone.projects.offered(ID);
  assert.deepEqual(offered, { ok: true, entries: [ENTRY] });
  assert.deepEqual(phone.names(), ['paired-list']);
  assert.equal(phone.asked[0].method, 'GET');
  assert.deepEqual(phone.port.keys(), [], 'asking stores nothing');

  assert.deepEqual(await phone.projects.restore(PROJECT, offered.entries[0]), { ok: true, saved: true });
  assert.deepEqual(phone.names(), ['paired-list', 'challenge', 'assertion', 'restore']);
  assert.equal(JSON.parse(phone.asked[3].body).device_public_key, await phone.keyOf());
  // The project's own switch is not known here, so its name is sent nowhere.
  assert.equal(phone.asked.some(({ method }) => method === 'PUT'), false);

  const later = await build(t, { port: phone.port, person: phone.account });
  const [opened] = await later.projects.all();
  assert.equal(opened.project_id, PROJECT);
  assert.equal(opened.identity, ID);
  assert.equal(later.projects.signer(PROJECT).consumerKey, SESSION.consumer_public_key);
  assert.equal((await later.projects.check(PROJECT)).role, 'operator');
  assert.equal(later.names().includes('restore'), false, 'a restart needs no second restore');
});

test('a refused restore leaves nothing on the phone, and offline is not a sign-in', async (t) => {
  const phone = await build(t);
  const refusals = [
    ['restore', () => answer(403, { code: 'strict_new_device_needs_qr' }), 'strict_new_device_needs_qr'],
    ['restore', () => answer(503, { code: 'not_a_member' }), 'unknown-code'],
    ['challenge', offline, 'network'],
    ['assertion', offline, 'network'],
    ['assertion', () => answer(401, { error: { code: 'unverified_id_token' } }), 'sign-in-again'],
    ['assertion', () => answer(503, { error: { code: 'assertion_unavailable' } }), 'assertion-absent'],
  ];
  for (const [route, refused, code] of refusals) {
    const works = phone.routes[route];
    phone.routes[route] = refused;
    assert.equal((await bringBack(phone)).code, code);
    assert.deepEqual(phone.port.keys(), [], code);
    phone.routes[route] = works;
  }
  assert.equal((await bringBack(phone)).ok, true);
});

test('the list itself is refused as offline or as a sign-in that is over', async (t) => {
  const { projects, routes } = await build(t);
  routes['paired-list'] = offline;
  assert.equal((await projects.offered(ID)).code, 'network');

  const over = { idToken: async () => ({ ok: false, code: 'sign-in-refused', reason: 'TOKEN_EXPIRED' }) };
  const lapsed = await build(t, { person: { identities: over } });
  assert.equal((await lapsed.projects.offered(ID)).code, 'sign-in-again');
  assert.deepEqual(lapsed.names(), []);
});

test('a session that ended comes back in its own place, and one that works is left alone', async (t) => {
  const phone = await build(t);
  await bringBack(phone);
  const first = await phone.keyOf();
  const sent = phone.asked.length;
  assert.equal((await phone.projects.restore(PROJECT)).ok, true);
  assert.equal(phone.names().slice(sent).includes('restore'), false);
  assert.equal(await phone.keyOf(), first);

  phone.routes.refresh = () => answer(403, { code: 'device_revoked' });
  const later = await build(t, { port: phone.port, person: phone.account });
  later.routes.refresh = phone.routes.refresh;
  await later.projects.all();
  assert.equal((await later.projects.check(PROJECT)).ok, false);
  later.routes.restore = () => answer(403, { code: 'not_a_member' });
  assert.equal((await later.projects.restore(PROJECT)).code, 'not_a_member');
  assert.equal((await later.projects.all()).length, 1, 'it stays listed');
  later.routes.restore = () => answer(200, SESSION);
  later.routes.refresh = () => ({ status: 200, text: async () => refreshAnswer() });
  assert.deepEqual(await later.projects.restore(PROJECT), { ok: true, saved: true });
  assert.notEqual(await later.keyOf(), first);
  assert.equal((await later.projects.check(PROJECT)).ok, true);
  assert.equal((await later.projects.all()).length, 1);
});

test('what an interrupted try left is ended at the project first, and kept while it cannot be', async (t) => {
  const phone = await build(t);
  await phone.list.put(ID, [{ ...ENTRY, name: '' }]);
  await phone.deviceKey.create(PROJECT);
  await phone.projectStore.put(PROJECT, 'synthetic-left-refresh');
  phone.routes['revoke-self'] = offline;
  assert.equal((await phone.projects.restore(PROJECT)).code, 'network');
  assert.equal((await phone.projectStore.get(PROJECT)).token, 'synthetic-left-refresh');
  phone.routes['revoke-self'] = () => answer(200, {});
  assert.deepEqual(await phone.projects.restore(PROJECT), { ok: true, saved: true });
  assert.equal((await phone.projectStore.get(PROJECT)).token, SESSION.refresh_token);
});

test('a token that no readable list names is never sent to an offered host', async (t) => {
  const phone = await build(t);
  await phone.list.put(ID, [{ ...ENTRY, name: '' }]);
  await phone.deviceKey.create(PROJECT);
  await phone.projectStore.put(PROJECT, 'synthetic-left-refresh');
  await phone.port.setItem(PAIRED_LISTS_ITEM, 'damaged');
  await phone.port.setItem(pairedListItem(ID), 'damaged');
  await bringBack(phone);
  assert.ok(phone.names().includes('restore'));
  assert.equal(phone.names().includes('revoke-self'), false);
  assert.equal(phone.asked.some(({ body }) => body?.includes('synthetic-left-refresh')), false);
});

test('an account that leaves while its project comes back takes the project with it', async (t) => {
  const phone = await build(t);
  phone.routes.restore = async () => {
    await phone.account.identities.remove(ID);
    return answer(200, SESSION);
  };
  assert.equal((await bringBack(phone)).ok, false);
  assert.equal(phone.names().at(-1), 'revoke-self');
  assert.deepEqual(await phone.projects.all(), []);
  assert.equal(await phone.keyOf(), 'absent');
});

test('a sign-out that comes meanwhile waits, and finds the project', async (t) => {
  const phone = await build(t);
  const { entries } = await phone.projects.offered(ID);
  const coming = phone.projects.restore(PROJECT, entries[0]);
  const found = await phone.projects.all();
  assert.equal((await coming).ok, true);
  assert.deepEqual(found.map((one) => [one.project_id, one.session !== undefined]), [[PROJECT, true]]);
});

const OTHER = { ...ENTRY, project_id: 'other-project', endpoint: 'https://other.example.test' };

/** A phone with the project on it, whose answers say `sync`, over a list the service really keeps. */
async function syncing(t, { sync, entries }) {
  const phone = await build(t);
  const service = { entries: [ENTRY] };
  phone.routes['paired-list'] = ({ method, body }) => {
    if (method === 'PUT') service.entries = JSON.parse(body).entries;
    return answer(200, { entries: service.entries });
  };
  const policy = { ...FAKE_POLICY, ...(sync === undefined ? {} : { sync }) };
  phone.routes.restore = () => answer(200, { ...SESSION, policy });
  phone.routes.refresh = () => ({ status: 200, text: async () => refreshAnswer({ policy }) });
  assert.equal((await bringBack(phone)).ok, true);
  service.entries = entries;
  const said = async (projects = phone.projects) => (await projects.check(PROJECT)).remembered;
  const puts = () => phone.asked.filter(({ method }) => method === 'PUT').length;
  return { ...phone, service, said, puts };
}

test('sync on names the project for the account’s other phones, once, and keeps the rest', async (t) => {
  const phone = await syncing(t, { sync: true, entries: [OTHER] });
  assert.equal(await phone.said(), 'kept');
  assert.deepEqual(phone.service.entries, [OTHER, ENTRY]);
  const asked = phone.names().filter((name) => name === 'paired-list').length;
  assert.equal(await phone.said(), 'kept');
  assert.equal(phone.names().filter((name) => name === 'paired-list').length, asked, 'the list is not read again for nothing');
  assert.equal(phone.puts(), 1);
});

test('sync off takes only that project out', async (t) => {
  const phone = await syncing(t, { sync: false, entries: [OTHER, ENTRY] });
  assert.equal(await phone.said(), null);
  assert.deepEqual(phone.service.entries, [OTHER]);
});

test('a switch that is not a boolean writes nothing and removes nothing', async (t) => {
  for (const [sync, entries] of [[undefined, [ENTRY]], [undefined, []], ['off', [ENTRY]], [null, [ENTRY]]]) {
    const phone = await syncing(t, { sync, entries });
    assert.equal(await phone.said(), null);
    assert.equal(phone.puts(), 0, String(sync));
  }
});

test('a switch that changed is followed on the answer that says so', async (t) => {
  const phone = await syncing(t, { sync: true, entries: [] });
  assert.equal(await phone.said(), 'kept');
  const later = await build(t, { port: phone.port, person: phone.account });
  later.routes['paired-list'] = phone.routes['paired-list'];
  later.routes.refresh = () => ({ status: 200, text: async () => refreshAnswer({ policy: { ...FAKE_POLICY, sync: false } }) });
  await later.projects.all();
  assert.equal(await phone.said(later.projects), null);
  assert.deepEqual(phone.service.entries, []);
});

test('a write that did not get through is tried again, and a full list is said', async (t) => {
  const phone = await syncing(t, { sync: true, entries: [] });
  const works = phone.routes['paired-list'];
  phone.routes['paired-list'] = offline;
  assert.equal(await phone.said(), null);
  phone.routes['paired-list'] = works;
  phone.service.entries = Array.from({ length: 200 }, (_, i) => ({ ...OTHER, project_id: `other-${i}` }));
  assert.equal(await phone.said(), 'full');
  assert.equal(phone.puts(), 0);
  phone.service.entries = [];
  assert.equal(await phone.said(), 'kept');
});

test('removing the project from this phone leaves it in the account, to be brought back', async (t) => {
  const phone = await syncing(t, { sync: true, entries: [] });
  await phone.said();
  await phone.projects.remove(PROJECT);
  assert.deepEqual(phone.service.entries, [ENTRY]);
  assert.deepEqual(await phone.projects.all(), []);
  assert.deepEqual(await bringBack(phone), { ok: true, saved: true });
});

test('nothing the phone keeps is written at a level that a backup carries away', async (t) => {
  const port = new MemorySecureStore();
  const levels = [];
  const setItem = port.setItem.bind(port);
  port.setItem = (key, value, options) => {
    levels.push(options?.synced ?? false);
    return setItem(key, value, options);
  };
  const phone = await build(t, { port });
  phone.routes.restore = () => answer(200, { ...SESSION, policy: { ...SESSION.policy, sync: false } });
  await bringBack(phone);
  assert.ok(levels.length > 0 && levels.every((synced) => synced === false));
});

test('a phone whose list is full asks the project for nothing', async (t) => {
  const phone = await build(t);
  const { entries } = await phone.projects.offered(ID);
  const many = Array.from({ length: 30 }, (_, i) => ({ ...ENTRY, project_id: `p${i}`, name: '' }));
  let held = 0;
  while (await phone.list.hasRoom(ID, many.slice(0, held + 1))) held += 1;
  assert.equal((await phone.list.put(ID, many.slice(0, held))).ok, true);
  assert.equal((await phone.projects.restore(PROJECT, entries[0])).code, 'list_full');
  assert.deepEqual(phone.names(), ['paired-list']);
});

test('no project comes back while a pairing is under way', async (t) => {
  const phone = await build(t);
  const { end } = await phone.projects.begin(ENDPOINT);
  assert.equal((await bringBack(phone)).code, 'pairing');
  end();
  assert.equal((await bringBack(phone)).ok, true);
});

test('sync off also takes the project out of the other accounts on this phone', async (t) => {
  const second = 'lee@example.test';
  const word = 'synthetic-word';
  const person = passwordProject(t, { [EMAIL]: { password: word, confirmed: true }, [second]: { password: word, confirmed: true } });
  for (const email of [EMAIL, second]) await person.identities.signInWithPassword({ email, password: word });
  const phone = await build(t, { person });
  const lists = new Map();
  phone.routes['paired-list'] = ({ method, body, headers }) => {
    const who = headers.Authorization;
    if (method === 'PUT') lists.set(who, JSON.parse(body).entries);
    return answer(200, { entries: lists.get(who) ?? [OTHER, ENTRY] });
  };
  const policy = { ...FAKE_POLICY, sync: false };
  phone.routes.refresh = () => ({ status: 200, text: async () => refreshAnswer({ policy }) });
  await bringBack(phone);
  await (await phone.projects.check(PROJECT)).remembered;
  assert.deepEqual([...lists.values()], [[OTHER], [OTHER]]);
});

test('sync writes over and takes out only the entry of the same project, whatever id one claims', async (t) => {
  const others = [
    { ...ENTRY, endpoint: 'https://real.example.test' },
    { ...ENTRY, consumer_key_fingerprint: 'A'.repeat(43) },
  ];
  for (const sync of [true, false]) {
    for (const real of others) {
      const phone = await syncing(t, { sync, entries: [OTHER, real] });
      assert.equal(await phone.said(), sync ? 'taken' : null);
      assert.deepEqual(phone.service.entries, [OTHER, real]);
      assert.equal(phone.puts(), 0);
    }
  }
});

test('an endpoint two parsers read differently is not listed, restored or asked', async (t) => {
  const endpoint = 'https://mobile.example.test\\@evil.example.test/x';
  const phone = await build(t);
  phone.routes['paired-list'] = () => answer(200, { entries: [{ ...ENTRY, endpoint }] });
  assert.equal((await phone.projects.offered(ID)).code, 'bad-response');
  assert.equal((await phone.projects.restore(PROJECT, { ...ENTRY, endpoint })).ok, false);
  phone.routes['paired-list'] = () => answer(200, { entries: [ENTRY] });
  phone.routes.restore = () => answer(200, { ...SESSION, endpoint });
  assert.equal((await bringBack(phone)).code, 'bad-response');
  phone.routes.restore = () => answer(200, { ...SESSION, database_url: endpoint });
  assert.equal((await bringBack(phone)).code, 'bad-response');

  // One an earlier build stored.
  await phone.list.name(ID, [PROJECT]);
  await phone.projectStore.put(PROJECT, 'synthetic-left-refresh');
  await phone.port.setItem(pairedListItem(ID), JSON.stringify({ v: 1, entries: [{ ...ENTRY, name: '', endpoint }] }));
  await phone.projectStore.putDetails(PROJECT, { api_key: 'synthetic-api-key', database_url: endpoint, role: 'operator', policy: SESSION.policy });
  assert.equal((await phone.projectStore.details(PROJECT)).code, 'unreadable');
  const [stored] = await phone.projects.all();
  assert.equal(stored.session, undefined);
  assert.equal(stored.endpoint, undefined);
  await phone.projects.remove(PROJECT);
  assert.equal(phone.asked.some(({ url }) => url.includes('evil')), false);
});

test('an answer from another host is not followed to', async (t) => {
  const phone = await syncing(t, { sync: true, entries: [] });
  await phone.said();
  for (const name of ['paired-list', 'challenge', 'restore']) {
    const sent = phone.asked.filter(({ route }) => route === name);
    assert.ok(sent.length > 0 && sent.every(({ redirect }) => redirect === 'error'), name);
  }
  assert.ok(phone.puts() > 0);
});

test('an offer is the account’s whose list it is, whatever the entry says', async (t) => {
  const phone = await build(t);
  phone.routes['paired-list'] = () => answer(200, { entries: [{ ...ENTRY, identity: 'google.somebody' }] });
  assert.deepEqual((await phone.projects.offered(ID)).entries, [ENTRY]);
});

test('a project is named before its token is saved, and not saved when it can’t be', async (t) => {
  const port = new MemorySecureStore();
  const written = [];
  let full = false;
  const setItem = port.setItem.bind(port);
  port.setItem = async (key, value, options) => {
    if (full && key === PAIRED_LISTS_ITEM) throw new Error('full');
    written.push([key, value.includes(SESSION.refresh_token)]);
    return setItem(key, value, options);
  };
  const phone = await build(t, { port });
  full = true;
  assert.equal((await bringBack(phone)).code, 'store-failed');
  assert.equal(written.some(([, token]) => token), false);
  assert.equal(await phone.keyOf(), 'absent');
  full = false;
  assert.equal((await bringBack(phone)).ok, true);
  assert.ok(written.findIndex(([key]) => key === PAIRED_LISTS_ITEM) < written.findIndex(([, token]) => token));
});

test('forgetting a wrong saved project lets the paired one be saved on its next answer', async (t) => {
  const wrong = { ...ENTRY, endpoint: 'https://wrong.example.test' };
  const phone = await syncing(t, { sync: true, entries: [OTHER, wrong] });
  assert.equal(await phone.said(), 'taken');
  assert.equal(await phone.projects.forget(ID, wrong), null);
  assert.deepEqual(phone.service.entries, [OTHER]);
  assert.equal(await phone.said(), 'kept');
  assert.deepEqual(phone.service.entries, [OTHER, ENTRY]);
  assert.equal(await phone.projects.forget(ID, wrong), null, 'already gone');
  assert.deepEqual(phone.service.entries, [OTHER, ENTRY], 'and the right one stays');
});

test('a forget and a save at the same time lose neither change', async (t) => {
  for (const first of ['save', 'forget']) {
    const phone = await syncing(t, { sync: true, entries: [OTHER] });
    const real = phone.routes['paired-list'];
    let read;
    let release;
    const reading = new Promise((resolve) => { read = resolve; });
    const held = new Promise((resolve) => { release = resolve; });
    phone.routes['paired-list'] = async (init) => {
      phone.routes['paired-list'] = real;
      const early = real(init);
      read();
      await held;
      return early;
    };
    const save = () => phone.said();
    const forget = () => phone.projects.forget(ID, OTHER);
    const [one, two] = first === 'save' ? [save, forget] : [forget, save];
    const started = one();
    await reading;
    const second = two();
    // Long enough for a change that does not wait its turn to finish.
    for (let i = 0; i < 50; i += 1) await new Promise((resolve) => setImmediate(resolve));
    release();
    await Promise.all([started, second]);
    assert.deepEqual(phone.service.entries, [ENTRY], `${first} first`);
  }
});

test('a forgotten project that is paired again is saved again', async (t) => {
  const phone = await syncing(t, { sync: true, entries: [] });
  await phone.said();
  await phone.projects.remove(PROJECT);
  assert.equal(await phone.projects.forget(ID, ENTRY), null);
  assert.deepEqual(phone.service.entries, []);
  phone.service.entries = [];
  await phone.projects.restore(PROJECT, ENTRY);
  assert.equal(await phone.said(), 'kept');
  assert.deepEqual(phone.service.entries, [ENTRY]);
});

test('a forget that did not get through says why', async (t) => {
  const phone = await build(t);
  phone.routes['paired-list'] = offline;
  assert.equal(await phone.projects.forget(ID, ENTRY), 'network');
  const over = { idToken: async () => ({ ok: false, code: 'sign-in-refused', reason: 'TOKEN_EXPIRED' }) };
  const lapsed = await build(t, { person: { identities: over } });
  assert.equal(await lapsed.projects.forget(ID, ENTRY), 'sign-in-again');
});

test('with sync off, what one account refuses does not stop the clean-up of the next', async (t) => {
  const word = 'synthetic-word';
  const emails = [EMAIL, 'lee@example.test', 'kim@example.test'];
  const wrong = { ...ENTRY, endpoint: 'https://wrong.example.test' };
  for (const stuck of ['other-project', 'offline']) {
    const person = passwordProject(t, Object.fromEntries(emails.map((email) => [email, { password: word, confirmed: true }])));
    for (const email of emails) await person.identities.signInWithPassword({ email, password: word });
    const phone = await build(t, { person });
    await bringBack(phone);
    const { identities: held } = await person.identities.list();
    const tokens = await Promise.all(held.map(async ({ id }) => `Bearer ${(await person.identities.idToken(id)).idToken}`));
    const lists = new Map(tokens.map((token) => [token, [ENTRY]]));
    const own = tokens[held.findIndex(({ id }) => id === ID)];
    const second = tokens.find((token) => token !== own);
    if (stuck === 'other-project') for (const token of [own, second]) lists.set(token, [wrong]);
    phone.routes['paired-list'] = ({ method, body, headers }) => {
      if (stuck === 'offline' && headers.Authorization === second) return offline();
      if (method === 'PUT') lists.set(headers.Authorization, JSON.parse(body).entries);
      return answer(200, { entries: lists.get(headers.Authorization) });
    };
    phone.routes.refresh = () => ({ status: 200, text: async () => refreshAnswer({ policy: { ...FAKE_POLICY, sync: false } }) });
    await (await phone.projects.check(PROJECT)).remembered;
    const last = tokens.find((token) => token !== own && token !== second);
    assert.deepEqual(lists.get(last), [], stuck);
    if (stuck === 'offline') {
      phone.routes['paired-list'] = ({ method, body, headers }) => {
        if (method === 'PUT') lists.set(headers.Authorization, JSON.parse(body).entries);
        return answer(200, { entries: lists.get(headers.Authorization) });
      };
      await (await phone.projects.check(PROJECT)).remembered;
      assert.deepEqual(lists.get(second), [], 'and it is tried again');
    } else assert.deepEqual(lists.get(second), [wrong]);
  }
});

test('a disconnected phone is told so, whether or not this build’s contract names the code', async (t) => {
  const phone = await build(t);
  phone.routes.restore = () => answer(403, { code: 'restore_needs_code' });
  assert.equal((await bringBack(phone)).code, 'restore_needs_code');
});
