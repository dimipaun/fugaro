// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The accounts screen's controller, over the real identity store and M3's real
// sessions (`src/session/fake.js`): only the network and the Keychain are fakes.

import assert from 'node:assert/strict';
import test from 'node:test';

import { MemorySecureStore, MemorySettingsStore } from '../accounts/index.js';
import { IdentitySessionStore } from '../accounts/secure-store.js';
import { IdentityStore } from '../identity/index.js';
import { fakeFetch, pairedSession } from '../session/fake.js';
import { ACCOUNT_STATES, NOTICES, accountTitles, createAccounts } from './index.js';

const GOOGLE = { provider: 'google.com', sub: 'g', email: 'dana@example.com' };
const MICROSOFT = { provider: 'microsoft.com', sub: 'm', email: 'dana@work.example' };
const RELAY = { provider: 'apple.com', sub: 'a', email: 'x@privaterelay.appleid.com' };
const idOf = ({ provider, sub }) => `${provider}.${sub}`;

/** The three accounts of the mock-up. `refusals` answers a renewal, by `sub`. */
async function build({ people = [GOOGLE, MICROSOFT, RELAY], refusals = {}, projects = () => [], ...rest } = {}) {
  const renewed = [];
  const secrets = new MemorySecureStore();
  const sessions = new IdentitySessionStore(secrets);
  const identities = new IdentityStore({
    settings: new MemorySettingsStore(),
    sessions,
    apiKey: 'synthetic-api-key',
    signIn: async ({ idToken }) => ({
      ok: true,
      session: {
        ...people.find((one) => one.sub === idToken),
        authTime: 1764000000,
        idToken: 'synthetic-id-token',
        refreshToken: `synthetic-refresh-${idToken}`,
        // Already spent, so every check goes through the renewal below.
        expiresIn: 1,
      },
    }),
    refresh: async ({ refreshToken }) => {
      const sub = refreshToken.slice('synthetic-refresh-'.length);
      renewed.push(sub);
      return refusals[sub] ?? { ok: true, tokens: { idToken: 'synthetic-id-token', refreshToken, expiresIn: 3600 } };
    },
  });
  for (const one of people) await identities.add({ provider: one.provider, idToken: one.sub });
  const accounts = createAccounts({ identities, projects, forgetProjects: async () => {}, endProject: () => assert.fail('ended'), saved: { read: () => assert.fail('read'), erase: () => assert.fail('erased'), hold: () => assert.fail('held') }, fetch: fakeFetch(), onAdd: () => {}, onSignInAgain: () => {}, ...rest });
  return { accounts, identities, sessions, renewed };
}

function paired(name, identity, fetch = fakeFetch()) {
  const endpoint = `https://${name}.invalid`;
  return { project_id: `id-${name}`, name, endpoint, identity: idOf(identity), session: pairedSession({ projectId: `id-${name}`, endpoint, fetch }) };
}

const LAPSED = { ok: false, code: 'sign-in-refused', field: 'response', reason: 'TOKEN_EXPIRED' };
const offline = async () => {
  throw new Error('offline');
};
const rowOf = (accounts, person) => accounts.state().rows.find((row) => row.id === idOf(person));

test('the rows carry the address, the provider, the project count and the state', async () => {
  const { accounts, renewed } = await build({
    refusals: { m: LAPSED },
    projects: async () => [paired('one', GOOGLE), paired('two', GOOGLE)],
  });
  await accounts.refresh();
  assert.deepEqual(
    accounts.state().rows.map(({ title, provider, projects, state }) => [title, provider, projects, state]),
    [
      ['dana@example.com', 'Google', 2, ACCOUNT_STATES.OK],
      ['dana@work.example', 'Microsoft', 0, ACCOUNT_STATES.SIGN_IN_AGAIN],
      ['Hidden Apple address', 'Apple', 0, ACCOUNT_STATES.CANNOT_PAIR],
    ],
  );
  assert.deepEqual(renewed, ['g', 'm'], 'an account that cannot pair is not renewed');
});

test('an offline phone, or a refusal that is not about the session, is not a lapse', async () => {
  const { accounts } = await build({
    people: [GOOGLE, MICROSOFT],
    refusals: {
      g: { ok: false, code: 'network', field: 'network' },
      m: { ...LAPSED, reason: 'QUOTA_EXCEEDED' },
    },
  });
  await accounts.refresh();
  assert.deepEqual(accounts.state().rows.map((row) => row.state), [ACCOUNT_STATES.OK, ACCOUNT_STATES.OK]);
});

test('an account whose stored session is gone has to sign in again', async () => {
  const { accounts, sessions } = await build({ people: [GOOGLE] });
  await sessions.delete(idOf(GOOGLE));
  await accounts.refresh();
  assert.equal(rowOf(accounts, GOOGLE).state, ACCOUNT_STATES.SIGN_IN_AGAIN);
});

test('accounts that cannot be read are said so, not shown as an empty list', async () => {
  const { accounts, identities } = await build();
  identities.list = async () => ({ ok: false, code: 'store-failed', field: 'records' });
  await accounts.refresh();
  assert.equal(accounts.state().status, 'unreadable');
});

test('remove waits for a confirmation, and touches no other account and no project', async () => {
  const project = paired('one', GOOGLE);
  const { accounts, identities } = await build({ projects: () => [project] });
  await accounts.refresh();

  accounts.askRemove(idOf(GOOGLE));
  assert.equal((await identities.list()).identities.length, 3);
  accounts.cancel();
  await accounts.confirm();
  assert.equal((await identities.list()).identities.length, 3, 'a cancelled question confirms nothing');

  accounts.askRemove(idOf(GOOGLE));
  await accounts.confirm();
  assert.deepEqual(accounts.state().rows.map((row) => row.title), ['dana@work.example', 'Hidden Apple address']);
  assert.equal(typeof (await project.session.idToken()), 'string', 'the project stays paired');
});

test('a removal the phone refused is said, and the row stays usable', async () => {
  const { accounts, identities } = await build();
  identities.remove = async () => ({ ok: false, code: 'store-failed', field: 'session' });
  await accounts.refresh();
  accounts.askRemove(idOf(GOOGLE));
  await accounts.confirm();
  assert.equal(accounts.state().notice, NOTICES.REMOVE_FAILED);
  assert.equal(rowOf(accounts, GOOGLE).busy, false);
});

test('sign out everywhere ends each project and removes each account', async () => {
  const projects = [paired('one', GOOGLE), paired('two', MICROSOFT)];
  const { accounts, identities } = await build({ projects: () => projects });
  await accounts.refresh();
  accounts.askSignOut();
  await accounts.confirm();
  for (const { session } of projects) await assert.rejects(() => session.idToken());
  assert.deepEqual((await identities.list()).identities, []);
  assert.equal(accounts.state().notice, NOTICES.SIGNED_OUT);
  assert.deepEqual(accounts.state().unconfirmed, []);
});

test('a project that could not be reached is named, and stays named after a second press', async () => {
  const projects = [paired('one', GOOGLE), paired('two', GOOGLE, offline)];
  const { accounts, identities } = await build({ projects: () => projects });
  await accounts.refresh();
  for (let press = 0; press < 2; press += 1) {
    accounts.askSignOut();
    await accounts.confirm();
    // The second press meets a session that is already over on the phone and
    // answers `ok`, although the project never heard of it.
    assert.deepEqual(accounts.state().unconfirmed, ['two']);
    assert.equal(accounts.state().notice, null, 'nothing claims a complete sign-out');
  }
  assert.deepEqual((await identities.list()).identities, []);
});

test('an account the phone kept is not reported as signed out', async () => {
  const { accounts, identities } = await build();
  const remove = identities.remove.bind(identities);
  identities.remove = async (id) => (id === idOf(GOOGLE) ? { ok: false, code: 'store-failed', field: 'session' } : remove(id));
  await accounts.refresh();
  accounts.askSignOut();
  await accounts.confirm();
  assert.equal(accounts.state().notice, NOTICES.SIGN_OUT_INCOMPLETE);
  assert.deepEqual(accounts.state().rows.map((row) => row.title), ['dana@example.com'], 'the others still went');
});

test('a sign-out that stopped part way names every project as unconfirmed', async () => {
  const projects = [paired('one', GOOGLE), paired('two', GOOGLE)];
  projects[0].session.on('signedOut', () => {
    throw new Error('a broken surface');
  });
  const { accounts } = await build({ projects: () => projects });
  await accounts.refresh();
  accounts.askSignOut();
  await accounts.confirm();
  assert.deepEqual(accounts.state().unconfirmed, ['one', 'two']);
  assert.equal(accounts.state().notice, NOTICES.SIGN_OUT_INCOMPLETE);
  assert.equal(accounts.state().signingOut, false);
});

test('a project list that cannot be read shows no count and signs nothing out', async () => {
  const { accounts, identities } = await build({ projects: async () => { throw new Error('locked'); } });
  await accounts.refresh();
  assert.equal(rowOf(accounts, GOOGLE).projects, null);
  accounts.askSignOut();
  await accounts.confirm();
  assert.equal(accounts.state().notice, NOTICES.PROJECTS_UNREADABLE);
  assert.equal((await identities.list()).identities.length, 3);
});

test('the sign-in is the caller’s: one at a time per account, then the list is read again', { timeout: 5_000 }, async () => {
  const asked = [];
  const refusals = { m: LAPSED };
  let finish;
  const { accounts } = await build({
    refusals,
    onSignInAgain: (id) => {
      asked.push(id);
      return new Promise((resolve) => {
        finish = resolve;
      });
    },
  });
  await accounts.refresh();
  const first = accounts.signInAgain(idOf(MICROSOFT));
  // Awaited only once the first is over: a second sheet would never settle.
  const second = accounts.signInAgain(idOf(MICROSOFT));
  assert.deepEqual(asked, [idOf(MICROSOFT)]);
  delete refusals.m;
  finish({ ok: true });
  await first;
  await second;
  assert.equal(rowOf(accounts, MICROSOFT).state, ACCOUNT_STATES.OK);
});

test('an older read of the accounts that ends last changes nothing', { timeout: 5_000 }, async () => {
  const { accounts, identities } = await build({ people: [GOOGLE] });
  const { idToken, list } = identities;
  const held = [];
  // Late in its first step, and then late in its second.
  for (const [method, late] of [['list', { ok: true, identities: [] }], ['idToken', LAPSED]]) {
    identities[method] = () => new Promise((resolve) => { held.push(() => resolve(late)); });
    const older = accounts.refresh();
    await new Promise((resolve) => { setImmediate(resolve); });
    Object.assign(identities, { idToken: idToken.bind(identities), list: list.bind(identities) });
    await accounts.refresh();
    held.pop()();
    await older;
    assert.equal(rowOf(accounts, GOOGLE)?.state, ACCOUNT_STATES.OK, method);
  }
});

test('nothing else starts while the phone signs out', { timeout: 5_000 }, async () => {
  let release;
  let opened = 0;
  const gate = new Promise((resolve) => { release = resolve; });
  const { accounts } = await build({ forgetProjects: () => gate, onAdd: () => { opened += 1; } });
  await accounts.refresh();
  accounts.askSignOut();
  const leaving = accounts.confirm();
  await accounts.add();
  accounts.askRemove(idOf(GOOGLE));
  accounts.askSignOut();
  assert.equal(opened, 0);
  assert.equal(accounts.state().confirming, null);
  release();
  await leaving;
  assert.equal(accounts.state().notice, NOTICES.SIGNED_OUT);
});

test('a sign-in that failed says so and can be tried again', async () => {
  const answers = [async () => ({ ok: false, code: 'network' }), async () => { throw new Error('sheet'); }, async () => undefined];
  const { accounts } = await build({ onAdd: () => answers.shift()() });
  await accounts.add();
  assert.equal(accounts.state().notice, NOTICES.SIGN_IN_FAILED);
  await accounts.add();
  assert.equal(accounts.state().notice, NOTICES.SIGN_IN_FAILED);
  await accounts.add();
  assert.equal(accounts.state().notice, null);
});

test('missing wiring is refused at construction', () => {
  assert.throws(() => createAccounts({}), TypeError);
});

test('a sign-out forgets the projects while the accounts are still there, and is not done if they stay', async () => {
  const seen = [];
  let fails = false;
  const projects = [paired('one', GOOGLE)];
  const { accounts, identities } = await build({
    projects: () => projects,
    forgetProjects: async () => {
      seen.push((await identities.list()).identities.length);
      if (fails) throw new Error('store-failed');
    },
  });
  fails = true;
  accounts.askSignOut();
  await accounts.confirm();
  assert.equal(accounts.state().notice, NOTICES.SIGN_OUT_INCOMPLETE);
  fails = false;
  accounts.askSignOut();
  await accounts.confirm();
  assert.equal(accounts.state().notice, NOTICES.SIGNED_OUT);
  assert.deepEqual(seen, [3, 3]);
});

test('signing out everywhere waits for an open sign-in, which could add an account after it', async () => {
  let finish;
  const { accounts, identities } = await build({ onAdd: () => new Promise((resolve) => { finish = resolve; }) });
  const adding = accounts.add();
  accounts.askSignOut();
  await accounts.confirm();
  assert.equal(accounts.state().notice, NOTICES.SIGN_IN_OPEN);
  assert.equal((await identities.list()).identities.length, 3);
  finish(null);
  await adding;
  accounts.askSignOut();
  await accounts.confirm();
  assert.equal(accounts.state().notice, NOTICES.SIGNED_OUT);
});

test('no two accounts are called the same', () => {
  const titled = (...people) => [...accountTitles(people.map((one) => ({ relay: false, email: null, ...one, id: idOf(one) }))).values()];
  const relay = { ...RELAY, relay: true };
  assert.deepEqual(titled(GOOGLE, relay), ['dana@example.com', 'Hidden Apple address']);
  assert.deepEqual(titled(relay, { ...relay, sub: 'b', email: 'y@privaterelay.appleid.com' }), ['Hidden Apple address (x)', 'Hidden Apple address (y)']);
  assert.deepEqual(titled(GOOGLE, { ...MICROSOFT, email: GOOGLE.email }), ['dana@example.com (Google)', 'dana@example.com (Microsoft)']);
  assert.deepEqual(titled({ ...MICROSOFT, email: null }, { ...MICROSOFT, sub: 'n', email: null }), ['No email address (m)', 'No email address (n)']);
});

test('going offline does not hide that an account has to sign in again', async () => {
  const refusals = { g: LAPSED };
  const { accounts } = await build({ refusals });
  await accounts.refresh();
  assert.equal(rowOf(accounts, GOOGLE).state, ACCOUNT_STATES.SIGN_IN_AGAIN);
  refusals.g = { ok: false, code: 'network', field: 'fetch' };
  await accounts.refresh();
  assert.equal(rowOf(accounts, GOOGLE).state, ACCOUNT_STATES.SIGN_IN_AGAIN);
});

test('a project that says the access has already ended is not one to ask an admin about', async () => {
  const fetch = fakeFetch({ revoke: { status: 403, body: JSON.stringify({ code: 'device_revoked' }) } });
  const { accounts } = await build({ projects: () => projects });
  const projects = [paired('one', GOOGLE, fetch)];
  await accounts.refresh();
  accounts.askSignOut();
  await accounts.confirm();
  assert.deepEqual(accounts.state().unconfirmed, []);
  assert.equal(accounts.state().notice, NOTICES.SIGNED_OUT);
});
