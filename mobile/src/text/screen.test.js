// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The text screen's tree (mobile plan, Task P6.9; D167, D170).
//
// The plan writes this task's first two verification claims as rendering ones:
// "pending prompts and recent summaries render per installation". Both halves of
// that sentence are asserted here:
//
//   * the tree carries each installation's questions and recent lines, and
//     carries each installation's OWN -- a prompt belonging to one is absent
//     from the other's section, and nothing is counted across them (D170's "no
//     summed total" is the negative half of "per installation", and it is the
//     half a careless refactor breaks);
//   * the summaries are newest first and capped, in the rule rather than in the
//     store, so "which five lines are on screen" is a fact this file states.
//
// React and react-native are not installed (the Expo toolchain is not available
// in this environment), so all four primitives are fakes and the assertion is
// against the tree this repository builds. The walk reads every string the tree
// holds, which is also how "the screen draws no secret" stays checkable: a tree
// is what ends up in a screenshot and a crash report.
//
// Nothing secret-shaped is below at all -- the fixtures are an installation id
// the owner would have typed (D114) and its questions.

import assert from 'node:assert/strict';
import test from 'node:test';

// The disclosure the front agent's screen carries (P5.4.8) is the mailbox
// module's own constant, so this file asserts the screen against the source and
// not against a copy of the sentence.
import { SPEND_STATEMENT } from '../mailbox/index.js';
import {
  CONVERSATION_LIMIT,
  DESTRUCTIVE_WORD,
  INPUT_HINT,
  NO_CONVERSATION,
  NO_PROMPTS,
  NO_SUMMARIES,
  RECENT_LABEL,
  RECENT_SUMMARY_LIMIT,
  SCREEN,
  SPEAKER_WORD,
  TEXT_TITLE,
  TYPE_CUE,
  conversationLines,
  createTextScreen,
  lineSpeaker,
  recentSummaries,
  typedReadBack,
} from './index.js';

/** The smallest React that can build a tree we can read. */
function fakeReact() {
  return {
    createElement(type, props, ...children) {
      return { type, props: props ?? null, children };
    },
  };
}

const View = function View() {};
const Text = function Text() {};
const TextInput = function TextInput() {};

/** Every element in the tree, depth first, as `{ type, props, children }`. */
function walk(node, found = []) {
  if (node === null || typeof node !== 'object') return found;
  found.push(node);
  for (const child of node.children ?? []) walk(child, found);
  return found;
}

/** Every string the tree would show, in order. */
function render(screen, props = {}) {
  return walk(screen(props))
    .filter((one) => one.type === Text)
    .flatMap((one) => one.children.filter((child) => typeof child === 'string'));
}

/** The strings one named element (a `SCREEN` name, in `props.type`) carries. */
function stringsOf(screen, name, props = {}) {
  return walk(screen(props))
    .filter((one) => one.props !== null && one.props.type === name)
    .flatMap((one) => one.children.filter((child) => typeof child === 'string'));
}

/** The elements carrying one `SCREEN` name -- a container, not its strings. */
function elementsOf(screen, name, props = {}) {
  return walk(screen(props)).filter((one) => one.props !== null && one.props.type === name);
}

/** The strings one element and everything under it would show. */
function renderOf(node) {
  return walk(node)
    .filter((one) => one.type === Text)
    .flatMap((one) => one.children.filter((child) => typeof child === 'string'));
}

function makeScreen() {
  return createTextScreen({ React: fakeReact(), View, Text, TextInput });
}

/** A P6.5 listing entry, shaped as `shared/prompts`' `pending` returns it. */
function waiting(id, text, options = {}) {
  return Object.freeze({
    prompt: Object.freeze({ id, text, at: options.at ?? 1_700_000_000_000 }),
    destructive: options.destructive === true,
    safe: options.safe ?? null,
    announcedAt: null,
    stage: 'first',
    due: true,
  });
}

const LAPTOP = Object.freeze({
  account: 'laptop',
  pending: [waiting('p-1', 'Deploy to staging?'), waiting('p-2', 'Merge PR 7?', { destructive: true })],
  summaries: [
    { id: 's-1', at: 1_700_000_000_000, text: 'the build is green' },
    { id: 's-2', at: 1_700_000_100_000, text: 'the merge landed' },
  ],
});

const DESKTOP = Object.freeze({
  account: 'desktop',
  pending: [waiting('p-3', 'Restart the runner?')],
  summaries: [{ id: 's-3', at: 1_700_000_200_000, text: 'the tests passed' }],
});

// ---------------------------------------------------------------------------
// Wiring.
// ---------------------------------------------------------------------------

test('the screen refuses to be built without its primitives', () => {
  const base = { React: fakeReact(), View, Text, TextInput };
  for (const field of ['React', 'View', 'Text', 'TextInput']) {
    const broken = { ...base };
    delete broken[field];
    assert.throws(() => createTextScreen(broken), TypeError, field);
  }
  assert.throws(() => createTextScreen({ ...base, React: {} }), TypeError);
  assert.throws(() => createTextScreen(null), TypeError);
});

test('an empty screen is still a screen: the title and the keyboard', () => {
  const screen = makeScreen();
  const shown = render(screen);
  assert.equal(shown.includes(TEXT_TITLE), true);
  const inputs = walk(screen({})).filter((one) => one.type === TextInput);
  assert.equal(inputs.length, 1);
  assert.equal(inputs[0].props.placeholder, INPUT_HINT);
  assert.equal(inputs[0].props.value, '', 'the draft starts empty and lives in the caller');
});

// ---------------------------------------------------------------------------
// Pending prompts and recent summaries, per installation.
// ---------------------------------------------------------------------------

test('each installation shows its own questions and its own recent lines', () => {
  const screen = makeScreen();
  const shown = render(screen, { installations: [LAPTOP, DESKTOP] });
  for (const line of [
    'laptop',
    'Deploy to staging?',
    'Merge PR 7?',
    'the build is green',
    'the merge landed',
    'desktop',
    'Restart the runner?',
    'the tests passed',
  ]) {
    assert.equal(shown.includes(line), true, line);
  }
  // And one installation's section is one element: the tree is grouped, so a
  // question cannot be drawn under the wrong name. Each section's own subtree
  // holds its installation's lines and none of the other's.
  const sections = walk(screen({ installations: [LAPTOP, DESKTOP] }))
    .filter((one) => one.props !== null && one.props.type === SCREEN.INSTALLATION);
  assert.equal(sections.length, 2);
  const laptop = renderOf(sections[0]);
  const desktop = renderOf(sections[1]);
  assert.deepEqual(laptop.filter((one) => one === DESKTOP.account), []);
  assert.deepEqual(desktop.filter((one) => one === LAPTOP.account), []);
  for (const line of ['Deploy to staging?', 'Merge PR 7?', 'the build is green']) {
    assert.equal(laptop.includes(line), true, line);
    assert.equal(desktop.includes(line), false, line);
  }
  assert.equal(desktop.includes('Restart the runner?'), true);
  assert.equal(laptop.includes('Restart the runner?'), false);
});

test('nothing is summed across installations, and no total is drawn', () => {
  const screen = makeScreen();
  const shown = render(screen, { installations: [LAPTOP, DESKTOP] });
  // Three questions across two installations; D170 forbids the sum, so the
  // string "3" must not be on screen at all.
  assert.equal(shown.includes('3'), false, 'a summed total must not be drawn');
  assert.equal(shown.includes('2'), false, 'nor a per-screen count');
});

test('a destructive question is drawn as one, beside the question', () => {
  const screen = makeScreen();
  const marks = stringsOf(screen, SCREEN.DESTRUCTIVE, { installations: [LAPTOP] });
  assert.deepEqual(marks, [DESTRUCTIVE_WORD]);
  // The safe question in the other installation carries no mark.
  assert.deepEqual(stringsOf(screen, SCREEN.DESTRUCTIVE, { installations: [DESKTOP] }), []);
});

test('an installation with nothing waiting, and one with no history, each say so', () => {
  const screen = makeScreen();
  const quiet = { account: 'tablet', pending: [], summaries: [] };
  const shown = render(screen, { installations: [quiet] });
  assert.equal(shown.includes(NO_PROMPTS), true);
  assert.equal(shown.includes(NO_SUMMARIES), true);
  assert.equal(shown.includes(RECENT_LABEL), true);
});

test('the unanswered count is asked of the caller, not inferred: a section draws what it is given', () => {
  // A section's questions are drawn in the order P6.5 gave them, unchanged --
  // the screen is not a second sort of the queue's own listing order.
  const screen = makeScreen();
  const lines = stringsOf(screen, SCREEN.PROMPT, { installations: [LAPTOP] });
  assert.deepEqual(lines, ['Deploy to staging?', 'Merge PR 7?']);
});

// ---------------------------------------------------------------------------
// recentSummaries: the rule, not the store.
// ---------------------------------------------------------------------------

test('the summaries are the newest ones first, and no more than the cap', () => {
  const many = Array.from({ length: 9 }, (unused, index) => ({
    id: `s-${index}`,
    at: 1_700_000_000_000 + index * 1_000,
    text: `line ${index}`,
  }));
  const shown = recentSummaries(many);
  assert.equal(shown.length, RECENT_SUMMARY_LIMIT);
  assert.deepEqual(
    shown.map((one) => one.text),
    ['line 8', 'line 7', 'line 6', 'line 5', 'line 4'],
  );
  // The list it was given is not reordered in place: the caller's array is the
  // caller's.
  assert.equal(many[0].text, 'line 0');
});

test('summaries that are not summaries are dropped rather than drawn as blanks', () => {
  const shown = recentSummaries([
    { id: 's-1', at: 1, text: 'good' },
    { id: 's-2', at: 2, text: '' },
    { id: 's-3', at: 'yesterday', text: 'no timestamp' },
    { id: 's-4', text: 'no at at all' },
    null,
    'a string',
  ]);
  assert.deepEqual(shown.map((one) => one.text), ['good']);
});

test('two summaries stamped the same have one order, not the store\'s', () => {
  const at = 1_700_000_000_000;
  const first = recentSummaries([
    { id: 'b', at, text: 'b' },
    { id: 'a', at, text: 'a' },
  ]);
  const reversed = recentSummaries([
    { id: 'a', at, text: 'a' },
    { id: 'b', at, text: 'b' },
  ]);
  assert.deepEqual(first.map((one) => one.text), reversed.map((one) => one.text));
});

test('a limit that is not a count is no summaries at all, not a crash', () => {
  const list = [{ id: 's-1', at: 1, text: 'good' }];
  for (const limit of [-1, 1.5, 'five', null]) {
    assert.deepEqual(recentSummaries(list, limit), [], String(limit));
  }
  assert.deepEqual(recentSummaries('not a list'), []);
  assert.equal(recentSummaries(list, 0).length, 0);
});

// ---------------------------------------------------------------------------
// The read-back, the unsent text, and the notice.
// ---------------------------------------------------------------------------

test('a read-back is drawn once, and the one instruction on it is the TYPED one', () => {
  const screen = makeScreen();
  // The read-back the caller is handed, built the way the pipeline builds it:
  // P6.2's sentence, retargeted at a keyboard by `typedReadBack` (see
  // `input.test.js` for that half). Using P6.2's own string here instead --
  // "… Say \"Fugaro, confirm\" to confirm." -- is exactly the contradiction
  // this test exists to keep out of the tree.
  const readBack = typedReadBack('Cancel run run-42. Say "Fugaro, confirm" to confirm.');
  const confirmation = { readBack, deadline: 1_700_000_060_000 };
  const shown = render(screen, { confirmation });
  assert.equal(shown.includes(readBack), true, 'the read-back is drawn verbatim');
  assert.equal(readBack.includes(TYPE_CUE), true, 'and it carries the typed cue');
  assert.equal(
    shown.some((line) => line.includes('Say "Fugaro, confirm"')),
    false,
    'a screen with a keyboard must not ask the user to speak',
  );
  // One line, drawn once: a second cue under the read-back is how the
  // "Say" and "Type" pair got onto this screen in the first place.
  assert.deepEqual(stringsOf(screen, SCREEN.READ_BACK, { confirmation }), [readBack]);
  const box = elementsOf(screen, SCREEN.CONFIRMATION, { confirmation });
  assert.equal(box.length, 1);
  assert.equal(box[0].children.length, 1, 'the confirmation is one line, not a line and a cue');
  // And with nothing waiting, there is no read-back and no cue at all.
  const quiet = render(screen);
  assert.equal(quiet.includes(TYPE_CUE), false);
  assert.equal(elementsOf(screen, SCREEN.CONFIRMATION).length, 0);
  // A confirmation with no sentence is the same case: an empty box on screen
  // would read as "something is waiting" with nothing in it to act on.
  for (const empty of [{ readBack: '' }, { readBack: null }, { deadline: 1 }]) {
    assert.equal(
      elementsOf(screen, SCREEN.CONFIRMATION, { confirmation: empty }).length,
      0,
      JSON.stringify(empty),
    );
  }
});

test('the UNSENT text is shown: the words the gate refused, in the client\'s order', () => {
  // The shape is the client's `unsent()` -- `{ text, at, code }`, `client.js`'s
  // D167 list -- and it carries no `landed` flag: nothing in it was written at
  // all. The gate's code comes with each entry because it is what the screen's
  // notice says, and the screen draws the text rather than the code.
  const unsent = [
    { text: 'ship the notes', at: 1_700_000_000_000, code: 'no-connection' },
    { text: 'and the changelog', at: 1_700_000_001_000, code: 'consumer-unobserved' },
  ];
  const screen = makeScreen();
  const shown = render(screen, { unsent });
  assert.deepEqual(stringsOf(screen, SCREEN.UNSENT, { unsent }), ['ship the notes', 'and the changelog']);
  for (const one of unsent) assert.equal(shown.includes(one.text), true, one.text);
});

test('the screen draws the text it is given and does not pick the list -- the caller does', () => {
  // The one hazard the prop doc names, pinned rather than left to be found. The
  // screen cannot tell the two lists apart: `pending()`'s entries carry `id` and
  // `landed` and `unsent()`'s carry `code`, but both are "an object with text",
  // and a filter on a field one list does not have was exactly the confusion
  // this test replaced (the old `landed === true` guard would have drawn a
  // `pending()` entry with `landed: false` as unsent text -- the record the
  // client is ALREADY re-delivering). So the boundary is the caller's, and the
  // prop doc says which list crosses it: `unsent()`. `client.js` says the same
  // from its side -- "a screen resending from here would be a second write of a
  // record already in flight".
  const screen = makeScreen();
  const pending = [{ id: 'm-1', at: 1_700_000_000_000, text: 'in flight', landed: false }];
  assert.deepEqual(
    stringsOf(screen, SCREEN.UNSENT, { unsent: pending }),
    ['in flight'],
    'a wrong list is drawn, not filtered: the prop doc is what keeps it out',
  );
  // What the screen does NOT draw is the gate's code: it shows the owner's own
  // words, and the sentence that goes with the refusal is the notice's.
  assert.equal(render(screen, { unsent: [{ text: 'ship', at: 1, code: 'no-connection' }] }).includes('no-connection'), false);
});

test('a malformed unsent entry is dropped rather than drawn as a blank row', () => {
  const screen = makeScreen();
  const strings = stringsOf(screen, SCREEN.UNSENT, {
    unsent: [null, {}, { text: '' }, { text: 'real', at: 1_700_000_000_000, code: 'no-connection' }, 'a string'],
  });
  assert.deepEqual(strings, ['real']);
});

// ---------------------------------------------------------------------------
// A malformed entry is a row this screen refuses to draw, not a render crash.
// ---------------------------------------------------------------------------

test('a malformed prompt entry is dropped rather than crashing the screen', () => {
  const screen = makeScreen();
  // The fallback screen crashing is worse than any blank row: it is the screen
  // that exists for when the voice path is not working.
  for (const pending of [[null], [{}], [{ prompt: null }], [{ prompt: {} }], [{ prompt: { id: '' } }], 'x']) {
    const props = { installations: [{ account: 'a', pending, summaries: [] }] };
    assert.doesNotThrow(() => render(screen, props));
    assert.deepEqual(stringsOf(screen, SCREEN.PROMPT, props), []);
    // The section is still drawn, and says nothing is waiting.
    assert.equal(render(screen, props).includes('a'), true);
    assert.equal(render(screen, props).includes(NO_PROMPTS), true);
  }
  // And a malformed installation is skipped rather than crashing.
  assert.doesNotThrow(() => render(screen, { installations: [null, 'x', LAPTOP] }));
  assert.equal(render(screen, { installations: [null, 'x', LAPTOP] }).includes('Deploy to staging?'), true);
});

test('a prompt with a sentence is drawn by its sentence, and one without by its id', () => {
  const screen = makeScreen();
  const props = {
    installations: [
      {
        account: 'a',
        pending: [waiting('p-1', 'Deploy to staging?'), { prompt: { id: 'p-2' }, destructive: true }],
        summaries: [],
      },
    ],
  };
  assert.deepEqual(stringsOf(screen, SCREEN.PROMPT, props), ['Deploy to staging?', 'p-2']);
  assert.deepEqual(stringsOf(screen, SCREEN.DESTRUCTIVE, props), [DESTRUCTIVE_WORD]);
});

test('a notice is one line, and no notice is no line', () => {
  const screen = makeScreen();
  assert.deepEqual(stringsOf(screen, SCREEN.NOTICE, { notice: 'no-action-write' }), ['no-action-write']);
  assert.deepEqual(stringsOf(screen, SCREEN.NOTICE, {}), []);
  assert.deepEqual(stringsOf(screen, SCREEN.NOTICE, { notice: '' }), []);
});

test('the spend disclosure is the screen\'s last line (P5.4.8; D116)', () => {
  const screen = makeScreen();
  // The sentence is the mailbox module's own constant, so the screen quotes
  // what `spend.test.js` holds to the privacy page rather than a copy of it.
  assert.deepEqual(stringsOf(screen, SCREEN.SPEND, {}), [SPEND_STATEMENT]);
  // Last: it sits under the keyboard and every other line, so a reader meets it
  // whatever the conversation above it says -- and it is not a prop a caller can
  // drop.
  const root = screen({ conversation: [line('l-1', 'agent', 'hello')] });
  const last = root.children[root.children.length - 1];
  assert.equal(last.props.type, SCREEN.SPEND);
  assert.equal(last.children.includes(SPEND_STATEMENT), true);
});

test('the keyboard is the caller\'s: the draft and the handler are passed through', () => {
  const screen = makeScreen();
  const typed = [];
  const root = screen({ draft: 'half a sentence', onChangeText: (text) => typed.push(text) });
  const input = walk(root).find((one) => one.type === TextInput);
  assert.equal(input.props.value, 'half a sentence');
  input.props.onChangeText('more');
  assert.deepEqual(typed, ['more']);
});

test('the screen draws no secret, and no installation but the ones it was given', () => {
  const screen = makeScreen();
  const shown = render(screen, { installations: [LAPTOP, DESKTOP] });
  const joined = shown.join('\n');
  for (const token of ['firebaseProjectId', 'fugaro-dev', 'authUid', 'uid-', 'macKey', 'synthetic']) {
    assert.equal(joined.includes(token), false, token);
  }
});

// ---------------------------------------------------------------------------
// The one conversation voice and text share (X1, D2788).
// ---------------------------------------------------------------------------

/** A transcript line, shaped as `transcript.js` records it. */
const line = (id, who, text, over = {}) =>
  Object.freeze({ id, at: 1_700_000_000_000, who, source: 'voice', text, engine: null, ...over });

/** The conversation as this screen draws it: one `[who, words]` pair per line. */
function drawn(props) {
  return elementsOf(makeScreen(), SCREEN.LINE, props).map((one) =>
    one.children.flatMap((child) => child.children.filter((child) => typeof child === 'string')),
  );
}

test('the conversation is drawn with its speaker and its words, in the order it was said', () => {
  const conversation = [
    line('l-1', 'operator', 'run the tests'),
    line('l-2', 'agent', 'Run 42 finished.', { source: 'outbox' }),
    line('l-3', 'operator', 'and the linter', { source: 'text' }),
  ];
  assert.deepEqual(drawn({ conversation }), [
    [SPEAKER_WORD.operator, 'run the tests'],
    [SPEAKER_WORD.agent, 'Run 42 finished.'],
    [SPEAKER_WORD.operator, 'and the linter'],
  ]);
  // The source is a record and not something the owner is shown: where a line
  // came from is D2788's bookkeeping, and the whole point of one transcript is
  // that a line is a line.
  const joined = render(makeScreen(), { conversation }).join('\n');
  for (const token of ['voice', 'text', 'outbox']) assert.equal(joined.includes(token), false, token);
  // And with nothing said, the section says so rather than drawing a blank.
  assert.equal(render(makeScreen(), { conversation: [] }).includes(NO_CONVERSATION), true);
  assert.deepEqual(drawn({ conversation: [] }), []);
});

test('a turn is drawn with the spoken name of the agent that answered (P5.4.7)', () => {
  // The conversation is the front agent's and the orchestrator's, and both are
  // the app's `agent` half: what tells them apart on one screen is the name the
  // installation advertised for each (D161), which the transcript carries on
  // the line.
  const FRONT = Object.freeze({ id: 'front', name: 'Ada' });
  const ORCHESTRATOR = Object.freeze({ id: 'orchestrator', name: 'Ops' });
  const conversation = [
    line('l-1', 'operator', 'what is running?', { agent: null }),
    line('l-2', 'agent', 'Two runs.', { source: 'outbox', agent: FRONT }),
    line('l-3', 'agent', 'Run 42 needs a decision.', { source: 'outbox', agent: ORCHESTRATOR }),
  ];
  assert.deepEqual(drawn({ conversation }), [
    [SPEAKER_WORD.operator, 'what is running?'],
    ['Ada', 'Two runs.'],
    ['Ops', 'Run 42 needs a decision.'],
  ]);

  // The id rides on the line element, so one agent's turn is told from
  // another's by a fact and not by matching on a sentence.
  assert.deepEqual(
    elementsOf(makeScreen(), SCREEN.LINE, { conversation }).map((one) => one.props.agent),
    [null, 'front', 'orchestrator'],
  );

  // And with no name to draw, the plain word is drawn rather than a guess: a
  // reply the app could not attribute, and a line whose `agent` is not the
  // `{id, name}` the transcript records, are both the app's own `Agent`.
  assert.equal(lineSpeaker(line('l-1', 'agent', 'from nowhere', { agent: null })), SPEAKER_WORD.agent);
  assert.equal(lineSpeaker(line('l-1', 'agent', 'x', { agent: { id: 'front' } })), SPEAKER_WORD.agent);
  assert.equal(lineSpeaker(line('l-1', 'agent', 'x', { agent: 'front' })), SPEAKER_WORD.agent);
  assert.equal(lineSpeaker(line('l-1', 'agent', 'x', { agent: { id: 'front', name: '' } })), SPEAKER_WORD.agent);
  assert.equal(lineSpeaker(line('l-1', 'operator', 'x', { agent: FRONT })), SPEAKER_WORD.operator);
  assert.equal(lineSpeaker(null), SPEAKER_WORD.agent);
});

test('a turn that looks like a secret is drawn as text, and never as an error path', () => {
  // The app has no logger, so what a turn LOOKS like changes nothing about
  // where it goes: the words are the line's text and nothing else. A screen
  // that put them in a prop -- a code, a field, a message -- would be the app
  // carrying a credential-shaped string into a path built for failures, and a
  // crash reporter or a screenshot would hold it.
  // The same fixture shape the client's own tests use for a secret (`src/mailbox`):
  // a token-shaped string, and one this screen must draw like any other words.
  const looksLikeAKey = 'the token is synthetic-token-0123456789';
  const conversation = [line('l-1', 'agent', looksLikeAKey, { source: 'outbox' })];

  assert.deepEqual(drawn({ conversation }), [[SPEAKER_WORD.agent, looksLikeAKey]]);

  const tree = walk(makeScreen()({ conversation }));
  for (const element of tree) {
    for (const [key, value] of Object.entries(element.props ?? {})) {
      assert.equal(
        typeof value === 'string' && value.includes('synthetic-token'),
        false,
        `the words reached the prop \`${key}\``,
      );
    }
  }
  // Once, in the whole tree: the line itself, and not a second copy somewhere.
  assert.equal(render(makeScreen(), { conversation }).filter((one) => one === looksLikeAKey).length, 1);
});

test('the conversation is the most recent lines, and a line it cannot read is dropped', () => {
  const said = Array.from({ length: 8 }, (unused, index) => line(`l-${index}`, 'operator', `line ${index}`));
  assert.deepEqual(
    conversationLines(said, 3).map((one) => one.text),
    ['line 5', 'line 6', 'line 7'],
    'the tail: after a switch the owner is looking for the newest words, not the first ones',
  );
  assert.deepEqual(conversationLines(said).length, 8, 'and the screen\'s own bound is not reached yet');
  const many = Array.from({ length: CONVERSATION_LIMIT + 1 }, (unused, index) => line(`l-${index}`, 'operator', `line ${index}`));
  assert.equal(conversationLines(many).length, CONVERSATION_LIMIT, 'the default bound is the named one');
  assert.deepEqual(conversationLines(many)[0].text, 'line 1', 'and it is the tail, not the head');
  assert.deepEqual(conversationLines(said, 0), []);
  assert.deepEqual(conversationLines(said, -1), []);
  assert.deepEqual(conversationLines('not a list'), []);
  // A line with no words, no speaker, or a speaker this screen has no word for
  // is not drawn: a blank row reads as a bug, and an unnamed line reads as one
  // voice -- `recentSummaries` refuses the first for the same reason.
  assert.deepEqual(
    conversationLines([null, {}, { who: 'operator', text: '' }, line('l-1', 'ghost', 'hello'), line('l-2', 'agent', 'real')],
    ).map((one) => one.text),
    ['real'],
  );
  // The list handed back is frozen: a view cannot append to the conversation by
  // pushing on what it was handed to draw.
  assert.equal(Object.isFrozen(conversationLines(said)), true);
});

