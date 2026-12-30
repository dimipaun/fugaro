// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The share-sheet target's receive half: what a share from another app does to
// X2's composer (mobile identity and pairing plan, Task X3; D2788; M0's U7).
//
// **What it does, and the whole of it.** A text or a file shared into Fugaro is
// loaded into the composer as one unsent draft, prefixed with
// `/fugaro:refine-spec` -- the spec's "preselected" skill, which F21 spells as a
// prompt prefix because a phone cannot preselect a skill the way the CLI does.
// A shared spec therefore arrives ready to start the refine-spec flow, and the
// owner still reads it before sending. `expo-share-intent` -- the package M0
// names and the owner approved (2026-12-01) -- hands this module the payload at
// runtime; this module is the part with no device in it, so `receive.test.js`
// can drive it with a fake payload. `mobile/index.js` is where the plugin's
// `useShareIntent` hook is wired to it, over the composer the text screen
// (`src/text/`) draws.
//
// **It never sends.** The composer is X2's store and holds the draft; the send
// is `src/mailbox`'s client (the app's one write path, D113), and this module
// holds no client, no mailbox and no send: `receive` writes the composer
// through `composer.change` and reaches nothing off the phone -- the one file
// it reads is the owner's own share, through `file-text.js`. The shared bytes
// are the owner's to send, and a share that sent itself would spend the owner's
// session on a spec they never read -- the one behaviour the task's acceptance
// forbids, and the first test in `receive.test.js` is written around it.
//
// **Why the prefix is editable text and not an injected command.** Z0 (Check
// 732, `docs/mobile-identity-pairing/context-spike.md`) found that a slash
// command injected while the session is idle is **queued** -- honoured at the
// next turn rather than run at once -- and never refused. So the prefix is
// loaded as plain editable text in the composer: the owner may edit or drop it,
// and nothing reaches the session until they press send.
//
// **A shared file's text is read, and its name is the fallback.** The plugin
// hands a shared file as a `file://` URI and not as content, so `receive` reads
// it through `file-text.js` -- React Native's own `fetch`, and no new
// dependency -- and loads the file's text under the prefix. A file whose text
// cannot be read (it moved, the URI names nothing) is named instead
// (`Shared file: <name>`), so a share the phone cannot open is still a share
// the owner can see. That this reader is the phone's own file and never the
// network is `file-text.js`'s, and `src/boundary.test.js` names it there.
//
// **The owner's existing draft is kept.** `composer.change` replaces the whole
// value, so a share that landed while the owner was typing would throw their
// text away. `receive` appends the share after whatever is already there (an
// empty composer loads the share alone), so a share adds to the draft and never
// replaces it -- the same loss this route exists to avoid.

import { readFileText } from './file-text.js';

/** The prompt prefix a shared item is loaded under, as F21 settled it. */
export const SHARE_PREFIX = '/fugaro:refine-spec';

/** The kinds of share this route recognises. */
export const SHARE_KINDS = Object.freeze({
  /** A selection or a URL: the text is the share. */
  TEXT: 'text',
  /** One or more files, whose text is read where it can be (see the header). */
  FILE: 'file',
  /** Nothing arrived, or nothing this route understands. */
  NONE: 'none',
});

/** The refusal codes this module answers with. One fault, one code. */
export const SHARE_CODES = Object.freeze({
  /** The payload handed to `receive` is not a share object. */
  BAD_SHARE: 'bad-share',
  /** The composer refused the draft: the receiver's one write did not land. */
  COMPOSER_REFUSED: 'composer-refused',
});

/** A value that is a string and not empty: what a payload field must be to count. */
function isNonEmptyString(value) {
  return typeof value === 'string' && value !== '';
}

/** A value that is an object this module can read fields off. */
function isObject(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

/** The text a payload carries: `text` first, and a shared URL's `webUrl` as the other spelling. */
function sharedText(raw) {
  if (isNonEmptyString(raw?.text)) return raw.text;
  if (isNonEmptyString(raw?.webUrl)) return raw.webUrl;
  return '';
}

/** The files a payload carries, as the plugin's own list; anything else is none. */
function sharedFiles(raw) {
  return Array.isArray(raw?.files) ? raw.files : [];
}

/** The name of one shared file: its `fileName`, else its `path`, else null. */
function fileName(file) {
  if (isNonEmptyString(file?.fileName)) return file.fileName;
  if (isNonEmptyString(file?.path)) return file.path;
  return null;
}

/**
 * Read one plugin payload into the shape a draft is built from: the kind, the
 * text, and the files. Text wins over files when a share carries both, because
 * the text is what the operator can read and send; a file-only share is the
 * route the header names.
 *
 * @param {unknown} raw the payload `expo-share-intent` handed over
 * @returns {{kind: string, text: string, files: object[]}}
 */
export function readShare(raw) {
  if (!isObject(raw)) return Object.freeze({ kind: SHARE_KINDS.NONE, text: '', files: [] });
  const text = sharedText(raw);
  if (text !== '') return Object.freeze({ kind: SHARE_KINDS.TEXT, text, files: sharedFiles(raw) });
  const files = sharedFiles(raw);
  if (files.length > 0) return Object.freeze({ kind: SHARE_KINDS.FILE, text: '', files });
  return Object.freeze({ kind: SHARE_KINDS.NONE, text: '', files: [] });
}

/**
 * A shared file's text, or `null` when its URI names nothing readable. A reader
 * that throws is the same as one that read nothing: the draft then names the
 * file rather than the share failing.
 *
 * @param {object} file one entry of the plugin's `files` list
 * @param {(uri: string) => Promise<string|null>} readFile
 * @returns {Promise<string|null>}
 */
async function readSharedFile(file, readFile) {
  const uri = isNonEmptyString(file?.path) ? file.path : '';
  if (uri === '') return null;
  try {
    const text = await readFile(uri);
    return typeof text === 'string' ? text : null;
  } catch {
    return null;
  }
}

/** The body of a file share: each file's text where it can be read, else its name. */
async function fileBody(files, readFile) {
  const parts = [];
  for (const file of files) {
    const text = await readSharedFile(file, readFile);
    if (text !== null) {
      parts.push(text);
      continue;
    }
    const name = fileName(file);
    parts.push(name === null ? 'A file was shared, but the phone did not name it.' : `Shared file: ${name}`);
  }
  return parts.join('\n');
}

/**
 * The draft a share loads into the composer: the prefix, then the shared text
 * (or, for a file, its text where it can be read and its name where it cannot).
 * `''` for a payload that carries nothing -- the composer is then left exactly
 * as it was.
 *
 * @param {unknown} raw the payload `expo-share-intent` handed over
 * @param {string} prefix the prompt prefix
 * @param {(uri: string) => Promise<string|null>} readFile reads a shared file's text
 * @returns {Promise<string>}
 */
export async function shareDraft(raw, prefix = SHARE_PREFIX, readFile = readFileText) {
  const read = readShare(raw);
  if (read.kind === SHARE_KINDS.TEXT) return `${prefix}\n\n${read.text}`;
  if (read.kind === SHARE_KINDS.FILE) return `${prefix}\n\n${await fileBody(read.files, readFile)}`;
  return '';
}

/**
 * Build the receiver a screen hands a share to.
 *
 * `composer` is X2's store (`src/text/composer.js`); `prefix` overrides
 * `SHARE_PREFIX` only for a test that wants a distinct one; `readFile` reads a
 * shared file's text (`file-text.js` by default, and a test injects its own).
 * There is still no client, no mailbox and no send in its closure: the one
 * reader opens a local file and names no host, so `receive` has no way to send
 * the draft it loads.
 *
 * @param {{composer: object, prefix?: string, readFile?: (uri: string) => Promise<string|null>}} options
 * @returns {{receive: (raw: unknown) => Promise<object>}} the receiver, with
 *   `receive` as its only door
 * @throws {TypeError} for a composer that is not X2's, a prefix that is not one,
 *   or a reader that is not a function
 */
export function createShareReceiver({ composer, prefix = SHARE_PREFIX, readFile = readFileText } = {}) {
  if (!isObject(composer) || typeof composer.change !== 'function' || typeof composer.text !== 'function') {
    throw new TypeError("createShareReceiver: X2's composer is required");
  }
  if (!isNonEmptyString(prefix)) throw new TypeError('createShareReceiver: a prefix is required');
  if (typeof readFile !== 'function') throw new TypeError('createShareReceiver: a reader is required');

  /**
   * Load one share into the composer -- appended after whatever draft is
   * already there -- and answer what was loaded. The only write is
   * `composer.change`; a payload that carries nothing writes nothing.
   *
   * @param {unknown} raw
   * @returns {Promise<{ok: true, kind: string, loaded: boolean, length: number}
   *   | {ok: false, code: string, field: string|null}>}
   */
  async function receive(raw) {
    if (raw !== null && raw !== undefined && !isObject(raw)) {
      return Object.freeze({ ok: false, code: SHARE_CODES.BAD_SHARE, field: null });
    }
    const read = readShare(raw);
    if (read.kind === SHARE_KINDS.NONE) {
      return Object.freeze({ ok: true, kind: read.kind, loaded: false, length: 0 });
    }
    const draft = await shareDraft(raw, prefix, readFile);
    // The owner's draft is kept: a share adds to it, and an empty composer
    // loads the share alone. `change` replaces the whole value, and the store
    // cannot tell a share from a keystroke, so the join is here.
    const existing = composer.text();
    const next = isNonEmptyString(existing) ? `${existing}\n\n${draft}` : draft;
    const changed = composer.change(next);
    if (changed?.ok !== true) {
      return Object.freeze({ ok: false, code: SHARE_CODES.COMPOSER_REFUSED, field: 'composer' });
    }
    return Object.freeze({ ok: true, kind: read.kind, loaded: true, length: next.length });
  }

  return Object.freeze({ receive });
}

/** `ShareExtensionViewController.swift`'s `redirectToHostApp`: its key, a UUID and its four kinds. */
const SHARE_LINK_RE = /^fugaro:\/\/dataUrl=fugaroShareKey\?nonce=[0-9A-F]{8}(-[0-9A-F]{4}){3}-[0-9A-F]{12}#(media|text|weburl|file)$/;

/**
 * Whether `url` has exactly the shape iOS's share extension opens the app with
 * (issue #7318). The plugin looks for `dataUrl=` anywhere in a link: one of
 * another kind would put the link's own text in the composer, and one with no
 * fragment would crash its native half. A copy of the exact link can still be
 * made by anybody, and loads only what the person last shared.
 */
export function isShareLink(url) {
  return typeof url === 'string' && SHARE_LINK_RE.test(url);
}
