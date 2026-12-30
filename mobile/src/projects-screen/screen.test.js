// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects' trees, over fake primitives as every screen test here.

import assert from 'node:assert/strict';
import test from 'node:test';

import { CONNECTION as N } from '../connection/index.js';
import { paletteOf } from '../kit/index.js';
import { REMEMBERED } from '../pairing-screen/index.js';
import { PROJECTS_SCREEN as S, PROJECT_STATES as P, createProjectsScreen } from './index.js';

const React = { createElement: (type, props, ...children) => ({ type, props: props ?? {}, children: children.flat() }) };
const View = () => {};
const Text = () => {};
const Pressable = () => {};
const ScrollView = () => {};

function walk(node, found = []) {
  if (node === null || typeof node !== 'object') return found;
  found.push(node);
  for (const child of node.children) walk(child, found);
  return found;
}

const ROW = { id: 'fugaro-example', host: 'fugaro-example.example.test', role: 'operator', account: 'dana@example.test', signedOut: false, session: P.OK, busy: false };
const STATE = { status: 'ready', rows: [ROW], lost: false, offline: false, open: ROW.id, confirming: false, notice: null, offers: [], forgetting: null, unchecked: null };
const OFFER = { key: 'k one', id: 'one', host: 'one.example.test', account: 'dana@example.test', busy: false, leaving: false, conflict: false, refusal: null };

const NOW = 1_764_000_000_000;
const MIN = 60_000;
const RUN = { slug: 'acme-web', run: '20261229-120000-1f2a', repo: 'acme/web', title: 'Add export to CSV', stage: 'implement', spent: 1_850_000, halted: null, startedAt: NOW - 18 * MIN, updatedAt: NOW, waitingUntil: null };
const DATA = { day: '2026-12-29', runs: [RUN], skipped: 0, dailyCapUsd: 40, countedUsd: 14.2, spentUsd: 14.2, notionalUsd: 0, kill: null };
const LIVE = { status: N.LIVE, data: DATA, readAt: NOW };

function draw(tree, over = {}, scheme = 'dark', connection = LIVE, onOpen = undefined) {
  const calls = [];
  const projects = Object.fromEntries(['open', 'close', 'act', 'askRemove', 'confirm', 'cancel', 'refresh', 'restore', 'restoreAll', 'askForget', 'forget'].map((name) => [name, (...args) => calls.push([name, ...args])]));
  const screen = createProjectsScreen({ React, View, Text, Pressable, ScrollView, projects });
  const state = { ...STATE, ...over };
  const nodes = walk(screen[tree](state, scheme, { onMenu: () => calls.push(['menu']), onPair: over.camera === false ? null : () => calls.push(['pair']), connection, now: NOW, onOpen }));
  return {
    calls,
    nodes,
    spoken: screen.spoken(state, connection, NOW),
    of: (name) => nodes.filter((node) => node.props.type === name),
    texts: nodes.filter((node) => node.type === Text).flatMap((node) => node.children),
  };
}

test('a row says the project, the role and the state, and opens it', () => {
  const { of, calls } = draw('list', { rows: [ROW, { ...ROW, id: 'other', role: null, account: null }] });
  const rows = of(S.ROW);
  assert.deepEqual(rows.map((row) => row.props.accessibilityLabel), [
    'fugaro-example, Operator, Connected',
    'other, Connected',
  ]);
  rows[1].props.onPress();
  of(S.MENU)[0].props.onPress();
  of(S.PAIR)[0].props.onPress();
  assert.deepEqual(calls, [['open', 'other'], ['menu'], ['pair']]);
  assert.equal(draw('saved', { rows: [] }).nodes.length, 0, 'nothing to say while nothing is saved either');
  const noCamera = draw('list', { camera: false });
  assert.equal(noCamera.of(S.PAIR).length, 0);
  assert.match(noCamera.of(S.HOW)[0].children[0], /invitation link/);
});

test('every state has a word and at most one action, and can be removed', () => {
  const acts = { [P.ENDED]: 'Bring it back', [P.SIGNED_OUT]: 'Sign in again', [P.MOBILE_OFF]: 'Try again' };
  for (const session of Object.values(P)) {
    const { of, texts, spoken } = draw('page', { rows: [session === P.SIGNED_OUT ? { ...ROW, signedOut: true } : { ...ROW, session }] });
    assert.deepEqual(of(S.ACT).map((node) => node.props.accessibilityLabel), acts[session] === undefined ? [] : [acts[session]], session);
    assert.equal(of(S.REMOVE).length, 1);
    assert.ok(spoken.startsWith('fugaro-example. '), session);
    for (const text of texts) assert.ok(text.length <= 160, text);
  }
});

test('removing is asked about on the screen first, and says what it does', () => {
  const asked = draw('page', { confirming: true });
  assert.match(asked.spoken, /from this phone only\?.*may need a new invitation/);
  const kept = draw('page', { confirming: true, rows: [{ ...ROW, remembered: REMEMBERED.KEPT }] });
  assert.match(kept.spoken, /from this phone only\? It stays in your account\. You can bring it back, unless an admin must approve/);
  for (const name of [S.CONFIRM, S.CANCEL, S.BACK]) asked.of(name)[0].props.onPress();
  assert.deepEqual(asked.calls, [['confirm'], ['cancel'], ['close']]);
  assert.equal(asked.of(S.REMOVE).length, 0);
  const busy = draw('page', { rows: [{ ...ROW, session: P.NO_ANSWER, busy: true }] });
  assert.equal(busy.of(S.REMOVE).length + busy.of(S.ACT).length, 0);
});

test('offline, unreadable, damaged and a notice are announced, on the list and on the page', () => {
  for (const over of [{ offline: true }, { lost: true }, { notice: 'N' }]) {
    for (const tree of ['list', 'page']) {
      const said = draw(tree, over).of(S.STATUS);
      // Its own connection says whether the open project answers.
      assert.equal(said.length, tree === 'page' && over.offline ? 0 : 1);
      if (said.length === 0) continue;
      assert.equal(said[0].props.accessibilityLiveRegion, 'polite');
    }
  }
  assert.equal(draw('saved', { rows: [], offline: true }).of(S.STATUS).length, 1);
  const unreadable = draw('saved', { status: 'unreadable', rows: [], open: null });
  unreadable.of(S.RETRY)[0].props.onPress();
  assert.deepEqual(unreadable.calls, [['refresh']]);
  assert.match(unreadable.spoken, /Unlock the phone/);
});

test('a state has the colour of how bad it is', () => {
  const colorOf = (session) => draw('list', { rows: [{ ...ROW, session }] }).nodes.filter((node) => node.type === Text).at(-2).props.style[1].color;
  const { ok, warn, bad } = paletteOf('dark');
  assert.deepEqual([P.OK, P.NO_ANSWER, P.ENDED].map(colorOf), [ok, warn, bad]);
});

test('light and dark differ in colour alone', () => {
  const [dark, light] = ['dark', 'light'].map((scheme) => draw('page', {}, scheme));
  assert.deepEqual(dark.texts, light.texts);
  assert.notDeepEqual(dark.of(S.ROOT)[0].props.style, light.of(S.ROOT)[0].props.style);
});

test('an offer names the project and its account, and only a tap brings it back', () => {
  const refused = { ...OFFER, key: 'k two', id: 'two', refusal: { sentence: 'Why.', signIn: false } };
  const lapsed = { ...OFFER, key: 'k three', id: 'three', refusal: { sentence: 'Over.', signIn: true } };
  const { of, calls, texts, spoken } = draw('saved', { rows: [], open: null, offers: [OFFER, refused, lapsed] });
  assert.deepEqual(calls, []);
  assert.deepEqual(of(S.RESTORE).map((node) => node.props.accessibilityLabel), ['Bring back one', 'Bring back two', 'Sign in again as dana@example.test']);
  of(S.RESTORE)[1].props.onPress();
  of(S.RESTORE_ALL)[0].props.onPress();
  assert.deepEqual(calls, [['restore', 'k two'], ['restoreAll']]);
  assert.ok(texts.includes('Why.'));
  assert.ok(texts.includes('one.example.test'), 'whose server it is');
  assert.match(spoken, /one at one\.example\.test, two at .*, three at .*\. two: Why\. three: Over\./);

  const one = draw('saved', { rows: [], open: null, offers: [{ ...OFFER, busy: true }, refused] });
  assert.equal(one.of(S.RESTORE_ALL).length, 0);
  assert.equal(one.of(S.RESTORE).length, 1);
  assert.ok(one.texts.includes('Bringing it back…'));
});

test('a list that was not read is offline or a sign-in, on the first screen alone', () => {
  const offline = draw('saved', { rows: [], open: null, unchecked: 'network' });
  assert.match(offline.spoken, /couldn’t check/);
  assert.equal(offline.of(S.RETRY).length, 1);
  assert.match(draw('saved', { rows: [], open: null, unchecked: 'sign-in-again' }).spoken, /signed out/);
  assert.equal(draw('page', { unchecked: 'network' }).of(S.STATUS).length, 0);
});

test('an ended project whose account is signed out asks for the sign-in first', () => {
  const { of, spoken } = draw('page', { rows: [{ ...ROW, session: P.ENDED, signedOut: true }] });
  assert.equal(of(S.ACT)[0].props.accessibilityLabel, 'Sign in again');
  assert.match(spoken, /Access ended/);
  assert.ok(draw('page', { rows: [{ ...ROW, session: P.ENDED, busy: true, restoring: true }] }).texts.includes('Bringing it back…'));
});

test('a full account list is said on the project it has no room for', () => {
  const full = draw('page', { rows: [{ ...ROW, remembered: REMEMBERED.FULL }] });
  assert.match(full.spoken, /list of projects is full/);
  assert.ok(full.texts.some((text) => /list of projects is full/.test(text) && text.length <= 140));
  assert.doesNotMatch(draw('page').spoken, /full/);
});

test('beside other projects an offer waits under its own heading and is not read out', () => {
  const beside = draw('list', { open: null, offers: [OFFER] });
  assert.ok(beside.texts.includes('Bring back'));
  assert.doesNotMatch(beside.spoken, /one/);
  assert.match(draw('saved', { open: null, rows: [], offers: [OFFER] }).spoken, /one/);
});

test('an offer is forgotten after one question, which says for whom', () => {
  const at = (over) => draw('saved', { rows: [], open: null, offers: [OFFER], ...over });
  const resting = at();
  assert.deepEqual(resting.of(S.FORGET).map((node) => node.props.accessibilityLabel), ['Forget one at one.example.test']);
  resting.of(S.FORGET)[0].props.onPress();
  assert.deepEqual(resting.calls, [['askForget', 'k one']]);
  const asked = at({ forgetting: 'k one' });
  assert.match(asked.spoken, /Forget one at one\.example\.test for all your phones\? A phone that still has it keeps working, and can save it again\./);
  assert.ok(asked.texts.some((text) => /for all your phones/.test(text) && text.length <= 140));
  assert.equal(asked.of(S.FORGET).length + asked.of(S.RESTORE).length, 0);
  assert.match(asked.of(S.FORGET_CONFIRM)[0].props.accessibilityLabel, /one at one\.example\.test/);
  asked.of(S.FORGET_CONFIRM)[0].props.onPress();
  asked.of(S.FORGET_CANCEL)[0].props.onPress();
  assert.deepEqual(asked.calls, [['forget'], ['cancel']]);
  assert.ok(at({ offers: [{ ...OFFER, busy: true, leaving: true }] }).texts.includes('Forgetting it…'));
});

test('a project another saved one keeps from being saved says so, and the wrong one is forgotten there', () => {
  const wrong = { ...OFFER, id: ROW.id, conflict: true };
  const taken = draw('page', { rows: [{ ...ROW, remembered: REMEMBERED.TAKEN }], offers: [wrong, { ...OFFER, key: 'k two' }] });
  assert.match(taken.spoken, /can’t be saved to your account.*forget it/);
  assert.ok(taken.texts.some((text) => /can’t be saved/.test(text) && text.length <= 140));
  assert.ok(taken.texts.includes(ROW.host) && taken.texts.includes(wrong.host), 'the two are told apart by their address');
  assert.equal(taken.of(S.FORGET).length, 1, 'only the one of this name');
  assert.equal(taken.of(S.RESTORE).length, 0);
  taken.of(S.FORGET)[0].props.onPress();
  assert.deepEqual(taken.calls, [['askForget', 'k one']]);
  assert.match(draw('page', { offers: [wrong], forgetting: wrong.key }).spoken, /another project saved under this name.*for all your phones/);
  const home = draw('list', { open: null, offers: [wrong] });
  assert.equal(home.of(S.FORGET).length, 0);
  assert.equal(home.texts.includes('Bring back'), false);
});

const page = (connection, row = {}, onOpen) => draw('page', { rows: [{ ...ROW, ...row }] }, 'dark', { ...LIVE, ...connection }, onOpen);
const dataOf = (over) => ({ data: { ...DATA, ...over } });
const rowOf = (over) => page(dataOf({ runs: [{ ...RUN, ...over }] })).of(S.RUN)[0].props.accessibilityLabel;
const NOTHING_READ = { data: null, readAt: null };

test('a live run is one phrase: its title, repository, age, cost and stage', () => {
  assert.equal(rowOf({}), 'Add export to CSV, acme/web, 18 min, $1.85, Writing');
  assert.ok(page().texts.includes('acme/web · 18 min · $1.85'));
  assert.equal(rowOf({ title: null, spent: 0, stage: 'bootstrap', startedAt: NOW + MIN }), 'Run 1f2a, acme/web, under 1 min, $0, Starting');
  assert.equal(rowOf({ spent: null, startedAt: null, stage: 'merge_judge' }), 'Add export to CSV, acme/web, Merge judge');
  assert.match(rowOf({ stage: null, startedAt: NOW - 150 * MIN, spent: 2_000_000 }), /, 2 h, \$2, Running$/);
  assert.match(rowOf({ stage: 'constructor', startedAt: NOW - 3 * 24 * 60 * MIN }), /, 3 days, .*, Constructor$/);
});

test('a run that is stopped, silent or waiting never looks like one at work', () => {
  assert.match(rowOf({ halted: 'kill_switch', updatedAt: NOW - 9 * MIN }), /, 18 min, \$1\.85, Stopped$/);
  assert.match(rowOf({ updatedAt: NOW - 9 * MIN, waitingUntil: NOW + MIN }), /, last heard 9 min ago, .*, Gone quiet$/);
  assert.match(rowOf({ updatedAt: null }), /last heard 18 min ago/);
  assert.match(rowOf({ updatedAt: NOW - 3 * MIN }), /Writing$/);
  assert.match(rowOf({ waitingUntil: NOW + 12 * MIN }), /, resumes in 12 min, .*, Waiting$/);
  assert.match(rowOf({ waitingUntil: NOW - MIN }), /Writing$/);
});

test('a run is a control only once something opens it', () => {
  assert.equal(page().of(S.RUN)[0].type, View);
  const opened = [];
  const row = page({}, {}, (run) => opened.push(run)).of(S.RUN)[0];
  assert.equal(row.type, Pressable);
  row.props.onPress();
  assert.deepEqual(opened, [RUN]);
});

test('nothing is running is said only when that is known', () => {
  const says = (over, connection) => page({ ...dataOf(over), ...connection }).texts.join(' ');
  assert.match(says({ runs: [] }), /Running now Nothing is running\./);
  assert.match(says({ runs: [], skipped: 1 }), /Running now 1 run can’t be shown here\./);
  assert.match(says({ skipped: 2 }), /2 runs can’t be shown here\./);
  assert.match(says({ runs: [] }, { status: N.OFFLINE }), /Nothing was running\./);
  for (const text of [says({ runs: [], skipped: 1 }), says({ runs: null }, { status: N.NEEDS_UPDATE }), page({ ...NOTHING_READ, status: N.LOADING }).texts.join(' ')]) {
    assert.doesNotMatch(text, /Nothing (is|was) running/);
  }
});

test('the day’s spend is drawn against its cap, with a value a screen reader has', () => {
  const spend = (over) => {
    const { of, nodes } = page(dataOf(over));
    const { accessibilityLabel, accessibilityRole, accessibilityValue } = of(S.SPEND)[0].props;
    return [accessibilityLabel, accessibilityRole, accessibilityValue?.text, nodes.map(({ props }) => props.style?.width).find(Boolean)];
  };
  assert.deepEqual(spend({}), ['Spent $14.20 of $40', 'progressbar', '35% of the daily cap', '35.5%']);
  assert.deepEqual(spend({ countedUsd: 44 }), ['Spent $44 of $40', 'progressbar', '110% of the daily cap', '100%']);
  assert.deepEqual(spend({ countedUsd: 0, dailyCapUsd: 0 }), ['Spent $0 of $0', 'progressbar', '100% of the daily cap', '100%']);
  assert.deepEqual(spend({ dailyCapUsd: null }), ['Spent $14.20, no daily cap is set', undefined, undefined, undefined]);
  assert.deepEqual(spend({ countedUsd: null }), ['The spend couldn’t be read', undefined, undefined, undefined]);
});

test('the stop switch is announced, with who turned it on and why', () => {
  assert.equal(page().of(S.KILL).length, 0);
  const { of, texts, spoken } = page(dataOf({ kill: { on: true, by: 'dana@example.test', at: null, reason: 'Over budget' } }));
  assert.equal(of(S.KILL)[0].props.accessibilityLiveRegion, 'polite');
  assert.ok(texts.includes('dana@example.test: Over budget'));
  assert.match(spoken, /The stop switch is on/);
  const last = page({ ...dataOf({ kill: { on: true, by: null, at: null, reason: null } }), status: N.OFFLINE });
  assert.match(last.spoken, /The stop switch was on at the last check/);
  assert.equal(last.texts.some((text) => /switch is on/.test(text)), false);
});

test('each state of the connection has its own words, and only a fresh answer looks live', () => {
  const cases = [
    [N.LOADING, NOTHING_READ, /Reading the project/, []],
    [N.LIVE, {}, /State Connected/, []],
    [N.OFFLINE, {}, /didn’t answer\. Check your connection/, []],
    [N.OFFLINE, NOTHING_READ, /didn’t answer\. Check your connection/, []],
    [N.NEEDS_UPDATE, dataOf({ runs: null }), /Someone needs to run “fugaro update” on a computer/, []],
    [N.UNREACHABLE, {}, /isn’t working right now/, []],
    [N.LOCKED, {}, /Unlock the phone/, []],
    [N.REVOKED, NOTHING_READ, /was removed from the project/, ['Bring it back']],
    [N.MOBILE_OFF, NOTHING_READ, /turned off for this project/, ['Try again']],
    [N.RENEW, NOTHING_READ, /no longer connected/, ['Bring it back']],
  ];
  assert.deepEqual(new Set(cases.map(([status]) => status)), new Set(Object.values(N)));
  for (const [status, held, words, actions] of cases) {
    const { of, texts, spoken } = page({ status, ...held });
    assert.match(texts.join(' '), words, status);
    assert.deepEqual(of(S.ACT).map((node) => node.props.accessibilityLabel), actions, status);
    const fresh = [N.LIVE, N.NEEDS_UPDATE].includes(status);
    assert.equal(texts.includes('Today'), fresh, status);
    assert.equal(texts.includes('These figures are under 1 min old.'), !fresh && held !== NOTHING_READ, status);
    assert.equal(of(S.SPEND).length, held === NOTHING_READ ? 0 : 1, status);
    for (const said of of(S.STATUS)) assert.ok(spoken.includes(said.children[0]), status);
    for (const text of texts) assert.ok(text.length <= 140, text);
  }
});

test('old figures say how old they are, and ageing alone announces nothing', () => {
  const at = (minutes, status = N.OFFLINE) => page({ status, readAt: NOW - minutes * MIN });
  const old = at(12);
  assert.ok(old.texts.includes('These figures are 12 min old.'));
  assert.ok(old.texts.includes('Running at the last check'));
  assert.ok(old.texts.includes('Spend at the last check'));
  assert.equal(old.texts.includes('Running now'), false);
  assert.equal(old.of(S.RUN)[0].children.at(-1).props.style[1].color, paletteOf('dark').muted);
  const later = at(13);
  assert.equal(later.spoken, old.spoken);
  assert.deepEqual(later.of(S.STATUS).map(({ children }) => children), old.of(S.STATUS).map(({ children }) => children));
  // What a phone shows as it comes back to the front, before the project has answered.
  const back = at(12, N.LIVE);
  assert.ok(back.texts.includes('Checking…') && back.texts.includes('Running at the last check'));
});

test('a row that knows its access ended is believed over its connection', () => {
  for (const session of [P.ENDED, P.MOBILE_OFF, P.DAMAGED]) {
    const { of, spoken } = page({}, { session });
    assert.equal(of(S.RUN).length + of(S.SPEND).length, 0, session);
    assert.doesNotMatch(spoken, /Connected/);
  }
  assert.match(page({ ...NOTHING_READ, status: N.RENEW }, { session: P.ENDED }).spoken, /Access ended/);
  assert.ok(page({}, { session: P.NO_ANSWER }).texts.includes('Connected'), 'the connection is the newer word');
  assert.deepEqual(page({}, { signedOut: true }).of(S.ACT).map((node) => node.props.accessibilityLabel), ['Sign in again']);
});

test('what the connection found ended is brought back, after a sign-in where one is needed', () => {
  const ended = page({ ...NOTHING_READ, status: N.REVOKED });
  ended.of(S.ACT)[0].props.onPress();
  const off = page({ ...NOTHING_READ, status: N.MOBILE_OFF });
  off.of(S.ACT)[0].props.onPress();
  assert.deepEqual([ended.calls, off.calls], [[['act', true]], [['act', false]]]);
  assert.equal(page({ ...NOTHING_READ, status: N.RENEW }, { signedOut: true }).of(S.ACT)[0].props.accessibilityLabel, 'Sign in again');
});
