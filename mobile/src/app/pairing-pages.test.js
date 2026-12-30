// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pages put together, over a small renderer: the controllers, the stores and
// the screens are the real ones, and only the device and the network are fakes.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { ed25519 } from '@noble/curves/ed25519.js';

import { IdentitySessionStore, MemorySecureStore, MemorySettingsStore } from '../accounts/index.js';
import { ACCOUNTS_SCREEN } from '../accounts-screen/index.js';
import { PairedListStore } from '../continuity/index.js';
import { IdentityStore } from '../identity/index.js';
import { encodeBase64url } from '../pairing/base64url.js';
import { PAIRING_SCREEN } from '../pairing-screen/index.js';
import { PROJECTS_SCREEN, RUN_SCREEN } from '../projects-screen/index.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { FAKE_DATABASE_URL, FAKE_POLICY, fakeFetch } from '../session/fake.js';
import { ProjectSessionStore } from '../session/refresh.js';
import { PRIMITIVES, renderer, textsOf } from './fake.js';
import { FIRST_SCREEN, createFirstScreen } from './first-screen.js';
import { createPage } from './page.js';
import { createPairingPages } from './pairing-pages.js';
import { ACTION_ANSWERS } from '../../../shared/mailbox-answers/index.js';
import { canonicalBytes } from '../../../shared/mailbox-schema/index.js';

const ENDPOINT = 'https://mobile.example.test';
const CONSUMER_KEY = new Uint8Array(32).fill(3);
const LINK = `https://join.fugaro.dev/#${encodeBase64url(Buffer.from(JSON.stringify({
  v: 1,
  project_id: 'fugaro-other',
  endpoint: 'https://other.example.test',
  email: 'dana@example.test',
  nonce: encodeBase64url(new Uint8Array(32).fill(7)),
  consumer_key_fingerprint: createHash('sha256').update(CONSUMER_KEY).digest('base64url'),
})))}`;

/** Every phone of a test. A connection left open would keep the process alive. */
const worlds = [];
test.afterEach(() => {
  for (const world of worlds.splice(0)) {
    // The demo takes every page off the screen, and with it what the page set.
    world.demo = true;
    world.draw();
    world.connections.stopAll();
  }
});

async function build({ paired = true, os = 'ios', fetch = fakeFetch(), camera, consumerKey } = {}) {
  const keychain = new MemorySecureStore();
  const settings = new MemorySettingsStore();
  const identities = new IdentityStore({
    settings,
    sessions: new IdentitySessionStore(keychain),
    apiKey: 'synthetic-api-key',
    signIn: async () => ({
      ok: true,
      session: { provider: 'google.com', sub: 'g', email: 'dana@example.test', authTime: 1764000000, idToken: 'synthetic-id-token', refreshToken: 'synthetic-refresh', expiresIn: 3600 },
    }),
  });
  await identities.add({ provider: 'google.com', idToken: 'g' });
  if (paired) {
    const store = new ProjectSessionStore(keychain);
    await new DeviceKeyStore({ port: keychain, ed25519 }).create('fugaro-example');
    await store.put('fugaro-example', 'synthetic-project-refresh');
    await store.putDetails('fugaro-example', { api_key: 'synthetic-api-key', database_url: FAKE_DATABASE_URL, role: 'operator', policy: FAKE_POLICY, consumer_public_key: consumerKey });
    const pinned = consumerKey === undefined ? 'Zm9vYmFyYmF6cXV1eC1ub3QtYS1jcmVkZW50aWFsLXRlc3Q' : createHash('sha256').update(Buffer.from(consumerKey, 'base64url')).digest('base64url');
    await new PairedListStore({ port: keychain }).put('google.com.g', [{ project_id: 'fugaro-example', endpoint: ENDPOINT, identity: 'google.com.g', consumer_key_fingerprint: pinned, name: '' }]);
  }
  // The identity store renews an account with the platform's own.
  globalThis.fetch = fetch;
  const { React, draw, asked } = renderer();
  const world = { keychain, guarded: [], spoken: [], back: [], active: [], links: null, opened: [] };
  const listen = (listeners) => (event, listener) => {
    listeners.push(listener);
    return { remove: () => listeners.splice(listeners.indexOf(listener), 1) };
  };
  const native = {
    ...PRIMITIVES,
    AccessibilityInfo: { announceForAccessibility: (text) => world.spoken.push(text) },
    AppState: { currentState: 'active', addEventListener: listen(world.active) },
    BackHandler: { addEventListener: listen(world.back) },
    Linking: { openURL: async (url) => world.opened.push(url) },
    Platform: { OS: os },
    useColorScheme: () => 'dark',
  };
  const pages = createPairingPages({
    React,
    native,
    first: createFirstScreen({ ...native, React, onTryDemo() {} }),
    shell: createPage({ ...native, React }),
    guard: (what, run) => () => {
      world.guarded.push(what);
      return run();
    },
    keychain,
    settings,
    linking: { getLinkingURL: () => null, clearInitialURL() {}, addListener: (event, listener) => { world.links = listener; } },
    ed25519,
    apiKey: 'synthetic-api-key',
    fetch,
    loadCamera: () => camera ?? assert.fail('no camera'),
  });
  world.connections = pages.connections;
  world.cancels = pages.cancels;
  world.asked = asked;
  worlds.push(world);
  world.openAccounts = pages.openAccounts;
  world.demo = false;
  const Root = () => {
    // The demo is drawn in place of the first screen and of every page.
    if (world.demo) return null;
    const pairing = pages.usePage();
    const project = pages.useProjectPage();
    return React.createElement(native.View, null, pages.home({ scheme: 'dark', onMenu() {} }), pairing ?? project);
  };
  world.draw = () => draw(Root);
  /** The drawn element a screen names `type`, once whatever is under way has settled. */
  world.find = async (type) => {
    for (let i = 0; i < 1000; i += 1) {
      const found = world.draw().find((node) => node.props.type === type);
      if (found !== undefined) return found;
      await new Promise((resolve) => setImmediate(resolve));
    }
    return assert.fail(`${type} was never drawn`);
  };
  world.gone = (type) => assert.equal(world.draw().some((node) => node.props.type === type), false, `${type} is still drawn`);
  return world;
}

test('a start reads the paired project, opens its page and says so', async () => {
  const world = await build();
  await world.find(PROJECTS_SCREEN.ROOT);
  assert.match(world.spoken.join(), /fugaro-example/);
  // The phone's back control closes the page, and says that it was handled.
  assert.equal(world.back.length, 1);
  assert.equal(world.back[0](), true);
  world.gone(PROJECTS_SCREEN.ROOT);
  assert.equal(world.back.length, 0, 'a closed page listens no more');
  (await world.find(PROJECTS_SCREEN.ROW)).props.onPress();
  await world.find(PROJECTS_SCREEN.ROOT);
});

test('with nothing paired the first screen is drawn, and offers nothing before the phone was read', async () => {
  const world = await build({ paired: false, os: 'android' });
  world.gone(FIRST_SCREEN.TRY_DEMO);
  world.gone(PROJECTS_SCREEN.LIST);
  await world.find(FIRST_SCREEN.TRY_DEMO);
  assert.equal(world.back.length, 0);
  assert.deepEqual(world.spoken, [], 'Android reads the live region itself');
});

test('a pairing link and the accounts each draw their page, and back leaves each', async () => {
  const world = await build({ paired: false });
  world.draw();
  world.links({ url: LINK });
  await world.find(PAIRING_SCREEN.PROCEED);
  assert.equal(world.back[0](), true);
  world.gone(PAIRING_SCREEN.PROCEED);

  world.openAccounts();
  (await world.find(ACCOUNTS_SCREEN.ADD)).props.onPress();
  world.gone(ACCOUNTS_SCREEN.ADD);
  world.back[0]();
  await world.find(ACCOUNTS_SCREEN.ADD);
  world.back[0]();
  world.gone(ACCOUNTS_SCREEN.ADD);
});

test('a scan draws the camera, and a build without one offers none', async () => {
  const CameraView = { name: 'CameraView' };
  const world = await build({ paired: false, camera: { CameraView, Camera: { requestCameraPermissionsAsync: async () => ({ granted: true }) } } });
  (await world.find(FIRST_SCREEN.SCAN)).props.onPress();
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.ok(world.draw().some((node) => node.type === CameraView));
  const without = await build({ paired: false });
  await without.find(FIRST_SCREEN.TRY_DEMO);
  without.gone(FIRST_SCREEN.SCAN);
});

/** `fakeFetch`, and the service's answers to an invitation for `fugaro-other`. */
function invitingFetch(asked = []) {
  const others = fakeFetch();
  const answers = {
    token: { id_token: 'synthetic-id-token', refresh_token: 'synthetic-refresh', expires_in: '3600' },
    assertion: { assertion: 'synthetic.assertion.jws' },
    invite: { project_id: 'fugaro-other', role: 'operator', expires_at: '2026-12-05T09:00:00Z' },
    pair: {
      project_id: 'fugaro-other',
      endpoint: 'https://other.example.test',
      database_url: 'https://db.example.test',
      api_key: 'synthetic-api-key',
      role: 'operator',
      policy: FAKE_POLICY,
      consumer_public_key: encodeBase64url(CONSUMER_KEY),
      refresh_token: 'synthetic-other-refresh',
      custom_token: 'synthetic-custom',
      expires_in: 3600,
    },
  };
  return async (url, init) => {
    const route = url.split('?')[0].split('/').at(-1);
    asked.push(route);
    return answers[route] === undefined ? others(url, init) : { status: 200, text: async () => JSON.stringify(answers[route]) };
  };
}

test('a phone with a project lists it, and pairs another from there', async () => {
  const world = await build({ camera: { CameraView: { name: 'CameraView' }, Camera: { requestCameraPermissionsAsync: async () => ({ granted: true }) } } });
  (await world.find(PROJECTS_SCREEN.BACK)).props.onPress();
  await world.find(PROJECTS_SCREEN.ROW);
  world.gone(FIRST_SCREEN.TRY_DEMO);
  (await world.find(PROJECTS_SCREEN.PAIR)).props.onPress();
  await world.find(PAIRING_SCREEN.CAMERA);
});

test('a finished pairing leads to the project it paired', async () => {
  const world = await build({ fetch: invitingFetch() });
  (await world.find(PROJECTS_SCREEN.BACK)).props.onPress();
  world.gone(PROJECTS_SCREEN.ROOT);
  world.links({ url: LINK });
  for (const type of [PAIRING_SCREEN.PROCEED, PAIRING_SCREEN.ACCEPT, PAIRING_SCREEN.DONE]) (await world.find(type)).props.onPress();
  assert.equal((await world.find(PROJECTS_SCREEN.TITLE)).props.children, 'fugaro-other');
});

test('signing out everywhere tells the project and leaves nothing stored', async () => {
  const asked = [];
  const world = await build({ fetch: invitingFetch(asked) });
  (await world.find(PROJECTS_SCREEN.BACK)).props.onPress();
  world.openAccounts();
  for (const type of [ACCOUNTS_SCREEN.SIGN_OUT, ACCOUNTS_SCREEN.CONFIRM]) (await world.find(type)).props.onPress();
  await world.find(ACCOUNTS_SCREEN.NOTICE);
  assert.ok(asked.includes('revoke-self'));
  assert.deepEqual(world.keychain.keys(), []);
});

/** `fakeFetch`, and a database that answers each node with what `nodes` has of it, or null. */
function readingFetch(nodes = {}) {
  const others = fakeFetch();
  return async (url, init) => {
    if (!url.startsWith(FAKE_DATABASE_URL)) return others(url, init);
    const path = url.slice(FAKE_DATABASE_URL.length + 1).split('.json')[0];
    return { status: 200, text: async () => JSON.stringify(nodes[path] ?? null) };
  };
}

/** A phone whose one project's page is open and live. */
async function reading(nodes) {
  const world = await build({ fetch: readingFetch(nodes) });
  await world.find(PROJECTS_SCREEN.SPEND);
  assert.equal(world.connections.state('fugaro-example').status, 'live');
  world.stopped = () => assert.equal(world.connections.state('fugaro-example').status, 'loading');
  return world;
}

test('an open project is read, and leaving its page stops that', async () => {
  const now = Date.now();
  const run = { repo: 'acme/web', title: 'Add export to CSV', stage: 'implement', spent: 1_850_000, startedAt: now - 18 * 60_000, updatedAt: now };
  const world = await reading({ agents: { 'acme-web': { '20261229-120000-1f2a': run } }, 'config/caps/global': { dailyMicros: 40_000_000 } });
  assert.equal((await world.find(PROJECTS_SCREEN.RUN)).props.accessibilityLabel, 'Add export to CSV, acme/web, 18 min, $1.85, Writing');
  assert.ok(textsOf(world.draw()).includes('$0 of $40'));
  world.back[0]();
  world.draw();
  world.stopped();
  assert.equal(world.active.length, 1, 'only the home screen listens on');
  (await world.find(PROJECTS_SCREEN.ROW)).props.onPress();
  await world.find(PROJECTS_SCREEN.RUN);
});

const listed = (over) => ({ 'acme-web': { '20261229-120000-1f2a': { repo: 'acme/web', title: 'Add export to CSV', stage: 'implement', startedAt: Date.now(), updatedAt: Date.now(), prUrl: 'https://github.com/acme/web/pull/412', ...over } } });

test('a run opens over its project, and back leaves only the run', async () => {
  const world = await reading({ agents: { ...listed(), 'acme-api': listed({ title: 'Another' })['acme-web'] } });
  const row = world.draw().find(({ props }) => props.type === PROJECTS_SCREEN.RUN && /Add export/.test(props.accessibilityLabel));
  row.props.onPress();
  assert.equal((await world.find(RUN_SCREEN.NAME)).props.children, 'Add export to CSV');
  const holder = () => world.draw().find(({ props }) => props.children?.props?.type === PROJECTS_SCREEN.ROOT);
  assert.deepEqual(holder().props.style, { display: 'none' }, 'the project page is kept, where it was scrolled to');
  (await world.find(RUN_SCREEN.PULL)).props.onPress();
  assert.deepEqual(world.opened, ['https://github.com/acme/web/pull/412']);
  assert.equal(world.back.length, 2);
  world.back.at(-1)();
  world.gone(RUN_SCREEN.ROOT);
  assert.deepEqual(holder().props.style, { flex: 1 });
  // Silent under the run, so it says itself again now.
  assert.match(world.spoken.at(-1), /^fugaro-example\. Connected/);
  assert.equal(world.connections.state('fugaro-example').status, 'live');
});

/** A phone on the page of a run it has cancelled, and what it `wrote`. */
async function cancelled() {
  const seed = new Uint8Array(32).fill(5);
  const uid = 'm~phone-one';
  const signed = (record, direction) => ({ ...record, sig: encodeBase64url(ed25519.sign(Buffer.from(canonicalBytes(record, direction)), seed)) });
  const nodes = { agents: listed(), [`mailbox/${uid}/heartbeat`]: signed({ at: Date.now(), boot: 'boot-1' }, 'heartbeat') };
  const others = fakeFetch({ idToken: `e30.${encodeBase64url(Buffer.from(JSON.stringify({ sub: uid })))}.synthetic` });
  const database = readingFetch(nodes);
  const wrote = [];
  const world = await build({
    consumerKey: encodeBase64url(ed25519.getPublicKey(seed)),
    fetch: async (url, init) => {
      if (init?.method !== 'PUT') return (url.startsWith(FAKE_DATABASE_URL) ? database : others)(url, init);
      const record = JSON.parse(init.body);
      wrote.push([new URL(url).pathname, record]);
      nodes[`mailbox/${uid}/outbox`] = { [`r-${record.id}`]: signed({ id: `r-${record.id}`, sender: uid, text: ACTION_ANSWERS.cancelled, at: Date.now(), kind: 'answer', reply_to: record.id }, 'outbox') };
      return { status: 200, text: async () => init.body };
    },
  });
  const says = async (words) => {
    for (let i = 0; i < 1000 && !textsOf(world.draw()).includes(words); i += 1) await new Promise((resolve) => setImmediate(resolve));
    assert.ok(textsOf(world.draw()).includes(words), words);
  };
  (await world.find(PROJECTS_SCREEN.RUN)).props.onPress();
  for (let i = 0; i < 1000 && (await world.find(RUN_SCREEN.CANCEL)).props.disabled; i += 1) await new Promise((resolve) => setImmediate(resolve));
  (await world.find(RUN_SCREEN.CANCEL)).props.onPress();
  (await world.find(RUN_SCREEN.CONFIRM)).props.onPress();
  await says('Cancelled. The run has stopped.');
  return { world, wrote, uid, says };
}

test('a run is cancelled from its page, by the project’s signed answer alone', async () => {
  const { world, wrote, uid, says } = await cancelled();
  world.gone(RUN_SCREEN.CANCEL);
  assert.equal(wrote.length, 1);
  const [[path, record]] = wrote;
  assert.equal(path, `/mailbox/${uid}/inbox/${record.id}.json`);
  assert.deepEqual(record.action.target, { run: '20261229-120000-1f2a' });
  const phone = (await new DeviceKeyStore({ port: world.keychain, ed25519 }).publicKey('fugaro-example')).publicKey;
  const { sig, ...rest } = record;
  assert.equal(ed25519.verify(Buffer.from(sig, 'base64url'), Buffer.from(canonicalBytes(rest, 'inbox')), phone), true);
  // Back on the list and in again, the answer is still there; and nothing listens on after leaving.
  world.back.at(-1)();
  world.draw();
  (await world.find(PROJECTS_SCREEN.RUN)).props.onPress();
  await says('Cancelled. The run has stopped.');
  world.back.at(-1)();
  world.draw();
  world.back.at(-1)();
  world.draw();
  assert.equal(world.active.length, 1, 'only the home screen listens on');
});

test('a project that is removed, and a sign-out, forget the cancels at once', async () => {
  const leaving = {
    removal: [PROJECTS_SCREEN.REMOVE, PROJECTS_SCREEN.CONFIRM],
    'sign-out': [ACCOUNTS_SCREEN.SIGN_OUT, ACCOUNTS_SCREEN.CONFIRM],
  };
  for (const [way, controls] of Object.entries(leaving)) {
    const { world } = await cancelled();
    const sent = () => world.cancels.state('fugaro-example', '20261229-120000-1f2a').sent;
    world.back.at(-1)();
    if (way === 'sign-out') world.openAccounts();
    const [ask, confirm] = controls;
    (await world.find(ask)).props.onPress();
    const control = await world.find(confirm);
    assert.equal(sent().code, 'cancelled', way);
    control.props.onPress();
    assert.equal(sent(), null, way);
  }
});

test('access that ends takes an open run off the screen, and it does not come back by itself', async () => {
  const world = await reading({ agents: listed() });
  (await world.find(PROJECTS_SCREEN.RUN)).props.onPress();
  await world.find(RUN_SCREEN.ROOT);
  // As a connection that is over: nothing of the project is held.
  world.connections.stop('fugaro-example');
  world.gone(RUN_SCREEN.ROOT);
  world.gone(PROJECTS_SCREEN.RUN);
  await world.find(PROJECTS_SCREEN.ROOT);
  world.connections.start('fugaro-example');
  await world.find(PROJECTS_SCREEN.RUN);
  world.gone(RUN_SCREEN.ROOT);
});

test('removing a project stops reading it, and one that could not be removed is read again', async () => {
  const world = await reading();
  // A store that refuses the delete leaves the project on the list.
  world.keychain.deleteItem = async () => { throw new Error('locked'); };
  for (const type of [PROJECTS_SCREEN.REMOVE, PROJECTS_SCREEN.CONFIRM]) (await world.find(type)).props.onPress();
  world.draw();
  world.stopped();
  world.gone(PROJECTS_SCREEN.SPEND);
  // The project ended the session before the store refused, so that is what reading it again finds.
  await world.find(PROJECTS_SCREEN.REMOVE);
  for (let i = 0; i < 1000 && world.connections.state('fugaro-example').status === 'loading'; i += 1) await new Promise((resolve) => setImmediate(resolve));
  assert.equal(world.connections.state('fugaro-example').status, 'renew');
});

test('what was read is drawn as old in time, whether or not another read ends', async (t) => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 1_764_000_000_000 });
  const world = await reading();
  assert.ok(textsOf(world.draw()).includes('Today'));
  // Out of sight nothing is read, as when a read hangs.
  for (const listener of [...world.active]) listener('background');
  const before = world.asked();
  t.mock.timers.tick(45_000);
  assert.equal(world.asked(), before);
  t.mock.timers.tick(1);
  assert.equal(world.asked(), before + 1);
  assert.ok(textsOf(world.draw()).includes('Spend at the last check'));
  // Back in front it is drawn again at once, before any answer.
  for (const listener of [...world.active]) listener('active');
  assert.equal(world.asked(), before + 2);
});

test('trying again reads a project whose phone access came back', async () => {
  let off = true;
  const answers = { live: readingFetch(), off: fakeFetch({ refresh: { status: 403, body: JSON.stringify({ code: 'mobile_disabled' }) } }) };
  const world = await build({ fetch: (url, init) => answers[off ? 'off' : 'live'](url, init) });
  const again = await world.find(PROJECTS_SCREEN.ACT);
  for (let i = 0; i < 1000 && world.connections.state('fugaro-example').status !== 'mobile-off'; i += 1) await new Promise((resolve) => setImmediate(resolve));
  assert.equal(world.connections.state('fugaro-example').status, 'mobile-off');
  off = false;
  again.props.onPress();
  await world.find(PROJECTS_SCREEN.SPEND);
});

test('signing out everywhere stops reading every project', async () => {
  const world = await reading();
  world.openAccounts();
  for (const type of [ACCOUNTS_SCREEN.SIGN_OUT, ACCOUNTS_SCREEN.CONFIRM]) (await world.find(type)).props.onPress();
  world.stopped();
});

test('leaving for the demo drops the invitation in hand and every listener', async () => {
  const world = await build({ paired: false });
  world.draw();
  world.links({ url: LINK });
  await world.find(PAIRING_SCREEN.PROCEED);
  assert.deepEqual([world.active.length, world.back.length], [1, 1]);
  world.demo = true;
  world.draw();
  assert.deepEqual([world.active.length, world.back.length], [0, 0]);
  world.demo = false;
  world.gone(PAIRING_SCREEN.PROCEED);
});

test('every controller a press reaches is guarded', async () => {
  const world = await build();
  const says = async (what, type) => {
    const control = await world.find(type);
    world.guarded.length = 0;
    control.props.onPress();
    assert.ok(world.guarded.includes(what), `${type}: ${what}`);
  };
  await says('the projects', PROJECTS_SCREEN.BACK);
  world.guarded.length = 0;
  world.openAccounts();
  assert.ok(world.guarded.includes('pairing this phone'));
  await says('the accounts', ACCOUNTS_SCREEN.SIGN_OUT);
  await says('the accounts', ACCOUNTS_SCREEN.CANCEL);
  await says('pairing this phone', ACCOUNTS_SCREEN.BACK);
  world.guarded.length = 0;
  world.links({ url: LINK });
  assert.ok(world.guarded.includes('pairing this phone'));
  world.guarded.length = 0;
  world.draw();
  world.back[0]();
  assert.ok(world.guarded.includes('pairing this phone'));
});

test('coming back to the front asks the project again, once a minute at most', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: 1_764_000_000_000 });
  let revoked = false;
  let refreshes = 0;
  const answers = { live: readingFetch(), revoked: fakeFetch({ refresh: { status: 403, body: JSON.stringify({ code: 'device_revoked' }) } }) };
  const world = await build({ fetch: async (url, init) => {
    if (url.endsWith('/refresh')) refreshes += 1;
    return answers[revoked ? 'revoked' : 'live'](url, init);
  } });
  const states = () => textsOf(world.draw());
  const until = async (word) => {
    for (let i = 0; i < 1000 && !states().includes(word); i += 1) await new Promise((resolve) => setImmediate(resolve));
    assert.ok(states().includes(word), word);
  };
  await until('Connected');
  assert.equal(refreshes, 1);
  revoked = true;
  for (const state of ['background', 'active']) world.active[0](state);
  t.mock.timers.tick(59_000);
  world.active[0]('active');
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.equal(refreshes, 1);
  t.mock.timers.tick(1_000);
  world.active[0]('background');
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.equal(refreshes, 1);
  world.active[0]('active');
  await until('Access ended');
  assert.equal(refreshes, 2);
});

test('the entry mounts the pages', () => {
  const entry = readFileSync(new URL('../../index.js', import.meta.url), 'utf8');
  const pieces = ['? createPairingPages({', "loadCamera: () => require('expo-camera'),", 'guard: startup.guard,', 'home: pairingPages.home ??', 'usePage: pairingPages.usePage ??', 'useProjectPage: pairingPages.useProjectPage ??', 'onAccounts: pairingPages.openAccounts ??'];
  for (const piece of pieces) assert.ok(entry.includes(piece), piece);
});
