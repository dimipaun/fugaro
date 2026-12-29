// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Deleting an account, over the real identity store, paired projects and phone
// stores: only the network and the Keychain are fakes.

import assert from 'node:assert/strict';
import test from 'node:test';

import { ed25519 } from '@noble/curves/ed25519.js';

import { MemorySecureStore } from '../accounts/index.js';
import { PairedListStore } from '../continuity/index.js';
import { passwordProject } from '../identity/fake.js';
import { createPairedProjects } from '../pairing-screen/index.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { FAKE_POLICY, fakeFetch, refreshAnswer } from '../session/fake.js';
import { ProjectSessionStore } from '../session/refresh.js';
import { NOTICES, createAccounts } from './index.js';

const EMAIL = 'dana@example.test';
const OTHER = 'sam@example.test';
const WORD = 'synthetic-word';
const ID = 'password.uid-0';
const OTHER_ID = 'password.uid-1';
const TOO_OLD = 'CREDENTIAL_TOO_OLD_LOGIN_AGAIN';
const hostOf = (id) => `https://${id}.example.test`;

/** Two accounts, `one` and `two` paired by the first, and `three` by the second. */
async function build(t, { onSignInAgain, refresh } = {}) {
  const account = passwordProject(t, { [EMAIL]: { password: WORD, confirmed: true }, [OTHER]: { password: WORD, confirmed: true } });
  const { identities } = account;
  for (const email of [EMAIL, OTHER]) await identities.signInWithPassword({ email, password: WORD });
  const port = new MemorySecureStore();
  const deviceKey = new DeviceKeyStore({ port, ed25519 });
  const projectStore = new ProjectSessionStore(port);
  const list = new PairedListStore({ port });
  const entryOf = (id, identity) => ({ project_id: id, endpoint: hostOf(id), identity, consumer_key_fingerprint: 'synthetic-print', name: '' });
  await list.put(ID, [entryOf('one', ID), entryOf('two', ID)]);
  await list.put(OTHER_ID, [entryOf('three', OTHER_ID)]);
  for (const id of ['one', 'two', 'three']) {
    await deviceKey.create(id);
    await projectStore.put(id, `synthetic-token-${id}`);
    await projectStore.putDetails(id, { api_key: 'synthetic-api-key', database_url: 'https://db.example.test', role: 'operator', policy: FAKE_POLICY });
  }
  /** Every request in order, the identity project's own calls with the rest. */
  const steps = [];
  const down = new Set();
  const saved = { entries: [{ ...entryOf('one', ID), name: undefined }].map(({ name, ...entry }) => entry) };
  const projectFetch = fakeFetch({ refresh });
  const fetch = async (url, init) => {
    const { host, pathname } = new URL(url);
    const step = pathname === '/paired-list' ? `${init.method} list` : `${pathname.split('/').at(-1)} ${host.split('.')[0]}`;
    steps.push(step);
    if (down.has(step) || down.has('all')) throw new Error('offline');
    if (pathname !== '/paired-list') return projectFetch(url, init);
    if (init.method === 'GET' && down.has('damaged')) return { status: 503, text: async () => '{"error":{"code":"paired_list_unavailable","message":"x"}}' };
    if (init.method === 'PUT') saved.entries = JSON.parse(init.body).entries;
    return { status: 200, text: async () => JSON.stringify({ entries: saved.entries }) };
  };
  const identityFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    const method = new URL(url).pathname.split(/[:/]/).at(-1);
    if (method === 'delete') steps.push('delete account');
    if (down.has('all')) throw new Error('offline');
    const answer = await identityFetch(url, init);
    if (down.has(`${method} answer`)) throw new Error('offline');
    return answer;
  };
  const projects = createPairedProjects({ identities, list, projectStore, deviceKey, assertionFor: () => assert.fail('an assertion'), fetch });
  const asked = [];
  const accounts = createAccounts({
    identities,
    projects: projects.all,
    forgetProjects: projects.clear,
    endProject: projects.remove,
    saved: { read: projects.offered, erase: projects.deleteSaved, hold: projects.hold },
    fetch,
    onAdd() {},
    onSignInAgain: async (id) => {
      asked.push(id);
      return onSignInAgain?.({ account, id }) ?? null;
    },
  });
  await accounts.refresh();
  const presses = async () => {
    steps.length = 0;
    accounts.askDelete(ID);
    await accounts.confirm();
    return accounts.state().notice;
  };
  const held = async () => (await identities.list()).identities.map(({ id }) => id);
  return { account, accounts, asked, down, held, identities, list, port, presses, projects, saved, steps };
}

const signsIn = ({ account, id }) => {
  delete account.refuse.delete;
  return account.identities.signInWithPassword({ email: EMAIL, password: WORD, again: id }).then(({ identity }) => identity);
};

test('a deletion waits for its question, and then goes project, list, account, phone', async (t) => {
  const it = await build(t);
  it.steps.length = 0;
  it.accounts.askDelete(ID);
  it.accounts.cancel();
  await it.accounts.confirm();
  assert.deepEqual(it.steps, []);

  assert.equal(await it.presses(), NOTICES.DELETED);
  assert.deepEqual(it.steps, ['GET list', 'revoke-self one', 'revoke-self two', 'PUT list', 'delete account']);
  assert.deepEqual(it.saved.entries, []);
  assert.equal(EMAIL in it.account.people, false);
  assert.deepEqual(await it.held(), [OTHER_ID]);
  assert.deepEqual((await it.projects.all()).map((one) => one.project_id), ['three'], 'another account’s project stays');
  assert.equal(it.port.keys().some((key) => /one|two|uid-0/.test(key)), false, 'nothing of the account is left on the phone');
  assert.deepEqual(it.accounts.state().unconfirmed, []);
});

test('a project that does not confirm is named, and the deletion goes on', async (t) => {
  const it = await build(t);
  it.down.add('revoke-self two');
  assert.equal(await it.presses(), NOTICES.DELETED);
  assert.deepEqual(it.accounts.state().unconfirmed, ['two']);
});

test('an offline phone loses nothing', async (t) => {
  const it = await build(t);
  it.down.add('all');
  assert.equal(await it.presses(), NOTICES.DELETE_NOT_BEGUN);
  assert.deepEqual(it.steps, ['GET list']);
  assert.equal((await it.projects.all()).length, 3);
  assert.equal(EMAIL in it.account.people, true);
});

test('a list the service can no longer open does not keep the account', async (t) => {
  const it = await build(t);
  it.down.add('damaged');
  assert.equal(await it.presses(), NOTICES.DELETED);
  assert.deepEqual(it.saved.entries, []);
});

test('a list that stays keeps the account, and a second try finishes and still names the project', async (t) => {
  const it = await build(t);
  it.down.add('revoke-self two').add('PUT list');
  assert.equal(await it.presses(), NOTICES.DELETE_LIST_LEFT);
  assert.equal(it.steps.includes('delete account'), false, 'without its account nobody could delete the list');
  assert.deepEqual(await it.held(), [ID, OTHER_ID]);

  it.down.clear();
  assert.equal(await it.presses(), NOTICES.DELETED);
  assert.deepEqual(it.accounts.state().unconfirmed, ['two']);
});

test('an old sign-in asks for the password once, then goes on', async (t) => {
  const it = await build(t, { onSignInAgain: signsIn });
  it.account.refuse.delete = TOO_OLD;
  assert.equal(await it.presses(), NOTICES.DELETED);
  assert.deepEqual(it.asked, [ID]);
  assert.equal(EMAIL in it.account.people, false);
});

test('a password that is not given leaves the account, and says so', async (t) => {
  const it = await build(t);
  it.account.refuse.delete = TOO_OLD;
  assert.equal(await it.presses(), NOTICES.DELETE_SIGN_IN);
  assert.equal(EMAIL in it.account.people, true);
  assert.deepEqual(await it.held(), [ID, OTHER_ID]);
});

test('a lost answer is not called deleted, and the next try finds the account gone', async (t) => {
  const it = await build(t);
  it.down.add('delete answer');
  assert.equal(await it.presses(), NOTICES.DELETE_ACCOUNT_LEFT);
  assert.deepEqual(await it.held(), [ID, OTHER_ID]);
  it.down.clear();
  assert.equal(await it.presses(), NOTICES.DELETED);
  assert.deepEqual(await it.held(), [OTHER_ID]);
});

test('an account deleted elsewhere is cleared from the phone, and its projects are told', async (t) => {
  const it = await build(t);
  it.identities.idToken = async (id) => (id === ID ? { ok: false, code: 'sign-in-refused', field: 'response', reason: 'USER_NOT_FOUND' } : { ok: true, idToken: 'x' });
  assert.equal(await it.presses(), NOTICES.DELETED);
  assert.deepEqual(it.steps, ['revoke-self one', 'revoke-self two']);
  assert.deepEqual(it.asked, [], 'no password could sign it in');
  assert.deepEqual(await it.held(), [OTHER_ID]);
});

test('a phone that keeps its copy says that the account itself is deleted', async (t) => {
  const it = await build(t);
  it.identities.remove = async () => {
    throw new Error('locked');
  };
  assert.equal(await it.presses(), NOTICES.DELETE_KEPT_HERE);
  assert.equal(EMAIL in it.account.people, false);
});

test('a pairing under way stops the deletion before anything is gone', async (t) => {
  const it = await build(t);
  const { end } = await it.projects.begin('https://new.example.test');
  assert.equal(await it.presses(), NOTICES.DELETE_PAIRING);
  assert.equal(EMAIL in it.account.people, true);
  assert.equal((await it.projects.all()).length, 3);
  end();
});

test('a pairing or a restore that starts meanwhile waits until the account is gone', async (t) => {
  const it = await build(t);
  const order = [];
  const started = [];
  const { deleteAccount } = it.identities;
  it.identities.deleteAccount = async (id) => {
    started.push(
      it.projects.begin('https://new.example.test').then(({ end }) => { order.push('pairing'); end(); }),
      it.projects.restore('one').then(() => order.push('restore')),
    );
    await new Promise((resolve) => { setTimeout(resolve, 20); });
    order.push('account');
    return deleteAccount.call(it.identities, id);
  };
  assert.equal(await it.presses(), NOTICES.DELETED);
  await Promise.all(started);
  assert.equal(order[0], 'account');
  assert.equal(order.length, 3, 'and both go on after it');
});

test('a pairing under way stops the deletion of an account with no project too', async (t) => {
  const it = await build(t);
  for (const id of ['one', 'two']) await it.projects.remove(id);
  const { end } = await it.projects.begin('https://new.example.test');
  assert.equal(await it.presses(), NOTICES.DELETE_PAIRING);
  assert.equal(EMAIL in it.account.people, true);
  end();
  assert.equal(await it.presses(), NOTICES.DELETED);
});

test('a project’s late answer does not save the deleted list again', async (t) => {
  const { port, projects, saved } = await build(t, { refresh: { status: 200, body: refreshAnswer({ policy: { ...FAKE_POLICY, sync: true } }) } });
  await projects.all();
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  const { getItem } = port;
  port.getItem = async (key) => {
    if (key === 'fugaro.paired-lists') await gate;
    return getItem.call(port, key);
  };
  // The removal waits behind a read, and the project answers while it does.
  const reading = projects.all();
  const removing = projects.remove('one');
  const checking = projects.check('one');
  await new Promise((resolve) => { setTimeout(resolve, 20); });
  release();
  await reading;
  await removing;
  assert.equal(await projects.deleteSaved(ID), null);
  const checked = await checking;
  assert.equal(checked.ok, true, 'the project answered before it was removed');
  await checked.remembered;
  assert.deepEqual(saved.entries, []);
});
