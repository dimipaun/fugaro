// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The email and password screen's tree, over fake primitives as every screen test here.

import assert from 'node:assert/strict';
import test from 'node:test';

import { NOTICES, PASSWORD_SCREEN as S, STEPS, createPasswordScreen } from './index.js';

const React = { createElement: (type, props, ...children) => ({ type, props: props ?? {}, children: children.flat() }) };
const View = () => {};
const Text = () => {};
const TextInput = () => {};
const Pressable = () => {};
const ScrollView = () => {};

function walk(node, found = []) {
  if (node === null || typeof node !== 'object') return found;
  found.push(node);
  for (const child of node.children) walk(child, found);
  return found;
}

function draw(over = {}) {
  const calls = [];
  const names = ['setEmail', 'setPassword', 'go', 'submit', 'resend', 'recheck', 'close'];
  const signIn = Object.fromEntries(names.map((name) => [name, (...args) => calls.push([name, ...args])]));
  const screen = createPasswordScreen({ React, View, Text, TextInput, Pressable, ScrollView, signIn });
  const nodes = walk(screen({ step: STEPS.SIGN_IN, again: false, email: 'dana@example.com', password: '', busy: false, notice: null, ...over }));
  return {
    calls,
    nodes,
    of: (name) => nodes.find((node) => node.props.type === name),
    texts: nodes.filter((node) => node.type === Text).flatMap((node) => node.children),
  };
}

const steps = Object.values(STEPS);

test('each step reads as its own form', () => {
  assert.deepEqual(draw().texts, ['‹', 'Sign in with email', 'Email', 'Password', 'Sign in', 'Forgot the password?', 'Create an account']);
  assert.deepEqual(draw({ step: STEPS.CREATE }).texts, ['‹', 'Create an account', 'Email', 'Password', 'Create account', 'Back to sign-in']);
  assert.deepEqual(draw({ step: STEPS.RESET }).texts, ['‹', 'Reset the password', 'Email', 'Send reset mail', 'Back to sign-in']);
  assert.deepEqual(draw({ step: STEPS.CONFIRM }).texts, [
    '‹', 'Confirm your address',
    'Only a confirmed address can pair with a project.',
    'Open the link in the mail to dana@example.com, then come back here.',
    'I’ve confirmed it', 'Send the mail again', 'Back to sign-in',
  ]);
});

test('each control calls the operation it names', () => {
  const form = draw();
  for (const name of [S.BACK, S.SUBMIT, S.RESET, S.CREATE]) form.of(name).props.onPress();
  form.of(S.EMAIL).props.onChangeText('a');
  form.of(S.PASSWORD).props.onChangeText('b');
  form.of(S.PASSWORD).props.onSubmitEditing();
  assert.deepEqual(form.calls, [['close'], ['submit'], ['go', STEPS.RESET], ['go', STEPS.CREATE], ['setEmail', 'a'], ['setPassword', 'b'], ['submit']]);
  const confirm = draw({ step: STEPS.CONFIRM });
  for (const name of [S.RECHECK, S.RESEND, S.SIGN_IN]) confirm.of(name).props.onPress();
  assert.deepEqual(confirm.calls, [['recheck'], ['resend'], ['go', STEPS.SIGN_IN]]);
});

test('the fields ask for the right keyboard, autofill and secure entry', () => {
  for (const [step, autoComplete, textContentType] of [[STEPS.SIGN_IN, 'current-password', 'password'], [STEPS.CREATE, 'new-password', 'newPassword']]) {
    const { of } = draw({ step });
    const email = of(S.EMAIL).props;
    const password = of(S.PASSWORD).props;
    assert.deepEqual([email.keyboardType, email.autoComplete, email.textContentType], ['email-address', 'email', 'username']);
    assert.deepEqual([password.secureTextEntry, password.autoComplete, password.textContentType], [true, autoComplete, textContentType]);
    for (const props of [email, password]) {
      assert.deepEqual([props.autoCapitalize, props.autoCorrect, props.spellCheck], ['none', false, false]);
    }
  }
});

test('“next” on the email keyboard moves to the password', () => {
  const { of, calls } = draw();
  let focused = 0;
  of(S.PASSWORD).props.ref.current = { focus: () => { focused += 1; } };
  assert.equal(of(S.EMAIL).props.returnKeyType, 'next');
  of(S.EMAIL).props.onSubmitEditing();
  assert.equal(focused, 1);
  assert.deepEqual(calls, []);
});

test('every control and field is labelled, and every string is inside a Text', () => {
  for (const step of steps) {
    for (const node of draw({ step }).nodes) {
      if (node.type === Pressable) assert.equal(node.props.accessibilityRole, 'button');
      if (node.type === Pressable || node.type === TextInput) assert.ok(node.props.accessibilityLabel);
      if (node.type !== Text) assert.equal(node.children.some((one) => typeof one === 'string'), false);
    }
  }
});

test('the status is announced, and while it works only back is live', () => {
  const status = draw({ notice: NOTICES.OFFLINE }).of(S.STATUS);
  assert.deepEqual([status.props.accessibilityRole, status.props.accessibilityLiveRegion, status.children[0]], ['alert', 'polite', NOTICES.OFFLINE]);
  assert.equal(draw().of(S.STATUS), undefined);
  for (const step of steps) {
    const { nodes, of } = draw({ step, busy: true });
    assert.equal(of(S.STATUS).children[0], 'One moment…');
    assert.deepEqual(nodes.filter((node) => node.type === Pressable && node.props.disabled !== true).map((node) => node.props.type), [S.BACK]);
    assert.equal(nodes.some((node) => node.type === TextInput && node.props.editable), false);
  }
});

test('signing in again fixes the address and offers no new account', () => {
  const { of } = draw({ again: true });
  assert.equal(of(S.EMAIL).props.editable, false);
  assert.equal(of(S.CREATE), undefined);
});

test('missing wiring is refused at construction', () => {
  assert.throws(() => createPasswordScreen({ React, View, Text, TextInput, Pressable, ScrollView }), TypeError);
});
