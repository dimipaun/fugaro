// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects' trees, over fake primitives as every screen test here.

import assert from 'node:assert/strict';
import test from 'node:test';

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

function draw(tree, over = {}, scheme = 'dark') {
  const calls = [];
  const projects = Object.fromEntries(['open', 'close', 'act', 'askRemove', 'confirm', 'cancel', 'refresh', 'restore', 'restoreAll', 'askForget', 'forget'].map((name) => [name, (...args) => calls.push([name, ...args])]));
  const screen = createProjectsScreen({ React, View, Text, Pressable, ScrollView, projects });
  const state = { ...STATE, ...over };
  const nodes = walk(screen[tree](state, scheme, { onMenu: () => calls.push(['menu']), onPair: over.camera === false ? null : () => calls.push(['pair']) }));
  return {
    calls,
    nodes,
    spoken: screen.spoken(state),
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
  const acts = { [P.ENDED]: 'Bring it back', [P.SIGNED_OUT]: 'Sign in again', [P.MOBILE_OFF]: 'Try again', [P.NO_ANSWER]: 'Try again', [P.UNAVAILABLE]: 'Try again', [P.LOCKED]: 'Try again' };
  for (const session of Object.values(P)) {
    const { of, texts, spoken } = draw('page', { rows: [{ ...ROW, session }] });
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
      assert.equal(said.length, 1);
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
