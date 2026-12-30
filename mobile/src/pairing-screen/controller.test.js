// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pairing controller over the real parser, pairing flow, identity store and
// password sign-in: only the network and the Keychain are fakes.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import test from 'node:test';

import { ed25519 } from '@noble/curves/ed25519.js';

import { MemorySecureStore } from '../accounts/index.js';
import { NOTICES, createAccounts } from '../accounts-screen/index.js';
import { PairedListStore } from '../continuity/index.js';
import { passwordProject } from '../identity/fake.js';
import { createAssertionFor } from '../identity/index.js';
import { encodeBase64url } from '../pairing/base64url.js';
import { pairProject } from '../pairing/index.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { refreshAnswer } from '../session/fake.js';
import { signOutEverywhere } from '../session/index.js';
import { ProjectSessionStore } from '../session/refresh.js';
import { ACTIONS, REMOVALS, STEPS, createPairedProjects, createPairing, isPageOpen, watchInviteLinks } from './index.js';

const EMAIL = 'dana@example.test';
const OTHER = 'lee@example.test';
const WORD = 'synthetic-word';
const ENDPOINT = 'https://mobile.example.test';
const CONSUMER_KEY = new Uint8Array(32).fill(3);
const nonceOf = (fill) => encodeBase64url(new Uint8Array(32).fill(fill));

function fieldsOf({ fill = 7, ...over } = {}) {
  return {
    endpoint: ENDPOINT,
    email: EMAIL,
    nonce: nonceOf(fill),
    consumer_key_fingerprint: createHash('sha256').update(CONSUMER_KEY).digest('base64url'),
    ...over,
  };
}
const linkOf = (over) => `https://join.fugaro.dev/#${encodeBase64url(Buffer.from(JSON.stringify({ v: 1, project_id: 'fugaro-example', ...fieldsOf(over) })))}`;
const qrOf = (over) => JSON.stringify({ v: 2, ...fieldsOf(over) });

const LOOKUP = { project_id: 'fugaro-example', role: 'operator', expires_at: '2026-12-05T09:00:00Z' };
const SESSION = {
  project_id: 'fugaro-example',
  endpoint: ENDPOINT,
  database_url: 'https://db.example.test',
  api_key: 'synthetic-api-key',
  role: 'operator',
  policy: { costly_modes: [], biometric_on_costly: false, compact_threshold_percent: 0, crash_reports: false },
  consumer_public_key: encodeBase64url(CONSUMER_KEY),
  refresh_token: 'synthetic-project-refresh',
  custom_token: 'synthetic-custom',
  expires_in: 3600,
};

const answer = (status, body) => ({ status, text: async () => JSON.stringify(body) });
const refusal = (code, more = {}) => answer(403, { code, message: 'm', ...more });

const PROJECT = 'fugaro-example';
/** Pair `linkOf(over)`, and say where that ended. */
async function pairs({ pairing }, over) {
  pairing.open(linkOf(over));
  await pairing.proceed();
  await pairing.accept();
  return pairing.state().refusal?.code ?? step(pairing);
}
const restart = (t, first) => build(t, { port: first.port, project: first.project });
/** No sign-out reads or erases an account's saved list. */
const SAVED = { read: () => assert.fail('read'), erase: () => assert.fail('erased'), hold: () => assert.fail('held') };

/** Press "Sign out everywhere", and answer what the screen then says. */
async function signsOut({ identities, projects, fetch }) {
  const accounts = createAccounts({ identities, projects: projects.all, forgetProjects: projects.clear, endProject: projects.remove, saved: SAVED, fetch, onAdd() {}, onSignInAgain() {} });
  accounts.askSignOut();
  await accounts.confirm();
  return accounts.state();
}
const INDEX = 'fugaro.paired-lists';
const LOCKED = async () => ({ ok: false, code: 'store-failed' });

async function build(t, { signedIn = [EMAIL], scanner, port = new MemorySecureStore(), project: shared } = {}) {
  const project = shared ?? passwordProject(t, { [EMAIL]: { password: WORD, confirmed: true }, [OTHER]: { password: WORD, confirmed: true } });
  const { identities } = project;
  if (shared === undefined) for (const email of signedIn) await identities.signInWithPassword({ email, password: WORD });
  const asked = [];
  /** What each route answers; a test replaces one. */
  const routes = {
    assertion: () => answer(200, { assertion: 'synthetic.assertion.jws' }),
    invite: () => answer(200, LOOKUP),
    pair: () => answer(200, SESSION),
    'revoke-self': () => answer(200, {}),
    refresh: () => ({ status: 200, text: async () => refreshAnswer() }),
    'accounts:signInWithCustomToken?key=synthetic-api-key': () => answer(200, { idToken: 'synthetic-device-token', expiresIn: '3600' }),
  };
  const fetch = async (url, init) => {
    const route = url.split('/').at(-1);
    asked.push({ route, url, body: JSON.parse(init.body) });
    return routes[route](init);
  };
  const deviceKey = new DeviceKeyStore({ port, ed25519 });
  const projectStore = new ProjectSessionStore(port);
  const list = new PairedListStore({ port });
  const assertionFor = createAssertionFor({ identities, fetch });
  const projects = createPairedProjects({ identities, list, projectStore, deviceKey, assertionFor, fetch });
  const ports = { identities, assertionFor, deviceKey, projectStore, ed25519, fetch };
  const pairing = createPairing({ ports, projects, scanner });
  const seen = [];
  pairing.subscribe(() => seen.push(pairing.state()));
  const signIn = async (email) => {
    const { visit } = pairing.state();
    visit.setEmail(email);
    visit.setPassword(WORD);
    await visit.submit();
  };
  return { ...project, project, pairing, projects, list, deviceKey, projectStore, port, routes, asked, seen, signIn, fetch, names: () => asked.map(({ route }) => route) };
}

const step = (pairing) => pairing.state().step;
const tick = () => new Promise((resolve) => setImmediate(resolve));
/** Hold the pair answer back until the returned function is called. */
function held(routes) {
  const answers = routes.pair;
  let release;
  const released = new Promise((resolve) => {
    release = resolve;
  });
  routes.pair = () => released.then(answers);
  return release;
}
/** Wait for `done`, and fail rather than hang when it never comes. */
async function until(done, what) {
  for (let i = 0; i < 1000; i += 1) {
    if (done()) return;
    await tick();
  }
  assert.fail(`${what} never came`);
}
const offline = () => {
  throw new Error('offline');
};

test('an opened link sends nothing, then asks, then pairs with a fresh assertion', async (t) => {
  const { pairing, projects, asked, names, seen, port } = await build(t);
  pairing.open(linkOf());
  assert.equal(step(pairing), STEPS.OFFER);
  assert.deepEqual(pairing.state().invite, { email: EMAIL, host: 'mobile.example.test', pairsAtOnce: false });
  await tick();
  assert.deepEqual(names(), [], 'nothing leaves the phone before a tap');

  await pairing.proceed();
  assert.equal(step(pairing), STEPS.ACCEPT);
  assert.deepEqual(pairing.state().found, { projectId: 'fugaro-example', role: 'operator', expiresAt: Date.parse(LOOKUP.expires_at) });
  assert.deepEqual(names(), ['assertion', 'invite']);

  await Promise.all([pairing.accept(), pairing.accept()]);
  assert.equal(step(pairing), STEPS.PAIRED);
  assert.deepEqual(pairing.state().paired, { projectId: 'fugaro-example', saved: true });
  assert.deepEqual(names(), ['assertion', 'invite', 'assertion', 'pair'], 'once, and with its own assertion');
  assert.equal(asked[2].body.challenge, nonceOf(7));

  const [held] = await projects.all();
  assert.equal(held.session.project_id, 'fugaro-example');
  // The nonce is in what was sent, and nowhere a screen, a log or a store reads.
  assert.equal(JSON.stringify(seen).includes(nonceOf(7)), false);
  const stored = await Promise.all(port.keys().map((key) => port.getItem(key)));
  assert.equal(stored.join().includes(nonceOf(7)), false);
  pairing.back();
  assert.equal(isPageOpen(pairing.state()), false);
});

test('another account is named, the invited one is added, and the invitation goes on', async (t) => {
  const { pairing, names, signIn } = await build(t, { signedIn: [OTHER] });
  pairing.open(linkOf());
  await pairing.proceed();
  assert.equal(step(pairing), STEPS.ACCOUNT);
  assert.deepEqual(pairing.state().held, [OTHER]);
  assert.deepEqual(names(), [], 'the project is told nothing of the other account');

  // Leaving the sign-in comes back to the same invitation.
  const left = pairing.addAccount();
  pairing.back();
  await left;
  assert.equal(step(pairing), STEPS.ACCOUNT);

  const added = pairing.addAccount();
  // The mail app sends the person back through the link: the sign-in stays.
  const { visit } = pairing.state();
  pairing.open(linkOf());
  assert.equal(pairing.state().visit, visit);
  await signIn(EMAIL);
  await added;
  assert.equal(step(pairing), STEPS.ACCEPT);
  assert.equal(pairing.state().visit, null);
});

test('offline keeps the invitation and can be tried again, at either request', async (t) => {
  const { pairing, routes } = await build(t);
  pairing.open(linkOf());
  for (const route of ['assertion', 'invite']) {
    const works = routes[route];
    routes[route] = offline;
    await (step(pairing) === STEPS.OFFER ? pairing.proceed() : pairing.act());
    assert.equal(pairing.state().refusal.code, 'network', route);
    assert.equal(pairing.state().refusal.action, ACTIONS.RETRY);
    routes[route] = works;
  }
  await pairing.act();
  assert.equal(step(pairing), STEPS.ACCEPT);
  const works = routes.pair;
  routes.pair = offline;
  await pairing.accept();
  assert.equal(pairing.state().refusal.code, 'network');
  routes.pair = works;
  await pairing.act();
  assert.equal(step(pairing), STEPS.PAIRED);
});

test('a second try after a lost answer does not accuse somebody else', async (t) => {
  for (const [first, code] of [[offline, 'invite_used_here'], [null, 'invite_used']]) {
    const { pairing, routes } = await build(t);
    pairing.open(linkOf());
    await pairing.proceed();
    if (first !== null) {
      routes.pair = first;
      await pairing.accept();
    }
    routes.pair = () => refusal('invite_used');
    await (first === null ? pairing.accept() : pairing.act());
    assert.equal(pairing.state().refusal.code, code);
    assert.equal(pairing.state().refusal.action, null);
  }
});

test('a lapsed sign-in is not offline: it opens the same account’s sign-in and goes on', async (t) => {
  const { pairing, routes, signIn } = await build(t);
  const works = routes.assertion;
  routes.assertion = () => answer(401, { error: { code: 'unverified_id_token' } });
  pairing.open(linkOf());
  await pairing.proceed();
  assert.equal(pairing.state().refusal.code, 'sign_in_again');
  assert.equal(pairing.state().refusal.action, ACTIONS.SIGN_IN_AGAIN);

  routes.assertion = works;
  const resumed = pairing.act();
  await until(() => pairing.state().visit !== null, 'the sign-in');
  assert.equal(pairing.state().visit.state().email, EMAIL);
  await signIn(EMAIL);
  await resumed;
  assert.equal(step(pairing), STEPS.ACCEPT);

  routes.pair = () => refusal('auth_too_old');
  await pairing.accept();
  assert.equal(pairing.state().refusal.action, ACTIONS.SIGN_IN_AGAIN);
});

test('a final refusal shows its screen and drops the invitation', async (t) => {
  const { pairing, routes, names } = await build(t);
  for (const code of ['invite_expired', 'invite_void', 'strict_needs_admin']) {
    routes.invite = () => refusal(code);
    pairing.open(linkOf());
    await pairing.proceed();
    assert.equal(pairing.state().refusal.code, code);
    assert.equal(pairing.state().refusal.action, null);
    const sent = names().length;
    await pairing.act();
    assert.equal(names().length, sent);
  }
  routes.invite = () => refusal('provider_not_accepted', { accepted_providers: ['google.com'] });
  pairing.open(linkOf());
  await pairing.proceed();
  assert.match(pairing.state().refusal.body, /Google/);

  pairing.open('https://join.fugaro.dev/#cut');
  assert.equal(pairing.state().refusal.code, 'bad_link');
});

test('a cancel or another link drops the invitation, whatever answers late', async (t) => {
  const { pairing, routes, asked } = await build(t);
  let release;
  routes.invite = () => new Promise((resolve) => {
    release = () => resolve(answer(200, LOOKUP));
  });
  const wait = async (asking) => {
    await until(() => release !== undefined, 'the lookup');
    return asking;
  };
  pairing.open(linkOf());
  let asking = pairing.proceed();
  await wait();
  pairing.back();
  release();
  await asking;
  assert.equal(step(pairing), STEPS.HOME);

  release = undefined;
  pairing.open(linkOf());
  asking = pairing.proceed();
  await wait();
  pairing.open(linkOf({ fill: 8, email: OTHER }));
  release();
  await asking;
  assert.equal(step(pairing), STEPS.OFFER);
  assert.equal(pairing.state().invite.email, OTHER);
  assert.equal(asked.some(({ body }) => JSON.stringify(body).includes(nonceOf(8))), false);
});

test('a link that comes while another is pairing waits for it', async (t) => {
  const { pairing, projects, routes } = await build(t);
  pairing.open(linkOf());
  await pairing.proceed();
  const pairAnswer = held(routes);
  const pairs = pairing.accept();
  await until(() => pairing.state().sent, 'the pair request');
  pairing.back();
  assert.equal(step(pairing), STEPS.PAIRING, 'a request that may have paired the phone is waited for');
  assert.equal(pairing.state().sent, true);
  pairing.open(linkOf({ fill: 8 }));
  pairAnswer();
  await pairs;
  assert.equal(step(pairing), STEPS.OFFER);
  assert.equal(pairing.state().notice, 'fugaro-example is paired.');
  assert.equal((await projects.all()).length, 1);
});

test('a code is scanned only after a tap, and pairs with the pairing call alone', async (t) => {
  let asks = 0;
  const scanner = { allowed: false, ask: async () => { asks += 1; return scanner.allowed; }, openSettings() {} };
  const { pairing, names } = await build(t, { scanner });
  assert.equal(asks, 0);
  await pairing.scan();
  assert.equal(step(pairing), STEPS.CAMERA_OFF);
  pairing.back();
  assert.equal(step(pairing), STEPS.HOME);

  scanner.allowed = true;
  await pairing.scan();
  assert.equal(step(pairing), STEPS.SCAN);
  pairing.scanned(qrOf());
  pairing.scanned(qrOf({ email: OTHER }));
  assert.equal(pairing.state().invite.email, EMAIL, 'the camera reads on; the first code is kept');
  await pairing.proceed();
  assert.equal(step(pairing), STEPS.PAIRED);
  assert.deepEqual(names(), ['assertion', 'pair']);

  await pairing.scan();
  pairing.scanned('https://example.test/');
  assert.equal(pairing.state().refusal.title, 'Not a pairing code');
  assert.equal(JSON.stringify(pairing.state()).includes('example.test/'), false, 'what the code holds is not shown');

  pairing.cameraFailed();
  assert.equal(step(pairing), STEPS.REFUSED, 'a camera already left changes nothing');
  await pairing.scan();
  pairing.cameraFailed();
  assert.equal(step(pairing), STEPS.CAMERA_FAILED);
  await pairing.scan();
  assert.equal(step(pairing), STEPS.SCAN);
  assert.equal((await build(t)).pairing.canScan, false);
});

test('after a restart the project is known, can be signed out, and can be paired again', async (t) => {
  const first = await build(t);
  first.pairing.open(linkOf());
  await first.pairing.proceed();
  await first.pairing.accept();

  const restarted = await build(t, { port: first.port, project: first.project });
  const [held] = await restarted.projects.all();
  assert.equal(held.project_id, 'fugaro-example');
  assert.equal((await first.identities.list()).identities[0].id, held.identity);
  assert.equal((await signOutEverywhere({ projects: [held], fetch: restarted.fetch })).ok, true);
  assert.deepEqual(restarted.names(), ['revoke-self']);

  restarted.pairing.open(linkOf({ fill: 8 }));
  await restarted.pairing.proceed();
  await restarted.pairing.accept();
  assert.equal(step(restarted.pairing), STEPS.PAIRED);
  assert.equal((await restarted.list.read(held.identity)).entries.length, 1);

  // Another host may not take the project over.
  restarted.pairing.open(linkOf({ fill: 9, endpoint: 'https://elsewhere.example.test' }));
  await restarted.pairing.proceed();
  await restarted.pairing.accept();
  assert.equal(restarted.pairing.state().refusal.code, 'held_elsewhere');
});

test('a list that cannot be read is an error to a sign-out, and a pairing it could not keep says so', async (t) => {
  const { pairing, projects, list, identities } = await build(t);
  list.put = async () => ({ ok: false, code: 'store-failed' });
  pairing.open(linkOf());
  await pairing.proceed();
  await pairing.accept();
  assert.deepEqual(pairing.state().paired, { projectId: 'fugaro-example', saved: false });
  list.read = async () => ({ ok: false, code: 'store-failed' });
  await assert.rejects(projects.all(), /store-failed/);
  identities.list = async () => ({ ok: false, code: 'unreadable-records' });
  await assert.rejects(projects.all(), /unreadable-records/);
});

test('links are taken at a cold start and while running, and no other link is', () => {
  let listener;
  let cleared = 0;
  const taken = [];
  const linking = {
    getLinkingURL: () => linkOf(),
    clearInitialURL: () => { cleared += 1; },
    addListener: (name, given) => {
      assert.equal(name, 'onURLReceived');
      listener = given;
      return { remove: () => { listener = null; } };
    },
  };
  const stop = watchInviteLinks({ linking, onLink: (url) => taken.push(url) });
  assert.deepEqual(taken, [linkOf()]);
  for (const url of ['fugaro://', 'fugaro://dataUrl=key#text', 'https://join.fugaro.dev.example.test/#x', null]) listener({ url });
  assert.equal(taken.length, 1);
  assert.equal(cleared, 1, 'a share’s link is left for its own reader');
  listener({ url: linkOf() });
  assert.equal(taken.length, 2, 'the same link opened again is told again');
  stop();
  assert.equal(listener, null);
});

test('leaving while the assertion is still coming sends the project nothing', async (t) => {
  const ways = {
    cancel: (pairing) => pairing.back(),
    unmount: (pairing) => pairing.leave(),
    'another link': (pairing) => pairing.open(linkOf({ fill: 8 })),
  };
  for (const [route, begin] of [['invite', linkOf], ['pair', qrOf]]) {
    for (const [name, leave] of Object.entries(ways)) {
      const scanner = { ask: async () => true, openSettings() {} };
      const { pairing, routes, names } = await build(t, { scanner });
      let release;
      let signal;
      routes.assertion = (init) => new Promise((resolve) => {
        signal = init.signal;
        release = () => resolve(answer(200, { assertion: 'synthetic.assertion.jws' }));
      });
      if (route === 'pair') {
        await pairing.scan();
        pairing.scanned(begin());
      } else pairing.open(begin());
      const asking = pairing.proceed();
      await until(() => release !== undefined, 'the assertion request');
      leave(pairing);
      assert.equal(signal.aborted, true, `${route}, ${name}`);
      release();
      await asking;
      assert.deepEqual(names(), ['assertion'], `${route}, ${name}`);
      assert.equal(step(pairing), name === 'another link' ? STEPS.OFFER : STEPS.HOME);
    }
  }
});

test('a failed pairing is told of when another invitation took its place', async (t) => {
  const { pairing, routes } = await build(t);
  routes.pair = () => refusal('invite_void');
  pairing.open(linkOf());
  await pairing.proceed();
  const pairAnswer = held(routes);
  const pairs = pairing.accept();
  await until(() => pairing.state().sent, 'the pair request');
  pairing.open(linkOf({ fill: 8 }));
  pairAnswer();
  await pairs;
  assert.equal(pairing.state().notice, 'The invitation before this one wasn’t paired: Invitation no longer works.');
});

test('a sign-in again that cannot start says why, and does not open one after a cancel', async (t) => {
  const { pairing, routes, identities } = await build(t);
  routes.invite = () => refusal('auth_too_old');
  pairing.open(linkOf());
  await pairing.proceed();
  const works = identities.list.bind(identities);
  identities.list = async () => ({ ok: false, code: 'store-failed' });
  await pairing.act();
  assert.equal(pairing.state().refusal.code, 'identity_unavailable');
  identities.list = works;
  await pairing.act();
  const acting = pairing.act();
  pairing.back();
  await acting;
  assert.equal(pairing.state().visit, null);

  pairing.open(linkOf());
  await pairing.proceed();
  await identities.remove((await works()).identities[0].id);
  await pairing.act();
  assert.equal(step(pairing), STEPS.ACCOUNT);
});

test('signing out everywhere releases every project, and so does removing one', async (t) => {
  const elsewhere = { fill: 9, endpoint: 'https://elsewhere.example.test' };
  for (const restart of [false, true]) {
    const first = await build(t);
    assert.equal(await pairs(first), STEPS.PAIRED);
    const now = restart ? await build(t, { port: first.port, project: first.project }) : first;
    assert.equal(await pairs(now, elsewhere), 'held_elsewhere');
    const accounts = createAccounts({ identities: now.identities, projects: now.projects.all, forgetProjects: now.projects.clear, endProject: now.projects.remove, saved: SAVED, fetch: now.fetch, onAdd() {}, onSignInAgain() {} });
    accounts.askSignOut();
    await accounts.confirm();
    assert.deepEqual(accounts.state().unconfirmed, []);
    assert.deepEqual(now.port.keys(), [], 'no list, token or key is left');
    await now.identities.signInWithPassword({ email: EMAIL, password: WORD });
    assert.equal(await pairs(now, elsewhere), STEPS.PAIRED);

    await now.projects.remove('fugaro-example');
    assert.deepEqual(await now.projects.all(), []);
    assert.equal(await pairs(now), STEPS.PAIRED);
  }
});

test('a phone whose lists cannot be read pairs nothing, and can try again', async (t) => {
  const { pairing, list, names } = await build(t);
  pairing.open(linkOf());
  await pairing.proceed();
  const works = list.read.bind(list);
  list.read = async () => ({ ok: false, code: 'store-failed' });
  await pairing.accept();
  assert.equal(pairing.state().refusal.code, 'held_unreadable');
  assert.equal(pairing.state().refusal.action, ACTIONS.RETRY);
  assert.equal(names().includes('pair'), false);
  list.read = works;
  await pairing.act();
  assert.equal(step(pairing), STEPS.PAIRED);
});

test('pairing again names the device it replaces, and one project is listed once', async (t) => {
  const first = await build(t, { signedIn: [EMAIL, OTHER] });
  const pairs = async (over) => {
    first.pairing.open(linkOf(over));
    await first.pairing.proceed();
    await first.pairing.accept();
    assert.equal(step(first.pairing), STEPS.PAIRED);
    return first.asked.filter(({ route }) => route === 'pair').at(-1).body.prior_device_id_token;
  };
  assert.equal(await pairs(), undefined);
  assert.equal(await pairs({ fill: 8, email: OTHER }), 'synthetic-device-token');
  const restarted = await build(t, { port: first.port, project: first.project });
  const held = await restarted.projects.all();
  const other = (await first.identities.list()).identities.find(({ email }) => email === OTHER);
  assert.deepEqual(held.map(({ identity }) => identity), [other.id]);
  const lists = await Promise.all((await first.identities.list()).identities.map(({ id }) => first.list.read(id)));
  assert.deepEqual(lists.map(({ entries }) => entries.length).sort(), [0, 1], 'the account it was paired with before lets it go');
});

test('an address is shown without the marks that turn text round', async (t) => {
  const { pairing, identities } = await build(t);
  identities.list = async () => ({ ok: true, identities: [{ id: 'x', email: `a\u202e\u2066b\u200f${'c'.repeat(300)}`, relay: false, usableForPairing: true }] });
  pairing.open(linkOf());
  await pairing.proceed();
  assert.deepEqual(pairing.state().held, [`ab${'c'.repeat(252)}`]);
  // Marks that draw nothing, which would let two addresses look the same.
  identities.list = async () => ({ ok: true, identities: [{ id: 'x', email: 'a\u00ad\u034f\u115f\u1160\u17b4\u17b5\u180b\u180e\u2800\u3164\ufe0f\uffa0\u{e0061}b', relay: false, usableForPairing: true }] });
  pairing.back();
  pairing.open(linkOf());
  await pairing.proceed();
  assert.deepEqual(pairing.state().held, ['ab']);
});

test('a restart opens the session again from the phone, with no sign-in and one rotation', async (t) => {
  const first = await build(t);
  await pairs(first);
  const now = await restart(t, first);
  const [[held], [again]] = await Promise.all([now.projects.all(), now.projects.all()]);
  assert.equal(held.session, again.session, 'one session, or the second rotation would end the first');
  assert.equal(held.session.role, 'operator');
  now.routes.refresh = () => ({ status: 200, text: async () => refreshAnswer({ role: 'admin' }) });
  assert.equal((await now.projects.check(PROJECT)).role, 'admin');
  assert.deepEqual(now.names(), ['refresh', 'accounts:signInWithCustomToken?key=synthetic-api-key']);
  const [later] = await (await restart(t, now)).projects.all();
  assert.equal(later.session.role, 'admin', 'the next start shows what the project last said');
});

test('a project whose account was removed is still told by a sign-out after a restart', async (t) => {
  const first = await build(t);
  await pairs(first);
  await first.identities.remove((await first.identities.list()).identities[0].id);
  const now = await restart(t, first);
  assert.deepEqual((await now.projects.all()).map((one) => one.project_id), [PROJECT]);
  assert.equal((await signsOut(now)).notice, NOTICES.SIGNED_OUT);
  assert.deepEqual(now.names(), ['revoke-self']);
  assert.deepEqual(now.port.keys(), []);
});

test('a delete the phone refused leaves the project to the next sign-out', async (t) => {
  for (const store of ['projectStore', 'deviceKey']) {
    const now = await build(t);
    // Never listed, and the index damaged, so the open session is all that names it.
    await now.port.setItem(INDEX, 'damaged');
    now.list.put = LOCKED;
    assert.equal(await pairs(now), STEPS.PAIRED);
    const works = now[store].delete.bind(now[store]);
    now[store].delete = LOCKED;
    for (let press = 0; press < 2; press += 1) assert.equal((await signsOut(now)).notice, NOTICES.SIGN_OUT_INCOMPLETE, store);
    now[store].delete = works;
    await signsOut(now);
    assert.deepEqual(now.port.keys(), [], store);
  }
});

test('a project that did not confirm is named after a restart too, until it is removed', async (t) => {
  const first = await build(t);
  await pairs(first);
  first.routes['revoke-self'] = offline;
  assert.deepEqual((await signsOut(first)).unconfirmed, [PROJECT]);
  const now = await restart(t, first);
  const again = await signsOut(now);
  assert.deepEqual(again.unconfirmed, [PROJECT]);
  assert.equal(again.notice, null);
  assert.equal(await now.projects.remove(PROJECT), REMOVALS.NO_ACCESS);
  assert.equal((await signsOut(now)).notice, NOTICES.SIGNED_OUT);
  assert.deepEqual(now.port.keys(), []);
});

test('a damaged list names its projects, and blocks neither a sign-out nor a pairing', async (t) => {
  const LIST = /^fugaro\.paired-list\./;
  const damage = async ({ port }, which = LIST) => {
    for (const key of port.keys().filter((one) => which.test(one))) await port.setItem(key, 'damaged');
  };
  const listed = await build(t);
  await pairs(listed);
  await damage(listed);
  const now = await restart(t, listed);
  assert.equal((await now.projects.all())[0].code, 'unreadable');
  assert.equal(await pairs(now, { fill: 8 }), 'held_damaged');
  assert.equal(await now.projects.remove(PROJECT), REMOVALS.UNCONFIRMED);
  assert.equal(await pairs(now, { fill: 9 }), STEPS.PAIRED);

  await damage(now);
  const signed = await signsOut(await restart(t, now));
  assert.deepEqual(signed.unconfirmed, [PROJECT], 'where it was paired is lost, so it was not told');
  assert.notEqual(signed.notice, NOTICES.SIGNED_OUT);

  // With the index gone as well, nothing names the project: that is said, not passed over.
  const lost = await build(t);
  await pairs(lost);
  await damage(lost, /^fugaro\.paired-list/);
  const unnamed = await signsOut(await restart(t, lost));
  assert.equal(unnamed.unconfirmed.length, 1);
  assert.equal(unnamed.notice, null);
  assert.equal(lost.port.keys().some((key) => key.startsWith('fugaro.paired-list')), false);
});

test('a phone that is locked signs nothing out', async (t) => {
  const now = await build(t);
  await pairs(now);
  now.list.read = LOCKED;
  assert.equal((await signsOut(now)).notice, NOTICES.PROJECTS_UNREADABLE);
  assert.equal(now.names().includes('revoke-self'), false);
});

test('a pairing that finishes after a sign-out is ended, and not kept', async (t) => {
  for (const told of [true, false]) {
    const now = await build(t);
    now.pairing.open(linkOf());
    await now.pairing.proceed();
    const pairAnswer = held(now.routes);
    const accepting = now.pairing.accept();
    await until(() => now.pairing.state().sent, 'the pair request');
    assert.equal((await signsOut(now)).notice, NOTICES.SIGNED_OUT);
    if (!told) now.routes['revoke-self'] = offline;
    pairAnswer();
    await accepting;
    assert.equal(now.pairing.state().refusal.code, 'signed_out_meanwhile');
    assert.equal(now.names().at(-1), 'revoke-self');
    assert.deepEqual((await now.projects.all()).map((one) => one.project_id), told ? [] : [PROJECT]);
    assert.equal(now.port.keys().some((key) => /session|key/.test(key)), false, 'no credential is left');
  }
});

test('a pairing kept while a sign-out runs is signed out with the rest', async (t) => {
  for (const before of [true, false]) {
    const now = await build(t);
    now.pairing.open(linkOf());
    await now.pairing.proceed();
    const { clear } = now.projects;
    const pairsIf = async (due) => due && step(now.pairing) === STEPS.ACCEPT && now.pairing.accept();
    const projects = { ...now.projects, clear: async (...asked) => {
      await pairsIf(before);
      await clear(...asked);
      await pairsIf(!before);
    } };
    assert.equal((await signsOut({ ...now, projects })).notice, NOTICES.SIGNED_OUT);
    assert.ok(now.names().includes('pair'));
    assert.equal(now.names().at(-1), 'revoke-self');
    assert.deepEqual(now.port.keys(), []);
  }
});

test('a link opened while the old device’s token is fetched pairs nothing by itself', async (t) => {
  const first = await build(t);
  await pairs(first);
  const now = await restart(t, first);
  await now.projects.all();
  let release;
  now.routes.refresh = () => new Promise((resolve) => {
    release = () => resolve({ status: 200, text: async () => refreshAnswer() });
  });
  now.pairing.open(linkOf({ fill: 8 }));
  await now.pairing.proceed();
  const accepting = now.pairing.accept();
  await until(() => release !== undefined, 'the refresh');
  now.pairing.open(linkOf({ fill: 9 }));
  release();
  await accepting;
  assert.equal(now.names().includes('pair'), false);
  assert.equal(step(now.pairing), STEPS.OFFER);
});

const ENTRY = (id, over = {}) => ({ project_id: id, endpoint: `https://${id}.example.test`, identity: 'password.uid-0', consumer_key_fingerprint: fieldsOf().consumer_key_fingerprint, name: '', ...over });

test('a phone that can list no more projects says so before the invitation is used', async (t) => {
  const now = await build(t);
  const entries = [];
  while (await now.list.hasRoom('password.uid-0', [...entries, ENTRY(`fugaro-project-${entries.length}`)])) entries.push(ENTRY(`fugaro-project-${entries.length}`));
  assert.ok(entries.length >= 8, `${entries.length} fit`);
  assert.equal((await now.list.put('password.uid-0', entries)).ok, true);
  assert.equal(await pairs(now), 'list_full');
  assert.equal(now.names().includes('pair'), false);
  await now.projects.remove(entries[0].project_id);
  assert.equal(await pairs(now, { fill: 8 }), STEPS.PAIRED);
});

test('a project whose list could not be written is still found by a sign-out after a restart', async (t) => {
  const first = await build(t);
  // Past the room check, as another account's pairing could be.
  first.list.hasRoom = async () => true;
  await first.list.put('password.uid-0', Array.from({ length: 40 }, (unused, i) => ENTRY(`fugaro-project-${i}`)));
  await pairs(first);
  assert.ok((await (await restart(t, first)).projects.all()).some((one) => one.project_id === PROJECT));
});

test('an app that stopped before the project was listed still finds its key', async (t) => {
  const first = await build(t);
  const { identities, deviceKey, projectStore, fetch, projects } = first;
  const answer = await pairProject({ text: linkOf(), identities, assertionFor: createAssertionFor({ identities, fetch }), deviceKey, projectStore, ed25519, fetch, onSaving: projects.name });
  assert.equal(answer.ok, true);
  const now = await restart(t, first);
  const signed = await signsOut(now);
  assert.deepEqual(signed.unconfirmed, [PROJECT]);
  assert.notEqual(signed.notice, NOTICES.SIGNED_OUT);
  assert.equal(now.port.keys().some((key) => key.endsWith(PROJECT)), false, 'its key and token are gone');
});

test('nothing is saved for a project that could not be named', async (t) => {
  const now = await build(t);
  now.list.name = LOCKED;
  assert.equal(await pairs(now), 'store_failed');
  assert.deepEqual(now.port.keys(), []);
});

test('a store that lost names is said to a sign-out, and one that kept them is not', async (t) => {
  const lost = async (which) => {
    const first = await build(t);
    await pairs(first);
    for (const key of first.port.keys().filter((one) => which.test(one))) await first.port.setItem(key, 'damaged');
    return (await (await restart(t, first)).projects.all()).map((one) => one.project_id);
  };
  assert.deepEqual(await lost(/^fugaro\.paired-lists$/), [PROJECT, null], 'the index may have named more');
  assert.deepEqual(await lost(/^fugaro\.paired-list\./), [PROJECT], 'the index names all it held');
  const first = await build(t);
  await pairs(first);
  await first.port.deleteItem(INDEX);
  await first.port.setItem('fugaro.paired-list.password.uid-0', 'damaged');
  assert.deepEqual((await (await restart(t, first)).projects.all()).map((one) => one.project_id), [null]);
});

test('a project that cannot be opened loses its key at a sign-out too', async (t) => {
  const first = await build(t);
  await pairs(first);
  await first.port.deleteItem(`fugaro.project-details.${PROJECT}`);
  const now = await restart(t, first);
  assert.equal((await signsOut(now)).notice, NOTICES.SIGNED_OUT, 'its token still told the project');
  assert.deepEqual(now.port.keys(), []);
});

test('what a removal says is what the project said', async (t) => {
  const cases = [
    [() => answer(200, {}), REMOVALS.ENDED],
    [() => refusal('device_revoked'), REMOVALS.ENDED],
    [offline, REMOVALS.UNCONFIRMED],
  ];
  for (const [revoke, ending] of cases) {
    const now = await build(t);
    await pairs(now);
    now.routes['revoke-self'] = revoke;
    assert.equal(await now.projects.remove(PROJECT), ending);
    assert.deepEqual(now.port.keys(), []);
  }
  // Its access ended while the app ran, and after a restart nothing is left to end.
  const first = await build(t);
  await pairs(first);
  first.routes.refresh = () => refusal('device_revoked');
  assert.equal((await first.projects.check(PROJECT)).code, 'device_revoked');
  assert.equal(await (await restart(t, first)).projects.remove(PROJECT), REMOVALS.NO_ACCESS);
});

test('a project is not removed while it is being paired again, nor paired while it is removed', async (t) => {
  const now = await build(t);
  await pairs(now);
  now.pairing.open(linkOf({ fill: 8 }));
  await now.pairing.proceed();
  const pairAnswer = held(now.routes);
  const accepting = now.pairing.accept();
  await until(() => now.pairing.state().sent, 'the pair request');
  assert.equal(await now.projects.remove(PROJECT), REMOVALS.PAIRING);
  pairAnswer();
  await accepting;
  const paired = await now.projectStore.get(PROJECT);
  assert.equal(paired.token, SESSION.refresh_token);
  assert.equal((await now.deviceKey.publicKey(PROJECT)).ok, true);
  assert.deepEqual((await now.projects.all()).map((one) => one.project_id), [PROJECT]);

  let release;
  now.routes['revoke-self'] = () => new Promise((resolve) => {
    release = () => resolve(answer(200, {}));
  });
  const removing = now.projects.remove(PROJECT);
  await until(() => release !== undefined, 'the revoke');
  const again = pairs(now, { fill: 9 });
  for (let i = 0; i < 20; i += 1) await tick();
  const sent = now.names().filter((name) => name === 'pair').length;
  assert.equal(sent, 2, 'the new pairing waits');
  release();
  assert.equal(await removing, REMOVALS.ENDED);
  assert.equal(await again, STEPS.PAIRED);
  assert.equal((await now.projectStore.get(PROJECT)).ok, true);
  assert.equal((await now.deviceKey.publicKey(PROJECT)).ok, true);
});

test('a cancelled pairing holds up no removal while the old device’s token is still coming', async (t) => {
  const first = await build(t);
  await pairs(first);
  const now = await restart(t, first);
  await now.projects.all();
  let release;
  now.routes.refresh = () => new Promise((resolve) => {
    release = () => resolve({ status: 200, text: async () => refreshAnswer() });
  });
  now.pairing.open(linkOf({ fill: 8 }));
  await now.pairing.proceed();
  const accepting = now.pairing.accept();
  await until(() => release !== undefined, 'the refresh');
  assert.equal(await now.projects.remove(PROJECT), REMOVALS.PAIRING, 'not cancelled yet');
  now.pairing.back();
  assert.equal(await now.projects.remove(PROJECT), REMOVALS.ENDED);
  release();
  await accepting;
  assert.equal(now.names().includes('pair'), false);
  assert.deepEqual(now.port.keys(), [], 'the late token is not saved');
});

test('a pairing cancelled while an account is being deleted is not under way afterwards', async (t) => {
  const now = await build(t);
  await pairs(now);
  const release = now.projects.hold();
  now.pairing.open(linkOf({ fill: 8 }));
  await now.pairing.proceed();
  let ending;
  now.routes.refresh = () => new Promise((resolve) => {
    ending = () => resolve({ status: 200, text: async () => refreshAnswer() });
  });
  const accepting = now.pairing.accept();
  now.pairing.back();
  release();
  for (let i = 0; i < 20; i += 1) await tick();
  assert.equal(await now.projects.remove(PROJECT), REMOVALS.ENDED);
  ending?.();
  await accepting;
});

test('a check and a pairing of one project never rotate its token at once', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
  const now = await build(t);
  await pairs(now);
  assert.equal((await now.projects.check(PROJECT)).ok, true);
  // It holds a token, and is due to be asked again.
  t.mock.timers.tick(61_000);
  let release;
  now.routes.refresh = () => new Promise((resolve) => {
    release = () => resolve({ status: 200, text: async () => refreshAnswer() });
  });
  // A check that is under way ends before the pairing sends anything ...
  const checking = now.projects.check(PROJECT);
  await until(() => release !== undefined, 'the refresh');
  now.pairing.open(linkOf({ fill: 8 }));
  await now.pairing.proceed();
  const pairAnswer = held(now.routes);
  const accepting = now.pairing.accept();
  for (let i = 0; i < 20; i += 1) await tick();
  const sent = (name) => now.asked.filter(({ route }) => route === name);
  assert.equal(sent('pair').length, 1);
  release();
  assert.equal((await checking).ok, true);
  await until(() => now.pairing.state().sent, 'the pair request');
  // ... and one that comes later asks with the new session.
  t.mock.timers.tick(61_000);
  const later = now.projects.check(PROJECT);
  for (let i = 0; i < 20; i += 1) await tick();
  assert.equal(sent('refresh').length, 2);
  now.routes.refresh = () => ({ status: 200, text: async () => refreshAnswer() });
  pairAnswer();
  await accepting;
  assert.equal((await later).ok, true);
  assert.equal(sent('refresh').at(-1).body.refresh_token, SESSION.refresh_token);
});

test('a project’s database is read with its session’s token, and a fresh one only when asked', async (t) => {
  const now = await build(t);
  await pairs(now);
  const refreshes = () => now.names().filter((name) => name === 'refresh').length;
  assert.equal((await now.projects.access(PROJECT)).ok, true);
  const before = refreshes();
  const access = { ok: true, databaseUrl: SESSION.database_url, idToken: 'synthetic-device-token' };
  assert.deepEqual(await now.projects.access(PROJECT), access);
  assert.equal(refreshes(), before);
  assert.deepEqual(await now.projects.access(PROJECT, { fresh: true }), access);
  assert.equal(refreshes(), before + 1);
  // After a restart too, with no list read first.
  const later = await restart(t, now);
  assert.deepEqual(await later.projects.access(PROJECT), access);

  now.routes.refresh = () => answer(403, { code: 'mobile_disabled' });
  assert.deepEqual(await now.projects.access(PROJECT, { fresh: true }), { ok: false, code: 'mobile_disabled' });
  now.routes.refresh = () => answer(403, { code: 'device_revoked' });
  assert.deepEqual(await now.projects.access(PROJECT, { fresh: true }), { ok: false, code: 'device_revoked' });
  assert.deepEqual(await now.projects.access(PROJECT), { ok: false, code: 'signed-out' });
  assert.deepEqual(await now.projects.access('fugaro-none'), { ok: false, code: 'absent' });
});

test('a pairing waits for a fresh token that is under way', async (t) => {
  const now = await build(t);
  await pairs(now);
  assert.equal((await now.projects.access(PROJECT)).ok, true);
  let release;
  now.routes.refresh = () => new Promise((resolve) => {
    release = () => resolve({ status: 200, text: async () => refreshAnswer() });
  });
  const fresh = now.projects.access(PROJECT, { fresh: true });
  await until(() => release !== undefined, 'the refresh');
  // A later one, which has its token at once, does not hide it.
  await now.projects.access(PROJECT);
  let begun = false;
  const beginning = now.projects.begin(ENDPOINT).then((pairing) => {
    begun = true;
    return pairing;
  });
  for (let i = 0; i < 20; i += 1) await tick();
  assert.equal(begun, false);
  release();
  assert.equal((await fresh).ok, true);
  // ... and one that comes during the pairing waits for its end.
  const { end } = await beginning;
  let answered = false;
  const during = now.projects.access(PROJECT).then((one) => {
    answered = one.ok;
  });
  for (let i = 0; i < 20; i += 1) await tick();
  assert.equal(answered, false);
  end();
  await during;
  assert.equal(answered, true);
});

test('after a restart too, a project paired again is read with the new pairing’s session', async (t) => {
  const first = await build(t);
  await pairs(first);
  const now = await restart(t, first);
  now.pairing.open(linkOf({ fill: 8 }));
  await now.pairing.proceed();
  now.routes.pair = () => answer(200, { ...SESSION, refresh_token: 'synthetic-second-pairing' });
  const pairAnswer = held(now.routes);
  const accepting = now.pairing.accept();
  await until(() => now.pairing.state().sent, 'the pair request');
  const reading = now.projects.access(PROJECT);
  for (let i = 0; i < 20; i += 1) await tick();
  const refreshed = () => now.asked.filter(({ route }) => route === 'refresh').map(({ body }) => body.refresh_token);
  assert.deepEqual(refreshed(), []);
  pairAnswer();
  await accepting;
  assert.equal((await reading).ok, true);
  assert.deepEqual(refreshed(), ['synthetic-second-pairing']);
});

test('the project’s public key is kept with the pairing, checked at each start, and goes with it', async (t) => {
  const now = await build(t);
  await pairs(now);
  const key = SESSION.consumer_public_key;
  assert.equal(now.projects.signer(PROJECT).consumerKey, key);
  assert.equal(now.projects.signer('fugaro-none'), null);
  await now.projects.check(PROJECT);
  const opened = async () => {
    const later = await restart(t, now);
    await later.projects.all();
    return later.projects.signer(PROJECT);
  };
  const first = await opened();
  assert.equal(first.consumerKey, key);
  assert.equal(first.session.project_id, PROJECT);
  const { details } = await now.projectStore.details(PROJECT);
  // One the pairing did not pin, none at all as an older app saved it, and no key.
  for (const other of [encodeBase64url(new Uint8Array(32).fill(4)), undefined, 'damaged', 7]) {
    await now.projectStore.putDetails(PROJECT, { ...details, consumer_public_key: other });
    const again = await opened();
    assert.equal(again.consumerKey, null, String(other));
    assert.ok(again.session, 'the project is still read');
  }
  // Pairing again replaces it.
  assert.equal(await pairs(now, { fill: 8 }), STEPS.PAIRED);
  assert.equal((await opened()).consumerKey, key);
  await now.projects.remove(PROJECT);
  assert.equal(now.projects.signer(PROJECT), null);
  assert.deepEqual(now.port.keys(), []);
});
