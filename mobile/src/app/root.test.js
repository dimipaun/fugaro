// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The shell, with the real demo and the app's own pages: which screen is drawn,
// what is on every one, and that a phone can draw all of them.

import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';

import { ACCOUNT_STATES, createAccountsScreen } from '../accounts-screen/index.js';
import { DEMO_BANNER, LEAVE_DEMO, TRY_DEMO, createDemoMode } from '../demo/index.js';
import { DEMO_SCREEN, createDemoScreen } from '../demo/screen.js';
import { SPEND_NOTICE } from '../mailbox/index.js';
import { ACTIONS, STEPS as PAIR_STEPS, createPairingScreen } from '../pairing-screen/index.js';
import { STEPS as PASSWORD_STEPS, createPasswordScreen } from '../password-screen/index.js';
import { PROJECT_STATES, createProjectsScreen } from '../projects-screen/index.js';
import { CRASH_NOTICE, PRIVACY_URL } from '../telemetry/index.js';
import { createTextScreen } from '../text/index.js';
import { PRIMITIVES, bareStrings, renderer, textsOf } from './fake.js';
import { FIRST_SCREEN, createFirstScreen } from './first-screen.js';
import { createPage } from './page.js';
import { NOT_OPENED, NOT_SENT, PAGES, createPages } from './pages.js';
import { SHELL, createRoot } from './root.js';
import { createFailureScreen } from './startup.js';

const RUN = { slug: 'acme-web', run: '20261229-120000-1f2a', repo: 'acme/web', title: null, stage: 'fix', spent: 1, halted: null, startedAt: 1, updatedAt: 1, waitingUntil: null };
const PROJECT_DATA = { runs: [RUN], skipped: 1, dailyCapUsd: 40, countedUsd: 1, kill: { on: true, by: 'dana', reason: 'r' } };

function build({ os = 'android', openUrl = async () => {}, canPair = true, scheme = 'dark' } = {}) {
  const { React, draw } = renderer();
  const world = { React, scheme, shared: null, pairing: null, project: null, back: [], opened: [], spoken: [], accounts: 0 };
  const native = {
    ...PRIMITIVES,
    AccessibilityInfo: { announceForAccessibility: (text) => world.spoken.push(text) },
    BackHandler: { addEventListener: (event, listener) => {
      world.back.push(listener);
      return { remove: () => world.back.splice(world.back.indexOf(listener), 1) };
    } },
    Platform: { OS: os },
    useColorScheme: () => world.scheme,
  };
  const primitives = { ...native, React };
  const demo = createDemoMode();
  const { Page, useSpoken } = createPage(primitives);
  const first = createFirstScreen({ ...primitives, onTryDemo: () => demo.enter() });
  const Root = createRoot({
    React,
    native,
    useDemo: demo.state,
    useShared: () => world.shared,
    usePage: () => world.pairing,
    useProjectPage: () => world.project,
    home: ({ scheme: colours, onMenu }) => first({ scheme: colours, onMenu, canPair }),
    Demo: createDemoScreen({ ...primitives, Page, onConfirm: () => demo.confirm(), onLeave: () => demo.leave() }),
    pages: createPages({ ...primitives, useSpoken, version: '1.2.3', openUrl: (url) => {
      world.opened.push(url);
      return openUrl(url);
    } }),
    Page,
    onAccounts: canPair ? () => { world.accounts += 1; } : null,
    onLeaveDemo: () => demo.leave(),
  });
  world.draw = () => draw(Root);
  world.texts = () => textsOf(world.draw());
  world.of = (type) => world.draw().filter((node) => node.props.type === type);
  world.press = (type) => world.of(type)[0].props.onPress();
  return world;
}

const page = (type) => ({ type: PRIMITIVES.View, props: { type } });

test('the whole app keeps clear of the phone’s bars, whose icons can be read in both schemes', () => {
  for (const [scheme, barStyle] of [['dark', 'light-content'], ['light', 'dark-content']]) {
    const nodes = build({ scheme }).draw();
    assert.equal(nodes[0].type, PRIMITIVES.SafeAreaView);
    assert.equal(nodes.find((node) => node.type === PRIMITIVES.StatusBar).props.barStyle, barStyle);
  }
});

test('the menu opens the accounts and About, and the back control closes each', () => {
  const world = build();
  world.press(FIRST_SCREEN.MENU);
  assert.equal(world.of(PAGES.MENU).length, 1);
  assert.equal(world.of(SHELL.HOME)[0].props.style.display, 'none', 'hidden and still mounted');
  assert.equal(world.back[0](), true);
  assert.equal(world.of(PAGES.MENU).length, 0);
  assert.equal(world.back.length, 0);

  world.press(FIRST_SCREEN.MENU);
  world.press(PAGES.ACCOUNTS);
  assert.equal(world.accounts, 1);
  assert.equal(world.of(PAGES.MENU).length, 0);

  world.press(FIRST_SCREEN.MENU);
  world.press(PAGES.OPEN_ABOUT);
  assert.equal(world.of(PAGES.ABOUT).length, 1);
  world.press(PAGES.BACK);
  assert.equal(world.of(PAGES.ABOUT).length, 0);

  const cannot = build({ canPair: false });
  cannot.press(FIRST_SCREEN.MENU);
  assert.deepEqual([cannot.of(PAGES.ACCOUNTS).length, cannot.of(PAGES.OPEN_ABOUT).length], [0, 1]);
});

test('About says what is reported and what is paid, opens the privacy page and shows the version', async () => {
  const world = build({ os: 'ios', openUrl: async () => { throw new Error('no browser'); } });
  world.press(FIRST_SCREEN.MENU);
  world.press(PAGES.OPEN_ABOUT);
  assert.deepEqual(world.texts().filter((one) => !['⋯', 'Fugaro'].includes(one)).slice(-10), [
    'About',
    'Crash reports', CRASH_NOTICE,
    'What a conversation costs', SPEND_NOTICE,
    'Privacy policy', PRIVACY_URL, 'Open',
    'Version', '1.2.3',
  ]);
  assert.equal(world.of(PAGES.PRIVACY)[0].props.accessibilityRole, 'link');
  await world.press(PAGES.PRIVACY);
  assert.deepEqual(world.opened, [PRIVACY_URL]);
  assert.ok(world.texts().includes(NOT_OPENED), 'a phone that cannot open it says so');
  assert.ok(world.spoken.includes(NOT_OPENED), 'and iOS says it aloud');
});

test('the demo is entered from the first screen, and every screen of it says what it is and lets go', async () => {
  const world = build();
  assert.equal(world.of(SHELL.BANNER).length, 0);
  await world.press(FIRST_SCREEN.TRY_DEMO);
  const isMarked = () => {
    const shown = world.texts();
    assert.ok(shown.includes(DEMO_BANNER) && shown.includes(LEAVE_DEMO));
    assert.equal(shown.includes(TRY_DEMO), false);
  };
  isMarked();
  world.pairing = page('pairing');
  assert.equal(world.of('pairing').length, 0, 'nothing of the phone’s own is drawn in the demo');
  world.press(DEMO_SCREEN.WAITING);
  assert.equal(world.of(DEMO_SCREEN.CONFIRM_PAGE).length, 1);
  isMarked();
  world.shared = { text: 'a spec', notice: null, onClose() {} };
  assert.equal(world.of(PAGES.SHARED).length, 1, 'a share is shown in the demo too');
  isMarked();
  world.shared = null;
  world.pairing = null;
  world.press(SHELL.LEAVE);
  assert.ok(world.texts().includes(TRY_DEMO));
  assert.equal(world.of(SHELL.BANNER).length, 0);
});

test('a shared text has a page, which says that it can’t be sent and goes when it is closed', () => {
  const world = build({ os: 'ios' });
  world.shared = { text: 'a spec', notice: null, onClose: () => { world.shared = null; } };
  world.project = page('project');
  assert.ok(world.texts().includes('a spec') && world.texts().includes(NOT_SENT));
  assert.ok(world.spoken.includes(NOT_SENT));
  assert.equal(world.of(PAGES.SHARED_TEXT)[0].props.selectable, true, 'it can be copied');
  world.pairing = page('pairing');
  assert.equal(world.of(PAGES.SHARED).length, 0, 'leaving a pairing would drop its invitation');
  world.pairing = null;
  world.press(PAGES.CLOSE);
  assert.equal(world.of('project').length, 1);
  world.shared = { text: '', notice: 'Not read.', onClose() {} };
  const failed = world.texts();
  assert.ok(failed.includes('Not read.') && !failed.includes(NOT_SENT));
  assert.ok(world.spoken.includes('Not read.'));
});

const anything = new Proxy({}, { get: () => () => {} });

/** Every screen of the app in the states that draw something else, by the function that builds it. */
const SCREENS = {
  createFirstScreen: (parts) => {
    const first = createFirstScreen({ ...parts, onTryDemo() {} });
    return [{}, { canPair: false }, { onScan() {} }].map((over) => first({ scheme: 'dark', onMenu() {}, ...over }));
  },
  createFailureScreen: (parts) => [createFailureScreen({ ...parts, error: new Error('E') })()],
  createTextScreen: (parts) => [createTextScreen(parts)({ draft: 'd', notice: 'n', conversation: [{ who: 'owner', text: 't' }], unsent: [{ text: 'u' }] })],
  createAccountsScreen: (parts) => {
    const screen = createAccountsScreen({ ...parts, accounts: anything, onBack() {} });
    const row = { id: 'a', title: 'dana@example.test', provider: 'Email', projects: 1, state: ACCOUNT_STATES.SIGN_IN_AGAIN, busy: false, deletable: true };
    const state = { status: 'ready', rows: [row], confirming: null, signingOut: false, deleting: null, notice: 'n', unconfirmed: ['p'] };
    return [state, { ...state, rows: [] }, { ...state, status: 'unreadable' }, { ...state, confirming: { what: 'delete', id: 'a' } }].map((one) => screen(one, 'dark'));
  },
  createPasswordScreen: (parts) => {
    const screen = createPasswordScreen({ ...parts, signIn: anything });
    return Object.values(PASSWORD_STEPS).map((step) => screen({ step, again: false, email: 'e', password: '', busy: false, notice: 'n' }, 'dark'));
  },
  createPairingScreen: (parts) => {
    const screen = createPairingScreen({ ...parts, pairing: anything, Camera: parts.View });
    const state = { invite: { email: 'e', host: 'h', pairsAtOnce: false }, held: ['x'], found: { projectId: 'p', role: 'admin', expiresAt: 0 }, refusal: { title: 't', body: 'b', action: ACTIONS.RETRY }, paired: { projectId: 'p', saved: false }, sent: false, notice: 'n' };
    return Object.values(PAIR_STEPS).filter((step) => step !== PAIR_STEPS.HOME).map((step) => screen.page({ ...state, step }, 'dark'));
  },
  createProjectsScreen: (parts) => {
    const screen = createProjectsScreen({ ...parts, projects: anything });
    const row = { id: 'p', host: 'h', role: 'admin', account: 'a', signedOut: false, session: PROJECT_STATES.NO_ANSWER, busy: false };
    const offer = { key: 'k', id: 'o', host: 'h', account: 'a', busy: false, leaving: false, conflict: false, refusal: { sentence: 's', signIn: false } };
    const state = { status: 'ready', rows: [row], lost: true, offline: true, open: 'p', confirming: true, notice: 'n', offers: [offer, { ...offer, key: 'l' }], forgetting: 'k', unchecked: null };
    return [screen.list(state, 'dark', { onMenu() {}, onPair: null }), screen.list(state, 'dark', { onMenu() {}, onPair() {} }), screen.saved({ ...state, rows: [] }, 'dark'), screen.page(state, 'dark', { connection: { status: 'live', readAt: 1, data: PROJECT_DATA }, now: 1 })];
  },
  createPages: (parts) => {
    const { Menu, About, Shared } = createPages({ ...parts, useSpoken() {}, version: '1', openUrl() {} });
    const h = parts.React.createElement;
    return [h(Menu, { onAccounts() {} }), h(About, {}), h(Shared, { text: 't', notice: 'n' })];
  },
  // Drawn with the shell, below.
  createDemoScreen: () => [],
};

test('no screen has a string outside a Text, which React Native does not draw', async () => {
  assert.deepEqual(bareStrings([{ type: PRIMITIVES.Pressable, props: { children: 'Try the demo' } }]), ['Try the demo'], 'the check can fail');
  const src = join(import.meta.dirname, '..');
  const builders = readdirSync(src, { recursive: true })
    .filter((file) => file.endsWith('.js') && !file.endsWith('.test.js'))
    // `src/overview/` is drawn by nothing yet.
    .filter((file) => !file.startsWith('overview'))
    .flatMap((file) => [...readFileSync(join(src, file), 'utf8').matchAll(/^export function (create\w*(?:Screen|Pages))\(\{?.*\bView\b/gm)].map(([, name]) => name));
  assert.deepEqual(builders.sort(), Object.keys(SCREENS).sort(), 'a new screen joins this list');

  for (const [name, screensOf] of Object.entries(SCREENS)) {
    const { React, draw } = renderer();
    const drawn = draw(() => React.createElement(PRIMITIVES.View, null, ...screensOf({ ...PRIMITIVES, React })));
    assert.deepEqual(bareStrings(drawn), [], name);
  }

  const world = build();
  const check = () => assert.deepEqual(bareStrings(world.draw()), []);
  check();
  await world.press(FIRST_SCREEN.TRY_DEMO);
  check();
  world.press(DEMO_SCREEN.WAITING);
  check();
  await world.press(DEMO_SCREEN.CONFIRM);
  check();
});
