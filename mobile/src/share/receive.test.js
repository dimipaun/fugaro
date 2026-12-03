// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The share target's receive half (mobile identity and pairing plan, Task X3;
// D2788; M0's U7).
//
// The first test is the task's red step: **a share must not send itself**. A
// shared spec waits in X2's composer, unsent, until the owner presses send --
// and this module has no send to call, which is asserted two ways: the receiver
// has `receive` as its only door, and `receive.js`'s code names neither the
// mailbox nor a send.
//
// The rest are the answers the acceptance asks for: a text or a file opens the
// composer with the text loaded, under the `/fugaro:spec-to-pr` prefix, and
// nothing is lost. The payloads are synthetic, the shape `expo-share-intent`
// hands over, built here rather than read from a device.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { createComposer } from '../text/index.js';

import {
  SHARE_CODES,
  SHARE_KINDS,
  SHARE_PREFIX,
  createShareReceiver,
  readShare,
  shareDraft,
} from './index.js';

// The module's own code, without its comments -- the header names the mailbox
// and a send in prose, and a mention in prose is not a call (the same `code()`
// shape `src/boundary.test.js` uses, and the same limitation: it is not a
// parser).
const SOURCE = readFileSync(new URL('./receive.js', import.meta.url), 'utf8');
const code = SOURCE.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/.*$/gm, '$1');

/** A receiver over a fresh composer, which is the wiring a screen makes. */
function wired() {
  const composer = createComposer();
  return { composer, receiver: createShareReceiver({ composer }) };
}

// ---------------------------------------------------------------------------
// 1. The red step: a share must not send itself.
// ---------------------------------------------------------------------------

test('the red step: a shared spec waits in the composer and is never sent', () => {
  const { composer, receiver } = wired();

  const result = receiver.receive({ type: 'text', text: '# Task: ship the spec' });

  assert.equal(result.ok, true);
  assert.equal(result.kind, SHARE_KINDS.TEXT);
  assert.equal(result.loaded, true, 'the draft is loaded');
  assert.equal(composer.text(), `${SHARE_PREFIX}\n\n# Task: ship the spec`, 'and it is the prefix plus the share');
  // The two structural halves of "must not send itself": the receiver has no
  // send door, and the module's code reaches no mailbox and calls no send.
  assert.deepEqual(Object.keys(receiver), ['receive'], 'the receiver exposes receive and nothing else');
  assert.equal(/mailbox/i.test(code), false, 'the module imports no mailbox');
  assert.equal(/\.send\s*\(/.test(code), false, 'and calls no send');
});

test('the prefix is the one the acceptance names, verbatim', () => {
  // The acceptance (and this file's header) name the literal
  // `/fugaro:spec-to-pr`, but every other assertion compares against the
  // imported constant -- so without this pin a rename of `SHARE_PREFIX` would
  // regress the one string the task is about and pass unseen.
  assert.equal(SHARE_PREFIX, '/fugaro:spec-to-pr');
});

// ---------------------------------------------------------------------------
// 2. Text, a URL and a file all load under the prefix.
// ---------------------------------------------------------------------------

test('a shared selection is loaded under the prefix, verbatim', () => {
  const { composer, receiver } = wired();
  const spec = '# Task: a shared spec\n\n- one\n- two — “quoted” 🙂\n';

  receiver.receive({ type: 'text', text: spec });

  assert.equal(composer.text(), `${SHARE_PREFIX}\n\n${spec}`, 'nothing is trimmed, normalised or re-encoded');
});

test('a shared URL is text too, read from `webUrl`', () => {
  const { composer, receiver } = wired();

  const result = receiver.receive({ type: 'weburl', webUrl: 'https://example.invalid/spec' });

  assert.equal(result.kind, SHARE_KINDS.TEXT);
  assert.equal(composer.text(), `${SHARE_PREFIX}\n\nhttps://example.invalid/spec`);
});

test('a file share loads the prefix and a line naming each file', () => {
  const { composer, receiver } = wired();

  const result = receiver.receive({
    type: 'file',
    files: [{ fileName: 'spec.md', path: 'file:///tmp/spec.md' }, { path: 'file:///tmp/notes.txt' }],
  });

  assert.equal(result.ok, true);
  assert.equal(result.kind, SHARE_KINDS.FILE);
  assert.equal(
    composer.text(),
    `${SHARE_PREFIX}\n\nShared file: spec.md\nShared file: file:///tmp/notes.txt`,
    'the name when there is one, the path otherwise',
  );
});

test('a text share wins over the files it also carries', () => {
  const { composer, receiver } = wired();

  receiver.receive({ type: 'text', text: 'read this', files: [{ fileName: 'ignored.md' }] });

  assert.equal(composer.text(), `${SHARE_PREFIX}\n\nread this`);
});

// ---------------------------------------------------------------------------
// 3. Nothing, and a bad payload.
// ---------------------------------------------------------------------------

test('a payload that carries nothing leaves the composer exactly as it was', () => {
  const { composer, receiver } = wired();
  composer.change('a draft the owner is typing');

  for (const raw of [null, undefined, {}, { type: 'text' }, { files: [] }]) {
    const result = receiver.receive(raw);
    assert.equal(result.ok, true, `${JSON.stringify(raw)} is not an error`);
    assert.equal(result.loaded, false);
    assert.equal(result.kind, SHARE_KINDS.NONE);
  }
  assert.equal(composer.text(), 'a draft the owner is typing', 'an empty share never wipes the draft');
});

test('a payload that is not a share object is refused', () => {
  const { composer, receiver } = wired();
  composer.change('keep me');

  for (const bad of ['text', 42, true, ['a']]) {
    const refused = receiver.receive(bad);
    assert.equal(refused.ok, false, `${String(bad)} is refused`);
    assert.equal(refused.code, SHARE_CODES.BAD_SHARE);
    assert.equal(refused.field, null);
  }
  assert.equal(composer.text(), 'keep me', 'and a refusal wiped nothing');
});

test('a composer that refused the draft is reported, and no send happens instead', () => {
  // A composer whose `change` refuses (X2's own refusal for a non-string, or a
  // store that says no): the receiver must say so rather than pretend the
  // share loaded. A receiver that sent the draft to make up for it would be the
  // failure the red step forbids.
  const composer = { change: () => ({ ok: false, code: 'bad-text', field: 'text' }), text: () => '' };
  const receiver = createShareReceiver({ composer });

  const refused = receiver.receive({ text: 'a spec sent into the wind' });

  assert.equal(refused.ok, false);
  assert.equal(refused.code, SHARE_CODES.COMPOSER_REFUSED);
  assert.equal(refused.field, 'composer');
});

// ---------------------------------------------------------------------------
// 4. The pure builders, and the wiring the factory insists on.
// ---------------------------------------------------------------------------

test('readShare names the kind and the text, and shareDraft prefixes it', () => {
  assert.deepEqual(readShare({ text: 'x' }).kind, SHARE_KINDS.TEXT);
  assert.deepEqual(readShare({ webUrl: 'https://example.invalid' }).text, 'https://example.invalid');
  assert.deepEqual(readShare({ files: [{ fileName: 'a.md' }] }).kind, SHARE_KINDS.FILE);
  assert.deepEqual(readShare({}), { kind: SHARE_KINDS.NONE, text: '', files: [] });

  // A distinct prefix proves the factory takes one rather than hard-wiring
  // `SHARE_PREFIX` in `shareDraft`'s call site.
  assert.equal(shareDraft({ text: 'body' }, '/other'), '/other\n\nbody');
  assert.equal(shareDraft({}), '', 'nothing to load is an empty draft');
});

test("the receiver refuses a wiring that is not X2's composer, or a prefix that is not one", () => {
  assert.throws(() => createShareReceiver(), TypeError);
  assert.throws(() => createShareReceiver({}), TypeError);
  assert.throws(() => createShareReceiver({ composer: {} }), TypeError);
  assert.throws(() => createShareReceiver({ composer: createComposer(), prefix: '' }), TypeError);
});
