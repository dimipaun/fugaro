// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pairing screens' trees, over fake primitives as every screen test here.

import assert from 'node:assert/strict';
import test from 'node:test';

import { ACTIONS, PAIRING_SCREEN as S, STEPS, createPairingScreen } from './index.js';

const React = { createElement: (type, props, ...children) => ({ type, props: props ?? {}, children: children.flat() }) };
const View = () => {};
const Text = () => {};
const Pressable = () => {};
const ScrollView = () => {};
const Camera = () => {};

function walk(node, found = []) {
  if (node === null || typeof node !== 'object') return found;
  found.push(node);
  for (const child of node.children) walk(child, found);
  return found;
}

const INVITE = { email: 'dana@example.test', host: 'mobile.example.test', pairsAtOnce: false };
const STATE = { step: STEPS.HOME, invite: INVITE, held: [], found: null, refusal: null, paired: null, sent: false, notice: null };
const FOUND = { projectId: 'fugaro-example', role: 'operator', expiresAt: 0 };
const REFUSAL = { title: 'T', body: 'B', action: ACTIONS.RETRY };

function draw(tree, { canScan = true, scheme = 'dark', ...over } = {}) {
  const calls = [];
  const names = ['scan', 'scanned', 'cameraFailed', 'openSettings', 'openAccounts', 'proceed', 'addAccount', 'accept', 'act', 'back'];
  const pairing = { canScan, ...Object.fromEntries(names.map((name) => [name, (...args) => calls.push([name, ...args])])) };
  const screen = createPairingScreen({ React, View, Text, Pressable, ScrollView, pairing, Camera });
  const nodes = walk(tree === 'home' ? screen.home(scheme) : screen.page({ ...STATE, ...over }, scheme));
  return {
    calls,
    nodes,
    of: (name) => nodes.filter((node) => node.props.type === name),
    texts: nodes.filter((node) => node.type === Text).flatMap((node) => node.children),
  };
}

const PAGES = [
  [{ step: STEPS.SCAN }, []],
  [{ step: STEPS.CAMERA_OFF }, [[S.SETTINGS, 'openSettings'], [S.SCAN, 'scan']]],
  [{ step: STEPS.CAMERA_FAILED }, [[S.SCAN, 'scan']]],
  [{ step: STEPS.OFFER }, [[S.PROCEED, 'proceed']]],
  [{ step: STEPS.ACCOUNT, held: ['lee@example.test'] }, [[S.ADD, 'addAccount']]],
  [{ step: STEPS.CHECKING }, []],
  [{ step: STEPS.ACCEPT, found: FOUND }, [[S.ACCEPT, 'accept']]],
  [{ step: STEPS.REFUSED, refusal: REFUSAL }, [[S.ACT, 'act']]],
  [{ step: STEPS.REFUSED, refusal: { ...REFUSAL, action: null } }, [[S.DONE, 'back']]],
  [{ step: STEPS.PAIRED, paired: { projectId: 'fugaro-example', saved: true } }, [[S.DONE, 'back']]],
];

test('every page has a title, its own controls and a way back', () => {
  for (const [over, controls] of PAGES) {
    const { calls, of } = draw('page', over);
    assert.ok(of(S.TITLE)[0].children[0], over.step);
    for (const [name] of controls) of(name)[0].props.onPress();
    of(S.BACK)[0].props.onPress();
    assert.deepEqual(calls, [...controls.map(([, call]) => [call]), ['back']], over.step);
  }
  assert.equal(draw('page', { step: STEPS.PAIRING }).of(S.CANCEL).length, 1, 'nothing has left yet');
  const pairing = draw('page', { step: STEPS.PAIRING, sent: true });
  assert.equal(pairing.nodes.filter((node) => node.type === Pressable).length, 0, 'nothing to press while it pairs');
});

test('what iOS is told to speak is the page’s title and status, and nothing off the page', () => {
  const { spoken } = createPairingScreen({ React, View, Text, Pressable, ScrollView, pairing: {}, Camera });
  assert.equal(spoken(STATE), '');
  assert.equal(spoken({ ...STATE, step: STEPS.REFUSED, refusal: REFUSAL, notice: 'N' }), 'N. T. B');
  for (const [over] of PAGES) assert.notEqual(spoken({ ...STATE, ...over }), '', over.step);
});

test('the offer shows the address and the host, and the accept page what is accepted', () => {
  const offer = draw('page', { step: STEPS.OFFER }).texts;
  assert.ok(offer.includes(INVITE.email) && offer.includes(INVITE.host));
  assert.ok(offer.includes('Continue'));
  assert.ok(draw('page', { step: STEPS.OFFER, invite: { ...INVITE, pairsAtOnce: true } }).texts.includes('Pair this phone'));
  const accept = draw('page', { step: STEPS.ACCEPT, found: FOUND }).texts;
  for (const shown of ['fugaro-example', 'operator', INVITE.email, INVITE.host]) assert.ok(accept.includes(shown), shown);
  assert.ok(accept.some((text) => /19(70|69)/.test(text)), 'the expiry');
});

test('the wrong account’s page names the one needed and the ones held', () => {
  const { texts } = draw('page', { step: STEPS.ACCOUNT, held: ['lee@example.test'] });
  assert.ok(texts.includes('This invitation needs dana@example.test, which isn’t signed in on this phone.'));
  assert.ok(texts.includes('Signed in: lee@example.test.'));
});

test('a scan is offered only by a build with a camera, whose codes reach the controller', () => {
  assert.equal(draw('home').of(S.SCAN).length, 1);
  assert.equal(draw('home', { canScan: false }).of(S.SCAN).length, 0);
  const { nodes, calls } = draw('page', { step: STEPS.SCAN });
  const { props } = nodes.find((node) => node.type === Camera);
  props.onCode('text');
  props.onFail();
  assert.deepEqual(calls, [['scanned', 'text'], ['cameraFailed']]);
});

test('what changes is announced, every control is a labelled button, in light and dark', () => {
  for (const scheme of ['light', 'dark']) {
    for (const [over] of PAGES) {
      const { nodes, of } = draw('page', { ...over, scheme });
      for (const node of nodes) {
        if (node.type === Pressable) {
          assert.equal(node.props.accessibilityRole, 'button');
          assert.ok(node.props.accessibilityLabel);
        }
        if (node.type !== Text) assert.equal(node.children.some((one) => typeof one === 'string'), false);
      }
      for (const status of of(S.STATUS)) assert.equal(status.props.accessibilityLiveRegion, 'polite');
    }
    assert.equal(draw('page', { step: STEPS.REFUSED, refusal: REFUSAL, scheme }).of(S.STATUS).length, 1);
  }
  const page = (scheme) => draw('page', { step: STEPS.OFFER, scheme }).of(S.ROOT)[0].props.style[1].backgroundColor;
  assert.notEqual(page('light'), page('dark'));
});
