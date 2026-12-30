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
// composer with the text loaded, under the `/fugaro:refine-spec` prefix, and
// nothing is lost -- a shared file's text is read where the phone can read it
// (its name is the fallback), and the owner's own draft is kept rather than
// replaced. The payloads are synthetic, the shape `expo-share-intent` hands
// over, built here rather than read from a device, and the file reader is a
// fake so no real file is opened.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { createComposer } from '../text/index.js';

import {
  isShareLink,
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

/** A reader that answers what it is told, keyed by URI; anything else reads nothing. */
function reader(map = {}) {
  return async (uri) => (Object.prototype.hasOwnProperty.call(map, uri) ? map[uri] : null);
}

/** A receiver over a fresh composer, which is the wiring a screen makes. */
function wired(readFile = reader()) {
  const composer = createComposer();
  return { composer, receiver: createShareReceiver({ composer, readFile }) };
}

// ---------------------------------------------------------------------------
// 1. The red step: a share must not send itself.
// ---------------------------------------------------------------------------

test('the red step: a shared spec waits in the composer and is never sent', async () => {
  const { composer, receiver } = wired();

  const result = await receiver.receive({ type: 'text', text: '# Task: ship the spec' });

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
  // `/fugaro:refine-spec`, but every other assertion compares against the
  // imported constant -- so without this pin a rename of `SHARE_PREFIX` would
  // regress the one string the task is about and pass unseen.
  assert.equal(SHARE_PREFIX, '/fugaro:refine-spec');
});

// ---------------------------------------------------------------------------
// 2. Text, a URL and a file all load under the prefix.
// ---------------------------------------------------------------------------

test('a shared selection is loaded under the prefix, verbatim', async () => {
  const { composer, receiver } = wired();
  const spec = '# Task: a shared spec\n\n- one\n- two — “quoted” 🙂\n';

  await receiver.receive({ type: 'text', text: spec });

  assert.equal(composer.text(), `${SHARE_PREFIX}\n\n${spec}`, 'nothing is trimmed, normalised or re-encoded');
});

test('a shared URL is text too, read from `webUrl`', async () => {
  const { composer, receiver } = wired();

  const result = await receiver.receive({ type: 'weburl', webUrl: 'https://example.invalid/spec' });

  assert.equal(result.kind, SHARE_KINDS.TEXT);
  assert.equal(composer.text(), `${SHARE_PREFIX}\n\nhttps://example.invalid/spec`);
});

test('a file the phone cannot read loads the prefix and a line naming it', async () => {
  // The reader is the default fake, so every URI reads nothing: the fallback.
  const { composer, receiver } = wired();

  const result = await receiver.receive({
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

test('a shared file is loaded as its text, when the phone can read it', async () => {
  const { composer, receiver } = wired(reader({ 'file:///tmp/spec.md': '# Task: from a file\n\n- a\n- b\n' }));

  const result = await receiver.receive({ type: 'file', files: [{ fileName: 'spec.md', path: 'file:///tmp/spec.md' }] });

  assert.equal(result.kind, SHARE_KINDS.FILE);
  assert.equal(composer.text(), `${SHARE_PREFIX}\n\n# Task: from a file\n\n- a\n- b\n`, 'the file’s own text, not its name');
});

test('each file falls back to its name only when its own text cannot be read', async () => {
  const { composer, receiver } = wired(reader({ 'file:///tmp/spec.md': 'read this' }));

  await receiver.receive({
    type: 'file',
    files: [{ fileName: 'spec.md', path: 'file:///tmp/spec.md' }, { path: 'file:///tmp/gone.md' }],
  });

  assert.equal(composer.text(), `${SHARE_PREFIX}\n\nread this\nShared file: file:///tmp/gone.md`);
});

test('a reader that throws is the same as one that reads nothing', async () => {
  // The reader's own failure is not the receiver's to report: the share the
  // owner gets is the one that names the file.
  const { composer, receiver } = wired(async () => {
    throw new Error('the file is gone');
  });

  const result = await receiver.receive({ type: 'file', files: [{ fileName: 'spec.md', path: 'file:///tmp/spec.md' }] });

  assert.equal(result.ok, true);
  assert.equal(composer.text(), `${SHARE_PREFIX}\n\nShared file: spec.md`);
});

test('a text share wins over the files it also carries', async () => {
  const { composer, receiver } = wired();

  await receiver.receive({ type: 'text', text: 'read this', files: [{ fileName: 'ignored.md' }] });

  assert.equal(composer.text(), `${SHARE_PREFIX}\n\nread this`);
});

// ---------------------------------------------------------------------------
// 3. Nothing is lost: an empty share writes nothing, and a share keeps the draft.
// ---------------------------------------------------------------------------

test('a share keeps the draft the owner was already typing', async () => {
  // `composer.change` replaces the whole value, so a share loaded straight over
  // the field would throw away what the owner typed. The share is appended.
  const { composer, receiver } = wired();
  composer.change('a draft the owner is typing');

  await receiver.receive({ type: 'text', text: 'a shared spec' });

  assert.equal(
    composer.text(),
    `a draft the owner is typing\n\n${SHARE_PREFIX}\n\na shared spec`,
    'the owner’s text is kept, and the share follows it',
  );
});

test('a payload that carries nothing leaves the composer exactly as it was', async () => {
  const { composer, receiver } = wired();
  composer.change('a draft the owner is typing');

  for (const raw of [null, undefined, {}, { type: 'text' }, { files: [] }]) {
    const result = await receiver.receive(raw);
    assert.equal(result.ok, true, `${JSON.stringify(raw)} is not an error`);
    assert.equal(result.loaded, false);
    assert.equal(result.kind, SHARE_KINDS.NONE);
  }
  assert.equal(composer.text(), 'a draft the owner is typing', 'an empty share never wipes the draft');
});

test('a payload that is not a share object is refused', async () => {
  const { composer, receiver } = wired();
  composer.change('keep me');

  for (const bad of ['text', 42, true, ['a']]) {
    const refused = await receiver.receive(bad);
    assert.equal(refused.ok, false, `${String(bad)} is refused`);
    assert.equal(refused.code, SHARE_CODES.BAD_SHARE);
    assert.equal(refused.field, null);
  }
  assert.equal(composer.text(), 'keep me', 'and a refusal wiped nothing');
});

test('a composer that refused the draft is reported, and no send happens instead', async () => {
  // A composer whose `change` refuses (X2's own refusal for a non-string, or a
  // store that says no): the receiver must say so rather than pretend the
  // share loaded. A receiver that sent the draft to make up for it would be the
  // failure the red step forbids.
  const composer = { change: () => ({ ok: false, code: 'bad-text', field: 'text' }), text: () => '' };
  const receiver = createShareReceiver({ composer, readFile: reader() });

  const refused = await receiver.receive({ text: 'a spec sent into the wind' });

  assert.equal(refused.ok, false);
  assert.equal(refused.code, SHARE_CODES.COMPOSER_REFUSED);
  assert.equal(refused.field, 'composer');
});

// ---------------------------------------------------------------------------
// 4. The pure builders, and the wiring the factory insists on.
// ---------------------------------------------------------------------------

test('readShare names the kind and the text, and shareDraft prefixes it', async () => {
  assert.deepEqual(readShare({ text: 'x' }).kind, SHARE_KINDS.TEXT);
  assert.deepEqual(readShare({ webUrl: 'https://example.invalid' }).text, 'https://example.invalid');
  assert.deepEqual(readShare({ files: [{ fileName: 'a.md' }] }).kind, SHARE_KINDS.FILE);
  assert.deepEqual(readShare({}), { kind: SHARE_KINDS.NONE, text: '', files: [] });

  // A distinct prefix proves the factory takes one rather than hard-wiring
  // `SHARE_PREFIX` in `shareDraft`'s call site.
  assert.equal(await shareDraft({ text: 'body' }, '/other'), '/other\n\nbody');
  assert.equal(await shareDraft({}, '/other'), '', 'nothing to load is an empty draft');
  // ... and a file's text goes through the reader the factory was handed.
  const read = reader({ 'file:///tmp/a.md': 'from disk' });
  assert.equal(await shareDraft({ files: [{ path: 'file:///tmp/a.md' }] }, '/other', read), '/other\n\nfrom disk');
});

test("the receiver refuses a wiring that is not X2's composer, or a prefix or reader that is not one", () => {
  assert.throws(() => createShareReceiver(), TypeError);
  assert.throws(() => createShareReceiver({}), TypeError);
  assert.throws(() => createShareReceiver({ composer: {} }), TypeError);
  // The composer must be readable as well as writable: `receive` keeps the
  // draft already there, which it can only do through `composer.text`.
  assert.throws(() => createShareReceiver({ composer: { change: () => ({ ok: true }) } }), TypeError);
  assert.throws(() => createShareReceiver({ composer: createComposer(), prefix: '' }), TypeError);
  assert.throws(() => createShareReceiver({ composer: createComposer(), readFile: 'not a function' }), TypeError);
});

test('only the share extension’s own link is one, and an invitation that quotes it is not', () => {
  const real = 'fugaro://dataUrl=fugaroShareKey?nonce=0B7F4C52-9A1E-4D3B-8C6F-1234567890AB';
  for (const kind of ['media', 'text', 'weburl', 'file']) assert.equal(isShareLink(`${real}#${kind}`), true, kind);
  // The plugin's own source is what the shape is held to.
  const swift = readFileSync(new URL('../../node_modules/expo-share-intent/plugin/build/ios/ShareExtensionViewController.swift', import.meta.url), 'utf8');
  assert.ok(swift.includes('"\\(shareProtocol)://dataUrl=\\(sharedKey)?nonce=\\(nonce)#\\(type)"'));
  assert.ok(swift.includes('sharedKey: String = "<SCHEME>ShareKey"'));
  assert.deepEqual(swift.match(/enum RedirectType \{([^}]*)\}/)[1].match(/(?<=case )\w+/g), ['media', 'text', 'weburl', 'file']);
  for (const url of [real, `${real}#`, `${real}#other`, `${real}#text\n`, `x${real}#text`, `${real}&a=b#text`, 'fugaro://dataUrl=other?nonce=1#text', 'fugaro://dataUrl=', 'https://join.fugaro.dev/#fugaro://dataUrl=fugaroShareKey#text', 'https://join.fugaro.dev/#x', 'fugaro://', null, undefined]) {
    assert.equal(isShareLink(url), false, String(url));
  }
});
