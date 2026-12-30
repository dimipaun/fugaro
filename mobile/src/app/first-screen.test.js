// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The first screen (owner ruling of 2026-10-19): whatever else it says, the demo
// is on it, visible and one tap away, once the phone was read.

import assert from 'node:assert/strict';
import test from 'node:test';

import { TRY_DEMO } from '../demo/index.js';
import { PRIMITIVES, renderer, textsOf } from './fake.js';
import { APP_TITLE, FIRST_SCREEN as S, INVITED, LEAD, NO_INSTALLATION, createFirstScreen } from './first-screen.js';

function draw(over = {}) {
  const calls = [];
  const { React, draw: drawn } = renderer();
  const first = createFirstScreen({ ...PRIMITIVES, React, onTryDemo: () => calls.push('demo') });
  const nodes = drawn(() => first({ scheme: 'dark', onMenu: () => calls.push('menu'), onScan: () => calls.push('scan'), ...over }));
  return { calls, texts: textsOf(nodes), of: (type) => nodes.filter((node) => node.props.type === type) };
}

test('it reads as the approved drawing, and each control does what it says', () => {
  const { texts, of, calls } = draw();
  assert.deepEqual(texts, ['⋯', APP_TITLE, LEAD, 'Scan a code', TRY_DEMO, INVITED]);
  for (const type of [S.MENU, S.SCAN, S.TRY_DEMO]) of(type)[0].props.onPress();
  assert.deepEqual(calls, ['menu', 'scan', 'demo']);
});

test('the demo is offered in every state of a phone that was read', () => {
  const saved = { type: PRIMITIVES.View, props: { type: 'saved' } };
  for (const over of [{}, { onScan: null }, { canPair: false, onScan: null }, { saved }, { saved, unreadable: true }]) {
    const { of, calls } = draw(over);
    of(S.TRY_DEMO)[0].props.onPress();
    assert.deepEqual(calls, ['demo'], JSON.stringify(over));
  }
});

test('a build that cannot pair says so and offers nothing it cannot do', () => {
  assert.deepEqual(draw({ canPair: false, onScan: null }).texts, ['⋯', APP_TITLE, NO_INSTALLATION, TRY_DEMO]);
});

test('nothing is claimed of a phone that was not read', () => {
  assert.deepEqual(draw({ loading: true }).texts, ['⋯', APP_TITLE]);
  assert.equal(draw({ unreadable: true }).texts.includes(LEAD), false);
});

test('a screen with no way into the demo is refused', () => {
  assert.throws(() => createFirstScreen({ ...PRIMITIVES, React: renderer().React }), /demo control/);
});
