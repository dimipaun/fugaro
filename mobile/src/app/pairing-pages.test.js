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
import { PROJECTS_SCREEN } from '../projects-screen/index.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { FAKE_POLICY, fakeFetch } from '../session/fake.js';
import { ProjectSessionStore } from '../session/refresh.js';
import { createPairingPages } from './pairing-pages.js';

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

/** React's hooks and a tree of what is drawn: components mount, run effects and unmount by their place. */
function renderer() {
  const mounted = new Map();
  let at = null;
  const hook = (make) => {
    const index = at.next++;
    if (!(index in at.hooks)) at.hooks[index] = make();
    return at.hooks[index];
  };
  const React = {
    createElement: (type, props, ...children) => ({ type, props: { ...props, ...(children.length > 0 && { children: children.length === 1 ? children[0] : children }) } }),
    useState: (first) => [hook(() => first), () => {}],
    useMemo: (make, deps) => {
      const held = hook(() => ({}));
      if (held.deps?.some((dep, i) => dep !== deps[i]) !== false) Object.assign(held, { deps, value: make() });
      return held.value;
    },
    useSyncExternalStore: (subscribe, state) => state(),
    useEffect: (run, deps) => {
      const held = hook(() => ({}));
      if (held.deps !== undefined && held.deps.every((dep, i) => dep === deps[i])) return;
      at.effects.push(() => {
        held.stop?.();
        held.stop = run();
      });
      held.deps = deps;
    },
  };
  return {
    React,
    /** Draw `root`, a component, and answer every element drawn. */
    draw(root) {
      const seen = new Set();
      const nodes = [];
      const effects = [];
      const walk = (node, path) => {
        if (Array.isArray(node)) node.forEach((one, i) => walk(one, `${path}.${one?.props?.key ?? i}`));
        if (node === null || typeof node !== 'object' || Array.isArray(node)) return;
        if (typeof node.type !== 'function') {
          nodes.push(node);
          walk(node.props.children, `${path}/`);
          return;
        }
        const place = `${path}<${node.type.name}>`;
        seen.add(place);
        if (!mounted.has(place)) mounted.set(place, { hooks: [] });
        at = Object.assign(mounted.get(place), { next: 0, effects });
        walk(node.type(node.props), place);
      };
      walk({ type: root, props: {} }, '');
      for (const [place, { hooks }] of mounted) {
        if (seen.has(place)) continue;
        for (const held of hooks) held?.stop?.();
        mounted.delete(place);
      }
      for (const run of effects) run();
      return nodes;
    },
  };
}

async function build({ paired = true, os = 'ios', fetch = fakeFetch(), camera } = {}) {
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
    await store.putDetails('fugaro-example', { api_key: 'synthetic-api-key', database_url: 'https://db.example.test', role: 'operator', policy: FAKE_POLICY });
    await new PairedListStore({ port: keychain }).put('google.com.g', [{ project_id: 'fugaro-example', endpoint: ENDPOINT, identity: 'google.com.g', consumer_key_fingerprint: 'Zm9vYmFyYmF6cXV1eC1ub3QtYS1jcmVkZW50aWFsLXRlc3Q', name: '' }]);
  }
  // The identity store renews an account with the platform's own.
  globalThis.fetch = fetch;
  const { React, draw } = renderer();
  const world = { keychain, guarded: [], spoken: [], back: [], active: [], links: null };
  const listen = (listeners) => (event, listener) => {
    listeners.push(listener);
    return { remove: () => listeners.splice(listeners.indexOf(listener), 1) };
  };
  const native = {
    ...Object.fromEntries(['Pressable', 'SafeAreaView', 'ScrollView', 'Text', 'TextInput', 'View'].map((name) => [name, { name }])),
    AccessibilityInfo: { announceForAccessibility: (text) => world.spoken.push(text) },
    AppState: { currentState: 'active', addEventListener: listen(world.active) },
    BackHandler: { addEventListener: listen(world.back) },
    Linking: {},
    Platform: { OS: os },
    StatusBar: { currentHeight: 24 },
    useColorScheme: () => 'dark',
  };
  const pages = createPairingPages({
    React,
    native,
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
  world.empty = null;
  world.demo = false;
  const Root = () => {
    // The demo is drawn in place of the first screen and of every page.
    if (world.demo) return null;
    world.empty = pages.useEmpty();
    const page = pages.usePage();
    return React.createElement(native.View, null, pages.home(), page);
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
  assert.equal(world.empty, null);
  await world.find(PROJECTS_SCREEN.ROOT);
  assert.equal(world.empty, false);
  assert.match(world.spoken.join(), /fugaro-example/);
  // The phone's back control closes the page, and says that it was handled.
  assert.equal(world.back.length, 1);
  assert.equal(world.back[0](), true);
  world.gone(PROJECTS_SCREEN.ROOT);
  assert.equal(world.back.length, 0, 'a closed page listens no more');
  (await world.find(PROJECTS_SCREEN.ROW)).props.onPress();
  await world.find(PROJECTS_SCREEN.ROOT);
});

test('with nothing paired there is no page, and the shell may say so', async () => {
  const world = await build({ paired: false, os: 'android' });
  assert.equal(world.draw().length > 0, true);
  assert.equal(world.empty, false, 'not before the phone was read');
  await world.find(PAIRING_SCREEN.ACCOUNTS);
  await new Promise((resolve) => setTimeout(resolve, 5));
  world.draw();
  assert.equal(world.empty, true);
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

  (await world.find(PAIRING_SCREEN.ACCOUNTS)).props.onPress();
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
  (await world.find(PAIRING_SCREEN.SCAN)).props.onPress();
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.ok(world.draw().some((node) => node.type === CameraView));
  (await build({ paired: false })).gone(PAIRING_SCREEN.SCAN);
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
  for (const type of [PAIRING_SCREEN.ACCOUNTS, ACCOUNTS_SCREEN.SIGN_OUT, ACCOUNTS_SCREEN.CONFIRM]) (await world.find(type)).props.onPress();
  await world.find(ACCOUNTS_SCREEN.NOTICE);
  assert.ok(asked.includes('revoke-self'));
  assert.deepEqual(world.keychain.keys(), []);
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
  await says('pairing this phone', PAIRING_SCREEN.ACCOUNTS);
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
  const answers = { live: fakeFetch(), revoked: fakeFetch({ refresh: { status: 403, body: JSON.stringify({ code: 'device_revoked' }) } }) };
  const world = await build({ fetch: async (url, init) => {
    if (url.endsWith('/refresh')) refreshes += 1;
    return answers[revoked ? 'revoked' : 'live'](url, init);
  } });
  const states = () => world.draw().filter((node) => node.type.name === 'Text').map((node) => node.props.children);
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
  const pieces = ['? createPairingPages({', "loadCamera: () => require('expo-camera'),", 'guard: startup.guard,', 'pairingScreen: pairingPages.home,', 'usePage: pairingPages.usePage,', 'useEmpty: pairingPages.useEmpty,'];
  for (const piece of pieces) assert.ok(entry.includes(piece), piece);
});
