// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The demo's screen, over the real controller, entered and confirmed: a state
// made by hand would pass as well on a screen that drew a picture.

import assert from 'node:assert/strict';
import test from 'node:test';

import { PRIMITIVES, renderer, textsOf } from '../app/fake.js';
import { createPage } from '../app/page.js';
import { createDemoMode } from './index.js';
import { DEMO_DESTRUCTIVE, DEMO_JOBS } from './sample.js';
import { DEMO_SCREEN as S, NOT_CANCELLED, createDemoScreen } from './screen.js';

async function enter(change = (state) => state) {
  const { React, draw } = renderer();
  const demo = createDemoMode();
  await demo.enter();
  const world = { back: null, left: 0, demo };
  const native = {
    ...PRIMITIVES,
    AccessibilityInfo: {},
    BackHandler: { addEventListener: (event, listener) => {
      world.back = listener;
      return { remove() {} };
    } },
    Platform: { OS: 'android' },
  };
  const { Page } = createPage({ ...native, React });
  const Demo = createDemoScreen({ ...native, React, Page, onConfirm: () => demo.confirm(), onLeave: () => { world.left += 1; } });
  const nodes = () => draw(() => React.createElement(Demo, { state: change(demo.state()), scheme: 'dark' }));
  world.of = (type) => nodes().filter((node) => node.props.type === type);
  world.press = (type) => world.of(type)[0].props.onPress();
  world.texts = () => textsOf(nodes());
  return world;
}

const LIST = [
  'demo-repo',
  'Waiting for you', 'Cancel “Docs refactor”?', 'It’s still running in demo-repo',
  'Running', 'Docs refactor', 'demo-repo', 'Running',
  'Finished today', 'Nightly tests', 'demo-repo', 'Done', 'Release notes', 'demo-notes', 'Failed',
];

test('the project reads as the approved drawing, in words and with no id', async () => {
  const world = await enter();
  assert.deepEqual(world.texts(), LIST);
  assert.equal(world.texts().some((text) => /demo-run|:|\[/.test(text)), false);
  world.back();
  assert.equal(world.left, 1, 'the phone’s back control leaves the demo');
});

test('cancelling is asked about first, names what the machine resolved, and can be left', async () => {
  const world = await enter();
  const target = DEMO_JOBS.find(({ runId }) => runId === world.demo.state().destructive.target.runId);
  world.press(S.WAITING);
  assert.deepEqual(world.texts(), [
    '‹', 'Confirm', `Cancel “${target.title}”?`,
    `The run stops now, in ${target.repo}. Work it already pushed stays on its branch.`,
    'Cancel the run', 'Keep it running',
  ]);
  for (const leave of [() => world.press(S.KEEP), () => world.press(S.BACK), () => world.back()]) {
    leave();
    assert.deepEqual(world.texts(), LIST);
    world.press(S.WAITING);
    assert.ok(world.texts().includes('Confirm'));
  }
  assert.equal(world.demo.state().destructive.confirmed, null);

  await world.press(S.CONFIRM);
  assert.equal(world.demo.state().destructive.confirmed.verb, DEMO_DESTRUCTIVE.verb);
  assert.deepEqual(world.texts(), [
    'demo-repo', '“Docs refactor” was cancelled.',
    'Waiting for you', 'Nothing is waiting for you.',
    'Running', 'Nothing is running.',
    'Finished today', 'Docs refactor', 'demo-repo', 'Cancelled', 'Nightly tests', 'demo-repo', 'Done', 'Release notes', 'demo-notes', 'Failed',
  ]);
  await world.demo.confirm();
  assert.ok(world.texts().includes('Cancelled'), 'a second tap is refused, and the first one still counts');
});

test('a refused confirmation says so, and stays on the page', async () => {
  const world = await enter((state) => ({ ...state, destructive: { ...state.destructive, refusal: { code: 'c', field: 'f' } } }));
  world.press(S.WAITING);
  assert.ok(world.texts().includes(NOT_CANCELLED));
  assert.equal(world.of(S.CONFIRM).length, 1);
});

test('a demo with no command waiting still draws', async () => {
  const world = await enter((state) => ({ ...state, destructive: null }));
  assert.ok(world.texts().includes('Nothing is waiting for you.'));
  assert.equal(world.of(S.WAITING).length, 0);
});
