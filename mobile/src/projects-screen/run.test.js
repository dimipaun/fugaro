// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// One run's page, over a small renderer.

import assert from 'node:assert/strict';
import test from 'node:test';

import { PRIMITIVES, bareStrings, renderer, textsOf } from '../app/fake.js';
import { createPage } from '../app/page.js';
import { paletteOf } from '../kit/index.js';
import { ACTION_ANSWERS } from '../../../shared/mailbox-answers/index.js';
import { RUN_SCREEN as S, createRunPage, pullOf } from './run.js';

const NOW = 1_764_000_000_000;
const MIN = 60_000;
const PULL = 'https://github.com/acme/web/pull/412';
const RUN = {
  slug: 'acme-web', run: '20261229-120000-1f2a', repo: 'acme/web', title: 'Add export to CSV', stage: 'review', round: 2, action: 'Running the tests',
  spent: 1_850_000, prUrl: PULL, requestedBy: 'dana@example.test', startedAt: NOW - 18 * MIN, updatedAt: NOW, halted: null, waitingUntil: null,
};
const READY = { may: true, canSign: true, computer: 'listening', sent: null };
const OTHER = { ...RUN, run: '20261229-110000-9c0d', title: 'Another' };

function build({ scheme = 'dark', openUrl = async () => {} } = {}) {
  const { React, draw } = renderer();
  const world = { spoken: [], opened: [], confirmed: [], retried: [], backs: 0, cancel: READY };
  const parts = {
    ...PRIMITIVES,
    React,
    AccessibilityInfo: { announceForAccessibility: (text) => world.spoken.push(text) },
    BackHandler: { addEventListener: () => ({ remove() {} }) },
    Platform: { OS: 'ios' },
  };
  const RunPage = createRunPage({ ...parts, Page: createPage(parts).Page, openUrl: (url) => {
    world.opened.push(url);
    return openUrl(url);
  } });
  /** Draw `runs`, read `ago` before now. */
  world.draw = (runs, { ago = 0, old = false, trouble = null, skipped = 0, now = NOW } = {}) => {
    world.first ??= { run: runs[0], readAt: NOW };
    const nodes = draw(() => React.createElement(RunPage, {
      scheme, opened: world.first, found: { data: { runs, skipped }, old, trouble }, readAt: now - ago, now, onBack: () => { world.backs += 1; },
      cancel: { project: 'acme-prod', state: world.cancel, onConfirm: (...args) => world.confirmed.push(args), onRetry: (run) => world.retried.push(run) },
    }));
    assert.deepEqual(bareStrings(nodes), []);
    return { texts: textsOf(nodes), of: (type) => nodes.filter((node) => node.props.type === type) };
  };
  return world;
}

const stageOf = (over, options) => build().draw([{ ...RUN, ...over }], options).of(S.STAGE)[0].props.accessibilityLabel;

test('a run says its title, repository, age, cost, stage, latest action and who started it', () => {
  const world = build();
  const { texts, of } = world.draw([OTHER, RUN].reverse());
  assert.deepEqual(texts, [
    '‹', 'Run', 'Add export to CSV', 'acme/web · started 18 min ago · $1.85', 'Now', 'Reviewing, round 2', 'Latest', 'Running the tests',
    'Started by', 'dana@example.test', 'Open the pull request', 'Cancel this run',
  ]);
  assert.deepEqual(world.spoken, ['Add export to CSV.']);
  of(S.BACK)[0].props.onPress();
  assert.equal(world.backs, 1);
});

test('what the project did not say is left out', () => {
  const { texts } = build().draw([{ ...RUN, title: null, round: 1, action: null, spent: null, prUrl: null, requestedBy: null, startedAt: null }]);
  assert.deepEqual(texts, ['‹', 'Run', 'Run 1f2a', 'acme/web', 'Now', 'Reviewing', 'Cancel this run']);
});

test('a stopped, silent or waiting run says so as its row does, and why when that is known', () => {
  assert.equal(stageOf({ halted: 'run_cap' }), 'Reviewing, round 2, It reached its cost cap, Stopped');
  for (const halted of ['something_new', 'constructor']) assert.equal(stageOf({ halted }), 'Reviewing, round 2, Stopped');
  assert.equal(stageOf({ updatedAt: NOW - 9 * MIN }), 'Reviewing, round 2, last heard 9 min ago, Gone quiet');
  assert.equal(stageOf({ waitingUntil: NOW + 12 * MIN }), 'Reviewing, round 2, resumes in 12 min, Waiting');
});

test('a run that left the list is no longer running, and nothing is said of how it ended', () => {
  const world = build();
  world.draw([RUN]);
  // What is last known is what the last read had, and not what was pressed.
  world.draw([{ ...RUN, stage: 'fix', spent: 2_100_000 }]);
  const { texts, of } = world.draw([OTHER], { now: NOW + 3 * MIN });
  assert.ok(texts.includes('This run is no longer running.'));
  assert.ok(texts.includes('Last seen 3 min ago.') && texts.includes('Last known') && texts.includes('Latest then'));
  assert.ok(texts.includes('Fixing, round 2') && texts.some((text) => text.includes('$2.10')));
  assert.equal(texts.includes('Now'), false);
  assert.doesNotMatch(texts.join(' '), /succeeded|failed|finished|done/i);
  assert.equal(of(S.STATUS)[0].props.accessibilityLiveRegion, 'polite');
  assert.equal(world.spoken.at(-1), 'Add export to CSV. This run is no longer running.');
  assert.equal(of(S.PULL).length, 1);
  assert.equal(of(S.CANCEL).length, 0);
  // A minute more says nothing again.
  const said = world.spoken.length;
  world.draw([OTHER], { now: NOW + 4 * MIN });
  assert.equal(world.spoken.length, said);
  assert.ok(world.draw([RUN]).texts.includes('Now'), 'one that is listed again is running');
});

test('a run that may only be unreadable is not said to be over', () => {
  const unread = build();
  unread.draw([RUN]);
  const { texts } = unread.draw([], { skipped: 1 });
  assert.ok(texts.includes('This run can’t be found any more. It may have finished.'));
  assert.equal(texts.includes('This run is no longer running.'), false);
  const refused = build();
  refused.draw([RUN]);
  const held = refused.draw(null, { trouble: 'Runs can’t be shown yet.', now: NOW + 2 * MIN }).texts;
  assert.ok(held.includes('Runs can’t be shown yet.') && held.includes('These figures are 2 min old.') && held.includes('At the last check'));
  assert.doesNotMatch(held.join(' '), /no longer|any more/);
});

test('old figures say how old they are and look it', () => {
  const world = build();
  const { texts, of } = world.draw([RUN], { ago: 12 * MIN, old: true, trouble: 'The project didn’t answer.' });
  assert.ok(texts.includes('The project didn’t answer.') && texts.includes('These figures are 12 min old.') && texts.includes('At the last check'));
  assert.equal(texts.includes('Now'), false);
  assert.doesNotMatch(texts.join(' '), /no longer/);
  assert.equal(of(S.STAGE).length, 1);
  assert.equal(world.spoken.at(-1), 'Add export to CSV. The project didn’t answer.');
  const halted = build().draw([{ ...RUN, halted: 'run_cap' }], { old: true });
  assert.equal(halted.of(S.STAGE)[0].props.children.at(-1).props.style[1].color, paletteOf('dark').muted);
});

test('only the page of a pull request is opened', () => {
  for (const prUrl of [PULL, 'https://bitbucket.org/acme/web/pull-requests/7']) assert.equal(pullOf({ prUrl }), prUrl);
  const refused = [
    null, '', 'http://github.com/acme/web/pull/1', 'https://github.com.evil.example/acme/web/pull/1', 'https://evil.example/acme/web/pull/1',
    'https://dana@github.com/acme/web/pull/1', 'https://github.com:443/acme/web/pull/1', 'https://github.com/login/oauth/authorize?client_id=1',
    'https://github.com/acme/web/pull/1/files', 'https://github.com/acme/web/pull/1?x=1', 'https://github.com/acme/web/pull/1#x', 'https://github.com/../web/pull/1',
    'https://github.com/acme/web/pull/0', 'https://github.com/acme/web/pull-requests/1', 'javascript:alert(1)',
  ];
  for (const prUrl of refused) {
    assert.equal(pullOf({ prUrl }), null, prUrl);
    assert.equal(build().draw([{ ...RUN, prUrl }]).of(S.PULL).length, 0);
  }
});

test('a pull request that could not be opened is said, with its address, until it is tried again', async () => {
  let fails = true;
  const world = build({ openUrl: async () => { if (fails) throw new Error('no browser'); } });
  await world.draw([RUN]).of(S.PULL)[0].props.onPress();
  const { of } = world.draw([RUN]);
  assert.equal(of(S.STATUS)[0].props.children, 'It couldn’t be opened. In your browser, go to github.com/acme/web/pull/412');
  assert.match(world.spoken.at(-1), /couldn’t be opened/);
  fails = false;
  await of(S.PULL)[0].props.onPress();
  assert.equal(world.draw([RUN]).of(S.STATUS).length, 0);
  assert.deepEqual(world.opened, [PULL, PULL]);
});

test('light and dark differ in colour alone', () => {
  const [dark, light] = ['dark', 'light'].map((scheme) => build({ scheme }).draw([RUN]));
  assert.deepEqual(dark.texts, light.texts);
  assert.notDeepEqual(dark.of(S.ROOT)[0].props.style, light.of(S.ROOT)[0].props.style);
});

test('the cancel button is off, with the reason, unless a cancel can be sent and answered', () => {
  const offers = (state, over = {}, options) => {
    const world = build();
    world.cancel = { ...READY, ...state };
    const { of, texts } = world.draw([{ ...RUN, ...over }], options);
    const [{ props }] = of(S.CANCEL);
    assert.equal(props.disabled === true, props.onPress === undefined);
    assert.equal(props.accessibilityState?.disabled === true, props.disabled === true);
    return props.disabled ? texts.at(-1) : null;
  };
  assert.equal(offers({}), null);
  assert.equal(offers({ computer: 'none' }), 'No computer seems to be listening. To cancel from here, run “fugaro mailbox” on a computer.');
  assert.equal(offers({ computer: 'checking' }), 'Checking for a computer that can cancel it…');
  assert.equal(offers({ computer: 'clock' }), 'The clocks of this phone and the computer differ. Set them, then try again.');
  assert.equal(offers({ may: false }), 'Your role can’t cancel runs. Ask an admin of the project.');
  assert.equal(offers({ canSign: false }), 'Pair this phone again to cancel runs.');
  assert.equal(offers({}, { halted: 'run_cap' }), 'This run is already stopped.');
  assert.equal(offers({}, {}, { old: true }), 'It can’t be cancelled until the project answers again.');
});

test('the question names the run it was asked about, and sends that run alone', () => {
  const world = build();
  world.draw([RUN]).of(S.CANCEL)[0].props.onPress();
  const { texts, of } = world.draw([OTHER, RUN]);
  assert.deepEqual(texts.slice(0, 4), ['‹', 'Confirm', 'Cancel “Add export to CSV”?', 'acme/web · run 1f2a · acme-prod']);
  assert.match(texts[4], /tries to leave a draft pull request/);
  assert.deepEqual(texts.slice(5), ['Cancel the run', 'Keep it running']);
  assert.match(world.spoken.at(-1), /^Cancel “Add export to CSV”\? The run stops/);
  const press = of(S.CONFIRM)[0].props.onPress;
  press();
  press();
  assert.equal(world.confirmed.length, 2);
  assert.deepEqual(world.confirmed[0], world.confirmed[1], 'a double tap carries the same ids');
  assert.equal(world.confirmed[0][0], RUN.run);
  assert.equal(world.draw([RUN]).of(S.ROOT).length, 1);
  world.draw([RUN]).of(S.CANCEL)[0].props.onPress();
  world.draw([RUN]).of(S.CONFIRM)[0].props.onPress();
  assert.notEqual(world.confirmed[2][1].action, world.confirmed[0][1].action, 'another question has ids of its own');
  world.draw([RUN]).of(S.CANCEL)[0].props.onPress();
  world.draw([RUN]).of(S.KEEP)[0].props.onPress();
  assert.equal(world.draw([RUN]).of(S.ROOT).length, 1);
  assert.deepEqual([world.confirmed.length, world.backs], [3, 0]);
  const untitled = build();
  untitled.draw([{ ...RUN, title: null, waitingUntil: NOW + MIN }]).of(S.CANCEL)[0].props.onPress();
  const asked = untitled.draw([{ ...RUN, title: null, waitingUntil: NOW + MIN }]).texts;
  assert.equal(asked[2], 'Cancel Run 1f2a?');
  assert.match(asked[4], /^The run won’t start again/);
});

test('a question about a run that left, or that is old, can’t be sent', () => {
  const cases = [
    [[OTHER], {}, 'This run is no longer running.'],
    [[], { skipped: 1 }, 'This run can’t be found any more. It may have finished.'],
    [[RUN], { old: true }, 'It can’t be cancelled until the project answers again.'],
  ];
  for (const [runs, options, words] of cases) {
    const world = build();
    world.draw([RUN]).of(S.CANCEL)[0].props.onPress();
    const { texts, of } = world.draw(runs, options);
    assert.ok(texts.includes(words) && texts.includes('Cancel “Add export to CSV”?'));
    assert.deepEqual([of(S.CONFIRM)[0].props.disabled, of(S.CONFIRM)[0].props.onPress], [true, undefined]);
    assert.equal(of(S.KEEP).length, 1);
  }
});

test('only the answers that say so are a cancel, and what may still be going is said to be', () => {
  const said = (sent, { computer = 'listening', runs = [RUN] } = {}) => {
    const world = build();
    world.draw([RUN]);
    world.cancel = { ...READY, computer, sent };
    const { of } = world.draw(runs);
    const words = of(S.STATUS).at(-1).props.children;
    assert.ok(world.spoken.at(-1).endsWith(words));
    return [words, [S.CANCEL, S.AGAIN].find((type) => of(type).length > 0) ?? null];
  };
  const answered = (code) => said({ phase: 'answered', code });
  const good = Object.keys(ACTION_ANSWERS).filter((code) => /^Cancelled/.test(answered(code)[0]));
  assert.deepEqual(good, ['cancelled', 'never-started']);
  for (const code of ['cancelled', 'never-started', 'already-finished']) assert.equal(answered(code)[1], null);
  for (const code of ['cancel-unconfirmed', 'failed', 'already-used']) assert.match(answered(code)[0], /The run may still be going\.$/);
  // One this build does not know, and one that answers a merge.
  for (const code of [null, 'constructor', 'merged', 'merge-unconfirmed', 'head-moved']) assert.deepEqual(answered(code), ['The computer gave no clear answer. The run may still be going.', S.CANCEL]);
  assert.deepEqual(said({ phase: 'sending' }), ['Sending the cancel…', null]);
  assert.deepEqual(said({ phase: 'waiting' }), ['Asked the computer to cancel it. This can take a few minutes.', null]);
  assert.deepEqual(said({ phase: 'waiting' }, { computer: 'none' }), ['Asked the computer to cancel it, but it’s no longer listening. It may still be carried out.', null]);
  assert.deepEqual(said({ phase: 'failed' }), ['The cancel couldn’t be sent. The run may still be going.', S.AGAIN]);
  assert.deepEqual(said({ phase: 'unknown' }), ['The phone can’t tell whether the cancel was sent. It may still be carried out.', S.AGAIN]);
  assert.deepEqual(said({ phase: 'unconfirmed' }), ['The cancel wasn’t confirmed. The run may still be going.', S.CANCEL]);
  // A run that left the list is not a cancel that worked, nor one that is going.
  assert.deepEqual(said({ phase: 'unconfirmed' }, { runs: [OTHER] }), ['The cancel wasn’t confirmed.', null]);
  assert.deepEqual(said({ phase: 'waiting' }, { runs: [OTHER] })[0], 'Asked the computer to cancel it. This can take a few minutes.');
  const world = build();
  world.cancel = { ...READY, sent: { phase: 'failed' } };
  world.draw([RUN]).of(S.AGAIN)[0].props.onPress();
  assert.deepEqual(world.retried, [RUN.run]);
});
