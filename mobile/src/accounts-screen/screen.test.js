// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The accounts screen's tree, over fake primitives as every screen test here.

import assert from 'node:assert/strict';
import test from 'node:test';

import { ACCOUNT_STATES, ACCOUNTS_SCREEN as S, createAccountsScreen } from './index.js';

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

const ROWS = [
  { id: 'g', title: 'dana@example.com', provider: 'Google', projects: 2, state: ACCOUNT_STATES.OK, busy: false, deletable: false },
  { id: 'm', title: 'dana@work.example', provider: 'Microsoft', projects: 0, state: ACCOUNT_STATES.SIGN_IN_AGAIN, busy: false },
  { id: 'a', title: 'Hidden Apple address', provider: 'Apple', projects: 0, state: ACCOUNT_STATES.CANNOT_PAIR, busy: false },
];
const OWN = { id: 'p', title: 'sam@example.com', provider: 'Email', projects: 0, state: ACCOUNT_STATES.OK, busy: false, deletable: true };
const PAGE = 'Without the app, delete an account at https://join.fugaro.dev/delete-account/';

function draw(over = {}) {
  const calls = [];
  const names = ['refresh', 'add', 'signInAgain', 'askRemove', 'askDelete', 'askSignOut', 'confirm', 'cancel'];
  const accounts = Object.fromEntries(names.map((name) => [name, (...args) => calls.push([name, ...args])]));
  const screen = createAccountsScreen({ React, View, Text, Pressable, ScrollView, accounts, onBack: () => calls.push(['back']) });
  const nodes = walk(screen({ status: 'ready', rows: ROWS, confirming: null, signingOut: false, deleting: null, notice: null, unconfirmed: [], ...over }));
  return {
    calls,
    nodes,
    of: (name) => nodes.filter((node) => node.props.type === name),
    texts: nodes.filter((node) => node.type === Text).flatMap((node) => node.children).filter((one) => typeof one === 'string'),
  };
}

test('the rows and the two controls read as the approved mock-up', () => {
  const { texts } = draw();
  assert.deepEqual(texts, [
    '‹', 'Accounts',
    'dana@example.com', 'Google · 2 projects', 'Remove',
    'dana@work.example', 'Microsoft', 'Sign in again', 'Remove',
    'Hidden Apple address', 'Apple', 'Can’t pair', 'Remove',
    'Add an account', 'Sign out everywhere', PAGE,
  ]);
  assert.ok(draw({ rows: [{ ...ROWS[0], projects: 1 }] }).texts.includes('Google · 1 project'));
});

test('each control calls the operation it names', () => {
  const { calls, of } = draw();
  for (const name of [S.BACK, S.SIGN_IN_AGAIN, S.REMOVE, S.ADD, S.SIGN_OUT]) of(name)[0].props.onPress();
  assert.deepEqual(calls, [['back'], ['signInAgain', 'm'], ['askRemove', 'g'], ['add'], ['askSignOut']]);
});

test('every control is a labelled button, and every string is inside a Text', () => {
  for (const over of [{}, { confirming: { what: 'remove', id: 'g' } }, { confirming: { what: 'sign-out' } }, { status: 'unreadable' }]) {
    const { nodes } = draw(over);
    for (const node of nodes) {
      if (node.type === Pressable) {
        assert.equal(node.props.accessibilityRole, 'button');
        assert.ok(node.props.accessibilityLabel);
      }
      if (node.type !== Text) assert.equal(node.children.some((one) => typeof one === 'string'), false);
    }
  }
  assert.deepEqual(draw().of(S.REMOVE).map((one) => one.props.accessibilityLabel)[0], 'Remove dana@example.com');
});

test('a destructive press asks first, and says what it will and will not end', () => {
  const removing = draw({ confirming: { what: 'remove', id: 'g' } });
  assert.match(removing.of(S.QUESTION)[0].children[0], /projects stay paired/);
  removing.of(S.CONFIRM)[0].props.onPress();
  removing.of(S.CANCEL)[0].props.onPress();
  assert.deepEqual(removing.calls, [['confirm'], ['cancel']]);

  const leaving = draw({ confirming: { what: 'sign-out' } });
  assert.match(leaving.of(S.QUESTION)[0].children[0], /Other phones stay signed in/);
  assert.equal(leaving.of(S.SIGN_OUT).length, 0);
});

test('a project that did not confirm the sign-out is named, with what to do', () => {
  const { of } = draw({ rows: [], unconfirmed: ['acme-prod', 'acme-staging'] });
  assert.match(of(S.UNCONFIRMED)[0].children[0], /acme-prod, acme-staging.*admin/);
});

test('while it signs out, every control but back is off', () => {
  const { nodes } = draw({ signingOut: true });
  const live = nodes.filter((node) => node.type === Pressable && node.props.disabled !== true);
  assert.deepEqual(live.map((node) => node.props.type), [S.BACK]);
});

test('a screen reader is told which control is at work, and why an account can’t pair', () => {
  const busyIn = (over) => draw({ rows: [...ROWS, OWN], ...over }).nodes.filter((node) => node.props.accessibilityState?.busy).map((node) => [node.props.type, node.props.accessibilityLabel]);
  assert.deepEqual(busyIn({}), []);
  assert.deepEqual(busyIn({ signingOut: true }), [[S.SIGN_OUT, 'Signing out…']]);
  assert.deepEqual(busyIn({ deleting: 'p' }), [[S.DELETE, 'Delete the account sam@example.com']]);
  assert.deepEqual(busyIn({ rows: [{ ...ROWS[0], busy: true }, ROWS[1]] }), [[S.REMOVE, 'Remove dana@example.com']]);
  const cannot = draw().nodes.find((node) => node.type === Text && node.children[0] === 'Can’t pair');
  assert.match(cannot.props.accessibilityLabel, /^Can’t pair: .*email address/);
});

test('an unreadable list and an empty one read differently', () => {
  const unreadable = draw({ status: 'unreadable', rows: [] });
  unreadable.of(S.RETRY)[0].props.onPress();
  assert.deepEqual(unreadable.calls, [['refresh']]);
  assert.equal(unreadable.of(S.EMPTY).length, 0);
  assert.equal(draw({ rows: [] }).of(S.EMPTY).length, 1);
});

test('an account of this app’s own can be deleted, after one question that says what goes and what stays', () => {
  const { of, calls } = draw({ rows: [...ROWS, OWN] });
  assert.equal(of(S.DELETE).length, 1, 'no other sign-in is offered a deletion');
  of(S.DELETE)[0].props.onPress();
  assert.deepEqual(calls, [['askDelete', 'p']]);

  const asked = draw({ rows: [OWN], confirming: { what: 'delete', id: 'p' } });
  const [sentence] = asked.of(S.QUESTION)[0].children;
  assert.match(sentence, /sam@example\.com and its saved project list for good/);
  assert.match(sentence, /keeps its records of you until its admin removes you/);
  assert.equal(asked.of(S.DELETE).length, 0);
  asked.of(S.CONFIRM)[0].props.onPress();
  assert.deepEqual(asked.calls, [['confirm']]);
});

test('while an account is deleted, every control but back is off', () => {
  const { nodes, texts } = draw({ rows: [...ROWS, OWN], deleting: 'p' });
  assert.deepEqual(nodes.filter((node) => node.type === Pressable && node.props.disabled !== true).map((node) => node.props.type), [S.BACK]);
  assert.ok(texts.includes('Deleting…'));
});

test('missing wiring is refused at construction', () => {
  assert.throws(() => createAccountsScreen({ React, View, Text, Pressable, ScrollView }), TypeError);
});
