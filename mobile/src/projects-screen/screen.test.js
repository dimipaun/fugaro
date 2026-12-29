// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects' trees, over fake primitives as every screen test here.

import assert from 'node:assert/strict';
import test from 'node:test';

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

const ROW = { id: 'fugaro-example', role: 'operator', account: 'dana@example.test', signedOut: false, session: P.OK, busy: false };
const STATE = { status: 'ready', rows: [ROW], lost: false, offline: false, open: ROW.id, confirming: false, notice: null };

function draw(tree, over = {}, scheme = 'dark') {
  const calls = [];
  const projects = Object.fromEntries(['open', 'close', 'act', 'askRemove', 'confirm', 'cancel', 'refresh'].map((name) => [name, (...args) => calls.push([name, ...args])]));
  const screen = createProjectsScreen({ React, View, Text, Pressable, ScrollView, projects });
  const state = { ...STATE, ...over };
  const nodes = walk(screen[tree](state, scheme));
  return {
    calls,
    nodes,
    spoken: screen.spoken(state),
    of: (name) => nodes.filter((node) => node.props.type === name),
    texts: nodes.filter((node) => node.type === Text).flatMap((node) => node.children),
  };
}

test('a row says the project, the role, the account and the state, and opens it', () => {
  const { of, calls } = draw('home', { rows: [ROW, { ...ROW, id: 'other', role: null, account: null }] });
  const rows = of(S.ROW);
  assert.deepEqual(rows.map((row) => row.props.accessibilityLabel), [
    'fugaro-example, operator · dana@example.test, Connected',
    'other, Not signed in on this phone, Connected',
  ]);
  rows[1].props.onPress();
  assert.deepEqual(calls, [['open', 'other']]);
  assert.equal(draw('home', { rows: [] }).nodes.length, 0, 'a phone with nothing paired shows no list');
});

test('every state has a word and at most one action, and can be removed', () => {
  const acts = { [P.SIGNED_OUT]: 'Sign in again', [P.MOBILE_OFF]: 'Try again', [P.NO_ANSWER]: 'Try again', [P.UNAVAILABLE]: 'Try again', [P.LOCKED]: 'Try again' };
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
  assert.match(asked.spoken, /asked to end this phone’s access/);
  for (const name of [S.CONFIRM, S.CANCEL, S.BACK]) asked.of(name)[0].props.onPress();
  assert.deepEqual(asked.calls, [['confirm'], ['cancel'], ['close']]);
  assert.equal(asked.of(S.REMOVE).length, 0);
  const busy = draw('page', { rows: [{ ...ROW, session: P.NO_ANSWER, busy: true }] });
  assert.equal(busy.of(S.REMOVE).length + busy.of(S.ACT).length, 0);
});

test('offline, unreadable, damaged and a notice are announced, on the list and on the page', () => {
  for (const over of [{ offline: true }, { lost: true }, { notice: 'N' }]) {
    for (const tree of ['home', 'page']) {
      const said = draw(tree, over).of(S.STATUS);
      assert.equal(said.length, 1);
      assert.equal(said[0].props.accessibilityLiveRegion, 'polite');
    }
  }
  const unreadable = draw('home', { status: 'unreadable', rows: [], open: null });
  unreadable.of(S.RETRY)[0].props.onPress();
  assert.deepEqual(unreadable.calls, [['refresh']]);
  assert.match(unreadable.spoken, /Unlock the phone/);
});

test('light and dark differ in colour alone', () => {
  const [dark, light] = ['dark', 'light'].map((scheme) => draw('page', {}, scheme));
  assert.deepEqual(dark.texts, light.texts);
  assert.notDeepEqual(dark.of(S.ROOT)[0].props.style, light.of(S.ROOT)[0].props.style);
});
